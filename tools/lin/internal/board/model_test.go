package board

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/testfixture"
)

func modelClock() time.Time {
	return time.Date(2026, 12, 15, 11, 22, 0, 0, time.UTC)
}

// newBoardModel builds a ready 100x24 board model with a fixed clock and an
// hourly refresh interval (unit tests feed tickMsg directly instead of waiting).
func newBoardModel(t *testing.T, statePath string, now *time.Time) *Model {
	t.Helper()
	model := NewModel(Options{
		StatePath:       statePath,
		Version:         "0.18.0",
		Now:             func() time.Time { return *now },
		Loc:             time.UTC,
		RefreshInterval: time.Hour,
	})
	model.Init()
	model.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	return model
}

func boardKey(code rune, mod tea.KeyMod) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{Code: code, Mod: mod})
}

func boardText(text string) tea.KeyPressMsg {
	runes := []rune(text)
	code := rune(0)
	if len(runes) > 0 {
		code = runes[0]
	}
	return tea.KeyPressMsg(tea.Key{Code: code, Text: text})
}

func boardUpdate(t *testing.T, model *Model, message tea.Msg) tea.Cmd {
	t.Helper()
	_, cmd := model.Update(message)
	return cmd
}

func boardView(model *Model) string {
	return model.View().Content
}

func isQuitCommand(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func seedState(t *testing.T, path string, now time.Time) *State {
	t.Helper()
	state := Default()
	if err := state.SetBrain("remote", "deepseek", "deepseek-flash", &Balance{Remaining: 12.5, Currency: "USD"}, now); err != nil {
		t.Fatalf("seed brain: %v", err)
	}
	if _, err := state.AddWorklog("seed worklog", now); err != nil {
		t.Fatalf("seed worklog: %v", err)
	}
	if err := Save(path, state); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	return state
}

func TestModelQuitKeys(t *testing.T) {
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	model := newBoardModel(t, statePath, &now)

	// Enter opens the composer; Esc cancels it without quitting.
	cmd := boardUpdate(t, model, boardKey(tea.KeyEnter, 0))
	if cmd != nil || !model.composing {
		t.Fatalf("enter: cmd=%v composing=%t", cmd, model.composing)
	}
	cmd = boardUpdate(t, model, boardKey(tea.KeyEscape, 0))
	if cmd != nil || model.composing {
		t.Fatalf("esc: cmd=%v composing=%t", cmd, model.composing)
	}

	// q quits in normal mode.
	cmd = boardUpdate(t, model, boardKey('q', 0))
	if !model.quitting || !isQuitCommand(cmd) {
		t.Fatalf("q did not quit: quitting=%t cmd=%v", model.quitting, cmd)
	}

	// ctrl+c quits in normal mode too.
	now = modelClock()
	model = newBoardModel(t, statePath, &now)
	cmd = boardUpdate(t, model, boardKey('c', tea.ModCtrl))
	if !model.quitting || !isQuitCommand(cmd) {
		t.Fatalf("ctrl+c did not quit: quitting=%t cmd=%v", model.quitting, cmd)
	}

	// The terminal-generated interrupt is the same user intent.
	model = newBoardModel(t, statePath, &now)
	cmd = boardUpdate(t, model, tea.InterruptMsg{})
	if !model.quitting || !isQuitCommand(cmd) {
		t.Fatalf("interrupt did not quit: quitting=%t cmd=%v", model.quitting, cmd)
	}

	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("quitting created a state file: %v", err)
	}
}

func TestModelReloadKeyAndTick(t *testing.T) {
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	state := seedState(t, statePath, now)
	model := newBoardModel(t, statePath, &now)
	if !strings.Contains(boardView(model), "brain: remote · deepseek/deepseek-flash · balance: 12.50 USD") {
		t.Fatalf("initial view missing the seeded brain:\n%s", boardView(model))
	}
	if strings.Contains(boardView(model), "seed worklog") == false {
		t.Fatalf("initial view missing the seeded worklog:\n%s", boardView(model))
	}

	// An external CLI-style update is picked up by r.
	if _, err := state.AddNote("added by another process", "", now); err != nil {
		t.Fatalf("external note: %v", err)
	}
	if err := Save(statePath, state); err != nil {
		t.Fatalf("external save: %v", err)
	}
	if strings.Contains(boardView(model), "added by another process") {
		t.Fatal("view changed before reload")
	}
	cmd := boardUpdate(t, model, boardKey('r', 0))
	if cmd != nil {
		t.Fatalf("r returned a command: %v", cmd)
	}
	if !strings.Contains(boardView(model), "added by another process") {
		t.Fatalf("r did not reload the state:\n%s", boardView(model))
	}

	// The periodic tick also reloads and re-arms itself.
	state, _, err := Load(statePath)
	if err != nil {
		t.Fatalf("reload for seed: %v", err)
	}
	if _, err := state.AddNote("added before the tick", "", now); err != nil {
		t.Fatalf("tick note: %v", err)
	}
	if err := Save(statePath, state); err != nil {
		t.Fatalf("tick save: %v", err)
	}
	cmd = boardUpdate(t, model, tickMsg{at: now})
	if cmd == nil {
		t.Fatal("tick did not schedule the next tick")
	}
	if !strings.Contains(boardView(model), "added before the tick") {
		t.Fatalf("tick did not reload the state:\n%s", boardView(model))
	}
	if model.stateErr != "" {
		t.Fatalf("unexpected state error: %s", model.stateErr)
	}
}

func TestModelComposerAddsNote(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	seedState(t, statePath, now)
	model := newBoardModel(t, statePath, &now)

	boardUpdate(t, model, boardKey('n', 0))
	if !model.composing {
		t.Fatal("n did not open the composer")
	}
	if !strings.Contains(boardView(model), "заметка > ▌") {
		t.Fatalf("empty composer not rendered:\n%s", boardView(model))
	}
	boardUpdate(t, model, boardText("Проверь сборку"))
	if !strings.Contains(boardView(model), "заметка > Проверь сборку▌") {
		t.Fatalf("composer text not rendered:\n%s", boardView(model))
	}
	if !strings.Contains(boardView(model), "enter сохранить  ·  esc отмена") {
		t.Fatalf("composer hints missing:\n%s", boardView(model))
	}

	cmd := boardUpdate(t, model, boardKey(tea.KeyEnter, 0))
	if cmd != nil {
		t.Fatalf("submit returned a command: %v", cmd)
	}
	if model.composing {
		t.Fatal("composer stayed open after submit")
	}
	if model.stateErr != "" {
		t.Fatalf("submit error: %s", model.stateErr)
	}
	state, exists, err := Load(statePath)
	if err != nil || !exists {
		t.Fatalf("load after submit: exists=%t err=%v", exists, err)
	}
	if len(state.Notes) != 1 {
		t.Fatalf("notes after submit = %+v", state.Notes)
	}
	note := state.Notes[0]
	if note.ID != "n-1" || note.From != DefaultNoteFrom || note.Text != "Проверь сборку" || note.Read {
		t.Fatalf("saved note = %+v", note)
	}
	if state.UpdatedAt != "2026-12-15T11:22:00Z" {
		t.Fatalf("saved UpdatedAt = %q", state.UpdatedAt)
	}
	view := boardView(model)
	for _, want := range []string{"● 11:22  Dima", "Проверь сборку", "Окно для тебя · непрочитано: 1", "заметка добавлена: n-1"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view after submit missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "заметка > ") {
		t.Fatalf("composer line still rendered after submit:\n%s", view)
	}

	// The saved note is unread until Lin marks it read through the CLI path.
	if _, err := state.MarkRead([]string{note.ID}, false, now); err != nil {
		t.Fatalf("mark read: %v", err)
	}
	if err := Save(statePath, state); err != nil {
		t.Fatalf("save read note: %v", err)
	}
	boardUpdate(t, model, boardKey('r', 0))
	view = boardView(model)
	if !strings.Contains(view, "○ 11:22  Dima") || strings.Contains(view, "непрочитано") {
		t.Fatalf("view after mark-read:\n%s", view)
	}
}

func TestModelComposerEscapeAndCtrlC(t *testing.T) {
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	model := newBoardModel(t, statePath, &now)

	boardUpdate(t, model, boardKey('n', 0))
	boardUpdate(t, model, boardText("черновик"))
	boardUpdate(t, model, boardKey(tea.KeyEscape, 0))
	if model.composing || model.editor.Len() != 0 {
		t.Fatalf("esc left composer open or text behind: composing=%t len=%d", model.composing, model.editor.Len())
	}
	if strings.Contains(boardView(model), "черновик") {
		t.Fatalf("cancelled draft still painted:\n%s", boardView(model))
	}

	// Ctrl+C in the composer cancels the note instead of quitting.
	boardUpdate(t, model, boardKey('n', 0))
	boardUpdate(t, model, boardText("ещё черновик"))
	cmd := boardUpdate(t, model, boardKey('c', tea.ModCtrl))
	if model.quitting || cmd != nil || model.composing {
		t.Fatalf("ctrl+c in composer: quitting=%t cmd=%v composing=%t", model.quitting, cmd, model.composing)
	}
	if model.editor.Len() != 0 {
		t.Fatalf("ctrl+c left text behind: %q", model.editor.Value())
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("cancelled drafts created a state file: %v", err)
	}

	// After cancel, q quits normally again.
	cmd = boardUpdate(t, model, boardKey('q', 0))
	if !model.quitting || !isQuitCommand(cmd) {
		t.Fatalf("q after cancel: quitting=%t cmd=%v", model.quitting, cmd)
	}
}

func TestModelComposerEmptyAndTooLong(t *testing.T) {
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	model := newBoardModel(t, statePath, &now)

	boardUpdate(t, model, boardKey('n', 0))
	boardUpdate(t, model, boardKey(tea.KeyEnter, 0))
	if !model.composing || !model.noticeErr {
		t.Fatalf("empty submit: composing=%t notice=%q err=%t", model.composing, model.notice, model.noticeErr)
	}
	if !strings.Contains(boardView(model), "заметка пустая") {
		t.Fatalf("empty-note notice missing:\n%s", boardView(model))
	}
	boardUpdate(t, model, boardKey(tea.KeyEscape, 0))

	// An oversize note is refused by the state layer; the composer keeps the
	// text so Dima can shorten it instead of losing the message.
	boardUpdate(t, model, boardKey('n', 0))
	tooLong := strings.Repeat("x", MaxNoteBytes+1)
	boardUpdate(t, model, boardText(tooLong))
	boardUpdate(t, model, boardKey(tea.KeyEnter, 0))
	if !model.composing {
		t.Fatal("oversize submit closed the composer")
	}
	if !strings.Contains(model.notice, "limit is") {
		t.Fatalf("oversize notice = %q", model.notice)
	}
	if model.editor.Value() != tooLong {
		t.Fatalf("oversize submit lost the draft (len=%d)", model.editor.Len())
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("failed submits created a state file: %v", err)
	}
	boardUpdate(t, model, boardKey(tea.KeyEscape, 0))
	if model.composing {
		t.Fatal("esc did not close the composer after the error")
	}
}

func TestModelComposerLoadErrorBecomesErrorScreen(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	seedState(t, statePath, now)
	model := newBoardModel(t, statePath, &now)

	// Corruption appears between the last successful load and the submit.
	if err := os.WriteFile(statePath, []byte("{"), 0o600); err != nil {
		t.Fatalf("corrupt state: %v", err)
	}
	boardUpdate(t, model, boardKey('n', 0))
	boardUpdate(t, model, boardText("не потеряется ли?"))
	boardUpdate(t, model, boardKey(tea.KeyEnter, 0))
	if model.composing {
		t.Fatal("composer stayed open after a load error")
	}
	if model.stateErr == "" || !strings.Contains(model.stateErr, "not valid JSON") {
		t.Fatalf("stateErr = %q", model.stateErr)
	}
	view := boardView(model)
	for _, want := range []string{"состояние: ошибка", "valid JSON", "unexpected EOF", "r повторить  ·  q выход"} {
		if !strings.Contains(view, want) {
			t.Fatalf("error screen missing %q:\n%s", want, view)
		}
	}
	outside, err := os.ReadFile(statePath)
	if err != nil || string(outside) != "{" {
		t.Fatalf("submit overwrote the corrupt state: %q err=%v", outside, err)
	}

	// The corrupt file is not corrupted further by r; once it is fixed, r
	// recovers the normal screen.
	if err := os.WriteFile(statePath, []byte(`{"schemaVersion":1,"brain":{"mode":"local","model":"qwen2.5-7b"}}`), 0o600); err != nil {
		t.Fatalf("fix state: %v", err)
	}
	boardUpdate(t, model, boardKey('r', 0))
	if model.stateErr != "" {
		t.Fatalf("r did not recover: %s", model.stateErr)
	}
	if !strings.Contains(boardView(model), "brain: local · qwen2.5-7b") {
		t.Fatalf("recovered view:\n%s", boardView(model))
	}
}

func TestModelPasteSanitizedAndNeverSubmits(t *testing.T) {
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	model := newBoardModel(t, statePath, &now)

	// A paste outside the composer is ignored.
	boardUpdate(t, model, tea.PasteMsg{Content: "ignored"})
	if model.editor.Len() != 0 || model.composing {
		t.Fatalf("paste outside composer was inserted: composing=%t value=%q", model.composing, model.editor.Value())
	}

	boardUpdate(t, model, boardKey('n', 0))
	boardUpdate(t, model, tea.PasteMsg{Content: "строка1\nстрока2\x1b[31m!\x1b[0m"})
	if model.composing == false {
		t.Fatal("paste closed the composer")
	}
	if got := model.editor.Value(); got != "строка1 строка2!" {
		t.Fatalf("pasted value = %q, want single-line sanitized text", got)
	}
	if !strings.Contains(boardView(model), "строка1 строка2!") {
		t.Fatalf("pasted text not painted:\n%s", boardView(model))
	}
	// Pasting never submits; Enter is still required.
	if state, exists, err := Load(statePath); err != nil || exists || len(state.Notes) != 0 {
		t.Fatalf("paste created state: exists=%t err=%v notes=%v", exists, err, state.Notes)
	}
	boardUpdate(t, model, boardKey(tea.KeyEnter, 0))
	state, exists, err := Load(statePath)
	if err != nil || !exists || len(state.Notes) != 1 {
		t.Fatalf("submit after paste: exists=%t err=%v notes=%v", exists, err, state.Notes)
	}
	if state.Notes[0].Text != "строка1 строка2!" {
		t.Fatalf("saved note = %q", state.Notes[0].Text)
	}
}

func TestModelAvailabilityExpiresOnTick(t *testing.T) {
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	state := Default()
	until := now.Add(3 * time.Minute) // 11:25 UTC
	if err := state.SetBusy(&until, "Работаю. Можешь писать", now); err != nil {
		t.Fatalf("set busy: %v", err)
	}
	if err := Save(statePath, state); err != nil {
		t.Fatalf("save: %v", err)
	}
	model := newBoardModel(t, statePath, &now)
	if !strings.Contains(boardView(model), "Занят до 11:25 — Работаю. Можешь писать") {
		t.Fatalf("busy view:\n%s", boardView(model))
	}

	// Two minutes later the wall clock alone changes nothing until the tick.
	now = modelClock().Add(2 * time.Minute)
	boardUpdate(t, model, tickMsg{at: now})
	if !strings.Contains(boardView(model), "Занят до 11:25") {
		t.Fatalf("still-busy view:\n%s", boardView(model))
	}
	// Past the deadline the same stored state renders free.
	now = modelClock().Add(4 * time.Minute)
	boardUpdate(t, model, tickMsg{at: now})
	view := boardView(model)
	if !strings.Contains(view, "\n Свободен\n") || strings.Contains(view, "Занят") {
		t.Fatalf("expired busy view:\n%s", view)
	}
	// The raw state still says busy; the renderer derives the effective state.
	state, _, err := Load(statePath)
	if err != nil || state.Availability.State != AvailabilityBusy {
		t.Fatalf("stored availability = %+v err=%v", state.Availability, err)
	}
}

func TestModelNoticeExpiresOnTick(t *testing.T) {
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	model := newBoardModel(t, statePath, &now)

	boardUpdate(t, model, boardKey('n', 0))
	boardUpdate(t, model, boardText("заметка"))
	boardUpdate(t, model, boardKey(tea.KeyEnter, 0))
	if !strings.Contains(boardView(model), "заметка добавлена: n-1") {
		t.Fatalf("save notice missing:\n%s", boardView(model))
	}

	// Five seconds later the notice is still shown; seven seconds later the
	// tick clears it and the hint line returns.
	now = modelClock().Add(5 * time.Second)
	boardUpdate(t, model, tickMsg{at: now})
	if !strings.Contains(boardView(model), "заметка добавлена: n-1") {
		t.Fatalf("notice expired too early:\n%s", boardView(model))
	}
	now = modelClock().Add(7 * time.Second)
	boardUpdate(t, model, tickMsg{at: now})
	view := boardView(model)
	if strings.Contains(view, "заметка добавлена") {
		t.Fatalf("notice did not expire:\n%s", view)
	}
	if !strings.Contains(view, "r обновить") || !strings.Contains(view, "q выход") {
		t.Fatalf("hints did not return:\n%s", view)
	}
}

func TestModelStateErrorScreenAndIgnoredKeys(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	if err := os.WriteFile(statePath, []byte("not json"), 0o600); err != nil {
		t.Fatalf("write corrupt state: %v", err)
	}
	model := newBoardModel(t, statePath, &now)
	view := boardView(model)
	for _, want := range []string{"состояние: ошибка", "valid JSON", "r повторить  ·  q выход"} {
		if !strings.Contains(view, want) {
			t.Fatalf("error screen missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, notesPaneTitle) || strings.Contains(view, minePaneTitle) {
		t.Fatalf("error screen painted panes:\n%s", view)
	}

	// Composer and reload shortcuts other than r are ignored in the error state.
	boardUpdate(t, model, boardKey('n', 0))
	boardUpdate(t, model, boardKey(tea.KeyEnter, 0))
	if model.composing {
		t.Fatal("n opened the composer on the error screen")
	}
	// q still quits.
	cmd := boardUpdate(t, model, boardKey('q', 0))
	if !model.quitting || !isQuitCommand(cmd) {
		t.Fatalf("q on error screen: quitting=%t cmd=%v", model.quitting, cmd)
	}
}

func TestModelTickRecoversFromStateError(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	if err := os.WriteFile(statePath, []byte("{"), 0o600); err != nil {
		t.Fatalf("write corrupt state: %v", err)
	}
	model := newBoardModel(t, statePath, &now)
	if !strings.Contains(boardView(model), "состояние: ошибка") {
		t.Fatalf("expected the error screen:\n%s", boardView(model))
	}
	if err := os.WriteFile(statePath, []byte(`{"schemaVersion":1,"brain":{"mode":"local","model":"qwen2.5-7b"}}`), 0o600); err != nil {
		t.Fatalf("fix state: %v", err)
	}
	cmd := boardUpdate(t, model, tickMsg{at: now})
	if cmd == nil {
		t.Fatal("tick did not schedule the next tick")
	}
	if model.stateErr != "" {
		t.Fatalf("tick did not recover: %s", model.stateErr)
	}
	view := boardView(model)
	if !strings.Contains(view, "brain: local · qwen2.5-7b") || strings.Contains(view, "состояние: ошибка") {
		t.Fatalf("tick did not return to the normal screen:\n%s", view)
	}
}

func TestModelViewChrome(t *testing.T) {
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	model := NewModel(Options{StatePath: statePath, Version: "0.18.0", Now: func() time.Time { return now }, Loc: time.UTC, RefreshInterval: time.Hour})
	model.Init()
	if view := model.View(); view.AltScreen != true || view.WindowTitle != "lin board" {
		t.Fatalf("program chrome = altScreen=%t title=%q", view.AltScreen, view.WindowTitle)
	}
	if !strings.Contains(boardView(model), "lin board — starting...") {
		t.Fatalf("pre-size view = %q", boardView(model))
	}
	model.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	view := model.View()
	if view.AltScreen != true || view.WindowTitle != "lin board" {
		t.Fatalf("ready chrome = altScreen=%t title=%q", view.AltScreen, view.WindowTitle)
	}
	if !strings.Contains(view.Content, "lin 0.18.0  ·  board") {
		t.Fatalf("ready view:\n%s", view.Content)
	}
}

// TestProgramComposerAndQuit runs the real bubbletea program (same model, event
// loop, and input parser) with a scripted input pipe: it opens the composer,
// types a note, submits it with Enter, waits for the state file to contain the
// note, then quits with q. No TTY, no network.
func TestProgramComposerAndQuit(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	inputReader, inputWriter := io.Pipe()
	t.Cleanup(func() { inputWriter.Close() })

	model := NewModel(Options{
		StatePath:       statePath,
		Version:         "0.18.0",
		RefreshInterval: 50 * time.Millisecond,
	})
	program := tea.NewProgram(model,
		tea.WithInput(inputReader),
		tea.WithOutput(io.Discard),
		tea.WithoutRenderer(),
		tea.WithWindowSize(100, 24),
	)
	finished := make(chan tea.Model, 1)
	runErrors := make(chan error, 1)
	go func() {
		final, runErr := program.Run()
		finished <- final
		runErrors <- runErr
	}()

	// Give the program a moment to start its input loop, then type into the
	// composer: n opens it, the text is inserted, Enter saves. The delays are
	// generous so a slow disk or a busy CI machine cannot race the input.
	time.Sleep(350 * time.Millisecond)
	if _, err := io.WriteString(inputWriter, "n"); err != nil {
		t.Fatalf("write n: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	if _, err := io.WriteString(inputWriter, "привет из TUI"); err != nil {
		t.Fatalf("write note: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	if _, err := io.WriteString(inputWriter, "\r"); err != nil {
		t.Fatalf("write enter: %v", err)
	}

	// Wait until the submit is durable before quitting (the tick may also
	// reload, which is harmless).
	deadline := time.Now().Add(10 * time.Second)
	for {
		state, exists, err := Load(statePath)
		if err == nil && exists && len(state.Notes) == 1 && state.Notes[0].Text == "привет из TUI" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("note was not saved by the program: exists=%t err=%v", exists, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := io.WriteString(inputWriter, "q"); err != nil {
		t.Fatalf("write q: %v", err)
	}

	var final tea.Model
	select {
	case final = <-finished:
	case <-time.After(15 * time.Second):
		t.Fatal("the board program did not exit after q")
	}
	if runErr := <-runErrors; runErr != nil {
		t.Fatalf("program run: %v", runErr)
	}
	frame := final.View().Content
	for _, want := range []string{"привет из TUI", "●", "Dima", "Окно для тебя · непрочитано: 1", "lin 0.18.0  ·  board"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("final frame missing %q:\n%s", want, frame)
		}
	}
	state, _, err := Load(statePath)
	if err != nil {
		t.Fatalf("load final state: %v", err)
	}
	if len(state.Notes) != 1 || state.Notes[0].From != DefaultNoteFrom || state.Notes[0].Read {
		t.Fatalf("final note = %+v", state.Notes)
	}
}

// newLiveBoardModel builds a ready 120x24 live board model with a fixed clock.
func newLiveBoardModel(t *testing.T, statePath, home, sessionID string, now *time.Time) *Model {
	t.Helper()
	model := NewModel(Options{
		StatePath:       statePath,
		Version:         "0.18.0",
		Live:            true,
		LiveHome:        home,
		LiveSessionID:   sessionID,
		Now:             func() time.Time { return *now },
		Loc:             time.UTC,
		RefreshInterval: time.Hour,
	})
	model.Init()
	model.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	return model
}

// runLiveCmd executes one asynchronous journal-read command synchronously in a
// unit test and applies its result to the model.
func runLiveCmd(t *testing.T, model *Model) {
	t.Helper()
	cmd := model.liveCmd()
	if cmd == nil {
		t.Fatal("live mode produced no live read command")
	}
	model.Update(cmd())
}

// seedLiveState writes a state file with notes/task only, so the live route and
// context are derived rather than overridden.
func seedLiveState(t *testing.T, path string, now time.Time) {
	t.Helper()
	state := Default()
	if _, err := state.AddNote("Проверь live-режим", "Dima", now); err != nil {
		t.Fatalf("seed note: %v", err)
	}
	if err := state.SetTask("M20 live board", now); err != nil {
		t.Fatalf("seed task: %v", err)
	}
	if err := Save(path, state); err != nil {
		t.Fatalf("seed live state: %v", err)
	}
}

func TestModelLiveShowsJournalFactsAndPollsOnTick(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	now := liveTestNow()
	home := t.TempDir()
	statePath := filepath.Join(home, StateFileName)
	seedLiveState(t, statePath, now)
	writeLiveZstd(t, home, liveTestProject, liveTestSession, liveTestHeader(liveTestSession), liveRichEvents())

	model := newLiveBoardModel(t, statePath, home, "", &now)
	// Init starts the first asynchronous read; execute it synchronously.
	runLiveCmd(t, model)
	view := boardView(model)
	for _, want := range []string{
		"lin 0.18.0  ·  board  ·  live",
		"brain: remote · deepseek-official/deepseek-flash · balance: unknown",
		"Проверь live-режим",
		"Сейчас: M20 live board",
		"Маршрут: remote · deepseek-official/deepseek-flash",
		"Контекст: working · 43% · 21k/49k",
		"Сессия: M20 live board",
		"Активность: 11:21 · 1 мин назад",
		"Статус: working · turn 2 · step 3 · tool read",
		"Компакция: compacted · 1 · 11:15",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("live model view missing %q:\n%s", want, view)
		}
	}
	if model.liveErr != "" {
		t.Fatalf("unexpected live error: %s", model.liveErr)
	}

	// Append a completed turn by replacing the journal with a newer mtime; the
	// periodic tick schedules a read and the next frame reflects the new state.
	events := append(liveRichEvents(), liveTestEvent(12, "turn/end", 11, 21, 30, `{"turn":2,"reason":{"kind":"completed"}}`))
	path := writeLiveZstdFile(t, filepath.Join(home, "sessions", liveTestProject, liveTestSession), liveTestHeader(liveTestSession), events)
	newer := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, newer, newer); err != nil {
		t.Fatalf("touch journal: %v", err)
	}
	now = now.Add(time.Second) // 11:22:01
	cmd := boardUpdate(t, model, tickMsg{at: now})
	if cmd == nil {
		t.Fatal("tick did not schedule the next tick/read")
	}
	runLiveCmd(t, model)
	view = boardView(model)
	for _, want := range []string{
		"Статус: idle · turn 2",
		"Активность: 11:21 · только что",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("live model after tick missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "tool read") {
		t.Fatalf("completed turn still painted the old step/tool status:\n%s", view)
	}

	// r reloads state and schedules a live read in live mode.
	if cmd := boardUpdate(t, model, boardKey('r', 0)); cmd == nil {
		t.Fatal("r in live mode did not schedule a live read")
	}
}

func TestModelLiveKeepsLastGoodOnErrorAndRecovers(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	now := liveTestNow()
	home := t.TempDir()
	statePath := filepath.Join(home, StateFileName)
	seedLiveState(t, statePath, now)
	path := writeLiveZstd(t, home, liveTestProject, liveTestSession, liveTestHeader(liveTestSession), liveRichEvents())
	model := newLiveBoardModel(t, statePath, home, "", &now)
	runLiveCmd(t, model)
	if !strings.Contains(boardView(model), "Сессия: M20 live board") {
		t.Fatalf("initial live view:\n%s", boardView(model))
	}

	// Corrupt the journal with a newer mtime: the last good frame stays painted
	// and the error is shown; no panic and no state/Journal write.
	if err := os.WriteFile(path, []byte("not a zstd journal"), 0o644); err != nil {
		t.Fatalf("corrupt journal: %v", err)
	}
	corruptTime := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, corruptTime, corruptTime); err != nil {
		t.Fatalf("touch corrupt: %v", err)
	}
	model.refreshLive(now.Add(2 * time.Second))
	if model.liveErr == "" || !strings.Contains(model.liveErr, "not a Zstandard journal") {
		t.Fatalf("liveErr = %q", model.liveErr)
	}
	view := boardView(model)
	for _, want := range []string{
		"Сессия: M20 live board",
		"Статус: working · turn 2 · step 3 · tool read",
		"Live: ошибка — live journal",
		"not a Zstandard journal",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("error view missing %q:\n%s", want, view)
		}
	}

	// Repairing the journal (newer mtime) clears the error on the next tick.
	fixed := writeLiveZstdFile(t, filepath.Dir(path), liveTestHeader(liveTestSession), []string{
		liveTestEvent(0, "session/title", 11, 21, 40, `{"title":"recovered live board"}`),
	})
	fixedTime := time.Now().Add(4 * time.Second)
	if err := os.Chtimes(fixed, fixedTime, fixedTime); err != nil {
		t.Fatalf("touch fixed: %v", err)
	}
	model.refreshLive(now.Add(3 * time.Second))
	if model.liveErr != "" {
		t.Fatalf("recovered liveErr = %q", model.liveErr)
	}
	view = boardView(model)
	if !strings.Contains(view, "Сессия: recovered live board") || strings.Contains(view, "Live: ошибка") {
		t.Fatalf("recovered view:\n%s", view)
	}
}

func TestModelLiveTornTailAndMissingSession(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	now := liveTestNow()
	home := t.TempDir()
	statePath := filepath.Join(home, StateFileName)
	seedLiveState(t, statePath, now)

	// A home with no session yet: live mode paints dashes and the reason, and
	// the state panes still work.
	model := newLiveBoardModel(t, statePath, home, "", &now)
	runLiveCmd(t, model)
	view := boardView(model)
	for _, want := range []string{
		"lin 0.18.0  ·  board  ·  live",
		"Сессия: —",
		"Активность: —",
		"Статус: unknown",
		"Компакция: unknown",
		"Live: no session journal found under",
		"Проверь live-режим",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing-session view missing %q:\n%s", want, view)
		}
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("state seed disappeared: %v", err)
	}

	// A journal appears; the next read finds it.
	directory := filepath.Join(home, "sessions", liveTestProject, liveTestSession)
	base, err := testfixture.ZstdJournal(testfixture.RawRecord(liveTestHeader(liveTestSession)), liveRichEvents(), 2, 2)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	frame, err := testfixture.EncodeFrame([]byte(testfixture.EventLine(12, "turn/end", liveTestTime(11, 21, 30), `{"turn":2,"reason":{"kind":"completed"}}`) + "\n"))
	if err != nil {
		t.Fatalf("encode torn frame: %v", err)
	}
	tornPath := testfixture.WriteFile(t, directory, journal.LogFilename, append(append([]byte(nil), base...), frame[:len(frame)/2]...))
	model.refreshLive(now.Add(time.Second))
	view = boardView(model)
	for _, want := range []string{
		"Сессия: M20 live board",
		"Активность: 11:21 · 1 мин назад · torn",
		"Статус: working · turn 2 · step 3 · tool read",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("torn view missing %q:\n%s", want, view)
		}
	}
	if _, err := os.Stat(tornPath); err != nil {
		t.Fatalf("stat torn journal: %v", err)
	}
}

func TestModelLiveRotationAndStaleResultOrdering(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	now := liveTestNow()
	home := t.TempDir()
	statePath := filepath.Join(home, StateFileName)
	seedLiveState(t, statePath, now)
	writeLiveZstd(t, home, liveTestProject, "session-old", liveTestHeader("session-old"), []string{
		liveTestEvent(0, "session/title", 10, 1, 0, `{"title":"old session"}`),
	})
	model := newLiveBoardModel(t, statePath, home, "", &now)
	runLiveCmd(t, model)
	if !strings.Contains(boardView(model), "Сессия: old session") {
		t.Fatalf("initial view:\n%s", boardView(model))
	}

	// A new session with a newer mtime becomes the latest target (rotation).
	newerPath := writeLiveZstd(t, home, liveTestProject, "session-new", liveTestHeader("session-new"), []string{
		liveTestEvent(0, "session/title", 10, 2, 0, `{"title":"new session"}`),
	})
	newer := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(newerPath, newer, newer); err != nil {
		t.Fatalf("touch new session: %v", err)
	}
	model.refreshLive(now.Add(time.Second))
	if !strings.Contains(boardView(model), "Сессия: new session") {
		t.Fatalf("rotated view:\n%s", boardView(model))
	}

	// Out-of-order async results: an older sequence must not overwrite a newer one.
	oldSnap := model.live
	newSnap := &LiveSnapshot{Found: true, SessionID: "session-newer", Title: "newer async", Status: "idle", Compaction: LiveCompaction{Phase: "ok"}}
	model.Update(liveResultMsg{seq: model.liveSeq + 2, snap: newSnap})
	model.Update(liveResultMsg{seq: model.liveSeq + 1, snap: oldSnap})
	if model.live != newSnap || !strings.Contains(boardView(model), "Сессия: newer async") {
		t.Fatalf("stale live result overwrote a newer one:\n%s", boardView(model))
	}
}

func TestModelLiveComposerStillWritesStateOnly(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	now := liveTestNow()
	home := t.TempDir()
	statePath := filepath.Join(home, StateFileName)
	writeLiveZstd(t, home, liveTestProject, liveTestSession, liveTestHeader(liveTestSession), liveRichEvents())
	model := newLiveBoardModel(t, statePath, home, "", &now)
	runLiveCmd(t, model)

	// No state file existed before the note; live observation created none.
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("live read created a state file: %v", err)
	}
	boardUpdate(t, model, boardKey('n', 0))
	boardUpdate(t, model, boardText("заметка в live"))
	boardUpdate(t, model, boardKey(tea.KeyEnter, 0))
	if model.stateErr != "" {
		t.Fatalf("composer state error: %s", model.stateErr)
	}
	state, exists, err := Load(statePath)
	if err != nil || !exists || len(state.Notes) != 1 || state.Notes[0].Text != "заметка в live" {
		t.Fatalf("note not saved: exists=%t err=%v state=%+v", exists, err, state)
	}
	view := boardView(model)
	for _, want := range []string{"заметка в live", "Сессия: M20 live board", "Статус: working · turn 2 · step 3 · tool read"} {
		if !strings.Contains(view, want) {
			t.Fatalf("live composer view missing %q:\n%s", want, view)
		}
	}
}

// TestProgramLiveRefreshAndQuit runs the real bubbletea program in live mode:
// the initial asynchronous journal read must reach the frame before q quits.
// No TTY, no network, temp home only.
func TestProgramLiveRefreshAndQuit(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	now := liveTestNow()
	home := t.TempDir()
	statePath := filepath.Join(home, StateFileName)
	seedLiveState(t, statePath, now)
	writeLiveZstd(t, home, liveTestProject, liveTestSession, liveTestHeader(liveTestSession), liveRichEvents())
	inputReader, inputWriter := io.Pipe()
	t.Cleanup(func() { inputWriter.Close() })

	model := NewModel(Options{
		StatePath:       statePath,
		Version:         "0.18.0",
		Live:            true,
		LiveHome:        home,
		RefreshInterval: 50 * time.Millisecond,
	})
	program := tea.NewProgram(model,
		tea.WithInput(inputReader),
		tea.WithOutput(io.Discard),
		tea.WithoutRenderer(),
		tea.WithWindowSize(120, 24),
	)
	finished := make(chan tea.Model, 1)
	runErrors := make(chan error, 1)
	go func() {
		final, runErr := program.Run()
		finished <- final
		runErrors <- runErr
	}()

	// Let the program start and complete the first async live read, then quit.
	time.Sleep(600 * time.Millisecond)
	if _, err := io.WriteString(inputWriter, "q"); err != nil {
		t.Fatalf("write q: %v", err)
	}
	var final tea.Model
	select {
	case final = <-finished:
	case <-time.After(15 * time.Second):
		t.Fatal("the live board program did not exit after q")
	}
	if runErr := <-runErrors; runErr != nil {
		t.Fatalf("program run: %v", runErr)
	}
	frame := final.View().Content
	for _, want := range []string{
		"lin 0.18.0  ·  board  ·  live",
		"Проверь live-режим",
		"Сессия: M20 live board",
		"Статус: working · turn 2 · step 3 · tool read",
		"Компакция: compacted · 1 ·",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("live program final frame missing %q:\n%s", want, frame)
		}
	}
}

func TestModelSelfIndicatorAndReload(t *testing.T) {
	now := modelClock()
	statePath := filepath.Join(t.TempDir(), "board-state.json")
	state := seedState(t, statePath, now)
	state.Self = &SelfState{
		Report: &SelfReport{
			Clarity: SelfClarityStrained,
			Health:  SelfHealthDegraded,
			Mood:    SelfMoodTired,
			Issue:   "lost a fact",
			At:      "2026-12-15T09:00:00Z",
			Source:  SelfSourceSelf,
		},
		Auto: &SelfAuto{
			Clarity: SelfClarityStrained,
			Load:    selfIntPtr(62),
			Health:  SelfHealthOK,
			At:      "2026-12-15T11:15:00Z",
			Source:  SelfSourceAuto,
		},
	}
	if err := Save(statePath, state); err != nil {
		t.Fatalf("seed self state: %v", err)
	}
	model := newBoardModel(t, statePath, &now)
	view := boardView(model)
	for _, want := range []string{
		"Лин: ясность ●●○○",
		"нагрузка 62%",
		"самочувствие degraded",
		"настроение tired",
		"самоотчёт 2 ч назад (устарел) + авто 7 мин назад",
		"! lost a fact",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("initial self view missing %q:\n%s", want, view)
		}
	}

	// A CLI update to the state file appears on the next tick: a fresh full
	// report overrides the auto suggestion and clears the issue.
	fresh := *state
	fresh.Self = nil
	if err := fresh.SetSelfReport(SelfReport{Clarity: SelfClarityClear, Load: selfIntPtr(10), Health: SelfHealthOK, Mood: SelfMoodCalm}, now); err != nil {
		t.Fatalf("set fresh report: %v", err)
	}
	if err := Save(statePath, &fresh); err != nil {
		t.Fatalf("save fresh state: %v", err)
	}
	boardUpdate(t, model, tickMsg{at: now})
	view = boardView(model)
	for _, want := range []string{
		"Лин: ясность ●●●●",
		"нагрузка 10%",
		"самочувствие ok",
		"настроение calm",
		"самоотчёт только что",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("reloaded self view missing %q:\n%s", want, view)
		}
	}
	for _, gone := range []string{"! lost a fact", "устарел"} {
		if strings.Contains(view, gone) {
			t.Fatalf("reloaded self view still shows %q:\n%s", gone, view)
		}
	}
}
