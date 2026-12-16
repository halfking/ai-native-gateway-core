package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pashagolub/pgxmock/v4"
)

// TestBillingThreeTierSummary_BadMethodRejected：非 GET ⇒ 405。
func TestBillingThreeTierSummary_BadMethodRejected(t *testing.T) {
	h := newMinimalHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/billing/quotas/tenant-a/summary", nil)
	rec := httptest.NewRecorder()
	h.handleBillingQuota(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST must 405, got %d", rec.Code)
	}
}

// TestBillingThreeTierSummary_PathSplit：summary 分流后 tenantCode 提取正确。
// policyDB 为 nil ⇒ 503（而不是被 billingAPI 的 503 语义吞掉）——这本身
// 也证明分流发生在 billingAPI 取用之前。
func TestBillingThreeTierSummary_PathSplit(t *testing.T) {
	h := newMinimalHandler(t)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/billing/quotas/tenant-a/summary", nil)
	rec := httptest.NewRecorder()
	h.handleBillingQuota(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil policyDB must 503 via three-tier branch, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "database not configured") {
		t.Fatalf("expected three-tier 503 wording, got: %s", rec.Body.String())
	}
}

// TestOrgQuotasRoutes_UnknownSubResource：未知子资源 ⇒ 404（保证新增两条
// 分支没有挤掉 dispatcher 的 default 兜底）。
func TestOrgQuotasRoutes_UnknownSubResource(t *testing.T) {
	h := newMinimalHandler(t)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/orgs/1/bogus", nil)
	rec := httptest.NewRecorder()
	h.handleOrgs(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown sub-resource must 404, got %d", rec.Code)
	}
}

// newMinimalHandler：不连库的最小 Handler（足够走到 nil-DB 分支）。
func newMinimalHandler(t *testing.T) *Handler {
	t.Helper()
	return &Handler{}
}

// TestBillingThreeTierSummary_ReadbackIncludesLimitCredits 回归：2026-12-17 实测
// GET /api/admin/billing/quotas/{tenant}/summary 的组织/用户对象漏赋
// limit_credits（扫出 limit 后只算 utilization）⇒ 管理台把已配置限额显示为
// 「不限制」。本用例钉住两层回读都带 limit_credits。
func TestBillingThreeTierSummary_ReadbackIncludesLimitCredits(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)
	orgLimit := int64(500)
	userLimit := int64(200)
	tenantLimit := int64(1000)

	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM tenants WHERE code = \$1\)`).
		WithArgs("tenant-a").
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`SELECT o.id, o.name, COALESCE\(w.balance_credits, 0\), w.credit_limit_credits`).
		WithArgs("tenant-a").
		WillReturnRows(pgxmock.NewRows([]string{"org_id", "org_name", "balance", "limit"}).
			AddRow(int64(113), "Org A", int64(50000), &orgLimit))
	mock.ExpectQuery(`SELECT u.id, u.username, COALESCE\(uw.balance_credits, 0\), uw.credit_limit_credits`).
		WithArgs("tenant-a").
		WillReturnRows(pgxmock.NewRows([]string{"user_id", "username", "balance", "limit"}).
			AddRow(int64(181), "alice", int64(20000), &userLimit))
	mock.ExpectQuery(`SELECT COALESCE\(balance_credits, 0\), credit_limit_credits`).
		WithArgs("tenant-a").
		WillReturnRows(pgxmock.NewRows([]string{"balance", "limit"}).
			AddRow(int64(100000), &tenantLimit))

	req := httptest.NewRequest(http.MethodGet, "/api/admin/billing/quotas/tenant-a/summary", nil)
	rec := httptest.NewRecorder()
	h.handleBillingQuota(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var resp threeTierQuotaSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode summary: %v body=%s", err, rec.Body.String())
	}
	if len(resp.Organizations) != 1 || resp.Organizations[0].LimitCredits == nil ||
		*resp.Organizations[0].LimitCredits != orgLimit {
		t.Fatalf("org limit_credits = %+v, want %d", resp.Organizations, orgLimit)
	}
	if len(resp.Users) != 1 || resp.Users[0].LimitCredits == nil ||
		*resp.Users[0].LimitCredits != userLimit {
		t.Fatalf("user limit_credits = %+v, want %d", resp.Users, userLimit)
	}
	if resp.TenantLimit == nil || *resp.TenantLimit != tenantLimit {
		t.Fatalf("tenant_limit = %v, want %d", resp.TenantLimit, tenantLimit)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestOrgUserQuotas_ReadbackIncludesLimitCredits 回归：组织用户配额接口同样
// 漏赋 limit_credits，此处钉住回读带限额。
func TestOrgUserQuotas_ReadbackIncludesLimitCredits(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)
	userLimit := int64(200)

	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM organizations WHERE id = \$1\)`).
		WithArgs(113).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`SELECT u.id, u.username, COALESCE\(uw.balance_credits, 0\), uw.credit_limit_credits`).
		WithArgs(113).
		WillReturnRows(pgxmock.NewRows([]string{"user_id", "username", "balance", "limit"}).
			AddRow(int64(181), "alice", int64(20000), &userLimit))

	req := httptest.NewRequest(http.MethodGet, "/api/admin/orgs/113/users/quotas", nil)
	rec := httptest.NewRecorder()
	h.handleOrgUserQuotas(rec, req, 113)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var out []threeTierUserQuota
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode org user quotas: %v body=%s", err, rec.Body.String())
	}
	if len(out) != 1 || out[0].LimitCredits == nil || *out[0].LimitCredits != userLimit {
		t.Fatalf("user limit_credits = %+v, want %d", out, userLimit)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}
