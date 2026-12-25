package admin

// 周期性额度管理 API（2026-12-23 管理台三级额度与用量轮）。
//
// 表：period_quota_policies（迁移 1018），scope ∈ tenant|org|user，
// subject_key：tenant=租户 code，org=组织 id，user=用户 id。
// 周期：daily | weekly（周一起，UTC）| monthly（自然月，UTC）。
// 超限策略：warn（放行+告警）| block（402 拒绝）；limit_credits<=0 视为不限。
//
// 路由：
//   GET    /api/admin/tenants/{code}/period-quotas   租户级
//   PUT    /api/admin/tenants/{code}/period-quotas
//   DELETE /api/admin/tenants/{code}/period-quotas?period=monthly
//   GET/PUT/DELETE /api/admin/orgs/{id}/period-quotas
//   GET/PUT/DELETE /api/users/{id}/period-quotas
//
// 权限由上层分派处负责（tenant 仅本租户 tenant_admin + super；org 组织操作
// 仅 tenant_admin + super，org_admin 只读；user 用户操作 tenant_admin +
// org_admin + super，org_admin 限本组织 role=user）。

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/maas"
)

var periodQuotaPeriods = []string{"daily", "weekly", "monthly"}

type periodQuotaPolicyWire struct {
	Period        string     `json:"period"`
	LimitCredits  int64      `json:"limit_credits"`
	OveragePolicy string     `json:"overage_policy"`
	Enabled       bool       `json:"enabled"`
	UpdatedAt     *time.Time `json:"updated_at,omitempty"`
}

type periodQuotaUsageWire struct {
	Period       string  `json:"period"`
	UsedCredits  int64   `json:"used_credits"`
	PeriodStart  string  `json:"period_start"`
	PeriodEnd    string  `json:"period_end"`
	Utilization  float64 `json:"utilization"`
	LimitCredits int64   `json:"limit_credits"`
	Policy       string  `json:"overage_policy"`
}

type periodQuotaUpsertRequest struct {
	Period        string `json:"period"`
	LimitCredits  int64  `json:"limit_credits"`
	OveragePolicy string `json:"overage_policy"`
	Enabled       *bool  `json:"enabled"`
}

type periodQuotaSubject struct {
	Scope      string
	SubjectKey string
	TenantID   string
	OrgID      int
	UserID     int
}

func validPeriodQuotaPeriod(p string) bool {
	return p == "daily" || p == "weekly" || p == "monthly"
}

func validPeriodQuotaPolicy(v string) bool {
	return v == "warn" || v == "block"
}

// handleOrgPeriodQuotas: /api/admin/orgs/{id}/period-quotas
func (h *Handler) handleOrgPeriodQuotas(w http.ResponseWriter, r *http.Request, orgID int) {
	if h == nil || isNilDB(h.policyDB()) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var tenantID string
	if err := h.policyDB().QueryRow(ctx, `SELECT tenant_id FROM organizations WHERE id = $1`, orgID).Scan(&tenantID); err != nil {
		if isNoRows(err) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "org not found", nil)
			return
		}
		writeInternalErr(w, "org precheck failed", err)
		return
	}
	subject := periodQuotaSubject{
		Scope:      "org",
		SubjectKey: strconv.Itoa(orgID),
		TenantID:   tenantID,
		OrgID:      orgID,
	}
	h.dispatchPeriodQuotas(w, r, subject)
}

// handleUserPeriodQuotas: /api/users/{id}/period-quotas
func (h *Handler) handleUserPeriodQuotas(w http.ResponseWriter, r *http.Request, userID int) {
	if h == nil || isNilDB(h.policyDB()) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var tenantID string
	var orgID *int
	if err := h.policyDB().QueryRow(ctx, `SELECT tenant_id, org_id FROM users WHERE id = $1`, userID).Scan(&tenantID, &orgID); err != nil {
		if isNoRows(err) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
			return
		}
		writeInternalErr(w, "user precheck failed", err)
		return
	}
	subject := periodQuotaSubject{
		Scope:      "user",
		SubjectKey: strconv.Itoa(userID),
		TenantID:   tenantID,
		UserID:     userID,
	}
	if orgID != nil {
		subject.OrgID = *orgID
	}
	h.dispatchPeriodQuotas(w, r, subject)
}

// handleTenantPeriodQuotas: /api/admin/tenants/{code}/period-quotas
func (h *Handler) handleTenantPeriodQuotas(w http.ResponseWriter, r *http.Request, tenantCode string) {
	if h == nil || isNilDB(h.policyDB()) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	tenantCode = strings.TrimSpace(tenantCode)
	if tenantCode == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant code is required", nil)
		return
	}
	subject := periodQuotaSubject{
		Scope:      "tenant",
		SubjectKey: tenantCode,
		TenantID:   tenantCode,
	}
	h.dispatchPeriodQuotas(w, r, subject)
}

func (h *Handler) dispatchPeriodQuotas(w http.ResponseWriter, r *http.Request, subject periodQuotaSubject) {
	switch r.Method {
	case http.MethodGet:
		h.getPeriodQuotas(w, r, subject)
	case http.MethodPut, http.MethodPost:
		h.upsertPeriodQuota(w, r, subject)
	case http.MethodDelete:
		h.deletePeriodQuota(w, r, subject)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) getPeriodQuotas(w http.ResponseWriter, r *http.Request, subject periodQuotaSubject) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	rows, err := h.policyDB().Query(ctx, `
		SELECT period, limit_credits, overage_policy, enabled, updated_at
		FROM period_quota_policies
		WHERE scope = $1 AND subject_key = $2
		ORDER BY period
	`, subject.Scope, subject.SubjectKey)
	if err != nil {
		writeInternalErr(w, "query period quotas failed", err)
		return
	}
	policies := make([]periodQuotaPolicyWire, 0, 3)
	for rows.Next() {
		var p periodQuotaPolicyWire
		var updated time.Time
		if err := rows.Scan(&p.Period, &p.LimitCredits, &p.OveragePolicy, &p.Enabled, &updated); err != nil {
			rows.Close()
			writeInternalErr(w, "scan period quota failed", err)
			return
		}
		t := updated
		p.UpdatedAt = &t
		policies = append(policies, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		writeInternalErr(w, "iterate period quotas failed", err)
		return
	}

	now := time.Now().UTC()
	usage := make([]periodQuotaUsageWire, 0, len(periodQuotaPeriods))
	policyByPeriod := map[string]periodQuotaPolicyWire{}
	for _, p := range policies {
		policyByPeriod[p.Period] = p
	}
	var orgFilter int
	if subject.Scope == "org" {
		orgFilter = subject.OrgID
	}
	if auth := GetAuthContext(r); auth.EffectiveTopRole() == RoleOrgAdmin {
		actorOrg, err := h.actorOrgID(ctx, r)
		if err != nil || actorOrg <= 0 || actorOrg != subject.OrgID || auth.TenantID != subject.TenantID {
			respPkg.WriteJSONError(w, http.StatusForbidden, "period quota outside current organization", nil)
			return
		}
		orgFilter = actorOrg
	}
	usageByPeriod, err := maas.ReadPeriodQuotaUsage(ctx, h.policyDB(), subject.Scope, subject.TenantID, orgFilter, subject.UserID, periodQuotaPeriods, now)
	if err != nil {
		writeInternalErr(w, "query period usage failed", err)
		return
	}
	for _, period := range periodQuotaPeriods {
		start, end, ok := maas.PeriodWindow(period, now)
		if !ok {
			continue
		}
		used := usageByPeriod[period]
		u := periodQuotaUsageWire{
			Period:      period,
			UsedCredits: used,
			PeriodStart: start.Format(time.RFC3339),
			PeriodEnd:   end.Format(time.RFC3339),
		}
		if p, ok := policyByPeriod[period]; ok {
			u.LimitCredits = p.LimitCredits
			u.Policy = p.OveragePolicy
			if p.LimitCredits > 0 {
				u.Utilization = float64(used) / float64(p.LimitCredits) * 100
			}
		}
		usage = append(usage, u)
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"scope":       subject.Scope,
		"subject_key": subject.SubjectKey,
		"policies":    policies,
		"restricted":  subject.Scope == "user" && orgFilter > 0,
		"usage":       usage,
	})
}

func (h *Handler) upsertPeriodQuota(w http.ResponseWriter, r *http.Request, subject periodQuotaSubject) {
	var req periodQuotaUpsertRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	req.Period = strings.TrimSpace(req.Period)
	if !validPeriodQuotaPeriod(req.Period) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "period must be one of: daily, weekly, monthly", nil)
		return
	}
	if req.LimitCredits < 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "limit_credits must be >= 0 (0 = unlimited)", nil)
		return
	}
	policy := strings.TrimSpace(req.OveragePolicy)
	if policy == "" {
		policy = "warn"
	}
	if !validPeriodQuotaPolicy(policy) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "overage_policy must be one of: warn, block", nil)
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	actor := ""
	if auth := GetAuthContext(r); auth != nil {
		actor = auth.Username
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx := h.periodQuotaMutation(ctx, w, r, subject)
	if tx == nil {
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var updated time.Time
	if err := tx.QueryRow(ctx, `
		INSERT INTO period_quota_policies
			(scope, subject_key, period, limit_credits, overage_policy, enabled, created_by, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7)
		ON CONFLICT (scope, subject_key, period) DO UPDATE
		SET limit_credits = EXCLUDED.limit_credits,
		    overage_policy = EXCLUDED.overage_policy,
		    enabled = EXCLUDED.enabled,
		    updated_by = EXCLUDED.updated_by,
		    updated_at = now()
		RETURNING updated_at
	`, subject.Scope, subject.SubjectKey, req.Period, req.LimitCredits, policy, enabled, actor).Scan(&updated); err != nil {
		writeInternalWriteErr(w, "upsert period quota failed", err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		writeInternalWriteErr(w, "commit period quota change failed", err)
		return
	}
	targetID, _ := strconv.Atoi(subject.SubjectKey)
	h.writeAuditLog(r, "period_quota.upsert", subject.Scope, targetID, map[string]any{
		"subject_key":    subject.SubjectKey,
		"period":         req.Period,
		"limit_credits":  req.LimitCredits,
		"overage_policy": policy,
		"enabled":        enabled,
	})
	t := updated
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"policy": periodQuotaPolicyWire{
			Period:        req.Period,
			LimitCredits:  req.LimitCredits,
			OveragePolicy: policy,
			Enabled:       enabled,
			UpdatedAt:     &t,
		},
	})
}

func (h *Handler) deletePeriodQuota(w http.ResponseWriter, r *http.Request, subject periodQuotaSubject) {
	period := strings.TrimSpace(r.URL.Query().Get("period"))
	if !validPeriodQuotaPeriod(period) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "period query param must be one of: daily, weekly, monthly", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx := h.periodQuotaMutation(ctx, w, r, subject)
	if tx == nil {
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `
		DELETE FROM period_quota_policies
		WHERE scope = $1 AND subject_key = $2 AND period = $3
	`, subject.Scope, subject.SubjectKey, period)
	if err != nil {
		writeInternalWriteErr(w, "delete period quota failed", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeInternalWriteErr(w, "commit period quota change failed", err)
		return
	}
	targetID, _ := strconv.Atoi(subject.SubjectKey)
	h.writeAuditLog(r, "period_quota.delete", subject.Scope, targetID, map[string]any{
		"subject_key": subject.SubjectKey,
		"period":      period,
		"deleted":     tag.RowsAffected() > 0,
	})
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"status":  "deleted",
		"deleted": tag.RowsAffected() > 0,
		"period":  period,
		"scope":   subject.Scope,
	})
}

// Revalidate the same mutable permissions as wallet changes. The initial
// route guard and currentScopeActor can both precede a membership transfer.
func (h *Handler) periodQuotaMutation(ctx context.Context, w http.ResponseWriter, r *http.Request, subject periodQuotaSubject) pgx.Tx {
	tx, err := h.policyDB().Begin(ctx)
	if err != nil {
		writeInternalWriteErr(w, "begin period quota change failed", err)
		return nil
	}
	target := walletTarget{scope: subject.Scope, key: subject.SubjectKey}
	switch subject.Scope {
	case "user":
		target.key = subject.UserID
	case "org":
		target.key = subject.OrgID
	}
	if err := target.checkScope(ctx, tx, r); err != nil {
		_ = tx.Rollback(ctx)
		if errors.Is(err, errWalletScope) || isNoRows(err) {
			respPkg.WriteJSONError(w, http.StatusForbidden, "period quota outside current scope", nil)
		} else {
			writeInternalWriteErr(w, "verify period quota permissions failed", err)
		}
		return nil
	}
	return tx
}
