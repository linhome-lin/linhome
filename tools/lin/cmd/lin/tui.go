package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/tui"
)

const tuiUsage = `lin tui — native terminal UI for the lin workshop harness (no web, no browser)

usage:
  lin tui [options]

The TUI runs the same agent loop as "lin chat": one isolated workshop home, the
same v4 journal, the same gateway and tools, the same compaction transaction.
It adds a scrolling transcript, a status line, a paste-safe multi-line input
editor, a session picker, and runtime commands. Flags are the chat flags; the
surface-specific ones are listed at the end.

command line options:
  --home <dir>          isolated workshop home (default: $LIN_HOME, else <cwd>/.lin-home)
  --workspace <dir>     tool workspace inside the home (default: <home>/workspace)
  --model <id>          model id (default: deepseek-flash)
  --provider <id>       durable model route: deepseek-official (default),
                        deepseek-account, or "local" for the loopback llama.cpp
                        runtime
  --agent-preset <id>   header agentPreset recorded at creation (default: standard)
  --permission-preset <name>
                        read-only, workspace-write (default), or danger-full-access
  --title <text>        explicit session title
  --session-id <id>     resume that session when stored, otherwise create it
                        (default: a fresh session-<uuid>)
  --effort <level>      off, low, high, or max (default: high)
  --max-turns <n>       agent loop bound per turn (default: 16)
  --max-tokens <n>      per-response output token cap (default: 8192)
  --base-url <url>      Messages API root (default: $DEEPSEEK_BASE_URL, else the
                        shipped DeepSeek endpoint; a loopback URL needs no key)
  --local-cache-root <dir>
                        local runtime state root (default: $LIN_LOCAL_CACHE, else
                        the repository cache)
  --fallback-remote     with --provider local, fail over to the remote route when
                        the sidecar is unhealthy
  --fallback-base-url <url>, --fallback-model <id>
                        remote fallback route details
  --cache-control       send explicit prompt-cache breakpoints
  --memory-db <path>, --memory-write, --memory-space <name>,
  --memory-inject-bytes <n>
                        living-memory attachment (read-only by default; the live
                        plugin store is refused)
  --compact-auto        compact at a turn boundary when over threshold
  --compact-context-window <n>, --compact-threshold-ratio <f>,
  --compact-headroom-tokens <n>, --compact-retain-ratio <f>,
  --compact-retain-tokens <n>, --compact-max-summary-tokens <n>,
  --compact-keep-snapshots <n>
                        compaction policy
  --turn-timeout <seconds>
                        cancel a turn that runs longer than this (default: 0, no
                        deadline; ctrl+c always cancels)

in-TUI commands: /help /new /sessions /resume [id] /model [id]
  /provider [local|remote] /local [start|stop|status] /compact [--dry-run]
  /memory [stats|search <q>|timeline [n]|get <id>|board] /quit
keys: enter send, alt+enter newline, tab completes a command, up/down history,
  pgup/pgdn scroll, home/end transcript top/bottom, ctrl+c cancels a turn and
  needs a second press to quit when idle, ctrl+d quits on empty input.

home safety: the workshop home must not overlap the live DSH home (DSH_HOME) or
this line's live home (C:\Linhome\home). Local-runtime commands start only the
pinned llama-server on 127.0.0.1; no provider call is made by /local.

exit codes: 0 ok; 1 runtime failure; 2 usage/configuration; 4 safety refusal
`

// runTUI starts the terminal UI. It shares the flag parser and config builder
// with `lin chat`, so both surfaces interpret a flag the same way; the TUI
// supplies its own event sink (the runner's one event stream) and renderer.
func runTUI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, tuiUsage)
		return exitOK
	}
	spec := chatFlagSpecs()
	spec["turn-timeout"] = flagSpec{kind: flagValue}
	flags, err := parseFlags(args, spec)
	if err != nil {
		fmt.Fprintf(stderr, "lin tui: %v\n\n%s", err, tuiUsage)
		return exitUsage
	}
	if len(flags.positional) > 0 {
		fmt.Fprintf(stderr, "lin tui: unexpected arguments %q: start a task inside the TUI instead\n", strings.Join(flags.positional, " "))
		return exitUsage
	}
	config, setup, err := buildChatConfig(flags)
	if err != nil {
		fmt.Fprintf(stderr, "lin tui: %v\n", err)
		return chatConfigExitCode(err)
	}
	if err := chat.ValidateWorkshopHome(config.Home); err != nil {
		fmt.Fprintf(stderr, "lin tui: %v\n", err)
		if journal.IsRefusal(err) {
			return exitRefusal
		}
		return exitRuntime
	}
	turnTimeout := time.Duration(0)
	if value, present := flags.values["turn-timeout"]; present {
		seconds, parseErr := parseNonNegativeInteger("--turn-timeout", value)
		if parseErr != nil {
			fmt.Fprintf(stderr, "lin tui: %v\n", parseErr)
			return exitUsage
		}
		turnTimeout = time.Duration(seconds) * time.Second
	}
	model := newTUIModel(config, setup, turnTimeout)
	program := tea.NewProgram(model, tea.WithInput(stdin), tea.WithOutput(stdout))
	if _, runErr := program.Run(); runErr != nil {
		if errors.Is(runErr, tea.ErrInterrupted) {
			// A terminal-generated interrupt is the same user intent as the
			// in-UI ctrl+c protocol; exiting cleanly leaves the journal final.
			return exitOK
		}
		fmt.Fprintf(stderr, "lin tui: %v\n", runErr)
		return exitRuntime
	}
	return exitOK
}

// newTUIModel builds the model one `lin tui` run drives. It is separated from
// runTUI so the program-level acceptance test can run the same model with a
// scripted input pipe instead of a terminal.
func newTUIModel(config chat.Config, setup *chatRouteSetup, turnTimeout time.Duration) *tui.Model {
	return tui.NewModel(tui.Options{
		Version: journal.Version,
		Config:  config,
		Remote: chat.RouteSpec{
			Provider: setup.remoteProvider,
			Model:    setup.remoteModel,
			BaseURL:  setup.remoteBaseURL,
			APIKey:   setup.remoteAPIKey,
		},
		LocalCacheRoot:   setup.cacheRoot,
		LocalModelPreset: "smoke",
		Fallback:         setup.fallback,
		TurnTimeout:      turnTimeout,
	})
}
