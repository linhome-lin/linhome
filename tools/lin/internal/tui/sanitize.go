package tui

import (
	"strings"
	"unicode/utf8"
)

// Terminal sanitization for model and tool text.
//
// Model output and tool results are untrusted input to a terminal: they can carry
// ANSI/OSC control sequences, C0/C1 controls, and invisible bidirectional
// overrides. A browser sandbox bounds the web GUI; a terminal has no such
// boundary, so every string the TUI paints passes through this filter. The rules
// combine the native-shell prototype's control filter (C0 other than tab and
// newline, DEL, C1) with the shipped title normalizer's whole-sequence handling
// (OSC/CSI/DCS sequences are removed instead of leaving their payload as text)
// and the directional-control strip.
//
// The filter keeps printable text, tabs (expanded to four spaces), and newlines;
// it also normalizes CRLF and lone CR to LF so wrapping is deterministic.

// SanitizeTerminal returns text that is safe to render in a terminal.
func SanitizeTerminal(text string) string {
	if text == "" {
		return ""
	}
	var builder strings.Builder
	builder.Grow(len(text))
	runes := []rune(text)
	for index := 0; index < len(runes); index++ {
		character := runes[index]
		switch {
		case character == 0x1b:
			// ESC introduces a sequence: OSC, CSI, DCS/SOS/PM/APC, or one
			// two-character escape. Drop the whole sequence, payload included.
			index += skipEscapeSequence(runes, index)
			continue
		case character == 0x9b:
			index += skipCSI(runes, index+1)
			continue
		case character == 0x9d:
			index += skipOSC(runes, index+1)
			continue
		case character == 0x90 || character == 0x98 || character == 0x9e || character == 0x9f:
			index += skipStringSequence(runes, index+1)
			continue
		case character == 0x9c:
			continue
		}
		switch {
		case character == '\r':
			// Normalize CRLF and lone CR to LF; wrapping and scrolling count
			// lines, and a CR that survives would rewind the cursor.
			if index+1 < len(runes) && runes[index+1] == '\n' {
				continue
			}
			builder.WriteByte('\n')
		case character == '\n':
			builder.WriteByte('\n')
		case character == '\t':
			builder.WriteString("    ")
		case character < 0x20:
			// Other C0 controls (BEL, BS, VT, FF, SUB, ...).
		case character == 0x7f:
			// DEL.
		case character >= 0x80 && character <= 0x9f:
			// Remaining C1 controls.
		case isDirectionalControl(character):
			// Invisible bidirectional overrides and zero-width controls.
		case character == utf8.RuneError:
			// A decode error; a replacement glyph is harmless and keeps the
			// text length meaningful.
			builder.WriteRune(character)
		default:
			builder.WriteRune(character)
		}
	}
	return builder.String()
}

// SanitizeTerminalLine is SanitizeTerminal plus a one-line projection: newlines
// become spaces and whitespace runs collapse. It is for status lines, picker
// rows, and tool activity summaries.
func SanitizeTerminalLine(text string) string {
	return strings.Join(strings.Fields(SanitizeTerminal(text)), " ")
}

// skipEscapeSequence returns how many runes after the ESC at escape belong to the
// sequence, so the caller can skip them.
func skipEscapeSequence(runes []rune, escape int) int {
	next := escape + 1
	if next >= len(runes) {
		return 0
	}
	switch runes[next] {
	case ']':
		return 1 + skipOSC(runes, next+1)
	case '[':
		return 1 + skipCSI(runes, next+1)
	case 'P', 'X', '^', '_':
		return 1 + skipStringSequence(runes, next+1)
	default:
		// One two-character escape (ESC 7, ESC =, ESC \ ...).
		return 1
	}
}

// skipOSC consumes an operating-system-command payload through BEL or ST and
// returns its length. OSC 52 can write the terminal clipboard, so its payload is
// never passed through.
func skipOSC(runes []rune, start int) int {
	for index := start; index < len(runes); index++ {
		if runes[index] == 0x07 {
			return index - start + 1
		}
		if runes[index] == 0x1b && index+1 < len(runes) && runes[index+1] == '\\' {
			return index - start + 2
		}
	}
	return len(runes) - start
}

// skipCSI consumes a control-sequence-introducer payload through its final byte
// and returns its length.
func skipCSI(runes []rune, start int) int {
	for index := start; index < len(runes); index++ {
		if runes[index] >= 0x40 && runes[index] <= 0x7e {
			return index - start + 1
		}
	}
	return len(runes) - start
}

// skipStringSequence consumes a DCS/SOS/PM/APC payload through ST and returns its
// length.
func skipStringSequence(runes []rune, start int) int {
	for index := start; index < len(runes); index++ {
		if runes[index] == 0x1b && index+1 < len(runes) && runes[index+1] == '\\' {
			return index - start + 2
		}
		if runes[index] == 0x9c {
			return index - start + 1
		}
	}
	return len(runes) - start
}

// isDirectionalControl reports the invisible/directional code points that can
// reorder a displayed line, matching the shipped title normalizer's strip set.
func isDirectionalControl(character rune) bool {
	switch character {
	case 0x200b, 0x200e, 0x200f, 0x2060, 0x2061, 0x2062, 0x2063, 0x2064, 0xfeff:
		return true
	}
	return character >= 0x202a && character <= 0x202e || character >= 0x2066 && character <= 0x206f
}

// CapText truncates text to at most maxBytes of UTF-8 on a rune boundary and
// reports whether it cut anything. The cut is marked with a trailing marker so a
// reader knows output was dropped, not finished.
func CapText(text string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text, false
	}
	cut := text[:maxBytes]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + "\n[output truncated]", true
}
