package mcp

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

type sharedCredentialVerifierStub struct {
	credential *SharedCredential
	err        error
	calls      int
}

func (s *sharedCredentialVerifierStub) Verify(_ context.Context, _ string) (*SharedCredential, error) {
	s.calls++
	return s.credential, s.err
}

func newSharedAuthGateway(t *testing.T, verifier SharedCredentialVerifier) *Gateway {
	t.Helper()
	g, err := NewGateway(Config{
		AdminToken:               "admin-token",
		DefaultTenantID:          "default",
		SharedCredentialVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("new gateway: %v", err)
	}
	return g
}

func sharedAuthRequest(token string) *http.Request {
	r, _ := http.NewRequest(http.MethodPost, "http://example.test/mcp", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	return r
}

func TestSharedCredentialAuthenticationBuildsIdentityAndRestrictions(t *testing.T) {
	expires := time.Now().Add(time.Hour)
	verifier := &sharedCredentialVerifierStub{credential: &SharedCredential{
		ID:               "42",
		TenantID:         "tenant-a",
		OrgID:            "17",
		UserID:           "user-a",
		ApplicationCode:  "codex",
		ClientProfile:    "workload-prod",
		Scopes:           []string{ScopeRead, ScopeExecute, ScopeManage},
		AllowedTools:     []string{"memory__*"},
		DeniedTools:      []string{"memory__delete"},
		AllowedAdapters:  []string{"memory"},
		Bindings:         map[string]bool{"memory": true},
		ToolAllowEnforce: true,
		ExpiresAt:        &expires,
	}}
	g := newSharedAuthGateway(t, verifier)

	id, err := g.authenticate(context.Background(), sharedAuthRequest("sk-shared-valid"))
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if verifier.calls != 1 {
		t.Fatalf("verifier calls = %d, want 1", verifier.calls)
	}
	if id.KeyID != "42" || id.TenantID != "tenant-a" || id.OrgID != "17" || id.UserID != "user-a" {
		t.Fatalf("identity dimensions = %#v", id)
	}
	if id.ApplicationCode != "codex" || id.ClientProfile != "workload-prod" {
		t.Fatalf("identity workload fields = %#v", id)
	}
	if !id.HasScope(ScopeRead) || !id.HasScope(ScopeExecute) || !id.HasScope(ScopeManage) {
		t.Fatalf("identity scopes = %v", id.Scopes)
	}
	if len(id.AllowedTools) != 1 || id.AllowedTools[0] != "memory__*" ||
		len(id.DeniedTools) != 1 || id.DeniedTools[0] != "memory__delete" ||
		len(id.AllowedAdapters) != 1 || id.AllowedAdapters[0] != "memory" ||
		!id.ToolAllowEnforce || !id.Bindings["memory"] {
		t.Fatalf("identity restrictions = %#v", id)
	}
	if id.Record == nil || id.Record.ID != "42" || id.Record.TenantID != "tenant-a" {
		t.Fatalf("identity record = %#v", id.Record)
	}
}

func TestSharedCredentialWithoutMCPCapabilityFailsClosed(t *testing.T) {
	verifier := &sharedCredentialVerifierStub{credential: &SharedCredential{
		ID:       "42",
		TenantID: "tenant-a",
		Scopes:   []string{"chat.completions"},
	}}
	g := newSharedAuthGateway(t, verifier)

	if _, err := g.authenticate(context.Background(), sharedAuthRequest("sk-shared-no-mcp")); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("authenticate error = %v, want ErrUnauthorized", err)
	}
}

func TestSharedCredentialVerifierErrorAndUnknownKeyAreRejected(t *testing.T) {
	tests := []struct {
		name string
		stub *sharedCredentialVerifierStub
	}{
		{name: "verifier error", stub: &sharedCredentialVerifierStub{err: errors.New("database unavailable")}},
		{name: "unknown key", stub: &sharedCredentialVerifierStub{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := newSharedAuthGateway(t, tc.stub)
			if _, err := g.authenticate(context.Background(), sharedAuthRequest("sk-shared-invalid")); !errors.Is(err, ErrUnauthorized) {
				t.Fatalf("authenticate error = %v, want ErrUnauthorized", err)
			}
		})
	}
}

func TestAdminTokenRemainsFullPowerWithSharedVerifier(t *testing.T) {
	verifier := &sharedCredentialVerifierStub{err: errors.New("should not be called")}
	g := newSharedAuthGateway(t, verifier)

	id, err := g.authenticate(context.Background(), sharedAuthRequest("admin-token"))
	if err != nil {
		t.Fatalf("authenticate admin token: %v", err)
	}
	if !id.Admin || !id.HasScope(ScopeAdmin) || !id.HasScope(ScopeTopology) {
		t.Fatalf("admin identity = %#v", id)
	}
	if verifier.calls != 0 {
		t.Fatalf("shared verifier calls = %d, want 0 for admin token", verifier.calls)
	}
}

func TestNoSharedVerifierKeepsLocalLedgerAuthentication(t *testing.T) {
	g := newSharedAuthGateway(t, nil)
	_, secret, err := g.IssueKey(context.Background(), KeySpec{
		TenantID: "tenant-local",
		Scopes:   []string{ScopeRead, ScopeExecute},
	})
	if err != nil {
		t.Fatalf("issue key: %v", err)
	}
	id, err := g.authenticate(context.Background(), sharedAuthRequest(secret))
	if err != nil {
		t.Fatalf("authenticate local ledger key: %v", err)
	}
	if id.TenantID != "tenant-local" || id.KeyID == "" {
		t.Fatalf("local identity = %#v", id)
	}
}
