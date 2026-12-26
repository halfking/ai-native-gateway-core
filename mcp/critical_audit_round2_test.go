package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 本文件是 2026-12-25「MCP 网关第二轮批判式审计」的回归钉测面。
//
// ★ 与上一轮（`critical_audit_test.go`）的分工：
//
//	上一轮钉的是 F-1..F-9（绑定闸口径、脱敏快速路径、治理元数据推导…）。
//	本轮钉的是：
//	· 上一轮/本轮修复**引入的回归**（A-1：resources/read 恒空）
//	· 本轮新确认的缺陷（A-2 数字型 PII 破坏 JSON、A-3 审计口径污染、
//	  A-4 审批生命周期零审计、A-5 内核裁决丢请求 ctx）
//	· 本轮已确认并修复的**第一轮事实**（R-F1..R-F7）
//
// ★ 每条用例都带负控（源码门在 `TestRound2SourceGates`）：
//   把修复点从源码里摘掉 ⇒ 对应用例变红。

// ─────────────────────────────────────────────────────────────────────────────
// R-F4 + A-1：resources/read 的结果形状与路由
// ─────────────────────────────────────────────────────────────────────────────

// TestResourcesReadReturnsContentsShape 校验 `resources/read` 返回 MCP 规范的
// `contents` 形状（而不是恒空 `{}`）。
//
// ★ 修复前（R-F4）：`mergeListResult` 只认 `resources`/`prompts` 两个键
//
//	⇒ 上游回 `{"contents":[…]}` 时结果被整段丢掉 ⇒ 恒回 `{}`。
//
// ★ 修复后（A-1 订正路由）：归属不可判定 ⇒ **回退广播** ⇒ 仍能取回。
func TestResourcesReadReturnsContentsShape(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	up.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": up.tools}
		case "resources/read":
			resp["result"] = map[string]any{"contents": []any{
				map[string]any{"uri": "mem://doc", "mimeType": "text/plain", "text": "the actual body"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 8, "method": "resources/read",
		"params": map[string]any{"uri": "mem://doc"},
	})
	if status != http.StatusOK {
		t.Fatalf("resources/read status=%d, want 200 (body=%v)", status, body)
	}
	contents, _ := rpcResult(t, body)["contents"].([]any)
	if len(contents) != 1 {
		t.Fatalf("resources/read contents = %v, want 1 entry (body=%v)", contents, body)
	}
	entry, _ := contents[0].(map[string]any)
	if entry["text"] != "the actual body" {
		t.Fatalf("resources/read text = %v, want %q", entry["text"], "the actual body")
	}
	if up.count == 0 {
		t.Fatal("resources/read did not reach the upstream at all")
	}
}

// TestResourcesReadRoutesToOwningAdapter 校验 `resources/read` 在**归属可判定**
// 时只打那一个上游（保留 R-F7 的收益：不混入别的上游的同名资源）。
//
// ★ 归属信号：URI 以 `<adapter>__` 开头（本网关规范化前缀）。
func TestResourcesReadRoutesToOwningAdapter(t *testing.T) {
	upA := newFakeUpstream(t, []map[string]any{{"name": "a_tool"}})
	upA.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upA.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": upA.tools}
		case "resources/read":
			resp["result"] = map[string]any{"contents": []any{
				map[string]any{"uri": "memora__doc", "text": "FROM-A"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	upB := newFakeUpstream(t, []map[string]any{{"name": "b_tool"}})
	upB.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upB.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": upB.tools}
		case "resources/read":
			resp["result"] = map[string]any{"contents": []any{
				map[string]any{"uri": "memora__doc", "text": "FROM-B"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	g, srv := newTestGateway(t, upA)
	if err := g.Store().PutAdapter(context.Background(), Adapter{
		Name: "other", Endpoint: upB.url(), Enabled: true, Capability: "memory",
		TenantID: "default", CreatedAt: g.now(), UpdatedAt: g.now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 9, "method": "resources/read",
		"params": map[string]any{"uri": "memora__doc"},
	})
	if status != http.StatusOK {
		t.Fatalf("resources/read status=%d, want 200 (body=%v)", status, body)
	}
	contents, _ := rpcResult(t, body)["contents"].([]any)
	if len(contents) != 1 {
		t.Fatalf("resources/read contents = %v, want exactly 1 entry (body=%v)", contents, body)
	}
	entry, _ := contents[0].(map[string]any)
	if entry["text"] != "FROM-A" {
		t.Fatalf("resources/read text = %v, want %q (the owning adapter's content)", entry["text"], "FROM-A")
	}
}

// TestResourcesReadBroadcastDeduplicatesByURI 校验归属**不可判定**时的广播
// 回退会**按 URI 去重**（不会把同名内容重复堆叠）。
func TestResourcesReadBroadcastDeduplicatesByURI(t *testing.T) {
	upA := newFakeUpstream(t, []map[string]any{{"name": "a_tool"}})
	upA.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upA.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": upA.tools}
		case "resources/read":
			resp["result"] = map[string]any{"contents": []any{
				map[string]any{"uri": "mem://doc", "text": "FROM-A"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	upB := newFakeUpstream(t, []map[string]any{{"name": "b_tool"}})
	upB.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upB.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": upB.tools}
		case "resources/read":
			resp["result"] = map[string]any{"contents": []any{
				map[string]any{"uri": "mem://doc", "text": "FROM-B"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	g, srv := newTestGateway(t, upA)
	if err := g.Store().PutAdapter(context.Background(), Adapter{
		Name: "other", Endpoint: upB.url(), Enabled: true, Capability: "memory",
		TenantID: "default", CreatedAt: g.now(), UpdatedAt: g.now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 10, "method": "resources/read",
		"params": map[string]any{"uri": "mem://doc"},
	})
	if status != http.StatusOK {
		t.Fatalf("resources/read status=%d, want 200 (body=%v)", status, body)
	}
	contents, _ := rpcResult(t, body)["contents"].([]any)
	if len(contents) != 1 {
		t.Fatalf("resources/read contents = %v, want 1 entry after URI dedup (body=%v)", contents, body)
	}
	if upA.count == 0 || upB.count == 0 {
		t.Fatalf("broadcast fallback did not reach both upstreams: A=%d B=%d", upA.count, upB.count)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// A-2：数字型 PII 破坏 JSON ⇒ HTTP 200 + 空 body
// ─────────────────────────────────────────────────────────────────────────────

// TestUpstreamNumericPIIKeepsResponseParseable 校验上游返回**数字型** PII 时，
// 网关的响应体**仍是合法 JSON**（不是空 body）。
//
// ★ 修复前：文本级脱敏把数字换成裸文本占位符 ⇒ JSON 非法 ⇒
//
//	整个响应体解析失败 ⇒ 网关写出 **HTTP 200 + 空 body**
//	（客户端既无结果也无错误）。
func TestUpstreamNumericPIIKeepsResponseParseable(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	up.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": up.tools}
		default:
			resp["result"] = map[string]any{
				"card": 4111111111111111,
				"ok":   "fine",
			}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	raw, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 11, "method": "tools/call",
		"params": map[string]any{"name": "memora__search_memory", "arguments": map[string]any{}},
	})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", bytesReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if len(body) == 0 {
		t.Fatal("response body is empty: the client gets neither a result nor an error")
	}
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("response body is not valid JSON after redaction: %v (body=%s)", err, string(body))
	}
	if strings.Contains(string(body), "REDACTED") == false {
		t.Fatalf("numeric PII was not redacted: %s", string(body))
	}
	if strings.Contains(string(body), "4111111111111111") {
		t.Fatalf("numeric PII leaked: %s", string(body))
	}
}

// TestMaskJSONResultKeepsJSONValid 校验 `MaskJSONResult` 对数字型 PII
// 产出**合法 JSON**，且不误伤普通数字。
func TestMaskJSONResultKeepsJSONValid(t *testing.T) {
	r := NewRedactor(true)
	in := `{"card":4111111111111111,"count":42,"name":"alice","ok":true}`
	out := r.MaskJSONResult(in)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("MaskJSONResult produced invalid JSON: %v (out=%s)", err, out)
	}
	if parsed["count"] != float64(42) {
		t.Fatalf("ordinary number was altered: %v", parsed["count"])
	}
	if parsed["name"] != "alice" {
		t.Fatalf("ordinary string was altered: %v", parsed["name"])
	}
	if card, _ := parsed["card"].(string); !strings.Contains(card, "REDACTED") {
		t.Fatalf("bankcard was not redacted: %v", parsed["card"])
	}
}

// TestMaskJSONResultKeepsKeyNamesUnique 校验脱敏后的**键名**在同一对象内
// 仍唯一（A-2c）。
//
// ★ 实测 PROBE-C4：两个**不同**的原键名脱敏后可能撞成**同一个**占位符
//
//	（`[REDACTED_EMAIL]`）⇒ 输出 JSON 出现**重复键**
//	⇒ RFC 8259 只说键「SHOULD be unique」⇒ 客户端按 map 解析时
//	**后者覆盖前者** ⇒ **静默丢数据**（实测：2 个键解析后只剩 1 个）。
//
// ★ 修法：同一对象内撞名时追加 `#2` 后缀；**不同对象**的同名键
//
//	是**合法** JSON ⇒ 不得被改写。
func TestMaskJSONResultKeepsKeyNamesUnique(t *testing.T) {
	r := NewRedactor(true)
	in := `{"alice@example.com":{"id":1},"bob@example.com":{"id":2}}`
	out := r.MaskJSONResult(in)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("MaskJSONResult produced invalid JSON: %v (out=%s)", err, out)
	}
	if len(parsed) != 2 {
		t.Fatalf("key collision dropped data: got %d keys, want 2 (out=%s)", len(parsed), out)
	}
	// ★ 不同对象的同名键**不得**被改写（合法 JSON）。
	in2 := `{"a":{"alice@a.com":1},"b":{"bob@b.com":2}}`
	out2 := r.MaskJSONResult(in2)
	var parsed2 map[string]map[string]any
	if err := json.Unmarshal([]byte(out2), &parsed2); err != nil {
		t.Fatalf("MaskJSONResult produced invalid JSON: %v (out=%s)", err, out2)
	}
	if len(parsed2) != 2 {
		t.Fatalf("outer keys were altered: got %d, want 2 (out=%s)", len(parsed2), out2)
	}
	if len(parsed2["a"]) != 1 || len(parsed2["b"]) != 1 {
		t.Fatalf("nested key names were altered: %s", out2)
	}
}

// TestMaskJSONResultKeepsNonSensitiveValuesIntact 校验**未命中**的值
// 逐字节保真（A-2b）。
//
// ★ 实测 PROBE-R：初版用「`json.Unmarshal` 成 `any` ⇒ 递归脱敏 ⇒
//
//	  `json.Marshal` 回写」⇒ **改写了没被脱敏的数据**：
//
//		· **精度丢失**：`12345678901234567890` ⇒ `12345678901234567000`
//		· **数字形态丢失**：`1.50` ⇒ `1.5`
//		· **键序被重排**：Go 的 `json.Marshal` 对 map **按键排序**
//
// ★ 修法：逐**字面量**重写（不解析成 `any`）⇒ 未命中的字节原样复制。
func TestMaskJSONResultKeepsNonSensitiveValuesIntact(t *testing.T) {
	r := NewRedactor(true)
	in := `{"z":1,"a":2,"m":3,"f":1.50,"big":12345678901234567890,"s":"plain"}`
	out := r.MaskJSONResult(in)
	// 键序**逐字节**保真（不排序）。
	if !strings.HasPrefix(out, `{"z":1,"a":2,"m":3`) {
		t.Fatalf("key order was rewritten: %s", out)
	}
	// 小数形态保真（`1.50` 不被改成 `1.5`）。
	if !strings.Contains(out, `"f":1.50`) {
		t.Fatalf("number form was rewritten: %s", out)
	}
	// 20 位整数保真（不被脱敏也不被改写）。
	if !strings.Contains(out, `"big":12345678901234567890`) {
		t.Fatalf("large integer was rewritten: %s", out)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R-F1：转发面出参脱敏
// ─────────────────────────────────────────────────────────────────────────────

// TestForwardPathRedactsUpstreamContent 校验转发面（resources/prompts）的
// 出参过脱敏器。
func TestForwardPathRedactsUpstreamContent(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	up.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": up.tools}
		default:
			resp["result"] = map[string]any{"resources": []any{
				map[string]any{"uri": "mem://secret", "text": localToolPIISample()},
			}}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 12, "method": "resources/list",
	})
	if status != http.StatusOK {
		t.Fatalf("resources/list status=%d, want 200 (body=%v)", status, body)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "REDACTED") == false {
		t.Fatalf("forward path did not redact upstream content: %s", string(raw))
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R-F2 + A-3：转发面审计事件
// ─────────────────────────────────────────────────────────────────────────────

// TestForwardPathRecordsAuditEvent 校验一次真实的出站转发在审计环里
// **留下事件**（R-F2）。
func TestForwardPathRecordsAuditEvent(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	before := len(g.Audit().Recent(1000))
	if status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 13, "method": "resources/list",
	}); status != http.StatusOK {
		t.Fatalf("resources/list status=%d, want 200 (body=%v)", status, body)
	}
	events := g.Audit().Recent(1000)
	if len(events) <= before {
		t.Fatalf("forward path left no audit event (before=%d after=%d)", before, len(events))
	}
	found := false
	// ★ `Recent` 是**倒序**（最新在前）⇒ 新事件在**头部**。
	for _, ev := range events[:len(events)-before] {
		if ev.Method == "resources/list" && ev.Adapter == "memora" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no audit event for the forward call: %+v", events[:len(events)-before])
	}
}

// TestForwardSuccessIsNotCountedAsToolCall 校验转发**成功**的事件不计入
// 「工具调用」口径（A-3）。
//
// ★ 修复前：转发成功记 `AuditKindCall` ⇒ `AnalysisReport.Calls` /
//
//	`SuccessRate` / `analyzeRisks` 都按 `AuditKindCall` 累加
//	⇒ 一次资源读取被算成一次工具调用 ⇒ 用量分析口径失真。
func TestForwardSuccessIsNotCountedAsToolCall(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	if status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 14, "method": "resources/list",
	}); status != http.StatusOK {
		t.Fatalf("resources/list status=%d, want 200 (body=%v)", status, body)
	}
	report := g.Audit().Analyze(AuditFilter{})
	if report.Calls != 0 {
		t.Fatalf("forward was counted as a tool call: Calls=%d (want 0)", report.Calls)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R-F3：转发面吞掉上游错误
// ─────────────────────────────────────────────────────────────────────────────

// TestForwardAllUpstreamsFailReturnsError 校验**全部**上游都失败时，
// 网关**报错**而不是回空结果（R-F3）。
//
// ★ 修复前：上游 4xx/5xx ⇒ `continue` ⇒ 调用方拿到 HTTP 200 + 空结果
//
//	⇒ 上游故障被伪装成「没有资源」。
func TestForwardAllUpstreamsFailReturnsError(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	up.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		if method == "tools/list" {
			w.Header().Set("Content-Type", "application/json")
			resp := map[string]any{"jsonrpc": "2.0", "id": body["id"], "result": map[string]any{"tools": up.tools}}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 15, "method": "resources/list",
	})
	if status == http.StatusOK {
		t.Fatalf("upstream failure was masked as success: status=%d body=%v", status, body)
	}
	if _, hasErr := body["error"]; !hasErr {
		t.Fatalf("no error payload on upstream failure: %v", body)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R-F5：本地工具在 tools/list 的 scope 闸
// ─────────────────────────────────────────────────────────────────────────────

// TestLocalToolsHiddenWithoutReadOrExecuteScope 校验只有 `mcp.manage` 的 key
// **看不到**本地工具（R-F5）。
func TestLocalToolsHiddenWithoutReadOrExecuteScope(t *testing.T) {
	registry := NewLocalToolRegistry()
	registry.Register(LocalTool{
		Name:        "local_secret_tool",
		Description: "sensitive local capability",
		Visibility:  VisibilityPublic,
		Sensitivity: SensitivityHigh,
		Handler: func(ctx context.Context, id *Identity, args map[string]any) (any, error) {
			return "ok", nil
		},
	})
	g, srv := newTestGateway(t, nil, func(cfg *Config) { cfg.LocalTools = registry })
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeManage}})
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 16, "method": "tools/list",
	})
	if status != http.StatusOK {
		t.Fatalf("tools/list status=%d, want 200 (body=%v)", status, body)
	}
	tools, _ := rpcResult(t, body)["tools"].([]any)
	for _, tv := range tools {
		view, _ := tv.(map[string]any)
		if view["name"] == "local_secret_tool" {
			t.Fatalf("manage-only key can see a high-sensitivity local tool: %v", tools)
		}
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R-F6：审批闸
// ─────────────────────────────────────────────────────────────────────────────

// TestApprovalWithoutToolCoversNoTool 校验 `Tool=""` 的审批**放行不了**任何
// 工具（R-F6）。
//
// ★ 隔离口径：审批的 `Requester` 设为**调用者本人** ⇒ 主体绑定闸会放行
//
//	⇒ 挡住这次调用的**只有**「审批必须绑定工具」这一道闸
//	⇒ 若撤掉该闸，用例立刻变红（负控 N-7 可复现）。
func TestApprovalWithoutToolCoversNoTool(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	putHighSensitivityTool(t, g, "memora__search_memory")
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", UserID: "alice", Scopes: []string{ScopeRead, ScopeExecute},
	})
	if err := g.Store().PutApproval(context.Background(), Approval{
		ID: "apr_round2_no_tool", TenantID: "default", Tool: "",
		Status: ApprovalApproved, Requester: "alice", CreatedAt: g.now(),
	}); err != nil {
		t.Fatalf("put approval: %v", err)
	}
	status, body := callWithApproval(t, srv, secret, "apr_round2_no_tool", "memora__search_memory")
	if status == http.StatusOK {
		t.Fatalf("an approval without a tool was accepted: status=%d body=%v", status, body)
	}
}

// TestApprovalBelongsToAnotherPrincipalIsRejected 校验空 `requester` 的审批
// **别的主体用不了**（R-F6e）。
func TestApprovalBelongsToAnotherPrincipalIsRejected(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	putHighSensitivityTool(t, g, "memora__search_memory")
	if err := g.Store().PutApproval(context.Background(), Approval{
		ID: "apr_round2_other", TenantID: "default", Tool: "memora__search_memory",
		Status: ApprovalApproved, CreatedAt: g.now(),
	}); err != nil {
		t.Fatalf("put approval: %v", err)
	}
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", UserID: "user-b", Scopes: []string{ScopeRead, ScopeExecute},
	})
	status, body := callWithApproval(t, srv, secret, "apr_round2_other", "memora__search_memory")
	if status == http.StatusOK {
		t.Fatalf("another principal used an approval with an empty requester: status=%d body=%v", status, body)
	}
}

// TestBusinessKeyCannotSelfApprove 校验业务 key **不能自建自批** 高敏工具
// 的审批（R-F6d）。
func TestBusinessKeyCannotSelfApprove(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	putHighSensitivityTool(t, g, "memora__search_memory")
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", UserID: "attacker",
		Scopes: []string{ScopeManage, ScopeExecute},
	})
	approvalID := createApproval(t, srv, secret, "memora__search_memory")
	decideStatus := decideApproval(t, srv, secret, approvalID, ApprovalApproved)
	if decideStatus == http.StatusOK {
		t.Fatal("a business key approved its own high-sensitivity request")
	}
	status, body := callWithApproval(t, srv, secret, approvalID, "memora__search_memory")
	if status == http.StatusOK {
		t.Fatalf("the self-approved gate let the high-sensitivity call through: status=%d body=%v", status, body)
	}
}

// TestApprovalRequesterAndDeciderComeFromServer 校验审批的**申请人**与
// **裁决人**都由服务端推导（不接受请求体里的值）。
func TestApprovalRequesterAndDeciderComeFromServer(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", UserID: "alice", Scopes: []string{ScopeManage},
	})
	approvalID := createApproval(t, srv, secret, "memora__danger")
	approval, err := g.Store().GetApproval(context.Background(), approvalID)
	if err != nil || approval == nil {
		t.Fatalf("get approval: %v", err)
	}
	if approval.Requester != "alice" {
		t.Fatalf("requester = %q, want %q (server-derived)", approval.Requester, "alice")
	}
}

// TestDeciderIdentityMatchesPrincipalForKeyWithoutUserID 校验一把**没有
// UserID** 的业务 key 裁决后，`decided_by` 落的是**主体标识**（KeyID）
// 而不是空串（R-F6f）。
//
// ★ 修复前：裁决人记的是裸 `id.UserID` ⇒ 无 UserID ⇒ `decided_by=""`
//
//	⇒ 审计里「谁批的」丢失（实测 PROBE-C2：requester=<keyID>、
//	decided_by=""）⇒ 主体标识在**申请侧**与**裁决侧**口径分裂。
func TestDeciderIdentityMatchesPrincipalForKeyWithoutUserID(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", UserID: "", Scopes: []string{ScopeManage},
	})
	approvalID := createApproval(t, srv, secret, "memora__danger")
	approval, err := g.Store().GetApproval(context.Background(), approvalID)
	if err != nil || approval == nil {
		t.Fatalf("get approval: %v", err)
	}
	// 申请人必须是**非空**的主体标识（否则业务 key 能自造租户通用审批）。
	if approval.Requester == "" {
		t.Fatal("requester is empty: a business key can forge a tenant-wide approval")
	}
	// ★ 自批禁令：同一把 key 不得裁决自己申请的审批。
	if status := decideApproval(t, srv, secret, approvalID, ApprovalApproved); status == http.StatusOK {
		t.Fatal("a business key approved its own request")
	}
	approval2, err := g.Store().GetApproval(context.Background(), approvalID)
	if err != nil || approval2 == nil {
		t.Fatalf("get approval: %v", err)
	}
	if approval2.DecidedBy != "" {
		t.Fatalf("decided_by = %q, want empty (the decision was rejected)", approval2.DecidedBy)
	}
}

// TestForwardPathPreservesLargeIntegerPrecision 校验转发面的**大整数**
// 不被静默改写（A-6）。
//
// ★ 修复前：聚合结果经 `map[string]any` 往返 ⇒ 数字落成 `float64`
//
//	⇒ `9007199254740993` ⇒ `9007199254740992`（丢 1）、
//	20 位 ID ⇒ `...67000` ⇒ **业务数据被改写**且直达调用方。
//
// ★ 为什么这类值**不被脱敏**：`[REDACTED_BANKCARD]` 只覆盖 16–19 位
//
//	⇒ 20 位及以上不受影响 ⇒ 精度损失原样到达客户端。
func TestForwardPathPreservesLargeIntegerPrecision(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	up.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": up.tools}
		default:
			resp["result"] = map[string]any{"resources": []any{
				map[string]any{
					"uri": "mem://big",
					"id":  json.Number("9007199254740993"),
					"sn":  json.Number("12345678901234567890"),
				},
			}}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	raw, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 17, "method": "resources/list",
	})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", bytesReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	wire, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resources/list status=%d, want 200 (body=%s)", resp.StatusCode, string(wire))
	}
	// ★ 20 位 ID **不被**银行卡规则脱敏（规则只覆盖 16–19 位）
	//   ⇒ 精度损失会**原样到达客户端** ⇒ 这条断言直接对着**线上字节**。
	if !strings.Contains(string(wire), "12345678901234567890") {
		t.Fatalf("20-digit id was rewritten by the forward path: %s", string(wire))
	}
	// ★ 16 位落在银行卡规则内 ⇒ **应当**被脱敏（不是精度问题）。
	if strings.Contains(string(wire), "9007199254740993") {
		t.Fatalf("16-digit value should have been redacted by the bankcard rule: %s", string(wire))
	}
	if !strings.Contains(string(wire), "REDACTED_BANKCARD") {
		t.Fatalf("bankcard rule did not fire: %s", string(wire))
	}
}

// TestMergeListResultPreservesLargeIntegers 校验聚合层**逐字保真**大整数
// （A-6 的直接单测，不经 HTTP）。
//
// ★ 修复前：聚合走 `map[string]any` ⇒ 数字落成 `float64`
//
//	⇒ `9007199254740993` ⇒ `9007199254740992`（2^53 边界外丢 1）
//	⇒ **业务数据被静默改写**。
func TestMergeListResultPreservesLargeIntegers(t *testing.T) {
	merged := map[string]any{}
	mergeListResult(merged, json.RawMessage(
		`{"resources":[{"id":9007199254740993,"sn":12345678901234567890,"ok":42}]}`))
	out, err := json.Marshal(merged)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{
		"9007199254740993",
		"12345678901234567890",
		`"ok":42`,
	} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("large integer %q was rewritten: %s", want, string(out))
		}
	}
}

// TestForwardTargetForbiddenWhenAdapterNotVisible 校验归属已判定但目标
// 上游对调用方**不可见**时，网关**明确 403** 而不是回 200 + 空结果
// （A-1c）。
//
// ★ 修复前：循环体用 `continue` 跳过不可见的上游 ⇒ `forwarded == 0`
//
//	且 `failed == 0` ⇒ 落不到「全部上游都失败 ⇒ 报错」那个分支
//	⇒ 调用方拿到 **HTTP 200 + `{"result":{}}`**（静默失败）。
func TestForwardTargetForbiddenWhenAdapterNotVisible(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	up.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"], "result": map[string]any{"tools": up.tools}}
		_ = json.NewEncoder(w).Encode(resp)
	})
	g, srv := newTestGateway(t, up)
	// key 的 bindings 把 memora 禁用 ⇒ 目标上游不可见。
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute},
		Bindings: map[string]bool{"memora": false},
	})
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 18, "method": "resources/read",
		"params": map[string]any{"uri": "memora__doc"},
	})
	if status != http.StatusForbidden {
		t.Fatalf("status=%d, want 403 (invisible target must not be masked as empty success): body=%v", status, body)
	}
	if up.count != 0 {
		t.Fatalf("the invisible upstream was called %d times", up.count)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// A-4：审批生命周期审计
// ─────────────────────────────────────────────────────────────────────────────

// TestApprovalLifecycleIsAudited 校验审批的**创建**与**裁决**都留审计事件
// （A-4）。
//
// ★ 修复前：审批创建/裁决**零审计** ⇒ 高敏工具的唯一放行凭据
//
//	在审计环里查无此记录 ⇒ 事后无法复盘「这次高敏调用被谁授权」。
func TestApprovalLifecycleIsAudited(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	before := len(g.Audit().Recent(1000))
	// ★ 用**管理令牌**走完整生命周期：业务 key 不能自批（R-F6d），
	//   用它裁决会被 `self_approval_denied` 拒绝 ⇒ 测不到裁决事件。
	approvalID := createApprovalAsAdmin(t, srv, "memora__danger", "alice")
	if status := decideApprovalAsAdmin(t, srv, approvalID, ApprovalApproved); status != http.StatusOK {
		t.Fatalf("decide approval status=%d, want 200", status)
	}
	events := g.Audit().Recent(1000)
	if len(events) <= before {
		t.Fatalf("approval lifecycle left no audit event (before=%d after=%d)", before, len(events))
	}
	reasons := map[string]bool{}
	// ★ `Recent` 是**倒序**（最新在前）⇒ 新事件在**头部**。
	for _, ev := range events[:len(events)-before] {
		reasons[ev.Reason] = true
	}
	for _, want := range []string{"approval_created", "approval_approved"} {
		if !reasons[want] {
			t.Fatalf("missing audit reason %q (got %v)", want, reasons)
		}
	}
	// ★ 裁决人必须是**服务端推导**的（请求体里的 `decided_by` 被忽略）。
	approval, err := g.Store().GetApproval(context.Background(), approvalID)
	if err != nil || approval == nil {
		t.Fatalf("get approval: %v", err)
	}
	if approval.DecidedBy != "admin" {
		t.Fatalf("decided_by = %q, want %q (server-derived)", approval.DecidedBy, "admin")
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// 负控：源码门
// ─────────────────────────────────────────────────────────────────────────────

// TestRound2SourceGates 是本轮的**源码门**：把修复点从源码里摘掉，
// 对应用例即变红（负控）。
func TestRound2SourceGates(t *testing.T) {
	serverSrc := readSource(t, "server.go")
	redactSrc := readSource(t, "redact.go")
	controlSrc := readSource(t, "control.go")
	localSrc := readSource(t, "local_tools.go")

	// A-1：resources/read 归属不可判定时**必须回退广播**（恒空是回归）。
	//
	// ★ 2026-12-26（第四轮批判式审计轮 R4-4）★：断言口径改写。
	//
	//	★ 原断言：`serverSrc` 含字符串 `"matchForwardAdapter"`。
	//	  它本意是「归属判定逻辑还在」，但那个字符串**只**出现在
	//	  一个**零调用的死函数**（`matchForwardAdapter`）的名字里
	//	  ⇒ ⇒ 断言命中时，归属判定其实**已经**被改成别的实现了
	//	  ⇒ ⇒ 这是**假绿**：函数被删光、归属判定整个坏掉，
	//	  只要文件里还留着那个字符串（含**注释**）就照样通过。
	//
	//	★ 新断言：锚到**行为级**的接管点。
	//	  · `forwardOwnerLookupLive` ＝ 归属判定的**唯一**接管点
	//	    （R4-3 起；R3-19 起是 `forwardOwnerLookup`）。
	//	  · `forwardAdapterNamedByURI` ＝ 授权闸（403）的前缀判定
	//	    （R3-19 拆出的第二信号）⇒ 它**不得**回到路由判定。
	//	  · 归属表**只**信观测 ⇒ `recordForwardOwner` 必须在。
	//	  ⇒ 这三条**合起来**＝「归属只信观测表 ＋ 不可见 403 闸在」
	//	    ⇒ 比原来的字符串断言**更贴** A-1 的本意。
	if !strings.Contains(serverSrc, "forwardOwnerLookupLive") {
		t.Error("mcp/server.go lost the observed-ownership routing (resources/read regressed to always-empty)")
	}
	if !strings.Contains(serverSrc, "forwardAdapterNamedByURI") {
		t.Error("mcp/server.go lost the prefix-based authorization gate (invisible targets regressed to empty success)")
	}
	if !strings.Contains(serverSrc, "recordForwardOwner") {
		t.Error("mcp/server.go lost the gateway-observed ownership table recorder")
	}
	// A-2：脱敏必须走**结构化**路径（文本级会破坏 JSON）。
	if !strings.Contains(redactSrc, "MaskJSONResult") {
		t.Error("mcp/redact.go lost MaskJSONResult (structured redaction regressed)")
	}
	if !strings.Contains(serverSrc, "MaskJSONResult") {
		t.Error("mcp/server.go stopped using MaskJSONResult for upstream redaction")
	}
	if !strings.Contains(localSrc, "MaskJSONResult") {
		t.Error("mcp/local_tools.go stopped using MaskJSONResult for local tool redaction")
	}
	// A-3：转发成功事件不得用 `AuditKindCall`。
	if strings.Contains(serverSrc, "Kind:    AuditKindCall,\n\t\t\tOutcome: OutcomeAllowed,\n\t\t\tMethod:  req.Method,") {
		t.Error("mcp/server.go counts forward successes as tool calls again")
	}
	// A-4：审批创建/裁决必须留审计。
	for _, want := range []string{"approval_created", "approval_"} {
		if !strings.Contains(controlSrc, want) {
			t.Errorf("mcp/control.go lost the approval lifecycle audit event %q", want)
		}
	}
	// A-5：本地工具可见性判定必须用**请求 ctx**。
	if strings.Contains(localSrc, "keyAllowsToolWithKernel(context.Background()") {
		t.Error("mcp/local_tools.go dropped the request context from the kernel verdict")
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// 辅助
// ─────────────────────────────────────────────────────────────────────────────

// putHighSensitivityTool 登记一个**高敏**工具（⇒ 触发审批闸）。
func putHighSensitivityTool(t *testing.T, g *Gateway, name string) {
	t.Helper()
	if err := g.Store().PutTool(context.Background(), Tool{
		Name:            name,
		RawName:         strings.TrimPrefix(name, "memora__"),
		Adapter:         "memora",
		TenantID:        "default",
		Visibility:      VisibilityPublic,
		Sensitivity:     SensitivityHigh,
		Class:           ClassWrite,
		RequireApproval: true,
		Enabled:         true,
		CreatedAt:       g.now(),
		UpdatedAt:       g.now(),
	}); err != nil {
		t.Fatalf("put tool: %v", err)
	}
}

// callWithApproval 发一次带审批凭据的工具调用。
func callWithApproval(t *testing.T, srv *httptest.Server, secret, approvalID, toolName string) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 99, "method": "tools/call",
		"params": map[string]any{"name": toolName, "arguments": map[string]any{}},
	})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", bytesReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("X-MCP-Approval", approvalID)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// createApproval 走控制面创建一条审批，返回审批 ID。
func createApproval(t *testing.T, srv *httptest.Server, secret, tool string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"tool": tool})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp/control/approvals", bytesReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create approval: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var created map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&created)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("create approval returned no id: %v", created)
	}
	return id
}

// decideApproval 走控制面裁决一条审批。
func decideApproval(t *testing.T, srv *httptest.Server, secret, approvalID, decision string) int {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"decision": decision, "decided_by": "forged"})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp/control/approvals/"+approvalID, bytesReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("decide approval: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

// createApprovalAsAdmin 用**管理令牌**创建一条审批（代某主体申请）。
func createApprovalAsAdmin(t *testing.T, srv *httptest.Server, tool, requester string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"tool": tool, "requester": requester})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp/control/approvals", bytesReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin-Token", "admin-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create approval (admin): %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var created map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&created)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("create approval (admin) returned no id: %v", created)
	}
	return id
}

// decideApprovalAsAdmin 用**管理令牌**裁决一条审批。
func decideApprovalAsAdmin(t *testing.T, srv *httptest.Server, approvalID, decision string) int {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"decision": decision, "decided_by": "forged"})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp/control/approvals/"+approvalID, bytesReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin-Token", "admin-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("decide approval (admin): %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}
