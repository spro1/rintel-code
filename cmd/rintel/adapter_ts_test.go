package main

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// TestTSAdapterUnit runs the adapter's own node:test suite against the bundled compiler.
func TestTSAdapterUnit(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found")
	}
	dir, err := tsAdapterDir()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "--test", "adapter/ts-adapter.test.js")
	cmd.Env = append(os.Environ(), "RINTEL_TS_DIR="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}
