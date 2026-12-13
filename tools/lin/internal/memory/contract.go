package memory

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// builtinSpaces mirrors the plugin's BUILTIN_SPACES (core.cjs). Module
// directories can auto-register extra spaces at plugin startup; a reader sees
// those through the rows already written to the store.
var builtinSpaces = []string{
	"brain",
	"hand",
	"reflex",
	"creator",
	"fetcher",
	"xhs",
	"maintain",
	"memory-organ",
	"global",
}

// privilegedSpaces mirror core.PRIV_SPACES: these two windows may write to any
// space, every other window may only write to its own space and (for dispatch
// todos) global.
var privilegedSpaces = map[string]bool{"brain": true, "memory-organ": true}

// memoryTypes is the plugin's memory_write enum.
var memoryTypes = map[string]bool{
	"fact":     true,
	"decision": true,
	"todo":     true,
	"lesson":   true,
}

// entryStatuses are the status values the plugin's lifecycle writes.
var entryStatuses = map[string]bool{
	"active":  true,
	"aged":    true,
	"merged":  true,
	"deleted": true,
	"done":    true,
}

// edgeKinds is the plugin's semantic edge enum.
var edgeKinds = []string{
	"explicit",
	"solved_by",
	"requires",
	"used_skill",
	"patches",
	"conflicts_with",
	"subtask_of",
	"depends_on",
	"part_of_campaign",
	"duplicate_of",
}

// directivePattern exempts directive-grade facts from the plugin's default
// +30-day valid_to (lifecycle tiering in tools.cjs).
var directivePattern = regexp.MustCompile(`军令|命令|指令|批示|裁决`)

// timestampPattern is the plugin's format gate for event_at and valid_to:
// YYYY-MM-DD[THH:mm].
var timestampPattern = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])(T(0[0-9]|1\d|2[0-3]):[0-5]\d)?$`)

// sourcePrefixPattern is the prefix part of the plugin's SRC_OK_RE. The plugin's
// trailing "exactly 8 hex characters" alternative needs a negative lookahead,
// which RE2 does not have, so it is checked by validSource instead.
var sourcePrefixPattern = regexp.MustCompile(`^(?:session:|auto:|mirror:|manual:|taskledger:|patrol:|patrol-sentinel:|split:|handwrite$|dreamer$)`)

// validSource reports whether a source string carries one of the plugin's
// system prefixes (a free-form source is rewritten to the session anchor by the
// writer, exactly like the plugin: file provenance belongs in content).
func validSource(value string) bool {
	if sourcePrefixPattern.MatchString(value) {
		return true
	}
	// session-<8 lowercase hex>, optionally followed by a non-alphanumeric,
	// non-dash separator and more text (the plugin's SRC_OK_RE tail).
	if len(value) < 16 || !strings.HasPrefix(value, "session-") {
		return false
	}
	for _, character := range value[8:16] {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return false
		}
	}
	if len(value) == 16 {
		return true
	}
	next := value[16]
	isAlphanumeric := next >= '0' && next <= '9' || next >= 'a' && next <= 'z' || next >= 'A' && next <= 'Z'
	return !isAlphanumeric && next != '-'
}

// credentialPatterns are a deliberately small, generic credential-shape reject
// for the write tool. The plugin's full three-layer guard rules are data files
// that belong to the plugin; lin only refuses the obvious key shapes.
var credentialPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?:^|[^A-Za-z0-9])((?:sk|rk|pk)-[A-Za-z0-9]{16,})`),
	regexp.MustCompile(`(?:^|[^A-Za-z0-9])(AKIA[0-9A-Z]{16})`),
	regexp.MustCompile(`(?:^|[^A-Za-z0-9])(gh[pousr]_[A-Za-z0-9]{20,})`),
	regexp.MustCompile(`(xox[baprs]-[A-Za-z0-9-]{10,})`),
}

// privateKeyPattern rejects PEM key bodies.
var privateKeyPattern = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)

// zeroWidthSpace is the plugin's promptSafe separator: it breaks a `{{name}}`
// template reference without changing the visible text.
const zeroWidthSpace = "\u200b"

// promptSafe neutralizes the host template syntax in memory text. The plugin
// applies it once on write (so its store is "clean" by construction); lin
// applies it on write and again on every prompt-bound rendering, because it may
// read a store written by another tool.
func promptSafe(text string) string {
	if !strings.Contains(text, "{{") && !strings.Contains(text, "}}") {
		return text
	}
	text = strings.ReplaceAll(text, "{{", "{"+zeroWidthSpace+"{")
	return strings.ReplaceAll(text, "}}", "}"+zeroWidthSpace+"}")
}

// sanitizeForPrompt makes one store string safe to embed in a system prompt:
// it neutralizes template braces, strips control characters (including C1), and
// collapses newlines/tabs to single spaces. The block builder clips length.
func sanitizeForPrompt(text string) string {
	text = promptSafe(text)
	var builder strings.Builder
	builder.Grow(len(text))
	lastSpace := false
	for _, character := range text {
		if character == '\n' || character == '\r' || character == '\t' || character == '\v' || character == '\f' {
			if !lastSpace {
				builder.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		if unicode.IsControl(character) {
			continue
		}
		if character == ' ' {
			if lastSpace {
				continue
			}
			lastSpace = true
		} else {
			lastSpace = false
		}
		builder.WriteRune(character)
	}
	return strings.TrimSpace(builder.String())
}

// clipRunes returns at most limit runes of text, appending an ellipsis when the
// text was shortened. It never splits a UTF-8 rune.
func clipRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// clipBytes returns at most limit bytes of text on a UTF-8 boundary and reports
// whether it was shortened.
func clipBytes(text string, limit int) (string, bool) {
	if limit <= 0 {
		return "", text != ""
	}
	if len(text) <= limit {
		return text, false
	}
	cut := limit
	for cut > 0 && cut < len(text) && (text[cut]&0xC0) == 0x80 {
		cut--
	}
	return text[:cut], true
}

// validTimestamp reports whether value is the plugin's date or datetime form.
func validTimestamp(value string) bool { return timestampPattern.MatchString(value) }

// formatCount renders a decimal integer for headers and labels.
func formatCount(value int) string { return strconv.Itoa(value) }

// validMemoryType reports whether the type is the plugin's write enum.
func validMemoryType(value string) bool { return memoryTypes[value] }

// validEdgeKind reports whether the edge kind is one of the plugin's semantic
// edge types.
func validEdgeKind(value string) bool {
	for _, kind := range edgeKinds {
		if kind == value {
			return true
		}
	}
	return false
}

// containsCredentialShape reports the first generic credential-shaped string in
// text, if any.
func containsCredentialShape(text string) bool {
	for _, pattern := range credentialPatterns {
		if pattern.MatchString(text) {
			return true
		}
	}
	return privateKeyPattern.MatchString(text)
}
