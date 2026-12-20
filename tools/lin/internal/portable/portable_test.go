package portable

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/m25fixture"
)

// testNow is a fixed clock so bundle ids, timestamps and backups are stable.
func testNow() time.Time { return time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC) }

type testHomeOptions struct {
	lineID        string
	journalEvents int
	memories      int
	boardSelf     bool
	boardNotes    int
	bank          bool
	legacyBank    bool
	includeBooks  bool
	addExcluded   bool
	plainJournal  bool
}

// buildTestHome creates a staged fake Linhome home with the allowlisted data
// and (optionally) the excluded categories a real home carries.
func buildTestHome(t *testing.T, opts testHomeOptions) string {
	t.Helper()
	home := t.TempDir()
	if opts.journalEvents == 0 {
		opts.journalEvents = 6
	}
	if opts.memories == 0 {
		opts.memories = 3
	}
	if opts.boardNotes == 0 {
		opts.boardNotes = 2
	}
	write := func(relative, content string) {
		path := filepath.Join(home, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", relative, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", relative, err)
		}
	}
	write("AGENTS.md", "# Lin anchors\n\nYou are Lin; keep the line.\n")
	write("LIN-ANCHORS.md", "# Lin anchor keys\n\n- one line\n- migration is continuation, not cloning\n")
	write("PLAN.md", "# Plan\n\nM25 portable home.\n")
	write("README.md", "# Home README\n\nA staged test home.\n")
	if opts.lineID != "" {
		write("line.json", `{"schemaVersion":1,"lineId":"`+opts.lineID+`","name":"Lin","createdAt":"2026-12-04T08:00:00Z"}`+"\n")
	}
	if opts.includeBooks {
		write("BOOKS.md", "- Book one\n- Book two\n")
		write("books/list.json", `{"books":[{"title":"Book one"},{"title":"Book two"},{"title":"Book three"}]}`+"\n")
	}
	if err := m25fixture.WriteBoard(filepath.Join(home, "board-state.json"), opts.boardSelf, opts.boardNotes); err != nil {
		t.Fatalf("write board: %v", err)
	}
	if err := m25fixture.WriteMemory(filepath.Join(home, "memory.sqlite3"), opts.memories); err != nil {
		t.Fatalf("write memory: %v", err)
	}
	if opts.plainJournal {
		write("sessions/--D-Projects-m25-test--/session-m25-plain-0001/session.v4.jsonl",
			`{"type":"session","version":4,"id":"session-m25-plain-0001","createdAt":1760000000000,"isSeeded":false,"delegationDepth":0,"cwd":"D:\\Projects\\m25-test","parentSession":null,"origin":null,"agentPreset":"standard"}`+"\n"+
				`{"type":"user/message","seq":0,"time":1760000000001,"data":{"role":"user","content":[{"type":"text","text":"hello"}]}}`+"\n")
	} else {
		if _, err := m25fixture.WriteJournal(home, m25fixture.DefaultProject, m25fixture.DefaultSessionID, opts.journalEvents); err != nil {
			t.Fatalf("write journal: %v", err)
		}
	}
	if opts.legacyBank {
		if err := m25fixture.WriteLegacyStore(filepath.Join(home, "adapters"), "20261216-1200", 96); err != nil {
			t.Fatalf("write legacy bank: %v", err)
		}
	} else if opts.bank {
		if err := m25fixture.WriteBank(filepath.Join(home, "adapters"), m25fixture.BankOptions{Active: true, WeightBytes: 128}); err != nil {
			t.Fatalf("write bank: %v", err)
		}
	}
	if opts.addExcluded {
		write(".credentials.yaml", "version: 1\nrecords:\n  token:\n    secret: sk-TEST-PLACEHOLDER-SECRET-VALUE-0123456789\n")
		write("secrets.txt", "M25-TEST-SECRET-SENTINEL-4f2a\n")
		write("medical/notes.md", "M25-TEST-MEDICAL-SENTINEL private notes\n")
		write("medical-record.json", `{"sentinel":"M25-TEST-MEDICAL-SENTINEL"}`+"\n")
		write("creds.dpapi", "M25-TEST-DPAPI-SENTINEL")
		write("profiles/web/package.json", `{"name":"web"}`+"\n")
		write("snapshots/old/AGENTS.md", "# excluded snapshot\n")
		write("workspace/project.txt", "excluded workspace\n")
		write("attachments/v1/object.bin", "binary")
		write("storages/schedule.json", `{"unit":{"name":"schedule"}}`+"\n")
		write("sessions/"+m25fixture.DefaultProject+"/session-m25-drill-0001/session.lock", "lock")
	}
	return home
}

// treeHashes returns path->sha256 for every regular file under root.
func treeHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(relative)] = sha256Hex(data)
		return nil
	})
	if err != nil {
		t.Fatalf("hash tree %s: %v", root, err)
	}
	return out
}

func assertTreesEqual(t *testing.T, label string, before, after map[string]string) {
	t.Helper()
	if reflect.DeepEqual(before, after) {
		return
	}
	t.Fatalf("%s: tree changed\nbefore keys=%d after keys=%d", label, len(before), len(after))
}

func exportGood(t *testing.T, home string, extra func(*ExportOptions)) (string, *ExportResult) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "bundle")
	opts := ExportOptions{Home: home, Out: out, Operator: "dima", Now: testNow}
	if extra != nil {
		extra(&opts)
	}
	result, err := Export(opts)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	return out, result
}

func copyTree(t *testing.T, source, target string) {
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
		t.Fatalf("copy tree %s -> %s: %v", source, target, err)
	}
}

// readManifestForTest loads a bundle manifest (the verify path is exercised
// separately).
func readManifestForTest(t *testing.T, bundle string) *Manifest {
	t.Helper()
	manifest, _, err := readVerifiedManifest(bundle)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	return manifest
}

// rewriteManifestForTest writes a modified manifest and updates manifest.sha256
// so the test isolates the semantic check under examination.
func rewriteManifestForTest(t *testing.T, bundle string, manifest *Manifest) {
	t.Helper()
	data, err := canonicalManifestBytes(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bundle, ManifestFileName), data, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bundle, ManifestSHAFileName), []byte(sha256Hex(data)+"  "+ManifestFileName+"\n"), 0o600); err != nil {
		t.Fatalf("write manifest.sha256: %v", err)
	}
}

func issueCodes(report *VerifyReport) []string {
	codes := make([]string, 0, len(report.Issues))
	for _, issue := range report.Issues {
		codes = append(codes, issue.Code)
	}
	sort.Strings(codes)
	return codes
}

func hasIssue(report *VerifyReport, code, pathContains, detailContains string) bool {
	for _, issue := range report.Issues {
		if issue.Code != code {
			continue
		}
		if pathContains != "" && !strings.Contains(issue.Path, pathContains) {
			continue
		}
		if detailContains != "" && !strings.Contains(issue.Detail, detailContains) {
			continue
		}
		return true
	}
	return false
}

func TestManifestRoundtripAndSchema(t *testing.T) {
	now := testNow()
	manifest := &Manifest{
		SchemaVersion: SchemaVersion,
		Kind:          Kind,
		Tool:          Tool,
		ToolVersion:   ToolVersion,
		BundleID:      "m25-test-0001",
		CreatedAt:     now.UTC().Format(time.RFC3339),
		ExportedBy:    "dima",
		Source:        SourceInfo{Home: `D:\test\home`, ReadOnlySource: false},
		LineID:        "lin-0123456789abcdef",
		Line:          LineInfo{ID: "lin-0123456789abcdef", Name: "Lin", CreatedAt: "2026-12-04T08:00:00Z", Source: "derived-anchors"},
		Versions:      Versions{Lin: ToolVersion, BundleFormat: 1, JournalFormat: 4},
		Counts:        Counts{Files: 1, TotalBytes: 3},
		Files:         []File{{Path: "line.json", Kind: KindLine, Bytes: 3, Sha256: sha256Hex([]byte("abc"))}},
		Anchors:       Anchors{IdentityKeys: []string{"AGENTS.md"}},
		Journal:       JournalSummary{Sessions: []SessionInfo{}},
		Weights:       WeightsInfo{Note: WeightsNote},
		Excluded:      ExcludedInfo{Categories: ExcludedCategories(), Note: ExcludedNote},
		SecretScan:    SecretScan{Rules: SecretRuleNames(), ScannedFiles: 1, Note: SecretNote},
	}
	data, err := canonicalManifestBytes(manifest)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	again, err := canonicalManifestBytes(manifest)
	if err != nil || string(data) != string(again) {
		t.Fatalf("canonical manifest bytes are not deterministic")
	}
	var decoded Manifest
	if err := parseManifestStrict(data, &decoded); err != nil {
		t.Fatalf("strict parse: %v", err)
	}
	if !reflect.DeepEqual(*manifest, decoded) {
		t.Fatalf("manifest roundtrip differs:\nwant %+v\ngot  %+v", *manifest, decoded)
	}
	if err := validateManifestSchema(&decoded); err != nil {
		t.Fatalf("validate schema: %v", err)
	}
	// A trailing JSON value and unknown field must be rejected.
	if err := parseManifestStrict(append(data, []byte("{}\n")...), &Manifest{}); err == nil {
		t.Fatalf("trailing JSON accepted")
	}
	if err := parseManifestStrict([]byte(`{"schemaVersion":1,"bogus":true}`), &Manifest{}); err == nil {
		t.Fatalf("unknown field accepted")
	}
}

func TestExportVerifyImportContinuityHappyPath(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-happy", bank: true, boardSelf: true, includeBooks: true, addExcluded: true})
	before := treeHashes(t, home)
	bundle, result := exportGood(t, home, nil)
	if result.LineID != "lin-m25-happy" || result.VerifyResult != "PASS" || result.ReadOnlySource {
		t.Fatalf("export result = %+v", result)
	}
	assertTreesEqual(t, "source home after export", before, treeHashes(t, home))
	if result.Counts.JournalEntries != 6 || result.Counts.MemoryEntries != 3 || result.Counts.BoardState != 1 || result.Counts.Adapters != 1 || result.Counts.AdapterActive != 1 {
		t.Fatalf("counts = %+v", result.Counts)
	}
	if result.Counts.BoardSelf != 1 || result.Counts.AnchorKeys != 5 {
		t.Fatalf("identity counts = %+v", result.Counts)
	}
	if result.WeightsIncluded || result.WeightsMetadata {
		t.Fatalf("weights flags = included=%t metadata=%t", result.WeightsIncluded, result.WeightsMetadata)
	}

	// Bundle contents: allowlisted data present, excluded categories absent.
	manifest := readManifestForTest(t, bundle)
	paths := map[string]bool{}
	for _, file := range manifest.Files {
		paths[file.Path] = true
	}
	for _, want := range []string{
		"line.json", "AGENTS.md", "LIN-ANCHORS.md", "PLAN.md", "README.md", "BOOKS.md", "books/list.json",
		"board-state.json", "memory.sqlite3", "sessions/" + m25fixture.DefaultProject + "/session-m25-drill-0001/session.v4.jsonl.zstd",
		"adapters/adapter-bank.json", "adapters/bank/self-v1/manifest.json", "adapters/bank/self-v1/run-manifest.json",
		"adapters/bank/self-v1/eval-verdict.json", "adapters/bank/self-v1/adapter/adapter_config.json",
	} {
		if !paths[want] {
			t.Fatalf("bundle is missing %q; files=%v", want, sortedKeys(paths))
		}
	}
	for _, forbidden := range []string{
		".credentials.yaml", "secrets.txt", "creds.dpapi", "medical/notes.md", "medical-record.json",
		"profiles/web/package.json", "snapshots/old/AGENTS.md", "workspace/project.txt",
		"attachments/v1/object.bin", "storages/schedule.json", "session.lock",
		"adapters/bank/self-v1/adapter/adapter_model.safetensors",
	} {
		if paths[forbidden] {
			t.Fatalf("bundle must not contain %q", forbidden)
		}
	}
	// No excluded sentinel appears anywhere in the bundle bytes.
	sentinels := []string{"M25-TEST-SECRET-SENTINEL-4f2a", "M25-TEST-MEDICAL-SENTINEL", "M25-TEST-DPAPI-SENTINEL", "sk-TEST-PLACEHOLDER-SECRET-VALUE"}
	err := filepath.WalkDir(bundle, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for _, sentinel := range sentinels {
			if bytesContains(data, sentinel) {
				t.Errorf("bundle file %s contains excluded sentinel %q", path, sentinel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk bundle: %v", err)
	}
	if len(manifest.Adapters.SkippedWeightFiles) != 1 || manifest.Adapters.SkippedWeightFiles[0].Path != "bank/self-v1/adapter/adapter_model.safetensors" {
		t.Fatalf("skipped weight files = %+v", manifest.Adapters.SkippedWeightFiles)
	}
	if manifest.Adapters.Base == nil || manifest.Adapters.Base.Model != m25fixture.DefaultBaseModel || manifest.Adapters.Base.Revision != m25fixture.DefaultBaseRevision {
		t.Fatalf("adapter base pin = %+v", manifest.Adapters.Base)
	}
	for _, detected := range []string{"credentials-secrets-tokens-dpapi", "medical", "adapter-weight-bytes", "dsh-profiles-plugins", "recovery-snapshots", "workspace-project-files", "attachments-and-image-cache", "schedule-and-workspace-registries", "session-locks-and-transient-files"} {
		found := false
		for _, got := range manifest.Excluded.Detected {
			if got == detected {
				found = true
			}
		}
		if !found {
			t.Fatalf("excluded detected %v missing %q", manifest.Excluded.Detected, detected)
		}
	}

	// Verify PASS.
	report, err := Verify(VerifyOptions{BundleDir: bundle, Now: testNow})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if report.Result != "PASS" || len(report.Issues) != 0 || !report.ManifestMatches {
		t.Fatalf("verify report = result=%s issues=%v", report.Result, report.Issues)
	}
	if len(report.Checks) < 10 {
		t.Fatalf("verify checks = %v", report.Checks)
	}

	// Dry run writes nothing.
	target := filepath.Join(t.TempDir(), "new-home")
	dry, err := Import(ImportOptions{In: bundle, Target: target, DryRun: true, Now: testNow})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if !dry.DryRun || dry.FilesRestored != len(manifest.Files) || dry.Replaced {
		t.Fatalf("dry run result = %+v", dry)
	}
	if _, statErr := os.Lstat(target); !os.IsNotExist(statErr) {
		t.Fatalf("dry run created the target: %v", statErr)
	}

	// Import.
	imported, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, Now: testNow})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if imported.DryRun || imported.Replaced || imported.FilesRestored != len(manifest.Files) || imported.ImportRecordPath == "" {
		t.Fatalf("import result = %+v", imported)
	}
	record, err := readImportRecord(target)
	if err != nil || record == nil {
		t.Fatalf("import record = %v, %v", record, err)
	}
	if record.Operator != "dima" || record.BundleManifestSha256 != report.ManifestSHA256 || record.LineID != "lin-m25-happy" {
		t.Fatalf("import record = %+v", record)
	}
	// Target tree equals bundle home plus the import record.
	targetHashes := treeHashes(t, target)
	bundleHashes := treeHashes(t, filepath.Join(bundle, HomeDirName))
	for path, hash := range bundleHashes {
		if targetHashes[path] != hash {
			t.Fatalf("target file %s differs from bundle", path)
		}
	}
	if len(targetHashes) != len(bundleHashes)+1 {
		t.Fatalf("target has %d files, want %d + import record", len(targetHashes), len(bundleHashes))
	}

	// Continuity: bundle vs target and source vs target.
	continuity, err := CheckContinuity(ContinuityOptions{Bundle: bundle, After: target, Now: testNow})
	if err != nil {
		t.Fatalf("continuity bundle: %v", err)
	}
	if continuity.Result != "PASS" || len(continuity.Diffs) != 0 {
		t.Fatalf("continuity bundle = %s diffs=%v", continuity.Result, continuity.Diffs)
	}
	if !continuity.IdentityAnchors.AllPreserved || !continuity.IdentityAnchors.AgentsPresent || !continuity.IdentityAnchors.LinAnchorsPresent || !continuity.IdentityAnchors.BoardSelfPresent {
		t.Fatalf("identity anchors = %+v", continuity.IdentityAnchors)
	}
	if !strings.Contains(continuity.Scope, "data-only") || !strings.Contains(continuity.Note, "subjective") {
		t.Fatalf("continuity scope/note = %q / %q", continuity.Scope, continuity.Note)
	}
	continuityHome, err := CheckContinuity(ContinuityOptions{Before: home, After: target, Now: testNow, AllowLiveSource: true})
	if err != nil {
		t.Fatalf("continuity home: %v", err)
	}
	if continuityHome.Result != "PASS" {
		t.Fatalf("continuity home = %s diffs=%v", continuityHome.Result, continuityHome.Diffs)
	}
	assertTreesEqual(t, "source home after import/continuity", before, treeHashes(t, home))

	// Status on the target reports the import record and identity keys.
	status, err := Status(StatusOptions{Home: target, Now: testNow})
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !status.Exportable || status.ImportRecord == nil || status.ImportRecord.Operator != "dima" {
		t.Fatalf("status = %+v", status)
	}
	if strings.Join(status.IdentityKeys, ",") != "AGENTS.md,LIN-ANCHORS.md,PLAN.md,README.md,board.self" {
		t.Fatalf("status identity keys = %v", status.IdentityKeys)
	}
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func TestExportIncludeWeightsMetadata(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-weights", bank: true, boardSelf: true})
	bundle, result := exportGood(t, home, func(opts *ExportOptions) { opts.IncludeWeightsMetadata = true })
	if !result.WeightsMetadata || result.WeightsIncluded {
		t.Fatalf("weights flags = metadata=%t included=%t", result.WeightsMetadata, result.WeightsIncluded)
	}
	pointerPath := filepath.Join(bundle, HomeDirName, "adapters", WeightsPointerFileName)
	data, err := os.ReadFile(pointerPath)
	if err != nil {
		t.Fatalf("read pointer: %v", err)
	}
	var pointer WeightsPointer
	if err := json.Unmarshal(data, &pointer); err != nil {
		t.Fatalf("parse pointer: %v", err)
	}
	if pointer.Kind != WeightsPointerKind || pointer.Base == nil || len(pointer.Entries) != 1 {
		t.Fatalf("pointer = %+v", pointer)
	}
	entry := pointer.Entries[0]
	if entry.ID != "self-v1" || len(entry.Files) != 1 || !strings.Contains(entry.Files[0].Path, "adapter_model.safetensors") || entry.Files[0].Sha256 == "" {
		t.Fatalf("pointer entry = %+v", entry)
	}
	// Still no weight bytes in the bundle.
	if _, err := os.Stat(filepath.Join(bundle, HomeDirName, "adapters", "bank", "self-v1", "adapter", "adapter_model.safetensors")); !os.IsNotExist(err) {
		t.Fatalf("weight bytes reached the bundle")
	}
	report, err := Verify(VerifyOptions{BundleDir: bundle, Now: testNow})
	if err != nil || report.Result != "PASS" {
		t.Fatalf("verify weights-metadata bundle: %v %+v", err, report)
	}
}

func TestExportRefusesSecretContentAndNames(t *testing.T) {
	t.Run("secret content in an anchor refuses export", func(t *testing.T) {
		home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-secret"})
		secret := "sk-M25REALPLACEHOLDERSECRET0123456789ABCDEF"
		agents := filepath.Join(home, "AGENTS.md")
		data, _ := os.ReadFile(agents)
		if err := os.WriteFile(agents, append(data, []byte("\nleaked: "+secret+"\n")...), 0o600); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "bundle")
		_, err := Export(ExportOptions{Home: home, Out: out, Operator: "dima", Now: testNow})
		if err == nil {
			t.Fatalf("export accepted a secret in AGENTS.md")
		}
		if !strings.Contains(err.Error(), "secret-like") || !strings.Contains(err.Error(), "AGENTS.md") {
			t.Fatalf("refusal message = %v", err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("refusal message leaked the secret value")
		}
		if _, statErr := os.Lstat(out); !os.IsNotExist(statErr) {
			t.Fatalf("refused export left an output path: %v", statErr)
		}
	})
	t.Run("secret content in a plain journal is found", func(t *testing.T) {
		home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-secret-journal"})
		// Replace the journal with a plain jurnal carrying a secret-shaped token.
		plainDir := filepath.Join(home, "sessions", "--D-Projects-m25-test--", "session-m25-secret-0001")
		if err := os.MkdirAll(plainDir, 0o755); err != nil {
			t.Fatal(err)
		}
		secret := "sk-M25JOURNALLEAK0123456789ABCDEFGHIJ"
		journal := `{"type":"session","version":4,"id":"session-m25-secret-0001","createdAt":1760000000000,"isSeeded":false,"delegationDepth":0,"cwd":"D:\\Projects\\m25-test","parentSession":null,"origin":null,"agentPreset":"standard"}` + "\n" +
			`{"type":"user/message","seq":0,"time":1760000000001,"data":{"role":"user","content":[{"type":"text","text":"the key is ` + secret + `"}]}}` + "\n"
		if err := os.WriteFile(filepath.Join(plainDir, "session.v4.jsonl"), []byte(journal), 0o600); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "bundle")
		_, err := Export(ExportOptions{Home: home, Out: out, Operator: "dima", Now: testNow})
		if err == nil || !strings.Contains(err.Error(), "secret-like") || !strings.Contains(err.Error(), "session.v4.jsonl") {
			t.Fatalf("export error = %v, want secret refusal naming the journal", err)
		}
		if strings.Contains(err.Error(), "M25JOURNALLEAK") {
			t.Fatalf("refusal leaked the secret value")
		}
	})
	t.Run("medical and secret filenames are excluded", func(t *testing.T) {
		home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-excluded", addExcluded: true, bank: true})
		bundle, _ := exportGood(t, home, nil)
		manifest := readManifestForTest(t, bundle)
		for _, file := range manifest.Files {
			lower := strings.ToLower(file.Path)
			for _, bad := range []string{"credential", "secret", "medical", "dpapi", ".env", "token."} {
				if strings.Contains(lower, bad) {
					t.Fatalf("manifest includes excluded-looking file %q", file.Path)
				}
			}
		}
	})
}

func TestExportLiveSourceGateAndNeverFence(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-live", bank: true, boardSelf: true, addExcluded: true})
	before := treeHashes(t, home)
	t.Setenv("DSH_HOME", home)

	// Default: live home refused as a source.
	out := filepath.Join(t.TempDir(), "bundle")
	_, err := Export(ExportOptions{Home: home, Out: out, Operator: "dima", Confirm: true, Now: testNow})
	if err == nil || !strings.Contains(err.Error(), "live home") {
		t.Fatalf("live source without --allow-live-source: %v", err)
	}
	if _, statErr := os.Lstat(out); !os.IsNotExist(statErr) {
		t.Fatalf("refused export created the output")
	}
	// Gate: allow-live-source requires operator + confirm.
	if _, err := Export(ExportOptions{Home: home, Out: out, AllowLiveSource: true, Confirm: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "--operator") {
		t.Fatalf("live export without operator: %v", err)
	}
	if _, err := Export(ExportOptions{Home: home, Out: out, AllowLiveSource: true, Operator: "dima", Now: testNow}); err == nil || !strings.Contains(err.Error(), "--confirm") {
		t.Fatalf("live export without confirm: %v", err)
	}
	// Explicit read-only live export succeeds and never writes the source.
	result, err := Export(ExportOptions{Home: home, Out: out, AllowLiveSource: true, Operator: "dima", Confirm: true, Now: testNow})
	if err != nil {
		t.Fatalf("read-only live export: %v", err)
	}
	if !result.ReadOnlySource || result.LiveFence == "" {
		t.Fatalf("result read-only flags = %+v", result)
	}
	assertTreesEqual(t, "live source after read-only export", before, treeHashes(t, home))
	report, err := Verify(VerifyOptions{BundleDir: out, Now: testNow})
	if err != nil || report.Result != "PASS" {
		t.Fatalf("verify live-export bundle: %v %+v", err, report)
	}
	if _, err := os.Stat(filepath.Join(out, HomeDirName, "secrets.txt")); !os.IsNotExist(err) {
		t.Fatalf("live export leaked an excluded file")
	}

	// Protected never-fence path is always refused, even with the live flag.
	if _, err := Export(ExportOptions{Home: `D:\Snapshots\father`, Out: filepath.Join(t.TempDir(), "b"), AllowLiveSource: true, Operator: "dima", Confirm: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "protected path") {
		t.Fatalf("never-fence home: %v", err)
	}
	if _, err := Verify(VerifyOptions{BundleDir: `D:\Snapshots\father\bundle`}); err == nil || !strings.Contains(err.Error(), "protected path") {
		t.Fatalf("never-fence bundle: %v", err)
	}
	if _, err := Status(StatusOptions{Home: home, Now: testNow}); err == nil || !strings.Contains(err.Error(), "live home") {
		t.Fatalf("status on live home without allow: %v", err)
	}
	if status, err := Status(StatusOptions{Home: home, AllowLiveSource: true, Now: testNow}); err != nil || !status.ReadOnlySource {
		t.Fatalf("read-only live status: %v %+v", err, status)
	}
}

func TestVerifyTamperMatrix(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-tamper", bank: true, boardSelf: true, includeBooks: true})
	good, _ := exportGood(t, home, nil)

	copyBundle := func(t *testing.T) string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "bundle")
		copyTree(t, good, dir)
		return dir
	}
	verifyDir := func(t *testing.T, bundle string) *VerifyReport {
		t.Helper()
		report, err := Verify(VerifyOptions{BundleDir: bundle, Now: testNow})
		if err != nil {
			t.Fatalf("verify returned error: %v", err)
		}
		return report
	}

	t.Run("clean copy passes", func(t *testing.T) {
		report := verifyDir(t, copyBundle(t))
		if report.Result != "PASS" || len(report.Issues) != 0 {
			t.Fatalf("clean copy = %s %v", report.Result, report.Issues)
		}
	})
	t.Run("journal byte tamper", func(t *testing.T) {
		bundle := copyBundle(t)
		journal := filepath.Join(bundle, HomeDirName, "sessions", m25fixture.DefaultProject, "session-m25-drill-0001", "session.v4.jsonl.zstd")
		data, _ := os.ReadFile(journal)
		data[len(data)-1] ^= 0xff
		if err := os.WriteFile(journal, data, 0o600); err != nil {
			t.Fatal(err)
		}
		report := verifyDir(t, bundle)
		if report.Result != "FAIL" || !hasIssue(report, "file", "session.v4.jsonl.zstd", "sha256") {
			t.Fatalf("journal tamper report = %s %v", report.Result, report.Issues)
		}
	})
	t.Run("missing and extra files", func(t *testing.T) {
		bundle := copyBundle(t)
		if err := os.Remove(filepath.Join(bundle, HomeDirName, "PLAN.md")); err != nil {
			t.Fatal(err)
		}
		report := verifyDir(t, bundle)
		if report.Result != "FAIL" || !hasIssue(report, "file", "PLAN.md", "missing") {
			t.Fatalf("missing file report = %s %v", report.Result, report.Issues)
		}
		bundle = copyBundle(t)
		if err := os.WriteFile(filepath.Join(bundle, HomeDirName, "extra.txt"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		report = verifyDir(t, bundle)
		if report.Result != "FAIL" || !hasIssue(report, "file", "extra.txt", "not listed") {
			t.Fatalf("extra file report = %s %v", report.Result, report.Issues)
		}
	})
	t.Run("unexpected root entry", func(t *testing.T) {
		bundle := copyBundle(t)
		if err := os.WriteFile(filepath.Join(bundle, "notes.txt"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		report := verifyDir(t, bundle)
		if report.Result != "FAIL" || !hasIssue(report, "layout", "notes.txt", "unexpected bundle-root") {
			t.Fatalf("root entry report = %s %v", report.Result, report.Issues)
		}
	})
	t.Run("manifest sha mismatch", func(t *testing.T) {
		bundle := copyBundle(t)
		if err := os.WriteFile(filepath.Join(bundle, ManifestSHAFileName), []byte(strings.Repeat("0", 64)+"  manifest.json\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		report := verifyDir(t, bundle)
		if report.Result != "FAIL" || !hasIssue(report, "manifest-sha256", ManifestSHAFileName, "does not match") {
			t.Fatalf("manifest sha report = %s %v", report.Result, report.Issues)
		}
	})
	t.Run("counts tamper with updated manifest hash", func(t *testing.T) {
		bundle := copyBundle(t)
		manifest := readManifestForTest(t, bundle)
		manifest.Counts.JournalEntries++
		rewriteManifestForTest(t, bundle, manifest)
		report := verifyDir(t, bundle)
		if report.Result != "FAIL" || !hasIssue(report, "counts", "", "counts") {
			t.Fatalf("counts tamper report = %s %v", report.Result, report.Issues)
		}
	})
	t.Run("secret file added", func(t *testing.T) {
		bundle := copyBundle(t)
		if err := os.WriteFile(filepath.Join(bundle, HomeDirName, "secrets.txt"), []byte("M25-TEST-SECRET-SENTINEL\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		report := verifyDir(t, bundle)
		if report.Result != "FAIL" || !hasIssue(report, "secret", "secrets.txt", "secret-file") {
			t.Fatalf("secret file report = %s %v", report.Result, report.Issues)
		}
		if len(report.SecretFindings) == 0 {
			t.Fatalf("secret findings not projected: %+v", report)
		}
		for _, finding := range report.SecretFindings {
			if strings.Contains(finding.Rule, "SENTINEL") {
				t.Fatalf("finding leaked content: %+v", finding)
			}
		}
	})
	t.Run("secret content with rewritten manifest", func(t *testing.T) {
		bundle := copyBundle(t)
		agentsPath := filepath.Join(bundle, HomeDirName, "AGENTS.md")
		data, _ := os.ReadFile(agentsPath)
		secret := "sk-M25TAMPERPLACEHOLDERSECRET0123456789"
		data = append(data, []byte("\n"+secret+"\n")...)
		if err := os.WriteFile(agentsPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		manifest := readManifestForTest(t, bundle)
		for index := range manifest.Files {
			if manifest.Files[index].Path == "AGENTS.md" {
				manifest.Files[index].Bytes = int64(len(data))
				manifest.Files[index].Sha256 = sha256Hex(data)
			}
		}
		manifest.Anchors.Agents.Bytes = int64(len(data))
		manifest.Anchors.Agents.Sha256 = sha256Hex(data)
		rewriteManifestForTest(t, bundle, manifest)
		report := verifyDir(t, bundle)
		if report.Result != "FAIL" || !hasIssue(report, "secret", "AGENTS.md", "sk-api-key") {
			t.Fatalf("secret content report = %s %v", report.Result, report.Issues)
		}
		if strings.Contains(strings.Join(issueDetails(report), " "), secret) {
			t.Fatalf("verify report leaked the secret value")
		}
	})
	t.Run("weight bytes placed in bundle", func(t *testing.T) {
		bundle := copyBundle(t)
		weightPath := filepath.Join(bundle, HomeDirName, "adapters", "bank", "self-v1", "adapter", "adapter_model.safetensors")
		if err := os.WriteFile(weightPath, []byte("fake weight bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		report := verifyDir(t, bundle)
		if report.Result != "FAIL" || !hasIssue(report, "weights", "adapter_model.safetensors", "weight") {
			t.Fatalf("weight bytes report = %s %v", report.Result, report.Issues)
		}
	})
	t.Run("adapter base pin tamper", func(t *testing.T) {
		bundle := copyBundle(t)
		bankPath := filepath.Join(bundle, HomeDirName, "adapters", "adapter-bank.json")
		data, _ := os.ReadFile(bankPath)
		data = []byte(strings.Replace(string(data), m25fixture.DefaultBaseRevision, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", 1))
		if err := os.WriteFile(bankPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		report := verifyDir(t, bundle)
		if report.Result != "FAIL" || !hasIssue(report, "adapters", "adapters", "") {
			t.Fatalf("adapter pin tamper report = %s %v", report.Result, report.Issues)
		}
		if !hasIssue(report, "file", "adapter-bank.json", "sha256") {
			t.Fatalf("adapter file hash was not checked: %v", report.Issues)
		}
	})
	t.Run("board self tamper", func(t *testing.T) {
		bundle := copyBundle(t)
		boardPath := filepath.Join(bundle, HomeDirName, "board-state.json")
		data, _ := os.ReadFile(boardPath)
		data = []byte(strings.Replace(string(data), `"mood": "calm"`, `"mood": "tense"`, 1))
		if err := os.WriteFile(boardPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		report := verifyDir(t, bundle)
		if report.Result != "FAIL" || !hasIssue(report, "board", "board-state.json", "differs") {
			t.Fatalf("board tamper report = %s %v", report.Result, report.Issues)
		}
	})
	t.Run("line identity tamper", func(t *testing.T) {
		bundle := copyBundle(t)
		linePath := filepath.Join(bundle, HomeDirName, "line.json")
		data, _ := os.ReadFile(linePath)
		data = []byte(strings.Replace(string(data), "lin-m25-tamper", "lin-evil-tamper", 1))
		if err := os.WriteFile(linePath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		report := verifyDir(t, bundle)
		if report.Result != "FAIL" || !hasIssue(report, "line", "line.json", "") {
			t.Fatalf("line tamper report = %s %v", report.Result, report.Issues)
		}
	})
}

func issueDetails(report *VerifyReport) []string {
	out := make([]string, 0, len(report.Issues))
	for _, issue := range report.Issues {
		out = append(out, issue.Detail)
	}
	return out
}

func TestVerifyRejectsUnsafeManifestPaths(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-paths", bank: true, boardSelf: true})
	good, _ := exportGood(t, home, nil)
	cases := []struct {
		name   string
		mutate func(*Manifest)
	}{
		{"parent escape", func(m *Manifest) {
			m.Files = append(m.Files, File{Path: "../escape.txt", Kind: KindAnchor, Bytes: 1, Sha256: strings.Repeat("a", 64)})
			sort.Slice(m.Files, func(left, right int) bool { return m.Files[left].Path < m.Files[right].Path })
		}},
		{"absolute path", func(m *Manifest) {
			m.Files = append(m.Files, File{Path: "C:/escape.txt", Kind: KindAnchor, Bytes: 1, Sha256: strings.Repeat("a", 64)})
			sort.Slice(m.Files, func(left, right int) bool { return m.Files[left].Path < m.Files[right].Path })
		}},
		{"backslash path", func(m *Manifest) {
			m.Files = append(m.Files, File{Path: `sessions\evil`, Kind: KindJournal, Bytes: 1, Sha256: strings.Repeat("a", 64)})
			sort.Slice(m.Files, func(left, right int) bool { return m.Files[left].Path < m.Files[right].Path })
		}},
		{"reserved device name", func(m *Manifest) {
			m.Files = append(m.Files, File{Path: "CON.txt", Kind: KindAnchor, Bytes: 1, Sha256: strings.Repeat("a", 64)})
			sort.Slice(m.Files, func(left, right int) bool { return m.Files[left].Path < m.Files[right].Path })
		}},
		{"alternate data stream", func(m *Manifest) {
			m.Files = append(m.Files, File{Path: "AGENTS.md:stream", Kind: KindAnchor, Bytes: 1, Sha256: strings.Repeat("a", 64)})
			sort.Slice(m.Files, func(left, right int) bool { return m.Files[left].Path < m.Files[right].Path })
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			bundle := filepath.Join(t.TempDir(), "bundle")
			copyTree(t, good, bundle)
			manifest := readManifestForTest(t, bundle)
			testCase.mutate(manifest)
			rewriteManifestForTest(t, bundle, manifest)
			report, err := Verify(VerifyOptions{BundleDir: bundle, Now: testNow})
			if err != nil {
				t.Fatalf("verify path error: %v", err)
			}
			if report.Result != "FAIL" || !hasIssue(report, "manifest", ManifestFileName, "") {
				t.Fatalf("unsafe path report = %s %v", report.Result, report.Issues)
			}
		})
	}
	// safeRelativePath unit coverage.
	for _, bad := range []string{"", "/abs", `a\b`, "a/../b", "a/./b", "C:/x", "a:b", "CON", "nul.txt", "trail.", "trail ", "a//b"} {
		if safeRelativePath(bad) {
			t.Fatalf("safeRelativePath(%q) = true, want false", bad)
		}
	}
	for _, good := range []string{"AGENTS.md", "sessions/p/s/session.v4.jsonl.zstd", "adapters/bank/self-v1/manifest.json", "books/list.json", "a-b_c.d"} {
		if !safeRelativePath(good) {
			t.Fatalf("safeRelativePath(%q) = false, want true", good)
		}
	}
}

func TestSecretPatternsAndNames(t *testing.T) {
	matching := []string{
		"sk-abcdefghijklmnopqrstuvwxyz0123456789",
		"sk-ant-api03-abcdefghijklmnopqrstuvwxyz",
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"AKIAABCDEFGHIJKLMNOP",
		"AIzaSyA1234567890abcdefghijklmnopqrstu",
		"xoxb-1234567890-abcdefghij",
		"authorization: Bearer abcdefghijklmnopqrstuvwxyz0123456789",
		"DEEPSEEK_API_KEY=abcdefghijklmnopqrstuvwxyz0123456789",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijklmnopqrstuvwxyz",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
	}
	for _, text := range matching {
		if !containsSecretPattern(text) {
			t.Fatalf("pattern did not match %q", text)
		}
	}
	benign := []string{
		"no secrets here: DPAPI, medical, token, credentials are words",
		"sk-short",
		"sk-12345",
		"task-list-manager-configuration-file",
		"Authorization: Bearer short",
		"the API_KEY is documented in docs/",
		"tokenizer.json is a tokenizer, not a token",
		"password: correct horse battery staple is prose",
	}
	for _, text := range benign {
		if containsSecretPattern(text) {
			t.Fatalf("pattern false-positive on %q", text)
		}
	}
	nameCases := []struct {
		path string
		want bool
	}{
		{".credentials.yaml", true},
		{"secrets.txt", true},
		{"creds.dpapi", true},
		{"medical/notes.md", true},
		{"medical-record.json", true},
		{"tokenizer.json", false},
		{"adapters/bank/medical-v1/manifest.json", false},
		{"sessions/--D-Projects-medical--/session-1/session.v4.jsonl.zstd", false},
		{"books/list.json", false},
		{"AGENTS.md", false},
	}
	for _, testCase := range nameCases {
		found := len(nameFindings(testCase.path)) > 0
		if found != testCase.want {
			t.Fatalf("nameFindings(%q) found=%t, want %t (%v)", testCase.path, found, testCase.want, nameFindings(testCase.path))
		}
	}
	// A zstd frame carrying a secret is detected through frame decoding.
	data, err := m25fixture.JournalData("session-m25-secret-scan", 2)
	if err != nil {
		t.Fatal(err)
	}
	if findings, err := scanContentFindings("sessions/p/s/session.v4.jsonl.zstd", KindJournal, data); err != nil || len(findings) != 0 {
		t.Fatalf("clean journal scan = %v, %v", findings, err)
	}
}

func TestStatusAndMissingAnchors(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-status", bank: true, boardSelf: true})
	status, err := Status(StatusOptions{Home: home, Now: testNow})
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !status.Exportable || status.ImportRecord != nil || status.Line.ID != "lin-m25-status" || status.Line.Source != "line.json" {
		t.Fatalf("status = %+v", status)
	}
	if status.Adapters == nil || status.Adapters.Base == nil || status.Memory == nil || status.Board == nil {
		t.Fatalf("status sections missing: %+v", status)
	}
	// Without AGENTS.md the home is not exportable and export refuses.
	noAnchors := t.TempDir()
	if err := os.WriteFile(filepath.Join(noAnchors, "README.md"), []byte("# hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, err = Status(StatusOptions{Home: noAnchors, Now: testNow})
	if err != nil {
		t.Fatalf("status no anchors: %v", err)
	}
	if status.Exportable || len(status.Warnings) == 0 {
		t.Fatalf("status no anchors = exportable=%t warnings=%v", status.Exportable, status.Warnings)
	}
	if _, err := Export(ExportOptions{Home: noAnchors, Out: filepath.Join(t.TempDir(), "b"), Operator: "dima", Now: testNow}); err == nil || !strings.Contains(err.Error(), "AGENTS.md") {
		t.Fatalf("export without AGENTS.md: %v", err)
	}
}

func TestDerivedLineIDWithoutLineFile(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{journalEvents: 4})
	bundle, result := exportGood(t, home, nil)
	manifest := readManifestForTest(t, bundle)
	if manifest.Line.Source != "derived-anchors" || !strings.HasPrefix(manifest.Line.ID, "lin-") {
		t.Fatalf("derived line = %+v", manifest.Line)
	}
	if manifest.Line.CreatedAt != time.UnixMilli(m25fixture.JournalCreatedAt).UTC().Format(time.RFC3339) {
		t.Fatalf("derived line createdAt = %q", manifest.Line.CreatedAt)
	}
	if manifest.Anchors.DerivedLineID != manifest.Line.ID || manifest.Anchors.DerivedAnchorSet == "" {
		t.Fatalf("derived anchor fields = %+v", manifest.Anchors)
	}
	// The synthesized line.json exists in the bundle and import restores it,
	// so a later scan sees explicit identity with the same id.
	target := filepath.Join(t.TempDir(), "target")
	if _, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, Now: testNow}); err != nil {
		t.Fatalf("import derived bundle: %v", err)
	}
	status, err := Status(StatusOptions{Home: target, Now: testNow})
	if err != nil || status.Line.ID != result.LineID || status.Line.Source != "line.json" {
		t.Fatalf("status after derived import = %+v, %v", status, err)
	}
	report, err := CheckContinuity(ContinuityOptions{Bundle: bundle, After: target, Now: testNow})
	if err != nil || report.Result != "PASS" {
		t.Fatalf("derived continuity = %v, %v", report, err)
	}
}

func TestLegacyBankStoreExportVerifyContinuity(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-legacy", legacyBank: true, boardSelf: true})
	bundle, result := exportGood(t, home, nil)
	if result.Counts.Adapters != 1 || result.Counts.AdapterActive != 1 {
		t.Fatalf("legacy counts = %+v", result.Counts)
	}
	manifest := readManifestForTest(t, bundle)
	if manifest.Adapters == nil || !manifest.Adapters.Legacy || manifest.Adapters.RegistryPath != "index.json" {
		t.Fatalf("legacy summary = %+v", manifest.Adapters)
	}
	if manifest.Adapters.Base == nil || manifest.Adapters.Base.Model != m25fixture.DefaultBaseModel {
		t.Fatalf("legacy base pin = %+v", manifest.Adapters.Base)
	}
	if manifest.Adapters.Active[0] != "20261216-1200" {
		t.Fatalf("legacy active = %v", manifest.Adapters.Active)
	}
	report, err := Verify(VerifyOptions{BundleDir: bundle, Now: testNow})
	if err != nil || report.Result != "PASS" {
		t.Fatalf("verify legacy bundle: %v %+v", err, report)
	}
	target := filepath.Join(t.TempDir(), "target")
	if _, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, Now: testNow}); err != nil {
		t.Fatalf("import legacy bundle: %v", err)
	}
	continuity, err := CheckContinuity(ContinuityOptions{Before: home, After: target, Now: testNow})
	if err != nil || continuity.Result != "PASS" {
		t.Fatalf("legacy continuity = %v, %v", continuity, err)
	}
}

func TestEmptyAdapterBankAndUnrelatedAdaptersDir(t *testing.T) {
	t.Run("empty adapters directory is not adopted", func(t *testing.T) {
		home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-empty-adapters", boardSelf: true})
		if err := os.MkdirAll(filepath.Join(home, "adapters"), 0o755); err != nil {
			t.Fatal(err)
		}
		bundle, result := exportGood(t, home, nil)
		if result.Counts.Adapters != 0 {
			t.Fatalf("adapter count = %d, want 0", result.Counts.Adapters)
		}
		manifest := readManifestForTest(t, bundle)
		if manifest.Adapters != nil {
			t.Fatalf("empty adapters dir was adopted: %+v", manifest.Adapters)
		}
		report, err := Verify(VerifyOptions{BundleDir: bundle, Now: testNow})
		if err != nil || report.Result != "PASS" {
			t.Fatalf("verify empty-adapters bundle: %v %+v", err, report)
		}
	})
	t.Run("empty M24 bank registry pins nothing and is allowed", func(t *testing.T) {
		home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-empty-bank", boardSelf: true})
		bankDir := filepath.Join(home, "adapters")
		if err := os.MkdirAll(bankDir, 0o755); err != nil {
			t.Fatal(err)
		}
		emptyBank := `{"schemaVersion":1,"kind":"linhome-adapter-bank","tool":"lin adapters bank","toolVersion":"0.20.0","adapters":[],"mappings":{},"sessions":{},"sequence":0}` + "\n"
		if err := os.WriteFile(filepath.Join(bankDir, "adapter-bank.json"), []byte(emptyBank), 0o600); err != nil {
			t.Fatal(err)
		}
		bundle, result := exportGood(t, home, nil)
		if result.Counts.Adapters != 0 || result.Counts.AdapterActive != 0 {
			t.Fatalf("empty bank counts = %+v", result.Counts)
		}
		manifest := readManifestForTest(t, bundle)
		if manifest.Adapters == nil || !manifest.Adapters.Included || manifest.Adapters.Base != nil || len(manifest.Adapters.Entries) != 0 {
			t.Fatalf("empty bank summary = %+v", manifest.Adapters)
		}
		report, err := Verify(VerifyOptions{BundleDir: bundle, Now: testNow})
		if err != nil || report.Result != "PASS" {
			t.Fatalf("verify empty-bank bundle: %v %+v", err, report)
		}
		target := filepath.Join(t.TempDir(), "target")
		if _, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, Now: testNow}); err != nil {
			t.Fatalf("import empty-bank bundle: %v", err)
		}
		continuity, err := CheckContinuity(ContinuityOptions{Bundle: bundle, After: target, Now: testNow})
		if err != nil || continuity.Result != "PASS" {
			t.Fatalf("empty-bank continuity = %v, %v", continuity, err)
		}
	})
}

func TestPortablePackageHasNoNetworkOrModelImports(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	forbidden := []string{
		"net/http", "net", "github.com/linhome/lin/internal/gateway", "github.com/linhome/lin/internal/chat",
		"github.com/linhome/lin/internal/tools", "github.com/linhome/lin/internal/local",
		"github.com/linhome/lin/internal/adapters", "github.com/linhome/lin/internal/llm",
		"github.com/linhome/lin/internal/tui", "github.com/linhome/lin/internal/worker",
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, parseErr := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", name, parseErr)
		}
		for _, spec := range file.Imports {
			path := strings.Trim(spec.Path.Value, `"`)
			for _, banned := range forbidden {
				if path == banned || strings.HasPrefix(path, banned+"/") {
					t.Fatalf("%s imports %q; the portable package must not reach the network, model, gateway, runtime or adapter engine", name, path)
				}
			}
		}
	}
}
