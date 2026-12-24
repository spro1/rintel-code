package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The tree-sitter adapter on a small namespaced PHP application: declarations, constructor property promotion,
// resolution through `$this->prop`, typed parameters, `use` imports and static calls, metrics and the flow outline.
func TestPHP(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found")
	}
	dir := copyDemo(t, "testdata/phpdemo")
	db := mustScan(t, dir, false)
	q := &Q{root: dir, db: db}
	const user, order, http = "php:src/User/", "php:src/Order/", "php:src/Http/"

	kind := func(id string) string {
		var k string
		db.QueryRow(`SELECT COALESCE(json_extract(attrs, '$.kind'), '') FROM symbols WHERE id=?`, id).Scan(&k)
		return k
	}
	if kind(user+"UserRepository.UserRepository") != "interface" || kind(user+"UserRepository.MemoryUserRepository") != "class" {
		t.Error("interface and class kinds")
	}
	var route string
	db.QueryRow(`SELECT COALESCE(json_extract(attrs, '$.annotations[0].args.value'), '') FROM symbols WHERE id=?`, http+"OrderController.OrderController#store").Scan(&route)
	if route != "/orders" {
		t.Errorf("attribute: %q", route)
	}
	edge := func(from, to, rel, ev string) bool {
		var n int
		db.QueryRow(`SELECT COUNT(*) FROM dependencies WHERE src=? AND dst=? AND relation=? AND evidence_level=?`, from, to, rel, ev).Scan(&n)
		return n > 0
	}
	checks := []struct {
		from, to, rel, ev string
	}{
		{user + "UserRepository.MemoryUserRepository", user + "UserRepository.UserRepository", "implements", "declared"},
		{user + "UserRepository.MemoryUserRepository#save", user + "UserRepository.UserRepository#save", "overrides", "resolved"},
		// the promoted constructor property `private UserRepository $repo` types `$this->repo`
		{user + "UserService.UserService#create", user + "UserRepository.UserRepository#save", "calls", "resolved"},
		{user + "UserService.UserService#create", user + "UserRepository.MemoryUserRepository#save", "calls", "heuristic"},
		{user + "UserService.UserService#create", user + "User.User#constructor", "calls", "resolved"},
		{user + "UserService.UserService#create", user + "UserService.normalize", "calls", "resolved"},
		// `new static(...)` and a static call through the imported class name
		{user + "UserService.UserService#make", user + "UserService.UserService#constructor", "calls", "resolved"},
		{order + "OrderService.OrderService#constructor", user + "UserService.UserService#make", "calls", "resolved"},
		// across namespaces through a typed property, `self::`, `$this->`, a free function
		{order + "OrderService.OrderService#place", user + "UserService.UserService#create", "calls", "resolved"},
		{order + "OrderService.OrderService#place", order + "OrderService.OrderService#price", "calls", "resolved"},
		{order + "OrderService.OrderService#place", order + "OrderService.OrderService#audit", "calls", "resolved"},
		{order + "OrderService.OrderService#place", order + "OrderService.describe", "calls", "resolved"},
		// `create()` returns User, so `$customer->name` is a use of the promoted property
		{order + "OrderService.OrderService#place", user + "User.User#name", "uses", "resolved"},
		// {order + "OrderService.OrderService#audit", order + "OrderService.OrderService#FREE_SHIPPING", "uses", "resolved"},
		// block-form namespace
		{http + "OrderController.OrderController#store", order + "OrderService.OrderService#place", "calls", "resolved"},
		// `use App\User\User as Customer`: the alias names the repository class
		{order + "OrderService.OrderService#audit", user + "User.User#label", "calls", "resolved"},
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
		// foreach + if + elseif + two switch cases + one catch, default and else not counted
		if x.ID == order+"OrderService.OrderService#place" && (x.CC != 7 || x.Params != 2) {
			t.Errorf("place metrics: %+v", x)
		}
	}
	if f := flowOf(t, db, "OrderService#place"); !strings.HasPrefix(f, `[{"k":"s","l":25,"t":"$customer = $this-\u003eusers-\u003ecreate($name)"},{"k":"s","l":26,"t":"$total = 0"},{"b":[{"b":[{"k":"continue"`) {
		t.Errorf("place flow: %.300s", f)
	}
	if st, err := q.Overview(); err != nil || st.ResolvedCalls == 0 || st.UnresolvedCalls != 0 {
		t.Errorf("overview: %+v %v", st, err)
	}
}
