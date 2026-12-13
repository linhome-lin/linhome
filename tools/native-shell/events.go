// Package main is a small native terminal client for the Linhome
// (DeepSeek Harness) runtime. It drives one composed `headless` profile run at
// a time and renders its newline-delimited JSON projection in the terminal.
// The client launches the `dsh` launcher itself; it never embeds a browser, an
// Electron process, or a WebView, and it opens no listening port.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode/utf8"
)

// reason is the durable turn-ending reason projected by the headless runner as
// `final.reason`, and as the `reason` of a `turn_end` status event. The runner
// forwards the Session `turn/end` reason; the variants are declared in
// packages/core/session/src/types.ts (TurnEndReasonMap).
type reason struct {
	Kind  string `json:"kind"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Cause *struct {
		Kind string `json:"kind"`
	} `json:"reason,omitempty"`
}

// describe renders the reason for a terminal reader.
func (r *reason) describe() string {
	if r == nil {
		return "no final turn"
	}
	switch r.Kind {
	case "":
		return "no final turn"
	case "completed":
		return "completed"
	case "error":
		if r.Error != nil && (r.Error.Code != "" || r.Error.Message != "") {
			return fmt.Sprintf("error %s: %s", firstNonEmpty(r.Error.Code, "UNKNOWN"), r.Error.Message)
		}
		return "error"
	case "aborted":
		if r.Cause != nil && r.Cause.Kind != "" {
			return "aborted (" + r.Cause.Kind + ")"
		}
		return "aborted"
	default:
		return r.Kind
	}
}

// event is one record of the `dsh --profile headless --json` projection. The
// runner bounds every string except the terminal `final` event, so a text
// record can carry `truncated: true`. Unknown record kinds and unknown fields
// are ignored: the projection is a forward-compatible stream, not the Session
// log, and a shell built for one runner version must still consume the next.
type event struct {
	Type      string          `json:"type"`
	SessionID string          `json:"sessionId,omitempty"`
	Phase     string          `json:"phase,omitempty"`
	Turn      int             `json:"turn,omitempty"`
	Step      int             `json:"step,omitempty"`
	Text      string          `json:"text,omitempty"`
	Tool      string          `json:"tool,omitempty"`
	CallID    string          `json:"callId,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	Status    string          `json:"status,omitempty"`
	Result    string          `json:"result,omitempty"`
	Message   string          `json:"message,omitempty"`
	Reason    *reason         `json:"reason,omitempty"`
	Truncated bool            `json:"truncated,omitempty"`
}

// parseEventLine decodes one NDJSON record. A blank line is reported as an
// error so the caller can count it as malformed input.
func parseEventLine(line string) (event, error) {
	var ev event
	if strings.TrimSpace(line) == "" {
		return ev, fmt.Errorf("empty event line")
	}
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		return ev, err
	}
	return ev, nil
}

// terminalText removes control characters that would let model or tool output
// drive the terminal: C0 controls other than tab and newline, DEL, and C1
// controls. A browser sandbox bounds the Web GUI; a terminal has no such
// boundary, so every string this shell writes passes through this filter.
func terminalText(s string) string {
	if !strings.ContainsFunc(s, isTerminalControl) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if isTerminalControl(r) {
			return -1
		}
		return r
	}, s)
}

// isTerminalControl reports whether r can act as a terminal control character.
func isTerminalControl(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case r < 0x20, r == 0x7f:
		return true
	case r >= 0x80 && r <= 0x9f:
		return true
	default:
		return false
	}
}

// firstLine reduces a payload to its first non-empty line for activity output.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return s
}

// truncateRunes shortens s to at most n runes, marking the cut with "...".
func truncateRunes(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return string(runes[:n]) + "..."
}

// summarizeInput renders tool-call arguments compactly. The runner projects a
// parsed JSON value, or the raw text when the arguments cannot round-trip
// through JSON, so both forms reach this renderer.
func summarizeInput(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err == nil {
		return truncateRunes(firstLine(compact.String()), 200)
	}
	return truncateRunes(firstLine(string(raw)), 200)
}

// firstNonEmpty returns a when it is non-empty, otherwise b.
func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// finalState is the terminal projection recorded from a `final` event.
type finalState struct {
	text   string
	reason *reason
	seen   bool
}

// runUI renders one run's events. Assistant text goes to stdout so the shell
// stays pipe-friendly; session identity, tool activity, and diagnostics go to
// stderr. All writes are serialized because the child's stderr is drained by a
// separate goroutine.
type runUI struct {
	out          io.Writer
	err          io.Writer
	mu           sync.Mutex
	showThinking bool
	verbose      bool
	raw          bool

	callNames    map[string]string
	sessionShown bool
	sawText      bool
	sawTruncated bool
	final        *finalState
}

// newRunUI builds a renderer for one shell process.
func newRunUI(out, errOut io.Writer, showThinking, verbose, raw bool) *runUI {
	return &runUI{
		out:          out,
		err:          errOut,
		showThinking: showThinking,
		verbose:      verbose,
		raw:          raw,
		callNames:    make(map[string]string),
	}
}

// activity writes one sanitized activity line to stderr.
func (u *runUI) activity(format string, args ...any) {
	u.mu.Lock()
	defer u.mu.Unlock()
	fmt.Fprintf(u.err, format+"\n", args...)
}

// assistant writes sanitized assistant text to stdout, terminating the line
// when the payload does not already end with a newline.
func (u *runUI) assistant(text string) {
	text = terminalText(text)
	if text == "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	io.WriteString(u.out, text)
	if !strings.HasSuffix(text, "\n") {
		io.WriteString(u.out, "\n")
	}
}

// childStderr forwards one line of the child's stderr. In `--json` mode the
// runner keeps stderr to `dsh:` diagnostics, so the shell echoes it verbatim
// instead of re-parsing it.
func (u *runUI) childStderr(line string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	fmt.Fprintf(u.err, "! %s", terminalText(line))
	if !strings.HasSuffix(line, "\n") {
		fmt.Fprintln(u.err)
	}
}

// event renders one projected record.
func (u *runUI) event(ev event) {
	switch ev.Type {
	case "session":
		if ev.SessionID != "" && !u.sessionShown {
			u.sessionShown = true
			u.activity("session: %s", ev.SessionID)
		}
	case "status":
		if u.verbose {
			u.activity("status: phase=%s turn=%d step=%d reason=%s",
				firstNonEmpty(ev.Phase, "?"), ev.Turn, ev.Step, ev.Reason.describe())
		}
	case "thinking":
		if u.showThinking && ev.Text != "" {
			u.activity("[thinking] %s", strings.TrimRight(terminalText(ev.Text), "\n"))
		}
	case "text":
		if ev.Text == "" {
			return
		}
		u.sawText = true
		if ev.Truncated {
			u.sawTruncated = true
		}
		u.assistant(ev.Text)
	case "tool_call":
		if ev.CallID != "" && ev.Tool != "" {
			u.callNames[ev.CallID] = ev.Tool
		}
		u.activity("[tool] %s %s", firstNonEmpty(ev.Tool, "?"), summarizeInput(ev.Input))
	case "tool_result":
		name := u.callNames[ev.CallID]
		if name == "" {
			name = firstNonEmpty(ev.CallID, "?")
		}
		status := firstNonEmpty(ev.Status, "?")
		if ev.Truncated {
			status += " (truncated)"
		}
		if detail := truncateRunes(firstLine(ev.Result), 160); detail != "" {
			status += " " + detail
		}
		u.activity("[tool] %s -> %s", name, status)
	case "error":
		u.activity("[error] %s", terminalText(ev.Message))
	case "final":
		if ev.SessionID != "" && !u.sessionShown {
			u.sessionShown = true
			u.activity("session: %s", ev.SessionID)
		}
		u.final = &finalState{text: ev.Text, reason: ev.Reason, seen: true}
	default:
		if u.verbose {
			u.activity("event: %s", terminalText(ev.Type))
		}
	}
}

// finishTurn writes the lossless final answer when the bounded stream cannot
// have shown it: no text record arrived, or a text record was truncated. The
// `final` event is exempt from the runner's size caps, so it is the authoritative
// terminal answer. A complete stream already printed the same text.
func (u *runUI) finishTurn() {
	f := u.final
	if f == nil || f.text == "" {
		return
	}
	if u.sawText && !u.sawTruncated {
		return
	}
	u.assistant(f.text)
}
