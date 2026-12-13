package journal

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsPathWithin(t *testing.T) {
	base := filepath.Join("C:", "home", "sessions")
	cases := []struct {
		child string
		want  bool
	}{
		{filepath.Join(base, "project", "session"), true},
		{base, true},
		{filepath.Join(base, "..", "other"), false},
		{filepath.Join("C:", "home", "sessions2"), false},
		{filepath.Join("C:", "home"), false},
	}
	for _, testCase := range cases {
		if got := IsPathWithin(testCase.child, base); got != testCase.want {
			t.Fatalf("IsPathWithin(%q, %q) = %v, want %v", testCase.child, base, got, testCase.want)
		}
	}
}

func TestSafeRelativePath(t *testing.T) {
	cases := map[string]bool{
		"segments/0001-000000-000002.jsonl.zstd":  true,
		"segments\\0001-000000-000002.jsonl.zstd": true,
		"":                      false,
		"../escape":             false,
		"segments/../../escape": false,
		`segments\..\escape`:    false,
		"C:/absolute":           false,
		"/absolute":             false,
		`\absolute`:             false,
		"C:relative":            false,
	}
	for relative, want := range cases {
		if got := safeRelativePath(relative); got != want {
			t.Fatalf("safeRelativePath(%q) = %v, want %v", relative, got, want)
		}
	}
}

func TestIsLiveJournalPath(t *testing.T) {
	t.Setenv("DSH_HOME", "")
	cases := map[string]bool{
		filepath.Join("C:", "Users", "x", ".dsh", "sessions", "proj", "s", "session.v4.jsonl.zstd"): true,
		filepath.Join("C:", "home", "sessions", "proj", "s", "session.v4.jsonl.zstd"):               false,
		filepath.Join("D:", "archive", "proj", "s", "session.v4.jsonl.zstd"):                        false,
	}
	for path, want := range cases {
		if got := IsLiveJournalPath(path); got != want {
			t.Fatalf("IsLiveJournalPath(%q) = %v, want %v", path, got, want)
		}
	}

	home := filepath.Join("E:", "LinhomeLab", "home")
	t.Setenv("DSH_HOME", home)
	if !IsLiveJournalPath(filepath.Join(home, "sessions", "proj", "s", "session.v4.jsonl.zstd")) {
		t.Fatalf("DSH_HOME/sessions path was not recognized as live")
	}
	if IsLiveJournalPath(filepath.Join(home, "storages", "sessions.json")) {
		t.Fatalf("a non-sessions path under DSH_HOME was flagged live")
	}
	t.Setenv("DSH_HOME", "")
	if got := IsLiveJournalPath(os.TempDir()); got {
		t.Fatalf("temp dir was flagged live")
	}
}
