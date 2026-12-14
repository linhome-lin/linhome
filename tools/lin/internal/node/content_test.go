package node

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/memory"
)

const (
	m17AgentsMarker    = "M17-AGENTS-MARKER-991"
	m17WorkspaceMarker = "M17-WORKSPACE-MARKER-772"
	m17MemoryMarker    = "M17-MEMORY-MARKER-554"
)

// prepareContentHome creates a realistic lab home: a v4 journal, a
// living-memory SQLite store, AGENTS.md and a workspace file.
func prepareContentHome(t *testing.T, home string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "workspace"), 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, ContentFileAgents), []byte("# M17 lab anchors\nThis lab home carries "+m17AgentsMarker+".\n"), 0o644); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "workspace", "note.txt"), []byte("workspace note: "+m17WorkspaceMarker+"\n"), 0o644); err != nil {
		t.Fatalf("write workspace note: %v", err)
	}
	sessionID := "session-content-one"
	writeFixtureJournal(t, home, sessionID, 4)
	store, err := memory.Open(memory.Options{Path: filepath.Join(home, ContentFileMemory), ReadWrite: true})
	if err != nil {
		t.Fatalf("open fresh memory store: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := store.Write(ctx, memory.WriteOptions{
		Type:    "fact",
		Title:   "M17 lab memory anchor",
		Content: m17MemoryMarker + ": the lab line remembers encrypted content replication.",
		Space:   "hand",
	}); err != nil {
		t.Fatalf("write memory row: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close memory store: %v", err)
	}
	return sessionID
}

func readContentManifestFromShared(t *testing.T, shared, author, bundleSha string) (*ContentBundle, []byte) {
	t.Helper()
	raw, err := os.ReadFile(sharedContentPath(shared, author, bundleSha))
	if err != nil {
		t.Fatalf("read shared bundle: %v", err)
	}
	bundle, err := parseContentBundle(raw)
	if err != nil {
		t.Fatalf("parse shared bundle: %v", err)
	}
	return bundle, raw
}

func TestContentEncryptionKeyDerivationAndWrap(t *testing.T) {
	pubA, privA := testKey(t)
	pubB, privB := testKey(t)
	seedA := privA.Seed()
	seedB := privB.Seed()
	encA, err := deriveEncryptionPrivateKey(seedA)
	if err != nil {
		t.Fatalf("derive A: %v", err)
	}
	encB, err := deriveEncryptionPrivateKey(seedB)
	if err != nil {
		t.Fatalf("derive B: %v", err)
	}
	if string(encA.PublicKey().Bytes()) == string(seedA) {
		t.Fatal("X25519 public key equals the Ed25519 seed")
	}
	if _, err := deriveEncryptionPrivateKey(seedA); err != nil {
		t.Fatalf("derive A again: %v", err)
	}
	again, _ := deriveEncryptionPrivateKey(seedA)
	if string(again.PublicKey().Bytes()) != string(encA.PublicKey().Bytes()) {
		t.Fatal("encryption key derivation is not deterministic")
	}

	line := "line-" + strings.Repeat("a", 64)
	authorID := NodeID(pubA)
	recipientID := NodeID(pubB)
	contentKey := []byte("0123456789abcdef0123456789abcdef")
	sharedAuthor, err := encA.ECDH(encB.PublicKey())
	if err != nil {
		t.Fatalf("ECDH author: %v", err)
	}
	sharedRecipient, err := encB.ECDH(encA.PublicKey())
	if err != nil {
		t.Fatalf("ECDH recipient: %v", err)
	}
	if string(sharedAuthor) != string(sharedRecipient) {
		t.Fatal("ECDH shared secrets differ")
	}
	nonce, wrapped, err := sealKeyWrap(line, authorID, recipientID, sharedAuthor, contentKey)
	if err != nil {
		t.Fatalf("seal wrap: %v", err)
	}
	opened, err := openKeyWrap(line, authorID, recipientID, sharedRecipient, nonce, wrapped)
	if err != nil || string(opened) != string(contentKey) {
		t.Fatalf("open wrap: key=%q err=%v", opened, err)
	}
	// Wrong recipient/line/AAD cannot unwrap.
	if _, err := openKeyWrap(line, authorID, "node-"+strings.Repeat("0", 32), sharedRecipient, nonce, wrapped); err == nil {
		t.Fatal("wrap opened for a different recipient id")
	}
	if _, err := openKeyWrap("line-"+strings.Repeat("b", 64), authorID, recipientID, sharedRecipient, nonce, wrapped); err == nil {
		t.Fatal("wrap opened for a different line")
	}
	// Tampered wrapped key must fail.
	rawWrapped, _ := base64.StdEncoding.DecodeString(wrapped)
	rawWrapped[0] ^= 0x01
	if _, err := openKeyWrap(line, authorID, recipientID, sharedRecipient, nonce, base64.StdEncoding.EncodeToString(rawWrapped)); err == nil {
		t.Fatal("tampered wrap opened")
	}
	// A third node cannot derive the wrap key.
	_, privC := testKey(t)
	encC, _ := deriveEncryptionPrivateKey(privC.Seed())
	sharedC, _ := encC.ECDH(encB.PublicKey())
	if _, err := openKeyWrap(line, authorID, recipientID, sharedC, nonce, wrapped); err == nil {
		t.Fatal("unrelated node opened the wrap")
	}

	// Header/ciphertext binding: a changed header fails GCM authentication.
	key, encNonce, err := newContentKeyAndNonce()
	if err != nil {
		t.Fatalf("new key: %v", err)
	}
	aad := contentAAD([]byte("header-one"))
	ciphertext, err := sealContentWithKey(key, encNonce, aad, []byte("payload"))
	if err != nil {
		t.Fatalf("seal content: %v", err)
	}
	if _, err := openContent(key, encNonce, ciphertext, contentAAD([]byte("header-two"))); err == nil {
		t.Fatal("ciphertext opened under a different header AAD")
	}
	if plain, err := openContent(key, encNonce, ciphertext, aad); err != nil || string(plain) != "payload" {
		t.Fatalf("open content: %q %v", plain, err)
	}
}

func TestContentReplicateSyncRestoreAndVerify(t *testing.T) {
	const t0 int64 = 1_810_000_000_000
	_, shared, dirA, dirB, homeA := testOpsEnv(t, t0, 10*time.Second)
	sessionID := prepareContentHome(t, homeA)

	claimA, err := Claim(ClaimOptions{Dir: dirA, TTL: 10 * time.Second, Now: time.UnixMilli(t0 + 1000)})
	if err != nil || !claimA.Claimed {
		t.Fatalf("claim alpha: %v %+v", err, claimA)
	}
	homeBefore := snapshotTree(t, homeA)
	sealA, err := Checkpoint(CheckpointOptions{Dir: dirA, Home: homeA, Note: "root content seal", Replicate: true, Now: time.UnixMilli(t0 + 1500)})
	if err != nil {
		t.Fatalf("checkpoint replicate: %v", err)
	}
	if sealA.Content == nil || sealA.Checkpoint.Content == nil {
		t.Fatalf("checkpoint carries no content ref: %+v", sealA)
	}
	if sealA.Content.FormatVersion != ContentRefVersion || !isHex64(sealA.Content.BundleSha256) || !isHex64(sealA.Content.ManifestSha256) {
		t.Fatalf("content ref = %+v", sealA.Content)
	}
	if sealA.Content.JournalDigest != sealA.Checkpoint.JournalDigest || !sealA.Content.MemoryIncluded || !sealA.Content.WorkspaceIncluded {
		t.Fatalf("content ref does not bind journal/memory/workspace: %+v", sealA.Content)
	}
	// Sealing content must not mutate the home.
	if after := snapshotTree(t, homeA); !sameTree(homeBefore, after) {
		t.Fatalf("checkpoint --replicate modified the home\nbefore=%v\nafter=%v", homeBefore, after)
	}

	// Shared transport holds only ciphertext + signed public header. No marker,
	// no memory/workspace plaintext, no node key seed may appear anywhere.
	keyData, err := os.ReadFile(filepath.Join(dirA, NodeKeyFile))
	if err != nil {
		t.Fatalf("read node key: %v", err)
	}
	seedText := strings.TrimSpace(string(keyData))
	sharedFiles := snapshotTree(t, shared)
	if _, leaked := sharedFiles[NodeKeyFile]; leaked {
		t.Fatal("node.key entered the shared transport")
	}
	err = filepath.Walk(shared, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for _, marker := range []string{m17AgentsMarker, m17WorkspaceMarker, m17MemoryMarker, seedText, "lin-content-key"} {
			if strings.Contains(string(data), marker) {
				t.Errorf("plaintext %q leaked into shared transport file %s", marker, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan shared transport: %v", err)
	}

	// Bravo syncs: it pulls the signed checkpoint and caches the verified bundle.
	syncB, err := Sync(SyncOptions{Dir: dirB, Now: time.UnixMilli(t0 + 2000)})
	if err != nil {
		t.Fatalf("bravo sync: %v", err)
	}
	if syncB.Status.Head == nil || syncB.Status.Head.Event != sealA.Event || syncB.Status.Head.Content == nil {
		t.Fatalf("bravo head = %+v", syncB.Status.Head)
	}
	if len(syncB.PulledContent) != 1 || syncB.PulledContent[0] != dirAOwnerID(t, dirA)+":"+sealA.Content.BundleSha256 {
		t.Fatalf("bravo pulled content = %v", syncB.PulledContent)
	}
	if _, err := os.Stat(localContentPath(dirB, sealA.Content.BundleSha256)); err != nil {
		t.Fatalf("bravo did not cache the bundle: %v", err)
	}

	list, err := ListContent(ContentListOptions{Dir: dirB, Now: t0 + 2000})
	if err != nil {
		t.Fatalf("content list: %v", err)
	}
	if len(list.Entries) != 1 || !list.Entries[0].Head || !list.Entries[0].LocalCached || !list.Entries[0].SharedPresent {
		t.Fatalf("content list = %+v", list.Entries)
	}

	// A fresh node reconstructs a working home from the bundle.
	homeB := filepath.Join(filepath.Dir(homeA), "home-bravo")
	restore, err := RestoreContent(ContentRestoreOptions{Dir: dirB, Out: homeB, Now: t0 + 2500})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if !restore.Verified || !restore.MemoryRestored || !restore.WorkspaceRestored || restore.Backup != "" {
		t.Fatalf("restore result = %+v", restore)
	}
	if restore.Checkpoint != sealA.Event || restore.JournalDigest != sealA.Checkpoint.JournalDigest || restore.BundleSha256 != sealA.Content.BundleSha256 {
		t.Fatalf("restore binding = %+v", restore)
	}
	if restore.Files != sealA.Content.FileCount || restore.Bytes != sealA.Content.TotalBytes {
		t.Fatalf("restore counts = %d/%d, want %d/%d", restore.Files, restore.Bytes, sealA.Content.FileCount, sealA.Content.TotalBytes)
	}

	// The restored journal bytes and workspace/anchors match the source.
	for _, relative := range []string{
		"AGENTS.md",
		"workspace/note.txt",
		"sessions/" + testProject + "/" + sessionID + "/" + journal.LogFilename,
	} {
		source, err := os.ReadFile(filepath.Join(homeA, filepath.FromSlash(relative)))
		if err != nil {
			t.Fatalf("read source %s: %v", relative, err)
		}
		restored, err := os.ReadFile(filepath.Join(homeB, filepath.FromSlash(relative)))
		if err != nil {
			t.Fatalf("read restored %s: %v", relative, err)
		}
		if string(source) != string(restored) {
			t.Fatalf("restored %s differs from source", relative)
		}
	}
	// The restored living-memory store opens and returns the sealed row.
	store, err := memory.Open(memory.Options{Path: filepath.Join(homeB, ContentFileMemory)})
	if err != nil {
		t.Fatalf("open restored memory store: %v", err)
	}
	results, err := store.Search(context.Background(), memory.SearchOptions{Query: m17MemoryMarker, Space: "hand", Limit: 5})
	if err != nil {
		store.Close()
		t.Fatalf("search restored memory: %v", err)
	}
	if len(results.Hits) == 0 {
		store.Close()
		t.Fatalf("restored memory search found no hit for %s", m17MemoryMarker)
	}
	store.Close()

	// key-metadata.json carries public keys/fingerprints only.
	metadataData, err := os.ReadFile(filepath.Join(homeB, ContentFileKeyMetadata))
	if err != nil {
		t.Fatalf("read restored key metadata: %v", err)
	}
	if strings.Contains(string(metadataData), seedText) {
		t.Fatal("private seed leaked into key-metadata.json")
	}
	var metadata KeyMetadata
	if err := json.Unmarshal(metadataData, &metadata); err != nil {
		t.Fatalf("parse key metadata: %v", err)
	}
	if metadata.Format != KeyMetadataFormat || len(metadata.AuthorizedNodes) != 2 || metadata.Author.ID != dirAOwnerID(t, dirA) {
		t.Fatalf("key metadata = %+v", metadata)
	}

	// Verify: both the original home and the restored home match the checkpoint.
	for _, testCase := range []struct {
		name string
		home string
	}{
		{"source home", homeA},
		{"restored home", homeB},
	} {
		verify, err := VerifyContentHome(ContentVerifyOptions{Dir: dirB, Home: testCase.home, Now: t0 + 3000})
		if err != nil {
			t.Fatalf("verify %s: %v", testCase.name, err)
		}
		if !verify.OK || !verify.JournalMatch || len(verify.Mismatches) != 0 {
			t.Fatalf("verify %s = %+v", testCase.name, verify)
		}
	}

	// A modified restored file is detected, and the journal snapshot mismatch
	// from an extra session is detected too.
	if err := os.WriteFile(filepath.Join(homeB, "workspace", "note.txt"), []byte("tampered"), 0o644); err != nil {
		t.Fatalf("tamper restored workspace: %v", err)
	}
	writeFixtureJournal(t, homeB, "session-extra", 2)
	verifyBad, err := VerifyContentHome(ContentVerifyOptions{Dir: dirB, Home: homeB, Now: t0 + 3500})
	if err != nil {
		t.Fatalf("verify tampered: %v", err)
	}
	if verifyBad.OK || verifyBad.JournalMatch || len(verifyBad.Mismatches) < 2 {
		t.Fatalf("tampered verify = %+v", verifyBad)
	}

	// A source home with no key-metadata.json is still a valid match.
	if verifyA, err := VerifyContentHome(ContentVerifyOptions{Dir: dirB, Home: homeA, Now: t0 + 3500}); err != nil || !verifyA.OK {
		t.Fatalf("verify source home: %+v %v", verifyA, err)
	}
}

func dirAOwnerID(t *testing.T, dirA string) string {
	t.Helper()
	loaded, err := LoadNode(dirA)
	if err != nil {
		t.Fatalf("load node %s: %v", dirA, err)
	}
	return loaded.Config.ID
}

func sameTree(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	return true
}

func TestContentRestoreNoSilentOverwrite(t *testing.T) {
	const t0 int64 = 1_820_000_000_000
	root, shared, dirA, dirB, homeA := testOpsEnv(t, t0, 10*time.Second)
	_ = root
	prepareContentHome(t, homeA)
	if _, err := Claim(ClaimOptions{Dir: dirA, TTL: 10 * time.Second, Now: time.UnixMilli(t0 + 1000)}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	seal, err := Checkpoint(CheckpointOptions{Dir: dirA, Home: homeA, Replicate: true, Now: time.UnixMilli(t0 + 1500)})
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if _, err := Sync(SyncOptions{Dir: dirB, Now: time.UnixMilli(t0 + 2000)}); err != nil {
		t.Fatalf("sync bravo: %v", err)
	}
	_ = shared
	out := filepath.Join(filepath.Dir(homeA), "home-restore-overwrite")
	if _, err := RestoreContent(ContentRestoreOptions{Dir: dirB, Out: out, Now: t0 + 2500}); err != nil {
		t.Fatalf("first restore: %v", err)
	}
	// Modify the restored home: a second restore must refuse without --replace.
	marker := filepath.Join(out, "workspace", "note.txt")
	if err := os.WriteFile(marker, []byte("local change that must not vanish"), 0o644); err != nil {
		t.Fatalf("modify restored home: %v", err)
	}
	if _, err := RestoreContent(ContentRestoreOptions{Dir: dirB, Out: out, Now: t0 + 3000}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("restore over non-empty home: err=%v, want refusal", err)
	}
	if data, _ := os.ReadFile(marker); string(data) != "local change that must not vanish" {
		t.Fatal("refused restore modified the existing home")
	}
	// With --replace the previous home is preserved as a backup.
	replaced, err := RestoreContent(ContentRestoreOptions{Dir: dirB, Out: out, Replace: true, Now: t0 + 3500})
	if err != nil {
		t.Fatalf("replace restore: %v", err)
	}
	if replaced.Backup == "" {
		t.Fatal("replace restore did not preserve a backup")
	}
	backupData, err := os.ReadFile(filepath.Join(replaced.Backup, "workspace", "note.txt"))
	if err != nil || string(backupData) != "local change that must not vanish" {
		t.Fatalf("backup missing local change: %q %v", backupData, err)
	}
	restoredData, _ := os.ReadFile(marker)
	if !strings.Contains(string(restoredData), m17WorkspaceMarker) {
		t.Fatalf("replaced home workspace = %q", restoredData)
	}
	// An empty existing target is replaced without creating a backup.
	emptyOut := filepath.Join(filepath.Dir(homeA), "home-empty-target")
	if err := os.MkdirAll(emptyOut, 0o755); err != nil {
		t.Fatalf("mkdir empty target: %v", err)
	}
	emptyRestore, err := RestoreContent(ContentRestoreOptions{Dir: dirB, Out: emptyOut, Now: t0 + 4000})
	if err != nil || emptyRestore.Backup != "" {
		t.Fatalf("empty target restore = %+v err=%v", emptyRestore, err)
	}
	if emptyRestore.Checkpoint != seal.Event {
		t.Fatalf("empty target checkpoint = %q", emptyRestore.Checkpoint)
	}
}

func TestContentNoWorkspaceExclusion(t *testing.T) {
	const t0 int64 = 1_825_000_000_000
	_, shared, dirA, dirB, homeA := testOpsEnv(t, t0, 10*time.Second)
	prepareContentHome(t, homeA)
	if _, err := Claim(ClaimOptions{Dir: dirA, TTL: 10 * time.Second, Now: time.UnixMilli(t0 + 1000)}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	seal, err := Checkpoint(CheckpointOptions{Dir: dirA, Home: homeA, Replicate: true, NoWorkspace: true, Now: time.UnixMilli(t0 + 1500)})
	if err != nil {
		t.Fatalf("checkpoint without workspace: %v", err)
	}
	if seal.Content == nil || seal.Content.WorkspaceIncluded {
		t.Fatalf("no-workspace content ref = %+v", seal.Content)
	}
	if _, err := Sync(SyncOptions{Dir: dirB, Now: time.UnixMilli(t0 + 2000)}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	// Inspect the bundle: it must carry no workspace/ entry.
	bundle, raw := readContentManifestFromShared(t, shared, dirAOwnerID(t, dirA), seal.Content.BundleSha256)
	if bundle == nil || len(raw) == 0 {
		t.Fatal("cannot read shared bundle")
	}
	homeB := filepath.Join(filepath.Dir(homeA), "home-bravo-noworkspace")
	restored, err := RestoreContent(ContentRestoreOptions{Dir: dirB, Out: homeB, Now: t0 + 2500})
	if err != nil || restored.WorkspaceRestored || !restored.Verified {
		t.Fatalf("no-workspace restore = %+v err=%v", restored, err)
	}
	if _, err := os.Stat(filepath.Join(homeB, "workspace")); !os.IsNotExist(err) {
		t.Fatalf("no-workspace restore created a workspace: %v", err)
	}
	// The source home still has its workspace; verify ignores extra local files
	// and checks the sealed content (journal, memory, AGENTS.md).
	if verify, err := VerifyContentHome(ContentVerifyOptions{Dir: dirB, Home: homeA, Now: t0 + 3000}); err != nil || !verify.OK {
		t.Fatalf("verify source home with excluded workspace = %+v err=%v", verify, err)
	}
	// The bundle's manifest lists no workspace file.
	loadedB, err := LoadNode(dirB)
	if err != nil {
		t.Fatalf("load bravo: %v", err)
	}
	viewB, err := loadLocalView(loadedB, t0+3000)
	if err != nil {
		t.Fatalf("local view: %v", err)
	}
	checkpoint, body, ref, err := selectCheckpointContent(loadedB, shared, "", "", t0+3000)
	if err != nil {
		t.Fatalf("select content: %v", err)
	}
	selectedBundle, err := resolveBundleForCheckpoint(loadedB, viewB.def, shared, checkpoint, body, ref, false)
	if err != nil {
		t.Fatalf("resolve bundle: %v", err)
	}
	parsed, ciphertext, _, err := verifyContentBundleForCheckpoint(selectedBundle.Raw, checkpoint, body, viewB.def)
	if err != nil {
		t.Fatalf("verify bundle: %v", err)
	}
	decrypted, err := decryptContentBundle(parsed, ciphertext, loadedB, viewB.def, checkpoint, body, ref)
	if err != nil {
		t.Fatalf("decrypt bundle: %v", err)
	}
	for _, file := range decrypted.Manifest.Files {
		if file.Kind == ContentKindWorkspace || strings.HasPrefix(file.Path, "workspace/") {
			t.Fatalf("no-workspace bundle contains workspace file %q", file.Path)
		}
	}
}

func TestContentTamperMissingAndCacheRepair(t *testing.T) {
	const t0 int64 = 1_830_000_000_000
	_, shared, dirA, dirB, homeA := testOpsEnv(t, t0, 10*time.Second)
	prepareContentHome(t, homeA)
	if _, err := Claim(ClaimOptions{Dir: dirA, TTL: 10 * time.Second, Now: time.UnixMilli(t0 + 1000)}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	seal, err := Checkpoint(CheckpointOptions{Dir: dirA, Home: homeA, Replicate: true, Now: time.UnixMilli(t0 + 1500)})
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	authorID := dirAOwnerID(t, dirA)
	sharedBundle := sharedContentPath(shared, authorID, seal.Content.BundleSha256)
	original, err := os.ReadFile(sharedBundle)
	if err != nil {
		t.Fatalf("read shared bundle: %v", err)
	}

	// Tamper the shared bundle before bravo ever sees it: sync must reject it
	// and must not cache a bad bundle.
	tampered := append([]byte(nil), original...)
	tampered[len(tampered)-10] ^= 0x01
	if err := os.WriteFile(sharedBundle, tampered, 0o644); err != nil {
		t.Fatalf("write tampered shared bundle: %v", err)
	}
	_, syncErr := Sync(SyncOptions{Dir: dirB, Now: time.UnixMilli(t0 + 2000)})
	if syncErr == nil || !strings.Contains(syncErr.Error(), "content bundle") {
		t.Fatalf("sync with tampered bundle: err=%v", syncErr)
	}
	if _, statErr := os.Stat(localContentPath(dirB, seal.Content.BundleSha256)); !os.IsNotExist(statErr) {
		t.Fatalf("sync cached a tampered bundle: %v", statErr)
	}

	// Delete the shared bundle: bravo has no local copy, so sync reports the
	// content gap and fails closed; claim is refused as well.
	if err := os.Remove(sharedBundle); err != nil {
		t.Fatalf("remove shared bundle: %v", err)
	}
	gap, gapErr := Sync(SyncOptions{Dir: dirB, Now: time.UnixMilli(t0 + 2100)})
	if gapErr == nil || gap == nil || len(gap.MissingContent) != 1 {
		t.Fatalf("sync with missing bundle: result=%+v err=%v", gap, gapErr)
	}
	if _, claimErr := Claim(ClaimOptions{Dir: dirB, TTL: 5 * time.Second, Now: time.UnixMilli(t0 + 12000)}); claimErr == nil || !strings.Contains(claimErr.Error(), "content is incomplete") {
		t.Fatalf("claim with missing content: err=%v", claimErr)
	}

	// Restore the old (valid) transport copy: bravo syncs and caches it.
	if err := os.WriteFile(sharedBundle, original, 0o644); err != nil {
		t.Fatalf("restore shared bundle: %v", err)
	}
	repaired, err := Sync(SyncOptions{Dir: dirB, Now: time.UnixMilli(t0 + 2200)})
	if err != nil || len(repaired.PulledContent) != 1 {
		t.Fatalf("sync after transport repair: result=%+v err=%v", repaired, err)
	}

	// If the shared bundle is lost again, bravo's verified local cache mirrors
	// it back to the transport.
	if err := os.Remove(sharedBundle); err != nil {
		t.Fatalf("remove shared bundle again: %v", err)
	}
	mirrored, err := Sync(SyncOptions{Dir: dirB, Now: time.UnixMilli(t0 + 2300)})
	if err != nil || len(mirrored.MirroredContent) != 1 {
		t.Fatalf("sync mirror from local cache: result=%+v err=%v", mirrored, err)
	}
	if _, err := os.Stat(sharedBundle); err != nil {
		t.Fatalf("mirrored bundle missing from transport: %v", err)
	}

	// Corrupting bravo's local cache is refused on sync (not silently ignored).
	localPath := localContentPath(dirB, seal.Content.BundleSha256)
	localRaw, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatalf("read local cache: %v", err)
	}
	localRaw[len(localRaw)-5] ^= 0x01
	if err := os.WriteFile(localPath, localRaw, 0o600); err != nil {
		t.Fatalf("corrupt local cache: %v", err)
	}
	if _, err := Sync(SyncOptions{Dir: dirB, Now: time.UnixMilli(t0 + 2400)}); err == nil || !strings.Contains(err.Error(), "local content cache") {
		t.Fatalf("sync with corrupt local cache: err=%v", err)
	}
}

func TestContentForkPreservesBothBundlesAndRequiresExplicitChoice(t *testing.T) {
	const t0 int64 = 1_840_000_000_000
	root, shared, dirA, dirB, homeA := testOpsEnv(t, t0, 10*time.Second)
	prepareContentHome(t, homeA)
	// Bravo starts from a restored copy of alpha's home so both nodes have a
	// valid base before the partition.
	if _, err := Claim(ClaimOptions{Dir: dirA, TTL: 10 * time.Second, Now: time.UnixMilli(t0 + 1000)}); err != nil {
		t.Fatalf("claim alpha: %v", err)
	}
	seal1, err := Checkpoint(CheckpointOptions{Dir: dirA, Home: homeA, Replicate: true, Note: "root", Now: time.UnixMilli(t0 + 1500)})
	if err != nil {
		t.Fatalf("root checkpoint: %v", err)
	}
	if seal1.Content == nil || seal1.Checkpoint == nil || seal1.Checkpoint.Content == nil {
		t.Fatalf("root checkpoint lacks content binding: %+v", seal1)
	}
	if _, err := Sync(SyncOptions{Dir: dirB, Now: time.UnixMilli(t0 + 2000)}); err != nil {
		t.Fatalf("bravo sync root: %v", err)
	}
	homeB := filepath.Join(root, "home-bravo")
	if _, err := RestoreContent(ContentRestoreOptions{Dir: dirB, Out: homeB, Now: t0 + 2100}); err != nil {
		t.Fatalf("bravo restore root: %v", err)
	}

	// Partition: both nodes get an independent transport copy at C1.
	sharedA := filepath.Join(root, "shared-alpha")
	sharedB := filepath.Join(root, "shared-bravo")
	copyTree(t, shared, sharedA)
	copyTree(t, shared, sharedB)

	// Alpha writes a new journal + workspace marker and seals C2 in-term.
	writeFixtureJournal(t, homeA, "session-alpha-split", 3)
	if err := os.WriteFile(filepath.Join(homeA, "workspace", "split-alpha.txt"), []byte("alpha branch "+m17WorkspaceMarker), 0o644); err != nil {
		t.Fatalf("write alpha split file: %v", err)
	}
	seal2, err := Checkpoint(CheckpointOptions{Dir: dirA, Shared: sharedA, Home: homeA, Replicate: true, Note: "alpha split write", Now: time.UnixMilli(t0 + 3000)})
	if err != nil {
		t.Fatalf("alpha split checkpoint: %v", err)
	}

	// Bravo's lease view is stale; after alpha's TTL it claims epoch 2 and
	// writes its own journal + workspace marker, sealing C3 (sibling of C2).
	claimB, err := Claim(ClaimOptions{Dir: dirB, Shared: sharedB, TTL: 10 * time.Second, Now: time.UnixMilli(t0 + 12000)})
	if err != nil || !claimB.Claimed || claimB.Lease == nil || claimB.Lease.Epoch != 2 {
		t.Fatalf("bravo split claim: %v %+v", err, claimB)
	}
	writeFixtureJournal(t, homeB, "session-bravo-split", 4)
	if err := os.WriteFile(filepath.Join(homeB, "workspace", "split-bravo.txt"), []byte("bravo branch "+m17WorkspaceMarker), 0o644); err != nil {
		t.Fatalf("write bravo split file: %v", err)
	}
	seal3, err := Checkpoint(CheckpointOptions{Dir: dirB, Shared: sharedB, Home: homeB, Replicate: true, Note: "bravo split write", Now: time.UnixMilli(t0 + 13000)})
	if err != nil {
		t.Fatalf("bravo split checkpoint: %v", err)
	}

	// Heal: alpha syncs against bravo's transport. A fork is reported, with
	// deterministic ID and both branches/content bundles preserved.
	healA, healErr := Sync(SyncOptions{Dir: dirA, Shared: sharedB, Now: time.UnixMilli(t0 + 14000)})
	if healErr == nil || healA == nil || healA.Status.Health != "forked" {
		t.Fatalf("alpha heal sync: result=%+v err=%v", healA, healErr)
	}
	if len(healA.Status.Forks) != 1 || healA.Status.Forks[0].Kind != "checkpoint-lineage" {
		t.Fatalf("alpha forks = %+v", healA.Status.Forks)
	}
	forkA := healA.Status.Forks[0]
	if len(forkA.Branches) != 2 || forkA.Branches[0].Content == nil || forkA.Branches[1].Content == nil {
		t.Fatalf("fork branches lack content refs: %+v", forkA.Branches)
	}
	branchContent := map[string]string{}
	for _, branch := range forkA.Branches {
		branchContent[branch.Event] = branch.Content.BundleSha256
	}
	if branchContent[seal2.Event] != seal2.Content.BundleSha256 || branchContent[seal3.Event] != seal3.Content.BundleSha256 {
		t.Fatalf("fork branch content mismatch: %v", branchContent)
	}
	if forkA.Preferred != seal3.Event {
		t.Fatalf("fork preferred = %q, want the epoch-2 branch as a hint", forkA.Preferred)
	}

	// Bravo heals too; same fork ID, both bundles cached on both nodes and
	// mirrored into both transports.
	healB, healErr := Sync(SyncOptions{Dir: dirB, Shared: sharedB, Now: time.UnixMilli(t0 + 14500)})
	if healErr == nil || healB == nil || healB.Status.Health != "forked" || len(healB.Status.Forks) != 1 {
		t.Fatalf("bravo heal sync: result=%+v err=%v", healB, healErr)
	}
	if healB.Status.Forks[0].ID != forkA.ID {
		t.Fatalf("fork id differs: alpha=%s bravo=%s", forkA.ID, healB.Status.Forks[0].ID)
	}
	// Alpha's own sync mirrored its C2 bundle into bravo's transport; sync
	// bravo again so both transports hold both bundles.
	healB2, healErr := Sync(SyncOptions{Dir: dirB, Shared: sharedB, Now: time.UnixMilli(t0 + 15000)})
	if healErr == nil || healB2 == nil {
		t.Fatalf("bravo second heal sync: err=%v", healErr)
	}
	for _, bundle := range []string{seal2.Content.BundleSha256, seal3.Content.BundleSha256} {
		if _, err := os.Stat(localContentPath(dirA, bundle)); err != nil {
			t.Fatalf("alpha missing fork bundle %s: %v", bundle, err)
		}
		if _, err := os.Stat(localContentPath(dirB, bundle)); err != nil {
			t.Fatalf("bravo missing fork bundle %s: %v", bundle, err)
		}
	}
	if _, err := Sync(SyncOptions{Dir: dirA, Shared: sharedB, Now: time.UnixMilli(t0 + 15500)}); err == nil {
		t.Fatal("sync on a forked line unexpectedly succeeded")
	}

	// No silent branch choice: restore without --checkpoint is refused; each
	// branch must be selected explicitly and reconstructs its own content.
	if _, err := RestoreContent(ContentRestoreOptions{Dir: dirA, Out: filepath.Join(root, "home-silent"), Now: t0 + 16000}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("default restore on fork: err=%v, want refusal", err)
	}
	// Writes stay blocked while forked.
	if _, err := Claim(ClaimOptions{Dir: dirA, Shared: sharedB, TTL: 5 * time.Second, Now: time.UnixMilli(t0 + 16000)}); err == nil || !journal.IsData(err) {
		t.Fatalf("claim on fork: err=%v, want data/fork error", err)
	}
	restoreAlpha, err := RestoreContent(ContentRestoreOptions{Dir: dirA, Out: filepath.Join(root, "home-alpha-branch"), Checkpoint: seal2.Event, Now: t0 + 17000})
	if err != nil {
		t.Fatalf("restore alpha branch: %v", err)
	}
	if restoreAlpha.Checkpoint != seal2.Event || restoreAlpha.BundleSha256 != seal2.Content.BundleSha256 {
		t.Fatalf("alpha branch restore = %+v", restoreAlpha)
	}
	if _, err := os.Stat(filepath.Join(root, "home-alpha-branch", "workspace", "split-alpha.txt")); err != nil {
		t.Fatalf("alpha branch content missing its split file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "home-alpha-branch", "workspace", "split-bravo.txt")); !os.IsNotExist(err) {
		t.Fatalf("alpha branch content unexpectedly contains bravo's split file: %v", err)
	}
	restoreBravo, err := RestoreContent(ContentRestoreOptions{Dir: dirA, Out: filepath.Join(root, "home-bravo-branch"), Checkpoint: seal3.Event, Now: t0 + 17500})
	if err != nil {
		t.Fatalf("restore bravo branch: %v", err)
	}
	if restoreBravo.Checkpoint != seal3.Event || restoreBravo.BundleSha256 != seal3.Content.BundleSha256 {
		t.Fatalf("bravo branch restore = %+v", restoreBravo)
	}
	if _, err := os.Stat(filepath.Join(root, "home-bravo-branch", "workspace", "split-bravo.txt")); err != nil {
		t.Fatalf("bravo branch content missing its split file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "home-bravo-branch", "workspace", "split-alpha.txt")); !os.IsNotExist(err) {
		t.Fatalf("bravo branch content unexpectedly contains alpha's split file: %v", err)
	}
	// Even after both restores, the home copies remain independent; no merge.
	if _, err := os.Stat(filepath.Join(homeA, "workspace", "split-bravo.txt")); !os.IsNotExist(err) {
		t.Fatalf("sync silently merged bravo's content into alpha's home: %v", err)
	}
	if _, err := os.Stat(filepath.Join(homeB, "workspace", "split-alpha.txt")); !os.IsNotExist(err) {
		t.Fatalf("sync silently merged alpha's content into bravo's home: %v", err)
	}
}

func TestContentLegacyLineWithoutEncryptionKeysIsRefused(t *testing.T) {
	line := newTestLine(t, testT0, 1000, 500, "alpha", "bravo")
	// testLine builds a genesis without enc_public_key (M15 shape).
	dir := t.TempDir()
	loaded := &LoadedNode{
		Dir: dir,
		Config: NodeConfig{
			Version:   NodeVersion,
			ID:        line.nodes["alpha"].id,
			Name:      "alpha",
			PublicKey: PublicKeyText(line.nodes["alpha"].pub),
		},
		PrivateKey: line.nodes["alpha"].priv,
		PublicKey:  line.nodes["alpha"].pub,
	}
	if err := contentEncryptionReady(line.def, loaded); err == nil || !strings.Contains(err.Error(), "encryption public key") {
		t.Fatalf("legacy line content readiness: err=%v, want encryption-key refusal", err)
	}
}

func TestMemorySnapshotIsConsistentAndDeterministic(t *testing.T) {
	home := t.TempDir()
	prepareContentHome(t, home)
	source := filepath.Join(home, ContentFileMemory)
	first, firstData, err := snapshotMemoryForBundle(source)
	if err != nil {
		t.Fatalf("first memory snapshot: %v", err)
	}
	second, secondData, err := snapshotMemoryForBundle(source)
	if err != nil {
		t.Fatalf("second memory snapshot: %v", err)
	}
	if first.Integrity != "ok" || first.Entries < 1 || first.Mode != "sqlite-vacuum-into" {
		t.Fatalf("memory metadata = %+v", first)
	}
	if first.SnapshotSha256 != sha256Hex(firstData) || second.SnapshotSha256 != sha256Hex(secondData) {
		t.Fatal("memory snapshot hash does not match its bytes")
	}
	if first.SnapshotSha256 != second.SnapshotSha256 || string(firstData) != string(secondData) {
		t.Fatalf("memory snapshot is not deterministic: %s vs %s", first.SnapshotSha256, second.SnapshotSha256)
	}
}

func TestKeyShareSplitAndCombine(t *testing.T) {
	seed := make([]byte, ed25519.SeedSize)
	for index := range seed {
		seed[index] = byte(index*7 + 3)
	}
	for _, policy := range []struct {
		threshold, total int
	}{
		{2, 3}, {3, 5}, {2, 2},
	} {
		shares, err := splitSecret(seed, policy.threshold, policy.total)
		if err != nil {
			t.Fatalf("split %d-of-%d: %v", policy.threshold, policy.total, err)
		}
		combinations := chooseCombinations(policy.total, policy.threshold)
		for _, subset := range combinations {
			chosen := make([]keyShare, 0, policy.threshold)
			for _, position := range subset {
				chosen = append(chosen, shares[position])
			}
			reconstructed, err := combineShares(chosen)
			if err != nil {
				t.Fatalf("%d-of-%d subset %v: %v", policy.threshold, policy.total, subset, err)
			}
			if string(reconstructed) != string(seed) {
				t.Fatalf("%d-of-%d subset %v reconstructed the wrong secret", policy.threshold, policy.total, subset)
			}
		}
		// Threshold-1 shares must not determine the seed.
		if policy.threshold > 2 {
			partial := make([]keyShare, 0, policy.threshold-1)
			for index := 0; index < policy.threshold-1; index++ {
				partial = append(partial, shares[index])
			}
			reconstructed, err := combineShares(partial)
			if err == nil && string(reconstructed) == string(seed) {
				t.Fatalf("%d-of-%d: %d shares reconstructed the seed", policy.threshold, policy.total, policy.threshold-1)
			}
		}
		// Duplicate indices are refused.
		if _, err := combineShares([]keyShare{shares[0], shares[0]}); err == nil {
			t.Fatal("duplicate share indices were accepted")
		}
	}
	if _, err := splitSecret(seed, 1, 3); err == nil {
		t.Fatal("threshold 1 was accepted")
	}
	if _, err := splitSecret(seed, 4, 3); err == nil {
		t.Fatal("threshold > total was accepted")
	}
}

func TestKeyBackupRestoreAndOwnLogAdoption(t *testing.T) {
	const t0 int64 = 1_850_000_000_000
	root, shared, dirA, dirB, homeA := testOpsEnv(t, t0, 10*time.Second)
	prepareContentHome(t, homeA)
	if _, err := Claim(ClaimOptions{Dir: dirA, TTL: 10 * time.Second, Now: time.UnixMilli(t0 + 1000)}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	seal, err := Checkpoint(CheckpointOptions{Dir: dirA, Home: homeA, Replicate: true, Now: time.UnixMilli(t0 + 1500)})
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	loadedA, err := LoadNode(dirA)
	if err != nil {
		t.Fatalf("load alpha: %v", err)
	}
	originalKey, _ := os.ReadFile(filepath.Join(dirA, NodeKeyFile))
	originalSeed := strings.TrimSpace(string(originalKey))

	// Backup refuses to write shares into the shared transport or node dir.
	if _, err := BackupNodeKey(KeyBackupOptions{Dir: dirA, Out: filepath.Join(shared, "shares"), Now: time.UnixMilli(t0 + 2000)}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("backup into shared transport: err=%v, want refusal", err)
	}
	if _, err := BackupNodeKey(KeyBackupOptions{Dir: dirA, Out: filepath.Join(dirA, "shares"), Now: time.UnixMilli(t0 + 2000)}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("backup inside node dir: err=%v, want refusal", err)
	}
	sharesDir := filepath.Join(root, "key-shares")
	backup, err := BackupNodeKey(KeyBackupOptions{Dir: dirA, Out: sharesDir, Shares: 3, Threshold: 2, Now: time.UnixMilli(t0 + 2000)})
	if err != nil {
		t.Fatalf("key backup: %v", err)
	}
	if backup.Threshold != 2 || backup.Total != 3 || len(backup.Files) != 3 {
		t.Fatalf("backup result = %+v", backup)
	}
	// Shares must not contain the seed or the private key.
	for _, name := range backup.Files {
		data, err := os.ReadFile(filepath.Join(sharesDir, name))
		if err != nil {
			t.Fatalf("read share: %v", err)
		}
		if strings.Contains(string(data), originalSeed) {
			t.Fatalf("share %s contains the private seed", name)
		}
	}
	// Simulate total node-directory loss: move it aside.
	lostDir := filepath.Join(root, "node-alpha-lost")
	if err := os.Rename(dirA, lostDir); err != nil {
		t.Fatalf("move lost node: %v", err)
	}
	// One share is not enough.
	restoredDir := filepath.Join(root, "node-alpha-restored")
	if _, err := RestoreNodeKey(KeyRestoreOptions{Dir: restoredDir, Shared: shared, Shares: []string{filepath.Join(sharesDir, "key-share-1-of-3.json")}, Now: time.UnixMilli(t0 + 3000)}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("restore with one share: err=%v, want refusal", err)
	}
	// Any two of three reconstruct the node.
	restored, err := RestoreNodeKey(KeyRestoreOptions{
		Dir:    restoredDir,
		Shared: shared,
		Shares: []string{filepath.Join(sharesDir, "key-share-1-of-3.json"), filepath.Join(sharesDir, "key-share-3-of-3.json")},
		Now:    time.UnixMilli(t0 + 3100),
	})
	if err != nil {
		t.Fatalf("key restore: %v", err)
	}
	if restored.Node.ID != loadedA.Config.ID || restored.PublicKey != loadedA.Config.PublicKey || restored.EncPublicKey != loadedA.Config.EncPublicKey {
		t.Fatalf("restored identity = %+v", restored)
	}
	if !restored.AdoptOwnLog {
		t.Fatal("restored node does not enable own-log adoption")
	}
	restoredKey, _ := os.ReadFile(filepath.Join(restoredDir, NodeKeyFile))
	if strings.TrimSpace(string(restoredKey)) != originalSeed {
		t.Fatal("restored node.key differs from the original seed")
	}
	// The next sync adopts the verified own log from the transport once.
	syncRestored, err := Sync(SyncOptions{Dir: restoredDir, Now: time.UnixMilli(t0 + 4000)})
	if err != nil {
		t.Fatalf("sync restored node: %v", err)
	}
	if syncRestored.AdoptedOwnEvents != 3 || syncRestored.Status.Health != "ok" || syncRestored.Status.Events != 3 {
		t.Fatalf("restored sync = %+v", syncRestored)
	}
	if syncRestored.Status.Head == nil || syncRestored.Status.Head.Event != seal.Event {
		t.Fatalf("restored head = %+v", syncRestored.Status.Head)
	}
	reloaded, err := LoadNode(restoredDir)
	if err != nil || reloaded.Config.AdoptOwnLog {
		t.Fatalf("adopt flag after sync = %+v err=%v", reloaded, err)
	}
	// Repeated sync is a normal no-adoption sync.
	again, err := Sync(SyncOptions{Dir: restoredDir, Now: time.UnixMilli(t0 + 4100)})
	if err != nil || again.AdoptedOwnEvents != 0 {
		t.Fatalf("second sync after recovery = %+v err=%v", again, err)
	}
	// The recovered node can restore the home content (its key decrypts the
	// bundle addressed to it).
	recoveredHome := filepath.Join(root, "home-recovered-alpha")
	contentRestore, err := RestoreContent(ContentRestoreOptions{Dir: restoredDir, Out: recoveredHome, Now: t0 + 5000})
	if err != nil {
		t.Fatalf("restore content through recovered node: %v", err)
	}
	if !contentRestore.Verified || contentRestore.BundleSha256 != seal.Content.BundleSha256 {
		t.Fatalf("recovered content restore = %+v", contentRestore)
	}

	// A tampered share checksum is refused; two shares from different backups
	// do not silently combine.
	sharePath := filepath.Join(sharesDir, "key-share-2-of-3.json")
	shareData, _ := os.ReadFile(sharePath)
	tampered := strings.Replace(string(shareData), `"index": 2`, `"index": 2`, 1)
	var parsedKeyShare KeyShare
	_ = json.Unmarshal([]byte(tampered), &parsedKeyShare)
	parsedKeyShare.Share = strings.Repeat("0", 64)
	tamperedBytes, _ := json.Marshal(parsedKeyShare)
	if err := os.WriteFile(sharePath+".bad", tamperedBytes, 0o600); err != nil {
		t.Fatalf("write bad share: %v", err)
	}
	if _, err := RestoreNodeKey(KeyRestoreOptions{Dir: filepath.Join(root, "node-bad-share"), Shared: shared, Shares: []string{filepath.Join(sharesDir, "key-share-1-of-3.json"), sharePath + ".bad"}, Now: time.UnixMilli(t0 + 6000)}); err == nil {
		t.Fatal("tampered share was accepted")
	}

	// Wrong node: bravo's shares cannot restore alpha's identity (checksums and
	// public identity disagree), and a share from another node is refused.
	otherShares := filepath.Join(root, "bravo-shares")
	if _, err := BackupNodeKey(KeyBackupOptions{Dir: dirB, Out: otherShares, Shares: 3, Threshold: 2, Now: time.UnixMilli(t0 + 7000)}); err != nil {
		t.Fatalf("bravo backup: %v", err)
	}
	if _, err := RestoreNodeKey(KeyRestoreOptions{Dir: filepath.Join(root, "node-mixed"), Shared: shared, Shares: []string{filepath.Join(sharesDir, "key-share-1-of-3.json"), filepath.Join(otherShares, "key-share-2-of-3.json")}, Now: time.UnixMilli(t0 + 7100)}); err == nil {
		t.Fatal("mixed shares from different nodes were accepted")
	}
}
