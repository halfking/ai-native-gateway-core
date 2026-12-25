package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

type walletPatch struct {
	BalanceCredits     *int64          `json:"balance_credits"`
	TopupCredits       *int64          `json:"topup_credits"`
	IdempotencyKey     string          `json:"idempotency_key"`
	CreditLimitCredits json.RawMessage `json:"credit_limit_credits"`
	CreditPolicy       *string         `json:"credit_policy"`

	limit     *int64
	keepLimit bool
}

var walletReceipt = regexp.MustCompile(`^[A-Za-z0-9_-]{8,96}$`)

func (p walletPatch) changesBalance() bool { return p.TopupCredits != nil || p.BalanceCredits != nil }

func (p *walletPatch) validate() error {
	var err error
	p.limit, _, p.keepLimit, err = parseCreditLimit(p.CreditLimitCredits)
	if err != nil {
		return err
	}
	if p.limit != nil && *p.limit < 0 {
		return errors.New("credit limit must be nonnegative")
	}
	if p.CreditPolicy != nil && *p.CreditPolicy != "warn" && *p.CreditPolicy != "block" {
		return errors.New("credit_policy must be 'warn' or 'block'")
	}
	if p.TopupCredits == nil {
		if p.IdempotencyKey != "" {
			return errors.New("idempotency_key requires topup_credits")
		}
		return nil
	}
	if *p.TopupCredits <= 0 || !walletReceipt.MatchString(p.IdempotencyKey) {
		return errors.New("topup_credits must be positive and requires an idempotency_key (8-96 letters, digits, _ or -)")
	}
	// A replay must never reapply an old policy or reset the current balance.
	if p.BalanceCredits != nil || p.CreditPolicy != nil || len(p.CreditLimitCredits) != 0 {
		return errors.New("submit topup_credits separately from balance and policy changes")
	}
	return nil
}

// Only the three fixed handler scopes select SQL identifiers. Keys are bound parameters.
type walletTarget struct {
	scope                string
	key                  any
	table, where, ensure string
}

func (h *Handler) serveWallet(w http.ResponseWriter, r *http.Request, a walletTarget) {
	var p walletPatch
	if r.Method != http.MethodGet {
		if err := readJSON(r, &p); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
			return
		}
		if err := p.validate(); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		if a.scope == "tenant" && p.changesBalance() && !IsSuperAdminOrLegacy(r) {
			respPkg.WriteJSONError(w, http.StatusForbidden, "platform administrator required for tenant balance changes", nil)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	db := h.policyDB()
	var precheck string
	switch a.scope {
	case "tenant":
		a.table, a.where = "tenant_credit_wallets", " WHERE tenant_id = $1"
		precheck = "SELECT EXISTS(SELECT 1 FROM tenants WHERE code = $1)"
		a.ensure = `INSERT INTO tenant_credit_wallets (tenant_id, balance_credits, credit_limit_credits, credit_policy)
			SELECT code, 0, NULL, 'warn' FROM tenants WHERE code = $1 ON CONFLICT (tenant_id) DO NOTHING`
	case "org":
		a.table, a.where = "org_credit_wallets", " WHERE org_id = $1"
		precheck = "SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1)"
		a.ensure = `INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
			SELECT id, tenant_id, 0, NULL, 'warn' FROM organizations WHERE id = $1 ON CONFLICT (org_id) DO NOTHING`
	case "user":
		a.table, a.where = "user_credit_wallets", " WHERE user_id = $1"
		a.ensure = `INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
			SELECT id, tenant_id, 0, NULL, 'warn' FROM users WHERE id = $1 ON CONFLICT (user_id) DO NOTHING`
	default:
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid wallet scope", nil)
		return
	}
	if r.Method == http.MethodGet && a.scope == "tenant" {
		// Creating a tenant need not fund it. Read the same initial values
		// as PATCH would insert, without writing or masking a missing tenant.
		var wallet orgWalletInfo
		err := db.QueryRow(ctx, `SELECT COALESCE(w.balance_credits,0), w.credit_limit_credits, COALESCE(w.credit_policy,'warn')
			FROM tenants t LEFT JOIN tenant_credit_wallets w ON w.tenant_id=t.code WHERE t.code=$1`, a.key).
			Scan(&wallet.BalanceCredits, &wallet.CreditLimitCredits, &wallet.CreditPolicy)
		if err != nil {
			writeLookupErr(w, "tenant not found", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"wallet": wallet})
		return
	}
	if !a.checkWalletTarget(ctx, db, w, precheck) {
		return
	}

	var wallet orgWalletInfo
	var err error
	if r.Method == http.MethodGet {
		wallet, err = a.read(ctx, db)
	} else {
		wallet, err = a.patch(ctx, db, r, p)
	}
	switch {
	case err == nil:
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"wallet": wallet})
	case errors.Is(err, pgx.ErrNoRows):
		respPkg.WriteJSONError(w, http.StatusNotFound, a.scope+" wallet not found", nil)
	case errors.Is(err, errWalletScope):
		respPkg.WriteJSONError(w, http.StatusForbidden, err.Error(), nil)
	case errors.Is(err, errWalletOverflow):
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
	case errors.Is(err, errWalletBalanceConflict), errors.Is(err, errWalletReceiptConflict):
		respPkg.WriteJSONError(w, http.StatusConflict, err.Error(), nil)
	default:
		writeInternalWriteErr(w, a.scope+" wallet operation failed", err)
	}
}

func (a walletTarget) checkWalletTarget(ctx context.Context, db orgPolicyDB, w http.ResponseWriter, precheck string) bool {
	if precheck != "" {
		var exists bool
		if err := db.QueryRow(ctx, precheck, a.key).Scan(&exists); err != nil {
			writeInternalErr(w, a.scope+" precheck failed", err)
			return false
		}
		if !exists {
			respPkg.WriteJSONError(w, http.StatusNotFound, a.scope+" not found", nil)
			return false
		}
	}

	return true
}

func (a walletTarget) read(ctx context.Context, db orgPolicyDB) (orgWalletInfo, error) {
	var balance int64
	wallet := orgWalletInfo{BalanceCredits: &balance}
	err := db.QueryRow(ctx, "SELECT COALESCE(balance_credits, 0), credit_limit_credits, COALESCE(credit_policy, 'warn') FROM "+a.table+a.where, a.key).
		Scan(&balance, &wallet.CreditLimitCredits, &wallet.CreditPolicy)
	return wallet, err
}

func (a walletTarget) patch(ctx context.Context, db orgPolicyDB, r *http.Request, p walletPatch) (orgWalletInfo, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return orgWalletInfo{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := a.checkScope(ctx, tx, r); err != nil {
		return orgWalletInfo{}, err
	}
	// The initial balance must be zero so the first deposit is also posted.
	if _, err := tx.Exec(ctx, a.ensure, a.key); err != nil {
		return orgWalletInfo{}, err
	}
	if p.changesBalance() {
		if err := a.postBalance(ctx, tx, p, walletOperator(r)); err != nil {
			return orgWalletInfo{}, err
		}
	}
	update := "UPDATE " + a.table + " SET "
	if p.CreditPolicy != nil {
		if _, err := tx.Exec(ctx, update+"credit_policy = $2, updated_at = now()"+a.where, a.key, *p.CreditPolicy); err != nil {
			return orgWalletInfo{}, err
		}
	}
	if !p.keepLimit {
		if p.limit == nil {
			_, err = tx.Exec(ctx, update+"credit_limit_credits = NULL, updated_at = now()"+a.where, a.key)
		} else {
			_, err = tx.Exec(ctx, update+"credit_limit_credits = $2, updated_at = now()"+a.where, a.key, *p.limit)
		}
		if err != nil {
			return orgWalletInfo{}, err
		}
	}
	wallet, err := a.read(ctx, tx)
	if err != nil {
		return orgWalletInfo{}, err
	}
	return wallet, tx.Commit(ctx)
}

var errWalletScope = errors.New("wallet is outside the current administrator's scope")

// Recheck mutable membership while taking shared locks, so a concurrent transfer
// cannot let an org administrator change a former member's balance.
func (a walletTarget) checkScope(ctx context.Context, tx pgx.Tx, r *http.Request) error {
	auth := GetAuthContext(r)
	if auth != nil && auth.IsJWT {
		if err := verifyDirectoryActor(ctx, tx, auth, true); err != nil {
			return err
		}
	}
	if IsSuperAdminOrLegacy(r) {
		return nil
	}
	if auth == nil {
		return errWalletScope
	}
	var ok bool
	var err error
	switch {
	case auth.HasRole(RoleTenantAdmin) && a.scope == "tenant":
		ok = auth.TenantID == a.key
	case auth.HasRole(RoleTenantAdmin) && a.scope == "org":
		err = tx.QueryRow(ctx, "SELECT tenant_id = $2 FROM organizations WHERE id = $1 FOR SHARE", a.key, auth.TenantID).Scan(&ok)
	case auth.HasRole(RoleTenantAdmin) && a.scope == "user":
		err = tx.QueryRow(ctx, `SELECT tenant_id = $2 AND role IN ('user', 'org_admin')
			AND NOT (COALESCE(roles, '{}') && ARRAY['tenant_admin','super_admin','admin_key'])
			FROM users WHERE id = $1 FOR SHARE`, a.key, auth.TenantID).Scan(&ok)
	case auth.HasRole(RoleOrgAdmin) && a.scope == "user":
		err = tx.QueryRow(ctx, `SELECT u.tenant_id = $2 AND actor.tenant_id = $2 AND u.role = 'user'
			AND NOT (COALESCE(u.roles, '{}') && ARRAY['org_admin','tenant_admin','super_admin','admin_key'])
			AND u.org_id IS NOT NULL AND u.org_id = actor.org_id
			FROM users u, users actor WHERE u.id = $1 AND actor.id = $3 FOR SHARE`, a.key, auth.TenantID, auth.UserID).Scan(&ok)
	}
	if err != nil {
		return err
	}
	if !ok {
		return errWalletScope
	}
	return nil
}
