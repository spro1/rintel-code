package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestJavaAdapterUnit compiles the Java adapter with its own unit test (adapter/test/AdapterTest.java) and runs it.
func TestJavaAdapterUnit(t *testing.T) {
	if _, err := exec.LookPath("javac"); err != nil {
		t.Skip("javac not found")
	}
	dir := t.TempDir()
	if out, err := exec.Command("javac", "-nowarn", "-d", dir, filepath.Join("adapter", "Adapter.java"), filepath.Join("adapter", "test", "AdapterTest.java")).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "java", "-cp", dir, "AdapterTest").CombinedOutput(); err != nil {
		t.Fatalf("AdapterTest: %v\n%s", err, out)
	}
}
