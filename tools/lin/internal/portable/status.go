package portable

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// StatusOptions configures `lin home status`.
type StatusOptions struct {
	Home            string
	MemoryDB        string
	AdapterStore    string
	AllowLiveSource bool
	Now             func() time.Time
}

// Status reports a read-only inventory of one home: line identity, anchors,
// journals, memory, board, adapters, books and any import receipt. It is the
// "what is in this home" companion to export/continuity and never writes.
func Status(opts StatusOptions) (*StatusReport, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	home, liveFence, err := resolvePath(opts.Home, "home", opts.AllowLiveSource)
	if err != nil {
		return nil, err
	}
	if err := requireRealDir(home, "home"); err != nil {
		return nil, err
	}
	memoryDB := ""
	if strings.TrimSpace(opts.MemoryDB) != "" {
		memoryDB, _, err = resolvePath(opts.MemoryDB, "memory database", opts.AllowLiveSource)
		if err != nil {
			return nil, err
		}
	}
	adapterStore := ""
	if strings.TrimSpace(opts.AdapterStore) != "" {
		adapterStore, _, err = resolvePath(opts.AdapterStore, "adapter store", opts.AllowLiveSource)
		if err != nil {
			return nil, err
		}
		if err := requireRealDir(adapterStore, "adapter store"); err != nil {
			return nil, err
		}
	}
	scan, err := scanHome(ScanOptions{
		Home:         home,
		MemoryDB:     memoryDB,
		AdapterStore: adapterStore,
		Now:          now,
	})
	if err != nil {
		return nil, err
	}
	state := scan.State
	warnings := append([]string(nil), scan.Warnings...)
	if liveFence != "" {
		warnings = append(warnings, "live source: scanned read-only; nothing was written")
	}
	report := &StatusReport{
		SchemaVersion:  SchemaVersion,
		Kind:           Kind,
		Tool:           Tool,
		ToolVersion:    ToolVersion,
		Action:         "status",
		Home:           home,
		ReadOnlySource: liveFence != "",
		LiveFence:      liveFence,
		Line:           state.Line,
		Anchors:        state.Anchors,
		Journal:        state.Journal,
		Memory:         state.Memory,
		Board:          state.Board,
		Adapters:       state.Adapters,
		Books:          state.Books,
		IdentityKeys:   append([]string(nil), state.Anchors.IdentityKeys...),
		Exportable:     state.Anchors.Agents != nil && state.Line.ID != "",
		Warnings:       warnings,
		CheckedAt:      nowUTC(now),
	}
	if record, recordErr := readImportRecord(home); recordErr != nil {
		report.Warnings = append(report.Warnings, "import record is present but unreadable: "+recordErr.Error())
	} else if record != nil {
		report.ImportRecord = record
	}
	if !report.Exportable {
		report.Warnings = append(report.Warnings, "not exportable: a portable Linhome home needs AGENTS.md and a line identity")
	}
	return report, nil
}

// readImportRecord reads <home>/.linhome-import.json when present. A symlink or
// non-regular file is reported as an error; an absent file returns (nil, nil).
func readImportRecord(home string) (*ImportRecord, error) {
	path := filepath.Join(home, ImportRecordFileName)
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a symlink", ImportRecordFileName)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", ImportRecordFileName)
	}
	if info.Size() > MaxFileBytes {
		return nil, fmt.Errorf("%s is over %d bytes", ImportRecordFileName, MaxFileBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var record ImportRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, err
	}
	if record.SchemaVersion != 1 || record.Kind != ImportRecordKind {
		return nil, fmt.Errorf("unsupported import record schema=%d kind=%q", record.SchemaVersion, record.Kind)
	}
	return &record, nil
}
