// Package mockllm is an offline Messages endpoint for tests: it serves
// scripted Anthropic-wire SSE responses and records the request bodies it
// receives, so no test ever touches the network or spends tokens. It is only
// imported by tests.
package mockllm

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// Usage is the token accounting a scripted response reports on the wire.
type Usage struct {
	Input      int
	Output     int
	CacheRead  int
	CacheWrite int
}

// ToolCall is one scripted tool_use block.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// Response is one scripted HTTP response.
type Response struct {
	Status int
	Body   string
}

// RecordedRequest is one request the mock endpoint received.
type RecordedRequest struct {
	Path   string
	Header http.Header
	Body   []byte
	JSON   map[string]any
}

// Server is a scripted Messages endpoint.
type Server struct {
	httpServer *httptest.Server
	mu         sync.Mutex
	responses  []Response
	next       int
	requests   []RecordedRequest
	propsBody  string
	tokenize   func(content string) int
	tokenized  []string
}

// NewServer starts a mock endpoint with the given scripted responses in order.
func NewServer(responses ...Response) *Server {
	server := &Server{responses: responses}
	server.httpServer = httptest.NewServer(http.HandlerFunc(server.handle))
	return server
}

// URL is the mock base URL (pass as gateway BaseURL).
func (server *Server) URL() string { return server.httpServer.URL }

// Client returns the httptest server's HTTP client (the probe adapters take a
// *http.Client).
func (server *Server) Client() *http.Client { return server.httpServer.Client() }

// Close stops the mock endpoint.
func (server *Server) Close() {
	if server.httpServer != nil {
		server.httpServer.Close()
	}
}

// SetProps scripts the GET /props body. An empty body leaves /props answering
// 404, which is what a runtime that does not report its window does.
func (server *Server) SetProps(body string) {
	server.mu.Lock()
	defer server.mu.Unlock()
	server.propsBody = body
}

// SetTokenize scripts the POST /tokenize token count. A nil counter leaves
// /tokenize answering 404 (the pinned runtime may not expose it).
func (server *Server) SetTokenize(count func(content string) int) {
	server.mu.Lock()
	defer server.mu.Unlock()
	server.tokenize = count
}

// TokenizeRequests returns the content strings /tokenize received.
func (server *Server) TokenizeRequests() []string {
	server.mu.Lock()
	defer server.mu.Unlock()
	contents := make([]string, len(server.tokenized))
	copy(contents, server.tokenized)
	return contents
}

// Append scripts more responses for later requests.
func (server *Server) Append(responses ...Response) {
	server.mu.Lock()
	defer server.mu.Unlock()
	server.responses = append(server.responses, responses...)
}

// RequestCount returns how many requests have arrived.
func (server *Server) RequestCount() int {
	server.mu.Lock()
	defer server.mu.Unlock()
	return len(server.requests)
}

// Requests returns a snapshot of every recorded request.
func (server *Server) Requests() []RecordedRequest {
	server.mu.Lock()
	defer server.mu.Unlock()
	snapshot := make([]RecordedRequest, len(server.requests))
	copy(snapshot, server.requests)
	return snapshot
}

// Request returns one recorded request.
func (server *Server) Request(index int) RecordedRequest {
	server.mu.Lock()
	defer server.mu.Unlock()
	if index < 0 || index >= len(server.requests) {
		return RecordedRequest{}
	}
	return server.requests[index]
}

func (server *Server) handle(writer http.ResponseWriter, request *http.Request) {
	// The local-route probes are answered out of band and never recorded as
	// model calls: existing tests count only Messages requests.
	switch request.URL.Path {
	case "/health":
		writeJSONResponse(writer, http.StatusOK, `{"status":"ok"}`)
		return
	case "/v1/models":
		writeJSONResponse(writer, http.StatusOK, `{"object":"list","data":[{"id":"local-model","object":"model"}]}`)
		return
	case "/props":
		server.mu.Lock()
		propsBody := server.propsBody
		server.mu.Unlock()
		if propsBody == "" {
			writeJSONResponse(writer, http.StatusNotFound, `{"error":"props are disabled on this mock"}`)
			return
		}
		writeJSONResponse(writer, http.StatusOK, propsBody)
		return
	case "/tokenize":
		body, _ := io.ReadAll(request.Body)
		var payload struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal(body, &payload)
		server.mu.Lock()
		counter := server.tokenize
		if counter != nil {
			server.tokenized = append(server.tokenized, payload.Content)
		}
		server.mu.Unlock()
		if counter == nil {
			writeJSONResponse(writer, http.StatusNotFound, `{"error":"tokenize is disabled on this mock"}`)
			return
		}
		count := counter(payload.Content)
		if count < 0 {
			count = 0
		}
		tokens := make([]int, count)
		encoded, _ := json.Marshal(map[string]any{"tokens": tokens})
		writeJSONResponse(writer, http.StatusOK, string(encoded))
		return
	}
	body, _ := io.ReadAll(request.Body)
	recorded := RecordedRequest{
		Path:   request.URL.Path,
		Header: request.Header.Clone(),
		Body:   body,
	}
	_ = json.Unmarshal(body, &recorded.JSON)
	server.mu.Lock()
	server.requests = append(server.requests, recorded)
	response := Response{Status: http.StatusInternalServerError, Body: `{"error":"mock has no scripted response left"}`}
	if server.next < len(server.responses) {
		response = server.responses[server.next]
		server.next++
	}
	server.mu.Unlock()

	if response.Status == 0 {
		response.Status = http.StatusOK
	}
	writer.Header().Set("content-type", "text/event-stream")
	writer.WriteHeader(response.Status)
	_, _ = io.WriteString(writer, response.Body)
}

// writeJSONResponse answers a non-Messages probe.
func writeJSONResponse(writer http.ResponseWriter, status int, body string) {
	writer.Header().Set("content-type", "application/json")
	writer.WriteHeader(status)
	_, _ = io.WriteString(writer, body)
}

// sseEvent renders one Server-Sent Event.
func sseEvent(name, data string) string {
	return "event: " + name + "\ndata: " + data + "\n\n"
}

// RawResponse scripts an arbitrary SSE body (used for malformed-stream tests).
func RawResponse(body string) Response {
	return Response{Status: http.StatusOK, Body: body}
}

// StatusResponse scripts an HTTP failure.
func StatusResponse(status int, body string) Response {
	return Response{Status: status, Body: body}
}

// TextResponse scripts one assistant text message with stop_reason end_turn.
func TextResponse(text string, usage Usage) Response {
	var builder strings.Builder
	builder.WriteString(startSSE(usage))
	builder.WriteString(blockStart("text", `{"type":"text","text":""}`, 0, "text"))
	builder.WriteString(textDelta(text, 0))
	builder.WriteString(blockStop(0))
	builder.WriteString(stopSSE("end_turn", usage))
	return Response{Status: http.StatusOK, Body: builder.String()}
}

// ThinkingTextResponse scripts a thinking block then a text block.
func ThinkingTextResponse(thinking, text, signature string, usage Usage) Response {
	var builder strings.Builder
	builder.WriteString(startSSE(usage))
	builder.WriteString(thinkingBlock(thinking, signature, 0))
	builder.WriteString(blockStart("text", `{"type":"text","text":""}`, 1, "text"))
	builder.WriteString(textDelta(text, 1))
	builder.WriteString(blockStop(1))
	builder.WriteString(stopSSE("end_turn", usage))
	return Response{Status: http.StatusOK, Body: builder.String()}
}

// ToolCallResponse scripts a thinking block plus the requested tool calls and
// stop_reason tool_use.
func ToolCallResponse(thinking string, calls []ToolCall, usage Usage) Response {
	var builder strings.Builder
	builder.WriteString(startSSE(usage))
	index := 0
	if thinking != "" {
		builder.WriteString(thinkingBlock(thinking, "sig-"+thinkingSignatureTag(thinking), index))
		index++
	}
	for _, call := range calls {
		builder.WriteString(toolBlock(call, index))
		index++
	}
	builder.WriteString(stopSSE("tool_use", usage))
	return Response{Status: http.StatusOK, Body: builder.String()}
}

// thinkingSignatureTag produces a short deterministic signature suffix.
func thinkingSignatureTag(text string) string {
	if len(text) > 12 {
		text = text[:12]
	}
	return strings.Map(func(character rune) rune {
		switch {
		case character >= 'a' && character <= 'z', character >= 'A' && character <= 'Z', character >= '0' && character <= '9':
			return character
		default:
			return '-'
		}
	}, text)
}

func usageJSON(usage Usage) string {
	output := usage.Output
	if output <= 0 {
		output = 1
	}
	fields := map[string]any{
		"input_tokens":  usage.Input,
		"output_tokens": output,
	}
	if usage.CacheRead > 0 {
		fields["cache_read_input_tokens"] = usage.CacheRead
	}
	if usage.CacheWrite > 0 {
		fields["cache_creation_input_tokens"] = usage.CacheWrite
	}
	encoded, _ := json.Marshal(fields)
	return string(encoded)
}

func startSSE(usage Usage) string {
	data := `{"type":"message_start","message":{"id":"msg_mock","type":"message","role":"assistant","content":[],"model":"deepseek-flash","usage":` + usageJSON(usage) + `}}`
	return sseEvent("message_start", data)
}

func blockStart(nativeType, contentBlock string, index int, label string) string {
	data := `{"type":"content_block_start","index":` + itoa(index) + `,"content_block":` + contentBlock + `}`
	return sseEvent("content_block_start", data)
}

func textDelta(text string, index int) string {
	encoded, _ := json.Marshal(text)
	return sseEvent("content_block_delta", `{"type":"content_block_delta","index":`+itoa(index)+`,"delta":{"type":"text_delta","text":`+string(encoded)+`}}`)
}

func blockStop(index int) string {
	return sseEvent("content_block_stop", `{"type":"content_block_stop","index":`+itoa(index)+`}`)
}

func stopSSE(reason string, usage Usage) string {
	output := usage.Output
	if output <= 0 {
		output = 1
	}
	return sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"`+reason+`","stop_sequence":null},"usage":{"output_tokens":`+itoa(output)+`}}`) +
		sseEvent("message_stop", `{"type":"message_stop"}`)
}

func thinkingBlock(text, signature string, index int) string {
	var builder strings.Builder
	builder.WriteString(blockStart("thinking", `{"type":"thinking","thinking":""}`, index, "thinking"))
	encoded, _ := json.Marshal(text)
	builder.WriteString(sseEvent("content_block_delta", `{"type":"content_block_delta","index":`+itoa(index)+`,"delta":{"type":"thinking_delta","thinking":`+string(encoded)+`}}`))
	if signature != "" {
		encodedSignature, _ := json.Marshal(signature)
		builder.WriteString(sseEvent("content_block_delta", `{"type":"content_block_delta","index":`+itoa(index)+`,"delta":{"type":"signature_delta","signature":`+string(encodedSignature)+`}}`))
	}
	builder.WriteString(blockStop(index))
	return builder.String()
}

func toolBlock(call ToolCall, index int) string {
	var builder strings.Builder
	builder.WriteString(sseEvent("content_block_start", `{"type":"content_block_start","index":`+itoa(index)+`,"content_block":{"type":"tool_use","id":`+quoted(call.ID)+`,"name":`+quoted(call.Name)+`,"input":{}}}`))
	builder.WriteString(sseEvent("content_block_delta", `{"type":"content_block_delta","index":`+itoa(index)+`,"delta":{"type":"input_json_delta","partial_json":`+quoted(call.Arguments)+`}}`))
	builder.WriteString(blockStop(index))
	return builder.String()
}

func quoted(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
