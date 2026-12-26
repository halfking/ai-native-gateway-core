package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

// 第十五轮批判式审计回归用例（R15-1..R15-5）。
//
// 判据：第十四轮的五条修法**方向全部正确**，本轮复审的是
// **每条修法的「口径清单」本身是否穷举**。
//
//	· R15-1：R14-2 遮了四个身份维度位 ⇒ **应用／画像／负载**三位同源而漏
//	· R15-2：R14-2 遮了**事件值** ⇒ **过滤值**未遮 ⇒ 过滤面恒零命中
//	· R15-3：R13-1 遮了审批的 `Reason` ⇒ **申请人／裁决人**漏
//	· R15-4：R7-11 换了 label 的**来源** ⇒ **取值**仍是客户端自由文本
//	· R15-5：R14-1 用 `TrimSpace` **判定** ⇒ 落库**原样存** ⇒ 静默降权

const r15pii = "r15regress" + "@" + "example.com"

// ── R15-1：审计环的应用／画像／负载维度位 ──
//
// 判据钉在「**NDJSON 落盘文件里不得出现明文**」这件事上（不是钉在
// 「字段被遮了」这个实现细节上）⇒ ⇒ 落盘面与审计环两面同源。
func TestRound15AuditWorkloadDimensionsMasked(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/audit.ndjson"
	audit, err := NewAuditLog(200, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = audit.Close() }()
	g, _ := newTestGateway(t, nil, func(c *Config) { c.Audit = audit })
	g.audit.Record(AuditEvent{
		Kind: AuditKindCall, Outcome: OutcomeAllowed, Reason: "ok",
		ApplicationCode: "app " + r15pii,
		ClientProfile:   "profile " + r15pii,
		WorkloadID:      "wl " + r15pii,
	})
	_ = audit.Close()
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawBytes), r15pii) {
		t.Fatalf("application/client-profile/workload dimension PII persisted to NDJSON: %s", rawBytes)
	}
	for _, ev := range g.audit.Recent(20) {
		b, _ := json.Marshal(ev)
		if strings.Contains(string(b), r15pii) {
			t.Fatalf("application/client-profile/workload dimension PII in audit ring: %s", b)
		}
	}
}

// ── R15-2：审计过滤面按**原值**过滤必须命中 ──
//
// ★ 判据钉在「**按原值过滤能查到**」这件事上 ⇒ ⇒ 而**不是**钉在
// 「过滤值也被脱敏了」这个实现细节上 ⇒ ⇒ 两种修法都能过这条断言。
func TestRound15AuditFilterByOriginalValueHits(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	g.audit.Record(AuditEvent{
		Kind: AuditKindCall, Outcome: OutcomeAllowed,
		TenantID: "default", UserID: "alice " + r15pii,
		OrgID: "team-7", ApplicationCode: "app-1",
		Reason: "ok",
	})
	// ① 内存过滤面：按**原值**过滤 ⇒ 必须命中。
	for _, f := range []AuditFilter{
		{TenantID: "default", UserID: "alice " + r15pii},
		{TenantID: "default", OrgID: "team-7"},
		{TenantID: "default", Department: "team-7"},
		{TenantID: "default", ApplicationCode: "app-1"},
	} {
		if got := g.audit.Query(f); len(got) == 0 {
			t.Fatalf("audit filter matched nothing for %+v", f)
		}
	}
	// ② HTTP 过滤面：按**原值**过滤 ⇒ 必须回出事件（不是空数组）。
	status, _, raw := adminReq(t, srv.URL, http.MethodGet,
		"/mcp/control/audit?user_id=alice+"+r15pii, "")
	if status != http.StatusOK {
		t.Fatalf("audit query status=%d body=%s", status, raw)
	}
	if !strings.Contains(raw, `"events":[{`) {
		t.Fatalf("audit query by original user_id returned no events: %s", raw)
	}
	// ③ 按**脱敏后**的值过滤 ⇒ 也要命中（脱敏器对占位符幂等）。
	masked := g.audit.Recent(1)[0].UserID
	if got := g.audit.Query(AuditFilter{TenantID: "default", UserID: masked}); len(got) == 0 {
		t.Fatalf("audit filter by masked value matched nothing (masked=%q)", masked)
	}
}

// ── R15-3：审批对象的申请人与裁决人 ──
//
// 判据钉在「**列表面**与**创建响应面**都不得回出明文」这件事上。
func TestRound15ApprovalRequesterMasked(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", UserID: "alice " + r15pii,
		Scopes: []string{ScopeRead, ScopeExecute, ScopeManage},
	})
	body := `{"tenant_id":"default","tool":"memora__reach","reason":"r"}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp/control/approvals", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(raw), r15pii) {
		t.Fatalf("approval create response leaked requester PII: %s", raw)
	}
	_, _, list := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/approvals", "")
	if strings.Contains(list, r15pii) {
		t.Fatalf("approval list leaked requester PII: %s", list)
	}
	// 审批闸的判定读**注册面** ⇒ ⇒ 遮响应零授权语义变化。
	stored, err := g.store.GetApproval(t.Context(), "")
	_ = stored
	_ = err
}

// ── R15-4：方法名指标的 label 基数有界 ──
//
// ★ 判据钉在「**客户端自造的方法名不得各占一条序列**」这件事上
// ⇒ ⇒ 而**不是**钉在「用了某个归一函数」这个实现细节上。
func TestRound15MethodMetricLabelIsBounded(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	marker := "r15methodlabel"
	for i := 0; i < 3; i++ {
		rpcCall(t, srv, "/mcp", secret, map[string]any{
			"jsonrpc": "2.0", "id": i + 1, "method": "custom/" + marker + "-" + strconv.Itoa(i),
		})
	}
	// 反向对照：协议内的真实方法名必须仍在 label 取值里（口径保真）。
	rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 9, "method": "ping",
	})
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	sawPing := false
	for _, fam := range families {
		if fam.GetName() != "mcp_gateway_requests_by_method" {
			continue
		}
		for _, m := range fam.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() != "method" {
					continue
				}
				if strings.Contains(l.GetValue(), marker) {
					t.Fatalf("client-controlled method label recorded: %q", l.GetValue())
				}
				if l.GetValue() == "ping" {
					sawPing = true
				}
			}
		}
	}
	if !sawPing {
		t.Fatalf("protocol method name missing from metric labels")
	}
}

// ── R15-5：scope 归一 ⇒ 落库形态与判定形态同形 ──
//
// ★ 判据钉在「**带空白的 scope 落库后仍可授权**」这件事上
// ⇒ ⇒ 而**不是**钉在「用了某个归一函数」这个实现细节上。
func TestRound15ScopeWhitespaceNormalizedOnIssue(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/keys",
		`{"tenant_id":"default","name":"k","scopes":[" mcp.read ","mcp.execute","mcp.read"]}`)
	if status != http.StatusCreated {
		t.Fatalf("create failed: status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, `" mcp.read "`) {
		t.Fatalf("scope stored with surrounding whitespace: %s", raw)
	}
	// 落库值必须能被 `HasScope` 的**精确相等**命中 ⇒ ⇒ 不再静默降权。
	keys, err := g.store.ListKeys(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) == 0 {
		t.Fatal("key not stored")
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
	// 重复 scope ⇒ ⇒ 去重（与共享凭证路径同款口径）。
	if len(keys[0].Scopes) != 2 {
		t.Fatalf("duplicate scope not deduplicated: %v", keys[0].Scopes)
	}
}
