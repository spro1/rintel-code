package main

import (
	"archive/zip"
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// autoClasspath lets scans add jars from the local Gradle/Maven caches for packages javac could not find.
// Nothing is downloaded and no build tool runs; tests turn it off to stay machine-independent.
var autoClasspath = os.Getenv("RINTEL_NO_AUTO_CLASSPATH") == ""

const maxJarsPerPackage = 8

// classpath = .ri/classpath (written by the user; wins on conflicts because it comes first) + .ri/cache/classpath.auto.
// Entries are jars or directories searched recursively, separated by newlines or the OS path separator,
// so `mvn dependency:build-classpath -Dmdep.outputFile=.ri/classpath` output works as is.
func classpath(root string) (jars []string, key string) {
	seen := map[string]bool{}
	for _, file := range []string{filepath.Join(root, ".ri", "classpath"), filepath.Join(root, ".ri", "cache", "classpath.auto")} {
		jars = append(jars, classpathFileJars(file, seen)...)
	}
	return jars, hashOf([]byte(strings.Join(jars, "\n")))[:12]
}

// classpathFileJars lists, sorted, the jars one classpath file names that are not in seen yet.
func classpathFileJars(file string, seen map[string]bool) []string {
	b, _ := os.ReadFile(file)
	var found []string
	for _, line := range strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' || r == os.PathListSeparator }) {
		line = classpathEntry(line)
		if line == "" {
			continue
		}
		filepath.WalkDir(line, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jar") && !seen[p] {
				seen[p] = true
				found = append(found, p)
			}
			return nil
		})
	}
	sort.Strings(found)
	return found
}

// classpathEntry is the path a classpath line names, with ~/ expanded, or "" for a blank line or a comment.
func classpathEntry(line string) string {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return ""
	}
	if strings.HasPrefix(line, "~/") {
		home, _ := os.UserHomeDir()
		line = filepath.Join(home, line[2:])
	}
	return line
}

// extendClasspath appends cached jars that provide the missing packages to .ri/cache/classpath.auto.
func extendClasspath(root string, have, missing []string) (bool, error) {
	if len(missing) == 0 {
		return false, nil
	}
	idx, err := classpathJarIndex(missing)
	if err != nil {
		return false, err
	}
	seen, artifacts := classpathHave(have)
	wanted := wantedVersions(root)
	var add []string
	for _, pkg := range missing {
		best := classpathBestJars(idx[pkg], wanted, artifacts)
		for i, key := range sortedKeys(best) {
			if i == maxJarsPerPackage { // usually shaded copies of a popular library
				break
			}
			if j := best[key]; !seen[j] {
				seen[j], artifacts[key] = true, true
				add = append(add, j)
			}
		}
	}
	if len(add) == 0 {
		return false, nil
	}
	return classpathAppendAuto(root, wanted, add)
}

// classpathHave indexes the jars already on the classpath and their artifacts.
func classpathHave(have []string) (seen, artifacts map[string]bool) {
	seen, artifacts = map[string]bool{}, map[string]bool{} // one version of a library at a time: two would shadow each other class by class
	for _, j := range have {
		seen[j] = true
		if key, _ := jarCoord(j); key != "" {
			artifacts[key] = true
		}
	}
	return seen, artifacts
}

// classpathJarIndex loads the jar index, rebuilt when a missing package is not in it and it was not just made.
func classpathJarIndex(missing []string) (map[string][]string, error) {
	idx, fresh, err := loadJarIndex(false)
	if err != nil {
		return nil, err
	}
	for _, pkg := range missing {
		if _, ok := idx[pkg]; !ok && !fresh { // maybe the project was built since the index was made
			idx, _, err = loadJarIndex(true)
			return idx, err
		}
	}
	return idx, nil
}

// classpathBestJars picks per artifact the version the build declares if it is cached, else the newest one that has
// the package; artifacts already on the classpath are skipped.
func classpathBestJars(jars []string, wanted map[string]string, artifacts map[string]bool) map[string]string {
	best := map[string]string{}
	for _, j := range jars {
		key, v := jarCoord(j)
		if artifacts[key] {
			continue
		}
		want := wantedVersion(wanted, key)
		_, cur := jarCoord(best[key])
		if best[key] == "" || v == want || (cur != want && versionLess(cur, v)) {
			best[key] = j
		}
	}
	return best
}

// classpathAppendAuto appends jars to classpath.auto, starting a new file with its header.
func classpathAppendAuto(root string, wanted map[string]string, add []string) (bool, error) {
	file := filepath.Join(root, ".ri", "cache", "classpath.auto")
	if _, err := os.Stat(file); err != nil {
		add = append([]string{autoHeader(wanted)}, add...)
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return false, err
	}
	defer f.Close()
	_, err = f.WriteString(strings.Join(add, "\n") + "\n")
	return true, err
}

// Bump the rule number whenever the selection below changes, or old files are kept.
// autoHeader is the first line of classpath.auto: how the jars in it were chosen. When the selection rules or the
// versions the build declares change, the file no longer matches and is rebuilt from nothing.
func autoHeader(wanted map[string]string) string {
	b, _ := json.Marshal(wanted) // map keys are written sorted
	return "# chosen by rintel, rules 3, versions " + hashOf(b)[:12]
}

func resetStaleAutoClasspath(root string) {
	file := filepath.Join(root, ".ri", "cache", "classpath.auto")
	b, err := os.ReadFile(file)
	if err != nil {
		return
	}
	wanted := wantedVersions(root)
	stale := !strings.HasPrefix(string(b), autoHeader(wanted)+"\n")
	for _, jar := range strings.Split(string(b), "\n") {
		// a stand-in was used because the declared version was not cached; the project has been built since, and it is
		key, v := jarCoord(jar)
		if key == "" || stale {
			continue
		}
		if want := wantedVersion(wanted, key); want != "" && want != v {
			gradle, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(jar))), want, "*", "*-"+want+".jar"))
			maven, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(jar)), want, "*-"+want+".jar"))
			if stale = len(gradle)+len(maven) > 0; stale {
				// the jar index predates that jar: without a rebuild the same stand-in would be chosen again, on every scan
				if cache, err := os.UserCacheDir(); err == nil {
					os.Remove(filepath.Join(cache, "rintel", "jarindex2.json"))
				}
			}
		}
	}
	if stale {
		os.Remove(file)
	}
}

// jarCoord reads "group:artifact" and the version from a jar's place in a Gradle or Maven cache.
func jarCoord(jar string) (key, version string) {
	for _, root := range jarRoots() {
		rel, err := filepath.Rel(root, jar)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		for _, back := range []int{2, 3} { // Maven: group/…/artifact/version/file, Gradle: group/artifact/version/hash/file
			if n := len(parts) - back; n >= 2 && parts[len(parts)-1] == parts[n-1]+"-"+parts[n]+".jar" {
				return strings.Join(parts[:n-1], ".") + ":" + parts[n-1], parts[n]
			}
		}
	}
	return "", ""
}

// wantedVersion looks up an artifact, then its group and the groups above it: a BOM named com.fasterxml.jackson
// manages com.fasterxml.jackson.core, and the closest group wins (org.springframework.security before org.springframework).
func wantedVersion(wanted map[string]string, key string) string {
	if v := wanted[key]; v != "" {
		return v
	}
	i := strings.Index(key, ":")
	if i < 0 { // a jar whose path does not say its coordinates
		return ""
	}
	for g := key[:i]; g != ""; g = g[:max(strings.LastIndex(g, "."), 0)] {
		if v := wanted[g+":*"]; v != "" {
			return v
		}
	}
	return ""
}

var (
	// gradle/libs.versions.toml: `name = "1.2"` under [versions]; libraries as module = "g:a" or group/name, with version or version.ref
	tomlVersion    = regexp.MustCompile(`(?m)^\s*([\w.-]+)\s*=\s*"([^"]+)"\s*$`)
	tomlEntry      = regexp.MustCompile(`(?:module\s*=\s*"([^":]+):([^":]+)"|group\s*=\s*"([^"]+)"\s*,\s*name\s*=\s*"([^"]+)"|id\s*=\s*"(org\.springframework\.boot)")[^}\n]*?version(?:\.ref\s*=\s*"([^"]+)"|\s*=\s*"([^"]+)")`)
	gradleVarCoord = regexp.MustCompile(`['"]([\w.-]+):([\w.-]+):\$\{?([\w.]+)\}?['"]`)
	// jacksonVersion = '2.15.0' | def x = "1.2" | set("x", "1.2") | x=1.2 in gradle.properties
	gradleVar   = regexp.MustCompile(`(?m)\b([A-Za-z_][\w.]*)\s*=\s*['"]?(\d[\w.-]*)|set\(\s*"(\w+)"\s*,\s*"(\d[^"]*)"\s*\)`)
	gradleCoord = regexp.MustCompile(`['"]([\w.-]+):([\w.-]+):(\d[\w.-]*)['"]`)
	bootPlugin  = regexp.MustCompile(`org\.springframework\.boot['")]+\s*version\s*\(?\s*['"]([^'"]+)|spring-boot-gradle-plugin:(\d[\w.-]*)|spring-boot-starter-parent</artifactId>\s*<version>([^<$]+)<`)
	pomDep      = regexp.MustCompile(`<groupId>([^<$]+)</groupId>\s*<artifactId>([^<$]+)</artifactId>\s*<version>([^<]+)</version>(\s*<type>pom</type>\s*<scope>import</scope>)?`)
	pomProp     = regexp.MustCompile(`<([\w.-]+)>([^<]+)</([\w.-]+)>`)
)

// wantedVersions reads which library versions the build asks for: coordinates written in the build files, and what
// the Spring Boot version manages (from its BOM, if the build ever downloaded it). Keys are "group:artifact", or
// "group:*" for a whole group managed by an imported BOM. Nothing is run or downloaded.
// shortcut: text matching, not the build tool's own resolution: version ranges, conflict resolution, constraints and
// what BOMs other than Spring Boot's manage outside their own group are not followed. Run the build tool's classpath
// report into .ri/classpath when a project needs exact versions.
func wantedVersions(root string) map[string]string {
	wanted := map[string]string{}
	files, vars := gradleMavenFiles(root)
	boot := ""
	for _, f := range files {
		if v := buildFileVersions(wanted, vars, f); boot == "" {
			boot = v
		}
	}
	if v := catalogVersions(wanted, root); boot == "" {
		boot = v
	}
	if boot != "" {
		bootManaged(wanted, boot)
	}
	return wanted
}

// gradleMavenFiles lists the Gradle and Maven build files under root and collects the Gradle variables holding versions:
// ext, def/val, gradle.properties.
func gradleMavenFiles(root string) (files []string, vars map[string]string) {
	vars = map[string]string{}
	walk(root, func(rel string, info fs.FileInfo) error {
		switch name := filepath.Base(rel); name {
		case "build.gradle", "build.gradle.kts", "pom.xml":
			files = append(files, filepath.Join(root, rel))
		case "gradle.properties":
			b, _ := os.ReadFile(filepath.Join(root, rel))
			addGradleVars(vars, string(b))
		}
		return nil
	})
	if b, err := os.ReadFile(filepath.Join(root, "gradle.properties")); err == nil { // not a build file to the scanner, so read here
		addGradleVars(vars, string(b))
	}
	for _, f := range files {
		if !strings.HasSuffix(f, "pom.xml") {
			b, _ := os.ReadFile(f)
			addGradleVars(vars, string(b))
		}
	}
	return files, vars
}

func addGradleVars(vars map[string]string, text string) {
	for _, m := range gradleVar.FindAllStringSubmatch(text, -1) {
		vars[m[1]+m[3]] = m[2] + m[4]
	}
}

// declareVersion records a version written in the build; unresolved placeholders are skipped.
func declareVersion(wanted map[string]string, group, artifact, v string) {
	if v == "" || strings.Contains(v, "$") {
		return
	}
	wanted[group+":"+artifact] = v
	if strings.HasSuffix(artifact, "-bom") || strings.HasSuffix(artifact, "-dependencies") { // a BOM: its group moves together
		wanted[group+":*"] = v
	}
}

// buildFileVersions declares the coordinates written in one build file and returns the Spring Boot version it names, if any.
func buildFileVersions(wanted, vars map[string]string, f string) (boot string) {
	b, _ := os.ReadFile(f)
	text := string(b)
	if m := bootPlugin.FindStringSubmatch(text); m != nil {
		boot = strings.TrimSpace(m[1] + m[2] + m[3])
	}
	for _, m := range gradleCoord.FindAllStringSubmatch(text, -1) {
		declareVersion(wanted, m[1], m[2], m[3])
	}
	for _, m := range gradleVarCoord.FindAllStringSubmatch(text, -1) { // "group:artifact:$jacksonVersion"
		declareVersion(wanted, m[1], m[2], vars[m[3]])
	}
	if strings.HasSuffix(f, "pom.xml") {
		props := pomProps(text, "")
		for _, m := range pomDep.FindAllStringSubmatch(text, -1) {
			declareVersion(wanted, m[1], m[2], pomVersion(m[3], props))
		}
	}
	return boot
}

// pomProps reads a pom's <name>value</name> properties whose name ends in suffix.
func pomProps(text, suffix string) map[string]string {
	props := map[string]string{}
	for _, m := range pomProp.FindAllStringSubmatch(text, -1) {
		if m[1] == m[3] && strings.HasSuffix(m[1], suffix) {
			props[m[1]] = m[2]
		}
	}
	return props
}

// pomVersion resolves a ${property} version against props.
func pomVersion(v string, props map[string]string) string {
	if strings.HasPrefix(v, "${") {
		return props[strings.Trim(v, "${}")]
	}
	return v
}

// catalogVersions declares the libraries of gradle/libs.versions.toml and returns the Spring Boot plugin version it names, if any.
func catalogVersions(wanted map[string]string, root string) (boot string) {
	b, err := os.ReadFile(filepath.Join(root, "gradle", "libs.versions.toml"))
	if err != nil {
		return ""
	}
	text := string(b)
	refs := catalogRefs(text)
	for _, m := range gradleCoord.FindAllStringSubmatch(text, -1) {
		declareVersion(wanted, m[1], m[2], m[3])
	}
	for _, m := range tomlEntry.FindAllStringSubmatch(text, -1) {
		v := m[7]
		if m[6] != "" {
			v = refs[m[6]]
		}
		switch {
		case m[5] != "":
			if boot == "" {
				boot = v
			}
		case m[1] != "":
			declareVersion(wanted, m[1], m[2], v)
		default:
			declareVersion(wanted, m[3], m[4], v)
		}
	}
	return boot
}

// catalogRefs reads the [versions] section of a version catalog.
func catalogRefs(text string) map[string]string {
	refs := map[string]string{}
	i := strings.Index(text, "[versions]")
	if i < 0 {
		return refs
	}
	section := text[i+len("[versions]"):]
	if j := strings.Index(section, "\n["); j >= 0 {
		section = section[:j]
	}
	for _, m := range tomlVersion.FindAllStringSubmatch(section, -1) {
		refs[m[1]] = m[2]
	}
	return refs
}

// bootManaged adds what the Spring Boot BOM of that version manages, if it is in a local cache. What the build file
// says wins over what the BOM manages.
func bootManaged(wanted map[string]string, boot string) {
	set := func(key, v string) {
		if _, declared := wanted[key]; !declared {
			wanted[key] = v
		}
	}
	set("org.springframework.boot:*", boot)
	var boms []string
	for _, r := range jarRoots() {
		a, _ := filepath.Glob(filepath.Join(r, "org.springframework.boot", "spring-boot-dependencies", boot, "*", "*.pom"))
		b, _ := filepath.Glob(filepath.Join(r, "org", "springframework", "boot", "spring-boot-dependencies", boot, "*.pom"))
		boms = append(append(boms, a...), b...)
	}
	if len(boms) == 0 {
		return
	}
	b, _ := os.ReadFile(boms[0])
	props := pomProps(string(b), ".version")
	for _, m := range pomDep.FindAllStringSubmatch(string(b), -1) {
		v := pomVersion(m[3], props)
		if v == "" || strings.Contains(v, "$") {
			continue
		}
		if m[4] != "" { // an imported BOM (spring-framework-bom, jackson-bom…): its group moves together
			set(m[1]+":*", v)
		} else {
			set(m[1]+":"+m[2], v)
		}
	}
}

var jarRoots = func() []string {
	home, _ := os.UserHomeDir()
	return []string{filepath.Join(home, ".gradle", "caches", "modules-2", "files-2.1"), filepath.Join(home, ".m2", "repository")}
}

// loadJarIndex maps a Java package to the cached jars containing it, every version: which one is used is decided
// per repository, from the versions its build declares.
func loadJarIndex(rebuild bool) (idx map[string][]string, fresh bool, err error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, false, err
	}
	file := filepath.Join(cache, "rintel", "jarindex2.json")
	if st, err := os.Stat(file); err == nil && !rebuild && time.Since(st.ModTime()) < 24*time.Hour {
		if b, err := os.ReadFile(file); err == nil && json.Unmarshal(b, &idx) == nil {
			return idx, time.Since(st.ModTime()) < time.Minute, nil
		}
	}
	idx = buildJarIndex(jarRoots())
	if b, err := json.Marshal(idx); err == nil {
		os.MkdirAll(filepath.Dir(file), 0o755)
		os.WriteFile(file, b, 0o644)
	}
	return idx, true, nil
}

func buildJarIndex(roots []string) map[string][]string {
	jars := cachedJars(roots)
	idx := map[string][]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	work := make(chan string)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for jar := range work {
				pkgs := jarPackages(jar)
				mu.Lock()
				for _, pkg := range pkgs {
					idx[pkg] = append(idx[pkg], jar)
				}
				mu.Unlock()
			}
		}()
	}
	for _, p := range jars {
		work <- p
	}
	close(work)
	wg.Wait()
	for _, jars := range idx {
		sort.Strings(jars)
	}
	return idx
}

// cachedJars lists the artifact jars under the cache roots.
func cachedJars(roots []string) []string {
	var jars []string
	for _, root := range roots {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jar") && cachedArtifactJar(p, d.Name()) {
				jars = append(jars, p)
			}
			return nil
		})
	}
	return jars
}

// cachedArtifactJar: Maven: group/path/artifact/version/artifact-version.jar, Gradle: group/artifact/version/hash/artifact-version.jar
func cachedArtifactJar(p, name string) bool {
	for _, vdir := range []string{filepath.Dir(p), filepath.Dir(filepath.Dir(p))} {
		if name == filepath.Base(filepath.Dir(vdir))+"-"+filepath.Base(vdir)+".jar" { // also rejects sources, javadoc and other classifiers
			return true
		}
	}
	return false
}

func jarPackages(jar string) []string {
	z, err := zip.OpenReader(jar)
	if err != nil {
		return nil
	}
	defer z.Close()
	set := map[string]bool{}
	for _, f := range z.File {
		if strings.HasSuffix(f.Name, ".class") && !strings.HasPrefix(f.Name, "META-INF/") && strings.Contains(f.Name, "/") {
			set[strings.ReplaceAll(path.Dir(f.Name), "/", ".")] = true
		}
	}
	return sortedKeys(set)
}

var versionPart = regexp.MustCompile(`\d+|[A-Za-z]+`)

// versionLess orders 6.2.1 < 6.10.0 and any pre-release (M1, RC2, SNAPSHOT, alpha) below its release.
func versionLess(a, b string) bool {
	pa, pb := versionPart.FindAllString(a, -1), versionPart.FindAllString(b, -1)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		if x, y := versionPartAt(pa, i), versionPartAt(pb, i); x != y {
			return versionPartLess(x, y)
		}
	}
	return false
}

func versionPartAt(parts []string, i int) string {
	if i < len(parts) {
		return parts[i]
	}
	return ""
}

// versionPartLess compares two different parts of a version.
func versionPartLess(x, y string) bool {
	nx, ex := strconv.Atoi(x)
	ny, ey := strconv.Atoi(y)
	switch {
	case ex == nil && ey == nil:
		return nx < ny
	case ex == nil: // number vs qualifier or nothing
		return false
	case ey == nil:
		return true
	}
	// qualifier vs qualifier/nothing: "RELEASE", "Final", "GA" and no qualifier are releases
	if versionRelease(x) != versionRelease(y) {
		return versionRelease(y)
	}
	return x < y
}

func versionRelease(s string) bool {
	s = strings.ToUpper(s)
	return s == "" || s == "RELEASE" || s == "FINAL" || s == "GA"
}
