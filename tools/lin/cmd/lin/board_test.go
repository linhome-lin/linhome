package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/board"
)

// clearBoardEnv keeps a test independent from any board state/home in the
// ambient environment. Individual tests set what they need afterwards.
func clearBoardEnv(t *testing.T) {
	t.Helper()
	t.Setenv("LIN_BOARD_STATE", "")
	t.Setenv("LIN_HOME", "")
}

// boardCLI invokes the CLI as `lin board <args...>`.
func boardCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr strings.Builder
	code := runWithInput(append([]string{"board"}, args...), strings.NewReader(""), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// boardField extracts one padded `printField` value (e.g. "brain:          x")
// from a board command's human output.
func boardField(t *testing.T, stdout, name string) string {
	t.Helper()
	for _, line := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(line, name+":") {
			return strings.TrimSpace(strings.TrimPrefix(line, name+":"))
		}
	}
	t.Fatalf("output has no %q field:\n%s", name, stdout)
	return ""
}

// readBoardFile loads the state file as the board package sees it.
func readBoardFile(t *testing.T, path string) *board.State {
	t.Helper()
	state, exists, err := board.Load(path)
	if err != nil {
		t.Fatalf("load board state %s: %v", path, err)
	}
	if !exists {
		t.Fatalf("board state %s does not exist", path)
	}
	return state
}

func TestBoardHelpAndRootUsage(t *testing.T) {
	clearBoardEnv(t)
	var helpOut, helpErr, versionOut, versionErr strings.Builder
	code := runWithInput([]string{"help"}, strings.NewReader(""), &helpOut, &helpErr)
	if code != exitOK || !strings.Contains(helpOut.String(), "lin board [status|note|task|busy|free|worklog|context|brain]") {
		t.Fatalf("root help: code=%d\n%s", code, helpOut.String())
	}
	code = runWithInput([]string{"version"}, strings.NewReader(""), &versionOut, &versionErr)
	if code != exitOK || strings.TrimSpace(versionOut.String()) != "lin 0.15.0" {
		t.Fatalf("version: code=%d stdout=%q", code, versionOut.String())
	}

	code, stdout, stderr := boardCLI(t, "--help")
	if code != exitOK || stderr != "" {
		t.Fatalf("board --help: code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{
		"lin board status", "note add", "task set", "busy", "free", "worklog add",
		"context set", "brain set", "--state", "--home", "LIN_BOARD_STATE",
		"Окно для тебя", "Окно для меня", "TUI keys", "exit codes",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("board help missing %q:\n%s", want, stdout)
		}
	}
	code, stdout, _ = boardCLI(t, "status", "--help")
	if code != exitOK || !strings.Contains(stdout, "lin board status") {
		t.Fatalf("status help: code=%d stdout=%q", code, stdout)
	}
	code, stdout, _ = boardCLI(t, "note", "--help")
	if code != exitOK || !strings.Contains(stdout, "note add") || !strings.Contains(stdout, "note read") {
		t.Fatalf("note help: code=%d stdout=%q", code, stdout)
	}
	code, stdout, _ = boardCLI(t, "brain", "set", "--help")
	if code != exitOK || !strings.Contains(stdout, "balance") {
		t.Fatalf("brain set help: code=%d stdout=%q", code, stdout)
	}

	for _, bad := range [][]string{
		{"bogus"},
		{"status", "extra"},
		{"note", "bogus"},
		{"note", "add"},
		{"note", "read"},
		{"note", "read", "n-1", "--all"},
		{"task"},
		{"task", "set"},
		{"worklog", "add"},
		{"context", "set"},
		{"context", "set", "--phase", "ok", "--percent", "101"},
		{"context", "set", "--phase", "ok", "--percent", "x"},
		{"brain", "set"},
		{"brain", "set", "--mode", "other"},
		{"brain", "set", "--mode", "local", "--balance", "5"},
		{"brain", "set", "--mode", "remote", "--currency", "USD"},
		{"brain", "set", "--mode", "remote", "--balance", "-1"},
		{"brain", "set", "--mode", "remote", "--balance", "NaN"},
		{"busy", "--until", "soon"},
		{"busy", "--until", "25:00"},
		{"busy", "positional"},
		{"free", "positional"},
	} {
		code, _, stderr := boardCLI(t, bad...)
		if code != exitUsage {
			t.Fatalf("board %v: code=%d (want %d) stderr=%q", bad, code, exitUsage, stderr)
		}
		if !strings.HasPrefix(stderr, "lin board") {
			t.Fatalf("board %v: stderr missing prefix: %q", bad, stderr)
		}
	}
	code, _, stderr = boardCLI(t, "--bogus")
	if code != exitUsage || !strings.Contains(stderr, "unknown option") {
		t.Fatalf("unknown flag: code=%d stderr=%q", code, stderr)
	}
}

func TestBoardStatusMissingStateIsReadOnly(t *testing.T) {
	clearBoardEnv(t)
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	code, stdout, stderr := boardCLI(t, "status", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("status missing: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "lin board status") {
		t.Fatalf("status output lacks the heading:\n%s", stdout)
	}
	if got := boardField(t, stdout, "state"); got != statePath {
		t.Fatalf("state field = %q, want %q", got, statePath)
	}
	if got := boardField(t, stdout, "exists"); !strings.HasPrefix(got, "no (defaults shown") {
		t.Fatalf("exists field = %q", got)
	}
	if got := boardField(t, stdout, "schema"); got != "1" {
		t.Fatalf("schema field = %q", got)
	}
	if got := boardField(t, stdout, "updated"); got != "<none>" {
		t.Fatalf("updated field = %q", got)
	}
	if got := boardField(t, stdout, "brain"); got != "unknown" {
		t.Fatalf("brain field = %q", got)
	}
	if got := boardField(t, stdout, "availability"); got != "Свободен" {
		t.Fatalf("availability field = %q", got)
	}
	if got := boardField(t, stdout, "task"); got != "<none>" {
		t.Fatalf("task field = %q", got)
	}
	if got := boardField(t, stdout, "context"); got != "<none>" {
		t.Fatalf("context field = %q", got)
	}
	if got := boardField(t, stdout, "notes"); got != "0" {
		t.Fatalf("notes field = %q", got)
	}
	if got := boardField(t, stdout, "worklog"); got != "0 entries" {
		t.Fatalf("worklog field = %q", got)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("status created the state file: %v", err)
	}

	code, stdout, stderr = boardCLI(t, "status", "--json", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("status --json missing: code=%d stderr=%q", code, stderr)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
		t.Fatalf("status --json is not JSON: %v\n%s", err, stdout)
	}
	for _, key := range []string{"statePath", "stateExists", "schemaVersion", "brain", "brainText", "availability", "availabilityText", "context", "contextText", "notes", "unread", "worklog"} {
		if _, ok := raw[key]; !ok {
			t.Fatalf("status --json missing key %q:\n%s", key, stdout)
		}
	}
	var status board.Status
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.StateExists || status.SchemaVersion != board.SchemaVersion || status.Unread != 0 || len(status.Notes) != 0 {
		t.Fatalf("missing status = %+v", status)
	}
	if status.BrainText != "brain: unknown" || status.AvailabilityText != "Свободен" || status.ContextText != "" {
		t.Fatalf("missing status text = %q / %q / %q", status.BrainText, status.AvailabilityText, status.ContextText)
	}
	if status.StatePath != statePath {
		t.Fatalf("statePath = %q, want %q", status.StatePath, statePath)
	}
}

func TestBoardMutationsAndStatusCLI(t *testing.T) {
	clearBoardEnv(t)
	statePath := filepath.Join(t.TempDir(), "board-state.json")

	// brain set (remote, with balance)
	code, stdout, stderr := boardCLI(t,
		"brain", "set",
		"--mode", "remote", "--provider", "deepseek", "--model", "deepseek-flash",
		"--balance", "12.50", "--currency", "USD",
		"--state", statePath,
	)
	if code != exitOK || stderr != "" {
		t.Fatalf("brain set: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "brain"); got != "remote · deepseek/deepseek-flash · balance: 12.50 USD" {
		t.Fatalf("brain set output = %q", got)
	}
	state := readBoardFile(t, statePath)
	if state.SchemaVersion != board.SchemaVersion || state.Brain.Mode != board.ModeRemote || state.Brain.Balance == nil || state.Brain.Balance.Remaining != 12.5 || state.Brain.Balance.Currency != "USD" {
		t.Fatalf("saved brain = %+v schema=%d", state.Brain, state.SchemaVersion)
	}

	// busy with an explicit future deadline and a note
	future := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	code, stdout, stderr = boardCLI(t, "busy", "--until", future.Format(time.RFC3339), "--note", "Работаю. Можешь писать", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("busy: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "availability"); !strings.HasPrefix(got, "Занят до ") {
		t.Fatalf("busy availability field = %q", got)
	}
	if got := boardField(t, stdout, "until"); got != future.Format(time.RFC3339) {
		t.Fatalf("busy until field = %q", got)
	}
	if got := boardField(t, stdout, "note"); got != "Работаю. Можешь писать" {
		t.Fatalf("busy note field = %q", got)
	}
	state = readBoardFile(t, statePath)
	if state.Availability.State != board.AvailabilityBusy || state.Availability.Until != future.Format(time.RFC3339) || state.Availability.Note != "Работаю. Можешь писать" {
		t.Fatalf("saved availability = %+v", state.Availability)
	}

	// Notes may be added while the line is busy; they wait unread.
	code, stdout, stderr = boardCLI(t, "note", "add", "Не", "забудь", "про", "тесты.", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("note add: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "note"); got != "n-1" {
		t.Fatalf("note add id = %q", got)
	}
	if got := boardField(t, stdout, "from"); got != "Dima" {
		t.Fatalf("note add from = %q", got)
	}
	if got := boardField(t, stdout, "unread"); got != "1" {
		t.Fatalf("note add unread = %q", got)
	}
	code, stdout, stderr = boardCLI(t, "note", "add", "Второе", "--from", "Dima", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("second note add: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if got := boardField(t, stdout, "note"); got != "n-2" {
		t.Fatalf("second note id = %q", got)
	}
	if got := boardField(t, stdout, "unread"); got != "2" {
		t.Fatalf("second note unread = %q", got)
	}
	state = readBoardFile(t, statePath)
	if len(state.Notes) != 2 || state.Notes[0].Text != "Не забудь про тесты." || state.Notes[1].Text != "Второе" || state.Notes[0].Read || state.Notes[1].Read {
		t.Fatalf("saved notes = %+v", state.Notes)
	}

	// status human + JSON reflect notes and unread ids
	code, stdout, stderr = boardCLI(t, "status", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("status: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "exists"); got != "yes" {
		t.Fatalf("status exists = %q", got)
	}
	if got := boardField(t, stdout, "brain"); got != "remote · deepseek/deepseek-flash · balance: 12.50 USD" {
		t.Fatalf("status brain = %q", got)
	}
	if got := boardField(t, stdout, "availability"); !strings.HasPrefix(got, "Занят до ") {
		t.Fatalf("status availability = %q", got)
	}
	if got := boardField(t, stdout, "notes"); got != "2 (2 unread: n-1, n-2)" {
		t.Fatalf("status notes = %q", got)
	}
	if got := boardField(t, stdout, "worklog"); got != "0 entries" {
		t.Fatalf("status worklog = %q", got)
	}
	if got := boardField(t, stdout, "task"); got != "<none>" {
		t.Fatalf("status task = %q", got)
	}
	if got := boardField(t, stdout, "context"); got != "<none>" {
		t.Fatalf("status context = %q", got)
	}
	code, stdout, stderr = boardCLI(t, "status", "--json", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("status --json: code=%d stderr=%q", code, stderr)
	}
	var status board.Status
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("decode status: %v\n%s", err, stdout)
	}
	if !status.StateExists || status.SchemaVersion != board.SchemaVersion || status.Unread != 2 || len(status.Notes) != 2 {
		t.Fatalf("status = %+v", status)
	}
	if status.BrainText != "brain: remote · deepseek/deepseek-flash · balance: 12.50 USD" {
		t.Fatalf("BrainText = %q", status.BrainText)
	}
	if !strings.HasPrefix(status.AvailabilityText, "Занят до ") || !strings.HasSuffix(status.AvailabilityText, "— Работаю. Можешь писать") {
		t.Fatalf("AvailabilityText = %q", status.AvailabilityText)
	}
	if status.Availability.State != board.AvailabilityBusy || status.Availability.Until != future.Format(time.RFC3339) {
		t.Fatalf("raw availability = %+v", status.Availability)
	}

	// note read: one, idempotent re-read, unknown id, then --all
	code, stdout, _ = boardCLI(t, "note", "read", "n-1", "--state", statePath)
	if code != exitOK || boardField(t, stdout, "marked-read") != "1" || boardField(t, stdout, "unread") != "1" {
		t.Fatalf("note read n-1: code=%d stdout=%q", code, stdout)
	}
	state = readBoardFile(t, statePath)
	if !state.Notes[0].Read || state.Notes[1].Read {
		t.Fatalf("notes after read n-1 = %+v", state.Notes)
	}
	code, stdout, _ = boardCLI(t, "note", "read", "n-1", "--state", statePath)
	if code != exitOK || boardField(t, stdout, "marked-read") != "0" || boardField(t, stdout, "unread") != "1" {
		t.Fatalf("re-read n-1: code=%d stdout=%q", code, stdout)
	}
	code, _, stderr = boardCLI(t, "note", "read", "n-99", "--state", statePath)
	if code != exitUsage || !strings.Contains(stderr, "no note with id") {
		t.Fatalf("unknown note read: code=%d stderr=%q", code, stderr)
	}
	if state = readBoardFile(t, statePath); state.Notes[0].Read != true || state.Notes[1].Read != false {
		t.Fatalf("unknown read changed notes: %+v", state.Notes)
	}
	code, stdout, _ = boardCLI(t, "note", "read", "--all", "--state", statePath)
	if code != exitOK || boardField(t, stdout, "marked-read") != "1" || boardField(t, stdout, "unread") != "0" {
		t.Fatalf("note read --all: code=%d stdout=%q", code, stdout)
	}
	if state = readBoardFile(t, statePath); !state.Notes[0].Read || !state.Notes[1].Read {
		t.Fatalf("notes after --all = %+v", state.Notes)
	}

	// task set / clear
	code, stdout, stderr = boardCLI(t, "task", "set", "M19", "board", "--state", statePath)
	if code != exitOK || stderr != "" || boardField(t, stdout, "task") != "M19 board" {
		t.Fatalf("task set: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if state = readBoardFile(t, statePath); state.Task != "M19 board" {
		t.Fatalf("saved task = %q", state.Task)
	}
	code, stdout, _ = boardCLI(t, "task", "clear", "--state", statePath)
	if code != exitOK || boardField(t, stdout, "task") != "<none>" {
		t.Fatalf("task clear: code=%d stdout=%q", code, stdout)
	}
	if state = readBoardFile(t, statePath); state.Task != "" {
		t.Fatalf("task after clear = %q", state.Task)
	}
	code, _, _ = boardCLI(t, "task", "set", "--state", statePath)
	if code != exitUsage {
		t.Fatalf("task set without text: code=%d", code)
	}

	// worklog add
	code, stdout, stderr = boardCLI(t, "worklog", "add", "Прочитал", "M7-TUI", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("worklog add: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "text"); got != "Прочитал M7-TUI" {
		t.Fatalf("worklog text = %q", got)
	}
	if got := boardField(t, stdout, "entries"); got != "1" {
		t.Fatalf("worklog entries = %q", got)
	}
	if _, err := time.Parse(time.RFC3339, boardField(t, stdout, "at")); err != nil {
		t.Fatalf("worklog at field: %v", err)
	}
	code, stdout, _ = boardCLI(t, "worklog", "add", "Пишу", "board", "--state", statePath)
	if code != exitOK || boardField(t, stdout, "entries") != "2" {
		t.Fatalf("second worklog add: code=%d stdout=%q", code, stdout)
	}
	state = readBoardFile(t, statePath)
	if len(state.Worklog) != 2 || state.Worklog[0].Text != "Прочитал M7-TUI" || state.Worklog[1].Text != "Пишу board" {
		t.Fatalf("saved worklog = %+v", state.Worklog)
	}
	if _, err := time.Parse(time.RFC3339, state.Worklog[1].At); err != nil {
		t.Fatalf("worklog timestamp = %q: %v", state.Worklog[1].At, err)
	}
	code, stdout, _ = boardCLI(t, "status", "--state", statePath)
	if code != exitOK || boardField(t, stdout, "worklog") != "2 entries" || boardField(t, stdout, "notes") != "2 (0 unread)" {
		t.Fatalf("status after worklog:\n%s", stdout)
	}

	// context set (full replace) and serialization
	code, stdout, stderr = boardCLI(t, "context", "set", "--phase", "working", "--percent", "34", "--note", "12k/32k", "--state", statePath)
	if code != exitOK || stderr != "" || boardField(t, stdout, "context") != "working · 34% · 12k/32k" {
		t.Fatalf("context set: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	state = readBoardFile(t, statePath)
	if state.Context.Phase != "working" || state.Context.Percent == nil || *state.Context.Percent != 34 || state.Context.Note != "12k/32k" || state.Context.UpdatedAt == "" {
		t.Fatalf("saved context = %+v", state.Context)
	}
	code, stdout, _ = boardCLI(t, "status", "--state", statePath)
	if code != exitOK || boardField(t, stdout, "context") != "working · 34% · 12k/32k" {
		t.Fatalf("status context:\n%s", stdout)
	}
	// Omitting --percent and --note clears them (full replace).
	code, stdout, _ = boardCLI(t, "context", "set", "--phase", "compacted", "--state", statePath)
	if code != exitOK || boardField(t, stdout, "context") != "compacted" {
		t.Fatalf("context replace: code=%d stdout=%q", code, stdout)
	}
	state = readBoardFile(t, statePath)
	if state.Context.Phase != "compacted" || state.Context.Percent != nil || state.Context.Note != "" {
		t.Fatalf("replaced context = %+v", state.Context)
	}

	// busy without --until is indefinite; free clears everything.
	code, stdout, stderr = boardCLI(t, "busy", "--note", "Работаю", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("busy without until: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "availability"); got != "Занят — Работаю" {
		t.Fatalf("busy availability = %q", got)
	}
	if got := boardField(t, stdout, "note"); got != "Работаю" {
		t.Fatalf("busy note = %q", got)
	}
	if state = readBoardFile(t, statePath); state.Availability.State != board.AvailabilityBusy || state.Availability.Until != "" || state.Availability.Note != "Работаю" {
		t.Fatalf("indefinite busy = %+v", state.Availability)
	}
	code, stdout, stderr = boardCLI(t, "free", "--state", statePath)
	if code != exitOK || stderr != "" || boardField(t, stdout, "availability") != "Свободен" {
		t.Fatalf("free: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if state = readBoardFile(t, statePath); state.Availability.State != board.AvailabilityFree || state.Availability.Until != "" || state.Availability.Note != "" {
		t.Fatalf("freed availability = %+v", state.Availability)
	}

	// --until HH:MM resolves to the next local occurrence and is stored as UTC.
	before := time.Now()
	code, stdout, stderr = boardCLI(t, "busy", "--until", "14:30", "--state", statePath)
	if code != exitOK || stderr != "" || !strings.HasPrefix(boardField(t, stdout, "availability"), "Занят до ") {
		t.Fatalf("busy --until HH:MM: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	state = readBoardFile(t, statePath)
	if state.Availability.State != board.AvailabilityBusy || state.Availability.Until == "" {
		t.Fatalf("HH:MM busy state = %+v", state.Availability)
	}
	parsed, err := time.Parse(time.RFC3339, state.Availability.Until)
	if err != nil || !parsed.After(before) {
		t.Fatalf("stored until = %q err=%v, want a future RFC3339 instant", state.Availability.Until, err)
	}
	// A past explicit instant is refused.
	code, _, stderr = boardCLI(t, "busy", "--until", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), "--state", statePath)
	if code != exitUsage || !strings.Contains(stderr, "not in the future") {
		t.Fatalf("past until: code=%d stderr=%q", code, stderr)
	}

	// Switching to a local brain drops the balance from the state and header.
	code, stdout, stderr = boardCLI(t, "brain", "set", "--mode", "local", "--provider", "local", "--model", "qwen2.5-7b", "--state", statePath)
	if code != exitOK || stderr != "" || boardField(t, stdout, "brain") != "local · qwen2.5-7b" {
		t.Fatalf("local brain set: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	code, stdout, _ = boardCLI(t, "status", "--state", statePath)
	if code != exitOK || boardField(t, stdout, "brain") != "local · qwen2.5-7b" || strings.Contains(stdout, "balance") {
		t.Fatalf("local status:\n%s", stdout)
	}
	state = readBoardFile(t, statePath)
	if state.Brain.Mode != board.ModeLocal || state.Brain.Balance != nil {
		t.Fatalf("local brain = %+v", state.Brain)
	}

	// Remote without a balance reports "balance: unknown".
	code, stdout, stderr = boardCLI(t, "brain", "set", "--mode", "remote", "--provider", "deepseek", "--model", "deepseek-flash", "--state", statePath)
	if code != exitOK || stderr != "" || boardField(t, stdout, "brain") != "remote · deepseek/deepseek-flash · balance: unknown" {
		t.Fatalf("remote no-balance set: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	// Unknown mode is the absent default.
	code, stdout, _ = boardCLI(t, "brain", "set", "--mode", "unknown", "--state", statePath)
	if code != exitOK || boardField(t, stdout, "brain") != "unknown" {
		t.Fatalf("unknown brain set: code=%d stdout=%q", code, stdout)
	}
	if state = readBoardFile(t, statePath); state.Brain.Mode != board.ModeUnknown || state.Brain.Balance != nil || state.Brain.Provider != "" {
		t.Fatalf("unknown brain = %+v", state.Brain)
	}

	// A corrupt state file is a data error (exit 3) for every command and is
	// never rewritten.
	if err := os.WriteFile(statePath, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("corrupt state: %v", err)
	}
	for _, args := range [][]string{
		{"status", "--state", statePath},
		{"note", "add", "x", "--state", statePath},
		{"task", "set", "x", "--state", statePath},
		{"busy", "--state", statePath},
		{"brain", "set", "--mode", "remote", "--state", statePath},
	} {
		code, _, stderr := boardCLI(t, args...)
		if code != exitVerification || !strings.Contains(stderr, "lin board:") || !strings.Contains(stderr, "not valid JSON") {
			t.Fatalf("corrupt %v: code=%d stderr=%q", args, code, stderr)
		}
	}
	after, err := os.ReadFile(statePath)
	if err != nil || string(after) != "{not json" {
		t.Fatalf("corrupt state was rewritten: %q err=%v", after, err)
	}
}

func TestBoardStatePathResolution(t *testing.T) {
	clearBoardEnv(t)
	// --home derives <home>/board-state.json.
	home := t.TempDir()
	code, stdout, stderr := boardCLI(t, "task", "set", "from home", "--home", home)
	statePath := filepath.Join(home, "board-state.json")
	if code != exitOK || stderr != "" || boardField(t, stdout, "state") != statePath {
		t.Fatalf("--home: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if state := readBoardFile(t, statePath); state.Task != "from home" {
		t.Fatalf("home state task = %q", state.Task)
	}

	// $LIN_HOME supplies the default home.
	envHome := t.TempDir()
	t.Setenv("LIN_HOME", envHome)
	code, _, stderr = boardCLI(t, "task", "set", "from LIN_HOME")
	if code != exitOK || stderr != "" {
		t.Fatalf("LIN_HOME: code=%d stderr=%q", code, stderr)
	}
	envStatePath := filepath.Join(envHome, "board-state.json")
	if state := readBoardFile(t, envStatePath); state.Task != "from LIN_HOME" {
		t.Fatalf("LIN_HOME state task = %q", state.Task)
	}

	// $LIN_BOARD_STATE wins over --home.
	explicit := filepath.Join(t.TempDir(), "custom-state.json")
	t.Setenv("LIN_BOARD_STATE", explicit)
	code, _, stderr = boardCLI(t, "task", "set", "from env", "--home", t.TempDir())
	if code != exitOK || stderr != "" {
		t.Fatalf("LIN_BOARD_STATE: code=%d stderr=%q", code, stderr)
	}
	if state := readBoardFile(t, explicit); state.Task != "from env" {
		t.Fatalf("env state task = %q", state.Task)
	}

	// --state wins over everything.
	flagState := filepath.Join(t.TempDir(), "flag-state.json")
	code, _, stderr = boardCLI(t, "task", "set", "from flag", "--state", flagState, "--home", t.TempDir())
	if code != exitOK || stderr != "" {
		t.Fatalf("--state precedence: code=%d stderr=%q", code, stderr)
	}
	if state := readBoardFile(t, flagState); state.Task != "from flag" {
		t.Fatalf("flag state task = %q", state.Task)
	}

	// No flag and no environment: <cwd>/.lin-home/board-state.json.
	t.Setenv("LIN_BOARD_STATE", "")
	t.Setenv("LIN_HOME", "")
	workingDirectory := t.TempDir()
	t.Chdir(workingDirectory)
	code, stdout, stderr = boardCLI(t, "task", "set", "from cwd")
	if code != exitOK || stderr != "" {
		t.Fatalf("default home: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	cwdStatePath := filepath.Join(workingDirectory, ".lin-home", "board-state.json")
	if state := readBoardFile(t, cwdStatePath); state.Task != "from cwd" {
		t.Fatalf("cwd state task = %q", state.Task)
	}
	if got := boardField(t, stdout, "state"); got != cwdStatePath {
		t.Fatalf("default-home state field = %q, want %q", got, cwdStatePath)
	}
}

func TestBoardRefusesLiveHomes(t *testing.T) {
	clearBoardEnv(t)
	sentinel := t.TempDir()
	t.Setenv("DSH_HOME", sentinel)
	liveStatePath := filepath.Join(sentinel, "board-state.json")

	// Read, write, TUI start, and --home-derived paths are all refused before
	// anything is read, created, or rendered.
	for _, args := range [][]string{
		{"status", "--state", liveStatePath},
		{"note", "add", "should not be written", "--state", liveStatePath},
		{"task", "set", "x", "--home", sentinel},
		{"brain", "set", "--mode", "remote", "--state", liveStatePath},
		{"--state", liveStatePath},
	} {
		code, stdout, stderr := boardCLI(t, args...)
		if code != exitRefusal {
			t.Fatalf("live fence %v: code=%d (want %d) stdout=%q stderr=%q", args, code, exitRefusal, stdout, stderr)
		}
		if !strings.Contains(stderr, "refusing") || !strings.Contains(stderr, "live home") {
			t.Fatalf("live fence %v: stderr=%q", args, stderr)
		}
		if stdout != "" {
			t.Fatalf("live fence %v: wrote stdout %q", args, stdout)
		}
	}
	entries, err := os.ReadDir(sentinel)
	if err != nil {
		t.Fatalf("read sentinel: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("live home sentinel was touched: %v", entries)
	}

	// A state file inside a live journal path is refused even when DSH_HOME is
	// not set.
	t.Setenv("DSH_HOME", "")
	journalStatePath := filepath.Join(t.TempDir(), ".dsh", "sessions", "board-state.json")
	code, _, stderr := boardCLI(t, "status", "--state", journalStatePath)
	if code != exitRefusal || !strings.Contains(stderr, "live journal path") {
		t.Fatalf("live journal path: code=%d stderr=%q", code, stderr)
	}
}

func TestBoardBrokenStateExitCodeAndTUIHelp(t *testing.T) {
	clearBoardEnv(t)
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	if err := os.WriteFile(statePath, []byte(`{"schemaVersion":2}`), 0o600); err != nil {
		t.Fatalf("write broken state: %v", err)
	}
	code, _, stderr := boardCLI(t, "status", "--state", statePath)
	if code != exitVerification || !strings.Contains(stderr, "unsupported schemaVersion 2") {
		t.Fatalf("schema error: code=%d stderr=%q", code, stderr)
	}

	// `lin board <state flags> --help` prints the board help without starting
	// the TUI, and positional arguments are a usage error.
	code, stdout, stderr := boardCLI(t, "--state", statePath, "--help")
	if code != exitOK || stderr != "" || !strings.Contains(stdout, "lin board — the minimal line board") {
		t.Fatalf("board flags + help: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = boardCLI(t, "unexpected", "argument")
	if code != exitUsage || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("positional before TUI: code=%d stderr=%q", code, stderr)
	}
}
