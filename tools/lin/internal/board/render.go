package board

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/linhome/lin/internal/tui"
)

// Layout constants. The screen is clamped to a minimum so the two panes always
// have a readable box; below 80 columns the panes stack vertically.
const (
	minBoardWidth       = 40
	minBoardHeight      = 14
	sideBySideMinWidth  = 80
	notesPaneTitle      = "Окно для тебя"
	minePaneTitle       = "Окно для меня"
	emptyPaneText       = "пока пусто"
	composerPrompt      = "заметка > "
	composerCursorGlyph = "▌"
)

// RenderOptions is everything one board frame is painted from. It is a value so
// the complete screen can be rendered deterministically in tests (fixed width,
// height, clock, and location) without a terminal.
type RenderOptions struct {
	// Version is the `lin` tool version shown in the identity line.
	Version string
	// StatePath is the state file path; the footer shows its base name.
	StatePath string
	// State is the loaded state; nil is treated as Default().
	State *State
	// StateExists reports whether the state file exists (footer hint).
	StateExists bool
	// StateErr, when non-empty, replaces the panes with an error screen.
	StateErr string
	// Now and Loc fix the clock and timezone used for availability and
	// timestamps. Zero Now means time.Now(); nil Loc means time.Local.
	Now time.Time
	Loc *time.Location
	// Composer, ComposerValue, and ComposerCursor describe the note input line
	// shown while Dima is writing a note.
	Composer       bool
	ComposerValue  string
	ComposerCursor int
	// Notice is a transient footer line (save result or error).
	Notice    string
	NoticeErr bool
	// Width and Height are the terminal dimensions; the output is exactly
	// Height lines and no line exceeds Width cells.
	Width  int
	Height int
	// NoColor forces plain rendering (NO_COLOR is handled by the model, which
	// passes !tui.ColorAllowed()).
	NoColor bool
	// Live is the M20 read-only journal snapshot in live mode; nil in the M19
	// snapshot-only board. LiveMode marks live mode even before the first read
	// arrives (identity line and live rows still paint). LiveErr is the latest
	// journal read error; the last good snapshot, when one exists, stays on
	// screen above the error line.
	Live     *LiveSnapshot
	LiveMode bool
	LiveErr  string
}

// Render builds one complete board frame: identity line, brain/availability
// status lines, a rule, the two panes (side by side at width >= 80, stacked
// below), an optional note composer line, and the footer. Every state string is
// terminal-sanitized before it reaches the screen.
func Render(options RenderOptions) string {
	width, height := options.Width, options.Height
	if width < minBoardWidth {
		width = minBoardWidth
	}
	if height < minBoardHeight {
		height = minBoardHeight
	}
	if options.Loc == nil {
		options.Loc = time.Local
	}
	if options.Now.IsZero() {
		options.Now = time.Now()
	}
	options.Width, options.Height = width, height
	styles := newBoardStyles(options.NoColor)

	if options.StateErr != "" {
		return renderErrorScreen(options, styles)
	}
	state := options.State
	if state == nil {
		state = Default()
	}

	lines := make([]string, 0, height)
	lines = append(lines, identityLine(options.Version, width, styles, options.LiveMode))
	brain := state.Brain
	if options.LiveMode {
		brain = liveEffectiveBrain(state, options.Live)
	}
	for _, line := range segmentLines(" brain: ", brainParts(brain), width, 2) {
		lines = append(lines, styles.value.Render(line))
	}
	availabilityText, busy := availabilityDisplay(state.Availability, options.Now, options.Loc)
	availabilityStyle := styles.availFree
	if busy {
		availabilityStyle = styles.availBusy
	}
	lines = append(lines, headerLine(availabilityText, width, 2, availabilityStyle)...)
	lines = append(lines, selfHeaderLines(state, options.Now, width, styles)...)
	lines = append(lines, styles.rule.Render(strings.Repeat("─", width)))

	composerRows := 0
	composer := ""
	if options.Composer {
		composerRows = 1
		composer = composerLine(options.ComposerValue, options.ComposerCursor, width, styles)
	}
	paneRows := height - len(lines) - composerRows - 1
	if paneRows < 4 {
		paneRows = 4
	}
	lines = append(lines, renderPanes(state, options, paneRows, styles)...)
	if options.Composer {
		lines = append(lines, composer)
	}
	footer := renderFooter(options, styles)
	if len(lines) > height-1 {
		lines = lines[:height-1]
	}
	for len(lines) < height-1 {
		lines = append(lines, "")
	}
	lines = append(lines, footer)
	return strings.Join(lines, "\n")
}

// identityLine is the top identity line; live mode appends "· live".
func identityLine(version string, width int, styles boardStyles, live bool) string {
	identity := " lin " + version + "  ·  board"
	if strings.TrimSpace(version) == "" {
		identity = " lin  ·  board"
	}
	if live {
		identity += "  ·  live"
	}
	return styles.identity.Render(tui.TruncateDisplay(identity, width))
}

// renderErrorScreen paints the state-error screen: the error replaces the panes
// and only reload/quit remain. Error text is terminal-sanitized.
func renderErrorScreen(options RenderOptions, styles boardStyles) string {
	width, height := options.Width, options.Height
	lines := make([]string, 0, height)
	lines = append(lines, identityLine(options.Version, width, styles, options.LiveMode))
	lines = append(lines, styles.errorHead.Render(tui.TruncateDisplay(" состояние: ошибка", width)))
	lines = append(lines, styles.rule.Render(strings.Repeat("─", width)))
	body := tui.SanitizeTerminal(options.StateErr)
	for _, part := range tui.WrapDisplay(body, width-2) {
		lines = append(lines, styles.errorText.Render(" "+tui.TruncateDisplay(part, width-1)))
	}
	footer := styles.hint.Render(tui.TruncateDisplay(" r повторить  ·  q выход", width))
	if len(lines) > height-1 {
		lines = lines[:height-1]
	}
	for len(lines) < height-1 {
		lines = append(lines, "")
	}
	lines = append(lines, footer)
	return strings.Join(lines, "\n")
}

// renderFooter is the transient notice, the composer hints, or the normal key
// hints (with the state file name and whether it exists yet). When the terminal
// is too narrow the normal hint first drops the "enter" alias and then the state
// file name, so the keys are never cut off.
func renderFooter(options RenderOptions, styles boardStyles) string {
	width := options.Width
	if options.Notice != "" {
		notice := tui.SanitizeTerminalLine(options.Notice)
		style := styles.notice
		if options.NoticeErr {
			style = styles.noticeErr
		}
		return style.Render(tui.TruncateDisplay(" "+notice, width))
	}
	if options.Composer {
		return styles.hint.Render(tui.TruncateDisplay(" enter сохранить  ·  esc отмена", width))
	}
	name := filepath.Base(options.StatePath)
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = StateFileName
	}
	stateLabel := " state: " + name
	if !options.StateExists {
		stateLabel += " (не создан)"
	}
	const (
		longHints  = "  ·  r обновить  ·  n/enter заметка  ·  q выход"
		shortHints = "  ·  r обновить  ·  n заметка  ·  q выход"
		onlyHints  = " r обновить  ·  n заметка  ·  q выход"
	)
	for _, candidate := range []string{stateLabel + longHints, stateLabel + shortHints, onlyHints} {
		if tui.DisplayWidth(candidate) <= width {
			return styles.hint.Render(candidate)
		}
	}
	return styles.hint.Render(tui.TruncateDisplay(onlyHints, width))
}

// selfSeverity levels order the optional M22 indicator emphasis: neutral, good,
// warn, bad. The text itself always carries the signal; color only emphasizes.
const (
	selfSeverityNeutral = iota
	selfSeverityGood
	selfSeverityWarn
	selfSeverityBad
)

// selfHeaderLines paints the M22 "Состояние Лина" header block: the compact
// effective self line ("Лин: ясность ●●●○ · нагрузка 62% · самочувствие ok ·
// настроение focused · самоотчёт 2 ч назад (устарел)") followed by a highlighted
// "! issue" line when an issue is set. With neither a self-report nor an auto
// suggestion it paints the honest "Лин: состояние не сообщалось" line. It
// returns one or more lines of at most width cells; every value is
// terminal-sanitized. No information is color-only, so NO_COLOR renders the
// same text without escapes.
func selfHeaderLines(state *State, now time.Time, width int, styles boardStyles) []string {
	effective := ResolveSelf(state)
	if effective.Source == "" || effective.Source == SelfSourceNone {
		return []string{styles.selfNone.Render(tui.TruncateDisplay(" Лин: состояние не сообщалось", width))}
	}
	style := styles.selfNeutral
	switch selfSeverity(effective, now) {
	case selfSeverityGood:
		style = styles.selfGood
	case selfSeverityWarn:
		style = styles.selfWarn
	case selfSeverityBad:
		style = styles.selfBad
	}
	lines := make([]string, 0, 5)
	for _, line := range segmentLines(" Лин: ", selfLineParts(effective, now), width, 3) {
		lines = append(lines, style.Render(tui.TruncateDisplay(line, width)))
	}
	if issue := FormatSelfIssue(effective); issue != "" {
		issueStyle := styles.selfIssue
		if effective.Health == SelfHealthError || effective.Clarity == SelfClarityOverloaded {
			issueStyle = styles.errorHead
		}
		lines = append(lines, headerLine(issue, width, 2, issueStyle)...)
	}
	return lines
}

// selfSeverity combines the displayed clarity/health/mood, an issue and
// staleness into the optional emphasis level. It never hides a value: the same
// words are rendered in NO_COLOR mode.
func selfSeverity(effective SelfEffective, now time.Time) int {
	severity := selfSeverityNeutral
	bump := func(level int) {
		if level > severity {
			severity = level
		}
	}
	switch effective.Clarity {
	case SelfClarityClear:
		bump(selfSeverityGood)
	case SelfClarityFoggy, SelfClarityStrained:
		bump(selfSeverityWarn)
	case SelfClarityOverloaded:
		bump(selfSeverityBad)
	}
	switch effective.Health {
	case SelfHealthOK:
		bump(selfSeverityGood)
	case SelfHealthDegraded:
		bump(selfSeverityWarn)
	case SelfHealthError:
		bump(selfSeverityBad)
	}
	switch effective.Mood {
	case SelfMoodCalm, SelfMoodFocused, SelfMoodHopeful, SelfMoodHappy:
		bump(selfSeverityGood)
	case SelfMoodTired, SelfMoodTense, SelfMoodSad:
		bump(selfSeverityWarn)
	}
	if strings.TrimSpace(effective.Issue) != "" {
		bump(selfSeverityWarn)
	}
	if SelfIsStale(effective, now) {
		bump(selfSeverityWarn)
	}
	return severity
}

// renderPanes lays out "Окно для тебя" (left/top) and "Окно для меня"
// (right/bottom). The result has exactly paneRows lines, each of plain width
// options.Width.
func renderPanes(state *State, options RenderOptions, paneRows int, styles boardStyles) []string {
	width := options.Width
	if width >= sideBySideMinWidth {
		leftWidth := width / 2
		rightWidth := width - 1 - leftWidth
		contentRows := paneRows - 2
		left := notesPane(state, options.Now, options.Loc, leftWidth-4, contentRows, styles)
		right := minePane(state, options, options.Now, options.Loc, rightWidth-4, contentRows, styles)
		leftBox := paneBox(notesTitle(state), left, leftWidth, styles)
		rightBox := paneBox(minePaneTitle, right, rightWidth, styles)
		rows := make([]string, 0, paneRows)
		for index := 0; index < paneRows; index++ {
			leftRow, rightRow := "", ""
			if index < len(leftBox) {
				leftRow = leftBox[index]
			}
			if index < len(rightBox) {
				rightRow = rightBox[index]
			}
			rows = append(rows, leftRow+" "+rightRow)
		}
		return rows
	}
	topRows := paneRows / 2
	if topRows < 3 {
		topRows = 3
	}
	bottomRows := paneRows - topRows
	if bottomRows < 3 {
		bottomRows = 3
		topRows = paneRows - bottomRows
		if topRows < 1 {
			topRows = 1
		}
	}
	top := paneBox(notesTitle(state), notesPane(state, options.Now, options.Loc, width-4, topRows-2, styles), width, styles)
	bottom := paneBox(minePaneTitle, minePane(state, options, options.Now, options.Loc, width-4, bottomRows-2, styles), width, styles)
	rows := make([]string, 0, topRows+bottomRows)
	rows = append(rows, top...)
	rows = append(rows, bottom...)
	if len(rows) > paneRows {
		rows = rows[:paneRows]
	}
	return rows
}

// notesTitle renders the "Окно для тебя" title, with the unread count when
// there is at least one unread note.
func notesTitle(state *State) string {
	title := notesPaneTitle
	if unread := UnreadCount(state.Notes); unread > 0 {
		title += fmt.Sprintf(" · непрочитано: %d", unread)
	}
	return title
}

// notesPane paints Dima's notes newest-first with an unread marker. Content rows
// are exactly rows lines of plain width inner.
func notesPane(state *State, now time.Time, loc *time.Location, inner, rows int, styles boardStyles) []string {
	if rows <= 0 {
		return nil
	}
	notes := sortedNotesNewestFirst(state.Notes)
	if len(notes) == 0 {
		return padContent([]string{styles.dim.Render(tui.PadDisplay(emptyPaneText, inner))}, rows, inner)
	}
	blocks := make([][]string, 0, len(notes))
	for _, note := range notes {
		blocks = append(blocks, noteBlock(note, now, loc, inner, styles))
	}
	more := func(hidden int) string {
		text := "…"
		if hidden > 0 {
			text = fmt.Sprintf("… ещё: %d", hidden)
		}
		return styles.dim.Render(tui.PadDisplay(text, inner))
	}
	return padContent(fitBlocks(blocks, rows, more), rows, inner)
}

// noteBlock paints one note: a marker/header row and the wrapped note text.
func noteBlock(note Note, now time.Time, loc *time.Location, inner int, styles boardStyles) []string {
	when := FormatWhen(note.CreatedAt, now, loc)
	from := tui.SanitizeTerminalLine(note.From)
	if from == "" {
		from = DefaultNoteFrom
	}
	rest := from
	if when != "" {
		rest = when + "  " + from
	}
	rest = tui.TruncateDisplay(rest, max(inner-2, 1))
	marker := "○"
	markerStyle := styles.read
	restStyle := styles.dim
	if !note.Read {
		marker = "●"
		markerStyle = styles.unread
		restStyle = styles.value
	}
	lines := make([]string, 0, 4)
	lines = append(lines, markerStyle.Render(marker)+" "+restStyle.Render(tui.PadDisplay(rest, inner-2)))
	text := strings.TrimSpace(tui.SanitizeTerminal(note.Text))
	if text != "" {
		textStyle := styles.value
		if note.Read {
			textStyle = styles.dim
		}
		for _, part := range tui.WrapDisplay(text, inner-2) {
			lines = append(lines, spaces(2)+textStyle.Render(tui.PadDisplay(tui.TruncateDisplay(part, inner-2), inner-2)))
		}
	}
	return lines
}

// minePane paints what Lin is doing now: current task, route, context/compaction
// status, the live journal block (M20), and the work log (newest-first). When
// the pane is short the bottom is cut with a "…" marker; the task/route/context
// and live facts stay at the top.
func minePane(state *State, options RenderOptions, now time.Time, loc *time.Location, inner, rows int, styles boardStyles) []string {
	if rows <= 0 {
		return nil
	}
	lines := make([]string, 0, rows+6)
	brain := state.Brain
	contextText := FormatContext(state.Context)
	if options.LiveMode {
		brain = liveEffectiveBrain(state, options.Live)
		contextText = FormatContext(liveEffectiveContext(state, options.Live))
		if contextText == "" {
			contextText = "unknown"
		}
	}
	lines = append(lines, labeledBlock("Сейчас:", state.Task, inner, styles)...)
	lines = append(lines, labeledBlock("Маршрут:", FormatRoute(brain), inner, styles)...)
	lines = append(lines, labeledBlock("Контекст:", contextText, inner, styles)...)
	if options.LiveMode {
		lines = append(lines, livePaneLines(options, now, loc, inner, styles)...)
	}
	if len(state.Worklog) == 0 {
		lines = append(lines, labeledBlock("Журнал работы:", emptyPaneText, inner, styles)...)
	} else {
		lines = append(lines, styles.label.Render(tui.PadDisplay("Журнал работы:", inner)))
		for _, entry := range sortedWorklogNewestFirst(state.Worklog) {
			lines = append(lines, worklogLines(entry, now, loc, inner, styles)...)
		}
	}
	lines = truncateFlat(lines, rows, inner, styles)
	return padContent(lines, rows, inner)
}

// livePaneLines paints the M20 live block in "Окно для меня": session title,
// last activity, current status/step/tool summary, compaction phase, and — when
// a read failed or no session was found — the explanatory line. The block is
// omitted entirely in snapshot-only mode.
func livePaneLines(options RenderOptions, now time.Time, loc *time.Location, inner int, styles boardStyles) []string {
	live := options.Live
	lines := make([]string, 0, 10)
	title := FormatLiveTitle(live)
	if title == "" {
		title = "—"
	}
	lines = append(lines, labeledBlock("Сессия:", title, inner, styles)...)
	activity := FormatLiveActivity(live, now, loc)
	if activity == "" {
		activity = "—"
	}
	lines = append(lines, labeledBlock("Активность:", activity, inner, styles)...)
	lines = append(lines, labeledBlock("Статус:", FormatLiveStatus(live), inner, styles)...)
	lines = append(lines, labeledBlock("Компакция:", FormatLiveCompaction(live, now, loc), inner, styles)...)
	switch {
	case strings.TrimSpace(options.LiveErr) != "":
		lines = append(lines, labeledBlock("Live:", "ошибка — "+strings.TrimSpace(options.LiveErr), inner, styles)...)
	case live != nil && !live.Found && strings.TrimSpace(live.Error) != "":
		lines = append(lines, labeledBlock("Live:", live.Error, inner, styles)...)
	}
	return lines
}

// labeledBlock renders "Label: value" wrapped inside inner cells, with
// continuation lines aligned under the value. An empty value renders as "—".
func labeledBlock(label, value string, inner int, styles boardStyles) []string {
	label = tui.SanitizeTerminalLine(label)
	value = tui.SanitizeTerminalLine(value)
	labelWidth := tui.DisplayWidth(label) + 1
	if labelWidth+4 > inner {
		combined := tui.TruncateDisplay(label+" "+value, inner)
		return []string{styles.value.Render(tui.PadDisplay(combined, inner))}
	}
	if value == "" {
		value = "—"
	}
	valueWidth := inner - labelWidth
	wrapped := tui.WrapDisplay(value, valueWidth)
	lines := make([]string, 0, len(wrapped))
	for index, part := range wrapped {
		padded := styles.value.Render(tui.PadDisplay(tui.TruncateDisplay(part, valueWidth), valueWidth))
		if index == 0 {
			lines = append(lines, styles.label.Render(label+" ")+padded)
		} else {
			lines = append(lines, spaces(labelWidth)+padded)
		}
	}
	return lines
}

// worklogLines renders one work-log entry: dim time, two spaces, wrapped text.
func worklogLines(entry WorklogEntry, now time.Time, loc *time.Location, inner int, styles boardStyles) []string {
	when := FormatWhen(entry.At, now, loc)
	if when == "" {
		when = "--:--"
	}
	when = tui.SanitizeTerminalLine(when)
	text := strings.TrimSpace(tui.SanitizeTerminal(entry.Text))
	if text == "" {
		return []string{styles.dim.Render(tui.PadDisplay(when, inner))}
	}
	prefixWidth := tui.DisplayWidth(when) + 2
	if prefixWidth > inner-8 {
		when = tui.TruncateDisplay(when, max(inner-10, 4))
		prefixWidth = tui.DisplayWidth(when) + 2
	}
	textWidth := inner - prefixWidth
	if textWidth < 4 {
		textWidth = 4
	}
	wrapped := tui.WrapDisplay(text, textWidth)
	lines := make([]string, 0, len(wrapped))
	for index, part := range wrapped {
		padded := styles.value.Render(tui.PadDisplay(tui.TruncateDisplay(part, textWidth), textWidth))
		if index == 0 {
			lines = append(lines, styles.dim.Render(when+"  ")+padded)
		} else {
			lines = append(lines, spaces(prefixWidth)+padded)
		}
	}
	return lines
}

// fitBlocks places whole blocks into rows lines, newest-first. If the next
// block does not fit, the marker reports how many blocks remain; if even the
// first block is taller than the pane, its prefix is shown and cut with the
// marker.
func fitBlocks(blocks [][]string, rows int, more func(hidden int) string) []string {
	if rows <= 0 {
		return nil
	}
	out := make([]string, 0, rows)
	for index, block := range blocks {
		if len(out)+len(block) <= rows {
			out = append(out, block...)
			continue
		}
		if len(out) == 0 {
			if rows == 1 {
				return []string{more(0)}
			}
			take := min(rows-1, len(block))
			out = append(out, block[:take]...)
			return append(out, more(0))
		}
		hidden := len(blocks) - index
		if len(out) >= rows {
			out = out[:rows-1]
		}
		return append(out, more(hidden))
	}
	return out
}

// truncateFlat keeps the top rows-1 lines of a flat section list and marks the
// cut with "…".
func truncateFlat(lines []string, rows, inner int, styles boardStyles) []string {
	if rows <= 0 {
		return nil
	}
	if len(lines) <= rows {
		return lines
	}
	if rows == 1 {
		return []string{styles.dim.Render(tui.PadDisplay("…", inner))}
	}
	out := append([]string(nil), lines[:rows-1]...)
	return append(out, styles.dim.Render(tui.PadDisplay("…", inner)))
}

// padContent trims or pads styled rows to count rows; padding rows are plain
// spaces of width inner.
func padContent(rows []string, count, inner int) []string {
	if count < 0 {
		count = 0
	}
	if len(rows) > count {
		rows = rows[:count]
	}
	for len(rows) < count {
		rows = append(rows, spaces(inner))
	}
	return rows
}

// paneBox draws a one-cell border around content rows. Each content row must
// already be styled with plain width width-4.
func paneBox(title string, content []string, width int, styles boardStyles) []string {
	lines := make([]string, 0, len(content)+2)
	lines = append(lines, boxTopLine(title, width, styles))
	for _, row := range content {
		lines = append(lines, styles.border.Render("│ ")+row+styles.border.Render(" │"))
	}
	lines = append(lines, boxBottomLine(width, styles))
	return lines
}

// boxTopLine builds "┌─ title ─────┐" of exactly width cells.
func boxTopLine(title string, width int, styles boardStyles) string {
	title = tui.SanitizeTerminalLine(title)
	title = tui.TruncateDisplay(title, max(width-5, 1))
	dashes := max(width-5-tui.DisplayWidth(title), 0)
	return styles.border.Render("┌─ ") +
		styles.paneTitle.Render(title) +
		styles.border.Render(" "+strings.Repeat("─", dashes)+"┐")
}

// boxBottomLine builds "└────┘" of exactly width cells.
func boxBottomLine(width int, styles boardStyles) string {
	return styles.border.Render("└" + strings.Repeat("─", max(width-2, 0)) + "┘")
}

// segmentLines lays out "prefix + part · part · ..." greedily, breaking before
// a part that does not fit and indenting continuation lines by two spaces; a
// part longer than the line is word-wrapped. It is used for the brain header so
// a narrow terminal breaks before "balance: ..." rather than in the middle of
// the amount. The result is plain text (the caller styles each line) and has at
// most maxLines entries, with the last one cut by "…" when text was dropped.
func segmentLines(prefix string, parts []string, width, maxLines int) []string {
	if width < 12 {
		width = 12
	}
	if maxLines < 1 {
		maxLines = 1
	}
	const indent = "  "
	lines := make([]string, 0, maxLines)
	current := prefix
	hasPart := false
	flush := func() {
		if strings.TrimSpace(current) != "" {
			lines = append(lines, current)
		}
	}
	addPart := func(raw string) {
		part := tui.SanitizeTerminalLine(raw)
		if part == "" {
			return
		}
		candidate := current
		if hasPart {
			candidate += " · " + part
		} else {
			candidate += part
		}
		if tui.DisplayWidth(candidate) <= width {
			current = candidate
			hasPart = true
			return
		}
		if hasPart {
			flush()
			current = indent
			hasPart = false
		}
		available := width - tui.DisplayWidth(current)
		if available < 8 {
			available = 8
		}
		for index, piece := range tui.WrapDisplay(part, available) {
			if index == 0 {
				current += piece
			} else {
				flush()
				current = indent + piece
			}
		}
		hasPart = true
	}
	for _, part := range parts {
		addPart(part)
	}
	if hasPart {
		flush()
	}
	if len(lines) == 0 {
		lines = append(lines, prefix)
	}
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		lines[maxLines-1] = tui.TruncateDisplay(lines[maxLines-1]+"…", width)
	}
	return lines
}

// headerLine wraps one status value to at most maxLines lines (width-1 cells,
// leaving the leading space) and styles every line. The last line is cut with
// "…" when the text is longer.
func headerLine(text string, width, maxLines int, style lipgloss.Style) []string {
	text = tui.SanitizeTerminalLine(text)
	wrapped := wrapCapped(text, width-1, maxLines)
	lines := make([]string, 0, len(wrapped))
	for _, part := range wrapped {
		lines = append(lines, style.Render(" "+part))
	}
	return lines
}

// wrapCapped wraps text to width and keeps at most maxLines lines, marking the
// cut on the last kept line.
func wrapCapped(text string, width, maxLines int) []string {
	if width < 8 {
		width = 8
	}
	if maxLines < 1 {
		maxLines = 1
	}
	lines := tui.WrapDisplay(text, width)
	if len(lines) <= maxLines {
		return lines
	}
	kept := append([]string(nil), lines[:maxLines]...)
	kept[maxLines-1] = tui.TruncateDisplay(kept[maxLines-1]+"…", width)
	return kept
}

// composerLine renders the single-line note input with a block cursor. The
// visible window scrolls left when the text is longer than the line.
func composerLine(value string, cursor, width int, styles boardStyles) string {
	promptWidth := tui.DisplayWidth(composerPrompt)
	available := width - promptWidth
	if available < 8 {
		available = 8
	}
	runes := []rune(value)
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(runes) {
		cursor = len(runes)
	}
	start := 0
	for start < cursor && tui.DisplayWidth(string(runes[start:cursor])) > available-1 {
		start++
	}
	before := string(runes[start:cursor])
	afterRunes := runes[cursor:]
	remaining := available - tui.DisplayWidth(before) - 1
	if remaining < 0 {
		remaining = 0
	}
	used := 0
	end := 0
	for end < len(afterRunes) {
		next := tui.DisplayWidth(string(afterRunes[end]))
		if used+next > remaining {
			break
		}
		used += next
		end++
	}
	after := string(afterRunes[:end])
	return styles.prompt.Render(composerPrompt) + before + styles.cursor.Render(composerCursorGlyph) + after
}

// sortedNotesNewestFirst returns a copy ordered newest-first. Equal timestamps
// put the later-appended note first; notes without a timestamp go last.
func sortedNotesNewestFirst(notes []Note) []Note {
	out := append([]Note(nil), notes...)
	sort.SliceStable(out, func(left, right int) bool {
		leftTime, _ := parseInstant(out[left].CreatedAt)
		rightTime, _ := parseInstant(out[right].CreatedAt)
		return leftTime.Before(rightTime)
	})
	reverseNotes(out)
	return out
}

// sortedWorklogNewestFirst returns a copy ordered newest-first, with the same
// tie rules as sortedNotesNewestFirst.
func sortedWorklogNewestFirst(entries []WorklogEntry) []WorklogEntry {
	out := append([]WorklogEntry(nil), entries...)
	sort.SliceStable(out, func(left, right int) bool {
		leftTime, _ := parseInstant(out[left].At)
		rightTime, _ := parseInstant(out[right].At)
		return leftTime.Before(rightTime)
	})
	for left, right := 0, len(out)-1; left < right; left, right = left+1, right-1 {
		out[left], out[right] = out[right], out[left]
	}
	return out
}

// reverseNotes reverses out in place.
func reverseNotes(notes []Note) {
	for left, right := 0, len(notes)-1; left < right; left, right = left+1, right-1 {
		notes[left], notes[right] = notes[right], notes[left]
	}
}

// spaces returns n ASCII spaces (empty for n <= 0).
func spaces(count int) string {
	if count <= 0 {
		return ""
	}
	return strings.Repeat(" ", count)
}
