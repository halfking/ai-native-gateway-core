// probe_model_scope_null_guard_test.go — 探测作用域门的「7 天业务用量集合」
// **NULL 健壮性**判据。
//
// ★ 这道测试钉什么（2026-11-30）：
//
// 缺陷形态（211 生产实测）：`automaticProbeRecentUsageModelsSQL` 直接选
// `rl.raw_model_name / rl.outbound_model / rl.canonical_model` 三列，
// **不带 COALESCE**；而消费侧（bg/model_tier.go 的 refresh 段）用
// `rows.Scan(&raw, &outbound, &canonical)` 扫进**裸 string**。
//
// 生产实测的 NULL 率（7 天窗口）：
//
//	session_turns        161,527 行 → canonical_model NULL 86,681（53.6%）
//	session_turns_hot      2,743 行 → canonical_model NULL    187（ 6.8%）
//	session_turns        161,525 行 → raw_model_name  NULL    170（ 0.1%）
//
// ⇒ PG 报 `cannot scan NULL into *string` ⇒ 该行三列全丢 ⇒
//
// ★ 后果不是日志噪音，而是**功能缺陷**：这份集合是自动探测作用域门的
// ④ 段判据（`globalIsRecentlyUsedModel`），而该段在 available=true 时
// **直接返回 used、不做 fail-open** ⇒ ⇒ 丢失的模型被判成
// 「近期无业务用量」⇒ ⇒ **不进自动探测作用域**（有真实业务量的模型
// 反而不探）⇒ ⇒ 探测面被静默收窄。
//
// ★ 为什么必须钉**三列**而不是只钉 canonical_model：
//
//	raw_model_name 在冷表也有 NULL 行（实测 170 行）⇒ 只修一列仍会丢行。
//
// ★ 期望值来源：本文件不手写第二套判定语义，断言的是**SQL 形态**
// （三列必须被 COALESCE 归一）＋**真库产物**（NULL 行必须仍然出现在
// 结果集里）。
package bg

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestRecentUsageSQLCoalescesNullableModelColumns 钉 SQL 形态：
// 三列模型名一律必须被 COALESCE 到空串。
//
// ★ 判据形态的选择（2026-11-30 当场自曝）：第一版还写了「反证：不允许出现
// 裸列 `rl.raw_model_name,`」——但那个串**必然出现在**
// `COALESCE(rl.raw_model_name, ”)` 内部 ⇒ ⇒ 正向断言与反证**自相矛盾**
// ⇒ ⇒ 判据当场把自己顶红。
// ⇒ ⇒ 改成**精确的三列连续断言**（正则锚定 SELECT 列表的那一段）：
// 摘掉任一列的 COALESCE、或调换三列顺序，都会当场红。
//
// ★ 负控：把任一列的 COALESCE 去掉 ⇒ 本条当场红。
func TestRecentUsageSQLCoalescesNullableModelColumns(t *testing.T) {
	sql := automaticProbeRecentUsageModelsSQL()

	// ★ 精确形态：三列必须**连续**出现在 SELECT DISTINCT 之后，且逐列被
	// COALESCE(..., '') 包裹（顺序与瘦源列序一致：raw / outbound / canonical）。
	pattern := `SELECT\s+DISTINCT\s+` +
		`COALESCE\(rl\.raw_model_name,\s*''\)\s*,\s*` +
		`COALESCE\(rl\.outbound_model,\s*''\)\s*,\s*` +
		`COALESCE\(rl\.canonical_model,\s*''\)`
	if !regexp.MustCompile(pattern).MatchString(sql) {
		t.Fatalf("scope SQL 的三列模型名必须逐列 COALESCE 到空串（实测 canonical_model 53.6%% / raw_model_name 0.1%% 的行会为 NULL），"+
			"形态要求：SELECT DISTINCT COALESCE(rl.raw_model_name,''), COALESCE(rl.outbound_model,''), COALESCE(rl.canonical_model,'')\n实际 SQL:\n%s", sql)
	}
}

// TestRecentUsageSQLKeepsWindowAndExclusion 回归守卫：本次改动**不得**
// 动窗口与探针排除谓词（那两处是 2026-11-26 修正轮钉下的口径）。
func TestRecentUsageSQLKeepsWindowAndExclusion(t *testing.T) {
	sql := automaticProbeRecentUsageModelsSQL()
	if !strings.Contains(sql, probeScopeUsageWindowInterval) {
		t.Fatalf("scope SQL missing usage window %q", probeScopeUsageWindowInterval)
	}
	if !strings.Contains(sql, "origin_stage") || !strings.Contains(sql, "probe_triggered") {
		t.Fatal("scope SQL must exclude probe traffic via session-family predicate")
	}
	if !strings.Contains(sql, "partition_date >=") {
		t.Fatal("scope SQL must carry the partition-key lower bound")
	}
	if !strings.Contains(sql, "DISTINCT") {
		t.Fatal("scope SQL must keep the DISTINCT de-duplication")
	}
}

// ── 真库腿：产物判据 ─────────────────────────────────────────────────

// scopeNullScratchPool 连一次性 scratch 库。
func scopeNullScratchPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("GUARD_IT_DSN")
	if dsn == "" {
		t.Skip("GUARD_IT_DSN 未设置：需要指向一次性 scratch 库（见文件头注释）")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect scratch db: %v", err)
	}
	t.Cleanup(pool.Close)

	var name string
	if err := pool.QueryRow(context.Background(), `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatalf("read current_database(): %v", err)
	}
	// ★ 库名守卫口径**逐字对齐**仓内既有的表达式
	// （bg/balance_floor_guard_integration_test.go 的 reScratchDBName）：
	// 词边界 token，不另造一套。
	// ★ 为何不直接复用那个变量：它在 `//go:build integration` 文件里
	//   ⇒ 无标签的官方门看不到它 ⇒ 本腿就得自带一份等价表达式。
	//   （仓内并存两种口径：balance_floor 那腿带 integration 标签；
	//    capability_evidence / hot_ts_column / model_credibility_adaptive
	//    这几腿无标签 ⇒ 默认门里可跑。）
	// ★ 第一版本文件自己手写了一个「前缀匹配」助手 ⇒ 把
	// `scope_null_itgate` 这种**合法**的一次性库名误判成产品库 ⇒ 当场自曝。
	// ★ 既有口径同时**不放行** `llm_gateway`（产品库）与 `llm_gateway_test`
	// （长期库，不是次性库）——这正是本腿要的防护。
	if !scopeScratchDBName.MatchString(name) {
		t.Fatalf("拒绝在非一次性库 %q 上建 fixture（词边界须含 scratch/e2e/tmp/bench/itgate 或 _it）", name)
	}
	return pool
}

// scopeScratchDBName 与 bg/balance_floor_guard_integration_test.go 的
// reScratchDBName **逐字同源**（词边界正则）。
var scopeScratchDBName = regexp.MustCompile(`(?i)(^|_)(scratch|e2e|tmp|bench|itgate)(_|$)|_it(_|$)`)

// TestRecentUsageSQLKeepsNullModelRows 真库产物判据：
// 塞一行 `canonical_model IS NULL` 与一行 `raw_model_name IS NULL`，
// 跑这条 SQL ⇒ ⇒ 结果集里**必须仍能看到这两行对应的模型名**
// （归一后是空串，但那一行的**其它列**必须还在 ⇒ 即「没丢行」）。
//
// ★ 判别形态：修复前 ⇒ 扫描这两行时报 `cannot scan NULL into *string`
// ⇒ 该行被 SkipOrFail 跳过 ⇒ 结果集里少两行 ⇒ 本条红；
// 修复后 ⇒ 两行都在（canonical/raw 那列为空串）⇒ 本条绿。
func TestRecentUsageSQLKeepsNullModelRows(t *testing.T) {
	pool := scopeNullScratchPool(t)
	ctx := context.Background()

	// 最小 fixture：只建 SQL 真正读到的列。
	// ★ 列名与 sql/objects/tables/session_turns_hot.sql 对齐（瘦源只读这七列）。
	for _, tbl := range []string{"session_turns_hot", "session_turns"} {
		if _, err := pool.Exec(ctx, `
			CREATE TABLE IF NOT EXISTS `+tbl+` (
				id BIGSERIAL PRIMARY KEY,
				raw_model_name TEXT,
				model TEXT,
				canonical_model TEXT,
				origin_stage TEXT,
				task_type TEXT,
				origin_actor TEXT,
				ts TIMESTAMPTZ NOT NULL DEFAULT now(),
				partition_date DATE NOT NULL DEFAULT CURRENT_DATE
			)`); err != nil {
			t.Fatalf("create %s: %v", tbl, err)
		}
	}
	// 清掉本测试可能残留的行（用一次性 raw_model_name 前缀精确删）。
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM session_turns_hot WHERE raw_model_name LIKE 'scope-null-probe-%' OR canonical_model LIKE 'scope-null-probe-%'`)
		_, _ = pool.Exec(ctx, `DELETE FROM session_turns WHERE raw_model_name LIKE 'scope-null-probe-%' OR canonical_model LIKE 'scope-null-probe-%'`)
	}()

	// 三行：
	//   ① canonical_model 为 NULL（生产最高频的形态）
	//   ② raw_model_name 为 NULL（冷表实测 170 行）
	//   ③ 三列都正常（对照组）
	// ★ origin_stage 必须是 'business'：排除谓词认的是
	//   COALESCE(origin_stage,'business') = 'business'（探针族谓词，
	//   bg/probe_policy.go 的 probeTrafficExclusionPredicateSession）
	//   ⇒ 写成 'chat' 会被整行滤掉，fixture 就测不到 NULL 归一了。
	ins := `INSERT INTO %s (raw_model_name, model, canonical_model, origin_stage, task_type, origin_actor, ts)
	        VALUES ($1, $2, $3, 'business', NULL, NULL, now() - interval '1 hour')`
	if _, err := pool.Exec(ctx, fmt.Sprintf(ins, "session_turns_hot"),
		"scope-null-probe-a", "scope-null-probe-out-a", nil); err != nil {
		t.Fatalf("insert hot row a: %v", err)
	}
	if _, err := pool.Exec(ctx, fmt.Sprintf(ins, "session_turns"),
		"scope-null-probe-b", "scope-null-probe-out-b", nil); err != nil {
		t.Fatalf("insert parent row b: %v", err)
	}
	if _, err := pool.Exec(ctx, fmt.Sprintf(ins, "session_turns"),
		"scope-null-probe-c", "scope-null-probe-out-c", "scope-null-probe-canon-c"); err != nil {
		t.Fatalf("insert parent row c: %v", err)
	}

	// 跑这条 SQL（与生产同一条构造器）。
	rows, err := pool.Query(ctx, automaticProbeRecentUsageModelsSQL())
	if err != nil {
		t.Fatalf("query scope sql: %v", err)
	}
	defer rows.Close()

	got := map[string]bool{}
	scanFailed := 0
	for rows.Next() {
		var raw, outbound, canonical string
		if err := rows.Scan(&raw, &outbound, &canonical); err != nil {
			scanFailed++
			continue
		}
		got[raw] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows err: %v", err)
	}

	if scanFailed > 0 {
		t.Fatalf("scope SQL 扫描失败 %d 行（修复前表现为 cannot scan NULL into *string）——NULL 模型名列未归一", scanFailed)
	}
	for _, want := range []string{"scope-null-probe-a", "scope-null-probe-b", "scope-null-probe-c"} {
		if !got[want] {
			t.Fatalf("scope SQL 丢了行 %q（结果集里没有）——NULL 归一后该行必须仍然可见", want)
		}
	}
}
