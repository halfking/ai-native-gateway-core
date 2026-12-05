package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// ★ 2026-12-05（L348 轮·08 徽标 SSE 污染根因）钉测。
//
// ★ 背景（245 生产实测，2026-12-05 08:05:29）：
//
//	nginx 转发 /api/admin/usage/v2/cache-economics 的响应 = 1027B、状态 000；
//	同一请求 Go 侧写出 = 741B、状态 200。
//	⇒ 差出的 286B 正是 `event: message data: {"type":"queue_snapshot",…}` 这一帧。
//
// ★ 机制（Go 运行时 + 本仓源码双重坐实）：
//
//	net/http 的 finishRequest() 会把该连接用的 *bufio.Writer **还回全局池**
//	（putBufioWriter → bufioWriter2kPool），而 (*response).write **只检查
//	conn.hijacked()、不检查 handlerDone** ⇒ SSE handler 一返回，hub 后台扇出
//	的迟到写仍会写进那个**已被下一个请求借走**的 bufio.Writer ⇒ SSE 字节混进
//	别的响应体 ⇒ 前端 JSON.parse 失败 ⇒ Promise.all 整页进错误态 ⇒
//	「用量增强分析」的投影来源徽标永不渲染。
//
// ★ 修复（admin/live_stream_sse.go）：
//
//	① handler 退出前在 writeMu 下关闭客户端（safeClose）⇒ 返回时无写在途、
//	   返回后不再写；
//	② 注销改成确定发生（原实现的 `case <-r.Context().Done():` 与注销发送同时
//	   就绪 ⇒ Go 随机选 ⇒ 约一半断连根本没注销 ⇒ 僵尸连接持续吃扇出写）。

// lateWriteGuard 包裹 SSE 的 ResponseWriter，记录**handler 返回之后**发生的写。
type lateWriteGuard struct {
	http.ResponseWriter

	mu        sync.Mutex
	done      bool
	lateBytes int
	lateFirst string
}

func (g *lateWriteGuard) markHandlerDone() {
	g.mu.Lock()
	g.done = true
	g.mu.Unlock()
}

func (g *lateWriteGuard) Write(p []byte) (int, error) {
	g.mu.Lock()
	if g.done {
		g.lateBytes += len(p)
		if g.lateFirst == "" {
			g.lateFirst = string(p)
		}
	}
	g.mu.Unlock()
	return g.ResponseWriter.Write(p)
}

// Flush 必须透传：SSE handler 要求 w 实现 http.Flusher。
func (g *lateWriteGuard) Flush() {
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *lateWriteGuard) late() (int, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lateBytes, g.lateFirst
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (h *LiveStreamSSEHub) testClientCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

func (h *LiveStreamSSEHub) testClients() []*liveStreamClient {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*liveStreamClient, 0, len(h.clients))
	for c := range h.clients {
		out = append(out, c)
	}
	return out
}

// ★ 门 1（确定性）：SSE handler 返回后，hub 不得再写那个 ResponseWriter。
//
// ★ 修复前必红：客户端不会被关闭 ⇒ writeEvent 仍返回 true 且真的写出了字节。
func TestLiveStreamHandlerExitClosesClient(t *testing.T) {
	h := NewLiveStreamSSEHub(nil, LiveStreamConfig{})

	guard := &lateWriteGuard{ResponseWriter: httptest.NewRecorder()}
	req := httptest.NewRequest(http.MethodGet, "/api/admin/live-stream", nil)
	ctx, cancel := context.WithCancel(req.Context())
	req = req.WithContext(ctx)

	returned := make(chan struct{})
	go func() {
		h.HandleLiveStream(guard, req)
		guard.markHandlerDone()
		close(returned)
	}()

	// 注册通道有缓冲 ⇒ 直接从通道里取客户端（不必起 run loop）。
	var client *liveStreamClient
	select {
	case client = <-h.register:
	case <-time.After(5 * time.Second):
		t.Fatal("SSE client never registered with the hub")
	}

	cancel()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("SSE handler did not return after the client disconnected")
	}

	client.writeMu.Lock()
	closed := client.closed
	client.writeMu.Unlock()
	if !closed {
		t.Fatal("SSE client must be closed when the handler returns; a later hub write would land in the pooled bufio.Writer and corrupt another response")
	}

	if h.writeEvent(client, []byte(`{"type":"queue_snapshot"}`)) {
		t.Fatal("hub write after handler exit must be refused")
	}
	if h.writeComment(client, ":keepalive\n\n") {
		t.Fatal("hub keepalive after handler exit must be refused")
	}
	if n, first := guard.late(); n != 0 {
		t.Fatalf("hub wrote %d bytes to the SSE ResponseWriter after the handler returned (first=%q)", n, first)
	}
}

// ★ 门 2（确定性）：客户端断开后，hub 必须**确定**把它从 clients 里摘掉。
//
// ★ 修复前必红：注销发送与 `r.Context().Done()` 同时就绪 ⇒ Go 随机选 ⇒
// 约一半断连根本没注销 ⇒ 8 次里几乎必然留下僵尸。
func TestLiveStreamDisconnectAlwaysUnregisters(t *testing.T) {
	h := NewLiveStreamSSEHub(nil, LiveStreamConfig{})
	go h.Run()
	defer h.Stop()

	for i := 0; i < 8; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/admin/live-stream", nil)
		ctx, cancel := context.WithCancel(req.Context())
		req = req.WithContext(ctx)

		done := make(chan struct{})
		go func() {
			h.HandleLiveStream(httptest.NewRecorder(), req)
			close(done)
		}()

		waitFor(t, "SSE client registration", 5*time.Second, func() bool {
			return h.testClientCount() == 1
		})

		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("SSE handler did not return after the client disconnected")
		}

		waitFor(t, "SSE client unregistration", 5*time.Second, func() bool {
			return h.testClientCount() == 0
		})
	}
}

// ★ 门 3（生产症状的等价复现）：SSE 连接的 handler 返回后，它的 *bufio.Writer
// 已被 net/http 还回全局池 ⇒ 此时 hub 若仍写它，字节会落进**下一个借用该
// writer 的响应体** ⇒ 那个 JSON 响应不再是合法 JSON。
//
// ★ 本门断言的是**线上真实后果**（JSON 响应体必须是纯 JSON），不是内部状态。
// ★ 修复前：只要 JSON 连接借到的是某个 SSE 连接还回池里的 writer，就会红
//
//	（借用哪个由 net/http 的池决定 ⇒ 本门是「尽力而为」的检测器；硬门是门 1/门 2）。
//
// ★ 修复后：迟到的写被 safeClose 拒掉 ⇒ 任何响应体都不可能被污染 ⇒ 必绿。
func TestLiveStreamLateWriteCannotCorruptConcurrentResponse(t *testing.T) {
	h := NewLiveStreamSSEHub(nil, LiveStreamConfig{})
	// run loop 必须起着：客户端要经它落进 h.clients，测试才拿得到指针。
	go h.Run()
	defer h.Stop()

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	mux := http.NewServeMux()
	mux.HandleFunc("/api/admin/live-stream", h.HandleLiveStream)
	mux.HandleFunc("/api/data", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		once.Do(func() { close(entered) })
		<-release
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

	// 反复建连/断开，让池里攒下若干「SSE 连接还回池」的 writer。
	var stale []*liveStreamClient
	for i := 0; i < 8; i++ {
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/admin/live-stream", nil)
		if err != nil {
			t.Fatalf("build SSE request: %v", err)
		}
		ctx, cancel := context.WithCancel(req.Context())
		req = req.WithContext(ctx)
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			t.Fatalf("open SSE stream: %v", err)
		}
		waitFor(t, "SSE client registration", 5*time.Second, func() bool {
			return len(h.testClients()) > 0
		})
		stale = append(stale, h.testClients()...)
		cancel()
		_ = resp.Body.Close()
		time.Sleep(20 * time.Millisecond) // 让 handler 返回、writer 还池
	}

	// JSON 请求：连接一旦借用完 writer，handler 就会在这里等住。
	resp, err := client.Get(srv.URL + "/api/data")
	if err != nil {
		t.Fatalf("GET /api/data: %v", err)
	}
	defer resp.Body.Close()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("JSON handler never entered")
	}

	// 迟到的写：hub 在 handler 返回之后仍往那些 SSE 连接写。
	for _, c := range stale {
		h.writeEvent(c, []byte(`{"type":"queue_snapshot","payload":"late"}`))
	}

	close(release)
	body := make([]byte, 0, 4096)
	buf := make([]byte, 1024)
	for {
		n, rerr := resp.Body.Read(buf)
		body = append(body, buf[:n]...)
		if rerr != nil {
			break
		}
	}
	if !strings.HasPrefix(string(body), `{"ok":true}`) {
		t.Fatalf("JSON response body was polluted by a late SSE write: %q", string(body))
	}
}
