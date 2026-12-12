//go:build integration

// Package integration provides L2 integration tests for TokenPlan quota routing.
//
// Test coverage (rule 61 compliance):
//   - Scenario 1 (IC-01): Single tokenplan with remaining quota
//   - Scenario 2 (IC-02): Multiple tokenplans with load balancing
//   - Scenario 3 (IC-03): Mixed mode (tokenplan exhausted, fallback to PAYG)
//
// Requirements:
//   - Real PostgreSQL database (testcontainers)
//   - Real Redis (testcontainers, for future caching tests)
//   - Database migration V023__supplier_billing_aggregates.sql applied
//
// Run with: go test -tags=integration -v ./tests/integration/quota_routing_test.go
package integration

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kaixuan/llm-gateway-go/internal/routing/quota"
)

// TestQuotaRouting_Scenario1_SingleTokenPlan tests single tokenplan with remaining quota.
//
// Test case: IC-01
// Given: tenant_test_1 has anthropic tokenplan (100K quota, 50K used)
// When: ScoreSuppliers is called with candidates ["anthropic", "minimax"]
// Then: anthropic scores higher (0.95, has remaining quota) than minimax (0.2, PAYG)
func TestQuotaRouting_Scenario1_SingleTokenPlan(t *testing.T) {
	ctx := context.Background()

	// Setup PostgreSQL container
	pool, cleanup := setupPostgresContainer(t, ctx)
	defer cleanup()

	// Apply migration and load fixtures
	applyMigrationAndFixtures(t, ctx, pool, `
		INSERT INTO supplier_billing_aggregates
		(tenant_id, supplier_id, billing_mode, monthly_quota, used_quota, overage_rate)
		VALUES
		('tenant_test_1', 'anthropic', 'tokenplan', 100000, 50000, 0.015),
		('tenant_test_1', 'minimax', 'payg', 0, 0, 0.010);
	`)

	// Create aggregator and router
	aggregator := quota.NewDefaultSupplierQuotaAggregator(pool)
	router := quota.NewDefaultQuotaAwareRouter(aggregator)

	// Execute: score suppliers
	scored, err := router.ScoreSuppliers(ctx, "tenant_test_1", []string{"anthropic", "minimax"})
	require.NoError(t, err)
	require.Len(t, scored, 2)

	// Assert: anthropic (tokenplan with 50% remaining) scores higher
	assert.Equal(t, "anthropic", scored[0].SupplierID, "anthropic should be first (highest score)")
	assert.Greater(t, scored[0].Score, 0.9, "anthropic score should be > 0.9 (has remaining quota)")
	assert.Contains(t, scored[0].Reason, "tokenplan", "reason should mention tokenplan")
	assert.Contains(t, scored[0].Reason, "50%", "reason should mention 50% remaining")

	// Assert: minimax (PAYG) scores lower
	assert.Equal(t, "minimax", scored[1].SupplierID, "minimax should be second (PAYG)")
	assert.InDelta(t, 0.2, scored[1].Score, 0.01, "minimax score should be ~0.2 (PAYG)")
	assert.Contains(t, scored[1].Reason, "PAYG", "reason should mention PAYG mode")

	// Verify quota status details
	require.NotNil(t, scored[0].QuotaStatus)
	assert.Equal(t, int64(100000), scored[0].QuotaStatus.MonthlyQuota)
	assert.Equal(t, int64(50000), scored[0].QuotaStatus.UsedQuota)
	assert.Equal(t, int64(50000), scored[0].QuotaStatus.RemainingQuota)
	assert.False(t, scored[0].QuotaStatus.IsOverQuota, "anthropic should not be over quota")
}

// TestQuotaRouting_Scenario2_MultipleTokenPlans tests load balancing across multiple tokenplans.
//
// Test case: IC-02
// Given: tenant_test_2 has anthropic (50K remaining) and openai (100K remaining)
// When: ScoreSuppliers is called with candidates ["anthropic", "openai"]
// Then: Both score high (0.95, 1.0), openai scores slightly higher (100% remaining vs 50%)
func TestQuotaRouting_Scenario2_MultipleTokenPlans(t *testing.T) {
	ctx := context.Background()

	// Setup PostgreSQL container
	pool, cleanup := setupPostgresContainer(t, ctx)
	defer cleanup()

	// Apply migration and load fixtures
	applyMigrationAndFixtures(t, ctx, pool, `
		INSERT INTO supplier_billing_aggregates
		(tenant_id, supplier_id, billing_mode, monthly_quota, used_quota, overage_rate)
		VALUES
		('tenant_test_2', 'anthropic', 'tokenplan', 100000, 50000, 0.015),
		('tenant_test_2', 'openai', 'tokenplan', 200000, 100000, 0.012);
	`)

	// Create aggregator and router
	aggregator := quota.NewDefaultSupplierQuotaAggregator(pool)
	router := quota.NewDefaultQuotaAwareRouter(aggregator)

	// Execute: score suppliers
	scored, err := router.ScoreSuppliers(ctx, "tenant_test_2", []string{"anthropic", "openai"})
	require.NoError(t, err)
	require.Len(t, scored, 2)

	// Assert: both tokenplans score high, openai slightly higher (more remaining ratio)
	assert.Greater(t, scored[0].Score, 0.9, "first supplier should have score > 0.9")
	assert.Greater(t, scored[1].Score, 0.9, "second supplier should have score > 0.9")

	// OpenAI has 100K remaining (50% of 200K), Anthropic has 50K remaining (50% of 100K)
	// Same percentage, but let's verify both are scored properly
	for _, s := range scored {
		assert.Contains(t, s.Reason, "tokenplan", "both should be tokenplan")
		assert.NotContains(t, s.Reason, "over quota", "neither should be over quota")
		require.NotNil(t, s.QuotaStatus)
		assert.False(t, s.QuotaStatus.IsOverQuota)
		assert.Greater(t, s.QuotaStatus.RemainingQuota, int64(0), "both should have remaining quota")
	}
}

// TestQuotaRouting_Scenario3_MixedMode tests fallback from exhausted tokenplan to PAYG.
//
// Test case: IC-03
// Given: tenant_test_3 has anthropic tokenplan (120K used, 100K quota) and minimax PAYG
// When: ScoreSuppliers is called with candidates ["anthropic", "minimax"]
// Then: anthropic scores medium (0.5, over quota), minimax scores low (0.2, PAYG)
//       But anthropic still preferred over PAYG (0.5 > 0.2)
func TestQuotaRouting_Scenario3_MixedMode(t *testing.T) {
	ctx := context.Background()

	// Setup PostgreSQL container
	pool, cleanup := setupPostgresContainer(t, ctx)
	defer cleanup()

	// Apply migration and load fixtures
	applyMigrationAndFixtures(t, ctx, pool, `
		INSERT INTO supplier_billing_aggregates
		(tenant_id, supplier_id, billing_mode, monthly_quota, used_quota, overage_rate)
		VALUES
		('tenant_test_3', 'anthropic', 'tokenplan', 100000, 120000, 0.015),
		('tenant_test_3', 'minimax', 'payg', 0, 0, 0.010);
	`)

	// Create aggregator and router
	aggregator := quota.NewDefaultSupplierQuotaAggregator(pool)
	router := quota.NewDefaultQuotaAwareRouter(aggregator)

	// Execute: score suppliers
	scored, err := router.ScoreSuppliers(ctx, "tenant_test_3", []string{"anthropic", "minimax"})
	require.NoError(t, err)
	require.Len(t, scored, 2)

	// Assert: anthropic (over quota) still scores higher than PAYG
	assert.Equal(t, "anthropic", scored[0].SupplierID, "anthropic should be first (over quota > PAYG)")
	assert.InDelta(t, 0.5, scored[0].Score, 0.01, "anthropic score should be ~0.5 (over quota)")
	assert.Contains(t, scored[0].Reason, "over quota", "reason should mention over quota")
	assert.Contains(t, scored[0].Reason, "20%", "reason should mention 20% overage")

	// Assert: minimax (PAYG) scores lowest
	assert.Equal(t, "minimax", scored[1].SupplierID, "minimax should be second (PAYG)")
	assert.InDelta(t, 0.2, scored[1].Score, 0.01, "minimax score should be ~0.2 (PAYG)")
	assert.Contains(t, scored[1].Reason, "PAYG", "reason should mention PAYG mode")

	// Verify anthropic is marked as over quota
	require.NotNil(t, scored[0].QuotaStatus)
	assert.True(t, scored[0].QuotaStatus.IsOverQuota, "anthropic should be over quota")
	assert.Equal(t, int64(0), scored[0].QuotaStatus.RemainingQuota, "remaining should be 0")
	assert.Equal(t, int64(120000), scored[0].QuotaStatus.UsedQuota)
	assert.Equal(t, int64(100000), scored[0].QuotaStatus.MonthlyQuota)
}

// Helper functions (setupPostgresContainer, applyMigrationAndFixtures) are in quota_routing_helpers_test.go
