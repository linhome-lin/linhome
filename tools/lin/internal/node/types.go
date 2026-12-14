// Package node implements the M15 distributed-line prototype: signed,
// append-only per-node event logs, a single-active-writer lease with epochs,
// signed checkpoints over v4 journals, and fork/fault detection on merge.
//
// It is deliberately a file-transport two-node demonstration, not a consensus
// protocol. See docs/DISTRIBUTED-LINE.md for the model, the threat model and
// what is left out.
package node

import (
	"encoding/json"
	"time"
)

const (
	// EventVersion is the event envelope version this build writes and accepts.
	EventVersion = 1

	// NodeVersion is the node config / descriptor version.
	NodeVersion = 1

	// Domain separators. Every signature, content ID and fork ID is domain
	// separated so bytes from one role cannot be replayed in another.
	EventDomain           = "lin-node-event-v1\n"
	LineDomain            = "lin-line-v1\n"
	NodeIDDomain          = "lin-node-id-v1\n"
	JournalSnapshotDomain = "lin-journal-snapshot-v1\n"
	ForkDomain            = "lin-fork-v1\n"
	FaultDomain           = "lin-fault-v1\n"

	// Event kinds.
	KindGenesis      = "genesis"
	KindLeaseClaim   = "lease/claim"
	KindLeaseRelease = "lease/release"
	KindCheckpoint   = "checkpoint"

	// Lease bounds. The prototype has no heartbeat renewal: a lease is held
	// for its TTL and the holder re-claims the next epoch to extend it.
	MinLeaseTTLMs     = 50
	MaxLeaseTTLMs     = 24 * 60 * 60 * 1000
	DefaultLeaseTTL   = 30 * time.Second
	DefaultLeaseTTLMs = 30_000

	// MaxEventLineBytes bounds one NDJSON event line so a hostile peer cannot
	// force unbounded memory use during sync.
	MaxEventLineBytes = 8 << 20

	// MaxTTL from the policy: a genesis may not authorize an unbounded lease.
	MaxPolicyGraceMs = 24 * 60 * 60 * 1000
)

// Local node directory file and directory names. The private key lives here
// and must never be placed in a shared transport directory.
const (
	NodeConfigFile   = "node.json"
	NodeKeyFile      = "node.key"
	OwnLogFile       = "own.ndjson"
	ReplicaDir       = "replica"
	ConflictsDir     = "conflicts"
	SharedNodesDir   = "nodes"
	SharedLogsDir    = "logs"
	ConflictSuffix   = ".ndjson"
	DescriptorSuffix = ".json"
)

// Event is one signed append-only event. ID is sha256(signingBytes) and Sig is
// the Ed25519 signature over the same bytes. Body is a compact JSON object
// whose schema depends on Kind.
type Event struct {
	V      int             `json:"v"`
	ID     string          `json:"id"`
	Line   string          `json:"line"`
	Author string          `json:"author"`
	Seq    int64           `json:"seq"`
	Kind   string          `json:"kind"`
	Prev   string          `json:"prev"`
	Ts     int64           `json:"ts"`
	Body   json.RawMessage `json:"body"`
	Sig    string          `json:"sig"`
}

// NodeRecord is one authorized bearer recorded in the genesis event. ID is
// derived from PublicKey by NodeID, so a genesis cannot rename a key.
type NodeRecord struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	// EncPublicKey is the node's X25519 content-encryption public key,
	// derived from its Ed25519 seed. Optional for compatibility with M15
	// lines; content replication requires every authorized node to carry it.
	EncPublicKey string `json:"enc_public_key,omitempty"`
}

// Policy is the genesis-baked lease policy. The prototype supports
// single-signature claims and time-based failover; quorum certificates are a
// later stage (see docs/DISTRIBUTED-LINE.md).
type Policy struct {
	// LeaseTTLMs is the default lease duration for claims that do not pass an
	// explicit --ttl.
	LeaseTTLMs int64 `json:"lease_ttl_ms"`
	// InitialGraceMs is how long after genesis any authorized node may claim
	// epoch 1 if InitialActive has not claimed it. It lets a line start
	// without the founder, at the cost of a detectable epoch-1 race.
	InitialGraceMs int64 `json:"initial_grace_ms"`
}

// GenesisBody is the line's founding definition. line_id is
// "line-" + sha256(LineDomain + canonical(GenesisBody)), so any change to the
// node set, policy or commitments yields a different line.
type GenesisBody struct {
	Name          string       `json:"name"`
	FoundedAt     int64        `json:"founded_at"`
	Nodes         []NodeRecord `json:"nodes"`
	InitialActive string       `json:"initial_active"`
	Policy        Policy       `json:"policy"`
	Commitments   []string     `json:"commitments,omitempty"`
}

// LeaseClaimBody claims the active-writer lease for one epoch. For epoch 1
// PrevLease is empty; for epoch > 1 it names the claim being succeeded.
// ExpiresAt is checked to equal the event timestamp plus TTLMs.
type LeaseClaimBody struct {
	Epoch     int64  `json:"epoch"`
	PrevLease string `json:"prev_lease,omitempty"`
	TTLMs     int64  `json:"ttl_ms"`
	ExpiresAt int64  `json:"expires_at"`
}

// LeaseReleaseBody voluntarily releases a claim so a successor can take over
// without waiting for the TTL. Only the claim's author may sign it.
type LeaseReleaseBody struct {
	Epoch  int64  `json:"epoch"`
	Lease  string `json:"lease"`
	Reason string `json:"reason,omitempty"`
}

// JournalSnapshot is a signed digest of the v4 session journals under a home,
// independent of where the home lives on disk. Paths are relative to the
// home's sessions/ root with forward slashes.
type JournalSnapshot struct {
	Files       []JournalFile `json:"files"`
	Digest      string        `json:"digest"`
	FileCount   int           `json:"file_count"`
	TotalBytes  int64         `json:"total_bytes"`
	TotalEvents int64         `json:"total_events"`
}

// JournalFile is one v4 journal artifact in a snapshot.
type JournalFile struct {
	Path                string `json:"path"`
	Bytes               int64  `json:"bytes"`
	Sha256              string `json:"sha256"`
	Events              int64  `json:"events"`
	LastSeq             int64  `json:"last_seq"`
	EventSequenceSha256 string `json:"event_sequence_sha256"`
}

// CheckpointBody seals one journal state under the writer's lease. The
// checkpoint lineage is the prev_checkpoint tree; two checkpoints sharing a
// parent are a fork.
type CheckpointBody struct {
	Epoch          int64           `json:"epoch"`
	Lease          string          `json:"lease"`
	PrevCheckpoint string          `json:"prev_checkpoint,omitempty"`
	Journal        JournalSnapshot `json:"journal"`
	Note           string          `json:"note,omitempty"`
	// Content binds this signed checkpoint to one immutable encrypted content
	// bundle (M17). Optional: M15 checkpoints seal digests only.
	Content *ContentRef `json:"content,omitempty"`
}

// NodeDescriptor is the public, unsigned descriptor published in the shared
// transport so a founder can authorize a peer by node ID. Signatures are
// verified against the genesis node list, never against this file.
type NodeDescriptor struct {
	Version      int    `json:"version"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	PublicKey    string `json:"public_key"`
	EncPublicKey string `json:"enc_public_key,omitempty"`
}

// NodeConfig is the local node.json: public identity plus local transport and
// line binding. The private seed lives in node.key beside it.
type NodeConfig struct {
	Version      int    `json:"version"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	PublicKey    string `json:"public_key"`
	EncPublicKey string `json:"enc_public_key,omitempty"`
	Shared       string `json:"shared"`
	Line         string `json:"line,omitempty"`
	CreatedAt    int64  `json:"created_at"`
	// RecoveredAt and AdoptOwnLog are set only by key restore. AdoptOwnLog lets
	// the next sync adopt this node's verified signed log from the transport
	// once, which a normal node is never allowed to do (M15 keeps the local own
	// log authoritative).
	RecoveredAt int64 `json:"recovered_at,omitempty"`
	AdoptOwnLog bool  `json:"adopt_own_log,omitempty"`
}

// NodeSummary is the node identity shown by status and results.
type NodeSummary struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Dir    string `json:"dir,omitempty"`
	Shared string `json:"shared,omitempty"`
}

// Branch describes one side of a fork. Preferred is a deterministic hint (for
// checkpoint forks, the branch under the higher lease epoch), never an
// automatic decision about truth.
type Branch struct {
	Event         string      `json:"event"`
	Author        string      `json:"author,omitempty"`
	AuthorName    string      `json:"author_name,omitempty"`
	Epoch         int64       `json:"epoch,omitempty"`
	Ts            int64       `json:"ts,omitempty"`
	JournalDigest string      `json:"journal_digest,omitempty"`
	Content       *ContentRef `json:"content,omitempty"`
}

// Fork is a deterministically named conflict: either two valid claims at one
// epoch ("lease"), or two or more checkpoints extending the same parent
// ("checkpoint-lineage").
type Fork struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Epoch     int64    `json:"epoch,omitempty"`
	Parent    string   `json:"parent,omitempty"`
	Events    []string `json:"events"`
	Branches  []Branch `json:"branches"`
	Preferred string   `json:"preferred,omitempty"`
	Detail    string   `json:"detail"`
}

// Fault is a signed event that violates the lease/line rules or cannot yet be
// resolved against the events this node holds. Faults block writes until the
// evidence is complete and/or the operator resolves the conflict.
type Fault struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Event  string `json:"event"`
	Author string `json:"author,omitempty"`
	Epoch  int64  `json:"epoch,omitempty"`
	Detail string `json:"detail"`
}

// LeaseView is the active-writer lease as computed from the event set.
type LeaseView struct {
	Epoch        int64  `json:"epoch"`
	Holder       string `json:"holder"`
	HolderName   string `json:"holder_name,omitempty"`
	ClaimEvent   string `json:"claim_event"`
	ClaimedAt    int64  `json:"claimed_at"`
	ExpiresAt    int64  `json:"expires_at"`
	Released     bool   `json:"released,omitempty"`
	ReleasedAt   int64  `json:"released_at,omitempty"`
	ReleaseEvent string `json:"release_event,omitempty"`
	Expired      bool   `json:"expired"`
	Active       bool   `json:"active"`
}

// CheckpointView is a validated checkpoint summary. Journal is populated for
// the status head only.
type CheckpointView struct {
	Event         string           `json:"event"`
	Author        string           `json:"author"`
	AuthorName    string           `json:"author_name,omitempty"`
	Epoch         int64            `json:"epoch"`
	Ts            int64            `json:"ts"`
	Prev          string           `json:"prev_checkpoint,omitempty"`
	JournalDigest string           `json:"journal_digest"`
	JournalFiles  int              `json:"journal_files"`
	JournalBytes  int64            `json:"journal_bytes"`
	JournalEvents int64            `json:"journal_events"`
	Note          string           `json:"note,omitempty"`
	Journal       *JournalSnapshot `json:"journal,omitempty"`
	Content       *ContentRef      `json:"content,omitempty"`
}

// State is the folded view of all verified events this node holds. Health is
// one of "ok", "forked", "faulted" or "uninitialized".
type State struct {
	Line          string           `json:"line"`
	LineName      string           `json:"line_name,omitempty"`
	Genesis       string           `json:"genesis,omitempty"`
	GenesisTs     int64            `json:"genesis_ts,omitempty"`
	InitialActive string           `json:"initial_active,omitempty"`
	Policy        *Policy          `json:"policy,omitempty"`
	Commitments   []string         `json:"commitments,omitempty"`
	Now           int64            `json:"now"`
	Events        int              `json:"events"`
	Authors       []string         `json:"authors,omitempty"`
	Lease         *LeaseView       `json:"lease,omitempty"`
	Heads         []CheckpointView `json:"heads,omitempty"`
	Head          *CheckpointView  `json:"head,omitempty"`
	Forks         []Fork           `json:"forks,omitempty"`
	Faults        []Fault          `json:"faults,omitempty"`
	Health        string           `json:"health"`
}

// Status is the read-only local view returned by `lin node status`.
type Status struct {
	Node          NodeSummary      `json:"node"`
	Shared        string           `json:"shared,omitempty"`
	Line          string           `json:"line,omitempty"`
	LineName      string           `json:"line_name,omitempty"`
	Genesis       string           `json:"genesis,omitempty"`
	GenesisTs     int64            `json:"genesis_ts,omitempty"`
	InitialActive string           `json:"initial_active,omitempty"`
	Policy        *Policy          `json:"policy,omitempty"`
	Commitments   []string         `json:"commitments,omitempty"`
	Authorized    bool             `json:"authorized"`
	Events        int              `json:"events"`
	Authors       []string         `json:"authors,omitempty"`
	Now           int64            `json:"now"`
	Lease         *LeaseView       `json:"lease,omitempty"`
	Heads         []CheckpointView `json:"heads,omitempty"`
	Head          *CheckpointView  `json:"head,omitempty"`
	Forks         []Fork           `json:"forks,omitempty"`
	Faults        []Fault          `json:"faults,omitempty"`
	Health        string           `json:"health"`
	Hint          string           `json:"hint,omitempty"`
}

// InitOptions configures `lin node init`.
type InitOptions struct {
	Dir           string
	Name          string
	Shared        string
	LineName      string
	Authorize     []string
	InitialActive string
	TTL           time.Duration
	Commitments   []string
	Now           time.Time
}

// InitResult is the result of `lin node init`.
type InitResult struct {
	Node     NodeSummary `json:"node"`
	Shared   string      `json:"shared"`
	Founder  bool        `json:"founder"`
	Line     string      `json:"line,omitempty"`
	LineName string      `json:"line_name,omitempty"`
	Genesis  string      `json:"genesis_event,omitempty"`
	Event    string      `json:"event,omitempty"`
	Hint     string      `json:"hint,omitempty"`
}

// SyncOptions configures `lin node sync`.
type SyncOptions struct {
	Dir    string
	Shared string
	Now    time.Time
}

// SyncResult reports one replication round.
type SyncResult struct {
	Status           *Status  `json:"status"`
	Pulled           []string `json:"pulled_authors,omitempty"`
	PeerBehind       []string `json:"peer_behind_authors,omitempty"`
	Mirrored         []string `json:"mirrored_authors,omitempty"`
	NewEvents        int      `json:"new_events"`
	SharedEvents     int      `json:"shared_events"`
	Published        bool     `json:"published"`
	PulledContent    []string `json:"pulled_content,omitempty"`
	MirroredContent  []string `json:"mirrored_content,omitempty"`
	MissingContent   []string `json:"missing_content,omitempty"`
	AdoptedOwnEvents int      `json:"adopted_own_events,omitempty"`
}

// ClaimOptions configures `lin node claim`.
type ClaimOptions struct {
	Dir    string
	Shared string
	TTL    time.Duration
	Now    time.Time
}

// ClaimResult reports a claim attempt. AlreadyActive is true when the caller
// already holds the unexpired lease and no event was appended.
type ClaimResult struct {
	Status        *Status    `json:"status"`
	Claimed       bool       `json:"claimed"`
	AlreadyActive bool       `json:"already_active,omitempty"`
	Event         string     `json:"event,omitempty"`
	Lease         *LeaseView `json:"lease,omitempty"`
}

// CheckpointOptions configures `lin node checkpoint`.
type CheckpointOptions struct {
	Dir       string
	Shared    string
	Home      string
	Note      string
	Now       time.Time
	Replicate bool
	// MemoryDB optionally names the living-memory store to snapshot; empty
	// looks for <home>/memory.sqlite3 then <home>/dsh-living-memory/memory.sqlite3.
	MemoryDB string
	// NoWorkspace excludes <home>/workspace from a replicated bundle.
	NoWorkspace bool
}

// CheckpointResult reports a sealed checkpoint.
type CheckpointResult struct {
	Status     *Status         `json:"status"`
	Event      string          `json:"event"`
	Checkpoint *CheckpointView `json:"checkpoint"`
	Content    *ContentRef     `json:"content,omitempty"`
}

// ReleaseOptions configures `lin node release`.
type ReleaseOptions struct {
	Dir    string
	Shared string
	Reason string
	Now    time.Time
}

// ReleaseResult reports a voluntary release.
type ReleaseResult struct {
	Status  *Status    `json:"status"`
	Event   string     `json:"event"`
	Lease   *LeaseView `json:"lease,omitempty"`
	Already bool       `json:"already_released,omitempty"`
}

// StatusOptions configures `lin node status`.
type StatusOptions struct {
	Dir string
	Now time.Time
}
