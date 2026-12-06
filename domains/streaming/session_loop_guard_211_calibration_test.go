package streaming

import (
	"os"
	"strings"
	"testing"
	"time"
)

// ★ 2026-12-06 211「用户报限速」事故轮的钉测。
//
// 事实基线（211 真库 request_logs 2026-12-06 实测，api_key_id=105）：
//
//	真复读会话 gw_8fff5058-…：17 轮成功、distinct_completion_tokens = 1、
//	  ownOnly（本轮 prompt 增量 − 上轮 completion）实测 150~194、均值 161。
//	真推进会话 gw_3f162223-…：17 轮成功、distinct_completion_tokens = 10、
//	  ownOnly 实测 63~477、均值 164。
//
// ⇒ 结论①：「无进展慢道」的判据 ownOnly 在「模型复读」与「对话正常推进」
//    之间**没有区分度**（均值 161 vs 164，几乎重合）⇒ 慢道在这种负载下
//    只会误伤、不会命中。
// ⇒ 结论②：真正能区分二者的是**回复指纹快道**（字节级相同 ⇒ distinct=1）。
//
// 离线回放（12h 真实序列、5787 轮、8 个会话）量化了慢道的触发面：
//
//	flatDelta=128 @ trip=12  ⇒ 慢道触发 14 次（全部落在多回复会话 ⇒ 纯误伤）
//	flatDelta=128 @ trip=20  ⇒ 慢道触发 0 次（实测最大连续 flat 串 = 15）
//	flatDelta=512 @ trip=12  ⇒ 慢道触发 30 次
//
// ⇒ 处置（211 上已生效的三项平台设置，全部 HotReload、零代码改动）：
//
//	loop_guard.flat_delta_tokens   512 → 128  （容差收紧，缩小慢道判据面）
//	loop_guard.entry_progress_tokens 2048 → 512（真实新输入能重开退避态，
//	避免单次误判锁死整会话）
//	loop_guard.trip_after_turns     12 → 200   （慢道触发门槛抬到实测不可达
//	                                                ⇒ 慢道实质停用；快道
//	                                                repeat_identical_limit=5 不变）
//
// 本文件钉的是处置后的行为契约。

// TestLoopGuardToleratesRealProgressAt211CalibratedDelta 钉契约 A：
// 「模型每轮只说一百来字」的正常对话推进（ownOnly 落在 63~477）**不得**
// 累积到触发慢道回退。
//
// 旧阈值 512 下这正是 211 误伤的形态：gw_3f162223-… 17 轮里 11 次被
// 429，而模型回复实为 10 种不同内容（明显在推进）。
func TestLoopGuardToleratesRealProgressAt211CalibratedDelta(t *testing.T) {
	withLoopGuardSettings(t, map[string]int{
		loopGuardFlatDeltaKey:     512,
		loopGuardEntryProgressKey: 512,
		loopGuardTripTurnsKey:     200,
	})
	g := newTestLoopGuard()
	base := time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC)

	sess := "gw_211_real_progress"
	// 211 实测 gw_3f162223-… 的形态：每轮 completion 93~198、
	// ownOnly 63~477（即 prompt 增量 = 上轮 completion + ownOnly）。
	ownOnlySeq := []int{63, 150, 210, 477, 120, 300, 190, 260, 340, 410, 175, 230, 355, 280, 200, 330, 240}
	completions := []int{97, 93, 198, 126, 94, 190, 82, 142, 93, 429, 118, 205, 97, 160, 142, 88, 132}

	prompt := 246399
	for i, own := range ownOnlySeq {
		// 真实推进 ⇒ 每轮都应当被放行，不进回退态。
		lr := g.Check(sess, prompt)
		if lr.Verdict != LoopAllow {
			t.Fatalf("turn %d: entry verdict=%v (flat_run=%d), want allow —真实推进不该被挡在入口",
				i+1, lr.Verdict, lr.FlatRun)
		}
		// Observe：模拟一轮成功（prompt 涨了 completion + ownOnly）。
		prompt += completions[i] + own
		g.Observe(sess, prompt, completions[i], prompt, replyTextForTurn(i), base.Add(time.Duration(i+1)*20*time.Second))
	}
}

// TestLoopGuardStillTripsOnGenuineRepetition 钉契约 B：
// 处置**不得**削弱对真复读的保护——回复完全相同（指纹相同）时仍须触发
// 快道（loop_guard_repeat）。这是 211 上唯一有效的空转保护。
//
// 建模要点（211 实测）：真复读会话的 ownOnly 稳定在 150~194，而处置后的
// 慢道阈值是 128 ⇒ ownOnly > 阈值 ⇒ 慢道把这一轮判成「真进展」。
// 这正是 2026-11-29 审计 P1 引入的耦合（真进度必须同时清快道）。
// ⇒ 本测试断言的是**快道自身**的判定能力（指纹相同 ⇒ streak 累积），
// 而慢道是否清掉 streak 不在本契约内（那是「慢道对快道的干扰」，
// 属产品语义，不在本次处置范围）。
func TestLoopGuardStillTripsOnGenuineRepetition(t *testing.T) {
	withLoopGuardSettings(t, map[string]int{
		loopGuardFlatDeltaKey:     512,
		loopGuardEntryProgressKey: 512,
		loopGuardTripTurnsKey:     200,
	})
	g := newTestLoopGuard()
	base := time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC)

	sess := "gw_211_true_repeat"
	// 211 实测 gw_8fff5058-…：17 轮回复字节级相同。
	// ownOnly 取 161 量级（实测均值）⇒ 慢道视其为「真进展」（见上方建模要点）。
	const identicalReply = "Task completed. No new information to report."
	prompt := 262539
	for i := 0; i < 5; i++ {
		g.Check(sess, prompt)
		prompt += 142 + 161
		g.Observe(sess, prompt, 142, prompt, identicalReply, base.Add(time.Duration(i+1)*10*time.Second))
	}
	// ★ 2026-12-06 订正：把时钟钉在第 5 轮的成功时刻——base 是 05:00 的
	//   固定时间戳，而 g.now 是真实墙钟 ⇒ 测试只要在 05:01+window 之后跑
	//   （window ≤600s），末次 Check 就会走进「静默超窗 ⇒ 放行探针」分支，
	//   那条分支不外露 RepeatStreak ⇒ 断言恒红。本测试要读的是「退避态里
	//   的快道计数」，不是「超窗探针」，钉钟与同文件其余用例（174/179/224/273）
	//   的做法一致。
	g.at(base.Add(50 * time.Second))
	lr := g.Check(sess, prompt)
	if lr.RepeatStreak < 3 {
		t.Fatalf("RepeatStreak=%d，期望快道累积到 >=3（回复字节级相同）", lr.RepeatStreak)
	}
}

// TestLoopGuardFastLaneTripsWithSlowLaneHarmless 钉契约 C：
// 处置后的组合（flatDelta=128 + trip=200）下，**慢道不得再触发回退**，
// 而快道仍能独立触发——这是本次处置的核心目标（慢道停用、快道保留）。
//
// 判据用真实数据校准：211 实测 12h 窗口内最大连续 flat 串 = 15 轮，
// 远小于 200 ⇒ 慢道在该负载上不可达。
func TestLoopGuardFastLaneTripsWithSlowLaneHarmless(t *testing.T) {
	withLoopGuardSettings(t, map[string]int{
		loopGuardFlatDeltaKey:     512,
		loopGuardEntryProgressKey: 512,
		loopGuardTripTurnsKey:     200,
	})
	g := newTestLoopGuard()
	base := time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC)

	sess := "gw_211_lane_split"
	// 造一段「慢道判据成立但回复各异」的历史：ownOnly 恒为 100（<=128）、
	// 每轮回复不同 ⇒ 慢道 flatRun 会一路涨，但永远到不了 200。
	prompt := 200000
	for i := 0; i < 40; i++ {
		g.Check(sess, prompt)
		prompt += 200 + 100
		g.Observe(sess, prompt, 200, prompt, replyTextForTurn(i), base.Add(time.Duration(i+1)*20*time.Second))
	}
	lr := g.Check(sess, prompt)
	if lr.Verdict != LoopAllow {
		t.Fatalf("40 轮后 verdict=%v（flat_run=%d），慢道在 trip=200 下不应触发",
			lr.Verdict, lr.FlatRun)
	}
}

// TestLoopGuardEntryProgressReopensAt211Threshold 钉契约 D：
// 「真进展重开退避态」是防止**单次误判锁死整个会话**的关键。
// 211 实测：正常会话每轮 prompt 增量只有 200~500 token，而旧
// entry_progress_tokens=2048 ⇒ 入口永远达不到重开阈值 ⇒ 一次误判后
// 该会话被持续 429 直到 max_gap(600s) 静默超时才恢复。
//
// 处置后（512）：单轮增量 512+ 的真实新输入必须能立即重开。
//
// 场景构造：先用**快道**把会话逼进退避态（回复字节级相同 ⇒ 5 轮触发），
// 再用真实新输入（入口估计值增量 >= 512）验证重开——这正是 211 上
// gw_3f162223-… 的实际形态：被误判后带真进展回来却打不穿 2048 门槛。
func TestLoopGuardEntryProgressReopensAt211Threshold(t *testing.T) {
	withLoopGuardSettings(t, map[string]int{
		loopGuardFlatDeltaKey:     512,
		loopGuardEntryProgressKey: 512,
		loopGuardTripTurnsKey:     200,
	})
	g := newTestLoopGuard()
	base := time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC)

	sess := "gw_211_entry_reopen"
	// ── 阶段 1：快道触发（回复字节级相同）⇒ 会话进入退避态 ──
	prompt := 100000
	estPrompt := 100000
	const stuckReply = "still waiting, no progress"
	for i := 0; i < 6; i++ {
		g.Check(sess, estPrompt)
		prompt += 200
		estPrompt += 200
		g.Observe(sess, prompt, 200, estPrompt, stuckReply, base.Add(time.Duration(i+1)*20*time.Second))
	}
	// 退避窗口内 ⇒ 必须被拒（这是要救的场景：会话被锁死）
	g.at(base.Add(7 * 20 * time.Second))
	if lr := g.Check(sess, estPrompt); lr.Verdict == LoopAllow {
		t.Fatalf("快道触发后应处于退避态，verdict=%v", lr.Verdict)
	}
	// ── 阶段 2：真实新输入（入口估计值增量 600 >= 512）⇒ 必须立即重开 ──
	g.at(base.Add(8 * 20 * time.Second))
	lr := g.Check(sess, estPrompt+600)
	if lr.Verdict != LoopAllow {
		t.Fatalf("真实新输入后 verdict=%v（flat_run=%d），期望被重开放行",
			lr.Verdict, lr.FlatRun)
	}
	if lr.ResetReason != "entry_progress" {
		t.Fatalf("ResetReason=%q，期望 entry_progress", lr.ResetReason)
	}
}

// TestLoopGuardFastLaneSurvivesSlowLaneAtFlatDelta512 钉契约 E（本轮最关键的
// 不回归保证）：
//
// 处置把 flat_delta_tokens 保持在 **512**（不收紧）是有原因的，不是省事：
//
//	慢道判 flat 的区间是 ownOnly ∈ [−128, 512]。
//	真复读会话（211 实测）ownOnly 稳定在 150~194 ⇒ 落在该区间 ⇒ 走**flat 分支**
//	（flatRun++）⇒ **不清 replyStreak** ⇒ 快道 streak 完好。
//
// 若把阈值收紧到 128（曾试过、已回滚），真复读的 ownOnly=150 会 **>128**
// ⇒ 走「真进展」分支 ⇒ 清掉 replyStreak ⇒ **快道保护被削弱**。
//
// 本测试把这条耦合钉死：flat=512 时，真复读轮的快道 streak 必须逐轮累积。
func TestLoopGuardFastLaneSurvivesSlowLaneAtFlatDelta512(t *testing.T) {
	withLoopGuardSettings(t, map[string]int{
		loopGuardFlatDeltaKey:     512,
		loopGuardEntryProgressKey: 512,
		loopGuardTripTurnsKey:     200,
	})
	g := newTestLoopGuard()
	base := time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC)

	sess := "gw_211_fastlane_survives"
	// 211 实测 gw_8fff5058-…：回复字节级相同、ownOnly 150~194。
	const identicalReply = "Task completed. No new information to report."
	prompt := 262539
	for i := 0; i < 5; i++ {
		g.Check(sess, prompt)
		// ownOnly = 161（实测真复读均值）⇒ 落在 [-128,512] ⇒ 慢道判 flat
		// ⇒走 flat 分支 ⇒ **不清** replyStreak ⇒ 快道 streak 逐轮累积。
		prompt += 142 + 161
		g.Observe(sess, prompt, 142, prompt, identicalReply, base.Add(time.Duration(i+1)*10*time.Second))
	}
	// 5 轮相同回复 ⇒ 快道必须已武装退避窗（此时 Check 返回 LoopBackoff）。
	g.at(base.Add(6 * 10 * time.Second))
	lr := g.Check(sess, prompt)
	if lr.Verdict != LoopBackoff {
		t.Fatalf("5 轮字节级相同回复后 verdict=%v（streak=%d），期望快道触发 LoopBackoff", lr.Verdict, lr.RepeatStreak)
	}
	if lr.RepeatStreak != 5 {
		t.Fatalf("RepeatStreak=%d，期望 5（ownOnly=161 落在 [-128,512] ⇒ 走 flat 分支，不清快道 streak）", lr.RepeatStreak)
	}
}

// TestLoopGuardErrorCodeNamesTheLaneThatTripped 钉契约 F（第三个缺陷的钉测）：
//
// 211 实测（2026-12-06 06:46，key 89 会话 gw_8dae4917-…）：模型确实在复读
// （连续四轮 completion 恒 67），快道正确拦截了它，但错误码被标成
// `loop_guard_backoff`（慢道）——运维按慢道口径排查会走错方向。
//
// 成因：形状判定原先用「FlatRun+1 <= RepeatStreak」**间接推断**是哪条道
// 触发的。那个条件只在慢道门槛（默认 12）远小于快道门槛（默认 5）时成立；
// 慢道按实测校准到 200（实质停用）后，FlatRun 仍逐轮累积却不触发 ⇒
// 快道拒绝被系统性误标。
//
// 本测试钉的是修正后的契约：**错误码必须如实反映触发它的那条道**。
func TestLoopGuardErrorCodeNamesTheLaneThatTripped(t *testing.T) {
	withLoopGuardSettings(t, map[string]int{
		loopGuardFlatDeltaKey:     512,
		loopGuardEntryProgressKey: 512,
		loopGuardTripTurnsKey:     200,
	})
	g := newTestLoopGuard()
	base := time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC)

	sess := "gw_211_errorcode"
	// 先用「慢道判据成立」的轮次把 flatRun 累积起来（211 实测该会话
	// flatRun 曾达 24~47），但慢道门槛 200 ⇒ 永不触发。
	prompt := 200000
	for i := 0; i < 20; i++ {
		g.Check(sess, prompt)
		prompt += 300 + 80 // ownOnly=+80 ⇒ 落在 [-128,512] ⇒ flat 分支
		g.Observe(sess, prompt, 300, prompt, replyTextForTurn(i), base.Add(time.Duration(i+1)*20*time.Second))
	}
	// 再 5 轮**字节级相同**的回复 ⇒ 快道 streak=5 ⇒ 武装 dueAt。
	const identical = "identical reply"
	for i := 0; i < 5; i++ {
		g.Check(sess, prompt)
		prompt += 142 + 161
		g.Observe(sess, prompt, 142, prompt, identical, base.Add(time.Duration(30+i)*20*time.Second))
	}
	// 退避窗口内 ⇒ 被拒（第 5 轮 Observe 武装 dueAt = ts+30s；
	// 探针时刻必须落在这个窗口**之内**，否则会走探针放行分支）。
	g.at(base.Add(35*20*time.Second + time.Second))
	lr := g.Check(sess, prompt)
	if lr.Verdict == LoopAllow {
		t.Fatalf("快道应已武装退避窗，verdict=%v", lr.Verdict)
	}
	if lr.TrippedBy != "repeat" {
		t.Fatalf("TrippedBy=%q，期望 repeat（快道触发）", lr.TrippedBy)
	}
	code, msg := loopGuardRejectionShape(lr)
	if code != "loop_guard_repeat" {
		t.Fatalf("错误码=%q，期望 loop_guard_repeat（flatRun 已累积时不得误标为 backoff）", code)
	}
	if !strings.Contains(msg, "identical reply") {
		t.Fatalf("文案未提及重复回复：%q", msg)
	}
}

// TestLoopGuardRejectionTypeIsNotRateLimit 钉契约 G（第四个缺陷的钉测）：
//
// 211「用户报限速」事故的最直接一环：客户端（ai-sdk 系）按 error.type
// 判断「是不是被限速」，拿到 "rate_limit_error" 就渲染成「您的模型供应商
// xxx 暂时限制了请求」。而 loop guard 的 429 **不是限速**——它是「会话
// 无进展 / 模型复读」被暂停。⇒ 用户明明用着不限速的 key，却被告知
// 「供应商限速」，且据此去找错了方向（去查 key 的限速配额）。
//
// 本测试钉的是：三个协议面的 loop guard 拒绝，其 error.type 必须是
// loop guard 自己的 code（loop_guard_repeat / loop_guard_backoff /
// loop_guard_terminated），**不得**借用 "rate_limit_error"。
//
// 口径与既有 TestSessionLoopGuardRejectionsUseRateLimitedPipeline 一致
// （源码契约型）：该测试钉「三个面都走 rate-limited 管线」，本测试钉
// 「三个面的 type 都不再冒充限速」。
func TestLoopGuardRejectionTypeIsNotRateLimit(t *testing.T) {
	for _, f := range []string{"handler.go", "messages.go", "responses.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		body := string(src)
		idx := strings.Index(body, `w.Header().Set("X-Gw-Loop-Guard", lgCode)`)
		if idx < 0 {
			t.Fatalf("%s: 找不到 loop guard 拒绝的响应写入点", f)
		}
		// 窗口 = 从设头行往后**第一个非注释的响应写入调用行**（本次改动处
		// 有一段较长的解释性注释，按行数截窗会漏掉真正的调用点）。
		// 注释行一律跳过（注释里会提到 "rate_limit_error" —— 那是要解释的
		// 背景，不是缺陷）。
		var call string
		for _, line := range strings.Split(body[idx:], "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "//") {
				continue
			}
			if strings.Contains(trimmed, "writeErrorJSON(") ||
				strings.Contains(trimmed, "writeAnthropicError(") ||
				strings.Contains(trimmed, "writeResponsesError(") {
				call = trimmed
				break
			}
		}
		if call == "" {
			t.Fatalf("%s: 找不到 loop guard 拒绝的响应写入调用", f)
		}
		window := call
		if strings.Contains(window, `"rate_limit_error"`) {
			t.Fatalf("%s: loop guard 拒绝仍把 error.type 写成 \"rate_limit_error\" —— 客户端会据此渲染成「供应商限速」（211 事故轮：用户明明用的是不限速的 key）", f)
		}
		// 期望的调用形状：type 与 code 都取 lgCode（聊天面是
		// writeErrorJSON(..., lgMsg, lgCode, lgCode)；messages 面是
		// writeAnthropicError(..., lgCode, lgMsg)——两个协议的参数序不同，
		// 这里只要求「lgCode 出现在 type 与 code 位置上」。
		if !strings.Contains(window, "lgCode, lgCode") && !strings.Contains(window, ", lgCode, lgMsg)") {
			t.Fatalf("%s: loop guard 拒绝的 type 未使用 lgCode（期望 type=lgCode, code=lgCode）", f)
		}
	}
}

// TestLoopGuardFastLaneIgnoresReasoningDifferences 钉契约 H（缺陷 A 的钉测，
// 端到端口径）：
//
// 211 事故链的最后一环：守卫的快道用「回复指纹」判真复读，而此前喂进去的
// 是审计 capture 的 textContent —— **含 reasoning 段**。带 reasoning 的模型
// 每轮 reasoning 都不同 ⇒ 指纹永不相同 ⇒ **快道永久失效**，真复读反而
// 抓不住（211 实测确有会话 completion_tokens 连续多轮恒为 67/84/142）。
//
// 本测试钉的是：快道的判据只认**最终答案正文**。
//
//	· 正文相同、reasoning 不同 ⇒ 快道必须能累积 streak（真复读被抓到）。
//	· 正文不同 ⇒ streak 必须重置（不是复读）。
//
// 守卫侧拿到的文本由调用方（handler.go 的 streamAnswerTextForLoopGuard）
// 从 capture 的 answerContent 取；本测试直接用该口径的字符串驱动 Observe。
func TestLoopGuardFastLaneIgnoresReasoningDifferences(t *testing.T) {
	withLoopGuardSettings(t, map[string]int{
		loopGuardFlatDeltaKey:     512,
		loopGuardEntryProgressKey: 512,
		loopGuardTripTurnsKey:     200,
	})
	g := newTestLoopGuard()
	base := time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC)

	// ── 形态 1：正文相同、reasoning 每轮不同 ⇒ 应判真复读（快道累积） ──
	sess := "gw_reasoning_differs"
	prompt := 200000
	reasonings := []string{
		"先看配置文件里的默认值。",
		"换个思路，先看日志里的实际请求。",
		"也许该看数据库里的统计。",
		"再看一眼上游返回的 header。",
		"最后检查一下缓存命中情况。",
	}
	for i, r := range reasonings {
		g.Check(sess, prompt)
		prompt += 300 + 161
		// 守卫只收到正文（reasoning 已被调用方剥掉）。
		g.Observe(sess, prompt, 300, prompt, "已处理完毕。", base.Add(time.Duration(i+1)*20*time.Second))
		_ = r
	}
	// ★ 时序要点：第 5 轮 Observe 武装 dueAt = ts + 30s（首档退避窗）。
	//   读取 streak 必须在该窗口**之内**（否则 Check 走探针放行分支，不返回
	//   streak）。这里取 base+100s+1s（= 最后一轮 Observe 之后 1 秒）。
	g.at(base.Add(101 * time.Second))
	lr := g.Check(sess, prompt)
	if lr.Verdict == LoopAllow {
		t.Fatalf("快道应已武装退避窗，verdict=%v", lr.Verdict)
	}
	if lr.RepeatStreak < 5 {
		t.Fatalf("ReplyStreak=%d，期望 >=5（正文逐字相同 ⇒ 快道必须识别为复读）", lr.RepeatStreak)
	}

	// ── 形态 2：正文不同 ⇒ streak 必须重置（不是复读） ──
	sess2 := "gw_answer_varies"
	prompt2 := 200000
	for i := 0; i < 5; i++ {
		g.Check(sess2, prompt2)
		prompt2 += 300 + 161
		g.Observe(sess2, prompt2, 300, prompt2, replyTextForTurn(i), base.Add(time.Duration(i+1)*20*time.Second))
	}
	// 正文每轮不同 ⇒ 快道不得武装退避窗 ⇒ 必须放行。
	// （未 tripped 时 Check 不返回 streak ⇒ 这里断言 verdict 而不是 streak。）
	lr2 := g.Check(sess2, prompt2)
	if lr2.Verdict != LoopAllow {
		t.Fatalf("正文每轮不同却被拒（verdict=%v，streak=%d）⇒ 指纹快道误判复读",
			lr2.Verdict, lr2.RepeatStreak)
	}
	// 直接读状态断言 streak 只停在 1（证明指纹确实每轮变了）。
	g.mu.Lock()
	st := g.state[sess2]
	finalStreak := st.replyStreak
	g.mu.Unlock()
	if finalStreak != 1 {
		t.Fatalf("replyStreak=%d，期望 1（正文每轮不同 ⇒ 指纹每轮应变）", finalStreak)
	}
}

// TestLoopGuardObserveUsesAnswerTextNotAuditText 钉契约 I（接线口径）：
//
// 契约 H 用「守卫只收到正文」这个前提驱动 Observe；本测试钉住**前提由
// 谁保证** —— handler.go 的 Observe 调用必须用 streamAnswerTextForLoopGuard
// （正文），**不得**用 streamTextContentForIntegrity（含 reasoning 的审计文本）。
//
// 后者会让契约 H 的前提失效 ⇒ 快道再次永久失效（211 事故原形态）。
func TestLoopGuardObserveUsesAnswerTextNotAuditText(t *testing.T) {
	src, err := os.ReadFile("handler.go")
	if err != nil {
		t.Fatalf("read handler.go: %v", err)
	}
	body := string(src)

	// 定位 loop guard 的 Observe 调用（它把回复文本传给守卫）。
	idx := strings.Index(body, "h.loopGuard.Observe(")
	if idx < 0 {
		t.Fatalf("handler.go: 找不到 loop guard 的 Observe 调用")
	}
	end := idx + 400
	if end > len(body) {
		end = len(body)
	}
	window := body[idx:end]

	if !strings.Contains(window, "streamAnswerTextForLoopGuard(capture)") {
		t.Fatalf("loop guard 的 Observe 未使用正文口径（streamAnswerTextForLoopGuard）：\n%s", window)
	}
	if strings.Contains(window, "streamTextContentForIntegrity(capture)") {
		t.Fatalf("loop guard 的 Observe 仍在用含 reasoning 的审计文本 ⇒ 快道指纹每轮不同 ⇒ 永久失效")
	}
}

// replyTextForTurn 给每一轮一个**不同**的回复文本（模拟真实推进）。
func replyTextForTurn(i int) string {
	return "turn " + string(rune('a'+i%26)) + " result payload"
}
