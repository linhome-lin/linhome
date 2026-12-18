package board

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
)

func selfIntPtr(value int) *int    { return &value }
func selfBoolPtr(value bool) *bool { return &value }

// selfTestNow is the fixed clock used by the M22 self tests.
func selfTestNow() time.Time {
	return time.Date(2026, 12, 15, 11, 22, 0, 0, time.UTC)
}

// selfTestRawState wraps a raw "self" JSON value in a minimal schemaVersion 1
// state document, mirroring the M19/M20 state shape.
func selfTestRawState(selfJSON string) string {
	return `{"schemaVersion":1,"self":` + selfJSON + `}`
}

// selfTestState builds a state with a report and an auto suggestion: the report
// is two hours and twenty-two minutes old (stale) at selfTestNow.
func selfTestState() *State {
	state := Default()
	state.Self = &SelfState{
		Report: &SelfReport{
			Clarity: SelfClarityStrained,
			Load:    selfIntPtr(62),
			Health:  SelfHealthDegraded,
			Mood:    SelfMoodTired,
			Issue:   "lost a fact",
			Note:    "не могу вспомнить, о чём договорились",
			At:      "2026-12-15T09:00:00Z",
			Source:  SelfSourceSelf,
		},
		Auto: &SelfAuto{
			Clarity: SelfClarityStrained,
			Load:    selfIntPtr(70),
			Health:  SelfHealthOK,
			Issue:   "контекст 70%",
			At:      "2026-12-15T11:15:00Z",
			Source:  SelfSourceAuto,
			Basis: &SelfMetrics{
				ContextPercent: selfIntPtr(70),
				Compactions:    selfIntPtr(1),
				Errors:         selfIntPtr(0),
				Source:         "state+live",
				At:             "2026-12-15T11:15:00Z",
			},
		},
	}
	return state
}

func TestSelfOldStateLoadsWithoutSelf(t *testing.T) {
	// An M19/M20 state document has no "self" key: it must load unchanged, keep
	// schemaVersion 1, and resolve to the honest "не сообщалось" indicator.
	path := filepath.Join(t.TempDir(), "board-state.json")
	oldState := `{
  "schemaVersion": 1,
  "updatedAt": "2026-12-15T11:20:00Z",
  "brain": {"mode": "remote", "provider": "deepseek", "model": "deepseek-flash"},
  "availability": {"state": "busy", "note": "Работаю"},
  "notes": [{"id": "n-1", "from": "Dima", "text": "Привет", "createdAt": "2026-12-15T10:00:00Z", "read": false}],
  "task": "M20 live board",
  "worklog": [{"at": "2026-12-15T10:30:00Z", "text": "Пишу"}],
  "context": {"phase": "working", "percent": 43, "note": "21k/49k", "updatedAt": "2026-12-15T11:00:00Z"}
}`
	if err := os.WriteFile(path, []byte(oldState), 0o600); err != nil {
		t.Fatalf("write old state: %v", err)
	}
	state, exists, err := Load(path)
	if err != nil {
		t.Fatalf("load old state: %v", err)
	}
	if !exists || state.SchemaVersion != SchemaVersion {
		t.Fatalf("old state: exists=%t schema=%d", exists, state.SchemaVersion)
	}
	if state.Self != nil {
		t.Fatalf("old state gained self data: %+v", state.Self)
	}
	effective := ResolveSelf(state)
	if effective.Source != SelfSourceNone || effective.Clarity != "" || effective.Load != nil || effective.Health != "" || effective.Mood != "" || effective.Issue != "" || effective.Note != "" {
		t.Fatalf("effective self for old state = %+v", effective)
	}
	if line := FormatSelfLine(effective, selfTestNow()); line != "Лин: состояние не сообщалось" {
		t.Fatalf("self line = %q", line)
	}
	show := BuildSelfShow(state, path, true, selfTestNow(), time.UTC)
	if show.Source != SelfSourceNone || show.SourceLabel != "" || show.Stale || show.Report != nil || show.Auto != nil {
		t.Fatalf("self show for old state = %+v", show)
	}
	if show.Line != "Лин: состояние не сообщалось" || show.Issue != "" || show.Note != "" {
		t.Fatalf("self show line/issue/note = %q / %q / %q", show.Line, show.Issue, show.Note)
	}
	status := BuildStatus(state, path, true, selfTestNow(), time.UTC)
	if status.Self != nil || status.SelfEffective.Source != SelfSourceNone || status.SelfStale || status.SelfSourceLabel != "" || status.SelfIssue != "" {
		t.Fatalf("status self fields = self:%+v effective:%+v label:%q stale:%t issue:%q", status.Self, status.SelfEffective, status.SelfSourceLabel, status.SelfStale, status.SelfIssue)
	}
	if status.SelfText != "Лин: состояние не сообщалось" {
		t.Fatalf("status SelfText = %q", status.SelfText)
	}
	// Saving an old state must not add a "self" object (omitempty: the M19/M20
	// document shape is preserved when nothing is reported).
	if err := Save(path, state); err != nil {
		t.Fatalf("resave old state: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read resaved state: %v", err)
	}
	if strings.Contains(string(raw), `"self"`) {
		t.Fatalf("resaved old state gained a self key:\n%s", raw)
	}
}

func TestSelfJSONRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "board-state.json")
	now := testInstant()
	state := Default()
	if err := state.SetTask("M22 indicator", now.Add(-time.Minute)); err != nil {
		t.Fatalf("set task: %v", err)
	}
	report := SelfReport{
		Clarity: SelfClarityStrained,
		Load:    selfIntPtr(62),
		Health:  SelfHealthDegraded,
		Mood:    SelfMoodTired,
		Issue:   "lost a fact",
		Note:    "не могу вспомнить, о чём договорились",
	}
	if err := state.SetSelfReport(report, now); err != nil {
		t.Fatalf("set self report: %v", err)
	}
	auto := DeriveSelfAuto(SelfMetrics{
		ContextPercent: selfIntPtr(70),
		Compactions:    selfIntPtr(2),
		Errors:         selfIntPtr(1),
		Queue:          selfIntPtr(3),
		ActiveTasks:    selfIntPtr(1),
		Source:         "state+prepare",
	}, now)
	if err := state.SetSelfAuto(auto, now); err != nil {
		t.Fatalf("set self auto: %v", err)
	}
	if err := Save(path, state); err != nil {
		t.Fatalf("save: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved state: %v", err)
	}
	for _, want := range []string{
		`"schemaVersion": 1`,
		`"self": {`,
		`"report": {`,
		`"clarity": "strained"`,
		`"load": 62`,
		`"health": "degraded"`,
		`"mood": "tired"`,
		`"issue": "lost a fact"`,
		`"source": "self"`,
		`"auto": {`,
		`"basis": {`,
		`"contextPercent": 70`,
		`"source": "state+prepare"`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("saved self JSON missing %s:\n%s", want, raw)
		}
	}
	loaded, exists, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !exists {
		t.Fatal("load reports exists=false")
	}
	if !reflect.DeepEqual(loaded, state) {
		t.Fatalf("self roundtrip mismatch:\nloaded: %+v\nstate:  %+v", loaded, state)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "board-state.json" {
		t.Fatalf("state dir has leftovers: %v", entries)
	}
}

func TestSelfHandEditedNormalization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board-state.json")
	raw := `{
  "schemaVersion": 1,
  "self": {
    "futureTopLevel": true,
    "report": {
      "clarity": " STRAINED ",
      "load": 62,
      "health": " DEGRADED ",
      "mood": " TIRED ",
      "issue": " line one\nline two ",
      "note": " first\r\nsecond ",
      "at": "2026-12-15T12:00:00+03:00",
      "source": "SELF",
      "futureReportField": 1
    },
    "auto": {
      "clarity": "FOGGY",
      "load": 70,
      "health": "OK",
      "issue": " context 70% ",
      "at": "2026-12-15T11:15:00+03:00",
      "source": "AUTO",
      "basis": {
        "contextPercent": 70,
        "queue": 1,
        "health": "OK",
        "source": " state ",
        "at": "2026-12-15T11:15:00+03:00",
        "futureBasisField": "ignored"
      }
    }
  }
}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	state, exists, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !exists || state.Self == nil || state.Self.Report == nil || state.Self.Auto == nil {
		t.Fatalf("self block not loaded: exists=%t state=%+v", exists, state.Self)
	}
	report := state.Self.Report
	if report.Clarity != SelfClarityStrained || report.Health != SelfHealthDegraded || report.Mood != SelfMoodTired {
		t.Fatalf("report enums = %+v", report)
	}
	if report.Load == nil || *report.Load != 62 {
		t.Fatalf("report load = %v", report.Load)
	}
	if report.Issue != "line one line two" || report.Note != "first second" {
		t.Fatalf("report text = %q / %q", report.Issue, report.Note)
	}
	if report.At != "2026-12-15T09:00:00Z" || report.Source != SelfSourceSelf {
		t.Fatalf("report at/source = %q / %q", report.At, report.Source)
	}
	auto := state.Self.Auto
	if auto.Clarity != SelfClarityFoggy || auto.Health != SelfHealthOK || auto.Issue != "context 70%" {
		t.Fatalf("auto = %+v", auto)
	}
	if auto.At != "2026-12-15T08:15:00Z" || auto.Source != SelfSourceAuto {
		t.Fatalf("auto at/source = %q / %q", auto.At, auto.Source)
	}
	if auto.Basis == nil || auto.Basis.Health != SelfHealthOK || auto.Basis.Source != "state" || auto.Basis.At != "2026-12-15T08:15:00Z" {
		t.Fatalf("auto basis = %+v", auto.Basis)
	}

	// Empty / field-less self objects normalize to absent.
	for _, rawSelf := range []string{`{}`, `{"report":{}}`, `{"auto":{}}`, `{"auto":{"basis":{"queue":1}}}`, `{"report":{"at":"2026-12-15T09:00:00Z","source":"self"}}`} {
		emptyPath := filepath.Join(t.TempDir(), "board-state.json")
		if err := os.WriteFile(emptyPath, []byte(selfTestRawState(rawSelf)), 0o600); err != nil {
			t.Fatalf("write %s: %v", rawSelf, err)
		}
		emptyState, _, loadErr := Load(emptyPath)
		if loadErr != nil {
			t.Fatalf("load %s: %v", rawSelf, loadErr)
		}
		if emptyState.Self != nil {
			t.Fatalf("empty self %s did not normalize to nil: %+v", rawSelf, emptyState.Self)
		}
	}
}

func TestSelfLoadRejectsMalformed(t *testing.T) {
	long := strings.Repeat("x", MaxSelfIssueBytes+1)
	longNote := strings.Repeat("n", MaxSelfNoteBytes+1)
	longSource := strings.Repeat("s", MaxSelfSourceBytes+1)
	cases := []struct {
		name string
		self string
		want string
	}{
		{name: "report clarity", self: `{"report":{"clarity":"sleepy"}}`, want: "self.report.clarity"},
		{name: "report load high", self: `{"report":{"load":101}}`, want: "self.report.load"},
		{name: "report load negative", self: `{"report":{"load":-1}}`, want: "self.report.load"},
		{name: "report health", self: `{"report":{"health":"sick"}}`, want: "self.report.health"},
		{name: "report mood", self: `{"report":{"mood":"angry"}}`, want: "self.report.mood"},
		{name: "report issue long", self: fmt.Sprintf(`{"report":{"issue":%q}}`, long), want: "self.report.issue"},
		{name: "report note long", self: fmt.Sprintf(`{"report":{"note":%q}}`, longNote), want: "self.report.note"},
		{name: "report at bad", self: `{"report":{"clarity":"clear","at":"yesterday"}}`, want: "self.report.at"},
		{name: "report source wrong", self: `{"report":{"clarity":"clear","source":"auto"}}`, want: "self.report.source"},
		{name: "auto clarity", self: `{"auto":{"clarity":"sleepy"}}`, want: "self.auto.clarity"},
		{name: "auto load", self: `{"auto":{"load":101}}`, want: "self.auto.load"},
		{name: "auto health", self: `{"auto":{"health":"sick"}}`, want: "self.auto.health"},
		{name: "auto issue long", self: fmt.Sprintf(`{"auto":{"issue":%q}}`, long), want: "self.auto.issue"},
		{name: "auto at bad", self: `{"auto":{"clarity":"clear","at":"yesterday"}}`, want: "self.auto.at"},
		{name: "auto source wrong", self: `{"auto":{"clarity":"clear","source":"self"}}`, want: "self.auto.source"},
		{name: "basis context high", self: `{"auto":{"clarity":"clear","basis":{"contextPercent":101}}}`, want: "self.auto.basis.contextPercent"},
		{name: "basis context negative", self: `{"auto":{"clarity":"clear","basis":{"contextPercent":-1}}}`, want: "self.auto.basis.contextPercent"},
		{name: "basis compactions negative", self: `{"auto":{"clarity":"clear","basis":{"compactions":-1}}}`, want: "self.auto.basis.compactions"},
		{name: "basis errors negative", self: `{"auto":{"clarity":"clear","basis":{"errors":-1}}}`, want: "self.auto.basis.errors"},
		{name: "basis queue negative", self: `{"auto":{"clarity":"clear","basis":{"queue":-1}}}`, want: "self.auto.basis.queue"},
		{name: "basis activeTasks negative", self: `{"auto":{"clarity":"clear","basis":{"activeTasks":-1}}}`, want: "self.auto.basis.activeTasks"},
		{name: "basis health", self: `{"auto":{"clarity":"clear","basis":{"health":"sick"}}}`, want: "self.auto.basis.health"},
		{name: "basis lastError long", self: fmt.Sprintf(`{"auto":{"clarity":"clear","basis":{"lastError":%q}}}`, long), want: "self.auto.basis.lastError"},
		{name: "basis source long", self: fmt.Sprintf(`{"auto":{"clarity":"clear","basis":{"source":%q}}}`, longSource), want: "self.auto.basis.source"},
		{name: "basis at bad", self: `{"auto":{"clarity":"clear","basis":{"at":"yesterday"}}}`, want: "self.auto.basis.at"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "board-state.json")
			raw := selfTestRawState(testCase.self)
			if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			state, exists, err := Load(path)
			if err == nil {
				t.Fatalf("Load accepted malformed self: %+v", state)
			}
			if state != nil || !exists {
				t.Fatalf("Load error = state=%v exists=%t", state, exists)
			}
			if !journal.IsData(err) {
				t.Fatalf("error is not a data error: %v", err)
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error %q does not mention %q", err, testCase.want)
			}
			after, readErr := os.ReadFile(path)
			if readErr != nil || string(after) != raw {
				t.Fatalf("malformed state was rewritten: %q err=%v", after, readErr)
			}
		})
	}
}

func TestSetSelfReportAndClear(t *testing.T) {
	now := testInstant()
	state := Default()
	auto := DeriveSelfAuto(SelfMetrics{ContextPercent: selfIntPtr(70), Errors: selfIntPtr(0)}, now)
	if err := state.SetSelfAuto(auto, now); err != nil {
		t.Fatalf("set auto: %v", err)
	}
	report := SelfReport{
		Clarity: SelfClarityStrained,
		Load:    selfIntPtr(62),
		Health:  SelfHealthDegraded,
		Mood:    SelfMoodTired,
		Issue:   " line one\nline two ",
		Note:    " first\r\nsecond ",
	}
	if err := state.SetSelfReport(report, now); err != nil {
		t.Fatalf("set report: %v", err)
	}
	if state.UpdatedAt != now.UTC().Format(time.RFC3339) {
		t.Fatalf("updatedAt = %q", state.UpdatedAt)
	}
	saved := state.Self.Report
	if saved == nil {
		t.Fatal("report was not stored")
	}
	if saved.Clarity != SelfClarityStrained || saved.Health != SelfHealthDegraded || saved.Mood != SelfMoodTired {
		t.Fatalf("report enums = %+v", saved)
	}
	if saved.Load == nil || *saved.Load != 62 {
		t.Fatalf("report load = %v", saved.Load)
	}
	if saved.Issue != "line one line two" || saved.Note != "first second" {
		t.Fatalf("report text = %q / %q", saved.Issue, saved.Note)
	}
	if saved.At != now.UTC().Format(time.RFC3339) || saved.Source != SelfSourceSelf {
		t.Fatalf("report at/source = %q / %q", saved.At, saved.Source)
	}
	if state.Self.Auto == nil || state.Self.Auto.Load == nil || *state.Self.Auto.Load != 70 {
		t.Fatalf("set report clobbered auto: %+v", state.Self.Auto)
	}

	// Full replace: omitted fields are cleared and fall back to auto.
	if err := state.SetSelfReport(SelfReport{Clarity: SelfClarityClear}, now.Add(time.Minute)); err != nil {
		t.Fatalf("replace report: %v", err)
	}
	saved = state.Self.Report
	if saved.Clarity != SelfClarityClear || saved.Load != nil || saved.Health != "" || saved.Mood != "" || saved.Issue != "" || saved.Note != "" {
		t.Fatalf("full replace kept old fields: %+v", saved)
	}
	effective := ResolveSelf(state)
	if effective.Health != SelfHealthOK || effective.Load == nil || *effective.Load != 70 || effective.Clarity != SelfClarityClear {
		t.Fatalf("effective after partial report = %+v", effective)
	}
	if effective.Source != SelfSourceMixed {
		t.Fatalf("effective source = %q, want mixed", effective.Source)
	}

	// Invalid input is a usage error and leaves the state untouched.
	invalid := []SelfReport{
		{},
		{Clarity: "sleepy"},
		{Load: selfIntPtr(101)},
		{Load: selfIntPtr(-1)},
		{Health: "sick"},
		{Mood: "angry"},
		{Issue: strings.Repeat("x", MaxSelfIssueBytes+1)},
		{Note: strings.Repeat("n", MaxSelfNoteBytes+1)},
	}
	for _, candidate := range invalid {
		snapshot := *state
		err := state.SetSelfReport(candidate, now)
		if err == nil {
			t.Fatalf("SetSelfReport(%+v) was accepted", candidate)
		}
		if !strings.Contains(err.Error(), "self report") {
			t.Fatalf("error for %+v = %v", candidate, err)
		}
		if !reflect.DeepEqual(*state, snapshot) {
			t.Fatalf("failed SetSelfReport(%+v) mutated the state", candidate)
		}
	}

	// clear report keeps auto; clear auto keeps report; clear all removes both.
	if !state.ClearSelfReport(now) {
		t.Fatal("ClearSelfReport reported no change")
	}
	if state.Self == nil || state.Self.Report != nil || state.Self.Auto == nil {
		t.Fatalf("after clear report = %+v", state.Self)
	}
	if state.ClearSelfReport(now) {
		t.Fatal("second ClearSelfReport reported a change")
	}
	effective = ResolveSelf(state)
	if effective.Source != SelfSourceAuto || effective.Health != SelfHealthOK {
		t.Fatalf("effective after clear = %+v", effective)
	}
	if !state.ClearSelfAuto(now) {
		t.Fatal("ClearSelfAuto reported no change")
	}
	if state.Self != nil {
		t.Fatalf("empty self block kept after clear: %+v", state.Self)
	}
	if state.ClearSelfAuto(now) || state.ClearSelf(now) {
		t.Fatal("clear on an empty self block reported a change")
	}

	// clear --all drops both at once.
	if err := state.SetSelfReport(SelfReport{Mood: SelfMoodCalm}, now); err != nil {
		t.Fatalf("set report: %v", err)
	}
	if err := state.SetSelfAuto(auto, now); err != nil {
		t.Fatalf("set auto: %v", err)
	}
	if !state.ClearSelf(now) || state.Self != nil {
		t.Fatalf("ClearSelf left %+v", state.Self)
	}
	if ResolveSelf(state).Source != SelfSourceNone {
		t.Fatalf("effective after ClearSelf = %+v", ResolveSelf(state))
	}

	// SetSelfAuto rejects an empty suggestion and stamps time/source otherwise.
	if err := state.SetSelfAuto(SelfAuto{}, now); err == nil {
		t.Fatal("SetSelfAuto accepted an empty suggestion")
	}
	derived := DeriveSelfAuto(SelfMetrics{ContextPercent: selfIntPtr(10)}, time.Time{})
	if err := state.SetSelfAuto(derived, now); err != nil {
		t.Fatalf("set derived auto: %v", err)
	}
	if state.Self.Auto.Source != SelfSourceAuto || state.Self.Auto.At == "" {
		t.Fatalf("auto source/at = %+v", state.Self.Auto)
	}
	if state.Self.Auto.Basis == nil || state.Self.Auto.Basis.ContextPercent == nil || *state.Self.Auto.Basis.ContextPercent != 10 {
		t.Fatalf("auto basis = %+v", state.Self.Auto.Basis)
	}
}

func TestDeriveSelfAuto(t *testing.T) {
	now := selfTestNow()
	cases := []struct {
		name    string
		metrics SelfMetrics
		clarity string
		load    *int
		health  string
		issue   string
		empty   bool
	}{
		{name: "no metrics", metrics: SelfMetrics{}, empty: true},
		{name: "zero queue/tasks only", metrics: SelfMetrics{Queue: selfIntPtr(0), ActiveTasks: selfIntPtr(0)}, empty: true},
		{name: "context 10", metrics: SelfMetrics{ContextPercent: selfIntPtr(10)}, clarity: SelfClarityClear, load: selfIntPtr(10)},
		{name: "context 49", metrics: SelfMetrics{ContextPercent: selfIntPtr(49)}, clarity: SelfClarityClear, load: selfIntPtr(49)},
		{name: "context 50", metrics: SelfMetrics{ContextPercent: selfIntPtr(50)}, clarity: SelfClarityFoggy, load: selfIntPtr(50)},
		{name: "context 69", metrics: SelfMetrics{ContextPercent: selfIntPtr(69)}, clarity: SelfClarityFoggy, load: selfIntPtr(69)},
		{name: "context 70", metrics: SelfMetrics{ContextPercent: selfIntPtr(70)}, clarity: SelfClarityStrained, load: selfIntPtr(70), issue: "контекст 70%"},
		{name: "context 84", metrics: SelfMetrics{ContextPercent: selfIntPtr(84)}, clarity: SelfClarityStrained, load: selfIntPtr(84), issue: "контекст 84%"},
		{name: "context 85", metrics: SelfMetrics{ContextPercent: selfIntPtr(85)}, clarity: SelfClarityOverloaded, load: selfIntPtr(85), issue: "контекст 85%"},
		{name: "compactions 0 only", metrics: SelfMetrics{Compactions: selfIntPtr(0)}, clarity: SelfClarityClear},
		{name: "compactions 1 only", metrics: SelfMetrics{Compactions: selfIntPtr(1)}, clarity: SelfClarityFoggy},
		{name: "errors 1 only", metrics: SelfMetrics{Errors: selfIntPtr(1)}, clarity: SelfClarityStrained, health: SelfHealthDegraded, issue: "ошибки: 1"},
		{name: "errors 2", metrics: SelfMetrics{Errors: selfIntPtr(2)}, clarity: SelfClarityStrained, health: SelfHealthDegraded, issue: "ошибки: 2"},
		{name: "errors 3", metrics: SelfMetrics{Errors: selfIntPtr(3)}, clarity: SelfClarityOverloaded, health: SelfHealthError, issue: "ошибки: 3"},
		{name: "errors 0", metrics: SelfMetrics{Errors: selfIntPtr(0)}, clarity: SelfClarityClear, health: SelfHealthOK},
		{name: "compaction active", metrics: SelfMetrics{CompactionActive: selfBoolPtr(true)}, clarity: SelfClarityStrained, issue: "компакция идёт"},
		{name: "compaction active at 70", metrics: SelfMetrics{CompactionActive: selfBoolPtr(true), ContextPercent: selfIntPtr(70)}, clarity: SelfClarityOverloaded, load: selfIntPtr(70), issue: "компакция идёт"},
		{name: "queue 5", metrics: SelfMetrics{Queue: selfIntPtr(5)}, load: selfIntPtr(50), issue: "очередь: 5"},
		{name: "queue 4", metrics: SelfMetrics{Queue: selfIntPtr(4)}, load: selfIntPtr(40)},
		{name: "active tasks 2", metrics: SelfMetrics{ActiveTasks: selfIntPtr(2)}, load: selfIntPtr(40)},
		{name: "queue 3 active 1", metrics: SelfMetrics{Queue: selfIntPtr(3), ActiveTasks: selfIntPtr(1)}, load: selfIntPtr(50)},
		{name: "context beats queue level", metrics: SelfMetrics{ContextPercent: selfIntPtr(34), Queue: selfIntPtr(1), ActiveTasks: selfIntPtr(1)}, clarity: SelfClarityClear, load: selfIntPtr(34)},
		{name: "queue level beats context", metrics: SelfMetrics{ContextPercent: selfIntPtr(20), Queue: selfIntPtr(6)}, clarity: SelfClarityClear, load: selfIntPtr(60), issue: "очередь: 6"},
		{name: "queue level capped", metrics: SelfMetrics{Queue: selfIntPtr(20)}, load: selfIntPtr(100), issue: "очередь: 20"},
		{name: "context 0 with zero queue", metrics: SelfMetrics{ContextPercent: selfIntPtr(0), Queue: selfIntPtr(0), ActiveTasks: selfIntPtr(0)}, clarity: SelfClarityClear, load: selfIntPtr(0)},
		{name: "reachable false", metrics: SelfMetrics{Reachable: selfBoolPtr(false)}, health: SelfHealthError},
		{name: "reachable true", metrics: SelfMetrics{Reachable: selfBoolPtr(true)}, health: SelfHealthOK},
		{name: "reachable true with errors", metrics: SelfMetrics{Reachable: selfBoolPtr(true), Errors: selfIntPtr(1)}, clarity: SelfClarityStrained, health: SelfHealthDegraded, issue: "ошибки: 1"},
		{name: "explicit health override", metrics: SelfMetrics{Health: SelfHealthError, ContextPercent: selfIntPtr(10)}, clarity: SelfClarityClear, load: selfIntPtr(10), health: SelfHealthError},
		{name: "lastError wins issue", metrics: SelfMetrics{LastError: "tool denied", Errors: selfIntPtr(1), ContextPercent: selfIntPtr(70)}, clarity: SelfClarityStrained, load: selfIntPtr(70), health: SelfHealthDegraded, issue: "tool denied"},
		{name: "lastError clips", metrics: SelfMetrics{LastError: strings.Repeat("я", MaxSelfIssueBytes)}, issue: strings.Repeat("я", 126) + "…"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			auto := DeriveSelfAuto(testCase.metrics, now)
			if got := SelfAutoEmpty(auto); got != testCase.empty {
				t.Fatalf("SelfAutoEmpty = %t, want %t (auto=%+v)", got, testCase.empty, auto)
			}
			if auto.Clarity != testCase.clarity {
				t.Fatalf("clarity = %q, want %q", auto.Clarity, testCase.clarity)
			}
			if !equalIntPtr(auto.Load, testCase.load) {
				t.Fatalf("load = %v, want %v", intPtrText(auto.Load), intPtrText(testCase.load))
			}
			if auto.Health != testCase.health {
				t.Fatalf("health = %q, want %q", auto.Health, testCase.health)
			}
			if auto.Issue != testCase.issue {
				t.Fatalf("issue = %q, want %q", auto.Issue, testCase.issue)
			}
			if auto.Source != SelfSourceAuto || auto.At != now.UTC().Format(time.RFC3339) {
				t.Fatalf("auto source/at = %q / %q", auto.Source, auto.At)
			}
			if auto.Basis == nil || auto.Basis.At != auto.At {
				t.Fatalf("auto basis at = %+v", auto.Basis)
			}
		})
	}

	// The observation time supplied by the metrics is preserved verbatim.
	observed := "2026-12-15T08:00:00Z"
	auto := DeriveSelfAuto(SelfMetrics{ContextPercent: selfIntPtr(10), At: observed}, now)
	if auto.At != observed || auto.Basis == nil || auto.Basis.At != observed {
		t.Fatalf("observation time = %q / %+v", auto.At, auto.Basis)
	}
}

func equalIntPtr(left, right *int) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func intPtrText(value *int) string {
	if value == nil {
		return "nil"
	}
	return fmt.Sprintf("%d", *value)
}

func TestResolveSelfPrecedence(t *testing.T) {
	t.Run("none", func(t *testing.T) {
		effective := ResolveSelf(Default())
		if effective.Source != SelfSourceNone || effective.Clarity != "" || effective.Load != nil || effective.Health != "" || effective.Mood != "" || effective.Issue != "" || effective.Note != "" || effective.ReportAt != "" || effective.AutoAt != "" {
			t.Fatalf("effective = %+v", effective)
		}
		if got := ResolveSelf(nil); got.Source != SelfSourceNone {
			t.Fatalf("nil state effective = %+v", got)
		}
	})
	t.Run("report only", func(t *testing.T) {
		state := Default()
		state.Self = &SelfState{Report: &SelfReport{Clarity: SelfClarityClear, Health: SelfHealthOK, At: "2026-12-15T11:00:00Z"}}
		effective := ResolveSelf(state)
		if effective.Source != SelfSourceSelf || effective.Clarity != SelfClarityClear || effective.Health != SelfHealthOK {
			t.Fatalf("effective = %+v", effective)
		}
		if effective.ReportAt != "2026-12-15T11:00:00Z" || effective.AutoAt != "" {
			t.Fatalf("at fields = %q / %q", effective.ReportAt, effective.AutoAt)
		}
	})
	t.Run("auto only", func(t *testing.T) {
		state := Default()
		state.Self = &SelfState{Auto: &SelfAuto{Clarity: SelfClarityFoggy, Load: selfIntPtr(55), Issue: "контекст 55%", At: "2026-12-15T11:15:00Z"}}
		effective := ResolveSelf(state)
		if effective.Source != SelfSourceAuto || effective.Clarity != SelfClarityFoggy || effective.Load == nil || *effective.Load != 55 || effective.Issue != "контекст 55%" {
			t.Fatalf("effective = %+v", effective)
		}
		if effective.ReportAt != "" || effective.AutoAt != "2026-12-15T11:15:00Z" {
			t.Fatalf("at fields = %q / %q", effective.ReportAt, effective.AutoAt)
		}
	})
	t.Run("report wins and auto fills", func(t *testing.T) {
		state := Default()
		state.Self = &SelfState{
			Report: &SelfReport{
				Clarity: SelfClarityStrained,
				Health:  SelfHealthDegraded,
				Mood:    SelfMoodTired,
				Issue:   "lost a fact",
				Note:    "не могу вспомнить",
				At:      "2026-12-15T09:00:00Z",
			},
			Auto: &SelfAuto{
				Clarity: SelfClarityClear,
				Load:    selfIntPtr(70),
				Health:  SelfHealthOK,
				Issue:   "контекст 70%",
				At:      "2026-12-15T11:15:00Z",
			},
		}
		effective := ResolveSelf(state)
		if effective.Clarity != SelfClarityStrained || effective.Health != SelfHealthDegraded || effective.Mood != SelfMoodTired || effective.Issue != "lost a fact" || effective.Note != "не могу вспомнить" {
			t.Fatalf("report fields not preferred: %+v", effective)
		}
		if effective.Load == nil || *effective.Load != 70 {
			t.Fatalf("auto load not used as fallback: %+v", effective.Load)
		}
		if effective.Source != SelfSourceMixed {
			t.Fatalf("source = %q, want mixed", effective.Source)
		}
		if effective.ReportAt != "2026-12-15T09:00:00Z" || effective.AutoAt != "2026-12-15T11:15:00Z" {
			t.Fatalf("at fields = %q / %q", effective.ReportAt, effective.AutoAt)
		}
	})
	t.Run("complete report hides auto", func(t *testing.T) {
		state := selfTestState()
		effective := ResolveSelf(state)
		if effective.Source != SelfSourceSelf {
			t.Fatalf("source = %q, want self", effective.Source)
		}
		if effective.Load == nil || *effective.Load != 62 {
			t.Fatalf("load should be the report's 62, got %v", intPtrText(effective.Load))
		}
		if effective.Health != SelfHealthDegraded || effective.Issue != "lost a fact" {
			t.Fatalf("effective = %+v", effective)
		}
		if effective.AutoAt != "" {
			t.Fatalf("auto contributed but AutoAt = %q", effective.AutoAt)
		}
	})
	t.Run("mood only report is mixed", func(t *testing.T) {
		state := Default()
		state.Self = &SelfState{
			Report: &SelfReport{Mood: SelfMoodTired, At: "2026-12-15T11:20:00Z"},
			Auto:   &SelfAuto{Clarity: SelfClarityFoggy, Load: selfIntPtr(55), At: "2026-12-15T11:15:00Z"},
		}
		effective := ResolveSelf(state)
		if effective.Source != SelfSourceMixed || effective.Mood != SelfMoodTired || effective.Clarity != SelfClarityFoggy || effective.Load == nil || *effective.Load != 55 {
			t.Fatalf("effective = %+v", effective)
		}
	})
	t.Run("auto issue shows when report leaves it empty", func(t *testing.T) {
		state := Default()
		state.Self = &SelfState{
			Report: &SelfReport{Clarity: SelfClarityClear, Health: SelfHealthOK, At: "2026-12-15T11:20:00Z"},
			Auto:   &SelfAuto{Clarity: SelfClarityClear, Health: SelfHealthOK, Issue: "контекст 70%", At: "2026-12-15T11:15:00Z"},
		}
		effective := ResolveSelf(state)
		if effective.Issue != "контекст 70%" || effective.Source != SelfSourceMixed {
			t.Fatalf("effective = %+v", effective)
		}
	})
	t.Run("mood and note are report only", func(t *testing.T) {
		state := Default()
		state.Self = &SelfState{Auto: &SelfAuto{Clarity: SelfClarityClear, At: "2026-12-15T11:15:00Z"}}
		effective := ResolveSelf(state)
		if effective.Mood != "" || effective.Note != "" {
			t.Fatalf("auto invented mood/note: %+v", effective)
		}
	})
}

func TestSelfStalenessAndFormatting(t *testing.T) {
	now := selfTestNow()
	if got := selfClarityDots(SelfClarityClear); got != "●●●●" {
		t.Fatalf("clear dots = %q", got)
	}
	if got := selfClarityDots(SelfClarityFoggy); got != "●●●○" {
		t.Fatalf("foggy dots = %q", got)
	}
	if got := selfClarityDots(SelfClarityStrained); got != "●●○○" {
		t.Fatalf("strained dots = %q", got)
	}
	if got := selfClarityDots(SelfClarityOverloaded); got != "●○○○" {
		t.Fatalf("overloaded dots = %q", got)
	}
	if got := selfClarityDots(""); got != "—" {
		t.Fatalf("unknown dots = %q", got)
	}

	staleCases := []struct {
		name      string
		effective SelfEffective
		label     string
		stale     bool
		age       int64
	}{
		{
			name:      "fresh report",
			effective: SelfEffective{Source: SelfSourceSelf, ReportAt: "2026-12-15T11:20:00Z"},
			label:     "самоотчёт 2 мин назад",
			stale:     false,
			age:       120,
		},
		{
			name:      "exactly at threshold is not stale",
			effective: SelfEffective{Source: SelfSourceSelf, ReportAt: "2026-12-15T09:22:00Z"},
			label:     "самоотчёт 2 ч назад",
			stale:     false,
			age:       7200,
		},
		{
			name:      "past threshold is stale",
			effective: SelfEffective{Source: SelfSourceSelf, ReportAt: "2026-12-15T09:21:59Z"},
			label:     "самоотчёт 2 ч назад (устарел)",
			stale:     true,
			age:       7201,
		},
		{
			name:      "old report 2h22m",
			effective: SelfEffective{Source: SelfSourceSelf, ReportAt: "2026-12-15T09:00:00Z"},
			label:     "самоотчёт 2 ч назад (устарел)",
			stale:     true,
			age:       8520,
		},
		{
			name:      "undated report counts stale",
			effective: SelfEffective{Source: SelfSourceSelf},
			label:     "самоотчёт (время неизвестно)",
			stale:     true,
			age:       0,
		},
		{
			name:      "fresh auto",
			effective: SelfEffective{Source: SelfSourceAuto, AutoAt: "2026-12-15T11:17:00Z"},
			label:     "авто 5 мин назад",
			stale:     false,
			age:       300,
		},
		{
			name:      "mixed with stale report",
			effective: SelfEffective{Source: SelfSourceMixed, ReportAt: "2026-12-15T09:00:00Z", AutoAt: "2026-12-15T11:15:00Z"},
			label:     "самоотчёт 2 ч назад (устарел) + авто 7 мин назад",
			stale:     true,
			age:       8520,
		},
		{
			name:      "future timestamp clamps to just now",
			effective: SelfEffective{Source: SelfSourceSelf, ReportAt: "2026-12-15T12:00:00Z"},
			label:     "самоотчёт только что",
			stale:     false,
			age:       0,
		},
	}
	for _, testCase := range staleCases {
		t.Run(testCase.name, func(t *testing.T) {
			label, age, _, stale := selfSourceInfo(testCase.effective, now)
			if label != testCase.label {
				t.Fatalf("label = %q, want %q", label, testCase.label)
			}
			if stale != testCase.stale {
				t.Fatalf("stale = %t, want %t", stale, testCase.stale)
			}
			if age != testCase.age {
				t.Fatalf("age = %d, want %d", age, testCase.age)
			}
			if got := FormatSelfSource(testCase.effective, now); got != testCase.label {
				t.Fatalf("FormatSelfSource = %q", got)
			}
			if got := SelfIsStale(testCase.effective, now); got != testCase.stale {
				t.Fatalf("SelfIsStale = %t", got)
			}
		})
	}

	if got, _, _, _ := selfSourceInfo(SelfEffective{Source: SelfSourceNone}, now); got != "" {
		t.Fatalf("none source label = %q", got)
	}
	if SelfIsStale(SelfEffective{Source: SelfSourceNone}, now) {
		t.Fatal("none source reported stale")
	}

	// Full line with a stale report and a fresh auto filling the load.
	mixedState := Default()
	mixedState.Self = &SelfState{
		Report: &SelfReport{
			Clarity: SelfClarityStrained,
			Health:  SelfHealthDegraded,
			Mood:    SelfMoodTired,
			Issue:   "lost a fact",
			Note:    "не могу вспомнить, о чём договорились",
			At:      "2026-12-15T09:00:00Z",
		},
		Auto: &SelfAuto{
			Clarity: SelfClarityStrained,
			Load:    selfIntPtr(70),
			Health:  SelfHealthOK,
			Issue:   "контекст 70%",
			At:      "2026-12-15T11:15:00Z",
		},
	}
	effective := ResolveSelf(mixedState)
	wantLine := "Лин: ясность ●●○○ · нагрузка 70% · самочувствие degraded · настроение tired · самоотчёт 2 ч назад (устарел) + авто 7 мин назад · не могу вспомнить, о чём договорились"
	if got := FormatSelfLine(effective, now); got != wantLine {
		t.Fatalf("FormatSelfLine = %q\nwant %q", got, wantLine)
	}
	if got := FormatSelfIssue(effective); got != "! lost a fact" {
		t.Fatalf("FormatSelfIssue = %q", got)
	}
	if got := FormatSelfSourceName(effective.Source); got != "самоотчёт + авто" {
		t.Fatalf("FormatSelfSourceName = %q", got)
	}

	// Report-only line with all fields from the report.
	full := ResolveSelf(selfTestState())
	wantFull := "Лин: ясность ●●○○ · нагрузка 62% · самочувствие degraded · настроение tired · самоотчёт 2 ч назад (устарел) · не могу вспомнить, о чём договорились"
	if got := FormatSelfLine(full, now); got != wantFull {
		t.Fatalf("full report line = %q\nwant %q", got, wantFull)
	}

	// Unknown fields render as dashes; nothing is invented.
	sparse := Default()
	sparse.Self = &SelfState{Auto: &SelfAuto{Health: SelfHealthOK, At: "2026-12-15T11:20:00Z"}}
	effective = ResolveSelf(sparse)
	if got := FormatSelfLine(effective, now); got != "Лин: ясность — · нагрузка — · самочувствие ok · авто 2 мин назад" {
		t.Fatalf("sparse line = %q", got)
	}
	if got := FormatSelfIssue(effective); got != "" {
		t.Fatalf("empty issue rendered %q", got)
	}
	if got := FormatSelfSourceName(effective.Source); got != "авто" {
		t.Fatalf("auto source name = %q", got)
	}
	if got := FormatSelfSourceName(SelfSourceNone); got != "none" {
		t.Fatalf("none source name = %q", got)
	}

	// Untrusted free text is terminal-sanitized in line/issue/summary.
	poison := "bad\x1b[31m \x1b]52;c;SGVsbG8=\x07 \u202e evil"
	dirty := Default()
	dirty.Self = &SelfState{Report: &SelfReport{
		Clarity: SelfClarityClear,
		Health:  SelfHealthOK,
		Issue:   poison,
		Note:    poison,
		At:      "2026-12-15T11:20:00Z",
	}}
	effective = ResolveSelf(dirty)
	line := FormatSelfLine(effective, now)
	issue := FormatSelfIssue(effective)
	for _, rendered := range []string{line, issue, FormatSelfReport(*dirty.Self.Report)} {
		if strings.ContainsRune(rendered, 0x1b) || strings.ContainsRune(rendered, 0x07) || strings.ContainsRune(rendered, '\u202e') {
			t.Fatalf("rendered self text kept a control/escape/bidi byte: %q", rendered)
		}
	}
	if !strings.Contains(line, "bad") || !strings.Contains(issue, "evil") {
		t.Fatalf("sanitized text lost its payload: line=%q issue=%q", line, issue)
	}
}

func TestSelfShowAndStatusProjection(t *testing.T) {
	now := selfTestNow()
	state := selfTestState()
	path := filepath.Join("home", "board-state.json")
	show := BuildSelfShow(state, path, true, now, time.UTC)
	if show.StatePath != path || !show.StateExists {
		t.Fatalf("show identity = %q exists=%t", show.StatePath, show.StateExists)
	}
	if show.Source != SelfSourceSelf || show.SourceLabel != "самоотчёт 2 ч назад (устарел)" || !show.Stale {
		t.Fatalf("show source = %q label=%q stale=%t", show.Source, show.SourceLabel, show.Stale)
	}
	if show.AgeSeconds != 8520 {
		t.Fatalf("show ageSeconds = %d", show.AgeSeconds)
	}
	if show.Issue != "lost a fact" || show.Note != "не могу вспомнить, о чём договорились" {
		t.Fatalf("show issue/note = %q / %q", show.Issue, show.Note)
	}
	if show.Line != "Лин: ясность ●●○○ · нагрузка 62% · самочувствие degraded · настроение tired · самоотчёт 2 ч назад (устарел) · не могу вспомнить, о чём договорились" {
		t.Fatalf("show line = %q", show.Line)
	}
	if show.Report == nil || show.Auto == nil {
		t.Fatalf("show raw snapshots = report:%+v auto:%+v", show.Report, show.Auto)
	}
	raw, err := json.Marshal(show)
	if err != nil {
		t.Fatalf("marshal show: %v", err)
	}
	for _, want := range []string{`"statePath"`, `"stateExists"`, `"effective"`, `"line"`, `"issue"`, `"source"`, `"sourceLabel"`, `"ageSeconds"`, `"stale"`, `"report"`, `"auto"`, `"note"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("self show JSON missing %s:\n%s", want, raw)
		}
	}

	status := BuildStatus(state, path, true, now, time.UTC)
	if status.Self == nil || status.Self.Report == nil || status.Self.Auto == nil {
		t.Fatalf("status raw self = %+v", status.Self)
	}
	wantEffective := ResolveSelf(state)
	if !reflect.DeepEqual(status.SelfEffective, wantEffective) {
		t.Fatalf("status SelfEffective = %+v, want %+v", status.SelfEffective, wantEffective)
	}
	if status.SelfText != show.Line || status.SelfIssue != "lost a fact" || status.SelfSourceLabel != show.SourceLabel || !status.SelfStale {
		t.Fatalf("status self = text:%q issue:%q label:%q stale:%t", status.SelfText, status.SelfIssue, status.SelfSourceLabel, status.SelfStale)
	}
	rawStatus, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal status: %v", err)
	}
	for _, want := range []string{`"self":`, `"selfEffective"`, `"selfText"`, `"selfIssue"`, `"selfSourceLabel"`, `"selfStale"`} {
		if !strings.Contains(string(rawStatus), want) {
			t.Fatalf("status JSON missing %s:\n%s", want, rawStatus)
		}
	}

	// Stale auto suggestion is reported as auto.
	autoState := Default()
	autoState.Self = &SelfState{Auto: &SelfAuto{Clarity: SelfClarityFoggy, Load: selfIntPtr(55), At: "2026-12-15T08:00:00Z"}}
	show = BuildSelfShow(autoState, path, true, now, time.UTC)
	if show.Source != SelfSourceAuto || show.SourceLabel != "авто 3 ч назад (устарел)" || !show.Stale {
		t.Fatalf("stale auto show = %q / %q / %t", show.Source, show.SourceLabel, show.Stale)
	}
	if show.AgeSeconds != 3*3600+22*60 {
		t.Fatalf("stale auto age = %d", show.AgeSeconds)
	}
	if show.Report != nil {
		t.Fatalf("stale auto show has a report: %+v", show.Report)
	}
}

func TestSelfFormatSummariesAndBasis(t *testing.T) {
	report := SelfReport{
		Clarity: SelfClarityStrained,
		Load:    selfIntPtr(62),
		Health:  SelfHealthDegraded,
		Mood:    SelfMoodTired,
		Issue:   "lost a fact",
		Note:    "не могу вспомнить",
		At:      "2026-12-15T09:00:00Z",
		Source:  SelfSourceSelf,
	}
	if got := FormatSelfReport(report); got != `clarity=strained load=62% health=degraded mood=tired issue="lost a fact" note="не могу вспомнить" at=2026-12-15T09:00:00Z` {
		t.Fatalf("FormatSelfReport = %q", got)
	}
	auto := SelfAuto{Clarity: SelfClarityFoggy, Load: selfIntPtr(55), Health: SelfHealthOK, Issue: "контекст 55%", At: "2026-12-15T11:15:00Z"}
	if got := FormatSelfAuto(auto); got != `clarity=foggy load=55% health=ok issue="контекст 55%" at=2026-12-15T11:15:00Z` {
		t.Fatalf("FormatSelfAuto = %q", got)
	}
	metrics := SelfMetrics{
		ContextPercent:   selfIntPtr(70),
		Compactions:      selfIntPtr(1),
		CompactionActive: selfBoolPtr(false),
		Errors:           selfIntPtr(0),
		Queue:            selfIntPtr(1),
		ActiveTasks:      selfIntPtr(1),
		Reachable:        selfBoolPtr(true),
		Health:           SelfHealthOK,
		LastError:        "tool denied",
		Source:           "state+live",
		At:               "2026-12-15T11:15:00Z",
	}
	if got := FormatSelfBasis(metrics); got != `contextPercent=70 compactions=1 compactionActive=false errors=0 queue=1 activeTasks=1 reachable=true health=ok lastError="tool denied" source=state+live at=2026-12-15T11:15:00Z` {
		t.Fatalf("FormatSelfBasis = %q", got)
	}
	// Free text is Go-quoted: no raw escape byte survives in a summary.
	poison := "bad\x1b[31m\x07"
	if got := FormatSelfReport(SelfReport{Issue: poison}); strings.ContainsRune(got, 0x1b) || strings.ContainsRune(got, 0x07) {
		t.Fatalf("FormatSelfReport kept a control byte: %q", got)
	}
	if got := FormatSelfAuto(SelfAuto{Issue: poison}); strings.ContainsRune(got, 0x1b) || strings.ContainsRune(got, 0x07) {
		t.Fatalf("FormatSelfAuto kept a control byte: %q", got)
	}
	if got := FormatSelfBasis(SelfMetrics{LastError: poison}); strings.ContainsRune(got, 0x1b) || strings.ContainsRune(got, 0x07) {
		t.Fatalf("FormatSelfBasis kept a control byte: %q", got)
	}
}

func TestMergeSelfMetrics(t *testing.T) {
	now := liveTestNow()

	// State metrics only: context percent, unread queue and active task.
	state := Default()
	percent := 34
	if err := state.SetContext("working", &percent, "12k/32k", now); err != nil {
		t.Fatalf("set context: %v", err)
	}
	if err := state.SetTask("board", now); err != nil {
		t.Fatalf("set task: %v", err)
	}
	if _, err := state.AddNote("one", "", now); err != nil {
		t.Fatalf("add note: %v", err)
	}
	if _, err := state.AddNote("two", "", now); err != nil {
		t.Fatalf("add note: %v", err)
	}
	if _, err := state.MarkRead([]string{"n-1"}, false, now); err != nil {
		t.Fatalf("mark read: %v", err)
	}
	merged := MergeSelfMetrics(SelfMetricsInput{State: state, StateExists: true})
	if merged.ContextPercent == nil || *merged.ContextPercent != 34 {
		t.Fatalf("state context = %v", merged.ContextPercent)
	}
	if merged.Queue == nil || *merged.Queue != 1 {
		t.Fatalf("state queue = %v, want 1 unread", merged.Queue)
	}
	if merged.ActiveTasks == nil || *merged.ActiveTasks != 1 {
		t.Fatalf("state activeTasks = %v, want 1", merged.ActiveTasks)
	}
	if merged.Source != "state" {
		t.Fatalf("state source = %q", merged.Source)
	}
	if merged.Compactions != nil || merged.Errors != nil || merged.Reachable != nil || merged.Health != "" {
		t.Fatalf("state invented journal signals: %+v", merged)
	}
	auto := DeriveSelfAuto(merged, now)
	if auto.Clarity != SelfClarityClear || auto.Load == nil || *auto.Load != 34 || auto.Health != "" || auto.Issue != "" {
		t.Fatalf("state-only auto = %+v", auto)
	}
	if auto.Basis.Source != "state" {
		t.Fatalf("state-only basis = %+v", auto.Basis)
	}

	// State absent: no state metrics at all.
	empty := MergeSelfMetrics(SelfMetricsInput{State: Default(), StateExists: false})
	if empty.Source != "" || empty.ContextPercent != nil || empty.Queue != nil || empty.ActiveTasks != nil {
		t.Fatalf("missing-state metrics = %+v", empty)
	}
	if !SelfAutoEmpty(DeriveSelfAuto(empty, now)) {
		t.Fatalf("missing-state auto should be empty: %+v", DeriveSelfAuto(empty, now))
	}

	// Live view only (plus a state with context/task/queue): explicit state
	// context percent wins over the live 43%, and the live view contributes
	// compactions, error count and active flag.
	home := t.TempDir()
	writeLiveZstd(t, home, liveTestProject, liveTestSession, liveTestHeader(liveTestSession), liveRichEvents())
	live, err := ReadLive(LiveOptions{Home: home, Now: now})
	if err != nil {
		t.Fatalf("ReadLive: %v", err)
	}
	statePercent := 20
	if err := state.SetContext("working", &statePercent, "6k/32k", now); err != nil {
		t.Fatalf("set context: %v", err)
	}
	merged = MergeSelfMetrics(SelfMetricsInput{State: state, StateExists: true, Live: live})
	if merged.ContextPercent == nil || *merged.ContextPercent != 20 {
		t.Fatalf("state override context = %v, want 20", merged.ContextPercent)
	}
	if merged.Compactions == nil || *merged.Compactions != 1 || merged.CompactionActive == nil || *merged.CompactionActive {
		t.Fatalf("live compaction metrics = compactions:%v active:%v", merged.Compactions, merged.CompactionActive)
	}
	if merged.Errors == nil || *merged.Errors != 0 {
		t.Fatalf("live errors = %v, want 0", merged.Errors)
	}
	if merged.Source != "state+live" {
		t.Fatalf("state+live source = %q", merged.Source)
	}
	auto = DeriveSelfAuto(merged, now)
	if auto.Clarity != SelfClarityFoggy || auto.Load == nil || *auto.Load != 30 || auto.Health != SelfHealthOK || auto.Issue != "" {
		t.Fatalf("state+live auto = %+v", auto)
	}

	// Live without state: context comes from the journal (43%).
	merged = MergeSelfMetrics(SelfMetricsInput{Live: live})
	if merged.ContextPercent == nil || *merged.ContextPercent != 43 || merged.Queue != nil || merged.ActiveTasks != nil {
		t.Fatalf("live-only metrics = %+v", merged)
	}
	if merged.Source != "live" {
		t.Fatalf("live-only source = %q", merged.Source)
	}
	auto = DeriveSelfAuto(merged, now)
	if auto.Clarity != SelfClarityFoggy || auto.Load == nil || *auto.Load != 43 || auto.Health != SelfHealthOK {
		t.Fatalf("live-only auto = %+v", auto)
	}

	// A live compaction error is an error signal: strained/degraded + issue.
	errorHome := t.TempDir()
	writeLiveZstd(t, errorHome, liveTestProject, "session-compaction-error", liveTestHeader("session-compaction-error"), []string{
		liveTestEvent(0, "compaction/start", 11, 15, 0, `{"compactionId":"c-err","turn":null}`),
		liveTestEvent(1, "compaction/end", 11, 15, 2, `{"compactionId":"c-err","turn":null,"error":"summary too short"}`),
	})
	errorLive, err := ReadLive(LiveOptions{Home: errorHome, Now: now})
	if err != nil {
		t.Fatalf("ReadLive compaction error: %v", err)
	}
	merged = MergeSelfMetrics(SelfMetricsInput{Live: errorLive})
	if merged.Errors == nil || *merged.Errors != 1 || !strings.Contains(merged.LastError, "summary too short") {
		t.Fatalf("compaction error metrics = errors:%v lastError:%q", merged.Errors, merged.LastError)
	}
	auto = DeriveSelfAuto(merged, now)
	if auto.Clarity != SelfClarityStrained || auto.Health != SelfHealthDegraded || !strings.Contains(auto.Issue, "summary too short") {
		t.Fatalf("compaction error auto = %+v", auto)
	}

	// A turn/end error is an error signal.
	turnErrorHome := t.TempDir()
	writeLiveZstd(t, turnErrorHome, liveTestProject, "session-turn-error", liveTestHeader("session-turn-error"), []string{
		liveTestEvent(0, "turn/start", 11, 15, 0, `{"turn":1}`),
		liveTestEvent(1, "turn/end", 11, 16, 0, `{"turn":1,"reason":{"kind":"error","message":"backend down"}}`),
	})
	turnErrorLive, err := ReadLive(LiveOptions{Home: turnErrorHome, Now: now})
	if err != nil {
		t.Fatalf("ReadLive turn error: %v", err)
	}
	merged = MergeSelfMetrics(SelfMetricsInput{Live: turnErrorLive})
	if merged.Errors == nil || *merged.Errors != 1 || !strings.Contains(merged.LastError, "ход завершился с ошибкой") {
		t.Fatalf("turn error metrics = errors:%v lastError:%q", merged.Errors, merged.LastError)
	}
	auto = DeriveSelfAuto(merged, now)
	if auto.Clarity != SelfClarityStrained || auto.Health != SelfHealthDegraded || auto.Issue != "ход завершился с ошибкой" {
		t.Fatalf("turn error auto = %+v", auto)
	}

	// A missing journal contributes nothing (not zeroes).
	missingLive := &LiveSnapshot{Found: false, Error: "no session journal found", Status: "unknown", Compaction: LiveCompaction{Phase: "unknown"}}
	merged = MergeSelfMetrics(SelfMetricsInput{Live: missingLive})
	if merged.Source != "" || merged.ContextPercent != nil || merged.Compactions != nil || merged.Errors != nil {
		t.Fatalf("missing-journal metrics = %+v", merged)
	}

	// The metrics input overrides fields per field and names its source; its
	// observation time is kept.
	observed := "2026-12-15T08:30:00Z"
	input := &SelfMetrics{
		ContextPercent: selfIntPtr(70),
		Compactions:    selfIntPtr(2),
		Errors:         selfIntPtr(1),
		Queue:          selfIntPtr(4),
		ActiveTasks:    selfIntPtr(2),
		Reachable:      selfBoolPtr(false),
		LastError:      "memory read failed",
		Source:         "prepare",
		At:             observed,
	}
	merged = MergeSelfMetrics(SelfMetricsInput{State: state, StateExists: true, Live: live, Input: input})
	if merged.ContextPercent == nil || *merged.ContextPercent != 70 || merged.Errors == nil || *merged.Errors != 1 || merged.Queue == nil || *merged.Queue != 4 || merged.ActiveTasks == nil || *merged.ActiveTasks != 2 {
		t.Fatalf("metrics input override = %+v", merged)
	}
	if merged.Reachable == nil || *merged.Reachable || merged.LastError != "memory read failed" || merged.At != observed {
		t.Fatalf("metrics input reachability/at = %+v", merged)
	}
	if merged.Source != "state+live+prepare" {
		t.Fatalf("metrics input source = %q", merged.Source)
	}
	auto = DeriveSelfAuto(merged, now)
	if auto.At != observed || auto.Clarity != SelfClarityStrained || auto.Load == nil || *auto.Load != 80 || auto.Health != SelfHealthError || auto.Issue != "memory read failed" {
		t.Fatalf("metrics input auto = %+v", auto)
	}
}

func TestParseSelfMetrics(t *testing.T) {
	raw := `{
  "contextPercent": 70,
  "compactions": 2,
  "compactionActive": false,
  "errors": 1,
  "queue": 3,
  "activeTasks": 1,
  "reachable": true,
  "health": "DEGRADED",
  "lastError": "tool denied",
  "source": " prepare ",
  "at": "2026-12-15T11:00:00+03:00",
  "unknownField": {"ignored": true}
}`
	metrics, err := ParseSelfMetrics([]byte(raw))
	if err != nil {
		t.Fatalf("ParseSelfMetrics: %v", err)
	}
	if metrics.ContextPercent == nil || *metrics.ContextPercent != 70 || metrics.Compactions == nil || *metrics.Compactions != 2 || metrics.Errors == nil || *metrics.Errors != 1 {
		t.Fatalf("parsed counts = %+v", metrics)
	}
	if metrics.Queue == nil || *metrics.Queue != 3 || metrics.ActiveTasks == nil || *metrics.ActiveTasks != 1 || metrics.Reachable == nil || !*metrics.Reachable {
		t.Fatalf("parsed queue/active/reachable = %+v", metrics)
	}
	if metrics.Health != SelfHealthDegraded || metrics.LastError != "tool denied" || metrics.Source != "prepare" {
		t.Fatalf("parsed health/error/source = %+v", metrics)
	}
	if metrics.At != "2026-12-15T08:00:00Z" {
		t.Fatalf("parsed at = %q", metrics.At)
	}

	// A UTF-8 BOM (e.g. from a Windows PowerShell 5 `Set-Content -Encoding UTF8`)
	// is tolerated.
	withBOM := append([]byte{0xef, 0xbb, 0xbf}, []byte(`{"queue":2}`)...)
	bomMetrics, err := ParseSelfMetrics(withBOM)
	if err != nil {
		t.Fatalf("ParseSelfMetrics BOM: %v", err)
	}
	if bomMetrics.Queue == nil || *bomMetrics.Queue != 2 {
		t.Fatalf("BOM metrics = %+v", bomMetrics)
	}
	// A newline in the source label is single-lined like the other free text.
	lineSource, err := ParseSelfMetrics([]byte(`{"queue":1,"source":"a\nb"}`))
	if err != nil {
		t.Fatalf("ParseSelfMetrics source newline: %v", err)
	}
	if lineSource.Source != "a b" {
		t.Fatalf("metrics source = %q, want %q", lineSource.Source, "a b")
	}

	bad := []struct {
		name string
		raw  string
		want string
	}{
		{name: "empty", raw: "  \n", want: "empty"},
		{name: "malformed", raw: "{", want: "not a valid metrics JSON"},
		{name: "array", raw: "[]", want: "not a valid metrics JSON"},
		{name: "null", raw: "null", want: "is null"},
		{name: "trailing", raw: `{"queue":1} {"queue":2}`, want: "trailing JSON"},
		{name: "bad type", raw: `{"contextPercent":"70"}`, want: "not a valid metrics JSON"},
		{name: "context high", raw: `{"contextPercent":101}`, want: "metrics.contextPercent"},
		{name: "context negative", raw: `{"contextPercent":-1}`, want: "metrics.contextPercent"},
		{name: "compactions negative", raw: `{"compactions":-1}`, want: "metrics.compactions"},
		{name: "errors negative", raw: `{"errors":-1}`, want: "metrics.errors"},
		{name: "queue negative", raw: `{"queue":-1}`, want: "metrics.queue"},
		{name: "activeTasks negative", raw: `{"activeTasks":-1}`, want: "metrics.activeTasks"},
		{name: "health bad", raw: `{"health":"sick"}`, want: "metrics.health"},
		{name: "lastError long", raw: fmt.Sprintf(`{"lastError":%q}`, strings.Repeat("x", MaxSelfIssueBytes+1)), want: "metrics.lastError"},
		{name: "source long", raw: fmt.Sprintf(`{"source":%q}`, strings.Repeat("s", MaxSelfSourceBytes+1)), want: "metrics.source"},
		{name: "at bad", raw: `{"at":"yesterday"}`, want: "metrics.at"},
	}
	for _, testCase := range bad {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := ParseSelfMetrics([]byte(testCase.raw)); err == nil {
				t.Fatalf("ParseSelfMetrics(%q) was accepted", testCase.raw)
			} else if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error %q does not mention %q", err, testCase.want)
			}
		})
	}

	// A missing --metrics file is a runtime error, not a data error; a valid
	// file parses.
	missingPath := filepath.Join(t.TempDir(), "missing.json")
	if _, err := LoadSelfMetrics(missingPath); err == nil || !strings.Contains(err.Error(), "read metrics file") {
		t.Fatalf("LoadSelfMetrics missing = %v", err)
	}
	validPath := filepath.Join(t.TempDir(), "metrics.json")
	if err := os.WriteFile(validPath, []byte(`{"queue":2,"activeTasks":1}`), 0o600); err != nil {
		t.Fatalf("write metrics: %v", err)
	}
	loaded, err := LoadSelfMetrics(validPath)
	if err != nil {
		t.Fatalf("LoadSelfMetrics valid: %v", err)
	}
	if loaded.Queue == nil || *loaded.Queue != 2 || loaded.ActiveTasks == nil || *loaded.ActiveTasks != 1 {
		t.Fatalf("loaded metrics = %+v", loaded)
	}
}
