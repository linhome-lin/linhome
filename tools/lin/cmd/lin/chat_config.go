package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/memory"
)

// chatRouteSetup is the non-chat.Config projection of the shared flags: the
// remote route, the local-runtime cache, and the fallback policy. `lin chat`
// only needs Config; `lin tui` also binds the routes at runtime, so it carries
// these fields to the TUI options.
type chatRouteSetup struct {
	localRoute bool
	cacheRoot  string

	remoteProvider string
	remoteModel    string
	remoteBaseURL  string
	remoteAPIKey   string
	remoteAuth     string

	fallback *chat.FallbackRoute
}

// chatFlagSpecs is the option table shared by `lin chat` and `lin tui`: one
// parser, one validation path, so the REPL and the TUI cannot drift on how a
// flag maps onto the runner.
func chatFlagSpecs() map[string]flagSpec {
	return map[string]flagSpec{
		"home":                       {kind: flagValue},
		"workspace":                  {kind: flagValue},
		"model":                      {kind: flagValue},
		"provider":                   {kind: flagValue},
		"agent-preset":               {kind: flagValue},
		"permission-preset":          {kind: flagValue},
		"title":                      {kind: flagValue},
		"session-id":                 {kind: flagValue},
		"headless":                   {kind: flagBool},
		"json":                       {kind: flagBool},
		"max-turns":                  {kind: flagValue},
		"max-tokens":                 {kind: flagValue},
		"effort":                     {kind: flagValue},
		"base-url":                   {kind: flagValue},
		"local-cache-root":           {kind: flagValue},
		"context-window":             {kind: flagValue},
		"fallback-remote":            {kind: flagBool},
		"fallback-base-url":          {kind: flagValue},
		"fallback-model":             {kind: flagValue},
		"cache-control":              {kind: flagBool},
		"memory-db":                  {kind: flagValue},
		"memory-write":               {kind: flagBool},
		"memory-space":               {kind: flagValue},
		"memory-inject-bytes":        {kind: flagValue},
		"compact-auto":               {kind: flagBool},
		"compact-context-window":     {kind: flagValue},
		"compact-threshold-ratio":    {kind: flagValue},
		"compact-headroom-tokens":    {kind: flagValue},
		"compact-retain-ratio":       {kind: flagValue},
		"compact-retain-tokens":      {kind: flagValue},
		"compact-max-summary-tokens": {kind: flagValue},
		"compact-keep-snapshots":     {kind: flagValue},
		"compact-allow-small-model":  {kind: flagBool},
	}
}

// buildChatConfig parses the shared flags into one runner configuration. It
// performs every credential, route, memory, and compaction validation the REPL
// and the TUI share; the caller adds the surface-specific flags (headless/json
// for the REPL, the TUI's own timeouts) and sink.
func buildChatConfig(flags *parsedFlags) (chat.Config, *chatRouteSetup, error) {
	home := strings.TrimSpace(flags.values["home"])
	if home == "" {
		home = strings.TrimSpace(os.Getenv("LIN_HOME"))
	}
	if home == "" {
		workingDirectory, err := os.Getwd()
		if err != nil {
			return chat.Config{}, nil, usagef("resolve current directory: %v", err)
		}
		home = filepath.Join(workingDirectory, ".lin-home")
	}
	// Resolve the effective endpoint before the credential check: a loopback
	// base URL is a local inference server, which has no API key to send.
	baseURL := strings.TrimSpace(flags.values["base-url"])
	if baseURL == "" {
		baseURL = strings.TrimSpace(os.Getenv("DEEPSEEK_BASE_URL"))
	}
	if baseURL == "" {
		baseURL = chat.DefaultBaseURL
	}
	provider := strings.TrimSpace(flags.values["provider"])
	localRoute := strings.EqualFold(provider, "local") || strings.EqualFold(provider, local.LocalRouteName)
	remoteAPIKey := os.Getenv("DEEPSEEK_API_KEY")
	apiKey := remoteAPIKey
	if localRoute {
		if !gateway.IsLoopbackBaseURL(baseURL) {
			return chat.Config{}, nil, usagef("--provider local needs a loopback --base-url (127.0.0.1 or localhost); got %q", baseURL)
		}
		// The local route is a process on this machine: it has no credential to
		// send and the remote key must not be read for it.
		apiKey = ""
		provider = local.LocalRouteName
	} else if strings.TrimSpace(apiKey) == "" && !gateway.IsLoopbackBaseURL(baseURL) {
		return chat.Config{}, nil, usagef("DEEPSEEK_API_KEY is not set; the workshop gateway only reads the key from that environment variable")
	}
	effort := flags.values["effort"]
	if effort == "" {
		effort = chat.DefaultEffort
	}
	switch effort {
	case gateway.EffortOff, gateway.EffortLow, gateway.EffortHigh, gateway.EffortMax:
	default:
		return chat.Config{}, nil, usagef("--effort must be off, low, high, or max (got %q)", effort)
	}
	maxTurns := int64(chat.DefaultMaxSteps)
	if value, present := flags.values["max-turns"]; present {
		parsed, err := parsePositiveInteger("--max-turns", value)
		if err != nil {
			return chat.Config{}, nil, err
		}
		maxTurns = parsed
	}
	maxTokens := int64(chat.DefaultMaxTokens)
	if value, present := flags.values["max-tokens"]; present {
		parsed, err := parsePositiveInteger("--max-tokens", value)
		if err != nil {
			return chat.Config{}, nil, err
		}
		maxTokens = parsed
	}
	explicitWindow := 0
	if value, present := flags.values["context-window"]; present {
		parsed, err := parsePositiveInteger("--context-window", value)
		if err != nil {
			return chat.Config{}, nil, err
		}
		explicitWindow = int(parsed)
	}
	config := chat.Config{
		Home:             home,
		Workspace:        flags.values["workspace"],
		Model:            flags.values["model"],
		Provider:         provider,
		BaseURL:          baseURL,
		ContextWindow:    explicitWindow,
		APIKey:           apiKey,
		Effort:           effort,
		MaxTokens:        int(maxTokens),
		MaxSteps:         int(maxTurns),
		SessionID:        flags.values["session-id"],
		AgentPreset:      flags.values["agent-preset"],
		PermissionPreset: flags.values["permission-preset"],
		Title:            flags.values["title"],
		CacheControl:     flags.bools["cache-control"],
	}
	setup := &chatRouteSetup{
		localRoute:     localRoute,
		remoteAPIKey:   remoteAPIKey,
		remoteProvider: provider,
		remoteModel:    config.Model,
		remoteBaseURL:  baseURL,
	}
	if config.Model == "" {
		setup.remoteModel = chat.DefaultModel
	}
	if localRoute {
		// The remote route the TUI may switch back to is the shipped endpoint,
		// not the loopback base URL the local route uses.
		setup.remoteProvider = chat.DefaultProvider
		setup.remoteBaseURL = strings.TrimSpace(os.Getenv("DEEPSEEK_BASE_URL"))
		if setup.remoteBaseURL == "" {
			setup.remoteBaseURL = chat.DefaultBaseURL
		}
		if config.Model == "" {
			setup.remoteModel = chat.DefaultModel
		}
	}
	// Defaults the runner would apply in normalizeConfig are applied here too, so
	// a surface that inspects the config before opening a session (the TUI header
	// and route switcher) sees the same values the runner will use.
	if config.Provider == "" {
		config.Provider = chat.DefaultProvider
		setup.remoteProvider = config.Provider
	}
	if config.Model == "" {
		config.Model = chat.DefaultModel
		setup.remoteModel = config.Model
	}
	memoryPath := strings.TrimSpace(flags.values["memory-db"])
	memoryWrite := flags.bools["memory-write"]
	memorySpace := strings.TrimSpace(flags.values["memory-space"])
	injectBytes := memory.DefaultInjectMaxBytes
	if value, present := flags.values["memory-inject-bytes"]; present {
		parsed, err := parseNonNegativeInteger("--memory-inject-bytes", value)
		if err != nil {
			return chat.Config{}, nil, err
		}
		injectBytes = int(parsed)
	}
	if memoryPath == "" {
		candidate := filepath.Join(home, "memory.sqlite3")
		if memoryWrite || fileExists(candidate) {
			memoryPath = candidate
		}
	}
	if memoryPath != "" {
		config.Memory = &chat.MemoryConfig{
			Path:           memoryPath,
			Write:          memoryWrite,
			Space:          memorySpace,
			InjectMaxBytes: injectBytes,
		}
	} else if memorySpace != "" || flags.values["memory-inject-bytes"] != "" {
		return chat.Config{}, nil, usagef("--memory-space and --memory-inject-bytes need a memory store (--memory-db, or <home>/memory.sqlite3 when it exists)")
	}
	compact, err := compactConfigFromFlags(flags)
	if err != nil {
		return chat.Config{}, nil, err
	}
	config.Compact = compact
	if localRoute {
		// Local telemetry and provenance: the journal records the runtime route
		// name while the JSONL log carries the tokens/tok-s/TTFT numbers that a
		// local turn can never express as a per-token price.
		cacheRoot := strings.TrimSpace(flags.values["local-cache-root"])
		if cacheRoot == "" {
			cacheRoot = local.DefaultCacheRoot()
		}
		cache, err := local.NewCache(cacheRoot)
		if err != nil {
			return chat.Config{}, nil, err
		}
		setup.cacheRoot = cacheRoot
		// The routed window is the sidecar's real one: /props when healthy, else
		// the started-and-recorded CtxSize, else the launcher default. This is
		// what request/context records and what the preflight budgets against
		// (docs/M9-PREFLIGHT.md §1) — never the shipped 1,048,576 harness default.
		window, _ := resolveLocalContextWindow(explicitWindow, cache, baseURL)
		config.ContextWindow = window
		config.TokenCounter = localTokenCounter(baseURL)
		if config.Compact != nil {
			_, headroomExplicit := flags.values["compact-headroom-tokens"]
			config.Compact.HeadroomTokens = resolveLocalHeadroom(config.Compact.HeadroomTokens, window, headroomExplicit)
		}
		// The harness default output reservation is 8,192 tokens - the whole of
		// a default 8K CPU window. On the local route an unset --max-tokens is
		// sized to a quarter of the real window; an explicit value always wins
		// and is preflighted (a reservation that leaves no message budget fails
		// the turn cleanly before anything is sent).
		if _, explicit := flags.values["max-tokens"]; !explicit {
			if smaller := window / 4; smaller > 0 && smaller < config.MaxTokens {
				config.MaxTokens = smaller
			}
		}
		provenance := local.LookupProvenance(cache, baseURL)
		turnLog, err := local.OpenTurnLog(cache)
		if err != nil {
			return chat.Config{}, nil, err
		}
		config.Local = &chat.LocalTelemetry{
			Recorder: turnLog,
			Route:    local.LocalRouteName,
			BaseURL:  strings.TrimRight(baseURL, "/"),
		}
		if provenance != nil {
			config.Local.ModelSHA256 = provenance.ModelSHA256
			config.Local.RuntimeTag = provenance.RuntimeTag
		}
		config.HealthCheck = func(ctx context.Context) error {
			_, healthErr := local.ProbeHealth(ctx, &http.Client{Timeout: 2 * time.Second}, baseURL)
			return healthErr
		}
	}
	if flags.bools["fallback-remote"] {
		if !localRoute {
			return chat.Config{}, nil, usagef("--fallback-remote requires --provider local")
		}
		if strings.TrimSpace(remoteAPIKey) == "" {
			return chat.Config{}, nil, usagef("--fallback-remote needs DEEPSEEK_API_KEY for the remote fallback route")
		}
		fallbackBaseURL := strings.TrimSpace(flags.values["fallback-base-url"])
		if fallbackBaseURL == "" {
			fallbackBaseURL = strings.TrimSpace(os.Getenv("DEEPSEEK_BASE_URL"))
		}
		if fallbackBaseURL == "" {
			fallbackBaseURL = chat.DefaultBaseURL
		}
		fallbackModel := strings.TrimSpace(flags.values["fallback-model"])
		if fallbackModel == "" {
			fallbackModel = chat.DefaultModel
		}
		config.FallbackRemote = &chat.FallbackRoute{
			Provider: chat.DefaultProvider,
			Model:    fallbackModel,
			BaseURL:  fallbackBaseURL,
			APIKey:   remoteAPIKey,
		}
		setup.fallback = config.FallbackRemote
	}
	if setup.cacheRoot == "" {
		setup.cacheRoot = strings.TrimSpace(flags.values["local-cache-root"])
		if setup.cacheRoot == "" {
			setup.cacheRoot = local.DefaultCacheRoot()
		}
	}
	return config, setup, nil
}

// resolveLocalContextWindow returns the context window the started sidecar is
// really running with and where the number came from. The running server's
// /props is authoritative; a stopped or older server falls back to the CtxSize
// the launcher recorded in the PID record, then to the launcher default. An
// explicit --context-window wins (an operator may know about an unusual start).
func resolveLocalContextWindow(explicit int, cache *local.Cache, baseURL string) (int, string) {
	if explicit > 0 {
		return explicit, "flag"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if props, err := local.ProbeProps(ctx, &http.Client{Timeout: 2 * time.Second}, baseURL); err == nil && props.ContextSize > 0 {
		return props.ContextSize, "props"
	}
	if provenance := local.LookupProvenance(cache, baseURL); provenance != nil && provenance.CtxSize > 0 {
		return provenance.CtxSize, "pid-record"
	}
	return local.DefaultCtxSize, "default"
}

// localTokenCounter wires the running llama-server tokenizer into the runner's
// context preflight. A runtime without POST /tokenize returns an error, and the
// preflight falls back to its conservative estimate.
func localTokenCounter(baseURL string) func(ctx context.Context, text string) (int, error) {
	client := &http.Client{Timeout: 60 * time.Second}
	return func(ctx context.Context, text string) (int, error) {
		count, available, err := local.CountTokens(ctx, client, baseURL, text)
		if err != nil {
			return 0, err
		}
		if !available {
			return 0, errors.New("the pinned local runtime does not expose POST /tokenize")
		}
		return count, nil
	}
}

// resolveLocalHeadroom narrows an unset DSH compaction headroom default (65,536
// tokens) to a quarter of the local sidecar's real window: on an 8K window the
// shipped default would leave no pressure budget at all. An explicit
// --compact-headroom-tokens / --headroom-tokens always wins.
func resolveLocalHeadroom(headroom, window int, explicit bool) int {
	if explicit || window <= 0 || headroom <= window/2 {
		return headroom
	}
	return window / 4
}

// chatConfigExitCode maps a shared-config failure onto the CLI exit contract.
func chatConfigExitCode(err error) int {
	var commandError *cliError
	if errors.As(err, &commandError) {
		return commandError.code
	}
	return classifyExitCode(err)
}
