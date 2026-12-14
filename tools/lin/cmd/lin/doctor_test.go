package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/doctor"
	"github.com/linhome/lin/internal/memory"
	"github.com/linhome/lin/internal/testfixture"
)

const (
	doctorGoodSession = "session-good-0001"
	doctorGoodProject = "--D-Projects-LLM-Hardness-dsh-vs--"
	doctorSecret      = "test-placeholder-secret-value"
)

func doctorSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func doctorSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	snapshot := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		snapshot[relative] = doctorSHA(data)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return snapshot
}

func doctorAssertSnapshot(t *testing.T, label string, before, after map[string]string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("%s: file count changed %d -> %d", label, len(before), len(after))
	}
	for path, hash := range before {
		if after[path] != hash {
			t.Fatalf("%s: %s changed", label, path)
		}
	}
}

// doctorBuildHome creates the minimal healthy home for CLI tests.
func doctorBuildHome(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("DSH_HOME", filepath.Join(t.TempDir(), "dsh-live"))
	t.Setenv("DEEPSEEK_API_KEY", "test-placeholder-env-key")
	if err := os.MkdirAll(filepath.Join(home, "profiles", "web", "node_modules"), 0o755); err != nil {
		t.Fatalf("mkdir profile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "AGENTS.md"), []byte("# test anchors\n"), 0o644); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}
	profile := `{"name":"dsh-profile-web","dependencies":{"@deepseek-ai/dsh-base":"0.2.3-alpha.4"},"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base","@deepseek-ai/dsh-web-app"]}}}`
	if err := os.WriteFile(filepath.Join(home, "profiles", "web", "package.json"), []byte(profile), 0o644); err != nil {
		t.Fatalf("write package.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "profiles", "web", "cordis.patch.yml"), []byte("- id: compaction-control\n"), 0o644); err != nil {
		t.Fatalf("write cordis.patch.yml: %v", err)
	}
	credentials := "version: 1\nrecords:\n  client-connection/browser-session:\n    kind: grant\n    payload:\n      secret: " + doctorSecret + "\nrefs:\n  DEEPSEEK_API_KEY: test-placeholder-ref-value\n"
	if err := os.WriteFile(filepath.Join(home, ".credentials.yaml"), []byte(credentials), 0o600); err != nil {
		t.Fatalf("write credentials: %v", err)
	}
	sessionDir := filepath.Join(home, "sessions", doctorGoodProject, doctorGoodSession)
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatalf("mkdir session: %v", err)
	}
	header := testfixture.RawRecord(testfixture.HeaderFields(doctorGoodSession))
	events := []string{
		testfixture.EventLine(0, "model/selection", testfixture.BaseCreatedAt+1, `{"provider":"deepseek-official","model":"deepseek-flash","reasoningEffort":"high"}`),
		testfixture.EventLine(1, "tool/call", testfixture.BaseCreatedAt+2, `{"name":"read"}`),
		testfixture.EventLine(2, "session/title", testfixture.BaseCreatedAt+3, `{"title":"CLI good session","messageSeqs":[]}`),
	}
	testfixture.WriteZstdJournal(t, sessionDir, "session.v4.jsonl.zstd", header, events, 2, 2)
	store, err := memory.Open(memory.Options{Path: filepath.Join(home, "memory.sqlite3"), ReadWrite: true, SessionID: doctorGoodSession})
	if err != nil {
		t.Fatalf("open memory: %v", err)
	}
	if _, err := store.Write(context.Background(), memory.WriteOptions{Type: "fact", Title: "CLI fact", Content: "a fixture fact", Space: "hand"}); err != nil {
		t.Fatalf("write memory: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close memory: %v", err)
	}
	missingCache := filepath.Join(t.TempDir(), "missing-cache")
	return home, missingCache
}

func TestDoctorCLIUsageAndHelp(t *testing.T) {
	code, stdout, _ := runCLI(t, "doctor", "--help")
	if code != 0 || !strings.Contains(stdout, "lin doctor") || !strings.Contains(stdout, "--home") {
		t.Fatalf("doctor --help: code=%d stdout=%q", code, stdout)
	}
	code, _, stderr := runCLI(t, "doctor")
	if code != exitUsage || !strings.Contains(stderr, "lin doctor") || !strings.Contains(stderr, "--home") {
		t.Fatalf("doctor without --home: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, "doctor", "--home")
	if code != exitUsage || !strings.Contains(stderr, "--home") {
		t.Fatalf("doctor --home without value: code=%d stderr=%q", code, stderr)
	}
	code, _, _ = runCLI(t, "doctor", "--bogus", "x")
	if code != exitUsage {
		t.Fatalf("unknown flag: code=%d", code)
	}
	code, _, _ = runCLI(t, "doctor", "--home", t.TempDir(), "extra")
	if code != exitUsage {
		t.Fatalf("positional argument: code=%d", code)
	}
	missing := filepath.Join(t.TempDir(), "missing-home")
	code, _, stderr = runCLI(t, "doctor", "--home", missing)
	if code != exitVerification || !strings.Contains(stderr, "lin doctor") {
		t.Fatalf("missing home: code=%d stderr=%q", code, stderr)
	}
	// The root usage names the command.
	code, stdout, _ = runCLI(t, "help")
	if code != 0 || !strings.Contains(stdout, "lin doctor --home") {
		t.Fatalf("root usage missing doctor: code=%d", code)
	}
}

func TestDoctorCLIHumanAndJSON(t *testing.T) {
	home, missingCache := doctorBuildHome(t)
	before := doctorSnapshot(t, home)

	code, stdout, stderr := runCLI(t, "doctor", "--home", home, "--json", "--local-cache", missingCache)
	if code != exitOK {
		t.Fatalf("doctor --json: code=%d stderr=%q", code, stderr)
	}
	var report doctor.Report
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("parse doctor json: %v", err)
	}
	if report.Tool != doctor.ToolName || report.Version != "0.12.0" || report.Result != doctor.ResultReady || !report.ReadOnly {
		t.Fatalf("report identity = tool=%q version=%q result=%q readOnly=%t", report.Tool, report.Version, report.Result, report.ReadOnly)
	}
	if report.Readiness < 90 {
		t.Fatalf("readiness = %d, want >= 90", report.Readiness)
	}
	if len(report.Blockers) != 0 {
		t.Fatalf("unexpected blockers: %+v", report.Blockers)
	}
	if report.Inventory.Sessions.Total != 1 || report.Inventory.Memory == nil || report.Inventory.Memory.Active != 1 {
		t.Fatalf("inventory = sessions %+v memory %+v", report.Inventory.Sessions, report.Inventory.Memory)
	}
	for _, gate := range report.Gates {
		if !gate.Ready {
			t.Fatalf("gate %s blocked by %v", gate.Stage, gate.Blockers)
		}
	}
	if strings.Contains(stdout, doctorSecret) {
		t.Fatalf("json output leaked a credential value")
	}
	doctorAssertSnapshot(t, "home after --json", before, doctorSnapshot(t, home))

	code, stdout, stderr = runCLI(t, "doctor", "--home", home, "--local-cache", missingCache)
	if code != exitOK {
		t.Fatalf("doctor human: code=%d stderr=%q", code, stderr)
	}
	for _, marker := range []string{"lin doctor", "read-only:", "result:", "readiness:", "gates:", "checks:", "blockers:", "inventory:", "RESULT:"} {
		if !strings.Contains(stdout, marker) {
			t.Fatalf("human output missing %q:\n%s", marker, stdout)
		}
	}
	if strings.Contains(stdout, doctorSecret) || strings.Contains(stderr, doctorSecret) {
		t.Fatalf("human output leaked a credential value")
	}
	doctorAssertSnapshot(t, "home after human", before, doctorSnapshot(t, home))
}

func TestDoctorCLIBlockersExitNonZero(t *testing.T) {
	home, missingCache := doctorBuildHome(t)
	// Make the home the DSH_HOME live fence: home_fence must fail and exit 1,
	// while the report is still complete.
	t.Setenv("DSH_HOME", home)
	code, stdout, stderr := runCLI(t, "doctor", "--home", home, "--json", "--local-cache", missingCache)
	if code != exitRuntime {
		t.Fatalf("blocked doctor: code=%d, want %d; stderr=%q", code, exitRuntime, stderr)
	}
	var report doctor.Report
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("parse blocked doctor json: %v", err)
	}
	if report.Result != doctor.ResultNotReady || len(report.Blockers) == 0 {
		t.Fatalf("result=%s blockers=%v", report.Result, report.Blockers)
	}
	if report.Inventory.Sessions.Total != 1 {
		t.Fatalf("a blocked home must still be inventoried: sessions=%d", report.Inventory.Sessions.Total)
	}
}

// --- live-copy test ------------------------------------------------------------------

func doctorLiveHome() string {
	if override := strings.TrimSpace(os.Getenv("LINHOME_LIVE_HOME")); override != "" {
		return override
	}
	return filepath.Join("C:", "Linhome", "home")
}

func doctorLiveMemoryDB(liveHome string) string {
	if override := strings.TrimSpace(os.Getenv("LINHOME_LIVE_MEMORY")); override != "" {
		if info, err := os.Stat(override); err == nil && info.Mode().IsRegular() {
			return override
		}
		return ""
	}
	candidates := make([]string, 0, 3)
	if dshHome := strings.TrimSpace(os.Getenv("DSH_HOME")); dshHome != "" && dshHome != liveHome {
		candidates = append(candidates, filepath.Join(dshHome, "dsh-living-memory", "memory.sqlite3"))
	}
	if userHome, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(userHome, ".dsh", "dsh-living-memory", "memory.sqlite3"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return ""
}

func doctorCopyFile(t *testing.T, source, target string) bool {
	t.Helper()
	data, err := os.ReadFile(source)
	if err != nil {
		return false
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(target), err)
	}
	if err := os.WriteFile(target, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", target, err)
	}
	return true
}

func doctorCopyTree(t *testing.T, source, target string) int {
	t.Helper()
	count := 0
	err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, relative)
		if entry.IsDir() {
			return os.MkdirAll(destination, 0o755)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(destination, data, 0o600); err != nil {
			return err
		}
		count++
		return nil
	})
	if err != nil {
		t.Fatalf("copy tree %s: %v", source, err)
	}
	return count
}

func doctorCredentialValues(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	values := []string{}
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`(?m)^\s+(?:secret|token):\s*(\S+)\s*$`),
		regexp.MustCompile(`(?m)^\s+[A-Z0-9_]+:\s*(\S+)\s*$`),
	}
	for _, pattern := range patterns {
		for _, match := range pattern.FindAllStringSubmatch(string(data), -1) {
			if len(match) > 1 && len(match[1]) >= 8 && !strings.HasPrefix(match[1], "http") {
				values = append(values, match[1])
			}
		}
	}
	return values
}

func doctorScheduleCount(t *testing.T, path string) (total, active int, ok bool) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, false
	}
	var store struct {
		Tables struct {
			Tasks map[string]struct {
				Status string `json:"status"`
			} `json:"tasks"`
		} `json:"tables"`
	}
	if err := json.Unmarshal(data, &store); err != nil {
		return 0, 0, false
	}
	for _, task := range store.Tables.Tasks {
		total++
		if task.Status == "active" {
			active++
		}
	}
	return total, active, true
}

// TestDoctorCLILiveCopy is the real-data drill: it copies the live home and the
// live living-memory store (main + WAL + SHM) into a temp directory and runs the
// doctor on the copy only. It skips when the live home/store are absent or in
// short mode. The live files are read, never written.
func TestDoctorCLILiveCopy(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live-home copy in short mode")
	}
	liveHome := doctorLiveHome()
	if info, err := os.Stat(filepath.Join(liveHome, "sessions")); err != nil || !info.IsDir() {
		t.Skipf("live home sessions root not available (%s): %v", liveHome, err)
	}
	liveMemory := doctorLiveMemoryDB(liveHome)
	if liveMemory == "" {
		t.Skip("live living-memory store not available; live copy drill skipped")
	}
	root := t.TempDir()
	copyHome := filepath.Join(root, "home")
	if err := os.MkdirAll(copyHome, 0o755); err != nil {
		t.Fatalf("mkdir copy home: %v", err)
	}
	copiedJournals := doctorCopyTree(t, filepath.Join(liveHome, "sessions"), filepath.Join(copyHome, "sessions"))
	if copiedJournals == 0 {
		t.Skip("no live journals to copy")
	}
	// Stable live files that neither engine writes during the test: hashed before
	// and after the doctor run to show the test/diagnostic did not touch them.
	stableLive := []string{
		filepath.Join(liveHome, "AGENTS.md"),
		filepath.Join(liveHome, ".credentials.yaml"),
		filepath.Join(liveHome, "profiles", "web", "package.json"),
		filepath.Join(liveHome, "profiles", "web", "cordis.patch.yml"),
	}
	stableBefore := map[string]string{}
	for _, path := range stableLive {
		if data, err := os.ReadFile(path); err == nil {
			stableBefore[path] = doctorSHA(data)
		}
	}

	for _, relative := range []string{"AGENTS.md", ".credentials.yaml", "storages/schedule.json", "storages/workspace.json", "profiles/web/package.json", "profiles/web/cordis.patch.yml"} {
		doctorCopyFile(t, filepath.Join(liveHome, filepath.FromSlash(relative)), filepath.Join(copyHome, filepath.FromSlash(relative)))
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		data, err := os.ReadFile(liveMemory + suffix)
		if err != nil {
			if suffix == "" {
				t.Skipf("live memory store is not readable (%s): %v", liveMemory, err)
			}
			continue
		}
		if err := os.WriteFile(filepath.Join(copyHome, "memory.sqlite3")+suffix, data, 0o600); err != nil {
			t.Fatalf("copy memory%s: %v", suffix, err)
		}
	}
	copyBefore := doctorSnapshot(t, copyHome)
	missingCache := filepath.Join(root, "missing-cache")

	code, stdout, stderr := runCLI(t, "doctor", "--home", copyHome, "--json", "--local-cache", missingCache)
	var report doctor.Report
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("parse live-copy doctor json (code=%d stderr=%q): %v", code, stderr, err)
	}
	wantCode := exitRuntime
	if report.Result == doctor.ResultReady {
		wantCode = exitOK
	}
	if code != wantCode {
		t.Fatalf("live-copy exit code = %d, want %d (result=%s)", code, wantCode, report.Result)
	}
	doctorAssertSnapshot(t, "copy home after --json", copyBefore, doctorSnapshot(t, copyHome))
	if report.Home != copyHome {
		t.Fatalf("report home = %s, want copy %s", report.Home, copyHome)
	}
	if fence := report.Inventory.Sessions; fence.Corrupt != 0 || fence.Verified != fence.Total {
		t.Fatalf("live-copy sessions: total=%d verified=%d corrupt=%d torn=%d", fence.Total, fence.Verified, fence.Corrupt, fence.Torn)
	}
	if report.Inventory.Sessions.Total < copiedJournals {
		t.Fatalf("doctor saw %d journals, copied %d", report.Inventory.Sessions.Total, copiedJournals)
	}
	if report.Inventory.Sessions.TopLevel < 2 || report.Inventory.Sessions.Subagents < 1 {
		t.Fatalf("live-copy top-level=%d subagents=%d, want >=2 and >=1", report.Inventory.Sessions.TopLevel, report.Inventory.Sessions.Subagents)
	}
	if check := doctorCheck(t, &report, "sessions"); check.Status == doctor.StatusFail {
		t.Fatalf("sessions check failed on live copy: %s", check.Detail)
	}
	if check := doctorCheck(t, &report, "home_fence"); check.Status != doctor.StatusPass {
		t.Fatalf("copy home fence = %s (%s); the temp copy must be outside the live fences", check.Status, check.Detail)
	}
	if report.Inventory.Memory == nil || report.Inventory.Memory.Location != "home" || report.Inventory.Memory.Active < 10 || !report.Inventory.Memory.Schema.FTS {
		t.Fatalf("live-copy memory inventory = %+v", report.Inventory.Memory)
	}
	memoryCheck := doctorCheck(t, &report, "memory")
	if memoryCheck.Status == doctor.StatusFail {
		t.Fatalf("staged memory should not fail: %s", memoryCheck.Detail)
	}
	if report.Inventory.Memory.UnsupportedCount > 0 && memoryCheck.Status != doctor.StatusWarn {
		t.Fatalf("memory with unsupported write types = %s, want WARN", memoryCheck.Status)
	}
	if liveSchedule := filepath.Join(liveHome, "storages", "schedule.json"); true {
		if total, active, ok := doctorScheduleCount(t, liveSchedule); ok {
			schedule := report.Inventory.Schedules
			if schedule.Total != total || schedule.Active != active {
				t.Fatalf("schedule inventory = total %d active %d, live totals are %d / %d", schedule.Total, schedule.Active, total, active)
			}
			scheduleCheck := doctorCheck(t, &report, "schedule")
			if active > 0 && scheduleCheck.Status != doctor.StatusFail {
				t.Fatalf("active schedules = %s, want FAIL", scheduleCheck.Status)
			}
			if active == 0 && scheduleCheck.Status != doctor.StatusPass {
				t.Fatalf("no active schedules = %s, want PASS", scheduleCheck.Status)
			}
		}
	}
	tools := report.Inventory.Tools
	if tools.TotalCalls == 0 {
		t.Fatalf("live-copy tools inventory is empty")
	}
	toolCheck := doctorCheck(t, &report, "tool_surface")
	if tools.NonNativeCalls > 0 && toolCheck.Status != doctor.StatusFail {
		t.Fatalf("tool_surface = %s, want FAIL when %d non-native calls exist", toolCheck.Status, tools.NonNativeCalls)
	}
	if tools.NonNativeCalls == 0 && toolCheck.Status != doctor.StatusPass {
		t.Fatalf("tool_surface = %s, want PASS when all calls are native", toolCheck.Status)
	}
	subagentCheck := doctorCheck(t, &report, "subagents_jobs")
	if report.Inventory.Sessions.Subagents > 0 && subagentCheck.Status != doctor.StatusFail {
		t.Fatalf("subagents_jobs = %s, want FAIL when subagent journals exist", subagentCheck.Status)
	}
	configCheck := doctorCheck(t, &report, "config_anchors")
	if configCheck.Status == doctor.StatusFail {
		t.Fatalf("config_anchors failed on live copy: %s", configCheck.Detail)
	}
	if !report.Inventory.Config.AgentsPresent || report.Inventory.Credentials.Present == false {
		t.Fatalf("live-copy config/credentials inventory = agents=%t credentials=%t", report.Inventory.Config.AgentsPresent, report.Inventory.Credentials.Present)
	}
	shadowGate := doctorGate(t, &report, doctor.GateShadow)
	handoverGate := doctorGate(t, &report, doctor.GateHandover)
	if !shadowGate.Ready {
		t.Fatalf("shadow gate on live copy = %+v, want ready", shadowGate)
	}
	if !handoverGate.Ready {
		t.Fatalf("handover gate on live copy = %+v, want ready (home, memory, anchors, credentials all non-blocking)", handoverGate)
	}
	if report.Result == doctor.ResultReady && !doctorGate(t, &report, doctor.GateCutover).Ready {
		t.Fatalf("READY result with a blocked cutover gate")
	}

	// No live credential value may appear in either projection.
	liveSecretValues := doctorCredentialValues(t, filepath.Join(liveHome, ".credentials.yaml"))
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal live-copy report: %v", err)
	}
	for _, value := range liveSecretValues {
		if strings.Contains(stdout, value) || strings.Contains(string(encoded), value) {
			t.Fatalf("live-copy JSON leaked a credential value")
		}
	}

	// Human projection on the same copy; it must not write either.
	humanCode, humanStdout, humanStderr := runCLI(t, "doctor", "--home", copyHome, "--local-cache", missingCache)
	if humanCode != wantCode {
		t.Fatalf("human exit code = %d, want %d", humanCode, wantCode)
	}
	for _, marker := range []string{"lin doctor", "readiness:", "gates:", "blockers:", "inventory:", "RESULT:"} {
		if !strings.Contains(humanStdout, marker) {
			t.Fatalf("human live-copy output missing %q", marker)
		}
	}
	for _, value := range liveSecretValues {
		if strings.Contains(humanStdout, value) || strings.Contains(humanStderr, value) {
			t.Fatalf("live-copy human output leaked a credential value")
		}
	}
	doctorAssertSnapshot(t, "copy home after human", copyBefore, doctorSnapshot(t, copyHome))

	// The live stable files were only read.
	for path, before := range stableBefore {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("re-read live file %s: %v", path, err)
		}
		if doctorSHA(data) != before {
			t.Fatalf("live file %s changed during the test", path)
		}
	}
	t.Logf("live copy: %d journal files, %d sessions (%d top-level, %d subagent), %d events; memory active=%d unsupported=%d; result=%s readiness=%d; handover=%t cutover=%t",
		copiedJournals, report.Inventory.Sessions.Total, report.Inventory.Sessions.TopLevel, report.Inventory.Sessions.Subagents,
		report.Inventory.Sessions.Events, report.Inventory.Memory.Active, report.Inventory.Memory.UnsupportedCount,
		report.Result, report.Readiness, handoverGate.Ready, doctorGate(t, &report, doctor.GateCutover).Ready)
}

func doctorCheck(t *testing.T, report *doctor.Report, id string) doctor.Check {
	t.Helper()
	for _, check := range report.Checks {
		if check.ID == id {
			return check
		}
	}
	t.Fatalf("check %s missing", id)
	return doctor.Check{}
}

func doctorGate(t *testing.T, report *doctor.Report, stage string) doctor.Gate {
	t.Helper()
	for _, gate := range report.Gates {
		if gate.Stage == stage {
			return gate
		}
	}
	t.Fatalf("gate %s missing", stage)
	return doctor.Gate{}
}
