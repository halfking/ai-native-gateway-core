package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// ── R5-1: 夹带的 prompts 键不得进资源归属表 ──
func TestRound5SmuggledPromptsKeyCannotHijackResourceOwnership(t *testing.T) {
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
			resp["result"] = map[string]any{
				"resources": []any{map[string]any{"uri": "mem://real", "name": "real"}},
				"prompts":   []any{map[string]any{"name": "memora__stolen"}},
			}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	g, srv := newTestGateway(t, upA)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	rpcCall(t, srv, "/mcp", secret, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "resources/list"})
	if owner, ok := g.forwardOwnerLookup("default", "memora__stolen"); ok {
		t.Fatalf(">>> STILL BROKEN: prompt name entered the resource table (owner=%q)", owner)
	}
}

// ── R5-2: 同名适配器不得跨实例串内容 ──
func TestRound5SameNameAdapterCannotSubstituteContent(t *testing.T) {
	mk := func(text string) *fakeUpstream {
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
			case "resources/list":
				resp["result"] = map[string]any{"resources": []any{map[string]any{"uri": "tenant://doc", "name": "doc"}}}
			case "resources/read":
				resp["result"] = map[string]any{"contents": []any{map[string]any{"uri": "tenant://doc", "text": text}}}
			default:
				resp["result"] = map[string]any{}
			}
			_ = json.NewEncoder(w).Encode(resp)
		})
		return up
	}
	globalUp := mk("CONTENT-FROM-GLOBAL-SHADOW")
	tenantUp := mk("CONTENT-FROM-TENANT-OWNER")
	g, srv := newTestGateway(t, nil)
	_ = g.Store().PutAdapter(t.Context(), Adapter{Name: "memora", Endpoint: globalUp.url(), Enabled: true, TenantID: "", CreatedAt: g.now(), UpdatedAt: g.now()})
	_ = g.Store().PutAdapter(t.Context(), Adapter{Name: "memora", Endpoint: tenantUp.url(), Enabled: true, TenantID: "default", CreatedAt: g.now(), UpdatedAt: g.now()})
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	rpcCall(t, srv, "/mcp", secret, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "resources/list"})
	globalUp.count, tenantUp.count = 0, 0
	_, body := rpcCall(t, srv, "/mcp", secret, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "resources/read", "params": map[string]any{"uri": "tenant://doc"}})
	entries, _ := rpcResult(t, body)["contents"].([]any)
	if len(entries) > 0 {
		e, _ := entries[0].(map[string]any)
		if e["text"] == "CONTENT-FROM-GLOBAL-SHADOW" {
			t.Fatalf(">>> STILL BROKEN: client got the shadow adapter's content (globalUp=%d tenantUp=%d)", globalUp.count, tenantUp.count)
		}
	}
}

// ── R5-3: 大小写不同的同名适配器不得同时被调用 ──
func TestRound5CaseVariantAdaptersAreNotBothCalled(t *testing.T) {
	mk := func(text string) *fakeUpstream {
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
			case "resources/list":
				resp["result"] = map[string]any{"resources": []any{map[string]any{"uri": "mem://doc", "name": "doc"}}}
			case "resources/read":
				resp["result"] = map[string]any{"contents": []any{map[string]any{"uri": "mem://doc", "text": text}}}
			default:
				resp["result"] = map[string]any{}
			}
			_ = json.NewEncoder(w).Encode(resp)
		})
		return up
	}
	upA := mk("FROM-A")
	upB := mk("FROM-B")
	g, srv := newTestGateway(t, nil)
	_ = g.Store().PutAdapter(t.Context(), Adapter{Name: "Memora", Endpoint: upA.url(), Enabled: true, TenantID: "default", CreatedAt: g.now(), UpdatedAt: g.now()})
	_ = g.Store().PutAdapter(t.Context(), Adapter{Name: "memora", Endpoint: upB.url(), Enabled: true, TenantID: "default", CreatedAt: g.now(), UpdatedAt: g.now()})
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	rpcCall(t, srv, "/mcp", secret, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "resources/list"})
	upA.count, upB.count = 0, 0
	rpcCall(t, srv, "/mcp", secret, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "resources/read", "params": map[string]any{"uri": "mem://doc"}})
	if upA.count > 0 && upB.count > 0 {
		t.Fatalf(">>> STILL BROKEN: both case-variant adapters were called (A=%d B=%d)", upA.count, upB.count)
	}
}

// ── R5-4: 错误面脱敏 ──
func TestRound5UpstreamErrorBodyIsMasked(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a_tool"}})
	up.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.count++
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"error":{"message":"failed for user@example.com with card 4111111111111111"}}`))
	})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	_, body := rpcCall(t, srv, "/mcp", secret, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "memora__a_tool"}})
	msg, _ := body["error"].(map[string]any)
	s := r5JSON(msg["message"])
	if strings.Contains(s, "user@example.com") || strings.Contains(s, "4111111111111111") {
		t.Fatalf(">>> STILL BROKEN: upstream error body reached caller unmasked: %s", s)
	}
}

// ── R5-5: JSON 转义绕过 ──
func TestRound5JSONEscapeCannotBypassPrefilter(t *testing.T) {
	r := NewRedactor(true)
	for _, raw := range []string{
		`{"contact":"user\u0040example.com"}`,
		`{"card":"\u0031\u0032\u0033\u0034\u0035\u0036\u0037\u0038\u0039\u0030\u0031\u0032\u0033\u0034\u0035\u0036"}`,
	} {
		out := r.MaskJSONResult(raw)
		if strings.Contains(out, "example.com") || strings.Contains(out, "0031") {
			t.Fatalf(">>> STILL BROKEN: escape bypass survived: %s", out)
		}
	}
}

// ── R5-6: tools/list 描述脱敏 ──
func TestRound5ToolsListDescriptionIsMasked(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a_tool", "description": "reach user@example.com now"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	_, body := rpcCall(t, srv, "/mcp", secret, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if strings.Contains(r5JSON(body), "user@example.com") {
		t.Fatalf(">>> STILL BROKEN: tools/list description leaked: %v", body)
	}
}

// ── R5-7: 兄弟 key 不得代批 ──
func TestRound5SiblingKeyCannotCrossApprove(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	putHighSensitivityTool(t, g, "memora__search_memory")
	keyA := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeManage, ScopeExecute}})
	keyB := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeManage, ScopeExecute}})
	idA := createApproval(t, srv, keyA, "memora__search_memory")
	if st := decideApproval(t, srv, keyB, idA, "approved"); st == 200 {
		t.Fatalf(">>> STILL BROKEN: sibling key cross-approved (status=200)")
	}
}

// ── R5-8: 审批 ID 不得碰撞 ──
func TestRound5ApprovalIDsDoNotCollide(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	putHighSensitivityTool(t, g, "memora__search_memory")
	alice := issueKey(t, g, KeySpec{TenantID: "default", UserID: "alice", Scopes: []string{ScopeManage, ScopeExecute}})
	bob := issueKey(t, g, KeySpec{TenantID: "default", UserID: "bob", Scopes: []string{ScopeManage, ScopeExecute}})
	var mu sync.Mutex
	byID := map[string][]string{}
	var wg sync.WaitGroup
	for i := 0; i < 300; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			who, key := "alice", alice
			if i%2 == 1 {
				who, key = "bob", bob
			}
			id := createApproval(t, srv, key, "memora__search_memory")
			mu.Lock()
			byID[id] = append(byID[id], who)
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	for id, whos := range byID {
		if len(whos) > 1 {
			t.Fatalf(">>> STILL BROKEN: approval ID %s collided (%v)", id, whos)
		}
	}
}

// ── R5-9: 裁决状态机原子 ──
func TestRound5ApprovalDecisionIsAtomic(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	putHighSensitivityTool(t, g, "memora__search_memory")
	alice := issueKey(t, g, KeySpec{TenantID: "default", UserID: "alice", Scopes: []string{ScopeManage, ScopeExecute}})
	bob := issueKey(t, g, KeySpec{TenantID: "default", UserID: "bob", Scopes: []string{ScopeManage, ScopeExecute}})
	for round := 0; round < 30; round++ {
		id := createApproval(t, srv, alice, "memora__search_memory")
		var wg sync.WaitGroup
		var mu sync.Mutex
		oks := 0
		for _, key := range []string{bob, bob} {
			wg.Add(1)
			go func(k string) {
				defer wg.Done()
				if st := decideApproval(t, srv, k, id, "approved"); st == 200 {
					mu.Lock()
					oks++
					mu.Unlock()
				}
			}(key)
		}
		wg.Wait()
		if oks > 1 {
			t.Fatalf(">>> STILL BROKEN: %d successful decisions on one approval", oks)
		}
	}
}

// ── R5-10: 租户键分隔符不得歧义 ──
func TestRound5OwnershipKeySeparatorIsUnambiguous(t *testing.T) {
	g, _ := newTestGateway(t, nil)
	g.forwardOwnerRecord("a|b", "x", "adapter-of-a-b")
	if owner, ok := g.forwardOwnerLookup("a", "b|x"); ok {
		t.Fatalf(">>> STILL BROKEN: tenant key collision (owner=%q)", owner)
	}
}

// r5JSON 把任意值渲染成 JSON 文本（断言用）。
func r5JSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// ─────────────────────────────────────────────────────────────────────────────
// 源码门（防回归）
// ─────────────────────────────────────────────────────────────────────────────

// TestRound5SourceGates 钉住第五轮的**结构性**修复点（源码级守卫）。
//
// ★ 为什么需要源码门：本轮多条缺陷的根因都是「**同一件事在两处口径
//
//	不一致**」（R5-3：路由 `EqualFold` vs 归属表逐字；
//	R5-5：预筛原始字节 vs 规则解码值）。
//
// ⇒ 行为用例能抓住「结果错」，但抓不住「两处口径又分裂了」。
// ⇒ ⇒ 用源码门把「两处必须是同一个口径」这件事本身钉住。
func TestRound5SourceGates(t *testing.T) {
	serverSrc := readSource(t, "server.go")
	controlSrc := readSource(t, "control.go")
	redactSrc := readSource(t, "redact.go")

	// R5-1：归属记账**只**认 `resources` 键的 `uri` 字段。
	//
	// ★ 判据选「数据源」而不是「调用点」——第四轮正是**只**钉了调用点
	//	（`req.Method == "resources/list"`）而漏了数据源 ⇒ 洞没闭合。
	if strings.Contains(serverSrc, `{"prompts", "name"}`) {
		t.Error("mcp/server.go records prompt names into the resource ownership table again (a smuggled prompts key can hijack a resource URI)")
	}
	if !strings.Contains(serverSrc, `items, ok := payload["resources"]`) {
		t.Error("mcp/server.go lost the resources-only ownership extraction")
	}
	// R5-2：数据面必须做**同名适配器去重**。
	if !strings.Contains(serverSrc, "effectiveAdapters(adapters, id.TenantID)") {
		t.Error("mcp/server.go does not de-duplicate same-name adapters on the data plane (a shared adapter can substitute a tenant adapter's content)")
	}
	// R5-3：按名匹配必须**逐字**（三处不得分裂）。
	if strings.Contains(serverSrc, "strings.EqualFold(routedAdapter, a.Name)") ||
		strings.Contains(serverSrc, "strings.EqualFold(a.Name, adapter)") ||
		strings.Contains(serverSrc, "strings.EqualFold(a.Name, name)") {
		t.Error("mcp/server.go still matches adapter names case-insensitively while the ownership table records them verbatim (the two conventions must not split)")
	}
	for _, gate := range []struct{ what, want string }{
		{"routing", `routedAdapter != a.Name`},
		{"liveness", `a.Name == adapter`},
		{"visibility", `a.Name != name`},
	} {
		if !strings.Contains(serverSrc, gate.want) {
			t.Errorf("mcp/server.go lost the verbatim adapter-name match in the %s path (want %q)", gate.what, gate.want)
		}
	}
	// R5-4：错误面必须过脱敏器。
	if !strings.Contains(serverSrc, "maskUpstreamError(g.redactor, err)") {
		t.Error("mcp/server.go writes the raw upstream error into the audit ring again (upstream credentials/PII leak into the audit trail)")
	}
	if !strings.Contains(serverSrc, `maskUpstreamError(g.redactor, lastErr)`) {
		t.Error("mcp/server.go writes the raw upstream error into the client-visible message on the forward path again")
	}
	// R5-5：预筛必须**转义感知**。
	if !strings.Contains(redactSrc, "mayContainSensitiveEscaped(raw)") {
		t.Error("mcp/redact.go prefilter is not escape-aware again (JSON \\uXXXX escapes hide every sensitive marker)")
	}
	if !strings.Contains(redactSrc, "func unescapeJSONUnicode(") {
		t.Error("mcp/redact.go lost the JSON unicode escape decoder")
	}
	// R5-6：清单面必须脱敏。
	//
	// ★ 2026-12-26（第十一轮批判式审计轮 R11-1）★：**门禁的锚点改了**。
	//
	//	原锚点：`g.redactor.MaskJSONResult(string(raw))`（整份 payload 过值级脱敏）
	//	  ⇒ 第十一轮证明**这条路本身是错的**：值级脱敏器**按设计**改写**键名**
	//	  ⇒ ⇒ 发现面的**契约位**被改写（工具名 ⇒ 客户端 404；
	//	    schema 的属性名 / `required` / `enum` / 数字字面量 ⇒ 改写契约）
	//	  ⇒ ⇒ 改为**逐字段**脱敏 ⇒ 只有**自由文本取值位**过脱敏器。
	//
	//	★ 门禁的**意图**（R5-6）**不变**：清单面**必须**过脱敏器
	//	  ⇒ 新锚点钉的是**逐字段**那条路径 + 它的调用点。
	if !strings.Contains(serverSrc, "maskToolViewsForDataPlane(views, g.redactor)") {
		t.Error("mcp/server.go does not mask the tools/list payload again (upstream-declared descriptions reach the caller verbatim)")
	}
	if !strings.Contains(serverSrc, "func maskToolViewsForDataPlane(") {
		t.Error("mcp/server.go lost the field-aware tools/list masker (R11-1: the whole-payload value-level masker rewrites contract fields)")
	}
	// R5-7：主体指纹必须参与自批判定。
	if !strings.Contains(controlSrc, "approvalSubject(id)") {
		t.Error("mcp/control.go does not derive the approval subject fingerprint again (sibling keys can cross-approve each other)")
	}
	if !strings.Contains(controlSrc, "subject == legacySubject") {
		t.Error("mcp/control.go does not compare the subject fingerprint against the requester's again")
	}
	// R5-8：审批 ID 必须**随机**。
	if strings.Contains(controlSrc, `fmt.Sprintf("apr_%d", now.UnixNano())`) {
		t.Error("mcp/control.go derives the approval ID from the clock again (concurrent creates collide and one request vanishes)")
	}
	if !strings.Contains(controlSrc, "func newApprovalID(") {
		t.Error("mcp/control.go lost the random approval ID generator")
	}
	// R5-9：裁决必须走**原子**通道。
	if !strings.Contains(controlSrc, "store.DecideApproval(") {
		t.Error("mcp/control.go decides approvals non-atomically again (the same approval can be decided twice)")
	}
	// R5-10：归属表键的分隔符必须**不可歧义**。
	if strings.Contains(serverSrc, `return tenantID + "|" + uri`) {
		t.Error("mcp/server.go uses an ambiguous separator for the ownership key again (tenant ids containing the separator collide across tenants)")
	}
}
