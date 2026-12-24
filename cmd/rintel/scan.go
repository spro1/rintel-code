package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

//go:embed adapter/Adapter.java
var adapterSrc []byte

const maxFileSize = 2 << 20 // larger sources are skipped: a hostile repo must not exhaust the parser

func hashOf(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// adapterDir compiles the embedded adapter once per version into the user cache.
func adapterDir() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "rintel", "adapter-"+hashOf(adapterSrc)[:12])
	if _, err := os.Stat(filepath.Join(dir, "Adapter.class")); err == nil {
		return dir, nil
	}
	pruneCache(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	src := filepath.Join(dir, "Adapter.java")
	if err := os.WriteFile(src, adapterSrc, 0o644); err != nil {
		return "", err
	}
	if out, err := exec.Command("javac", "-nowarn", "-d", dir, src).CombinedOutput(); err != nil {
		return "", fmt.Errorf("compiling Java adapter (a JDK 17+ with javac is required): %v\n%s", err, out)
	}
	return dir, nil
}

type srcFile struct {
	Path, Hash, Lang, Module, Root string
	Mtime, Size                    int64
}

// analyzed reports whether rintel has an adapter for the language.
func analyzed(lang string) bool {
	for _, l := range analyzedLanguages {
		if l == lang {
			return true
		}
	}
	return false
}

// Languages that are recognized but not analyzed are only counted, so the report can say what it did not look at.
var otherLanguages = map[string]string{".swift": "swift", ".dart": "dart"}

var buildFiles = map[string]bool{"build.gradle": true, "build.gradle.kts": true, "pom.xml": true, "go.mod": true, "package.json": true, "tsconfig.json": true, "pyproject.toml": true}

// analyzedLanguages maps the extensions of the languages rintel has an adapter for.
var analyzedLanguages = map[string]string{".java": "java", ".go": "go", ".ts": "typescript", ".tsx": "typescript", ".mts": "typescript",
	".cts": "typescript", ".js": "javascript", ".jsx": "javascript", ".mjs": "javascript", ".cjs": "javascript", ".vue": "vue", ".py": "python",
	// the tree-sitter adapter: syntax only, names resolved by declarations, imports and declared types
	".kt": "kotlin", ".kts": "kotlin", ".cs": "csharp", ".rs": "rust", ".rb": "ruby", ".php": "php", ".scala": "scala", ".sc": "scala",
	// .h is C here; the adapter reads a header that looks like C++ as C++
	".c": "c", ".h": "c", ".cc": "cpp", ".cpp": "cpp", ".cxx": "cpp", ".hpp": "cpp", ".hh": "cpp", ".hxx": "cpp"}

func langOf(name string) string {
	if buildFiles[name] {
		return "build"
	}
	for _, suffix := range []string{
		".d.ts", ".d.mts", ".d.cts", // declarations describe other code; they are read by the compiler, not reported
		".min.js", // bundled output
	} {
		if strings.HasSuffix(name, suffix) {
			return ""
		}
	}
	ext := filepath.Ext(name)
	if lang := analyzedLanguages[ext]; lang != "" {
		return lang
	}
	return otherLanguages[ext]
}

func isModuleRoot(dir string) bool {
	for f := range buildFiles {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return true
		}
	}
	return false
}

// walk visits analyzable files; symlinks are never followed.
func walk(root string, fn func(rel string, info fs.FileInfo) error) error {
	outputDirs := map[string]bool{}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() != printable(d.Name()) { // a name made to rewrite the terminal or hide its real spelling
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return walkEnterDir(root, p, d.Name(), outputDirs)
		}
		if !d.Type().IsRegular() || langOf(d.Name()) == "" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		return fn(filepath.ToSlash(rel), info)
	})
}

// Third-party copies, fixtures and build output are not this repository's code.
var walkSkippedDirs = map[string]bool{"node_modules": true, "vendor": true, "testdata": true, "dist": true, "venv": true,
	"__pycache__": true, "site-packages": true, "coverage": true}

// walkEnterDir decides whether walk descends into directory p: nil to enter, filepath.SkipDir to skip.
func walkEnterDir(root, p, name string, outputDirs map[string]bool) error {
	parent := filepath.Dir(p)
	switch {
	case p == root:
	case strings.HasPrefix(name, "."), walkSkippedDirs[name]:
		return filepath.SkipDir
	case outputDirs[parent]: // inside build/ or target/: only generated sources (QueryDSL, MapStruct, ...) matter
		if !strings.HasPrefix(name, "generated") {
			return filepath.SkipDir
		}
	case (name == "build" || name == "target" || name == "out") && isModuleRoot(parent):
		// a build output directory, not a Java package that happens to be called "build"
		if name == "out" {
			return filepath.SkipDir
		}
		outputDirs[p] = true
	}
	return nil
}

var packageRe = regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)\s*;`)

// discover lists the files to consider. known is the previous scan: a file whose size and modification time are
// unchanged keeps its hash without being read again, the same shortcut git takes.
func discover(root string, known map[string]srcFile) (files []srcFile, unreadable []string, err error) {
	moduleDirs := map[string]bool{}
	cfg := loadConfig(root)
	if cfg.err != nil {
		return nil, nil, cfg.err
	}
	err = walk(root, func(rel string, info fs.FileInfo) error {
		if cfg.excluded(rel) {
			return nil
		}
		f := srcFile{Path: rel, Lang: langOf(info.Name()), Mtime: info.ModTime().UnixNano(), Size: info.Size()}
		if h := discoverUnchangedHash(known, f); h != "" {
			f.Hash = h
			files = append(files, f)
			return nil
		}
		if analyzed(f.Lang) || f.Lang == "build" {
			if f.Size > maxFileSize {
				return nil
			}
			b, err := os.ReadFile(filepath.Join(root, rel))
			if err != nil { // no permission, a dangling link: one such file must not stop the analysis of the rest
				unreadable = append(unreadable, rel)
				return nil
			}
			discoverHashed(root, &f, b, moduleDirs)
		}
		files = append(files, f)
		return nil
	})
	discoverModules(files, moduleDirs)
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, unreadable, err
}

// discoverUnchangedHash is the previous scan's hash of f when f is unchanged since, or "".
// Java files are still read: their source root comes from the package line.
func discoverUnchangedHash(known map[string]srcFile, f srcFile) string {
	if p, ok := known[f.Path]; ok && p.Mtime == f.Mtime && p.Size == f.Size && f.Lang != "java" && f.Lang != "build" {
		return p.Hash
	}
	return ""
}

// discoverHashed fills in what reading the file tells: its hash, a module directory, a Java source root.
func discoverHashed(root string, f *srcFile, b []byte, moduleDirs map[string]bool) {
	f.Hash = hashOf(b)
	dir := filepath.ToSlash(filepath.Dir(f.Path))
	if f.Lang == "build" {
		moduleDirs[dir] = true
	} else if f.Lang == "java" {
		// source root = file dir minus the package path; works for any layout without reading the build
		f.Root = dir
		if m := packageRe.FindSubmatch(b); m != nil {
			f.Root = strings.TrimSuffix(strings.TrimSuffix(dir, strings.ReplaceAll(string(m[1]), ".", "/")), "/")
		}
		f.Root = filepath.Join(root, f.Root)
	}
}

// discoverModules assigns each file the nearest enclosing directory that holds a build file.
func discoverModules(files []srcFile, moduleDirs map[string]bool) {
	for i := range files {
		files[i].Module = "."
		for d := filepath.ToSlash(filepath.Dir(files[i].Path)); ; d = filepath.ToSlash(filepath.Dir(d)) {
			if moduleDirs[d] {
				files[i].Module = d
				break
			}
			if d == "." {
				break
			}
		}
	}
}

type irLine struct {
	Kind, ID, Type, Parent, File string
	Range                        []int
	Attrs                        json.RawMessage
	From, To, Via                string
	Relation, Evidence, Rule     string
	Text, Reason                 string
	Lines, Code, Comment, Blank  int
}

// printable replaces control characters and text-direction overrides. Names and strings read from a repository are
// printed to terminals and handed to agents, so they must not be able to move the cursor, clear the screen, or show
// a different spelling than the bytes they are made of.
func printable(s string) string {
	bad := func(r rune) bool {
		return unicode.IsControl(r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
	}
	if strings.IndexFunc(s, bad) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		if bad(r) {
			return '?'
		}
		return r
	}, s)
}

func (l *irLine) clean() {
	for _, f := range []*string{&l.ID, &l.Parent, &l.File, &l.From, &l.To, &l.Via, &l.Rule, &l.Text, &l.Reason} {
		*f = printable(*f)
	}
	// Attributes are JSON: only decode them when an escape or a direction mark could be inside.
	if a := l.Attrs; bytes.Contains(a, []byte(`\u`)) || bytes.Contains(a, []byte("\xe2\x80")) || bytes.Contains(a, []byte("\xe2\x81")) {
		var v any
		if json.Unmarshal(a, &v) == nil {
			if b, err := json.Marshal(cleanJSON(v)); err == nil {
				l.Attrs = b
			}
		}
	}
}

func cleanJSON(v any) any {
	switch x := v.(type) {
	case string:
		return printable(x)
	case []any:
		for i := range x {
			x[i] = cleanJSON(x[i])
		}
	case map[string]any:
		for k, e := range x {
			x[k] = cleanJSON(e)
		}
	}
	return v
}

// readRegular reads a file of the repository, but never through a symbolic link: a link can point outside the
// repository, and nothing outside it is rintel's to read.
func readRegular(root, rel string, limit int64) ([]byte, bool) {
	p := filepath.Join(root, filepath.FromSlash(rel))
	if info, err := os.Lstat(p); err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, false
	}
	b, err := os.ReadFile(p)
	return b, err == nil
}

func runAdapter(root string, roots, cp, emit []string) (lines []irLine, err error) {
	dir, err := adapterDir()
	if err != nil {
		return nil, err
	}
	return runProcess("Java", map[string]any{"protocol": 1, "root": root, "source_roots": roots, "classpath": cp, "emit": emit}, "java", "-Xmx2g", "-cp", dir, "Adapter")
}

// gitOut returns "" when the directory is not a git repository (git then prints the argument back and fails).
func gitOut(root string, args ...string) string {
	out, err := exec.Command("git", append(gitSafe(root), args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func fqnOf(id string) string {
	s := id[strings.Index(id, ":")+1:]
	if i := strings.Index(s, "("); i >= 0 {
		s = s[:i]
	}
	return strings.Replace(s, "#", ".", 1)
}

type ScanResult struct {
	MissingPackages []string `json:"missing_packages,omitempty" jsonschema:"Java packages the sources import but no jar on this machine provides; the main cause of unresolved references"`
	Warnings        []string `json:"warnings,omitempty" jsonschema:"languages that were found but could not be analyzed on this machine, and why"`
	// SyntaxOnly is kept from scan to scan: an incremental scan does not read such a module again, and it stays what it is
	SyntaxOnly map[string]string `json:"syntax_only,omitempty" jsonschema:"modules whose adapter failed and were read from syntax only, as 'family module', each with the warning"`
	ScanID     int64             `json:"scan_id"`
	Classpath  int               `json:"classpath_jars" jsonschema:"jars used for type resolution"`
	Files      int               `json:"files"`
	Parsed     int               `json:"parsed"`
	Full       bool              `json:"full"`
	DurationMs int64             `json:"duration_ms"`
}

var scanMu sync.Mutex // MCP clients may call tools concurrently; two scans must not interleave

func scan(root string, db *sql.DB, full bool) (*ScanResult, error) {
	scanMu.Lock()
	defer scanMu.Unlock()
	// adapters run as separate processes and compare paths: give them an absolute root, whatever -C was
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if full && autoClasspath { // from scratch includes the library choice: the cache may hold the declared versions by now
		os.Remove(filepath.Join(root, ".ri", "cache", "classpath.auto"))
	}
	return scanRound(root, db, full, 0, time.Now())
}

var errStop = errors.New("stop")

// hasSources reports whether there is anything to analyze, without reading file contents.
func hasSources(root string) bool {
	return walk(root, func(rel string, _ fs.FileInfo) error {
		if analyzed(langOf(filepath.Base(rel))) {
			return errStop
		}
		return nil
	}) == errStop
}

// scanRun is the state one scan round carries from phase to phase.
type scanRun struct {
	root     string
	db       *sql.DB
	start    time.Time
	files    []srcFile
	version  string
	cp       []string
	tools    map[string]bool
	base     int64 // the snapshot edited in place, 0 for a full scan
	sel      *selection
	warnings []string
	warned   bool
	degraded map[string]string // "family module" -> warning, for the modules read from syntax after their adapter failed
}

// selection is which files go to the adapter, and why.
type selection struct {
	db           *sql.DB
	base         int64
	files        []srcFile
	cur          map[string]srcFile
	emit         map[string]bool
	holders      map[string]bool // files with unresolved references, revisited only if the change declares something new
	changedFiles []string        // files whose content changed (not the ones pulled in as dependents)
	structural   bool            // a file appeared or disappeared: declarations certainly changed
	same         bool            // nothing added, removed or modified, in any language
}

func scanRound(root string, db *sql.DB, full bool, round int, start time.Time) (*ScanResult, error) {
	s := &scanRun{root: root, db: db, start: start} // start is the first round's, so the reported duration is what the user waited
	known, err := loadKnown(db)
	if err != nil {
		return nil, err
	}
	files, unreadable, err := discover(root, known)
	if err != nil {
		return nil, err
	}
	s.files = files
	s.version, s.cp, s.tools = scanVersion(root)
	s.base = chooseBase(db, full, s.version)
	if s.sel, err = selectFiles(db, s.base, files); err != nil {
		return nil, err
	}
	if s.sel.same && s.base != 0 {
		return s.refreshUnchanged(known)
	}
	ir, err := s.parse(unreadable)
	if err != nil {
		return nil, err
	}
	// javac named packages it could not find: look them up in the local Gradle/Maven caches and start over with a wider classpath
	missing := missingPackages(ir)
	if added, err := s.widenClasspath(round, missing); err != nil {
		return nil, err
	} else if added {
		return scanRound(root, db, true, round+1, start)
	}
	return s.write(ir, missing)
}

func (s *scanRun) widenClasspath(round int, missing []string) (bool, error) {
	if !autoClasspath || round >= 6 {
		return false, nil
	}
	return extendClasspath(s.root, s.cp, missing)
}

// parse runs the adapters: one run per module and language family, then a second pass where it can matter.
func (s *scanRun) parse(unreadable []string) ([]irLine, error) {
	if n := len(unreadable); n > 0 {
		s.warnings = append(s.warnings, fmt.Sprintf("%d file(s) could not be read and were left out (%s)", n, strings.Join(unreadable[:min(n, 3)], ", ")))
	}
	ir, err := s.analyze(s.sel.emit)
	if err != nil {
		return nil, err
	}
	return s.secondPass(ir)
}

// loadKnown reads what the last snapshot recorded about each file, so unchanged files need not be hashed again.
func loadKnown(db *sql.DB) (map[string]srcFile, error) {
	known := map[string]srcFile{}
	last := latestScan(db)
	if last == 0 {
		return known, nil
	}
	var f srcFile
	err := queryAll(db, "SELECT path, content_hash, mtime, size FROM files WHERE scan_id=?", []any{last}, []any{&f.Path, &f.Hash, &f.Mtime, &f.Size}, func() { known[f.Path] = f })
	return known, err
}

// chooseBase picks the snapshot to edit in place; a full scan, or a changed adapter version, starts from scratch.
func chooseBase(db *sql.DB, full bool, version string) int64 {
	base := latestScan(db)
	if base != 0 && !full {
		var prevVersion string
		db.QueryRow("SELECT adapter_version FROM scans WHERE id=?", base).Scan(&prevVersion)
		full = prevVersion != version
	}
	if full {
		return 0
	}
	return base
}

// fileDiff is how the files found now differ from the base snapshot.
type fileDiff struct {
	touched []any           // changed, added or deleted source files
	modules map[string]bool // modules needing a wider look
	rebuild map[string]bool // modules whose build definition changed
}

// selectFiles decides which files go to the adapter: all of them for a full scan, else what changed since base.
func selectFiles(db *sql.DB, base int64, files []srcFile) (*selection, error) {
	s := &selection{db: db, base: base, files: files, cur: map[string]srcFile{}, emit: map[string]bool{}, holders: map[string]bool{}}
	for _, f := range files {
		s.cur[f.Path] = f
	}
	if base == 0 {
		for _, f := range files {
			if analyzed(f.Lang) {
				s.emit[f.Path] = true
			}
		}
		return s, nil
	}
	prev, err := s.baseFiles()
	if err != nil {
		return nil, err
	}
	s.same = len(prev) == len(files)
	d := fileDiff{modules: map[string]bool{}, rebuild: map[string]bool{}}
	s.diffPresent(prev, &d)
	s.diffRemoved(prev, &d)
	for _, f := range files {
		if analyzed(f.Lang) && d.rebuild[f.Module] {
			s.emit[f.Path] = true
			s.structural = true
		}
	}
	if err := s.addReferrers(d.touched); err != nil {
		return nil, err
	}
	return s, s.addHolders(d.modules)
}

// addHolders collects the files with unresolved refs in an affected module: a new symbol may now resolve them.
func (s *selection) addHolders(modules map[string]bool) error {
	for m := range modules {
		if err := s.collect(s.holders, `SELECT DISTINCT u.file FROM unresolved_refs u JOIN files f ON f.scan_id=u.scan_id AND f.path=u.file
		               WHERE u.scan_id=? AND f.module=?`, s.base, m); err != nil {
			return err
		}
	}
	return nil
}

func (s *selection) baseFiles() (map[string]srcFile, error) {
	prev := map[string]srcFile{}
	var f srcFile
	err := queryAll(s.db, "SELECT path, content_hash, language, module FROM files WHERE scan_id=?", []any{s.base}, []any{&f.Path, &f.Hash, &f.Lang, &f.Module}, func() { prev[f.Path] = f })
	return prev, err
}

// diffPresent records the files that are new or whose content changed.
func (s *selection) diffPresent(prev map[string]srcFile, d *fileDiff) {
	for _, f := range s.files {
		if p, ok := prev[f.Path]; ok && p.Hash == f.Hash {
			continue
		}
		s.same = false
		d.modules[f.Module] = true
		if analyzed(f.Lang) {
			s.emit[f.Path] = true
			d.touched = append(d.touched, f.Path)
			if _, existed := prev[f.Path]; existed {
				s.changedFiles = append(s.changedFiles, f.Path)
			} else {
				s.structural = true
			}
		} else if f.Lang == "build" {
			d.rebuild[f.Module] = true
		}
	}
}

// diffRemoved records the files that are gone.
func (s *selection) diffRemoved(prev map[string]srcFile, d *fileDiff) {
	for p, f := range prev {
		if _, ok := s.cur[p]; ok {
			continue
		}
		s.same = false
		d.modules[f.Module] = true
		if analyzed(f.Lang) {
			d.touched = append(d.touched, p)
			s.structural = true
		} else if f.Lang == "build" {
			d.rebuild[f.Module] = true
		}
	}
}

// collect adds to into every analyzed, present file the query returns.
func (s *selection) collect(into map[string]bool, q string, args ...any) error {
	var p string
	return queryAll(s.db, q, args, []any{&p}, func() {
		if f, ok := s.cur[p]; ok && analyzed(f.Lang) {
			into[p] = true
		}
	})
}

// addReferrers re-reads the files that referenced a symbol declared in a touched file.
func (s *selection) addReferrers(touched []any) error {
	for i := 0; i < len(touched); i += 500 {
		chunk := touched[i:min(i+500, len(touched))]
		// the symbols of the touched files are listed once; targets are then found through the index on dst
		// (joining on "dst or via" made this read every relation of the repository per symbol)
		marks := make([]string, len(chunk)) // numbered, because the list appears twice in the statement
		for j := range chunk {
			marks[j] = fmt.Sprintf("?%d", j+2)
		}
		ids := `(SELECT id FROM symbols WHERE scan_id=?1 AND file IN (` + strings.Join(marks, ",") + `))`
		q := `SELECT file FROM dependencies WHERE scan_id=?1 AND origin='adapter' AND dst IN ` + ids + `
		      UNION SELECT file FROM dependencies WHERE scan_id=?1 AND origin='adapter' AND via<>'' AND via IN ` + ids
		if err := s.collect(s.emit, q, append([]any{s.base}, chunk...)...); err != nil {
			return err
		}
	}
	return nil
}

// refreshUnchanged answers a scan in which nothing changed: the existing snapshot is still the answer. Only what git
// and the file system report is refreshed (a touched file would otherwise look stale forever).
func (s *scanRun) refreshUnchanged(known map[string]srcFile) (*ScanResult, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for _, f := range s.files {
		if k := known[f.Path]; k.Mtime != f.Mtime || k.Size != f.Size {
			if _, err := tx.Exec("UPDATE files SET mtime=?, size=? WHERE scan_id=? AND path=?", f.Mtime, f.Size, s.base, f.Path); err != nil {
				return nil, err
			}
		}
	}
	dirty := gitOut(s.root, "status", "--porcelain", "--", ".", ":!.ri") != ""
	if _, err := tx.Exec("UPDATE scans SET commit_sha=?, branch=?, dirty=?, finished_at=? WHERE id=?",
		gitOut(s.root, "rev-parse", "HEAD"), gitOut(s.root, "rev-parse", "--abbrev-ref", "HEAD"), dirty, time.Now().UTC().Format(time.RFC3339), s.base); err != nil {
		return nil, err
	}
	var stats string
	tx.QueryRow("SELECT COALESCE(stats_json,'{}') FROM scans WHERE id=?", s.base).Scan(&stats)
	r := &ScanResult{}
	json.Unmarshal([]byte(stats), r)
	r.ScanID, r.Files, r.Parsed, r.Full, r.DurationMs = s.base, len(s.files), 0, false, time.Since(s.start).Milliseconds()
	return r, tx.Commit()
}

type fileGroup struct{ all, emit []string }

// adapterGroups are the analyzed files by language family and module, with the Java source roots.
type adapterGroups struct {
	groups      map[string]map[string]*fileGroup // family -> module -> files
	present     map[string]int
	rootSet     map[string]bool
	moduleRoots map[string]map[string]bool
}

func groupFiles(files []srcFile, emit map[string]bool) *adapterGroups {
	a := &adapterGroups{groups: map[string]map[string]*fileGroup{}, present: map[string]int{}, rootSet: map[string]bool{}, moduleRoots: map[string]map[string]bool{}}
	for _, f := range files {
		if !analyzed(f.Lang) {
			continue
		}
		fam := family(f.Lang)
		a.present[fam]++
		if a.groups[fam] == nil {
			a.groups[fam] = map[string]*fileGroup{}
		}
		g := a.groups[fam][f.Module]
		if g == nil {
			g = &fileGroup{}
			a.groups[fam][f.Module] = g
		}
		g.all = append(g.all, f.Path)
		if emit[f.Path] {
			g.emit = append(g.emit, f.Path)
		}
		if f.Lang == "java" {
			a.rootSet[f.Root] = true
			if a.moduleRoots[f.Module] == nil {
				a.moduleRoots[f.Module] = map[string]bool{}
			}
			a.moduleRoots[f.Module][f.Root] = true
		}
	}
	return a
}

// javaRoots lists the source roots javac sees for module m.
// shortcut: every other module's sources are visible, the module's own first; read inter-module deps from the build when name clashes show up.
func (a *adapterGroups) javaRoots(m string) []string {
	roots := sortedKeys(a.moduleRoots[m])
	for _, r := range sortedKeys(a.rootSet) {
		if !a.moduleRoots[m][r] {
			roots = append(roots, r)
		}
	}
	return roots
}

// scanJobs is how many modules of one language are analyzed at once. Each holds its own compiler state in memory, so
// RINTEL_JOBS=1 trades time for memory on a small machine.
func scanJobs() int {
	if n, err := strconv.Atoi(os.Getenv("RINTEL_JOBS")); err == nil && n > 0 {
		return n
	}
	return min(4, runtime.NumCPU())
}

// analyze runs the adapters over the files in emit and returns what they report.
func (s *scanRun) analyze(emit map[string]bool) ([]irLine, error) {
	a := groupFiles(s.files, emit)
	for _, fam := range sortedKeys(a.present) {
		if !s.tools[fam] && !s.warned {
			help := toolchainHelp[fam]
			if s.syntaxFallback(fam) {
				help = syntaxFallbackHelp[fam]
			}
			s.warnings = append(s.warnings, fmt.Sprintf("%s (%d files)", help, a.present[fam]))
		}
	}
	s.warned = true
	// Each language family is a separate process (or, for Go, its own type checker), so the families run side by side,
	// and so do the modules of one family, scanJobs at a time. A family's first module runs alone: it does the
	// adapter's one-time setup (unpacking, compiling) that the others then find done.
	var fams []string
	for _, fam := range sortedKeys(a.groups) {
		if s.tools[fam] || s.syntaxFallback(fam) {
			fams = append(fams, fam)
		}
	}
	type modOut struct {
		ir       []irLine
		warnings []string
		err      error
		degraded bool
	}
	outs := make([][]modOut, len(fams)) // in family and module order, so the result does not depend on timing
	var wg sync.WaitGroup
	for i, fam := range fams {
		mods := sortedKeys(a.groups[fam])
		outs[i] = make([]modOut, len(mods))
		run := func(j int) {
			g := a.groups[fam][mods[j]]
			if len(g.emit) == 0 {
				return
			}
			js := *s // its own warnings
			js.warnings = nil
			o := &outs[i][j]
			var err error
			if s.tools[fam] {
				o.ir, err = js.runAdapterFor(a, fam, mods[j], g)
			} else { // no toolchain: the tree-sitter adapter reads the language from its syntax
				o.ir, err = treeAdapter(s.root, g.all, g.emit)
			}
			if err != nil {
				o.ir, o.err = js.adapterFailed(fam, mods[j], g, err)
				o.degraded = o.err == nil
			}
			o.warnings = js.warnings
		}
		wg.Go(func() {
			run(0)
			slots := make(chan struct{}, scanJobs())
			var rest sync.WaitGroup
			for j := 1; j < len(mods); j++ {
				slots <- struct{}{}
				rest.Go(func() {
					defer func() { <-slots }()
					run(j)
				})
			}
			rest.Wait()
		})
	}
	wg.Wait()
	var ir []irLine
	for i, fam := range outs {
		for j, o := range fam {
			if o.err != nil {
				return nil, o.err
			}
			ir = append(ir, o.ir...)
			if o.degraded { // its warning is the last one; kept apart so that a second pass does not say it twice
				if s.degraded == nil {
					s.degraded = map[string]string{}
				}
				s.degraded[fams[i]+" "+sortedKeys(a.groups[fams[i]])[j]] = o.warnings[len(o.warnings)-1]
				o.warnings = o.warnings[:len(o.warnings)-1]
			}
			s.warnings = append(s.warnings, o.warnings...)
		}
	}
	for i := range ir {
		ir[i].clean()
	}
	return ir, nil
}

// adapterFailed keeps the failure of one module's adapter from ending the scan of everything else where the module
// can still be read from syntax; the failure is then a warning (shown by `rintel stats`). Where nothing can read the
// module the scan fails: a module missing from the index would pass every rule of `rintel check` unnoticed.
func (s *scanRun) adapterFailed(fam, mod string, g *fileGroup, err error) ([]irLine, error) {
	if s.tools[fam] && s.syntaxFallback(fam) {
		if ir, terr := treeAdapter(s.root, g.all, g.emit); terr == nil {
			s.warnings = append(s.warnings, fmt.Sprintf("%s files under %q were read from syntax only: %s; fix the cause and run `rintel scan --full`", fam, mod, failure(err)))
			return ir, nil
		}
	}
	return nil, err
}

// syntaxFallback tells whether a language whose toolchain is missing can still be read from its syntax.
func (s *scanRun) syntaxFallback(fam string) bool {
	return syntaxFallbackHelp[fam] != "" && s.tools["tree"]
}

var syntaxFallbackHelp = map[string]string{
	"java": "Java files were read from syntax only: no JDK with javac on PATH (install one for compiler-level analysis)",
	"go":   "Go files were read from syntax only: the Go toolchain is not on PATH (install it for compiler-level analysis)",
	"py":   "Python files were read from syntax only: python3 is not on PATH (install it for full analysis)",
}

// compiled merges a compiler adapter's edges into the tree-sitter adapter's IR; without the compiler (nil, nil) or when
// it failed, the syntax edges stay and a failure becomes a warning.
func (s *scanRun) compiled(lang, prefix string, ours func(string) bool, ir, out []irLine, emit []string, err error) []irLine {
	if err != nil {
		s.warnings = append(s.warnings, lang+" calls were read from syntax only: "+failure(err))
		return ir
	}
	if out == nil {
		return ir
	}
	merged, mismatched := mergeCompiled(ir, out, emit, prefix, ours)
	if mismatched > 0 {
		s.warnings = append(s.warnings, fmt.Sprintf("%s: %d compiler-resolved references named a declaration the syntax reader does not have; they were left out", lang, mismatched))
	}
	return merged
}

func (s *scanRun) runAdapterFor(a *adapterGroups, fam, m string, g *fileGroup) ([]irLine, error) {
	switch fam {
	case "java":
		return runAdapter(s.root, a.javaRoots(m), s.cp, g.emit)
	case "go":
		if !fileExists(filepath.Join(s.root, m, "go.mod")) {
			s.warnings = append(s.warnings, fmt.Sprintf("Go files under %q were not analyzed: they are not inside a module (no go.mod)", m))
			return nil, nil
		}
		return goAdapter(s.root, filepath.Join(s.root, m), g.emit)
	case "ts":
		return tsAdapter(s.root, filepath.Join(s.root, m), g.all, g.emit)
	case "py":
		return pyAdapter(s.root, g.all, g.emit)
	case "tree":
		ir, err := treeAdapter(s.root, g.all, g.emit)
		if err != nil {
			return ir, err
		}
		if emit := onlyFiles(g.emit, isKotlin); len(emit) > 0 {
			kt, err := kotlinAdapter(s.root, onlyFiles(g.all, isKotlin), emit, s.cp, a.javaRoots(m))
			ir = s.compiled("Kotlin", "kt", isKotlin, ir, kt, emit, err)
		}
		if emit := onlyFiles(g.emit, isCSharp); len(emit) > 0 {
			cs, err := csharpAdapter(s.root, m, onlyFiles(g.all, isCSharp), emit)
			ir = s.compiled("C#", "cs", isCSharp, ir, cs, emit, err)
		}
		return ir, nil
	}
	return nil, nil
}

// secondPass runs only when it can matter: files with unresolved references are revisited if the change added or
// removed a declaration, because only a new name can resolve what was unresolved.
func (s *scanRun) secondPass(ir []irLine) ([]irLine, error) {
	sel := s.sel
	if s.base == 0 || len(sel.holders) == 0 {
		return ir, nil
	}
	if !sel.structural {
		var err error
		if sel.structural, err = declarationsChanged(s.db, s.base, sel.changedFiles, ir); err != nil {
			return nil, err
		}
	}
	extra := sel.revisit()
	if len(extra) == 0 {
		return ir, nil
	}
	more, err := s.analyze(extra)
	if err != nil {
		return nil, err
	}
	for f := range extra {
		sel.emit[f] = true
	}
	return append(ir, more...), nil
}

// revisit lists the holders not read yet, if declarations changed.
func (s *selection) revisit() map[string]bool {
	extra := map[string]bool{}
	for f := range s.holders {
		if s.structural && !s.emit[f] {
			extra[f] = true
		}
	}
	return extra
}

func missingPackages(ir []irLine) []string {
	var missing []string
	for _, l := range ir {
		if l.Kind == "missing" {
			missing = append(missing, l.Text)
		}
	}
	return missing
}

// txw writes a snapshot: it runs statements in a transaction until the first error, which it keeps.
type txw struct {
	tx    *sql.Tx
	err   error
	id    int64                // the snapshot written
	stmts map[string]*sql.Stmt // a large repository runs the same few inserts half a million times: each is compiled once
}

func (w *txw) exec(q string, args ...any) {
	if w.err != nil {
		return
	}
	st := w.stmts[q]
	if st == nil {
		if st, w.err = w.tx.Prepare(q); w.err != nil {
			return
		}
		w.stmts[q] = st // closed with the transaction
	}
	_, w.err = st.Exec(args...)
}

// write stores the snapshot in one transaction.
func (s *scanRun) write(ir []irLine, missing []string) (*ScanResult, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	w := &txw{tx: tx, stmts: map[string]*sql.Stmt{}}
	if err := s.txOpen(w); err != nil {
		return nil, err
	}
	s.txFiles(w)
	s.txIR(w, ir)
	if w.err != nil {
		return nil, w.err
	}
	if err := enrich(tx, w.id); err != nil {
		return nil, err
	}
	if err := w.external(); err != nil {
		return nil, err
	}
	r := s.txFinish(w, missing)
	if w.err != nil {
		return nil, w.err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if s.base == 0 { // hand back the space of dropped snapshots once more than half of the file is unused
		var pages, free int
		s.db.QueryRow("PRAGMA page_count").Scan(&pages)
		s.db.QueryRow("PRAGMA freelist_count").Scan(&free)
		if free > pages/2 {
			s.db.Exec("VACUUM")
		}
	}
	return r, nil
}

// txOpen starts the snapshot row.
// A full scan writes a new snapshot. An incremental scan edits the current one in place, inside this transaction:
// rows of unaffected files stay where they are instead of being copied to a new snapshot, which was most of the
// cost of a small change in a large repository. Readers see the old state until the commit.
func (s *scanRun) txOpen(w *txw) error {
	dirty := gitOut(s.root, "status", "--porcelain", "--", ".", ":!.ri") != ""
	id := s.base
	commit, branch, started := gitOut(s.root, "rev-parse", "HEAD"), gitOut(s.root, "rev-parse", "--abbrev-ref", "HEAD"), s.start.UTC().Format(time.RFC3339)
	if s.base == 0 {
		res, err := w.tx.Exec(`INSERT INTO scans (commit_sha, branch, dirty, adapter_version, started_at) VALUES (?,?,?,?,?)`, commit, branch, dirty, s.version, started)
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
	} else {
		w.exec(`UPDATE scans SET commit_sha=?, branch=?, dirty=?, adapter_version=?, started_at=? WHERE id=?`, commit, branch, dirty, s.version, started, id)
		w.exec("DELETE FROM modules WHERE scan_id=?", id)
	}
	w.id = id
	return nil
}

// txFiles records the files found now and, in an incremental scan, drops what is re-read, removed or derived.
func (s *scanRun) txFiles(w *txw) {
	id := w.id
	w.exec("CREATE TEMP TABLE IF NOT EXISTS keep (path TEXT PRIMARY KEY)")
	w.exec("CREATE TEMP TABLE IF NOT EXISTS present (path TEXT PRIMARY KEY)")
	w.exec("DELETE FROM keep")
	w.exec("DELETE FROM present")
	for _, f := range s.files {
		// metrics of an unaffected file stay; everything else about the file is as found now
		w.exec(`INSERT INTO files VALUES (?,?,?,?,?,?,?,NULL) ON CONFLICT (scan_id, path) DO UPDATE
		      SET content_hash=excluded.content_hash, language=excluded.language, module=excluded.module, mtime=excluded.mtime, size=excluded.size`,
			id, f.Path, f.Hash, f.Lang, f.Module, f.Mtime, f.Size)
		w.exec("INSERT INTO present VALUES (?)", f.Path)
		if analyzed(f.Lang) && !s.sel.emit[f.Path] {
			w.exec("INSERT INTO keep VALUES (?)", f.Path)
		}
	}
	if s.base != 0 { // drop what is re-read, removed or derived; the rest is already in place
		w.exec("DELETE FROM files WHERE scan_id=? AND path NOT IN (SELECT path FROM present)", id)
		w.exec("UPDATE files SET metrics=NULL WHERE scan_id=? AND path NOT IN (SELECT path FROM keep)", id)
		w.exec("DELETE FROM symbols WHERE scan_id=? AND (file IS NULL OR file NOT IN (SELECT path FROM keep))", id)
		w.exec(`UPDATE symbols SET module=(SELECT f.module FROM files f WHERE f.scan_id=?1 AND f.path=symbols.file)
		      WHERE scan_id=?1 AND module IS NOT (SELECT f.module FROM files f WHERE f.scan_id=?1 AND f.path=symbols.file)`, id)
		w.exec("DELETE FROM dependencies WHERE scan_id=? AND (origin<>'adapter' OR file IS NULL OR file NOT IN (SELECT path FROM keep))", id)
		w.exec("DELETE FROM unresolved_refs WHERE scan_id=? AND (file IS NULL OR file NOT IN (SELECT path FROM keep))", id)
		w.exec("DELETE FROM api_endpoints WHERE scan_id=?", id)
	}
}

// txIR stores what the adapters reported.
func (s *scanRun) txIR(w *txw, ir []irLine) {
	id := w.id
	for _, l := range ir {
		line := 0
		if len(l.Range) == 4 {
			line = l.Range[0]
		} else {
			l.Range = make([]int, 4)
		}
		switch l.Kind {
		case "symbol":
			fqn := fqnOf(l.ID)
			w.exec(`INSERT OR IGNORE INTO symbols VALUES (?,?,?,?,?,?,?,?,?,?,?,?,0,?)`, id, l.ID, l.Type, fqn[strings.LastIndex(fqn, ".")+1:], fqn,
				l.Parent, s.sel.cur[l.File].Module, l.File, l.Range[0], l.Range[1], l.Range[2], l.Range[3], string(l.Attrs))
		case "ref":
			var rule any // NULL unless the adapter inferred the edge with a named rule
			if l.Rule != "" {
				rule = l.Rule
			}
			w.exec(`INSERT INTO dependencies VALUES (?,?,?,?,?,?,?,?,?,'adapter')`, id, l.From, l.To, l.Via, l.Relation, l.Evidence, rule, l.File, line)
		case "file":
			w.exec(`UPDATE files SET metrics=json_object('lines',?,'code',?,'comment',?,'blank',?) WHERE scan_id=? AND path=?`, l.Lines, l.Code, l.Comment, l.Blank, id, l.File)
		case "unresolved":
			w.exec(`INSERT INTO unresolved_refs VALUES (?,?,?,?,?,?)`, id, l.From, l.Text, l.Reason, l.File, line)
		}
	}
}

// external declares anything referenced but not declared in the repository as an external symbol.
func (w *txw) external() error {
	id := w.id
	var ext []string
	var dst string
	if err := queryAll(w.tx, `SELECT DISTINCT dst FROM dependencies d WHERE scan_id=? AND NOT EXISTS (SELECT 1 FROM symbols s WHERE s.scan_id=d.scan_id AND s.id=d.dst)`,
		[]any{id}, []any{&dst}, func() { ext = append(ext, dst) }); err != nil {
		return err
	}
	for _, s := range ext {
		typ, fqn := "class", fqnOf(s)
		if strings.Contains(s, "#") {
			typ = "method"
		}
		// a member of a repository class that has no declaration (enum values(), ...) is implicit, not external
		w.exec(`INSERT INTO symbols (scan_id, id, type, name, fqn, parent, external, attrs)
		      SELECT ?1, ?2, ?3, ?4, ?5, o.id, o.id IS NULL, CASE WHEN o.id IS NULL THEN '{}' ELSE '{"synthetic":"implicit"}' END
		      FROM (SELECT 1) LEFT JOIN symbols o ON o.scan_id=?1 AND o.external=0 AND o.id=?6`,
			id, s, typ, fqn[strings.LastIndex(fqn, ".")+1:], fqn, strings.SplitN(s, "#", 2)[0])
	}
	return nil
}

// txFinish records the scan's result and, after a full scan, drops the older snapshots.
func (s *scanRun) txFinish(w *txw, missing []string) *ScanResult {
	id := w.id
	if s.base != 0 {
		// shortcut: an incremental scan sees only the files it re-read, so the previous list is carried along and a
		// library that has since been installed stays listed until `scan --full`; recompute from imports if that confuses.
		var prev string
		var p ScanResult
		w.tx.QueryRow("SELECT COALESCE(stats_json,'{}') FROM scans WHERE id=?", s.base).Scan(&prev)
		json.Unmarshal([]byte(prev), &p)
		missing = append(missing, p.MissingPackages...)
		there := map[string]bool{}
		for _, f := range s.files {
			there[family(f.Lang)+" "+f.Module] = true
		}
		for k, v := range p.SyntaxOnly { // not read again by this scan, so still as the failed adapter left it
			if _, again := s.degraded[k]; !again && there[k] {
				if s.degraded == nil {
					s.degraded = map[string]string{}
				}
				s.degraded[k] = v
			}
		}
	}
	for _, k := range sortedKeys(s.degraded) {
		s.warnings = append(s.warnings, s.degraded[k])
	}
	sort.Strings(missing)
	missing = slices.Compact(missing)
	r := &ScanResult{MissingPackages: missing, Warnings: s.warnings, SyntaxOnly: s.degraded, Classpath: len(s.cp), ScanID: id, Files: len(s.files), Parsed: len(s.sel.emit), Full: s.base == 0, DurationMs: time.Since(s.start).Milliseconds()}
	stats, _ := json.Marshal(r)
	w.exec("UPDATE scans SET finished_at=?, stats_json=? WHERE id=?", time.Now().UTC().Format(time.RFC3339), string(stats), id)
	// Only the current snapshot is kept: nothing reads older ones, and each costs as much disk as the index itself.
	// shortcut: no history, keep one snapshot per compared revision when a snapshot `diff` is built.
	if s.base == 0 {
		for _, q := range []string{
			"DELETE FROM files WHERE scan_id<?",
			"DELETE FROM modules WHERE scan_id<?",
			"DELETE FROM symbols WHERE scan_id<?",
			"DELETE FROM dependencies WHERE scan_id<?",
			"DELETE FROM unresolved_refs WHERE scan_id<?",
			"DELETE FROM api_endpoints WHERE scan_id<?",
			"DELETE FROM scans WHERE id<?",
		} {
			w.exec(q, id)
		}
	}
	return r
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// declarationsChanged reports whether the changed files declare a different set of symbols than in the base scan.
func declarationsChanged(db *sql.DB, base int64, files []string, ir []irLine) (bool, error) {
	now := map[string]map[string]bool{}
	for _, l := range ir {
		if l.Kind == "symbol" {
			if now[l.File] == nil {
				now[l.File] = map[string]bool{}
			}
			now[l.File][l.ID] = true
		}
	}
	// one read of the table per 500 files: symbols has no index on file, so asking per file read it once for each
	was, gone := map[string]int{}, false
	for i := 0; i < len(files); i += 500 {
		chunk := files[i:min(i+500, len(files))]
		args := []any{base}
		for _, f := range chunk {
			args = append(args, f)
		}
		var f, id string
		if err := queryAll(db, "SELECT file, id FROM symbols WHERE scan_id=? AND file IN (?"+strings.Repeat(",?", len(chunk)-1)+")", args, []any{&f, &id},
			func() { was[f], gone = was[f]+1, gone || !now[f][id] }); err != nil {
			return false, err
		}
	}
	for _, f := range files {
		gone = gone || was[f] != len(now[f])
	}
	return gone, nil
}

// scanVersion identifies what produced a scan: the adapters, the Java classpath, and which toolchains were available.
// A scan made under a different version is redone in full, and is reported as stale until then.
func scanVersion(root string) (version string, cp []string, tools map[string]bool) {
	if autoClasspath { // here, not only in scan: a query must also see that the index was made with an outdated classpath
		resetStaleAutoClasspath(root)
	}
	cp, cpKey := classpath(root)
	tools = toolchains()
	version = hashOf(adapterSrc)[:12] + ":" + cpKey + ":" + goAdapterVersion + ":" + hashOf(append(append(append([]byte{}, tsAdapterSrc...), tsCompilerArchive...), pyAdapterSrc...))[:12] + ":" + treeAdapterKey + ":" + hashOf(ktAdapterSrc)[:12] + ":kt=" + kotlinVersion() + ":" + hashOf(csAdapterSrc)[:12] + ":cs=" + dotnetVersion()
	for _, k := range sortedKeys(tools) { // a toolchain appearing later must trigger a rescan of what it could not do before
		version += fmt.Sprintf(":%s=%t", k, tools[k])
	}
	return
}

// gitSafe starts a git command line for a repository that may not be trusted: its own config can name programs for
// git to run (a file-system monitor, hooks), and reading a repository must never run them.
func gitSafe(root string) []string {
	// core.quotePath=false: file names with non-ASCII characters are printed as they are, not as "\355\225\234" escapes
	return []string{"-C", root, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.quotePath=false"}
}
