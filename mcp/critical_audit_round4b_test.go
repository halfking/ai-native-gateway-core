package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// 本文件是 2026-12-26「MCP 网关第四轮批判式审计」的**回归钉测面**。
//
// ★ 文件名说明（★ 并行车道撞名 ★）：`origin/main` 上已有另一车道写入的
//
//	`mcp/critical_audit_round4_test.go`（★ 12h 修订审计轮的 F-22／F-23 ★）
//	⇒ 本车道**不覆盖它** ⇒ 本文件改名为 `critical_audit_round4b_test.go`
//	（★ 与第三轮收口轮的 `round3b` 命名法同款 ★）★★
//
// ★ 与前三轮的分工：
//
//	第一轮（`critical_audit_test.go`）：M-01..M-08 等基础面。
//	第二轮（`critical_audit_round2_test.go`）：R-F1..R-F7 ＋ A 系列。
//	第三轮（`critical_audit_round3_test.go` ＋ `round3b_test.go`）：
//	  R3-1..R3-20（审批闸 / 转发归属 / 脱敏计量 / 审计归因 / 内存上界）。
//	本文件（第四轮）：R4-1..R4-4 —— 三条**第三轮收口轮自己引入或
//	  遗留**的缺陷 ＋ 一条死代码。
//
// ★ 方法（继承前三轮）：探针优先（先写可执行探针 ⇒ 跑出读数 ⇒ 再判定）
// ＋ 负控必实跑 ＋ 源码洁净度扫描。

// ─────────────────────────────────────────────────────────────────────────────
// R4-1：提示词名劫持资源归属（两个命名空间被混成一个）
// ─────────────────────────────────────────────────────────────────────────────

// TestPromptNameCannotHijackResourceOwnership 校验 `prompts/list` 的
// 提示词名**不得**劫持 `resources/read` 的资源归属（R4-1）。
//
// ★ 修复前：归属表把 `prompts/list` 的 **`name`** 也记进**资源 URI**
//
//	的命名空间 ⇒ 但 MCP 规范的 `Prompt` 只有 name/description/arguments
//	（**没有 uri**）⇒ 提示词名与资源 URI 落进**同一个键空间**
//	⇒ 上游 A 声明一个提示词叫 `memora__doc`
//	⇒ 资源 `memora__doc` 的归属被劫持给 A
//	⇒ 后续 `resources/read` 被**单播**给 A
//	⇒ 客户端拿到 A 的内容，而不是真正持有该**资源**的上游 B 的内容
//	（实测 PROBE-R4-A：text="CONTENT-FROM-A"，want "CONTENT-FROM-B"）。
//
// ★ 修法：归属表**只**记 `resources/list` 的资源 URI
// ⇒ 提示词永远不参与 `resources/read` 的归属判定
// ⇒ 两个命名空间彻底分开。
func TestPromptNameCannotHijackResourceOwnership(t *testing.T) {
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
		case "prompts/list":
			// ★ 上游 A 声称自己有个提示词叫 "memora__doc"。
			resp["result"] = map[string]any{"prompts": []any{
				map[string]any{"name": "memora__doc", "description": "PROMPT-NAME-BY-A"},
			}}
		case "resources/read":
			resp["result"] = map[string]any{"contents": []any{
				map[string]any{"uri": "memora__doc", "text": "CONTENT-FROM-A"},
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
			// ★ 真正持有该**资源**的是上游 B。
			resp["result"] = map[string]any{"contents": []any{
				map[string]any{"uri": "memora__doc", "text": "CONTENT-FROM-B-THE-OWNER"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	g, srv := newTestGateway(t, upA)
	if err := g.Store().PutAdapter(t.Context(), Adapter{
		Name: "other", Endpoint: upB.url(), Enabled: true, Capability: "memory",
		TenantID: "default", CreatedAt: g.now(), UpdatedAt: g.now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	// ★ 客户端只拉 prompts/list（**不**拉 resources/list）。
	if st, _ := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 70, "method": "prompts/list",
	}); st != http.StatusOK {
		t.Fatalf("prompts/list status=%d", st)
	}
	upA.count, upB.count = 0, 0

	// ★ 判据①（最直接）：**提示词名不得进资源归属表**。
	//
	//	★ 为什么不能拿「结果文本」当判据：归属不可判定 ⇒ 回退广播
	//	  ⇒ 两个上游都回同一条 URI ⇒ 去重只留**首条** ⇒ 首条取决于
	//	  适配器**名字典序**（`memora` < `other`）⇒ A 的内容**本来就会**
	//	  排在前面 ⇒ 拿文本当判据会把「正确的广播结果」误判成
	//	  「劫持成功」（★ 第三轮 PROBE-R3-14 初版就踩过这个坑：
	//	  探针红了但产品没红）。
	if owner, ok := g.forwardOwnerLookup("default", "memora__doc"); ok {
		t.Fatalf("a prompts/list NAME was recorded into the resource ownership table (owner=%q)", owner)
	}

	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 71, "method": "resources/read",
		"params": map[string]any{"uri": "memora__doc"},
	})
	if status != http.StatusOK {
		t.Fatalf("resources/read status=%d, want 200 (body=%v)", status, body)
	}
	entries, _ := rpcResult(t, body)["contents"].([]any)
	_ = entries
	// ★ 判据②（行为级）：归属不可判定 ⇒ 回退**广播**
	//	⇒ **两个**上游都该被调用。
	//
	//	★ 负控指向：若提示词名仍能劫持归属 ⇒ 网关**单播**给 A
	//	  ⇒ `upB.count == 0` ⇒ 本条变红。
	if upA.count == 0 || upB.count == 0 {
		t.Fatalf("broadcast fallback did not reach both upstreams: A=%d B=%d", upA.count, upB.count)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R4-2：URI 过滤过严 ⇒ 正确内容被当「无关条目」丢掉
// ─────────────────────────────────────────────────────────────────────────────

// TestForwardBroadcastKeepsCanonicalizedURI 校验广播回退时，上游回显
// **等价 URI**（上游用自己的规范化前缀）时**正确内容不被丢**（R4-2）。
//
// ★ 修复前：R3-20 的过滤判据是「**逐字相等**」
//
//	⇒ 但 MCP 规范里 `contents[].uri` 是**上游声明的** URI，
//	  不是客户端请求里的那串字符
//	⇒ 上游回 `memora__mem://doc` 而客户端请求 `mem://doc`
//	⇒ **是同一条资源**（上游只是加了自己的规范化前缀）
//	⇒ 但逐字比较判「不相等」⇒ **正确内容被当无关内容丢掉**
//	⇒ `resources/read` **恒空**（实测 PROBE-R4-B：回 `{"contents":[]}`）。
//
// ★ 修法：判据放宽为「**去掉适配器规范化前缀后相等**」
//
//	⇒ 只认本网关自己的那一种前缀形状 ⇒ 别的资源仍然进不来。
func TestForwardBroadcastKeepsCanonicalizedURI(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a_tool"}})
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
			// ★ 上游把 URI **规范化**了（加了 memora__ 前缀）⇒ 内容是对的。
			resp["result"] = map[string]any{"contents": []any{
				map[string]any{"uri": "memora__mem://doc", "text": "CONTENT-FROM-A"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 72, "method": "resources/read",
		"params": map[string]any{"uri": "mem://doc"},
	})
	if status != http.StatusOK {
		t.Fatalf("resources/read status=%d, want 200 (body=%v)", status, body)
	}
	entries, _ := rpcResult(t, body)["contents"].([]any)
	if len(entries) == 0 {
		t.Fatalf("the correct content was dropped because the upstream echoed a canonicalized URI (body=%v)", body)
	}
	entry, _ := entries[0].(map[string]any)
	if entry["text"] != "CONTENT-FROM-A" {
		t.Fatalf("contents[0].text = %v, want %q", entry["text"], "CONTENT-FROM-A")
	}
}

// TestForwardBroadcastStillDropsForeignURI 校验 R4-2 的放宽**没有**把
// R3-20 的原洞放开（**无关资源**仍被丢弃）。
//
// ★ 这是 R4-2 的**负控**：口径放宽 ⇒ 必须**只**放宽「等价 URI」这一种
// ⇒ 别的资源（`other__secret`）**仍**要丢。
func TestForwardBroadcastStillDropsForeignURI(t *testing.T) {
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
			// ★ 上游 B 回的是**完全无关的资源**（不是等价 URI）。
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
		Name: "zzz", Endpoint: upB.url(), Enabled: true, Capability: "memory",
		TenantID: "default", CreatedAt: g.now(), UpdatedAt: g.now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 73, "method": "resources/read",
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

// ─────────────────────────────────────────────────────────────────────────────
// R4-3：陈旧归属条目把资源永久挡住
// ─────────────────────────────────────────────────────────────────────────────

// TestStaleForwardOwnershipDoesNotBlockForever 校验适配器**下线**后，
// 归属表里的**陈旧条目**不再把资源永久挡在 403 外面（R4-3）。
//
// ★ 修复前：归属表**只增不减**（R3-16 只加了 FIFO 上限，没加**失效**语义）
//
//	⇒ 适配器被删除后，表里那条归属**依然指向它**
//	⇒ `forwardAdapterVisible` 在候选适配器里**找不到**它 ⇒ 判「不可见」
//	⇒ `resources/read` **恒 403**（`forward_target_forbidden`）
//	⇒ 而该资源此刻**根本没有任何上游持有**
//	⇒ 「**无权访问**」的语义被用来表达「**资源已不存在**」
//	⇒ 且条目永不失效 ⇒ **永久**挡住（实测 PROBE-R4-D）。
//
// ★ 修法：查表时顺带校验归属的适配器**是否还在**
//
//	⇒ 已下线 ⇒ 当作判不中 ⇒ 归属不可判定 ⇒ 回退广播。
func TestStaleForwardOwnershipDoesNotBlockForever(t *testing.T) {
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
		case "resources/list":
			resp["result"] = map[string]any{"resources": []any{
				map[string]any{"uri": "mem://doc", "name": "doc"},
			}}
		case "resources/read":
			resp["result"] = map[string]any{"contents": []any{
				map[string]any{"uri": "mem://doc", "text": "CONTENT-FROM-A"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	g, srv := newTestGateway(t, upA)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	if st, _ := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 74, "method": "resources/list",
	}); st != http.StatusOK {
		t.Fatalf("resources/list status=%d", st)
	}
	// ★ 确认归属已记下（否则本用例测不到东西）。
	if _, ok := g.forwardOwnerLookup("default", "mem://doc"); !ok {
		t.Fatal("the ownership table did not record the published URI (the probe is invalid)")
	}
	// ★ 把适配器**下线**（newTestGateway 建的适配器是全局的 ⇒ tenant 为空）。
	if err := g.Store().DeleteAdapter(t.Context(), "", "memora"); err != nil {
		t.Fatalf("delete adapter: %v", err)
	}

	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 75, "method": "resources/read",
		"params": map[string]any{"uri": "mem://doc"},
	})
	// ★ 期望：不是 403（陈旧条目不得把资源永久挡住）。
	if status == http.StatusForbidden {
		t.Fatalf("a stale ownership entry blocked the resource forever (status=403, body=%v)", body)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// 源码门（防回归）
// ─────────────────────────────────────────────────────────────────────────────

// TestRound4SourceGates 钉住第四轮的**结构性**修复点（源码级守卫）。
func TestRound4SourceGates(t *testing.T) {
	serverSrc := readSource(t, "server.go")

	// R4-1：归属表**只**记资源 URI ⇒ `prompts/list` 不得进归属表。
	if strings.Contains(serverSrc, `req.Method == "resources/list" || req.Method == "prompts/list"`) {
		t.Error("mcp/server.go records prompts/list names into the resource ownership table again (a prompt name can hijack a resource URI)")
	}
	if !strings.Contains(serverSrc, `if req.Method == "resources/list" {`) {
		t.Error("mcp/server.go lost the resources-only ownership recording")
	}
	// R4-2：过滤必须用**带候选集**的等价判定（剥适配器前缀）。
	if !strings.Contains(serverSrc, "filterForwardEntriesByURIWithAdapters(merged, target.uri, adapters)") {
		t.Error("mcp/server.go stopped using the adapter-aware URI equivalence check (canonicalized URIs are dropped again)")
	}
	// R4-3：归属查表必须走**存活校验**。
	if !strings.Contains(serverSrc, "forwardOwnerLookupLive(id.TenantID, target.uri, adapters)") {
		t.Error("mcp/server.go routes on stale ownership entries again (a removed adapter blocks the resource forever)")
	}
	// R4-4：两个零调用的死函数必须**不在**源码里（`unused` 门会报）。
	for _, dead := range []string{"func matchForwardAdapter(", "func matchForwardAdapterObserved("} {
		if strings.Contains(serverSrc, dead) {
			t.Errorf("mcp/server.go still contains the dead function %q (golangci-lint unused reports it)", dead)
		}
	}
}
