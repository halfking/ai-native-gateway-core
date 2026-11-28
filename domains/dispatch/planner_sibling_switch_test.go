package dispatch

// planner_sibling_switch_test.go — 2026-11-29（节点无感切换轮）。
//
// 钉住「终态 = 不得同节点重试 ≠ 请求到此为止」：证据只指向刚失败的这一对
// (凭据, 模型) 的 kind，dispatch 梯子在放弃前还欠请求一次兄弟切换。
//
// 修前形态（211 实证）：Forward 阶段撞熔断 ⇒ PlanAfterFailure 把 errorsx 的
// fail-terminal 落成 NextActionFailed ⇒ 请求在第一个被拒候选上结束，兄弟节点
// 一次都不试（24h：183 次熔断预检拒绝 / 71 个请求，时序一律是
// circuit_open ⇒ 请求终态 ⇒ handler goal-retry 又打同一个凭据）；
// 上游显式回 model_not_found 同样直接终态（24h：18 笔，同一时刻 ±10 分钟内
// 都有别的凭据成功服务同一模型）。
//
// 三层判据：
//   规划层（纯函数）：这四个 kind 落空（fall-through = 换兄弟），且永不是
//     同节点重试；请求侧终态 kind 仍终态；尝试预算耗尽仍终态。
//   管道层（端到端）：被熔断的第一个候选之后兄弟节点真的被调用并成功。
//   边界：兄弟全部被熔断 ⇒ 仍终态，且尝试摘要每一条都是 circuit_open
//     （executor 的 dispatchExhaustedByCircuitOpen 靠这份摘要保住
//     「503 + Retry-After」契约，混合场景不误报）。

import (
	"context"
	"errors"
	"testing"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// siblingSwitchKinds 是「终态前还欠一次兄弟切换」的全部 kind。
func siblingSwitchKinds() []errorsx.ErrorKind {
	return []errorsx.ErrorKind{
		errorsx.KindCircuitOpen,
		errorsx.KindFpSlotSaturated,
		errorsx.KindModelNotFound,
		errorsx.KindModelDeprecated,
	}
}

// TestPlanAfterFailure_SiblingSwitchBeforeGivingUp 规划层：这四个 kind
// 既不同节点重试、也不终结请求，而是落空进兄弟切换。
func TestPlanAfterFailure_SiblingSwitchBeforeGivingUp(t *testing.T) {
	cfg := Config{RetryPerCredential: 2} // 给足同节点重试预算，证明它不会被用掉
	for _, kind := range siblingSwitchKinds() {
		qr := planQR("sibling-switch-" + string(kind))
		d := PlanAfterFailure(qr, ForwardOutcome{
			Err:       errors.New("dispatch: circuit open"),
			ErrorKind: string(kind),
		}, cfg)
		if d.Action == NextActionRetrySameCred {
			t.Fatalf("%s: 不得同节点重试（got retry_same_cred）", kind)
		}
		if d.Action == NextActionFailed {
			t.Fatalf("%s: 不得终结请求 —— 兄弟节点一次都没试（got failed, reason %q）", kind, d.Reason)
		}
		if d.Action != "" {
			t.Fatalf("%s: 期望落空（fall-through）进兄弟切换, got action %q", kind, d.Action)
		}
	}
}

// TestPlanAfterFailure_RequestSideTerminalStaysTerminal 边界对照：证据指向
// 请求本身的终态 kind 换谁都会被拒 ⇒ 不烧兄弟节点，行为不变。
func TestPlanAfterFailure_RequestSideTerminalStaysTerminal(t *testing.T) {
	for _, kind := range []errorsx.ErrorKind{
		errorsx.KindContextLength,
		errorsx.KindContentFilter,
		errorsx.KindClientBug,
		errorsx.KindUnsupportedFeature,
		errorsx.KindToolCallIdMismatch,
		errorsx.KindConversion,
		errorsx.KindUpstreamContextLoss,
	} {
		qr := planQR("request-side-terminal-" + string(kind))
		d := PlanAfterFailure(qr, ForwardOutcome{
			Err:       errors.New("request rejected by upstream"),
			ErrorKind: string(kind),
		}, Config{})
		if d.Action != NextActionFailed {
			t.Fatalf("%s: 请求侧终态 kind 必须终态, got %+v", kind, d)
		}
	}
}

// TestPlanAfterFailure_AttemptCapWinsOverSiblingSwitch 尝试预算是硬上限：
// 预算耗尽时即使是准入拒绝也不得继续（R12 契约不变）。
func TestPlanAfterFailure_AttemptCapWinsOverSiblingSwitch(t *testing.T) {
	for _, kind := range siblingSwitchKinds() {
		qr := planQR("cap-wins-" + string(kind))
		qr.AttemptCount = maxAttempts
		d := PlanAfterFailure(qr, ForwardOutcome{
			Err:       errors.New("dispatch: circuit open"),
			ErrorKind: string(kind),
		}, Config{})
		if d.Action != NextActionFailed || d.Reason != reasonAttemptCap {
			t.Fatalf("%s: 预算耗尽必须 failed(attempt_cap), got %+v", kind, d)
		}
	}
}

// TestPlanSwitchSiblingKindClosedSet 闭集：switchSiblingOnTerminal 只认这四个
// kind —— 新增终态 kind 默认不换兄弟（保守方向），要放行必须显式登记并补判据。
func TestPlanSwitchSiblingKindClosedSet(t *testing.T) {
	for _, kind := range errorsx.AllErrorKinds() {
		want := false
		for _, k := range siblingSwitchKinds() {
			if k == kind {
				want = true
			}
		}
		if got := switchSiblingOnTerminal(kind); got != want {
			t.Fatalf("switchSiblingOnTerminal(%s) = %v, want %v", kind, got, want)
		}
	}
}

// TestPipeline_AdmissionRejectionSwitchesToSibling 管道层：第一个候选被熔断
// 拒绝（根本没出站）⇒ 兄弟节点被调用并成功，被拒候选恰好只碰一次。
func TestPipeline_AdmissionRejectionSwitchesToSibling(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{"m": {
			cred(1, ModeConcurrency, 5),
			cred(2, ModeConcurrency, 5),
		}},
		// 每个候选各自判定：cred1 熔断打开，cred2 正常。
		forwardFn: func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == 1 {
				return ForwardOutcome{Err: errors.New("dispatch: circuit open"), ErrorKind: string(errorsx.KindCircuitOpen)}
			}
			return ForwardOutcome{}
		},
		forwardCalls: map[int]int{},
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("admission-switch", "t", "m", context.Background(), nil)
	res, err := p.Submit(context.Background(), qr)
	if err != nil {
		t.Fatalf("第一个候选被熔断拒绝后必须切到兄弟并成功, got err: %v", err)
	}
	if res != "ok:cred2:call1" {
		t.Fatalf("期望由兄弟 cred2 服务, got: %v", res)
	}
	if got := f.forwardCalls[1]; got != 1 {
		t.Fatalf("被熔断拒绝的 cred1 只应被碰一次（不得同节点重试）, calls=%d", got)
	}
	if got := f.forwardCalls[2]; got != 1 {
		t.Fatalf("兄弟 cred2 应被尝试一次, calls=%d", got)
	}
	if !qr.hasTriedCredential(1) {
		t.Fatal("被拒的 cred1 必须标记为已试（后续重路由不得再选它）")
	}
}

// TestPipeline_AllAdmissionRejectionsStayTerminal 边界：兄弟也全被熔断 ⇒
// 请求终态，且尝试摘要每一条都是 circuit_open（executor 据此回
// 「熔断 + Retry-After」而不是把它塌成 transient）。
func TestPipeline_AllAdmissionRejectionsStayTerminal(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{"m": {
			cred(1, ModeConcurrency, 5),
			cred(2, ModeConcurrency, 5),
		}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(context.Context, *QueuedRequest, CredentialRef) ForwardOutcome {
		return ForwardOutcome{Err: errors.New("dispatch: circuit open"), ErrorKind: string(errorsx.KindCircuitOpen)}
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("admission-all-open", "t", "m", context.Background(), nil)
	res, err := p.Submit(context.Background(), qr)
	if err == nil || res != nil {
		t.Fatalf("兄弟全部被熔断时必须终态, got res=%v err=%v", res, err)
	}
	ex, ok := AsExhaustedError(err)
	if !ok {
		t.Fatalf("终态错误应是聚合 ExhaustedError（带尝试摘要）, got %T: %v", err, err)
	}
	if len(ex.Attempts) != 2 {
		t.Fatalf("尝试摘要应覆盖两个被拒候选, got %+v", ex.Attempts)
	}
	for _, a := range ex.Attempts {
		if a.Reason != string(errorsx.KindCircuitOpen) {
			t.Fatalf("摘要里每一条都应是 circuit_open（熔断打空的判据）, got %+v", ex.Attempts)
		}
	}
	for _, id := range []int{1, 2} {
		if got := f.forwardCalls[id]; got != 1 {
			t.Fatalf("cred%d 只应被碰一次, calls=%d", id, got)
		}
	}
}

// TestPipeline_ModelNotFoundTriesSiblingsBeforeTerminal 管道层：上游显式回
// model_not_found ⇒ 逐个兄弟试过去；有兄弟能服务就由它服务，全部不认才终态。
func TestPipeline_ModelNotFoundTriesSiblingsBeforeTerminal(t *testing.T) {
	newDeps := func(serving int) *fakeDeps {
		f := &fakeDeps{
			refsByModel: map[string][]CredentialRef{"m": {
				cred(1, ModeConcurrency, 5),
				cred(2, ModeConcurrency, 5),
				cred(3, ModeConcurrency, 5),
			}},
			forwardCalls: map[int]int{},
		}
		f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == serving {
				return ForwardOutcome{}
			}
			return ForwardOutcome{Err: errors.New("model not found"), ErrorKind: string(errorsx.KindModelNotFound)}
		}
		return f
	}

	// cred3 能服务 ⇒ 请求成功，前两个各碰一次。
	f := newDeps(3)
	p := f.pipeline()
	p.Start()
	qr := NewQueuedRequest("mnf-sibling-ok", "t", "m", context.Background(), nil)
	res, err := p.Submit(context.Background(), qr)
	p.Stop()
	if err != nil {
		t.Fatalf("兄弟 cred3 能服务时请求必须成功, got err: %v", err)
	}
	if res != "ok:cred3:call1" {
		t.Fatalf("期望由兄弟 cred3 服务, got: %v", res)
	}
	for id, want := range map[int]int{1: 1, 2: 1, 3: 1} {
		if got := f.forwardCalls[id]; got != want {
			t.Fatalf("cred%d calls = %d, want %d", id, got, want)
		}
	}

	// 谁都不认 ⇒ 终态，摘要三条都是 model_not_found（客户端仍拿到原错误）。
	all := newDeps(0)
	ap := all.pipeline()
	ap.Start()
	aqr := NewQueuedRequest("mnf-all-reject", "t", "m", context.Background(), nil)
	res, err = ap.Submit(context.Background(), aqr)
	ap.Stop()
	if err == nil || res != nil {
		t.Fatalf("全部不认这个模型时必须终态, got res=%v err=%v", res, err)
	}
	ex, ok := AsExhaustedError(err)
	if !ok || len(ex.Attempts) != 3 {
		t.Fatalf("终态错误应带三条尝试摘要, got %T %+v", err, ex)
	}
	for _, a := range ex.Attempts {
		if a.Reason != string(errorsx.KindModelNotFound) {
			t.Fatalf("摘要每一条都应是 model_not_found, got %+v", ex.Attempts)
		}
	}
}

// TestPipeline_RequestSideTerminalDoesNotBurnSiblings 边界对照（管道层）：
// 请求侧终态 kind 不换兄弟 —— 证明上面的切换只放行了登记过的 kind。
func TestPipeline_RequestSideTerminalDoesNotBurnSiblings(t *testing.T) {
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{"m": {
			cred(1, ModeConcurrency, 5),
			cred(2, ModeConcurrency, 5),
		}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(context.Context, *QueuedRequest, CredentialRef) ForwardOutcome {
		return ForwardOutcome{Err: errors.New("prompt is too long"), ErrorKind: string(errorsx.KindContextLength)}
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("request-side-terminal", "t", "m", context.Background(), nil)
	res, err := p.Submit(context.Background(), qr)
	if err == nil || res != nil {
		t.Fatalf("请求侧终态 kind 必须终态, got res=%v err=%v", res, err)
	}
	if got := f.forwardCalls[1]; got != 1 {
		t.Fatalf("cred1 只应被碰一次, calls=%d", got)
	}
	if got := f.forwardCalls[2]; got != 0 {
		t.Fatalf("请求自身的错误换谁都会被拒 —— 兄弟节点不得被烧, cred2 calls=%d", got)
	}
}
