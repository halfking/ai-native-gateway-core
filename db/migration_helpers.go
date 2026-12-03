package db

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
)

// migration_helpers.go - 迁移辅助函数
//
// 本文件包含数据库迁移过程中使用的通用辅助方法，
// 用于检查表/列是否存在、记录迁移版本等。

func (d *DB) tableExists(ctx context.Context, name string) bool {
	if d == nil || d.pool == nil {
		return false
	}
	var exists bool
	if err := d.pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, "public."+name).Scan(&exists); err != nil {
		slog.Warn("table existence probe failed", "table", name, "error", err)
		return false
	}
	return exists
}

func (db *DB) columnsAllPresent(ctx context.Context, table string, cols []string) bool {
	if db == nil || db.pool == nil || len(cols) == 0 {
		return false
	}
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = "'" + c + "'"
	}
	q := fmt.Sprintf(
		`SELECT count(*) FROM unnest(ARRAY[%s]) AS want(name)
		 WHERE to_regclass('public.%s') IS NOT NULL
		   AND NOT EXISTS (SELECT 1 FROM information_schema.columns
		     WHERE table_schema='public' AND table_name='%s'
		       AND column_name = want.name)`,
		strings.Join(quoted, ","), table, table)
	var missing int
	if err := db.pool.QueryRow(ctx, q).Scan(&missing); err != nil {
		return false
	}
	return missing == 0
}


func (d *DB) stampUsageFactsOccurredAtIndex(ctx context.Context) error {
	if _, err := d.pool.Exec(ctx, `
		INSERT INTO public.schema_migrations (version, description)
		VALUES ('749', 'usage_facts occurred_at leading index (R67 24h audit round; rollup/reconciliation full-scan fix)')
		ON CONFLICT (version) DO NOTHING;
	`); err != nil {
		return fmt.Errorf("stamp 749: %w", err)
	}
	slog.Info("usage_facts occurred_at index ensured (749)")
	return nil
}

// ensureUsageFactsDailyPartition mirrors sql/migrations/startup/
// 750_usage_facts_daily_partition.sql（2026-09-26 R68 24h 审计轮）。
// usage_facts 是 PARTITION BY RANGE (occurred_at) 的分区父表（537），
// 此前仅 DEFAULT 单分区，partition pruning 不可用，rollup/reconciliation
// 五查询（即使 749 索引就位）仍退化为 DEFAULT 全表扫。750 安装
// ensure_usage_facts_daily_partition(p_date DATE) 函数并预建当日+次日
// 具体 RANGE 分区，DEFAULT 保留作历史 catch-all。PartitionManager
// 24h tick 后续按 ensureSpecs 接管当日/次日预建，本函数仅首启兜底
// （与 749 ensureUsageFactsOccurredAtIndex 同款；psql --single-transaction
// 同样不能承载 CREATE TABLE PARTITION OF 因为 schema_migrations 在
// transaction 内看不到 autocommit DDL）。
//
// 安全：DEFAULT 与具体 RANGE 分区共存合法（PG 17 已验证 scratch 真库）；
// 函数体为搬移后挂接（move-then-attach，2026-09-26 当日修订审计 P1）：
// advisory xact 锁串行化并发 ensure，LIKE INCLUDING INDEXES 建独立承接表，
// AE 锁 DEFAULT 后把界内行 DELETE…RETURNING 搬入新表再 ATTACH——存量
// 库当日行先落 DEFAULT 的场景不再触发 PG 的 default-partition 约束拒绝
// （该拒绝会经本函数把 boot 打进 no-DB 模式）。全步骤同事务，失败整体
// 回滚；同一日历日连调两次经 pg_inherits 短路幂等。

func (d *DB) providerSoftDeleteCurrent(ctx context.Context) bool {
	if d == nil || d.pool == nil {
		return false
	}
	var missing int
	err := d.pool.QueryRow(ctx, `
		SELECT
		  (SELECT count(*) FROM (VALUES ('deleted_at')) AS want(name)
		   WHERE to_regclass('public.providers') IS NOT NULL
		     AND NOT EXISTS (
		       SELECT 1 FROM information_schema.columns
		        WHERE table_schema='public' AND table_name='providers'
		          AND column_name = want.name))
		  +
		  (SELECT count(*) FROM (VALUES ('idx_providers_live')) AS want(name)
		   WHERE NOT EXISTS (
		       SELECT 1 FROM pg_indexes
		        WHERE schemaname='public' AND indexname = want.name))
	`).Scan(&missing)
	if err != nil {
		slog.Warn("provider soft-delete probe failed; applying DDL", "error", err)
		return false
	}
	return missing == 0
}


func (d *DB) stampSchemaMigration(ctx context.Context, version, description string) error {
	_, err := d.pool.Exec(ctx, `
		INSERT INTO public.schema_migrations (version, description)
		VALUES ($1, $2)
		ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;
	`, version, description)
	return err
}

// ensureCredentialRoutingScope mirrors sql/migrations/startup/847_credential_routing_scope.sql.
// 2026-10-08：多媒体特殊服务凭据路由域（all|chat_only|media_only）。
// 候选 SQL 用 COALESCE(c.routing_scope,'all') 硬隔离标准 chat 与 media 面，
// 缺列即 42703。幂等 ADD COLUMN + CHECK + 索引 + schema_migrations stamp。

func (d *DB) providerModelsCanonicalClearedAtCurrent(ctx context.Context) bool {
	if d == nil || d.pool == nil {
		return false
	}
	var missing int
	err := d.pool.QueryRow(ctx, `
		SELECT
		  (SELECT count(*) FROM (VALUES ('canonical_cleared_at')) AS want(name)
		   WHERE to_regclass('public.provider_models') IS NOT NULL
		     AND NOT EXISTS (
		       SELECT 1 FROM information_schema.columns
		        WHERE table_schema='public' AND table_name='provider_models'
		          AND column_name = want.name))
		  +
		  (SELECT count(*) FROM (VALUES ('canonical_cleared_at')) AS want(name)
		   WHERE NOT EXISTS (
		       SELECT 1
		        FROM pg_attribute a
		        WHERE a.attrelid = 'public.provider_models'::regclass
		          AND a.attname = want.name
		          AND col_description(a.attrelid, a.attnum) IS NOT NULL))
	`).Scan(&missing)
	if err != nil {
		slog.Warn("provider_models canonical_cleared_at probe failed; applying DDL", "error", err)
		return false
	}
	return missing == 0
}


func (d *DB) routeIncidentPendingStateInPlace(ctx context.Context) bool {
	if d == nil || d.pool == nil {
		return false
	}
	var ok bool
	err := d.pool.QueryRow(ctx, `
		SELECT COALESCE((
		    SELECT pg_get_constraintdef(c.oid) LIKE '%''pending''%'
		    FROM pg_constraint c
		    WHERE c.conrelid = to_regclass('public.route_incidents')
		      AND c.conname = 'route_incidents_state_check'
		      AND c.contype = 'c'
		), FALSE)
		AND COALESCE((
		    SELECT i.indisvalid AND i.indisunique
		           AND pg_get_expr(i.indpred, i.indrelid) LIKE '%''pending''%'
		    FROM pg_index i
		    JOIN pg_class ic ON ic.oid = i.indexrelid
		    WHERE i.indrelid = to_regclass('public.route_incidents')
		      AND ic.relname = 'uq_route_incidents_active_route'
		), FALSE)`).Scan(&ok)
	if err != nil {
		return false
	}
	return ok
}

// ensureRouteIncidentPhase2Schema mirrors
// sql/migrations/startup/390_routing_audit_log.sql for startup
// apply. Idempotent. Creates the append-only audit trail and the
// diagnostic_runs table used by Phase-2 mutating actions and
// evidence export.

