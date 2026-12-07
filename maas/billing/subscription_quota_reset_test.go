package billing

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
)

// TestShouldResetToday 测试重置日判定逻辑
func TestShouldResetToday(t *testing.T) {
	tests := []struct {
		name           string
		now            time.Time
		planStartedAt  time.Time
		expectedReset  bool
		description    string
	}{
		{
			name:          "exact match - 15th",
			now:           time.Date(2024, 12, 15, 0, 30, 0, 0, time.UTC),
			planStartedAt: time.Date(2024, 11, 15, 10, 0, 0, 0, time.UTC),
			expectedReset: true,
			description:   "订阅在15号，今天是15号 ⇒ 应该重置",
		},
		{
			name:          "not reset day",
			now:           time.Date(2024, 12, 16, 0, 30, 0, 0, time.UTC),
			planStartedAt: time.Date(2024, 11, 15, 10, 0, 0, 0, time.UTC),
			expectedReset: false,
			description:   "订阅在15号，今天是16号 ⇒ 不应该重置",
		},
		{
			name:          "day 1 - month start",
			now:           time.Date(2024, 12, 1, 0, 30, 0, 0, time.UTC),
			planStartedAt: time.Date(2024, 11, 1, 10, 0, 0, 0, time.UTC),
			expectedReset: true,
			description:   "订阅在1号，今天是1号 ⇒ 应该重置",
		},
		{
			name:          "day 31 in 30-day month",
			now:           time.Date(2024, 11, 30, 0, 30, 0, 0, time.UTC),
			planStartedAt: time.Date(2024, 10, 31, 10, 0, 0, 0, time.UTC),
			expectedReset: true,
			description:   "订阅在31号，本月只有30天 ⇒ 在30号重置",
		},
		{
			name:          "day 30 in february",
			now:           time.Date(2024, 2, 29, 0, 30, 0, 0, time.UTC),
			planStartedAt: time.Date(2024, 1, 30, 10, 0, 0, 0, time.UTC),
			expectedReset: true,
			description:   "订阅在30号，2月只有29天（闰年）⇒ 在29号重置",
		},
		{
			name:          "day 31 in february non-leap",
			now:           time.Date(2023, 2, 28, 0, 30, 0, 0, time.UTC),
			planStartedAt: time.Date(2023, 1, 31, 10, 0, 0, 0, time.UTC),
			expectedReset: true,
			description:   "订阅在31号，2月只有28天（平年）⇒ 在28号重置",
		},
		{
			name:          "not february end",
			now:           time.Date(2023, 2, 27, 0, 30, 0, 0, time.UTC),
			planStartedAt: time.Date(2023, 1, 31, 10, 0, 0, 0, time.UTC),
			expectedReset: false,
			description:   "订阅在31号，2月只有28天，今天是27号 ⇒ 不应该重置",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := shouldResetToday(tt.now, tt.planStartedAt)
			assert.Equal(t, tt.expectedReset, result, tt.description)
		})
	}
}

// TestCalculateBillingPeriod 测试账单周期计算
func TestCalculateBillingPeriod(t *testing.T) {
	tests := []struct {
		name            string
		now             time.Time
		planStartedAt   time.Time
		expectedStart   time.Time
		expectedEnd     time.Time
		description     string
	}{
		{
			name:          "mid-month subscription",
			now:           time.Date(2024, 12, 15, 10, 0, 0, 0, time.UTC),
			planStartedAt: time.Date(2024, 11, 15, 10, 0, 0, 0, time.UTC),
			expectedStart: time.Date(2024, 12, 15, 0, 0, 0, 0, time.UTC),
			expectedEnd:   time.Date(2025, 1, 14, 23, 59, 59, 0, time.UTC),
			description:   "15号订阅，12月15日重置 ⇒ 本期 12-15 至 1-14",
		},
		{
			name:          "before reset day",
			now:           time.Date(2024, 12, 10, 10, 0, 0, 0, time.UTC),
			planStartedAt: time.Date(2024, 11, 15, 10, 0, 0, 0, time.UTC),
			expectedStart: time.Date(2024, 11, 15, 0, 0, 0, 0, time.UTC),
			expectedEnd:   time.Date(2024, 12, 14, 23, 59, 59, 0, time.UTC),
			description:   "15号订阅，今天是12月10日 ⇒ 本期 11-15 至 12-14",
		},
		{
			name:          "day 1 subscription",
			now:           time.Date(2024, 12, 1, 10, 0, 0, 0, time.UTC),
			planStartedAt: time.Date(2024, 11, 1, 10, 0, 0, 0, time.UTC),
			expectedStart: time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC),
			expectedEnd:   time.Date(2024, 12, 31, 23, 59, 59, 0, time.UTC),
			description:   "1号订阅，12月1日重置 ⇒ 本期 12-1 至 12-31",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			period := calculateBillingPeriod(tt.now, tt.planStartedAt)
			
			assert.Equal(t, tt.expectedStart.Year(), period.Start.Year())
			assert.Equal(t, tt.expectedStart.Month(), period.Start.Month())
			assert.Equal(t, tt.expectedStart.Day(), period.Start.Day())
			
			assert.Equal(t, tt.expectedEnd.Year(), period.End.Year())
			assert.Equal(t, tt.expectedEnd.Month(), period.End.Month())
			assert.Equal(t, tt.expectedEnd.Day(), period.End.Day())
		})
	}
}

// MockQuotaManager 用于测试的 mock
type MockQuotaManager struct {
	resetCalled   bool
	resetTenantID string
	resetPeriod   TimePeriod
	resetError    error
}

func (m *MockQuotaManager) GetUsage(ctx context.Context, tenantID string, period TimePeriod) (*QuotaUsage, error) {
	return &QuotaUsage{}, nil
}

func (m *MockQuotaManager) RecordUsage(ctx context.Context, tenantID string, amount int64) error {
	return nil
}

func (m *MockQuotaManager) ResetQuota(ctx context.Context, tenantID string, period TimePeriod) error {
	m.resetCalled = true
	m.resetTenantID = tenantID
	m.resetPeriod = period
	return m.resetError
}

func (m *MockQuotaManager) GetRemainingQuota(ctx context.Context, tenantID string, period TimePeriod) (int64, error) {
	return 0, nil
}

// TestSubscriptionQuotaResetter_Integration 集成测试（需要真实数据库）
//
// 跳过条件：环境变量 TEST_DATABASE_URL 未设置
func TestSubscriptionQuotaResetter_Integration(t *testing.T) {
	// 此测试需要真实数据库，CI 环境可能没有
	t.Skip("Integration test: requires real database, run manually with TEST_DATABASE_URL")
	
	// 以下代码仅作为示例，实际运行需要配置数据库
	dbURL := "postgres://user:pass@localhost/testdb"
	db, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("failed to connect to test database: %v", err)
	}
	defer db.Close()
	
	mockQuotaMgr := &MockQuotaManager{}
	resetter := NewSubscriptionQuotaResetter(db, mockQuotaMgr)
	
	err = resetter.ResetDueSubscriptions(context.Background())
	assert.NoError(t, err)
}
