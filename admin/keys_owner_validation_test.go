package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
)

// ★ 2026-12-23（R-L463-1）：createKey 的 owner_user 解析与租户归属校验。
//
// 背景：三级扣减按 (tenant_id, owner_user) 在 users 表解析用户/组织；旧实现
// 未传 owner_user 时默认 "admin" 且从不校验归属 ⇒ owner 解析不到就静默降级为
// 只扣租户层（组织/用户层永不扣）。211 实测 189 把活跃 key 中 117 把的 owner
// 在本租户 users 表不存在（79 非空 + 38 空）。
//
// 新口径：未传 owner_user 默认取调用者用户名；显式传入者原样采用；两者都必须
// 属于目标租户（否则 400 fail-closed，不再是静默落库一个查不到的 owner）。

// keyInsertArgsWithOwner 与 keyInsertArgs 同形，但把第 6 位参数（owner_user）钉成 owner。
func keyInsertArgsWithOwner(owner string) []any {
	args := []any{5, "tenant-a"}
	// hash / prefix / ciphertext
	args = append(args, pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg())
	args = append(args, owner)
	// budget_usd / rate_limit_rpm / remark / key_alias
	args = append(args, pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg())
	return append(args, pgxmock.AnyArg()) // capabilities (jsonb), 恒最后一位
}

// callCreateKeyAs 以指定用户名（和角色）调 createKey。
func callCreateKeyAs(t *testing.T, h *Handler, username, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/keys", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = SetAuthContext(req, &AuthContext{
		UserID:   7,
		TenantID: "tenant-a",
		Username: username,
		Role:     "tenant_admin",
	})
	rec := httptest.NewRecorder()
	h.createKey(rec, req)
	env := map[string]any{}
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("200 响应必须是 JSON 信封: %v body=%s", err, rec.Body.String())
		}
	}
	return rec, env
}

// TestCreateKey_DefaultsOwnerToCallerUsername：未传 owner_user ⇒ 默认取调用者用户名，
// 落库 owner_user 必须是调用者（不再是旧版的 'admin'）。
func TestCreateKey_DefaultsOwnerToCallerUsername(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()
	h := &Handler{keyCreateDB: mock, teamGuardDB: mock}

	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM users WHERE tenant_id = \$1 AND username = \$2\)`).
		WithArgs("tenant-a", "alice").
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`SELECT id FROM applications WHERE code = \$1 AND tenant_id = \$2`).
		WithArgs("default", "tenant-a").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(5))
	mock.ExpectQuery(`FROM api_keys`).
		WithArgs(5, "tenant-a", "caller-default").
		WillReturnError(pgx.ErrNoRows)
	mock.ExpectQuery(personalKeyInsertPattern).
		WithArgs(keyInsertArgsWithOwner("alice")...).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(70))

	rec, env := callCreateKeyAs(t, h, "alice",
		`{"key_alias":"caller-default","budget_usd":1,"rate_limit_rpm":30}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("未传 owner_user 且调用者属于本租户必须建得出来: got %d body=%s", rec.Code, rec.Body.String())
	}
	if env["id"].(float64) != 70 {
		t.Fatalf("必须回新建的 id: id=%v", env["id"])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("落库语句必须恰好是期望的那一条（owner=调用者）: %v", err)
	}
}

// TestCreateKey_ExplicitOwnerMustBelongToTenant：显式传入的 owner_user 不属于目标租户 ⇒
// 400 fail-closed，且不得发生任何写库动作。
func TestCreateKey_ExplicitOwnerMustBelongToTenant(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()
	h := &Handler{keyCreateDB: mock, teamGuardDB: mock}

	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM users WHERE tenant_id = \$1 AND username = \$2\)`).
		WithArgs("tenant-a", "admin").
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(false))

	rec, _ := callCreateKeyAs(t, h, "alice", `{"key_alias":"bad-owner","owner_user":"admin"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("owner 不属于目标租户必须 400: got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "does not belong to tenant") {
		t.Fatalf("错误文案必须点名归属问题: body=%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("归属校验拒绝后不得再访问数据库: %v", err)
	}
}

// TestCreateKey_ExplicitOwnerAcceptedWhenBelongsToTenant：显式传入且属于目标租户的
// owner_user 必须原样落库（不被调用者覆盖）。
func TestCreateKey_ExplicitOwnerAcceptedWhenBelongsToTenant(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()
	h := &Handler{keyCreateDB: mock, teamGuardDB: mock}

	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM users WHERE tenant_id = \$1 AND username = \$2\)`).
		WithArgs("tenant-a", "bob").
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`SELECT id FROM applications WHERE code = \$1 AND tenant_id = \$2`).
		WithArgs("default", "tenant-a").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(5))
	mock.ExpectQuery(`FROM api_keys`).
		WithArgs(5, "tenant-a", "explicit-owner").
		WillReturnError(pgx.ErrNoRows)
	mock.ExpectQuery(personalKeyInsertPattern).
		WithArgs(keyInsertArgsWithOwner("bob")...).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(71))

	rec, _ := callCreateKeyAs(t, h, "alice", `{"key_alias":"explicit-owner","owner_user":"bob"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("显式 owner 属于本租户必须建得出来: got %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("落库语句必须恰好是期望的那一条（owner=显式传入者）: %v", err)
	}
}

// TestCreateKey_CallerNotInTargetTenantRequiresExplicitOwner：调用者不属于目标租户
// （如跨租户的 super_admin）且未传 owner_user ⇒ 400 并要求显式指定，不得静默落库。
func TestCreateKey_CallerNotInTargetTenantRequiresExplicitOwner(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()
	h := &Handler{keyCreateDB: mock, teamGuardDB: mock}

	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM users WHERE tenant_id = \$1 AND username = \$2\)`).
		WithArgs("tenant-a", "root").
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(false))

	rec, _ := callCreateKeyAs(t, h, "root", `{"key_alias":"cross-tenant"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("调用者不属于目标租户且未传 owner 必须 400: got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "specify owner_user explicitly") {
		t.Fatalf("错误文案必须说明要显式指定 owner_user: body=%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("拒绝后不得再访问数据库: %v", err)
	}
}

// TestCreateKey_RejectsMissingUsernameWithoutDB：AuthContext 没有用户名且未传 owner_user
// ⇒ 400，且在任何 DB 查询之前拒绝。
func TestCreateKey_RejectsMissingUsernameWithoutDB(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()
	h := &Handler{keyCreateDB: mock, teamGuardDB: mock}

	rec, _ := callCreateKeyAs(t, h, "", `{"key_alias":"no-caller"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("无用户名且未传 owner_user 必须 400: got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "owner_user is required") {
		t.Fatalf("错误文案必须点名 owner_user: body=%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("无用户名拒绝路径不得触碰数据库: %v", err)
	}
}
