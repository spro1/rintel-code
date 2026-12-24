package main

import (
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Impact analysis: which symbols a change touches, and what depends on them.

type ImpactSymbol struct {
	Symbol   Symbol `json:"symbol"`
	Depth    int    `json:"depth" jsonschema:"0 = changed itself, 1 = references a changed symbol, 2 = references one of those, ..."`
	Evidence string `json:"evidence" jsonschema:"weakest evidence on the path from the change to this symbol"`
	Via      string `json:"via,omitempty" jsonschema:"the symbol one step closer to the change"`
	Test     bool   `json:"test,omitempty"`
	MinTests int    `json:"min_tests,omitempty" jsonschema:"changed methods: their cyclomatic complexity, the fewest test cases that run every branch"`
}

type ImpactResult struct {
	Scan         ScanInfo       `json:"scan"`
	Base         string         `json:"base" jsonschema:"the git revision the working tree was compared with"`
	ChangedFiles []string       `json:"changed_files"`
	NotAnalyzed  []string       `json:"not_analyzed" jsonschema:"changed files with no symbols in the index: deleted, not source code, or in a language rintel does not read"`
	Changed      []ImpactSymbol `json:"changed" jsonschema:"symbols whose lines were modified or added"`
	Affected     []ImpactSymbol `json:"affected" jsonschema:"production symbols that depend on the change, nearest first"`
	Endpoints    []Endpoint     `json:"endpoints" jsonschema:"endpoints whose handler changed or depends on the change"`
	Tests        []ImpactSymbol `json:"tests" jsonschema:"test functions that reach the change: the tests worth running"`
	Truncated    bool           `json:"truncated" jsonschema:"true when the depth limit cut the search short"`
}

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// changedLines parses `git diff --unified=0`: file -> changed line ranges on the new side.
func changedLines(root, base string) (map[string][][2]int, []string, error) {
	// The revision comes from a command line or an MCP caller. Passed as is, a value like "--output=/some/file" is a git
	// option, not a revision, and makes git write there.
	if base == "" || strings.HasPrefix(base, "-") {
		return nil, nil, fmt.Errorf("not a git revision: %q", base)
	}
	// the prefixes are spelled out: the user's diff.noprefix or diff.mnemonicPrefix would change what parseDiff strips
	out, err := exec.Command("git", append(gitSafe(root), "diff", "--unified=0", "--no-color", "--no-ext-diff", "--no-textconv", "--relative", "--src-prefix=a/", "--dst-prefix=b/", "--end-of-options", base, "--", ".")...).Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, nil, fmt.Errorf("git diff %s: %s", base, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, nil, fmt.Errorf("impact analysis needs git: %v", err)
	}
	ranges, deleted := parseDiff(string(out))
	addUntracked(root, ranges)
	return ranges, deleted, nil
}

// parseDiff reads unified=0 diff output: changed line ranges per new-side file, and the files deleted.
func parseDiff(out string) (map[string][][2]int, []string) {
	ranges := map[string][][2]int{}
	var deleted []string
	file, old := "", ""
	// A removed line "-- x" prints as "--- x": only where a header can stand is a line read as one. "--- " follows
	// git's own lines (diff, index, mode), never a hunk; "+++ " follows "--- ".
	wasOld, inHunk := false, false
	for _, line := range strings.Split(out, "\n") {
		isOld := !inHunk && strings.HasPrefix(line, "--- ")
		isNew := wasOld && strings.HasPrefix(line, "+++ ")
		switch {
		case isOld:
			old = diffName(line[4:], "a/")
		case isNew:
			file = diffName(line[4:], "b/")
			if file == "/dev/null" {
				deleted = append(deleted, old)
				file = ""
			} else if _, ok := ranges[file]; !ok {
				ranges[file] = nil
			}
		case file != "" && strings.HasPrefix(line, "@@"):
			if rg, ok := hunkRange(line); ok {
				ranges[file] = append(ranges[file], rg)
			}
		}
		wasOld, inHunk = isOld, !isOld && !isNew && line != "" && strings.ContainsRune("@+-\\", rune(line[0]))
	}
	return ranges, deleted
}

// diffName is the path a "--- " or "+++ " line names. git ends a name that has a space with a tab, and writes one with
// a tab, quote, backslash or newline as a C string.
func diffName(s, prefix string) string {
	s = strings.TrimSuffix(s, "\t")
	if strings.HasPrefix(s, `"`) {
		if u, err := strconv.Unquote(s); err == nil {
			s = u
		}
	}
	return strings.TrimPrefix(s, prefix)
}

// hunkRange is the new-side line range of a hunk header.
func hunkRange(line string) ([2]int, bool) {
	m := hunkHeader.FindStringSubmatch(line)
	if m == nil {
		return [2]int{}, false
	}
	start, _ := strconv.Atoi(m[1])
	n := 1
	if m[2] != "" {
		n, _ = strconv.Atoi(m[2])
	}
	if n == 0 { // pure deletion: the line it happened after
		return [2]int{start, start + 1}, true
	}
	return [2]int{start, start + n - 1}, true
}

// addUntracked marks files git does not track yet as new code in full.
func addUntracked(root string, ranges map[string][][2]int) {
	untracked, err := exec.Command("git", append(gitSafe(root), "ls-files", "-z", "--others", "--exclude-standard", "--", ".")...).Output()
	if err != nil {
		return
	}
	for _, f := range strings.Split(string(untracked), "\x00") { // -z: names as they are, whatever characters they have
		if f != "" && !strings.HasPrefix(f, ".ri/") {
			ranges[f] = [][2]int{{1, 1 << 30}}
		}
	}
}

func (q *Q) Impact(base string, depth int) (*ImpactResult, error) {
	si, err := q.scanInfo()
	if err != nil {
		return nil, err
	}
	if base == "" {
		base = "HEAD"
	}
	depth = min(max(depth, 1), 6)
	ranges, deleted, err := changedLines(q.root, base)
	if err != nil {
		return nil, err
	}
	g, err := q.loadGraph(si.ID)
	if err != nil {
		return nil, err
	}
	r := &ImpactResult{Scan: si, Base: base, ChangedFiles: sortedKeys(ranges), NotAnalyzed: deleted, Changed: []ImpactSymbol{}, Affected: []ImpactSymbol{}, Endpoints: []Endpoint{}, Tests: []ImpactSymbol{}}
	if r.NotAnalyzed == nil {
		r.NotAnalyzed = []string{}
	}
	changed := r.changedSymbols(g, ranges)
	seen, truncated := reachBack(changed, depth)
	r.Truncated = truncated
	hit := q.classifyImpact(r, si.ID, seen)
	if err := q.impactEndpoints(r, hit); err != nil {
		return nil, err
	}
	return r, nil
}

// changedSymbols finds the innermost symbol covering each changed range: a method if there is one, else its class, else
// the file. Changed files with no symbols go to NotAnalyzed.
func (r *ImpactResult) changedSymbols(g *graph, ranges map[string][][2]int) map[*gnode]bool {
	byFile := map[string][]*gnode{}
	for _, n := range g.order {
		if !n.ext && n.file != "" && n.synthetic == "" {
			byFile[n.file] = append(byFile[n.file], n)
		}
	}
	changed := map[*gnode]bool{}
	for _, f := range r.ChangedFiles {
		syms := byFile[f]
		if len(syms) == 0 {
			r.NotAnalyzed = append(r.NotAnalyzed, f)
			continue
		}
		for _, rg := range ranges[f] {
			markChanged(changed, syms, rg)
		}
	}
	sort.Strings(r.NotAnalyzed)
	return changed
}

// markChanged marks every non-class symbol overlapping rg, or failing that the smallest class overlapping it.
func markChanged(changed map[*gnode]bool, syms []*gnode, rg [2]int) {
	hit := false
	for _, n := range syms {
		if n.typ != "class" && overlaps(n, rg) {
			changed[n], hit = true, true
		}
	}
	if hit {
		return
	}
	if best := smallestClass(syms, rg); best != nil {
		changed[best] = true
	}
}

// smallestClass is the narrowest class overlapping rg, or nil.
func smallestClass(syms []*gnode, rg [2]int) *gnode {
	var best *gnode
	for _, n := range syms {
		if n.typ == "class" && overlaps(n, rg) && (best == nil || n.l2-n.l1 < best.l2-best.l1) {
			best = n
		}
	}
	return best
}

func overlaps(n *gnode, rg [2]int) bool { return n.l1 <= rg[1] && n.l2 >= rg[0] }

// reachBack walks reverse references breadth-first from the changed symbols, up to depth steps, keeping for each symbol
// the weakest evidence on its path (Depth, Evidence, Via; the rest is filled in later). It reports whether the depth limit cut the search short.
func reachBack(changed map[*gnode]bool, depth int) (map[*gnode]ImpactSymbol, bool) {
	seen := map[*gnode]ImpactSymbol{}
	var frontier []*gnode
	for n := range changed {
		seen[n] = ImpactSymbol{Depth: 0, Evidence: "declared"}
		frontier = append(frontier, n)
	}
	sort.Slice(frontier, func(i, j int) bool { return frontier[i].id < frontier[j].id })
	for d := 1; len(frontier) > 0; d++ {
		if d > depth {
			return seen, true
		}
		frontier = reachStep(seen, frontier, d)
	}
	return seen, false
}

// reachStep visits the unseen referrers of frontier at depth d and returns them, sorted, as the next frontier.
func reachStep(seen map[*gnode]ImpactSymbol, frontier []*gnode, d int) []*gnode {
	var next []*gnode
	for _, n := range frontier {
		for _, e := range n.in {
			if e.rel == "overrides" || e.rel == "routes" {
				continue
			}
			if _, ok := seen[e.src]; ok || e.src.ext {
				continue
			}
			ev := seen[n].Evidence
			if evidenceRank[e.evidence] > evidenceRank[ev] {
				ev = e.evidence
			}
			seen[e.src] = ImpactSymbol{Depth: d, Evidence: ev, Via: n.id}
			next = append(next, e.src)
		}
	}
	sort.Slice(next, func(i, j int) bool { return next[i].id < next[j].id })
	return next
}

// classifyImpact sorts the reached symbols, nearest first, into changed, tests and affected, and returns the ids reached.
func (q *Q) classifyImpact(r *ImpactResult, scanID int64, seen map[*gnode]ImpactSymbol) map[string]bool {
	var all []*gnode
	for n := range seen {
		all = append(all, n)
	}
	sort.Slice(all, func(i, j int) bool {
		if seen[all[i]].Depth != seen[all[j]].Depth {
			return seen[all[i]].Depth < seen[all[j]].Depth
		}
		return all[i].id < all[j].id
	})
	hit := map[string]bool{}
	for _, n := range all {
		is := seen[n]
		is.Symbol, is.Test = q.symbol(scanID, n.id), n.test
		hit[n.id] = true
		switch {
		case is.Depth == 0:
			is.MinTests = n.cc
			r.Changed = append(r.Changed, is)
		case n.test:
			// a test function, or a test file whose tests are top-level calls (test("...", () => ...)); not fixture types
			if n.typ == "method" || n.kind == "file" {
				r.Tests = append(r.Tests, is)
			}
		default:
			r.Affected = append(r.Affected, is)
		}
	}
	return hit
}

// impactEndpoints adds the endpoints whose handler was reached.
func (q *Q) impactEndpoints(r *ImpactResult, hit map[string]bool) error {
	for cursor := ""; ; {
		page, err := q.APISpec("", 200, cursor)
		if err != nil {
			return err
		}
		for _, e := range page.Endpoints {
			if hit[e.Handler] {
				r.Endpoints = append(r.Endpoints, e)
			}
		}
		if cursor = page.NextCursor; cursor == "" {
			return nil
		}
	}
}
