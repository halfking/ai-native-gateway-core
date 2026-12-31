package main

import (
	"context"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/internal/observability/alertrouter"
)

// setupTenantQuotaAlert connects the tenant budget gate's quota threshold to
// the process-wide external alert router. The router is default-OFF and its
// tenant-scoped alert key provides delivery dedupe.
func setupTenantQuotaAlert() {
	streaming.SetTenantQuotaAlertSink(func(ctx context.Context, event streaming.TenantQuotaAlertEvent) {
		notifyRuntimeAlert(ctx, alertrouter.Alert{
			Key:      "tenant_quota_threshold:" + event.TenantID,
			Title:    "Tenant quota threshold reached",
			Message:  event.Message,
			Severity: alertrouter.SeverityWarning,
			Source:   "tenant_budget_gate",
			Labels: map[string]string{
				"tenant_id":        event.TenantID,
				"threshold":        event.ThresholdText,
				"enforcement_mode": event.EnforcementMode,
			},
		})
	})
}
