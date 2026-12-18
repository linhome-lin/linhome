package board

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/tui"
)

// renderFixtureState is the fixed side-by-side golden fixture: a rented brain
// with a known balance, a busy line with a note, one unread and one read note,
// a current task, context pressure, and two worklog entries.
func renderFixtureState() *State {
	percent := 34
	return &State{
		SchemaVersion: SchemaVersion,
		UpdatedAt:     "2026-12-15T11:20:00Z",
		Brain: Brain{
			Mode:     ModeRemote,
			Provider: "deepseek",
			Model:    "deepseek-flash",
			Balance:  &Balance{Remaining: 12.5, Currency: "USD"},
		},
		Availability: Availability{
			State: AvailabilityBusy,
			Until: "2026-12-15T14:30:00Z",
			Note:  "Работаю. Можешь писать",
		},
		Notes: []Note{
			{ID: "n-1", From: "Dima", Text: "Сделай board.", CreatedAt: "2026-12-15T10:05:00Z", Read: true},
			{ID: "n-2", From: "Dima", Text: "Не забудь про тесты.", CreatedAt: "2026-12-15T11:20:00Z", Read: false},
		},
		Task: "M19 board: минимальный интерфейс",
		Worklog: []WorklogEntry{
			{At: "2026-12-15T10:50:00Z", Text: "Прочитал M7-TUI и M18-WORKER"},
			{At: "2026-12-15T11:20:00Z", Text: "Пишу internal/board"},
		},
		Context: Context{Phase: "working", Percent: &percent, Note: "12k/32k", UpdatedAt: "2026-12-15T11:21:00Z"},
	}
}

// renderFixture is the fixed clock/location/size shared by the golden renders
// (UTC keeps the expected timestamps independent of the test host's timezone).
func renderFixture() RenderOptions {
	return RenderOptions{
		Version:     "0.18.0",
		StatePath:   filepath.Join("home", "board-state.json"),
		State:       renderFixtureState(),
		StateExists: true,
		Now:         time.Date(2026, 12, 15, 11, 22, 0, 0, time.UTC),
		Loc:         time.UTC,
		Width:       100,
		Height:      24,
		NoColor:     true,
	}
}

// localFixture is a local (non-rented) brain with a free line, one unread note,
// a task, and context pressure; no balance is present.
func localFixture() RenderOptions {
	percent := 12
	options := renderFixture()
	options.Width = 80
	options.Height = 18
	options.State = &State{
		SchemaVersion: SchemaVersion,
		Brain:         Brain{Mode: ModeLocal, Provider: "local", Model: "qwen2.5-7b"},
		Availability:  Availability{State: AvailabilityFree},
		Notes:         []Note{{ID: "n-1", From: "Dima", Text: "Как дела?", CreatedAt: "2026-12-15T10:05:00Z"}},
		Task:          "local chat",
		Context:       Context{Phase: "ok", Percent: &percent, Note: "4k/8k"},
	}
	return options
}

// goldenRender compares one render against testdata/<name> (plus a trailing
// newline in the file). Run `UPDATE_GOLDENS=1 go test ./internal/board -run
// TestRenderGolden` after an intentional layout change and review the diff.
func goldenRender(t *testing.T, name string, options RenderOptions) string {
	t.Helper()
	got := Render(options)
	path := filepath.Join("testdata", name)
	if os.Getenv("UPDATE_GOLDENS") == "1" {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatalf("create testdata: %v", err)
		}
		if err := os.WriteFile(path, []byte(got+"\n"), 0o644); err != nil {
			t.Fatalf("write golden %s: %v", path, err)
		}
	}
	wantBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (run with UPDATE_GOLDENS=1 to create it)", path, err)
	}
	want := strings.TrimSuffix(string(wantBytes), "\n")
	if got != want {
		t.Fatalf("render mismatch for %s\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
	return got
}

// assertFrameShape checks the invariants every frame must hold at any size.
func assertFrameShape(t *testing.T, rendered string, width, height int) []string {
	t.Helper()
	lines := strings.Split(rendered, "\n")
	if len(lines) != height {
		t.Fatalf("frame has %d lines, want %d:\n%s", len(lines), height, rendered)
	}
	for index, line := range lines {
		if got := tui.DisplayWidth(line); got > width {
			t.Fatalf("line %d is %d cells wide (limit %d): %q", index, got, width, line)
		}
	}
	return lines
}

func TestRenderGoldenSideBySide(t *testing.T) {
	options := renderFixture()
	rendered := goldenRender(t, "side_by_side_100x24.txt", options)
	lines := assertFrameShape(t, rendered, 100, 24)
	// The two panes share the row: both titles on the same border line.
	both := -1
	for index, line := range lines {
		if strings.Contains(line, notesPaneTitle) && strings.Contains(line, minePaneTitle) {
			both = index
			break
		}
	}
	if both < 0 {
		t.Fatalf("side-by-side golden does not put both pane titles on one line:\n%s", rendered)
	}
	for _, want := range []string{
		"lin 0.18.0  ·  board",
		"brain: remote · deepseek/deepseek-flash · balance: 12.50 USD",
		"Занят до 14:30 — Работаю. Можешь писать",
		"Окно для тебя · непрочитано: 1",
		"Окно для меня",
		"● 11:20  Dima",
		"Не забудь про тесты.",
		"○ 10:05  Dima",
		"Сделай board.",
		"Сейчас: M19 board: минимальный интерфейс",
		"Маршрут: remote · deepseek/deepseek-flash",
		"Контекст: working · 34% · 12k/32k",
		"Журнал работы:",
		"11:20  Пишу internal/board",
		"10:50  Прочитал M7-TUI и M18-WORKER",
		"state: board-state.json  ·  r обновить  ·  n/enter заметка  ·  q выход",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("side-by-side golden missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "\x1b") {
		t.Fatalf("plain golden contains an escape byte")
	}
}

func TestRenderGoldenStacked(t *testing.T) {
	options := renderFixture()
	options.Width = 60
	rendered := goldenRender(t, "stacked_60x24.txt", options)
	lines := assertFrameShape(t, rendered, 60, 24)
	noteRow, mineRow := -1, -1
	for index, line := range lines {
		if strings.Contains(line, notesPaneTitle) {
			if noteRow >= 0 {
				t.Fatalf("note pane title appears twice:\n%s", rendered)
			}
			noteRow = index
		}
		if strings.Contains(line, minePaneTitle) {
			if mineRow >= 0 {
				t.Fatalf("mine pane title appears twice:\n%s", rendered)
			}
			mineRow = index
		}
	}
	if noteRow < 0 || mineRow < 0 || noteRow >= mineRow {
		t.Fatalf("narrow layout rows: notes=%d mine=%d; want notes above mine:\n%s", noteRow, mineRow, rendered)
	}
	for _, want := range []string{
		" brain: remote · deepseek/deepseek-flash\n  balance: 12.50 USD\n",
		"Занят до 14:30 — Работаю. Можешь писать",
		"● 11:20  Dima",
		"Сейчас: M19 board: минимальный интерфейс",
		"Журнал работы:",
		" r обновить  ·  n заметка  ·  q выход",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("stacked golden missing %q:\n%s", want, rendered)
		}
	}
}

func TestRenderGoldenLocalFree(t *testing.T) {
	rendered := goldenRender(t, "local_free_80x18.txt", localFixture())
	assertFrameShape(t, rendered, 80, 18)
	for _, want := range []string{
		"brain: local · qwen2.5-7b",
		"Свободен",
		"Маршрут: local · qwen2.5-7b",
		"Журнал работы: пока пусто",
		"● 10:05  Dima",
		"Окно для тебя · непрочитано: 1",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("local golden missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "balance") {
		t.Fatalf("local golden mentions a balance:\n%s", rendered)
	}
}

func TestRenderGoldenMissingState(t *testing.T) {
	options := renderFixture()
	options.State = nil
	options.StateExists = false
	options.Height = 20
	rendered := goldenRender(t, "missing_100x20.txt", options)
	assertFrameShape(t, rendered, 100, 20)
	for _, want := range []string{
		"brain: unknown",
		"Свободен",
		"пока пусто",
		"Сейчас: —",
		"Маршрут: unknown",
		"Контекст: —",
		"Журнал работы: пока пусто",
		"state: board-state.json (не создан)",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("missing-state golden missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "balance") {
		t.Fatalf("unknown brain golden mentions a balance:\n%s", rendered)
	}
}

func TestRenderGoldenErrorScreen(t *testing.T) {
	options := renderFixture()
	options.State = nil
	options.StateErr = "state file is not valid JSON: unexpected end of JSON input"
	options.Width = 80
	options.Height = 14
	rendered := goldenRender(t, "error_80x14.txt", options)
	assertFrameShape(t, rendered, 80, 14)
	for _, want := range []string{
		"состояние: ошибка",
		"state file is not valid JSON: unexpected end of JSON input",
		"r повторить  ·  q выход",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("error golden missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "Окно для тебя") || strings.Contains(rendered, "Окно для меня") {
		t.Fatalf("error screen painted panes:\n%s", rendered)
	}
}

func TestRenderGoldenComposer(t *testing.T) {
	options := renderFixture()
	options.Composer = true
	options.ComposerValue = "Проверь сборку"
	options.ComposerCursor = len([]rune(options.ComposerValue))
	rendered := goldenRender(t, "composer_100x24.txt", options)
	assertFrameShape(t, rendered, 100, 24)
	for _, want := range []string{
		"заметка > Проверь сборку▌",
		"enter сохранить  ·  esc отмена",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("composer golden missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "r обновить") {
		t.Fatalf("composer golden still shows the normal hint line:\n%s", rendered)
	}
}

func TestRenderNarrowStacksBothPanes(t *testing.T) {
	// 79 columns is the last stacked width; 80 is the first side-by-side one.
	narrow := renderFixture()
	narrow.Width = 79
	narrow.Height = 20
	narrow.State = &State{SchemaVersion: 1, Brain: Brain{Mode: ModeLocal}, Availability: Availability{State: AvailabilityFree}}
	narrowLines := assertFrameShape(t, Render(narrow), 79, 20)
	narrowTogether := false
	for _, line := range narrowLines {
		if strings.Contains(line, notesPaneTitle) && strings.Contains(line, minePaneTitle) {
			narrowTogether = true
		}
	}
	if narrowTogether {
		t.Fatal("width 79 rendered both pane titles on one line")
	}
	wide := narrow
	wide.Width = 80
	wideLines := assertFrameShape(t, Render(wide), 80, 20)
	wideTogether := false
	for _, line := range wideLines {
		if strings.Contains(line, notesPaneTitle) && strings.Contains(line, minePaneTitle) {
			wideTogether = true
		}
	}
	if !wideTogether {
		t.Fatal("width 80 did not render both pane titles on one line")
	}
}

func TestRenderLocalBrainNeverShowsBalance(t *testing.T) {
	state := &State{
		SchemaVersion: 1,
		Brain:         Brain{Mode: ModeLocal, Provider: "local", Model: "qwen2.5-7b", Balance: &Balance{Remaining: 99, Currency: "USD"}},
		Availability:  Availability{State: AvailabilityFree},
	}
	options := renderFixture()
	options.State = state
	options.Width = 80
	options.Height = 18
	rendered := Render(options)
	for _, want := range []string{"brain: local · qwen2.5-7b", "Маршрут: local · qwen2.5-7b", "Свободен"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("local render missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "balance") || strings.Contains(rendered, "99") {
		t.Fatalf("local render leaked a balance:\n%s", rendered)
	}
}

func TestRenderRemoteBalanceUnknownAndZero(t *testing.T) {
	options := renderFixture()
	options.Width = 100
	options.State = &State{SchemaVersion: 1, Brain: Brain{Mode: ModeRemote, Provider: "deepseek", Model: "deepseek-flash"}, Availability: Availability{State: AvailabilityFree}}
	rendered := Render(options)
	if !strings.Contains(rendered, "brain: remote · deepseek/deepseek-flash · balance: unknown") {
		t.Fatalf("remote without balance did not show unknown:\n%s", rendered)
	}
	options.State = &State{SchemaVersion: 1, Brain: Brain{Mode: ModeRemote, Provider: "deepseek", Model: "deepseek-flash", Balance: &Balance{Remaining: 0, Currency: "USD"}}, Availability: Availability{State: AvailabilityFree}}
	rendered = Render(options)
	if !strings.Contains(rendered, "brain: remote · deepseek/deepseek-flash · balance: 0.00 USD") {
		t.Fatalf("remote zero balance did not show 0.00 USD:\n%s", rendered)
	}
}

func TestRenderAvailabilityStates(t *testing.T) {
	options := renderFixture()
	options.Width = 100
	options.Height = 18

	expired := *options.State
	expired.Availability = Availability{State: AvailabilityBusy, Until: "2026-12-15T07:00:00Z", Note: "already done"}
	options.State = &expired
	rendered := Render(options)
	if !strings.Contains(rendered, "\n Свободен\n") || strings.Contains(rendered, "Занят") {
		t.Fatalf("expired busy did not render free:\n%s", rendered)
	}

	indefinite := *options.State
	indefinite.Availability = Availability{State: AvailabilityBusy, Note: "Работаю. Можешь писать"}
	options.State = &indefinite
	rendered = Render(options)
	if !strings.Contains(rendered, "\n Занят — Работаю. Можешь писать\n") {
		t.Fatalf("busy without until did not render:\n%s", rendered)
	}
}

func TestRenderNotesNewestFirstAndUnreadMarkers(t *testing.T) {
	options := renderFixture()
	options.Width = 100
	options.State = &State{
		SchemaVersion: 1,
		Notes: []Note{
			{ID: "n-1", From: "Dima", Text: "старое прочитанное", CreatedAt: "2026-12-15T10:05:00Z", Read: true},
			{ID: "n-2", From: "Dima", Text: "новое непрочитанное", CreatedAt: "2026-12-15T11:20:00Z", Read: false},
			{ID: "n-3", From: "Dima", Text: "самое новое прочитанное", CreatedAt: "2026-12-15T11:21:00Z", Read: true},
		},
	}
	rendered := Render(options)
	newest := strings.Index(rendered, "самое новое прочитанное")
	newer := strings.Index(rendered, "новое непрочитанное")
	oldest := strings.Index(rendered, "старое прочитанное")
	if newest < 0 || newer < 0 || oldest < 0 || !(newest < newer && newer < oldest) {
		t.Fatalf("notes not newest-first (newest=%d newer=%d oldest=%d):\n%s", newest, newer, oldest, rendered)
	}
	if strings.Count(rendered, "●") != 1 || strings.Count(rendered, "○") != 2 {
		t.Fatalf("unread/read markers = ●x%d ○x%d:\n%s", strings.Count(rendered, "●"), strings.Count(rendered, "○"), rendered)
	}
	if !strings.Contains(rendered, "Окно для тебя · непрочитано: 1") {
		t.Fatalf("unread count not in the pane title:\n%s", rendered)
	}

	// All read: unread marker and count disappear.
	for index := range options.State.Notes {
		options.State.Notes[index].Read = true
	}
	rendered = Render(options)
	if strings.Contains(rendered, "●") || strings.Contains(rendered, "непрочитано") {
		t.Fatalf("all-read render still shows unread markers:\n%s", rendered)
	}
	if !strings.Contains(rendered, "Окно для тебя ─") {
		t.Fatalf("all-read title missing:\n%s", rendered)
	}
}

func TestRenderSanitizesUntrustedStateText(t *testing.T) {
	options := renderFixture()
	options.Width = 100
	options.State = &State{
		SchemaVersion: 1,
		Brain:         Brain{Mode: ModeRemote, Provider: "deep\x1b[31mseek", Model: "m\x1b]52;c;c2VjcmV0\x07odel", Balance: &Balance{Remaining: 3, Currency: "USD"}},
		Availability:  Availability{State: AvailabilityBusy, Note: "start\x1b]52;c;ZGF0YQ==\x07end"},
		Notes:         []Note{{ID: "n-1", From: "Di\x1b[31mma", Text: "\x1b[31mred\x1b[0m text\u202eevil", CreatedAt: "2026-12-15T10:05:00Z"}},
		Task:          "task\x1b[2J clear",
		Worklog:       []WorklogEntry{{At: "2026-12-15T11:20:00Z", Text: "log\x1b]8;;https://evil.example\x1b\\click\x1b]8;;\x1b\\"}},
		Context:       Context{Phase: "wo\x1b[31mrking"},
	}
	rendered := Render(options)
	if strings.ContainsRune(rendered, 0x1b) {
		t.Fatalf("render contains an ESC byte:\n%q", rendered)
	}
	for _, payload := range []string{"ZGF0YQ", "c2VjcmV0", "evil.example", "\u202e", "https://"} {
		if strings.Contains(rendered, payload) {
			t.Fatalf("render leaked escaped payload %q:\n%q", payload, rendered)
		}
	}
	for _, want := range []string{"red text", "startend", "deepseek", "model", "task clear", "logclick", "working"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("sanitized render lost %q:\n%s", want, rendered)
		}
	}
}

func TestRenderTruncatesNotesAndWorklog(t *testing.T) {
	options := renderFixture()
	options.Width = 100
	options.Height = 14
	options.State = &State{
		SchemaVersion: 1,
		Brain:         Brain{Mode: ModeRemote, Provider: "deepseek", Model: "deepseek-flash"},
		Availability:  Availability{State: AvailabilityFree},
		Notes: []Note{
			{ID: "n-1", From: "Dima", Text: "note one", CreatedAt: "2026-12-15T10:01:00Z"},
			{ID: "n-2", From: "Dima", Text: "note two", CreatedAt: "2026-12-15T10:02:00Z"},
			{ID: "n-3", From: "Dima", Text: "note three", CreatedAt: "2026-12-15T10:03:00Z"},
			{ID: "n-4", From: "Dima", Text: "note four", CreatedAt: "2026-12-15T10:04:00Z"},
			{ID: "n-5", From: "Dima", Text: "note five", CreatedAt: "2026-12-15T10:05:00Z"},
			{ID: "n-6", From: "Dima", Text: "note six", CreatedAt: "2026-12-15T10:06:00Z"},
		},
		Task: "short task",
		Worklog: []WorklogEntry{
			{At: "2026-12-15T10:01:00Z", Text: "first worklog entry"},
			{At: "2026-12-15T10:02:00Z", Text: "second worklog entry"},
			{At: "2026-12-15T10:03:00Z", Text: "third worklog entry"},
			{At: "2026-12-15T10:04:00Z", Text: "fourth worklog entry"},
			{At: "2026-12-15T10:05:00Z", Text: "fifth worklog entry"},
			{At: "2026-12-15T10:06:00Z", Text: "sixth worklog entry"},
		},
	}
	rendered := Render(options)
	assertFrameShape(t, rendered, 100, 14)
	// Notes: 6 content rows fit two whole 2-line notes, the header of the third,
	// and a marker for the rest (the M22 self line takes one header row).
	for _, want := range []string{"note six", "note five", "● 10:04  Dima", "… ещё: 3"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("note truncation missing %q:\n%s", want, rendered)
		}
	}
	for _, hidden := range []string{"note four", "note three", "note two", "note one"} {
		if strings.Contains(rendered, hidden) {
			t.Fatalf("truncated note %q is still painted:\n%s", hidden, rendered)
		}
	}
	// Mine pane: 6 content rows; task/route/context/worklog header + one entry
	// fit, the rest is cut with a "…" line.
	if !strings.Contains(rendered, "│ …") {
		t.Fatalf("mine pane truncation marker missing:\n%s", rendered)
	}
	if strings.Contains(rendered, "first worklog entry") {
		t.Fatalf("oldest worklog entry should be cut:\n%s", rendered)
	}
}

func TestRenderFitBlocksCutsAnOversizeFirstNote(t *testing.T) {
	options := renderFixture()
	options.Width = 100
	options.Height = 14
	options.State = &State{
		SchemaVersion: 1,
		Availability:  Availability{State: AvailabilityFree},
		Notes:         []Note{{ID: "n-1", From: "Dima", Text: strings.Repeat("long note line ", 20), CreatedAt: "2026-12-15T10:01:00Z"}},
	}
	rendered := Render(options)
	assertFrameShape(t, rendered, 100, 14)
	if !strings.Contains(rendered, "│ …") {
		t.Fatalf("oversize first note was not cut with a marker:\n%s", rendered)
	}
}

func TestRenderComposerWindowAndCursor(t *testing.T) {
	width := 40
	// The cursor stays visible and the line never exceeds the width.
	value := strings.Repeat("очень длинная заметка ", 8)
	line := composerLine(value, len([]rune(value)), width, boardStyles{})
	if got := tui.DisplayWidth(line); got > width {
		t.Fatalf("composer line width = %d, limit %d: %q", got, width, line)
	}
	if !strings.Contains(line, composerCursorGlyph) {
		t.Fatalf("composer line has no cursor: %q", line)
	}
	if !strings.HasPrefix(line, composerPrompt) {
		t.Fatalf("composer line lost the prompt: %q", line)
	}
	if !strings.HasSuffix(line, composerCursorGlyph) {
		t.Fatalf("composer cursor not at the end: %q", line)
	}
	// Cursor in the middle splits the text around the block cursor.
	middle := composerLine("abc", 1, width, boardStyles{})
	if middle != "заметка > a▌bc" {
		t.Fatalf("middle cursor = %q", middle)
	}
	empty := composerLine("", 0, width, boardStyles{})
	if empty != "заметка > ▌" {
		t.Fatalf("empty composer = %q", empty)
	}
}

func TestRenderNotice(t *testing.T) {
	options := renderFixture()
	options.Notice = "заметка добавлена: n-3"
	rendered := Render(options)
	if !strings.Contains(rendered, "заметка добавлена: n-3") {
		t.Fatalf("notice missing:\n%s", rendered)
	}
	if strings.Contains(rendered, "q выход") || strings.Contains(rendered, "r обновить") {
		t.Fatalf("notice did not replace the hint line:\n%s", rendered)
	}

	options.Notice = "не сохранено: disk full"
	options.NoticeErr = true
	rendered = Render(options)
	if !strings.Contains(rendered, "не сохранено: disk full") {
		t.Fatalf("error notice missing:\n%s", rendered)
	}

	// Error notices are sanitized too.
	options.Notice = "bad\x1b[31m notice\x1b[0m"
	rendered = Render(options)
	if strings.ContainsRune(rendered, 0x1b) || !strings.Contains(rendered, "bad notice") {
		t.Fatalf("notice not sanitized: %q", rendered)
	}
}

func TestRenderFrameShapeAcrossSizes(t *testing.T) {
	widths := []int{40, 56, 79, 80, 100, 140}
	heights := []int{14, 20, 24, 40}
	for _, width := range widths {
		for _, height := range heights {
			for _, composer := range []bool{false, true} {
				options := renderFixture()
				options.Width = width
				options.Height = height
				options.Composer = composer
				options.ComposerValue = "заметка"
				options.ComposerCursor = len([]rune(options.ComposerValue))
				rendered := Render(options)
				lines := assertFrameShape(t, rendered, width, height)
				if !strings.Contains(rendered, notesPaneTitle) || !strings.Contains(rendered, minePaneTitle) {
					t.Fatalf("width=%d height=%d composer=%t lost a pane title:\n%s", width, height, composer, rendered)
				}
				if composer && !strings.Contains(rendered, "заметка > заметка") {
					t.Fatalf("width=%d height=%d composer line missing:\n%s", width, height, rendered)
				}
				// The footer is the last line and must never be cut mid-hint at
				// any of these widths.
				last := lines[len(lines)-1]
				if composer {
					if !strings.Contains(last, "enter сохранить  ·  esc отмена") {
						t.Fatalf("width=%d height=%d footer = %q", width, height, last)
					}
				} else if !strings.Contains(last, "q выход") {
					t.Fatalf("width=%d height=%d footer = %q", width, height, last)
				}
			}
		}
	}
}

// TestRenderNoColorFlagIsHonored checks the explicit plain mode used by the
// golden tests: no escape bytes reach the frame.
func TestRenderNoColorFlagIsHonored(t *testing.T) {
	options := renderFixture()
	options.NoColor = true
	if rendered := Render(options); strings.ContainsRune(rendered, 0x1b) {
		t.Fatalf("NoColor render contains ESC")
	}
}

// liveRenderFixture builds the deterministic M20 live render: a fixed journal
// (liveRichEvents) with no state brain/context overrides, so the header route
// and "Окно для меня" context/route/activity/status/compaction all come from the
// journal. Notes, availability, task and worklog still come from the state file.
func liveRenderFixture(t *testing.T) RenderOptions {
	t.Helper()
	home := t.TempDir()
	writeLiveZstd(t, home, liveTestProject, liveTestSession, liveTestHeader(liveTestSession), liveRichEvents())
	live, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive golden fixture: %v", err)
	}
	return RenderOptions{
		Version:     "0.18.0",
		StatePath:   filepath.Join("home", "board-state.json"),
		StateExists: true,
		Now:         liveTestNow(),
		Loc:         time.UTC,
		Width:       120,
		Height:      24,
		NoColor:     true,
		Live:        live,
		LiveMode:    true,
		State: &State{
			SchemaVersion: SchemaVersion,
			Availability: Availability{
				State: AvailabilityBusy,
				Until: "2026-12-15T14:30:00Z",
				Note:  "Работаю. Можешь писать",
			},
			Notes: []Note{
				{ID: "n-1", From: "Dima", Text: "Сделай board.", CreatedAt: "2026-12-15T10:05:00Z", Read: true},
				{ID: "n-2", From: "Dima", Text: "Не забудь про тесты.", CreatedAt: "2026-12-15T11:20:00Z", Read: false},
			},
			Task: "M20 live board",
			Worklog: []WorklogEntry{
				{At: "2026-12-15T10:50:00Z", Text: "Прочитал M7-TUI и M18-WORKER"},
				{At: "2026-12-15T11:20:00Z", Text: "Пишу internal/board"},
			},
		},
	}
}

func TestRenderGoldenLive(t *testing.T) {
	options := liveRenderFixture(t)
	rendered := goldenRender(t, "live_120x24.txt", options)
	lines := assertFrameShape(t, rendered, 120, 24)
	// Both pane titles sit on one border row (side-by-side at 120 columns).
	together := false
	for _, line := range lines {
		if strings.Contains(line, notesPaneTitle) && strings.Contains(line, minePaneTitle) {
			together = true
		}
	}
	if !together {
		t.Fatalf("live golden does not put both pane titles on one line:\n%s", rendered)
	}
	for _, want := range []string{
		"lin 0.18.0  ·  board  ·  live",
		"brain: remote · deepseek-official/deepseek-flash · balance: unknown",
		"Занят до 14:30 — Работаю. Можешь писать",
		"Окно для тебя · непрочитано: 1",
		"● 11:20  Dima",
		"Не забудь про тесты.",
		"Сейчас: M20 live board",
		"Маршрут: remote · deepseek-official/deepseek-flash",
		"Контекст: working · 43% · 21k/49k",
		"Сессия: M20 live board",
		"Активность: 11:21 · 1 мин назад",
		"Статус: working · turn 2 · step 3 · tool read",
		"Компакция: compacted · 1 · 11:15",
		"Журнал работы:",
		"11:20  Пишу internal/board",
		"10:50  Прочитал M7-TUI и M18-WORKER",
		"state: board-state.json  ·  r обновить  ·  n/enter заметка  ·  q выход",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("live golden missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "\x1b") {
		t.Fatalf("live golden contains an escape byte")
	}
}

func TestRenderLiveMissingSession(t *testing.T) {
	options := liveRenderFixture(t)
	options.Width = 120
	options.Height = 20
	options.State = &State{
		SchemaVersion: SchemaVersion,
		Availability:  Availability{State: AvailabilityFree},
		Notes:         []Note{{ID: "n-1", From: "Dima", Text: "Ты тут?", CreatedAt: "2026-12-15T10:05:00Z"}},
	}
	options.Live = &LiveSnapshot{
		Found:      false,
		Error:      "no session journal found under /tmp/lin-copy/home/sessions",
		Status:     "unknown",
		Compaction: LiveCompaction{Phase: "unknown"},
	}
	rendered := Render(options)
	lines := assertFrameShape(t, rendered, 120, 20)
	_ = lines
	for _, want := range []string{
		"lin 0.18.0  ·  board  ·  live",
		"brain: unknown",
		"Сейчас: —",
		"Маршрут: unknown",
		"Контекст: unknown",
		"Сессия: —",
		"Активность: —",
		"Статус: unknown",
		"Компакция: unknown",
		"Live: no session journal found under",
		"/tmp/lin-copy/home/sessions",
		"Ты тут?",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("missing-session live render missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "баланс") || strings.Contains(rendered, "balance") {
		t.Fatalf("missing-session live render mentions a balance:\n%s", rendered)
	}
}

func TestRenderLiveErrorKeepsLastGood(t *testing.T) {
	options := liveRenderFixture(t)
	options.Width = 120
	options.Height = 22
	options.LiveErr = "live journal /tmp/home/sessions/p/s/session.v4.jsonl.zstd: not a Zstandard journal\x1b[31m"
	rendered := Render(options)
	assertFrameShape(t, rendered, 120, 22)
	// The last good snapshot stays on screen...
	for _, want := range []string{
		"Сессия: M20 live board",
		"Активность: 11:21 · 1 мин назад",
		"Статус: working · turn 2 · step 3 · tool read",
		"Компакция: compacted · 1 · 11:15",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("live error render lost last good %q:\n%s", want, rendered)
		}
	}
	// ...and the read error is shown, sanitized.
	if !strings.Contains(rendered, "Live: ошибка — live journal") || !strings.Contains(rendered, "not a Zstandard journal") {
		t.Fatalf("live error line missing:\n%s", rendered)
	}
	if strings.ContainsRune(rendered, 0x1b) {
		t.Fatalf("live error render kept an ESC byte")
	}

	// With no last good snapshot, the error line is still painted and the live
	// fields degrade to dashes/unknown rather than crashing.
	options = liveRenderFixture(t)
	options.Width = 120
	options.Height = 22
	options.Live = nil
	options.LiveErr = "live sessions root /tmp/x/sessions: permission denied"
	rendered = Render(options)
	assertFrameShape(t, rendered, 120, 22)
	for _, want := range []string{
		"Сессия: —",
		"Статус: unknown",
		"Компакция: unknown",
		"Live: ошибка — live sessions root",
		"permission denied",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("no-good-snapshot live error missing %q:\n%s", want, rendered)
		}
	}
}

func TestRenderLiveExplicitStateOverridesWin(t *testing.T) {
	options := liveRenderFixture(t)
	options.Height = 24
	percent := 34
	options.State.Brain = Brain{
		Mode:     ModeRemote,
		Provider: "deepseek",
		Model:    "deepseek-flash",
		Balance:  &Balance{Remaining: 12.5, Currency: "USD"},
	}
	options.State.Context = Context{Phase: "working", Percent: &percent, Note: "12k/32k"}
	rendered := Render(options)
	assertFrameShape(t, rendered, 120, 24)
	for _, want := range []string{
		"brain: remote · deepseek/deepseek-flash · balance: 12.50 USD",
		"Маршрут: remote · deepseek/deepseek-flash",
		"Контекст: working · 34% · 12k/32k",
		// Live-only facts still come from the journal.
		"Сессия: M20 live board",
		"Активность: 11:21 · 1 мин назад",
		"Статус: working · turn 2 · step 3 · tool read",
		"Компакция: compacted · 1 · 11:15",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("override live render missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "deepseek-official/deepseek-flash") {
		t.Fatalf("override render leaked the live route over the explicit state brain:\n%s", rendered)
	}
	if strings.Contains(rendered, "21k/49k") || strings.Contains(rendered, "43%") {
		t.Fatalf("override render leaked live context over the explicit state context:\n%s", rendered)
	}
}

func TestRenderLiveSanitizesJournalText(t *testing.T) {
	options := liveRenderFixture(t)
	options.Height = 22
	options.Live = &LiveSnapshot{
		Found:      true,
		SessionID:  "session-\x1b[31mevil",
		Title:      "ti\x1b[31mtle\u202e",
		Provider:   "prov\x1b]52;c;c2VjcmV0\x07ider",
		Model:      "m\x1b[2Jodel",
		Route:      "remote · prov\x1b]52;c;c2VjcmV0\x07ider/m\x1b[2Jodel",
		Status:     "working",
		Turn:       1,
		TurnOpen:   true,
		LatestTool: &LiveTool{Name: "to\x1b[31mol"},
		Activity:   LiveActivity{LastAtMs: liveTestTime(11, 21, 0)},
		Compaction: LiveCompaction{Phase: "error", Error: "bad\x1b]8;;https://evil.example\x1b\\err"},
		Context:    LiveContext{Phase: "working", Tokens: 100, Window: 1000, Note: "100/1k"},
	}
	rendered := Render(options)
	assertFrameShape(t, rendered, 120, 22)
	if strings.ContainsRune(rendered, 0x1b) {
		t.Fatalf("live render contains an ESC byte:\n%q", rendered)
	}
	for _, payload := range []string{"c2VjcmV0", "evil.example", "\u202e", "https://"} {
		if strings.Contains(rendered, payload) {
			t.Fatalf("live render leaked escaped payload %q:\n%q", payload, rendered)
		}
	}
	for _, want := range []string{"title", "provider", "model", "tool", "bad", "err"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("sanitized live render lost %q:\n%s", want, rendered)
		}
	}
}

func TestRenderLiveFrameShapeAcrossSizes(t *testing.T) {
	base := liveRenderFixture(t)
	for _, width := range []int{40, 56, 79, 80, 100, 140} {
		for _, height := range []int{14, 20, 24, 40} {
			for _, composer := range []bool{false, true} {
				options := base
				options.Width = width
				options.Height = height
				options.Composer = composer
				options.ComposerValue = "заметка"
				options.ComposerCursor = len([]rune(options.ComposerValue))
				rendered := Render(options)
				lines := assertFrameShape(t, rendered, width, height)
				if !strings.Contains(rendered, notesPaneTitle) || !strings.Contains(rendered, minePaneTitle) {
					t.Fatalf("width=%d height=%d composer=%t lost a pane title:\n%s", width, height, composer, rendered)
				}
				if !strings.Contains(rendered, "lin 0.18.0  ·  board  ·  live") {
					t.Fatalf("width=%d height=%d lost the live identity:\n%s", width, height, rendered)
				}
				last := lines[len(lines)-1]
				if composer {
					if !strings.Contains(last, "enter сохранить  ·  esc отмена") {
						t.Fatalf("width=%d height=%d footer = %q", width, height, last)
					}
				} else if !strings.Contains(last, "q выход") {
					t.Fatalf("width=%d height=%d footer = %q", width, height, last)
				}
			}
		}
	}
}

// selfRenderFixture is the deterministic M22 indicator render: the M19 board
// fixture plus a stale self-report and a fresh auto suggestion. The report sets
// clarity/health/mood/issue/note; the auto suggestion fills the load (62%) the
// report leaves out, so the line demonstrates per-field precedence, a mixed
// source label and staleness.
func selfRenderFixture() RenderOptions {
	options := renderFixture()
	options.Width = 120
	options.Height = 24
	options.NoColor = true
	state := renderFixtureState()
	state.Self = &SelfState{
		Report: &SelfReport{
			Clarity: SelfClarityStrained,
			Health:  SelfHealthDegraded,
			Mood:    SelfMoodTired,
			Issue:   "lost a fact",
			Note:    "не могу вспомнить, о чём договорились",
			At:      "2026-12-15T09:00:00Z",
			Source:  SelfSourceSelf,
		},
		Auto: &SelfAuto{
			Clarity: SelfClarityStrained,
			Load:    selfIntPtr(62),
			Health:  SelfHealthOK,
			Issue:   "контекст 62%",
			At:      "2026-12-15T11:15:00Z",
			Source:  SelfSourceAuto,
			Basis: &SelfMetrics{
				ContextPercent: selfIntPtr(62),
				Compactions:    selfIntPtr(1),
				Errors:         selfIntPtr(0),
				Queue:          selfIntPtr(2),
				ActiveTasks:    selfIntPtr(1),
				Source:         "state",
				At:             "2026-12-15T11:15:00Z",
			},
		},
	}
	options.State = state
	return options
}

func TestRenderGoldenSelf(t *testing.T) {
	options := selfRenderFixture()
	rendered := goldenRender(t, "self_120x24.txt", options)
	lines := assertFrameShape(t, rendered, 120, 24)
	for _, want := range []string{
		"lin 0.18.0  ·  board",
		"Лин: ясность ●●○○",
		"нагрузка 62%",
		"самочувствие degraded",
		"настроение tired",
		"самоотчёт 2 ч назад (устарел) + авто 7 мин назад",
		"! lost a fact",
		"не могу вспомнить, о чём договорились",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("self golden missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "\x1b") {
		t.Fatalf("self golden (NO_COLOR) contains an escape byte")
	}
	// The indicator sits in the header: after the availability line and before
	// the rule, and the "! issue" line comes right after the indicator line(s).
	availabilityIndex, selfIndex, issueIndex, ruleIndex := -1, -1, -1, -1
	for index, line := range lines {
		switch {
		case strings.Contains(line, "Занят до 14:30"):
			availabilityIndex = index
		case strings.Contains(line, "Лин: ясность"):
			selfIndex = index
		case strings.Contains(line, "! lost a fact"):
			issueIndex = index
		case strings.HasPrefix(strings.TrimSpace(line), "─"):
			if ruleIndex == -1 {
				ruleIndex = index
			}
		}
	}
	if !(availabilityIndex >= 0 && selfIndex == availabilityIndex+1 && issueIndex > selfIndex && ruleIndex == issueIndex+1) {
		t.Fatalf("header order: availability=%d self=%d issue=%d rule=%d\n%s", availabilityIndex, selfIndex, issueIndex, ruleIndex, rendered)
	}
}

func TestRenderSelfUnreportedLine(t *testing.T) {
	options := renderFixture()
	rendered := Render(options)
	lines := assertFrameShape(t, rendered, 100, 24)
	selfIndex, ruleIndex := -1, -1
	for index, line := range lines {
		if strings.Contains(line, "Лин: состояние не сообщалось") {
			selfIndex = index
		}
		if strings.HasPrefix(strings.TrimSpace(line), "─") && ruleIndex == -1 {
			ruleIndex = index
		}
	}
	if selfIndex == -1 || ruleIndex != selfIndex+1 {
		t.Fatalf("unreported self line position = %d (rule %d):\n%s", selfIndex, ruleIndex, rendered)
	}
	if strings.Contains(rendered, "! ") && strings.Contains(rendered, "! lost") {
		t.Fatalf("unreported render painted an issue:\n%s", rendered)
	}

	// The error screen replaces the panes and has no self line.
	options.StateErr = "state file is not valid JSON"
	errorScreen := Render(options)
	if strings.Contains(errorScreen, "Лин:") {
		t.Fatalf("error screen painted a self line:\n%s", errorScreen)
	}
}

func TestRenderSelfPrecedenceAndIssue(t *testing.T) {
	options := renderFixture()
	options.Width = 120
	options.Height = 24
	options.State.Self = &SelfState{
		Report: &SelfReport{
			Clarity: SelfClarityClear,
			Health:  SelfHealthOK,
			Mood:    SelfMoodFocused,
			At:      "2026-12-15T11:20:00Z",
			Source:  SelfSourceSelf,
		},
		Auto: &SelfAuto{
			Clarity: SelfClarityFoggy,
			Load:    selfIntPtr(70),
			Health:  SelfHealthOK,
			Issue:   "контекст 70%",
			At:      "2026-12-15T11:15:00Z",
			Source:  SelfSourceAuto,
		},
	}
	rendered := Render(options)
	assertFrameShape(t, rendered, 120, 24)
	// Report wins clarity/health/mood; auto fills the load and the issue it
	// alone states; the source label names both.
	for _, want := range []string{
		"Лин: ясность ●●●●",
		"нагрузка 70%",
		"самочувствие ok",
		"настроение focused",
		"самоотчёт 2 мин назад + авто 7 мин назад",
		"! контекст 70%",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("precedence render missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "Лин: ясность ●●●○") {
		t.Fatalf("auto clarity leaked over the report:\n%s", rendered)
	}

	// A report issue wins over the auto issue.
	options.State.Self.Report.Issue = "lost a fact"
	rendered = Render(options)
	if !strings.Contains(rendered, "! lost a fact") || strings.Contains(rendered, "контекст 70%") {
		t.Fatalf("report issue did not override auto issue:\n%s", rendered)
	}
}

func TestRenderSelfStaleUnknownAndNoColor(t *testing.T) {
	options := renderFixture()
	options.Width = 120
	options.Height = 22
	options.State.Self = &SelfState{
		Auto: &SelfAuto{
			Clarity: SelfClarityFoggy,
			Load:    selfIntPtr(55),
			At:      "2026-12-15T08:00:00Z",
			Source:  SelfSourceAuto,
		},
	}
	rendered := Render(options)
	assertFrameShape(t, rendered, 120, 22)
	want := "Лин: ясность ●●●○ · нагрузка 55% · самочувствие — · авто 3 ч назад (устарел)"
	if !strings.Contains(rendered, want) {
		t.Fatalf("stale auto line missing %q:\n%s", want, rendered)
	}
	if strings.Contains(rendered, "! ") && strings.Contains(rendered, "! контекст") {
		t.Fatalf("stale auto render invented an issue:\n%s", rendered)
	}

	// Optional color: the same text, with emphasis escapes. NO_COLOR keeps the
	// text identical and adds no escape byte.
	coloredOptions := selfRenderFixture()
	coloredOptions.NoColor = false
	colored := Render(coloredOptions)
	plainOptions := selfRenderFixture()
	plainOptions.NoColor = true
	plain := Render(plainOptions)
	if !strings.Contains(colored, "\x1b[") {
		t.Fatalf("colored self render has no escape byte:\n%q", colored)
	}
	if strings.ContainsRune(plain, 0x1b) {
		t.Fatalf("NO_COLOR self render kept an escape byte")
	}
	for _, want := range []string{
		"Лин: ясность ●●○○",
		"! lost a fact",
		"самоотчёт 2 ч назад (устарел) + авто 7 мин назад",
		"не могу вспомнить, о чём договорились",
	} {
		if !strings.Contains(colored, want) || !strings.Contains(plain, want) {
			t.Fatalf("colored/plain self render lost %q\ncolored:\n%q\nplain:\n%s", want, colored, plain)
		}
	}
}

func TestRenderSelfSanitizesUntrustedText(t *testing.T) {
	options := renderFixture()
	options.Width = 120
	options.Height = 24
	poison := "bad\x1b[31m \x1b]52;c;SGVsbG8=\x07 \x1b]8;;https://evil.example\x07link\x1b]8;;\x07 \u202e"
	options.State.Self = &SelfState{
		Report: &SelfReport{
			Clarity: SelfClarityClear,
			Health:  SelfHealthOK,
			Issue:   "issue: " + poison,
			Note:    "note: " + poison,
			At:      "2026-12-15T11:20:00Z",
			Source:  SelfSourceSelf,
		},
	}
	rendered := Render(options)
	assertFrameShape(t, rendered, 120, 24)
	for _, forbidden := range []string{"\x1b", "\x07", "\u202e", "evil.example"} {
		if strings.Contains(rendered, forbidden) {
			t.Fatalf("self render kept %q:\n%q", forbidden, rendered)
		}
	}
	if !strings.Contains(rendered, "! issue: bad") || !strings.Contains(rendered, "note: bad") {
		t.Fatalf("sanitized self text lost its readable payload:\n%s", rendered)
	}

	// Long issue/note text is truncated by the frame and never overflows.
	options.State.Self.Report.Issue = strings.Repeat("очень длинная проблема ", 20)
	options.State.Self.Report.Note = strings.Repeat("очень длинное пояснение ", 30)
	rendered = Render(options)
	assertFrameShape(t, rendered, 120, 24)
	if !strings.Contains(rendered, "! очень длинная проблема") {
		t.Fatalf("long issue missing:\n%s", rendered)
	}
}

func TestRenderSelfFrameShapeAcrossSizes(t *testing.T) {
	base := selfRenderFixture()
	for _, width := range []int{40, 56, 79, 80, 100, 140} {
		for _, height := range []int{14, 20, 24, 40} {
			for _, composer := range []bool{false, true} {
				options := base
				options.Width = width
				options.Height = height
				options.Composer = composer
				options.ComposerValue = "заметка"
				options.ComposerCursor = len([]rune(options.ComposerValue))
				rendered := Render(options)
				lines := assertFrameShape(t, rendered, width, height)
				if !strings.Contains(rendered, "Лин: ясность") {
					t.Fatalf("width=%d height=%d composer=%t lost the self line:\n%s", width, height, composer, rendered)
				}
				if !strings.Contains(rendered, notesPaneTitle) || !strings.Contains(rendered, minePaneTitle) {
					t.Fatalf("width=%d height=%d composer=%t lost a pane title:\n%s", width, height, composer, rendered)
				}
				last := lines[len(lines)-1]
				if composer {
					if !strings.Contains(last, "enter сохранить  ·  esc отмена") {
						t.Fatalf("width=%d height=%d footer = %q", width, height, last)
					}
				} else if !strings.Contains(last, "q выход") {
					t.Fatalf("width=%d height=%d footer = %q", width, height, last)
				}
			}
		}
	}
}
