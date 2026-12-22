package main

import (
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
)

func TestSharedCredentialFromKeyInfoMapsMCPIdentity(t *testing.T) {
	expires := time.Now().Add(time.Hour)
	owner := "user-a"
	profile := "workload-prod"
	info := &authentication.KeyInfo{
		ID:                   42,
		TenantID:             "tenant-a",
		OwnerUser:            &owner,
		TeamID:               int64ptr(17),
		ApplicationCode:      "codex",
		DefaultClientProfile: &profile,
		Capabilities: []string{
			"mcp.read", "mcp.execute", "mcp.admin", "mcp.register", "mcp.manage", "mcp.analyze", "mcp.topology",
			"session.audit", "mcp.unknown",
		},
		ExpiresAt: &expires,
	}

	credential := sharedCredentialFromKeyInfo(info)
	if credential == nil {
		t.Fatal("shared credential is nil")
	}
	if credential.ID != "42" || credential.TenantID != "tenant-a" || credential.UserID != "user-a" || credential.OrgID != "17" {
		t.Fatalf("identity dimensions = %#v", credential)
	}
	if credential.ApplicationCode != "codex" || credential.ClientProfile != "workload-prod" || credential.DefaultClientProfile != "workload-prod" {
		t.Fatalf("workload identity = %#v", credential)
	}
	want := []string{"mcp.read", "mcp.execute", "mcp.admin", "mcp.register", "mcp.manage", "mcp.analyze", "mcp.topology"}
	if !sameStrings(credential.Scopes, want) {
		t.Fatalf("scopes = %v, want %v", credential.Scopes, want)
	}
	if credential.ExpiresAt != &expires {
		t.Fatalf("expires_at pointer was not preserved")
	}
}

func TestSharedCredentialFromKeyInfoRejectsNil(t *testing.T) {
	if got := sharedCredentialFromKeyInfo(nil); got != nil {
		t.Fatalf("nil KeyInfo mapped to %#v", got)
	}
}

func int64ptr(value int64) *int64 { return &value }

func sameStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
