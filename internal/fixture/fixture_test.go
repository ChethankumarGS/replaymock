package fixture

import (
	"path/filepath"
	"testing"
)

func TestSignatureStableAcrossQueryOrder(t *testing.T) {
	a := Signature("GET", "/users", "b=2&a=1", nil)
	b := Signature("GET", "/users", "a=1&b=2", nil)
	if a != b {
		t.Fatalf("query order changed the signature: %s != %s", a, b)
	}
}

func TestSignatureDistinguishesRequests(t *testing.T) {
	base := Signature("GET", "/users", "a=1", nil)
	cases := map[string]string{
		"method": Signature("POST", "/users", "a=1", nil),
		"path":   Signature("GET", "/users/2", "a=1", nil),
		"query":  Signature("GET", "/users", "a=2", nil),
		"body":   Signature("GET", "/users", "a=1", []byte(`{"x":1}`)),
	}
	for name, sig := range cases {
		if sig == base {
			t.Fatalf("%s change did not change the signature", name)
		}
	}
}

func TestCanonicalQueryKeepsRepeatedKeys(t *testing.T) {
	got := canonicalQuery("tag=b&tag=a")
	if got != "tag=a&tag=b" {
		t.Fatalf("canonicalQuery = %q, want %q", got, "tag=a&tag=b")
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := &HTTPFixture{
		Signature:  Signature("GET", "/ping", "", nil),
		RecordedAt: "2026-01-01T00:00:00Z",
		Request:    RecordedRequest{Method: "GET", Path: "/ping"},
		Response:   RecordedReply{Status: 200, Headers: map[string]string{"Content-Type": "text/plain"}, Body: "pong"},
	}
	isNew, err := s.Add(f)
	if err != nil || !isNew {
		t.Fatalf("first Add: isNew=%v err=%v", isNew, err)
	}
	isNew, err = s.Add(f)
	if err != nil || isNew {
		t.Fatalf("second Add should be a repeat: isNew=%v err=%v", isNew, err)
	}

	reloaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reloaded.Fixtures[f.Signature]
	if !ok {
		t.Fatalf("fixture %s not found after reload", f.Signature)
	}
	if got.Response.Status != 200 || got.Response.Body != "pong" {
		t.Fatalf("reloaded fixture mismatch: %+v", got.Response)
	}
	if got.RepeatCount != 1 {
		t.Fatalf("RepeatCount = %d, want 1", got.RepeatCount)
	}
}

func TestQueryCaptureRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddQuery(PGQuery{Query: "SELECT 1", StartedAt: "2026-01-01T00:00:00Z", DurationMs: 3, Tag: "SELECT 1"}); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Queries) != 1 || reloaded.Queries[0].Query != "SELECT 1" {
		t.Fatalf("queries = %+v", reloaded.Queries)
	}
	if _, err := Load(filepath.Join(dir, "does-not-exist")); err != nil {
		t.Fatalf("missing dir should load as empty store: %v", err)
	}
}
