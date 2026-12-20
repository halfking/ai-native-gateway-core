package streaming

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// 2026-12-20（211 日志取证轮）：reasoning-only 回合的**透明重放**事实追踪。
//
// ★ 211 在役实测（request_id 95dc457d…，client pi/1.4.0，minimax-m3.1-flash）：
//
//	attempt 1 → 上游 HTTP 200 → 推理增量逐帧写出 → [DONE] 时无 content
//	          → stream_complete 记 chunk_count=0 / total_bytes=0
//	          → 判 openai_empty_response，Resumable=true
//	attempt 2/3 → 同一个 http.ResponseWriter 上**再写一遍**推理增量
//	最终：客户端收到 842 chunk / 300,507 字节（三段推理拼接）+ 错误终结
//	      ⇒ 会话在「没有完成」的状态下中断，且内容被重复污染。
//
// ★ 根因链（代码侧逐行核实）：
//
//	attempt_gate_wiring.go 生产默认 = Mode=buffered + HoldbackWindow=0
//	⇒ attempt_commit_gate.go WriteFrame 的 FrameClassReasoning 分支在
//	  holdbackTryHoldLocked 返回 held=false 时**直接写穿**，
//	  但**不推进 commit state**、**不置 committed**
//	⇒ attemptHasClientSemanticOutput 仍判 false ⇒ Resumable=true
//	⇒ 执行器在同一响应上透明重放（且 211 实测三次都命中同一凭据）。
//
// ★ 本轮**不改判据**：r1209/r1207 裁决（reasoning 永不算答案、
//	reasoning-only 尝试仍可丢弃换候选）由 R1207 与
//	stream_reasoning_terminal_test.go 全套用例钉住，推翻它属产品裁决。
//	本用例改为钉住**事实追踪**：字节上线路必须被 gate 记住（WireDirty），
//	使「字节已出仍被透明重放」在生产可观测、可计数、可取证。

func reasoningOnlyChatUpstream(t *testing.T) *http.Response {
	t.Helper()
	body := strings.Join([]string{
		`data: {"id":"c","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n",
		`data: {"id":"c","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"reasoning_content":"thinking step 1"},"finish_reason":null}]}` + "\n\n",
		`data: {"id":"c","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"reasoning_content":"thinking step 2"},"finish_reason":null}]}` + "\n\n",
		`data: {"id":"c","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
		`data: [DONE]` + "\n\n",
	}, "")
	return &http.Response{
		Body:    io.NopCloser(strings.NewReader(body)),
		Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
	}
}

// 字节上线路这一事实必须被 gate 记住——这是后续任何裁决与告警的事实源。
func TestReasoningOnlyChatMarksAttemptWireDirty(t *testing.T) {
	resp := reasoningOnlyChatUpstream(t)
	rec := httptest.NewRecorder()
	gate := NewAttemptCommitGate(t.Context(), ProtocolOpenAIChat,
		NewSerializedStreamWriter(rec), GateOptions{Mode: GateModeBuffered, RequestID: "req-wire-dirty"})
	gw := NewGateWriterWithResponse(gate, rec)

	out := StreamChatWithPendingCapture(context.Background(),
		gw, resp, "minimax-m3.1-flash", "MiniMax-M3.1-Flash", NewNormalizer(), nil, false, nil, nil)

	// 前提：推理字节确实离开了网关。
	require.Contains(t, rec.Body.String(), "thinking step 1",
		"前提不成立：reasoning 帧没有上线路，本用例失去意义")

	// ★ 事实必须落账。
	assert.True(t, gate.WireDirty(),
		"reasoning 帧已写到客户端，gate 必须记住「字节已上线路」")

	// 判空语义不变（r1207 裁决）：reasoning-only 仍判空、仍不渲染成功终态。
	require.True(t, out.Interrupted)
	assert.Equal(t, errorsx.KindEmptyResponse, out.Kind)
	assert.Equal(t, "openai_empty_response", out.Reason)

	// ★ 同时钉住当前（未改）的裁决：判据仍说「可恢复」。
	//	这行断言是**已知风险的显式记录**，不是对它的认可：
	//	211 实测表明它导致同一响应上重复拼接推理。改动它需 owner 拍板。
	assert.True(t, out.Resumable,
		"r1207 裁决：reasoning-only 仍判可恢复（改动此语义属产品裁决，需 owner 拍板）")
}
