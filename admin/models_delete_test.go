package admin

// W4 模型 DELETE 判据（2026-12-30）：
//
//	① 路由接线：handleModels 的 subPath=="" 分派新增 DELETE → deleteModel；
//	② 404：行不存在 ⇒ 404，不写审计；
//	③ 幂等：已带删除哨兵（status='disabled' AND disabled_reason='deleted_via_api'）
//	   ⇒ 200 already deleted，不再 UPDATE、不写第二条审计；
//	④ 关键区分：仅 PATCH 禁用（status='disabled' 但 disabled_reason 为空/其它）
//	   不是「已删」⇒ 首次 DELETE 必须真正 UPDATE + 写 model.deleted 审计；
//	⑤ 首次 DELETE：FOR UPDATE 锁行 → UPDATE status/disabled_reason/updated_at
//	   → COMMIT → 失效候选缓存 → 写审计；
//	⑥ 写失败 ⇒ 回滚、不写审计；
//	⑦ PATCH status 分支必须失效候选缓存（源码合同门，负控会红）。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v4"
)

const (
	deleteModelSelectPattern = `SELECT status, COALESCE\(disabled_reason, ''\)\s+FROM models_canonical\s+WHERE id = \$1\s+FOR UPDATE`
	deleteModelUpdatePattern = `UPDATE models_canonical\s+SET status = 'disabled',\s+disabled_reason = \$1,\s+updated_at = \$2\s+WHERE id = \$3`
	auditInsertPattern       = `INSERT INTO routing_audit_log \(actor, action, target_type, target_id, after_json\) VALUES \(\$1, \$2, \$3, \$4, \$5::text::jsonb\)`
)

// auditSpyModelDeleteDB wraps the pgxmock pool and counts routing_audit_log
// inserts issued through the narrow modelDeleteDB face.
//
// pgxmock's ExpectationsWereMet() does not fail on extra calls, and
// auditLogExec is best-effort (it swallows errors). Without this spy, an audit
// insert leaked on the idempotent "already deleted" branch would stay green.
type auditSpyModelDeleteDB struct {
	modelDeleteDB
	auditCalls int
	lastActor  string
	lastAction string
	lastType   string
	lastID     int
	lastJSON   string
}

func (s *auditSpyModelDeleteDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(sql, "INSERT INTO routing_audit_log") {
		s.auditCalls++
		if len(args) >= 5 {
			s.lastActor, _ = args[0].(string)
			s.lastAction, _ = args[1].(string)
			s.lastType, _ = args[2].(string)
			s.lastID, _ = args[3].(int)
			s.lastJSON, _ = args[4].(string)
		}
	}
	return s.modelDeleteDB.Exec(ctx, sql, args...)
}

func newDeleteModelFixture(t *testing.T) (*Handler, pgxmock.PgxPoolIface, *auditSpyModelDeleteDB) {
	t.Helper()
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	t.Cleanup(mock.Close)
	spy := &auditSpyModelDeleteDB{modelDeleteDB: mock}
	return &Handler{modelDeleteOverride: spy}, mock, spy
}

func deleteModelReq(id int) *http.Request {
	req := httptest.NewRequest(http.MethodDelete, "/api/models/"+strconv.Itoa(id), nil)
	return SetAuthContext(req, &AuthContext{
		TenantID: "default", Username: "ops-admin", Role: RoleSuperAdmin, IsJWT: true,
	})
}

func TestDeleteModelNotFoundRollsBackNoAudit(t *testing.T) {
	h, mock, spy := newDeleteModelFixture(t)
	mock.ExpectBegin()
	mock.ExpectQuery(deleteModelSelectPattern).
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"status", "disabled_reason"}))
	mock.ExpectRollback()

	rec := httptest.NewRecorder()
	h.deleteModel(rec, deleteModelReq(42), 42)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
	}
	if spy.auditCalls != 0 {
		t.Fatalf("404 must not write audit, got %d", spy.auditCalls)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestDeleteModelAlreadyDeletedIsIdempotentNoAudit(t *testing.T) {
	h, mock, spy := newDeleteModelFixture(t)
	mock.ExpectBegin()
	mock.ExpectQuery(deleteModelSelectPattern).
		WithArgs(7).
		WillReturnRows(pgxmock.NewRows([]string{"status", "disabled_reason"}).
			AddRow("disabled", modelDeletedDisabledReason))
	mock.ExpectCommit()

	rec := httptest.NewRecorder()
	h.deleteModel(rec, deleteModelReq(7), 7)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body not JSON: %v (%s)", err, rec.Body.String())
	}
	if out["message"] != "already deleted" {
		t.Fatalf("message = %v, want already deleted", out["message"])
	}
	if spy.auditCalls != 0 {
		t.Fatalf("idempotent DELETE must not write a second audit row, got %d", spy.auditCalls)
	}
	// Any stray UPDATE in this branch would hit an unexpected pgxmock call →
	// handler would answer 500, so the 200 assertion above already catches it.
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestDeleteModelPatchDisabledStillUpdatesAndAudits is the discriminator:
// models_canonical has no deleted_at, and status='disabled' alone is also what
// PATCH writes. A row disabled via PATCH (disabled_reason empty or something
// else) must NOT take the already-deleted shortcut.
func TestDeleteModelPatchDisabledStillUpdatesAndAudits(t *testing.T) {
	for _, reason := range []string{"", "operator-disabled"} {
		t.Run("previous_reason="+reason, func(t *testing.T) {
			h, mock, spy := newDeleteModelFixture(t)
			mock.ExpectBegin()
			mock.ExpectQuery(deleteModelSelectPattern).
				WithArgs(9).
				WillReturnRows(pgxmock.NewRows([]string{"status", "disabled_reason"}).
					AddRow("disabled", reason))
			mock.ExpectExec(deleteModelUpdatePattern).
				WithArgs(modelDeletedDisabledReason, pgxmock.AnyArg(), 9).
				WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
			mock.ExpectCommit()
			mock.ExpectExec(auditInsertPattern).
				WithArgs("ops-admin", "model.deleted", "model", 9, pgxmock.AnyArg()).
				WillReturnResult(pgconn.NewCommandTag("INSERT 1"))

			rec := httptest.NewRecorder()
			h.deleteModel(rec, deleteModelReq(9), 9)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
			}
			var out map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("body not JSON: %v", err)
			}
			if out["message"] != "deleted" {
				t.Fatalf("message = %v, want deleted (PATCH-disabled is not already deleted)", out["message"])
			}
			if out["disabled_reason"] != modelDeletedDisabledReason {
				t.Fatalf("disabled_reason = %v, want %s", out["disabled_reason"], modelDeletedDisabledReason)
			}
			if spy.auditCalls != 1 {
				t.Fatalf("audit calls = %d, want 1", spy.auditCalls)
			}
			if spy.lastActor != "ops-admin" || spy.lastAction != "model.deleted" || spy.lastType != "model" || spy.lastID != 9 {
				t.Fatalf("audit row shape wrong: actor=%q action=%q type=%q id=%d",
					spy.lastActor, spy.lastAction, spy.lastType, spy.lastID)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(spy.lastJSON), &payload); err != nil {
				t.Fatalf("audit payload not JSON: %v (%s)", err, spy.lastJSON)
			}
			if payload["soft_deleted"] != true || payload["previous_status"] != "disabled" {
				t.Fatalf("audit payload unexpected: %s", spy.lastJSON)
			}
			if reason == "" && payload["previous_disabled_reason"] != nil {
				t.Fatalf("empty previous reason must serialize as null, got %v", payload["previous_disabled_reason"])
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("SQL shape mismatch: %v", err)
			}
		})
	}
}

func TestDeleteModelActiveFirstDeleteUpdatesAndAudits(t *testing.T) {
	h, mock, spy := newDeleteModelFixture(t)
	mock.ExpectBegin()
	mock.ExpectQuery(deleteModelSelectPattern).
		WithArgs(11).
		WillReturnRows(pgxmock.NewRows([]string{"status", "disabled_reason"}).
			AddRow("active", ""))
	mock.ExpectExec(deleteModelUpdatePattern).
		WithArgs(modelDeletedDisabledReason, pgxmock.AnyArg(), 11).
		WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectCommit()
	mock.ExpectExec(auditInsertPattern).
		WithArgs("ops-admin", "model.deleted", "model", 11, pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 1"))

	rec := httptest.NewRecorder()
	h.deleteModel(rec, deleteModelReq(11), 11)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body not JSON: %v", err)
	}
	if out["message"] != "deleted" || out["model_id"] != float64(11) ||
		out["status"] != "disabled" || out["disabled_reason"] != modelDeletedDisabledReason ||
		out["updated_at"] == "" {
		t.Fatalf("unexpected response: %s", rec.Body.String())
	}
	if spy.auditCalls != 1 {
		t.Fatalf("audit calls = %d, want 1", spy.auditCalls)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(spy.lastJSON), &payload); err != nil {
		t.Fatalf("audit payload not JSON: %v", err)
	}
	if payload["soft_deleted"] != true || payload["previous_status"] != "active" {
		t.Fatalf("audit payload unexpected: %s", spy.lastJSON)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestDeleteModelUpdateErrorRollsBackNoAudit(t *testing.T) {
	h, mock, spy := newDeleteModelFixture(t)
	mock.ExpectBegin()
	mock.ExpectQuery(deleteModelSelectPattern).
		WithArgs(13).
		WillReturnRows(pgxmock.NewRows([]string{"status", "disabled_reason"}).
			AddRow("active", ""))
	mock.ExpectExec(deleteModelUpdatePattern).
		WithArgs(modelDeletedDisabledReason, pgxmock.AnyArg(), 13).
		WillReturnError(errDeleteModelTest)
	mock.ExpectRollback()

	rec := httptest.NewRecorder()
	h.deleteModel(rec, deleteModelReq(13), 13)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (body=%s)", rec.Code, rec.Body.String())
	}
	if spy.auditCalls != 0 {
		t.Fatalf("failed UPDATE must not write audit, got %d", spy.auditCalls)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

func TestDeleteModelCommitErrorNoAudit(t *testing.T) {
	h, mock, spy := newDeleteModelFixture(t)
	mock.ExpectBegin()
	mock.ExpectQuery(deleteModelSelectPattern).
		WithArgs(15).
		WillReturnRows(pgxmock.NewRows([]string{"status", "disabled_reason"}).
			AddRow("active", ""))
	mock.ExpectExec(deleteModelUpdatePattern).
		WithArgs(modelDeletedDisabledReason, pgxmock.AnyArg(), 15).
		WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectCommit().WillReturnError(errDeleteModelTest)

	rec := httptest.NewRecorder()
	h.deleteModel(rec, deleteModelReq(15), 15)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (body=%s)", rec.Code, rec.Body.String())
	}
	if spy.auditCalls != 0 {
		t.Fatalf("failed COMMIT must not write audit, got %d", spy.auditCalls)
	}
}

func TestDeleteModelNilDBReturns503(t *testing.T) {
	h := &Handler{}
	rec := httptest.NewRecorder()
	h.deleteModel(rec, deleteModelReq(1), 1)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body=%s)", rec.Code, rec.Body.String())
	}
}

var errDeleteModelTest = errors.New("injected failure")

// TestUpdateModelStatusInvalidatesCandidateCache pins the W4 PATCH fix:
// writing models_canonical.status must invalidate the candidate cache inside
// the `if req.Status != nil` branch (candidate + alias queries filter on
// COALESCE(mc.status,'active')). Comment-only invocations do not count.
func TestUpdateModelStatusInvalidatesCandidateCache(t *testing.T) {
	src, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatal(err)
	}
	lines := codeLinesOf(string(src))

	anchor := -1
	for i, line := range lines {
		if strings.Contains(line, "UPDATE models_canonical SET status = $1 WHERE id = $2") {
			anchor = i
			break
		}
	}
	if anchor < 0 {
		t.Fatal("models.go missing the status UPDATE statement")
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
		t.Errorf("status write must invalidate the candidate cache inside the " +
			"`if req.Status != nil` branch of models.go (candidate/alias SQL " +
			"filters on COALESCE(mc.status,'active'))")
	}
	text := strings.Join(branch, "\n")
	inv := strings.Index(text, "provider.InvalidateAllCandidateCache()")
	clear := strings.Index(text, "disabled_reason = NULL")
	if inv < 0 || clear < 0 || inv > clear {
		t.Errorf("cache invalidation must run right after the status UPDATE and before the sentinel-clear UPDATE (inv=%d clear=%d)", inv, clear)
	}
}

// TestDeleteModelWiringSourceGate pins the DELETE route + deleteModel body
// shape (FOR UPDATE locking, delete sentinel predicate, post-commit cache
// invalidation before audit).
func TestDeleteModelWiringSourceGate(t *testing.T) {
	src, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatal(err)
	}
	lines := codeLinesOf(string(src))

	// ① route dispatch: case http.MethodDelete → h.deleteModel(w, r, id)
	routeIdx := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "case http.MethodDelete:" {
			routeIdx = i
			break
		}
	}
	if routeIdx < 0 {
		t.Fatal("models.go handleModels missing `case http.MethodDelete:`")
	}
	wired := false
	for i := routeIdx + 1; i < len(lines) && i < routeIdx+6; i++ {
		if strings.Contains(lines[i], "h.deleteModel(w, r, id)") {
			wired = true
			break
		}
	}
	if !wired {
		t.Fatal("`case http.MethodDelete:` must dispatch to h.deleteModel(w, r, id)")
	}

	// ② slice deleteModel body by brace depth
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "func (h *Handler) deleteModel(") {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatal("models.go missing deleteModel")
	}
	body := []string{lines[start]}
	depth := strings.Count(lines[start], "{") - strings.Count(lines[start], "}")
	for i := start + 1; i < len(lines) && depth > 0; i++ {
		body = append(body, lines[i])
		depth += strings.Count(lines[i], "{") - strings.Count(lines[i], "}")
	}
	if depth != 0 {
		t.Fatal("deleteModel body brace depth unbalanced")
	}
	text := strings.Join(body, "\n")
	for _, want := range []string{
		"FOR UPDATE",
		`currentReason == modelDeletedDisabledReason`,
		"SET status = 'disabled'",
		"disabled_reason = $1",
		"provider.InvalidateAllCandidateCache()",
		`h.writeAuditLogTo(db, r, "model.deleted", "model", id`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("deleteModel body missing %q", want)
		}
	}
	if strings.Contains(text, "DELETE FROM models_canonical") {
		t.Error("deleteModel must soft-delete, never hard-DELETE rows")
	}

	invIdx := strings.Index(text, "provider.InvalidateAllCandidateCache()")
	auditIdx := strings.Index(text, `h.writeAuditLogTo(db, r, "model.deleted"`)
	alreadyIdx := strings.Index(text, `"already deleted"`)
	if alreadyIdx < 0 || invIdx < 0 || auditIdx < 0 {
		t.Fatal("expected markers missing from deleteModel body")
	}
	// The already-deleted branch returns before the UPDATE/invalidation/audit.
	if !(alreadyIdx < invIdx && invIdx < auditIdx) {
		t.Errorf("deleteModel ordering wrong: already-deleted (%d) < invalidate (%d) < audit (%d)", alreadyIdx, invIdx, auditIdx)
	}
	// Invalidation must follow the main COMMIT (the commit that precedes audit).
	commitMarker := "commit delete model failed"
	commitIdx := strings.Index(text, commitMarker)
	if commitIdx < 0 || !(commitIdx < invIdx) {
		t.Errorf("candidate cache must be invalidated after the main commit (commit marker %d, invalidate %d)", commitIdx, invIdx)
	}
}

// TestUpdateModelCandidateInvalidationConvergesOnce pins the request-scoped
// convergence in updateModel: status and residency both affect cached
// candidates, but one request carrying both must broadcast the invalidation
// once (first successful write triggers it; the other branch skips), while
// each write still invalidates immediately after its own UPDATE.
func TestUpdateModelCandidateInvalidationConvergesOnce(t *testing.T) {
	src, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatal(err)
	}
	body := sliceFuncBody(t, codeLinesOf(string(src)), "func (h *Handler) updateModel(")
	assertGuardedInvalidationOnce(t, body, 2)
}

// TestCreateModelInvalidatesCandidateCache pins the createModel path: the new
// canonical row (modality/residency/status) is visible to name resolution and
// candidate queries, so the candidate cache must be invalidated at function
// top level after the INSERT returns an id and before the 200 response.
func TestCreateModelInvalidatesCandidateCache(t *testing.T) {
	src, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatal(err)
	}
	body := sliceFuncBody(t, codeLinesOf(string(src)), "func (h *Handler) createModel(")
	text := strings.Join(body, "\n")

	insertIdx := strings.Index(text, "INSERT INTO models_canonical")
	scanIdx := strings.Index(text, "Scan(&id)")
	invIdx := strings.Index(text, "provider.InvalidateAllCandidateCache()")
	writeIdx := strings.Index(text, "respPkg.WriteJSON(w, http.StatusOK")
	if insertIdx < 0 || scanIdx < 0 || invIdx < 0 || writeIdx < 0 {
		t.Fatalf("createModel markers missing: insert=%d scan=%d inv=%d write=%d", insertIdx, scanIdx, invIdx, writeIdx)
	}
	if !(insertIdx < scanIdx && scanIdx < invIdx && invIdx < writeIdx) {
		t.Errorf("createModel ordering wrong: insert (%d) < Scan(&id) (%d) < invalidate (%d) < 200 response (%d)",
			insertIdx, scanIdx, invIdx, writeIdx)
	}
	calls := 0
	invDepth, writeDepth := -1, -1
	depth := 0
	for _, line := range body {
		if strings.Contains(line, "provider.InvalidateAllCandidateCache()") {
			calls++
			invDepth = depth
		}
		if strings.Contains(line, "respPkg.WriteJSON(w, http.StatusOK") {
			writeDepth = depth
		}
		depth += strings.Count(line, "{") - strings.Count(line, "}")
	}
	if calls != 1 {
		t.Errorf("createModel real invalidations = %d, want 1", calls)
	}
	if invDepth < 0 || writeDepth < 0 || invDepth != writeDepth || invDepth != 1 {
		t.Errorf("createModel invalidation must sit at function top level next to the 200 response (invDepth=%d writeDepth=%d)", invDepth, writeDepth)
	}
}
