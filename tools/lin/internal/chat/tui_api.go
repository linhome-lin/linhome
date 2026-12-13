package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/memory"
)

// This file is the TUI-facing seam of the runner. The line-oriented REPL and the
// terminal UI drive the same loop: one Runner per session, one committed event
// stream (Sink), the same journal, tools, gateway, and compaction transaction.
// Nothing here changes the durable rows the runner writes; it only exposes the
// state a live view needs (status, live stream deltas, route switching, manual
// compaction, history replay).
//
// The Sink interface is deliberately unchanged. Live model deltas are an
// optional capability (StreamSink) so the headless JSON projection and the plain
// sink keep their exact committed-only contracts.

// StreamSink is implemented by sinks that also want live, uncommitted model
// stream deltas. Deltas are ephemeral: they arrive while the model is generating
// and never correspond to a durable row. The committed Thinking/Text events that
// follow are authoritative, so a sink that drops a delta still paints the final
// text. The headless and plain sinks do not implement this interface.
type StreamSink interface {
	// StreamDelta receives one live delta. Kind is DeltaText or
	// DeltaReasoning; text is the delta payload.
	StreamDelta(kind, text string)
}

// Live stream delta kinds.
const (
	// DeltaText is assistant answer text.
	DeltaText = "text"
	// DeltaReasoning is assistant thinking text.
	DeltaReasoning = "reasoning"
)

// RouteSpec is one selectable model route for an open runner. The TUI binds a
// remote or a local route without reopening the session, so the journal, the
// write lease, and the replayed history stay the same object.
type RouteSpec struct {
	// Provider is the durable route name recorded in model/selection rows.
	Provider string
	// Model is the provider model id.
	Model string
	// BaseURL is the Messages API root.
	BaseURL string
	// APIKey is the remote credential; a local loopback route ignores it.
	APIKey string
	// AuthHeader is "authorization" (Bearer) or "x-api-key".
	AuthHeader string
	// Local is the local-route telemetry/provenance; nil disables local
	// telemetry.
	Local *LocalTelemetry
	// ContextWindow is the local route's real context window (the sidecar's
	// /props or PID-record ctxSize); 0 means unknown, which disables the local
	// preflight and omits the window from request/context.
	ContextWindow int
	// TokenCounter optionally returns the exact token count of one text chunk
	// (llama.cpp /tokenize); nil uses the conservative estimate.
	TokenCounter func(ctx context.Context, text string) (int, error)
	// HealthCheck probes the route before every turn; nil skips the probe.
	HealthCheck func(ctx context.Context) error
	// Fallback is the remote route a turn moves to when HealthCheck fails.
	Fallback *FallbackRoute
}

// BindRoute switches the route the next turn runs on. It records the durable
// model/selection row the web UI reads when the provider, model, or route
// actually changes, and it updates the pre-turn health probe and fallback
// policy together with the client. It must not be called while a turn is
// running; the TUI enforces that with its busy flag.
func (runner *Runner) BindRoute(spec RouteSpec) error {
	if runner == nil || runner.closed {
		return errors.New("chat: the runner is closed")
	}
	provider := strings.TrimSpace(spec.Provider)
	if provider == "" {
		provider = DefaultProvider
	}
	model := strings.TrimSpace(spec.Model)
	if model == "" {
		model = DefaultModel
	}
	baseURL := strings.TrimSpace(spec.BaseURL)
	apiKey := spec.APIKey
	localRoute := isLocalRoute(provider)
	if localRoute {
		if baseURL == "" {
			return errors.New("chat: the local route needs a loopback base URL")
		}
		if !gateway.IsLoopbackBaseURL(baseURL) {
			return fmt.Errorf("chat: --provider local needs a loopback --base-url (127.0.0.1 or localhost); got %q", baseURL)
		}
		// A local sidecar has no credential to send and the remote key is never
		// read for its turns.
		apiKey = ""
		provider = local.LocalRouteName
	} else {
		if baseURL == "" {
			baseURL = DefaultBaseURL
		}
		if strings.TrimSpace(apiKey) == "" && !gateway.IsLoopbackBaseURL(baseURL) {
			return errors.New("chat: the remote route needs DEEPSEEK_API_KEY for a non-loopback base URL")
		}
	}
	client, err := gateway.New(gateway.Config{BaseURL: baseURL, APIKey: apiKey, AuthHeader: spec.AuthHeader})
	if err != nil {
		return err
	}
	var fallback *modelRoute
	if spec.Fallback != nil {
		remote := *spec.Fallback
		if strings.TrimSpace(remote.Provider) == "" {
			remote.Provider = DefaultProvider
		}
		if strings.TrimSpace(remote.Model) == "" {
			remote.Model = DefaultModel
		}
		fallbackClient, fallbackErr := gateway.New(gateway.Config{
			BaseURL:    remote.BaseURL,
			APIKey:     remote.APIKey,
			AuthHeader: remote.AuthHeader,
		})
		if fallbackErr != nil {
			return fmt.Errorf("chat: fallback route: %w", fallbackErr)
		}
		fallback = &modelRoute{provider: remote.Provider, model: remote.Model, client: fallbackClient}
	}
	primary := modelRoute{provider: provider, model: model, client: client, local: localRoute}
	if err := runner.switchRoute(primary); err != nil {
		return err
	}
	runner.primary = primary
	runner.fallback = fallback
	runner.config.Provider = provider
	runner.config.Model = model
	runner.config.BaseURL = baseURL
	runner.config.APIKey = apiKey
	runner.config.Local = spec.Local
	runner.config.ContextWindow = spec.ContextWindow
	runner.config.TokenCounter = spec.TokenCounter
	runner.config.HealthCheck = spec.HealthCheck
	runner.config.FallbackRemote = spec.Fallback
	return nil
}

// SetModel changes the model id on the current route for subsequent turns and
// records the durable model/selection row. The provider and base URL are
// preserved.
func (runner *Runner) SetModel(model string) error {
	if runner == nil || runner.closed {
		return errors.New("chat: the runner is closed")
	}
	trimmed := strings.TrimSpace(model)
	if trimmed == "" {
		return errors.New("chat: model id is empty")
	}
	target := runner.primary
	target.model = trimmed
	if err := runner.switchRoute(target); err != nil {
		return err
	}
	runner.primary = target
	runner.config.Model = trimmed
	return nil
}

// CompactRunOptions selects the manual compaction entry point for an open
// session. The TUI owns the runner's write lease, so it compacts through the
// runner instead of opening a second Compactor.
type CompactRunOptions struct {
	// DryRun measures and selects without writing.
	DryRun bool
	// ThresholdGated makes the run a no-op below the pressure threshold (the
	// automatic policy). A manual run leaves it false.
	ThresholdGated bool
}

// Compact runs one compaction transaction over the open session. It uses the
// same engine as `lin compact` and `lin chat --compact-auto`; the caller's runner
// keeps the write lease, so the two entry points never contend.
func (runner *Runner) Compact(ctx context.Context, options CompactRunOptions) (*CompactionReport, error) {
	if runner == nil || runner.closed {
		return nil, errors.New("chat: the runner is closed")
	}
	mode := "manual"
	if options.ThresholdGated {
		mode = "auto"
	}
	if options.DryRun {
		mode = "dry-run"
	}
	return runner.CompactionOnce(ctx, compactionRunOptions{
		Mode:            mode,
		ThresholdGated:  options.ThresholdGated,
		DryRun:          options.DryRun,
		AllowSmallModel: runner.config.Compact != nil && runner.config.Compact.AllowSmallModel,
	})
}

// Memory returns the attached living-memory store, or nil when the run has none.
// The store is read-only unless the run was configured with MemoryConfig.Write;
// the TUI only reads it.
func (runner *Runner) Memory() *memory.Store {
	if runner == nil {
		return nil
	}
	return runner.memoryStore
}

// Events returns a snapshot of the session's committed rows (header excluded).
// It is the same view the runner replayed, and it is safe to call while a turn is
// running: the snapshot is the durable state at the moment of the call.
func (runner *Runner) Events() []journal.RawEvent {
	if runner == nil || runner.writer == nil {
		return nil
	}
	return runner.writer.Events()
}

// Status is the read-only snapshot the TUI status line paints. It is derived from
// the durable rows (a cached replay) plus the live runner configuration, so a
// resumed session shows the same numbers the next request would see.
type Status struct {
	SessionID   string
	SessionPath string
	Workspace   string
	Home        string

	Provider string
	Model    string
	Effort   string
	Local    bool

	NextTurn        int
	CompactionCount int
	AutoCompact     bool
	CompactRatio    float64

	ContextWindow   int
	EstimatedTokens int
	ThresholdTokens int
	PromptTokens    int
	OverThreshold   bool
	LastUsage       *gateway.Usage

	MemoryAttached bool
	MemoryPath     string
	MemoryWrite    bool
}

// Status snapshots the runner. Replaying the journal costs one pass over the
// session's rows, so the result is cached until the durable row count changes;
// the TUI polls it at step boundaries only.
func (runner *Runner) Status() Status {
	if runner == nil {
		return Status{}
	}
	runner.statusMu.Lock()
	defer runner.statusMu.Unlock()
	events := runner.writer.Events()
	// The snapshot is a pure function of the durable rows and the runner
	// configuration, so an unchanged row count serves the previous snapshot. The
	// TUI polls Status at step boundaries; replaying on every poll would be
	// O(events) per step.
	if runner.statusCache != nil && runner.statusEventCount == int64(len(events)) {
		return *runner.statusCache
	}
	status := Status{
		SessionID:   runner.SessionID(),
		SessionPath: runner.SessionPath(),
		Workspace:   runner.Workspace(),
		Home:        runner.config.Home,
	}
	state := runner.state
	if replayed, err := replayEvents(events); err == nil {
		state = replayed
	}
	if state != nil {
		status.NextTurn = state.nextTurn
		status.CompactionCount = state.compactionCount
		status.LastUsage = state.lastUsage
	}
	spec := runner.budgetSpec()
	if runner.config.Compact != nil {
		status.AutoCompact = runner.config.Compact.Auto
		status.CompactRatio = runner.config.Compact.ThresholdRatio
	}
	if status.CompactRatio <= 0 {
		status.CompactRatio = DefaultThresholdRatio
	}
	status.ContextWindow = defaultContextWindow
	if budget, err := resolveBudget(spec, state); err == nil {
		report := estimatePressure(state, runner.systemPrompt, runner.toolSchemas(), budget)
		status.ContextWindow = report.Window
		status.EstimatedTokens = report.EstimatedTokens
		status.ThresholdTokens = report.ThresholdTokens
		status.PromptTokens = report.ObservedPromptTokens
		status.OverThreshold = report.OverThreshold
	}
	status.Provider = runner.route.provider
	status.Model = runner.route.model
	status.Effort = runner.config.Effort
	status.Local = runner.route.local
	if runner.config.Memory != nil {
		status.MemoryAttached = runner.memoryStore != nil
		status.MemoryPath = runner.config.Memory.Path
		status.MemoryWrite = runner.memoryStore != nil && runner.config.Memory.Write
	}
	runner.statusCache = &status
	runner.statusEventCount = int64(len(events))
	return status
}
