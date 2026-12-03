package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// session_migrations.go - Session 会话相关的 schema 迁移方法

func (d *DB) ensureSessionSummariesArchivalSchema(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}

	// 1) Columns. Nullable ADD COLUMN is metadata-only, but it still needs a
	// momentary ACCESS EXCLUSIVE lock; cap the lock-queue wait at 2s per
	// attempt so a busy writer cannot stack every request behind the DDL wait.
	//
	// 2026-10-16 252 SQL 日志审计轮：稳态库上两列早已就位，ADD COLUMN IF NOT
	// EXISTS 仍是需要 ACCESS EXCLUSIVE 的目录操作——部署窗口里排在一个长读/写
	// 后面 2s lock_timeout 三连失败（10-13→10-16 实测每个 deploy 窗口 40-70 条
	// 55P03，252 ctr.log），且排队中的 AEL 会按锁队列公平性卡住其后全部 DML。
	// 先查 information_schema，两列齐就整段跳过；缺列或预检失败回落原重试路径。
	// 后续 backfill/索引两段在稳态本就是无锁 no-op，照常执行。
	var present int
	skipColumnsDDL := false
	if err := d.pool.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		 WHERE table_schema = 'public' AND table_name = 'session_summaries'
		   AND column_name IN ('last_accessed_at', 'archived_at')
	`).Scan(&present); err == nil && present == 2 {
		skipColumnsDDL = true
	}
	if !skipColumnsDDL {
		var colErr error
		for attempt := 1; attempt <= 3; attempt++ {
			if attempt > 1 {
				select {
				case <-time.After(2 * time.Second):
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			_, colErr = d.pool.Exec(ctx, `
				SET LOCAL lock_timeout = '2s';
				ALTER TABLE public.session_summaries ADD COLUMN IF NOT EXISTS last_accessed_at TIMESTAMPTZ;
				ALTER TABLE public.session_summaries ADD COLUMN IF NOT EXISTS archived_at TIMESTAMPTZ;
			`)
			if colErr == nil {
				break
			}
			var pgErr *pgconn.PgError
			if errors.As(colErr, &pgErr) && pgErr.Code == "55P03" {
				continue
			}
			return fmt.Errorf("ensure session_summaries archival columns: %w", colErr)
		}
		if colErr != nil {
			return fmt.Errorf("ensure session_summaries archival columns: %w", colErr)
		}
	}

	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	// 2) Backfill, chunked by the session_key watermark. Rows predating the
	// column read as "last touched at last request". Converges across boots:
	// the summary writer leaves new rows NULL and the archival predicates
	// treat NULL as "not accessed recently". chunk_max is computed by the
	// database (window function) so the watermark advances in DB collation
	// order — a Go-side byte-wise max could skip keys under a punctuation-
	// aware collation.
	backfillDeadline := time.Now().Add(sessionSummariesBackfillSlice)
	watermark := ""
	backfilled := 0
	// 2026-09-22 252 SQL 日志审计轮：backfill 段先收紧 statement_timeout。
	// 252 生产 llm_gateway 角色级 rolconfig=30s：chunk 在锁竞争下烧满 30s 才被
	// 57014 击杀，每次 boot（ApplyMigrations ×2 attempts）各烧 30s，烧穿
	// LLM_GATEWAY_DB_BOOT_RETRY_SECONDS 预算 → "postgres disabled" DB-less →
	// 蓝绿部署 readyz 永不过（245 部署 blocker 实锤，600s 探针两轮不复收敛）。
	// chunk 的设计语义本就是"竞争即快失败、下个 boot 续跑"——5s 快失败把
	// miss 代价从 30s 降到 5s，静默 boot 上 chunk 照常完成推进水位。
	if _, err := conn.Exec(ctx, `SET statement_timeout = '5s'`); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().After(backfillDeadline) {
			slog.Warn("session_summaries last_accessed_at backfill slice exhausted; resumes next boot",
				"rows_backfilled", backfilled, "watermark", watermark)
			break
		}
		rows, err := conn.Query(ctx, `
			UPDATE public.session_summaries ss
			SET last_accessed_at = ss.last_request_at
			WHERE ss.session_key IN (
				SELECT session_key
				FROM public.session_summaries
				WHERE session_key > $1
				  AND last_accessed_at IS NULL
				  AND last_request_at IS NOT NULL
				ORDER BY session_key
				LIMIT $2
			)
			RETURNING ss.session_key
		`, watermark, sessionSummariesBackfillBatch)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && (pgErr.Code == "55P03" || pgErr.Code == "57014") {
				slog.Warn("session_summaries backfill chunk contended; resumes next boot",
					"pgcode", pgErr.Code, "rows_backfilled", backfilled, "watermark", watermark)
				break
			}
			return fmt.Errorf("session_summaries archival backfill chunk: %w", err)
		}
		watermarks, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			// 2026-10-30 24h 审计第 8 轮：行流中途被 statement_timeout 杀
			// （Query() 成功但 57014 在迭代期才冒出）⇒ 与上面 Query 分支同语义：
			// 「竞争即快失败、下个 boot 续跑」。此前只有 Query 分支拦 57014，
			// CollectRows 分支直接 fatal ⇒ 245 boot 10min 预算烧穿 ⇒
			// "postgres disabled" ⇒ 蓝绿候选 8781 拒启（部署 blocker 实锤：
			// journal 30 次 retry 全 57014）。两条错误出口同拦。
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && (pgErr.Code == "55P03" || pgErr.Code == "57014") {
				slog.Warn("session_summaries backfill chunk contended mid-rows; resumes next boot",
					"pgcode", pgErr.Code, "rows_backfilled", backfilled, "watermark", watermark)
				break
			}
			return fmt.Errorf("session_summaries archival backfill chunk: %w", err)
		}
		if len(watermarks) == 0 {
			break
		}
		// 2026-10-30 24h 审计第 7 轮：子查询按 session_key 有序 LIMIT ⇒ 返回的
		// 最大值即新水位。不再用 max(session_key) OVER () 窗口列——
		// 252 生产实测（909k 行表，395k 待回填）：窗口聚合迫使 planner 从
		// pkey 顺序扫全 NULL 集（Buffer 16 万/12s > 5s statement_timeout）⇒
		// chunk 永远烧穿 ⇒ boot 预算耗尽 ⇒ "postgres disabled" ⇒ 245 蓝绿
		// 候选槽数活 600s 超时（部署 blocker 实锤）。keyset 分页 LIMIT 的
		// 子查询在扫满 500 行即停，与回填批大小同阶。
		watermark = watermarks[len(watermarks)-1]
		backfilled += len(watermarks)
	}

	// 3) Archival indexes, built CONCURRENTLY so hot-path DML never blocks.
	// The pinned conn raises statement_timeout for the build (shared PG
	// default is 30s) and restores it before release. The backfill phase
	// above deliberately ran at 5s fast-fail; see the comment there.
	if _, err := conn.Exec(ctx, `SET statement_timeout = '10min'`); err != nil {
		return err
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SET statement_timeout = DEFAULT`)
	}()

	for _, idx := range []struct{ name, ddl string }{
		{
			name: "idx_session_summaries_archival",
			ddl: `CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_session_summaries_archival
				ON public.session_summaries (archived_at, last_accessed_at, last_request_at)
				WHERE archived_at IS NULL`,
		},
		{
			name: "idx_session_summaries_archived",
			ddl: `CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_session_summaries_archived
				ON public.session_summaries (archived_at, last_request_at)
				WHERE archived_at IS NOT NULL`,
		},
	} {
		var valid bool
		err := conn.QueryRow(ctx, `
			SELECT i.indisvalid
			FROM pg_index i
			JOIN pg_class c ON c.oid = i.indexrelid
			JOIN pg_class t ON t.oid = i.indrelid
			WHERE c.relname = $1 AND t.relname = 'session_summaries'
			  AND t.relnamespace = 'public'::regnamespace
		`, idx.name).Scan(&valid)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// index absent: build it below
		case err != nil:
			return fmt.Errorf("inspect %s: %w", idx.name, err)
		case valid:
			continue
		default:
			// A cancelled CONCURRENTLY build leaves an INVALID index behind;
			// IF NOT EXISTS would skip the rebuild forever. DROP INDEX
			// CONCURRENTLY cannot run inside a transaction block — both
			// statements run standalone on this pinned conn.
			slog.Warn("dropping INVALID index left by an interrupted build", "index", idx.name)
			if _, err := conn.Exec(ctx, `DROP INDEX CONCURRENTLY IF EXISTS public.`+idx.name); err != nil {
				return fmt.Errorf("drop invalid %s: %w", idx.name, err)
			}
		}
		if _, err := conn.Exec(ctx, idx.ddl); err != nil {
			return fmt.Errorf("create %s: %w", idx.name, err)
		}
	}

	if _, err := d.pool.Exec(ctx, `
		INSERT INTO public.schema_migrations (version, description)
		VALUES ('471', 'session_summaries_archival'),
		       ('690', 'session_summaries archived ttl index')
		ON CONFLICT (version) DO NOTHING;
	`); err != nil {
		return fmt.Errorf("ensure session_summaries archival schema: %w", err)
	}
	slog.Info("session_summaries archival schema ensured", "backfilled_rows", backfilled)
	return nil
}

// ensureSqlAuditPartialIndexes mirrors sql/migrations/startup/
// 744_sql_audit_partial_indexes.sql（2026-09-24 252 SQL 日志审计第六轮）。
//
// 两个 30s 击杀循环的索引补课（证据：pg-252-pg17 45min 快照 + 真库
// EXPLAIN ANALYZE，docs/audit/2026-09-24-252-sql-log-audit.md）：
//   - session_aggregate_outbox done 行 TTL 清理（reaper trimDoneRows）对
//     645MB 真库全表扫，45min ×255 次 med 4.2s、3 次击杀——(completed_at)
//     WHERE status='done' 部分索引把子查询变成 completed_at 边界扫；
//   - session_turns digest 回填空扫（digest IS NULL 无索引，视图实际
//     hot + 全分区父表），backlog=0 仍要扫 68 万行证明空、45min ×6 击杀
//     —— (ts, id) WHERE digest IS NULL 部分索引让空证明 O(1)。
//
// 分区父表走 727/728/729 同款三段式（PG17 分区父表不支持 CONCURRENTLY，
// 42809）：逐分区 CONCURRENTLY → ONLY 壳 → ATTACH；未来月分区经
// PARTITION OF 自动继承。CONCURRENTLY 无法在事务内执行，pinned 连接 +
// 会话级 10min 预算（471/690 同款）；中断残留的 INVALID 索引先 DROP
// 再建，否则 IF NOT EXISTS 永远跳过。

// attachDigestNullChildrenSQL attaches each partition's digest-null index
// only when that partition table has no child of the parent index yet.
// Checking only the canonical name misses an already-attached alias and
// then ATTACH fails the whole boot.
const attachDigestNullChildrenSQL = `
DO $$
DECLARE part text;
BEGIN
  FOR part IN
    SELECT c.relname
    FROM pg_inherits i
    JOIN pg_class c ON c.oid = i.inhrelid
    WHERE i.inhparent = 'public.session_turns'::regclass
  LOOP
    IF to_regclass(format('public.%I', part || '_digest_null_idx')) IS NOT NULL
       AND NOT EXISTS (
         SELECT 1
         FROM pg_inherits ci
         JOIN pg_class idx ON idx.oid = ci.inhrelid
         JOIN pg_index ii ON ii.indexrelid = idx.oid
         JOIN pg_class tbl ON tbl.oid = ii.indrelid
         WHERE ci.inhparent = 'public.idx_session_turns_digest_null'::regclass
           AND tbl.relname = part
       ) THEN
      EXECUTE format('ALTER INDEX public.idx_session_turns_digest_null ATTACH PARTITION public.%I',
                     part || '_digest_null_idx');
    END IF;
  END LOOP;
END $$;
`

// ensureSessionUserTags mirrors sql/migrations/startup/467_sessions_title_user_tags.sql.
//
// 2026-10-20 复核轮：public.sessions.user_tags 是会话元数据的一半（客户端
// X-Gw-Tags 头），会话快照端点 /api/admin/sessions/{id}/snapshot 直接读它。
// 该列**不在正典基线里**（sql/schema/01-schema.sql 与
// sql/objects/tables/sessions.sql 都没有）⇒ 只有走 installer 的新装库才有
// （installer 的 StartupFiles 登记表含 467）；任何由 deploy 路线演进来的库
// 都缺这一列 ⇒ 快照查询恒 42703 ⇒ 端点 500（实测本机）。
// ⇒ 补进 ensure 链：每个环境在每次启动都自愈，不依赖「谁建的库」。
//
// 锁语义：`ALTER TABLE … ADD COLUMN IF NOT EXISTS` 即便列早已存在也要先取
// ACCESS EXCLUSIVE（与并发读的 ACCESS SHARE 冲突，§10.97 同族）⇒ 列已在位
// 时整段跳过 DDL（columnsAllPresent 在表不存在时返回 true ⇒ 不建表、不报错）。

func (d *DB) ensureSessionUserTags(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	if d.columnsAllPresent(ctx, "sessions", []string{"user_tags"}) {
		return nil
	}
	var colErr error
	for attempt := 1; attempt <= 3; attempt++ {
		if attempt > 1 {
			select {
			case <-time.After(2 * time.Second):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		_, colErr = d.pool.Exec(ctx, `
			SET LOCAL lock_timeout = '2s';
			ALTER TABLE public.sessions
			    ADD COLUMN IF NOT EXISTS user_tags text[];
			COMMENT ON COLUMN public.sessions.user_tags IS
			    'User-supplied tags (X-Gw-Tags header). M3: distinct from session_tags (auto).';
		`)
		if colErr == nil {
			slog.Info("sessions.user_tags ensured (migration 467)")
			return nil
		}
		slog.Warn("sessions.user_tags ensure failed; retrying",
			"attempt", attempt, "max", 3, "error", colErr)
	}
	return colErr
}

// ensureSessionDimSessionKeyIndex —— 会话级统计的「会话宇宙」读 session_dim
// 的连接键索引（2026-11-23 统计口径轮 D5 根修）。
//
// # 为什么需要（211 生产实测，不是推演）
//
// 会话统计面板的聚合腿把会话宇宙 JOIN 直接挂在 session_dim.session_key 上
// （domains/analytics.SessionUniverseJoin：sd.session_key = ss.session_key
// AND sd.tenant_id = ss.tenant_id）。session_dim 此前**只有 tenant_id 前缀
// 索引**（idx_session_dim_tenant 等），session_key 上没有索引 ⇒ PG 只能
// 「用 tenant_id 索引取回该租户的全部行、再按 session_key 过滤」。
// 211 生产库 EXPLAIN ANALYZE（1 天窗口的真实聚合查询，原文）：
//
//	-> Index Scan using idx_session_dim_tenant on session_dim sd
//	     Index Cond: (tenant_id = …)   Filter: (session_key = …)
//	     Rows Removed by Filter: 262531     ← 每个循环丢 26 万行
//	     loops=2236                         ← build 侧有几行就循环几次
//	  Buffers: shared hit=407,833,935 read=7,566,565
//	  Execution Time: 121788.473 ms          ← 2 分钟
//
// ⇒ **窗口越小越慢**：窗口大时 build 侧行数多，PG 改走 hash join（几秒）；
// 窗口小（=「今天」档）时 build 侧只有几百行，PG 反选嵌套循环 ⇒ 每个 build 行
// 都重扫 26 万行 ⇒ 平方级放大。实测 /api/admin/dashboard/session-overview
// ?days=1 **稳定 30 秒超时**（服务端 details: "timeout: context deadline
// exceeded"）⇒ 该档位的数字在页面上根本出不来（不是 0，是失败）。
//
// # 修法与实测
//
// 把连接键换成等价的 pkey 列 gw_session_id（实测 session_dim 262,536 行
// **零行** gw_session_id <> session_key）后，同一条查询：
//
//	Index Scan using session_dim_pkey on session_dim sd (actual rows=1 loops=2237)
//	Execution Time: 194.910 ms       ← 121,788 ms → 194.9 ms（625 倍）
//
// 但那条改写依赖「gw_session_id ≡ session_key」这个**未被 schema 约束**的
// 不变式 ⇒ 不拿它当修法。**正解是补上 session_key 的索引**：计划变成
// 「Index Cond: (tenant_id=… AND session_key=…) ⇒ 命中 1 行」，而 JOIN 键、
// 谓词、任何数字口径**逐字不变**（不改查询，只补索引）。
//
// # 为什么走 ensure 而不是新开迁移号
//
// · CREATE INDEX CONCURRENTLY 不能在事务里执行 ⇒ installer 的
//
//	psql --single-transaction 承载不了 ⇒ ensure 链才是存量库的收敛通道
//	（与 ensureUsageFactsOccurredAtIndex / ensureSqlAuditPartialIndexes 同款）。
//
// · 三位迁移号（NNN_*.sql）是仓内规范，999 已是当前最大编号 ⇒ 本轮不新开号。
//
// # 失败语义（刻意非致命）
//
// 建索引只是让一个统计档位不超时；失败 ⇒ 记 Error 日志并继续启动。把它做成
// 致命错误 ⇒ 一个 dashboard 统计档位用得上的索引就能把整个网关拉下线，代价与
// 收益完全不成比例（与 ensureURSMNodeSnapshotMinDailyPartition 的容错取向同款）。

func (d *DB) ensureSessionDimSessionKeyIndex(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SET statement_timeout = '10min'`); err != nil {
		return err
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SET statement_timeout = DEFAULT`)
	}()

	const indexName = "idx_session_dim_session_key"
	var valid bool
	err = conn.QueryRow(ctx, `
		SELECT i.indisvalid
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_class t ON t.oid = i.indrelid
		WHERE c.relname = $1 AND t.relname = 'session_dim'
		  AND t.relnamespace = 'public'::regnamespace
	`, indexName).Scan(&valid)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// 索引不存在：下方建。
	case err != nil:
		return fmt.Errorf("inspect %s: %w", indexName, err)
	case valid:
		return nil
	default:
		// 被中断的 CONCURRENTLY 构建会留下 INVALID 索引 ⇒ IF NOT EXISTS 会
		// 永远跳过它 ⇒ 先 DROP 再建（与 744/749 同款）。
		slog.Warn("dropping INVALID index left by an interrupted build", "index", indexName)
		if _, err := conn.Exec(ctx, `DROP INDEX CONCURRENTLY IF EXISTS public.`+indexName); err != nil {
			return fmt.Errorf("drop invalid %s: %w", indexName, err)
		}
	}
	if _, err := conn.Exec(ctx, `CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_session_dim_session_key
		ON public.session_dim (tenant_id, session_key)`); err != nil {
		return fmt.Errorf("create %s: %w", indexName, err)
	}
	slog.Info("session_dim session_key index ensured (session-universe join for session-level stats)")
	return nil
}


func (d *DB) ensureSessionMirrorOutboxSourceClaim(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	var def string
	if err := d.pool.QueryRow(ctx, `
		SELECT pg_get_constraintdef(oid)
		  FROM pg_constraint
		 WHERE conrelid = 'public.session_mirror_outbox'::regclass
		   AND conname = 'session_mirror_outbox_source_check'
	`).Scan(&def); err == nil && strings.Contains(def, "'claim'") {
		return nil
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("inspect session_mirror_outbox source check: %w", err)
	}
	if _, err := d.pool.Exec(ctx, `
		ALTER TABLE public.session_mirror_outbox
		    DROP CONSTRAINT IF EXISTS session_mirror_outbox_source_check;
		ALTER TABLE public.session_mirror_outbox
		    ADD CONSTRAINT session_mirror_outbox_source_check
		    CHECK (source IN ('hook', 'backfill', 'claim'));
	`); err != nil {
		return fmt.Errorf("apply 746 source check: %w", err)
	}
	if _, err := d.pool.Exec(ctx, `
		INSERT INTO public.schema_migrations (version, description)
		VALUES ('747', 'session_mirror_outbox source claim compensation (D12; renumbered from 746 after collision)')
		ON CONFLICT (version) DO NOTHING;
	`); err != nil {
		return fmt.Errorf("stamp 747: %w", err)
	}
	slog.Info("session_mirror_outbox source claim ensured (746)")
	return nil
}

// ensureUsageFactsOccurredAtIndex mirrors sql/migrations/startup/
// 749_usage_facts_occurred_at_index.sql（2026-09-26 R67 24h 审计轮）。
// usage_facts 每日 rollup 五查询 + stats 对账全是纯 occurred_at 范围条件，
// 而 537 的 4 个二级索引全部非 occurred_at 前导——无索引可用即全表顺序
// 扫，线性退化至被共享 PG 30s statement_timeout 成批击杀（rollup 缺口 +
// 对账永久 failed）。分区父表不支持 CREATE INDEX CONCURRENTLY（PG17
// 42809），走 744 同款三段式：逐分区 CONCURRENTLY → ONLY 壳 → ATTACH；
// 未来接入按日分区后，新分区经 PARTITION OF 自动继承父索引。CONCURRENTLY
// 无法在事务内执行，pinned 连接 + 会话级 10min 预算（744 同款）；中断
// 残留的 INVALID 索引先 DROP 再建，否则 IF NOT EXISTS 永远跳过。本迁移
// 不经 installer（psql --single-transaction 无法承载 CONCURRENTLY），
// 本函数即存量库的收敛通道，先于 rollup/对账 worker 启动生效。

func (d *DB) ensureSessionBodiesPromoteDrain(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE OR REPLACE FUNCTION public.promote_session_bodies_hot_to_partition(
		    retention_window interval DEFAULT '8 hours',
		    batch_size integer DEFAULT 5000
		)
		RETURNS TABLE(moved_count bigint)
		LANGUAGE plpgsql
		AS $function$
		DECLARE
		    cutoff_ts timestamptz;
		    v_parent_shape TEXT;
		    v_hot_shape TEXT;
		    v_cols TEXT;
		BEGIN
		    IF retention_window IS NULL OR retention_window <= interval '0 seconds' THEN
		        RAISE EXCEPTION 'retention_window must be positive';
		    END IF;
		    IF batch_size IS NULL OR batch_size < 1 THEN
		        RAISE EXCEPTION 'batch_size must be >= 1';
		    END IF;

		    IF to_regclass('public.session_bodies_hot') IS NULL
		       OR to_regclass('public.session_bodies') IS NULL THEN
		        RAISE EXCEPTION 'session_bodies hot and parent tables must both exist';
		    END IF;

		    SELECT COALESCE(string_agg(attname || ':' || format_type(atttypid, atttypmod)
		                      || ':' || attnotnull, E'\n' ORDER BY attname), '')
		      INTO v_parent_shape
		      FROM pg_attribute
		     WHERE attrelid = 'public.session_bodies'::regclass
		       AND attnum > 0 AND NOT attisdropped;
		    SELECT COALESCE(string_agg(attname || ':' || format_type(atttypid, atttypmod)
		                      || ':' || attnotnull, E'\n' ORDER BY attname), '')
		      INTO v_hot_shape
		      FROM pg_attribute
		     WHERE attrelid = 'public.session_bodies_hot'::regclass
		       AND attnum > 0 AND NOT attisdropped;
		    IF v_parent_shape IS DISTINCT FROM v_hot_shape THEN
		        RAISE EXCEPTION 'session_bodies hot/parent column contract has drifted (column set mismatch)';
		    END IF;

		    SELECT string_agg(quote_ident(attname), ',' ORDER BY attnum)
		      INTO v_cols
		      FROM pg_attribute
		     WHERE attrelid = 'public.session_bodies_hot'::regclass
		       AND attnum > 0 AND NOT attisdropped;

		    cutoff_ts := now() - retention_window;

		    IF NOT pg_try_advisory_xact_lock(hashtext('public.promote_session_bodies_hot_to_partition')) THEN
		        RETURN QUERY SELECT 0::bigint;
		        RETURN;
		    END IF;

		    EXECUTE format(
		        'WITH to_move AS (
		            SELECT %1$s
		            FROM public.session_bodies_hot
		            WHERE ts < %3$L::timestamptz
		            ORDER BY ts
		            LIMIT %2$s
		            FOR UPDATE SKIP LOCKED
		        ),
		        inserted AS (
		            INSERT INTO public.session_bodies (%1$s)
		            SELECT %1$s FROM to_move
		            ON CONFLICT DO NOTHING
		            RETURNING id, partition_date
		        ),
		        reconciled AS (
		            UPDATE public.session_bodies s
		            SET request_delta = m.request_delta,
		                response_delta = m.response_delta,
		                outbound_body = m.outbound_body,
		                request_attachments = m.request_attachments,
		                response_attachments = m.response_attachments,
		                ts = m.ts
		            FROM to_move m
		            WHERE s.tenant_id = m.tenant_id
		              AND s.request_id = m.request_id
		              AND s.partition_date = m.partition_date
		              AND s.id <> m.id
		            RETURNING m.id AS hot_id
		        ),
		        deleted AS (
		            DELETE FROM public.session_bodies_hot h
		            WHERE EXISTS (SELECT 1 FROM inserted i
		                          WHERE i.id = h.id AND i.partition_date = h.partition_date)
		               OR EXISTS (SELECT 1 FROM reconciled r WHERE r.hot_id = h.id)
		            RETURNING 1
		        )
		        SELECT count(*) FROM deleted', v_cols, batch_size::text, cutoff_ts::text)
		    INTO moved_count;

		    RETURN QUERY SELECT moved_count;
		END;
		$function$;

		COMMENT ON FUNCTION public.promote_session_bodies_hot_to_partition(interval, integer) IS
		    'Atomically move old rows from session_bodies_hot to monthly partitions (708 contract checks + tenant/request-key conflict reconcile so hot window always drains). Rejects NULL or non-positive retention_window/batch_size (638 semantics kept).';
	`)
	if err != nil {
		return fmt.Errorf("ensure session_bodies promote function: %w", err)
	}
	slog.Info("session_bodies promote function repaired (conflict-drain semantics)")
	return nil
}

// routingAnalyticsMVSQL is the shared definition of the routing analytics
// materialized views (migration 632/649). It owns a narrow source view so
// analytics does not depend on the frozen request-log wrapper column contract.
// Kept as one statement batch because CREATE MATERIALIZED VIEW cannot be
// re-run with CREATE OR REPLACE; the IF NOT EXISTS guards make the batch idempotent.
//
// NULL-safety (2026-08-31 audit): is_auto_request is COALESCEd to FALSE in
// the view. Historical rows carry NULL; without normalization the view
// would split identical traffic into NULL and FALSE buckets (GROUP BY
// treats them as distinct), diverging from the base queries, which read
// NULL as FALSE everywhere (`is_auto_request IS NOT TRUE`).
//
// GROUP BY must use output ordinals (1..7), not the alias is_auto_request:
// PostgreSQL resolves a GROUP BY alias to an *input* column of the same
// name when one exists, so `GROUP BY is_auto_request` grouped the raw
// NULL/FALSE column while SELECT emitted COALESCE(..., FALSE) — 220
// duplicate ukey rows on prod (SQLSTATE 23505) and every canary boot
// burned LLM_GATEWAY_DB_BOOT_RETRY_SECONDS retrying EnsureSchema
// (2026-10-16 r1028 deploy blocker on 154).
//
// tenant_id is TEXT in this schema (not bigint — verified on prod 252 PG:
// _request_logs_hot.tenant_id → text). The unique indexes therefore use
// plain tenant_id columns with no COALESCE placeholder: PG rejects
// expression indexes for REFRESH MATERIALIZED VIEW CONCURRENTLY
// (SQLSTATE 55000, seen on prod 2026-09-01), and plain-column uniqueness
// is safe because GROUP BY collapses NULL keys into a single row.
//
// effective_provider_id bakes in the same COALESCE(provider_id,
// credential lookup) fallback that buildFlowL23Query (admin/analytics.go)
// applies, so the L2→L3 Sankey shows the same 'unknown' provider share on
// both the materialized and base paths.
//
// auto_profile is exposed because the admin auto-route profile distribution
// (admin/auto_route.go) reads COALESCE(auto_profile, 'unknown') directly from
// this source view. It must stay the LAST column in both UNION branches:
// CREATE OR REPLACE VIEW can only append columns, never reorder existing ones.
// RoutingAnalyticsSourceViewDDL 是 `routing_analytics_source` 视图体的**唯一真源**
// （R96 轮新增；迁移 910 的 SQL 文件是它的 DBA 面向镜像，门禁逐字比对两者；
// 迁移 907 已 applied 且文件内容冻结——910.down 逐字采用 907.up 的视图体作回退形态）。
//
// ★★ 910 的第二次换形（2026-10-27 252 生产只读实测，详见本轮审计档）：
//
//	907 形态的残留成本 = 父表腿 ~2.75 万次/刷新 的 LATERAL 逐行探针
//	（EXPLAIN ANALYZE：Limit/Append 节点 0.366ms x 27,486 loops ≈ 10.1s；
//	  探针单次成本随宿主负载漂 100x+ —— R96 轮实测 ~3us/次）⇒ REFRESH 墙钟
//	**乘法式**暴露在宿主负载上；整计划 ~147K buffers（父表腿 133,827）。
//	⇒ 父表腿改普通 LEFT JOIN + partition_date 日界下推（日界被 t.ts 窗口
//	  蕴含，错位行实测 0）⇒ details 侧执行期分区裁剪 + Hash Join 可选
//	⇒ 整计划 51,425~52,664 buffers（-64%，多轮稳定）。
//	⇒ hot 腿**保留 LATERAL LIMIT 1**：details_hot 的索引是非唯一 request 索引，
//	  唯一键证明只覆盖分区父表。
//	⇒ ★ 等价承诺范围 = **带 ts 窗的读**（窗口内父表腿 EXCEPT ALL 0/0）；
//	  全源等价不再成立——无窗全量读下 >8d 旧行的 details 三列为 NULL
//	  （设计内边界）。全仓 13 处消费方实测全部带 7d 窗或为 request_id
//	  存在性探针（LEFT JOIN 保行存在性）⇒ 今日零受影响消费方；
//	  边界由 TestRoutingAnalyticsSourceDayRangeBoundaryOnRealDB 钉住，
//	  未来新增无窗消费方时必须重审。
//
// ★★ 为什么要换形（R96 轮 252 生产实测，详见审计档
// `docs/audit/2026-10-27-R96-routing-analytics刷新链-LATERAL回定位.md`）：
//
//	旧体：SELECT 15 列 FROM request_logs_with_current_month
//	      ⇒ 该 canonical 视图是 `session_turns_hot ∪ session_turns`
//	        **LEFT JOIN session_turn_details(_hot)** 的 118 列投影
//	      ⇒ 规划器只能选 **Hash Join**，details 侧必须**顺序扫全部分区**
//	        （2026_09 326,497 + 2026_10 128,517 + 18 + 18 = 45 万行，
//	          Buffers shared hit=95,086 ≈ 743 MB）
//
//	新体：**直接从会话族两腿取 12 列**，details 的 3 列
//	      （client_model / provider_id / auto_profile）用
//	      **LEFT JOIN LATERAL (... LIMIT 1) 回定位**
//	      ⇒ 每次探测走 details 的唯一索引 (tenant_id, request_id, partition_date)
//	        ⇒ **只读窗口内真正需要的行**，不再顺序扫 45 万行。
//
// ★ 口径等价（252 生产实测）：
//
//	· 源层双向 EXCEPT ALL（1,110,635 行，同一语句⇒同一快照）：only_old=0 / only_new=0
//	· 聚合层（matview 输出口径）双向 EXCEPT ALL：c1_only_old=0 / c1_only_new=0
//	· 逐列类型对拍：15 列列名与类型逐列一致（CREATE OR REPLACE 的列契约）
//
// ★★ LIMIT 1 的等价性前提：details 的唯一键是 (tenant_id, request_id, partition_date)
//
//	且 partition_date 是分区键 ⇒ 同一分区同一键最多 1 行 ⇒ LEFT JOIN 与
//	LEFT JOIN LATERAL(... LIMIT 1) **产出同样的行集合**。
//	（门禁 `TestRoutingAnalyticsSourceGates_RealDB` 与
//	  `TestRoutingAnalyticsSourceViewMatchesCanonicalOnRealDB` 钉住这一点。）
//
// ★ 实测收益（252，3 轮交错 A/B，取中位）：
//
//	旧体 4,482.8 ms（最坏一轮冷缓存 20,378.6 ms）｜新体 2,270.8 ms
//	⇒ 中位 **2.0×**，冷缓存轮 **10.6×**；缓存读 177,829 → 250,701（探测量换来的）
//
// ★★ **不加任何索引**：实测里另建的覆盖索引
//
//	(tenant_id, request_id, partition_date) INCLUDE (client_model, provider_id, auto_profile)
//	**没有被规划器选中**（它比既有唯一索引更大 ⇒ 估算更贵 ⇒ 选了既有那条 + Heap Fetches）
//	⇒ ★ **覆盖索引白建** ⇒ 本轮**零 DDL**（只换视图体 ⇒ 迁移只做 CREATE OR REPLACE VIEW）。
//
// ★ 列契约（CREATE OR REPLACE 只能加列、不能改名列/次序/类型）：
//
//	列名/类型/次序与旧体**逐位一致**（15 列）。
//	⚠ auto_profile 必须仍居**末位**（admin/auto_route.go 直接读它）。
//	⚠ 注释里**不许出现反引号**：本段 SQL 在 Go raw string 里，反引号会提前终止字符串。
const RoutingAnalyticsSourceViewDDL = `
		-- Keep analytics isolated from the frozen request-log wrapper view. The
		-- narrow source has stable types across hot and parent partitions and
		-- explicitly exposes origin_stage for probe filtering.
		-- CREATE OR REPLACE (not DROP+CREATE): the routing matviews depend on
		-- this view, so a plain DROP fails with SQLSTATE 2BP01 whenever this
		-- batch runs on the index-repair path (views current, ukey missing).
		-- 2026-10-13 S3 波 2（停写切换）：源从 _request_logs_hot UNION ALL
		-- _request_logs 换成 canonical 视图 request_logs_with_current_month。
		-- 停写后新流量只落 session_turns(_hot)，裸 v1 双腿会让整套自动路由
		-- 分析（matrix/flow/funnel 端点与 7d 物化视图）随热窗排空静默归零。
		-- 2026-10-24 R96 轮：源再从 canonical 视图换成**会话族两腿 + LATERAL 回定位**
		-- （口径逐行等价见上；收益与不加索引的理由见上）。
		-- 2026-10-27 迁移 910：父表腿 LATERAL 改普通 LEFT JOIN + partition_date
		-- 日界下推（details 侧分区裁剪 + Hash Join 可选），消掉 ~2.75 万次/刷新
		-- 的逐行探针；hot 腿保留 LATERAL（details_hot 无唯一键证明）。
		-- 日界下推被 t.ts 窗口蕴含（252 实测错位行 = 0；8 天留跨日边界余量）。
		-- 15 列全部在 118 列契约内、列名/类型/次序与旧体逐位一致（CREATE
		-- OR REPLACE 的列契约；auto_profile 仍居末位）。会话臂的
		-- provider_id/auto_profile/client_model 依赖 734 details 特征层，
		-- 覆盖率随 details 行走（已登记）；work_type 会话侧近乎恒空，
		-- effective_work_type 维度对停写后流量退化为 unknown（既有口径）。
		-- ⚠️ 注释里**不许出现反引号**：本段 SQL 在 Go raw string 里，反引号会提前终止字符串。
		CREATE OR REPLACE VIEW routing_analytics_source AS
		SELECT
		  t.ts,
		  t.task_type::text AS task_type,
		  t.model::text AS outbound_model,
		  d.client_model::text AS client_model,
		  t.work_type::text AS work_type,
		  d.provider_id::bigint AS provider_id,
		  (CASE WHEN t.credential_id ~ '^[0-9]+$' THEN t.credential_id::bigint ELSE NULL::bigint END)::bigint AS credential_id,
		  t.is_auto_request::boolean AS is_auto_request,
		  t.tenant_id::text AS tenant_id,
		  t.request_id::text AS request_id,
		  t.success::boolean AS success,
		  t.latency_ms::numeric AS latency_ms,
		  t.cost_usd::numeric AS cost_usd,
		  t.origin_stage::text AS origin_stage,
		  d.auto_profile::text AS auto_profile
		FROM public.session_turns_hot t
		LEFT JOIN LATERAL (
		  SELECT dd.client_model, dd.provider_id, dd.auto_profile
		  FROM public.session_turn_details_hot dd
		  WHERE dd.tenant_id = t.tenant_id
		    AND dd.request_id = t.request_id
		    AND dd.partition_date = t.partition_date
		  LIMIT 1
		) d ON TRUE
		UNION ALL
		SELECT
		  t.ts,
		  t.task_type::text AS task_type,
		  t.model::text AS outbound_model,
		  dd.client_model::text AS client_model,
		  t.work_type::text AS work_type,
		  dd.provider_id::bigint AS provider_id,
		  (CASE WHEN t.credential_id ~ '^[0-9]+$' THEN t.credential_id::bigint ELSE NULL::bigint END)::bigint AS credential_id,
		  t.is_auto_request::boolean AS is_auto_request,
		  t.tenant_id::text AS tenant_id,
		  t.request_id::text AS request_id,
		  t.success::boolean AS success,
		  t.latency_ms::numeric AS latency_ms,
		  t.cost_usd::numeric AS cost_usd,
		  t.origin_stage::text AS origin_stage,
		  dd.auto_profile::text AS auto_profile
		FROM public.session_turns t
		LEFT JOIN public.session_turn_details dd
		  ON dd.tenant_id = t.tenant_id
		 AND dd.request_id = t.request_id
		 AND dd.partition_date = t.partition_date
		 AND dd.partition_date >= (now() - interval '8 days')::date;`

const routingAnalyticsMVSQL = `
` + RoutingAnalyticsSourceViewDDL + `

		CREATE MATERIALIZED VIEW IF NOT EXISTS routing_analytics_7d AS
	SELECT
	  DATE_TRUNC('hour', ts) AS time_bucket,
	  COALESCE(NULLIF(task_type, ''), CASE WHEN is_auto_request THEN 'unknown' ELSE '__specified__' END) AS effective_task_type,
	  COALESCE(NULLIF(outbound_model, ''), client_model) AS effective_model,
	  COALESCE(NULLIF(work_type, ''), 'unknown') AS effective_work_type,
	  COALESCE(provider_id, (SELECT cr.provider_id FROM credentials cr WHERE cr.id = credential_id LIMIT 1)) AS effective_provider_id,
	  COALESCE(is_auto_request, FALSE) AS is_auto_request,
	  tenant_id,
	  COUNT(*) AS request_count,
	  COUNT(*) FILTER (WHERE success) AS success_count,
	  COUNT(*) FILTER (WHERE is_auto_request = TRUE) AS auto_request_count,
	  COUNT(*) FILTER (WHERE is_auto_request IS NOT TRUE) AS specified_request_count,
	  percentile_cont(0.5) WITHIN GROUP (ORDER BY latency_ms) AS p50_latency_ms,
	  percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms) AS p95_latency_ms,
	  percentile_cont(0.99) WITHIN GROUP (ORDER BY latency_ms) AS p99_latency_ms,
	  COALESCE(SUM(cost_usd), 0) AS total_cost_usd
	FROM routing_analytics_source
	WHERE ts >= NOW() - INTERVAL '7 days'
	  AND COALESCE(origin_stage, '') NOT IN ('self_check', 'node_probe', 'system_health', 'probe_direct', 'probe_v2', 'model_probe', 'passive_probe', 'manual')
	  AND COALESCE(task_type, '') <> 'probe_triggered'
	  AND COALESCE(request_id, '') NOT LIKE 'probe-%'
	  AND (
	    is_auto_request = TRUE
	    OR (is_auto_request IS NOT TRUE AND client_model IS NOT NULL AND client_model <> '')
	  )
	  AND COALESCE(NULLIF(outbound_model, ''), client_model) IS NOT NULL
	GROUP BY 1, 2, 3, 4, 5, 6, 7;

	-- Unique index for REFRESH ... CONCURRENTLY. PG rejects expression
	-- indexes for concurrent refresh (SQLSTATE 55000, verified on prod
	-- PG17), so this must be plain columns. NULL keys are safe: GROUP BY
	-- collapses NULLs into a single row per key, so the btree's
	-- "duplicate NULLs allowed" semantics never sees two rows with the
	-- same key. The old expression index (_pkey) is dropped and replaced
	-- by _ukey; the rename makes the swap idempotent under IF [NOT] EXISTS.
	DROP INDEX IF EXISTS routing_analytics_7d_pkey;
	CREATE UNIQUE INDEX IF NOT EXISTS routing_analytics_7d_ukey
	  ON routing_analytics_7d (
	    time_bucket,
	    effective_task_type,
	    effective_model,
	    effective_work_type,
	    effective_provider_id,
	    is_auto_request,
	    tenant_id
	  );

	CREATE INDEX IF NOT EXISTS routing_analytics_7d_task_model_idx
	  ON routing_analytics_7d (effective_task_type, effective_model);

	CREATE INDEX IF NOT EXISTS routing_analytics_7d_time_idx
	  ON routing_analytics_7d (time_bucket DESC);

	CREATE INDEX IF NOT EXISTS routing_analytics_7d_tenant_idx
	  ON routing_analytics_7d (tenant_id)
	  WHERE tenant_id IS NOT NULL;

	CREATE MATERIALIZED VIEW IF NOT EXISTS routing_audit_summary_7d AS
	SELECT
	  tenant_id,
	  COUNT(*) AS total_requests,
	  COUNT(*) FILTER (WHERE success) AS success_count,
	  COUNT(*) FILTER (WHERE is_auto_request = TRUE) AS auto_request_count,
	  COUNT(*) FILTER (WHERE is_auto_request IS NOT TRUE) AS specified_request_count
	FROM routing_analytics_source
	WHERE ts >= NOW() - INTERVAL '7 days'
	  AND COALESCE(origin_stage, '') NOT IN ('self_check', 'node_probe', 'system_health', 'probe_direct', 'probe_v2', 'model_probe', 'passive_probe', 'manual')
	  AND COALESCE(task_type, '') <> 'probe_triggered'
	  AND COALESCE(request_id, '') NOT LIKE 'probe-%'
	  AND (
	    is_auto_request = TRUE
	    OR (is_auto_request IS NOT TRUE AND client_model IS NOT NULL AND client_model <> '')
	  )
	GROUP BY tenant_id;

	DROP INDEX IF EXISTS routing_audit_summary_7d_pkey;
	CREATE UNIQUE INDEX IF NOT EXISTS routing_audit_summary_7d_ukey
	  ON routing_audit_summary_7d (tenant_id);

	-- Migration 837: the refresh timestamp moved OUT of the matview target
	-- lists into this one-row-per-view table.
	--
	-- REFRESH ... CONCURRENTLY compares each recomputed tuple against the
	-- stored one and only rewrites rows that actually differ. A volatile
	-- NOW() column in the target list makes every row differ on every cycle,
	-- so the "concurrent" refresh degenerates into a full-table rewrite.
	-- Measured on 252 prod (runbook §10.75.6/§10.75.7): 100.7% of rows
	-- rewritten per refresh, of which only 0.339% had any real difference.
	-- That single column was the 3rd largest WAL producer in the gateway
	-- database (8.98%); removing it cuts that to ~0.03%.
	--
	-- NOTE: this DDL creates the table but does NOT stamp it. The row means
	-- "content was regenerated at T", and only the party that actually
	-- rebuilt or refreshed the view may write it — see
	-- stampRoutingMVRefreshes below. Seeding here would let a plain restart
	-- reset the freshness clock of a dead refresher, silently breaking the
	-- 15-minute staleness contract admin/analytics_materialized.go relies on.
	CREATE TABLE IF NOT EXISTS routing_mv_refresh_state (
	  view_name TEXT PRIMARY KEY,
	  refreshed_at TIMESTAMPTZ NOT NULL
	);
`

// RoutingMVViewNames are the materialized views whose freshness contract is
// tracked in routing_mv_refresh_state (migration 837). Keep in sync with the
// refresher's refreshAll call sites and with the mvFreshWithin callers in
// admin/analytics_materialized.go.
var RoutingMVViewNames = []string{"routing_analytics_7d", "routing_audit_summary_7d"}

// StampRoutingMVRefreshSQL records "the content of $1 was regenerated now".
// Exported (not inlined) because two independent packages write it: the db
// ensure path after a DROP+CREATE rebuild, and bg.MaterializedViewRefresher
// after each REFRESH. A second copy of a write statement is how the two
// writers silently drift.
//
// It deliberately takes the view name as a parameter rather than stamping
// every row: refreshAll refreshes the two views independently, and stamping
// both after only one succeeded would report a failed view as fresh.
const StampRoutingMVRefreshSQL = `
	INSERT INTO routing_mv_refresh_state (view_name, refreshed_at)
	VALUES ($1, NOW())
	ON CONFLICT (view_name) DO UPDATE SET refreshed_at = EXCLUDED.refreshed_at`

// mvRefreshExecer is the slice of pgx that both stamping call sites need.
type mvRefreshExecer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// stampRoutingMVRefresh writes the current time for each named view.

func (d *DB) ensureSessionMemoraExtractionLog(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS session_memora_extraction_log (
		    task_id             TEXT PRIMARY KEY,
		    extracted_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		    written             INT NOT NULL DEFAULT 0,
		    skipped_noise       INT NOT NULL DEFAULT 0,
		    skipped_duplicate   INT NOT NULL DEFAULT 0,
		    status              TEXT NOT NULL DEFAULT 'ok',
		    detail              JSONB
		);
		CREATE INDEX IF NOT EXISTS idx_session_memora_extraction_at
		    ON session_memora_extraction_log (extracted_at DESC);
	`)
	if err != nil {
		return err
	}
	slog.Info("session_memora_extraction_log schema ensured")
	return nil
}


func (d *DB) ensureSessionTitles(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS session_titles (
		    task_id             TEXT NOT NULL,
		    scoped_session_id   TEXT NOT NULL DEFAULT '',
		    title               TEXT NOT NULL,
		    generated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		    model               TEXT,
		    api_key_id          INT,
		    PRIMARY KEY (task_id, scoped_session_id)
		);
		CREATE INDEX IF NOT EXISTS idx_session_titles_generated_at
		    ON session_titles (generated_at DESC);
	`)
	if err != nil {
		return err
	}
	slog.Info("session_titles schema ensured")
	return nil
}

// ensureTuningSignalsViews creates two pre-aggregated views on
// tuning_signals (P7.5). The /tuning/accuracy endpoint's GROUP BY
// (task_type, classifier) over 7 days of data does a full scan
// with a non-trivial aggregation (~30ms on 100k rows). The views
// pre-aggregate into 5-min and 1-day buckets, so the endpoint
// can read a 7-day window in ~3ms (10x speedup).
//
// Two views:
//
//	tuning_signals_5m   — 5-minute buckets, retained 7 days
//	tuning_signals_daily — 1-day buckets, retained 90 days
//
// Both are **materialised** views (252 生产 pg_matviews 实测：两者的
// REFRESH ... CONCURRENTLY 都在 pg_stat_statements 里有记录）——
// 本注释此前写的是 "regular (not materialised) views"，与事实相反，
// 2026-10-20 按实测订正。
//
// The bg worker (bg/tuning_view_refresher.go) refreshes them every
// 5 minutes. 刷新成本此前注释写 "~50ms"，252 生产实测（2026-10-20，
// pg_stat_statements 窗口 25.69h）**差一个量级**：
//
//	tuning_signals_5m    685 calls   mean 217.4ms   max 4517.6ms
//	tuning_signals_daily 685 calls   mean 126.0ms   max 8616.8ms
//
// ⇒ 按实测改写。两个视图本身极小（168 kB / 80 kB）且 temp_blks_written = 0
// ⇒ 不溢写，不需要抬 work_mem。
//
// ⚠ 2026-10-20（R51 96h 轮）：该 worker 此前**无跨实例协调**且 ticker 是
// 进程启动相位 ⇒ 两个实例各刷各的，实测 24.4 次/小时（名义 12）。已补
// 墙钟对齐 + Redis 令牌桶 + advisory 锁，并纳入 gateway_mv_refresh_total
// 指标族（此前 tuning 侧在指标闭集里之外，完全没有尺子）。

func (d *DB) ensureSessionTitleStates(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS public.session_title_states (
		    tenant_id         text NOT NULL,
		    scoped_session_id text NOT NULL,
		    title             text,
		    deleted           boolean NOT NULL DEFAULT false,
		    deleted_at        timestamptz,
		    fencing_token     bigint NOT NULL DEFAULT 0,
		    lease_owner       text,
		    lease_expires_at  timestamptz,
		    source            text NOT NULL DEFAULT 'unknown',
		    source_priority   integer NOT NULL DEFAULT 0,
		    source_task_id    text,
		    created_at        timestamptz NOT NULL DEFAULT now(),
		    updated_at        timestamptz NOT NULL DEFAULT now(),
		    PRIMARY KEY (tenant_id, scoped_session_id)
		);
		ALTER TABLE public.session_title_states
		    ADD COLUMN IF NOT EXISTS title text,
		    ADD COLUMN IF NOT EXISTS deleted boolean NOT NULL DEFAULT false,
		    ADD COLUMN IF NOT EXISTS deleted_at timestamptz,
		    ADD COLUMN IF NOT EXISTS fencing_token bigint NOT NULL DEFAULT 0,
		    ADD COLUMN IF NOT EXISTS lease_owner text,
		    ADD COLUMN IF NOT EXISTS lease_expires_at timestamptz,
		    ADD COLUMN IF NOT EXISTS source text NOT NULL DEFAULT 'unknown',
		    ADD COLUMN IF NOT EXISTS source_priority integer NOT NULL DEFAULT 0,
		    ADD COLUMN IF NOT EXISTS source_task_id text,
		    ADD COLUMN IF NOT EXISTS created_at timestamptz NOT NULL DEFAULT now(),
		    ADD COLUMN IF NOT EXISTS updated_at timestamptz NOT NULL DEFAULT now();
		DO $$
		BEGIN
		    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'public.session_title_states'::regclass AND conname = 'session_title_states_token_nonnegative') THEN
		        ALTER TABLE public.session_title_states ADD CONSTRAINT session_title_states_token_nonnegative CHECK (fencing_token >= 0);
		    END IF;
		    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'public.session_title_states'::regclass AND conname = 'session_title_states_priority_nonnegative') THEN
		        ALTER TABLE public.session_title_states ADD CONSTRAINT session_title_states_priority_nonnegative CHECK (source_priority >= 0);
		    END IF;
		    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'public.session_title_states'::regclass AND conname = 'session_title_states_deleted_consistency') THEN
		        ALTER TABLE public.session_title_states ADD CONSTRAINT session_title_states_deleted_consistency CHECK ((deleted AND deleted_at IS NOT NULL) OR NOT deleted);
		    END IF;
		END $$;
		CREATE INDEX IF NOT EXISTS idx_session_title_states_active ON public.session_title_states (tenant_id, scoped_session_id) WHERE deleted = false AND title IS NOT NULL AND title <> '';
		CREATE INDEX IF NOT EXISTS idx_session_title_states_tombstone ON public.session_title_states (tenant_id, updated_at DESC) WHERE deleted = true;
		CREATE INDEX IF NOT EXISTS idx_session_title_states_lease ON public.session_title_states (lease_expires_at) WHERE lease_expires_at IS NOT NULL;
	`)
	if err != nil {
		return err
	}
	slog.Info("session_title_states schema ensured")
	return nil
}


func (d *DB) ensureWebCookieSessionsSchema(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return nil
	}
	_, err := d.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS public.webcookie_sessions (
		    id              BIGSERIAL    PRIMARY KEY,
		    provider_code   TEXT         NOT NULL,
		    account_label   TEXT         NOT NULL DEFAULT 'default',
		    cookies_json    JSONB        NOT NULL DEFAULT '{}'::jsonb,
		    session_meta    JSONB        NOT NULL DEFAULT '{}'::jsonb,
		    status          TEXT         NOT NULL DEFAULT 'active',
		    last_used_at    TIMESTAMPTZ,
		    last_refresh_at TIMESTAMPTZ,
		    expires_at      TIMESTAMPTZ,
		    created_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
		    updated_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
		    tenant_id       TEXT         NOT NULL DEFAULT public.get_current_tenant(),
		    CONSTRAINT webcookie_sessions_provider_account_key UNIQUE (provider_code, account_label, tenant_id),
		    CONSTRAINT webcookie_sessions_status_chk CHECK (status IN ('active','expired','banned','refreshing'))
		);

		CREATE INDEX IF NOT EXISTS idx_webcookie_sessions_provider
		    ON public.webcookie_sessions(provider_code)
		    WHERE status = 'active';
		CREATE INDEX IF NOT EXISTS idx_webcookie_sessions_tenant
		    ON public.webcookie_sessions(tenant_id);

		CREATE OR REPLACE FUNCTION public.webcookie_sessions_touch_updated_at()
		RETURNS TRIGGER AS $fn$
		BEGIN
		    NEW.updated_at = now();
		    RETURN NEW;
		END;
		$fn$ LANGUAGE plpgsql;
	`)
	if err != nil {
		return err
	}
	// R60 S6-1（2026-09-23）定义感知守卫：trigger / RLS 策略存储定义与期望
	// 等价时分别跳过；漂移回落原 DROP+CREATE 路径。
	wcTriggerDDL := `
		CREATE TRIGGER trg_webcookie_sessions_touch_updated_at
		    BEFORE UPDATE ON public.webcookie_sessions
		    FOR EACH ROW EXECUTE FUNCTION public.webcookie_sessions_touch_updated_at()`
	if d.triggersCurrent(ctx, "webcookie_sessions", []string{wcTriggerDDL}) {
		slog.Info("webcookie_sessions trigger ensured (trigger definition short-circuit)")
	} else {
		if _, err := d.pool.Exec(ctx, `
			DROP TRIGGER IF EXISTS trg_webcookie_sessions_touch_updated_at ON public.webcookie_sessions;
			`+wcTriggerDDL+`;
		`); err != nil {
			return err
		}
	}
	wcPolicyDDL := `
		CREATE POLICY tenant_isolation_webcookie_sessions ON public.webcookie_sessions
		    USING (
		        tenant_id = public.get_current_tenant()
		        OR current_setting('app.current_role', true) = 'super_admin'
		        OR current_setting('app.bypass_rls', true) = 'true'
		    )
		    WITH CHECK (
		        tenant_id = public.get_current_tenant()
		        OR current_setting('app.current_role', true) = 'super_admin'
		        OR current_setting('app.bypass_rls', true) = 'true'
		    )`
	if d.rlsPoliciesCurrent(ctx, "webcookie_sessions", false, []string{wcPolicyDDL}) {
		slog.Info("webcookie_sessions RLS ensured (policy definition short-circuit)")
		return nil
	}
	if _, err := d.pool.Exec(ctx, `
		ALTER TABLE public.webcookie_sessions ENABLE ROW LEVEL SECURITY;

		DROP POLICY IF EXISTS tenant_isolation_webcookie_sessions ON public.webcookie_sessions;
		`+wcPolicyDDL+`;
	`); err != nil {
		return err
	}
	slog.Info("webcookie_sessions schema ensured")
	return nil
}

// ensurePartitionAutovacuumSchema mirrors sql/migrations/startup/404_partition_autovacuum_analyze.sql
// plus the 838/839 handoff semantics: hot/partition tables get aggressive
// autovacuum reloptions, the analyze function keeps never-analysed and
// current-month columnar relations in the manual pass, and the current
// month's heap partitions are handed back to autovacuum (analyze scale
// factor 0.005). ANALYZE runs via partition_manager. The inline copies of
// apply_llm_gateway_autovacuum_settings / analyze_llm_gateway_table_stats are
// the LIVE fifth copies — this runs on every boot, after the migrations, so
// they override whatever the migrations installed. They MUST stay in sync
// with 838/839 (pinned by migration_839_test.go) or a reboot silently
// reverts the migrations' behaviour.

