package dispatch

// answerless_terminal_test.go — 2026-12-20（211 日志取证轮）。
//
// 流式「有终态无答案」（上游用自己的终态收尾却没有助手答案）在 211 的 21 天
// 实证：openai_empty_response 11,553 次尝试 / anthropic_empty_response 362 次，
// 同节点重试与兄弟切换**一次都没有**救回请求。规划层必须把它落成请求终态，
// 搬运层必须用专用终态（不是 attempt_cap 溢出信封），兄弟候选一次都不碰。

import (
	"context"
	"errors"
	"testing"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

func answerlessOutcome() ForwardOutcome {
	return ForwardOutcome{
		Err:                errors.New("stream_interrupted: openai_empty_response"),
		ErrorKind:          string(errorsx.KindEmptyResponse),
		AnswerlessTerminal: true,
	}
}

// TestPlanAfterFailure_AnswerlessTerminalEndsRequest 规划层（纯函数）。
func TestPlanAfterFailure_AnswerlessTerminalEndsRequest(t *testing.T) {
	cfg := Config{RetryPerCredential: 2} // 给足同节点重试预算，证明它不会被用掉

	d := PlanAfterFailure(planQR("answerless-terminal"), answerlessOutcome(), cfg)
	if d.Action != NextActionFailed || d.Reason != errorsx.ReasonAnswerlessTerminal {
		t.Fatalf("answerless terminal = %+v, want failed(%s)", d, errorsx.ReasonAnswerlessTerminal)
	}

	// Negative control: the same kind without the flag keeps the retry ladder.
	d = PlanAfterFailure(planQR("empty-ladder"), ForwardOutcome{
		Err:       errors.New("stream_interrupted: empty_stream_no_content"),
		ErrorKind: string(errorsx.KindEmptyResponse),
	}, cfg)
	if d.Action != NextActionRetrySameCred {
		t.Fatalf("empty_response without the flag = %+v, want %v (ladder unchanged)", d, NextActionRetrySameCred)
	}
}

// TestPipeline_AnswerlessTerminalEndsOnFirstAttempt 管道层（端到端）：第一个
// 候选回无答案终态 ⇒ 请求当场结束；兄弟候选一次都不碰（哪怕它能成功）；
// 终态错误带 ErrAnswerlessTerminal、尝试摘要恰一条且原因是 empty_response
// （不是 attempt_cap）。
func TestPipeline_AnswerlessTerminalEndsOnFirstAttempt(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{"m": {
			cred(1, ModeConcurrency, 5),
			cred(2, ModeConcurrency, 5),
		}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
		if c.CredentialID == 1 {
			return answerlessOutcome()
		}
		// The sibling would have served the request — it must never be asked.
		return ForwardOutcome{}
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("answerless-first-attempt", "t", "m", context.Background(), nil)
	qr.RetryPerCredential = 2
	qr.AllowProviderChange = true
	res, err := p.Submit(context.Background(), qr)
	if err == nil || res != nil {
		t.Fatalf("answerless terminal must end the request on the first attempt, got res=%v err=%v", res, err)
	}
	if !errors.Is(err, ErrAnswerlessTerminal) {
		t.Fatalf("terminal error does not carry ErrAnswerlessTerminal: %v", err)
	}
	if errors.Is(err, ErrOverflow) {
		t.Fatalf("an answerless terminal is not a queue overflow: %v", err)
	}
	ex, ok := AsExhaustedError(err)
	if !ok {
		t.Fatalf("terminal error should be the aggregate ExhaustedError, got %T: %v", err, err)
	}
	if len(ex.Attempts) != 1 || ex.Attempts[0].Reason != string(errorsx.KindEmptyResponse) {
		t.Fatalf("attempt summary = %+v, want exactly one empty_response attempt", ex.Attempts)
	}
	if got := f.forwardCalls[1]; got != 1 {
		t.Fatalf("cred1 calls = %d, want 1 (no same-node retry)", got)
	}
	if got := f.forwardCalls[2]; got != 0 {
		t.Fatalf("sibling cred2 calls = %d, want 0 (no sibling switch for an answerless terminal)", got)
	}
	entries := qr.JournalSnapshot()
	if len(entries) == 0 {
		t.Fatal("empty journal")
	}
	tail := entries[len(entries)-1]
	if tail.Action != NextActionFailed || tail.ErrorKind != string(errorsx.KindEmptyResponse) {
		t.Fatalf("journal tail = %+v, want failed(empty_response) — not the attempt_cap vocabulary", tail)
	}
}
