package audit

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/ir"
)

// upstream_finish_reason_test.go — 2026-12-20（211 日志取证轮）：
// finalFinish 兼任「中断码」槽位（MarkInterruptedWithReason 会覆写它），
// 所以被标记为无答案的流读不回自己的 finish_reason。UpstreamFinishReason
// 是只收真实上游 finish_reason 的独立读数。
func TestUpstreamFinishReasonSurvivesInterruptionMark(t *testing.T) {
	c := NewStreamCapture()
	if got := c.UpstreamFinishReason(); got != "" {
		t.Fatalf("fresh capture: UpstreamFinishReason() = %q, want empty", got)
	}

	c.ObserveChunk(&ir.StreamChunk{Type: ir.ChunkTypeDelta, Delta: &ir.StreamDelta{}, FinishReason: "stop"})
	c.ObservePayload("{}", "length", false)
	if got := c.UpstreamFinishReason(); got != "length" {
		t.Fatalf("UpstreamFinishReason() after two finish reasons = %q, want the latest (length)", got)
	}

	// Marking the interruption overwrites finalFinish, not the upstream reason.
	c.MarkInterruptedWithReason("openai_empty_response")
	if got := c.FinalFinishReason(); got != "openai_empty_response" {
		t.Fatalf("FinalFinishReason() = %q, want the interruption code (legacy slot unchanged)", got)
	}
	if got := c.UpstreamFinishReason(); got != "length" {
		t.Fatalf("UpstreamFinishReason() after interruption mark = %q, want length", got)
	}

	// An interruption code observed as a payload finish reason must not leak
	// into the upstream slot either.
	c2 := NewStreamCapture()
	c2.ObservePayload("{}", "stream_timeout", false)
	if got := c2.UpstreamFinishReason(); got != "" {
		t.Fatalf("UpstreamFinishReason() = %q for an interruption code, want empty", got)
	}

	// Reset starts a new attempt: the upstream reason is cleared with the
	// other per-attempt counters.
	c.Reset()
	if got := c.UpstreamFinishReason(); got != "" {
		t.Fatalf("UpstreamFinishReason() after Reset = %q, want empty", got)
	}
}

func TestUpstreamFinishReasonNilSafe(t *testing.T) {
	var c *StreamCapture
	if got := c.UpstreamFinishReason(); got != "" {
		t.Fatalf("nil capture: UpstreamFinishReason() = %q, want empty", got)
	}
}
