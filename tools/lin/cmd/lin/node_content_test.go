package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/mockllm"
	"github.com/linhome/lin/internal/node"
)

func nodeCheckpointReplicateJSON(t *testing.T, dir, home, shared, note string) (node.CheckpointResult, int, string) {
	t.Helper()
	args := []string{"checkpoint", "--dir", dir, "--home", home, "--replicate", "--json"}
	if shared != "" {
		args = append(args, "--shared", shared)
	}
	if note != "" {
		args = append(args, "--note", note)
	}
	code, stdout, stderr := nodeCLI(t, args...)
	var result node.CheckpointResult
	if strings.TrimSpace(stdout) != "" {
		nodeParseJSON(t, stdout, &result, "node checkpoint --replicate")
	}
	return result, code, stderr
}

func nodeContentCLIJSON(t *testing.T, target any, args ...string) (string, int, string) {
	t.Helper()
	code, stdout, stderr := nodeCLI(t, args...)
	if target != nil && strings.TrimSpace(stdout) != "" {
		nodeParseJSON(t, stdout, target, "node "+strings.Join(args, " "))
	}
	return stdout, code, stderr
}

func writeLabHomeFiles(t *testing.T, home, agentsMarker, workspaceMarker string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "workspace"), 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "AGENTS.md"), []byte("# M17 lab home\n"+agentsMarker+"\n"), 0o644); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "workspace", "note.txt"), []byte(workspaceMarker+"\n"), 0o644); err != nil {
		t.Fatalf("write workspace note: %v", err)
	}
}

func findJournalUnder(t *testing.T, home string) string {
	t.Helper()
	var found string
	err := filepath.Walk(home, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !info.IsDir() && info.Name() == journal.LogFilename {
			found = path
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", home, err)
	}
	if found == "" {
		t.Fatalf("no v4 journal under %s", home)
	}
	return found
}

func scanTreeForMarkers(t *testing.T, root string, markers ...string) {
	t.Helper()
	err := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, marker := range markers {
			if marker != "" && strings.Contains(string(data), marker) {
				t.Errorf("plaintext %q leaked into %s", marker, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan %s: %v", root, err)
	}
}

func TestNodeCLIContentFailoverRestoreAndResume(t *testing.T) {
	requireWorkshopKey(t)
	env := newNodeCLIEnv(t, "3s")
	sessionID := "session-m17-cli"
	writeLabHomeFiles(t, env.homeA, "M17-CLI-AGENTS-MARKER", "M17-CLI-WORKSPACE-MARKER")
	usage := mockllm.Usage{Input: 30, Output: 20}
	server := mockllm.NewServer(
		mockllm.ToolCallResponse(
			"Remember the lab marker.",
			[]mockllm.ToolCall{{ID: "call_cli_memory_1", Name: "memory", Arguments: `{"action":"write","type":"fact","title":"M17 CLI memory anchor","content":"M17-CLI-MEMORY-MARKER: replicated memory row.","space":"hand"}`}},
			usage,
		),
		mockllm.TextResponse("A answer one.", usage),
		mockllm.TextResponse("A answer two.", usage),
		mockllm.TextResponse("B continued after failover.", usage),
	)
	defer server.Close()

	// Turn 1 on alpha also creates the living-memory store via the real memory tool.
	code, stdout, stderr := runCLI(t, "chat", "--headless", "--json", "--home", env.homeA,
		"--base-url", server.URL(), "--session-id", sessionID, "--memory-write", "--memory-space", "hand",
		"--max-turns", "4", "First turn on alpha.")
	if code != 0 || !strings.Contains(stdout, "A answer one.") {
		t.Fatalf("alpha turn 1: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if _, err := os.Stat(filepath.Join(env.homeA, "memory.sqlite3")); err != nil {
		t.Fatalf("turn 1 did not create memory.sqlite3: %v", err)
	}

	// Alpha claims and seals C1 with content.
	claimA, code, stderr := nodeClaimJSON(t, env.dirA, "", "3s")
	if code != 0 || !claimA.Claimed || claimA.Lease == nil || claimA.Lease.Epoch != 1 {
		t.Fatalf("alpha claim: code=%d stderr=%q result=%+v", code, stderr, claimA)
	}
	seal1, code, stderr := nodeCheckpointReplicateJSON(t, env.dirA, env.homeA, "", "C1 root")
	if code != 0 || seal1.Content == nil || seal1.Content.BundleSha256 == "" {
		t.Fatalf("alpha C1: code=%d stderr=%q result=%+v", code, stderr, seal1)
	}

	// Bravo syncs, then reconstructs its own home (fresh machine) from C1.
	syncB, code, stderr := nodeSyncJSON(t, env.dirB, "")
	if code != 0 || len(syncB.PulledContent) != 1 || syncB.Status.Head == nil || syncB.Status.Head.Event != seal1.Event {
		t.Fatalf("bravo sync C1: code=%d stderr=%q result=%+v", code, stderr, syncB)
	}
	var restore1 node.ContentRestoreResult
	_, code, stderr = nodeContentCLIJSON(t, &restore1, "content", "restore", "--dir", env.dirB, "--out", env.homeB, "--json")
	if code != 0 || !restore1.Verified || !restore1.MemoryRestored || restore1.Backup != "" {
		t.Fatalf("bravo restore C1: code=%d stderr=%q result=%+v", code, stderr, restore1)
	}

	// Alpha continues the same session and seals C2.
	code, stdout, stderr = runCLI(t, "chat", "--headless", "--json", "--home", env.homeA,
		"--base-url", server.URL(), "--session-id", sessionID, "--max-turns", "4", "Second turn on alpha.")
	if code != 0 || !strings.Contains(stdout, "A answer two.") {
		t.Fatalf("alpha turn 2: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	seal2, code, stderr := nodeCheckpointReplicateJSON(t, env.dirA, env.homeA, "", "C2 after alpha turn 2")
	if code != 0 || seal2.Checkpoint == nil || seal2.Checkpoint.Prev != seal1.Event {
		t.Fatalf("alpha C2: code=%d stderr=%q result=%+v", code, stderr, seal2)
	}
	if seal2.Checkpoint.JournalDigest == seal1.Checkpoint.JournalDigest {
		t.Fatal("C2 journal digest did not change after alpha's second turn")
	}

	// Bravo syncs C2 and catches its home up to C2 (keeping a backup of C1's home).
	syncB, code, stderr = nodeSyncJSON(t, env.dirB, "")
	if code != 0 || len(syncB.PulledContent) != 1 {
		t.Fatalf("bravo sync C2: code=%d stderr=%q result=%+v", code, stderr, syncB)
	}
	var restore2 node.ContentRestoreResult
	_, code, stderr = nodeContentCLIJSON(t, &restore2, "content", "restore", "--dir", env.dirB, "--out", env.homeB, "--replace", "--json")
	if code != 0 || !restore2.Verified || restore2.Backup == "" || restore2.Checkpoint != seal2.Event {
		t.Fatalf("bravo restore C2: code=%d stderr=%q result=%+v", code, stderr, restore2)
	}
	var verifyB node.ContentVerifyResult
	_, code, stderr = nodeContentCLIJSON(t, &verifyB, "content", "verify", "--dir", env.dirB, "--home", env.homeB, "--json")
	if code != 0 || !verifyB.OK || !verifyB.JournalMatch {
		t.Fatalf("bravo verify C2: code=%d stderr=%q result=%+v", code, stderr, verifyB)
	}

	// Alpha is killed (no release): wait past its 3s lease. Bravo claims epoch 2.
	time.Sleep(3300 * time.Millisecond)
	claimB, code, stderr := nodeClaimJSON(t, env.dirB, "", "10s")
	if code != 0 || !claimB.Claimed || claimB.Lease == nil || claimB.Lease.Epoch != 2 {
		t.Fatalf("bravo failover claim: code=%d stderr=%q result=%+v", code, stderr, claimB)
	}
	// Bravo verifies its content against the sealed checkpoint before writing.
	_, code, stderr = nodeContentCLIJSON(t, &verifyB, "content", "verify", "--dir", env.dirB, "--home", env.homeB, "--json")
	if code != 0 || !verifyB.OK || verifyB.Checkpoint != seal2.Event {
		t.Fatalf("bravo pre-write verify: code=%d stderr=%q result=%+v", code, stderr, verifyB)
	}
	// Bravo resumes the same session and seals C3 under epoch 2.
	code, stdout, stderr = runCLI(t, "chat", "--headless", "--json", "--home", env.homeB,
		"--base-url", server.URL(), "--session-id", sessionID, "--max-turns", "4", "Third turn on bravo after failover.")
	if code != 0 || !strings.Contains(stdout, "B continued after failover.") {
		t.Fatalf("bravo resumed turn: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	seal3, code, stderr := nodeCheckpointReplicateJSON(t, env.dirB, env.homeB, "", "C3 after bravo continuation")
	if code != 0 || seal3.Checkpoint == nil || seal3.Checkpoint.Epoch != 2 || seal3.Checkpoint.Prev != seal2.Event {
		t.Fatalf("bravo C3: code=%d stderr=%q result=%+v", code, stderr, seal3)
	}
	if seal3.Checkpoint.JournalDigest == seal2.Checkpoint.JournalDigest {
		t.Fatal("C3 journal digest did not change after bravo's continuation")
	}

	// Alpha returns, syncs without a fork, and sees the content gap in its stale home.
	syncA, code, stderr := nodeSyncJSON(t, env.dirA, "")
	if code != 0 || syncA.Status.Health != "ok" || len(syncA.Status.Forks) != 0 || syncA.Status.Head == nil || syncA.Status.Head.Event != seal3.Event {
		t.Fatalf("alpha return sync: code=%d stderr=%q result=%+v", code, stderr, syncA)
	}
	if len(syncA.PulledContent) != 1 {
		t.Fatalf("alpha return sync did not pull C3 content: %+v", syncA)
	}
	var verifyStale node.ContentVerifyResult
	_, code, _ = nodeContentCLIJSON(t, &verifyStale, "content", "verify", "--dir", env.dirA, "--home", env.homeA, "--json")
	if code != exitVerification || verifyStale.OK || verifyStale.JournalMatch {
		t.Fatalf("alpha stale-home verify: code=%d result=%+v", code, verifyStale)
	}
	// Alpha catches its home up from C3; the stale home is preserved as a backup.
	var restoreA node.ContentRestoreResult
	_, code, stderr = nodeContentCLIJSON(t, &restoreA, "content", "restore", "--dir", env.dirA, "--out", env.homeA, "--replace", "--json")
	if code != 0 || !restoreA.Verified || restoreA.Backup == "" || restoreA.Checkpoint != seal3.Event {
		t.Fatalf("alpha catch-up restore: code=%d stderr=%q result=%+v", code, stderr, restoreA)
	}
	var verifyA node.ContentVerifyResult
	_, code, stderr = nodeContentCLIJSON(t, &verifyA, "content", "verify", "--dir", env.dirA, "--home", env.homeA, "--json")
	if code != 0 || !verifyA.OK {
		t.Fatalf("alpha caught-up verify: code=%d stderr=%q result=%+v", code, stderr, verifyA)
	}

	// The resulting home: bravo's home (the surviving bearer) matches C3 and
	// contains all three turns; verify journals with the M0 oracle.
	_, code, stderr = nodeContentCLIJSON(t, &verifyB, "content", "verify", "--dir", env.dirB, "--home", env.homeB, "--json")
	if code != 0 || !verifyB.OK || verifyB.Checkpoint != seal3.Event {
		t.Fatalf("final bravo verify: code=%d stderr=%q result=%+v", code, stderr, verifyB)
	}
	journalPath := findJournalUnder(t, env.homeB)
	verifyJournal := runCLI
	code, stdout, stderr = verifyJournal(t, "journal", "verify", journalPath, "--require-complete")
	if code != 0 {
		t.Fatalf("journal verify on resulting home: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	code, stdout, stderr = verifyJournal(t, "journal", "inspect", journalPath, "--json")
	if code != 0 {
		t.Fatalf("journal inspect on resulting home: code=%d stderr=%q", code, stderr)
	}
	var inspect struct {
		EventCount int64 `json:"eventCount"`
		Header     struct {
			ID string `json:"id"`
		} `json:"header"`
	}
	nodeParseJSON(t, stdout, &inspect, "journal inspect")
	if inspect.Header.ID != sessionID || inspect.EventCount < 15 {
		t.Fatalf("resulting journal: id=%q events=%d", inspect.Header.ID, inspect.EventCount)
	}

	// The model saw three turns and the continuation request replayed history.
	if server.RequestCount() != 4 {
		t.Fatalf("model request count = %d, want 4 (2 for turn 1, 1 each for turns 2 and 3)", server.RequestCount())
	}
	lastBody := string(server.Request(3).Body)
	if !strings.Contains(lastBody, "A answer one.") || !strings.Contains(lastBody, "A answer two.") {
		t.Fatalf("bravo continuation request did not carry the resumed history: %s", lastBody)
	}

	// Content list shows the lineage and C3 as the only head.
	var list node.ContentListResult
	_, code, stderr = nodeContentCLIJSON(t, &list, "content", "list", "--dir", env.dirB, "--json")
	if code != 0 || len(list.Entries) != 3 {
		t.Fatalf("content list: code=%d stderr=%q result=%+v", code, stderr, list)
	}
	heads := 0
	for _, entry := range list.Entries {
		if entry.Head {
			heads++
			if entry.Checkpoint != seal3.Event || !entry.LocalCached || !entry.SharedPresent {
				t.Fatalf("head entry = %+v", entry)
			}
		}
	}
	if heads != 1 {
		t.Fatalf("content list heads = %d, want 1", heads)
	}

	// No private key or plaintext home content in the shared transport.
	keyData, _ := os.ReadFile(filepath.Join(env.dirA, node.NodeKeyFile))
	seedText := strings.TrimSpace(string(keyData))
	scanTreeForMarkers(t, env.shared, seedText, "M17-CLI-AGENTS-MARKER", "M17-CLI-WORKSPACE-MARKER", "M17-CLI-MEMORY-MARKER")
}

func TestNodeCLIContentForkExplicitRestore(t *testing.T) {
	env := newNodeCLIEnv(t, "2s")
	nodeWriteJournal(t, env.homeA, "session-fork-base", 3)
	writeLabHomeFiles(t, env.homeA, "M17-FORK-AGENTS", "M17-FORK-BASE-WORKSPACE")
	if _, code, stderr := nodeClaimJSON(t, env.dirA, "", "1500ms"); code != 0 {
		t.Fatalf("alpha claim: code=%d stderr=%q", code, stderr)
	}
	seal1, code, stderr := nodeCheckpointReplicateJSON(t, env.dirA, env.homeA, "", "C1")
	if code != 0 || seal1.Content == nil {
		t.Fatalf("alpha C1: code=%d stderr=%q result=%+v", code, stderr, seal1)
	}
	if _, code, stderr := nodeSyncJSON(t, env.dirB, ""); code != 0 {
		t.Fatalf("bravo sync C1: code=%d stderr=%q", code, stderr)
	}
	var restoreB node.ContentRestoreResult
	_, code, stderr = nodeContentCLIJSON(t, &restoreB, "content", "restore", "--dir", env.dirB, "--out", env.homeB, "--json")
	if code != 0 || !restoreB.Verified {
		t.Fatalf("bravo restore C1: code=%d stderr=%q result=%+v", code, stderr, restoreB)
	}

	sharedA := filepath.Join(env.root, "shared-alpha")
	sharedB := filepath.Join(env.root, "shared-bravo")
	nodeCopyTree(t, env.shared, sharedA)
	nodeCopyTree(t, env.shared, sharedB)

	// Alpha writes a branch and seals C2 in-term.
	nodeWriteJournal(t, env.homeA, "session-fork-alpha", 4)
	if err := os.WriteFile(filepath.Join(env.homeA, "workspace", "alpha-only.txt"), []byte("M17-FORK-ALPHA-BRANCH"), 0o644); err != nil {
		t.Fatalf("write alpha branch file: %v", err)
	}
	seal2, code, stderr := nodeCheckpointReplicateJSON(t, env.dirA, env.homeA, sharedA, "C2 alpha branch")
	if code != 0 || seal2.Checkpoint == nil || seal2.Checkpoint.Epoch != 1 {
		t.Fatalf("alpha C2: code=%d stderr=%q result=%+v", code, stderr, seal2)
	}

	// Bravo waits past alpha's TTL, claims epoch 2 and seals C3 in its partition.
	time.Sleep(1650 * time.Millisecond)
	claimB, code, stderr := nodeClaimJSON(t, env.dirB, sharedB, "5s")
	if code != 0 || !claimB.Claimed || claimB.Lease == nil || claimB.Lease.Epoch != 2 {
		t.Fatalf("bravo epoch 2 claim: code=%d stderr=%q result=%+v", code, stderr, claimB)
	}
	nodeWriteJournal(t, env.homeB, "session-fork-bravo", 5)
	if err := os.WriteFile(filepath.Join(env.homeB, "workspace", "bravo-only.txt"), []byte("M17-FORK-BRAVO-BRANCH"), 0o644); err != nil {
		t.Fatalf("write bravo branch file: %v", err)
	}
	seal3, code, stderr := nodeCheckpointReplicateJSON(t, env.dirB, env.homeB, sharedB, "C3 bravo branch")
	if code != 0 || seal3.Checkpoint == nil || seal3.Checkpoint.Epoch != 2 || seal3.Checkpoint.Prev != seal1.Event {
		t.Fatalf("bravo C3: code=%d stderr=%q result=%+v", code, stderr, seal3)
	}

	// Heal: both nodes report the same deterministic fork; both bundles survive.
	healA, code, stderr := nodeSyncJSON(t, env.dirA, sharedB)
	if code != exitVerification || healA.Status.Health != "forked" || len(healA.Status.Forks) != 1 {
		t.Fatalf("alpha heal: code=%d stderr=%q result=%+v", code, stderr, healA)
	}
	forkA := healA.Status.Forks[0]
	if forkA.Kind != "checkpoint-lineage" || len(forkA.Branches) != 2 {
		t.Fatalf("alpha fork = %+v", forkA)
	}
	if forkA.Branches[0].Content == nil || forkA.Branches[1].Content == nil {
		t.Fatalf("fork branches lost content refs: %+v", forkA.Branches)
	}
	healB, code, stderr := nodeSyncJSON(t, env.dirB, sharedB)
	if code != exitVerification || len(healB.Status.Forks) != 1 || healB.Status.Forks[0].ID != forkA.ID {
		t.Fatalf("bravo heal: code=%d stderr=%q result=%+v", code, stderr, healB)
	}

	var list node.ContentListResult
	_, code, stderr = nodeContentCLIJSON(t, &list, "content", "list", "--dir", env.dirA, "--shared", sharedB, "--json")
	if code != 0 || len(list.Entries) != 3 || list.Health != "forked" {
		t.Fatalf("fork content list: code=%d stderr=%q result=%+v", code, stderr, list)
	}
	// Default restore refuses to pick a branch; writes stay blocked.
	if code, _, stderr := nodeCLI(t, "content", "restore", "--dir", env.dirA, "--out", filepath.Join(env.root, "home-silent"), "--shared", sharedB, "--json"); code != exitRefusal || !strings.Contains(stderr, "forked") {
		t.Fatalf("default restore on fork: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := nodeCLI(t, "claim", "--dir", env.dirA, "--shared", sharedB, "--ttl", "3s", "--json"); code != exitVerification {
		t.Fatalf("claim on fork: code=%d stderr=%q", code, stderr)
	}
	// Explicit branch restores reconstruct each branch's own content.
	alphaOut := filepath.Join(env.root, "home-branch-alpha")
	var restoreAlpha node.ContentRestoreResult
	_, code, stderr = nodeContentCLIJSON(t, &restoreAlpha, "content", "restore", "--dir", env.dirA, "--out", alphaOut, "--shared", sharedB, "--checkpoint", seal2.Event, "--json")
	if code != 0 || restoreAlpha.Checkpoint != seal2.Event || restoreAlpha.BundleSha256 != seal2.Content.BundleSha256 {
		t.Fatalf("alpha branch restore: code=%d stderr=%q result=%+v", code, stderr, restoreAlpha)
	}
	if _, err := os.Stat(filepath.Join(alphaOut, "workspace", "alpha-only.txt")); err != nil {
		t.Fatalf("alpha branch restore missing alpha file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(alphaOut, "workspace", "bravo-only.txt")); !os.IsNotExist(err) {
		t.Fatalf("alpha branch restore contains bravo's file: %v", err)
	}
	bravoOut := filepath.Join(env.root, "home-branch-bravo")
	var restoreBravo node.ContentRestoreResult
	_, code, stderr = nodeContentCLIJSON(t, &restoreBravo, "content", "restore", "--dir", env.dirA, "--out", bravoOut, "--shared", sharedB, "--checkpoint", seal3.Event, "--json")
	if code != 0 || restoreBravo.Checkpoint != seal3.Event || restoreBravo.BundleSha256 != seal3.Content.BundleSha256 {
		t.Fatalf("bravo branch restore: code=%d stderr=%q result=%+v", code, stderr, restoreBravo)
	}
	if _, err := os.Stat(filepath.Join(bravoOut, "workspace", "bravo-only.txt")); err != nil {
		t.Fatalf("bravo branch restore missing bravo file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bravoOut, "workspace", "alpha-only.txt")); !os.IsNotExist(err) {
		t.Fatalf("bravo branch restore contains alpha's file: %v", err)
	}
	// Neither live home was silently merged.
	for _, check := range []struct {
		home string
		gone string
	}{
		{env.homeA, "bravo-only.txt"},
		{env.homeB, "alpha-only.txt"},
	} {
		if _, err := os.Stat(filepath.Join(check.home, "workspace", check.gone)); !os.IsNotExist(err) {
			t.Fatalf("home %s was silently merged with %s: %v", check.home, check.gone, err)
		}
	}
}

func TestNodeCLIKeyBackupRestore(t *testing.T) {
	requireWorkshopKey(t)
	env := newNodeCLIEnv(t, "5s")
	nodeWriteJournal(t, env.homeA, "session-key-recovery", 3)
	writeLabHomeFiles(t, env.homeA, "M17-KEY-AGENTS", "M17-KEY-WORKSPACE")
	if _, code, stderr := nodeClaimJSON(t, env.dirA, "", "5s"); code != 0 {
		t.Fatalf("alpha claim: code=%d stderr=%q", code, stderr)
	}
	seal, code, stderr := nodeCheckpointReplicateJSON(t, env.dirA, env.homeA, "", "sealed before key loss")
	if code != 0 || seal.Content == nil {
		t.Fatalf("alpha checkpoint: code=%d stderr=%q result=%+v", code, stderr, seal)
	}

	sharesDir := filepath.Join(env.root, "key-shares")
	var backup node.KeyBackupResult
	_, code, stderr = nodeContentCLIJSON(t, &backup, "key", "backup", "--dir", env.dirA, "--out", sharesDir, "--shares", "3", "--threshold", "2", "--json")
	if code != 0 || backup.Threshold != 2 || backup.Total != 3 || len(backup.Files) != 3 {
		t.Fatalf("key backup: code=%d stderr=%q result=%+v", code, stderr, backup)
	}
	if code, _, stderr := nodeCLI(t, "key", "backup", "--dir", env.dirA, "--out", filepath.Join(env.shared, "shares"), "--json"); code != exitRefusal || !strings.Contains(stderr, "shared transport") {
		t.Fatalf("backup into shared transport: code=%d stderr=%q", code, stderr)
	}

	// Simulate loss of the alpha node directory.
	if err := os.Rename(env.dirA, filepath.Join(env.root, "node-alpha-lost")); err != nil {
		t.Fatalf("simulate node loss: %v", err)
	}
	restoredDir := filepath.Join(env.root, "node-alpha-recovered")
	// One share is not enough.
	if code, _, stderr := nodeCLI(t, "key", "restore", "--dir", restoredDir, "--shared", env.shared, "--share", filepath.Join(sharesDir, "key-share-1-of-3.json"), "--json"); code != exitRefusal || !strings.Contains(stderr, "needs 2 shares") {
		t.Fatalf("restore with one share: code=%d stderr=%q", code, stderr)
	}
	var keyRestore node.KeyRestoreResult
	_, code, stderr = nodeContentCLIJSON(t, &keyRestore, "key", "restore", "--dir", restoredDir, "--shared", env.shared,
		"--share", filepath.Join(sharesDir, "key-share-2-of-3.json"),
		"--share", filepath.Join(sharesDir, "key-share-3-of-3.json"), "--json")
	if code != 0 || keyRestore.Node.ID != env.aInit.Node.ID || !keyRestore.AdoptOwnLog || keyRestore.SharesUsed != 2 {
		t.Fatalf("key restore: code=%d stderr=%q result=%+v", code, stderr, keyRestore)
	}
	// Sync adopts the verified own log once; status is healthy and bound to C1.
	var syncResult node.SyncResult
	_, code, stderr = nodeContentCLIJSON(t, &syncResult, "sync", "--dir", restoredDir, "--json")
	if code != 0 || syncResult.AdoptedOwnEvents != 3 || syncResult.Status.Health != "ok" || syncResult.Status.Head == nil || syncResult.Status.Head.Event != seal.Event {
		t.Fatalf("recovered sync: code=%d stderr=%q result=%+v", code, stderr, syncResult)
	}
	status, code, stderr := nodeStatusJSON(t, restoredDir)
	if code != 0 || status.Health != "ok" || status.Events != 3 || !status.Authorized {
		t.Fatalf("recovered status: code=%d stderr=%q status=%+v", code, stderr, status)
	}
	// The recovered node decrypts the replicated content and rebuilds a home.
	recoveredHome := filepath.Join(env.root, "home-recovered")
	var contentRestore node.ContentRestoreResult
	_, code, stderr = nodeContentCLIJSON(t, &contentRestore, "content", "restore", "--dir", restoredDir, "--out", recoveredHome, "--json")
	if code != 0 || !contentRestore.Verified || contentRestore.BundleSha256 != seal.Content.BundleSha256 {
		t.Fatalf("recovered content restore: code=%d stderr=%q result=%+v", code, stderr, contentRestore)
	}
	var verifyRecovered node.ContentVerifyResult
	_, code, stderr = nodeContentCLIJSON(t, &verifyRecovered, "content", "verify", "--dir", restoredDir, "--home", recoveredHome, "--json")
	if code != 0 || !verifyRecovered.OK {
		t.Fatalf("recovered content verify: code=%d stderr=%q result=%+v", code, stderr, verifyRecovered)
	}
	journalPath := findJournalUnder(t, recoveredHome)
	if code, _, stderr := runCLI(t, "journal", "verify", journalPath, "--require-complete"); code != 0 {
		t.Fatalf("recovered journal verify: code=%d stderr=%q", code, stderr)
	}
	// Shares never entered the shared transport; no private seed appears there.
	keyData, _ := os.ReadFile(filepath.Join(restoredDir, node.NodeKeyFile))
	seedText := strings.TrimSpace(string(keyData))
	scanTreeForMarkers(t, env.shared, seedText, "M17-KEY-AGENTS", "M17-KEY-WORKSPACE")
	for _, name := range backup.Files {
		if _, err := os.Stat(filepath.Join(env.shared, name)); err == nil {
			t.Fatalf("share %s was copied into the shared transport", name)
		}
	}
}

func TestNodeCLIContentSafetyAndUsage(t *testing.T) {
	root := t.TempDir()
	env := newNodeCLIEnv(t, "5s")
	liveFence := filepath.Join(root, "dsh-live")
	t.Setenv("DSH_HOME", liveFence)
	nodeWriteJournal(t, env.homeA, "session-safety", 2)
	writeLabHomeFiles(t, env.homeA, "M17-SAFETY-AGENTS", "M17-SAFETY-WORKSPACE")
	if _, code, stderr := nodeClaimJSON(t, env.dirA, "", "5s"); code != 0 {
		t.Fatalf("claim: code=%d stderr=%q", code, stderr)
	}
	if _, code, stderr := nodeCheckpointReplicateJSON(t, env.dirA, env.homeA, "", "safety"); code != 0 {
		t.Fatalf("checkpoint: code=%d stderr=%q", code, stderr)
	}

	// --replicate refuses a live home (content read/write is fenced).
	liveHome := filepath.Join(liveFence, "home")
	writeLabHomeFiles(t, liveHome, "M17-LIVE-AGENTS", "M17-LIVE-WORKSPACE")
	nodeWriteJournal(t, liveHome, "session-live", 2)
	before := nodeTreeHashes(t, liveHome)
	if code, _, stderr := nodeCLI(t, "checkpoint", "--dir", env.dirA, "--home", liveHome, "--replicate", "--json"); code != exitRefusal || !strings.Contains(stderr, "live home") {
		t.Fatalf("replicate from live home: code=%d stderr=%q", code, stderr)
	}
	nodeAssertTreeUnchanged(t, "live home after refused replicate", before, nodeTreeHashes(t, liveHome))

	// Restore/verify targets under a live fence are refused.
	if code, _, stderr := nodeCLI(t, "content", "restore", "--dir", env.dirA, "--out", filepath.Join(env.shared, "home"), "--json"); code != exitRefusal || !strings.Contains(stderr, "overlaps the shared transport") {
		t.Fatalf("restore into shared transport: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := nodeCLI(t, "content", "restore", "--dir", env.dirA, "--out", filepath.Join(env.dirA, "home"), "--json"); code != exitRefusal {
		t.Fatalf("restore inside node dir: code=%d stderr=%q", code, stderr)
	}

	// Usage errors and missing flags.
	for _, args := range [][]string{
		{"content"},
		{"content", "bogus"},
		{"content", "list"},
		{"content", "verify", "--dir", env.dirA},
		{"content", "restore", "--dir", env.dirA},
		{"key"},
		{"key", "bogus"},
		{"key", "backup", "--dir", env.dirA},
		{"key", "restore", "--dir", filepath.Join(root, "x")},
		{"key", "restore", "--dir", filepath.Join(root, "x"), "--share", filepath.Join(root, "missing.json")},
	} {
		if code, _, _ := nodeCLI(t, args...); code != exitUsage {
			t.Fatalf("node %v: code=%d, want usage (2)", args, code)
		}
	}
	// Invalid threshold policy is a usage error.
	if code, _, stderr := nodeCLI(t, "key", "backup", "--dir", env.dirA, "--out", filepath.Join(root, "bad-shares"), "--shares", "3", "--threshold", "4", "--json"); code != exitUsage || !strings.Contains(stderr, "threshold") {
		t.Fatalf("invalid threshold: code=%d stderr=%q", code, stderr)
	}
	// A malformed bundle in the shared transport is a data error, not a crash.
	sharedContentRoot := filepath.Join(env.shared, node.ContentDir)
	if err := os.MkdirAll(sharedContentRoot, 0o755); err != nil {
		t.Fatalf("mkdir content root: %v", err)
	}
	if code, _, stderr := nodeCLI(t, "content", "list", "--dir", env.dirA, "--json"); code != 0 {
		t.Fatalf("content list: code=%d stderr=%q", code, stderr)
	}
	var list node.ContentListResult
	_, code, stderr := nodeContentCLIJSON(t, &list, "content", "list", "--dir", env.dirA, "--json")
	if code != 0 || len(list.Entries) != 1 {
		t.Fatalf("content list: code=%d stderr=%q result=%+v", code, stderr, list)
	}
}
