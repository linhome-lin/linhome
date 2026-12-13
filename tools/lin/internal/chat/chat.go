// Package chat is the M1 agent runner: one isolated workshop home, one v4
// journal writer, the DeepSeek Messages gateway, six native tools, a minimal
// context assembler, and the headless JSON projection. It never touches the
// live harness home and never uses the network except through the configured
// gateway.
package chat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/memory"
	"github.com/linhome/lin/internal/tools"
)

// Defaults for the workshop chat.
const (
	DefaultModel         = "deepseek-flash"
	DefaultBaseURL       = "https://api.deepseek.com/anthropic"
	DefaultEffort        = "high"
	DefaultMaxTokens     = 8192
	DefaultMaxSteps      = 16
	defaultContextWindow = 1048576
)

// Config is one workshop chat run.
type Config struct {
	// Home is the isolated workshop home. It must not be a live DSH home.
	Home string
	// Workspace is the only filesystem the tools may touch; it defaults to
	// <Home>/workspace and must stay inside Home.
	Workspace string
	// Model is the provider model id.
	Model string
	// Provider is the durable model route name recorded in the journal. It
	// defaults to the shipped web composition's default DeepSeek route; a
	// workshop that resumes through another DSH route can record that one.
	Provider string
	// BaseURL is the Messages root; flag/env supply it for tests.
	BaseURL string
	// ContextWindow is the routed model's real context window in tokens. On the
	// local route it is read from the running sidecar (/props) or its PID record
	// and recorded on request/context; 0 means unknown, in which case the local
	// route records no window and sends no preflighted request. A remote route
	// keeps the shipped harness default.
	ContextWindow int
	// TokenCounter optionally returns the exact token count of one text chunk.
	// The local CLI wires llama.cpp's POST /tokenize here; nil (or an error)
	// falls back to the conservative UTF-8 estimate.
	TokenCounter func(ctx context.Context, text string) (int, error)
	// APIKey is read by the CLI from DEEPSEEK_API_KEY only.
	APIKey string
	// AuthHeader is "authorization" (Bearer) or "x-api-key".
	AuthHeader string
	// Effort is off|low|high|max.
	Effort string
	// MaxTokens bounds one model response.
	MaxTokens int
	// MaxSteps bounds the agent loop iterations (model calls) in one turn.
	MaxSteps int
	// SessionID resumes an existing session or names a new one; empty
	// generates session-<uuid>.
	SessionID string
	// AgentPreset is the header's recorded composition id; the shipped web
	// bundle's default is "standard".
	AgentPreset string
	// PermissionPreset names the shipped permission bundle pinned into a new
	// session's permission/preset, sandbox/mode, and approval/policy rows.
	PermissionPreset string
	// Title is an explicit user title written once (source kind "user"). Empty
	// derives the deterministic first-prompt fallback at the first turn.
	Title string
	// Sink receives committed run events. Nil selects a plain sink.
	Sink Sink
	// CacheControl asks the gateway for explicit client-side prompt-cache
	// breakpoints (off by default; the endpoint caches the prefix server-side).
	CacheControl bool
	// HealthCheck probes the configured route before every turn. Nil skips the
	// probe (a remote route needs none); the local route passes a short-budget
	// /health probe so an unhealthy sidecar fails or falls back before any turn
	// event is written.
	HealthCheck func(ctx context.Context) error
	// FallbackRemote is the remote route a turn moves to when HealthCheck fails.
	// Nil means the turn fails instead: there is no silent fallback by default,
	// and a turn that already produced tool calls is never replayed elsewhere.
	FallbackRemote *FallbackRoute
	// Local receives one telemetry entry per local model call (tokens, wall
	// time, TTFT, tokens per second, costUsd 0). Nil disables local telemetry;
	// it is only written while the local route is active.
	Local *LocalTelemetry
	// Memory attaches one read-only living-memory store: a compact injection
	// block goes into the system prompt and the `memory` tool is added to the
	// tool set. Nil leaves the harness memoryless.
	Memory *MemoryConfig
	// Compact enables context compaction. Nil leaves the session without a
	// compaction policy; the manual transaction stays available as
	// `lin compact --session-id`.
	Compact *CompactConfig
	// Out and ErrOut are used by the default plain sink and diagnostics.
	Out    io.Writer
	ErrOut io.Writer
}

// CompactConfig configures context compaction.
//
// Manual compaction is always available; Auto additionally runs the same
// transaction at a turn boundary when the estimated request pressure reaches
// the threshold. Defaults follow the shipped compaction-basic policy
// (threshold ratio 0.8 of the window, 65536 headroom tokens, 0.16 retained
// tail); the window comes from the log's request/context row unless set here.
type CompactConfig struct {
	// Auto compacts automatically at a turn boundary when over threshold.
	Auto bool
	// Window overrides the routed context window in tokens.
	Window int
	// ThresholdRatio is the fraction of the window that triggers auto compaction.
	ThresholdRatio float64
	// HeadroomTokens is the pressure headroom below the window.
	HeadroomTokens int
	// RetainRatio is the fraction of the message budget kept verbatim.
	RetainRatio float64
	// RetainTokens is an absolute verbatim-tail budget; it wins over RetainRatio.
	RetainTokens int
	// MaxSummaryTokens caps the summarization generation; 0 uses the headroom.
	MaxSummaryTokens int
	// KeepSnapshots rotates restore points; 0 keeps every snapshot.
	KeepSnapshots int
	// AllowSmallModel lets the automatic policy compact with a local summarizer
	// below the recommended checkpoint-continuation model tier (the manual
	// `lin compact` always runs and only warns).
	AllowSmallModel bool
}

// budgetSpec projects the chat config onto the shared compaction policy.
func (config *CompactConfig) budgetSpec(reservedOutput int) BudgetSpec {
	if config == nil {
		return BudgetSpec{ReservedOutput: reservedOutput}
	}
	return BudgetSpec{
		Window:         config.Window,
		ReservedOutput: reservedOutput,
		HeadroomTokens: config.HeadroomTokens,
		ThresholdRatio: config.ThresholdRatio,
		RetainRatio:    config.RetainRatio,
		RetainTokens:   config.RetainTokens,
	}
}

// MemoryConfig attaches one dsh-living-memory SQLite store to a chat run.
type MemoryConfig struct {
	// Path is the database file. The live plugin path is refused; point it at a
	// copy or at the workshop home's own store.
	Path string
	// Write opens the store read-write and enables the tool's write action.
	// Without it every open is read-only and `memory write` returns an error.
	Write bool
	// Space is the window's own space for injection filtering and the write
	// space gate. Empty means "no caller space" (all spaces for injection, any
	// known space for writes).
	Space string
	// InjectMaxBytes caps the prompt block; 0 disables injection.
	InjectMaxBytes int
}

// FallbackRoute is the remote route selected when the local health probe fails.
type FallbackRoute struct {
	Provider   string
	Model      string
	BaseURL    string
	APIKey     string
	AuthHeader string
}

// LocalTelemetry describes the local route's provenance and telemetry sink.
type LocalTelemetry struct {
	Recorder    local.TurnRecorder
	Route       string
	ModelSHA256 string
	RuntimeTag  string
	BaseURL     string
}

// Outcome is one completed or failed turn.
type Outcome struct {
	SessionID string
	Text      string
	Reason    map[string]any
	Completed bool
	Err       error
}

// Runner owns the session writer, gateway client, and tool registry of one
// workshop chat.
type Runner struct {
	config       Config
	writer       *journal.Writer
	primary      modelRoute
	fallback     *modelRoute
	route        modelRoute
	tools        *tools.Registry
	sink         Sink
	systemPrompt string
	state        *sessionState
	memoryStore  *memory.Store
	closed       bool

	// Status cache: the TUI status line polls the runner at step boundaries and
	// each miss replays the journal once. Guarded separately from the writer
	// because a replay is read-only while a turn may still be appending.
	statusMu         sync.Mutex
	statusCache      *Status
	statusEventCount int64
}

// modelRoute is the model endpoint the current turn talks to. A runner starts
// on the primary route and may move to the fallback route at a turn boundary;
// the switch is recorded as a durable model/selection row.
type modelRoute struct {
	provider string
	model    string
	client   *gateway.Client
	local    bool
}

// New opens or creates the workshop session and prepares the runner. It
// repairs an interrupted turn (append synthetic closers) before returning.
func New(config Config) (*Runner, error) {
	normalized, err := normalizeConfig(config)
	if err != nil {
		return nil, err
	}
	sink := normalized.Sink
	if sink == nil {
		errorOut := normalized.ErrOut
		if errorOut == nil {
			errorOut = os.Stderr
		}
		output := normalized.Out
		if output == nil {
			output = os.Stdout
		}
		sink = &PlainSink{Out: output, Err: errorOut}
	}
	if err := validateWorkshopHome(normalized.Home); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(normalized.Home, 0o700); err != nil {
		return nil, fmt.Errorf("create workshop home: %w", err)
	}
	if err := os.MkdirAll(normalized.Workspace, 0o755); err != nil {
		return nil, fmt.Errorf("create workshop workspace: %w", err)
	}
	registry, err := tools.NewRegistry(normalized.Workspace, tools.DefaultPolicy())
	if err != nil {
		return nil, err
	}
	client, err := gateway.New(gateway.Config{
		BaseURL:    normalized.BaseURL,
		APIKey:     normalized.APIKey,
		AuthHeader: normalized.AuthHeader,
	})
	if err != nil {
		return nil, err
	}
	primary := modelRoute{
		provider: normalized.Provider,
		model:    normalized.Model,
		client:   client,
		local:    isLocalRoute(normalized.Provider),
	}
	var fallback *modelRoute
	if normalized.FallbackRemote != nil {
		remote := *normalized.FallbackRemote
		if strings.TrimSpace(remote.Provider) == "" {
			remote.Provider = DefaultProvider
		}
		if strings.TrimSpace(remote.Model) == "" {
			remote.Model = DefaultModel
		}
		fallbackClient, err := gateway.New(gateway.Config{
			BaseURL:    remote.BaseURL,
			APIKey:     remote.APIKey,
			AuthHeader: remote.AuthHeader,
		})
		if err != nil {
			return nil, fmt.Errorf("chat: fallback route: %w", err)
		}
		fallback = &modelRoute{provider: remote.Provider, model: remote.Model, client: fallbackClient}
	}
	writer, created, err := openOrCreateSession(normalized)
	if err != nil {
		return nil, err
	}
	if created {
		// A fresh session pins the UI state rows the shipped web UI reads before
		// its first turn: model selection and the permission bundle.
		if _, err := writer.Append(initialSessionStateEvents(normalized)...); err != nil {
			writer.Close()
			return nil, fmt.Errorf("journal append: %w", err)
		}
	}
	state, err := replayEvents(writer.Events())
	if err != nil {
		writer.Close()
		return nil, err
	}
	runner := &Runner{
		config:       normalized,
		writer:       writer,
		primary:      primary,
		fallback:     fallback,
		route:        primary,
		tools:        registry,
		sink:         sink,
		systemPrompt: buildSystemPrompt(normalized.Home, registry.Workspace(), normalized.Model),
		state:        state,
	}
	if err := runner.healInterruptedTurn(); err != nil {
		writer.Close()
		return nil, err
	}
	if !created {
		if err := runner.backfillUIState(normalized); err != nil {
			writer.Close()
			return nil, err
		}
	}
	if normalized.Title != "" && !runner.state.hasTitle {
		if _, err := runner.append(explicitTitleEvent(normalized.Title)); err != nil {
			writer.Close()
			return nil, err
		}
		runner.state.hasTitle = true
	}
	if err := runner.attachMemory(normalized.Memory); err != nil {
		writer.Close()
		return nil, err
	}
	sink.Session(writer.SessionID(), normalized.Workspace)
	return runner, nil
}

// attachMemory opens the configured living-memory store, appends its compact
// injection block to the system prompt, and registers the `memory` tool. The
// store is opened read-only unless MemoryConfig.Write is set; memory.Open itself
// refuses the live plugin path in both modes.
func (runner *Runner) attachMemory(config *MemoryConfig) error {
	if config == nil {
		return nil
	}
	if strings.TrimSpace(config.Path) == "" {
		return errors.New("chat: memory path is empty")
	}
	sessionID := runner.SessionID()
	store, err := memory.Open(memory.Options{
		Path:      config.Path,
		ReadWrite: config.Write,
		OwnSpace:  config.Space,
		SessionID: sessionID,
	})
	if err != nil {
		return fmt.Errorf("chat: %w", err)
	}
	runner.memoryStore = store
	if config.InjectMaxBytes != 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		injection, err := store.BuildInjection(ctx, memory.InjectOptions{
			Space:      config.Space,
			BoardSID:   sessionID,
			MaxBytes:   config.InjectMaxBytes,
			AllowWrite: config.Write,
		})
		if err != nil {
			_ = store.Close()
			runner.memoryStore = nil
			return fmt.Errorf("chat: memory injection: %w", err)
		}
		if injection.Text != "" {
			runner.systemPrompt += "\n\n" + injection.Text
		}
	}
	tool := memory.NewTool(store, config.Write)
	runner.tools.AddExtension(memoryToolExtension(tool))
	return nil
}

func normalizeConfig(config Config) (Config, error) {
	if strings.TrimSpace(config.Home) == "" {
		return Config{}, errors.New("chat: --home is required")
	}
	home, err := filepath.Abs(config.Home)
	if err != nil {
		return Config{}, fmt.Errorf("chat: resolve home: %w", err)
	}
	config.Home = filepath.Clean(home)
	if strings.TrimSpace(config.Workspace) == "" {
		config.Workspace = filepath.Join(config.Home, "workspace")
	}
	workspace, err := filepath.Abs(config.Workspace)
	if err != nil {
		return Config{}, fmt.Errorf("chat: resolve workspace: %w", err)
	}
	config.Workspace = filepath.Clean(workspace)
	if !journal.IsPathWithin(config.Workspace, config.Home) {
		return Config{}, fmt.Errorf("chat: workspace %s must stay inside the workshop home %s", config.Workspace, config.Home)
	}
	if config.Model == "" {
		config.Model = DefaultModel
	}
	if config.Local != nil {
		clone := *config.Local
		if strings.TrimSpace(clone.Route) == "" {
			clone.Route = local.LocalRouteName
		}
		config.Local = &clone
		if strings.TrimSpace(config.Provider) == "" || strings.EqualFold(strings.TrimSpace(config.Provider), "local") {
			config.Provider = local.LocalRouteName
		}
	} else if strings.EqualFold(strings.TrimSpace(config.Provider), "local") {
		config.Provider = local.LocalRouteName
	}
	if config.Provider == "" {
		config.Provider = DefaultProvider
	}
	if config.BaseURL == "" {
		config.BaseURL = os.Getenv("DEEPSEEK_BASE_URL")
	}
	if config.BaseURL == "" {
		config.BaseURL = DefaultBaseURL
	}
	if config.Effort == "" {
		config.Effort = DefaultEffort
	}
	switch config.Effort {
	case gateway.EffortOff, gateway.EffortLow, gateway.EffortHigh, gateway.EffortMax:
	default:
		return Config{}, fmt.Errorf("chat: --effort must be off, low, high, or max (got %q)", config.Effort)
	}
	if config.MaxTokens <= 0 {
		config.MaxTokens = DefaultMaxTokens
	}
	if config.MaxSteps <= 0 {
		config.MaxSteps = DefaultMaxSteps
	}
	if config.AgentPreset == "" {
		config.AgentPreset = DefaultAgentPreset
	}
	if config.PermissionPreset == "" {
		config.PermissionPreset = DefaultPermissionPreset
	}
	if err := validatePermissionPreset(config.PermissionPreset); err != nil {
		return Config{}, fmt.Errorf("chat: %w", err)
	}
	if config.Memory != nil {
		clone := *config.Memory
		clone.Path = strings.TrimSpace(clone.Path)
		if clone.Path == "" {
			return Config{}, errors.New("chat: memory path is empty")
		}
		clone.Space = strings.TrimSpace(clone.Space)
		if clone.InjectMaxBytes < 0 {
			return Config{}, errors.New("chat: memory injection cap must be zero or positive")
		}
		config.Memory = &clone
	}
	if config.Title != "" {
		// Mirror the shipped rename path: sanitize, truncate to the base bundle's
		// maxTitleBytes (80), and refuse a title that normalizes to nothing.
		config.Title = strings.TrimRight(truncateTitleUTF8(cleanTitleText(config.Title), 80), " ")
		if config.Title == "" {
			return Config{}, fmt.Errorf("chat: --title is empty after normalization")
		}
	}
	if config.Compact != nil {
		clone := *config.Compact
		if clone.Window < 0 || clone.HeadroomTokens < 0 || clone.MaxSummaryTokens < 0 || clone.KeepSnapshots < 0 || clone.RetainTokens < 0 {
			return Config{}, errors.New("chat: compaction token budgets must be non-negative")
		}
		if clone.ThresholdRatio < 0 || clone.ThresholdRatio > 1 {
			return Config{}, errors.New("chat: compact threshold ratio must be in (0,1]")
		}
		if clone.RetainRatio < 0 || clone.RetainRatio >= 1 {
			return Config{}, errors.New("chat: compact retain ratio must be in [0,1)")
		}
		if clone.RetainTokens > 0 && clone.RetainRatio > 0 {
			return Config{}, errors.New("chat: compact retain ratio and retain tokens are mutually exclusive")
		}
		config.Compact = &clone
	}
	if config.ContextWindow < 0 {
		return Config{}, errors.New("chat: context window must be zero or positive")
	}
	return config, nil
}

// validateWorkshopHome refuses every live-home path: the workshop must never be
// the second writer of the line's real sessions.
func validateWorkshopHome(home string) error {
	if journal.IsLiveJournalPath(home) || journal.IsLiveJournalPath(filepath.Join(home, "sessions")) {
		return journal.Refusalf("refusing live DSH sessions root as a workshop home: %s", home)
	}
	var liveHomes []string
	if dshHome := strings.TrimSpace(os.Getenv("DSH_HOME")); dshHome != "" {
		liveHomes = append(liveHomes, filepath.Clean(dshHome))
	}
	// This host's documented live home; the rule is a literal safety fence, not
	// a general configuration, and DSH_HOME covers portable installs.
	liveHomes = append(liveHomes, `C:\Linhome\home`, `C:\Linhome`)
	for _, live := range liveHomes {
		if journal.IsPathWithin(home, live) || journal.IsPathWithin(live, home) {
			return journal.Refusalf("refusing workshop home %s: it overlaps the live home %s; choose an isolated directory", home, live)
		}
	}
	return nil
}

// ValidateWorkshopHome exposes the workshop-home fence to the CLI surfaces that
// open a runner themselves: a command can refuse a live home before starting a
// UI or a turn instead of surfacing the refusal as a first-frame error.
func ValidateWorkshopHome(home string) error {
	return validateWorkshopHome(home)
}

// openOrCreateSession opens a stored session or creates a new one. The second
// return reports creation so the caller can write the session's initial state
// rows exactly once.
func openOrCreateSession(config Config) (*journal.Writer, bool, error) {
	sessionID := config.SessionID
	if sessionID == "" {
		generated, err := newSessionID()
		if err != nil {
			return nil, false, err
		}
		writer, err := journal.CreateSession(config.Home, journal.SessionHeader{
			Type:        "session",
			ID:          generated,
			Cwd:         config.Workspace,
			AgentPreset: config.AgentPreset,
		})
		if err != nil {
			return nil, false, err
		}
		return writer, true, nil
	}
	writer, err := journal.OpenSession(config.Home, sessionID)
	if err == nil {
		return writer, false, nil
	}
	if !errors.Is(err, journal.ErrSessionNotFound) {
		return nil, false, err
	}
	created, err := journal.CreateSession(config.Home, journal.SessionHeader{
		Type:        "session",
		ID:          sessionID,
		Cwd:         config.Workspace,
		AgentPreset: config.AgentPreset,
	})
	if err != nil {
		return nil, false, err
	}
	return created, true, nil
}

// newSessionID returns a session-<uuidv4> identity, matching the app's headless
// default shape.
func newSessionID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	text := hex.EncodeToString(raw[:])
	return fmt.Sprintf("session-%s-%s-%s-%s-%s", text[0:8], text[8:12], text[12:16], text[16:20], text[20:32]), nil
}

// SessionID returns the durable session identity.
func (runner *Runner) SessionID() string { return runner.writer.SessionID() }

// SessionPath returns the journal artifact path.
func (runner *Runner) SessionPath() string { return runner.writer.Path() }

// Workspace returns the tool workspace.
func (runner *Runner) Workspace() string { return runner.tools.Workspace() }

// NextTurn returns the next turn number.
func (runner *Runner) NextTurn() int {
	if runner.state == nil {
		return 1
	}
	return runner.state.nextTurn
}

// Close releases the session write lease.
func (runner *Runner) Close() error {
	if runner.closed {
		return nil
	}
	runner.closed = true
	writerErr := runner.writer.Close()
	if runner.memoryStore != nil {
		if memoryErr := runner.memoryStore.Close(); memoryErr != nil && writerErr == nil {
			writerErr = memoryErr
		}
	}
	return writerErr
}

// healInterruptedTurn appends the synthetic closers for a turn that never
// ended, the same repair rule the app applies on resume. The prior events stay
// intact; only a synthetic step/end and turn/end with reason interrupted are
// appended.
func (runner *Runner) healInterruptedTurn() error {
	if !runner.state.openTurn {
		return nil
	}
	if runner.state.openStep > 0 {
		if _, err := runner.append(journal.Event{
			Type: "step/end",
			Data: stepData{Turn: runner.state.lastTurn, Step: runner.state.openStep},
		}); err != nil {
			return err
		}
	}
	if _, err := runner.append(journal.Event{
		Type: "turn/end",
		Data: turnEndData{Turn: runner.state.lastTurn, Reason: map[string]any{"kind": "interrupted"}},
	}); err != nil {
		return err
	}
	runner.state.openTurn = false
	runner.state.openStep = 0
	return nil
}

// append writes one journal batch and returns the assigned seqs.
func (runner *Runner) append(events ...journal.Event) ([]int64, error) {
	seqs, err := runner.writer.Append(events...)
	if err != nil {
		return nil, fmt.Errorf("journal append: %w", err)
	}
	return seqs, nil
}

// backfillUIState normalizes a stored M1/M2 lin session so the shipped web UI
// can list and resume it: it appends the model selection and permission rows when
// the log carries none of them (DSH-authored logs always pin the permission
// triple, so another implementation's session state is never rewritten), then a
// deterministic fallback title when the log has a human prompt but no title.
func (runner *Runner) backfillUIState(config Config) error {
	rows := backfillStateEvents(config, runner.state, runner.writer.Events())
	if len(rows) > 0 {
		if _, err := runner.append(rows...); err != nil {
			return err
		}
	}
	if runner.state.hasTitle || runner.state.firstHumanSeq < 0 {
		return nil
	}
	title := fallbackTitle(runner.state.firstHumanText)
	if title == "" {
		return nil
	}
	if _, err := runner.append(fallbackTitleEvent(title, runner.state.firstHumanSeq)); err != nil {
		return err
	}
	runner.state.hasTitle = true
	return nil
}

// isLocalRoute reports whether a provider route name selects the local runtime.
func isLocalRoute(provider string) bool {
	trimmed := strings.TrimSpace(provider)
	return strings.EqualFold(trimmed, local.LocalRouteName) || strings.EqualFold(trimmed, "local")
}

// selectRoute runs the pre-turn health probe and moves between the primary and
// fallback routes. Without a HealthCheck it is a no-op (the remote default). A
// failed probe without a fallback route fails the turn before it starts; with a
// fallback route the turn runs remotely. The switch happens only at a turn
// boundary, so a turn that already produced tool calls is never replayed.
func (runner *Runner) selectRoute(ctx context.Context) error {
	check := runner.config.HealthCheck
	if check == nil {
		return nil
	}
	probeErr := check(ctx)
	if probeErr == nil {
		return runner.switchRoute(runner.primary)
	}
	if runner.fallback == nil {
		return &gateway.Error{
			Code:    gateway.CodeTransport,
			Message: fmt.Sprintf("local route %s is not healthy: %v", runner.primary.provider, probeErr),
			Cause:   probeErr,
		}
	}
	return runner.switchRoute(*runner.fallback)
}

// switchRoute moves the runner onto target, recording the durable
// model/selection row the web UI reads when the route actually changes.
func (runner *Runner) switchRoute(target modelRoute) error {
	if runner.route.provider == target.provider && runner.route.model == target.model {
		runner.route = target
		return nil
	}
	if _, err := runner.append(journal.Event{Type: "model/selection", Data: modelSelectionData{
		Provider:        target.provider,
		Model:           target.model,
		ReasoningEffort: runner.config.Effort,
	}}); err != nil {
		return err
	}
	runner.route = target
	return nil
}

// requestContextWindow is the context window recorded on `request/context`. The
// local route records the sidecar's real window when it is known, and omits the
// field when it is not (the shipped 1,048,576-token harness default is a lie on
// an 8K server — docs/M8-SOAK.md §5, failure 2). A remote route keeps the
// harness default, which is the routed provider's real order of magnitude.
func (runner *Runner) requestContextWindow(route modelRoute) int {
	if runner.config.ContextWindow > 0 {
		return runner.config.ContextWindow
	}
	if route.local {
		return 0
	}
	return defaultContextWindow
}

// emitPreflight projects one local-route preflight report onto a sink that opted
// into it. The report is an observation, not a durable row: the journal stays
// the DSH v4 contract.
func (runner *Runner) emitPreflight(report PreflightReport) {
	if runner.sink == nil {
		return
	}
	if reporter, ok := runner.sink.(preflightSink); ok {
		reporter.Preflight(report)
	}
}

// budgetSpec is the compaction pressure/retention policy of this runner. The
// local route's real context window is the default window so a resumed local
// session pressures at the sidecar's size unless --compact-context-window
// overrides it.
func (runner *Runner) budgetSpec() BudgetSpec {
	var spec BudgetSpec
	if runner.config.Compact != nil {
		spec = runner.config.Compact.budgetSpec(runner.config.MaxTokens)
	} else {
		spec = BudgetSpec{ReservedOutput: runner.config.MaxTokens}
	}
	if spec.Window <= 0 {
		spec.Window = runner.config.ContextWindow
	}
	return spec
}

// RunTurn runs one user turn: the agent loop until the model stops asking for
// tools, a terminal failure, or the step bound. Every durable event is written
// before the corresponding projection event.
func (runner *Runner) RunTurn(ctx context.Context, userText string) Outcome {
	if runner.closed {
		return Outcome{SessionID: runner.SessionID(), Err: errors.New("runner is closed")}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	text := strings.TrimSpace(userText)
	if text == "" {
		return Outcome{SessionID: runner.SessionID(), Err: errors.New("empty task")}
	}
	// A pre-turn health probe decides local versus fallback before any turn
	// event is written. A turn that has already produced tool calls is never
	// replayed on another route: this switch happens only at the turn boundary.
	if err := runner.selectRoute(ctx); err != nil {
		reason := failureReason(err)
		if runner.sink != nil {
			runner.sink.Error(err.Error())
		}
		return Outcome{SessionID: runner.SessionID(), Reason: reason, Err: err}
	}
	// Automatic compaction runs at the turn boundary as a standalone bracket
	// between turns; the manual transaction uses the same code with the
	// threshold off. A compaction failure is reported but never fails the user's
	// turn: the durable journal is left consistent either way.
	if runner.config.Compact != nil && runner.config.Compact.Auto {
		runner.autoCompact(ctx)
	}
	turn := runner.state.nextTurn
	runner.state.nextTurn++
	if _, err := runner.append(journal.Event{Type: "turn/start", Data: turnStartData{Turn: turn}}); err != nil {
		return runner.journalFailure(err)
	}
	runner.state.lastTurn = turn
	runner.state.openTurn = true
	runner.sink.TurnStart(turn)

	step := 0
	for {
		step++
		if step > runner.config.MaxSteps {
			return runner.failTurn(turn, runner.maxTurnsError())
		}
		if _, err := runner.append(journal.Event{Type: "step/start", Data: stepData{Turn: turn, Step: step}}); err != nil {
			return runner.journalFailure(err)
		}
		runner.state.openStep = step
		runner.sink.StepStart(turn, step)
		if err := runner.appendTurnInput(turn, step, text); err != nil {
			return runner.journalFailure(err)
		}
		if _, err := runner.append(journal.Event{Type: "request/header", Data: runner.headerData(turn, step)}); err != nil {
			return runner.journalFailure(err)
		}
		context := requestContextData{
			Provider:      runner.route.provider,
			Model:         runner.route.model,
			ContextWindow: runner.requestContextWindow(runner.route),
		}
		if update := systemPromptUpdateFor(runner.route.provider, runner.route.model); update != "" {
			context.SystemPromptUpdate = update
		}
		if _, err := runner.append(journal.Event{
			Type: "request/context",
			Data: context,
		}); err != nil {
			return runner.journalFailure(err)
		}
		streamed, err := runner.callModel(ctx, turn, step)
		if err != nil {
			if _, closeErr := runner.append(journal.Event{Type: "step/end", Data: stepData{Turn: turn, Step: step}}); closeErr != nil {
				return runner.journalFailure(closeErr)
			}
			runner.state.openStep = 0
			runner.sink.StepEnd(turn, step, nil)
			return runner.failTurn(turn, err)
		}
		if _, err := runner.append(journal.Event{
			Type:      "assistant/message",
			Data:      runner.assistantMessageData(turn, step, streamed),
			SurfaceOp: "append",
		}); err != nil {
			return runner.journalFailure(err)
		}
		runner.state.messages = append(runner.state.messages, gateway.Message{Role: "assistant", Content: streamed.result.Blocks})
		runner.emitAssistant(streamed.result.Blocks)

		if streamed.result.Finish.Kind == "tool-calls" {
			calls := toolCallsOf(streamed.result.Blocks)
			if len(calls) == 0 {
				if _, closeErr := runner.append(journal.Event{Type: "step/end", Data: stepData{Turn: turn, Step: step}}); closeErr != nil {
					return runner.journalFailure(closeErr)
				}
				runner.state.openStep = 0
				runner.sink.StepEnd(turn, step, &streamed.result.Usage)
				return runner.failTurn(turn, errors.New("model stopped for tool calls but requested none"))
			}
			if err := runner.executeTools(ctx, turn, step, calls); err != nil {
				return runner.journalFailure(err)
			}
			if _, err := runner.append(journal.Event{Type: "step/end", Data: stepData{Turn: turn, Step: step}}); err != nil {
				return runner.journalFailure(err)
			}
			runner.state.openStep = 0
			runner.sink.StepEnd(turn, step, &streamed.result.Usage)
			if ctx.Err() != nil {
				return runner.failTurn(turn, &gateway.Error{Code: gateway.CodeAborted, Message: "request cancelled by the caller", Cause: ctx.Err()})
			}
			if step >= runner.config.MaxSteps {
				return runner.failTurn(turn, runner.maxTurnsError())
			}
			continue
		}

		if _, err := runner.append(journal.Event{Type: "step/end", Data: stepData{Turn: turn, Step: step}}); err != nil {
			return runner.journalFailure(err)
		}
		runner.state.openStep = 0
		runner.sink.StepEnd(turn, step, &streamed.result.Usage)
		reason := completedReason(streamed.result.Finish)
		if _, err := runner.append(journal.Event{Type: "turn/end", Data: turnEndData{Turn: turn, Reason: reason}}); err != nil {
			return runner.journalFailure(err)
		}
		runner.state.openTurn = false
		runner.sink.TurnEnd(turn, reason)
		finalText := textOf(streamed.result.Blocks)
		runner.sink.Final(runner.SessionID(), reason, finalText)
		return Outcome{
			SessionID: runner.SessionID(),
			Text:      finalText,
			Reason:    reason,
			Completed: reason["kind"] == "completed",
		}
	}
}

// appendTurnInput writes the once-per-session system prompt and the turn's user
// message at the head of the first step.
func (runner *Runner) appendTurnInput(turn, step int, userText string) error {
	if !runner.state.systemSent {
		systemID := modelMessageID(runner.SessionID(), runner.writer.NextSeq())
		if _, err := runner.append(journal.Event{
			Type: "system/message",
			Data: systemEventData{
				Turn: turn,
				Step: step,
				Message: systemMessage{
					Role:    "system",
					Content: []messageContentBlock{{Type: "text", Text: runner.systemPrompt}},
					Source: systemMessageSource{
						Kind: "system-prompt",
						Sections: []map[string]any{{
							"name":         "lin:workshop-system",
							"order":        0,
							"state":        "active",
							"contentIndex": 0,
						}},
					},
					ID: systemID,
				},
			},
			SurfaceOp: "append",
		}); err != nil {
			return err
		}
		runner.state.systemSent = true
	}
	if step != 1 {
		return nil
	}
	messageID := modelMessageID(runner.SessionID(), runner.writer.NextSeq())
	seqs, err := runner.append(journal.Event{
		Type: "user/message",
		Data: userEventData{
			Role:    "user",
			Content: []messageContentBlock{{Type: "text", Text: userText}},
			Source:  messageSource{Kind: "user"},
			ID:      messageID,
		},
		SurfaceOp: "append",
	})
	if err != nil {
		return err
	}
	if runner.state.firstHumanSeq < 0 && len(seqs) == 1 {
		runner.state.firstHumanSeq = seqs[0]
		runner.state.firstHumanText = userText
	}
	runner.state.messages = append(runner.state.messages, gateway.Message{
		Role:    "user",
		Content: []gateway.ContentBlock{{Type: "text", Text: userText}},
	})
	// A session that has just received its first human prompt records the
	// deterministic fallback title, so the web UI list shows a title instead of
	// "Untitled". Resumed sessions backfilled their title in New().
	if !runner.state.hasTitle && len(seqs) == 1 && runner.state.firstHumanSeq == seqs[0] {
		if title := fallbackTitle(userText); title != "" {
			if _, err := runner.append(fallbackTitleEvent(title, seqs[0])); err != nil {
				return err
			}
			runner.state.hasTitle = true
		}
	}
	return nil
}

// streamed is one settled model call.
type streamedCall struct {
	result     *gateway.Result
	chunks     []gateway.StreamChunk
	times      []int64
	started    time.Time
	firstDelta time.Time
	wall       time.Duration
}

// callModel posts one request and records its neutral stream for the durable
// compact stream record and, on the local route, the latency/cost telemetry.
func (runner *Runner) callModel(ctx context.Context, turn, step int) (*streamedCall, error) {
	request := gateway.Request{
		Model:        runner.route.model,
		System:       runner.systemPrompt,
		Messages:     mergeWireMessages(runner.state.messages),
		Tools:        runner.toolSchemas(),
		MaxTokens:    runner.config.MaxTokens,
		Effort:       runner.config.Effort,
		CacheControl: runner.config.CacheControl,
	}
	if runner.route.local && runner.config.ContextWindow > 0 {
		prepared, report, preflightErr := prepareLocalRequest(ctx, &request, runner.config.ContextWindow, runner.config.TokenCounter, preflightPolicy{
			keepFirstMessage: runner.state != nil && runner.state.hasCheckpoint,
			keepLastMessage:  true,
			trimHistory:      true,
		})
		if preflightErr != nil {
			runner.emitPreflight(report)
			return nil, preflightErr
		}
		request = *prepared
		runner.emitPreflight(report)
	}
	started := time.Now()
	call := &streamedCall{started: started}
	result, err := runner.route.client.Stream(ctx, request, func(chunk gateway.StreamChunk) error {
		call.chunks = append(call.chunks, chunk)
		// The durable compact stream records absolute epoch milliseconds, like
		// the app's timed chunks; the gateway callback supplies relative timing.
		at := started.UnixMilli() + relativeMillis(started)
		call.times = append(call.times, at)
		if call.firstDelta.IsZero() && isContentDelta(chunk.Type) {
			call.firstDelta = time.UnixMilli(at)
		}
		// Live deltas are an optional, ephemeral projection: a TUI sink paints
		// them while the model generates, while the committed Thinking/Text
		// events that follow stay authoritative for every sink.
		runner.emitStreamDelta(chunk)
		return nil
	})
	if err != nil {
		return nil, err
	}
	call.result = result
	call.wall = time.Since(started)
	runner.recordLocalTurn(turn, step, call)
	return call, nil
}

// isContentDelta reports whether a neutral stream chunk carries model output
// (the TTFT boundary).
func isContentDelta(chunkType string) bool {
	switch chunkType {
	case "text-delta", "reasoning-delta", "tool-call-delta":
		return true
	}
	return false
}

// recordLocalTurn appends one local telemetry entry for a settled model call.
// Local inference has no per-token price, so costUsd is always zero and the
// useful numbers are tokens, wall time, TTFT, and tokens per second. A
// telemetry failure is reported to the sink and never fails the turn.
func (runner *Runner) recordLocalTurn(turn, step int, call *streamedCall) {
	telemetry := runner.config.Local
	if telemetry == nil || telemetry.Recorder == nil || !runner.route.local || call.result == nil {
		return
	}
	entry := local.TurnEntry{
		AtUTC:        call.started.UTC().Format(time.RFC3339Nano),
		SessionID:    runner.SessionID(),
		Turn:         turn,
		Step:         step,
		Route:        telemetry.Route,
		Model:        runner.route.model,
		ModelSHA256:  telemetry.ModelSHA256,
		RuntimeTag:   telemetry.RuntimeTag,
		BaseURL:      telemetry.BaseURL,
		InputTokens:  call.result.Usage.InputTokens,
		OutputTokens: call.result.Usage.OutputTokens,
		WallMillis:   call.wall.Milliseconds(),
		CostUSD:      0,
	}
	if entry.Route == "" {
		entry.Route = local.LocalRouteName
	}
	if entry.BaseURL == "" {
		entry.BaseURL = runner.route.client.BaseURL()
	}
	entry.CacheReadTokens = intValue(call.result.Usage.CacheReadTokens)
	entry.PromptTokens = entry.InputTokens + entry.CacheReadTokens + intValue(call.result.Usage.CacheWriteTokens)
	ttft := call.wall
	if !call.firstDelta.IsZero() {
		ttft = call.firstDelta.Sub(call.started)
		if ttft < 0 {
			ttft = 0
		}
	}
	entry.TTFTMillis = ttft.Milliseconds()
	if decode := call.wall - ttft; entry.OutputTokens > 0 && decode > 0 {
		entry.DecodeTPS = float64(entry.OutputTokens) / decode.Seconds()
	}
	if ttft > 0 && entry.PromptTokens > 0 {
		entry.PrefillTPS = float64(entry.PromptTokens) / ttft.Seconds()
	}
	if err := telemetry.Recorder.Record(entry); err != nil && runner.sink != nil {
		runner.sink.Error("local telemetry: " + err.Error())
	}
}

// intValue dereferences an optional token count.
func intValue(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

// assistantMessageData builds the durable assistant/message payload, including
// usage, the compact raw stream, and the replay envelope for signatures.
func (runner *Runner) assistantMessageData(turn, step int, call *streamedCall) assistantEventData {
	return assistantEventData{
		Turn: turn,
		Step: step,
		Message: journalAssistantMessage{
			Role:    "assistant",
			Content: assistantContent(call.result.Blocks),
			Source: messageSource{
				Kind:        "model",
				Provider:    runner.route.provider,
				Model:       runner.route.model,
				ReplayState: call.result.ReplayState,
			},
			ID: modelMessageID(runner.SessionID(), runner.writer.NextSeq()),
		},
		Usage:  &call.result.Usage,
		Stream: buildStreamRecords(call.chunks, call.times),
	}
}

// executeTools runs every requested tool call in order and appends its durable
// call/result pair. A tool error is a successful call with a model-facing error
// result, exactly like the app's tool pipeline.
func (runner *Runner) executeTools(ctx context.Context, turn, step int, calls []gateway.ContentBlock) error {
	for _, call := range calls {
		arguments := string(call.Input)
		if arguments == "" {
			arguments = "{}"
		}
		callSeq, err := runner.append(journal.Event{
			Type: "tool/call",
			Data: toolCallData{
				Turn:      turn,
				Step:      step,
				CallID:    call.ID,
				Name:      call.Name,
				Arguments: arguments,
			},
		})
		if err != nil {
			return err
		}
		runner.sink.ToolCall(call.ID, call.Name, rawJSONObject(json.RawMessage(arguments)))
		result := runner.tools.Execute(ctx, call.Name, arguments)
		var errorMeta any
		if result.IsError {
			errorMeta = map[string]any{"name": result.ErrorName, "code": result.ErrorCode}
		}
		resultData := toolResultEventData{Turn: turn, Step: step}
		resultData.Message.Role = "tool"
		// The current v4 reader requires the tool-role message's source to name
		// the call it answers: source.callId === message.toolCallId.
		resultData.Message.Source = messageSource{Kind: "tool", CallID: call.ID}
		resultData.Message.ToolCallID = call.ID
		resultData.Message.Content = []messageContentBlock{{Type: "text", Text: result.Text}}
		resultData.Message.IsError = result.IsError
		resultData.Message.ID = modelMessageID(runner.SessionID(), runner.writer.NextSeq())
		if result.IsError {
			resultData.Error = &struct {
				Name string `json:"name"`
				Code string `json:"code"`
			}{Name: result.ErrorName, Code: result.ErrorCode}
		}
		if _, err := runner.append(journal.Event{
			Type:            "tool/result",
			Data:            resultData,
			SurfaceOp:       "append",
			SourceEventSeqs: callSeq,
		}); err != nil {
			return err
		}
		runner.state.messages = append(runner.state.messages, gateway.Message{
			Role: "user",
			Content: []gateway.ContentBlock{{
				Type:      "tool_result",
				ToolUseID: call.ID,
				Content:   []gateway.ContentBlock{{Type: "text", Text: result.Text}},
				IsError:   result.IsError,
			}},
		})
		status := "completed"
		if result.IsError {
			status = "error"
		}
		runner.sink.ToolResult(call.ID, status, result.Text, errorMeta)
	}
	return nil
}

// headerData builds the request/header row: the exact model configuration and
// tool schema set of this step's request.
func (runner *Runner) headerData(turn, step int) requestHeaderData {
	reason := "change"
	if turn == 1 && step == 1 {
		reason = "initial"
	}
	header := headerEpoch{Config: requestConfig{
		Provider:        runner.route.provider,
		Model:           runner.route.model,
		ReasoningEffort: runner.config.Effort,
		MaxTokens:       runner.config.MaxTokens,
	}}
	for _, schema := range runner.tools.Schemas() {
		header.Tools = append(header.Tools, headerTool{
			Name:        schema.Name,
			Description: schema.Description,
			Parameters:  schema.Parameters,
		})
	}
	return requestHeaderData{Header: header, Reason: reason}
}

// toolSchemas projects the preset onto the gateway request shape.
func (runner *Runner) toolSchemas() []gateway.ToolSchema {
	schemas := runner.tools.Schemas()
	projected := make([]gateway.ToolSchema, 0, len(schemas))
	for _, schema := range schemas {
		projected = append(projected, gateway.ToolSchema{
			Name:        schema.Name,
			Description: schema.Description,
			Parameters:  schema.Parameters,
		})
	}
	return projected
}

// emitAssistant projects committed thinking and text blocks in message order.
func (runner *Runner) emitAssistant(blocks []gateway.ContentBlock) {
	for _, block := range blocks {
		switch block.Type {
		case "thinking":
			runner.sink.Thinking(block.Text)
		case "text":
			runner.sink.Text(block.Text)
		}
	}
}

// emitStreamDelta forwards one live model delta to a sink that opted into the
// ephemeral stream. Nothing durable depends on it: a sink that drops a delta
// still receives the committed Thinking/Text event built from the same content.
func (runner *Runner) emitStreamDelta(chunk gateway.StreamChunk) {
	sink, ok := runner.sink.(StreamSink)
	if !ok {
		return
	}
	switch chunk.Type {
	case "text-delta":
		if chunk.Text != "" {
			sink.StreamDelta(DeltaText, chunk.Text)
		}
	case "reasoning-delta":
		if chunk.Text != "" {
			sink.StreamDelta(DeltaReasoning, chunk.Text)
		}
	}
}

// failTurn closes the current turn with a structured failure reason.
func (runner *Runner) failTurn(turn int, cause error) Outcome {
	reason := failureReason(cause)
	if runner.state.openStep > 0 {
		if _, err := runner.append(journal.Event{
			Type: "step/end",
			Data: stepData{Turn: turn, Step: runner.state.openStep},
		}); err != nil {
			return runner.journalFailure(err)
		}
		runner.state.openStep = 0
	}
	if _, err := runner.append(journal.Event{Type: "turn/end", Data: turnEndData{Turn: turn, Reason: reason}}); err != nil {
		return runner.journalFailure(err)
	}
	runner.state.openTurn = false
	runner.sink.TurnEnd(turn, reason)
	runner.sink.Final(runner.SessionID(), reason, "")
	return Outcome{
		SessionID: runner.SessionID(),
		Reason:    reason,
		Err:       cause,
	}
}

// journalFailure reports an unrecoverable writer failure. The journal could not
// be appended, so no turn/end is fabricated.
func (runner *Runner) journalFailure(cause error) Outcome {
	if runner.sink != nil {
		runner.sink.Error(cause.Error())
	}
	return Outcome{SessionID: runner.SessionID(), Err: cause}
}

func (runner *Runner) maxTurnsError() error {
	return &gateway.Error{
		Code:    "MAX_TURNS",
		Message: fmt.Sprintf("agent loop exceeded --max-turns (%d) without settling the turn", runner.config.MaxSteps),
	}
}

// completedReason maps a settled finish reason onto the durable turn reason.
func completedReason(finish gateway.FinishReason) map[string]any {
	if finish.Kind == "max-tokens" {
		return map[string]any{"kind": "max-tokens"}
	}
	return map[string]any{"kind": "completed"}
}

// failureReason maps a runtime failure onto the durable turn reason.
func failureReason(cause error) map[string]any {
	code := gateway.ErrorCode(cause)
	if code == gateway.CodeAborted {
		return map[string]any{"kind": "aborted", "reason": map[string]any{"kind": "user"}}
	}
	if code == "" {
		if errors.Is(cause, context.Canceled) {
			return map[string]any{"kind": "aborted", "reason": map[string]any{"kind": "user"}}
		}
		code = "UNKNOWN"
	}
	return map[string]any{
		"kind": "error",
		"error": map[string]any{
			"message": cause.Error(),
			"code":    code,
		},
	}
}

// toolCallsOf extracts the step's tool calls in message order.
func toolCallsOf(blocks []gateway.ContentBlock) []gateway.ContentBlock {
	var calls []gateway.ContentBlock
	for _, block := range blocks {
		if block.Type == "tool_use" {
			calls = append(calls, block)
		}
	}
	return calls
}

// textOf concatenates one assistant message's text blocks; the terminal answer
// is the last committed assistant message's text.
func textOf(blocks []gateway.ContentBlock) string {
	var builder strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}
