package admin

// 真库行为判据（TEST_DATABASE_URL；无则跳过）：W4 模型 DELETE + PATCH status。
//
// 只在本连接 pg_temp 建临时表（不碰目标库任何 public 表 / schema），
// 验证 pgxmock 覆不到的几处真语义：
//   - 事务 + SELECT ... FOR UPDATE + UPDATE ... RETURNING-free 真落库；
//   - routing_audit_log 真插行，幂等分支真的不插第二行；
//   - PATCH status=active 真清掉删除哨兵、且只清哨兵（不碰别的 disabled_reason）；
//   - 再次 DELETE 会重新产出 model.deleted 审计。

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestModelDeleteAndPatchStatusPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp"
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(ctx, `
		CREATE TEMP TABLE models_canonical (
			id bigint PRIMARY KEY,
			status text NOT NULL DEFAULT 'active',
			disabled_reason text,
			updated_at timestamptz DEFAULT now(),
			CONSTRAINT models_canonical_status_check CHECK (status IN ('active','disabled','deprecated','hidden'))
		);
		CREATE TEMP TABLE routing_audit_log (
			actor text, action text, target_type text, target_id int, after_json jsonb
		);
		INSERT INTO models_canonical (id, status, disabled_reason) VALUES
			(1, 'active', NULL),
			(2, 'disabled', NULL),
			(3, 'disabled', 'deleted_via_api'),
			(4, 'disabled', 'manual-ops');
	`); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db}

	auditCount := func(id int) int {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM routing_audit_log
			WHERE action = 'model.deleted' AND target_type = 'model' AND target_id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	rowState := func(id int) (string, sql.NullString) {
		t.Helper()
		var status string
		var reason sql.NullString
		if err := db.QueryRow(ctx, `SELECT status, disabled_reason FROM models_canonical WHERE id = $1`, id).Scan(&status, &reason); err != nil {
			t.Fatal(err)
		}
		return status, reason
	}
	callDelete := func(id int, wantCode int, wantMessage string) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.deleteModel(rec, deleteModelReq(id), id)
		if rec.Code != wantCode {
			t.Fatalf("DELETE id=%d status=%d want %d body=%s", id, rec.Code, wantCode, rec.Body.String())
		}
		if wantMessage != "" && !strings.Contains(rec.Body.String(), `"message":"`+wantMessage+`"`) {
			t.Fatalf("DELETE id=%d body=%s want message %q", id, rec.Body.String(), wantMessage)
		}
	}
	callPatchStatus := func(id int, status string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, "/api/models/"+strconv.Itoa(id),
			strings.NewReader(`{"status":"`+status+`"}`))
		req = SetAuthContext(req, &AuthContext{TenantID: "default", Username: "ops-admin", Role: RoleSuperAdmin, IsJWT: true})
		rec := httptest.NewRecorder()
		h.updateModel(rec, req, id)
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH id=%d status=%d want 200 body=%s", id, rec.Code, rec.Body.String())
		}
	}

	// ① active → 首次 DELETE：软删 + 哨兵 + 1 条 model.deleted 审计
	callDelete(1, http.StatusOK, "deleted")
	if st, reason := rowState(1); st != "disabled" || !reason.Valid || reason.String != modelDeletedDisabledReason {
		t.Fatalf("row 1 after delete = (%s, %+v), want (disabled, %s)", st, reason, modelDeletedDisabledReason)
	}
	if n := auditCount(1); n != 1 {
		t.Fatalf("audit rows for id=1 = %d, want 1", n)
	}
	var auditActor, auditPrev, auditSoft string
	if err := db.QueryRow(ctx, `SELECT actor, after_json->>'soft_deleted', after_json->>'previous_status'
		FROM routing_audit_log WHERE action='model.deleted' AND target_id=1`).Scan(&auditActor, &auditSoft, &auditPrev); err != nil {
		t.Fatal(err)
	}
	if auditActor != "ops-admin" || auditSoft != "true" || auditPrev != "active" {
		t.Fatalf("audit row wrong: actor=%q soft=%q prev=%q", auditActor, auditSoft, auditPrev)
	}

	// ② 重复 DELETE：幂等 already deleted，不再写第二条审计
	callDelete(1, http.StatusOK, "already deleted")
	if n := auditCount(1); n != 1 {
		t.Fatalf("idempotent DELETE wrote audit: rows=%d, want 1", n)
	}

	// ③ PATCH 禁用（无哨兵）不是已删：首次 DELETE 仍要 UPDATE + 写审计
	callDelete(2, http.StatusOK, "deleted")
	if st, reason := rowState(2); st != "disabled" || !reason.Valid || reason.String != modelDeletedDisabledReason {
		t.Fatalf("row 2 after delete = (%s, %+v), want (disabled, %s)", st, reason, modelDeletedDisabledReason)
	}
	if n := auditCount(2); n != 1 {
		t.Fatalf("PATCH-disabled row first DELETE audit rows = %d, want 1", n)
	}

	// ④ 已带哨兵的行：直接幂等，不写审计
	callDelete(3, http.StatusOK, "already deleted")
	if n := auditCount(3); n != 0 {
		t.Fatalf("sentinel row DELETE audit rows = %d, want 0", n)
	}

	// ⑤ 不存在 ⇒ 404，不写审计
	callDelete(999, http.StatusNotFound, "")
	if n := auditCount(999); n != 0 {
		t.Fatalf("404 delete audit rows = %d, want 0", n)
	}

	// ⑥ PATCH status=active 恢复：清删除哨兵；再次 DELETE 重新产出审计
	callPatchStatus(1, "active")
	if st, reason := rowState(1); st != "active" || reason.Valid {
		t.Fatalf("row 1 after PATCH active = (%s, %+v), want (active, NULL)", st, reason)
	}
	callDelete(1, http.StatusOK, "deleted")
	if n := auditCount(1); n != 2 {
		t.Fatalf("re-delete after restore audit rows = %d, want 2", n)
	}

	// ⑦ PATCH status=disabled 不写哨兵（不伪造「DELETE 过」）
	callPatchStatus(4, "active")
	if st, reason := rowState(4); st != "active" || !reason.Valid || reason.String != "manual-ops" {
		t.Fatalf("row 4 PATCH active must keep non-sentinel reason: (%s, %+v)", st, reason)
	}
	callPatchStatus(4, "disabled")
	if st, reason := rowState(4); st != "disabled" || !reason.Valid || reason.String != "manual-ops" {
		t.Fatalf("row 4 PATCH disabled must not touch reason: (%s, %+v)", st, reason)
	}
}
