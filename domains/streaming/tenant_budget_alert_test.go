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

	var delivered atomic.Int32
	var got TenantQuotaAlertEvent
	record := func(_ context.Context, event TenantQuotaAlertEvent) {
		delivered.Add(1)
		got = event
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
	if delivered.Load() != 0 {
		t.Fatalf("pre-assembly delivery = %d, want 0 (maas sink must stay nil before assembly)", delivered.Load())
	}

	// ── 正向：生产装配路径。cmd/gateway 只调用这一个函数。
	SetTenantQuotaAlertSink(record)
	maas.MaybeEmitTenantQuotaAlert(context.Background(), verdict)
	if delivered.Load() != 1 {
		t.Fatalf("post-assembly delivery = %d, want 1 (maas→streaming path must be closed)", delivered.Load())
	}
	if got.TenantID != "tenant-loop" || got.ThresholdText != "80%" ||
		got.EnforcementMode != maas.BudgetEnforcementWarn {
		t.Fatalf("router event drifted: %+v", got)
	}
}
