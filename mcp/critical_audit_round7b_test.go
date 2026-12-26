package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ★ 2026-12-26（第七轮批判式审计轮 R7-4 .. R7-8）★：
//
//	`mcp/critical_audit_round7_test.go` 覆盖了 R7-1..R7-3（控制面局部更新与
//	请求体上限）⇒ 但**数据面/上游面**的四条修复（R7-4..R7-8）**当时没有**
//	任何行为级回归 ⇒ ⇒ 「已修」但**没有钉住** ⇒ 后人改回去时无人报警。
//
//	本文件补齐这四条的行为级用例（每条都带**负控方向**：改坏必须变红）。

// ── R7-4：SSE 形态下「结果 + 尾随通知」不得丢掉结果 ──
//
// 修复前：`extractSSEData` 取**最后一个** `data:` 段 ⇒ 尾随的 notification
// 把合法结果顶掉 ⇒ `jsonrpcResponse.Result == nil` ⇒ 客户端拿到
// `result: null` 且**不触发任何错误分支**（HTTP 200 + 成功）。
func TestRound7SSEKeepsResultBeforeTrailingNotification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		// 结果在前。
		_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":7,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"REAL-RESULT\"}]}}\n\n"))
		// 尾随的 notification 在后（MCP 允许响应后跟通知）。
		_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{\"level\":\"info\"}}\n\n"))
	}))
	defer srv.Close()

	adapter := Adapter{Name: "sse", Endpoint: srv.URL, Enabled: true, Sensitivity: SensitivityRead}
	client := NewUpstreamClient(5 * time.Second)
	res, err := client.Call(t.Context(), CallContext{
		Adapter: adapter, Method: "tools/call",
		Params: []byte(`{}`), Timeout: 3 * time.Second, RequestID: []byte(`7`),
	})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if res == nil || len(res.Result) == 0 {
		t.Fatal("SSE result was dropped")
	}
	if !strings.Contains(string(res.Result), "REAL-RESULT") {
		t.Fatalf("SSE result wrong: %s", string(res.Result))
	}
	// ★ 负控方向：不得把 notification 当结果。
	if strings.Contains(string(res.Result), "notifications/message") {
		t.Fatalf("notification was taken as the result: %s", string(res.Result))
	}
}

// ── R7-5a：非 SSE 形态下，响应 id 不匹配必须被拒 ──
//
// 修复前：出站请求带了 id，响应侧**从不校验** ⇒ 上游回别人的载荷时
// 网关照样把它当自己的结果返回。
func TestRound7RejectsMismatchedResponseID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"TOTALLY-DIFFERENT","result":{"content":[{"type":"text","text":"FOREIGN-PAYLOAD"}]}}`))
	}))
	defer srv.Close()

	adapter := Adapter{Name: "bad", Endpoint: srv.URL, Enabled: true, Sensitivity: SensitivityRead}
	client := NewUpstreamClient(5 * time.Second)
	res, err := client.Call(t.Context(), CallContext{
		Adapter: adapter, Method: "tools/call",
		Params: []byte(`{}`), Timeout: 3 * time.Second, RequestID: []byte(`99`),
	})
	if err == nil {
		t.Fatalf("mismatched response id was accepted: res=%v", res)
	}
	if res != nil {
		t.Fatalf("mismatched response produced a result: %s", string(res.Result))
	}
	// ★ 负控方向：别人的载荷不得出现在结果里。
	if strings.Contains(fmt.Sprint(res), "FOREIGN-PAYLOAD") {
		t.Fatal("foreign payload leaked into the result")
	}
}

// ── R7-5b：id 匹配时必须正常放行（正向对照，防止「一律拒绝」）──
func TestRound7AcceptsMatchingResponseID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":99,"result":{"content":[{"type":"text","text":"OK"}]}}`))
	}))
	defer srv.Close()

	adapter := Adapter{Name: "ok", Endpoint: srv.URL, Enabled: true, Sensitivity: SensitivityRead}
	client := NewUpstreamClient(5 * time.Second)
	res, err := client.Call(t.Context(), CallContext{
		Adapter: adapter, Method: "tools/call",
		Params: []byte(`{}`), Timeout: 3 * time.Second, RequestID: []byte(`99`),
	})
	if err != nil {
		t.Fatalf("matching response id was rejected: %v", err)
	}
	if res == nil || !strings.Contains(string(res.Result), "OK") {
		t.Fatalf("result wrong: %v", res)
	}
}

// ── R7-6：4xx（Fatal）不得被重试 ──
//
// 修复前：`do()` 对所有 4xx 置 `Fatal: true`，但**重试闸看不到这个标记**
// ⇒ 上游被打两遍 ⇒ 401/403（上游的鉴权判定）尤其危险。
func TestRound7DoesNotRetryFatal4xx(t *testing.T) {
	for _, code := range []int{400, 401, 403, 404} {
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{"error":"nope"}`))
		}))
		adapter := Adapter{Name: "fatal", Endpoint: srv.URL, Enabled: true, Sensitivity: SensitivityRead}
		client := NewUpstreamClient(5 * time.Second)
		_, err := client.Call(t.Context(), CallContext{
			Adapter: adapter, Method: "tools/call",
			Params: []byte(`{}`), Timeout: 3 * time.Second, Retries: 3, RequestID: []byte(`1`),
		})
		if err == nil {
			t.Fatalf("http %d: expected error", code)
		}
		if got := hits.Load(); got != 1 {
			t.Fatalf("http %d: upstream hit %d times, want exactly 1 (4xx must not be retried)", code, got)
		}
		srv.Close()
	}
}

// ── R7-7：超时不得被重试（超时预算不得翻倍）──
//
// 修复前：`do()` 在**派生 ctx** 上设超时 ⇒ 派生 ctx 到期但**父 ctx 未到期**
// ⇒ 重试闸看不到 ⇒ 再试一次 ⇒ 实测 100ms 预算花掉 203ms。
func TestRound7DoesNotRetryAfterTimeout(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(400 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	defer srv.Close()

	adapter := Adapter{Name: "slow", Endpoint: srv.URL, Enabled: true, Sensitivity: SensitivityRead}
	client := NewUpstreamClient(5 * time.Second)
	start := time.Now()
	_, err := client.Call(t.Context(), CallContext{
		Adapter: adapter, Method: "tools/call",
		Params: []byte(`{}`), Timeout: 100 * time.Millisecond, Retries: 3, RequestID: []byte(`1`),
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("upstream hit %d times, want exactly 1 (timeout must not be retried)", got)
	}
	// ★ 超时预算不得翻倍（修复前 ≈203ms ⇒ 这里给足余量但仍能抓住翻倍）。
	if elapsed > 250*time.Millisecond {
		t.Fatalf("timeout budget was amplified: elapsed=%v (budget=100ms)", elapsed)
	}
}

// ── R7-6b：5xx 与网络层错误**仍可重试**（既有语义不变，负控方向）──
func TestRound7StillRetries5xx(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"RECOVERED"}]}}`))
	}))
	defer srv.Close()

	adapter := Adapter{Name: "flaky", Endpoint: srv.URL, Enabled: true, Sensitivity: SensitivityRead}
	client := NewUpstreamClient(5 * time.Second)
	res, err := client.Call(t.Context(), CallContext{
		Adapter: adapter, Method: "tools/call",
		Params: []byte(`{}`), Timeout: 3 * time.Second, Retries: 2, RequestID: []byte(`1`),
	})
	if err != nil {
		t.Fatalf("5xx must remain retryable: %v", err)
	}
	if res == nil || !strings.Contains(string(res.Result), "RECOVERED") {
		t.Fatalf("retry did not recover: %v", res)
	}
}

// ── R7-8：入参方向的大整数不得被改写 ──
//
// 修复前：`decodeArgs` 用裸 `json.Unmarshal` ⇒ 数字落进 `float64`
// ⇒ `9007199254740993`（2^53+1）⇒ `9007199254740992`
// ⇒ `12345678901234567890`（20 位 ID）⇒ `12345678901234567000`
// ⇒ 且 20 位 ID **不被银行卡规则脱敏** ⇒ 改写后的数字原样到达上游。
func TestRound7PreservesLargeIntegersInArguments(t *testing.T) {
	raw := []byte(`{"order_id":12345678901234567890,"counter":9007199254740993,"small":42}`)
	args, err := decodeArgs(raw)
	if err != nil {
		t.Fatalf("decodeArgs: %v", err)
	}
	got, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{
		`"order_id":12345678901234567890`,
		`"counter":9007199254740993`,
		`"small":42`,
	} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("large integer was rewritten: got %s want it to contain %s", string(got), want)
		}
	}
	// ★ 负控方向：改写后的形态不得出现。
	for _, bad := range []string{
		`12345678901234567000`,
		`9007199254740992"`,
	} {
		if strings.Contains(string(got), bad) {
			t.Fatalf("float64 rewrite leaked into the payload: %s", string(got))
		}
	}
}

// ── R7-8b：协议元数据注入不得改写 params 里的数字 ──
//
// `injectProtocolMeta` 会把 params 解码 → 加 `_meta` → 再编码 ⇒
// 若用裸 `json.Unmarshal`，这一步会把**原始**的大整数改写掉。
func TestRound7ProtocolMetaInjectionPreservesLargeIntegers(t *testing.T) {
	raw := json.RawMessage(`{"order_id":12345678901234567890,"counter":9007199254740993}`)
	out := injectProtocolMeta(raw, ProtocolVersion)
	s := string(out)
	for _, want := range []string{
		`"order_id":12345678901234567890`,
		`"counter":9007199254740993`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("protocol meta injection rewrote the integer: got %s want it to contain %s", s, want)
		}
	}
	// `_meta` 必须仍然注入成功（不能因为保真而放弃注入）。
	if !strings.Contains(s, "io.modelcontextprotocol/protocolVersion") {
		t.Fatalf("protocol meta was not injected: %s", s)
	}
}

// ── R7-8c：端到端 —— 上游收到的 arguments 必须逐字节保真 ──
func TestRound7UpstreamReceivesExactLargeInteger(t *testing.T) {
	var got atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		// ★ 断言侧也必须用 `UseNumber` ⇒ 否则**测试自己**先把数字解成
		//   float64 ⇒ 断言永远不成立（负控自伤 ⇒ 用例测不到东西）。
		raw, _ := io.ReadAll(r.Body)
		_ = decodeJSONUseNumber(raw, &body)
		params, _ := body["params"].(map[string]any)
		args, _ := params["arguments"].(map[string]any)
		if v, ok := args["order_id"]; ok {
			got.Store(v)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"ok"}]}}`))
	}))
	defer srv.Close()

	adapter := Adapter{Name: "big", Endpoint: srv.URL, Enabled: true, Sensitivity: SensitivityRead}
	client := NewUpstreamClient(5 * time.Second)
	params, _ := json.Marshal(map[string]any{
		"name":      "t",
		"arguments": map[string]any{"order_id": json.Number("12345678901234567890")},
	})
	if _, err := client.Call(context.Background(), CallContext{
		Adapter: adapter, Method: "tools/call",
		Params: params, Timeout: 3 * time.Second, RequestID: []byte(`1`),
	}); err != nil {
		t.Fatalf("call: %v", err)
	}
	v, ok := got.Load().(json.Number)
	if !ok {
		t.Fatalf("upstream did not receive order_id at all (got %#v)", got.Load())
	}
	if v.String() != "12345678901234567890" {
		t.Fatalf("upstream received a rewritten integer: %q", v.String())
	}
}

// ── R7-12：适配器 PUT 必须能改**全部可写字段**（不只 patch 结构体里那几个）──
//
// 根因：R7-2 的 `adapterPatch` **漏掉了 `Adapter` 的一部分字段**
// ⇒ 那部分字段**永远改不了**（请求体里带了也被**静默丢弃**）
// ⇒ ⇒ R7-2 修好了「未提及的字段被清空」，却引入了「**带了的字段也改不了**」
// ⇒ ⇒ 两者的**交集**才是正确行为。
//
// 实测 PROBE-R7-R（修复前）：PUT `{"allowed_users":["bob"],"timeout_ms":1234,…}`
// ⇒ 200 ⇒ 但库里 `allowed_users=[alice]`、`timeout_ms=0` ⇒ 静默丢弃。
func TestRound7AdapterPutCanChangeEveryWritableField(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	if err := g.store.PutAdapter(context.Background(), Adapter{
		Name: "r7acl", TenantID: "default", Endpoint: "https://x.example.com",
		AuthMode: AuthModeBearer, AllowedUsers: []string{"alice"},
		DeniedUsers: []string{"mallory"}, Visibility: VisibilityPublic,
		Sensitivity: SensitivityRead, Enabled: true,
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}

	status, body, raw := adminReq(t, srv.URL, http.MethodPut, "/mcp/control/adapters/r7acl",
		`{"allowed_users":["bob"],"allowed_orgs":["o1"],"allowed_tenants":["t1"],`+
			`"denied_users":["eve"],"denied_orgs":["o2"],"denied_tenants":["t2"],`+
			`"timeout_ms":1234,"max_concurrent":7,"rate_limit_per_min":9,"manual":true}`)
	if status != http.StatusOK {
		t.Fatalf("put status=%d body=%v raw=%s", status, body, raw)
	}

	a, err := g.store.GetAdapter(context.Background(), "default", "r7acl")
	if err != nil || a == nil {
		t.Fatalf("get adapter: %v", err)
	}
	// ★ 每一组都必须**真的**被改掉。
	cases := []struct {
		name string
		got  []string
		want []string
	}{
		{"allowed_users", a.AllowedUsers, []string{"bob"}},
		{"allowed_orgs", a.AllowedOrgs, []string{"o1"}},
		{"allowed_tenants", a.AllowedTenants, []string{"t1"}},
		{"denied_users", a.DeniedUsers, []string{"eve"}},
		{"denied_orgs", a.DeniedOrgs, []string{"o2"}},
		{"denied_tenants", a.DeniedTenants, []string{"t2"}},
	}
	for _, tc := range cases {
		if strings.Join(tc.got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("%s was silently dropped: got %v want %v", tc.name, tc.got, tc.want)
		}
	}
	if a.TimeoutMS != 1234 {
		t.Fatalf("timeout_ms was silently dropped: got %d want 1234", a.TimeoutMS)
	}
	if a.MaxConcurrent != 7 {
		t.Fatalf("max_concurrent was silently dropped: got %d want 7", a.MaxConcurrent)
	}
	if a.RateLimitPerMin != 9 {
		t.Fatalf("rate_limit_per_min was silently dropped: got %d want 9", a.RateLimitPerMin)
	}
	if !a.Manual {
		t.Fatal("manual was silently dropped")
	}
	// ★ 不得**顺带**清空未提及的字段（R7-2 的既有语义必须保持）。
	if a.Endpoint != "https://x.example.com" {
		t.Fatalf("endpoint was cleared: got %q", a.Endpoint)
	}
	if a.AuthMode != AuthModeBearer {
		t.Fatalf("auth_mode was cleared: got %q", a.AuthMode)
	}
}

// ── R7-12b：patch 结构体的字段集合必须与 `Adapter` 的可写字段**配平** ──
//
// ★ 这条是「**结构性**」的门：它不依赖任何运行时行为 ⇒ 新增 `Adapter` 字段时
//
//	若忘了加进 patch ⇒ 本门**立刻变红** ⇒ 不会重演「静默丢弃」。
func TestRound7AdapterPatchFieldCoverage(t *testing.T) {
	// `Adapter` 的**可写**字段（`name` / `tenant_id` / `created_at` /
	// `updated_at` 由服务端决定；`auth_secret` 是 `json:"-"` ⇒ 不可写）。
	writable := []string{
		"provider_name", "display_name", "description", "instructions",
		"use_cases", "tags", "work", "endpoint", "protocol_version",
		"headers", "auth_mode", "labels", "manual", "capability",
		"visibility", "teams", "org_id",
		"allowed_users", "allowed_orgs", "allowed_tenants",
		"denied_users", "denied_orgs", "denied_tenants",
		"sensitivity", "enabled", "timeout_ms", "max_concurrent",
		"rate_limit_per_min",
	}
	// patch 结构体实际支持的字段（由 `adapterPatch` 的 json tag 反射取得）。
	pt := reflect.TypeOf(adapterPatch{})
	supported := map[string]bool{}
	for i := 0; i < pt.NumField(); i++ {
		tag := pt.Field(i).Tag.Get("json")
		name := strings.Split(tag, ",")[0]
		if name == "" || name == "-" {
			continue
		}
		supported[name] = true
	}
	for _, want := range writable {
		if !supported[want] {
			t.Errorf("adapterPatch is missing writable field %q ⇒ it can never be updated", want)
		}
	}
	// 反向：patch 不得携带**服务端决定**的字段。
	for _, forbidden := range []string{"name", "tenant_id", "created_at", "updated_at", "auth_secret"} {
		if supported[forbidden] {
			t.Errorf("adapterPatch must not expose server-owned field %q", forbidden)
		}
	}
}

// ── R7-12c：工具 patch 的字段集合必须与 `Tool` 的可写字段**配平** ──
func TestRound7ToolPatchFieldCoverage(t *testing.T) {
	writable := []string{
		"description", "raw_name", "input_schema", "visibility", "teams",
		"sensitivity", "class", "allowed_params", "require_approval",
		"agent_id", "enabled", "group", "rate_limit_per_min",
	}
	pt := reflect.TypeOf(toolPatch{})
	supported := map[string]bool{}
	for i := 0; i < pt.NumField(); i++ {
		tag := pt.Field(i).Tag.Get("json")
		name := strings.Split(tag, ",")[0]
		if name == "" || name == "-" {
			continue
		}
		supported[name] = true
	}
	for _, want := range writable {
		if !supported[want] {
			t.Errorf("toolPatch is missing writable field %q ⇒ it can never be updated", want)
		}
	}
	for _, forbidden := range []string{"name", "adapter", "tenant_id", "created_at", "updated_at"} {
		if supported[forbidden] {
			t.Errorf("toolPatch must not expose server-owned field %q", forbidden)
		}
	}
}

// ── R7-13：notification 形态的 `tools/call` 不得记 `AuditKindCall` ──
//
// 根因：R7-9 把「notification ⇒ 不回响应体」放在 `dispatch` **之后**
// ⇒ 而 `handleToolsCall` **内部**自己记了一条 `AuditKindCall`
// ⇒ ⇒ 「notification 不记 `AuditKindCall`」的承诺**只覆盖了 default 分支**
// ⇒ ⇒ 一条 notification 形态的 `tools/call` 仍污染
// `AnalysisReport.Calls` / `SuccessRate`。
//
// 实测 PROBE-R7-X（修复前）：一次正常调用 ＋ 一条 notification 形态调用
// ⇒ 审计环 `kind=call` **2 条**（应为 1 条）⇒ 成功率被腰斩成 0.5。
func TestRound7NotificationToolCallDoesNotPolluteCallAudit(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a", "description": "d"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/tools",
		`{"name":"memora__a","adapter":"memora","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create tool status=%d raw=%s", status, raw)
	}

	// 一次**正常**的工具调用（带 id）。
	if status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "memora__a", "arguments": map[string]any{}},
	}); status != http.StatusOK {
		t.Fatalf("normal call status=%d body=%v", status, body)
	}

	// 一条 **notification 形态**的工具调用（**无 id**）。
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"memora__a","arguments":{}}}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	nb, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("notification status=%d body=%s", resp.StatusCode, string(nb))
	}
	// ★ notification **不得**回响应体（JSON-RPC 2.0 §4.1 MUST NOT）。
	if len(strings.TrimSpace(string(nb))) != 0 {
		t.Fatalf("notification replied with a body: %s", string(nb))
	}

	// ★ 审计环里 `kind=call` 必须**只有 1 条**（那次正常调用）。
	calls, protocol := 0, 0
	for _, e := range g.audit.Recent(100) {
		switch e.Kind {
		case AuditKindCall:
			calls++
		case AuditKindProtocol:
			protocol++
		}
	}
	if calls != 1 {
		t.Fatalf("notification polluted the call audit: kind=call count=%d want 1 (protocol=%d)", calls, protocol)
	}
	if protocol == 0 {
		t.Fatal("notification was not recorded as a protocol event")
	}
}

// ── R7-13b：notification 形态的调用**不得**进调用分析口径（成功率不被腰斩）──
func TestRound7NotificationDoesNotDeflateSuccessRate(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a", "description": "d"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/tools",
		`{"name":"memora__a","adapter":"memora","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create tool status=%d raw=%s", status, raw)
	}
	// 一次成功调用。
	rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "memora__a", "arguments": map[string]any{}},
	})
	before := g.audit.Analyze(AuditFilter{})
	// 一条 notification 形态调用。
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"memora__a","arguments":{}}}`))
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	_ = resp.Body.Close()
	after := g.audit.Analyze(AuditFilter{})
	if after.Calls != before.Calls {
		t.Fatalf("notification changed the call count: before=%d after=%d", before.Calls, after.Calls)
	}
	if before.SuccessRate != after.SuccessRate {
		t.Fatalf("notification deflated the success rate: before=%v after=%v", before.SuccessRate, after.SuccessRate)
	}
}
