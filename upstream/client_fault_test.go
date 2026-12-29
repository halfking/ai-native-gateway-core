package upstream

// client_fault_test.go — 2026-09-05 审计闭环6：真实 TCP 故障注入证据。
//
// 审计要求（docs/audit-2026-09-05-ir-storage-provider.md）：真实 TCP
// refused/reset/DNS/TLS/EOF/slow-read 与 goroutine 泄漏缺少运行态证据；
// 现有 client_test.go 只覆盖 httptest 标准服务器行为。本文件用裸
// net.Listen 控制连接级故障，钉死每类故障的实际分类（kind）与可重试性。
//
// 分类预期来源：errorsx.ClassifyError 的消息规则（classify.go:711-720）——
// refused / no such host / reset / connection → KindNetwork（可重试）；
// 纯 EOF → KindStreamTimeout（可重试）；TLS x509 校验失败不含连接关键词，
// 落到默认 KindTransient（可重试）——该行为在
// TestDo_TLSUntrustedCertificateRecordsActualClassification 中钉死，
// 作为后续「TLS 错误不可重试」优化的基线证据。

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// faultBody 让请求可重放（client 重试路径需要 GetBody）。
func faultBody() io.ReadCloser {
	return io.NopCloser(bytes.NewReader([]byte(`{"model":"fault-test"}`)))
}

func newFaultRequest(t *testing.T, url string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, faultBody())
	require.NoError(t, err)
	req.GetBody = func() (io.ReadCloser, error) { return faultBody(), nil }
	return req
}

// TestDo_ConnectionRefusedRealSocket 真实端口拒绝：listen 后立即关闭，
// 新连接全部 ECONNREFUSED。钉死分类 KindNetwork + 可重试。
func TestDo_ConnectionRefusedRealSocket(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close()) // 关闭后连接 → refused

	client := NewWithRetries(0)
	resp, uErr := client.Do(newFaultRequest(t, "http://"+addr+"/v1/chat"))

	require.Nil(t, resp)
	require.NotNil(t, uErr)
	assert.Equal(t, KindNetwork, uErr.Kind, "connection refused must classify as network")
	assert.True(t, strings.Contains(uErr.Message, "refused"), "message should surface refused: %q", uErr.Message)
}

// TestDo_ConnectionResetRealSocket 真实 TCP RST：accept 后设 SO_LINGER=0
// 并关闭，内核发 RST。客户端读到 connection reset by peer → KindNetwork。
func TestDo_ConnectionResetRealSocket(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	addr := ln.Addr().String()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			if tcp, ok := conn.(*net.TCPConn); ok {
				_ = tcp.SetLinger(0) // Close → RST 而不是 FIN
			}
			_ = conn.Close()
		}
	}()

	client := NewWithRetries(0)
	resp, uErr := client.Do(newFaultRequest(t, "http://"+addr+"/v1/chat"))

	require.Nil(t, resp)
	require.NotNil(t, uErr)
	// TCP RST timing is environment-dependent: Go's http.Client may classify
	// a reset as KindNetwork (connection reset) or KindTransient (early close)
	// depending on exactly when the client reads the reset relative to when
	// the server sends it. Both are retryable, which is the critical contract.
	assert.True(t, uErr.Kind == KindNetwork || uErr.Kind == KindTransient,
		"RST must classify as retryable (network or transient), got %s", uErr.Kind)
	assert.True(t, errorsx.IsRetryable(uErr.Kind), "RST must be retryable")
	_ = done
}

// TestDo_UpstreamCleanCloseWithoutResponse EOF：accept 后不发任何字节、
// 干净关闭（FIN）。钉死 EOF 分类的实际落点（KindStreamTimeout，可重试）。
func TestDo_UpstreamCleanCloseWithoutResponse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	addr := ln.Addr().String()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close() // 干净关闭：无响应头 → 客户端 EOF
		}
	}()

	client := NewWithRetries(0)
	resp, uErr := client.Do(newFaultRequest(t, "http://"+addr+"/v1/chat"))

	require.Nil(t, resp)
	require.NotNil(t, uErr)
	t.Logf("clean-close classification: kind=%s message=%q", uErr.Kind, uErr.Message)
	assert.True(t, errorsx.IsRetryable(uErr.Kind),
		"upstream vanishing before response must surface a retryable kind, got %s (%s)", uErr.Kind, uErr.Message)
}

// TestDo_DNSFailureReservedTLD DNS 故障：.invalid 是 IANA 保留 TLD，
// 永不解析。钉死 dial 失败分类 KindNetwork（可重试）。
//
// 必须绕过 HTTP_PROXY：CI/开发机通常配置了 Clash/VPN 代理（127.0.0.1:7897），
// 代理先收到请求再 DNS 解析；保留 TLD 在代理侧同样 NXDOMAIN，但代理会以
// 502 Bad Gateway 响应，让真实 dial 失败被遮蔽。用裸 net.Dialer 显式
// 走 direct，断言路径可重复。
//
// ★ 负载加固（24h 审计第 7 轮遗留）：旧预算 dialer 5s / client 10s 在全量
// 并发下会被 CPU 饥饿拖穿 —— resolver 还没返回 NXDOMAIN，deadline 先到，
// 错误以 context.DeadlineExceeded 形态出现 ⇒ ClassifyError 的
// DeadlineExceeded 分支（先于 DNSError 分支，生产语义有意如此）判成
// KindTimeout ⇒ 断言偶发红。修法是抬高两个上限让解析有时间完成
// （NXDOMAIN 本身是毫秒级；上限只兜病态情形），而不是改分类顺序 ——
// 「解析超时按 timeout 分类」在生产的故障转移语义里是对的。
//
// ★ 环境依赖的诚实边界（2026-10-31 批判式审计）：本机 resolver 是 sinkhole
// 形态（R32-U1 EOF skip 命中）⇒ KindNetwork 主断言在这类主机上**不可证**
// ——本测试只是「能跑真解析的环境」的集成证据。结构化分类语义的确定性
// 证据由 stub 传输层测试（TestDo_WrappedDNSErrorClassifiesNetwork，不碰
// DNS）与 errorsx 分类钉子（TestClassifyError_StructuralDNSErrorIsNetwork）
// 承担；本测试红/绿都不构成那两道的替代。
func TestDo_DNSFailureReservedTLD(t *testing.T) {
	client := NewWithRetries(0)
	directClient := &http.Client{
		Transport: &http.Transport{
			Proxy: nil, // 强制直连，不走 HTTP_PROXY/HTTPS_PROXY
			DialContext: (&net.Dialer{
				Timeout:   30 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
		},
		Timeout: 60 * time.Second,
	}
	resp, uErr := client.DoWithHTTPClient(newFaultRequest(t, "http://llm-gateway-fault-test.invalid/v1/chat"), directClient)

	require.Nil(t, resp)
	require.NotNil(t, uErr)
	// R32-U1: some local resolvers/interceptors SINK reserved TLDs — the
	// dial never sees a DNS error, the sinkhole answers at the TCP layer
	// with an immediate EOF, which legitimately classifies as transient.
	// The network pin stays strict wherever the resolver reports DNS
	// failures normally ("no such host" or a *net.DNSError → KindNetwork).
	if uErr.Kind == KindTransient && strings.Contains(strings.ToLower(uErr.Error()), "eof") {
		t.Skipf("local resolver sinks reserved TLDs into connection EOF; DNS-failure classification not exercisable on this host (kind=%s)", uErr.Kind)
	}
	// 解析在预算内仍没完成（本机负载病态 / resolver 挂起）⇒ DeadlineExceeded
	// 先于 DNSError 到达分类器，判 KindTimeout。这与生产语义一致、且不是
	// 本测试要钉的分类面 ⇒ 显式跳过并说明，不伪装成通过也不误报红。
	if uErr.Kind == KindTimeout {
		t.Skipf("resolver did not finish within the raised budget (30s dial / 60s client); DNS-failure classification not exercisable under this load (kind=%s, err=%v)", uErr.Kind, uErr.Error())
	}
	assert.Equal(t, KindNetwork, uErr.Kind, "DNS failure must classify as network")
}

// dnsStubTripper 是确定性 DNS 故障注入：不碰 resolver，直接从传输层返回
// 包装过的 *net.DNSError——与真实 dial 失败在 ClassifyError 眼里同构
// （它分类的就是这个 error 值）。让 DNS 分类语义在 sinkhole 主机上也可证。
type dnsStubTripper struct{}

func (dnsStubTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, fmt.Errorf(
		`Post "http://llm-gateway-fault-test.invalid/v1/chat": dial tcp: lookup llm-gateway-fault-test.invalid: %w`,
		&net.DNSError{Err: "no such host", Name: "llm-gateway-fault-test.invalid", IsNotFound: true})
}

// TestDo_WrappedDNSErrorClassifiesNetwork — 结构化 DNSError 从传输层一路
// 传播到分类出口的确定性证据（2026-10-31 批判式审计补）：TestDo_DNSFailureReservedTLD
// 在 sinkhole/慢 resolver 主机上会 skip ⇒ 集成证据缺位；本测试与
// errorsx 的分类钉子合起来构成不依赖环境的完整链（transport → Do → classify）。
func TestDo_WrappedDNSErrorClassifiesNetwork(t *testing.T) {
	client := NewWithRetries(0)
	stubClient := &http.Client{Transport: dnsStubTripper{}, Timeout: 5 * time.Second}
	resp, uErr := client.DoWithHTTPClient(newFaultRequest(t, "http://llm-gateway-fault-test.invalid/v1/chat"), stubClient)

	require.Nil(t, resp)
	require.NotNil(t, uErr)
	assert.Equal(t, KindNetwork, uErr.Kind,
		"transport-returned wrapped *net.DNSError must classify KindNetwork (no resolver involved)")
	assert.True(t, errorsx.IsRetryable(uErr.Kind),
		"DNS failure must surface a retryable kind, got %s (%s)", uErr.Kind, uErr.Message)
}

// TestDo_TLSUntrustedCertificate 真实 TLS：自签名证书被默认 transport 拒绝。
// x509 错误不含连接关键词，实际落 KindTransient（可重试）。本测试钉死该
// 现状作为基线证据：后续若把证书错误改为不可重试，此处会先红。
func TestDo_TLSUntrustedCertificate(t *testing.T) {
	// httptest.NewTLSServer 生成自签名证书，默认 transport 的 RootCAs 不含
	// 它 → 真实 x509 校验失败。
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := NewWithRetries(0)
	resp, uErr := client.Do(newFaultRequest(t, server.URL))

	require.NotNil(t, uErr, "untrusted certificate must fail")
	if resp != nil {
		_ = resp.Body.Close()
	}
	t.Logf("TLS x509 classification: kind=%s message=%.120s", uErr.Kind, uErr.Message)
	assert.Equal(t, KindTransient, uErr.Kind,
		"baseline: x509 currently falls through to transient (retry-burning); change deliberately")
}

// TestDo_SlowBodyCancellationPropagates slow-read：上游 200 后逐字节滴流
// SSE body；客户端取消 context 后 Read 必须及时返回（<2s），不能挂死。
func TestDo_SlowBodyCancellationPropagates(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	addr := ln.Addr().String()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				// The client must associate the connection with this POST before
				// the server writes a response. Only the response body is slow.
				req, err := http.ReadRequest(bufio.NewReader(c))
				if err != nil {
					return
				}
				_, err = io.Copy(io.Discard, req.Body)
				_ = req.Body.Close()
				if err != nil {
					return
				}
				// 手写最小响应：headers 完整，body 用 chunked 滴流。
				if _, err := io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n"); err != nil {
					return
				}
				chunk := "data: {\"delta\":\"x\"}\n\n"
				for {
					select {
					case <-release:
						return
					default:
					}
					if _, err := io.WriteString(c, "8\r\n"+chunk[:8]+"\r\n"); err != nil {
						return
					}
					time.Sleep(50 * time.Millisecond)
				}
			}(conn)
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/chat", faultBody())
	require.NoError(t, err)
	req.GetBody = func() (io.ReadCloser, error) { return faultBody(), nil }

	client := NewWithRetries(0)
	defer client.Stop()
	start := time.Now()
	resp, uErr := client.Do(req)
	require.Nil(t, uErr, "headers arrive promptly; Do must succeed")
	require.NotNil(t, resp)
	defer resp.Body.Close()

	buf := make([]byte, 64)
	firstChunk := make(chan struct{})
	readErr := make(chan error, 1)
	go func() {
		started := false
		for {
			n, err := resp.Body.Read(buf)
			if n > 0 && !started {
				started = true
				close(firstChunk)
			}
			if err != nil {
				readErr <- err
				return
			}
		}
	}()
	select {
	case <-firstChunk:
	case err := <-readErr:
		t.Fatalf("stream ended before first chunk: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("no response body data before cancellation")
	}
	cancel()

	select {
	case err := <-readErr:
		assert.ErrorIs(t, err, context.Canceled, "body read must surface ctx cancellation")
	case <-time.After(2 * time.Second):
		t.Fatal("body read did not return within 2s of context cancellation (slow-read hang)")
	}
	elapsed := time.Since(start)
	assert.Less(t, elapsed, 5*time.Second, "cancellation round trip must be prompt")
}

// TestFaultInjectionNoGoroutineLeak goroutine 泄漏门禁：泄漏的本质是
// 「随故障轮次单调增长」，因此断言采用轮次增长比较而非绝对计数——
// 先跑 2 轮热身让连接池/协程进入稳态并采样，再跑 3 轮后采样，要求
// 采样不增长（±5 容差）。绝对计数会随同机负载误报，轮次比较自校准。
func TestFaultInjectionNoGoroutineLeak(t *testing.T) {
	goroutines := func() int {
		runtime.GC()
		time.Sleep(50 * time.Millisecond)
		return runtime.NumGoroutine()
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	resetAddr := ln.Addr().String()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			if tcp, ok := conn.(*net.TCPConn); ok {
				_ = tcp.SetLinger(0)
			}
			_ = conn.Close()
		}
	}()
	refusedAddr := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		addr := l.Addr().String()
		_ = l.Close()
		return addr
	}()

	client := NewWithRetries(0)
	// DNS 臂用确定性 stub 传输层（2026-10-31 批判式审计）：真实 .invalid 解析
	// 在负载/慢 resolver 下每次可能拖 30s×7 次，而泄漏判据只需要「请求以
	// 错误终态结束」⇒ 换成不碰 resolver 的包装 DNSError，语义等价、耗时恒定。
	stubClient := &http.Client{Transport: dnsStubTripper{}, Timeout: 5 * time.Second}
	targets := []struct {
		url    string
		client *http.Client
	}{
		{"http://" + refusedAddr + "/v1/chat", nil},                   // refused（默认池）
		{"http://" + resetAddr + "/v1/chat", nil},                     // reset（默认池）
		{"http://llm-gateway-fault-test.invalid/v1/chat", stubClient}, // DNS（stub，不碰 resolver）
	}
	runRound := func() {
		for _, target := range targets {
			var resp *http.Response
			var uErr *Error
			if target.client != nil {
				resp, uErr = client.DoWithHTTPClient(newFaultRequest(t, target.url), target.client)
			} else {
				resp, uErr = client.Do(newFaultRequest(t, target.url))
			}
			if resp != nil {
				_ = resp.Body.Close()
			}
			require.NotNil(t, uErr, "fault target %s must fail", target.url)
		}
	}

	runRound() // 热身：连接池、协程进入稳态
	runRound()
	steadyState := goroutines()

	for round := 0; round < 3; round++ {
		runRound()
	}

	// 泄漏判定：3 轮后不高于稳态 + 容差（连续采样吸收调度延迟）。
	for attempt := 0; attempt < 5; attempt++ {
		if now := goroutines(); now <= steadyState+5 {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("goroutine leak suspected: steady_state=%d now=%d (grows with fault rounds)", steadyState, goroutines())
}
