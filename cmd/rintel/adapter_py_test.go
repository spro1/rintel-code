package main

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

// TestPyAdapterUnit runs the Python adapter's own unit test (adapter/test_py_adapter.py).
func TestPyAdapterUnit(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not found")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "python3", "-I", "-B", "adapter/test_py_adapter.py").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
