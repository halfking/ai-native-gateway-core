package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/internal/accesspackage"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// access_packages.go — 租户访问套餐与统一套餐定价管理 API（migration 1017）
//
// 路由（super_admin / admin_key）：
//
//	GET    /api/admin/access-packages                          列表
//	POST   /api/admin/access-packages                          创建
//	GET    /api/admin/access-packages/{id}                     详情（含 members/grants/prices）
//	PATCH  /api/admin/access-packages/{id}                     更新
//	DELETE /api/admin/access-packages/{id}                     删除（级联成员/授权/价格）
//	POST   /api/admin/access-packages/{id}/members             添加成员 {member_type, member_id}
//	DELETE /api/admin/access-packages/{id}/members             删除成员
//	POST   /api/admin/access-packages/{id}/grants              新增/更新租户授权
//	DELETE /api/admin/access-packages/{id}/grants              删除租户授权
//	GET    /api/admin/access-packages/{id}/prices              价格列表
//	POST   /api/admin/access-packages/{id}/prices              新增价格
//	DELETE /api/admin/access-packages/{id}/prices/{price_id}   删除价格
//	GET    /api/admin/access-packages/effective?tenant_id=&canonical_id=&provider_id=&credential_id=
//	                                                           访问判定 + 生效单价
//
// 写操作后统一调用 invalidateAccessPackageCaches（Checker.Invalidate ＋
// provider.InvalidateAllCandidateCache）。

const accessPackagesPrefix = "/api/admin/access-packages"

const accessPackageCols = `id, code, name, COALESCE(description, ''), status, visibility,
	base_price_cents, currency, billing_period, included_usd::float8,
	overage_multiplier::float8, effective_from, effective_to, created_at, updated_at`

type accessPackageWire struct {
	ID                int64      `json:"id"`
	Code              string     `json:"code"`
	Name              string     `json:"name"`
	Description       string     `json:"description"`
	Status            string     `json:"status"`
	Visibility        string     `json:"visibility"`
	BasePriceCents    int64      `json:"base_price_cents"`
	Currency          string     `json:"currency"`
	BillingPeriod     string     `json:"billing_period"`
	IncludedUSD       float64    `json:"included_usd"`
	OverageMultiplier float64    `json:"overage_multiplier"`
	EffectiveFrom     *time.Time `json:"effective_from"`
	EffectiveTo       *time.Time `json:"effective_to"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

type accessPackageMemberWire struct {
	PackageID  int64     `json:"package_id"`
	MemberType string    `json:"member_type"`
	MemberID   int64     `json:"member_id"`
	CreatedAt  time.Time `json:"created_at"`
}

type accessPackageGrantWire struct {
	ID         int64      `json:"id"`
	PackageID  int64      `json:"package_id"`
	TenantID   string     `json:"tenant_id"`
	Status     string     `json:"status"`
	ValidFrom  *time.Time `json:"valid_from"`
	ValidUntil *time.Time `json:"valid_until"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type accessPackagePriceWire struct {
	ID                   int64      `json:"id"`
	PackageID            int64      `json:"package_id"`
	Scope                string     `json:"scope"`
	CanonicalID          *int       `json:"canonical_id,omitempty"`
	ProviderID           *int       `json:"provider_id,omitempty"`
	CredentialID         *int       `json:"credential_id,omitempty"`
	PriceInPer1M         *float64   `json:"price_in_per_1m,omitempty"`
	PriceOutPer1M        *float64   `json:"price_out_per_1m,omitempty"`
	CacheReadPricePer1M  *float64   `json:"cache_read_price_per_1m,omitempty"`
	CacheWritePricePer1M *float64   `json:"cache_write_price_per_1m,omitempty"`
	Currency             string     `json:"currency"`
	EffectiveFrom        *time.Time `json:"effective_from"`
	EffectiveTo          *time.Time `json:"effective_to"`
	CreatedAt            time.Time  `json:"created_at"`
}

func scanAccessPackageRow(row interface{ Scan(dest ...any) error }) (accessPackageWire, error) {
	var p accessPackageWire
	err := row.Scan(
		&p.ID, &p.Code, &p.Name, &p.Description, &p.Status, &p.Visibility,
		&p.BasePriceCents, &p.Currency, &p.BillingPeriod, &p.IncludedUSD,
		&p.OverageMultiplier, &p.EffectiveFrom, &p.EffectiveTo, &p.CreatedAt, &p.UpdatedAt,
	)
	return p, err
}

func parseAccessPackageTime(raw *string, field string) (*time.Time, error) {
	if raw == nil {
		return nil, nil
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil, fmt.Errorf("%s must be RFC3339", field)
	}
	utc := t.UTC()
	return &utc, nil
}

func validAccessPackageStatus(s string) bool {
	return s == accesspackage.StatusActive || s == accesspackage.StatusDisabled
}

func validAccessPackageVisibility(s string) bool {
	return s == accesspackage.VisibilityRestricted || s == accesspackage.VisibilityPublic
}

func validBillingPeriod(s string) bool {
	switch s {
	case "monthly", "quarterly", "yearly", "one_time":
		return true
	}
	return false
}

// validateAccessPackageWindow rejects an inverted effective window. A nil
// boundary means "open-ended".
func validateAccessPackageWindow(from, to *time.Time) error {
	if from != nil && to != nil && !to.After(*from) {
		return fmt.Errorf("effective_to must be after effective_from")
	}
	return nil
}

func validAccessPackageScope(s string) bool {
	switch s {
	case accesspackage.ScopeDefault, accesspackage.ScopeModel,
		accesspackage.ScopeProvider, accesspackage.ScopeCredential:
		return true
	}
	return false
}

func (h *Handler) invalidateAccessPackageCaches() {
	if h.accessPackages != nil {
		h.accessPackages.Invalidate()
	}
	provider.InvalidateAllCandidateCache()
}

func (h *Handler) handleAccessPackages(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database unavailable", nil)
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.listAccessPackages(w, r)
	case http.MethodPost:
		h.createAccessPackage(w, r)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) listAccessPackages(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	rows, err := h.db.Query(ctx, `SELECT `+accessPackageCols+` FROM public.access_packages ORDER BY id`)
	if err != nil {
		writeInternalErr(w, "list access packages failed", err)
		return
	}
	defer rows.Close()
	out := make([]accessPackageWire, 0, 16)
	for rows.Next() {
		p, scanErr := scanAccessPackageRow(rows)
		if scanErr != nil {
			writeInternalErr(w, "scan access package failed", scanErr)
			return
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		writeInternalErr(w, "access packages rows failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, out)
}

type accessPackageCreateReq struct {
	Code              string   `json:"code"`
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	Status            string   `json:"status"`
	Visibility        string   `json:"visibility"`
	BasePriceCents    int64    `json:"base_price_cents"`
	Currency          string   `json:"currency"`
	BillingPeriod     string   `json:"billing_period"`
	IncludedUSD       float64  `json:"included_usd"`
	OverageMultiplier *float64 `json:"overage_multiplier"`
	EffectiveFrom     *string  `json:"effective_from"`
	EffectiveTo       *string  `json:"effective_to"`
}

func (h *Handler) createAccessPackage(w http.ResponseWriter, r *http.Request) {
	var req accessPackageCreateReq
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	req.Code = strings.TrimSpace(req.Code)
	req.Name = strings.TrimSpace(req.Name)
	if req.Code == "" || req.Name == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "code and name are required", nil)
		return
	}
	if req.Status == "" {
		req.Status = accesspackage.StatusActive
	}
	if !validAccessPackageStatus(req.Status) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid status; allowed: active, disabled", nil)
		return
	}
	if req.Visibility == "" {
		req.Visibility = accesspackage.VisibilityRestricted
	}
	if !validAccessPackageVisibility(req.Visibility) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid visibility; allowed: restricted, public", nil)
		return
	}
	if req.Currency == "" {
		req.Currency = "USD"
	}
	if req.BillingPeriod == "" {
		req.BillingPeriod = "monthly"
	}
	if !validBillingPeriod(req.BillingPeriod) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid billing_period; allowed: monthly, quarterly, yearly, one_time", nil)
		return
	}
	if req.BasePriceCents < 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "base_price_cents must be >= 0", nil)
		return
	}
	if req.IncludedUSD < 0 || req.IncludedUSD > 1e9 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "included_usd must be in [0, 1e9]", nil)
		return
	}
	overage := 1.0
	if req.OverageMultiplier != nil {
		overage = *req.OverageMultiplier
	}
	if overage < 0 || overage > 1000 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "overage_multiplier must be in [0, 1000]", nil)
		return
	}
	effFrom, err := parseAccessPackageTime(req.EffectiveFrom, "effective_from")
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	effTo, err := parseAccessPackageTime(req.EffectiveTo, "effective_to")
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if winErr := validateAccessPackageWindow(effFrom, effTo); winErr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, winErr.Error(), nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	p, err := scanAccessPackageRow(h.db.QueryRow(ctx, `
		INSERT INTO public.access_packages
			(code, name, description, status, visibility, base_price_cents, currency,
			 billing_period, included_usd, overage_multiplier, effective_from, effective_to)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING `+accessPackageCols,
		req.Code, req.Name, req.Description, req.Status, req.Visibility,
		req.BasePriceCents, req.Currency, req.BillingPeriod, req.IncludedUSD,
		overage, effFrom, effTo))
	if err != nil {
		if isUniqueViolation(err) {
			respPkg.WriteJSONError(w, http.StatusConflict, "access package code already exists", nil)
			return
		}
		writeInternalWriteErr(w, "create access package failed", err)
		return
	}
	h.invalidateAccessPackageCaches()
	respPkg.WriteJSON(w, http.StatusCreated, p)
}

func (h *Handler) handleAccessPackageSubrouter(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database unavailable", nil)
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, accessPackagesPrefix), "/")
	if rest == "" {
		h.handleAccessPackages(w, r)
		return
	}
	if rest == "effective" {
		h.handleAccessPackageEffective(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	pkgID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || pkgID <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid access package id", nil)
		return
	}
	switch {
	case len(parts) == 1:
		switch r.Method {
		case http.MethodGet:
			h.getAccessPackage(w, r, pkgID)
		case http.MethodPatch:
			h.updateAccessPackage(w, r, pkgID)
		case http.MethodDelete:
			h.deleteAccessPackage(w, r, pkgID)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case len(parts) == 2 && parts[1] == "members":
		switch r.Method {
		case http.MethodPost:
			h.addAccessPackageMember(w, r, pkgID)
		case http.MethodDelete:
			h.removeAccessPackageMember(w, r, pkgID)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case len(parts) == 2 && parts[1] == "grants":
		switch r.Method {
		case http.MethodPost:
			h.upsertAccessPackageGrant(w, r, pkgID)
		case http.MethodDelete:
			h.deleteAccessPackageGrant(w, r, pkgID)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case len(parts) == 2 && parts[1] == "prices":
		switch r.Method {
		case http.MethodGet:
			h.listAccessPackagePrices(w, r, pkgID)
		case http.MethodPost:
			h.createAccessPackagePrice(w, r, pkgID)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case len(parts) == 3 && parts[1] == "prices":
		if r.Method != http.MethodDelete {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		priceID, pErr := strconv.ParseInt(parts[2], 10, 64)
		if pErr != nil || priceID <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid price id", nil)
			return
		}
		h.deleteAccessPackagePrice(w, r, pkgID, priceID)
	default:
		respPkg.WriteJSONError(w, http.StatusNotFound, "not found", nil)
	}
}

func (h *Handler) accessPackageExists(ctx context.Context, pkgID int64) (bool, error) {
	var exists bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.access_packages WHERE id = $1)`, pkgID).Scan(&exists)
	return exists, err
}

func (h *Handler) getAccessPackage(w http.ResponseWriter, r *http.Request, pkgID int64) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	p, err := scanAccessPackageRow(h.db.QueryRow(ctx, `SELECT `+accessPackageCols+` FROM public.access_packages WHERE id = $1`, pkgID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "access package not found", nil)
			return
		}
		writeInternalErr(w, "get access package failed", err)
		return
	}

	detail := struct {
		accessPackageWire
		Members []accessPackageMemberWire `json:"members"`
		Grants  []accessPackageGrantWire  `json:"grants"`
		Prices  []accessPackagePriceWire  `json:"prices"`
	}{accessPackageWire: p, Members: []accessPackageMemberWire{}, Grants: []accessPackageGrantWire{}, Prices: []accessPackagePriceWire{}}

	rows, err := h.db.Query(ctx, `
		SELECT package_id, member_type, member_id, created_at
		  FROM public.access_package_members WHERE package_id = $1 ORDER BY member_type, member_id`, pkgID)
	if err != nil {
		writeInternalErr(w, "list members failed", err)
		return
	}
	for rows.Next() {
		var m accessPackageMemberWire
		if scanErr := rows.Scan(&m.PackageID, &m.MemberType, &m.MemberID, &m.CreatedAt); scanErr != nil {
			rows.Close()
			writeInternalErr(w, "scan member failed", scanErr)
			return
		}
		detail.Members = append(detail.Members, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		writeInternalErr(w, "members rows failed", err)
		return
	}

	rows, err = h.db.Query(ctx, `
		SELECT id, package_id, tenant_id, status, valid_from, valid_until,
		       COALESCE(created_by, ''), created_at, updated_at
		  FROM public.access_package_grants WHERE package_id = $1 ORDER BY tenant_id`, pkgID)
	if err != nil {
		writeInternalErr(w, "list grants failed", err)
		return
	}
	for rows.Next() {
		var g accessPackageGrantWire
		if scanErr := rows.Scan(&g.ID, &g.PackageID, &g.TenantID, &g.Status, &g.ValidFrom, &g.ValidUntil,
			&g.CreatedBy, &g.CreatedAt, &g.UpdatedAt); scanErr != nil {
			rows.Close()
			writeInternalErr(w, "scan grant failed", scanErr)
			return
		}
		detail.Grants = append(detail.Grants, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		writeInternalErr(w, "grants rows failed", err)
		return
	}

	prices, err := h.queryAccessPackagePrices(ctx, pkgID)
	if err != nil {
		writeInternalErr(w, "list prices failed", err)
		return
	}
	detail.Prices = prices
	respPkg.WriteJSON(w, http.StatusOK, detail)
}

type accessPackagePatchReq struct {
	Code              *string  `json:"code"`
	Name              *string  `json:"name"`
	Description       *string  `json:"description"`
	Status            *string  `json:"status"`
	Visibility        *string  `json:"visibility"`
	BasePriceCents    *int64   `json:"base_price_cents"`
	Currency          *string  `json:"currency"`
	BillingPeriod     *string  `json:"billing_period"`
	IncludedUSD       *float64 `json:"included_usd"`
	OverageMultiplier *float64 `json:"overage_multiplier"`
	EffectiveFrom     *string  `json:"effective_from"`
	EffectiveTo       *string  `json:"effective_to"`
}

func (h *Handler) updateAccessPackage(w http.ResponseWriter, r *http.Request, pkgID int64) {
	var req accessPackagePatchReq
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	// ★ 2027-01-01 audit P3-8: read-lock the row (SELECT ... FOR UPDATE) inside
	// the same transaction as the UPDATE. The pre-flight SELECT used to be outside
	// any transaction, so a concurrent PATCH could commit between the read and the
	// write and make the validated composite window disagree with the stored row.
	tx, err := h.db.Begin(ctx)
	if err != nil {
		writeInternalErr(w, "begin access package update failed", err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentFrom, currentTo *time.Time
	err = tx.QueryRow(ctx, `
		SELECT effective_from, effective_to
		  FROM public.access_packages WHERE id = $1 FOR UPDATE`, pkgID).Scan(&currentFrom, &currentTo)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "access package not found", nil)
		} else {
			writeInternalErr(w, "check access package failed", err)
		}
		return
	}
	// Validate the effective window against the *composite* post-PATCH state:
	// setting only effective_to must still be compared with the stored
	// effective_from (and vice versa), not just two fields sent together.
	finalFrom, finalTo := currentFrom, currentTo
	if req.EffectiveFrom != nil {
		t, pErr := parseAccessPackageTime(req.EffectiveFrom, "effective_from")
		if pErr != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, pErr.Error(), nil)
			return
		}
		finalFrom = t
	}
	if req.EffectiveTo != nil {
		t, pErr := parseAccessPackageTime(req.EffectiveTo, "effective_to")
		if pErr != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, pErr.Error(), nil)
			return
		}
		finalTo = t
	}
	if req.EffectiveFrom != nil || req.EffectiveTo != nil {
		if winErr := validateAccessPackageWindow(finalFrom, finalTo); winErr != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, winErr.Error(), nil)
			return
		}
	}

	sets := make([]string, 0, 12)
	args := make([]any, 0, 14)
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if req.Code != nil {
		code := strings.TrimSpace(*req.Code)
		if code == "" {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "code cannot be empty", nil)
			return
		}
		sets = append(sets, "code = "+arg(code))
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "name cannot be empty", nil)
			return
		}
		sets = append(sets, "name = "+arg(name))
	}
	if req.Description != nil {
		sets = append(sets, "description = "+arg(*req.Description))
	}
	if req.Status != nil {
		if !validAccessPackageStatus(*req.Status) {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid status; allowed: active, disabled", nil)
			return
		}
		sets = append(sets, "status = "+arg(*req.Status))
	}
	if req.Visibility != nil {
		if !validAccessPackageVisibility(*req.Visibility) {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid visibility; allowed: restricted, public", nil)
			return
		}
		sets = append(sets, "visibility = "+arg(*req.Visibility))
	}
	if req.BasePriceCents != nil {
		if *req.BasePriceCents < 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "base_price_cents must be >= 0", nil)
			return
		}
		sets = append(sets, "base_price_cents = "+arg(*req.BasePriceCents))
	}
	if req.Currency != nil {
		cur := strings.TrimSpace(*req.Currency)
		if cur == "" {
			cur = "USD"
		}
		sets = append(sets, "currency = "+arg(cur))
	}
	if req.BillingPeriod != nil {
		if !validBillingPeriod(*req.BillingPeriod) {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid billing_period; allowed: monthly, quarterly, yearly, one_time", nil)
			return
		}
		sets = append(sets, "billing_period = "+arg(*req.BillingPeriod))
	}
	if req.IncludedUSD != nil {
		if *req.IncludedUSD < 0 || *req.IncludedUSD > 1e9 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "included_usd must be in [0, 1e9]", nil)
			return
		}
		sets = append(sets, "included_usd = "+arg(*req.IncludedUSD))
	}
	if req.OverageMultiplier != nil {
		if *req.OverageMultiplier < 0 || *req.OverageMultiplier > 1000 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "overage_multiplier must be in [0, 1000]", nil)
			return
		}
		sets = append(sets, "overage_multiplier = "+arg(*req.OverageMultiplier))
	}
	if req.EffectiveFrom != nil {
		if finalFrom == nil {
			sets = append(sets, "effective_from = NULL")
		} else {
			sets = append(sets, "effective_from = "+arg(*finalFrom))
		}
	}
	if req.EffectiveTo != nil {
		if finalTo == nil {
			sets = append(sets, "effective_to = NULL")
		} else {
			sets = append(sets, "effective_to = "+arg(*finalTo))
		}
	}
	if len(sets) == 0 {
		p, gErr := scanAccessPackageRow(tx.QueryRow(ctx, `SELECT `+accessPackageCols+` FROM public.access_packages WHERE id = $1`, pkgID))
		if gErr != nil {
			writeInternalErr(w, "reload access package failed", gErr)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, p)
		return
	}
	sets = append(sets, "updated_at = NOW()")
	args = append(args, pkgID)
	query := "UPDATE public.access_packages SET " + strings.Join(sets, ", ") +
		fmt.Sprintf(" WHERE id = $%d RETURNING ", len(args)) + accessPackageCols
	p, err := scanAccessPackageRow(tx.QueryRow(ctx, query, args...))
	if err != nil {
		if isUniqueViolation(err) {
			respPkg.WriteJSONError(w, http.StatusConflict, "access package code already exists", nil)
			return
		}
		writeInternalWriteErr(w, "update access package failed", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeInternalWriteErr(w, "update access package commit failed", err)
		return
	}
	h.invalidateAccessPackageCaches()
	respPkg.WriteJSON(w, http.StatusOK, p)
}

func (h *Handler) deleteAccessPackage(w http.ResponseWriter, r *http.Request, pkgID int64) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	tag, err := h.db.Exec(ctx, `DELETE FROM public.access_packages WHERE id = $1`, pkgID)
	if err != nil {
		writeInternalWriteErr(w, "delete access package failed", err)
		return
	}
	if tag.RowsAffected() == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "access package not found", nil)
		return
	}
	h.invalidateAccessPackageCaches()
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": pkgID})
}

type accessPackageMemberReq struct {
	MemberType string `json:"member_type"`
	MemberID   int64  `json:"member_id"`
}

func (h *Handler) addAccessPackageMember(w http.ResponseWriter, r *http.Request, pkgID int64) {
	var req accessPackageMemberReq
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	req.MemberType = strings.ToLower(strings.TrimSpace(req.MemberType))
	if req.MemberType != string(accesspackage.MemberModel) &&
		req.MemberType != string(accesspackage.MemberProvider) &&
		req.MemberType != string(accesspackage.MemberCredential) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid member_type; allowed: model, provider, credential", nil)
		return
	}
	if req.MemberID <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "member_id must be > 0", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	exists, err := h.accessPackageExists(ctx, pkgID)
	if err != nil {
		writeInternalErr(w, "check access package failed", err)
		return
	}
	if !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "access package not found", nil)
		return
	}
	table := ""
	switch req.MemberType {
	case string(accesspackage.MemberModel):
		table = "public.models_canonical"
	case string(accesspackage.MemberProvider):
		table = "public.providers"
	case string(accesspackage.MemberCredential):
		table = "public.credentials"
	}
	var targetExists bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM `+table+` WHERE id = $1)`, req.MemberID).Scan(&targetExists); err != nil {
		writeInternalErr(w, "check member target failed", err)
		return
	}
	if !targetExists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "member target not found", nil)
		return
	}
	tag, err := h.db.Exec(ctx, `
		INSERT INTO public.access_package_members (package_id, member_type, member_id)
		VALUES ($1, $2, $3)
		ON CONFLICT (package_id, member_type, member_id) DO NOTHING`, pkgID, req.MemberType, req.MemberID)
	if err != nil {
		writeInternalWriteErr(w, "add member failed", err)
		return
	}
	h.invalidateAccessPackageCaches()
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"package_id":  pkgID,
		"member_type": req.MemberType,
		"member_id":   req.MemberID,
		"added":       tag.RowsAffected() > 0,
	})
}

func (h *Handler) removeAccessPackageMember(w http.ResponseWriter, r *http.Request, pkgID int64) {
	req := accessPackageMemberReq{
		MemberType: strings.ToLower(strings.TrimSpace(r.URL.Query().Get("member_type"))),
	}
	if idStr := r.URL.Query().Get("member_id"); idStr != "" {
		if id, err := strconv.ParseInt(idStr, 10, 64); err == nil {
			req.MemberID = id
		}
	}
	if req.MemberType == "" || req.MemberID == 0 {
		if err := readJSON(r, &req); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
			return
		}
		req.MemberType = strings.ToLower(strings.TrimSpace(req.MemberType))
	}
	if req.MemberType == "" || req.MemberID <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "member_type and member_id are required", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	tag, err := h.db.Exec(ctx, `
		DELETE FROM public.access_package_members
		 WHERE package_id = $1 AND member_type = $2 AND member_id = $3`,
		pkgID, req.MemberType, req.MemberID)
	if err != nil {
		writeInternalWriteErr(w, "remove member failed", err)
		return
	}
	h.invalidateAccessPackageCaches()
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"deleted": tag.RowsAffected() > 0})
}

type accessPackageGrantReq struct {
	TenantID   string  `json:"tenant_id"`
	Status     *string `json:"status"`
	ValidFrom  *string `json:"valid_from"`
	ValidUntil *string `json:"valid_until"`
}

func (h *Handler) upsertAccessPackageGrant(w http.ResponseWriter, r *http.Request, pkgID int64) {
	var req accessPackageGrantReq
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	req.TenantID = strings.TrimSpace(req.TenantID)
	if req.TenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required", nil)
		return
	}
	status := accesspackage.GrantStatusActive
	if req.Status != nil && *req.Status != "" {
		status = *req.Status
	}
	if status != accesspackage.GrantStatusActive &&
		status != accesspackage.GrantStatusSuspended &&
		status != accesspackage.GrantStatusRevoked {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid status; allowed: active, suspended, revoked", nil)
		return
	}
	validFrom, err := parseAccessPackageTime(req.ValidFrom, "valid_from")
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if validFrom == nil {
		now := time.Now().UTC()
		validFrom = &now
	}
	validUntil, err := parseAccessPackageTime(req.ValidUntil, "valid_until")
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if validUntil != nil && !validUntil.After(*validFrom) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "valid_until must be after valid_from", nil)
		return
	}
	actor := "admin"
	if ac := GetAuthContext(r); ac != nil && ac.Username != "" {
		actor = ac.Username
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	exists, err := h.accessPackageExists(ctx, pkgID)
	if err != nil {
		writeInternalErr(w, "check access package failed", err)
		return
	}
	if !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "access package not found", nil)
		return
	}
	var g accessPackageGrantWire
	err = h.db.QueryRow(ctx, `
		INSERT INTO public.access_package_grants
			(package_id, tenant_id, status, valid_from, valid_until, created_by, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, NOW())
		ON CONFLICT (package_id, tenant_id) DO UPDATE
		SET status = EXCLUDED.status,
		    valid_from = EXCLUDED.valid_from,
		    valid_until = EXCLUDED.valid_until,
		    updated_at = NOW()
		RETURNING id, package_id, tenant_id, status, valid_from, valid_until,
		          COALESCE(created_by, ''), created_at, updated_at`,
		pkgID, req.TenantID, status, *validFrom, validUntil, actor,
	).Scan(&g.ID, &g.PackageID, &g.TenantID, &g.Status, &g.ValidFrom, &g.ValidUntil,
		&g.CreatedBy, &g.CreatedAt, &g.UpdatedAt)
	if err != nil {
		writeInternalWriteErr(w, "upsert grant failed", err)
		return
	}
	h.invalidateAccessPackageCaches()
	respPkg.WriteJSON(w, http.StatusOK, g)
}

func (h *Handler) deleteAccessPackageGrant(w http.ResponseWriter, r *http.Request, pkgID int64) {
	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	if tenantID == "" {
		var req struct {
			TenantID string `json:"tenant_id"`
		}
		if err := readJSON(r, &req); err == nil {
			tenantID = strings.TrimSpace(req.TenantID)
		}
	}
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	tag, err := h.db.Exec(ctx, `
		DELETE FROM public.access_package_grants WHERE package_id = $1 AND tenant_id = $2`,
		pkgID, tenantID)
	if err != nil {
		writeInternalWriteErr(w, "delete grant failed", err)
		return
	}
	h.invalidateAccessPackageCaches()
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"deleted": tag.RowsAffected() > 0})
}

func (h *Handler) queryAccessPackagePrices(ctx context.Context, pkgID int64) ([]accessPackagePriceWire, error) {
	rows, err := h.db.Query(ctx, `
		SELECT id, package_id, scope, canonical_id, provider_id, credential_id,
		       price_in_per_1m::float8, price_out_per_1m::float8,
		       cache_read_price_per_1m::float8, cache_write_price_per_1m::float8,
		       COALESCE(currency, 'USD'), effective_from, effective_to, created_at
		  FROM public.access_package_prices
		 WHERE package_id = $1
		 ORDER BY id`, pkgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]accessPackagePriceWire, 0, 8)
	for rows.Next() {
		var pr accessPackagePriceWire
		if err := rows.Scan(
			&pr.ID, &pr.PackageID, &pr.Scope, &pr.CanonicalID, &pr.ProviderID, &pr.CredentialID,
			&pr.PriceInPer1M, &pr.PriceOutPer1M, &pr.CacheReadPricePer1M, &pr.CacheWritePricePer1M,
			&pr.Currency, &pr.EffectiveFrom, &pr.EffectiveTo, &pr.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, pr)
	}
	return out, rows.Err()
}

func (h *Handler) listAccessPackagePrices(w http.ResponseWriter, r *http.Request, pkgID int64) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	exists, err := h.accessPackageExists(ctx, pkgID)
	if err != nil {
		writeInternalErr(w, "check access package failed", err)
		return
	}
	if !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "access package not found", nil)
		return
	}
	prices, err := h.queryAccessPackagePrices(ctx, pkgID)
	if err != nil {
		writeInternalErr(w, "list prices failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, prices)
}

type accessPackagePriceReq struct {
	Scope                string   `json:"scope"`
	CanonicalID          *int     `json:"canonical_id"`
	ProviderID           *int     `json:"provider_id"`
	CredentialID         *int     `json:"credential_id"`
	PriceInPer1M         *float64 `json:"price_in_per_1m"`
	PriceOutPer1M        *float64 `json:"price_out_per_1m"`
	CacheReadPricePer1M  *float64 `json:"cache_read_price_per_1m"`
	CacheWritePricePer1M *float64 `json:"cache_write_price_per_1m"`
	Currency             string   `json:"currency"`
	EffectiveFrom        *string  `json:"effective_from"`
	EffectiveTo          *string  `json:"effective_to"`
}

func validPriceComponent(v *float64) bool {
	return v == nil || (*v >= 0 && *v <= 1e9)
}

func (h *Handler) createAccessPackagePrice(w http.ResponseWriter, r *http.Request, pkgID int64) {
	var req accessPackagePriceReq
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	req.Scope = strings.ToLower(strings.TrimSpace(req.Scope))
	if req.Scope == "" {
		req.Scope = accesspackage.ScopeDefault
	}
	if !validAccessPackageScope(req.Scope) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid scope; allowed: default, model, provider, credential", nil)
		return
	}
	switch req.Scope {
	case accesspackage.ScopeModel:
		if req.CanonicalID == nil || *req.CanonicalID <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "canonical_id is required for scope=model", nil)
			return
		}
	case accesspackage.ScopeProvider:
		if req.ProviderID == nil || *req.ProviderID <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "provider_id is required for scope=provider", nil)
			return
		}
	case accesspackage.ScopeCredential:
		if req.CredentialID == nil || *req.CredentialID <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "credential_id is required for scope=credential", nil)
			return
		}
	}
	for name, v := range map[string]*float64{
		"price_in_per_1m":          req.PriceInPer1M,
		"price_out_per_1m":         req.PriceOutPer1M,
		"cache_read_price_per_1m":  req.CacheReadPricePer1M,
		"cache_write_price_per_1m": req.CacheWritePricePer1M,
	} {
		if !validPriceComponent(v) {
			respPkg.WriteJSONError(w, http.StatusBadRequest, name+" must be in [0, 1e9]", nil)
			return
		}
	}
	if req.Currency == "" {
		req.Currency = "USD"
	}
	effFrom, err := parseAccessPackageTime(req.EffectiveFrom, "effective_from")
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if effFrom == nil {
		now := time.Now().UTC()
		effFrom = &now
	}
	effTo, err := parseAccessPackageTime(req.EffectiveTo, "effective_to")
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if effTo != nil && !effTo.After(*effFrom) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "effective_to must be after effective_from", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	exists, err := h.accessPackageExists(ctx, pkgID)
	if err != nil {
		writeInternalErr(w, "check access package failed", err)
		return
	}
	if !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "access package not found", nil)
		return
	}
	var pr accessPackagePriceWire
	err = h.db.QueryRow(ctx, `
		INSERT INTO public.access_package_prices
			(package_id, scope, canonical_id, provider_id, credential_id,
			 price_in_per_1m, price_out_per_1m, cache_read_price_per_1m,
			 cache_write_price_per_1m, currency, effective_from, effective_to)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING id, package_id, scope, canonical_id, provider_id, credential_id,
		          price_in_per_1m::float8, price_out_per_1m::float8,
		          cache_read_price_per_1m::float8, cache_write_price_per_1m::float8,
		          COALESCE(currency, 'USD'), effective_from, effective_to, created_at`,
		pkgID, req.Scope, req.CanonicalID, req.ProviderID, req.CredentialID,
		req.PriceInPer1M, req.PriceOutPer1M, req.CacheReadPricePer1M,
		req.CacheWritePricePer1M, req.Currency, *effFrom, effTo,
	).Scan(&pr.ID, &pr.PackageID, &pr.Scope, &pr.CanonicalID, &pr.ProviderID, &pr.CredentialID,
		&pr.PriceInPer1M, &pr.PriceOutPer1M, &pr.CacheReadPricePer1M, &pr.CacheWritePricePer1M,
		&pr.Currency, &pr.EffectiveFrom, &pr.EffectiveTo, &pr.CreatedAt)
	if err != nil {
		writeInternalWriteErr(w, "create price failed", err)
		return
	}
	h.invalidateAccessPackageCaches()
	respPkg.WriteJSON(w, http.StatusCreated, pr)
}

func (h *Handler) deleteAccessPackagePrice(w http.ResponseWriter, r *http.Request, pkgID, priceID int64) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	tag, err := h.db.Exec(ctx, `
		DELETE FROM public.access_package_prices WHERE id = $1 AND package_id = $2`, priceID, pkgID)
	if err != nil {
		writeInternalWriteErr(w, "delete price failed", err)
		return
	}
	h.invalidateAccessPackageCaches()
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"deleted": tag.RowsAffected() > 0})
}

func (h *Handler) handleAccessPackageEffective(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.accessPackages == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "access package checker unavailable", nil)
		return
	}
	q := r.URL.Query()
	tenantID := strings.TrimSpace(q.Get("tenant_id"))
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required", nil)
		return
	}
	var canonicalID *int
	if v := strings.TrimSpace(q.Get("canonical_id")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid canonical_id", nil)
			return
		}
		canonicalID = &n
	}
	providerID, err := parsePositiveQueryInt(q.Get("provider_id"), "provider_id")
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	credentialID, err := parsePositiveQueryInt(q.Get("credential_id"), "credential_id")
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	dec := h.accessPackages.Check(ctx, tenantID, canonicalID, providerID, credentialID)
	resp := map[string]any{
		"tenant_id":            tenantID,
		"canonical_id":         canonicalID,
		"provider_id":          providerID,
		"credential_id":        credentialID,
		"allowed":              dec.Allowed,
		"reason":               dec.Reason,
		"covering_package_ids": dec.CoveringIDs,
		"package_id":           dec.PackageID,
	}
	if resolved, ok := h.accessPackages.ResolvePrice(ctx, tenantID, canonicalID, providerID, credentialID); ok {
		resp["price"] = map[string]any{
			"package_id":               resolved.PackageID,
			"scope":                    resolved.Scope,
			"price_in_per_1m":          resolved.Price.PriceInPer1M,
			"price_out_per_1m":         resolved.Price.PriceOutPer1M,
			"cache_read_price_per_1m":  resolved.Price.CacheReadPricePer1M,
			"cache_write_price_per_1m": resolved.Price.CacheWritePricePer1M,
			"currency":                 resolved.Price.Currency,
		}
	} else {
		resp["price"] = nil
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

func parsePositiveQueryInt(raw, field string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid %s", field)
	}
	return n, nil
}
