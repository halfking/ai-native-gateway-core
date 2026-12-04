package startup

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestMigration632_RoutingAnalyticsMaterializedView verifies migration 632.
//
// The startup migration engine is Go-driven (db.applyMigrationsOnce); the
// .sql files here are DBA-facing mirrors of db.ensure* functions. These
// tests therefore assert on file contents AND on the wiring in db/db.go —
// a migration that exists only as SQL never runs (that exact gap shipped
// initially and is what the wiring assertions guard against).
func TestMigration632_RoutingAnalyticsMaterializedView(t *testing.T) {
	readUp := func(t *testing.T) string {
		t.Helper()
		up, err := os.ReadFile("up/632_routing_analytics_materialized_view.sql")
		require.NoError(t, err, "up migration file should exist")
		return string(up)
	}

	t.Run("files_exist_and_transactional", func(t *testing.T) {
		upSQL := readUp(t)
		require.NotEmpty(t, upSQL)

		down, err := os.ReadFile("down/632_routing_analytics_materialized_view.down.sql")
		require.NoError(t, err, "down migration file should exist")
		downSQL := string(down)

		require.Contains(t, upSQL, "BEGIN;", "up migration must be transactional")
		require.Contains(t, upSQL, "COMMIT;", "up migration must be transactional")
		require.Contains(t, downSQL, "BEGIN;", "down migration must be transactional")
		require.Contains(t, downSQL, "COMMIT;", "down migration must be transactional")
	})

	t.Run("creates_required_views_and_columns", func(t *testing.T) {
		upSQL := readUp(t)

		// Replayable rewrite (2026-09-05): the SQL mirror drops and recreates
		// both matviews so a direct replay always converges (same discipline
		// as migration 658 — a stale CREATE OR REPLACE cannot change columns).
		// Runtime behaviour stays owned by db.go's IF NOT EXISTS ensure path.
		require.Contains(t, upSQL,
			"DROP MATERIALIZED VIEW IF EXISTS public.routing_analytics_7d CASCADE;",
			"should drop routing_analytics_7d for replayable recreation")
		require.Contains(t, upSQL,
			"CREATE MATERIALIZED VIEW public.routing_analytics_7d AS",
			"should create routing_analytics_7d materialized view")
		require.Contains(t, upSQL,
			"DROP MATERIALIZED VIEW IF EXISTS public.routing_audit_summary_7d CASCADE;",
			"should drop routing_audit_summary_7d for replayable recreation")
		require.Contains(t, upSQL,
			"CREATE MATERIALIZED VIEW public.routing_audit_summary_7d AS",
			"should create routing_audit_summary_7d materialized view")

		// Scope the column check to the view's own SELECT statement.
		//
		// This used to be a whole-file `require.Contains(upSQL, "refreshed_at")`,
		// which was correct only while the column belonged to the view. Migration
		// 837 moved that name into a separate routing_mv_refresh_state table, so
		// the whole-file form started passing for the wrong reason — the string
		// now comes from a different object entirely. A whole-file containment
		// check cannot tell "this view has this column" from "this file mentions
		// this word"; only the statement block can.
		body := matviewSelectBody(t, upSQL, "public.routing_analytics_7d")
		for _, col := range []string{
			"time_bucket",
			"effective_task_type",
			"effective_model",
			"effective_work_type",
			"effective_provider_id",
			"is_auto_request",
			"tenant_id",
			"request_count",
			"success_count",
			"p95_latency_ms",
			"total_cost_usd",
		} {
			require.Contains(t, body, col,
				"routing_analytics_7d should include column %s", col)
		}
	})

	t.Run("creates_required_indexes", func(t *testing.T) {
		upSQL := readUp(t)

		// Plain-column unique index is required for REFRESH ... CONCURRENTLY
		// (PG rejects expression indexes, SQLSTATE 55000 — seen on prod
		// 2026-09-01). The mirror needs no IF NOT EXISTS: the matviews are
		// dropped and recreated in the same replay, and the legacy _pkey
		// expression indexes die with the DROP ... CASCADE above (db.go keeps
		// the explicit `DROP INDEX IF EXISTS routing_analytics_7d_pkey` for
		// its no-drop in-place repair path).
		require.Contains(t, upSQL,
			"CREATE UNIQUE INDEX routing_analytics_7d_ukey\n  ON public.routing_analytics_7d (",
			"should create plain-column unique index for CONCURRENTLY refresh")
		require.NotContains(t, upSQL, "routing_analytics_7d_pkey",
			"legacy expression index must not be recreated by the replay")

		for _, idx := range []string{
			"routing_analytics_7d_task_model_idx",
			"routing_analytics_7d_time_idx",
			"routing_analytics_7d_tenant_idx",
			"routing_audit_summary_7d_ukey",
		} {
			require.Contains(t, upSQL, idx, "should create index %s", idx)
		}
	})

	t.Run("null_safe_unique_index", func(t *testing.T) {
		// Regression guard (2026-08-31 audit): is_auto_request must be
		// normalized to FALSE in the view. With raw NULLs, GROUP BY keeps
		// NULL and FALSE in separate buckets while the unique index maps
		// both onto the same COALESCE key → CREATE UNIQUE INDEX fails with
		// a duplicate key → startup aborts.
		upSQL := readUp(t)
		require.Contains(t, upSQL, "COALESCE(is_auto_request, FALSE) AS is_auto_request",
			"is_auto_request must be NULL-normalized in the view definition")
	})

	t.Run("tenant_id_text_placeholder", func(t *testing.T) {
		// Regression guard: tenant_id is TEXT in this schema (verified on
		// prod 252 PG). The unique indexes must use plain tenant_id columns:
		// PG rejects expression indexes for REFRESH ... CONCURRENTLY
		// (SQLSTATE 55000), and integer COALESCE placeholders are type
		// errors against text. Plain columns are safe because GROUP BY
		// collapses NULL keys into a single row. Both the SQL mirror and
		// the Go startup DDL must stay in sync.
		upSQL := readUp(t)
		require.Contains(t, upSQL, "CREATE UNIQUE INDEX routing_audit_summary_7d_ukey\n  ON public.routing_audit_summary_7d (tenant_id);",
			"audit summary unique index must be the plain tenant_id column")

		dbSrc, err := os.ReadFile("../../../db/session_migrations.go")
		require.NoError(t, err)
		src := string(dbSrc)
		require.Contains(t, src, "routing_analytics_7d_ukey",
			"startup DDL must create the plain-column ukey index")
		require.Contains(t, src, "routing_audit_summary_7d_ukey",
			"startup DDL must create the plain-column audit ukey index")
		require.NotContains(t, src, "COALESCE(tenant_id, -1)",
			"startup DDL must not use integer placeholders for text tenant_id")
	})

	t.Run("provider_credential_fallback_parity", func(t *testing.T) {
		// Regression guard: the view's provider column must keep the same
		// COALESCE(provider_id, credential lookup) fallback as the base
		// L2→L3 query, or the Sankey 'unknown' provider share differs
		// between materialized and base paths.
		upSQL := readUp(t)
		require.Contains(t, upSQL, "FROM credentials cr WHERE cr.id = credential_id",
			"effective_provider_id must fall back to the credential's provider")
	})

	t.Run("excludes_probe_and_self_check_rows", func(t *testing.T) {
		upSQL := readUp(t)
		for _, fragment := range []string{
			"COALESCE(origin_stage, '') NOT IN",
			"COALESCE(task_type, '') <> 'probe_triggered'",
			"COALESCE(request_id, '') NOT LIKE 'probe-%'",
		} {
			require.Contains(t, upSQL, fragment, "routing materialized views must exclude probe traffic")
		}
		for _, stage := range []string{"self_check", "node_probe", "system_health", "probe_direct", "probe_v2", "model_probe", "passive_probe", "manual"} {
			require.Contains(t, upSQL, stage, "probe stage %s must be excluded", stage)
		}
	})

	t.Run("uses_narrow_source_view_and_7d_window", func(t *testing.T) {
		upSQL := readUp(t)
		// Replayable rewrite (2026-09-05): analytics aggregates the narrow
		// routing_analytics_source view (request_logs_hot UNION ALL
		// request_logs). The old frozen wrapper
		// request_logs_with_current_month_without_customer_id never gained
		// origin_stage, so replaying a wrapper-based definition fails with
		// SQLSTATE 42703 on any current database (observed 2026-09-04).
		require.Contains(t, upSQL,
			"CREATE VIEW public.routing_analytics_source AS",
			"should define the narrow routing_analytics_source view")
		require.Contains(t, upSQL, "FROM public.request_logs_hot\nUNION ALL",
			"source view must union the hot table with the parent")
		require.Contains(t, upSQL, "FROM public.request_logs;",
			"source view must include the parent request_logs table")
		require.Contains(t, upSQL, "FROM public.routing_analytics_source",
			"matviews must aggregate the narrow source view")
		require.NotContains(t, upSQL, "FROM request_logs_with_current_month_without_customer_id",
			"must not aggregate the frozen request-log wrapper (SQLSTATE 42703 on replay)")
		require.Contains(t, upSQL, "ts >= NOW() - INTERVAL '7 days'",
			"should aggregate a 7-day window")
	})

	t.Run("wired_into_go_migration_engine", func(t *testing.T) {
		// The SQL file is only a mirror; db.applyMigrationsOnce must call
		// the ensure function or none of this ever executes.
		dbSrc, err := os.ReadFile("../../../db/db.go")
		require.NoError(t, err, "db/db.go should be readable")
		src := string(dbSrc)
		routingSrc, err := os.ReadFile("../../../db/routing_migrations.go")
		require.NoError(t, err)
		sessionSrc, err := os.ReadFile("../../../db/session_migrations.go")
		require.NoError(t, err)

		require.Contains(t, src,
			"ensureRoutingAnalyticsMaterializedViews(migCtx)",
			"ensureRoutingAnalyticsMaterializedViews must be called from applyMigrationsOnce")
		require.Contains(t, string(routingSrc), "conn.Exec(ctx, routingAnalyticsMVSQL)",
			"ensureRoutingAnalyticsMaterializedViews must execute the view DDL")
		require.Contains(t, string(sessionSrc),
			"CREATE MATERIALIZED VIEW IF NOT EXISTS routing_analytics_7d",
			"startup DDL must define the routing_analytics_7d view SQL")
		require.Contains(t, string(sessionSrc), "COALESCE(is_auto_request, FALSE) AS is_auto_request",
			"startup DDL must NULL-normalize is_auto_request")

		// ★ 2026-10-24（v1 → session_turns 替换轮）：这条子判据的**机制**换了主人。
		//
		// 旧形态：db.go 有一句 ensureRoutingAnalyticsColumns，给 v1 族补
		// task_type / origin_stage / origin_actor；本子判据钉的是「补列必须
		// 发生在物化视图之前」。
		//
		// 新形态：v1 族已随 890 物理删除 ⇒ 补列的那句自愈链整条删除；
		// 这三列现在由**启动迁移链**建在会话族上（session_turns.task_type /
		// origin_stage / origin_actor），并由 canonical 视图
		// request_logs_with_current_month 投影成 v1 同名列 ⇒ 物化视图的源
		// （routing_analytics_source）读的正是 canonical 视图。
		//
		// ⇒ 承重不变式**没变**（「依赖的列必须先在位」），变的是「谁来保证它
		// 在位」。新形态下它的载体是 **canonical 视图的 ensure 顺序**：
		// 视图必须先被装好（否则 routing_analytics_source 建不出来），
		// 然后才是物化视图。
		viewAt := strings.Index(src, "ensureRequestLogsCurrentMonthView(migCtx)")
		viewsAt := strings.Index(src, "ensureRoutingAnalyticsMaterializedViews(migCtx)")
		require.GreaterOrEqual(t, viewAt, 0,
			"canonical 视图（会话族两臂体）的自愈必须在启动序列里")
		require.Greater(t, viewsAt, viewAt,
			"canonical 视图必须先于 routing analytics 物化视图就位（物化视图的源读的就是它）")

		// 910 改为直接读取 canonical 视图背后的热表和分区父表。
		sourceDDL := sliceBetween(t, string(sessionSrc), "CREATE OR REPLACE VIEW routing_analytics_source AS", "`")
		require.Contains(t, sourceDDL, "FROM public.session_turns_hot t")
		require.Contains(t, sourceDDL, "FROM public.session_turns t")
		require.NotContains(t, sourceDDL, "FROM request_logs_with_current_month")
		// ★ 2026-12-05 合入（源自 codex/audit-split-a7d1 的 6076ebec）：
		//   上一条只断了 v1 族的**包装视图**（request_logs_with_current_month），
		//   没断**底表**本身 —— 源视图若被改写成直接读 _request_logs，
		//   42P01 会打在物化视图刷新路径上（每次刷新都炸），而不是启动时。
		//   ⇒ 补一条底表级缺席判据。
		require.NotContains(t, sourceDDL, "FROM public._request_logs")
		require.NotContains(t, src, "ALTER TABLE IF EXISTS _request_logs",
			"boot 路径上不许再对已退役的 v1 族做 DDL")
		require.NotContains(t, string(routingSrc), "ALTER TABLE IF EXISTS _request_logs")
		require.NotContains(t, string(sessionSrc), "ALTER TABLE IF EXISTS _request_logs")
	})

	t.Run("view_definitions_do_not_carry_refreshed_at", func(t *testing.T) {
		// Migration 837: a volatile NOW() column in the target list made every
		// recomputed tuple differ, so REFRESH ... CONCURRENTLY rewrote 100% of
		// both views every cycle. The refresh time now lives in
		// routing_mv_refresh_state. See migration_837_test.go for the
		// behavioural gates; this one only pins the mirror.
		upSQL := readUp(t)
		for _, view := range []string{"public.routing_analytics_7d", "public.routing_audit_summary_7d"} {
			require.NotContains(t, matviewSelectBody(t, upSQL, view), "refreshed_at",
				"%s must not carry refreshed_at after migration 837", view)
		}
	})

	t.Run("down_migration_drops_views", func(t *testing.T) {
		down, err := os.ReadFile("down/632_routing_analytics_materialized_view.down.sql")
		require.NoError(t, err)
		downSQL := string(down)

		require.Contains(t, downSQL, "DROP MATERIALIZED VIEW IF EXISTS routing_analytics_7d",
			"should drop routing_analytics_7d")
		require.Contains(t, downSQL, "DROP MATERIALIZED VIEW IF EXISTS routing_audit_summary_7d",
			"should drop routing_audit_summary_7d")
		require.True(t, strings.Contains(downSQL, "CASCADE"),
			"should CASCADE to drop dependent indexes")
	})
}

// matviewSelectBody returns the text of one CREATE MATERIALIZED VIEW statement,
// from the CREATE keyword up to (not including) its terminating semicolon.
//
// Needed because every 837-era gate has to distinguish "this view has this
// column" from "this file mentions this word". The refresh timestamp in
// particular now lives on a different object (routing_mv_refresh_state), and
// whole-file containment passes for the wrong reason.
func matviewSelectBody(t *testing.T, sql, viewName string) string {
	t.Helper()
	re := regexp.MustCompile(`CREATE MATERIALIZED VIEW (IF NOT EXISTS )?(public\.)?` +
		regexp.QuoteMeta(viewName) + `\b`)
	loc := re.FindStringIndex(sql)
	require.NotNil(t, loc, "should contain CREATE MATERIALIZED VIEW %s", viewName)
	rest := sql[loc[0]:]
	j := strings.Index(rest, ";")
	require.Greater(t, j, 0, "%s statement should be terminated by a semicolon", viewName)
	return rest[:j]
}

// matviewTargetList returns only the SELECT list of a materialized view — the
// part that decides whether a REFRESH has to rewrite a row.
//
// Scope matters: the row-diff that REFRESH ... CONCURRENTLY performs compares
// the recomputed tuple against the stored one. Only the target list feeds that
// tuple. `WHERE ts >= NOW() - INTERVAL '7 days'` also contains NOW(), and it is
// completely harmless — it selects which rows are in the result, it does not
// change the value of any column. Asserting "no NOW() in the statement" is
// therefore wrong; it turns a real fix into a gate nobody can satisfy.
func matviewTargetList(t *testing.T, sql, viewName string) string {
	t.Helper()
	body := matviewSelectBody(t, sql, viewName)
	m := regexp.MustCompile(`(?ms)^\s*SELECT\b(.*?)^\s*FROM\b`).FindStringSubmatch(body)
	require.NotNil(t, m, "%s should have a SELECT list terminated by FROM", viewName)
	return m[1]
}
