package node

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// testOpsEnv creates two nodes and a shared directory at a fixed clock. The
// caller drives Init/Sync/Claim/Checkpoint with explicit Now values, so lease
// boundaries are exercised without sleeping.
func testOpsEnv(t *testing.T, now int64, genesisTTL time.Duration) (root, shared, dirA, dirB, homeA string) {
	t.Helper()
	t.Setenv("DSH_HOME", filepath.Join(t.TempDir(), "dsh-live"))
	root = t.TempDir()
	shared = filepath.Join(root, "shared")
	dirA = filepath.Join(root, "node-alpha")
	dirB = filepath.Join(root, "node-bravo")
	homeA = filepath.Join(root, "home-alpha")

	bravo, err := Init(InitOptions{Dir: dirB, Name: "bravo", Shared: shared, Now: time.UnixMilli(now)})
	if err != nil {
		t.Fatalf("init bravo: %v", err)
	}
	if _, err := Init(InitOptions{Dir: dirA, Name: "alpha", Shared: shared, LineName: "Linhome", Authorize: []string{bravo.Node.ID}, TTL: genesisTTL, Now: time.UnixMilli(now), Commitments: []string{"test commitment"}}); err != nil {
		t.Fatalf("init alpha: %v", err)
	}
	if _, err := Sync(SyncOptions{Dir: dirB, Now: time.UnixMilli(now + 10)}); err != nil {
		t.Fatalf("initial sync bravo: %v", err)
	}
	return root, shared, dirA, dirB, homeA
}

func TestOpsFixedClockFailoverAndBoundaries(t *testing.T) {
	const t0 int64 = 1_800_000_000_000
	_, _, dirA, dirB, homeA := testOpsEnv(t, t0, 10*time.Second)
	writeFixtureJournal(t, homeA, "session-one", 3)

	// Alpha claims at t0+1000 with a 1s TTL -> expires at t0+2000.
	claimA, err := Claim(ClaimOptions{Dir: dirA, TTL: time.Second, Now: time.UnixMilli(t0 + 1000)})
	if err != nil {
		t.Fatalf("claim alpha: %v", err)
	}
	if !claimA.Claimed || claimA.Lease == nil || claimA.Lease.Epoch != 1 || claimA.Lease.ExpiresAt != t0+2000 {
		t.Fatalf("claim alpha = %+v", claimA)
	}
	sealA, err := Checkpoint(CheckpointOptions{Dir: dirA, Home: homeA, Note: "seal one", Now: time.UnixMilli(t0 + 1500)})
	if err != nil {
		t.Fatalf("checkpoint alpha: %v", err)
	}
	if sealA.Checkpoint.Epoch != 1 || sealA.Checkpoint.Prev != "" {
		t.Fatalf("checkpoint alpha = %+v", sealA.Checkpoint)
	}

	// Bravo at t0+1999: still inside alpha's lease -> refusal.
	if _, err := Claim(ClaimOptions{Dir: dirB, TTL: time.Second, Now: time.UnixMilli(t0 + 1999)}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("claim bravo inside lease: err=%v, want refusal", err)
	}
	// Bravo at exactly expiry t0+2000: takeover is allowed.
	claimB, err := Claim(ClaimOptions{Dir: dirB, TTL: time.Second, Now: time.UnixMilli(t0 + 2000)})
	if err != nil {
		t.Fatalf("claim bravo at expiry: %v", err)
	}
	if !claimB.Claimed || claimB.Lease == nil || claimB.Lease.Epoch != 2 || claimB.Lease.Holder != claimB.Status.Node.ID {
		t.Fatalf("claim bravo = %+v", claimB)
	}
	// Bravo checkpoints one millisecond before its own expiry (t0+2999), then
	// a checkpoint at t0+3000 (exactly expiry) is refused.
	sealB, err := Checkpoint(CheckpointOptions{Dir: dirB, Home: homeA, Note: "seal two", Now: time.UnixMilli(t0 + 2999)})
	if err != nil {
		t.Fatalf("checkpoint bravo: %v", err)
	}
	if sealB.Checkpoint.Prev != sealA.Event || sealB.Checkpoint.Epoch != 2 {
		t.Fatalf("checkpoint bravo = %+v", sealB.Checkpoint)
	}
	if _, err := Checkpoint(CheckpointOptions{Dir: dirB, Home: homeA, Now: time.UnixMilli(t0 + 3000)}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("checkpoint bravo at expiry: err=%v, want refusal", err)
	}

	// Alpha syncs and sees bravo's epoch 2 and checkpoint; no fork or fault.
	synced, err := Sync(SyncOptions{Dir: dirA, Now: time.UnixMilli(t0 + 3100)})
	if err != nil {
		t.Fatalf("sync alpha: %v", err)
	}
	if synced.Status.Health != "ok" || synced.Status.Lease == nil || synced.Status.Lease.Epoch != 2 || synced.Status.Head == nil || synced.Status.Head.Event != sealB.Event {
		t.Fatalf("alpha sync status = %+v", synced.Status)
	}
	// Alpha's old lease can no longer write: it is not the holder.
	if _, err := Checkpoint(CheckpointOptions{Dir: dirA, Home: homeA, Now: time.UnixMilli(t0 + 3200)}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("alpha stale checkpoint: err=%v, want refusal", err)
	}
	// Status at t0+3100 is read-only and agrees with the synced result.
	before := snapshotTree(t, dirA)
	status, err := StatusOf(StatusOptions{Dir: dirA, Now: time.UnixMilli(t0 + 3100)})
	if err != nil {
		t.Fatalf("status alpha: %v", err)
	}
	after := snapshotTree(t, dirA)
	if len(before) != len(after) {
		t.Fatal("status changed the node directory")
	}
	for path, hash := range before {
		if after[path] != hash {
			t.Fatalf("status changed %s", path)
		}
	}
	if status.Health != "ok" || status.Events != 5 || status.Head == nil || status.Head.Event != sealB.Event {
		t.Fatalf("status alpha = %+v", status)
	}
}

func TestOpsFixedClockRelease(t *testing.T) {
	const t0 int64 = 1_800_000_000_000
	_, _, dirA, dirB, _ := testOpsEnv(t, t0, 10*time.Second)
	if _, err := Claim(ClaimOptions{Dir: dirA, TTL: 10 * time.Second, Now: time.UnixMilli(t0 + 1000)}); err != nil {
		t.Fatalf("claim alpha: %v", err)
	}
	if _, err := Release(ReleaseOptions{Dir: dirA, Reason: "planned", Now: time.UnixMilli(t0 + 1200)}); err != nil {
		t.Fatalf("release alpha: %v", err)
	}
	// Bravo can claim immediately after the release, well before the 10s TTL.
	claimB, err := Claim(ClaimOptions{Dir: dirB, TTL: 10 * time.Second, Now: time.UnixMilli(t0 + 1300)})
	if err != nil {
		t.Fatalf("claim bravo after release: %v", err)
	}
	if !claimB.Claimed || claimB.Lease == nil || claimB.Lease.Epoch != 2 {
		t.Fatalf("claim bravo = %+v", claimB)
	}
	// Releasing when there is no lease of one's own is refused.
	if _, err := Release(ReleaseOptions{Dir: dirA, Now: time.UnixMilli(t0 + 1400)}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("alpha release after losing lease: err=%v, want refusal", err)
	}
}

func TestOpsBootstrapFallbackFixedClock(t *testing.T) {
	const t0 int64 = 1_800_000_000_000
	_, _, dirA, dirB, _ := testOpsEnv(t, t0, 500*time.Millisecond)
	// Before grace: bravo cannot claim.
	if _, err := Claim(ClaimOptions{Dir: dirB, TTL: time.Second, Now: time.UnixMilli(t0 + 499)}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("bravo claim before grace: err=%v, want refusal", err)
	}
	// At grace: bravo may start the line without alpha.
	claim, err := Claim(ClaimOptions{Dir: dirB, TTL: time.Second, Now: time.UnixMilli(t0 + 500)})
	if err != nil {
		t.Fatalf("bravo claim at grace: %v", err)
	}
	if !claim.Claimed || claim.Lease == nil || claim.Lease.Epoch != 1 || claim.Lease.Holder != claim.Status.Node.ID {
		t.Fatalf("bravo fallback claim = %+v", claim)
	}
	// Alpha (initial_active) can no longer claim epoch 1: it would be a fork.
	if _, err := Claim(ClaimOptions{Dir: dirA, TTL: time.Second, Now: time.UnixMilli(t0 + 600)}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("alpha claim over bravo's epoch 1: err=%v, want refusal", err)
	}
}

func TestMergeAuthorEvents(t *testing.T) {
	event := func(id string) *Event { return &Event{ID: id} }
	local := []*Event{event("a"), event("b")}
	sharedLonger := []*Event{event("a"), event("b"), event("c")}
	merged, pulled, behind, err := mergeAuthorEvents("node-x", local, sharedLonger)
	if err != nil || pulled != 1 || behind || len(merged) != 3 {
		t.Fatalf("adopt longer shared: merged=%d pulled=%d behind=%t err=%v", len(merged), pulled, behind, err)
	}
	merged, pulled, behind, err = mergeAuthorEvents("node-x", local, []*Event{event("a")})
	if err != nil || pulled != 0 || !behind || len(merged) != 2 {
		t.Fatalf("keep longer local: merged=%d pulled=%d behind=%t err=%v", len(merged), pulled, behind, err)
	}
	merged, pulled, behind, err = mergeAuthorEvents("node-x", nil, sharedLonger)
	if err != nil || pulled != 3 || behind || len(merged) != 3 {
		t.Fatalf("adopt into empty local: merged=%d pulled=%d behind=%t err=%v", len(merged), pulled, behind, err)
	}
	merged, pulled, behind, err = mergeAuthorEvents("node-x", local, local)
	if err != nil || pulled != 0 || behind || len(merged) != 2 {
		t.Fatalf("equal logs: merged=%d pulled=%d behind=%t err=%v", len(merged), pulled, behind, err)
	}
	divergent := []*Event{event("a"), event("z")}
	if _, _, _, err := mergeAuthorEvents("node-x", local, divergent); err == nil || !journal.IsData(err) || !strings.Contains(err.Error(), "equivocation") {
		t.Fatalf("divergent logs: err=%v, want data equivocation", err)
	}
}
