package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
)

// ★ 2026-12-29（R-L463-1 同族缺口）：patchKey（PATCH /api/keys/{id}）的 owner_user
// 归属校验（fail-closed 400，与 createKey 同口径）。
//
// 背景：createKey 已在 2026-12-23 补上「owner 必须属于目标租户」（R-L463-1），但
// 同一张表的 PATCH 写路径仍可把 owner_user 改成任意值且不校验归属 ⇒ 写进一个解析
// 不到的 owner 后，三级扣减会静默降级为只扣租户层（报告 §8.5 登记的同族缺口）。
//
// 新口径（owner 裁决）：PATCH 带 owner_user 时，该用户名必须存在于 key 所在租户的
// users 表，否则 400 且不写库；空串/纯空白同样 400；不带 owner_user 的 PATCH 行为不变。

func newPatchOwnerTestHandler(t *testing.T) (*Handler, pgxmock.PgxPoolIface) {
	t.Helper()
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	t.Cleanup(mock.Close)
	return &Handler{keyPatchOverride: mock}, mock
}

// callPatchKeyAsSuperAdmin 以 super_admin 调 patchKey（跳过 assertKeyTenantScope 的
// tenant_admin 查询，让断言聚焦在 owner 归属校验与 UPDATE 形状上）。
func callPatchKeyAsSuperAdmin(t *testing.T, h *Handler, id int, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, "/api/keys/70", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = SetAuthContext(req, &AuthContext{
		UserID:   1,
		TenantID: "default",
		Username: "root",
		Role:     "super_admin",
	})
	rec := httptest.NewRecorder()
	h.patchKey(rec, req, id)
	return rec
}

// TestPatchKey_RejectsOwnerNotBelongingToTenant：owner_user 不属于 key 所在租户 ⇒
// 400 fail-closed，错误文案点名归属，且不得发生任何 UPDATE。
func TestPatchKey_RejectsOwnerNotBelongingToTenant(t *testing.T) {
	h, mock := newPatchOwnerTestHandler(t)

	mock.ExpectQuery(`SELECT tenant_id FROM api_keys WHERE id = \$1`).
		WithArgs(70).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow("tenant-a"))
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM users WHERE tenant_id = \$1 AND username = \$2\)`).
		WithArgs("tenant-a", "admin").
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(false))

	rec := callPatchKeyAsSuperAdmin(t, h, 70, `{"owner_user":"admin"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("owner 不属于 key 所在租户必须 400: got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "does not belong to tenant") {
		t.Fatalf("错误文案必须点名归属问题: body=%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("归属校验拒绝后不得再访问数据库（不得执行 UPDATE）: %v", err)
	}
}

// TestPatchKey_AcceptsOwnerBelongingToTenant：owner_user 属于 key 所在租户 ⇒ 原样落库。
func TestPatchKey_AcceptsOwnerBelongingToTenant(t *testing.T) {
	h, mock := newPatchOwnerTestHandler(t)

	mock.ExpectQuery(`SELECT tenant_id FROM api_keys WHERE id = \$1`).
		WithArgs(70).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow("tenant-a"))
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM users WHERE tenant_id = \$1 AND username = \$2\)`).
		WithArgs("tenant-a", "bob").
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec(`UPDATE api_keys SET owner_user = \$1 WHERE id = \$2`).
		WithArgs("bob", 70).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	rec := callPatchKeyAsSuperAdmin(t, h, 70, `{"owner_user":"bob"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner 属于 key 所在租户必须 200: got %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("落库语句必须恰好是期望的那一条（owner=校验过的 bob）: %v", err)
	}
}

// TestPatchKey_RejectsEmptyOwnerWithoutDB：owner_user 为空串/纯空白 ⇒ 400，且在任何
// DB 查询之前拒绝（不得把 owner 清成解析不到的空值）。
func TestPatchKey_RejectsEmptyOwnerWithoutDB(t *testing.T) {
	h, mock := newPatchOwnerTestHandler(t)

	rec := callPatchKeyAsSuperAdmin(t, h, 70, `{"owner_user":"   "}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("空 owner_user 必须 400: got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "owner_user must not be empty") {
		t.Fatalf("错误文案必须点名 owner_user 空值: body=%s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("空值拒绝路径不得触碰数据库: %v", err)
	}
}

// TestPatchKey_OtherFieldsSkipOwnerValidation：不带 owner_user 的 PATCH 不触发归属
// 校验，UPDATE 语句形状与旧版一致（只更新传入的字段）。
func TestPatchKey_OtherFieldsSkipOwnerValidation(t *testing.T) {
	h, mock := newPatchOwnerTestHandler(t)

	mock.ExpectExec(`UPDATE api_keys SET remark = \$1 WHERE id = \$2`).
		WithArgs("hold", 70).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	rec := callPatchKeyAsSuperAdmin(t, h, 70, `{"remark":"hold"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("不带 owner_user 的 PATCH 必须照常 200: got %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("不带 owner_user 时不得产生额外查询: %v", err)
	}
}

// TestPatchKey_OwnerValidationKeyMissingReturns404：带 owner_user 但 key 不存在 ⇒ 404，
// 且不做归属查询、不写库。
func TestPatchKey_OwnerValidationKeyMissingReturns404(t *testing.T) {
	h, mock := newPatchOwnerTestHandler(t)

	mock.ExpectQuery(`SELECT tenant_id FROM api_keys WHERE id = \$1`).
		WithArgs(999).
		WillReturnError(pgx.ErrNoRows)

	rec := callPatchKeyAsSuperAdmin(t, h, 999, `{"owner_user":"bob"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("key 不存在必须 404: got %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("key 不存在时不得再做归属查询或 UPDATE: %v", err)
	}
}
