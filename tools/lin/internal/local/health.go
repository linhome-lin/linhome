package local

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// HealthResult is one /health probe.
type HealthResult struct {
	BaseURL    string        `json:"baseUrl"`
	HTTPStatus int           `json:"httpStatus"`
	Status     string        `json:"status"`
	Latency    time.Duration `json:"-"`
	LatencyMS  int64         `json:"latencyMs"`
}

// probeClient is the short-timeout client the supervisor uses for health polls.
func probeClient() *http.Client {
	return &http.Client{Timeout: 5 * time.Second}
}

// ProbeHealth polls GET <base>/health once and returns a health failure when the
// endpoint is not HTTP 200 with {"status":"ok"}. The base URL must be loopback.
func ProbeHealth(ctx context.Context, client *http.Client, baseURL string) (HealthResult, error) {
	normalized, err := ValidateLoopbackURL(baseURL)
	if err != nil {
		return HealthResult{}, err
	}
	if client == nil {
		client = probeClient()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, normalized+"/health", nil)
	if err != nil {
		return HealthResult{}, journal.Usagef("local: build health request: %v", err)
	}
	request.Header.Set("user-agent", UserAgent)
	started := time.Now()
	response, err := client.Do(request)
	latency := time.Since(started)
	if err != nil {
		return HealthResult{BaseURL: normalized}, fmt.Errorf("local: health probe %s: %w", normalized+"/health", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
	result := HealthResult{
		BaseURL:    normalized,
		HTTPStatus: response.StatusCode,
		Status:     strings.TrimSpace(string(body)),
		Latency:    latency,
		LatencyMS:  latency.Milliseconds(),
	}
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("local: %s/health returned HTTP %d", normalized, response.StatusCode)
	}
	var payload struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return result, journal.Dataf("local: %s/health returned non-JSON body %q", normalized, truncate(string(body), 200))
	}
	result.Status = payload.Status
	if !strings.EqualFold(payload.Status, "ok") {
		return result, fmt.Errorf("local: %s/health reported status %q", normalized, payload.Status)
	}
	return result, nil
}

// ProbeModels lists GET <base>/v1/models ids.
func ProbeModels(ctx context.Context, client *http.Client, baseURL string) ([]string, error) {
	normalized, err := ValidateLoopbackURL(baseURL)
	if err != nil {
		return nil, err
	}
	if client == nil {
		client = probeClient()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, normalized+"/v1/models", nil)
	if err != nil {
		return nil, journal.Usagef("local: build models request: %v", err)
	}
	request.Header.Set("user-agent", UserAgent)
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("local: /v1/models probe: %w", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode != http.StatusOK {
		return nil, journal.Dataf("local: %s/v1/models returned HTTP %d: %s", normalized, response.StatusCode, truncate(string(body), 200))
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, journal.Dataf("local: %s/v1/models returned malformed JSON: %v", normalized, err)
	}
	ids := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		ids = append(ids, item.ID)
	}
	return ids, nil
}

// MessageProbe is the result of the explicit `lin local test --prompt` call.
type MessageProbe struct {
	BaseURL       string        `json:"baseUrl"`
	Model         string        `json:"model"`
	Text          string        `json:"text"`
	InputTokens   int           `json:"inputTokens"`
	OutputTokens  int           `json:"outputTokens"`
	Elapsed       time.Duration `json:"-"`
	ElapsedMillis int64         `json:"elapsedMs"`
	TTFTMillis    int64         `json:"ttftMs,omitempty"`
}

// ProbeMessage posts one explicit non-streaming Messages request to a running
// local endpoint. It is only called for `lin local test --prompt`: the default
// test never prompts the model.
func ProbeMessage(ctx context.Context, client *http.Client, baseURL, model, prompt string, maxTokens int) (MessageProbe, error) {
	normalized, err := ValidateLoopbackURL(baseURL)
	if err != nil {
		return MessageProbe{}, err
	}
	if strings.TrimSpace(model) == "" {
		model = DefaultAlias
	}
	if maxTokens <= 0 {
		maxTokens = 32
	}
	body := map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"stream":     false,
		"messages": []map[string]any{
			{"role": "user", "content": prompt},
		},
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return MessageProbe{}, fmt.Errorf("local: encode prompt: %w", err)
	}
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, normalized+"/v1/messages", bytes.NewReader(encoded))
	if err != nil {
		return MessageProbe{}, journal.Usagef("local: build prompt request: %v", err)
	}
	request.Header.Set("content-type", "application/json")
	request.Header.Set("anthropic-version", "2023-06-01")
	request.Header.Set("user-agent", UserAgent)
	started := time.Now()
	response, err := client.Do(request)
	if err != nil {
		return MessageProbe{}, fmt.Errorf("local: prompt request to %s: %w", normalized, err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	elapsed := time.Since(started)
	probe := MessageProbe{BaseURL: normalized, Model: model, Elapsed: elapsed, ElapsedMillis: elapsed.Milliseconds()}
	if response.StatusCode != http.StatusOK {
		return probe, journal.Dataf("local: %s/v1/messages returned HTTP %d: %s", normalized, response.StatusCode, truncate(string(raw), 300))
	}
	var payload struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return probe, journal.Dataf("local: %s/v1/messages returned malformed JSON: %v", normalized, err)
	}
	for _, block := range payload.Content {
		if block.Type == "text" {
			probe.Text += block.Text
		}
	}
	probe.InputTokens = payload.Usage.InputTokens
	probe.OutputTokens = payload.Usage.OutputTokens
	return probe, nil
}

// truncate shortens a diagnostic string.
func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}
