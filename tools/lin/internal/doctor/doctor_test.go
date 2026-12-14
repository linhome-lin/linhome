package doctor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/memory"
	"github.com/linhome/lin/internal/testfixture"
)

const (
	goodSessionID = "session-good-0001"
	goodProject   = "--D-Projects-LLM-Hardness-dsh-vs--"
	goodCwd       = `D:\Projects\LLM\Hardness\dsh-vs`
	credSecret    = "test-placeholder-secret-value"
	credToken     = "test-placeholder-token-value"
	credRef       = "test-placeholder-ref-value"
	envKeyValue   = "test-placeholder-env-key"
)

func testClock() time.Time { return time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC) }

func testOptions(t *testing.T, home string) Options {
	t.Helper()
	return Options{
		Home:              home,
		LocalCache:        filepath.Join(t.TempDir(), "missing-cache"),
		ExternalMemoryDBs: []string{},
		LiveHomes:         []string{filepath.Join(t.TempDir(), "live-fence")},
		Port:              5363,
		PortListening:     func(int) bool { return true },
		LookPath:          func(string) (string, error) { return "", fmt.Errorf("not found") },
		Now:               testClock,
	}
}

func shaBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// snapshotTree records every entry under root with its content hash and mtime,
// so a test can prove the doctor created, modified, or deleted nothing.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	snapshot := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			// Directory mtimes are lazily flushed on Windows (a read shortly after
			// creation can observe a pending update), so directories are tracked by
			// presence only; file size/mtime/hash is the read-only proof.
			if relative != "." {
				snapshot[relative+"/"] = "dir"
			}
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		snapshot[relative] = fmt.Sprintf("file size=%d mtime=%d sha256=%s", info.Size(), info.ModTime().UnixNano(), shaBytes(data))
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return snapshot
}

func assertTreesEqual(t *testing.T, label string, before, after map[string]string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("%s: entry count changed %d -> %d", label, len(before), len(after))
	}
	for path, value := range before {
		if after[path] != value {
			t.Fatalf("%s: %s changed\nbefore=%s\nafter=%s", label, path, value, after[path])
		}
	}
}

// writeGoodJournal writes one v4 journal under <home>/sessions/<project>/<id>.
func writeGoodJournal(t *testing.T, home, project, id string, fields map[string]any, events []string) string {
	t.Helper()
	dir := filepath.Join(home, "sessions", project, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir session dir: %v", err)
	}
	if fields == nil {
		fields = testfixture.HeaderFields(id)
	}
	header := testfixture.RawRecord(fields)
	return testfixture.WriteZstdJournal(t, dir, "session.v4.jsonl.zstd", header, events, 2, 2)
}

func eventLine(seq int, eventType, dataJSON string) string {
	return testfixture.EventLine(int64(seq), eventType, testfixture.BaseCreatedAt+int64(seq+1), dataJSON)
}

func goodEvents() []string {
	return []string{
		eventLine(0, "model/selection", `{"provider":"deepseek-official","model":"deepseek-flash","reasoningEffort":"high"}`),
		eventLine(1, "permission/preset", `{"preset":"workspace-write"}`),
		eventLine(2, "tool/call", `{"name":"read","input":{"path":"a"}}`),
		eventLine(3, "tool/result", `{"role":"tool","content":[]}`),
		eventLine(4, "session/title", `{"title":"Good session","messageSeqs":[]}`),
	}
}

func writeCredentialsFixture(t *testing.T, home string) {
	t.Helper()
	contents := fmt.Sprintf(`version: 1
records:
  client-connection/browser-session:
    kind: grant
    payload:
      version: 1
      secret: %s
  deepseek-account-platform/default:
    kind: grant
    payload:
      token: %s
      issuer: https://platform.deepseek.com
refs:
  DEEPSEEK_API_KEY: %s
`, credSecret, credToken, credRef)
	if err := os.WriteFile(filepath.Join(home, ".credentials.yaml"), []byte(contents), 0o600); err != nil {
		t.Fatalf("write credentials: %v", err)
	}
}

func writeProfileFixture(t *testing.T, home string, externalDeps bool) {
	t.Helper()
	profileDir := filepath.Join(home, "profiles", "web")
	if err := os.MkdirAll(filepath.Join(profileDir, "node_modules"), 0o755); err != nil {
		t.Fatalf("mkdir profile: %v", err)
	}
	deps := map[string]string{"@deepseek-ai/dsh-base": "0.2.3-alpha.4"}
	if externalDeps {
		deps["@local/dsh-vs"] = "file:D:/Lin_projects/_plugins/dsh-vs"
	}
	manifest := map[string]any{
		"name":         "dsh-profile-web",
		"private":      true,
		"dependencies": deps,
		"dsh": map[string]any{
			"profile": map[string]any{
				"bundles": []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-web-app"},
			},
		},
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal profile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(profileDir, "package.json"), encoded, 0o644); err != nil {
		t.Fatalf("write package.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(profileDir, "cordis.patch.yml"), []byte("- id: compaction-control\n"), 0o644); err != nil {
		t.Fatalf("write cordis.patch.yml: %v", err)
	}
}

func writeMemoryFixture(t *testing.T, path string, entries []memory.WriteOptions) {
	t.Helper()
	store, err := memory.Open(memory.Options{Path: path, ReadWrite: true, SessionID: goodSessionID})
	if err != nil {
		t.Fatalf("open memory fixture %s: %v", path, err)
	}
	for _, entry := range entries {
		if _, err := store.Write(context.Background(), entry); err != nil {
			store.Close()
			t.Fatalf("write memory fixture: %v", err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close memory fixture: %v", err)
	}
}

// buildGoodHome creates a home the doctor should call READY: anchors, a
// self-contained profile, two credentials records + env key, one verified
// top-level journal using only native tools, and an in-home living-memory store
// with writable types only.
func buildGoodHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("DSH_HOME", filepath.Join(t.TempDir(), "dsh-live"))
	t.Setenv("DEEPSEEK_API_KEY", envKeyValue)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "AGENTS.md"), []byte("# test anchors\n"), 0o644); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}
	writeProfileFixture(t, home, false)
	writeCredentialsFixture(t, home)
	writeGoodJournal(t, home, goodProject, goodSessionID, nil, goodEvents())
	writeMemoryFixture(t, filepath.Join(home, "memory.sqlite3"), []memory.WriteOptions{
		{Type: "fact", Title: "fixture fact", Content: "a fact the doctor can count", Space: "hand"},
		{Type: "todo", Title: "fixture todo", Content: "an open todo the doctor can count", Space: "hand"},
	})
}

func TestGoodHomeIsReadyAndReadOnly(t *testing.T) {
	home := t.TempDir()
	buildGoodHome(t, home)
	before := snapshotTree(t, home)
	report, err := Run(testOptions(t, home))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertTreesEqual(t, "home after doctor", before, snapshotTree(t, home))

	if report.Result != ResultReady {
		t.Fatalf("result = %s, blockers = %+v", report.Result, report.Blockers)
	}
	if report.Readiness < 90 {
		t.Fatalf("readiness = %d, want >= 90 (warnings: %v)", report.Readiness, issueIDs(report.Warnings))
	}
	for _, gate := range report.Gates {
		if !gate.Ready {
			t.Fatalf("gate %s blocked by %v", gate.Stage, gate.Blockers)
		}
	}
	if len(report.Blockers) != 0 {
		t.Fatalf("unexpected blockers: %+v", report.Blockers)
	}
	if len(report.Warnings) != 1 || report.Warnings[0].ID != "local_runtime" {
		t.Fatalf("warnings = %v, want only local_runtime", issueIDs(report.Warnings))
	}
	if report.Inventory.Sessions.Total != 1 || report.Inventory.Sessions.TopLevel != 1 || report.Inventory.Sessions.Corrupt != 0 || report.Inventory.Sessions.Torn != 0 {
		t.Fatalf("sessions inventory = %+v", report.Inventory.Sessions)
	}
	if report.Inventory.Memory == nil || report.Inventory.Memory.Location != "home" || report.Inventory.Memory.Active != 2 {
		t.Fatalf("memory inventory = %+v", report.Inventory.Memory)
	}
	if report.Inventory.Memory.UnsupportedCount != 0 {
		t.Fatalf("good fixture has unsupported memory types: %+v", report.Inventory.Memory.UnsupportedTypes)
	}
	if report.Inventory.Tools.TotalCalls != 1 || report.Inventory.Tools.NonNativeCalls != 0 {
		t.Fatalf("tools inventory = %+v", report.Inventory.Tools)
	}
	if report.Inventory.LivePort.Listening != true || report.Inventory.LivePort.Port != 5363 {
		t.Fatalf("live port = %+v", report.Inventory.LivePort)
	}
	// Compare the JSON projection's secret hygiene even on the good path.
	encoded, _ := json.Marshal(report)
	for _, secret := range []string{credSecret, credToken, credRef, envKeyValue} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("report leaked a credential value")
		}
	}
}

func issueIDs(issues []Issue) []string {
	ids := make([]string, 0, len(issues))
	for _, issue := range issues {
		ids = append(ids, issue.ID)
	}
	return ids
}

func checkStatus(report *Report, id string) string {
	for _, check := range report.Checks {
		if check.ID == id {
			return check.Status
		}
	}
	return ""
}

func gateByStage(t *testing.T, report *Report, stage string) Gate {
	t.Helper()
	for _, gate := range report.Gates {
		if gate.Stage == stage {
			return gate
		}
	}
	t.Fatalf("gate %s missing", stage)
	return Gate{}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestLiveHomeOverlapBlocksHandover(t *testing.T) {
	liveRoot := t.TempDir()
	home := filepath.Join(liveRoot, "home")
	buildGoodHome(t, home)
	opts := testOptions(t, home)
	opts.LiveHomes = []string{liveRoot}
	before := snapshotTree(t, home)
	report, err := Run(opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertTreesEqual(t, "home after doctor", before, snapshotTree(t, home))
	if report.Result != ResultNotReady {
		t.Fatalf("result = %s, want NOT_READY", report.Result)
	}
	if checkStatus(report, "home_fence") != StatusFail {
		t.Fatalf("home_fence = %s, want FAIL", checkStatus(report, "home_fence"))
	}
	shadow := gateByStage(t, report, GateShadow)
	if !shadow.Ready {
		t.Fatalf("shadow gate should stay ready on a live home read-only: %v", shadow.Blockers)
	}
	handover := gateByStage(t, report, GateHandover)
	if handover.Ready || !containsString(handover.Blockers, "home_fence") {
		t.Fatalf("handover gate = %+v, want blocked by home_fence", handover)
	}
}

func TestMemoryStagedVsExternal(t *testing.T) {
	home := t.TempDir()
	buildGoodHome(t, home)
	if err := os.Remove(filepath.Join(home, "memory.sqlite3")); err != nil {
		t.Fatalf("remove home memory: %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = os.Remove(filepath.Join(home, "memory.sqlite3"+suffix))
	}
	externalDir := t.TempDir()
	external := filepath.Join(externalDir, "memory.sqlite3")
	writeMemoryFixture(t, external, []memory.WriteOptions{
		{Type: "fact", Title: "external fact", Content: "lives outside the home", Space: "hand"},
		{Type: "todo", Title: "external todo", Content: "open outside", Space: "hand"},
	})
	externalBefore := snapshotTree(t, externalDir)
	opts := testOptions(t, home)
	opts.ExternalMemoryDBs = []string{external}
	before := snapshotTree(t, home)
	report, err := Run(opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertTreesEqual(t, "home after external-memory doctor", before, snapshotTree(t, home))
	assertTreesEqual(t, "external memory after doctor", externalBefore, snapshotTree(t, externalDir))
	if checkStatus(report, "memory") != StatusFail {
		t.Fatalf("memory = %s, want FAIL for an external-store-only home", checkStatus(report, "memory"))
	}
	if report.Inventory.Memory.Location != "external" || report.Inventory.Memory.Active != 2 {
		t.Fatalf("memory inventory = %+v", report.Inventory.Memory)
	}
	handover := gateByStage(t, report, GateHandover)
	if handover.Ready || !containsString(handover.Blockers, "memory") {
		t.Fatalf("handover gate = %+v, want blocked by memory", handover)
	}
	if len(report.Warnings) == 0 {
		t.Fatalf("expected the external-store warning evidence to remain on the fail check")
	}
	for _, check := range report.Checks {
		if check.ID == "memory" && len(check.Evidence) == 0 {
			t.Fatalf("memory fail check lost its evidence")
		}
	}

	// Stage the store into the home (main + sidecars together) and re-run.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		contents, readErr := os.ReadFile(external + suffix)
		if readErr != nil {
			continue
		}
		if writeErr := os.WriteFile(filepath.Join(home, "memory.sqlite3")+suffix, contents, 0o600); writeErr != nil {
			t.Fatalf("stage memory: %v", writeErr)
		}
	}
	stagedOpts := testOptions(t, home)
	report, err = Run(stagedOpts)
	if err != nil {
		t.Fatalf("Run staged: %v", err)
	}
	if checkStatus(report, "memory") != StatusPass {
		t.Fatalf("staged memory = %s (%s), want PASS", checkStatus(report, "memory"), memoryDetail(report))
	}
	if report.Inventory.Memory.Location != "home" || report.Inventory.Memory.Active != 2 {
		t.Fatalf("staged memory inventory = %+v", report.Inventory.Memory)
	}
	handover = gateByStage(t, report, GateHandover)
	if !handover.Ready {
		t.Fatalf("handover gate after staging = %+v, want ready", handover)
	}
}

func memoryDetail(report *Report) string {
	for _, check := range report.Checks {
		if check.ID == "memory" {
			return check.Detail
		}
	}
	return ""
}

func TestUnknownMemoryTypesWarnOnly(t *testing.T) {
	got := unsupportedMemoryTypes(map[string]int{"fact": 2, "result": 11, "task": 4, "todo": 1})
	if len(got) != 2 || got["result"] != 11 || got["task"] != 4 {
		t.Fatalf("unsupported types = %v, want result=11 task=4", got)
	}
	if none := unsupportedMemoryTypes(map[string]int{"fact": 2, "todo": 1}); none != nil {
		t.Fatalf("writable types reported as unsupported: %v", none)
	}
}

func TestSuppliedMemoryDBAndLivePathRefusal(t *testing.T) {
	home := t.TempDir()
	buildGoodHome(t, home)
	if err := os.Remove(filepath.Join(home, "memory.sqlite3")); err != nil {
		t.Fatalf("remove home memory: %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = os.Remove(filepath.Join(home, "memory.sqlite3"+suffix))
	}
	externalDir := t.TempDir()
	external := filepath.Join(externalDir, "memory.sqlite3")
	writeMemoryFixture(t, external, []memory.WriteOptions{
		{Type: "fact", Title: "supplied fact", Content: "an explicitly supplied copy", Space: "hand"},
	})
	opts := testOptions(t, home)
	opts.MemoryDB = external
	report, err := Run(opts)
	if err != nil {
		t.Fatalf("Run supplied: %v", err)
	}
	if checkStatus(report, "memory") != StatusPass {
		t.Fatalf("supplied memory = %s (%s), want PASS", checkStatus(report, "memory"), memoryDetail(report))
	}
	if report.Inventory.Memory.Location != "supplied" || report.Inventory.Memory.Active != 1 {
		t.Fatalf("supplied memory inventory = %+v", report.Inventory.Memory)
	}
	if !gateByStage(t, report, GateHandover).Ready {
		t.Fatalf("handover gate = %+v, want ready with an explicitly supplied store", gateByStage(t, report, GateHandover))
	}

	// A store inside a live home is refused by lin even when supplied explicitly.
	liveRoot := t.TempDir()
	liveDB := filepath.Join(liveRoot, "memory.sqlite3")
	writeMemoryFixture(t, liveDB, []memory.WriteOptions{
		{Type: "fact", Title: "live fact", Content: "a store the doctor must refuse as an attachment", Space: "hand"},
	})
	opts = testOptions(t, home)
	opts.LiveHomes = []string{liveRoot}
	opts.MemoryDB = liveDB
	report, err = Run(opts)
	if err != nil {
		t.Fatalf("Run live-path supplied: %v", err)
	}
	if checkStatus(report, "memory") != StatusFail {
		t.Fatalf("supplied live-path memory = %s, want FAIL", checkStatus(report, "memory"))
	}
	handover := gateByStage(t, report, GateHandover)
	if handover.Ready || !containsString(handover.Blockers, "memory") {
		t.Fatalf("handover gate = %+v, want blocked by memory", handover)
	}
}

func scheduleStore(t *testing.T, active bool) []byte {
	t.Helper()
	status := "ended"
	if active {
		status = "active"
	}
	store := map[string]any{
		"unit":   map[string]any{"name": "schedule", "version": 2},
		"global": nil,
		"tables": map[string]any{
			"tasks": map[string]any{
				"schedule-a": map[string]any{
					"record": map[string]any{
						"id":          "schedule-a",
						"kind":        "rrule",
						"title":       "daily fixture task",
						"rrule":       "DTSTART;TZID=Europe/Moscow:20261212T110000\nRRULE:FREQ=DAILY",
						"scheduledAt": "2026-12-15T08:00:00.000Z",
					},
					"status": status,
					"target": map[string]any{"kind": "session", "sessionId": goodSessionID},
					"lastDelivery": map[string]any{
						"scheduledAt": "2026-12-14T08:00:00.000Z",
						"deliveredAt": "2026-12-14T08:00:00.024Z",
					},
				},
				"schedule-b": map[string]any{
					"record": map[string]any{"id": "schedule-b", "kind": "rrule", "title": "old task", "scheduledAt": "2026-12-11T07:40:00.000Z"},
					"status": "ended",
					"target": map[string]any{"kind": "session", "sessionId": "session-absent"},
				},
			},
		},
	}
	encoded, err := json.Marshal(store)
	if err != nil {
		t.Fatalf("marshal schedule: %v", err)
	}
	return encoded
}

func writeSchedule(t *testing.T, home string, active bool) {
	t.Helper()
	dir := filepath.Join(home, "storages")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir storages: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "schedule.json"), scheduleStore(t, active), 0o644); err != nil {
		t.Fatalf("write schedule: %v", err)
	}
}

func TestScheduleActiveBlocksCutover(t *testing.T) {
	home := t.TempDir()
	buildGoodHome(t, home)
	writeSchedule(t, home, true)
	report, err := Run(testOptions(t, home))
	if err != nil {
		t.Fatalf("Run active schedule: %v", err)
	}
	if checkStatus(report, "schedule") != StatusFail {
		t.Fatalf("schedule = %s, want FAIL", checkStatus(report, "schedule"))
	}
	if report.Inventory.Schedules.Active != 1 || report.Inventory.Schedules.Ended != 1 {
		t.Fatalf("schedule inventory = %+v", report.Inventory.Schedules)
	}
	if report.Inventory.Schedules.ActiveTasks[0].TargetMissing {
		t.Fatalf("active task target should exist: %+v", report.Inventory.Schedules.ActiveTasks[0])
	}
	shadow := gateByStage(t, report, GateShadow)
	if !shadow.Ready {
		t.Fatalf("shadow gate = %+v, want ready", shadow)
	}
	handover := gateByStage(t, report, GateHandover)
	if !handover.Ready {
		t.Fatalf("handover gate = %+v, want ready (schedule only blocks cutover)", handover)
	}
	cutover := gateByStage(t, report, GateCutover)
	if cutover.Ready || !containsString(cutover.Blockers, "schedule") {
		t.Fatalf("cutover gate = %+v, want blocked by schedule", cutover)
	}

	// Ended-only history is inert: the schedule check passes and the home is READY.
	writeSchedule(t, home, false)
	report, err = Run(testOptions(t, home))
	if err != nil {
		t.Fatalf("Run ended schedule: %v", err)
	}
	if checkStatus(report, "schedule") != StatusPass {
		t.Fatalf("ended-only schedule = %s, want PASS", checkStatus(report, "schedule"))
	}
	if report.Result != ResultReady {
		t.Fatalf("ended-only result = %s, blockers = %v", report.Result, issueIDs(report.Blockers))
	}
}

func TestToolAndSubagentGapsBlockCutoverOnly(t *testing.T) {
	home := t.TempDir()
	buildGoodHome(t, home)
	leadID := "lead-with-vs"
	leadEvents := []string{
		eventLine(0, "model/selection", `{"provider":"deepseek-official","model":"deepseek-flash","reasoningEffort":"high"}`),
		eventLine(1, "permission/preset", `{"preset":"danger-full-access"}`),
		eventLine(2, "tool/call", `{"name":"vs_build"}`),
		eventLine(3, "tool/call", `{"name":"apply_patch"}`),
		eventLine(4, "tool/call", `{"name":"read"}`),
	}
	writeGoodJournal(t, home, goodProject, leadID, testfixture.HeaderFields(leadID), leadEvents)
	childID := "child-0001"
	childFields := testfixture.HeaderFields(childID)
	childFields["parentSession"] = leadID
	childFields["origin"] = "subagent"
	childFields["delegationDepth"] = 1
	childEvents := []string{
		eventLine(0, "job/registered", `{"jobId":"job-1"}`),
		eventLine(1, "subagent/catalog", `{"childId":"child-0001","mode":"continuable"}`),
		eventLine(2, "tool/call", `{"name":"subagent"}`),
	}
	writeGoodJournal(t, home, goodProject, childID, childFields, childEvents)

	report, err := Run(testOptions(t, home))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if checkStatus(report, "tool_surface") != StatusFail {
		t.Fatalf("tool_surface = %s, want FAIL", checkStatus(report, "tool_surface"))
	}
	if checkStatus(report, "subagents_jobs") != StatusFail {
		t.Fatalf("subagents_jobs = %s, want FAIL", checkStatus(report, "subagents_jobs"))
	}
	if report.Inventory.Sessions.TopLevel != 2 || report.Inventory.Sessions.Subagents != 1 {
		t.Fatalf("sessions inventory = %+v", report.Inventory.Sessions)
	}
	if len(report.Inventory.Tools.LinSafeTopLevel) != 1 || report.Inventory.Tools.LinSafeTopLevel[0] != goodSessionID {
		t.Fatalf("lin-safe top-level = %v, want [%s]", report.Inventory.Tools.LinSafeTopLevel, goodSessionID)
	}
	if report.Inventory.Tools.NonNativeCalls != 3 {
		t.Fatalf("non-native calls = %d, want 3 (vs_build, apply_patch, subagent)", report.Inventory.Tools.NonNativeCalls)
	}
	if report.Inventory.Tools.TopLevelNonNativeCalls != 2 {
		t.Fatalf("top-level non-native calls = %d, want 2", report.Inventory.Tools.TopLevelNonNativeCalls)
	}
	handover := gateByStage(t, report, GateHandover)
	if !handover.Ready {
		t.Fatalf("handover gate = %+v, want ready (tool/subagent gaps gate the cutover)", handover)
	}
	cutover := gateByStage(t, report, GateCutover)
	if cutover.Ready || !containsString(cutover.Blockers, "tool_surface") || !containsString(cutover.Blockers, "subagents_jobs") {
		t.Fatalf("cutover gate = %+v, want blocked by tool_surface and subagents_jobs", cutover)
	}
}

func TestCorruptJournalBlocksShadowGate(t *testing.T) {
	home := t.TempDir()
	buildGoodHome(t, home)
	path := filepath.Join(home, "sessions", goodProject, goodSessionID, "session.v4.jsonl.zstd")
	if err := os.WriteFile(path, []byte("this is not a v4 journal"), 0o644); err != nil {
		t.Fatalf("write corrupt journal: %v", err)
	}
	before := snapshotTree(t, home)
	report, err := Run(testOptions(t, home))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertTreesEqual(t, "home after corrupt-journal doctor", before, snapshotTree(t, home))
	if checkStatus(report, "sessions") != StatusFail {
		t.Fatalf("sessions = %s, want FAIL", checkStatus(report, "sessions"))
	}
	if report.Inventory.Sessions.Corrupt != 1 {
		t.Fatalf("corrupt = %d, want 1", report.Inventory.Sessions.Corrupt)
	}
	shadow := gateByStage(t, report, GateShadow)
	if shadow.Ready || !containsString(shadow.Blockers, "sessions") {
		t.Fatalf("shadow gate = %+v, want blocked by sessions", shadow)
	}
}

func TestTornJournalWarnsAndStaysShadowReady(t *testing.T) {
	home := t.TempDir()
	buildGoodHome(t, home)
	path := filepath.Join(home, "sessions", goodProject, goodSessionID, "session.v4.jsonl.zstd")
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	// Append an incomplete Zstandard frame header; Analyze reports a torn tail.
	torn := append(append([]byte{}, contents...), 0x28, 0xb5, 0x2f, 0xfd, 0x00, 0x00)
	if err := os.WriteFile(path, torn, 0o644); err != nil {
		t.Fatalf("write torn journal: %v", err)
	}
	report, err := Run(testOptions(t, home))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if checkStatus(report, "sessions") != StatusWarn {
		t.Fatalf("sessions = %s, want WARN (%s)", checkStatus(report, "sessions"), checkDetail(report, "sessions"))
	}
	if report.Inventory.Sessions.Torn != 1 || report.Inventory.Sessions.Corrupt != 0 {
		t.Fatalf("torn=%d corrupt=%d, want 1/0", report.Inventory.Sessions.Torn, report.Inventory.Sessions.Corrupt)
	}
	shadow := gateByStage(t, report, GateShadow)
	if !shadow.Ready {
		t.Fatalf("shadow gate = %+v, want ready (torn is a warning)", shadow)
	}
}

func checkDetail(report *Report, id string) string {
	for _, check := range report.Checks {
		if check.ID == id {
			return check.Detail
		}
	}
	return ""
}

func TestMissingAnchorsBlocksHandover(t *testing.T) {
	home := t.TempDir()
	buildGoodHome(t, home)
	if err := os.Remove(filepath.Join(home, "AGENTS.md")); err != nil {
		t.Fatalf("remove AGENTS.md: %v", err)
	}
	report, err := Run(testOptions(t, home))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if checkStatus(report, "config_anchors") != StatusFail {
		t.Fatalf("config_anchors = %s, want FAIL", checkStatus(report, "config_anchors"))
	}
	handover := gateByStage(t, report, GateHandover)
	if handover.Ready || !containsString(handover.Blockers, "config_anchors") {
		t.Fatalf("handover gate = %+v, want blocked by config_anchors", handover)
	}
}

func TestProfileExternalDepsWarnOnly(t *testing.T) {
	home := t.TempDir()
	buildGoodHome(t, home)
	writeProfileFixture(t, home, true)
	report, err := Run(testOptions(t, home))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if checkStatus(report, "config_anchors") != StatusWarn {
		t.Fatalf("config_anchors = %s, want WARN", checkStatus(report, "config_anchors"))
	}
	found := false
	for _, check := range report.Checks {
		if check.ID != "config_anchors" {
			continue
		}
		for _, line := range check.Evidence {
			if strings.Contains(line, "external plugin dependency: @local/dsh-vs") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("external dependency evidence missing")
	}
	if gateByStage(t, report, GateHandover).Ready != true {
		t.Fatalf("a profile warning must not block handover")
	}
}

func TestCredentialsShapeAndNoSecretLeak(t *testing.T) {
	home := t.TempDir()
	buildGoodHome(t, home)
	t.Setenv("DEEPSEEK_API_KEY", "")
	before := snapshotTree(t, home)
	report, err := Run(testOptions(t, home))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertTreesEqual(t, "home after credential doctor", before, snapshotTree(t, home))
	if checkStatus(report, "credentials_auth") != StatusWarn {
		t.Fatalf("credentials_auth = %s, want WARN when the env key is unset", checkStatus(report, "credentials_auth"))
	}
	credentials := report.Inventory.Credentials
	if !credentials.Present || !credentials.ShapeValid || credentials.Records != 2 || len(credentials.Refs) != 1 || credentials.Refs[0] != "DEEPSEEK_API_KEY" {
		t.Fatalf("credentials inventory = %+v", credentials)
	}
	if credentials.EnvKeySet {
		t.Fatalf("EnvKeySet = true with an empty environment key")
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	text := string(encoded)
	for _, secret := range []string{credSecret, credToken, credRef} {
		if strings.Contains(text, secret) {
			t.Fatalf("report leaked a credential value")
		}
	}
	if !strings.Contains(text, "DEEPSEEK_API_KEY") {
		t.Fatalf("report should name the ref, not its value")
	}
	// A missing credential file with an env key is a warning, not a blocker.
	if err := os.Remove(filepath.Join(home, ".credentials.yaml")); err != nil {
		t.Fatalf("remove credentials: %v", err)
	}
	t.Setenv("DEEPSEEK_API_KEY", envKeyValue)
	report, err = Run(testOptions(t, home))
	if err != nil {
		t.Fatalf("Run env-only: %v", err)
	}
	if checkStatus(report, "credentials_auth") != StatusWarn {
		t.Fatalf("env-only credentials = %s, want WARN (DSH fallback credential store absent)", checkStatus(report, "credentials_auth"))
	}
	if report.Inventory.Credentials.EnvKeySet != true {
		t.Fatalf("EnvKeySet = false with an environment key")
	}
}

func TestLocalRuntimeFenceBlocksCutover(t *testing.T) {
	liveRoot := t.TempDir()
	home := t.TempDir()
	buildGoodHome(t, home)
	opts := testOptions(t, home)
	opts.LiveHomes = []string{liveRoot}
	opts.LocalCache = filepath.Join(liveRoot, "cache")
	if err := os.MkdirAll(opts.LocalCache, 0o755); err != nil {
		t.Fatalf("mkdir live cache: %v", err)
	}
	report, err := Run(opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if checkStatus(report, "local_runtime") != StatusFail {
		t.Fatalf("local_runtime = %s, want FAIL for a cache inside a live home", checkStatus(report, "local_runtime"))
	}
	if report.Inventory.LocalRuntime.FenceOverlap == "" {
		t.Fatalf("FenceOverlap is empty")
	}
	cutover := gateByStage(t, report, GateCutover)
	if cutover.Ready || !containsString(cutover.Blockers, "local_runtime") {
		t.Fatalf("cutover gate = %+v, want blocked by local_runtime", cutover)
	}
	if gateByStage(t, report, GateHandover).Ready != true {
		t.Fatalf("local cache fence must not block handover")
	}
}

func TestPortProbeSeam(t *testing.T) {
	home := t.TempDir()
	buildGoodHome(t, home)
	opts := testOptions(t, home)
	opts.PortListening = func(int) bool { return false }
	report, err := Run(opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if checkStatus(report, "live_port") != StatusWarn {
		t.Fatalf("live_port = %s, want WARN when port 5363 is free", checkStatus(report, "live_port"))
	}
	if report.Inventory.LivePort.Listening {
		t.Fatalf("LivePort.Listening = true")
	}
	if report.Result != ResultReady {
		t.Fatalf("a free live port is a warning, result = %s", report.Result)
	}
}

func TestWorkspaceRegistryMissingRefsWarn(t *testing.T) {
	home := t.TempDir()
	buildGoodHome(t, home)
	registry := map[string]any{
		"unit": map[string]any{"name": "workspace", "version": 2},
		"global": map[string]any{
			"initialized":        true,
			"defaultWorkspaceId": "ws-1",
			"workspaceIds":       []string{"ws-1", "ws-2"},
		},
		"tables": map[string]any{
			"workspaces": map[string]any{
				"ws-1": map[string]any{"path": goodCwd, "title": "dsh-vs", "sessionIds": []string{goodSessionID}},
				"ws-2": map[string]any{"path": `D:\Projects\Other`, "title": "other", "sessionIds": []string{"session-missing-1", "session-missing-2"}},
			},
		},
	}
	encoded, err := json.Marshal(registry)
	if err != nil {
		t.Fatalf("marshal registry: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(home, "storages"), 0o755); err != nil {
		t.Fatalf("mkdir storages: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "storages", "workspace.json"), encoded, 0o644); err != nil {
		t.Fatalf("write workspace.json: %v", err)
	}
	report, err := Run(testOptions(t, home))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if checkStatus(report, "workspace_registry") != StatusWarn {
		t.Fatalf("workspace_registry = %s, want WARN", checkStatus(report, "workspace_registry"))
	}
	workspace := report.Inventory.WorkspaceRegistry
	if workspace.Workspaces != 2 || workspace.SessionRefs != 3 || workspace.OnDisk != 1 || workspace.Missing != 2 {
		t.Fatalf("workspace inventory = %+v", workspace)
	}
	if report.Result != ResultReady {
		t.Fatalf("missing registry refs are a warning, result = %s", report.Result)
	}
}

func TestRunRejectsMissingHome(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if _, err := Run(Options{Home: missing}); err == nil {
		t.Fatalf("Run on a missing home should return an error")
	}
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := Run(Options{Home: file}); err == nil {
		t.Fatalf("Run on a file home should return an error")
	}
	if _, err := Run(Options{}); err == nil {
		t.Fatalf("Run with an empty home should return an error")
	}
}

func TestParseCredentialShape(t *testing.T) {
	data := []byte(`version: 1
records:
  client-connection/browser-session:
    kind: grant
    payload:
      secret: VALUE-ONE-NEVER-READ
  deepseek-account-platform/default:
    kind: grant
    payload:
      token: VALUE-TWO-NEVER-READ
refs:
  DEEPSEEK_API_KEY: VALUE-THREE-NEVER-READ
  OTHER_REF: VALUE-FOUR
`)
	version, records, refs, valid := parseCredentialShape(data)
	if !valid || version != "1" || records != 2 || len(refs) != 2 || refs[0] != "DEEPSEEK_API_KEY" || refs[1] != "OTHER_REF" {
		t.Fatalf("shape = version=%q records=%d refs=%v valid=%t", version, records, refs, valid)
	}
	for _, value := range []string{version, strings.Join(refs, ",")} {
		if strings.Contains(value, "NEVER-READ") || strings.Contains(value, "VALUE-") {
			t.Fatalf("shape parser captured a secret value")
		}
	}
}

func TestPathOverlapHelpers(t *testing.T) {
	root := filepath.Join(t.TempDir(), "live")
	if overlap := overlapPath(filepath.Join(root, "home"), []string{root}); overlap == "" {
		t.Fatalf("child should overlap its root")
	}
	if overlap := overlapPath(root, []string{path(filepath.Join(root, "home"))}); overlap == "" {
		t.Fatalf("root should overlap its child")
	}
	other := filepath.Join(t.TempDir(), "other")
	if overlap := overlapPath(other, []string{root}); overlap != "" {
		t.Fatalf("unrelated paths overlap: %s", overlap)
	}
}

func path(value string) string { return value }
