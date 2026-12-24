package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The tree-sitter reader of Go, used when the Go toolchain is missing: the same IDs as the compiler adapter, the
// fixture's key edges, and a scan with only node on PATH.
func TestGoSyntaxFallback(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	dir := copyDemo(t, "testdata/godemo")
	files := []string{"go.mod", "main.go", "store/store.go", "web/server.go", "web/server_test.go"}
	ir, err := treeAdapter(dir, files, files)
	if err != nil {
		t.Fatal(err)
	}
	ours := map[string]bool{}
	edges := map[string]string{} // from|to|relation -> evidence
	for _, l := range ir {
		switch l.Kind {
		case "symbol":
			ours[l.ID] = true
		case "ref":
			edges[l.From+"|"+l.To+"|"+l.Relation] = l.Evidence
		}
	}

	// (a) every declaration of the compiler adapter, but the route handler written in place (see gaps in go.js)
	if _, err := exec.LookPath("go"); err == nil {
		db := mustScan(t, copyDemo(t, "testdata/godemo"), false)
		rows, err := db.Query(`SELECT id FROM symbols WHERE external=0 AND scan_id=(SELECT MAX(id) FROM scans)`)
		if err != nil {
			t.Fatal(err)
		}
		var missing []string
		for rows.Next() {
			var id string
			rows.Scan(&id)
			if !ours[id] && !strings.Contains(id, "~") {
				missing = append(missing, id)
			}
		}
		rows.Close()
		sort.Strings(missing)
		if len(missing) > 0 {
			t.Errorf("declared by the compiler adapter, not by the syntax reader:\n%s", strings.Join(missing, "\n"))
		}
	}

	// (b) the key edges
	const st, web = "go:example.com/godemo/store.", "go:example.com/godemo/web."
	for _, c := range []struct{ from, to, rel, ev string }{
		{"go:example.com/godemo.main", web + "New", "calls", "resolved"},                       // a call into another package
		{"go:example.com/godemo.main", st + "NewMemory", "calls", "resolved"},                  // the same, as an argument
		{"go:example.com/godemo.main", web + "Server#Routes", "calls", "resolved"},             // on what web.New returns
		{"go:example.com/godemo.main", "go:log.Fatal", "calls", "resolved"},                    // the standard library, named as the compiler does
		{st + "Memory", st + "Store", "implements", "resolved"},                                // structural: Memory has Find and Save
		{st + "Memory#Find", st + "Store#Find", "overrides", "resolved"},                       // follows from it
		{st + "Memory#Find", st + "ErrNotFound", "uses", "resolved"},                           // a package-level var
		{st + "Memory#Find", st + "Memory#users", "uses", "resolved"},                          // through the receiver
		{st + "NewMemory", st + "Memory#users", "uses", "resolved"},                            // a composite literal's key
		{web + "Server", st + "Store", "uses", "resolved"},                                     // a field typed store.Store
		{web + "Server#show", st + "Store#Find", "calls", "resolved"},                          // s.store.Find
		{web + "Server#create", st + "Store#Save", "calls", "resolved"},                        // s.store.Save
		{web + "Server#create", st + "User#Name", "uses", "resolved"},                          // u := &store.User{...}; u.Name
		{web + "Server#create", "go:net/http.ResponseWriter#WriteHeader", "calls", "resolved"}, // a library type's method
		{web + "Server#Routes", web + "Server#create", "calls", "resolved"},                    // inside the route handler literal
		{web + "TestRoutes", web + "New", "calls", "resolved"},                                 // same package, another file
		{web + "TestRoutes", web + "Server#Routes", "calls", "resolved"},
		{"go:example.com/godemo/store.store_go", "go:errors.New", "calls", "resolved"}, // a var initializer
	} {
		if ev := edges[c.from+"|"+c.to+"|"+c.rel]; ev != c.ev {
			t.Errorf("%s %s -> %s: evidence %q, want %q", c.rel, c.from, c.to, ev, c.ev)
		}
	}

	// (c) a full scan with no Go toolchain: only node (and git) on PATH
	bin := t.TempDir()
	if err := os.Symlink(node, filepath.Join(bin, "node")); err != nil {
		t.Fatal(err)
	}
	if g, err := exec.LookPath("git"); err == nil {
		os.Symlink(g, filepath.Join(bin, "git"))
	}
	t.Setenv("PATH", bin)
	sdir := copyDemo(t, "testdata/godemo")
	db, err := openDB(sdir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	res, err := scan(sdir, db, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "read from syntax") {
		t.Errorf("warnings: %v", res.Warnings)
	}
	var syms, deps int
	db.QueryRow(`SELECT COUNT(*) FROM symbols WHERE external=0 AND id LIKE 'go:example.com/%'`).Scan(&syms)
	db.QueryRow(`SELECT COUNT(*) FROM dependencies WHERE src=? AND dst=? AND relation='calls' AND evidence_level='heuristic'`, web+"Server#show", st+"Memory#Find").Scan(&deps)
	if syms < 20 || deps == 0 { // the core's class-hierarchy inference from the structural implements
		t.Errorf("syntax scan: %d symbols, show -> Memory#Find heuristic %d", syms, deps)
	}
	q := &Q{root: sdir, db: db}
	m, err := q.Metrics()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range m.Methods {
		if x.ID == st+"Memory#Save" && x.CC != 3 { // if + ||
			t.Errorf("Save metrics: %+v", x)
		}
	}
	if f := flowOf(t, db, "store.Memory#Find"); !strings.HasPrefix(f, `[{"b":[{"k":"return","l":30,"t":"return u, nil"}],"k":"if","l":29`) {
		t.Errorf("Find flow: %.300s", f)
	}
}
