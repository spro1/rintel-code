package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Config is the optional, committed .ri/config.json. Every field has a default; unknown fields are an error so a
// typo in a threshold name does not silently do nothing.
type Config struct {
	Exclude    []string   `json:"exclude"`    // glob patterns of paths to leave out, e.g. "**/*.pb.go", "legacy/**"
	Thresholds Thresholds `json:"thresholds"` // limits used by `rintel check`
	Disable    []string   `json:"disable"`    // rule ids to switch off
	Debt       DebtConfig `json:"debt"`       // minutes behind the technical debt ratio
	exclude    []*regexp.Regexp
	err        error
}

func loadConfig(root string) *Config {
	c := &Config{Thresholds: defaultThresholds, Debt: defaultDebt}
	b, err := os.ReadFile(filepath.Join(root, ".ri", "config.json"))
	if err != nil {
		return c
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(c); err != nil {
		return &Config{Thresholds: defaultThresholds, Debt: defaultDebt, err: fmt.Errorf(".ri/config.json: %v", err)}
	}
	for name, v := range map[string]int{"cc": c.Thresholds.CC, "method_loc": c.Thresholds.MethodLOC, "nesting": c.Thresholds.Nesting, "params": c.Thresholds.Params,
		"wmc": c.Thresholds.WMC, "class_loc": c.Thresholds.ClassLOC, "cbo": c.Thresholds.CBO, "lcom": c.Thresholds.LCOM} {
		if v < 1 { // a zero or negative limit would flag everything; to switch a rule off there is "disable"
			c.err = fmt.Errorf(".ri/config.json: threshold %q must be 1 or more, got %d", name, v)
		}
	}
	if c.Debt.DevMinutesPerLOC <= 0 || c.Debt.RefactorMinutesPerLOC <= 0 {
		c.err = fmt.Errorf(".ri/config.json: debt minutes per line must be more than 0")
	}
	for _, id := range c.Disable {
		if ruleTitles[id] == "" {
			c.err = fmt.Errorf(".ri/config.json: unknown rule %q in disable", id)
		}
	}
	for _, g := range c.Exclude {
		c.exclude = append(c.exclude, globRegexp(g))
	}
	return c
}

// globRegexp turns a path glob into a regexp: ** crosses directories, * and ? stay inside one path element.
func globRegexp(glob string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	// by character: a byte of a non-ASCII name is not one. A trailing slash only says "directory": "gen/**/" is "gen/**"
	rs := []rune(strings.TrimSuffix(glob, "/"))
	for i := 0; i < len(rs); i++ {
		switch c := rs[i]; {
		case c == '*' && i+1 < len(rs) && rs[i+1] == '*':
			i++
			if i+1 < len(rs) && rs[i+1] == '/' { // "**/": any directories, or none at all
				b.WriteString("(.*/)?")
				i++
			} else {
				b.WriteString(".*")
			}
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("(/.*)?$") // a pattern naming a directory covers what is inside it
	return regexp.MustCompile(b.String())
}

func (c *Config) excluded(rel string) bool {
	for _, re := range c.exclude {
		if re.MatchString(rel) {
			return true
		}
	}
	return false
}
