package node

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
)

func testKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return public, private
}

func TestCanonicalJSON(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"key order", `{"b":1,"a":2}`, `{"a":2,"b":1}`},
		{"whitespace", "{\n  \"z\" : [ 1 , 2 ] ,\n  \"a\" : { \"y\": true, \"x\": null }\n}", `{"a":{"x":null,"y":true},"z":[1,2]}`},
		{"string escapes", `{"s":"a\"b\\c\n\t<>&","u":"привет"}`, `{"s":"a\"b\\c\n\t<>&","u":"привет"}`},
		{"control char", `{"s":"\u0001\u001f"}`, `{"s":"\u0001\u001f"}`},
		{"number literal", `{"n":-12,"m":1.5e3}`, `{"m":1.5e3,"n":-12}`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := canonicalJSON([]byte(testCase.raw))
			if err != nil {
				t.Fatalf("canonicalJSON: %v", err)
			}
			if string(got) != testCase.want {
				t.Fatalf("canonicalJSON = %s, want %s", got, testCase.want)
			}
		})
	}
}

func TestCanonicalJSONRejectsTrailing(t *testing.T) {
	if _, err := canonicalJSON([]byte(`{"a":1}{"b":2}`)); err == nil {
		t.Fatal("canonicalJSON accepted trailing JSON")
	}
}

func TestEventSignVerifyAndTamper(t *testing.T) {
	public, private := testKey(t)
	body := LeaseClaimBody{Epoch: 1, TTLMs: 5000, ExpiresAt: 1_000_000_005_000}
	event, err := NewSignedEvent(private, "line-test", "node-a", 1, "", KindLeaseClaim, 1_000_000_000_000, body)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if !isHex64(event.ID) {
		t.Fatalf("event id %q is not a sha256 hex", event.ID)
	}
	if err := VerifyEvent(event, public); err != nil {
		t.Fatalf("verify valid event: %v", err)
	}
	// Deterministic signature and ID: the same event signed again is byte-identical.
	again, err := NewSignedEvent(private, "line-test", "node-a", 1, "", KindLeaseClaim, 1_000_000_000_000, body)
	if err != nil {
		t.Fatalf("re-sign: %v", err)
	}
	if again.ID != event.ID || again.Sig != event.Sig {
		t.Fatal("signing the same event twice produced a different ID or signature")
	}

	// A changed body must fail both the ID and the signature.
	tampered := *event
	tampered.Body = json.RawMessage(strings.Replace(string(event.Body), `"epoch":1`, `"epoch":2`, 1))
	if err := VerifyEvent(&tampered, public); err == nil {
		t.Fatal("tampered body verified")
	}
	// A changed ID fails.
	tampered = *event
	tampered.ID = strings.Repeat("0", 64)
	if err := VerifyEvent(&tampered, public); err == nil {
		t.Fatal("tampered id verified")
	}
	// A changed signature fails.
	tampered = *event
	tampered.Sig = "AAAA"
	if err := VerifyEvent(&tampered, public); err == nil {
		t.Fatal("tampered signature verified")
	}
	// Another key cannot verify.
	otherPublic, _ := testKey(t)
	if err := VerifyEvent(event, otherPublic); err == nil {
		t.Fatal("event verified under a different key")
	}
}

func TestParseEventStrict(t *testing.T) {
	_, private := testKey(t)
	event, err := NewSignedEvent(private, "line-test", "node-a", 1, "", KindLeaseClaim, 1_700_000_000_000, LeaseClaimBody{Epoch: 1, TTLMs: 5000, ExpiresAt: 1_700_000_005_000})
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	parsed, err := ParseEvent(encoded)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if parsed.ID != event.ID || parsed.Seq != event.Seq || parsed.Kind != event.Kind {
		t.Fatalf("round-trip mismatch: %+v", parsed)
	}
	// Unknown envelope field must be rejected (it would sit outside the signature).
	withExtra := bytes.Replace(encoded, []byte(`"sig":`), []byte(`"extra":true,"sig":`), 1)
	if _, err := ParseEvent(withExtra); err == nil {
		t.Fatal("ParseEvent accepted an unknown envelope field")
	}
	// Unknown event kind, blank author, bad prev, non-object body are rejected.
	for name, mutate := range map[string]func([]byte) []byte{
		"kind": func(data []byte) []byte {
			return bytes.Replace(data, []byte(`"kind":"lease/claim"`), []byte(`"kind":"bogus"`), 1)
		},
		"author": func(data []byte) []byte {
			return bytes.Replace(data, []byte(`"author":"node-a"`), []byte(`"author":""`), 1)
		},
		"prev": func(data []byte) []byte { return bytes.Replace(data, []byte(`"prev":""`), []byte(`"prev":"xyz"`), 1) },
		"body": func(data []byte) []byte { return bytes.Replace(data, []byte(`"body":{`), []byte(`"body":[`), 1) },
		"version": func(data []byte) []byte {
			return bytes.Replace(data, []byte(`"v":1`), []byte(`"v":9`), 1)
		},
	} {
		if _, err := ParseEvent(mutate(encoded)); err == nil {
			t.Fatalf("ParseEvent accepted mutated %s", name)
		}
	}
}

func TestNodeIDDerivesFromKey(t *testing.T) {
	public, _ := testKey(t)
	id := NodeID(public)
	if len(id) != len("node-")+32 || !strings.HasPrefix(id, "node-") {
		t.Fatalf("node id %q has unexpected form", id)
	}
	otherPublic, _ := testKey(t)
	if id == NodeID(otherPublic) {
		t.Fatal("two different keys produced the same node id")
	}
}
