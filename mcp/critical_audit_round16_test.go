package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// 第十六／十七轮批判式审计回归用例（R16-1..R16-5、R17-1）。
//
// 判据：**不钉实现细节**，只钉「对外可观测的行为」。
//
//	· R16-1：审计查询面的过滤维度与 `AuditFilter` 字段集**同形**
//	· R16-2：控制面读出面遮蔽**控制面自填**的名称位
//	· R16-3：适配器能力域必须落在**封闭词表**内
//	· R16-5：scope 归一落在**真正的写入口**（覆盖轮换路径）
//	· R17-1：审计**导出面**同样共用过滤器装配（R16-1 的第三个面）

const r16pii = "r16regress" + "@" + "example.com"

// ── R16-1：审计查询面的过滤维度与 AuditFilter 字段集同形 ──
//
// ★ 判据钉在「**按某个维度过滤 ⇒ 只回该维度的事件**」这件事上
// ⇒ ⇒ 而不是钉在「用了某个装配函数」这个实现细节上。
func TestRound16AuditQueryHonorsEveryFilterDimension(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	g.audit.Record(AuditEvent{
		Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "default",
		OrgID: "org-A", Tool: "tool-A", Reason: "ok",
	})
	g.audit.Record(AuditEvent{
		Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "default",
		OrgID: "org-B", Tool: "tool-B", Reason: "ok",
	})
	// ① 按 `org_id` 过滤 ⇒ ⇒ 只回 org-A 的那条。
	status, _, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/audit?org_id=org-A", "")
	if status != http.StatusOK {
		t.Fatalf("audit query status=%d body=%s", status, raw)
	}
	if !strings.Contains(raw, `"org_id":"org-A"`) {
		t.Fatalf("audit query by org_id missed the matching event: %s", raw)
	}
	if strings.Contains(raw, `"org_id":"org-B"`) {
		t.Fatalf("audit query by org_id returned another org's event: %s", raw)
	}
	// ② 按 `tool` 过滤 ⇒ ⇒ 只回 tool-A 的那条（**已接线**的维度做对照）。
	_, _, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/audit?tool=tool-A", "")
	if !strings.Contains(raw, `"tool":"tool-A"`) || strings.Contains(raw, `"tool":"tool-B"`) {
		t.Fatalf("audit query by tool did not narrow the result: %s", raw)
	}
	// ③ 两个面（查询与分析）对**同一个**过滤维度**同形**。
	_, _, rawAnalysis := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/analysis?org_id=org-A", "")
	var report map[string]any
	if err := json.Unmarshal([]byte(rawAnalysis), &report); err != nil {
		t.Fatalf("analysis body is not JSON: %v (%s)", err, rawAnalysis)
	}
	if got, _ := report["matched_events"].(float64); got != 1 {
		t.Fatalf("analysis matched_events=%v, want 1 (parity with /audit broken): %s", report["matched_events"], rawAnalysis)
	}
}

// ── R16-2：控制面读出面遮蔽控制面自填的名称位 ──
//
// ★ 判据钉在「**列表面不得回出明文**」这件事上。
// ★ 附带钉「**按 ID 寻址不受影响**」（遮名零副作用）。
func TestRound16ControlNamesMasked(t *testing.T) {
	_, srv := newTestGateway(t, nil)
	// 智能体：name 是控制面请求体自填。
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/agents",
		`{"tenant_id":"default","name":"agent `+r16pii+`","description":"d","system_prompt":"s"}`)
	if status != http.StatusCreated {
		t.Fatalf("create agent status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, r16pii) {
		t.Fatalf("agent create response leaked name PII: %s", raw)
	}
	_, _, list := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/agents", "")
	if strings.Contains(list, r16pii) {
		t.Fatalf("agent list leaked name PII: %s", list)
	}
	// 技能：同款。
	status, _, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/skills",
		`{"tenant_id":"default","name":"skill `+r16pii+`","description":"d","manifest":{}}`)
	if status != http.StatusCreated {
		t.Fatalf("create skill status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, r16pii) {
		t.Fatalf("skill create response leaked name PII: %s", raw)
	}
	_, _, list = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/skills", "")
	if strings.Contains(list, r16pii) {
		t.Fatalf("skill list leaked name PII: %s", list)
	}
}

// ── R16-3：适配器能力域必须落在封闭词表内 ──
//
// ★ 判据钉在「**非法能力域被拒**」＋「**合法能力域逐字节原样**」
// 这两件事上。
func TestRound16AdapterCapabilityVocabularyClosed(t *testing.T) {
	_, srv := newTestGateway(t, nil)
	// ① 非法能力域 ⇒ ⇒ 400。
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"bad-cap","endpoint":"http://127.0.0.1:1","capability":"cap `+r16pii+`","enabled":true}`)
	if status != http.StatusBadRequest {
		t.Fatalf("adapter with out-of-vocabulary capability accepted: status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, r16pii) {
		t.Fatalf("rejected adapter echoed the PII capability verbatim: %s", raw)
	}
	// ② **PUT**（局部更新）路径同样收口（写入口的**另一个**面）。
	status, _, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"good-cap","endpoint":"http://127.0.0.1:1","capability":"code","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("adapter with valid capability rejected: status=%d body=%s", status, raw)
	}
	status, _, raw = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/adapters/good-cap",
		`{"capability":"not-in-vocabulary"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("adapter PUT with out-of-vocabulary capability accepted: status=%d body=%s", status, raw)
	}
	// ③ 合法能力域**逐字节原样**（分析口径零变化）。
	_, _, list := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters", "")
	if !strings.Contains(list, `"capability":"code"`) {
		t.Fatalf("valid capability was not preserved verbatim: %s", list)
	}
}

// ── R16-5：scope 归一落在真正的写入口（覆盖轮换路径） ──
//
// ★ 判据钉在「**轮换出来的 key 也不带空白**」这件事上
// ⇒ ⇒ 这正是第十五轮「只修一个 handler」的缺口。
func TestRound16ScopeNormalizationCoversRotation(t *testing.T) {
	g, _ := newTestGateway(t, nil)
	// 直接走**写入口**（绕开控制面 handler）⇒ ⇒ 落库形态必须已归一。
	if _, _, err := g.IssueKey(t.Context(), KeySpec{
		TenantID: "default", Name: "k",
		Scopes: []string{" " + ScopeRead + " ", ScopeExecute},
	}); err != nil {
		t.Fatalf("issue key: %v", err)
	}
	keys, err := g.store.ListKeys(t.Context(), "default")
	if err != nil {
		t.Fatalf("list keys: %v", err)
	}
	if len(keys) != 1 {
		t.Fatalf("expected 1 key, got %d", len(keys))
	}
	for _, s := range keys[0].Scopes {
		if s != strings.TrimSpace(s) {
			t.Fatalf("scope stored with surrounding whitespace: %q", s)
		}
	}
	hasRead := false
	for _, s := range keys[0].Scopes {
		if s == ScopeRead {
			hasRead = true
		}
	}
	if !hasRead {
		t.Fatalf("stored scopes %v do not authorize %q", keys[0].Scopes, ScopeRead)
	}
	// ★ 轮换路径 ⇒ ⇒ 新 key 的 scope 同样已归一。
	if _, _, err := g.RotateKey(t.Context(), "default", keys[0].ID); err != nil {
		t.Fatalf("rotate key: %v", err)
	}
	rotated, err := g.store.ListKeys(t.Context(), "default")
	if err != nil {
		t.Fatalf("list keys after rotation: %v", err)
	}
	for _, k := range rotated {
		for _, s := range k.Scopes {
			if s != strings.TrimSpace(s) {
				t.Fatalf("rotated key scope kept whitespace: %q", s)
			}
		}
	}
}

// ── R17-1：审计导出面同样共用过滤器装配 ──
//
// ★ 判据钉在「**导出面按维度过滤 ⇒ 导出文件里只有该维度的事件**」
// 这件事上。
// ★ 这是第十六轮 R16-1「同一个过滤器只有一个装配点」承诺的**第三个面**。
func TestRound17AuditExportHonorsFilterDimensions(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	g.audit.Record(AuditEvent{
		Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "default",
		OrgID: "org-A", Tool: "tool-A", Reason: "ok",
	})
	g.audit.Record(AuditEvent{
		Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "default",
		OrgID: "org-B", Tool: "tool-B", Reason: "ok",
	})
	// ① 按 `org_id` 过滤 ⇒ ⇒ 导出只有 org-A 的那一行。
	status, _, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/audit/export?org_id=org-A", "")
	if status != http.StatusOK {
		t.Fatalf("audit export status=%d body=%s", status, raw)
	}
	if !strings.Contains(raw, `"org_id":"org-A"`) {
		t.Fatalf("audit export by org_id missed the matching event: %s", raw)
	}
	if strings.Contains(raw, `"org_id":"org-B"`) {
		t.Fatalf("audit export by org_id returned another org's event: %s", raw)
	}
	// ② 不带过滤 ⇒ ⇒ 全量（导出面**不设 limit**，语义与 `/analysis` 同款）。
	_, _, rawAll := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/audit/export", "")
	if !strings.Contains(rawAll, `"org_id":"org-A"`) || !strings.Contains(rawAll, `"org_id":"org-B"`) {
		t.Fatalf("audit export without filter did not export every event: %s", rawAll)
	}
	// ③ 非法 `sensitivity` ⇒ ⇒ 400（与另两个面**同款**口径）。
	status, _, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/audit/export?sensitivity=bogus", "")
	if status != http.StatusBadRequest {
		t.Fatalf("audit export with invalid sensitivity status=%d body=%s", status, raw)
	}
}

// ── R17-2：能力域的过滤值与事件值同口径 ──
//
// ★ 判据钉在「**按原值过滤能力域 ⇒ 命中**」＋「**合法能力域不受影响**」
// 这两件事上。
// ★ 这是第十六轮 R16-3 把能力域遮进审计环后**漏掉过滤侧**的缺口。
func TestRound17CapabilityFilterUsesSameMaskingAsEvent(t *testing.T) {
	g, _ := newTestGateway(t, nil)
	original := "cap " + r16pii
	g.audit.Record(AuditEvent{
		Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "default",
		Capability: original, Tool: "tool-A", Reason: "ok",
	})
	// ① 按**原值**过滤 ⇒ ⇒ 必须命中（事件值已脱敏 ⇒ 过滤值须同口径）。
	if got := g.audit.Query(AuditFilter{TenantID: "default", Capability: original}); len(got) == 0 {
		t.Fatalf("audit filter by original capability matched nothing (dual zero-hit)")
	}
	// ② 按**脱敏后**的值过滤 ⇒ ⇒ 也命中（脱敏器对占位符幂等）。
	masked := maskAuditFreeText(original)
	if got := g.audit.Query(AuditFilter{TenantID: "default", Capability: masked}); len(got) == 0 {
		t.Fatalf("audit filter by masked capability matched nothing (masked=%q)", masked)
	}
	// ③ **合法**能力域**逐字节原样** ⇒ ⇒ 分析面分面口径零变化。
	g.audit.Record(AuditEvent{
		Kind: AuditKindCall, Outcome: OutcomeAllowed, TenantID: "default",
		Capability: "memory", Tool: "tool-B", Reason: "ok",
	})
	if got := g.audit.Query(AuditFilter{TenantID: "default", Capability: "memory"}); len(got) != 1 {
		t.Fatalf("audit filter by legal capability matched %d events, want 1", len(got))
	}
}
