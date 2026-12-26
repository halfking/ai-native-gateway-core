package mcp

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

// ★ 2026-12-26（第七轮批判式审计轮 R7-1 / R7-2）★：
// 控制面 legacy PUT 路径必须遵守「**局部更新**」契约。
//
// 根因：legacy 的 `PUT /mcp/control/tools/{name}` 与
// `PUT /mcp/control/adapters/{name}` 用**值类型**解码请求体
// ⇒ 未出现的字段 = Go 零值 = 覆盖为空。
//
// 契约依据：
// · `docs/mcp-gateway/04-operations.md`：「在路径后追加 `/{id}` 可 PUT
//   **局部更新**（200）」。
// · 仓内已有正确实现 `managedInput`（指针字段 ⇒ nil = 不改）。
//
// 后果（R7-1）：高敏工具经一次「只改 description」的 PUT 后
// ⇒ `require_approval` / `sensitivity` 被清空 ⇒ **审批闸被击穿**。
// 后果（R7-2）：适配器经同一次 PUT 后 ⇒ `endpoint` / `auth_mode` 被清空
// ⇒ 调用 502、凭据头不再发出。

// ── R7-1：工具 PUT 不得静默清空治理字段 ──
func TestRound7ToolPutIsPartialUpdate(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "danger", "description": "d"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	status, body, _ := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/tools",
		`{"name":"memora__danger","adapter":"memora","sensitivity":"high",`+
			`"require_approval":true,"allowed_params":["safe"],"enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("register high-sensitivity tool status=%d body=%v", status, body)
	}

	// 审批闸此刻必须生效。
	status, body = rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "memora__danger", "arguments": map[string]any{}},
	})
	if status != http.StatusForbidden {
		t.Fatalf("high-sensitivity call must require approval, got status=%d body=%v", status, body)
	}

	// ★ 只改 description 的局部更新。
	status, body, _ = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/tools/memora__danger",
		`{"description":"just a doc tweak"}`)
	if status != http.StatusOK {
		t.Fatalf("put status=%d body=%v", status, body)
	}

	// 未提及的治理字段必须**原样保留**。
	tool, err := g.store.GetTool(context.Background(), "default", "memora__danger")
	if err != nil || tool == nil {
		t.Fatalf("get tool: %v", err)
	}
	if tool.Sensitivity != SensitivityHigh {
		t.Fatalf("sensitivity was silently dropped: got %q want %q", tool.Sensitivity, SensitivityHigh)
	}
	if !tool.RequireApproval {
		t.Fatal("require_approval was silently dropped")
	}
	if len(tool.AllowedParams) != 1 || tool.AllowedParams[0] != "safe" {
		t.Fatalf("allowed_params was silently dropped: %v", tool.AllowedParams)
	}
	if !tool.Enabled {
		t.Fatal("enabled was silently dropped")
	}

	// ★ 审批闸必须**仍然生效**（这就是 R7-1 的负控）。
	status, body = rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "memora__danger", "arguments": map[string]any{}},
	})
	if status != http.StatusForbidden {
		t.Fatalf("approval gate was defeated by a partial PUT: status=%d body=%v", status, body)
	}
}

// ── R7-1b：工具 PUT 仍要校验枚举（与 POST 同口径）──
func TestRound7ToolPutValidatesEnums(t *testing.T) {
	_, srv := newTestGateway(t, nil)
	status, _, _ := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/tools",
		`{"name":"r7tool","adapter":"memora","sensitivity":"high","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create status=%d", status)
	}
	for _, body := range []string{
		`{"sensitivity":"nuclear"}`,
		`{"visibility":"weird"}`,
		`{"class":"turbo"}`,
	} {
		status, _, raw := adminReq(t, srv.URL, http.MethodPut, "/mcp/control/tools/r7tool", body)
		if status != http.StatusBadRequest {
			t.Fatalf("put %s status=%d, want 400 (raw=%s)", body, status, raw)
		}
	}
}

// ── R7-1c：显式置 false 仍要生效（*bool 语义）──
//
// ★ 关键：局部更新**不得**把「显式 false」当成「没传」⇒
//
//	否则运维无法只关掉一个工具（工具会永久停在旧状态）。
func TestRound7ToolPutExplicitFalseApplies(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	status, _, _ := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/tools",
		`{"name":"r7tool","adapter":"memora","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create status=%d", status)
	}
	status, _, raw := adminReq(t, srv.URL, http.MethodPut, "/mcp/control/tools/r7tool",
		`{"enabled":false}`)
	if status != http.StatusOK {
		t.Fatalf("put status=%d raw=%s", status, raw)
	}
	tool, err := g.store.GetTool(context.Background(), "default", "r7tool")
	if err != nil || tool == nil {
		t.Fatalf("get tool: %v", err)
	}
	if tool.Enabled {
		t.Fatal("explicit enabled=false was treated as 'not provided'")
	}
}

// ── R7-2：适配器 PUT 不得静默清空路由与鉴权字段 ──
func TestRound7AdapterPutIsPartialUpdate(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a", "description": "d"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	status, body, _ := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"r7ad","endpoint":"`+up.url()+`","auth_mode":"bearer",`+
			`"capability":"memory","visibility":"public","sensitivity":"read","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d body=%v", status, body)
	}
	// 补上静态凭据（AuthSecret 是 json:"-" ⇒ 请求体传不进来）。
	if err := g.store.PutAdapter(context.Background(), Adapter{
		Name: "r7ad", TenantID: "default", Endpoint: up.url(),
		AuthMode: AuthModeBearer, AuthSecret: "static-token-value",
		Capability: "memory", Visibility: VisibilityPublic, Enabled: true,
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}

	status, body, _ = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/adapters/r7ad",
		`{"description":"doc tweak"}`)
	if status != http.StatusOK {
		t.Fatalf("put status=%d body=%v", status, body)
	}

	adapter, err := g.store.GetAdapter(context.Background(), "default", "r7ad")
	if err != nil || adapter == nil {
		t.Fatalf("get adapter: %v", err)
	}
	if adapter.Endpoint != up.url() {
		t.Fatalf("endpoint was silently dropped: got %q want %q", adapter.Endpoint, up.url())
	}
	if adapter.AuthMode != AuthModeBearer {
		t.Fatalf("auth_mode was silently dropped: got %q want %q", adapter.AuthMode, AuthModeBearer)
	}
	if adapter.AuthSecret == "" {
		t.Fatal("auth secret was silently dropped")
	}
	if adapter.Capability != "memory" {
		t.Fatalf("capability was silently dropped: got %q", adapter.Capability)
	}

	// ★ 调用必须仍然成功 ⇒ 路由目标没被清空。
	status, body = rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "r7ad__a", "arguments": map[string]any{}},
	})
	if status != http.StatusOK {
		t.Fatalf("call after partial PUT status=%d body=%v", status, body)
	}
	// ★ 出站凭据头必须仍然发出（auth_mode 未丢 ⇒ switch 仍命中）。
	if got := up.lastRequest.Get("Authorization"); got == "" {
		t.Fatal("upstream credential header was dropped by a partial PUT")
	}
}

// ── R7-3：控制面写路径必须有请求体上限 ──
//
// ★ 数据面（`mcp/server.go`）用 `MaxBodyBytes`（默认 1 MiB）显式拒绝超限
//
//	（413 + -32004），受管资源写入面（`mcp/managed_control.go`）用
//	`http.MaxBytesReader(…, 64<<10)` ⇒ 但 legacy 控制面 9 处
//	`json.NewDecoder(r.Body)` **没有任何上限**。
//
// 实测（PROBE-R7-G，修复前）：POST 8 MiB 的 `description` ⇒ 201
// ⇒ 整份 8.3 MB 落进注册面 ⇒ 后续 GET 把整份回吐。
func TestRound7ControlPlaneRejectsOversizedBody(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	big := strings.Repeat("A", 8<<20)
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/mcp/control/tools", `{"name":"r7big","adapter":"memora","description":"` + big + `"}`},
		{http.MethodPost, "/mcp/control/adapters", `{"name":"r7big","endpoint":"https://x.example.com","description":"` + big + `"}`},
	} {
		req, err := http.NewRequest(tc.method, srv.URL+tc.path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		req.Header.Set("X-Admin-Token", "admin-token")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do: %v", err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s %s status=%d, want 413 (body=%s)", tc.method, tc.path, resp.StatusCode, raw)
		}
	}
	// ★ 超限的请求体**不得**落库。
	tool, err := g.store.GetTool(context.Background(), "default", "r7big")
	if err != nil {
		t.Fatalf("get tool: %v", err)
	}
	if tool != nil {
		t.Fatal("oversized body was persisted")
	}
}

// ── R7-9：notification（无 id）不得回响应，且不得污染调用分析口径 ──
//
// JSON-RPC 2.0 §4.1：「the Server MUST NOT reply to a Notification」。
// 修复前：带 id 与不带 id 得到**同样的 200 + 响应体**；且
// `notifications/initialized`（MCP 握手的标准最后一步）被记成
// `kind=call outcome=denied` ⇒ `AnalysisReport.SuccessRate`（只按
// `AuditKindCall` 累加）被协议噪声腰斩（1 → 0.5）。
func TestRound7NotificationDoesNotReply(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a", "description": "d"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	// 一次正常工具调用（建立分析基线）。
	status, _ := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "memora__a", "arguments": map[string]any{}},
	})
	if status != http.StatusOK {
		t.Fatalf("tools/call status=%d", status)
	}
	before := g.audit.UsageAnalysis(AuditFilter{TenantID: "default"})
	if before.Calls != 1 || before.SuccessRate != 1 {
		t.Fatalf("baseline analysis calls=%d success_rate=%v", before.Calls, before.SuccessRate)
	}

	// notification（无 `id`）。
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp",
		stringsReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if len(strings.TrimSpace(string(raw))) != 0 {
		t.Fatalf("notification must not be answered, got body=%q", raw)
	}

	// ★ 调用分析口径**不得**被 notification 污染。
	after := g.audit.UsageAnalysis(AuditFilter{TenantID: "default"})
	if after.Calls != before.Calls || after.SuccessRate != before.SuccessRate {
		t.Fatalf("notification polluted the call analysis: calls %d→%d success_rate %v→%v",
			before.Calls, after.Calls, before.SuccessRate, after.SuccessRate)
	}
}

// ── R7-10：resources/read 缺 uri ⇒ -32602，不得降级成广播 ──
//
// 修复前：缺 uri / params 非对象 / uri 空串 ⇒ 一律降级成广播
// ⇒ 合并层不做 URI 过滤 ⇒ 客户端读 `mem://doc` 却拿到
// `mem://secret-A` ＋ `other://secret-B` 两份不相关的内容。
// 这与 R3-20 是**同一个洞**（当时只堵了「URI 非空但归属不可判定」）。
func TestRound7ResourcesReadRequiresURI(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a", "description": "d"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	for _, payload := range []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "resources/read"},
		{"jsonrpc": "2.0", "id": 2, "method": "resources/read", "params": map[string]any{}},
		{"jsonrpc": "2.0", "id": 3, "method": "resources/read", "params": map[string]any{"uri": ""}},
		{"jsonrpc": "2.0", "id": 4, "method": "resources/read", "params": "not-an-object"},
	} {
		status, body := rpcCall(t, srv, "/mcp", secret, payload)
		if status != http.StatusOK {
			t.Fatalf("resources/read status=%d body=%v", status, body)
		}
		errObj, ok := body["error"].(map[string]any)
		if !ok {
			t.Fatalf("expected an error for %v, got body=%v", payload, body)
		}
		if code, _ := errObj["code"].(float64); int(code) != CodeInvalidParams {
			t.Fatalf("expected -32602 for %v, got body=%v", payload, body)
		}
	}
}

// ── R7-11：方法名指标不得用未校验的客户端头做 label ──
//
// 修复前：`requestsByMethod` 用 `Mcp-Method` **请求头**当 label，且计数
// 发生在**鉴权之前** ⇒ 未认证请求即可无界撑爆 Prometheus 基数；
// 同时真实客户端（方法名在 body 里）反而统计不到 ⇒ 该指标恒为 0。
func TestRound7MethodMetricIgnoresUnauthenticatedHeader(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	_ = g
	// ★ 2026-12-26（★ 第八轮复核修正 ★）★：**判据必须钉在「攻击者控制的
	//	头值**不得**成为 label 取值」**这件事上**，而不是钉在「序列数没变」
	//	这一件**碰巧也成立**的事上。
	//
	//	★ 上一轮把它改成「数**时间序列数**（`len(mf.GetMetric())`）」⇒
	//	  看似修好了「数错层」的问题 ⇒ **但仍然是假绿** ★
	//	  ⇒ 实测负控 NC-G2（★ 第八轮 ★）：把实现退回「用 `Mcp-Method` 头」
	//	  ⇒ **用例仍然绿** ★
	//	  ⇒ 根因＝**未认证请求在鉴权处就 return，根本走不到指标自增**
	//	  ⇒ ⇒ 无论实现用头还是用 body，**未认证请求都不会产生任何序列**
	//	  ⇒ ⇒ 「序列数不变」这条断言**恒成立** ⇒ ⇒ 它**测不出**任何东西。
	//
	//	★ 修法（★ 分两半 ★）：
	//	① **已认证**请求携带攻击者控制的头值 ⇒ 走得到指标自增
	//	  ⇒ 此时「头值**不得**出现在 label 取值里」才是**能被测出来**的断言 ★
	//	② **未认证**请求不产生任何 label 取值（鉴权在自增之前）
	//	  ⇒ 这条**另立**一条用例钉（不与①混在一起 ⇒ 免得一条断言
	//	  同时被两个原因满足 ⇒ 又变成假绿）。
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	for i := 0; i < 3; i++ {
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp",
			stringsReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Mcp-Method", "attacker-method-"+strconv.Itoa(i))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do: %v", err)
		}
		_ = resp.Body.Close()
	}
	// ★ 攻击者控制的 header 值**绝不能**成为 label 取值 ★
	// （★ 这一条现在**真的**能被测出来：请求已认证 ⇒ 走得到自增 ★）
	labels := prometheusMetricLabelValues(t, "mcp_gateway_requests_by_method", "method")
	for v := range labels {
		if strings.HasPrefix(v, "attacker-method-") {
			t.Fatalf("★ 攻击者控制的 Mcp-Method 头值 %q 成了 label 取值 ⇒ 基数可被无界撑爆 ★", v)
		}
	}
	// ★ 反向对照：body 里的真实方法名**必须**出现在 label 取值里 ★
	// （★ 修复前该指标恒为 0 —— 这正是 R7-11 的第二个半边 ★）
	if !labels["ping"] {
		t.Fatalf("★ body 里的方法名 %q 没进 label 取值 ⇒ 该指标对真实流量恒为 0 ★（label 取值=%v）", "ping", labels)
	}
}

// ── R7-11（★ 第八轮拆出 ★）：未认证请求不得产生任何方法名 label 取值 ──
//
// ★ 为什么**必须另立一条**：上一版把「未认证不产生序列」与「攻击者头值
// 不得成为 label」**混在同一条断言**里 ⇒ 而未认证请求**根本走不到自增**
// ⇒ ⇒ 两条断言**同时**被「走不到自增」这一个原因满足 ⇒ ⇒ **假绿** ★
// ⇒ ⇒ 拆开之后：本条**只**测「未认证不产生序列」，R7-11 那条**只**测
// 「攻击者头值不进 label」⇒ ⇒ 两条各有**各自**能失败的路径。
func TestRound7UnauthenticatedRequestCreatesNoMethodLabel(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	_ = g
	before := prometheusMetricSeriesCount(t, "mcp_gateway_requests_by_method")
	for i := 0; i < 3; i++ {
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp",
			stringsReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Mcp-Method", "attacker-method-"+strconv.Itoa(i))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do: %v", err)
		}
		_ = resp.Body.Close()
	}
	after := prometheusMetricSeriesCount(t, "mcp_gateway_requests_by_method")
	if after != before {
		t.Fatalf("★ 未认证请求产生了 %d 条新的方法名序列 ⇒ 基数可被无界撑爆 ★", after-before)
	}
}

// prometheusMetricSeriesCount 数某指标当前的 label 序列数。
func prometheusMetricSeriesCount(t *testing.T, name string) int {
	t.Helper()
	mfs, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	n := 0
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for range mf.GetMetric() {
			// ★ 数**时间序列数**（★ 而非 label 维度数 ★）★
			n++
		}
	}
	return n
}

// prometheusMetricLabelValues 取某指标某 label 维度的**全部取值**。
func prometheusMetricLabelValues(t *testing.T, name, label string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	mfs, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, lp := range m.GetLabel() {
				if lp.GetName() == label {
					out[lp.GetValue()] = true
				}
			}
		}
	}
	return out
}
