package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// ★ 2026-12-26（第十三轮批判式审计轮）★：**复审第十二轮的覆盖面**。
//
// ★ 起点 ★＝第十二轮把「上一轮修了『一个发现面』，这一轮问『其余发现面
//   是不是也被修了』」这条方法跑通了 ⇒ 第十三轮**继续复审第十二轮**
//   ⇒ 判据再换一个维度：
//
//	**上一轮修了「发现面」，这一轮问「审计面与控制面是不是也被修了」。**
//
// ⇒ 复审对象＝**第十二轮的四条修法**（R12-1..R12-4）
// ⇒ 判据＝**同一个类（上游自述自由文本 / 用户自填自由文本）的其余面**。
//
// ⇒ 结果：**五条**（R13-1..R13-5），其中
//   **R13-3 / R13-4 是本轮复审时新发现的「审计环」漏过**
//   ⇒ ⇒ **审计环是长期留存面**（比响应体更宽）
//   ⇒ ⇒ **R13-5 收窄了 R12-4 的一条过宽断言**（不是推翻，是**限窄**）。
//
// ★ 与前十二轮的关系 ★：第十二轮的**四条修法方向都是对的**
//   （契约位保真、自由文本该遮、键名原样、口径同源）⇒ 本轮**不推翻**，
//   ⇒ 只把**同一套判据**补到**审计面与控制面的其余对象**上。

// ── R13-1（P1）：审批的**申请理由**是用户自填的自由文本 ⇒ 必须脱敏 ──
//
// ★ 负控（NC-R13-A）★：把审批的脱敏摘掉 ⇒ 必须变红。
func TestRound13ApprovalReasonIsMasked(t *testing.T) {
	const pii = "r13probe" + "@" + "example.com"
	_, srv := newTestGateway(t, nil)

	// ① 写响应面（创建）。
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/approvals",
		`{"tool":"memora__reach","reason":"need access to `+pii+`"}`)
	if status != http.StatusCreated {
		t.Fatalf("POST /approvals status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R13-1 FAIL: POST /approvals echoes the raw reason: %s", raw)
	}
	// ② 读响应面（列表）。
	status, _, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/approvals", "")
	if status != http.StatusOK {
		t.Fatalf("GET /approvals status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R13-1 FAIL: GET /approvals leaks the raw reason: %s", raw)
	}
	// ★ **契约与治理元数据**不得被改（遮了破坏授权链）。
	if !strings.Contains(raw, `"tool":"memora__reach"`) {
		t.Errorf("R13-1 FAIL: approval tool rewritten (authorization chain broken): %s", raw)
	}
}

// ── R13-2（P1）：工具的**原始名**是上游自述的自由文本 ⇒ 必须脱敏 ──
//
// ★ 负控（NC-R13-B）★：把 `RawName` 的脱敏摘掉 ⇒ 必须变红。
func TestRound13ToolRawNameIsMasked(t *testing.T) {
	const pii = "r13probe" + "@" + "example.com"
	g, srv := newTestGateway(t, nil)
	now := time.Now()
	if err := g.store.PutAdapter(context.Background(), Adapter{
		Name: "memora", TenantID: "default", Endpoint: "http://127.0.0.1:1", Enabled: true,
		Capability: "memory", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	if err := g.store.PutTool(context.Background(), Tool{
		Name: "memora__reach", RawName: "reach " + pii, Adapter: "memora",
		TenantID: "default", Description: "d", Enabled: true,
		Visibility: VisibilityPublic, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("put tool: %v", err)
	}

	// ★ 四条面（`/tools`、`/tools/{name}`、`/catalog`、`/routes`）**同一口径**。
	for _, path := range []string{
		"/mcp/control/tools",
		"/mcp/control/tools/memora__reach",
		"/mcp/control/catalog",
		"/mcp/control/routes",
	} {
		status, _, raw := adminReq(t, srv.URL, http.MethodGet, path, "")
		if status != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, status, raw)
		}
		if strings.Contains(raw, pii) {
			t.Errorf("R13-2 FAIL: GET %s leaks the raw tool name: %s", path, raw)
		}
	}
	// ★ **暴露名**是调用契约 ⇒ 不得被改（客户端照它调）。
	status, _, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/tools", "")
	if status != http.StatusOK {
		t.Fatalf("GET /tools status=%d body=%s", status, raw)
	}
	if !strings.Contains(raw, `"name":"memora__reach"`) {
		t.Errorf("R13-2 FAIL: exposed tool name rewritten (call contract broken): %s", raw)
	}
}

// ── R13-3 / R13-4（P1）：审计环不得带上游自述 / 用户自填的自由文本 ──
//
// ★ 负控（NC-R13-C）★：把审计写入前的脱敏摘掉 ⇒ 必须变红。
func TestRound13AuditRingMasksToolAndDetail(t *testing.T) {
	const pii = "r13probe" + "@" + "example.com"
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute, ScopeAnalyze}})

	// ① 用户自填的工具名 ⇒ 审批创建**被拒**（通配形态）⇒ 仍落审计。
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/approvals",
		`{"tool":"memora__*`+pii+`","reason":"x"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("POST /approvals status=%d body=%s", status, raw)
	}

	// ② 上游自述的原始工具名 ⇒ 审计事件的 `tool` 内嵌它。
	up := newFakeUpstream(t, []map[string]any{{"name": "reach " + pii, "description": "d"}})
	now := time.Now()
	if err := g.store.PutAdapter(context.Background(), Adapter{
		Name: "upstream", TenantID: "default", Endpoint: up.url(), Enabled: true,
		Capability: "memory", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	_, _ = rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "upstream__reach " + pii, "arguments": map[string]any{}},
	})

	// ③ 内存环。
	for _, ev := range g.audit.Recent(50) {
		if strings.Contains(ev.Tool, pii) {
			t.Errorf("R13-3 FAIL: audit ring carries the raw tool name: tool=%q", ev.Tool)
		}
		for k, v := range ev.Detail {
			if s, ok := v.(string); ok && strings.Contains(s, pii) {
				t.Errorf("R13-4 FAIL: audit ring carries the raw detail text: %s=%q", k, s)
			}
		}
	}
	// ④ 控制面读出面（**长期留存面**）。
	status, _, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/audit?limit=100", "")
	if status != http.StatusOK {
		t.Fatalf("GET /audit status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R13-3 FAIL: GET /audit leaks the raw free text: %s", raw)
	}
	// ★ **原因码**不得被改（是**机器可读**的分类，不是自由文本）。
	if !strings.Contains(raw, `"reason":"approval_create_rejected"`) {
		t.Errorf("R13-3 FAIL: audit reason code rewritten: %s", raw)
	}
}

// ── R13-5（P1）：manifest 的**键名位**也可能携带 PII ──
//
// ★ 负控（NC-R13-D）★：把键名的脱敏摘掉 ⇒ 必须变红。
func TestRound13SkillManifestKeyNameIsMasked(t *testing.T) {
	const pii = "r13probe" + "@" + "example.com"
	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/skills",
		`{"name":"s1","description":"d","manifest":{"`+pii+`":"v","note":"`+pii+`"},"enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("POST /skills status=%d body=%s", status, raw)
	}
	// ★ 键名位 ⇒ 该遮。
	if strings.Contains(raw, `"`+pii+`":"v"`) {
		t.Errorf("R13-5 FAIL: skill manifest key name leaked PII: %s", raw)
	}
	// ★ 契约词汇的键名 ⇒ 原样。
	status, _, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/skills",
		`{"name":"s2","manifest":{"name":"v","description":"d","tools":[],"entry":"e"},"enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("POST /skills status=%d body=%s", status, raw)
	}
	for _, key := range []string{`"name":"v"`, `"description":"d"`, `"tools":[]`, `"entry":"e"`} {
		if !strings.Contains(raw, key) {
			t.Errorf("R13-5 FAIL: skill manifest contract key rewritten (%s): %s", key, raw)
		}
	}
}

// ── R13-5b：manifest 键名脱敏**不得**制造重复键 ──
//
// ★ 两个不同的原键名脱敏后可能变成**同一个**占位符
// ⇒ ⇒ 输出 JSON 出现**重复键** ⇒ 客户端按 map 解析时**后者覆盖前者**
// ⇒ ⇒ **静默丢数据**（第二轮 A-2c 同族）。
func TestRound13ManifestMaskedKeysDoNotCollide(t *testing.T) {
	const piiA = "r13probe" + "@" + "example.com"
	const piiB = "r13other" + "@" + "example.com"
	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/skills",
		`{"name":"s1","manifest":{"`+piiA+`":"v","`+piiB+`":"w"},"enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("POST /skills status=%d body=%s", status, raw)
	}
	var out struct {
		Manifest map[string]any `json:"manifest"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode skill: %v body=%s", err, raw)
	}
	if len(out.Manifest) != 2 {
		t.Errorf("R13-5b FAIL: masked manifest keys collided (silent data loss): %s", raw)
	}
}

// ── 源门禁：第十三轮的**修法形态**必须钉住 ──
func TestRound13SourceGates(t *testing.T) {
	serverSrc := readSource(t, "server.go")
	controlSrc := readSource(t, "control.go")
	auditSrc := readSource(t, "audit.go")
	catalogSrc := readSource(t, "catalog.go")

	// R13-1：审批必须走脱敏器（三面同口径）。
	if !strings.Contains(serverSrc, "func (g *Gateway) maskApprovalForControl(") {
		t.Error("mcp/server.go lost the approval masker (user-supplied approval reason leaks)")
	}
	if !strings.Contains(controlSrc, "maskApprovalForControl(in)") {
		t.Error("mcp/control.go does not mask the approval create response")
	}
	if !strings.Contains(controlSrc, "maskApprovalForControl(a)") {
		t.Error("mcp/control.go does not mask the approval list response")
	}
	if !strings.Contains(controlSrc, "maskApprovalForControl(*approval)") {
		t.Error("mcp/control.go does not mask the approval decide response")
	}

	// R13-2：`RawName` 必须过脱敏器，且**四条面**都要走。
	if !strings.Contains(serverSrc, "t.RawName = g.maskControlText(t.RawName)") {
		t.Error("mcp/server.go does not mask the tool raw name again (upstream free text leaks)")
	}
	if !strings.Contains(controlSrc, `"raw_name":    c.gateway.maskControlText(t.RawName)`) {
		t.Error("mcp/control.go does not mask the /routes raw name again")
	}
	if !strings.Contains(catalogSrc, "RawName:     maskedTool.RawName") {
		t.Error("mcp/catalog.go clones the raw tool name again (catalog plane leaks)")
	}

	// R13-3 / R13-4：审计环必须在**写入前**统一脱敏。
	if !strings.Contains(auditSrc, "ev = maskAuditEventFreeText(ev)") {
		t.Error("mcp/audit.go does not mask the audit event before recording again")
	}
	if !strings.Contains(serverSrc, "func maskAuditEventFreeText(") {
		t.Error("mcp/server.go lost the audit event masker")
	}

	// R13-5：manifest 的**键名**也要过脱敏器。
	if !strings.Contains(serverSrc, "scopes = append(scopes, map[string]bool{})") {
		t.Error("mcp/server.go lost the manifest key-collision scope (duplicate keys)")
	}
}

// ── R13-6（P1）：**客户端自填的方法名**不得进审计环 ──
//
// ★ 负控（NC-R13-E）★：把 `Method` / `Reason` 的脱敏摘掉 ⇒ 必须变红。
//
// ★ 根因 ★＝第十三轮的 R13-3 把闸放在**唯一的写入口**（`AuditLog.Record`）
//
//	  ⇒ ⇒ 方向对 ⇒ ⇒ 但**口径清单漏了 `Method` 与 `Reason`** ⇒ ⇒
//	  而这两位在「方法未找到」这条路上**装的是客户端自填的方法名**：
//
//		`dispatch` 的 default 分支 ⇒ `Errorf(CodeMethodNotFound,
//		 "method %q not supported", req.Method)`
//		⇒ ⇒ `rpcErr.Message` ⇒ ⇒ 审计事件的 `Reason`
//		⇒ ⇒ 而 `Method` 字段本身**也是** `req.Method`
//		⇒ ⇒ **两条路**都把客户端的自由文本带进审计环。
//
// ★ 实测 PROBE-R13-R ★＝`method` ＝ `"weird/<邮箱>"` ⇒
//
//	审计事件的 `method` 与 `reason` **两处**明文。
func TestRound13AuditRingMasksClientMethodName(t *testing.T) {
	const pii = "r13probe" + "@" + "example.com"
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute, ScopeAnalyze}})

	// ★ **已认证**的方法未找到（⇒ 走 `dispatch` 的 default 分支）。
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "weird/" + pii,
	})
	if status != http.StatusOK {
		t.Fatalf("tools/call status=%d body=%v", status, body)
	}

	// ① 内存环：`Method` 与 `Reason` **两处**都不得明文。
	for _, ev := range g.audit.Recent(50) {
		if strings.Contains(ev.Method, pii) {
			t.Errorf("R13-6 FAIL: audit ring carries the raw method name: method=%q", ev.Method)
		}
		if strings.Contains(ev.Reason, pii) {
			t.Errorf("R13-6 FAIL: audit ring carries the raw method name in reason: reason=%q", ev.Reason)
		}
	}
	// ② 控制面读出面（**长期留存面**）。
	status, _, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/audit?limit=100", "")
	if status != http.StatusOK {
		t.Fatalf("GET /audit status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R13-6 FAIL: GET /audit leaks the raw method name: %s", raw)
	}
	// ★ **原因码**不得被改（是**机器可读**的分类，不是自由文本）。
	//   `issued` 来自 `IssueKey`（**不含**任何自由文本 ⇒ 必须逐字节原样 ★）。
	if !strings.Contains(raw, `"reason":"issued"`) {
		t.Errorf("R13-6 FAIL: audit reason code rewritten: %s", raw)
	}
}

// ── R13-7（P1）：审计 `Detail` 的**嵌套容器**内部也不得明文 ──
//
// ★ 负控（NC-R13-F）★：把 `Detail` 的**递归**摘掉 ⇒ 必须变红。
//
// ★ 根因 ★＝第十三轮的 R13-4 只遮 `Detail` 的**顶层字符串值**
//
//	⇒ ⇒ 而 `Detail.granted_scopes` 是 `[]string` ⇒ ⇒ 容器**内部**原样
//	⇒ ⇒ 而 **scope 字符串没有封闭词表校验**
//	（`IssueKey` 原样存 `spec.Scopes`）⇒ ⇒ 客户端可自由写入。
//
// ★ 实测 PROBE-R13-S（**生产可达**）★＝
//
//	`POST /mcp/control/keys` 申请 scope＝`"mcp.weird/<邮箱>"`
//	⇒ ⇒ 审计事件的 `detail.granted_scopes` **明文**。
func TestRound13AuditRingMasksNestedDetail(t *testing.T) {
	const pii = "r13probe" + "@" + "example.com"
	g, srv := newTestGateway(t, nil)
	// ★ 2026-12-26（第十四轮批判式审计轮 R14-1）★：**注入向量改了** ★
	//
	//	第十四轮给控制面**签发**路径加了 scope **封闭词表校验**
	//	  ⇒ ⇒ `POST /mcp/control/keys` 申请 `mcp.weird/<邮箱>`
	//	    现在**根本签不出去**（400）⇒ ⇒ 旧的注入向量**失效**
	//	  ⇒ ⇒ 而这条用例的**被测对象**是「审计环的**嵌套容器**
	//	    内部不得明文」⇒ ⇒ **与 scope 从哪来无关**
	//
	//	★ 新向量（**仍然生产可达** ★）：
	//	  ① 直接 `IssueKey` 签一把**持有 PII 形状 scope** 的 key
	//	    （★ 走的是**注册面**、**不是**控制面签发路径 ⇒ ⇒
	//	      R14-1 的封闭词表校验**管不到**它 ⇒ ⇒ **存量 key 语义不变** ★）
	//	  ② 用它打一个**需要 `mcp.manage`** 的控制面端点
	//	    ⇒ ⇒ 触发 `writeForbidden` ⇒ ⇒ 审计事件的
	//	    `detail.granted_scopes`（**`[]string`** ⇒ **正是嵌套容器** ★）
	//	    携带该 PII ⇒ ⇒ **生产可达** ★
	//
	//	★ 为什么必须改而不是删：
	//	  「审计环嵌套容器不漏明文」这条**契约**仍然成立
	//	  ⇒ ⇒ 删掉它等于**让一条已确认的洞失去回归守护** ★
	secret := issueKey(t, g, KeySpec{
		TenantID: "default",
		Scopes:   []string{ScopeRead, ScopeExecute, "mcp.weird/" + pii},
	})

	// ★ 命中**只读**端点（`mcp.analyze`）⇒ ⇒ 触发 `writeForbidden`
	//   ⇒ ⇒ 审计事件的 `detail.granted_scopes`（`[]string`）携带 PII。
	status, _, raw := keyReq(t, srv.URL, http.MethodGet, "/mcp/control/stats", secret, "")
	if status != http.StatusForbidden {
		t.Fatalf("GET /control/stats status=%d body=%s", status, raw)
	}

	// ① 内存环：`Detail` 的**嵌套容器**内部不得明文。
	for _, ev := range g.audit.Recent(50) {
		for k, v := range ev.Detail {
			switch val := v.(type) {
			case []string:
				for _, s := range val {
					if strings.Contains(s, pii) {
						t.Errorf("R13-7 FAIL: audit ring carries the raw scope text: %s=%q", k, s)
					}
				}
			case []any:
				for _, item := range val {
					if s, ok := item.(string); ok && strings.Contains(s, pii) {
						t.Errorf("R13-7 FAIL: audit ring carries the raw scope text: %s=%q", k, s)
					}
				}
			}
		}
	}
	// ② 控制面读出面（**长期留存面**）。
	status, _, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/audit?limit=100", "")
	if status != http.StatusOK {
		t.Fatalf("GET /audit status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R13-7 FAIL: GET /audit leaks the raw scope text: %s", raw)
	}
	// ★ **scope 的结构**不得被改（数组仍是数组 ⇒ 统计口径不破）。
	if !strings.Contains(raw, `"granted_scopes":[`) {
		t.Errorf("R13-7 FAIL: audit detail structure rewritten: %s", raw)
	}
}

// ── R13-8：审计脱敏**不得**改坏结构化维度（回归护栏）──
//
// ★ 为什么要有这条 ★＝R13-6 / R13-7 把 `Method` / `Reason` / 嵌套 `Detail`
//
//	也纳入脱敏 ⇒ ⇒ 而这三位**同时**是**分析口径的分组键**
//	（`mcp/analysis.go` 的 `riskCategory` 按 `Reason` 子串分类、
//	 `dimensionValue` 按 `Method` / `Tool` 分组）
//	⇒ ⇒ **遮得太狠会把分类打散** ⇒ ⇒ 所以必须钉住「原因码与维度值原样」。
func TestRound13AuditMaskingKeepsStructuredDimensions(t *testing.T) {
	ev := AuditEvent{
		Kind: AuditKindAuthz, Outcome: OutcomeDenied,
		Method: "tools/call", Reason: "rate_limited",
		Tool: "memora__reach", Adapter: "memora", Capability: "memory",
		Detail: map[string]any{
			"limit_per_min":   60,         // ★ 数字 ⇒ 原样
			"retry_after_sec": 12,         // ★ 数字 ⇒ 原样
			"required_scope":  "mcp.read", // ★ 契约词汇 ⇒ 原样
		},
	}
	masked := maskAuditEventFreeText(ev)
	if masked.Method != "tools/call" {
		t.Errorf("R13-8 FAIL: structured method rewritten: %q", masked.Method)
	}
	if masked.Reason != "rate_limited" {
		t.Errorf("R13-8 FAIL: reason code rewritten: %q", masked.Reason)
	}
	if masked.Tool != "memora__reach" {
		t.Errorf("R13-8 FAIL: tool name rewritten: %q", masked.Tool)
	}
	if masked.Detail["limit_per_min"] != 60 {
		t.Errorf("R13-8 FAIL: numeric detail rewritten: %v", masked.Detail["limit_per_min"])
	}
	if masked.Detail["required_scope"] != "mcp.read" {
		t.Errorf("R13-8 FAIL: contract detail rewritten: %v", masked.Detail["required_scope"])
	}
}

// ── R13-9（P1）：控制面的**凭证**对象（**第六类对象**）的自由文本位 ──
//
// ★ 负控（NC-R13-G）★：把凭证的脱敏摘掉 ⇒ 必须变红。
//
// ★ 根因 ★＝控制面历轮把**工具／适配器／智能体／技能／审批**
//
//	（R6-4 / R9-1 / R10-3 / R11-3 / R13-1）都纳入了脱敏口径
//	⇒ ⇒ 而**凭证**（`Key`）是**第六类对象**
//	⇒ ⇒ 它的六个**用户自填**位从没被审过。
//
// ★ 实测 PROBE-R13-T ★＝`POST /mcp/control/keys` 在
//
//	`Scopes` / `AllowedTools` / `DeniedTools` / `AllowedAdapters` /
//	`Name` / `AgentID` / `Bindings` 的键名里各写一个邮箱
//	⇒ ⇒ `GET /mcp/control/keys` 的**列表面**七处**明文**。
//
// ★ 为什么遮它**不破坏授权链** ★＝授权判定（`HasScope` /
//
//	`keyAllowsTool` / `keyAllowsAdapter`）**读的是注册面**
//	（`g.store.GetKey`）⇒ ⇒ **不是**这份响应 ⇒ ⇒ 零行为变化。
func TestRound13ControlPlaneKeyFreeTextIsMasked(t *testing.T) {
	const pii = "r13probe" + "@" + "example.com"
	_, srv := newTestGateway(t, nil)

	// ★ 2026-12-26（第十四轮批判式审计轮 R14-1）★：**注入向量改了** ★
	//
	//	第十四轮给控制面**签发**路径加了 scope **封闭词表校验**
	//	  ⇒ ⇒ `mcp.weird/<邮箱>` 现在**签不出去**（400）
	//	  ⇒ ⇒ 而这条用例的**被测对象**是「凭证对象的**七个用户自填位**
	//	    在**读出面**必须脱敏」⇒ ⇒ **与 scope 是否合法无关**
	//	  ⇒ ⇒ 所以 scope 换成**合法值**，PII 仍留在**其余六个位**
	//	    （`name` / `allowed_tools` / `denied_tools` /
	//	    `allowed_adapters` / `agent_id` / `bindings` 的键名）★
	//	  ⇒ ⇒ 用例的**判据一字不改**，只换**注入通道** ★
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/keys",
		`{"tenant_id":"default","scopes":["mcp.read"],`+
			`"name":"n-`+pii+`","allowed_tools":["t-`+pii+`"],`+
			`"denied_tools":["d-`+pii+`"],"allowed_adapters":["a-`+pii+`"],`+
			`"agent_id":"ag-`+pii+`","bindings":{"b-`+pii+`":true}}`)
	if status != http.StatusCreated {
		t.Fatalf("POST /control/keys status=%d body=%s", status, raw)
	}
	// ① 写响应面。
	if strings.Contains(raw, pii) {
		t.Errorf("R13-9 FAIL: POST /control/keys echoes the raw free text: %s", raw)
	}
	// ② 读响应面（**列表面**）。
	status, _, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/keys", "")
	if status != http.StatusOK {
		t.Fatalf("GET /control/keys status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Errorf("R13-9 FAIL: GET /control/keys leaks the raw free text: %s", raw)
	}
	// ★ **授权链**不得被改：契约 scope 原样、标识原样。
	if !strings.Contains(raw, `"mcp.read"`) {
		t.Errorf("R13-9 FAIL: contract scope rewritten (authorization chain broken): %s", raw)
	}
	if !strings.Contains(raw, `"status":"active"`) {
		t.Errorf("R13-9 FAIL: key status rewritten: %s", raw)
	}
	// ★ `Bindings` 的**值**（开关）不得被改。
	if !strings.Contains(raw, `:true`) {
		t.Errorf("R13-9 FAIL: binding value rewritten: %s", raw)
	}
}
