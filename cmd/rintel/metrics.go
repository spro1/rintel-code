package main

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

// Code metrics, computed from the same facts as everything else. Definitions are the textbook ones
// (McCabe, Chidamber-Kemerer, Martin); each field's doc says exactly what is counted here.

type MethodMetric struct {
	ID         string `json:"id"`
	File       string `json:"file"`
	Line       int    `json:"line"`
	Test       bool   `json:"test,omitempty"`
	Generated  bool   `json:"generated,omitempty" jsonschema:"written by a tool (build output, protobuf, ...); left out by default like test code"`
	LOC        int    `json:"loc" jsonschema:"lines from the first to the last line of the declaration"`
	CC         int    `json:"cc" jsonschema:"cyclomatic complexity: 1 + if, loop, case, catch, ?:, && and ||"`
	Nesting    int    `json:"nesting" jsonschema:"deepest nesting of control structures"`
	Statements int    `json:"statements"`
	Params     int    `json:"params"`
	CalledBy   int    `json:"called_by" jsonschema:"call sites that reach this method"`
	Calls      int    `json:"calls" jsonschema:"call sites inside this method"`
}

type ClassMetric struct {
	ID        string  `json:"id"`
	Kind      string  `json:"kind"`
	Package   string  `json:"package"`
	File      string  `json:"file"`
	Line      int     `json:"line"`
	Test      bool    `json:"test,omitempty"`
	Generated bool    `json:"generated,omitempty" jsonschema:"written by a tool (build output, protobuf, ...); left out by default like test code"`
	LOC       int     `json:"loc"`
	Methods   int     `json:"methods" jsonschema:"declared methods and constructors, generated ones excluded"`
	Fields    int     `json:"fields"`
	WMC       int     `json:"wmc" jsonschema:"weighted methods per class: sum of the methods' cyclomatic complexity"`
	MaxCC     int     `json:"max_cc"`
	AvgCC     float64 `json:"avg_cc"`
	CBO       int     `json:"cbo" jsonschema:"coupling between objects: other repository classes this class references or is referenced by"`
	RFC       int     `json:"rfc" jsonschema:"response for class: its methods plus the distinct methods they call"`
	DIT       int     `json:"dit" jsonschema:"depth of inheritance tree, counting superclasses outside the repository as one level"`
	NOC       int     `json:"noc" jsonschema:"direct subclasses and implementers in the repository"`
	LCOM      int     `json:"lcom" jsonschema:"LCOM4: groups of methods (getters and setters excluded) that share no field and do not call each other; 1 is cohesive, 0 means not applicable"`
	FanIn     int     `json:"fan_in" jsonschema:"repository classes that reference this class"`
	FanOut    int     `json:"fan_out" jsonschema:"repository classes this class references"`
	ATFD      int     `json:"atfd" jsonschema:"access to foreign data: fields of other repository classes this class reads or writes, directly or through their getters and setters"`
	TCC       float64 `json:"tcc" jsonschema:"tight class cohesion: share of method pairs (accessors excluded) that use a common field; 1 when the class has fewer than two such methods"`
}

type PackageMetric struct {
	Name         string  `json:"name"`
	Classes      int     `json:"classes"`
	LOC          int     `json:"loc"`
	Methods      int     `json:"methods"`
	AvgCC        float64 `json:"avg_cc"`
	MaxCC        int     `json:"max_cc"`
	Ca           int     `json:"ca" jsonschema:"afferent coupling: classes outside the package that depend on it"`
	Ce           int     `json:"ce" jsonschema:"efferent coupling: classes outside the package it depends on"`
	Instability  float64 `json:"instability" jsonschema:"Ce / (Ca + Ce)"`
	Abstractness float64 `json:"abstractness" jsonschema:"interfaces and abstract classes / classes"`
	Distance     float64 `json:"distance" jsonschema:"distance from the main sequence: |abstractness + instability - 1|"`
}

type FileMetric struct {
	Path      string `json:"path"`
	Test      bool   `json:"test,omitempty"`
	Generated bool   `json:"generated,omitempty" jsonschema:"written by a tool (build output, protobuf, ...); left out by default like test code"`
	Lines     int    `json:"lines"`
	Code      int    `json:"code"`
	Comment   int    `json:"comment"`
	Blank     int    `json:"blank"`
}

type Metrics struct {
	Scan     ScanInfo        `json:"scan"`
	Classes  []ClassMetric   `json:"classes"`
	Methods  []MethodMetric  `json:"methods"`
	Packages []PackageMetric `json:"packages" jsonschema:"production code only"`
	Files    []FileMetric    `json:"files"`
}

// test directories, Go test files, JS/TS spec files, pytest files
// generatedPath matches code a tool wrote: build output kept for type resolution, protobuf and similar generators.
// Like test code it is analyzed (calls into it must resolve) but left out of metrics, checks and graphs by default:
// nobody maintains it by hand, and it would bury the code people do maintain.
var generatedPath = regexp.MustCompile(`(^|/)(build|target)/generated[^/]*/|(^|/)(generated|gen|__generated__)/|\.pb(\.gw)?\.go$|_gen\.go$|_generated\.go$|\.(gen|generated)\.[cm]?[jt]sx?$|_pb2(_grpc)?\.pyi?$`)

var testPath = regexp.MustCompile(`(^|/)(src/)?tests?/|(^|/)__tests__/|(^|/)e2e/|_test\.go$|\.(test|spec)\.[cm]?[jt]sx?$|(^|/)test_[^/]*\.py$|_test\.py$|(^|/)conftest\.py$`)
var accessor = regexp.MustCompile(`#(get|set|is)[A-Z]\w*\(`)

func round2(f float64) float64 { return math.Round(f*100) / 100 }

type mNode struct {
	id, typ, parent, file string
	l1, l2                int
	ext, method           bool // method: a real (non-synthetic) method or constructor
	aux                   bool // in a test or generated file
	pk                    string
	a                     struct {
		Kind      string
		Modifiers []string
		Synthetic string
		Params    []json.RawMessage
		M         struct{ CC, Nest, Stmts int }
	}
	top *mNode // outermost class
}

func (n *mNode) pkg() string {
	q := n.id[strings.Index(n.id, ":")+1:]
	i := strings.LastIndex(q, ".")
	if i < 0 {
		return ""
	}
	q = q[:i]
	if fileScoped(n.id) { // the ID names the file; the package is its directory
		if j := strings.LastIndex(q, "/"); j >= 0 {
			return q[:j]
		}
		return "."
	}
	return q
}

type mEdge struct {
	src, dst *mNode
	rel      string
}

type classAcc struct {
	methods, fields, wmc, maxCC int
	coupled, in, out            map[*mNode]bool
	called                      map[*mNode]bool // distinct methods called, for RFC
	sub                         int
	supers                      []*mNode
	link                        map[*mNode]*mNode // union-find over methods, for LCOM4
	own                         []*mNode
	foreign                     map[*mNode]bool // other classes' fields and accessors used, for ATFD
}

func (a *classAcc) find(x *mNode) *mNode {
	if p, ok := a.link[x]; ok && p != x {
		r := a.find(p)
		a.link[x] = r
		return r
	}
	a.link[x] = x
	return x
}

func (a *classAcc) addMember(n *mNode) {
	switch {
	case n.method:
		cc := max(n.a.M.CC, 1)
		a.methods++
		a.wmc += cc
		a.maxCC = max(a.maxCC, cc)
		// plain accessors would make every data class look incohesive: each touches only its own field
		if n.typ == "method" && !accessor.MatchString(n.id) {
			a.own = append(a.own, n)
		}
	case n.typ == "field" && n.a.Synthetic == "":
		a.fields++
	}
}

// cohere joins methods by a call between them and records which methods use which field.
func (a *classAcc) cohere(e mEdge, fieldUsers map[*mNode][]*mNode) {
	if e.rel == "calls" && e.src.typ == "method" && e.dst.typ == "method" {
		a.link[a.find(e.src)] = a.find(e.dst)
	} else if e.rel == "uses" && e.src.typ == "method" && e.dst.typ == "field" {
		fieldUsers[e.dst] = append(fieldUsers[e.dst], e.src)
	}
}

func (a *classAcc) lcom4() int {
	groups := map[*mNode]bool{}
	for _, mth := range a.own {
		groups[a.find(mth)] = true
	}
	return len(groups)
}

func (a *classAcc) tcc(usesField map[*mNode]map[*mNode]bool) float64 {
	k, pairs := len(a.own), 0
	for i := 0; i < k; i++ {
		for j := i + 1; j < k; j++ {
			for f := range usesField[a.own[i]] {
				if usesField[a.own[j]][f] {
					pairs++
					break
				}
			}
		}
	}
	return round2(float64(pairs) / float64(k*(k-1)/2))
}

type pkgAcc struct {
	PackageMetric
	cc, abstract int
	ca, ce       map[*mNode]bool
}

func (p *pkgAcc) add(n *mNode, a *classAcc, c ClassMetric) {
	p.Classes++
	p.LOC += c.LOC
	p.Methods += c.Methods
	p.cc += c.WMC
	p.MaxCC = max(p.MaxCC, c.MaxCC)
	if c.Kind == "interface" || contains(n.a.Modifiers, "abstract") {
		p.abstract++
	}
	p.addForeign(p.ca, a.in)
	p.addForeign(p.ce, a.out)
}

func (p *pkgAcc) addForeign(dst, src map[*mNode]bool) {
	for o := range src {
		if !o.aux && o.pk != p.Name {
			dst[o] = true
		}
	}
}

func (p *pkgAcc) finish() PackageMetric {
	p.Ca, p.Ce = len(p.ca), len(p.ce)
	if p.Methods > 0 {
		p.AvgCC = round2(float64(p.cc) / float64(p.Methods))
	}
	if p.Ca+p.Ce > 0 {
		p.Instability = round2(float64(p.Ce) / float64(p.Ca+p.Ce))
	}
	p.Abstractness = round2(float64(p.abstract) / float64(p.Classes))
	p.Distance = round2(math.Abs(p.Abstractness + p.Instability - 1))
	return p.PackageMetric
}

type metricsRun struct {
	order           []*mNode
	accs            classAccs
	calledBy, calls map[*mNode]int
	fieldUsers      map[*mNode][]*mNode        // field -> methods of the same class that touch it
	usesField       map[*mNode]map[*mNode]bool // method -> fields of its own class it touches, for TCC
	pkgs            map[string]*pkgAcc
}

func (q *Q) Metrics() (*Metrics, error) {
	si, err := q.scanInfo()
	if err != nil {
		return nil, err
	}
	m := &Metrics{Scan: si, Classes: []ClassMetric{}, Methods: []MethodMetric{}, Packages: []PackageMetric{}, Files: []FileMetric{}}
	r := &metricsRun{accs: classAccs{}, calledBy: map[*mNode]int{}, calls: map[*mNode]int{},
		fieldUsers: map[*mNode][]*mNode{}, usesField: map[*mNode]map[*mNode]bool{}, pkgs: map[string]*pkgAcc{}}
	nodes, order, err := q.metricNodes(si.ID)
	if err != nil {
		return nil, err
	}
	r.order = order
	edges, err := q.metricEdges(si.ID, nodes)
	if err != nil {
		return nil, err
	}
	r.accumulateClasses()
	for _, e := range edges {
		r.addEdge(e)
	}
	r.linkFieldUsers()
	r.collect(m)
	for _, name := range sortedKeys(r.pkgs) {
		m.Packages = append(m.Packages, r.pkgs[name].finish())
	}
	sort.SliceStable(m.Classes, func(i, j int) bool { return m.Classes[i].WMC > m.Classes[j].WMC })
	sort.SliceStable(m.Methods, func(i, j int) bool { return m.Methods[i].CC > m.Methods[j].CC })

	rows, err := q.db.Query(`SELECT path, COALESCE(metrics,'') FROM files WHERE scan_id=? AND metrics IS NOT NULL ORDER BY path`, si.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f FileMetric
		var js string
		rows.Scan(&f.Path, &js)
		json.Unmarshal([]byte(js), &f)
		f.Test, f.Generated = testPath.MatchString(f.Path), generatedPath.MatchString(f.Path)
		m.Files = append(m.Files, f)
	}
	sort.SliceStable(m.Files, func(i, j int) bool { return m.Files[i].Code > m.Files[j].Code })
	return m, rows.Err()
}

// metricNodes reads the scan's symbols, in ID order, and links each one to its outermost class.
func (q *Q) metricNodes(scanID int64) (map[string]*mNode, []*mNode, error) {
	rows, err := q.db.Query(`SELECT id, type, COALESCE(parent,''), COALESCE(file,''), COALESCE(l1,0), COALESCE(l2,0), external, COALESCE(attrs,'{}') FROM symbols WHERE scan_id=? ORDER BY id`, scanID)
	if err != nil {
		return nil, nil, err
	}
	nodes := map[string]*mNode{}
	aux := map[string]bool{}
	var order []*mNode
	for rows.Next() {
		n := &mNode{}
		var attrs string
		if err := rows.Scan(&n.id, &n.typ, &n.parent, &n.file, &n.l1, &n.l2, &n.ext, &attrs); err != nil {
			return nil, nil, err
		}
		json.Unmarshal([]byte(attrs), &n.a)
		n.method = (n.typ == "method" || n.typ == "constructor") && n.a.Synthetic == ""
		isAux, seen := aux[n.file] // asked once per file here, not once per edge later
		if !seen {
			isAux = testPath.MatchString(n.file) || generatedPath.MatchString(n.file)
			aux[n.file] = isAux
		}
		n.aux, n.pk = isAux, n.pkg()
		nodes[n.id] = n
		order = append(order, n)
	}
	rows.Close()
	for _, n := range order {
		if n.ext {
			continue
		}
		for x := n; x != nil; x = nodes[x.parent] {
			if x.typ == "class" {
				n.top = x
			}
		}
	}
	return nodes, order, nil
}

func (q *Q) metricEdges(scanID int64, nodes map[string]*mNode) ([]mEdge, error) {
	rows, err := q.db.Query(`SELECT src, dst, relation FROM dependencies WHERE scan_id=?`, scanID)
	if err != nil {
		return nil, err
	}
	var edges []mEdge
	for rows.Next() {
		var s, d, rel string
		rows.Scan(&s, &d, &rel)
		if a, b := nodes[s], nodes[d]; a != nil && b != nil {
			edges = append(edges, mEdge{a, b, rel})
		}
	}
	rows.Close()
	return edges, nil
}

type classAccs map[*mNode]*classAcc

func (accs classAccs) get(c *mNode) *classAcc {
	a := accs[c]
	if a == nil {
		a = &classAcc{coupled: map[*mNode]bool{}, in: map[*mNode]bool{}, out: map[*mNode]bool{}, called: map[*mNode]bool{}, link: map[*mNode]*mNode{}, foreign: map[*mNode]bool{}}
		accs[c] = a
	}
	return a
}

func (r *metricsRun) accumulateClasses() {
	for _, n := range r.order {
		if n.ext || n.top == nil {
			continue
		}
		r.accs.get(n.top).addMember(n)
	}
}

// addEdge feeds one dependency into the call counts, inheritance, cohesion and coupling.
func (r *metricsRun) addEdge(e mEdge) {
	r.countEdge(e)
	st, dt := e.src.top, e.dst.top
	if st == nil || dt == nil || e.rel == "overrides" {
		return
	}
	if st == dt { // cohesion: methods joined by a shared field or a call between them
		r.accs.get(st).cohere(e, r.fieldUsers)
		return
	}
	if (e.rel == "uses" && e.dst.typ == "field") || (e.rel == "calls" && accessor.MatchString(e.dst.id)) {
		r.accs.get(st).foreign[e.dst] = true
	}
	r.accs.get(st).out[dt], r.accs.get(dt).in[st] = true, true
	r.accs.get(st).coupled[dt], r.accs.get(dt).coupled[st] = true, true
}

// countEdge records calls (call sites, RFC) and inheritance (NOC, supertypes for DIT).
func (r *metricsRun) countEdge(e mEdge) {
	st, dt := e.src.top, e.dst.top
	if e.rel == "calls" {
		r.calledBy[e.dst]++
		r.calls[e.src]++
		if st != nil {
			r.accs.get(st).called[e.dst] = true
		}
	}
	if st == nil || st != e.src || (e.rel != "extends" && e.rel != "implements") {
		return
	}
	if dt != nil && dt == e.dst {
		r.accs.get(dt).sub++
	}
	r.accs.get(st).supers = append(r.accs.get(st).supers, e.dst)
}

// linkFieldUsers joins methods that share a field (LCOM4) and indexes method -> fields (TCC).
func (r *metricsRun) linkFieldUsers() {
	for f, users := range r.fieldUsers {
		for _, u := range users {
			if r.usesField[u] == nil {
				r.usesField[u] = map[*mNode]bool{}
			}
			r.usesField[u][f] = true
		}
		a := r.accs.get(f.top)
		for _, u := range users[1:] {
			a.link[a.find(u)] = a.find(users[0])
		}
	}
}

func (accs classAccs) dit(c *mNode, seen map[*mNode]bool) int {
	if seen[c] {
		return 0
	}
	seen[c] = true
	d := 0
	for _, s := range accs.get(c).supers {
		d = max(d, 1)
		if !s.ext {
			d = max(d, 1+accs.dit(s, seen))
		}
	}
	return d
}

func (r *metricsRun) collect(m *Metrics) {
	for _, n := range r.order {
		if n.ext || n.top == nil {
			continue
		}
		test, gen := testPath.MatchString(n.file), generatedPath.MatchString(n.file)
		if n.method {
			m.Methods = append(m.Methods, MethodMetric{ID: n.id, File: n.file, Line: n.l1, Test: test, Generated: gen, LOC: n.l2 - n.l1 + 1, CC: max(n.a.M.CC, 1),
				Nesting: n.a.M.Nest, Statements: n.a.M.Stmts, Params: len(n.a.Params), CalledBy: r.calledBy[n], Calls: r.calls[n]})
		}
		if n.typ != "class" || n.top != n {
			continue
		}
		a := r.accs.get(n)
		c := r.classMetric(n, a, test, gen)
		m.Classes = append(m.Classes, c)
		if test || gen {
			continue
		}
		p := r.pkgs[c.Package]
		if p == nil {
			p = &pkgAcc{PackageMetric: PackageMetric{Name: c.Package}, ca: map[*mNode]bool{}, ce: map[*mNode]bool{}}
			r.pkgs[c.Package] = p
		}
		p.add(n, a, c)
	}
}

func (r *metricsRun) classMetric(n *mNode, a *classAcc, test, gen bool) ClassMetric {
	c := ClassMetric{ID: n.id, Kind: n.a.Kind, Package: n.pkg(), File: n.file, Line: n.l1, Test: test, Generated: gen, LOC: n.l2 - n.l1 + 1, Methods: a.methods, Fields: a.fields,
		WMC: a.wmc, MaxCC: a.maxCC, CBO: len(a.coupled), RFC: a.methods + len(a.called), DIT: r.accs.dit(n, map[*mNode]bool{}), NOC: a.sub, FanIn: len(a.in), FanOut: len(a.out), ATFD: len(a.foreign), TCC: 1}
	if a.methods > 0 {
		c.AvgCC = round2(float64(a.wmc) / float64(a.methods))
	}
	if a.fields > 0 && len(a.own) > 1 { // cohesion is only meaningful for a class with state and several methods
		c.LCOM = a.lcom4()
	}
	if len(a.own) > 1 {
		c.TCC = a.tcc(r.usesField)
	}
	return c
}

// limit keeps the first n rows of each list, optionally dropping test code first.
func (m *Metrics) limit(n int, tests bool) *Metrics {
	out := &Metrics{Scan: m.Scan, Classes: []ClassMetric{}, Methods: []MethodMetric{}, Packages: m.Packages, Files: []FileMetric{}}
	for _, c := range m.Classes {
		if m.keepRow(c.Test, c.Generated, tests, n, len(out.Classes)) {
			out.Classes = append(out.Classes, c)
		}
	}
	for _, c := range m.Methods {
		if m.keepRow(c.Test, c.Generated, tests, n, len(out.Methods)) {
			out.Methods = append(out.Methods, c)
		}
	}
	for _, c := range m.Files {
		if m.keepRow(c.Test, c.Generated, tests, n, len(out.Files)) {
			out.Files = append(out.Files, c)
		}
	}
	if n > 0 && len(out.Packages) > n {
		out.Packages = out.Packages[:n]
	}
	return out
}

// keepRow tells limit whether a row goes in: test or generated rows only when tests is set, and at most n (0: all).
func (*Metrics) keepRow(test, generated, tests bool, n, have int) bool {
	return (tests || !(test || generated)) && (n <= 0 || have < n)
}

// table renders one scope as header + rows, the single source for the text and CSV outputs.
func (m *Metrics) table(scope string, name func(id string) string) ([]string, [][]string) {
	s := func(v any) string { return fmt.Sprint(v) }
	var rows [][]string
	switch scope {
	case "method":
		for _, x := range m.Methods {
			rows = append(rows, []string{name(x.ID), s(x.CC), s(x.Nesting), s(x.LOC), s(x.Statements), s(x.Params), s(x.CalledBy), s(x.Calls), fmt.Sprintf("%s:%d", x.File, x.Line)})
		}
		return []string{"method", "cc", "nesting", "loc", "statements", "params", "called_by", "calls", "location"}, rows
	case "package":
		for _, x := range m.Packages {
			rows = append(rows, []string{x.Name, s(x.Classes), s(x.LOC), s(x.Methods), s(x.AvgCC), s(x.MaxCC), s(x.Ca), s(x.Ce), s(x.Instability), s(x.Abstractness), s(x.Distance)})
		}
		return []string{"package", "classes", "loc", "methods", "avg_cc", "max_cc", "ca", "ce", "instability", "abstractness", "distance"}, rows
	case "file":
		for _, x := range m.Files {
			rows = append(rows, []string{x.Path, s(x.Lines), s(x.Code), s(x.Comment), s(x.Blank)})
		}
		return []string{"file", "lines", "code", "comment", "blank"}, rows
	}
	for _, x := range m.Classes {
		rows = append(rows, []string{name(x.ID), s(x.LOC), s(x.Methods), s(x.Fields), s(x.WMC), s(x.MaxCC), s(x.AvgCC), s(x.CBO), s(x.RFC), s(x.DIT), s(x.NOC), s(x.LCOM), s(x.ATFD), s(x.TCC), s(x.FanIn), s(x.FanOut), fmt.Sprintf("%s:%d", x.File, x.Line)})
	}
	return []string{"class", "loc", "methods", "fields", "wmc", "max_cc", "avg_cc", "cbo", "rfc", "dit", "noc", "lcom", "atfd", "tcc", "fan_in", "fan_out", "location"}, rows
}
