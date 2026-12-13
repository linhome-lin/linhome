package local

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// TurnEntry is one local model call's latency/cost record. Local inference has
// no per-token price, so costUsd is always 0 and the useful numbers are tokens,
// wall time, TTFT, and server/client tokens per second. The JSONL log lives at
// <cache>/logs/local-turns.jsonl so a local route that is slower than the remote
// one is visible in the journal, not discovered later.
type TurnEntry struct {
	SchemaVersion   int     `json:"schemaVersion"`
	AtUTC           string  `json:"at"`
	SessionID       string  `json:"sessionId"`
	Turn            int     `json:"turn"`
	Step            int     `json:"step"`
	Route           string  `json:"route"`
	Model           string  `json:"model"`
	ModelSHA256     string  `json:"modelSha256,omitempty"`
	RuntimeTag      string  `json:"runtimeTag,omitempty"`
	BaseURL         string  `json:"baseUrl"`
	InputTokens     int     `json:"inputTokens"`
	OutputTokens    int     `json:"outputTokens"`
	PromptTokens    int     `json:"promptTokens"`
	CacheReadTokens int     `json:"cacheReadTokens,omitempty"`
	WallMillis      int64   `json:"wallMs"`
	TTFTMillis      int64   `json:"ttftMs"`
	DecodeTPS       float64 `json:"decodeTokensPerSecond,omitempty"`
	PrefillTPS      float64 `json:"prefillTokensPerSecond,omitempty"`
	CostUSD         float64 `json:"costUsd"`
}

// TurnRecorder receives one telemetry entry per local model call. A recorder
// error is reported to the session sink and never fails the turn: telemetry is
// an observation, not a correctness dependency.
type TurnRecorder interface {
	Record(TurnEntry) error
}

// TurnLog appends telemetry entries to <cache>/logs/local-turns.jsonl.
type TurnLog struct {
	mu   sync.Mutex
	path string
}

// OpenTurnLog validates the cache and returns the JSONL log writer. The file is
// created on first record, not here (a local route with no calls writes
// nothing).
func OpenTurnLog(cache *Cache) (*TurnLog, error) {
	if cache == nil {
		return nil, fmt.Errorf("local: a cache root is required for the local turn log")
	}
	safe, err := SafePath(cache.TurnLogPath(), "local turn log")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(safe), 0o755); err != nil {
		return nil, fmt.Errorf("local: create local turn log directory: %w", err)
	}
	return &TurnLog{path: safe}, nil
}

// Path is the telemetry log path.
func (log *TurnLog) Path() string { return log.path }

// Record appends one JSON line and fsyncs it so a crash still leaves the
// completed call's numbers behind.
func (log *TurnLog) Record(entry TurnEntry) error {
	log.mu.Lock()
	defer log.mu.Unlock()
	if entry.SchemaVersion == 0 {
		entry.SchemaVersion = SchemaVersion
	}
	if strings.TrimSpace(entry.AtUTC) == "" {
		entry.AtUTC = time.Now().UTC().Format(time.RFC3339Nano)
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("local: encode turn telemetry: %w", err)
	}
	file, err := os.OpenFile(log.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("local: open local turn log: %w", err)
	}
	defer file.Close()
	if _, err := file.Write(append(encoded, '\n')); err != nil {
		return fmt.Errorf("local: append local turn log: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("local: sync local turn log: %w", err)
	}
	return nil
}

// Provenance is the local runtime instance a base URL points at: the journal
// route name plus the weight and runtime identities that produced the text. It
// is read from the newest PID record matching the URL; the gateway's `model`
// string is cosmetic on the local route and must not be trusted as provenance.
type Provenance struct {
	Route          string
	ModelPath      string
	ModelSHA256    string
	ModelPreset    string
	RuntimeTag     string
	RuntimeVariant string
	CtxSize        int
	PID            int
	Port           int
	BaseURL        string
	RecordPath     string
}

// LookupProvenance finds the newest PID record for baseURL. A missing cache or
// record is not an error: the route then records the model id without a pinned
// digest, which is honest about what is known.
func LookupProvenance(cache *Cache, baseURL string) *Provenance {
	record := FindRecordForBaseURL(cache, baseURL)
	if record == nil {
		return nil
	}
	return &Provenance{
		Route:          LocalRouteName,
		ModelPath:      record.ModelPath,
		ModelSHA256:    record.ModelSHA256,
		ModelPreset:    record.ModelPreset,
		RuntimeTag:     record.RuntimeTag,
		RuntimeVariant: record.RuntimeVariant,
		CtxSize:        record.CtxSize,
		PID:            record.PID,
		Port:           record.Port,
		BaseURL:        record.BaseURL,
		RecordPath:     record.RecordPath,
	}
}

// LocalRouteName is the durable model route name a local turn records in the
// journal. It names the runtime family, not the model: the weights are
// identified by ModelSHA256 in the telemetry and PID record.
const LocalRouteName = "local-llama-cpp"
