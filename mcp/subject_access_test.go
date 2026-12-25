package mcp

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSubjectAccessRestrictsDiscoveryAndCalls(t *testing.T) {
	ctx := context.Background()
	verifier := &sharedCredentialVerifierStub{credential: &SharedCredential{ID: "51", TenantID: "acme", OrgID: "99", UserID: "ana"}}
	gateway := newSharedAuthGateway(t, verifier)
	req := sharedAuthRequest("example")
	if _, err := gateway.authenticate(ctx, req); err == nil {
		t.Fatal("ordinary model key acquired MCP access")
	}
	gateway.SetSubjectAccess(func(_ context.Context, c *SharedCredential) error {
		c.OrgID = "7"
		c.SubjectUserID = 33
		c.Scopes = []string{ScopeRead, ScopeExecute}
		c.BlockedServices = []string{"restricted", "@local"}
		return nil
	})
	id, err := gateway.authenticate(ctx, req)
	if err != nil || id.OrgID != "7" || id.SubjectUserID != 33 || !id.HasScope(ScopeExecute) || id.HasScope(ScopeAdmin) {
		t.Fatalf("identity: %+v, %v", id, err)
	}
	if serviceVisible(&Adapter{Name: "restricted"}, id) || !serviceVisible(&Adapter{Name: "public"}, id) {
		t.Fatal("specific block is not exact")
	}
	if serviceVisible(&Adapter{Name: "public", DeniedUsers: []string{"ana"}}, id) {
		t.Fatal("adapter policy bypassed")
	}
	if _, _, status := gateway.handleLocalToolCall(ctx, id, req, LocalTool{Name: "local"}, nil); status != 403 {
		t.Fatalf("local blocked status = %v", status)
	}
	id.BlockedServices = []string{"*"}
	if serviceVisible(&Adapter{Name: "other"}, id) {
		t.Fatal("all services must be blocked")
	}
	if len(verifier.credential.Scopes) != 0 || verifier.credential.OrgID != "99" {
		t.Fatal("mutated verifier cache")
	}
	gateway.SetSubjectAccess(func(context.Context, *SharedCredential) error { return errors.New("lookup unavailable") })
	if _, err := gateway.authenticate(ctx, req); err == nil {
		t.Fatal("lookup failure allowed request")
	}
}

func TestTerminalMCPRecorder(t *testing.T) {
	audit, err := NewAuditLog(1, "")
	if err != nil {
		t.Fatal(err)
	}
	var calls []AuditEvent
	audit.SetCallRecorder(func(e AuditEvent) { _ = audit.Recent(1); calls = append(calls, e) })
	for _, kind := range []string{AuditKindAuthz, AuditKindUpstream, AuditKindCall} {
		audit.Record(AuditEvent{Kind: kind, Method: "tools/call", Outcome: OutcomeDenied})
	}
	audit.Record(AuditEvent{Kind: AuditKindCall, Method: "tools/list"})
	audit.Record(auditEventForIdentity(&Identity{SubjectUserID: 42}, AuditEvent{Kind: AuditKindCall, Method: "tools/call", Outcome: OutcomeAllowed}))
	if len(calls) != 2 || calls[0].Outcome != OutcomeDenied || calls[1].SubjectUserID != 42 || calls[1].At.IsZero() {
		t.Fatalf("calls=%+v", calls)
	}
}

func TestMCPToolResultAccounting(t *testing.T) {
	for _, tc := range []struct{ body, outcome string }{{`{"isError":true}`, OutcomeError}, {`{"isError":false}`, OutcomeAllowed}, {`{}`, OutcomeAllowed}} {
		if got := toolResultOutcome([]byte(tc.body)); got != tc.outcome {
			t.Errorf("response %s: %s", tc.body, got)
		}
	}
}

func TestSubjectHeaderOnlyDeniedAudit(t *testing.T) {
	g := newSharedAuthGateway(t, &sharedCredentialVerifierStub{credential: &SharedCredential{ID: "51", TenantID: "acme", UserID: "ana", Scopes: []string{ScopeRead}}})
	var recorded []AuditEvent
	g.audit.SetCallRecorder(func(e AuditEvent) { recorded = append(recorded, e) })
	r := httptest.NewRequest("POST", "http://example.test/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"tools/call","id":1}`))
	r.Header.Set("Mcp-Name", "catalog__lookup")
	r.Header.Set("Authorization", "Bearer example")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	g.HandleMCP(w, r)
	if len(recorded) != 1 || recorded[0].Tool != "catalog__lookup" || recorded[0].Outcome != OutcomeDenied {
		t.Errorf("denied tool header not counted: status=%d events=%+v", w.Code, recorded)
	}
}
