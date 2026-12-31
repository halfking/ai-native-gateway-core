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
func SetTenantQuotaAlertSink(sink func(context.Context, TenantQuotaAlertEvent)) {
	if sink == nil {
		tenantQuotaAlertSink.Store(func(context.Context, TenantQuotaAlertEvent) {})
		return
	}
	tenantQuotaAlertSink.Store(sink)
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
