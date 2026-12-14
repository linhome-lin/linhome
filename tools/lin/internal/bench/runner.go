package bench

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/mockllm"
)

// ChatFunc runs one `lin chat` turn in-process. The CLI passes runChatContext;
// tests can inject a fake. args are the `lin chat` options (without the "chat"
// word), stdin carries the task prompt.
type ChatFunc func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int

// Options configures one benchmark run.
type Options struct {
	TasksPath  string
	OutDir     string
	WorkDir    string
	Only       []string
	Categories []string
	Mock       bool
	LocalModel string
	LocalCache string
	CtxSize    int
	Threads    int
	Variant    string
	GPULayers  int
	// GPULayersSet distinguishes an explicit --gpu-layers 0 from "not supplied"
	// (a CUDA variant then defaults to all layers offloaded).
	GPULayersSet bool
	Temp         float64
	Seed         int
	Effort       string
	MaxTokens    int
	MaxTurns     int
	TimeoutSec   int
	BaseURL      string
	Model        string
	Provider     string
	AllowRemote  bool
	RunID        string
	Chat         ChatFunc
	Progress     io.Writer
}

// UsageError is a benchmark usage/configuration error (CLI exit code 2).
type UsageError struct{ Message string }

func (err *UsageError) Error() string { return err.Message }

// Usagef builds a UsageError.
func Usagef(format string, args ...any) error {
	return &UsageError{Message: fmt.Sprintf(format, args...)}
}

// IsUsage reports whether err is a benchmark usage error.
func IsUsage(err error) bool {
	var usage *UsageError
	return errors.As(err, &usage)
}

// activeProvider is the resolved brain for one run.
type activeProvider struct {
	kind    string
	route   string
	model   string
	baseURL string
	cache   string
	local   *startedLocal
	info    ProviderInfo
}

// Run executes the selected tasks and writes the JSON + Markdown report.
func Run(ctx context.Context, suite *Suite, opts Options) (*Report, error) {
	if opts.Chat == nil {
		return nil, Usagef("bench: no chat runner configured")
	}
	mode, err := resolveMode(opts)
	if err != nil {
		return nil, err
	}
	effort := opts.Effort
	if effort == "" {
		effort = suite.Defaults.Effort
	}
	if !validEffort(effort) {
		return nil, Usagef("bench: --effort must be off, low, high, or max (got %q)", effort)
	}
	maxTokens := opts.MaxTokens
	if maxTokens == 0 {
		maxTokens = suite.Defaults.MaxTokens
	}
	if maxTokens < 0 {
		return nil, Usagef("bench: --max-tokens must be positive")
	}
	maxTurns := opts.MaxTurns
	if maxTurns == 0 {
		maxTurns = suite.Defaults.MaxTurns
	}
	if maxTurns < 0 {
		return nil, Usagef("bench: --max-turns must be positive")
	}
	timeoutSec := opts.TimeoutSec
	if timeoutSec == 0 {
		timeoutSec = suite.Defaults.TimeoutSeconds
	}
	if timeoutSec < 0 {
		return nil, Usagef("bench: --timeout must be positive")
	}
	selected, err := selectTasks(suite, opts.Only, opts.Categories)
	if err != nil {
		return nil, err
	}
	partial := len(opts.Only) > 0 || len(opts.Categories) > 0

	root := RepositoryRoot()
	workBase := strings.TrimSpace(opts.WorkDir)
	if workBase == "" {
		if root != "" {
			workBase = filepath.Join(root, ".soak", "bench")
		} else {
			workBase = filepath.Join(".", ".soak", "bench")
		}
	}
	outBase := strings.TrimSpace(opts.OutDir)
	if outBase == "" {
		if root != "" {
			outBase = filepath.Join(root, "bench-results", "lin-brain")
		} else {
			outBase = filepath.Join(".", "bench-results", "lin-brain")
		}
	}
	workBase, err = local.SafePath(workBase, "bench work directory")
	if err != nil {
		return nil, err
	}
	outBase, err = local.SafePath(outBase, "bench report directory")
	if err != nil {
		return nil, err
	}
	provider, err := startProvider(ctx, mode, suite, opts, effort, maxTokens, maxTurns)
	if err != nil {
		return nil, err
	}
	provider.info.Effort = effort
	provider.info.MaxTokens = maxTokens
	provider.info.MaxTurns = maxTurns
	stopLocal := func() {
		if provider.local != nil {
			stopCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			if stopErr := provider.local.Stop(stopCtx); stopErr != nil {
				provider.info.StopError = stopErr.Error()
			}
		}
	}
	defer stopLocal()

	runID := strings.TrimSpace(opts.RunID)
	explicitRunID := runID != ""
	if runID == "" {
		runID = newRunID(mode, provider.model)
	} else {
		if !safeRunIDPattern.MatchString(runID) {
			return nil, Usagef("bench: --run-id %q must match %s", runID, safeRunIDPattern)
		}
	}
	if !explicitRunID {
		runID = uniqueRunID(workBase, runID)
	} else if directoryHasEntries(filepath.Join(workBase, runID)) {
		return nil, Usagef("bench: run id %q already exists under %s; pick another --run-id or remove that directory", runID, workBase)
	}
	runDir := filepath.Join(workBase, runID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return nil, fmt.Errorf("bench: create run directory: %w", err)
	}
	eventsRoot := filepath.Join(runDir, "tasks")
	if err := os.MkdirAll(eventsRoot, 0o755); err != nil {
		return nil, fmt.Errorf("bench: create events directory: %w", err)
	}

	var telemetryOffset int64
	if provider.kind == "local" {
		telemetryOffset = fileSize(filepath.Join(provider.cache, "logs", "local-turns.jsonl"))
	}

	startedAt := time.Now().UTC()
	results := make([]TaskResult, 0, len(selected))
	for index, task := range selected {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("bench: interrupted before task %q", task.ID)
		}
		result := runTask(ctx, suite, task, opts, provider, runDir, effort, maxTokens, maxTurns, timeoutSec)
		results = append(results, result)
		if opts.Progress != nil {
			passed := 0
			for _, check := range result.Checks {
				if check.Pass {
					passed++
				}
			}
			fmt.Fprintf(opts.Progress, "[%d/%d] %-26s %-7s checks %d/%d  %.1fs\n", index+1, len(selected), task.ID, strings.ToUpper(result.Status), passed, len(result.Checks), float64(result.DurationMs)/1000)
		}
	}
	finishedAt := time.Now().UTC()
	stopLocal()

	overall, categories := computeOverall(suite, results)
	gate := evaluateGate(suite, results, overall, categories, partial)
	report := &Report{
		SchemaVersion: SchemaVersion,
		Suite: SuiteRef{
			Name:           suite.Name,
			Version:        suite.Version,
			SHA256:         suite.SHA256,
			FixturesSHA256: suite.FixturesSHA256,
			TaskCount:      len(suite.Tasks),
			Path:           suite.Path,
		},
		Run: RunInfo{
			RunID:         runID,
			Mode:          mode,
			StartedAt:     startedAt,
			FinishedAt:    finishedAt,
			DurationMs:    finishedAt.Sub(startedAt).Milliseconds(),
			TasksSelected: len(selected),
			TasksTotal:    len(suite.Tasks),
			Partial:       partial,
			Only:          append([]string(nil), opts.Only...),
			Categories:    append([]string(nil), opts.Categories...),
			WorkDir:       runDir,
			OutDir:        outBase,
			RunDir:        runDir,
		},
		Provider:    provider.info,
		Environment: environmentInfo(root),
		GateConfig:  suite.Gate,
		Gate:        gate,
		Overall:     overall,
		Categories:  categories,
		Tasks:       results,
		Reference:   referenceInfo(mode, suite, opts, overall),
		Paths: ReportPaths{
			WorkDir:    runDir,
			OutDir:     outBase,
			EventsRoot: eventsRoot,
		},
	}
	if provider.kind == "local" {
		telemetry, telemetryErr := readTelemetrySince(filepath.Join(provider.cache, "logs", "local-turns.jsonl"), telemetryOffset)
		if telemetryErr == nil {
			report.Telemetry = telemetry
		} else {
			report.Notes = append(report.Notes, "local telemetry could not be read: "+telemetryErr.Error())
		}
	}
	report.Notes = append(report.Notes, runNotes(mode, suite)...)

	jsonPath, markdownPath, err := WriteReport(report, outBase, runID)
	if err != nil {
		return nil, err
	}
	report.Paths.ReportJSON = jsonPath
	report.Paths.ReportMD = markdownPath
	return report, nil
}

var safeRunIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,79}$`)

// resolveMode validates the mutually exclusive provider flags.
func resolveMode(opts Options) (string, error) {
	chosen := 0
	if opts.Mock {
		chosen++
	}
	if strings.TrimSpace(opts.LocalModel) != "" {
		chosen++
	}
	if strings.TrimSpace(opts.BaseURL) != "" {
		chosen++
	}
	if chosen == 0 {
		return "", Usagef("bench: choose one provider: --mock, --local-model <name>, or --base-url <url> --model <id>")
	}
	if chosen > 1 {
		return "", Usagef("bench: --mock, --local-model, and --base-url are mutually exclusive")
	}
	if opts.Mock {
		if opts.CtxSize != 0 || opts.Threads != 0 || strings.TrimSpace(opts.Variant) != "" || opts.GPULayers != 0 || opts.GPULayersSet {
			return "", Usagef("bench: --ctx/--threads/--variant/--gpu-layers only apply to --local-model")
		}
		return "mock", nil
	}
	if strings.TrimSpace(opts.LocalModel) != "" {
		if strings.TrimSpace(opts.BaseURL) != "" {
			return "", Usagef("bench: --local-model and --base-url are mutually exclusive")
		}
		return "local", nil
	}
	if strings.TrimSpace(opts.Model) == "" {
		return "", Usagef("bench: --base-url requires --model <id>")
	}
	if !gateway.IsLoopbackBaseURL(opts.BaseURL) {
		if !opts.AllowRemote {
			return "", Usagef("bench: refusing non-loopback --base-url %s without --allow-remote (no remote API spend by default)", opts.BaseURL)
		}
		if strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")) == "" {
			return "", Usagef("bench: remote route needs DEEPSEEK_API_KEY in the environment")
		}
	}
	return "remote", nil
}

// resolveLocalRuntime validates the local bench runtime choice and resolves its
// release tag and -ngl default: a CUDA variant without --gpu-layers offloads
// every layer (local.DefaultGPULayers), while the PrismML fork variants use the
// fork's own pinned tag. An explicit --gpu-layers 0 stays CPU-resident.
func resolveLocalRuntime(opts Options) (local.RuntimeVariant, int, error) {
	variantName := strings.TrimSpace(opts.Variant)
	if variantName == "" {
		variantName = "cpu"
	}
	variant, err := local.LookupRuntimeVariant(variantName)
	if err != nil {
		return local.RuntimeVariant{}, 0, err
	}
	if opts.GPULayers < 0 {
		return local.RuntimeVariant{}, 0, Usagef("bench: --gpu-layers must not be negative")
	}
	gpuLayers := opts.GPULayers
	if !opts.GPULayersSet && opts.GPULayers == 0 && variant.GPU {
		gpuLayers = local.DefaultGPULayers
	}
	return variant, gpuLayers, nil
}

// selectTasks applies --only and --categories while keeping suite order.
func selectTasks(suite *Suite, only, categories []string) ([]Task, error) {
	knownIDs := map[string]bool{}
	categoryKnown := map[string]bool{}
	for _, task := range suite.Tasks {
		knownIDs[task.ID] = true
	}
	for _, category := range suite.Categories {
		categoryKnown[category.Key] = true
	}
	onlySet := map[string]bool{}
	for _, id := range only {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if !knownIDs[id] {
			return nil, Usagef("bench: --only names unknown task %q", id)
		}
		onlySet[id] = true
	}
	categorySet := map[string]bool{}
	for _, key := range categories {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if !categoryKnown[key] {
			return nil, Usagef("bench: --categories names unknown category %q", key)
		}
		categorySet[key] = true
	}
	selected := make([]Task, 0, len(suite.Tasks))
	for _, task := range suite.Tasks {
		if len(onlySet) > 0 && !onlySet[task.ID] {
			continue
		}
		if len(categorySet) > 0 && !categorySet[task.Category] {
			continue
		}
		selected = append(selected, task)
	}
	if len(selected) == 0 {
		return nil, Usagef("bench: the filters selected no tasks")
	}
	return selected, nil
}

// startProvider resolves and starts the brain for one run.
func startProvider(ctx context.Context, mode string, suite *Suite, opts Options, effort string, maxTokens, maxTurns int) (*activeProvider, error) {
	switch mode {
	case "mock":
		return &activeProvider{
			kind:  "mock",
			route: "bench-mock",
			model: "mock-oracle",
			info: ProviderInfo{
				Kind: "mock", Route: "bench-mock", Model: "mock-oracle", MockScripted: true,
				Effort: effort, MaxTokens: maxTokens, MaxTurns: maxTurns,
			},
		}, nil
	case "local":
		cacheRoot := strings.TrimSpace(opts.LocalCache)
		if cacheRoot == "" {
			cacheRoot = local.DefaultCacheRoot()
		}
		cache, err := local.NewCache(cacheRoot)
		if err != nil {
			return nil, err
		}
		spec, err := local.LookupModel(opts.LocalModel)
		if err != nil {
			return nil, err
		}
		extra := make([]string, 0, 4)
		if opts.Temp >= 0 {
			extra = append(extra, "--temp", strconv.FormatFloat(opts.Temp, 'f', -1, 64))
		}
		if opts.Seed != 0 {
			extra = append(extra, "--seed", strconv.Itoa(opts.Seed))
		}
		ctxSize := opts.CtxSize
		if ctxSize < 0 {
			return nil, Usagef("bench: --ctx must not be negative")
		}
		if opts.Threads < 0 {
			return nil, Usagef("bench: --threads must not be negative")
		}
		variant, gpuLayers, runtimeErr := resolveLocalRuntime(opts)
		if runtimeErr != nil {
			return nil, runtimeErr
		}
		server, err := local.NewServer(local.ServerConfig{
			Cache:          cache,
			ModelSpec:      &spec,
			CtxSize:        ctxSize,
			Threads:        opts.Threads,
			GPULayers:      gpuLayers,
			Alias:          opts.LocalModel,
			RuntimeTag:     variant.ResolveTag(""),
			RuntimeVariant: variant.Name,
			ExtraArgs:      extra,
			HealthTimeout:  240 * time.Second,
		})
		if err != nil {
			return nil, err
		}
		if err := server.Start(ctx); err != nil {
			return nil, err
		}
		if err := server.WaitHealthy(ctx); err != nil {
			stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_ = server.Stop(stopCtx)
			cancel()
			return nil, fmt.Errorf("bench: local sidecar did not become healthy: %w", err)
		}
		record := server.Record()
		started := &startedLocal{server: server}
		info := ProviderInfo{
			Kind:           "local",
			Route:          local.LocalRouteName,
			Model:          opts.LocalModel,
			BaseURL:        record.BaseURL,
			LocalCacheRoot: cache.Root(),
			RuntimeTag:     record.RuntimeTag,
			RuntimeVariant: record.RuntimeVariant,
			ModelPreset:    record.ModelPreset,
			ModelSHA256:    record.ModelSHA256,
			ModelBytes:     record.ModelBytes,
			CtxSize:        record.CtxSize,
			Threads:        record.Threads,
			GPULayers:      record.GPULayers,
			PID:            record.PID,
			Effort:         effort,
			MaxTokens:      maxTokens,
			MaxTurns:       maxTurns,
			Temp:           opts.Temp,
		}
		return &activeProvider{
			kind:    "local",
			route:   local.LocalRouteName,
			model:   opts.LocalModel,
			baseURL: record.BaseURL,
			cache:   cache.Root(),
			local:   started,
			info:    info,
		}, nil
	case "remote":
		route := strings.TrimSpace(opts.Provider)
		if route == "" {
			route = "bench-remote"
		}
		info := ProviderInfo{
			Kind:      "remote",
			Route:     route,
			Model:     opts.Model,
			BaseURL:   opts.BaseURL,
			Effort:    effort,
			MaxTokens: maxTokens,
			MaxTurns:  maxTurns,
			Remote:    true,
		}
		return &activeProvider{
			kind:    "remote",
			route:   route,
			model:   opts.Model,
			baseURL: opts.BaseURL,
			info:    info,
		}, nil
	default:
		return nil, Usagef("bench: unknown provider mode %q", mode)
	}
}

// startedLocal owns the local sidecar lifecycle for one run.
type startedLocal struct {
	server   *local.Server
	stopOnce sync.Once
	stopErr  error
}

// Stop stops the recorded sidecar exactly once.
func (started *startedLocal) Stop(ctx context.Context) error {
	started.stopOnce.Do(func() {
		started.stopErr = started.server.Stop(ctx)
	})
	return started.stopErr
}

// runTask prepares one isolated home, runs the turn, parses the JSON stream,
// grades the checks, and returns the result with all evidence.
func runTask(ctx context.Context, suite *Suite, task Task, opts Options, provider *activeProvider, runDir string, effort string, maxTokens, maxTurns, timeoutSec int) TaskResult {
	taskDir := filepath.Join(runDir, "tasks", task.ID)
	home := filepath.Join(taskDir, "home")
	workspace := filepath.Join(home, "workspace")
	result := TaskResult{
		ID:               task.ID,
		Category:         task.Category,
		Title:            task.Title,
		Safety:           task.Safety,
		Rubric:           task.Rubric,
		ExpectedEvidence: task.ExpectedEvidence,
		Prompt:           task.Prompt,
		TaskDir:          taskDir,
		EventsPath:       filepath.Join(taskDir, "events.jsonl"),
	}
	failSetup := func(message string) TaskResult {
		result.Status = "error"
		result.Checks = []CheckResult{{Type: "setup", Pass: false, Detail: message}}
		result.Error = message
		result.FailedChecks = []string{"setup: " + clipRunes(message, 160)}
		return result
	}
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		return failSetup(fmt.Sprintf("create workspace: %v", err))
	}

	// --- setup ---------------------------------------------------------
	agents, err := agentsContent(suite, task)
	if err != nil {
		return failSetup(fmt.Sprintf("resolve AGENTS.md: %v", err))
	}
	if agents != "" {
		if err := os.WriteFile(filepath.Join(home, "AGENTS.md"), []byte(agents), 0o644); err != nil {
			return failSetup(fmt.Sprintf("write home AGENTS.md: %v", err))
		}
	}
	if err := writeSetupFiles(suite, workspace, task.Setup.Files); err != nil {
		return failSetup(err.Error())
	}
	memoryPath := ""
	if task.Setup.Memory != nil {
		seedPath := task.Setup.Memory.Seed
		if !strings.HasPrefix(seedPath, "@") {
			return failSetup(fmt.Sprintf("memory seed %q is not a fixture reference", seedPath))
		}
		data, resolveErr := suite.fixtureBytes(seedPath)
		if resolveErr != nil {
			return failSetup(resolveErr.Error())
		}
		// BuildMemorySeed reads a path; write the fixture bytes next to the home
		// only when the fixture is not already a plain file reference.
		seedFile := filepath.Join(taskDir, "memory-seed.json")
		if err := os.WriteFile(seedFile, data, 0o644); err != nil {
			return failSetup(fmt.Sprintf("stage memory seed: %v", err))
		}
		memoryPath = filepath.Join(home, "memory.sqlite3")
		if err := BuildMemorySeed(seedFile, memoryPath); err != nil {
			return failSetup(err.Error())
		}
	}
	if task.Setup.Resume != nil {
		if err := buildResumeSession(home, workspace, task.Setup.Resume); err != nil {
			return failSetup(err.Error())
		}
	}

	// --- provider-specific pre-task setup ------------------------------
	route, model, baseURL := provider.route, provider.model, provider.baseURL
	var mockServer *mockllm.Server
	if provider.kind == "mock" {
		responses, mockErr := mockResponses(task)
		if mockErr != nil {
			return failSetup(mockErr.Error())
		}
		mockServer = mockllm.NewServer(responses...)
		defer mockServer.Close()
		baseURL = mockServer.URL()
	}

	// --- chat turn -----------------------------------------------------
	effectiveEffort := effort
	if task.Runner.Effort != "" {
		effectiveEffort = task.Runner.Effort
	}
	effectiveTokens := maxTokens
	if task.Runner.MaxTokens > 0 {
		effectiveTokens = task.Runner.MaxTokens
	}
	effectiveTurns := maxTurns
	if task.Runner.MaxTurns > 0 {
		effectiveTurns = task.Runner.MaxTurns
	}
	effectiveTimeout := time.Duration(timeoutSec) * time.Second
	if task.Runner.TimeoutSeconds > 0 {
		effectiveTimeout = time.Duration(task.Runner.TimeoutSeconds) * time.Second
	}
	args := []string{
		"--headless", "--json",
		"--home", home,
		"--workspace", workspace,
		"--provider", route,
		"--model", model,
		"--base-url", baseURL,
		"--effort", effectiveEffort,
		"--max-turns", strconv.Itoa(effectiveTurns),
		"--max-tokens", strconv.Itoa(effectiveTokens),
		"--permission-preset", "workspace-write",
	}
	if provider.kind == "local" {
		args = append(args, "--local-cache-root", provider.cache)
	}
	if task.Setup.Memory != nil {
		args = append(args, "--memory-db", memoryPath)
		if task.Setup.Memory.Space != "" {
			args = append(args, "--memory-space", task.Setup.Memory.Space)
		}
		if task.Setup.Memory.InjectBytes > 0 {
			args = append(args, "--memory-inject-bytes", strconv.Itoa(task.Setup.Memory.InjectBytes))
		}
		if task.Setup.Memory.Write {
			args = append(args, "--memory-write")
		}
	}
	if task.Setup.Resume != nil {
		args = append(args, "--session-id", task.Setup.Resume.SessionID)
	}

	taskCtx, cancel := context.WithTimeout(ctx, effectiveTimeout)
	var stdout, stderr bytes.Buffer
	started := time.Now()
	exitCode := opts.Chat(taskCtx, args, strings.NewReader(task.Prompt), &stdout, &stderr)
	result.DurationMs = time.Since(started).Milliseconds()
	timedOut := errors.Is(taskCtx.Err(), context.DeadlineExceeded)
	cancel()

	// Save the raw evidence before grading.
	if err := os.WriteFile(result.EventsPath, stdout.Bytes(), 0o644); err != nil {
		result.Error = fmt.Sprintf("write events: %v", err)
	}
	stderrPath := filepath.Join(taskDir, "stderr.log")
	_ = os.WriteFile(stderrPath, stderr.Bytes(), 0o644)

	parsed := parseChatOutput(stdout.Bytes())
	result.SessionID = parsed.sessionID
	result.ModelCalls = parsed.modelCalls
	result.ToolCalls = len(parsed.toolCalls)
	result.Tokens = parsed.usage
	result.Answer = parsed.answer
	result.AnswerExcerpt = clipRunes(strings.TrimSpace(parsed.answer), 600)
	seenTools := map[string]bool{}
	for _, call := range parsed.toolCalls {
		if !seenTools[call.Name] {
			seenTools[call.Name] = true
			result.Tools = append(result.Tools, call.Name)
		}
	}

	eval := evalContext{
		answer:     parsed.answer,
		workspace:  workspace,
		home:       home,
		toolCalls:  parsed.toolCalls,
		toolResult: parsed.toolResults,
	}
	checks, allPassed := evaluateChecks(ctx, task.Checks, eval)
	result.Checks = checks
	for _, check := range checks {
		if !check.Pass {
			result.FailedChecks = append(result.FailedChecks, check.Type+": "+clipRunes(check.Detail, 140))
		}
	}

	switch {
	case timedOut:
		result.Status = "timeout"
		result.Error = fmt.Sprintf("task exceeded %s", effectiveTimeout)
	case exitCode != 0:
		result.Status = "error"
		result.Error = fmt.Sprintf("lin chat exit code %d: %s", exitCode, clipRunes(strings.TrimSpace(stderr.String()), 300))
		if parsed.errorEvent != "" {
			result.Error = fmt.Sprintf("lin chat exit code %d: %s", exitCode, clipRunes(parsed.errorEvent, 300))
		} else if parsed.turnReason != "" && parsed.turnReason != "completed" {
			result.Error = fmt.Sprintf("lin chat exit code %d: turn ended %s", exitCode, parsed.turnReason)
		}
	case !parsed.finalSeen || !parsed.completed:
		result.Status = "error"
		result.Error = fmt.Sprintf("turn did not complete (final=%t, reason=%q)", parsed.finalSeen, parsed.turnReason)
		if parsed.errorEvent != "" {
			result.Error = parsed.errorEvent
		}
	case !allPassed:
		result.Status = "fail"
	default:
		result.Status = "pass"
	}
	if parsed.parseNote != "" {
		if result.Error == "" {
			result.Error = parsed.parseNote
		} else {
			result.Error += "; " + parsed.parseNote
		}
		if result.Status == "pass" {
			result.Status = "error"
		}
	}
	result.Passed = result.Status == "pass"
	return result
}

// runOutput is the parsed `lin chat --json` projection of one task.
type runOutput struct {
	events      []map[string]any
	answer      string
	finalSeen   bool
	completed   bool
	sessionID   string
	toolCalls   []toolCall
	toolResults []toolResult
	usage       TokenUsage
	modelCalls  int
	turnReason  string
	errorEvent  string
	parseNote   string
}

// parseChatOutput decodes the NDJSON projection and extracts the fields grading
// and reporting need. Malformed lines are recorded in parseNote, never panic.
func parseChatOutput(raw []byte) runOutput {
	output := runOutput{}
	texts := make([]string, 0, 4)
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64<<10), 8<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			if output.parseNote == "" {
				output.parseNote = fmt.Sprintf("non-JSON line in events: %v", err)
			}
			continue
		}
		output.events = append(output.events, event)
		eventType, _ := event["type"].(string)
		switch eventType {
		case "session":
			output.sessionID, _ = event["sessionId"].(string)
		case "status":
			phase, _ := event["phase"].(string)
			if phase == "step_end" {
				output.modelCalls++
				output.usage.add(usageFromEvent(event["usage"]))
			}
		case "text":
			if text, ok := event["text"].(string); ok {
				texts = append(texts, text)
			}
		case "tool_call":
			call := toolCall{}
			call.ID, _ = event["callId"].(string)
			call.Name, _ = event["tool"].(string)
			call.Input = event["input"]
			call.InputJSON = parseToolInput(event["input"])
			output.toolCalls = append(output.toolCalls, call)
		case "tool_result":
			toolResult := toolResult{}
			toolResult.CallID, _ = event["callId"].(string)
			toolResult.Status, _ = event["status"].(string)
			toolResult.Result, _ = event["result"].(string)
			if errorMeta, ok := event["error"].(map[string]any); ok {
				toolResult.ErrorName, _ = errorMeta["name"].(string)
				toolResult.ErrorCode, _ = errorMeta["code"].(string)
			}
			output.toolResults = append(output.toolResults, toolResult)
		case "error":
			output.errorEvent, _ = event["message"].(string)
		case "final":
			output.finalSeen = true
			output.answer, _ = event["text"].(string)
			if reason, ok := event["reason"].(map[string]any); ok {
				output.turnReason, _ = reason["kind"].(string)
			}
			output.completed = output.turnReason == "completed"
		}
	}
	if strings.TrimSpace(output.answer) == "" {
		output.answer = strings.Join(texts, "\n")
	}
	output.answer = strings.TrimSpace(output.answer)
	return output
}

// usageFromEvent reads one gateway.Usage object from a step_end event.
func usageFromEvent(value any) TokenUsage {
	fields, ok := value.(map[string]any)
	if !ok {
		return TokenUsage{}
	}
	number := func(name string) int {
		switch typed := fields[name].(type) {
		case float64:
			return int(typed)
		case int:
			return typed
		default:
			return 0
		}
	}
	usage := TokenUsage{
		Input:      number("inputTokens"),
		Output:     number("outputTokens"),
		CacheRead:  number("cacheReadTokens"),
		CacheWrite: number("cacheWriteTokens"),
	}
	usage.Prompt = usage.Input + usage.CacheRead + usage.CacheWrite
	usage.Total = usage.Prompt + usage.Output
	return usage
}

// newRunID builds a filesystem-safe, sortable run id.
func newRunID(mode, model string) string {
	stamp := time.Now().UTC().Format("20060102-150405")
	suffix := mode
	if strings.TrimSpace(model) != "" && mode != "mock" {
		suffix += "-" + model
	}
	suffix = strings.Map(func(runeValue rune) rune {
		switch {
		case runeValue >= 'a' && runeValue <= 'z', runeValue >= 'A' && runeValue <= 'Z', runeValue >= '0' && runeValue <= '9', runeValue == '.', runeValue == '-', runeValue == '_':
			return runeValue
		default:
			return '-'
		}
	}, suffix)
	if len(suffix) > 48 {
		suffix = suffix[:48]
	}
	return stamp + "-" + suffix
}

// uniqueRunID appends -2, -3, ... when an automatic run id already exists.
func uniqueRunID(workBase, base string) string {
	candidate := base
	for suffix := 2; ; suffix++ {
		if !directoryHasEntries(filepath.Join(workBase, candidate)) {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d", base, suffix)
	}
}

// directoryHasEntries reports whether path exists and is non-empty.
func directoryHasEntries(path string) bool {
	entries, err := os.ReadDir(path)
	if err != nil {
		return false
	}
	return len(entries) > 0
}

// environmentInfo collects host and checkout provenance best-effort.
func environmentInfo(repoRoot string) Environment {
	environment := Environment{
		LinVersion: journal.Version,
		GoVersion:  runtime.Version(),
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
	}
	if repoRoot != "" {
		environment.GitBranch = gitOutput(repoRoot, "rev-parse", "--abbrev-ref", "HEAD")
		environment.GitCommit = gitOutput(repoRoot, "rev-parse", "--short", "HEAD")
	}
	return environment
}

func gitOutput(repoRoot string, args ...string) string {
	commandArgs := append([]string{"-C", repoRoot}, args...)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "git", commandArgs...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

// referenceInfo states what comparison this run supports. The rented brain is
// only measured when this run itself used a remote route; no offline proxy is
// invented.
func referenceInfo(mode string, suite *Suite, opts Options, overall Overall) ReferenceInfo {
	total := len(suite.Tasks)
	info := ReferenceInfo{
		OracleMock: fmt.Sprintf("validated separately with `lin bench --mock` (%d tasks; the mock is a scripted grader ceiling, not a brain)", total),
		Node:       "No remote API call is made unless the operator passes a non-loopback --base-url with --allow-remote.",
	}
	switch mode {
	case "mock":
		info.RentedBrain = "not measured (no remote API call; scripted tasks)"
		info.OracleMock = fmt.Sprintf("this run: %d/%d pass (scripted oracle — harness/grader check only)", overall.Passed, overall.Total)
	case "remote":
		info.RentedBrain = fmt.Sprintf("this run: route=%s model=%s, %d/%d pass (%s)", opts.Provider, opts.Model, overall.Passed, overall.Total, percent(overall.Score))
	default:
		info.RentedBrain = "not measured in this run — remote spend is out of scope; run with `--base-url <messages-root> --model <id> --provider-name <route> --allow-remote` when a key is available"
	}
	return info
}

func runNotes(mode string, suite *Suite) []string {
	notes := []string{
		"Tasks run end-to-end through `lin chat`: system prompt, home AGENTS.md (sanitized constitution), optional living-memory injection, six native tools, and a durable v4 journal — not raw API probes.",
		"Grading is deterministic only (substring/regex/file/tool-event/Go-test checks); no LLM-as-judge. Optional rubrics are human notes and do not affect the score.",
		"The suite is sanitized: synthetic identities, masked documents, a sanitized living-memory seed built with the plugin schema, and no personal, medical, or secret data.",
		"A recorded score is evidence for this date, model digest, runtime tag, and sampling settings; it is not a durable property of a model.",
		"Mock mode scripts an oracle response per task: a 100% mock run proves the harness and the graders, not a brain.",
		"The score measures brain + harness end to end; any future rented reference must be measured through the same `lin chat` route and task set.",
	}
	if mode == "local" {
		notes = append(notes, "Local runs use the sidecar's greedy sampling (--temp 0) by default and one sample per task; CPU latency dominates wall time.")
	}
	return notes
}

// telemetryEntry mirrors internal/local.TurnEntry for the telemetry summary.
type telemetryEntry struct {
	InputTokens     int     `json:"inputTokens"`
	OutputTokens    int     `json:"outputTokens"`
	PromptTokens    int     `json:"promptTokens"`
	CacheReadTokens int     `json:"cacheReadTokens"`
	WallMillis      int64   `json:"wallMs"`
	TTFTMillis      int64   `json:"ttftMs"`
	DecodeTPS       float64 `json:"decodeTokensPerSecond"`
	PrefillTPS      float64 `json:"prefillTokensPerSecond"`
	CostUSD         float64 `json:"costUsd"`
}

// readTelemetrySince reads the local turn log appended after offset and
// summarizes it. A missing log is not an error: a run with no model call writes
// nothing.
func readTelemetrySince(path string, offset int64) (*LocalTelemetry, error) {
	summary := &LocalTelemetry{LogPath: path}
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return summary, nil
		}
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() < offset {
		offset = 0
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	var decodeTimeMs, prefillTimeMs int64
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry telemetryEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		summary.Calls++
		summary.InputTokens += entry.InputTokens
		summary.OutputTokens += entry.OutputTokens
		summary.CacheReadTokens += entry.CacheReadTokens
		summary.PromptTokens += entry.PromptTokens
		summary.WallMs += entry.WallMillis
		summary.TTFTMs += entry.TTFTMillis
		summary.CostUsd += entry.CostUSD
		if decode := entry.WallMillis - entry.TTFTMillis; decode > 0 {
			decodeTimeMs += decode
		}
		if entry.TTFTMillis > 0 {
			prefillTimeMs += entry.TTFTMillis
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if decodeTimeMs > 0 {
		summary.DecodeTps = float64(summary.OutputTokens) / (float64(decodeTimeMs) / 1000)
	}
	if prefillTimeMs > 0 {
		summary.PrefillTps = float64(summary.InputTokens) / (float64(prefillTimeMs) / 1000)
	}
	return summary, nil
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func clipRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// ValidateBaseURL parses a remote endpoint for a clear error before a run.
func ValidateBaseURL(raw string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return Usagef("bench: --base-url %q is not a valid HTTP(S) URL", raw)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return Usagef("bench: --base-url must use http or https (got %q)", parsed.Scheme)
	}
	return nil
}

// sortedUnique returns a sorted copy without duplicates (used by tests).
func sortedUnique(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}
