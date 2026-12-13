package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// AnthropicVersion is the Messages wire version the app sends.
const AnthropicVersion = "2023-06-01"

// Config configures one provider endpoint.
type Config struct {
	// BaseURL is the Messages root, e.g. https://api.deepseek.com/anthropic.
	// The client appends /v1/messages unless the path already ends in /v1.
	BaseURL string
	// APIKey is read by the caller from the environment; the client never logs
	// it, persists it, or writes it to an error message. It may be empty only
	// for a loopback base URL: a local inference server on 127.0.0.1 has no
	// credential to send, and inventing a dummy key would make the operator
	// believe one exists.
	APIKey string
	// AuthHeader selects authorization (Bearer) or x-api-key (bare key).
	AuthHeader string
	// HTTPClient overrides the default client (tests).
	HTTPClient *http.Client
}

// Client is one Messages endpoint.
type Client struct {
	baseURL    string
	apiKey     string
	authHeader string
	http       *http.Client
}

// New validates a client configuration.
func New(config Config) (*Client, error) {
	apiKey := strings.TrimSpace(config.APIKey)
	if apiKey == "" && !IsLoopbackBaseURL(config.BaseURL) {
		return nil, newError(CodeMissingCredential, "gateway: missing API key (set DEEPSEEK_API_KEY)")
	}
	baseURL, err := url.Parse(strings.TrimSpace(config.BaseURL))
	if err != nil || baseURL.Scheme == "" || baseURL.Host == "" {
		return nil, newError(CodeInvalidRequest, "gateway: invalid base URL %q", config.BaseURL)
	}
	if baseURL.Scheme != "http" && baseURL.Scheme != "https" {
		return nil, newError(CodeInvalidRequest, "gateway: base URL must be http(s): %q", config.BaseURL)
	}
	if baseURL.User != nil || baseURL.RawQuery != "" || baseURL.Fragment != "" {
		return nil, newError(CodeInvalidRequest, "gateway: base URL must be an HTTP(S) root without credentials, query, or fragment")
	}
	authHeader := config.AuthHeader
	if authHeader == "" {
		authHeader = AuthBearer
	}
	if authHeader != AuthBearer && authHeader != AuthAPIKey {
		return nil, newError(CodeInvalidRequest, "gateway: unsupported auth header %q", authHeader)
	}
	httpClient := config.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &Client{
		baseURL:    strings.TrimRight(baseURL.String(), "/"),
		apiKey:     apiKey,
		authHeader: authHeader,
		http:       httpClient,
	}, nil
}

// IsLoopbackBaseURL reports whether baseURL names a loopback host. Only such an
// endpoint may run without an API key: the local runtime is a process on this
// machine, so a credential would add no security and a missing one must not
// block it.
func IsLoopbackBaseURL(baseURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Host == "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	host := parsed.Hostname()
	if host == "localhost" {
		return true
	}
	address := net.ParseIP(host)
	return address != nil && address.IsLoopback()
}

// BaseURL returns the configured Messages root (never the API key).
func (client *Client) BaseURL() string { return client.baseURL }

// MessagesURL returns the endpoint a request is posted to.
func MessagesURL(baseURL string) string {
	trimmed := strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(trimmed, "/v1") {
		return trimmed + "/messages"
	}
	return trimmed + "/v1/messages"
}

// wireRequest is the Messages request body. It carries exactly the base fields
// the app's serializer sends; no harness metadata is added to the model input.
type wireRequest struct {
	Model        string       `json:"model"`
	Stream       bool         `json:"stream"`
	Messages     []Message    `json:"messages"`
	MaxTokens    int          `json:"max_tokens"`
	Thinking     wireThinking `json:"thinking"`
	OutputConfig *wireEffort  `json:"output_config,omitempty"`
	System       any          `json:"system,omitempty"`
	Tools        []wireTool   `json:"tools,omitempty"`
}

type wireThinking struct {
	Type string `json:"type"` // enabled | disabled
}

type wireEffort struct {
	Effort string `json:"effort"`
}

type wireTool struct {
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"input_schema"`
	CacheControl *wireCacheHint `json:"cache_control,omitempty"`
}

type wireCacheHint struct {
	Type string `json:"type"`
}

type wireSystemBlock struct {
	Type         string         `json:"type"`
	Text         string         `json:"text"`
	CacheControl *wireCacheHint `json:"cache_control,omitempty"`
}

// buildBody projects a Request onto the Messages wire body.
func buildBody(request Request) (*wireRequest, error) {
	if request.Model == "" {
		return nil, newError(CodeInvalidRequest, "gateway: request has no model")
	}
	effort := request.Effort
	if effort == "" {
		effort = EffortHigh
	}
	switch effort {
	case EffortOff, EffortLow, EffortHigh, EffortMax:
	default:
		return nil, newError(CodeInvalidRequest, "gateway: unsupported reasoning effort %q", effort)
	}
	if len(request.Messages) == 0 {
		return nil, newError(CodeInvalidRequest, "gateway: request has no messages")
	}
	maxTokens := request.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 8192
	}
	body := &wireRequest{
		Model:     request.Model,
		Stream:    true,
		Messages:  request.Messages,
		MaxTokens: maxTokens,
		Thinking:  wireThinking{Type: "enabled"},
	}
	cacheHint := &wireCacheHint{Type: "ephemeral"}
	if request.CacheControl {
		if request.System != "" {
			body.System = []wireSystemBlock{{Type: "text", Text: request.System, CacheControl: cacheHint}}
		}
	} else if request.System != "" {
		body.System = request.System
	}
	if effort == EffortOff {
		body.Thinking = wireThinking{Type: "disabled"}
	} else {
		body.OutputConfig = &wireEffort{Effort: effort}
	}
	for _, tool := range request.Tools {
		parameters := tool.Parameters
		if parameters == nil {
			parameters = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		body.Tools = append(body.Tools, wireTool{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: parameters,
		})
	}
	if request.CacheControl && len(body.Tools) > 0 {
		// One breakpoint at the end of the static prefix: the tool block.
		body.Tools[len(body.Tools)-1].CacheControl = cacheHint
	}
	return body, nil
}

// Stream posts one request and consumes its SSE response, calling onChunk for
// every neutral stream event and returning the settled result. A malformed
// stream, an HTTP failure, cancellation, or an incomplete stream is returned as
// a classified *Error and no partial result is fabricated.
func (client *Client) Stream(ctx context.Context, request Request, onChunk func(StreamChunk) error) (*Result, error) {
	body, err := buildBody(request)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, wrapError(CodeInvalidRequest, err, "gateway: encode request: %v", err)
	}
	endpoint := MessagesURL(client.baseURL)
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, wrapError(CodeInvalidRequest, err, "gateway: build request: %v", err)
	}
	httpRequest.Header.Set("content-type", "application/json")
	httpRequest.Header.Set("accept", "text/event-stream")
	httpRequest.Header.Set("anthropic-version", AnthropicVersion)
	if client.apiKey != "" {
		if client.authHeader == AuthAPIKey {
			httpRequest.Header.Set("x-api-key", client.apiKey)
		} else {
			httpRequest.Header.Set("authorization", "Bearer "+client.apiKey)
		}
	}
	response, err := client.http.Do(httpRequest)
	if err != nil {
		if ctx.Err() != nil {
			return nil, wrapError(CodeAborted, ctx.Err(), "gateway: request aborted")
		}
		return nil, wrapError(CodeTransport, err, "gateway: transport failed: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		snippet, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return nil, newError(CodeHTTPError, "gateway: provider returned HTTP %d: %s",
			response.StatusCode, strings.TrimSpace(string(snippet)))
	}
	stream := newTranslator(request.Model)
	emit := onChunk
	if emit == nil {
		emit = func(StreamChunk) error { return nil }
	}
	err = readSSE(ctx, response.Body, func(event serverEvent) error {
		return stream.handle(event.Data, emit)
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, wrapError(CodeAborted, ctx.Err(), "gateway: request aborted")
		}
		if gatewayError, ok := err.(*Error); ok {
			return nil, gatewayError
		}
		return nil, wrapError(CodeTransport, err, "gateway: read stream: %v", err)
	}
	if !stream.stopped {
		return nil, newError(CodeStreamClosed, "gateway: DeepSeek Messages stream ended before message_stop")
	}
	return stream.result(), nil
}
