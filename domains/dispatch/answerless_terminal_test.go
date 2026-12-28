package dispatch

// answerless_terminal_test.go — 2026-12-22（answerless 无感切换轮）。
//
// 2026-12-20 旧契约（answerless 首现即终态）被推翻：有终态无答案是可恢复
// 证据，按 KindEmptyResponse 的梯子走。2026-12-22 统一节点重试策略后：
// 每个节点先同节点重试一次（共 2 次请求，间隔 ≥5s），再切换到下一个可用
// 节点；全部候选走完一轮后才以 ErrAnswerlessTerminal 专属终态结束（不是
// attempt_cap 溢出）。

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

func answerlessOutcome() ForwardOutcome {
	return ForwardOutcome{
		Err:                errors.New("stream_interrupted: openai_empty_response"),
		ErrorKind:          string(errorsx.KindEmptyResponse),
		AnswerlessTerminal: true,
	}
}

// TestPlanAfterFailure_AnswerlessTerminalFollowsRetryLadder 规划层（纯函数）。
func TestPlanAfterFailure_AnswerlessTerminalFollowsRetryLadder(t *testing.T) {
	cfg := Config{RetryPerCredential: 2}

	// Budget left: same-node retry with the answerless-specific reason.
	qr := planQR("answerless-retry")
	d := PlanAfterFailure(qr, answerlessOutcome(), cfg)
	if d.Action != NextActionRetrySameCred || d.Reason != errorsx.ReasonAnswerlessRetry {
		t.Fatalf("answerless terminal with budget = %+v, want %v(%s)", d, NextActionRetrySameCred, errorsx.ReasonAnswerlessRetry)
	}

	// Budget exhausted: falls through to the sibling switch with the
	// answerless-specific switch reason.
	qr.CredRetryCount = 2
	d = PlanAfterFailure(qr, answerlessOutcome(), cfg)
	if d.Action != "" || d.Reason != errorsx.ReasonAnswerlessSwitch {
		t.Fatalf("answerless terminal with budget exhausted = %+v, want fall-through(%s)", d, errorsx.ReasonAnswerlessSwitch)
	}

	// Negative control: the same kind without the flag keeps the ordinary
	// empty-response reasons.
	d = PlanAfterFailure(planQR("empty-ladder"), ForwardOutcome{
		Err:       errors.New("stream_interrupted: empty_stream_no_content"),
		ErrorKind: string(errorsx.KindEmptyResponse),
	}, cfg)
	if d.Action != NextActionRetrySameCred || d.Reason != "precommit_transient_retry" {
		t.Fatalf("empty_response without the flag = %+v, want %v(precommit_transient_retry)", d, NextActionRetrySameCred)
	}
}

// TestPlanSwitchCredCandidateLevel pins the candidate-level exclusion: two raw
// models served by the same credential (211 minimax-m3.1-flash: credential 42
// serves Flash and Flash-Preview) are distinct failover candidates.
func TestPlanSwitchCredCandidateLevel(t *testing.T) {
	flash := CredentialRef{ProviderID: 14, CredentialID: 42, Vendor: "minimax",
		RawModel: "MiniMax-M3.1-Flash", BindingModel: "MiniMax-M3.1-Flash", ConcurrencyMode: ModeConcurrency, ConcurrencyLimit: 5}
	preview := CredentialRef{ProviderID: 14, CredentialID: 42, Vendor: "minimax",
		RawModel: "MiniMax-M3.1-Flash-Preview", BindingModel: "MiniMax-M3.1-Flash-Preview", ConcurrencyMode: ModeConcurrency, ConcurrencyLimit: 5}

	qr := planQR("cand-switch")
	qr.AllowProviderChange = true
	qr.markTriedCandidate(flash)
	next, _ := PlanSwitchCred(qr, []CredentialRef{flash, preview})
	if next == nil || next.RawModel != preview.RawModel {
		t.Fatalf("next = %+v, want the same-credential sibling raw model %q", next, preview.RawModel)
	}
	// A whole-credential exclusion still wins over candidate-level marks.
	qr.markTriedCredential(42)
	if next, _ := PlanSwitchCred(qr, []CredentialRef{flash, preview}); next != nil {
		t.Fatalf("next = %+v, want nil once the credential is excluded wholesale", next)
	}
}

// TestPipeline_AnswerlessTerminalSwitchesToSibling 管道层：首个候选无答案 ⇒
// 先同节点重试一次（共 2 次请求），仍无答案后无感切到兄弟候选并成功；
// thinking 通道收到重试与切换通知。
func TestPipeline_AnswerlessTerminalSwitchesToSibling(t *testing.T) {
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
		return ForwardOutcome{}
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("answerless-switch", "t", "m", context.Background(), nil)
	qr.RetryPerCredential = 1
	qr.AllowProviderChange = true
	notices := collectNotices(qr)

	res, err := p.Submit(context.Background(), qr)
	if err != nil || res == nil {
		t.Fatalf("answerless on cred1 must switch to the sibling cred2, got res=%v err=%v", res, err)
	}
	if got := f.forwardCalls[1]; got != 2 {
		t.Fatalf("cred1 calls = %d, want 2 (initial + one same-node retry)", got)
	}
	if got := f.forwardCalls[2]; got != 1 {
		t.Fatalf("sibling cred2 calls = %d, want 1", got)
	}
	var n DispatchNotice
	for i := 0; i < 3; i++ {
		n = readNotice(t, notices, 2*time.Second)
		if n.Kind == NoticeKindNodeSwitch {
			break
		}
	}
	if n.Kind != NoticeKindNodeSwitch {
		t.Fatalf("notice kind = %q, want %q (thinking channel switch notice)", n.Kind, NoticeKindNodeSwitch)
	}
	if n.FromCredentialID != 1 || n.ToCredentialID != 2 {
		t.Fatalf("notice cred transition = %d->%d, want 1->2", n.FromCredentialID, n.ToCredentialID)
	}
	if n.ErrorKind != string(errorsx.KindEmptyResponse) {
		t.Errorf("notice error_kind = %q, want %q", n.ErrorKind, errorsx.KindEmptyResponse)
	}
	if !strings.Contains(n.Message, "empty_response") || !strings.Contains(n.Message, "切换") {
		t.Errorf("notice message = %q, want it to mention empty_response and the switch", n.Message)
	}
}

func TestNodeSwitchNoticeFinishesBeforeSiblingResponse(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	started := make(chan struct{}, 1)
	f := &fakeDeps{refsByModel: map[string][]CredentialRef{"m": {
		cred(1, ModeConcurrency, 5), cred(2, ModeConcurrency, 5),
	}}, forwardCalls: map[int]int{}}
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
		if c.CredentialID == 1 {
			return answerlessOutcome()
		}
		started <- struct{}{}
		return ForwardOutcome{}
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()
	qr := NewQueuedRequest("notice-before-response", "t", "m", context.Background(), nil)
	qr.AllowProviderChange = true
	qr.OnNodeSwitchSummary = func(string) { panic("diagnostic callback failed") }
	qr.OnDispatchNotice = func(n DispatchNotice) {
		if n.Kind == NoticeKindNodeSwitch {
			close(entered)
			<-release
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := p.Submit(context.Background(), qr)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("node switch notice missing")
	}
	select {
	case <-started:
		t.Error("sibling started while notice was writing response headers")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("sibling did not resume")
	}
}

// TestPipeline_AnswerlessTerminalRetriesThenEndsWhenNoSibling 管道层：没有兄弟
// 候选时，先在原节点重试到预算耗尽，全部耗尽后才以 ErrAnswerlessTerminal
// 专属终态结束；尝试摘要全为 empty_response，journal tail 为 failed(empty_response)。
func TestPipeline_AnswerlessTerminalRetriesThenEndsWhenNoSibling(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{"m": {
			cred(1, ModeConcurrency, 5),
		}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, _ CredentialRef) ForwardOutcome {
		return answerlessOutcome()
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("answerless-exhaust", "t", "m", context.Background(), nil)
	qr.RetryPerCredential = 1
	qr.AllowProviderChange = true
	res, err := p.Submit(context.Background(), qr)
	if err == nil || res != nil {
		t.Fatalf("answerless must end after retries are exhausted, got res=%v err=%v", res, err)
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
	if len(ex.Attempts) != 2 {
		t.Fatalf("attempt summary = %+v, want 2 attempts (initial + 1 same-node retry)", ex.Attempts)
	}
	for i, a := range ex.Attempts {
		if a.Reason != string(errorsx.KindEmptyResponse) {
			t.Errorf("attempt[%d].Reason = %q, want %q", i, a.Reason, errorsx.KindEmptyResponse)
		}
	}
	if got := f.forwardCalls[1]; got != 2 {
		t.Fatalf("cred1 calls = %d, want 2 (initial + 1 same-node retry)", got)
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

// TestPipeline_AnswerlessTerminalSwitchesRawModelSameCredential covers the 211
// minimax-m3.1-flash shape: one credential serves two raw models of the same
// client model; an answerless outcome on the first raw model retries once on
// that node, then switches to the sibling raw model on the same credential
// instead of ending.
func TestPipeline_AnswerlessTerminalSwitchesRawModelSameCredential(t *testing.T) {
	flash := CredentialRef{ProviderID: 14, CredentialID: 42, Vendor: "minimax",
		RawModel: "MiniMax-M3.1-Flash", BindingModel: "MiniMax-M3.1-Flash", ConcurrencyMode: ModeConcurrency, ConcurrencyLimit: 5}
	preview := CredentialRef{ProviderID: 14, CredentialID: 42, Vendor: "minimax",
		RawModel: "MiniMax-M3.1-Flash-Preview", BindingModel: "MiniMax-M3.1-Flash-Preview", ConcurrencyMode: ModeConcurrency, ConcurrencyLimit: 5}

	calls := map[string]int{}
	p := NewPipeline(Deps{
		RouteFunc: func(_ context.Context, qr *QueuedRequest) ([]CredentialRef, error) {
			out := make([]CredentialRef, 0, 2)
			for _, r := range []CredentialRef{flash, preview} {
				if !qr.HasTriedCandidate(r) {
					out = append(out, r)
				}
			}
			return out, nil
		},
		ModelResolveFunc: func(_ context.Context, requested string, _ []string) (string, []string, error) {
			return requested, nil, nil
		},
		ForwardFunc: func(_ context.Context, qr *QueuedRequest, ref CredentialRef) ForwardOutcome {
			calls[ref.RawModel]++
			if ref.RawModel == flash.RawModel {
				return answerlessOutcome()
			}
			return ForwardOutcome{Result: "ok:" + ref.RawModel}
		},
		AllowModelChange: false,
	})
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("answerless-rawmodel-switch", "t", "MiniMax-M3.1-Flash", context.Background(), nil)
	qr.ResolvedModel = "MiniMax-M3.1-Flash"
	qr.RetryPerCredential = 1
	qr.AllowProviderChange = true
	notices := collectNotices(qr)

	res, err := p.Submit(context.Background(), qr)
	if err != nil || res == nil {
		t.Fatalf("answerless Flash must switch to Flash-Preview on the same credential, got res=%v err=%v", res, err)
	}
	// ★ 2026-12-22（审计轮 · F3）：同节点的第 2 次请求改投**兄弟 raw model**
	//   —— 不再重复那个必然再失败一次的空答案调用。节点总请求数仍是 2 次
	//   （每节点 2 次的口径不变），只是这两次落在同凭据的两个 raw model 上。
	if calls[flash.RawModel] != 1 || calls[preview.RawModel] != 1 {
		t.Fatalf("calls = %v, want Flash=1 (no repeated answerless call) Preview=1 (the node's second attempt)", calls)
	}
	// The switch notice rides the thinking channel even when the credential ID
	// does not change; the message still names the empty_response cause.
	var n DispatchNotice
	for i := 0; i < 3; i++ {
		n = readNotice(t, notices, 2*time.Second)
		if n.Kind == NoticeKindNodeSwitch {
			break
		}
	}
	if n.Kind != NoticeKindNodeSwitch || !strings.Contains(n.Message, "empty_response") {
		t.Fatalf("notice = %+v, want node_switch mentioning empty_response", n)
	}
}

// TestPipeline_AnswerlessTerminalKeepsEnvelopeAtAttemptCap 钉测
// 2026-12-22（12h 审计轮 · F1）：answerless 形态在 attempt cap 上**不能**
// 退化成 attempt_cap 信封。
//
// ★ 缺陷形态：planner.go 的 attempt cap 早退（AttemptCount >= maxAttempts ⇒
//
//	reasonAttemptCap）会**抢先**于中央策略命中 ⇒ failover 的 answerless
//	分支（原先只判 d.Reason == ReasonAnswerlessTerminal）不命中 ⇒ 终态信封
//	丢失 ErrAnswerlessTerminal ⇒ 执行器
//	`errors.Is(err, dispatch.ErrAnswerlessTerminal)` 不命中 ⇒ 客户端拿不到
//	400 + retryable=false + 可执行办法，被降级成 503/transient。
//
// ⇒ 修法（failover.go）：answerless 形态（out.AnswerlessTerminal）在
//
//	attempt cap 的 reason 下也走 answerless 专属收官。
//
// ★ 负控：同一 cap 上**非** answerless 形态仍走 attempt_cap（不误判）。
func TestPipeline_AnswerlessTerminalKeepsEnvelopeAtAttemptCap(t *testing.T) {
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {cred(1, ModeConcurrency, 5)}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, _ CredentialRef) ForwardOutcome {
		return answerlessOutcome()
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("answerless-cap", "t", "m", context.Background(), nil)
	qr.RetryPerCredential = 1
	qr.AllowProviderChange = true
	// 把总尝试数推到上限 ⇒ 下一次失败即命中 attempt cap 早退。
	qr.AttemptCount = maxAttempts

	res, err := p.Submit(context.Background(), qr)
	if err == nil || res != nil {
		t.Fatalf("answerless at the attempt cap must end the request, got res=%v err=%v", res, err)
	}
	if !errors.Is(err, ErrAnswerlessTerminal) {
		t.Fatalf("terminal error lost the ErrAnswerlessTerminal envelope at the attempt cap: %v", err)
	}
	if errors.Is(err, ErrOverflow) {
		t.Fatalf("an answerless terminal is not a queue overflow: %v", err)
	}
	// journal 尾读 failed(empty_response)，不是 attempt_cap 词汇。
	entries := qr.JournalSnapshot()
	if len(entries) == 0 {
		t.Fatal("empty journal")
	}
	tail := entries[len(entries)-1]
	if tail.Action != NextActionFailed || tail.ErrorKind != string(errorsx.KindEmptyResponse) {
		t.Fatalf("journal tail = %+v, want failed(empty_response) — not the attempt_cap vocabulary", tail)
	}

	// 负控：同样的 cap，非 answerless 形态必须仍是 attempt_cap。
	f2 := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {cred(1, ModeConcurrency, 5)}},
		forwardCalls: map[int]int{},
	}
	f2.forwardFn = func(_ context.Context, _ *QueuedRequest, _ CredentialRef) ForwardOutcome {
		return ForwardOutcome{Err: errors.New("upstream 500"), ErrorKind: string(errorsx.KindTransient)}
	}
	p2 := f2.pipeline()
	p2.Start()
	defer p2.Stop()

	qr2 := NewQueuedRequest("plain-cap", "t", "m", context.Background(), nil)
	qr2.RetryPerCredential = 1
	qr2.AllowProviderChange = true
	qr2.AttemptCount = maxAttempts

	_, err2 := p2.Submit(context.Background(), qr2)
	if err2 == nil {
		t.Fatal("non-answerless at the attempt cap must fail")
	}
	if errors.Is(err2, ErrAnswerlessTerminal) {
		t.Fatalf("a non-answerless attempt-cap terminal must not carry the answerless envelope: %v", err2)
	}
}
