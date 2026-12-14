package node

// M17 content-replication types. See docs/M17-STAGE1.md for the format,
// key derivation, checkpoint binding and threat model.

const (
	// ContentBundleFormat/Version identify the encrypted transport object.
	ContentBundleFormat  = "lin-content-bundle"
	ContentBundleVersion = 1

	// ContentManifestFormat/Version identify the plaintext manifest inside a
	// bundle.
	ContentManifestFormat  = "lin-content-manifest"
	ContentManifestVersion = 1

	// KeyMetadataFormat/Version identify the public key metadata file carried
	// inside every bundle (never private key material).
	KeyMetadataFormat  = "lin-key-metadata"
	KeyMetadataVersion = 1

	// ContentDir is the content-bundle directory under the node directory
	// (local verified cache) and under the shared transport
	// (<shared>/content/<author>/<bundle-sha256>.linc).
	ContentDir = "content"

	// Replicated home paths that are not under sessions/ or workspace/.
	ContentFileKeyMetadata = "key-metadata.json"
	ContentFileAgents      = "AGENTS.md"
	ContentFileMemory      = "memory.sqlite3"

	// Content kinds recorded in the manifest.
	ContentKindJournal     = "journal"
	ContentKindMemory      = "memory"
	ContentKindAgents      = "agents"
	ContentKindWorkspace   = "workspace"
	ContentKindKeyMetadata = "key-metadata"

	// Stage 1 bounds: a bundle is built in memory and encrypted as one AEAD
	// message, so a single snapshot is capped. These are lab limits, not a
	// claim about a real home; raise them with a streaming format in a later
	// stage.
	MaxContentFileBytes  = 64 << 20
	MaxContentTotalBytes = 256 << 20
	MaxContentFiles      = 10000

	// ContentRefVersion is the content-reference format inside a checkpoint.
	ContentRefVersion = 1
)

// ContentRef is carried inside a signed checkpoint and binds the sealed journal
// snapshot to one immutable content bundle. A node that holds the checkpoint
// can verify the bundle's raw SHA-256, signature, header binding and (after
// decrypting) every file and the journal snapshot against it.
type ContentRef struct {
	FormatVersion     int    `json:"format_version"`
	BundleSha256      string `json:"bundle_sha256"`
	ManifestSha256    string `json:"manifest_sha256"`
	JournalDigest     string `json:"journal_digest"`
	FileCount         int    `json:"file_count"`
	TotalBytes        int64  `json:"total_bytes"`
	MemoryIncluded    bool   `json:"memory_included,omitempty"`
	WorkspaceIncluded bool   `json:"workspace_included,omitempty"`
}

// ContentMemorySource records one source side file of the living-memory store
// observed at snapshot time. The bundle itself carries a consistent
// single-file SQLite copy, not the raw side files.
type ContentMemorySource struct {
	Name    string `json:"name"`
	Bytes   int64  `json:"bytes"`
	Present bool   `json:"present"`
}

// ContentMemory records how the living-memory store was made consistent.
type ContentMemory struct {
	Mode           string                `json:"mode"`
	SourceFiles    []ContentMemorySource `json:"source_files"`
	SnapshotSha256 string                `json:"snapshot_sha256"`
	SnapshotBytes  int64                 `json:"snapshot_bytes"`
	Integrity      string                `json:"integrity"`
	Entries        int                   `json:"entries,omitempty"`
}

// ContentFile is one home-relative file in the manifest.
type ContentFile struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Bytes  int64  `json:"bytes"`
	Sha256 string `json:"sha256"`
}

// ContentManifest is the plaintext table of contents of a bundle. It lists
// every file, the full journal snapshot and (when present) the memory and
// workspace metadata. Its canonical bytes are hashed into the signed header.
type ContentManifest struct {
	Format            string          `json:"format"`
	Version           int             `json:"version"`
	Line              string          `json:"line"`
	Author            string          `json:"author"`
	CreatedAt         int64           `json:"created_at"`
	Journal           JournalSnapshot `json:"journal"`
	Files             []ContentFile   `json:"files"`
	FileCount         int             `json:"file_count"`
	TotalBytes        int64           `json:"total_bytes"`
	Memory            *ContentMemory  `json:"memory,omitempty"`
	AgentsIncluded    bool            `json:"agents_included,omitempty"`
	WorkspaceIncluded bool            `json:"workspace_included,omitempty"`
}

// ContentRecipient is one wrapped copy of the bundle content key.
type ContentRecipient struct {
	Node         string `json:"node"`
	EncPublicKey string `json:"enc_public_key"`
	Nonce        string `json:"nonce"`
	WrappedKey   string `json:"wrapped_key"`
}

// ContentHeader is the signed, cleartext part of a bundle. It carries public
// metadata and the key wraps; it never carries a private key, a content key or
// plaintext home data.
type ContentHeader struct {
	Format             string             `json:"format"`
	Version            int                `json:"version"`
	Line               string             `json:"line"`
	LineName           string             `json:"line_name,omitempty"`
	Author             string             `json:"author"`
	AuthorName         string             `json:"author_name,omitempty"`
	AuthorPublicKey    string             `json:"author_public_key"`
	AuthorEncPublicKey string             `json:"author_enc_public_key"`
	Epoch              int64              `json:"epoch,omitempty"`
	Lease              string             `json:"lease,omitempty"`
	PrevCheckpoint     string             `json:"prev_checkpoint,omitempty"`
	CreatedAt          int64              `json:"created_at"`
	JournalDigest      string             `json:"journal_digest"`
	JournalFiles       int                `json:"journal_files"`
	JournalBytes       int64              `json:"journal_bytes"`
	JournalEvents      int64              `json:"journal_events"`
	ManifestSha256     string             `json:"manifest_sha256"`
	FileCount          int                `json:"file_count"`
	TotalBytes         int64              `json:"total_bytes"`
	MemoryIncluded     bool               `json:"memory_included,omitempty"`
	WorkspaceIncluded  bool               `json:"workspace_included,omitempty"`
	Cipher             string             `json:"cipher"`
	Nonce              string             `json:"nonce"`
	Recipients         []ContentRecipient `json:"recipients"`
}

// ContentBundle is the transport object written to content/<author>/<sha>.linc.
type ContentBundle struct {
	Header     ContentHeader `json:"header"`
	Ciphertext string        `json:"ciphertext"`
	Signature  string        `json:"signature"`
}

// KeyIdentity is the public key metadata for one node. It is safe to replicate
// and is never derived from a private secret.
type KeyIdentity struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	PublicKey          string `json:"public_key"`
	EncPublicKey       string `json:"enc_public_key"`
	Ed25519Fingerprint string `json:"ed25519_fingerprint,omitempty"`
	EncFingerprint     string `json:"enc_fingerprint,omitempty"`
}

// KeyMetadata is written as key-metadata.json inside every bundle. It records
// public keys, fingerprints and line binding only; node.key is never included.
type KeyMetadata struct {
	Format          string        `json:"format"`
	Version         int           `json:"version"`
	Line            string        `json:"line"`
	LineName        string        `json:"line_name,omitempty"`
	Genesis         string        `json:"genesis,omitempty"`
	Author          KeyIdentity   `json:"author"`
	AuthorizedNodes []KeyIdentity `json:"authorized_nodes"`
	GeneratedAt     int64         `json:"generated_at"`
	Note            string        `json:"note,omitempty"`
}

// ContentListOptions configures `lin node content list`.
type ContentListOptions struct {
	Dir    string
	Shared string
	Now    int64
}

// ContentListEntry is one valid checkpoint carrying content, with local/shared
// cache availability.
type ContentListEntry struct {
	Checkpoint    string      `json:"checkpoint"`
	Author        string      `json:"author"`
	AuthorName    string      `json:"author_name,omitempty"`
	Epoch         int64       `json:"epoch"`
	Ts            int64       `json:"ts"`
	Prev          string      `json:"prev_checkpoint,omitempty"`
	Head          bool        `json:"head"`
	Content       *ContentRef `json:"content"`
	LocalCached   bool        `json:"local_cached"`
	SharedPresent bool        `json:"shared_present"`
}

// ContentListResult is the read-only content inventory.
type ContentListResult struct {
	Node    NodeSummary        `json:"node"`
	Line    string             `json:"line,omitempty"`
	Shared  string             `json:"shared,omitempty"`
	Health  string             `json:"health,omitempty"`
	Entries []ContentListEntry `json:"entries"`
}

// ContentMismatch explains one difference between a home and a checkpoint
// bundle.
type ContentMismatch struct {
	Path           string `json:"path"`
	Reason         string `json:"reason"`
	ExpectedSha256 string `json:"expected_sha256,omitempty"`
	ActualSha256   string `json:"actual_sha256,omitempty"`
	ExpectedBytes  int64  `json:"expected_bytes,omitempty"`
	ActualBytes    int64  `json:"actual_bytes,omitempty"`
}

// ContentVerifyOptions configures `lin node content verify`.
type ContentVerifyOptions struct {
	Dir        string
	Home       string
	Shared     string
	Checkpoint string
	Bundle     string
	Now        int64
}

// ContentVerifyResult compares an existing home with a signed checkpoint's
// content bundle without modifying either.
type ContentVerifyResult struct {
	Node           NodeSummary       `json:"node"`
	Home           string            `json:"home"`
	Checkpoint     string            `json:"checkpoint"`
	BundleSha256   string            `json:"bundle_sha256"`
	ManifestSha256 string            `json:"manifest_sha256"`
	JournalDigest  string            `json:"journal_digest"`
	OK             bool              `json:"ok"`
	JournalMatch   bool              `json:"journal_match"`
	CheckedFiles   int               `json:"checked_files"`
	Mismatches     []ContentMismatch `json:"mismatches,omitempty"`
	MissingFiles   []string          `json:"missing_files,omitempty"`
	ExtraFiles     []string          `json:"extra_files,omitempty"`
}

// ContentRestoreOptions configures `lin node content restore`.
type ContentRestoreOptions struct {
	Dir        string
	Out        string
	Shared     string
	Checkpoint string
	Bundle     string
	Replace    bool
	Now        int64
}

// ContentRestoreResult reports a verified restore. Out is the reconstructed
// home; Backup is the preserved previous home when --replace was used.
type ContentRestoreResult struct {
	Node              NodeSummary `json:"node"`
	Out               string      `json:"out"`
	Backup            string      `json:"backup,omitempty"`
	Checkpoint        string      `json:"checkpoint"`
	Author            string      `json:"author"`
	BundleSha256      string      `json:"bundle_sha256"`
	ManifestSha256    string      `json:"manifest_sha256"`
	JournalDigest     string      `json:"journal_digest"`
	Files             int         `json:"files"`
	Bytes             int64       `json:"total_bytes"`
	JournalFiles      int         `json:"journal_files"`
	JournalEvents     int64       `json:"journal_events"`
	MemoryRestored    bool        `json:"memory_restored"`
	WorkspaceRestored bool        `json:"workspace_restored"`
	Verified          bool        `json:"verified"`
	Hint              string      `json:"hint,omitempty"`
}
