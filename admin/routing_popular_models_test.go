package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

func TestListTopModelsCanceledRequest(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://fixture@127.0.0.1:1/fixture?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := httptest.NewRequest(http.MethodGet, "/api/logs/top-models", nil).WithContext(ctx)
	response := httptest.NewRecorder()
	(&Handler{db: pool}).listTopModels(response, request)
	if response.Code != 499 {
		t.Fatalf("canceled top-models status = %d, want 499", response.Code)
	}
}

// TestPopularModelsHotSQL_TargetsHotTable pins the SQL constant to the
// correct source. Regression guard for the 2026-08-26 fix that switched
// the "凭据路由模型" picker away from request_logs_with_current_month
// (which dragged every ATTACHED columnar partition into the scan), and
// for the 2026-10-13 S3 波 3 migration off the draining v1 hot table to
// the native session-turn family: both the columnar view AND the v1 hot
// table are forbidden sources now.
func TestPopularModelsHotSQL_TargetsHotTable(t *testing.T) {
	if !strings.Contains(popularModelsHotSQL, "FROM public.session_turns_hot t") {
		t.Fatalf("popularModelsHotSQL must read the native session-turn family (v1 hot drains after the S4 stop-write); got:\n%s", popularModelsHotSQL)
	}
	if strings.Contains(popularModelsHotSQL, "FROM _request_logs_hot rl") {
		t.Fatalf("popularModelsHotSQL must not read the draining v1 hot table:\n%s", popularModelsHotSQL)
	}
	if strings.Contains(popularModelsHotSQL, "request_logs_with_current_month") {
		t.Fatalf("popularModelsHotSQL must not scan the partitioned view (slow columnar scan):\n%s", popularModelsHotSQL)
	}
	if strings.Contains(popularModelsHotSQL, "NOW() - INTERVAL") {
		t.Fatalf("popularModelsHotSQL must use a plan-time literal ($1), not NOW() (which prevents partition pruning):\n%s", popularModelsHotSQL)
	}
	if !strings.Contains(popularModelsHotSQL, "$1") {
		t.Fatalf("popularModelsHotSQL must parameterize the cutoff timestamp for plan-time binding:\n%s", popularModelsHotSQL)
	}
	if got, want := popularModelsLookupWindow(), 7*24*time.Hour; got != want {
		t.Fatalf("popularModelsLookupWindow() = %s, want %s", got, want)
	}
	if !strings.Contains(popularModelsHotSQL, "rl.tenant_id = $2") {
		t.Fatalf("popularModelsHotSQL must tenant-filter scoped lookups:\n%s", popularModelsHotSQL)
	}
	if !strings.Contains(popularModelsHotSQL, "NOT COALESCE('probe' = ANY(rl.quality_flags), FALSE)") {
		t.Fatalf("popularModelsHotSQL must exclude probe traffic from popularity:\n%s", popularModelsHotSQL)
	}
}

// TestQueryPopularModels_SeparatesFeaturedFromUsageLimit locks the picker
// contract: policy-selected models (for example minimax-m3) are all returned,
// while the limit only caps real, non-probe usage suggestions. A shared limit
// silently hid the current popular models whenever the feature list grew.
func TestQueryPopularModels_SeparatesFeaturedFromUsageLimit(t *testing.T) {
	src, err := os.ReadFile("routing.go")
	if err != nil {
		t.Fatalf("read routing.go: %v", err)
	}
	start := strings.Index(string(src), "func (h *Handler) queryPopularModels(")
	if start == -1 {
		t.Fatal("queryPopularModels not found")
	}
	body := string(src[start:])
	if !strings.Contains(body, "The limit applies only to usage-derived models") {
		t.Fatal("featured models must not share the usage suggestion limit")
	}
	if strings.Contains(body, "if len(popular) >= limit") {
		t.Fatal("queryPopularModels must not truncate featured models with the usage limit")
	}
	if strings.Contains(body, "livePopularModels(ctx") {
		t.Fatal("queryPopularModels must not use live queues because they mix probe traffic")
	}
}

// TestRecentlyUsedPopularModels_ReadsZSET verifies the dedicated Redis
// ZSET fast path: writes from the request hot path become visible to
// the admin dashboard immediately, without touching the _request_logs
// tables. Uses miniredis to validate the round trip end-to-end.
func TestRecentlyUsedPopularModels_ReadsZSET(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ctx := context.Background()

	// Simulate three recent successful requests hitting different
	// canonical models. gpt-4o is bumped twice to confirm ZINCRBY.
	RecordRecentlyUsedModel(ctx, rdb, "tenant-a", "gpt-4o", false)
	RecordRecentlyUsedModel(ctx, rdb, "tenant-a", "gpt-4o", false)
	RecordRecentlyUsedModel(ctx, rdb, "tenant-a", "claude-3-5-sonnet", false)
	RecordRecentlyUsedModel(ctx, rdb, "tenant-a", "gemini-2.5-pro", false)

	got := recentlyUsedPopularModels(ctx, rdb, "tenant-a", 10)
	if len(got) != 3 {
		t.Fatalf("expected 3 entries, got %d: %+v", len(got), got)
	}
	// Top by score: gpt-4o=2, then any tie between claude and gemini
	// (sort is stable on name).
	if got[0].CanonicalName != "gpt-4o" || got[0].Source != "recent" || got[0].Count == nil || *got[0].Count != 2 {
		t.Fatalf("expected gpt-4o with count=2 at index 0, got %+v", got[0])
	}
	if got[0].DisplayName != "gpt-4o" {
		t.Fatalf("DisplayName should default to CanonicalName, got %q", got[0].DisplayName)
	}
}

// TestRecordRecentlyUsedModel_ProbeGate verifies that probe / selfcheck
// calls cannot pollute the dashboard ranking even if they hit the
// function. This is the key reason the recently-used ZSET exists in
// addition to the live-stream dim queues.
func TestRecordRecentlyUsedModel_ProbeGate(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ctx := context.Background()

	RecordRecentlyUsedModel(ctx, rdb, "tenant-a", "gpt-4o", true)       // probe - must not write
	RecordRecentlyUsedModel(ctx, rdb, "tenant-a", "", false)            // empty - must not write
	RecordRecentlyUsedModel(ctx, rdb, "tenant-a", "  unknown  ", false) // "unknown" - must not write
	RecordRecentlyUsedModel(ctx, rdb, "tenant-a", "claude-3-5-sonnet", false)

	got := recentlyUsedPopularModels(ctx, rdb, "tenant-a", 10)
	if len(got) != 1 || got[0].CanonicalName != "claude-3-5-sonnet" {
		t.Fatalf("probe / empty / unknown calls must be filtered out, got %+v", got)
	}
}

// TestRecordRecentlyUsedModel_NilClientSafe verifies the bump is
// nil-safe so deployments without Redis still ingest telemetry rows
// without panicking.
func TestRecordRecentlyUsedModel_NilClientSafe(t *testing.T) {
	ctx := context.Background()
	// Both must not panic.
	RecordRecentlyUsedModel(ctx, nil, "tenant-a", "gpt-4o", false)
	if got := recentlyUsedPopularModels(ctx, nil, "tenant-a", 10); got != nil {
		t.Fatalf("recentlyUsedPopularModels(nil) must return nil, got %+v", got)
	}
}

// TestRecordRecentlyUsedModel_TTLRefreshed verifies each write refreshes
// the key TTL so an idle key expires exactly 7d after the LAST request,
// not after the first. miniredis clamps TTL to whole seconds; both reads
// should be in the (0, RecentlyUsedModelsTTL] window and the post-refresh
// read should be at the full TTL.
func TestRecordRecentlyUsedModel_TTLRefreshed(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ctx := context.Background()
	RecordRecentlyUsedModel(ctx, rdb, "tenant-a", "gpt-4o", false)

	ttl1, err := rdb.TTL(ctx, recentlyUsedModelsKey("tenant-a")).Result()
	if err != nil {
		t.Fatalf("TTL read: %v", err)
	}
	if ttl1 <= 0 || ttl1 > RecentlyUsedModelsTTL {
		t.Fatalf("first TTL must be in (0, %s], got %s", RecentlyUsedModelsTTL, ttl1)
	}

	// Advance miniredis clock and write again; TTL should reset to max.
	mr.FastForward(2 * time.Hour)
	RecordRecentlyUsedModel(ctx, rdb, "tenant-a", "gpt-4o", false)

	ttl2, err := rdb.TTL(ctx, recentlyUsedModelsKey("tenant-a")).Result()
	if err != nil {
		t.Fatalf("TTL read after refresh: %v", err)
	}
	if ttl2 <= 0 || ttl2 > RecentlyUsedModelsTTL {
		t.Fatalf("TTL after refresh must be in (0, %s], got %s", RecentlyUsedModelsTTL, ttl2)
	}
	// miniredis reports the TTL rounded down to whole seconds; after a
	// refresh the value should equal the configured window.
	if ttl2 != RecentlyUsedModelsTTL {
		t.Fatalf("TTL after refresh should equal %s, got %s", RecentlyUsedModelsTTL, ttl2)
	}
}

func TestRecentlyUsedPopularModels_IsolatesTenants(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ctx := context.Background()
	RecordRecentlyUsedModel(ctx, rdb, "tenant-a", "gpt-4o", false)
	RecordRecentlyUsedModel(ctx, rdb, "tenant-b", "claude-3-5-sonnet", false)
	RecordRecentlyUsedModel(ctx, rdb, "", "must-not-write", false)

	gotA := recentlyUsedPopularModels(ctx, rdb, "tenant-a", 10)
	gotB := recentlyUsedPopularModels(ctx, rdb, "tenant-b", 10)
	if len(gotA) != 1 || gotA[0].CanonicalName != "gpt-4o" {
		t.Fatalf("tenant-a models = %+v", gotA)
	}
	if len(gotB) != 1 || gotB[0].CanonicalName != "claude-3-5-sonnet" {
		t.Fatalf("tenant-b models = %+v", gotB)
	}
	if got := recentlyUsedPopularModels(ctx, rdb, "", 10); got != nil {
		t.Fatalf("all-tenant recent models must not use a global key: %+v", got)
	}
}

func TestPopularModelsLookupWindow(t *testing.T) {
	t.Setenv(popularModelsLookupHoursEnv, "24")
	if got := popularModelsLookupWindow(); got != 24*time.Hour {
		t.Fatalf("24h override = %s", got)
	}
	t.Setenv(popularModelsLookupHoursEnv, "invalid")
	if got := popularModelsLookupWindow(); got != defaultPopularModelsLookupWindow {
		t.Fatalf("invalid override = %s", got)
	}
	t.Setenv(popularModelsLookupHoursEnv, "0")
	if got := popularModelsLookupWindow(); got != defaultPopularModelsLookupWindow {
		t.Fatalf("zero override = %s", got)
	}
}

// TestLivePopularModels_DoesNotCoverProbeOrEmpty verifies the dim queue
// ZCARD path returns one entry per active lane with a positive count.
// (The probe gate lives upstream of RecordRecentlyUsedModel; live lanes
// mix probes and real requests so this test only asserts structure.)
func TestLivePopularModels_NilAndEmpty(t *testing.T) {
	ctx := context.Background()
	if got := livePopularModels(ctx, nil, 5); got != nil {
		t.Fatalf("livePopularModels(nil) must return nil, got %+v", got)
	}
}

// TestListTopModelsSQL_TargetsHotTable pins the listTopModels SQL body
// (extracted via reflection-style text search of admin/logs.go) to the
// hot table. The dashboard widget was the second-half of the 2026-08-26
// fix; a regression that switches it back to the partitioned view would
// reintroduce the 5s+ columnar scan.
//
// ★ 2026-12-21（配色审计轮 C-08）更新 ★
//
// 本测试原先钉的是「源必须是 SessionFamilyTurnsSourceSQL / …HotSourceSQL」——
// 那两个是 **115 列全投影源**（JOIN session_turn_details）。
// 本轮把源换成**瘦源**（SessionFamilyTurnsModelOnlySourceSQL /
// …ModelOnlyHotSourceSQL，只投影模型名 + canonical_id + ts），
// 生产实测 **26× 提速**（2584ms → 98ms），口径逐行等价。
//
// ⇒ 本测试的**意图不变**（不许回到会拖列式分区 / 会排空的 v1 源），
//
//	但「合法源的名单」要跟着更新 —— 否则测试会把**正确的优化**判红。
func TestListTopModelsSQL_TargetsHotTable(t *testing.T) {
	src, err := os.ReadFile("logs.go")
	if err != nil {
		t.Fatalf("read logs.go: %v", err)
	}
	body := string(src)

	// Find the listTopModels handler.
	start := strings.Index(body, "func (h *Handler) listTopModels(")
	if start == -1 {
		t.Fatalf("listTopModels handler not found")
	}
	end := strings.Index(body[start:], "\n}\n")
	if end == -1 {
		t.Fatalf("listTopModels handler end not found")
	}
	handler := body[start : start+end+2]

	// 2026-10-13 S3 波 2（停写切换）：源从 _request_logs_hot 换到会话族
	// 原生源（SessionFamilyTurnsSourceSQL 拼接）。原来的 hot 钉桩理由
	// （2026-08-26：视图拖列式分区）保持有效，所以**两个方向都禁**：
	// 不得读会拖列式分区的 canonical 视图，也不得留在停写后会排空的
	// v1 hot 表。
	//
	// ★ 2026-12-21（C-08）：合法源换成**瘦源**（ModelOnly 系列）。
	//   ★ 胖源（SessionFamilyTurnsSourceSQL / …HotSourceSQL）现在**也判红** ——
	//     不是因为它们「错」，而是因为它们会把本轮 26× 的提速退回去
	//     （115 列全投影 + JOIN details ⇒ 别名 LATERAL 逐行求值 = 2.5s）。
	//   ⇒ 「不许拖列式分区」这条原始意图**由瘦源天然满足**
	//     （瘦源直读 session_turns / session_turns_hot 两张原生表）。
	if !strings.Contains(handler, "SessionFamilyTurnsModelOnlySourceSQL") {
		t.Fatalf("listTopModels must read the native session-turn family via the thin source (v1 hot drains after the S4 stop-write); full handler:\n%s", handler)
	}
	// 2026-10-15：短窗走 Hot 源，长窗仍走全族源。
	if !strings.Contains(handler, "SessionFamilyTurnsModelOnlyHotSourceSQL") {
		t.Fatalf("listTopModels must offer the thin hot source for ≤8d windows; full handler:\n%s", handler)
	}
	// ★ 2026-12-21（C-08）：不得回退到 115 列胖源（会把 26× 提速退回去）。
	if strings.Contains(handler, "dbpkg.SessionFamilyTurnsSourceSQL()") ||
		strings.Contains(handler, "dbpkg.SessionFamilyTurnsHotSourceSQL()") {
		t.Fatalf("listTopModels must not use the 115-column fat source (production measured 2584ms vs 98ms); full handler:\n%s", handler)
	}
	// Source must NOT be the partitioned view (columnar scan).
	// Use the SQL-shaped token to ignore the historical comment that
	// mentions the old view by name.
	if strings.Contains(handler, "FROM request_logs_with_current_month rl") {
		t.Fatalf("listTopModels must not scan the partitioned view; full handler:\n%s", handler)
	}
	if strings.Contains(handler, "FROM _request_logs_hot rl") {
		t.Fatalf("listTopModels must not read the draining v1 hot table; full handler:\n%s", handler)
	}
	// Must keep an explicit context timeout.
	if !strings.Contains(handler, "context.WithTimeout") {
		t.Fatalf("listTopModels must keep an explicit context.WithTimeout")
	}
}
