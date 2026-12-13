package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/memory"
)

// submit handles Enter: it executes a slash command, or runs one user turn on the
// open session. The prompt is committed to the transcript before the turn starts
// so the view can show it while the model is still generating.
func (m *Model) submit() (tea.Model, tea.Cmd) {
	if m.creating {
		return m, m.noticeCmd("the session is still starting")
	}
	raw := m.editor.Value()
	if strings.TrimSpace(raw) == "" {
		return m, nil
	}
	m.history.Add(raw)
	m.editor.Clear()
	m.quitArmedAt = time.Time{}
	if command, isCommand, err := ParseCommand(raw); isCommand {
		if err != nil {
			m.appendNotice("command", err.Error())
			return m, m.noticeCmd(err.Error())
		}
		return m.runCommand(command)
	}
	if m.busy {
		return m, m.noticeCmd("a turn is already running; ctrl+c cancels it")
	}
	if m.session == nil {
		return m, m.noticeCmd("no session is open")
	}
	prompt := strings.TrimSpace(raw)
	m.transcript.Append(Entry{Kind: EntryUser, Detail: "you", Text: prompt, At: m.now()})
	m.busy = true
	m.turnStarted = m.now()
	m.streamText.Reset()
	m.streamReasoning.Reset()
	ctx, cancel := m.turnContext()
	m.turnCancel = cancel
	session := m.session
	return m, func() tea.Msg {
		return turnDoneMsg{outcome: session.RunTurn(ctx, prompt)}
	}
}

// turnContext builds the cancellation context of one turn, bounded by the
// configured turn timeout when one is set.
func (m *Model) turnContext() (context.Context, context.CancelFunc) {
	if m.opts.TurnTimeout > 0 {
		return context.WithTimeout(context.Background(), m.opts.TurnTimeout)
	}
	return context.WithCancel(context.Background())
}

// runCommand executes one slash command.
func (m *Model) runCommand(command Command) (tea.Model, tea.Cmd) {
	switch command.Kind {
	case CommandHelp:
		m.overlay = OverlayHelp
		m.helpOffset = 0
		return m, nil
	case CommandQuit:
		// Quitting mid-turn would close the journal while the turn goroutine is
		// still appending. Cancel first, then let a second /quit exit once the
		// turn has settled (the same rule as Ctrl+C).
		if m.busy {
			if m.turnCancel != nil {
				m.turnCancel()
			}
			return m, m.noticeCmd("cancelling the running turn; /quit again after it settles")
		}
		return m.quit()
	case CommandNew:
		return m.startNewSession()
	case CommandSessions:
		return m.openSessionPicker()
	case CommandResume:
		if len(command.Args) == 0 {
			return m.openSessionPicker()
		}
		return m.resumeSession(command.Args[0])
	case CommandModel:
		return m.runModelCommand(command.Args)
	case CommandProvider:
		return m.runProviderCommand(command.Args)
	case CommandLocal:
		return m.runLocalCommand(command.Args)
	case CommandCompact:
		return m.runCompactCommand(command.Args)
	case CommandMemory:
		return m.runMemoryCommand(command.Args)
	}
	m.appendNotice("command", "unknown command")
	return m, nil
}

// startNewSession swaps the TUI onto a fresh session under the same home.
func (m *Model) startNewSession() (tea.Model, tea.Cmd) {
	if m.busy {
		return m, m.noticeCmd("a turn is still running; ctrl+c cancels it")
	}
	if m.creating {
		return m, m.noticeCmd("a session is already starting")
	}
	m.creating = true
	m.overlay = OverlayNone
	m.appendNotice("new", "opening a new session")
	return m, m.switchSessionCmd("", false)
}

// openSessionPicker lists the home's stored sessions into the picker overlay.
func (m *Model) openSessionPicker() (tea.Model, tea.Cmd) {
	if m.busy {
		return m, m.noticeCmd("a turn is still running; ctrl+c cancels it")
	}
	m.overlay = OverlaySessions
	m.picker = pickerState{loading: true}
	return m, m.listSessionsCmd()
}

// resumeSession resumes a stored session by id.
func (m *Model) resumeSession(id string) (tea.Model, tea.Cmd) {
	id = strings.TrimSpace(id)
	if id == "" {
		return m.openSessionPicker()
	}
	if m.busy {
		return m, m.noticeCmd("a turn is still running; ctrl+c cancels it")
	}
	if m.creating {
		return m, m.noticeCmd("a session is already starting")
	}
	m.creating = true
	m.overlay = OverlayNone
	m.appendNotice("resume", "resuming session "+id)
	return m, m.switchSessionCmd(id, true)
}

// listSessionsCmd reads the stored sessions off the update loop.
func (m *Model) listSessionsCmd() tea.Cmd {
	home := m.baseConfig.Home
	return func() tea.Msg {
		summaries, err := journal.ListSessions(home, 0)
		return sessionsLoadedMsg{summaries: summaries, err: err}
	}
}

// runModelCommand shows or changes the model id on the current route.
func (m *Model) runModelCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		return m, m.noticeCmd("model: " + m.currentProvider() + "/" + m.currentModel())
	}
	if m.busy {
		return m, m.noticeCmd("a turn is still running; ctrl+c cancels it")
	}
	if m.session == nil {
		return m, m.noticeCmd("no session is open")
	}
	model := strings.TrimSpace(args[0])
	if err := m.session.SetModel(model); err != nil {
		m.appendError("model: " + err.Error())
		return m, m.noticeCmd("model: " + err.Error())
	}
	m.baseConfig.Model = model
	m.appendNotice("model", "model set to "+model)
	return m, m.refreshStatusCmd()
}

// runProviderCommand shows or switches the model route.
func (m *Model) runProviderCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		return m, m.noticeCmd(m.routeDescription())
	}
	switch strings.ToLower(args[0]) {
	case "remote":
		return m.switchToRemote()
	case "local":
		return m.switchToLocal()
	}
	return m, m.noticeCmd("usage: /provider [local|remote]")
}

// routeDescription is the one-line current-route summary.
func (m *Model) routeDescription() string {
	if m.route == RouteLocal {
		health := "unknown"
		if m.health.checked {
			health = "down"
			if m.health.up {
				health = "up"
			}
		}
		return fmt.Sprintf("route: local %s (%s) model %s", m.localBaseURL, health, m.currentModel())
	}
	return fmt.Sprintf("route: remote %s/%s", m.currentProvider(), m.currentModel())
}

// switchToRemote binds the configured remote route.
func (m *Model) switchToRemote() (tea.Model, tea.Cmd) {
	if m.busy {
		return m, m.noticeCmd("a turn is still running; ctrl+c cancels it")
	}
	if m.creating || m.session == nil {
		return m, m.noticeCmd("the session is not ready")
	}
	spec := m.remoteRouteSpec()
	if err := m.session.BindRoute(spec); err != nil {
		m.appendError("route: " + err.Error())
		return m, m.noticeCmd("route: " + err.Error())
	}
	m.route = RouteRemote
	m.appendNotice("route", "route: remote "+spec.Provider+"/"+spec.Model)
	return m, m.refreshStatusCmd()
}

// switchToLocal binds the loopback local runtime route, using the newest live
// PID record when one exists.
func (m *Model) switchToLocal() (tea.Model, tea.Cmd) {
	if m.busy {
		return m, m.noticeCmd("a turn is still running; ctrl+c cancels it")
	}
	if m.creating || m.session == nil {
		return m, m.noticeCmd("the session is not ready")
	}
	if err := m.bindLocalRoute(); err != nil {
		m.appendError("route: " + err.Error())
		return m, m.noticeCmd("route: " + err.Error())
	}
	m.appendNotice("route", "route: local "+m.localBaseURL+" model "+m.currentModel())
	return m, tea.Batch(m.refreshStatusCmd(), m.healthProbeCmd())
}

// bindLocalRoute binds the local route from the live record (or the configured
// base URL when no record is readable).
func (m *Model) bindLocalRoute() error {
	if m.session == nil {
		return fmt.Errorf("no session is open")
	}
	baseURL := m.localBaseURL
	model := m.currentModel()
	record, recordErr := m.rt.latestLiveRecord()
	if record != nil {
		if strings.TrimSpace(record.BaseURL) != "" {
			baseURL = record.BaseURL
		}
		if strings.TrimSpace(record.Alias) != "" {
			model = record.Alias
		}
	}
	if strings.TrimSpace(baseURL) == "" {
		if recordErr != nil {
			return fmt.Errorf("%v; start it with /local start", recordErr)
		}
		return fmt.Errorf("no live local runtime; start it with /local start")
	}
	spec := m.rt.localRouteSpec(baseURL, model, record)
	if err := m.session.BindRoute(spec); err != nil {
		return err
	}
	m.route = RouteLocal
	m.localBaseURL = baseURL
	return nil
}

// runLocalCommand controls the loopback local runtime.
func (m *Model) runLocalCommand(args []string) (tea.Model, tea.Cmd) {
	action := "status"
	if len(args) == 1 {
		action = strings.ToLower(args[0])
	}
	if m.localBusy {
		return m, m.noticeCmd("a local-runtime action is already running")
	}
	switch action {
	case "status":
		m.localBusy = true
		return m, m.localStatusCmd()
	case "start":
		m.localBusy = true
		m.appendNotice("local", "starting the local runtime (pinned smoke model, CPU build); progress follows")
		return m, m.localStartCmd()
	case "stop":
		m.localBusy = true
		m.appendNotice("local", "stopping the recorded local runtime")
		return m, m.localStopCmd()
	}
	return m, m.noticeCmd("usage: /local [start|stop|status]")
}

// runCompactCommand runs one manual compaction over the open session.
func (m *Model) runCompactCommand(args []string) (tea.Model, tea.Cmd) {
	if m.busy {
		return m, m.noticeCmd("a turn is still running; ctrl+c cancels it")
	}
	if m.creating || m.session == nil {
		return m, m.noticeCmd("the session is not ready")
	}
	dryRun := len(args) == 1 && args[0] == "--dry-run"
	session := m.session
	m.appendNotice("compact", "compacting the model-visible surface into a checkpoint")
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		report, err := session.Compact(ctx, chat.CompactRunOptions{DryRun: dryRun})
		return compactDoneMsg{report: report, dryRun: dryRun, err: err}
	}
}

// runMemoryCommand reads the attached living-memory store.
func (m *Model) runMemoryCommand(args []string) (tea.Model, tea.Cmd) {
	if m.session == nil {
		return m, m.noticeCmd("no session is open")
	}
	store := m.session.Memory()
	if store == nil {
		m.appendError("no living-memory store attached; pass --memory-db or use a home with memory.sqlite3")
		return m, m.noticeCmd("no memory store attached")
	}
	sessionID := m.session.SessionID()
	action := "stats"
	if len(args) > 0 {
		action = strings.ToLower(args[0])
	}
	copiedArgs := append([]string(nil), args...)
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return readMemory(ctx, store, sessionID, action, copiedArgs)
	}
}

// readMemory executes one /memory read and formats its result.
func readMemory(ctx context.Context, store *memory.Store, sessionID, action string, args []string) memoryResultMsg {
	switch action {
	case "stats":
		counts, err := store.Stats(ctx)
		if err != nil {
			return memoryResultMsg{title: "memory stats", err: err}
		}
		return memoryResultMsg{title: "memory stats", lines: formatMemoryStats(counts)}
	case "search":
		query := strings.Join(args[1:], " ")
		result, err := store.Search(ctx, memory.SearchOptions{Query: query, Limit: 8})
		if err != nil {
			return memoryResultMsg{title: "memory search", err: err}
		}
		return memoryResultMsg{title: "memory search: " + query, lines: formatMemorySearch(result)}
	case "timeline":
		limit := 10
		if len(args) == 2 {
			if parsed, err := parsePositiveInt(args[1]); err == nil {
				limit = parsed
			}
		}
		entries, err := store.List(ctx, memory.ListOptions{Limit: limit})
		if err != nil {
			return memoryResultMsg{title: "memory timeline", err: err}
		}
		return memoryResultMsg{title: "memory timeline", lines: formatMemoryTimeline(entries)}
	case "get":
		id, err := parseInt64(args[1])
		if err != nil {
			return memoryResultMsg{title: "memory get", err: fmt.Errorf("invalid memory id %q", args[1])}
		}
		result, err := store.Get(ctx, id)
		if err != nil {
			return memoryResultMsg{title: "memory get", err: err}
		}
		return memoryResultMsg{title: "memory get #" + args[1], lines: formatMemoryGet(result)}
	case "board":
		board, err := store.Board(ctx, sessionID)
		if err != nil {
			return memoryResultMsg{title: "memory board", err: err}
		}
		return memoryResultMsg{title: "memory board", lines: formatMemoryBoard(board)}
	default:
		return memoryResultMsg{title: "memory", err: fmt.Errorf("unknown memory action %q", action)}
	}
}

// appendHistoryEvent projects one replayed committed row onto the transcript.
func (m *Model) appendHistoryEvent(event chat.HistoryEvent) {
	at := time.UnixMilli(event.At)
	if event.At == 0 {
		at = m.now()
	}
	switch event.Kind {
	case chat.HistoryUser:
		m.transcript.Append(Entry{Kind: EntryUser, Detail: "you", Text: event.Text, At: at})
	case chat.HistoryAssistant:
		m.transcript.Append(Entry{Kind: EntryAssistant, Detail: "lin", Text: event.Text, At: at})
	case chat.HistoryThinking:
		m.transcript.Append(Entry{Kind: EntryThinking, Detail: "thinking", Text: event.Text, At: at})
	case chat.HistoryToolCall:
		if event.CallID != "" {
			m.callNames[event.CallID] = event.Name
		}
		m.transcript.Append(Entry{
			Kind:   EntryToolCall,
			Name:   event.Name,
			Detail: summarizeToolArguments(event.Arguments),
			At:     at,
		})
	case chat.HistoryToolResult:
		m.transcript.Append(Entry{
			Kind:    EntryToolResult,
			Name:    event.Name,
			Detail:  "completed",
			Text:    event.Text,
			IsError: event.IsError,
			At:      at,
		})
	case chat.HistoryCompaction:
		m.transcript.Append(Entry{Kind: EntryCompaction, Detail: event.Detail, Text: event.Text, At: at})
	case chat.HistoryError:
		m.transcript.Append(Entry{Kind: EntryError, Detail: "error", Text: event.Text, IsError: true, At: at})
	}
}

// summarizeToolInput renders a tool call's projected input for the transcript
// marker line.
func summarizeToolInput(input any) string {
	if input == nil {
		return ""
	}
	var text string
	switch typed := input.(type) {
	case string:
		text = typed
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			text = fmt.Sprintf("%v", typed)
		} else {
			text = string(encoded)
		}
	}
	return truncateDisplay(SanitizeTerminalLine(text), 160)
}

// summarizeToolArguments renders raw tool argument JSON for the transcript
// marker line.
func summarizeToolArguments(arguments string) string {
	return truncateDisplay(SanitizeTerminalLine(arguments), 160)
}

// parsePositiveInt parses a positive integer argument.
func parsePositiveInt(text string) (int, error) {
	value, err := parseInt64(text)
	if err != nil || value <= 0 || value > 1000 {
		return 0, fmt.Errorf("invalid positive integer %q", text)
	}
	return int(value), nil
}

// parseInt64 parses a signed 64-bit integer argument.
func parseInt64(text string) (int64, error) {
	var value int64
	if _, err := fmt.Sscan(text, &value); err != nil {
		return 0, err
	}
	return value, nil
}

// minInt returns the smaller of two ints.
func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}
