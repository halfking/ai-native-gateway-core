package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type probeExchangeCapture struct {
	Method string
	Accept string
	Auth   string
	APIKey string
	Header http.Header
	Body   map[string]any
}

func captureProbeExchange(r *http.Request) probeExchangeCapture {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	method, _ := body["method"].(string)
	return probeExchangeCapture{
		Method: method,
		Accept: r.Header.Get("Accept"),
		Auth:   r.Header.Get("Authorization"),
		APIKey: r.Header.Get("X-Api-Key"),
		Header: r.Header.Clone(),
		Body:   body,
	}
}

// 状态型 / 要求握手的 MCP 服务对裸 ping 回 400 ⇒ 必须回退 initialize 并判健康。
func TestHandleAdapterHealthCheckFallsBackToInitializeWhenPingRejected(t *testing.T) {
	var mu sync.Mutex
	var reqs []probeExchangeCapture
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap := captureProbeExchange(r)
		mu.Lock()
		reqs = append(reqs, cap)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch cap.Method {
		case "ping":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"health-check","error":{"code":-32600,"message":"session required"}}`))
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"health-check-init","result":{"protocolVersion":"2025-06-18"}}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer up.Close()

	g, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"stateful","endpoint":"`+up.URL+`","auth_mode":"bearer","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	// AuthSecret 是 json:"-" ⇒ 通过存储层补上，并设置自定义协议版本。
	if err := g.store.PutAdapter(context.Background(), Adapter{
		Name: "stateful", TenantID: "default", Endpoint: up.URL,
		AuthMode: AuthModeBearer, AuthSecret: "probe-secret",
		ProtocolVersion: "2025-06-18", Enabled: true,
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}

	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/stateful/health-check", "")
	if status != http.StatusOK {
		t.Fatalf("health-check status=%d raw=%s", status, raw)
	}
	if ok, _ := body["ok"].(bool); !ok {
		t.Fatalf("ok=false raw=%s", raw)
	}
	if got, _ := body["status_code"].(float64); got != 200 {
		t.Fatalf("status_code=%v want 200 raw=%s", got, raw)
	}
	if body["error_kind"] != nil {
		t.Fatalf("error_kind=%v want nil raw=%s", body["error_kind"], raw)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 2 || reqs[0].Method != "ping" || reqs[1].Method != "initialize" {
		t.Fatalf("probe sequence=%+v want [ping initialize]", reqs)
	}
	for i, r := range reqs {
		if r.Accept != "application/json, text/event-stream" {
			t.Fatalf("req[%d] Accept=%q", i, r.Accept)
		}
		if r.Auth != "Bearer probe-secret" {
			t.Fatalf("req[%d] Authorization=%q", i, r.Auth)
		}
	}
	initReq := reqs[1].Body
	if initReq["jsonrpc"] != "2.0" || initReq["id"] != "health-check-init" || initReq["method"] != "initialize" {
		t.Fatalf("initialize body=%v", initReq)
	}
	params, _ := initReq["params"].(map[string]any)
	if params["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize protocolVersion=%v want adapter-configured 2025-06-18", params["protocolVersion"])
	}
	if _, ok := params["capabilities"].(map[string]any); !ok {
		t.Fatalf("initialize capabilities=%v", params["capabilities"])
	}
	ci, _ := params["clientInfo"].(map[string]any)
	if ci["name"] != "llm-gateway-mcp-healthcheck" || ci["version"] == nil || ci["version"] == "" {
		t.Fatalf("initialize clientInfo=%v", params["clientInfo"])
	}
}

// ping 已 2xx 时不得再发 initialize（保持单次探测语义）。
func TestHandleAdapterHealthCheckPingSuccessDoesNotInitialize(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	var accept string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap := captureProbeExchange(r)
		mu.Lock()
		methods = append(methods, cap.Method)
		accept = cap.Accept
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"health-check","result":{}}`))
	}))
	defer up.Close()

	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"ping-ok","endpoint":"`+up.URL+`","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/ping-ok/health-check", "")
	if status != http.StatusOK {
		t.Fatalf("health-check status=%d raw=%s", status, raw)
	}
	if ok, _ := body["ok"].(bool); !ok {
		t.Fatalf("ok=false raw=%s", raw)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(methods) != 1 || methods[0] != "ping" {
		t.Fatalf("methods=%v want [ping]", methods)
	}
	if accept != "application/json, text/event-stream" {
		t.Fatalf("Accept=%q", accept)
	}
}

// ping 与 initialize 都被拒 ⇒ 保留最终交换的状态码与归类。
func TestHandleAdapterHealthCheckInitializeAlsoRejectedKeepsFinalStatus(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap := captureProbeExchange(r)
		mu.Lock()
		methods = append(methods, cap.Method)
		mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer up.Close()

	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"down","endpoint":"`+up.URL+`","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/down/health-check", "")
	if status != http.StatusOK {
		t.Fatalf("health-check status=%d raw=%s", status, raw)
	}
	if ok, _ := body["ok"].(bool); ok {
		t.Fatalf("ok=true want false raw=%s", raw)
	}
	if got, _ := body["status_code"].(float64); got != 503 {
		t.Fatalf("status_code=%v want 503 raw=%s", got, raw)
	}
	if body["error_kind"] != "server" {
		t.Fatalf("error_kind=%v want server raw=%s", body["error_kind"], raw)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(methods) != 2 || methods[0] != "ping" || methods[1] != "initialize" {
		t.Fatalf("methods=%v want [ping initialize]", methods)
	}
}

// 401/403/429 是确定性拒绝 ⇒ 不回退 initialize（避免把鉴权失败/限流放大一次请求）。
func TestHandleAdapterHealthCheckSkipsInitializeFallbackOnDefinitiveRejections(t *testing.T) {
	cases := map[int]string{
		http.StatusUnauthorized:    "auth",
		http.StatusForbidden:       "auth",
		http.StatusTooManyRequests: "rate_limit",
	}
	for upstreamStatus, wantKind := range cases {
		t.Run(http.StatusText(upstreamStatus), func(t *testing.T) {
			var mu sync.Mutex
			var hits int
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				hits++
				mu.Unlock()
				w.WriteHeader(upstreamStatus)
			}))
			defer up.Close()

			_, srv := newTestGateway(t, nil)
			status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
				`{"name":"rejected","endpoint":"`+up.URL+`","enabled":true}`)
			if status != http.StatusCreated {
				t.Fatalf("create adapter status=%d raw=%s", status, raw)
			}
			status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/rejected/health-check", "")
			if status != http.StatusOK {
				t.Fatalf("health-check status=%d raw=%s", status, raw)
			}
			if ok, _ := body["ok"].(bool); ok {
				t.Fatalf("ok=true want false raw=%s", raw)
			}
			if got, _ := body["status_code"].(float64); got != float64(upstreamStatus) {
				t.Fatalf("status_code=%v want %d raw=%s", got, upstreamStatus, raw)
			}
			if body["error_kind"] != wantKind {
				t.Fatalf("error_kind=%v want %s raw=%s", body["error_kind"], wantKind, raw)
			}
			mu.Lock()
			defer mu.Unlock()
			if hits != 1 {
				t.Fatalf("upstream hits=%d want 1 (no initialize fallback)", hits)
			}
		})
	}
}

// 回退交换的传输超时不得覆盖 ping 已拿到的确定状态码：ping 2.5s 回 400，
// initialize 被共用 3s 预算截断 ⇒ 仍应报 400/http_status，且总耗时受 3s 预算约束。
func TestAdapterHealthCheckFallbackTimeoutKeepsPingStatus(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap := captureProbeExchange(r)
		mu.Lock()
		methods = append(methods, cap.Method)
		mu.Unlock()
		if cap.Method == "ping" {
			time.Sleep(2500 * time.Millisecond)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		time.Sleep(1 * time.Second)
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()

	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"slow-stateful","endpoint":"`+up.URL+`","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	start := time.Now()
	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/slow-stateful/health-check", "")
	elapsed := time.Since(start)
	if status != http.StatusOK {
		t.Fatalf("health-check status=%d raw=%s", status, raw)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("probe took %v: ping+initialize must share the 3s budget", elapsed)
	}
	if ok, _ := body["ok"].(bool); ok {
		t.Fatalf("ok=true want false raw=%s", raw)
	}
	if got, _ := body["status_code"].(float64); got != 400 {
		t.Fatalf("status_code=%v want ping's 400 raw=%s", got, raw)
	}
	if body["error_kind"] != "http_status" {
		t.Fatalf("error_kind=%v want http_status raw=%s", body["error_kind"], raw)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(methods) != 2 || methods[0] != "ping" || methods[1] != "initialize" {
		t.Fatalf("methods=%v want [ping initialize]", methods)
	}
}

// adapter.Headers 静态头必须在 ping 与 initialize 回退两次交换里都转发，
// 且按数据面同序晚于默认头（操作者配置可覆盖 User-Agent）。
func TestHandleAdapterHealthCheckForwardsAdapterHeaders(t *testing.T) {
	var mu sync.Mutex
	var reqs []probeExchangeCapture
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap := captureProbeExchange(r)
		mu.Lock()
		reqs = append(reqs, cap)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if cap.Method == "ping" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"health-check-init","result":{}}`))
	}))
	defer up.Close()

	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"with-headers","endpoint":"`+up.URL+`","enabled":true,`+
			`"headers":{"X-Tenant":"acme","User-Agent":"acme-client/2.0"}}`)
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/with-headers/health-check", "")
	if status != http.StatusOK {
		t.Fatalf("health-check status=%d raw=%s", status, raw)
	}
	if ok, _ := body["ok"].(bool); !ok {
		t.Fatalf("ok=false raw=%s", raw)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 2 || reqs[0].Method != "ping" || reqs[1].Method != "initialize" {
		t.Fatalf("probe sequence=%+v want [ping initialize]", reqs)
	}
	for i, r := range reqs {
		if got := r.Header.Get("X-Tenant"); got != "acme" {
			t.Fatalf("req[%d] X-Tenant=%q want acme", i, got)
		}
		if got := r.Header.Get("User-Agent"); got != "acme-client/2.0" {
			t.Fatalf("req[%d] User-Agent=%q want operator override", i, got)
		}
	}
}

// auth_mode=llm_gateway 在数据面由网关动态签 service JWT；探测必须按适配器
// 租户签一枚只读 JWT（不含 WriteScope），否则这类上游会被 401 误判。
func TestHandleAdapterHealthCheckSignsReadOnlyServiceJWTForLLMGateway(t *testing.T) {
	var mu sync.Mutex
	var sawAuth string
	var sawHits int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sawAuth = r.Header.Get("Authorization")
		sawHits++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"health-check","result":{}}`))
	}))
	defer up.Close()

	g, srv := newTestGateway(t, nil)
	issuer, err := NewServiceJWTIssuer("probe-jwt-secret", "llm-gateway-test", "memora-test", time.Minute)
	if err != nil {
		t.Fatalf("issuer: %v", err)
	}
	g.upstream.SetServiceJWTIssuer(issuer)

	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"gw-jwt","endpoint":"`+up.URL+`","auth_mode":"llm_gateway","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/gw-jwt/health-check", "")
	if status != http.StatusOK {
		t.Fatalf("health-check status=%d raw=%s", status, raw)
	}
	if ok, _ := body["ok"].(bool); !ok {
		t.Fatalf("ok=false raw=%s", raw)
	}
	mu.Lock()
	auth := sawAuth
	hits := sawHits
	mu.Unlock()
	if hits != 1 {
		t.Fatalf("upstream hits=%d want 1", hits)
	}
	if !strings.HasPrefix(auth, "Bearer ") {
		t.Fatalf("Authorization=%q want Bearer service jwt", auth)
	}
	tok := strings.TrimPrefix(auth, "Bearer ")
	parsed, perr := jwt.Parse(tok, func(*jwt.Token) (any, error) {
		return []byte("probe-jwt-secret"), nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if perr != nil || !parsed.Valid {
		t.Fatalf("service jwt invalid: err=%v raw=%s", perr, raw)
	}
	claims, _ := parsed.Claims.(jwt.MapClaims)
	if claims["tenant_id"] != "default" {
		t.Fatalf("tenant_id=%v want default (adapter tenant)", claims["tenant_id"])
	}
	if claims["sub"] != "llm-gateway-mcp" {
		t.Fatalf("sub=%v", claims["sub"])
	}
	scopes, _ := claims["scope"].(string)
	if !strings.Contains(scopes, "memory.read") {
		t.Fatalf("scope=%q missing read scopes", scopes)
	}
	if strings.Contains(scopes, WriteScope) {
		t.Fatalf("scope=%q must not contain write scope %q", scopes, WriteScope)
	}
}

// 无 service JWT 签发器时 llm_gateway 适配器探测按配置错误 fail-closed：
// 422 + error_kind=config，且不得向乱上游发无鉴权请求。
func TestHandleAdapterHealthCheckRejectsLLMGatewayWithoutIssuer(t *testing.T) {
	var mu sync.Mutex
	var hits int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()

	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"gw-no-issuer","endpoint":"`+up.URL+`","auth_mode":"llm_gateway","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/gw-no-issuer/health-check", "")
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("health-check status=%d want 422 raw=%s", status, raw)
	}
	if body["error_kind"] != "config" {
		t.Fatalf("error_kind=%v want config raw=%s", body["error_kind"], raw)
	}
	errStr, _ := body["error"].(string)
	if !strings.Contains(errStr, "service jwt issuer") {
		t.Fatalf("error=%q raw=%s", errStr, raw)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != 0 {
		t.Fatalf("upstream hits=%d want 0 (must not send an unauthenticated probe)", hits)
	}
}
