package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
)

// Messages of the TUI. The committed-event messages mirror the chat.Sink stream
// exactly; the rest carry the asynchronous results of the TUI's own commands
// (session creation, status snapshots, session listing, local-runtime control,
// compaction, memory reads).

// sessionEventMsg is chat.Sink.Session: the opening identity of a session.
type sessionEventMsg struct {
	SessionID string
	Cwd       string
}

// turnStartMsg is chat.Sink.TurnStart.
type turnStartMsg struct {
	Turn int
}

// stepStartMsg is chat.Sink.StepStart.
type stepStartMsg struct {
	Turn int
	Step int
}

// stepEndMsg is chat.Sink.StepEnd.
type stepEndMsg struct {
	Turn  int
	Step  int
	Usage *gateway.Usage
}

// turnEndMsg is chat.Sink.TurnEnd.
type turnEndMsg struct {
	Turn   int
	Reason any
}

// thinkingMsg is chat.Sink.Thinking: one committed reasoning block.
type thinkingMsg struct {
	Text string
}

// textMsg is chat.Sink.Text: one committed assistant text block.
type textMsg struct {
	Text string
}

// toolCallMsg is chat.Sink.ToolCall.
type toolCallMsg struct {
	CallID string
	Tool   string
	Input  any
}

// toolResultMsg is chat.Sink.ToolResult.
type toolResultMsg struct {
	CallID string
	Status string
	Result string
	Error  any
}

// finalMsg is chat.Sink.Final: the terminal event of one turn.
type finalMsg struct {
	SessionID string
	Reason    any
	Text      string
}

// sinkErrorMsg is chat.Sink.Error: a runner failure outside a turn.
type sinkErrorMsg struct {
	Message string
}

// streamDeltaMsg is an ephemeral live model delta (chat.StreamSink).
type streamDeltaMsg struct {
	Kind string
	Text string
}

// compactionEventMsg is one committed compaction report.
type compactionEventMsg struct {
	Report *chat.CompactionReport
}

// sessionReadyMsg reports a created or resumed session and its replayed
// history; the model hydrates the transcript from it.
type sessionReadyMsg struct {
	session   Session
	resumed   bool
	sessionID string
	err       error
}

// turnDoneMsg reports the settled outcome of one user turn.
type turnDoneMsg struct {
	outcome chat.Outcome
	err     error
}

// statusMsg carries one read-only runner status snapshot.
type statusMsg struct {
	status chat.Status
}

// sessionsLoadedMsg carries the session-picker listing.
type sessionsLoadedMsg struct {
	summaries []journal.SessionSummary
	err       error
}

// compactDoneMsg carries a manual compaction result.
type compactDoneMsg struct {
	report *chat.CompactionReport
	err    error
	dryRun bool
}

// memoryResultMsg carries a rendered /memory read.
type memoryResultMsg struct {
	title string
	lines []string
	err   error
}

// localActionResultMsg carries the outcome of /local start|stop|status.
type localActionResultMsg struct {
	action string
	title  string
	lines  []string
	record *local.PIDRecord
	err    error
}

// localProgressMsg carries one progress line from a local-runtime command. It
// updates the transient notice line rather than the transcript, so a download
// does not flood the scrollback.
type localProgressMsg struct {
	text string
}

// localHealthMsg carries one local-runtime /health probe result. The probe is
// periodic while the local route is active.
type localHealthMsg struct {
	up      bool
	detail  string
	baseURL string
	at      time.Time
}

// tickMsg drives the status line clock, the local health probe, and the spinner.
type tickMsg struct {
	at time.Time
}

// noticeTimeoutMsg expires the transient notice line.
type noticeTimeoutMsg struct {
	at time.Time
}

// waitForEvent returns the next sink message, or nil when the queue closes. The
// model re-issues it after every event, giving one outstanding reader for the
// lifetime of the program.
func waitForEvent(queue <-chan tea.Msg) tea.Cmd {
	return func() tea.Msg {
		message, ok := <-queue
		if !ok {
			return nil
		}
		return message
	}
}
