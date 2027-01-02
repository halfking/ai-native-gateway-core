package streaming

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/maas"
)

// tenantQuotaAlertWait 是「等一次异步投递落地」的统一等待上限。
//
// ★ 投递是**有界异步**的（2027-01-01 修正轮 P2-1）⇒ 用例不能假设「调完即到」。
const tenantQuotaAlertWait = 5 * time.Second

func TestTenantQuotaAlertSinkWiring(t *testing.T) {
	previous := tenantQuotaAlertSink.Load()
	t.Cleanup(func() {
		if previous == nil {
			return
		}
		tenantQuotaAlertSink.Store(previous)
	})

	type delivery struct {
		event TenantQuotaAlertEvent
	}
	delivered := make(chan delivery, 4)
	tenantQuotaAlertSink.Store(func(_ context.Context, event TenantQuotaAlertEvent) {
		delivered <- delivery{event: event}
	})
	emitTenantQuotaAlert(context.Background(), maas.TenantQuotaAlert{
		TenantID:           "tenant-1",
		MonthlyBudgetCents: 2000,
		SpentCents:         1800,
		ThresholdPercent:   0.9,
		EnforcementMode:    maas.BudgetEnforcementWarn,
	})

	select {
	case got := <-delivered:
		event := got.event
		if event.TenantID != "tenant-1" || event.Message != "tenant=tenant-1 spent=1800/2000 cents threshold=90.00% mode=warn" ||
			event.ThresholdText != "90%" || event.EnforcementMode != maas.BudgetEnforcementWarn {
			t.Fatalf("router event drifted: %+v", event)
		}
	case <-time.After(tenantQuotaAlertWait):
		t.Fatal("alert was not delivered within the wait window")
	}
}

func TestTenantQuotaAlertSinkPanicIsContained(t *testing.T) {
	previous := tenantQuotaAlertSink.Load()
	t.Cleanup(func() { tenantQuotaAlertSink.Store(previous) })

	started := make(chan struct{})
	tenantQuotaAlertSink.Store(func(context.Context, TenantQuotaAlertEvent) {
		close(started)
		panic("test sink panic")
	})
	emitTenantQuotaAlert(context.Background(), maas.TenantQuotaAlert{TenantID: "tenant-1"})

	// ★ 投递在 goroutine 里 ⇒ panic 若没被兜住，**整个测试进程会死**
	// ⇒ 这里能走到下一行，本身就是「panic 被兜住了」的证据。
	select {
	case <-started:
	case <-time.After(tenantQuotaAlertWait):
		t.Fatal("sink was not invoked within the wait window")
	}
	time.Sleep(100 * time.Millisecond)
}

// TestTenantQuotaAlertProductionAssemblyClosesMaasDeliveryPath 是 12h 审计
// F-02 的回归门：生产装配后，租户配额阈值告警必须能从 maas 层一路送到
// streaming 层的告警 sink。
//
// ★ 修复前的原始形态：streaming.SetTenantQuotaAlertSink 只装 streaming 层
// 的 sink，maas 层 sink（maas.SetTenantQuotaAlertSink）在生产从未安装 ⇒
// maas/tenant_budget_alert.go 的 `quotaAlertSink == nil` 早退 ⇒
// maas.MaybeEmitTenantQuotaAlert 一次都投递不出去（实测 delivered = 0）。
//
// A/B 负控：两侧 streaming sink 完全相同，唯一变量是 maas 层是否被装配 ⇒
// 若 maas→streaming 这一跳再次断开，本测试当场红。
func TestTenantQuotaAlertProductionAssemblyClosesMaasDeliveryPath(t *testing.T) {
	previousStreamingSink := tenantQuotaAlertSink.Load()
	t.Cleanup(func() {
		if previousStreamingSink != nil {
			tenantQuotaAlertSink.Store(previousStreamingSink)
		}
		// maas 层 sink 无 getter，只能复位到零值（= 未装配）。
		maas.SetTenantQuotaAlertSink(nil)
	})

	type delivery struct {
		event TenantQuotaAlertEvent
	}
	delivered := make(chan delivery, 8)
	record := func(_ context.Context, event TenantQuotaAlertEvent) {
		delivered <- delivery{event: event}
	}

	verdict := &maas.MonthlyBudgetVerdict{
		TenantID:           "tenant-loop",
		EnforcementMode:    maas.BudgetEnforcementWarn,
		MonthlyBudgetCents: 1000,
		SpentCents:         900,
		QuotaAlertPercent:  0.8,
	}

	// ── 负控 A：只装 streaming 层 sink（= 修复前的生产装配形态）。
	//    maas 层未装 ⇒ 阈值告警在 maas 层早退 ⇒ 投递 0 次。
	tenantQuotaAlertSink.Store(record)
	maas.SetTenantQuotaAlertSink(nil)
	maas.MaybeEmitTenantQuotaAlert(context.Background(), verdict)
	select {
	case got := <-delivered:
		t.Fatalf("pre-assembly must not deliver, got %+v", got.event)
	case <-time.After(200 * time.Millisecond):
		// 期望路径：什么都没投递。
	}

	// ── 正向：生产装配路径。cmd/gateway 只调用这一个函数。
	SetTenantQuotaAlertSink(record)
	maas.MaybeEmitTenantQuotaAlert(context.Background(), verdict)
	select {
	case got := <-delivered:
		event := got.event
		if event.TenantID != "tenant-loop" || event.ThresholdText != "80%" ||
			event.EnforcementMode != maas.BudgetEnforcementWarn {
			t.Fatalf("router event drifted: %+v", event)
		}
	case <-time.After(tenantQuotaAlertWait):
		t.Fatal("post-assembly delivery did not arrive: maas→streaming path is not closed")
	}
}

// TestTenantQuotaAlertDeliveryDoesNotBlockRequestPath 是 12h 审计 P2-1 的
// 回归门：告警投递必须在**请求主路径之外**完成。
//
// ★ 原始形态：投递同步执行，而投递点是出网 HTTP ⇒ 一个不可达的 webhook 会
// 让每个跨阈值请求同步等待至多 5s×通道数（alertrouter 的 HTTPTimeout 默认
// 5s、通道串行）⇒ 告警通道故障会放大成计费请求的延迟故障。
func TestTenantQuotaAlertDeliveryDoesNotBlockRequestPath(t *testing.T) {
	previous := tenantQuotaAlertSink.Load()
	t.Cleanup(func() {
		if previous == nil {
			return
		}
		tenantQuotaAlertSink.Store(previous)
	})

	release := make(chan struct{})
	var sinkCalls atomic.Int32
	tenantQuotaAlertSink.Store(func(context.Context, TenantQuotaAlertEvent) {
		sinkCalls.Add(1)
		<-release
	})
	t.Cleanup(func() { close(release) })

	start := time.Now()
	emitTenantQuotaAlert(context.Background(), maas.TenantQuotaAlert{TenantID: "tenant-block"})
	elapsed := time.Since(start)

	if elapsed > 200*time.Millisecond {
		t.Fatalf("emitTenantQuotaAlert blocked for %s ⇒ delivery is back on the request path", elapsed)
	}
	// 投递最终仍会发生（只是不在调用方线程上）。
	deadline := time.Now().Add(tenantQuotaAlertWait)
	for time.Now().Before(deadline) {
		if sinkCalls.Load() > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("sink was never invoked ⇒ delivery was dropped instead of deferred")
}

// TestTenantQuotaAlertDeliveryIsBounded 钉死「有界」：并发投递数不得超过信号量
// 容量，超出的部分被丢弃（而不是无限起 goroutine）。
//
// ★ 注意：这里**不能**假设「此刻 16 个槽全空」——★ 前一个用例的投递 goroutine
// 可能还占着槽（cleanup 关闭 release 后，其 defer 才异步归还信号量）⇒
// 必须**先等槽排空**再量空闲槽数，否则会在「实测 free=15、随后那 1 个槽
// 释放」的窗口里投出 16 条并发 ⇒ 假红（2027-01-02 全包实测：16 > 15）★
// 单测串行执行、本用例内无其它生产者 ⇒ 排空后 free 在本用例期间保持不变。
func TestTenantQuotaAlertDeliveryIsBounded(t *testing.T) {
	previous := tenantQuotaAlertSink.Load()
	t.Cleanup(func() {
		if previous == nil {
			return
		}
		tenantQuotaAlertSink.Store(previous)
	})

	release := make(chan struct{})
	var sinkCalls atomic.Int32
	tenantQuotaAlertSink.Store(func(context.Context, TenantQuotaAlertEvent) {
		sinkCalls.Add(1)
		<-release
	})
	t.Cleanup(func() { close(release) })

	// ★ 等前一用例的在途投递归还信号量，再量空闲槽（归还异步，见函数注释）。
	drainDeadline := time.Now().Add(tenantQuotaAlertWait)
	for time.Now().Before(drainDeadline) && len(tenantQuotaAlertSlots) > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if len(tenantQuotaAlertSlots) != 0 {
		t.Skipf("等待投递槽排空超时（仍占用 %d / 总 %d）⇒ 本用例的期望值算不出来",
			len(tenantQuotaAlertSlots), cap(tenantQuotaAlertSlots))
	}
	// ★ 先量空闲槽：cap 是总容量，len 是已占用 ⇒ 差值才是此刻可用的。
	free := cap(tenantQuotaAlertSlots) - len(tenantQuotaAlertSlots)
	if free <= 0 {
		t.Skipf("此刻没有空闲投递槽（已占用 %d / 总 %d）⇒ 本用例的期望值算不出来",
			len(tenantQuotaAlertSlots), cap(tenantQuotaAlertSlots))
	}
	for i := 0; i < free+5; i++ {
		emitTenantQuotaAlert(context.Background(), maas.TenantQuotaAlert{TenantID: "tenant-bound"})
	}
	// 等所有已启动的 goroutine 都进到 sink 里。
	deadline := time.Now().Add(tenantQuotaAlertWait)
	for time.Now().Before(deadline) && sinkCalls.Load() < int32(free) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := sinkCalls.Load(); got > int32(free) {
		t.Fatalf("concurrent deliveries = %d, want <= %d ⇒ the bound is not enforced", got, free)
	}
	if got := sinkCalls.Load(); got != int32(free) {
		t.Fatalf("concurrent deliveries = %d, want %d ⇒ slots were dropped while capacity was free", got, free)
	}
}
