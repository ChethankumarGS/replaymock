package pgproxy

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/ChethankumarGS/replaymock/internal/fixture"
)

// fakePostgres speaks just enough of the backend wire protocol for an
// end-to-end capture test: auth-ok on startup, CommandComplete for the
// "SET ..." query, ErrorResponse for anything else.
func fakePostgres(t *testing.T, ln net.Listener) {
	t.Helper()
	conn, err := ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	br := bufio.NewReader(conn)

	readMsg := func() (byte, []byte, error) {
		hdr := make([]byte, 5)
		if _, err := io.ReadFull(br, hdr); err != nil {
			return 0, nil, err
		}
		n := int(binary.BigEndian.Uint32(hdr[1:5])) - 4
		payload := make([]byte, n)
		_, err := io.ReadFull(br, payload)
		return hdr[0], payload, err
	}
	send := func(typ byte, payload []byte) {
		msg := append([]byte{typ, 0, 0, 0, 0}, payload...)
		binary.BigEndian.PutUint32(msg[1:5], uint32(len(payload)+4))
		conn.Write(msg)
	}

	// Startup packet (no type byte).
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(br, hdr); err != nil {
		return
	}
	startup := make([]byte, int(binary.BigEndian.Uint32(hdr))-4)
	io.ReadFull(br, startup)
	send('R', []byte{0, 0, 0, 0})                   // AuthenticationOk
	send('S', []byte("server_version\x0015.0\x00")) // ParameterStatus
	send('Z', []byte{'I'})                          // ReadyForQuery

	for {
		typ, payload, err := readMsg()
		if err != nil {
			return
		}
		switch typ {
		case 'Q':
			if len(payload) > 0 && payload[0] == 'S' && payload[1] == 'E' && payload[2] == 'T' {
				send('C', []byte("SET\x00"))
			} else {
				errPayload := append([]byte{'S'}, []byte("ERROR\x00")...)
				errPayload = append(errPayload, 'M')
				errPayload = append(errPayload, []byte(`relation "broken" does not exist`)...)
				errPayload = append(errPayload, 0, 0)
				send('E', errPayload)
			}
			send('Z', []byte{'I'})
		case 'X':
			return
		}
	}
}

// wireClient is a minimal PostgreSQL frontend for the test.
func wireClient(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// Startup: length, protocol 3.0, "user\0test\0\0".
	params := []byte("user\x00test\x00\x00")
	startup := make([]byte, 8+len(params))
	binary.BigEndian.PutUint32(startup[0:4], uint32(len(startup)))
	binary.BigEndian.PutUint32(startup[4:8], 196608)
	copy(startup[8:], params)
	conn.Write(startup)

	query := func(q string) {
		msg := append([]byte{'Q', 0, 0, 0, 0}, []byte(q)...)
		msg = append(msg, 0)
		binary.BigEndian.PutUint32(msg[1:5], uint32(len(msg)-1))
		conn.Write(msg)
	}
	query("SET search_path TO public")
	query("SELECT broken FROM nowhere")
	term := []byte{'X', 0, 0, 0, 4}
	conn.Write(term)

	// Drain until the proxy closes so all captures land on disk.
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	io.Copy(io.Discard, conn)
}

func TestCapturesQueriesThroughRealWireRelay(t *testing.T) {
	backendLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backendLn.Close()
	go fakePostgres(t, backendLn)

	store, err := fixture.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxyLn.Close()
	p := &Proxy{Target: backendLn.Addr().String(), Store: store}
	go p.ListenAndServe(proxyLn)

	wireClient(t, proxyLn.Addr().String())

	deadline := time.Now().Add(2 * time.Second)
	for len(store.Queries) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(store.Queries) != 2 {
		t.Fatalf("captured %d queries, want 2", len(store.Queries))
	}
	if store.Queries[0].Query != "SET search_path TO public" || store.Queries[0].Tag != "SET" {
		t.Fatalf("first capture = %+v", store.Queries[0])
	}
	if store.Queries[1].Error != `relation "broken" does not exist` {
		t.Fatalf("second capture error = %q", store.Queries[1].Error)
	}

	// The capture list must round-trip through disk.
	reloaded, err := fixture.Load(store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Queries) != 2 {
		t.Fatalf("reloaded %d queries, want 2", len(reloaded.Queries))
	}
}
