package tui

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/memory"
)

// RouteMode is which model route the TUI currently drives.
type RouteMode string

const (
	// RouteRemote is the provider Messages route (the shipped DeepSeek route).
	RouteRemote RouteMode = "remote"
	// RouteLocal is the loopback llama.cpp runtime started by `lin local start`.
	RouteLocal RouteMode = "local"
)

// Session is the runner surface the TUI drives. *chat.Runner implements it; the
// interface exists so the TUI's update/view logic can be tested with a fake
// session and a fake gateway, with no journal or HTTP behind it.
type Session interface {
	SessionID() string
	SessionPath() string
	Workspace() string
	RunTurn(ctx context.Context, userText string) chat.Outcome
	Status() chat.Status
	Compact(ctx context.Context, options chat.CompactRunOptions) (*chat.CompactionReport, error)
	BindRoute(spec chat.RouteSpec) error
	SetModel(model string) error
	Memory() *memory.Store
	Events() []journal.RawEvent
	Close() error
}

// SessionFactory opens one session runner. Tests inject a fake; production uses
// chat.New.
type SessionFactory func(config chat.Config) (Session, error)

// Options configures one TUI process.
type Options struct {
	// Version is the `lin` tool version shown in the header.
	Version string
	// Config is the base runner configuration (home, workspace, model, effort,
	// limits, memory attachment, compaction policy). Its SessionID is the
	// session to resume or create at startup; its Sink is overwritten by the TUI.
	Config chat.Config
	// Factory opens a session; nil uses chat.New.
	Factory SessionFactory
	// Remote is the route /provider remote binds. Empty fields fall back to the
	// base config.
	Remote chat.RouteSpec
	// LocalCacheRoot is the local-runtime state root (models, runtime, records,
	// turn telemetry).
	LocalCacheRoot string
	// LocalModelPreset is the pinned model `/local start` fetches (default
	// "smoke").
	LocalModelPreset string
	// Fallback is the remote route the local route fails over to; nil keeps a
	// failed health probe fatal for the turn (the chat default).
	Fallback *chat.FallbackRoute
	// TurnTimeout bounds one user turn; 0 leaves the turn unbounded (the runner
	// has no idle watchdog of its own).
	TurnTimeout time.Duration
	// HealthInterval is how often the local route's /health is probed (default
	// 5s).
	HealthInterval time.Duration
	// NoticeLifetime is how long a transient notice line lives (default 6s; the
	// tests shorten it so the expiry command settles immediately).
	NoticeLifetime time.Duration
	// Now overrides the clock (tests).
	Now func() time.Time
}

// eventQueueSize is the buffer between the runner goroutine and the TUI event
// loop. A turn commits a handful of events per step; the room absorbs a burst of
// live deltas without ever blocking model generation.
const eventQueueSize = 4096

// noticeLifetime is how long a transient notice line lives.
const noticeLifetime = 6 * time.Second

// localHealthState is the last local-runtime probe the status line shows.
type localHealthState struct {
	checked bool
	up      bool
	detail  string
	at      time.Time
}

// Overlay is the modal surface above the transcript.
type Overlay int

const (
	// OverlayNone is the normal transcript view.
	OverlayNone Overlay = iota
	// OverlayHelp shows the keybinding and command reference.
	OverlayHelp
	// OverlaySessions shows the session picker.
	OverlaySessions
)

// pickerState is the session picker's list and cursor.
type pickerState struct {
	loading  bool
	err      string
	sessions []journal.SessionSummary
	cursor   int
	offset   int
}

// selected returns the highlighted session, if any.
func (picker *pickerState) selected() (journal.SessionSummary, bool) {
	if picker.cursor < 0 || picker.cursor >= len(picker.sessions) {
		return journal.SessionSummary{}, false
	}
	return picker.sessions[picker.cursor], true
}

// Model is the bubbletea model of the terminal UI.
type Model struct {
	opts Options
	now  func() time.Time

	width  int
	height int
	ready  bool

	queue chan tea.Msg
	sink  *EventSink
	// pumpActive reports that the program-level event pump is running; tests
	// feed messages directly and leave it off.
	pumpActive bool

	transcript *Transcript
	editor     *Editor
	history    *History
	// callNames pairs a tool call with the name shown on its result.
	callNames map[string]string
	styles    styles

	baseConfig chat.Config
	session    Session
	sessionID  string
	creating   bool

	busy        bool
	turnCancel  context.CancelFunc
	turnStarted time.Time

	status      chat.Status
	statusKnown bool

	follow         bool
	scroll         int
	transcriptRows int
	viewportRows   int

	streamText      strings.Builder
	streamReasoning strings.Builder

	overlay Overlay
	picker  pickerState
	// helpOffset scrolls the help overlay.
	helpOffset int

	notice   string
	noticeAt time.Time
	errLine  string

	quitArmedAt time.Time
	quitting    bool

	route        RouteMode
	localBaseURL string
	health       localHealthState

	localBusy bool

	spinner int
	lastErr error

	noticeFor time.Duration

	rt *runtimeContext
}

// NewModel builds the TUI model from options.
func NewModel(options Options) *Model {
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Factory == nil {
		options.Factory = func(config chat.Config) (Session, error) { return chat.New(config) }
	}
	if options.HealthInterval <= 0 {
		options.HealthInterval = 5 * time.Second
	}
	if options.LocalModelPreset == "" {
		options.LocalModelPreset = "smoke"
	}
	noticeFor := options.NoticeLifetime
	if noticeFor <= 0 {
		noticeFor = noticeLifetime
	}
	queue := make(chan tea.Msg, eventQueueSize)
	sink := NewEventSink(queue)
	config := options.Config
	config.Sink = sink
	model := &Model{
		opts:       options,
		now:        options.Now,
		queue:      queue,
		sink:       sink,
		transcript: NewTranscript(0, 0),
		editor:     NewEditor(),
		history:    NewHistory(),
		callNames:  make(map[string]string),
		styles:     newStyles(!colorAllowed()),
		baseConfig: config,
		follow:     true,
		route:      RouteRemote,
		noticeFor:  noticeFor,
		rt:         newRuntimeContext(options),
	}
	if isLocalProviderName(config.Provider) {
		model.route = RouteLocal
		model.localBaseURL = config.BaseURL
	}
	return model
}

// compile-time assertion: the production runner is the TUI's session.
var _ Session = (*chat.Runner)(nil)

// Init starts the first session, the event pump, and the status clock.
func (m *Model) Init() tea.Cmd {
	m.creating = true
	m.pumpActive = true
	return tea.Batch(
		m.startSessionCmd(m.baseConfig, false),
		waitForEvent(m.queue),
		m.tickCmd(),
	)
}

// View renders the current screen.
func (m *Model) View() tea.View {
	content := m.render()
	view := tea.NewView(content)
	view.AltScreen = true
	view.WindowTitle = "lin tui"
	return view
}

// tickCmd schedules the one-second status clock.
func (m *Model) tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(at time.Time) tea.Msg { return tickMsg{at: at} })
}

// startSessionCmd opens one session (create or resume) off the update loop.
func (m *Model) startSessionCmd(config chat.Config, resumed bool) tea.Cmd {
	return func() tea.Msg {
		session, err := m.opts.Factory(config)
		if err != nil {
			return sessionReadyMsg{err: err}
		}
		return sessionReadyMsg{session: session, resumed: resumed, sessionID: session.SessionID()}
	}
}

// switchSessionCmd resumes id (empty means a fresh session), releasing the
// current session's write lease first. The close happens inside the command so
// the TUI never blocks on the journal.
func (m *Model) switchSessionCmd(id string, resumed bool) tea.Cmd {
	config := m.baseConfig
	config.SessionID = id
	previous := m.session
	return func() tea.Msg {
		if previous != nil {
			if err := previous.Close(); err != nil {
				return sessionReadyMsg{err: err}
			}
		}
		session, err := m.opts.Factory(config)
		if err != nil {
			return sessionReadyMsg{err: err}
		}
		return sessionReadyMsg{session: session, resumed: resumed, sessionID: session.SessionID()}
	}
}

// refreshStatusCmd snapshots the runner status off the update loop.
func (m *Model) refreshStatusCmd() tea.Cmd {
	session := m.session
	if session == nil {
		return nil
	}
	return func() tea.Msg {
		return statusMsg{status: session.Status()}
	}
}

// healthProbeCmd probes the local runtime's /health asynchronously.
func (m *Model) healthProbeCmd() tea.Cmd {
	if m.route != RouteLocal || m.localBaseURL == "" {
		return nil
	}
	baseURL := m.localBaseURL
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		_, err := local.ProbeHealth(ctx, local.NewHTTPClient(), baseURL)
		if err != nil {
			return localHealthMsg{up: false, detail: err.Error(), baseURL: baseURL, at: time.Now()}
		}
		return localHealthMsg{up: true, baseURL: baseURL, at: time.Now()}
	}
}

// setNotice records a transient notice line and returns its expiry command.
func (m *Model) setNotice(text string) tea.Cmd {
	m.notice = SanitizeTerminalLine(text)
	m.noticeAt = m.now()
	return tea.Tick(m.noticeFor, func(at time.Time) tea.Msg { return noticeTimeoutMsg{at: at} })
}

// appendNotice appends a persistent harness-side notice entry to the transcript
// and also shows it on the transient notice line.
func (m *Model) appendNotice(detail, text string) {
	m.transcript.Append(Entry{Kind: EntryNotice, Detail: detail, Text: text, At: m.now()})
}

// appendError appends a harness-side error entry and records it for the status
// line.
func (m *Model) appendError(text string) {
	m.transcript.Append(Entry{Kind: EntryError, Detail: "error", Text: text, IsError: true, At: m.now()})
	m.errLine = SanitizeTerminalLine(text)
	m.lastErr = errors.New(text)
}

// currentProvider returns the route provider the status line should show.
func (m *Model) currentProvider() string {
	if m.statusKnown && m.status.Provider != "" {
		return m.status.Provider
	}
	return m.baseConfig.Provider
}

// currentModel returns the model id the status line should show.
func (m *Model) currentModel() string {
	if m.statusKnown && m.status.Model != "" {
		return m.status.Model
	}
	if m.baseConfig.Model != "" {
		return m.baseConfig.Model
	}
	return chat.DefaultModel
}

// isLocalProviderName reports whether a durable provider name selects the local
// runtime.
func isLocalProviderName(provider string) bool {
	trimmed := strings.TrimSpace(provider)
	return strings.EqualFold(trimmed, "local") || strings.EqualFold(trimmed, local.LocalRouteName)
}

// remoteRouteSpec returns the route /provider remote binds.
func (m *Model) remoteRouteSpec() chat.RouteSpec {
	spec := m.opts.Remote
	if spec.Provider == "" {
		if isLocalProviderName(m.baseConfig.Provider) {
			spec.Provider = chat.DefaultProvider
		} else {
			spec.Provider = m.baseConfig.Provider
		}
	}
	if spec.Model == "" {
		spec.Model = m.baseConfig.Model
	}
	if spec.Model == "" {
		spec.Model = chat.DefaultModel
	}
	if spec.BaseURL == "" {
		if isLocalProviderName(m.baseConfig.Provider) {
			spec.BaseURL = chat.DefaultBaseURL
		} else {
			spec.BaseURL = m.baseConfig.BaseURL
		}
	}
	if spec.BaseURL == "" {
		spec.BaseURL = chat.DefaultBaseURL
	}
	if spec.APIKey == "" && !gateway.IsLoopbackBaseURL(spec.BaseURL) {
		spec.APIKey = m.baseConfig.APIKey
	}
	if spec.AuthHeader == "" {
		spec.AuthHeader = m.baseConfig.AuthHeader
	}
	if spec.Fallback == nil {
		spec.Fallback = m.opts.Fallback
	}
	return spec
}
