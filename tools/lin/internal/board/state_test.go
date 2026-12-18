package board

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
)

func testInstant() time.Time {
	return time.Date(2026, 12, 15, 11, 22, 0, 0, time.UTC)
}

func testZone() *time.Location {
	return time.FixedZone("MSK", 3*60*60)
}

func TestStateJSONRoundTrip(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "nested", "board-state.json")
	now := testInstant()
	until := time.Date(2026, 12, 15, 14, 30, 0, 0, testZone())

	state := Default()
	if err := state.SetBrain("remote", "deepseek", "deepseek-flash", &Balance{Remaining: 12.5, Currency: "USD"}, now); err != nil {
		t.Fatalf("set brain: %v", err)
	}
	if err := state.SetBusy(&until, "Работаю. Можешь писать", now); err != nil {
		t.Fatalf("set busy: %v", err)
	}
	first, err := state.AddNote("Сделай board.", "", now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("add first note: %v", err)
	}
	if _, err := state.AddNote("Не забудь про тесты.", "Dima", now.Add(3*time.Minute)); err != nil {
		t.Fatalf("add second note: %v", err)
	}
	if _, err := state.MarkRead([]string{first.ID}, false, now.Add(4*time.Minute)); err != nil {
		t.Fatalf("mark read: %v", err)
	}
	if err := state.SetTask("M19 board", now.Add(5*time.Minute)); err != nil {
		t.Fatalf("set task: %v", err)
	}
	if _, err := state.AddWorklog("Прочитал M7-TUI", now.Add(6*time.Minute)); err != nil {
		t.Fatalf("add worklog: %v", err)
	}
	if _, err := state.AddWorklog("Пишу internal/board", now.Add(7*time.Minute)); err != nil {
		t.Fatalf("add worklog: %v", err)
	}
	percent := 34
	if err := state.SetContext("working", &percent, "12k/32k", now.Add(8*time.Minute)); err != nil {
		t.Fatalf("set context: %v", err)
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
		`"mode": "remote"`,
		`"remaining": 12.5`,
		`"currency": "USD"`,
		`"state": "busy"`,
		`"until": "2026-12-15T11:30:00Z"`,
		`"note": "Работаю. Можешь писать"`,
		`"id": "n-1"`,
		`"read": true`,
		`"task": "M19 board"`,
		`"phase": "working"`,
		`"percent": 34`,
		`"text": "Пишу internal/board"`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("saved JSON missing %s:\n%s", want, raw)
		}
	}
	if !strings.HasSuffix(string(raw), "\n") {
		t.Fatal("saved JSON does not end with a newline")
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("read state dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "board-state.json" {
		t.Fatalf("state dir has leftovers: %v", entries)
	}

	loaded, exists, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !exists {
		t.Fatal("load reports exists=false for an existing file")
	}
	if !reflect.DeepEqual(loaded, state) {
		t.Fatalf("roundtrip mismatch:\nloaded: %+v\nstate:  %+v", loaded, state)
	}

	// Overwriting an existing state replaces it atomically: the old document is
	// gone and no temporary file is left behind.
	if err := loaded.SetTask("M19 board: round 2", now.Add(9*time.Minute)); err != nil {
		t.Fatalf("set task: %v", err)
	}
	if err := Save(path, loaded); err != nil {
		t.Fatalf("second save: %v", err)
	}
	again, _, err := Load(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if again.Task != "M19 board: round 2" || again.Notes[0].Text != "Сделай board." {
		t.Fatalf("second save lost state: %+v", again)
	}
	entries, err = os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("read state dir after overwrite: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("temp files left after overwrite: %v", entries)
	}
}

func TestLoadMissingFileIsDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board-state.json")
	state, exists, err := Load(path)
	if err != nil {
		t.Fatalf("load missing: %v", err)
	}
	if exists {
		t.Fatal("missing file reported exists=true")
	}
	if !reflect.DeepEqual(state, Default()) {
		t.Fatalf("missing file state = %+v, want defaults", state)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("load must not create the state file: %v", statErr)
	}
}

func TestLoadNormalizesHandEditedState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board-state.json")
	raw := `{
  "schemaVersion": 0,
  "updatedAt": "2026-12-15T11:22:00+03:00",
  "brain": {"mode": "REMOTE", "provider": " deepseek ", "model": " deepseek-flash ", "balance": {"remaining": 0, "currency": " USD "}},
  "availability": {"state": "BUSY", "until": "2026-12-15T14:30:00+03:00", "note": " hi "},
  "notes": [{"text": " first "}],
  "task": " t ",
  "worklog": [{"at": "2026-12-15T11:00:00+03:00", "text": " w "}],
  "context": {"phase": " ok ", "percent": 0, "note": " n ", "updatedAt": "2026-12-15T11:00:00+03:00"}
}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	state, exists, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !exists {
		t.Fatal("exists=false")
	}
	if state.SchemaVersion != SchemaVersion {
		t.Fatalf("schemaVersion = %d", state.SchemaVersion)
	}
	if state.UpdatedAt != "2026-12-15T08:22:00Z" {
		t.Fatalf("updatedAt = %q", state.UpdatedAt)
	}
	if state.Brain.Mode != ModeRemote || state.Brain.Provider != "deepseek" || state.Brain.Model != "deepseek-flash" {
		t.Fatalf("brain = %+v", state.Brain)
	}
	if state.Brain.Balance == nil || state.Brain.Balance.Remaining != 0 || state.Brain.Balance.Currency != "USD" {
		t.Fatalf("balance = %+v", state.Brain.Balance)
	}
	if state.Availability.State != AvailabilityBusy || state.Availability.Until != "2026-12-15T11:30:00Z" || state.Availability.Note != "hi" {
		t.Fatalf("availability = %+v", state.Availability)
	}
	if len(state.Notes) != 1 || state.Notes[0].ID != "n-1" || state.Notes[0].From != DefaultNoteFrom || state.Notes[0].Text != "first" || state.Notes[0].Read {
		t.Fatalf("notes = %+v", state.Notes)
	}
	if state.Task != "t" || len(state.Worklog) != 1 || state.Worklog[0].At != "2026-12-15T08:00:00Z" || state.Worklog[0].Text != "w" {
		t.Fatalf("task/worklog = %q / %+v", state.Task, state.Worklog)
	}
	if state.Context.Phase != "ok" || state.Context.Note != "n" || state.Context.Percent == nil || *state.Context.Percent != 0 || state.Context.UpdatedAt != "2026-12-15T08:00:00Z" {
		t.Fatalf("context = %+v", state.Context)
	}
}

func TestLoadRejectsMalformedState(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "empty", raw: "  \n", want: "is empty"},
		{name: "bad json", raw: "{", want: "not valid JSON"},
		{name: "not an object", raw: "[]", want: "not valid JSON"},
		{name: "trailing json", raw: `{"schemaVersion":1} {"schemaVersion":1}`, want: "trailing JSON"},
		{name: "future schema", raw: `{"schemaVersion":2}`, want: "unsupported schemaVersion 2"},
		{name: "negative schema", raw: `{"schemaVersion":-1}`, want: "unsupported schemaVersion -1"},
		{name: "bad mode", raw: `{"schemaVersion":1,"brain":{"mode":"other"}}`, want: "brain.mode"},
		{name: "negative balance", raw: `{"schemaVersion":1,"brain":{"mode":"remote","balance":{"remaining":-5}}}`, want: "brain.balance.remaining"},
		{name: "bad availability", raw: `{"schemaVersion":1,"availability":{"state":"sleeping"}}`, want: "availability.state"},
		{name: "bad until", raw: `{"schemaVersion":1,"availability":{"state":"busy","until":"tomorrow"}}`, want: "availability.until"},
		{name: "bad percent", raw: `{"schemaVersion":1,"context":{"percent":101}}`, want: "context.percent"},
		{name: "bad updatedAt", raw: `{"schemaVersion":1,"updatedAt":"yesterday"}`, want: "updatedAt"},
		{name: "bad note time", raw: `{"schemaVersion":1,"notes":[{"id":"n-1","text":"x","createdAt":"yesterday"}]}`, want: "notes[0].createdAt"},
		{name: "empty note text", raw: `{"schemaVersion":1,"notes":[{"id":"n-1","text":"  "}]}`, want: "notes[0].text"},
		{name: "duplicate note id", raw: `{"schemaVersion":1,"notes":[{"id":"n-1","text":"x"},{"id":"n-1","text":"y"}]}`, want: "duplicates id"},
		{name: "bad worklog time", raw: `{"schemaVersion":1,"worklog":[{"at":"nope","text":"x"}]}`, want: "worklog[0].at"},
		{name: "empty worklog text", raw: `{"schemaVersion":1,"worklog":[{"text":"  "}]}`, want: "worklog[0].text"},
		{name: "bad context time", raw: `{"schemaVersion":1,"context":{"phase":"ok","updatedAt":"nope"}}`, want: "context.updatedAt"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "board-state.json")
			if err := os.WriteFile(path, []byte(testCase.raw), 0o600); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			state, exists, err := Load(path)
			if err == nil {
				t.Fatalf("Load accepted malformed state: %+v", state)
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
			if !strings.Contains(err.Error(), path) {
				t.Fatalf("error %q does not name the state file %s", err, path)
			}
			// A rejected load never rewrites the file.
			after, readErr := os.ReadFile(path)
			if readErr != nil || string(after) != testCase.raw {
				t.Fatalf("Load modified the malformed file: %q err=%v", after, readErr)
			}
		})
	}
}

func TestSaveAndLoadPathErrors(t *testing.T) {
	if _, _, err := Load("  "); err == nil || !journal.IsUsage(err) {
		t.Fatalf("blank load path: %v", err)
	}
	if err := Save("  ", Default()); err == nil || !journal.IsUsage(err) {
		t.Fatalf("blank save path: %v", err)
	}
	if err := Save(filepath.Join(t.TempDir(), "state.json"), nil); err == nil {
		t.Fatal("Save accepted a nil state")
	}
	// A parent path that is a regular file cannot become a state directory.
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := Save(filepath.Join(blocker, "board-state.json"), Default()); err == nil {
		t.Fatal("Save succeeded under a regular file")
	}
}

func TestAddNoteAndPrune(t *testing.T) {
	now := testInstant()
	state := Default()
	if _, err := state.AddNote("   ", "", now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("empty note error = %v, want usage", err)
	}
	if _, err := state.AddNote(strings.Repeat("x", MaxNoteBytes+1), "", now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("oversize note error = %v, want usage", err)
	}
	if _, err := state.AddNote("hi", strings.Repeat("x", MaxNoteFromBytes+1), now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("oversize author error = %v, want usage", err)
	}
	first, err := state.AddNote("  hello  ", "", now)
	if err != nil {
		t.Fatalf("add note: %v", err)
	}
	if first.ID != "n-1" || first.From != DefaultNoteFrom || first.Text != "hello" || first.Read || first.CreatedAt != "2026-12-15T11:22:00Z" {
		t.Fatalf("first note = %+v", first)
	}
	if state.UpdatedAt != "2026-12-15T11:22:00Z" {
		t.Fatalf("UpdatedAt = %q", state.UpdatedAt)
	}
	second, err := state.AddNote("from a guest", "  Guest  ", now.Add(time.Minute))
	if err != nil {
		t.Fatalf("add second note: %v", err)
	}
	if second.ID != "n-2" || second.From != "Guest" {
		t.Fatalf("second note = %+v", second)
	}

	// The list is bounded: the oldest notes are dropped, ids keep counting.
	for index := 0; index < MaxNotes+5; index++ {
		if _, err := state.AddNote("note", "", now.Add(time.Duration(index+2)*time.Minute)); err != nil {
			t.Fatalf("add note %d: %v", index, err)
		}
	}
	if len(state.Notes) != MaxNotes {
		t.Fatalf("note count = %d, want %d", len(state.Notes), MaxNotes)
	}
	if state.Notes[0].ID != "n-8" || state.Notes[len(state.Notes)-1].ID != "n-207" {
		t.Fatalf("pruned note ids = %s..%s, want n-8..n-207", state.Notes[0].ID, state.Notes[len(state.Notes)-1].ID)
	}
}

func TestMarkRead(t *testing.T) {
	now := testInstant()
	state := Default()
	first, _ := state.AddNote("one", "", now)
	second, _ := state.AddNote("two", "", now)
	if _, err := state.MarkRead([]string{"n-99"}, false, now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("unknown id error = %v, want usage", err)
	}
	if _, err := state.MarkRead(nil, false, now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("missing id error = %v, want usage", err)
	}
	marked, err := state.MarkRead([]string{first.ID}, false, now.Add(time.Minute))
	if err != nil || marked != 1 {
		t.Fatalf("mark first = %d, %v", marked, err)
	}
	if state.Notes[0].Read != true || state.Notes[1].Read != false || UnreadCount(state.Notes) != 1 {
		t.Fatalf("after marking first: %+v unread=%d", state.Notes, UnreadCount(state.Notes))
	}
	if state.UpdatedAt != "2026-12-15T11:23:00Z" {
		t.Fatalf("UpdatedAt after mark = %q", state.UpdatedAt)
	}
	// Re-marking an already read note is a successful no-op that does not touch
	// the update time.
	marked, err = state.MarkRead([]string{first.ID}, false, now.Add(2*time.Minute))
	if err != nil || marked != 0 {
		t.Fatalf("re-mark = %d, %v", marked, err)
	}
	if state.UpdatedAt != "2026-12-15T11:23:00Z" {
		t.Fatalf("no-op mark changed UpdatedAt to %q", state.UpdatedAt)
	}
	marked, err = state.MarkRead(nil, true, now.Add(3*time.Minute))
	if err != nil || marked != 1 {
		t.Fatalf("mark all = %d, %v", marked, err)
	}
	if UnreadCount(state.Notes) != 0 {
		t.Fatalf("unread after --all = %d", UnreadCount(state.Notes))
	}
	marked, err = state.MarkRead(nil, true, now.Add(4*time.Minute))
	if err != nil || marked != 0 {
		t.Fatalf("second mark all = %d, %v", marked, err)
	}
	if !state.Notes[1].Read || second.ID != "n-2" {
		t.Fatalf("notes after mark all = %+v", state.Notes)
	}
}

func TestTaskAndWorklog(t *testing.T) {
	now := testInstant()
	state := Default()
	if err := state.SetTask("  ", now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("empty task error = %v", err)
	}
	if err := state.SetTask(strings.Repeat("x", MaxTaskBytes+1), now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("oversize task error = %v", err)
	}
	if err := state.SetTask("  M19 board  ", now); err != nil {
		t.Fatalf("set task: %v", err)
	}
	if state.Task != "M19 board" || state.UpdatedAt != "2026-12-15T11:22:00Z" {
		t.Fatalf("task = %q updated = %q", state.Task, state.UpdatedAt)
	}
	state.ClearTask(now.Add(time.Minute))
	if state.Task != "" || state.UpdatedAt != "2026-12-15T11:23:00Z" {
		t.Fatalf("cleared task = %q updated = %q", state.Task, state.UpdatedAt)
	}

	if _, err := state.AddWorklog("  ", now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("empty worklog error = %v", err)
	}
	if _, err := state.AddWorklog(strings.Repeat("x", MaxWorklogBytes+1), now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("oversize worklog error = %v", err)
	}
	entry, err := state.AddWorklog("  wrote tests  ", now)
	if err != nil {
		t.Fatalf("add worklog: %v", err)
	}
	if entry.At != "2026-12-15T11:22:00Z" || entry.Text != "wrote tests" {
		t.Fatalf("worklog entry = %+v", entry)
	}
	for index := 0; index < MaxWorklog+5; index++ {
		if _, err := state.AddWorklog("entry", now.Add(time.Duration(index+1)*time.Minute)); err != nil {
			t.Fatalf("add worklog %d: %v", index, err)
		}
	}
	if len(state.Worklog) != MaxWorklog {
		t.Fatalf("worklog size = %d, want %d", len(state.Worklog), MaxWorklog)
	}
	if state.Worklog[0].Text != "entry" || state.Worklog[len(state.Worklog)-1].Text != "entry" {
		t.Fatalf("worklog tail = %+v", state.Worklog[len(state.Worklog)-1])
	}
}

func TestSetContext(t *testing.T) {
	now := testInstant()
	state := Default()
	if err := state.SetContext("", nil, "", now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("empty phase error = %v", err)
	}
	if err := state.SetContext("ok", nil, "", now); err != nil {
		t.Fatalf("set phase only: %v", err)
	}
	if state.Context.Phase != "ok" || state.Context.Percent != nil || state.Context.Note != "" || state.Context.UpdatedAt != "2026-12-15T11:22:00Z" {
		t.Fatalf("context = %+v", state.Context)
	}
	percent := 0
	if err := state.SetContext("  compacting  ", &percent, "  12k/32k  ", now.Add(time.Minute)); err != nil {
		t.Fatalf("set full context: %v", err)
	}
	if state.Context.Phase != "compacting" || state.Context.Percent == nil || *state.Context.Percent != 0 || state.Context.Note != "12k/32k" {
		t.Fatalf("context = %+v", state.Context)
	}
	bad := 101
	if err := state.SetContext("ok", &bad, "", now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("percent 101 error = %v", err)
	}
	negative := -1
	if err := state.SetContext("ok", &negative, "", now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("percent -1 error = %v", err)
	}
	// A later set replaces the whole context; omitted percent/note are cleared.
	if err := state.SetContext("compacted", nil, "", now.Add(2*time.Minute)); err != nil {
		t.Fatalf("replace context: %v", err)
	}
	if state.Context.Phase != "compacted" || state.Context.Percent != nil || state.Context.Note != "" {
		t.Fatalf("replaced context = %+v", state.Context)
	}
}

func TestSetBrain(t *testing.T) {
	now := testInstant()
	state := Default()
	if err := state.SetBrain("other", "", "", nil, now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("bad mode error = %v", err)
	}
	balance := &Balance{Remaining: 12.5, Currency: "USD"}
	if err := state.SetBrain("local", "local", "qwen2.5-7b", balance, now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("local balance error = %v", err)
	}
	if err := state.SetBrain("unknown", "", "", balance, now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("unknown balance error = %v", err)
	}
	if err := state.SetBrain("remote", "deepseek", "deepseek-flash", &Balance{Remaining: -1}, now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("negative balance error = %v", err)
	}
	if err := state.SetBrain("remote", "deepseek", "deepseek-flash", &Balance{Remaining: math.NaN()}, now); err == nil || !journal.IsUsage(err) {
		t.Fatalf("NaN balance error = %v", err)
	}
	if err := state.SetBrain("remote", " deepseek ", " deepseek-flash ", &Balance{Remaining: 12.5, Currency: " USD "}, now); err != nil {
		t.Fatalf("set remote: %v", err)
	}
	if state.Brain.Mode != ModeRemote || state.Brain.Provider != "deepseek" || state.Brain.Model != "deepseek-flash" {
		t.Fatalf("brain = %+v", state.Brain)
	}
	if state.Brain.Balance == nil || state.Brain.Balance.Remaining != 12.5 || state.Brain.Balance.Currency != "USD" {
		t.Fatalf("balance = %+v", state.Brain.Balance)
	}
	// Switching to local drops the old balance: a local brain never carries one.
	if err := state.SetBrain("local", "local", "qwen2.5-7b", nil, now.Add(time.Minute)); err != nil {
		t.Fatalf("set local: %v", err)
	}
	if state.Brain.Mode != ModeLocal || state.Brain.Balance != nil || state.Brain.Provider != "local" || state.Brain.Model != "qwen2.5-7b" {
		t.Fatalf("local brain = %+v", state.Brain)
	}
	// Unknown normalizes to the absent default (also accepts the word "unknown").
	if err := state.SetBrain("unknown", "", "", nil, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("set unknown: %v", err)
	}
	if state.Brain.Mode != ModeUnknown || state.Brain.Balance != nil {
		t.Fatalf("unknown brain = %+v", state.Brain)
	}
}

func TestParseUntil(t *testing.T) {
	location := testZone() // UTC+03:00
	now := time.Date(2026, 12, 15, 11, 0, 0, 0, location)
	cases := []struct {
		name  string
		value string
		want  time.Time
	}{
		{name: "same day clock", value: "14:30", want: time.Date(2026, 12, 15, 14, 30, 0, 0, location)},
		{name: "later clock", value: "23:59", want: time.Date(2026, 12, 15, 23, 59, 0, 0, location)},
		{name: "past clock rolls to tomorrow", value: "09:00", want: time.Date(2026, 12, 16, 9, 0, 0, 0, location)},
		{name: "exact now rolls to tomorrow", value: "11:00", want: time.Date(2026, 12, 16, 11, 0, 0, 0, location)},
		{name: "single digit hour", value: "9:45", want: time.Date(2026, 12, 16, 9, 45, 0, 0, location)},
		{name: "single digit hour future", value: "9:45", want: time.Date(2026, 12, 15, 9, 45, 0, 0, location)},
		{name: "rfc3339 with offset", value: "2026-12-15T14:30:00+03:00", want: time.Date(2026, 12, 15, 14, 30, 0, 0, location)},
		{name: "rfc3339 utc", value: "2026-12-15T11:30:00Z", want: time.Date(2026, 12, 15, 14, 30, 0, 0, location)},
		{name: "rfc3339 in the past", value: "2026-12-15T09:00:00+03:00", want: time.Date(2026, 12, 15, 9, 0, 0, 0, location)},
	}
	for index, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			reference := now
			// The single-digit-hour case is exercised twice: once with a now
			// after 09:45 (rolls to tomorrow) and once with a now before it
			// (today). Index 5 is the "future" variant.
			if index == 5 {
				reference = time.Date(2026, 12, 15, 8, 0, 0, 0, location)
			}
			got, err := ParseUntil(testCase.value, reference, location)
			if err != nil {
				t.Fatalf("ParseUntil(%q): %v", testCase.value, err)
			}
			if !got.Equal(testCase.want) {
				t.Fatalf("ParseUntil(%q) = %s, want %s", testCase.value, got.Format(time.RFC3339), testCase.want.Format(time.RFC3339))
			}
			if got.Location() != location {
				t.Fatalf("ParseUntil(%q) location = %v, want %v", testCase.value, got.Location(), location)
			}
		})
	}
	for _, bad := range []string{"", "  ", "tomorrow", "25:00", "14:60", "14:3", "14:30:00", "2026-12-15T14:30:00", "2026-12-15"} {
		if _, err := ParseUntil(bad, now, location); err == nil || !journal.IsUsage(err) {
			t.Fatalf("ParseUntil(%q) error = %v, want usage", bad, err)
		}
	}
	// A nil location falls back to time.Local and never panics.
	if _, err := ParseUntil("14:30", now, nil); err != nil {
		t.Fatalf("ParseUntil with nil loc: %v", err)
	}
}

func TestFormatAvailability(t *testing.T) {
	location := testZone() // UTC+03:00
	now := time.Date(2026, 12, 15, 11, 0, 0, 0, location)
	cases := []struct {
		name  string
		state Availability
		want  string
		busy  bool
	}{
		{name: "free", state: Availability{State: AvailabilityFree}, want: "Свободен", busy: false},
		{name: "empty state is free", state: Availability{}, want: "Свободен", busy: false},
		{name: "busy with until and note", state: Availability{State: AvailabilityBusy, Until: "2026-12-15T11:30:00Z", Note: "Работаю. Можешь писать"}, want: "Занят до 14:30 — Работаю. Можешь писать", busy: true},
		{name: "busy with until only", state: Availability{State: AvailabilityBusy, Until: "2026-12-15T11:30:00Z"}, want: "Занят до 14:30", busy: true},
		{name: "busy until passed renders free", state: Availability{State: AvailabilityBusy, Until: "2026-12-15T07:00:00Z", Note: "already done"}, want: "Свободен", busy: false},
		{name: "busy until tomorrow shows date", state: Availability{State: AvailabilityBusy, Until: "2026-12-16T06:00:00Z", Note: "sleeping"}, want: "Занят до 16.12 09:00 — sleeping", busy: true},
		{name: "busy without until with note", state: Availability{State: AvailabilityBusy, Note: "Работаю"}, want: "Занят — Работаю", busy: true},
		{name: "busy without until or note", state: Availability{State: AvailabilityBusy}, want: "Занят", busy: true},
		{name: "bare clock today", state: Availability{State: AvailabilityBusy, Until: "14:30"}, want: "Занят до 14:30", busy: true},
		{name: "note is single-lined and sanitized", state: Availability{State: AvailabilityBusy, Note: "  первая\nвторая\x1b[31m!\x1b[0m  "}, want: "Занят — первая вторая!", busy: true},
		{name: "case-insensitive busy", state: Availability{State: " BUSY ", Note: "x"}, want: "Занят — x", busy: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, busy := availabilityDisplay(testCase.state, now, location)
			if got != testCase.want || busy != testCase.busy {
				t.Fatalf("availabilityDisplay(%+v) = %q, %t; want %q, %t", testCase.state, got, busy, testCase.want, testCase.busy)
			}
			if format := FormatAvailability(testCase.state, now, location); format != testCase.want {
				t.Fatalf("FormatAvailability(%+v) = %q, want %q", testCase.state, format, testCase.want)
			}
		})
	}
	// A bare clock that already passed resolves to tomorrow, so the header is
	// explicit about the day instead of claiming a past 14:30.
	lateNow := time.Date(2026, 12, 15, 15, 0, 0, 0, location)
	if got := FormatAvailability(Availability{State: AvailabilityBusy, Until: "14:30"}, lateNow, location); got != "Занят до 16.12 14:30" {
		t.Fatalf("past bare clock = %q", got)
	}
}

func TestFormatWhenAndUntil(t *testing.T) {
	location := testZone()
	now := time.Date(2026, 12, 15, 11, 0, 0, 0, location)
	if got := FormatWhen("2026-12-15T08:20:00Z", now, location); got != "11:20" {
		t.Fatalf("same-day FormatWhen = %q", got)
	}
	if got := FormatWhen("2026-12-14T08:20:00Z", now, location); got != "14.12 11:20" {
		t.Fatalf("other-day FormatWhen = %q", got)
	}
	if got := FormatWhen("", now, location); got != "" {
		t.Fatalf("empty FormatWhen = %q", got)
	}
	if got := FormatWhen("not-a-time", now, location); got != "" {
		t.Fatalf("invalid FormatWhen = %q", got)
	}
	if got := FormatUntil(time.Date(2026, 12, 15, 14, 30, 0, 0, location), now, location); got != "14:30" {
		t.Fatalf("same-day FormatUntil = %q", got)
	}
	if got := FormatUntil(time.Date(2026, 12, 18, 9, 5, 0, 0, location), now, location); got != "18.12 09:05" {
		t.Fatalf("other-day FormatUntil = %q", got)
	}
}

func TestFormatBrainAndRoute(t *testing.T) {
	balance := func(remaining float64, currency string) *Balance {
		return &Balance{Remaining: remaining, Currency: currency}
	}
	cases := []struct {
		name  string
		brain Brain
		want  string
		route string
	}{
		{name: "remote with balance", brain: Brain{Mode: ModeRemote, Provider: "deepseek", Model: "deepseek-flash", Balance: balance(12.5, "USD")}, want: "brain: remote · deepseek/deepseek-flash · balance: 12.50 USD", route: "remote · deepseek/deepseek-flash"},
		{name: "remote without balance", brain: Brain{Mode: ModeRemote, Provider: "deepseek", Model: "deepseek-flash"}, want: "brain: remote · deepseek/deepseek-flash · balance: unknown", route: "remote · deepseek/deepseek-flash"},
		{name: "remote zero balance", brain: Brain{Mode: ModeRemote, Provider: "deepseek", Model: "deepseek-flash", Balance: balance(0, "USD")}, want: "brain: remote · deepseek/deepseek-flash · balance: 0.00 USD", route: "remote · deepseek/deepseek-flash"},
		{name: "balance without currency", brain: Brain{Mode: ModeRemote, Provider: "deepseek", Model: "deepseek-flash", Balance: balance(12.5, "")}, want: "brain: remote · deepseek/deepseek-flash · balance: 12.50", route: "remote · deepseek/deepseek-flash"},
		{name: "local ignores a stored balance", brain: Brain{Mode: ModeLocal, Provider: "local", Model: "qwen2.5-7b", Balance: balance(99, "USD")}, want: "brain: local · qwen2.5-7b", route: "local · qwen2.5-7b"},
		{name: "local without route", brain: Brain{Mode: ModeLocal}, want: "brain: local", route: "local"},
		{name: "local provider only is not repeated", brain: Brain{Mode: ModeLocal, Provider: "local"}, want: "brain: local", route: "local"},
		{name: "local engine provider name", brain: Brain{Mode: ModeLocal, Provider: "local-llama-cpp", Model: "qwen2.5-7b"}, want: "brain: local · qwen2.5-7b", route: "local · qwen2.5-7b"},
		{name: "unknown", brain: Brain{}, want: "brain: unknown", route: "unknown"},
		{name: "unknown with a stale route", brain: Brain{Provider: "deepseek", Model: "deepseek-flash"}, want: "brain: unknown · deepseek/deepseek-flash", route: "unknown · deepseek/deepseek-flash"},
		{name: "provider only", brain: Brain{Mode: ModeRemote, Provider: "deepseek"}, want: "brain: remote · deepseek · balance: unknown", route: "remote · deepseek"},
		{name: "model only", brain: Brain{Mode: ModeRemote, Model: "deepseek-flash"}, want: "brain: remote · deepseek-flash · balance: unknown", route: "remote · deepseek-flash"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := FormatBrain(testCase.brain); got != testCase.want {
				t.Fatalf("FormatBrain = %q, want %q", got, testCase.want)
			}
			if got := FormatRoute(testCase.brain); got != testCase.route {
				t.Fatalf("FormatRoute = %q, want %q", got, testCase.route)
			}
		})
	}
	if got := FormatBalance(nil); got != "unknown" {
		t.Fatalf("FormatBalance(nil) = %q", got)
	}
}

func TestFormatContext(t *testing.T) {
	percent := 34
	zero := 0
	cases := []struct {
		name    string
		context Context
		want    string
	}{
		{name: "empty", context: Context{}, want: ""},
		{name: "phase only", context: Context{Phase: "ok"}, want: "ok"},
		{name: "full", context: Context{Phase: "working", Percent: &percent, Note: "12k/32k"}, want: "working · 34% · 12k/32k"},
		{name: "zero percent", context: Context{Phase: "ok", Percent: &zero}, want: "ok · 0%"},
		{name: "note only", context: Context{Note: "hand edited"}, want: "hand edited"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := FormatContext(testCase.context); got != testCase.want {
				t.Fatalf("FormatContext = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestBuildStatus(t *testing.T) {
	now := testInstant()
	location := testZone()
	state := Default()
	if err := state.SetBrain("remote", "deepseek", "deepseek-flash", &Balance{Remaining: 12.5, Currency: "USD"}, now); err != nil {
		t.Fatalf("set brain: %v", err)
	}
	first, _ := state.AddNote("first", "", now)
	if _, err := state.AddNote("second", "", now.Add(time.Minute)); err != nil {
		t.Fatalf("add note: %v", err)
	}
	if _, err := state.MarkRead([]string{first.ID}, false, now); err != nil {
		t.Fatalf("mark read: %v", err)
	}
	if err := state.SetContext("working", nil, "12k/32k", now); err != nil {
		t.Fatalf("set context: %v", err)
	}

	status := BuildStatus(state, "/tmp/board-state.json", true, now, location)
	if !status.StateExists || status.StatePath != "/tmp/board-state.json" || status.SchemaVersion != SchemaVersion {
		t.Fatalf("status identity = %+v", status)
	}
	if status.Unread != 1 || len(status.Notes) != 2 || len(status.Worklog) != 0 || status.Worklog == nil {
		t.Fatalf("status notes/worklog = %+v", status)
	}
	if status.BrainText != "brain: remote · deepseek/deepseek-flash · balance: 12.50 USD" {
		t.Fatalf("BrainText = %q", status.BrainText)
	}
	if status.AvailabilityText != "Свободен" {
		t.Fatalf("AvailabilityText = %q", status.AvailabilityText)
	}
	if status.ContextText != "working · 12k/32k" {
		t.Fatalf("ContextText = %q", status.ContextText)
	}

	// A nil state projects the missing-file defaults.
	missing := BuildStatus(nil, "/tmp/none.json", false, now, location)
	if missing.StateExists || missing.SchemaVersion != SchemaVersion || missing.Unread != 0 || missing.Notes == nil || missing.Worklog == nil {
		t.Fatalf("missing status = %+v", missing)
	}
	if missing.BrainText != "brain: unknown" || missing.AvailabilityText != "Свободен" || missing.ContextText != "" {
		t.Fatalf("missing text = %q / %q / %q", missing.BrainText, missing.AvailabilityText, missing.ContextText)
	}

	// The JSON projection carries both the raw state and the computed text.
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal status: %v", err)
	}
	text := string(encoded)
	for _, want := range []string{`"stateExists":true`, `"brainText":"brain: remote`, `"availabilityText":"Свободен"`, `"unread":1`, `"contextText":"working`} {
		if !strings.Contains(text, want) {
			t.Fatalf("status JSON missing %s:\n%s", want, text)
		}
	}
}
