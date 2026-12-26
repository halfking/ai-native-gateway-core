package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

// 第十四轮批判式审计回归用例（R14-1..R14-5 ＋ 本轮补漏：嵌套 Detail 键名、键名撞名、指标 tool label）。

const r14pii = "r14regress" + "@" + "example.com"

func TestRound14UnknownScopeRejectedOnIssue(t *testing.T) {
	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/keys",
		`{"name":"k","scopes":["mcp.read","mcp.weird/`+r14pii+`"]}`)
	if status != http.StatusBadRequest || !strings.Contains(raw, "unknown scope") {
		t.Fatalf("unknown scope accepted: status=%d body=%s", status, raw)
	}
	_, _, list := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/keys", "")
	if strings.Contains(list, "mcp.weird") {
		t.Fatalf("unknown scope stored: %s", list)
	}
}

func TestRound14ControlPlaneCanIssueWriteScope(t *testing.T) {
	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/keys",
		`{"tenant_id":"default","scopes":["mcp.read","mcp.write"]}`)
	if status != http.StatusCreated || !strings.Contains(raw, "mcp.write") {
		t.Fatalf("mcp.write not issuable: status=%d body=%s", status, raw)
	}
}

func TestRound14SharedScopesKeepWriteScope(t *testing.T) {
	got := normalizeSharedScopes([]string{ScopeRead, ScopeMCPWrite, "session.audit"})
	if len(got) != 2 || got[0] != ScopeRead || got[1] != ScopeMCPWrite {
		t.Fatalf("normalizeSharedScopes dropped or kept wrong scopes: %v", got)
	}
	for _, s := range ControlScopes() {
		if s == ScopeMCPWrite {
			t.Fatalf("mcp.write must not be advertised in ControlScopes()")
		}
	}
}

func TestRound14AuditIdentityDimensionsMasked(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/audit.ndjson"
	audit, err := NewAuditLog(200, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = audit.Close() }()
	g, srv := newTestGateway(t, nil, func(c *Config) { c.Audit = audit })
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", UserID: "alice " + r14pii, OrgID: "team " + r14pii,
		AgentID: "agent " + r14pii, Scopes: []string{ScopeRead, ScopeExecute},
	})
	rpcCall(t, srv, "/mcp", secret, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	_ = audit.Close()
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawBytes), r14pii) {
		t.Fatalf("identity dimension PII persisted to NDJSON: %s", rawBytes)
	}
	for _, ev := range g.audit.Recent(20) {
		b, _ := json.Marshal(ev)
		if strings.Contains(string(b), r14pii) {
			t.Fatalf("identity dimension PII in audit ring: %s", b)
		}
	}
}

func TestRound14ControlPlaneIdentityDimensionsMasked(t *testing.T) {
	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/keys",
		`{"tenant_id":"default","scopes":["mcp.read"],"user_id":"alice `+r14pii+`","org_id":"team `+r14pii+`"}`)
	if status != http.StatusCreated || strings.Contains(raw, r14pii) {
		t.Fatalf("create response leaked identity PII: status=%d body=%s", status, raw)
	}
	_, _, list := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/keys", "")
	if strings.Contains(list, r14pii) {
		t.Fatalf("list response leaked identity PII: %s", list)
	}
}

func TestRound14AuditDetailKeyNamesMaskedAtEveryLevel(t *testing.T) {
	g, _ := newTestGateway(t, nil)
	g.audit.Record(AuditEvent{
		Kind: AuditKindAdmin, Outcome: OutcomeAllowed, Reason: "x",
		Detail: map[string]any{
			r14pii:           "top",
			"meta":           map[string]any{r14pii: "v-" + r14pii, "deeper": map[string]any{"k-" + r14pii: "d"}},
			"requested_tool": "memora__reach",
		},
	})
	evs := g.audit.Recent(3)
	b, _ := json.Marshal(evs)
	if strings.Contains(string(b), r14pii) {
		t.Fatalf("detail key name leaked PII: %s", b)
	}
	if !strings.Contains(string(b), "requested_tool") {
		t.Fatalf("contract key name not preserved: %s", b)
	}
}

func TestRound14AuditDetailKeyCollisionKeepsBothValues(t *testing.T) {
	g, _ := newTestGateway(t, nil)
	g.audit.Record(AuditEvent{
		Kind: AuditKindAdmin, Outcome: OutcomeAllowed, Reason: "x",
		Detail: map[string]any{
			"alice@example.com": "v1",
			"bob@example.com":   "v2",
			"meta": map[string]any{
				"carol@example.com": "v3",
				"dave@example.com":  "v4",
			},
		},
	})
	ev := g.audit.Recent(1)[0]
	if len(ev.Detail) != 3 {
		t.Fatalf("top-level collision dropped a value: %v", ev.Detail)
	}
	nested, _ := ev.Detail["meta"].(map[string]any)
	if len(nested) != 2 {
		t.Fatalf("nested collision dropped a value: %v", ev.Detail)
	}
	b, _ := json.Marshal(ev.Detail)
	for _, v := range []string{"v1", "v2", "v3", "v4"} {
		if !strings.Contains(string(b), v) {
			t.Fatalf("value %s lost: %s", v, b)
		}
	}
}

func TestRound14MetricsToolLabelIsBounded(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "reach", "description": "d"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	_ = g.store.PutTool(context.Background(), Tool{
		Name: "memora__reach", RawName: "reach", Adapter: "memora",
		TenantID: "default", Visibility: VisibilityPublic, Enabled: true,
	})
	marker := "r14metriclabel"
	for i := 0; i < 3; i++ {
		name := "memora__reach-" + marker + "-" + strconv.Itoa(i)
		rpcCall(t, srv, "/mcp", secret, map[string]any{
			"jsonrpc": "2.0", "id": i + 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": map[string]any{}},
		})
	}
	rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 9, "method": "tools/call",
		"params": map[string]any{"name": "memora__reach", "arguments": map[string]any{}},
	})
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	registered := false
	for _, fam := range families {
		if fam.GetName() != "mcp_gateway_tool_calls_total" && fam.GetName() != "mcp_gateway_tool_call_latency_seconds" {
			continue
		}
		for _, m := range fam.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() != "tool" {
					continue
				}
				if strings.Contains(l.GetValue(), marker) {
					t.Fatalf("client-controlled tool label recorded: %s=%q", fam.GetName(), l.GetValue())
				}
				if l.GetValue() == "memora__reach" {
					registered = true
				}
			}
		}
	}
	if !registered {
		t.Fatalf("registered tool name missing from metric labels")
	}
}
