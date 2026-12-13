package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/memory"
)

// fakeSession is the update/view test double: it records route/model commands and
// runs a scripted turn that emits through the same chat.Sink the real runner uses.
type fakeSession struct {
	id        string
	workspace string
	events    []journal.RawEvent
	status    chat.Status
	sink      chat.Sink
	routes    []chat.RouteSpec
	model     string
	closed    bool
	bindErr   error
	turnFunc  func(ctx context.Context, sink chat.Sink) chat.Outcome

	compactReport *chat.CompactionReport
	compactErr    error
	compactCalls  int
	memoryStore   *memory.Store
}

func (session *fakeSession) SessionID() string   { return session.id }
func (session *fakeSession) SessionPath() string { return "/fake/" + session.id }
func (session *fakeSession) Workspace() string   { return session.workspace }
func (session *fakeSession) Close() error        { session.closed = true; return nil }
func (session *fakeSession) Events() []journal.RawEvent {
	return session.events
}
func (session *fakeSession) Memory() *memory.Store { return session.memoryStore }
func (session *fakeSession) Status() chat.Status   { return session.status }
func (session *fakeSession) RunTurn(ctx context.Context, text string) chat.Outcome {
	if session.turnFunc != nil {
		return session.turnFunc(ctx, session.sink)
	}
	return chat.Outcome{SessionID: session.id, Text: "ok", Reason: map[string]any{"kind": "completed"}, Completed: true}
}
func (session *fakeSession) Compact(ctx context.Context, options chat.CompactRunOptions) (*chat.CompactionReport, error) {
	session.compactCalls++
	return session.compactReport, session.compactErr
}
func (session *fakeSession) BindRoute(spec chat.RouteSpec) error {
	if session.bindErr != nil {
		return session.bindErr
	}
	session.routes = append(session.routes, spec)
	session.model = spec.Model
	session.status.Provider = spec.Provider
	session.status.Model = spec.Model
	session.status.Local = isLocalProviderName(spec.Provider)
	return nil
}
func (session *fakeSession) SetModel(model string) error {
	session.model = model
	session.status.Model = model
	return nil
}

// fakeOptions builds TUI options over a fake session.
func fakeOptions(t *testing.T, fake *fakeSession) Options {
	t.Helper()
	home := t.TempDir()
	config := chat.Config{
		Home:      home,
		Workspace: home + "/workspace",
		Model:     chat.DefaultModel,
		Provider:  chat.DefaultProvider,
		BaseURL:   "https://api.deepseek.com/anthropic",
		APIKey:    "test-key",
		Effort:    "off",
		MaxTokens: 4096,
		MaxSteps:  4,
	}
	fake.status.Provider = chat.DefaultProvider
	fake.status.Model = chat.DefaultModel
	fake.status.ContextWindow = 1_048_576
	fake.status.NextTurn = 1
	return Options{
		Version:        "test",
		Config:         config,
		Factory:        func(cfg chat.Config) (Session, error) { fake.sink = cfg.Sink; return fake, nil },
		LocalCacheRoot: home + "/local-cache",
		NoticeLifetime: time.Millisecond,
		Now:            func() time.Time { return time.UnixMilli(1_700_000_000_000) },
	}
}

// driver runs the model's commands the way the bubbletea runtime would, except
// that it never starts the persistent event pump (messages are fed directly).
type driver struct {
	t *testing.T
	m *Model
}

func newDriver(t *testing.T, options Options) *driver {
	t.Helper()
	t.Setenv("NO_COLOR", "1")
	m := NewModel(options)
	drive := &driver{t: t, m: m}
	drive.send(tea.WindowSizeMsg{Width: 100, Height: 32})
	m.creating = true
	drive.send(m.startSessionCmd(m.baseConfig, false)())
	return drive
}

func (drive *driver) send(message tea.Msg) {
	if message == nil {
		return
	}
	model, cmd := drive.m.Update(message)
	drive.m = model.(*Model)
	drive.runCmd(cmd)
}

func (drive *driver) runCmd(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	message := cmd()
	if batch, ok := message.(tea.BatchMsg); ok {
		for _, child := range batch {
			drive.runCmd(child)
		}
		return
	}
	drive.send(message)
}

// key sends one key press.
func (drive *driver) key(code rune, mod tea.KeyMod) {
	drive.send(tea.KeyPressMsg(tea.Key{Mod: mod, Code: code}))
}

// typeText inserts text the way the input loop does.
func (drive *driver) typeText(text string) {
	drive.send(tea.KeyPressMsg(tea.Key{Text: text, Code: []rune(text)[0]}))
}

// submit sets the input and presses Enter.
func (drive *driver) submit(text string) {
	drive.m.editor.SetValue(text)
	drive.key(tea.KeyEnter, 0)
}

// drainQueue feeds every buffered sink message into the model.
func (drive *driver) drainQueue() {
	for {
		select {
		case message := <-drive.m.queue:
			drive.send(message)
		default:
			return
		}
	}
}

// view returns the rendered plain screen.
func (drive *driver) view() string {
	return drive.m.View().Content
}

// transcriptText renders the retained transcript to one string for assertions.
func (drive *driver) transcriptText() string {
	var builder strings.Builder
	for _, entry := range drive.m.transcript.Entries() {
		builder.WriteString(entry.Kind.String())
		builder.WriteString("|")
		builder.WriteString(entry.Name)
		builder.WriteString("|")
		builder.WriteString(entry.Detail)
		builder.WriteString("|")
		builder.WriteString(entry.Text)
		builder.WriteString("\n")
	}
	return builder.String()
}

// String renders an entry kind for test assertions.
func (kind EntryKind) String() string { return string(kind) }

func TestModelSessionHydratesCommittedHistory(t *testing.T) {
	fake := &fakeSession{
		id:        "session-fake-resume",
		workspace: "D:/fake/workspace",
		events: []journal.RawEvent{
			{Type: "user/message", Seq: 0, Time: 1_700_000_000_000, Data: []byte(`{"role":"user","content":[{"type":"text","text":"old question"}],"source":{"kind":"user"},"id":"u1"}`)},
			{Type: "assistant/message", Seq: 1, Time: 1_700_000_001_000, Data: []byte(`{"turn":1,"step":1,"message":{"role":"assistant","content":[{"type":"reasoning","text":"thought"},{"type":"text","text":"old answer"}],"source":{"kind":"model","provider":"p","model":"m"},"id":"a1"}}`)},
			{Type: "tool/call", Seq: 2, Time: 1_700_000_002_000, Data: []byte(`{"turn":1,"step":1,"callId":"call-1","name":"read","arguments":"{\"path\":\"a.md\"}"}`)},
			{Type: "tool/result", Seq: 3, Time: 1_700_000_003_000, Data: []byte(`{"turn":1,"step":1,"message":{"role":"tool","source":{"kind":"tool","callId":"call-1"},"toolCallId":"call-1","content":[{"type":"text","text":"file body"}],"id":"t1"}}`)},
			{Type: "compaction/summary", Seq: 4, Time: 1_700_000_004_000, Data: []byte(`{"compactionId":"c1","summary":[{"type":"text","text":"earlier digest"}],"shadowedRange":{"start":0,"end":1},"shadowedSeqs":[0,1],"shadowedTokenCount":42}`)},
		},
	}
	drive := newDriver(t, fakeOptions(t, fake))
	rendered := drive.view()
	for _, want := range []string{"old question", "old answer", "thought", "read", "a.md", "file body", "compact", "earlier digest", "session-fake-resume"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("view does not contain %q:\n%s", want, rendered)
		}
	}
	if drive.m.session != fake || fake.closed {
		t.Fatalf("session not adopted or already closed: %v", fake.closed)
	}
}

func TestModelTurnPaintsCommittedEventsAndClearsLiveStream(t *testing.T) {
	fake := &fakeSession{id: "session-fake-turn", workspace: "D:/fake/workspace"}
	fake.turnFunc = func(ctx context.Context, sink chat.Sink) chat.Outcome {
		sink.TurnStart(1)
		sink.StepStart(1, 1)
		// Live deltas arrive first, then the committed blocks replace them.
		sink.(chat.StreamSink).StreamDelta(chat.DeltaText, "partial ")
		sink.(chat.StreamSink).StreamDelta(chat.DeltaReasoning, "thinking...")
		sink.Thinking("committed reasoning")
		sink.Text("committed answer")
		sink.ToolCall("call-1", "read", map[string]any{"path": "a.md"})
		sink.ToolResult("call-1", "completed", "file body", nil)
		sink.StepEnd(1, 1, nil)
		reason := map[string]any{"kind": "completed"}
		sink.TurnEnd(1, reason)
		sink.Final("session-fake-turn", reason, "committed answer")
		fake.status.NextTurn = 2
		return chat.Outcome{SessionID: "session-fake-turn", Text: "committed answer", Reason: reason, Completed: true}
	}
	drive := newDriver(t, fakeOptions(t, fake))
	drive.submit("please read a.md")
	// The driver settles commands synchronously; the fake turn completes before
	// submit returns, so only the settled state is observable here.
	drive.drainQueue()
	if drive.m.busy {
		t.Fatal("turn did not settle")
	}
	text := drive.transcriptText()
	for _, want := range []string{"user||you|please read a.md", "assistant||lin|committed answer", "thinking||thinking|committed reasoning", "tool_call|read|", "tool_result|read|completed|file body"} {
		if !strings.Contains(text, want) {
			t.Fatalf("transcript missing %q:\n%s", want, text)
		}
	}
	for _, notWant := range []string{"partial", "thinking..."} {
		if strings.Contains(text, notWant) {
			t.Fatalf("live delta leaked into committed transcript (%q):\n%s", notWant, text)
		}
	}
	if drive.m.streamText.Len() != 0 || drive.m.streamReasoning.Len() != 0 {
		t.Fatalf("live buffers not cleared: %q %q", drive.m.streamText.String(), drive.m.streamReasoning.String())
	}
	if !strings.Contains(drive.view(), "committed answer") {
		t.Fatalf("view missing committed answer:\n%s", drive.view())
	}
}

func TestModelTurnErrorBecomesErrorEntry(t *testing.T) {
	fake := &fakeSession{id: "session-fake-error", workspace: "D:/fake/workspace"}
	fake.turnFunc = func(ctx context.Context, sink chat.Sink) chat.Outcome {
		return chat.Outcome{
			SessionID: "session-fake-error",
			Reason:    map[string]any{"kind": "error", "error": map[string]any{"code": "HTTP_ERROR", "message": "boom"}},
			Err:       context.DeadlineExceeded,
		}
	}
	drive := newDriver(t, fakeOptions(t, fake))
	drive.submit("do the thing")
	drive.drainQueue()
	if !strings.Contains(drive.transcriptText(), "error|") {
		t.Fatalf("turn failure not painted: %s", drive.transcriptText())
	}
}

func TestModelCtrlCCancelsRunningTurn(t *testing.T) {
	fake := &fakeSession{id: "session-fake-cancel", workspace: "D:/fake/workspace"}
	started := make(chan struct{})
	finished := make(chan chat.Outcome, 1)
	fake.turnFunc = func(ctx context.Context, sink chat.Sink) chat.Outcome {
		close(started)
		<-ctx.Done()
		outcome := chat.Outcome{SessionID: "session-fake-cancel", Reason: map[string]any{"kind": "aborted"}, Err: ctx.Err()}
		finished <- outcome
		return outcome
	}
	drive := newDriver(t, fakeOptions(t, fake))
	drive.m.editor.SetValue("long task")
	_, turnCmd := drive.m.submit()
	if turnCmd == nil {
		t.Fatal("submit returned no turn command")
	}
	turnMessages := make(chan tea.Msg, 1)
	go func() { turnMessages <- turnCmd() }()
	<-started
	drive.key('c', tea.ModCtrl)
	if !drive.m.busy {
		t.Fatal("ctrl+c while busy cleared the busy flag before the turn settled")
	}
	outcome := <-finished
	drive.send(<-turnMessages)
	if outcome.Reason["kind"] != "aborted" {
		t.Fatalf("turn outcome = %+v", outcome)
	}
	if drive.m.busy {
		t.Fatal("turn still busy after cancellation settled")
	}
	text := drive.transcriptText()
	if !strings.Contains(text, "cancelled") && !strings.Contains(text, "aborted") {
		t.Fatalf("cancellation not painted: %s", text)
	}
}

func TestModelCtrlCRequiresTwoPressesWhenIdle(t *testing.T) {
	fake := &fakeSession{id: "session-fake-quit", workspace: "D:/fake/workspace"}
	drive := newDriver(t, fakeOptions(t, fake))
	drive.key('c', tea.ModCtrl)
	if drive.m.quitting {
		t.Fatal("one ctrl+c quit the idle TUI")
	}
	drive.key('c', tea.ModCtrl)
	if !drive.m.quitting {
		t.Fatal("second ctrl+c did not quit")
	}
	if !fake.closed {
		t.Fatal("session was not closed on quit")
	}
}

// TestModelQuitRefusedWhileBusy proves /quit cannot close the journal under a
// running turn; it cancels the turn instead and exits on a later /quit.
func TestModelQuitRefusedWhileBusy(t *testing.T) {
	fake := &fakeSession{id: "session-fake-quitbusy", workspace: "D:/fake/workspace"}
	started := make(chan struct{})
	settled := make(chan struct{})
	fake.turnFunc = func(ctx context.Context, sink chat.Sink) chat.Outcome {
		close(started)
		<-ctx.Done()
		close(settled)
		return chat.Outcome{SessionID: "session-fake-quitbusy", Reason: map[string]any{"kind": "aborted"}, Err: ctx.Err()}
	}
	drive := newDriver(t, fakeOptions(t, fake))
	drive.m.editor.SetValue("long task")
	_, turnCmd := drive.m.submit()
	turnMessages := make(chan tea.Msg, 1)
	go func() { turnMessages <- turnCmd() }()
	<-started
	drive.submit("/quit")
	if drive.m.quitting || fake.closed {
		t.Fatal("/quit quit while a turn was running")
	}
	<-settled
	drive.send(<-turnMessages)
	if drive.m.busy {
		t.Fatal("turn did not settle")
	}
	drive.submit("/quit")
	if !drive.m.quitting || !fake.closed {
		t.Fatalf("idle /quit did not exit/close: quitting=%v closed=%v", drive.m.quitting, fake.closed)
	}
}

func TestModelPasteIsInsertedNotSubmitted(t *testing.T) {
	fake := &fakeSession{id: "session-fake-paste", workspace: "D:/fake/workspace"}
	drive := newDriver(t, fakeOptions(t, fake))
	drive.send(tea.PasteMsg{Content: "first line\nsecond line"})
	if got := drive.m.editor.Value(); got != "first line\nsecond line" {
		t.Fatalf("pasted editor value = %q", got)
	}
	if drive.m.busy || strings.Contains(drive.transcriptText(), "user|") {
		t.Fatalf("paste submitted a turn: busy=%v transcript=%q", drive.m.busy, drive.transcriptText())
	}
	// Enter after the paste submits the whole block as one prompt.
	drive.key(tea.KeyEnter, 0)
	drive.drainQueue()
	if !strings.Contains(drive.transcriptText(), "first line") {
		t.Fatalf("enter after paste did not submit a prompt: %s", drive.transcriptText())
	}
}

func TestModelQuitCommandAndHelpOverlay(t *testing.T) {
	fake := &fakeSession{id: "session-fake-help", workspace: "D:/fake/workspace"}
	drive := newDriver(t, fakeOptions(t, fake))
	drive.submit("/help")
	if drive.m.overlay != OverlayHelp {
		t.Fatalf("overlay = %v", drive.m.overlay)
	}
	view := drive.view()
	if !strings.Contains(view, "keybindings") || !strings.Contains(view, "/compact") {
		t.Fatalf("help overlay missing content:\n%s", view)
	}
	drive.key(tea.KeyEscape, 0)
	if drive.m.overlay != OverlayNone {
		t.Fatalf("esc did not close help: %v", drive.m.overlay)
	}
	drive.submit("/quit")
	if !drive.m.quitting {
		t.Fatal("/quit did not quit")
	}
}

func TestModelModelAndProviderCommands(t *testing.T) {
	fake := &fakeSession{id: "session-fake-route", workspace: "D:/fake/workspace"}
	drive := newDriver(t, fakeOptions(t, fake))
	drive.submit("/model deepseek-pro")
	if fake.model != "deepseek-pro" {
		t.Fatalf("model = %q", fake.model)
	}
	drive.submit("/provider remote")
	if len(fake.routes) != 1 || fake.routes[0].Provider != chat.DefaultProvider || fake.routes[0].Model != "deepseek-pro" {
		t.Fatalf("remote route = %+v", fake.routes)
	}
	if drive.m.route != RouteRemote {
		t.Fatalf("route mode = %v", drive.m.route)
	}
	// A local switch needs a live record or a configured base URL.
	drive.submit("/provider local")
	if !strings.Contains(drive.transcriptText(), "route:") {
		t.Fatalf("local switch without a runtime did not report an error: %s", drive.transcriptText())
	}
}

func TestModelCompactCommand(t *testing.T) {
	fake := &fakeSession{id: "session-fake-compact", workspace: "D:/fake/workspace", status: chat.Status{CompactionCount: 1}}
	fake.compactReport = &chat.CompactionReport{
		SessionID: "session-fake-compact",
		Compaction: &chat.CompactionOutcome{
			CompactionID:       "c1",
			ShadowedTokenCount: 900,
			Summary:            "digest of the earlier turns",
		},
	}
	drive := newDriver(t, fakeOptions(t, fake))
	drive.submit("/compact")
	drive.drainQueue()
	if fake.compactCalls != 1 {
		t.Fatalf("compact calls = %d", fake.compactCalls)
	}
	text := drive.transcriptText()
	if !strings.Contains(text, "compaction||compacted 900 tokens -> checkpoint") || !strings.Contains(text, "digest of the earlier turns") {
		t.Fatalf("compaction marker missing:\n%s", text)
	}
}

func TestModelMemoryCommand(t *testing.T) {
	store, err := memory.Open(memory.Options{Path: t.TempDir() + "/memory.sqlite3", ReadWrite: true, SessionID: "session-fake-memory"})
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	fake := &fakeSession{id: "session-fake-memory", workspace: "D:/fake/workspace", memoryStore: store}
	drive := newDriver(t, fakeOptions(t, fake))
	drive.submit("/memory stats")
	// The memory read runs as a command, whose result is delivered synchronously
	// by the driver; the transcript then carries the rendered stats.
	text := drive.transcriptText()
	if !strings.Contains(text, "memory stats") || !strings.Contains(text, "active 0") {
		t.Fatalf("memory stats missing:\n%s", text)
	}
	drive.submit("/memory search nothing")
	if !strings.Contains(drive.transcriptText(), "memory search: nothing") {
		t.Fatalf("memory search missing:\n%s", drive.transcriptText())
	}
}

func TestModelSessionPickerListing(t *testing.T) {
	home := t.TempDir()
	fake := &fakeSession{id: "session-fake-picker", workspace: "D:/fake/workspace"}
	options := fakeOptions(t, fake)
	options.Config.Home = home
	drive := newDriver(t, options)
	drive.submit("/sessions")
	if drive.m.overlay != OverlaySessions {
		t.Fatalf("overlay = %v", drive.m.overlay)
	}
	if drive.m.picker.loading {
		t.Fatal("picker did not finish loading")
	}
	// No stored sessions: the overlay reports it instead of crashing.
	view := drive.view()
	if !strings.Contains(view, "sessions") || !strings.Contains(view, "no stored sessions") {
		t.Fatalf("picker view:\n%s", view)
	}
}

func TestModelScrolling(t *testing.T) {
	fake := &fakeSession{id: "session-fake-scroll", workspace: "D:/fake/workspace"}
	drive := newDriver(t, fakeOptions(t, fake))
	for index := 0; index < 120; index++ {
		drive.m.transcript.Append(Entry{Kind: EntryAssistant, Text: "line " + itoa(index)})
	}
	drive.send(tea.WindowSizeMsg{Width: 80, Height: 20})
	if !strings.Contains(drive.view(), "line 119") {
		t.Fatalf("bottom view missing newest line:\n%s", drive.view())
	}
	drive.key(tea.KeyHome, 0)
	if !strings.Contains(drive.view(), "line 0") {
		t.Fatalf("home did not show the oldest line:\n%s", drive.view())
	}
	drive.key(tea.KeyPgDown, 0)
	if drive.m.scroll <= 0 {
		t.Fatalf("pgdown did not move toward the bottom: %d", drive.m.scroll)
	}
	drive.key(tea.KeyEnd, 0)
	if drive.m.scroll != 0 || !strings.Contains(drive.view(), "line 119") {
		t.Fatalf("end did not follow the bottom: scroll=%d", drive.m.scroll)
	}
}

func TestModelViewStripsTerminalControls(t *testing.T) {
	fake := &fakeSession{id: "session-fake-ansi", workspace: "D:/fake/workspace"}
	fake.turnFunc = func(ctx context.Context, sink chat.Sink) chat.Outcome {
		sink.Text("\x1b[2J\x1b]52;c;c2VjcmV0\x07clean text")
		return chat.Outcome{SessionID: "session-fake-ansi", Reason: map[string]any{"kind": "completed"}, Completed: true}
	}
	drive := newDriver(t, fakeOptions(t, fake))
	drive.submit("go")
	drive.drainQueue()
	view := drive.view()
	if strings.ContainsRune(view, 0x1b) {
		t.Fatalf("view contains an escape sequence:\n%q", view)
	}
	if !strings.Contains(view, "clean text") {
		t.Fatalf("view lost the sanitized text:\n%s", view)
	}
}

func TestSinkTranslatesCommittedAndLiveStream(t *testing.T) {
	queue := make(chan tea.Msg, 32)
	sink := NewEventSink(queue)
	sink.Session("session-1", "/work")
	sink.TurnStart(1)
	sink.StepStart(1, 1)
	sink.StreamDelta(chat.DeltaText, "hi")
	sink.Thinking("thinking")
	sink.Text("answer")
	sink.ToolCall("call-1", "read", map[string]any{"path": "x"})
	sink.ToolResult("call-1", "completed", "body", nil)
	sink.StepEnd(1, 1, nil)
	sink.TurnEnd(1, map[string]any{"kind": "completed"})
	sink.Final("session-1", map[string]any{"kind": "completed"}, "answer")
	sink.Error("oops")
	sink.Compaction(&chat.CompactionReport{SessionID: "session-1"})
	close(queue)
	want := []string{"sessionEventMsg", "turnStartMsg", "stepStartMsg", "streamDeltaMsg", "thinkingMsg", "textMsg", "toolCallMsg", "toolResultMsg", "stepEndMsg", "turnEndMsg", "finalMsg", "sinkErrorMsg", "compactionEventMsg"}
	index := 0
	for message := range queue {
		if index >= len(want) {
			t.Fatalf("unexpected extra message %T", message)
		}
		got := strings.TrimPrefix(fmt.Sprintf("%T", message), "tui.")
		if got != want[index] {
			t.Fatalf("message[%d] = %s, want %s", index, got, want[index])
		}
		index++
	}
	if index != len(want) {
		t.Fatalf("messages = %d, want %d", index, len(want))
	}
}
