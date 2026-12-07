# Stage1 任务 04：信号处理与优雅关闭代码分析

## 1. 当前代码清单

### 1.1 信号处理核心代码

**文件**：`cmd/gateway/main.go`

**行 8873-8879**：信号上下文创建与关闭标记
```go
// ── Graceful shutdown context (used by mDNS and server) ───────────────
ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
defer stop()
// ★ 2026-12-05：置位「已进入停机阶段」标记 ——
//   defer 是 LIFO ⇒ 本 defer 在 main 返回时**先于**更早注册的 defer 执行
//   ⇒ 停机期（defer 回滚阶段）发生的 panic 能被兜底正确归类为 shutdown，
//   而不是像 2026-12-05 之前那样一律标成 "panic during startup"（错的）。
defer markShutdownPhase()
```

**行 8888-8892**：Probe 专用上下文
```go
// probeCtx 独立派生：停机序列先 cancel 它使在途探测即刻收敛，再排空历史写入。
var probeRunner *mockprobe.Runner
probeCtx, probeCancel := context.WithCancel(ctx)
defer probeCancel()
if cfg.MockProbeEnabled {
	probeRunner = startMockProbeRunner(probeCtx, cfg, dbConn)
}
```

**行 8956-8963**：等待信号并开始关闭
```go
registryClient := registration.Start(ctx, cfg.Listen, slog.Default())
<-ctx.Done()
slog.Info("gateway shutting down")
// goacos 注销（方案 54 / CO-20）：必须在 listener 关闭前——实例行还在注册表里
// 时，对端会继续拨一个即将死掉的进程。Stop(nil) 安全（未启用时 Start 返回 nil）。
registration.Stop(registryClient)
if persistentLogger != nil {
	persistentLogger.LogShutdown("termination_signal", true, "signal", "SIGINT/SIGTERM")
}
```

### 1.2 关闭预算常量

**文件**：`cmd/gateway/shutdown_budget.go`（全文 49 行）

```go
package main

import "time"

// shutdown_budget.go — 停机预算的**单一真源**（2026-11-17 cold shutdown-budget 轮）
//
// ★ 为什么要有这个文件：
//   停机预算此前散在三处且各自为政：
//     ① cmd/gateway/main.go 的三段 ctx 超时（注销/探针排空/srv.Shutdown/worker stop）；
//     ② deploy/*.service 的 TimeoutStopSec（systemd 强杀线）；
//     ③ scripts/deploy-seamless-docker.sh 的 docker stop -t（容器强杀线）。
//   三处曾经互相矛盾：单元写 25s、应用最坏要 31s ⇒ systemd 在排空完成前
//   SIGKILL ⇒ 在途 SSE / 流式请求被硬切 ⇒ nginx 502（llm.itestu.cn 的
//   用户可见形态）。本文件把应用侧预算收成**具名常量**，让 ②③ 可以跟它
//   **对拍**（tests/deploy_stop_budget_test.sh：「部署侧 ≥ 应用侧最坏预算」）。
//
// ★ 停机最坏预算（同步注销口径，2026-10-31 订正后的现状）：
//   注销 3s ＋ mock probe drain 5s ＋ srv.Shutdown 23s ＋ worker stop 5s = 36s
//   ⇒ 部署侧强杀线必须 ≥ 36s；45s = 36s + 9s 余量。
const (
	// shutdownDeregisterBudget 是 goacos 同步注销的预算上限。
	shutdownDeregisterBudget = 3 * time.Second

	// shutdownProbeDrainBudget 是停机时 mock probe 历史写入队列的排空预算。
	shutdownProbeDrainBudget = 5 * time.Second

	// shutdownHTTPDrainBudget 是 srv.Shutdown 的在途请求排空预算。
	shutdownHTTPDrainBudget = 23 * time.Second

	// shutdownWorkerBudget 是 srv.Shutdown 之后后台 worker 的停止预算。
	shutdownWorkerBudget = 5 * time.Second

	// shutdownWorstCaseBudget 是上述四段的**串行最坏预算**。
	shutdownWorstCaseBudget = shutdownDeregisterBudget +
		shutdownProbeDrainBudget +
		shutdownHTTPDrainBudget +
		shutdownWorkerBudget
)
```

### 1.3 关闭阶段标记

**文件**：`cmd/gateway/panic_phase.go`（全文 49 行）

```go
package main

import "sync/atomic"

// gatewayShutdownPhase 是「已进入停机阶段」的进程级标记（0=启动期，1=停机期）。
var gatewayShutdownPhase atomic.Bool

// markShutdownPhase 置位停机阶段标记。由 main 在注册信号上下文后紧邻的
// defer 里调用。
func markShutdownPhase() {
	gatewayShutdownPhase.Store(true)
}

// panicPhase 返回 panic 发生时的阶段标签，供日志判读。
func panicPhase() string {
	if gatewayShutdownPhase.Load() {
		return "shutdown"
	}
	return "startup"
}
```

**使用点**：
- `cmd/gateway/main.go:449` - panic 恢复逻辑中检查是否在关闭阶段
- `cmd/gateway/main.go:8879` - defer markShutdownPhase() 注册

### 1.4 完整关闭流程（行 8956-9343+）

**阶段 1：服务注销与 mDNS 停止**（行 8956-8983）

```go
// 行 8956-8963：等待信号并注销服务
<-ctx.Done()
slog.Info("gateway shutting down")
registration.Stop(registryClient)
if persistentLogger != nil {
	persistentLogger.LogShutdown("termination_signal", true, "signal", "SIGINT/SIGTERM")
}

// 行 8965-8969：停止 mDNS advertiser
if lanAdvertiser != nil {
	lanAdvertiser.Stop()
	slog.Info("mDNS advertiser stopped")
}

// 行 8977-8983：停止 mock probe runner（独立预算排空）
if probeRunner != nil {
	probeCancel()
	probeDrainCtx, probeDrainCancel := context.WithTimeout(context.Background(), shutdownProbeDrainBudget)
	probeRunner.Stop(probeDrainCtx)
	probeDrainCancel()
	slog.Info("mock probe runner stopped")
}
```

**阶段 2：HTTP 服务器优雅关闭**（行 9028-9037）

```go
// 行 9028-9037：srv.Shutdown（23s 预算）
shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownHTTPDrainBudget)
defer cancel()
if err := srv.Shutdown(shutdownCtx); err != nil {
	slog.Error("gateway shutdown error", "error", err)
}
if pprofSrv != nil {
	if err := pprofSrv.Shutdown(shutdownCtx); err != nil {
		slog.Error("pprof diagnostic server shutdown error", "error", err)
	}
}
```

**阶段 3：后台服务停止**（行 9043-9343+，在独立 goroutine 中）

```go
// 行 9043-9046：创建 worker 停止上下文（5s 预算）
stopCtx, stopCancel := context.WithTimeout(context.Background(), shutdownWorkerBudget)
defer stopCancel()
stopDone := make(chan struct{}, 1)

go func() {
	// 行 9050-9052：停止 context limit 更新队列
	if contextLimitUpdateQueue != nil {
		contextLimitUpdateQueue.Stop()
	}
	
	// 行 9053-9055：停止 admin handler proxy runtime
	if adminHandler != nil {
		adminHandler.StopProxyRuntime()
	}
	
	// 行 9056-9060：停止 PI 智能体
	if piAgentStopForShutdown != nil {
		piAgentStopForShutdown()
	}
	
	// 行 9064-9066：停止 candidate failure monitor
	if candidateFailureMonitor != nil {
		candidateFailureMonitor.Stop()
	}
	
	// 行 9067-9076：停止 billing 相关 worker
	if billingRetryWorkerStop != nil {
		billingRetryWorkerStop()
	}
	if billingCronJobs != nil {
		billingCronJobs.Stop()
	}
	
	// 行 9077-9080：停止 sticky load tracker
	if stickyLoadTrackerForShutdown != nil {
		stickyLoadTrackerForShutdown.Close()
	}
	
	// 行 9082-9107：停止 dispatch pipeline 和 request journey
	if pipeline != nil {
		pipeline.Stop()
		pipeline.SetObservationSink(nil)
		pipeline.SetJournalSink(nil)
		pipeline.SetQueueObservationSink(nil)
	}
	// ... (大量 journal/queue 相关清理)
	
	// 行 9108-9133：停止 security event sink 和 pattern sync
	if outboxDispatcherStop != nil {
		outboxDispatcherStop()
	}
	if securityEventSink != nil {
		securityEventSink.Stop(stopCtx)
	}
	if securityEventSinkStop != nil {
		securityEventSinkStop()
	}
	if securityPatternStop != nil {
		securityPatternStop()
	}
	
	// 行 9137-9144：停止 quota 和 recovery worker
	chatHandler.ShutdownOmniFree()
	if durableWorker != nil {
		durableWorker.Stop()
	}
	
	// 行 9146-9169：停止 routing 和 session 相关
	if routingRouter != nil {
		routingRouter.StopShadowWorker()
	}
	if persistWriterStop != nil {
		persistWriterStop()
	}
	if ursmV2Mgr != nil {
		ursmV2Mgr.Close()
	}
	// ... (retention workers)
	if sessionCacheV2ForShutdown != nil {
		if err := sessionCacheV2ForShutdown.Close(); err != nil {
			slog.Warn("session cache v2 close failed", "error", err)
		}
	}
	
	// 行 9176-9243：停止所有 probe 和 quality workers
	// (大量 worker 的 Stop() 调用)
	
	// 行 9247：停止 sanitize rules
	stopSanitizeRules()
	
	// 行 9249-9276：停止 livestream hub 和 telemetry
	if liveStreamEmittedFwd != nil {
		liveStreamEmittedFwd.stop()
	}
	if liveStreamHub != nil {
		liveStreamHub.Stop()
	}
	// ... (更多 hub/harvester)
	telemetryClient.Stop()
	
	// 行 9278-9316：停止 session 相关 writer 和 reaper
	if sessionStateForShutdown != nil && sessionStateForShutdown.DBWriter != nil {
		sessionStateForShutdown.DBWriter.Stop()
		slog.Info("session db writer stopped (shutdown goroutine)")
	}
	stopSessionV2Writer(sessionV2Writer)
	stopSessionAggregateOutboxReaper(sessionAggregateOutboxReaperForShutdown)
	stopSessionBodiesCleanupWorker(sessionBodiesCleanupForShutdown)
	stopSessionMirrorOutboxReaper(sessionMirrorOutboxReaperForShutdown)
	stopSessionDigestBackfill(sessionDigestBackfillForShutdown)
	stopSessionRequestStatusBackfill(sessionRequestStatusBackfillForShutdown)
	
	// 行 9311-9316：排空 routing optimizer feedback 队列
	if routingOptimizerForShutdown != nil {
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
		routingOptimizerForShutdown.FlushFeedback(flushCtx)
		flushCancel()
		slog.Info("routingopt: feedback queue flushed (graceful shutdown)")
	}
	
	// 行 9317-9320：停止连接池
	lim.Stop()
	pools.Stop()
	pools.CloseAll()
	upClient.Stop()
	
	// 行 9322-9343+：停止剩余后台服务
	// (discovery, recovery, model tier, probe rollback, etc.)
	
	stopDone <- struct{}{}
}()

// 等待 worker 停止或超时
select {
case <-stopDone:
	slog.Info("background services stopped")
case <-stopCtx.Done():
	slog.Warn("background service shutdown timeout; forcing exit")
}
```

### 1.5 关键的 for-shutdown 变量声明（行 784-824）

```go
// 行 787：session state
var sessionStateForShutdown *SessionStateComponents

// 行 791-792：session v2
var sessionV2Writer *v2.SessionWriterV2
var sessionCacheV2ForShutdown *v2.SessionCacheV2

// 行 797：aggregate outbox reaper
var sessionAggregateOutboxReaperForShutdown any

// 行 799：bodies cleanup
var sessionBodiesCleanupForShutdown any

// 行 803：digest backfill
var sessionDigestBackfillForShutdown any

// 行 811：request status backfill
var sessionRequestStatusBackfillForShutdown any

// 行 815：mirror outbox reaper
var sessionMirrorOutboxReaperForShutdown any

// 行 820：routing optimizer
var routingOptimizerForShutdown *routingopt.RealOptimizer

// 行 824：PI agent stop
var piAgentStopForShutdown func()

// 行 1430：sticky load tracker
var stickyLoadTrackerForShutdown *executors.StickyLoadTracker
```

### 1.6 其他关键 context.CancelFunc 变量

```go
// 行 547：security event sink
var securityEventSinkStop context.CancelFunc

// 行 554：security pattern
var securityPatternStop context.CancelFunc

// 行 559：outbox dispatcher
var outboxDispatcherStop context.CancelFunc

// 行 1100：persist writer
var persistWriterStop context.CancelFunc

// 行 2863：billing retry worker
var billingRetryWorkerStop context.CancelFunc
```

## 2. Context 传递链路

```
signal.NotifyContext(background, SIGINT, SIGTERM)
  │
  ├─→ ctx (main context) ───────────→ <-ctx.Done() 触发关闭
  │                                      │
  │                                      └─→ registration.Start(ctx, ...)
  │
  ├─→ probeCtx (WithCancel(ctx)) ──→ probeRunner
  │      └─→ probeCancel() (关闭时主动调用)
  │
  ├─→ shutdownCtx (WithTimeout(background, 23s)) ──→ srv.Shutdown(shutdownCtx)
  │
  └─→ stopCtx (WithTimeout(background, 5s)) ──→ worker 停止超时控制
```

**关键点**：
1. 主 context 从 `signal.NotifyContext` 创建，捕获 SIGINT/SIGTERM
2. probe context 从主 context 派生，停机时先主动 cancel
3. shutdown context 和 stop context 都从 `context.Background()` 新建，使用独立超时
4. 各个 worker 有自己的 CancelFunc，分散在代码各处声明

## 3. 提取方案

### 3.1 新文件路径

```
cmd/gateway/bootstrap/signal.go
cmd/gateway/bootstrap/signal_test.go
```

### 3.2 提取的函数签名

```go
package bootstrap

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// SetupGracefulShutdown 创建带信号监听的 context，捕获 SIGINT 和 SIGTERM。
// 返回：
//   - ctx: 主 context，当收到信号时会被取消
//   - stop: 清理函数，调用者应在适当时机 defer stop()
//
// 使用示例：
//   ctx, stop := SetupGracefulShutdown()
//   defer stop()
//   <-ctx.Done()
//   // 开始优雅关闭流程
func SetupGracefulShutdown() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
}

// CreateProbeContext 从主 context 派生一个用于 probe 的子 context。
// probe context 在停机时需要先于主流程取消。
func CreateProbeContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithCancel(parent)
}
```

### 3.3 shutdown_budget.go 保持不变

`cmd/gateway/shutdown_budget.go` 文件已经是独立的常量定义，不需要移动。

### 3.4 panic_phase.go 保持不变

`cmd/gateway/panic_phase.go` 文件已经是独立的阶段标记模块，不需要移动。

## 4. 单测方案

### 4.1 测试文件：`cmd/gateway/bootstrap/signal_test.go`

```go
package bootstrap

import (
	"context"
	"os"
	"syscall"
	"testing"
	"time"
)

// TestSetupGracefulShutdown_ContextCreated 测试 context 创建
func TestSetupGracefulShutdown_ContextCreated(t *testing.T) {
	ctx, stop := SetupGracefulShutdown()
	defer stop()
	
	if ctx == nil {
		t.Fatal("expected non-nil context")
	}
	
	select {
	case <-ctx.Done():
		t.Fatal("context should not be done immediately")
	default:
		// OK
	}
}

// TestSetupGracefulShutdown_SignalCancelsContext 测试信号取消 context
func TestSetupGracefulShutdown_SignalCancelsContext(t *testing.T) {
	ctx, stop := SetupGracefulShutdown()
	defer stop()
	
	// 在新 goroutine 中发送信号
	go func() {
		time.Sleep(10 * time.Millisecond)
		proc, _ := os.FindProcess(os.Getpid())
		proc.Signal(syscall.SIGTERM)
	}()
	
	// 等待 context 被取消
	select {
	case <-ctx.Done():
		// OK - context 被信号取消
	case <-time.After(1 * time.Second):
		t.Fatal("context was not cancelled by signal")
	}
}

// TestSetupGracefulShutdown_StopCancelsContext 测试主动调用 stop
func TestSetupGracefulShutdown_StopCancelsContext(t *testing.T) {
	ctx, stop := SetupGracefulShutdown()
	
	// 主动调用 stop
	stop()
	
	// 验证 context 被取消
	select {
	case <-ctx.Done():
		// OK
	case <-time.After(100 * time.Millisecond):
		t.Fatal("context was not cancelled by stop()")
	}
}

// TestCreateProbeContext_InheritsParentCancellation 测试子 context 继承父取消
func TestCreateProbeContext_InheritsParentCancellation(t *testing.T) {
	parentCtx, parentStop := context.WithCancel(context.Background())
	defer parentStop()
	
	probeCtx, probeStop := CreateProbeContext(parentCtx)
	defer probeStop()
	
	// 取消父 context
	parentStop()
	
	// 验证子 context 也被取消
	select {
	case <-probeCtx.Done():
		// OK
	case <-time.After(100 * time.Millisecond):
		t.Fatal("probe context was not cancelled when parent was cancelled")
	}
}

// TestCreateProbeContext_IndependentCancellation 测试子 context 独立取消
func TestCreateProbeContext_IndependentCancellation(t *testing.T) {
	parentCtx, parentStop := context.WithCancel(context.Background())
	defer parentStop()
	
	probeCtx, probeStop := CreateProbeContext(parentCtx)
	
	// 取消子 context
	probeStop()
	
	// 验证子 context 被取消
	select {
	case <-probeCtx.Done():
		// OK
	default:
		t.Fatal("probe context was not cancelled")
	}
	
	// 验证父 context 仍然活跃
	select {
	case <-parentCtx.Done():
		t.Fatal("parent context should not be cancelled")
	default:
		// OK
	}
}

// TestCreateProbeContext_MultipleSignals 测试多次创建 probe context
func TestCreateProbeContext_MultipleSignals(t *testing.T) {
	parentCtx, parentStop := context.WithCancel(context.Background())
	defer parentStop()
	
	// 创建多个 probe context
	probeCtx1, probeStop1 := CreateProbeContext(parentCtx)
	probeCtx2, probeStop2 := CreateProbeContext(parentCtx)
	
	// 取消第一个
	probeStop1()
	
	// 验证第一个被取消
	select {
	case <-probeCtx1.Done():
		// OK
	default:
		t.Fatal("probe context 1 was not cancelled")
	}
	
	// 验证第二个仍然活跃
	select {
	case <-probeCtx2.Done():
		t.Fatal("probe context 2 should not be cancelled")
	default:
		// OK
	}
	
	probeStop2()
}
```

## 5. 实现步骤

### 5.1 创建 bootstrap 包

```bash
mkdir -p cmd/gateway/bootstrap
```

### 5.2 创建 signal.go

将信号处理逻辑提取到 `cmd/gateway/bootstrap/signal.go`。

### 5.3 创建 signal_test.go

实现上述单测。

### 5.4 修改 main.go

在 `cmd/gateway/main.go` 中：

```go
// 原代码（行 8873-8879）：
ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
defer stop()
defer markShutdownPhase()

var probeRunner *mockprobe.Runner
probeCtx, probeCancel := context.WithCancel(ctx)
defer probeCancel()

// 修改后：
ctx, stop := bootstrap.SetupGracefulShutdown()
defer stop()
defer markShutdownPhase()

var probeRunner *mockprobe.Runner
probeCtx, probeCancel := bootstrap.CreateProbeContext(ctx)
defer probeCancel()
```

### 5.5 验证

```bash
# 运行单测
go test ./cmd/gateway/bootstrap/...

# 运行集成测试
go test ./cmd/gateway/... -run TestGracefulShutdown

# 编译验证
go build ./cmd/gateway
```

## 6. 总结

### 6.1 当前架构

- 信号处理使用 Go 标准库 `signal.NotifyContext`
- 关闭预算已经集中到 `shutdown_budget.go`（36s 总预算）
- 关闭阶段标记已经独立到 `panic_phase.go`
- 关闭流程分 3 个阶段：服务注销 → HTTP drain → worker 停止
- 大量 for-shutdown 变量散落在 main 函数中，用于在关闭时访问

### 6.2 提取后的收益

1. **代码组织**：信号处理逻辑集中，易于理解和维护
2. **可测试性**：独立的 bootstrap 包可以单独测试
3. **复用性**：其他入口点（如测试工具）可以复用相同的信号处理逻辑
4. **清晰度**：main 函数更专注于业务流程组装

### 6.3 不提取的部分

以下部分保持在 main.go 中：
- `shutdown_budget.go` - 已经是独立文件
- `panic_phase.go` - 已经是独立文件
- 完整的关闭流程（行 8956-9343+）- 高度依赖具体业务组件，不适合提取
- for-shutdown 变量 - 生命周期绑定到 main 函数，提取收益有限
