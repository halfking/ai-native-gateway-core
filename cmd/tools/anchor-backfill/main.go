// Command anchor-backfill 给 web-mobile 注释里的「无锚点 Go 行号引用」补上**可机器核验的锚**。
//
// ═══════════════════════════════════════════════════════════════════════════
// ★ 这道工具解决的是什么（★ 2026-12-01 双周审计轮立项）★★
//
//	★ `internal/lineanchorguard`（★ 行号锚门 ★）在尖端 `c8605936f2` 上的读数：
//	  ★ 引用 **2065** 条 · 可判定 **683** · ★ 不判 **1382**（★ 67% ★）
//	  ★ ⇒ ★ 门**三分之二**的覆盖面是「不判」★ ⇒ ★ 而「不判 ≠ 对」★
//
//	★★ **为什么不能靠人肉逐条订正（★ 沿 L175/L206 轮的教训 ★★）★★
//
//	★ L175 轮已判定：★ 「把行号订正到现行行号」只是**把债期从「上一次上游改动」
//	  推到「下一次上游改动」** ★ ⇒ ★ 而合并**天天**在上游发生 ⇒ ★ ⇒ 这笔债永远还不完 ★
//	★ ⇒ ★★ 所以本工具**不订正行号** ★★ ⇒ ★★ 它做的是**给引用补一个符号锚** ★★
//	  ⇒ ★ 符号**不随行号漂移** ⇒ ★ 补完之后这条引用**永久可判定** ★
//
// ═══════════════════════════════════════════════════════════════════════════
// ★ 四条路线（★ 全部「不猜」：★ 唯一命中才动手 ★）★★
//
//	★ **R1 形式化**：★ 注释里**已经写着**那个符号（★ 只是没加反引号 ★）⇒ ★ 只加反引号
//	  ⇒ ★★ **不引入任何新信息** ⇒ ★ 语义忠实度最高 ★★
//	  约束：★ 候选必须是「被引文件里的**定义级符号**」（★ 函数/方法/类型/常量/var/字段 ★）
//	         ＋ 形似 Go 标识符（★ 排除散文词 ★）＋ **唯一**命中 ★
//
//	★ **R2 端点锚**：★ 被引区间里有**唯一**的端点字面量（★ 且该端点在 Go 树里全局存在 ★）
//	  ⇒ ★ 端点命名的是**路由** ⇒ ★ 全局唯一 ⇒ ★ 忠实且有区分度 ★
//	  ⇒ ★ **只给注释里已经写着的那个端点加反引号**（★ 不追加新词 ★）
//
//	★ **R3 唯一区分度符号**：★ 被引区间里有**全文件只出现一次**、且是**定义级**的标识符
//	  ⇒ ★ **只给注释里已经写着的那个词加反引号**（★ 不追加新词 ★）
//	  ⇒ ★ 首版曾把符号**追加到句尾** ⇒ ★ 实测产出像
//	    `（funnel_cache.go:21-24，key = scope|model|window）。 `globalFunnelCache``
//	    ⇒ ★ **可读性代价明显** ⇒ ★ ⇒ ★ 改为只加反引号 ⇒ ★ **零语义增量** ★
//
//	★ **R4 路径补全**：★ 裸 basename（★ 如 `handler.go` ★ ⇒ ★ 仓里有 **11 个**同名 ★）
//	  ⇒ ★ 补成**仓内完整路径**（★ 唯一命中才补 ★）⇒ ★ **纯事实补全** ⇒ ★ 零风险 ★
//
// ═══════════════════════════════════════════════════════════════════════════
// ★ 安全设计（★ 每一处都对应一类「会把注释改坏」的风险 ★）★★
//
//	★ ① **只改注释内**（★ 不动字符串 ★）⇒ ★ 改字符串会动**测试标题** ⇒ ★ 行为变更 ★
//	★ ② **只加反引号/补全路径**（★ 不删字、不改字序、不追加新词 ★）⇒ ★ 注释语义不被扭曲 ★
//	★ ③ **唯一命中才动手**（★ 多候选 ⇒ 留给人工 ★）⇒ ★ 不猜 ★
//	★ ④ **只改「行号仍有效」的被引区间**（★ 死区间 ⇒ 那条是真债 ⇒ 交给人工重定位 ★）
//	★ ⑤ **幂等**（★ 重跑是 no-op ★）★
//	★ ⑥ **两阶段编排**：★ **先补路径 → 重扫 → 再补锚**（★ 门侧 `Judge` 首步是 `Resolve` ★
//	  ⇒ ★ 路径解不出来就**走不到锚判定** ★ ⇒ ★ 「先补锚后补路径」是**无效的** ★）★
//
// Usage:
//
//	go run ./cmd/tools/anchor-backfill              # ★ 只打印计划（★ 默认 dry-run ★）
//	go run ./cmd/tools/anchor-backfill --apply      # ★ 执行改写（★ 两阶段 ★）
//	go run ./cmd/tools/anchor-backfill --route=R4   # ★ 只跑某条路线 ★
//
// Exit codes:
//
//	0 — 成功
//	1 — 参数 / IO 错误
package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
)

func main() {
	apply := flag.Bool("apply", false, "执行改写（★ 不带此参数即为 dry-run ★）")
	route := flag.String("route", "", "只跑某条路线（★ R1 / R2 / R3 / R4 / R5 / R6 ★；★ 空 ＝ 全跑 ★）")
	flag.Parse()

	// ★ dry-run 模式下**不许落盘**（★ 阶段 ① 的结果也不能落 ★ ⇒ ★ 阶段 ② 看不到它 ★）。
	dryRunMode = !*apply

	// ★★★ **★ R5（★ 「唯一候选补锚」路线 ★）独立于两阶段编排 ★★★ ★★★
	//
	// ★ 而【为什么【必须独立】】★★：★ R1–R4 都是「**给注释里已有的词加反引号／补路径】」
	//   ⇒ ★ ⇒ **⇒ 而【R5 是【追加新词】】** ⇒ ★ ⇒ **⇒ 而【追加会改变行、★ 从而改变扫描结果】**
	// ⇒ ★ ⇒ **⇒ 所以【R5 必须是【自己扫、★ 自己落、★ 自己报】的一个独立动作】** ★
	//   ⇒ ★ ⇒ **⇒ 而【不能塞进两阶段】★**（★ 塞进去、★ 阶段② 的重扫会看到阶段① 的改动、★ 顺序就乱了 ★）★★
	if *route == "R5" {
		if err := runUniqueAnchorRoute(*apply); err != nil {
			fmt.Fprintf(os.Stderr, "anchor-backfill: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// ★★★ **★ R6（★ 「宽判据唯一候选补锚」路线 ★）独立于两阶段编排 ★★★ ★★★
	//
	// ★ 而【为什么【也要独立】】★★：★ 与 R5 同款理由（★ 追加新词会改变行、★ 从而改变扫描结果 ★）
	// ⇒ ★ ⇒ **⇒ 而【它【与 R5 的效果差异本身【就是读数】】⇒ ★ ⇒ **⇒ 所以【两条路线【都要自己扫、自己落】】** ★★
	if *route == "R6" {
		if err := runWideAnchorRoute(*apply); err != nil {
			fmt.Fprintf(os.Stderr, "anchor-backfill: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// ★★★ **★ R7（★ 「小写符号唯一候选补锚」路线 ★）独立于两阶段编排 ★★★ ★★★
	//
	// ★ 而【为什么【它【与 R6 分开】】】★★：★ R7 的候选筛选【多一条条件】——
	// ★ ★ ★那个符号【在前端那一行里【以裸词形态出现过】】 ★
	// ⇒ ★ ⇒ **⇒ 而【那正是 L317 轮实测出的【那 629 条】的形态】** ⇒ ★ ⇒ **⇒ 所以【R7 才够得着它们】** ★
	if *route == "R7" {
		if err := runLowerAnchorRoute(*apply); err != nil {
			fmt.Fprintf(os.Stderr, "anchor-backfill: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// ★★★ **★ R8（★ 「给裸词加反引号」路线 ★）独立于两阶段编排 ★★★ ★★★
	//
	// ★ 而【为什么【它【与 R7 分开】】★★：★ R7 是【追加一个新锚】、★ 而【R8 是【给【前端那一行里
	// ★ 本来就有的】那个裸词【加反引号】】** ⇒ ★ ⇒ **⇒ 而【那【不新增任何词】、★ 比 R7【更忠实】】**
	// ⇒ ★ ⇒ **⇒ 而【那正是 L311 轮 R1 那条路线【一直想做的事】、★ 而它【被一条启发式挡住了】】** ★
	if *route == "R8" {
		if err := runBareAnchorRoute(*apply); err != nil {
			fmt.Fprintf(os.Stderr, "anchor-backfill: %v\n", err)
			os.Exit(1)
		}
		return
	}

	plan, err := buildPlan(*route)
	if err != nil {
		fmt.Fprintf(os.Stderr, "anchor-backfill: %v\n", err)
		os.Exit(1)
	}
	if !*apply {
		fmt.Printf("★ 补锚计划 %d 处（★ dry-run：★ 未改任何文件 ★）\n", len(plan.Edits))
		for _, r := range sortedRoutes(plan) {
			fmt.Printf("  %-22s %d\n", r, plan.RouteCount[r])
		}
		for _, e := range plan.Edits {
			fmt.Printf("  %s:%d\t%s\t%s\t%s\n", e.File, e.Line, e.Route, e.Anchor, e.Note)
		}
		return
	}
	// ★ apply 模式：★ 阶段 ① 已由 `buildPlan` 落盘（★ 见 `buildPlan` 的注释 ★）⇒ ★
	// ★ 这里只需落盘阶段 ② 的编辑（★ 且**只落盘属于阶段 ② 的** ★）。
	n, skipped, err := applyPlan(plan)
	if err != nil {
		fmt.Fprintf(os.Stderr, "anchor-backfill: %v\n", err)
		os.Exit(1)
	}
	// ★★★ **总数 ＝ 阶段①（★ 已在 buildPlan 里落盘 ★）＋ 阶段②（★ 刚落 ★）★★★ ★★★
	//   ★ ★ **只报阶段② 的数 ⇒ 会打印「已改写 0 处」而实际落地了 199 处** ⇒ ★
	//   ★ ★★ **那与本轮修掉的「静默失败」是同款误导 ⇒ ★ 必须报总数** ★★
	total := plan.Applied + n
	skippedTotal := plan.Skipped + skipped
	fmt.Printf("★ 已改写 %d 处（★ 两阶段计划合计 %d 处 ★｜★ 阶段① %d ＋ 阶段② %d ★）\n",
		total, plan.Planned, plan.Applied, n)
	// ★★★ **★ 静默失败必须变响（本轮修的真缺陷的收口）★★★ ★★★
	//
	//	★ 首版这里只打印「已改写 N 处」⇒ ★ ★ R4 的 199 条计划被**全部静默跳过**时，
	//	  ★ **它打印「已改写 0 处」却 exit 0** ⇒ ★★ **「计划没落地」这件事没有任何信号** ★★
	//	★ ⇒ ★ ★ ⇒ ★ **现在：★ 计划数与落地数对照 + 跳过数显式回报 + 全跳过即报错退出** ★★
	if skippedTotal > 0 {
		fmt.Fprintf(os.Stderr,
			"⚠ anchor-backfill: ★ 有 %d 条计划**没能落盘**（★ 原文已变 or 位置漂移 ★）⇒ ★ 请复核 ★\n",
			skippedTotal)
	}
	if plan.Planned > 0 && total == 0 && skippedTotal > 0 {
		fmt.Fprintf(os.Stderr,
			"⚠ anchor-backfill: ★ 计划 %d 处、落地 0 处 ⇒ ★★ **必有静默跳过** ★★ ⇒ ★ **拒绝以「成功」收场** ★\n",
			plan.Planned)
		os.Exit(2)
	}
}

// sortedRoutes 按路线名排序返回（★ 让输出稳定 ★）。
func sortedRoutes(plan *Plan) []string {
	out := make([]string, 0, len(plan.RouteCount))
	for k := range plan.RouteCount {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
