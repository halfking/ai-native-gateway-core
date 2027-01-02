package admin

// W4 modality 写路径判据（2026-12-30）：
//   - updateModelModality 的 modality UPDATE 成功后必须失效候选缓存
//     （候选接受臂读 COALESCE(mc.modality,'text')，缓存键含请求模态）；
//   - 真库 pg_temp 用例只断言落库（modality / modality_source='manual' /
//     modality_verified_at=NULL）与 404；非法值 400 是既有校验，不作为修复判据。

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// sliceFuncBody returns the brace-balanced code lines (comments already
// stripped by codeLinesOf) of the function whose declaration line starts with
// prefix.
func sliceFuncBody(t *testing.T, lines []string, prefix string) []string {
	t.Helper()
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("missing function %q", prefix)
	}
	body := []string{lines[start]}
	depth := strings.Count(lines[start], "{") - strings.Count(lines[start], "}")
	for i := start + 1; i < len(lines) && depth > 0; i++ {
		body = append(body, lines[i])
		depth += strings.Count(lines[i], "{") - strings.Count(lines[i], "}")
	}
	if depth != 0 {
		t.Fatalf("function %q body brace depth unbalanced (%d)", prefix, depth)
	}
	return body
}

// assertGuardedInvalidationOnce pins the request-scoped convergence shape:
// the function declares `candidatesInvalidated := false`, contains exactly
// `want` real provider.InvalidateAllCandidateCache() calls, and every call is
// the sole statement inside `if !candidatesInvalidated { ... }` followed by
// the latch `candidatesInvalidated = true`. A bare/unguarded call, a merged
// call moved to the function end, or a missing call all fail here.
func assertGuardedInvalidationOnce(t *testing.T, body []string, want int) {
	t.Helper()
	declared := false
	for _, line := range body {
		if strings.TrimSpace(line) == "candidatesInvalidated := false" {
			declared = true
			break
		}
	}
	if !declared {
		t.Errorf("request should declare `candidatesInvalidated := false` to converge cache invalidation to one broadcast")
	}
	calls := 0
	for i, line := range body {
		if !strings.Contains(line, "provider.InvalidateAllCandidateCache()") {
			continue
		}
		calls++
		if i == 0 || strings.TrimSpace(body[i-1]) != "if !candidatesInvalidated {" {
			t.Errorf("invalidation at body line %d must be guarded by `if !candidatesInvalidated {` immediately before it", i)
		}
		if i+2 >= len(body) || strings.TrimSpace(body[i+1]) != "candidatesInvalidated = true" || strings.TrimSpace(body[i+2]) != "}" {
			t.Errorf("invalidation at body line %d must latch `candidatesInvalidated = true` and close the guard right after it", i)
		}
	}
	if calls != want {
		t.Errorf("real candidate-cache invalidations = %d, want %d (one per candidate-affecting write branch; no duplicate broadcast)", calls, want)
	}
}

func TestUpdateModelModalityInvalidatesCandidateCache(t *testing.T) {
	src, err := os.ReadFile("model_modality.go")
	if err != nil {
		t.Fatal(err)
	}
	lines := codeLinesOf(string(src))
	body := sliceFuncBody(t, lines, "func (h *Handler) updateModelModality(")
	text := strings.Join(body, "\n")
	writeIdx := strings.Index(text, "UPDATE models_canonical")
	retIdx := strings.Index(text, "RETURNING modality")
	invIdx := strings.Index(text, "provider.InvalidateAllCandidateCache()")
	if writeIdx < 0 || retIdx < 0 {
		t.Fatal("updateModelModality missing modality UPDATE/RETURNING")
	}
	if invIdx < 0 {
		t.Fatal("updateModelModality must invalidate the candidate cache after writing modality")
	}
	if !(writeIdx < retIdx && retIdx < invIdx) {
		t.Errorf("invalidation must follow the successful modality UPDATE (write=%d return=%d inv=%d)", writeIdx, retIdx, invIdx)
	}
}

func TestUpdateModelModalityPostgres(t *testing.T) {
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
			updated_at timestamptz DEFAULT now(),
			status text NOT NULL DEFAULT 'active'
		);
		INSERT INTO models_canonical (id, modality, modality_source) VALUES (1, 'text', 'inferred');
	`); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db}
	reqFor := func(id int, body string) *http.Request {
		req := httptest.NewRequest(http.MethodPatch, "/api/models/1/modality", strings.NewReader(body))
		return SetAuthContext(req, &AuthContext{TenantID: "default", Username: "ops-admin", Role: RoleSuperAdmin, IsJWT: true})
	}
	state := func(id int) (string, sql.NullString, sql.NullTime) {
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

	rec := httptest.NewRecorder()
	h.updateModelModality(rec, reqFor(1, `{"modality":"vision","reason":"manual test"}`), 1)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("response not JSON: %v", err)
	}
	if out["modality"] != "vision" || out["old_modality"] != "text" {
		t.Fatalf("response fields wrong: %s", rec.Body.String())
	}
	if m, src, verified := state(1); m != "vision" || !src.Valid || src.String != "manual" || verified.Valid {
		t.Fatalf("row1 = (%s, %+v, %+v), want (vision, manual, NULL)", m, src, verified)
	}

	// 既有非法值 400（不是修复判据，仅回归）
	rec = httptest.NewRecorder()
	h.updateModelModality(rec, reqFor(1, `{"modality":"hologram"}`), 1)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid modality status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}
	if m, _, _ := state(1); m != "vision" {
		t.Fatalf("invalid modality must not change row, got %s", m)
	}

	// 不存在 404
	rec = httptest.NewRecorder()
	h.updateModelModality(rec, reqFor(999, `{"modality":"vision"}`), 999)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing id status=%d want 404 body=%s", rec.Code, rec.Body.String())
	}
}

// TestCreateCredentialModelInvalidatesCandidateCache pins the request-path
// coverage for POST /api/providers/{id}/models: createCredentialModel writes
// models_canonical (EnsureCanonicalAndAliases when canonical_id is nil),
// canonical caps (patchCanonicalCaps) and the offer binding
// (InsertManualCredentialModel), so it must invalidate the candidate cache at
// function top level before the 201 response — even when the request carries
// neither modality nor canonical_status (the branch invalidations inside
// patchCanonicalCaps do not fire then, and InvalidateAvailableModelsCache
// only clears the admin catalog cache).
func TestCreateCredentialModelInvalidatesCandidateCache(t *testing.T) {
	src, err := os.ReadFile("credential_models.go")
	if err != nil {
		t.Fatal(err)
	}
	body := sliceFuncBody(t, codeLinesOf(string(src)), "func (h *Handler) createCredentialModel(")
	text := strings.Join(body, "\n")

	insertIdx := strings.Index(text, "InsertManualCredentialModel(")
	invIdx := strings.Index(text, "provider.InvalidateAllCandidateCache()")
	writeIdx := strings.Index(text, "respPkg.WriteJSON(w, http.StatusCreated")
	if insertIdx < 0 || invIdx < 0 || writeIdx < 0 {
		t.Fatalf("createCredentialModel markers missing: insert=%d inv=%d write=%d", insertIdx, invIdx, writeIdx)
	}
	if !(insertIdx < invIdx && invIdx < writeIdx) {
		t.Errorf("createCredentialModel ordering wrong: insert (%d) < invalidate (%d) < 201 response (%d)", insertIdx, invIdx, writeIdx)
	}
	calls := 0
	invDepth, writeDepth := -1, -1
	depth := 0
	for _, line := range body {
		if strings.Contains(line, "provider.InvalidateAllCandidateCache()") {
			calls++
			invDepth = depth
		}
		if strings.Contains(line, "respPkg.WriteJSON(w, http.StatusCreated") {
			writeDepth = depth
		}
		depth += strings.Count(line, "{") - strings.Count(line, "}")
	}
	if calls != 1 {
		t.Errorf("createCredentialModel real invalidations = %d, want 1", calls)
	}
	if invDepth < 0 || writeDepth < 0 || invDepth != writeDepth || invDepth != 1 {
		t.Errorf("createCredentialModel invalidation must sit at function top level before the 201 response (invDepth=%d writeDepth=%d)", invDepth, writeDepth)
	}
}
