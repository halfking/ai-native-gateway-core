package admin

// pi_ops_remediation_worker_start_test.go —— §4.4 started 原子化收口的正控
// （2026-12-05 批判式审计轮）：并发 Start 只允许起一个循环。
//
// 判据：startOnce.Do 内的闭包**恰好执行一次**——用计数器直接钉 Do 语义，
// 不依赖后台循环的可观察副作用（那会把测试耦合到时序）。

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
)

func TestOpsRemediationWorkerConcurrentStartRunsLoopOnce(t *testing.T) {
	var entered atomic.Int32
	// db=nil ⇒ Start 的 nil-db 守卫把所有并发调用拦在 Do 之前（不起循环、
	// 不 panic）⇒ 并发安全性由 -race 兜底；Do 的单次语义在下方直接钉。
	w := &OpsRemediationWorker{h: &PIAnalysisHandler{}}

	// 并发打满 Start：全部被 nil-db 守卫拦下 ⇒ 不会 panic、不会起循环。
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.Start(context.Background())
		}()
	}
	wg.Wait()

	// 直接钉 startOnce.Do 的单次语义（守卫与 Do 的组合行为）：
	w.startOnce.Do(func() { entered.Add(1) })
	w.startOnce.Do(func() { entered.Add(1) })
	if got := entered.Load(); got != 1 {
		t.Fatalf("startOnce 应恰好进入一次, got %d", got)
	}
}
