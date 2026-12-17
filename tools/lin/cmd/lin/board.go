package main

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/board"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/tui"
)

const boardUsage = `lin board — the minimal line board (M19 snapshot + M20 read-only live observation + M22 Lin state indicator; no browser)

usage:
  lin board [--live [--session <id>]] [state flags]   open the TUI
  lin board status [--live] [--session <id>] [--json] [state flags]
                                                 print the state and computed header text
  lin board note add <text...> [--from <name>]   add a note from Dima to "Окно для тебя" (unread)
  lin board note read <id> | --all               mark note(s) read by Lin
  lin board task set <text...> | task clear      set/clear "Сейчас:" in "Окно для меня"
  lin board busy [--until <when>] [--note <text>]  set availability "Занят ..."
  lin board free                                 set availability "Свободен"
  lin board worklog add <text...>                append to "Журнал работы"
  lin board context set --phase <p> [--percent <n>] [--note <text>]
                                                 set the context/compaction status
  lin board context clear                        clear the explicit context override (live falls back to the journal)
  lin board brain set --mode local|remote|unknown [--provider <id>] [--model <id>]
                    [--balance <n> [--currency <code>]]
                                                 set the route/account header snapshot
  lin board self set --clarity clear|foggy|strained|overloaded [--load <0-100>]
                     [--health ok|degraded|error] [--mood calm|focused|tired|tense|hopeful|sad|happy]
                     [--issue <text>] [--note <text>]     Lin's explicit self-report
  lin board self show [--json]                    show the self-report, auto suggestion and indicator line
  lin board self auto [--live [--session <id>]] [--metrics <file>]
                                                  derive a suggestion from local metrics only
  lin board self clear [--all]                    drop the self-report (--all: also the auto suggestion)
  lin board help | --help

state flags (every command):
  --home <dir>    base home (default: $LIN_HOME, else <cwd>/.lin-home)
  --state <file>  state file (default: $LIN_BOARD_STATE, else <home>/board-state.json)

live flags (TUI and status only):
  --live          read-only observation of the newest v4 session journal under
                  <home>/sessions (or the session pinned by --session)
  --session <id>  pin one session id (requires --live; default: newest journal by mtime)

--until accepts HH:MM (the next local occurrence: today if still ahead, else
tomorrow) or an RFC3339 instant; the file stores UTC RFC3339. A busy state whose
until has passed renders as "Свободен". --balance applies only to a remote
(rented) brain; local and unknown reject it. Notes may be added while busy: they
wait in "Окно для тебя" until Lin marks them read.

The state file is one JSON document (board-state.json, schemaVersion 1), written
atomically (temp file + fsync + rename). There is no database, no network call,
and no provider spend. The board refuses any state path that overlaps a live
home (DSH_HOME, ~/.dsh, C:\Linhome\home, C:\Linhome).

"Состояние Лина" (M22) is an optional, compatible addition to the same JSON
document ("self": {"report": ..., "auto": ...}; schemaVersion stays 1, old
states load with no self data, older readers ignore the field). It is a
friendly, honest signal — not a medical or mental-health measurement, not a
diagnosis, and not a way to pressure anyone. "self set" is what Lin says about
itself; "self auto" derives a suggestion from local metrics only (state context
percent, unread notes/current task; with --live, the read-only journal view;
with --metrics <file>, an input JSON). Unknown data stays unknown ("unknown");
nothing is invented. Per field the explicit self-report wins over the auto
suggestion; every displayed source carries its age and "(устарел)" when older
than 2h. The TUI paints a "Лин: ..." header line and a highlighted "! issue"
line. Auto never reads C:\Linhome or a live home: use --live on a copied/staged
home (read-only) or pass --metrics <file> (its path is fenced like the state).

--live adds a read-only journal observation: no write, no lease, no network. It
derives the route/provider/model from request/header rows (fallbacks:
request/context, model/selection), the session title, last activity, current
turn/step/status and latest tool call, context pressure (last request/context
window + last assistant usage), and the compaction phase (start/summary/end).
The state file stays authoritative for Dima's notes, availability, task, worklog,
and explicit overrides: a state brain/context set with the CLI wins; live-only
facts come from the journal. "context clear" and "brain set --mode unknown" remove
an override. A copied/staged home is allowed; a path overlapping a live home or a
live journal path is refused (exit 4), and the journal is never written.

TUI keys: q (or ctrl+c) quit; r reload; n or enter opens the note composer;
enter saves the note from Dima; esc cancels; while typing, ctrl+c cancels the
composer. The board re-reads the state file every second, so CLI updates appear
live. With --live it polls the journal on the same ~1s tick (path/mtime cache;
asynchronous decode, so the screen never blocks), keeps the last good snapshot on
a read error, shows a torn final frame from its complete prefix, and follows
rotation to a newer session journal. A malformed state file shows an error screen
until it is fixed and r is pressed.

exit codes: 0 ok, 1 runtime failure, 2 usage/invalid input,
            3 state data error (malformed JSON, schema, or values), 4 safety refusal
`

const boardStatusUsage = `usage: lin board status [--live] [--session <id>] [--state <file>|--home <dir>] [--json]

Read-only. Prints the state path, whether the file exists, the schema version,
update time, the computed brain and availability text, the current task, the
context/compaction status, the "Состояние Лина" indicator (self line, source/age,
issue), the note count (with unread count and unread ids), and the worklog count.
With --live it also prints the read-only journal observation:
session id, journal path, title, live route (provider/model + source), live
context, last activity, status/step/tool summary and compaction phase. --json
emits the raw state plus the computed text fields (statePath, stateExists,
brainText, routeText, availabilityText, contextText, unread) and, with --live, the
full live snapshot (sessionId, title, provider, model, mode, route, routeSource,
status, turn, step, latestTool, activity, context, compaction). The M22 fields
are self, selfEffective, selfText, selfIssue, selfSourceLabel and selfStale.
`

const boardNoteUsage = `lin board note — notes from Dima to Lin ("Окно для тебя")

usage:
  lin board note add <text...> [--from <name>] [state flags]
  lin board note read <id> | --all [state flags]

add appends an unread note (accepted whether or not the line is busy); --from
defaults to "Dima". read marks one note (or every note with --all) read by Lin.
Notes are stored oldest-first and shown newest-first.
`

const boardTaskUsage = `lin board task — set or clear "Сейчас:" in "Окно для меня"

usage:
  lin board task set <text...> [state flags]
  lin board task clear [state flags]

set replaces the current task; clear empties it. The task is the first line of
"Окно для меня".
`

const boardBusyUsage = `lin board busy|free — availability in the status header

usage:
  lin board busy [--until <when>] [--note <text>] [state flags]
  lin board free [state flags]

busy marks the line busy. --until accepts HH:MM (the next local occurrence: today
if still ahead, else tomorrow) or an RFC3339 instant; without --until the line is
busy with no end time. --note is the short reason after "—" (for example
"Работаю. Можешь писать"). free clears the deadline and note and shows "Свободен".
A busy state whose until has passed also renders as "Свободен".
`

const boardWorklogUsage = `lin board worklog — the work log in "Окно для меня"

usage: lin board worklog add <text...> [state flags]

Appends one timestamped entry to "Журнал работы" in "Окно для меня" (shown
newest-first). The worklog keeps the latest 100 entries.
`

const boardContextUsage = `lin board context — context/compaction status in "Окно для меня"

usage:
  lin board context set --phase <phase> [--percent <n>] [--note <text>] [state flags]
  lin board context clear [state flags]

Replaces the context/compaction status. --phase is required and free-form (for
example ok, working, compacting, compacted, high); --percent is optional and
bounded to 0..100; --note is optional free text (for example "12k/32k"). Omitted
--percent and --note are cleared: every run is a full replace.

clear empties the explicit snapshot. In --live mode the board then falls back to
context derived from the journal (window, billed prompt tokens, percent); without
a journal the "Контекст:" line renders "—" again.
`

const boardBrainUsage = `lin board brain — the route/account snapshot in the status header

usage: lin board brain set --mode local|remote|unknown [--provider <id>] [--model <id>]
                           [--balance <n> [--currency <code>]] [state flags]

Replaces the route/account snapshot shown in the status header. mode local shows
the route (if any) and never a balance; mode remote shows provider/model and
"balance: <n> <currency>" when --balance is given, or "balance: unknown" when it
is not; mode unknown is the absent default. --balance is rejected for local and
unknown; --currency requires --balance.
`

const boardSelfUsage = `lin board self — "Состояние Лина": an honest self-report and an auto suggestion

usage:
  lin board self set --clarity clear|foggy|strained|overloaded [--load <0-100>]
                     [--health ok|degraded|error] [--mood calm|focused|tired|tense|hopeful|sad|happy]
                     [--issue <text>] [--note <text>] [state flags]
  lin board self show [--json] [state flags]
  lin board self auto [--live [--session <id>]] [--metrics <file>] [state flags]
  lin board self clear [--all] [state flags]

"Состояние Лина" is a friendly, honest social indicator: a person shows their
internal state (clarity, load, health, mood, an issue) so the other can see
"something may be wrong". It is NOT a medical or mental-health measurement, NOT
a diagnosis, and NOT a tool to pressure or manipulate anyone; a report is a
self-description, not an obligation. All text is plain and NO_COLOR-safe; color
only emphasizes severity.

set replaces the explicit self-report (what Lin says about itself). Every run is
a full replace: omitted fields are cleared and fall back to the auto suggestion.
--clarity is clear|foggy|strained|overloaded; --load is 0..100; --health is
ok|degraded|error; --mood is optional; --issue is short free text; --note is a
one-line human explanation. The report is stamped now with source "self".

show is read-only: it prints the raw report and auto snapshots, the resolved
indicator line ("Лин: ясность ●●●○ · нагрузка 62% · самочувствие ok · настроение
focused · самоотчёт 2 ч назад (устарел)"), the highlighted issue, and source/age.
--json emits statePath, stateExists, schemaVersion, effective, line, issue, source,
sourceLabel, ageSeconds, stale, report, auto, note.

auto derives a suggested state from local metrics only and stores it as the
fallback used when a report field is absent. Metrics are: state context percent,
queue = unread notes, activeTasks = 1 when "Сейчас:" is set; with --live, the
M20 read-only journal view (context percent, compaction count/active, error
signals, last error); with --metrics <file>, an input JSON. Unknown data stays
unknown and is never invented. When no metric is available the auto suggestion
is cleared and "unknown" is printed. The metrics input JSON (all fields
optional; unknown fields ignored; malformed/out-of-range values are exit 3):

  {"contextPercent":0-100,"compactions":N,"compactionActive":bool,"errors":N,
   "queue":N,"activeTasks":N,"reachable":bool,"health":"ok|degraded|error",
   "lastError":"...","source":"...","at":"RFC3339"}

  contextPercent: context used; compactions: observed successful compactions;
  compactionActive: a compaction bracket is open; errors: observed error signals;
  queue/activeTasks: waiting items / active tasks; reachable: backend reachable
  (never probed by the board; input only); health: explicit health override;
  lastError: short last-error text; source: label for the metrics origin; at:
  observation time (defaults to now; an old at is shown as stale).

auto rules (documented in docs/M22-STATE-INDICATOR.md): clarity from context
pressure/compactions/errors; load = max(context percent, 10 per queued item + 20
per active task); health from reachability/errors (no probe); issue from
lastError/errors/compaction/context>=70%/queue>=5. Precedence is per field: the
explicit self-report wins, auto fills only fields the report leaves out; mood
and note are report-only. A report/auto older than 2h is marked "(устарел)".

clear drops the explicit self-report (the auto suggestion stays as fallback);
--all drops both. clear is a no-op (no rewrite) when nothing is set.

Safety: state paths, the --live home/<home>/sessions and the --metrics path are
fenced before any read; a path overlapping a live home (DSH_HOME, ~/.dsh,
C:\Linhome\home, C:\Linhome) or a live journal path is refused (exit 4). auto
never reads C:\Linhome or a live home directly: point --live at a copied/staged
home (read-only) or pass --metrics <file>. No network call, no provider spend.
`

// runBoard dispatches the `lin board` command family. With no subcommand (or
// only state flags) it opens the TUI.
func runBoard(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return runBoardTUI(args, stdin, stdout, stderr)
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, boardUsage)
		return exitOK
	case "status":
		return runBoardStatus(args[1:], stdout, stderr)
	case "note":
		return runBoardNote(args[1:], stdout, stderr)
	case "task":
		return runBoardTask(args[1:], stdout, stderr)
	case "busy":
		return runBoardBusy(args[1:], stdout, stderr)
	case "free":
		return runBoardFree(args[1:], stdout, stderr)
	case "worklog":
		return runBoardWorklog(args[1:], stdout, stderr)
	case "context":
		return runBoardContext(args[1:], stdout, stderr)
	case "brain":
		return runBoardBrain(args[1:], stdout, stderr)
	case "self":
		return runBoardSelf(args[1:], stdout, stderr)
	default:
		if strings.HasPrefix(args[0], "-") {
			return runBoardTUI(args, stdin, stdout, stderr)
		}
		fmt.Fprintf(stderr, "lin board: unknown command %q\n\n%s", args[0], boardUsage)
		return exitUsage
	}
}

// boardFail prints a board error and maps it to the shared exit codes:
// 1 runtime, 2 usage, 3 state data, 4 safety refusal.
func boardFail(stderr io.Writer, err error) int {
	code := classifyExitCode(err)
	fmt.Fprintf(stderr, "lin board: %v\n", err)
	return code
}

// boardCommonFlags returns the state-selection flags every board command takes.
func boardCommonFlags() map[string]flagSpec {
	return map[string]flagSpec{
		"state": {kind: flagValue},
		"home":  {kind: flagValue},
	}
}

// resolveBoardHome resolves the base home: --home > $LIN_HOME > <cwd>/.lin-home.
// It does not fence the result; each caller fences the exact path it will use.
func resolveBoardHome(flags *parsedFlags) (string, error) {
	home := strings.TrimSpace(flags.values["home"])
	if home == "" {
		home = strings.TrimSpace(os.Getenv("LIN_HOME"))
	}
	if home == "" {
		workingDirectory, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("resolve working directory: %w", err)
		}
		home = filepath.Join(workingDirectory, ".lin-home")
	}
	absolute, err := filepath.Abs(home)
	if err != nil {
		return "", fmt.Errorf("resolve home %q: %w", home, err)
	}
	return filepath.Clean(absolute), nil
}

// resolveBoardState resolves the state file path:
//
//	--state > $LIN_BOARD_STATE > <home>/board-state.json
//
// where home is --home, else $LIN_HOME, else <cwd>/.lin-home. The resolved path
// is made absolute and refused when it overlaps a live home or a live journal
// path, so the board can never read or write live DSH state.
func resolveBoardState(flags *parsedFlags) (string, error) {
	candidate := strings.TrimSpace(flags.values["state"])
	if candidate == "" {
		candidate = strings.TrimSpace(os.Getenv("LIN_BOARD_STATE"))
	}
	if candidate == "" {
		home, err := resolveBoardHome(flags)
		if err != nil {
			return "", err
		}
		candidate = filepath.Join(home, board.StateFileName)
	}
	absolute, err := filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve state path %q: %w", candidate, err)
	}
	absolute = filepath.Clean(absolute)
	if err := boardFencePath(absolute, "state path"); err != nil {
		return "", err
	}
	return absolute, nil
}

// resolveLiveHome resolves the home observed by --live (--home > $LIN_HOME >
// <cwd>/.lin-home), makes it absolute, and refuses a path overlapping a live
// home or a live journal root before any journal is touched. A copied/staged
// home is allowed; C:\Linhome, DSH_HOME, ~/.dsh and live journal roots are not.
func resolveLiveHome(flags *parsedFlags) (string, error) {
	home, err := resolveBoardHome(flags)
	if err != nil {
		return "", err
	}
	if err := boardFencePath(home, "live home"); err != nil {
		return "", err
	}
	if err := boardFencePath(filepath.Join(home, "sessions"), "live journal root"); err != nil {
		return "", err
	}
	return home, nil
}

// resolveBoardMetrics resolves an optional --metrics input file to an absolute
// path and refuses any path overlapping a live home or a live journal before it
// is read. An empty flag returns "". The fence is the same lexical M19/M20
// fence the state path and the live home use.
func resolveBoardMetrics(flags *parsedFlags) (string, error) {
	raw := strings.TrimSpace(flags.values["metrics"])
	if raw == "" {
		return "", nil
	}
	absolute, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("resolve metrics file %q: %w", raw, err)
	}
	absolute = filepath.Clean(absolute)
	if err := boardFencePath(absolute, "metrics file"); err != nil {
		return "", err
	}
	return absolute, nil
}

// boardFencePath refuses any path inside (or containing) a live home or a live
// journal root. what names the path in the refusal ("state path", "live home",
// "live journal root").
func boardFencePath(path, what string) error {
	if journal.IsLiveJournalPath(path) {
		return journal.Refusalf("refusing %s %s: it is a live journal path", what, path)
	}
	for _, live := range local.LiveHomes() {
		if journal.IsPathWithin(path, live) || journal.IsPathWithin(live, path) {
			return journal.Refusalf("refusing %s %s: it overlaps the live home %s; choose an isolated directory", what, path, live)
		}
	}
	return nil
}

// loadBoardForUpdate resolves the state path and loads the current state (a
// missing file starts from the default state so a mutation can create it).
func loadBoardForUpdate(flags *parsedFlags) (string, *board.State, error) {
	path, err := resolveBoardState(flags)
	if err != nil {
		return "", nil, err
	}
	state, _, err := board.Load(path)
	if err != nil {
		return "", nil, err
	}
	return path, state, nil
}

// saveBoardState writes the updated state atomically.
func saveBoardState(path string, state *board.State) error {
	if err := board.Save(path, state); err != nil {
		return err
	}
	return nil
}

// runBoardTUI starts the bubbletea board. It is read-only until Dima adds a
// note; the state path and, with --live, the observed live home are fenced
// before the terminal is taken over.
func runBoardTUI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, boardUsage)
		return exitOK
	}
	spec := boardCommonFlags()
	spec["live"] = flagSpec{kind: flagBool}
	spec["session"] = flagSpec{kind: flagValue}
	flags, err := parseFlags(args, spec)
	if err != nil {
		fmt.Fprintf(stderr, "lin board: %v\n\n%s", err, boardUsage)
		return exitUsage
	}
	if len(flags.positional) != 0 {
		fmt.Fprintf(stderr, "lin board: unexpected arguments %q; use a subcommand like \"lin board note add\" or run \"lin board --help\"\n", strings.Join(flags.positional, " "))
		return exitUsage
	}
	live := flags.bools["live"]
	sessionID := strings.TrimSpace(flags.values["session"])
	if sessionID != "" && !live {
		return boardFail(stderr, usagef("--session requires --live"))
	}
	statePath, err := resolveBoardState(flags)
	if err != nil {
		return boardFail(stderr, err)
	}
	options := board.Options{
		StatePath: statePath,
		Version:   journal.Version,
	}
	if live {
		liveHome, homeErr := resolveLiveHome(flags)
		if homeErr != nil {
			return boardFail(stderr, homeErr)
		}
		if sessionID != "" {
			// Fail fast on a pinned session that is not stored under the home,
			// before taking over the terminal; auto-discovery may legitimately
			// find no session yet and shows "not found" on the live board.
			if _, _, found, discoverErr := board.DiscoverLiveJournal(liveHome, sessionID); discoverErr != nil {
				return boardFail(stderr, discoverErr)
			} else if !found {
				return boardFail(stderr, usagef("live session %q not found under %s", sessionID, journal.SessionsRoot(liveHome)))
			}
		}
		options.Live = true
		options.LiveHome = liveHome
		options.LiveSessionID = sessionID
	}
	model := board.NewModel(options)
	program := tea.NewProgram(model, tea.WithInput(stdin), tea.WithOutput(stdout))
	if _, runErr := program.Run(); runErr != nil {
		if errors.Is(runErr, tea.ErrInterrupted) {
			return exitOK
		}
		fmt.Fprintf(stderr, "lin board: %v\n", runErr)
		return exitRuntime
	}
	return exitOK
}

// runBoardStatus prints the board state, human-readable or --json.
func runBoardStatus(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, boardStatusUsage)
		return exitOK
	}
	spec := boardCommonFlags()
	spec["json"] = flagSpec{kind: flagBool}
	spec["live"] = flagSpec{kind: flagBool}
	spec["session"] = flagSpec{kind: flagValue}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return boardFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return boardFail(stderr, usagef("status takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	live := flags.bools["live"]
	sessionID := strings.TrimSpace(flags.values["session"])
	if sessionID != "" && !live {
		return boardFail(stderr, usagef("--session requires --live"))
	}
	path, err := resolveBoardState(flags)
	if err != nil {
		return boardFail(stderr, err)
	}
	now := time.Now()
	var liveHome string
	if live {
		// Fence the observed home before any file is read (the state path was
		// already fenced above).
		liveHome, err = resolveLiveHome(flags)
		if err != nil {
			return boardFail(stderr, err)
		}
	}
	state, exists, err := board.Load(path)
	if err != nil {
		return boardFail(stderr, err)
	}
	var liveSnapshot *board.LiveSnapshot
	if live {
		liveSnapshot, err = board.ReadLive(board.LiveOptions{Home: liveHome, SessionID: sessionID, Now: now})
		if err != nil {
			return boardFail(stderr, err)
		}
	}
	status := board.BuildStatusWithLive(state, path, exists, now, time.Local, liveSnapshot)
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, status)
	}
	fmt.Fprintln(stdout, "lin board status")
	printField(stdout, "state", status.StatePath)
	if status.StateExists {
		printField(stdout, "exists", "yes")
	} else {
		printField(stdout, "exists", "no (defaults shown; a mutating command creates the file)")
	}
	printField(stdout, "schema", strconv.Itoa(status.SchemaVersion))
	printField(stdout, "updated", boardOrNone(status.UpdatedAt))
	printField(stdout, "brain", strings.TrimPrefix(status.BrainText, "brain: "))
	printField(stdout, "availability", status.AvailabilityText)
	printField(stdout, "task", boardOrNone(tui.SanitizeTerminalLine(status.Task)))
	printField(stdout, "context", boardOrNone(status.ContextText))
	printField(stdout, "self", tui.SanitizeTerminalLine(status.SelfText))
	printField(stdout, "self-source", boardOrNone(status.SelfSourceLabel))
	printField(stdout, "self-issue", boardOrNone(tui.SanitizeTerminalLine(status.SelfIssue)))
	printField(stdout, "notes", boardNotesSummary(status))
	printField(stdout, "worklog", boardWorklogSummary(status))
	if live {
		printBoardLiveFields(stdout, status, liveHome, now)
	}
	return exitOK
}

// printBoardLiveFields appends the read-only journal observation to the human
// `lin board status --live` output. All journal-derived strings are
// terminal-sanitized before printing; --json never passes through this path.
func printBoardLiveFields(stdout io.Writer, status board.Status, liveHome string, now time.Time) {
	printField(stdout, "live", "yes (read-only journal observation; no control, no network)")
	printField(stdout, "live-home", liveHome)
	if status.Live == nil || !status.Live.Found {
		printField(stdout, "session", "<none>")
		if status.Live != nil && strings.TrimSpace(status.Live.Error) != "" {
			printField(stdout, "live-note", tui.SanitizeTerminalLine(status.Live.Error))
		}
		return
	}
	live := status.Live
	printField(stdout, "session", tui.SanitizeTerminalLine(live.SessionID))
	printField(stdout, "journal", live.JournalPath)
	printField(stdout, "title", boardOrNone(tui.SanitizeTerminalLine(live.Title)))
	printField(stdout, "live-route", tui.SanitizeTerminalLine(board.FormatLiveRoute(live)))
	liveContext := board.FormatLiveContext(live)
	if strings.TrimSpace(liveContext) == "" {
		liveContext = "unknown"
	}
	printField(stdout, "live-context", tui.SanitizeTerminalLine(liveContext))
	printField(stdout, "activity", boardOrNone(board.FormatLiveActivity(live, now, time.Local)))
	printField(stdout, "status", board.FormatLiveStatus(live))
	printField(stdout, "compaction", board.FormatLiveCompaction(live, now, time.Local))
}

// boardNotesSummary renders "N (U unread: id, ...)" for the human status line.
func boardNotesSummary(status board.Status) string {
	if len(status.Notes) == 0 {
		return "0"
	}
	if status.Unread == 0 {
		return fmt.Sprintf("%d (0 unread)", len(status.Notes))
	}
	unread := make([]string, 0, status.Unread)
	for _, note := range status.Notes {
		if !note.Read {
			unread = append(unread, tui.SanitizeTerminalLine(note.ID))
		}
	}
	return fmt.Sprintf("%d (%d unread: %s)", len(status.Notes), status.Unread, strings.Join(unread, ", "))
}

// boardWorklogSummary renders the worklog count for the human status line.
func boardWorklogSummary(status board.Status) string {
	if len(status.Worklog) == 1 {
		return "1 entry"
	}
	return fmt.Sprintf("%d entries", len(status.Worklog))
}

// boardOrNone renders an empty field as <none>.
func boardOrNone(value string) string {
	if strings.TrimSpace(value) == "" {
		return "<none>"
	}
	return value
}

// runBoardNote dispatches `lin board note ...`.
func runBoardNote(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, boardNoteUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, boardNoteUsage)
		return exitOK
	case "add":
		return runBoardNoteAdd(args[1:], stdout, stderr)
	case "read":
		return runBoardNoteRead(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin board note: unknown command %q\n\n%s", args[0], boardNoteUsage)
		return exitUsage
	}
}

// runBoardNoteAdd appends one note from Dima.
func runBoardNoteAdd(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, boardNoteUsage)
		return exitOK
	}
	spec := boardCommonFlags()
	spec["from"] = flagSpec{kind: flagValue}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return boardFail(stderr, err)
	}
	if len(flags.positional) == 0 {
		return boardFail(stderr, usagef("note add expects note text (use \"lin board note add -- <text>\")"))
	}
	text := strings.Join(flags.positional, " ")
	path, state, err := loadBoardForUpdate(flags)
	if err != nil {
		return boardFail(stderr, err)
	}
	note, err := state.AddNote(text, flags.values["from"], time.Now())
	if err != nil {
		return boardFail(stderr, err)
	}
	if err := saveBoardState(path, state); err != nil {
		return boardFail(stderr, err)
	}
	printField(stdout, "note", note.ID)
	printField(stdout, "from", tui.SanitizeTerminalLine(note.From))
	printField(stdout, "created", note.CreatedAt)
	printField(stdout, "unread", strconv.Itoa(board.UnreadCount(state.Notes)))
	printField(stdout, "state", path)
	return exitOK
}

// runBoardNoteRead marks one note or all notes read.
func runBoardNoteRead(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, boardNoteUsage)
		return exitOK
	}
	spec := boardCommonFlags()
	spec["all"] = flagSpec{kind: flagBool}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return boardFail(stderr, err)
	}
	all := flags.bools["all"]
	if all && len(flags.positional) != 0 {
		return boardFail(stderr, usagef("note read takes either one note id or --all, not both"))
	}
	if !all && len(flags.positional) != 1 {
		return boardFail(stderr, usagef("note read expects exactly one note id, or --all"))
	}
	path, state, err := loadBoardForUpdate(flags)
	if err != nil {
		return boardFail(stderr, err)
	}
	marked, err := state.MarkRead(flags.positional, all, time.Now())
	if err != nil {
		return boardFail(stderr, err)
	}
	if marked > 0 {
		if err := saveBoardState(path, state); err != nil {
			return boardFail(stderr, err)
		}
	}
	printField(stdout, "marked-read", strconv.Itoa(marked))
	printField(stdout, "unread", strconv.Itoa(board.UnreadCount(state.Notes)))
	printField(stdout, "state", path)
	return exitOK
}

// runBoardTask dispatches `lin board task set|clear`.
func runBoardTask(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, boardTaskUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, boardTaskUsage)
		return exitOK
	case "set":
		if wantsHelp(args[1:]) {
			fmt.Fprint(stdout, boardTaskUsage)
			return exitOK
		}
		flags, err := parseFlags(args[1:], boardCommonFlags())
		if err != nil {
			return boardFail(stderr, err)
		}
		if len(flags.positional) == 0 {
			return boardFail(stderr, usagef("task set expects task text (use \"lin board task clear\" to clear it)"))
		}
		path, state, err := loadBoardForUpdate(flags)
		if err != nil {
			return boardFail(stderr, err)
		}
		if err := state.SetTask(strings.Join(flags.positional, " "), time.Now()); err != nil {
			return boardFail(stderr, err)
		}
		if err := saveBoardState(path, state); err != nil {
			return boardFail(stderr, err)
		}
		printField(stdout, "task", tui.SanitizeTerminalLine(state.Task))
		printField(stdout, "state", path)
		return exitOK
	case "clear":
		if wantsHelp(args[1:]) {
			fmt.Fprint(stdout, boardTaskUsage)
			return exitOK
		}
		flags, err := parseFlags(args[1:], boardCommonFlags())
		if err != nil {
			return boardFail(stderr, err)
		}
		if len(flags.positional) != 0 {
			return boardFail(stderr, usagef("task clear takes no positional arguments"))
		}
		path, state, err := loadBoardForUpdate(flags)
		if err != nil {
			return boardFail(stderr, err)
		}
		state.ClearTask(time.Now())
		if err := saveBoardState(path, state); err != nil {
			return boardFail(stderr, err)
		}
		printField(stdout, "task", "<none>")
		printField(stdout, "state", path)
		return exitOK
	default:
		fmt.Fprintf(stderr, "lin board task: unknown command %q\n\n%s", args[0], boardTaskUsage)
		return exitUsage
	}
}

// runBoardBusy sets the busy availability ("Занят ...").
func runBoardBusy(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, boardBusyUsage)
		return exitOK
	}
	spec := boardCommonFlags()
	spec["until"] = flagSpec{kind: flagValue}
	spec["note"] = flagSpec{kind: flagValue}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return boardFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return boardFail(stderr, usagef("busy takes no positional arguments (got %q); use --until and --note", strings.Join(flags.positional, " ")))
	}
	now := time.Now()
	var until *time.Time
	if raw := strings.TrimSpace(flags.values["until"]); raw != "" {
		resolved, parseErr := board.ParseUntil(raw, now, time.Local)
		if parseErr != nil {
			return boardFail(stderr, parseErr)
		}
		if !resolved.After(now) {
			return boardFail(stderr, usagef("--until %q is not in the future; use HH:MM for the next occurrence or a future RFC3339 instant", raw))
		}
		until = &resolved
	}
	path, state, err := loadBoardForUpdate(flags)
	if err != nil {
		return boardFail(stderr, err)
	}
	if err := state.SetBusy(until, flags.values["note"], now); err != nil {
		return boardFail(stderr, err)
	}
	if err := saveBoardState(path, state); err != nil {
		return boardFail(stderr, err)
	}
	printField(stdout, "availability", board.FormatAvailability(state.Availability, now, time.Local))
	if state.Availability.Until != "" {
		printField(stdout, "until", state.Availability.Until)
	}
	if state.Availability.Note != "" {
		printField(stdout, "note", tui.SanitizeTerminalLine(state.Availability.Note))
	}
	printField(stdout, "state", path)
	return exitOK
}

// runBoardFree clears the busy availability ("Свободен").
func runBoardFree(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, boardBusyUsage)
		return exitOK
	}
	flags, err := parseFlags(args, boardCommonFlags())
	if err != nil {
		return boardFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return boardFail(stderr, usagef("free takes no positional arguments"))
	}
	path, state, err := loadBoardForUpdate(flags)
	if err != nil {
		return boardFail(stderr, err)
	}
	now := time.Now()
	state.SetFree(now)
	if err := saveBoardState(path, state); err != nil {
		return boardFail(stderr, err)
	}
	printField(stdout, "availability", board.FormatAvailability(state.Availability, now, time.Local))
	printField(stdout, "state", path)
	return exitOK
}

// runBoardWorklog dispatches `lin board worklog add`.
func runBoardWorklog(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, boardWorklogUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, boardWorklogUsage)
		return exitOK
	case "add":
		if wantsHelp(args[1:]) {
			fmt.Fprint(stdout, boardWorklogUsage)
			return exitOK
		}
		flags, err := parseFlags(args[1:], boardCommonFlags())
		if err != nil {
			return boardFail(stderr, err)
		}
		if len(flags.positional) == 0 {
			return boardFail(stderr, usagef("worklog add expects worklog text"))
		}
		path, state, err := loadBoardForUpdate(flags)
		if err != nil {
			return boardFail(stderr, err)
		}
		entry, err := state.AddWorklog(strings.Join(flags.positional, " "), time.Now())
		if err != nil {
			return boardFail(stderr, err)
		}
		if err := saveBoardState(path, state); err != nil {
			return boardFail(stderr, err)
		}
		printField(stdout, "at", entry.At)
		printField(stdout, "text", tui.SanitizeTerminalLine(entry.Text))
		printField(stdout, "entries", strconv.Itoa(len(state.Worklog)))
		printField(stdout, "state", path)
		return exitOK
	default:
		fmt.Fprintf(stderr, "lin board worklog: unknown command %q\n\n%s", args[0], boardWorklogUsage)
		return exitUsage
	}
}

// runBoardContext dispatches `lin board context set`.
func runBoardContext(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, boardContextUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, boardContextUsage)
		return exitOK
	case "set":
		if wantsHelp(args[1:]) {
			fmt.Fprint(stdout, boardContextUsage)
			return exitOK
		}
		spec := boardCommonFlags()
		spec["phase"] = flagSpec{kind: flagValue}
		spec["percent"] = flagSpec{kind: flagValue}
		spec["note"] = flagSpec{kind: flagValue}
		flags, err := parseFlags(args[1:], spec)
		if err != nil {
			return boardFail(stderr, err)
		}
		if len(flags.positional) != 0 {
			return boardFail(stderr, usagef("context set takes no positional arguments"))
		}
		phase := strings.TrimSpace(flags.values["phase"])
		if phase == "" {
			return boardFail(stderr, usagef("missing required option --phase"))
		}
		var percent *int
		if raw := strings.TrimSpace(flags.values["percent"]); raw != "" {
			value, parseErr := strconv.Atoi(raw)
			if parseErr != nil || value < 0 || value > 100 {
				return boardFail(stderr, usagef("--percent must be an integer between 0 and 100 (got %q)", raw))
			}
			percent = &value
		}
		path, state, err := loadBoardForUpdate(flags)
		if err != nil {
			return boardFail(stderr, err)
		}
		now := time.Now()
		if err := state.SetContext(phase, percent, flags.values["note"], now); err != nil {
			return boardFail(stderr, err)
		}
		if err := saveBoardState(path, state); err != nil {
			return boardFail(stderr, err)
		}
		printField(stdout, "context", tui.SanitizeTerminalLine(board.FormatContext(state.Context)))
		printField(stdout, "state", path)
		return exitOK
	case "clear":
		if wantsHelp(args[1:]) {
			fmt.Fprint(stdout, boardContextUsage)
			return exitOK
		}
		flags, err := parseFlags(args[1:], boardCommonFlags())
		if err != nil {
			return boardFail(stderr, err)
		}
		if len(flags.positional) != 0 {
			return boardFail(stderr, usagef("context clear takes no positional arguments"))
		}
		path, state, err := loadBoardForUpdate(flags)
		if err != nil {
			return boardFail(stderr, err)
		}
		state.ClearContext(time.Now())
		if err := saveBoardState(path, state); err != nil {
			return boardFail(stderr, err)
		}
		printField(stdout, "context", "<none>")
		printField(stdout, "state", path)
		return exitOK
	default:
		fmt.Fprintf(stderr, "lin board context: unknown command %q\n\n%s", args[0], boardContextUsage)
		return exitUsage
	}
}

// runBoardBrain dispatches `lin board brain set`.
func runBoardBrain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, boardBrainUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, boardBrainUsage)
		return exitOK
	case "set":
		if wantsHelp(args[1:]) {
			fmt.Fprint(stdout, boardBrainUsage)
			return exitOK
		}
		spec := boardCommonFlags()
		spec["mode"] = flagSpec{kind: flagValue}
		spec["provider"] = flagSpec{kind: flagValue}
		spec["model"] = flagSpec{kind: flagValue}
		spec["balance"] = flagSpec{kind: flagValue}
		spec["currency"] = flagSpec{kind: flagValue}
		flags, err := parseFlags(args[1:], spec)
		if err != nil {
			return boardFail(stderr, err)
		}
		if len(flags.positional) != 0 {
			return boardFail(stderr, usagef("brain set takes no positional arguments"))
		}
		mode := strings.TrimSpace(flags.values["mode"])
		if mode == "" {
			return boardFail(stderr, usagef("missing required option --mode (local, remote, or unknown)"))
		}
		currency := strings.TrimSpace(flags.values["currency"])
		var balance *board.Balance
		if raw := strings.TrimSpace(flags.values["balance"]); raw != "" {
			remaining, parseErr := strconv.ParseFloat(raw, 64)
			if parseErr != nil || math.IsNaN(remaining) || math.IsInf(remaining, 0) || remaining < 0 {
				return boardFail(stderr, usagef("--balance must be a finite non-negative number (got %q)", raw))
			}
			balance = &board.Balance{Remaining: remaining, Currency: currency}
		} else if currency != "" {
			return boardFail(stderr, usagef("--currency requires --balance"))
		}
		path, state, err := loadBoardForUpdate(flags)
		if err != nil {
			return boardFail(stderr, err)
		}
		now := time.Now()
		if err := state.SetBrain(mode, flags.values["provider"], flags.values["model"], balance, now); err != nil {
			return boardFail(stderr, err)
		}
		if err := saveBoardState(path, state); err != nil {
			return boardFail(stderr, err)
		}
		printField(stdout, "brain", strings.TrimPrefix(tui.SanitizeTerminalLine(board.FormatBrain(state.Brain)), "brain: "))
		printField(stdout, "state", path)
		return exitOK
	default:
		fmt.Fprintf(stderr, "lin board brain: unknown command %q\n\n%s", args[0], boardBrainUsage)
		return exitUsage
	}
}

// runBoardSelf dispatches `lin board self ...`.
func runBoardSelf(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, boardSelfUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, boardSelfUsage)
		return exitOK
	case "set":
		return runBoardSelfSet(args[1:], stdout, stderr)
	case "show":
		return runBoardSelfShow(args[1:], stdout, stderr)
	case "auto":
		return runBoardSelfAuto(args[1:], stdout, stderr)
	case "clear":
		return runBoardSelfClear(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin board self: unknown command %q\n\n%s", args[0], boardSelfUsage)
		return exitUsage
	}
}

// runBoardSelfSet replaces Lin's explicit self-report. Every run is a full
// replace: omitted fields are cleared and fall back to the auto suggestion.
func runBoardSelfSet(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, boardSelfUsage)
		return exitOK
	}
	spec := boardCommonFlags()
	for _, name := range []string{"clarity", "load", "health", "mood", "issue", "note"} {
		spec[name] = flagSpec{kind: flagValue}
	}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return boardFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return boardFail(stderr, usagef("self set takes no positional arguments (got %q); use flags like --clarity and --issue", strings.Join(flags.positional, " ")))
	}
	var load *int
	if raw := strings.TrimSpace(flags.values["load"]); raw != "" {
		value, parseErr := strconv.Atoi(raw)
		if parseErr != nil || value < 0 || value > 100 {
			return boardFail(stderr, usagef("--load must be an integer between 0 and 100 (got %q)", raw))
		}
		load = &value
	}
	path, state, err := loadBoardForUpdate(flags)
	if err != nil {
		return boardFail(stderr, err)
	}
	now := time.Now()
	report := board.SelfReport{
		Clarity: flags.values["clarity"],
		Load:    load,
		Health:  flags.values["health"],
		Mood:    flags.values["mood"],
		Issue:   flags.values["issue"],
		Note:    flags.values["note"],
	}
	if err := state.SetSelfReport(report, now); err != nil {
		return boardFail(stderr, err)
	}
	if err := saveBoardState(path, state); err != nil {
		return boardFail(stderr, err)
	}
	effective := board.ResolveSelf(state)
	printField(stdout, "self", board.FormatSelfLine(effective, now))
	printField(stdout, "issue", boardOrNone(tui.SanitizeTerminalLine(effective.Issue)))
	printField(stdout, "report", board.FormatSelfReport(*state.Self.Report))
	printField(stdout, "at", state.Self.Report.At)
	printField(stdout, "source", board.FormatSelfSourceName(effective.Source))
	printField(stdout, "state", path)
	return exitOK
}

// runBoardSelfShow prints the self-report, the auto suggestion and the resolved
// indicator. It is read-only and never creates the state file.
func runBoardSelfShow(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, boardSelfUsage)
		return exitOK
	}
	spec := boardCommonFlags()
	spec["json"] = flagSpec{kind: flagBool}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return boardFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return boardFail(stderr, usagef("self show takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	path, err := resolveBoardState(flags)
	if err != nil {
		return boardFail(stderr, err)
	}
	state, exists, err := board.Load(path)
	if err != nil {
		return boardFail(stderr, err)
	}
	now := time.Now()
	show := board.BuildSelfShow(state, path, exists, now, time.Local)
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, show)
	}
	fmt.Fprintln(stdout, "lin board self show")
	printField(stdout, "state", show.StatePath)
	if show.StateExists {
		printField(stdout, "exists", "yes")
	} else {
		printField(stdout, "exists", "no (defaults shown; a mutating command creates the file)")
	}
	printField(stdout, "schema", strconv.Itoa(show.SchemaVersion))
	printField(stdout, "self", tui.SanitizeTerminalLine(show.Line))
	printField(stdout, "issue", boardOrNone(tui.SanitizeTerminalLine(show.Issue)))
	printField(stdout, "source", board.FormatSelfSourceName(show.Source))
	printField(stdout, "source-label", boardOrNone(show.SourceLabel))
	printField(stdout, "stale", boardYesNo(show.Stale))
	if show.Report != nil {
		printField(stdout, "report", board.FormatSelfReport(*show.Report))
	} else {
		printField(stdout, "report", "<none>")
	}
	if show.Auto != nil {
		printField(stdout, "auto", board.FormatSelfAuto(*show.Auto))
		if show.Auto.Basis != nil {
			printField(stdout, "auto-basis", board.FormatSelfBasis(*show.Auto.Basis))
		} else {
			printField(stdout, "auto-basis", "<none>")
		}
	} else {
		printField(stdout, "auto", "<none>")
		printField(stdout, "auto-basis", "<none>")
	}
	printField(stdout, "note", boardOrNone(tui.SanitizeTerminalLine(show.Note)))
	return exitOK
}

// runBoardSelfAuto derives the auto suggestion from local metrics only and
// stores it as the fallback for report fields that are not set. When no metric
// is available the auto suggestion is cleared and "unknown" is printed: nothing
// is invented. The state path, the --live home/<home>/sessions and the
// --metrics path are all fenced before any read.
func runBoardSelfAuto(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, boardSelfUsage)
		return exitOK
	}
	spec := boardCommonFlags()
	spec["live"] = flagSpec{kind: flagBool}
	spec["session"] = flagSpec{kind: flagValue}
	spec["metrics"] = flagSpec{kind: flagValue}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return boardFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return boardFail(stderr, usagef("self auto takes no positional arguments (got %q); use --live and/or --metrics", strings.Join(flags.positional, " ")))
	}
	live := flags.bools["live"]
	sessionID := strings.TrimSpace(flags.values["session"])
	if sessionID != "" && !live {
		return boardFail(stderr, usagef("--session requires --live"))
	}

	// Fence every path before any read: state, live home/sessions, metrics file.
	statePath, err := resolveBoardState(flags)
	if err != nil {
		return boardFail(stderr, err)
	}
	var liveHome string
	if live {
		liveHome, err = resolveLiveHome(flags)
		if err != nil {
			return boardFail(stderr, err)
		}
	}
	metricsPath, err := resolveBoardMetrics(flags)
	if err != nil {
		return boardFail(stderr, err)
	}

	now := time.Now()
	state, exists, err := board.Load(statePath)
	if err != nil {
		return boardFail(stderr, err)
	}
	var metricsInput *board.SelfMetrics
	if metricsPath != "" {
		parsed, parseErr := board.LoadSelfMetrics(metricsPath)
		if parseErr != nil {
			return boardFail(stderr, parseErr)
		}
		metricsInput = &parsed
	}
	var liveSnapshot *board.LiveSnapshot
	if live {
		liveSnapshot, err = board.ReadLive(board.LiveOptions{Home: liveHome, SessionID: sessionID, Now: now})
		if err != nil {
			return boardFail(stderr, err)
		}
	}

	metrics := board.MergeSelfMetrics(board.SelfMetricsInput{
		State:       state,
		StateExists: exists,
		Live:        liveSnapshot,
		Input:       metricsInput,
	})
	auto := board.DeriveSelfAuto(metrics, now)
	if board.SelfAutoEmpty(auto) {
		// No metric is available: say unknown, do not invent, and drop any
		// previous auto suggestion so a stale suggestion cannot linger.
		changed := state.ClearSelfAuto(now)
		if changed {
			if err := saveBoardState(statePath, state); err != nil {
				return boardFail(stderr, err)
			}
		}
		if live {
			printBoardSelfLive(stdout, liveSnapshot, liveHome)
		}
		printField(stdout, "auto", "unknown")
		printField(stdout, "auto-clarity", "unknown")
		printField(stdout, "auto-load", "unknown")
		printField(stdout, "auto-health", "unknown")
		printField(stdout, "auto-issue", "<none>")
		printField(stdout, "auto-note", "no local metric values available (state, live and --metrics supplied no signal); nothing stored")
		printBoardSelfEffective(stdout, state, now)
		printField(stdout, "state", statePath)
		return exitOK
	}
	if err := state.SetSelfAuto(auto, now); err != nil {
		return boardFail(stderr, err)
	}
	if err := saveBoardState(statePath, state); err != nil {
		return boardFail(stderr, err)
	}
	if live {
		printBoardSelfLive(stdout, liveSnapshot, liveHome)
	}
	printField(stdout, "auto-clarity", boardOrUnknown(auto.Clarity))
	printField(stdout, "auto-load", boardSelfLoad(auto.Load))
	printField(stdout, "auto-health", boardOrUnknown(auto.Health))
	printField(stdout, "auto-issue", boardOrNone(tui.SanitizeTerminalLine(auto.Issue)))
	printField(stdout, "auto-at", auto.At)
	basisSource := ""
	if auto.Basis != nil {
		basisSource = auto.Basis.Source
	}
	printField(stdout, "auto-source", boardOrUnknown(basisSource))
	if auto.Basis != nil {
		printField(stdout, "auto-basis", board.FormatSelfBasis(*auto.Basis))
	} else {
		printField(stdout, "auto-basis", "<none>")
	}
	printBoardSelfEffective(stdout, state, now)
	printField(stdout, "state", statePath)
	return exitOK
}

// printBoardSelfEffective prints the effective indicator after precedence
// (self-report over auto) for the current state.
func printBoardSelfEffective(stdout io.Writer, state *board.State, now time.Time) {
	effective := board.ResolveSelf(state)
	printField(stdout, "self", board.FormatSelfLine(effective, now))
	printField(stdout, "issue", boardOrNone(tui.SanitizeTerminalLine(effective.Issue)))
	printField(stdout, "source", board.FormatSelfSourceName(effective.Source))
}

// printBoardSelfLive prints the optional --live observation used by self auto.
func printBoardSelfLive(stdout io.Writer, live *board.LiveSnapshot, liveHome string) {
	printField(stdout, "live-home", liveHome)
	if live == nil || !live.Found {
		printField(stdout, "live", "<none>")
		if live != nil && strings.TrimSpace(live.Error) != "" {
			printField(stdout, "live-note", tui.SanitizeTerminalLine(live.Error))
		}
		return
	}
	printField(stdout, "live", tui.SanitizeTerminalLine(live.SessionID))
}

// runBoardSelfClear drops the explicit self-report (and with --all the auto
// suggestion too). It is a no-op that does not rewrite the file when nothing is
// set.
func runBoardSelfClear(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, boardSelfUsage)
		return exitOK
	}
	spec := boardCommonFlags()
	spec["all"] = flagSpec{kind: flagBool}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return boardFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return boardFail(stderr, usagef("self clear takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	path, state, err := loadBoardForUpdate(flags)
	if err != nil {
		return boardFail(stderr, err)
	}
	now := time.Now()
	all := flags.bools["all"]
	changed := false
	if all {
		changed = state.ClearSelf(now)
	} else {
		changed = state.ClearSelfReport(now)
	}
	if changed {
		if err := saveBoardState(path, state); err != nil {
			return boardFail(stderr, err)
		}
	}
	autoState := "none"
	if state.Self != nil && state.Self.Auto != nil {
		autoState = "kept"
	}
	printField(stdout, "self-report", "<none>")
	printField(stdout, "self-auto", autoState)
	printField(stdout, "changed", boardYesNo(changed))
	printField(stdout, "state", path)
	return exitOK
}

// boardSelfLoad renders an optional load percent for the `self auto` human
// output, or "unknown" when the metric was not available.
func boardSelfLoad(load *int) string {
	if load == nil {
		return "unknown"
	}
	return strconv.Itoa(*load) + "%"
}

// boardOrUnknown renders an empty field as "unknown".
func boardOrUnknown(value string) string {
	if strings.TrimSpace(value) == "" {
		return "unknown"
	}
	return value
}

// boardYesNo renders a boolean as yes/no for human output.
func boardYesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}
