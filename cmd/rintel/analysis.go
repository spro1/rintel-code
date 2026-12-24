package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Structure analysis shared by the CLI, MCP and the report: the class and package dependency graphs, cycles,
// and the checks. Everything is derived from one scan, so every surface gives the same answer.

type gnode struct {
	id, typ, parent, file string
	l1, l2                int
	ext, test             bool
	kind, role, synthetic string
	annotated, abstract   bool
	public                bool
	cc                    int    // cyclomatic complexity of a method body, 0 without one
	gen                   bool   // generated code: not held to the checks, not drawn by default
	top                   *gnode // outermost class (Go/TS/Python: named type or file container)
	in, out               []*gedge
}

type gedge struct {
	src, dst      *gnode
	rel, evidence string
}

type graph struct {
	scan  int64
	nodes map[string]*gnode
	order []*gnode
	edges []*gedge
	blind map[*gnode]bool // classes with a type analysis could not resolve: "overrides nothing" is unprovable there
}

func (q *Q) loadGraph(scan int64) (*graph, error) {
	g := &graph{scan: scan, nodes: map[string]*gnode{}, blind: map[*gnode]bool{}}
	if err := q.loadGraphNodes(g); err != nil {
		return nil, err
	}
	g.linkTops()
	if err := q.loadGraphEdges(g); err != nil {
		return nil, err
	}
	g.inferRepositories()
	return g, q.loadBlindClasses(g)
}

func (q *Q) loadGraphNodes(g *graph) error {
	rows, err := q.db.Query(`SELECT id, type, COALESCE(parent,''), COALESCE(file,''), COALESCE(l1,0), COALESCE(l2,0), external, COALESCE(attrs,'{}') FROM symbols WHERE scan_id=? ORDER BY id`, g.scan)
	if err != nil {
		return err
	}
	defer rows.Close()
	kinds := map[string][2]bool{} // test, generated: asked once per file, not once per symbol
	for rows.Next() {
		n := &gnode{}
		var attrs string
		if err := rows.Scan(&n.id, &n.typ, &n.parent, &n.file, &n.l1, &n.l2, &n.ext, &attrs); err != nil {
			return err
		}
		var a symAttrs
		json.Unmarshal([]byte(attrs), &a)
		n.kind, n.synthetic, n.role, n.abstract, n.public = a.Kind, a.Synthetic, roleOf(a.Annotations), contains(a.Modifiers, "abstract"), contains(a.Modifiers, "public")
		n.cc, n.annotated = a.M.CC, calledAnnotated(a.Annotations)
		k, ok := kinds[n.file]
		if !ok {
			k = [2]bool{testPath.MatchString(n.file), generatedPath.MatchString(n.file)}
			kinds[n.file] = k
		}
		n.test, n.gen = k[0], k[1]
		g.nodes[n.id] = n
		g.order = append(g.order, n)
	}
	return nil
}

// linkTops sets each node's outermost class.
func (g *graph) linkTops() {
	for _, n := range g.order {
		if n.ext {
			continue
		}
		for x := n; x != nil; x = g.nodes[x.parent] {
			if x.typ == "class" {
				n.top = x
			}
		}
	}
}

func (q *Q) loadGraphEdges(g *graph) error {
	var s, d, rel, ev string
	return queryAll(q.db, `SELECT src, dst, relation, evidence_level FROM dependencies WHERE scan_id=? ORDER BY src, dst, relation`, []any{g.scan}, []any{&s, &d, &rel, &ev}, func() {
		if a, b := g.nodes[s], g.nodes[d]; a != nil && b != nil {
			e := &gedge{a, b, rel, ev}
			g.edges = append(g.edges, e)
			a.out, b.in = append(a.out, e), append(b.in, e)
		}
	})
}

// inferRepositories marks Spring Data style repositories, which carry no stereotype.
func (g *graph) inferRepositories() {
	for _, n := range g.order {
		if n.typ == "class" && n.role == "" && n.kind == "interface" {
			for _, e := range n.out {
				if e.rel == "extends" && strings.HasSuffix(e.dst.id, "Repository") {
					n.role = "repository"
				}
			}
		}
	}
}

func (q *Q) loadBlindClasses(g *graph) error {
	rows, err := q.db.Query(`SELECT DISTINCT src FROM unresolved_refs WHERE scan_id=? AND reason='missing-type'`, g.scan)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		rows.Scan(&s)
		if n := g.nodes[s]; n != nil && n.top != nil {
			g.blind[n.top] = true
		}
	}
	return rows.Err()
}

// pkgName is the package a class belongs to: the Java or Go package, or the directory for file-based languages.
func pkgName(id string) string {
	q := id[strings.Index(id, ":")+1:]
	i := strings.LastIndex(q, ".")
	if i < 0 {
		return ""
	}
	q = q[:i]
	if fileScoped(id) {
		if j := strings.LastIndex(q, "/"); j >= 0 {
			return q[:j]
		}
		return "."
	}
	return q
}

// fileScoped tells the languages whose IDs start with the file path, so that the package is the directory: TypeScript,
// Python and the tree-sitter languages. Java and Go IDs start with the package.
func fileScoped(id string) bool {
	return !strings.HasPrefix(id, "java:") && !strings.HasPrefix(id, "go:")
}

// ---- dependencies ----

type ClassDep struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Count int    `json:"count" jsonschema:"references from one class to the other"`
}

type PackageDep struct {
	From    string     `json:"from"`
	To      string     `json:"to"`
	Count   int        `json:"count" jsonschema:"references between classes of the two packages"`
	InCycle bool       `json:"in_cycle,omitempty" jsonschema:"true when the two packages are part of the same dependency cycle"`
	Classes []ClassDep `json:"classes,omitempty" jsonschema:"the class pairs behind this dependency, strongest first; only with detail"`
}

type DepsResult struct {
	Scan          ScanInfo     `json:"scan"`
	Packages      []string     `json:"packages"`
	Dependencies  []PackageDep `json:"dependencies" jsonschema:"package A depends on package B; production code only unless tests were requested"`
	PackageCycles [][]string   `json:"package_cycles" jsonschema:"groups of packages that depend on each other in a loop"`
	ClassCycles   [][]string   `json:"class_cycles" jsonschema:"groups of classes that reference each other in a loop"`
}

type classGraph struct {
	classes []*gnode
	dep     map[[2]*gnode]int
}

func (g *graph) classDeps(tests bool) *classGraph {
	cg := &classGraph{dep: map[[2]*gnode]int{}}
	for _, n := range g.order {
		if !n.ext && n.typ == "class" && n.top == n && n.counted(tests) {
			cg.classes = append(cg.classes, n)
		}
	}
	for _, e := range g.edges {
		if e.classDep(tests) {
			cg.dep[[2]*gnode{e.src.top, e.dst.top}]++
		}
	}
	return cg
}

// counted tells whether a class takes part in the dependency graph: test and generated code only when tests are asked for.
func (n *gnode) counted(tests bool) bool { return tests || !(n.test || n.gen) }

// classDep tells whether the edge is a dependency between two different counted top-level classes.
func (e *gedge) classDep(tests bool) bool {
	a, b := e.src.top, e.dst.top
	if e.rel == "overrides" || a == nil || b == nil || a == b {
		return false
	}
	return a.counted(tests) && b.counted(tests)
}

// cycles returns the strongly connected components with more than one member (Tarjan), each sorted, largest first.
func cycles[T comparable](nodes []T, edges [][2]T, name func(T) string) [][]string {
	adj := map[T][]T{}
	for _, e := range edges {
		adj[e[0]] = append(adj[e[0]], e[1])
	}
	index, low := map[T]int{}, map[T]int{}
	on := map[T]bool{}
	var stack []T
	var out [][]string
	n := 0
	var visit func(v T)
	visit = func(v T) {
		index[v], low[v] = n, n
		n++
		stack = append(stack, v)
		on[v] = true
		for _, w := range adj[v] {
			if _, seen := index[w]; !seen {
				visit(w)
				low[v] = min(low[v], low[w])
			} else if on[w] {
				low[v] = min(low[v], index[w])
			}
		}
		if low[v] == index[v] {
			if comp := popComponent(&stack, on, v, name); len(comp) > 1 {
				out = append(out, comp)
			}
		}
	}
	for _, v := range nodes {
		if _, seen := index[v]; !seen {
			visit(v)
		}
	}
	sortCycles(out)
	return out
}

// popComponent pops the strongly connected component rooted at v off the Tarjan stack, names sorted.
func popComponent[T comparable](stack *[]T, on map[T]bool, v T, name func(T) string) []string {
	var comp []string
	for {
		w := (*stack)[len(*stack)-1]
		*stack = (*stack)[:len(*stack)-1]
		on[w] = false
		comp = append(comp, name(w))
		if w == v {
			break
		}
	}
	sort.Strings(comp)
	return comp
}

// sortCycles orders cycles largest first, then by name.
func sortCycles(out [][]string) {
	sort.SliceStable(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i][0] < out[j][0]
	})
}

// classCycleEdges leaves out Go source files: in Go the package is the unit, and its files using each other's
// declarations is not a cycle anyone can or should break. Go types, and files in other languages (modules), stay.
func classCycleEdges(edges [][2]*gnode) [][2]*gnode {
	goFile := func(n *gnode) bool { return n.kind == "file" && strings.HasPrefix(n.id, "go:") }
	var out [][2]*gnode
	for _, e := range edges {
		if !goFile(e[0]) && !goFile(e[1]) {
			out = append(out, e)
		}
	}
	return out
}

func (g *graph) deps(tests, detail bool) *DepsResult {
	cg := g.classDeps(tests)
	r := &DepsResult{Packages: []string{}, Dependencies: []PackageDep{}, PackageCycles: [][]string{}, ClassCycles: [][]string{}}
	pkgs := map[string]bool{}
	for _, c := range cg.classes {
		pkgs[pkgName(c.id)] = true
	}
	r.Packages = sortedKeys(pkgs)
	pd := map[[2]string]*PackageDep{}
	var cedges [][2]*gnode
	for k, n := range cg.dep {
		cedges = append(cedges, k)
		a, b := pkgName(k[0].id), pkgName(k[1].id)
		if a == b {
			continue
		}
		d := pd[[2]string{a, b}]
		if d == nil {
			d = &PackageDep{From: a, To: b}
			pd[[2]string{a, b}] = d
		}
		d.Count += n
		if detail {
			d.Classes = append(d.Classes, ClassDep{k[0].id, k[1].id, n})
		}
	}
	sort.Slice(cedges, func(i, j int) bool {
		return cedges[i][0].id+"\x00"+cedges[i][1].id < cedges[j][0].id+"\x00"+cedges[j][1].id
	})
	var pedges [][2]string
	for k := range pd {
		pedges = append(pedges, k)
	}
	sort.Slice(pedges, func(i, j int) bool { return pedges[i][0]+"\x00"+pedges[i][1] < pedges[j][0]+"\x00"+pedges[j][1] })
	if c := cycles(r.Packages, pedges, func(s string) string { return s }); c != nil {
		r.PackageCycles = c
	}
	if c := cycles(cg.classes, classCycleEdges(cedges), func(n *gnode) string { return n.id }); c != nil {
		r.ClassCycles = c
	}
	r.addPackageDeps(pd, pedges)
	return r
}

// addPackageDeps appends the package dependencies in pedges order, marked when both ends share a package cycle.
func (r *DepsResult) addPackageDeps(pd map[[2]string]*PackageDep, pedges [][2]string) {
	comp := map[string]int{}
	for i, c := range r.PackageCycles {
		for _, p := range c {
			comp[p] = i + 1
		}
	}
	for _, k := range pedges {
		d := pd[k]
		d.InCycle = comp[d.From] != 0 && comp[d.From] == comp[d.To]
		sort.Slice(d.Classes, func(i, j int) bool {
			if d.Classes[i].Count != d.Classes[j].Count {
				return d.Classes[i].Count > d.Classes[j].Count
			}
			return d.Classes[i].From+d.Classes[i].To < d.Classes[j].From+d.Classes[j].To
		})
		r.Dependencies = append(r.Dependencies, *d)
	}
}

func (q *Q) Deps(tests, detail bool) (*DepsResult, error) {
	si, err := q.scanInfo()
	if err != nil {
		return nil, err
	}
	g, err := q.loadGraph(si.ID)
	if err != nil {
		return nil, err
	}
	r := g.deps(tests, detail)
	r.Scan = si
	return r, nil
}

// ---- checks ----

type Finding struct {
	Rule      string  `json:"rule"`
	Severity  string  `json:"severity" jsonschema:"warning: a rule was broken; note: a candidate worth a look, found with static relations only"`
	Symbol    string  `json:"symbol,omitempty"`
	File      string  `json:"file,omitempty"`
	Line      int     `json:"line,omitempty"`
	Message   string  `json:"message"`
	CWE       string  `json:"cwe,omitempty"`
	Value     float64 `json:"value,omitempty"`
	Threshold float64 `json:"threshold,omitempty"`
}

type RuleSummary struct {
	ID        string  `json:"id"`
	Severity  string  `json:"severity"`
	Title     string  `json:"title"`
	Category  string  `json:"category" jsonschema:"security or quality"`
	Domain    string  `json:"domain" jsonschema:"security, complexity, design, dead-code or testing"`
	CWE       string  `json:"cwe,omitempty"`
	Fix       string  `json:"fix,omitempty" jsonschema:"how to fix what this rule reports"`
	Count     int     `json:"count"`
	Threshold float64 `json:"threshold,omitempty"`
}

type CheckResult struct {
	Scan          ScanInfo      `json:"scan"`
	ScanWarnings  []string      `json:"scan_warnings,omitempty" jsonschema:"what the scan could not analyze, or read from syntax only: the rules saw less of that code"`
	Rules         []RuleSummary `json:"rules" jsonschema:"every enabled rule with how many findings it produced"`
	Findings      []Finding     `json:"findings" jsonschema:"production code only; grouped by rule, worst first"`
	Dependencies  *DepCheck     `json:"dependency_check,omitempty" jsonschema:"present when known vulnerabilities in dependencies were looked up"`
	Disabled      []string      `json:"disabled,omitempty" jsonschema:"rules switched off in .ri/config.json: their findings are not in this result"`
	Debt          *Debt         `json:"debt" jsonschema:"technical debt ratio and grade of the whole repository's production code"`
	Warnings      int           `json:"warnings"`
	Notes         int           `json:"notes"`
	Accepted      int           `json:"accepted,omitempty" jsonschema:"findings left out of this result because .ri/baseline.json accepts them"`
	BaselineFixed int           `json:"baseline_fixed,omitempty" jsonschema:"findings .ri/baseline.json accepts that are no longer in the code"`
}

// Thresholds are the defaults; .ri/config.json can change them.
type Thresholds struct {
	CC        int `json:"cc"`
	MethodLOC int `json:"method_loc"`
	Nesting   int `json:"nesting"`
	Params    int `json:"params"`
	WMC       int `json:"wmc"`
	ClassLOC  int `json:"class_loc"`
	CBO       int `json:"cbo"`
	LCOM      int `json:"lcom"`
}

var defaultThresholds = Thresholds{CC: 10, MethodLOC: 60, Nesting: 4, Params: 5, WMC: 50, ClassLOC: 500, CBO: 14, LCOM: 1}

var ruleTitles = map[string]string{
	"vulnerable-dependency":     "Dependency version with a known vulnerability",
	"hardcoded-secret":          "Password, key or token written in the source",
	"sql-concatenation":         "SQL built by joining strings",
	"tls-verification-disabled": "TLS certificate verification switched off",
	"unsafe-deserialization":    "Deserialization that can run code",
	"dynamic-code":              "String run as code",
	"weak-crypto":               "Broken hash or cipher (review)",
	"command-execution":         "External command started (review)",
	"html-injection":            "String put into the page as HTML (review)",
	"complex-method":            "Method with high cyclomatic complexity",
	"long-method":               "Long method",
	"deep-nesting":              "Deeply nested control flow",
	"many-parameters":           "Method with many parameters",
	"large-class":               "Large class",
	"high-coupling":             "Class coupled to many others",
	"low-cohesion":              "Class doing unrelated things",
	"god-class":                 "God class: complex, using other classes' data, incohesive",
	"package-cycle":             "Package dependency cycle",
	"class-cycle":               "Class dependency cycle",
	"layer-violation":           "Lower layer depending on a higher one",
	"layer-skip":                "Controller using a repository directly",
	"unreferenced-method":       "Method nothing references (candidate)",
	"test-only-code":            "Production code only tests use (candidate)",
	"untested-class":            "Class no test reaches (candidate)",
}

var ruleOrder = []string{"hardcoded-secret", "sql-concatenation", "tls-verification-disabled", "unsafe-deserialization", "dynamic-code",
	"weak-crypto", "command-execution", "html-injection", "complex-method", "long-method", "deep-nesting", "many-parameters", "god-class", "large-class", "high-coupling", "low-cohesion",
	"package-cycle", "class-cycle", "layer-violation", "layer-skip", "unreferenced-method", "test-only-code", "untested-class"}

// ruleDomain groups the rules by what kind of problem they find.
var ruleDomain = map[string]string{
	"vulnerable-dependency": "security", "hardcoded-secret": "security", "sql-concatenation": "security", "tls-verification-disabled": "security",
	"unsafe-deserialization": "security", "dynamic-code": "security", "weak-crypto": "security", "command-execution": "security", "html-injection": "security",
	"complex-method": "complexity", "long-method": "complexity", "deep-nesting": "complexity", "many-parameters": "complexity",
	"god-class": "design", "large-class": "design", "high-coupling": "design", "low-cohesion": "design", "package-cycle": "design", "class-cycle": "design",
	"layer-violation": "design", "layer-skip": "design", "unreferenced-method": "dead-code", "test-only-code": "dead-code", "untested-class": "testing",
}

// Security notes are places to review: the call is legitimate in itself and only wrong with outside input or a security use.
var noteRules = map[string]bool{"weak-crypto": true, "command-execution": true, "html-injection": true, "unreferenced-method": true, "test-only-code": true, "untested-class": true, "layer-skip": true}

var (
	accessorName = regexp.MustCompile(`^(get|set|is)[A-Z]`)
	layers       = map[string]int{"controller": 0, "service": 1, "repository": 2, "entity": 3}
)

func memberName(id string) string {
	s := id
	if i := strings.Index(s, "("); i >= 0 {
		s = s[:i]
	}
	return s[strings.LastIndexAny(s, "#.")+1:]
}

func (q *Q) Checks() (*CheckResult, error) {
	m, err := q.Metrics()
	if err != nil {
		return nil, err
	}
	return q.checksWith(m)
}

// checksWith runs the checks on metrics the caller already has (the report shows both).
func (q *Q) checksWith(m *Metrics) (*CheckResult, error) {
	si, err := q.scanInfo()
	if err != nil {
		return nil, err
	}
	cfg := loadConfig(q.root)
	if cfg.err != nil { // a scan reports it too, but an index that is up to date is not scanned again
		return nil, cfg.err
	}
	th := cfg.Thresholds
	g, err := q.loadGraph(si.ID)
	if err != nil {
		return nil, err
	}
	r := &CheckResult{Scan: si, Rules: []RuleSummary{}, Findings: []Finding{}, Disabled: cfg.Disable}
	var stats string
	var sr ScanResult
	q.db.QueryRow(`SELECT COALESCE(stats_json,'{}') FROM scans WHERE id=?`, si.ID).Scan(&stats)
	json.Unmarshal([]byte(stats), &sr)
	r.ScanWarnings = sr.Warnings
	by := findings{}
	by.methodMetrics(m.Methods, th)
	by.classMetrics(m.Classes, th)
	d := g.deps(false, false)
	by.cycles(g, d)
	by.layerRules(g)
	by.unusedCode(g)
	cwe := ruleCWE()
	if err := q.securityChecks(by, g, si.ID, cfg, cwe); err != nil {
		return nil, err
	}
	r.summarize(by, cfg, cwe)
	r.Debt = technicalDebt(m, d, r.Findings, th, cfg.Debt)
	return r, nil
}

// findings collects the findings of Checks by rule.
type findings map[string][]Finding

// add files f under its rule; rules that only mark a place to review give notes.
func (by findings) add(f Finding) {
	f.Severity = "warning"
	if noteRules[f.Rule] {
		f.Severity = "note"
	}
	by[f.Rule] = append(by[f.Rule], f)
}

// at records a finding on a graph node that has no measured value.
func (by findings) at(rule string, n *gnode, msg string) {
	by.add(Finding{Rule: rule, Symbol: n.id, File: n.file, Line: n.l1, Message: msg})
}

func (by findings) methodMetrics(ms []MethodMetric, th Thresholds) {
	for _, x := range ms {
		if x.Test || x.Generated {
			continue
		}
		name := short(x.ID)
		over := func(rule string, v, limit int, format string) {
			if v > limit {
				by.add(Finding{Rule: rule, Symbol: x.ID, File: x.File, Line: x.Line, Value: float64(v), Threshold: float64(limit), Message: fmt.Sprintf(format, name, v, limit)})
			}
		}
		over("complex-method", x.CC, th.CC, "%s has cyclomatic complexity %d (limit %d)")
		over("long-method", x.LOC, th.MethodLOC, "%s is %d lines long (limit %d)")
		over("deep-nesting", x.Nesting, th.Nesting, "%s nests control flow %d deep (limit %d)")
		over("many-parameters", x.Params, th.Params, "%s takes %d parameters (limit %d)")
	}
}

func (by findings) classMetrics(cs []ClassMetric, th Thresholds) {
	for _, c := range cs {
		if c.Test || c.Generated {
			continue
		}
		name := short(c.ID)
		f := Finding{Symbol: c.ID, File: c.File, Line: c.Line}
		add := func(rule string, value, threshold float64, msg string) {
			f.Rule, f.Value, f.Threshold, f.Message = rule, value, threshold, msg
			by.add(f)
		}
		if c.WMC > th.WMC || c.LOC > th.ClassLOC {
			add("large-class", float64(c.WMC), float64(th.WMC), fmt.Sprintf("%s has complexity sum %d and %d lines (limits %d and %d)", name, c.WMC, c.LOC, th.WMC, th.ClassLOC))
		}
		if isGodClass(c) {
			add("god-class", float64(c.WMC), 47, fmt.Sprintf("%s has complexity sum %d, uses %d fields of other classes and %.0f%% of its method pairs share a field (limits 47, 5, 33%%)", name, c.WMC, c.ATFD, c.TCC*100))
		}
		if c.CBO > th.CBO {
			add("high-coupling", float64(c.CBO), float64(th.CBO), fmt.Sprintf("%s is coupled to %d classes (limit %d)", name, c.CBO, th.CBO))
		}
		if c.LCOM > th.LCOM {
			add("low-cohesion", float64(c.LCOM), float64(th.LCOM), fmt.Sprintf("%s falls into %d groups of methods that share nothing", name, c.LCOM))
		}
	}
}

// cycleText names the members of a cycle, at most six of them.
func cycleText(ids []string, f func(string) string) string {
	var out []string
	for i, id := range ids {
		if i == 6 {
			out = append(out, fmt.Sprintf("+%d more", len(ids)-6))
			break
		}
		out = append(out, f(id))
	}
	return strings.Join(out, " ⇄ ")
}

func (by findings) cycles(g *graph, d *DepsResult) {
	for _, c := range d.PackageCycles {
		by.add(Finding{Rule: "package-cycle", Value: float64(len(c)), Message: "packages depend on each other in a loop: " + cycleText(c, func(s string) string { return s })})
	}
	for _, c := range d.ClassCycles {
		n := g.nodes[c[0]]
		by.add(Finding{Rule: "class-cycle", Symbol: c[0], File: n.file, Line: n.l1, Value: float64(len(c)), Message: "classes reference each other in a loop: " + cycleText(c, short)})
	}
}

// sortedPairs lists the dependent class pairs in a stable order.
func sortedPairs(cg *classGraph) [][2]*gnode {
	var pairs [][2]*gnode
	for k := range cg.dep {
		pairs = append(pairs, k)
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i][0].id+pairs[i][1].id < pairs[j][0].id+pairs[j][1].id })
	return pairs
}

func (by findings) layerRules(g *graph) {
	cg := g.classDeps(false)
	hasService := false
	for _, c := range cg.classes {
		hasService = hasService || c.role == "service"
	}
	for _, k := range sortedPairs(cg) {
		a, b := k[0], k[1]
		la, oka := layers[a.role]
		lb, okb := layers[b.role]
		if !oka || !okb {
			continue
		}
		if la > lb {
			by.at("layer-violation", a, fmt.Sprintf("%s (%s) depends on %s (%s)", short(a.id), a.role, short(b.id), b.role))
		} else if a.role == "controller" && b.role == "repository" && hasService {
			by.at("layer-skip", a, fmt.Sprintf("%s uses %s directly although the repository has a service layer", short(a.id), short(b.id)))
		}
	}
}

// testTouched returns the classes some test references, directly or through a member.
// testTouched is every class that test code reaches: directly, or through the calls and uses of what it reaches,
// as `rintel impact` follows them. A helper type run only through the public API is tested too.
func testTouched(g *graph) map[*gnode]bool {
	touched, seen := map[*gnode]bool{}, testReach(g)
	for n := range seen {
		if !n.test && n.top != nil {
			touched[n.top] = true
		}
	}
	return touched
}

// testReach is test code and everything its calls and uses lead to.
func testReach(g *graph) map[*gnode]bool {
	seen := map[*gnode]bool{}
	var todo []*gnode
	for _, n := range g.order {
		if n.test {
			seen[n] = true
			todo = append(todo, n)
		}
	}
	for len(todo) > 0 {
		n := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, e := range n.out {
			if d := e.dst; !seen[d] && !d.ext && e.rel != "overrides" { // overrides points up, against the way calls run
				seen[d] = true
				todo = append(todo, d)
			}
		}
	}
	return seen
}

// ownCode tells whether n is hand-written production code inside a class or file.
func ownCode(n *gnode) bool {
	return !n.ext && !n.test && !n.gen && n.top != nil
}

func (by findings) unusedCode(g *graph) {
	touched := testTouched(g)
	for _, n := range g.order {
		if !ownCode(n) {
			continue
		}
		switch {
		case n.typ == "method":
			by.unusedMethod(g, n)
		case n.typ == "class" && n.top == n && !strings.HasPrefix(n.kind, "annotation"):
			if !touched[n] {
				by.at("untested-class", n, short(n.id)+" is not reached by any test, directly or through calls")
			}
		}
	}
}

// implicitlyCalled tells whether a method name is called by convention (accessors, entry points, dunder methods).
func implicitlyCalled(name string) bool {
	return accessorName.MatchString(name) || name == "main" || name == "init" || name == "default" || strings.HasPrefix(name, "__") || strings.HasPrefix(name, "~") // ~T: a C++ destructor
}

// unusedCandidate tells whether method n may be reported as unused at all.
func unusedCandidate(g *graph, n *gnode) bool {
	if n.synthetic != "" || n.annotated || n.abstract || g.blind[n.top] || strings.HasPrefix(n.top.kind, "annotation") || implicitlyCalled(memberName(n.id)) {
		return false
	}
	// Go: an exported name is the package's API, meant for callers this repository may not contain. Like the Go
	// tools, only unexported declarations are reported as unused.
	return !strings.HasPrefix(n.id, "go:") || !n.public
}

func (by findings) unusedMethod(g *graph, n *gnode) {
	if !unusedCandidate(g, n) {
		return
	}
	prod, test, overrides := 0, 0, false
	for _, e := range n.in {
		if e.src == n {
			continue
		}
		if e.src.test {
			test++
		} else {
			prod++
		}
	}
	for _, e := range n.out {
		overrides = overrides || e.rel == "overrides"
	}
	if prod > 0 || overrides {
		return
	}
	if test > 0 {
		by.at("test-only-code", n, short(n.id)+" is only referenced from tests")
	} else {
		by.at("unreferenced-method", n, short(n.id)+" is not referenced anywhere analysis can see")
	}
}

// ruleCWE maps each security rule to its CWE id.
func ruleCWE() map[string]string {
	cwe := map[string]string{}
	for _, sr := range securityRules {
		cwe[sr.id] = sr.cwe
	}
	return cwe
}

// indexedPaths lists the files of the scan.
func (q *Q) indexedPaths(scan int64) ([]string, error) {
	var paths []string
	rows, err := q.db.Query(`SELECT path FROM files WHERE scan_id=? ORDER BY path`, scan)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p string
		rows.Scan(&p)
		paths = append(paths, p)
	}
	rows.Close()
	return paths, nil
}

func (q *Q) securityChecks(by findings, g *graph, scan int64, cfg *Config, cwe map[string]string) error {
	paths, err := q.indexedPaths(scan)
	if err != nil {
		return err
	}
	inFile := nodesByFile(g)
	for _, rel := range repoFiles(q.root) { // settings files are not in the index, and leak secrets more often than code does
		if secLang(rel) == "conf" && !cfg.excluded(rel) {
			paths = append(paths, rel)
		}
	}
	for _, f := range securityFindings(q.root, paths) {
		if in := innermost(inFile[f.File], f.Line); in != nil {
			f.Symbol = in.id
			f.Message = short(in.id) + ": " + f.Message
		}
		f.CWE = cwe[f.Rule]
		by.add(f)
	}
	return nil
}

// nodesByFile groups the repository's symbols that have a line range by file.
func nodesByFile(g *graph) map[string][]*gnode {
	inFile := map[string][]*gnode{}
	for _, n := range g.order {
		if !n.ext && n.l1 > 0 && n.typ != "file" {
			inFile[n.file] = append(inFile[n.file], n)
		}
	}
	return inFile
}

// innermost returns the smallest symbol around the line, so a finding can be followed to its callers.
func innermost(ns []*gnode, line int) *gnode {
	var in *gnode
	for _, n := range ns {
		if n.l1 <= line && line <= n.l2 && (in == nil || n.l2-n.l1 <= in.l2-in.l1) {
			in = n
		}
	}
	return in
}

// summarize lists the enabled rules in ruleOrder with their findings, worst first.
func (r *CheckResult) summarize(by findings, cfg *Config, cwe map[string]string) {
	off := map[string]bool{}
	for _, id := range cfg.Disable {
		off[id] = true
	}
	th := cfg.Thresholds
	limit := map[string]float64{"complex-method": float64(th.CC), "long-method": float64(th.MethodLOC), "deep-nesting": float64(th.Nesting), "many-parameters": float64(th.Params),
		"large-class": float64(th.WMC), "high-coupling": float64(th.CBO), "low-cohesion": float64(th.LCOM)}
	for _, id := range ruleOrder {
		if off[id] {
			continue
		}
		fs := by[id]
		sort.SliceStable(fs, func(i, j int) bool { return fs[i].Value > fs[j].Value })
		sev := "warning"
		if noteRules[id] {
			sev = "note"
			r.Notes += len(fs)
		} else {
			r.Warnings += len(fs)
		}
		cat := "quality"
		if cwe[id] != "" {
			cat = "security"
		}
		r.Rules = append(r.Rules, RuleSummary{ID: id, Severity: sev, Title: ruleTitles[id], Category: cat, Domain: ruleDomain[id], CWE: cwe[id], Fix: ruleFix[id][0], Count: len(fs), Threshold: limit[id]})
		r.Findings = append(r.Findings, fs...)
	}
}
