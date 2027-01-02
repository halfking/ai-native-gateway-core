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
	"errors"
	"net/http"
	"net/http/httptest"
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

// TestPatchCanonicalCapsModalityInvalidatesCandidateCache pins the modality
// branch of patchCanonicalCaps: the modality UPDATE changes what the
// candidate accept arm reads (COALESCE(mc.modality,'text')) and the candidate
// cache key embeds the request modality, so it must invalidate the candidate
// cache inside `if req.Modality != nil` right after the UPDATE succeeds.
func TestPatchCanonicalCapsModalityInvalidatesCandidateCache(t *testing.T) {
	src, err := os.ReadFile("credential_models_dto.go")
	if err != nil {
		t.Fatal(err)
	}
	lines := codeLinesOf(string(src))

	anchor := -1
	for i, line := range lines {
		if strings.Contains(line, "UPDATE models_canonical SET modality = $1, modality_source = 'manual'") {
			anchor = i
			break
		}
	}
	if anchor < 0 {
		t.Fatal("credential_models_dto.go missing the modality UPDATE statement")
	}
	depthBefore := 0
	for i := 0; i < anchor; i++ {
		depthBefore += strings.Count(lines[i], "{") - strings.Count(lines[i], "}")
	}
	depth := depthBefore
	invAt := -1
	var branch []string
	for i := anchor; i < len(lines); i++ {
		if invAt < 0 && strings.Contains(lines[i], "provider.InvalidateAllCandidateCache()") {
			invAt = i
		}
		branch = append(branch, lines[i])
		after := depth + strings.Count(lines[i], "{") - strings.Count(lines[i], "}")
		if after < depthBefore {
			branch = branch[:len(branch)-1]
			break
		}
		depth = after
	}
	if invAt < 0 {
		t.Errorf("patchCanonicalCaps modality write must invalidate the candidate cache " +
			"inside the `if req.Modality != nil` branch right after the UPDATE")
	}
	if len(branch) == 0 {
		t.Fatal("modality branch slice empty")
	}
}

// TestPatchCanonicalCapsInvalidationConvergesOnce pins the request-scoped
// convergence: a single request that carries both modality and canonical_status
// must not broadcast two whole-cache invalidations, while each write branch
// still invalidates immediately after its own successful UPDATE.
func TestPatchCanonicalCapsInvalidationConvergesOnce(t *testing.T) {
	src, err := os.ReadFile("credential_models_dto.go")
	if err != nil {
		t.Fatal(err)
	}
	body := sliceFuncBody(t, codeLinesOf(string(src)), "func (h *Handler) patchCanonicalCaps(")
	assertGuardedInvalidationOnce(t, body, 2)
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
			modality text NOT NULL DEFAULT 'text',
			modality_source text,
			modality_verified_at timestamptz,
			status text NOT NULL DEFAULT 'active',
			disabled_reason text,
			updated_at timestamptz DEFAULT now(),
			CONSTRAINT models_canonical_status_check CHECK (status IN ('active','disabled','deprecated','hidden'))
		);
		INSERT INTO models_canonical (id, modality, modality_source, modality_verified_at, status, disabled_reason) VALUES
			(1, 'text', 'inferred', now(), 'active', NULL),
			(2, 'text', 'inferred', now(), 'disabled', 'deleted_via_api'),
			(3, 'text', 'inferred', now(), 'disabled', 'manual-ops'),
			(4, 'text', 'inferred', now(), 'active', NULL),
			(5, 'text', 'inferred', now(), 'active', NULL),
			(6, 'audio', 'inferred', now(), 'disabled', 'deleted_via_api');
	`); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db}
	strPtr := func(s string) *string { return &s }
	patch := func(id int, status *string) error {
		return h.patchCanonicalCaps(ctx, id, createCredentialModelReq{CanonicalStatus: status})
	}
	patchModality := func(id int, mod *string) error {
		return h.patchCanonicalCaps(ctx, id, createCredentialModelReq{Modality: mod})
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
	rowModality := func(id int) (string, sql.NullString, sql.NullTime) {
		t.Helper()
		var modality string
		var source sql.NullString
		var verified sql.NullTime
		if err := db.QueryRow(ctx, `SELECT modality, modality_source, modality_verified_at FROM models_canonical WHERE id = $1`, id).
			Scan(&modality, &source, &verified); err != nil {
			t.Fatal(err)
		}
		return modality, source, verified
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

	// 非法 status 在写库前被闭集校验拒绝（sentinel），不再落到 DB CHECK；行不变
	for _, bad := range []string{"bogus", " bogus "} {
		err := patch(4, strPtr(bad))
		if err == nil {
			t.Fatalf("invalid canonical_status %q must be rejected", bad)
		}
		if !errors.Is(err, errInvalidCanonicalStatus) {
			t.Fatalf("invalid canonical_status %q error = %v, want errInvalidCanonicalStatus (pre-DB closed-set check)", bad, err)
		}
		if st, reason := rowState(4); st != "disabled" || reason.Valid {
			t.Fatalf("row4 after invalid %q = (%s,%+v), want unchanged", bad, st, reason)
		}
	}

	// modality 覆盖：落库 modality + modality_source='manual' + 清 verified_at
	if err := patchModality(5, strPtr("vision")); err != nil {
		t.Fatal(err)
	}
	if m, src, verified := rowModality(5); m != "vision" || !src.Valid || src.String != "manual" || verified.Valid {
		t.Fatalf("row5 = (%s,%+v,%+v), want (vision,manual,NULL)", m, src, verified)
	}

	// 同一请求同时带 modality 与非法 status：校验在任何分支写之前 ⇒ 不产生
	// 部分写入（modality 保持 vision，status/disabled_reason 不变）。
	if err := h.patchCanonicalCaps(ctx, 5, createCredentialModelReq{
		Modality:        strPtr("audio"),
		CanonicalStatus: strPtr("bogus"),
	}); !errors.Is(err, errInvalidCanonicalStatus) {
		t.Fatalf("modality+bogus status error = %v, want errInvalidCanonicalStatus", err)
	}
	if m, src, verified := rowModality(5); m != "vision" || !src.Valid || src.String != "manual" || verified.Valid {
		t.Fatalf("row5 after rejected combo = (%s,%+v,%+v), want unchanged (vision,manual,NULL)", m, src, verified)
	}
	if st, reason := rowState(5); st != "active" || reason.Valid {
		t.Fatalf("row5 status after rejected combo = (%s,%+v), want unchanged (active,NULL)", st, reason)
	}

	// 同一请求同时带 modality 与 canonical_status：两个分支都落库
	// （整库失效收敛为一次的 shape 由源码门守，真库只验证落库语义）。
	if err := h.patchCanonicalCaps(ctx, 6, createCredentialModelReq{
		Modality:        strPtr("text"),
		CanonicalStatus: strPtr("active"),
	}); err != nil {
		t.Fatal(err)
	}
	if m, src, verified := rowModality(6); m != "text" || !src.Valid || src.String != "manual" || verified.Valid {
		t.Fatalf("row6 modality = (%s,%+v,%+v), want (text,manual,NULL)", m, src, verified)
	}
	if st, reason := rowState(6); st != "active" || reason.Valid {
		t.Fatalf("row6 status = (%s,%+v), want (active,NULL)", st, reason)
	}
}

// TestPatchCanonicalCapsStatusValidationOrder pins the closed-set check at the
// top of patchCanonicalCaps — before any branch UPDATE (so a combo request with
// modality + illegal status performs zero writes) — and pins invalidation after
// the status UPDATE inside the canonical_status branch.
func TestPatchCanonicalCapsStatusValidationOrder(t *testing.T) {
	src, err := os.ReadFile("credential_models_dto.go")
	if err != nil {
		t.Fatal(err)
	}
	body := sliceFuncBody(t, codeLinesOf(string(src)), "func (h *Handler) patchCanonicalCaps(")
	text := strings.Join(body, "\n")
	checkIdx := strings.Index(text, "validateCanonicalStatusPatch(req.CanonicalStatus)")
	firstUpdateIdx := strings.Index(text, "UPDATE models_canonical SET")
	statusBranchIdx := strings.Index(text, "if req.CanonicalStatus != nil {")
	if checkIdx < 0 || firstUpdateIdx < 0 || statusBranchIdx < 0 {
		t.Fatalf("patchCanonicalCaps markers missing: check=%d firstUpdate=%d statusBranch=%d",
			checkIdx, firstUpdateIdx, statusBranchIdx)
	}
	if !(checkIdx < firstUpdateIdx && checkIdx < statusBranchIdx) {
		t.Errorf("canonical_status validation must precede every branch UPDATE (check=%d firstUpdate=%d branch=%d)",
			checkIdx, firstUpdateIdx, statusBranchIdx)
	}
	branch := text[statusBranchIdx:]
	branchUpdateIdx := strings.Index(branch, "UPDATE models_canonical SET status = $1, updated_at = NOW() WHERE id = $2")
	if branchUpdateIdx < 0 {
		t.Fatalf("status branch UPDATE marker missing")
	}
	branchInvRel := strings.Index(branch[branchUpdateIdx:], "provider.InvalidateAllCandidateCache()")
	if branchInvRel < 0 {
		t.Errorf("status branch must invalidate candidate cache after its UPDATE")
	}
}

// TestCreateCredentialModelCanonicalStatusValidationGate pins the handler side:
// the same sentinel pre-check runs before EnsureCanonicalAndAliases (so a 400
// performs zero writes) and a sentinel error from patchCanonicalCaps maps to
// 400 rather than the generic 500 helper.
func TestCreateCredentialModelCanonicalStatusValidationGate(t *testing.T) {
	src, err := os.ReadFile("credential_models.go")
	if err != nil {
		t.Fatal(err)
	}
	body := sliceFuncBody(t, codeLinesOf(string(src)), "func (h *Handler) createCredentialModel(")
	text := strings.Join(body, "\n")
	preIdx := strings.Index(text, "validateCanonicalStatusPatch(req.CanonicalStatus)")
	ensureIdx := strings.Index(text, "discovery.EnsureCanonicalAndAliases(")
	patchIdx := strings.Index(text, "h.patchCanonicalCaps(")
	sentinelIdx := strings.Index(text, "errors.Is(err, errInvalidCanonicalStatus)")
	writeErrIdx := strings.Index(text, `writeInternalWriteErr(w, "update canonical caps failed", err)`)
	if preIdx < 0 || ensureIdx < 0 || patchIdx < 0 || sentinelIdx < 0 || writeErrIdx < 0 {
		t.Fatalf("createCredentialModel markers missing: pre=%d ensure=%d patch=%d sentinel=%d writeErr=%d",
			preIdx, ensureIdx, patchIdx, sentinelIdx, writeErrIdx)
	}
	if !(preIdx < ensureIdx && ensureIdx < patchIdx) {
		t.Errorf("pre-validation must run before EnsureCanonicalAndAliases and patchCanonicalCaps (pre=%d ensure=%d patch=%d)",
			preIdx, ensureIdx, patchIdx)
	}
	if !(sentinelIdx < writeErrIdx) {
		t.Errorf("errInvalidCanonicalStatus must map to 400 before the generic 500 helper (sentinel=%d writeErr=%d)",
			sentinelIdx, writeErrIdx)
	}
	if !strings.Contains(text, `http.StatusBadRequest,
			"invalid canonical_status: must be one of active/disabled/deprecated/hidden"`) {
		t.Error("createCredentialModel missing 400 invalid canonical_status response")
	}
}

// TestCreateCredentialModelInvalidCanonicalStatusPostgres verifies real DB
// behavior: invalid canonical_status is 400 with zero writes — both when
// canonical_id is nil (pre-check before Ensure, proven by running before any
// temp table exists) and when canonical_id points at an existing row.
func TestCreateCredentialModelInvalidCanonicalStatusPostgres(t *testing.T) {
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
	h := &Handler{db: db}
	post := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/providers/1/credentials/1/models", strings.NewReader(body))
		req = SetAuthContext(req, &AuthContext{TenantID: "default", Username: "ops-admin", Role: RoleSuperAdmin, IsJWT: true})
		rec := httptest.NewRecorder()
		h.createCredentialModel(rec, req, ctx, 1)
		return rec
	}

	// ① canonical_id nil + 非法 status：在 Ensure 之前 400（此刻 pg_temp 里
	// 连 models_canonical 表都不存在 ⇒ 任何 DB 访问都会 500，400 即零写入证明）。
	rec := post(`{"raw_model_name":"brand-new","canonical_status":"bogus"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("nil canonical_id + bogus status: status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid canonical_status") {
		t.Fatalf("missing invalid canonical_status explanation: %s", rec.Body.String())
	}

	// ② 建临时表后：canonical_id 指向既有行 + 非法/带空格非法 status ⇒ 400，
	// 行不变且不进入 offer 插入（无 offer 表，若走到插入会是 500）。
	if _, err := db.Exec(ctx, `
		CREATE TEMP TABLE models_canonical (
			id bigint PRIMARY KEY,
			status text NOT NULL DEFAULT 'active',
			disabled_reason text,
			updated_at timestamptz DEFAULT now(),
			CONSTRAINT models_canonical_status_check CHECK (status IN ('active','disabled','deprecated','hidden'))
		);
		INSERT INTO models_canonical (id, status, disabled_reason) VALUES (1, 'active', NULL);
	`); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"bogus", " bogus "} {
		rec = post(`{"raw_model_name":"m","canonical_id":1,"canonical_status":"` + bad + `"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("canonical_id=1 bad=%q: status=%d want 400 body=%s", bad, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "invalid canonical_status") {
			t.Fatalf("bad=%q missing explanation: %s", bad, rec.Body.String())
		}
	}
	var count int
	var status string
	if err := db.QueryRow(ctx, `SELECT count(*), min(status) FROM models_canonical`).Scan(&count, &status); err != nil {
		t.Fatal(err)
	}
	if count != 1 || status != "active" {
		t.Fatalf("models_canonical = count %d status %q, want count 1 status active (no writes on 400)", count, status)
	}
	// ③ nil canonical_id + 非法 status 在表已存在时仍 400 且不插入新 canonical 行。
	rec = post(`{"raw_model_name":"brand-new","canonical_status":"bad"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("nil canonical_id bad status: status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM models_canonical`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("models_canonical count = %d, want 1 (400 must not seed via Ensure)", count)
	}
}
