package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The tree-sitter adapter on a small C# service: namespaces (block and file-scoped), interfaces, properties,
// constructors, `this.x`, static calls, attributes, metrics and the control-flow outline.
func TestCSharp(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found")
	}
	dir := copyDemo(t, "testdata/csdemo")
	db := mustScan(t, dir, false)
	q := &Q{root: dir, db: db}
	const users, orders = "cs:src/Users/", "cs:src/Orders/"
	repo, ctl := users+"UserRepository.", orders+"OrderController."

	kind := func(id string) string {
		var k string
		db.QueryRow(`SELECT COALESCE(json_extract(attrs, '$.kind'), '') FROM symbols WHERE id=?`, id).Scan(&k)
		return k
	}
	if kind(repo+"IUserRepository") != "interface" || kind(repo+"MemoryUserRepository") != "class" {
		t.Error("interface and class kinds")
	}
	var typ string
	db.QueryRow(`SELECT type FROM symbols WHERE id=?`, users+"User.User#Name").Scan(&typ)
	if typ != "field" {
		t.Errorf("property as field: %q", typ)
	}
	var ann string
	db.QueryRow(`SELECT COALESCE(json_extract(attrs, '$.annotations'), '') FROM symbols WHERE id=?`, ctl+"OrderController#Place").Scan(&ann)
	if ann != `[{"name":"HttpPost","args":{"value":"place"}}]` {
		t.Errorf("attributes: %s", ann)
	}
	edge := func(from, to, rel string, evs ...string) bool {
		for _, ev := range evs {
			var n int
			db.QueryRow(`SELECT COUNT(*) FROM dependencies WHERE src=? AND dst=? AND relation=? AND evidence_level=?`, from, to, rel, ev).Scan(&n)
			if n > 0 {
				return true
			}
		}
		return false
	}
	checks := []struct {
		from, to, rel string
		ev            []string
	}{
		{repo + "MemoryUserRepository", repo + "IUserRepository", "implements", []string{"declared"}},
		{repo + "MemoryUserRepository#Save", repo + "IUserRepository#Save", "overrides", []string{"resolved"}},
		// `new User(name, 18)` reaches the constructor
		{users + "UserService.UserService#Create", users + "User.User#constructor", "calls", []string{"resolved"}},
		// `this.repo.Save(user)`: the core types `this.repo` from the field's declared type
		{users + "UserService.UserService#Create", repo + "IUserRepository#Save", "calls", []string{"resolved"}},
		// a class in another namespace through `using Acme.Users;`
		{ctl + "OrderController#Place", users + "UserService.UserService#Create", "calls", []string{"resolved"}},
		// a private method, a static method of another class in the file, an expression-bodied static method
		{ctl + "OrderController#Place", ctl + "OrderController#Price", "calls", []string{"resolved"}},
		{ctl + "OrderController#Place", ctl + "Audit#Log", "calls", []string{"resolved"}},
		{ctl + "OrderController#Place", ctl + "OrderController#Describe", "calls", []string{"resolved"}},
		// `users.Create(name)` returns User, so `user.Name` is a use of the property
		{ctl + "OrderController#Place", users + "User.User#Name", "uses", []string{"resolved"}},
		// a bare property inside its class, and `this.repo` in the constructor
		{users + "User.User#constructor", users + "User.User#Name", "uses", []string{"resolved"}},
		{users + "UserService.UserService#constructor", users + "UserService.UserService#repo", "uses", []string{"resolved"}},
	}
	for _, c := range checks {
		if !edge(c.from, c.to, c.rel, c.ev...) {
			t.Errorf("missing %s %s -> %s (%v)", c.rel, c.from, c.to, c.ev)
		}
	}

	m, err := q.Metrics()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range m.Methods {
		// foreach + if + one catch + two switch cases, default not counted
		if x.ID == ctl+"OrderController#Place" && (x.CC != 6 || x.Params != 2) {
			t.Errorf("Place metrics: %+v", x)
		}
		// if + &&
		if x.ID == ctl+"Audit#Log" && x.CC != 3 {
			t.Errorf("Log metrics: %+v", x)
		}
	}
	if f := flowOf(t, db, "OrderController#Place"); !strings.HasPrefix(f, `[{"k":"s","l":21,"t":"var user = users.Create(name)"},{"k":"s","l":22,"t":"int total = 0"},{"b":[{"b":[{"k":"continue","l":25,"t":"continue"}],"k":"if","l":25,"t":"string.IsNullOrEmpty(item)"},{"k":"s","l":26,"t":"total += Price(item)"}],"k":"loop","l":23,"t":"foreach (var item in items)"},{"b":[{"k"`) {
		t.Errorf("Place flow: %.300s", f)
	}
	if st, err := q.Overview(); err != nil || st.ResolvedCalls == 0 || st.UnresolvedCalls != 0 {
		t.Errorf("overview: %+v %v", st, err)
	}
}
