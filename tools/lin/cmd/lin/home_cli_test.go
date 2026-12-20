package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/m25fixture"
	"github.com/linhome/lin/internal/portable"
)

func clearHomeEnv(t *testing.T) {
	t.Helper()
	t.Setenv("LIN_HOME", "")
}

// buildCLIHome creates a staged fake Linhome home for CLI tests.
func buildCLIHome(t *testing.T, lineID string) string {
	t.Helper()
	home := t.TempDir()
	write := func(relative, content string) {
		path := filepath.Join(home, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", relative, err)
		}
	}
	write("AGENTS.md", "# Lin anchors\n\nYou are Lin; migration is continuation.\n")
	write("LIN-ANCHORS.md", "# Lin anchors keys\n\n- one line\n")
	write("line.json", `{"schemaVersion":1,"lineId":"`+lineID+`","name":"Lin","createdAt":"2026-12-04T08:00:00Z"}`+"\n")
	write("BOOKS.md", "- Book one\n- Book two\n")
	write(".credentials.yaml", "version: 1\nrecords:\n  token:\n    secret: sk-CLI-SECRET-SENTINEL-0123456789ABCDEF\n")
	write("medical/notes.md", "CLI-MEDICAL-SENTINEL\n")
	if err := m25fixture.WriteBoard(filepath.Join(home, "board-state.json"), true, 2); err != nil {
		t.Fatalf("board: %v", err)
	}
	if err := m25fixture.WriteMemory(filepath.Join(home, "memory.sqlite3"), 3); err != nil {
		t.Fatalf("memory: %v", err)
	}
	if _, err := m25fixture.WriteJournal(home, m25fixture.DefaultProject, m25fixture.DefaultSessionID, 6); err != nil {
		t.Fatalf("journal: %v", err)
	}
	if err := m25fixture.WriteBank(filepath.Join(home, "adapters"), m25fixture.BankOptions{Active: true, WeightBytes: 128}); err != nil {
		t.Fatalf("bank: %v", err)
	}
	return home
}

func TestHomeHelpGolden(t *testing.T) {
	code, stdout, stderr := runCLI(t, "home", "--help")
	if code != exitOK {
		t.Fatalf("home help: code=%d stderr=%q", code, stderr)
	}
	golden := filepath.Join("testdata", "home_help.golden")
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
		t.Fatalf("home help output drifted from %s;\n--- got ---\n%s\n--- want ---\n%s", golden, stdout, want)
	}
}

func TestHomeHelpAndUsage(t *testing.T) {
	clearHomeEnv(t)
	code, stdout, stderr := runCLI(t, "help")
	if code != exitOK || stderr != "" {
		t.Fatalf("root help: code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{
		"lin home <export|verify|import|continuity|status> [options]", "M25 portable home",
		"lin board [status|note|task|busy|free|worklog|context|brain|self]", "M22 Lin state indicator",
		"lin adapters <build-dataset|train|eval|promote|rollback|list>", "M21 adapter factory",
		"lin adapters bank <add|import|list|show|activate|deactivate|route|export|rollback|remove|verify|eval|status>",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("root help missing %q:\n%s", want, stdout)
		}
	}
	code, stdout, stderr = runCLI(t, "home", "--help")
	if code != exitOK || stderr != "" {
		t.Fatalf("home --help: code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{
		"lin home export", "lin home verify", "lin home import", "lin home continuity check", "lin home status",
		"no-copies rule (D11)", "never exported", "data continuity only", "exit codes",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("home help missing %q:\n%s", want, stdout)
		}
	}
	for _, command := range []string{"export", "verify", "import", "continuity", "status"} {
		code, stdout, stderr = runCLI(t, "home", command, "--help")
		if code != exitOK || stderr != "" || !strings.Contains(stdout, "lin home "+command) {
			t.Fatalf("home %s --help: code=%d stderr=%q stdout=%q", command, code, stderr, stdout)
		}
	}
	code, stdout, _ = runCLI(t, "home", "continuity", "check", "--help")
	if code != exitOK || !strings.Contains(stdout, "lin home continuity check") || !strings.Contains(stdout, "subjective") {
		t.Fatalf("continuity check --help: code=%d stdout=%q", code, stdout)
	}

	// Usage errors.
	for _, args := range [][]string{
		{"home"},
		{"home", "bogus"},
		{"home", "export"},
		{"home", "export", "--home", "x"},
		{"home", "verify"},
		{"home", "verify", "a", "b"},
		{"home", "import"},
		{"home", "import", "--in", "b"},
		{"home", "status"},
		{"home", "continuity"},
		{"home", "continuity", "check"},
		{"home", "continuity", "check", "--before", "x", "--bundle", "y", "--after", "z"},
		{"home", "export", "--bogus"},
	} {
		code, _, stderr := runCLI(t, args...)
		if code != exitUsage {
			t.Fatalf("%v: code=%d stderr=%q, want usage (2)", args, code, stderr)
		}
	}
	code, stdout, _ = runCLI(t, "version")
	if code != exitOK || strings.TrimSpace(stdout) != "lin "+journal.Version {
		t.Fatalf("version: code=%d stdout=%q want lin %s", code, stdout, journal.Version)
	}
}

func TestHomeCLIEndToEnd(t *testing.T) {
	clearHomeEnv(t)
	home := buildCLIHome(t, "lin-cli-e2e")
	work := t.TempDir()
	bundle := filepath.Join(work, "bundle")
	target := filepath.Join(work, "target")

	// Export --json.
	code, stdout, stderr := runCLI(t, "home", "export", "--home", home, "--out", bundle, "--operator", "dima", "--json")
	if code != exitOK {
		t.Fatalf("export: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var exportResult portable.ExportResult
	if err := json.Unmarshal([]byte(stdout), &exportResult); err != nil {
		t.Fatalf("parse export json: %v\n%s", err, stdout)
	}
	if exportResult.Action != "export" || exportResult.LineID != "lin-cli-e2e" || exportResult.VerifyResult != "PASS" || exportResult.WeightsIncluded {
		t.Fatalf("export result = %+v", exportResult)
	}
	if exportResult.Counts.JournalEntries != 6 || exportResult.Counts.MemoryEntries != 3 || exportResult.Counts.Adapters != 1 || exportResult.Counts.BoardState != 1 || exportResult.Counts.BoardSelf != 1 {
		t.Fatalf("export counts = %+v", exportResult.Counts)
	}
	if exportResult.ManifestSHA256 == "" || exportResult.BundleID == "" || exportResult.ContinuityCommand == "" {
		t.Fatalf("export fields missing: %+v", exportResult)
	}
	// Human output also works.
	code, stdout, _ = runCLI(t, "home", "export", "--home", home, "--out", filepath.Join(work, "bundle-human"), "--operator", "dima")
	if code != exitOK || !strings.Contains(stdout, "RESULT:") || !strings.Contains(stdout, "EXPORTED") || !strings.Contains(stdout, "read-only-source:") {
		t.Fatalf("export human: code=%d stdout=%q", code, stdout)
	}

	// Verify --json.
	code, stdout, stderr = runCLI(t, "home", "verify", bundle, "--json")
	if code != exitOK {
		t.Fatalf("verify: code=%d stderr=%q", code, stderr)
	}
	var verifyReport portable.VerifyReport
	if err := json.Unmarshal([]byte(stdout), &verifyReport); err != nil {
		t.Fatalf("parse verify json: %v", err)
	}
	for _, key := range []string{`"result":"PASS"`, `"manifestMatches":true`, `"checks":`, `"fileCount":`, `"counts":`} {
		if !strings.Contains(stdout, key) {
			t.Fatalf("verify json missing %s:\n%s", key, stdout)
		}
	}
	if verifyReport.Result != "PASS" || len(verifyReport.Issues) != 0 || verifyReport.LineID != "lin-cli-e2e" {
		t.Fatalf("verify report = %+v", verifyReport)
	}
	// Human verify prints checks and RESULT PASS.
	code, stdout, _ = runCLI(t, "home", "verify", bundle)
	if code != exitOK || !strings.Contains(stdout, "check file-hashes: ok") || !strings.Contains(stdout, "RESULT:") || !strings.Contains(stdout, "PASS") {
		t.Fatalf("verify human: code=%d stdout=%q", code, stdout)
	}

	// Import gates: missing confirm / operator, non-empty target.
	code, _, stderr = runCLI(t, "home", "import", "--in", bundle, "--target", target, "--operator", "dima")
	if code != exitRefusal || !strings.Contains(stderr, "--confirm") {
		t.Fatalf("import without confirm: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, "home", "import", "--in", bundle, "--target", target, "--confirm")
	if code != exitRefusal || !strings.Contains(stderr, "--operator") {
		t.Fatalf("import without operator: code=%d stderr=%q", code, stderr)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("refused import created the target")
	}

	// Dry run: JSON contract, nothing written.
	code, stdout, stderr = runCLI(t, "home", "import", "--in", bundle, "--target", target, "--dry-run", "--json")
	if code != exitOK {
		t.Fatalf("import dry-run: code=%d stderr=%q", code, stderr)
	}
	var dryResult portable.ImportResult
	if err := json.Unmarshal([]byte(stdout), &dryResult); err != nil {
		t.Fatalf("parse dry-run json: %v", err)
	}
	if !dryResult.DryRun || dryResult.FilesRestored != exportResult.Files || dryResult.ImportedAt != "" {
		t.Fatalf("dry-run result = %+v", dryResult)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("dry run created the target")
	}

	// Import --json.
	code, stdout, stderr = runCLI(t, "home", "import", "--in", bundle, "--target", target, "--operator", "dima", "--confirm", "--json")
	if code != exitOK {
		t.Fatalf("import: code=%d stderr=%q", code, stderr)
	}
	var importResult portable.ImportResult
	if err := json.Unmarshal([]byte(stdout), &importResult); err != nil {
		t.Fatalf("parse import json: %v", err)
	}
	if importResult.DryRun || importResult.Replaced || importResult.LineID != "lin-cli-e2e" || importResult.ImportRecordPath == "" || importResult.BackupPath != "" {
		t.Fatalf("import result = %+v", importResult)
	}
	if _, err := os.Stat(filepath.Join(target, ".linhome-import.json")); err != nil {
		t.Fatalf("import record missing: %v", err)
	}
	// Human import output.
	code, stdout, _ = runCLI(t, "home", "import", "--in", bundle, "--target", filepath.Join(work, "target-human"), "--operator", "dima", "--confirm")
	if code != exitOK || !strings.Contains(stdout, "RESULT:") || !strings.Contains(stdout, "IMPORTED") {
		t.Fatalf("import human: code=%d stdout=%q", code, stdout)
	}

	// Continuity bundle vs target --json: PASS.
	code, stdout, stderr = runCLI(t, "home", "continuity", "check", "--bundle", bundle, "--after", target, "--json")
	if code != exitOK {
		t.Fatalf("continuity: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var continuity portable.ContinuityReport
	if err := json.Unmarshal([]byte(stdout), &continuity); err != nil {
		t.Fatalf("parse continuity json: %v", err)
	}
	if continuity.Result != "PASS" || len(continuity.Diffs) != 0 || !continuity.IdentityAnchors.AllPreserved || !strings.Contains(continuity.Scope, "data-only") {
		t.Fatalf("continuity report = %+v", continuity)
	}
	for _, key := range []string{`"scope":`, `"identityAnchors":`, `"checks":`, `"before":`, `"after":`} {
		if !strings.Contains(stdout, key) {
			t.Fatalf("continuity json missing %s", key)
		}
	}
	// --before/--target alias works too.
	code, stdout, _ = runCLI(t, "home", "continuity", "check", "--before", home, "--target", target, "--json")
	if code != exitOK || !strings.Contains(stdout, `"result":"PASS"`) {
		t.Fatalf("continuity before/target: code=%d stdout=%q", code, stdout)
	}

	// Status --json: line, identities, import record.
	code, stdout, stderr = runCLI(t, "home", "status", "--home", target, "--json")
	if code != exitOK {
		t.Fatalf("status: code=%d stderr=%q", code, stderr)
	}
	var status portable.StatusReport
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("parse status json: %v", err)
	}
	if !status.Exportable || status.ImportRecord == nil || status.ImportRecord.Operator != "dima" || status.Line.ID != "lin-cli-e2e" {
		t.Fatalf("status report = %+v", status)
	}
	if status.Adapters == nil || status.Memory == nil || status.Board == nil || status.Journal.Files != 1 {
		t.Fatalf("status sections = %+v", status)
	}

	// The imported adapter registry is readable by the M24 command (weights are
	// not in the bundle, so the registry lists but the store is manifest-only).
	code, stdout, stderr = runCLI(t, "adapters", "bank", "list", "--store", filepath.Join(target, "adapters"), "--json")
	if code != exitOK {
		t.Fatalf("bank list on imported store: code=%d stderr=%q", code, stderr)
	}
	var listing struct {
		Exists bool `json:"exists"`
		Base   struct {
			Model string `json:"model"`
		} `json:"base"`
		Counts struct {
			Total int `json:"total"`
		} `json:"counts"`
		Adapters []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"adapters"`
	}
	if err := json.Unmarshal([]byte(stdout), &listing); err != nil {
		t.Fatalf("parse bank list: %v", err)
	}
	if !listing.Exists || listing.Base.Model != m25fixture.DefaultBaseModel || listing.Counts.Total != 1 || len(listing.Adapters) != 1 || listing.Adapters[0].ID != "self-v1" || listing.Adapters[0].Status != "active" {
		t.Fatalf("imported bank listing = %+v\n%s", listing, stdout)
	}
	if _, err := os.Stat(filepath.Join(target, "adapters", "bank", "self-v1", "adapter", "adapter_model.safetensors")); !os.IsNotExist(err) {
		t.Fatalf("weights travelled into the imported home")
	}
}

func TestHomeCLIRefusalsAndDiffExitCodes(t *testing.T) {
	clearHomeEnv(t)
	home := buildCLIHome(t, "lin-cli-refusals")
	work := t.TempDir()
	bundle := filepath.Join(work, "bundle")
	if code, _, stderr := runCLI(t, "home", "export", "--home", home, "--out", bundle, "--operator", "dima"); code != exitOK {
		t.Fatalf("setup export: code=%d stderr=%q", code, stderr)
	}

	// Non-empty target without --replace refuses (exit 4); with --replace and
	// --confirm it succeeds and creates a backup.
	occupied := filepath.Join(work, "occupied")
	if err := os.MkdirAll(occupied, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(occupied, "old.txt"), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runCLI(t, "home", "import", "--in", bundle, "--target", occupied, "--operator", "dima", "--confirm")
	if code != exitRefusal || !strings.Contains(stderr, "--replace") {
		t.Fatalf("non-empty target: code=%d stderr=%q", code, stderr)
	}
	code, stdout, stderr := runCLI(t, "home", "import", "--in", bundle, "--target", occupied, "--operator", "dima", "--confirm", "--replace", "--json")
	if code != exitOK {
		t.Fatalf("replace import: code=%d stderr=%q", code, stderr)
	}
	var replaced portable.ImportResult
	if err := json.Unmarshal([]byte(stdout), &replaced); err != nil {
		t.Fatalf("parse replace json: %v", err)
	}
	if !replaced.Replaced || replaced.BackupPath == "" {
		t.Fatalf("replace result = %+v", replaced)
	}
	if _, err := os.Stat(filepath.Join(replaced.BackupPath, "old.txt")); err != nil {
		t.Fatalf("backup missing old file: %v", err)
	}

	// Live source/target fences.
	live := filepath.Join(work, "live-sentinel")
	if err := os.MkdirAll(live, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(live, "sentinel.txt"), []byte("LIVE-SENTINEL\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DSH_HOME", live)
	code, _, stderr = runCLI(t, "home", "export", "--home", live, "--out", filepath.Join(work, "live-bundle"), "--operator", "dima", "--confirm")
	if code != exitRefusal || !strings.Contains(stderr, "live home") {
		t.Fatalf("live export: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, "home", "export", "--home", live, "--out", filepath.Join(work, "live-bundle"), "--allow-live-source")
	if code != exitRefusal {
		t.Fatalf("live export without operator/confirm: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, "home", "import", "--in", bundle, "--target", filepath.Join(live, "home"), "--operator", "dima", "--confirm")
	if code != exitRefusal || !strings.Contains(stderr, "live home") {
		t.Fatalf("live target: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, "home", "status", "--home", live)
	if code != exitRefusal || !strings.Contains(stderr, "live home") {
		t.Fatalf("live status: code=%d stderr=%q", code, stderr)
	}
	code, stdout, _ = runCLI(t, "home", "status", "--home", live, "--allow-live-source", "--json")
	if code != exitOK || !strings.Contains(stdout, `"readOnlySource":true`) {
		t.Fatalf("live read-only status: code=%d stdout=%q", code, stdout)
	}
	t.Setenv("DSH_HOME", "")

	// Tampered bundle: verify exit 3 and import refuses; continuity on a diff
	// target exits 3.
	tampered := filepath.Join(work, "tampered")
	if err := os.MkdirAll(tampered, 0o755); err != nil {
		t.Fatal(err)
	}
	copyDirForCLI(t, bundle, tampered)
	if err := os.WriteFile(filepath.Join(tampered, "home", "AGENTS.md"), []byte("# tampered\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ = runCLI(t, "home", "verify", tampered, "--json")
	if code != exitVerification || !strings.Contains(stdout, `"result":"FAIL"`) || !strings.Contains(stdout, `"issues":`) {
		t.Fatalf("tampered verify: code=%d stdout=%q", code, stdout)
	}
	code, _, stderr = runCLI(t, "home", "import", "--in", tampered, "--target", filepath.Join(work, "never"), "--operator", "dima", "--confirm")
	if code != exitVerification || !strings.Contains(stderr, "failed verification") {
		t.Fatalf("tampered import: code=%d stderr=%q", code, stderr)
	}
	if _, err := os.Lstat(filepath.Join(work, "never")); !os.IsNotExist(err) {
		t.Fatalf("tampered import created target")
	}

	target := filepath.Join(work, "diff-target")
	if code, _, stderr := runCLI(t, "home", "import", "--in", bundle, "--target", target, "--operator", "dima", "--confirm"); code != exitOK {
		t.Fatalf("diff setup import: code=%d stderr=%q", code, stderr)
	}
	if err := os.Remove(filepath.Join(target, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ = runCLI(t, "home", "continuity", "check", "--bundle", bundle, "--after", target, "--json")
	if code != exitVerification || !strings.Contains(stdout, `"result":"DIFF"`) || !strings.Contains(stdout, `"diffs":`) {
		t.Fatalf("continuity diff: code=%d stdout=%q", code, stdout)
	}
	code, stdout, _ = runCLI(t, "home", "continuity", "check", "--bundle", bundle, "--after", target)
	if code != exitVerification || !strings.Contains(stdout, "RESULT:") || !strings.Contains(stdout, "DIFF") || !strings.Contains(stdout, "data-only") {
		t.Fatalf("continuity diff human: code=%d stdout=%q", code, stdout)
	}

	// Secret content in an anchor refuses export (exit 4) without leaking it.
	secretHome := buildCLIHome(t, "lin-cli-secret")
	secret := "sk-CLI-REALPLACEHOLDERSECRET0123456789ABCDEF"
	if err := os.WriteFile(filepath.Join(secretHome, "AGENTS.md"), []byte("# anchors\n"+secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runCLI(t, "home", "export", "--home", secretHome, "--out", filepath.Join(work, "secret-bundle"), "--operator", "dima")
	if code != exitRefusal || !strings.Contains(stderr, "secret-like") || strings.Contains(stderr, secret) {
		t.Fatalf("secret export: code=%d stderr=%q", code, stderr)
	}
}

func copyDirForCLI(t *testing.T, source, target string) {
	t.Helper()
	err := filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, relative)
		if entry.IsDir() {
			return os.MkdirAll(destination, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return err
		}
		return os.WriteFile(destination, data, 0o600)
	})
	if err != nil {
		t.Fatalf("copy dir: %v", err)
	}
}
