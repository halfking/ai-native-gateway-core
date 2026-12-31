package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/observability/alertrouter"
	"github.com/kaixuan/llm-gateway-go/maas"
)

// TestSetupTenantQuotaAlertClosesBudgetGateToRouterPath 是 12h 审计 F-02 的
// 生产装配点回归门：setupTenantQuotaAlert() 装配之后，租户配额阈值告警必须
// 能一路走到外部告警路由器的出网通道。
//
// ★ 修复前的原始形态：setupTenantQuotaAlert 只调 streaming.SetTenantQuotaAlertSink，
// 而后者只装 streaming 层 sink；maas 层 sink 在生产从未安装 ⇒
// maas/tenant_budget_alert.go 早退 ⇒ 告警一次都出不去。
// 本测试直接对生产装配函数取证：告警必须抵达 webhook 通道。
func TestSetupTenantQuotaAlertClosesBudgetGateToRouterPath(t *testing.T) {
	type receivedAlert struct {
		alert alertrouter.Alert
	}
	received := make(chan receivedAlert, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a alertrouter.Alert
		_ = json.NewDecoder(r.Body).Decode(&a)
		received <- receivedAlert{alert: a}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	router := alertrouter.New(alertrouter.Config{
		Enabled:      true,
		DedupeWindow: time.Minute,
		Channels: []alertrouter.ChannelConfig{{
			Name:       "test-webhook",
			Type:       alertrouter.ChannelWebhook,
			Enabled:    true,
			WebhookURL: srv.URL,
		}},
	})

	// 接管进程级 router（生产由 getRuntimeAlertRouter 懒装配）。
	// 先消费掉 once，确保后续 getRuntimeAlertRouter() 不会把本测试的 router 覆盖。
	runtimeAlertRouterOnce.Do(func() {})
	previousRouter := runtimeAlertRouter
	runtimeAlertRouter = router
	t.Cleanup(func() {
		runtimeAlertRouter = previousRouter
		if runtimeAlertRouter == nil {
			runtimeAlertRouter = alertrouter.New(alertrouter.ConfigFromEnv())
		}
		maas.SetTenantQuotaAlertSink(nil)
	})

	setupTenantQuotaAlert()

	maas.MaybeEmitTenantQuotaAlert(context.Background(), &maas.MonthlyBudgetVerdict{
		TenantID:           "tenant-wiring",
		EnforcementMode:    maas.BudgetEnforcementWarn,
		MonthlyBudgetCents: 1000,
		SpentCents:         900,
		QuotaAlertPercent:  0.8,
	})

	select {
	case got := <-received:
		if got.alert.Key != "tenant_quota_threshold:tenant-wiring" {
			t.Fatalf("alert key = %q, want tenant-scoped quota threshold key", got.alert.Key)
		}
		if got.alert.Source != "tenant_budget_gate" {
			t.Fatalf("alert source = %q, want tenant_budget_gate", got.alert.Source)
		}
		if got.alert.Severity != alertrouter.SeverityWarning {
			t.Fatalf("alert severity = %q, want %q", got.alert.Severity, alertrouter.SeverityWarning)
		}
		if got.alert.Labels["tenant_id"] != "tenant-wiring" {
			t.Fatalf("alert tenant_id label = %q, want tenant-wiring", got.alert.Labels["tenant_id"])
		}
		if got.alert.Labels["threshold"] != "80%" {
			t.Fatalf("alert threshold label = %q, want 80%%", got.alert.Labels["threshold"])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no alert delivered to the alert router webhook channel: maas→streaming→router path is broken")
	}
}
