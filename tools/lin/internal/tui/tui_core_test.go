package tui

import (
	"strings"
	"testing"
)

func TestSanitizeTerminalRemovesControlSequences(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "hello world", "hello world"},
		{"csi color", "\x1b[31mred\x1b[0m text", "red text"},
		{"csi cursor", "\x1b[2J\x1b[Hcleared", "cleared"},
		{"osc 52 clipboard", "a\x1b]52;c;c2VjcmV0\x07b", "ab"},
		{"osc hyperlink", "\x1b]8;;https://evil.example\x1b\\click\x1b]8;;\x1b\\", "click"},
		{"two char escape", "x\x1b7y\x1b8z", "xyz"},
		{"dcs", "a\x1bPpayload\x1b\\b", "ab"},
		{"c1 csi", "a\u009b31mb", "ab"},
		{"c1 osc", "a\u009d52;c;x\u0007b", "ab"},
		{"del", "a\x7fb", "ab"},
		{"nul", "a\x00b", "ab"},
		{"bel", "a\x07b", "ab"},
		{"backspace", "a\bb", "ab"},
		{"bidi override", "abc\u202edef", "abcdef"},
		{"zero width", "a\u200bb", "ab"},
		{"keeps newline", "one\ntwo", "one\ntwo"},
		{"crlf", "one\r\ntwo", "one\ntwo"},
		{"lone cr", "one\rtwo", "one\ntwo"},
		{"tab expands", "a\tb", "a    b"},
		{"truncated escape at end", "abc\x1b[", "abc"},
		{"invalid utf8", "a\xffb", "a\uFFFDb"},
	}
	for _, testCase := range cases {
		got := SanitizeTerminal(testCase.in)
		if got != testCase.want {
			t.Errorf("%s: SanitizeTerminal(%q) = %q, want %q", testCase.name, testCase.in, got, testCase.want)
		}
	}
}

func TestSanitizeTerminalLineCollapses(t *testing.T) {
	got := SanitizeTerminalLine("  a\n\tb   c  ")
	if got != "a b c" {
		t.Fatalf("SanitizeTerminalLine = %q", got)
	}
}

func TestCapText(t *testing.T) {
	capped, cut := CapText("abcdefghij", 4)
	if !cut || !strings.HasPrefix(capped, "abcd") || !strings.Contains(capped, "truncated") {
		t.Fatalf("CapText = %q cut=%v", capped, cut)
	}
	if text, cut := CapText("abc", 4); cut || text != "abc" {
		t.Fatalf("CapText short = %q cut=%v", text, cut)
	}
	// A cut in the middle of a multi-byte rune must not emit invalid UTF-8.
	capped, _ = CapText("日本語", 4)
	if !strings.HasPrefix(capped, "日") || strings.ToValidUTF8(capped, "") != capped {
		t.Fatalf("CapText multibyte = %q", capped)
	}
}

func TestTranscriptBoundsAndSanitizes(t *testing.T) {
	transcript := NewTranscript(3, 0)
	for index := 0; index < 5; index++ {
		transcript.Append(Entry{Kind: EntryNotice, Text: "entry " + itoa(index), Detail: "notice"})
	}
	entries := transcript.Entries()
	if len(entries) != 3 {
		t.Fatalf("bounded transcript = %d entries, want 3", len(entries))
	}
	if entries[0].Text != "entry 2" || entries[2].Text != "entry 4" {
		t.Fatalf("evicted transcript = %+v", entries)
	}
	// ANSI sequences in model text never reach the store.
	transcript.Append(Entry{Kind: EntryAssistant, Text: "\x1b[31mred\x1b[0m"})
	last := transcript.Entries()[len(transcript.Entries())-1]
	if last.Text != "red" {
		t.Fatalf("sanitized entry = %q", last.Text)
	}
	// Oversized entries are capped with a marker.
	big := strings.Repeat("x", MaxEntryBytes+100)
	transcript.Append(Entry{Kind: EntryToolResult, Text: big})
	last = transcript.Entries()[len(transcript.Entries())-1]
	if len(last.Text) < MaxEntryBytes || !strings.Contains(last.Text, "truncated") {
		t.Fatalf("oversized entry len = %d", len(last.Text))
	}
	if transcript.LastDetail(EntryNotice) != "notice" {
		t.Fatalf("last notice detail = %q", transcript.LastDetail(EntryNotice))
	}
	transcript.Reset()
	if transcript.Len() != 0 {
		t.Fatalf("reset transcript len = %d", transcript.Len())
	}
}

func TestTranscriptByteBudget(t *testing.T) {
	transcript := NewTranscript(0, 100)
	for index := 0; index < 10; index++ {
		transcript.Append(Entry{Kind: EntryNotice, Text: strings.Repeat("y", 40)})
	}
	total := 0
	for _, entry := range transcript.Entries() {
		total += len(entry.Text) + len(entry.Detail) + len(entry.Name)
	}
	if total > 100 {
		t.Fatalf("transcript byte budget = %d, want <= 100", total)
	}
	if transcript.Len() == 0 {
		t.Fatal("byte budget evicted every entry")
	}
}

func TestEditorEditingAndPaste(t *testing.T) {
	editor := NewEditor()
	editor.Insert("hello world")
	if editor.Value() != "hello world" || editor.Len() != 11 {
		t.Fatalf("insert value = %q", editor.Value())
	}
	editor.MoveLeft()
	editor.MoveLeft()
	editor.Backspace()
	if editor.Value() != "hello wold" {
		t.Fatalf("backspace value = %q", editor.Value())
	}
	// A bracketed paste arrives as one Insert: newlines are kept, and terminal
	// controls are stripped.
	editor.Clear()
	editor.Insert("line one\nline\x1b[31mtwo\x1b[0m\nline three")
	if editor.Value() != "line one\nlinetwo\nline three" {
		t.Fatalf("pasted value = %q", editor.Value())
	}
	if editor.LineCount() != 3 {
		t.Fatalf("pasted line count = %d", editor.LineCount())
	}
	// Ctrl+U / Ctrl+K.
	editor.SetValue("alpha beta gamma")
	editor.MoveHome()
	if killed := editor.KillToEnd(); !killed || editor.Value() != "" {
		t.Fatalf("kill to end value = %q", editor.Value())
	}
	editor.SetValue("alpha beta gamma")
	if !editor.KillToStart() || editor.Value() != "" {
		t.Fatalf("kill to start value = %q", editor.Value())
	}
	editor.SetValue("alpha beta gamma")
	editor.MoveWordLeft()
	if !editor.DeleteWordBefore() || editor.Value() != "alpha gamma" {
		t.Fatalf("delete word value = %q", editor.Value())
	}
	// Row movement inside a multi-line value.
	editor.SetValue("one\ntwo\nthree")
	editor.MoveRowUp()
	editor.MoveRowUp()
	if row, _ := editor.CursorRowColumn(); row != 0 {
		t.Fatalf("cursor row = %d", row)
	}
	if !editor.MoveRowDown() {
		t.Fatal("move row down refused")
	}
	if row, _ := editor.CursorRowColumn(); row != 1 {
		t.Fatalf("cursor row after down = %d", row)
	}
	if !editor.MoveRowDown() {
		t.Fatal("second move row down refused")
	}
	if editor.MoveRowDown() {
		t.Fatal("move row down past the last line was accepted")
	}
}

func TestHistoryRecall(t *testing.T) {
	history := NewHistory()
	history.Add("first")
	history.Add("second")
	history.Add("second")
	if history.Len() != 2 {
		t.Fatalf("history len = %d, want 2 (duplicate suppressed)", history.Len())
	}
	if recalled, ok := history.Up("draft"); !ok || recalled != "second" {
		t.Fatalf("up 1 = %q %v", recalled, ok)
	}
	if recalled, ok := history.Up(""); !ok || recalled != "first" {
		t.Fatalf("up 2 = %q %v", recalled, ok)
	}
	if recalled, ok := history.Up(""); !ok || recalled != "first" {
		t.Fatalf("up at oldest = %q %v", recalled, ok)
	}
	if recalled, ok := history.Down(); !ok || recalled != "second" {
		t.Fatalf("down = %q %v", recalled, ok)
	}
	if recalled, ok := history.Down(); !ok || recalled != "draft" {
		t.Fatalf("down to draft = %q %v", recalled, ok)
	}
	if _, ok := history.Down(); ok {
		t.Fatal("down past the draft was accepted")
	}
	for index := 0; index < historyLimit+20; index++ {
		history.Add("entry " + itoa(index))
	}
	if history.Len() != historyLimit {
		t.Fatalf("history bounded len = %d, want %d", history.Len(), historyLimit)
	}
}

func TestParseCommand(t *testing.T) {
	cases := []struct {
		line string
		kind CommandKind
		args []string
	}{
		{"/help", CommandHelp, nil},
		{"/quit", CommandQuit, nil},
		{"/exit", CommandQuit, nil},
		{"/new", CommandNew, nil},
		{"/sessions", CommandSessions, nil},
		{"/resume", CommandResume, nil},
		{"/resume session-abc", CommandResume, []string{"session-abc"}},
		{"/model", CommandModel, nil},
		{"/model deepseek-pro", CommandModel, []string{"deepseek-pro"}},
		{"/provider", CommandProvider, nil},
		{"/provider local", CommandProvider, []string{"local"}},
		{"/provider remote", CommandProvider, []string{"remote"}},
		{"/local", CommandLocal, nil},
		{"/local start", CommandLocal, []string{"start"}},
		{"/local stop", CommandLocal, []string{"stop"}},
		{"/local status", CommandLocal, []string{"status"}},
		{"/compact", CommandCompact, nil},
		{"/compact --dry-run", CommandCompact, []string{"--dry-run"}},
		{"/memory", CommandMemory, nil},
		{"/memory stats", CommandMemory, []string{"stats"}},
		{"/memory search rm -rf", CommandMemory, []string{"search", "rm", "-rf"}},
		{"/memory timeline 5", CommandMemory, []string{"timeline", "5"}},
		{"/memory get 42", CommandMemory, []string{"get", "42"}},
		{"/memory board", CommandMemory, []string{"board"}},
		{"/HELP", CommandHelp, nil},
	}
	for _, testCase := range cases {
		command, ok, err := ParseCommand(testCase.line)
		if err != nil || !ok {
			t.Fatalf("ParseCommand(%q) = ok=%v err=%v", testCase.line, ok, err)
		}
		if command.Kind != testCase.kind {
			t.Fatalf("ParseCommand(%q) kind = %q, want %q", testCase.line, command.Kind, testCase.kind)
		}
		if strings.Join(command.Args, "\x00") != strings.Join(testCase.args, "\x00") {
			t.Fatalf("ParseCommand(%q) args = %v, want %v", testCase.line, command.Args, testCase.args)
		}
	}
	// Ordinary prompt text is not a command.
	if _, ok, err := ParseCommand("hello /help"); ok || err != nil {
		t.Fatalf("plain text parsed as a command: ok=%v err=%v", ok, err)
	}
	invalid := []string{
		"/",
		"/bogus",
		"/help extra",
		"/model a b",
		"/provider sideways",
		"/local restart",
		"/compact --force",
		"/memory search",
		"/memory timeline soon",
		"/memory get not-an-id",
	}
	for _, line := range invalid {
		if _, ok, err := ParseCommand(line); !ok || err == nil {
			t.Fatalf("ParseCommand(%q) = ok=%v err=%v, want a command error", line, ok, err)
		}
	}
}

func TestCompleteCommand(t *testing.T) {
	if completed, ok := CompleteCommand("/prov"); !ok || completed != "/provider " {
		t.Fatalf("completion = %q %v", completed, ok)
	}
	if _, ok := CompleteCommand("/"); ok {
		t.Fatal("empty prefix completed")
	}
	if _, ok := CompleteCommand("/model deepseek"); ok {
		t.Fatal("completion with arguments offered a command")
	}
	if completed, ok := CompleteCommand("/ex"); !ok || completed != "/quit " {
		t.Fatalf("alias completion = %q %v", completed, ok)
	}
}

func TestHelpCoversEveryCommand(t *testing.T) {
	text := strings.Join(helpLines(), "\n")
	for _, name := range CommandNames() {
		spec, _ := CommandSpecOf(name)
		if !strings.Contains(text, spec.usage) {
			t.Fatalf("help does not mention %q", spec.usage)
		}
	}
	if !strings.Contains(text, "ctrl+c") {
		t.Fatal("help does not document ctrl+c")
	}
}

func TestDisplayWidthAndWrapping(t *testing.T) {
	if got := displayWidth("abc"); got != 3 {
		t.Fatalf("ascii width = %d", got)
	}
	if got := displayWidth("日本語"); got != 6 {
		t.Fatalf("cjk width = %d, want 6", got)
	}
	if got := displayWidth("e\u0301"); got != 1 {
		t.Fatalf("combining width = %d, want 1", got)
	}
	lines := wrapDisplay("the quick brown fox jumps over the lazy dog", 12)
	if len(lines) < 3 {
		t.Fatalf("wrapped lines = %v", lines)
	}
	for _, line := range lines {
		if displayWidth(line) > 12 {
			t.Fatalf("wrapped line too wide: %q (%d)", line, displayWidth(line))
		}
	}
	if lines := wrapDisplay("", 10); len(lines) != 1 || lines[0] != "" {
		t.Fatalf("empty wrap = %v", lines)
	}
	// A word longer than the width is hard-split.
	lines = wrapDisplay(strings.Repeat("a", 25), 10)
	joined := strings.Join(lines, "")
	if joined != strings.Repeat("a", 25) || len(lines) < 3 {
		t.Fatalf("hard split = %v", lines)
	}
	if got := truncateDisplay("abcdefghij", 5); got != "abcd~" {
		t.Fatalf("truncateDisplay = %q", got)
	}
	if got := padDisplay("ab", 5); got != "ab   " {
		t.Fatalf("padDisplay = %q", got)
	}
	lines = fitLines([]string{"a"}, 3)
	if len(lines) != 3 || lines[0] != "a" {
		t.Fatalf("fitLines = %v", lines)
	}
}
