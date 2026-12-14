package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/journal"
)

const chatUsage = `lin chat — M1 workshop chat (isolated home, v4 journal, DeepSeek Messages wire)

usage:
  lin chat [options] [task words...]

The task is the positional words joined by spaces, or stdin when no words are
given. Without --headless it runs a line-oriented REPL: each non-empty stdin
line is one user turn, and /exit or EOF ends the session.

options:
  --home <dir>          isolated workshop home (default: $LIN_HOME, else <cwd>/.lin-home)
  --workspace <dir>     tool workspace inside the home (default: <home>/workspace)
  --model <id>          model id (default: deepseek-flash)
  --provider <id>       durable model route recorded in the journal: the shipped
                        web composition's DeepSeek route (default: deepseek-official;
                        use deepseek-account for an account-signed-in shared home, or
                        "local" for the loopback llama.cpp runtime)
  --agent-preset <id>   header agentPreset recorded at creation (default: standard,
                        the shipped web composition's default preset)
  --permission-preset <name>
                        permission bundle pinned into a new session: read-only,
                        workspace-write (default), or danger-full-access
  --title <text>        explicit session title (source kind "user"); without it
                        the first prompt derives the deterministic fallback title
  --session-id <id>     resume that session when stored, otherwise create it
                        (default: a fresh session-<uuid>)
  --headless            run one task and exit; exit 0 only when the turn completed
  --json                newline-delimited JSON projection on stdout (implies --headless)
  --max-turns <n>       safety bound on agent loop iterations per turn (default: 16)
  --max-tokens <n>      per-response output token cap (default: 8192)
  --effort <level>      reasoning effort: off, low, high, or max (default: high)
  --base-url <url>      Messages API root (default: $DEEPSEEK_BASE_URL, else
                        https://api.deepseek.com/anthropic). A loopback URL
                        (127.0.0.1/localhost) addresses a local inference
                        server and needs no API key.
  --context-window <n>  routed context window in tokens. On the local route the
                        default is the sidecar's own window (GET /props, else
                        the PID record's ctxSize, else 8192), and the recorded
                        request/context row uses it. A request that does not fit
                        is trimmed tool-results-first, then history, and fails
                        cleanly with a CONTEXT_PREFLIGHT error instead of being
                        sent (nothing is ever silently truncated).
  --local-cache-root <dir>
                        local runtime state root for provenance and telemetry
                        (default: $LIN_LOCAL_CACHE, else the repository cache)
  --fallback-remote     when --provider local: probe /health before each turn and
                        run that turn on the remote route if the local sidecar is
                        unhealthy (needs DEEPSEEK_API_KEY; off by default: a
                        failed health probe fails the turn). A turn that already
                        produced tool calls is never replayed on another route.
  --fallback-base-url <url>
                        remote Messages root for --fallback-remote (default:
                        $DEEPSEEK_BASE_URL, else the shipped DeepSeek endpoint)
  --fallback-model <id> model id for --fallback-remote (default: deepseek-flash)
  --cache-control       send explicit prompt-cache breakpoints (off by default;
                        the endpoint caches the stable prefix server-side)
  --memory-db <path>    dsh-living-memory SQLite store to attach read-only
                        (default: <home>/memory.sqlite3 when that file exists).
                        The live plugin store under ~/.dsh is refused in every
                        mode: point this at a copy or at the workshop home's own
                        store.
  --memory-write        open the store read-write and enable the memory tool's
                        write action (creates a fresh schema when the file does
                        not exist yet)
  --memory-space <name> this window's own space: injection reads it plus
                        "global", and writes are gated to it
  --memory-inject-bytes <n>
                        cap for the injected memory block in bytes (default
                        4096; 0 disables injection)
  --compact-auto        compact the context automatically at a turn boundary
                        when the estimated request pressure reaches the
                        threshold (manual compaction is "lin compact")
  --compact-context-window <n>
                        routed context window for the pressure estimate
                        (default: the local sidecar's window, else the log's
                        request/context row, else 1048576)
  --compact-threshold-ratio <f>
                        window fraction that triggers auto compaction
                        (default 0.8)
  --compact-headroom-tokens <n>
                        pressure headroom below the window (default 65536)
  --compact-retain-ratio <f>
                        fraction of the message budget kept verbatim
                        (default 0.16)
  --compact-retain-tokens <n>
                        absolute verbatim-tail budget (mutually exclusive with
                        --compact-retain-ratio)
  --compact-max-summary-tokens <n>
                        generation cap for the summarization call (default:
                        the headroom budget)
  --compact-keep-snapshots <n>
                        restore points kept under <home>/snapshots after a
                        successful auto compaction (0 keeps all)
  --compact-allow-small-model
                        let --compact-auto compact with a local summarizer below
                        the recommended 7B+ checkpoint-continuation tier
                        (default: the automatic policy refuses, because a
                        checkpoint a small model cannot continue wedges the
                        session; manual "lin compact" warns and proceeds)

For a non-loopback endpoint the API key is read from the DEEPSEEK_API_KEY
environment variable only; it is never written to the journal, the workspace,
tool subprocesses, or logs. A loopback endpoint needs no key and receives no
authorization header.

The local runtime route (--provider local --base-url http://127.0.0.1:<port>)
runs against a llama-server sidecar started by "lin local start". That turn
records the route name "local-llama-cpp" plus the model digest/runtime tag from
the sidecar's PID record, writes one telemetry line per model call (tokens,
wall time, TTFT, tokens/s, costUsd 0) under <cache>/logs/local-turns.jsonl, and
never sends a credential. With --fallback-remote, /health is probed before each
turn and an unhealthy sidecar sends that turn to the remote route; without it a
failed probe fails the turn. A turn that already produced tool calls is never
replayed on another route.

The living-memory attachment (--memory-db, or <home>/memory.sqlite3 when it
exists) is read-only by default: lin injects a compact memory block (core
entries, open todos, recent rows, this session's board, graph anchors) into the
system prompt and adds a memory tool with search/get/timeline/stats/board
actions. --memory-write additionally opens the store for writing and advertises
the tool's write action. The plugin's live database is never opened by lin —
copy it first; a copied real store is a read-only compatibility fixture.

home safety: the workshop home must not overlap the live DSH home (DSH_HOME) or
this line's live home (C:\Linhome\home). Tools are confined to the workspace and
shell commands run non-interactively under a read-oriented approval allowlist.

exit codes: 0 ok; 1 runtime or model/turn failure; 2 usage/configuration;
            3 verification/data failure; 4 safety refusal
`

func runChat(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runChatContext(context.Background(), args, stdin, stdout, stderr)
}

// runChatContext is runChat with a caller-owned parent context. The bench
// harness uses it to bound one task's turn without spawning a second process;
// the CLI passes context.Background(), so signal handling is unchanged.
func runChatContext(parent context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if parent == nil {
		parent = context.Background()
	}
	if wantsHelp(args) {
		fmt.Fprint(stdout, chatUsage)
		return exitOK
	}
	jsonRequested := hasChatFlag(args, "json")
	flags, err := parseFlags(args, chatFlagSpecs())
	if err != nil {
		return chatUsageFailure(stdout, stderr, jsonRequested, err)
	}
	jsonMode := flags.bools["json"]
	headless := flags.bools["headless"] || jsonMode
	fail := func(code int, message string) int {
		fmt.Fprintf(stderr, "lin chat: %s\n", message)
		if jsonMode {
			writeStreamError(stdout, message)
		}
		return code
	}

	config, setup, err := buildChatConfig(flags)
	if err != nil {
		return fail(chatConfigExitCode(err), err.Error())
	}
	_ = setup
	if jsonMode {
		config.Sink = chat.NewJSONSink(stdout)
	} else {
		config.Sink = &chat.PlainSink{Out: stdout, Err: stderr, Verbose: !headless}
		config.Out = stdout
		config.ErrOut = stderr
	}

	ctx, stop := signal.NotifyContext(parent, os.Interrupt)
	defer stop()
	runner, err := chat.New(config)
	if err != nil {
		if journal.IsRefusal(err) {
			return fail(exitRefusal, err.Error())
		}
		if errors.Is(err, journal.ErrSessionOwned) {
			return fail(exitRuntime, fmt.Sprintf("session is already owned by another writer: %v", err))
		}
		return fail(exitRuntime, err.Error())
	}
	defer func() {
		if closeErr := runner.Close(); closeErr != nil {
			fmt.Fprintf(stderr, "lin chat: close session: %v\n", closeErr)
		}
	}()

	if headless {
		task, err := readChatTask(stdin, flags.positional)
		if err != nil {
			return fail(exitUsage, err.Error())
		}
		outcome := runner.RunTurn(ctx, task)
		return chatOutcomeExit(ctx, outcome, stderr)
	}

	// Non-headless with an inline task: run that one turn verbosely and exit.
	if len(flags.positional) > 0 {
		task, err := readChatTask(stdin, flags.positional)
		if err != nil {
			return fail(exitUsage, err.Error())
		}
		outcome := runner.RunTurn(ctx, task)
		return chatOutcomeExit(ctx, outcome, stderr)
	}

	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for {
		fmt.Fprint(stderr, "lin> ")
		if !scanner.Scan() {
			break
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if line == "/exit" || line == "/quit" {
			return exitOK
		}
		outcome := runner.RunTurn(ctx, line)
		if outcome.Err != nil {
			fmt.Fprintf(stderr, "lin: %v\n", outcome.Err)
			if ctx.Err() != nil {
				return exitRuntime
			}
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(stderr, "lin chat: read stdin: %v\n", err)
		return exitRuntime
	}
	return exitOK
}

// readChatTask returns the positional task or reads it from stdin.
func readChatTask(stdin io.Reader, positional []string) (string, error) {
	if len(positional) > 0 {
		task := strings.Join(positional, " ")
		if strings.TrimSpace(task) == "" {
			return "", errors.New("the task must not be blank")
		}
		return task, nil
	}
	contents, err := io.ReadAll(io.LimitReader(stdin, 4<<20))
	if err != nil {
		return "", fmt.Errorf("read task from stdin: %v", err)
	}
	task := strings.TrimSpace(string(contents))
	if task == "" {
		return "", errors.New("no task given: pass words after the flags or pipe the task on stdin")
	}
	return task, nil
}

// chatOutcomeExit maps a finished turn to the process exit contract: zero only
// when the durable turn completed.
func chatOutcomeExit(ctx context.Context, outcome chat.Outcome, stderr io.Writer) int {
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "lin chat: interrupted")
		return exitRuntime
	}
	if outcome.Err != nil {
		fmt.Fprintf(stderr, "lin chat: %v\n", outcome.Err)
		return exitRuntime
	}
	if !outcome.Completed {
		reason := "unknown"
		if kind, ok := outcome.Reason["kind"].(string); ok {
			reason = kind
		}
		fmt.Fprintf(stderr, "lin chat: turn ended without completing (%s)\n", reason)
		return exitRuntime
	}
	return exitOK
}

// writeStreamError writes the --json out-of-turn error event.
func writeStreamError(stdout io.Writer, message string) {
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(map[string]any{"type": "error", "message": message})
}

// chatUsageFailure reports a flag-parsing failure, mirroring the JSON error
// event contract when --json was requested.
func chatUsageFailure(stdout, stderr io.Writer, jsonMode bool, err error) int {
	fmt.Fprintf(stderr, "lin chat: %v\n\n%s", err, chatUsage)
	if jsonMode {
		writeStreamError(stdout, err.Error())
	}
	return exitUsage
}

// hasChatFlag reports whether --name appears before an explicit "--" in args.
// It lets a flag-parsing failure still honor the JSON error-event contract.
func hasChatFlag(args []string, name string) bool {
	for _, argument := range args {
		if argument == "--" {
			return false
		}
		if argument == "--"+name || strings.HasPrefix(argument, "--"+name+"=") {
			return true
		}
	}
	return false
}

// parseNonNegativeInteger parses a zero-or-positive integer option.
func parseNonNegativeInteger(name, value string) (int64, error) {
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil || number < 0 {
		return 0, usagef("option %s must be a non-negative integer (got %q)", name, value)
	}
	return number, nil
}

// compactConfigFromFlags builds the automatic compaction policy. The policy is
// created when --compact-auto or any --compact-* option is present; without
// --compact-auto nothing runs automatically (manual compaction is `lin compact`).
func compactConfigFromFlags(flags *parsedFlags) (*chat.CompactConfig, error) {
	compact := &chat.CompactConfig{
		Auto:            flags.bools["compact-auto"],
		AllowSmallModel: flags.bools["compact-allow-small-model"],
		// Unset headroom means the DSH policy default; an explicit
		// --compact-headroom-tokens value (including 0) overrides it below.
		HeadroomTokens: chat.DefaultHeadroomTokens,
	}
	configured := compact.Auto
	if compact.AllowSmallModel {
		configured = true
	}
	if value, present := flags.values["compact-context-window"]; present {
		parsed, err := parsePositiveInteger("--compact-context-window", value)
		if err != nil {
			return nil, err
		}
		compact.Window = int(parsed)
		configured = true
	}
	if value, present := flags.values["compact-headroom-tokens"]; present {
		parsed, err := parseNonNegativeInteger("--compact-headroom-tokens", value)
		if err != nil {
			return nil, err
		}
		compact.HeadroomTokens = int(parsed)
		configured = true
	}
	if value, present := flags.values["compact-retain-tokens"]; present {
		parsed, err := parsePositiveInteger("--compact-retain-tokens", value)
		if err != nil {
			return nil, err
		}
		compact.RetainTokens = int(parsed)
		configured = true
	}
	if value, present := flags.values["compact-threshold-ratio"]; present {
		parsed, err := parseRatio("--compact-threshold-ratio", value)
		if err != nil {
			return nil, err
		}
		compact.ThresholdRatio = parsed
		configured = true
	}
	if value, present := flags.values["compact-retain-ratio"]; present {
		parsed, err := parseRatio("--compact-retain-ratio", value)
		if err != nil {
			return nil, err
		}
		compact.RetainRatio = parsed
		configured = true
	}
	if value, present := flags.values["compact-max-summary-tokens"]; present {
		parsed, err := parsePositiveInteger("--compact-max-summary-tokens", value)
		if err != nil {
			return nil, err
		}
		compact.MaxSummaryTokens = int(parsed)
		configured = true
	}
	if value, present := flags.values["compact-keep-snapshots"]; present {
		parsed, err := parseNonNegativeInteger("--compact-keep-snapshots", value)
		if err != nil {
			return nil, err
		}
		compact.KeepSnapshots = int(parsed)
		configured = true
	}
	if !configured {
		return nil, nil
	}
	if compact.RetainTokens > 0 && compact.RetainRatio > 0 {
		return nil, usagef("--compact-retain-ratio and --compact-retain-tokens are mutually exclusive")
	}
	return compact, nil
}

// fileExists reports whether path is an existing regular file.
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
