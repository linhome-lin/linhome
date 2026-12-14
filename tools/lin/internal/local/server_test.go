package local

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// helperServerSource is a minimal stand-in for llama-server: it serves /health
// and /v1/models on the port it was given. Building it at test time (instead of
// copying the test binary) keeps the child's argv free of `go test` flags, so
// the launcher, the PID record, the real OS process inspector, and the tree
// killer are all exercised against a real process.
const helperServerSource = `package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
)

func main() {
	if os.Getenv("LIN_LOCAL_HELPER_EXIT") == "1" {
		fmt.Fprintln(os.Stderr, "helper: exiting on request")
		os.Exit(3)
	}
	// The launcher's start preflight probes "llama-server --version"; answer in
	// the shape the pinned b13171 build uses so the version check passes.
	for _, argument := range os.Args[1:] {
		if argument == "--version" {
			fmt.Fprintln(os.Stderr, "version: 1.1.1-dev (build 13171, commit 88405c1af)")
			fmt.Fprintln(os.Stderr, "built with the lin test harness")
			return
		}
	}
	port := 0
	args := os.Args[1:]
	for index := 0; index < len(args); index++ {
		if args[index] == "--port" && index+1 < len(args) {
			port, _ = strconv.Atoi(args[index+1])
		}
	}
	if port == 0 {
		os.Exit(4)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("content-type", "application/json")
		writer.Write([]byte("{\"status\":\"ok\"}"))
	})
	mux.HandleFunc("/v1/models", func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("content-type", "application/json")
		json.NewEncoder(writer).Encode(map[string]any{
			"object": "list",
			"data":   []map[string]any{{"id": "local-model", "object": "model"}},
		})
	})
	if err := http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", port), mux); err != nil {
		os.Exit(5)
	}
}
`

// buildHelperServer compiles the stand-in sidecar once per test and returns the
// path to the executable. It is written as llama-server.exe so the real process
// inspector's executable-image check applies.
func buildHelperServer(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	source := filepath.Join(directory, "helper.go")
	if err := os.WriteFile(source, []byte(helperServerSource), 0o644); err != nil {
		t.Fatalf("write helper source: %v", err)
	}
	executable := filepath.Join(directory, "llama-server.exe")
	command := exec.Command("go", "build", "-o", executable, source)
	command.Dir = directory
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("build helper sidecar: %v\n%s", err, output)
	}
	if !isFile(executable) {
		t.Fatalf("helper build produced no executable at %s", executable)
	}
	return executable
}

// testServerConfig returns a fully validated server configuration against a
// temp cache, helper executable, and synthetic model file.
func testServerConfig(t *testing.T, extraEnv ...string) (*Server, ServerConfig) {
	t.Helper()
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	if err := cache.EnsureDirectories(); err != nil {
		t.Fatalf("EnsureDirectories: %v", err)
	}
	executable := buildHelperServer(t)
	modelBytes := []byte("synthetic gguf bytes for the launcher test")
	modelPath := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(modelPath, modelBytes, 0o644); err != nil {
		t.Fatalf("write model: %v", err)
	}
	// The model must live under a path SafePath accepts; a temp dir does.
	safeModel, err := SafePath(modelPath, "model file")
	if err != nil {
		t.Fatalf("SafePath(model): %v", err)
	}
	spec := ModelSpec{
		Name: "test", Repo: "test/models", File: "model.gguf", Revision: "main",
		Size: int64(len(modelBytes)), SHA256: sha256HexOf(modelBytes), CtxHint: 1024,
	}
	config := ServerConfig{
		Cache:         cache,
		Exe:           executable,
		Model:         safeModel,
		ModelSpec:     &spec,
		Port:          0,
		CtxSize:       1024,
		Threads:       2,
		Alias:         "local-model",
		HealthTimeout: 45 * time.Second,
		ExtraEnv:      append([]string{"LIN_LOCAL_HELPER=1"}, extraEnv...),
	}
	server, err := NewServer(config)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer stopCancel()
		_ = server.Stop(stopCtx)
	})
	return server, config
}

func TestServerStartWaitHealthyStop(t *testing.T) {
	server, _ := testServerConfig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer stopCancel()
		_ = server.Stop(stopCtx)
	})
	if server.PID() != 0 {
		t.Fatalf("PID before Start = %d, want 0", server.PID())
	}
	if err := server.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if server.PID() <= 0 {
		t.Fatalf("PID after Start = %d", server.PID())
	}
	if err := server.WaitHealthy(ctx); err != nil {
		t.Fatalf("WaitHealthy: %v", err)
	}
	health, err := ProbeHealth(ctx, nil, server.BaseURL())
	if err != nil {
		t.Fatalf("ProbeHealth: %v", err)
	}
	if health.Status != "ok" {
		t.Fatalf("health status = %q", health.Status)
	}
	models, err := ProbeModels(ctx, nil, server.BaseURL())
	if err != nil {
		t.Fatalf("ProbeModels: %v", err)
	}
	if len(models) != 1 || models[0] != "local-model" {
		t.Fatalf("models = %v", models)
	}
	record := server.Record()
	if record.PID != server.PID() {
		t.Fatalf("record pid = %d, process pid = %d", record.PID, server.PID())
	}
	if record.Port != server.Port() || record.BaseURL != server.BaseURL() {
		t.Fatalf("record address = %s:%d, want %s:%d", record.BaseURL, record.Port, server.BaseURL(), server.Port())
	}
	if record.ModelSHA256 == "" || record.RuntimeTag != ReleaseTag {
		t.Fatalf("record provenance = %+v", record)
	}
	if server.RecordPath() == "" || !isFile(server.RecordPath()) {
		t.Fatalf("PID record not written: %q", server.RecordPath())
	}
	if !isFile(record.StderrLog) {
		t.Fatalf("stderr log not created: %s", record.StderrLog)
	}
	// The recorded stop path re-reads the real process identity before killing.
	if err := server.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !WaitProcessGone(OSInspector{}, record.PID, 15*time.Second) {
		t.Fatalf("PID %d still alive after Stop", record.PID)
	}
	if err := WaitPortFree(ctx, record.Port, 15*time.Second); err != nil {
		t.Fatalf("port %d is still bound after Stop", record.Port)
	}
}

func TestWaitHealthyFailsFastWhenChildExits(t *testing.T) {
	server, _ := testServerConfig(t, "LIN_LOCAL_HELPER_EXIT=1")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := server.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	cache := server.cache
	started := time.Now()
	err := server.WaitHealthy(ctx)
	if err == nil {
		t.Fatal("WaitHealthy accepted a child that exited")
	}
	if elapsed := time.Since(started); elapsed > 15*time.Second {
		t.Fatalf("WaitHealthy took %s to notice a dead child", elapsed)
	}
	if !strings.Contains(err.Error(), "exited before becoming healthy") {
		t.Fatalf("error = %v, want the dead-child diagnostic", err)
	}
	if !strings.Contains(err.Error(), "tail:") {
		t.Fatalf("error = %v, want the server log tail", err)
	}
	if isFile(cache.LatestRecordPath()) {
		t.Fatalf("a failed start left its latest record behind: %s", cache.LatestRecordPath())
	}
}

func TestNewServerRefusesMissingArtifactsAndBadModel(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	if _, err := NewServer(ServerConfig{Cache: cache, Model: filepath.Join(t.TempDir(), "missing.gguf")}); err == nil {
		t.Fatal("NewServer accepted a missing runtime and model")
	}
	executable := buildHelperServer(t)
	modelPath := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(modelPath, []byte("bytes"), 0o644); err != nil {
		t.Fatalf("write model: %v", err)
	}
	spec := ModelSpec{Name: "test", Repo: "test/repo", File: "model.gguf", Size: 999, SHA256: strings.Repeat("0", 64)}
	if _, err := NewServer(ServerConfig{Cache: cache, Exe: executable, Model: modelPath, ModelSpec: &spec}); err == nil || !isDataError(err) {
		t.Fatalf("NewServer(wrong model digest) error = %v, want data error", err)
	}
}

func TestStartPlanDryRunNeedsNoArtifacts(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	smoke, _ := LookupModel("smoke")
	plan, err := BuildStartPlan(ServerConfig{Cache: cache, ModelSpec: &smoke})
	if err != nil {
		t.Fatalf("BuildStartPlan: %v", err)
	}
	if plan.ServerPresent || plan.ModelPresent {
		t.Fatalf("a dry-run plan must not claim artifacts are present: %+v", plan)
	}
	if plan.ServerExe == "" || plan.ModelPath == "" || len(plan.Args) == 0 {
		t.Fatalf("plan = %+v", plan)
	}
	wantPort := strconv.Itoa(plan.Port)
	if field := plan.Args[5]; field != wantPort {
		t.Fatalf("argv port = %q, want %q", field, wantPort)
	}
}

func TestServerArgsExposeNoCredential(t *testing.T) {
	server, _ := testServerConfig(t)
	for _, argument := range server.Args() {
		lower := strings.ToLower(argument)
		if strings.Contains(lower, "api_key") || strings.Contains(lower, "authorization") || strings.HasPrefix(lower, "sk-") {
			t.Fatalf("argv leaks a credential-like argument: %q", argument)
		}
	}
	if server.Plan().Host != DefaultHost {
		t.Fatalf("plan host = %q", server.Plan().Host)
	}
}
