#!/usr/bin/env python3
"""确定性 mock 上游（OpenAI chat/completions 协议）。

用途：三级钱包扣减端到端模拟测试的「模拟模型」侧。
按请求体里的 model 返回固定 token 用量（prompt / completion），使
「积分配比 × token 用量 → 应扣积分」可逐位对拍。

用法：
  python3 mock_upstream.py --port 18999 --log /tmp/sim3t-mock.log

模型 → 用量映射（与 seed_fixtures.py 的费率表配套）：
  sim3t-alpha : prompt=1000  completion=500
  sim3t-beta  : prompt=2000  completion=1000
  sim3t-gamma : prompt=333   completion=777
  sim3t-delta : prompt=1000  completion=500
流式（stream=true）返回 SSE 分片，最后一片携带 usage（OpenAI stream_options 语义）。
"""
import argparse
import json
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

USAGE = {
    "sim3t-alpha": (1000, 500),
    "sim3t-beta": (2000, 1000),
    "sim3t-gamma": (333, 777),
    "sim3t-delta": (1000, 500),
}


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):  # quiet default stderr logging
        pass

    def _send_json(self, code, obj):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length) if length else b"{}"
        try:
            req = json.loads(raw)
        except Exception:
            self._send_json(400, {"error": {"message": "bad json"}})
            return
        model = str(req.get("model") or "")
        prompt, completion = USAGE.get(model, (1000, 500))
        rid = "chatcmpl-sim3t-%d" % int(time.time() * 1000)
        self.server.log.append({
            "model": model,
            "stream": bool(req.get("stream")),
            "prompt": prompt,
            "completion": completion,
            "auth_present": bool(self.headers.get("Authorization")),
        })

        if not self.path.rstrip("/").endswith("/chat/completions"):
            self._send_json(404, {"error": {"message": "unknown path %s" % self.path}})
            return

        if req.get("stream"):
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Cache-Control", "no-cache")
            self.send_header("Connection", "keep-alive")
            self.end_headers()

            def sse(obj):
                self.wfile.write(("data: " + json.dumps(obj) + "\n\n").encode())
                self.wfile.flush()

            sse({
                "id": rid, "object": "chat.completion.chunk", "created": int(time.time()),
                "model": model,
                "choices": [{"index": 0, "delta": {"role": "assistant", "content": "pong"},
                             "finish_reason": None}],
            })
            sse({
                "id": rid, "object": "chat.completion.chunk", "created": int(time.time()),
                "model": model,
                "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}],
                "usage": {"prompt_tokens": prompt, "completion_tokens": completion,
                          "total_tokens": prompt + completion},
            })
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()
            return

        self._send_json(200, {
            "id": rid,
            "object": "chat.completion",
            "created": int(time.time()),
            "model": model,
            "choices": [{
                "index": 0,
                "message": {"role": "assistant", "content": "pong"},
                "finish_reason": "stop",
            }],
            "usage": {
                "prompt_tokens": prompt,
                "completion_tokens": completion,
                "total_tokens": prompt + completion,
            },
        })


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, default=18999)
    ap.add_argument("--host", default="127.0.0.1")
    args = ap.parse_args()
    srv = ThreadingHTTPServer((args.host, args.port), Handler)
    srv.log = []
    print("mock upstream listening on %s:%d" % (args.host, args.port), flush=True)
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
