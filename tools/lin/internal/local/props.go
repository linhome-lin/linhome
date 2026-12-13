package local

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// Runtime property and tokenizer probes for the local route.
//
// A llama-server launched by `lin local start` knows its own context size: the
// launcher passes `-c <ctx>` and records it in the PID record, and the running
// process reports it on GET /props. The M8 soak found that `lin` sent a
// 72,471-token prompt to an 8,192-token server because nothing asked the server
// what its window was (docs/M8-SOAK.md §5, failure 2). These probes close that
// gap: /props gives the authoritative window, and POST /tokenize gives an exact
// token count when the pinned build exposes it.

// PropsResult is one GET /props snapshot of the running sidecar.
type PropsResult struct {
	BaseURL     string `json:"baseUrl"`
	ContextSize int    `json:"contextSize"`
	ModelAlias  string `json:"modelAlias,omitempty"`
	ModelPath   string `json:"modelPath,omitempty"`
	Slots       int    `json:"slots,omitempty"`
}

// ProbeProps reads the running llama-server's own runtime properties. Context
// size is read from the shapes llama.cpp has used: the current
// `default_generation_settings.n_ctx`, a top-level `n_ctx`, or a nested
// `default_generation_settings.params.n_ctx`. A server that reports no context
// is not treated as window 0: the caller falls back to the PID record.
func ProbeProps(ctx context.Context, client *http.Client, baseURL string) (PropsResult, error) {
	normalized, err := ValidateLoopbackURL(baseURL)
	if err != nil {
		return PropsResult{}, err
	}
	if client == nil {
		client = probeClient()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, normalized+"/props", nil)
	if err != nil {
		return PropsResult{}, journal.Usagef("local: build props request: %v", err)
	}
	request.Header.Set("user-agent", UserAgent)
	response, err := client.Do(request)
	if err != nil {
		return PropsResult{BaseURL: normalized}, fmt.Errorf("local: props probe %s: %w", normalized+"/props", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode != http.StatusOK {
		return PropsResult{BaseURL: normalized}, journal.Dataf("local: %s/props returned HTTP %d", normalized, response.StatusCode)
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return PropsResult{BaseURL: normalized}, journal.Dataf("local: %s/props returned malformed JSON: %v", normalized, err)
	}
	result := PropsResult{
		BaseURL:     normalized,
		ContextSize: contextSizeFromProps(payload),
		ModelAlias:  stringField(payload, "model_alias"),
		ModelPath:   stringField(payload, "model_path"),
		Slots:       int(numberField(payload, "total_slots")),
	}
	return result, nil
}

// contextSizeFromProps finds the context window in a /props payload.
func contextSizeFromProps(payload map[string]any) int {
	if settings, ok := payload["default_generation_settings"].(map[string]any); ok {
		if value := numberField(settings, "n_ctx", "n_ctx_train", "context_length"); value > 0 {
			return int(value)
		}
		if params, ok := settings["params"].(map[string]any); ok {
			if value := numberField(params, "n_ctx", "n_ctx_train", "context_length"); value > 0 {
				return int(value)
			}
		}
	}
	if value := numberField(payload, "n_ctx", "n_ctx_train", "context_length"); value > 0 {
		return int(value)
	}
	return 0
}

// numberField returns the first numeric field present under any of the names.
func numberField(payload map[string]any, names ...string) float64 {
	for _, name := range names {
		raw, ok := payload[name]
		if !ok {
			continue
		}
		switch value := raw.(type) {
		case float64:
			return value
		case json.Number:
			if parsed, err := value.Float64(); err == nil {
				return parsed
			}
		}
	}
	return 0
}

// stringField returns one optional string property.
func stringField(payload map[string]any, name string) string {
	value, _ := payload[name].(string)
	return strings.TrimSpace(value)
}

// CountTokens asks the running llama-server tokenizer for the exact number of
// tokens its vocabulary assigns to content. available is false when the pinned
// runtime does not expose POST /tokenize (a 404 or 405), which is not an error:
// the caller then uses the conservative heuristic. A non-empty error is a
// transport/parse failure the caller also treats as unavailable.
func CountTokens(ctx context.Context, client *http.Client, baseURL, content string) (count int, available bool, err error) {
	normalized, err := ValidateLoopbackURL(baseURL)
	if err != nil {
		return 0, false, err
	}
	if client == nil {
		client = &http.Client{}
	}
	encoded, err := json.Marshal(map[string]any{"content": content, "add_special": false})
	if err != nil {
		return 0, false, fmt.Errorf("local: encode tokenize request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, normalized+"/tokenize", bytes.NewReader(encoded))
	if err != nil {
		return 0, false, journal.Usagef("local: build tokenize request: %v", err)
	}
	request.Header.Set("content-type", "application/json")
	request.Header.Set("user-agent", UserAgent)
	response, err := client.Do(request)
	if err != nil {
		return 0, false, fmt.Errorf("local: tokenize request %s: %w", normalized+"/tokenize", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed {
		return 0, false, nil
	}
	if response.StatusCode != http.StatusOK {
		return 0, false, journal.Dataf("local: %s/tokenize returned HTTP %d: %s", normalized, response.StatusCode, truncate(string(body), 200))
	}
	var payload struct {
		Tokens []any `json:"tokens"`
		Count  *int  `json:"count"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return 0, false, journal.Dataf("local: %s/tokenize returned malformed JSON: %v", normalized, err)
	}
	if payload.Count != nil {
		return *payload.Count, true, nil
	}
	return len(payload.Tokens), true, nil
}
