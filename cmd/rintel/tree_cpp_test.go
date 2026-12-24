package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The tree-sitter adapter on a small C++ program: namespaces, classes declared in headers with their methods defined
// out of class, virtual methods, overloads, `new`, `->` and `.` calls through typed pointers and references.
func TestCpp(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found")
	}
	dir := copyDemo(t, "testdata/cppdemo")
	db := mustScan(t, dir, false)
	q := &Q{root: dir, db: db}
	const geo, app = "cpp:src/geo/shape.", "cpp:src/app/"

	count := func(query string, args ...any) int {
		var n int
		db.QueryRow(query, args...).Scan(&n)
		return n
	}
	var kind, file string
	db.QueryRow(`SELECT COALESCE(json_extract(attrs, '$.kind'), '') FROM symbols WHERE id=?`, geo+"Shape").Scan(&kind)
	if kind != "class" {
		t.Errorf("Shape kind %q", kind)
	}
	// declared in shape.hpp, defined in shape.cpp as Circle::area: one symbol, the definition, in the class
	db.QueryRow(`SELECT file FROM symbols WHERE id=? AND parent=? AND json_extract(attrs, '$.flow') IS NOT NULL`, geo+"Circle#area", geo+"Circle").Scan(&file)
	if file != "src/geo/shape.cpp" || count(`SELECT COUNT(*) FROM symbols WHERE id LIKE '%#area%'`) != 3 {
		t.Errorf("Circle#area: file %q, %d area symbols", file, count(`SELECT COUNT(*) FROM symbols WHERE id LIKE '%#area%'`))
	}
	edge := func(from, to, rel, ev string) bool {
		return count(`SELECT COUNT(*) FROM dependencies WHERE src=? AND dst=? AND relation=? AND evidence_level=?`, from, to, rel, ev) > 0
	}
	checks := []struct {
		from, to, rel, ev string
	}{
		{geo + "Circle", geo + "Shape", "extends", "declared"},
		{geo + "Circle#area", geo + "Shape#area", "overrides", "resolved"}, // pure virtual, kept from the header
		{geo + "Circle#name", geo + "Shape#name", "overrides", "resolved"}, // both defined out of class
		// `for (const Shape* s : shapes) s->area()`
		{geo + "total_area", geo + "Shape#area", "calls", "resolved"},
		// `geo::total_area(...)` from namespace app: the qualified name picks the function
		{app + "registry.Registry#report", geo + "total_area", "calls", "resolved"},
		// `app::Registry::create()`, a static call; `new Registry()` and `geo::Circle c(2.0)` construct
		{app + "main.main", app + "registry.Registry#create", "calls", "resolved"},
		{app + "registry.Registry#create", app + "registry.Registry#constructor", "calls", "resolved"},
		{app + "main.main", geo + "Circle#constructor", "calls", "resolved"},
		{app + "main.main", geo + "Rect#constructor", "calls", "resolved"},
		// overloads told apart by the number of arguments
		{app + "main.main", app + "registry.Registry#add(Shape)", "calls", "resolved"},
		{app + "main.main", app + "registry.Registry#add(Shape,int)", "calls", "resolved"},
		{app + "registry.Registry#add(Shape,int)", app + "registry.Registry#add(Shape)", "calls", "resolved"},
		// `const geo::Shape& ref = c; ref.name()`
		{app + "main.main", geo + "Shape#name", "calls", "resolved"},
		{app + "registry.Registry#add(Shape)", app + "registry.Registry#count_", "uses", "resolved"}, // this->count_
		// `largest_->area()` in registry.cpp: the field's type is read in registry.hpp, where it is declared
		{app + "registry.Registry#report", geo + "Circle#area", "calls", "resolved"},
	}
	for _, c := range checks {
		if !edge(c.from, c.to, c.rel, c.ev) {
			t.Errorf("missing %s %s -> %s (%s)", c.rel, c.from, c.to, c.ev)
		}
	}

	m, err := q.Metrics()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range m.Methods {
		// catch + two cases + ?: + range-for + if + &&
		if x.ID == app+"registry.Registry#report" && (x.CC != 8 || x.Params != 1) {
			t.Errorf("report metrics: %+v", x)
		}
	}
	if f := flowOf(t, db, "Registry#report"); !strings.HasPrefix(f, `[{"b":[{"c":[{"b":[{"k":"return","l":25,"t":"return geo::total_area(shapes_)"}],"l":24,"t":"case 0"}`) ||
		!strings.Contains(f, `"c":[{"b":[{"k":"return","l":37,"t":"return -1"}],"l":36,"t":"catch (const std::exception\u0026 e)"}],"k":"try","l":22`) {
		t.Errorf("report flow: %s", f)
	}
	if st, err := q.Overview(); err != nil || st.ResolvedCalls == 0 || st.UnresolvedCalls != 0 {
		t.Errorf("overview: %+v %v", st, err)
	}
}
