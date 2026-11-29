package streaming

import (
	"os"
	"strings"
	"testing"
)

// ─────────────────────────────────────────────────────────────────────────────
// 12h 审计轮（2026-11-30）N-1 / N-2 判据
//
// ★ N-1（资金级）：A-2 收口把「分层计费栈完成侧观察」搬到了 maas 链**之外**，
//
//	但那块**没有** shouldChargeUsage 守卫（maas 链里有）⇒ 空响应
//	（error_kind=empty_response，业务侧自陈 "to prevent billing"）与零用量
//	请求，被 EstimateRequestCostCreditsFromBody 的 **10 积分地板**计进
//	分层栈配额 / 增值包库存 ⇒ 原本**故意不计费**的请求被计费。
//
// ★ N-2（量纲）：兜底值用**请求期猜测**（max_tokens/缺省 2048 + 20% 余量
//
//	+ 10 积分地板）⇒ 实测 2.2×～16.7× 偏差，且 **maas 故障期计费反而放大**
//	（最坏时机最贵）。修法：兜底改用**已经在手的实际 token 用量**。
//
// ★ 判据纪律：每条断言都必须能在被测对象坏掉时变红。
//
//	① 结算块缺守卫 ⇒ 红；② 结算块回到预检口径兜底 ⇒ 红；
//	③ 兜底折算口径错（零用量非零 / 非零用量算 0 / 不取整）⇒ 红。
//
// ★ ★ 本轮自查发现并修正的**判据自身缺陷**（重要，先记在此处）：
//
//	上一版用锚点「分层计费栈完成侧观察」夹取结算块，而该短语在 **maas 链的
//	A-2 注释里也出现过一次**（"见下方「分层计费栈完成侧观察」）"）⇒ 夹取区间
//	把 maas 链整段（含 maas 链自己的 shouldChargeUsage 守卫）罩了进去 ⇒
//	**「结算块缺守卫」这条判据恒绿无牙**：把结算块的守卫删掉，判据照样绿。
//	（已用变异复现确认：删掉结算块守卫后判据仍为绿。）
//	⇒ 本版：① 起点锚换成**块头框线注释**（仓内唯一）；② 判据抽成纯函数，
//	可被变异臂直接驱动；③ 新增**变异自证臂**（判据对坏掉的形态必须报红）；
//	④ 新增**夹取过宽的反向护栏**（区间里出现第二个守卫调用即判红）。
// ─────────────────────────────────────────────────────────────────────────────

const (
	// settlementBlockHeadAnchor 是「分层计费栈完成侧观察」结算块的**块头注释**
	// （带 ── 框线）。★ 必须带框线：不含框线的短语在 maas 链的 A-2 注释里
	// 也会出现 ⇒ 会把 maas 链罩进夹取区间 ⇒ 判据恒绿无牙。
	settlementBlockHeadAnchor = "── 分层计费栈完成侧观察"

	// settlementBlockTailAnchor 是结算块之后必然出现的第一条语句（仓内唯一）。
	settlementBlockTailAnchor = "dl.PromptTokens = reqLog.PromptTokens"

	// settleGuardCall 是结算块守卫调用的实参前缀（用于变异臂定位）。
	settleGuardCall = "shouldChargeUsage(reqLog.Success"
)

// tieredSettlementBlock 取出 handler.go 里的「分层计费栈完成侧观察」结算块。
//
// ★ 为什么用两个锚点夹取而不是整文件 contains：整文件 contains 会把
//
//	**预检侧**的 EstimateRequestCostCreditsFromBody 调用一起算进来 ⇒
//	判据恒绿（假红/假绿都出不来）。夹取的是**结算块本体**。
func tieredSettlementBlock(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("handler.go")
	if err != nil {
		t.Fatalf("读 handler.go 失败：%v", err)
	}
	src := string(raw)
	start := strings.Index(src, settlementBlockHeadAnchor)
	if start < 0 {
		t.Fatal("handler.go 里找不到结算块块头锚点「── 分层计费栈完成侧观察」⇒ " +
			"结算块被移走/改名，判据失效")
	}
	// ★ 起点锚必须**唯一**：出现两次说明块头注释被复制到了别处 ⇒ 夹取会失准。
	if strings.Index(src[start+1:], settlementBlockHeadAnchor) >= 0 {
		t.Fatal("结算块块头锚点出现多次 ⇒ 夹取区间会失准（判据可能恒绿）")
	}
	end := strings.Index(src[start:], settlementBlockTailAnchor)
	if end < 0 {
		t.Fatal("结算块尾部锚点「dl.PromptTokens = reqLog.PromptTokens」找不到 ⇒ 判据失效")
	}
	return src[start : start+end]
}

// settlementBlockViolations 是判据本体（**纯函数** ⇒ 可被变异臂直接驱动）。
//
// 返回空切片 = 结算块形态合规；返回非空 = 违规原因。
func settlementBlockViolations(block string) []string {
	var v []string

	// ⓪ 夹取区间自身的形状护栏：区间里**只能有一个**守卫调用。
	// 出现第二个 ⇒ 夹取把 maas 链也罩进来了（这正是上一版恒绿无牙的成因）。
	if n := strings.Count(block, "shouldChargeUsage("); n != 1 {
		v = append(v, "结算块区间内 shouldChargeUsage 调用数 = "+itoa(n)+
			"，期望恰好 1（多于 1 说明夹取罩到了 maas 链 ⇒ 判据会恒绿无牙）")
	}

	// ① N-1：结算块必须带 shouldChargeUsage 守卫，且实参与 maas 链同款。
	if !strings.Contains(block, settleGuardCall) {
		v = append(v, "N-1：结算块缺 shouldChargeUsage 守卫 ⇒ 空响应/零用量请求"+
			"会被预检口径的 10 积分地板计进配额/库存 ⇒ 原本「故意不计费」的请求被计费")
	}

	// ② N-2：结算兜底不得回退到预检口径。
	if strings.Contains(block, "EstimateRequestCostCreditsFromBody(") {
		v = append(v, "N-2：结算兜底又用回 EstimateRequestCostCreditsFromBody ⇒ "+
			"那是**预检**口径（猜 max_tokens/缺省 2048 + 20% 余量 + 10 积分地板）⇒ "+
			"零用量请求被算成 10 积分、真实用量放大 2.2×～16.7×，"+
			"且 maas 故障期计费反而放大")
	}

	// ③ N-2：结算兜底必须走实际用量折算。
	if !strings.Contains(block, "estimateCreditsFromActualUsage(") {
		v = append(v, "N-2：结算兜底没有走 estimateCreditsFromActualUsage（实际用量折算）⇒ N-2 未闭合")
	}

	return v
}

// itoa 是本文件内的最小整数转字符串（避免为一个判据引入 strconv 依赖噪音）。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// TestTieredSettlementNoViolations —— 结算块形态必须合规（N-1 + N-2）。
func TestTieredSettlementNoViolations(t *testing.T) {
	v := settlementBlockViolations(tieredSettlementBlock(t))
	if len(v) > 0 {
		for _, s := range v {
			t.Error(s)
		}
		t.Fatal("分层计费结算块形态不合规（见上方违规项）")
	}
}

// TestTieredSettlementCriterionHasTeeth —— ★ 判据自证：判据必须对
// **坏掉的结算块**报红，否则它只是一句断言装饰。
//
// ★ 这条判据是本轮自查补上的：上一版判据对「结算块守卫被移除」**恒绿**
// （因为夹取区间罩住了 maas 链的守卫）⇒ 本臂把那个真实回归形态固化成红灯。
func TestTieredSettlementCriterionHasTeeth(t *testing.T) {
	real := tieredSettlementBlock(t)

	mutants := []struct {
		name   string
		mutate func(string) string
		want   string
	}{
		{
			name: "结算块守卫被移除（N-1 回归）",
			mutate: func(s string) string {
				return strings.Replace(s, settleGuardCall, "guardRemoved(reqLog.Success", 1)
			},
			want: "N-1",
		},
		{
			name: "结算兜底退回预检口径（N-2 回归）",
			mutate: func(s string) string {
				return strings.Replace(s, "estimateCreditsFromActualUsage(", "EstimateRequestCostCreditsFromBody(", 1)
			},
			want: "N-2",
		},
		{
			name: "结算兜底不再按实际用量折算（N-2 回归）",
			mutate: func(s string) string {
				return strings.Replace(s, "estimateCreditsFromActualUsage(", "someOtherFallback(", 1)
			},
			want: "N-2",
		},
	}

	for _, m := range mutants {
		t.Run(m.name, func(t *testing.T) {
			mutated := m.mutate(real)
			if mutated == real {
				t.Fatalf("★ 变异无效：判据根本没改到源码形态 ⇒ 该变异臂是空转，" +
					"判据对它天然恒绿（等于没测）")
			}
			v := settlementBlockViolations(mutated)
			if len(v) == 0 {
				t.Fatalf("★ 判据没有牙：结算块已被变异破坏（%s），判据却报绿", m.name)
			}
			found := false
			for _, s := range v {
				if strings.Contains(s, m.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("判据报红了，但没有指出 %s 这一类：%v", m.want, v)
			}
		})
	}
}

// TestEstimateCreditsFromActualUsage —— N-2 的折算口径（纯函数判据）。
func TestEstimateCreditsFromActualUsage(t *testing.T) {
	cases := []struct {
		name                        string
		prompt, completion, cacheRd int
		cacheWr                     int
		want                        int64
	}{
		// 零用量 ⇒ 零（★ 这是 N-1 的要害：地板绝不能带进结算）
		{name: "零用量", want: 0},
		{name: "全部为零", prompt: 0, completion: 0, cacheRd: 0, cacheWr: 0, want: 0},
		// 非零 ⇒ 至少 1（向上取整，与 maas CalcCreditsMultimodal 同语义）
		{name: "单 token", prompt: 1, want: 1},
		// 100 万 token ⇒ 10000 积分（费率 10000/百万）
		{name: "一百万输入", prompt: 1_000_000, want: 10_000},
		// 输入 + 输出 + 缓存读写都计入
		{name: "四项相加", prompt: 1_000_000, completion: 1_000_000, cacheRd: 1_000_000, cacheWr: 1_000_000, want: 40_000},
		// 向上取整：1_000_001 token ⇒ 10000.00001 ⇒ 10001
		{name: "向上取整", prompt: 1_000_001, want: 10_001},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := estimateCreditsFromActualUsage(c.prompt, c.completion, c.cacheRd, c.cacheWr)
			if got != c.want {
				t.Fatalf("estimateCreditsFromActualUsage(%d,%d,%d,%d) = %d，期望 %d",
					c.prompt, c.completion, c.cacheRd, c.cacheWr, got, c.want)
			}
		})
	}
}

// TestEstimateFromBodyFloorIsPrecheckOnly —— 地板只属于预检口径。
//
// ★ 判据的价值：把「10 积分地板」这个常量与**预检**绑在一起、并在结算口径里
//
//	钉住它**不存在** ⇒ 日后有人把地板复制进结算路径时，这条判据能提醒。
func TestEstimateFromBodyFloorIsPrecheckOnly(t *testing.T) {
	// 预检口径：地板仍在（防止免费调用绕过预检）。
	if minEstimatedCredits != 10 {
		t.Fatalf("预检地板常量 = %d，期望 10（防止免费调用绕过预检）", minEstimatedCredits)
	}
	// 结算口径：零用量必须折算出 0（地板不得渗入）。
	if got := estimateCreditsFromActualUsage(0, 0, 0, 0); got != 0 {
		t.Fatalf("结算口径零用量折算出 %d，期望 0 ⇒ 预检地板渗进了结算路径", got)
	}
}
