package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/build"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// The Go adapter runs in-process: the core is Go and the standard library already contains the parser and the
// type checker. Like the Java adapter it executes nothing from the repository and no build tool: dependencies are
// type-checked from the sources already in the module cache (signatures only), and a module that is not there
// turns into unresolved("missing-module") references.

// The adapter's own source is its version: any change to it invalidates earlier scans, with nothing to remember to bump.
//
//go:embed goadapter.go
var goAdapterSrc []byte

var goAdapterVersion = hashOf(goAdapterSrc)[:12]

type goMod struct {
	dir, path string
	requires  map[string]string // module path -> version
	replaces  map[string]string // module path -> directory or "path@version"
}

func parseGoMod(dir string) (*goMod, error) {
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil, err
	}
	m := &goMod{dir: dir, requires: map[string]string{}, replaces: map[string]string{}}
	block := ""
	for _, line := range strings.Split(string(b), "\n") {
		var f []string
		if f, block = goModFields(line, block); f != nil {
			m.directive(f)
		}
	}
	if m.path == "" {
		return nil, fmt.Errorf("%s: no module line", filepath.Join(dir, "go.mod"))
	}
	return m, nil
}

// goModFields splits one go.mod line, prefixed with the directive of the block it is in; nil for a line that declares
// nothing. It returns the block the next line is in.
func goModFields(line, block string) ([]string, string) {
	if i := strings.Index(line, "//"); i >= 0 {
		line = line[:i]
	}
	f := strings.Fields(line)
	switch {
	case len(f) == 0:
		return nil, block
	case block != "" && f[0] == ")":
		return nil, ""
	case block != "":
		return append([]string{block}, f...), block
	case len(f) == 2 && f[1] == "(":
		return nil, f[0]
	}
	return f, block
}

// directive records one module, require or replace directive.
func (m *goMod) directive(f []string) {
	switch {
	case f[0] == "module" && len(f) >= 2:
		m.path = strings.Trim(f[1], `"`)
	case f[0] == "require" && len(f) >= 3:
		m.requires[f[1]] = f[2]
	case f[0] == "replace":
		for i, x := range f {
			if x == "=>" && i+1 < len(f) {
				m.replaces[f[1]] = goModTarget(f[i+1:])
			}
		}
	}
}

// goModTarget is the right-hand side of a replace: a directory, or "path@version".
func goModTarget(f []string) string {
	if len(f) > 1 {
		return f[0] + "@" + f[1]
	}
	return f[0]
}

// owns tells whether an import path is in the module itself.
func (m *goMod) owns(p string) bool { return p == m.path || strings.HasPrefix(p, m.path+"/") }

// provider is the longest required or replaced module path that contains import path p, or "".
func (m *goMod) provider(p string) string {
	best := ""
	consider := func(mod string) {
		if (p == mod || strings.HasPrefix(p, mod+"/")) && len(mod) > len(best) {
			best = mod
		}
	}
	for mod := range m.requires {
		consider(mod)
	}
	for mod := range m.replaces {
		consider(mod)
	}
	return best
}

// depDir maps an import path of a dependency to its directory: a local replacement or the module cache.
func (m *goMod) depDir(p, modcache string) string {
	best := m.provider(p)
	if best == "" {
		return ""
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(p, best), "/")
	target, version := best, m.requires[best]
	if r, ok := m.replaces[best]; ok {
		if strings.HasPrefix(r, ".") || strings.HasPrefix(r, "/") { // replaced by a local directory
			if !filepath.IsAbs(r) {
				r = filepath.Join(m.dir, r)
			}
			return filepath.Join(r, rest)
		}
		target, version, _ = strings.Cut(r, "@")
	}
	if d := filepath.Join(modcache, escapeModPath(target)+"@"+version, rest); isDir(d) {
		return d
	}
	return ""
}

// goEnv asks the installed toolchain where the standard library and the module cache are.
// GOTOOLCHAIN=local keeps it from downloading a toolchain a go.mod might ask for.
var goEnv = func() (goroot, modcache string, err error) {
	cmd := exec.Command("go", "env", "GOROOT", "GOMODCACHE")
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=")
	out, err := cmd.Output()
	if err != nil {
		return "", "", fmt.Errorf("the Go toolchain is needed to analyze Go code (its standard library sources are read): %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 {
		return "", "", fmt.Errorf("unexpected `go env` output")
	}
	return lines[0], lines[1], nil
}

type goPkg struct {
	path, dir string
	repo      bool
	types     *types.Package
	info      *types.Info
	files     []*ast.File
	names     []string // file names, parallel to files
	imports   []string
	loading   bool
}

type goLoader struct {
	root, goroot, modcache string
	mod                    *goMod
	fset                   *token.FileSet
	ctx                    build.Context
	pkgs                   map[string]*goPkg
	targets                map[string]bool   // import paths whose function bodies are needed: the packages being emitted
	src                    map[string][]byte // contents of the files being emitted
	missing                map[string]bool
	fieldOwner             map[*types.Var]string
}

func newGoLoader(root, modDir string) (*goLoader, error) {
	mod, err := parseGoMod(modDir)
	if err != nil {
		return nil, err
	}
	goroot, modcache, err := goEnv()
	if err != nil {
		return nil, err
	}
	ctx := build.Default
	ctx.GOROOT = goroot
	ctx.CgoEnabled = false // the pure-Go variants of packages are enough for signatures
	return &goLoader{root: root, goroot: goroot, modcache: modcache, mod: mod, fset: token.NewFileSet(), src: map[string][]byte{}, ctx: ctx,
		pkgs: map[string]*goPkg{}, missing: map[string]bool{}, fieldOwner: map[*types.Var]string{}}, nil
}

func escapeModPath(p string) string { // the module cache spells upper-case letters as !lower
	var b strings.Builder
	for _, r := range p {
		if unicode.IsUpper(r) {
			b.WriteByte('!')
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// dirFor maps an import path to a source directory: the module itself, a vendor copy, the standard library, or the module cache.
func (l *goLoader) dirFor(p string) (dir string, repo bool) {
	if l.mod.owns(p) {
		return filepath.Join(l.mod.dir, strings.TrimPrefix(strings.TrimPrefix(p, l.mod.path), "/")), true
	}
	if d := l.stdOrVendorDir(p); d != "" {
		return d, false
	}
	return l.mod.depDir(p, l.modcache), false
}

// stdOrVendorDir finds a package in the module's vendor directory or among the standard library's sources.
func (l *goLoader) stdOrVendorDir(p string) string {
	if d := filepath.Join(l.mod.dir, "vendor", p); isDir(d) {
		return d
	}
	if first, _, _ := strings.Cut(p, "/"); !strings.Contains(first, ".") {
		if d := filepath.Join(l.goroot, "src", p); isDir(d) {
			return d
		}
	}
	if d := filepath.Join(l.goroot, "src", "vendor", p); isDir(d) { // golang.org/x packages the standard library carries
		return d
	}
	return ""
}

func isDir(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

// Import implements types.Importer over source directories.
func (l *goLoader) Import(p string) (*types.Package, error) {
	if p == "unsafe" {
		return types.Unsafe, nil
	}
	pkg, err := l.load(p)
	if err != nil {
		return nil, err
	}
	return pkg.types, nil
}

func (l *goLoader) load(p string) (*goPkg, error) {
	if pkg, ok := l.pkgs[p]; ok {
		if pkg.loading {
			return nil, fmt.Errorf("import cycle through %s", p)
		}
		if pkg.types == nil {
			return nil, fmt.Errorf("package %s could not be loaded", p)
		}
		return pkg, nil
	}
	dir, repo := l.dirFor(p)
	pkg := &goPkg{path: p, dir: dir, repo: repo, loading: true}
	l.pkgs[p] = pkg
	defer func() { pkg.loading = false }()
	if dir == "" {
		l.missing[p] = true
		return nil, fmt.Errorf("module providing %s is not in the module cache", p)
	}
	bp, err := l.ctx.ImportDir(dir, 0)
	if err != nil && len(bp.GoFiles) == 0 {
		return nil, err
	}
	l.check(pkg, bp.GoFiles, p, l.targets[p])
	return pkg, nil
}

// check parses and type-checks files as one package. Function bodies are checked only when full is set: that is where
// the time goes, and an incremental scan needs them for the changed packages alone.
func (l *goLoader) check(pkg *goPkg, names []string, checkPath string, full bool) {
	parsed, srcs := l.parse(pkg.dir, names, full)
	for i, n := range names {
		f, abs := parsed[i], filepath.Join(pkg.dir, n)
		if f == nil {
			continue
		}
		if srcs[i] != nil {
			l.src[abs] = srcs[i]
		}
		pkg.addFile(f, abs)
	}
	conf := types.Config{Importer: l, FakeImportC: true, IgnoreFuncBodies: !full, Error: func(error) {}, Sizes: types.SizesFor("gc", build.Default.GOARCH)}
	if full {
		pkg.info = &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}
	}
	pkg.types, _ = conf.Check(checkPath, l.fset, pkg.files, pkg.info)
	if !full { // only the signatures are needed from here on: the syntax trees can go
		pkg.files, pkg.names = nil, nil
	}
	if pkg.repo && pkg.types != nil {
		l.registerFields(pkg.types)
	}
}

// parse reads the named files of dir side by side: parsing is most of the work for a package that is only needed for
// its signatures. The sources are kept (parallel to the trees) only when full is set.
func (l *goLoader) parse(dir string, names []string, full bool) ([]*ast.File, [][]byte) {
	parsed := make([]*ast.File, len(names))
	srcs := make([][]byte, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			parseSlots <- struct{}{}
			defer func() { <-parseSlots }()
			abs := filepath.Join(dir, n)
			var src any
			if full { // emitted files are read once: the parser, the line counts and unresolved-call texts share the bytes
				if b, err := os.ReadFile(abs); err == nil {
					srcs[i], src = b, b
				}
			}
			// unreadable files give nil; a file with syntax errors still yields a partial tree
			parsed[i], _ = parser.ParseFile(l.fset, abs, src, parser.ParseComments|parser.SkipObjectResolution)
		}()
	}
	wg.Wait()
	return parsed, srcs
}

// addFile adds a parsed file (abs is its path) and the paths it imports.
func (pkg *goPkg) addFile(f *ast.File, abs string) {
	pkg.files = append(pkg.files, f)
	pkg.names = append(pkg.names, abs)
	for _, im := range f.Imports {
		pkg.imports = append(pkg.imports, strings.Trim(im.Path.Value, `"`))
	}
}

var parseSlots = make(chan struct{}, runtime.GOMAXPROCS(0))

// release drops what only the emit step needed. Every package of a module is loaded before the first is emitted, so
// without this the trees, type maps and sources of all of them stay alive together.
func (l *goLoader) release(p *goPkg) {
	for _, n := range p.names {
		delete(l.src, n)
	}
	p.files, p.names, p.info = nil, nil, nil
}

// registerFields remembers which named struct owns each field, so a selector like s.name can point at Type#name.
func (l *goLoader) registerFields(p *types.Package) {
	for _, name := range p.Scope().Names() {
		tn, ok := p.Scope().Lookup(name).(*types.TypeName)
		if !ok {
			continue
		}
		if st, ok := tn.Type().Underlying().(*types.Struct); ok {
			for i := 0; i < st.NumFields(); i++ {
				l.fieldOwner[st.Field(i)] = goID(p.Path(), name) + "#" + st.Field(i).Name()
			}
		}
	}
}

func goID(pkgPath, name string) string { return "go:" + pkgPath + "." + name }

func namedOf(t types.Type) *types.Named {
	for {
		switch x := t.(type) {
		case *types.Pointer:
			t = x.Elem()
		case *types.Alias:
			t = types.Unalias(x)
		case *types.Named:
			return x
		default:
			return nil
		}
	}
}

// objID is the stable ID of a declared object, or "" for things that have none (locals, builtins, anonymous types).
func (l *goLoader) objID(obj types.Object) string {
	switch o := obj.(type) {
	case *types.Func:
		return goFuncID(o.Origin())
	case *types.TypeName:
		return goPkgLevelID(o)
	case *types.Var:
		if o.IsField() {
			return l.fieldOwner[o.Origin()]
		}
		return goNamedPkgLevelID(o)
	case *types.Const:
		return goNamedPkgLevelID(o)
	}
	return ""
}

// goFuncID is the ID of a method, or of a package-level function other than init.
func goFuncID(o *types.Func) string {
	if sig, ok := o.Type().(*types.Signature); ok && sig.Recv() != nil {
		return goMethodID(sig.Recv().Type(), o.Name())
	}
	if o.Name() == "init" {
		return ""
	}
	return goNamedPkgLevelID(o)
}

func goMethodID(recv types.Type, name string) string {
	n := namedOf(recv)
	switch {
	case n == nil:
		return ""
	case n.Obj().Pkg() == nil: // universe: error.Error
		return "go:builtin." + n.Obj().Name() + "#" + name
	}
	return goID(n.Obj().Pkg().Path(), n.Obj().Name()) + "#" + name
}

// goPkgLevelID is the ID of an object declared at package level, or "".
func goPkgLevelID(o types.Object) string {
	if o.Pkg() == nil || o.Parent() != o.Pkg().Scope() {
		return ""
	}
	return goID(o.Pkg().Path(), o.Name())
}

// goNamedPkgLevelID is goPkgLevelID for a declaration that may be the blank identifier.
func goNamedPkgLevelID(o types.Object) string {
	if o.Name() == "_" {
		return ""
	}
	return goPkgLevelID(o)
}

// packages lists the import paths of every package directory in the module.
func (m *goMod) packages() []string {
	var out []string
	filepath.WalkDir(m.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if p != m.dir && goSkippedDir(p, d.Name()) {
			return filepath.SkipDir
		}
		if ms, _ := filepath.Glob(filepath.Join(p, "*.go")); len(ms) > 0 {
			rel, _ := filepath.Rel(m.dir, p)
			out = append(out, strings.TrimSuffix(m.path+"/"+filepath.ToSlash(rel), "/."))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// goSkippedDir tells which directories below the module root hold no package of it.
func goSkippedDir(p, name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "vendor" || name == "testdata" || name == "node_modules" || fileExists(filepath.Join(p, "go.mod"))
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// goAdapter analyzes one Go module and returns IR for the files in emit (paths relative to root).
func goAdapter(root, modDir string, emit []string) ([]irLine, error) {
	l, err := newGoLoader(root, modDir)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, f := range emit {
		want[filepath.Join(root, filepath.FromSlash(f))] = true
	}
	e := &goEmitter{l: l, want: want, uses: map[string]bool{}}
	pkgs := l.mod.packages()
	dirs := map[string]string{}
	for _, p := range pkgs {
		dirs[p], _ = l.dirFor(p)
	}
	l.targets = map[string]bool{}
	for _, p := range pkgs {
		l.targets[p] = goWantedIn(want, dirs[p], false)
	}
	// Every package of the module is loaded before anything is emitted, so "which interfaces does this type satisfy"
	// sees the whole module whatever the order, and whether the scan is full or incremental.
	for _, p := range pkgs {
		l.load(p)
	}
	for _, p := range pkgs {
		goEmitPackage(e, p, dirs[p])
	}
	return e.out, nil
}

// goWantedIn tells whether a file to emit is in dir, among its tests or among its other files.
func goWantedIn(want map[string]bool, dir string, test bool) bool {
	for f := range want {
		if filepath.Dir(f) == dir && strings.HasSuffix(f, "_test.go") == test {
			return true
		}
	}
	return false
}

// goEmitPackage emits the wanted files of one package of the module: the package itself, then its tests.
func goEmitPackage(e *goEmitter, p, dir string) {
	l := e.l
	if pkg := l.pkgs[p]; l.targets[p] && pkg != nil && pkg.types != nil {
		e.pkg(pkg, false)
		l.release(pkg)
	}
	if !goWantedIn(e.want, dir, true) {
		return
	}
	// tests: the package again with its _test.go files, and the external test package
	bp, _ := l.ctx.ImportDir(dir, 0)
	if bp == nil {
		return
	}
	if len(bp.TestGoFiles) > 0 { // the non-test files are emitted from the importable package
		goEmitTests(e, &goPkg{path: p, dir: dir, repo: true}, append(append([]string{}, bp.GoFiles...), bp.TestGoFiles...))
	}
	if len(bp.XTestGoFiles) > 0 {
		goEmitTests(e, &goPkg{path: p + "_test", dir: dir, repo: true}, bp.XTestGoFiles)
	}
}

// goEmitTests checks a test package from the named files and emits its test files.
func goEmitTests(e *goEmitter, tp *goPkg, names []string) {
	e.l.check(tp, names, tp.path, true)
	e.pkg(tp, true)
	e.l.release(tp)
}

type goEmitter struct {
	l    *goLoader
	want map[string]bool
	out  []irLine
	uses map[string]bool // from|to pairs already written
	done map[string]bool
	// interfaces a type could satisfy, listed once per package instead of once per type
	ifaces map[*types.Package][]goIface
	cands  map[*goPkg][]goIface
	p      *goPkg // the package being emitted
	file   string // the file being emitted, relative to the root
	// the path prefix of router values held in variables: g := r.Group("/api")
	prefix map[types.Object]string
}

type goIface struct {
	tn    *types.TypeName
	iface *types.Interface
	id    string
}

// interfacesOf lists the non-generic, non-empty interfaces a package declares, in name order.
func (e *goEmitter) interfacesOf(pkg *types.Package) []goIface {
	if list, ok := e.ifaces[pkg]; ok {
		return list
	}
	list := []goIface{}
	for _, name := range pkg.Scope().Names() {
		if it, ok := goIfaceOf(pkg.Scope().Lookup(name), goID(pkg.Path(), name)); ok {
			list = append(list, it)
		}
	}
	if e.ifaces == nil {
		e.ifaces = map[*types.Package][]goIface{}
	}
	e.ifaces[pkg] = list
	return list
}

// goIfaceOf tells whether a package-level object is a non-generic interface with methods.
func goIfaceOf(obj types.Object, id string) (goIface, bool) {
	tn, ok := obj.(*types.TypeName)
	if !ok {
		return goIface{}, false
	}
	iface, ok := tn.Type().Underlying().(*types.Interface)
	if !ok || iface.NumMethods() == 0 {
		return goIface{}, false
	}
	if n, ok := tn.Type().(*types.Named); ok && n.TypeParams().Len() > 0 {
		return goIface{}, false
	}
	return goIface{tn, iface, id}, true
}

func (e *goEmitter) rel(abs string) string {
	r, _ := filepath.Rel(e.l.root, abs)
	return filepath.ToSlash(r)
}

func (e *goEmitter) rng(from, to token.Pos) []int {
	a, b := e.l.fset.Position(from), e.l.fset.Position(to)
	return []int{a.Line, a.Column, b.Line, b.Column}
}

// symbol writes s (its ID, Type, Parent and Range) as a symbol of the current file with attrs, once per ID.
func (e *goEmitter) symbol(s irLine, attrs map[string]any) {
	if e.done == nil {
		e.done = map[string]bool{}
	}
	if e.done[s.ID] {
		return
	}
	e.done[s.ID] = true
	s.Kind, s.File = "symbol", e.file
	s.Attrs, _ = json.Marshal(attrs)
	e.out = append(e.out, s)
}

// ref writes r (its From, To, Via, Relation and Evidence) as a reference at pos in the current file.
func (e *goEmitter) ref(r irLine, pos token.Pos) {
	if r.From == "" || r.To == "" {
		return
	}
	r.Kind, r.File, r.Range = "ref", e.file, e.rng(pos, pos)
	e.out = append(e.out, r)
}

func visibility(name string) []string {
	if ast.IsExported(name) {
		return []string{"public"}
	}
	return []string{"private"}
}

func recvName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return ""
	}
	t := fd.Recv.List[0].Type
	for {
		switch x := t.(type) {
		case *ast.StarExpr:
			t = x.X
		case *ast.ParenExpr:
			t = x.X
		case *ast.IndexExpr:
			t = x.X
		case *ast.IndexListExpr:
			t = x.X
		case *ast.Ident:
			return x.Name
		default:
			return ""
		}
	}
}

func goQual(q *types.Package) string { return q.Name() }

// goTypeStr is the type of an expression as written in its package's terms, or "".
func goTypeStr(info *types.Info, x ast.Expr) string {
	if tv, ok := info.Types[x]; ok && tv.Type != nil {
		return types.TypeString(tv.Type, goQual)
	}
	return ""
}

// pkg emits symbols and references for the wanted files of one checked package.
func (e *goEmitter) pkg(p *goPkg, testsOnly bool) {
	if p.types == nil || p.info == nil {
		return
	}
	e.p = p
	for i, f := range p.files {
		if abs := p.names[i]; e.want[abs] && (!testsOnly || strings.HasSuffix(abs, "_test.go")) {
			e.emitFile(f, abs)
		}
	}
}

// emitFile emits one file: its line counts, the class that stands for it, and its declarations.
func (e *goEmitter) emitFile(f *ast.File, abs string) {
	e.file = e.rel(abs)
	lines, code, comment, blank := goLineCounts(e.l.src[abs])
	e.out = append(e.out, irLine{Kind: "file", File: e.file, Lines: lines, Code: code, Comment: comment, Blank: blank})
	container := goID(e.p.path, strings.ReplaceAll(filepath.Base(abs), ".", "_"))
	e.symbol(irLine{ID: container, Type: "class", Range: e.rng(f.Pos(), f.End())}, map[string]any{"kind": "file", "modifiers": []string{}})
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			e.funcDecl(d, container)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				e.spec(spec, d, container)
			}
		}
	}
}

func (e *goEmitter) funcDecl(d *ast.FuncDecl, container string) {
	if d.Name.Name == "_" {
		return
	}
	id, parent := goID(e.p.path, d.Name.Name), container
	if r := recvName(d); r != "" {
		id, parent = goID(e.p.path, r)+"#"+d.Name.Name, goID(e.p.path, r)
	} else if d.Name.Name == "init" {
		id = container + "#init" // a package may have many
	}
	attrs := map[string]any{"modifiers": visibility(d.Name.Name), "params": goParams(e.p.info, d.Type)}
	if d.Body != nil {
		attrs["m"] = goBodyMetrics(d.Body)
		attrs["flow"] = (&goFlow{l: e.l}).list(d.Body.List)
	}
	e.symbol(irLine{ID: id, Type: "method", Parent: parent, Range: e.rng(d.Pos(), d.End())}, attrs)
	if d.Body != nil {
		e.refs(d.Body, id)
	}
	e.typeRefs(d.Type, id)
}

// goParams lists a function's parameters with their types; an unnamed one is called _.
func goParams(info *types.Info, ft *ast.FuncType) []map[string]string {
	params := []map[string]string{}
	if ft.Params == nil {
		return params
	}
	for _, fl := range ft.Params.List {
		names := fl.Names
		if len(names) == 0 {
			names = []*ast.Ident{{Name: "_"}}
		}
		for _, n := range names {
			params = append(params, map[string]string{"name": n.Name, "type": goTypeStr(info, fl.Type)})
		}
	}
	return params
}

// goBodyMetrics measures a function body: complexity, deepest nesting and statements.
func goBodyMetrics(body *ast.BlockStmt) map[string]int {
	c := &goComplexity{cc: 1}
	c.block(body, 0)
	return map[string]int{"cc": c.cc, "nest": c.max, "stmts": c.stmts}
}

// spec emits one type, var or const declaration of d.
func (e *goEmitter) spec(spec ast.Spec, d *ast.GenDecl, container string) {
	switch s := spec.(type) {
	case *ast.TypeSpec:
		e.typeDecl(s, d)
	case *ast.ValueSpec:
		kind := "var"
		if d.Tok == token.CONST {
			kind = "const"
		}
		for _, n := range s.Names {
			if n.Name == "_" {
				continue
			}
			t := ""
			if obj := e.p.info.Defs[n]; obj != nil {
				t = types.TypeString(obj.Type(), goQual)
			}
			e.symbol(irLine{ID: goID(e.p.path, n.Name), Type: "field", Parent: container, Range: e.rng(n.Pos(), n.End())}, map[string]any{"kind": kind, "type": t, "modifiers": visibility(n.Name)})
		}
		for _, v := range s.Values {
			e.refs(v, container)
		}
		if s.Type != nil {
			e.typeRefs(s.Type, container)
		}
	}
}

func (e *goEmitter) typeDecl(s *ast.TypeSpec, d *ast.GenDecl) {
	if s.Name.Name == "_" {
		return
	}
	id := goID(e.p.path, s.Name.Name)
	from := s.Pos()
	if len(d.Specs) == 1 {
		from = d.Pos()
	}
	at := irLine{ID: id, Type: "class", Range: e.rng(from, s.End())}
	switch t := s.Type.(type) {
	case *ast.StructType:
		e.symbol(at, map[string]any{"kind": "struct", "modifiers": visibility(s.Name.Name)})
		e.structFields(t, id)
	case *ast.InterfaceType:
		e.symbol(at, map[string]any{"kind": "interface", "modifiers": visibility(s.Name.Name)})
		e.ifaceMethods(t, id)
	default:
		e.symbol(at, map[string]any{"kind": "type", "modifiers": visibility(s.Name.Name)})
	}
	e.typeRefs(s.Type, id)
	e.implements(s, id)
}

func (e *goEmitter) structFields(t *ast.StructType, id string) {
	for _, fl := range t.Fields.List {
		if len(fl.Names) == 0 { // embedding is the closest Go has to extends
			e.embeds(fl, id)
			continue
		}
		ft := goTypeStr(e.p.info, fl.Type)
		for _, n := range fl.Names {
			if n.Name != "_" {
				e.symbol(irLine{ID: id + "#" + n.Name, Type: "field", Parent: id, Range: e.rng(n.Pos(), n.End())}, map[string]any{"type": ft, "modifiers": visibility(n.Name)})
			}
		}
	}
}

func (e *goEmitter) ifaceMethods(t *ast.InterfaceType, id string) {
	for _, m := range t.Methods.List {
		if len(m.Names) == 0 {
			e.embeds(m, id)
			continue
		}
		for _, n := range m.Names {
			e.symbol(irLine{ID: id + "#" + n.Name, Type: "method", Parent: id, Range: e.rng(m.Pos(), m.End())}, map[string]any{"modifiers": append(visibility(n.Name), "abstract"), "params": []any{}})
		}
	}
}

// embeds records an embedded type of a struct or an interface as what it extends.
func (e *goEmitter) embeds(fl *ast.Field, id string) {
	if tv, ok := e.p.info.Types[fl.Type]; ok {
		if n := namedOf(tv.Type); n != nil {
			e.ref(irLine{From: id, To: e.l.objID(n.Obj()), Relation: "extends", Evidence: "declared"}, fl.Pos())
		}
	}
}

// implements links a concrete type to every interface it satisfies among the repository's and its direct imports'.
// Go satisfaction is structural, so this is computed, not read: resolved, not declared.
func (e *goEmitter) implements(s *ast.TypeSpec, id string) {
	named, ptr := goImplementer(e.p.info.Defs[s.Name])
	if named == nil {
		return
	}
	has := goMethodNames(types.NewMethodSet(ptr))
	for _, it := range e.candidates() {
		if it.tn.Type() != named && goHasMethods(has, it.iface) && (types.Implements(named, it.iface) || types.Implements(ptr, it.iface)) {
			e.ref(irLine{From: id, To: it.id, Relation: "implements", Evidence: "resolved"}, s.Pos())
			e.overrides(named, ptr, it.iface, s.Pos())
		}
	}
}

// goImplementer is the named type obj declares and its pointer, when it is concrete, not generic, and has methods.
func goImplementer(obj types.Object) (*types.Named, *types.Pointer) {
	tn, ok := obj.(*types.TypeName)
	if !ok || types.IsInterface(tn.Type()) {
		return nil, nil
	}
	named, ok := tn.Type().(*types.Named)
	if !ok || named.TypeParams().Len() > 0 {
		return nil, nil
	}
	ptr := types.NewPointer(named)
	if types.NewMethodSet(ptr).Len() == 0 {
		return nil, nil
	}
	return named, ptr
}

func goMethodNames(mset *types.MethodSet) map[string]bool {
	has := make(map[string]bool, mset.Len())
	for i := 0; i < mset.Len(); i++ {
		has[mset.At(i).Obj().Name()] = true
	}
	return has
}

// goHasMethods is the cheap rejection by method names before the real check.
func goHasMethods(has map[string]bool, iface *types.Interface) bool {
	for i := 0; i < iface.NumMethods(); i++ {
		if !has[iface.Method(i).Name()] {
			return false
		}
	}
	return true
}

// overrides links each method of iface to the method of named that implements it.
func (e *goEmitter) overrides(named *types.Named, ptr *types.Pointer, iface *types.Interface, pos token.Pos) {
	for i := 0; i < iface.NumMethods(); i++ {
		m := iface.Method(i)
		obj, _, _ := types.LookupFieldOrMethod(ptr, true, named.Obj().Pkg(), m.Name())
		if fn, ok := obj.(*types.Func); ok {
			e.ref(irLine{From: e.l.objID(fn), To: e.l.objID(m), Relation: "overrides", Evidence: "resolved"}, pos)
		}
	}
}

// candidates lists the interfaces a type of the current package could satisfy, in order: those of the package, the exported ones of what it
// imports and of every package of the repository, and error.
func (e *goEmitter) candidates() []goIface {
	if list, ok := e.cands[e.p]; ok {
		return list
	}
	var list []goIface
	for _, sc := range goImplScopes(e.p, e.l.pkgs) {
		for _, it := range e.interfacesOf(sc) {
			if sc == e.p.types || it.tn.Exported() {
				list = append(list, it)
			}
		}
	}
	if et, ok := types.Universe.Lookup("error").(*types.TypeName); ok {
		list = append(list, goIface{et, et.Type().Underlying().(*types.Interface), "go:builtin.error"})
	}
	if e.cands == nil {
		e.cands = map[*goPkg][]goIface{}
	}
	e.cands[e.p] = list
	return list
}

// goImplScopes is the package itself, what it imports, and every package of the repository.
func goImplScopes(p *goPkg, pkgs map[string]*goPkg) []*types.Package {
	scopes := []*types.Package{p.types}
	seen := map[string]bool{p.path: true}
	add := func(path string) {
		if q, ok := pkgs[path]; ok && q.types != nil && !seen[path] {
			seen[path] = true
			scopes = append(scopes, q.types)
		}
	}
	for _, im := range p.imports {
		add(im)
	}
	for path, q := range pkgs {
		if q.repo {
			add(path)
		}
	}
	sort.Slice(scopes[1:], func(i, j int) bool { return scopes[1+i].Path() < scopes[1+j].Path() })
	return scopes
}

// typeRefs records the named types a declaration mentions (parameter, result and field types).
func (e *goEmitter) typeRefs(x ast.Node, from string) {
	ast.Inspect(x, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			if tn, ok := e.p.info.Uses[id].(*types.TypeName); ok {
				e.use(from, e.l.objID(tn), id.Pos())
			}
		}
		return true
	})
}

func (e *goEmitter) use(from, to string, pos token.Pos) {
	if to == "" || to == from || strings.HasPrefix(to, from+"#") || e.uses[from+"|"+to] {
		return
	}
	e.uses[from+"|"+to] = true
	e.ref(irLine{From: from, To: to, Relation: "uses", Evidence: "resolved"}, pos)
}

func (e *goEmitter) unresolved(from string, x ast.Node, reason string) {
	start, end := e.l.fset.Position(x.Pos()), e.l.fset.Position(x.End())
	text := ""
	if src := e.l.src[start.Filename]; start.Offset < end.Offset && end.Offset <= len(src) {
		text = strings.Join(strings.Fields(string(src[start.Offset:end.Offset])), " ")
	}
	if len(text) > 120 {
		text = text[:120]
	}
	e.out = append(e.out, irLine{Kind: "unresolved", From: from, Text: text, Reason: reason, File: e.file, Range: e.rng(x.Pos(), x.Pos())})
}

var routerPackages = map[string]bool{"net/http": true, "github.com/gin-gonic/gin": true, "github.com/labstack/echo/v4": true, "github.com/go-chi/chi/v5": true,
	"github.com/gorilla/mux": true, "github.com/gofiber/fiber/v2": true, "github.com/julienschmidt/httprouter": true}
var routeVerbs = map[string]string{"GET": "GET", "POST": "POST", "PUT": "PUT", "DELETE": "DELETE", "PATCH": "PATCH", "HEAD": "HEAD", "OPTIONS": "OPTIONS",
	"Get": "GET", "Post": "POST", "Put": "PUT", "Delete": "DELETE", "Patch": "PATCH", "Head": "HEAD", "Options": "OPTIONS",
	"Handle": "ANY", "HandleFunc": "ANY", "Any": "ANY"}

// refs walks a function body or an initializer: calls, references to declared things, and HTTP route registrations.
func (e *goEmitter) refs(body ast.Node, from string) {
	callee := map[*ast.Ident]bool{}
	inline := map[*ast.FuncLit]bool{} // route handlers written in place, analyzed as symbols of their own
	isInline := func(n ast.Node) bool { fl, ok := n.(*ast.FuncLit); return ok && inline[fl] }
	ast.Inspect(body, func(n ast.Node) bool {
		if isInline(n) {
			return false
		}
		if as, ok := n.(*ast.AssignStmt); ok {
			e.routeGroups(as)
		}
		if call, ok := n.(*ast.CallExpr); ok {
			id, fl := e.call(call, from)
			if id != nil {
				callee[id] = true
			}
			if fl != nil {
				inline[fl] = true
			}
		}
		return true
	})
	ast.Inspect(body, func(n ast.Node) bool {
		if isInline(n) {
			return false
		}
		if id, ok := n.(*ast.Ident); ok && !callee[id] {
			e.identUse(id, from)
		}
		return true
	})
}

// call records one call. It returns the identifier naming the callee, if the call counts as using it, and the
// handler of a route the call registers in place.
func (e *goEmitter) call(call *ast.CallExpr, from string) (*ast.Ident, *ast.FuncLit) {
	fun, id := goCallee(call)
	switch obj := e.p.info.Uses[id].(type) {
	case *types.Func:
		to := e.l.objID(obj)
		if to == "" { // a method of an anonymous interface or a local function: nothing to name
			return id, nil
		}
		e.ref(irLine{From: from, To: to, Relation: "calls", Evidence: "resolved"}, call.Pos())
		return id, e.route(call, obj, from)
	case *types.Builtin, *types.TypeName, *types.PkgName:
		return nil, nil // built-in or a conversion: not a call into code
	}
	if reason := goUnresolvedCall(e.p.info, fun, id); reason != "" {
		e.unresolved(from, call, reason)
	}
	return id, nil
}

// goCallee is the called expression without parentheses and type arguments, and the identifier that names it.
func goCallee(call *ast.CallExpr) (ast.Expr, *ast.Ident) {
	fun := ast.Unparen(call.Fun)
	for {
		if ix, ok := fun.(*ast.IndexExpr); ok {
			fun = ix.X
		} else if ix, ok := fun.(*ast.IndexListExpr); ok {
			fun = ix.X
		} else {
			break
		}
	}
	return fun, goNameIdent(fun)
}

// goNameIdent is the identifier of a name or of a qualified name, or nil.
func goNameIdent(x ast.Expr) *ast.Ident {
	switch x := x.(type) {
	case *ast.Ident:
		return x
	case *ast.SelectorExpr:
		return x.Sel
	}
	return nil
}

// goUnresolvedCall is why a call that is not to a declared function cannot be resolved, or "" when it hides nothing.
func goUnresolvedCall(info *types.Info, fun ast.Expr, id *ast.Ident) string {
	if _, isLit := fun.(*ast.FuncLit); isLit {
		return ""
	}
	// A local variable holding a function (a closure defined a few lines up, a cancel func) stays inside this
	// function: its body is already attributed here, so the call hides nothing from the graph.
	if v, ok := info.Uses[id].(*types.Var); ok && v.Kind() == types.LocalVar {
		return ""
	}
	tv := info.Types[fun]
	if tv.IsType() {
		return "" // conversion to an unnamed or generic type
	}
	if tv.Type == nil || tv.Type == types.Typ[types.Invalid] {
		return "missing-module"
	}
	if _, ok := tv.Type.Underlying().(*types.Signature); ok {
		return "dynamic-call" // a function value: the target is only known at run time
	}
	return ""
}

// identUse records a reference to a declared type, constant, function, field or package-level variable.
func (e *goEmitter) identUse(id *ast.Ident, from string) {
	switch obj := e.p.info.Uses[id].(type) {
	case *types.TypeName, *types.Const, *types.Func:
		e.use(from, e.l.objID(obj), id.Pos())
	case *types.Var:
		if obj.IsField() || (obj.Pkg() != nil && obj.Parent() == obj.Pkg().Scope()) {
			e.use(from, e.l.objID(obj), id.Pos())
		}
	}
}

// route recognizes mux.HandleFunc("GET /x", h), r.GET("/x", h) and the like on known router types.
// A handler given as a function literal becomes a symbol of its own (returned so the caller analyzes its body under
// that symbol), which gives every endpoint its own call graph.
func (e *goEmitter) route(call *ast.CallExpr, fn *types.Func, from string) *ast.FuncLit {
	e.routeScope(call, fn)
	via := goRouteVia(e.p.info, call, fn)
	if via == "" {
		return nil
	}
	if sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
		verb, pattern, _ := strings.Cut(via, " ")
		via = verb + " " + path.Clean(e.routePrefix(sel.X)+pattern)
	}
	last := ast.Unparen(call.Args[len(call.Args)-1])
	fl, ok := last.(*ast.FuncLit)
	if !ok {
		e.ref(irLine{From: from, To: e.handler(last, from), Via: via, Relation: "routes", Evidence: "declared"}, call.Pos())
		return nil
	}
	sep := "#"
	if strings.Contains(from, "#") {
		sep = "~"
	}
	id := from + sep + strings.TrimRight(routeIDChars.ReplaceAllString(via, "_"), "_")
	container := goID(e.p.path, strings.ReplaceAll(path.Base(e.file), ".", "_"))
	e.symbol(irLine{ID: id, Type: "method", Parent: container, Range: e.rng(fl.Pos(), fl.End())}, map[string]any{"kind": "route", "modifiers": []string{}, "params": []any{},
		"annotations": []map[string]any{{"name": "route", "args": map[string]any{}}}, "m": goBodyMetrics(fl.Body), "flow": (&goFlow{l: e.l}).list(fl.Body.List)})
	e.ref(irLine{From: from, To: id, Via: via, Relation: "routes", Evidence: "declared"}, call.Pos())
	e.refs(fl.Body, id)
	return fl
}

// Route groups. A router value made by Group("/api"), PathPrefix("/api") or Route("/api", ...) registers its routes
// under that prefix. The prefix is followed through chained calls, local variables and the router parameter of a
// function literal given to Route or Group.
// shortcut: inside one function only; a group passed to another function as an argument registers there without its
// prefix. Follow the call when endpoints of such code are reported short.

// routePrefix is the prefix of the router value x, "" when there is none or it is not known.
func (e *goEmitter) routePrefix(x ast.Expr) string {
	switch x := ast.Unparen(x).(type) {
	case *ast.Ident:
		return e.prefix[e.p.info.Uses[x]]
	case *ast.CallExpr:
		sel, ok := ast.Unparen(x.Fun).(*ast.SelectorExpr)
		fn, _ := e.p.info.Uses[goNameIdent(x.Fun)].(*types.Func)
		if !ok || fn == nil || fn.Pkg() == nil || !routerPackages[fn.Pkg().Path()] {
			return ""
		}
		switch fn.Name() {
		case "Group", "PathPrefix", "Route":
			return e.routePrefix(sel.X) + e.routeConst(x)
		case "Subrouter", "With", "Use", "Methods", "Host", "Schemes": // the same router, narrowed
			return e.routePrefix(sel.X)
		}
	}
	return ""
}

// routeConst is the first argument of call when it is a constant path, else "".
func (e *goEmitter) routeConst(call *ast.CallExpr) string {
	if len(call.Args) == 0 {
		return ""
	}
	if tv, ok := e.p.info.Types[call.Args[0]]; ok && tv.Value != nil && tv.Value.Kind() == constant.String && strings.HasPrefix(constant.StringVal(tv.Value), "/") {
		return constant.StringVal(tv.Value)
	}
	return ""
}

// routeGroups remembers the prefix of router values an assignment stores: g := r.Group("/api").
func (e *goEmitter) routeGroups(as *ast.AssignStmt) {
	if len(as.Lhs) != len(as.Rhs) {
		return
	}
	for i, rhs := range as.Rhs {
		id, ok := as.Lhs[i].(*ast.Ident)
		if p := e.routePrefix(rhs); ok && p != "" {
			obj := e.p.info.Defs[id]
			if obj == nil {
				obj = e.p.info.Uses[id]
			}
			e.setPrefix(obj, p)
		}
	}
}

// routeScope handles r.Route("/api", func(r chi.Router) { ... }) and r.Group(func(r chi.Router) { ... }): inside the
// literal, its router parameter stands for the group.
func (e *goEmitter) routeScope(call *ast.CallExpr, fn *types.Func) {
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || (fn.Name() != "Route" && fn.Name() != "Group") || fn.Pkg() == nil || !routerPackages[fn.Pkg().Path()] || len(call.Args) == 0 {
		return
	}
	fl, ok := ast.Unparen(call.Args[len(call.Args)-1]).(*ast.FuncLit)
	if !ok || len(fl.Type.Params.List) != 1 || len(fl.Type.Params.List[0].Names) != 1 {
		return
	}
	if p := e.routePrefix(sel.X) + e.routeConst(call); p != "" {
		e.setPrefix(e.p.info.Defs[fl.Type.Params.List[0].Names[0]], p)
	}
}

func (e *goEmitter) setPrefix(obj types.Object, p string) {
	if obj == nil {
		return
	}
	if e.prefix == nil {
		e.prefix = map[types.Object]string{}
	}
	e.prefix[obj] = p
}

// goRouteVia is the "VERB /path" a call registers when it is a route registration on a known router, or "".
func goRouteVia(info *types.Info, call *ast.CallExpr, fn *types.Func) string {
	verb, ok := routeVerbs[fn.Name()]
	if !ok || fn.Pkg() == nil || !routerPackages[fn.Pkg().Path()] || len(call.Args) < 2 {
		return ""
	}
	tv, ok := info.Types[call.Args[0]]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return ""
	}
	verb, pattern := goRouteVerb(verb, constant.StringVal(tv.Value))
	if !strings.HasPrefix(pattern, "/") {
		return ""
	}
	return verb + " " + path.Clean(pattern)
}

// goRouteVerb takes the method out of a net/http pattern like "GET /path".
func goRouteVerb(verb, pattern string) (string, string) {
	if m, rest, found := strings.Cut(pattern, " "); found && routeVerbs[m] != "" && strings.HasPrefix(rest, "/") {
		return m, rest
	}
	return verb, pattern
}

// handler is the function a route is registered with, or from when it is not a declared function.
func (e *goEmitter) handler(h ast.Expr, from string) string {
	id := goNameIdent(h)
	if f, ok := e.p.info.Uses[id].(*types.Func); ok && id != nil {
		if hid := e.l.objID(f); hid != "" {
			return hid
		}
	}
	return from
}

var routeIDChars = regexp.MustCompile(`[^A-Za-z0-9]+`)

// goComplexity mirrors the Java adapter's measure: 1 + if, for, case, select case, && and ||.
type goComplexity struct{ cc, max, stmts int }

func (c *goComplexity) block(n ast.Node, depth int) {
	if n == nil {
		return
	}
	c.max = max(c.max, depth)
	ast.Inspect(n, func(x ast.Node) bool { return x == n || c.node(x, depth) })
}

// node measures one node inside a block at depth; false when it measured the node's children itself.
func (c *goComplexity) node(x ast.Node, depth int) bool {
	if c.control(x, depth) {
		return false // walked by the control structure itself
	}
	switch s := x.(type) {
	case *ast.BinaryExpr:
		if s.Op == token.LAND || s.Op == token.LOR {
			c.cc++
		}
	case ast.Stmt:
		if _, isBlock := s.(*ast.BlockStmt); !isBlock {
			c.stmts++
		}
	}
	return true
}

// control measures a branching construct and its body; false for anything else.
func (c *goComplexity) control(x ast.Node, depth int) bool {
	switch s := x.(type) {
	case *ast.IfStmt:
		c.ifStmt(s, depth)
	case *ast.ForStmt:
		c.loop(s.Cond, s.Body, depth)
	case *ast.RangeStmt:
		c.loop(s.X, s.Body, depth)
	case *ast.SwitchStmt:
		c.expr(s.Tag)
		c.cases(s.Body, depth)
	case *ast.TypeSwitchStmt:
		c.cases(s.Body, depth)
	case *ast.SelectStmt:
		c.cases(s.Body, depth)
	case *ast.FuncLit:
		c.block(s.Body, depth+1)
	default:
		return false
	}
	return true
}

func (c *goComplexity) ifStmt(s *ast.IfStmt, depth int) {
	c.cc++
	c.stmts++
	c.expr(s.Init)
	c.expr(s.Cond)
	c.block(s.Body, depth+1)
	if _, elseIf := s.Else.(*ast.IfStmt); elseIf {
		c.block(&ast.BlockStmt{List: []ast.Stmt{s.Else}}, depth)
	} else {
		c.block(s.Else, depth+1)
	}
}

func (c *goComplexity) loop(cond ast.Expr, body *ast.BlockStmt, depth int) {
	c.cc++
	c.stmts++
	c.expr(cond)
	c.block(body, depth+1)
}

// cases measures the body of a switch, type switch or select.
func (c *goComplexity) cases(body *ast.BlockStmt, depth int) {
	c.stmts++
	c.max = max(c.max, depth+1)
	for _, cl := range body.List {
		switch cl := cl.(type) {
		case *ast.CaseClause:
			if len(cl.List) > 0 {
				c.cc++
			}
			c.block(&ast.BlockStmt{List: cl.Body}, depth+1)
		case *ast.CommClause:
			if cl.Comm != nil {
				c.cc++
			}
			c.block(&ast.BlockStmt{List: cl.Body}, depth+1)
		}
	}
}

func (c *goComplexity) expr(n ast.Node) {
	if n == nil {
		return
	}
	ast.Inspect(n, func(x ast.Node) bool {
		if b, ok := x.(*ast.BinaryExpr); ok && (b.Op == token.LAND || b.Op == token.LOR) {
			c.cc++
		}
		if fl, ok := x.(*ast.FuncLit); ok {
			c.block(fl.Body, 1)
			return false
		}
		return true
	})
}

// goFlow is the control-flow outline of a body: the statement tree the report draws as a flowchart.
type goFlow struct {
	l *goLoader
	n int // nodes so far, capped like the other adapters
}

const flowCap = 400

func (f *goFlow) text(from, to token.Pos) string {
	a, b := f.l.fset.Position(from), f.l.fset.Position(to)
	src := f.l.src[a.Filename]
	if a.Offset >= b.Offset || b.Offset > len(src) {
		return ""
	}
	t := strings.Join(strings.Fields(string(src[a.Offset:b.Offset])), " ")
	if r := []rune(t); len(r) > 120 {
		t = string(r[:120]) + "…"
	}
	return t
}

func (f *goFlow) list(stmts []ast.Stmt) []map[string]any {
	out := []map[string]any{}
	for _, s := range stmts {
		if f.n >= flowCap {
			if f.n == flowCap {
				out = append(out, map[string]any{"k": "s", "t": "…"})
				f.n++
			}
			break
		}
		if n := f.stmt(s); n != nil {
			out = append(out, n)
		}
	}
	return out
}

func (f *goFlow) node(k string, s ast.Node, t string) map[string]any {
	f.n++
	n := map[string]any{"k": k, "l": f.l.fset.Position(s.Pos()).Line}
	if t != "" {
		n["t"] = t
	}
	return n
}

func (f *goFlow) put(n map[string]any, key string, v []map[string]any) {
	if len(v) > 0 {
		n[key] = v
	}
}

// nested is a node of kind k whose body is stmts.
func (f *goFlow) nested(k string, s ast.Node, t string, stmts []ast.Stmt) map[string]any {
	n := f.node(k, s, t)
	f.put(n, "b", f.list(stmts))
	return n
}

// head is the text of a statement up to its body.
func (f *goFlow) head(s ast.Node, body *ast.BlockStmt) string {
	return strings.TrimSpace(f.text(s.Pos(), body.Lbrace))
}

func (f *goFlow) stmt(s ast.Stmt) map[string]any {
	if _, empty := s.(*ast.EmptyStmt); empty {
		return nil
	}
	if n, ok := f.compound(s); ok {
		return n
	}
	return f.simple(s)
}

// compound is a statement with a body of its own: the chart nests it.
func (f *goFlow) compound(s ast.Stmt) (map[string]any, bool) {
	switch s := s.(type) {
	case *ast.BlockStmt:
		return f.nested("block", s, "", s.List), true
	case *ast.LabeledStmt:
		return f.nested("block", s, s.Label.Name+":", []ast.Stmt{s.Stmt}), true
	case *ast.IfStmt:
		return f.ifStmt(s), true
	case *ast.ForStmt:
		return f.nested("loop", s, f.head(s, s.Body), s.Body.List), true
	case *ast.RangeStmt:
		return f.nested("loop", s, f.head(s, s.Body), s.Body.List), true
	case *ast.SwitchStmt:
		return f.switchStmt(s, strings.TrimSpace(strings.TrimPrefix(f.text(s.Pos(), s.Body.Lbrace), "switch")), s.Body), true
	case *ast.TypeSwitchStmt:
		return f.switchStmt(s, strings.TrimSpace(strings.TrimPrefix(f.text(s.Pos(), s.Body.Lbrace), "switch")), s.Body), true
	case *ast.SelectStmt:
		return f.switchStmt(s, "select", s.Body), true
	}
	return nil, false
}

// simple is a statement without a body: a jump, a panic, or a plain statement.
func (f *goFlow) simple(s ast.Stmt) map[string]any {
	switch s := s.(type) {
	case *ast.ReturnStmt:
		return f.node("return", s, f.text(s.Pos(), s.End()))
	case *ast.BranchStmt:
		if s.Tok == token.BREAK || s.Tok == token.CONTINUE { // "break", "continue"
			return f.node(s.Tok.String(), s, f.text(s.Pos(), s.End()))
		}
	case *ast.ExprStmt:
		if goIsPanic(s.X) {
			return f.node("throw", s, f.text(s.Pos(), s.End()))
		}
	}
	return f.node("s", s, f.text(s.Pos(), s.End()))
}

func goIsPanic(x ast.Expr) bool {
	c, ok := x.(*ast.CallExpr)
	if !ok {
		return false
	}
	id, ok := c.Fun.(*ast.Ident)
	return ok && id.Name == "panic"
}

func (f *goFlow) ifStmt(s *ast.IfStmt) map[string]any {
	t := f.text(s.Cond.Pos(), s.Cond.End())
	if s.Init != nil {
		t = f.text(s.Init.Pos(), s.Init.End()) + "; " + t
	}
	n := f.nested("if", s, t, s.Body.List)
	switch el := s.Else.(type) {
	case *ast.IfStmt:
		f.put(n, "e", f.list([]ast.Stmt{el}))
	case *ast.BlockStmt:
		f.put(n, "e", f.list(el.List))
	}
	return n
}

// switchStmt is the node of a switch, type switch or select, with one child per case while the cap allows.
func (f *goFlow) switchStmt(s ast.Stmt, t string, body *ast.BlockStmt) map[string]any {
	n := f.node("switch", s, t)
	var cases []map[string]any
	for _, cl := range body.List {
		if f.n >= flowCap {
			break
		}
		cases = append(cases, f.caseClause(cl))
	}
	f.put(n, "c", cases)
	return n
}

func (f *goFlow) caseClause(cl ast.Stmt) map[string]any {
	var label string
	var stmts []ast.Stmt
	switch cl := cl.(type) {
	case *ast.CaseClause:
		label, stmts = "default", cl.Body
		if len(cl.List) > 0 {
			label = "case " + f.text(cl.List[0].Pos(), cl.List[len(cl.List)-1].End())
		}
	case *ast.CommClause:
		label, stmts = "default", cl.Body
		if cl.Comm != nil {
			label = "case " + f.text(cl.Comm.Pos(), cl.Comm.End())
		}
	}
	c := f.node("", cl, label)
	delete(c, "k")
	f.put(c, "b", f.list(stmts))
	return c
}

// goLineCounts classifies lines the same way the Java adapter does; a line with code and a comment is code.
func goLineCounts(src []byte) (lines, code, comment, blank int) {
	inBlock, inRaw := false, false
	for _, line := range strings.Split(string(src), "\n") {
		lines++
		var hasCode, hasComment bool
		hasCode, hasComment, inBlock, inRaw = goLineScan(line, inBlock, inRaw)
		switch {
		case hasCode:
			code++
		case hasComment:
			comment++
		default:
			blank++
		}
	}
	if n := len(src); n > 0 && src[n-1] == '\n' { // the final newline does not start a line
		lines--
		blank--
	}
	return
}

// goLineScan reads one line that starts inside a block comment or a raw string or neither, and returns whether it
// holds code and a comment, and what the next line starts inside.
func goLineScan(line string, inBlock, inRaw bool) (hasCode, hasComment, blockAfter, rawAfter bool) {
	hasCode, hasComment = inRaw, inBlock
	for i := 0; i < len(line); {
		switch rest := line[i:]; {
		case inBlock:
			i, inBlock = goLineSkip(line, i, "*/")
		case inRaw:
			i, inRaw = goLineSkip(line, i, "`")
		case strings.HasPrefix(rest, "//"):
			return hasCode, true, inBlock, inRaw
		case strings.HasPrefix(rest, "/*"):
			inBlock, hasComment, i = true, true, i+2
		case rest[0] == '`':
			inRaw, hasCode, i = true, true, i+1
		case rest[0] == '"' || rest[0] == '\'':
			hasCode, i = true, goLineSkipQuoted(line, i)
		default:
			hasCode = hasCode || strings.IndexByte(" \t\r", rest[0]) < 0
			i++
		}
	}
	return hasCode, hasComment, inBlock, inRaw
}

// goLineSkip moves past the next end marker from i; still is true when the line ends first.
func goLineSkip(line string, i int, end string) (next int, still bool) {
	j := strings.Index(line[i:], end)
	if j < 0 {
		return len(line), true
	}
	return i + j + len(end), false
}

// goLineSkipQuoted moves past the string or rune literal that starts at i, or to the end of the line.
func goLineSkipQuoted(line string, i int) int {
	q := line[i]
	for j := i + 1; j < len(line); j++ {
		if line[j] == '\\' {
			j++
		} else if line[j] == q {
			return j + 1
		}
	}
	return len(line)
}
