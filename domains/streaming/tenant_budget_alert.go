package streaming

import (
	"context"
	"log/slog"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/kaixuan/llm-gateway-go/maas"
)

// TenantQuotaAlertEvent is the transport-neutral event passed to the gateway
// assembly layer. Keeping the concrete alert router out of streaming preserves
// the domain dependency boundary.
type TenantQuotaAlertEvent struct {
	TenantID        string
	Message         string
	ThresholdText   string
	EnforcementMode string
}

// tenantQuotaAlertSink is assigned during gateway assembly. nil keeps the
// pre-existing log-only behavior; the external router supplies dedupe.
var tenantQuotaAlertSink atomic.Value

// tenantQuotaAlertSlots bounds the number of quota-alert deliveries that may
// run concurrently.
//
// ★ 2027-01-01 修正轮（P2-1，12h 审计独立复核发现）：告警投递是**出网 HTTP**
// （alertrouter 的 sendChannel → postJSON → client.Do），而投递点位于**计费
// 请求主路径**（domains/streaming/handler.go:2006 的预算闸内，在上游调用之前）
// ⇒ 一个不可达的 webhook 会让**每一个跨阈值请求**同步等待至多
// 5s×通道数（alertrouter 的 HTTPTimeout 默认 5s、通道串行、无 goroutine）。
// 且投递失败**不写去重时间戳**（alertrouter 只在 anySent 时写）
// ⇒ 下一个请求立即重投 ⇒ 延迟被逐请求放大。
//
// ⇒ 投递改为「有界异步」：信号量 + 满了就丢 + panic 守卫 + 有界超时。
// 范式同 domains/streaming/executors/health_tracker.go 的 spawnHealthWrite。
// 语义代价：投递失败不再阻塞请求（告警是警告，不是计费请求的前置条件）；
// 被丢弃的告警不写去重时间戳 ⇒ 下一个跨阈值请求会重试。
var tenantQuotaAlertSlots = make(chan struct{}, 16)

// tenantQuotaAlertTimeout bounds a single delivery attempt.
//
// ★ 取 10s：alertrouter 的单通道 HTTPTimeout 默认 5s ⇒ 留一倍余量给多通道串行。
const tenantQuotaAlertTimeout = 10 * time.Second

// SetTenantQuotaAlertSink installs the production alert adapter.
//
// ★ 2027-01-01 修正轮（12h 审计 F-02）：本函数原先只装 streaming 层的 sink，
// 而 maas 层的 quotaAlertSink（由 maas.SetTenantQuotaAlertSink 安装）**在生产
// 从未被安装** ⇒ maas.MaybeEmitTenantQuotaAlert 在其 nil 判断处早退
// ⇒ domains/streaming/handler.go 里的阈值告警【一次都投递不出去】。
// （实测：按生产装配复刻，delivered = 0。）
//
// ⇒ 本函数在装 streaming sink 的同时，把 maas 层 sink 接到本包的
// emitTenantQuotaAlert 适配器上 ⇒ 链路闭合为
// handler → maas.MaybeEmitTenantQuotaAlert → maas sink
// → streaming.emitTenantQuotaAlert → streaming sink → alertrouter。
//
// 装配顺序说明：cmd/gateway 的 setupTenantQuotaAlert 只调本函数；
// maas 层 sink 由本函数代装，避免要求调用方记住两段装配。
func SetTenantQuotaAlertSink(sink func(context.Context, TenantQuotaAlertEvent)) {
	if sink == nil {
		tenantQuotaAlertSink.Store(func(context.Context, TenantQuotaAlertEvent) {})
	} else {
		tenantQuotaAlertSink.Store(sink)
	}
	// ★ 闭合 maas → streaming 这一跳（否则上面说的链路断在 maas 层）。
	maas.SetTenantQuotaAlertSink(emitTenantQuotaAlert)
}

// emitTenantQuotaAlert 把一条 maas 层告警适配成 streaming 层事件并投递。
//
// ★ 投递是**有界异步**的（2027-01-01 修正轮 P2-1）：
// 本函数在**计费请求主路径**上被调用，而 sink 的实现会做出网 HTTP
// ⇒ 同步投递会让一个不可达的 webhook 把每个跨阈值请求拖慢 5s×通道数。
// ⇒ 本函数只做「取信号量 + 起 goroutine」，立刻返回；
// 真正的投递在 goroutine 里做，带 panic 守卫与有界超时。
//
// ★ ctx 语义：请求 ctx 在 handler 返回时即被取消 ⇒ goroutine 内**不能**直接
// 用它（否则每次投递都是 "context canceled"）⇒ 用 context.WithoutCancel
// 脱离取消、再加有界超时（同 domains/streaming/executors/health_tracker.go）。
func emitTenantQuotaAlert(ctx context.Context, alert maas.TenantQuotaAlert) {
	sink, _ := tenantQuotaAlertSink.Load().(func(context.Context, TenantQuotaAlertEvent))
	if sink == nil {
		return
	}
	select {
	case tenantQuotaAlertSlots <- struct{}{}:
	default:
		// ★ 满了就丢：告警是警告，不是请求的前置条件 ⇒
		// 丢一条不能变成「拖慢/拒绝计费请求」。
		slog.Warn("tenant quota alert delivery bound reached, alert dropped",
			"tenant_id", alert.TenantID)
		return
	}
	event := TenantQuotaAlertEvent{
		TenantID:        alert.TenantID,
		Message:         alert.Message(),
		ThresholdText:   formatTenantQuotaThreshold(alert.ThresholdPercent),
		EnforcementMode: alert.EnforcementMode,
	}
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Warn("tenant quota alert sink panicked",
					"tenant_id", alert.TenantID,
					"panic", recovered)
			}
			<-tenantQuotaAlertSlots
		}()
		deliverCtx := ctx
		if deliverCtx == nil {
			deliverCtx = context.Background()
		}
		deliverCtx, cancel := context.WithTimeout(context.WithoutCancel(deliverCtx), tenantQuotaAlertTimeout)
		defer cancel()
		sink(deliverCtx, event)
	}()
}

func formatTenantQuotaThreshold(percent float64) string {
	return strconv.FormatFloat(percent*100, 'f', 0, 64) + "%"
}
