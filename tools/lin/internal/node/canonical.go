package node

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"

	"github.com/linhome/lin/internal/journal"
)

// canonicalJSON re-encodes a JSON value with object keys sorted by Unicode code
// point, no insignificant whitespace, numbers written exactly as parsed, and
// strings encoded as UTF-8 with only the mandatory JSON escapes. This is the
// RFC 8785 (JCS) subset the event envelope needs; all keys this package writes
// are ASCII. Two structurally equal values produce identical bytes regardless
// of the original key order or whitespace, which is what makes signatures and
// event IDs stable across writers and readers.
func canonicalJSON(raw []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("parse JSON: %w", err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return nil, err
	}
	var builder bytes.Buffer
	if err := writeCanonicalJSON(&builder, value); err != nil {
		return nil, err
	}
	return builder.Bytes(), nil
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("trailing JSON data")
		}
		return fmt.Errorf("trailing JSON data: %w", err)
	}
	return nil
}

func writeCanonicalJSON(builder *bytes.Buffer, value any) error {
	switch typed := value.(type) {
	case nil:
		builder.WriteString("null")
	case bool:
		if typed {
			builder.WriteString("true")
		} else {
			builder.WriteString("false")
		}
	case string:
		writeCanonicalString(builder, typed)
	case json.Number:
		literal := typed.String()
		if _, err := strconv.ParseFloat(literal, 64); err != nil {
			return fmt.Errorf("invalid JSON number %q", literal)
		}
		builder.WriteString(literal)
	case []any:
		builder.WriteByte('[')
		for index, item := range typed {
			if index > 0 {
				builder.WriteByte(',')
			}
			if err := writeCanonicalJSON(builder, item); err != nil {
				return err
			}
		}
		builder.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		builder.WriteByte('{')
		for index, key := range keys {
			if index > 0 {
				builder.WriteByte(',')
			}
			writeCanonicalString(builder, key)
			builder.WriteByte(':')
			if err := writeCanonicalJSON(builder, typed[key]); err != nil {
				return err
			}
		}
		builder.WriteByte('}')
	default:
		return fmt.Errorf("unsupported JSON value %T", value)
	}
	return nil
}

// writeCanonicalString writes a JSON string with minimal escaping: quote,
// backslash and control characters only; all other runes are literal UTF-8.
func writeCanonicalString(builder *bytes.Buffer, value string) {
	builder.WriteByte('"')
	for _, character := range value {
		switch character {
		case '"':
			builder.WriteString(`\"`)
		case '\\':
			builder.WriteString(`\\`)
		case '\b':
			builder.WriteString(`\b`)
		case '\f':
			builder.WriteString(`\f`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			if character < 0x20 {
				fmt.Fprintf(builder, `\u%04x`, character)
				continue
			}
			builder.WriteRune(character)
		}
	}
	builder.WriteByte('"')
}

// unsignedEvent is the signed part of an event envelope. The signature and the
// ID are not part of the signed bytes; the ID is their hash.
type unsignedEvent struct {
	V      int             `json:"v"`
	Line   string          `json:"line"`
	Author string          `json:"author"`
	Seq    int64           `json:"seq"`
	Kind   string          `json:"kind"`
	Prev   string          `json:"prev"`
	Ts     int64           `json:"ts"`
	Body   json.RawMessage `json:"body"`
}

// signingBytes returns EventDomain followed by canonical(JSON(unsignedEvent)).
// Every field except ID and Sig is bound by the signature.
func signingBytes(event *Event) ([]byte, error) {
	body := event.Body
	if len(body) == 0 {
		body = json.RawMessage(`{}`)
	}
	raw, err := json.Marshal(unsignedEvent{
		V:      event.V,
		Line:   event.Line,
		Author: event.Author,
		Seq:    event.Seq,
		Kind:   event.Kind,
		Prev:   event.Prev,
		Ts:     event.Ts,
		Body:   body,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal unsigned event: %w", err)
	}
	canonical, err := canonicalJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("canonicalize event: %w", err)
	}
	return append([]byte(EventDomain), canonical...), nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// shortID abbreviates a content ID for human output. The full IDs are always
// present in JSON and event fields; forks and faults are keyed by full IDs.
func shortID(id string) string {
	if len(id) <= 12 {
		return id
	}
	return id[:12]
}

// NewSignedEvent builds and signs one event. Prev is the previous event ID in
// the author's own chain ("" for the author's first event).
func NewSignedEvent(private ed25519.PrivateKey, line, author string, seq int64, prev, kind string, ts int64, body any) (*Event, error) {
	encoded, err := marshalBody(body)
	if err != nil {
		return nil, err
	}
	event := &Event{
		V:      EventVersion,
		Line:   line,
		Author: author,
		Seq:    seq,
		Kind:   kind,
		Prev:   prev,
		Ts:     ts,
		Body:   encoded,
	}
	unsigned, err := signingBytes(event)
	if err != nil {
		return nil, err
	}
	event.ID = sha256Hex(unsigned)
	event.Sig = base64.StdEncoding.EncodeToString(ed25519.Sign(private, unsigned))
	return event, nil
}

// ParseEvent decodes one NDJSON event line and checks its envelope shape. It
// does not verify the signature: the author's public key comes from genesis.
// Unknown envelope fields are rejected so nothing can ride outside the signed
// bytes.
func ParseEvent(line []byte) (*Event, error) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return nil, journal.Dataf("empty event line")
	}
	if len(trimmed) > MaxEventLineBytes {
		return nil, journal.Dataf("event line is %d bytes; limit is %d", len(trimmed), MaxEventLineBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	var event Event
	if err := decoder.Decode(&event); err != nil {
		return nil, journal.Dataf("parse event envelope: %v", err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return nil, journal.Dataf("parse event envelope: %v", err)
	}
	if event.V != EventVersion {
		return nil, journal.Dataf("unsupported event version %d (this build reads %d)", event.V, EventVersion)
	}
	switch event.Kind {
	case KindGenesis, KindLeaseClaim, KindLeaseRelease, KindCheckpoint:
	default:
		return nil, journal.Dataf("unknown event kind %q", event.Kind)
	}
	if event.Line == "" {
		return nil, journal.Dataf("event has no line id")
	}
	if event.Author == "" {
		return nil, journal.Dataf("event has no author")
	}
	if event.Seq < 1 {
		return nil, journal.Dataf("event seq must be >= 1 (got %d)", event.Seq)
	}
	if event.Prev != "" && !isHex64(event.Prev) {
		return nil, journal.Dataf("event prev must be empty or a 64-hex event id")
	}
	if event.Ts <= 0 {
		return nil, journal.Dataf("event timestamp must be positive")
	}
	body := bytes.TrimSpace(event.Body)
	if len(body) == 0 || body[0] != '{' {
		return nil, journal.Dataf("event body must be a JSON object")
	}
	if _, err := canonicalJSON(body); err != nil {
		return nil, journal.Dataf("event body is not valid JSON: %v", err)
	}
	if event.Sig == "" {
		return nil, journal.Dataf("event has no signature")
	}
	if _, err := base64.StdEncoding.DecodeString(event.Sig); err != nil {
		return nil, journal.Dataf("event signature is not base64: %v", err)
	}
	return &event, nil
}

// VerifyEvent checks the event ID and Ed25519 signature against the author's
// public key from genesis.
func VerifyEvent(event *Event, publicKey ed25519.PublicKey) error {
	if len(publicKey) != ed25519.PublicKeySize {
		return journal.Dataf("event %s: author %s has no valid public key", shortID(event.ID), event.Author)
	}
	unsigned, err := signingBytes(event)
	if err != nil {
		return journal.Dataf("event %s: %v", shortID(event.ID), err)
	}
	expectedID := sha256Hex(unsigned)
	if event.ID != expectedID {
		return journal.Dataf("event %s: id mismatch (content hashes to %s)", shortID(event.ID), expectedID)
	}
	signature, err := base64.StdEncoding.DecodeString(event.Sig)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return journal.Dataf("event %s: malformed Ed25519 signature", shortID(event.ID))
	}
	if !ed25519.Verify(publicKey, unsigned, signature) {
		return journal.Dataf("event %s: invalid Ed25519 signature for author %s", shortID(event.ID), event.Author)
	}
	return nil
}

func isHex64(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, character := range value {
		switch {
		case character >= '0' && character <= '9':
		case character >= 'a' && character <= 'f':
		default:
			return false
		}
	}
	return true
}

// marshalBody encodes a typed body compactly without HTML escaping.
func marshalBody(value any) (json.RawMessage, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, fmt.Errorf("encode event body: %w", err)
	}
	encoded := bytes.TrimRight(buffer.Bytes(), "\n")
	if !json.Valid(encoded) {
		return nil, fmt.Errorf("encoded event body is not valid JSON")
	}
	return json.RawMessage(append([]byte(nil), encoded...)), nil
}

// decodeBody decodes a typed body and rejects unknown fields.
func decodeBody[T any](raw json.RawMessage) (T, error) {
	var value T
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, err
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return value, err
	}
	return value, nil
}
