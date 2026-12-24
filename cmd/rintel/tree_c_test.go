package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The tree-sitter adapter on a small C program: structs as classes, functions defined in .c files and declared in
// headers, a call through a function-pointer field, metrics and the control-flow outline.
func TestC(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found")
	}
	dir := copyDemo(t, "testdata/cdemo")
	db := mustScan(t, dir, false)
	q := &Q{root: dir, db: db}
	const geom, app = "c:src/geom/", "c:src/app/"

	kind := func(id string) string {
		var k string
		db.QueryRow(`SELECT COALESCE(json_extract(attrs, '$.kind'), '') FROM symbols WHERE id=?`, id).Scan(&k)
		return k
	}
	if kind(geom+"point.Point") != "struct" || kind(app+"shape.Shape") != "struct" || kind(app+"shape.Kind") != "enum" {
		t.Error("struct and enum kinds")
	}
	count := func(query string, args ...any) int {
		var n int
		db.QueryRow(query, args...).Scan(&n)
		return n
	}
	// the prototype in point.h is not a second symbol
	if n := count(`SELECT COUNT(*) FROM symbols WHERE id LIKE '%point_dist'`); n != 1 {
		t.Errorf("point_dist symbols: %d", n)
	}
	edge := func(from, to, rel, ev string) bool {
		return count(`SELECT COUNT(*) FROM dependencies WHERE src=? AND dst=? AND relation=? AND evidence_level=?`, from, to, rel, ev) > 0
	}
	checks := []struct {
		from, to, rel, ev string
	}{
		// a function defined in another directory: C has one namespace for functions
		{app + "main.main", geom + "point.point_make", "calls", "resolved"},
		{app + "shape.shape_perimeter", geom + "point.point_dist", "calls", "resolved"},
		{app + "shape.shape_describe", app + "shape.clamp", "calls", "resolved"},
		// `const struct Shape *s` types s, so s->pts is the field
		{app + "shape.shape_perimeter", app + "shape.Shape#pts", "uses", "resolved"},
		{geom + "point.point_dist", geom + "point.Point#x", "uses", "resolved"},
		{app + "shape.Shape", geom + "point.Point", "uses", "resolved"},
		{app + "shape.shape_area", app + "shape.Shape#area", "uses", "resolved"},
		{app + "main.c", "c:lib/stdio.h", "uses", "declared"},
	}
	for _, c := range checks {
		if !edge(c.from, c.to, c.rel, c.ev) {
			t.Errorf("missing %s %s -> %s (%s)", c.rel, c.from, c.to, c.ev)
		}
	}
	// s->area(s) calls whatever the field holds: no static target, nothing recorded
	if n := count(`SELECT COUNT(*) FROM dependencies WHERE src=? AND relation='calls'`, app+"shape.shape_area"); n != 0 {
		t.Errorf("function-pointer call recorded %d calls", n)
	}

	m, err := q.Metrics()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range m.Methods {
		// if + || + two cases (default not counted) + while + &&
		if x.ID == app+"shape.shape_describe" && (x.CC != 7 || x.Params != 3) {
			t.Errorf("shape_describe metrics: %+v", x)
		}
	}
	if f := flowOf(t, db, "shape.shape_describe"); !strings.HasPrefix(f, `[{"k":"s","l":18,"t":"int len = 0"},{"b":[{"k":"s","l":20,"t":"goto fail"}],"k":"if","l":19,"t":"s == NULL || cap \u003c= 0"},{"c":[{"b":[{"k":"s","l":23,`) ||
		!strings.Contains(f, `{"b":[{"k":"return","l":35,"t":"return -1"}],"k":"block","l":34,"t":"fail:"}`) {
		t.Errorf("shape_describe flow: %s", f)
	}
	if st, err := q.Overview(); err != nil || st.ResolvedCalls == 0 || st.UnresolvedCalls != 0 {
		t.Errorf("overview: %+v %v", st, err)
	}
}
