package admin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

type actorReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// A signed role is an upper bound. Re-read local grants for scoped operations
// so that demotion, suspension and removing a member take effect immediately.
func verifyDirectoryActor(ctx context.Context, db actorReader, a *AuthContext, lock bool) error {
	if a == nil || a.UserID <= 0 {
		return errWalletScope
	}
	var role string
	var roles []string
	query := `SELECT role,COALESCE(roles,'{}') FROM users
  WHERE id=$1 AND username=$2 AND tenant_id=$3 AND enabled`
	if lock {
		query += " FOR SHARE"
	}
	err := db.QueryRow(ctx, query, a.UserID, a.Username, a.TenantID).Scan(&role, &roles)
	if errors.Is(err, pgx.ErrNoRows) {
		return errWalletScope
	}
	if err != nil {
		return err
	}
	current := &AuthContext{Role: role, Roles: effectiveLoginRoles(role, roles)}
	if a.CanonicalUserID != "" {
		// Shared identities may have a lower signed ceiling than their
		// directory role; the local record need not list that lower role.
		if roleLevel[role] == 0 || roleLevel[a.Role] == 0 || roleLevel[a.Role] > roleLevel[current.EffectiveTopRole()] {
			return errWalletScope
		}
		return nil
	}
	for _, claimed := range effectiveLoginRoles(a.Role, a.Roles) {
		if !current.HasRole(claimed) {
			return errWalletScope
		}
	}
	return nil
}

func currentScopeActor(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) bool {
	a := GetAuthContext(r)
	if db == nil || a == nil || !a.IsJWT {
		return true
	}
	path := r.URL.Path
	relevant := false
	for _, prefix := range []string{"/api/users", "/api/admin/users", "/api/admin/tenants", "/api/admin/orgs", "/api/admin/billing", "/api/admin/ledger", "/api/admin/session-analytics"} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			relevant = true
			break
		}
	}
	if !relevant {
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	// A read-only deployment must not need UPDATE rights to validate a JWT.
	err := withTenantTx(ctx, db, a.TenantID, func(tx pgx.Tx) error {
		return verifyDirectoryActor(ctx, tx, a, false)
	})
	if err != nil {
		if errors.Is(err, errWalletScope) {
			respPkg.WriteJSONError(w, http.StatusForbidden, "account or permissions changed; please sign in again", nil)
		} else {
			writeInternalErr(w, "verify current account", err)
		}
		return false
	}
	return true
}

// Mutations hold the directory read lock on the caller until commit. The
// target is then resolved and locked inside the same transaction.
func (h *Handler) beginDirectoryChange(ctx context.Context, w http.ResponseWriter, auth *AuthContext) (pgx.Tx, bool) {
	if auth == nil {
		respPkg.WriteJSONError(w, http.StatusForbidden, "administrator required", nil)
		return nil, false
	}
	tx, err := h.policyDB().Begin(ctx)
	if err != nil {
		writeInternalWriteErr(w, "begin directory change", err)
		return nil, false
	}
	if auth.IsJWT {
		if err := verifyDirectoryActor(ctx, tx, auth, true); err != nil {
			_ = tx.Rollback(ctx)
			if errors.Is(err, errWalletScope) {
				respPkg.WriteJSONError(w, http.StatusForbidden, "account or permissions changed; please sign in again", nil)
			} else {
				writeInternalErr(w, "verify current account", err)
			}
			return nil, false
		}
	}
	return tx, true
}
