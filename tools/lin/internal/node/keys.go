package node

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// NodeID derives the self-certifying node identifier from an Ed25519 public
// key: "node-" plus the first 16 bytes (32 hex characters) of
// sha256(NodeIDDomain + publicKey). Genesis records the full public key; the
// ID is recomputed and checked on every load.
func NodeID(publicKey ed25519.PublicKey) string {
	digest := sha256Hex(append([]byte(NodeIDDomain), publicKey...))
	return "node-" + digest[:32]
}

// PublicKeyText encodes a public key as standard base64 (32 bytes).
func PublicKeyText(publicKey ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(publicKey)
}

// ParsePublicKey decodes a base64 Ed25519 public key.
func ParsePublicKey(text string) (ed25519.PublicKey, error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("public key is not base64 Ed25519 (32 bytes)")
	}
	return ed25519.PublicKey(decoded), nil
}

// LoadedNode is one local node read from its private directory.
type LoadedNode struct {
	Dir           string
	Config        NodeConfig
	PrivateKey    ed25519.PrivateKey
	PublicKey     ed25519.PublicKey
	EncPrivateKey *ecdh.PrivateKey
	EncPublicKey  *ecdh.PublicKey
}

// LoadNode reads node.json and node.key and checks that the key matches the
// recorded public identity. A mismatched or missing key is a data error, never
// silently regenerated.
func LoadNode(dirRaw string) (*LoadedNode, error) {
	dir, err := resolveNodePath(dirRaw, "node directory")
	if err != nil {
		return nil, err
	}
	configData, err := os.ReadFile(nodeDirFiles(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Dataf("node directory %s is not initialized (no %s); run \"lin node init\"", dir, NodeConfigFile)
		}
		return nil, fmt.Errorf("read %s: %w", nodeDirFiles(dir), err)
	}
	var config NodeConfig
	decoder := json.NewDecoder(strings.NewReader(string(configData)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return nil, journal.Dataf("parse %s: %v", nodeDirFiles(dir), err)
	}
	if config.Version != NodeVersion {
		return nil, journal.Dataf("node %s: unsupported config version %d", dir, config.Version)
	}
	if config.ID == "" || config.Name == "" || config.PublicKey == "" {
		return nil, journal.Dataf("node %s: incomplete %s", dir, NodeConfigFile)
	}
	publicKey, err := ParsePublicKey(config.PublicKey)
	if err != nil {
		return nil, journal.Dataf("node %s: %v", dir, err)
	}
	if expected := NodeID(publicKey); config.ID != expected {
		return nil, journal.Dataf("node %s: id %s does not match public key (expected %s)", dir, config.ID, expected)
	}
	keyData, err := os.ReadFile(nodeKeyPath(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Dataf("node %s: missing private key %s", dir, NodeKeyFile)
		}
		return nil, fmt.Errorf("read %s: %w", nodeKeyPath(dir), err)
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(keyData)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, journal.Dataf("node %s: %s is not a base64 Ed25519 seed", dir, NodeKeyFile)
	}
	privateKey := ed25519.NewKeyFromSeed(seed)
	derived := privateKey.Public().(ed25519.PublicKey)
	if !derived.Equal(publicKey) {
		return nil, journal.Dataf("node %s: %s does not match the public key in %s", dir, NodeKeyFile, NodeConfigFile)
	}
	encPrivateKey, err := deriveEncryptionPrivateKey(seed)
	if err != nil {
		return nil, journal.Dataf("node %s: %v", dir, err)
	}
	encPublicKey := encPrivateKey.PublicKey()
	derivedEncText := encPublicKeyText(encPublicKey)
	if config.EncPublicKey == "" {
		// Node directories created before M17 have no stored encryption key;
		// derive it in memory so new content operations can use the node. The
		// file is not rewritten by a read.
		config.EncPublicKey = derivedEncText
	} else if config.EncPublicKey != derivedEncText {
		return nil, journal.Dataf("node %s: %s does not match the encryption key derived from %s", dir, NodeConfigFile, NodeKeyFile)
	}
	return &LoadedNode{
		Dir:           dir,
		Config:        config,
		PrivateKey:    privateKey,
		PublicKey:     publicKey,
		EncPrivateKey: encPrivateKey,
		EncPublicKey:  encPublicKey,
	}, nil
}

// writeNodeConfig persists node.json atomically.
func writeNodeConfig(nodeDir string, config NodeConfig) error {
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("encode node config: %w", err)
	}
	data = append(data, '\n')
	return writeAtomic(nodeDirFiles(nodeDir), data, 0o644)
}

// writeNewKeyFile writes the Ed25519 seed once with restrictive permissions.
func writeNewKeyFile(nodeDir string, privateKey ed25519.PrivateKey) error {
	seed := privateKey.Seed()
	data := []byte(base64.StdEncoding.EncodeToString(seed) + "\n")
	path := nodeKeyPath(nodeDir)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		os.Remove(path)
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		os.Remove(path)
		return fmt.Errorf("fsync %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		os.Remove(path)
		return fmt.Errorf("close %s: %w", path, err)
	}
	return nil
}

func generateKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("generate Ed25519 key: %w", err)
	}
	return publicKey, privateKey, nil
}

// ReadDescriptor reads a node descriptor from a node.json or descriptor file.
func ReadDescriptor(path string) (*NodeDescriptor, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Usagef("authorize target %s does not exist", path)
		}
		return nil, fmt.Errorf("read descriptor %s: %w", path, err)
	}
	// Accept both the public descriptor (nodes/<id>.json) and a full node.json,
	// which carries local fields (shared, line, created_at) beside the identity.
	var descriptor NodeDescriptor
	var file struct {
		Version      int    `json:"version"`
		ID           string `json:"id"`
		Name         string `json:"name"`
		PublicKey    string `json:"public_key"`
		EncPublicKey string `json:"enc_public_key,omitempty"`
		Shared       string `json:"shared,omitempty"`
		Line         string `json:"line,omitempty"`
		CreatedAt    int64  `json:"created_at,omitempty"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return nil, journal.Dataf("parse descriptor %s: %v", path, err)
	}
	descriptor = NodeDescriptor{Version: file.Version, ID: file.ID, Name: file.Name, PublicKey: file.PublicKey, EncPublicKey: file.EncPublicKey}
	if descriptor.Version != NodeVersion {
		return nil, journal.Dataf("descriptor %s: unsupported version %d", path, descriptor.Version)
	}
	if descriptor.ID == "" || descriptor.Name == "" || descriptor.PublicKey == "" {
		return nil, journal.Dataf("descriptor %s: missing id, name or public_key", path)
	}
	publicKey, err := ParsePublicKey(descriptor.PublicKey)
	if err != nil {
		return nil, journal.Dataf("descriptor %s: %v", path, err)
	}
	if expected := NodeID(publicKey); descriptor.ID != expected {
		return nil, journal.Dataf("descriptor %s: id %s does not match public key (expected %s)", path, descriptor.ID, expected)
	}
	if descriptor.EncPublicKey != "" {
		if _, err := parseEncPublicKey(descriptor.EncPublicKey); err != nil {
			return nil, journal.Dataf("descriptor %s: %v", path, err)
		}
	}
	return &descriptor, nil
}

// ResolveAuthorizeTarget resolves --authorize: an existing file path to a
// node.json/descriptor, or a node ID looked up in <shared>/nodes/<id>.json.
func ResolveAuthorizeTarget(shared, target string) (*NodeDescriptor, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, journal.Usagef("--authorize needs a node id or a path to a node descriptor")
	}
	if info, err := os.Stat(target); err == nil && !info.IsDir() {
		return ReadDescriptor(target)
	}
	if strings.ContainsAny(target, `/\`) {
		return nil, journal.Usagef("authorize target %q is not an existing descriptor file and does not look like a node id", target)
	}
	descriptor, err := ReadDescriptor(sharedNodePath(shared, target))
	if err != nil {
		if journal.IsUsage(err) {
			return nil, journal.Usagef("authorize target %q was not found as a file or in %s; initialize the peer with the same --shared first", target, sharedNodesPath(shared))
		}
		return nil, err
	}
	return descriptor, nil
}

// publishDescriptor writes the public node descriptor into the shared
// transport. It contains no private material.
func publishDescriptor(shared string, config NodeConfig) error {
	descriptor := NodeDescriptor{
		Version:      NodeVersion,
		ID:           config.ID,
		Name:         config.Name,
		PublicKey:    config.PublicKey,
		EncPublicKey: config.EncPublicKey,
	}
	data, err := json.MarshalIndent(descriptor, "", "  ")
	if err != nil {
		return fmt.Errorf("encode node descriptor: %w", err)
	}
	data = append(data, '\n')
	return writeAtomic(sharedNodePath(shared, config.ID), data, 0o644)
}

// nodeRecordFromDescriptor converts a descriptor to the genesis node record.
func nodeRecordFromDescriptor(descriptor *NodeDescriptor) NodeRecord {
	return NodeRecord{ID: descriptor.ID, Name: descriptor.Name, PublicKey: descriptor.PublicKey, EncPublicKey: descriptor.EncPublicKey}
}

// nodeRecordForConfig is the genesis node record of the local node.
func nodeRecordForConfig(config NodeConfig) NodeRecord {
	return NodeRecord{ID: config.ID, Name: config.Name, PublicKey: config.PublicKey, EncPublicKey: config.EncPublicKey}
}

// stageDirExists reports whether dir exists and is non-empty.
func stageDirExists(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return len(entries) > 0, nil
}

// ensureNodeDirNew prepares a fresh node directory, refusing to overwrite an
// existing node or any non-empty directory. It never deletes anything.
func ensureNodeDirNew(dir string) error {
	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return journal.Refusalf("node: refusing %s: path exists and is not a directory", dir)
		}
		nonEmpty, readErr := stageDirExists(dir)
		if readErr != nil {
			return fmt.Errorf("inspect node directory %s: %w", dir, readErr)
		}
		if nonEmpty {
			return journal.Refusalf("node: refusing to initialize %s: directory is not empty", dir)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat node directory %s: %w", dir, err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create node directory %s: %w", dir, err)
	}
	return nil
}

// nodeSummary builds the public summary of a loaded node.
func nodeSummary(loaded *LoadedNode, shared string) NodeSummary {
	return NodeSummary{ID: loaded.Config.ID, Name: loaded.Config.Name, Dir: loaded.Dir, Shared: shared}
}

// configFromLoaded returns a copy of the node config with the effective shared
// path resolved.
func configWithShared(loaded *LoadedNode, shared string) NodeConfig {
	config := loaded.Config
	if shared != "" {
		config.Shared = shared
	}
	return config
}

// ensureReplicaFilename verifies a peer author is one of the genesis nodes
// before using it as a file name (defensive against path injection).
func safeAuthorFileName(author string) bool {
	if !strings.HasPrefix(author, "node-") || len(author) != 5+32 {
		return false
	}
	for _, character := range author[5:] {
		switch {
		case character >= '0' && character <= '9':
		case character >= 'a' && character <= 'f':
		default:
			return false
		}
	}
	return true
}
