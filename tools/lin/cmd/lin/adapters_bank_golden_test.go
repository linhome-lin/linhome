package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAdaptersBankHelpGolden pins the stable `lin adapters bank --help` text.
// Regenerate deliberately with UPDATE_GOLDENS=1 go test ./cmd/lin -run TestAdaptersBankHelpGolden.
func TestAdaptersBankHelpGolden(t *testing.T) {
	code, stdout, stderr := runCLI(t, "adapters", "bank", "--help")
	if code != exitOK {
		t.Fatalf("bank help: code=%d stderr=%q", code, stderr)
	}
	golden := filepath.Join("testdata", "adapters_bank_help.golden")
	if os.Getenv("UPDATE_GOLDENS") == "1" {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatalf("mkdir testdata: %v", err)
		}
		if err := os.WriteFile(golden, []byte(stdout), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden %s: %v (run with UPDATE_GOLDENS=1 to create it)", golden, err)
	}
	if stdout != string(want) {
		t.Fatalf("bank help output drifted from %s;\n--- got ---\n%s\n--- want ---\n%s", golden, stdout, want)
	}
}
