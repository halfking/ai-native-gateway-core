package streaming

import (
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/internal/ir"
)

// ★ 2026-12-07 211「用户报限速」事故轮的补测（契约 J）。
//
// ★ 为什么需要这条（★ 一条必须写下来的覆盖缺口 ★）：
// 契约 H 用**硬编码字符串**驱动 guard（"已处理完毕。"），只验「guard 收到
// 正文时的行为正确」；契约 I 是**源码扫描**，只验 handler.go 的 Observe 调用
// 用的是 streamAnswerTextForLoopGuard（正文）而不是 streamTextContentForIntegrity
// （含 reasoning 的审计文本）。
//
// ★ ⇒ 这两条之间有一道**断裂的链**：capture 是否真的把**正文**（且只有正文）
//   喂给了 guard。
//   ⇒ 实测证据：把 domains/hooks/audit/stream.go 里的
//     `sc.appendAnswer(chunk.Delta.Content)` 撤掉（★ 即缺陷 A 的原形态 ★），
//     ★ **audit 侧 4 条契约精确翻红、但 streaming 侧契约 H 与 I 全绿** ★
//   ⇒ 原因：契约 H 不经过 capture（喂硬编码串）、契约 I 只扫源码不跑数据。
//   ⇒ ⇒ 「capture → guard」这一段**没有任何门覆盖**。
//
// ★ 本测试就是补这一段：真实 capture → AnswerContentSnapshot → guard。
//   ⇒ 撤掉 appendAnswer ⇒ 本测试立即翻红（★门有牙 ★）。

// captureReasoningThenAnswer 造一个真实 capture：先吐一段 reasoning、
// 再吐同一段正文。★ 每轮 reasoning 不同、正文逐字相同 —— 这正是 211 上
// 真复读会话的形态（completion_tokens 连续多轮恒定、reasoning 每轮不同）。
func captureReasoningThenAnswer(reasoning, answer string) *audit.StreamCapture {
	sc := audit.NewStreamCapture()
	sc.ObserveChunk(&ir.StreamChunk{
		Type:  ir.ChunkTypeDelta,
		Delta: &ir.StreamDelta{ReasoningContent: reasoning},
	})
	sc.ObserveChunk(&ir.StreamChunk{
		Type:  ir.ChunkTypeDelta,
		Delta: &ir.StreamDelta{Content: answer},
	})
	return sc
}

// TestLoopGuardFastLaneOverRealCapture 钉契约 J（capture → guard 端到端）：
//
// 真实形态（211 实测）：模型连续多轮回复**逐字相同**，但每轮 reasoning 不同。
// ⇒ 若 capture 把 reasoning 混进指纹 ⇒指纹每轮都不同 ⇒ 快道永久失效
//
//	⇒ 真复读反而抓不住（★ 这就是缺陷 A ★）。
//
// ⇒ 本测试把**真实 capture** 接进 guard，断言快道仍能识别复读。
func TestLoopGuardFastLaneOverRealCapture(t *testing.T) {
	withLoopGuardSettings(t, map[string]int{
		loopGuardFlatDeltaKey:     512,
		loopGuardEntryProgressKey: 512,
		loopGuardTripTurnsKey:     200,
	})
	g := newTestLoopGuard()
	base := time.Date(2026, 12, 7, 3, 0, 0, 0, time.UTC)

	const sess = "gw_real_capture_repeat"
	prompt := 200000
	reasonings := []string{
		"先看看这次请求带了什么头。",
		"再看一眼响应里的字段时间。",
		"换个角度，查一下上游的限流提示。",
		"也许问题在请求体的大小上。",
		"最后确认一下有没有重试标记。",
	}
	for i, r := range reasonings {
		g.Check(sess, prompt)
		prompt += 300 + 161

		// ★ 真实 capture → 正文口径 → guard（★ 不是硬编码串 ★）。
		sc := captureReasoningThenAnswer(r, "已处理完毕。")
		g.Observe(sess, prompt, 300, prompt, streamAnswerTextForLoopGuard(sc),
			base.Add(time.Duration(i+1)*20*time.Second))
	}

	// ★ 时序：第 5 轮 Observe 武装 dueAt = ts + 30s ⇒ 读 streak 必须落在
	//   该窗口**之内**（否则 Check 走探针放行分支、不返回 streak）。
	g.at(base.Add(101 * time.Second))
	lr := g.Check(sess, prompt)
	if lr.Verdict == LoopAllow {
		t.Fatalf("真实 capture 形态下快道应已武装退避窗，verdict=%v", lr.Verdict)
	}
	if lr.RepeatStreak < 5 {
		t.Fatalf("ReplyStreak=%d，期望 >=5（★ 正文逐字相同 ⇒ 快道必须识别为复读 ★）"+
			"—— 若此处为 1，说明 capture 把 reasoning 混进了指纹（★ 缺陷 A 复现 ★）", lr.RepeatStreak)
	}
}

// TestLoopGuardRealCaptureExcludesReasoning 钉契约 J 的第二面（口径自证）：
//
// 同一批 capture，**断言正文面与审计面确实不同** ——
//
//	· AnswerContentSnapshot（喂 guard 的那份）⇒ 只有正文、无 reasoning
//	· TextContentSnapshot（审计面那份）      ⇒ 含 reasoning（审计需要区分段落）
//
// ⇒ 这条把「两个 getter 的口径差异」钉死：若哪天有人让两者等价，
//
//	审计面会丢 reasoning（审计回归）；若让两者都含 reasoning，
//	 守卫快道又会失效（缺陷 A 复现）。
func TestLoopGuardRealCaptureExcludesReasoning(t *testing.T) {
	sc := captureReasoningThenAnswer("这段思考不该进指纹。", "这段才是正文。")

	answer := streamAnswerTextForLoopGuard(sc)
	auditText := streamTextContentForIntegrity(sc)

	if !containsStr(answer, "这段才是正文。") {
		t.Fatalf("正文面丢了正文：%q", answer)
	}
	if containsStr(answer, "这段思考不该进指纹。") {
		t.Fatalf("正文面混进了 reasoning ⇒ 快道指纹每轮不同 ⇒ 缺陷 A 复现：%q", answer)
	}
	if !containsStr(auditText, "这段思考不该进指纹。") {
		t.Fatalf("审计面丢了 reasoning（审计面回归 —— 审计需要区分 reasoning 与正文）：%q", auditText)
	}
}

// containsStr 是本文件的小工具（避免与仓内其它 helper 重名冲突）。
func containsStr(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0)
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
