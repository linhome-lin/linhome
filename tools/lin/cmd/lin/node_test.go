package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/node"
	"github.com/linhome/lin/internal/testfixture"
)

const nodeTestProject = "--D-Projects-LLM-Hardness-node--"

type nodeCLIEnv struct {
	t      *testing.T
	root   string
	shared string
	dirA   string
	dirB   string
	homeA  string
	homeB  string
	aInit  node.InitResult
	bInit  node.InitResult
}

func nodeCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return runCLI(t, append([]string{"node"}, args...)...)
}

func nodeParseJSON(t *testing.T, stdout string, target any, context string) {
	t.Helper()
	if strings.TrimSpace(stdout) == "" {
		t.Fatalf("%s: empty JSON output", context)
	}
	if err := json.Unmarshal([]byte(stdout), target); err != nil {
		t.Fatalf("%s: parse JSON: %v\nstdout=%s", context, err, stdout)
	}
}

func nodeInitJSON(t *testing.T, args ...string) node.InitResult {
	t.Helper()
	full := append([]string{"init", "--json"}, args...)
	code, stdout, stderr := nodeCLI(t, full...)
	if code != 0 {
		t.Fatalf("node init %v: code=%d stderr=%q stdout=%q", args, code, stderr, stdout)
	}
	var result node.InitResult
	nodeParseJSON(t, stdout, &result, "node init")
	return result
}

func nodeStatusJSON(t *testing.T, dir string) (node.Status, int, string) {
	t.Helper()
	code, stdout, stderr := nodeCLI(t, "status", "--dir", dir, "--json")
	var status node.Status
	if strings.TrimSpace(stdout) != "" {
		nodeParseJSON(t, stdout, &status, "node status")
	}
	return status, code, stderr
}

func nodeSyncJSON(t *testing.T, dir, shared string) (node.SyncResult, int, string) {
	t.Helper()
	args := []string{"sync", "--dir", dir, "--json"}
	if shared != "" {
		args = append(args, "--shared", shared)
	}
	code, stdout, stderr := nodeCLI(t, args...)
	var result node.SyncResult
	if strings.TrimSpace(stdout) != "" {
		nodeParseJSON(t, stdout, &result, "node sync")
	}
	return result, code, stderr
}

func nodeClaimJSON(t *testing.T, dir, shared, ttl string) (node.ClaimResult, int, string) {
	t.Helper()
	args := []string{"claim", "--dir", dir, "--json"}
	if shared != "" {
		args = append(args, "--shared", shared)
	}
	if ttl != "" {
		args = append(args, "--ttl", ttl)
	}
	code, stdout, stderr := nodeCLI(t, args...)
	var result node.ClaimResult
	if strings.TrimSpace(stdout) != "" {
		nodeParseJSON(t, stdout, &result, "node claim")
	}
	return result, code, stderr
}

func nodeCheckpointJSON(t *testing.T, dir, home, shared, note string) (node.CheckpointResult, int, string) {
	t.Helper()
	args := []string{"checkpoint", "--dir", dir, "--home", home, "--json"}
	if shared != "" {
		args = append(args, "--shared", shared)
	}
	if note != "" {
		args = append(args, "--note", note)
	}
	code, stdout, stderr := nodeCLI(t, args...)
	var result node.CheckpointResult
	if strings.TrimSpace(stdout) != "" {
		nodeParseJSON(t, stdout, &result, "node checkpoint")
	}
	return result, code, stderr
}

func nodeReleaseJSON(t *testing.T, dir, shared, reason string) (node.ReleaseResult, int, string) {
	t.Helper()
	args := []string{"release", "--dir", dir, "--json"}
	if shared != "" {
		args = append(args, "--shared", shared)
	}
	if reason != "" {
		args = append(args, "--reason", reason)
	}
	code, stdout, stderr := nodeCLI(t, args...)
	var result node.ReleaseResult
	if strings.TrimSpace(stdout) != "" {
		nodeParseJSON(t, stdout, &result, "node release")
	}
	return result, code, stderr
}

// newNodeCLIEnv creates two nodes in temp dirs: bravo (joiner) and alpha
// (founder, authorizing bravo with the given genesis lease TTL). Both are
// authorized; bravo has synced once.
func newNodeCLIEnv(t *testing.T, genesisTTL string) *nodeCLIEnv {
	t.Helper()
	t.Setenv("DSH_HOME", filepath.Join(t.TempDir(), "dsh-live"))
	root := t.TempDir()
	env := &nodeCLIEnv{
		t:      t,
		root:   root,
		shared: filepath.Join(root, "shared"),
		dirA:   filepath.Join(root, "node-alpha"),
		dirB:   filepath.Join(root, "node-bravo"),
		homeA:  filepath.Join(root, "home-alpha"),
		homeB:  filepath.Join(root, "home-bravo"),
	}
	env.bInit = nodeInitJSON(t, "--dir", env.dirB, "--name", "bravo", "--shared", env.shared)
	env.aInit = nodeInitJSON(t, "--dir", env.dirA, "--name", "alpha", "--shared", env.shared,
		"--line", "Linhome", "--authorize", env.bInit.Node.ID, "--ttl", genesisTTL,
		"--commitment", "copies are not one continuous experiencer")
	if _, code, stderr := nodeSyncJSON(t, env.dirB, ""); code != 0 {
		t.Fatalf("initial bravo sync: code=%d stderr=%q", code, stderr)
	}
	return env
}

func nodeWriteJournal(t *testing.T, home, sessionID string, events int) {
	t.Helper()
	dir := filepath.Join(home, "sessions", nodeTestProject, sessionID)
	testfixture.WriteZstdJournal(t, dir, journal.LogFilename, testfixture.HeaderLine(sessionID), testfixture.Events(events), 2, 2)
}

func nodeCopyTree(t *testing.T, source, target string) {
	t.Helper()
	err := filepath.Walk(source, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, relative)
		if info.IsDir() {
			return os.MkdirAll(destination, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, data, 0o600)
	})
	if err != nil {
		t.Fatalf("copy tree %s -> %s: %v", source, target, err)
	}
}

func nodeTreeHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	hashes := make(map[string]string)
	err := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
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
		hashes[filepath.ToSlash(relative)] = shaHex(data)
		return nil
	})
	if err != nil {
		t.Fatalf("hash tree %s: %v", root, err)
	}
	return hashes
}

func nodeSortedKeys(hashes map[string]string) []string {
	keys := make([]string, 0, len(hashes))
	for key := range hashes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func nodeAssertTreeUnchanged(t *testing.T, label string, before, after map[string]string) {
	t.Helper()
	beforeKeys := nodeSortedKeys(before)
	afterKeys := nodeSortedKeys(after)
	if strings.Join(beforeKeys, ",") != strings.Join(afterKeys, ",") {
		t.Fatalf("%s: file set changed\nafter=%v", label, afterKeys)
	}
	for _, key := range beforeKeys {
		if before[key] != after[key] {
			t.Fatalf("%s: %s changed", label, key)
		}
	}
}

func TestNodeCLIUsageAndHelp(t *testing.T) {
	code, stdout, _ := runCLI(t, "help")
	if code != 0 || !strings.Contains(stdout, "lin node <init|status|sync|claim|checkpoint|release|content|key>") {
		t.Fatalf("root usage missing node command: code=%d stdout=%q", code, stdout)
	}
	code, _, stderr := nodeCLI(t)
	if code != exitUsage || !strings.Contains(stderr, "lin node") {
		t.Fatalf("node without subcommand: code=%d stderr=%q", code, stderr)
	}
	code, stdout, _ = nodeCLI(t, "help")
	if code != 0 || !strings.Contains(stdout, "lin node — distributed-line prototype") {
		t.Fatalf("node help: code=%d stdout=%q", code, stdout)
	}
	for _, subcommand := range []string{"init", "status", "sync", "claim", "checkpoint", "release"} {
		code, stdout, _ = nodeCLI(t, subcommand, "--help")
		if code != 0 || !strings.Contains(stdout, "usage: lin node "+subcommand) {
			t.Fatalf("node %s --help: code=%d stdout=%q", subcommand, code, stdout)
		}
	}
	for _, group := range []string{"content", "key"} {
		code, stdout, _ = nodeCLI(t, group, "--help")
		if code != 0 || !strings.Contains(stdout, "lin node "+group+" —") {
			t.Fatalf("node %s --help: code=%d stdout=%q", group, code, stdout)
		}
	}
	code, _, stderr = nodeCLI(t, "bogus")
	if code != exitUsage || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("unknown subcommand: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = nodeCLI(t, "status", "--bogus", "x")
	if code != exitUsage || !strings.Contains(stderr, "unknown option") {
		t.Fatalf("unknown flag: code=%d stderr=%q", code, stderr)
	}
	for _, args := range [][]string{
		{"status"},
		{"status", "--dir"},
		{"sync"},
		{"claim"},
		{"checkpoint", "--dir", t.TempDir()},
		{"release"},
		{"init", "--dir", t.TempDir()},
		{"init", "--dir", t.TempDir(), "--name", "a"},
		{"init", "--dir", t.TempDir(), "--name", "a", "--shared", filepath.Join(t.TempDir(), "s"), "--ttl", "nonsense"},
	} {
		code, _, stderr = nodeCLI(t, args...)
		if code != exitUsage {
			t.Fatalf("node %v: code=%d, want usage (2); stderr=%q", args, code, stderr)
		}
	}
	code, _, stderr = nodeCLI(t, "status", "--dir", filepath.Join(t.TempDir(), "missing"), "--json")
	if code != exitVerification || !strings.Contains(stderr, "not initialized") {
		t.Fatalf("status on missing node: code=%d stderr=%q", code, stderr)
	}
}

func TestNodeCLITwoNodeReplicationAndFailover(t *testing.T) {
	env := newNodeCLIEnv(t, "300ms")
	nodeWriteJournal(t, env.homeA, "session-one", 3)
	nodeCopyTree(t, env.homeA, env.homeB)

	// Initial: alpha has the line, no lease, no checkpoint; bravo joined.
	statusA, code, stderr := nodeStatusJSON(t, env.dirA)
	if code != 0 || statusA.Health != "ok" || statusA.Line != env.aInit.Line || !statusA.Authorized {
		t.Fatalf("alpha initial status: code=%d stderr=%q status=%+v", code, stderr, statusA)
	}
	if statusA.Node.ID != env.aInit.Node.ID || statusA.Lease != nil || len(statusA.Heads) != 0 || statusA.Events != 1 {
		t.Fatalf("alpha initial status details: %+v", statusA)
	}
	statusB, code, stderr := nodeStatusJSON(t, env.dirB)
	if code != 0 || statusB.Health != "ok" || statusB.Line != env.aInit.Line || !statusB.Authorized || statusB.Events != 1 {
		t.Fatalf("bravo post-sync status: code=%d stderr=%q status=%+v", code, stderr, statusB)
	}

	// Alpha claims epoch 1 and seals the journal.
	claimA, code, stderr := nodeClaimJSON(t, env.dirA, "", "300ms")
	if code != 0 || !claimA.Claimed || claimA.Lease == nil || claimA.Lease.Epoch != 1 || claimA.Lease.Holder != env.aInit.Node.ID || !claimA.Lease.Active {
		t.Fatalf("alpha claim: code=%d stderr=%q result=%+v", code, stderr, claimA)
	}
	homeBefore := nodeTreeHashes(t, env.homeA)
	sealA, code, stderr := nodeCheckpointJSON(t, env.dirA, env.homeA, "", "first seal")
	if code != 0 || sealA.Event == "" || sealA.Checkpoint == nil || sealA.Checkpoint.Epoch != 1 || sealA.Checkpoint.Prev != "" {
		t.Fatalf("alpha checkpoint: code=%d stderr=%q result=%+v", code, stderr, sealA)
	}
	nodeAssertTreeUnchanged(t, "alpha journal home after checkpoint", homeBefore, nodeTreeHashes(t, env.homeA))
	if sealA.Checkpoint.JournalFiles != 1 || sealA.Checkpoint.JournalEvents != 3 || len(sealA.Checkpoint.JournalDigest) != 64 {
		t.Fatalf("alpha checkpoint journal = %+v", sealA.Checkpoint)
	}

	// Bravo replicates the lease and the signed checkpoint.
	syncB, code, stderr := nodeSyncJSON(t, env.dirB, "")
	if code != 0 || syncB.NewEvents != 2 || len(syncB.Pulled) != 1 || syncB.Status.Health != "ok" {
		t.Fatalf("bravo sync: code=%d stderr=%q result=%+v", code, stderr, syncB)
	}
	statusB, code, _ = nodeStatusJSON(t, env.dirB)
	if code != 0 || statusB.Lease == nil || statusB.Lease.Epoch != 1 || statusB.Lease.Holder != env.aInit.Node.ID {
		t.Fatalf("bravo status after sync: code=%d lease=%+v", code, statusB.Lease)
	}
	if statusB.Head == nil || statusB.Head.Event != sealA.Event || statusB.Head.JournalDigest != sealA.Checkpoint.JournalDigest {
		t.Fatalf("bravo head = %+v, want alpha's checkpoint", statusB.Head)
	}

	// Bravo cannot claim while alpha's lease is active.
	beforeB := nodeTreeHashes(t, env.dirB)
	refused, code, stderr := nodeClaimJSON(t, env.dirB, "", "5s")
	if code != exitRefusal || refused.Claimed || !strings.Contains(stderr, "active until") {
		t.Fatalf("bravo early claim: code=%d stderr=%q result=%+v", code, stderr, refused)
	}
	nodeAssertTreeUnchanged(t, "bravo node dir after refused claim", beforeB, nodeTreeHashes(t, env.dirB))

	// Simulate alpha being killed: no release; after the TTL, bravo takes epoch 2.
	time.Sleep(450 * time.Millisecond)
	claimB, code, stderr := nodeClaimJSON(t, env.dirB, "", "5s")
	if code != 0 || !claimB.Claimed || claimB.Lease == nil || claimB.Lease.Epoch != 2 || claimB.Lease.Holder != env.bInit.Node.ID || !claimB.Lease.Active {
		t.Fatalf("bravo failover claim: code=%d stderr=%q result=%+v", code, stderr, claimB)
	}
	statusB, code, _ = nodeStatusJSON(t, env.dirB)
	if code != 0 || statusB.Health != "ok" || len(statusB.Forks) != 0 || len(statusB.Faults) != 0 {
		t.Fatalf("bravo status after failover: code=%d health=%s forks=%+v faults=%+v", code, statusB.Health, statusB.Forks, statusB.Faults)
	}
	// Bravo seals the same journal state (its home is a byte copy), extending
	// alpha's checkpoint rather than forking.
	sealB, code, stderr := nodeCheckpointJSON(t, env.dirB, env.homeB, "", "second seal")
	if code != 0 || sealB.Checkpoint == nil || sealB.Checkpoint.Epoch != 2 || sealB.Checkpoint.Prev != sealA.Event {
		t.Fatalf("bravo checkpoint: code=%d stderr=%q result=%+v", code, stderr, sealB)
	}
	if sealB.Checkpoint.JournalDigest != sealA.Checkpoint.JournalDigest {
		t.Fatalf("same journal bytes produced different digests: %s vs %s", sealB.Checkpoint.JournalDigest, sealA.Checkpoint.JournalDigest)
	}

	// Alpha replicates bravo's claim and checkpoint without a fork.
	syncA, code, stderr := nodeSyncJSON(t, env.dirA, "")
	if code != 0 || syncA.Status.Health != "ok" || len(syncA.Status.Forks) != 0 || len(syncA.Status.Faults) != 0 || syncA.NewEvents != 2 {
		t.Fatalf("alpha sync after failover: code=%d stderr=%q result=%+v", code, stderr, syncA)
	}
	statusA, code, _ = nodeStatusJSON(t, env.dirA)
	if code != 0 || statusA.Health != "ok" || statusA.Lease == nil || statusA.Lease.Epoch != 2 || statusA.Lease.Holder != env.bInit.Node.ID {
		t.Fatalf("alpha status after failover: code=%d status=%+v", code, statusA)
	}
	if statusA.Head == nil || statusA.Head.Event != sealB.Event || statusA.Head.Prev != sealA.Event || statusA.Head.Epoch != 2 {
		t.Fatalf("alpha head = %+v, want bravo's checkpoint", statusA.Head)
	}
	statusB, code, _ = nodeStatusJSON(t, env.dirB)
	if code != 0 || statusB.Health != "ok" {
		t.Fatalf("bravo status after its checkpoint: code=%d status=%+v", code, statusB)
	}
	if statusA.Events != 5 || statusB.Events != 5 {
		t.Fatalf("event counts differ: alpha=%d bravo=%d, want 5", statusA.Events, statusB.Events)
	}
	if statusA.Line != statusB.Line || statusA.Head.Event != statusB.Head.Event {
		t.Fatal("nodes disagree on line or head")
	}

	// The old writer is fenced: claim refused while bravo holds the lease, and
	// checkpoint refused because alpha is not the active writer.
	fencedClaim, code, stderr := nodeClaimJSON(t, env.dirA, "", "5s")
	if code != exitRefusal || fencedClaim.Claimed || !strings.Contains(stderr, "held by") {
		t.Fatalf("alpha claim after failover: code=%d stderr=%q result=%+v", code, stderr, fencedClaim)
	}
	_, code, stderr = nodeCheckpointJSON(t, env.dirA, env.homeA, "", "stale write")
	if code != exitRefusal || !strings.Contains(stderr, "held by") {
		t.Fatalf("alpha stale checkpoint: code=%d stderr=%q", code, stderr)
	}

	// Repeated sync is idempotent and publishes nothing new to merge.
	syncAgain, code, stderr := nodeSyncJSON(t, env.dirB, "")
	if code != 0 || syncAgain.NewEvents != 0 || syncAgain.Status.Health != "ok" {
		t.Fatalf("idempotent sync: code=%d stderr=%q result=%+v", code, stderr, syncAgain)
	}

	// The private key never enters the shared transport.
	keyData, err := os.ReadFile(filepath.Join(env.dirA, node.NodeKeyFile))
	if err != nil {
		t.Fatalf("read node key: %v", err)
	}
	seedText := strings.TrimSpace(string(keyData))
	if seedText == "" {
		t.Fatal("node.key is empty")
	}
	if _, leaked := nodeTreeHashes(t, env.shared)[node.NodeKeyFile]; leaked {
		t.Fatal("node.key was copied into the shared directory")
	}
	leakErr := filepath.Walk(env.shared, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		if strings.Contains(filepath.Base(path), "node.key") {
			t.Errorf("node.key file present in shared transport: %s", path)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if strings.Contains(string(data), seedText) {
			t.Errorf("private seed leaked into shared file %s", path)
		}
		return nil
	})
	if leakErr != nil {
		t.Fatalf("walk shared transport: %v", leakErr)
	}
}

func TestNodeCLISeedFreshTransport(t *testing.T) {
	env := newNodeCLIEnv(t, "5s")
	nodeWriteJournal(t, env.homeA, "session-one", 3)
	if _, code, stderr := nodeClaimJSON(t, env.dirA, "", "5s"); code != 0 {
		t.Fatalf("alpha claim: code=%d stderr=%q", code, stderr)
	}
	seal, code, stderr := nodeCheckpointJSON(t, env.dirA, env.homeA, "", "seal")
	if code != 0 || seal.Checkpoint == nil {
		t.Fatalf("alpha checkpoint: code=%d stderr=%q", code, stderr)
	}
	if _, code, stderr := nodeSyncJSON(t, env.dirB, ""); code != 0 {
		t.Fatalf("bravo sync: code=%d stderr=%q", code, stderr)
	}

	// The original shared directory is lost. Alpha seeds a fresh transport from
	// its own log; bravo joins that transport with its local replica.
	fresh := filepath.Join(env.root, "fresh-shared")
	seeded, code, stderr := nodeSyncJSON(t, env.dirA, fresh)
	if code != 0 || seeded.Status.Health != "ok" || !seeded.Published || seeded.Status.Shared != fresh || seeded.Status.Events != 3 {
		t.Fatalf("alpha seed fresh transport: code=%d stderr=%q result=%+v", code, stderr, seeded)
	}
	if _, statErr := os.Stat(filepath.Join(fresh, node.SharedLogsDir, env.aInit.Node.ID+".ndjson")); statErr != nil {
		t.Fatalf("fresh transport missing alpha log: %v", statErr)
	}
	joined, code, stderr := nodeSyncJSON(t, env.dirB, fresh)
	if code != 0 || joined.Status.Health != "ok" || joined.Status.Shared != fresh || joined.Status.Events != 3 || joined.Status.Head == nil || joined.Status.Head.Event != seal.Event {
		t.Fatalf("bravo join fresh transport: code=%d stderr=%q result=%+v", code, stderr, joined)
	}
	// Subsequent commands remember the new transport.
	statusA, code, _ := nodeStatusJSON(t, env.dirA)
	if code != 0 || statusA.Shared != fresh || statusA.Health != "ok" {
		t.Fatalf("alpha status after reseed: code=%d status=%+v", code, statusA)
	}
	// Bravo holds a verified replica of alpha's log but has authored nothing of
	// its own; it can still seed a second fresh transport by mirroring that log.
	second := filepath.Join(env.root, "fresh-shared-bravo")
	seededByBravo, code, stderr := nodeSyncJSON(t, env.dirB, second)
	if code != 0 || seededByBravo.Status.Health != "ok" || len(seededByBravo.Mirrored) != 1 || seededByBravo.Mirrored[0] != env.aInit.Node.ID {
		t.Fatalf("bravo seed fresh transport: code=%d stderr=%q result=%+v", code, stderr, seededByBravo)
	}
	if _, statErr := os.Stat(filepath.Join(second, node.SharedLogsDir, env.aInit.Node.ID+".ndjson")); statErr != nil {
		t.Fatalf("bravo-seeded transport missing alpha log: %v", statErr)
	}
	if _, code, stderr := nodeSyncJSON(t, env.dirA, second); code != 0 {
		t.Fatalf("alpha sync from bravo-seeded transport: code=%d stderr=%q", code, stderr)
	}
	// A fresh transport with no genesis and no local line still fails cleanly.
	dirD := filepath.Join(env.root, "node-delta")
	nodeInitJSON(t, "--dir", dirD, "--name", "delta", "--shared", filepath.Join(env.root, "empty-shared"))
	if _, code, stderr := nodeSyncJSON(t, dirD, ""); code != exitVerification || !strings.Contains(stderr, "no genesis") {
		t.Fatalf("sync with no genesis anywhere: code=%d stderr=%q", code, stderr)
	}
}

func TestNodeCLIBootstrapFallback(t *testing.T) {
	env := newNodeCLIEnv(t, "800ms")
	// Bravo is not initial_active; before the grace period it cannot claim.
	early, code, stderr := nodeClaimJSON(t, env.dirB, "", "2s")
	if code != exitRefusal || early.Claimed || !strings.Contains(stderr, "reserved for initial_active") {
		t.Fatalf("bravo early epoch-1 claim: code=%d stderr=%q result=%+v", code, stderr, early)
	}
	// If the founder never claims, an authorized node may start the line after
	// the grace period; this removes a single point of failure at bootstrap.
	time.Sleep(950 * time.Millisecond)
	claim, code, stderr := nodeClaimJSON(t, env.dirB, "", "2s")
	if code != 0 || !claim.Claimed || claim.Lease == nil || claim.Lease.Epoch != 1 || claim.Lease.Holder != env.bInit.Node.ID {
		t.Fatalf("bravo fallback claim: code=%d stderr=%q result=%+v", code, stderr, claim)
	}
	nodeWriteJournal(t, env.homeB, "session-one", 2)
	seal, code, stderr := nodeCheckpointJSON(t, env.dirB, env.homeB, "", "fallback seal")
	if code != 0 || seal.Checkpoint == nil || seal.Checkpoint.Epoch != 1 {
		t.Fatalf("bravo fallback checkpoint: code=%d stderr=%q result=%+v", code, stderr, seal)
	}
	// Alpha now sees bravo's lease and cannot claim over it.
	syncA, code, stderr := nodeSyncJSON(t, env.dirA, "")
	if code != 0 || syncA.Status.Lease == nil || syncA.Status.Lease.Epoch != 1 || syncA.Status.Lease.Holder != env.bInit.Node.ID {
		t.Fatalf("alpha sync after fallback: code=%d stderr=%q result=%+v", code, stderr, syncA)
	}
	over, code, stderr := nodeClaimJSON(t, env.dirA, "", "2s")
	if code != exitRefusal || over.Claimed || !strings.Contains(stderr, "active until") {
		t.Fatalf("alpha claim over fallback lease: code=%d stderr=%q result=%+v", code, stderr, over)
	}
}

func TestNodeCLIForkDetectionOnSplitBrain(t *testing.T) {
	env := newNodeCLIEnv(t, "2s")
	nodeWriteJournal(t, env.homeA, "session-one", 3)
	nodeCopyTree(t, env.homeA, env.homeB)

	// Alpha claims epoch 1 and seals C1; bravo replicates C1.
	claimA, code, stderr := nodeClaimJSON(t, env.dirA, "", "1500ms")
	if code != 0 || !claimA.Claimed {
		t.Fatalf("alpha claim: code=%d stderr=%q", code, stderr)
	}
	seal1, code, stderr := nodeCheckpointJSON(t, env.dirA, env.homeA, "", "root")
	if code != 0 || seal1.Checkpoint == nil {
		t.Fatalf("alpha first checkpoint: code=%d stderr=%q", code, stderr)
	}
	if _, code, stderr := nodeSyncJSON(t, env.dirB, ""); code != 0 {
		t.Fatalf("bravo sync before partition: code=%d stderr=%q", code, stderr)
	}

	// Partition: both nodes get an independent copy of the shared transport at
	// the C1 state. Alpha keeps writing under epoch 1; bravo is behind on the
	// network and only sees its copy when the lease has expired.
	sharedA := filepath.Join(env.root, "shared-alpha")
	sharedB := filepath.Join(env.root, "shared-bravo")
	nodeCopyTree(t, env.shared, sharedA)
	nodeCopyTree(t, env.shared, sharedB)

	// Alpha writes C2 in-term, with a changed journal state.
	nodeWriteJournal(t, env.homeA, "session-alpha-extra", 4)
	seal2, code, stderr := nodeCheckpointJSON(t, env.dirA, env.homeA, sharedA, "alpha split write")
	if code != 0 || seal2.Checkpoint == nil || seal2.Checkpoint.Epoch != 1 || seal2.Checkpoint.Prev != seal1.Event {
		t.Fatalf("alpha split checkpoint: code=%d stderr=%q result=%+v", code, stderr, seal2)
	}
	if seal2.Checkpoint.JournalDigest == seal1.Checkpoint.JournalDigest {
		t.Fatal("alpha's changed journal did not change the digest")
	}

	// The active writer is killed / silent past its TTL; bravo takes epoch 2 in
	// its partition and writes C3, having never seen C2.
	time.Sleep(1650 * time.Millisecond)
	claimB, code, stderr := nodeClaimJSON(t, env.dirB, sharedB, "3s")
	if code != 0 || !claimB.Claimed || claimB.Lease == nil || claimB.Lease.Epoch != 2 {
		t.Fatalf("bravo split failover: code=%d stderr=%q result=%+v", code, stderr, claimB)
	}
	nodeWriteJournal(t, env.homeB, "session-bravo-extra", 5)
	seal3, code, stderr := nodeCheckpointJSON(t, env.dirB, env.homeB, sharedB, "bravo split write")
	if code != 0 || seal3.Checkpoint == nil || seal3.Checkpoint.Epoch != 2 || seal3.Checkpoint.Prev != seal1.Event {
		t.Fatalf("bravo split checkpoint: code=%d stderr=%q result=%+v", code, stderr, seal3)
	}

	// Heal the partition: alpha pulls bravo's log from bravo's transport and
	// publishes its own log there. The two writes are siblings of C1 -> fork.
	syncA, code, stderr := nodeSyncJSON(t, env.dirA, sharedB)
	if code != exitVerification || syncA.Status.Health != "forked" {
		t.Fatalf("alpha heal sync: code=%d stderr=%q result=%+v", code, stderr, syncA)
	}
	if len(syncA.Status.Forks) != 1 || syncA.Status.Forks[0].Kind != "checkpoint-lineage" {
		t.Fatalf("alpha forks = %+v", syncA.Status.Forks)
	}
	forkA := syncA.Status.Forks[0]
	wantEvents := []string{seal2.Event, seal3.Event}
	sort.Strings(wantEvents)
	if strings.Join(forkA.Events, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("fork events = %v, want %v", forkA.Events, wantEvents)
	}
	if forkA.Parent != seal1.Event || forkA.Preferred != seal3.Event {
		t.Fatalf("fork parent/preferred = %q/%q, want %q/%q", forkA.Parent, forkA.Preferred, seal1.Event, seal3.Event)
	}
	if len(forkA.Branches) != 2 {
		t.Fatalf("fork branches = %+v", forkA.Branches)
	}
	if !strings.Contains(syncA.Status.Forks[0].Detail, "preferred is a deterministic hint") {
		t.Fatalf("fork detail missing the no-truth caveat: %q", syncA.Status.Forks[0].Detail)
	}

	// Bravo syncs the healed transport: same fork, same deterministic ID.
	syncB, code, stderr := nodeSyncJSON(t, env.dirB, sharedB)
	if code != exitVerification || syncB.Status.Health != "forked" || len(syncB.Status.Forks) != 1 {
		t.Fatalf("bravo heal sync: code=%d stderr=%q result=%+v", code, stderr, syncB)
	}
	forkB := syncB.Status.Forks[0]
	if forkB.ID != forkA.ID {
		t.Fatalf("fork id differs between nodes: alpha=%s bravo=%s", forkA.ID, forkB.ID)
	}
	if len(syncB.Status.Heads) != 2 || syncB.Status.Head != nil {
		t.Fatalf("bravo heads = %+v, head = %+v; want two heads and no unique head", syncB.Status.Heads, syncB.Status.Head)
	}

	// Both nodes report the fork on status (exit 3) and preserve both branches.
	for _, dir := range []string{env.dirA, env.dirB} {
		status, code, stderr := nodeStatusJSON(t, dir)
		if code != exitVerification || status.Health != "forked" || len(status.Forks) != 1 || status.Forks[0].ID != forkA.ID || len(status.Heads) != 2 {
			t.Fatalf("status %s: code=%d stderr=%q status=%+v", dir, code, stderr, status)
		}
		heads := map[string]bool{}
		for _, head := range status.Heads {
			heads[head.Event] = true
		}
		if !heads[seal2.Event] || !heads[seal3.Event] {
			t.Fatalf("status %s heads = %v, want both %s and %s preserved", dir, heads, seal2.Event, seal3.Event)
		}
	}

	// A fork blocks further writes until a human/owner resolves it; syncing
	// again does not make it disappear.
	for _, testCase := range []struct {
		name string
		args []string
		code int
	}{
		{"claim", []string{"claim", "--dir", env.dirA, "--shared", sharedB, "--ttl", "3s", "--json"}, exitVerification},
		{"checkpoint", []string{"checkpoint", "--dir", env.dirA, "--shared", sharedB, "--home", env.homeA, "--json"}, exitVerification},
		{"sync", []string{"sync", "--dir", env.dirA, "--shared", sharedB, "--json"}, exitVerification},
	} {
		code, stdout, stderr := nodeCLI(t, testCase.args...)
		if code != testCase.code {
			t.Fatalf("%s on forked line: code=%d, want %d; stderr=%q stdout=%q", testCase.name, code, testCase.code, stderr, stdout)
		}
		if !strings.Contains(stderr, "fork") && !strings.Contains(stdout, "forked") {
			t.Fatalf("%s on forked line did not mention the fork: stderr=%q stdout=%q", testCase.name, stderr, stdout)
		}
	}

	// Fork evidence is preserved in both author logs in the shared transport.
	sharedLogs := nodeTreeHashes(t, filepath.Join(sharedB, node.SharedLogsDir))
	foundAlpha, foundBravo := "", ""
	for name, hash := range sharedLogs {
		switch {
		case strings.Contains(name, env.aInit.Node.ID):
			foundAlpha = hash
		case strings.Contains(name, env.bInit.Node.ID):
			foundBravo = hash
		}
	}
	if foundAlpha == "" || foundBravo == "" {
		t.Fatalf("healed shared logs missing an author: %v", sharedLogs)
	}
}

func TestNodeCLILeaseFork(t *testing.T) {
	env := newNodeCLIEnv(t, "2s")
	claimA, code, stderr := nodeClaimJSON(t, env.dirA, "", "500ms")
	if code != 0 || !claimA.Claimed {
		t.Fatalf("alpha claim: code=%d stderr=%q", code, stderr)
	}
	if _, code, stderr := nodeSyncJSON(t, env.dirB, ""); code != 0 {
		t.Fatalf("bravo sync: code=%d stderr=%q", code, stderr)
	}
	sharedA := filepath.Join(env.root, "shared-alpha")
	sharedB := filepath.Join(env.root, "shared-bravo")
	nodeCopyTree(t, env.shared, sharedA)
	nodeCopyTree(t, env.shared, sharedB)

	// Lease expires during the partition; both nodes independently claim epoch 2.
	time.Sleep(700 * time.Millisecond)
	claimA2, code, stderr := nodeClaimJSON(t, env.dirA, sharedA, "3s")
	if code != 0 || !claimA2.Claimed || claimA2.Lease == nil || claimA2.Lease.Epoch != 2 {
		t.Fatalf("alpha epoch 2: code=%d stderr=%q result=%+v", code, stderr, claimA2)
	}
	claimB2, code, stderr := nodeClaimJSON(t, env.dirB, sharedB, "3s")
	if code != 0 || !claimB2.Claimed || claimB2.Lease == nil || claimB2.Lease.Epoch != 2 {
		t.Fatalf("bravo epoch 2: code=%d stderr=%q result=%+v", code, stderr, claimB2)
	}

	syncA, code, stderr := nodeSyncJSON(t, env.dirA, sharedB)
	if code != exitVerification || syncA.Status.Health != "forked" || len(syncA.Status.Forks) != 1 {
		t.Fatalf("alpha heal: code=%d stderr=%q result=%+v", code, stderr, syncA)
	}
	fork := syncA.Status.Forks[0]
	if fork.Kind != "lease" || fork.Epoch != 2 || len(fork.Events) != 2 || fork.Preferred != "" {
		t.Fatalf("lease fork = %+v", fork)
	}
	if syncA.Status.Lease != nil {
		t.Fatalf("lease fork left a canonical lease: %+v", syncA.Status.Lease)
	}
	wantEvents := sortedCopyStrings([]string{claimA2.Event, claimB2.Event})
	if strings.Join(fork.Events, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("fork events = %v, want %v", fork.Events, wantEvents)
	}
	if !strings.Contains(fork.Detail, "no automatic winner") {
		t.Fatalf("lease fork detail = %q", fork.Detail)
	}
	syncB, code, stderr := nodeSyncJSON(t, env.dirB, sharedB)
	if code != exitVerification || len(syncB.Status.Forks) != 1 || syncB.Status.Forks[0].ID != fork.ID {
		t.Fatalf("bravo heal: code=%d stderr=%q result=%+v", code, stderr, syncB)
	}
	for _, dir := range []string{env.dirA, env.dirB} {
		status, code, _ := nodeStatusJSON(t, dir)
		if code != exitVerification || status.Health != "forked" || status.Lease != nil || len(status.Forks) != 1 || status.Forks[0].ID != fork.ID {
			t.Fatalf("status %s: code=%d status=%+v", dir, code, status)
		}
	}
}

func sortedCopyStrings(values []string) []string {
	copied := append([]string(nil), values...)
	sort.Strings(copied)
	return copied
}

func TestNodeCLIReleaseEnablesImmediateHandover(t *testing.T) {
	env := newNodeCLIEnv(t, "10s")
	nodeWriteJournal(t, env.homeA, "session-one", 2)
	claimA, code, stderr := nodeClaimJSON(t, env.dirA, "", "10s")
	if code != 0 || !claimA.Claimed {
		t.Fatalf("alpha claim: code=%d stderr=%q", code, stderr)
	}
	// Bravo cannot claim yet.
	if _, code, stderr := nodeClaimJSON(t, env.dirB, "", "10s"); code != exitRefusal || !strings.Contains(stderr, "active until") {
		t.Fatalf("bravo claim before release: code=%d stderr=%q", code, stderr)
	}
	// Bravo cannot release someone else's lease.
	if _, code, stderr := nodeReleaseJSON(t, env.dirB, "", "not mine"); code != exitRefusal || !strings.Contains(stderr, "only the holder") {
		t.Fatalf("bravo release of alpha's lease: code=%d stderr=%q", code, stderr)
	}
	// Alpha releases; bravo takes epoch 2 immediately without waiting for the TTL.
	release, code, stderr := nodeReleaseJSON(t, env.dirA, "", "planned handover")
	if code != 0 || release.Event == "" || release.Lease == nil || !release.Lease.Released {
		t.Fatalf("alpha release: code=%d stderr=%q result=%+v", code, stderr, release)
	}
	claimB, code, stderr := nodeClaimJSON(t, env.dirB, "", "10s")
	if code != 0 || !claimB.Claimed || claimB.Lease == nil || claimB.Lease.Epoch != 2 || claimB.Lease.Holder != env.bInit.Node.ID {
		t.Fatalf("bravo handover: code=%d stderr=%q result=%+v", code, stderr, claimB)
	}
	// Alpha's released lease cannot be claimed again by alpha; it syncs and sees bravo.
	if _, code, _ := nodeClaimJSON(t, env.dirA, "", "10s"); code != exitRefusal {
		t.Fatalf("alpha claim after handover: code=%d, want refusal", code)
	}
	syncA, code, stderr := nodeSyncJSON(t, env.dirA, "")
	if code != 0 || syncA.Status.Health != "ok" || syncA.Status.Lease == nil || syncA.Status.Lease.Epoch != 2 || syncA.Status.Lease.Holder != env.bInit.Node.ID {
		t.Fatalf("alpha sync after handover: code=%d stderr=%q result=%+v", code, stderr, syncA)
	}
	statusA, code, _ := nodeStatusJSON(t, env.dirA)
	if code != 0 || statusA.Events != 4 || len(statusA.Forks) != 0 || len(statusA.Faults) != 0 {
		t.Fatalf("alpha status after handover: code=%d status=%+v", code, statusA)
	}
}

func TestNodeCLISafetyAndDataErrors(t *testing.T) {
	t.Run("init refuses non-empty dir, overlap and live fences", func(t *testing.T) {
		t.Setenv("DSH_HOME", filepath.Join(t.TempDir(), "live-fence"))
		root := t.TempDir()
		nonEmpty := filepath.Join(root, "not-empty")
		if err := os.MkdirAll(nonEmpty, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(nonEmpty, "keep.txt"), []byte("keep"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		code, _, stderr := nodeCLI(t, "init", "--dir", nonEmpty, "--name", "x", "--shared", filepath.Join(root, "s"), "--line", "L", "--json")
		if code != exitRefusal || !strings.Contains(stderr, "not empty") {
			t.Fatalf("non-empty node dir: code=%d stderr=%q", code, stderr)
		}
		if _, err := os.Stat(filepath.Join(nonEmpty, "keep.txt")); err != nil {
			t.Fatal("refused init deleted existing content")
		}

		overlapDir := filepath.Join(root, "overlap")
		code, _, stderr = nodeCLI(t, "init", "--dir", overlapDir, "--name", "x", "--shared", filepath.Join(overlapDir, "shared"), "--line", "L", "--json")
		if code != exitRefusal || !strings.Contains(stderr, "must not overlap") {
			t.Fatalf("overlapping node/shared dirs: code=%d stderr=%q", code, stderr)
		}
		if _, err := os.Stat(overlapDir); !os.IsNotExist(err) {
			t.Fatalf("refused overlapping init created the node dir: %v", err)
		}

		live := os.Getenv("DSH_HOME")
		code, _, stderr = nodeCLI(t, "init", "--dir", filepath.Join(live, "node-a"), "--name", "x", "--shared", filepath.Join(root, "safe-shared"), "--line", "L", "--json")
		if code != exitRefusal || !strings.Contains(stderr, "live home") {
			t.Fatalf("node dir under live fence: code=%d stderr=%q", code, stderr)
		}
		code, _, stderr = nodeCLI(t, "init", "--dir", filepath.Join(root, "safe-node"), "--name", "x", "--shared", filepath.Join(live, "shared"), "--line", "L", "--json")
		if code != exitRefusal || !strings.Contains(stderr, "live home") {
			t.Fatalf("shared dir under live fence: code=%d stderr=%q", code, stderr)
		}

		// Founder-only flags without --line are a usage error.
		code, _, stderr = nodeCLI(t, "init", "--dir", filepath.Join(root, "j"), "--name", "j", "--shared", filepath.Join(root, "s2"), "--ttl", "5s", "--json")
		if code != exitUsage || !strings.Contains(stderr, "require --line") {
			t.Fatalf("joiner with founder flags: code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("authorization and shared-line rules", func(t *testing.T) {
		env := newNodeCLIEnv(t, "5s")
		// Unauthorized joiner: sync is refused, nothing is written locally.
		dirC := filepath.Join(env.root, "node-charlie")
		nodeInitJSON(t, "--dir", dirC, "--name", "charlie", "--shared", env.shared)
		_, code, stderr := nodeSyncJSON(t, dirC, "")
		if code != exitRefusal || !strings.Contains(stderr, "not authorized") {
			t.Fatalf("unauthorized sync: code=%d stderr=%q", code, stderr)
		}
		statusC, code, _ := nodeStatusJSON(t, dirC)
		if code != 0 || statusC.Health != "uninitialized" || statusC.Line != "" {
			t.Fatalf("unauthorized node status: code=%d status=%+v", code, statusC)
		}
		if _, err := os.Stat(filepath.Join(dirC, node.ReplicaDir)); !os.IsNotExist(err) {
			t.Fatal("refused sync wrote replicas for an unauthorized node")
		}
		// Unknown authorize target is a usage error.
		code, _, stderr = nodeCLI(t, "init", "--dir", filepath.Join(env.root, "node-delta"), "--name", "delta", "--shared", env.shared, "--line", "Other", "--authorize", "node-00000000000000000000000000000000", "--json")
		if code != exitUsage || !strings.Contains(stderr, "authorize target") {
			t.Fatalf("unknown authorize target: code=%d stderr=%q", code, stderr)
		}
		// Founding a second line into a shared directory with logs is refused.
		code, _, stderr = nodeCLI(t, "init", "--dir", filepath.Join(env.root, "node-delta"), "--name", "delta", "--shared", env.shared, "--line", "Other", "--json")
		if code != exitRefusal || !strings.Contains(stderr, "already holds event logs") {
			t.Fatalf("second line in one shared dir: code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("checkpoint refuses missing home, empty home and torn journal", func(t *testing.T) {
		env := newNodeCLIEnv(t, "5s")
		if _, code, stderr := nodeClaimJSON(t, env.dirA, "", "5s"); code != 0 {
			t.Fatalf("claim: code=%d stderr=%q", code, stderr)
		}
		_, code, stderr := nodeCheckpointJSON(t, env.dirA, filepath.Join(env.root, "missing-home"), "", "")
		if code != exitVerification || !strings.Contains(stderr, "does not exist") {
			t.Fatalf("checkpoint missing home: code=%d stderr=%q", code, stderr)
		}
		emptyHome := filepath.Join(env.root, "empty-home")
		if err := os.MkdirAll(emptyHome, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		_, code, stderr = nodeCheckpointJSON(t, env.dirA, emptyHome, "", "")
		if code != exitVerification || !strings.Contains(stderr, "no sessions") {
			t.Fatalf("checkpoint empty home: code=%d stderr=%q", code, stderr)
		}
		home := filepath.Join(env.root, "torn-home")
		nodeWriteJournal(t, home, "session-torn", 4)
		path := filepath.Join(home, "sessions", nodeTestProject, "session-torn", journal.LogFilename)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read journal: %v", err)
		}
		if err := os.WriteFile(path, data[:len(data)-5], 0o644); err != nil {
			t.Fatalf("truncate journal: %v", err)
		}
		before := nodeTreeHashes(t, home)
		_, code, stderr = nodeCheckpointJSON(t, env.dirA, home, "", "")
		if code != exitVerification {
			t.Fatalf("checkpoint torn home: code=%d stderr=%q", code, stderr)
		}
		nodeAssertTreeUnchanged(t, "torn home after failed checkpoint", before, nodeTreeHashes(t, home))
		// The line is still healthy after a refused checkpoint; no event was appended.
		status, code, _ := nodeStatusJSON(t, env.dirA)
		if code != 0 || status.Health != "ok" || status.Events != 2 || status.Lease == nil || status.Lease.Epoch != 1 {
			t.Fatalf("status after refused checkpoint: code=%d status=%+v", code, status)
		}
	})

	t.Run("tampered shared log is rejected and rollback does not erase local replicas", func(t *testing.T) {
		env := newNodeCLIEnv(t, "5s")
		nodeWriteJournal(t, env.homeA, "session-one", 3)
		if _, code, stderr := nodeClaimJSON(t, env.dirA, "", "5s"); code != 0 {
			t.Fatalf("claim: code=%d stderr=%q", code, stderr)
		}
		seal, code, stderr := nodeCheckpointJSON(t, env.dirA, env.homeA, "", "seal")
		if code != 0 || seal.Checkpoint == nil {
			t.Fatalf("checkpoint: code=%d stderr=%q", code, stderr)
		}
		if _, code, stderr := nodeSyncJSON(t, env.dirB, ""); code != 0 {
			t.Fatalf("bravo sync: code=%d stderr=%q", code, stderr)
		}
		sharedLog := filepath.Join(env.shared, node.SharedLogsDir, env.aInit.Node.ID+".ndjson")
		original, err := os.ReadFile(sharedLog)
		if err != nil {
			t.Fatalf("read shared log: %v", err)
		}

		// Tamper with the signed content: the signature no longer matches.
		tampered := []byte(strings.Replace(string(original), `"ttl_ms":5000`, `"ttl_ms":5001`, 1))
		if string(tampered) == string(original) {
			t.Fatal("tamper replacement did not match")
		}
		if err := os.WriteFile(sharedLog, tampered, 0o644); err != nil {
			t.Fatalf("write tampered log: %v", err)
		}
		before := nodeTreeHashes(t, env.dirB)
		_, code, stderr = nodeSyncJSON(t, env.dirB, "")
		if code != exitVerification || (!strings.Contains(stderr, "signature") && !strings.Contains(stderr, "id mismatch")) {
			t.Fatalf("sync of tampered log: code=%d stderr=%q", code, stderr)
		}
		nodeAssertTreeUnchanged(t, "bravo node dir after rejected tampered sync", before, nodeTreeHashes(t, env.dirB))
		statusB, code, _ := nodeStatusJSON(t, env.dirB)
		if code != 0 || statusB.Health != "ok" || statusB.Events != 3 || statusB.Head == nil || statusB.Head.Event != seal.Event {
			t.Fatalf("bravo status after tampered sync: code=%d status=%+v", code, statusB)
		}

		// Rollback: restore a truncated prefix of the shared log. Bravo keeps its
		// longer local replica and reports the peer as behind, without losing data.
		lines := strings.Split(strings.TrimSuffix(string(original), "\n"), "\n")
		if len(lines) != 3 {
			t.Fatalf("expected 3 events in shared log, got %d", len(lines))
		}
		if err := os.WriteFile(sharedLog, []byte(strings.Join(lines[:2], "\n")+"\n"), 0o644); err != nil {
			t.Fatalf("write truncated log: %v", err)
		}
		rollback, code, stderr := nodeSyncJSON(t, env.dirB, "")
		if code != 0 || len(rollback.PeerBehind) != 1 || rollback.PeerBehind[0] != env.aInit.Node.ID {
			t.Fatalf("rollback sync: code=%d stderr=%q result=%+v", code, stderr, rollback)
		}
		if len(rollback.Mirrored) != 1 || rollback.Mirrored[0] != env.aInit.Node.ID {
			t.Fatalf("rollback sync did not repair the transport from the local replica: %+v", rollback)
		}
		// The transport copy is repaired from bravo's verified replica.
		repaired, err := os.ReadFile(sharedLog)
		if err != nil {
			t.Fatalf("read repaired shared log: %v", err)
		}
		if got := len(strings.Split(strings.TrimSuffix(string(repaired), "\n"), "\n")); got != 3 {
			t.Fatalf("repaired shared log has %d events, want 3", got)
		}
		statusB, code, _ = nodeStatusJSON(t, env.dirB)
		if code != 0 || statusB.Events != 3 || statusB.Head == nil || statusB.Head.Event != seal.Event {
			t.Fatalf("bravo lost events after peer rollback: code=%d status=%+v", code, statusB)
		}
	})
}
