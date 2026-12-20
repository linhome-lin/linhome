package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/board"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/testfixture"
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

// boardIntPtr is a tiny helper for optional integer state fields in test seeds.
func boardIntPtr(value int) *int { return &value }

func TestBoardHelpAndRootUsage(t *testing.T) {
	clearBoardEnv(t)
	var helpOut, helpErr, versionOut, versionErr strings.Builder
	code := runWithInput([]string{"help"}, strings.NewReader(""), &helpOut, &helpErr)
	if code != exitOK || !strings.Contains(helpOut.String(), "lin board [status|note|task|busy|free|worklog|context|brain|self]") || !strings.Contains(helpOut.String(), "M22 Lin state indicator") ||
		!strings.Contains(helpOut.String(), "lin adapters <build-dataset|train|eval|promote|rollback|list>") || !strings.Contains(helpOut.String(), "M21 adapter factory") {
		t.Fatalf("root help: code=%d\n%s", code, helpOut.String())
	}
	code = runWithInput([]string{"version"}, strings.NewReader(""), &versionOut, &versionErr)
	if code != exitOK || strings.TrimSpace(versionOut.String()) != "lin 0.20.0" {
		t.Fatalf("version: code=%d stdout=%q", code, versionOut.String())
	}

	code, stdout, stderr := boardCLI(t, "--help")
	if code != exitOK || stderr != "" {
		t.Fatalf("board --help: code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{
		"lin board status", "note add", "task set", "busy", "free", "worklog add",
		"context set", "brain set", "--state", "--home", "LIN_BOARD_STATE",
		"context clear", "--live", "--session", "read-only journal observation",
		"self set", "self show", "self auto", "self clear", "--metrics", "Состояние Лина",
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
		{"status", "--session", "session-1"},
		{"--session", "session-1"},
		{"task", "set", "x", "--live"},
		{"context", "clear", "extra"},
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

const boardLiveProject = "--D-lin-workshop-home-workspace--"

// writeBoardLiveJournal writes one v4 journal under
// <home>/sessions/<project>/<sessionID>/session.v4.jsonl.zstd.
func writeBoardLiveJournal(t *testing.T, home, sessionID string, createdAtMs int64, events []string) string {
	t.Helper()
	header := testfixture.HeaderFields(sessionID)
	header["createdAt"] = createdAtMs
	header["cwd"] = `D:\lin-workshop\home\workspace`
	header["agentPreset"] = "standard"
	data, err := testfixture.ZstdJournal(testfixture.RawRecord(header), events, 2, 2)
	if err != nil {
		t.Fatalf("build live journal: %v", err)
	}
	directory := filepath.Join(home, "sessions", boardLiveProject, sessionID)
	return testfixture.WriteFile(t, directory, journal.LogFilename, data)
}

// boardLiveEventsAt builds the representative live session relative to base:
// a completed compaction, a title, an open turn 2 at step 3, a request
// header/context, billed usage (21,100 prompt tokens against 49,152), and a
// latest tool call 30 seconds before base.
func boardLiveEventsAt(base time.Time) []string {
	at := func(offset time.Duration) int64 { return base.Add(offset).UnixMilli() }
	return []string{
		testfixture.EventLine(0, "compaction/start", at(-10*time.Minute), `{"compactionId":"c-1","turn":null}`),
		testfixture.EventLine(1, "compaction/summary", at(-10*time.Minute+time.Second), `{"compactionId":"c-1"}`),
		testfixture.EventLine(2, "compaction/end", at(-10*time.Minute+2*time.Second), `{"compactionId":"c-1","turn":null}`),
		testfixture.EventLine(3, "model/selection", at(-5*time.Minute), `{"provider":"deepseek-official","model":"deepseek-flash","reasoningEffort":"high"}`),
		testfixture.EventLine(4, "user/message", at(-4*time.Minute), `{"role":"user","content":[{"type":"text","text":"Сделай live-борд"}],"source":{"kind":"user"},"id":"u1"}`),
		testfixture.EventLine(5, "session/title", at(-4*time.Minute+time.Second), `{"title":"M20 live board","messageSeqs":[4],"source":{"kind":"fallback"}}`),
		testfixture.EventLine(6, "turn/start", at(-4*time.Minute+2*time.Second), `{"turn":2}`),
		testfixture.EventLine(7, "step/start", at(-4*time.Minute+3*time.Second), `{"turn":2,"step":3}`),
		testfixture.EventLine(8, "request/header", at(-4*time.Minute+4*time.Second), `{"header":{"config":{"provider":"deepseek-official","model":"deepseek-flash","reasoningEffort":"high","maxTokens":8192},"tools":[{"name":"pwsh"}]},"reason":"change"}`),
		testfixture.EventLine(9, "request/context", at(-4*time.Minute+5*time.Second), `{"provider":"deepseek-official","model":"deepseek-flash","contextWindow":49152,"systemPromptUpdate":"in-history"}`),
		testfixture.EventLine(10, "assistant/message", at(-2*time.Minute), `{"turn":2,"step":3,"message":{"role":"assistant","content":[{"type":"text","text":"ok"}]},"usage":{"inputTokens":20000,"outputTokens":1000,"cacheReadTokens":1000,"cacheWriteTokens":100}}`),
		testfixture.EventLine(11, "tool/call", at(-30*time.Second), `{"turn":2,"step":3,"callId":"call-1","name":"read","arguments":"{\"path\":\"README.md\"}"}`),
	}
}

// boardTreeSnapshot renders all files under root with sizes and contents for
// read-only assertions.
func boardTreeSnapshot(t *testing.T, root string) string {
	t.Helper()
	var builder strings.Builder
	err := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		if info.IsDir() {
			builder.WriteString("dir " + relative + "\n")
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		builder.WriteString("file " + relative + " " + string(data) + "\n")
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return builder.String()
}

func TestBoardStatusLiveJSONAndHuman(t *testing.T) {
	clearBoardEnv(t)
	home := t.TempDir()
	statePath := filepath.Join(home, board.StateFileName)
	base := time.Now().UTC().Truncate(time.Second)
	events := boardLiveEventsAt(base)
	journalPath := writeBoardLiveJournal(t, home, "session-m20-live", base.Add(-15*time.Minute).UnixMilli(), events)

	// State: Dima's notes, task, worklog and availability remain state-owned; no
	// brain/context override, so the route and context come from the journal.
	for _, args := range [][]string{
		{"note", "add", "Проверь live-режим", "--from", "Dima", "--state", statePath},
		{"task", "set", "M20 live board", "--state", statePath},
		{"worklog", "add", "Пишу", "live", "--state", statePath},
		{"busy", "--note", "Работаю", "--state", statePath},
	} {
		if code, _, stderr := boardCLI(t, args...); code != exitOK {
			t.Fatalf("seed %v: code=%d stderr=%q", args, code, stderr)
		}
	}
	journalBefore, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal before: %v", err)
	}
	stateBefore, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state before: %v", err)
	}

	code, stdout, stderr := boardCLI(t, "status", "--live", "--home", home, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("status --live --json: code=%d stderr=%q", code, stderr)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
		t.Fatalf("status --live --json is not JSON: %v\n%s", err, stdout)
	}
	liveRaw, ok := raw["live"].(map[string]any)
	if !ok {
		t.Fatalf("status --live --json has no live object:\n%s", stdout)
	}
	for _, key := range []string{"found", "sessionId", "journalPath", "title", "provider", "model", "mode", "route", "routeSource", "status", "turn", "step", "latestTool", "activity", "context", "compaction"} {
		if _, present := liveRaw[key]; !present {
			t.Fatalf("live JSON missing %q:\n%s", key, stdout)
		}
	}
	var status board.Status
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("decode live status: %v", err)
	}
	if status.StatePath != statePath || !status.StateExists {
		t.Fatalf("state identity = %q exists=%t", status.StatePath, status.StateExists)
	}
	if status.BrainText != "brain: remote · deepseek-official/deepseek-flash · balance: unknown" {
		t.Fatalf("BrainText = %q", status.BrainText)
	}
	if status.RouteText != "remote · deepseek-official/deepseek-flash" {
		t.Fatalf("RouteText = %q", status.RouteText)
	}
	if status.ContextText != "working · 43% · 21k/49k" {
		t.Fatalf("ContextText = %q", status.ContextText)
	}
	if status.AvailabilityText != "Занят — Работаю" {
		t.Fatalf("AvailabilityText = %q", status.AvailabilityText)
	}
	if status.Task != "M20 live board" {
		t.Fatalf("Task = %q", status.Task)
	}
	live := status.Live
	if live == nil || !live.Found {
		t.Fatalf("Live = %+v", live)
	}
	if live.SessionID != "session-m20-live" || live.JournalPath != journalPath || live.Title != "M20 live board" || live.TitleSource != "session/title" {
		t.Fatalf("live identity = %+v", live)
	}
	if live.Provider != "deepseek-official" || live.Model != "deepseek-flash" || live.Mode != board.ModeRemote || live.Route != "remote · deepseek-official/deepseek-flash" || live.RouteSource != "request/header" {
		t.Fatalf("live route = %+v", live)
	}
	if live.Status != "working" || live.Turn != 2 || live.Step != 3 || !live.TurnOpen || !live.StepOpen {
		t.Fatalf("live status = %+v", live)
	}
	if live.LatestTool == nil || live.LatestTool.Name != "read" || live.LatestTool.CallID != "call-1" {
		t.Fatalf("latestTool = %+v", live.LatestTool)
	}
	lastAt := base.Add(-30 * time.Second)
	if live.Activity.LastEventType != "tool/call" || live.Activity.LastAtMs != lastAt.UnixMilli() || live.Activity.EventCount != 12 || live.Activity.Torn {
		t.Fatalf("activity = %+v", live.Activity)
	}
	if live.Activity.LastAt != lastAt.UTC().Format(time.RFC3339) {
		t.Fatalf("activity lastAt = %q, want %q", live.Activity.LastAt, lastAt.UTC().Format(time.RFC3339))
	}
	if live.Activity.AgeSeconds < 0 || live.Activity.AgeSeconds > 300 {
		t.Fatalf("activity age = %d", live.Activity.AgeSeconds)
	}
	if live.Context.Phase != "working" || live.Context.Window != 49152 || live.Context.Tokens != 21100 || live.Context.Source != "usage" {
		t.Fatalf("live context = %+v", live.Context)
	}
	if live.Context.Percent == nil || *live.Context.Percent != 43 || live.Context.Note != "21k/49k" {
		t.Fatalf("live context percent/note = %v / %q", live.Context.Percent, live.Context.Note)
	}
	if live.Compaction.Phase != "compacted" || live.Compaction.Count != 1 || live.Compaction.Active {
		t.Fatalf("live compaction = %+v", live.Compaction)
	}
	compactionAt := base.Add(-10*time.Minute + 2*time.Second)
	if live.Compaction.LastAtMs != compactionAt.UnixMilli() {
		t.Fatalf("compaction lastAtMs = %d, want %d", live.Compaction.LastAtMs, compactionAt.UnixMilli())
	}

	// Read-only: neither the journal nor the state file was modified.
	journalAfter, err := os.ReadFile(journalPath)
	if err != nil || string(journalAfter) != string(journalBefore) {
		t.Fatalf("live status modified the journal (err=%v)", err)
	}
	stateAfter, err := os.ReadFile(statePath)
	if err != nil || string(stateAfter) != string(stateBefore) {
		t.Fatalf("live status modified the state file (err=%v)", err)
	}

	// Human output carries the same derived facts.
	code, stdout, stderr = boardCLI(t, "status", "--live", "--home", home)
	if code != exitOK || stderr != "" {
		t.Fatalf("status --live: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "live"); !strings.HasPrefix(got, "yes (read-only") {
		t.Fatalf("live field = %q", got)
	}
	if got := boardField(t, stdout, "live-home"); got != home {
		t.Fatalf("live-home = %q, want %q", got, home)
	}
	for field, want := range map[string]string{
		"session":      "session-m20-live",
		"journal":      journalPath,
		"title":        "M20 live board",
		"live-route":   "remote · deepseek-official/deepseek-flash (request/header)",
		"live-context": "working · 43% · 21k/49k",
		"brain":        "remote · deepseek-official/deepseek-flash · balance: unknown",
		"context":      "working · 43% · 21k/49k",
		"status":       "working · turn 2 · step 3 · tool read",
		"task":         "M20 live board",
		"availability": "Занят — Работаю",
	} {
		if got := boardField(t, stdout, field); got != want {
			t.Fatalf("human %s = %q, want %q\n%s", field, got, want, stdout)
		}
	}
	if got := boardField(t, stdout, "activity"); !strings.Contains(got, "назад") && !strings.Contains(got, "только что") {
		t.Fatalf("human activity = %q", got)
	}
	if got := boardField(t, stdout, "compaction"); !strings.HasPrefix(got, "compacted · 1 · ") {
		t.Fatalf("human compaction = %q", got)
	}
	if got := boardField(t, stdout, "notes"); got != "1 (1 unread: n-1)" {
		t.Fatalf("human notes = %q", got)
	}
	if got := boardField(t, stdout, "worklog"); got != "1 entry" {
		t.Fatalf("human worklog = %q", got)
	}
}

func TestBoardStatusLiveMissingTornCorruptAndPin(t *testing.T) {
	clearBoardEnv(t)

	// Empty live home: exit 0 with Found=false, no journal, no state file created.
	emptyHome := t.TempDir()
	code, stdout, stderr := boardCLI(t, "status", "--live", "--home", emptyHome, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("missing live home: code=%d stderr=%q", code, stderr)
	}
	var missing board.Status
	if err := json.Unmarshal([]byte(stdout), &missing); err != nil {
		t.Fatalf("decode missing live status: %v\n%s", err, stdout)
	}
	if missing.Live == nil || missing.Live.Found || !strings.Contains(missing.Live.Error, "no session journal found") {
		t.Fatalf("missing Live = %+v", missing.Live)
	}
	if missing.BrainText != "brain: unknown" || missing.RouteText != "unknown" || missing.ContextText != "unknown" {
		t.Fatalf("missing effective text = %q / %q / %q", missing.BrainText, missing.RouteText, missing.ContextText)
	}
	if _, err := os.Stat(filepath.Join(emptyHome, board.StateFileName)); !os.IsNotExist(err) {
		t.Fatalf("live status created a state file: %v", err)
	}
	code, stdout, stderr = boardCLI(t, "status", "--live", "--home", emptyHome)
	if code != exitOK || stderr != "" {
		t.Fatalf("missing live human: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "session"); got != "<none>" {
		t.Fatalf("missing session field = %q", got)
	}
	if got := boardField(t, stdout, "live-note"); !strings.Contains(got, "no session journal found") {
		t.Fatalf("missing live-note = %q", got)
	}

	// A pinned missing session is a data error (exit 3).
	code, _, stderr = boardCLI(t, "status", "--live", "--session", "session-nope", "--home", emptyHome)
	if code != exitVerification || !strings.Contains(stderr, "not found") {
		t.Fatalf("pinned missing: code=%d stderr=%q", code, stderr)
	}

	// Torn final frame: the complete prefix is observed, Torn=true, exit 0.
	base := time.Now().UTC().Truncate(time.Second)
	tornHome := t.TempDir()
	events := boardLiveEventsAt(base)
	header := testfixture.HeaderFields("session-torn")
	header["createdAt"] = base.Add(-15 * time.Minute).UnixMilli()
	header["cwd"] = `D:\lin-workshop\home\workspace`
	baseBytes, err := testfixture.ZstdJournal(testfixture.RawRecord(header), events, 2, 2)
	if err != nil {
		t.Fatalf("build torn base: %v", err)
	}
	frameData, err := testfixture.EncodeFrame([]byte(testfixture.EventLine(12, "turn/end", base.Add(-20*time.Second).UnixMilli(), `{"turn":2,"reason":{"kind":"completed"}}`) + "\n"))
	if err != nil {
		t.Fatalf("encode torn frame: %v", err)
	}
	tornDir := filepath.Join(tornHome, "sessions", boardLiveProject, "session-torn")
	tornPath := testfixture.WriteFile(t, tornDir, journal.LogFilename, append(append([]byte(nil), baseBytes...), frameData[:len(frameData)/2]...))
	code, stdout, stderr = boardCLI(t, "status", "--live", "--home", tornHome, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("torn live status: code=%d stderr=%q", code, stderr)
	}
	var torn board.Status
	if err := json.Unmarshal([]byte(stdout), &torn); err != nil {
		t.Fatalf("decode torn status: %v", err)
	}
	if torn.Live == nil || !torn.Live.Found || !torn.Live.Activity.Torn {
		t.Fatalf("torn Live = %+v", torn.Live)
	}
	if torn.Live.Activity.TornAt != int64(len(baseBytes)) {
		t.Fatalf("tornAt = %d, want %d", torn.Live.Activity.TornAt, len(baseBytes))
	}
	if torn.Live.Activity.LastEventType != "tool/call" || torn.Live.Status != "working" || torn.Live.LastTurnReason != "" {
		t.Fatalf("torn derivation = %+v", torn.Live)
	}
	if torn.Live.Activity.LastAtMs != base.Add(-30*time.Second).UnixMilli() {
		t.Fatalf("torn lastAtMs = %d", torn.Live.Activity.LastAtMs)
	}
	tornBytes, err := os.ReadFile(tornPath)
	if err != nil {
		t.Fatalf("read torn journal: %v", err)
	}
	if len(tornBytes) != len(baseBytes)+len(frameData)/2 {
		t.Fatalf("torn journal was modified: %d bytes", len(tornBytes))
	}
	code, stdout, stderr = boardCLI(t, "status", "--live", "--home", tornHome)
	if code != exitOK || stderr != "" {
		t.Fatalf("torn live human: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "activity"); !strings.Contains(got, "torn") {
		t.Fatalf("torn activity field = %q", got)
	}

	// A corrupt container is a data error (exit 3) and never rewritten.
	corruptHome := t.TempDir()
	corruptDir := filepath.Join(corruptHome, "sessions", boardLiveProject, "session-corrupt")
	corruptPath := testfixture.WriteFile(t, corruptDir, journal.LogFilename, []byte("not a zstandard journal"))
	code, _, stderr = boardCLI(t, "status", "--live", "--home", corruptHome)
	if code != exitVerification || !strings.Contains(stderr, "lin board:") || !strings.Contains(stderr, "Zstandard") {
		t.Fatalf("corrupt live journal: code=%d stderr=%q", code, stderr)
	}
	corruptAfter, err := os.ReadFile(corruptPath)
	if err != nil || string(corruptAfter) != "not a zstandard journal" {
		t.Fatalf("corrupt journal was rewritten: %q err=%v", corruptAfter, err)
	}

	// Auto-discovery takes the newest journal; --session pins an older one.
	pinHome := t.TempDir()
	older := writeBoardLiveJournal(t, pinHome, "session-older", base.Add(-15*time.Minute).UnixMilli(), []string{
		testfixture.EventLine(0, "session/title", base.Add(-14*time.Minute).UnixMilli(), `{"title":"older session"}`),
	})
	newerPath := writeBoardLiveJournal(t, pinHome, "session-newer", base.Add(-15*time.Minute).UnixMilli(), []string{
		testfixture.EventLine(0, "session/title", base.Add(-13*time.Minute).UnixMilli(), `{"title":"newer session"}`),
	})
	olderTime := time.Now().Add(-5 * time.Minute)
	newerTime := time.Now().Add(-1 * time.Minute)
	if err := os.Chtimes(older, olderTime, olderTime); err != nil {
		t.Fatalf("touch older: %v", err)
	}
	if err := os.Chtimes(newerPath, newerTime, newerTime); err != nil {
		t.Fatalf("touch newer: %v", err)
	}
	code, stdout, stderr = boardCLI(t, "status", "--live", "--home", pinHome, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("auto pin status: code=%d stderr=%q", code, stderr)
	}
	var autoPinned board.Status
	if err := json.Unmarshal([]byte(stdout), &autoPinned); err != nil {
		t.Fatalf("decode auto pin: %v", err)
	}
	if autoPinned.Live.SessionID != "session-newer" || autoPinned.Live.Title != "newer session" {
		t.Fatalf("auto-discovered session = %+v", autoPinned.Live)
	}
	code, stdout, stderr = boardCLI(t, "status", "--live", "--session", "session-older", "--home", pinHome, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("explicit pin status: code=%d stderr=%q", code, stderr)
	}
	var explicitPinned board.Status
	if err := json.Unmarshal([]byte(stdout), &explicitPinned); err != nil {
		t.Fatalf("decode explicit pin: %v", err)
	}
	if explicitPinned.Live.SessionID != "session-older" || explicitPinned.Live.Title != "older session" {
		t.Fatalf("pinned session = %+v", explicitPinned.Live)
	}
}

func TestBoardLivePrecedenceAndContextClear(t *testing.T) {
	clearBoardEnv(t)
	home := t.TempDir()
	statePath := filepath.Join(home, board.StateFileName)
	base := time.Now().UTC().Truncate(time.Second)
	writeBoardLiveJournal(t, home, "session-m20-live", base.Add(-15*time.Minute).UnixMilli(), boardLiveEventsAt(base))

	if code, _, stderr := boardCLI(t,
		"brain", "set", "--mode", "remote", "--provider", "deepseek", "--model", "deepseek-flash",
		"--balance", "12.50", "--currency", "USD", "--state", statePath,
	); code != exitOK {
		t.Fatalf("brain set: %q", stderr)
	}
	if code, _, stderr := boardCLI(t, "context", "set", "--phase", "working", "--percent", "10", "--note", "manual", "--state", statePath); code != exitOK {
		t.Fatalf("context set: %q", stderr)
	}

	// Explicit state brain and context win the effective header/pane text; the
	// raw live snapshot still reports the journal's real route/context.
	code, stdout, stderr := boardCLI(t, "status", "--live", "--home", home, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("override status: code=%d stderr=%q", code, stderr)
	}
	var override board.Status
	if err := json.Unmarshal([]byte(stdout), &override); err != nil {
		t.Fatalf("decode override: %v", err)
	}
	if override.BrainText != "brain: remote · deepseek/deepseek-flash · balance: 12.50 USD" {
		t.Fatalf("override BrainText = %q", override.BrainText)
	}
	if override.RouteText != "remote · deepseek/deepseek-flash" {
		t.Fatalf("override RouteText = %q", override.RouteText)
	}
	if override.ContextText != "working · 10% · manual" {
		t.Fatalf("override ContextText = %q", override.ContextText)
	}
	if override.Live == nil || override.Live.Route != "remote · deepseek-official/deepseek-flash" {
		t.Fatalf("raw live route = %+v", override.Live)
	}
	if override.Live.Context.Percent == nil || *override.Live.Context.Percent != 43 {
		t.Fatalf("raw live context = %+v", override.Live.Context)
	}

	// context clear removes the explicit override; live context returns.
	code, stdout, stderr = boardCLI(t, "context", "clear", "--state", statePath)
	if code != exitOK || stderr != "" || boardField(t, stdout, "context") != "<none>" {
		t.Fatalf("context clear: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	code, stdout, stderr = boardCLI(t, "status", "--live", "--home", home, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("post-clear status: code=%d stderr=%q", code, stderr)
	}
	var cleared board.Status
	if err := json.Unmarshal([]byte(stdout), &cleared); err != nil {
		t.Fatalf("decode cleared: %v", err)
	}
	if cleared.ContextText != "working · 43% · 21k/49k" {
		t.Fatalf("cleared ContextText = %q", cleared.ContextText)
	}
	if cleared.Context.Phase != "" || cleared.Context.Percent != nil || cleared.Context.Note != "" {
		t.Fatalf("cleared raw context = %+v", cleared.Context)
	}

	// brain set --mode unknown removes the explicit brain; live route returns.
	code, _, stderr = boardCLI(t, "brain", "set", "--mode", "unknown", "--state", statePath)
	if code != exitOK {
		t.Fatalf("brain clear: %q", stderr)
	}
	code, stdout, stderr = boardCLI(t, "status", "--live", "--home", home, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("post-brain-clear status: code=%d stderr=%q", code, stderr)
	}
	var brainCleared board.Status
	if err := json.Unmarshal([]byte(stdout), &brainCleared); err != nil {
		t.Fatalf("decode brain-cleared: %v", err)
	}
	if brainCleared.BrainText != "brain: remote · deepseek-official/deepseek-flash · balance: unknown" {
		t.Fatalf("brain-cleared BrainText = %q", brainCleared.BrainText)
	}
	if brainCleared.RouteText != "remote · deepseek-official/deepseek-flash" {
		t.Fatalf("brain-cleared RouteText = %q", brainCleared.RouteText)
	}
}

func TestBoardLiveFenceReadOnlyAndTUI(t *testing.T) {
	clearBoardEnv(t)
	sentinel := t.TempDir()
	t.Setenv("DSH_HOME", sentinel)
	copied := t.TempDir()
	base := time.Now().UTC().Truncate(time.Second)
	journalPath := writeBoardLiveJournal(t, copied, "session-copy", base.Add(-15*time.Minute).UnixMilli(), boardLiveEventsAt(base))
	statePath := filepath.Join(copied, board.StateFileName)
	if code, _, stderr := boardCLI(t, "note", "add", "заметка в копии", "--state", statePath); code != exitOK {
		t.Fatalf("seed copied state: %q", stderr)
	}
	before := boardTreeSnapshot(t, copied)

	// Any live home or state path overlapping the live home is refused before a
	// read, and the sentinel is byte-untouched.
	for _, args := range [][]string{
		{"status", "--live", "--home", sentinel},
		{"status", "--live", "--home", sentinel, "--state", filepath.Join(copied, board.StateFileName)},
		{"--live", "--home", sentinel},
		{"--live", "--session", "session-x", "--home", sentinel},
		{"status", "--live", "--state", filepath.Join(sentinel, board.StateFileName), "--home", copied},
		{"--live", "--state", filepath.Join(sentinel, board.StateFileName), "--home", copied},
	} {
		code, stdout, stderr := boardCLI(t, args...)
		if code != exitRefusal {
			t.Fatalf("live fence %v: code=%d (want %d) stdout=%q stderr=%q", args, code, exitRefusal, stdout, stderr)
		}
		if !strings.Contains(stderr, "refusing") || (!strings.Contains(stderr, "live home") && !strings.Contains(stderr, "live journal")) {
			t.Fatalf("live fence %v: stderr=%q", args, stderr)
		}
		if stdout != "" {
			t.Fatalf("live fence %v: wrote stdout %q", args, stdout)
		}
	}
	for _, root := range []string{sentinel, copied} {
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatalf("read %s: %v", root, err)
		}
		if root == sentinel && len(entries) != 0 {
			t.Fatalf("live home sentinel was touched: %v", entries)
		}
	}
	if after := boardTreeSnapshot(t, copied); after != before {
		t.Fatalf("refused live commands modified the copied home:\nbefore:\n%s\nafter:\n%s", before, after)
	}

	// A live journal root (even without DSH_HOME) is refused as a live home.
	t.Setenv("DSH_HOME", "")
	liveJournalRoot := filepath.Join(t.TempDir(), ".dsh", "sessions")
	code, _, stderr := boardCLI(t, "status", "--live", "--home", liveJournalRoot, "--state", filepath.Join(copied, board.StateFileName))
	if code != exitRefusal || !strings.Contains(stderr, "live journal path") {
		t.Fatalf("live journal root: code=%d stderr=%q", code, stderr)
	}

	// With DSH_HOME set to the sentinel, a copied/staged home is allowed and the
	// status remains read-only.
	t.Setenv("DSH_HOME", sentinel)
	code, stdout, stderr := boardCLI(t, "status", "--live", "--home", copied, "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("copied home live status: code=%d stderr=%q", code, stderr)
	}
	var copiedStatus board.Status
	if err := json.Unmarshal([]byte(stdout), &copiedStatus); err != nil {
		t.Fatalf("decode copied status: %v", err)
	}
	if copiedStatus.Live == nil || !copiedStatus.Live.Found || copiedStatus.Live.SessionID != "session-copy" {
		t.Fatalf("copied live = %+v", copiedStatus.Live)
	}
	if copiedStatus.Task != "" || copiedStatus.Unread != 1 {
		t.Fatalf("copied state = task=%q unread=%d", copiedStatus.Task, copiedStatus.Unread)
	}
	if after := boardTreeSnapshot(t, copied); after != before {
		t.Fatalf("read-only live status modified the copied home:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	journalBefore, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read copied journal: %v", err)
	}
	if !strings.Contains(string(journalBefore), "session") {
		t.Fatal("copied journal content unexpectedly unreadable")
	}

	// TUI fast-fail paths (no terminal takeover): --session requires --live, a
	// pinned missing session is exit 3, and --live --help prints the help.
	for _, args := range [][]string{
		{"--session", "session-copy", "--home", copied},
		{"status", "--session", "session-copy", "--home", copied},
	} {
		code, _, stderr := boardCLI(t, args...)
		if code != exitUsage || !strings.Contains(stderr, "--session requires --live") {
			t.Fatalf("--session without --live %v: code=%d stderr=%q", args, code, stderr)
		}
	}
	code, _, stderr = boardCLI(t, "--live", "--session", "session-missing", "--home", copied)
	if code != exitVerification || !strings.Contains(stderr, "not found") {
		t.Fatalf("TUI pinned missing: code=%d stderr=%q", code, stderr)
	}
	code, stdout, stderr = boardCLI(t, "--live", "--help")
	if code != exitOK || stderr != "" || !strings.Contains(stdout, "--live") || !strings.Contains(stdout, "read-only journal observation") {
		t.Fatalf("live TUI help: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
}

func TestBoardSelfCLIAndJSON(t *testing.T) {
	clearBoardEnv(t)
	statePath := filepath.Join(t.TempDir(), "board-state.json")

	// Help and usage errors.
	for _, args := range [][]string{
		{"self", "--help"},
		{"self", "set", "--help"},
		{"self", "show", "--help"},
		{"self", "auto", "--help"},
		{"self", "clear", "--help"},
	} {
		code, stdout, stderr := boardCLI(t, args...)
		if code != exitOK || stderr != "" || !strings.Contains(stdout, "Состояние Лина") || !strings.Contains(stdout, "mental-health measurement") || !strings.Contains(stdout, "manipulate") {
			t.Fatalf("self help %v: code=%d stderr=%q stdout=%q", args, code, stderr, stdout)
		}
	}
	for _, args := range [][]string{
		{"self"},
		{"self", "bogus"},
		{"self", "set"},
		{"self", "set", "--clarity", "sleepy"},
		{"self", "set", "--load", "101"},
		{"self", "set", "--load", "x"},
		{"self", "set", "--clarity", "clear", "--load", "-1"},
		{"self", "set", "--health", "sick"},
		{"self", "set", "--mood", "angry"},
		{"self", "set", "--issue", strings.Repeat("x", board.MaxSelfIssueBytes+1)},
		{"self", "set", "--note", strings.Repeat("n", board.MaxSelfNoteBytes+1)},
		{"self", "set", "--clarity", "clear", "extra"},
		{"self", "set", "--clarity", "clear", "--live"},
		{"self", "set", "--clarity", "clear", "--metrics", "m.json"},
		{"self", "show", "extra"},
		{"self", "show", "--live"},
		{"self", "show", "--metrics", "m.json"},
		{"self", "auto", "extra"},
		{"self", "auto", "--session", "session-1"},
		{"self", "auto", "--metrics"},
		{"self", "clear", "extra"},
		{"self", "clear", "--live"},
	} {
		code, _, stderr := boardCLI(t, append(args, "--state", statePath)...)
		if code != exitUsage {
			t.Fatalf("self bad args %v: code=%d (want %d) stderr=%q", args, code, exitUsage, stderr)
		}
		if !strings.HasPrefix(stderr, "lin board") {
			t.Fatalf("self bad args %v: stderr missing prefix: %q", args, stderr)
		}
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("refused self commands created the state file: %v", err)
	}

	// self show on a missing state is read-only and honest about "не сообщалось".
	code, stdout, stderr := boardCLI(t, "self", "show", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self show missing: code=%d stderr=%q", code, stderr)
	}
	for field, want := range map[string]string{
		"self":         "Лин: состояние не сообщалось",
		"schema":       "1",
		"issue":        "<none>",
		"source":       "none",
		"source-label": "<none>",
		"stale":        "no",
		"report":       "<none>",
		"auto":         "<none>",
		"auto-basis":   "<none>",
		"note":         "<none>",
	} {
		if got := boardField(t, stdout, field); got != want {
			t.Fatalf("self show missing %s = %q, want %q\n%s", field, got, want, stdout)
		}
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("self show created the state file: %v", err)
	}
	code, stdout, stderr = boardCLI(t, "self", "show", "--json", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self show --json missing: code=%d stderr=%q", code, stderr)
	}
	var missingShow board.SelfShow
	if err := json.Unmarshal([]byte(stdout), &missingShow); err != nil {
		t.Fatalf("decode self show JSON: %v\n%s", err, stdout)
	}
	if missingShow.StateExists || missingShow.SchemaVersion != board.SchemaVersion || missingShow.Source != board.SelfSourceNone || missingShow.Line != "Лин: состояние не сообщалось" || missingShow.Stale || missingShow.Report != nil || missingShow.Auto != nil || missingShow.SourceLabel != "" {
		t.Fatalf("missing self show = %+v", missingShow)
	}
	for _, key := range []string{"statePath", "stateExists", "schemaVersion", "effective", "line", "source", "ageSeconds", "stale"} {
		var raw map[string]any
		if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
			t.Fatalf("decode raw self show: %v", err)
		}
		if _, present := raw[key]; !present {
			t.Fatalf("self show JSON missing %q:\n%s", key, stdout)
		}
	}

	// self set stores the explicit report; the painted line uses the documented
	// compact form and the issue is separate.
	code, stdout, stderr = boardCLI(t,
		"self", "set",
		"--clarity", "strained", "--load", "62", "--health", "degraded",
		"--mood", "tired", "--issue", "lost a fact",
		"--note", "не могу вспомнить, о чём договорились",
		"--state", statePath,
	)
	if code != exitOK || stderr != "" {
		t.Fatalf("self set: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "self"); got != "Лин: ясность ●●○○ · нагрузка 62% · самочувствие degraded · настроение tired · самоотчёт только что · не могу вспомнить, о чём договорились" {
		t.Fatalf("self set line = %q", got)
	}
	if got := boardField(t, stdout, "issue"); got != "lost a fact" {
		t.Fatalf("self set issue = %q", got)
	}
	if got := boardField(t, stdout, "source"); got != "самоотчёт" {
		t.Fatalf("self set source = %q", got)
	}
	if got := boardField(t, stdout, "report"); got != `clarity=strained load=62% health=degraded mood=tired issue="lost a fact" note="не могу вспомнить, о чём договорились" at=`+boardField(t, stdout, "at") {
		t.Fatalf("self set report = %q", got)
	}
	state := readBoardFile(t, statePath)
	if state.Self == nil || state.Self.Report == nil || state.Self.Auto != nil {
		t.Fatalf("saved self = %+v", state.Self)
	}
	report := state.Self.Report
	if report.Clarity != board.SelfClarityStrained || report.Load == nil || *report.Load != 62 || report.Health != board.SelfHealthDegraded || report.Mood != board.SelfMoodTired || report.Issue != "lost a fact" {
		t.Fatalf("saved report = %+v", report)
	}
	if report.Source != board.SelfSourceSelf {
		t.Fatalf("saved report source = %q", report.Source)
	}
	if _, err := time.Parse(time.RFC3339, report.At); err != nil {
		t.Fatalf("saved report at = %q: %v", report.At, err)
	}

	// status shows the indicator and its source/issue; --json projects it.
	code, stdout, stderr = boardCLI(t, "status", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("status after self set: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "self"); got != "Лин: ясность ●●○○ · нагрузка 62% · самочувствие degraded · настроение tired · самоотчёт только что · не могу вспомнить, о чём договорились" {
		t.Fatalf("status self = %q", got)
	}
	if got := boardField(t, stdout, "self-source"); got != "самоотчёт только что" {
		t.Fatalf("status self-source = %q", got)
	}
	if got := boardField(t, stdout, "self-issue"); got != "lost a fact" {
		t.Fatalf("status self-issue = %q", got)
	}
	code, stdout, stderr = boardCLI(t, "status", "--json", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("status --json after self set: code=%d stderr=%q", code, stderr)
	}
	var status board.Status
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("decode status JSON: %v\n%s", err, stdout)
	}
	if status.Self == nil || status.Self.Report == nil || status.SelfStale || status.SelfIssue != "lost a fact" || !strings.HasPrefix(status.SelfSourceLabel, "самоотчёт") {
		t.Fatalf("status self fields = self:%+v label:%q issue:%q stale:%t", status.Self, status.SelfSourceLabel, status.SelfIssue, status.SelfStale)
	}
	if status.SelfEffective.Source != board.SelfSourceSelf || status.SelfEffective.Clarity != board.SelfClarityStrained || status.SelfEffective.Load == nil || *status.SelfEffective.Load != 62 {
		t.Fatalf("status SelfEffective = %+v", status.SelfEffective)
	}
	if !strings.Contains(status.SelfText, "Лин: ясность ●●○○") || !strings.Contains(status.SelfText, "нагрузка 62%") {
		t.Fatalf("status SelfText = %q", status.SelfText)
	}
	var rawStatus map[string]any
	if err := json.Unmarshal([]byte(stdout), &rawStatus); err != nil {
		t.Fatalf("decode raw status: %v", err)
	}
	for _, key := range []string{"self", "selfEffective", "selfText", "selfIssue", "selfSourceLabel", "selfStale"} {
		if _, present := rawStatus[key]; !present {
			t.Fatalf("status JSON missing %q:\n%s", key, stdout)
		}
	}

	// Staleness: a report older than 2h is marked "(устарел)" in the CLI, the
	// line and the JSON.
	state, _, err := board.Load(statePath)
	if err != nil {
		t.Fatalf("reload state: %v", err)
	}
	oldAt := time.Now().UTC().Add(-2*time.Hour - 5*time.Minute).Truncate(time.Second)
	state.Self.Report.At = oldAt.Format(time.RFC3339)
	if err := board.Save(statePath, state); err != nil {
		t.Fatalf("age report: %v", err)
	}
	code, stdout, stderr = boardCLI(t, "self", "show", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self show stale: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "stale"); got != "yes" {
		t.Fatalf("stale show stale = %q", got)
	}
	if got := boardField(t, stdout, "source-label"); !strings.HasSuffix(got, "(устарел)") || !strings.Contains(got, "самоотчёт") {
		t.Fatalf("stale show source-label = %q", got)
	}
	if got := boardField(t, stdout, "self"); !strings.Contains(got, "самоотчёт 2 ч назад (устарел)") {
		t.Fatalf("stale show self = %q", got)
	}
	code, stdout, stderr = boardCLI(t, "status", "--json", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("status --json stale: code=%d stderr=%q", code, stderr)
	}
	status = board.Status{}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("decode stale status: %v", err)
	}
	if !status.SelfStale || !strings.Contains(status.SelfSourceLabel, "(устарел)") {
		t.Fatalf("stale status = stale:%t label:%q", status.SelfStale, status.SelfSourceLabel)
	}

	// Full replace: omitted fields are cleared (no load/mood/issue/note left).
	code, stdout, stderr = boardCLI(t, "self", "set", "--clarity", "clear", "--health", "ok", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self set replace: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "report"); !strings.Contains(got, "clarity=clear") || !strings.Contains(got, "health=ok") || strings.Contains(got, "load=") || strings.Contains(got, "mood=") || strings.Contains(got, "issue=") || strings.Contains(got, "note=") {
		t.Fatalf("replaced report = %q", got)
	}
	state = readBoardFile(t, statePath)
	if report := state.Self.Report; report.Load != nil || report.Mood != "" || report.Issue != "" || report.Note != "" || report.Clarity != board.SelfClarityClear || report.Health != board.SelfHealthOK {
		t.Fatalf("saved replaced report = %+v", report)
	}

	// A newline in --note is single-lined (one-line human explanation).
	code, _, stderr = boardCLI(t, "self", "set", "--mood", "calm", "--note", "первая\nвторая", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self set multiline note: code=%d stderr=%q", code, stderr)
	}
	if state = readBoardFile(t, statePath); state.Self.Report.Note != "первая вторая" {
		t.Fatalf("saved multiline note = %q", state.Self.Report.Note)
	}

	// self clear drops the report and is a no-op (no rewrite) the second time.
	code, stdout, stderr = boardCLI(t, "self", "clear", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self clear: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "changed"); got != "yes" {
		t.Fatalf("self clear changed = %q", got)
	}
	if state = readBoardFile(t, statePath); state.Self != nil {
		t.Fatalf("self clear kept self = %+v", state.Self)
	}
	before, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state before no-op clear: %v", err)
	}
	code, stdout, stderr = boardCLI(t, "self", "clear", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self clear no-op: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "changed"); got != "no" {
		t.Fatalf("no-op clear changed = %q", got)
	}
	after, err := os.ReadFile(statePath)
	if err != nil || string(after) != string(before) {
		t.Fatalf("no-op clear rewrote the state (err=%v)", err)
	}
	code, stdout, stderr = boardCLI(t, "self", "show", "--json", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self show after clear: code=%d stderr=%q", code, stderr)
	}
	var clearedShow board.SelfShow
	if err := json.Unmarshal([]byte(stdout), &clearedShow); err != nil {
		t.Fatalf("decode cleared self show: %v", err)
	}
	if clearedShow.Source != board.SelfSourceNone || clearedShow.Report != nil || clearedShow.Auto != nil || clearedShow.Line != "Лин: состояние не сообщалось" {
		t.Fatalf("cleared self show = %+v", clearedShow)
	}

	// clear (without --all) keeps the auto suggestion; clear --all drops both.
	bothPath := filepath.Join(t.TempDir(), "board-state.json")
	both := board.Default()
	both.Self = &board.SelfState{
		Report: &board.SelfReport{Mood: board.SelfMoodCalm, At: "2026-12-15T11:00:00Z", Source: board.SelfSourceSelf},
		Auto:   &board.SelfAuto{Clarity: board.SelfClarityFoggy, At: "2026-12-15T11:15:00Z", Source: board.SelfSourceAuto},
	}
	if err := board.Save(bothPath, both); err != nil {
		t.Fatalf("seed report+auto: %v", err)
	}
	code, stdout, stderr = boardCLI(t, "self", "clear", "--state", bothPath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self clear report+auto: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "self-auto"); got != "kept" {
		t.Fatalf("self clear kept auto = %q", got)
	}
	if state = readBoardFile(t, bothPath); state.Self == nil || state.Self.Report != nil || state.Self.Auto == nil {
		t.Fatalf("self clear report+auto = %+v", state.Self)
	}
	code, stdout, stderr = boardCLI(t, "self", "clear", "--all", "--state", bothPath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self clear --all: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "self-auto"); got != "none" {
		t.Fatalf("self clear --all auto = %q", got)
	}
	if state = readBoardFile(t, bothPath); state.Self != nil {
		t.Fatalf("self clear --all kept self = %+v", state.Self)
	}

	// A malformed state is a data error for every self command and is never
	// rewritten.
	brokenPath := filepath.Join(t.TempDir(), "board-state.json")
	if err := os.WriteFile(brokenPath, []byte(`{"schemaVersion":2}`), 0o600); err != nil {
		t.Fatalf("write broken state: %v", err)
	}
	for _, args := range [][]string{
		{"self", "show", "--state", brokenPath},
		{"self", "set", "--clarity", "clear", "--state", brokenPath},
		{"self", "clear", "--state", brokenPath},
		{"self", "auto", "--metrics", metricsPathForTest(t), "--state", brokenPath},
	} {
		code, _, stderr := boardCLI(t, args...)
		if code != exitVerification || !strings.Contains(stderr, "unsupported schemaVersion 2") {
			t.Fatalf("broken state %v: code=%d stderr=%q", args, code, stderr)
		}
	}
	if raw, err := os.ReadFile(brokenPath); err != nil || string(raw) != `{"schemaVersion":2}` {
		t.Fatalf("broken state was rewritten: %q err=%v", raw, err)
	}
}

// metricsPathForTest writes a valid minimal metrics input file and returns its
// path (used to reach the state-load error path of `self auto`).
func metricsPathForTest(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "metrics.json")
	if err := os.WriteFile(path, []byte(`{"contextPercent":10}`), 0o600); err != nil {
		t.Fatalf("write metrics: %v", err)
	}
	return path
}

func TestBoardSelfAutoMetricsAndLive(t *testing.T) {
	clearBoardEnv(t)
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	for _, args := range [][]string{
		{"context", "set", "--phase", "working", "--percent", "70", "--note", "22k/32k", "--state", statePath},
		{"task", "set", "M22 indicator", "--state", statePath},
		{"note", "add", "Как ты?", "--state", statePath},
	} {
		if code, _, stderr := boardCLI(t, args...); code != exitOK {
			t.Fatalf("seed %v: %q", args, stderr)
		}
	}

	// self auto from state metrics only: context 70%, one unread note, one task.
	code, stdout, stderr := boardCLI(t, "self", "auto", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self auto state: code=%d stderr=%q", code, stderr)
	}
	for field, want := range map[string]string{
		"auto-clarity": "strained",
		"auto-load":    "70%",
		"auto-health":  "unknown",
		"auto-issue":   "контекст 70%",
		"auto-source":  "state",
		"issue":        "контекст 70%",
		"source":       "авто",
	} {
		if got := boardField(t, stdout, field); got != want {
			t.Fatalf("self auto state %s = %q, want %q\n%s", field, got, want, stdout)
		}
	}
	if got := boardField(t, stdout, "auto-basis"); !strings.Contains(got, "contextPercent=70") || !strings.Contains(got, "queue=1") || !strings.Contains(got, "activeTasks=1") || !strings.Contains(got, "source=state") {
		t.Fatalf("auto-basis = %q", got)
	}
	if got := boardField(t, stdout, "self"); got != "Лин: ясность ●●○○ · нагрузка 70% · самочувствие — · авто только что" {
		t.Fatalf("self auto state line = %q", got)
	}
	state := readBoardFile(t, statePath)
	if state.Self == nil || state.Self.Auto == nil || state.Self.Report != nil {
		t.Fatalf("saved auto = %+v", state.Self)
	}
	auto := state.Self.Auto
	if auto.Clarity != board.SelfClarityStrained || auto.Load == nil || *auto.Load != 70 || auto.Health != "" || auto.Issue != "контекст 70%" || auto.Source != board.SelfSourceAuto {
		t.Fatalf("saved auto = %+v", auto)
	}
	if auto.Basis == nil || auto.Basis.Source != "state" || auto.Basis.ContextPercent == nil || *auto.Basis.ContextPercent != 70 || auto.Basis.Queue == nil || *auto.Basis.Queue != 1 || auto.Basis.ActiveTasks == nil || *auto.Basis.ActiveTasks != 1 {
		t.Fatalf("saved auto basis = %+v", auto.Basis)
	}
	if _, err := time.Parse(time.RFC3339, auto.At); err != nil {
		t.Fatalf("saved auto at = %q: %v", auto.At, err)
	}

	// self show / status project the auto suggestion as the effective state.
	code, stdout, stderr = boardCLI(t, "self", "show", "--json", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self show auto: code=%d stderr=%q", code, stderr)
	}
	var show board.SelfShow
	if err := json.Unmarshal([]byte(stdout), &show); err != nil {
		t.Fatalf("decode self show auto: %v", err)
	}
	if show.Source != board.SelfSourceAuto || show.Report != nil || show.Auto == nil || show.Effective.Clarity != board.SelfClarityStrained || show.Effective.Load == nil || *show.Effective.Load != 70 || show.Effective.Health != "" || show.Effective.Issue != "контекст 70%" {
		t.Fatalf("show auto = %+v", show)
	}
	if !strings.HasPrefix(show.SourceLabel, "авто ") || show.Stale {
		t.Fatalf("show auto source label = %q stale=%t", show.SourceLabel, show.Stale)
	}
	code, stdout, stderr = boardCLI(t, "status", "--json", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("status --json auto: code=%d stderr=%q", code, stderr)
	}
	var status board.Status
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("decode status auto: %v", err)
	}
	if status.SelfEffective.Source != board.SelfSourceAuto || status.SelfIssue != "контекст 70%" || status.SelfStale || !strings.Contains(status.SelfText, "нагрузка 70%") {
		t.Fatalf("status auto = effective:%+v issue:%q stale:%t text:%q", status.SelfEffective, status.SelfIssue, status.SelfStale, status.SelfText)
	}

	// Precedence: a partial report wins the fields it sets; auto fills load and
	// (when the report leaves it empty) the issue.
	code, stdout, stderr = boardCLI(t, "self", "set", "--clarity", "clear", "--health", "ok", "--mood", "calm", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self set partial: code=%d stderr=%q", code, stderr)
	}
	code, stdout, stderr = boardCLI(t, "self", "show", "--json", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self show partial: code=%d stderr=%q", code, stderr)
	}
	show = board.SelfShow{}
	if err := json.Unmarshal([]byte(stdout), &show); err != nil {
		t.Fatalf("decode partial show: %v", err)
	}
	if show.Effective.Clarity != board.SelfClarityClear || show.Effective.Health != board.SelfHealthOK || show.Effective.Mood != board.SelfMoodCalm {
		t.Fatalf("report fields not preferred: %+v", show.Effective)
	}
	if show.Effective.Load == nil || *show.Effective.Load != 70 || show.Effective.Issue != "контекст 70%" {
		t.Fatalf("auto fallback not used: %+v", show.Effective)
	}
	if show.Source != board.SelfSourceMixed || !strings.Contains(show.SourceLabel, "самоотчёт") || !strings.Contains(show.SourceLabel, "авто") {
		t.Fatalf("mixed source = %q / %q", show.Source, show.SourceLabel)
	}

	// A complete report hides auto (including its issue).
	code, _, stderr = boardCLI(t, "self", "set", "--clarity", "clear", "--load", "10", "--health", "ok", "--mood", "calm", "--issue", "all good", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self set complete: code=%d stderr=%q", code, stderr)
	}
	code, stdout, stderr = boardCLI(t, "self", "show", "--json", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self show complete: code=%d stderr=%q", code, stderr)
	}
	show = board.SelfShow{}
	if err := json.Unmarshal([]byte(stdout), &show); err != nil {
		t.Fatalf("decode complete show: %v", err)
	}
	if show.Source != board.SelfSourceSelf || show.Effective.Load == nil || *show.Effective.Load != 10 || show.Effective.Issue != "all good" || strings.Contains(show.SourceLabel, "авто") {
		t.Fatalf("complete report show = source:%q effective:%+v label:%q", show.Source, show.Effective, show.SourceLabel)
	}

	// Clearing the report makes the stored auto suggestion visible again.
	code, stdout, stderr = boardCLI(t, "self", "clear", "--state", statePath)
	if code != exitOK || stderr != "" || boardField(t, stdout, "self-auto") != "kept" {
		t.Fatalf("self clear with auto: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	code, stdout, stderr = boardCLI(t, "self", "show", "--json", "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self show after clear: code=%d stderr=%q", code, stderr)
	}
	show = board.SelfShow{}
	if err := json.Unmarshal([]byte(stdout), &show); err != nil {
		t.Fatalf("decode show after clear: %v", err)
	}
	if show.Source != board.SelfSourceAuto || show.Effective.Clarity != board.SelfClarityStrained || show.Effective.Load == nil || *show.Effective.Load != 70 || show.Effective.Issue != "контекст 70%" || show.Report != nil {
		t.Fatalf("auto after clear = %+v", show)
	}

	// No metrics at all: say unknown, never invent, and do not create the state.
	missingState := filepath.Join(t.TempDir(), "board-state.json")
	code, stdout, stderr = boardCLI(t, "self", "auto", "--state", missingState)
	if code != exitOK || stderr != "" {
		t.Fatalf("self auto no metrics: code=%d stderr=%q", code, stderr)
	}
	for field, want := range map[string]string{
		"auto":         "unknown",
		"auto-clarity": "unknown",
		"auto-load":    "unknown",
		"auto-health":  "unknown",
		"auto-issue":   "<none>",
		"self":         "Лин: состояние не сообщалось",
		"source":       "none",
	} {
		if got := boardField(t, stdout, field); got != want {
			t.Fatalf("self auto no metrics %s = %q, want %q\n%s", field, got, want, stdout)
		}
	}
	if !strings.Contains(boardField(t, stdout, "auto-note"), "no local metric values available") {
		t.Fatalf("self auto no metrics auto-note = %q", boardField(t, stdout, "auto-note"))
	}
	if _, err := os.Stat(missingState); !os.IsNotExist(err) {
		t.Fatalf("self auto with no metrics created the state file: %v", err)
	}

	// A previously stored auto suggestion is cleared when a refresh finds no
	// metrics (a stale suggestion must not linger).
	noMetricsState := filepath.Join(t.TempDir(), "board-state.json")
	staleAuto := board.Default()
	staleAuto.Self = &board.SelfState{Auto: &board.SelfAuto{
		Clarity: board.SelfClarityFoggy,
		Load:    boardIntPtr(55),
		At:      time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second).Format(time.RFC3339),
		Source:  board.SelfSourceAuto,
	}}
	if err := board.Save(noMetricsState, staleAuto); err != nil {
		t.Fatalf("seed stale auto: %v", err)
	}
	code, stdout, stderr = boardCLI(t, "self", "auto", "--state", noMetricsState)
	if code != exitOK || stderr != "" {
		t.Fatalf("self auto clears stale: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "auto"); got != "unknown" {
		t.Fatalf("clear stale auto field = %q", got)
	}
	if state = readBoardFile(t, noMetricsState); state.Self != nil {
		t.Fatalf("stale auto was not cleared: %+v", state.Self)
	}

	// --metrics input JSON: full override, stale observation time, custom source.
	metricsPath := filepath.Join(t.TempDir(), "metrics.json")
	oldAt := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	metricsJSON := fmt.Sprintf(`{"contextPercent":65,"compactions":2,"compactionActive":false,"errors":1,"queue":3,"activeTasks":1,"reachable":true,"health":"degraded","lastError":"tool denied","source":"prepare","at":%q}`, oldAt.Format(time.RFC3339))
	if err := os.WriteFile(metricsPath, []byte(metricsJSON), 0o600); err != nil {
		t.Fatalf("write metrics: %v", err)
	}
	metricsState := filepath.Join(t.TempDir(), "board-state.json")
	code, stdout, stderr = boardCLI(t, "self", "auto", "--metrics", metricsPath, "--state", metricsState)
	if code != exitOK || stderr != "" {
		t.Fatalf("self auto metrics: code=%d stderr=%q", code, stderr)
	}
	for field, want := range map[string]string{
		"auto-clarity": "strained",
		"auto-load":    "65%",
		"auto-health":  "degraded",
		"auto-issue":   "tool denied",
		"auto-at":      oldAt.Format(time.RFC3339),
		"auto-source":  "prepare",
		"source":       "авто",
	} {
		if got := boardField(t, stdout, field); got != want {
			t.Fatalf("self auto metrics %s = %q, want %q\n%s", field, got, want, stdout)
		}
	}
	if got := boardField(t, stdout, "auto-basis"); !strings.Contains(got, "contextPercent=65") || !strings.Contains(got, "compactions=2") || !strings.Contains(got, "errors=1") || !strings.Contains(got, "queue=3") || !strings.Contains(got, "activeTasks=1") || !strings.Contains(got, "reachable=true") || !strings.Contains(got, "health=degraded") || !strings.Contains(got, `lastError="tool denied"`) || !strings.Contains(got, "source=prepare") {
		t.Fatalf("metrics auto-basis = %q", got)
	}
	if got := boardField(t, stdout, "self"); got != "Лин: ясность ●●○○ · нагрузка 65% · самочувствие degraded · авто 3 ч назад (устарел)" {
		t.Fatalf("metrics self line = %q", got)
	}
	code, stdout, stderr = boardCLI(t, "self", "show", "--json", "--state", metricsState)
	if code != exitOK || stderr != "" {
		t.Fatalf("self show metrics: code=%d stderr=%q", code, stderr)
	}
	show = board.SelfShow{}
	if err := json.Unmarshal([]byte(stdout), &show); err != nil {
		t.Fatalf("decode metrics show: %v", err)
	}
	if show.Source != board.SelfSourceAuto || !show.Stale || !strings.Contains(show.SourceLabel, "3 ч назад (устарел)") || show.Effective.Load == nil || *show.Effective.Load != 65 || show.Effective.Health != board.SelfHealthDegraded || show.Effective.Issue != "tool denied" {
		t.Fatalf("metrics show = %+v", show)
	}
	if show.Auto == nil || show.Auto.At != oldAt.Format(time.RFC3339) || show.Auto.Basis == nil || show.Auto.Basis.Source != "prepare" {
		t.Fatalf("metrics auto snapshot = %+v", show.Auto)
	}

	// Invalid metrics: data error (exit 3) and no state written; missing file is
	// a runtime error (exit 1).
	for _, bad := range []struct {
		name string
		raw  string
	}{
		{name: "malformed", raw: "{"},
		{name: "context high", raw: `{"contextPercent":101}`},
		{name: "health bad", raw: `{"health":"sick"}`},
		{name: "trailing", raw: `{"queue":1} {"queue":2}`},
	} {
		badPath := filepath.Join(t.TempDir(), "bad-metrics.json")
		if err := os.WriteFile(badPath, []byte(bad.raw), 0o600); err != nil {
			t.Fatalf("write bad metrics: %v", err)
		}
		badState := filepath.Join(t.TempDir(), "board-state.json")
		code, _, stderr := boardCLI(t, "self", "auto", "--metrics", badPath, "--state", badState)
		if code != exitVerification {
			t.Fatalf("bad metrics %s: code=%d (want %d) stderr=%q", bad.name, code, exitVerification, stderr)
		}
		if _, err := os.Stat(badState); !os.IsNotExist(err) {
			t.Fatalf("bad metrics %s created the state file: %v", bad.name, err)
		}
	}
	code, _, stderr = boardCLI(t, "self", "auto", "--metrics", filepath.Join(t.TempDir(), "missing.json"), "--state", filepath.Join(t.TempDir(), "board-state.json"))
	if code != exitRuntime || !strings.Contains(stderr, "read metrics file") {
		t.Fatalf("missing metrics: code=%d stderr=%q", code, stderr)
	}

	// --live on a copied/staged home, combined with --metrics: metrics override
	// the journal fields, the journal is read-only, and the source names both.
	base := time.Now().UTC().Truncate(time.Second)
	copied := t.TempDir()
	journalPath := writeBoardLiveJournal(t, copied, "session-m22-live", base.Add(-15*time.Minute).UnixMilli(), boardLiveEventsAt(base))
	journalBefore, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal before: %v", err)
	}
	liveState := filepath.Join(t.TempDir(), "board-state.json")
	code, stdout, stderr = boardCLI(t, "self", "auto", "--live", "--home", copied, "--metrics", metricsPath, "--state", liveState)
	if code != exitOK || stderr != "" {
		t.Fatalf("self auto live+metrics: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "live"); got != "session-m22-live" {
		t.Fatalf("live field = %q", got)
	}
	if got := boardField(t, stdout, "live-home"); got != copied {
		t.Fatalf("live-home = %q", got)
	}
	if got := boardField(t, stdout, "auto-source"); got != "live+prepare" {
		t.Fatalf("live+metrics auto-source = %q", got)
	}
	if got := boardField(t, stdout, "auto-basis"); !strings.Contains(got, "contextPercent=65") || !strings.Contains(got, "compactions=2") || !strings.Contains(got, "errors=1") || !strings.Contains(got, "source=live+prepare") {
		t.Fatalf("live+metrics auto-basis = %q", got)
	}
	if got := boardField(t, stdout, "auto-issue"); got != "tool denied" {
		t.Fatalf("live+metrics auto-issue = %q", got)
	}
	journalAfter, err := os.ReadFile(journalPath)
	if err != nil || string(journalAfter) != string(journalBefore) {
		t.Fatalf("self auto --live modified the journal (err=%v)", err)
	}
	state = readBoardFile(t, liveState)
	if state.Self == nil || state.Self.Auto == nil || state.Self.Auto.Basis == nil || state.Self.Auto.Basis.Source != "live+prepare" {
		t.Fatalf("live+metrics saved auto = %+v", state.Self)
	}

	// --live only: state metrics + journal fields, no error signals.
	copied2 := t.TempDir()
	journalPath2 := writeBoardLiveJournal(t, copied2, "session-m22-live", base.Add(-15*time.Minute).UnixMilli(), boardLiveEventsAt(base))
	statePath2 := filepath.Join(copied2, board.StateFileName)
	for _, args := range [][]string{
		{"task", "set", "live auto", "--state", statePath2},
		{"note", "add", "waiting", "--state", statePath2},
	} {
		if code, _, stderr := boardCLI(t, args...); code != exitOK {
			t.Fatalf("seed live state %v: %q", args, stderr)
		}
	}
	journalBefore2, err := os.ReadFile(journalPath2)
	if err != nil {
		t.Fatalf("read journal 2 before: %v", err)
	}
	code, stdout, stderr = boardCLI(t, "self", "auto", "--live", "--home", copied2, "--state", statePath2)
	if code != exitOK || stderr != "" {
		t.Fatalf("self auto live only: code=%d stderr=%q", code, stderr)
	}
	for field, want := range map[string]string{
		"auto-clarity": "foggy",
		"auto-load":    "43%",
		"auto-health":  "ok",
		"auto-issue":   "<none>",
		"auto-source":  "state+live",
		"live":         "session-m22-live",
	} {
		if got := boardField(t, stdout, field); got != want {
			t.Fatalf("live only %s = %q, want %q\n%s", field, got, want, stdout)
		}
	}
	if got := boardField(t, stdout, "auto-basis"); !strings.Contains(got, "contextPercent=43") || !strings.Contains(got, "compactions=1") || !strings.Contains(got, "errors=0") || !strings.Contains(got, "queue=1") || !strings.Contains(got, "activeTasks=1") || !strings.Contains(got, "source=state+live") {
		t.Fatalf("live only auto-basis = %q", got)
	}
	journalAfter2, err := os.ReadFile(journalPath2)
	if err != nil || string(journalAfter2) != string(journalBefore2) {
		t.Fatalf("live-only auto modified the journal (err=%v)", err)
	}
	state = readBoardFile(t, statePath2)
	if state.Self.Auto == nil || state.Self.Auto.Basis == nil || state.Self.Auto.Basis.Source != "state+live" || state.Task != "live auto" {
		t.Fatalf("live only saved state = %+v task=%q", state.Self, state.Task)
	}

	// --live with no journal: live contributes nothing; state metrics still
	// work and the missing journal is reported, not treated as an error.
	emptyHome := t.TempDir()
	emptyStatePath := filepath.Join(emptyHome, board.StateFileName)
	for _, args := range [][]string{
		{"task", "set", "no journal", "--state", emptyStatePath},
		{"note", "add", "waiting", "--state", emptyStatePath},
	} {
		if code, _, stderr := boardCLI(t, args...); code != exitOK {
			t.Fatalf("seed empty home %v: %q", args, stderr)
		}
	}
	code, stdout, stderr = boardCLI(t, "self", "auto", "--live", "--home", emptyHome, "--state", emptyStatePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("self auto live missing journal: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "live"); got != "<none>" {
		t.Fatalf("missing live field = %q", got)
	}
	if got := boardField(t, stdout, "live-note"); !strings.Contains(got, "no session journal found") {
		t.Fatalf("missing live-note = %q", got)
	}
	for field, want := range map[string]string{
		"auto-clarity": "unknown",
		"auto-load":    "30%",
		"auto-health":  "unknown",
		"auto-source":  "state",
	} {
		if got := boardField(t, stdout, field); got != want {
			t.Fatalf("missing journal %s = %q, want %q\n%s", field, got, want, stdout)
		}
	}
	if state = readBoardFile(t, emptyStatePath); state.Self.Auto == nil || state.Self.Auto.Basis.Source != "state" || state.Self.Auto.Load == nil || *state.Self.Auto.Load != 30 {
		t.Fatalf("missing journal saved auto = %+v", state.Self)
	}

	// A pinned missing session is a data error for self auto (like status --live)
	// and writes nothing.
	pinnedHome := t.TempDir()
	pinnedState := filepath.Join(pinnedHome, board.StateFileName)
	code, _, stderr = boardCLI(t, "self", "auto", "--live", "--session", "session-nope", "--home", pinnedHome, "--state", pinnedState)
	if code != exitVerification || !strings.Contains(stderr, "not found") {
		t.Fatalf("self auto pinned missing: code=%d stderr=%q", code, stderr)
	}
	if _, err := os.Stat(pinnedState); !os.IsNotExist(err) {
		t.Fatalf("self auto pinned missing created the state file: %v", err)
	}

	// --live with no journal and no state: no metrics, no state file created.
	emptyHome2 := t.TempDir()
	code, stdout, stderr = boardCLI(t, "self", "auto", "--live", "--home", emptyHome2, "--state", filepath.Join(emptyHome2, board.StateFileName))
	if code != exitOK || stderr != "" {
		t.Fatalf("self auto live empty: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "auto"); got != "unknown" {
		t.Fatalf("live empty auto = %q", got)
	}
	if _, err := os.Stat(filepath.Join(emptyHome2, board.StateFileName)); !os.IsNotExist(err) {
		t.Fatalf("live empty auto created the state file: %v", err)
	}
}

func TestBoardSelfFencesAndReadOnly(t *testing.T) {
	clearBoardEnv(t)
	sentinel := t.TempDir()
	t.Setenv("DSH_HOME", sentinel)
	copied := t.TempDir()
	base := time.Now().UTC().Truncate(time.Second)
	journalPath := writeBoardLiveJournal(t, copied, "session-copy", base.Add(-15*time.Minute).UnixMilli(), boardLiveEventsAt(base))
	statePath := filepath.Join(copied, board.StateFileName)
	for _, args := range [][]string{
		{"task", "set", "fence copy", "--state", statePath},
		{"note", "add", "copy note", "--state", statePath},
	} {
		if code, _, stderr := boardCLI(t, args...); code != exitOK {
			t.Fatalf("seed copied state %v: %q", args, stderr)
		}
	}
	metricsPath := filepath.Join(t.TempDir(), "metrics.json")
	if err := os.WriteFile(metricsPath, []byte(`{"contextPercent":30}`), 0o600); err != nil {
		t.Fatalf("write metrics: %v", err)
	}
	before := boardTreeSnapshot(t, copied)

	// Every self command fences its inputs before any read: the live sentinel,
	// the live home and the metrics file are refused (exit 4), with the
	// sentinel and the copied home byte-untouched.
	refused := [][]string{
		{"self", "show", "--state", filepath.Join(sentinel, "board-state.json")},
		{"self", "set", "--clarity", "clear", "--state", filepath.Join(sentinel, "board-state.json")},
		{"self", "auto", "--state", filepath.Join(sentinel, "board-state.json")},
		{"self", "clear", "--state", filepath.Join(sentinel, "board-state.json")},
		{"self", "auto", "--live", "--home", sentinel, "--state", statePath},
		{"self", "auto", "--live", "--home", sentinel},
		{"self", "auto", "--metrics", filepath.Join(sentinel, "metrics.json"), "--state", statePath},
		{"self", "auto", "--metrics", filepath.Join(sentinel, "metrics.json"), "--live", "--home", copied, "--state", statePath},
	}
	for _, args := range refused {
		code, stdout, stderr := boardCLI(t, args...)
		if code != exitRefusal {
			t.Fatalf("self fence %v: code=%d (want %d) stdout=%q stderr=%q", args, code, exitRefusal, stdout, stderr)
		}
		if !strings.Contains(stderr, "refusing") || (!strings.Contains(stderr, "live home") && !strings.Contains(stderr, "live journal")) {
			t.Fatalf("self fence %v: stderr=%q", args, stderr)
		}
		if stdout != "" {
			t.Fatalf("self fence %v: wrote stdout %q", args, stdout)
		}
	}
	entries, err := os.ReadDir(sentinel)
	if err != nil {
		t.Fatalf("read sentinel: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("live home sentinel was touched: %v", entries)
	}
	if after := boardTreeSnapshot(t, copied); after != before {
		t.Fatalf("refused self commands modified the copied home:\nbefore:\n%s\nafter:\n%s", before, after)
	}

	// A live journal root / .dsh/sessions path is refused even without DSH_HOME.
	t.Setenv("DSH_HOME", "")
	liveJournalRoot := filepath.Join(t.TempDir(), ".dsh", "sessions")
	for _, args := range [][]string{
		{"self", "auto", "--metrics", filepath.Join(liveJournalRoot, "metrics.json"), "--state", statePath},
		{"self", "auto", "--live", "--home", liveJournalRoot, "--state", statePath},
		{"self", "set", "--clarity", "clear", "--state", filepath.Join(liveJournalRoot, "board-state.json")},
	} {
		code, stdout, stderr := boardCLI(t, args...)
		if code != exitRefusal || !strings.Contains(stderr, "live journal path") {
			t.Fatalf("live journal fence %v: code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}

	// The documented live homes (C:\Linhome, C:\Linhome\home) are refused on
	// Windows; the probe paths do not exist, so a fence failure would be a
	// not-found error rather than a read of live data.
	if runtime.GOOS == "windows" {
		t.Setenv("DSH_HOME", sentinel)
		for _, args := range [][]string{
			{"self", "auto", "--live", "--home", `C:\Linhome`, "--state", statePath},
			{"self", "auto", "--metrics", `C:\Linhome\home\m22-fence-probe-metrics.json`, "--state", statePath},
			{"self", "set", "--clarity", "clear", "--state", `C:\Linhome\home\m22-fence-probe-state.json`},
		} {
			code, stdout, stderr := boardCLI(t, args...)
			if code != exitRefusal || !strings.Contains(stderr, "refusing") {
				t.Fatalf("documented live home fence %v: code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
			}
		}
	}

	// A copied/staged home is allowed: --live reads its journal read-only and
	// writes only the state file's auto suggestion.
	t.Setenv("DSH_HOME", sentinel)
	journalBefore, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal before: %v", err)
	}
	code, stdout, stderr := boardCLI(t, "self", "auto", "--live", "--home", copied, "--state", statePath)
	if code != exitOK || stderr != "" {
		t.Fatalf("copied home self auto: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "live"); got != "session-copy" {
		t.Fatalf("copied home live = %q", got)
	}
	journalAfter, err := os.ReadFile(journalPath)
	if err != nil || string(journalAfter) != string(journalBefore) {
		t.Fatalf("copied home self auto modified the journal (err=%v)", err)
	}
	state := readBoardFile(t, statePath)
	if state.Self == nil || state.Self.Auto == nil || state.Self.Auto.Basis == nil || state.Self.Auto.Basis.Source != "state+live" {
		t.Fatalf("copied home saved auto = %+v", state.Self)
	}
	if state.Task != "fence copy" {
		t.Fatalf("copied home task = %q", state.Task)
	}

	// self show (human and JSON) is strictly read-only on the state file.
	stateBefore, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state before show: %v", err)
	}
	for _, args := range [][]string{
		{"self", "show", "--state", statePath},
		{"self", "show", "--json", "--state", statePath},
	} {
		if code, _, stderr := boardCLI(t, args...); code != exitOK || stderr != "" {
			t.Fatalf("self show read-only %v: code=%d stderr=%q", args, code, stderr)
		}
	}
	stateAfter, err := os.ReadFile(statePath)
	if err != nil || string(stateAfter) != string(stateBefore) {
		t.Fatalf("self show modified the state file (err=%v)", err)
	}
	journalAfter, err = os.ReadFile(journalPath)
	if err != nil || string(journalAfter) != string(journalBefore) {
		t.Fatalf("self show modified the journal (err=%v)", err)
	}

	// --metrics from an ordinary temp file is allowed and fenced independently.
	okState := filepath.Join(t.TempDir(), "board-state.json")
	code, stdout, stderr = boardCLI(t, "self", "auto", "--metrics", metricsPath, "--state", okState)
	if code != exitOK || stderr != "" {
		t.Fatalf("metrics-only auto: code=%d stderr=%q", code, stderr)
	}
	if got := boardField(t, stdout, "auto-load"); got != "30%" {
		t.Fatalf("metrics-only auto-load = %q", got)
	}
	if state = readBoardFile(t, okState); state.Self.Auto == nil || state.Self.Auto.Basis == nil || state.Self.Auto.Basis.Source != "metrics" {
		t.Fatalf("metrics-only saved auto = %+v", state.Self)
	}
}
