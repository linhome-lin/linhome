package tui

import (
	"fmt"
	"strings"
	"time"
)

// The view is a fixed-height screen: one header line, the transcript window, the
// status line, a rule, the input lines, and one hint line. Rendering is plain
// text first (width maths run on unstyled strings) and styles are applied last, so
// wrapping never counts escape bytes.

// render builds the complete screen content.
func (m *Model) render() string {
	if !m.ready {
		return "lin tui — starting..."
	}
	width := m.width
	if width < 24 {
		width = 24
	}
	height := m.height
	if height < 8 {
		height = 8
	}
	inputLines := m.renderInputLines(width)
	inputRows := len(inputLines)
	transcriptHeight := height - 4 - inputRows
	if transcriptHeight < 1 {
		transcriptHeight = 1
	}
	m.viewportRows = transcriptHeight

	var body []string
	switch m.overlay {
	case OverlayHelp:
		body = m.renderHelp(width, transcriptHeight)
	case OverlaySessions:
		body = m.renderPicker(width, transcriptHeight)
	default:
		body = m.renderTranscript(width, transcriptHeight)
	}
	lines := make([]string, 0, height)
	lines = append(lines, m.renderHeader(width))
	lines = append(lines, body...)
	lines = append(lines, m.renderStatusLine(width))
	lines = append(lines, m.styles.rule.Render(strings.Repeat("─", width)))
	lines = append(lines, inputLines...)
	lines = append(lines, m.renderHintLine(width))
	for len(lines) < height {
		lines = append(lines, "")
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return strings.Join(lines, "\n")
}

// renderHeader is the top identity line.
func (m *Model) renderHeader(width int) string {
	parts := []string{"lin " + m.opts.Version}
	if m.sessionID != "" {
		parts = append(parts, shortSessionID(m.sessionID))
	} else if m.creating {
		parts = append(parts, "opening session...")
	}
	parts = append(parts, m.currentProvider()+"/"+m.currentModel())
	if m.route == RouteLocal {
		parts = append(parts, "local")
	} else {
		parts = append(parts, "remote")
	}
	line := " " + strings.Join(parts, "  ·  ")
	return m.styles.header.Render(truncateDisplay(line, width))
}

// renderTranscript windows the bounded transcript from the newest entry
// backwards, so a long history costs only what the screen shows. Scroll offset 0
// follows new output; a larger offset shows older lines.
func (m *Model) renderTranscript(width, height int) []string {
	entries := m.transcript.Entries()
	needed := height + m.scroll
	blocks := make([][]string, 0, 16)
	total := 0
	for index := len(entries) - 1; index >= 0 && total < needed; index-- {
		block := m.renderEntry(entries[index], width)
		blocks = append(blocks, block)
		total += len(block)
	}
	live := m.renderLive(width)
	total += len(live)
	lines := make([]string, 0, total)
	for index := len(blocks) - 1; index >= 0; index-- {
		lines = append(lines, blocks[index]...)
	}
	lines = append(lines, live...)
	maxScroll := len(lines) - height
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.scroll > maxScroll {
		m.scroll = maxScroll
	}
	if m.scroll == 0 {
		m.transcriptRows = maxScroll
	}
	end := len(lines) - m.scroll
	if end > len(lines) {
		end = len(lines)
	}
	start := end - height
	if start < 0 {
		start = 0
	}
	window := make([]string, 0, height)
	window = append(window, lines[start:end]...)
	for len(window) < height {
		window = append([]string{""}, window...)
	}
	if m.scroll > 0 {
		m.follow = false
	}
	return window
}

// renderEntry renders one committed transcript entry as styled lines.
func (m *Model) renderEntry(entry Entry, width int) []string {
	type markerSpec struct {
		label  string
		marker func(string) string
		body   func(string) string
	}
	spec := markerSpec{
		label:  "?",
		marker: renderWith(m.styles.overlayDim),
		body:   func(text string) string { return text },
	}
	switch entry.Kind {
	case EntryUser:
		spec = markerSpec{label: "you >", marker: renderWith(m.styles.userMarker), body: func(text string) string { return text }}
	case EntryAssistant:
		spec = markerSpec{label: "lin >", marker: renderWith(m.styles.assistantMarker), body: func(text string) string { return text }}
	case EntryThinking:
		spec = markerSpec{label: "think |", marker: renderWith(m.styles.thinkingMarker), body: renderWith(m.styles.thinkingText)}
	case EntryToolCall:
		spec = markerSpec{label: "tool >", marker: renderWith(m.styles.toolMarker), body: renderWith(m.styles.toolMarker)}
	case EntryToolResult:
		label := "  ok |"
		body := renderWith(m.styles.overlayDim)
		if entry.IsError {
			label = " err |"
			body = renderWith(m.styles.toolErrorText)
		}
		spec = markerSpec{label: label, marker: renderWith(m.styles.toolResultMarker), body: body}
	case EntryCompaction:
		spec = markerSpec{label: "-- compact |", marker: renderWith(m.styles.compactionMarker), body: renderWith(m.styles.compactionText)}
	case EntryNotice:
		spec = markerSpec{label: "-- info |", marker: renderWith(m.styles.noticeMarker), body: func(text string) string { return text }}
	case EntryError:
		spec = markerSpec{label: "!! error |", marker: renderWith(m.styles.errorMarker), body: renderWith(m.styles.errorText)}
	}
	label := spec.label
	if entry.Kind == EntryToolCall {
		if entry.Name != "" {
			label += " " + entry.Name
		}
		if entry.Detail != "" {
			label += " " + entry.Detail
		}
	} else if entry.Kind == EntryToolResult || entry.Kind == EntryCompaction || entry.Kind == EntryNotice {
		if entry.Detail != "" {
			label += " " + entry.Detail
		}
	}
	labelWidth := displayWidth(label)
	bodyWidth := width - labelWidth
	if bodyWidth < 12 {
		bodyWidth = 12
	}
	lines := make([]string, 0, 4)
	bodyLines := wrapDisplay(entry.Text, bodyWidth)
	if len(entry.Text) == 0 || (len(bodyLines) == 1 && bodyLines[0] == "") {
		lines = append(lines, spec.marker(label))
	} else {
		indent := spaces(labelWidth)
		for index, bodyLine := range bodyLines {
			if index == 0 {
				lines = append(lines, spec.marker(label)+" "+spec.body(bodyLine))
				continue
			}
			lines = append(lines, indent+" "+spec.body(bodyLine))
		}
	}
	return append(lines, "")
}

// renderLive renders the uncommitted stream buffers below the committed
// transcript.
func (m *Model) renderLive(width int) []string {
	if !m.busy {
		return nil
	}
	var lines []string
	if reasoning := m.streamReasoning.String(); reasoning != "" {
		entry := Entry{Kind: EntryThinking, Detail: "live", Text: reasoning}
		lines = append(lines, m.renderEntry(entry, width)...)
	}
	if text := m.streamText.String(); text != "" {
		entry := Entry{Kind: EntryAssistant, Detail: "streaming", Text: text + "▌"}
		lines = append(lines, m.renderEntry(entry, width)...)
	}
	return lines
}

// renderInputLines renders the editor, windowing logical lines around the cursor
// and scrolling horizontally when the cursor is past the visible width.
func (m *Model) renderInputLines(width int) []string {
	value := m.editor.Value()
	row, column := m.editor.CursorRowColumn()
	logical := strings.Split(value, "\n")
	const maxInputRows = 5
	start := 0
	if len(logical) > maxInputRows {
		if row >= maxInputRows {
			start = row - maxInputRows + 1
		}
	}
	end := start + maxInputRows
	if end > len(logical) {
		end = len(logical)
	}
	available := width - 5
	if available < 8 {
		available = 8
	}
	lines := make([]string, 0, end-start)
	for index := start; index < end; index++ {
		prefix := "  | "
		if index == start && start == 0 {
			prefix = "lin> "
		}
		text := logical[index]
		cursorHere := index == row
		before, cursor, after := text, "", ""
		if cursorHere {
			before, cursor, after = editorWindow(text, column, available)
		} else {
			before = truncateDisplay(text, available)
		}
		line := m.styles.prompt.Render(prefix) + before
		if cursorHere {
			cursorText := "|"
			if cursor != "" {
				cursorText = cursor
			}
			line += m.styles.cursorChar.Render(cursorText) + after
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		lines = append(lines, m.styles.prompt.Render("lin> ")+m.styles.cursorChar.Render("|"))
	}
	return lines
}

// editorWindow returns the visible text before the cursor, the rune under the
// cursor, and the visible text after it, horizontally scrolled so the cursor
// stays visible within available cells.
func editorWindow(text string, cursorColumn, available int) (before, cursor, after string) {
	runes := []rune(text)
	if cursorColumn < 0 {
		cursorColumn = 0
	}
	if cursorColumn > len(runes) {
		cursorColumn = len(runes)
	}
	// Start the window far enough left that the cursor fits with one cell for the
	// cursor itself.
	start := 0
	for start < cursorColumn && displayWidth(string(runes[start:cursorColumn])) > available-1 {
		start++
	}
	visible := runes[start:]
	end := len(visible)
	widthUsed := 0
	for index, character := range visible {
		next := widthUsed + runeWidth(character)
		if next > available {
			end = index
			break
		}
		widthUsed = next
	}
	visible = visible[:end]
	cursorOffset := cursorColumn - start
	if cursorOffset > len(visible) {
		cursorOffset = len(visible)
	}
	if cursorOffset < len(visible) {
		cursor = string(visible[cursorOffset])
		before = string(visible[:cursorOffset])
		after = string(visible[cursorOffset+1:])
		return before, cursor, after
	}
	return string(visible), "", ""
}

// renderStatusLine is the token/route/compaction/health line.
func (m *Model) renderStatusLine(width int) string {
	parts := make([]string, 0, 6)
	if m.statusKnown {
		tokens := m.status.PromptTokens
		if tokens == 0 {
			tokens = m.status.EstimatedTokens
		}
		if tokens > 0 && m.status.ContextWindow > 0 {
			parts = append(parts, fmt.Sprintf("ctx %s/%s %d%%",
				humanTokens(tokens), humanTokens(m.status.ContextWindow),
				percentOf(tokens, m.status.ContextWindow)))
		}
		if m.status.NextTurn > 0 {
			parts = append(parts, "turn "+itoa(m.status.NextTurn))
		}
		compaction := "compact: manual"
		if m.status.AutoCompact {
			compaction = fmt.Sprintf("compact: auto %d%%", int(m.status.CompactRatio*100))
		}
		if m.status.CompactionCount > 0 {
			compaction += " x" + itoa(m.status.CompactionCount)
		}
		parts = append(parts, compaction)
		if m.status.OverThreshold {
			parts = append(parts, "over threshold")
		}
		if m.status.MemoryAttached {
			parts = append(parts, "memory")
		}
	} else {
		parts = append(parts, "session starting")
	}
	if m.route == RouteLocal {
		health := "local: ?"
		switch {
		case m.health.checked && m.health.up:
			health = "local: up"
		case m.health.checked:
			health = "local: down"
		case m.localBaseURL != "":
			health = "local: probing"
		default:
			health = "local: not started"
		}
		parts = append(parts, health)
	}
	if m.busy {
		spinner := []string{"|", "/", "-", "\\"}[m.spinner%4]
		elapsed := time.Since(m.turnStarted)
		if m.now != nil {
			elapsed = m.now().Sub(m.turnStarted)
		}
		parts = append(parts, fmt.Sprintf("%s working %s", spinner, elapsed.Round(time.Second)))
	} else if m.creating {
		parts = append(parts, "opening session")
	} else if m.localBusy {
		parts = append(parts, "local runtime action")
	}
	if m.scroll > 0 {
		parts = append(parts, fmt.Sprintf("scrolled %d", m.scroll))
	}
	line := " " + strings.Join(parts, "  ·  ")
	return m.styles.status.Render(truncateDisplay(line, width))
}

// renderHintLine is the transient notice or the context-sensitive key hints.
func (m *Model) renderHintLine(width int) string {
	switch {
	case m.notice != "":
		return m.styles.notice.Render(truncateDisplay(" "+m.notice, width))
	case m.overlay == OverlayHelp:
		return m.styles.hint.Render(" esc close   up/down scroll   pgup/pgdn page")
	case m.overlay == OverlaySessions:
		return m.styles.hint.Render(" up/down select   enter resume   r refresh   esc close")
	case m.busy:
		return m.styles.hint.Render(" ctrl+c cancel   pgup/pgdn scroll   streaming")
	case m.creating:
		return m.styles.hint.Render(" opening the session...")
	case m.quitArmedAt != zeroTime():
		return m.styles.hint.Render(" ctrl+c again to quit   /quit")
	default:
		return m.styles.hint.Render(" enter send   alt+enter newline   /help   ctrl+c twice quits   pgup/pgdn scroll")
	}
}

// renderHelp renders the help overlay.
func (m *Model) renderHelp(width, height int) []string {
	all := helpLines()
	title := m.styles.overlayTitle.Render(truncateDisplay(" help — keybindings and commands", width))
	visible := height - 1
	if visible < 1 {
		visible = 1
	}
	if m.helpOffset > len(all)-visible {
		m.helpOffset = maxInt(len(all)-visible, 0)
	}
	if m.helpOffset < 0 {
		m.helpOffset = 0
	}
	lines := make([]string, 0, height)
	lines = append(lines, title)
	end := m.helpOffset + visible
	if end > len(all) {
		end = len(all)
	}
	for _, line := range all[m.helpOffset:end] {
		lines = append(lines, m.styles.overlayDim.Render(truncateDisplay(" "+line, width)))
	}
	return fitLines(lines, height)
}

// renderPicker renders the session picker overlay.
func (m *Model) renderPicker(width, height int) []string {
	title := fmt.Sprintf(" sessions — %d stored", len(m.picker.sessions))
	if m.picker.loading {
		title = " sessions — loading..."
	}
	lines := make([]string, 0, height)
	lines = append(lines, m.styles.overlayTitle.Render(truncateDisplay(title, width)))
	visible := height - 1
	if visible < 1 {
		visible = 1
	}
	if m.picker.err != "" {
		lines = append(lines, m.styles.errorText.Render(truncateDisplay(" "+m.picker.err, width)))
		return fitLines(lines, height)
	}
	if m.picker.cursor < m.picker.offset {
		m.picker.offset = m.picker.cursor
	}
	if m.picker.cursor >= m.picker.offset+visible {
		m.picker.offset = m.picker.cursor - visible + 1
	}
	end := m.picker.offset + visible
	if end > len(m.picker.sessions) {
		end = len(m.picker.sessions)
	}
	for index := m.picker.offset; index < end; index++ {
		summary := m.picker.sessions[index]
		selected := index == m.picker.cursor
		cursor := "  "
		if selected {
			cursor = "> "
		}
		row := cursor +
			padDisplay(truncateDisplay(summary.ID, 26), 26) + " " +
			padDisplay(truncateDisplay(summary.SessionTitle(), pickerTitleWidth(width)), pickerTitleWidth(width)) + " " +
			padDisplay(truncateDisplay(emptyAs(summary.Model, "-"), 18), 18) + " " +
			formatSessionTime(summary.UpdatedAt)
		row = truncateDisplay(row, width)
		if selected {
			lines = append(lines, m.styles.overlaySelected.Render(row))
		} else {
			lines = append(lines, m.styles.overlayLine.Render(row))
		}
	}
	return fitLines(lines, height)
}

// pickerTitleWidth allocates the title column of the session picker.
func pickerTitleWidth(width int) int {
	remaining := width - 2 - 26 - 18 - 16 - 3
	if remaining < 10 {
		return 10
	}
	return remaining
}

// formatSessionTime renders a session's last-updated timestamp.
func formatSessionTime(epochMillis int64) string {
	if epochMillis <= 0 {
		return "unknown"
	}
	return time.UnixMilli(epochMillis).Local().Format("2006-01-02 15:04")
}

// shortSessionID renders a session id compactly in the header.
func shortSessionID(id string) string {
	if len(id) <= 20 {
		return id
	}
	return id[:20] + "…"
}

// humanTokens renders a token count compactly.
func humanTokens(count int) string {
	switch {
	case count >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(count)/1_000_000)
	case count >= 10_000:
		return fmt.Sprintf("%.0fk", float64(count)/1_000)
	case count >= 1_000:
		return fmt.Sprintf("%.1fk", float64(count)/1_000)
	default:
		return itoa(count)
	}
}

// percentOf returns rounded integer percentage, bounded to 0..100.
func percentOf(value, total int) int {
	if total <= 0 {
		return 0
	}
	percent := (value*100 + total/2) / total
	if percent > 100 {
		return 100
	}
	if percent < 0 {
		return 0
	}
	return percent
}

// zeroTime returns the zero time; it exists to make hint conditions readable.
func zeroTime() time.Time { return time.Time{} }
