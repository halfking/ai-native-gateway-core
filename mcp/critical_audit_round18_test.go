package mcp

import (
	"net/url"
	"strings"
	"testing"
)

func TestRound18AuditWorkAndAgent(t *testing.T) {
	t.Setenv(EnvMaskPII, "1")
	g, s := newTestGateway(t, nil)
	const email = "audit@example.com"
	g.audit.Record(AuditEvent{Kind: AuditKindCall, AgentID: email, Work: "job " + email, Tool: "chosen"})
	g.audit.Record(AuditEvent{Kind: AuditKindCall, AgentID: "other", Tool: "excluded"})
	if events := g.audit.Query(AuditFilter{Work: "job " + email}); len(events) != 1 || events[0].Work != "job [REDACTED_EMAIL]" {
		t.Error("direct audit work must be masked and searchable")
	}
	for _, path := range []string{"audit", "audit/export", "analysis"} {
		for _, value := range []string{email, "[REDACTED_EMAIL]"} {
			status, _, body := adminReq(t, s.URL, "GET", "/mcp/control/"+path+"?agent_id="+url.QueryEscape(value), "")
			if status != 200 || !strings.Contains(body, "chosen") || strings.Contains(body, "excluded") || strings.Contains(body, email) {
				t.Errorf("%s agent filter failed, status %d", path, status)
			}
		}
	}
}
