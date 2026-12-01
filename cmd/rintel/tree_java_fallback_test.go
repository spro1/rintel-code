package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Without a JDK the tree-sitter adapter reads Java from its syntax (adapter/tree/java.js). Its IDs must be the javac
// adapter's, so that results and baselines do not change with the toolchain, and Spring endpoints and injection must
// still be found.
func TestJavaSyntaxFallback(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	dir := copyDemo(t, "testdata/demo")
	var files []string
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && strings.HasSuffix(p, ".java") {
			rel, _ := filepath.Rel(dir, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	lines, err := treeAdapter(dir, files, files)
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]map[string]any{}
	edges := map[string]string{} // from|to|relation -> evidence
	for _, l := range lines {
		switch l.Kind {
		case "symbol":
			var a map[string]any
			json.Unmarshal(l.Attrs, &a)
			declared[l.ID] = a
		case "ref":
			edges[l.From+"|"+l.To+"|"+l.Relation] = l.Evidence
		case "unresolved":
			t.Errorf("unresolved: %s %s", l.From, l.Text)
		}
	}

	// (a) every symbol javac declares, the default constructors, record members and Lombok members included
	if _, err := exec.LookPath("javac"); err == nil {
		db := mustScan(t, copyDemo(t, "testdata/demo"), false)
		rows, err := db.Query(`SELECT id FROM symbols WHERE external=0`)
		if err != nil {
			t.Fatal(err)
		}
		var missing []string
		n := 0
		for rows.Next() {
			var id string
			rows.Scan(&id)
			n++
			if declared[id] == nil {
				missing = append(missing, id)
			}
		}
		rows.Close()
		sort.Strings(missing)
		if n == 0 || len(missing) > 0 {
			t.Errorf("javac declares %d symbols; the syntax reader misses %d: %s", n, len(missing), strings.Join(missing, ", "))
		}
	}
	const order, user = "java:com.acme.order.", "java:com.acme.user."
	// `synthetic` reaches the IR through the module's attrs (core.patch: d.attrs)
	for id, want := range map[string]string{
		order + "Order#getTotal()":                "lombok",   // @Getter
		order + "Order.OrderBuilder#total(Money)": "lombok",   // @Builder
		order + "OrderServiceImpl#log":            "lombok",   // @Slf4j
		user + "User#setActive(boolean)":          "lombok",   // @Data
		order + "Money#amount()":                  "implicit", // a record accessor
		order + "OrderReport#<init>()":            "implicit", // the default constructor
	} {
		if a := declared[id]; a == nil || a["synthetic"] != want {
			t.Errorf("%s: want synthetic %s, got %v", id, want, a)
		}
	}

	// (b) the fixture's calls, each with the evidence the syntax justifies
	for _, c := range []struct{ from, to, rel, ev string }{
		{user + "UserController#create(String)", user + "UserService#createUser(String)", "calls", "resolved"}, // a field's declared type
		{user + "UserService#createUser(String)", "java:com.acme.mail.MailSender#send(String,String)", "calls", "resolved"},
		{user + "UserService#createUser(String)", user + "User#<init>()", "calls", "resolved"},
		{user + "UserService#createUser(String)", user + "User#setEmail(String)", "calls", "resolved"}, // a Lombok setter
		{user + "UserService#find(String)", user + "UserRepository#findByEmail(String)", "calls", "resolved"},
		{order + "OrderReport#run(OrderService,User)", order + "OrderService#place(User)", "calls", "resolved"},
		{"java:com.acme.config.OrderConfig#orderFacade()", order + "OrderFacade#<init>(int)", "calls", "resolved"},
		{order + "OrderServiceImpl#place(User)", order + "Money#<init>(long,String)", "calls", "resolved"},
		// a chain through declared return types: Order.builder().user(user).total(total).build(), order.getTotal().amount()
		{order + "OrderServiceImpl#place(User)", order + "Order.OrderBuilder#build()", "calls", "resolved"},
		{order + "OrderServiceImpl#place(User)", order + "Money#amount()", "calls", "resolved"},
		{order + "OrderServiceImpl", order + "OrderService", "implements", "declared"},
		{order + "OrderServiceImpl#place(User)", order + "OrderService#place(User)", "overrides", "resolved"},
	} {
		if got := edges[c.from+"|"+c.to+"|"+c.rel]; got != c.ev {
			t.Errorf("%s %s -> %s: want %s, got %q", c.rel, c.from, c.to, c.ev, got)
		}
	}

	// (c) a whole scan on a machine with node but no JDK
	bin := t.TempDir()
	os.Symlink(node, filepath.Join(bin, "node"))
	if g, err := exec.LookPath("git"); err == nil {
		os.Symlink(g, filepath.Join(bin, "git"))
	}
	t.Setenv("PATH", bin)
	dir2 := copyDemo(t, "testdata/demo")
	db, err := openDB(dir2)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	res, err := scan(dir2, db, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "read from syntax") {
		t.Errorf("warnings: %v", res.Warnings)
	}
	count := func(q string, args ...any) int {
		var n int
		db.QueryRow(q, args...).Scan(&n)
		return n
	}
	if n := count(`SELECT COUNT(*) FROM symbols WHERE external=0 AND id LIKE 'java:com.acme.%'`); n < 60 {
		t.Errorf("symbols: %d", n)
	}
	if count(`SELECT COUNT(*) FROM dependencies WHERE src=? AND dst=? AND relation='calls'`, user+"UserController#get(String)", user+"UserService#find(String)") == 0 {
		t.Error("calls missing from the scan")
	}
	// Spring: annotations in javac's shape, so endpoints and injection are found as with the JDK
	if n := count(`SELECT COUNT(*) FROM api_endpoints WHERE (method='GET' AND path='/api/users/{email}') OR (method='POST' AND path='/api/users')`); n != 2 {
		t.Errorf("endpoints: %d", n)
	}
	// UserRepository is a bean because it extends JpaRepository: an external supertype (core.patch: externalType)
	for _, inj := range [][2]string{{user + "UserService", user + "UserRepository"}, {user + "UserController", user + "UserService"}, {order + "OrderServiceImpl", order + "OrderFacade"}} {
		if count(`SELECT COUNT(*) FROM dependencies WHERE src=? AND dst=? AND relation='injects'`, inj[0], inj[1]) == 0 {
			t.Errorf("injection %s -> %s missing", inj[0], inj[1])
		}
	}
}
