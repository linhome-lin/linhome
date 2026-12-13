package local

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// fakeInspector is a scripted ProcessInspector.
type fakeInspector struct {
	infos map[int]ProcessInfo
	errs  map[int]error
	calls []int
}

func (fake *fakeInspector) Inspect(pid int) (ProcessInfo, error) {
	fake.calls = append(fake.calls, pid)
	if err, ok := fake.errs[pid]; ok {
		return ProcessInfo{}, err
	}
	if info, ok := fake.infos[pid]; ok {
		return info, nil
	}
	return ProcessInfo{}, errors.New("process not found")
}

// fakeKiller records the PIDs it was asked to kill.
type fakeKiller struct {
	killed []int
	err    error
}

func (fake *fakeKiller) KillTree(pid int) error {
	fake.killed = append(fake.killed, pid)
	return fake.err
}

// validRecord returns a PID record that matches validInfo().
func validRecord(port int) PIDRecord {
	return PIDRecord{
		SchemaVersion: SchemaVersion,
		PID:           4242,
		Port:          port,
		BaseURL:       BaseURL(DefaultHost, port),
		Host:          DefaultHost,
		Alias:         DefaultAlias,
		ModelPath:     `D:\Lin_projects\worktrees\lin-local-go\tools\local-runtime\.cache\models\Qwen\model.gguf`,
		ModelBytes:    491400032,
		ModelSHA256:   "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db",
		CtxSize:       DefaultCtxSize,
		Threads:       8,
		RuntimeTag:    ReleaseTag,
		ServerExe:     `D:\cache\runtime\b13171-cpu\llama-server.exe`,
		StartedAtUTC:  "2026-12-13T12:00:00.0000000Z",
		StdoutLog:     `D:\cache\logs\out.log`,
		StderrLog:     `D:\cache\logs\err.log`,
	}
}

// validInfo returns the live process identity matching validRecord.
func validInfo() ProcessInfo {
	start, _ := time.Parse(time.RFC3339Nano, "2026-12-13T12:00:00.0000000Z")
	return ProcessInfo{
		PID:         4242,
		StartTime:   start,
		Executable:  `D:\cache\runtime\b13171-cpu\llama-server.exe`,
		CommandLine: `"D:\cache\runtime\b13171-cpu\llama-server.exe" -m "D:\Lin_projects\worktrees\lin-local-go\tools\local-runtime\.cache\models\Qwen\model.gguf" --host 127.0.0.1 --port 8080 --alias local-model --jinja`,
	}
}

func TestValidateOwnedProcess(t *testing.T) {
	record := validRecord(8080)
	if err := ValidateOwnedProcess(record, validInfo()); err != nil {
		t.Fatalf("ValidateOwnedProcess(valid) error = %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*PIDRecord, *ProcessInfo)
		want   string
	}{
		{"wrong command line", func(_ *PIDRecord, info *ProcessInfo) {
			info.CommandLine = `"C:\Windows\System32\notepad.exe" file.txt`
		}, "does not name llama-server"},
		{"missing model", func(_ *PIDRecord, info *ProcessInfo) {
			info.CommandLine = `llama-server.exe --host 127.0.0.1 --port 8080`
		}, "does not name the recorded model"},
		{"unavailable command line", func(_ *PIDRecord, info *ProcessInfo) {
			info.CommandLine = ""
		}, "command line is unavailable"},
		{"reused pid", func(_ *PIDRecord, info *ProcessInfo) {
			info.StartTime = info.StartTime.Add(10 * time.Second)
		}, "possible PID reuse"},
		{"wrong executable image", func(_ *PIDRecord, info *ProcessInfo) {
			info.Executable = `C:\evil\notepad.exe`
		}, "not a llama-server build"},
		{"pid mismatch", func(_ *PIDRecord, info *ProcessInfo) {
			info.PID = 9999
		}, "reports PID"},
		{"bad record timestamp", func(record *PIDRecord, _ *ProcessInfo) {
			record.StartedAtUTC = "not-a-time"
		}, "not a valid timestamp"},
		{"zero pid", func(record *PIDRecord, _ *ProcessInfo) {
			record.PID = 0
		}, "no usable pid"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			mutatedRecord := record
			mutatedInfo := validInfo()
			testCase.mutate(&mutatedRecord, &mutatedInfo)
			err := ValidateOwnedProcess(mutatedRecord, mutatedInfo)
			if err == nil {
				t.Fatalf("ValidateOwnedProcess accepted the %s case", testCase.name)
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error = %v, want substring %q", err, testCase.want)
			}
		})
	}
}

func TestStopRecordedRefusesForeignProcess(t *testing.T) {
	cache, recordPath := seededCacheWithRecord(t, validRecord(0))
	inspector := &fakeInspector{infos: map[int]ProcessInfo{4242: {
		PID: 4242, StartTime: mustTime(t, "2026-12-13T12:00:00Z"),
		CommandLine: `C:\Windows\System32\notepad.exe`,
	}}}
	killer := &fakeKiller{}
	_, err := StopRecorded(context.Background(), StopOptions{Cache: cache, RecordPath: recordPath, Inspector: inspector, Killer: killer})
	if err == nil || !isRefusal(err) {
		t.Fatalf("StopRecorded(foreign process) error = %v, want refusal", err)
	}
	if len(killer.killed) != 0 {
		t.Fatalf("a refused stop killed PID(s) %v", killer.killed)
	}
}

func TestStopRecordedReportsAlreadyStopped(t *testing.T) {
	cache, recordPath := seededCacheWithRecord(t, validRecord(0))
	inspector := &fakeInspector{errs: map[int]error{4242: errors.New("process not found")}}
	result, err := StopRecorded(context.Background(), StopOptions{Cache: cache, RecordPath: recordPath, Inspector: inspector, Killer: &fakeKiller{}})
	if err != nil {
		t.Fatalf("StopRecorded(already stopped): %v", err)
	}
	if result.Stopped {
		t.Fatal("already-stopped result reports Stopped=true")
	}
	if result.Reason != "process is not running" {
		t.Fatalf("reason = %q", result.Reason)
	}
}

func TestStopRecordedHappyPath(t *testing.T) {
	port, err := ResolveFreePort(0)
	if err != nil {
		t.Fatalf("ResolveFreePort: %v", err)
	}
	record := validRecord(port)
	record.BaseURL = BaseURL(DefaultHost, port)
	cache, recordPath := seededCacheWithRecord(t, record)
	state := &fakeLifecycleInspector{info: validInfo(), alive: true}
	result, err := StopRecorded(context.Background(), StopOptions{
		Cache: cache, RecordPath: recordPath, Inspector: state, Killer: state,
	})
	if err != nil {
		t.Fatalf("StopRecorded: %v", err)
	}
	if !result.Stopped || result.Reason != "stopped" {
		t.Fatalf("result = %+v", result)
	}
	if !state.killed {
		t.Fatal("the recorded process was not killed")
	}
	if _, err := ReadPIDRecord(recordPath); err != nil {
		t.Fatalf("timestamped record should stay for audit: %v", err)
	}
	if _, err := ReadPIDRecord(cache.LatestRecordPath()); err == nil {
		t.Fatal("latest.json should be removed after a completed stop")
	}
}

func TestStopRecordedMissingRecord(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	if err := cache.EnsureDirectories(); err != nil {
		t.Fatalf("EnsureDirectories: %v", err)
	}
	_, err = StopRecorded(context.Background(), StopOptions{Cache: cache, Inspector: &fakeInspector{}, Killer: &fakeKiller{}})
	if err == nil || !isDataError(err) {
		t.Fatalf("StopRecorded(missing record) error = %v, want data error", err)
	}
}

func TestInspectLatestRecordStaleAndRunning(t *testing.T) {
	cache, _ := seededCacheWithRecord(t, validRecord(0))
	stale := &fakeInspector{errs: map[int]error{4242: errors.New("gone")}}
	status, err := InspectLatestRecord(context.Background(), cache, stale, false)
	if err != nil {
		t.Fatalf("InspectLatestRecord(stale): %v", err)
	}
	if status.Running || status.Record == nil {
		t.Fatalf("stale status = %+v", status)
	}
	running := &fakeInspector{infos: map[int]ProcessInfo{4242: validInfo()}}
	status, err = InspectLatestRecord(context.Background(), cache, running, false)
	if err != nil {
		t.Fatalf("InspectLatestRecord(running): %v", err)
	}
	if !status.Running || status.IdentityError != "" {
		t.Fatalf("running status = %+v", status)
	}
}

// seededCacheWithRecord writes a record into a temp cache and returns the cache
// and the timestamped record path.
func seededCacheWithRecord(t *testing.T, record PIDRecord) (*Cache, string) {
	t.Helper()
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	if err := cache.EnsureDirectories(); err != nil {
		t.Fatalf("EnsureDirectories: %v", err)
	}
	recordPath, err := WritePIDRecord(cache, record)
	if err != nil {
		t.Fatalf("WritePIDRecord: %v", err)
	}
	return cache, recordPath
}

// fakeLifecycleInspector reports alive until KillTree is called.
type fakeLifecycleInspector struct {
	info   ProcessInfo
	alive  bool
	killed bool
}

func (fake *fakeLifecycleInspector) Inspect(pid int) (ProcessInfo, error) {
	if !fake.alive {
		return ProcessInfo{}, errors.New("process not found")
	}
	return fake.info, nil
}

func (fake *fakeLifecycleInspector) KillTree(pid int) error {
	fake.killed = true
	fake.alive = false
	return nil
}

// mustTime parses a test timestamp.
func mustTime(t *testing.T, text string) time.Time {
	t.Helper()
	value, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatalf("parse time %q: %v", text, err)
	}
	return value
}
