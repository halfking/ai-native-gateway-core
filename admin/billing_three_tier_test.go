package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
