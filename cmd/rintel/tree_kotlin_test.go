package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The tree-sitter adapter on a small Kotlin service: declarations, resolution through declared types and imports,
// extension functions, metrics and the control-flow outline.
func TestKotlin(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found")
	}
	dir := copyDemo(t, "testdata/ktdemo")
	db := mustScan(t, dir, false)
	q := &Q{root: dir, db: db}
	const user, order = "kt:src/main/kotlin/com/acme/user/", "kt:src/main/kotlin/com/acme/order/"

	kind := func(id string) string {
		var k string
		db.QueryRow(`SELECT COALESCE(json_extract(attrs, '$.kind'), '') FROM symbols WHERE id=?`, id).Scan(&k)
		return k
	}
	if kind(user+"UserRepository.UserRepository") != "interface" || kind(user+"UserRepository.MemoryUserRepository") != "class" {
		t.Error("interface and class kinds")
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
		// the constructor parameter `repo: UserRepository` types the receiver
		{user + "UserService.UserService#create", user + "UserRepository.UserRepository#save", "calls", "resolved"},
		// through the interface to its only implementation: the core's class-hierarchy inference
		{user + "UserService.UserService#create", user + "UserRepository.MemoryUserRepository#save", "calls", "heuristic"},
		// an imported class in another package, its method, a private method and a free function
		{order + "OrderService.OrderService#place", user + "UserService.UserService#create", "calls", "resolved"},
		{order + "OrderService.OrderService#place", order + "OrderService.OrderService#price", "calls", "resolved"},
		{order + "OrderService.OrderService#place", order + "OrderService.describe", "calls", "resolved"},
		// `users.create(name)` returns User, so `user.name` is a use of the field
		{order + "OrderService.OrderService#place", user + "User.User#name", "uses", "resolved"},
		// `fun Int.label()` called on an Int
		{order + "OrderService.describe", order + "OrderService.label", "calls", "resolved"},
		// a companion object's function belongs to the class; calling the class name constructs it
		{order + "OrderService.OrderService#create", order + "OrderService.OrderService", "uses", "resolved"},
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
		// for + if + two `when` branches, the else branch not counted
		if x.ID == order+"OrderService.OrderService#place" && (x.CC != 5 || x.Params != 2) {
			t.Errorf("place metrics: %+v", x)
		}
	}
	if f := flowOf(t, db, "OrderService#place"); !strings.HasPrefix(f, `[{"k":"s","l":7,"t":"val user = users.create(name)"},{"k":"s","l":8,"t":"var total = 0"},{"b":[{"b":[{"k":"continue"`) {
		t.Errorf("place flow: %.300s", f)
	}
	if got := short(order + "OrderService.OrderService#place"); got != "OrderService.place" {
		t.Errorf("short name: %s", got)
	}
	if st, err := q.Overview(); err != nil || st.ResolvedCalls == 0 || st.UnresolvedCalls != 0 {
		t.Errorf("overview: %+v %v", st, err)
	}
}

// The rules that fit every language (secrets, known credential formats, SQL joined with +) run on the syntax-read
// languages too; a Ruby or PHP `#` comment is a comment.
func TestSecurityOnTreeLanguages(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"App.kt":    "val password = \"hunter2hunter2\"\nfun q(id: String) = db.query(\"SELECT * FROM users WHERE id = \" + id)\n",
		"app.rb":    "# password = \"hunter2hunter2\"\napi_key = \"zq8Xk2LmP9vR4tWy\"\n",
		"Repo.cs":   "class R { string token = \"zq8Xk2LmP9vR4tWyZ1\"; }\n",
		"main.rs":   "// just a comment\nfn main() {}\n",
		"index.php": "<?php\n# $secret = \"hunter2hunter2\";\n",
	}
	var paths []string
	for name, src := range files {
		os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644)
		paths = append(paths, name)
	}
	got := map[string]int{}
	for _, f := range securityFindings(dir, paths) {
		got[f.File+" "+f.Rule]++
	}
	want := map[string]int{"App.kt hardcoded-secret": 1, "App.kt sql-concatenation": 1, "app.rb hardcoded-secret": 1, "Repo.cs hardcoded-secret": 1}
	if len(got) != len(want) {
		t.Errorf("findings: %v", got)
	}
	for k, n := range want {
		if got[k] != n {
			t.Errorf("%s: %d findings, want %d (all: %v)", k, got[k], n, got)
		}
	}
}

// With a Kotlin compiler in the cache, calls and field uses come from the compiler's resolver and land on the same
// IDs the tree-sitter adapter declares. RINTEL_KOTLIN_CACHE names a Gradle cache root to use instead of the user's.
func TestKotlinCompiler(t *testing.T) {
	if _, err := exec.LookPath("javac"); err != nil {
		t.Skip("javac not found")
	}
	if c := os.Getenv("RINTEL_KOTLIN_CACHE"); c != "" {
		old := jarRoots
		jarRoots = func() []string { return []string{c} }
		defer func() { jarRoots = old }()
	}
	if jars, _ := kotlinCompiler(); jars == nil {
		t.Skip("no Kotlin compiler in the Gradle or Maven cache")
	}
	dir := copyDemo(t, "testdata/ktdemo")
	db := mustScan(t, dir, false)
	var warnings string
	db.QueryRow(`SELECT COALESCE(json_extract(stats_json, '$.warnings'), '') FROM scans ORDER BY id DESC LIMIT 1`).Scan(&warnings)
	if warnings != "" {
		t.Errorf("warnings: %s", warnings)
	}
	const user, order = "kt:src/main/kotlin/com/acme/user/", "kt:src/main/kotlin/com/acme/order/"
	edge := func(from, to, rel string) bool {
		var n int
		db.QueryRow(`SELECT COUNT(*) FROM dependencies WHERE src=? AND dst=? AND relation=? AND evidence_level='resolved'`, from, to, rel).Scan(&n)
		return n > 0
	}
	for _, c := range []struct{ from, to, rel string }{
		{user + "UserService.UserService#create", user + "UserRepository.UserRepository#save", "calls"},
		{order + "OrderService.OrderService#place", user + "UserService.UserService#create", "calls"},
		{order + "OrderService.OrderService#place", order + "OrderService.describe", "calls"},
		{order + "OrderService.OrderService#place", user + "User.User#name", "uses"},
		{order + "OrderService.describe", order + "OrderService.label", "calls"},
		// the standard library is on the analysis classpath: its calls are facts too
		{order + "OrderService.OrderService#place", "kt:lib/kotlin.text.isBlank", "calls"},
	} {
		if !edge(c.from, c.to, c.rel) {
			t.Errorf("missing %s %s -> %s", c.rel, c.from, c.to)
		}
	}
	// a data class's generated copy() is not a call to the class
	if edge(user+"UserService.UserService#rename", user+"User.User", "calls") {
		t.Error("copy() reported as a call to User")
	}
	var guesses int
	db.QueryRow(`SELECT COUNT(*) FROM dependencies WHERE file LIKE '%.kt' AND relation='calls' AND evidence_level='heuristic' AND COALESCE(rule,'')<>'class-hierarchy'`).Scan(&guesses)
	if guesses != 0 {
		t.Errorf("%d syntax guesses left among Kotlin calls", guesses)
	}
}

// A jar whose path does not name its coordinates has an empty key; looking up its wanted version must not panic.
func TestWantedVersionWithoutCoordinates(t *testing.T) {
	if v := wantedVersion(map[string]string{"org.x:*": "1.0"}, ""); v != "" {
		t.Errorf("got %q", v)
	}
}
