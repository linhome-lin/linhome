package tui

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/local"
)

// runtimeContext owns the TUI's local-runtime state: the verified artifact cache,
// the local-route turn telemetry log, and the live PID-record lookup. It is
// created once per model and lazily opens the cache so a remote-only session
// never touches the local-runtime tree.
type runtimeContext struct {
	opts Options

	cacheOnce sync.Once
	cache     *local.Cache
	cacheErr  error

	turnLogOnce sync.Once
	turnLog     *local.TurnLog
	turnLogErr  error
}

// newRuntimeContext builds the local-runtime context for one TUI.
func newRuntimeContext(options Options) *runtimeContext {
	return &runtimeContext{opts: options}
}

// openCache returns the local-runtime cache root.
func (rt *runtimeContext) openCache() (*local.Cache, error) {
	rt.cacheOnce.Do(func() {
		root := strings.TrimSpace(rt.opts.LocalCacheRoot)
		if root == "" {
			root = local.DefaultCacheRoot()
		}
		rt.cache, rt.cacheErr = local.NewCache(root)
	})
	return rt.cache, rt.cacheErr
}

// recorder returns the local-route telemetry recorder, opening it once.
func (rt *runtimeContext) recorder() (local.TurnRecorder, error) {
	rt.turnLogOnce.Do(func() {
		cache, err := rt.openCache()
		if err != nil {
			rt.turnLogErr = err
			return
		}
		rt.turnLog, rt.turnLogErr = local.OpenTurnLog(cache)
	})
	if rt.turnLog == nil {
		return nil, rt.turnLogErr
	}
	return rt.turnLog, nil
}

// latestLiveRecord returns the newest local-runtime PID record whose process is
// still alive and still the recorded one.
func (rt *runtimeContext) latestLiveRecord() (*local.PIDRecord, error) {
	cache, err := rt.openCache()
	if err != nil {
		return nil, err
	}
	record := local.FindLatestLiveRecord(cache, local.OSInspector{})
	if record == nil {
		return nil, fmt.Errorf("no live local runtime recorded under %s", cache.Root())
	}
	return record, nil
}

// localRouteSpec builds the chat route for the local runtime: loopback base URL,
// the local route name, a /health pre-turn probe, and per-turn telemetry when a
// record carries the model/runtime provenance.
func (rt *runtimeContext) localRouteSpec(baseURL, model string, record *local.PIDRecord) chat.RouteSpec {
	spec := chat.RouteSpec{
		Provider: local.LocalRouteName,
		Model:    model,
		BaseURL:  baseURL,
		Fallback: rt.opts.Fallback,
	}
	if record != nil {
		if strings.TrimSpace(record.Alias) != "" {
			spec.Model = record.Alias
		}
		// The launcher recorded the window it started the server with; the
		// runner records and preflights against it (M9). The exact /tokenize
		// counter is wired here so a TUI route switch gets the same preflight as
		// the CLI.
		spec.ContextWindow = record.CtxSize
		spec.TokenCounter = tuiTokenCounter(baseURL)
	}
	if recorder, err := rt.recorder(); err == nil {
		telemetry := &chat.LocalTelemetry{
			Recorder: recorder,
			Route:    local.LocalRouteName,
			BaseURL:  strings.TrimRight(baseURL, "/"),
		}
		if record != nil {
			telemetry.ModelSHA256 = record.ModelSHA256
			telemetry.RuntimeTag = record.RuntimeTag
		}
		spec.Local = telemetry
	}
	probeURL := baseURL
	spec.HealthCheck = func(ctx context.Context) error {
		_, err := local.ProbeHealth(ctx, local.NewHTTPClient(), probeURL)
		return err
	}
	return spec
}

// tuiTokenCounter wires the running local sidecar's /tokenize endpoint into the
// runner's context preflight. A runtime without the endpoint returns an error
// and the preflight falls back to its conservative estimate.
func tuiTokenCounter(baseURL string) func(ctx context.Context, text string) (int, error) {
	client := &http.Client{Timeout: 60 * time.Second}
	return func(ctx context.Context, text string) (int, error) {
		count, available, err := local.CountTokens(ctx, client, baseURL, text)
		if err != nil {
			return 0, err
		}
		if !available {
			return 0, fmt.Errorf("the pinned local runtime does not expose POST /tokenize")
		}
		return count, nil
	}
}

// close releases what the context holds (nothing durable: the turn log is an
// append-only side file and the cache is a directory).
func (rt *runtimeContext) close() {}

// post offers one message to the program queue without blocking. Commands use it
// for progress reports while they run off the update loop.
func (m *Model) post(message tea.Msg) {
	if m == nil || m.queue == nil {
		return
	}
	select {
	case m.queue <- message:
	default:
	}
}

// localStatusCmd reads the latest local-runtime record and probes /health.
func (m *Model) localStatusCmd() tea.Cmd {
	return func() tea.Msg {
		cache, err := m.rt.openCache()
		if err != nil {
			return localActionResultMsg{action: "status", title: "local status", err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		status, err := local.InspectLatestRecord(ctx, cache, local.OSInspector{}, true)
		if err != nil {
			return localActionResultMsg{action: "status", title: "local status", err: err}
		}
		return localActionResultMsg{
			action: "status",
			title:  "local status",
			lines:  formatLocalStatus(status),
			record: status.Record,
		}
	}
}

// localStartCmd runs the pinned local-runtime start path: fetch/verify the smoke
// model, install/verify the CPU llama-server build, spawn it on a loopback port,
// wait for /health, and record the PID. All network access is the pinned artifact
// URLs; no provider is called.
func (m *Model) localStartCmd() tea.Cmd {
	report := func(text string) { m.post(localProgressMsg{text: text}) }
	cacheRoot := m.opts.LocalCacheRoot
	preset := m.opts.LocalModelPreset
	return func() tea.Msg {
		cache, err := m.rt.openCache()
		if err != nil {
			return localActionResultMsg{action: "start", title: "local start", err: err}
		}
		ctx := context.Background()
		spec, err := local.LookupModel(preset)
		if err != nil {
			return localActionResultMsg{action: "start", title: "local start", err: err}
		}
		report("resolving and verifying the pinned model " + spec.Name + " ...")
		fetched, err := local.FetchModel(ctx, spec, local.FetchOptions{
			Cache: cache,
			Progress: func(progress local.Progress) {
				if progress.Total > 0 {
					report(fmt.Sprintf("model download %.0f%% (%d/%d bytes)", progress.Percent, progress.Bytes, progress.Total))
					return
				}
				report(fmt.Sprintf("model download %d bytes", progress.Bytes))
			},
		})
		if err != nil {
			return localActionResultMsg{action: "start", title: "local start", err: err}
		}
		variant, err := local.LookupRuntimeVariant("cpu")
		if err != nil {
			return localActionResultMsg{action: "start", title: "local start", err: err}
		}
		report("verifying the pinned llama-server runtime " + variant.Name + " ...")
		installed, err := local.InstallRuntime(ctx, variant, local.InstallOptions{
			Cache: cache,
			Progress: func(progress local.Progress) {
				if progress.Total > 0 {
					report(fmt.Sprintf("runtime download %.0f%% (%d/%d bytes)", progress.Percent, progress.Bytes, progress.Total))
					return
				}
				report(fmt.Sprintf("runtime download %d bytes", progress.Bytes))
			},
		})
		if err != nil {
			return localActionResultMsg{action: "start", title: "local start", err: err}
		}
		modelPath := fetched.Path
		if modelPath == "" {
			modelPath = cache.ModelPath(spec)
		}
		modelSpec := spec
		report("starting llama-server on loopback ...")
		server, err := local.NewServer(local.ServerConfig{
			Cache:          cache,
			Model:          modelPath,
			ModelSpec:      &modelSpec,
			RuntimeTag:     installed.ReleaseTag,
			RuntimeVariant: variant.Name,
			HealthTimeout:  3 * time.Minute,
		})
		if err != nil {
			return localActionResultMsg{action: "start", title: "local start", err: err}
		}
		if err := server.Start(ctx); err != nil {
			return localActionResultMsg{action: "start", title: "local start", err: err}
		}
		if err := server.WaitHealthy(ctx); err != nil {
			return localActionResultMsg{action: "start", title: "local start", err: err}
		}
		record := server.Record()
		lines := []string{
			fmt.Sprintf("llama-server pid %d listening on %s", record.PID, record.BaseURL),
			fmt.Sprintf("model %s (%s) runtime %s", record.ModelPreset, record.ModelPath, record.RuntimeTag),
			fmt.Sprintf("logs %s", record.StdoutLog),
			"switch this session with /provider local",
			fmt.Sprintf("cache root %s (preset %s)", cacheRoot, preset),
		}
		return localActionResultMsg{action: "start", title: "local start", lines: lines, record: &record}
	}
}

// localStopCmd stops only the recorded, re-validated local runtime process.
func (m *Model) localStopCmd() tea.Cmd {
	return func() tea.Msg {
		cache, err := m.rt.openCache()
		if err != nil {
			return localActionResultMsg{action: "stop", title: "local stop", err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		result, err := local.StopRecorded(ctx, local.StopOptions{Cache: cache})
		if err != nil {
			return localActionResultMsg{action: "stop", title: "local stop", err: err}
		}
		lines := []string{fmt.Sprintf("pid %d stopped=%v reason=%s", result.PID, result.Stopped, result.Reason)}
		if result.Port > 0 {
			lines = append(lines, fmt.Sprintf("port %d free=%v", result.Port, result.PortFree))
		}
		return localActionResultMsg{action: "stop", title: "local stop", lines: lines}
	}
}

// formatLocalStatus renders one local status report.
func formatLocalStatus(status local.RecordStatus) []string {
	record := status.Record
	if record == nil {
		return []string{"no local runtime record; start it with /local start"}
	}
	lines := []string{
		fmt.Sprintf("pid %d  running=%v  port %d  portFree=%v", record.PID, status.Running, record.Port, status.PortFree),
		fmt.Sprintf("baseUrl %s  alias %s  preset %s", record.BaseURL, record.Alias, record.ModelPreset),
		fmt.Sprintf("runtime %s  ctx %d  threads %d", record.RuntimeTag, record.CtxSize, record.Threads),
		fmt.Sprintf("started %s", record.StartedAtUTC),
	}
	if status.IdentityError != "" {
		lines = append(lines, "identity: "+status.IdentityError)
	}
	if status.Health != nil {
		lines = append(lines, fmt.Sprintf("health: %s (%d ms)", status.Health.Status, status.Health.LatencyMS))
	} else if status.HealthError != "" {
		lines = append(lines, "health: "+status.HealthError)
	}
	return lines
}
