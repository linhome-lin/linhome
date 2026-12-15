package board

import (
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/tui"
)

const (
	// defaultRefreshInterval is how often the TUI re-reads the state file and
	// advances its clock (availability expiry, notice lifetime).
	defaultRefreshInterval = time.Second
	// noticeLifetime is how long a transient footer notice lives.
	noticeLifetime = 6 * time.Second
)

// Options configures one board TUI process.
type Options struct {
	// StatePath is the JSON state file. Empty defaults to board-state.json in
	// the working directory.
	StatePath string
	// Version is the `lin` tool version shown in the identity line.
	Version string
	// Now overrides the clock (tests).
	Now func() time.Time
	// Loc overrides the timezone used for availability/timestamps (tests).
	Loc *time.Location
	// RefreshInterval is how often the TUI reloads the state file and advances
	// the clock (default 1s).
	RefreshInterval time.Duration
}

// tickMsg is the periodic refresh tick.
type tickMsg struct{ at time.Time }

// Model is the bubbletea model of `lin board`. Rendering is read-only except
// for one write path: the note composer, which appends one note to the state
// file exactly as `lin board note add` would.
type Model struct {
	opts Options
	now  func() time.Time
	loc  *time.Location

	width  int
	height int
	ready  bool

	state    *State
	exists   bool
	stateErr string

	notice      string
	noticeErr   bool
	noticeUntil time.Time

	composing bool
	editor    *tui.Editor

	quitting bool
}

// NewModel builds the board model from options.
func NewModel(options Options) *Model {
	if strings.TrimSpace(options.StatePath) == "" {
		options.StatePath = StateFileName
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Loc == nil {
		options.Loc = time.Local
	}
	if options.RefreshInterval <= 0 {
		options.RefreshInterval = defaultRefreshInterval
	}
	return &Model{
		opts:   options,
		now:    options.Now,
		loc:    options.Loc,
		editor: tui.NewEditor(),
	}
}

// Init loads the state file once and starts the refresh clock.
func (m *Model) Init() tea.Cmd {
	m.reload()
	return m.tickCmd()
}

// tickCmd schedules the next refresh tick.
func (m *Model) tickCmd() tea.Cmd {
	interval := m.opts.RefreshInterval
	if interval <= 0 {
		interval = defaultRefreshInterval
	}
	return tea.Tick(interval, func(at time.Time) tea.Msg { return tickMsg{at: at} })
}

// View renders the current screen.
func (m *Model) View() tea.View {
	content := "lin board — starting..."
	if m.ready {
		content = Render(RenderOptions{
			Version:        m.opts.Version,
			StatePath:      m.opts.StatePath,
			State:          m.state,
			StateExists:    m.exists,
			StateErr:       m.stateErr,
			Now:            m.now(),
			Loc:            m.loc,
			Composer:       m.composing,
			ComposerValue:  m.editor.Value(),
			ComposerCursor: m.editor.Cursor(),
			Notice:         m.notice,
			NoticeErr:      m.noticeErr,
			Width:          m.width,
			Height:         m.height,
			NoColor:        !tui.ColorAllowed(),
		})
	}
	view := tea.NewView(content)
	view.AltScreen = true
	view.WindowTitle = "lin board"
	return view
}

// Update is the message loop: window size, keys, paste, interrupt, and the
// refresh tick.
func (m *Model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.WindowSizeMsg:
		m.width = message.Width
		m.height = message.Height
		m.ready = m.width > 0 && m.height > 0
		return m, nil
	case tea.KeyPressMsg:
		return m.handleKey(message)
	case tea.PasteMsg:
		if m.composing && m.stateErr == "" {
			text := strings.ReplaceAll(tui.SanitizeTerminal(message.Content), "\n", " ")
			m.editor.Insert(text)
			m.clearNotice()
		}
		return m, nil
	case tea.InterruptMsg:
		return m.handleCtrlC()
	case tickMsg:
		if m.notice != "" && !m.noticeUntil.IsZero() && !m.now().Before(m.noticeUntil) {
			m.clearNotice()
		}
		m.reload()
		return m, m.tickCmd()
	}
	return m, nil
}

// reload re-reads the state file. A missing file is the default state; a
// malformed/unsupported file enters the error screen and cancels any composer
// (the state is not trustworthy until it is fixed).
func (m *Model) reload() {
	state, exists, err := Load(m.opts.StatePath)
	if err != nil {
		m.state = nil
		m.exists = false
		m.stateErr = err.Error()
		m.composing = false
		m.editor.Clear()
		return
	}
	m.state = state
	m.exists = exists
	m.stateErr = ""
}

// handleKey dispatches one key press.
func (m *Model) handleKey(message tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := message.Key()
	if isBoardCtrl(key, 'c') {
		return m.handleCtrlC()
	}
	if m.stateErr != "" {
		if key.Mod.Contains(tea.ModCtrl) || key.Mod.Contains(tea.ModAlt) {
			return m, nil
		}
		switch strings.ToLower(keyCharacter(key)) {
		case "q":
			return m.quit()
		case "r":
			m.clearNotice()
			m.reload()
		}
		return m, nil
	}
	if m.composing {
		return m.handleComposerKey(key)
	}
	if key.Mod.Contains(tea.ModCtrl) || key.Mod.Contains(tea.ModAlt) {
		return m, nil
	}
	switch strings.ToLower(keyCharacter(key)) {
	case "q":
		return m.quit()
	case "r":
		m.clearNotice()
		m.reload()
		return m, nil
	case "n":
		return m.startComposer(), nil
	}
	switch key.Code {
	case tea.KeyEnter, tea.KeyKpEnter:
		return m.startComposer(), nil
	}
	return m, nil
}

// handleComposerKey edits the single-line note input. Enter saves; Esc cancels;
// Ctrl+C (handled before this) cancels the composer instead of quitting.
func (m *Model) handleComposerKey(key tea.Key) (tea.Model, tea.Cmd) {
	switch key.Code {
	case tea.KeyEscape:
		m.composing = false
		m.editor.Clear()
		m.clearNotice()
		return m, nil
	case tea.KeyEnter, tea.KeyKpEnter:
		return m.submitNote()
	case tea.KeyBackspace:
		m.editor.Backspace()
		m.clearNotice()
		return m, nil
	case tea.KeyDelete:
		m.editor.DeleteForward()
		m.clearNotice()
		return m, nil
	case tea.KeyLeft:
		m.editor.MoveLeft()
		return m, nil
	case tea.KeyRight:
		m.editor.MoveRight()
		return m, nil
	case tea.KeyHome:
		m.editor.MoveHome()
		return m, nil
	case tea.KeyEnd:
		m.editor.MoveEnd()
		return m, nil
	}
	if key.Mod.Contains(tea.ModAlt) {
		return m, nil
	}
	if key.Mod.Contains(tea.ModCtrl) {
		switch unicode.ToLower(key.Code) {
		case 'a':
			m.editor.MoveHome()
		case 'e':
			m.editor.MoveEnd()
		case 'u':
			m.editor.KillToStart()
			m.clearNotice()
		case 'k':
			m.editor.KillToEnd()
			m.clearNotice()
		case 'w':
			m.editor.DeleteWordBefore()
			m.clearNotice()
		}
		return m, nil
	}
	if key.Text != "" {
		text := strings.ReplaceAll(tui.SanitizeTerminal(key.Text), "\n", " ")
		m.editor.Insert(text)
		m.clearNotice()
		return m, nil
	}
	if key.Code == tea.KeySpace {
		m.editor.InsertRune(' ')
		m.clearNotice()
	}
	return m, nil
}

// startComposer opens the note input line.
func (m *Model) startComposer() *Model {
	m.composing = true
	m.editor.Clear()
	m.clearNotice()
	return m
}

// handleCtrlC cancels the composer when it is open; otherwise it quits. The
// board holds no unsaved work or lease, so a normal-mode Ctrl+C exits cleanly.
func (m *Model) handleCtrlC() (tea.Model, tea.Cmd) {
	if m.composing {
		m.composing = false
		m.editor.Clear()
		m.clearNotice()
		return m, nil
	}
	return m.quit()
}

// quit ends the program.
func (m *Model) quit() (tea.Model, tea.Cmd) {
	if m.quitting {
		return m, nil
	}
	m.quitting = true
	return m, tea.Quit
}

// submitNote appends the composer text as a note from Dima. It reloads the
// state first so a concurrent CLI update is not clobbered, writes atomically,
// and keeps the composer text if saving fails.
func (m *Model) submitNote() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.editor.Value())
	if text == "" {
		m.setNotice("заметка пустая — напиши текст или нажми esc", true)
		return m, nil
	}
	state, _, err := Load(m.opts.StatePath)
	if err != nil {
		m.state = nil
		m.exists = false
		m.stateErr = err.Error()
		m.composing = false
		m.editor.Clear()
		m.clearNotice()
		return m, nil
	}
	note, err := state.AddNote(text, DefaultNoteFrom, m.now())
	if err != nil {
		m.setNotice(err.Error(), true)
		return m, nil
	}
	if err := Save(m.opts.StatePath, state); err != nil {
		m.setNotice("не сохранено: "+err.Error(), true)
		return m, nil
	}
	m.state = state
	m.exists = true
	m.stateErr = ""
	m.composing = false
	m.editor.Clear()
	m.setNotice("заметка добавлена: "+note.ID, false)
	return m, nil
}

// setNotice shows one transient footer line; isError selects the error style.
func (m *Model) setNotice(text string, isError bool) {
	m.notice = tui.SanitizeTerminalLine(text)
	m.noticeErr = isError
	m.noticeUntil = m.now().Add(noticeLifetime)
}

// clearNotice hides the transient footer line.
func (m *Model) clearNotice() {
	m.notice = ""
	m.noticeErr = false
	m.noticeUntil = time.Time{}
}

// isBoardCtrl reports whether key is Ctrl+letter (not Alt+letter), matching the
// M7 TUI's control-key convention.
func isBoardCtrl(key tea.Key, letter rune) bool {
	if !key.Mod.Contains(tea.ModCtrl) || key.Mod.Contains(tea.ModAlt) {
		return false
	}
	return unicode.ToLower(key.Code) == unicode.ToLower(letter)
}

// keyCharacter returns the printable character a key press carries, preferring
// the input text and falling back to the key code (so tests can send either).
func keyCharacter(key tea.Key) string {
	if key.Text != "" {
		return key.Text
	}
	if key.Code >= 0x20 && key.Code != 0x7f {
		return string(key.Code)
	}
	return ""
}
