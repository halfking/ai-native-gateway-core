package maas

import (
	"context"
	"log/slog"
	"testing"
)

func TestShouldAlertTenantQuotaThreshold(t *testing.T) {
	cases := []struct {
		name    string
		verdict *MonthlyBudgetVerdict
		want    bool
	}{
		{"zero threshold disables alert", &MonthlyBudgetVerdict{MonthlyBudgetCents: 100, SpentCents: 90}, false},
		{"below threshold", &MonthlyBudgetVerdict{MonthlyBudgetCents: 100, SpentCents: 79, QuotaAlertPercent: 0.8}, false},
		{"threshold boundary", &MonthlyBudgetVerdict{MonthlyBudgetCents: 100, SpentCents: 80, QuotaAlertPercent: 0.8}, true},
		{"above threshold", &MonthlyBudgetVerdict{MonthlyBudgetCents: 100, SpentCents: 81, QuotaAlertPercent: 0.8}, true},
		{"zero budget disables alert", &MonthlyBudgetVerdict{SpentCents: 1, QuotaAlertPercent: 0.8}, false},
		{"nil verdict disables alert", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldAlertTenantQuota(tc.verdict); got != tc.want {
				t.Fatalf("shouldAlertTenantQuota = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMaybeEmitTenantQuotaAlertPositiveAndNegative(t *testing.T) {
	previous := quotaAlertSink
	t.Cleanup(func() { quotaAlertSink = previous })

	var got []TenantQuotaAlert
	SetTenantQuotaAlertSink(func(_ context.Context, alert TenantQuotaAlert) {
		got = append(got, alert)
	})
	under := &MonthlyBudgetVerdict{TenantID: "under", MonthlyBudgetCents: 100, SpentCents: 79, QuotaAlertPercent: 0.8}
	MaybeEmitTenantQuotaAlert(context.Background(), under)
	if len(got) != 0 {
		t.Fatalf("under-threshold verdict must not alert, got %+v", got)
	}

	over := &MonthlyBudgetVerdict{
		TenantID:           "over",
		EnforcementMode:    BudgetEnforcementWarn,
		MonthlyBudgetCents: 100,
		SpentCents:         90,
		QuotaAlertPercent:  0.8,
	}
	MaybeEmitTenantQuotaAlert(context.Background(), over)
	if len(got) != 1 {
		t.Fatalf("threshold crossing must alert once, got %+v", got)
	}
	alert := got[0]
	if alert.TenantID != "over" || alert.SpentCents != 90 || alert.MonthlyBudgetCents != 100 || alert.ThresholdPercent != 0.8 {
		t.Fatalf("alert fields drifted: %+v", alert)
	}
}

func TestMaybeEmitTenantQuotaAlertRecoversFromSinkPanic(t *testing.T) {
	previous := quotaAlertSink
	t.Cleanup(func() {
		quotaAlertSink = previous
		slog.SetDefault(slog.Default())
	})
	SetTenantQuotaAlertSink(func(context.Context, TenantQuotaAlert) { panic("delivery transport panic") })
	slog.SetDefault(slog.New(slog.DiscardHandler))
	verdict := &MonthlyBudgetVerdict{MonthlyBudgetCents: 100, SpentCents: 90, QuotaAlertPercent: 0.8}
	MaybeEmitTenantQuotaAlert(context.Background(), verdict)
}
