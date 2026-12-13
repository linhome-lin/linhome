package tui

import (
	"os"

	lipgloss "charm.land/lipgloss/v2"
)

// styles holds the lipgloss styles of the TUI. Colors are limited to the 4-bit
// ANSI palette so the UI degrades sensibly on every terminal; NO_COLOR (or a
// dumb terminal) disables styling entirely and leaves plain text.
type styles struct {
	header     lipgloss.Style
	headerKey  lipgloss.Style
	status     lipgloss.Style
	hint       lipgloss.Style
	notice     lipgloss.Style
	rule       lipgloss.Style
	prompt     lipgloss.Style
	input      lipgloss.Style
	cursorChar lipgloss.Style

	userMarker       lipgloss.Style
	assistantMarker  lipgloss.Style
	thinkingMarker   lipgloss.Style
	thinkingText     lipgloss.Style
	toolMarker       lipgloss.Style
	toolResultMarker lipgloss.Style
	toolErrorMarker  lipgloss.Style
	toolErrorText    lipgloss.Style
	compactionMarker lipgloss.Style
	compactionText   lipgloss.Style
	noticeMarker     lipgloss.Style
	errorMarker      lipgloss.Style
	errorText        lipgloss.Style
	streamMarker     lipgloss.Style

	overlayTitle    lipgloss.Style
	overlayDim      lipgloss.Style
	overlaySelected lipgloss.Style
	overlayLine     lipgloss.Style
}

// newStyles builds the style set. noColor selects plain rendering.
func newStyles(noColor bool) styles {
	if noColor {
		return styles{}
	}
	accent := lipgloss.NewStyle().Foreground(lipgloss.Color("#7aa2f7"))
	green := lipgloss.NewStyle().Foreground(lipgloss.Color("#9ece6a"))
	yellow := lipgloss.NewStyle().Foreground(lipgloss.Color("#e0af68"))
	red := lipgloss.NewStyle().Foreground(lipgloss.Color("#f7768e"))
	magenta := lipgloss.NewStyle().Foreground(lipgloss.Color("#bb9af7"))
	cyan := lipgloss.NewStyle().Foreground(lipgloss.Color("#7dcfff"))
	dim := lipgloss.NewStyle().Faint(true)
	dimItalic := lipgloss.NewStyle().Faint(true).Italic(true)
	bold := lipgloss.NewStyle().Bold(true)
	return styles{
		header:     dim,
		headerKey:  accent,
		status:     dim,
		hint:       dim,
		notice:     yellow,
		rule:       dim,
		prompt:     accent.Bold(true),
		input:      lipgloss.NewStyle(),
		cursorChar: cyan.Bold(true),

		userMarker:       accent.Bold(true),
		assistantMarker:  green.Bold(true),
		thinkingMarker:   magenta,
		thinkingText:     dimItalic,
		toolMarker:       cyan,
		toolResultMarker: green,
		toolErrorMarker:  red,
		toolErrorText:    red,
		compactionMarker: yellow.Bold(true),
		compactionText:   dim,
		noticeMarker:     yellow,
		errorMarker:      red.Bold(true),
		errorText:        red,
		streamMarker:     dim,

		overlayTitle:    bold.Underline(true),
		overlayDim:      dim,
		overlaySelected: accent.Bold(true),
		overlayLine:     lipgloss.NewStyle(),
	}
}

// colorAllowed reports whether styled output should be emitted.
func colorAllowed() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	return true
}

// renderWith adapts a lipgloss style to a single-string renderer.
func renderWith(style lipgloss.Style) func(string) string {
	return func(text string) string { return style.Render(text) }
}
