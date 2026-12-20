package portable

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// ScannedFile is one allowlisted home file collected (or unit-inspected) for a
// bundle. Path is home/bundle-relative and uses forward slashes.
type ScannedFile struct {
	Path   string
	Kind   string
	Bytes  int64
	Sha256 string
	Data   []byte
}

// ScanOptions configures one read-only scan of a home. Paths are expected to be
// resolved and fenced by the caller; scan itself never writes to the home.
type ScanOptions struct {
	Home                   string
	MemoryDB               string
	AdapterStore           string
	IncludeWeightsMetadata bool
	Now                    func() time.Time
}

// HomeScan is the result of scanning one home: its state summary plus every
// allowlisted file read.
type HomeScan struct {
	Home             string
	State            HomeState
	Files            []ScannedFile
	ExcludedDetected []string
	Warnings         []string
}

// scanHome performs the read-only home scan shared by export, status and
// continuity. It reads journals, anchors, board state, a consistent memory
// snapshot, adapter evidence and the optional book list; everything else is
// left untouched.
func scanHome(opts ScanOptions) (*HomeScan, error) {
	homeAbs := filepath.Clean(opts.Home)
	if err := requireRealDir(homeAbs, "home"); err != nil {
		return nil, err
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	scan := &HomeScan{Home: homeAbs}
	files := make([]ScannedFile, 0, 32)
	addFile := func(relative, kind string, data []byte) error {
		if !safeRelativePath(relative) {
			return journal.Dataf("portable: refusing unsafe file path %q", relative)
		}
		for _, existing := range files {
			if existing.Path == relative {
				return journal.Dataf("portable: duplicate collected file %q", relative)
			}
		}
		files = append(files, ScannedFile{
			Path:   relative,
			Kind:   kind,
			Bytes:  int64(len(data)),
			Sha256: sha256Hex(data),
			Data:   data,
		})
		return nil
	}
	detected := map[string]bool{}
	addDetected := func(category string) { detected[category] = true }

	// 0. Detect deliberately excluded top-level content (category evidence only;
	// names are not carried into the manifest).
	entries, err := os.ReadDir(homeAbs)
	if err != nil {
		return nil, fmt.Errorf("portable: read home %s: %w", homeAbs, err)
	}
	for _, entry := range entries {
		name := strings.ToLower(entry.Name())
		switch name {
		case "profiles":
			addDetected("dsh-profiles-plugins")
		case "snapshots":
			addDetected("recovery-snapshots")
		case "workspace":
			addDetected("workspace-project-files")
		case "attachments":
			addDetected("attachments-and-image-cache")
		case "storages":
			addDetected("schedule-and-workspace-registries")
		case "session_projcache":
			addDetected("dsh-session-projection-caches")
		}
		if strings.Contains(name, "medical") {
			addDetected("medical")
		}
		for _, finding := range nameFindings(entry.Name()) {
			switch finding.Rule {
			case "credentials-file", "secret-file", "token-file", "private-key-file", "dpapi-file", "password-file":
				addDetected("credentials-secrets-tokens-dpapi")
			case "medical-file":
				addDetected("medical")
			}
		}
	}

	// 1. Anchors (AGENTS.md and optional LIN-ANCHORS*/PLAN.md/README.md).
	anchors := Anchors{IdentityKeys: []string{}}
	readAnchor := func(name string) ([]byte, error) {
		path := filepath.Join(homeAbs, name)
		info, statErr := os.Lstat(path)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				return nil, nil
			}
			return nil, fmt.Errorf("portable: stat %s: %w", path, statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, journal.Refusalf("portable: refusing symlinked anchor %s", path)
		}
		if !info.Mode().IsRegular() {
			return nil, journal.Dataf("portable: anchor %s is not a regular file", path)
		}
		if info.Size() > MaxFileBytes {
			return nil, journal.Dataf("portable: anchor %s is %d bytes, over the %d-byte per-file limit", path, info.Size(), MaxFileBytes)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, fmt.Errorf("portable: read anchor %s: %w", path, readErr)
		}
		return data, nil
	}
	if data, err := readAnchor("AGENTS.md"); err != nil {
		return nil, err
	} else if data != nil {
		if err := addFile("AGENTS.md", KindAnchor, data); err != nil {
			return nil, err
		}
		anchors.Agents = &AnchorFile{Path: "AGENTS.md", Bytes: int64(len(data)), Sha256: sha256Hex(data)}
		anchors.IdentityKeys = append(anchors.IdentityKeys, "AGENTS.md")
	}
	for _, name := range []string{"LIN-ANCHORS.md", "LIN-ANCHORS.json", "LIN-ANCHORS.txt"} {
		data, err := readAnchor(name)
		if err != nil {
			return nil, err
		}
		if data == nil {
			continue
		}
		if err := addFile(name, KindAnchor, data); err != nil {
			return nil, err
		}
		anchors.LinAnchors = append(anchors.LinAnchors, AnchorFile{Path: name, Bytes: int64(len(data)), Sha256: sha256Hex(data)})
		anchors.IdentityKeys = append(anchors.IdentityKeys, name)
	}
	for _, item := range []struct {
		name   string
		target **AnchorFile
	}{{"PLAN.md", &anchors.Plan}, {"README.md", &anchors.Readme}} {
		data, err := readAnchor(item.name)
		if err != nil {
			return nil, err
		}
		if data == nil {
			continue
		}
		if err := addFile(item.name, KindAnchor, data); err != nil {
			return nil, err
		}
		*item.target = &AnchorFile{Path: item.name, Bytes: int64(len(data)), Sha256: sha256Hex(data)}
		anchors.IdentityKeys = append(anchors.IdentityKeys, item.name)
	}
	if anchors.Agents != nil {
		anchors.DerivedLineID = deriveLineID(anchors.Agents.Sha256, anchors.LinAnchors)
		anchors.DerivedAnchorSet = sha256Hex([]byte(anchorMaterial(anchors.Agents.Sha256, anchors.LinAnchors)))
	}

	// 2. Board state (M19/M20/M22).
	var board *BoardSummary
	boardPath := filepath.Join(homeAbs, "board-state.json")
	boardInfo, statErr := os.Lstat(boardPath)
	if statErr == nil {
		if boardInfo.Mode()&os.ModeSymlink != 0 {
			return nil, journal.Refusalf("portable: refusing symlinked board state %s", boardPath)
		}
		if !boardInfo.Mode().IsRegular() {
			return nil, journal.Dataf("portable: board state %s is not a regular file", boardPath)
		}
		if boardInfo.Size() > MaxFileBytes {
			return nil, journal.Dataf("portable: board state %s is %d bytes, over the %d-byte per-file limit", boardPath, boardInfo.Size(), MaxFileBytes)
		}
		data, readErr := os.ReadFile(boardPath)
		if readErr != nil {
			return nil, fmt.Errorf("portable: read board state %s: %w", boardPath, readErr)
		}
		summary, summaryErr := summarizeBoard("board-state.json", data)
		if summaryErr != nil {
			return nil, journal.Dataf("portable: board-state.json is invalid: %v", summaryErr)
		}
		board = summary
		if err := addFile("board-state.json", KindBoard, data); err != nil {
			return nil, err
		}
		if board.SelfPresent {
			anchors.BoardSelf = true
			anchors.BoardSelfSha256 = board.SelfSha256
			anchors.IdentityKeys = append(anchors.IdentityKeys, "board.self")
		}
	} else if !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("portable: stat board state %s: %w", boardPath, statErr)
	}

	// 3. Journals under sessions/.
	journalSummary, journalFiles, journalExcluded, err := scanJournals(homeAbs)
	if err != nil {
		return nil, err
	}
	for category := range journalExcluded {
		addDetected(category)
	}
	for _, file := range journalFiles {
		files = append(files, file)
	}

	// 4. Living memory (consistent snapshot; raw side files stay on the host).
	var memory *MemorySummary
	memoryPath, memoryKind, err := resolveMemorySource(homeAbs, opts.MemoryDB)
	if err != nil {
		return nil, err
	}
	if memoryPath != "" {
		snapshot, snapErr := snapshotMemoryStore(memoryPath, memoryKind, now)
		if snapErr != nil {
			return nil, snapErr
		}
		memory = snapshot.Summary
		if err := addFile("memory.sqlite3", KindMemory, snapshot.Data); err != nil {
			return nil, err
		}
	}

	// 5. Adapter bank registry/pins/evidence (no weight bytes).
	var adapters *AdaptersSummary
	adapterStore, adapterKind, err := resolveAdapterStore(homeAbs, opts.AdapterStore)
	if err != nil {
		return nil, err
	}
	if adapterStore != "" {
		adapterScan, scanErr := scanAdapterStore(adapterStore, adapterKind, opts.IncludeWeightsMetadata, now)
		if scanErr != nil {
			return nil, scanErr
		}
		adapters = adapterScan.Summary
		for _, file := range adapterScan.Files {
			if err := addFile(AdapterStoreDirName+"/"+file.Path, file.Kind, file.Data); err != nil {
				return nil, err
			}
		}
		if adapters.WeightsPointer != "" {
			pointerData, err := marshalJSONIndent(adapterScan.Pointer)
			if err != nil {
				return nil, fmt.Errorf("portable: marshal weights pointer: %w", err)
			}
			if err := addFile(adapters.WeightsPointer, KindAdapterPointer, pointerData); err != nil {
				return nil, err
			}
		}
		if len(adapters.SkippedWeightFiles) > 0 {
			addDetected("adapter-weight-bytes")
		}
	}

	// 6. Optional book list/index.
	books, bookFiles, bookExcluded, err := scanBooks(homeAbs)
	if err != nil {
		return nil, err
	}
	if bookExcluded {
		addDetected("book-bodies-binaries")
	}
	for _, file := range bookFiles {
		if err := addFile(file.Path, file.Kind, file.Data); err != nil {
			return nil, err
		}
	}

	// 7. Line identity: explicit line.json wins; otherwise derive from anchors.
	line := LineInfo{}
	linePath := filepath.Join(homeAbs, LineFileName)
	lineInfo, lineErr := os.Lstat(linePath)
	if lineErr == nil {
		if lineInfo.Mode()&os.ModeSymlink != 0 {
			return nil, journal.Refusalf("portable: refusing symlinked line identity %s", linePath)
		}
		if !lineInfo.Mode().IsRegular() {
			return nil, journal.Dataf("portable: line identity %s is not a regular file", linePath)
		}
		data, readErr := os.ReadFile(linePath)
		if readErr != nil {
			return nil, fmt.Errorf("portable: read line identity %s: %w", linePath, readErr)
		}
		parsed, parseErr := parseLineFile(data)
		if parseErr != nil {
			return nil, journal.Dataf("portable: line.json is invalid: %v", parseErr)
		}
		line = LineInfo{ID: parsed.LineID, Name: parsed.Name, CreatedAt: parsed.CreatedAt, Source: "line.json"}
		if err := addFile(LineFileName, KindLine, data); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(lineErr) {
		return nil, fmt.Errorf("portable: stat line identity %s: %w", linePath, lineErr)
	} else if anchors.Agents != nil {
		createdAt := ""
		if len(journalSummary.Sessions) > 0 {
			var earliest int64
			first := true
			for _, session := range journalSummary.Sessions {
				if session.CreatedAt <= 0 {
					continue
				}
				if first || session.CreatedAt < earliest {
					earliest = session.CreatedAt
					first = false
				}
			}
			if !first {
				createdAt = time.UnixMilli(earliest).UTC().Format(time.RFC3339)
			}
		}
		if createdAt == "" {
			createdAt = nowUTC(now)
		}
		line = LineInfo{ID: anchors.DerivedLineID, CreatedAt: createdAt, Source: "derived-anchors"}
		synthesized := LineFile{SchemaVersion: LineIdentitySchemaVersion, LineID: line.ID, CreatedAt: createdAt}
		data, err := marshalJSONIndent(synthesized)
		if err != nil {
			return nil, fmt.Errorf("portable: marshal synthesized line.json: %w", err)
		}
		if err := addFile(LineFileName, KindLine, data); err != nil {
			return nil, err
		}
	} else {
		line = LineInfo{Source: "none"}
	}

	if len(journalSummary.Sessions) == 0 {
		scan.Warnings = append(scan.Warnings, "no v4 session journals under sessions/: the bundle carries anchors/state but no conversation history")
	}
	if anchors.Agents == nil {
		scan.Warnings = append(scan.Warnings, "no AGENTS.md in the home: identity anchors are missing (not exportable as a portable Linhome home)")
	}
	if memory == nil {
		scan.Warnings = append(scan.Warnings, "no living-memory store found in the home (pass --memory-db to include one)")
	}
	if adapters == nil {
		scan.Warnings = append(scan.Warnings, "no adapter bank store found in the home (adapters/ or adapter-bank/)")
	}
	if board == nil {
		scan.Warnings = append(scan.Warnings, "no board-state.json in the home")
	}

	// Put the collected home files after the explicit ones and sort by path.
	sort.Slice(files, func(left, right int) bool { return files[left].Path < files[right].Path })
	anchors.IdentityKeys = stringSet(anchors.IdentityKeys)
	scan.Files = files
	scan.State = HomeState{
		Line:     line,
		Anchors:  anchors,
		Journal:  journalSummary,
		Memory:   memory,
		Board:    board,
		Adapters: adapters,
		Books:    books,
	}
	scan.ExcludedDetected = make([]string, 0, len(detected))
	for category := range detected {
		scan.ExcludedDetected = append(scan.ExcludedDetected, category)
	}
	sort.Strings(scan.ExcludedDetected)
	if len(scan.Files) > MaxFiles {
		return nil, journal.Dataf("portable: home has %d collected files, over the %d-file bundle limit", len(scan.Files), MaxFiles)
	}
	var total int64
	for _, file := range scan.Files {
		total += file.Bytes
	}
	if total > MaxTotalBytes {
		return nil, journal.Dataf("portable: collected home content is %d bytes, over the %d-byte bundle limit", total, MaxTotalBytes)
	}
	return scan, nil
}

// parseLineFile parses and validates <home>/line.json.
func parseLineFile(data []byte) (*LineFile, error) {
	var parsed LineFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}
	if parsed.SchemaVersion != LineIdentitySchemaVersion {
		return nil, fmt.Errorf("unsupported schemaVersion %d (want %d)", parsed.SchemaVersion, LineIdentitySchemaVersion)
	}
	if err := validateLineID(parsed.LineID); err != nil {
		return nil, err
	}
	if parsed.CreatedAt != "" {
		if _, err := time.Parse(time.RFC3339, parsed.CreatedAt); err != nil {
			return nil, fmt.Errorf("createdAt %q is not RFC3339: %v", parsed.CreatedAt, err)
		}
	}
	if len(parsed.Name) > 128 {
		return nil, fmt.Errorf("name is over 128 characters")
	}
	return &parsed, nil
}

// resolveMemorySource picks the living-memory source: --memory-db when given,
// else <home>/memory.sqlite3, else <home>/dsh-living-memory/memory.sqlite3.
func resolveMemorySource(homeAbs, explicit string) (string, string, error) {
	if strings.TrimSpace(explicit) != "" {
		path := filepath.Clean(explicit)
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				return "", "", journal.Dataf("portable: memory database %s does not exist", path)
			}
			return "", "", fmt.Errorf("portable: stat memory database %s: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", "", journal.Refusalf("portable: refusing symlinked memory database %s", path)
		}
		if !info.Mode().IsRegular() {
			return "", "", journal.Dataf("portable: memory database %s is not a regular file", path)
		}
		return path, "explicit", nil
	}
	for _, candidate := range []string{
		filepath.Join(homeAbs, "memory.sqlite3"),
		filepath.Join(homeAbs, "dsh-living-memory", "memory.sqlite3"),
	} {
		info, err := os.Lstat(candidate)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", "", journal.Refusalf("portable: refusing symlinked memory database %s", candidate)
			}
			if info.Mode().IsRegular() {
				return candidate, "home", nil
			}
			continue
		}
		if !os.IsNotExist(err) {
			return "", "", fmt.Errorf("portable: stat memory database %s: %w", candidate, err)
		}
	}
	return "", "", nil
}

// resolveAdapterStore picks the adapter bank store: --adapters when given, else
// <home>/adapters, else <home>/adapter-bank; none selected yields "".
func resolveAdapterStore(homeAbs, explicit string) (string, string, error) {
	if strings.TrimSpace(explicit) != "" {
		path := filepath.Clean(explicit)
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				return "", "", journal.Dataf("portable: adapter store %s does not exist", path)
			}
			return "", "", fmt.Errorf("portable: stat adapter store %s: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", "", journal.Refusalf("portable: refusing symlinked adapter store %s", path)
		}
		if !info.IsDir() {
			return "", "", journal.Dataf("portable: adapter store %s is not a directory", path)
		}
		return path, "explicit", nil
	}
	for _, name := range []string{AdapterStoreDirName, AdapterStoreAltDirName} {
		candidate := filepath.Join(homeAbs, name)
		info, err := os.Lstat(candidate)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", "", journal.Refusalf("portable: refusing symlinked adapter store %s", candidate)
			}
			if info.IsDir() {
				// Only treat a directory as an adapter store when it actually
				// carries an M24 bank registry or a legacy M21 index; an empty
				// or unrelated "adapters/" directory is not silently adopted.
				hasRegistry := false
				for _, registry := range []string{"adapter-bank.json", "index.json"} {
					registryInfo, registryErr := os.Lstat(filepath.Join(candidate, registry))
					if registryErr == nil && registryInfo.Mode().IsRegular() && registryInfo.Mode()&os.ModeSymlink == 0 {
						hasRegistry = true
						break
					}
				}
				if hasRegistry {
					return candidate, "home", nil
				}
			}
			continue
		}
		if !os.IsNotExist(err) {
			return "", "", fmt.Errorf("portable: stat adapter store %s: %w", candidate, err)
		}
	}
	return "", "", nil
}

// scanJournals walks <home>/sessions and verifies/decodes every v4 journal.
// Only session.v4.jsonl.zstd and session.v4.jsonl files under
// <project>/<session>/ are journals; locks and other files are excluded and
// reported as detected exclusion categories.
func scanJournals(homeAbs string) (JournalSummary, []ScannedFile, map[string]bool, error) {
	summary := JournalSummary{Sessions: []SessionInfo{}}
	excluded := map[string]bool{}
	root := filepath.Join(homeAbs, "sessions")
	info, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return summary, nil, excluded, nil
		}
		return summary, nil, excluded, fmt.Errorf("portable: stat sessions root %s: %w", root, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return summary, nil, excluded, journal.Refusalf("portable: refusing symlinked sessions root %s", root)
	}
	if !info.IsDir() {
		return summary, nil, excluded, journal.Dataf("portable: sessions root %s is not a directory", root)
	}
	files := make([]ScannedFile, 0, 8)
	sessions := make([]SessionInfo, 0, 8)
	walkErr := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		slashRelative := normalizeSlash(relative)
		name := entry.Name()
		if entry.Type()&os.ModeSymlink != 0 {
			return journal.Refusalf("portable: refusing symlink in sessions tree: %s", slashRelative)
		}
		if name != journal.LogFilename && name != "session.v4.jsonl" {
			if strings.HasSuffix(strings.ToLower(name), ".lock") {
				excluded["session-locks-and-transient-files"] = true
			} else {
				excluded["dsh-session-projection-caches"] = true
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return journal.Dataf("portable: journal %s is not a regular file", slashRelative)
		}
		parts := strings.Split(slashRelative, "/")
		if len(parts) != 3 || parts[0] == "" || parts[1] == "" || !safeRelativePath("sessions/"+slashRelative) {
			return journal.Dataf("portable: journal path %q does not match the v4 layout <project>/<session>/%s", slashRelative, name)
		}
		fileInfo, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		if fileInfo.Size() > MaxFileBytes {
			return journal.Dataf("portable: journal %s is %d bytes, over the %d-byte per-file limit", slashRelative, fileInfo.Size(), MaxFileBytes)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("portable: read journal %s: %w", slashRelative, readErr)
		}
		homeRelative := "sessions/" + slashRelative
		session, decodeErr := decodeJournalData(homeRelative, data)
		if decodeErr != nil {
			return decodeErr
		}
		files = append(files, ScannedFile{
			Path:   homeRelative,
			Kind:   KindJournal,
			Bytes:  session.Bytes,
			Sha256: session.Sha256,
			Data:   data,
		})
		sessions = append(sessions, session)
		return nil
	})
	if walkErr != nil {
		if journal.IsData(walkErr) || journal.IsRefusal(walkErr) || journal.IsUsage(walkErr) {
			return summary, nil, excluded, walkErr
		}
		return summary, nil, excluded, journal.Dataf("portable: collect journals under %s: %v", root, walkErr)
	}
	sort.Slice(files, func(left, right int) bool { return files[left].Path < files[right].Path })
	sort.Slice(sessions, func(left, right int) bool { return sessions[left].Path < sessions[right].Path })
	summary.Sessions = sessions
	summary.Files = len(sessions)
	for _, session := range sessions {
		summary.Events += session.Events
		summary.Bytes += session.Bytes
	}
	summary.Digest = journalDigest(sessions)
	return summary, files, excluded, nil
}

// decodeJournalData verifies and decodes one collected journal below sessions/.
// Only v4 journals with a complete tail are accepted; the returned SessionInfo
// carries the session metadata and content digests.
func decodeJournalData(homeRelative string, data []byte) (SessionInfo, error) {
	slashRelative := strings.TrimPrefix(homeRelative, "sessions/")
	parts := strings.Split(slashRelative, "/")
	encoding := journal.EncodingNone
	if strings.HasSuffix(slashRelative, journal.LogFilename) {
		encoding = journal.EncodingZstd
	}
	decoded, analyzeErr := journal.Analyze(data, encoding, journal.AnalyzeOptions{})
	if analyzeErr != nil {
		return SessionInfo{}, journal.Dataf("portable: journal %s does not decode: %v", slashRelative, analyzeErr)
	}
	if decoded.Header == nil {
		return SessionInfo{}, journal.Dataf("portable: journal %s has no v4 header", slashRelative)
	}
	if decoded.Header.Version != journal.SessionFormatVersion {
		return SessionInfo{}, journal.Dataf("portable: journal %s is v%d; portable export carries v%d only", slashRelative, decoded.Header.Version, journal.SessionFormatVersion)
	}
	if decoded.TornStart != nil {
		return SessionInfo{}, journal.Dataf("portable: journal %s has a torn final frame at byte %d; stop the writer (or export from a quiescent copy) and retry", slashRelative, *decoded.TornStart)
	}
	lastSeq := int64(-1)
	if decoded.LastSeq != nil {
		lastSeq = *decoded.LastSeq
	} else if decoded.EventCount != 0 {
		return SessionInfo{}, journal.Dataf("portable: journal %s reports %d events without a last seq", slashRelative, decoded.EventCount)
	}
	session := SessionInfo{
		Path:                homeRelative,
		SessionID:           decoded.Header.ID,
		CreatedAt:           decoded.Header.CreatedAt,
		Events:              decoded.EventCount,
		LastSeq:             lastSeq,
		Bytes:               decoded.Bytes,
		Sha256:              decoded.Sha256,
		EventSequenceSha256: decoded.EventSequenceSha256,
	}
	if len(parts) >= 1 {
		session.Project = parts[0]
	}
	if decoded.Header.Origin != nil {
		session.Origin = *decoded.Header.Origin
	}
	if decoded.Header.Cwd != nil {
		session.Cwd = *decoded.Header.Cwd
	}
	return session, nil
}

// journalDigest computes the journal summary digest from the session list.
func journalDigest(sessions []SessionInfo) string {
	if len(sessions) == 0 {
		return ""
	}
	var builder strings.Builder
	for _, session := range sessions {
		fmt.Fprintf(&builder, "%s\t%s\t%d\t%d\n", session.Path, session.Sha256, session.Events, session.LastSeq)
	}
	return sha256Hex([]byte(builder.String()))
}

// boardFile is the subset of board-state.json needed for the portable summary.
type boardFile struct {
	SchemaVersion int    `json:"schemaVersion"`
	UpdatedAt     string `json:"updatedAt"`
	Availability  struct {
		State string `json:"state"`
	} `json:"availability"`
	Notes   []json.RawMessage `json:"notes"`
	Task    string            `json:"task"`
	Worklog []json.RawMessage `json:"worklog"`
	Self    json.RawMessage   `json:"self"`
}

// summarizeBoard parses board-state.json and returns its portable summary.
func summarizeBoard(relative string, data []byte) (*BoardSummary, error) {
	var parsed boardFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}
	if parsed.SchemaVersion != 1 {
		return nil, fmt.Errorf("unsupported schemaVersion %d (want 1)", parsed.SchemaVersion)
	}
	summary := &BoardSummary{
		Path:          relative,
		Bytes:         int64(len(data)),
		Sha256:        sha256Hex(data),
		SchemaVersion: parsed.SchemaVersion,
		UpdatedAt:     parsed.UpdatedAt,
		Availability:  parsed.Availability.State,
		Notes:         len(parsed.Notes),
		Worklog:       len(parsed.Worklog),
	}
	for _, raw := range parsed.Notes {
		var note struct {
			Read bool `json:"read"`
		}
		if err := json.Unmarshal(raw, &note); err == nil && !note.Read {
			summary.Unread++
		}
	}
	selfRaw := strings.TrimSpace(string(parsed.Self))
	if selfRaw != "" && selfRaw != "null" && selfRaw != "{}" {
		var selfObject struct {
			Report json.RawMessage `json:"report"`
			Auto   json.RawMessage `json:"auto"`
		}
		if err := json.Unmarshal(parsed.Self, &selfObject); err != nil {
			return nil, fmt.Errorf("self block: %v", err)
		}
		reportRaw := strings.TrimSpace(string(selfObject.Report))
		autoRaw := strings.TrimSpace(string(selfObject.Auto))
		reportPresent := reportRaw != "" && reportRaw != "null" && reportRaw != "{}"
		autoPresent := autoRaw != "" && autoRaw != "null" && autoRaw != "{}"
		if reportPresent || autoPresent {
			var compact bytes.Buffer
			if err := json.Compact(&compact, parsed.Self); err != nil {
				return nil, fmt.Errorf("self block: %v", err)
			}
			summary.SelfPresent = true
			summary.ReportPresent = reportPresent
			summary.AutoPresent = autoPresent
			summary.SelfSha256 = sha256Hex(compact.Bytes())
		}
	}
	return summary, nil
}

// scanBooks collects the optional book list/index: BOOKS.md, BOOKS.txt,
// books.json, books.yaml/yml and text/index files under books/. Binary book
// bodies (pdf/epub/docx/bin) are never included.
func scanBooks(homeAbs string) (*BooksSummary, []ScannedFile, bool, error) {
	files := make([]ScannedFile, 0, 8)
	summary := &BooksSummary{}
	excludedBinary := false
	addBook := func(relative string, info os.FileInfo) error {
		if len(files) >= MaxBookFiles {
			return journal.Dataf("portable: book list has more than %d files", MaxBookFiles)
		}
		if info.Size() > MaxBookFile {
			return journal.Dataf("portable: book list file %s is %d bytes, over the %d-byte per-file limit", relative, info.Size(), MaxBookFile)
		}
		data, err := os.ReadFile(filepath.Join(homeAbs, filepath.FromSlash(relative)))
		if err != nil {
			return fmt.Errorf("portable: read book list %s: %w", relative, err)
		}
		if !safeRelativePath(relative) {
			return journal.Dataf("portable: refusing unsafe book list path %q", relative)
		}
		files = append(files, ScannedFile{Path: relative, Kind: KindBook, Bytes: int64(len(data)), Sha256: sha256Hex(data), Data: data})
		summary.Bytes += int64(len(data))
		return nil
	}
	for _, name := range []string{"BOOKS.md", "BOOKS.txt", "books.json", "books.yaml", "books.yml"} {
		path := filepath.Join(homeAbs, name)
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, nil, false, fmt.Errorf("portable: stat book list %s: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, nil, false, journal.Refusalf("portable: refusing symlinked book list %s", path)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := addBook(name, info); err != nil {
			return nil, nil, false, err
		}
	}
	booksDir := filepath.Join(homeAbs, "books")
	if info, err := os.Lstat(booksDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, nil, false, journal.Refusalf("portable: refusing symlinked books directory %s", booksDir)
		}
		if info.IsDir() {
			walkErr := filepath.WalkDir(booksDir, func(path string, entry os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if entry.IsDir() {
					return nil
				}
				relative, relErr := filepath.Rel(homeAbs, path)
				if relErr != nil {
					return relErr
				}
				slashRelative := normalizeSlash(relative)
				if entry.Type()&os.ModeSymlink != 0 {
					return journal.Refusalf("portable: refusing symlink in books tree: %s", slashRelative)
				}
				if !entry.Type().IsRegular() {
					return nil
				}
				lower := strings.ToLower(entry.Name())
				allowed := false
				for _, suffix := range []string{".md", ".txt", ".json", ".yaml", ".yml", ".csv"} {
					if strings.HasSuffix(lower, suffix) {
						allowed = true
						break
					}
				}
				if !allowed {
					excludedBinary = true
					return nil
				}
				fileInfo, infoErr := entry.Info()
				if infoErr != nil {
					return infoErr
				}
				return addBook(slashRelative, fileInfo)
			})
			if walkErr != nil {
				if journal.IsData(walkErr) || journal.IsRefusal(walkErr) {
					return nil, nil, false, walkErr
				}
				return nil, nil, false, journal.Dataf("portable: collect books tree: %v", walkErr)
			}
		}
	} else if !os.IsNotExist(err) {
		return nil, nil, false, fmt.Errorf("portable: stat books directory %s: %w", booksDir, err)
	}
	if len(files) == 0 {
		return nil, nil, excludedBinary, nil
	}
	if summary.Bytes > MaxBookBytes {
		return nil, nil, false, journal.Dataf("portable: book list is %d bytes, over the %d-byte limit", summary.Bytes, MaxBookBytes)
	}
	sort.Slice(files, func(left, right int) bool { return files[left].Path < files[right].Path })
	summary.Included = true
	for _, file := range files {
		summary.Files = append(summary.Files, file.Path)
	}
	summary.Entries = countBookEntries(files)
	summary.Note = "Optional book list/index only: BOOKS.*, books.json/yaml and text/index files under books/ (md/txt/json/yaml/yml/csv). Binary book bodies (pdf/epub/docx/...) are excluded."
	return summary, files, excludedBinary, nil
}

// countBookEntries derives a small, honest count: a JSON array or {"books":[...]}
// for machine lists, else markdown bullets in BOOKS.* files. It never guesses
// beyond that.
func countBookEntries(files []ScannedFile) int {
	for _, file := range files {
		base := strings.ToLower(filepath.Base(file.Path))
		if base != "books.json" {
			continue
		}
		var decoded any
		if err := json.Unmarshal(file.Data, &decoded); err != nil {
			continue
		}
		switch typed := decoded.(type) {
		case []any:
			return len(typed)
		case map[string]any:
			if list, ok := typed["books"].([]any); ok {
				return len(list)
			}
			if list, ok := typed["items"].([]any); ok {
				return len(list)
			}
		}
	}
	count := 0
	for _, file := range files {
		base := strings.ToLower(filepath.Base(file.Path))
		if !strings.HasPrefix(base, "books.") {
			continue
		}
		for _, line := range strings.Split(strings.ReplaceAll(string(file.Data), "\r\n", "\n"), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, "1. ") {
				count++
			}
		}
	}
	return count
}

// buildCounts derives the manifest Counts from the final file list and state.
func buildCounts(files []ScannedFile, state HomeState) Counts {
	counts := Counts{
		Files:          len(files),
		JournalFiles:   state.Journal.Files,
		JournalEntries: state.Journal.Events,
		JournalBytes:   state.Journal.Bytes,
		Sessions:       len(state.Journal.Sessions),
		AnchorKeys:     len(state.Anchors.IdentityKeys),
	}
	for _, file := range files {
		counts.TotalBytes += file.Bytes
	}
	if state.Memory != nil {
		counts.MemoryEntries = state.Memory.Entries
		counts.MemoryActive = state.Memory.Active
	}
	if state.Board != nil {
		counts.BoardState = 1
		counts.BoardNotes = state.Board.Notes
		if state.Board.SelfPresent {
			counts.BoardSelf = 1
		}
	}
	if state.Adapters != nil {
		counts.Adapters = len(state.Adapters.Entries)
		for _, entry := range state.Adapters.Entries {
			if entry.Status == "active" {
				counts.AdapterActive++
			}
		}
	}
	if state.Books != nil {
		counts.BookFiles = len(state.Books.Files)
		counts.BookEntries = state.Books.Entries
	}
	return counts
}

// stateFromScan returns the continuity-relevant state of a completed scan.
func stateFromScan(scan *HomeScan) HomeState { return scan.State }
