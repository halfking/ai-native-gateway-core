package audit

import (
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/ir"
)

// ★ 2026-12-06 211「用户报限速」事故轮的钉测。
//
// 事故链：会话无进展守卫的快道（回复指纹）用「模型这一轮的回复与上一轮
// 是否逐字相同」判真复读。此前它拿到的是审计 capture 的 textContent ——
// 而那个 capture **故意**把 reasoning 段落（"<reasoning>…</reasoning>"）
// 与最终答案拼在一起（审计面需要区分两个段落）。
//
// ⇒ 带 reasoning 的模型（glm-5.3-flash / z-ai 系）每轮 reasoning 都不同
// ⇒ 指纹永不相同 ⇒ **快道永久失效**，而 211 上恰恰有大量真复读会话
// （completion_tokens 连续多轮恒为 67 / 84 / 142）。
//
// 本文件钉的是拆分后的契约：
//   TextContentSnapshot   —— 仍含 reasoning（审计面不得受影响）
//   AnswerContentSnapshot —— **只含最终答案正文**（守卫快道用这个）

// deltaChunk 造一个 OpenAI 形状的流式 delta chunk。
func deltaChunk(reasoning, content string) *ir.StreamChunk {
	return &ir.StreamChunk{
		Type: ir.ChunkTypeDelta,
		Delta: &ir.StreamDelta{
			ReasoningContent: reasoning,
			Content:          content,
		},
	}
}

// toolChunk 造一个 OpenAI 形状的「带 tool call 的 delta」chunk。
func toolChunk(reasoning, content string, calls []ir.StreamToolCallDelta) *ir.StreamChunk {
	return &ir.StreamChunk{
		Type: ir.ChunkTypeDelta,
		Delta: &ir.StreamDelta{
			ReasoningContent: reasoning,
			Content:          content,
			ToolCalls:        calls,
		},
	}
}

// TestAnswerContentIncludesToolCallText 钉契约 4（tool call 分支）：
//
// 真实会话里模型的一轮输出常常**只有 tool call、没有正文**（ReAct 型
// agent 逐轮调工具）。若答案面只收 delta.content，这类轮的答案面会是
// 空串 ⇒ 指纹对空串逐字比较 ⇒ **空串之间的比较会被误判成复读**
// （空 == 空 恒成立）⇒ 真推进的 agent 会被当成复读拦下。
//
// 所以 tool call 的名字与参数必须进答案面，且形状必须与 textContent 同形
// （否则两轮「同样调用」与「同样正文」的指纹口径不一致）。
func TestAnswerContentIncludesToolCallText(t *testing.T) {
	sc := NewStreamCapture()
	sc.ObserveChunk(toolChunk("先看看配置。", "我先查一下。", []ir.StreamToolCallDelta{
		{Index: 0, ID: "call_1", Type: "function", Name: "Read", Arguments: `{"file_path":"/etc/app.conf"}`},
	}))

	answer := sc.AnswerContentSnapshot()
	if !strings.Contains(answer, "Read") {
		t.Fatalf("答案面丢了 tool call 名字：%q", answer)
	}
	if !strings.Contains(answer, `{"file_path":"/etc/app.conf"}`) {
		t.Fatalf("答案面丢了 tool call 参数：%q", answer)
	}
	if !strings.Contains(answer, "我先查一下。") {
		t.Fatalf("答案面丢了正文：%q", answer)
	}
	// reasoning 仍不得进答案面。
	if strings.Contains(answer, "先看看配置。") {
		t.Fatalf("答案面含 reasoning ⇒ 指纹每轮不同 ⇒ 快道永久失效：%q", answer)
	}
	// 与 textContent 同形（tool call 的名字与参数同样出现在审计面）。
	full := sc.TextContentSnapshot()
	if !strings.Contains(full, "Read") || !strings.Contains(full, `{"file_path":"/etc/app.conf"}`) {
		t.Fatalf("审计面丢了 tool call 文本（与答案面口径必须同形）：%q", full)
	}
}

// TestAnswerContentIdenticalAcrossReasoningChangesWithToolCall 钉契约 5
// （tool call 形态下的「正文相同、reasoning 不同 ⇒ 指纹相同」）：
//
// 这是 211 上真复读的形态之一：模型每轮都调同一个工具、参数一样，
// reasoning 每轮不同。⇒ 答案面必须逐字相同 ⇒ 快道能识别为复读。
func TestAnswerContentIdenticalAcrossReasoningChangesWithToolCall(t *testing.T) {
	build := func(reasoning string) string {
		sc := NewStreamCapture()
		sc.ObserveChunk(toolChunk(reasoning, "我先查一下。", []ir.StreamToolCallDelta{
			{Index: 0, ID: "call_1", Type: "function", Name: "Read", Arguments: `{"file_path":"/etc/app.conf"}`},
		}))
		return sc.AnswerContentSnapshot()
	}

	a1 := build("第一种思路：先看配置。")
	a2 := build("第二种思路：先看日志。")
	if a1 != a2 {
		t.Fatalf("tool call 与正文均相同、仅 reasoning 不同，答案面却不同 ⇒ 快道仍会失效：%q vs %q", a1, a2)
	}
	if a1 == "" {
		t.Fatalf("答案面为空")
	}
}

// TestAnswerContentDiffersWhenToolArgsDiffer 钉契约 6（反证面）：
//
// 指纹必须**只**对「答案面逐字相同」敏感。tool 参数不同 ⇒ 答案面必须不同
// ⇒ 否则真推进（换参数继续查）会被误判为复读。
func TestAnswerContentDiffersWhenToolArgsDiffer(t *testing.T) {
	build := func(args string) string {
		sc := NewStreamCapture()
		sc.ObserveChunk(toolChunk("同一段 reasoning。", "我先查一下。", []ir.StreamToolCallDelta{
			{Index: 0, ID: "call_1", Type: "function", Name: "Read", Arguments: args},
		}))
		return sc.AnswerContentSnapshot()
	}

	a1 := build(`{"file_path":"/etc/app.conf"}`)
	a2 := build(`{"file_path":"/etc/app.yaml"}`)
	if a1 == a2 {
		t.Fatalf("tool 参数不同但答案面相同 ⇒ 真推进会被误判为复读：%q", a1)
	}
}

// TestAnswerContentSnapshotExcludesReasoning 钉契约 1：
// AnswerContentSnapshot 只返回最终答案正文，**不含** reasoning；
// TextContentSnapshot 仍含 reasoning（审计面不回归）。
func TestAnswerContentSnapshotExcludesReasoning(t *testing.T) {
	sc := NewStreamCapture()
	sc.ObserveChunk(deltaChunk("让我先思考一下第一步。", "最终答案是 42。"))
	sc.ObserveChunk(deltaChunk("", "补充说明。"))

	full := sc.TextContentSnapshot()
	answer := sc.AnswerContentSnapshot()

	if !strings.Contains(full, "让我先思考一下第一步。") {
		t.Fatalf("TextContentSnapshot 丢了 reasoning（审计面回归）：%q", full)
	}
	if strings.Contains(answer, "让我先思考一下第一步。") {
		t.Fatalf("AnswerContentSnapshot 含 reasoning ⇒ 快道指纹仍会每轮不同：%q", answer)
	}
	if !strings.Contains(answer, "最终答案是 42。") || !strings.Contains(answer, "补充说明。") {
		t.Fatalf("AnswerContentSnapshot 丢了正文：%q", answer)
	}
}

// TestAnswerContentIdenticalAcrossReasoningChanges 钉契约 2（本缺陷的可测形态）：
// 两轮的**正文逐字相同、reasoning 不同** ⇒ AnswerContentSnapshot 相同
// ⇒ 指纹快道能识别「复读」；而旧的 TextContentSnapshot 不同 ⇒ 识别不到。
//
// 这是 211 上真实发生的形态（同一会话 completion_tokens 连续多轮恒定、
// 而 reasoning 每轮不同）。
func TestAnswerContentIdenticalAcrossReasoningChanges(t *testing.T) {
	build := func(reasoning string) (full, answer string) {
		sc := NewStreamCapture()
		sc.ObserveChunk(deltaChunk(reasoning, "已处理完毕。"))
		return sc.TextContentSnapshot(), sc.AnswerContentSnapshot()
	}

	full1, a1 := build("第一种思路：先看配置。")
	full2, a2 := build("第二种思路：先看日志。")

	if a1 != a2 {
		t.Fatalf("正文相同但 AnswerContentSnapshot 不同 ⇒ 快道仍会失效：%q vs %q", a1, a2)
	}
	if a1 == "" {
		t.Fatalf("AnswerContentSnapshot 为空")
	}
	// 反证：旧的（含 reasoning 的）文本确实不同 —— 这就是原缺陷的形态。
	if full1 == full2 {
		t.Fatalf("前置条件失真：本用例应构造出 reasoning 不同 ⇒ textContent 不同（got %q）", full1)
	}
}

// TestAnswerContentResetClearsIt 钉契约 3：
// Reset（凭据重试换 attempt）必须把 answerContent 一并清掉 —— 否则上一轮
// attempt 的正文会与新 attempt 的正文拼在一起，指纹失真。
func TestAnswerContentResetClearsIt(t *testing.T) {
	sc := NewStreamCapture()
	sc.ObserveChunk(deltaChunk("思考", "第一轮答案"))
	if sc.AnswerContentSnapshot() == "" {
		t.Fatalf("前置条件：AnswerContentSnapshot 应非空")
	}
	sc.Reset()
	if got := sc.AnswerContentSnapshot(); got != "" {
		t.Fatalf("Reset 后 AnswerContentSnapshot=%q，期望空", got)
	}
}
