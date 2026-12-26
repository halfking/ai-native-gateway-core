package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// ★ 2026-12-26（第十轮审计）★：schema 的 default / example 若是**对象或数组**，
// 以及 examples 数组里的**对象元素**，其内部字符串此前不过脱敏器。
func TestRound10SchemaContainerFreeTextIsMasked(t *testing.T) {
	r := NewRedactor(true)
	const pii = "owner@example.com"
	cases := []string{
		"{\"type\":\"object\",\"default\":{\"owner_email\":\"" + pii + "\"}}",
		"{\"type\":\"array\",\"default\":[\"" + pii + "\"]}",
		"{\"examples\":[{\"note\":\"" + pii + "\"}]}",
		"{\"example\":{\"note\":\"" + pii + "\"}}",
		"{\"example\":[\"" + pii + "\"]}",
		"{\"default\":{\"nested\":{\"deep\":[\"" + pii + "\"]}}}",
		"{\"examples\":[[\"" + pii + "\"]]}",
	}
	for _, in := range cases {
		out := maskSchemaFreeText(r, in)
		if !json.Valid([]byte(out)) {
			t.Errorf("masked schema is not valid JSON: in=%s out=%s", in, out)
		}
		if strings.Contains(out, pii) {
			t.Errorf("R10 FAIL: container free text leaked: in=%s out=%s", in, out)
		}
	}

	// 契约位不得被改写：enum / const / properties 键名 / required。
	contract := "{\"properties\":{\"owner@example.com\":{\"type\":\"string\",\"enum\":[\"owner@example.com\"],\"const\":\"owner@example.com\"}},\"required\":[\"owner@example.com\"],\"minimum\":9999999999999999}"
	if out := maskSchemaFreeText(r, contract); out != contract {
		t.Errorf("R10 FAIL: contract positions were rewritten:\n in=%s\nout=%s", contract, out)
	}
	// default 对象内部的键名保留（只遮值）。
	keyed := "{\"default\":{\"owner@example.com\":\"owner@example.com\"}}"
	out := maskSchemaFreeText(r, keyed)
	if !strings.Contains(out, "{\"owner@example.com\":\"[REDACTED_EMAIL]\"}") {
		t.Errorf("R10 FAIL: default object key/value handling wrong: %s", out)
	}
}

// ★ 第十轮审计 ★：适配器 / 工具的 POST 与 PUT 响应面必须与 GET 同口径脱敏。
func TestRound10ControlWriteResponsesAreMasked(t *testing.T) {
	const pii = "someone@example.com"
	g, srv := newTestGateway(t, nil)
	r9SeedAdapter(t, g, "ADAPTER "+pii, "TOOL "+pii, "SCHEMA "+pii)

	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		"{\"name\":\"r10ad\",\"endpoint\":\"http://example.invalid/mcp\",\"description\":\"ADAPTER "+pii+"\",\"instructions\":\"INSTR "+pii+"\",\"enabled\":true}")
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R10 FAIL: POST /adapters echoes unmasked free text: %s", raw)
	}

	// 局部更新不带 description ⇒ 响应里是既有的存储原文 ⇒ 必须脱敏。
	status, _, raw = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/adapters/memora", "{\"capability\":\"memory\"}")
	if status != http.StatusOK {
		t.Fatalf("update adapter status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R10 FAIL: PUT /adapters echoes unmasked stored free text: %s", raw)
	}

	status, _, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/tools",
		"{\"name\":\"memora__r10\",\"adapter\":\"memora\",\"description\":\"TOOL "+pii+"\",\"input_schema\":{\"type\":\"object\",\"default\":{\"e\":\""+pii+"\"}},\"enabled\":true}")
	if status != http.StatusCreated {
		t.Fatalf("create tool status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R10 FAIL: POST /tools echoes unmasked free text: %s", raw)
	}

	status, _, raw = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/tools/memora__a_tool", "{\"enabled\":true}")
	if status != http.StatusOK {
		t.Fatalf("update tool status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R10 FAIL: PUT /tools echoes unmasked stored free text: %s", raw)
	}

	// 存储面仍保留原文（R-L484-1 的既有取舍不变）⇒ 脱敏只发生在响应那一跳。
	stored, err := g.store.GetAdapter(t.Context(), "default", "memora")
	if err != nil || stored == nil {
		t.Fatalf("get stored adapter: %v", err)
	}
	if !strings.Contains(stored.Description, pii) {
		t.Errorf("stored adapter description unexpectedly changed: %q", stored.Description)
	}
}

// ★ 第十轮审计 ★：可信代理用 $proxy_add_x_forwarded_for 追加真实对端
// ⇒ XFF 第一跳是客户端可伪造的 ⇒ 不得被采信。
func TestRound10ClientIPIgnoresSpoofedXFFPrefix(t *testing.T) {
	t.Setenv(EnvTrustedProxyCIDRs, "10.0.0.0/8")
	r9ResetTrustedProxyCache()
	// ★ 收尾复位进程级缓存 ⇒ 不污染同进程内后续用例
	//   （★ 可信代理网段缓存是**全局**的 ⇒ 改了 env 必须复位 ★）。
	t.Cleanup(r9ResetTrustedProxyCache)

	req, _ := http.NewRequest(http.MethodPost, "http://x/mcp/control/keys/apply", nil)
	req.RemoteAddr = "10.0.0.9:1234"
	req.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.9")
	req.Header.Set("X-Real-IP", "203.0.113.9")
	if got := ClientIP(req); got != "203.0.113.9" {
		t.Errorf("R10 FAIL: spoofed XFF prefix believed: got %q", got)
	}

	// 没有 X-Real-IP ⇒ 从右向左取第一个非可信代理跳。
	req2, _ := http.NewRequest(http.MethodPost, "http://x/mcp/control/keys/apply", nil)
	req2.RemoteAddr = "10.0.0.9:1234"
	req2.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.9")
	if got := ClientIP(req2); got != "203.0.113.9" {
		t.Errorf("R10 FAIL: without X-Real-IP spoofed prefix believed: got %q", got)
	}

	// 多级可信代理：右侧可信跳被跳过。
	req3, _ := http.NewRequest(http.MethodPost, "http://x/mcp/control/keys/apply", nil)
	req3.RemoteAddr = "10.0.0.9:1234"
	req3.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.9, 10.0.0.8")
	if got := ClientIP(req3); got != "203.0.113.9" {
		t.Errorf("R10 FAIL: multi-proxy chain resolved to %q", got)
	}

	// 直接对端不可信 ⇒ 仍然忽略全部转发头。
	req4, _ := http.NewRequest(http.MethodPost, "http://x/mcp/control/keys/apply", nil)
	req4.RemoteAddr = "198.51.100.7:1234"
	req4.Header.Set("X-Real-IP", "203.0.113.9")
	req4.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := ClientIP(req4); got != "198.51.100.7" {
		t.Errorf("R10 FAIL: untrusted peer headers believed: got %q", got)
	}
}
