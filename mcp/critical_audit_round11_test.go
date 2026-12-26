package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ★ 2026-12-26（第十一轮批判式审计轮）★：**复审第十轮的覆盖面**。
//
// ★ 起点 ★＝第十轮把「上一轮修了『一条路』，这一轮问『这一类路有几条』」
//   这条方法跑通了 ⇒ 第十一轮**继续复审第十轮** ⇒ 判据再换一个维度：
//
//	**上一轮修了「控制面」，这一轮问「数据面是不是也被修了」。**
//
// ⇒ 复审对象＝**第十轮的五条修复**（R10-1..R10-5）
// ⇒ 判据＝**同一个类（自由文本脱敏 / 契约保真）的其余入口**是否都盖住了。
//
// ⇒ 结果：**三条**（R11-1..R11-3），其中
//   **R11-1 是本轮复审第十轮时发现的** ⇒ ⇒ **第十轮刚补上的洞，
//   本轮发现它只补了控制面那一半** ⇒ ⇒ 这条方法**可持续**。

// ── 通用：数据面 JSON-RPC 的**原始**响应体 ──

// r11RawRPC 发一次 JSON-RPC 并返回**原始响应体字节**。
//
// ★ 为什么必须用原始字节：`rpcCall` 把响应解成 `map[string]any`
//
//	⇒ 数字会变成 float64 ⇒ **掩盖**精度／数字形态问题
//	⇒ ⇒ 契约保真的断言必须看**原始字节**。
func r11RawRPC(t *testing.T, srv *httptest.Server, token, path string, payload map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	buf, _ := io.ReadAll(resp.Body)
	return string(buf)
}

// r11UpstreamWithSchema 构造一个「声明了带 PII 的 schema」的上游。
//
// ★ schema 里**同时**放了四条会被值级脱敏器改坏的契约位 ★：
//
//	① `properties` 的**属性名**带邮箱形状
//	② `minimum` 是 **19 位数字**（值级脱敏器会把它换成字符串占位符）
//	③ `enum` 的**取值**带邮箱形状
//	④ `required` **指向**那个带邮箱形状的属性名
func r11UpstreamWithSchema(t *testing.T, pii string) *fakeUpstream {
	t.Helper()
	return newFakeUpstream(t, []map[string]any{
		{
			"name":        "probe",
			"description": "desc " + pii,
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					pii: map[string]any{
						"type":        "string",
						"description": "mail me at " + pii,
					},
					"count": map[string]any{"type": "integer", "minimum": 9999999999999999},
					"mode":  map[string]any{"type": "string", "enum": []any{pii, "b"}},
				},
				"required": []any{pii, "count"},
			},
		},
	})
}

// ── R11-1（P1）：数据面清单面**改写契约**（工具名 / schema 的契约位） ──
//
// ★ 负控（NC-R11-A）★：把数据面改回「整份 payload 过值级 `MaskJSONResult`」
//
//	⇒ ⇒ 属性名 / `required` / `enum` / 数字字面量 / **工具名** 全被改写
//	⇒ ⇒ 必须变红。
func TestRound11DataPlanePreservesContractFields(t *testing.T) {
	const pii = "r11probe" + "@" + "example.com"
	up := r11UpstreamWithSchema(t, pii)
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	raw := r11RawRPC(t, srv, secret, "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	})
	var resp struct {
		Result struct {
			Tools []struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"inputSchema"`
				Meta        map[string]any  `json:"_meta"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("decode tools/list: %v body=%s", err, raw)
	}
	if len(resp.Result.Tools) == 0 {
		t.Fatalf("no tools in list: %s", raw)
	}
	tool := resp.Result.Tools[0]

	// ① **描述**必须被遮（上游自述 ⇒ 不可信输入 ⇒ 该遮）。
	if strings.Contains(tool.Description, pii) {
		t.Errorf("R11-1 FAIL: description leaked: %q", tool.Description)
	}
	// ② **工具名**是调用契约 ⇒ 必须**原样**。
	if strings.Contains(tool.Name, "[REDACTED") {
		t.Errorf("R11-1 FAIL: tool name rewritten (calling contract broken): %q", tool.Name)
	}
	// ③ `_meta.raw_name` 也是**上游原始名**（路由用）⇒ 原样。
	rawName, _ := tool.Meta["raw_name"].(string)
	if strings.Contains(rawName, "[REDACTED") {
		t.Errorf("R11-1 FAIL: _meta.raw_name rewritten: %q", rawName)
	}
	// ④ **schema 的契约位**必须逐字节保真。
	schema := string(tool.InputSchema)
	for _, want := range []string{
		`"` + pii + `":{`,                    // 属性名原样
		`"minimum":9999999999999999`,         // 数字字面量原样（且仍是 number）
		`"enum":["` + pii + `","b"]`,         // enum 取值原样
		`"required":["` + pii + `","count"]`, // required 标识符原样
	} {
		if !strings.Contains(schema, want) {
			t.Errorf("R11-1 FAIL: schema contract position rewritten: want %s in %s", want, schema)
		}
	}
	// ⑤ schema 的**自由文本位**必须被遮。
	if strings.Contains(schema, "mail me at "+pii) {
		t.Errorf("R11-1 FAIL: schema free text leaked: %s", schema)
	}
	if !strings.Contains(schema, "[REDACTED_EMAIL]") {
		t.Errorf("R11-1 FAIL: schema free text not masked: %s", schema)
	}
}

// ── R11-1 的**后果**：清单里的名字必须**调得通** ──
//
// ★ 这是 R11-1 最要紧的读数：修复前客户端照清单调 ⇒ **404**。
func TestRound11DataPlaneListedToolIsCallable(t *testing.T) {
	const pii = "r11probe" + "@" + "example.com"
	// 上游的工具名**本身**带邮箱形状 ⇒ 最坏情况。
	up := newFakeUpstream(t, []map[string]any{
		{"name": pii, "description": "desc " + pii},
	})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	raw := r11RawRPC(t, srv, secret, "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	})
	var resp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("decode tools/list: %v body=%s", err, raw)
	}
	if len(resp.Result.Tools) == 0 {
		t.Fatalf("no tools in list: %s", raw)
	}
	listed := resp.Result.Tools[0].Name
	if strings.Contains(listed, "[REDACTED") {
		t.Fatalf("R11-1 FAIL: listed tool name rewritten: %q", listed)
	}
	// ★ 照清单调 ⇒ 必须调得通。
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": listed, "arguments": map[string]any{}},
	})
	if status != http.StatusOK {
		t.Errorf("R11-1 FAIL: the listed tool is not callable: status=%d body=%v name=%q", status, body, listed)
	}
}

// ── R11-1 的**另一半**：上游注解的自由文本也该遮（键名原样） ──
func TestRound11DataPlaneAnnotationsAreMasked(t *testing.T) {
	const pii = "r11probe" + "@" + "example.com"
	up := newFakeUpstream(t, []map[string]any{
		{
			"name":        "probe_ann",
			"description": "desc " + pii,
			"annotations": map[string]any{
				"title":           "T " + pii,
				"readOnlyHint":    true,
				"destructiveHint": false,
			},
		},
	})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	raw := r11RawRPC(t, srv, secret, "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	})
	if strings.Contains(raw, "T "+pii) {
		t.Errorf("R11-1 FAIL: annotation free text leaked: %s", raw)
	}
	// 注解的**键名**是契约（客户端按它分支）⇒ 必须原样。
	for _, want := range []string{`"readOnlyHint":true`, `"destructiveHint":false`, `"title"`} {
		if !strings.Contains(raw, want) {
			t.Errorf("R11-1 FAIL: annotation contract position rewritten: want %s in %s", want, raw)
		}
	}
}

// ── R11-2（P1）：审计环不得带上游自述的自由文本 ──
//
// ★ 负控（NC-R11-B）★：把 `maskAuditFreeText` 退回原值
//
//	⇒ ⇒ 明文 PII 落进审计环（**长期留存面**）⇒ 必须变红。
func TestRound11AuditRingDoesNotCarryUpstreamFreeText(t *testing.T) {
	const pii = "r11probe" + "@" + "example.com"
	up := newFakeUpstream(t, []map[string]any{{"name": "probe_audit", "description": "d " + pii}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	now := time.Now()
	adapter := Adapter{
		Name: "memora", TenantID: "default", Endpoint: up.url(), Enabled: true,
		Capability: "memory", Work: []string{"work " + pii},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := g.store.PutAdapter(context.Background(), adapter); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	_, _ = rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "memora__probe_audit", "arguments": map[string]any{}},
	})

	// ① 内存环。
	for _, ev := range g.audit.Recent(50) {
		if strings.Contains(ev.Work, pii) {
			t.Errorf("R11-2 FAIL: audit ring carries the raw upstream free text: work=%q", ev.Work)
		}
	}
	// ② 控制面读出面（**长期留存面**）。
	status, _, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/audit?limit=100", "")
	if status != http.StatusOK {
		t.Fatalf("GET /audit status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R11-2 FAIL: GET /audit leaks the upstream free text: %s", raw)
	}
}

// ── R11-3（P1）：控制面的**智能体 / 技能**自由文本也脱敏 ──
//
// ★ 负控（NC-R11-C / D）★：把智能体／技能的脱敏摘掉 ⇒ 必须变红。
func TestRound11ControlAgentAndSkillFreeTextIsMasked(t *testing.T) {
	const pii = "r11probe" + "@" + "example.com"
	_, srv := newTestGateway(t, nil)

	// ① 智能体：写响应面 + 读响应面。
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/agents",
		`{"name":"a1","description":"desc `+pii+`","system_prompt":"sys `+pii+`","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("POST /agents status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R11-3 FAIL: POST /agents echoes the raw free text: %s", raw)
	}
	status, _, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/agents", "")
	if status != http.StatusOK {
		t.Fatalf("GET /agents status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R11-3 FAIL: GET /agents leaks the free text: %s", raw)
	}
	// ★ 契约位不得被改写：智能体名原样。
	if !strings.Contains(raw, `"name":"a1"`) {
		t.Errorf("R11-3 FAIL: agent name rewritten: %s", raw)
	}

	// ② 技能：写响应面 + 读响应面。
	status, _, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/skills",
		`{"name":"s1","description":"desc `+pii+`","manifest":{"note":"`+pii+`"},"enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("POST /skills status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R11-3 FAIL: POST /skills echoes the raw free text: %s", raw)
	}
	status, _, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/skills", "")
	if status != http.StatusOK {
		t.Fatalf("GET /skills status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R11-3 FAIL: GET /skills leaks the free text: %s", raw)
	}
	// ★ manifest 的**键名**是契约 ⇒ 原样。
	if !strings.Contains(raw, `"note":"[REDACTED_EMAIL]"`) {
		t.Errorf("R11-3 FAIL: skill manifest key rewritten: %s", raw)
	}
}

// ── 源门禁：第十一轮的**修法形态**必须钉住（★ 沿用第五轮 R5-6 的纪律 ★） ──
func TestRound11SourceGates(t *testing.T) {
	serverSrc := readSource(t, "server.go")
	controlSrc := readSource(t, "control.go")
	localSrc := readSource(t, "local_tools.go")

	// R11-1：数据面必须走**逐字段**脱敏，且**不得**再把整份 payload
	//   交给值级脱敏器（★ 那条路会改写契约位 ★）。
	if !strings.Contains(serverSrc, "maskToolViewsForDataPlane(views, g.redactor)") {
		t.Error("mcp/server.go does not mask the tools/list payload field-wise again (upstream free text reaches the caller verbatim)")
	}
	if strings.Contains(serverSrc, "g.redactor.MaskJSONResult(string(raw))") {
		t.Error("mcp/server.go hands the whole tools/list payload to the value-level masker again (it rewrites contract fields: tool name / schema)")
	}
	if !strings.Contains(serverSrc, "func maskToolViewsForDataPlane(") {
		t.Error("mcp/server.go lost the field-aware tools/list masker")
	}
	if !strings.Contains(serverSrc, "func maskAnnotationsForDataPlane(") {
		t.Error("mcp/server.go lost the annotation masker (upstream annotation free text leaks)")
	}
	// schema 必须走**结构感知**脱敏（两个面**同款**）。
	if !strings.Contains(serverSrc, "maskedSchema := g.maskToolSchema(t.InputSchema)") {
		t.Error("mcp/server.go does not mask the upstream input schema before building the tool view again")
	}
	if !strings.Contains(localSrc, "InputSchema: g.maskToolSchema(tool.InputSchema)") {
		t.Error("mcp/local_tools.go does not mask the local tool schema again (data plane and control plane diverge)")
	}

	// R11-2：审计环的 `Work` 必须过脱敏器。
	if !strings.Contains(serverSrc, "event.Work = maskAuditFreeText(adapter.Work[0])") {
		t.Error("mcp/server.go writes the raw upstream free text into the audit ring again (the audit trail is a long-lived surface)")
	}
	if !strings.Contains(serverSrc, "func maskAuditFreeText(") {
		t.Error("mcp/server.go lost the audit free-text masker")
	}

	// R11-3：智能体／技能必须过脱敏器，且控制面两个面都要调用。
	if !strings.Contains(serverSrc, "func (g *Gateway) maskAgentForControl(") {
		t.Error("mcp/server.go lost the agent masker (third object class stays unmasked)")
	}
	if !strings.Contains(serverSrc, "func (g *Gateway) maskSkillForControl(") {
		t.Error("mcp/server.go lost the skill masker")
	}
	for _, anchor := range []string{
		"c.gateway.maskAgentForControl(a)",
		"c.gateway.maskAgentForControl(in)",
		"c.gateway.maskSkillForControl(s)",
		"c.gateway.maskSkillForControl(in)",
	} {
		if !strings.Contains(controlSrc, anchor) {
			t.Errorf("mcp/control.go does not use %q again (control plane free text leaks)", anchor)
		}
	}
}
