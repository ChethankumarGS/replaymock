"""Throwaway demo backend used to record the fixtures under samples/fixtures.

Run: python3 demo_backend.py   (listens on 127.0.0.1:18099)
"""
import json
from http.server import BaseHTTPRequestHandler, HTTPServer


class H(BaseHTTPRequestHandler):
    def _j(self, obj, code=200):
        b = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(b)))
        self.end_headers()
        self.wfile.write(b)

    def do_GET(self):
        if self.path.startswith("/users/42"):
            self._j({"id": 42, "name": "Ada", "plan": "pro"})
        elif self.path.startswith("/health"):
            self._j({"status": "ok"})
        else:
            self._j({"error": "not found"}, 404)

    def do_POST(self):
        n = int(self.headers.get("Content-Length", 0))
        self.rfile.read(n)
        if self.path == "/orders":
            self._j({"order_id": "ord_9f2", "status": "created"}, 201)
        else:
            self._j({"error": "not found"}, 404)

    def log_message(self, *a):
        pass


if __name__ == "__main__":
    HTTPServer(("127.0.0.1", 18099), H).serve_forever()
