package streaming

// profile_emit_panic_recover_test.go —— 画像 emitter 的 panic **不得打挂网关进程**
// （★ 2026-12-25 12h 审计 FIX-4 的守护用例 ★）
//
// # ★★ 这道用例守的是什么 ★★
//
// ★ `emitProfileFromLogCtx` 是**每请求一条**的 goroutine（handler.go 响应尾）。
//   未带 recover 时，`EmitRequestCompleted` 内部任何 panic（例如
//   `analysis/bus.PGPublisher.Publish` 走 `pool.Begin` 时的 nil 解引用）
//   都会**打挂整个网关进程** ⇒ 单次 DB 侧偶发 panic ⇒ **全网关不可用**。
//
// ★ 本轮修法：goroutine 内 `defer recover()` ＋ `slog.Error` ＋ `debug.Stack()`。
//
// # ★★ 负控口径 ★★
//
// ★ 这道用例的**红**不是断言失败，而是**进程被 panic 打死**
//   （★ Go 的 panic 跨 goroutine 无人能接 ⇒ 没有 recover ⇒ 进程直接退出 ★）
//   ⇒ 回退 recover ⇒ `go test` 非零退出 ⇒ **判红成立**。

import (
	"context"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/session" //nolint:depguard // 与 handler.go 同款导入
)

// panicProfileEmitter 的 EmitRequestCompleted 必定 panic。
type panicProfileEmitter struct {
	entered  chan struct{}
	finished chan struct{}
}

func (p *panicProfileEmitter) EmitRequestCompleted(
	ctx context.Context,
	sc *session.SessionContext,
	identityHash string,
	success bool,
	tokensUsed int,
	latencyMs int64,
) error {
	close(p.entered)
	// ★ defer 在 panic 展开时**照样执行** ⇒ finished 一定会被关掉
	//   ⇒ 用例能确定「goroutine 跑过并展开了」⇒ 绿/红只取决于**进程有没有被打死**。
	defer close(p.finished)
	panic("profile emitter boom")
}

// TestEmitProfileFromLogCtx_PanicDoesNotKillProcess 画像 emitter panic 时，
// 进程必须存活（recover 生效），且该 goroutine 不得拖住请求路径。
func TestEmitProfileFromLogCtx_PanicDoesNotKillProcess(t *testing.T) {
	em := &panicProfileEmitter{
		entered:  make(chan struct{}),
		finished: make(chan struct{}),
	}
	logCtx := &RequestLogContext{RequestID: "req-profile-panic-1"}

	// ★ 请求路径**不得**被这条 goroutine 拖住 ⇒ 函数必须立刻返回。
	start := time.Now()
	emitProfileFromLogCtx(em, logCtx, nil, true)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("emitProfileFromLogCtx 同步耗时 %v，期望立即返回（异步发出）", elapsed)
	}

	select {
	case <-em.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("emitter 未被调用：画像 goroutine 没起来")
	}
	select {
	case <-em.finished:
	case <-time.After(3 * time.Second):
		t.Fatal("画像 goroutine 未结束：panic 展开未完成")
	}
	// ★ 走到这里说明**进程没被 panic 打死** ⇒ recover 生效。
}
