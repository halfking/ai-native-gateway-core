package dispatch

// failover_capacity_first_test.go — 2026-11-29（节点无感切换轮）。
//
// 钉住「容量类信号：有空闲兄弟就先切，没有兄弟才同节点重试」。
//
// 修前形态（211 实证 9.5h）：上游回 429/503「并发 / TPM 超限」（errorsx 归
// concurrent / upstream_overloaded，属「可同节点重试」族）⇒ 梯子先在同一个
// 满载节点上再排两轮队（5s、10s 档）才切走；同节点重试 20 次里 17 次再次
// 失败，每次白等 6~17 秒，而换节点本身中位只要 0.16 秒。
//
// 判据四面：
//   有兄弟 ⇒ 被满载节点只碰一次、兄弟接手成功；路由只规划一次（不产生额外
//     的 credential_selected 事件 —— 切换代价与修前一致）。
//   没有兄弟（单节点模型）⇒ 同节点重试原样保留：第一把 429、第二把成功。
//   兄弟在供应商域之外（请求不允许跨供应商）⇒ 视同没有兄弟 ⇒ 同节点重试。
//   闭集：只有 concurrent / upstream_overloaded 算容量信号；transient 等
//     瞬断类仍按原口径先同节点重试（TestFailoverSwitch 钉着，不在此重复）。

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

func TestCapacitySignalKindClosedSet(t *testing.T) {
	for _, kind := range errorsx.AllErrorKinds() {
		want := kind == errorsx.KindConcurrent || kind == errorsx.KindUpstreamOverloaded
		if got := capacitySignalKind(kind); got != want {
			t.Fatalf("capacitySignalKind(%s) = %v, want %v", kind, got, want)
		}
	}
}

// TestPipeline_CapacitySignalSwitchesToSiblingWithoutSameNodeRetry 有兄弟：
// 满载节点只碰一次，兄弟立刻接手。
func TestPipeline_CapacitySignalSwitchesToSiblingWithoutSameNodeRetry(t *testing.T) {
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
				return ForwardOutcome{Err: errors.New("upstream 429: inference exceeds tpm/rpm limit"), ErrorKind: string(kind), HTTPStatus: 429}
			}
			return ForwardOutcome{}
		}
		// 路由调用计数：切换必须复用 peek 的那一次规划。
		var routeCalls atomic.Int32
		p := NewPipeline(Deps{
			RouteFunc: func(ctx context.Context, qr *QueuedRequest) ([]CredentialRef, error) {
				routeCalls.Add(1)
				return f.routeFunc(ctx, qr)
			},
			ModelResolveFunc: f.modelResolveFunc,
			ForwardFunc:      f.forwardFunc,
		})
		p.Start()

		qr := NewQueuedRequest("capacity-sibling-"+string(kind), "t", "m", context.Background(), nil)
		res, err := p.Submit(context.Background(), qr)
		p.Stop()
		if err != nil {
			t.Fatalf("%s: 有兄弟时必须切过去并成功, got err: %v", kind, err)
		}
		if res != "ok:cred2:call1" {
			t.Fatalf("%s: 期望由兄弟 cred2 首次尝试即服务, got: %v", kind, res)
		}
		if got := f.forwardCalls[1]; got != 1 {
			t.Fatalf("%s: 满载的 cred1 只应被碰一次（不得先同节点重试）, calls=%d", kind, got)
		}
		if got := f.forwardCalls[2]; got != 1 {
			t.Fatalf("%s: 兄弟 cred2 应被尝试一次, calls=%d", kind, got)
		}
		if got, want := routeCalls.Load(), int32(2); got != want {
			t.Fatalf("%s: 路由规划次数 = %d, want %d（首次路由 1 次 + 切换 1 次；peek 不得多花一次）", kind, got, want)
		}
		if !qr.hasTriedCredential(1) || qr.hasTriedCredential(2) {
			t.Fatalf("%s: 已试集合应只含被切走的 cred1, got %v", kind, qr.TriedCredentials)
		}
	}
}

// TestPipeline_CapacitySignalWithoutSiblingKeepsSameNodeRetry 没有兄弟：
// 容量信号不是放弃唯一节点的理由 —— 同节点重试原样保留并在第二把成功。
func TestPipeline_CapacitySignalWithoutSiblingKeepsSameNodeRetry(t *testing.T) {
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {cred(1, ModeConcurrency, 5)}},
		forwardCalls: map[int]int{},
	}
	var cred1Calls atomic.Int32
	f.forwardFn = func(_ context.Context, qr *QueuedRequest, c CredentialRef) ForwardOutcome {
		if qr.hasTriedCredential(1) {
			// 回退路径若忘记撤回「已试」标记，重试前的路由会把唯一节点过滤掉。
			t.Errorf("回退到同节点重试时 cred1 不得留在已试集合里: %v", qr.TriedCredentials)
		}
		if cred1Calls.Add(1) == 1 { // 首次尝试
			return ForwardOutcome{Err: errors.New("upstream 429: too many concurrent requests"), ErrorKind: string(errorsx.KindConcurrent), HTTPStatus: 429}
		}
		return ForwardOutcome{}
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("capacity-single-node", "t", "m", context.Background(), nil)
	res, err := p.Submit(context.Background(), qr)
	if err != nil {
		t.Fatalf("单节点模型遇到容量信号后必须保留同节点重试, got err: %v", err)
	}
	if res != "ok:cred1:call2" {
		t.Fatalf("期望 cred1 第二把成功, got: %v", res)
	}
	if got := f.forwardCalls[1]; got != 2 {
		t.Fatalf("cred1 calls = %d, want 2", got)
	}
	if qr.CredRetryCount != 1 {
		t.Fatalf("同节点重试计数被切换阶段的复位抹掉了: CredRetryCount=%d, want 1（否则重试预算会被无限续杯）", qr.CredRetryCount)
	}
}

// TestPipeline_CapacitySignalSiblingOutsideProviderScope 兄弟在供应商域之外
// （请求不允许跨供应商）⇒ 视同没有兄弟 ⇒ 同节点重试，域外兄弟一次都不碰。
func TestPipeline_CapacitySignalSiblingOutsideProviderScope(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{"m": {
			credWithProvider(1, 10, 5),
			credWithProvider(2, 20, 5),
		}},
		forwardCalls: map[int]int{},
	}
	var cred1Calls atomic.Int32
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
		if c.CredentialID == 1 && cred1Calls.Add(1) == 1 { // 首次尝试
			return ForwardOutcome{Err: errors.New("upstream 503: engine busy"), ErrorKind: string(errorsx.KindConcurrent), HTTPStatus: 503}
		}
		return ForwardOutcome{}
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("capacity-provider-scoped", "t", "m", context.Background(), nil)
	qr.AllowProviderChange = false
	res, err := p.Submit(context.Background(), qr)
	if err != nil {
		t.Fatalf("域外没有可切兄弟时必须保留同节点重试, got err: %v", err)
	}
	if res != "ok:cred1:call2" {
		t.Fatalf("期望 cred1 第二把成功, got: %v", res)
	}
	if got := f.forwardCalls[2]; got != 0 {
		t.Fatalf("不允许跨供应商时域外兄弟不得被尝试, cred2 calls=%d", got)
	}
}

// TestPeekCapacitySwitchRequiresQueueRoom 「马上接手」的完整判据：兄弟路由得出、
// 供应商域允许，但它的 Tier-2 队列已满 ⇒ 视同没有兄弟（撤回已试标记，回到
// 同节点重试）；队列有余量 ⇒ 才算能接手（保留标记、交回路由结果）。
func TestPeekCapacitySwitchRequiresQueueRoom(t *testing.T) {
	cfg := DefaultConfig()
	hot := &atomic.Value{}
	hot.Store(&cfg)
	qr := NewQueuedRequest("peek-queue-room", "t", "m", context.Background(), nil)
	qr.AllowProviderChange = true
	// 请求此刻跑在 cred1 上（供应商 10）；兄弟是 cred2（供应商 20）。
	qr.setSelectedCredential(credWithProvider(1, 10, 5))
	qr.InitialProviderID = 10
	out := ForwardOutcome{Err: errors.New("upstream 429"), ErrorKind: string(errorsx.KindConcurrent)}
	d := PlanAfterFailure(qr, out, cfg)
	if d.Action != NextActionRetrySameCred {
		t.Fatalf("precondition: planner must propose a same-node retry for a capacity signal, got %+v", d)
	}
	sibling := credWithProvider(2, 20, 5)
	p := NewPipeline(Deps{
		RouteFunc: func(context.Context, *QueuedRequest) ([]CredentialRef, error) {
			// RouteFunc 的契约：过滤已试凭据。
			if qr.hasTriedCredential(1) {
				return []CredentialRef{sibling}, nil
			}
			return []CredentialRef{credWithProvider(1, 10, 5), sibling}, nil
		},
		ForwardFunc: func(context.Context, *QueuedRequest, CredentialRef) ForwardOutcome {
			return ForwardOutcome{}
		},
		HotCfg: hot,
	})

	// 兄弟队列有余量 ⇒ 能接手。
	ok, refs := p.peekCapacitySwitch(qr, out, d)
	if !ok || len(refs) != 1 || refs[0].CredentialID != 2 {
		t.Fatalf("sibling with queue room must take over: ok=%v refs=%v", ok, refs)
	}
	if !qr.hasTriedCredential(1) {
		t.Fatal("switch path must keep the failed credential marked tried")
	}

	// 把兄弟的队列占满（只占深度、不入队）⇒ 视同没有兄弟。
	qr.unmarkTriedCredential(1)
	cf := p.getOrCreateForwarder(sibling)
	for cf.HasCapacity() {
		if !cf.tryReserve() {
			t.Fatal("tryReserve refused while HasCapacity was true")
		}
	}
	ok, refs = p.peekCapacitySwitch(qr, out, d)
	if ok || refs != nil {
		t.Fatalf("saturated sibling must not count as ready: ok=%v refs=%v", ok, refs)
	}
	if qr.hasTriedCredential(1) {
		t.Fatal("failed credential must be un-marked when no sibling can take over (it keeps its same-node retry)")
	}
	p.Stop()
}
