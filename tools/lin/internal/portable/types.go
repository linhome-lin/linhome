// Package portable implements M25 — a data-only portable Linhome home:
// export a home's durable state (v4 journals, living memory, board state,
// anchors, adapter registry/pins/evidence, optional book list) into one
// self-describing bundle, verify it, install it on a new empty home, and check
// data continuity between a source/bundle and the restored target.
//
// It is deliberately not a live migration orchestrator: nothing here starts an
// agent, model, server or provider call, and no weight bytes, secrets,
// credentials, DPAPI material or medical files are ever exported. All writes
// stay under explicit non-live paths; the only read of a live home is an
// explicit, operator-confirmed --allow-live-source read that never writes the
// source. See docs/M25-PORTABLE-HOME.md.
package portable

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Bundle format constants. SchemaVersion is the manifest format generation;
// bundle layout is <bundle>/manifest.json + manifest.sha256 + home/.
const (
	SchemaVersion = 1

	// Kind identifies a portable-home manifest.
	Kind = "linhome-portable-home"
	// Tool is the command family recorded in manifests and import records.
	Tool = "lin home"
	// ToolVersion is the compatibility version recorded in bundles. It is the
	// journal package version so a bundle states which lin wrote it.
	// (Filled from journal.Version in util.go to avoid an import cycle in this
	// file's constants.)

	// ManifestFileName and ManifestSHAFileName are the two bundle-root files.
	ManifestFileName    = "manifest.json"
	ManifestSHAFileName = "manifest.sha256"
	// HomeDirName is the bundle subdirectory that holds home-relative files.
	HomeDirName = "home"
	// ImportRecordFileName is written into an imported target home (dotfile;
	// deliberately not part of any export allowlist).
	ImportRecordFileName = ".linhome-import.json"
	// ImportRecordKind identifies the import record.
	ImportRecordKind = "linhome-import-record"
	// WeightsPointerFileName is the optional data-only weight pointer inside
	// the bundle's adapters/ directory (--include-weights-metadata).
	WeightsPointerFileName = "weights-pointer.json"
	// WeightsPointerKind identifies a weights pointer file.
	WeightsPointerKind = "linhome-weights-pointer"

	// LineFileName is the optional line identity file in a home root.
	LineFileName = "line.json"
	// LineIdentitySchemaVersion is line.json's schema.
	LineIdentitySchemaVersion = 1

	// AdapterStoreDirName is the bundle-relative adapter store directory and
	// the default home-relative store name.
	AdapterStoreDirName = "adapters"
	// AdapterStoreAltDirName is the legacy alt home-relative store name.
	AdapterStoreAltDirName = "adapter-bank"
)

// File kinds recorded in Manifests and ScannedFiles.
const (
	KindLine            = "line"
	KindAnchor          = "anchor"
	KindBoard           = "board"
	KindMemory          = "memory"
	KindJournal         = "journal"
	KindAdapterRegistry = "adapter-registry"
	KindAdapterHistory  = "adapter-history"
	KindAdapterLog      = "adapter-route-log"
	KindAdapterManifest = "adapter-manifest"
	KindAdapterEvidence = "adapter-evidence"
	KindAdapterConfig   = "adapter-config"
	KindAdapterPointer  = "adapter-weights-pointer"
	KindBook            = "book-list"
)

// Caps for one bundle. They mirror the M17 content-bundle lab limits: the
// bundle is built and verified in memory, so a real home over these limits is
// refused with a classified error rather than silently truncated.
const (
	MaxFileBytes  = 64 << 20
	MaxTotalBytes = 256 << 20
	MaxFiles      = 10000
	MaxBookFiles  = 200
	MaxBookBytes  = 8 << 20
	MaxBookFile   = 2 << 20
)

// DefaultLockWait/DefaultLockStale mirror M24's bank lock: a short wait for a
// competing process, then a refusal; an orphaned lock older than stale is
// quarantined and taken over.
const (
	DefaultLockWait  = 2 * time.Second
	DefaultLockStale = 10 * time.Minute
)

// Manifest is manifest.json: the single table of contents for one portable
// home bundle. It is JSON, schemaVersion 1, and lists every home file with
// size and SHA-256 plus the continuity-relevant summaries. manifest.sha256
// carries the SHA-256 of the exact manifest.json bytes.
type Manifest struct {
	SchemaVersion int    `json:"schemaVersion"`
	Kind          string `json:"kind"`
	Tool          string `json:"tool"`
	ToolVersion   string `json:"toolVersion"`
	BundleID      string `json:"bundleId"`
	CreatedAt     string `json:"createdAt"`
	ExportedBy    string `json:"exportedBy,omitempty"`

	Source   SourceInfo `json:"source"`
	LineID   string     `json:"lineId"`
	Line     LineInfo   `json:"line"`
	Versions Versions   `json:"versions"`

	Counts Counts `json:"counts"`
	Files  []File `json:"files"`

	Anchors    Anchors          `json:"anchors"`
	Journal    JournalSummary   `json:"journal"`
	Memory     *MemorySummary   `json:"memory,omitempty"`
	Board      *BoardSummary    `json:"board,omitempty"`
	Adapters   *AdaptersSummary `json:"adapters,omitempty"`
	Books      *BooksSummary    `json:"books,omitempty"`
	Weights    WeightsInfo      `json:"weights"`
	Excluded   ExcludedInfo     `json:"excluded"`
	SecretScan SecretScan       `json:"secretScan"`
}

// SourceInfo records how the bundle was produced. Home is informational only
// (never used for restore); ReadOnlySource means the source overlapped a live
// home fence and was read under an explicit --allow-live-source gate.
type SourceInfo struct {
	Home           string `json:"home,omitempty"`
	ReadOnlySource bool   `json:"readOnlySource"`
	LiveFence      string `json:"liveFence,omitempty"`
	MemorySource   string `json:"memorySource,omitempty"`
	AdapterSource  string `json:"adapterSource,omitempty"`
}

// LineInfo is the line's portable identity. It comes from <home>/line.json
// when present, else it is derived from the identity anchors so a home without
// a line.json still has a stable, content-bound line id.
type LineInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
	Source    string `json:"source,omitempty"` // "line.json" | "derived-anchors" | "none"
}

// LineFile is the on-disk <home>/line.json shape.
type LineFile struct {
	SchemaVersion int    `json:"schemaVersion"`
	LineID        string `json:"lineId"`
	Name          string `json:"name,omitempty"`
	CreatedAt     string `json:"createdAt,omitempty"`
}

// Versions records the formats a bundle carries.
type Versions struct {
	Lin           string `json:"lin"`
	BundleFormat  int    `json:"bundleFormat"`
	JournalFormat int    `json:"journalFormat"`
	BoardSchema   int    `json:"boardSchema,omitempty"`
	MemorySchema  string `json:"memorySchema,omitempty"`
}

// File is one home-relative file in the manifest. Path always uses forward
// slashes and is relative to the bundle's home/ directory.
type File struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Bytes  int64  `json:"bytes"`
	Sha256 string `json:"sha256"`
}

// Counts is the manifest's cheap summary. Verify recomputes every field and
// refuses a mismatch, so a tampered count cannot pass silently.
type Counts struct {
	Files          int   `json:"files"`
	TotalBytes     int64 `json:"totalBytes"`
	JournalFiles   int   `json:"journalFiles"`
	JournalEntries int64 `json:"journalEntries"`
	JournalBytes   int64 `json:"journalBytes"`
	Sessions       int   `json:"sessions"`
	MemoryEntries  int   `json:"memoryEntries"`
	MemoryActive   int   `json:"memoryActive"`
	BoardState     int   `json:"boardState"`
	BoardNotes     int   `json:"boardNotes"`
	BoardSelf      int   `json:"boardSelf"`
	Adapters       int   `json:"adapters"`
	AdapterActive  int   `json:"adapterActive"`
	AnchorKeys     int   `json:"anchorKeys"`
	BookFiles      int   `json:"bookFiles"`
	BookEntries    int   `json:"bookEntries"`
}

// AnchorFile is one exported anchor file.
type AnchorFile struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	Sha256 string `json:"sha256"`
}

// Anchors summarizes the home's identity anchors. AGENTS.md is required for a
// portable home; LIN-ANCHORS* / PLAN.md / README.md are exported when present.
// IdentityKeys names the anchor keys continuity checks; BoardSelf records the
// M22 board self block when present.
type Anchors struct {
	Agents           *AnchorFile  `json:"agents,omitempty"`
	LinAnchors       []AnchorFile `json:"linAnchors,omitempty"`
	Plan             *AnchorFile  `json:"plan,omitempty"`
	Readme           *AnchorFile  `json:"readme,omitempty"`
	IdentityKeys     []string     `json:"identityKeys"`
	BoardSelf        bool         `json:"boardSelf"`
	BoardSelfSha256  string       `json:"boardSelfSha256,omitempty"`
	DerivedLineID    string       `json:"derivedLineId,omitempty"`
	DerivedAnchorSet string       `json:"derivedAnchorSet,omitempty"`
}

// SessionInfo is one journal file's session metadata.
type SessionInfo struct {
	Path                string `json:"path"`
	SessionID           string `json:"sessionId"`
	Project             string `json:"project"`
	Origin              string `json:"origin,omitempty"`
	Cwd                 string `json:"cwd,omitempty"`
	CreatedAt           int64  `json:"createdAt,omitempty"`
	Events              int64  `json:"events"`
	LastSeq             int64  `json:"lastSeq"`
	Bytes               int64  `json:"bytes"`
	Sha256              string `json:"sha256"`
	EventSequenceSha256 string `json:"eventSequenceSha256,omitempty"`
}

// JournalSummary covers every v4 journal under <home>/sessions. Digest is a
// stable SHA-256 over the sorted (path, sha256, events) list.
type JournalSummary struct {
	Files    int           `json:"files"`
	Events   int64         `json:"events"`
	Bytes    int64         `json:"bytes"`
	Digest   string        `json:"digest,omitempty"`
	Sessions []SessionInfo `json:"sessions"`
}

// MemorySourceFile records one raw source side file observed at snapshot time.
type MemorySourceFile struct {
	Name    string `json:"name"`
	Present bool   `json:"present"`
	Bytes   int64  `json:"bytes"`
}

// MemorySummary describes the consistent single-file living-memory snapshot in
// the bundle. LogicalDigest is a content digest over the living-memory data
// tables (memories, graph, boards), independent of SQLite page layout, so
// continuity is not confused by WAL bytes or a VACUUM re-layout.
type MemorySummary struct {
	Included      bool               `json:"included"`
	Path          string             `json:"path,omitempty"`
	Source        string             `json:"source,omitempty"` // "home" | "explicit"
	Mode          string             `json:"mode,omitempty"`   // "sqlite-vacuum-into"
	Bytes         int64              `json:"bytes"`
	Sha256        string             `json:"sha256,omitempty"`
	Integrity     string             `json:"integrity,omitempty"`
	Entries       int                `json:"entries"`
	Active        int                `json:"active"`
	Aged          int                `json:"aged"`
	Merged        int                `json:"merged"`
	Done          int                `json:"done"`
	Deleted       int                `json:"deleted"`
	OpenTodos     int                `json:"openTodos"`
	Essential     int                `json:"essential"`
	FTSRows       int                `json:"ftsRows"`
	Entities      int                `json:"entities"`
	Edges         int                `json:"edges"`
	Boards        int                `json:"boards"`
	NewestTS      string             `json:"newestTs,omitempty"`
	OldestTS      string             `json:"oldestTs,omitempty"`
	LogicalDigest string             `json:"logicalDigest"`
	SourceFiles   []MemorySourceFile `json:"sourceFiles,omitempty"`
}

// BoardSummary describes board-state.json (M19/M20/M22). SelfSha256 is a
// formatting-independent digest of the optional self block.
type BoardSummary struct {
	Path          string `json:"path"`
	Bytes         int64  `json:"bytes"`
	Sha256        string `json:"sha256"`
	SchemaVersion int    `json:"schemaVersion"`
	UpdatedAt     string `json:"updatedAt,omitempty"`
	Availability  string `json:"availability,omitempty"`
	Notes         int    `json:"notes"`
	Unread        int    `json:"unread"`
	Worklog       int    `json:"worklog"`
	SelfPresent   bool   `json:"selfPresent"`
	ReportPresent bool   `json:"reportPresent,omitempty"`
	AutoPresent   bool   `json:"autoPresent,omitempty"`
	SelfSha256    string `json:"selfSha256,omitempty"`
}

// AdapterBasePin is the frozen base pin an adapter bank/legacy store targets.
type AdapterBasePin struct {
	Model       string `json:"model"`
	Revision    string `json:"revision"`
	Hash        string `json:"hash,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// AdapterEntryPin is one adapter's continuity-relevant pins and hashes.
type AdapterEntryPin struct {
	ID                 string `json:"id"`
	Status             string `json:"status,omitempty"`
	EvalVerdict        string `json:"evalVerdict,omitempty"`
	EvalPassed         bool   `json:"evalPassed,omitempty"`
	AdapterModelSha256 string `json:"adapterModelSha256,omitempty"`
	ArtifactPath       string `json:"artifactPath,omitempty"`
	Legacy             bool   `json:"legacy,omitempty"`
}

// SkippedFile is one weight file deliberately left out of the bundle. Only
// path (store-relative), size and expected digest are recorded; no bytes.
type SkippedFile struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	Sha256 string `json:"sha256,omitempty"`
}

// AdaptersSummary covers the adapter bank registry, pins, selection and
// evidence files. Weight bytes are never included; --include-weights-metadata
// adds a data-only pointer file.
type AdaptersSummary struct {
	Included           bool              `json:"included"`
	StorePath          string            `json:"storePath,omitempty"`
	Source             string            `json:"source,omitempty"` // "home" | "explicit"
	Legacy             bool              `json:"legacy,omitempty"`
	RegistryPath       string            `json:"registryPath,omitempty"`
	RegistrySha256     string            `json:"registrySha256,omitempty"`
	Base               *AdapterBasePin   `json:"base,omitempty"`
	Entries            []AdapterEntryPin `json:"entries"`
	Active             []string          `json:"active,omitempty"`
	Mappings           map[string]string `json:"mappings,omitempty"`
	Sessions           map[string]string `json:"sessions,omitempty"`
	Files              int               `json:"files"`
	WeightsIncluded    bool              `json:"weightsIncluded"`
	WeightsMetadata    bool              `json:"weightsMetadata"`
	WeightsPointer     string            `json:"weightsPointer,omitempty"`
	SkippedWeightFiles []SkippedFile     `json:"skippedWeightFiles,omitempty"`
	SkippedOtherFiles  int               `json:"skippedOtherFiles,omitempty"`
	// Note states the weight limit plainly so a consumer of the manifest
	// cannot mistake pins for a runnable adapter store.
	Note string `json:"note,omitempty"`
}

// WeightsPointer is the optional data-only weight pointer file
// (adapters/weights-pointer.json). It never contains weight bytes.
type WeightsPointer struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Kind          string               `json:"kind"`
	Tool          string               `json:"tool"`
	ToolVersion   string               `json:"toolVersion"`
	CreatedAt     string               `json:"createdAt"`
	Note          string               `json:"note"`
	Base          *AdapterBasePin      `json:"base,omitempty"`
	Entries       []WeightPointerEntry `json:"entries"`
}

// WeightPointerEntry is one adapter's weight-file pointers (expected path,
// size and SHA-256 from its evidence) without the bytes.
type WeightPointerEntry struct {
	ID                 string          `json:"id"`
	ArtifactPath       string          `json:"artifactPath,omitempty"`
	AdapterModelSha256 string          `json:"adapterModelSha256,omitempty"`
	Base               *AdapterBasePin `json:"base,omitempty"`
	Files              []WeightFile    `json:"files"`
}

// WeightFile is one expected weight file (never included in a bundle).
type WeightFile struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes,omitempty"`
	Sha256 string `json:"sha256,omitempty"`
	Note   string `json:"note,omitempty"`
}

// BooksSummary covers the optional book list/index (BOOKS.*, books.json,
// books/ text/index files). Book bodies in binary formats are excluded.
type BooksSummary struct {
	Included bool     `json:"included"`
	Files    []string `json:"files,omitempty"`
	Bytes    int64    `json:"bytes"`
	Entries  int      `json:"entries,omitempty"`
	Note     string   `json:"note,omitempty"`
}

// WeightsInfo is the manifest-level statement about model weights.
type WeightsInfo struct {
	Included bool   `json:"included"`
	Metadata bool   `json:"metadata"`
	Pointer  string `json:"pointer,omitempty"`
	Note     string `json:"note"`
}

// ExcludedInfo states the export allowlist boundary: categories that are never
// exported, which of them were observed in the source, and the fixed note.
type ExcludedInfo struct {
	Categories []string `json:"categories"`
	Detected   []string `json:"detected,omitempty"`
	Note       string   `json:"note"`
}

// SecretScan is the manifest's secret-scan result. Findings counts only
// file/pattern names (never values); export refuses on any finding.
type SecretScan struct {
	ScannedFiles int      `json:"scannedFiles"`
	Rules        []string `json:"rules"`
	Findings     int      `json:"findings"`
	Note         string   `json:"note,omitempty"`
}

// SecretFinding is one detected secret-like file or content pattern. It names
// where and which rule matched; it never carries the matched text.
type SecretFinding struct {
	Path string `json:"path"`
	Rule string `json:"rule"`
}

// HomeState is what continuity and status compare. It is the manifest's
// state-bearing subset without the file list and bundle metadata.
type HomeState struct {
	Line     LineInfo         `json:"line"`
	Anchors  Anchors          `json:"anchors"`
	Journal  JournalSummary   `json:"journal"`
	Memory   *MemorySummary   `json:"memory,omitempty"`
	Board    *BoardSummary    `json:"board,omitempty"`
	Adapters *AdaptersSummary `json:"adapters,omitempty"`
	Books    *BooksSummary    `json:"books,omitempty"`
}

// ImportRecord is written as <target>/.linhome-import.json after a successful
// import. It is a local receipt, not an exportable home file.
type ImportRecord struct {
	SchemaVersion        int           `json:"schemaVersion"`
	Kind                 string        `json:"kind"`
	Tool                 string        `json:"tool"`
	ToolVersion          string        `json:"toolVersion"`
	ImportedAt           string        `json:"importedAt"`
	Operator             string        `json:"operator"`
	Target               string        `json:"target"`
	BundleManifestSha256 string        `json:"bundleManifestSha256"`
	BundleID             string        `json:"bundleId,omitempty"`
	LineID               string        `json:"lineId,omitempty"`
	FilesRestored        int           `json:"filesRestored"`
	BytesRestored        int64         `json:"bytesRestored"`
	Replaced             bool          `json:"replaced"`
	Backup               *ImportBackup `json:"backup,omitempty"`
	Note                 string        `json:"note,omitempty"`
}

// ImportBackup records the pre-import target backup created by --replace.
type ImportBackup struct {
	Path      string `json:"path"`
	CreatedAt string `json:"createdAt"`
	Files     int    `json:"files"`
	Bytes     int64  `json:"bytes"`
}

// ImportResult is the JSON/human result of `lin home import`.
type ImportResult struct {
	SchemaVersion        int    `json:"schemaVersion"`
	Kind                 string `json:"kind"`
	Tool                 string `json:"tool"`
	ToolVersion          string `json:"toolVersion"`
	Action               string `json:"action"`
	Bundle               string `json:"bundle"`
	Target               string `json:"target"`
	DryRun               bool   `json:"dryRun"`
	Operator             string `json:"operator,omitempty"`
	ImportedAt           string `json:"importedAt,omitempty"`
	BundleManifestSha256 string `json:"bundleManifestSha256"`
	BundleID             string `json:"bundleId,omitempty"`
	LineID               string `json:"lineId,omitempty"`
	FilesRestored        int    `json:"filesRestored"`
	BytesRestored        int64  `json:"bytesRestored"`
	Replaced             bool   `json:"replaced"`
	BackupPath           string `json:"backupPath,omitempty"`
	ImportRecordPath     string `json:"importRecordPath,omitempty"`
	ContinuityCommand    string `json:"continuityCommand,omitempty"`
	Message              string `json:"message"`
}

// ExportResult is the JSON/human result of `lin home export`.
type ExportResult struct {
	SchemaVersion      int      `json:"schemaVersion"`
	Kind               string   `json:"kind"`
	Tool               string   `json:"tool"`
	ToolVersion        string   `json:"toolVersion"`
	Action             string   `json:"action"`
	Bundle             string   `json:"bundle"`
	BundleID           string   `json:"bundleId"`
	LineID             string   `json:"lineId"`
	CreatedAt          string   `json:"createdAt"`
	Operator           string   `json:"exportedBy,omitempty"`
	ReadOnlySource     bool     `json:"readOnlySource"`
	LiveFence          string   `json:"liveFence,omitempty"`
	ManifestSHA256     string   `json:"manifestSha256"`
	Files              int      `json:"files"`
	TotalBytes         int64    `json:"totalBytes"`
	Counts             Counts   `json:"counts"`
	ExcludedCategories []string `json:"excludedCategories"`
	ExcludedDetected   []string `json:"excludedDetected,omitempty"`
	WeightsIncluded    bool     `json:"weightsIncluded"`
	WeightsMetadata    bool     `json:"weightsMetadata"`
	VerifyResult       string   `json:"verifyResult"`
	ContinuityCommand  string   `json:"continuityCommand"`
	Message            string   `json:"message"`
}

// VerifyIssue is one verification problem. Path is bundle/home-relative where
// applicable; Detail never includes secret values.
type VerifyIssue struct {
	Code   string `json:"code"`
	Path   string `json:"path,omitempty"`
	Detail string `json:"detail"`
}

// VerifyCheck is one named verification step.
type VerifyCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// VerifyReport is the result of `lin home verify`.
type VerifyReport struct {
	SchemaVersion   int             `json:"schemaVersion"`
	Kind            string          `json:"kind"`
	Tool            string          `json:"tool"`
	ToolVersion     string          `json:"toolVersion"`
	Action          string          `json:"action"`
	Bundle          string          `json:"bundle"`
	Result          string          `json:"result"` // PASS | FAIL
	ManifestSHA256  string          `json:"manifestSha256,omitempty"`
	ManifestMatches bool            `json:"manifestMatches"`
	BundleID        string          `json:"bundleId,omitempty"`
	LineID          string          `json:"lineId,omitempty"`
	CreatedAt       string          `json:"createdAt,omitempty"`
	FileCount       int             `json:"fileCount"`
	TotalBytes      int64           `json:"totalBytes"`
	Counts          Counts          `json:"counts"`
	WeightsIncluded bool            `json:"weightsIncluded"`
	WeightsMetadata bool            `json:"weightsMetadata"`
	Checks          []VerifyCheck   `json:"checks"`
	Issues          []VerifyIssue   `json:"issues,omitempty"`
	Warnings        []string        `json:"warnings,omitempty"`
	SecretFindings  []SecretFinding `json:"secretFindings,omitempty"`
	VerifiedAt      string          `json:"verifiedAt"`
}

// ContinuitySide identifies one compared side.
type ContinuitySide struct {
	Kind           string   `json:"kind"` // "home" | "bundle-home"
	Path           string   `json:"path,omitempty"`
	Bundle         string   `json:"bundle,omitempty"`
	LineID         string   `json:"lineId,omitempty"`
	JournalFiles   int      `json:"journalFiles"`
	JournalEntries int64    `json:"journalEntries"`
	MemoryEntries  int      `json:"memoryEntries"`
	BoardPresent   bool     `json:"boardPresent"`
	AdapterEntries int      `json:"adapterEntries"`
	AnchorKeys     []string `json:"anchorKeys,omitempty"`
}

// ContinuityCheck is one compared datum.
type ContinuityCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "match" | "diff"
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// IdentityAnchorReport states which identity anchors are present after the
// move and whether every anchor present before survived unchanged.
type IdentityAnchorReport struct {
	AgentsPresent     bool     `json:"agentsPresent"`
	AgentsSha256      string   `json:"agentsSha256,omitempty"`
	LinAnchorsPresent bool     `json:"linAnchorsPresent"`
	LinAnchorsSha256  string   `json:"linAnchorsSha256,omitempty"`
	BoardSelfPresent  bool     `json:"boardSelfPresent"`
	BoardSelfSha256   string   `json:"boardSelfSha256,omitempty"`
	Keys              []string `json:"keys"`
	AllPreserved      bool     `json:"allPreserved"`
}

// ContinuityReport is the result of `lin home continuity check`. Its Scope
// field and Note state plainly that this is data continuity only, not a claim
// of subjective identity or continuity of experience.
type ContinuityReport struct {
	SchemaVersion   int                  `json:"schemaVersion"`
	Kind            string               `json:"kind"`
	Tool            string               `json:"tool"`
	ToolVersion     string               `json:"toolVersion"`
	Action          string               `json:"action"`
	Scope           string               `json:"scope"`
	Result          string               `json:"result"` // PASS | DIFF
	Before          ContinuitySide       `json:"before"`
	After           ContinuitySide       `json:"after"`
	IdentityAnchors IdentityAnchorReport `json:"identityAnchors"`
	Checks          []ContinuityCheck    `json:"checks"`
	Diffs           []string             `json:"diffs,omitempty"`
	Note            string               `json:"note"`
	CheckedAt       string               `json:"checkedAt"`
}

// StatusReport is the result of `lin home status` (read-only inventory).
type StatusReport struct {
	SchemaVersion  int              `json:"schemaVersion"`
	Kind           string           `json:"kind"`
	Tool           string           `json:"tool"`
	ToolVersion    string           `json:"toolVersion"`
	Action         string           `json:"action"`
	Home           string           `json:"home"`
	ReadOnlySource bool             `json:"readOnlySource"`
	LiveFence      string           `json:"liveFence,omitempty"`
	Line           LineInfo         `json:"line"`
	Anchors        Anchors          `json:"anchors"`
	Journal        JournalSummary   `json:"journal"`
	Memory         *MemorySummary   `json:"memory,omitempty"`
	Board          *BoardSummary    `json:"board,omitempty"`
	Adapters       *AdaptersSummary `json:"adapters,omitempty"`
	Books          *BooksSummary    `json:"books,omitempty"`
	ImportRecord   *ImportRecord    `json:"importRecord,omitempty"`
	IdentityKeys   []string         `json:"identityKeys,omitempty"`
	Exportable     bool             `json:"exportable"`
	Warnings       []string         `json:"warnings,omitempty"`
	CheckedAt      string           `json:"checkedAt"`
}

// ExcludedCategories is the fixed allowlist-boundary statement recorded in
// every manifest.
func ExcludedCategories() []string {
	return []string{
		"credentials-secrets-tokens-dpapi",
		"medical",
		"adapter-weight-bytes",
		"book-bodies-binaries",
		"dsh-profiles-plugins",
		"recovery-snapshots",
		"workspace-project-files",
		"attachments-and-image-cache",
		"schedule-and-workspace-registries",
		"session-locks-and-transient-files",
		"dsh-session-projection-caches",
	}
}

// BundleNotes are the fixed human-readable notes embedded in manifests.
const (
	ExcludedNote    = "Allowlist export: only journals, a consistent memory snapshot, board state, anchors, adapter registry/pins/evidence and the optional book list are exported. Credentials, secrets, tokens, DPAPI material, medical files, weights, profiles, snapshots, workspace files, attachments, schedules and session caches are never exported."
	WeightsNote     = "No model weight bytes are in this bundle. The adapter registry, base pins, evidence and weight-file hashes travel; re-attach or re-fetch weight files separately before running an adapter. --include-weights-metadata adds only a pointer file."
	SecretNote      = "File names and selected decoded/plain content are scanned for secret-like patterns; findings are reported by path and rule and never carry the matched value. Export refuses on a finding. A zstd journal is decoded while scanning; compiled/binary or encrypted blobs cannot be inspected for secrets or medical content."
	ContinuityScope = "data continuity only: line id, anchors, board self, journals, living-memory content, adapter pins/selection and the optional book list. It does not and cannot prove subjective continuity, identity of experience, or that no other copy exists."
	ImportNote      = "Import verified the bundle, staged and re-hashed every file, then swapped the staged home into place. It did not start any agent, model, server or provider call. Verify data continuity with `lin home continuity check` before starting exactly one live line."
)

// lineIDPattern constrains line.json's lineId.
var lineIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{2,127}$`)

// validateLineID checks a line.json/derived line id.
func validateLineID(id string) error {
	if !lineIDPattern.MatchString(id) {
		return fmt.Errorf("lineId %q must match %s", id, lineIDPattern.String())
	}
	return nil
}

// anchorMaterial is the canonical byte string the derived line id binds:
// AGENTS.md plus any LIN-ANCHORS* files in sorted path order.
func anchorMaterial(agentsSha string, linAnchors []AnchorFile) string {
	var builder strings.Builder
	builder.WriteString("linhome-line-v1\n")
	builder.WriteString("AGENTS.md\n")
	builder.WriteString(agentsSha)
	builder.WriteString("\n")
	sorted := append([]AnchorFile(nil), linAnchors...)
	sort.Slice(sorted, func(left, right int) bool { return sorted[left].Path < sorted[right].Path })
	for _, anchor := range sorted {
		builder.WriteString(anchor.Path)
		builder.WriteString("\n")
		builder.WriteString(anchor.Sha256)
		builder.WriteString("\n")
	}
	return builder.String()
}

// deriveLineID computes the content-bound line id used when a home has no
// line.json. It binds AGENTS.md and any LIN-ANCHORS* files only, in sorted
// order, so a line id changes exactly when the identity anchors change.
func deriveLineID(agentsSha string, linAnchors []AnchorFile) string {
	return "lin-" + sha256Hex([]byte(anchorMaterial(agentsSha, linAnchors)))[:16]
}

// canonicalManifestBytes renders the canonical on-disk manifest.json:
// two-space indented JSON with a trailing newline. encoding/json sorts map
// keys and preserves struct field order, so the bytes are deterministic.
func canonicalManifestBytes(manifest *Manifest) ([]byte, error) {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("portable: marshal manifest: %w", err)
	}
	return append(data, '\n'), nil
}

// canonicalJSONBytes renders compact deterministic JSON for one value.
func canonicalJSONBytes(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return data, nil
}
