package journal

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// TornTail records a torn final frame that was excluded from an archive.
type TornTail struct {
	Offset int64 `json:"offset"`
	Bytes  int64 `json:"bytes"`
}

// ToolVersion is the producing tool's version. Archives written by
// segment-journal.ps1 record it as the number 1; lin records a version string.
// The type accepts both so the two tools can verify each other's archives.
type ToolVersion string

// UnmarshalJSON accepts either a JSON string or a JSON number.
func (version *ToolVersion) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		*version = ToolVersion(text)
		return nil
	}
	var number json.Number
	if err := json.Unmarshal(data, &number); err != nil {
		return fmt.Errorf("tool.version is neither a string nor a number: %w", err)
	}
	*version = ToolVersion(number.String())
	return nil
}

// ToolInfo identifies the producing tool in a manifest.
type ToolInfo struct {
	Name    string      `json:"name"`
	Version ToolVersion `json:"version"`
}

// SessionInfo is the header metadata recorded in source.session. It mirrors
// Get-ManifestSession in segment-journal.ps1, which does not record the
// envelope's `type: "session"` discriminator.
type SessionInfo struct {
	ID              string  `json:"id"`
	Version         int64   `json:"version"`
	CreatedAt       int64   `json:"createdAt"`
	IsSeeded        *bool   `json:"isSeeded"`
	DelegationDepth *int64  `json:"delegationDepth"`
	Cwd             *string `json:"cwd"`
	ParentSession   *string `json:"parentSession"`
	Origin          *string `json:"origin"`
	AgentPreset     *string `json:"agentPreset"`
}

// SourceRecord is the source artifact identity recorded in a manifest.
type SourceRecord struct {
	Path             string      `json:"path"`
	Encoding         string      `json:"encoding"`
	Bytes            int64       `json:"bytes"`
	Sha256           string      `json:"sha256"`
	CompleteBytes    int64       `json:"completeBytes"`
	CompleteSha256   string      `json:"completeSha256"`
	HeaderLineSha256 string      `json:"headerLineSha256"`
	ArchivedCopy     *string     `json:"archivedCopy"`
	TornTail         *TornTail   `json:"tornTail"`
	Session          SessionInfo `json:"session"`
}

// StitchRecord is the byte-identical stitch contract of a manifest.
type StitchRecord struct {
	Mode                string `json:"mode"`
	Bytes               int64  `json:"bytes"`
	Sha256              string `json:"sha256"`
	EventCount          int64  `json:"eventCount"`
	FirstSeq            *int64 `json:"firstSeq"`
	LastSeq             *int64 `json:"lastSeq"`
	EventSequenceSha256 string `json:"eventSequenceSha256"`
}

// SegmentEntry is one physical volume in a manifest.
type SegmentEntry struct {
	Index          int    `json:"index"`
	File           string `json:"file"`
	Kind           string `json:"kind"`
	SourceOffset   int64  `json:"sourceOffset"`
	Bytes          int64  `json:"bytes"`
	Sha256         string `json:"sha256"`
	EventCount     int64  `json:"eventCount"`
	FirstSeq       *int64 `json:"firstSeq"`
	LastSeq        *int64 `json:"lastSeq"`
	FirstEventTime *int64 `json:"firstEventTime"`
	LastEventTime  *int64 `json:"lastEventTime"`
	FrameCount     *int64 `json:"frameCount,omitempty"`
	LineCount      *int64 `json:"lineCount,omitempty"`
}

// Manifest is the table of contents of a dsh-journal-segments archive. It is
// schema-compatible with the manifest written by tools/journal/segment-journal.ps1
// (format dsh-journal-segments, version 1).
type Manifest struct {
	Format        string         `json:"format"`
	FormatVersion int            `json:"formatVersion"`
	CreatedAt     string         `json:"createdAt"`
	Tool          ToolInfo       `json:"tool"`
	Source        SourceRecord   `json:"source"`
	Stitch        StitchRecord   `json:"stitch"`
	Segments      []SegmentEntry `json:"segments"`
}

// WriteManifest publishes manifest.json + manifest.sha256 in dir. The hash file
// is written before the manifest is renamed into place, so the recorded digest
// always belongs to the manifest bytes on disk.
func WriteManifest(dir string, manifest *Manifest) (string, error) {
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", err
	}
	encoded = append(encoded, '\n')
	manifestPath := filepath.Join(dir, "manifest.json")
	hashPath := filepath.Join(dir, "manifest.sha256")
	hash := sha256Hex(encoded)
	temporaryPath := manifestPath + ".tmp"
	if err := writeFileDurable(temporaryPath, encoded, 0o644); err != nil {
		return "", err
	}
	if err := writeFileDurable(hashPath, []byte(hash+"\n"), 0o644); err != nil {
		os.Remove(temporaryPath)
		return "", err
	}
	if err := os.Rename(temporaryPath, manifestPath); err != nil {
		os.Remove(temporaryPath)
		return "", err
	}
	return hash, nil
}

// readManifest reads and integrity-checks an archive manifest.
func readManifest(dir string) (*Manifest, string, error) {
	manifestPath := filepath.Join(dir, "manifest.json")
	hashPath := filepath.Join(dir, "manifest.sha256")
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", dataf("archive has no manifest.json: %s", dir)
		}
		return nil, "", err
	}
	hashBytes, err := os.ReadFile(hashPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", dataf("archive has no manifest.sha256: %s", dir)
		}
		return nil, "", err
	}
	actual := sha256Hex(manifestBytes)
	expected := strings.ToLower(strings.TrimSpace(string(hashBytes)))
	if actual != expected {
		return nil, "", dataf("manifest integrity check failed: manifest.json sha256 is %s but manifest.sha256 records %s", actual, expected)
	}
	var manifest Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return nil, "", dataf("manifest.json is not valid JSON: %v", err)
	}
	return &manifest, actual, nil
}
