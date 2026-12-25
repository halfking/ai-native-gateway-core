package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
)

func newQuotaMock(t *testing.T) (pgxmock.PgxPoolIface, *QuotaCheckMiddleware) {
	t.Helper()
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("unmet expectations: %v", err)
		}
		mock.Close()
	})
	return mock, &QuotaCheckMiddleware{pool: mock}
}

type quotaTierWallet struct {
	Present  bool
	Balance  int64
	HasLimit bool
	Limit    int64
	Policy   string
}

func unlimitedWarn(balance int64) quotaTierWallet {
	return quotaTierWallet{Present: true, Balance: balance, Policy: "warn"}
}

func absentWallet() quotaTierWallet {
	return quotaTierWallet{Policy: "warn"}
}

func quotaMockRows(orgID int, tenant, org, user quotaTierWallet) *pgxmock.Rows {
	return pgxmock.NewRows([]string{
		"org_id",
		"has_tenant_wallet", "tenant_balance", "has_tenant_limit", "tenant_limit", "tenant_policy",
		"has_org_wallet", "org_balance", "has_org_limit", "org_limit", "org_policy",
		"has_user_wallet", "user_balance", "has_user_limit", "user_limit", "user_policy",
	}).AddRow(
		orgID,
		tenant.Present, tenant.Balance, tenant.HasLimit, tenant.Limit, tenant.Policy,
		org.Present, org.Balance, org.HasLimit, org.Limit, org.Policy,
		user.Present, user.Balance, user.HasLimit, user.Limit, user.Policy,
	)
}

// 2026-12-25: 三级配额检查合并为单条 JOIN 查询（原 4 条串行往返）。
// 以下用例钉住：只查一次、阻断层级按 tenant→org→user 先到先返回、缺失
// 钱包降级放行、用户不存在时返回错误（Wrap 侧 fail-open）。

func TestCheckThreeTierQuotaBlocksTenant(t *testing.T) {
	mock, mw := newQuotaMock(t)
	blocking := quotaTierWallet{Present: true, Balance: 100, HasLimit: true, Limit: 500, Policy: "block"}
	mock.ExpectQuery("FROM users u").
		WithArgs("alice", "t-load").
		WillReturnRows(quotaMockRows(7, blocking, blocking, blocking))

	res, err := mw.checkThreeTierQuota(context.Background(), "t-load", "alice", 1000)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Allowed || res.BlockedLevel != "tenant" {
		t.Fatalf("expected tenant block, got allowed=%v level=%q", res.Allowed, res.BlockedLevel)
	}
	if res.TenantBalance != 100 || res.TenantLimit == nil || *res.TenantLimit != 500 {
		t.Fatalf("tenant fields = %d / %v", res.TenantBalance, res.TenantLimit)
	}
	// 与拆分版一致：阻断即返回，后续层级字段未被填充。
	if res.OrgBalance != 0 || res.UserBalance != 0 {
		t.Fatalf("post-block tiers must stay unfilled, got org=%d user=%d", res.OrgBalance, res.UserBalance)
	}
}

func TestCheckThreeTierQuotaBlocksOrg(t *testing.T) {
	mock, mw := newQuotaMock(t)
	orgBlock := quotaTierWallet{Present: true, Balance: 100, HasLimit: true, Limit: 9000, Policy: "block"}
	mock.ExpectQuery("FROM users u").
		WithArgs("bob", "t-load").
		WillReturnRows(quotaMockRows(11, unlimitedWarn(5000), orgBlock, orgBlock))

	res, err := mw.checkThreeTierQuota(context.Background(), "t-load", "bob", 1000)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Allowed || res.BlockedLevel != "org" {
		t.Fatalf("expected org block, got allowed=%v level=%q", res.Allowed, res.BlockedLevel)
	}
	if res.TenantBalance != 5000 || res.OrgBalance != 100 {
		t.Fatalf("balances tenant=%d org=%d", res.TenantBalance, res.OrgBalance)
	}
	if res.UserBalance != 0 {
		t.Fatalf("user tier must stay unfilled after org block, got %d", res.UserBalance)
	}
}

func TestCheckThreeTierQuotaBlocksUser(t *testing.T) {
	mock, mw := newQuotaMock(t)
	userBlock := quotaTierWallet{Present: true, Balance: 100, HasLimit: true, Limit: 9000, Policy: "block"}
	mock.ExpectQuery("FROM users u").
		WithArgs("carol", "t-load").
		WillReturnRows(quotaMockRows(11, unlimitedWarn(5000), unlimitedWarn(5000), userBlock))

	res, err := mw.checkThreeTierQuota(context.Background(), "t-load", "carol", 1000)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Allowed || res.BlockedLevel != "user" {
		t.Fatalf("expected user block, got allowed=%v level=%q", res.Allowed, res.BlockedLevel)
	}
	if res.UserBalance != 100 || res.UserLimit == nil || *res.UserLimit != 9000 {
		t.Fatalf("user fields = %d / %v", res.UserBalance, res.UserLimit)
	}
}

func TestCheckThreeTierQuotaAllowsWhenWalletsAbsent(t *testing.T) {
	mock, mw := newQuotaMock(t)
	mock.ExpectQuery("FROM users u").
		WithArgs("dave", "t-load").
		WillReturnRows(quotaMockRows(0, absentWallet(), absentWallet(), absentWallet()))

	res, err := mw.checkThreeTierQuota(context.Background(), "t-load", "dave", 1000)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Allowed {
		t.Fatalf("missing wallets must degrade to allow, got level=%q", res.BlockedLevel)
	}
}

func TestCheckThreeTierQuotaUnlimitedLimitAllows(t *testing.T) {
	mock, mw := newQuotaMock(t)
	mock.ExpectQuery("FROM users u").
		WithArgs("erin", "t-load").
		WillReturnRows(quotaMockRows(3, unlimitedWarn(5000), unlimitedWarn(5000), unlimitedWarn(5000)))

	res, err := mw.checkThreeTierQuota(context.Background(), "t-load", "erin", 1000)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Allowed {
		t.Fatalf("warn policy with sufficient balance must allow")
	}
	if res.TenantLimit != nil || res.OrgLimit != nil || res.UserLimit != nil {
		t.Fatalf("unlimited limits must stay nil")
	}
}

func TestCheckThreeTierQuotaReturnsErrorWhenUserMissing(t *testing.T) {
	mock, mw := newQuotaMock(t)
	mock.ExpectQuery("FROM users u").
		WithArgs("missing", "t-load").
		WillReturnError(pgx.ErrNoRows)

	res, err := mw.checkThreeTierQuota(context.Background(), "t-load", "missing", 1000)
	if err == nil || res != nil {
		t.Fatalf("expected error/nil result, got res=%v err=%v", res, err)
	}
}

func TestQuotaCheckMiddlewareWrapFailsOpenWhenUserMissing(t *testing.T) {
	mock, mw := newQuotaMock(t)
	mock.ExpectQuery("FROM users u").
		WithArgs("ghost", "t-load").
		WillReturnError(pgx.ErrNoRows)

	nextCalled := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}"))
	ctx := context.WithValue(req.Context(), tenantIDCtxKey, "t-load")
	ctx = context.WithValue(ctx, ownerUserCtxKey, "ghost")
	req = req.WithContext(ctx)
	rr := httptest.NewRecorder()

	mw.Wrap(next).ServeHTTP(rr, req)

	if !nextCalled || rr.Code != http.StatusOK {
		t.Fatalf("expected fail-open pass-through, next=%v code=%d", nextCalled, rr.Code)
	}
}

func TestQuotaCheckMiddlewareWrapBlocksWith429(t *testing.T) {
	mock, mw := newQuotaMock(t)
	tenantBlock := quotaTierWallet{Present: true, Balance: 10, Policy: "block"}
	mock.ExpectQuery("FROM users u").
		WithArgs("frank", "t-load").
		WillReturnRows(quotaMockRows(3, tenantBlock, absentWallet(), absentWallet()))

	nextCalled := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}"))
	ctx := context.WithValue(req.Context(), tenantIDCtxKey, "t-load")
	ctx = context.WithValue(ctx, ownerUserCtxKey, "frank")
	req = req.WithContext(ctx)
	rr := httptest.NewRecorder()

	mw.Wrap(next).ServeHTTP(rr, req)

	if nextCalled {
		t.Fatalf("blocked request must not reach next handler")
	}
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rr.Code)
	}
	if got := rr.Header().Get("Retry-After"); got == "" {
		t.Fatalf("missing Retry-After header")
	}
	if !strings.Contains(rr.Body.String(), "quota_exceeded") {
		t.Fatalf("body = %s", rr.Body.String())
	}
}
