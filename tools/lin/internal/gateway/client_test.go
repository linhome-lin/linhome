package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sseEvent renders one Server-Sent Event.
func sseEvent(name, data string) string {
	return "event: " + name + "\ndata: " + data + "\n\n"
}

// fullTurnSSE is a complete Messages stream with thinking, text, and one tool
// call, including prompt-cache usage fields.
func fullTurnSSE() string {
	var builder strings.Builder
	builder.WriteString(sseEvent("message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"deepseek-flash","usage":{"input_tokens":12,"output_tokens":1,"cache_read_input_tokens":100,"cache_creation_input_tokens":5}}}`))
	builder.WriteString(sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`))
	builder.WriteString(sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}`))
	builder.WriteString(sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG-1"}}`))
	builder.WriteString(sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`))
	builder.WriteString(sseEvent("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`))
	builder.WriteString(sseEvent("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":" running the command"}}`))
	builder.WriteString(sseEvent("content_block_stop", `{"type":"content_block_stop","index":1}`))
	builder.WriteString(sseEvent("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"call_1","name":"pwsh","input":{}}}`))
	builder.WriteString(sseEvent("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"command\":"}}`))
	builder.WriteString(sseEvent("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"echo hi\"}"}}`))
	builder.WriteString(sseEvent("content_block_stop", `{"type":"content_block_stop","index":2}`))
	builder.WriteString(sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":42}}`))
	builder.WriteString(sseEvent("message_stop", `{"type":"message_stop"}`))
	return builder.String()
}

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := New(Config{BaseURL: server.URL, APIKey: "test-key"})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return client
}

func TestIsLoopbackBaseURL(t *testing.T) {
	cases := []struct {
		baseURL string
		want    bool
	}{
		{"http://127.0.0.1:8080", true},
		{"http://127.0.0.1:8080/v1", true},
		{"http://127.0.0.2:8080", true},
		{"http://localhost:8080", true},
		{"http://[::1]:8080", true},
		{"https://127.0.0.1:8443", true},
		{"http://10.0.0.5:8080", false},
		{"http://example.com", false},
		{"https://api.deepseek.com/anthropic", false},
		{"ftp://127.0.0.1:21", false},
		{"", false},
		{"not a url", false},
	}
	for _, testCase := range cases {
		if got := IsLoopbackBaseURL(testCase.baseURL); got != testCase.want {
			t.Errorf("IsLoopbackBaseURL(%q) = %v, want %v", testCase.baseURL, got, testCase.want)
		}
	}
}

func TestNewAllowsAnonymousLoopback(t *testing.T) {
	for _, baseURL := range []string{"http://127.0.0.1:8080", "http://localhost:8080"} {
		client, err := New(Config{BaseURL: baseURL})
		if err != nil {
			t.Fatalf("New(%q) without a key: %v", baseURL, err)
		}
		if client.apiKey != "" {
			t.Fatalf("New(%q) apiKey = %q, want empty", baseURL, client.apiKey)
		}
	}
}

func TestNewRejectsAnonymousRemote(t *testing.T) {
	for _, baseURL := range []string{"https://api.deepseek.com/anthropic", "http://10.0.0.5:8080"} {
		_, err := New(Config{BaseURL: baseURL})
		if err == nil {
			t.Fatalf("New(%q) without a key succeeded, want MISSING_CREDENTIAL", baseURL)
		}
		if !IsCode(err, CodeMissingCredential) {
			t.Fatalf("New(%q) error code = %q, want %q", baseURL, ErrorCode(err), CodeMissingCredential)
		}
	}
}

func TestStreamLoopbackAnonymousSendsNoAuthorization(t *testing.T) {
	var received http.Header
	client := newAnonymousLoopbackClient(t, func(writer http.ResponseWriter, request *http.Request) {
		received = request.Header.Clone()
		writer.Header().Set("content-type", "text/event-stream")
		io.WriteString(writer, fullTurnSSE())
	})
	_, err := client.Stream(context.Background(), Request{
		Model:     "local-model",
		Messages:  []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}},
		MaxTokens: 16,
		Effort:    EffortOff,
	}, nil)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if received.Get("authorization") != "" || received.Get("x-api-key") != "" {
		t.Fatalf("loopback request carried a credential: authorization=%q x-api-key=%q",
			received.Get("authorization"), received.Get("x-api-key"))
	}
	if received.Get("anthropic-version") != AnthropicVersion {
		t.Fatalf("anthropic-version = %q, want %q", received.Get("anthropic-version"), AnthropicVersion)
	}
}

// newAnonymousLoopbackClient starts an httptest endpoint (always loopback) and
// returns a client that carries no API key.
func newAnonymousLoopbackClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := New(Config{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("new anonymous loopback client: %v", err)
	}
	return client
}

func TestStreamTranslatesBlocksUsageAndReplay(t *testing.T) {
	var chunks []StreamChunk
	client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("content-type", "text/event-stream")
		io.WriteString(writer, fullTurnSSE())
	})
	result, err := client.Stream(context.Background(), Request{
		Model:  "deepseek-flash",
		System: "You are lin.",
		Messages: []Message{{
			Role:    "user",
			Content: []ContentBlock{{Type: "text", Text: "run echo"}},
		}},
		Tools:     []ToolSchema{{Name: "pwsh", Description: "Run a command.", Parameters: map[string]any{"type": "object"}}},
		MaxTokens: 4096,
		Effort:    EffortHigh,
	}, func(chunk StreamChunk) error {
		chunks = append(chunks, chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	if len(result.Blocks) != 3 {
		t.Fatalf("blocks = %d, want 3", len(result.Blocks))
	}
	thinking := result.Blocks[0]
	if thinking.Type != "thinking" || thinking.Text != "plan" || thinking.Signature != "SIG-1" {
		t.Fatalf("thinking block = %+v", thinking)
	}
	if result.Blocks[1].Type != "text" || result.Blocks[1].Text != " running the command" {
		t.Fatalf("text block = %+v", result.Blocks[1])
	}
	call := result.Blocks[2]
	if call.Type != "tool_use" || call.ID != "call_1" || call.Name != "pwsh" {
		t.Fatalf("tool call = %+v", call)
	}
	if string(call.Input) != `{"command":"echo hi"}` {
		t.Fatalf("tool input = %s", call.Input)
	}
	if result.Finish.Kind != "tool-calls" {
		t.Fatalf("finish = %+v", result.Finish)
	}
	if result.Usage.InputTokens != 12 || result.Usage.OutputTokens != 42 {
		t.Fatalf("usage = %+v", result.Usage)
	}
	if result.Usage.CacheReadTokens == nil || *result.Usage.CacheReadTokens != 100 {
		t.Fatalf("cache read tokens = %v", result.Usage.CacheReadTokens)
	}
	if result.Usage.CacheWriteTokens == nil || *result.Usage.CacheWriteTokens != 5 {
		t.Fatalf("cache write tokens = %v", result.Usage.CacheWriteTokens)
	}
	if result.Usage.TotalTokens == nil || *result.Usage.TotalTokens != 159 {
		t.Fatalf("total tokens = %v, want 159", result.Usage.TotalTokens)
	}

	// Replay state preserves the thinking signature for the next request.
	response := result.ReplayState["response"].(map[string]any)
	if response["kind"] != "deepseek-messages" || response["version"] != 1 || response["model"] != "deepseek-flash" {
		t.Fatalf("replay response = %+v", response)
	}
	replayBlocks := result.ReplayState["blocks"].([]map[string]any)
	if len(replayBlocks) != 3 || replayBlocks[0]["type"] != "reasoning" || replayBlocks[0]["signature"] != "SIG-1" {
		t.Fatalf("replay blocks = %+v", replayBlocks)
	}
	if replayBlocks[1]["type"] != "text" || replayBlocks[2]["type"] != "tool-call" {
		t.Fatalf("replay blocks = %+v", replayBlocks)
	}

	// The neutral stream order matches the wire order.
	wantTypes := []string{
		"block-start", "reasoning-delta", "block-end", "block-start", "text-delta",
		"block-end", "block-start", "tool-call-delta", "tool-call-delta", "tool-call-delta", "block-end",
		"usage", "finish",
	}
	if len(chunks) != len(wantTypes) {
		t.Fatalf("chunks = %d, want %d: %+v", len(chunks), len(wantTypes), chunks)
	}
	for index, want := range wantTypes {
		if chunks[index].Type != want {
			t.Fatalf("chunk %d type = %q, want %q", index, chunks[index].Type, want)
		}
	}
}

func TestRequestWireProjection(t *testing.T) {
	var (
		body   []byte
		header http.Header
		path   string
	)
	client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		header = request.Header.Clone()
		path = request.URL.Path
		body, _ = io.ReadAll(request.Body)
		writer.Header().Set("content-type", "text/event-stream")
		io.WriteString(writer, sseEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":1,"output_tokens":1}}}`)+
			sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"ok"}}`)+
			sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`)+
			sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`)+
			sseEvent("message_stop", `{"type":"message_stop"}`))
	})
	_, err := client.Stream(context.Background(), Request{
		Model:  "deepseek-flash",
		System: "system prompt",
		Messages: []Message{
			{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hello"}}},
		},
		Tools:     []ToolSchema{{Name: "read", Description: "Read a file.", Parameters: map[string]any{"type": "object", "properties": map[string]any{"file_path": map[string]any{"type": "string"}}}}},
		MaxTokens: 1234,
		Effort:    EffortMax,
	}, nil)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if path != "/v1/messages" {
		t.Fatalf("path = %q, want /v1/messages", path)
	}
	if got := header.Get("authorization"); got != "Bearer test-key" {
		t.Fatalf("authorization = %q", got)
	}
	if header.Get("x-api-key") != "" {
		t.Fatalf("unexpected x-api-key header")
	}
	if got := header.Get("anthropic-version"); got != AnthropicVersion {
		t.Fatalf("anthropic-version = %q", got)
	}
	if got := header.Get("accept"); got != "text/event-stream" {
		t.Fatalf("accept = %q", got)
	}
	text := string(body)
	for _, want := range []string{
		`"model":"deepseek-flash"`,
		`"stream":true`,
		`"max_tokens":1234`,
		`"thinking":{"type":"enabled"}`,
		`"output_config":{"effort":"max"}`,
		`"system":"system prompt"`,
		`"input_schema":{"properties"`,
		`"name":"read"`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("request body missing %s: %s", want, text)
		}
	}
}

func TestEffortOffDisablesThinking(t *testing.T) {
	var body []byte
	client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		body, _ = io.ReadAll(request.Body)
		writer.Header().Set("content-type", "text/event-stream")
		io.WriteString(writer, sseEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":1,"output_tokens":1}}}`)+
			sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"ok"}}`)+
			sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`)+
			sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`)+
			sseEvent("message_stop", `{"type":"message_stop"}`))
	})
	if _, err := client.Stream(context.Background(), Request{
		Model:    "deepseek-flash",
		Messages: []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}},
		Effort:   EffortOff,
	}, nil); err != nil {
		t.Fatalf("stream: %v", err)
	}
	if !strings.Contains(string(body), `"thinking":{"type":"disabled"}`) {
		t.Fatalf("thinking not disabled: %s", body)
	}
	if strings.Contains(string(body), "output_config") {
		t.Fatalf("output_config sent for effort=off: %s", body)
	}
}

func TestCacheControlBreakpoints(t *testing.T) {
	var body []byte
	client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		body, _ = io.ReadAll(request.Body)
		writer.Header().Set("content-type", "text/event-stream")
		io.WriteString(writer, sseEvent("message_start", `{"type":"message_start","message":{"usage":{}}}`)+
			sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"ok"}}`)+
			sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`)+
			sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`)+
			sseEvent("message_stop", `{"type":"message_stop"}`))
	})
	if _, err := client.Stream(context.Background(), Request{
		Model:        "deepseek-flash",
		System:       "stable prefix",
		Messages:     []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}},
		Tools:        []ToolSchema{{Name: "read", Description: "Read.", Parameters: map[string]any{"type": "object"}}, {Name: "glob", Description: "Glob.", Parameters: map[string]any{"type": "object"}}},
		Effort:       EffortHigh,
		CacheControl: true,
	}, nil); err != nil {
		t.Fatalf("stream: %v", err)
	}
	text := string(body)
	if !strings.Contains(text, `"system":[{"type":"text","text":"stable prefix","cache_control":{"type":"ephemeral"}}]`) {
		t.Fatalf("system cache breakpoint missing: %s", text)
	}
	if strings.Count(text, `"cache_control"`) != 2 {
		t.Fatalf("cache breakpoints = %d, want 2 (system + last tool): %s", strings.Count(text, `"cache_control"`), text)
	}
	if !strings.Contains(text, `{"name":"glob","description":"Glob.","input_schema":{"type":"object"},"cache_control":{"type":"ephemeral"}}`) {
		t.Fatalf("last tool breakpoint missing: %s", text)
	}
	// The default request still sends the system prompt as a plain string.
	body = nil
	if _, err := client.Stream(context.Background(), Request{
		Model:    "deepseek-flash",
		System:   "plain",
		Messages: []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}},
	}, nil); err != nil {
		t.Fatalf("stream: %v", err)
	}
	if !strings.Contains(string(body), `"system":"plain"`) || strings.Contains(string(body), "cache_control") {
		t.Fatalf("default request body = %s", body)
	}
}

func TestAPIKeyHeaderStyle(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if got := request.Header.Get("x-api-key"); got != "test-key" {
			t.Errorf("x-api-key = %q", got)
		}
		if got := request.Header.Get("authorization"); got != "" {
			t.Errorf("unexpected authorization header %q", got)
		}
		writer.Header().Set("content-type", "text/event-stream")
		io.WriteString(writer, sseEvent("message_start", `{"type":"message_start","message":{"usage":{}}}`)+
			sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"ok"}}`)+
			sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`)+
			sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","usage":{"output_tokens":1}}}`)+
			sseEvent("message_stop", `{"type":"message_stop"}`))
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: server.URL, APIKey: "test-key", AuthHeader: AuthAPIKey})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	if _, err := client.Stream(context.Background(), Request{
		Model:    "deepseek-flash",
		Messages: []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}},
	}, nil); err != nil {
		t.Fatalf("stream: %v", err)
	}
}

func TestGatewayFailures(t *testing.T) {
	textOnly := func() string {
		return sseEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":1,"output_tokens":1}}}`) +
			sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"ok"}}`) +
			sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`) +
			sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`) +
			sseEvent("message_stop", `{"type":"message_stop"}`)
	}
	cases := []struct {
		name     string
		status   int
		payload  string
		wantCode string
	}{
		{
			name:     "http error",
			status:   http.StatusInternalServerError,
			payload:  `{"error":{"message":"boom"}}`,
			wantCode: CodeHTTPError,
		},
		{
			name:     "event before message_start",
			payload:  sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"x"}}`),
			wantCode: CodeMalformedResponse,
		},
		{
			name:     "invalid JSON data",
			payload:  "event: message_start\ndata: not-json\n\n",
			wantCode: CodeMalformedResponse,
		},
		{
			name:     "stream ends before message_stop",
			payload:  sseEvent("message_start", `{"type":"message_start","message":{"usage":{}}}`) + sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"x"}}`),
			wantCode: CodeStreamClosed,
		},
		{
			name:     "provider error event",
			payload:  sseEvent("error", `{"type":"error","error":{"type":"api_error","message":"upstream broke"}}`),
			wantCode: CodeProviderError,
		},
		{
			name:     "empty response",
			payload:  sseEvent("message_start", `{"type":"message_start","message":{"usage":{}}}`) + sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`) + sseEvent("message_stop", `{"type":"message_stop"}`),
			wantCode: CodeEmptyResponse,
		},
		{
			name: "invalid tool arguments",
			payload: sseEvent("message_start", `{"type":"message_start","message":{"usage":{}}}`) +
				sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"c1","name":"read","input":{}}}`) +
				sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{not json"}}`) +
				sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`) +
				sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`) +
				sseEvent("message_stop", `{"type":"message_stop"}`),
			wantCode: CodeInvalidToolArguments,
		},
		{
			name:     "happy path control",
			payload:  textOnly(),
			wantCode: "",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			status := testCase.status
			if status == 0 {
				status = http.StatusOK
			}
			client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("content-type", "text/event-stream")
				writer.WriteHeader(status)
				io.WriteString(writer, testCase.payload)
			})
			_, err := client.Stream(context.Background(), Request{
				Model:    "deepseek-flash",
				Messages: []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}},
			}, nil)
			if testCase.wantCode == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected %s error", testCase.wantCode)
			}
			if code := ErrorCode(err); code != testCase.wantCode {
				t.Fatalf("error code = %q (%v), want %q", code, err, testCase.wantCode)
			}
		})
	}
}

func TestNewRejectsMissingKeyAndBadURL(t *testing.T) {
	if _, err := New(Config{BaseURL: "https://api.deepseek.com/anthropic"}); !IsCode(err, CodeMissingCredential) {
		t.Fatalf("missing key error = %v", err)
	}
	if _, err := New(Config{BaseURL: "ftp://example.com", APIKey: "k"}); !IsCode(err, CodeInvalidRequest) {
		t.Fatalf("bad scheme error = %v", err)
	}
	if _, err := New(Config{BaseURL: "https://user:pass@example.com", APIKey: "k"}); !IsCode(err, CodeInvalidRequest) {
		t.Fatalf("credentials in URL error = %v", err)
	}
}

func TestMessagesURL(t *testing.T) {
	cases := map[string]string{
		"https://api.deepseek.com/anthropic":  "https://api.deepseek.com/anthropic/v1/messages",
		"https://api.deepseek.com/anthropic/": "https://api.deepseek.com/anthropic/v1/messages",
		"http://127.0.0.1:8080":               "http://127.0.0.1:8080/v1/messages",
		"http://127.0.0.1:8080/v1":            "http://127.0.0.1:8080/v1/messages",
	}
	for input, want := range cases {
		if got := MessagesURL(input); got != want {
			t.Fatalf("MessagesURL(%q) = %q, want %q", input, got, want)
		}
	}
}
