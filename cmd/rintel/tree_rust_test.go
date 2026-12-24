package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The tree-sitter adapter on a small Rust crate: structs, traits and impl blocks, resolution through field types,
// `use` paths, module-qualified calls and `Type::new()`, metrics and the control-flow outline.
func TestRust(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found")
	}
	dir := copyDemo(t, "testdata/rsdemo")
	db := mustScan(t, dir, false)
	q := &Q{root: dir, db: db}
	const user, order = "rs:src/user/", "rs:src/order/"

	kind := func(id string) string {
		var k string
		db.QueryRow(`SELECT COALESCE(json_extract(attrs, '$.kind'), '') FROM symbols WHERE id=?`, id).Scan(&k)
		return k
	}
	if kind(user+"repository.UserRepository") != "trait" || kind(user+"repository.MemoryUserRepository") != "struct" || kind(order+"service.OrderError") != "enum" {
		t.Error("trait, struct and enum kinds")
	}
	edge := func(from, to, rel, ev string) bool {
		var n int
		db.QueryRow(`SELECT COUNT(*) FROM dependencies WHERE src=? AND dst=? AND relation=? AND evidence_level=?`, from, to, rel, ev).Scan(&n)
		return n > 0
	}
	checks := []struct {
		from, to, rel, ev string
	}{
		// `impl UserRepository for MemoryUserRepository`
		{user + "repository.MemoryUserRepository", user + "repository.UserRepository", "implements", "declared"},
		{user + "repository.MemoryUserRepository#save", user + "repository.UserRepository#save", "overrides", "resolved"},
		// the field `repo: Box<dyn UserRepository>` types `self.repo`
		{user + "service.UserService#create", user + "repository.UserRepository#save", "calls", "resolved"},
		{user + "service.UserService#create", user + "service.UserService#repo", "uses", "resolved"},
		// through the trait to its only implementation: the core's class-hierarchy inference
		{user + "service.UserService#create", user + "repository.MemoryUserRepository#save", "calls", "heuristic"},
		// a struct literal builds the struct
		{user + "service.UserService#create", user + "mod.User", "uses", "resolved"},
		// `self.users.create(name)` into another module, `pricing::describe` and a `use`d function
		{order + "service.OrderService#place", user + "service.UserService#create", "calls", "resolved"},
		{order + "service.OrderService#place", order + "pricing.describe", "calls", "resolved"},
		{order + "service.OrderService#place", order + "pricing.price", "calls", "resolved"},
		// `create` returns User, so `user.name` is a use of the field
		{order + "service.OrderService#place", user + "mod.User#name", "uses", "resolved"},
		// associated functions: `Type::new()`, `Self::new()` and a full path
		{"rs:src/main.main", user + "repository.MemoryUserRepository#new", "calls", "resolved"},
		{order + "service.OrderService#reset", order + "service.OrderService#new", "calls", "resolved"},
		{order + "service.OrderService#reset", user + "repository.MemoryUserRepository#new", "calls", "resolved"},
		// `let mut orders = OrderService::new(users)` types `orders`
		{"rs:src/main.main", order + "service.OrderService#place", "calls", "resolved"},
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
		// if + || + for + if + two match arms, `_` not counted; `?` is no branch
		if x.ID == order+"service.OrderService#place" && (x.CC != 7 || x.Params != 2) {
			t.Errorf("place metrics: %+v", x)
		}
	}
	if f := flowOf(t, db, "OrderService#place"); !strings.HasPrefix(f, `[{"b":[{"k":"return","l":24,"t":"return Err(OrderError::EmptyName)"}],"k":"if","l":23,"t":"name.is_empty() || items.is_empty()"},{"k":"s","l":26,"t":"let user = self.users.create(name)"}`) {
		t.Errorf("place flow: %.300s", f)
	}
	var ann string
	db.QueryRow(`SELECT COALESCE(json_extract(attrs, '$.annotations[0].args.value'), '') FROM symbols WHERE id=?`, order+"service.OrderService#place").Scan(&ann)
	if ann != "/orders" {
		t.Errorf("attribute: %q", ann)
	}
	if st, err := q.Overview(); err != nil || st.ResolvedCalls == 0 || st.UnresolvedCalls != 0 {
		t.Errorf("overview: %+v %v", st, err)
	}
}
