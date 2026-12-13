package local

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// propsServer answers GET /props with one scripted body.
func propsServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/props" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("content-type", "application/json")
		_, _ = writer.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

// TestProbePropsReadsTheServerWindow pins the /props window shapes llama.cpp has
// shipped: the b13171 build reports default_generation_settings.n_ctx, older
// builds reported a top-level n_ctx, and a nested params object is tolerated.
func TestProbePropsReadsTheServerWindow(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"b13171 default_generation_settings", `{"default_generation_settings":{"n_ctx":8192,"params":{"temperature":0.8}},"total_slots":4,"model_alias":"local-model"}`, 8192},
		{"top-level n_ctx", `{"n_ctx":4096}`, 4096},
		{"nested params n_ctx", `{"default_generation_settings":{"params":{"n_ctx":2048}}}`, 2048},
		{"context_length alias", `{"default_generation_settings":{"context_length":16384}}`, 16384},
		// M11 measures the 7B tier at 16K and 32K; the probe must report the wide
		// window the launcher passed, because the local preflight and the staged
		// compaction chunker both budget against it.
		{"M11 16K window", `{"default_generation_settings":{"n_ctx":16384},"total_slots":4,"model_alias":"local-model"}`, 16384},
		{"M11 32K window", `{"default_generation_settings":{"n_ctx":32768},"total_slots":4,"model_alias":"local-model"}`, 32768},
		{"no window reported", `{"model_alias":"local-model"}`, 0},
	}
	for _, testCase := range cases {
		server := propsServer(t, testCase.body)
		result, err := ProbeProps(context.Background(), server.Client(), server.URL)
		if err != nil {
			t.Fatalf("%s: ProbeProps: %v", testCase.name, err)
		}
		if result.ContextSize != testCase.want {
			t.Fatalf("%s: context size = %d, want %d", testCase.name, result.ContextSize, testCase.want)
		}
	}
}

// TestProbePropsRefusesNonLoopback keeps the probe inside the local-runtime
// contract: it only ever talks to a loopback endpoint.
func TestProbePropsRefusesNonLoopback(t *testing.T) {
	if _, err := ProbeProps(context.Background(), nil, "http://192.0.2.10:8080"); err == nil {
		t.Fatal("ProbeProps accepted a non-loopback base URL")
	}
}

// tokenizeServer answers POST /tokenize with a token array of the requested
// size; a negative count answers 404 like a runtime without the endpoint.
func tokenizeServer(t *testing.T, status int, count int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/tokenize" {
			http.NotFound(writer, request)
			return
		}
		if status != http.StatusOK {
			writer.WriteHeader(status)
			_, _ = writer.Write([]byte(`{"error":"unavailable"}`))
			return
		}
		tokens := make([]int, count)
		encoded, _ := json.Marshal(map[string]any{"tokens": tokens})
		writer.Header().Set("content-type", "application/json")
		_, _ = writer.Write(encoded)
	}))
	t.Cleanup(server.Close)
	return server
}

// TestCountTokensUsesTheRuntimeTokenizer proves the exact counter and the
// unavailable fallback path.
func TestCountTokensUsesTheRuntimeTokenizer(t *testing.T) {
	server := tokenizeServer(t, http.StatusOK, 7)
	count, available, err := CountTokens(context.Background(), server.Client(), server.URL, "hello world")
	if err != nil || !available || count != 7 {
		t.Fatalf("CountTokens = %d, available=%v, err=%v; want 7/true/nil", count, available, err)
	}

	missing := tokenizeServer(t, http.StatusNotFound, 0)
	if _, available, err := CountTokens(context.Background(), missing.Client(), missing.URL, "hello"); err != nil || available {
		t.Fatalf("missing tokenize endpoint = available=%v err=%v, want false/nil", available, err)
	}
}

// TestParamsBillions pins the model-tier estimate used by the checkpoint
// warning: registry identities and "<n>b" ids parse, quantization tags do not.
func TestParamsBillions(t *testing.T) {
	cases := []struct {
		model string
		want  float64
		known bool
	}{
		{"qwen2.5-1.5b", 1.5, true},
		{"qwen2.5-0.5b-instruct-q4_k_m.gguf", 0.5, true},
		{"Qwen2.5-7B-Instruct-GGUF", 7, true},
		{"qwen2.5-14b-instruct-q4_k_m.gguf", 14, true},
		{"deepseek-flash", 0, false},
		{"not-a-model", 0, false},
	}
	for _, testCase := range cases {
		paramsB, known := ParamsBillions(testCase.model)
		if known != testCase.known || (known && paramsB != testCase.want) {
			t.Fatalf("ParamsBillions(%q) = %.2f/%v, want %.2f/%v", testCase.model, paramsB, known, testCase.want, testCase.known)
		}
	}
}
