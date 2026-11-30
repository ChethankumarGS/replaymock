# ReplayMock — HTTP & SQL Traffic Recorder for Deterministic Test Generation

ReplayMock is a lightweight Go CLI that sits between your service and its
dependencies, records the traffic to plain YAML fixtures, and replays the
recorded HTTP responses later — so integration tests run against exact
response fixtures with no live external dependencies.

## What the code in this repo actually does

| Command | What it does | Verified |
| --- | --- | --- |
| `replaymock record` | Reverse-proxies HTTP to a live target, captures each request/response pair (method, path, canonicalized query, filtered headers, body) into one YAML fixture per request signature | Yes — `go test ./internal/httpproxy`, plus a live local demo run (see `samples/fixtures/`) |
| `replaymock replay` | Answers incoming requests from stored fixtures, keyed by the same deterministic signature. The upstream is never contacted. A request with no fixture gets `404` and a JSON body naming the missing signature, so drift between code and fixtures is loud | Yes — same tests and demo; replay verified with the backend process killed |
| `replaymock pgrecord` | TCP relay in front of PostgreSQL that frame-parses the wire protocol and captures simple-protocol (`'Q'`) queries — SQL text, duration, `CommandComplete` tag or error message — into `pg_queries.yaml` | Yes — `go test ./internal/pgproxy` drives a real wire-protocol conversation (startup, `Q`, `C`, `E`, `X`) through the relay against a fake backend and asserts the captures |
| `replaymock ls` | Lists recorded fixtures and captured queries | Yes — see demo output below |

How matching works: the request signature is
`sha256(method + path + canonical query + sha256(body))`. Query parameters are
canonicalized (keys sorted, values sorted), so `?b=2&a=1` and `?a=1&b=2` map to
the same fixture. Volatile headers (`Date`, `Content-Length`, `User-Agent`,
forwarding headers, …) are excluded at capture time. The first recording of a
signature wins, so replay is deterministic; repeats only bump a counter.

## Honest limits

- **PostgreSQL replay is not implemented.** `pgrecord` captures queries so
  they can be reviewed or turned into test cases by hand; it does not answer
  them. Only HTTP is replayed.
- **PostgreSQL capture requires `sslmode=disable`.** If the client negotiates
  TLS (the default for most drivers), the stream is opaque to a passive relay;
  the proxy keeps relaying but captures nothing. It logs when this happens.
- Only the simple query protocol (`'Q'` messages) is captured, not the
  extended protocol (prepared statements) that most drivers use by default.
  `psql` uses the simple protocol for one-shot `-c` queries.
- Responses are stored as UTF-8 text. Binary payloads are not preserved
  faithfully yet.

## Build and test

Requires Go 1.24+.

```sh
go build ./cmd/replaymock
go test ./...
```

CI (`.github/workflows/ci.yml`) runs `gofmt -l`, `go vet` and `go test ./...`
on every push.

## Quick start

Record against a live service:

```sh
replaymock record -listen :18080 -target http://localhost:8080 -dir fixtures
# point your app at http://localhost:18080 instead of the real service
```

Replay with the live service off:

```sh
replaymock replay -listen :18081 -dir fixtures
# point your tests at http://localhost:18081
```

Capture PostgreSQL queries (client must connect with `sslmode=disable`):

```sh
replaymock pgrecord -listen :15432 -target localhost:5432 -dir fixtures
psql "host=localhost port=15432 sslmode=disable" -c 'select 1'
```

List what you captured:

```sh
replaymock ls -dir fixtures
```

## Demo run (reproduced from `samples/fixtures/`)

These fixtures were recorded against a throwaway local backend
(`examples/demo_backend.py`) and then replayed with the backend stopped:

```text
$ replaymock ls -dir samples/fixtures
3 HTTP fixtures, 0 captured queries in samples/fixtures

4fa5411a864c6638  GET /users/42 -> 200  (2026-11-30T10:35:25Z, 1x seen)
52332de0ccf4d5a3  POST /orders -> 201  (2026-11-30T10:35:25Z, 1x seen)
a6c68a49a8ebc051  GET /health -> 200  (2026-11-30T10:35:25Z, 1x seen)
```

Replaying `GET /users/42?include=plan` returns the recorded body byte-for-byte
(`{"id": 42, "name": "Ada", "plan": "pro"}`) with an `X-ReplayMock: hit`
header; an unrecorded path returns `404` with the missing signature in JSON.
`examples/demo.sh` replays this end to end.

## Layout

```text
cmd/replaymock/        CLI entry point (record / replay / pgrecord / ls)
internal/fixture/      signature hashing + YAML store
internal/httpproxy/    record (reverse proxy) and replay (fixture server)
internal/pgproxy/      PostgreSQL wire-protocol relay with query capture
examples/              demo backend + end-to-end demo script
samples/fixtures/      genuinely recorded YAML fixtures from the demo run
```

## License

MIT — see [LICENSE](LICENSE).
