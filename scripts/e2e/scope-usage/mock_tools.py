"""Local deterministic JSON-RPC provider. Only call counts are retained."""
import argparse
import json
import threading
from collections import Counter
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

counts = Counter()
lock = threading.Lock()


class Provider(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def send_payload(self, payload):
        data = json.dumps(payload).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        with lock:
            snapshot = dict(counts)
        self.send_payload({"mock": "scope-tools", "calls": snapshot})

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        method = request["method"]
        if method == "tools/list":
            result = {"tools": [{"name": "lookup", "description": "Synthetic lookup",
                                 "inputSchema": {"type": "object", "properties": {}}}]}
        elif method == "tools/call":
            with lock:
                counts[self.path] += 1
            failed = bool(request["params"].get("arguments", {}).get("fail"))
            result = {"content": [{"type": "text", "text": "mock-error" if failed else "mock-ok"}],
                      "isError": failed}
        elif method == "initialize":
            result = {"protocolVersion": "2025-03-26", "capabilities": {"tools": {}},
                      "serverInfo": {"name": "scope-tools", "version": "1"}}
        else:
            result = {}
        self.send_payload({"jsonrpc": "2.0", "id": request.get("id"), "result": result})


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--port", type=int, default=19887)
    args = parser.parse_args()
    ThreadingHTTPServer(("127.0.0.1", args.port), Provider).serve_forever()
