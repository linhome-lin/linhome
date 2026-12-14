package node

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// LineDef is the verified genesis definition of one line.
type LineDef struct {
	ID       string
	Genesis  *Event
	Body     GenesisBody
	Nodes    []NodeRecord
	NodeByID map[string]NodeRecord
	PubKeys  map[string]ed25519.PublicKey
}

// LineID derives the line identifier from the genesis body:
// "line-" + sha256(LineDomain + canonicalJSON(GenesisBody)). The body commits
// to the line name, founding time, node set, initial active node, lease policy
// and commitments, so changing any of them creates a different line.
func LineID(body GenesisBody) (string, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("encode genesis body: %w", err)
	}
	canonical, err := canonicalJSON(raw)
	if err != nil {
		return "", fmt.Errorf("canonicalize genesis body: %w", err)
	}
	return "line-" + sha256Hex(append([]byte(LineDomain), canonical...)), nil
}

func validateGenesisEvent(event *Event) (*LineDef, error) {
	if event == nil {
		return nil, journal.Dataf("genesis event is missing")
	}
	if event.Kind != KindGenesis || event.Seq != 1 || event.Prev != "" || event.V != EventVersion {
		return nil, journal.Dataf("genesis event has an invalid envelope (kind=%q seq=%d prev=%q v=%d)", event.Kind, event.Seq, event.Prev, event.V)
	}
	if event.Ts <= 0 {
		return nil, journal.Dataf("genesis event has no valid timestamp")
	}
	body, err := decodeBody[GenesisBody](event.Body)
	if err != nil {
		return nil, journal.Dataf("genesis body is malformed: %v", err)
	}
	if strings.TrimSpace(body.Name) == "" {
		return nil, journal.Dataf("genesis line name must not be blank")
	}
	if body.FoundedAt != event.Ts {
		return nil, journal.Dataf("genesis founded_at %d does not match the event timestamp %d", body.FoundedAt, event.Ts)
	}
	if len(body.Nodes) == 0 {
		return nil, journal.Dataf("genesis must authorize at least one node")
	}
	if len(body.Nodes) > 256 {
		return nil, journal.Dataf("genesis lists %d nodes; the prototype supports at most 256", len(body.Nodes))
	}
	if body.Policy.LeaseTTLMs < MinLeaseTTLMs || body.Policy.LeaseTTLMs > MaxLeaseTTLMs {
		return nil, journal.Dataf("genesis policy lease_ttl_ms %d is outside [%d, %d]", body.Policy.LeaseTTLMs, MinLeaseTTLMs, MaxLeaseTTLMs)
	}
	if body.Policy.InitialGraceMs < 0 || body.Policy.InitialGraceMs > MaxPolicyGraceMs {
		return nil, journal.Dataf("genesis policy initial_grace_ms %d is outside [0, %d]", body.Policy.InitialGraceMs, MaxPolicyGraceMs)
	}
	if len(body.Commitments) > 64 {
		return nil, journal.Dataf("genesis carries %d commitments; the prototype supports at most 64", len(body.Commitments))
	}
	for index, commitment := range body.Commitments {
		if strings.TrimSpace(commitment) == "" || len(commitment) > 4000 {
			return nil, journal.Dataf("genesis commitment %d is empty or too long", index+1)
		}
	}
	nodeByID := make(map[string]NodeRecord, len(body.Nodes))
	pubKeys := make(map[string]ed25519.PublicKey, len(body.Nodes))
	encKeysSeen := make(map[string]string, len(body.Nodes))
	for index, recorded := range body.Nodes {
		if strings.TrimSpace(recorded.ID) == "" || strings.TrimSpace(recorded.Name) == "" {
			return nil, journal.Dataf("genesis node %d is missing an id or name", index+1)
		}
		publicKey, parseErr := ParsePublicKey(recorded.PublicKey)
		if parseErr != nil {
			return nil, journal.Dataf("genesis node %s: %v", recorded.ID, parseErr)
		}
		if expected := NodeID(publicKey); recorded.ID != expected {
			return nil, journal.Dataf("genesis node %s: id does not match its public key (expected %s)", recorded.ID, expected)
		}
		if _, duplicate := nodeByID[recorded.ID]; duplicate {
			return nil, journal.Dataf("genesis lists node %s more than once", recorded.ID)
		}
		if recorded.EncPublicKey != "" {
			if _, err := parseEncPublicKey(recorded.EncPublicKey); err != nil {
				return nil, journal.Dataf("genesis node %s: %v", recorded.ID, err)
			}
			if other, duplicate := encKeysSeen[recorded.EncPublicKey]; duplicate {
				return nil, journal.Dataf("genesis nodes %s and %s share one encryption public key", other, recorded.ID)
			}
			encKeysSeen[recorded.EncPublicKey] = recorded.ID
		}
		nodeByID[recorded.ID] = recorded
		pubKeys[recorded.ID] = publicKey
	}
	if _, authorized := nodeByID[body.InitialActive]; !authorized {
		return nil, journal.Dataf("genesis initial_active %q is not one of its nodes", body.InitialActive)
	}
	authorRecord, authorized := nodeByID[event.Author]
	if !authorized {
		return nil, journal.Dataf("genesis author %s is not one of its nodes", event.Author)
	}
	lineID, err := LineID(body)
	if err != nil {
		return nil, journal.Dataf("derive line id: %v", err)
	}
	if event.Line != lineID {
		return nil, journal.Dataf("genesis line field %s does not match the body-derived line id %s", event.Line, lineID)
	}
	if err := VerifyEvent(event, pubKeys[authorRecord.ID]); err != nil {
		return nil, journal.Dataf("genesis signature: %v", err)
	}
	return &LineDef{
		ID:       lineID,
		Genesis:  event,
		Body:     body,
		Nodes:    body.Nodes,
		NodeByID: nodeByID,
		PubKeys:  pubKeys,
	}, nil
}

// DiscoverLine scans parsed author logs for the founding event. It returns
// nil, nil when no genesis is present yet (an uninitialized joiner). More than
// one genesis event, or genesis outside the founder's first position, is a
// data error: one shared directory carries one line.
func DiscoverLine(logs map[string][]*Event) (*LineDef, error) {
	authors := make([]string, 0, len(logs))
	for author := range logs {
		authors = append(authors, author)
	}
	sort.Strings(authors)
	var discovered *LineDef
	for _, author := range authors {
		events := logs[author]
		for index, event := range events {
			if event.Kind != KindGenesis {
				continue
			}
			if index != 0 {
				return nil, journal.Dataf("genesis appears at position %d of %s's log; it may only be the founder's first event", index+1, author)
			}
			if event.Author != author {
				return nil, journal.Dataf("genesis in %s's log is authored by %s", author, event.Author)
			}
			definition, err := validateGenesisEvent(event)
			if err != nil {
				return nil, err
			}
			if discovered != nil {
				if discovered.ID == definition.ID && discovered.Genesis.ID == definition.Genesis.ID {
					return nil, journal.Dataf("genesis event %s appears in more than one author log; only the founder %s may author it", shortID(event.ID), definition.Genesis.Author)
				}
				return nil, journal.Dataf("multiple genesis events found (%s and %s); one shared directory carries one line", shortID(discovered.ID), shortID(definition.ID))
			}
			discovered = definition
		}
	}
	return discovered, nil
}

// VerifyLogs verifies every author log against the line definition.
func VerifyLogs(def *LineDef, logs map[string][]*Event) error {
	authors := make([]string, 0, len(logs))
	for author := range logs {
		authors = append(authors, author)
	}
	sort.Strings(authors)
	for _, author := range authors {
		if err := VerifyAuthorLog(author, logs[author], def); err != nil {
			return err
		}
	}
	return nil
}

// emptyState returns the uninitialized view for a node that has not joined a
// line yet.
func emptyState(now int64) *State {
	return &State{Now: now, Health: "uninitialized"}
}

type claimRecord struct {
	event *Event
	body  LeaseClaimBody
	valid bool
	kind  string
	why   string
}

type releaseRecord struct {
	event *Event
	body  LeaseReleaseBody
	valid bool
	kind  string
	why   string
}

type checkpointRecord struct {
	event    *Event
	body     CheckpointBody
	resolved bool
	valid    bool
	kind     string
	why      string
}

// BuildState folds verified logs into the line's current lease, checkpoint
// lineage, forks and faults. It is deterministic for a fixed (logs, now): the
// same event set yields the same state, fork IDs and fault list on every node.
func BuildState(def *LineDef, logs map[string][]*Event, now int64) *State {
	state := &State{
		Line:          def.ID,
		LineName:      def.Body.Name,
		Genesis:       def.Genesis.ID,
		GenesisTs:     def.Genesis.Ts,
		InitialActive: def.Body.InitialActive,
		Policy:        &def.Body.Policy,
		Commitments:   append([]string(nil), def.Body.Commitments...),
		Now:           now,
		Health:        "ok",
	}

	allEvents := make([]*Event, 0)
	authors := make([]string, 0, len(logs))
	for author := range logs {
		authors = append(authors, author)
	}
	sort.Strings(authors)
	state.Authors = authors
	for _, author := range authors {
		allEvents = append(allEvents, logs[author]...)
	}
	state.Events = len(allEvents)

	faults := make([]Fault, 0)
	addFault := func(kind, eventID, author string, epoch int64, detail string) {
		faults = append(faults, Fault{
			ID:     faultID(kind, eventID, detail),
			Kind:   kind,
			Event:  eventID,
			Author: author,
			Epoch:  epoch,
			Detail: detail,
		})
	}

	claims := make([]*claimRecord, 0)
	claimsByID := make(map[string]*claimRecord)
	releases := make([]*releaseRecord, 0)
	releasesByLease := make(map[string][]*releaseRecord)
	checkpoints := make([]*checkpointRecord, 0)
	checkpointsByID := make(map[string]*checkpointRecord)

	for _, event := range allEvents {
		switch event.Kind {
		case KindLeaseClaim:
			body, err := decodeBody[LeaseClaimBody](event.Body)
			if err != nil {
				addFault("invalid-body", event.ID, event.Author, 0, fmt.Sprintf("lease/claim body does not decode: %v", err))
				continue
			}
			record := &claimRecord{event: event, body: body}
			claims = append(claims, record)
			claimsByID[event.ID] = record
		case KindLeaseRelease:
			body, err := decodeBody[LeaseReleaseBody](event.Body)
			if err != nil {
				addFault("invalid-body", event.ID, event.Author, 0, fmt.Sprintf("lease/release body does not decode: %v", err))
				continue
			}
			record := &releaseRecord{event: event, body: body}
			releases = append(releases, record)
			releasesByLease[body.Lease] = append(releasesByLease[body.Lease], record)
		case KindCheckpoint:
			body, err := decodeBody[CheckpointBody](event.Body)
			if err != nil {
				addFault("invalid-body", event.ID, event.Author, 0, fmt.Sprintf("checkpoint body does not decode: %v", err))
				continue
			}
			record := &checkpointRecord{event: event, body: body}
			checkpoints = append(checkpoints, record)
			checkpointsByID[event.ID] = record
		}
	}

	// validReleaseFor returns the earliest release of claim that was signed by
	// the claim's author, matches its epoch, is not older than the claim and is
	// effective no later than beforeTs.
	validReleaseFor := func(claim *claimRecord, beforeTs int64) *releaseRecord {
		var best *releaseRecord
		for _, release := range releases {
			if release.event.Author != claim.event.Author {
				continue
			}
			if release.body.Lease != claim.event.ID || release.body.Epoch != claim.body.Epoch {
				continue
			}
			if release.event.Ts < claim.event.Ts || release.event.Ts > beforeTs {
				continue
			}
			if best == nil || release.event.Ts < best.event.Ts || (release.event.Ts == best.event.Ts && release.event.ID < best.event.ID) {
				best = release
			}
		}
		return best
	}

	// Validate claims in epoch order: a claim may only succeed an already
	// validated claim at epoch-1, so validity propagates deterministically.
	sort.Slice(claims, func(left, right int) bool {
		if claims[left].body.Epoch != claims[right].body.Epoch {
			return claims[left].body.Epoch < claims[right].body.Epoch
		}
		if claims[left].event.Ts != claims[right].event.Ts {
			return claims[left].event.Ts < claims[right].event.Ts
		}
		return claims[left].event.ID < claims[right].event.ID
	})
	graceEnd := def.Genesis.Ts + def.Body.Policy.InitialGraceMs
	for _, claim := range claims {
		epoch := claim.body.Epoch
		markInvalid := func(kind, why string) {
			claim.valid = false
			claim.kind = kind
			claim.why = why
			addFault(kind, claim.event.ID, claim.event.Author, epoch, why)
		}
		if epoch < 1 {
			markInvalid("invalid-claim", fmt.Sprintf("lease epoch must be >= 1 (got %d)", epoch))
			continue
		}
		if claim.body.TTLMs < MinLeaseTTLMs || claim.body.TTLMs > MaxLeaseTTLMs {
			markInvalid("invalid-claim", fmt.Sprintf("lease ttl_ms %d is outside [%d, %d]", claim.body.TTLMs, MinLeaseTTLMs, MaxLeaseTTLMs))
			continue
		}
		if claim.body.ExpiresAt != claim.event.Ts+claim.body.TTLMs {
			markInvalid("invalid-claim", fmt.Sprintf("lease expires_at %d does not equal timestamp %d + ttl %d", claim.body.ExpiresAt, claim.event.Ts, claim.body.TTLMs))
			continue
		}
		if epoch == 1 {
			if claim.body.PrevLease != "" {
				markInvalid("invalid-claim", "epoch 1 claim must have an empty prev_lease")
				continue
			}
			if claim.event.Author == def.Body.InitialActive {
				claim.valid = true
				continue
			}
			if claim.event.Ts < graceEnd {
				markInvalid("invalid-claim", fmt.Sprintf("epoch 1 claim by %s before initial grace ends at %d (initial_active is %s)", claim.event.Author, graceEnd, def.Body.InitialActive))
				continue
			}
			claim.valid = true
			continue
		}
		if claim.body.PrevLease == "" {
			markInvalid("invalid-claim", fmt.Sprintf("epoch %d claim must name the previous lease", epoch))
			continue
		}
		previous, known := claimsByID[claim.body.PrevLease]
		if !known {
			markInvalid("unresolved-lease", fmt.Sprintf("epoch %d claim references unknown previous lease %s", epoch, shortID(claim.body.PrevLease)))
			continue
		}
		if previous.body.Epoch != epoch-1 {
			markInvalid("invalid-claim", fmt.Sprintf("epoch %d claim succeeds lease at epoch %d, not %d", epoch, previous.body.Epoch, epoch-1))
			continue
		}
		if !previous.valid {
			markInvalid("invalid-claim", fmt.Sprintf("epoch %d claim succeeds invalid lease %s", epoch, shortID(previous.event.ID)))
			continue
		}
		released := validReleaseFor(previous, claim.event.Ts)
		if released == nil && claim.event.Ts < previous.body.ExpiresAt {
			markInvalid("invalid-claim", fmt.Sprintf("epoch %d claim at %d would take over lease %s before it expires at %d without a release", epoch, claim.event.Ts, shortID(previous.event.ID), previous.body.ExpiresAt))
			continue
		}
		claim.valid = true
	}

	// Validate release events and record valid ones for the lease view.
	validReleases := make(map[string][]*releaseRecord)
	for _, release := range releases {
		claim, known := claimsByID[release.body.Lease]
		markInvalid := func(kind, why string) {
			addFault(kind, release.event.ID, release.event.Author, release.body.Epoch, why)
		}
		if !known {
			markInvalid("unresolved-lease", fmt.Sprintf("release references unknown lease %s", shortID(release.body.Lease)))
			continue
		}
		if !claim.valid {
			markInvalid("invalid-release", fmt.Sprintf("release references invalid lease %s", shortID(claim.event.ID)))
			continue
		}
		if release.event.Author != claim.event.Author {
			markInvalid("invalid-release", fmt.Sprintf("release of %s is signed by %s, not the holder %s", shortID(claim.event.ID), release.event.Author, claim.event.Author))
			continue
		}
		if release.body.Epoch != claim.body.Epoch {
			markInvalid("invalid-release", fmt.Sprintf("release epoch %d does not match lease epoch %d", release.body.Epoch, claim.body.Epoch))
			continue
		}
		if release.event.Ts < claim.event.Ts {
			markInvalid("invalid-release", fmt.Sprintf("release timestamp %d precedes claim timestamp %d", release.event.Ts, claim.event.Ts))
			continue
		}
		release.valid = true
		validReleases[claim.event.ID] = append(validReleases[claim.event.ID], release)
	}

	// Lease forks: two or more valid claims at one epoch.
	forks := make([]Fork, 0)
	claimsByEpoch := make(map[int64][]*claimRecord)
	epochs := make([]int64, 0)
	for _, claim := range claims {
		if !claim.valid {
			continue
		}
		if _, seen := claimsByEpoch[claim.body.Epoch]; !seen {
			epochs = append(epochs, claim.body.Epoch)
		}
		claimsByEpoch[claim.body.Epoch] = append(claimsByEpoch[claim.body.Epoch], claim)
	}
	sort.Slice(epochs, func(left, right int) bool { return epochs[left] < epochs[right] })
	leaseContested := false
	for _, epoch := range epochs {
		group := claimsByEpoch[epoch]
		if len(group) < 2 {
			continue
		}
		leaseContested = true
		ids := make([]string, 0, len(group))
		branches := make([]Branch, 0, len(group))
		for _, claim := range group {
			ids = append(ids, claim.event.ID)
			branches = append(branches, Branch{
				Event:      claim.event.ID,
				Author:     claim.event.Author,
				AuthorName: def.NodeByID[claim.event.Author].Name,
				Epoch:      epoch,
				Ts:         claim.event.Ts,
			})
		}
		sort.Slice(branches, func(left, right int) bool { return branches[left].Event < branches[right].Event })
		forks = append(forks, Fork{
			ID:       forkID("lease", epoch, "", ids),
			Kind:     "lease",
			Epoch:    epoch,
			Events:   sortedCopy(ids),
			Branches: branches,
			Detail:   fmt.Sprintf("%d competing valid lease claims at epoch %d; there is no automatic winner and no active writer", len(group), epoch),
		})
	}

	// Build the lease view when the lease chain is not contested.
	if !leaseContested && len(epochs) > 0 {
		maxEpoch := epochs[len(epochs)-1]
		group := claimsByEpoch[maxEpoch]
		if len(group) == 1 {
			claim := group[0]
			view := &LeaseView{
				Epoch:      claim.body.Epoch,
				Holder:     claim.event.Author,
				HolderName: def.NodeByID[claim.event.Author].Name,
				ClaimEvent: claim.event.ID,
				ClaimedAt:  claim.event.Ts,
				ExpiresAt:  claim.body.ExpiresAt,
				Expired:    now >= claim.body.ExpiresAt,
			}
			// A release only becomes effective at its signed time.
			var effective *releaseRecord
			for _, release := range validReleases[claim.event.ID] {
				if release.event.Ts > now {
					continue
				}
				if effective == nil || release.event.Ts < effective.event.Ts || (release.event.Ts == effective.event.Ts && release.event.ID < effective.event.ID) {
					effective = release
				}
			}
			if effective != nil {
				view.Released = true
				view.ReleasedAt = effective.event.Ts
				view.ReleaseEvent = effective.event.ID
			}
			view.Active = !view.Released && !view.Expired && now >= view.ClaimedAt
			state.Lease = view
		}
	}

	// Resolve checkpoints recursively: validity depends on the lease claim and
	// the parent checkpoint.
	var resolveCheckpoint func(record *checkpointRecord)
	resolveCheckpoint = func(record *checkpointRecord) {
		if record.resolved {
			return
		}
		record.resolved = true
		markInvalid := func(kind, why string) {
			record.valid = false
			record.kind = kind
			record.why = why
			addFault(kind, record.event.ID, record.event.Author, record.body.Epoch, why)
		}
		event := record.event
		body := record.body
		claim, known := claimsByID[body.Lease]
		switch {
		case !known:
			markInvalid("unresolved-lease", fmt.Sprintf("checkpoint references unknown lease %s", shortID(body.Lease)))
			return
		case !claim.valid:
			markInvalid("invalid-lease", fmt.Sprintf("checkpoint references invalid lease %s", shortID(body.Lease)))
			return
		case event.Author != claim.event.Author:
			markInvalid("fenced-writer", fmt.Sprintf("checkpoint author %s is not the lease holder %s", event.Author, claim.event.Author))
			return
		case body.Epoch != claim.body.Epoch:
			markInvalid("fenced-writer", fmt.Sprintf("checkpoint epoch %d does not match lease epoch %d", body.Epoch, claim.body.Epoch))
			return
		case event.Ts < claim.event.Ts || event.Ts >= claim.body.ExpiresAt:
			markInvalid("fenced-writer", fmt.Sprintf("checkpoint timestamp %d is outside lease term [%d, %d)", event.Ts, claim.event.Ts, claim.body.ExpiresAt))
			return
		}
		if body.PrevCheckpoint == "" {
			record.valid = true
			return
		}
		parent, present := checkpointsByID[body.PrevCheckpoint]
		if !present {
			markInvalid("unresolved-parent", fmt.Sprintf("checkpoint references unknown parent checkpoint %s", shortID(body.PrevCheckpoint)))
			return
		}
		resolveCheckpoint(parent)
		if !parent.valid {
			markInvalid("invalid-parent", fmt.Sprintf("checkpoint parent %s is invalid (%s)", shortID(parent.event.ID), parent.kind))
			return
		}
		record.valid = true
	}
	for _, checkpoint := range checkpoints {
		resolveCheckpoint(checkpoint)
	}

	// Checkpoint lineage: children per parent. Any parent with two or more
	// children is a fork; all branches are preserved.
	children := make(map[string][]*checkpointRecord)
	parents := make([]string, 0)
	seenParent := make(map[string]bool)
	validCheckpoints := make([]*checkpointRecord, 0, len(checkpoints))
	for _, checkpoint := range checkpoints {
		if !checkpoint.valid {
			continue
		}
		validCheckpoints = append(validCheckpoints, checkpoint)
		parent := checkpoint.body.PrevCheckpoint
		if !seenParent[parent] {
			seenParent[parent] = true
			parents = append(parents, parent)
		}
		children[parent] = append(children[parent], checkpoint)
	}
	sort.Strings(parents)
	for _, parent := range parents {
		group := children[parent]
		if len(group) < 2 {
			continue
		}
		ids := make([]string, 0, len(group))
		branches := make([]Branch, 0, len(group))
		for _, checkpoint := range group {
			ids = append(ids, checkpoint.event.ID)
			branches = append(branches, Branch{
				Event:         checkpoint.event.ID,
				Author:        checkpoint.event.Author,
				AuthorName:    def.NodeByID[checkpoint.event.Author].Name,
				Epoch:         checkpoint.body.Epoch,
				Ts:            checkpoint.event.Ts,
				JournalDigest: checkpoint.body.Journal.Digest,
				Content:       checkpoint.body.Content,
			})
		}
		sort.Slice(branches, func(left, right int) bool { return branches[left].Event < branches[right].Event })
		preferred := ""
		for _, branch := range branches {
			if preferred == "" {
				preferred = branch.Event
				continue
			}
			var current Branch
			for _, candidate := range branches {
				if candidate.Event == preferred {
					current = candidate
					break
				}
			}
			if branch.Epoch > current.Epoch || (branch.Epoch == current.Epoch && (branch.Ts > current.Ts || (branch.Ts == current.Ts && branch.Event > current.Event))) {
				preferred = branch.Event
			}
		}
		parentText := "the root"
		if parent != "" {
			parentText = shortID(parent)
		}
		forks = append(forks, Fork{
			ID:        forkID("checkpoint-lineage", 0, parent, ids),
			Kind:      "checkpoint-lineage",
			Parent:    parent,
			Events:    sortedCopy(ids),
			Branches:  branches,
			Preferred: preferred,
			Detail:    fmt.Sprintf("%d checkpoints extend %s; every branch is preserved and no branch is discarded. preferred is a deterministic hint (highest lease epoch, then latest timestamp), not a resolution", len(group), parentText),
		})
	}

	// Leaves of the valid lineage are the checkpoint heads.
	leafIDs := make(map[string]bool)
	for _, checkpoint := range validCheckpoints {
		if len(children[checkpoint.event.ID]) == 0 {
			leafIDs[checkpoint.event.ID] = true
		}
	}
	heads := make([]CheckpointView, 0, len(leafIDs))
	for _, checkpoint := range validCheckpoints {
		if !leafIDs[checkpoint.event.ID] {
			continue
		}
		journalCopy := checkpoint.body.Journal
		heads = append(heads, CheckpointView{
			Event:         checkpoint.event.ID,
			Author:        checkpoint.event.Author,
			AuthorName:    def.NodeByID[checkpoint.event.Author].Name,
			Epoch:         checkpoint.body.Epoch,
			Ts:            checkpoint.event.Ts,
			Prev:          checkpoint.body.PrevCheckpoint,
			JournalDigest: checkpoint.body.Journal.Digest,
			JournalFiles:  checkpoint.body.Journal.FileCount,
			JournalBytes:  checkpoint.body.Journal.TotalBytes,
			JournalEvents: checkpoint.body.Journal.TotalEvents,
			Note:          checkpoint.body.Note,
			Journal:       &journalCopy,
			Content:       checkpoint.body.Content,
		})
	}
	sort.Slice(heads, func(left, right int) bool {
		if heads[left].Epoch != heads[right].Epoch {
			return heads[left].Epoch > heads[right].Epoch
		}
		if heads[left].Ts != heads[right].Ts {
			return heads[left].Ts > heads[right].Ts
		}
		return heads[left].Event > heads[right].Event
	})
	if len(heads) > 0 {
		state.Heads = heads
		if len(heads) == 1 {
			headCopy := heads[0]
			state.Head = &headCopy
		}
	}

	sort.Slice(forks, func(left, right int) bool {
		if forks[left].Kind != forks[right].Kind {
			return forks[left].Kind < forks[right].Kind
		}
		if forks[left].Epoch != forks[right].Epoch {
			return forks[left].Epoch < forks[right].Epoch
		}
		if forks[left].Parent != forks[right].Parent {
			return forks[left].Parent < forks[right].Parent
		}
		return forks[left].ID < forks[right].ID
	})
	sort.Slice(faults, func(left, right int) bool {
		if faults[left].Kind != faults[right].Kind {
			return faults[left].Kind < faults[right].Kind
		}
		if faults[left].Event != faults[right].Event {
			return faults[left].Event < faults[right].Event
		}
		return faults[left].ID < faults[right].ID
	})
	if len(forks) > 0 {
		state.Forks = forks
		state.Health = "forked"
	} else if len(faults) > 0 {
		state.Faults = faults
		state.Health = "faulted"
	}
	return state
}

func forkID(kind string, epoch int64, parent string, events []string) string {
	sorted := sortedCopy(events)
	material := ForkDomain + kind + "\n" + strconv.FormatInt(epoch, 10) + "\n" + parent + "\n" + strings.Join(sorted, ",")
	return "fork-" + sha256Hex([]byte(material))[:12]
}

func faultID(kind, eventID, detail string) string {
	material := FaultDomain + kind + "\n" + eventID + "\n" + detail
	return "fault-" + sha256Hex([]byte(material))[:12]
}

func sortedCopy(values []string) []string {
	copied := append([]string(nil), values...)
	sort.Strings(copied)
	return copied
}
