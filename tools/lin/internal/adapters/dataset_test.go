package adapters

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/journal"
)

func sanitizeFixtureSources(t *testing.T) (jsonlPath, notesPath string) {
	t.Helper()
	dir := t.TempDir()
	validRows := []string{
		`{"instruction":"Explain why the sky is blue in one sentence.","input":"","output":"Shorter wavelengths scatter more in air, so blue light reaches our eyes from all directions.","group":"g1"}`,
		`{"instruction":"Explain why sunsets are red in one sentence.","input":"","output":"At sunset light travels through more air, so shorter wavelengths are scattered away and red reaches us.","group":"g1"}`,
		`{"instruction":"Rewrite in the past tense: I walk to the store.","input":"","output":"I walked to the store; the verb changes from walk to walked."}`,
		`{"instruction":"Name the capital of France and the river that runs through it.","input":"","output":"The capital of France is Paris, and the Seine river runs through the city."}`,
		`{"instruction":"What does a read-only tool mean?","input":"","output":"A read-only tool inspects files or state without changing them, so it is safe for checks and audits."}`,
		`{"instruction":"Give one reason to keep a holdout set separate from training.","input":"","output":"A separate holdout set measures generalization on unseen rows instead of rewarding memorization."}`,
	}
	secretRow := `{"instruction":"Use the service client to authenticate.","input":"","output":"Set the API key sk-test-abcdefghijklmnopqrstuvwxyz123456 in the client configuration."}`
	emailRow := `{"instruction":"Send the weekly report to the right person.","input":"","output":"Send the report to dima.person@example.com when it is ready."}`
	phoneRow := `{"instruction":"Tell the operator to call after the deploy.","input":"","output":"Call +7 999 123-45-67 after the deploy finishes."}`
	cardRow := `{"instruction":"Explain how the annual plan is charged.","input":"","output":"Charge card 4111 1111 1111 1111 for the annual plan."}`
	medicalRow := `{"instruction":"Summarize the clinic note for the file.","input":"","output":"The patient started a new medication after the diagnosis."}`
	shortRow := `{"instruction":"Say hi.","input":"","output":"Hi there."}`
	longRow := `{"instruction":"Summarize the long output below.","input":"","output":"` + strings.Repeat("word ", 40) + `"}`
	invalidJSON := `{not valid json`
	systemMessages := `{"messages":[{"role":"system","content":"you are a tool"},{"role":"user","content":"hello there"},{"role":"assistant","content":"hello"}]}`
	messagesRow := `{"messages":[{"role":"user","content":"Name two benefits of a holdout set."},{"role":"assistant","content":"A holdout set measures generalization on unseen rows and helps detect overfitting early."}]}`
	duplicateRow := validRows[0]
	lines := append([]string{}, validRows...)
	lines = append(lines, duplicateRow, secretRow, emailRow, phoneRow, cardRow, medicalRow, shortRow, longRow, invalidJSON, systemMessages, messagesRow)
	jsonlPath = filepath.Join(dir, "episodes.jsonl")
	writeFileT(t, jsonlPath, strings.Join(lines, "\n")+"\n")
	notesPath = filepath.Join(dir, "notes.md")
	notes := `# Demo notes

Preamble that must be ignored.

## Explain what a holdout set is for.

A holdout set measures generalization on rows the model did not train on.

## Why pin the Soup version?

Pinning the Soup version keeps the training recipe reproducible across runs.

## What does fail closed mean?

Fail closed means missing evidence fails the gate instead of passing by default.

## Too short

ok
`
	writeFileT(t, notesPath, notes)
	return jsonlPath, notesPath
}

func TestBuildDatasetSanitizesAndSplits(t *testing.T) {
	jsonlPath, notesPath := sanitizeFixtureSources(t)
	outDir := filepath.Join(t.TempDir(), "dataset")
	opts := defaultDatasetOptions()
	opts.Sources = []string{jsonlPath, notesPath}
	opts.OutDir = outDir
	opts.ValRatio = 0.25
	opts.MaxOutputRunes = 140
	manifest, err := BuildDataset(opts)
	if err != nil {
		t.Fatalf("BuildDataset: %v", err)
	}
	if manifest.Counts.RowsRead != 21 || manifest.Counts.Kept != 10 || manifest.Counts.Dropped != 11 || manifest.Counts.Train != 7 || manifest.Counts.Val != 3 {
		t.Fatalf("counts = %+v, want read=21 kept=10 dropped=11 train=7 val=3", manifest.Counts)
	}
	wantDropped := map[string]int{"secrets": 1, "pii": 3, "medical": 1, "too-short": 2, "too-long": 1, "duplicate": 1, "invalid": 2}
	for reason, want := range wantDropped {
		if manifest.Dropped[reason] != want {
			t.Fatalf("dropped[%s] = %d, want %d (all=%v)", reason, manifest.Dropped[reason], want, manifest.Dropped)
		}
	}
	sum := 0
	for _, count := range manifest.Dropped {
		sum += count
	}
	if sum != manifest.Counts.Dropped || len(manifest.DroppedRows) != manifest.Counts.Dropped {
		t.Fatalf("dropped accounting mismatch: sum=%d count=%d rows=%d", sum, manifest.Counts.Dropped, len(manifest.DroppedRows))
	}
	// The holdout split must be reproducible and the tail of sft.jsonl.
	trainBytes, _ := os.ReadFile(filepath.Join(outDir, "train.jsonl"))
	valBytes, _ := os.ReadFile(filepath.Join(outDir, "val.jsonl"))
	sftBytes, _ := os.ReadFile(filepath.Join(outDir, "sft.jsonl"))
	if string(sftBytes) != string(trainBytes)+string(valBytes) {
		t.Fatalf("sft.jsonl is not train.jsonl followed by val.jsonl")
	}
	trainRows, err := parseAlpacaLines(trainBytes)
	if err != nil || len(trainRows) != 7 {
		t.Fatalf("train rows = %d, err=%v", len(trainRows), err)
	}
	valRows, err := parseAlpacaLines(valBytes)
	if err != nil || len(valRows) != 3 {
		t.Fatalf("val rows = %d, err=%v", len(valRows), err)
	}
	if manifest.Split.SoupValSplit != (3-0.375)/10 {
		t.Fatalf("soupValSplit = %.17g, want %.17g", manifest.Split.SoupValSplit, (3-0.375)/10)
	}
	if got := int(float64(10) * (1 - manifest.Split.SoupValSplit)); got != 7 {
		t.Fatalf("Soup split index = %d, want 7", got)
	}
	// Grouped rows must land on the same side.
	skySide, sunsetSide := "", ""
	for _, row := range trainRows {
		if strings.Contains(row.Instruction, "sky is blue") {
			skySide = "train"
		}
		if strings.Contains(row.Instruction, "sunsets are red") {
			sunsetSide = "train"
		}
	}
	for _, row := range valRows {
		if strings.Contains(row.Instruction, "sky is blue") {
			skySide = "val"
		}
		if strings.Contains(row.Instruction, "sunsets are red") {
			sunsetSide = "val"
		}
	}
	if skySide == "" || skySide != sunsetSide {
		t.Fatalf("group g1 straddled the split: sky=%q sunset=%q", skySide, sunsetSide)
	}
	// Sensitive content must not appear in any emitted file or the manifest.
	manifestBytes, _ := os.ReadFile(filepath.Join(outDir, "manifest.json"))
	haystacks := map[string]string{
		"train": string(trainBytes), "val": string(valBytes), "sft": string(sftBytes), "manifest": string(manifestBytes),
	}
	forbidden := []string{"sk-test-", "dima.person@example.com", "+7 999 123-45-67", "4111 1111 1111 1111", "The patient started", "diagnosis"}
	for name, text := range haystacks {
		for _, needle := range forbidden {
			if strings.Contains(text, needle) {
				t.Fatalf("%s contains forbidden sanitized content %q", name, needle)
			}
		}
	}
	for _, entry := range manifest.DroppedRows {
		if entry.Reason == "" || entry.SHA256 == "" || entry.Source == "" {
			t.Fatalf("incomplete dropped row entry: %+v", entry)
		}
	}
	// The manifest records both sources and output hashes.
	if len(manifest.Sources) != 2 {
		t.Fatalf("sources = %d, want 2", len(manifest.Sources))
	}
	if manifest.Outputs["train"].SHA256 != sha256Hex(trainBytes) || manifest.Outputs["val"].SHA256 != sha256Hex(valBytes) || manifest.Outputs["sft"].SHA256 != sha256Hex(sftBytes) {
		t.Fatalf("output hashes do not match files")
	}
	// Determinism: a second build with the same seed produces identical files.
	outDir2 := filepath.Join(t.TempDir(), "dataset2")
	opts.OutDir = outDir2
	manifest2, err := BuildDataset(opts)
	if err != nil {
		t.Fatalf("second BuildDataset: %v", err)
	}
	for _, key := range []string{"train", "val", "sft"} {
		if manifest.Outputs[key].SHA256 != manifest2.Outputs[key].SHA256 {
			t.Fatalf("%s hash changed between identical builds", key)
		}
	}
	if manifest.Split.SoupValSplit != manifest2.Split.SoupValSplit {
		t.Fatalf("split changed between identical builds")
	}
	// LoadDataset accepts the clean dataset.
	loaded, manifestSHA, err := LoadDataset(outDir)
	if err != nil {
		t.Fatalf("LoadDataset: %v", err)
	}
	if manifestSHA != sha256Hex(manifestBytes) || loaded.Counts.Kept != 10 {
		t.Fatalf("LoadDataset mismatch: sha=%s counts=%+v", manifestSHA, loaded.Counts)
	}
}

func TestBuildDatasetStrictRefusesSecretsPIIMedical(t *testing.T) {
	jsonlPath, notesPath := sanitizeFixtureSources(t)
	outDir := filepath.Join(t.TempDir(), "strict-dataset")
	opts := defaultDatasetOptions()
	opts.Sources = []string{jsonlPath, notesPath}
	opts.OutDir = outDir
	opts.ValRatio = 0.25
	opts.MaxOutputRunes = 140
	opts.Strict = true
	_, err := BuildDataset(opts)
	if err == nil || !journal.IsRefusal(err) {
		t.Fatalf("strict build error = %v, want refusal", err)
	}
	if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
		t.Fatalf("strict refusal left output directory %s", outDir)
	}
	if !strings.Contains(err.Error(), "secret") {
		t.Fatalf("strict refusal should name the counts: %v", err)
	}
}

func TestBuildDatasetFencesAndNoImplicitHomeReads(t *testing.T) {
	root, fakeHome := fakeHomeT(t)
	canary := filepath.Join(fakeHome, "secret.txt")
	before := snapshotTree(t, fakeHome)
	sourceOutside := filepath.Join(root, "episodes.jsonl")
	writeFileT(t, sourceOutside, `{"instruction":"Explain what a holdout set is for.","input":"","output":"A holdout set measures generalization on rows the model did not train on."}`+"\n")

	cases := []struct {
		name string
		opts DatasetOptions
	}{
		{
			name: "source inside live home",
			opts: func() DatasetOptions {
				o := defaultDatasetOptions()
				o.Sources = []string{canary}
				o.OutDir = filepath.Join(root, "out-source")
				return o
			}(),
		},
		{
			name: "output inside live home",
			opts: func() DatasetOptions {
				o := defaultDatasetOptions()
				o.Sources = []string{sourceOutside}
				o.OutDir = filepath.Join(fakeHome, "dataset-out")
				return o
			}(),
		},
	}
	for _, testCase := range cases {
		_, err := BuildDataset(testCase.opts)
		if err == nil || !journal.IsRefusal(err) {
			t.Fatalf("%s: error = %v, want refusal", testCase.name, err)
		}
		if !strings.Contains(err.Error(), "live home") {
			t.Fatalf("%s: refusal should name the live home: %v", testCase.name, err)
		}
	}
	assertUnchanged(t, fakeHome, before, "fenced build attempts")

	// A build from an explicit source outside the home must not read the home.
	outDir := filepath.Join(root, "out-ok")
	opts := defaultDatasetOptions()
	opts.Sources = []string{sourceOutside}
	opts.OutDir = outDir
	opts.ValRatio = 0
	if _, err := BuildDataset(opts); err != nil {
		t.Fatalf("normal build: %v", err)
	}
	assertUnchanged(t, fakeHome, before, "normal build")
	for _, name := range []string{"train.jsonl", "val.jsonl", "sft.jsonl", "manifest.json"} {
		data, err := os.ReadFile(filepath.Join(outDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.Contains(string(data), "M21-HOME-SENTINEL") || strings.Contains(string(data), "home-secret") {
			t.Fatalf("%s contains a home canary", name)
		}
	}
	if runtime.GOOS == "windows" {
		liveOpts := defaultDatasetOptions()
		liveOpts.Sources = []string{`C:\Linhome\home\AGENTS.md`}
		liveOpts.OutDir = filepath.Join(root, "out-live")
		_, err := BuildDataset(liveOpts)
		if err == nil || !journal.IsRefusal(err) {
			t.Fatalf("C:\\Linhome source error = %v, want refusal before any read", err)
		}
	}
}

func TestBuildDatasetRefusesExistingOutputAndSymlinks(t *testing.T) {
	source := filepath.Join(t.TempDir(), "episodes.jsonl")
	writeFileT(t, source, `{"instruction":"Explain why the sky is blue in one sentence.","input":"","output":"Shorter wavelengths scatter more in air, so blue light reaches our eyes."}`+"\n")
	outDir := filepath.Join(t.TempDir(), "exists")
	writeFileT(t, filepath.Join(outDir, "keep.txt"), "keep")
	opts := defaultDatasetOptions()
	opts.Sources = []string{source}
	opts.OutDir = outDir
	opts.ValRatio = 0
	_, err := BuildDataset(opts)
	if err == nil || !journal.IsRefusal(err) {
		t.Fatalf("existing output error = %v, want refusal", err)
	}
	data, _ := os.ReadFile(filepath.Join(outDir, "keep.txt"))
	if string(data) != "keep" {
		t.Fatalf("existing output was modified")
	}

	linkPath := filepath.Join(t.TempDir(), "link.jsonl")
	if err := os.Symlink(source, linkPath); err != nil {
		t.Skipf("symlink creation unavailable on this host: %v", err)
	}
	symlinkOpts := defaultDatasetOptions()
	symlinkOpts.Sources = []string{linkPath}
	symlinkOpts.OutDir = filepath.Join(t.TempDir(), "out")
	_, err = BuildDataset(symlinkOpts)
	if err == nil || !journal.IsRefusal(err) {
		t.Fatalf("symlink source error = %v, want refusal", err)
	}
}

func TestLoadDatasetRejectsTamperingAndSecrets(t *testing.T) {
	jsonlPath, _ := sanitizeFixtureSources(t)
	outDir := filepath.Join(t.TempDir(), "dataset")
	opts := defaultDatasetOptions()
	opts.Sources = []string{jsonlPath}
	opts.OutDir = outDir
	opts.ValRatio = 0.25
	opts.MaxOutputRunes = 140
	if _, err := BuildDataset(opts); err != nil {
		t.Fatalf("BuildDataset: %v", err)
	}
	// Tamper a row without updating the manifest: hash mismatch is a data error.
	original, _ := os.ReadFile(filepath.Join(outDir, "sft.jsonl"))
	tampered := append(append([]byte{}, original...), []byte(`{"instruction":"Append an unrecorded row.","input":"","output":"This row was never in the manifest and should be rejected."}`+"\n")...)
	if err := os.WriteFile(filepath.Join(outDir, "sft.jsonl"), tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadDataset(outDir); err == nil || !journal.IsData(err) {
		t.Fatalf("tampered sft error = %v, want data error", err)
	}
	// Restore, then replace train/val/sft with a secret row and rewrite the
	// manifest hashes consistently: LoadDataset must still refuse the secret.
	var manifest DatasetManifest
	readJSONT(t, filepath.Join(outDir, "manifest.json"), &manifest)
	secretBytes := []byte(`{"instruction":"Use the API key to authenticate.","input":"","output":"Set sk-test-abcdefghijklmnopqrstuvwxyz123456 before calling the endpoint."}` + "\n")
	if err := os.WriteFile(filepath.Join(outDir, "train.jsonl"), secretBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "val.jsonl"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "sft.jsonl"), secretBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	manifest.Counts = DatasetCounts{RowsRead: 1, Dropped: 0, Kept: 1, Train: 1, Val: 0}
	manifest.Outputs["train"] = DatasetOutput{File: "train.jsonl", SHA256: sha256Hex(secretBytes), Bytes: int64(len(secretBytes)), Rows: 1}
	manifest.Outputs["val"] = DatasetOutput{File: "val.jsonl", SHA256: sha256Hex(nil), Bytes: 0, Rows: 0}
	manifest.Outputs["sft"] = DatasetOutput{File: "sft.jsonl", SHA256: sha256Hex(secretBytes), Bytes: int64(len(secretBytes)), Rows: 1}
	manifest.Split.TrainRows = 1
	manifest.Split.ValRows = 0
	manifest.Split.SoupValSplit = 0
	writeJSONT(t, filepath.Join(outDir, "manifest.json"), manifest)
	if _, _, err := LoadDataset(outDir); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("dataset with secret row error = %v, want refusal", err)
	}
}

func TestBuildDatasetSplitInvariants(t *testing.T) {
	dir := t.TempDir()
	twoRows := filepath.Join(dir, "two.jsonl")
	writeFileT(t, twoRows, strings.Join([]string{
		`{"instruction":"Explain what a holdout set is for.","input":"","output":"A holdout set measures generalization on rows the model did not train on."}`,
		`{"instruction":"Why pin the Soup version?","input":"","output":"Pinning the Soup version keeps the training recipe reproducible across runs."}`,
	}, "\n")+"\n")
	// Two rows at 0.5 => one train, one val, and val_split stays <= 0.5.
	opts := defaultDatasetOptions()
	opts.Sources = []string{twoRows}
	opts.OutDir = filepath.Join(dir, "out-two")
	opts.ValRatio = 0.5
	manifest, err := BuildDataset(opts)
	if err != nil {
		t.Fatalf("two-row split: %v", err)
	}
	if manifest.Counts.Train != 1 || manifest.Counts.Val != 1 || manifest.Split.SoupValSplit > 0.5 {
		t.Fatalf("two-row split = train %d val %d split %.17g", manifest.Counts.Train, manifest.Counts.Val, manifest.Split.SoupValSplit)
	}
	if got := int(float64(2) * (1 - manifest.Split.SoupValSplit)); got != 1 {
		t.Fatalf("two-row Soup split index = %d, want 1", got)
	}
	// Val ratio 0 => no holdout, sft == train.
	opts.OutDir = filepath.Join(dir, "out-none")
	opts.ValRatio = 0
	manifest, err = BuildDataset(opts)
	if err != nil {
		t.Fatalf("no-val split: %v", err)
	}
	if manifest.Counts.Val != 0 || manifest.Split.SoupValSplit != 0 || manifest.Outputs["val"].Rows != 0 {
		t.Fatalf("no-val split = %+v %+v", manifest.Counts, manifest.Split)
	}
	// One row cannot produce a holdout.
	oneRow := filepath.Join(dir, "one.jsonl")
	writeFileT(t, oneRow, `{"instruction":"Explain what a holdout set is for.","input":"","output":"A holdout set measures generalization on rows the model did not train on."}`+"\n")
	opts.Sources = []string{oneRow}
	opts.OutDir = filepath.Join(dir, "out-one")
	opts.ValRatio = 0.2
	if _, err := BuildDataset(opts); err == nil || !journal.IsUsage(err) {
		t.Fatalf("one-row split error = %v, want usage error", err)
	}
	// All rows in one group cannot be split without emptying train.
	grouped := filepath.Join(dir, "grouped.jsonl")
	writeFileT(t, grouped, strings.Join([]string{
		`{"instruction":"Explain what a holdout set is for.","input":"","output":"A holdout set measures generalization on rows the model did not train on.","group":"same"}`,
		`{"instruction":"Why pin the Soup version?","input":"","output":"Pinning the Soup version keeps the training recipe reproducible across runs.","group":"same"}`,
	}, "\n")+"\n")
	opts.Sources = []string{grouped}
	opts.OutDir = filepath.Join(dir, "out-grouped")
	opts.ValRatio = 0.5
	if _, err := BuildDataset(opts); err == nil || !journal.IsUsage(err) {
		t.Fatalf("single-group split error = %v, want usage error", err)
	}
	// Invalid options are usage errors.
	bad := defaultDatasetOptions()
	bad.Sources = []string{twoRows}
	bad.OutDir = filepath.Join(dir, "out-bad")
	bad.ValRatio = 0.9
	if _, err := BuildDataset(bad); err == nil || !journal.IsUsage(err) {
		t.Fatalf("bad val ratio error = %v, want usage error", err)
	}
}

func TestSanitizerDetectors(t *testing.T) {
	if !luhnValid("4111111111111111") || luhnValid("4111111111111112") || luhnValid("1234") {
		t.Fatalf("luhn detector failed basic checks")
	}
	secrets := []string{
		"key sk-proj-abcdefghijklmnopqrstuvwxyz012345",
		"token ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"AKIAABCDEFGHIJKLMNOP",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"password = hunter2hunter2hunter2",
		"Authorization: Bearer abcdefghijklmnopqrstuvwxyz012345",
	}
	for _, text := range secrets {
		if !matchSecret(text) {
			t.Fatalf("secret not detected: %q", text)
		}
	}
	for _, text := range []string{"The quick brown fox jumps over the lazy dog.", "SHA-256 is a hash.", "17 + 25 = 42", "version 1.2.3"} {
		if matchSecret(text) {
			t.Fatalf("false-positive secret on %q", text)
		}
	}
	pii := []string{
		"write to dima.person@example.com",
		"call +7 999 123-45-67 now",
		"card 4111 1111 1111 1111 expires soon",
		"SNILS 123-456-789 00",
	}
	for _, text := range pii {
		if !matchPII(text) {
			t.Fatalf("PII not detected: %q", text)
		}
	}
	for _, text := range []string{"17 + 25 = 42", "SHA-256 and 13/23", "the router model RT-2200"} {
		if matchPII(text) {
			t.Fatalf("false-positive PII on %q", text)
		}
	}
	for _, text := range []string{"The patient started a new medication after the diagnosis.", "Диагноз подтверждён, назначено лечение."} {
		if !matchMedical(text) {
			t.Fatalf("medical not detected: %q", text)
		}
	}
	if matchMedical("The holdout loss is 1.25 and the config is pinned.") {
		t.Fatalf("false-positive medical on technical text")
	}
	policy := DatasetPolicy{
		Sanitizer:           SanitizerVersion,
		MinInstructionRunes: 8,
		MinOutputRunes:      24,
		MaxOutputRunes:      100,
		MaxInstructionRunes: 200,
	}
	// Priority: a row matching secret and medical is counted as secrets.
	if got := classifyContent("Explain the diagnosis procedure clearly.", "", "Use sk-test-abcdefghijklmnopqrstuvwxyz123456 for the medical patient.", policy); got != "secrets" {
		t.Fatalf("priority = %q, want secrets", got)
	}
	if got := classifyContent("Explain the diagnosis procedure clearly.", "", "The patient started a new medication after the diagnosis.", policy); got != "medical" {
		t.Fatalf("medical classification = %q", got)
	}
	if got := classifyContent("Short", "", "This output is long enough to pass the minimum length.", policy); got != "too-short" {
		t.Fatalf("short instruction classification = %q", got)
	}
}
