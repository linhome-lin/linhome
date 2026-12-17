package board

import (
	lipgloss "charm.land/lipgloss/v2"
)

// boardStyles holds the board's lipgloss styles. Colors are the same 4-bit
// ANSI palette the M7 TUI uses, so the two screens look like one family;
// NO_COLOR disables styling entirely and leaves plain text.
type boardStyles struct {
	identity  lipgloss.Style
	rule      lipgloss.Style
	border    lipgloss.Style
	paneTitle lipgloss.Style
	label     lipgloss.Style
	value     lipgloss.Style
	dim       lipgloss.Style
	unread    lipgloss.Style
	read      lipgloss.Style
	availFree lipgloss.Style
	availBusy lipgloss.Style
	errorHead lipgloss.Style
	errorText lipgloss.Style
	hint      lipgloss.Style
	notice    lipgloss.Style
	noticeErr lipgloss.Style
	prompt    lipgloss.Style
	cursor    lipgloss.Style
	// M22 Lin state indicator: severity color for the "Лин:" line and a
	// highlighted "! issue" line. All information is in the plain text, so
	// NO_COLOR only drops the emphasis.
	selfNone    lipgloss.Style
	selfNeutral lipgloss.Style
	selfGood    lipgloss.Style
	selfWarn    lipgloss.Style
	selfBad     lipgloss.Style
	selfIssue   lipgloss.Style
}

// newBoardStyles builds the style set. noColor selects plain rendering.
func newBoardStyles(noColor bool) boardStyles {
	if noColor {
		return boardStyles{}
	}
	accent := lipgloss.NewStyle().Foreground(lipgloss.Color("#7aa2f7"))
	green := lipgloss.NewStyle().Foreground(lipgloss.Color("#9ece6a"))
	yellow := lipgloss.NewStyle().Foreground(lipgloss.Color("#e0af68"))
	red := lipgloss.NewStyle().Foreground(lipgloss.Color("#f7768e"))
	cyan := lipgloss.NewStyle().Foreground(lipgloss.Color("#7dcfff"))
	dim := lipgloss.NewStyle().Faint(true)
	return boardStyles{
		identity:  dim,
		rule:      dim,
		border:    dim,
		paneTitle: accent.Bold(true),
		label:     accent.Bold(true),
		dim:       dim,
		unread:    yellow.Bold(true),
		read:      dim,
		availFree: green.Bold(true),
		availBusy: yellow,
		errorHead: red.Bold(true),
		errorText: red,
		hint:      dim,
		notice:    yellow,
		noticeErr: red,
		prompt:    accent.Bold(true),
		cursor:    cyan.Bold(true),
		selfNone:  dim,
		selfGood:  green,
		selfWarn:  yellow,
		selfBad:   red.Bold(true),
		selfIssue: yellow.Bold(true),
	}
}
