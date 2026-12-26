package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// ★ 2026-12-26（第十轮批判式审计轮 R10-4）★：**X-Real-IP 也是客户端可伪造的**。
//
//	211 的真实 nginx 形态：
//
//	  map $http_x_real_ip $ns_real_ip {
//	      default  $http_x_real_ip;   ← 客户端自带时**原样透传**（不覆盖）
//	      ''       $remote_addr;
//	  }
//	  proxy_set_header X-Real-IP $ns_real_ip;
//	  proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
//
//	⇒ 客户端自带 X-Real-IP ⇒ nginx 不覆盖 ⇒ ⇒ X-Real-IP **可伪造**
//	⇒ ⇒ 把它放在**最高**优先级等于把 R9-4 刚补上的绕过口子重新打开。
//
//	★ 修法（互证）：X-Real-IP 只有在**与 XFF 链推导出的客户端 IP 一致**时才采信
//	⇒ ⇒ 单条通道被伪造时无法生效 ⇒ 两条通道必须**同时**指向同一个 IP。
func TestRound10ClientIPRejectsSpoofedXRealIP(t *testing.T) {
	t.Setenv(EnvTrustedProxyCIDRs, "127.0.0.0/8")
	r9ResetTrustedProxyCache()
	// ★ 收尾**必须**把缓存复位 ⇒ 否则本用例留下的
	//   `127.0.0.0/8` 会污染**同进程内后续用例**的判定
	//   （★ 实测踩过：`TestRound9BootstrapIPLimitSurvivesForgedXFF`
	//     在本用例之后跑 ⇒ 它期望「无可信代理」⇒ 却被本用例的残留污染 ⇒ 红 ★）。
	//   ⇒ ⇒ 缓存是**进程级全局** ⇒ 改了 env 就必须复位 ⇒ 用 `t.Cleanup` 兜底。
	t.Cleanup(r9ResetTrustedProxyCache)

	// ★ 场景 A：X-Real-IP 与 XFF 推导值**一致** ⇒ 采信（两条通道互证成功）。
	reqA, _ := http.NewRequest(http.MethodPost, "http://x/mcp/control/keys/apply", nil)
	reqA.RemoteAddr = "127.0.0.1:1234"
	reqA.Header.Set("X-Real-IP", "203.0.113.9")
	reqA.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := ClientIP(reqA); got != "203.0.113.9" {
		t.Errorf("R10-4 FAIL: agreeing X-Real-IP should be believed: got %q", got)
	}

	// ★ 场景 B（★ 攻击面 ★）：客户端自带 X-Real-IP（伪造）＋ nginx 追加的 XFF
	//   ⇒ X-Real-IP 与链推导值**矛盾** ⇒ **不采信** ⇒ 落回链推导值（不可伪造）。
	reqB, _ := http.NewRequest(http.MethodPost, "http://x/mcp/control/keys/apply", nil)
	reqB.RemoteAddr = "127.0.0.1:1234"
	reqB.Header.Set("X-Real-IP", "6.6.6.6")
	reqB.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.9")
	if got := ClientIP(reqB); got != "203.0.113.9" {
		t.Errorf("R10-4 FAIL: spoofed X-Real-IP believed: got %q", got)
	}

	// ★ 场景 C：**没有 XFF** ⇒ X-Real-IP 无对照 ⇒ fail-closed ⇒ 落回直接对端。
	reqC, _ := http.NewRequest(http.MethodPost, "http://x/mcp/control/keys/apply", nil)
	reqC.RemoteAddr = "127.0.0.1:1234"
	reqC.Header.Set("X-Real-IP", "203.0.113.9")
	if got := ClientIP(reqC); got != "127.0.0.1" {
		t.Errorf("R10-4 FAIL: unverified X-Real-IP believed: got %q", got)
	}

	// ★ 场景 D：X-Real-IP 非法（不是 IP）⇒ 同样不采信。
	reqD, _ := http.NewRequest(http.MethodPost, "http://x/mcp/control/keys/apply", nil)
	reqD.RemoteAddr = "127.0.0.1:1234"
	reqD.Header.Set("X-Real-IP", "not-an-ip")
	reqD.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := ClientIP(reqD); got != "203.0.113.9" {
		t.Errorf("R10-4 FAIL: malformed X-Real-IP believed: got %q", got)
	}

	// ★ 场景 E：直接对端**不可信** ⇒ 全部转发头忽略（既有口径不变）。
	reqE, _ := http.NewRequest(http.MethodPost, "http://x/mcp/control/keys/apply", nil)
	reqE.RemoteAddr = "198.51.100.7:1234"
	reqE.Header.Set("X-Real-IP", "203.0.113.9")
	reqE.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := ClientIP(reqE); got != "198.51.100.7" {
		t.Errorf("R10-4 FAIL: untrusted peer headers believed: got %q", got)
	}
}

// ★ 2026-12-26（第十轮批判式审计轮 R10-5）★：适配器的**同类自由文本**一起遮。
//
//	R9-1 只遮了 `Description` / `Instructions` 两个标量
//	⇒ 而 `DisplayName` / `UseCases` / `Tags` / `Work` **同样来自上游自述**
//	⇒ ⇒ 口径分裂（同一响应体里一个遮了、四个没遮）。
func TestRound10AdapterSiblingFreeTextIsMasked(t *testing.T) {
	const pii = "someone@example.com"
	g, srv := newTestGateway(t, nil)

	now := time.Now()
	adapter := Adapter{
		Name:         "memora",
		TenantID:     "default",
		DisplayName:  "DISPLAY " + pii,
		Description:  "DESC " + pii,
		Instructions: "INSTR " + pii,
		UseCases:     []string{"USECASE " + pii},
		Tags:         []string{"TAG " + pii},
		Work:         []string{"WORK " + pii},
		Endpoint:     "http://example.invalid/mcp",
		Enabled:      true,
		Capability:   "memory",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := g.store.PutAdapter(context.Background(), adapter); err != nil {
		t.Fatalf("put adapter: %v", err)
	}

	// 面 A：GET /adapters/{name}
	status, _, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters/memora", "")
	if status != http.StatusOK {
		t.Fatalf("get adapter status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R10-5 FAIL: GET /adapters leaked sibling free text: %s", raw)
	}

	// 面 B：GET /adapters（列表面）
	status, _, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters", "")
	if status != http.StatusOK {
		t.Fatalf("list adapters status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R10-5 FAIL: GET /adapters list leaked sibling free text: %s", raw)
	}

	// 面 C：GET /catalog（目录面 ⇒ 另一条独立路径）
	status, _, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/catalog", "")
	if status != http.StatusOK {
		t.Fatalf("catalog status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R10-5 FAIL: GET /catalog leaked sibling free text: %s", raw)
	}

	// ★ 面 D：**写响应面**（POST /adapters）也必须同口径。
	status, _, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"r10sib","endpoint":"http://example.invalid/mcp","display_name":"D `+pii+
			`","description":"D `+pii+`","use_cases":["U `+pii+`"],"tags":["T `+pii+
			`"],"work":["W `+pii+`"],"enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R10-5 FAIL: POST /adapters leaked sibling free text: %s", raw)
	}

	// ★ 契约位不得被改写：适配器名 / 端点 / 能力域原样。
	var view map[string]any
	if err := json.Unmarshal([]byte(raw), &view); err != nil {
		t.Fatalf("unmarshal create response: %v", err)
	}
	if view["name"] != "r10sib" {
		t.Errorf("R10-5 FAIL: adapter name rewritten: %v", view["name"])
	}
	if view["endpoint"] != "http://example.invalid/mcp" {
		t.Errorf("R10-5 FAIL: adapter endpoint rewritten: %v", view["endpoint"])
	}
}
