// data_quality_billing_gap_null_test.go — 计费口径缺口探测项的「NULL ≠ 0」判据。
//
// ★ 这道测试钉什么（2026-11-30）：
//
// 缺陷形态（211 生产实测）：计费缺口检查项的判据是
//
//	AND COALESCE(s.cost_usd, 0) > 0
//	AND COALESCE(s.credits_charged, 0) = 0
//
// ⇒ 它把 **NULL** 也判成「零扣减」⇒ 而 `credits_charged` 在会话族里
// **99.999% 是 NULL**（211 实测 7 天：session_turns 161,404 行里 161,402 行
// 为 NULL、session_turns_hot 3,141 行里 3,140 行为 NULL，credits>0 的仅 3 行）
// ⇒ ⇒ **本项恒真**：近 24h 恒报 12,494 行（门槛 500）⇒ 告警常亮、
// 告警疲劳，**且它掩盖真正的漏计信号**。
//
// ★ 语义修正：真正的「漏计」是 **该字段有值**（说明计费链跑过并写下了扣减
// 结果）**却是 0** ⇒ 必须显式要求 NOT NULL。
// 生产读数对照（211，24h 窗）：修正前 12,494 行 ⇒ 修正后 **0 行**。
//
// ★ 期望值来源：本文件**不手写第二套判定语义**——真库腿直接跑探测器自己的
// countSQL（在一次性 scratch 库里），断言的期望值是「三行 fixture 里**只有
// 真漏计那一行**该被计入」这一条**事实**，不是对判据的复述。
package errorplaybook

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// dqScratchDBName 与 bg 包的真库腿同口径（词边界 token）。
var dqScratchDBName = regexp.MustCompile(`(?i)(^|_)(scratch|e2e|tmp|bench|itgate)(_|$)|_it(_|$)`)

// billingGapSQLForTest 从检查项清单里取出计费缺口那一项的 countSQL。
//
// ★ 断言单位＝危害单位：本项的「危害」就是**这一条 SQL 谓词**，
//
//	而不是一个装配了 db 的探测器 ⇒ 直接取 SQL 文本断言。
func billingGapSQLForTest(t *testing.T, checks []dataQualityCheck) string {
	t.Helper()
	for _, c := range checks {
		if c.anomalyType == AnomalyBillingCreditGap {
			return c.countSQL
		}
	}
	return ""
}

// TestBillingCreditGapPredicateDoesNotTreatNullAsZero 钉 SQL 形态：
// 计费缺口项必须显式要求 `credits_charged IS NOT NULL`，
// 且**不得**再出现「COALESCE(credits_charged, 0) = 0」这种把 NULL 当 0 的写法。
//
// ★ 负控：把谓词改回 `COALESCE(s.credits_charged, 0) = 0` ⇒ 本条当场红。
func TestBillingCreditGapPredicateDoesNotTreatNullAsZero(t *testing.T) {
	// ★ 直接调 dataQualityChecks()（2026-11-30 提取）⇒ **零 db、零 DSN**。
	//   起因：构造器在 db==nil 时返回 nil ⇒ 早前版本只能造一个「惰性 db 句柄」
	//   来取 checks ⇒ 那需要一个 DSN ⇒ 撞上仓里的「硬编码 DSN」门
	//   （scripts/ursmcheck 的 TestHardcodedDSNTargets 会当场红）。
	//   ⇒ 提取后判据不再需要连接。
	gapSQL := billingGapSQLForTest(t, dataQualityChecks())
	if gapSQL == "" {
		t.Fatal("未找到计费缺口检查项")
	}

	if !strings.Contains(gapSQL, "credits_charged IS NOT NULL") {
		t.Fatalf("计费缺口谓词必须显式要求 credits_charged IS NOT NULL——" +
			"该列在会话族 99.999%% 是 NULL（211 实测 7 天），用 COALESCE(...,0)=0 会把" +
			"「没写扣减字段」误判成「扣了 0」⇒ 本项恒真（近 24h 恒报 12,494 行）")
	}
	if strings.Contains(gapSQL, "COALESCE(s.credits_charged, 0) = 0") {
		t.Fatal("计费缺口谓词不得再把 NULL 归一成 0（那是恒真的来源）")
	}
}

// TestBillingCreditGapCountsOnlyRealGaps 真库产物腿：
// 三行 fixture —— ① cost>0 且 credits 为 NULL、② cost>0 且 credits=0（真漏计）、
// ③ cost>0 且 credits>0（正常已扣）—— 跑探测器自己的 countSQL，
// 断言计数 **恰好是 1**（只有真漏计那行）。
//
// ★ 判别形态：谓词若把 NULL 当 0 ⇒ 计数会是 2（①②都算）⇒ 本条红；
// 谓词若要求 NOT NULL ⇒ 计数是 1 ⇒ 本条绿。
func TestBillingCreditGapCountsOnlyRealGaps(t *testing.T) {
	dsn := os.Getenv("GUARD_IT_DSN")
	if dsn == "" {
		t.Skip("GUARD_IT_DSN 未设置：需要指向一次性 scratch 库（见文件头注释）")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open scratch db: %v", err)
	}
	defer db.Close() //nolint:errcheck // 测试收尾

	ctx := context.Background()
	var name string
	if err := db.QueryRowContext(ctx, `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatalf("read current_database(): %v", err)
	}
	if !dqScratchDBName.MatchString(name) {
		t.Fatalf("拒绝在非一次性库 %q 上建 fixture（词边界须含 scratch/e2e/tmp/bench/itgate 或 _it）", name)
	}

	// 建最小 fixture：只建探测器 SQL 真正读到的列。
	for _, tbl := range []string{"session_turns_hot", "session_turns"} {
		if _, err := db.ExecContext(ctx, `
			CREATE TABLE IF NOT EXISTS `+tbl+` (
				id BIGSERIAL PRIMARY KEY,
				model TEXT,
				cost_usd NUMERIC(12,6),
				credits_charged BIGINT,
				ts TIMESTAMPTZ NOT NULL DEFAULT now()
			)`); err != nil {
			t.Fatalf("create %s: %v", tbl, err)
		}
	}
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM session_turns_hot WHERE model LIKE 'dq-gap-probe-%'`)
		_, _ = db.ExecContext(ctx, `DELETE FROM session_turns WHERE model LIKE 'dq-gap-probe-%'`)
	}()

	ins := `INSERT INTO %s (model, cost_usd, credits_charged, ts) VALUES ($1, $2, $3, now() - interval '1 hour')`
	// ① cost>0 且 credits 为 NULL ⇒ 「没写扣减字段」，**不该**算漏计
	if _, err := db.ExecContext(ctx, fmt.Sprintf(ins, "session_turns_hot"),
		"dq-gap-probe-null", 1.5, nil); err != nil {
		t.Fatalf("insert null-credits row: %v", err)
	}
	// ② cost>0 且 credits=0 ⇒ 真漏计，**该**计入
	if _, err := db.ExecContext(ctx, fmt.Sprintf(ins, "session_turns"),
		"dq-gap-probe-zero", 2.5, 0); err != nil {
		t.Fatalf("insert zero-credits row: %v", err)
	}
	// ③ cost>0 且 credits>0 ⇒ 正常已扣，不该计入
	if _, err := db.ExecContext(ctx, fmt.Sprintf(ins, "session_turns"),
		"dq-gap-probe-ok", 3.5, 7); err != nil {
		t.Fatalf("insert paid row: %v", err)
	}

	gapSQL := billingGapSQLForTest(t, dataQualityChecks())

	var count int64
	if err := db.QueryRowContext(ctx, gapSQL).Scan(&count); err != nil {
		t.Fatalf("run gap countSQL: %v\nSQL: %s", err, gapSQL)
	}
	if count != 1 {
		t.Fatalf("计费缺口计数 = %d，期望 1——只有「credits_charged 有值却是 0」那行算漏计；"+
			"把 NULL 当 0 会算成 2（NULL 那行被误计）", count)
	}
}
