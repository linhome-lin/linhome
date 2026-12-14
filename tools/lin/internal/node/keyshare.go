package node

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// M17 key backup and recovery: a simple Shamir secret-sharing scheme over
// GF(256) for the 32-byte Ed25519 node seed. Because the content-decryption
// X25519 key is derived from that seed, any threshold subset of shares also
// recovers the ability to decrypt bundles addressed to the node.
//
// This is deliberately a lab scheme: shares are not passphrase-encrypted, the
// threshold protects against loss of n-k shares (not against theft of k shares
// or of the host), and there is no root/line key, revocation or hardware
// custody yet. See docs/M17-STAGE1.md § key recovery.
const (
	KeyShareFormat      = "lin-node-key-share"
	KeyShareVersion     = 1
	KeyBackupFormat     = "lin-node-key-backup"
	KeyBackupVersion    = 1
	KeyShareDomain      = "lin-node-key-share-v1\n"
	DefaultKeyShares    = 3
	DefaultKeyThreshold = 2
	MinKeyShares        = 2
	MaxKeyShares        = 10
)

// KeyShare is one share file. Each share alone reveals nothing about the seed;
// any threshold shares reconstruct it. The public identity fields let a restore
// verify the reconstructed key against the node ID before writing anything.
type KeyShare struct {
	Format           string `json:"format"`
	Version          int    `json:"version"`
	NodeID           string `json:"node_id"`
	NodeName         string `json:"node_name"`
	Line             string `json:"line,omitempty"`
	NodeCreatedAt    int64  `json:"node_created_at,omitempty"`
	Ed25519PublicKey string `json:"ed25519_public_key"`
	EncPublicKey     string `json:"enc_public_key"`
	Threshold        int    `json:"threshold"`
	Total            int    `json:"total"`
	Index            int    `json:"index"`
	Share            string `json:"share"`
	CreatedAt        int64  `json:"created_at"`
	Checksum         string `json:"checksum"`
	Instructions     string `json:"instructions"`
}

// KeyBackupManifest is the public, non-secret manifest written beside the
// shares. It lets an operator identify a backup without opening the share
// files or exposing any share value.
type KeyBackupManifest struct {
	Format             string   `json:"format"`
	Version            int      `json:"version"`
	NodeID             string   `json:"node_id"`
	NodeName           string   `json:"node_name"`
	Line               string   `json:"line,omitempty"`
	Ed25519PublicKey   string   `json:"ed25519_public_key"`
	EncPublicKey       string   `json:"enc_public_key"`
	Ed25519Fingerprint string   `json:"ed25519_fingerprint"`
	EncFingerprint     string   `json:"enc_fingerprint"`
	Threshold          int      `json:"threshold"`
	Total              int      `json:"total"`
	CreatedAt          int64    `json:"created_at"`
	ShareFiles         []string `json:"share_files"`
	Instructions       string   `json:"instructions"`
}

// KeyBackupOptions configures `lin node key backup`.
type KeyBackupOptions struct {
	Dir       string
	Out       string
	Shares    int
	Threshold int
	Now       time.Time
}

// KeyBackupResult reports the generated shares.
type KeyBackupResult struct {
	Node               NodeSummary `json:"node"`
	Out                string      `json:"out"`
	Threshold          int         `json:"threshold"`
	Total              int         `json:"total"`
	Files              []string    `json:"files"`
	NodeID             string      `json:"node_id"`
	PublicKey          string      `json:"public_key"`
	EncPublicKey       string      `json:"enc_public_key"`
	Ed25519Fingerprint string      `json:"ed25519_fingerprint"`
	EncFingerprint     string      `json:"enc_fingerprint"`
	Line               string      `json:"line,omitempty"`
	Hint               string      `json:"hint,omitempty"`
}

// KeyRestoreOptions configures `lin node key restore`.
type KeyRestoreOptions struct {
	Dir    string
	Shared string
	Shares []string
	Now    time.Time
}

// KeyRestoreResult reports a recovered node directory.
type KeyRestoreResult struct {
	Node               NodeSummary `json:"node"`
	Dir                string      `json:"dir"`
	Shared             string      `json:"shared,omitempty"`
	Line               string      `json:"line,omitempty"`
	SharesUsed         int         `json:"shares_used"`
	Threshold          int         `json:"threshold"`
	Total              int         `json:"total"`
	PublicKey          string      `json:"public_key"`
	EncPublicKey       string      `json:"enc_public_key"`
	Ed25519Fingerprint string      `json:"ed25519_fingerprint"`
	EncFingerprint     string      `json:"enc_fingerprint"`
	AdoptOwnLog        bool        `json:"adopt_own_log"`
	Hint               string      `json:"hint,omitempty"`
}

// --- Shamir over GF(256), AES polynomial 0x11b -----------------------------

func gfMul(a, b byte) byte {
	var product byte
	for bit := 0; bit < 8; bit++ {
		if b&1 != 0 {
			product ^= a
		}
		high := a & 0x80
		a <<= 1
		if high != 0 {
			a ^= 0x1b
		}
		b >>= 1
	}
	return product
}

func gfPow(a byte, exponent int) byte {
	result := byte(1)
	for bit := 0; bit < exponent; bit++ {
		result = gfMul(result, a)
	}
	return result
}

func gfInv(a byte) byte {
	if a == 0 {
		return 0
	}
	return gfPow(a, 254)
}

// splitSecret splits secret into total shares with reconstruction threshold.
// Each byte is shared with an independent random polynomial of degree
// threshold-1 evaluated at x = 1..total.
func splitSecret(secret []byte, threshold, total int) ([]keyShare, error) {
	if threshold < 2 || total < threshold || total > MaxKeyShares {
		return nil, fmt.Errorf("key sharing needs 2 <= threshold <= total <= %d", MaxKeyShares)
	}
	shares := make([]keyShare, total)
	for index := range shares {
		shares[index].Index = index + 1
		shares[index].Secret = make([]byte, len(secret))
	}
	for byteIndex, value := range secret {
		coefficients := make([]byte, threshold)
		coefficients[0] = value
		if _, err := rand.Read(coefficients[1:]); err != nil {
			return nil, fmt.Errorf("read share randomness: %w", err)
		}
		for shareIndex := 0; shareIndex < total; shareIndex++ {
			x := byte(shareIndex + 1)
			y := byte(0)
			for coefficient := threshold - 1; coefficient >= 0; coefficient-- {
				y = gfMul(y, x) ^ coefficients[coefficient]
			}
			shares[shareIndex].Secret[byteIndex] = y
		}
	}
	return shares, nil
}

// combineShares reconstructs the secret from exactly threshold shares
// (Lagrange interpolation at x=0). Extra shares are handled by the caller,
// which validates the reconstructed key against the public identity.
func combineShares(shares []keyShare) ([]byte, error) {
	if len(shares) == 0 {
		return nil, fmt.Errorf("no key shares supplied")
	}
	length := len(shares[0].Secret)
	if length != ed25519.SeedSize {
		return nil, fmt.Errorf("key share has %d secret bytes, want %d", length, ed25519.SeedSize)
	}
	seen := make(map[int]bool, len(shares))
	for _, share := range shares {
		if share.Index < 1 || share.Index > MaxKeyShares {
			return nil, fmt.Errorf("key share index %d is out of range", share.Index)
		}
		if seen[share.Index] {
			return nil, fmt.Errorf("key share index %d appears more than once", share.Index)
		}
		seen[share.Index] = true
	}
	secret := make([]byte, length)
	for byteIndex := 0; byteIndex < length; byteIndex++ {
		var sum byte
		for shareIndex := range shares {
			numerator := byte(1)
			denominator := byte(1)
			for otherIndex := range shares {
				if otherIndex == shareIndex {
					continue
				}
				numerator = gfMul(numerator, byte(shares[otherIndex].Index))
				denominator = gfMul(denominator, byte(shares[otherIndex].Index)^byte(shares[shareIndex].Index))
			}
			term := gfMul(shares[shareIndex].Secret[byteIndex], gfMul(numerator, gfInv(denominator)))
			sum ^= term
		}
		secret[byteIndex] = sum
	}
	return secret, nil
}

// keyShare is the in-memory share value.
type keyShare struct {
	Index  int
	Secret []byte
}

// --- share files -----------------------------------------------------------

func keyShareInstructions(threshold, total int) string {
	return fmt.Sprintf(
		"Keep this share separate from the other %d shares and from node.key. Any %d of %d shares reconstruct the node's Ed25519 signing seed and its derived X25519 content-decryption key. A single share is a bearer secret; %d shares are equivalent to the node key. This is the Stage 1 lab procedure (no passphrase, no HSM, no revocation); production custody is Stage 2 work.",
		total, threshold, total, threshold,
	)
}

func keyShareChecksum(share *KeyShare) string {
	copied := *share
	copied.Checksum = ""
	copied.Instructions = ""
	raw, err := json.Marshal(copied)
	if err != nil {
		return ""
	}
	canonical, err := canonicalJSON(raw)
	if err != nil {
		return ""
	}
	return sha256Hex(append([]byte(KeyShareDomain), canonical...))
}

// parseKeyShareFile reads and validates one share file.
func parseKeyShareFile(path string) (*KeyShare, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Usagef("key share %s does not exist", path)
		}
		return nil, fmt.Errorf("read key share %s: %w", path, err)
	}
	var share KeyShare
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&share); err != nil {
		return nil, journal.Dataf("parse key share %s: %v", path, err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return nil, journal.Dataf("parse key share %s: %v", path, err)
	}
	if share.Format != KeyShareFormat || share.Version != KeyShareVersion {
		return nil, journal.Dataf("key share %s: unsupported format %q version %d", path, share.Format, share.Version)
	}
	if share.NodeID == "" || share.NodeName == "" || share.Ed25519PublicKey == "" || share.EncPublicKey == "" {
		return nil, journal.Dataf("key share %s: incomplete identity metadata", path)
	}
	if share.Threshold < MinKeyShares || share.Total < share.Threshold || share.Total > MaxKeyShares || share.Index < 1 || share.Index > share.Total {
		return nil, journal.Dataf("key share %s: invalid threshold %d-of-%d, index %d", path, share.Threshold, share.Total, share.Index)
	}
	if share.Checksum == "" || share.Checksum != keyShareChecksum(&share) {
		return nil, journal.Dataf("key share %s: checksum mismatch (corrupt or edited share)", path)
	}
	publicKey, err := ParsePublicKey(share.Ed25519PublicKey)
	if err != nil {
		return nil, journal.Dataf("key share %s: %v", path, err)
	}
	if expected := NodeID(publicKey); share.NodeID != expected {
		return nil, journal.Dataf("key share %s: node id %s does not match its public key (expected %s)", path, share.NodeID, expected)
	}
	if _, err := parseEncPublicKey(share.EncPublicKey); err != nil {
		return nil, journal.Dataf("key share %s: %v", path, err)
	}
	secret, err := hex.DecodeString(share.Share)
	if err != nil || len(secret) != ed25519.SeedSize {
		return nil, journal.Dataf("key share %s: share value is not %d hex-encoded bytes", path, ed25519.SeedSize)
	}
	return &share, nil
}

// BackupNodeKey splits the node's Ed25519 seed into threshold-of-total shares
// and writes them plus a public manifest. The output directory must be empty or
// absent and must not overlap the node directory, the shared transport or a
// live home; shares are secrets and must not sit beside node.key or in the
// transport.
func BackupNodeKey(opts KeyBackupOptions) (*KeyBackupResult, error) {
	loaded, err := LoadNode(opts.Dir)
	if err != nil {
		return nil, err
	}
	total := opts.Shares
	if total == 0 {
		total = DefaultKeyShares
	}
	threshold := opts.Threshold
	if threshold == 0 {
		threshold = DefaultKeyThreshold
	}
	if total < MinKeyShares || total > MaxKeyShares {
		return nil, journal.Usagef("node: --shares must be between %d and %d (got %d)", MinKeyShares, MaxKeyShares, total)
	}
	if threshold < MinKeyShares || threshold > total {
		return nil, journal.Usagef("node: --threshold must be between %d and --shares %d (got %d)", MinKeyShares, total, threshold)
	}
	outDir, err := resolveNodePath(opts.Out, "key backup directory")
	if err != nil {
		return nil, err
	}
	if journal.IsPathWithin(outDir, loaded.Dir) || journal.IsPathWithin(loaded.Dir, outDir) {
		return nil, journal.Refusalf("node: refusing key backup %s inside/around the node directory %s: shares must be stored separately from node.key", outDir, loaded.Dir)
	}
	if shared := strings.TrimSpace(loaded.Config.Shared); shared != "" {
		if resolved, resolveErr := resolveNodePath(shared, "shared directory"); resolveErr == nil {
			if journal.IsPathWithin(outDir, resolved) || journal.IsPathWithin(resolved, outDir) {
				return nil, journal.Refusalf("node: refusing key backup %s inside/around the shared transport %s: shares are secrets and never enter the transport", outDir, resolved)
			}
		}
	}
	if err := ensureEmptyOutputDir(outDir, "key backup directory"); err != nil {
		return nil, err
	}
	now := nowMillis(opts.Now)
	seed := loaded.PrivateKey.Seed()
	rawShares, err := splitSecret(seed, threshold, total)
	if err != nil {
		return nil, err
	}
	encPublicText, err := encryptionPublicKeyTextForSeed(seed)
	if err != nil {
		return nil, err
	}
	if encPublicText != loaded.Config.EncPublicKey {
		return nil, journal.Dataf("node: derived encryption key does not match node.json; refusing to back up an inconsistent node")
	}
	instructions := keyShareInstructions(threshold, total)
	shareFiles := make([]string, 0, total)
	createdAt := now
	for _, raw := range rawShares {
		share := KeyShare{
			Format:           KeyShareFormat,
			Version:          KeyShareVersion,
			NodeID:           loaded.Config.ID,
			NodeName:         loaded.Config.Name,
			Line:             loaded.Config.Line,
			NodeCreatedAt:    loaded.Config.CreatedAt,
			Ed25519PublicKey: loaded.Config.PublicKey,
			EncPublicKey:     encPublicText,
			Threshold:        threshold,
			Total:            total,
			Index:            raw.Index,
			Share:            hex.EncodeToString(raw.Secret),
			CreatedAt:        createdAt,
			Instructions:     instructions,
		}
		share.Checksum = keyShareChecksum(&share)
		name := fmt.Sprintf("key-share-%d-of-%d.json", raw.Index, total)
		data, err := json.MarshalIndent(share, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("encode key share: %w", err)
		}
		data = append(data, '\n')
		if err := writeAtomic(filepath.Join(outDir, name), data, 0o600); err != nil {
			return nil, err
		}
		shareFiles = append(shareFiles, name)
	}
	// Self-check: the first threshold shares must reconstruct exactly this
	// node's key before the backup is accepted.
	check := make([]keyShare, 0, threshold)
	for _, raw := range rawShares[:threshold] {
		check = append(check, keyShare{Index: raw.Index, Secret: raw.Secret})
	}
	recovered, err := combineShares(check)
	if err != nil {
		return nil, fmt.Errorf("key backup self-check: %w", err)
	}
	if string(recovered) != string(seed) {
		return nil, fmt.Errorf("key backup self-check failed: reconstructed seed differs")
	}
	edFingerprint := ed25519Fingerprint(loaded.PublicKey)
	encPub, err := parseEncPublicKey(encPublicText)
	if err != nil {
		return nil, err
	}
	encFingerprint := x25519Fingerprint(encPub)
	manifest := KeyBackupManifest{
		Format:             KeyBackupFormat,
		Version:            KeyBackupVersion,
		NodeID:             loaded.Config.ID,
		NodeName:           loaded.Config.Name,
		Line:               loaded.Config.Line,
		Ed25519PublicKey:   loaded.Config.PublicKey,
		EncPublicKey:       encPublicText,
		Ed25519Fingerprint: edFingerprint,
		EncFingerprint:     encFingerprint,
		Threshold:          threshold,
		Total:              total,
		CreatedAt:          createdAt,
		ShareFiles:         shareFiles,
		Instructions:       instructions,
	}
	manifestData, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode key backup manifest: %w", err)
	}
	manifestData = append(manifestData, '\n')
	if err := writeAtomic(filepath.Join(outDir, "backup.json"), manifestData, 0o644); err != nil {
		return nil, err
	}
	result := &KeyBackupResult{
		Node:               nodeSummary(loaded, loaded.Config.Shared),
		Out:                outDir,
		Threshold:          threshold,
		Total:              total,
		Files:              shareFiles,
		NodeID:             loaded.Config.ID,
		PublicKey:          loaded.Config.PublicKey,
		EncPublicKey:       encPublicText,
		Ed25519Fingerprint: edFingerprint,
		EncFingerprint:     encFingerprint,
		Line:               loaded.Config.Line,
		Hint:               fmt.Sprintf("distribute the %d share files to separate holders/locations; any %d reconstruct the node key. Never keep %d shares together with node.key or in the shared transport. Test a restore into a scratch directory before relying on it.", total, threshold, threshold),
	}
	return result, nil
}

// RestoreNodeKey reconstructs a node directory from threshold key shares. The
// target must be absent or empty. The recovered config sets adopt_own_log so
// the next sync may adopt the node's verified signed log from the transport
// (the M15 fail-closed rule remains in force for ordinary nodes).
func RestoreNodeKey(opts KeyRestoreOptions) (*KeyRestoreResult, error) {
	if len(opts.Shares) == 0 {
		return nil, journal.Usagef("node: key restore needs at least one --share file")
	}
	parsed := make([]*KeyShare, 0, len(opts.Shares))
	for _, path := range opts.Shares {
		share, err := parseKeyShareFile(path)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, share)
	}
	first := parsed[0]
	for _, share := range parsed[1:] {
		if share.NodeID != first.NodeID || share.Ed25519PublicKey != first.Ed25519PublicKey || share.EncPublicKey != first.EncPublicKey {
			return nil, journal.Dataf("key shares belong to different nodes (%s vs %s); refusing to combine", first.NodeID, share.NodeID)
		}
		if share.Threshold != first.Threshold || share.Total != first.Total {
			return nil, journal.Dataf("key shares disagree on the threshold policy (%d-of-%d vs %d-of-%d)", first.Threshold, first.Total, share.Threshold, share.Total)
		}
	}
	seenIndex := make(map[int]bool, len(parsed))
	unique := make([]*KeyShare, 0, len(parsed))
	for _, share := range parsed {
		if seenIndex[share.Index] {
			return nil, journal.Dataf("key share index %d was supplied more than once", share.Index)
		}
		seenIndex[share.Index] = true
		unique = append(unique, share)
	}
	if len(unique) < first.Threshold {
		return nil, journal.Refusalf("key restore needs %d shares (got %d); refusing to guess or reconstruct a partial key", first.Threshold, len(unique))
	}
	// Try threshold-sized subsets until one reconstructs a seed whose keys
	// match the public identity recorded in the shares. This tolerates an
	// accidental bad copy when more than threshold shares are on hand.
	combinations := chooseCombinations(len(unique), first.Threshold)
	var recoveredSeed []byte
	var recoveredPublic ed25519.PublicKey
	var usedShares []*KeyShare
	for _, subset := range combinations {
		raw := make([]keyShare, 0, first.Threshold)
		for _, position := range subset {
			secret, decodeErr := hex.DecodeString(unique[position].Share)
			if decodeErr != nil {
				continue
			}
			raw = append(raw, keyShare{Index: unique[position].Index, Secret: secret})
		}
		seed, combineErr := combineShares(raw)
		if combineErr != nil {
			continue
		}
		privateKey := ed25519.NewKeyFromSeed(seed)
		publicKey := privateKey.Public().(ed25519.PublicKey)
		if NodeID(publicKey) != first.NodeID || PublicKeyText(publicKey) != first.Ed25519PublicKey {
			continue
		}
		encText, encErr := encryptionPublicKeyTextForSeed(seed)
		if encErr != nil || encText != first.EncPublicKey {
			continue
		}
		recoveredSeed = seed
		recoveredPublic = publicKey
		for _, position := range subset {
			usedShares = append(usedShares, unique[position])
		}
		break
	}
	if recoveredSeed == nil {
		return nil, journal.Dataf("no subset of the supplied shares reconstructs node %s; a share is wrong/corrupt or they are not from the same backup", first.NodeID)
	}
	// Resolve the target and transport. The target must be new/empty.
	var nodeDir, shared string
	var err error
	if strings.TrimSpace(opts.Shared) != "" {
		nodeDir, shared, err = resolveNodeAndShared(opts.Dir, opts.Shared)
	} else {
		nodeDir, err = resolveNodePath(opts.Dir, "node directory")
	}
	if err != nil {
		return nil, err
	}
	if err := ensureNodeDirNew(nodeDir); err != nil {
		return nil, err
	}
	now := nowMillis(opts.Now)
	config := NodeConfig{
		Version:      NodeVersion,
		ID:           first.NodeID,
		Name:         first.NodeName,
		PublicKey:    first.Ed25519PublicKey,
		EncPublicKey: first.EncPublicKey,
		Shared:       shared,
		Line:         first.Line,
		CreatedAt:    first.NodeCreatedAt,
		RecoveredAt:  now,
		AdoptOwnLog:  true,
	}
	if config.CreatedAt <= 0 {
		config.CreatedAt = now
	}
	if err := writeNewKeyFile(nodeDir, ed25519.NewKeyFromSeed(recoveredSeed)); err != nil {
		return nil, err
	}
	if err := writeNodeConfig(nodeDir, config); err != nil {
		return nil, err
	}
	if shared != "" {
		if err := publishDescriptor(shared, config); err != nil {
			return nil, err
		}
	}
	edFingerprint := ed25519Fingerprint(recoveredPublic)
	encPub, _ := parseEncPublicKey(first.EncPublicKey)
	encFingerprint := ""
	if encPub != nil {
		encFingerprint = x25519Fingerprint(encPub)
	}
	result := &KeyRestoreResult{
		Node:               nodeSummary(&LoadedNode{Config: config, Dir: nodeDir}, shared),
		Dir:                nodeDir,
		Shared:             shared,
		Line:               config.Line,
		SharesUsed:         len(usedShares),
		Threshold:          first.Threshold,
		Total:              first.Total,
		PublicKey:          first.Ed25519PublicKey,
		EncPublicKey:       first.EncPublicKey,
		Ed25519Fingerprint: edFingerprint,
		EncFingerprint:     encFingerprint,
		AdoptOwnLog:        true,
		Hint:               "node key restored. Run \"lin node sync --dir <node> --shared <transport>\" next: the recovered node may adopt its verified own log from the transport once (adopt_own_log), then verify or restore home content from a signed checkpoint.",
	}
	return result, nil
}

// chooseCombinations returns all k-subsets of [0,n), in lexicographic order.
// The caller bounds n to MaxKeyShares (10), so the set is at most 252.
func chooseCombinations(n, k int) [][]int {
	if k < 0 || k > n {
		return nil
	}
	results := make([][]int, 0, 32)
	current := make([]int, k)
	var visit func(start, depth int)
	visit = func(start, depth int) {
		if depth == k {
			results = append(results, append([]int(nil), current...))
			return
		}
		for value := start; value <= n-(k-depth); value++ {
			current[depth] = value
			visit(value+1, depth+1)
		}
	}
	visit(0, 0)
	return results
}

// ensureEmptyOutputDir creates dir if needed and refuses an existing non-empty
// directory or a non-directory path.
func ensureEmptyOutputDir(dir, what string) error {
	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return journal.Refusalf("node: refusing %s %s: path exists and is not a directory", what, dir)
		}
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return fmt.Errorf("inspect %s %s: %w", what, dir, readErr)
		}
		if len(entries) > 0 {
			return journal.Refusalf("node: refusing %s %s: directory is not empty", what, dir)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat %s %s: %w", what, dir, err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s %s: %w", what, dir, err)
	}
	return nil
}
