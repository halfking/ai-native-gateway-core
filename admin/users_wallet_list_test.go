package admin

// listUsers 钱包拼装回归（2026-12-03 真机 CDP 实证的缺陷修复）：
// 移动端 UserUsageView 详情页 selectedUser 来自 GET /api/users，此前该端点
// 不 join user_credit_wallets ⇒ wallet 键永远缺席（omitempty）⇒ 钱包卡
// 永远走「尚未配置」分支、表单永不渲染（fixture 行在库、UI 仍显示未配置）。
// 修复后：有行 = wallet 三元组；无行 = 键不存在（不造默认值，与 my_profile 同纪律）。
//
// ★ 这两例是「形态」判据：断 JSON 键的存在性 + 值三元组，不 mock 私有方法。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/pashagolub/pgxmock/v4"
)

func walletRows(bal int64, limit *int64, policy string) *pgxmock.Rows {
	return pgxmock.NewRows([]string{"id", "tenant_id", "username", "display_name", "email", "role", "roles", "enabled", "must_change_password", "last_login_at", "created_at", "org_id", "org_code", "org_name", "balance", "limit", "policy"}).
		AddRow(14, "acme", "acmeuser1", "Acme测试用户", "", "tenant_admin", []string{"tenant_admin"}, true, false, nil, nowPtr(), nil, nil, nil, bal, limit, policy)
}

func noWalletRows() *pgxmock.Rows {
	return pgxmock.NewRows([]string{"id", "tenant_id", "username", "display_name", "email", "role", "roles", "enabled", "must_change_password", "last_login_at", "created_at", "org_id", "org_code", "org_name", "balance", "limit", "policy"}).
		AddRow(15, "default", "plainuser", "无钱包用户", "", "tenant_admin", []string{"tenant_admin"}, true, false, nil, nowPtr(), nil, nil, nil, int64(0), (*int64)(nil), "warn")
}

// 有钱包行 ⇒ 列表项带 wallet 三元组（balance/limit/policy 与库一致）。
func TestListUsersWalletRowPresent(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()
	h := &Handler{usersDB: mock, orgPolicyDB: mock}

	fifty := int64(50)
	mock.ExpectQuery(regexp.QuoteMeta(`FROM users u`)).
		WillReturnRows(walletRows(200, &fifty, "warn"))
	// 哨兵存在性查询（判「库里真有行」）
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM user_credit_wallets WHERE user_id = $1`)).
		WithArgs(14).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(1))

	req := superAdminRequest(http.MethodGet, "/api/users", "")
	rec := httptest.NewRecorder()
	h.listUsers(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var users []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &users); err != nil {
		t.Fatalf("response not array: %v", err)
	}
	if len(users) != 1 {
		t.Fatalf("users len = %d, want 1", len(users))
	}
	w, ok := users[0]["wallet"].(map[string]any)
	if !ok {
		t.Fatalf("wallet key missing (defect shape): %v", users[0])
	}
	if w["balance_credits"].(float64) != 200 {
		t.Fatalf("balance_credits = %v, want 200", w["balance_credits"])
	}
	if w["credit_limit_credits"].(float64) != 50 {
		t.Fatalf("credit_limit_credits = %v, want 50", w["credit_limit_credits"])
	}
	if w["credit_policy"] != "warn" {
		t.Fatalf("credit_policy = %v, want warn", w["credit_policy"])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// 无钱包行 ⇒ wallet 键**不存在**（omitempty；不造默认值）。
func TestListUsersNoWalletRowOmitsKey(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()
	h := &Handler{usersDB: mock, orgPolicyDB: mock}

	mock.ExpectQuery(regexp.QuoteMeta(`FROM users u`)).
		WillReturnRows(noWalletRows())
	// 哨兵查询：无行（0 rows）
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM user_credit_wallets WHERE user_id = $1`)).
		WithArgs(15).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}))

	req := superAdminRequest(http.MethodGet, "/api/users", "")
	rec := httptest.NewRecorder()
	h.listUsers(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var users []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &users); err != nil {
		t.Fatalf("response not array: %v", err)
	}
	if len(users) != 1 {
		t.Fatalf("users len = %d, want 1", len(users))
	}
	if _, exists := users[0]["wallet"]; exists {
		t.Fatalf("wallet key must be ABSENT when no row (omitempty contract), got: %v", users[0]["wallet"])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// tenant_admin 作用域：WHERE u.tenant_id = $1 仍生效（join 不得改变隔离口径）。
func TestListUsersTenantScopeStillFiltered(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()
	h := &Handler{usersDB: mock, orgPolicyDB: mock}

	mock.ExpectQuery(regexp.QuoteMeta(`WHERE u.tenant_id = $1`)).
		WithArgs("chenb").
		WillReturnRows(noWalletRows())
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM user_credit_wallets WHERE user_id = $1`)).
		WithArgs(15).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}))

	req := SetAuthContext(httptest.NewRequest(http.MethodGet, "/api/users", nil), &AuthContext{
		UserID: 9, TenantID: "chenb", Username: "chenb_admin", Role: RoleTenantAdmin, IsJWT: true,
	})
	rec := httptest.NewRecorder()
	h.listUsers(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var users []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &users); err != nil {
		t.Fatalf("response not array: %v", err)
	}
	if len(users) != 1 {
		t.Fatalf("users len = %d, want 1", len(users))
	}
	if _, exists := users[0]["wallet"]; exists {
		t.Fatalf("wallet key must be ABSENT for user without row")
	}
	// 租户参数必须真被用到（pgxmock 对 args 逐参校验，漏 WHERE 直接红）
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
	_ = context.Background()
}
