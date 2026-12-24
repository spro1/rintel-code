package main

import (
	"fmt"
	"testing"
)

// benchIndex writes an index the size of a mid-sized repository straight into the database: 2000 files, each a class
// with nine methods that call into the next file.
func benchIndex(b *testing.B) *Q {
	b.Helper()
	dir := b.TempDir()
	db, err := openDB(dir)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })
	tx, _ := db.Begin()
	tx.Exec(`INSERT INTO scans (id, commit_sha, dirty, finished_at) VALUES (1, '', 0, '')`)
	sym, _ := tx.Prepare(`INSERT INTO symbols (scan_id, id, type, name, fqn, parent, module, file, l1, l2, attrs) VALUES (1,?,?,?,?,?,'.',?,?,?,?)`)
	dep, _ := tx.Prepare(`INSERT INTO dependencies VALUES (1, ?, ?, '', 'calls', 'resolved', NULL, ?, ?, 'adapter')`)
	const files, methods = 2000, 9
	for f := 0; f < files; f++ {
		file, cls := fmt.Sprintf("src/pkg%02d/c%d.py", f%50, f), fmt.Sprintf("py:src/pkg%02d/c%d.C", f%50, f)
		tx.Exec(`INSERT INTO files VALUES (1, ?, '', 'python', '.', 0, 0, '{"lines":100,"code":90,"comment":5,"blank":5}')`, file)
		sym.Exec(cls, "class", "C", cls[3:], nil, file, 1, 100, `{"kind":"class","modifiers":["public"]}`)
		for m := 0; m < methods; m++ {
			id := fmt.Sprintf("%s#m%d", cls, m)
			sym.Exec(id, "method", fmt.Sprintf("m%d", m), id[3:], cls, file, 2+m*10, 11+m*10,
				`{"modifiers":["public"],"params":[{"name":"x","type":"int"}],"m":{"cc":4,"nest":2,"stmts":8},"flow":[{"k":"if","l":3,"t":"x > self.n","b":[{"k":"return","l":4,"t":"return fn(x)"}]},{"k":"return","l":5,"t":"return self.n"}]}`)
			dep.Exec(id, fmt.Sprintf("py:src/pkg%02d/c%d.C#m%d", (f+1)%50, (f+1)%files, m), file, 3+m*10)
			dep.Exec(id, fmt.Sprintf("%s#m%d", cls, (m+1)%methods), file, 4+m*10)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	return &Q{root: dir, db: db}
}

func BenchmarkLoadGraph(b *testing.B) {
	q := benchIndex(b)
	b.ResetTimer()
	for b.Loop() {
		if g, err := q.loadGraph(1); err != nil || len(g.order) != 20000 || len(g.edges) != 36000 {
			b.Fatalf("%d nodes, %d edges, %v", len(g.order), len(g.edges), err)
		}
	}
}

func BenchmarkChecks(b *testing.B) {
	q := benchIndex(b)
	b.ResetTimer()
	for b.Loop() {
		if _, err := q.Checks(); err != nil {
			b.Fatal(err)
		}
	}
}
