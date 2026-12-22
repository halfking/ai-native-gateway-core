package dispatch

// route_memory_concurrency_test.go — L461／第 330 轮「路由记忆与回切」轮的
// **大并发路由可靠性测试**（方案见
// docs/audit/2026-12/2026-12-22-路由记忆与回切-测试方案.md §3.4）。
//
// 目标：验证「上游不稳定时持续稳定地提供服务」这条产品原则在并发下成立：
//   · 主节点恒失败（模拟余额用尽 / 临时错误）⇒ 请求全部由备选节点完成，
//     **零终态失败**；
//   · 同一凭据的尝试次数不超过节点预算（默认 2 次）⇒ 不出现「反复撞同一堵墙」；
//   · 模型级降级记忆在并发下被正确落账（每个会话一条，内容正确）；
//   · 上游恢复后流量**回到原节点/原模型**（回切）。
//
// 安全边界：全部用 fakeDeps 的函数替身，**零网络、零 DB、零 Redis、
// 零生产写**；不加载任何生产配置。

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestRouteMemoryConcurrency_ReliableServiceUnderUpstreamInstability 是本轮
// 的大并发腿：200 并发 × 4 波，故障注入 → 恢复。
func TestRouteMemoryConcurrency_ReliableServiceUnderUpstreamInstability(t *testing.T) {
	const (
		waves        = 4
		perWave      = 50
		totalReqs    = waves * perWave
		primaryCred  = 1
		fallbackCred = 2
	)

	// 上游故障开关：前 3 波为故障态（主节点恒 503），第 4 波恢复。
	var upstreamDown atomic.Bool
	upstreamDown.Store(true)

	recorder := &affinityRecorder{}
	f := &fakeDeps{
		refsByModel: map[string][]CredentialRef{
			// 主模型只有一个凭据：它挂了 ⇒ 必须换模型（模型级降级）。
			"model-a": {cred(primaryCred, ModeConcurrency, 200)},
			// 备选模型健康。
			"model-b": {cred(fallbackCred, ModeConcurrency, 200)},
		},
		altsByModel: map[string][]string{"model-a": {"model-b"}, "model-b": {"model-a"}},
		forwardFn: func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
			if c.CredentialID == primaryCred && upstreamDown.Load() {
				return ForwardOutcome{Err: errors.New("upstream 503 balance exhausted"), HTTPStatus: 503}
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

	before := runtime.NumGoroutine()

	runWave := func(wave int) {
		var wg sync.WaitGroup
		wg.Add(perWave)
		for i := 0; i < perWave; i++ {
			go func(idx int) {
				defer wg.Done()
				qr := NewQueuedRequest(
					"conc-"+waveLabel(wave)+"-"+itoa(idx),
					"tenant-conc",
					"model-a",
					context.Background(),
					nil,
				)
				qr.SessionID = "sess-conc-" + waveLabel(wave) + "-" + itoa(idx)
				qr.AllowModelChange = true
				res, err := p.Submit(context.Background(), qr)
				if err != nil {
					t.Errorf("wave %d request %d failed: %v", wave, idx, err)
					return
				}
				if res == "" {
					t.Errorf("wave %d request %d returned an empty result", wave, idx)
				}
			}(i)
		}
		wg.Wait()
	}

	// 故障波：主节点恒失败 ⇒ 每个请求都应被 model-b 兜住。
	for wave := 0; wave < waves-1; wave++ {
		runWave(wave)
	}

	f.mu.Lock()
	primaryAttemptsDuringFault := f.forwardCalls[primaryCred]
	fallbackAttemptsDuringFault := f.forwardCalls[fallbackCred]
	f.mu.Unlock()

	// T-C-01：故障期零终态失败（成功率 100%）。
	// T-C-02：同一凭据的尝试次数 ≤ 节点预算（MaxNodeFailures = 2）。
	maxPrimaryAttempts := (waves - 1) * perWave * MaxNodeFailures
	if primaryAttemptsDuringFault > maxPrimaryAttempts {
		t.Fatalf("primary credential attempts = %d, want <= %d (node budget per request)",
			primaryAttemptsDuringFault, maxPrimaryAttempts)
	}
	if fallbackAttemptsDuringFault != (waves-1)*perWave {
		t.Fatalf("fallback credential attempts = %d, want %d (one per failed request)",
			fallbackAttemptsDuringFault, (waves-1)*perWave)
	}

	// T-C-04：模型级降级记忆按会话落账（每个故障请求一条）。
	recorder.mu.Lock()
	degradeCount := len(recorder.degrades)
	firstDegrade := modelDegradeRecord{}
	if degradeCount > 0 {
		firstDegrade = recorder.degrades[0]
	}
	recorder.mu.Unlock()
	if degradeCount != (waves-1)*perWave {
		t.Fatalf("model degrade records = %d, want %d", degradeCount, (waves-1)*perWave)
	}
	if firstDegrade.originalModel != "model-a" || firstDegrade.fallbackModel != "model-b" {
		t.Fatalf("degrade record = %+v, want original=model-a fallback=model-b", firstDegrade)
	}

	// 恢复波：主节点恢复 ⇒ 新请求回到**原模型/原节点**（回切）。
	upstreamDown.Store(false)
	runWave(waves - 1)

	f.mu.Lock()
	primaryAfterRecovery := f.forwardCalls[primaryCred]
	fallbackAfterRecovery := f.forwardCalls[fallbackCred]
	f.mu.Unlock()

	if primaryAfterRecovery <= primaryAttemptsDuringFault {
		t.Fatalf("after recovery the primary credential must serve again: %d <= %d",
			primaryAfterRecovery, primaryAttemptsDuringFault)
	}
	if fallbackAfterRecovery != fallbackAttemptsDuringFault {
		t.Fatalf("after recovery no request may fall back to model-b: %d != %d",
			fallbackAfterRecovery, fallbackAttemptsDuringFault)
	}

	// 恢复波里不应再产生新的模型降级记录（主模型直接可用）。
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if len(recorder.degrades) != degradeCount {
		t.Fatalf("model degrade records = %d after recovery, want %d (no new degradation)",
			len(recorder.degrades), degradeCount)
	}

	// T-C-05：goroutine 泄漏检查（回到基线 + 容差）。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before+4 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("goroutine leak: %d goroutines after the run, baseline %d",
		runtime.NumGoroutine(), before)
}

func waveLabel(wave int) string {
	return itoa(wave)
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	buf := [20]byte{}
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
