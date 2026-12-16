package admin

// 监控面真实数据接口判据（2026-12-16 多级额度核实修复，缺口 #4）。
//
// 钉住两个原先是假数据/假随机数的端点现在走真实 SQL 聚合：
//   - GET /api/admin/billing/usage-stats → usage_facts 聚合（不再硬编码 50000）；
//   - GET /api/admin/billing/quotas/{tenant}/window-trend → usage_facts 按 UTC
//     日聚合 + 缺失日期补 0。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"
)

func TestUsageStats_AggregatesRealUsageFacts(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	mock.ExpectQuery("FROM usage_facts").
		WithArgs(pgxmock.AnyArg(), pgxmock.AnyArg(), "acme").
		WillReturnRows(pgxmock.NewRows([]string{
			"model_count", "total_requests", "total_tokens", "input_tokens",
			"output_tokens", "cache_tokens", "consumed_credits", "success_requests",
		}).AddRow(int64(2), int64(10), int64(1000), int64(600), int64(400), int64(150), int64(77), int64(9)))

	req := httptest.NewRequest(http.MethodGet,
		"/api/admin/billing/usage-stats?scope=tenant&tenant_id=acme", nil)
	rec := httptest.NewRecorder()
	h.handleUsageStats(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got UsageStats
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("bad json: %v", err)
	}
	if got.TotalRequests != 10 || got.ConsumedCredits != 77 || got.ModelCount != 2 {
		t.Fatalf("unexpected stats: %+v", got)
	}
	if got.SuccessRate != 90 || got.CacheRate != 25 {
		t.Fatalf("rates mismatch: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestUsageStats_InvalidScopeIs400(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/billing/usage-stats?scope=bogus", nil)
	rec := httptest.NewRecorder()
	h.handleUsageStats(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", rec.Code)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("no SQL expected: %v", err)
	}
}

func TestWindowTrend_PadsMissingDaysAndAggregatesUsageFacts(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM tenants").
		WithArgs("acme").
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	// 返回“今天”一天的真实聚合行；其它天由端点补 0。
	today := time.Now().UTC().Format("2006-01-02")
	mock.ExpectQuery("FROM usage_facts").
		WithArgs("acme", pgxmock.AnyArg(), pgxmock.AnyArg()).
		WillReturnRows(pgxmock.NewRows([]string{"day", "requests", "tokens", "credits"}).
			AddRow(today, int64(3), int64(300), int64(45)))

	req := httptest.NewRequest(http.MethodGet,
		"/api/admin/billing/quotas/acme/window-trend?days=7", nil)
	rec := httptest.NewRecorder()
	h.handleWindowQuotaTrend(rec, req, "acme")

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp windowTrendResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bad json: %v", err)
	}
	if resp.Days != 7 || len(resp.Points) != 7 {
		t.Fatalf("want 7 points, got %+v", resp)
	}
	if resp.Points[6].Date != today || resp.Points[6].Credits != 45 || resp.Points[6].Requests != 3 {
		t.Fatalf("today point mismatch: %+v", resp.Points[6])
	}
	zeroDays := 0
	for _, p := range resp.Points[:6] {
		if p.Credits == 0 && p.Requests == 0 && p.Tokens == 0 {
			zeroDays++
		}
	}
	if zeroDays != 6 {
		t.Fatalf("missing days must be padded with zero, got %+v", resp.Points)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestWindowTrend_UnknownTenantIs404(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)
	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM tenants").
		WithArgs("nope").
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(false))

	req := httptest.NewRequest(http.MethodGet, "/api/admin/billing/quotas/nope/window-trend", nil)
	rec := httptest.NewRecorder()
	h.handleWindowQuotaTrend(rec, req, "nope")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s, want 404", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestUsageStats_TenantScopeRequiresTenantID(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/billing/usage-stats?scope=tenant", nil)
	rec := httptest.NewRecorder()
	h.handleUsageStats(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s, want 400 (不得静默聚合全租户)", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("no SQL expected: %v", err)
	}
}
