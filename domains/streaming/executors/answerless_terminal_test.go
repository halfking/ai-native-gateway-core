package executors

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/ir"
)

// answerless_terminal_test.go — 2026-12-20（211 日志取证轮）：无答案终态的
// 错误映射与客户端文案（纯函数层；管道层见 answerless_terminal_pipeline_test.go）。

func TestDispatchErrToExecuteError_AnswerlessTerminalKeepsRealKind(t *testing.T) {
	cause := &streamInterruptedError{reason: "openai_empty_response", credentialID: 42, resumable: true, kind: errorsx.KindEmptyResponse}
	terminal := &dispatch.ExhaustedError{
		Cause:    fmt.Errorf("%w: %w", dispatch.ErrAnswerlessTerminal, cause),
		Attempts: []dispatch.ExhaustionAttempt{{Model: "MiniMax-M3.1-Flash", CredentialID: 42, Reason: "empty_response"}},
	}
	ee := dispatchErrToExecuteError(terminal)
	if !ee.Exhausted || !ee.AnswerlessTerminal {
		t.Fatalf("ExecuteError = Exhausted:%v AnswerlessTerminal:%v, want true/true", ee.Exhausted, ee.AnswerlessTerminal)
	}
	if ee.LastKind != errorsx.KindEmptyResponse {
		t.Fatalf("LastKind = %q, want %q — the real kind must not be flattened to transient", ee.LastKind, errorsx.KindEmptyResponse)
	}

	// Negative control: an exhausted empty stream WITHOUT the answerless flag
	// keeps the pre-existing mapping (transient) — the ladder kinds are untouched.
	ee = dispatchErrToExecuteError(&dispatch.ExhaustedError{
		Cause:    &streamInterruptedError{reason: "empty_stream_no_content", resumable: true, kind: errorsx.KindEmptyResponse},
		Attempts: []dispatch.ExhaustionAttempt{{Model: "m", CredentialID: 1, Reason: "empty_response"}},
	})
	if ee.AnswerlessTerminal || ee.LastKind != errorsx.KindTransient {
		t.Fatalf("non-answerless empty stream = AnswerlessTerminal:%v LastKind:%q, want false/transient", ee.AnswerlessTerminal, ee.LastKind)
	}
}

func TestNewAnswerlessTerminalDetail(t *testing.T) {
	eight := 8192
	tests := []struct {
		name              string
		finish            string
		tokens            *int
		reasoningChunks   int
		budget            int
		wantMsgHas        string
		wantHintHas       string
		wantReasonHas     string
		wantReasoningOnly bool
	}{
		{
			name: "budget exhausted (211 MiniMax shape)", finish: "length", tokens: &eight, reasoningChunks: 300, budget: 8192,
			wantMsgHas: "used up its output budget", wantHintHas: "max_tokens", wantReasonHas: "finish_reason=length", wantReasoningOnly: true,
		},
		{
			name: "anthropic max_tokens", finish: "max_tokens", tokens: &eight, reasoningChunks: 0, budget: 1024,
			wantMsgHas: "used up its output budget", wantHintHas: "max_tokens", wantReasonHas: "finish_reason=max_tokens", wantReasoningOnly: true,
		},
		{
			name: "reasoning only then stop", finish: "stop", tokens: &eight, reasoningChunks: 12, budget: 0,
			wantMsgHas: "emitted reasoning only", wantHintHas: "reasoning effort", wantReasonHas: "finish_reason=stop", wantReasoningOnly: true,
		},
		{
			name: "no content at all", finish: "stop", tokens: nil, reasoningChunks: 0, budget: 64,
			wantMsgHas: "ended the response without an assistant answer", wantHintHas: "Switch to another model", wantReasonHas: "finish_reason=stop", wantReasoningOnly: false,
		},
		{
			name: "finish reason unknown", finish: "", tokens: nil, reasoningChunks: 0, budget: 0,
			wantMsgHas: "ended the response without an assistant answer", wantHintHas: "Switch to another model", wantReasonHas: "finish_reason=unknown", wantReasoningOnly: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := newAnswerlessTerminalDetail("MiniMax-M3.1-Flash", tc.finish, tc.tokens, tc.reasoningChunks, tc.budget)
			for label, pair := range map[string][2]string{
				"message": {d.Message, tc.wantMsgHas}, "hint": {d.Hint, tc.wantHintHas}, "reason": {d.Reason, tc.wantReasonHas},
			} {
				if !strings.Contains(pair[0], pair[1]) {
					t.Errorf("%s = %q, want it to contain %q", label, pair[0], pair[1])
				}
			}
			if !strings.Contains(d.Message, "MiniMax-M3.1-Flash") {
				t.Errorf("message = %q, want the model name", d.Message)
			}
			if d.ReasoningOnly != tc.wantReasoningOnly {
				t.Errorf("ReasoningOnly = %v, want %v", d.ReasoningOnly, tc.wantReasoningOnly)
			}
			// The numbers must agree with the inputs.
			if tc.tokens != nil && d.CompletionTokens != *tc.tokens {
				t.Errorf("CompletionTokens = %d, want %d", d.CompletionTokens, *tc.tokens)
			}
			if d.OutputBudget != tc.budget {
				t.Errorf("OutputBudget = %d, want %d", d.OutputBudget, tc.budget)
			}
			if tc.budget > 0 && !strings.Contains(d.Reason, fmt.Sprintf("max_tokens=%d", tc.budget)) {
				t.Errorf("reason = %q, want the requested budget", d.Reason)
			}
			for _, s := range []string{d.Message, d.Reason, d.Hint} {
				if s != strings.TrimSpace(s) || s == "" {
					t.Errorf("client-facing text must be non-empty and trimmed: %q", s)
				}
			}
			if full := d.ClientError(); !strings.Contains(full, d.Message) || !strings.Contains(full, d.Hint) {
				t.Errorf("ClientError() = %q, want message + reason + hint", full)
			}
		})
	}
}

func TestAnswerlessTerminalDetailOfFallback(t *testing.T) {
	d := AnswerlessTerminalDetailOf(&ExecuteError{AnswerlessTerminal: true})
	if d == nil || d.Message == "" || d.Hint == "" {
		t.Fatalf("fallback detail = %+v, want non-empty message and hint", d)
	}
	// 2026-12-22（answerless 无感切换轮）：fallback 文案改为「已重试并切换
	// 全部候选后仍复现」——旧文案「did not retry」与新终态语义相反。
	if got := (&ExecuteError{AnswerlessTerminal: true}).AnswerlessTerminalClientError(); !strings.Contains(got, "retried") ||
		!strings.Contains(got, "switched") || strings.Contains(got, "did not retry") {
		t.Errorf("fallback client error = %q, want it to state that the gateway retried and switched candidates", got)
	}
	if d := AnswerlessTerminalDetailOf(nil); d == nil {
		t.Fatal("nil-safe: want a non-nil fallback detail")
	}
}

func TestRequestedOutputBudget(t *testing.T) {
	tests := []struct {
		body string
		want int
	}{
		{`{"model":"m","max_tokens":8192}`, 8192},
		{`{"model":"m","max_completion_tokens":4096,"max_tokens":1000}`, 4096},
		{`{"model":"m","messages":[{"role":"user","content":"` + strings.Repeat("x", 200000) + `"}]}`, 0},
		{`{"model":"m","max_tokens":"8192"}`, 0},
		{`not json`, 0},
		{``, 0},
	}
	for _, tc := range tests {
		if got := requestedOutputBudget([]byte(tc.body)); got != tc.want {
			t.Errorf("requestedOutputBudget(%.40s…) = %d, want %d", tc.body, got, tc.want)
		}
	}
}

func TestBuildAnswerlessTerminalDetailReadsCapture(t *testing.T) {
	params := &ExecParams{ClientModel: "MiniMax-M3.1-Flash", BodyBytes: []byte(`{"max_tokens":16}`)}
	d := buildAnswerlessTerminalDetail(params)
	if d.FinishReason != "" || d.OutputBudget != 16 {
		t.Fatalf("detail without capture = %+v, want no finish reason and the body's budget 16", d)
	}

	// A capture that saw finish_reason=length, 16 completion tokens and two
	// reasoning frames, and was then marked interrupted with the answerless
	// reason: the detail must read the upstream finish reason, not the
	// interruption code that FinalFinishReason() now holds.
	capture := audit.NewStreamCapture()
	capture.ObserveChunk(&ir.StreamChunk{Type: ir.ChunkTypeUsage, Usage: &ir.StreamUsage{CompletionTokens: 16}})
	capture.ObservePayload("{}", "length", false)
	capture.RecordReasoningChunkSent()
	capture.RecordReasoningChunkSent()
	capture.MarkInterruptedWithReason("openai_empty_response")
	if capture.FinalFinishReason() != "openai_empty_response" {
		t.Fatalf("precondition: FinalFinishReason() = %q, want the interruption code", capture.FinalFinishReason())
	}
	params.Capture = capture
	d = buildAnswerlessTerminalDetail(params)
	if d.FinishReason != "length" || d.CompletionTokens != 16 || d.OutputBudget != 16 || !d.ReasoningOnly {
		t.Fatalf("detail = %+v, want finish=length tokens=16 budget=16 reasoning_only", d)
	}
	if !strings.Contains(d.Hint, "max_tokens") {
		t.Fatalf("hint = %q, want the output-budget advice for finish_reason=length", d.Hint)
	}
}
