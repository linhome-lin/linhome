package tui

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/chat"
)

// Update is the single message loop: key input, the runner's committed event
// stream, and the asynchronous results of the TUI's own commands.
func (m *Model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	model, cmd := m.update(message)
	// The event pump is one outstanding read: every consumed sink message asks
	// for the next one. The flag keeps tests (which feed messages directly) from
	// starting a pump that would block on an empty queue.
	if m.pumpActive && isSinkMessage(message) {
		cmd = tea.Batch(cmd, waitForEvent(m.queue))
	}
	return model, cmd
}

// update is the message dispatch behind Update.
func (m *Model) update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.WindowSizeMsg:
		m.width = message.Width
		m.height = message.Height
		m.ready = m.width > 0 && m.height > 0
		return m, nil
	case tea.KeyPressMsg:
		return m.handleKey(message)
	case tea.PasteMsg:
		// Bracketed paste: insert verbatim, never submit. This is what makes a
		// pasted multi-line prompt safe.
		if m.overlay == OverlayNone {
			m.editor.Insert(message.Content)
			m.history.ResetCursor()
		}
		return m, nil
	case tea.InterruptMsg:
		return m.handleCtrlC()
	case tickMsg:
		return m.handleTick(message)
	case noticeTimeoutMsg:
		if !m.noticeAt.After(message.at) {
			m.notice = ""
		}
		return m, nil
	case sessionEventMsg:
		m.sessionID = message.SessionID
		return m, nil
	case turnStartMsg:
		// submit already marked the turn busy; the committed event is only an
		// acknowledgement. Re-setting it here would fight the terminal turnDone
		// message when the event stream and the turn goroutine interleave.
		return m, nil
	case stepStartMsg:
		m.streamText.Reset()
		m.streamReasoning.Reset()
		return m, nil
	case stepEndMsg:
		m.streamText.Reset()
		m.streamReasoning.Reset()
		return m, m.refreshStatusCmd()
	case turnEndMsg:
		return m, m.refreshStatusCmd()
	case thinkingMsg:
		m.streamReasoning.Reset()
		if message.Text != "" {
			m.transcript.Append(Entry{Kind: EntryThinking, Detail: "thinking", Text: message.Text, At: m.now()})
		}
		return m, nil
	case textMsg:
		m.streamText.Reset()
		if message.Text != "" {
			m.transcript.Append(Entry{Kind: EntryAssistant, Detail: "lin", Text: message.Text, At: m.now()})
		}
		return m, nil
	case toolCallMsg:
		m.streamText.Reset()
		m.streamReasoning.Reset()
		if message.CallID != "" {
			m.callNames[message.CallID] = message.Tool
		}
		m.transcript.Append(Entry{
			Kind:   EntryToolCall,
			Name:   message.Tool,
			Detail: summarizeToolInput(message.Input),
			At:     m.now(),
		})
		return m, nil
	case toolResultMsg:
		name := m.callNames[message.CallID]
		if name == "" {
			name = message.CallID
		}
		m.transcript.Append(Entry{
			Kind:    EntryToolResult,
			Name:    name,
			Detail:  message.Status,
			Text:    message.Result,
			IsError: message.Status == "error",
			At:      m.now(),
		})
		return m, m.refreshStatusCmd()
	case finalMsg:
		// The committed text/thinking events already painted the answer; the
		// final event only settles the turn. turnDoneMsg handles the outcome.
		return m, nil
	case sinkErrorMsg:
		m.appendError(message.Message)
		return m, nil
	case streamDeltaMsg:
		m.appendDelta(message)
		return m, nil
	case compactionEventMsg:
		m.appendCompactionReport(message.Report)
		return m, m.refreshStatusCmd()
	case sessionReadyMsg:
		return m.handleSessionReady(message)
	case turnDoneMsg:
		return m.handleTurnDone(message)
	case statusMsg:
		m.status = message.status
		m.statusKnown = true
		m.route = RouteRemote
		if message.status.Local {
			m.route = RouteLocal
		}
		return m, nil
	case sessionsLoadedMsg:
		return m.handleSessionsLoaded(message)
	case compactDoneMsg:
		return m.handleCompactDone(message)
	case memoryResultMsg:
		return m.handleMemoryResult(message)
	case localActionResultMsg:
		return m.handleLocalActionResult(message)
	case localProgressMsg:
		m.notice = SanitizeTerminalLine(message.text)
		m.noticeAt = m.now()
		return m, nil
	case localHealthMsg:
		m.health = localHealthState{checked: true, up: message.up, detail: message.detail, at: message.at}
		if message.baseURL != "" {
			m.localBaseURL = message.baseURL
		}
		return m, nil
	}
	return m, nil
}

// isSinkMessage reports whether a message came from the runner's committed (or
// live) event stream, i.e. whether the pump must be re-armed after it.
func isSinkMessage(message tea.Msg) bool {
	switch message.(type) {
	case sessionEventMsg, turnStartMsg, stepStartMsg, stepEndMsg, turnEndMsg,
		thinkingMsg, textMsg, toolCallMsg, toolResultMsg, finalMsg, sinkErrorMsg,
		streamDeltaMsg, compactionEventMsg:
		return true
	}
	return false
}

// handleSessionReady installs a created or resumed session and paints its
// replayed committed history.
func (m *Model) handleSessionReady(message sessionReadyMsg) (tea.Model, tea.Cmd) {
	m.creating = false
	if message.err != nil {
		m.session = nil
		m.appendError("session: " + message.err.Error())
		return m, m.noticeCmd("session failed: " + message.err.Error())
	}
	m.session = message.session
	m.sessionID = message.sessionID
	m.transcript.Reset()
	m.callNames = make(map[string]string)
	for _, event := range chat.HistoryFromEvents(message.session.Events()) {
		m.appendHistoryEvent(event)
	}
	if message.resumed {
		m.appendNotice("resumed", "resumed session "+message.sessionID)
	} else {
		m.appendNotice("session", "new session "+message.sessionID)
	}
	commands := []tea.Cmd{m.refreshStatusCmd()}
	if m.route == RouteLocal {
		if err := m.bindLocalRoute(); err != nil {
			m.appendError("local route: " + err.Error())
		}
	}
	if m.localBaseURL != "" {
		commands = append(commands, m.healthProbeCmd())
	}
	return m, tea.Batch(commands...)
}

// handleTurnDone settles one finished turn.
func (m *Model) handleTurnDone(message turnDoneMsg) (tea.Model, tea.Cmd) {
	m.busy = false
	m.turnCancel = nil
	m.streamText.Reset()
	m.streamReasoning.Reset()
	switch {
	case message.err != nil:
		m.appendError(message.err.Error())
	case message.outcome.Err != nil:
		if reasonKind(message.outcome.Reason) == "aborted" || errors.Is(message.outcome.Err, context.Canceled) {
			m.appendNotice("cancelled", "turn cancelled")
		} else {
			m.appendError(message.outcome.Err.Error())
		}
	case !message.outcome.Completed:
		m.appendError("turn ended without completing (" + reasonKind(message.outcome.Reason) + ")")
	}
	commands := []tea.Cmd{m.refreshStatusCmd()}
	if m.route == RouteLocal {
		commands = append(commands, m.healthProbeCmd())
	}
	return m, tea.Batch(commands...)
}

// handleTick advances the clock, the spinner, the local health probe, and the
// sink-backlog warning.
func (m *Model) handleTick(message tickMsg) (tea.Model, tea.Cmd) {
	m.spinner++
	commands := []tea.Cmd{m.tickCmd()}
	if dropped := m.sink.Dropped(); dropped > 0 {
		m.appendNotice("backlog", "the view fell behind: dropped "+itoa(int(dropped))+" stream events (the journal is intact)")
	}
	if m.route == RouteLocal && !m.busy && m.localBaseURL != "" {
		if !m.health.checked || message.at.Sub(m.health.at) >= m.opts.HealthInterval {
			commands = append(commands, m.healthProbeCmd())
		}
	}
	return m, tea.Batch(commands...)
}

// handleSessionsLoaded paints the session picker.
func (m *Model) handleSessionsLoaded(message sessionsLoadedMsg) (tea.Model, tea.Cmd) {
	m.picker.loading = false
	m.picker.sessions = message.summaries
	m.picker.cursor = 0
	m.picker.offset = 0
	if message.err != nil {
		m.picker.err = message.err.Error()
		return m, nil
	}
	if len(message.summaries) == 0 {
		m.picker.err = "no stored sessions under " + m.baseConfig.Home
	}
	return m, nil
}

// handleCompactDone paints a manual compaction result.
func (m *Model) handleCompactDone(message compactDoneMsg) (tea.Model, tea.Cmd) {
	if message.err != nil {
		m.appendError("compaction: " + message.err.Error())
		return m, m.refreshStatusCmd()
	}
	report := message.report
	if report == nil {
		m.appendError("compaction: no report")
		return m, m.refreshStatusCmd()
	}
	m.appendCompactionReport(report)
	return m, m.refreshStatusCmd()
}

// handleMemoryResult paints one memory read.
func (m *Model) handleMemoryResult(message memoryResultMsg) (tea.Model, tea.Cmd) {
	if message.err != nil {
		m.appendError("memory: " + message.err.Error())
		return m, nil
	}
	body := strings.Join(message.lines, "\n")
	m.transcript.Append(Entry{Kind: EntryNotice, Detail: message.title, Text: body, At: m.now()})
	return m, nil
}

// handleLocalActionResult paints one local-runtime command result and adopts a
// started server as the current local route.
func (m *Model) handleLocalActionResult(message localActionResultMsg) (tea.Model, tea.Cmd) {
	m.localBusy = false
	if message.err != nil {
		m.appendError(message.title + ": " + message.err.Error())
		return m, nil
	}
	body := strings.Join(message.lines, "\n")
	m.transcript.Append(Entry{Kind: EntryNotice, Detail: message.title, Text: body, At: m.now()})
	commands := []tea.Cmd{}
	if message.action == "stop" {
		m.health = localHealthState{checked: true, up: false, detail: "the local runtime was stopped", at: m.now()}
	}
	if message.record != nil && message.record.BaseURL != "" {
		m.localBaseURL = message.record.BaseURL
		m.health = localHealthState{}
		if m.route == RouteLocal && m.session != nil {
			if err := m.bindLocalRoute(); err != nil {
				m.appendError("local route: " + err.Error())
			}
		}
		commands = append(commands, m.healthProbeCmd())
	}
	return m, tea.Batch(commands...)
}

// handleKey dispatches one key press.
func (m *Model) handleKey(message tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := message.Key()
	if isCtrlKey(key, 'c') {
		return m.handleCtrlC()
	}
	if isCtrlKey(key, 'd') {
		return m.handleCtrlD()
	}
	if m.overlay != OverlayNone {
		return m.handleOverlayKey(key)
	}
	switch {
	case isCtrlKey(key, 'l'):
		m.transcript.Reset()
		return m, m.noticeCmd("transcript view cleared (journal unchanged)")
	case isCtrlKey(key, 'a'):
		m.editor.MoveHome()
		return m, nil
	case isCtrlKey(key, 'e'):
		m.editor.MoveEnd()
		return m, nil
	case isCtrlKey(key, 'u'):
		m.editor.KillToStart()
		return m, nil
	case isCtrlKey(key, 'k'):
		m.editor.KillToEnd()
		return m, nil
	case isCtrlKey(key, 'w'):
		m.editor.DeleteWordBefore()
		return m, nil
	case isCtrlKey(key, 'j'):
		m.editor.InsertNewline()
		return m, nil
	}
	switch key.Code {
	case tea.KeyPgUp:
		m.scrollBy(m.pageRows())
		return m, nil
	case tea.KeyPgDown:
		m.scrollBy(-m.pageRows())
		return m, nil
	case tea.KeyHome:
		m.follow = false
		// Jump past the end; the next render clamps to the real top.
		m.scroll = 1 << 29
		return m, nil
	case tea.KeyEnd:
		m.follow = true
		m.scroll = 0
		return m, nil
	case tea.KeyTab:
		if completed, ok := CompleteCommand(m.editor.Value()); ok {
			m.editor.SetValue(completed)
		}
		return m, nil
	case tea.KeyEscape:
		if strings.TrimSpace(m.editor.Value()) != "" {
			m.editor.Clear()
			return m, nil
		}
		m.notice = ""
		return m, nil
	case tea.KeyEnter, tea.KeyKpEnter:
		if key.Mod.Contains(tea.ModAlt) || key.Mod.Contains(tea.ModShift) || key.Mod.Contains(tea.ModCtrl) {
			m.editor.InsertNewline()
			return m, nil
		}
		return m.submit()
	case tea.KeyBackspace:
		m.editor.Backspace()
		m.history.ResetCursor()
		return m, nil
	case tea.KeyDelete:
		m.editor.DeleteForward()
		return m, nil
	case tea.KeyLeft:
		if key.Mod.Contains(tea.ModCtrl) || key.Mod.Contains(tea.ModAlt) {
			m.editor.MoveWordLeft()
		} else {
			m.editor.MoveLeft()
		}
		return m, nil
	case tea.KeyRight:
		if key.Mod.Contains(tea.ModCtrl) || key.Mod.Contains(tea.ModAlt) {
			m.editor.MoveWordRight()
		} else {
			m.editor.MoveRight()
		}
		return m, nil
	case tea.KeyUp:
		if m.editor.MoveRowUp() {
			return m, nil
		}
		if recalled, ok := m.history.Up(m.editor.Value()); ok {
			m.editor.SetValue(recalled)
		}
		return m, nil
	case tea.KeyDown:
		if m.editor.MoveRowDown() {
			return m, nil
		}
		if recalled, ok := m.history.Down(); ok {
			m.editor.SetValue(recalled)
		}
		return m, nil
	}
	if key.Text != "" && !key.Mod.Contains(tea.ModCtrl) && !key.Mod.Contains(tea.ModAlt) {
		m.editor.Insert(key.Text)
		m.history.ResetCursor()
		return m, nil
	}
	if key.Code == tea.KeySpace {
		m.editor.InsertRune(' ')
	}
	return m, nil
}

// handleOverlayKey routes keys to the open overlay.
func (m *Model) handleOverlayKey(key tea.Key) (tea.Model, tea.Cmd) {
	switch m.overlay {
	case OverlayHelp:
		switch limit := len(helpLines()); key.Code {
		case tea.KeyEscape, tea.KeyEnter:
			m.overlay = OverlayNone
		case tea.KeyUp:
			m.helpOffset--
			if m.helpOffset < 0 {
				m.helpOffset = 0
			}
		case tea.KeyDown, tea.KeyPgDown:
			m.helpOffset++
			if m.helpOffset > limit-1 {
				m.helpOffset = maxInt(limit-1, 0)
			}
		case tea.KeyPgUp:
			m.helpOffset -= m.pageRows()
			if m.helpOffset < 0 {
				m.helpOffset = 0
			}
		case tea.KeyHome:
			m.helpOffset = 0
		}
		return m, nil
	case OverlaySessions:
		switch key.Code {
		case tea.KeyEscape:
			m.overlay = OverlayNone
			return m, nil
		case tea.KeyUp:
			m.movePicker(-1)
			return m, nil
		case tea.KeyDown:
			m.movePicker(1)
			return m, nil
		case tea.KeyPgUp:
			m.movePicker(-m.pickerPageSize())
			return m, nil
		case tea.KeyPgDown:
			m.movePicker(m.pickerPageSize())
			return m, nil
		case tea.KeyEnter, tea.KeyKpEnter:
			selected, ok := m.picker.selected()
			if !ok {
				return m, nil
			}
			m.overlay = OverlayNone
			return m.resumeSession(selected.ID)
		}
		if key.Text == "r" || key.Text == "R" {
			m.picker.loading = true
			return m, m.listSessionsCmd()
		}
		return m, nil
	}
	m.overlay = OverlayNone
	return m, nil
}

// handleCtrlC cancels a running turn, or asks for a second press before quitting
// when idle. It never quits while a turn is in flight: the journal is not left
// half written by a quit.
func (m *Model) handleCtrlC() (tea.Model, tea.Cmd) {
	if m.busy {
		if m.turnCancel != nil {
			m.turnCancel()
		}
		return m, m.noticeCmd("cancelling the running turn")
	}
	if m.creating {
		return m, m.noticeCmd("the session is still starting")
	}
	if m.overlay != OverlayNone {
		m.overlay = OverlayNone
		return m, nil
	}
	now := m.now()
	if !m.quitArmedAt.IsZero() && now.Sub(m.quitArmedAt) <= 2*time.Second {
		return m.quit()
	}
	m.quitArmedAt = now
	return m, m.noticeCmd("press ctrl+c again to quit, or type /quit")
}

// handleCtrlD quits on an empty input, shell-style; otherwise it deletes the
// character under the cursor.
func (m *Model) handleCtrlD() (tea.Model, tea.Cmd) {
	if !m.busy && strings.TrimSpace(m.editor.Value()) == "" {
		return m.quit()
	}
	m.editor.DeleteForward()
	return m, nil
}

// quit closes the session deterministically and ends the program.
func (m *Model) quit() (tea.Model, tea.Cmd) {
	if m.quitting {
		return m, tea.Quit
	}
	m.quitting = true
	if m.turnCancel != nil {
		m.turnCancel()
		m.turnCancel = nil
	}
	if m.session != nil {
		_ = m.session.Close()
		m.session = nil
	}
	m.rt.close()
	return m, tea.Quit
}

// noticeCmd shows a transient notice that expires after noticeLifetime.
func (m *Model) noticeCmd(text string) tea.Cmd {
	expiry := m.setNotice(text)
	return expiry
}

// appendDelta appends one live delta to the bounded per-kind stream buffer.
func (m *Model) appendDelta(delta streamDeltaMsg) {
	switch delta.Kind {
	case chat.DeltaText:
		appendBounded(&m.streamText, delta.Text)
	case chat.DeltaReasoning:
		appendBounded(&m.streamReasoning, delta.Text)
	}
}

// appendCompactionReport paints one compaction transaction marker.
func (m *Model) appendCompactionReport(report *chat.CompactionReport) {
	if report == nil {
		return
	}
	switch {
	case report.Compaction != nil:
		outcome := report.Compaction
		detail := "compacted " + itoa(outcome.ShadowedTokenCount) + " tokens -> checkpoint"
		m.transcript.Append(Entry{Kind: EntryCompaction, Detail: detail, Text: outcome.Summary, At: m.now()})
	case report.Recovered != nil:
		m.transcript.Append(Entry{
			Kind:   EntryCompaction,
			Detail: "recovered " + report.Recovered.Action,
			Text:   "repaired an interrupted compaction bracket " + report.Recovered.CompactionID,
			At:     m.now(),
		})
	case report.NoOp:
		m.transcript.Append(Entry{
			Kind:   EntryCompaction,
			Detail: "no-op",
			Text:   report.NoOpReason,
			At:     m.now(),
		})
	}
}

// movePicker moves the session-picker cursor, keeping it in range.
func (m *Model) movePicker(delta int) {
	if len(m.picker.sessions) == 0 {
		return
	}
	m.picker.cursor += delta
	if m.picker.cursor < 0 {
		m.picker.cursor = 0
	}
	if m.picker.cursor >= len(m.picker.sessions) {
		m.picker.cursor = len(m.picker.sessions) - 1
	}
}

// scrollBy adjusts the transcript scroll offset (positive scrolls toward older
// lines).
func (m *Model) scrollBy(delta int) {
	m.scroll += delta
	maxScroll := m.transcriptRows
	if m.scroll > maxScroll {
		m.scroll = maxScroll
	}
	if m.scroll < 0 {
		m.scroll = 0
	}
	m.follow = m.scroll == 0
}

// pageRows is the transcript page height.
func (m *Model) pageRows() int {
	rows := m.viewportRows
	if rows <= 0 {
		rows = 10
	}
	return rows
}

// pickerPageSize is the session-picker page height.
func (m *Model) pickerPageSize() int {
	rows := m.height - 6
	if rows < 3 {
		rows = 3
	}
	return rows
}

// appendBounded appends to a live-stream buffer without growing it without
// bound: the committed events are authoritative, so a runaway stream can be
// truncated.
func appendBounded(builder *strings.Builder, text string) {
	const maxLiveBytes = 256 << 10
	if builder.Len()+len(text) > maxLiveBytes {
		return
	}
	builder.WriteString(text)
}

// isCtrlKey reports whether key is ctrl+letter (either case, no alt).
func isCtrlKey(key tea.Key, letter rune) bool {
	if !key.Mod.Contains(tea.ModCtrl) || key.Mod.Contains(tea.ModAlt) {
		return false
	}
	return unicode.ToLower(key.Code) == unicode.ToLower(letter)
}

// reasonKind extracts the durable turn reason kind for notices.
func reasonKind(reason any) string {
	typed, ok := reason.(map[string]any)
	if !ok {
		return "unknown"
	}
	kind, _ := typed["kind"].(string)
	if kind == "" {
		return "unknown"
	}
	return kind
}

// itoa is a tiny int-to-string helper for display strings.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var digits [20]byte
	index := len(digits)
	for value > 0 {
		index--
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		index--
		digits[index] = '-'
	}
	return string(digits[index:])
}

// maxInt returns the larger of two ints.
func maxInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}
