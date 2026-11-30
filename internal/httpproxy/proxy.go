// Package httpproxy implements ReplayMock's two HTTP modes: record, a
// reverse proxy that forwards traffic to a live target and stores each
// round trip as a YAML fixture, and replay, a server that answers requests
// from stored fixtures without contacting the target.
package httpproxy

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"

	"github.com/ChethankumarGS/replaymock/internal/fixture"
)

// RecordHandler proxies requests to target and stores every round trip.
type RecordHandler struct {
	target *url.URL
	store  *fixture.Store
	proxy  *httputil.ReverseProxy
	onSave func(sig string, isNew bool)
}

// NewRecordHandler builds the recording proxy for target (scheme + host,
// e.g. "http://localhost:8080"). onSave, if set, is called after each
// fixture is written.
func NewRecordHandler(target *url.URL, store *fixture.Store, onSave func(sig string, isNew bool)) *RecordHandler {
	h := &RecordHandler{target: target, store: store, onSave: onSave}
	p := httputil.NewSingleHostReverseProxy(target)
	// NewSingleHostReverseProxy joins target.Path with the incoming path;
	// ReplayMock targets are hosts, so target.Path is empty and paths pass
	// through unchanged.
	p.ModifyResponse = h.capture
	p.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Printf("replaymock record: upstream error for %s %s: %v", r.Method, r.URL.Path, err)
		http.Error(w, "replaymock: upstream error: "+err.Error(), http.StatusBadGateway)
	}
	h.proxy = p
	return h
}

func (h *RecordHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "replaymock: reading request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	// Stash the captured request for ModifyResponse, which runs after the
	// upstream answers. Concurrent requests each carry their own context.
	ctx := withCaptured(r.Context(), &captured{req: r, body: body})
	h.proxy.ServeHTTP(w, r.WithContext(ctx))
}

func (h *RecordHandler) capture(resp *http.Response) error {
	c := fromCaptured(resp.Request.Context())
	if c == nil {
		return nil
	}
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	resp.Body = io.NopCloser(bytes.NewReader(respBody))
	sig := fixture.Signature(c.req.Method, c.req.URL.Path, c.req.URL.RawQuery, c.body)
	f := &fixture.HTTPFixture{
		Signature:  sig,
		RecordedAt: fixture.Now().UTC().Format("2006-01-02T15:04:05Z"),
		Request:    fixture.CaptureRequest(c.req, c.body),
		Response:   fixture.CaptureResponse(resp.StatusCode, resp.Header, respBody),
	}
	isNew, err := h.store.Add(f)
	if err != nil {
		log.Printf("replaymock record: saving fixture %s: %v", sig[:16], err)
		return nil // a failed save must not break the proxied response
	}
	if h.onSave != nil {
		h.onSave(sig, isNew)
	}
	return nil
}

// ReplayHandler answers requests from stored fixtures. A request whose
// signature has no fixture gets 404 and a JSON body naming the missing
// signature, so drift between code and fixtures is loud, not silent.
type ReplayHandler struct {
	store *fixture.Store
	onHit func(sig string, hit bool)
}

func NewReplayHandler(store *fixture.Store, onHit func(sig string, hit bool)) *ReplayHandler {
	return &ReplayHandler{store: store, onHit: onHit}
}

func (h *ReplayHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "replaymock: reading request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	sig := fixture.Signature(r.Method, r.URL.Path, r.URL.RawQuery, body)
	f, ok := h.store.Fixtures[sig]
	if !ok {
		if h.onHit != nil {
			h.onHit(sig, false)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-ReplayMock", "miss")
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{
			"error":     "no recorded fixture for this request",
			"signature": sig,
			"hint":      "run replaymock record against the live service to capture it",
		})
		return
	}
	if h.onHit != nil {
		h.onHit(sig, true)
	}
	for k, v := range f.Response.Headers {
		w.Header().Set(k, v)
	}
	w.Header().Set("X-ReplayMock", "hit")
	w.WriteHeader(f.Response.Status)
	io.WriteString(w, f.Response.Body)
}
