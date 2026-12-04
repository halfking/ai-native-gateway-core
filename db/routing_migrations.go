package db

import (
	"context"
	"fmt"
	"log/slog"
)

// routing_migrations.go - Routing 路由相关的 schema 迁移方法

func (d *DB) ensureRoutingAnalyticsMaterializedViews(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}

	// Fast idempotent path: views present AND the plain-column unique
	// indexes exist → nothing to build or repair. The index check is part
	// of the gate because the original 632 deploy created expression
	// indexes (…_pkey) that REFRESH ... CONCURRENTLY rejects; instances
	// running this ensure must still swap them for …_ukey.
	var upToDate bool
	if err := d.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM pg_matviews WHERE schemaname='public' AND matviewname='routing_analytics_7d')
		   AND EXISTS (SELECT 1 FROM pg_matviews WHERE schemaname='public' AND matviewname='routing_audit_summary_7d')
		   AND EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname='public' AND indexname='routing_analytics_7d_ukey')
			   AND EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname='public' AND indexname='routing_audit_summary_7d_ukey')
			   AND POSITION('origin_stage' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_analytics_source'), true), '')) > 0
			   AND POSITION('auto_profile' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_analytics_source'), true), '')) > 0
			   -- Match the stale-definition gate below: migration 837's source
			   -- has the current columns but still reads the legacy log tables.
			   -- ★ R96 轮：source 视图换成「会话族两腿 + LATERAL 回定位」后不再引用
			   -- request_logs_with_current_month ⇒ 这里必须**同时接受两形**
			   -- （旧形 canonical / 新形 session_turn_details）⇒ 否则新形被判陈旧
			   -- ⇒ 走 CASCADE 重建路径（启动期 minutes 级），而重建并非本轮需要。
			   -- ★ 迁移 910：父表腿改普通 LEFT JOIN（仍直引 session_turn_details）
			   -- ⇒ 特征串对 910 形态天然成立，无需扩。
			   AND (
			     POSITION('request_logs_with_current_month' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_analytics_source'), true), '')) > 0
			     OR POSITION('session_turn_details' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_analytics_source'), true), '')) > 0
			   )
			   AND POSITION('origin_stage' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_analytics_7d'), true), '')) > 0
		   AND POSITION('origin_stage' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_audit_summary_7d'), true), '')) > 0
		   -- Migration 837: a definition still carrying refreshed_at is the
		   -- pre-837 shape, whose NOW() column forces a full-table rewrite on
		   -- every CONCURRENTLY refresh. Presence-of-origin_stage cannot see
		   -- that difference, so this negative check is what actually forces
		   -- 252's existing views to be rebuilt.
		   AND POSITION('refreshed_at' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_analytics_7d'), true), '')) = 0
		   AND POSITION('refreshed_at' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_audit_summary_7d'), true), '')) = 0
		   AND to_regclass('public.routing_mv_refresh_state') IS NOT NULL
	`).Scan(&upToDate); err == nil && upToDate {
		return nil
	}

	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	// CREATE aggregates the full 7-day partition; the default 30s
	// statement_timeout on prod would cancel it mid-boot.
	if _, err := conn.Exec(ctx, `SET statement_timeout = '10min'`); err != nil {
		return err
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SET statement_timeout = DEFAULT`)
	}()

	var staleDefinition, viewsExistedBefore bool
	if err := conn.QueryRow(ctx, `
		SELECT
			(to_regclass('public.routing_analytics_7d') IS NOT NULL
			 OR to_regclass('public.routing_audit_summary_7d') IS NOT NULL
			 OR to_regclass('public.routing_analytics_source') IS NOT NULL),
			CASE
				WHEN to_regclass('public.routing_analytics_7d') IS NOT NULL
				 AND to_regclass('public.routing_audit_summary_7d') IS NOT NULL
				 AND to_regclass('public.routing_analytics_source') IS NOT NULL
				THEN NOT (
					POSITION('origin_stage' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_analytics_source'), true), '')) > 0
					AND POSITION('origin_stage' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_analytics_7d'), true), '')) > 0
					AND POSITION('origin_stage' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_audit_summary_7d'), true), '')) > 0
					-- 837: drop the pre-837 NOW() refreshed_at shape (see the
					-- matching negative checks in the fast-path gate above).
					AND POSITION('refreshed_at' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_analytics_7d'), true), '')) = 0
					AND POSITION('refreshed_at' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_audit_summary_7d'), true), '')) = 0
					-- S3 波 2（2026-10-13 停写切换）：source 重建体的 FROM 直接
					-- 引用 canonical 视图；pre-S3波2 旧体 FROM 的是
					-- _request_logs_hot / _request_logs 底表。⚠ 量具注意：
					-- pg_get_viewdef **不内联**嵌套视图（实测本库），重建体的
					-- 定义里只有 request_logs_with_current_month 这个关系名、
					-- 不会出现 session_turns——按直接 FROM 引用判，别按展开体判。
					-- 缺该引用 = 本轮视图化未应用 ⇒ 判陈旧走下方 CASCADE 重建
					-- 路径（一次性代价：两只 MV 随依赖摘除后按新 source 重建，
					-- refresh 机制回填，与 837 迁移同形）。
						-- ★ R96 轮：与上面 fast-path gate 保持同一口径 —— 两形都算「新」，
						-- 只有两形都不沾（= pre-S3波2 的 v1 直读体）才判陈旧。
						-- ★ 迁移 910 的 hash-join 形态同样直引 session_turn_details
						-- ⇒ 特征串天然成立。
					AND (
					  POSITION('request_logs_with_current_month' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_analytics_source'), true), '')) > 0
					  OR POSITION('session_turn_details' IN COALESCE(pg_get_viewdef(to_regclass('public.routing_analytics_source'), true), '')) > 0
					)
				)
				WHEN to_regclass('public.routing_analytics_7d') IS NOT NULL
				  OR to_regclass('public.routing_audit_summary_7d') IS NOT NULL
				  OR to_regclass('public.routing_analytics_source') IS NOT NULL
				THEN TRUE
				ELSE FALSE
			END
	`).Scan(&viewsExistedBefore, &staleDefinition); err != nil {
		return err
	}
	// Missing ukey with an existing MV cannot be repaired by CREATE IF NOT
	// EXISTS (it keeps the duplicate-bearing rows from the alias-shadowing
	// GROUP BY). Force a full rebuild so routingAnalyticsMVSQL recreates
	// content under GROUP BY 1..7 before CREATE UNIQUE INDEX.
	var missingUkey bool
	if err := conn.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM pg_matviews WHERE schemaname='public' AND matviewname='routing_analytics_7d')
		   AND NOT EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname='public' AND indexname='routing_analytics_7d_ukey')
	`).Scan(&missingUkey); err != nil {
		return err
	}

	if staleDefinition || missingUkey {
		// 837 形状迁移（2026-10-06 本地实证的启动自锁修复）：新定义相对
		// 旧 source 视图是**减列**（origin_actor 摘除），而 CREATE OR REPLACE
		// VIEW 只允许在末尾加列（SQLSTATE 42P16 cannot drop columns from
		// view）——减列必须整只重建。前两条 CASCADE 先摘掉 MV 对 source
		// 的依赖，source 才 drop 得动；随后 routingAnalyticsMVSQL 按新形状
		// 重建 source + 两只 MV。
		if _, err := conn.Exec(ctx, `
			DROP MATERIALIZED VIEW IF EXISTS routing_analytics_7d CASCADE;
			DROP MATERIALIZED VIEW IF EXISTS routing_audit_summary_7d CASCADE;
			DROP VIEW IF EXISTS routing_analytics_source;
		`); err != nil {
			return err
		}
	}

	// Migration 649 performs the same one-time rebuild for SQL-driven
	// deployments; this ensure path covers Go-driven startup upgrades.
	if _, err := conn.Exec(ctx, routingAnalyticsMVSQL); err != nil {
		return err
	}
	// Stamp only when the content was genuinely regenerated: either we just
	// dropped the old views, or none existed and CREATE populated them. On
	// the index-repair path (views kept, only a missing ukey recreated) the
	// content is exactly as stale as it was, so claiming freshness there
	// would hide a dead refresher behind the 15-minute contract.
	if !viewsExistedBefore || staleDefinition || missingUkey {
		if err := stampRoutingMVRefresh(ctx, conn, RoutingMVViewNames...); err != nil {
			return err
		}
	}
	slog.Info("routing analytics materialized views ensured (migration 632)",
		"rebuilt", !viewsExistedBefore || staleDefinition)
	return nil
}

// ensureOrchestrationRuntimeInstancesSchema mirrors
// sql/migrations/startup/664_orchestration_and_stats_tables.sql.
// This table is used by external orchestration services to register and track runtime instances.
// It must exist at startup because background workers (e.g., orchestration registration)
// attempt to write to it immediately after boot.

func (d *DB) ensureWorkTypeSchema(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	if _, err := d.pool.Exec(ctx, workTypeSchemaSQL); err != nil {
		return err
	}
	// ★ 2026-10-24（v1 → session_turns 替换轮）：本函数原来还有一条 v1 腿 ——
	// 给 _request_logs 补 work_type 列 + idx_request_logs_work_type 索引
	// （单列 DDL，曾是启动路径上最后一处未守卫的 v1 锁源）。v1 族随 890 退役
	// ⇒ 族不存在 ⇒ ALTER 一张不存在的表 = 42P01 ⇒ boot 失败 ⇒ 该腿失效。
	//
	// ⇒ v1 腿删除，只保留 workTypeSchemaSQL（只碰 work_type_config /
	//   work_type_model_route 两张配置小表，幂等且便宜）。
	//
	// ⇒ work_type 本身在会话族由迁移链提供（session_turns.work_type），
	//   且 canonical 视图把它投影成 v1 同名列 ⇒ 读方零改动。
	slog.Info("work_type_config schema ensured (22 seed rows idempotent)")
	return nil
}

// ensureWorkTypeRouteCoverage mirrors sql/migrations/startup/
// 709_work_type_route_coverage.sql. 2026-09-14 auto-matching audit O1′-c
// (human-confirmed): the V2 funnel (WorkTypeRouteStore) only grants the full
// candidate pool to l1_task_type values with enabled routes; classes without
// routes always draw from the 48h fallback pool. Production had no routes for
// code_audit / function_call / intent_classification / planning.
//
// Idempotent: config rows use ON CONFLICT DO NOTHING; route blocks only seed
// when the work_type_key has NO routes at all (491 "administrator-managed
// route sets remain untouched" convention), so rebooting never reverts
// operator edits. Stamps schema_migrations version 706 (dual-ledger
// convention, 701/703/704 style).

func (d *DB) ensureWorkTypeRouteCoverage(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		INSERT INTO work_type_config (key, label, category, l1_task_type, default_profile, tags, prompt_keywords, sort_order)
		VALUES
		  ('code_audit',            '代码审计', '研发', 'code_audit',            'smart',       ARRAY['code','audit'],        ARRAY['审计','审查','安全','漏洞'],     25),
		  ('intent_classification', '意图分类', '通用', 'intent_classification', 'speed_first', ARRAY['classification','intent'], ARRAY['意图','分类','路由'],     26),
		  ('planning',              '任务规划', '研发', 'planning',              'smart',       ARRAY['planning','plan'],     ARRAY['规划','计划','拆解','步骤'],     27)
		ON CONFLICT (key) DO NOTHING;

		INSERT INTO work_type_model_route (work_type_key, canonical_name, weight, min_score, enabled, tier)
		SELECT v.work_type_key, v.canonical_name, v.weight, 0, TRUE, v.tier
		FROM (VALUES
		  ('fn_call', 'deepseek-v4-flash', 1.00::numeric, 'primary'),
		  ('fn_call', 'minimax-m2.7',      0.85::numeric, 'secondary'),
		  ('fn_call', 'glm-5.2',           0.80::numeric, 'secondary')
		) AS v(work_type_key, canonical_name, weight, tier)
		WHERE NOT EXISTS (
		  SELECT 1 FROM work_type_model_route r WHERE r.work_type_key = v.work_type_key
		)
		ON CONFLICT (work_type_key, canonical_name) DO NOTHING;

		INSERT INTO work_type_model_route (work_type_key, canonical_name, weight, min_score, enabled, tier)
		SELECT v.work_type_key, v.canonical_name, v.weight, 0, TRUE, v.tier
		FROM (VALUES
		  ('code_audit', 'deepseek-v4-flash', 1.00::numeric, 'primary'),
		  ('code_audit', 'glm-5.2',           0.80::numeric, 'secondary')
		) AS v(work_type_key, canonical_name, weight, tier)
		WHERE NOT EXISTS (
		  SELECT 1 FROM work_type_model_route r WHERE r.work_type_key = v.work_type_key
		)
		ON CONFLICT (work_type_key, canonical_name) DO NOTHING;

		INSERT INTO work_type_model_route (work_type_key, canonical_name, weight, min_score, enabled, tier)
		SELECT v.work_type_key, v.canonical_name, v.weight, 0, TRUE, v.tier
		FROM (VALUES
		  ('intent_classification', 'deepseek-v4-flash', 1.00::numeric, 'primary'),
		  ('intent_classification', 'glm-5.2',           0.80::numeric, 'secondary')
		) AS v(work_type_key, canonical_name, weight, tier)
		WHERE NOT EXISTS (
		  SELECT 1 FROM work_type_model_route r WHERE r.work_type_key = v.work_type_key
		)
		ON CONFLICT (work_type_key, canonical_name) DO NOTHING;

		INSERT INTO work_type_model_route (work_type_key, canonical_name, weight, min_score, enabled, tier)
		SELECT v.work_type_key, v.canonical_name, v.weight, 0, TRUE, v.tier
		FROM (VALUES
		  ('planning', 'deepseek-v4-flash', 1.00::numeric, 'primary'),
		  ('planning', 'glm-5.2',           0.80::numeric, 'secondary')
		) AS v(work_type_key, canonical_name, weight, tier)
		WHERE NOT EXISTS (
		  SELECT 1 FROM work_type_model_route r WHERE r.work_type_key = v.work_type_key
		)
		ON CONFLICT (work_type_key, canonical_name) DO NOTHING;

		INSERT INTO public.schema_migrations (version, description)
		VALUES ('709', 'work_type route coverage for code_audit/function_call/intent_classification/planning (auto-matching audit O1''-c)')
		ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;
	`)
	if err != nil {
		return err
	}
	slog.Info("work_type route coverage ensured (migration 709)")
	return nil
}

// ensureWorkTypeRouteSource mirrors sql/migrations/startup/
// 831_work_type_route_source.sql.
//
// Why this exists: two writers replace a work type's full route set —
// admin/acc_work_types.go syncWorkTypesFromACC and admin/work_types.go
// putRoutes — and neither recorded ownership. The ACC seed carries
// `model_routes: []` on all 22 entries, so a successful sync deleted
// every route for a key and reinserted none, silently wiping routes an
// operator had configured through the admin UI. The sync now deletes only
// rows it owns (source='acc') and inserts with ON CONFLICT DO NOTHING, so
// an operator's route for a model always wins.
//
// Ordering constraint: this must run after ensureWorkTypeRouteCoverage,
// which seeds routes and is unaffected, and before any sync runs.
//
// The DEFAULT 'operator' backfill is deliberate, not a convenience: no ACC
// sync has ever completed (the gateway requests /api/llm/work-types while
// acc-go serves /api/v2/llm/work-types, so it 404s), which means every
// existing row was written by the admin UI. Backfilling to 'acc' would
// hand the next sync permission to delete them.
//
// Idempotent: ADD COLUMN IF NOT EXISTS, guarded UPDATE, drop/add CHECK.
// Stamps schema_migrations version 831 (dual-ledger convention).

func (d *DB) ensureWorkTypeRouteSource(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		ALTER TABLE work_type_model_route
		    ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'operator';

		UPDATE work_type_model_route SET source = 'operator' WHERE source IS NULL OR source = '';

		ALTER TABLE work_type_model_route DROP CONSTRAINT IF EXISTS wtmr_source_check;
		ALTER TABLE work_type_model_route
		    ADD CONSTRAINT wtmr_source_check CHECK (source IN ('operator', 'acc'));

		CREATE INDEX IF NOT EXISTS idx_wtmr_key_source
		    ON work_type_model_route (work_type_key, source);

		COMMENT ON COLUMN work_type_model_route.source IS
		    'Which writer last wrote this row. The ACC sync only deletes its own (acc) rows; operator rows are never removed by a sync.';

		INSERT INTO public.schema_migrations (version, description)
		VALUES ('831', 'work_type_model_route.source: separate ACC-owned routes from operator-owned so sync stops wiping operator config')
		ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;
	`)
	if err != nil {
		return err
	}
	slog.Info("work_type_model_route.source ensured (migration 831)")
	return nil
}

// EnsureUsersTable creates the users table for multi-tenant admin authentication.

func (d *DB) ensureRoutingOverridesTable(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS routing_overrides (
		    id           BIGSERIAL PRIMARY KEY,
		    task_type    TEXT NOT NULL,
		    profile      TEXT NOT NULL DEFAULT '',
		    mode         TEXT NOT NULL CHECK (mode IN ('pin','ban')),
		    model_chosen TEXT,
		    reason       TEXT NOT NULL DEFAULT '',
		    created_by   TEXT,
		    expires_at   TIMESTAMPTZ,
		    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_routing_overrides_task_profile
		    ON routing_overrides (task_type, profile);
		CREATE INDEX IF NOT EXISTS idx_routing_overrides_expires
		    ON routing_overrides (expires_at)
		    WHERE expires_at IS NOT NULL;
		CREATE UNIQUE INDEX IF NOT EXISTS idx_routing_overrides_unique
		    ON routing_overrides (task_type, profile, COALESCE(model_chosen, ''), mode);
	`)
	if err != nil {
		return err
	}
	slog.Info("routing_overrides table ensured")
	return nil
}

// ensureRoutingOverridesAudit creates the audit-log table and
// trigger for routing_overrides (P7.9). Every INSERT, UPDATE, and
// DELETE is logged with the actor (from app.current_admin session
// GUC), the action type, and the row state before/after.
//
// Why a trigger: the audit log is correctness-critical. A trigger
// in the same transaction as the DML guarantees atomic audit (no
// missed writes on crash). An application-level log could miss
// writes if the app crashes between DML and log write.

func (d *DB) ensureRoutingOverridesAudit(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS routing_overrides_audit (
		    id              BIGSERIAL PRIMARY KEY,
		    ts              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		    action          TEXT NOT NULL
		                    CHECK (action IN ('insert','update','delete')),
		    override_id     BIGINT,
		    task_type       TEXT,
		    profile         TEXT,
		    mode            TEXT,
		    model_chosen    TEXT,
		    reason          TEXT,
		    expires_at      TIMESTAMPTZ,
		    old_expires_at  TIMESTAMPTZ,
		    actor           TEXT
		);
		CREATE INDEX IF NOT EXISTS idx_routing_overrides_audit_ts
		    ON routing_overrides_audit (ts DESC);
		CREATE INDEX IF NOT EXISTS idx_routing_overrides_audit_actor_ts
		    ON routing_overrides_audit (actor, ts DESC)
		    WHERE actor IS NOT NULL;
		CREATE INDEX IF NOT EXISTS idx_routing_overrides_audit_override_ts
		    ON routing_overrides_audit (override_id, ts DESC)
		    WHERE override_id IS NOT NULL;

		CREATE OR REPLACE FUNCTION routing_overrides_audit_fn()
		RETURNS TRIGGER AS $$
		DECLARE
		    v_actor TEXT := COALESCE(
		        NULLIF(current_setting('app.current_admin', true), ''),
		        'system'
		    );
		BEGIN
		    IF (TG_OP = 'INSERT') THEN
		        INSERT INTO routing_overrides_audit
		            (action, override_id, task_type, profile, mode,
		             model_chosen, reason, expires_at, actor)
		        VALUES
		            ('insert', NEW.id, NEW.task_type, NEW.profile, NEW.mode,
		             NEW.model_chosen, NEW.reason, NEW.expires_at, v_actor);
		        RETURN NEW;
		    ELSIF (TG_OP = 'UPDATE') THEN
		        IF NEW.expires_at IS DISTINCT FROM OLD.expires_at
		           OR NEW.reason IS DISTINCT FROM OLD.reason
		           OR NEW.model_chosen IS DISTINCT FROM OLD.model_chosen
		        THEN
		            INSERT INTO routing_overrides_audit
		                (action, override_id, task_type, profile, mode,
		                 model_chosen, reason, expires_at, old_expires_at,
		                 actor)
		            VALUES
		                ('update', NEW.id, NEW.task_type, NEW.profile, NEW.mode,
		                 NEW.model_chosen, NEW.reason, NEW.expires_at,
		                 OLD.expires_at, v_actor);
		        END IF;
		        RETURN NEW;
		    ELSIF (TG_OP = 'DELETE') THEN
		        INSERT INTO routing_overrides_audit
		            (action, override_id, task_type, profile, mode,
		             model_chosen, reason, expires_at, actor)
		        VALUES
		            ('delete', OLD.id, OLD.task_type, OLD.profile, OLD.mode,
		             OLD.model_chosen, OLD.reason, OLD.expires_at, v_actor);
		        RETURN OLD;
		    END IF;
		    RETURN NULL;
		END;
		$$ LANGUAGE plpgsql;
	`)
	if err != nil {
		return err
	}
	// R60 S6-1（2026-09-23）定义感知守卫：审计触发器存储定义
	// （pg_get_triggerdef）与期望等价时跳过 DROP+CREATE；漂移回落原路径。
	roTriggerDDL := `
		CREATE TRIGGER routing_overrides_audit_trg
			AFTER INSERT OR UPDATE OR DELETE ON routing_overrides
			FOR EACH ROW EXECUTE FUNCTION routing_overrides_audit_fn()`
	if d.triggersCurrent(ctx, "routing_overrides", []string{roTriggerDDL}) {
		slog.Info("routing_overrides_audit ensured (table + 3 indexes + trigger, trigger definition short-circuit)")
		return nil
	}
	if _, err := d.pool.Exec(ctx, `
		DROP TRIGGER IF EXISTS routing_overrides_audit_trg ON routing_overrides;
		`+roTriggerDDL+`;
	`); err != nil {
		return err
	}
	slog.Info("routing_overrides_audit ensured (table + 3 indexes + trigger)")
	return nil
}

// ensurePassiveProbeStateSchema mirrors db/migrations/019_passive_probe_state.sql
// for startup apply. Idempotent. Creates:
//  1. passive_probe_state table for Layer 5 passive observation
//  2. model_probe_state v5 columns (last_unavailable_reason, last_err_code, next_retry_at_override)
//  3. Index for fast reviewing state queries
//
// Without this startup apply, the PassiveProbeListener worker logs
// "relation does not exist" errors every 30s and the /api/routing/
// recent-model-failures endpoint returns 500.

func (d *DB) ensureRoutingRecentSuccessRate(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	// ★ 2026-10-24（v1 → session_turns 替换轮）：本函数原来还有一条 v1 腿 ——
	// 给 _request_logs_hot 补 task_type / origin_stage 两列（它在最热大表上，
	// 是「每次 boot 取 ACCESS EXCLUSIVE」的最后一条）。v1 族随 890 退役 ⇒
	// 该腿失效 ⇒ 删除。
	//
	// ⇒ 这两列由**会话族**提供：session_turns.task_type 在基线里，
	//   session_turns.origin_stage 由迁移链补齐；recent_success_rate 的
	//   函数体早已只读 session_turns_hot（见 recentSuccessRateEnsureSQL）。
	// ⇒ 保留本注释是为了让「这一跳去哪了」在代码里一眼可见。
	var fnMissing int
	if err := d.pool.QueryRow(ctx, recentSuccessRateExistsSQL).Scan(&fnMissing); err != nil {
		fnMissing = 1 // 探测出错走保守路径（含 DROP），自含幂等
	}
	if _, err := d.pool.Exec(ctx, `
		-- (1) Backfill broken_confirmed → binding available=FALSE.
		UPDATE credential_model_bindings cmb
		SET available          = FALSE,
		    unavailable_reason = 'model_probe_broken',
		    unavailable_at     = NOW()
		FROM provider_models pm
		WHERE cmb.provider_model_id = pm.id
		  AND cmb.available = TRUE
		  AND COALESCE(cmb.unavailable_reason, '') NOT LIKE 'manual%'
		  AND COALESCE(cmb.admin_protected, FALSE) = FALSE
		  AND EXISTS (
		      SELECT 1 FROM model_probe_state mps
		      WHERE mps.credential_id = cmb.credential_id
		        AND mps.raw_model_name = pm.raw_model_name
		        AND mps.state = 'broken_confirmed'
		  );
	`); err != nil {
		return err
	}
	// (2) recent_success_rate helper. Body is re-synced on every boot via
	//     CREATE OR REPLACE; the legacy 3-arg signature is dropped only while
	//     the 4-arg one is absent (signature migration window). _request_logs
	//     only receives promoted rows, so using it for the default 3-hour
	//     window yields samples=0 by design.
	//     2026-06-23: Add p_window_hours parameter for time-based windowing.
	if fnMissing > 0 {
		if _, err := d.pool.Exec(ctx, `
			DROP FUNCTION IF EXISTS public.recent_success_rate(bigint, text, int);
			DROP FUNCTION IF EXISTS public.recent_success_rate(bigint, text, int, int);
		`); err != nil {
			return err
		}
	}
	_, err := d.pool.Exec(ctx, recentSuccessRateEnsureSQL)
	if err != nil {
		return err
	}
	slog.Info("routing recent success-rate schema ensured (recent_success_rate fn + broken_confirmed backfill)")
	return nil
}

// recentSuccessRateEnsureSQL 是 recent_success_rate 的运行时 SSOT（boot 时
// CREATE OR REPLACE 自愈；428 迁移只负责首次播种，最终形状以这里的为准）。
//
// 2026-10-13 S3 波 2（停写切换）：双热腿取样。原体只读 _request_logs_hot；
// S4 停写后新流量只落 session_turns_hot，3 小时窗口滑过停写时刻后 samples
// 恒 0、rate 恒 NULL——消费方把零读成「正常」，凭据健康体系的
// BelowThreshold 恢复机制全体失灵（request_logs_stop_write_classification_test
// 登记的主失效源）。改取两族热表并集内最新的 p_sample_n 条：写门开时两腿
// 都供数（与原语义一致），停写后会话腿独供。会话腿口径：credential_id 是
// TEXT（707 S1a），数字守卫 CAST 后比较；模型键 model/canonical_model 回退
// 链对应 v1 的 outbound/client COALESCE（会话侧 outbound=t.model，值可能
// 归一化，失配只损失样本量不产生错误样本）。探针排除谓词对会话腿是防御
// 性的——探针轮次本就不镜像。
//
// ★ 890（v1 族退役）：v1 腿被**摘掉**，只剩会话腿。
//
// ⚠⚠ 为什么这一刀必须在删表**之前**落：`recent_success_rate` 被
// `provider/client.go` 的候选查询以 `CROSS JOIN LATERAL` 调用 ⇒ v1 腿
// 42P01 ⇒ **整条候选查询失败 ⇒ 选不出任何上游凭据 ⇒ 100% 流量失败**。
// 这不是"面板变暗"，是"网关不能转发"。而 CREATE OR REPLACE 对 plpgsql/
// SQL 函数体**不在创建时解析** ⇒ 函数能建成功、直到第一次被调用才炸 ⇒
// 症状与"上游全挂"同形，根因却在一次字符串手术上。
//
// ⇒ 删表前先摘腿；删表后本函数只剩会话腿，语义与 S3 波 2 的"停写后会话腿
// 独供"完全一致（v1 腿在停写后本来就恒空）。
//
// ⚠ 注释里不许出现反引号：本段 SQL 在 Go raw string 里。
//
// ★★ 2026-11-12（48h 审计第五轮）：本谓词改成**与既有索引表达式同形**。
//
//	既有索引（迁移 729 建）：
//	  idx_session_turns_hot_credential_ts
//	    ON session_turns_hot ((CASE WHEN credential_id ~ '^[0-9]+$'
//	                              THEN credential_id::bigint END), ts DESC)
//	旧谓词（本文件在此之前）：
//	  WHERE credential_id ~ '^[0-9]+$' AND credential_id::bigint = p_credential_id
//	★ 旧谓词**不是**索引键表达式 ⇒ planner 用不上该索引 ⇒ 每次调用退化成
//	  「扫 3 小时窗全量再过滤」（真库 EXPLAIN ANALYZE：13184 ms，
//	  Rows Removed by Filter: 1876）⇒ admin 的凭据监控摘要端点
//	  （admin/credential_monitor.go）对每个 (凭据 × 模型) 行做一次
//	  CROSS JOIN LATERAL 调用（74 凭据 × 2015 offer = 1959 次）
//	  ⇒ 稳定越过 15s context ⇒ **500**（245/154 生产实证）。
//	★ 同形后同查询实测 113 ms（Index Scan using 该索引，116 倍）。
//
// ★★ ★ 这一段同时是本轮最贵的教训载体：**同一个函数体有两份载体**
//
//	① SQL 迁移文件（890 播种、962 改谓词）
//	② 本文件这段 Go 运行时 SSOT（boot 时 CREATE OR REPLACE）
//	★ 而 **boot 的 ensure 链在迁移之后跑** ⇒ 只改 ① 会被 ② **覆盖回去**
//	⇒ 修复曾一度「迁移已记账、函数体却仍是旧形态」＝最坏的形态：
//	  账本说修好了，运行面没修好。
//	⇒ 纪律（见 LESSONS §698）：**改函数体必须同时改两份载体**，
//	  且门必须钉「两份载体等价」——只钉迁移文件的那道门（962 的形状门）
//	  在这个形态下**恒绿**。
//	⇒ 跨包等价门：sql/migrations/startup/migration_962_recent_success_rate_index_aligned_test.go
//	  的 TestMigration962_RuntimeSSOTCarriesTheSamePredicate。
//
// ⚠ 语义面零变化：CASE 的 ELSE 分支落 NULL ⇒ `NULL = p_credential_id`
//
//	不是真 ⇒ 非数字 credential_id 仍然匹配不上（与旧谓词完全等价）。
const recentSuccessRateEnsureSQL = `
		CREATE OR REPLACE FUNCTION public.recent_success_rate(p_credential_id BIGINT,
		                                    p_raw_model     TEXT,
		                                    p_sample_n      INT DEFAULT 50,
		                                    p_window_hours  INT DEFAULT 3)
		RETURNS TABLE(rate DOUBLE PRECISION, samples INT)
		LANGUAGE sql
		STABLE
		AS $$
			    WITH recent AS (
			        SELECT success, ts
				    FROM public.session_turns_hot
				    WHERE (CASE WHEN credential_id ~ '^[0-9]+$' THEN credential_id::bigint ELSE NULL::bigint END)
				          = p_credential_id
				      AND lower(COALESCE(model, canonical_model)) = lower(p_raw_model)
				      AND ts > NOW() - (p_window_hours || ' hours')::interval
				      AND COALESCE(task_type, '') <> 'probe_triggered'
				      AND COALESCE(origin_stage, '') NOT IN ('self_check', 'node_probe', 'system_health')
				      AND request_id NOT LIKE 'probe-%'
			    )

		    SELECT AVG(CASE WHEN success THEN 1.0 ELSE 0.0 END)::double precision,
		           COUNT(*)::int
		    FROM (
		        SELECT success FROM recent ORDER BY ts DESC LIMIT p_sample_n
		    ) newest_samples;
		$$;
	`

// ensureUnavailableRecoverAtSchema mirrors db/migrations/292_unavailable_recover_at.sql.

func (d *DB) ensureRouteIncidentSchema(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS route_incidents (
			id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			tenant_id           TEXT NOT NULL,
			endpoint_protocol   TEXT NOT NULL,
			model               TEXT NOT NULL,
			provider_id         BIGINT,
			credential_id       BIGINT,
			state               TEXT NOT NULL
				CHECK (state IN ('active', 'recovering', 'recovered')),
			failure_streak      INT  NOT NULL DEFAULT 0,
			recovery_streak     INT  NOT NULL DEFAULT 0,
			first_failure_at    TIMESTAMPTZ NOT NULL,
			last_failure_at     TIMESTAMPTZ,
			last_success_at     TIMESTAMPTZ,
			recovered_at        TIMESTAMPTZ,
			total_failures      BIGINT NOT NULL DEFAULT 0,
			total_successes     BIGINT NOT NULL DEFAULT 0,
			last_error_kind     TEXT,
			last_failure_stage  TEXT,
			resolution_source   TEXT,
			resolved_by_user    TEXT,
			resolved_reason     TEXT,
			version             BIGINT NOT NULL DEFAULT 1,
			created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		CREATE UNIQUE INDEX IF NOT EXISTS uq_route_incidents_active_route
			ON route_incidents (
				tenant_id, endpoint_protocol, model, COALESCE(provider_id, 0), COALESCE(credential_id, 0)
			)
			WHERE state IN ('active', 'recovering');
		CREATE INDEX IF NOT EXISTS idx_route_incidents_state_updated
			ON route_incidents (state, updated_at DESC);
		CREATE INDEX IF NOT EXISTS idx_route_incidents_tenant_state
			ON route_incidents (tenant_id, state, updated_at DESC);

		CREATE OR REPLACE FUNCTION touch_route_incidents_updated_at()
		RETURNS trigger
		LANGUAGE plpgsql AS $$
		BEGIN
			NEW.updated_at := now();
			RETURN NEW;
		END;
		$$;
	`)
	if err != nil {
		return err
	}
	// R60 S6-1（2026-09-23）定义感知守卫：触发器存储定义（pg_get_triggerdef）
	// 与期望等价时跳过 DROP+CREATE；漂移回落原路径。
	riTriggerDDL := `
		CREATE TRIGGER route_incidents_touch
			BEFORE UPDATE ON route_incidents
			FOR EACH ROW EXECUTE FUNCTION touch_route_incidents_updated_at()`
	riTriggerSQL := ""
	if d.triggersCurrent(ctx, "route_incidents", []string{riTriggerDDL}) {
		slog.Info("route_incidents touch trigger ensured (trigger definition short-circuit)")
	} else {
		riTriggerSQL = `
		DROP TRIGGER IF EXISTS route_incidents_touch ON route_incidents;
		` + riTriggerDDL + `;
`
	}
	_, err = d.pool.Exec(ctx, riTriggerSQL+`
		CREATE TABLE IF NOT EXISTS route_incident_events (
			id                  BIGSERIAL PRIMARY KEY,
			incident_id         UUID NOT NULL REFERENCES route_incidents(id) ON DELETE CASCADE,
			event_type          TEXT NOT NULL
				CHECK (event_type IN (
					'opened', 'failure_observed', 'recovery_progress',
					'recovered', 'diagnostic_run', 'operator_action'
				)),
			request_id          TEXT,
			terminal_status     TEXT,
			failure_kind        TEXT,
			failure_stage       TEXT,
			failure_streak      INT,
			recovery_streak     INT,
			evidence            JSONB NOT NULL DEFAULT '{}'::jsonb,
			actor               TEXT,
			created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		CREATE UNIQUE INDEX IF NOT EXISTS uq_route_incident_events_idem
			ON route_incident_events (incident_id, request_id, terminal_status)
			WHERE request_id IS NOT NULL;
		CREATE INDEX IF NOT EXISTS idx_route_incident_events_incident_created
			ON route_incident_events (incident_id, created_at DESC);
		-- idx_route_incident_events_type_created 已于 2026-10-24 随迁移 908（原号 903/905，两轮让号：903→并行会话 sessions_updated_at；905/906/907→并行会话 turns/routing 族）
		-- 退役（零消费方：无 event_type 谓词查询、871 已取代其留存用途、
		-- 无约束背书）。此处刻意不再创建，否则 ensure 链会复活刚删的索引。
	`)
	if err != nil {
		return err
	}
	slog.Info("route_incident schema ensured (route_incidents + route_incident_events)")
	return nil
}

// ensureRouteIncidentPendingState mirrors
// sql/migrations/startup/715_route_incidents_pending_state.sql. 2026-09-16
// (bba08b922 事件修复的另一半)：DecideState 新增 StatePending 后，
// route_incidents 的 CHECK 约束与部分唯一索引必须先放行 'pending'，
// 否则 streak<threshold 的首条写入即 23514（observer 重试耗尽后打点放弃，
// 事件追踪整体静默失效）；全新安装路径由 ensureRouteIncidentSchema 建出
// 旧约束，也依赖本函数就地升级。
//
// 幂等：DROP CONSTRAINT/INDEX IF EXISTS + 重建，末尾按 701/704 定式补记
// schema_migrations 账本 stamp。
//
// 2026-10-21（252 PG 日志审计）订正原注释里「AccessExclusive 锁窗口毫秒级」：
// DROP CONSTRAINT / DROP INDEX 取的是 ACCESS EXCLUSIVE，而 route_incidents 是
// 热路径 `SELECT … FOR UPDATE` 的目标。10-20 13:24:17→13:24:50 实测 154 启动链
// 持该锁期间 21 条 FOR UPDATE 排队各 >1 s（整段 33 s）—— 「毫秒级」只在
// 空载时成立。715 形态已在位 ⇒ 整段跳过；探测失败 ⇒ 走原 DDL 路径（fail-open）。

func (d *DB) ensureRouteIncidentPendingState(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	if d.routeIncidentPendingStateInPlace(ctx) {
		return nil
	}
	_, err := d.pool.Exec(ctx, routeIncidentPendingStateDDL)
	if err != nil {
		return err
	}
	slog.Info("route_incident pending state ensured (migration 715)")
	return nil
}

// routeIncidentPendingStateDDL 是 715 启动镜像的 DDL 本体（提成常量供真库门
// 逐字执行做负控；sql/migrations/startup/migration_715_test.go 的子串判据
// 仍落在本函数与常量之间的同一文本窗口里）。
const routeIncidentPendingStateDDL = `
		ALTER TABLE route_incidents
		    DROP CONSTRAINT IF EXISTS route_incidents_state_check;

		ALTER TABLE route_incidents
		    ADD CONSTRAINT route_incidents_state_check
		    CHECK (state IN ('pending', 'active', 'recovering', 'recovered'));

		DROP INDEX IF EXISTS uq_route_incidents_active_route;

		CREATE UNIQUE INDEX uq_route_incidents_active_route
		    ON route_incidents (
		        tenant_id, endpoint_protocol, model, COALESCE(provider_id, 0), COALESCE(credential_id, 0)
		    )
		    WHERE state IN ('pending', 'active', 'recovering');

		INSERT INTO public.schema_migrations (version, description)
		VALUES ('715', 'route_incidents pending state (threshold-gated incident visibility)')
		ON CONFLICT (version) DO NOTHING;
	`

// routeIncidentPendingStateInPlace 探测 715 的目标形态是否已经在库里：
// CHECK 约束 route_incidents_state_check 放行 'pending'，且部分唯一索引
// uq_route_incidents_active_route 有效、唯一、谓词含 'pending'。
// 任何探测出错一律返回 false（走原 DDL 路径），与 columnsAllPresent 同义。
// 表不存在时同样返回 false：ensureRouteIncidentSchema 先于本函数建表，
// 到这里表不在 = 异常形态，交给原 DDL 报错而不是静默跳过。

func (d *DB) ensureRouteIncidentPhase2Schema(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}

	// 2026-07-14 fix: routing_audit_log may already exist from an older
	// schema (8 columns, no idempotency_key). CREATE TABLE IF NOT EXISTS
	// silently skips, but then the index creation on created_at fails.
	// Use ALTER TABLE ADD COLUMN IF NOT EXISTS to backfill missing columns
	// idempotently, then create indexes that reference those columns.
	_, err := d.pool.Exec(ctx, `
		-- Backfill routing_audit_log columns if the table pre-dates Phase 2.
		ALTER TABLE routing_audit_log
		    ADD COLUMN IF NOT EXISTS incident_id UUID,
		    ADD COLUMN IF NOT EXISTS tenant_id TEXT,
		    ADD COLUMN IF NOT EXISTS confirmation_token_hash TEXT,
		    ADD COLUMN IF NOT EXISTS idempotency_key TEXT,
		    ADD COLUMN IF NOT EXISTS request_payload JSONB NOT NULL DEFAULT '{}'::jsonb,
		    ADD COLUMN IF NOT EXISTS pre_snapshot JSONB NOT NULL DEFAULT '{}'::jsonb,
		    ADD COLUMN IF NOT EXISTS post_snapshot JSONB NOT NULL DEFAULT '{}'::jsonb,
		    ADD COLUMN IF NOT EXISTS response_payload JSONB NOT NULL DEFAULT '{}'::jsonb,
		    ADD COLUMN IF NOT EXISTS outcome TEXT,
		    ADD COLUMN IF NOT EXISTS failure_reason TEXT,
		    ADD COLUMN IF NOT EXISTS diagnostic_run_id UUID,
		    ADD COLUMN IF NOT EXISTS actor_ip_hash TEXT,
		    ADD COLUMN IF NOT EXISTS created_at TIMESTAMPTZ NOT NULL DEFAULT now();

		-- Backfill tenant_id for legacy rows
		UPDATE routing_audit_log SET tenant_id = 'default' WHERE tenant_id IS NULL;

		-- Idempotency unique index (only if column has values)
		CREATE UNIQUE INDEX IF NOT EXISTS uq_routing_audit_log_idem
			ON routing_audit_log (idempotency_key);

		CREATE INDEX IF NOT EXISTS idx_routing_audit_log_incident_created
			ON routing_audit_log (incident_id, created_at DESC)
			WHERE incident_id IS NOT NULL;
		CREATE INDEX IF NOT EXISTS idx_routing_audit_log_tenant_created
			ON routing_audit_log (tenant_id, created_at DESC);
		CREATE INDEX IF NOT EXISTS idx_routing_audit_log_actor_created
			ON routing_audit_log (actor, created_at DESC);

		-- diagnostic_runs: ensure table + columns
		CREATE TABLE IF NOT EXISTS diagnostic_runs (
			id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			incident_id     UUID NOT NULL REFERENCES route_incidents(id) ON DELETE CASCADE,
			tenant_id       TEXT NOT NULL,
			kind            TEXT NOT NULL,
			state           TEXT NOT NULL DEFAULT 'pending',
			route_key       JSONB NOT NULL,
			parameters      JSONB NOT NULL DEFAULT '{}'::jsonb,
			started_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
			finished_at     TIMESTAMPTZ,
			result          JSONB NOT NULL DEFAULT '{}'::jsonb,
			audit_log_id    BIGINT REFERENCES routing_audit_log(id) ON DELETE SET NULL,
			created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		-- Backfill columns for pre-existing diagnostic_runs
		ALTER TABLE diagnostic_runs
		    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		    ADD COLUMN IF NOT EXISTS created_at TIMESTAMPTZ NOT NULL DEFAULT now();

		CREATE INDEX IF NOT EXISTS idx_diagnostic_runs_incident
			ON diagnostic_runs (incident_id, created_at DESC);
		CREATE INDEX IF NOT EXISTS idx_diagnostic_runs_tenant
			ON diagnostic_runs (tenant_id, created_at DESC);
		CREATE INDEX IF NOT EXISTS idx_diagnostic_runs_state
			ON diagnostic_runs (state, started_at DESC);
		CREATE INDEX IF NOT EXISTS idx_diagnostic_runs_kind_state
			ON diagnostic_runs (kind, state, started_at DESC);
	`)
	if err != nil {
		return err
	}
	slog.Info("route_incident phase-2 schema ensured (routing_audit_log + diagnostic_runs)")
	return nil
}

// ensureDistributionSchema mirrors sql/migrations/startup/400_distribution.sql

func (d *DB) ensureAutoRouteSelectionsHotSchema(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	var parentExists bool
	if err := d.pool.QueryRow(ctx,
		`SELECT to_regclass('public.auto_route_selections') IS NOT NULL`,
	).Scan(&parentExists); err != nil {
		return fmt.Errorf("probe auto_route_selections existence: %w", err)
	}
	if !parentExists {
		slog.Warn("auto_route_selections parent table missing; skipping auto_route_selections_hot ensure " +
			"(run sql/migrations/startup/656_auto_route_selections_hot.sql to install)")
		return nil
	}
	// D1 残余（2026-09-23 审计轮）：ensure 体含 CREATE TABLE IF NOT EXISTS /
	// 8 条 ALTER SET DEFAULT / 约束 DO 块 / DROP VIEW+CREATE VIEW——表与视图
	// 已就位时这些仍要取锁（DROP VIEW 要视图的 ACCESS EXCLUSIVE，CREATE 表
	// 要既有表的检查锁），auto_route_selections_hot 是每请求 INSERT 的热表，
	// 晨间负载下锁等待超 30s 被 rolconfig 击杀（154 seq 2197 boot 两次尝试
	// 在此 57014，PG 日志逐字实锤）。全量清单守卫：44 列 + 4 索引 + 3 约束
	// + 视图全部在位 = 零 DDL。清单与 autoRouteSelectionsHotEnsureSQL 同步。
	const arsGuardSQL = `
		SELECT
		  (SELECT count(*) FROM unnest(ARRAY[
		     'id','request_id','session_id','task_id','tenant_id','ts','task_type',
		     'profile','classifier','confidence','canonical_id','chosen_model',
		     'candidate_rank','composite_score','affinity_score','affinity_applied',
		     'explore','fallback_used','success','latency_ms','cost_usd','reward',
		     'reward_source','settled_at','partition_date','experiment_id','treatment',
		     'assignment_version','assignment_key_hash','detected_language',
		     'prompt_length_bucket','context_length_bucket','turn_count_bucket',
		     'has_code_indicator','has_math_indicator','has_table_indicator',
		     'has_multimedia_indicator','intent_category','domain_hint',
		     'complexity_bucket','latency_sensitive','cost_sensitive',
		     'feature_version','content_hash'
		   ]) AS want(name)
		   WHERE to_regclass('public.auto_route_selections_hot') IS NULL
		      OR NOT EXISTS (SELECT 1 FROM information_schema.columns
		        WHERE table_schema='public' AND table_name='auto_route_selections_hot'
		          AND column_name = want.name))
		+
		  (SELECT count(*) FROM unnest(ARRAY[
		     'uq_ars_hot_request','idx_ars_hot_task_profile_ts',
		     'idx_ars_hot_session','idx_ars_hot_unsettled'
		   ]) AS want(name)
		   WHERE NOT EXISTS (SELECT 1 FROM pg_indexes
		     WHERE schemaname='public' AND indexname = want.name))
		+
		  (SELECT count(*) FROM unnest(ARRAY[
		     'ars_hot_profile_check','ars_hot_reward_range','ars_hot_reward_source_check'
		   ]) AS want(name)
		   WHERE NOT EXISTS (SELECT 1 FROM pg_constraint
		     WHERE conrelid = 'public.auto_route_selections_hot'::regclass
		       AND conname = want.name))
		+
		  (SELECT count(*) FROM (SELECT 1) AS one
		   WHERE NOT EXISTS (SELECT 1 FROM pg_views
		     WHERE schemaname='public' AND viewname='auto_route_selections_all'))
		`
	var arsMissing int
	if err := d.pool.QueryRow(ctx, arsGuardSQL).Scan(&arsMissing); err == nil && arsMissing == 0 {
		slog.Info("auto_route_selections_hot schema ensured (catalog short-circuit: table, indexes, constraints and view present, zero DDL)")
		return nil
	} else if err != nil {
		slog.Warn("auto_route_selections_hot ensure catalog probe failed; falling back to full ensure", "error", err)
	}
	if _, err := d.pool.Exec(ctx, autoRouteSelectionsHotEnsureSQL); err != nil {
		return fmt.Errorf("ensure auto_route_selections_hot schema: %w", err)
	}
	return nil
}

