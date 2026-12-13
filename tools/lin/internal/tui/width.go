package tui

import (
	"strings"
	"unicode"
)

// Display-width helpers. The transcript and layout code needs deterministic
// width maths for terminal cells, including wide CJK/emoji runes and combining
// marks, without pulling in a width table dependency of its own. The ranges below
// are the East Asian Wide/Fullwidth blocks a terminal renders in two cells; the
// common combining-mark categories contribute zero.
func runeWidth(character rune) int {
	if character == 0 {
		return 0
	}
	if unicode.Is(unicode.Mn, character) || unicode.Is(unicode.Me, character) || unicode.In(character, unicode.Cf) {
		return 0
	}
	switch {
	case character >= 0x1100 && character <= 0x115f, // Hangul Jamo
		character >= 0x2e80 && character <= 0x303e, // CJK radicals, Kangxi
		character >= 0x3041 && character <= 0x33ff, // Hiragana, Katakana, CJK compat
		character >= 0x3400 && character <= 0x4dbf,
		character >= 0x4e00 && character <= 0x9fff,
		character >= 0xa000 && character <= 0xa4cf,
		character >= 0xa960 && character <= 0xa97f,
		character >= 0xac00 && character <= 0xd7a3,
		character >= 0xf900 && character <= 0xfaff,
		character >= 0xfe10 && character <= 0xfe19,
		character >= 0xfe30 && character <= 0xfe6f,
		character >= 0xff00 && character <= 0xff60,
		character >= 0xffe0 && character <= 0xffe6,
		character >= 0x1f300 && character <= 0x1f64f,
		character >= 0x1f900 && character <= 0x1f9ff,
		character >= 0x1fa70 && character <= 0x1faff,
		character >= 0x20000 && character <= 0x3fffd:
		return 2
	default:
		return 1
	}
}

// displayWidth returns the rendered cell width of text. Newlines are not
// expected here (callers split lines first); a newline counts as zero.
func displayWidth(text string) int {
	width := 0
	for _, character := range text {
		if character == '\n' {
			continue
		}
		width += runeWidth(character)
	}
	return width
}

// wrapDisplay wraps one paragraph to width cells, breaking at spaces where one is
// available and hard-splitting a word longer than the line. It returns at least
// one line for an empty paragraph.
func wrapDisplay(text string, width int) []string {
	if width < 4 {
		width = 4
	}
	var lines []string
	for _, paragraph := range strings.Split(text, "\n") {
		paragraph = strings.TrimRight(paragraph, " \t")
		if paragraph == "" {
			lines = append(lines, "")
			continue
		}
		runes := []rune(paragraph)
		for start := 0; start < len(runes); {
			lineWidth := 0
			end := start
			lastSpace := -1
			for end < len(runes) {
				next := runeWidth(runes[end])
				if lineWidth+next > width {
					break
				}
				lineWidth += next
				if runes[end] == ' ' {
					lastSpace = end
				}
				end++
			}
			if end == start {
				// A single rune wider than the line: emit it anyway so progress
				// is guaranteed.
				end = start + 1
			}
			breakAt := end
			if end < len(runes) && lastSpace > start {
				breakAt = lastSpace
			}
			lines = append(lines, strings.TrimRight(string(runes[start:breakAt]), " \t"))
			start = breakAt
			if start < len(runes) && runes[start] == ' ' {
				start++
			}
		}
	}
	if len(lines) == 0 {
		lines = []string{""}
	}
	return lines
}

// truncateDisplay shortens text to width cells, marking the cut with "~".
func truncateDisplay(text string, width int) string {
	if width <= 0 {
		return ""
	}
	if displayWidth(text) <= width {
		return text
	}
	var builder strings.Builder
	used := 0
	for _, character := range text {
		next := runeWidth(character)
		if used+next > width-1 {
			break
		}
		builder.WriteRune(character)
		used += next
	}
	return builder.String() + "~"
}

// padDisplay right-pads text to width cells. Text wider than width is returned
// unchanged (callers truncate first).
func padDisplay(text string, width int) string {
	padding := width - displayWidth(text)
	if padding <= 0 {
		return text
	}
	return text + spaces(padding)
}

// fitLines trims or pads a rendered block to exactly height lines.
func fitLines(lines []string, height int) []string {
	if height <= 0 {
		return nil
	}
	if len(lines) > height {
		return lines[len(lines)-height:]
	}
	if len(lines) == height {
		return lines
	}
	padded := make([]string, height)
	copied := copy(padded, lines)
	for index := copied; index < height; index++ {
		padded[index] = ""
	}
	return padded
}
