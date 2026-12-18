package tui

// Shared helpers for sibling native terminal surfaces. The M19 board
// (internal/board) reuses the M7 TUI's terminal sanitization, display-width
// maths, and color policy so both screens have one rendering contract; the
// implementations and their tests stay where they were written.

// ColorAllowed reports whether styled output should be emitted (NO_COLOR opts
// out; the default is styled output).
func ColorAllowed() bool { return colorAllowed() }

// DisplayWidth returns the rendered cell width of text.
func DisplayWidth(text string) int { return displayWidth(text) }

// WrapDisplay wraps one paragraph to width cells, breaking at spaces where one
// is available and hard-splitting a word longer than the line.
func WrapDisplay(text string, width int) []string { return wrapDisplay(text, width) }

// TruncateDisplay shortens text to width cells, marking the cut with "~".
func TruncateDisplay(text string, width int) string { return truncateDisplay(text, width) }

// PadDisplay right-pads text to width cells.
func PadDisplay(text string, width int) string { return padDisplay(text, width) }
