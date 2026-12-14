package node

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// M17 content-replication cryptography. Everything here is standard-library
// primitives composed with explicit domain separation; no custom cipher is
// invented.
//
// Node keys: each node has one Ed25519 signing key (node.key). The X25519
// encryption key is derived deterministically from that seed with a
// domain-separated SHA-512:
//
//	x25519_seed = SHA-512("lin-node-enc-v1\n" || ed25519_seed)[:32]
//
// so restoring node.key restores signing and decryption together, and the
// published public keys are bound into genesis. The derivation is one-way: the
// signing key cannot be recovered from the encryption key.
//
// Content keys: every bundle gets a fresh random 256-bit AES-GCM content key.
// It is wrapped once per authorized node with a key derived from
// X25519(author, recipient) + HKDF-SHA256, and the bundle is encrypted with
// AES-256-GCM under the content key. The signed header and the content key
// wraps are the only cleartext in a bundle; no journal, memory or workspace
// bytes travel unencrypted.
const (
	// NodeEncKeyDomain separates the X25519 derivation from Ed25519 signing.
	NodeEncKeyDomain = "lin-node-enc-v1\n"
	// ContentWrapDomain is the HKDF info prefix for one recipient's key wrap.
	ContentWrapDomain = "lin-content-key-wrap-v1\n"
	// ContentWrapAADDomain is the AEAD associated data for a key wrap.
	ContentWrapAADDomain = "lin-content-wrap-aad-v1\n"
	// ContentAADDomain is the AEAD associated data prefix for a bundle.
	ContentAADDomain = "lin-content-aad-v1\n"
	// ContentBundleDomain is the Ed25519 signing domain for a bundle header.
	ContentBundleDomain = "lin-content-bundle-v1\n"
	// ContentKeyBytes is the AES-256 content key size.
	ContentKeyBytes = 32
	// ContentNonceBytes is the GCM nonce size.
	ContentNonceBytes = 12
	// ContentCipherAESGCM is the only bundle cipher this version accepts.
	ContentCipherAESGCM = "aes-256-gcm"
	// Fingerprint domains.
	NodeFingerprintDomain = "lin-node-ed25519-fingerprint-v1\n"
	EncFingerprintDomain  = "lin-node-x25519-fingerprint-v1\n"
)

// deriveEncryptionPrivateKey derives the node's X25519 key from its Ed25519
// seed. The derivation is deterministic so node.key is the single backup
// secret for signing and content decryption.
func deriveEncryptionPrivateKey(seed []byte) (*ecdh.PrivateKey, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("node: encryption key derivation needs a %d-byte Ed25519 seed (got %d)", ed25519.SeedSize, len(seed))
	}
	hasher := sha512.New()
	hasher.Write([]byte(NodeEncKeyDomain))
	hasher.Write(seed)
	digest := hasher.Sum(nil)
	return ecdh.X25519().NewPrivateKey(digest[:32])
}

// encryptionPublicKeyTextForSeed returns the base64 X25519 public key derived
// from an Ed25519 seed.
func encryptionPublicKeyTextForSeed(seed []byte) (string, error) {
	privateKey, err := deriveEncryptionPrivateKey(seed)
	if err != nil {
		return "", err
	}
	return encPublicKeyText(privateKey.PublicKey()), nil
}

// encPublicKeyText encodes an X25519 public key as standard base64 (32 bytes).
func encPublicKeyText(publicKey *ecdh.PublicKey) string {
	return base64.StdEncoding.EncodeToString(publicKey.Bytes())
}

// parseEncPublicKey decodes a base64 X25519 public key.
func parseEncPublicKey(text string) (*ecdh.PublicKey, error) {
	decoded, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(decoded) != 32 {
		return nil, fmt.Errorf("encryption public key is not base64 X25519 (32 bytes)")
	}
	publicKey, err := ecdh.X25519().NewPublicKey(decoded)
	if err != nil {
		return nil, fmt.Errorf("encryption public key is not a valid X25519 point: %v", err)
	}
	return publicKey, nil
}

// ed25519Fingerprint is a short, human-checkable fingerprint of a signing key.
func ed25519Fingerprint(publicKey ed25519.PublicKey) string {
	return "ed25519:" + sha256Hex(append([]byte(NodeFingerprintDomain), publicKey...))[:16]
}

// x25519Fingerprint is a short fingerprint of an encryption key.
func x25519Fingerprint(publicKey *ecdh.PublicKey) string {
	return "x25519:" + sha256Hex(append([]byte(EncFingerprintDomain), publicKey.Bytes()...))[:16]
}

// wrapKeyFor derives the AES-GCM key that wraps one bundle content key for
// (line, author -> recipient). The ECDH shared secret already binds both
// parties; salt=line and info=domain+author+recipient separate the wrap from
// every other use of the same key pair.
func wrapKeyFor(line, author, recipient string, sharedSecret []byte) ([]byte, error) {
	if len(sharedSecret) != 32 {
		return nil, fmt.Errorf("node: X25519 shared secret has %d bytes, want 32", len(sharedSecret))
	}
	info := ContentWrapDomain + author + "\n" + recipient
	key, err := hkdf.Key(sha256.New, sharedSecret, []byte(line), info, ContentKeyBytes)
	if err != nil {
		return nil, fmt.Errorf("node: derive content wrap key: %w", err)
	}
	return key, nil
}

func wrapAAD(line, author, recipient string) []byte {
	return []byte(ContentWrapAADDomain + line + "\n" + author + "\n" + recipient)
}

// sealKeyWrap wraps a content key for one recipient with AES-256-GCM.
func sealKeyWrap(line, author, recipient string, sharedSecret, contentKey []byte) (nonceText, wrappedText string, err error) {
	key, err := wrapKeyFor(line, author, recipient, sharedSecret)
	if err != nil {
		return "", "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", "", fmt.Errorf("node: content wrap cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", fmt.Errorf("node: content wrap GCM: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", "", fmt.Errorf("node: content wrap nonce: %w", err)
	}
	wrapped := gcm.Seal(nil, nonce, contentKey, wrapAAD(line, author, recipient))
	return base64.StdEncoding.EncodeToString(nonce), base64.StdEncoding.EncodeToString(wrapped), nil
}

// openKeyWrap unwraps the content key addressed to one recipient.
func openKeyWrap(line, author, recipient string, sharedSecret []byte, nonceText, wrappedText string) ([]byte, error) {
	key, err := wrapKeyFor(line, author, recipient, sharedSecret)
	if err != nil {
		return nil, err
	}
	nonce, err := base64.StdEncoding.DecodeString(nonceText)
	if err != nil || len(nonce) != ContentNonceBytes {
		return nil, fmt.Errorf("node: key wrap nonce is not base64 %d bytes", ContentNonceBytes)
	}
	wrapped, err := base64.StdEncoding.DecodeString(wrappedText)
	if err != nil || len(wrapped) < ContentKeyBytes+16 {
		return nil, fmt.Errorf("node: key wrap ciphertext is malformed")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("node: content wrap cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("node: content wrap GCM: %w", err)
	}
	contentKey, err := gcm.Open(nil, nonce, wrapped, wrapAAD(line, author, recipient))
	if err != nil {
		return nil, fmt.Errorf("node: key wrap did not decrypt for recipient %s (wrong key or tampered wrap)", recipient)
	}
	if len(contentKey) != ContentKeyBytes {
		return nil, fmt.Errorf("node: unwrapped content key has %d bytes, want %d", len(contentKey), ContentKeyBytes)
	}
	return contentKey, nil
}

// contentHeaderBytes returns the canonical bytes of a bundle header. They are
// both the AEAD associated data and the signed material.
func contentHeaderBytes(header *ContentHeader) ([]byte, error) {
	raw, err := json.Marshal(header)
	if err != nil {
		return nil, fmt.Errorf("node: encode content header: %w", err)
	}
	canonical, err := canonicalJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("node: canonicalize content header: %w", err)
	}
	return canonical, nil
}

// newContentKeyAndNonce returns a fresh 256-bit content key and GCM nonce.
func newContentKeyAndNonce() (contentKey, nonce []byte, err error) {
	contentKey = make([]byte, ContentKeyBytes)
	if _, err := rand.Read(contentKey); err != nil {
		return nil, nil, fmt.Errorf("node: content key: %w", err)
	}
	nonce = make([]byte, ContentNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, fmt.Errorf("node: content nonce: %w", err)
	}
	return contentKey, nonce, nil
}

// sealContentWithKey encrypts a plaintext payload under a caller-supplied
// content key and nonce. The nonce is part of the signed header, so it must be
// chosen before the header bytes are canonicalized.
func sealContentWithKey(contentKey, nonce, aad, plaintext []byte) ([]byte, error) {
	if len(contentKey) != ContentKeyBytes {
		return nil, fmt.Errorf("node: content key has %d bytes, want %d", len(contentKey), ContentKeyBytes)
	}
	if len(nonce) != ContentNonceBytes {
		return nil, fmt.Errorf("node: content nonce has %d bytes, want %d", len(nonce), ContentNonceBytes)
	}
	block, err := aes.NewCipher(contentKey)
	if err != nil {
		return nil, fmt.Errorf("node: content cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("node: content GCM: %w", err)
	}
	return gcm.Seal(nil, nonce, plaintext, aad), nil
}

// openContent decrypts a bundle payload under a content key.
func openContent(contentKey, nonce, ciphertext, aad []byte) ([]byte, error) {
	if len(contentKey) != ContentKeyBytes {
		return nil, fmt.Errorf("node: content key has %d bytes, want %d", len(contentKey), ContentKeyBytes)
	}
	if len(nonce) != ContentNonceBytes {
		return nil, fmt.Errorf("node: content nonce has %d bytes, want %d", len(nonce), ContentNonceBytes)
	}
	block, err := aes.NewCipher(contentKey)
	if err != nil {
		return nil, fmt.Errorf("node: content cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("node: content GCM: %w", err)
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, fmt.Errorf("node: content did not decrypt (wrong content key, tampered header/ciphertext, or wrong recipient)")
	}
	return plaintext, nil
}

// contentBundleSigningBytes returns the bytes an author signs for a bundle:
// the domain, the canonical signed header, and the hash of the ciphertext. The
// raw bundle file SHA-256 is separately referenced by the signed checkpoint.
func contentBundleSigningBytes(headerBytes, ciphertext []byte) []byte {
	material := make([]byte, 0, len(ContentBundleDomain)+len(headerBytes)+1+64)
	material = append(material, []byte(ContentBundleDomain)...)
	material = append(material, headerBytes...)
	material = append(material, '\n')
	material = append(material, []byte(sha256Hex(ciphertext))...)
	return material
}

// contentAAD returns the AEAD associated data for a bundle payload.
func contentAAD(headerBytes []byte) []byte {
	material := make([]byte, 0, len(ContentAADDomain)+len(headerBytes))
	material = append(material, []byte(ContentAADDomain)...)
	material = append(material, headerBytes...)
	return material
}

// contentCiphertextSHA256 is the hash of the raw (decoded) ciphertext bytes.
func contentCiphertextSHA256(ciphertext []byte) string {
	return sha256Hex(ciphertext)
}

// fingerprintOfPublicKeyText parses and fingerprints an Ed25519 public key.
func fingerprintOfEd25519Text(text string) (string, error) {
	publicKey, err := ParsePublicKey(text)
	if err != nil {
		return "", err
	}
	return ed25519Fingerprint(publicKey), nil
}

// fingerprintOfEncText parses and fingerprints an X25519 public key.
func fingerprintOfEncText(text string) (string, error) {
	publicKey, err := parseEncPublicKey(text)
	if err != nil {
		return "", err
	}
	return x25519Fingerprint(publicKey), nil
}

// hexDecodeStrict decodes an expected lowercase hex string of n bytes.
func hexDecodeStrict(value string, bytes int) ([]byte, error) {
	if len(value) != bytes*2 {
		return nil, fmt.Errorf("expected %d hex characters, got %d", bytes*2, len(value))
	}
	decoded, err := hex.DecodeString(value)
	if err != nil {
		return nil, err
	}
	return decoded, nil
}
