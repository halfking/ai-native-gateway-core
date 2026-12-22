package dispatch

// failover_deadline_test.go — 2026-12-22（L460／第 329 轮 · R-1 回归面）。
//
// ★ 口径（owner 裁决，自动超时选中，仍可更改）：
//   「整轮 failover 新增可热配置总时长预算，默认 120s（0=关闭）；超预算即
//     终态并保留真实错误 kind」。
//
// 覆盖三条不变量：
//   ① 预算耗尽 ⇒ 立即终态，不再重试/切兄弟/换模型；终态保留真实上游 kind
//      与真实 cause（不合成 deadline kind）；
//   ② 预算耗尽且同节点退避唤醒时刻越过预算 ⇒ 不等退避，直接终态；
//   ③ 预算是整请求口径 ⇒ 模型级兜底同样受闸；0 = 关闭保留旧无界行为。

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

func lastJournalEntryOf(qr *QueuedRequest) JournalEntry {
	entries := qr.JournalSnapshot()
	if len(entries) == 0 {
		return JournalEntry{}
	}
	return entries[len(entries)-1]
}

func transientFailureOutcome() ForwardOutcome {
	return ForwardOutcome{
		Err:        errors.New("upstream 503"),
		ErrorKind:  string(errorsx.KindTransient),
		HTTPStatus: 503,
	}
}

// TestFailoverDeadlineTerminatesWithRealKind: the first upstream attempt
// finishes after the whole-round budget is gone ⇒ terminate immediately with
// the real kind (transient) and real cause, and never touch the sibling node.
func TestFailoverDeadlineTerminatesWithRealKind(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"m": {cred(1, ModeConcurrency, 5), cred(2, ModeConcurrency, 5)},
		},
		forwardCalls: map[int]int{},
		forwardFn: func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == 1 {
				time.Sleep(250 * time.Millisecond) // outlive the 150ms budget
				return transientFailureOutcome()
			}
			return ForwardOutcome{}
		},
	}
	p := f.pipeline()
	cfg := DefaultConfig()
	cfg.FailoverDeadlineMS = 150
	cfg.RetryPerCredential = 0
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	before := counterValue(t, "failover_deadline")
	qr := NewQueuedRequest("deadline-real-kind", "t", "m", context.Background(), nil)
	qr.AllowProviderChange = true
	_, err := p.Submit(context.Background(), qr)
	if err == nil {
		t.Fatal("expected failover deadline terminal, got success")
	}
	if !strings.Contains(err.Error(), "upstream 503") {
		t.Fatalf("terminal error must preserve the real upstream cause, got %v", err)
	}
	if got := f.forwardCalls[1]; got != 1 {
		t.Fatalf("cred1 calls = %d, want 1", got)
	}
	if got := f.forwardCalls[2]; got != 0 {
		t.Fatalf("cred2 calls = %d, want 0 (deadline must stop the ladder)", got)
	}
	if last := lastJournalEntryOf(qr); last.Action != NextActionFailed || last.ErrorKind != string(errorsx.KindTransient) {
		t.Fatalf("terminal journal = action %q kind %q, want failed/transient", last.Action, last.ErrorKind)
	}
	if got := counterValue(t, "failover_deadline"); got != before+1 {
		t.Fatalf("failover_deadline counter = %v, want %v", got, before+1)
	}
}

// TestFailoverDeadlineBlocksRetryParking: a same-node retry whose wake-up
// would land past the budget is refused immediately (no 5s park, no second
// attempt). Without the scheduling gate the request would wait out the 5s
// retry delay and make a second upstream call.
func TestFailoverDeadlineBlocksRetryParking(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"m": {cred(1, ModeConcurrency, 5), cred(2, ModeConcurrency, 5)},
		},
		forwardCalls: map[int]int{},
		forwardFn: func(_ context.Context, _ *QueuedRequest, _ CredentialRef) ForwardOutcome {
			return transientFailureOutcome()
		},
	}
	p := f.pipeline()
	sched := p.NewDefaultRetryScheduler()
	defer sched.Close()
	p.SetRetryScheduler(sched)
	cfg := DefaultConfig()
	cfg.FailoverDeadlineMS = 200
	cfg.RetryPerCredential = 1
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("deadline-retry-wait", "t", "m", context.Background(), nil)
	qr.AllowProviderChange = true
	start := time.Now()
	_, err := p.Submit(context.Background(), qr)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected failover deadline terminal, got success")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("request waited %v; the retry wait past the budget must be refused", elapsed)
	}
	if got := f.forwardCalls[1]; got != 1 {
		t.Fatalf("cred1 calls = %d, want 1 (no second attempt after the budget)", got)
	}
	if got := f.forwardCalls[2]; got != 0 {
		t.Fatalf("cred2 calls = %d, want 0", got)
	}
	if last := lastJournalEntryOf(qr); last.Action != NextActionFailed || last.ErrorKind != string(errorsx.KindTransient) {
		t.Fatalf("terminal journal = action %q kind %q, want failed/transient", last.Action, last.ErrorKind)
	}
}

// TestFailoverDeadlineBlocksModelChange: when time expires after the switch
// decision but before the model change enqueues, the model is not switched and
// the terminal keeps the real upstream kind.
func TestFailoverDeadlineBlocksModelChange(t *testing.T) {
	var routeCalls atomic.Int32
	var mu sync.Mutex
	var attemptedModels []string
	p := NewPipeline(Deps{
		RouteFunc: func(_ context.Context, qr *QueuedRequest) ([]CredentialRef, error) {
			if routeCalls.Add(1) >= 2 {
				time.Sleep(300 * time.Millisecond) // push past the 200ms budget
			}
			switch qr.ResolvedModelSnapshot() {
			case "a":
				return []CredentialRef{cred(1, ModeConcurrency, 5)}, nil
			case "b":
				return []CredentialRef{cred(2, ModeConcurrency, 5)}, nil
			}
			return nil, nil
		},
		ModelResolveFunc: func(_ context.Context, requested string, _ []string) (string, []string, error) {
			return requested, nil, nil
		},
		ForwardFunc: func(_ context.Context, qr *QueuedRequest, _ CredentialRef) ForwardOutcome {
			mu.Lock()
			attemptedModels = append(attemptedModels, qr.ResolvedModelSnapshot())
			mu.Unlock()
			return transientFailureOutcome()
		},
		AllowModelChange: true,
	})
	cfg := DefaultConfig()
	cfg.FailoverDeadlineMS = 200
	cfg.RetryPerCredential = 0
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	before := counterValue(t, "failover_deadline")
	qr := NewQueuedRequest("deadline-model-change", "t", "a", context.Background(), nil)
	qr.AllowModelChange = true
	qr.AllowProviderChange = true
	qr.ModelAlternatives = []string{"b"}
	_, err := p.Submit(context.Background(), qr)
	if err == nil {
		t.Fatal("expected failover deadline terminal, got success")
	}
	if !strings.Contains(err.Error(), "upstream 503") {
		t.Fatalf("terminal error must preserve the real upstream cause, got %v", err)
	}
	mu.Lock()
	gotAttempts := append([]string(nil), attemptedModels...)
	mu.Unlock()
	if len(gotAttempts) != 1 || gotAttempts[0] != "a" {
		t.Fatalf("attempted models = %v, want only [a]", gotAttempts)
	}
	if got := qr.ResolvedModelSnapshot(); got != "a" {
		t.Fatalf("resolved model = %q, want a (model change must be blocked)", got)
	}
	if last := lastJournalEntryOf(qr); last.Action != NextActionFailed || last.ErrorKind != string(errorsx.KindTransient) {
		t.Fatalf("terminal journal = action %q kind %q, want failed/transient", last.Action, last.ErrorKind)
	}
	if got := counterValue(t, "failover_deadline"); got != before+1 {
		t.Fatalf("failover_deadline counter = %v, want %v", got, before+1)
	}
}

// TestFailoverDeadlineZeroDisablesGate: FailoverDeadlineMS=0 keeps the legacy
// unbounded ladder even when the request is old.
func TestFailoverDeadlineZeroDisablesGate(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"m": {cred(1, ModeConcurrency, 5), cred(2, ModeConcurrency, 5)},
		},
		forwardCalls: map[int]int{},
		forwardFn: func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == 1 {
				return transientFailureOutcome()
			}
			return ForwardOutcome{}
		},
	}
	p := f.pipeline()
	cfg := DefaultConfig()
	cfg.FailoverDeadlineMS = 0
	cfg.RetryPerCredential = 0
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("deadline-disabled", "t", "m", context.Background(), nil)
	qr.AllowProviderChange = true
	qr.SetReqStageTime(ReqStageArrived, time.Now().Add(-2*time.Second))
	res, err := p.Submit(context.Background(), qr)
	if err != nil {
		t.Fatalf("deadline disabled: expected sibling failover to succeed, got %v", err)
	}
	if res != "ok:cred2:call1" {
		t.Fatalf("res = %v, want ok:cred2:call1", res)
	}
}

func TestFailoverDeadlineDefaultIs120s(t *testing.T) {
	if DefaultConfig().FailoverDeadlineMS != DefaultFailoverDeadlineMS {
		t.Fatalf("DefaultConfig().FailoverDeadlineMS = %d, want %d",
			DefaultConfig().FailoverDeadlineMS, DefaultFailoverDeadlineMS)
	}
	if DefaultFailoverDeadlineMS != 120000 {
		t.Fatalf("DefaultFailoverDeadlineMS = %d, want 120000 (120s ruling)", DefaultFailoverDeadlineMS)
	}
}
