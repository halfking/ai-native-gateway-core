// HTTP server setup phase of main(), extracted from main.go.
//
// This file carries the "http.Server initialization + h2c wrapper" phase
// that used to be inline in main(). It was moved as part of the Phase 5
// main.go micro-extraction refactor; each extraction is a single-responsibility
// function, reducing main() line count while keeping zero logic changes.

package main

import (
	"net/http"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
)

// setupHTTPServer initializes the main HTTP server with production-ready
// timeouts and h2c (HTTP/2 cleartext) support.
//
// Parameters:
//   - listenAddr: server bind address (e.g., ":8080")
//   - handler: the final handler chain to serve
//
// Returns:
//   - *http.Server: configured server ready for ListenAndServe
//
// Design notes:
//   - ReadTimeout 300s: LLM reasoning models (o1/o3/deepseek-reasoner) may exceed 2 minutes
//   - IdleTimeout 300s: matches ReadTimeout, prevents keepalive closure during long inference
//   - h2c wrapper: allows nginx HTTP/2 → gateway HTTP/2 without TLS termination at gateway
func setupHTTPServer(listenAddr string, handler http.Handler) *http.Server {
	srv := &http.Server{
		Addr:    listenAddr,
		Handler: handler,
		// ReadHeaderTimeout: headers only. ReadTimeout covers the full request
		// body window from connection accept (see net/http readRequest). The
		// previous 10s total caused body_read_error when clients uploaded
		// large chat payloads slowly — production logs showed latency_ms ≈ 10001.
		ReadHeaderTimeout: 10 * time.Second,
		// ReadTimeout 从 120s → 300s: LLM 推理（特别是 reasoning models）
		// 可能超过 2 分钟。SSE streaming 期间持续有数据传输，不受 IdleTimeout 限制，
		// 但 ReadTimeout 是整个请求的上限（从接受连接到最后一个 byte）。
		ReadTimeout:  300 * time.Second,
		WriteTimeout: 0,
		// IdleTimeout 从 60s → 300s: 匹配 ReadTimeout，防止 keepalive 连接
		// 在 LLM 推理期间被提前关闭。IdleTimeout 是指连接完全空闲（无读写）的时间。
		IdleTimeout:    300 * time.Second,
		MaxHeaderBytes: 1 << 20,
	}
	// Wrap handler with h2c so the same listener accepts BOTH HTTP/1.1 and
	// HTTP/2 cleartext. h2c.NewHandler falls back to HTTP/1.1 when the
	// client doesn't send the HTTP/2 preface, so existing HTTP/1.1 clients
	// (older curl, most monitoring agents) keep working unchanged.
	//
	// Why this matters (2026-07-16):
	//   252 nginx fronts llm.kxpms.cn with `http2 on;` (HTTP/2 to client)
	//   and proxies to gateway over HTTP/1.1 with `proxy_buffering off;`.
	//   That combination caused `HTTP/2 stream ... INTERNAL_ERROR`
	//   surfaced as `net::ERR_HTTP2_PROTOCOL_ERROR` in VSCode Copilot.
	//   With h2c on the gateway, 252 nginx can speak HTTP/2 to the backend
	//   (`proxy_http_version 1.1` becomes optional) and HTTP/2 frame
	//   conversion stays correct end-to-end.
	srv.Handler = h2c.NewHandler(handler, &http2.Server{
		MaxConcurrentStreams: 250,
		MaxReadFrameSize:     1 << 20,
		// IdleTimeout 从 60s → 300s: 匹配 http.Server.IdleTimeout。
		// 对于 LLM reasoning models (o1/o3/deepseek-reasoner)，推理时间可能
		// 超过 2 分钟。HTTP/2 connection 在 SSE streaming 期间有持续 DATA frame，
		// 不算 idle，但 connection 复用的 keepalive 窗口需要足够长。
		IdleTimeout: 300 * time.Second,
	})
	return srv
}
