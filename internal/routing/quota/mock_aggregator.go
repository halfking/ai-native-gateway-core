// Package quota provides mock implementations for testing.
package quota

import (
	"context"
	"time"
)

// MockSupplierQuotaAggregator is a mock implementation of SupplierQuotaAggregator
// for unit testing. It returns fixed test data representing the three priority tiers:
//   1. Tokenplan with remaining quota (openai)
//   2. Tokenplan over quota (anthropic)
//   3. PAYG (deepseek)
type MockSupplierQuotaAggregator struct {
	// Statuses to return (can be customized per test)
	Statuses []SupplierQuotaStatus
	// Error to return (nil for success)
	Err error
}

// NewMockSupplierQuotaAggregator creates a new mock with default test data.
//
// Default data simulates a tenant with three suppliers:
//   - openai: tokenplan with 50% quota remaining
//   - anthropic: tokenplan over quota (120% used)
//   - deepseek: PAYG (no quota limits)
func NewMockSupplierQuotaAggregator() *MockSupplierQuotaAggregator {
	now := time.Now()
	return &MockSupplierQuotaAggregator{
		Statuses: []SupplierQuotaStatus{
			{
				SupplierID:     "openai",
				TenantID:       "test-tenant-001",
				BillingMode:    BillingModeTokenPlan,
				MonthlyQuota:   1000000, // 1M tokens
				UsedQuota:      500000,  // 500K used (50%)
				RemainingQuota: 500000,  // 500K remaining
				OverageRate:    1.5,     // 150% rate for overage
				IsOverQuota:    false,
				LastUpdated:    now,
			},
			{
				SupplierID:     "anthropic",
				TenantID:       "test-tenant-001",
				BillingMode:    BillingModeTokenPlan,
				MonthlyQuota:   500000,  // 500K tokens
				UsedQuota:      600000,  // 600K used (120%)
				RemainingQuota: 0,       // Over quota
				OverageRate:    2.0,     // 200% rate for overage
				IsOverQuota:    true,
				LastUpdated:    now,
			},
			{
				SupplierID:     "deepseek",
				TenantID:       "test-tenant-001",
				BillingMode:    BillingModePAYG,
				MonthlyQuota:   0, // No quota for PAYG
				UsedQuota:      0,
				RemainingQuota: 0,
				OverageRate:    0,
				IsOverQuota:    false,
				LastUpdated:    now,
			},
		},
		Err: nil,
	}
}

// GetQuotaStatuses returns the mock quota statuses.
//
// If Err is set, it returns the error. Otherwise, it returns the Statuses slice.
// This allows tests to simulate both success and error scenarios.
func (m *MockSupplierQuotaAggregator) GetQuotaStatuses(ctx context.Context, tenantID string) ([]SupplierQuotaStatus, error) {
	if m.Err != nil {
		return nil, m.Err
	}
	return m.Statuses, nil
}
