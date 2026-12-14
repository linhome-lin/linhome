package node

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// decryptedContent is a verified, decrypted bundle payload.
type decryptedContent struct {
	Bundle   *ContentBundle
	Manifest *ContentManifest
	Files    map[string][]byte
	Ref      *ContentRef
}

// buildContentBundle encrypts a content payload once for every authorized node
// and signs the header. The returned bytes are the exact transport object; the
// returned ContentRef goes into the signed checkpoint and binds the bundle's
// raw SHA-256, manifest hash and journal digest.
func buildContentBundle(def *LineDef, loaded *LoadedNode, payload *contentPayload, epoch int64, lease, prevCheckpoint string, createdAt int64) ([]byte, *ContentRef, *ContentHeader, error) {
	if err := contentEncryptionReady(def, loaded); err != nil {
		return nil, nil, nil, err
	}
	if payload == nil {
		return nil, nil, nil, fmt.Errorf("content: payload is missing")
	}
	if createdAt <= 0 {
		return nil, nil, nil, fmt.Errorf("content: createdAt must be positive")
	}
	contentKey, nonce, err := newContentKeyAndNonce()
	if err != nil {
		return nil, nil, nil, err
	}
	records := append([]NodeRecord(nil), def.Nodes...)
	sort.Slice(records, func(left, right int) bool { return records[left].ID < records[right].ID })
	recipients := make([]ContentRecipient, 0, len(records))
	for _, record := range records {
		recipientKey, parseErr := parseEncPublicKey(record.EncPublicKey)
		if parseErr != nil {
			return nil, nil, nil, journal.Dataf("content: recipient %s encryption key: %v", record.ID, parseErr)
		}
		sharedSecret, ecdhErr := loaded.EncPrivateKey.ECDH(recipientKey)
		if ecdhErr != nil {
			return nil, nil, nil, fmt.Errorf("content: X25519 with recipient %s: %w", record.ID, ecdhErr)
		}
		wrapNonce, wrapped, wrapErr := sealKeyWrap(def.ID, loaded.Config.ID, record.ID, sharedSecret, contentKey)
		if wrapErr != nil {
			return nil, nil, nil, wrapErr
		}
		recipients = append(recipients, ContentRecipient{
			Node:         record.ID,
			EncPublicKey: record.EncPublicKey,
			Nonce:        wrapNonce,
			WrappedKey:   wrapped,
		})
	}
	header := ContentHeader{
		Format:             ContentBundleFormat,
		Version:            ContentBundleVersion,
		Line:               def.ID,
		LineName:           def.Body.Name,
		Author:             loaded.Config.ID,
		AuthorName:         loaded.Config.Name,
		AuthorPublicKey:    loaded.Config.PublicKey,
		AuthorEncPublicKey: loaded.Config.EncPublicKey,
		Epoch:              epoch,
		Lease:              lease,
		PrevCheckpoint:     prevCheckpoint,
		CreatedAt:          createdAt,
		JournalDigest:      payload.Manifest.Journal.Digest,
		JournalFiles:       payload.Manifest.Journal.FileCount,
		JournalBytes:       payload.Manifest.Journal.TotalBytes,
		JournalEvents:      payload.Manifest.Journal.TotalEvents,
		ManifestSha256:     payload.ManifestSha256,
		FileCount:          payload.Manifest.FileCount,
		TotalBytes:         payload.Manifest.TotalBytes,
		MemoryIncluded:     payload.Manifest.Memory != nil,
		WorkspaceIncluded:  payload.Manifest.WorkspaceIncluded,
		Cipher:             ContentCipherAESGCM,
		Nonce:              base64.StdEncoding.EncodeToString(nonce),
		Recipients:         recipients,
	}
	headerBytes, err := contentHeaderBytes(&header)
	if err != nil {
		return nil, nil, nil, err
	}
	ciphertext, err := sealContentWithKey(contentKey, nonce, contentAAD(headerBytes), payload.TarBytes)
	if err != nil {
		return nil, nil, nil, err
	}
	signature := ed25519.Sign(loaded.PrivateKey, contentBundleSigningBytes(headerBytes, ciphertext))
	envelope := ContentBundle{
		Header:     header,
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
		Signature:  base64.StdEncoding.EncodeToString(signature),
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("content: encode bundle: %w", err)
	}
	canonical, err := canonicalJSON(raw)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("content: canonicalize bundle: %w", err)
	}
	bundleBytes := append(canonical, '\n')
	ref := &ContentRef{
		FormatVersion:     ContentRefVersion,
		BundleSha256:      sha256Hex(bundleBytes),
		ManifestSha256:    payload.ManifestSha256,
		JournalDigest:     payload.Manifest.Journal.Digest,
		FileCount:         payload.Manifest.FileCount,
		TotalBytes:        payload.Manifest.TotalBytes,
		MemoryIncluded:    payload.Manifest.Memory != nil,
		WorkspaceIncluded: payload.Manifest.WorkspaceIncluded,
	}
	return bundleBytes, ref, &header, nil
}

// parseContentBundle decodes a bundle envelope strictly.
func parseContentBundle(raw []byte) (*ContentBundle, error) {
	var bundle ContentBundle
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&bundle); err != nil {
		return nil, journal.Dataf("content bundle is malformed: %v", err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return nil, journal.Dataf("content bundle is malformed: %v", err)
	}
	if bundle.Header.Format != ContentBundleFormat || bundle.Header.Version != ContentBundleVersion {
		return nil, journal.Dataf("unsupported content bundle %q version %d", bundle.Header.Format, bundle.Header.Version)
	}
	if bundle.Header.Cipher != ContentCipherAESGCM {
		return nil, journal.Dataf("unsupported content cipher %q", bundle.Header.Cipher)
	}
	if len(bundle.Header.Recipients) == 0 || len(bundle.Header.Recipients) > 256 {
		return nil, journal.Dataf("content bundle has %d recipients", len(bundle.Header.Recipients))
	}
	if _, err := base64.StdEncoding.DecodeString(bundle.Signature); err != nil {
		return nil, journal.Dataf("content bundle signature is not base64")
	}
	if _, err := base64.StdEncoding.DecodeString(bundle.Ciphertext); err != nil {
		return nil, journal.Dataf("content bundle ciphertext is not base64")
	}
	if _, err := base64.StdEncoding.DecodeString(bundle.Header.Nonce); err != nil {
		return nil, journal.Dataf("content bundle header nonce is not base64")
	}
	return &bundle, nil
}

// verifyContentBundleForCheckpoint verifies everything a node can check
// WITHOUT decrypting: raw hash equals the checkpoint reference, header binding
// to the checkpoint, author/recipient keys against genesis, Ed25519 signature
// and recipient wrap shapes. It returns the parsed bundle and the decoded
// ciphertext.
func verifyContentBundleForCheckpoint(raw []byte, checkpoint *Event, body *CheckpointBody, def *LineDef) (*ContentBundle, []byte, *ContentRef, error) {
	if checkpoint == nil || body == nil || def == nil {
		return nil, nil, nil, journal.Dataf("content: checkpoint or line definition is missing")
	}
	if body.Content == nil {
		return nil, nil, nil, journal.Dataf("checkpoint %s carries no content reference", shortID(checkpoint.ID))
	}
	ref := body.Content
	if err := ValidateContentRef(ref, &body.Journal); err != nil {
		return nil, nil, nil, journal.Dataf("content: %v", err)
	}
	rawSha := sha256Hex(raw)
	if rawSha != ref.BundleSha256 {
		return nil, nil, nil, journal.Dataf("content bundle hash %s does not match the checkpoint reference %s", rawSha, ref.BundleSha256)
	}
	bundle, err := parseContentBundle(raw)
	if err != nil {
		return nil, nil, nil, err
	}
	header := &bundle.Header
	if header.Line != def.ID {
		return nil, nil, nil, journal.Dataf("content bundle line %s does not match line %s", header.Line, def.ID)
	}
	if header.Author != checkpoint.Author {
		return nil, nil, nil, journal.Dataf("content bundle author %s is not the checkpoint author %s", header.Author, checkpoint.Author)
	}
	authorRecord, authorized := def.NodeByID[checkpoint.Author]
	if !authorized {
		return nil, nil, nil, journal.Dataf("content bundle author %s is not authorized", checkpoint.Author)
	}
	if header.AuthorPublicKey != authorRecord.PublicKey {
		return nil, nil, nil, journal.Dataf("content bundle author public key does not match genesis for %s", checkpoint.Author)
	}
	if authorRecord.EncPublicKey == "" || header.AuthorEncPublicKey != authorRecord.EncPublicKey {
		return nil, nil, nil, journal.Dataf("content bundle author encryption key does not match genesis for %s", checkpoint.Author)
	}
	if header.CreatedAt != checkpoint.Ts {
		return nil, nil, nil, journal.Dataf("content bundle created_at %d does not match checkpoint timestamp %d", header.CreatedAt, checkpoint.Ts)
	}
	if header.Epoch != body.Epoch || header.Lease != body.Lease || header.PrevCheckpoint != body.PrevCheckpoint {
		return nil, nil, nil, journal.Dataf("content bundle lease/epoch/parent binding does not match the checkpoint")
	}
	if header.JournalDigest != body.Journal.Digest || header.JournalFiles != body.Journal.FileCount || header.JournalBytes != body.Journal.TotalBytes || header.JournalEvents != body.Journal.TotalEvents {
		return nil, nil, nil, journal.Dataf("content bundle journal binding does not match the checkpoint snapshot")
	}
	if header.ManifestSha256 != ref.ManifestSha256 || header.ManifestSha256 == "" {
		return nil, nil, nil, journal.Dataf("content bundle manifest hash does not match the checkpoint reference")
	}
	if header.FileCount != ref.FileCount || header.TotalBytes != ref.TotalBytes || header.MemoryIncluded != ref.MemoryIncluded || header.WorkspaceIncluded != ref.WorkspaceIncluded {
		return nil, nil, nil, journal.Dataf("content bundle counts/flags do not match the checkpoint reference")
	}
	// Recipients must cover exactly the genesis node set, with each node's
	// genesis encryption key.
	if len(header.Recipients) != len(def.Nodes) {
		return nil, nil, nil, journal.Dataf("content bundle has %d recipients; the line has %d authorized nodes", len(header.Recipients), len(def.Nodes))
	}
	recipientSeen := make(map[string]bool, len(header.Recipients))
	for _, recipient := range header.Recipients {
		record, known := def.NodeByID[recipient.Node]
		if !known {
			return nil, nil, nil, journal.Dataf("content bundle wraps a key for unauthorized node %s", recipient.Node)
		}
		if recipientSeen[recipient.Node] {
			return nil, nil, nil, journal.Dataf("content bundle wraps more than one key for %s", recipient.Node)
		}
		recipientSeen[recipient.Node] = true
		if record.EncPublicKey == "" || recipient.EncPublicKey != record.EncPublicKey {
			return nil, nil, nil, journal.Dataf("content bundle recipient %s key does not match genesis", recipient.Node)
		}
		nonce, decodeErr := base64.StdEncoding.DecodeString(recipient.Nonce)
		if decodeErr != nil || len(nonce) != ContentNonceBytes {
			return nil, nil, nil, journal.Dataf("content bundle recipient %s has an invalid wrap nonce", recipient.Node)
		}
		wrapped, decodeErr := base64.StdEncoding.DecodeString(recipient.WrappedKey)
		if decodeErr != nil || len(wrapped) < ContentKeyBytes+16 {
			return nil, nil, nil, journal.Dataf("content bundle recipient %s has an invalid wrapped key", recipient.Node)
		}
	}
	headerBytes, err := contentHeaderBytes(header)
	if err != nil {
		return nil, nil, nil, err
	}
	signature, err := base64.StdEncoding.DecodeString(bundle.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return nil, nil, nil, journal.Dataf("content bundle signature is not a valid Ed25519 signature")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(bundle.Ciphertext)
	if err != nil {
		return nil, nil, nil, journal.Dataf("content bundle ciphertext is not base64")
	}
	authorPublicKey, err := ParsePublicKey(authorRecord.PublicKey)
	if err != nil {
		return nil, nil, nil, journal.Dataf("content bundle author public key: %v", err)
	}
	if !ed25519.Verify(authorPublicKey, contentBundleSigningBytes(headerBytes, ciphertext), signature) {
		return nil, nil, nil, journal.Dataf("content bundle signature does not verify for author %s (tampered header or ciphertext)", checkpoint.Author)
	}
	return bundle, ciphertext, ref, nil
}

// decryptContentBundle decrypts a verified bundle for this node and checks the
// decrypted manifest, files and journal snapshot against the checkpoint.
func decryptContentBundle(bundle *ContentBundle, ciphertext []byte, loaded *LoadedNode, def *LineDef, checkpoint *Event, body *CheckpointBody, ref *ContentRef) (*decryptedContent, error) {
	if bundle == nil || loaded == nil || def == nil || checkpoint == nil || body == nil || ref == nil {
		return nil, journal.Dataf("content: decrypt inputs are incomplete")
	}
	header := &bundle.Header
	if _, authorized := def.NodeByID[loaded.Config.ID]; !authorized {
		return nil, journal.Refusalf("node %s is not authorized by line %s; it has no content key wrap", loaded.Config.ID, def.ID)
	}
	var recipient *ContentRecipient
	for index := range header.Recipients {
		if header.Recipients[index].Node == loaded.Config.ID {
			recipient = &header.Recipients[index]
			break
		}
	}
	if recipient == nil {
		return nil, journal.Dataf("content bundle has no key wrap for node %s", loaded.Config.ID)
	}
	if recipient.EncPublicKey != loaded.Config.EncPublicKey {
		return nil, journal.Dataf("content bundle key wrap is addressed to a different encryption key for node %s", loaded.Config.ID)
	}
	authorKey, err := parseEncPublicKey(header.AuthorEncPublicKey)
	if err != nil {
		return nil, journal.Dataf("content bundle author encryption key: %v", err)
	}
	sharedSecret, err := loaded.EncPrivateKey.ECDH(authorKey)
	if err != nil {
		return nil, journal.Dataf("content: X25519 with author: %v", err)
	}
	contentKey, err := openKeyWrap(def.ID, header.Author, loaded.Config.ID, sharedSecret, recipient.Nonce, recipient.WrappedKey)
	if err != nil {
		return nil, journal.Dataf("%v", err)
	}
	headerBytes, err := contentHeaderBytes(header)
	if err != nil {
		return nil, err
	}
	nonce, err := base64.StdEncoding.DecodeString(header.Nonce)
	if err != nil || len(nonce) != ContentNonceBytes {
		return nil, journal.Dataf("content bundle header nonce is invalid")
	}
	tarBytes, err := openContent(contentKey, nonce, ciphertext, contentAAD(headerBytes))
	if err != nil {
		return nil, journal.Dataf("%v", err)
	}
	manifest, files, err := parseContentTar(tarBytes, header.ManifestSha256)
	if err != nil {
		return nil, err
	}
	if manifest.Line != def.ID || manifest.Author != checkpoint.Author {
		return nil, journal.Dataf("manifest line/author does not match the checkpoint")
	}
	if manifest.CreatedAt != checkpoint.Ts {
		return nil, journal.Dataf("manifest created_at %d does not match checkpoint timestamp %d", manifest.CreatedAt, checkpoint.Ts)
	}
	if !journalSnapshotsEqual(&manifest.Journal, &body.Journal) {
		return nil, journal.Dataf("manifest journal snapshot does not match the checkpoint snapshot")
	}
	if manifest.FileCount != ref.FileCount || manifest.TotalBytes != ref.TotalBytes {
		return nil, journal.Dataf("manifest counts do not match the checkpoint content reference")
	}
	if (manifest.Memory != nil) != ref.MemoryIncluded || manifest.WorkspaceIncluded != ref.WorkspaceIncluded {
		return nil, journal.Dataf("manifest memory/workspace flags do not match the checkpoint content reference")
	}
	if manifest.Journal.Digest != ref.JournalDigest {
		return nil, journal.Dataf("manifest journal digest does not match the checkpoint content reference")
	}
	metadataData, present := files[ContentFileKeyMetadata]
	if !present {
		return nil, journal.Dataf("manifest is missing %s", ContentFileKeyMetadata)
	}
	if err := validateKeyMetadataFile(metadataData, def, checkpoint.Author); err != nil {
		return nil, journal.Dataf("content key metadata: %v", err)
	}
	return &decryptedContent{
		Bundle:   bundle,
		Manifest: manifest,
		Files:    files,
		Ref:      ref,
	}, nil
}

// validateKeyMetadataFile checks that key-metadata.json matches genesis and the
// author; it contains public keys only.
func validateKeyMetadataFile(data []byte, def *LineDef, author string) error {
	var metadata KeyMetadata
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&metadata); err != nil {
		return fmt.Errorf("parse key metadata: %v", err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return fmt.Errorf("parse key metadata: %v", err)
	}
	if metadata.Format != KeyMetadataFormat || metadata.Version != KeyMetadataVersion {
		return fmt.Errorf("unsupported key metadata %q version %d", metadata.Format, metadata.Version)
	}
	if metadata.Line != def.ID || metadata.Genesis != def.Genesis.ID {
		return fmt.Errorf("key metadata line/genesis does not match the line")
	}
	if metadata.Author.ID != author {
		return fmt.Errorf("key metadata author %s is not the checkpoint author %s", metadata.Author.ID, author)
	}
	if len(metadata.AuthorizedNodes) != len(def.Nodes) {
		return fmt.Errorf("key metadata lists %d nodes, genesis has %d", len(metadata.AuthorizedNodes), len(def.Nodes))
	}
	seen := make(map[string]bool, len(metadata.AuthorizedNodes))
	for _, identity := range metadata.AuthorizedNodes {
		record, known := def.NodeByID[identity.ID]
		if !known {
			return fmt.Errorf("key metadata lists unauthorized node %s", identity.ID)
		}
		if seen[identity.ID] {
			return fmt.Errorf("key metadata lists node %s twice", identity.ID)
		}
		seen[identity.ID] = true
		if identity.PublicKey != record.PublicKey || identity.EncPublicKey != record.EncPublicKey || identity.Name != record.Name {
			return fmt.Errorf("key metadata node %s does not match genesis", identity.ID)
		}
		publicKey, err := ParsePublicKey(identity.PublicKey)
		if err != nil {
			return err
		}
		if identity.Ed25519Fingerprint != "" && identity.Ed25519Fingerprint != ed25519Fingerprint(publicKey) {
			return fmt.Errorf("key metadata node %s has a mismatched signing fingerprint", identity.ID)
		}
		if identity.EncPublicKey != "" {
			encKey, err := parseEncPublicKey(identity.EncPublicKey)
			if err != nil {
				return err
			}
			if identity.EncFingerprint != "" && identity.EncFingerprint != x25519Fingerprint(encKey) {
				return fmt.Errorf("key metadata node %s has a mismatched encryption fingerprint", identity.ID)
			}
		}
	}
	if !seen[author] {
		return fmt.Errorf("key metadata does not include the author %s", author)
	}
	return nil
}

func journalSnapshotsEqual(left, right *JournalSnapshot) bool {
	if left == nil || right == nil {
		return left == right
	}
	if left.Digest != right.Digest || left.FileCount != right.FileCount || left.TotalBytes != right.TotalBytes || left.TotalEvents != right.TotalEvents {
		return false
	}
	if len(left.Files) != len(right.Files) {
		return false
	}
	for index := range left.Files {
		if left.Files[index] != right.Files[index] {
			return false
		}
	}
	return true
}

// publishContentBundle stores a built bundle in the node's local verified cache
// and in the shared transport. Content is written before the checkpoint event so
// a node that sees the checkpoint can always fetch the content.
func publishContentBundle(loaded *LoadedNode, shared string, bundleBytes []byte, ref *ContentRef) error {
	if ref == nil || sha256Hex(bundleBytes) != ref.BundleSha256 {
		return fmt.Errorf("content: bundle bytes do not match their reference")
	}
	localPath := localContentPath(loaded.Dir, ref.BundleSha256)
	if err := writeAtomic(localPath, bundleBytes, 0o600); err != nil {
		return fmt.Errorf("content: cache bundle locally: %w", err)
	}
	if err := writeAtomic(sharedContentPath(shared, loaded.Config.ID, ref.BundleSha256), bundleBytes, 0o644); err != nil {
		return fmt.Errorf("content: publish bundle to %s: %w", sharedContentRoot(shared), err)
	}
	return nil
}

// writeLocalContentCache stores a verified bundle in the node's cache.
func writeLocalContentCache(nodeDir string, bundleBytes []byte, sha string) error {
	if sha256Hex(bundleBytes) != sha {
		return journal.Dataf("content: bundle does not match its content address %s", sha)
	}
	return writeAtomic(localContentPath(nodeDir, sha), bundleBytes, 0o600)
}

// bundleFileCandidates returns the local cache path and shared transport path
// for a bundle authored by author.
func bundleFileCandidates(nodeDir, shared, author, sha string) []string {
	paths := []string{localContentPath(nodeDir, sha)}
	if shared != "" && safeAuthorFileName(author) {
		paths = append(paths, sharedContentPath(shared, author, sha))
	}
	return paths
}

// selectedBundle describes a resolved checkpoint content reference and where
// its bytes were found.
type selectedBundle struct {
	Checkpoint *Event
	Body       *CheckpointBody
	Ref        *ContentRef
	Raw        []byte
	FromLocal  bool
}

// selectCheckpointContent resolves --checkpoint/--bundle (or the unique head)
// against the node's local verified view and returns the checkpoint and its
// content reference. It never writes.
func selectCheckpointContent(loaded *LoadedNode, shared, checkpointFlag, bundleFlag string, now int64) (*Event, *CheckpointBody, *ContentRef, error) {
	view, err := loadLocalView(loaded, now)
	if err != nil {
		return nil, nil, nil, err
	}
	if view.empty || view.def == nil {
		return nil, nil, nil, journal.Dataf("node %s has no line locally; run \"lin node sync\" first", loaded.Config.ID)
	}
	refs, err := validCheckpointRefs(view.def, view.logs, view.state)
	if err != nil {
		return nil, nil, nil, err
	}
	checkpointFlag = strings.TrimSpace(checkpointFlag)
	bundleFlag = strings.TrimSpace(bundleFlag)
	var selected *validCheckpointRef
	if checkpointFlag != "" {
		for index := range refs {
			if refs[index].Event.ID == checkpointFlag {
				selected = &refs[index]
				break
			}
		}
		if selected == nil {
			return nil, nil, nil, journal.Dataf("checkpoint %s is not a valid checkpoint in the local line view (run \"lin node sync\" or inspect \"lin node status\")", checkpointFlag)
		}
	}
	if bundleFlag != "" {
		matches := make([]*validCheckpointRef, 0, 1)
		for index := range refs {
			if refs[index].Body.Content != nil && refs[index].Body.Content.BundleSha256 == bundleFlag {
				matches = append(matches, &refs[index])
			}
		}
		if len(matches) == 0 {
			return nil, nil, nil, journal.Dataf("no valid checkpoint references content bundle %s in the local line view", bundleFlag)
		}
		if len(matches) > 1 {
			return nil, nil, nil, journal.Dataf("content bundle %s is referenced by %d valid checkpoints; pass --checkpoint to choose one", bundleFlag, len(matches))
		}
		if selected != nil && selected.Event.ID != matches[0].Event.ID {
			return nil, nil, nil, journal.Dataf("--checkpoint %s and --bundle %s name different checkpoints", checkpointFlag, bundleFlag)
		}
		selected = matches[0]
	}
	if selected == nil {
		if len(refs) == 0 {
			return nil, nil, nil, journal.Dataf("the line has no valid checkpoint with replicated content; run \"lin node checkpoint --replicate\" on the active writer first")
		}
		// Default: the unique head. On a forked line there are several valid
		// checkpoints, and silently picking one would be a silent merge; make
		// the operator choose.
		heads := make([]*validCheckpointRef, 0, len(view.state.Heads))
		for _, head := range view.state.Heads {
			for index := range refs {
				if refs[index].Event.ID == head.Event {
					heads = append(heads, &refs[index])
					break
				}
			}
		}
		if len(heads) == 1 {
			selected = heads[0]
		} else if len(heads) == 0 {
			return nil, nil, nil, journal.Dataf("the line view has no checkpoint head; choose a --checkpoint")
		} else {
			events := make([]string, 0, len(heads))
			for _, head := range heads {
				if head.Body.Content != nil {
					events = append(events, head.Event.ID)
				}
			}
			if len(events) == 0 {
				return nil, nil, nil, journal.Dataf("the forked line's heads carry no content; choose a --checkpoint")
			}
			return nil, nil, nil, journal.Refusalf("line view is forked (%d heads); refusing to choose a branch silently. Pass --checkpoint <event> to select one of: %s", len(heads), strings.Join(events, ", "))
		}
	}
	if selected.Body.Content == nil {
		return nil, nil, nil, journal.Dataf("checkpoint %s carries no content reference (M15 digest-only checkpoint)", selected.Event.ID)
	}
	if err := ValidateContentRef(selected.Body.Content, &selected.Body.Journal); err != nil {
		return nil, nil, nil, journal.Dataf("checkpoint %s content reference: %v", selected.Event.ID, err)
	}
	return selected.Event, &selected.Body, selected.Body.Content, nil
}

// readBundleRawWithDef reads a bundle from the local cache or shared transport,
// verifying its raw hash, header binding and signature. It does not decrypt or
// write. The selectedBundle reports whether the bytes came from the local cache.
func readBundleRawWithDef(loaded *LoadedNode, def *LineDef, shared string, checkpoint *Event, body *CheckpointBody, ref *ContentRef, allowShared bool) (*selectedBundle, error) {
	candidates := bundleFileCandidates(loaded.Dir, shared, checkpoint.Author, ref.BundleSha256)
	if !allowShared && len(candidates) > 1 {
		candidates = candidates[:1]
	}
	var lastErr error
	for index, path := range candidates {
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				continue
			}
			return nil, fmt.Errorf("read content bundle %s: %w", path, readErr)
		}
		if sha256Hex(raw) != ref.BundleSha256 {
			lastErr = journal.Dataf("content bundle %s does not match its content address %s", path, ref.BundleSha256)
			continue
		}
		if _, _, _, verifyErr := verifyContentBundleForCheckpoint(raw, checkpoint, body, def); verifyErr != nil {
			lastErr = verifyErr
			continue
		}
		return &selectedBundle{Checkpoint: checkpoint, Body: body, Ref: ref, Raw: raw, FromLocal: index == 0}, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, journal.Dataf("content bundle %s (referenced by checkpoint %s) is not available locally or in the shared transport; run \"lin node sync\" on a node that holds it", ref.BundleSha256, checkpoint.ID)
}

// resolveBundleForCheckpoint loads the bundle bytes for one checkpoint,
// preferring the local cache and falling back to the shared transport. When
// cacheLocal is true, bytes fetched from the shared transport are verified and
// stored in the node's cache.
func resolveBundleForCheckpoint(loaded *LoadedNode, def *LineDef, shared string, checkpoint *Event, body *CheckpointBody, ref *ContentRef, cacheLocal bool) (*selectedBundle, error) {
	selected, err := readBundleRawWithDef(loaded, def, shared, checkpoint, body, ref, true)
	if err != nil {
		return nil, err
	}
	if !selected.FromLocal && cacheLocal {
		if writeErr := writeLocalContentCache(loaded.Dir, selected.Raw, ref.BundleSha256); writeErr != nil {
			return nil, writeErr
		}
	}
	return selected, nil
}

// validateRestoredMemory checks that a restored memory.sqlite3 opens, passes
// integrity_check and has the living-memory memories table.
func validateRestoredMemory(path string) error {
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("restored memory database missing: %w", err)
	}
	db, err := openSQLiteReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	var integrity string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		return fmt.Errorf("restored memory database integrity_check failed (%q, %v)", integrity, err)
	}
	var table string
	if err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='memories'").Scan(&table); err != nil || table != "memories" {
		return fmt.Errorf("restored memory database is not a living-memory store")
	}
	return nil
}

// ensureContentFilesUnderHome verifies that every manifest path resolves inside
// target (defence in depth on top of safeContentPath).
func ensureContentFilesUnderHome(target string, manifest *ContentManifest) error {
	root, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	for _, file := range manifest.Files {
		joined := filepath.Join(root, filepath.FromSlash(file.Path))
		clean := filepath.Clean(joined)
		if clean != joined || !isPathInside(root, clean) {
			return fmt.Errorf("manifest path %q escapes the restore target", file.Path)
		}
	}
	return nil
}

func isPathInside(root, candidate string) bool {
	rootClean := filepath.Clean(root)
	candidateClean := filepath.Clean(candidate)
	if candidateClean == rootClean {
		return true
	}
	prefix := rootClean
	if !strings.HasSuffix(prefix, string(os.PathSeparator)) {
		prefix += string(os.PathSeparator)
	}
	return strings.HasPrefix(candidateClean, prefix)
}
