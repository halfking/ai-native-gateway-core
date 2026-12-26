package mcp

import (
	"encoding/json"
	"net/http"
	"testing"
)

// 本文件是 2026-12-26「MCP 网关第三轮批判式审计」**收口轮**的回归钉测面。
//
// ★ 与 `critical_audit_round3_test.go` 的分工：
//
//	第三轮主文件：钉 R3-1..R3-18（审批闸 / 脱敏计量 / 审计归因 / 源码洁净）。
//	本文件（收口轮）：钉 R3-19 / R3-20 —— 两条**在第三轮主文件里
//	  定案为「已修」但实际未修全**的缺陷：
//
//	· R3-19：**`<adapter>__` 前缀兜底仍参与路由判定** ⇒ 上游仍可
//	  冒充别的适配器 ⇒ R3-14「归属只信网关观测」只修了一半
//	  （host 段信号摘掉了，前缀信号还在 ⇒ 同一个洞换个写法）。
//	· R3-20：**广播回退混入无关 URI 的内容** ⇒ 客户端读 A 的资源
//	  却拿到 B 的无关内容。
//
// ★ 方法（继承前两轮）：探针优先（先写可执行探针 ⇒ 跑出读数 ⇒ 再判定）
// ＋ 负控必实跑。

// ─────────────────────────────────────────────────────────────────────────────
// R3-19：前缀兜底仍可被上游冒充（未拉清单场景）
// ─────────────────────────────────────────────────────────────────────────────

// TestForwardOwnershipPrefixFallbackNotSpoofable 校验 `<adapter>__` 前缀
// **不再**参与路由判定（R3-19）。
//
// ★ 修复前（R3-14 只修了一半）：归属判定分两层 —— 观测表优先、
//
//	`<adapter>__` 前缀兜底 ⇒ 但前缀**同样取自上游自称的 URI**
//	⇒ 上游 A 声明 `memora2__secret` ⇒ 客户端**未先拉清单**
//	（观测表为空）⇒ 落到前缀兜底 ⇒ 网关单播给 memora2
//	⇒ 客户端拿到的是 **B 的内容**（"FROM-B-THE-OWNER"）
//	而不是**发布者 A 的内容**（"FROM-A"）
//	⇒ **R3-14 只摘掉了 host 段信号，前缀信号还在** ⇒ 同一个洞换个写法。
//
// ★ 修法：路由**只信观测表**（网关自己的观测）；前缀降级为
//
//	**授权闸**信号（判错方向是「多拒绝一次」⇒ fail-closed）。
func TestForwardOwnershipPrefixFallbackNotSpoofable(t *testing.T) {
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
				map[string]any{"uri": "memora2__secret", "text": "FROM-A"},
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
				map[string]any{"uri": "memora2__secret", "text": "FROM-B-THE-OWNER"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	g, srv := newTestGateway(t, upA)
	if err := g.Store().PutAdapter(t.Context(), Adapter{
		Name: "memora2", Endpoint: upB.url(), Enabled: true,
		TenantID: "default", CreatedAt: g.now(), UpdatedAt: g.now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	// ★ 客户端**不拉清单** ⇒ 观测表为空 ⇒ 路由只能落到广播回退。
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 30, "method": "resources/read",
		"params": map[string]any{"uri": "memora2__secret"},
	})
	if status != http.StatusOK {
		t.Fatalf("resources/read status=%d, want 200 (body=%v)", status, body)
	}
	entries, _ := rpcResult(t, body)["contents"].([]any)
	text := ""
	if len(entries) > 0 {
		if entry, ok := entries[0].(map[string]any); ok {
			text, _ = entry["text"].(string)
		}
	}
	// ★ 判据不是「内容是 A 的」（广播时两边都回，去重只留首条 ⇒
	//	首条取决于上游顺序 ⇒ 不是稳定判据）⇒ 判据是
	//	**「不能被单播到被冒充的适配器」**。
	if text == "FROM-B-THE-OWNER" {
		t.Fatalf("the URI was still unicast to the spoofed adapter (text=%q)", text)
	}
	if upB.count == 0 {
		t.Fatalf("the broadcast fallback did not reach upstream B at all (upB.count=%d)", upB.count)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R3-20：广播回退混入无关 URI 的内容
// ─────────────────────────────────────────────────────────────────────────────

// TestForwardBroadcastDropsForeignURIContent 校验广播回退时**不混入**
// 与请求 URI **无关**的条目（R3-20）。
//
// ★ 修复前：`resources/read` 归属不可判定 ⇒ 广播 ⇒ 每个上游都可能
//
//	回**自己别的资源**（它不保证自己拥有该 URI）⇒ 合并结果里
//	混进与本次请求**无关**的条目 ⇒ 客户端读 A 的资源却拿到
//	B 的无关内容（实测 PROBE-R3-20：请求 `mem://doc` ⇒ 结果里
//	混进 `other__secret` ⇒ 与 R3-14 同族，只是落在**广播面**）。
func TestForwardBroadcastDropsForeignURIContent(t *testing.T) {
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
			// ★ 上游 B 回的是**完全无关的资源**。
			resp["result"] = map[string]any{"contents": []any{
				map[string]any{"uri": "other__secret", "text": "FROM-B-UNRELATED"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	g, srv := newTestGateway(t, upA)
	if err := g.Store().PutAdapter(t.Context(), Adapter{
		Name: "zzz", Endpoint: upB.url(), Enabled: true,
		TenantID: "default", CreatedAt: g.now(), UpdatedAt: g.now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 31, "method": "resources/read",
		"params": map[string]any{"uri": "mem://doc"},
	})
	if status != http.StatusOK {
		t.Fatalf("resources/read status=%d, want 200 (body=%v)", status, body)
	}
	entries, _ := rpcResult(t, body)["contents"].([]any)
	for _, item := range entries {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if entry["text"] == "FROM-B-UNRELATED" {
			t.Fatalf("unrelated URI content leaked into the result: %v", entries)
		}
	}
}
