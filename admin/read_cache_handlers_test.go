package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/logging"
	"github.com/pashagolub/pgxmock/v4"
)

const tenantStatsTestPayload = `{"kpi":{"requests":2,"tokens":20,"credits":3,"cost_usd":0.5},"daily":[],"top_models":[],"top_apps":[]}`

func tenantStatsTestRequest(path string, auth *AuthContext) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.SetPathValue("code", "acme")
	if auth != nil {
		req = SetAuthContext(req, auth)
	}
	return req
}

func expectTenantExists(mock pgxmock.PgxPoolIface, code string) {
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM public\.tenants WHERE code=\$1\)`).
		WithArgs(code).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
}

func expectTenantProjection(mock pgxmock.PgxPoolIface, ready bool, payload string) {
	mock.ExpectQuery(`FROM public\.request_metrics_projection`).
		WithArgs(pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg()).
		WillReturnRows(pgxmock.NewRows([]string{"backfill_complete", "updated_at", "pending_since", "payload"}).
			AddRow(ready, nil, nil, payload))
}

func TestTenantStatsV2_CacheHitNormalizesDefaultDaysAndScope(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	h := &Handler{tenantStatsDB: mock}
	auth1 := &AuthContext{UserID: 1, TenantID: "default", Role: "super_admin"}

	// 缺省 days 与显式 days=7 归一成同一个缓存键：存在性检查每次执行，投影只查一次。
	expectTenantExists(mock, "acme")
	expectTenantProjection(mock, true, tenantStatsTestPayload)
	expectTenantExists(mock, "acme")

	rec1 := httptest.NewRecorder()
	h.handleTenantStatsV2(rec1, tenantStatsTestRequest("/api/admin/tenants/v2/acme/stats", auth1))
	if rec1.Code != http.StatusOK {
		t.Fatalf("first status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	rec2 := httptest.NewRecorder()
	h.handleTenantStatsV2(rec2, tenantStatsTestRequest("/api/admin/tenants/v2/acme/stats?days=7", auth1))
	if rec2.Code != http.StatusOK {
		t.Fatalf("second status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if rec1.Body.String() != rec2.Body.String() {
		t.Fatalf("cached body mismatch: %s vs %s", rec1.Body.String(), rec2.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("days=7 must reuse default-days cache: %v", err)
	}

	// 不同 days 窗口不得共用缓存条目。
	expectTenantExists(mock, "acme")
	expectTenantProjection(mock, true, tenantStatsTestPayload)
	rec3 := httptest.NewRecorder()
	h.handleTenantStatsV2(rec3, tenantStatsTestRequest("/api/admin/tenants/v2/acme/stats?days=30", auth1))
	if rec3.Code != http.StatusOK {
		t.Fatalf("days=30 status=%d body=%s", rec3.Code, rec3.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("days=30 must miss default-days cache: %v", err)
	}

	// 身份作用域不同不得命中同一缓存条目。
	expectTenantExists(mock, "acme")
	expectTenantProjection(mock, true, tenantStatsTestPayload)
	auth2 := &AuthContext{UserID: 2, TenantID: "other", Role: "super_admin"}
	rec4 := httptest.NewRecorder()
	h.handleTenantStatsV2(rec4, tenantStatsTestRequest("/api/admin/tenants/v2/acme/stats?days=30", auth2))
	if rec4.Code != http.StatusOK {
		t.Fatalf("other scope status=%d body=%s", rec4.Code, rec4.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("different auth scope must miss cache: %v", err)
	}
}

func TestTenantStatsV2_BackfillNotCached(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	h := &Handler{tenantStatsDB: mock}
	auth := &AuthContext{UserID: 1, TenantID: "default", Role: "super_admin"}

	expectTenantExists(mock, "acme")
	expectTenantProjection(mock, false, "{}")
	expectTenantExists(mock, "acme")
	expectTenantProjection(mock, false, "{}")

	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		h.handleTenantStatsV2(rec, tenantStatsTestRequest("/api/admin/tenants/v2/acme/stats?days=7", auth))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("call %d status=%d body=%s", i+1, rec.Code, rec.Body.String())
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("backfill 503 must not be cached: %v", err)
	}
}

// setupLoggingTempDir 把全局 logging 指向临时目录，并在测试结束时恢复。
func setupLoggingTempDir(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	prev := logging.ActiveConfig()
	t.Cleanup(func() { _ = logging.ReInit(prev) })
	logFile := filepath.Join(dir, "gateway.log")
	if err := os.WriteFile(logFile, []byte("current\n"), 0o644); err != nil {
		t.Fatalf("write current log: %v", err)
	}
	cfg := logging.DefaultConfig()
	cfg.File = logFile
	if err := logging.ReInit(cfg); err != nil {
		t.Fatalf("logging.ReInit: %v", err)
	}
	return dir, logFile
}

func getLogFiles(t *testing.T, h *Handler) (int, LogFilesListResponse) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/admin/logs/files", nil)
	rec := httptest.NewRecorder()
	h.handleLogFiles(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("files status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out LogFilesListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode files: %v", err)
	}
	return rec.Code, out
}

func getLogStats(t *testing.T, h *Handler) LogStatsResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/admin/logs/stats", nil)
	rec := httptest.NewRecorder()
	h.handleLogStats(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stats status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out LogStatsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode stats: %v", err)
	}
	return out
}

// postLogCleanup 触发一次非 dry-run 清理，用于验证 log-admin| 前缀失效。
func postLogCleanup(t *testing.T, h *Handler) {
	t.Helper()
	cleanupReq := httptest.NewRequest(http.MethodPost, "/api/admin/logs/cleanup",
		strings.NewReader(`{"older_than_days":30,"scope":"all","dry_run":false}`))
	cleanupReq.Header.Set("Content-Type", "application/json")
	cleanupRec := httptest.NewRecorder()
	h.handleLogCleanup(cleanupRec, cleanupReq)
	if cleanupRec.Code != http.StatusOK {
		t.Fatalf("cleanup status=%d body=%s", cleanupRec.Code, cleanupRec.Body.String())
	}
}

func TestLogFilesHandler_CacheHitAndCleanupInvalidates(t *testing.T) {
	dir, _ := setupLoggingTempDir(t)
	h := &Handler{}

	_, files1 := getLogFiles(t, h)
	if files1.Total != 1 {
		t.Fatalf("initial files=%d, want 1", files1.Total)
	}
	if err := os.WriteFile(filepath.Join(dir, "extra.log"), []byte("extra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 15s 内第二次请求必须命中缓存（看不到新建的 extra.log）。
	_, files2 := getLogFiles(t, h)
	if files2.Total != 1 {
		t.Fatalf("second files call must hit cache; total=%d, want 1", files2.Total)
	}

	// 非 dry-run 清理即便无候选也会触发 log-admin| 前缀失效。
	postLogCleanup(t, h)

	_, files3 := getLogFiles(t, h)
	if files3.Total != 2 {
		t.Fatalf("files after invalidation total=%d, want 2", files3.Total)
	}
}

func TestLogStatsHandler_CacheHitAndDirectoryIsolation(t *testing.T) {
	dir, _ := setupLoggingTempDir(t)
	h := &Handler{}

	stats1 := getLogStats(t, h)
	if stats1.TotalFiles != 1 {
		t.Fatalf("initial stats total_files=%d, want 1", stats1.TotalFiles)
	}
	if err := os.WriteFile(filepath.Join(dir, "extra.log"), []byte("extra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 15s 内第二次请求命中缓存（磁盘已有 2 个文件，但返回仍是 1）。
	stats2 := getLogStats(t, h)
	if stats2.TotalFiles != 1 {
		t.Fatalf("second stats call must hit cache; total_files=%d, want 1", stats2.TotalFiles)
	}

	postLogCleanup(t, h)

	stats3 := getLogStats(t, h)
	if stats3.TotalFiles != 2 {
		t.Fatalf("stats after invalidation total_files=%d, want 2", stats3.TotalFiles)
	}

	// stats 缓存键包含日志目录：切换目录后不得命中旧目录条目。
	otherDir := t.TempDir()
	otherLog := filepath.Join(otherDir, "gateway.log")
	if err := os.WriteFile(otherLog, []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := logging.DefaultConfig()
	cfg.File = otherLog
	if err := logging.ReInit(cfg); err != nil {
		t.Fatalf("logging.ReInit(other): %v", err)
	}
	statsOther := getLogStats(t, h)
	if statsOther.LogDir != otherDir || statsOther.TotalFiles != 1 {
		t.Fatalf("stats for new dir = dir %q files %d, want %q / 1", statsOther.LogDir, statsOther.TotalFiles, otherDir)
	}
}

// TestLogStatsHandler_PrunesSessionArchive 验证 stats 统计不再深入 session-archive 子树
// （生产该目录可达上万子目录，会把统计接口拖到分钟级超时）；archive/ 仍计入归档统计。
func TestLogStatsHandler_PrunesSessionArchive(t *testing.T) {
	dir, _ := setupLoggingTempDir(t)
	h := &Handler{}

	sessDir := filepath.Join(dir, "session-archive", "default", "gw")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.json", "b.json"} {
		if err := os.WriteFile(filepath.Join(sessDir, name), []byte("payload\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	archDir := filepath.Join(dir, "archive")
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(archDir, "old.log.gz"), []byte("gz\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stats := getLogStats(t, h)
	if stats.TotalFiles != 1 {
		t.Fatalf("session-archive must not count toward active logs; total_files=%d, want 1", stats.TotalFiles)
	}
	if stats.ArchiveFiles != 1 {
		t.Fatalf("archive/ files still counted; archive_files=%d, want 1", stats.ArchiveFiles)
	}
}
