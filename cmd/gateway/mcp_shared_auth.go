package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/mcp"
)

// mcpSharedCredentialVerifier adapts the gateway's authoritative API-key
// verifier to the narrow mcp.SharedCredentialVerifier contract.
type mcpSharedCredentialVerifier struct {
	verifier *authentication.KeyVerifier
}

func newMCPSharedCredentialVerifier(verifier *authentication.KeyVerifier) mcp.SharedCredentialVerifier {
	if verifier == nil {
		return nil
	}
	return &mcpSharedCredentialVerifier{verifier: verifier}
}

func (a *mcpSharedCredentialVerifier) Verify(ctx context.Context, rawKey string) (*mcp.SharedCredential, error) {
	if a == nil || a.verifier == nil {
		return nil, errors.New("mcp shared credential verifier is not configured")
	}
	info, err := a.verifier.Verify(ctx, rawKey)
	if err != nil {
		return nil, err
	}
	if info == nil || !info.StatusValid() {
		return nil, nil
	}
	// KeyVerifier validates expiry in its DB/store path. Keep the adapter
	// defensive for callers that supply a stale KeyInfo directly.
	if info.ExpiresAt != nil && !time.Now().Before(*info.ExpiresAt) {
		return nil, nil
	}
	return sharedCredentialFromKeyInfo(info), nil
}

// sharedCredentialFromKeyInfo projects only the identity and MCP capabilities
// needed by the MCP gateway. It deliberately drops unrelated session
// capabilities so a model API key cannot gain MCP access accidentally.
func sharedCredentialFromKeyInfo(info *authentication.KeyInfo) *mcp.SharedCredential {
	if info == nil {
		return nil
	}
	userID := ""
	if info.OwnerUser != nil {
		userID = strings.TrimSpace(*info.OwnerUser)
	}
	clientProfile := ""
	if info.DefaultClientProfile != nil {
		clientProfile = strings.TrimSpace(*info.DefaultClientProfile)
	}
	orgID := ""
	if info.TeamID != nil {
		// Team IDs are numeric in authentication.KeyInfo. Decimal formatting is
		// stable across processes and matches the string-based MCP OrgID field.
		orgID = strconv.FormatInt(*info.TeamID, 10)
	}
	return &mcp.SharedCredential{
		ID:                   strconv.Itoa(info.ID),
		TenantID:             info.TenantID,
		OrgID:                orgID,
		UserID:               userID,
		ApplicationCode:      info.ApplicationCode,
		ClientProfile:        clientProfile,
		DefaultClientProfile: clientProfile,
		Scopes:               mcpScopesFromCapabilities(info.Capabilities),
		ExpiresAt:            info.ExpiresAt,
		Status:               info.Status,
	}
}

func mcpScopesFromCapabilities(capabilities []string) []string {
	allowed := make(map[string]struct{}, len(mcp.ControlScopes()))
	for _, scope := range mcp.ControlScopes() {
		allowed[scope] = struct{}{}
	}
	out := make([]string, 0, len(capabilities))
	seen := make(map[string]struct{}, len(capabilities))
	for _, capability := range capabilities {
		capability = strings.TrimSpace(capability)
		if _, ok := allowed[capability]; !ok {
			continue
		}
		if _, ok := seen[capability]; ok {
			continue
		}
		seen[capability] = struct{}{}
		out = append(out, capability)
	}
	return out
}
