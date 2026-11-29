package billing

import (
	"context"
	"testing"
	"time"
)

// TestShouldResetQuota 测试配额重置时间判定。
func TestShouldResetQuota(t *testing.T) {
	tests := []struct {
		name string
		now  time.Time
		last time.Time
		want bool
	}{
		{
			name: "1st of month, 0:00, first time",
			now:  time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC),
			last: time.Time{},
			want: true,
		},
		{
			name: "1st of month, 0:30, 24h since last",
			now:  time.Date(2024, 12, 1, 0, 30, 0, 0, time.UTC),
			last: time.Date(2024, 11, 1, 0, 0, 0, 0, time.UTC),
			want: true,
		},
		{
			name: "1st of month, 0:00, but only 1h since last",
			now:  time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC),
			last: time.Date(2024, 11, 30, 23, 0, 0, 0, time.UTC),
			want: false,
		},
		{
			name: "2nd of month, 0:00",
			now:  time.Date(2024, 12, 2, 0, 0, 0, 0, time.UTC),
			last: time.Time{},
			want: false,
		},
		{
			name: "1st of month, 1:00 (missed window)",
			now:  time.Date(2024, 12, 1, 1, 0, 0, 0, time.UTC),
			last: time.Time{},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := shouldResetQuota(tt.now, tt.last)
			if got != tt.want {
				t.Errorf("shouldResetQuota() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestShouldCheckPackExpiry 测试增值包过期检查时间判定。
func TestShouldCheckPackExpiry(t *testing.T) {
	tests := []struct {
		name string
		now  time.Time
		last time.Time
		want bool
	}{
		{
			name: "0:00, first time",
			now:  time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC),
			last: time.Time{},
			want: true,
		},
		{
			name: "0:30, 24h since last",
			now:  time.Date(2024, 12, 2, 0, 30, 0, 0, time.UTC),
			last: time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC),
			want: true,
		},
		{
			name: "0:00, but only 1h since last",
			now:  time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC),
			last: time.Date(2024, 11, 30, 23, 0, 0, 0, time.UTC),
			want: false,
		},
		{
			name: "1:00 (missed window)",
			now:  time.Date(2024, 12, 1, 1, 0, 0, 0, time.UTC),
			last: time.Time{},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := shouldCheckPackExpiry(tt.now, tt.last)
			if got != tt.want {
				t.Errorf("shouldCheckPackExpiry() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestShouldPreload 测试预加载时间判定。
func TestShouldPreload(t *testing.T) {
	tests := []struct {
		name string
		now  time.Time
		last time.Time
		want bool
	}{
		{
			name: "0:00, first time",
			now:  time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC),
			last: time.Time{},
			want: true,
		},
		{
			name: "0:05, 5min since last",
			now:  time.Date(2024, 12, 1, 0, 5, 0, 0, time.UTC),
			last: time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC),
			want: true,
		},
		{
			name: "0:10, 5min since last",
			now:  time.Date(2024, 12, 1, 0, 10, 0, 0, time.UTC),
			last: time.Date(2024, 12, 1, 0, 5, 0, 0, time.UTC),
			want: true,
		},
		{
			name: "0:05, but only 1min since last",
			now:  time.Date(2024, 12, 1, 0, 5, 0, 0, time.UTC),
			last: time.Date(2024, 12, 1, 0, 4, 0, 0, time.UTC),
			want: false,
		},
		{
			name: "0:03 (not multiple of 5)",
			now:  time.Date(2024, 12, 1, 0, 3, 0, 0, time.UTC),
			last: time.Time{},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := shouldPreload(tt.now, tt.last)
			if got != tt.want {
				t.Errorf("shouldPreload() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestSetupCronJobs_AllNil 测试全部组件为 nil 时的 no-op 行为。
func TestSetupCronJobs_AllNil(t *testing.T) {
	cj := SetupCronJobs(nil, nil, nil, nil)
	if cj == nil {
		t.Fatal("expected non-nil CronJobs handle")
	}
	cj.Stop() // 应该不 panic
}

// TestCronJobs_StopWithoutStart 测试 Stop 在未启动时的健壮性。
func TestCronJobs_StopWithoutStart(t *testing.T) {
	cj := &CronJobs{} // no-op handle
	cj.Stop()         // 应该不 panic
}

// mockQuotaManager 是用于测试的 quota manager stub。
type mockQuotaManager struct {
	resetCalled bool
	resetCount  int
}

func (m *mockQuotaManager) GetUsage(ctx context.Context, tenantID string, period TimePeriod) (*QuotaUsage, error) {
	return &QuotaUsage{TotalQuota: 1000000, UsedQuota: 0}, nil
}

func (m *mockQuotaManager) RecordUsage(ctx context.Context, tenantID string, amount int64) error {
	return nil
}

func (m *mockQuotaManager) ResetQuota(ctx context.Context, tenantID string, period TimePeriod) error {
	m.resetCalled = true
	m.resetCount++
	return nil
}

func (m *mockQuotaManager) GetRemainingQuota(ctx context.Context, tenantID string, period TimePeriod) (int64, error) {
	return 1000000, nil
}

// mockConfigLoader 是用于测试的 config loader stub。
type mockConfigLoader struct {
	tenants []string
}

func (m *mockConfigLoader) ListTenantsByMode(ctx context.Context, mode BillingMode) ([]string, error) {
	return m.tenants, nil
}

// mockPackManager 是用于测试的 pack manager stub。
type mockPackManager struct {
	expireCalled bool
}

func (m *mockPackManager) GetPacks(ctx context.Context, tenantID string) ([]*Pack, error) {
	return nil, nil
}

func (m *mockPackManager) DeductFromPacks(ctx context.Context, tenantID string, amount int64, strategy string) (int64, int64, error) {
	return 0, 0, nil
}

func (m *mockPackManager) PreviewDeduction(ctx context.Context, tenantID string, amount int64, strategy string) (int64, int64, error) {
	return 0, 0, nil
}

func (m *mockPackManager) GetTotalRemaining(ctx context.Context, tenantID string) (int64, error) {
	return 0, nil
}

func (m *mockPackManager) AddPack(ctx context.Context, pack *Pack) error {
	return nil
}

func (m *mockPackManager) ExpirePacks(ctx context.Context, tenantID string) error {
	m.expireCalled = true
	return nil
}

// TestPreloadHotConfigs 测试预加载函数（需要真实 loader，这里只测试不 panic）。
func TestPreloadHotConfigs(t *testing.T) {
	// nil loader 应该安全返回（调用方已守卫 + 函数内部应有 nil 检查）
	preloadHotConfigs(nil) // 应该不 panic
}

// TestResetMonthlyQuotas 测试配额重置函数。
func TestResetMonthlyQuotas(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		mock := &mockQuotaManager{}
		mockLoader := &mockConfigLoader{tenants: []string{"tenant-a", "tenant-b"}}
		
		resetMonthlyQuotas(mockLoader, mock)
		
		if !mock.resetCalled {
			t.Error("expected ResetQuota to be called")
		}
		if mock.resetCount != 2 {
			t.Errorf("expected 2 reset calls, got %d", mock.resetCount)
		}
	})
	
	t.Run("nil_loader", func(t *testing.T) {
		mock := &mockQuotaManager{}
		resetMonthlyQuotas(nil, mock)
		if mock.resetCalled {
			t.Error("expected no reset calls when loader is nil")
		}
	})
	
	t.Run("nil_quota_manager", func(t *testing.T) {
		mockLoader := &mockConfigLoader{tenants: []string{"tenant-a"}}
		resetMonthlyQuotas(mockLoader, nil)
		// Should log warning and return early
	})
	
	t.Run("no_tenants", func(t *testing.T) {
		mock := &mockQuotaManager{}
		mockLoader := &mockConfigLoader{tenants: []string{}}
		resetMonthlyQuotas(mockLoader, mock)
		if mock.resetCalled {
			t.Error("expected no reset calls when no tenants")
		}
	})
}

// TestCheckExpiredPacks 测试过期检查函数。
func TestCheckExpiredPacks(t *testing.T) {
	mock := &mockPackManager{}
	checkExpiredPacks(mock)
	if !mock.expireCalled {
		t.Error("expected ExpirePacks to be called")
	}
}
