package streaming

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/errorsx"
)

func reasoningTerminalBody(count int, answer, done bool) string {
	body := strings.Repeat(reasoningProgressFrame, count)
	if answer {
		body += earlyEmptyContentDeltaFrame
	}
	body += "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}]}\n\n"
	if done {
		body += "data: [DONE]\n\n"
	}
	return body
}

func TestReasoningChatTerminalMatrix(t *testing.T) {
	withEarlyEmptyThreshold(t, 3)
	for _, count := range []int{8, 25, 30, 49, 50, 60} {
		for _, answer := range []bool{false, true} {
			for _, done := range []bool{false, true} {
				for _, pending := range []bool{false, true} {
					t.Run(fmt.Sprintf("chunks=%d/answer=%t/done=%t/pending=%t", count, answer, done, pending), func(t *testing.T) {
						rec := httptest.NewRecorder()
						sw := NewSerializedStreamWriter(rec)
						gate := NewAttemptCommitGate(t.Context(), ProtocolOpenAIChat, sw, GateOptions{
							Mode: GateModeBuffered, HoldbackWindow: 10 * time.Second, HoldbackMaxChunks: 50,
						})
						gw := NewGateWriterWithResponse(gate, rec)
						resp := &http.Response{Body: io.NopCloser(strings.NewReader(reasoningTerminalBody(count, answer, done))), Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)}
						var pc *pendingCapturer
						if pending {
							pc = NewPendingCapturer(64 * 1024)
						}
						capture := audit.NewStreamCapture()
						out := StreamChatWithPendingCapture(context.Background(), gw, resp, "minimax-m3", "minimax-m3", NewNormalizer(), capture, false, nil, pc)
						if pc != nil {
							_, state, ok := pc.Snapshot()
							want := "failed"
							if answer {
								want = "completed"
							}
							if !ok || state.Status != want {
								t.Fatalf("pending capture status=%+v want=%s", state, want)
							}
						}
						if answer {
							if out.Interrupted {
								t.Fatalf("reasoning then answer must succeed: %+v", out)
							}
							if err := gw.Finish(); err != nil {
								t.Fatal(err)
							}
							if !strings.Contains(rec.Body.String(), `"content":"ok"`) || strings.Contains(rec.Body.String(), `"error":`) || strings.Count(rec.Body.String(), "data: [DONE]") != 1 {
								t.Fatalf("answer terminal lost: %q", rec.Body.String())
							}
							return
						}
						if !out.Interrupted || ((done || count <= 50) && (out.Kind != errorsx.KindEmptyResponse || out.Reason != "openai_empty_response")) {
							t.Fatalf("reasoning without an answer returned success: %+v", out)
						}
						_, _, auditDone, interrupted, _ := capture.Snapshot()
						if auditDone || !interrupted {
							t.Fatalf("empty turn audited as completed: done=%v interrupted=%v", auditDone, interrupted)
						}
						if count <= 50 {
							if !out.Resumable || out.ChunkCount != 0 || out.TerminalRendered || rec.Body.Len() != 0 {
								t.Fatalf("uncommitted empty attempt must remain revocable: out=%+v wire=%q", out, rec.Body.String())
							}
							if err := gate.Discard(); err != nil {
								t.Fatalf("empty attempt cannot be discarded: %v", err)
							}
							if err := gw.Finish(); !errors.Is(err, ErrAttemptDiscarded) || rec.Body.Len() != 0 {
								t.Fatalf("discarded terminal escaped on Finish: err=%v wire=%q", err, rec.Body.String())
							}
							return
						}
						// 2026-12-07（211 生产取证轮）：**契约变更**。
						//
						// 此前（缺陷态）：reasoning-only 的回合在**第一个** reasoning
						// 帧就 commit（生产日志逐字「attempt_commit_gate: committing
						// on first semantic frame」、frame_class=4＝FrameClassContent）
						// ⇒ 该尝试被判「已提交」⇒ 判空时不可恢复 ⇒ 渲染一个 error
						// 终态 ⇒ 换不了候选（生产实测「all 1 candidates failed」）
						// ⇒ 客户端看到「upstream completed without an assistant
						// answer」。
						//
						// 现在（修正态）：reasoning 帧**不占 commit 槽** ⇒
						// reasoning-only 的尝试**永不 commit** ⇒ 判空时仍
						// Resumable ⇒ **不渲染** error 终态 ⇒ 交由执行器透明换候选。
						// ⇒ 无论 reasoning 帧有多少（count>50 时 holdback 的 50 帧
						// 上限已过、reasoning 已实时可见），**契约一致**。
						//
						// ★ 可见性取舍（刻意）：count>50 时客户端会先看到一段思考、
						// 随后看到**另一个候选**的答案。reasoning 不是助手答案
						// （r1029 属主裁决 2026-10-17）⇒ 把它焊死成「已提交」才是
						// 缺陷本身。
						if !out.Resumable || out.ChunkCount != 0 || out.TerminalRendered || gate.TerminalRendered() {
							t.Fatalf("reasoning-only attempt must stay revocable (no terminal, failover allowed): out=%+v gate_terminal=%v", out, gate.TerminalRendered())
						}
						if strings.Contains(rec.Body.String(), `"error":`) {
							t.Fatalf("reasoning-only attempt must not render an error terminal: wire=%q", rec.Body.String())
						}
						if err := gate.Discard(); err != nil {
							t.Fatalf("reasoning-only attempt cannot be discarded: %v", err)
						}
						if err := gw.Finish(); !errors.Is(err, ErrAttemptDiscarded) {
							t.Fatalf("discarded reasoning-only terminal escaped on Finish: err=%v", err)
						}
						// ★ 生产形态核对（2026-12-07）：reasoning-only 的尝试在
						// 生产里**不会**走到「已提交 ⇒ resume_blocked ⇒ 补终态」
						// 那条路 —— survival_coordinator.go 的 uncommitted 分支是
						// **Discard掉整段、继续下一候选**（见该文件 ~917 行的
						// 「Uncommitted by construction … Discard defensively」）。
						// ⇒ 修正态下 reasoning-only 永远到不了 coordinator 的
						// renderTerminal；此断言钉住「不会被补第二个终态」。
						//
						// 与生产的可观察差别（刻意）：生产里客户端会先收到一段
						// 思考、随后收到**另一个候选**的答案；旧契约下客户端只
						// 收到一个 error 终态且整轮失败。
						if gate.TerminalRendered() {
							t.Fatal("reasoning-only attempt rendered a terminal; the attempt must stay revocable")
						}
					})
				}
			}
		}
	}
}

func TestReasoningOnlyDisconnectedCaptureIsFailed(t *testing.T) {
	withEarlyEmptyThreshold(t, 3)
	writer := &flusherAfterFirstDisconnectWriter{header: http.Header{}}
	gate := NewAttemptCommitGate(t.Context(), ProtocolOpenAIChat, NewSerializedStreamWriter(writer), GateOptions{Mode: GateModeBuffered, HoldbackWindow: 10 * time.Second, HoldbackMaxChunks: 50})
	gw := NewGateWriterWithResponse(gate, writer)
	pc := NewPendingCapturer(64 * 1024)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(reasoningTerminalBody(60, false, true))), Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)}
	out := StreamChatWithPendingCapture(context.Background(), gw, resp, "minimax-m3", "minimax-m3", NewNormalizer(), nil, false, nil, pc)
	_, state, ok := pc.Snapshot()
	// 2026-12-07（211 生产取证轮）：reasoning-only 的尝试**永不 commit**
	// ⇒ 判空结局保持 Resumable（可透明换候选）⇒ 不渲染终态。
	// pending capture 仍必须是 failed（没有可重放的完整答案）。
	if !out.Interrupted || !out.Resumable || out.TerminalRendered || gate.TerminalRendered() || !ok || state.Status != "failed" {
		t.Fatalf("disconnected reasoning-only turn lost its revocable-empty verdict: out=%+v state=%+v", out, state)
	}
}

type reasoningReadFailure struct{}

func (reasoningReadFailure) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestHeldReasoningReadFailuresKeepZeroVisibleChunks(t *testing.T) {
	withEarlyEmptyThreshold(t, 3)
	for _, count := range []int{25, 30, 49, 50} {
		for _, broken := range []bool{false, true} {
			t.Run(fmt.Sprintf("chunks=%d/broken=%t", count, broken), func(t *testing.T) {
				rec := httptest.NewRecorder()
				gate := NewAttemptCommitGate(t.Context(), ProtocolOpenAIChat, NewSerializedStreamWriter(rec), GateOptions{Mode: GateModeBuffered, HoldbackWindow: 10 * time.Second, HoldbackMaxChunks: 50})
				gw := NewGateWriterWithResponse(gate, rec)
				var body io.Reader = strings.NewReader(strings.Repeat(reasoningProgressFrame, count))
				if broken {
					body = io.MultiReader(body, reasoningReadFailure{})
				}
				resp := &http.Response{Body: io.NopCloser(body), Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)}
				out := StreamChatWithPendingCapture(t.Context(), gw, resp, "minimax-m3", "minimax-m3", NewNormalizer(), nil, false, nil, nil)
				if !out.Interrupted || !out.Resumable || out.ChunkCount != 0 || gate.Committed() || rec.Body.Len() != 0 {
					t.Fatalf("held frames inflated client-visible failure count: out=%+v committed=%v wire=%q", out, gate.Committed(), rec.Body.String())
				}
			})
		}
	}
}

type reasoningTimedReader struct {
	io.Reader
	advance func()
}

func (r reasoningTimedReader) Read(p []byte) (int, error) {
	r.advance()
	return r.Reader.Read(p)
}

func TestReasoningDoneAfterHoldbackTimeWithoutFinish(t *testing.T) {
	withEarlyEmptyThreshold(t, 3)
	for _, count := range []int{8, 60} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			var now atomic.Int64
			now.Store(time.Now().UnixNano())
			initial := now.Load()
			rec := httptest.NewRecorder()
			gate := NewAttemptCommitGate(t.Context(), ProtocolOpenAIChat, NewSerializedStreamWriter(rec), GateOptions{
				Mode: GateModeBuffered, HoldbackWindow: 10 * time.Second, HoldbackMaxChunks: 50,
				Now: func() time.Time { return time.Unix(0, now.Load()) },
			})
			gw := NewGateWriterWithResponse(gate, rec)
			body := io.MultiReader(strings.NewReader(strings.Repeat(reasoningProgressFrame, count)),
				reasoningTimedReader{strings.NewReader(reasoningProgressFrame + "data: [DONE]\n\n"), func() { now.Store(initial + int64(11*time.Second)) }})
			resp := &http.Response{Body: io.NopCloser(body), Request: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)}
			out := StreamChatWithPendingCapture(t.Context(), gw, resp, "minimax-m3", "minimax-m3", NewNormalizer(), nil, false, nil, nil)
			// 2026-12-07（211 生产取证轮）：时间边界（holdback 窗口到期）
			// 不再把 reasoning-only 的尝试判成「已提交」⇒ 仍是可恢复的判空
			// 结局（Resumable=true、无终态）⇒ 执行器可透明换候选。
			if gate.Committed() || !out.Interrupted || out.Kind != errorsx.KindEmptyResponse || !out.Resumable ||
				out.TerminalRendered || gate.TerminalRendered() ||
				strings.Contains(rec.Body.String(), `"error":`) {
				t.Fatalf("time boundary without finish committed a reasoning-only attempt: out=%+v committed=%v wire=%q", out, gate.Committed(), rec.Body.String())
			}
		})
	}
}
