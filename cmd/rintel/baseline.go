package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// The baseline (.ri/baseline.json) lists findings the team has accepted: the ones that were there when the gate was
// introduced, and the ones checked and found harmless. `rintel check` leaves them out and says how many, so the gate
// holds new code to the rules without the old findings having to be fixed first. It is committed and reviewed like
// .ri/config.json.

type baselineEntry struct {
	Rule    string `json:"rule"`
	Symbol  string `json:"symbol,omitempty"`
	File    string `json:"file,omitempty"`
	Message string `json:"message,omitempty"` // only for findings without a symbol, where it is what tells two apart
	Count   int    `json:"count"`
}

type baselineFile struct {
	Version  int             `json:"version"`
	Accepted []baselineEntry `json:"accepted"`
}

// baselineKey identifies a finding without its line, which moves with every edit above it: the rule and the symbol,
// or for a finding outside any symbol (a settings file, a dependency) the file and the message.
func baselineKey(rule, symbol, file, message string) string {
	if symbol != "" {
		return rule + "\x00" + symbol
	}
	return rule + "\x00\x00" + file + "\x00" + message
}

func baselinePath(root string) string { return filepath.Join(root, ".ri", "baseline.json") }

// writeBaseline accepts every finding in c and returns how many.
func writeBaseline(root string, c *CheckResult) (int, error) {
	at := map[string]int{}
	b := baselineFile{Version: 1, Accepted: []baselineEntry{}}
	for _, f := range c.Findings {
		e := baselineEntry{Rule: f.Rule, Symbol: f.Symbol, File: f.File}
		if f.Symbol == "" {
			e.Message = f.Message
		}
		k := baselineKey(e.Rule, e.Symbol, e.File, e.Message)
		i, ok := at[k]
		if !ok {
			i = len(b.Accepted)
			at[k] = i
			b.Accepted = append(b.Accepted, e)
		}
		b.Accepted[i].Count++
	}
	sort.SliceStable(b.Accepted, func(i, j int) bool { // a stable order, so the file's diff in review shows only what changed
		x, y := b.Accepted[i], b.Accepted[j]
		return x.Rule+"\x00"+x.File+"\x00"+x.Symbol+"\x00"+x.Message < y.Rule+"\x00"+y.File+"\x00"+y.Symbol+"\x00"+y.Message
	})
	out, _ := json.MarshalIndent(b, "", "  ")
	return len(c.Findings), os.WriteFile(baselinePath(root), append(out, '\n'), 0o644)
}

// applyBaseline drops the accepted findings from c and records how many were dropped (Accepted) and how many
// accepted findings are gone from the code (BaselineFixed). Without a baseline file it does nothing.
func applyBaseline(root string, c *CheckResult) error {
	raw, err := os.ReadFile(baselinePath(root))
	if err != nil {
		return nil
	}
	var b baselineFile
	if err := json.Unmarshal(raw, &b); err != nil || b.Version != 1 {
		return fmt.Errorf(".ri/baseline.json cannot be read (%v, version %d): fix it, or write it again with `rintel check --update-baseline`", err, b.Version)
	}
	left := map[string]int{}
	for _, e := range b.Accepted {
		left[baselineKey(e.Rule, e.Symbol, e.File, e.Message)] += e.Count
	}
	before := len(c.Findings)
	keepFindings(c, func(f Finding) bool {
		msg := ""
		if f.Symbol == "" {
			msg = f.Message
		}
		k := baselineKey(f.Rule, f.Symbol, f.File, msg)
		if left[k] == 0 {
			return true
		}
		left[k]--
		return false
	})
	c.Accepted = before - len(c.Findings)
	for _, n := range left {
		c.BaselineFixed += n
	}
	return nil
}
