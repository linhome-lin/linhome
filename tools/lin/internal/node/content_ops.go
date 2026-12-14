package node

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// validCheckpointRef is one checkpoint event on a valid lineage (a head or an
// ancestor of a head) with its decoded body.
type validCheckpointRef struct {
	Event      *Event
	Body       CheckpointBody
	AuthorName string
}

// validCheckpointRefs walks the valid checkpoint lineage(s) from the current
// heads down through prev_checkpoint. Only checkpoints reachable from a valid
// head are returned; invalid/fenced checkpoints never contribute content.
func validCheckpointRefs(def *LineDef, logs map[string][]*Event, state *State) ([]validCheckpointRef, error) {
	if def == nil || state == nil {
		return nil, nil
	}
	byID := make(map[string]*Event)
	for _, events := range logs {
		for _, event := range events {
			if event.Kind == KindCheckpoint {
				byID[event.ID] = event
			}
		}
	}
	seen := make(map[string]bool)
	queue := make([]*Event, 0, len(state.Heads))
	for _, head := range state.Heads {
		if event, ok := byID[head.Event]; ok {
			queue = append(queue, event)
		}
	}
	refs := make([]validCheckpointRef, 0, len(queue))
	for len(queue) > 0 {
		event := queue[0]
		queue = queue[1:]
		if seen[event.ID] {
			continue
		}
		seen[event.ID] = true
		body, err := decodeBody[CheckpointBody](event.Body)
		if err != nil {
			return nil, journal.Dataf("checkpoint %s body does not decode: %v", shortID(event.ID), err)
		}
		refs = append(refs, validCheckpointRef{Event: event, Body: body, AuthorName: def.NodeByID[event.Author].Name})
		if body.PrevCheckpoint != "" && !seen[body.PrevCheckpoint] {
			parent, present := byID[body.PrevCheckpoint]
			if !present {
				return nil, journal.Dataf("checkpoint %s references unknown parent %s", shortID(event.ID), shortID(body.PrevCheckpoint))
			}
			queue = append(queue, parent)
		}
	}
	sort.Slice(refs, func(left, right int) bool {
		if refs[left].Body.Epoch != refs[right].Body.Epoch {
			return refs[left].Body.Epoch < refs[right].Body.Epoch
		}
		if refs[left].Event.Ts != refs[right].Event.Ts {
			return refs[left].Event.Ts < refs[right].Event.Ts
		}
		return refs[left].Event.ID < refs[right].Event.ID
	})
	return refs, nil
}

// syncContent pulls verified content bundles referenced by valid checkpoints
// into the node's local cache and mirrors verified bundles the transport is
// missing. A checkpoint whose bundle is unavailable everywhere is reported in
// missing so Sync/claim/checkpoint can fail closed; extra unreferenced files in
// the transport are ignored.
func syncContent(loaded *LoadedNode, def *LineDef, shared string, merged map[string][]*Event, state *State) (pulled, mirrored, missing []string, err error) {
	refs, err := validCheckpointRefs(def, merged, state)
	if err != nil {
		return nil, nil, nil, err
	}
	localCache := localContentDir(loaded.Dir)
	for _, ref := range refs {
		if ref.Body.Content == nil {
			continue
		}
		contentRef := ref.Body.Content
		sha := contentRef.BundleSha256
		event := ref.Event
		label := event.Author + ":" + sha
		localPath := localContentPath(loaded.Dir, sha)
		sharedPath := sharedContentPath(shared, event.Author, sha)
		if !safeAuthorFileName(event.Author) {
			return nil, nil, nil, journal.Dataf("checkpoint %s has an unsafe author id %q", shortID(event.ID), event.Author)
		}

		localRaw, localErr := os.ReadFile(localPath)
		localPresent := localErr == nil
		localValid := false
		if localPresent {
			if sha256Hex(localRaw) != sha {
				return nil, nil, nil, journal.Dataf("local content cache %s does not match its content address %s", localPath, sha)
			}
			if _, _, _, verifyErr := verifyContentBundleForCheckpoint(localRaw, event, &ref.Body, def); verifyErr != nil {
				return nil, nil, nil, journal.Dataf("local content cache %s is not valid for checkpoint %s: %v", localPath, shortID(event.ID), verifyErr)
			}
			localValid = true
		}

		sharedRaw, sharedReadErr := os.ReadFile(sharedPath)
		sharedPresent := sharedReadErr == nil
		if sharedReadErr != nil && !os.IsNotExist(sharedReadErr) {
			return nil, nil, nil, fmt.Errorf("read shared content bundle %s: %w", sharedPath, sharedReadErr)
		}
		sharedValid := false
		if sharedPresent {
			if sha256Hex(sharedRaw) == sha {
				if _, _, _, verifyErr := verifyContentBundleForCheckpoint(sharedRaw, event, &ref.Body, def); verifyErr == nil {
					sharedValid = true
				}
			}
			if !sharedValid {
				if localValid {
					if err := writeAtomic(sharedPath, localRaw, 0o644); err != nil {
						return nil, nil, nil, fmt.Errorf("content: repair shared bundle %s from local cache: %w", sharedPath, err)
					}
					mirrored = append(mirrored, label)
					sharedValid = true
				} else {
					return nil, nil, nil, journal.Dataf("shared content bundle %s is invalid for checkpoint %s and no valid local copy exists", sharedPath, shortID(event.ID))
				}
			}
		}
		switch {
		case localValid && sharedValid:
			// Verified on both sides; nothing to do.
		case !localValid && sharedValid:
			if err := os.MkdirAll(localCache, 0o700); err != nil {
				return nil, nil, nil, fmt.Errorf("content: create local content cache: %w", err)
			}
			if err := writeLocalContentCache(loaded.Dir, sharedRaw, sha); err != nil {
				return nil, nil, nil, err
			}
			pulled = append(pulled, label)
		case localValid && !sharedValid:
			if err := writeAtomic(sharedPath, localRaw, 0o644); err != nil {
				return nil, nil, nil, fmt.Errorf("content: mirror bundle %s to the shared transport: %w", sha, err)
			}
			mirrored = append(mirrored, label)
		case !localValid && !sharedValid:
			missing = append(missing, label)
		}
	}
	return pulled, mirrored, missing, nil
}

// resolveSharedForContent resolves the effective transport for a content
// command, preferring an explicit --shared.
func resolveSharedForContent(loaded *LoadedNode, sharedRaw string) (string, error) {
	value := strings.TrimSpace(sharedRaw)
	if value == "" {
		value = strings.TrimSpace(loaded.Config.Shared)
	}
	if value == "" {
		return "", nil
	}
	return resolveNodePath(value, "shared directory")
}

// resolveRestoreOut resolves and fences a restore target: it must not overlap
// the node directory, the shared transport, a live home or a live sessions path.
func resolveRestoreOut(loaded *LoadedNode, sharedRaw, outRaw string) (string, error) {
	out, err := resolveNodePath(outRaw, "restore target")
	if err != nil {
		return "", err
	}
	if journal.IsPathWithin(out, loaded.Dir) || journal.IsPathWithin(loaded.Dir, out) {
		return "", journal.Refusalf("node: refusing restore target %s: it overlaps the node directory %s (the private key and event logs must stay separate from a home)", out, loaded.Dir)
	}
	if shared, sharedErr := resolveSharedForContent(loaded, sharedRaw); sharedErr == nil && shared != "" {
		if journal.IsPathWithin(out, shared) || journal.IsPathWithin(shared, out) {
			return "", journal.Refusalf("node: refusing restore target %s: it overlaps the shared transport %s", out, shared)
		}
	}
	return out, nil
}

// ListContent returns the read-only inventory of valid checkpoints carrying
// replicated content and whether each bundle is in the local cache / transport.
func ListContent(opts ContentListOptions) (*ContentListResult, error) {
	loaded, err := LoadNode(opts.Dir)
	if err != nil {
		return nil, err
	}
	now := opts.Now
	if now == 0 {
		now = nowMillis(time.Time{})
	}
	shared, err := resolveSharedForContent(loaded, opts.Shared)
	if err != nil {
		return nil, err
	}
	view, err := loadLocalView(loaded, now)
	if err != nil {
		return nil, err
	}
	result := &ContentListResult{
		Node:    nodeSummary(loaded, shared),
		Shared:  shared,
		Entries: make([]ContentListEntry, 0),
	}
	if view.empty || view.def == nil {
		result.Health = "uninitialized"
		return result, nil
	}
	result.Line = view.def.ID
	result.Health = view.state.Health
	refs, err := validCheckpointRefs(view.def, view.logs, view.state)
	if err != nil {
		return nil, err
	}
	heads := make(map[string]bool, len(view.state.Heads))
	for _, head := range view.state.Heads {
		heads[head.Event] = true
	}
	for _, ref := range refs {
		if ref.Body.Content == nil {
			continue
		}
		entry := ContentListEntry{
			Checkpoint: ref.Event.ID,
			Author:     ref.Event.Author,
			AuthorName: ref.AuthorName,
			Epoch:      ref.Body.Epoch,
			Ts:         ref.Event.Ts,
			Prev:       ref.Body.PrevCheckpoint,
			Head:       heads[ref.Event.ID],
			Content:    ref.Body.Content,
		}
		if _, statErr := os.Stat(localContentPath(loaded.Dir, ref.Body.Content.BundleSha256)); statErr == nil {
			entry.LocalCached = true
		}
		if shared != "" && safeAuthorFileName(ref.Event.Author) {
			if _, statErr := os.Stat(sharedContentPath(shared, ref.Event.Author, ref.Body.Content.BundleSha256)); statErr == nil {
				entry.SharedPresent = true
			}
		}
		result.Entries = append(result.Entries, entry)
	}
	return result, nil
}

// VerifyContentHome compares an existing home with a signed checkpoint's
// content bundle without writing anything. It decrypts the bundle, compares
// every sealed file and recomputes the v4 journal snapshot.
func VerifyContentHome(opts ContentVerifyOptions) (*ContentVerifyResult, error) {
	loaded, err := LoadNode(opts.Dir)
	if err != nil {
		return nil, err
	}
	now := opts.Now
	if now == 0 {
		now = nowMillis(time.Time{})
	}
	shared, err := resolveSharedForContent(loaded, opts.Shared)
	if err != nil {
		return nil, err
	}
	home, err := resolveContentHome(opts.Home, "verify home")
	if err != nil {
		return nil, err
	}
	view, err := loadLocalView(loaded, now)
	if err != nil {
		return nil, err
	}
	if view.empty || view.def == nil {
		return nil, journal.Dataf("node %s has no line locally; run \"lin node sync\" first", loaded.Config.ID)
	}
	checkpoint, body, ref, err := selectCheckpointContent(loaded, shared, opts.Checkpoint, opts.Bundle, now)
	if err != nil {
		return nil, err
	}
	selected, err := resolveBundleForCheckpoint(loaded, view.def, shared, checkpoint, body, ref, false)
	if err != nil {
		return nil, err
	}
	bundle, ciphertext, _, err := verifyContentBundleForCheckpoint(selected.Raw, checkpoint, body, view.def)
	if err != nil {
		return nil, err
	}
	decrypted, err := decryptContentBundle(bundle, ciphertext, loaded, view.def, checkpoint, body, ref)
	if err != nil {
		return nil, err
	}
	result := &ContentVerifyResult{
		Node:           nodeSummary(loaded, shared),
		Home:           home,
		Checkpoint:     checkpoint.ID,
		BundleSha256:   ref.BundleSha256,
		ManifestSha256: ref.ManifestSha256,
		JournalDigest:  ref.JournalDigest,
		CheckedFiles:   0,
		Mismatches:     make([]ContentMismatch, 0),
	}
	for _, file := range decrypted.Manifest.Files {
		// key-metadata.json is generated packaging: its public keys are
		// validated from the signed bundle (and re-validated on restore), while
		// its bytes differ per author/checkpoint (author, timestamp) and a
		// source home never had the file. Home verification therefore compares
		// the actual home content: journals, memory, AGENTS.md and workspace.
		if file.Kind == ContentKindKeyMetadata {
			continue
		}
		target := filepath.Join(home, filepath.FromSlash(file.Path))
		data, readErr := os.ReadFile(target)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				result.CheckedFiles++
				result.MissingFiles = append(result.MissingFiles, file.Path)
				result.Mismatches = append(result.Mismatches, ContentMismatch{Path: file.Path, Reason: "missing", ExpectedSha256: file.Sha256, ExpectedBytes: file.Bytes})
				continue
			}
			return nil, fmt.Errorf("read %s: %w", target, readErr)
		}
		result.CheckedFiles++
		actualSha := sha256Hex(data)
		if int64(len(data)) != file.Bytes || actualSha != file.Sha256 {
			// A live living-memory store is WAL-backed and may be laid out
			// differently from the VACUUM INTO snapshot sealed in the bundle.
			// For the memory file, verify the logical snapshot instead: take
			// the same consistent copy the bundle used and compare its hash.
			if file.Kind == ContentKindMemory {
				if source, _, sourceErr := resolveMemorySource(home, ""); sourceErr == nil && source != "" {
					if memory, _, snapErr := snapshotMemoryForBundle(source); snapErr == nil {
						if memory.SnapshotSha256 == file.Sha256 && memory.SnapshotBytes == file.Bytes {
							continue
						}
						actualSha = memory.SnapshotSha256
					}
				}
			}
			result.Mismatches = append(result.Mismatches, ContentMismatch{
				Path:           file.Path,
				Reason:         "content differs",
				ExpectedSha256: file.Sha256,
				ActualSha256:   actualSha,
				ExpectedBytes:  file.Bytes,
				ActualBytes:    int64(len(data)),
			})
		}
	}
	// Recompute the journal snapshot independently from the home.
	homeSnapshot, snapshotErr := SnapshotJournal(home)
	if snapshotErr != nil {
		result.JournalMatch = false
		result.Mismatches = append(result.Mismatches, ContentMismatch{Path: "sessions/", Reason: "journal snapshot failed: " + snapshotErr.Error()})
	} else {
		result.JournalMatch = journalSnapshotsEqual(homeSnapshot, &body.Journal)
		if !result.JournalMatch {
			result.Mismatches = append(result.Mismatches, ContentMismatch{
				Path:           "sessions/",
				Reason:         fmt.Sprintf("journal snapshot differs (home digest %s, sealed digest %s)", homeSnapshot.Digest, body.Journal.Digest),
				ExpectedSha256: body.Journal.Digest,
				ActualSha256:   homeSnapshot.Digest,
			})
			expected := make(map[string]JournalFile, len(body.Journal.Files))
			for _, file := range body.Journal.Files {
				expected[file.Path] = file
			}
			actual := make(map[string]JournalFile, len(homeSnapshot.Files))
			for _, file := range homeSnapshot.Files {
				actual[file.Path] = file
				if _, present := expected[file.Path]; !present {
					result.ExtraFiles = append(result.ExtraFiles, "sessions/"+file.Path)
				}
			}
			for _, file := range body.Journal.Files {
				if _, present := actual[file.Path]; !present {
					result.MissingFiles = append(result.MissingFiles, "sessions/"+file.Path)
				}
			}
		}
	}
	if decrypted.Manifest.Memory != nil {
		memoryPath := filepath.Join(home, ContentFileMemory)
		if _, statErr := os.Stat(memoryPath); statErr == nil {
			if memoryErr := validateRestoredMemory(memoryPath); memoryErr != nil {
				result.Mismatches = append(result.Mismatches, ContentMismatch{Path: ContentFileMemory, Reason: memoryErr.Error()})
			}
		}
	}
	result.OK = result.JournalMatch && len(result.Mismatches) == 0
	return result, nil
}

// RestoreContent reconstructs a working home from a signed checkpoint's content
// bundle. The bundle and every file are verified before anything is moved into
// place. An existing non-empty target requires Replace, in which case the old
// home is preserved as a sibling backup; no content is ever silently merged or
// overwritten.
func RestoreContent(opts ContentRestoreOptions) (*ContentRestoreResult, error) {
	loaded, err := LoadNode(opts.Dir)
	if err != nil {
		return nil, err
	}
	now := opts.Now
	if now == 0 {
		now = nowMillis(time.Time{})
	}
	shared, err := resolveSharedForContent(loaded, opts.Shared)
	if err != nil {
		return nil, err
	}
	out, err := resolveRestoreOut(loaded, opts.Shared, opts.Out)
	if err != nil {
		return nil, err
	}
	view, err := loadLocalView(loaded, now)
	if err != nil {
		return nil, err
	}
	if view.empty || view.def == nil {
		return nil, journal.Dataf("node %s has no line locally; run \"lin node sync\" first", loaded.Config.ID)
	}
	checkpoint, body, ref, err := selectCheckpointContent(loaded, shared, opts.Checkpoint, opts.Bundle, now)
	if err != nil {
		return nil, err
	}
	selected, err := resolveBundleForCheckpoint(loaded, view.def, shared, checkpoint, body, ref, true)
	if err != nil {
		return nil, err
	}
	bundle, ciphertext, _, err := verifyContentBundleForCheckpoint(selected.Raw, checkpoint, body, view.def)
	if err != nil {
		return nil, err
	}
	decrypted, err := decryptContentBundle(bundle, ciphertext, loaded, view.def, checkpoint, body, ref)
	if err != nil {
		return nil, err
	}

	// Refuse a non-empty target before writing anything unless --replace was
	// explicitly given.
	if info, statErr := os.Stat(out); statErr == nil {
		if !opts.Replace {
			if !info.IsDir() {
				return nil, journal.Refusalf("restore target %s exists and is not a directory; pass --replace to preserve it as a backup and restore over it", out)
			}
			entries, readErr := os.ReadDir(out)
			if readErr != nil {
				return nil, fmt.Errorf("inspect restore target %s: %w", out, readErr)
			}
			if len(entries) > 0 {
				return nil, journal.Refusalf("restore target %s is not empty; pass --replace to preserve the existing home as a backup and restore over it", out)
			}
		}
	} else if !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("stat restore target %s: %w", out, statErr)
	}

	parent := filepath.Dir(out)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, fmt.Errorf("create restore parent %s: %w", parent, err)
	}
	staging, err := os.MkdirTemp(parent, ".lin-restore-*")
	if err != nil {
		return nil, fmt.Errorf("create restore staging dir: %w", err)
	}
	moved := false
	defer func() {
		if !moved {
			_ = os.RemoveAll(staging)
		}
	}()
	if err := ensureContentFilesUnderHome(staging, decrypted.Manifest); err != nil {
		return nil, journal.Dataf("content: %v", err)
	}
	for _, file := range decrypted.Manifest.Files {
		target := filepath.Join(staging, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return nil, fmt.Errorf("create restore directory for %s: %w", file.Path, err)
		}
		data := decrypted.Files[file.Path]
		perm := os.FileMode(0o644)
		if file.Kind == ContentKindMemory {
			perm = 0o600
		}
		if err := os.WriteFile(target, data, perm); err != nil {
			return nil, fmt.Errorf("write restored file %s: %w", file.Path, err)
		}
	}

	// Verify the reconstructed bytes before moving the tree into place.
	restoredSnapshot, err := SnapshotJournal(staging)
	if err != nil {
		return nil, journal.Dataf("restored journal snapshot failed: %v", err)
	}
	if !journalSnapshotsEqual(restoredSnapshot, &body.Journal) || !journalSnapshotsEqual(restoredSnapshot, &decrypted.Manifest.Journal) {
		return nil, journal.Dataf("restored journals do not match the sealed snapshot (got %s, want %s)", restoredSnapshot.Digest, body.Journal.Digest)
	}
	if decrypted.Manifest.Memory != nil {
		if err := validateRestoredMemory(filepath.Join(staging, ContentFileMemory)); err != nil {
			return nil, journal.Dataf("restored memory database failed validation: %v", err)
		}
	}

	backup := ""
	if outInfo, statErr := os.Stat(out); statErr == nil {
		if outInfo.IsDir() {
			entries, readErr := os.ReadDir(out)
			if readErr != nil {
				return nil, fmt.Errorf("inspect restore target %s: %w", out, readErr)
			}
			if len(entries) == 0 {
				// An empty target is replaced in place; nothing to preserve.
				if err := os.Remove(out); err != nil {
					return nil, fmt.Errorf("remove empty restore target %s: %w", out, err)
				}
			}
		}
		if _, stillThere := os.Stat(out); stillThere == nil {
			backup = out + ".pre-restore-" + time.UnixMilli(now).UTC().Format("20060102T150405Z")
			for suffix := 1; ; suffix++ {
				if _, existsErr := os.Lstat(backup); os.IsNotExist(existsErr) {
					break
				}
				backup = fmt.Sprintf("%s.pre-restore-%s-%d", out, time.UnixMilli(now).UTC().Format("20060102T150405Z"), suffix)
			}
			if err := os.Rename(out, backup); err != nil {
				return nil, fmt.Errorf("preserve existing home as %s: %w", backup, err)
			}
		}
	} else if !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("stat restore target %s: %w", out, statErr)
	}
	if err := os.Rename(staging, out); err != nil {
		if backup != "" {
			_ = os.Rename(backup, out)
		}
		return nil, fmt.Errorf("move restored home into place at %s: %w", out, err)
	}
	moved = true

	result := &ContentRestoreResult{
		Node:              nodeSummary(loaded, shared),
		Out:               out,
		Backup:            backup,
		Checkpoint:        checkpoint.ID,
		Author:            checkpoint.Author,
		BundleSha256:      ref.BundleSha256,
		ManifestSha256:    ref.ManifestSha256,
		JournalDigest:     ref.JournalDigest,
		Files:             decrypted.Manifest.FileCount,
		Bytes:             decrypted.Manifest.TotalBytes,
		JournalFiles:      decrypted.Manifest.Journal.FileCount,
		JournalEvents:     decrypted.Manifest.Journal.TotalEvents,
		MemoryRestored:    decrypted.Manifest.Memory != nil,
		WorkspaceRestored: decrypted.Manifest.WorkspaceIncluded,
		Verified:          true,
		Hint:              "home restored and verified against the signed checkpoint; check with \"lin journal verify --require-complete\" and resume with \"lin chat --home <out> --session-id <id>\"",
	}
	return result, nil
}
