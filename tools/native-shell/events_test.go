package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestParseEventLineVocabulary decodes the event kinds the headless runner
// documents for `--json` and checks the fields this shell renders.
func TestParseEventLineVocabulary(t *testing.T) {
	cases := []struct {
		line string
		typ  string
		text string
		tool string
		sid  string
	}{
		{`{"type":"session","sessionId":"session-abc","cwd":"C:\\work"}`, "session", "", "", "session-abc"},
		{`{"type":"status","phase":"turn_start","turn":1}`, "status", "", "", ""},
		{`{"type":"thinking","text":"plan"}`, "thinking", "plan", "", ""},
		{`{"type":"text","text":"answer"}`, "text", "answer", "", ""},
		{`{"type":"tool_call","callId":"c1","tool":"read","input":{"path":"a.txt"}}`, "tool_call", "", "read", ""},
		{`{"type":"tool_result","callId":"c1","status":"completed","result":"ok"}`, "tool_result", "", "", ""},
		{`{"type":"error","message":"boom"}`, "error", "", "", ""},
		{`{"type":"final","sessionId":"session-abc","reason":{"kind":"completed"},"text":"done"}`, "final", "done", "", "session-abc"},
	}
	for _, tc := range cases {
		ev, err := parseEventLine(tc.line)
		if err != nil {
			t.Fatalf("parse %q: %v", tc.line, err)
		}
		if ev.Type != tc.typ || ev.Text != tc.text || ev.Tool != tc.tool || ev.SessionID != tc.sid {
			t.Fatalf("parse %q = %+v, want type=%q text=%q tool=%q session=%q", tc.line, ev, tc.typ, tc.text, tc.tool, tc.sid)
		}
	}
}

// TestParseEventLineRejectsGarbage checks the malformed-line path is reachable.
func TestParseEventLineRejectsGarbage(t *testing.T) {
	if _, err := parseEventLine("{this is not json"); err == nil {
		t.Fatal("expected an error for a malformed line")
	}
	if _, err := parseEventLine("   "); err == nil {
		t.Fatal("expected an error for a blank line")
	}
}

// TestReasonDescribe covers the turn-ending reason variants the Session
// `turn/end` union declares.
func TestReasonDescribe(t *testing.T) {
	cases := []struct {
		r    *reason
		want string
	}{
		{nil, "no final turn"},
		{&reason{}, "no final turn"},
		{&reason{Kind: "completed"}, "completed"},
		{&reason{Kind: "aborted", Cause: &struct {
			Kind string `json:"kind"`
		}{Kind: "user"}}, "aborted (user)"},
		{&reason{Kind: "error", Error: &struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{Code: "LLM_TIMEOUT", Message: "timed out"}}, "error LLM_TIMEOUT: timed out"},
		{&reason{Kind: "max-tokens"}, "max-tokens"},
	}
	for _, tc := range cases {
		if got := tc.r.describe(); got != tc.want {
			t.Fatalf("describe(%+v) = %q, want %q", tc.r, got, tc.want)
		}
	}
}

// TestTerminalTextStripsControls verifies terminal escape injection from model
// or tool output is removed before it reaches the terminal.
func TestTerminalTextStripsControls(t *testing.T) {
	in := "safe\x1b[31mred\x1b[0m \x07bell\x00nul\nnext\tline"
	got := terminalText(in)
	if strings.ContainsRune(got, '\x1b') || strings.ContainsRune(got, '\x07') || strings.ContainsRune(got, '\x00') {
		t.Fatalf("control characters survived: %q", got)
	}
	if !strings.Contains(got, "\n") || !strings.Contains(got, "\t") {
		t.Fatalf("layout characters were removed: %q", got)
	}
	if !strings.HasPrefix(got, "safe[31mred[0m") {
		t.Fatalf("unexpected rendering: %q", got)
	}
}

// TestRunUIRendersStream drives the renderer with a full run projection.
func TestRunUIRendersStream(t *testing.T) {
	var out, errOut bytes.Buffer
	ui := newRunUI(&out, &errOut, true, true, false)
	lines := []string{
		`{"type":"session","sessionId":"session-abc","cwd":"C:\\work"}`,
		`{"type":"status","phase":"turn_start","turn":1}`,
		`{"type":"status","phase":"step_start","turn":1,"step":1}`,
		`{"type":"thinking","text":"plan first"}`,
		`{"type":"tool_call","callId":"c1","tool":"read","input":{"path":"a.txt"}}`,
		`{"type":"tool_result","callId":"c1","status":"completed","result":"ok"}`,
		`{"type":"text","text":"Hello from DSH"}`,
		`{"type":"status","phase":"turn_end","turn":1,"reason":{"kind":"completed"}}`,
		`{"type":"final","sessionId":"session-abc","reason":{"kind":"completed"},"text":"Hello from DSH"}`,
	}
	for _, line := range lines {
		ev, parseErr := parseEventLine(line)
		if parseErr != nil {
			t.Fatalf("parse %q: %v", line, parseErr)
		}
		ui.event(ev)
	}
	ui.finishTurn()

	if got := out.String(); got != "Hello from DSH\n" {
		t.Fatalf("stdout = %q, want one copy of the answer", got)
	}
	for _, want := range []string{
		"session: session-abc",
		"phase=turn_start",
		"[thinking] plan first",
		`[tool] read {"path":"a.txt"}`,
		"[tool] read -> completed ok",
	} {
		if !strings.Contains(errOut.String(), want) {
			t.Fatalf("stderr missing %q:\n%s", want, errOut.String())
		}
	}
}

// TestRunUIFinishesTruncatedText checks the lossless final answer is printed
// when the bounded text record was cut.
func TestRunUIFinishesTruncatedText(t *testing.T) {
	var out, errOut bytes.Buffer
	ui := newRunUI(&out, &errOut, false, false, false)
	for _, line := range []string{
		`{"type":"text","text":"part one","truncated":true}`,
		`{"type":"final","sessionId":"s","reason":{"kind":"completed"},"text":"part one / part two"}`,
	} {
		ev, parseErr := parseEventLine(line)
		if parseErr != nil {
			t.Fatalf("parse: %v", parseErr)
		}
		ui.event(ev)
	}
	ui.finishTurn()
	if got := out.String(); !strings.Contains(got, "part two") {
		t.Fatalf("stdout = %q, want the lossless final text", got)
	}
}

// TestRunUISuppressesDuplicateFinal checks a complete stream is printed once.
func TestRunUISuppressesDuplicateFinal(t *testing.T) {
	var out, errOut bytes.Buffer
	ui := newRunUI(&out, &errOut, false, false, false)
	for _, line := range []string{
		`{"type":"text","text":"only once"}`,
		`{"type":"final","sessionId":"s","reason":{"kind":"completed"},"text":"only once"}`,
	} {
		ev, parseErr := parseEventLine(line)
		if parseErr != nil {
			t.Fatalf("parse: %v", parseErr)
		}
		ui.event(ev)
	}
	ui.finishTurn()
	if got := out.String(); strings.Count(got, "only once") != 1 {
		t.Fatalf("stdout = %q, want exactly one copy", got)
	}
}

// TestRunUIControlOutputIsFiltered checks escape bytes in every rendered field
// are removed before writing.
func TestRunUIControlOutputIsFiltered(t *testing.T) {
	var out, errOut bytes.Buffer
	ui := newRunUI(&out, &errOut, true, true, false)
	for _, line := range []string{
		`{"type":"thinking","text":"think \u001b[31mred\u001b[0m"}`,
		`{"type":"text","text":"answer \u001b[2Jcleared"}`,
		`{"type":"tool_call","callId":"c1","tool":"run","input":{"cmd":"x\u001b[31m"}}`,
	} {
		ev, parseErr := parseEventLine(line)
		if parseErr != nil {
			t.Fatalf("parse: %v", parseErr)
		}
		ui.event(ev)
	}
	if strings.ContainsRune(out.String(), '\x1b') || strings.ContainsRune(errOut.String(), '\x1b') {
		t.Fatalf("escape byte reached the terminal: out=%q err=%q", out.String(), errOut.String())
	}
}
