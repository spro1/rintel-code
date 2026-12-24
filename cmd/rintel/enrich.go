package main

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Rows written by enrich are recomputed on every scan, so its source does not need to be part of the scan version.

type annotation struct {
	Name string
	Args map[string][]string
}

type symAttrs struct {
	Kind        string
	Modifiers   []string
	Annotations []annotation
	Type        string
	Initialized bool
	Synthetic   string
	Returns     string
	M           struct{ CC int }
	Params      []struct {
		Name, Type  string
		Annotations []annotation
	}
}

type sym struct {
	id, typ, parent, file string
	line                  int
	a                     symAttrs
}

func simpleName(q string) string { return q[strings.LastIndex(q, ".")+1:] }

// findAnn matches by simple name: without a classpath the adapter cannot always give the FQN.
func findAnn(as []annotation, names ...string) *annotation {
	for i := range as {
		for _, n := range names {
			if simpleName(as[i].Name) == n {
				return &as[i]
			}
		}
	}
	return nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func annValues(a *annotation, keys ...string) []string {
	for _, k := range keys {
		if v := a.Args[k]; len(v) > 0 {
			return v
		}
	}
	return nil
}

// clean bounds repository-controlled strings before they reach agents (prompt-injection surface).
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return cut(s, 200)
}

// cut shortens s to at most n bytes without splitting a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

const maxHierarchyTargets = 5

type injection struct {
	candidates []string
	evidence   string
}

type enrichDep struct {
	src, dst, via, rel, file, ev string
	line                         int
}

type enrichRoute struct {
	method, path, handler, file, ev string
	line                            int
}

type injPoint struct{ typ, name, qualifier string }

// enricher holds the facts of one scan that the enrich phases share.
type enricher struct {
	tx            *sql.Tx
	scan          int64
	stmt          *sql.Stmt
	syms          map[string]*sym
	children      map[string][]*sym
	calls         []enrichDep
	routes        []enrichRoute
	callsFrom     map[string][]enrichDep
	supers        map[string][]string
	overriders    map[string][]string // method -> methods overriding it
	beanName      map[string]string
	beans         []string
	factoryParams map[string][]injPoint
	inject        map[string]map[string]injection // bean class -> injected type -> targets
}

// enrich derives framework relations (Spring beans, DI targets, endpoints) from the adapter facts of one scan.
// It is recomputed from scratch on every scan. shortcut: meta-annotations (custom stereotypes) are not followed.
func enrich(tx *sql.Tx, scan int64) error {
	e := &enricher{tx: tx, scan: scan, syms: map[string]*sym{}, children: map[string][]*sym{}, callsFrom: map[string][]enrichDep{},
		supers: map[string][]string{}, overriders: map[string][]string{}, beanName: map[string]string{},
		factoryParams: map[string][]injPoint{}, inject: map[string]map[string]injection{}}
	if err := e.loadSymbols(); err != nil {
		return err
	}
	if err := e.loadDeps(); err != nil {
		return err
	}
	e.stereotypeBeans()
	e.factoryBeans()
	sort.Strings(e.beans)

	stmt, err := tx.Prepare(`INSERT INTO dependencies VALUES (?,?,?,?,?,?,?,?,?,'enrich')`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	e.stmt = stmt

	if err := e.injections(); err != nil {
		return err
	}
	if err := e.dispatchCalls(); err != nil {
		return err
	}
	if err := e.writeRoutes(); err != nil {
		return err
	}
	return e.declaredEndpoints()
}

func (e *enricher) loadSymbols() error {
	var row sym
	var attrs string
	return queryAll(e.tx, `SELECT id, type, COALESCE(parent,''), COALESCE(file,''), COALESCE(l1,0), COALESCE(attrs,'{}') FROM symbols WHERE scan_id=? AND external=0 ORDER BY id`,
		[]any{e.scan}, []any{&row.id, &row.typ, &row.parent, &row.file, &row.line, &attrs}, func() {
			s := &sym{id: row.id, typ: row.typ, parent: row.parent, file: row.file, line: row.line}
			json.Unmarshal([]byte(attrs), &s.a)
			e.syms[s.id] = s
			e.children[s.parent] = append(e.children[s.parent], s)
		})
}

func (e *enricher) loadDeps() error {
	var d enrichDep
	return queryAll(e.tx, `SELECT src, dst, via, relation, COALESCE(file,''), COALESCE(line,0), evidence_level FROM dependencies WHERE scan_id=? AND origin='adapter' ORDER BY src, line, dst`,
		[]any{e.scan}, []any{&d.src, &d.dst, &d.via, &d.rel, &d.file, &d.line, &d.ev}, func() {
			switch d.rel {
			case "routes": // an adapter saw a router registration: via carries "METHOD /path"
				if method, path, ok := strings.Cut(d.via, " "); ok {
					e.routes = append(e.routes, enrichRoute{method, path, d.dst, d.file, d.ev, d.line})
				}
			case "calls":
				e.calls = append(e.calls, d)
				e.callsFrom[d.src] = append(e.callsFrom[d.src], d)
			case "extends", "implements":
				e.supers[d.src] = append(e.supers[d.src], d.dst)
			case "overrides":
				e.overriders[d.dst] = append(e.overriders[d.dst], d.src)
			}
		})
}

// assignable reports whether class c is t or extends/implements it, transitively.
func (e *enricher) assignable(c, t string, seen map[string]bool) bool {
	if c == t {
		return true
	}
	if seen[c] {
		return false
	}
	seen[c] = true
	for _, s := range e.supers[c] {
		if e.assignable(s, t, seen) {
			return true
		}
	}
	return false
}

// stereotypeBeans registers classes annotated as Spring components (and Spring Data repositories) as beans.
func (e *enricher) stereotypeBeans() {
	for id, s := range e.syms {
		if s.typ != "class" {
			continue
		}
		st := e.stereotype(id, s)
		if st == nil {
			continue
		}
		name := simpleName(strings.TrimPrefix(id, "java:"))
		name = strings.ToLower(name[:1]) + name[1:]
		if v := annValues(st, "value"); len(v) > 0 && v[0] != "" {
			name = v[0]
		}
		e.beanName[id] = name
		e.beans = append(e.beans, id)
	}
}

func (e *enricher) stereotype(id string, s *sym) *annotation {
	st := findAnn(s.a.Annotations, "Component", "Service", "Repository", "Controller", "RestController", "Configuration", "Mapper", "FeignClient")
	if st == nil && s.a.Kind == "interface" { // Spring Data repositories are beans without a stereotype
		for _, sup := range e.supers[id] {
			if strings.HasSuffix(sup, "Repository") && e.syms[sup] == nil {
				st = &annotation{}
			}
		}
	}
	return st
}

// factoryBeans handles @Bean factory methods: the bean is the declared return type, or what the method constructs.
func (e *enricher) factoryBeans() {
	for _, id := range sortedKeys(e.syms) {
		m := e.syms[id]
		b := findAnn(m.a.Annotations, "Bean")
		if m.typ != "method" || b == nil {
			continue
		}
		for _, c := range sortedKeys(e.factoryMade(id, m)) {
			if _, ok := e.beanName[c]; ok {
				continue
			}
			e.beanName[c] = fqnOf(id)[strings.LastIndex(fqnOf(id), ".")+1:]
			if v := annValues(b, "value", "name"); len(v) > 0 && v[0] != "" {
				e.beanName[c] = v[0]
			}
			e.beans = append(e.beans, c)
		}
		for _, p := range m.a.Params {
			e.factoryParams[m.parent] = append(e.factoryParams[m.parent], injPoint{p.Type, p.Name, ""})
		}
	}
}

// factoryMade returns the classes a @Bean method m (id) produces.
func (e *enricher) factoryMade(id string, m *sym) map[string]bool {
	ret := "java:" + m.a.Returns
	made := map[string]bool{}
	if c := e.syms[ret]; c != nil && c.a.Kind == "class" && !contains(c.a.Modifiers, "abstract") {
		made[ret] = true
	}
	for _, d := range e.callsFrom[id] {
		if c := strings.SplitN(d.dst, "#", 2); strings.HasPrefix(c[len(c)-1], "<init>") && e.syms[c[0]] != nil && e.assignable(c[0], ret, map[string]bool{}) {
			made[c[0]] = true
		}
	}
	return made
}

// ---- injection points ----
func (e *enricher) injections() error {
	for _, c := range e.beans {
		cls := e.syms[c]
		for _, p := range e.injectionPoints(c, cls) {
			if err := e.injectPoint(c, cls, p); err != nil {
				return err
			}
		}
	}
	return nil
}

func qualifierOf(as []annotation) string {
	if q := findAnn(as, "Qualifier", "Named"); q != nil && len(annValues(q, "value")) > 0 {
		return annValues(q, "value")[0]
	}
	return ""
}

// injectionPoints lists the fields, constructor parameters and @Bean factory parameters of bean c that Spring injects.
func (e *enricher) injectionPoints(c string, cls *sym) []injPoint {
	var points []injPoint
	required := findAnn(cls.a.Annotations, "RequiredArgsConstructor") != nil
	all := findAnn(cls.a.Annotations, "AllArgsConstructor") != nil
	var ctors []*sym
	for _, m := range e.children[c] {
		switch {
		case m.typ == "field" && !contains(m.a.Modifiers, "static"):
			if findAnn(m.a.Annotations, "Autowired", "Inject", "Resource") != nil || all ||
				(required && contains(m.a.Modifiers, "final") && !m.a.Initialized) {
				points = append(points, injPoint{m.a.Type, simpleName(strings.Replace(m.id, "#", ".", 1)), qualifierOf(m.a.Annotations)})
			}
		case m.typ == "constructor" && m.a.Synthetic == "":
			ctors = append(ctors, m)
		}
	}
	points = append(points, ctorPoints(ctors)...)
	return append(points, e.factoryParams[c]...)
}

// ctorPoints: Spring injects the only constructor, or the ones marked @Autowired/@Inject.
func ctorPoints(ctors []*sym) []injPoint {
	var points []injPoint
	for _, m := range ctors {
		if len(ctors) == 1 || findAnn(m.a.Annotations, "Autowired", "Inject") != nil {
			for _, p := range m.a.Params {
				points = append(points, injPoint{p.Type, p.Name, qualifierOf(p.Annotations)})
			}
		}
	}
	return points
}

// candidates returns the beans assignable to type t, narrowed the way Spring disambiguates.
func (e *enricher) candidates(t string, p injPoint) []string {
	var cands []string
	for _, b := range e.beans {
		if e.assignable(b, t, map[string]bool{}) {
			cands = append(cands, b)
		}
	}
	narrow := func(keep func(b string) bool) {
		if len(cands) < 2 {
			return
		}
		var out []string
		for _, b := range cands {
			if keep(b) {
				out = append(out, b)
			}
		}
		if len(out) > 0 {
			cands = out
		}
	}
	if p.qualifier != "" {
		narrow(func(b string) bool { return e.beanName[b] == p.qualifier })
	}
	narrow(func(b string) bool { return findAnn(e.syms[b].a.Annotations, "Primary") != nil })
	narrow(func(b string) bool { return e.beanName[b] == p.name }) // Spring's fallback: parameter/field name as qualifier
	return cands
}

func (e *enricher) injectPoint(c string, cls *sym, p injPoint) error {
	t := "java:" + p.typ
	cands := e.candidates(t, p)
	if len(cands) == 0 {
		return nil
	}
	inj := injection{cands, "resolved"}
	rule := "spring-di"
	if len(cands) > 1 {
		inj.evidence, rule = "heuristic", "spring-di-multiple-candidates"
	}
	if e.inject[c] == nil {
		e.inject[c] = map[string]injection{}
	}
	if _, dup := e.inject[c][t]; dup {
		return nil
	}
	e.inject[c][t] = inj
	for _, b := range cands {
		if _, err := e.stmt.Exec(e.scan, c, b, t, "injects", inj.evidence, rule, cls.file, cls.line); err != nil {
			return err
		}
	}
	return nil
}

// ---- calls through an injected type reach the implementation ----
func (e *enricher) dispatchCalls() error {
	for _, d := range e.calls {
		i := strings.Index(d.dst, "#")
		if i < 0 {
			continue
		}
		t := d.via
		if t == "" {
			t = d.dst[:i]
		}
		inj, ok := e.inject[strings.SplitN(d.src, "#", 2)[0]][t]
		var err error
		if ok {
			err = e.injectedCall(d, t, d.dst[i:], inj)
		} else {
			err = e.hierarchyCall(d, t)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// hierarchyCall is the fallback without DI knowledge: every override is a possible target, hence heuristic.
func (e *enricher) hierarchyCall(d enrichDep, t string) error {
	var targets []string
	for _, o := range e.overriders[d.dst] {
		if d.via == "" || e.assignable(strings.SplitN(o, "#", 2)[0], d.via, map[string]bool{}) {
			targets = append(targets, o)
		}
	}
	sort.Strings(targets)
	if len(targets) > maxHierarchyTargets { // a widely implemented interface: listing every implementation is noise, not an answer
		return nil
	}
	for _, o := range targets {
		if _, err := e.stmt.Exec(e.scan, d.src, o, t, "calls", "heuristic", "class-hierarchy", d.file, d.line); err != nil {
			return err
		}
	}
	return nil
}

// injectedCall links a call through injected type t to member (e.g. "#m()") of each injected candidate.
func (e *enricher) injectedCall(d enrichDep, t, member string, inj injection) error {
	rule := "spring-di"
	if inj.evidence == "heuristic" {
		rule = "spring-di-multiple-candidates"
	}
	for _, b := range inj.candidates {
		target := b + member
		if b == t || e.syms[target] == nil {
			continue
		}
		if _, err := e.stmt.Exec(e.scan, d.src, target, t, "calls", inj.evidence, rule, d.file, d.line); err != nil {
			return err
		}
	}
	return nil
}

func (e *enricher) writeRoutes() error {
	for _, r := range e.routes {
		if _, err := e.tx.Exec(`INSERT INTO api_endpoints VALUES (?,?,?,?,?,?,?)`, e.scan, r.method, clean(r.path), r.handler, r.ev, r.file, r.line); err != nil {
			return err
		}
	}
	return nil
}

// ---- REST endpoints ----
var httpMethod = map[string]string{"GetMapping": "GET", "PostMapping": "POST", "PutMapping": "PUT", "DeleteMapping": "DELETE", "PatchMapping": "PATCH"}

func (e *enricher) declaredEndpoints() error {
	for _, c := range e.beans {
		cls := e.syms[c]
		if findAnn(cls.a.Annotations, "Controller", "RestController") == nil {
			continue
		}
		prefixes := []string{""}
		if a := findAnn(cls.a.Annotations, "RequestMapping"); a != nil {
			if v := annValues(a, "value", "path"); len(v) > 0 {
				prefixes = v
			}
		}
		for _, m := range e.children[c] {
			if err := e.methodEndpoints(m, prefixes); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *enricher) methodEndpoints(m *sym, prefixes []string) error {
	a := findAnn(m.a.Annotations, "GetMapping", "PostMapping", "PutMapping", "DeleteMapping", "PatchMapping", "RequestMapping")
	if m.typ != "method" || a == nil {
		return nil
	}
	methods := []string{httpMethod[simpleName(a.Name)]}
	if methods[0] == "" {
		methods = annValues(a, "method")
		if len(methods) == 0 {
			methods = []string{"ANY"}
		}
	}
	paths := annValues(a, "value", "path")
	if len(paths) == 0 {
		paths = []string{""}
	}
	for _, pre := range prefixes {
		for _, p := range paths {
			path := "/" + strings.Trim(strings.Trim(pre, "/")+"/"+strings.Trim(p, "/"), "/")
			for _, hm := range methods {
				if _, err := e.tx.Exec(`INSERT INTO api_endpoints VALUES (?,?,?,?,'declared',NULL,NULL)`, e.scan, simpleName(hm), clean(path), m.id); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
