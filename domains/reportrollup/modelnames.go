// modelnames.go —— 模型过滤值的「canonical 名 ↔ raw 名」互认（2026-11-16 审计轮）。
//
// 背景：同一个「模型」在两套口径里是**两个字符串**。
//
//	路由页（/routing-v2?tab=resolve）的模型选择器发的是 **canonical 名**
//	（minimax-m2.5，来自 models_canonical.canonical_name）；
//	对账快照的维度是 **raw_model_name**
//	（MiniMax-M2.5 / minimax-m2.5 / auto/minimax-m2.5，来自 model_offers）。
//
// 两者字面不等 ⇒ 直接把 canonical 名塞进 raw_model_name 的等值过滤，
// 结果是「选了模型却一行都没有」。真库实测（2026-11-16，211，daily_grain
// 2026-11-10~11-15 的 356 个有请求的 raw 名）：
//
//	字面等于某个 canonical 名（lower() 折叠，与本文件的比较口径一致）= 296 个
//	字面不等于任何 canonical 名                              = 60 个
//	  ⇒ 这 60 个承载 17,559 笔 = 全量 123,367 的 14.23% 会被「按 canonical 过滤」漏掉
//	能解析到 canonical id（三条路径任一命中）                = 355 个
//	完全无 canonical 归属                                     = 1 个
//	  = claude-3-7-sonnet-20250219（220 笔）
//
// ⇒ 只按 canonical 过滤会把 14.23% 的流量藏起来。
//
// 所以过滤前必须**展开**成 raw 名集合：给定名字 → 找到它所属的 canonical
// → 取该 canonical 的全部 raw 名（model_offers 的字面形态 +
// model_aliases 的小写别名）。集合里始终包含原值本身，
// ⇒ 目录外的 raw 名（`<unknown>`）依然能被精确筛中，一行都不丢。
package reportrollup

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// resolveModelCanonicalSQL 把一个模型名解析成它所属的 canonical id。
//
// 三条解析路径各覆盖一类名字：
//  1. canonical 名本身（minimax-m2.5）；
//  2. raw 名（MiniMax-M2.5 / auto/minimax-m2.5）——model_offers 存着
//     每个 raw 名归属的 canonical；
//  3. 别名（minimax_m2_5 / minimax-m2-5）——model_aliases 是小写键。
//
// 比较一律用 lower()：canonical_name 与 alias raw_name 在库里的字面形态
// 不统一（目录里 canonical 多为小写，别名键恒小写，而 raw 名大小写混用），
// 不折叠大小写会把同一个模型拆成两半。
//
// ★ 2026-11-30 12h 审计轮 F6：三条路径用 UNION ALL 汇到一起再 LIMIT 1，
//
//	**没有 ORDER BY** ⇒ 「一个 raw 名绑到多个 canonical」时选中哪一个
//	取决于计划 ⇒ 导出与分页（两个 HTTP 请求）可能各自选中不同家族 ⇒ 本轮
//	要立的「两读面一致」不变量可复发。修法：ORDER BY canonical_id ⇒ 确定性。
const resolveModelCanonicalSQL = `
WITH target AS (
    SELECT mc.id AS canonical_id
      FROM models_canonical mc
     WHERE lower(mc.canonical_name) = lower($1)
    UNION ALL
    SELECT mo.canonical_id
      FROM model_offers mo
     WHERE lower(mo.raw_model_name) = lower($1)
       AND mo.canonical_id IS NOT NULL
    UNION ALL
    SELECT ma.canonical_id
      FROM model_aliases ma
     WHERE lower(ma.raw_name) = lower($1)
       AND ma.status = 'active'
    ORDER BY canonical_id
    LIMIT 1
)
SELECT DISTINCT mo.raw_model_name
  FROM model_offers mo
 WHERE mo.canonical_id IN (SELECT canonical_id FROM target)
UNION
SELECT ma.raw_name
  FROM model_aliases ma
 WHERE ma.canonical_id IN (SELECT canonical_id FROM target)
   AND ma.status = 'active'
UNION
-- ★ 2026-11-30 12h 审计轮 F1：把该家族的 **canonical 名本身**也放进展开集合。
--
--   缺口：request_metrics.outbound_model = COALESCE(canonical_name, raw_name)
--   ⇒ canonical 名只存在于 outbound 列的行，**只能**靠 outbound 臂命中。
--   旧展开集合只含 model_offers 的 raw 名与 model_aliases 的别名 ⇒ 用户输
--   **raw 名**时该家族不在集合内 ⇒ outbound 臂形同虚设 ⇒ 那些行丢失。
--   真库实测（同一家族）：输 canonical 名命中 2 行、输 raw 名只命中 1 行。
--
--   修法：第三支取 models_canonical.canonical_name ⇒ 展开集合恒含该家族
--   的 canonical 名 ⇒ 两条臂都能命中它。口径与 admin 侧
--   （admin/model_normalize.go 的 add(canon)）一致。
SELECT mc.canonical_name
  FROM models_canonical mc
 WHERE mc.id IN (SELECT canonical_id FROM target)
`

// ResolveModelRawNames 把用户给的模型名展开成一组 raw_model_name。
//
// 返回值**始终包含入参本身**（原样），所以：
//   - 目录外的 raw 名（`<unknown>`、provider 私有的 raw 名）照常精确命中；
//   - canonical 名则命中整个家族。
//
// 查不到 canonical（名字不属于任何目录条目）时只返回原值 ⇒ 过滤退化成
// 精确匹配，行为与展开前一致（不会因为目录缺项把用户筛空）。
//
// 失败时返回 error，调用方**必须**降级成「只用原值精确匹配」而不是把过滤
// 悄悄丢掉——丢掉过滤会让页面显示全量数据，用户以为筛过了。
func ResolveModelRawNames(ctx context.Context, q Querier, name string) ([]string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, nil
	}
	out := map[string]bool{trimmed: true}
	rows, err := q.Query(ctx, resolveModelCanonicalSQL, trimmed)
	if err != nil {
		return nil, fmt.Errorf("resolve model names: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, fmt.Errorf("scan model name: %w", err)
		}
		if raw != "" {
			out[raw] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(out))
	for raw := range out {
		names = append(names, raw)
	}
	sort.Strings(names)
	return names, nil
}

// resolveModelRawNamesSafe expands a model name **without poisoning the
// caller's transaction**.
//
// The expansion reads three catalog tables (models_canonical / model_offers /
// model_aliases). When one of them is missing, PostgreSQL answers 42P01 and
// marks the whole transaction aborted — every later statement then fails with
// 25P02 ("current transaction is aborted"). A plain call would therefore turn
// the documented degradation ("expansion failure ⇒ fall back to the exact
// name") into "the whole report answers 500": the fallback never runs because
// the transaction is already dead.
//
// A pgx transaction exposes pseudo-nested transactions backed by savepoints:
// Begin issues "SAVEPOINT sp_N" and rolling one back issues "ROLLBACK TO
// SAVEPOINT sp_N", which restores the outer transaction (verified against
// PostgreSQL 17: a failed statement inside the savepoint followed by
// ROLLBACK TO SAVEPOINT leaves the transaction usable, also in a READ ONLY
// transaction). Running the expansion inside such a savepoint keeps the
// degradation honest: the report still answers, with the unexpanded name.
//
// Queriers that are not transactions (a pool, a bare connection) have no
// aborted-transaction state to protect, so they expand directly.
func resolveModelRawNamesSafe(ctx context.Context, q Querier, name string) ([]string, error) {
	tx, ok := q.(pgx.Tx)
	if !ok {
		return ResolveModelRawNames(ctx, q, name)
	}
	nested, err := tx.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin model name expansion: %w", err)
	}
	names, err := ResolveModelRawNames(ctx, nested, name)
	if err != nil {
		// Rolling back to the savepoint clears the aborted state; the outer
		// transaction stays usable and the caller degrades to the exact name.
		_ = nested.Rollback(ctx)
		return nil, err
	}
	if err := nested.Commit(ctx); err != nil {
		_ = nested.Rollback(ctx)
		return nil, fmt.Errorf("release model name expansion: %w", err)
	}
	return names, nil
}

// expandModelFilter widens a user-typed model name into the raw-name set of
// its canonical family (see modelnames.go).
//
// One request must expand **once**: every read face of that request (the full
// report, the person page, the daily detail page) has to answer with the same
// rows for the same filter. Expanding only inside the report builder leaves
// the other faces with the unexpanded name, and the export stops matching the
// page (2026-11-30 真库实测：同一筛选，全量导出 0 行 / 分页 1 行).
//
// The expansion is idempotent: a filter that already carries ModelNames (the
// caller knows the raw names) is returned unchanged.
func expandModelFilter(ctx context.Context, q Querier, filter GrainFilter) GrainFilter {
	if filter.Model == "" || len(filter.ModelNames) > 0 {
		return filter
	}
	names, err := resolveModelRawNamesSafe(ctx, q, filter.Model)
	if err != nil {
		slog.Warn("report rollup: model name expansion failed, falling back to exact match",
			"model", filter.Model, "error", err)
		return filter
	}
	if len(names) == 0 {
		return filter
	}
	filter.ModelNames = names
	return filter
}
