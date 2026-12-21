package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Known vulnerabilities in the dependencies the repository pins, looked up at osv.dev. This is the one part of rintel
// that uses the network, so it only runs when asked for (check --vulns, or the MCP parameter).
//
// shortcut: only exact versions written in go.mod, package-lock.json (v2/v3), yarn.lock, pnpm-lock.yaml,
// requirements*.txt, poetry.lock, uv.lock and the artifacts Maven/Gradle build files name are checked; version ranges
// and transitive Java dependencies are not. A hit means the version is affected, not that the vulnerable code is reached (govulncheck answers that for Go).

var osvURL = "https://api.osv.dev"

type pinned struct {
	eco, name, version, file string
	line                     int
}

type DepCheck struct {
	Packages int      `json:"packages" jsonschema:"dependencies with an exact version that were looked up"`
	Skipped  []string `json:"skipped,omitempty" jsonschema:"lock files that were not looked up: they do not record where packages came from and a registry is configured, so private names could have been sent"`
	Error    string   `json:"error,omitempty" jsonschema:"set when the lookup could not run, e.g. no network: the dependency findings are then missing, not zero"`
}

// repoFiles lists the files git tracks (an ignored .env is not a leak), or every file when this is not a git repository.
func repoFiles(root string) []string {
	var all []string
	if s := gitOut(root, "ls-files"); s != "" {
		for _, rel := range strings.Split(s, "\n") {
			if rel == printable(rel) && !strings.HasPrefix(rel, "\"") { // git quotes names with unusual bytes
				all = append(all, rel)
			}
		}
	} else {
		all = repoFilesWalk(root)
	}
	var out []string
	for _, rel := range all {
		if !strings.Contains("/"+rel, "/node_modules/") && !strings.Contains("/"+rel, "/vendor/") && !strings.Contains("/"+rel, "/testdata/") {
			out = append(out, rel)
		}
	}
	return out
}

// repoFilesWalk lists the regular files under root, outside hidden and build output directories.
func repoFilesWalk(root string) []string {
	var out []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && repoFilesSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && !strings.HasPrefix(d.Name(), ".env") { // without git nobody can tell a committed .env from a local one
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

func repoFilesSkipDir(n string) bool {
	return strings.HasPrefix(n, ".") || n == "target" || n == "build" || n == "dist" || n == "venv"
}

var (
	goRequire = regexp.MustCompile(`^\s*(?:require\s+)?([^\s()]+)\s+v(\d[^\s]*)`)
	pyPin     = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)(?:\[[^\]]*\])?\s*==\s*([^\s;#\\]+)`)
	gradleDep = regexp.MustCompile(`['"]([\w.-]+):([\w.-]+)(?::[^'"\s]*)?['"]`)
	pomCoord  = regexp.MustCompile(`<groupId>([^<$]+)</groupId>\s*<artifactId>([^<$]+)</artifactId>`)
	lockPkg   = regexp.MustCompile(`(?m)^\[\[package\]\]\r?\nname = "([^"]+)"\r?\nversion = "([^"]+)"`)
)

// pinnedDeps reads the exact dependency versions the repository declares. Private names stay local: Go modules
// matching GOPRIVATE and npm packages that did not come from the public registry are left out.
// skipped lists the lock files left out whole for that reason.
func pinnedDeps(root string, cfg *Config) (deps []pinned, skipped []string) {
	var out []pinned
	private := strings.Split(os.Getenv("GOPRIVATE"), ",")
	for _, rel := range repoFiles(root) {
		kind := vulnLockKind(path.Base(rel))
		if kind == "" || cfg.excluded(rel) {
			continue
		}
		b, ok := readRegular(root, rel, 32<<20)
		if !ok {
			continue
		}
		if kind == "pnpm-lock.yaml" || kind == "yarn.lock" && !bytes.Contains(b, []byte("\n  resolved \"")) {
			if npmRegistryConfigured(root, rel) {
				skipped = append(skipped, rel)
				continue
			}
		}
		out = append(out, vulnPinnedFile(kind, b, rel, private)...)
	}
	return vulnPinnedUniq(append(out, vulnPinnedJava(root, cfg)...)), skipped
}

var npmRegistrySetting = regexp.MustCompile(`(?im)^\s*(?:@\S+:)?registry\s*=|npmRegistryServer`)

// npmRegistryConfigured: pnpm and yarn 2+ locks do not say which registry a package came from (package-lock.json and
// yarn 1 do, per package), so when any registry is configured next to the lock, at the root or for the user, the
// names in it may be private and the lock is not looked up.
// shortcut: a setting that names the public registry counts too; read its value when that skips locks it should not.
func npmRegistryConfigured(root, rel string) bool {
	for _, n := range []string{".npmrc", ".yarnrc.yml"} {
		for _, f := range []string{path.Join(path.Dir(rel), n), n} {
			if b, ok := readRegular(root, f, 1<<20); ok && npmRegistrySetting.Match(b) {
				return true
			}
		}
		if home, err := os.UserHomeDir(); err == nil {
			if b, err := os.ReadFile(filepath.Join(home, n)); err == nil && npmRegistrySetting.Match(b) {
				return true
			}
		}
	}
	return false
}

// vulnLockKind says which kind of dependency file name is: go.mod, package-lock.json, yarn.lock, pnpm-lock.yaml, lock (poetry, uv), req or "".
func vulnLockKind(name string) string {
	switch {
	case name == "go.mod" || name == "package-lock.json" || name == "yarn.lock" || name == "pnpm-lock.yaml":
		return name
	case name == "poetry.lock" || name == "uv.lock":
		return "lock"
	case strings.HasPrefix(name, "requirements") && strings.HasSuffix(name, ".txt"):
		return "req"
	}
	return ""
}

func vulnPinnedFile(kind string, b []byte, rel string, private []string) []pinned {
	switch kind {
	case "go.mod":
		return vulnPinnedGoMod(b, rel, private)
	case "package-lock.json":
		return vulnPinnedNpm(b, rel)
	case "yarn.lock":
		return vulnPinnedYarn(b, rel)
	case "pnpm-lock.yaml":
		return vulnPinnedPnpm(b, rel)
	case "lock":
		var out []pinned
		for _, m := range lockPkg.FindAllStringSubmatch(string(b), -1) {
			out = append(out, pinned{"PyPI", m[1], m[2], rel, 0})
		}
		return out
	}
	return vulnPinnedRequirements(b, rel)
}

func vulnPinnedGoMod(b []byte, rel string, private []string) []pinned {
	var out []pinned
	for i, l := range strings.Split(string(b), "\n") {
		m := goRequire.FindStringSubmatch(l)
		if m == nil || strings.HasPrefix(strings.TrimSpace(l), "//") || strings.HasPrefix(strings.TrimSpace(l), "go ") || vulnGoPrivate(private, m[1]) {
			continue
		}
		out = append(out, pinned{"Go", m[1], strings.TrimSuffix(m[2], "+incompatible"), rel, i + 1})
	}
	return out
}

// vulnGoPrivate reports whether a module matches one of the GOPRIVATE patterns.
func vulnGoPrivate(private []string, mod string) bool {
	for _, p := range private {
		if ok, _ := path.Match(p, mod); p != "" && (ok || strings.HasPrefix(mod, strings.TrimSuffix(p, "/")+"/")) {
			return true
		}
	}
	return false
}

func vulnPinnedNpm(b []byte, rel string) []pinned {
	var out []pinned
	var lf struct {
		Packages map[string]struct {
			Version, Resolved string
		} `json:"packages"`
	}
	json.Unmarshal(b, &lf)
	for _, k := range sortedKeys(lf.Packages) {
		p := lf.Packages[k]
		if i := strings.LastIndex(k, "node_modules/"); i >= 0 && p.Version != "" && strings.HasPrefix(p.Resolved, "https://registry.npmjs.org/") {
			out = append(out, pinned{"npm", k[i+len("node_modules/"):], p.Version, rel, 0})
		}
	}
	return out
}

var (
	// "@scope/name@^1.0.0", name@^1.2.3:  then, further down the entry,  version "1.2.3" (yarn 1)  or  version: 1.2.3 (yarn 2+)
	yarnEntry = regexp.MustCompile(`^"?(@?[^@"\s]+)@[^\n]*:\n(?:.*\n)*?  version:? "?([^"\s]+)`)
	// /name/1.2.3: (pnpm 5)   /@scope/name@1.2.3(peer@1): (6 to 8)   '@scope/name@1.2.3': (9), with the line that follows
	pnpmEntry = regexp.MustCompile(`(?m)^  '?/?((?:@[^/@'\s]+/)?[^/@'\s]+)[@/](\d[^:'(\s_]*)[^\n]*:[ \t]*\r?\n(.*)`)
)

// vulnPinnedYarn reads yarn.lock. Yarn 1 records each package's URL, and only the public registry's are kept; in a
// yarn 2+ lock only packages of the npm registry are kept (not workspaces, patches, git or file dependencies).
func vulnPinnedYarn(b []byte, rel string) []pinned {
	var out []pinned
	for _, e := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n\n") {
		m := yarnEntry.FindStringSubmatch(e + "\n")
		public := strings.Contains(e, "\n  resolved \"https://registry.yarnpkg.com/") || strings.Contains(e, "\n  resolved \"https://registry.npmjs.org/") ||
			!strings.Contains(e, "\n  resolved ") && strings.Contains(e, "\n  resolution: \"") && strings.Contains(e, "@npm:")
		if m != nil && public {
			out = append(out, pinned{"npm", m[1], m[2], rel, 0})
		}
	}
	return out
}

// vulnPinnedPnpm reads the packages section of pnpm-lock.yaml; an entry with its own tarball did not come from the
// default registry and is left out.
func vulnPinnedPnpm(b []byte, rel string) []pinned {
	s := string(b)
	if i := strings.Index(s, "\nsnapshots:"); i >= 0 { // pnpm 9 repeats every package there, without its resolution
		s = s[:i]
	}
	var out []pinned
	for _, m := range pnpmEntry.FindAllStringSubmatch(s, -1) {
		if !strings.Contains(m[3], "tarball:") {
			out = append(out, pinned{"npm", m[1], m[2], rel, 0})
		}
	}
	return out
}

func vulnPinnedRequirements(b []byte, rel string) []pinned {
	var out []pinned
	for i, l := range strings.Split(string(b), "\n") {
		if m := pyPin.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			out = append(out, pinned{"PyPI", m[1], m[2], rel, i + 1})
		}
	}
	return out
}

// vulnPinnedJava: the artifacts the build files name, at the version written there or managed by the Spring Boot BOM.
// Everything else a BOM lists is not a dependency of this repository.
func vulnPinnedJava(root string, cfg *Config) []pinned {
	var out []pinned
	wanted := wantedVersions(root)
	for _, rel := range repoFiles(root) {
		name := path.Base(rel)
		if (name != "pom.xml" && name != "build.gradle" && name != "build.gradle.kts") || cfg.excluded(rel) {
			continue
		}
		b, _ := readRegular(root, rel, 32<<20)
		coord := gradleDep
		if name == "pom.xml" {
			coord = pomCoord
		}
		for _, m := range coord.FindAllSubmatchIndex(b, -1) {
			key := string(b[m[2]:m[3]]) + ":" + string(b[m[4]:m[5]])
			if v := wantedVersion(wanted, key); v != "" {
				out = append(out, pinned{"Maven", key, v, rel, 1 + bytes.Count(b[:m[0]], []byte("\n"))})
			}
		}
	}
	return out
}

// vulnPinnedUniq keeps the first of each ecosystem, name and version.
func vulnPinnedUniq(out []pinned) []pinned {
	seen := map[string]bool{}
	uniq := out[:0]
	for _, p := range out {
		if k := p.eco + "\x00" + p.name + "\x00" + p.version; !seen[k] {
			seen[k] = true
			uniq = append(uniq, p)
		}
	}
	return uniq
}

type osvVuln struct {
	ID       string   `json:"id"`
	Summary  string   `json:"summary"`
	Aliases  []string `json:"aliases"`
	Affected []struct {
		Package struct{ Name, Ecosystem string } `json:"package"`
		Ranges  []struct {
			Events []struct{ Fixed string } `json:"events"`
		} `json:"ranges"`
	} `json:"affected"`
}

func osvCall(client *http.Client, method, url string, body, into any) error {
	var rd *bytes.Reader = bytes.NewReader(nil)
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "rintel/"+version)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("osv.dev answered %s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(into)
}

// vulnFindings asks osv.dev about every pinned dependency: one finding per package version and vulnerability.
func vulnFindings(deps []pinned) ([]Finding, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	hits, err := vulnQueryBatch(client, deps)
	if err != nil {
		return nil, err
	}
	detail, err := vulnDetails(client, hits)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for i, d := range deps {
		out = append(out, vulnDepFindings(d, hits[i], detail)...)
	}
	return out, nil
}

// vulnQueryBatch asks which vulnerabilities affect each dependency, 500 per request.
func vulnQueryBatch(client *http.Client, deps []pinned) (map[int][]string, error) {
	hits := map[int][]string{} // index in deps -> vulnerability ids
	for start := 0; start < len(deps); start += 500 {
		chunk := deps[start:min(start+500, len(deps))]
		type query struct {
			Package struct {
				Name      string `json:"name"`
				Ecosystem string `json:"ecosystem"`
			} `json:"package"`
			Version string `json:"version"`
		}
		qs := make([]query, len(chunk))
		for i, d := range chunk {
			qs[i].Package.Name, qs[i].Package.Ecosystem, qs[i].Version = d.name, d.eco, d.version
		}
		var res struct {
			Results []struct {
				Vulns []struct{ ID string } `json:"vulns"`
			} `json:"results"`
		}
		if err := osvCall(client, "POST", osvURL+"/v1/querybatch", map[string]any{"queries": qs}, &res); err != nil {
			return nil, err
		}
		for i, r := range res.Results {
			for _, v := range r.Vulns {
				hits[start+i] = append(hits[start+i], v.ID)
			}
		}
	}
	return hits, nil
}

// vulnDetails fetches every vulnerability named in hits, 8 at a time.
func vulnDetails(client *http.Client, hits map[int][]string) (map[string]*osvVuln, error) {
	detail := map[string]*osvVuln{}
	for _, ids := range hits {
		for _, id := range ids {
			detail[id] = nil
		}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error
	slots := make(chan struct{}, 8)
	for _, id := range sortedKeys(detail) { // a copy of the keys: the goroutines write to the map while this loop runs
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			v := &osvVuln{}
			err := osvCall(client, "GET", osvURL+"/v1/vulns/"+id, nil, v)
			mu.Lock()
			defer mu.Unlock()
			if err != nil && firstErr == nil {
				firstErr = err
			}
			detail[id] = v
		}()
	}
	wg.Wait()
	return detail, firstErr
}

// vulnDepFindings reports the vulnerabilities ids of one dependency.
func vulnDepFindings(d pinned, ids []string, detail map[string]*osvVuln) []Finding {
	var out []Finding
	sort.Strings(ids)
	told := map[string]bool{} // one database's entry is enough: GO-… and GHSA-… often describe the same flaw
	for _, id := range ids {
		v := detail[id]
		if told[id] {
			continue
		}
		told[id] = true
		name := id
		for _, a := range v.Aliases {
			told[a] = true
			if strings.HasPrefix(a, "CVE-") {
				name = id + " / " + a
			}
		}
		msg := fmt.Sprintf("%s %s: %s", d.name, d.version, name)
		if v.Summary != "" {
			msg += " " + v.Summary
		}
		if fixed := vulnFixedIn(d, v); fixed != "" {
			msg += " (fixed in " + fixed + ")"
		}
		// names come from the repository's manifests and the summary from the network: neither may drive the terminal
		out = append(out, Finding{Rule: "vulnerable-dependency", Severity: "warning", File: d.file, Line: d.line, Message: printable(msg), CWE: "CWE-1395"})
	}
	return out
}

// vulnFixedIn is the lowest fixed version above the one in use, or "".
func vulnFixedIn(d pinned, v *osvVuln) string {
	fixed := ""
	for _, a := range v.Affected {
		if a.Package.Name != d.name || a.Package.Ecosystem != d.eco {
			continue
		}
		for _, r := range a.Ranges {
			for _, e := range r.Events {
				if e.Fixed != "" && versionLess(d.version, e.Fixed) && (fixed == "" || versionLess(e.Fixed, fixed)) {
					fixed = e.Fixed
				}
			}
		}
	}
	return fixed
}

// addVulns runs the dependency lookup and puts its rule first in the result. A failed lookup is recorded, not hidden:
// the caller decides whether that fails the run.
func (q *Q) addVulns(c *CheckResult) {
	cfg := loadConfig(q.root)
	for _, id := range cfg.Disable {
		if id == "vulnerable-dependency" {
			return
		}
	}
	deps, skipped := pinnedDeps(q.root, cfg)
	c.Dependencies = &DepCheck{Packages: len(deps), Skipped: skipped}
	fs, err := vulnFindings(deps)
	if err != nil {
		c.Dependencies.Error = err.Error()
		return
	}
	c.Rules = append([]RuleSummary{{ID: "vulnerable-dependency", Severity: "warning", Title: ruleTitles["vulnerable-dependency"], Category: "security",
		CWE: "CWE-1395", Fix: ruleFix["vulnerable-dependency"][0], Count: len(fs)}}, c.Rules...)
	c.Findings = append(fs, c.Findings...)
	c.Warnings += len(fs)
}
