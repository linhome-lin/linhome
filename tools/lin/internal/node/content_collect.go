package node

import (
	"archive/tar"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
	_ "modernc.org/sqlite"
)

// collectedContentFile is one home file read into memory for a bundle.
type collectedContentFile struct {
	Path   string
	Kind   string
	Data   []byte
	Sha256 string
	Bytes  int64
}

// contentCollection is the plaintext content of one home snapshot, excluding
// the generated key-metadata.json file added when the payload is built.
type contentCollection struct {
	Home              string
	Journal           JournalSnapshot
	Files             []collectedContentFile
	Memory            *ContentMemory
	AgentsIncluded    bool
	WorkspaceIncluded bool
}

// contentPayload is the plaintext bundle payload plus its manifest and exact
// tar bytes. It is encrypted only after the final lease timestamp is known.
type contentPayload struct {
	Manifest       ContentManifest
	ManifestBytes  []byte
	ManifestSha256 string
	TarBytes       []byte
}

// contentEncryptionReady checks that every authorized node has an X25519
// encryption key in genesis and that this node's own key matches. Lines founded
// before M17 carry no encryption keys; content replication refuses them with a
// clear message instead of silently degrading.
func contentEncryptionReady(def *LineDef, loaded *LoadedNode) error {
	if def == nil || loaded == nil {
		return journal.Dataf("content: line definition or node is missing")
	}
	own, authorized := def.NodeByID[loaded.Config.ID]
	if !authorized {
		return journal.Refusalf("node %s is not authorized by line %s", loaded.Config.ID, def.ID)
	}
	if own.EncPublicKey == "" || loaded.Config.EncPublicKey == "" {
		return journal.Dataf("node %s has no encryption public key in genesis; content replication needs every authorized node to carry enc_public_key (recreate the line with this build)", loaded.Config.ID)
	}
	if own.EncPublicKey != loaded.Config.EncPublicKey {
		return journal.Dataf("node %s encryption key in genesis does not match this node's key", loaded.Config.ID)
	}
	for _, record := range def.Nodes {
		if record.EncPublicKey == "" {
			return journal.Dataf("genesis node %s (%s) has no encryption public key; content replication needs every authorized node to carry enc_public_key", record.ID, record.Name)
		}
		if _, err := parseEncPublicKey(record.EncPublicKey); err != nil {
			return journal.Dataf("genesis node %s: %v", record.ID, err)
		}
	}
	return nil
}

// resolveContentHome resolves a home directory for a content operation and
// refuses live homes and live sessions paths: M17 content replication reads and
// writes whole home trees, so it must never point at the live line.
func resolveContentHome(raw, what string) (string, error) {
	home, err := resolveNodePath(raw, what)
	if err != nil {
		return "", err
	}
	info, statErr := os.Stat(home)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return "", journal.Dataf("%s %s does not exist", what, home)
		}
		return "", fmt.Errorf("stat %s %s: %w", what, home, statErr)
	}
	if !info.IsDir() {
		return "", journal.Dataf("%s %s is not a directory", what, home)
	}
	return home, nil
}

// collectContentFiles reads the allowlisted home content: v4 journals, the
// living-memory store (as a consistent single-file copy), AGENTS.md and
// (optionally) workspace files. Everything else under the home is excluded:
// credentials, profiles, snapshots, locks and private keys never enter a
// bundle.
func collectContentFiles(homeAbs, memoryDB string, includeWorkspace bool) (*contentCollection, error) {
	collection := &contentCollection{Home: homeAbs}

	// 1. Journals (the only files allowed under sessions/).
	journalFiles, journalData, err := collectJournals(homeAbs)
	if err != nil {
		return nil, err
	}
	collection.Journal = journalFiles
	for _, file := range collection.Journal.Files {
		data := journalData[file.Path]
		collection.Files = append(collection.Files, collectedContentFile{
			Path:   "sessions/" + file.Path,
			Kind:   ContentKindJournal,
			Data:   data,
			Sha256: file.Sha256,
			Bytes:  file.Bytes,
		})
	}

	// 2. Living memory (consistent copy; raw main+wal+shm never leave the host).
	memoryPath, explicit, err := resolveMemorySource(homeAbs, memoryDB)
	if err != nil {
		return nil, err
	}
	if memoryPath != "" {
		memory, data, snapshotErr := snapshotMemoryForBundle(memoryPath)
		if snapshotErr != nil {
			if explicit {
				return nil, snapshotErr
			}
			return nil, snapshotErr
		}
		collection.Memory = memory
		collection.Files = append(collection.Files, collectedContentFile{
			Path:   ContentFileMemory,
			Kind:   ContentKindMemory,
			Data:   data,
			Sha256: memory.SnapshotSha256,
			Bytes:  memory.SnapshotBytes,
		})
	}

	// 3. AGENTS.md (home-level anchors).
	agentsPath := filepath.Join(homeAbs, ContentFileAgents)
	agentsInfo, statErr := os.Lstat(agentsPath)
	if statErr == nil {
		if agentsInfo.Mode()&os.ModeSymlink != 0 || !agentsInfo.Mode().IsRegular() {
			return nil, journal.Dataf("content: %s is not a regular file; refusing to follow symlinks or special files", agentsPath)
		}
		if agentsInfo.Size() > MaxContentFileBytes {
			return nil, journal.Dataf("content: %s is %d bytes, over the %d-byte per-file limit", agentsPath, agentsInfo.Size(), MaxContentFileBytes)
		}
		data, readErr := os.ReadFile(agentsPath)
		if readErr != nil {
			return nil, fmt.Errorf("read %s: %w", agentsPath, readErr)
		}
		collection.AgentsIncluded = true
		collection.Files = append(collection.Files, collectedContentFile{
			Path:   ContentFileAgents,
			Kind:   ContentKindAgents,
			Data:   data,
			Sha256: sha256Hex(data),
			Bytes:  int64(len(data)),
		})
	} else if !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("stat %s: %w", agentsPath, statErr)
	}

	// 4. Workspace files (the session cwd content; optional). .git and symlinks
	// are skipped: they are not home content and following them could escape the
	// home or smuggle credentials into the bundle.
	if includeWorkspace {
		workspace := filepath.Join(homeAbs, "workspace")
		workspaceInfo, workspaceErr := os.Lstat(workspace)
		if workspaceErr == nil {
			if workspaceInfo.Mode()&os.ModeSymlink != 0 || !workspaceInfo.IsDir() {
				return nil, journal.Dataf("content: %s is not a directory; refusing to follow a symlink", workspace)
			}
			collection.WorkspaceIncluded = true
			walkErr := filepath.WalkDir(workspace, func(path string, entry fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				name := entry.Name()
				if entry.IsDir() {
					if name == ".git" {
						return filepath.SkipDir
					}
					return nil
				}
				if entry.Type()&os.ModeSymlink != 0 {
					return nil
				}
				if !entry.Type().IsRegular() {
					return nil
				}
				relative, relErr := filepath.Rel(workspace, path)
				if relErr != nil {
					return relErr
				}
				archivePath := "workspace/" + filepath.ToSlash(relative)
				if !safeContentPath(ContentKindWorkspace, archivePath) {
					return fmt.Errorf("workspace path %q is not a safe replicated path", archivePath)
				}
				info, infoErr := entry.Info()
				if infoErr != nil {
					return infoErr
				}
				if info.Size() > MaxContentFileBytes {
					return fmt.Errorf("workspace file %s is %d bytes, over the %d-byte per-file limit", archivePath, info.Size(), MaxContentFileBytes)
				}
				data, readErr := os.ReadFile(path)
				if readErr != nil {
					return readErr
				}
				collection.Files = append(collection.Files, collectedContentFile{
					Path:   archivePath,
					Kind:   ContentKindWorkspace,
					Data:   data,
					Sha256: sha256Hex(data),
					Bytes:  int64(len(data)),
				})
				return nil
			})
			if walkErr != nil {
				return nil, journal.Dataf("content: collect workspace %s: %v", workspace, walkErr)
			}
		} else if !os.IsNotExist(workspaceErr) {
			return nil, fmt.Errorf("stat %s: %w", workspace, workspaceErr)
		}
	}

	total := int64(0)
	for _, file := range collection.Files {
		total += file.Bytes
		if total > MaxContentTotalBytes {
			return nil, journal.Dataf("content: home content exceeds the %d-byte bundle limit; reduce the workspace or pass --no-workspace", MaxContentTotalBytes)
		}
	}
	if len(collection.Files)+1 > MaxContentFiles {
		return nil, journal.Dataf("content: home content has %d files, over the %d-file bundle limit", len(collection.Files)+1, MaxContentFiles)
	}
	return collection, nil
}

// collectJournals walks <home>/sessions exactly like SnapshotJournal, returning
// both the portable digest and the raw journal bytes for the bundle.
func collectJournals(homeAbs string) (JournalSnapshot, map[string][]byte, error) {
	root := filepath.Join(homeAbs, "sessions")
	if _, err := os.Stat(root); err != nil {
		if os.IsNotExist(err) {
			return JournalSnapshot{}, nil, journal.Dataf("journal home %s has no sessions/ directory to replicate", homeAbs)
		}
		return JournalSnapshot{}, nil, fmt.Errorf("stat sessions root %s: %w", root, err)
	}
	files := make([]JournalFile, 0)
	dataByPath := make(map[string][]byte)
	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || entry.Name() != journal.LogFilename {
			return nil
		}
		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		slashPath := filepath.ToSlash(relative)
		if !safeSnapshotPath(slashPath) {
			return fmt.Errorf("journal path %q does not match the v4 layout <project>/<session>/%s", slashPath, journal.LogFilename)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("read journal %s: %w", path, readErr)
		}
		decoded, analyzeErr := journal.Analyze(data, journal.EncodingZstd, journal.AnalyzeOptions{})
		if analyzeErr != nil {
			return fmt.Errorf("journal %s does not decode: %w", slashPath, analyzeErr)
		}
		if decoded.Header == nil {
			return fmt.Errorf("journal %s has no v4 header", slashPath)
		}
		if decoded.Header.Version != journal.SessionFormatVersion {
			return fmt.Errorf("journal %s is v%d; content replication seals v%d only", slashPath, decoded.Header.Version, journal.SessionFormatVersion)
		}
		if decoded.TornStart != nil {
			return fmt.Errorf("journal %s has a torn final frame at byte %d; refusing to replicate a partial journal", slashPath, *decoded.TornStart)
		}
		lastSeq := int64(-1)
		if decoded.LastSeq != nil {
			lastSeq = *decoded.LastSeq
		} else if decoded.EventCount != 0 {
			return fmt.Errorf("journal %s reports %d events without a last seq", slashPath, decoded.EventCount)
		}
		files = append(files, JournalFile{
			Path:                slashPath,
			Bytes:               decoded.Bytes,
			Sha256:              decoded.Sha256,
			Events:              decoded.EventCount,
			LastSeq:             lastSeq,
			EventSequenceSha256: decoded.EventSequenceSha256,
		})
		dataByPath[slashPath] = data
		return nil
	})
	if walkErr != nil {
		return JournalSnapshot{}, nil, journal.Dataf("collect journal home %s: %v", homeAbs, walkErr)
	}
	if len(files) == 0 {
		return JournalSnapshot{}, nil, journal.Dataf("journal home %s has no v4 session journals under sessions/", homeAbs)
	}
	sort.Slice(files, func(left, right int) bool { return files[left].Path < files[right].Path })
	snapshot := JournalSnapshot{Files: files, FileCount: len(files)}
	for _, file := range files {
		snapshot.TotalBytes += file.Bytes
		snapshot.TotalEvents += file.Events
	}
	digest, err := journalSnapshotDigest(files)
	if err != nil {
		return JournalSnapshot{}, nil, fmt.Errorf("digest journal snapshot: %w", err)
	}
	snapshot.Digest = digest
	if err := ValidateJournalSnapshot(&snapshot); err != nil {
		return JournalSnapshot{}, nil, journal.Dataf("internal journal snapshot check failed: %v", err)
	}
	return snapshot, dataByPath, nil
}

// resolveMemorySource picks the living-memory store to snapshot. It refuses a
// live path explicitly and reports whether the caller named it.
func resolveMemorySource(homeAbs, memoryDB string) (string, bool, error) {
	if strings.TrimSpace(memoryDB) != "" {
		resolved, err := resolveNodePath(memoryDB, "memory database")
		if err != nil {
			return "", true, err
		}
		info, statErr := os.Stat(resolved)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				return "", true, journal.Dataf("memory database %s does not exist", resolved)
			}
			return "", true, fmt.Errorf("stat memory database %s: %w", resolved, statErr)
		}
		if !info.Mode().IsRegular() {
			return "", true, journal.Dataf("memory database %s is not a regular file", resolved)
		}
		return resolved, true, nil
	}
	candidates := []string{
		filepath.Join(homeAbs, ContentFileMemory),
		filepath.Join(homeAbs, "dsh-living-memory", ContentFileMemory),
	}
	for _, candidate := range candidates {
		info, statErr := os.Stat(candidate)
		if statErr == nil && info.Mode().IsRegular() {
			return candidate, false, nil
		}
		if statErr != nil && !os.IsNotExist(statErr) {
			return "", false, fmt.Errorf("stat memory database %s: %w", candidate, statErr)
		}
	}
	return "", false, nil
}

// snapshotMemoryForBundle copies the store (main + -wal + -shm) to a temp
// directory, opens the copy (never the source) and runs VACUUM INTO to produce
// one consistent SQLite file, then checks integrity and the living-memory table.
// The home is quiescent during a seal; a copy taken mid-write fails the
// integrity check rather than shipping a torn database.
func snapshotMemoryForBundle(source string) (*ContentMemory, []byte, error) {
	tempDir, err := os.MkdirTemp("", "lin-content-memory-*")
	if err != nil {
		return nil, nil, fmt.Errorf("content: create memory snapshot temp dir: %w", err)
	}
	defer os.RemoveAll(tempDir)
	if fence := overlapFence(tempDir, liveFences()); fence != "" {
		return nil, nil, journal.Refusalf("content: temporary memory snapshot dir %s overlaps live home %s", tempDir, fence)
	}
	copyBase := filepath.Join(tempDir, ContentFileMemory)
	sourceFiles := make([]ContentMemorySource, 0, 3)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		name := ContentFileMemory + suffix
		data, readErr := os.ReadFile(source + suffix)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				sourceFiles = append(sourceFiles, ContentMemorySource{Name: name, Present: false})
				continue
			}
			return nil, nil, fmt.Errorf("read memory store %s: %w", source+suffix, readErr)
		}
		sourceFiles = append(sourceFiles, ContentMemorySource{Name: name, Bytes: int64(len(data)), Present: true})
		if writeErr := os.WriteFile(copyBase+suffix, data, 0o600); writeErr != nil {
			return nil, nil, fmt.Errorf("stage memory store copy %s: %w", copyBase+suffix, writeErr)
		}
	}
	if len(sourceFiles) == 0 || !sourceFiles[0].Present {
		return nil, nil, journal.Dataf("memory database %s does not exist", source)
	}

	copyDSN := "file:" + escapeSQLiteDSNPath(copyBase) + "?_pragma=busy_timeout(5000)"
	copyDB, err := sql.Open("sqlite", copyDSN)
	if err != nil {
		return nil, nil, fmt.Errorf("open memory copy: %w", err)
	}
	copyDB.SetMaxOpenConns(1)
	var integrity string
	if err := copyDB.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
		copyDB.Close()
		return nil, nil, journal.Dataf("memory database %s: integrity check failed: %v", source, err)
	}
	if integrity != "ok" {
		copyDB.Close()
		return nil, nil, journal.Dataf("memory database %s: integrity_check returned %q; stop the writer and retry", source, integrity)
	}
	snapshotPath := filepath.Join(tempDir, "snapshot.sqlite3")
	vacuumSQL := "VACUUM INTO '" + strings.ReplaceAll(filepath.ToSlash(snapshotPath), "'", "''") + "'"
	if _, err := copyDB.Exec(vacuumSQL); err != nil {
		copyDB.Close()
		return nil, nil, journal.Dataf("memory database %s: consistent copy (VACUUM INTO) failed: %v", source, err)
	}
	copyDB.Close()

	snapshotDB, err := sql.Open("sqlite", "file:"+escapeSQLiteDSNPath(snapshotPath)+"?mode=ro")
	if err != nil {
		return nil, nil, fmt.Errorf("open memory snapshot: %w", err)
	}
	snapshotDB.SetMaxOpenConns(1)
	defer snapshotDB.Close()
	if err := snapshotDB.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		return nil, nil, journal.Dataf("memory snapshot integrity check failed (%q, %v)", integrity, err)
	}
	var table string
	if err := snapshotDB.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='memories'").Scan(&table); err != nil || table != "memories" {
		return nil, nil, journal.Dataf("memory database %s is not a living-memory store (no memories table)", source)
	}
	entries := 0
	if err := snapshotDB.QueryRow("SELECT COUNT(*) FROM memories").Scan(&entries); err != nil {
		return nil, nil, journal.Dataf("memory snapshot: count memories: %v", err)
	}
	snapshotDB.Close()
	data, err := os.ReadFile(snapshotPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read memory snapshot: %w", err)
	}
	memory := &ContentMemory{
		Mode:           "sqlite-vacuum-into",
		SourceFiles:    sourceFiles,
		SnapshotSha256: sha256Hex(data),
		SnapshotBytes:  int64(len(data)),
		Integrity:      "ok",
		Entries:        entries,
	}
	return memory, data, nil
}

// escapeSQLiteDSNPath matches internal/memory's DSN escaping (plain file: URI
// because modernc's parser rejects file://<drive>: authorities on Windows).
func escapeSQLiteDSNPath(path string) string {
	escaped := strings.ReplaceAll(filepath.ToSlash(path), "%", "%25")
	escaped = strings.ReplaceAll(escaped, "?", "%3F")
	escaped = strings.ReplaceAll(escaped, "#", "%23")
	return escaped
}

// openSQLiteReadOnly opens a SQLite file for reading without creating or
// recovering side files next to it.
func openSQLiteReadOnly(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+escapeSQLiteDSNPath(path)+"?mode=ro")
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// buildContentPayload generates key-metadata.json, the manifest and the
// deterministic tar payload for one collection.
func buildContentPayload(collection *contentCollection, def *LineDef, loaded *LoadedNode, createdAt int64, note string) (*contentPayload, error) {
	if def == nil || loaded == nil {
		return nil, fmt.Errorf("content: line definition or node is missing")
	}
	keyMetadata, err := buildKeyMetadata(def, loaded, createdAt, note)
	if err != nil {
		return nil, err
	}
	metadataData, err := json.MarshalIndent(keyMetadata, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode key metadata: %w", err)
	}
	metadataData = append(metadataData, '\n')

	files := make([]collectedContentFile, 0, len(collection.Files)+1)
	files = append(files, collectedContentFile{
		Path:   ContentFileKeyMetadata,
		Kind:   ContentKindKeyMetadata,
		Data:   metadataData,
		Sha256: sha256Hex(metadataData),
		Bytes:  int64(len(metadataData)),
	})
	files = append(files, collection.Files...)
	sort.Slice(files, func(left, right int) bool { return files[left].Path < files[right].Path })
	seen := make(map[string]bool, len(files))
	manifestFiles := make([]ContentFile, 0, len(files))
	totalBytes := int64(0)
	for _, file := range files {
		if seen[file.Path] {
			return nil, journal.Dataf("content: duplicate archive path %q", file.Path)
		}
		seen[file.Path] = true
		if !safeContentPath(file.Kind, file.Path) {
			return nil, journal.Dataf("content: archive path %q is not allowed for kind %q", file.Path, file.Kind)
		}
		manifestFiles = append(manifestFiles, ContentFile{
			Path:   file.Path,
			Kind:   file.Kind,
			Bytes:  file.Bytes,
			Sha256: file.Sha256,
		})
		totalBytes += file.Bytes
	}
	manifest := ContentManifest{
		Format:            ContentManifestFormat,
		Version:           ContentManifestVersion,
		Line:              def.ID,
		Author:            loaded.Config.ID,
		CreatedAt:         createdAt,
		Journal:           collection.Journal,
		Files:             manifestFiles,
		FileCount:         len(manifestFiles),
		TotalBytes:        totalBytes,
		Memory:            collection.Memory,
		AgentsIncluded:    collection.AgentsIncluded,
		WorkspaceIncluded: collection.WorkspaceIncluded,
	}
	if err := validateContentManifest(&manifest); err != nil {
		return nil, journal.Dataf("content: internal manifest check failed: %v", err)
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		return nil, fmt.Errorf("encode content manifest: %w", err)
	}
	manifestBytes, err := canonicalJSON(rawManifest)
	if err != nil {
		return nil, fmt.Errorf("canonicalize content manifest: %w", err)
	}
	manifestSha := sha256Hex(manifestBytes)

	var tarBuffer bytes.Buffer
	writer := tar.NewWriter(&tarBuffer)
	if err := writeTarFile(writer, "manifest.json", manifestBytes, createdAt); err != nil {
		return nil, err
	}
	for _, file := range files {
		if err := writeTarFile(writer, file.Path, file.Data, createdAt); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("finalize content tar: %w", err)
	}
	if tarBuffer.Len() > MaxContentTotalBytes+4<<20 {
		return nil, journal.Dataf("content: tar payload exceeds the bundle limit")
	}
	return &contentPayload{
		Manifest:       manifest,
		ManifestBytes:  manifestBytes,
		ManifestSha256: manifestSha,
		TarBytes:       tarBuffer.Bytes(),
	}, nil
}

func writeTarFile(writer *tar.Writer, name string, data []byte, createdAt int64) error {
	header := &tar.Header{
		Name:     name,
		Mode:     0o644,
		Size:     int64(len(data)),
		ModTime:  time.UnixMilli(createdAt).UTC(),
		Typeflag: tar.TypeReg,
	}
	if err := writer.WriteHeader(header); err != nil {
		return fmt.Errorf("content tar header %s: %w", name, err)
	}
	if _, err := writer.Write(data); err != nil {
		return fmt.Errorf("content tar body %s: %w", name, err)
	}
	return nil
}

// buildKeyMetadata creates the public key metadata file carried inside a
// bundle. It contains public keys and fingerprints only.
func buildKeyMetadata(def *LineDef, loaded *LoadedNode, createdAt int64, note string) (*KeyMetadata, error) {
	identities := make([]KeyIdentity, 0, len(def.Nodes))
	authorFound := false
	for _, record := range def.Nodes {
		publicKey, err := ParsePublicKey(record.PublicKey)
		if err != nil {
			return nil, journal.Dataf("key metadata: node %s: %v", record.ID, err)
		}
		identity := KeyIdentity{
			ID:                 record.ID,
			Name:               record.Name,
			PublicKey:          record.PublicKey,
			EncPublicKey:       record.EncPublicKey,
			Ed25519Fingerprint: ed25519Fingerprint(publicKey),
		}
		if record.EncPublicKey != "" {
			encKey, err := parseEncPublicKey(record.EncPublicKey)
			if err != nil {
				return nil, journal.Dataf("key metadata: node %s: %v", record.ID, err)
			}
			identity.EncFingerprint = x25519Fingerprint(encKey)
		}
		identities = append(identities, identity)
		if record.ID == loaded.Config.ID {
			authorFound = true
		}
	}
	if !authorFound {
		return nil, journal.Dataf("key metadata: author %s is not in the line's node list", loaded.Config.ID)
	}
	sort.Slice(identities, func(left, right int) bool { return identities[left].ID < identities[right].ID })
	author := KeyIdentity{}
	for _, identity := range identities {
		if identity.ID == loaded.Config.ID {
			author = identity
			break
		}
	}
	trimmedNote := strings.TrimSpace(note)
	if len(trimmedNote) > 2000 {
		trimmedNote = trimmedNote[:2000]
	}
	return &KeyMetadata{
		Format:          KeyMetadataFormat,
		Version:         KeyMetadataVersion,
		Line:            def.ID,
		LineName:        def.Body.Name,
		Genesis:         def.Genesis.ID,
		Author:          author,
		AuthorizedNodes: identities,
		GeneratedAt:     createdAt,
		Note:            trimmedNote,
	}, nil
}

// parseContentTar parses the decrypted tar payload, verifies the manifest hash
// and every file against the manifest, and returns the pieces for further
// checkpoint verification.
func parseContentTar(tarBytes []byte, expectedManifestSha string) (*ContentManifest, map[string][]byte, error) {
	reader := tar.NewReader(bytes.NewReader(tarBytes))
	manifestSeen := false
	var manifest *ContentManifest
	manifestBytes := []byte(nil)
	files := make(map[string][]byte)
	total := int64(0)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, journal.Dataf("content: tar payload is corrupt: %v", err)
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA {
			return nil, nil, journal.Dataf("content: tar entry %q is not a regular file (type %d)", header.Name, header.Typeflag)
		}
		if header.Size < 0 || header.Size > MaxContentFileBytes {
			return nil, nil, journal.Dataf("content: tar entry %q has invalid size %d", header.Name, header.Size)
		}
		data, err := io.ReadAll(io.LimitReader(reader, MaxContentFileBytes+1))
		if err != nil {
			return nil, nil, journal.Dataf("content: read tar entry %q: %v", header.Name, err)
		}
		if int64(len(data)) != header.Size {
			return nil, nil, journal.Dataf("content: tar entry %q truncated (%d of %d bytes)", header.Name, len(data), header.Size)
		}
		if !manifestSeen {
			if header.Name != "manifest.json" {
				return nil, nil, journal.Dataf("content: tar payload must start with manifest.json (got %q)", header.Name)
			}
			manifestSeen = true
			manifestBytes = data
			continue
		}
		if header.Name == "manifest.json" {
			return nil, nil, journal.Dataf("content: tar payload contains manifest.json twice")
		}
		if _, duplicate := files[header.Name]; duplicate {
			return nil, nil, journal.Dataf("content: tar payload contains %q twice", header.Name)
		}
		files[header.Name] = data
		total += int64(len(data))
		if total > MaxContentTotalBytes {
			return nil, nil, journal.Dataf("content: tar payload exceeds the %d-byte limit", MaxContentTotalBytes)
		}
		if len(files) > MaxContentFiles {
			return nil, nil, journal.Dataf("content: tar payload has too many files")
		}
	}
	if !manifestSeen {
		return nil, nil, journal.Dataf("content: tar payload has no manifest.json")
	}
	if sha256Hex(manifestBytes) != expectedManifestSha {
		return nil, nil, journal.Dataf("content: manifest hash mismatch (expected %s, got %s)", expectedManifestSha, sha256Hex(manifestBytes))
	}
	parsed, err := parseContentManifest(manifestBytes)
	if err != nil {
		return nil, nil, err
	}
	manifest = parsed
	if len(files) != manifest.FileCount {
		return nil, nil, journal.Dataf("content: tar payload has %d files, manifest says %d", len(files), manifest.FileCount)
	}
	for _, expected := range manifest.Files {
		data, present := files[expected.Path]
		if !present {
			return nil, nil, journal.Dataf("content: manifest file %q is missing from the tar payload", expected.Path)
		}
		if int64(len(data)) != expected.Bytes || sha256Hex(data) != expected.Sha256 {
			return nil, nil, journal.Dataf("content: file %q does not match the manifest (bytes/sha256)", expected.Path)
		}
	}
	return manifest, files, nil
}

// parseContentManifest decodes a manifest strictly and validates its internal
// consistency.
func parseContentManifest(raw []byte) (*ContentManifest, error) {
	var manifest ContentManifest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return nil, journal.Dataf("content: parse manifest: %v", err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return nil, journal.Dataf("content: parse manifest: %v", err)
	}
	if err := validateContentManifest(&manifest); err != nil {
		return nil, journal.Dataf("content: invalid manifest: %v", err)
	}
	return &manifest, nil
}

// validateContentManifest checks the manifest's internal consistency, the
// journal-to-file binding, path safety and the memory metadata.
func validateContentManifest(manifest *ContentManifest) error {
	if manifest == nil {
		return fmt.Errorf("manifest is missing")
	}
	if manifest.Format != ContentManifestFormat || manifest.Version != ContentManifestVersion {
		return fmt.Errorf("unsupported manifest %q version %d", manifest.Format, manifest.Version)
	}
	if manifest.Line == "" || manifest.Author == "" {
		return fmt.Errorf("manifest is missing line or author")
	}
	if manifest.CreatedAt <= 0 {
		return fmt.Errorf("manifest created_at must be positive")
	}
	if err := ValidateJournalSnapshot(&manifest.Journal); err != nil {
		return fmt.Errorf("manifest journal snapshot: %v", err)
	}
	if manifest.FileCount != len(manifest.Files) {
		return fmt.Errorf("manifest file_count %d does not match %d files", manifest.FileCount, len(manifest.Files))
	}
	if manifest.FileCount < 1 || manifest.FileCount > MaxContentFiles {
		return fmt.Errorf("manifest file_count %d is outside [1, %d]", manifest.FileCount, MaxContentFiles)
	}
	byPath := make(map[string]ContentFile, len(manifest.Files))
	var total int64
	journalFiles := 0
	metadataFiles := 0
	agentsFiles := 0
	memoryFiles := 0
	for index, file := range manifest.Files {
		if index > 0 && file.Path <= manifest.Files[index-1].Path {
			return fmt.Errorf("manifest files are not strictly sorted by path (%q after %q)", file.Path, manifest.Files[index-1].Path)
		}
		if !safeContentPath(file.Kind, file.Path) {
			return fmt.Errorf("manifest path %q is not allowed for kind %q", file.Path, file.Kind)
		}
		if !isHex64(file.Sha256) {
			return fmt.Errorf("manifest file %q has invalid sha256", file.Path)
		}
		if file.Bytes < 0 || file.Bytes > MaxContentFileBytes {
			return fmt.Errorf("manifest file %q has invalid size %d", file.Path, file.Bytes)
		}
		if _, duplicate := byPath[file.Path]; duplicate {
			return fmt.Errorf("manifest lists %q more than once", file.Path)
		}
		byPath[file.Path] = file
		total += file.Bytes
		switch file.Kind {
		case ContentKindJournal:
			journalFiles++
		case ContentKindKeyMetadata:
			metadataFiles++
			if file.Path != ContentFileKeyMetadata {
				return fmt.Errorf("key-metadata file must be %s (got %s)", ContentFileKeyMetadata, file.Path)
			}
		case ContentKindAgents:
			agentsFiles++
			if file.Path != ContentFileAgents {
				return fmt.Errorf("agents file must be %s (got %s)", ContentFileAgents, file.Path)
			}
		case ContentKindMemory:
			memoryFiles++
			if file.Path != ContentFileMemory {
				return fmt.Errorf("memory file must be %s (got %s)", ContentFileMemory, file.Path)
			}
		case ContentKindWorkspace:
			if !strings.HasPrefix(file.Path, "workspace/") {
				return fmt.Errorf("workspace file %q must be under workspace/", file.Path)
			}
		default:
			return fmt.Errorf("manifest file %q has unknown kind %q", file.Path, file.Kind)
		}
	}
	if total != manifest.TotalBytes {
		return fmt.Errorf("manifest total_bytes %d does not match %d", manifest.TotalBytes, total)
	}
	if metadataFiles != 1 {
		return fmt.Errorf("manifest must contain exactly one key-metadata file (got %d)", metadataFiles)
	}
	if journalFiles != len(manifest.Journal.Files) {
		return fmt.Errorf("manifest has %d journal files, snapshot has %d", journalFiles, len(manifest.Journal.Files))
	}
	for _, journalFile := range manifest.Journal.Files {
		file, present := byPath["sessions/"+journalFile.Path]
		if !present {
			return fmt.Errorf("manifest is missing journal %s", journalFile.Path)
		}
		if file.Kind != ContentKindJournal || file.Bytes != journalFile.Bytes || file.Sha256 != journalFile.Sha256 {
			return fmt.Errorf("manifest journal %s does not match the snapshot", journalFile.Path)
		}
	}
	if manifest.AgentsIncluded {
		if agentsFiles != 1 {
			return fmt.Errorf("manifest says AGENTS.md is included but lists %d", agentsFiles)
		}
	} else if agentsFiles != 0 {
		return fmt.Errorf("manifest lists AGENTS.md without agents_included")
	}
	workspaceFiles := 0
	for _, file := range manifest.Files {
		if file.Kind == ContentKindWorkspace {
			workspaceFiles++
		}
	}
	if !manifest.WorkspaceIncluded && workspaceFiles != 0 {
		return fmt.Errorf("manifest lists %d workspace files without workspace_included", workspaceFiles)
	}
	if manifest.Memory != nil {
		if memoryFiles != 1 {
			return fmt.Errorf("manifest memory metadata is present but lists %d memory files", memoryFiles)
		}
		if manifest.Memory.Mode == "" || manifest.Memory.Integrity != "ok" {
			return fmt.Errorf("manifest memory metadata is incomplete")
		}
		if !isHex64(manifest.Memory.SnapshotSha256) || manifest.Memory.SnapshotBytes <= 0 {
			return fmt.Errorf("manifest memory snapshot hash/size is invalid")
		}
		memoryFile := byPath[ContentFileMemory]
		if memoryFile.Sha256 != manifest.Memory.SnapshotSha256 || memoryFile.Bytes != manifest.Memory.SnapshotBytes {
			return fmt.Errorf("manifest memory file does not match its memory metadata")
		}
	} else if memoryFiles != 0 {
		return fmt.Errorf("manifest lists a memory file without memory metadata")
	}
	return nil
}

// safeContentPath accepts only the allowlisted archive paths and rejects
// traversal, absolute paths, backslashes, drive letters and .git content.
func safeContentPath(kind, path string) bool {
	if path == "" || strings.Contains(path, "\\") || strings.HasPrefix(path, "/") || strings.Contains(path, ":") {
		return false
	}
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	switch kind {
	case ContentKindJournal:
		if !strings.HasPrefix(path, "sessions/") {
			return false
		}
		return safeSnapshotPath(strings.TrimPrefix(path, "sessions/"))
	case ContentKindMemory:
		return path == ContentFileMemory
	case ContentKindAgents:
		return path == ContentFileAgents
	case ContentKindKeyMetadata:
		return path == ContentFileKeyMetadata
	case ContentKindWorkspace:
		if !strings.HasPrefix(path, "workspace/") || len(parts) < 2 || parts[0] != "workspace" {
			return false
		}
		for _, part := range parts {
			if part == ".git" {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// ValidateContentRef validates a checkpoint's content reference and its binding
// to the checkpoint's journal snapshot.
func ValidateContentRef(ref *ContentRef, snapshot *JournalSnapshot) error {
	if ref == nil {
		return fmt.Errorf("content reference is missing")
	}
	if ref.FormatVersion != ContentRefVersion {
		return fmt.Errorf("unsupported content reference version %d", ref.FormatVersion)
	}
	if !isHex64(ref.BundleSha256) {
		return fmt.Errorf("bundle_sha256 is not a SHA-256 hex digest")
	}
	if !isHex64(ref.ManifestSha256) {
		return fmt.Errorf("manifest_sha256 is not a SHA-256 hex digest")
	}
	if !isHex64(ref.JournalDigest) {
		return fmt.Errorf("journal_digest is not a SHA-256 hex digest")
	}
	if snapshot == nil {
		return fmt.Errorf("journal snapshot is missing")
	}
	if ref.JournalDigest != snapshot.Digest {
		return fmt.Errorf("content journal_digest %s does not match the checkpoint snapshot digest %s", ref.JournalDigest, snapshot.Digest)
	}
	if ref.FileCount < snapshot.FileCount+1 || ref.FileCount > MaxContentFiles {
		return fmt.Errorf("content file_count %d is inconsistent with %d journal files", ref.FileCount, snapshot.FileCount)
	}
	if ref.TotalBytes < snapshot.TotalBytes || ref.TotalBytes > MaxContentTotalBytes {
		return fmt.Errorf("content total_bytes %d is inconsistent with %d journal bytes", ref.TotalBytes, snapshot.TotalBytes)
	}
	return nil
}
