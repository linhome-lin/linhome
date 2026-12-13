package chat

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/mockllm"
)

// captureRecorder stores the local turn telemetry entries a runner emits.
type captureRecorder struct {
	entries []local.TurnEntry
	err     error
}

// Record implements local.TurnRecorder.
func (recorder *captureRecorder) Record(entry local.TurnEntry) error {
	recorder.entries = append(recorder.entries, entry)
	return recorder.err
}

// localRouteConfig returns a loopback local-route configuration for a mock
// endpoint. The API key stays empty on purpose: the local route has none.
func localRouteConfig(t *testing.T, baseURL string, recorder *captureRecorder) Config {
	t.Helper()
	config := baseConfig(t, baseURL, nil)
	config.Provider = local.LocalRouteName
	config.APIKey = ""
	config.Local = &LocalTelemetry{
		Recorder:    recorder,
		Route:       local.LocalRouteName,
		ModelSHA256: "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db",
		RuntimeTag:  local.ReleaseTag,
		BaseURL:     baseURL,
	}
	return config
}

// localProbeHealth is the pre-turn probe the CLI installs for the local route.
func localProbeHealth(baseURL string) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := local.ProbeHealth(ctx, nil, baseURL)
		return err
	}
}

// eventTypesOf returns the durable event types a runner has written.
func eventTypesOf(runner *Runner) []string {
	events := runner.writer.Events()
	types := make([]string, 0, len(events))
	for _, event := range events {
		types = append(types, event.Type)
	}
	return types
}

// selectionProviders returns the provider of every model/selection row.
func selectionProviders(t *testing.T, runner *Runner) []string {
	t.Helper()
	var providers []string
	for _, event := range runner.writer.Events() {
		if event.Type != "model/selection" {
			continue
		}
		var data modelSelectionData
		if err := json.Unmarshal(event.Data, &data); err != nil {
			t.Fatalf("decode model/selection row: %v", err)
		}
		providers = append(providers, data.Provider)
	}
	return providers
}

func TestLocalRouteTurnRecordsLatencyAndCostTelemetry(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("local answer", mockllm.Usage{Input: 12, Output: 4, CacheRead: 100}))
	defer server.Close()
	recorder := &captureRecorder{}
	config := localRouteConfig(t, server.URL(), recorder)
	config.HealthCheck = localProbeHealth(server.URL())
	runner, _ := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "hello local runtime")
	if outcome.Err != nil {
		t.Fatalf("RunTurn: %v", outcome.Err)
	}
	if !outcome.Completed || outcome.Text != "local answer" {
		t.Fatalf("outcome = %+v", outcome)
	}
	if server.RequestCount() != 1 {
		t.Fatalf("model requests = %d, want 1", server.RequestCount())
	}
	request := server.Request(0)
	if authorization := request.Header.Get("authorization"); authorization != "" {
		t.Fatalf("the local route sent an authorization header: %q", authorization)
	}
	if len(recorder.entries) != 1 {
		t.Fatalf("telemetry entries = %d, want 1", len(recorder.entries))
	}
	entry := recorder.entries[0]
	if entry.Route != local.LocalRouteName {
		t.Errorf("route = %q", entry.Route)
	}
	if entry.ModelSHA256 == "" || entry.RuntimeTag != local.ReleaseTag {
		t.Errorf("provenance = %+v", entry)
	}
	if entry.InputTokens != 12 || entry.OutputTokens != 4 || entry.CacheReadTokens != 100 {
		t.Errorf("tokens = %+v", entry)
	}
	if entry.PromptTokens != 112 {
		t.Errorf("prompt tokens = %d, want input+cacheRead = 112", entry.PromptTokens)
	}
	if entry.CostUSD != 0 {
		t.Errorf("costUsd = %v, want 0 for local inference", entry.CostUSD)
	}
	if entry.WallMillis < 0 || entry.TTFTMillis < 0 {
		t.Errorf("negative timing = %+v", entry)
	}
	if entry.SessionID != runner.SessionID() || entry.Turn != 1 || entry.Step != 1 {
		t.Errorf("entry identity = %+v", entry)
	}
	if entry.BaseURL != server.URL() {
		t.Errorf("entry base URL = %q, want %q", entry.BaseURL, server.URL())
	}
}

func TestHealthProbeFailureWithoutFallbackFailsTurnBeforeEvents(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("must not be called", mockllm.Usage{Input: 1, Output: 1}))
	defer server.Close()
	recorder := &captureRecorder{}
	config := localRouteConfig(t, server.URL(), recorder)
	config.HealthCheck = func(context.Context) error { return errors.New("sidecar is down") }
	runner, _ := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "hello")
	if outcome.Err == nil {
		t.Fatal("RunTurn succeeded with a failed health probe and no fallback")
	}
	if gateway.ErrorCode(outcome.Err) != gateway.CodeTransport {
		t.Fatalf("error code = %q, want %q", gateway.ErrorCode(outcome.Err), gateway.CodeTransport)
	}
	if server.RequestCount() != 0 {
		t.Fatalf("model requests = %d, want 0", server.RequestCount())
	}
	for _, eventType := range eventTypesOf(runner) {
		if eventType == "turn/start" || eventType == "step/start" {
			t.Fatalf("a failed pre-turn probe wrote turn events: %v", eventTypesOf(runner))
		}
	}
	if len(recorder.entries) != 0 {
		t.Fatalf("failed local turn wrote telemetry: %+v", recorder.entries)
	}
}

func TestHealthProbeFailureWithFallbackRunsRemoteTurn(t *testing.T) {
	localServer := mockllm.NewServer(mockllm.TextResponse("local must not run", mockllm.Usage{Input: 1, Output: 1}))
	defer localServer.Close()
	remoteServer := mockllm.NewServer(mockllm.TextResponse("remote answer", mockllm.Usage{Input: 20, Output: 5}))
	defer remoteServer.Close()
	recorder := &captureRecorder{}
	config := localRouteConfig(t, localServer.URL(), recorder)
	config.HealthCheck = func(context.Context) error { return errors.New("sidecar is down") }
	config.FallbackRemote = &FallbackRoute{
		Provider: "deepseek-official",
		Model:    "deepseek-flash",
		BaseURL:  remoteServer.URL(),
		APIKey:   "remote-test-key",
	}
	runner, _ := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "hello")
	if outcome.Err != nil || !outcome.Completed {
		t.Fatalf("outcome = %+v err = %v", outcome, outcome.Err)
	}
	if outcome.Text != "remote answer" {
		t.Fatalf("outcome text = %q", outcome.Text)
	}
	if localServer.RequestCount() != 0 {
		t.Fatalf("the unhealthy local route received %d requests", localServer.RequestCount())
	}
	if remoteServer.RequestCount() != 1 {
		t.Fatalf("remote requests = %d, want 1", remoteServer.RequestCount())
	}
	if len(recorder.entries) != 0 {
		t.Fatalf("remote turn wrote local telemetry: %+v", recorder.entries)
	}
	providers := selectionProviders(t, runner)
	if len(providers) < 2 || providers[len(providers)-1] != "deepseek-official" {
		t.Fatalf("model/selection providers = %v, want the initial local row then the remote fallback", providers)
	}
	// The fallback request must carry the remote credential, not an empty one.
	if authorization := remoteServer.Request(0).Header.Get("authorization"); authorization != "Bearer remote-test-key" {
		t.Fatalf("remote authorization = %q", authorization)
	}
}

func TestLocalTransportFailureIsNotReplayedOnFallback(t *testing.T) {
	localServer := mockllm.NewServer(mockllm.StatusResponse(500, `{"error":"model crashed"}`))
	defer localServer.Close()
	remoteServer := mockllm.NewServer(mockllm.TextResponse("replay must not happen", mockllm.Usage{Input: 1, Output: 1}))
	defer remoteServer.Close()
	recorder := &captureRecorder{}
	config := localRouteConfig(t, localServer.URL(), recorder)
	config.HealthCheck = nil
	config.FallbackRemote = &FallbackRoute{
		Provider: "deepseek-official",
		Model:    "deepseek-flash",
		BaseURL:  remoteServer.URL(),
		APIKey:   "remote-test-key",
	}
	runner, _ := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "hello")
	if outcome.Err == nil {
		t.Fatal("RunTurn succeeded despite a local HTTP failure")
	}
	if gateway.ErrorCode(outcome.Err) != gateway.CodeHTTPError {
		t.Fatalf("error code = %q, want %q", gateway.ErrorCode(outcome.Err), gateway.CodeHTTPError)
	}
	if remoteServer.RequestCount() != 0 {
		t.Fatalf("a failed local turn was silently replayed on the remote route (%d requests)", remoteServer.RequestCount())
	}
	if len(recorder.entries) != 0 {
		t.Fatalf("failed call wrote telemetry: %+v", recorder.entries)
	}
	if _, _, err := journal.VerifyJournal(runner.SessionPath(), journal.EncodingZstd, true); err != nil {
		t.Fatalf("journal after the failed turn is invalid: %v", err)
	}
}

func TestHealthyLocalRouteDoesNotUseFallback(t *testing.T) {
	localServer := mockllm.NewServer(mockllm.TextResponse("local answer", mockllm.Usage{Input: 5, Output: 2}))
	defer localServer.Close()
	remoteServer := mockllm.NewServer(mockllm.TextResponse("remote must not run", mockllm.Usage{Input: 1, Output: 1}))
	defer remoteServer.Close()
	recorder := &captureRecorder{}
	config := localRouteConfig(t, localServer.URL(), recorder)
	config.HealthCheck = localProbeHealth(localServer.URL())
	config.FallbackRemote = &FallbackRoute{
		Provider: "deepseek-official",
		Model:    "deepseek-flash",
		BaseURL:  remoteServer.URL(),
		APIKey:   "remote-test-key",
	}
	runner, _ := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "hello")
	if outcome.Err != nil || !outcome.Completed {
		t.Fatalf("outcome = %+v err = %v", outcome, outcome.Err)
	}
	if localServer.RequestCount() != 1 || remoteServer.RequestCount() != 0 {
		t.Fatalf("requests local=%d remote=%d, want 1/0", localServer.RequestCount(), remoteServer.RequestCount())
	}
	if len(recorder.entries) != 1 {
		t.Fatalf("telemetry entries = %d, want 1", len(recorder.entries))
	}
}

func TestTelemetryFailureDoesNotFailTurn(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("answer", mockllm.Usage{Input: 3, Output: 1}))
	defer server.Close()
	recorder := &captureRecorder{err: errors.New("disk full")}
	config := localRouteConfig(t, server.URL(), recorder)
	runner, _ := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "hello")
	if outcome.Err != nil || !outcome.Completed {
		t.Fatalf("a telemetry failure failed the turn: %+v err = %v", outcome, outcome.Err)
	}
	if !containsText(outcome.Text, "answer") {
		t.Fatalf("outcome text = %q", outcome.Text)
	}
}

// containsText is a tiny substring helper for this test file.
func containsText(text, substring string) bool {
	for index := 0; index+len(substring) <= len(text); index++ {
		if text[index:index+len(substring)] == substring {
			return true
		}
	}
	return len(substring) == 0
}
