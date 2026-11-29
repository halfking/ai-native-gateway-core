package streaming

import (
	"context"
	"testing"

	"github.com/kaixuan/llm-gateway-go/maas/billing"
)

// TestChatHandler_loadBillingConfig 测试计费配置加载。
func TestChatHandler_loadBillingConfig(t *testing.T) {
	t.Run("loader_nil", func(t *testing.T) {
		h := &ChatHandler{billingLoader: nil}
		config := h.loadBillingConfig(context.Background(), "tenant-123")
		if config != nil {
			t.Error("expected nil config when loader is nil")
		}
	})

	t.Run("loader_returns_config", func(t *testing.T) {
		mockLoader := &mockBillingLoader{
			config: &billing.BillingConfig{
				TenantID:    "tenant-123",
				BillingMode: billing.ModeTokenPlan,
			},
		}
		h := &ChatHandler{billingLoader: mockLoader}
		config := h.loadBillingConfig(context.Background(), "tenant-123")
		if config == nil {
			t.Fatal("expected non-nil config")
		}
		if config.TenantID != "tenant-123" {
			t.Errorf("expected tenant_id=tenant-123, got %s", config.TenantID)
		}
	})

	t.Run("loader_error_returns_nil", func(t *testing.T) {
		mockLoader := &mockBillingLoader{shouldFail: true}
		h := &ChatHandler{billingLoader: mockLoader}
		config := h.loadBillingConfig(context.Background(), "tenant-123")
		if config != nil {
			t.Error("expected nil config on loader error")
		}
	})
}

// TestChatHandler_recordBillingUsage 测试使用量记录。
func TestChatHandler_recordBillingUsage(t *testing.T) {
	t.Run("nil_config", func(t *testing.T) {
		h := &ChatHandler{}
		// Should not panic
		h.recordBillingUsage(context.Background(), "tenant-123", nil, 1000)
	})

	t.Run("zero_tokens", func(t *testing.T) {
		config := &billing.BillingConfig{BillingMode: billing.ModeTokenPlan}
		h := &ChatHandler{}
		// Should not panic
		h.recordBillingUsage(context.Background(), "tenant-123", config, 0)
	})

	t.Run("pay_as_you_go_no_recording", func(t *testing.T) {
		config := &billing.BillingConfig{BillingMode: billing.ModePayAsYouGo}
		mockQuota := &mockQuotaManager{}
		h := &ChatHandler{billingQuota: mockQuota}
		h.recordBillingUsage(context.Background(), "tenant-123", config, 1000)
		if mockQuota.recordCalled {
			t.Error("expected no RecordUsage call for pay_as_you_go")
		}
	})

	t.Run("token_plan_records_usage", func(t *testing.T) {
		config := &billing.BillingConfig{BillingMode: billing.ModeTokenPlan}
		mockQuota := &mockQuotaManager{}
		h := &ChatHandler{billingQuota: mockQuota}
		h.recordBillingUsage(context.Background(), "tenant-123", config, 1000)
		if !mockQuota.recordCalled {
			t.Error("expected RecordUsage to be called for token_plan")
		}
		if mockQuota.lastAmount != 1000 {
			t.Errorf("expected amount=1000, got %d", mockQuota.lastAmount)
		}
	})

	t.Run("token_plan_quota_manager_nil", func(t *testing.T) {
		config := &billing.BillingConfig{BillingMode: billing.ModeTokenPlan}
		h := &ChatHandler{billingQuota: nil}
		// Should log warning but not panic
		h.recordBillingUsage(context.Background(), "tenant-123", config, 1000)
	})

	t.Run("booster_pack_no_recording", func(t *testing.T) {
		config := &billing.BillingConfig{BillingMode: billing.ModeBoosterPack}
		mockQuota := &mockQuotaManager{}
		h := &ChatHandler{billingQuota: mockQuota}
		h.recordBillingUsage(context.Background(), "tenant-123", config, 1000)
		if mockQuota.recordCalled {
			t.Error("expected no RecordUsage call for booster_pack")
		}
	})
}

// mockBillingLoader implements the loader interface for testing.
type mockBillingLoader struct {
	config     *billing.BillingConfig
	shouldFail bool
}

func (m *mockBillingLoader) LoadByTenantID(ctx context.Context, tenantID string) (*billing.BillingConfig, error) {
	if m.shouldFail {
		return nil, context.DeadlineExceeded
	}
	return m.config, nil
}

// mockQuotaManager implements QuotaManager for testing.
type mockQuotaManager struct {
	recordCalled bool
	lastAmount   int64
}

func (m *mockQuotaManager) RecordUsage(ctx context.Context, tenantID string, amount int64) error {
	m.recordCalled = true
	m.lastAmount = amount
	return nil
}

func (m *mockQuotaManager) GetUsage(ctx context.Context, tenantID string, period billing.TimePeriod) (*billing.QuotaUsage, error) {
	return nil, nil
}

func (m *mockQuotaManager) ResetQuota(ctx context.Context, tenantID string, period billing.TimePeriod) error {
	return nil
}

func (m *mockQuotaManager) GetRemainingQuota(ctx context.Context, tenantID string, period billing.TimePeriod) (int64, error) {
	return 0, nil
}
