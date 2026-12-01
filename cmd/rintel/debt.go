package main

import (
	"math"
	"sort"
)

// Technical debt in the SQALE sense: the time to fix what is wrong, as a share of the time to write the code anew.
// Three parts, each in minutes:
//   - structure: methods and classes over the limits of `rintel check`, by how far over, times their lines
//     (the method view and the class view see the same lines, so the two are averaged, not added);
//   - cycles: package pairs that depend on each other in both directions, as a share of the pairs with any dependency;
//   - findings: every other finding, a fixed time by severity, security weighted higher.

type Debt struct {
	Grade      string     `json:"grade" jsonschema:"S (ratio under 3%), A (under 5%), B (under 10%), C (under 20%) or D"`
	Ratio      float64    `json:"ratio" jsonschema:"technical debt ratio in percent: minutes / dev_minutes × 100"`
	Minutes    int        `json:"minutes" jsonschema:"structure + cycles + findings"`
	DevMinutes int        `json:"dev_minutes" jsonschema:"time to write the production code anew: code lines × dev_minutes_per_loc"`
	Structure  int        `json:"structure" jsonschema:"methods and classes over the limits: (method debt + class debt) / 2"`
	Cycles     int        `json:"cycles" jsonschema:"packages that depend on each other in both directions"`
	Findings   int        `json:"findings" jsonschema:"the other findings: security, cycles between classes, layers, unused and untested code"`
	Hotspots   []DebtItem `json:"hotspots" jsonschema:"the methods and classes holding the most debt, worst first"`
}

type DebtItem struct {
	Symbol  string `json:"symbol"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	Minutes int    `json:"minutes"`
}

// DebtConfig is the "debt" section of .ri/config.json.
type DebtConfig struct {
	DevMinutesPerLOC      float64 `json:"dev_minutes_per_loc"`      // writing one line anew; 30 is the SQALE convention
	RefactorMinutesPerLOC float64 `json:"refactor_minutes_per_loc"` // reworking one line of code that is twice over every limit
}

var defaultDebt = DebtConfig{DevMinutesPerLOC: 30, RefactorMinutesPerLOC: 10}

// Rules whose cost is already in the structure and cycle parts.
var structuralRules = map[string]bool{"complex-method": true, "long-method": true, "deep-nesting": true, "many-parameters": true,
	"large-class": true, "high-coupling": true, "low-cohesion": true, "god-class": true, "package-cycle": true}

const (
	godClassWeight = 0.5 // a god class adds half its lines again: splitting it touches every caller
	cycleWeight    = 0.9
)

var grades = []struct {
	grade string
	below float64
}{{"S", 3}, {"A", 5}, {"B", 10}, {"C", 20}, {"D", math.Inf(1)}}

// excess is 0 at the limit and 1 at twice the limit.
func excess(v, limit int) float64 {
	return math.Max(0, math.Min(1, float64(v-limit)/float64(limit)))
}

func technicalDebt(m *Metrics, d *DepsResult, findings []Finding, th Thresholds, dc DebtConfig) *Debt {
	t := dc.RefactorMinutesPerLOC
	r := &Debt{}
	per := map[string]*DebtItem{}
	methods := debtMethods(m, th, t, per)
	classes := debtClasses(m, th, t, per)
	loc := debtCodeLines(m)
	cycles := debtCycles(d, loc, t)
	fmins := debtFindings(findings, per)
	r.Structure, r.Cycles, r.Findings = int(math.Round((methods+classes)/2)), int(math.Round(cycles)), int(math.Round(fmins))
	r.Minutes = r.Structure + r.Cycles + r.Findings
	r.DevMinutes = int(math.Round(float64(loc) * dc.DevMinutesPerLOC))
	if r.DevMinutes > 0 {
		r.Ratio = round2(float64(r.Minutes) / float64(r.DevMinutes) * 100)
	}
	r.Grade = debtGrade(r.Ratio)
	r.Hotspots = debtHotspots(per)
	return r
}

// debtAdd charges min minutes to the symbol id in per.
func debtAdd(per map[string]*DebtItem, id, file string, line int, min float64) {
	if min <= 0 {
		return
	}
	x := per[id]
	if x == nil {
		x = &DebtItem{Symbol: id, File: file, Line: line}
		per[id] = x
	}
	x.Minutes += int(math.Round(min))
}

func debtMethods(m *Metrics, th Thresholds, t float64, per map[string]*DebtItem) float64 {
	methods := 0.0
	for _, x := range m.Methods {
		if x.Test || x.Generated {
			continue
		}
		risk := (excess(x.CC, th.CC) + excess(x.LOC, th.MethodLOC) + excess(x.Nesting, th.Nesting) + excess(x.Params, th.Params)) / 4
		methods += risk * float64(x.LOC) * t
		debtAdd(per, x.ID, x.File, x.Line, risk*float64(x.LOC)*t/2)
	}
	return methods
}

func debtClasses(m *Metrics, th Thresholds, t float64, per map[string]*DebtItem) float64 {
	classes := 0.0
	for _, c := range m.Classes {
		if c.Test || c.Generated || c.Kind == "file" { // a Go, TS or Python file is not a class: its functions are counted as methods
			continue
		}
		risk := (excess(c.WMC, th.WMC) + excess(c.LOC, th.ClassLOC) + excess(c.CBO, th.CBO) + excess(c.LCOM, th.LCOM)) / 4
		if isGodClass(c) {
			risk += godClassWeight
		}
		classes += risk * float64(c.LOC) * t
		debtAdd(per, c.ID, c.File, c.Line, risk*float64(c.LOC)*t/2)
	}
	return classes
}

// debtCodeLines counts the production code lines.
func debtCodeLines(m *Metrics) int {
	loc := 0
	for _, f := range m.Files {
		if !f.Test && !f.Generated {
			loc += f.Code
		}
	}
	return loc
}

// debtCycles is the share of dependent package pairs that depend both ways, times the code.
func debtCycles(d *DepsResult, loc int, t float64) float64 {
	dep := map[[2]string]bool{}
	for _, x := range d.Dependencies {
		dep[[2]string{x.From, x.To}] = true
	}
	pairs, both := 0, 0
	for k := range dep {
		if k[0] < k[1] || !dep[[2]string{k[1], k[0]}] {
			pairs++ // each unordered pair once
		}
		if k[0] < k[1] && dep[[2]string{k[1], k[0]}] {
			both++
		}
	}
	if pairs == 0 {
		return 0
	}
	return float64(both) / float64(pairs) * float64(loc) * t * cycleWeight
}

// debtFindings charges every non-structural finding a fixed time by severity.
func debtFindings(findings []Finding, per map[string]*DebtItem) float64 {
	fmins := 0.0
	for _, f := range findings {
		if structuralRules[f.Rule] {
			continue
		}
		min := 30.0
		if f.Severity == "note" {
			min = 10
		}
		if ruleDomain[f.Rule] == "security" {
			min *= 1.2
		}
		fmins += min
		if f.Symbol != "" {
			debtAdd(per, f.Symbol, f.File, f.Line, min)
		}
	}
	return fmins
}

func debtGrade(ratio float64) string {
	for _, g := range grades {
		if ratio < g.below {
			return g.grade
		}
	}
	return ""
}

// debtHotspots is the ten symbols with the most minutes, worst first.
func debtHotspots(per map[string]*DebtItem) []DebtItem {
	hs := []DebtItem{}
	for _, x := range per {
		hs = append(hs, *x)
	}
	sort.Slice(hs, func(i, j int) bool {
		a, b := hs[i], hs[j]
		return a.Minutes > b.Minutes || a.Minutes == b.Minutes && a.Symbol < b.Symbol
	})
	if len(hs) > 10 {
		hs = hs[:10]
	}
	return hs
}

// isGodClass is PMD's GodClass rule (Lanza and Marinescu): complex, using other classes' data, and incohesive.
func isGodClass(c ClassMetric) bool {
	return c.Kind != "file" && c.WMC >= 47 && c.ATFD > 5 && c.TCC < 1.0/3
}
