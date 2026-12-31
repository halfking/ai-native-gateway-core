package streaming

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/kaixuan/llm-gateway-go/maas"
)

func TestTenantQuotaAlertSinkWiring(t *testing.T) {
	previous := tenantQuotaAlertSink.Load()
	t.Cleanup(func() {
		if previous == nil {
			return
		}
		tenantQuotaAlertSink.Store(previous)
	})

	var calls atomic.Int32
	var got TenantQuotaAlertEvent
	tenantQuotaAlertSink.Store(func(_ context.Context, event TenantQuotaAlertEvent) {
		calls.Add(1)
		got = event
	})
	emitTenantQuotaAlert(context.Background(), maas.TenantQuotaAlert{
		TenantID:           "tenant-1",
		MonthlyBudgetCents: 2000,
		SpentCents:         1800,
		ThresholdPercent:   0.9,
		EnforcementMode:    maas.BudgetEnforcementWarn,
	})
	if calls.Load() != 1 {
		t.Fatalf("sink calls = %d, want 1", calls.Load())
	}
	if got.TenantID != "tenant-1" || got.Message != "tenant=tenant-1 spent=1800/2000 cents threshold=90.00% mode=warn" ||
		got.ThresholdText != "90%" || got.EnforcementMode != maas.BudgetEnforcementWarn {
		t.Fatalf("router event drifted: %+v", got)
	}
}

func TestTenantQuotaAlertSinkPanicIsContained(t *testing.T) {
	previous := tenantQuotaAlertSink.Load()
	t.Cleanup(func() { tenantQuotaAlertSink.Store(previous) })
	tenantQuotaAlertSink.Store(func(context.Context, TenantQuotaAlertEvent) { panic("test sink panic") })
	emitTenantQuotaAlert(context.Background(), maas.TenantQuotaAlert{TenantID: "tenant-1"})
}
