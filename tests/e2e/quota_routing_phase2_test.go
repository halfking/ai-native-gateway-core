//go:build e2e

// Package e2e provides L3 E2E tests for TokenPlan quota routing Phase 2.
//
// Test coverage (REQ-10):
//   - Scenario 1 (E2E-01): Single tokenplan supplier with remaining quota
//   - Scenario 2 (E2E-02): Tokenplan quota exhausted, fallback to PAYG
//   - Scenario 3 (E2E-03): Multiple tokenplans, prioritize by remaining quota
//
// Requirements:
//   - Real PostgreSQL database (testcontainers)
//   - Feature flag QUOTA_AWARE_ROUTING_ENABLED=true
//   - Database migration V023__supplier_billing_aggregates.sql applied
//
// Run with: go test -tags=e2e -v ./tests/e2e/quota_routing_phase2_test.go
package e2e

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/internal/routing"
	"github.com/kaixuan/llm-gateway-go/internal/routing/quota"
)

// TestE2E_Scenario1_SingleTokenPlanWithQuota tests the simplest case:
// tenant has ONE tokenplan supplier with remaining quota.
//
// Test case: E2E-01 (REQ-10 场景1)
// Given:
//   - tenant_e2e_1 has anthropic tokenplan (100K quota, 30K used, 70K remaining)
//   - tenant_e2e_1 has minimax PAYG (no quota)
//   - QUOTA_AWARE_ROUTING_ENABLED=true
//
// When:
//   - ReorderByQuotaAwareness is called with candidates [minimax, anthropic]
//     (original order: minimax first due to higher base score)
//
// Then:
//   - Reordered candidates: [anthropic, minimax]
//   - anthropic ranked first (tokenplan with 70% remaining quota)
//   - minimax ranked second (PAYG, lowest priority)
//
// Acceptance criteria:
//   - ✅ Actual reordered supplier IDs match expected order
//   - ✅ Log/trace shows quota score applied (anthropic score > 0.9, minimax score ~0.2)
func TestE2E_Scenario1_SingleTokenPlanWithQuota(t *testing.T) {
	ctx := context.Background()

	// Setup: Enable feature flag
	originalFlag := os.Getenv("QUOTA_AWARE_ROUTING_ENABLED")
	os.Setenv("QUOTA_AWARE_ROUTING_ENABLED", "true")
	defer os.Setenv("QUOTA_AWARE_ROUTING_ENABLED", originalFlag)

	// Setup: PostgreSQL container with test data
	pool, cleanup := setupPostgresContainer(t, ctx)
	defer cleanup()

	applyMigrationAndFixtures(t, ctx, pool, `
		INSERT INTO supplier_billing_aggregates
		(tenant_id, supplier_id, billing_mode, monthly_quota, used_quota, overage_rate)
		VALUES
		('tenant_e2e_1', 'anthropic', 'tokenplan', 100000, 30000, 0.015),
		('tenant_e2e_1', 'minimax', 'payg', 0, 0, 0.010);
	`)

	// Setup: Create quota router
	aggregator := quota.NewDefaultSupplierQuotaAggregator(pool)
	quotaRouter := quota.NewDefaultQuotaAwareRouter(aggregator)

	// Setup: Create integration with mock credentialToSupplier mapper
	credentialToSupplierMap := map[int64]string{
		101: "minimax",    // credential_id=101 -> minimax
		102: "anthropic",  // credential_id=102 -> anthropic
	}
	integration := routing.NewSupplierQuotaIntegration(
		quotaRouter,
		func(credID int64) string { return credentialToSupplierMap[credID] },
	)

	// Setup: Mock candidates (minimax first in original order, higher base score)
	originalCandidates := []autoroute.ScoredCandidate{
		{
			Candidate: autoroute.Candidate{CredentialID: 101}, // minimax
			Breakdown: autoroute.ScoringBreakdown{Composite: 85.0},
		},
		{
			Candidate: autoroute.Candidate{CredentialID: 102}, // anthropic
			Breakdown: autoroute.ScoringBreakdown{Composite: 80.0},
		},
	}

	// Execute: Reorder by quota awareness
	reordered, err := integration.ReorderByQuotaAwareness(ctx, originalCandidates, "tenant_e2e_1")
	require.NoError(t, err, "ReorderByQuotaAwareness should not return error")
	require.Len(t, reordered, 2, "should have 2 candidates after reordering")

	// Assert: anthropic (tokenplan with quota) should be first
	assert.Equal(t, int64(102), reordered[0].Candidate.CredentialID,
		"anthropic (credential_id=102) should be ranked first")
	assert.Equal(t, int64(101), reordered[1].Candidate.CredentialID,
		"minimax (credential_id=101) should be ranked second")

	// Verify: Score the suppliers directly to check quota scores
	scoredSuppliers, err := quotaRouter.ScoreSuppliers(ctx, "tenant_e2e_1", []string{"anthropic", "minimax"})
	require.NoError(t, err)
	require.Len(t, scoredSuppliers, 2)

	// Find anthropic and minimax in scored results
	var anthropicScore, minimaxScore float64
	for _, s := range scoredSuppliers {
		if s.SupplierID == "anthropic" {
			anthropicScore = s.Score
			t.Logf("✓ anthropic quota score: %.2f (reason: %s)", s.Score, s.Reason)
		} else if s.SupplierID == "minimax" {
			minimaxScore = s.Score
			t.Logf("✓ minimax quota score: %.2f (reason: %s)", s.Score, s.Reason)
		}
	}

	// Assert: anthropic should have high score (tokenplan with 70% remaining)
	assert.Greater(t, anthropicScore, 0.9,
		"anthropic should have quota score > 0.9 (tokenplan with 70%% remaining)")

	// Assert: minimax should have low score (PAYG)
	assert.InDelta(t, 0.2, minimaxScore, 0.05,
		"minimax should have quota score ~0.2 (PAYG mode)")

	t.Log("✅ E2E Scenario 1 passed: Single tokenplan with quota prioritized over PAYG")
}

// TestE2E_Scenario2_TokenPlanExhausted tests quota exhaustion with overage:
// tenant's tokenplan quota is exhausted, but overage is allowed and cheaper than PAYG.
//
// Test case: E2E-02 (REQ-10 场景2)
// Given:
//   - tenant_e2e_2 has anthropic tokenplan (100K quota, 100K used, over quota allowed)
//   - tenant_e2e_2 has openai PAYG (no quota limits)
//   - QUOTA_AWARE_ROUTING_ENABLED=true
//
// When:
//   - ReorderByQuotaAwareness is called with candidates [openai, anthropic]
//     (original order: openai first due to higher base score)
//
// Then:
//   - Reordered candidates: [anthropic, openai]
//   - anthropic ranked first (over-quota tokenplan, still cheaper than PAYG due to overage rate)
//   - openai ranked second (PAYG, full rate)
//
// Rationale:
//   - Tokenplan overage (score 0.5) > PAYG (score 0.2)
//   - This is correct business logic: overage rates are typically 1.5x-2.0x base rate,
//     still cheaper than PAYG (which is often 3x-5x base rate)
//
// Acceptance criteria:
//   - ✅ Actual reordered supplier IDs match expected order
//   - ✅ Over-quota tokenplan scores higher than PAYG (0.5 > 0.2)
func TestE2E_Scenario2_TokenPlanExhausted(t *testing.T) {
	ctx := context.Background()

	// Setup: Enable feature flag
	originalFlag := os.Getenv("QUOTA_AWARE_ROUTING_ENABLED")
	os.Setenv("QUOTA_AWARE_ROUTING_ENABLED", "true")
	defer os.Setenv("QUOTA_AWARE_ROUTING_ENABLED", originalFlag)

	// Setup: PostgreSQL container with test data
	pool, cleanup := setupPostgresContainer(t, ctx)
	defer cleanup()

	applyMigrationAndFixtures(t, ctx, pool, `
		INSERT INTO supplier_billing_aggregates
		(tenant_id, supplier_id, billing_mode, monthly_quota, used_quota, overage_rate)
		VALUES
		('tenant_e2e_2', 'anthropic', 'tokenplan', 100000, 100000, 0.015),
		('tenant_e2e_2', 'openai', 'payg', 0, 0, 0.010);
	`)

	// Setup: Create quota router
	aggregator := quota.NewDefaultSupplierQuotaAggregator(pool)
	quotaRouter := quota.NewDefaultQuotaAwareRouter(aggregator)

	// Setup: Create integration with mock credentialToSupplier mapper
	credentialToSupplierMap := map[int64]string{
		201: "anthropic",  // credential_id=201 -> anthropic
		202: "openai",     // credential_id=202 -> openai
	}
	integration := routing.NewSupplierQuotaIntegration(
		quotaRouter,
		func(credID int64) string { return credentialToSupplierMap[credID] },
	)

	// Setup: Mock candidates (openai first in original order, higher base score)
	originalCandidates := []autoroute.ScoredCandidate{
		{
			Candidate: autoroute.Candidate{CredentialID: 202}, // openai (PAYG)
			Breakdown: autoroute.ScoringBreakdown{Composite: 85.0},
		},
		{
			Candidate: autoroute.Candidate{CredentialID: 201}, // anthropic (over quota)
			Breakdown: autoroute.ScoringBreakdown{Composite: 80.0},
		},
	}

	// Execute: Reorder by quota awareness
	reordered, err := integration.ReorderByQuotaAwareness(ctx, originalCandidates, "tenant_e2e_2")
	require.NoError(t, err, "ReorderByQuotaAwareness should not return error")
	require.Len(t, reordered, 2, "should have 2 candidates after reordering")

	// Assert: anthropic (over quota tokenplan) should be ranked higher than openai (PAYG)
	// Even though openai had higher base score (85 > 80), quota score reorders them
	assert.Equal(t, int64(201), reordered[0].Candidate.CredentialID,
		"anthropic (credential_id=201, over-quota tokenplan) should be ranked first")
	assert.Equal(t, int64(202), reordered[1].Candidate.CredentialID,
		"openai (credential_id=202, PAYG) should be ranked second")

	// Verify: Score the suppliers directly to check quota scores
	scoredSuppliers, err := quotaRouter.ScoreSuppliers(ctx, "tenant_e2e_2", []string{"anthropic", "openai"})
	require.NoError(t, err)
	require.Len(t, scoredSuppliers, 2)

	// Find anthropic and openai in scored results
	var anthropicScore, openaiScore float64
	for _, s := range scoredSuppliers {
		if s.SupplierID == "anthropic" {
			anthropicScore = s.Score
			t.Logf("✓ anthropic quota score: %.2f (reason: %s)", s.Score, s.Reason)
		} else if s.SupplierID == "openai" {
			openaiScore = s.Score
			t.Logf("✓ openai quota score: %.2f (reason: %s)", s.Score, s.Reason)
		}
	}

	// Assert: anthropic (over-quota) should have higher quota score than openai (PAYG)
	// Tokenplan overage (0.5) > PAYG (0.2) is the correct business logic
	assert.Greater(t, anthropicScore, openaiScore,
		"anthropic (over-quota tokenplan) should have higher quota score than openai (PAYG)")
	assert.InDelta(t, 0.5, anthropicScore, 0.05,
		"anthropic should have quota score ~0.5 (over-quota tokenplan)")
	assert.InDelta(t, 0.2, openaiScore, 0.05,
		"openai should have quota score ~0.2 (PAYG)")

	t.Log("✅ E2E Scenario 2 passed: Over-quota tokenplan still prioritized over PAYG (overage cheaper than PAYG)")
}

// TestE2E_Scenario3_MultipleTokenPlans tests prioritization among multiple tokenplans:
// tenant has multiple tokenplan suppliers with different remaining quotas.
//
// Test case: E2E-03 (REQ-10 场景3)
// Given:
//   - tenant_e2e_3 has anthropic tokenplan (100K quota, 90K used, 10% remaining)
//   - tenant_e2e_3 has openai tokenplan (200K quota, 100K used, 50% remaining)
//   - tenant_e2e_3 has minimax tokenplan (100K quota, 20K used, 80% remaining)
//   - QUOTA_AWARE_ROUTING_ENABLED=true
//
// When:
//   - ReorderByQuotaAwareness is called with candidates [anthropic, openai, minimax]
//     (all originally have similar base scores)
//
// Then:
//   - Reordered candidates: [minimax, openai, anthropic]
//   - minimax ranked first (80% remaining, score ~0.98)
//   - openai ranked second (50% remaining, score ~0.95)
//   - anthropic ranked third (10% remaining, score ~0.91)
//
// Rationale:
//   - Higher remaining quota ratio = higher score (0.9 + ratio * 0.1)
//   - This prioritizes suppliers with more quota headroom
//
// Acceptance criteria:
//   - ✅ Actual reordered supplier IDs match expected order
//   - ✅ Quota scores correctly reflect remaining quota ratios
func TestE2E_Scenario3_MultipleTokenPlans(t *testing.T) {
	ctx := context.Background()

	// Setup: Enable feature flag
	originalFlag := os.Getenv("QUOTA_AWARE_ROUTING_ENABLED")
	os.Setenv("QUOTA_AWARE_ROUTING_ENABLED", "true")
	defer os.Setenv("QUOTA_AWARE_ROUTING_ENABLED", originalFlag)

	// Setup: PostgreSQL container with test data
	pool, cleanup := setupPostgresContainer(t, ctx)
	defer cleanup()

	applyMigrationAndFixtures(t, ctx, pool, `
		INSERT INTO supplier_billing_aggregates
		(tenant_id, supplier_id, billing_mode, monthly_quota, used_quota, overage_rate)
		VALUES
		('tenant_e2e_3', 'anthropic', 'tokenplan', 100000, 90000, 0.015),
		('tenant_e2e_3', 'openai', 'tokenplan', 200000, 100000, 0.012),
		('tenant_e2e_3', 'minimax', 'tokenplan', 100000, 20000, 0.010);
	`)

	// Setup: Create quota router
	aggregator := quota.NewDefaultSupplierQuotaAggregator(pool)
	quotaRouter := quota.NewDefaultQuotaAwareRouter(aggregator)

	// Setup: Create integration with mock credentialToSupplier mapper
	credentialToSupplierMap := map[int64]string{
		301: "anthropic",  // credential_id=301 -> anthropic
		302: "openai",     // credential_id=302 -> openai
		303: "minimax",    // credential_id=303 -> minimax
	}
	integration := routing.NewSupplierQuotaIntegration(
		quotaRouter,
		func(credID int64) string { return credentialToSupplierMap[credID] },
	)

	// Setup: Mock candidates (original order by base score: anthropic > openai > minimax)
	originalCandidates := []autoroute.ScoredCandidate{
		{
			Candidate: autoroute.Candidate{CredentialID: 301}, // anthropic (10% remaining)
			Breakdown: autoroute.ScoringBreakdown{Composite: 85.0},
		},
		{
			Candidate: autoroute.Candidate{CredentialID: 302}, // openai (50% remaining)
			Breakdown: autoroute.ScoringBreakdown{Composite: 80.0},
		},
		{
			Candidate: autoroute.Candidate{CredentialID: 303}, // minimax (80% remaining)
			Breakdown: autoroute.ScoringBreakdown{Composite: 75.0},
		},
	}

	// Execute: Reorder by quota awareness
	reordered, err := integration.ReorderByQuotaAwareness(ctx, originalCandidates, "tenant_e2e_3")
	require.NoError(t, err, "ReorderByQuotaAwareness should not return error")
	require.Len(t, reordered, 3, "should have 3 candidates after reordering")

	// Assert: Reordered by remaining quota ratio (minimax > openai > anthropic)
	assert.Equal(t, int64(303), reordered[0].Candidate.CredentialID,
		"minimax (credential_id=303, 80%% remaining) should be ranked first")
	assert.Equal(t, int64(302), reordered[1].Candidate.CredentialID,
		"openai (credential_id=302, 50%% remaining) should be ranked second")
	assert.Equal(t, int64(301), reordered[2].Candidate.CredentialID,
		"anthropic (credential_id=301, 10%% remaining) should be ranked third")

	// Verify: Score the suppliers directly to check quota scores
	scoredSuppliers, err := quotaRouter.ScoreSuppliers(ctx, "tenant_e2e_3", []string{"anthropic", "openai", "minimax"})
	require.NoError(t, err)
	require.Len(t, scoredSuppliers, 3)

	// Find scores for each supplier
	scores := make(map[string]float64)
	for _, s := range scoredSuppliers {
		scores[s.SupplierID] = s.Score
		t.Logf("✓ %s quota score: %.2f (reason: %s)", s.SupplierID, s.Score, s.Reason)
	}

	// Assert: Score ordering matches quota remaining ratio
	assert.Greater(t, scores["minimax"], scores["openai"],
		"minimax (80%% remaining) should have higher score than openai (50%% remaining)")
	assert.Greater(t, scores["openai"], scores["anthropic"],
		"openai (50%% remaining) should have higher score than anthropic (10%% remaining)")

	// Assert: Scores are in expected ranges
	assert.InDelta(t, 0.98, scores["minimax"], 0.02, "minimax should score ~0.98 (80%% remaining)")
	assert.InDelta(t, 0.95, scores["openai"], 0.02, "openai should score ~0.95 (50%% remaining)")
	assert.InDelta(t, 0.91, scores["anthropic"], 0.02, "anthropic should score ~0.91 (10%% remaining)")

	t.Log("✅ E2E Scenario 3 passed: Multiple tokenplans prioritized by remaining quota ratio")
}

// --- Test Helpers ---

// setupPostgresContainer starts a PostgreSQL testcontainer and returns a connection pool.
//
// The container is configured with:
//   - PostgreSQL 17-alpine image
//   - Database: llm_gateway_test
//   - User/Password: test/testpass123
//   - Wait strategy: accepting connections on port 5432
//
// Returns:
//   - *pgxpool.Pool: connection pool to the test database
//   - cleanup func(): function to terminate the container
func setupPostgresContainer(t *testing.T, ctx context.Context) (*pgxpool.Pool, func()) {
	t.Helper()

	// Create PostgreSQL container
	req := testcontainers.ContainerRequest{
		Image:        "postgres:17-alpine",
		ExposedPorts: []string{"5432/tcp"},
		Env: map[string]string{
			"POSTGRES_DB":       "llm_gateway_test",
			"POSTGRES_USER":     "test",
			"POSTGRES_PASSWORD": "testpass123",
		},
		WaitingFor: wait.ForListeningPort("5432/tcp").WithStartupTimeout(60 * time.Second),
	}

	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	require.NoError(t, err, "failed to start PostgreSQL container")

	// Get connection details
	host, err := container.Host(ctx)
	require.NoError(t, err)

	port, err := container.MappedPort(ctx, "5432")
	require.NoError(t, err)

	// Build connection string
	connStr := "postgres://test:testpass123@" + host + ":" + port.Port() + "/llm_gateway_test?sslmode=disable"

	// Create connection pool
	pool, err := pgxpool.New(ctx, connStr)
	require.NoError(t, err, "failed to create connection pool")

	// Verify connection
	err = pool.Ping(ctx)
	require.NoError(t, err, "failed to ping database")

	// Return pool and cleanup function
	cleanup := func() {
		pool.Close()
		_ = container.Terminate(ctx)
	}

	return pool, cleanup
}

// applyMigrationAndFixtures applies the V023 migration and inserts test fixtures.
//
// Steps:
//  1. Create supplier_billing_aggregates table (from V023 migration)
//  2. Execute the provided fixture SQL
//
// Parameters:
//   - t: test instance
//   - ctx: context
//   - pool: PostgreSQL connection pool
//   - fixtureSql: SQL to insert test data
func applyMigrationAndFixtures(t *testing.T, ctx context.Context, pool *pgxpool.Pool, fixtureSQL string) {
	t.Helper()

	// Apply V023 migration (create table)
	migrationSQL := `
		CREATE TABLE IF NOT EXISTS supplier_billing_aggregates (
			tenant_id TEXT NOT NULL,
			supplier_id TEXT NOT NULL,
			billing_mode TEXT NOT NULL CHECK (billing_mode IN ('tokenplan', 'payg')),
			monthly_quota BIGINT NOT NULL DEFAULT 0 CHECK (monthly_quota >= 0),
			used_quota BIGINT NOT NULL DEFAULT 0 CHECK (used_quota >= 0),
			overage_rate NUMERIC(5,2) NOT NULL DEFAULT 0 CHECK (overage_rate >= 0),
			last_updated TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (tenant_id, supplier_id)
		);

		CREATE INDEX IF NOT EXISTS idx_supplier_billing_tenant
			ON supplier_billing_aggregates(tenant_id);
	`

	_, err := pool.Exec(ctx, migrationSQL)
	require.NoError(t, err, "failed to apply V023 migration")

	// Insert test fixtures
	_, err = pool.Exec(ctx, fixtureSQL)
	require.NoError(t, err, "failed to insert test fixtures")
}
