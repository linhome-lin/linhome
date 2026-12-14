package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// aliasPattern is the model alias accepted on the llama-server command line.
var aliasPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// ServerConfig configures one llama-server sidecar.
type ServerConfig struct {
	// Cache is the local runtime state root.
	Cache *Cache
	// Exe overrides the llama-server executable (default: the cache runtime).
	Exe string
	// Model is the GGUF path; with a ModelSpec and no Model it is derived from
	// the cache.
	Model string
	// ModelSpec pins the model identity (size and SHA-256).
	ModelSpec *ModelSpec
	// Host is the bind host; only loopback is accepted.
	Host string
	// Port is the loopback port; 0 allocates an ephemeral one.
	Port int
	// CtxSize is the llama-server context size (0 => spec hint or 8192).
	CtxSize int
	// Threads is -t; 0 => the logical processor count.
	Threads int
	// GPULayers is -ngl; 0 on the CPU build, DefaultGPULayers (99) on a CUDA
	// build unless the operator passes --gpu-layers. The CLI/bench resolve that
	// default before building the plan; an explicit 0 means CPU-resident.
	GPULayers int
	// Alias is the model alias reported by /v1/models.
	Alias string
	// RuntimeTag is the pinned llama.cpp release tag (default: ReleaseTag).
	RuntimeTag string
	// RuntimeVariant is "cpu" (default), a registered variant such as
	// "cuda-12.4"/"cuda-13.5", or a short alias such as "cuda".
	RuntimeVariant string
	// ExtraArgs are appended after the managed argv. Args that could change the
	// bind address, port, or model are refused so the loopback contract holds.
	ExtraArgs []string
	// HealthTimeout bounds WaitHealthy (default: DefaultHealthTimeout).
	HealthTimeout time.Duration
	// LogDir overrides the cache logs directory.
	LogDir string
	// StdoutLog and StderrLog override the per-run log paths.
	StdoutLog string
	StderrLog string
	// WorkingDir overrides the child working directory (default: the
	// executable's directory, so the runtime DLLs resolve).
	WorkingDir string
	// ExtraEnv is appended to the scrubbed child environment. It exists for
	// test harnesses and advanced operators; secrets are never inherited.
	ExtraEnv []string
	// Preflight overrides the start-phase check probes (tests).
	Preflight PreflightOptions
	// Inspector and Killer override the OS process primitives (tests).
	Inspector ProcessInspector
	Killer    ProcessTreeKiller
}

// StartPlan is the fully resolved launch plan: the exact argv, paths, and
// loopback address `lin local start --dry-run` prints without writing anything.
type StartPlan struct {
	ServerExe      string   `json:"serverExe"`
	ServerPresent  bool     `json:"serverPresent"`
	ModelPath      string   `json:"modelPath"`
	ModelPresent   bool     `json:"modelPresent"`
	ModelPreset    string   `json:"modelPreset,omitempty"`
	ModelSize      int64    `json:"modelSize"`
	ModelSHA256    string   `json:"modelSha256"`
	Host           string   `json:"host"`
	Port           int      `json:"port"`
	BaseURL        string   `json:"baseUrl"`
	Alias          string   `json:"alias"`
	RuntimeTag     string   `json:"runtimeTag"`
	RuntimeVariant string   `json:"runtimeVariant"`
	CtxSize        int      `json:"ctxSize"`
	Threads        int      `json:"threads"`
	GPULayers      int      `json:"gpuLayers"`
	Args           []string `json:"argv"`
	StdoutLog      string   `json:"stdoutLog"`
	StderrLog      string   `json:"stderrLog"`
}

// BuildStartPlan validates a server configuration and resolves the loopback
// port, argv, and artifact paths without touching the filesystem beyond path
// checks. The dry-run command uses it; NewServer builds on it.
func BuildStartPlan(config ServerConfig) (StartPlan, error) {
	if config.Cache == nil {
		return StartPlan{}, journal.Usagef("local: a cache root is required")
	}
	plan := StartPlan{
		RuntimeTag:     strings.TrimSpace(config.RuntimeTag),
		RuntimeVariant: strings.TrimSpace(config.RuntimeVariant),
	}
	if plan.RuntimeVariant == "" {
		plan.RuntimeVariant = "cpu"
	}
	variant, err := LookupRuntimeVariant(plan.RuntimeVariant)
	if err != nil {
		return StartPlan{}, err
	}
	plan.RuntimeVariant = variant.Name
	plan.RuntimeTag = runtimeTagForVariant(config.RuntimeTag, &variant)
	host, err := ValidateHost(config.Host)
	if err != nil {
		return StartPlan{}, err
	}
	plan.Host = host
	if plan.Port, err = ResolveFreePort(config.Port); err != nil {
		return StartPlan{}, err
	}
	plan.BaseURL = BaseURL(host, plan.Port)

	alias := strings.TrimSpace(config.Alias)
	if alias == "" {
		alias = DefaultAlias
	}
	if !aliasPattern.MatchString(alias) {
		return StartPlan{}, journal.Usagef("local: invalid model alias %q (allowed: letters, digits, '.', '_', '-', 1-64 chars)", alias)
	}
	plan.Alias = alias

	if config.ModelSpec != nil {
		if err := config.ModelSpec.Validate(); err != nil {
			return StartPlan{}, err
		}
		plan.ModelPreset = config.ModelSpec.Name
		plan.ModelSize = config.ModelSpec.Size
		plan.ModelSHA256 = config.ModelSpec.SHA256
	}
	plan.CtxSize = config.CtxSize
	if plan.CtxSize == 0 && config.ModelSpec != nil {
		plan.CtxSize = config.ModelSpec.CtxHint
	}
	if plan.CtxSize == 0 {
		plan.CtxSize = DefaultCtxSize
	}
	if plan.CtxSize < MinCtxSize {
		return StartPlan{}, journal.Usagef("local: --ctx must be at least %d (got %d)", MinCtxSize, plan.CtxSize)
	}
	if config.Threads < 0 {
		return StartPlan{}, journal.Usagef("local: --threads must not be negative")
	}
	if config.GPULayers < 0 {
		return StartPlan{}, journal.Usagef("local: --gpu-layers must not be negative")
	}
	plan.Threads = config.Threads
	if plan.Threads == 0 {
		plan.Threads = physicalCores()
	}
	plan.GPULayers = config.GPULayers

	serverExe := strings.TrimSpace(config.Exe)
	if serverExe == "" {
		serverExe = config.Cache.ServerExe(plan.RuntimeTag, variant.Name)
	}
	serverExe, err = SafePath(serverExe, "llama-server executable")
	if err != nil {
		return StartPlan{}, err
	}
	plan.ServerExe = serverExe
	plan.ServerPresent = isFile(serverExe)

	modelPath := strings.TrimSpace(config.Model)
	if modelPath == "" && config.ModelSpec != nil {
		modelPath = config.Cache.ModelPath(*config.ModelSpec)
	}
	if modelPath == "" {
		return StartPlan{}, journal.Usagef("local: a model file or a pinned model preset is required")
	}
	modelPath, err = SafePath(modelPath, "model file")
	if err != nil {
		return StartPlan{}, err
	}
	plan.ModelPath = modelPath
	plan.ModelPresent = isFile(modelPath)

	extra, err := validateExtraArgs(config.ExtraArgs)
	if err != nil {
		return StartPlan{}, err
	}
	plan.Args = serverArgs(plan.ModelPath, host, plan.Port, plan.CtxSize, plan.Threads, plan.GPULayers, alias, extra)

	logDirectory := strings.TrimSpace(config.LogDir)
	if logDirectory == "" {
		logDirectory = config.Cache.LogsRoot()
	}
	logDirectory, err = SafePath(logDirectory, "log directory")
	if err != nil {
		return StartPlan{}, err
	}
	stamp := time.Now().UTC().Format("20060102-150405")
	if strings.TrimSpace(config.StdoutLog) == "" {
		plan.StdoutLog = filepath.Join(logDirectory, fmt.Sprintf("llama-server-%s-%d.out.log", stamp, plan.Port))
	} else {
		if plan.StdoutLog, err = SafePath(config.StdoutLog, "stdout log"); err != nil {
			return StartPlan{}, err
		}
	}
	if strings.TrimSpace(config.StderrLog) == "" {
		plan.StderrLog = filepath.Join(logDirectory, fmt.Sprintf("llama-server-%s-%d.err.log", stamp, plan.Port))
	} else {
		if plan.StderrLog, err = SafePath(config.StderrLog, "stderr log"); err != nil {
			return StartPlan{}, err
		}
	}
	return plan, nil
}

// serverArgs is the pinned llama-server argv. The order matches the prototype's
// Start-LocalRuntime.ps1 so a log or an evidence record can be compared directly.
func serverArgs(model string, host string, port, ctxSize, threads, gpuLayers int, alias string, extra []string) []string {
	args := []string{
		"-m", model,
		"--host", host,
		"--port", itoa(port),
		"-c", itoa(ctxSize),
		"-t", itoa(threads),
		"-ngl", itoa(gpuLayers),
		"--alias", alias,
		"--jinja",
	}
	return append(args, extra...)
}

// validateExtraArgs refuses extra llama-server arguments that could move the
// bind address, change the port, or replace the model: the managed argv owns
// those, and the loopback-only contract must survive operator extensions.
func validateExtraArgs(extra []string) ([]string, error) {
	guarded := map[string]bool{"-m": true, "--model": true, "--host": true, "--port": true}
	filtered := make([]string, 0, len(extra))
	for _, argument := range extra {
		trimmed := strings.TrimSpace(argument)
		if trimmed == "" {
			return nil, journal.Usagef("local: empty extra llama-server argument")
		}
		name, _, hasValue := strings.Cut(trimmed, "=")
		if guarded[name] {
			return nil, journal.Refusalf("local: refusing extra llama-server argument %q: the launcher owns the model, host, and port", trimmed)
		}
		if !hasValue && guarded[trimmed] {
			return nil, journal.Refusalf("local: refusing extra llama-server argument %q: the launcher owns the model, host, and port", trimmed)
		}
		filtered = append(filtered, trimmed)
	}
	return filtered, nil
}

// ValidateExtraArgs is the exported guard `lin local check` uses to validate
// planned extra llama-server arguments without starting a server.
func ValidateExtraArgs(extra []string) ([]string, error) {
	return validateExtraArgs(extra)
}

// Server is one owned llama-server sidecar.
type Server struct {
	mu        sync.Mutex
	cache     *Cache
	plan      StartPlan
	config    ServerConfig
	inspector ProcessInspector
	killer    ProcessTreeKiller
	command   *exec.Cmd
	process   *os.Process
	startedAt time.Time
	record    PIDRecord
	preflight PreflightReport
	recorded  bool
	stopped   bool
}

// NewServer validates a configuration and prepares the launch (no process is
// started). It verifies the model digest before the argv is built into a real
// process: the launch never runs untrusted weights.
func NewServer(config ServerConfig) (*Server, error) {
	plan, err := BuildStartPlan(config)
	if err != nil {
		return nil, err
	}
	// Start-phase preflight before anything is loaded: RAM floor, loopback and
	// live-port/live-home guards, artifact size/digest, engine/quantization
	// compatibility, context window, and the installed llama-server build.
	variants, lookupErr := LookupRuntimeVariant(plan.RuntimeVariant)
	if lookupErr != nil {
		return nil, lookupErr
	}
	preflightOptions := config.Preflight
	// VerifyFile hashes the model immediately below; the preflight size check
	// is enough here and hashing twice would be wasted I/O.
	preflightOptions.VerifyDigest = false
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache:          config.Cache,
		Phase:          PhaseStart,
		Model:          config.ModelSpec,
		ModelPath:      plan.ModelPath,
		RuntimeVariant: &variants,
		RuntimeTag:     plan.RuntimeTag,
		ServerExe:      plan.ServerExe,
		Host:           plan.Host,
		Port:           plan.Port,
		CtxSize:        plan.CtxSize,
		GPULayers:      plan.GPULayers,
		GPULayersSet:   true,
		ExtraArgs:      config.ExtraArgs,
		Options:        preflightOptions,
	})
	if err := report.Err(); err != nil {
		return nil, err
	}
	if !plan.ServerPresent {
		return nil, journal.Dataf("local: llama-server is not installed at %s; fetch the pinned runtime with: lin local fetch --runtime", plan.ServerExe)
	}
	if !plan.ModelPresent {
		return nil, journal.Dataf("local: model file %s is not present; fetch it with: lin local fetch --model %s", plan.ModelPath, plan.ModelPreset)
	}
	verified, err := VerifyFile(plan.ModelPath, plan.ModelSize, plan.ModelSHA256)
	if err != nil {
		return nil, err
	}
	plan.ModelSize = verified.Size
	plan.ModelSHA256 = verified.SHA256
	inspector := config.Inspector
	if inspector == nil {
		inspector = OSInspector{}
	}
	killer := config.Killer
	if killer == nil {
		killer = OSKiller{}
	}
	return &Server{cache: config.Cache, plan: plan, config: config, preflight: report, inspector: inspector, killer: killer}, nil
}

// Plan returns the resolved launch plan.
func (server *Server) Plan() StartPlan { return server.plan }

// Preflight returns the start-phase check report the launch was gated on.
func (server *Server) Preflight() PreflightReport { return server.preflight }

// Args returns the exact llama-server argv (including the resolved port).
func (server *Server) Args() []string {
	args := make([]string, len(server.plan.Args))
	copy(args, server.plan.Args)
	return args
}

// Port is the loopback port the sidecar will listen on.
func (server *Server) Port() int { return server.plan.Port }

// BaseURL is the loopback root of the sidecar.
func (server *Server) BaseURL() string { return server.plan.BaseURL }

// PID is the started process id (0 before Start).
func (server *Server) PID() int {
	if server.process == nil {
		return 0
	}
	return server.process.Pid
}

// Record returns the durable PID record (valid after Start).
func (server *Server) Record() PIDRecord { return server.record }

// RecordPath returns the timestamped PID record path.
func (server *Server) RecordPath() string { return server.record.RecordPath }

// Start spawns the sidecar and writes its PID record before returning. A spawn
// or record failure leaves no unrecorded child behind.
func (server *Server) Start(ctx context.Context) error {
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.process != nil {
		return journal.Usagef("local: the server was already started (pid %d)", server.process.Pid)
	}
	if err := server.cache.EnsureDirectories(); err != nil {
		return err
	}
	for _, path := range []string{server.plan.StdoutLog, server.plan.StderrLog} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("local: create log directory: %w", err)
		}
	}
	stdoutFile, err := os.OpenFile(server.plan.StdoutLog, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("local: open stdout log: %w", err)
	}
	stderrFile, err := os.OpenFile(server.plan.StderrLog, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		stdoutFile.Close()
		return fmt.Errorf("local: open stderr log: %w", err)
	}
	command := exec.Command(server.plan.ServerExe, server.plan.Args...)
	command.Env = scrubbedEnvironment(server.config.ExtraEnv)
	command.Dir = strings.TrimSpace(server.config.WorkingDir)
	if command.Dir == "" {
		command.Dir = defaultServerWorkingDirectory(server.plan.ServerExe)
	}
	command.Stdout = stdoutFile
	command.Stderr = stderrFile
	configureCommand(command)
	if ctx != nil && ctx.Err() != nil {
		stdoutFile.Close()
		stderrFile.Close()
		return ctx.Err()
	}
	if err := command.Start(); err != nil {
		stdoutFile.Close()
		stderrFile.Close()
		return wrapSpawnError(server.plan.ServerExe, err)
	}
	server.command = command
	server.process = command.Process
	server.startedAt = time.Now().UTC()
	if info, inspectErr := server.inspector.Inspect(server.process.Pid); inspectErr == nil && !info.StartTime.IsZero() {
		server.startedAt = info.StartTime
	}
	stdoutFile.Close()
	stderrFile.Close()
	modelStatus := "PRESENT"
	if server.config.ModelSpec == nil {
		modelStatus = "EXPLICIT"
	}
	server.record = PIDRecord{
		SchemaVersion:  SchemaVersion,
		PID:            server.process.Pid,
		Port:           server.plan.Port,
		BaseURL:        server.plan.BaseURL,
		Host:           server.plan.Host,
		Alias:          server.plan.Alias,
		ModelPath:      server.plan.ModelPath,
		ModelBytes:     server.plan.ModelSize,
		ModelSHA256:    server.plan.ModelSHA256,
		ModelStatus:    modelStatus,
		ModelPreset:    server.plan.ModelPreset,
		CtxSize:        server.plan.CtxSize,
		Threads:        server.plan.Threads,
		GPULayers:      server.plan.GPULayers,
		RuntimeTag:     server.plan.RuntimeTag,
		RuntimeVariant: server.plan.RuntimeVariant,
		ServerExe:      server.plan.ServerExe,
		Argv:           server.plan.Args,
		StartedAtUTC:   server.startedAt.UTC().Format(time.RFC3339Nano),
		StdoutLog:      server.plan.StdoutLog,
		StderrLog:      server.plan.StderrLog,
	}
	path, err := WritePIDRecord(server.cache, server.record)
	if err != nil {
		_ = server.killer.KillTree(server.process.Pid)
		return fmt.Errorf("local: record the started PID (child killed): %w", err)
	}
	server.record.RecordPath = path
	server.recorded = true
	return nil
}

// WaitHealthy polls GET /health until the sidecar reports {"status":"ok"} within
// the configured timeout. A dead child or an expiry kills the child, removes the
// incomplete run record, and returns the server log tail.
func (server *Server) WaitHealthy(ctx context.Context) error {
	server.mu.Lock()
	process := server.process
	baseURL := server.plan.BaseURL
	timeout := server.config.HealthTimeout
	server.mu.Unlock()
	if process == nil {
		return journal.Usagef("local: WaitHealthy needs a started server")
	}
	if timeout <= 0 {
		timeout = DefaultHealthTimeout
	}
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Now().Add(timeout)
	client := probeClient()
	var lastErr error
	for {
		if _, inspectErr := server.inspector.Inspect(process.Pid); inspectErr != nil {
			tail := server.LogTail(30)
			_ = server.stopOwned(context.Background())
			return fmt.Errorf("local: llama-server exited before becoming healthy: %v%s", inspectErr, tail)
		}
		healthCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, healthErr := ProbeHealth(healthCtx, client, baseURL)
		cancel()
		if healthErr == nil {
			return nil
		}
		lastErr = healthErr
		if ctx.Err() != nil {
			_ = server.stopOwned(context.Background())
			return journal.Refusalf("local: health wait cancelled: %v", ctx.Err())
		}
		if time.Now().After(deadline) {
			tail := server.LogTail(30)
			_ = server.stopOwned(context.Background())
			return fmt.Errorf("local: llama-server did not answer /health at %s within %s: %v%s", baseURL, timeout, lastErr, tail)
		}
		select {
		case <-ctx.Done():
		case <-time.After(HealthPollInterval):
		}
	}
}

// Stop terminates the sidecar this Server started. When a PID record exists the
// stop re-validates it exactly like `lin local stop`; otherwise it kills the
// process it owns.
func (server *Server) Stop(ctx context.Context) error {
	server.mu.Lock()
	process := server.process
	recorded := server.recorded
	recordPath := server.record.RecordPath
	server.mu.Unlock()
	if process == nil {
		return nil
	}
	if recorded {
		result, err := StopRecorded(ctx, StopOptions{
			Cache:      server.cache,
			RecordPath: recordPath,
			Inspector:  server.inspector,
			Killer:     server.killer,
		})
		if err != nil {
			return err
		}
		_ = result
		server.markStopped()
		return nil
	}
	return server.stopOwned(ctx)
}

// stopOwned kills the child without re-reading its record (used during failed
// startup cleanup) and then waits for the port to close.
func (server *Server) stopOwned(ctx context.Context) error {
	server.mu.Lock()
	process := server.process
	record := server.record
	stopped := server.stopped
	server.mu.Unlock()
	if process == nil || stopped {
		return nil
	}
	killErr := server.killer.KillTree(process.Pid)
	grown := WaitProcessGone(server.inspector, process.Pid, 15*time.Second)
	if grown && record.Port > 0 {
		_ = WaitPortFree(ctx, record.Port, 15*time.Second)
	}
	RemoveLatestRecord(server.cache, process.Pid)
	server.markStopped()
	if killErr != nil && !grown {
		return killErr
	}
	if !grown {
		return fmt.Errorf("local: process %d is still running after the stop attempt", process.Pid)
	}
	return nil
}

// markStopped records that the owned process has been terminated.
func (server *Server) markStopped() {
	server.mu.Lock()
	defer server.mu.Unlock()
	server.stopped = true
}

// LogTail returns the last `lines` lines of the stderr log, then the stdout log,
// prefixed so a failed launch is diagnosable.
func (server *Server) LogTail(lines int) string {
	var builder strings.Builder
	for _, path := range []string{server.plan.StderrLog, server.plan.StdoutLog} {
		tail := tailFile(path, lines)
		if tail == "" {
			continue
		}
		fmt.Fprintf(&builder, "\n--- tail: %s\n%s", path, tail)
	}
	return builder.String()
}

// tailFile returns the last lines of a text file.
func tailFile(path string, lines int) string {
	contents, err := os.ReadFile(path)
	if err != nil || len(contents) == 0 {
		return ""
	}
	text := strings.TrimRight(string(contents), "\r\n")
	parts := strings.Split(text, "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	for index := range parts {
		parts[index] = "  " + strings.TrimRight(parts[index], "\r")
	}
	return strings.Join(parts, "\n")
}

// StopOptions configures a recorded stop.
type StopOptions struct {
	Cache      *Cache
	RecordPath string
	Inspector  ProcessInspector
	Killer     ProcessTreeKiller
	// Timeout bounds the process wait after the kill (default: 15s).
	Timeout time.Duration
}

// StopResult is the outcome of a recorded stop.
type StopResult struct {
	PID        int    `json:"pid"`
	Stopped    bool   `json:"stopped"`
	Reason     string `json:"reason"`
	Port       int    `json:"port"`
	PortFree   bool   `json:"portFree"`
	RecordPath string `json:"recordPath"`
}

// StopRecorded stops only a process recorded by a previous `lin local start`:
// the PID must be alive, its command line must name llama-server and the
// recorded model, its executable image must be llama-server, and its start time
// must match within the tolerance. There is no force flag that skips these
// checks.
func StopRecorded(ctx context.Context, options StopOptions) (StopResult, error) {
	if options.Cache == nil {
		return StopResult{}, journal.Usagef("local: a cache root is required")
	}
	inspector := options.Inspector
	if inspector == nil {
		inspector = OSInspector{}
	}
	killer := options.Killer
	if killer == nil {
		killer = OSKiller{}
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	recordPath := strings.TrimSpace(options.RecordPath)
	if recordPath == "" {
		recordPath = options.Cache.LatestRecordPath()
	}
	record, err := ReadPIDRecord(recordPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return StopResult{RecordPath: recordPath}, journal.Dataf("local: no PID record found at %s; pass --record or start the server with lin local start", recordPath)
		}
		return StopResult{RecordPath: recordPath}, err
	}
	result := StopResult{PID: record.PID, Port: record.Port, RecordPath: recordPath}
	info, inspectErr := inspector.Inspect(record.PID)
	if inspectErr != nil {
		result.Reason = "process is not running"
		if record.Port > 0 {
			result.PortFree = PortFree(record.Port)
		}
		return result, nil
	}
	if err := ValidateOwnedProcess(*record, info); err != nil {
		return result, err
	}
	if err := killer.KillTree(record.PID); err != nil {
		return result, err
	}
	if !WaitProcessGone(inspector, record.PID, timeout) {
		return result, fmt.Errorf("local: PID %d is still running after the stop attempt", record.PID)
	}
	result.Stopped = true
	result.Reason = "stopped"
	if record.Port > 0 {
		if err := WaitPortFree(ctx, record.Port, timeout); err != nil {
			result.PortFree = false
		} else {
			result.PortFree = true
		}
	}
	RemoveLatestRecord(options.Cache, record.PID)
	return result, nil
}

// RecordStatus is the state `lin local status` reports.
type RecordStatus struct {
	Record        *PIDRecord    `json:"record,omitempty"`
	Running       bool          `json:"running"`
	IdentityError string        `json:"identityError,omitempty"`
	PortFree      bool          `json:"portFree"`
	Health        *HealthResult `json:"health,omitempty"`
	HealthError   string        `json:"healthError,omitempty"`
}

// InspectLatestRecord reads latest.json and reports whether the recorded process
// is still running and still the one that was started.
func InspectLatestRecord(ctx context.Context, cache *Cache, inspector ProcessInspector, probe bool) (RecordStatus, error) {
	if inspector == nil {
		inspector = OSInspector{}
	}
	record, err := ReadLatestRecord(cache)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, os.ErrNotExist) {
			return RecordStatus{}, nil
		}
		return RecordStatus{}, err
	}
	status := RecordStatus{Record: record}
	info, inspectErr := inspector.Inspect(record.PID)
	if inspectErr != nil {
		status.Record = record
		if record.Port > 0 {
			status.PortFree = PortFree(record.Port)
		}
		return status, nil
	}
	status.Running = true
	status.PortFree = PortFree(record.Port)
	if err := ValidateOwnedProcess(*record, info); err != nil {
		status.Running = false
		status.IdentityError = err.Error()
		return status, nil
	}
	if probe {
		health, healthErr := ProbeHealth(ctx, nil, record.BaseURL)
		if healthErr != nil {
			status.HealthError = healthErr.Error()
		} else {
			status.Health = &health
		}
	}
	return status, nil
}
