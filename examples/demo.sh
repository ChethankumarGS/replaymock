#!/bin/sh
# End-to-end demo: record traffic through the proxy, then replay it with the
# backend stopped. Requires: go build ./cmd/replaymock, python3, curl.
set -e
cd "$(dirname "$0")/.."
BIN=${BIN:-/tmp/replaymock-demo}
FIX=$(mktemp -d)

go build -o "$BIN" ./cmd/replaymock
python3 examples/demo_backend.py & BACKEND=$!
"$BIN" record -listen 127.0.0.1:18098 -target http://127.0.0.1:18099 -dir "$FIX" & REC=$!
trap 'kill $BACKEND $REC $REPLAY 2>/dev/null || true' EXIT
sleep 1

echo "== recording =="
curl -s "http://127.0.0.1:18098/users/42?include=plan"; echo
curl -s "http://127.0.0.1:18098/health"; echo
curl -s -X POST -H 'Content-Type: application/json' -d '{"item":"book","qty":2}' http://127.0.0.1:18098/orders; echo
sleep 0.5
kill $BACKEND
echo "== backend stopped; replaying =="
"$BIN" replay -listen 127.0.0.1:18097 -dir "$FIX" & REPLAY=$!
sleep 1
curl -s "http://127.0.0.1:18097/users/42?include=plan"; echo
curl -s "http://127.0.0.1:18097/never-seen"; echo
"$BIN" ls -dir "$FIX"
