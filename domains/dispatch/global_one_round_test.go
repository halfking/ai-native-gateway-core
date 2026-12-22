package dispatch

// global_one_round_test.go — 2026-12-22（L460／第 329 轮 · R-2 回归面）。
//
// ★ 口径（owner 裁决，自动超时选中，仍可更改）：
//   「模型级兜底换模型后，『一轮』按全局一轮计 —— 换模型不清空已试节点与
//     节点尝试预算，整个请求只走一轮候选」。
//
// 覆盖三条不变量：
//   ① 换模型后，旧模型已试过（且节点预算已用满）的凭据在新模型下仍退出
//      路由面 —— 同一凭据不会被第二个模型再请求一次；
//   ② 新模型仍有未试凭据时，直接选中该凭据并成功；
//   ③ 新模型的候选全为已试节点时，终态保留最近一次真实上游 kind/cause，
//      不得塌成 ErrNoRoute 哨兵。

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// TestGlobalOneRoundSkipsTriedNodeUnderFallbackModel: model a's cred1 fails;
// model b offers cred1 (already tried) and cred2 (fresh). Global one round
// must skip cred1 and go straight to cred2 — cred1 is never called twice.
func TestGlobalOneRoundSkipsTriedNodeUnderFallbackModel(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"a": {cred(1, ModeConcurrency, 5)},
			"b": {cred(1, ModeConcurrency, 5), cred(2, ModeConcurrency, 5)},
		},
		altsByModel:  map[string][]string{"a": {"b"}},
		forwardCalls: map[int]int{},
		forwardFn: func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == 1 {
				return transientFailureOutcome()
			}
			return ForwardOutcome{}
		},
		allowChange: true,
	}
	p := f.pipeline()
	cfg := DefaultConfig()
	cfg.RetryPerCredential = 0 // node budget = 1: the first failure exhausts cred1
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("global-round-skip", "t", "a", context.Background(), nil)
	qr.AllowModelChange = true
	qr.AllowProviderChange = true
	res, err := p.Submit(context.Background(), qr)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if res != "ok:cred2:call1" {
		t.Fatalf("res = %v, want ok:cred2:call1 (fallback model must pick the untried node)", res)
	}
	if got := f.forwardCalls[1]; got != 1 {
		t.Fatalf("cred1 calls = %d, want 1 (already-tried node must not be retried under the fallback model)", got)
	}
	if got := f.forwardCalls[2]; got != 1 {
		t.Fatalf("cred2 calls = %d, want 1", got)
	}
}

// TestGlobalOneRoundNoRetryWhenFallbackSharesOnlyTriedNode: model b offers
// only cred1, which was already tried under model a. The request must end
// with the REAL upstream kind/cause (not ErrNoRoute) and never call cred1
// a second time.
func TestGlobalOneRoundNoRetryWhenFallbackSharesOnlyTriedNode(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"a": {cred(1, ModeConcurrency, 5)},
			"b": {cred(1, ModeConcurrency, 5)},
		},
		altsByModel:  map[string][]string{"a": {"b"}},
		forwardCalls: map[int]int{},
		forwardFn: func(_ context.Context, _ *QueuedRequest, _ CredentialRef) ForwardOutcome {
			return ForwardOutcome{
				Err:        errors.New("upstream 503"),
				ErrorKind:  string(errorsx.KindTransient),
				HTTPStatus: 503,
			}
		},
		allowChange: true,
	}
	p := f.pipeline()
	cfg := DefaultConfig()
	cfg.RetryPerCredential = 0
	p.Reload(cfg)
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("global-round-shared", "t", "a", context.Background(), nil)
	qr.AllowModelChange = true
	qr.AllowProviderChange = true
	_, err := p.Submit(context.Background(), qr)
	if err == nil {
		t.Fatal("expected failure when the fallback model has only already-tried nodes")
	}
	if errors.Is(err, ErrNoRoute) {
		t.Fatalf("terminal must preserve the real upstream cause, not collapse to ErrNoRoute: %v", err)
	}
	if !strings.Contains(err.Error(), "upstream 503") {
		t.Fatalf("terminal error must contain the real upstream cause, got %v", err)
	}
	if got := f.forwardCalls[1]; got != 1 {
		t.Fatalf("cred1 calls = %d, want 1 (global round must not retry the tried node)", got)
	}
	if last := lastJournalEntryOf(qr); last.Action != NextActionFailed || last.ErrorKind != string(errorsx.KindTransient) {
		t.Fatalf("terminal journal = action %q kind %q, want failed/transient", last.Action, last.ErrorKind)
	}
}
