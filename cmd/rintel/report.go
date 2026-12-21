package main

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

//go:embed report.html
var reportHTML string

type reportData struct {
	Repo       string                  `json:"repo"`
	Lang       string                  `json:"lang"`
	Generated  string                  `json:"generated"`
	Overview   *Overview               `json:"overview"`
	Endpoints  []Endpoint              `json:"endpoints"`
	Files      []string                `json:"files"`
	Rules      []string                `json:"rules"`
	Syms       [][]any                 `json:"syms"`       // id, type, parent index, file index, line, external, synthetic, kind, role, annotated
	Edges      [][]any                 `json:"edges"`      // src, dst, relation, evidence, rule index, file index, line
	Unresolved [][]any                 `json:"unresolved"` // src, text, reason, file index, line
	Metrics    *Metrics                `json:"metrics"`
	Checks     *CheckResult            `json:"checks"`
	Thresholds Thresholds              `json:"thresholds"`
	Fixes      map[string][2]string    `json:"fixes"`             // rule id -> how to fix it, English and Korean
	Sources    map[int]string          `json:"sources,omitempty"` // file index -> text, only with --source
	Flows      map[int]json.RawMessage `json:"flows"`             // method symbol index -> control-flow outline
}

// roleOf names the architectural layer a class declares through its stereotype annotation.
func roleOf(as []annotation) string {
	for _, r := range []struct {
		role  string
		names []string
	}{
		{"controller", []string{"Controller", "RestController", "ControllerAdvice", "RestControllerAdvice"}},
		{"service", []string{"Service"}},
		{"repository", []string{"Repository", "Mapper"}},
		{"entity", []string{"Entity", "MappedSuperclass", "Embeddable", "Document"}},
		{"config", []string{"Configuration", "SpringBootApplication", "ConfigurationProperties"}},
		{"component", []string{"Component"}},
	} {
		if findAnn(as, r.names...) != nil {
			return r.role
		}
	}
	return ""
}

// String literals are the likeliest place for secrets and internal URLs; the report shows call shapes, not their contents.
var stringLiteral = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// Report renders the latest scan as one static HTML file with no external references.
func (q *Q) Report(lang string, withSource bool) ([]byte, error) {
	o, err := q.Overview()
	if err != nil {
		return nil, err
	}
	scan := o.Scan.ID
	abs, _ := filepath.Abs(q.root)
	d := reportData{Repo: filepath.Base(abs), Lang: lang, Generated: time.Now().Format("2006-01-02 15:04"), Overview: o,
		Endpoints: []Endpoint{}, Files: []string{}, Rules: []string{}, Syms: [][]any{}, Edges: [][]any{}, Unresolved: [][]any{}, Flows: map[int]json.RawMessage{}}
	b := &reportBuilder{db: q.db, root: q.root, d: &d, files: map[string]int{}, rules: map[string]int{}, symIdx: map[string]int{}}
	for _, phase := range []func(int64) error{b.addSymbols, b.addEdges, b.addUnresolved} {
		if err := phase(scan); err != nil {
			return nil, err
		}
	}
	if d.Endpoints, err = q.allEndpoints(); err != nil {
		return nil, err
	}
	if d.Metrics, err = q.Metrics(); err != nil {
		return nil, err
	}
	if d.Checks, err = q.checksWith(d.Metrics); err != nil {
		return nil, err
	}
	d.Thresholds = loadConfig(q.root).Thresholds
	d.Fixes = ruleFix
	if withSource { // opt-in: the report then carries the code itself, not only names and locations
		b.addSources()
	}
	// encoding/json escapes <, > and & by default, so no repository string can close the <script> element
	data, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	return []byte(strings.Replace(reportHTML, "__DATA__", string(data), 1)), nil
}

// reportBuilder holds the report being filled and the index tables that turn repeated strings into small numbers.
type reportBuilder struct {
	db                   *sql.DB
	root                 string
	d                    *reportData
	files, rules, symIdx map[string]int
}

// intern returns the index of s in table, appending it the first time; the empty string is -1.
func intern(table *[]string, index map[string]int, s string) int {
	if s == "" {
		return -1
	}
	i, ok := index[s]
	if !ok {
		i = len(*table)
		index[s] = i
		*table = append(*table, s)
	}
	return i
}

func (b *reportBuilder) file(f string) int { return intern(&b.d.Files, b.files, f) }

type reportSym struct {
	id, typ, parent, file, attrs string
	line                         int
	ext                          bool
}

// loadSymbols reads every symbol of the scan and numbers them in order, so parents can be referenced by index.
func (b *reportBuilder) loadSymbols(scan int64) ([]reportSym, error) {
	var syms []reportSym
	rows, err := b.db.Query(`SELECT id, type, COALESCE(parent,''), COALESCE(file,''), COALESCE(l1,0), external, COALESCE(attrs,'{}')
		FROM symbols WHERE scan_id=? ORDER BY external, id`, scan)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r reportSym
		if err := rows.Scan(&r.id, &r.typ, &r.parent, &r.file, &r.line, &r.ext, &r.attrs); err != nil {
			return nil, err
		}
		b.symIdx[r.id] = len(syms)
		syms = append(syms, r)
	}
	rows.Close()
	return syms, nil
}

func (b *reportBuilder) addSymbols(scan int64) error {
	syms, err := b.loadSymbols(scan)
	if err != nil {
		return err
	}
	d := b.d
	for _, r := range syms {
		parent := -1
		if i, ok := b.symIdx[r.parent]; ok {
			parent = i
		}
		ext := 0
		if r.ext {
			ext = 1
		}
		var a symAttrs
		json.Unmarshal([]byte(r.attrs), &a)
		var fl struct{ Flow json.RawMessage }
		if json.Unmarshal([]byte(r.attrs), &fl) == nil && len(fl.Flow) > 2 && !r.ext {
			d.Flows[len(d.Syms)] = maskFlow(fl.Flow)
		}
		d.Syms = append(d.Syms, []any{r.id, r.typ, parent, b.file(r.file), r.line, ext, a.Synthetic, a.Kind, roleOf(a.Annotations), calledAnnotated(a.Annotations)})
	}
	return nil
}

// calledAnnotated is 1 when an annotation means "something else calls this": framework callbacks, mappings, beans.
func calledAnnotated(as []annotation) int {
	annotated := 0
	for _, an := range as {
		if n := simpleName(an.Name); n != "Override" && n != "SuppressWarnings" && n != "Deprecated" && n != "SafeVarargs" && n != "Generated" {
			annotated = 1
		}
	}
	return annotated
}

func (b *reportBuilder) addEdges(scan int64) error {
	rows, err := b.db.Query(`SELECT src, dst, relation, evidence_level, COALESCE(rule,''), COALESCE(file,''), COALESCE(line,0)
		FROM dependencies WHERE scan_id=? ORDER BY src, line, dst, relation`, scan)
	if err != nil {
		return err
	}
	for rows.Next() {
		var src, dst, rel, ev, rule, file string
		var line int
		if err := rows.Scan(&src, &dst, &rel, &ev, &rule, &file, &line); err != nil {
			return err
		}
		s, ok1 := b.symIdx[src]
		t, ok2 := b.symIdx[dst]
		if ok1 && ok2 {
			b.d.Edges = append(b.d.Edges, []any{s, t, rel, ev, intern(&b.d.Rules, b.rules, rule), b.file(file), line})
		}
	}
	rows.Close()
	return nil
}

func (b *reportBuilder) addUnresolved(scan int64) error {
	rows, err := b.db.Query(`SELECT src, text, reason, COALESCE(file,''), COALESCE(line,0) FROM unresolved_refs WHERE scan_id=? ORDER BY reason, file, line`, scan)
	if err != nil {
		return err
	}
	for rows.Next() {
		var src, text, reason, file string
		var line int
		if err := rows.Scan(&src, &text, &reason, &file, &line); err != nil {
			return err
		}
		if s, ok := b.symIdx[src]; ok {
			text = clean(stringLiteral.ReplaceAllString(strings.Join(strings.Fields(text), " "), `"…"`))
			b.d.Unresolved = append(b.d.Unresolved, []any{s, text, reason, b.file(file), line})
		}
	}
	rows.Close()
	return nil
}

// allEndpoints reads every page of the API spec.
func (q *Q) allEndpoints() ([]Endpoint, error) {
	out := []Endpoint{}
	for cursor := ""; ; {
		page, err := q.APISpec("", 200, cursor)
		if err != nil {
			return nil, err
		}
		out = append(out, page.Endpoints...)
		if cursor = page.NextCursor; cursor == "" {
			return out, nil
		}
	}
}

// addSources attaches the text of every referenced file that is still readable and not oversized.
func (b *reportBuilder) addSources() {
	b.d.Sources = map[int]string{}
	for i, f := range b.d.Files {
		if t, err := os.ReadFile(filepath.Join(b.root, f)); err == nil && len(t) <= maxFileSize {
			b.d.Sources[i] = string(t)
		}
	}
}

// Flow texts come from every language: single quotes and backticks are strings too (or one character, which loses nothing).
var anyLiteral = regexp.MustCompile("\"(?:[^\"\\\\]|\\\\.)*\"|'(?:[^'\\\\]|\\\\.)*'|`[^`]*`")

// maskFlow hides string literals in the statement texts of a flow outline, as the Unresolved tab does.
func maskFlow(raw json.RawMessage) json.RawMessage {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var walk func(any)
	walk = func(x any) {
		switch x := x.(type) {
		case []any:
			for _, y := range x {
				walk(y)
			}
		case map[string]any:
			for k, y := range x {
				if t, ok := y.(string); ok && k == "t" {
					x[k] = clean(anyLiteral.ReplaceAllString(t, `"…"`))
				} else {
					walk(y)
				}
			}
		}
	}
	walk(v)
	b, _ := json.Marshal(v)
	return b
}
