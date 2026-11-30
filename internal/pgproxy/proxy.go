// Package pgproxy is ReplayMock's PostgreSQL capture side: a TCP relay that
// frames the frontend/backend wire protocol well enough to record simple
// ('Q') queries and their outcomes into pg_queries.yaml. It is a passive
// relay - bytes flow through untouched - so any libpq-compatible client
// works. Capture requires a plain connection (sslmode=disable): when a
// client negotiates TLS the stream becomes opaque and the proxy keeps
// relaying but stops capturing.
package pgproxy

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"github.com/ChethankumarGS/replaymock/internal/fixture"
)

// Proxy relays PostgreSQL connections to Target, capturing simple-protocol
// queries into Store.
type Proxy struct {
	Target string
	Store  *fixture.Store
	OnSave func(q fixture.PGQuery)
}

// ListenAndServe accepts connections on ln until it is closed.
func (p *Proxy) ListenAndServe(ln net.Listener) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go p.handle(c)
	}
}

func (p *Proxy) handle(client net.Conn) {
	defer client.Close()
	server, err := net.DialTimeout("tcp", p.Target, 10*time.Second)
	if err != nil {
		log.Printf("replaymock pgrecord: dialing %s: %v", p.Target, err)
		return
	}
	defer server.Close()

	br := bufio.NewReader(client)
	// Startup packet: 4-byte length, 4-byte protocol code, then parameters.
	hdr := make([]byte, 8)
	if _, err := io.ReadFull(br, hdr); err != nil {
		return
	}
	length := int(binary.BigEndian.Uint32(hdr[0:4]))
	code := binary.BigEndian.Uint32(hdr[4:8])
	if length < 8 || length > 1<<20 {
		log.Printf("replaymock pgrecord: invalid startup length %d", length)
		return
	}
	rest := make([]byte, length-8)
	if _, err := io.ReadFull(br, rest); err != nil {
		return
	}
	if _, err := server.Write(append(append([]byte{}, hdr...), rest...)); err != nil {
		return
	}

	if code == 80877103 || code == 80877104 { // SSLRequest / GSSENCRequest
		// The one-byte server reply and everything after is relayed without
		// framing: a rejected request is followed by a second startup packet,
		// an accepted one by TLS. Either way capture cannot continue safely.
		log.Printf("replaymock pgrecord: TLS negotiation on connection, capture disabled (use sslmode=disable to capture)")
		done := make(chan struct{}, 2)
		go func() { io.Copy(server, br); done <- struct{}{} }()
		go func() { io.Copy(client, server); done <- struct{}{} }()
		<-done
		return
	}

	sess := &session{store: p.Store, onSave: p.OnSave}
	done := make(chan struct{}, 2)
	go func() {
		copyFramed(br, server, func(typ byte, payload []byte) { sess.clientMsg(typ, payload) })
		done <- struct{}{}
	}()
	go func() {
		copyFramed(bufio.NewReader(server), client, func(typ byte, payload []byte) { sess.serverMsg(typ, payload) })
		done <- struct{}{}
	}()
	<-done
}

// session tracks the in-flight query for one relayed connection. The client
// and server relay goroutines both touch it, so access is mutex-guarded.
type session struct {
	store  *fixture.Store
	onSave func(fixture.PGQuery)

	mu      sync.Mutex
	pending []pendingQuery // FIFO: clients may pipeline several simple queries
}

type pendingQuery struct {
	text    string
	started time.Time
}

func (s *session) clientMsg(typ byte, payload []byte) {
	if typ != 'Q' || len(payload) == 0 {
		return
	}
	s.mu.Lock()
	s.pending = append(s.pending, pendingQuery{text: string(payload[:len(payload)-1]), started: time.Now()}) // trailing NUL
	s.mu.Unlock()
}

func (s *session) serverMsg(typ byte, payload []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		return
	}
	var tag, errText string
	switch typ {
	case 'C': // CommandComplete
		tag = string(payload[:len(payload)-1])
	case 'E': // ErrorResponse
		errText = parseError(payload)
	default:
		return
	}
	q := s.pending[0]
	s.pending = s.pending[1:]
	rec := fixture.PGQuery{
		Query:      q.text,
		StartedAt:  q.started.UTC().Format("2006-01-02T15:04:05Z"),
		DurationMs: time.Since(q.started).Milliseconds(),
		Tag:        tag,
		Error:      errText,
	}
	if err := s.store.AddQuery(rec); err != nil {
		log.Printf("replaymock pgrecord: saving query: %v", err)
	}
	if s.onSave != nil {
		s.onSave(rec)
	}
}

// copyFramed copies framed protocol messages from r to w, calling onMsg for
// each complete message (type byte + length-prefixed payload).
func copyFramed(r *bufio.Reader, w net.Conn, onMsg func(typ byte, payload []byte)) {
	hdr := make([]byte, 5)
	for {
		if _, err := io.ReadFull(r, hdr); err != nil {
			return
		}
		length := int(binary.BigEndian.Uint32(hdr[1:5]))
		if length < 4 || length > 1<<24 {
			return
		}
		payload := make([]byte, length-4)
		if _, err := io.ReadFull(r, payload); err != nil {
			return
		}
		if _, err := w.Write(append(append([]byte{}, hdr...), payload...)); err != nil {
			return
		}
		onMsg(hdr[0], payload)
	}
}

// parseError extracts the human-readable message field ('M') from an
// ErrorResponse payload of tag/NUL-string pairs.
func parseError(payload []byte) string {
	for i := 0; i < len(payload); {
		field := payload[i]
		if field == 0 {
			break
		}
		j := i + 1
		for j < len(payload) && payload[j] != 0 {
			j++
		}
		if field == 'M' {
			return string(payload[i+1 : j])
		}
		i = j + 1
	}
	return fmt.Sprintf("postgres error (%d bytes)", len(payload))
}
