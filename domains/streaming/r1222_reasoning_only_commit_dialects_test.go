package streaming

// r1222（2026-12-22 · 12h 审计轮 · F3）—— 「纯思考回合不应焊死闸门」
// 在 **Responses / Anthropic 两种方言**上的钉测。
//
// ★ 缺陷本体（审计 A 复核确认）：
//
//	attempt_commit_gate 的 answerReached 闩锁用**帧类**判定「是否已有
//	答案」，而只有 chat 方言的 reasoning_content 被归成
//	FrameClassReasoning ⇒ 另两种方言仍是 FrameClassContent：
//
//	  - Anthropic `content_block_delta.delta.type=thinking_delta`
//	    （stream_frame_classifier.go classifyAnthropicContentBlockDelta）
//	  - Responses `response.reasoning_text.delta` /
//	    `response.reasoning_summary_text.delta`
//	    （classifyResponsesFrame）
//
//	⇒ isAnswerClass(Content)=true ⇒ 纯思考回合照旧置位 answerReached
//	⇒ 终态帧照旧 commit ⇒ 「无答案终态不误提交」**只在 chat 方言成立**。
//
// ★ 本文件钉住每一环，并给两条**变异**证明门有牙（不是恒真）：
//
//	变异①：把 thinking_delta / reasoning_text.delta 重新归回
//	       FrameClassContent（=旧缺陷）⇒ 钉测 A/C 精确翻红。
//	变异②：把 signature_delta 改回 FrameClassToolCall（=旧缺陷的
//	       同伴项）⇒ 钉测 A2/D 精确翻红（Anthropic 侧仍被焊死）。
//
// ★ 口径依据：r1029 裁决「reasoning / signature_delta 不置位
// emittedContent」（docs/audit/2026-10-17-r1029-reasoning-only-empty-response.md）
// + r1207 钉测（chat 方言的同形契约）。

import (
	"net/http/httptest"
	"testing"
	"time"
)

const (
	// r1222ResponsesReasoningFrame：Responses 方言的纯思考帧。
	r1222ResponsesReasoningFrame = "event: response.reasoning_text.delta\ndata: {\"type\":\"response.reasoning_text.delta\",\"delta\":\"thinking\"}\n\n"
	// r1222ResponsesSummaryFrame：Responses 方言的思考摘要帧。
	r1222ResponsesSummaryFrame = "event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"summary\"}\n\n"
	// r1222ResponsesTextFrame：Responses 方言的**答案**帧。
	r1222ResponsesTextFrame = "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"answer\"}\n\n"
	// r1222ResponsesTerminalFrame：Responses 方言的终态帧。
	r1222ResponsesTerminalFrame = "event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n"
	// r1222AnthropicThinkingFrame：Anthropic 方言的纯思考帧。
	r1222AnthropicThinkingFrame = "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"thinking\"}}\n\n"
	// r1222AnthropicSignatureFrame：Anthropic 方言的 thinking 块签名（必然紧跟
	// thinking_delta）。旧契约归 FrameClassToolCall ⇒ 照样置位
	// answerReached ⇒ 只改 thinking_delta 等于没改。
	r1222AnthropicSignatureFrame = "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"signature_delta\",\"signature\":\"sig_abc\"}}\n\n"
	// r1222AnthropicTextFrame：Anthropic 方言的**答案**帧。
	r1222AnthropicTextFrame = "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"answer\"}}\n\n"
	// r1222AnthropicTerminalFrame：Anthropic 方言的终态帧。
	r1222AnthropicTerminalFrame = "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
)

// r1222Gate 建一个 buffered 闸门（与 r1207 同款量具）。
//
// holdbackMaxChunks 是 L1 holdback 窗口的容量：窗口开着时语义帧被**留在
// attempt 缓冲里**（客户端看不见），窗口关闭（放满或超时）之后的帧走
// 常规提交路径 ⇒ 钉测 D 靠它让「答案帧」落在窗口关闭之后。
func r1222Gate(t *testing.T, protocol ClientProtocol, holdbackMaxChunks int) (*AttemptCommitGate, *httptest.ResponseRecorder) {
	t.Helper()
	rec := httptest.NewRecorder()
	gate := NewAttemptCommitGate(t.Context(), protocol, NewSerializedStreamWriter(rec), GateOptions{
		Mode: GateModeBuffered, HoldbackWindow: 10 * time.Second, HoldbackMaxChunks: holdbackMaxChunks,
	})
	return gate, rec
}

// 钉测 A（分类层 · Responses）：思考帧归 FrameClassReasoning，**不是**
// FrameClassContent。
func TestR1222ResponsesReasoningFramesAreNotSemanticContent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		frame string
	}{
		{"responses reasoning_text.delta", r1222ResponsesReasoningFrame},
		{"responses reasoning_summary_text.delta", r1222ResponsesSummaryFrame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyClientFrame(ProtocolOpenAIResponses, tc.frame); got != FrameClassReasoning {
				t.Fatalf("reasoning-only frame class = %v, want FrameClassReasoning", got)
			}
		})
	}
	// A1（不回归）：真正的答案帧不受影响。
	if got := ClassifyClientFrame(ProtocolOpenAIResponses, r1222ResponsesTextFrame); got != FrameClassContent {
		t.Fatalf("answer frame class = %v, want FrameClassContent", got)
	}
}

// 钉测 A2（分类层 · Anthropic）：thinking_delta 与 signature_delta 归
// FrameClassReasoning；text_delta 仍是答案；input_json_delta 仍是工具输出。
func TestR1222AnthropicThinkingFramesAreNotSemanticContent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		frame string
	}{
		{"anthropic thinking_delta", r1222AnthropicThinkingFrame},
		{"anthropic signature_delta", r1222AnthropicSignatureFrame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyClientFrame(ProtocolAnthropic, tc.frame); got != FrameClassReasoning {
				t.Fatalf("thinking frame class = %v, want FrameClassReasoning", got)
			}
		})
	}
	if got := ClassifyClientFrame(ProtocolAnthropic, r1222AnthropicTextFrame); got != FrameClassContent {
		t.Fatalf("anthropic answer frame class = %v, want FrameClassContent", got)
	}
	if got := ClassifyClientFrame(ProtocolAnthropic,
		"event: content_block_delta\ndata: {\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\"}}\n\n"); got != FrameClassToolCall {
		t.Fatalf("anthropic tool-args frame class = %v, want FrameClassToolCall", got)
	}
}

// 钉测 B（闸门层 · Responses）：纯思考回合**不 commit**、终态帧也**不
// commit**、整次尝试保持可 Discard。
func TestR1222ResponsesReasoningOnlyNeverCommitsTheGate(t *testing.T) {
	gate, _ := r1222Gate(t, ProtocolOpenAIResponses, 5)
	for i := 0; i < 50; i++ {
		if err := gate.WriteFrame(r1222ResponsesReasoningFrame); err != nil {
			t.Fatalf("reasoning frame %d rejected: %v", i, err)
		}
		if err := gate.WriteFrame(r1222ResponsesSummaryFrame); err != nil {
			t.Fatalf("summary frame %d rejected: %v", i, err)
		}
	}
	if gate.Committed() {
		t.Fatal("responses reasoning-only frames committed the gate; the attempt must stay discardable")
	}
	if gate.State() >= CommitStateContent {
		t.Fatalf("gate state = %v, want < CommitStateContent", gate.State())
	}
	if err := gate.WriteFrame(r1222ResponsesTerminalFrame); err != nil {
		t.Fatalf("terminal frame rejected: %v", err)
	}
	if gate.Committed() {
		t.Fatal("responses reasoning-only stream committed on the terminal frame; answerless must stay discardable")
	}
	if err := gate.Discard(); err != nil {
		t.Fatalf("responses reasoning-only attempt cannot be discarded: %v", err)
	}
}

// 钉测 C（闸门层 · Anthropic）：thinking_delta **与** signature_delta 都
// 不置位 answerReached ⇒ 纯思考回合 + 终态帧都不 commit。
func TestR1222AnthropicThinkingOnlyNeverCommitsTheGate(t *testing.T) {
	gate, _ := r1222Gate(t, ProtocolAnthropic, 5)
	for i := 0; i < 50; i++ {
		if err := gate.WriteFrame(r1222AnthropicThinkingFrame); err != nil {
			t.Fatalf("thinking frame %d rejected: %v", i, err)
		}
		if err := gate.WriteFrame(r1222AnthropicSignatureFrame); err != nil {
			t.Fatalf("signature frame %d rejected: %v", i, err)
		}
	}
	if gate.Committed() {
		t.Fatal("anthropic thinking-only frames committed the gate; the attempt must stay discardable")
	}
	if gate.State() >= CommitStateContent {
		t.Fatalf("gate state = %v, want < CommitStateContent", gate.State())
	}
	if err := gate.WriteFrame(r1222AnthropicTerminalFrame); err != nil {
		t.Fatalf("terminal frame rejected: %v", err)
	}
	if gate.Committed() {
		t.Fatal("anthropic thinking-only stream committed on the terminal frame; answerless must stay discardable")
	}
	if err := gate.Discard(); err != nil {
		t.Fatalf("anthropic thinking-only attempt cannot be discarded: %v", err)
	}
}

// 钉测 D（不回归）：一旦出现真正的答案帧，闸门**照旧** commit —— 本轮只
// 改「思考帧算不算答案」，不削弱「答案已出即焊死」这条不变式。
func TestR1222RealAnswerStillCommitsTheGate(t *testing.T) {
	for _, tc := range []struct {
		name     string
		protocol ClientProtocol
		reason   string
		answer   string
	}{
		{"responses", ProtocolOpenAIResponses, r1222ResponsesReasoningFrame, r1222ResponsesTextFrame},
		{"anthropic", ProtocolAnthropic, r1222AnthropicThinkingFrame, r1222AnthropicTextFrame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate, _ := r1222Gate(t, tc.protocol, 5)
			for i := 0; i < 10; i++ {
				if err := gate.WriteFrame(tc.reason); err != nil {
					t.Fatalf("reasoning frame %d rejected: %v", i, err)
				}
			}
			if gate.Committed() {
				t.Fatal("reasoning-only frames must not commit the gate")
			}
			if err := gate.WriteFrame(tc.answer); err != nil {
				t.Fatalf("answer frame rejected: %v", err)
			}
			if !gate.Committed() {
				t.Fatal("answer frame did not commit the gate; the commit contract regressed")
			}
		})
	}
}

// 钉测 E（闸门层 · 端到端判空）：Responses 方言的纯思考流在闸门里判**可
// 恢复**（可透明换候选），而不是把整轮判死。
func TestR1222ResponsesReasoningOnlyStreamStaysRecoverable(t *testing.T) {
	gate, _ := r1222Gate(t, ProtocolOpenAIResponses, 5)
	for i := 0; i < 20; i++ {
		if err := gate.WriteFrame(r1222ResponsesReasoningFrame); err != nil {
			t.Fatalf("reasoning frame %d rejected: %v", i, err)
		}
	}
	if err := gate.WriteFrame(r1222ResponsesTerminalFrame); err != nil {
		t.Fatalf("terminal frame rejected: %v", err)
	}
	if gate.Committed() {
		t.Fatal("reasoning-only responses stream committed the gate")
	}
	if gate.TerminalRendered() {
		t.Fatal("reasoning-only responses stream rendered a terminal; failover needs a clean handoff")
	}
}
