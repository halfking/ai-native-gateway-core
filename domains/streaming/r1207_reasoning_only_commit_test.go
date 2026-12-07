package streaming

// r1207（2026-12-07 · 211 生产取证轮）—— 「ZCode 报错：upstream completed
// without an assistant answer」的**钉测**。
//
// ★ 缺陷本体（211 在役实测，请求 e438f799…，11906 字节，minimax-m3.1-flash）：
//
//	① 上游吐 2821 个 reasoning delta、**0** 个 content delta；
//	② finish_reason=length、completion_tokens=8192（输出预算全被思考吃光）；
//	③ 网关在**第一个** reasoning 帧就 commit（生产日志逐字
//	   「attempt_commit_gate: committing on first semantic frame」、
//	   frame_class=4＝FrameClassContent）；
//	④ 于是到 [DONE] 时 sawSemanticOutput=false ⇒ 判 openai_empty_response；
//	⑤ 但字节已出（643KB）⇒ 非可恢复 ⇒ ADR-Disp-003 禁止换节点 ⇒
//	   「all 1 candidates failed」⇒ 客户端看到该报错。
//
// ★ 本文件钉住**每一环**，并给三条**变异**证明门有牙（不是恒真）：
//
//	变异①：把 reasoning 帧重新归回 FrameClassContent（=旧缺陷）
//	       ⇒ 钉测 A/C精确翻红。
//	变异②：让「客户端可见口径」重新把 reasoning 算成「答案已出」
//	       ⇒ 钉测 D 精确翻红。
//	变异③：把 reasoning 帧改成「进缓冲且不 commit」（= 缓冲撑爆形态）
//	       ⇒ 钉测 B 精确翻红。

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/errorsx"
)

const (
	// r1207ReasoningFrame is one reasoning-only SSE frame (OpenAI dialect).
	r1207ReasoningFrame = "data: {\"id\":\"r\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"thinking\"}}]}\n\n"
	// r1207OllamaReasoningFrame is the same trace under Ollama's alias name.
	r1207OllamaReasoningFrame = "data: {\"id\":\"r\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning\":\"thinking\"}}]}\n\n"
	// r1207ContentFrame is a real assistant answer.
	r1207ContentFrame = "data: {\"id\":\"c\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"answer\"}}]}\n\n"
	// r1207FinishLengthFrame mirrors the production shape: the upstream ran
	// out of output budget while thinking.
	r1207FinishLengthFrame = "data: {\"id\":\"f\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}]}\n\n"
	// r1207DoneFrame is the OpenAI terminator.
	r1207DoneFrame = "data: [DONE]\n\n"
)

// r1207Stream drives the chat bridge over an in-memory upstream body and
// returns the outcome plus the wire bytes the client received.
func r1207Stream(t *testing.T, body string, holdbackChunks int) (StreamOutcome, string, *audit.StreamCapture, *AttemptCommitGate, *GateWriter) {
	t.Helper()
	rec := httptest.NewRecorder()
	gate := NewAttemptCommitGate(t.Context(), ProtocolOpenAIChat, NewSerializedStreamWriter(rec), GateOptions{
		Mode: GateModeBuffered, HoldbackWindow: 10 * time.Second, HoldbackMaxChunks: holdbackChunks,
	})
	gw := NewGateWriterWithResponse(gate, rec)
	capture := audit.NewStreamCapture()
	resp := &http.Response{
		Body:    io.NopCloser(strings.NewReader(body)),
		Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
	}
	out := StreamChatWithPendingCapture(context.Background(), gw, resp, "minimax-m3.1-flash", "minimax-m3.1-flash", NewNormalizer(), capture, false, nil, nil)
	return out, rec.Body.String(), capture, gate, gw
}

// 钉测 A（分类层）：reasoning-only 帧归 FrameClassReasoning，**不是**
// FrameClassContent。
//
// ★ 这是整条链的第一环：旧缺陷就是它归 FrameClassContent ⇒ 第一个
//
//	reasoning 帧即 commit ⇒ 后续不可恢复。
func TestR1207ReasoningFrameIsNotSemanticContent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		frame string
	}{
		{"openai reasoning_content", r1207ReasoningFrame},
		{"ollama reasoning alias", r1207OllamaReasoningFrame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyClientFrame(ProtocolOpenAIChat, tc.frame); got != FrameClassReasoning {
				t.Fatalf("reasoning-only frame class = %v, want FrameClassReasoning", got)
			}
		})
	}
	// A2: 带答案的帧仍是内容（思考搭车不改变「这是答案」的性质）。
	if got := ClassifyClientFrame(ProtocolOpenAIChat,
		"data: {\"choices\":[{\"delta\":{\"content\":\"answer\",\"reasoning_content\":\"hm\"}}]}\n\n"); got != FrameClassContent {
		t.Fatalf("content+reasoning frame class = %v, want FrameClassContent", got)
	}
	// A3: 真正的答案帧不受影响。
	if got := ClassifyClientFrame(ProtocolOpenAIChat, r1207ContentFrame); got != FrameClassContent {
		t.Fatalf("content frame class = %v, want FrameClassContent", got)
	}
}

// 钉测 B（闸门层）：reasoning 帧**不推进 commit state** ⇒ 纯 reasoning 的
// 尝试永不 commit、永远可 Discard。
func TestR1207ReasoningFramesNeverCommitTheGate(t *testing.T) {
	rec := httptest.NewRecorder()
	gate := NewAttemptCommitGate(t.Context(), ProtocolOpenAIChat, NewSerializedStreamWriter(rec), GateOptions{
		Mode: GateModeBuffered, HoldbackWindow: 10 * time.Second, HoldbackMaxChunks: 50,
	})
	for i := 0; i < 200; i++ {
		if err := gate.WriteFrame(r1207ReasoningFrame); err != nil {
			t.Fatalf("reasoning frame %d rejected: %v", i, err)
		}
	}
	if gate.Committed() {
		t.Fatal("reasoning-only frames committed the gate; the attempt must stay discardable")
	}
	if gate.State() >= CommitStateContent {
		t.Fatalf("gate state = %v, want < CommitStateContent", gate.State())
	}
	if err := gate.Discard(); err != nil {
		t.Fatalf("reasoning-only attempt cannot be discarded: %v", err)
	}
}

// 钉测 B2（闸门层 · 有答案即提交）：一旦出现真正的答案帧，闸门**照旧**
// commit —— 本轮只改 reasoning 的提交时机，不削弱「答案已出即焊死」这条
// 不变式。
func TestR1207AnswerFrameStillCommitsTheGate(t *testing.T) {
	rec := httptest.NewRecorder()
	// holdback 只留 5 帧：前 5 帧被**留在缓冲里（客户端看不见）**，
	// 第 6 帧起窗口关闭 ⇒ 之后的帧实时到客户端。
	gate := NewAttemptCommitGate(t.Context(), ProtocolOpenAIChat, NewSerializedStreamWriter(rec), GateOptions{
		Mode: GateModeBuffered, HoldbackWindow: 10 * time.Second, HoldbackMaxChunks: 5,
	})
	for i := 0; i < 10; i++ {
		if err := gate.WriteFrame(r1207ReasoningFrame); err != nil {
			t.Fatalf("reasoning frame %d rejected: %v", i, err)
		}
	}
	if gate.Committed() {
		t.Fatal("reasoning-only frames must not commit the gate")
	}
	if err := gate.WriteFrame(r1207ContentFrame); err != nil {
		t.Fatalf("answer frame rejected: %v", err)
	}
	if !gate.Committed() {
		t.Fatal("answer frame did not commit the gate; the commit contract regressed")
	}
	// 提交时，被 holdback 留住的那几帧必须**按序补发**到客户端
	// （L1 holdback 的既有不变式：hold 的帧不丢、不乱序）。
	if !strings.Contains(rec.Body.String(), "thinking") {
		t.Fatalf("held reasoning frames were not flushed on commit: wire=%q", rec.Body.String())
	}
}

// 钉测 C（端到端 · 生产形态）：复刻 211 在役的失败流形态
// （大量 reasoning + 零答案 + finish_reason=length + [DONE]）⇒
// 判空、**可恢复**、**不渲染终态**、**闸门未提交**。
//
// ★ 这条就是「ZCode 报错」那条链的终点：旧契约下这里会渲染一个
//
//	empty_response 终态并把整轮判死；新契约下这里保持可恢复 ⇒ 执行器
//	透明换候选 ⇒ 客户端拿到**另一个候选的答案**而不是报错。
func TestR1207ReasoningOnlyStreamStaysRecoverable(t *testing.T) {
	body := strings.Repeat(r1207ReasoningFrame, 300) + r1207FinishLengthFrame + r1207DoneFrame
	out, wire, capture, gate, _ := r1207Stream(t, body, 50)

	if !out.Interrupted {
		t.Fatalf("reasoning-only stream must be judged empty: out=%+v", out)
	}
	if out.Reason != "openai_empty_response" || out.Kind != errorsx.KindEmptyResponse {
		t.Fatalf("verdict = %s/%s, want openai_empty_response/empty_response", out.Reason, out.Kind)
	}
	if !out.Resumable {
		t.Fatalf("reasoning-only attempt must stay resumable so the executor can fail over: out=%+v", out)
	}
	if out.TerminalRendered || gate.TerminalRendered() {
		t.Fatal("reasoning-only attempt rendered a terminal; the failover path needs a clean handoff")
	}
	if strings.Contains(wire, `"error":`) {
		t.Fatalf("reasoning-only attempt wrote an error envelope: wire=%q", wire)
	}
	if gate.Committed() {
		t.Fatal("reasoning-only attempt committed the gate")
	}
	// 判空必须是「未完成」而不是「完成」。
	_, _, done, interrupted, _ := capture.Snapshot()
	if done || !interrupted {
		t.Fatalf("empty turn audited as completed: done=%v interrupted=%v", done, interrupted)
	}
}

// 钉测 D（客户端可见口径）：三态分类必须把「只有思考」与「有答案」分开。
//
// ★ 这是 ADR-Disp-003 的判据来源：旧口径（chunksSent 把 reasoning 也算
//
//	进去）会把「只有思考」误判成「已出内容」⇒ 禁止换候选。
func TestR1207AnswerVisibilitySeparatesReasoningFromAnswer(t *testing.T) {
	t.Run("nothing visible", func(t *testing.T) {
		c := audit.NewStreamCapture()
		if got := c.AnswerVisibility(); got != audit.ClientAnswerNothingVisible {
			t.Fatalf("visibility = %v, want ClientAnswerNothingVisible", got)
		}
	})
	t.Run("reasoning only", func(t *testing.T) {
		c := audit.NewStreamCapture()
		c.RecordChunkSent()
		c.RecordReasoningChunkSent()
		if got := c.AnswerVisibility(); got != audit.ClientAnswerReasoningOnly {
			t.Fatalf("visibility = %v, want ClientAnswerReasoningOnly", got)
		}
	})
	t.Run("answer visible", func(t *testing.T) {
		c := audit.NewStreamCapture()
		c.RecordChunkSent()
		c.RecordReasoningChunkSent()
		c.RecordSemanticChunkSent()
		if got := c.AnswerVisibility(); got != audit.ClientAnswerVisible {
			t.Fatalf("visibility = %v, want ClientAnswerVisible", got)
		}
	})
	t.Run("legacy leg without semantic accounting stays conservative", func(t *testing.T) {
		// 未接入语义计数的腿：只有 chunksSent ⇒ 仍按「已可见」处理
		//（保守：不放开 failover）。
		c := audit.NewStreamCapture()
		c.RecordChunkSent()
		if got := c.AnswerVisibility(); got != audit.ClientAnswerVisible {
			t.Fatalf("visibility = %v, want ClientAnswerVisible (conservative fallback)", got)
		}
	})
}

// 钉测 E（capture 口径）：三个计数器互不串味。
func TestR1207CaptureCountersAreIndependent(t *testing.T) {
	c := audit.NewStreamCapture()
	for i := 0; i < 5; i++ {
		c.RecordChunkSent()
		c.RecordReasoningChunkSent()
	}
	sent, _ := c.ChunkCountersSnapshot()
	if sent != 5 {
		t.Fatalf("chunksSent = %d, want 5", sent)
	}
	if got := c.ReasoningChunkCountersSnapshot(); got != 5 {
		t.Fatalf("reasoningChunksSent = %d, want 5", got)
	}
	if got := c.SemanticChunkCountersSnapshot(); got != 0 {
		t.Fatalf("semanticChunksSent = %d, want 0", got)
	}
	c.RecordSemanticChunkSent()
	if got := c.SemanticChunkCountersSnapshot(); got != 1 {
		t.Fatalf("semanticChunksSent = %d, want 1", got)
	}
	// Reset 必须把三个计数器都清零。
	c.Reset()
	if sent, _ := c.ChunkCountersSnapshot(); sent != 0 {
		t.Fatalf("after Reset chunksSent = %d, want 0", sent)
	}
	if got := c.SemanticChunkCountersSnapshot(); got != 0 {
		t.Fatalf("after Reset semanticChunksSent = %d, want 0", got)
	}
	if got := c.ReasoningChunkCountersSnapshot(); got != 0 {
		t.Fatalf("after Reset reasoningChunksSent = %d, want 0", got)
	}
}

// 钉测 F（兼容面）：Ollama 方言的 reasoning 也必须走同一条判据 ——
// internal/ir 的 alias 把两个方言统一了，commit 时机也必须统一。
func TestR1207OllamaReasoningDialectIsUnified(t *testing.T) {
	body := strings.Repeat(r1207OllamaReasoningFrame, 120) + r1207FinishLengthFrame + r1207DoneFrame
	out, _, _, gate, _ := r1207Stream(t, body, 50)
	if !out.Interrupted || out.Reason != "openai_empty_response" {
		t.Fatalf("ollama reasoning-only verdict = %+v, want openai_empty_response", out)
	}
	if !out.Resumable {
		t.Fatalf("ollama reasoning-only attempt must stay resumable: out=%+v", out)
	}
	if gate.Committed() {
		t.Fatal("ollama reasoning-only attempt committed the gate")
	}
}

// 钉测 G（不回归）：**有答案**的流必须照旧成功、照旧 commit、照旧渲染
// 终态 —— 本轮不得把「正常回答」也变成可丢弃。
func TestR1207AnswerStreamStillSucceeds(t *testing.T) {
	// holdback 只留 5 帧 ⇒ 答案帧落在窗口关闭之后 ⇒ 实时到客户端。
	body := strings.Repeat(r1207ReasoningFrame, 30) + r1207ContentFrame +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" + r1207DoneFrame
	out, wire, _, gate, gw := r1207Stream(t, body, 5)
	if out.Interrupted {
		t.Fatalf("answer stream failed: out=%+v", out)
	}
	if !strings.Contains(wire, `"content":"answer"`) {
		t.Fatalf("answer not relayed: wire=%q", wire)
	}
	if !gate.Committed() {
		t.Fatal("answer stream did not commit the gate")
	}
	if err := gw.Finish(); err != nil && !errors.Is(err, ErrAttemptDiscarded) {
		t.Fatalf("finish failed: %v", err)
	}
}
