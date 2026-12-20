package portable

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linhome/lin/internal/m25fixture"
)

func importGood(t *testing.T, bundle, target string, extra func(*ImportOptions)) *ImportResult {
	t.Helper()
	opts := ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, Now: testNow}
	if extra != nil {
		extra(&opts)
	}
	result, err := Import(opts)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	return result
}

func TestImportGatesRefusalsAndDryRun(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-import", bank: true, boardSelf: true})
	before := treeHashes(t, home)
	bundle, _ := exportGood(t, home, nil)
	parent := t.TempDir()

	t.Run("operator and confirm gates", func(t *testing.T) {
		target := filepath.Join(parent, "gate-target")
		if _, err := Import(ImportOptions{In: bundle, Target: target, Confirm: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "--operator") {
			t.Fatalf("missing operator: %v", err)
		}
		if _, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Now: testNow}); err == nil || !strings.Contains(err.Error(), "--confirm") {
			t.Fatalf("missing confirm: %v", err)
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatalf("refused import created target")
		}
	})
	t.Run("missing and invalid bundle", func(t *testing.T) {
		target := filepath.Join(parent, "bad-bundle-target")
		if _, err := Import(ImportOptions{In: filepath.Join(parent, "nope"), Target: target, Operator: "dima", Confirm: true, Now: testNow}); err == nil {
			t.Fatalf("missing bundle accepted")
		}
		tampered := filepath.Join(t.TempDir(), "bundle")
		copyTree(t, bundle, tampered)
		if err := os.WriteFile(filepath.Join(tampered, HomeDirName, "AGENTS.md"), []byte("changed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Import(ImportOptions{In: tampered, Target: target, Operator: "dima", Confirm: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "failed verification") {
			t.Fatalf("tampered bundle: %v", err)
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatalf("tampered import created target")
		}
	})
	t.Run("non-empty target needs replace", func(t *testing.T) {
		target := filepath.Join(parent, "occupied")
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "keep.txt"), []byte("old data\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "--replace") {
			t.Fatalf("non-empty target without replace: %v", err)
		}
		// --replace without --confirm is still refused by the confirm gate.
		if _, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Replace: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "--confirm") {
			t.Fatalf("replace without confirm: %v", err)
		}
		// Dry run refuses the same case and writes nothing.
		if _, err := Import(ImportOptions{In: bundle, Target: target, DryRun: true, Replace: false, Now: testNow}); err == nil || !strings.Contains(err.Error(), "--replace") {
			t.Fatalf("dry run non-empty without replace: %v", err)
		}
		// Dry run with --replace previews the backup and writes nothing.
		dry, err := Import(ImportOptions{In: bundle, Target: target, DryRun: true, Replace: true, Now: testNow})
		if err != nil {
			t.Fatalf("dry run replace: %v", err)
		}
		if !dry.Replaced || !strings.Contains(dry.BackupPath, ".pre-import-") {
			t.Fatalf("dry run replace result = %+v", dry)
		}
		if _, err := os.Stat(filepath.Join(target, "keep.txt")); err != nil {
			t.Fatalf("dry run modified the target: %v", err)
		}
		if _, err := os.Lstat(dry.BackupPath); !os.IsNotExist(err) {
			t.Fatalf("dry run created a backup")
		}
	})
	t.Run("overlap and path refusals", func(t *testing.T) {
		// Target is the source home from the manifest.
		if _, err := Import(ImportOptions{In: bundle, Target: home, Operator: "dima", Confirm: true, Replace: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "source home") {
			t.Fatalf("target == source: %v", err)
		}
		// Target inside the bundle.
		if _, err := Import(ImportOptions{In: bundle, Target: filepath.Join(bundle, "inside"), Operator: "dima", Confirm: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "overlaps the bundle") {
			t.Fatalf("target inside bundle: %v", err)
		}
		// Target is an existing file.
		fileTarget := filepath.Join(parent, "a-file")
		if err := os.WriteFile(fileTarget, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Import(ImportOptions{In: bundle, Target: fileTarget, Operator: "dima", Confirm: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("file target: %v", err)
		}
		// A volume root is refused: D:\ contains the protected father tree, so
		// the never-fence fires first; it must never be treated as a home.
		if _, err := Import(ImportOptions{In: bundle, Target: `D:\`, Operator: "dima", Confirm: true, Now: testNow}); err == nil || (!strings.Contains(err.Error(), "protected path") && !strings.Contains(err.Error(), "volume root")) {
			t.Fatalf("volume root target: %v", err)
		}
		// Protected never-fence target is refused.
		if _, err := Import(ImportOptions{In: bundle, Target: `D:\Snapshots\father\home`, Operator: "dima", Confirm: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "protected path") {
			t.Fatalf("never-fence target: %v", err)
		}
		assertTreesEqual(t, "source after refused imports", before, treeHashes(t, home))
	})
	t.Run("live target refused", func(t *testing.T) {
		liveHome := filepath.Join(t.TempDir(), "live-home")
		if err := os.MkdirAll(liveHome, 0o755); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(liveHome, "sentinel.txt")
		if err := os.WriteFile(sentinel, []byte("M25-LIVE-SENTINEL\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		beforeLive := treeHashes(t, liveHome)
		t.Setenv("DSH_HOME", liveHome)
		target := filepath.Join(liveHome, "home")
		if _, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "live home") {
			t.Fatalf("live target: %v", err)
		}
		if _, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, Replace: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "live home") {
			t.Fatalf("live target with replace: %v", err)
		}
		assertTreesEqual(t, "live sentinel after refused imports", beforeLive, treeHashes(t, liveHome))
	})
	t.Run("replace with backup succeeds", func(t *testing.T) {
		target := filepath.Join(parent, "replace-target")
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "old.txt"), []byte("previous home data\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		oldBefore := treeHashes(t, target)
		result := importGood(t, bundle, target, func(opts *ImportOptions) { opts.Replace = true })
		if !result.Replaced || result.BackupPath == "" {
			t.Fatalf("replace result = %+v", result)
		}
		backupHashes := treeHashes(t, result.BackupPath)
		assertTreesEqual(t, "backup contents", oldBefore, backupHashes)
		if _, err := os.Stat(filepath.Join(target, "old.txt")); !os.IsNotExist(err) {
			t.Fatalf("old file survived in the replaced target")
		}
		record, err := readImportRecord(target)
		if err != nil || record == nil || record.Backup == nil || record.Backup.Path != result.BackupPath {
			t.Fatalf("import record backup = %+v, %v", record, err)
		}
		report, err := CheckContinuity(ContinuityOptions{Bundle: bundle, After: target, Now: testNow})
		if err != nil || report.Result != "PASS" {
			t.Fatalf("continuity after replace = %v, %v", report, err)
		}
	})
}

func TestImportLockConcurrencyAndStaleTakeover(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-lock", bank: false})
	bundle, _ := exportGood(t, home, nil)
	parent := t.TempDir()
	target := filepath.Join(parent, "locked-target")
	lockPath := lockPathFor("import", target)

	// Fresh lock blocks the import.
	if err := os.WriteFile(lockPath, []byte("pid=12345\nat=now\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, LockWait: 50 * time.Millisecond, Now: testNow})
	if err == nil || !strings.Contains(err.Error(), "locked by another operation") {
		t.Fatalf("fresh lock import: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("lock wait took too long: %v", time.Since(start))
	}
	if _, statErr := os.Lstat(target); !os.IsNotExist(statErr) {
		t.Fatalf("locked import created target")
	}

	// Stale lock is quarantined and taken over.
	old := time.Now().Add(-2 * DefaultLockStale)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}
	result, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, LockWait: time.Second, Now: testNow})
	if err != nil {
		t.Fatalf("stale lock import: %v", err)
	}
	if result.FilesRestored == 0 {
		t.Fatalf("stale takeover result = %+v", result)
	}
	if lockExists(lockPath) {
		t.Fatalf("lock file left behind after success")
	}
	// No staging/tombstone siblings remain.
	entries, _ := os.ReadDir(parent)
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "linhome-import-staging") || strings.Contains(entry.Name(), "linhome-import-empty") || strings.HasSuffix(entry.Name(), ".lock") {
			t.Fatalf("leftover sibling %q after import", entry.Name())
		}
	}

	// Two concurrent imports to one new target: exactly one succeeds.
	raceTarget := filepath.Join(parent, "race-target")
	var waitGroup sync.WaitGroup
	results := make([]error, 2)
	for index := 0; index < 2; index++ {
		waitGroup.Add(1)
		go func(slot int) {
			defer waitGroup.Done()
			_, importErr := Import(ImportOptions{In: bundle, Target: raceTarget, Operator: "dima", Confirm: true, LockWait: 1500 * time.Millisecond, Now: testNow})
			results[slot] = importErr
		}(index)
	}
	waitGroup.Wait()
	successes := 0
	for _, resultErr := range results {
		if resultErr == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent imports: %d succeeded, errors=%v", successes, results)
	}
	if _, err := readImportRecord(raceTarget); err != nil {
		t.Fatalf("racing import left no valid record: %v", err)
	}
	if _, err := Verify(VerifyOptions{BundleDir: bundle, Now: testNow}); err != nil {
		t.Fatalf("bundle changed after racing imports: %v", err)
	}
}

func TestImportRollbackOnPostSwapFailure(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-rollback", bank: true, boardSelf: true})
	bundle, _ := exportGood(t, home, nil)
	parent := t.TempDir()

	t.Run("new target rolls back to absent", func(t *testing.T) {
		target := filepath.Join(parent, "new-target")
		importPostSwapHook = func(target string) error { return os.ErrInvalid }
		t.Cleanup(func() { importPostSwapHook = nil })
		if _, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "previous target restored") {
			t.Fatalf("hook failure import: %v", err)
		}
		if _, statErr := os.Lstat(target); !os.IsNotExist(statErr) {
			t.Fatalf("failed import left a target behind: %v", statErr)
		}
		importPostSwapHook = nil
		entries, _ := os.ReadDir(parent)
		for _, entry := range entries {
			if strings.Contains(entry.Name(), "linhome-import") || strings.HasSuffix(entry.Name(), ".lock") {
				t.Fatalf("leftover %q after rollback", entry.Name())
			}
		}
	})

	t.Run("existing target rolls back byte-identical", func(t *testing.T) {
		target := filepath.Join(parent, "old-target")
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "old.txt"), []byte("previous home data\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(target, "sessions", "p", "s"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "sessions", "p", "s", "session.v4.jsonl.zstd"), []byte("old journal"), 0o600); err != nil {
			t.Fatal(err)
		}
		oldBefore := treeHashes(t, target)
		importPostSwapHook = func(target string) error { return os.ErrInvalid }
		t.Cleanup(func() { importPostSwapHook = nil })
		if _, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, Replace: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "previous target restored") {
			t.Fatalf("hook failure replace import: %v", err)
		}
		assertTreesEqual(t, "target after rollback", oldBefore, treeHashes(t, target))
		importPostSwapHook = nil
		entries, _ := os.ReadDir(parent)
		for _, entry := range entries {
			if strings.Contains(entry.Name(), "pre-import") || strings.Contains(entry.Name(), "linhome-import") || strings.HasSuffix(entry.Name(), ".lock") {
				t.Fatalf("leftover %q after rollback", entry.Name())
			}
		}
	})

	t.Run("post-swap verification failure rolls back", func(t *testing.T) {
		target := filepath.Join(parent, "corrupt-target")
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "old.txt"), []byte("previous home data\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		oldBefore := treeHashes(t, target)
		importPostSwapHook = func(target string) error {
			return os.WriteFile(filepath.Join(target, "AGENTS.md"), []byte("corrupted after swap\n"), 0o600)
		}
		t.Cleanup(func() { importPostSwapHook = nil })
		if _, err := Import(ImportOptions{In: bundle, Target: target, Operator: "dima", Confirm: true, Replace: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "post-swap verification") {
			t.Fatalf("corrupt post-swap import: %v", err)
		}
		assertTreesEqual(t, "corrupt target after rollback", oldBefore, treeHashes(t, target))
		importPostSwapHook = nil
	})
}

func findContinuityCheck(report *ContinuityReport, name string) *ContinuityCheck {
	for index := range report.Checks {
		if report.Checks[index].Name == name {
			return &report.Checks[index]
		}
	}
	return nil
}

func TestContinuityDiffMatrix(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-continuity", bank: true, boardSelf: true, includeBooks: true})
	bundle, _ := exportGood(t, home, nil)
	baseTarget := filepath.Join(t.TempDir(), "target")
	importGood(t, bundle, baseTarget, nil)

	baseline, err := CheckContinuity(ContinuityOptions{Bundle: bundle, After: baseTarget, Now: testNow})
	if err != nil || baseline.Result != "PASS" {
		t.Fatalf("baseline continuity = %v, %v", baseline, err)
	}
	if !baseline.IdentityAnchors.AllPreserved {
		t.Fatalf("baseline identity anchors = %+v", baseline.IdentityAnchors)
	}

	mutate := func(t *testing.T, apply func(target string)) *ContinuityReport {
		t.Helper()
		target := filepath.Join(t.TempDir(), "target")
		copyTree(t, baseTarget, target)
		apply(target)
		report, err := CheckContinuity(ContinuityOptions{Bundle: bundle, After: target, Now: testNow})
		if err != nil {
			t.Fatalf("continuity: %v", err)
		}
		if report.Result != "DIFF" || len(report.Diffs) == 0 {
			t.Fatalf("mutation was not detected: result=%s diffs=%v", report.Result, report.Diffs)
		}
		return report
	}
	writeBoardCopy := func(target string, self bool, notes int) {
		if err := m25fixture.WriteBoard(filepath.Join(target, "board-state.json"), self, notes); err != nil {
			t.Fatalf("write board: %v", err)
		}
	}

	t.Run("missing AGENTS.md", func(t *testing.T) {
		report := mutate(t, func(target string) {
			if err := os.Remove(filepath.Join(target, "AGENTS.md")); err != nil {
				t.Fatal(err)
			}
		})
		check := findContinuityCheck(report, "anchors.agents")
		if check == nil || check.Status != "diff" || !strings.Contains(check.Detail, "missing AGENTS.md") {
			t.Fatalf("anchors.agents check = %+v", check)
		}
		if report.IdentityAnchors.AllPreserved || report.IdentityAnchors.AgentsPresent {
			t.Fatalf("identity report = %+v", report.IdentityAnchors)
		}
	})
	t.Run("missing LIN-ANCHORS.md", func(t *testing.T) {
		report := mutate(t, func(target string) {
			if err := os.Remove(filepath.Join(target, "LIN-ANCHORS.md")); err != nil {
				t.Fatal(err)
			}
		})
		check := findContinuityCheck(report, "anchors.lin-anchors")
		if check == nil || check.Status != "diff" || !strings.Contains(check.Detail, "lost") {
			t.Fatalf("anchors.lin-anchors check = %+v", check)
		}
		if report.IdentityAnchors.AllPreserved {
			t.Fatalf("identity preserved despite lost LIN-ANCHORS")
		}
	})
	t.Run("changed AGENTS.md", func(t *testing.T) {
		report := mutate(t, func(target string) {
			if err := os.WriteFile(filepath.Join(target, "AGENTS.md"), []byte("# changed\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		check := findContinuityCheck(report, "anchors.agents")
		if check == nil || check.Status != "diff" || !strings.Contains(check.Detail, "differs") {
			t.Fatalf("changed anchors check = %+v", check)
		}
	})
	t.Run("journal mismatch", func(t *testing.T) {
		report := mutate(t, func(target string) {
			if _, err := m25fixture.WriteJournal(target, m25fixture.DefaultProject, m25fixture.DefaultSessionID, 4); err != nil {
				t.Fatalf("replace journal: %v", err)
			}
		})
		check := findContinuityCheck(report, "journals")
		if check == nil || check.Status != "diff" || !strings.Contains(check.Detail, "changed") {
			t.Fatalf("journals check = %+v", check)
		}
	})
	t.Run("missing journal", func(t *testing.T) {
		report := mutate(t, func(target string) {
			if err := os.RemoveAll(filepath.Join(target, "sessions")); err != nil {
				t.Fatal(err)
			}
		})
		check := findContinuityCheck(report, "journals")
		if check == nil || check.Status != "diff" || !strings.Contains(check.Detail, "missing") {
			t.Fatalf("missing journal check = %+v", check)
		}
	})
	t.Run("extra journal", func(t *testing.T) {
		report := mutate(t, func(target string) {
			if _, err := m25fixture.WriteJournal(target, m25fixture.DefaultProject, "session-m25-extra-0002", 2); err != nil {
				t.Fatalf("add journal: %v", err)
			}
		})
		check := findContinuityCheck(report, "journals")
		if check == nil || check.Status != "diff" || !strings.Contains(check.Detail, "extra") {
			t.Fatalf("extra journal check = %+v", check)
		}
	})
	t.Run("board change", func(t *testing.T) {
		report := mutate(t, func(target string) { writeBoardCopy(target, true, 3) })
		check := findContinuityCheck(report, "board")
		if check == nil || check.Status != "diff" || !strings.Contains(check.Detail, "differs") {
			t.Fatalf("board check = %+v", check)
		}
	})
	t.Run("board self lost", func(t *testing.T) {
		report := mutate(t, func(target string) { writeBoardCopy(target, false, 2) })
		check := findContinuityCheck(report, "identity.board-self")
		if check == nil || check.Status != "diff" || !strings.Contains(check.Detail, "lost") {
			t.Fatalf("board-self check = %+v", check)
		}
		if report.IdentityAnchors.BoardSelfPresent || report.IdentityAnchors.AllPreserved {
			t.Fatalf("identity report = %+v", report.IdentityAnchors)
		}
	})
	t.Run("memory change", func(t *testing.T) {
		report := mutate(t, func(target string) {
			if err := m25fixture.WriteMemory(filepath.Join(target, "memory.sqlite3"), 4); err != nil {
				t.Fatalf("add memory rows: %v", err)
			}
		})
		check := findContinuityCheck(report, "memory")
		if check == nil || check.Status != "diff" {
			t.Fatalf("memory check = %+v", check)
		}
	})
	t.Run("adapter base pin change", func(t *testing.T) {
		report := mutate(t, func(target string) {
			bankPath := filepath.Join(target, "adapters", "adapter-bank.json")
			data, err := os.ReadFile(bankPath)
			if err != nil {
				t.Fatal(err)
			}
			changed := strings.ReplaceAll(string(data), m25fixture.DefaultBaseRevision, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
			if changed == string(data) {
				t.Fatalf("base revision not found in adapter-bank.json")
			}
			if err := os.WriteFile(bankPath, []byte(changed), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		check := findContinuityCheck(report, "adapters.base")
		if check == nil || check.Status != "diff" || !strings.Contains(check.Detail, "base pin differs") {
			t.Fatalf("adapters.base check = %+v", check)
		}
	})
	t.Run("adapter entry status change", func(t *testing.T) {
		report := mutate(t, func(target string) {
			bankPath := filepath.Join(target, "adapters", "adapter-bank.json")
			data, err := os.ReadFile(bankPath)
			if err != nil {
				t.Fatal(err)
			}
			changed := strings.Replace(string(data), `"status": "active"`, `"status": "archived"`, 1)
			if changed == string(data) {
				t.Fatalf("status not found in adapter-bank.json")
			}
			if err := os.WriteFile(bankPath, []byte(changed), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		check := findContinuityCheck(report, "adapters.entries")
		if check == nil || check.Status != "diff" || !strings.Contains(check.Detail, "self-v1 changed") {
			t.Fatalf("adapters.entries check = %+v", check)
		}
	})
	t.Run("adapter bank missing", func(t *testing.T) {
		report := mutate(t, func(target string) {
			if err := os.RemoveAll(filepath.Join(target, "adapters")); err != nil {
				t.Fatal(err)
			}
		})
		check := findContinuityCheck(report, "adapters.base")
		if check == nil || check.Status != "diff" || !strings.Contains(check.Detail, "missing") {
			t.Fatalf("missing adapter bank check = %+v", check)
		}
	})
	t.Run("line identity change", func(t *testing.T) {
		report := mutate(t, func(target string) {
			linePath := filepath.Join(target, "line.json")
			data, err := os.ReadFile(linePath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(linePath, []byte(strings.Replace(string(data), "lin-m25-continuity", "lin-other-line", 1)), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		check := findContinuityCheck(report, "line.identity")
		if check == nil || check.Status != "diff" || !strings.Contains(check.Detail, "line id differs") {
			t.Fatalf("line.identity check = %+v", check)
		}
	})
	t.Run("book list change", func(t *testing.T) {
		report := mutate(t, func(target string) {
			if err := os.WriteFile(filepath.Join(target, "BOOKS.md"), []byte("- Book one\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		check := findContinuityCheck(report, "books")
		if check == nil || check.Status != "diff" {
			t.Fatalf("books check = %+v", check)
		}
	})
}

func TestContinuitySourceVsTargetAndLiveFence(t *testing.T) {
	home := buildTestHome(t, testHomeOptions{lineID: "lin-m25-cont-home", bank: true, boardSelf: true, addExcluded: true})
	before := treeHashes(t, home)
	bundle, _ := exportGood(t, home, nil)
	target := filepath.Join(t.TempDir(), "target")
	importGood(t, bundle, target, nil)

	report, err := CheckContinuity(ContinuityOptions{Before: home, After: target, Now: testNow})
	if err != nil || report.Result != "PASS" {
		t.Fatalf("source vs target continuity = %v, %v", report, err)
	}
	assertTreesEqual(t, "source after continuity", before, treeHashes(t, home))

	// Live source needs --allow-live-source; then it is still read-only.
	t.Setenv("DSH_HOME", home)
	if _, err := CheckContinuity(ContinuityOptions{Before: home, After: target, Now: testNow}); err == nil || !strings.Contains(err.Error(), "live home") {
		t.Fatalf("live before without allow: %v", err)
	}
	report, err = CheckContinuity(ContinuityOptions{Before: home, After: target, AllowLiveSource: true, Now: testNow})
	if err != nil || report.Result != "PASS" {
		t.Fatalf("live before with allow: %v, %v", report, err)
	}
	assertTreesEqual(t, "live source after continuity", before, treeHashes(t, home))
	// Never-fence before is refused even with the live flag.
	if _, err := CheckContinuity(ContinuityOptions{Before: `D:\Snapshots\father`, After: target, AllowLiveSource: true, Now: testNow}); err == nil || !strings.Contains(err.Error(), "protected path") {
		t.Fatalf("never-fence before: %v", err)
	}
	// A tampered bundle used as --bundle is refused before comparison.
	tampered := filepath.Join(t.TempDir(), "bundle")
	copyTree(t, bundle, tampered)
	if err := os.WriteFile(filepath.Join(tampered, HomeDirName, "AGENTS.md"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckContinuity(ContinuityOptions{Bundle: tampered, After: target, Now: testNow}); err == nil || !strings.Contains(err.Error(), "failed verification") {
		t.Fatalf("tampered bundle continuity: %v", err)
	}
	// Usage checks: no source, or both source and bundle.
	if _, err := CheckContinuity(ContinuityOptions{After: target, Now: testNow}); err == nil {
		t.Fatalf("continuity without a source accepted")
	}
	if _, err := CheckContinuity(ContinuityOptions{Before: home, Bundle: bundle, After: target, Now: testNow}); err == nil {
		t.Fatalf("continuity with both before and bundle accepted")
	}
}

func TestMemoryLogicalDigestIsLayoutIndependent(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "memory.sqlite3")
	if err := m25fixture.WriteMemory(dbPath, 3); err != nil {
		t.Fatal(err)
	}
	first, err := snapshotMemoryStore(dbPath, "home", testNow)
	if err != nil {
		t.Fatalf("snapshot 1: %v", err)
	}
	second, err := snapshotMemoryStore(dbPath, "home", testNow)
	if err != nil {
		t.Fatalf("snapshot 2: %v", err)
	}
	if first.Summary.LogicalDigest != second.Summary.LogicalDigest {
		t.Fatalf("logical digest changed between snapshots: %s vs %s", first.Summary.LogicalDigest, second.Summary.LogicalDigest)
	}
	if first.Summary.Entries != 3 || first.Summary.Active != 3 {
		t.Fatalf("memory summary = %+v", first.Summary)
	}
	if err := m25fixture.WriteMemory(dbPath, 1); err != nil {
		t.Fatal(err)
	}
	third, err := snapshotMemoryStore(dbPath, "home", testNow)
	if err != nil {
		t.Fatalf("snapshot 3: %v", err)
	}
	if third.Summary.LogicalDigest == first.Summary.LogicalDigest {
		t.Fatalf("logical digest did not change after a row was added")
	}
	if third.Summary.Entries != first.Summary.Entries+1 {
		t.Fatalf("entries = %d, want %d", third.Summary.Entries, first.Summary.Entries+1)
	}
}

func TestPathResolveFences(t *testing.T) {
	// Never fence overlaps are refused even for non-existent paths.
	for _, path := range []string{`D:\Snapshots\father`, `D:\Snapshots\father\home`, `d:\snapshots\FATHER\x`} {
		if _, _, err := resolvePath(path, "test path", true); err == nil || !strings.Contains(err.Error(), "protected path") {
			t.Fatalf("resolvePath(%q) = %v, want protected-path refusal", path, err)
		}
	}
	// Live homes are refused without allowLive, allowed with it.
	live := t.TempDir()
	t.Setenv("DSH_HOME", live)
	if _, _, err := resolvePath(filepath.Join(live, "x"), "test path", false); err == nil || !strings.Contains(err.Error(), "live home") {
		t.Fatalf("live path without allow: %v", err)
	}
	resolved, fence, err := resolvePath(filepath.Join(live, "x"), "test path", true)
	if err != nil || fence == "" || resolved == "" {
		t.Fatalf("live path with allow = %q, %q, %v", resolved, fence, err)
	}
	// Documented live homes are refused.
	if _, _, err := resolvePath(`C:\Linhome\home`, "test path", false); err == nil || !strings.Contains(err.Error(), "live home") {
		t.Fatalf("documented live home: %v", err)
	}
	// A target symlink is refused (when symlinks are available).
	linkParent := t.TempDir()
	realDir := filepath.Join(linkParent, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(linkParent, "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := Import(ImportOptions{In: filepath.Join(linkParent, "nope"), Target: link, Operator: "dima", Confirm: true, Now: testNow}); err == nil {
		t.Fatalf("symlink target accepted or wrong error ordering")
	}
	if target, _, err := resolvePath(link, "target", false); err != nil && !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("resolvePath symlink error = %v", err)
	} else {
		_ = target
	}
	exists, info, err := requireNoFinalSymlink(link, "target")
	if err == nil || !strings.Contains(err.Error(), "symlink") || !exists || info != nil {
		t.Fatalf("requireNoFinalSymlink link = %v, %v, %v", exists, info, err)
	}
}
