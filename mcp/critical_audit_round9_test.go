package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// ★ 2026-12-26（第九轮批判式审计轮）★：
//
//	**复审第六轮（R6-4）的脱敏修法本身**。
//
//	★ 起点 ★＝第六轮把「控制面两条发现面过脱敏器」这件事**做对了方向**，
//	  但它的**覆盖面**只有**工具描述**一个字段
//	  ⇒ ⇒ 同一类对象（适配器）的自由文本、同一类对象（工具）的**输入 schema**
//	  ⇒ ⇒ **从来没有**过脱敏器
//	  ⇒ ⇒ 与「工具描述已脱敏」的既有口径**分裂**（同一个响应体里肉眼可见）。
//
//	★ 本轮的另外两条 ★：
//	  · **R9-2**＝第六轮只改了**列表面**，**单条面**原样回出
//	    ⇒ 「同一个字段、同一个对象、两条面」⇒ 列表面脱敏、单条面不脱敏。
//	  · **R9-4**＝引导面（**免认证**面）的 IP 限流**无条件信 XFF**
//	    ⇒ ⇒ 限流**完全可被伪造头绕过** ⇒ 免认证签发面变成「无限制签发」。
//
//	★ 负控口径（★ 沿用第七轮的教训：负控自己也要能被验证 ★）：
//	  每条用例都必须有**能红**的路径 ⇒ 详见各用例的负控注释。

// ── 通用：控制面 GET 的响应体（文本） ──

func r9ControlGet(t *testing.T, srvURL, path, secret string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srvURL+path, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	raw, _ := json.Marshal(out)
	return resp.StatusCode, string(raw)
}

// r9SeedAdapter 登记一条带自由文本的适配器 + 一条带自由文本与 schema 的工具。
func r9SeedAdapter(t *testing.T, g *Gateway, adapterPII, toolPII, schemaPII string) {
	t.Helper()
	now := time.Now()
	adapter := Adapter{
		Name:         "memora",
		TenantID:     "default",
		Description:  adapterPII,
		Instructions: "INSTR " + adapterPII,
		Endpoint:     "http://example.invalid/mcp",
		Enabled:      true,
		Capability:   "memory",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	tool := Tool{
		Name:        "memora__a_tool",
		Adapter:     "memora",
		TenantID:    "default",
		Description: toolPII,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"contact":{"type":"string","description":"` +
			schemaPII + `"}}}`),
		Visibility:  VisibilityPublic,
		Sensitivity: SensitivityRead,
		Enabled:     true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := g.store.PutAdapter(context.Background(), adapter); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	if err := g.store.PutTool(context.Background(), tool); err != nil {
		t.Fatalf("put tool: %v", err)
	}
}

// ── R9-1：控制面**适配器**描述不得外传原文 ──
//
//	★ 负控（NC-R9-A）★：把 `maskAdapterForControl` 的调用摘掉
//	  ⇒ 三条用例**同时变红**（`/catalog` `/adapters` `/adapters/{name}`）
//	  ⇒ 还原后**逐字节一致**。
func TestRound9ControlAdapterDescriptionIsMasked(t *testing.T) {
	const pii = "someone@example.com"
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{
		ScopeRead, ScopeExecute, ScopeRegister, ScopeAnalyze, ScopeManage, ScopeTopology}})
	r9SeedAdapter(t, g, "ADAPTER "+pii, "TOOL "+pii, "SCHEMA "+pii)

	for _, path := range []string{
		"/mcp/control/catalog",
		"/mcp/control/adapters",
		"/mcp/control/adapters/memora",
	} {
		status, body := r9ControlGet(t, srv.URL, path, secret)
		if status != http.StatusOK {
			t.Fatalf("path=%s status=%d body=%s", path, status, body)
		}
		if strings.Contains(body, "ADAPTER "+pii) || strings.Contains(body, "INSTR "+pii) {
			t.Errorf("R9-1 FAIL: path=%s leaks the adapter free text: %s", path, body)
		}
	}
}

// ── R9-2：控制面**单条**工具视图不得外传原文（与列表面同口径） ──
//
//	★ 负控（NC-R9-B）★：把单条面的 `maskToolForControl` 退回 `tool`
//	  ⇒ 本用例**变红** ⇒ 而列表面那条**仍然绿** ⇒ ⇒ **两面对拍**成立。
func TestRound9SingleToolViewIsMasked(t *testing.T) {
	const pii = "someone@example.com"
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{
		ScopeRead, ScopeExecute, ScopeRegister, ScopeAnalyze, ScopeManage}})
	r9SeedAdapter(t, g, "ADAPTER "+pii, "TOOL "+pii, "SCHEMA "+pii)

	singleStatus, singleBody := r9ControlGet(t, srv.URL, "/mcp/control/tools/memora__a_tool", secret)
	listStatus, listBody := r9ControlGet(t, srv.URL, "/mcp/control/tools", secret)
	if singleStatus != http.StatusOK || listStatus != http.StatusOK {
		t.Fatalf("single=%d list=%d", singleStatus, listStatus)
	}
	if strings.Contains(singleBody, "TOOL "+pii) {
		t.Errorf("R9-2 FAIL: single-tool view leaks the description: %s", singleBody)
	}
	// ★ 反向对照：列表面**必须**是脱敏后的 ⇒ 若两面口径一致，本断言成立。
	if !strings.Contains(listBody, "[REDACTED_EMAIL]") {
		t.Errorf("R9-2 precondition failed: the list view is not masked: %s", listBody)
	}
	if strings.Contains(listBody, "TOOL "+pii) {
		t.Errorf("R9-2 FAIL: list view leaks the description: %s", listBody)
	}
}

// ── R9-3：控制面**输入 schema** 不得外传原文 ──
//
//	★ 负控（NC-R9-C）★：把 `maskToolSchemaForControl` 退回原值
//	  ⇒ 本用例**变红** ⇒ 还原后逐字节一致。
func TestRound9ControlToolSchemaIsMasked(t *testing.T) {
	const pii = "someone@example.com"
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{
		ScopeRead, ScopeExecute, ScopeRegister, ScopeAnalyze, ScopeManage}})
	r9SeedAdapter(t, g, "ADAPTER "+pii, "TOOL "+pii, "SCHEMA "+pii)

	for _, path := range []string{
		"/mcp/control/tools",
		"/mcp/control/tools/memora__a_tool",
		"/mcp/control/catalog",
	} {
		status, body := r9ControlGet(t, srv.URL, path, secret)
		if status != http.StatusOK {
			t.Fatalf("path=%s status=%d body=%s", path, status, body)
		}
		if strings.Contains(body, "SCHEMA "+pii) {
			t.Errorf("R9-3 FAIL: path=%s leaks the input schema: %s", path, body)
		}
	}
}

// ── R9-3b：脱敏后的 schema 必须**仍是合法 JSON**（fail-closed 的另一半） ──
//
//	★ 口径 ★：schema 是**结构化**文档 ⇒ 走**结构化**脱敏（逐字面量保真）
//	  ⇒ ⇒ 键名与结构**逐字节保真** ⇒ ⇒ 客户端的 schema 校验器**仍能用**。
func TestRound9ControlToolSchemaStaysValidJSON(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{
		ScopeRead, ScopeExecute, ScopeRegister, ScopeAnalyze, ScopeManage}})
	r9SeedAdapter(t, g, "ADAPTER x", "TOOL x", "SCHEMA someone@example.com")

	_, body := r9ControlGet(t, srv.URL, "/mcp/control/tools/memora__a_tool", secret)
	var out struct {
		InputSchema json.RawMessage `json:"input_schema"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode: %v body=%s", err, body)
	}
	if len(out.InputSchema) == 0 {
		t.Fatalf("input schema missing: %s", body)
	}
	if !json.Valid(out.InputSchema) {
		t.Errorf("R9-3b FAIL: masked schema is not valid JSON: %s", out.InputSchema)
	}
	// ★ 结构**逐字保真**：`type` 与 `properties` 必须在。
	var schema map[string]any
	if err := json.Unmarshal(out.InputSchema, &schema); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	if schema["type"] != "object" {
		t.Errorf("R9-3b FAIL: schema structure changed: %s", out.InputSchema)
	}
	if _, ok := schema["properties"]; !ok {
		t.Errorf("R9-3b FAIL: schema properties dropped: %s", out.InputSchema)
	}
}

// ── R9-4：bootstrap 引导面的 IP 限流**不得**被伪造的 XFF 绕过 ──
//
//	★ 负控（NC-R9-D）★：把 `ClientIP` 退回「无条件信 XFF 第一跳」
//	  ⇒ 本用例**变红** ⇒ 还原后逐字节一致。
func TestRound9BootstrapIPLimitSurvivesForgedXFF(t *testing.T) {
	_, srv := newTestGateway(t, nil, func(c *Config) {
		c.Bootstrap = BootstrapConfig{
			Enabled: true, ApplyIPLimit: 2, ApplyDeviceLimit: 1000,
			ReadIPLimit: 100000, IdempotencyTTL: 15 * time.Minute,
			AutoApprove: true, TenantID: "default",
		}
	})

	apply := func(i int, xff string) int {
		body, _ := json.Marshal(map[string]any{
			"requestId":  "req-" + string(rune('a'+i)),
			"deviceName": "dev-" + string(rune('a'+i)),
		})
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp/control/keys/apply", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", xff)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}

	// ★ 轮换伪造 IP ⇒ 修复前每次都是 200（限流**完全没约束到**）。
	//   修复后 ⇒ 全部落到**直接对端**（同一个桶）⇒ 第 3 次起 429。
	statuses := []int{}
	for i := 0; i < 5; i++ {
		statuses = append(statuses, apply(i, "10.0.0."+string(rune('0'+i))))
	}
	if statuses[0] != http.StatusOK {
		t.Fatalf("first apply should succeed, got %d (%v)", statuses[0], statuses)
	}
	if statuses[2] != http.StatusTooManyRequests {
		t.Errorf("R9-4 FAIL: forged X-Forwarded-For bypasses the per-IP limit: %v", statuses)
	}
}

// ── R9-4b：可信代理网段内的对端 ⇒ **仍然**采信 XFF（不误伤既有部署） ──
//
//	★ 口径 ★：修法是「**有条件**地信 XFF」⇒ ⇒ 配置了可信代理网段时
//	  ⇒ 转发头**仍然生效** ⇒ ⇒ 既有「网关在 nginx 后面」的口径**不变**。
func TestRound9ClientIPTrustsXFFOnlyFromTrustedProxy(t *testing.T) {
	// ★ 未配置可信代理网段 ⇒ 不信 XFF。
	t.Setenv(EnvTrustedProxyCIDRs, "")
	r9ResetTrustedProxyCache()
	req, _ := http.NewRequest(http.MethodGet, "http://x/mcp", nil)
	req.RemoteAddr = "10.1.2.3:5555"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := ClientIP(req); got != "10.1.2.3" {
		t.Errorf("R9-4b FAIL: untrusted peer must not be believed: got %q", got)
	}

	// ★ 配置了可信代理网段 ⇒ 采信 XFF 的第一跳。
	t.Setenv(EnvTrustedProxyCIDRs, "10.0.0.0/8")
	r9ResetTrustedProxyCache()
	req2, _ := http.NewRequest(http.MethodGet, "http://x/mcp", nil)
	req2.RemoteAddr = "10.1.2.3:5555"
	req2.Header.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.1")
	if got := ClientIP(req2); got != "203.0.113.9" {
		t.Errorf("R9-4b FAIL: trusted proxy must still be believed: got %q", got)
	}

	// ★ 非法 CIDR ⇒ **忽略该条**（不毒化整张表）⇒ 仍按「无可信代理」处理。
	t.Setenv(EnvTrustedProxyCIDRs, "not-a-cidr")
	r9ResetTrustedProxyCache()
	req3, _ := http.NewRequest(http.MethodGet, "http://x/mcp", nil)
	req3.RemoteAddr = "10.1.2.3:5555"
	req3.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := ClientIP(req3); got != "10.1.2.3" {
		t.Errorf("R9-4b FAIL: invalid CIDR must fall back to RemoteAddr: got %q", got)
	}
}

// r9ResetTrustedProxyCache 重置可信代理网段缓存（**仅测试用**）。
//
// ★ 生产路径**不需要**它：env 在进程启动时读一次即可 ⇒ 缓存是刻意的
//
//	（解析 CIDR 不该在每个请求上跑一遍）。
//
// ★ 测试需要它，因为 `t.Setenv` 会在**同一个进程内**改 env ⇒ 必须清缓存
//
//	才能让下一次解析看到新值。
func r9ResetTrustedProxyCache() {
	trustedProxyOnce = sync.Once{}
	trustedProxyNets = nil
}
