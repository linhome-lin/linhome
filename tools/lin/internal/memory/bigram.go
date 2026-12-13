package memory

import "strings"

// The plugin's FTS5 index is written by a JavaScript tokenizer
// (`tokenize()` in core.cjs): jieba word segmentation, CJK character bigrams,
// lowercased ASCII words, and Porter2 stems, all joined by spaces. Go does not
// ship jieba and a full Porter2 port is not worth its bug surface for M5, so
// `lin` reproduces the two parts that carry the retrieval contract:
//
//   - CJK character bigrams over U+4E00..U+9FA5 (exactly the plugin's range);
//   - runs of [A-Za-z0-9_] of at least two bytes, lowercased.
//
// Missed vs the plugin: jieba words longer than two characters that are not a
// bigram of the stored text, and Porter2 stems. Both are *index-side recall
// aids*: the raw bigram/word tokens are still present, so exact-term queries
// match. This is documented as a limit in docs/M5-MEMORY.md; do not rebuild a
// plugin FTS index from lin, or the plugin loses its richer token set.

const (
	cjkStart = 0x4E00
	cjkEnd   = 0x9FA5
)

// Tokens returns the plugin-compatible token approximation in a stable order.
func Tokens(text string) []string {
	out := make([]string, 0, 24)
	seen := make(map[string]bool, 24)
	add := func(token string) {
		if token == "" || seen[token] {
			return
		}
		seen[token] = true
		out = append(out, token)
	}
	runes := []rune(text)
	for index := 0; index+1 < len(runes); index++ {
		first, second := runes[index], runes[index+1]
		if first >= cjkStart && first <= cjkEnd && second >= cjkStart && second <= cjkEnd {
			add(string(runes[index : index+2]))
		}
	}
	word := make([]rune, 0, 16)
	flush := func() {
		if len(word) < 2 {
			word = word[:0]
			return
		}
		add(strings.ToLower(string(word)))
		word = word[:0]
	}
	for _, character := range runes {
		switch {
		case character >= 'a' && character <= 'z',
			character >= 'A' && character <= 'Z',
			character >= '0' && character <= '9',
			character == '_':
			word = append(word, character)
		default:
			flush()
		}
	}
	flush()
	return out
}

// LegionBigram reproduces the SQL scalar function the plugin's FTS triggers
// call. It is registered on every modernc.org/sqlite connection by Open.
func LegionBigram(text string) string {
	return strings.Join(Tokens(text), " ")
}

// ftsQuery turns free text into an FTS5 OR query of quoted tokens. The plugin
// builds the same shape in queryMatch(); quoting makes punctuation harmless.
func ftsQuery(text string) (string, int) {
	tokens := Tokens(text)
	if len(tokens) == 0 {
		return "", 0
	}
	quoted := make([]string, 0, len(tokens))
	for _, token := range tokens {
		quoted = append(quoted, `"`+strings.ReplaceAll(token, `"`, "")+`"`)
	}
	return strings.Join(quoted, " OR "), len(tokens)
}
