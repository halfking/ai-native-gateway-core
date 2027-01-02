package admin

// W4 后续判据（2026-12-30）：凭据模型创建路径的 patchCanonicalCaps 写
// models_canonical.status 后必须与 updateModel status 分支同口径：
//   - 写成功后失效候选缓存（主候选/别名 SQL 按 COALESCE(mc.status,'active') 过滤）；
//   - status 非 disabled 时只清删除哨兵 disabled_reason，其它值保留；
//   - status 为空串（trim 后）不写库、不改缓存；
//   - 既有 modality/multimodal_caps/reasoning_caps 分支行为不变。

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPatchCanonicalCapsStatusInvalidatesCandidateCache(t *testing.T) {
	src, err := os.ReadFile("credential_models_dto.go")
	if err != nil {
		t.Fatal(err)
	}
	lines := codeLinesOf(string(src))

	anchor := -1
	for i, line := range lines {
		if strings.Contains(line, "UPDATE models_canonical SET status = $1, updated_at = NOW() WHERE id = $2") {
			anchor = i
			break
		}
	}
	if anchor < 0 {
		t.Fatal("credential_models_dto.go missing the status UPDATE statement")
	}
	depthBefore := 0
	for i := 0; i < anchor; i++ {
		depthBefore += strings.Count(lines[i], "{") - strings.Count(lines[i], "}")
	}
	depth := depthBefore
	found := false
	var branch []string
	for i := anchor; i < len(lines); i++ {
		if strings.Contains(lines[i], "provider.InvalidateAllCandidateCache()") {
			found = true
		}
		branch = append(branch, lines[i])
		after := depth + strings.Count(lines[i], "{") - strings.Count(lines[i], "}")
		if after < depthBefore {
			branch = branch[:len(branch)-1]
			break
		}
		depth = after
	}
	if !found {
		t.Errorf("patchCanonicalCaps status write must invalidate the candidate cache " +
			"inside the `if req.CanonicalStatus != nil` branch (candidate/alias SQL " +
			"filters on COALESCE(mc.status,'active'))")
	}
	text := strings.Join(branch, "\n")
	inv := strings.Index(text, "provider.InvalidateAllCandidateCache()")
	clear := strings.Index(text, "disabled_reason = NULL")
	if inv < 0 || clear < 0 || inv > clear {
		t.Errorf("cache invalidation must run right after the status UPDATE and before the sentinel-clear UPDATE (inv=%d clear=%d)", inv, clear)
	}
}

func TestPatchCanonicalCapsStatusPostgres(t *testing.T) {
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
		INSERT INTO models_canonical (id, status, disabled_reason) VALUES
			(1, 'active', NULL),
			(2, 'disabled', 'deleted_via_api'),
			(3, 'disabled', 'manual-ops'),
			(4, 'active', NULL);
	`); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db}
	strPtr := func(s string) *string { return &s }
	patch := func(id int, status *string) error {
		return h.patchCanonicalCaps(ctx, id, createCredentialModelReq{CanonicalStatus: status})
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

	// active → deprecated
	if err := patch(1, strPtr("deprecated")); err != nil {
		t.Fatal(err)
	}
	if st, reason := rowState(1); st != "deprecated" || reason.Valid {
		t.Fatalf("row1 = (%s,%+v), want (deprecated,NULL)", st, reason)
	}

	// 哨兵态恢复 active ⇒ 清哨兵
	if err := patch(2, strPtr("active")); err != nil {
		t.Fatal(err)
	}
	if st, reason := rowState(2); st != "active" || reason.Valid {
		t.Fatalf("row2 = (%s,%+v), want (active,NULL)", st, reason)
	}

	// 非哨兵原因保留
	if err := patch(3, strPtr("active")); err != nil {
		t.Fatal(err)
	}
	if st, reason := rowState(3); st != "active" || !reason.Valid || reason.String != "manual-ops" {
		t.Fatalf("row3 = (%s,%+v), want (active,manual-ops)", st, reason)
	}

	// 写 disabled 不伪造哨兵
	if err := patch(4, strPtr("disabled")); err != nil {
		t.Fatal(err)
	}
	if st, reason := rowState(4); st != "disabled" || reason.Valid {
		t.Fatalf("row4 = (%s,%+v), want (disabled,NULL)", st, reason)
	}

	// 空白串 trim 后为空 ⇒ 不写库
	if err := patch(4, strPtr("   ")); err != nil {
		t.Fatal(err)
	}
	if st, reason := rowState(4); st != "disabled" || reason.Valid {
		t.Fatalf("row4 after blank = (%s,%+v), want unchanged", st, reason)
	}

	// 非法 status 由 CHECK 拒绝并上抛错误，行不变
	if err := patch(4, strPtr("bogus")); err == nil {
		t.Fatal("invalid canonical_status must be rejected by CHECK")
	}
	if st, reason := rowState(4); st != "disabled" || reason.Valid {
		t.Fatalf("row4 after invalid = (%s,%+v), want unchanged", st, reason)
	}
}
