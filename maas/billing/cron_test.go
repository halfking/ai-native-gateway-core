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
	cj := SetupCronJobs(nil, nil, nil, nil, nil, nil, nil)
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
	// windowSpecs 是 ListTenantWindowConfigs 的返回值（2026-12-05 N1 接线门）。
	windowSpecs []TenantWindowSpec
}

func (m *mockConfigLoader) ListTenantsByMode(ctx context.Context, mode BillingMode) ([]string, error) {
	return m.tenants, nil
}

// ListTenantWindowConfigs 实现 WindowQuotaConfigLister（2026-12-05 N1 接线门）：
// mock 与生产 Loader 同样落上这个方法，collectMetrics 的可选接口断言
// 在测试里才与生产走同一条路。
func (m *mockConfigLoader) ListTenantWindowConfigs(ctx context.Context) ([]TenantWindowSpec, error) {
	return m.windowSpecs, nil
}

// 编译期断言：mock 与生产实现都必须满足 WindowQuotaConfigLister——
// 少了任何一边，collectMetrics 里的类型断言在生产/测试两态都会静默失败。
var (
	_ WindowQuotaConfigLister = (*DatabaseConfigLoader)(nil) // loader.go 内已断言，此处重复钉住测试可见性
	_ WindowQuotaConfigLister = (*mockConfigLoader)(nil)
)

// mockPackManager 是用于测试的 pack manager stub。
type mockPackManager struct {
	expireCalled bool
	// expiredTenants 记录每次 ExpirePacks 收到的 tenantID（A-7 判据用）。
	expiredTenants []string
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
	m.expiredTenants = append(m.expiredTenants, tenantID)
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
//
// ★ 12h 审计轮 A-7：旧实现传**空 tenantID** ⇒ DBPackManager 的
//
//	`WHERE tenant_id = $1` 匹配不到任何真实租户 ⇒ **过期增值包永远清不掉**，
//	而 cron 仍打印「completed」（假成功）。修法：逐租户调用。
//	⇒ 判据钉住「收到的是**真实租户 id**、且每个租户都被调用一次」。
func TestCheckExpiredPacks(t *testing.T) {
	t.Run("逐租户过期", func(t *testing.T) {
		mock := &mockPackManager{}
		lister := &mockConfigLoader{tenants: []string{"tenant-a", "tenant-b"}}
		checkExpiredPacks(lister, mock)
		if !mock.expireCalled {
			t.Fatal("expected ExpirePacks to be called")
		}
		if len(mock.expiredTenants) != 2 {
			t.Fatalf("ExpirePacks 调用次数 = %d，期望 2（每个 booster_pack 租户一次）", len(mock.expiredTenants))
		}
		for _, id := range mock.expiredTenants {
			if id == "" {
				t.Fatal("A-7 回归：ExpirePacks 收到了空 tenantID ⇒ `WHERE tenant_id=''` " +
					"匹配不到任何真实租户 ⇒ 过期增值包永远清不掉")
			}
		}
	})

	t.Run("没有租户时不调用", func(t *testing.T) {
		mock := &mockPackManager{}
		lister := &mockConfigLoader{tenants: []string{}}
		checkExpiredPacks(lister, mock)
		if mock.expireCalled {
			t.Error("无 booster_pack 租户时不得调用 ExpirePacks")
		}
	})

	t.Run("组件缺失时安全返回", func(t *testing.T) {
		mock := &mockPackManager{}
		checkExpiredPacks(nil, mock)
		checkExpiredPacks(&mockConfigLoader{tenants: []string{"t"}}, nil)
		if mock.expireCalled {
			t.Error("组件缺失时不得调用 ExpirePacks")
		}
	})
}

// recordingWindowReader 记账型窗口读面：把每次 GetWindowUsage 的调用记下来，
// 供接线门断言「collectMetrics 真的把窗口规格消费掉了」。
type recordingWindowReader struct {
	queries []string // "tenantID:window"
}

func (r *recordingWindowReader) GetWindowUsage(ctx context.Context, tenantID string, kind WindowKind, period TimePeriod) (int64, error) {
	r.queries = append(r.queries, tenantID+":"+string(kind))
	return 300, nil
}

// TestCollectMetricsWindowQuotaWired 是 N1 假接线的回归门（2026-12-05 批判式审计轮）。
//
// 事故形态：L332 轮把窗口采集写成 `lister.(WindowQuotaConfigLister)` 可选
// 接口断言，但生产传入的 *DatabaseConfigLoader 没有该方法 ⇒ 断言在生产
// 恒失败、静默 continue ⇒ billing_window_quota_* 指标依旧恒 0。
// 本用例的判据：collectMetrics(mock(lister 带窗口规格), windowReader) 之后
// reader 必须**真的被查询**——「规格列出来了但 reader 零查询」即接线断。
func TestCollectMetricsWindowQuotaWired(t *testing.T) {
	lister := &mockConfigLoader{
		windowSpecs: []TenantWindowSpec{
			{TenantID: "tenant-wired", Window: WindowFiveHour,
				Spec: &WindowSpec{LimitCredits: 1000, OveragePolicy: WindowPolicyBlock}},
			// limit<=0 = 不限 ⇒ 采集器应跳过（reader 不得查询它）。
			{TenantID: "tenant-unlimited", Window: WindowWeekly,
				Spec: &WindowSpec{LimitCredits: 0, OveragePolicy: WindowPolicyBill}},
		},
	}
	reader := &recordingWindowReader{}

	// ★ 第 6 参＝窗口配额**配置**查询器（★ 2026-12-05 L343 显式入参化 ★）
	// ★ 而 mockConfigLoader 本身就实现了 WindowQuotaConfigLister ★
	collectMetrics(lister, nil, nil, reader, lister)

	if len(reader.queries) == 0 {
		t.Fatal("★ 窗口接线断：collectMetrics 列出了窗口规格但 windowReader 零查询 " +
			"⇒ billing_window_quota_* 指标恒 0（N1 假接线回归形态）")
	}
	if got, want := reader.queries[0], "tenant-wired:five_hour"; got != want {
		t.Fatalf("窗口查询目标错位: got %q want %q", got, want)
	}
	for _, q := range reader.queries {
		if q == "tenant-unlimited:weekly" {
			t.Fatalf("不限额窗口(limit_credits<=0)不应被采集, 实际查询了 %q", q)
		}
	}
}

// TestCollectMetricsWindowQuotaNilReader 验证 nil reader 不 panic（守卫形态）。
func TestCollectMetricsWindowQuotaNilReader(t *testing.T) {
	lister := &mockConfigLoader{
		windowSpecs: []TenantWindowSpec{
			{TenantID: "tenant-x", Window: WindowMonthly,
				Spec: &WindowSpec{LimitCredits: 500, OveragePolicy: WindowPolicyWarn}},
		},
	}
	collectMetrics(lister, nil, nil, nil, lister) // 应该不 panic
}
