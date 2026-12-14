package node

import (
	"crypto/ed25519"
	"strings"
	"testing"
)

const testT0 int64 = 1_700_000_000_000

type testNode struct {
	name string
	id   string
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

func newTestNode(t *testing.T, name string) testNode {
	t.Helper()
	public, private := testKey(t)
	return testNode{name: name, id: NodeID(public), pub: public, priv: private}
}

type testLine struct {
	nodes map[string]testNode
	logs  map[string][]*Event
	def   *LineDef
}

func newTestLine(t *testing.T, now, ttlMs, graceMs int64, names ...string) *testLine {
	t.Helper()
	line := &testLine{nodes: make(map[string]testNode, len(names)), logs: make(map[string][]*Event, len(names))}
	records := make([]NodeRecord, 0, len(names))
	for _, name := range names {
		node := newTestNode(t, name)
		line.nodes[name] = node
		records = append(records, NodeRecord{ID: node.id, Name: node.name, PublicKey: PublicKeyText(node.pub)})
	}
	body := GenesisBody{
		Name:          "test-line",
		FoundedAt:     now,
		Nodes:         records,
		InitialActive: records[0].ID,
		Policy:        Policy{LeaseTTLMs: ttlMs, InitialGraceMs: graceMs},
		Commitments:   []string{"copies are not one continuous experiencer"},
	}
	lineID, err := LineID(body)
	if err != nil {
		t.Fatalf("line id: %v", err)
	}
	founder := line.nodes[names[0]]
	genesis, err := NewSignedEvent(founder.priv, lineID, founder.id, 1, "", KindGenesis, now, body)
	if err != nil {
		t.Fatalf("sign genesis: %v", err)
	}
	line.logs[founder.id] = []*Event{genesis}
	def, err := DiscoverLine(line.logs)
	if err != nil {
		t.Fatalf("discover line: %v", err)
	}
	if err := VerifyLogs(def, line.logs); err != nil {
		t.Fatalf("verify line: %v", err)
	}
	line.def = def
	return line
}

func (line *testLine) add(t *testing.T, name, kind string, ts int64, body any) *Event {
	t.Helper()
	node, known := line.nodes[name]
	if !known {
		t.Fatalf("unknown test node %q", name)
	}
	log := line.logs[node.id]
	seq := int64(len(log)) + 1
	prev := ""
	if len(log) > 0 {
		prev = log[len(log)-1].ID
	}
	event, err := NewSignedEvent(node.priv, line.def.ID, node.id, seq, prev, kind, ts, body)
	if err != nil {
		t.Fatalf("sign %s for %s: %v", kind, name, err)
	}
	line.logs[node.id] = append(log, event)
	return event
}

func (line *testLine) state(t *testing.T, now int64) *State {
	t.Helper()
	if err := VerifyLogs(line.def, line.logs); err != nil {
		t.Fatalf("verify logs: %v", err)
	}
	return BuildState(line.def, line.logs, now)
}

func claimAt(ts, ttlMs, epoch int64, prev string) LeaseClaimBody {
	return LeaseClaimBody{Epoch: epoch, PrevLease: prev, TTLMs: ttlMs, ExpiresAt: ts + ttlMs}
}

func testSnapshot(t *testing.T, seed string) JournalSnapshot {
	t.Helper()
	file := JournalFile{
		Path:                "--D-Projects-test--/session-" + seed + "/session.v4.jsonl.zstd",
		Bytes:               int64(100 + len(seed)),
		Sha256:              sha256Hex([]byte("container-" + seed)),
		Events:              int64(3 + len(seed)),
		LastSeq:             int64(2 + len(seed)),
		EventSequenceSha256: sha256Hex([]byte("events-" + seed)),
	}
	snapshot := JournalSnapshot{Files: []JournalFile{file}, FileCount: 1, TotalBytes: file.Bytes, TotalEvents: file.Events}
	digest, err := journalSnapshotDigest(snapshot.Files)
	if err != nil {
		t.Fatalf("snapshot digest: %v", err)
	}
	snapshot.Digest = digest
	return snapshot
}

func checkpointAt(epoch int64, lease, prev string, snapshot JournalSnapshot) CheckpointBody {
	return CheckpointBody{Epoch: epoch, Lease: lease, PrevCheckpoint: prev, Journal: snapshot}
}

func TestLeaseTakeoverRequiresExpiryOrRelease(t *testing.T) {
	t.Run("early takeover is an invalid claim", func(t *testing.T) {
		line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
		claim := line.add(t, "alpha", KindLeaseClaim, testT0, claimAt(testT0, 1000, 1, ""))
		line.add(t, "bravo", KindLeaseClaim, testT0+500, claimAt(testT0+500, 1000, 2, claim.ID))
		state := line.state(t, testT0+600)
		if state.Health != "faulted" {
			t.Fatalf("health = %s, want faulted", state.Health)
		}
		if state.Lease == nil || state.Lease.Holder != line.nodes["alpha"].id || !state.Lease.Active {
			t.Fatalf("lease = %+v, want alpha active", state.Lease)
		}
		if len(state.Faults) != 1 || state.Faults[0].Kind != "invalid-claim" || !strings.Contains(state.Faults[0].Detail, "before it expires") {
			t.Fatalf("faults = %+v", state.Faults)
		}
	})

	t.Run("takeover exactly at expiry is valid", func(t *testing.T) {
		line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
		first := line.add(t, "alpha", KindLeaseClaim, testT0, claimAt(testT0, 1000, 1, ""))
		second := line.add(t, "bravo", KindLeaseClaim, testT0+1000, claimAt(testT0+1000, 1000, 2, first.ID))
		state := line.state(t, testT0+1100)
		if state.Health != "ok" {
			t.Fatalf("health = %s, faults = %+v", state.Health, state.Faults)
		}
		if state.Lease == nil || state.Lease.Epoch != 2 || state.Lease.Holder != line.nodes["bravo"].id || state.Lease.ClaimEvent != second.ID {
			t.Fatalf("lease = %+v", state.Lease)
		}
		if !state.Lease.Active || state.Lease.Expired || state.Lease.Released {
			t.Fatalf("lease flags = %+v", state.Lease)
		}
	})

	t.Run("release permits immediate takeover", func(t *testing.T) {
		line := newTestLine(t, testT0, 10_000, 500, "alpha", "bravo")
		first := line.add(t, "alpha", KindLeaseClaim, testT0, claimAt(testT0, 10_000, 1, ""))
		release := line.add(t, "alpha", KindLeaseRelease, testT0+500, LeaseReleaseBody{Epoch: 1, Lease: first.ID, Reason: "planned handover"})
		second := line.add(t, "bravo", KindLeaseClaim, testT0+600, claimAt(testT0+600, 1000, 2, first.ID))
		state := line.state(t, testT0+700)
		if state.Health != "ok" {
			t.Fatalf("health = %s, faults = %+v", state.Health, state.Faults)
		}
		if state.Lease == nil || state.Lease.Epoch != 2 || state.Lease.Holder != line.nodes["bravo"].id || !state.Lease.Active {
			t.Fatalf("lease = %+v", state.Lease)
		}
		// Replaying the state without the release makes the same takeover early.
		alphaID := line.nodes["alpha"].id
		bravoID := line.nodes["bravo"].id
		withoutRelease := map[string][]*Event{}
		for author, events := range line.logs {
			for _, event := range events {
				if event.ID == release.ID {
					continue
				}
				withoutRelease[author] = append(withoutRelease[author], event)
			}
		}
		if len(withoutRelease[alphaID]) == 0 || len(withoutRelease[bravoID]) == 0 {
			t.Fatal("test setup lost an author log")
		}
		_ = second
		early := BuildState(line.def, withoutRelease, testT0+700)
		if early.Health != "faulted" || early.Lease == nil || early.Lease.Epoch != 1 {
			t.Fatalf("without release: health=%s lease=%+v faults=%+v", early.Health, early.Lease, early.Faults)
		}
	})
}

func TestLeaseEpochOneRules(t *testing.T) {
	t.Run("non-initial before grace is invalid", func(t *testing.T) {
		line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
		line.add(t, "bravo", KindLeaseClaim, testT0+100, claimAt(testT0+100, 1000, 1, ""))
		state := line.state(t, testT0+200)
		if state.Lease != nil {
			t.Fatalf("lease = %+v, want none", state.Lease)
		}
		if state.Health != "faulted" || len(state.Faults) != 1 || state.Faults[0].Kind != "invalid-claim" {
			t.Fatalf("health=%s faults=%+v", state.Health, state.Faults)
		}
	})

	t.Run("non-initial after grace may start the line", func(t *testing.T) {
		line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
		line.add(t, "bravo", KindLeaseClaim, testT0+500, claimAt(testT0+500, 1000, 1, ""))
		state := line.state(t, testT0+600)
		if state.Health != "ok" {
			t.Fatalf("health=%s faults=%+v", state.Health, state.Faults)
		}
		if state.Lease == nil || state.Lease.Holder != line.nodes["bravo"].id || state.Lease.Epoch != 1 || !state.Lease.Active {
			t.Fatalf("lease = %+v", state.Lease)
		}
	})

	t.Run("initial active may claim at any time", func(t *testing.T) {
		line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
		line.add(t, "alpha", KindLeaseClaim, testT0+100, claimAt(testT0+100, 1000, 1, ""))
		state := line.state(t, testT0+200)
		if state.Health != "ok" || state.Lease == nil || state.Lease.Holder != line.nodes["alpha"].id {
			t.Fatalf("health=%s lease=%+v faults=%+v", state.Health, state.Lease, state.Faults)
		}
	})
}

func TestLeaseFork(t *testing.T) {
	line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
	first := line.add(t, "alpha", KindLeaseClaim, testT0, claimAt(testT0, 1000, 1, ""))
	alphaTwo := line.add(t, "alpha", KindLeaseClaim, testT0+1000, claimAt(testT0+1000, 1000, 2, first.ID))
	bravoTwo := line.add(t, "bravo", KindLeaseClaim, testT0+1050, claimAt(testT0+1050, 1000, 2, first.ID))
	state := line.state(t, testT0+1100)
	if state.Health != "forked" {
		t.Fatalf("health = %s, want forked", state.Health)
	}
	if state.Lease != nil {
		t.Fatalf("lease = %+v, want nil for a contested epoch", state.Lease)
	}
	if len(state.Forks) != 1 || state.Forks[0].Kind != "lease" || state.Forks[0].Epoch != 2 {
		t.Fatalf("forks = %+v", state.Forks)
	}
	fork := state.Forks[0]
	if !strings.HasPrefix(fork.ID, "fork-") || len(fork.Events) != 2 || fork.Preferred != "" {
		t.Fatalf("fork = %+v", fork)
	}
	wantEvents := sortedCopy([]string{alphaTwo.ID, bravoTwo.ID})
	if strings.Join(fork.Events, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("fork events = %v, want %v", fork.Events, wantEvents)
	}
	if len(fork.Branches) != 2 {
		t.Fatalf("branches = %+v", fork.Branches)
	}
	// Same event set in a different map order yields the same fork ID.
	reversed := map[string][]*Event{}
	for author, events := range line.logs {
		reversed[author] = append([]*Event(nil), events...)
	}
	again := BuildState(line.def, reversed, testT0+1100)
	if len(again.Forks) != 1 || again.Forks[0].ID != fork.ID {
		t.Fatalf("fork id is not deterministic: %v vs %v", again.Forks, fork.ID)
	}
}

func TestCheckpointChainAndFence(t *testing.T) {
	t.Run("a valid chain continues and seals", func(t *testing.T) {
		line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
		claim := line.add(t, "alpha", KindLeaseClaim, testT0, claimAt(testT0, 1000, 1, ""))
		first := line.add(t, "alpha", KindCheckpoint, testT0+100, checkpointAt(1, claim.ID, "", testSnapshot(t, "one")))
		second := line.add(t, "alpha", KindCheckpoint, testT0+500, checkpointAt(1, claim.ID, first.ID, testSnapshot(t, "two")))
		state := line.state(t, testT0+600)
		if state.Health != "ok" {
			t.Fatalf("health=%s faults=%+v forks=%+v", state.Health, state.Faults, state.Forks)
		}
		if state.Head == nil || state.Head.Event != second.ID || state.Head.Prev != first.ID {
			t.Fatalf("head = %+v", state.Head)
		}
		if len(state.Heads) != 1 {
			t.Fatalf("heads = %+v", state.Heads)
		}
	})

	t.Run("a non-holder checkpoint is fenced", func(t *testing.T) {
		line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
		claim := line.add(t, "alpha", KindLeaseClaim, testT0, claimAt(testT0, 1000, 1, ""))
		line.add(t, "alpha", KindCheckpoint, testT0+100, checkpointAt(1, claim.ID, "", testSnapshot(t, "one")))
		line.add(t, "bravo", KindCheckpoint, testT0+200, checkpointAt(1, claim.ID, "", testSnapshot(t, "two")))
		state := line.state(t, testT0+300)
		if state.Health != "faulted" {
			t.Fatalf("health = %s, want faulted", state.Health)
		}
		if len(state.Faults) != 1 || state.Faults[0].Kind != "fenced-writer" || !strings.Contains(state.Faults[0].Detail, "not the lease holder") {
			t.Fatalf("faults = %+v", state.Faults)
		}
		if state.Head == nil || state.Head.Author != line.nodes["alpha"].id {
			t.Fatalf("head = %+v", state.Head)
		}
	})

	t.Run("a checkpoint at lease expiry is fenced", func(t *testing.T) {
		line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
		claim := line.add(t, "alpha", KindLeaseClaim, testT0, claimAt(testT0, 1000, 1, ""))
		line.add(t, "alpha", KindCheckpoint, testT0+1000, checkpointAt(1, claim.ID, "", testSnapshot(t, "late")))
		state := line.state(t, testT0+1100)
		if state.Health != "faulted" || len(state.Faults) != 1 || state.Faults[0].Kind != "fenced-writer" {
			t.Fatalf("health=%s faults=%+v", state.Health, state.Faults)
		}
		if len(state.Heads) != 0 {
			t.Fatalf("heads = %+v, want none", state.Heads)
		}
	})

	t.Run("takeover then checkpoint extends the chain cleanly", func(t *testing.T) {
		line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
		firstClaim := line.add(t, "alpha", KindLeaseClaim, testT0, claimAt(testT0, 1000, 1, ""))
		firstCheckpoint := line.add(t, "alpha", KindCheckpoint, testT0+100, checkpointAt(1, firstClaim.ID, "", testSnapshot(t, "one")))
		secondClaim := line.add(t, "bravo", KindLeaseClaim, testT0+1000, claimAt(testT0+1000, 1000, 2, firstClaim.ID))
		secondCheckpoint := line.add(t, "bravo", KindCheckpoint, testT0+1100, checkpointAt(2, secondClaim.ID, firstCheckpoint.ID, testSnapshot(t, "two")))
		state := line.state(t, testT0+1200)
		if state.Health != "ok" {
			t.Fatalf("health=%s faults=%+v forks=%+v", state.Health, state.Faults, state.Forks)
		}
		if state.Lease == nil || state.Lease.Epoch != 2 || state.Lease.Holder != line.nodes["bravo"].id {
			t.Fatalf("lease = %+v", state.Lease)
		}
		if state.Head == nil || state.Head.Event != secondCheckpoint.ID || state.Head.Prev != firstCheckpoint.ID || state.Head.Epoch != 2 {
			t.Fatalf("head = %+v", state.Head)
		}
	})
}

func TestCheckpointLineageFork(t *testing.T) {
	line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
	firstClaim := line.add(t, "alpha", KindLeaseClaim, testT0, claimAt(testT0, 1000, 1, ""))
	root := line.add(t, "alpha", KindCheckpoint, testT0+100, checkpointAt(1, firstClaim.ID, "", testSnapshot(t, "root")))
	alphaWrite := line.add(t, "alpha", KindCheckpoint, testT0+500, checkpointAt(1, firstClaim.ID, root.ID, testSnapshot(t, "alpha")))
	secondClaim := line.add(t, "bravo", KindLeaseClaim, testT0+1000, claimAt(testT0+1000, 1000, 2, firstClaim.ID))
	bravoWrite := line.add(t, "bravo", KindCheckpoint, testT0+1100, checkpointAt(2, secondClaim.ID, root.ID, testSnapshot(t, "bravo")))
	state := line.state(t, testT0+1200)

	if state.Health != "forked" {
		t.Fatalf("health = %s, want forked (faults=%+v)", state.Health, state.Faults)
	}
	if len(state.Faults) != 0 {
		t.Fatalf("faults = %+v, want none (both writes are in-term)", state.Faults)
	}
	if len(state.Forks) != 1 {
		t.Fatalf("forks = %+v", state.Forks)
	}
	fork := state.Forks[0]
	if fork.Kind != "checkpoint-lineage" || fork.Parent != root.ID {
		t.Fatalf("fork = %+v", fork)
	}
	if len(fork.Events) != 2 || strings.Join(fork.Events, ",") != strings.Join(sortedCopy([]string{alphaWrite.ID, bravoWrite.ID}), ",") {
		t.Fatalf("fork events = %v", fork.Events)
	}
	if fork.Preferred != bravoWrite.ID {
		t.Fatalf("preferred = %s, want the epoch-2 branch %s (a hint, not a resolution)", fork.Preferred, bravoWrite.ID)
	}
	if len(fork.Branches) != 2 {
		t.Fatalf("branches = %+v", fork.Branches)
	}
	if len(state.Heads) != 2 || state.Head != nil {
		t.Fatalf("heads = %+v, head = %+v; want two heads and no unique head", state.Heads, state.Head)
	}
	// The lease chain itself is healthy: bravo holds epoch 2. The fork is in
	// the checkpoint lineage, and both branches remain visible.
	if state.Lease == nil || state.Lease.Epoch != 2 || state.Lease.Holder != line.nodes["bravo"].id || !state.Lease.Active {
		t.Fatalf("lease = %+v", state.Lease)
	}
	// Deterministic fork naming across rebuilds.
	again := line.state(t, testT0+1200)
	if len(again.Forks) != 1 || again.Forks[0].ID != fork.ID {
		t.Fatalf("fork id is not deterministic: %+v vs %s", again.Forks, fork.ID)
	}
}

func TestFencedWriterAfterTakeover(t *testing.T) {
	line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
	firstClaim := line.add(t, "alpha", KindLeaseClaim, testT0, claimAt(testT0, 1000, 1, ""))
	root := line.add(t, "alpha", KindCheckpoint, testT0+100, checkpointAt(1, firstClaim.ID, "", testSnapshot(t, "root")))
	secondClaim := line.add(t, "bravo", KindLeaseClaim, testT0+1000, claimAt(testT0+1000, 1000, 2, firstClaim.ID))
	bravoWrite := line.add(t, "bravo", KindCheckpoint, testT0+1100, checkpointAt(2, secondClaim.ID, root.ID, testSnapshot(t, "bravo")))
	alphaLate := line.add(t, "alpha", KindCheckpoint, testT0+1200, checkpointAt(1, firstClaim.ID, root.ID, testSnapshot(t, "alpha-late")))
	state := line.state(t, testT0+1300)

	if state.Health != "faulted" {
		t.Fatalf("health = %s, want faulted", state.Health)
	}
	if len(state.Forks) != 0 {
		t.Fatalf("forks = %+v, want none: the fenced event is excluded from the lineage", state.Forks)
	}
	if len(state.Faults) != 1 || state.Faults[0].Kind != "fenced-writer" || state.Faults[0].Event != alphaLate.ID {
		t.Fatalf("faults = %+v", state.Faults)
	}
	if state.Head == nil || state.Head.Event != bravoWrite.ID {
		t.Fatalf("head = %+v, want bravo's in-term checkpoint", state.Head)
	}
	if state.Lease == nil || state.Lease.Epoch != 2 || state.Lease.Holder != line.nodes["bravo"].id {
		t.Fatalf("lease = %+v", state.Lease)
	}
}

func TestUnresolvedReferencesAreFaults(t *testing.T) {
	t.Run("claim with unknown predecessor", func(t *testing.T) {
		line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
		line.add(t, "bravo", KindLeaseClaim, testT0+100, claimAt(testT0+100, 1000, 2, strings.Repeat("a", 64)))
		state := line.state(t, testT0+200)
		if state.Health != "faulted" || len(state.Faults) != 1 || state.Faults[0].Kind != "unresolved-lease" {
			t.Fatalf("health=%s faults=%+v", state.Health, state.Faults)
		}
		if state.Lease != nil {
			t.Fatalf("lease = %+v", state.Lease)
		}
	})

	t.Run("checkpoint with unknown lease", func(t *testing.T) {
		line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
		line.add(t, "alpha", KindCheckpoint, testT0+100, checkpointAt(1, strings.Repeat("b", 64), "", testSnapshot(t, "one")))
		state := line.state(t, testT0+200)
		if state.Health != "faulted" || len(state.Faults) != 1 || state.Faults[0].Kind != "unresolved-lease" {
			t.Fatalf("health=%s faults=%+v", state.Health, state.Faults)
		}
	})

	t.Run("checkpoint with unknown parent", func(t *testing.T) {
		line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
		claim := line.add(t, "alpha", KindLeaseClaim, testT0, claimAt(testT0, 1000, 1, ""))
		line.add(t, "alpha", KindCheckpoint, testT0+100, checkpointAt(1, claim.ID, strings.Repeat("c", 64), testSnapshot(t, "one")))
		state := line.state(t, testT0+200)
		if state.Health != "faulted" || len(state.Faults) != 1 || state.Faults[0].Kind != "unresolved-parent" {
			t.Fatalf("health=%s faults=%+v", state.Health, state.Faults)
		}
	})
}

func TestReleaseRules(t *testing.T) {
	line := newTestLine(t, testT0, 10_000, 500, "alpha", "bravo")
	claim := line.add(t, "alpha", KindLeaseClaim, testT0, claimAt(testT0, 10_000, 1, ""))
	line.add(t, "bravo", KindLeaseRelease, testT0+100, LeaseReleaseBody{Epoch: 1, Lease: claim.ID})
	state := line.state(t, testT0+200)
	if state.Health != "faulted" || len(state.Faults) != 1 || state.Faults[0].Kind != "invalid-release" {
		t.Fatalf("health=%s faults=%+v", state.Health, state.Faults)
	}
	if state.Lease == nil || state.Lease.Released || !state.Lease.Active {
		t.Fatalf("lease = %+v, want still active", state.Lease)
	}
}

func TestVerifyLogsRejectsBrokenChain(t *testing.T) {
	line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
	alpha := line.nodes["alpha"]
	// A second event that claims seq 3 with an empty prev breaks the chain.
	broken, err := NewSignedEvent(alpha.priv, line.def.ID, alpha.id, 3, "", KindCheckpoint, testT0+100, checkpointAt(1, "", "", testSnapshot(t, "broken")))
	if err != nil {
		t.Fatalf("sign broken event: %v", err)
	}
	line.logs[alpha.id] = append(line.logs[alpha.id], broken)
	if err := VerifyLogs(line.def, line.logs); err == nil {
		t.Fatal("VerifyLogs accepted a broken seq/prev chain")
	}
}

func TestFaultAndForkIDsAreStable(t *testing.T) {
	if forkID("lease", 2, "", []string{"b", "a"}) != forkID("lease", 2, "", []string{"a", "b"}) {
		t.Fatal("fork ID depends on event order")
	}
	if faultID("fenced-writer", "evt", "detail") != faultID("fenced-writer", "evt", "detail") {
		t.Fatal("fault ID is not deterministic")
	}
	if forkID("lease", 2, "", []string{"a"}) == forkID("lease", 3, "", []string{"a"}) {
		t.Fatal("fork ID ignores epoch")
	}
}
