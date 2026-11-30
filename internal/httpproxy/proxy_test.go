package httpproxy

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ChethankumarGS/replaymock/internal/fixture"
)

// statefulBackend changes its answer between calls, which is exactly what
// replay must protect a test suite from.
func statefulBackend(t *testing.T) *httptest.Server {
	t.Helper()
	calls := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Backend-Call", fmt.Sprint(calls))
		fmt.Fprintf(w, `{"call":%d,"path":%q}`, calls, r.URL.Path)
	}))
}

func recordThrough(t *testing.T, backend *httptest.Server, store *fixture.Store) *httptest.Server {
	t.Helper()
	u, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewServer(NewRecordHandler(u, store, nil))
}

func TestRecordThenReplayWithoutBackend(t *testing.T) {
	backend := statefulBackend(t)
	store, err := fixture.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := recordThrough(t, backend, store)

	// Record the same logical request twice (query order shuffled).
	for _, q := range []string{"b=2&a=1", "a=1&b=2"} {
		resp, err := http.Get(rec.URL + "/items?" + q)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if len(store.Fixtures) != 1 {
		t.Fatalf("recorded %d fixtures, want 1 (dedup by signature)", len(store.Fixtures))
	}

	backend.Close() // the live service is gone
	replay := httptest.NewServer(NewReplayHandler(store, nil))
	defer replay.Close()

	resp, err := http.Get(replay.URL + "/items?a=1&b=2")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), `"call":1`) {
		t.Fatalf("replay must serve the first recorded response deterministically, got %s", body)
	}
	if got := resp.Header.Get("X-ReplayMock"); got != "hit" {
		t.Fatalf("X-ReplayMock = %q, want hit", got)
	}
}

func TestReplayMissIsLoud(t *testing.T) {
	store, err := fixture.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	replay := httptest.NewServer(NewReplayHandler(store, nil))
	defer replay.Close()

	resp, err := http.Post(replay.URL+"/never-recorded", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "signature") {
		t.Fatalf("miss body should name the missing signature, got %s", body)
	}
}

func TestRecordCapturesPostBody(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"echo":%s}`, b)
	}))
	defer backend.Close()
	store, err := fixture.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := recordThrough(t, backend, store)
	defer rec.Close()

	payload := `{"name":"widget"}`
	resp, err := http.Post(rec.URL+"/echo", "application/json", strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if len(store.Fixtures) != 1 {
		t.Fatalf("recorded %d fixtures, want 1", len(store.Fixtures))
	}
	for _, f := range store.Fixtures {
		if f.Request.Body != payload {
			t.Fatalf("captured body = %q, want %q", f.Request.Body, payload)
		}
		if !strings.Contains(f.Response.Body, "widget") {
			t.Fatalf("captured response = %q", f.Response.Body)
		}
	}
}
