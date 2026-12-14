// Package doctor implements `lin doctor`: a read-only migration-readiness
// diagnostic for taking a Linhome/DSH home over with `lin`.
//
// The doctor never creates, modifies, or deletes a file under the home it
// inspects. Journals are decoded in memory; a living-memory database is
// inspected through a temporary copy created outside the home and every live
// home fence. It takes no write lease, starts no process, and makes no network
// call (the one loopback TCP connect is the live-port fence check).
package doctor

import (
	"context"
	"time"
)

// Tool identity and report vocabulary.
const (
	ToolName = "lin doctor"

	StatusPass = "PASS"
	StatusWarn = "WARN"
	StatusFail = "FAIL"

	ResultReady    = "READY"
	ResultNotReady = "NOT_READY"

	// GateShadow (the parallel read-only clock) needs only readable journals.
	GateShadow = "shadow"
	// GateHandover (handing one session to lin under the write lease) needs an
	// isolated home, a staged memory store, anchors, and a workable route.
	GateHandover = "handover"
	// GateCutover (lin as the default home surface) needs the operational
	// capabilities the live line uses: tools, schedules, subagents, jobs.
	GateCutover = "cutover"
)

// WritableMemoryTypes is the plugin's write vocabulary lin currently supports.
// The plugin store can hold other operative types (the live store holds
// "result" and "task" rows); lin reads and injects them but refuses to write
// them because the plugin's write gates do not describe them.
var WritableMemoryTypes = []string{"fact", "decision", "todo", "lesson"}

// NativeTools are the model-visible tools lin provides: six native tools plus
// the action-dispatched memory tool when a store is attached. `memory_write`,
// memory_context, schedule_*, vs_*, apply_patch and the rest of the live 54-tool
// surface are not part of it.
var NativeTools = []string{"pwsh", "read", "write", "edit", "grep", "glob", "memory"}

// Options configures one doctor run. The zero value of every optional field
// selects the production behavior; the seams exist so tests can be hermetic.
type Options struct {
	// Home is the harness home to inspect. Required.
	Home string
	// LocalCache is the local-runtime cache root to inspect. Empty resolves
	// `$LIN_LOCAL_CACHE`, else local.DefaultCacheRoot().
	LocalCache string
	// MemoryDB overrides memory-store discovery. It is the path lin would attach
	// with --memory-db (a copy, or a store already inside the target home).
	// Empty discovers `<home>/memory.sqlite3` and
	// `<home>/dsh-living-memory/memory.sqlite3`, falling back to the documented
	// external plugin store for reporting only.
	MemoryDB string
	// Port is the live DSH web port to probe. 0 uses local.LiveWebPort (5363).
	Port int
	// Now is a test seam for the report timestamp.
	Now func() time.Time

	// Test seams. A nil slice means "compute from the environment".
	LiveHomes         []string
	ExternalMemoryDBs []string
	PortListening     func(port int) bool
	LookPath          func(string) (string, error)
	RunCommand        func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// Report is the complete doctor result. `ReadOnly` is always true: the doctor
// has no write path into the home.
type Report struct {
	Tool        string    `json:"tool"`
	Version     string    `json:"version"`
	Home        string    `json:"home"`
	ReadOnly    bool      `json:"readOnly"`
	GeneratedAt string    `json:"generatedAt"`
	Result      string    `json:"result"`
	Readiness   int       `json:"readiness"`
	Score       float64   `json:"score"`
	Weight      float64   `json:"weight"`
	Gates       []Gate    `json:"gates"`
	Blockers    []Issue   `json:"blockers"`
	Warnings    []Issue   `json:"warnings"`
	Checks      []Check   `json:"checks"`
	Inventory   Inventory `json:"inventory"`
}

// Gate is one migration stage and the FAIL checks that block it.
type Gate struct {
	Stage    string   `json:"stage"`
	Label    string   `json:"label"`
	Ready    bool     `json:"ready"`
	Blockers []string `json:"blockers,omitempty"`
}

// Issue is a blocker or warning: a check that did not pass.
type Issue struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Gate       string `json:"gate"`
	Status     string `json:"status"`
	Detail     string `json:"detail"`
	Workaround string `json:"workaround,omitempty"`
}

// Check is one diagnostic result. Weight is its share of the readiness score;
// PASS earns the full weight, WARN half, FAIL zero. Gate is the earliest stage
// the check blocks when it fails.
type Check struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Status     string   `json:"status"`
	Weight     int      `json:"weight"`
	Gate       string   `json:"gate"`
	Detail     string   `json:"detail"`
	Evidence   []string `json:"evidence,omitempty"`
	Workaround string   `json:"workaround,omitempty"`
}

// Inventory is the read-only measured state of the home. It is deliberately
// wider than the pass/fail checks: it is the migration inventory an operator
// reads before deciding what to stage.
type Inventory struct {
	Sessions          SessionsInventory          `json:"sessions"`
	Memory            *MemoryInventory           `json:"memory,omitempty"`
	Schedules         SchedulesInventory         `json:"schedules"`
	Tools             ToolsInventory             `json:"tools"`
	Config            ConfigInventory            `json:"config"`
	Credentials       CredentialsInventory       `json:"credentials"`
	LocalRuntime      LocalRuntimeInventory      `json:"localRuntime"`
	LivePort          LivePortInventory          `json:"livePort"`
	WorkspaceRegistry WorkspaceRegistryInventory `json:"workspaceRegistry"`
}

// SessionsInventory summarises the v4 session journals under the home.
type SessionsInventory struct {
	Root              string            `json:"root"`
	Present           bool              `json:"present"`
	Projects          []string          `json:"projects,omitempty"`
	Total             int               `json:"total"`
	TopLevel          int               `json:"topLevel"`
	Subagents         int               `json:"subagents"`
	Events            int64             `json:"events"`
	Bytes             int64             `json:"bytes"`
	Torn              int               `json:"torn"`
	Corrupt           int               `json:"corrupt"`
	Verified          int               `json:"verified"`
	Resumable         int               `json:"resumable"`
	ResumableTopLevel int               `json:"resumableTopLevel"`
	SubagentHistory   int               `json:"subagentHistory"`
	Compactions       int               `json:"compactions"`
	SubagentCatalogs  int               `json:"subagentCatalogs"`
	JobRegistrations  int               `json:"jobRegistrations"`
	Presets           map[string]int    `json:"presets,omitempty"`
	Providers         map[string]int    `json:"providers,omitempty"`
	Models            map[string]int    `json:"models,omitempty"`
	TopLevelSessions  []TopLevelSession `json:"topLevelSessions,omitempty"`
	Failures          []string          `json:"failures,omitempty"`
}

// TopLevelSession is one top-level journal an operator could hand over.
type TopLevelSession struct {
	ID               string `json:"id"`
	Title            string `json:"title,omitempty"`
	Events           int64  `json:"events"`
	Bytes            int64  `json:"bytes"`
	Torn             bool   `json:"torn,omitempty"`
	Provider         string `json:"provider,omitempty"`
	Model            string `json:"model,omitempty"`
	Permission       string `json:"permission,omitempty"`
	ToolCalls        int    `json:"toolCalls"`
	NonNativeCalls   int    `json:"nonNativeCalls"`
	LinSafe          bool   `json:"linSafe"`
	SubagentChildren int    `json:"subagentChildren,omitempty"`
}

// ToolGroup is one group of non-native tool calls (vs_*, apply_patch, ...).
type ToolGroup struct {
	Group string `json:"group"`
	Calls int    `json:"calls"`
}

// HeaderInventory is the latest request/header seen in the journals.
type HeaderInventory struct {
	Session     string `json:"session"`
	Provider    string `json:"provider,omitempty"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	ToolCount   int    `json:"toolCount"`
	SchemaBytes int    `json:"schemaBytes,omitempty"`
}

// ToolsInventory compares the recorded tool calls with lin's tool surface.
type ToolsInventory struct {
	NativeTools            []string         `json:"nativeTools"`
	TotalCalls             int              `json:"totalCalls"`
	NativeCalls            int              `json:"nativeCalls"`
	NonNativeCalls         int              `json:"nonNativeCalls"`
	NativeCoveragePct      float64          `json:"nativeCoveragePct"`
	ByTool                 map[string]int   `json:"byTool,omitempty"`
	NonNativeGroups        []ToolGroup      `json:"nonNativeGroups,omitempty"`
	TopLevelNonNativeCalls int              `json:"topLevelNonNativeCalls"`
	LinSafeTopLevel        []string         `json:"linSafeTopLevel,omitempty"`
	LastRequestHeader      *HeaderInventory `json:"lastRequestHeader,omitempty"`
}

// MemoryInventory is one inspected living-memory store. Counts come from a
// read-only open of a temporary copy; the source file is never opened by SQLite.
type MemoryInventory struct {
	Path             string         `json:"path"`
	Location         string         `json:"location"` // home, external, supplied, missing
	Inspected        bool           `json:"inspected"`
	Error            string         `json:"error,omitempty"`
	Bytes            int64          `json:"bytes,omitempty"`
	WALBytes         int64          `json:"walBytes,omitempty"`
	SHMBytes         int64          `json:"shmBytes,omitempty"`
	Total            int            `json:"total,omitempty"`
	Active           int            `json:"active,omitempty"`
	Aged             int            `json:"aged,omitempty"`
	Merged           int            `json:"merged,omitempty"`
	Done             int            `json:"done,omitempty"`
	Deleted          int            `json:"deleted,omitempty"`
	Essential        int            `json:"essential,omitempty"`
	OpenTodos        int            `json:"openTodos,omitempty"`
	ByType           map[string]int `json:"byType,omitempty"`
	BySpace          map[string]int `json:"bySpace,omitempty"`
	FTSRows          int            `json:"ftsRows,omitempty"`
	Entities         int            `json:"entities,omitempty"`
	Edges            int            `json:"edges,omitempty"`
	Boards           int            `json:"boards,omitempty"`
	NewestTS         string         `json:"newestTs,omitempty"`
	OldestTS         string         `json:"oldestTs,omitempty"`
	UnsupportedTypes map[string]int `json:"unsupportedTypes,omitempty"`
	UnsupportedCount int            `json:"unsupportedCount,omitempty"`
	Schema           MemorySchema   `json:"schema"`
}

// MemorySchema is the plugin schema shape lin detected.
type MemorySchema struct {
	FTS              bool `json:"fts"`
	Entities         bool `json:"entities"`
	Edges            bool `json:"edges"`
	MemoriesEntities bool `json:"memoriesEntities"`
	Boards           bool `json:"boards"`
	Conflicts        bool `json:"conflicts"`
	Cooccurrence     bool `json:"cooccurrence"`
	Communities      bool `json:"communities"`
	Vectors          bool `json:"vectors"`
	OrganMeta        bool `json:"organMeta"`
	Columns          int  `json:"columns"`
}

// ScheduleTask is one active task in the schedule store.
type ScheduleTask struct {
	ID              string `json:"id"`
	Title           string `json:"title,omitempty"`
	Kind            string `json:"kind,omitempty"`
	TargetKind      string `json:"targetKind,omitempty"`
	TargetSession   string `json:"targetSession,omitempty"`
	TargetMissing   bool   `json:"targetMissing,omitempty"`
	ScheduledAt     string `json:"scheduledAt,omitempty"`
	LastDeliveredAt string `json:"lastDeliveredAt,omitempty"`
}

// SchedulesInventory is the decoded DSH schedule store (unit schedule v2).
type SchedulesInventory struct {
	Path          string         `json:"path"`
	Present       bool           `json:"present"`
	Unit          string         `json:"unit,omitempty"`
	Version       int            `json:"version,omitempty"`
	Total         int            `json:"total"`
	Active        int            `json:"active"`
	Ended         int            `json:"ended"`
	Other         int            `json:"other"`
	TargetMissing int            `json:"targetMissing"`
	ActiveTasks   []ScheduleTask `json:"activeTasks,omitempty"`
	ParseError    string         `json:"parseError,omitempty"`
}

// Profile is one DSH Cordis profile found under <home>/profiles.
type Profile struct {
	Name             string   `json:"name"`
	Bundles          []string `json:"bundles,omitempty"`
	ExternalFileDeps []string `json:"externalFileDeps,omitempty"`
	HasPackage       bool     `json:"hasPackage"`
	HasPatch         bool     `json:"hasPatch"`
	HasNodeModules   bool     `json:"hasNodeModules"`
}

// ConfigInventory is the home's non-session configuration surface.
type ConfigInventory struct {
	AgentsPath    string    `json:"agentsPath"`
	AgentsPresent bool      `json:"agentsPresent"`
	AgentsBytes   int64     `json:"agentsBytes,omitempty"`
	Profiles      []Profile `json:"profiles,omitempty"`
	ProfileRoot   string    `json:"profileRoot"`
}

// CredentialsInventory records credential-store presence and shape without ever
// reading a secret value into the report.
type CredentialsInventory struct {
	Path       string         `json:"path"`
	Present    bool           `json:"present"`
	Bytes      int64          `json:"bytes,omitempty"`
	Version    string         `json:"version,omitempty"`
	Records    int            `json:"records,omitempty"`
	Refs       []string       `json:"refs,omitempty"`
	ShapeValid bool           `json:"shapeValid"`
	EnvKeySet  bool           `json:"envKeySet"`
	Providers  map[string]int `json:"providers,omitempty"`
	Note       string         `json:"note,omitempty"`
}

// LocalModel is one pinned model's cache status (presence and size only; SHA-256
// verification is `lin local check`).
type LocalModel struct {
	Name         string `json:"name"`
	Path         string `json:"path"`
	Status       string `json:"status"`
	PinnedBytes  int64  `json:"pinnedBytes"`
	PresentBytes int64  `json:"presentBytes,omitempty"`
	Present      bool   `json:"present"`
}

// LocalRuntime is one runtime variant's cache status.
type LocalRuntime struct {
	Variant   string `json:"variant"`
	Asset     string `json:"asset"`
	Status    string `json:"status"`
	Pinned    bool   `json:"pinned"`
	Installed bool   `json:"installed"`
}

// LatestRun is the newest PID record found in the local cache.
type LatestRun struct {
	PID          int    `json:"pid"`
	BaseURL      string `json:"baseUrl,omitempty"`
	ModelPath    string `json:"modelPath,omitempty"`
	CtxSize      int    `json:"ctxSize,omitempty"`
	StartedAtUTC string `json:"startedAtUtc,omitempty"`
	RecordPath   string `json:"recordPath,omitempty"`
	Note         string `json:"note,omitempty"`
}

// GPUInfo is the GPU/CUDA state relevant to the local route. The local runtime
// ships a CPU build today; CUDA is registry data for the January GPU.
type GPUInfo struct {
	Detected bool   `json:"detected"`
	Name     string `json:"name,omitempty"`
	Memory   string `json:"memory,omitempty"`
	Note     string `json:"note,omitempty"`
}

// LocalRuntimeInventory is the local cache/GPU state.
type LocalRuntimeInventory struct {
	CacheRoot         string         `json:"cacheRoot"`
	DefaultCacheRoot  string         `json:"defaultCacheRoot,omitempty"`
	Present           bool           `json:"present"`
	CacheBytes        int64          `json:"cacheBytes,omitempty"`
	Models            []LocalModel   `json:"models,omitempty"`
	Runtimes          []LocalRuntime `json:"runtimes,omitempty"`
	Latest            *LatestRun     `json:"latest,omitempty"`
	GPU               GPUInfo        `json:"gpu"`
	AvailableRAMBytes int64          `json:"availableRamBytes,omitempty"`
	FenceOverlap      string         `json:"fenceOverlap,omitempty"`
	Note              string         `json:"note,omitempty"`
}

// LivePortInventory is the live DSH web port fence probe.
type LivePortInventory struct {
	Port      int    `json:"port"`
	Address   string `json:"address"`
	Listening bool   `json:"listening"`
}

// WorkspaceRegistryInventory is the DSH workspace registry cross-check.
type WorkspaceRegistryInventory struct {
	Path        string   `json:"path"`
	Present     bool     `json:"present"`
	Workspaces  int      `json:"workspaces"`
	DefaultID   string   `json:"defaultWorkspaceId,omitempty"`
	SessionRefs int      `json:"sessionRefs"`
	OnDisk      int      `json:"onDisk"`
	Missing     int      `json:"missing"`
	MissingRefs []string `json:"missingRefs,omitempty"`
	ParseError  string   `json:"parseError,omitempty"`
}
