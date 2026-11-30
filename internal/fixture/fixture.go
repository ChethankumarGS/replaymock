// Package fixture defines ReplayMock's recorded-interaction model:
// deterministic request-signature hashing and YAML persistence for
// HTTP request/response fixtures and captured PostgreSQL queries.
package fixture

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// HTTPFixture is one recorded HTTP round trip.
type HTTPFixture struct {
	Signature   string          `yaml:"signature"`
	RecordedAt  string          `yaml:"recorded_at"`
	Request     RecordedRequest `yaml:"request"`
	Response    RecordedReply   `yaml:"response"`
	RepeatCount int             `yaml:"repeat_count,omitempty"`
}

// RecordedRequest is the matching-relevant part of an HTTP request.
// Hop-by-hop and volatile headers are dropped at capture time.
type RecordedRequest struct {
	Method  string            `yaml:"method"`
	Path    string            `yaml:"path"`
	Query   map[string]string `yaml:"query,omitempty"`
	Headers map[string]string `yaml:"headers,omitempty"`
	Body    string            `yaml:"body,omitempty"`
}

// RecordedReply is the stored HTTP response served during replay.
type RecordedReply struct {
	Status  int               `yaml:"status"`
	Headers map[string]string `yaml:"headers,omitempty"`
	Body    string            `yaml:"body,omitempty"`
}

// PGQuery is one captured PostgreSQL simple-protocol query.
type PGQuery struct {
	Query      string `yaml:"query"`
	StartedAt  string `yaml:"started_at"`
	DurationMs int64  `yaml:"duration_ms"`
	Tag        string `yaml:"tag,omitempty"` // e.g. "SELECT 3" from CommandComplete
	Error      string `yaml:"error,omitempty"`
}

// skippedRequestHeaders are connection-scoped or volatile headers that must
// not participate in request matching.
var skippedRequestHeaders = map[string]bool{
	"Accept-Encoding":   true,
	"Connection":        true,
	"Content-Length":    true,
	"Forwarded":         true,
	"Proxy-Connection":  true,
	"User-Agent":        true,
	"X-Forwarded-For":   true,
	"X-Forwarded-Host":  true,
	"X-Forwarded-Proto": true,
	"X-Real-Ip":         true,
}

var skippedResponseHeaders = map[string]bool{
	"Connection":        true,
	"Content-Length":    true,
	"Date":              true,
	"Transfer-Encoding": true,
}

// Signature returns the deterministic identity of an incoming request:
// sha256 over method, path, canonicalized query pairs and the body digest.
// The same logical request always hashes to the same signature regardless
// of query-parameter order.
func Signature(method, path string, rawQuery string, body []byte) string {
	canon := canonicalQuery(rawQuery)
	bodySum := sha256.Sum256(body)
	h := sha256.New()
	h.Write([]byte(strings.ToUpper(method)))
	h.Write([]byte("\n"))
	h.Write([]byte(path))
	h.Write([]byte("\n"))
	h.Write([]byte(canon))
	h.Write([]byte("\n"))
	h.Write([]byte(hex.EncodeToString(bodySum[:])))
	return hex.EncodeToString(h.Sum(nil))
}

// canonicalQuery renders query parameters in a stable order (keys sorted,
// values sorted within each key) so ordering differences do not change the
// signature. Repeated keys are preserved as repeated entries.
func canonicalQuery(raw string) string {
	if raw == "" {
		return ""
	}
	vals, err := url.ParseQuery(raw)
	if err != nil {
		return raw // unparseable queries fall back to the raw string
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var pairs []string
	for _, k := range keys {
		vs := append([]string(nil), vals[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			pairs = append(pairs, k+"="+v)
		}
	}
	return strings.Join(pairs, "&")
}

// CaptureRequest converts a live request into its recorded form.
func CaptureRequest(r *http.Request, body []byte) RecordedRequest {
	q := map[string]string{}
	if r.URL.RawQuery != "" {
		if vals, err := url.ParseQuery(r.URL.RawQuery); err == nil {
			keys := make([]string, 0, len(vals))
			for k := range vals {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				q[k] = strings.Join(vals[k], ",")
			}
		}
	}
	headers := map[string]string{}
	for k, vs := range r.Header {
		if skippedRequestHeaders[http.CanonicalHeaderKey(k)] {
			continue
		}
		headers[k] = strings.Join(vs, ", ")
	}
	return RecordedRequest{
		Method:  strings.ToUpper(r.Method),
		Path:    r.URL.Path,
		Query:   q,
		Headers: headers,
		Body:    string(body),
	}
}

// CaptureResponse stores a live response for replay.
func CaptureResponse(status int, header http.Header, body []byte) RecordedReply {
	headers := map[string]string{}
	for k, vs := range header {
		if skippedResponseHeaders[http.CanonicalHeaderKey(k)] {
			continue
		}
		headers[k] = strings.Join(vs, ", ")
	}
	return RecordedReply{Status: status, Headers: headers, Body: string(body)}
}

// Store is a directory of YAML fixture files, one per HTTP signature,
// plus an optional pg_queries.yaml capture list.
type Store struct {
	Dir      string
	Fixtures map[string]*HTTPFixture
	Queries  []PGQuery
}

const pgFile = "pg_queries.yaml"

// Load reads every fixture file in dir. A missing directory is an empty store.
func Load(dir string) (*Store, error) {
	s := &Store{Dir: dir, Fixtures: map[string]*HTTPFixture{}}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") || e.Name() == pgFile {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		var f HTTPFixture
		if err := yaml.Unmarshal(data, &f); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", e.Name(), err)
		}
		s.Fixtures[f.Signature] = &f
	}
	if data, err := os.ReadFile(filepath.Join(dir, pgFile)); err == nil {
		var list struct {
			Queries []PGQuery `yaml:"queries"`
		}
		if err := yaml.Unmarshal(data, &list); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", pgFile, err)
		}
		s.Queries = list.Queries
	}
	return s, nil
}

// Add records an HTTP fixture. The first recording of a signature wins, so
// replay is deterministic; repeats only bump the repeat counter.
func (s *Store) Add(f *HTTPFixture) (isNew bool, err error) {
	if existing, ok := s.Fixtures[f.Signature]; ok {
		existing.RepeatCount++
		return false, s.writeHTTP(existing)
	}
	s.Fixtures[f.Signature] = f
	return true, s.writeHTTP(f)
}

func (s *Store) writeHTTP(f *HTTPFixture) error {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	data, err := yaml.Marshal(f)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.Dir, f.Signature[:16]+".yaml"), data, 0o644)
}

// AddQuery appends a captured PostgreSQL query and persists the capture list.
func (s *Store) AddQuery(q PGQuery) error {
	s.Queries = append(s.Queries, q)
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	data, err := yaml.Marshal(struct {
		Queries []PGQuery `yaml:"queries"`
	}{s.Queries})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.Dir, pgFile), data, 0o644)
}

// Now is the wall clock used at capture time (a var so tests can pin it).
var Now = time.Now
