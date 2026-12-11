package secrets

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type fixture struct {
	KeyText   string `json:"keyText"`
	Plaintext string `json:"plaintext"`
	Envelope  string `json:"envelope"`
}

func loadFixture(t *testing.T) fixture {
	t.Helper()
	raw, err := os.ReadFile("../../../protocol/fixtures/secret-envelope.json")
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestOpenSharedFixture(t *testing.T) {
	f := loadFixture(t)
	got, err := New(f.KeyText).Open(f.Envelope)
	if err != nil {
		t.Fatal(err)
	}
	if got != f.Plaintext {
		t.Fatalf("got %q want %q", got, f.Plaintext)
	}
}

func TestSealOpenRoundTrip(t *testing.T) {
	b := New("k")
	env, err := b.Seal("hello")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(env, "v1:") {
		t.Fatalf("missing version prefix: %s", env)
	}
	got, err := b.Open(env)
	if err != nil || got != "hello" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestOpenRejectsBadInput(t *testing.T) {
	f := loadFixture(t)
	tampered := f.Envelope[:len(f.Envelope)-2] + "AA"
	cases := map[string]struct{ key, env string }{
		"wrong key":      {"other-key", f.Envelope},
		"tampered":       {f.KeyText, tampered},
		"unknown prefix": {f.KeyText, "v9:" + strings.TrimPrefix(f.Envelope, "v1:")},
		"garbage":        {f.KeyText, "not-an-envelope"},
	}
	for name, c := range cases {
		if _, err := New(c.key).Open(c.env); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestOpenJSONEmptyEnvelope(t *testing.T) {
	var out map[string]string
	if err := New("k").OpenJSON("", &out); err != nil {
		t.Fatal(err)
	}
	if out != nil {
		t.Fatalf("expected nil map for empty envelope, got %v", out)
	}
}
