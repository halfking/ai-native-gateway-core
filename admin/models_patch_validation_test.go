package admin

// W4 PATCH /api/models/:id 输入校验与未知 id 语义（2026-12-30）：
//   - status 非法值在任何写库前 400（闭集 = models_canonical_status_check：
//     active/disabled/deprecated/hidden；精确匹配不 trim）；
//   - 未知 id ⇒ 404（此前所有 UPDATE 0 行仍 200）；
//   - 校验先于写库（display_name 不得被部分更新）；
//   - 已存在 id 空 body 仍 200（既有行为）。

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

func TestValidModelStatuses_ClosedVocabulary(t *testing.T) {
	for _, want := range []string{"active", "disabled", "deprecated", "hidden"} {
		if !validModelStatuses[want] {
			t.Errorf("status %q must be accepted", want)
		}
	}
	for _, bad := range []string{"", "Active", " active ", "deleted", "archived", "bogus"} {
		if validModelStatuses[bad] {
			t.Errorf("status %q must be rejected", bad)
		}
	}
}

// TestUpdateModelRejectsInvalidStatusWithoutTouchingDB — validation must run
// before any DB access: with a nil-DB Handler a valid-status request would panic
// at the existence query, so a clean 400 proves the invalid status short-circuits
// first.
func TestUpdateModelRejectsInvalidStatusWithoutTouchingDB(t *testing.T) {
	for _, body := range []string{
		`{"status":"bogus"}`,
		`{"status":" active "}`,
		`{"display_name":"renamed","status":"deleted"}`,
	} {
		h := &Handler{}
		req := httptest.NewRequest(http.MethodPatch, "/api/models/1", strings.NewReader(body))
		rec := httptest.NewRecorder()

		h.updateModel(rec, req, 1)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status = %d, want 400 (resp=%s)", body, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "invalid status") {
			t.Fatalf("body %s: response must explain the invalid status, got %s", body, rec.Body.String())
		}
	}
}

func TestUpdateModelPatchValidationPostgres(t *testing.T) {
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
			display_name text,
			status text NOT NULL DEFAULT 'active',
			disabled_reason text,
			residency text,
			updated_at timestamptz DEFAULT now(),
			CONSTRAINT models_canonical_status_check CHECK (status IN ('active','disabled','deprecated','hidden'))
		);
		INSERT INTO models_canonical (id, display_name, status, disabled_reason) VALUES
			(1, 'orig', 'active', NULL);
	`); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db}
	patch := func(id int, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, "/api/models/"+strconv.Itoa(id), strings.NewReader(body))
		req = SetAuthContext(req, &AuthContext{TenantID: "default", Username: "ops-admin", Role: RoleSuperAdmin, IsJWT: true})
		rec := httptest.NewRecorder()
		h.updateModel(rec, req, id)
		return rec
	}
	state := func(id int) (sql.NullString, string) {
		t.Helper()
		var name sql.NullString
		var status string
		if err := db.QueryRow(ctx, `SELECT display_name, status FROM models_canonical WHERE id = $1`, id).Scan(&name, &status); err != nil {
			t.Fatal(err)
		}
		return name, status
	}

	// 未知 id（空 body 也一样）⇒ 404，而不是 200。
	for _, body := range []string{`{}`, `{"status":"active"}`} {
		rec := patch(999, body)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("unknown id body %s: status=%d want 404 body=%s", body, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "model not found") {
			t.Fatalf("unknown id body %s: missing model not found: %s", body, rec.Body.String())
		}
	}

	// 非法 status 与另一字段同请求 ⇒ 400 且 display_name 不得被部分更新。
	rec := patch(1, `{"display_name":"renamed","status":"bogus"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid status status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid status") {
		t.Fatalf("invalid status response missing explanation: %s", rec.Body.String())
	}
	if name, status := state(1); !name.Valid || name.String != "orig" || status != "active" {
		t.Fatalf("row1 after invalid status = (%+v,%s), want (orig,active) unchanged", name, status)
	}

	// 不 trim：带空格的 status 同样 400（此前是 DB CHECK → 500），行不变。
	rec = patch(1, `{"status":" active "}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("padded status status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}
	if name, status := state(1); name.String != "orig" || status != "active" {
		t.Fatalf("row1 after padded status = (%+v,%s), want unchanged", name, status)
	}

	// 闭集内合法值正常更新。
	rec = patch(1, `{"status":"hidden"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("hidden status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}
	if _, status := state(1); status != "hidden" {
		t.Fatalf("row1 status = %s, want hidden", status)
	}

	// 已存在 id 的空 body 仍 200（既有行为不变）。
	rec = patch(1, `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty body existing id status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}
}

// TestUpdateModelPatchValidationSourceGate pins the ordering in updateModel:
// status closed-set validation < existence query < first UPDATE < cache
// invalidation. Comment-only mentions do not count (codeLinesOf).
func TestUpdateModelPatchValidationSourceGate(t *testing.T) {
	src, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatal(err)
	}
	body := sliceFuncBody(t, codeLinesOf(string(src)), "func (h *Handler) updateModel(")
	text := strings.Join(body, "\n")

	statusIdx := strings.Index(text, "!validModelStatuses[*req.Status]")
	existsIdx := strings.Index(text, "SELECT EXISTS(SELECT 1 FROM models_canonical WHERE id = $1)")
	firstUpdateIdx := strings.Index(text, "exec(`UPDATE models_canonical")
	invIdx := strings.Index(text, "provider.InvalidateAllCandidateCache()")
	if statusIdx < 0 || existsIdx < 0 || firstUpdateIdx < 0 || invIdx < 0 {
		t.Fatalf("updateModel markers missing: status=%d exists=%d update=%d inv=%d",
			statusIdx, existsIdx, firstUpdateIdx, invIdx)
	}
	if !(statusIdx < existsIdx && existsIdx < firstUpdateIdx && firstUpdateIdx < invIdx) {
		t.Errorf("updateModel ordering wrong: validate=%d exists=%d firstUpdate=%d invalidate=%d",
			statusIdx, existsIdx, firstUpdateIdx, invIdx)
	}
	if !strings.Contains(text, `http.StatusNotFound, "model not found"`) {
		t.Error("updateModel missing 404 model not found response")
	}
}
