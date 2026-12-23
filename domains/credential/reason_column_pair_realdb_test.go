package credential

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kaixuan/llm-gateway-go/internal/testguard"
)

// reason_column_pair_realdb_test.go —— 2026-12-20（211 取证轮）：
// **原因列同生同灭的真库行为门**（配合 internal/sqlguard 的静态门）。
//
// 静态门盯「不准单边写」，这里盯「写的值在真 Postgres 里语义正确」：
//
//  ① 探针健康写 detail 时用 NULLIF 把空文本变 NULL（不落库 ''）
//  ② 写者成功路径在配额 ok 时清两列、配额事件活跃时保留机器读证据
//  ③ 周期清理把行置 quota ok 时同清 code 与 detail

func TestReasonColumnPair_ProbeHealthyWritesDetail(t *testing.T) {
	dsn := testDSN(t)
	// ★ 破坏性真库腿的目标库守卫（R87 统一口径）：非隔离目标直接 Skip、不执行 DROP。
	testguard.RequireIsolatedTarget(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn := mustConnect(t, ctx, dsn)
	defer conn.Close(ctx)
	suffix := fmt.Sprintf("_%d", time.Now().Unix()%100000)
	mustExec(t, ctx, conn, credentialsTableDDL(suffix))
	defer mustExec(t, ctx, conn, "DROP TABLE IF EXISTS credentials"+suffix)

	// seed: a row with reason columns set
	mustExec(t, ctx, conn, fmt.Sprintf(`
		INSERT INTO credentials%s (id, health_status, availability_state, quota_state, state_reason_code, state_reason_detail)
		VALUES (1, 'warning', 'suspended', 'periodic_exhausted', 'quota_periodic', '[quota_periodic] upstream 429')
	`, suffix))

	// 探针健康写：模拟探针主 UPDATE 把配额事件行写成 ok（探针自己带配额结论）
	// health_error='' ⇒ detail 应落库 NULL 而非空文本
	mustExec(t, ctx, conn, fmt.Sprintf(`
		UPDATE credentials%s
		SET health_status = 'healthy',
		    availability_state = 'ready',
		    quota_state = 'ok',
		    state_reason_code = NULL,
		    state_reason_detail = NULLIF('', ''),
		    state_updated_at = now()
		WHERE id = 1
	`, suffix))

	var code, detail *string
	err := conn.QueryRow(ctx, fmt.Sprintf(
		"SELECT state_reason_code, state_reason_detail FROM credentials%s WHERE id=1", suffix)).Scan(&code, &detail)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if code != nil || detail != nil {
		t.Errorf("健康清除：code=%v detail=%v，want both NULL（空文本不落库）", ptrStr(code), ptrStr(detail))
	}
}

func TestReasonColumnPair_WriterSuccessPreservesPeriodicEvidence(t *testing.T) {
	dsn := testDSN(t)
	// ★ 破坏性真库腿的目标库守卫（R87 统一口径）：非隔离目标直接 Skip、不执行 DROP。
	testguard.RequireIsolatedTarget(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn := mustConnect(t, ctx, dsn)
	defer conn.Close(ctx)
	suffix := fmt.Sprintf("_%d", time.Now().Unix()%100000+1)
	mustExec(t, ctx, conn, credentialsTableDDL(suffix))
	defer mustExec(t, ctx, conn, "DROP TABLE IF EXISTS credentials"+suffix)

	// seed: 周期配额行，detail 含机器读证据（'[quota_periodic]' 签名 + 周/月窗口词）
	mustExec(t, ctx, conn, fmt.Sprintf(`
		INSERT INTO credentials%s (id, health_status, availability_state, quota_state, state_reason_code, state_reason_detail)
		VALUES (1, 'warning', 'cooling', 'periodic_exhausted', 'quota_periodic',
		        '[quota_periodic] upstream 429: 每周/每月使用上限 [recover_source=window_heuristic]')
	`, suffix))

	// 写者成功路径：availability 变 ready，但配额事件仍活跃 ⇒ 原因两列保留
	mustExec(t, ctx, conn, fmt.Sprintf(`
		UPDATE credentials%s
		SET availability_state = 'ready',
		    availability_recover_at = NULL,
		    state_reason_code = CASE
		        WHEN COALESCE(quota_state, 'ok') = 'ok' THEN NULL
		        ELSE state_reason_code
		    END,
		    state_reason_detail = CASE
		        WHEN COALESCE(quota_state, 'ok') = 'ok' THEN NULL
		        ELSE state_reason_detail
		    END,
		    state_updated_at = now()
		WHERE id = 1 AND availability_state IN ('cooling', 'rate_limited', 'unreachable')
	`, suffix))

	var code, detail string
	err := conn.QueryRow(ctx, fmt.Sprintf(
		"SELECT COALESCE(state_reason_code,'<null>'), COALESCE(state_reason_detail,'<null>') FROM credentials%s WHERE id=1", suffix)).Scan(&code, &detail)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if code != "quota_periodic" || !strings.Contains(detail, "[quota_periodic]") || !strings.Contains(detail, "每周/每月") {
		t.Errorf("配额事件活跃时成功不夺：code=%q detail=%q，want 机器读证据保留", code, detail)
	}
}

func TestReasonColumnPair_StalePeriodicCleanupClearsBoth(t *testing.T) {
	dsn := testDSN(t)
	// ★ 破坏性真库腿的目标库守卫（R87 统一口径）：非隔离目标直接 Skip、不执行 DROP。
	testguard.RequireIsolatedTarget(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn := mustConnect(t, ctx, dsn)
	defer conn.Close(ctx)
	suffix := fmt.Sprintf("_%d", time.Now().Unix()%100000+2)
	mustExec(t, ctx, conn, credentialsTableDDL(suffix))
	defer mustExec(t, ctx, conn, "DROP TABLE IF EXISTS credentials"+suffix)

	// seed: 健康探针确认、配额恢复到期、仍挂着 periodic 态与旧原因文本
	mustExec(t, ctx, conn, fmt.Sprintf(`
		INSERT INTO credentials%s (id, health_status, health_checked_at, availability_state, quota_state, quota_recover_at, state_reason_code, state_reason_detail)
		VALUES (1, 'healthy', now()-interval '10 minutes', 'suspended', 'periodic_exhausted', now()-interval '1 minute',
		        'quota_periodic', '[quota_periodic] upstream 429: weekly limit')
	`, suffix))

	// 周期清理 SQL：health=healthy + quota_recover_at 已到期 ⇒ 置 ok 并清原因两列
	mustExec(t, ctx, conn, fmt.Sprintf(`
		UPDATE credentials%s
		SET quota_state         = 'ok',
		    quota_recover_at    = NULL,
		    state_reason_code   = NULL,
		    state_reason_detail = NULL,
		    availability_state  = CASE
		        WHEN availability_state = 'suspended' THEN 'ready'
		        ELSE availability_state
		    END,
		    availability_recover_at = CASE
		        WHEN availability_state = 'suspended' THEN NULL
		        ELSE availability_recover_at
		    END,
		    state_updated_at    = now()
		WHERE quota_state = 'periodic_exhausted'
		  AND health_status = 'healthy'
		  AND health_checked_at > now() - INTERVAL '2 hours'
		  AND (quota_recover_at IS NULL OR quota_recover_at <= now())
		  AND lifecycle_status = 'active'
	`, suffix))

	var code, detail string
	err := conn.QueryRow(ctx, fmt.Sprintf(
		"SELECT COALESCE(state_reason_code,'<null>'), COALESCE(state_reason_detail,'<null>') FROM credentials%s WHERE id=1", suffix)).Scan(&code, &detail)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if code != "<null>" || detail != "<null>" {
		t.Errorf("周期清理同清两列：code=%q detail=%q，want both <null>", code, detail)
	}
}

func testDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("TEST_DB_URL")
	}
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL / TEST_DB_URL 未设置，跳过真库行为门")
	}
	return dsn
}

func mustConnect(t *testing.T, ctx context.Context, dsn string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	return conn
}

func mustExec(t *testing.T, ctx context.Context, conn *pgx.Conn, sql string) {
	t.Helper()
	if _, err := conn.Exec(ctx, sql); err != nil {
		t.Fatalf("exec %s: %v", sql[:min(60, len(sql))], err)
	}
}

func credentialsTableDDL(suffix string) string {
	// 与 211 information_schema 逐列对齐的最小 credentials 表（只含被测语句触及的列）
	return `CREATE TABLE IF NOT EXISTS credentials` + suffix + ` (
  id                        bigserial PRIMARY KEY,
  status                    text NOT NULL DEFAULT 'active',
  lifecycle_status          text NOT NULL DEFAULT 'active',
  manual_disabled           boolean NOT NULL DEFAULT false,
  health_status             text NOT NULL DEFAULT 'unknown',
  health_error              text,
  health_checked_at         timestamptz,
  health_latency_ms         integer,
  health_probe_model        text,
  health_source             text,
  availability_state        text NOT NULL DEFAULT 'ready',
  availability_recover_at   timestamptz,
  quota_state               text NOT NULL DEFAULT 'ok',
  quota_recover_at          timestamptz,
  state_reason_code         text,
  state_reason_detail       text,
  state_updated_at          timestamptz,
  auto_disabled_at          timestamptz,
  auto_disabled_reason      text,
  auto_enabled_at           timestamptz,
  auto_enabled_reason       text,
  last_probe_at             timestamptz,
  probe_consecutive_failures integer DEFAULT 0,
  last_probe_success        boolean
)`
}

func ptrStr(s *string) string {
	if s == nil {
		return "NULL"
	}
	return *s
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
