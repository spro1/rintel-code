package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The tree-sitter adapter on a small Rails-like Ruby app: classes, modules and mixins, attr_* and @ivar fields,
// `Class.new` to initialize, `self.` and constant receivers, the method-name heuristic for untyped receivers,
// metrics and the control-flow outline.
func TestRuby(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found")
	}
	dir := copyDemo(t, "testdata/rbdemo")
	db := mustScan(t, dir, false)
	q := &Q{root: dir, db: db}
	const models, svc, tax = "rb:app/models/", "rb:app/services/order_service.", "rb:lib/billing/tax.Billing.Tax"

	kind := func(id string) string {
		var k string
		db.QueryRow(`SELECT COALESCE(json_extract(attrs, '$.kind'), type) FROM symbols WHERE id=?`, id).Scan(&k)
		return k
	}
	for id, want := range map[string]string{
		models + "user.User": "class", models + "auditable.Auditable": "module", tax: "module",
		models + "user.User#constructor": "constructor", models + "user.User#@name": "field", svc + "OrderService#@guest": "field",
	} {
		if got := kind(id); got != want {
			t.Errorf("kind %s = %q, want %q", id, got, want)
		}
	}
	edge := func(from, to, rel, ev string) bool {
		var n int
		db.QueryRow(`SELECT COUNT(*) FROM dependencies WHERE src=? AND dst=? AND relation=? AND evidence_level=?`, from, to, rel, ev).Scan(&n)
		return n > 0
	}
	checks := []struct {
		from, to, rel, ev string
	}{
		{models + "user.User", models + "application_record.ApplicationRecord", "extends", "declared"},
		{models + "user.User", models + "auditable.Auditable", "implements", "declared"},
		// `User.new(...)` runs initialize; `def self.build` is a method of the class
		{models + "user.User#build", models + "user.User#constructor", "calls", "resolved"},
		{models + "user.User#constructor", models + "user.User#@name", "uses", "resolved"},
		// a call without receiver or parentheses: `log << event`
		{models + "auditable.Auditable#audit", models + "auditable.Auditable#log", "calls", "resolved"},
		// a constant receiver, an implicit self call with arguments, a nested module in another directory
		{svc + "OrderService#place", models + "user.User#build", "calls", "resolved"},
		{svc + "OrderService#place", svc + "OrderService#discount", "calls", "resolved"},
		{svc + "OrderService#place", tax + "#apply", "calls", "resolved"},
		{svc + "format_total", tax + "#round_cents", "calls", "resolved"},
		{svc + "OrderService#drain", svc + "OrderService#discount", "calls", "resolved"},
		// `@guest = User.new(...)` types the field, so the mixed-in method resolves through include
		{svc + "OrderService#place", models + "auditable.Auditable#audit", "calls", "resolved"},
		{svc + "OrderService#place", svc + "OrderService#@count", "uses", "resolved"},
		// `user` comes from an untyped factory: only one class defines save
		{svc + "OrderService#place", models + "application_record.ApplicationRecord#save", "calls", "heuristic"},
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
		// each + if-modifier + if + && + elsif + two whens + rescue
		if x.ID == svc+"OrderService#place" && (x.CC != 9 || x.Params != 2) {
			t.Errorf("place metrics: %+v", x)
		}
	}
	if f := flowOf(t, db, "OrderService#place"); !strings.HasPrefix(f, `[{"k":"s","l":14,"t":"user = User.build(name)"},{"k":"s","l":15,"t":"total = 0"},{"b":[{"b":[{"k":"continue"`) {
		t.Errorf("place flow: %.300s", f)
	}
	if st, err := q.Overview(); err != nil || st.ResolvedCalls == 0 || st.UnresolvedCalls != 0 {
		t.Errorf("overview: %+v %v", st, err)
	}
}
