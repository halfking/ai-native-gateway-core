package maas

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// TenantQuotaAlert is emitted when monthly spend crosses the tenant's
// configured quota_alert_threshold. Data faces call this at the budget gate,
// while cmd/gateway wires the sink to the process-wide alert router.
type TenantQuotaAlert struct {
	TenantID           string
	MonthlyBudgetCents int64
	SpentCents         int64
	ThresholdPercent   float64
	EnforcementMode    string
	FiredAt            time.Time
}

// Message returns a compact operator-facing alert body.
func (a TenantQuotaAlert) Message() string {
	return fmt.Sprintf("tenant=%s spent=%d/%d cents threshold=%.2f%% mode=%s",
		a.TenantID, a.SpentCents, a.MonthlyBudgetCents,
		a.ThresholdPercent*100, a.EnforcementMode)
}

// quotaAlertSink is intentionally package-private: the streaming data plane
// must not depend on a concrete external delivery transport. nil keeps the
// pre-existing log-only behavior; the router supplies identity-based dedupe.
var quotaAlertSink func(context.Context, TenantQuotaAlert)

// SetTenantQuotaAlertSink installs the production alert delivery sink. It is
// used once during gateway assembly; tests may replace and restore it. nil
// disables delivery, which is the zero-dependency default.
func SetTenantQuotaAlertSink(sink func(context.Context, TenantQuotaAlert)) {
	quotaAlertSink = sink
}

// MaybeEmitTenantQuotaAlert delivers one threshold-crossing alert. Delivery
// failures are non-fatal and logged only: budget warnings must not turn a
// billable request into a gateway failure.
func MaybeEmitTenantQuotaAlert(ctx context.Context, verdict *MonthlyBudgetVerdict) {
	if verdict == nil || !shouldAlertTenantQuota(verdict) || quotaAlertSink == nil {
		return
	}
	alert := TenantQuotaAlert{
		TenantID:           verdict.TenantID,
		MonthlyBudgetCents: verdict.MonthlyBudgetCents,
		SpentCents:         verdict.SpentCents,
		ThresholdPercent:   verdict.QuotaAlertPercent,
		EnforcementMode:    verdict.EnforcementMode,
		FiredAt:            time.Now().UTC(),
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("tenant quota alert delivery panicked",
				"tenant_id", alert.TenantID,
				"panic", recovered)
		}
	}()
	quotaAlertSink(ctx, alert)
}

// shouldAlertTenantQuota is the threshold decision boundary. A zero threshold
// means "no alert"; 100 crosses together with hard enforcement at the budget.
func shouldAlertTenantQuota(verdict *MonthlyBudgetVerdict) bool {
	if verdict == nil || verdict.QuotaAlertPercent <= 0 || verdict.MonthlyBudgetCents <= 0 {
		return false
	}
	return float64(verdict.SpentCents) >= float64(verdict.MonthlyBudgetCents)*verdict.QuotaAlertPercent
}
