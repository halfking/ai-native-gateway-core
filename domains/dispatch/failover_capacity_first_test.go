package dispatch

// failover_capacity_first_test.go — 2026-12-22（节点重试/循环轮）。
//
// 产品策略：
//   - 每个节点最多请求 2 次（首次 + 重试 1 次），重试间隔 ≥5 秒；
//   - 同节点重试耗尽后切下一个可用节点；
//   - 所有可用节点各走完 2 次仍失败 ⇒ 完成一轮循环后终态。
//
// 旧版对容量信号（429/503 concurrent/upstream_overloaded）与 answerless
// 终端走「有空闲兄弟就跳过同节点重试直接切」的特例；本轮统一为所有可重试
// 失败都先在本节点重试一次（≥5s）再切，避免任何节点只请求一次就被放弃。

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// TestPipeline_RetrySameNodeOnceThenSucceed 容量类信号先在本节点重试一次
// （共 2 次请求），重试成功则不切换兄弟。
func TestPipeline_RetrySameNodeOnceThenSucceed(t *testing.T) {
	for _, kind := range []errorsx.ErrorKind{errorsx.KindConcurrent, errorsx.KindUpstreamOverloaded} {
		f := &fakeDeps{
			refsByModel: map[string][]CredentialRef{"m": {
				cred(1, ModeConcurrency, 5),
				cred(2, ModeConcurrency, 5),
			}},
			forwardCalls: map[int]int{},
		}
		f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == 1 && f.forwardCalls[1] == 1 {
				return ForwardOutcome{Err: errors.New("upstream 429/503"), ErrorKind: string(kind), HTTPStatus: 429}
			}
			return ForwardOutcome{}
		}
		p := f.pipeline()
		p.Start()

		qr := NewQueuedRequest("retry-success-"+string(kind), "t", "m", context.Background(), nil)
		res, err := p.Submit(context.Background(), qr)
		p.Stop()
		if err != nil {
			t.Fatalf("%s: expected same-node retry to succeed, got err: %v", kind, err)
		}
		if res != "ok:cred1:call2" {
			t.Fatalf("%s: expected cred1 second call to serve, got %v", kind, res)
		}
		if got := f.forwardCalls[1]; got != 2 {
			t.Fatalf("%s: cred1 calls = %d, want 2 (initial + one retry)", kind, got)
		}
		if got := f.forwardCalls[2]; got != 0 {
			t.Fatalf("%s: cred2 must not be touched when retry succeeds, calls=%d", kind, got)
		}
	}
}

// TestPipeline_CapacityExhaustsNodeThenSwitches 容量类信号在节点上失败两次
// （首次 + 重试）后切换到下一个可用节点并成功；每个节点恰好 2 次。
func TestPipeline_CapacityExhaustsNodeThenSwitches(t *testing.T) {
	for _, kind := range []errorsx.ErrorKind{errorsx.KindConcurrent, errorsx.KindUpstreamOverloaded} {
		f := &fakeDeps{
			refsByModel: map[string][]CredentialRef{"m": {
				cred(1, ModeConcurrency, 5),
				cred(2, ModeConcurrency, 5),
			}},
			forwardCalls: map[int]int{},
		}
		f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == 1 {
				return ForwardOutcome{Err: errors.New("upstream 429/503"), ErrorKind: string(kind), HTTPStatus: 429}
			}
			return ForwardOutcome{}
		}
		p := f.pipeline()
		p.Start()

		qr := NewQueuedRequest("exhaust-switch-"+string(kind), "t", "m", context.Background(), nil)
		res, err := p.Submit(context.Background(), qr)
		p.Stop()
		if err != nil {
			t.Fatalf("%s: expected sibling to serve, got err: %v", kind, err)
		}
		if res != "ok:cred2:call1" {
			t.Fatalf("%s: expected cred2 first call to serve, got %v", kind, res)
		}
		if got := f.forwardCalls[1]; got != 2 {
			t.Fatalf("%s: failed cred1 must be tried exactly twice, calls=%d", kind, got)
		}
		if got := f.forwardCalls[2]; got != 1 {
			t.Fatalf("%s: sibling cred2 must be tried once, calls=%d", kind, got)
		}
		if !qr.hasTriedCredential(1) || qr.hasTriedCredential(2) {
			t.Fatalf("%s: tried set = %v, want only cred1", kind, qr.TriedCredentials)
		}
	}
}

// TestPipeline_AnswerlessRetriesSameNodeThenSwitches answerless 终端同样先
// 同节点重试一次；两次都无答案才切兄弟。
func TestPipeline_AnswerlessRetriesSameNodeThenSwitches(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{"m": {
			cred(1, ModeConcurrency, 5),
			cred(2, ModeConcurrency, 5),
		}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
		if c.CredentialID == 1 {
			return ForwardOutcome{
				Err:                errors.New("stream_interrupted: openai_empty_response"),
				ErrorKind:          string(errorsx.KindEmptyResponse),
				AnswerlessTerminal: true,
			}
		}
		return ForwardOutcome{}
	}
	p := f.pipeline()
	p.Start()

	qr := NewQueuedRequest("answerless-retry-switch", "t", "m", context.Background(), nil)
	res, err := p.Submit(context.Background(), qr)
	p.Stop()
	if err != nil {
		t.Fatalf("expected sibling to answer, got err: %v", err)
	}
	if res != "ok:cred2:call1" {
		t.Fatalf("expected cred2 first call, got %v", res)
	}
	if got := f.forwardCalls[1]; got != 2 {
		t.Fatalf("answerless cred1 calls = %d, want 2", got)
	}
	if got := f.forwardCalls[2]; got != 1 {
		t.Fatalf("answerless sibling calls = %d, want 1", got)
	}
}

// TestPipeline_AllNodesTriedTwiceThenTerminal 所有可用节点都各试 2 次，且每个
// 节点都失败后，完成一轮循环即终态（不会跳过任何节点）。
func TestPipeline_AllNodesTriedTwiceThenTerminal(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{"m": {
			cred(1, ModeConcurrency, 5),
			cred(2, ModeConcurrency, 5),
			cred(3, ModeConcurrency, 5),
		}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, _ CredentialRef) ForwardOutcome {
		return ForwardOutcome{Err: errors.New("upstream 503"), ErrorKind: string(errorsx.KindConcurrent), HTTPStatus: 503}
	}
	p := f.pipeline()
	p.Start()

	qr := NewQueuedRequest("all-nodes-twice", "t", "m", context.Background(), nil)
	_, err := p.Submit(context.Background(), qr)
	p.Stop()
	if err == nil {
		t.Fatal("expected terminal error after one full cycle")
	}
	for id := 1; id <= 3; id++ {
		if got := f.forwardCalls[id]; got != 2 {
			t.Fatalf("cred%d calls = %d, want 2", id, got)
		}
	}
}

// captureScheduler records the scheduled retry_at without firing it, so the
// test can assert the >=5s floor deterministically and release it manually.
type captureScheduler struct {
	ch chan retryCapture
}

type retryCapture struct {
	qr      *QueuedRequest
	retryAt time.Time
	delay   time.Duration
}

func (s *captureScheduler) Schedule(qr *QueuedRequest, retryAt time.Time) bool {
	s.ch <- retryCapture{qr: qr, retryAt: retryAt, delay: time.Until(retryAt)}
	return true
}
func (s *captureScheduler) Len() int { return 0 }
func (s *captureScheduler) Close()   {}

func TestRetryDueWaitsForResponseNotice(t *testing.T) {
	for _, kind := range []string{"same", "rate", "capacity"} {
		t.Run(kind, func(t *testing.T) {
			ref := cred(1, ModeConcurrency, 4)
			f := &fakeDeps{refsByModel: map[string][]CredentialRef{"m": {ref}}, forwardCalls: map[int]int{}}
			started := make(chan struct{}, 1)
			f.forwardFn = func(context.Context, *QueuedRequest, CredentialRef) ForwardOutcome {
				started <- struct{}{}
				return ForwardOutcome{}
			}
			p := f.pipeline()
			sched := &captureScheduler{ch: make(chan retryCapture, 1)}
			p.SetRetryScheduler(sched)
			p.Start()
			defer p.Stop()
			qr := NewQueuedRequest("park-"+kind, "t", "m", context.Background(), nil)
			qr.setResolvedModel("m")
			qr.setSelectedCredential(ref)
			entered, release := make(chan struct{}), make(chan struct{})
			qr.OnDispatchNotice = func(n DispatchNotice) {
				if !n.RetryAt.IsZero() {
					close(entered)
					<-release
				}
			}
			parked := make(chan struct{})
			go func() {
				defer close(parked)
				switch kind {
				case "same":
					qr.CredRetryCount++
					out := answerlessOutcome()
					p.scheduleSameCredRetry(qr, out, out.Err)
				case "rate":
					p.tryRateLimitQueue(qr, rateLimitOutcome())
				case "capacity":
					p.scheduleCapacityRetry(qr)
				}
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				close(release)
				t.Fatal("missing waiting notice")
			}
			var ticket retryCapture
			select {
			case ticket = <-sched.ch:
			default:
				close(release)
				t.Fatal("published notice without admitting the retry")
			}
			resumed := make(chan struct{})
			go func() {
				p.onRetryDue(ticket.qr, ticket.retryAt)
				close(resumed)
			}()
			select {
			case <-resumed:
			case <-time.After(time.Second):
				t.Error("a blocked notice stalled the shared retry picker")
			}
			select {
			case <-started:
				t.Error("attempt started while the previous notice still owned response headers")
			case <-time.After(50 * time.Millisecond):
			}
			close(release)
			select {
			case <-parked:
			case <-time.After(2 * time.Second):
				t.Fatal("publisher did not finish")
			}
			select {
			case result := <-qr.ResultCh:
				if result.Err != nil || f.forwardCalls[1] != 1 {
					t.Fatalf("expected one successful retry, got %v (calls=%v)", result.Err, f.forwardCalls)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("request did not complete after notice")
			}
		})
	}
}

// TestSameNodeRetryScheduledAtLeastFiveSeconds 重试调度必须至少 5 秒后，
// 即使 ±20% 抖动取到下限（r=0 ⇒ 4s）也必须被钳回 5s。
func TestSameNodeRetryScheduledAtLeastFiveSeconds(t *testing.T) {
	oldRand := RetryJitterRand
	RetryJitterRand = func() float64 { return 0 } // worst-case lower jitter
	defer func() { RetryJitterRand = oldRand }()

	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{"m": {cred(1, ModeConcurrency, 5)}},
		forwardFn: func(_ context.Context, qr *QueuedRequest, _ CredentialRef) ForwardOutcome {
			if qr.AttemptCount == 1 {
				return ForwardOutcome{Err: errors.New("upstream timeout"), ErrorKind: string(errorsx.KindTimeout)}
			}
			return ForwardOutcome{}
		},
		forwardCalls: map[int]int{},
	}
	p := f.pipeline()
	sched := &captureScheduler{ch: make(chan retryCapture, 1)}
	p.SetRetryScheduler(sched)
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("retry-interval", "t", "m", context.Background(), nil)
	done := make(chan error, 1)
	var res any
	go func() {
		var err error
		res, err = p.Submit(context.Background(), qr)
		done <- err
	}()

	var cap retryCapture
	select {
	case cap = <-sched.ch:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for retry schedule")
	}
	if cap.delay < 5*time.Second-50*time.Millisecond {
		t.Fatalf("scheduled retry delay = %v, want >= 5s", cap.delay)
	}
	if cap.delay > 6*time.Second+200*time.Millisecond {
		t.Fatalf("scheduled retry delay = %v, unexpectedly large for the first retry tier", cap.delay)
	}

	// Release the parked retry manually.
	p.onRetryDue(cap.qr, cap.retryAt)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("timed retry failed: %v", err)
		}
		if res != "ok:cred1:call2" {
			t.Fatalf("res = %v, want ok:cred1:call2", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed retry never completed")
	}
	if got := f.forwardCalls[1]; got != 2 {
		t.Fatalf("cred1 calls = %d, want 2", got)
	}
}

// TestSchedulerRefusalDoesNotImmediatelyRetry 调度器拒绝（堆满/关闭）时不得
// 退化为 0 秒立即重试；应落入兄弟切换（或终态）。
func TestSchedulerRefusalDoesNotImmediatelyRetry(t *testing.T) {
	refusing := &refuseScheduler{}
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{"m": {
			cred(1, ModeConcurrency, 5),
			cred(2, ModeConcurrency, 5),
		}},
		forwardFn: func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == 1 {
				return ForwardOutcome{Err: errors.New("upstream timeout"), ErrorKind: string(errorsx.KindTimeout)}
			}
			return ForwardOutcome{}
		},
		forwardCalls: map[int]int{},
	}
	p := f.pipeline()
	p.SetRetryScheduler(refusing)
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("sched-refusal", "t", "m", context.Background(), nil)
	res, err := p.Submit(context.Background(), qr)
	if err != nil {
		t.Fatalf("scheduler refusal should fall through to sibling switch, got err: %v", err)
	}
	if res != "ok:cred2:call1" {
		t.Fatalf("res = %v, want ok:cred2:call1", res)
	}
	if got := f.forwardCalls[1]; got != 1 {
		t.Fatalf("refused retry must not re-enqueue cred1 immediately, calls=%d", got)
	}
}

type refuseScheduler struct{ mu sync.Mutex }

func (s *refuseScheduler) Schedule(*QueuedRequest, time.Time) bool { return false }
func (s *refuseScheduler) Len() int                                { return 0 }
func (s *refuseScheduler) Close()                                  {}

// TestPlanAfterFailure_WaitRecoverySameNodeRetryBudget pins the planner side
// of the 2026-12-22 policy: rate_limit / upstream_down get one same-node retry
// (within budget) before falling through to the sibling switch, while
// no_available_channel switches immediately and an exhausted budget falls
// through.
func TestPlanAfterFailure_WaitRecoverySameNodeRetryBudget(t *testing.T) {
	cfg := Config{RetryPerCredential: 1}
	for _, kind := range []errorsx.ErrorKind{errorsx.KindRateLimit, errorsx.KindUpstreamDown} {
		qr := planQR("wait-recovery-" + string(kind))
		out := ForwardOutcome{Err: errors.New("upstream transient"), ErrorKind: string(kind), HTTPStatus: 429}
		d := PlanAfterFailure(qr, out, cfg)
		if d.Action != NextActionRetrySameCred {
			t.Fatalf("%s with budget left = %+v, want %v (same-node retry once)", kind, d, NextActionRetrySameCred)
		}
		qr.CredRetryCount = 1
		d = PlanAfterFailure(qr, out, cfg)
		if d.Action == NextActionRetrySameCred {
			t.Fatalf("%s with budget exhausted = %+v, must fall through to sibling switch", kind, d)
		}
	}

	qr := planQR("wait-recovery-no-channel")
	d := PlanAfterFailure(qr, ForwardOutcome{
		Err: errors.New("no available channel"), ErrorKind: string(errorsx.KindNoAvailableChannel), HTTPStatus: 503,
	}, cfg)
	if d.Action == NextActionRetrySameCred {
		t.Fatalf("no_available_channel = %+v, must switch immediately without same-node retry", d)
	}
}
