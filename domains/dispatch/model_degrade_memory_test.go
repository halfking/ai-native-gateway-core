package dispatch

import (
	"context"
	"errors"
	"testing"
)

// TestModelChangeRecordsSessionModelDegrade —— L461／第 330 轮
// 「路由记忆与回切」轮：**模型级记忆**的写侧断言。
//
// 场景：模型 a 的凭据全挂 ⇒ dispatch 换模到 b ⇒ 必须把
// 「原模型 a → 降级目标 b」写进会话降级记忆（否则跨请求彻底失忆，
// 原模型恢复后也回不去）。
//
// 负控锚点：注释掉 dispatcher.go 里的 p.recordModelDegrade(...) ⇒ 本用例变红。
func TestModelChangeRecordsSessionModelDegrade(t *testing.T) {
	recorder := &affinityRecorder{}
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"a": {cred(1, ModeConcurrency, 5)},
			"b": {cred(2, ModeConcurrency, 5)},
		},
		altsByModel: map[string][]string{"a": {"b"}, "b": {"a"}},
		forwardFn: func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == 1 {
				return ForwardOutcome{Err: errors.New("balance exhausted")}
			}
			return ForwardOutcome{}
		},
		forwardCalls: map[int]int{},
		allowChange:  true,
	}
	p := NewPipeline(Deps{
		RouteFunc:           f.routeFunc,
		ModelResolveFunc:    f.modelResolveFunc,
		ForwardFunc:         f.forwardFunc,
		AllowModelChange:    f.allowChange,
		SessionAffinitySink: recorder,
	})
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("r-degrade", "t", "a", context.Background(), nil)
	qr.SessionID = "sess-degrade"
	qr.AllowModelChange = true
	res, err := p.Submit(context.Background(), qr)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if res != "ok:cred2:call1" {
		t.Fatalf("expected model-change to cred2, got: %v", res)
	}

	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if len(recorder.degrades) != 1 {
		t.Fatalf("degrade records = %d, want 1: %+v", len(recorder.degrades), recorder.degrades)
	}
	got := recorder.degrades[0]
	if got.sessionID != "sess-degrade" {
		t.Fatalf("degrade session id = %q, want sess-degrade", got.sessionID)
	}
	if got.originalModel != "a" {
		t.Fatalf("degrade original model = %q, want a", got.originalModel)
	}
	if got.fallbackModel != "b" {
		t.Fatalf("degrade fallback model = %q, want b", got.fallbackModel)
	}
}

// TestModelChangeDisabledRecordsNoDegrade —— 模型级兜底被关掉时，不得留下
// 降级记忆（否则会把「没换过模」的会话标成降级态 ⇒ 回切逻辑误判）。
func TestModelChangeDisabledRecordsNoDegrade(t *testing.T) {
	recorder := &affinityRecorder{}
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"a": {cred(1, ModeConcurrency, 5)},
			"b": {cred(2, ModeConcurrency, 5)},
		},
		altsByModel: map[string][]string{"a": {"b"}, "b": {"a"}},
		forwardFn: func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == 1 {
				return ForwardOutcome{Err: errors.New("fail")}
			}
			return ForwardOutcome{}
		},
		forwardCalls: map[int]int{},
		allowChange:  false,
	}
	p := NewPipeline(Deps{
		RouteFunc:           f.routeFunc,
		ModelResolveFunc:    f.modelResolveFunc,
		ForwardFunc:         f.forwardFunc,
		AllowModelChange:    f.allowChange,
		SessionAffinitySink: recorder,
	})
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("r-nograde", "t", "a", context.Background(), nil)
	qr.SessionID = "sess-nograde"
	qr.AllowModelChange = false
	if _, err := p.Submit(context.Background(), qr); err == nil {
		t.Fatal("expected the request to fail without model change")
	}

	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if len(recorder.degrades) != 0 {
		t.Fatalf("degrade records = %d, want 0: %+v", len(recorder.degrades), recorder.degrades)
	}
}

// TestModelDegradeRequiresSessionID —— 没有会话 id 的请求不落降级记忆
// （一次性流量没有「会话」可记忆）。
func TestModelDegradeRequiresSessionID(t *testing.T) {
	recorder := &affinityRecorder{}
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"a": {cred(1, ModeConcurrency, 5)},
			"b": {cred(2, ModeConcurrency, 5)},
		},
		altsByModel: map[string][]string{"a": {"b"}, "b": {"a"}},
		forwardFn: func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == 1 {
				return ForwardOutcome{Err: errors.New("fail")}
			}
			return ForwardOutcome{}
		},
		forwardCalls: map[int]int{},
		allowChange:  true,
	}
	p := NewPipeline(Deps{
		RouteFunc:           f.routeFunc,
		ModelResolveFunc:    f.modelResolveFunc,
		ForwardFunc:         f.forwardFunc,
		AllowModelChange:    f.allowChange,
		SessionAffinitySink: recorder,
	})
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("r-anon", "t", "a", context.Background(), nil)
	qr.AllowModelChange = true
	if _, err := p.Submit(context.Background(), qr); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if len(recorder.degrades) != 0 {
		t.Fatalf("degrade records = %d, want 0 for a session-less request", len(recorder.degrades))
	}
}

// failingDegradeSink 让降级落账失败（模拟 Redis 不可用）。
type failingDegradeSink struct {
	affinityRecorder
}

func (s *failingDegradeSink) RecordDegrade(_ context.Context, _ string, _ string, _ string, _ string) error {
	return errors.New("redis down")
}

// TestModelDegradeWriteIsBestEffort —— 会话存储故障**不得**改变请求交付：
// 降级落账失败时，换模后的请求必须照常成功。
func TestModelDegradeWriteIsBestEffort(t *testing.T) {
	sink := &failingDegradeSink{}
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			"a": {cred(1, ModeConcurrency, 5)},
			"b": {cred(2, ModeConcurrency, 5)},
		},
		altsByModel: map[string][]string{"a": {"b"}, "b": {"a"}},
		forwardFn: func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == 1 {
				return ForwardOutcome{Err: errors.New("fail")}
			}
			return ForwardOutcome{}
		},
		forwardCalls: map[int]int{},
		allowChange:  true,
	}
	p := NewPipeline(Deps{
		RouteFunc:           f.routeFunc,
		ModelResolveFunc:    f.modelResolveFunc,
		ForwardFunc:         f.forwardFunc,
		AllowModelChange:    f.allowChange,
		SessionAffinitySink: sink,
	})
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("r-redis-down", "t", "a", context.Background(), nil)
	qr.SessionID = "sess-redis-down"
	qr.AllowModelChange = true
	res, err := p.Submit(context.Background(), qr)
	if err != nil {
		t.Fatalf("a session-store outage must not change request delivery: %v", err)
	}
	if res != "ok:cred2:call1" {
		t.Fatalf("expected model-change to cred2, got: %v", res)
	}
}
