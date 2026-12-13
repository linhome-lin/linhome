package local

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// PIDRecord is the durable ownership record of one started sidecar. Every field
// the stop path re-validates (pid, start time, command line, model path, port)
// is recorded before the launcher returns success.
type PIDRecord struct {
	SchemaVersion      int      `json:"schemaVersion"`
	PID                int      `json:"pid"`
	Port               int      `json:"port"`
	BaseURL            string   `json:"baseUrl"`
	Host               string   `json:"host"`
	Alias              string   `json:"alias"`
	ModelPath          string   `json:"modelPath"`
	ModelBytes         int64    `json:"modelBytes"`
	ModelSHA256        string   `json:"modelSha256"`
	ModelStatus        string   `json:"modelStatus,omitempty"`
	ModelPreset        string   `json:"modelPreset,omitempty"`
	CtxSize            int      `json:"ctxSize"`
	Threads            int      `json:"threads"`
	GPULayers          int      `json:"gpuLayers"`
	RuntimeTag         string   `json:"runtimeTag"`
	RuntimeVariant     string   `json:"runtimeVariant,omitempty"`
	ServerExe          string   `json:"serverExe"`
	Argv               []string `json:"argv"`
	StartedAtUTC       string   `json:"startedAtUtc"`
	RecordCreatedAtUTC string   `json:"recordCreatedAtUtc"`
	StdoutLog          string   `json:"stdoutLog"`
	StderrLog          string   `json:"stderrLog"`
	RecordPath         string   `json:"recordPath,omitempty"`
}

// WritePIDRecord writes the timestamped record and updates latest.json. The
// record path is returned and stored on the record.
func WritePIDRecord(cache *Cache, record PIDRecord) (string, error) {
	if cache == nil {
		return "", fmt.Errorf("local: a cache root is required to record the PID")
	}
	if err := cache.EnsureDirectories(); err != nil {
		return "", err
	}
	if record.SchemaVersion == 0 {
		record.SchemaVersion = SchemaVersion
	}
	if record.RecordCreatedAtUTC == "" {
		record.RecordCreatedAtUTC = time.Now().UTC().Format(time.RFC3339Nano)
	}
	stamp := time.Now().UTC().Format("20060102-150405")
	path := filepath.Join(cache.RunRoot(), fmt.Sprintf("local-runtime-%s-pid%d.json", stamp, record.PID))
	record.RecordPath = path
	if err := writeJSONFile(path, record); err != nil {
		return "", err
	}
	if err := writeJSONFile(cache.LatestRecordPath(), record); err != nil {
		return "", err
	}
	return path, nil
}

// ReadPIDRecord reads one record file (also setting RecordPath).
func ReadPIDRecord(path string) (*PIDRecord, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("local: read PID record %s: %w", path, err)
	}
	var record PIDRecord
	if err := json.Unmarshal(contents, &record); err != nil {
		return nil, fmt.Errorf("local: parse PID record %s: %w", path, err)
	}
	safe, err := SafePath(path, "PID record")
	if err == nil {
		record.RecordPath = safe
	}
	return &record, nil
}

// ReadLatestRecord reads <run>/latest.json.
func ReadLatestRecord(cache *Cache) (*PIDRecord, error) {
	return ReadPIDRecord(cache.LatestRecordPath())
}

// RemoveLatestRecord removes latest.json when it still names pid.
func RemoveLatestRecord(cache *Cache, pid int) {
	latest, err := ReadPIDRecord(cache.LatestRecordPath())
	if err != nil || latest == nil || latest.PID != pid {
		return
	}
	_ = os.Remove(cache.LatestRecordPath())
}

// ListRecords returns every timestamped PID record, newest first.
func ListRecords(cache *Cache) ([]PIDRecord, error) {
	entries, err := os.ReadDir(cache.RunRoot())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("local: list PID records: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "local-runtime-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		names = append(names, name)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	records := make([]PIDRecord, 0, len(names))
	for _, name := range names {
		record, err := ReadPIDRecord(filepath.Join(cache.RunRoot(), name))
		if err != nil || record == nil {
			continue
		}
		records = append(records, *record)
	}
	return records, nil
}

// FindRecordForBaseURL returns the newest record whose base URL matches, so
// `lin chat --provider local` can report the model digest and runtime tag that
// produced a turn. A missing cache or record is not an error.
func FindRecordForBaseURL(cache *Cache, baseURL string) *PIDRecord {
	if cache == nil || strings.TrimSpace(baseURL) == "" {
		return nil
	}
	needle := strings.ToLower(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	records, err := ListRecords(cache)
	if err != nil {
		return nil
	}
	for index := range records {
		record := &records[index]
		if strings.ToLower(strings.TrimRight(record.BaseURL, "/")) == needle {
			return record
		}
	}
	return nil
}

// FindLatestLiveRecord returns the newest record whose process is still alive
// (best effort; used by status).
func FindLatestLiveRecord(cache *Cache, inspector ProcessInspector) *PIDRecord {
	if inspector == nil {
		inspector = OSInspector{}
	}
	records, err := ListRecords(cache)
	if err != nil {
		return nil
	}
	for index := range records {
		record := &records[index]
		if _, err := inspector.Inspect(record.PID); err == nil {
			return record
		}
	}
	return nil
}
