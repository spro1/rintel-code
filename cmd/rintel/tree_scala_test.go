package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The tree-sitter adapter on a small Scala service: traits mixed in with `with`, case classes and their companion
// objects, constructor parameters as typed fields, a Scala 3 top-level function, metrics and the control-flow outline.
func TestScala(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found")
	}
	dir := copyDemo(t, "testdata/scalademo")
	db := mustScan(t, dir, false)
	q := &Q{root: dir, db: db}
	const user, order = "scala:src/main/scala/com/acme/user/", "scala:src/main/scala/com/acme/order/"

	kind := func(id string) string {
		var k string
		db.QueryRow(`SELECT COALESCE(json_extract(attrs, '$.kind'), '') FROM symbols WHERE id=?`, id).Scan(&k)
		return k
	}
	if kind(user+"UserRepository.UserRepository") != "trait" || kind(user+"UserRepository.MemoryUserRepository") != "class" ||
		kind(order+"Describe.Size") != "enum" || kind(user+"User.User") != "class" {
		t.Error("trait, class and enum kinds")
	}
	edge := func(from, to, rel, ev string) bool {
		var n int
		db.QueryRow(`SELECT COUNT(*) FROM dependencies WHERE src=? AND dst=? AND relation=? AND evidence_level=?`, from, to, rel, ev).Scan(&n)
		return n > 0
	}
	checks := []struct {
		from, to, rel, ev string
	}{
		// `extends UserRepository with Auditing`: both traits
		{user + "UserRepository.MemoryUserRepository", user + "UserRepository.UserRepository", "implements", "declared"},
		{user + "UserRepository.MemoryUserRepository", user + "UserRepository.Auditing", "implements", "declared"},
		{user + "UserRepository.MemoryUserRepository#save", user + "UserRepository.UserRepository#save", "overrides", "resolved"},
		// a concrete method mixed in from a trait
		{user + "UserRepository.MemoryUserRepository#save", user + "UserRepository.Auditing#audit", "calls", "resolved"},
		// the constructor parameter `repo: UserRepository` types the receiver
		{user + "UserService.UserService#create", user + "UserRepository.UserRepository#save", "calls", "resolved"},
		{user + "UserService.UserService#create", user + "UserRepository.MemoryUserRepository#save", "calls", "heuristic"},
		// `User(...)`: the case class constructed without `new`
		{user + "UserService.UserService#create", user + "User.User", "uses", "resolved"},
		{user + "UserService.UserService#inMemory", user + "UserRepository.MemoryUserRepository", "uses", "resolved"},
		// an imported class in another package, a private method, a top-level Scala 3 function in another file
		{order + "OrderService.OrderService#place", user + "UserService.UserService#create", "calls", "resolved"},
		{order + "OrderService.OrderService#place", order + "OrderService.OrderService#price", "calls", "resolved"},
		{order + "OrderService.OrderService#place", order + "Describe.describe", "calls", "resolved"},
		// `users.create(name)` returns User, so `user.name` is a use of the case class field
		{order + "OrderService.OrderService#place", user + "User.User#name", "uses", "resolved"},
		// a companion object's def belongs to the class: `User.anonymous(0)`
		{order + "OrderService.OrderService#guest", user + "User.User#anonymous", "calls", "resolved"},
		{order + "OrderService.OrderService#apply", order + "OrderService.OrderService", "uses", "resolved"},
		// uniform access: `service.label` calls the parameterless `def label`
		{order + "OrderService.OrderService#report", order + "OrderService.OrderService#label", "calls", "resolved"},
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
		// for + if + two `case` branches (the `_` case not counted) + one catch
		if x.ID == order+"OrderService.OrderService#place" && (x.CC != 6 || x.Params != 2) {
			t.Errorf("place metrics: %+v", x)
		}
		// Scala 3 braceless if + while
		if x.ID == order+"Describe.describe" && x.CC != 3 {
			t.Errorf("describe metrics: %+v", x)
		}
	}
	if f := flowOf(t, db, "OrderService#place"); !strings.HasPrefix(f, `[{"k":"s","l":9,"t":"val user = users.create(name)"},{"k":"s","l":10,"t":"var total = 0"},{"b":[{"b":[{"k":"s","l":12,"t":"println(\"skip\")"}],"e":[{"k":"s","l":12,"t":"total += price(item)"}],"k":"if"`) {
		t.Errorf("place flow: %.300s", f)
	}
	if got := short(order + "OrderService.OrderService#place"); got != "OrderService.place" {
		t.Errorf("short name: %s", got)
	}
	if st, err := q.Overview(); err != nil || st.ResolvedCalls == 0 || st.UnresolvedCalls != 0 {
		t.Errorf("overview: %+v %v", st, err)
	}
}
