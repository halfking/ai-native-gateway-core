package admin

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/pkg/identity"
	"github.com/kaixuan/llm-gateway-go/pkg/identity/shadow"
)

// resolveSharedPrincipal checks the canonical link and the Gateway account
// afresh for each request. Foreign IDs, names and roles never select an account
// or grant permissions beyond that account's current local role.
func resolveSharedPrincipal(ctx context.Context, pool *pgxpool.Pool, verified *identity.Principal) (*identity.Principal, error) {
	if pool == nil || verified == nil || verified.Source != "multi_issuer" {
		return nil, identity.ErrInvalidToken
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	binding, err := shadow.NewDAO(identity.ShadowDatabase()).ResolveProvider(ctx, verified.Issuer, verified.Subject, verified.TenantID, "llm-gateway")
	if err != nil {
		return nil, identity.ErrInvalidToken
	}
	id, err := strconv.Atoi(binding.Subject)
	if err != nil || id <= 0 || strconv.Itoa(id) != binding.Subject {
		return nil, identity.ErrInvalidToken
	}
	resolved := *verified
	var localRole string
	var localRoles []string
	err = withTenantTx(ctx, pool, verified.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT username, role, COALESCE(roles,'{}'), must_change_password
FROM users WHERE id = $1 AND tenant_id = $2 AND enabled = true`, id, verified.TenantID).
			Scan(&resolved.Username, &localRole, &localRoles, &resolved.MustChangePassword)
	})
	if err != nil || strings.TrimSpace(resolved.Username) == "" {
		return nil, identity.ErrInvalidToken
	}
	// Both the token and the local account cap this request. Never forward
	// unrelated foreign claims (including the machine-only admin_key role).
	if roleLevel[localRole] == 0 || roleLevel[verified.Role] == 0 {
		return nil, identity.ErrInvalidToken
	}
	local := (&AuthContext{Roles: effectiveLoginRoles(localRole, localRoles)}).EffectiveTopRole()
	signed := (&AuthContext{Roles: effectiveLoginRoles(verified.Role, verified.Roles)}).EffectiveTopRole()
	resolved.Role = signed
	if roleLevel[local] < roleLevel[signed] {
		resolved.Role = local
	}
	resolved.Roles = []string{resolved.Role}
	resolved.UserID = id
	resolved.CanonicalUserID = binding.CanonicalUserID
	return &resolved, nil
}
