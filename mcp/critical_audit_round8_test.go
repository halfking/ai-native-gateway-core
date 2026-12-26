package mcp

import (
	"net/http"
	"strings"
	"testing"
)

// ★ 2026-12-26（第八轮批判式审计轮 R8-1）★：
//
//	**上游错误体不得外传原文**。
//
//	★ 起点 ★＝第七轮收口时的**复审探针**发现：
//	  第五轮（R5-4）把**脱敏器**挂到了错误面上 ⇒ 解决了「规则**认得**的
//	  形状」（邮箱／卡号／长凭据）⇒ 但**规则认不得**的形状仍原样穿过。
//
//	★ 实测（★ PROBE-R8-A ★）：
//	  上游 500，响应体 = `{"error":{"message":"failed for user@example.com ...","token":"Bearer Bearer memora"}}`
//	  （token 仅 6 个字符）
//	  ⇒ 客户端拿到
//	    `"upstream call failed: mcp: upstream http 500: {\"error\":{...,\"token\":\"Bearer Bearer Bearer memora\"}}"`
//	  ⇒ 审计环的 `detail.error` 与 `reason` **同样**含明文 token
//	  ⇒ ⇒ **凭据同时落到调用方与长期留存的审计环**。
//
//	★ 根因（★ 不是「规则不够多」，是**思路**有洞 ★）：
//	  `domains/secretmask` 的 bearer 规则要求 **20+ 字符**
//	  ⇒ 那个下限是**刻意的防误伤**（它自己的测试
//	  `TestMaskSecrets_PreservesLegitText` 要求「短 token 原样保留」）
//	  ⇒ ⇒ **短 token 漏过**不是规则的疏漏，而是**设计取舍**
//	  ⇒ ⇒ 而掩码器是**黑名单**（按已知形状遮）⇒ 对**未知形状**永远无效
//	  ⇒ ⇒ 上游错误体是**不可信自由文本** ⇒ 「先遮后传」这条思路本身有洞。
//
//	★ 修法（★ 白名单 ★）：
//	  上游错误体 ⇒ 只外传**结构化、低熵**的元数据：
//	  · `upstream http <status>`
//	  · `upstream http <status> (code <jsonrpc-code>)`（上游错误体是 JSON
//	    且带**整数** JSON-RPC 错误码时）
//	  ⇒ **自由文本一律不外传**。
//
//	★ 契约核对（★ 逐条 ★）：
//	  · 错误码仍是 **-32000**（`03-legacy-merge-map.md` 第 99／119 条）✓
//	  · 第五轮源码门钉的是**调用形态** ⇒ 形态不变 ✓
//	  · 第五轮用例断言的是「敏感值不得原样到达」⇒ 仍成立 ✓

// ── R8-1：上游错误体里的凭据不得到达调用方，也不得落进审计环 ──
func TestRound8UpstreamErrorBodyIsNotEchoed(t *testing.T) {
	const secretToken = "memora-short-token"
	up := newFakeUpstream(t, []map[string]any{{"name": "a_tool"}})
	up.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.count++
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"error":{"code":-32001,"message":"boom","token":"sk-live-x1"}}`))
	})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	_, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "memora__a_tool"},
	})
	msg, _ := body["error"].(map[string]any)
	s := r5JSON(msg["message"])

	// ★ 负控方向①：上游错误体的**任何**自由文本都不得出现。
	if strings.Contains(s, secretToken) {
		t.Fatalf(">>> STILL BROKEN: upstream error body reached caller: %s", s)
	}
	if strings.Contains(s, "boom") {
		t.Fatalf(">>> STILL BROKEN: upstream free-text message reached caller: %s", s)
	}
	// ★ 负控方向②：**状态码元数据**必须在（否则运维失去定位能力）。
	if !strings.Contains(s, "upstream http 500") {
		t.Fatalf("status-code metadata was lost: %s", s)
	}
	// ★ 负控方向③：**结构化的 JSON-RPC 错误码**必须在（这是白名单放行的内容）。
	if !strings.Contains(s, "-32001") {
		t.Fatalf("jsonrpc error code was lost: %s", s)
	}

	// ★ 负控方向④：**审计环**里也不得出现上游自由文本。
	for _, ev := range g.audit.Recent(100) {
		blob := r5JSON(ev)
		if strings.Contains(blob, secretToken) || strings.Contains(blob, "boom") {
			t.Fatalf(">>> STILL BROKEN: upstream free text reached the audit ring: %s", blob)
		}
	}
}

// ── R8-1（负向对照）：非 JSON 的上游错误体 ⇒ 只剩状态码元数据 ──
//
// ★ 上游回 HTML 错误页／纯文本（极常见）⇒ 拿不到结构化码
//
//	⇒ ⇒ 退到**最保守**的一档（只有状态码）⇒ **不泄漏任何自由文本**。
func TestRound8NonJSONUpstreamErrorLeaksNothing(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a_tool"}})
	up.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.count++
		w.WriteHeader(502)
		_, _ = w.Write([]byte(`<html><body>upstream token memora123 failed</body></html>`))
	})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	_, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "memora__a_tool"},
	})
	msg, _ := body["error"].(map[string]any)
	s := r5JSON(msg["message"])
	if strings.Contains(s, "html") || strings.Contains(s, "body") || strings.Contains(s, "memora123") {
		t.Fatalf(">>> STILL BROKEN: non-JSON upstream body reached caller: %s", s)
	}
	if !strings.Contains(s, "upstream http 502") {
		t.Fatalf("status-code metadata was lost: %s", s)
	}
}

// ── R8-1（结构面）：错误码仍是 -32000，客户端既有分支不受影响 ──
func TestRound8UpstreamErrorKeepsJSONRPCErrorCode(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a_tool"}})
	up.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.count++
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"error":{"code":-32001,"message":"boom"}}`))
	})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	_, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "memora__a_tool"},
	})
	if got := rpcErrorCode(body); got != CodeUpstreamError {
		t.Fatalf("upstream error code changed: got=%d want=%d", got, CodeUpstreamError)
	}
}

// ── R8-1（源码面）：掩码调用形态不变（第五轮源码门依赖它）──
func TestRound8UpstreamErrorMaskCallShapeUnchanged(t *testing.T) {
	// ★ 第五轮 `TestRound5SourceGates` 钉的是**调用形态** ⇒
	//   本轮改的是**函数内部** ⇒ 形态必须**逐字**不变。
	if !strings.Contains(readSource(t, "server.go"), "maskUpstreamError(g.redactor, err)") {
		t.Fatal("★ upstream error mask call shape changed (R5 source gate depends on it)")
	}
}
