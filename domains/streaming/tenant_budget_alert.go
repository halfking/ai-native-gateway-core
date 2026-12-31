package streaming

import (
	"context"
	"log/slog"
	"strconv"
	"sync/atomic"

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

func emitTenantQuotaAlert(ctx context.Context, alert maas.TenantQuotaAlert) {
	sink, _ := tenantQuotaAlertSink.Load().(func(context.Context, TenantQuotaAlertEvent))
	if sink == nil {
		return
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Warn("tenant quota alert sink panicked",
				"tenant_id", alert.TenantID,
				"panic", recovered)
		}
	}()
	sink(ctx, TenantQuotaAlertEvent{
		TenantID:        alert.TenantID,
		Message:         alert.Message(),
		ThresholdText:   formatTenantQuotaThreshold(alert.ThresholdPercent),
		EnforcementMode: alert.EnforcementMode,
	})
}

func formatTenantQuotaThreshold(percent float64) string {
	return strconv.FormatFloat(percent*100, 'f', 0, 64) + "%"
}
