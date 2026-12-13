package tui

// Editor is the paste-safe prompt input buffer. It is a rune buffer with a
// cursor so multi-byte text and CJK input edit correctly, and it supports
// multi-line values so a pasted block is inserted verbatim instead of being
// submitted line by line. Submission is a separate user action (Enter); paste
// never submits.
type Editor struct {
	runes  []rune
	cursor int
}

// NewEditor returns an empty editor.
func NewEditor() *Editor {
	return &Editor{}
}

// Value returns the current buffer text.
func (editor *Editor) Value() string {
	return string(editor.runes)
}

// Len returns the buffer length in runes.
func (editor *Editor) Len() int {
	return len(editor.runes)
}

// Cursor returns the cursor offset in runes.
func (editor *Editor) Cursor() int {
	return editor.cursor
}

// SetValue replaces the buffer and places the cursor at the end.
func (editor *Editor) SetValue(text string) {
	editor.runes = []rune(text)
	editor.cursor = len(editor.runes)
}

// Clear empties the buffer and resets the cursor.
func (editor *Editor) Clear() {
	editor.runes = nil
	editor.cursor = 0
}

// Insert inserts text at the cursor and advances it. The text is sanitized first
// (terminal controls removed, CRLF normalized, tabs expanded), which is what
// makes a pasted block safe: it can contain newlines but cannot inject controls.
func (editor *Editor) Insert(text string) {
	clean := SanitizeTerminal(text)
	if clean == "" {
		return
	}
	inserted := []rune(clean)
	next := make([]rune, 0, len(editor.runes)+len(inserted))
	next = append(next, editor.runes[:editor.cursor]...)
	next = append(next, inserted...)
	next = append(next, editor.runes[editor.cursor:]...)
	editor.runes = next
	editor.cursor += len(inserted)
}

// InsertRune inserts one printable rune at the cursor.
func (editor *Editor) InsertRune(character rune) {
	if character < 0x20 && character != '\n' && character != '\t' {
		return
	}
	editor.Insert(string(character))
}

// Backspace deletes the rune before the cursor. It reports whether it changed
// the buffer.
func (editor *Editor) Backspace() bool {
	if editor.cursor == 0 {
		return false
	}
	editor.runes = append(editor.runes[:editor.cursor-1], editor.runes[editor.cursor:]...)
	editor.cursor--
	return true
}

// DeleteForward deletes the rune at the cursor.
func (editor *Editor) DeleteForward() bool {
	if editor.cursor >= len(editor.runes) {
		return false
	}
	editor.runes = append(editor.runes[:editor.cursor], editor.runes[editor.cursor+1:]...)
	return true
}

// MoveLeft moves the cursor one rune left.
func (editor *Editor) MoveLeft() {
	if editor.cursor > 0 {
		editor.cursor--
	}
}

// MoveRight moves the cursor one rune right.
func (editor *Editor) MoveRight() {
	if editor.cursor < len(editor.runes) {
		editor.cursor++
	}
}

// MoveHome moves the cursor to the start of the current line (or the buffer
// when it is single-line).
func (editor *Editor) MoveHome() {
	for editor.cursor > 0 && editor.runes[editor.cursor-1] != '\n' {
		editor.cursor--
	}
}

// MoveEnd moves the cursor to the end of the current line.
func (editor *Editor) MoveEnd() {
	for editor.cursor < len(editor.runes) && editor.runes[editor.cursor] != '\n' {
		editor.cursor++
	}
}

// MoveWordLeft moves the cursor left over one word and the whitespace before it.
func (editor *Editor) MoveWordLeft() {
	for editor.cursor > 0 && isEditorSpace(editor.runes[editor.cursor-1]) {
		editor.cursor--
	}
	for editor.cursor > 0 && !isEditorSpace(editor.runes[editor.cursor-1]) {
		editor.cursor--
	}
}

// MoveWordRight moves the cursor right over one word and the whitespace after it.
func (editor *Editor) MoveWordRight() {
	for editor.cursor < len(editor.runes) && !isEditorSpace(editor.runes[editor.cursor]) {
		editor.cursor++
	}
	for editor.cursor < len(editor.runes) && isEditorSpace(editor.runes[editor.cursor]) {
		editor.cursor++
	}
}

// MoveRowUp moves the cursor to the previous logical line at the same column. It
// reports false when the cursor is already on the first line, so the caller can
// fall back to input history.
func (editor *Editor) MoveRowUp() bool {
	row, column := editor.CursorRowColumn()
	if row == 0 {
		return false
	}
	offset := editor.lineOffset(row - 1)
	editor.cursor = offset + minInt(column, editor.lineLength(row-1))
	return true
}

// MoveRowDown moves the cursor to the next logical line at the same column. It
// reports false when the cursor is already on the last line.
func (editor *Editor) MoveRowDown() bool {
	row, column := editor.CursorRowColumn()
	if row >= editor.LineCount()-1 {
		return false
	}
	offset := editor.lineOffset(row + 1)
	column = minInt(column, editor.lineLength(row+1))
	editor.cursor = offset + column
	return true
}

// lineOffset returns the rune offset where the given logical line starts.
func (editor *Editor) lineOffset(row int) int {
	offset := 0
	for current := 0; current < len(editor.runes); current++ {
		if editor.runes[current] != '\n' {
			continue
		}
		if row == 0 {
			return offset
		}
		row--
		offset = current + 1
	}
	return offset
}

// lineLength returns the rune length of one logical line (newline excluded).
func (editor *Editor) lineLength(row int) int {
	offset := editor.lineOffset(row)
	length := 0
	for index := offset; index < len(editor.runes) && editor.runes[index] != '\n'; index++ {
		length++
	}
	return length
}

// DeleteWordBefore deletes the word before the cursor (Ctrl+W).
func (editor *Editor) DeleteWordBefore() bool {
	start := editor.cursor
	for start > 0 && isEditorSpace(editor.runes[start-1]) {
		start--
	}
	for start > 0 && !isEditorSpace(editor.runes[start-1]) {
		start--
	}
	if start == editor.cursor {
		return false
	}
	editor.runes = append(editor.runes[:start], editor.runes[editor.cursor:]...)
	editor.cursor = start
	return true
}

// KillToEnd deletes from the cursor to the end of the buffer (Ctrl+K).
func (editor *Editor) KillToEnd() bool {
	if editor.cursor >= len(editor.runes) {
		return false
	}
	editor.runes = editor.runes[:editor.cursor]
	return true
}

// KillToStart deletes from the start of the buffer to the cursor (Ctrl+U).
func (editor *Editor) KillToStart() bool {
	if editor.cursor == 0 {
		return false
	}
	editor.runes = append([]rune(nil), editor.runes[editor.cursor:]...)
	editor.cursor = 0
	return true
}

// InsertNewline inserts a line break at the cursor (Alt+Enter / Ctrl+J). It
// exists so a multi-line prompt can be composed without submitting.
func (editor *Editor) InsertNewline() {
	editor.Insert("\n")
}

// CursorRowColumn returns the cursor's logical row and column (rune index on the
// row), which the view uses to place the rendered cursor.
func (editor *Editor) CursorRowColumn() (row, column int) {
	for index := 0; index < editor.cursor; index++ {
		if editor.runes[index] == '\n' {
			row++
			column = 0
			continue
		}
		column++
	}
	return row, column
}

// LineCount returns the number of logical lines in the buffer (at least one).
func (editor *Editor) LineCount() int {
	lines := 1
	for _, character := range editor.runes {
		if character == '\n' {
			lines++
		}
	}
	return lines
}

// isEditorSpace reports whether a rune separates words in the editor.
func isEditorSpace(character rune) bool {
	return character == ' ' || character == '\t' || character == '\n'
}
