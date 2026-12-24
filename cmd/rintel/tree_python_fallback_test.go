package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Without python3 the tree-sitter adapter reads Python from its syntax. It must declare the IDs the Python adapter
// declares, so results, baselines and links do not change with the toolchain.
func TestPythonSyntaxFallback(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	// module-level variables and route decorators need the core hooks of core.patch (fileFields, routes, modules)
	src, _ := treeAdapterFS.ReadFile("adapter/tree-adapter.js")
	patched := bytes.Contains(src, []byte("fileFields"))

	dir := copyDemo(t, "testdata/pydemo")
	var files []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".py") {
			rel, _ := filepath.Rel(dir, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	ir, err := treeAdapter(dir, files, files)
	if err != nil {
		t.Fatal(err)
	}
	mine := map[string]irLine{}
	type edge struct{ from, to, rel, ev string }
	edges := map[edge]bool{}
	for _, l := range ir {
		switch l.Kind {
		case "symbol":
			mine[l.ID] = l
		case "ref":
			edges[edge{l.From, l.To, l.Relation, l.Evidence}] = true
		case "unresolved":
			t.Errorf("unresolved: %s (%s)", l.Text, l.Reason)
		}
	}

	// (a) every symbol the Python adapter declares, with its type and parent
	if _, err := exec.LookPath("python3"); err == nil {
		ref := mustScan(t, copyDemo(t, "testdata/pydemo"), false)
		rows, err := ref.Query(`SELECT id, type, COALESCE(parent,'') FROM symbols WHERE external=0 ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for rows.Next() {
			var id, typ, parent string
			rows.Scan(&id, &typ, &parent)
			n++
			got, ok := mine[id]
			if !ok && !patched && typ == "field" && strings.HasSuffix(parent, ".py") {
				continue // a module-level variable: needs core.patch
			}
			if !ok {
				t.Errorf("not declared: %s (%s)", id, typ)
			} else if got.Type != typ || got.Parent != parent {
				t.Errorf("%s: %s under %q, want %s under %q", id, got.Type, got.Parent, typ, parent)
			}
		}
		rows.Close()
		if n < 25 {
			t.Errorf("reference scan declared only %d symbols", n)
		}
	}
	var attrs struct {
		Modifiers   []string
		Annotations []annotation
		M           struct{ CC, Nest, Stmts int }
	}
	json.Unmarshal(mine["py:app/web.get_user"].Attrs, &attrs)
	if len(attrs.Annotations) != 1 || attrs.Annotations[0].Name != "app.get" || attrs.Modifiers[0] != "public" {
		t.Errorf("get_user attrs: %s", mine["py:app/web.get_user"].Attrs)
	}
	json.Unmarshal(mine["py:app/repo.Repo#save"].Attrs, &attrs)
	if attrs.M.CC != 3 || attrs.M.Nest != 1 || attrs.M.Stmts != 3 { // if + `or`, as the Python adapter counts
		t.Errorf("save metrics: %+v", attrs.M)
	}
	if mine["py:app/repo.CachedRepo#__init__"].Type != "constructor" {
		t.Error("__init__ is the constructor")
	}

	// (b) the key edges
	for _, c := range []edge{
		{"py:app/repo.CachedRepo", "py:app/repo.Repo", "extends", "declared"},
		{"py:app/repo.CachedRepo#find", "py:app/repo.Repo#find", "overrides", "resolved"},
		{"py:app/repo.CachedRepo#find", "py:app/repo.Repo#find", "calls", "resolved"}, // super().find()
		// `self.repo = repo` where `repo: Repo` types the field
		{"py:app/service.UserService#create", "py:app/repo.Repo#save", "calls", "resolved"},
		{"py:app/service.UserService#lookup", "py:app/repo.Repo#find", "calls", "resolved"},
		{"py:app/service.UserService#create", "py:app/models.User#display", "calls", "resolved"}, // user = User(...)
		{"py:app/service.describe", "py:app/models.User#display", "calls", "heuristic"},
		{"py:tests/test_service.test_create", "py:app/service.UserService#__init__", "calls", "resolved"},
		{"py:app/repo.Repo#save", "py:app/models.User#name", "uses", "resolved"},
	} {
		if !edges[c] {
			t.Errorf("missing %s %s -> %s (%s)", c.rel, c.from, c.to, c.ev)
		}
	}
	if patched { // module-level code, module variables and routes: core.patch
		for _, c := range []edge{
			{"py:app/web.py", "py:app/service.UserService#__init__", "calls", "resolved"},
			{"py:app/web.py", "py:app/repo.CachedRepo#__init__", "calls", "resolved"},
			{"py:app/web.py", "py:lib/fastapi.FastAPI", "calls", "resolved"},
			{"py:app/web.get_user", "py:app/service.UserService#lookup", "calls", "resolved"}, // service = UserService(...)
			{"py:app/repo.Repo#find", "py:app/repo._USERS", "uses", "resolved"},
			{"py:app/web.py", "py:app/web.get_user", "routes", "heuristic"},
			{"py:app/web.py", "py:app/web.create_user", "routes", "heuristic"},
		} {
			if !edges[c] {
				t.Errorf("missing %s %s -> %s (%s)", c.rel, c.from, c.to, c.ev)
			}
		}
	}

	// (c) a full scan with node but no python3 on PATH
	bin := t.TempDir()
	os.Symlink(node, filepath.Join(bin, "node"))
	if git, err := exec.LookPath("git"); err == nil {
		os.Symlink(git, filepath.Join(bin, "git"))
	}
	t.Setenv("PATH", bin)
	dir2 := copyDemo(t, "testdata/pydemo")
	db := mustScan(t, dir2, false)
	q := &Q{root: dir2, db: db}
	o, err := q.Overview()
	if err != nil || len(o.Warnings) != 1 || !strings.Contains(o.Warnings[0], "read from syntax") || o.ResolvedCalls == 0 {
		t.Fatalf("overview: %+v %v", o, err)
	}
	var syms, calls int
	db.QueryRow(`SELECT COUNT(*) FROM symbols WHERE external=0 AND id LIKE 'py:%'`).Scan(&syms)
	db.QueryRow(`SELECT COUNT(*) FROM dependencies WHERE relation='calls' AND src LIKE 'py:%'`).Scan(&calls)
	if syms < 25 || calls < 8 {
		t.Errorf("%d symbols, %d calls", syms, calls)
	}
	if patched {
		var eps int
		db.QueryRow(`SELECT COUNT(*) FROM api_endpoints`).Scan(&eps)
		if eps != 2 {
			t.Errorf("%d endpoints, want 2", eps)
		}
	}
}
