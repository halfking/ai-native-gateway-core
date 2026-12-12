//go:build integration

// Package integration provides test helpers for quota routing integration tests.
package integration

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// setupPostgresContainer starts a PostgreSQL testcontainer and returns a connection pool.
//
// The container is configured with:
//   - PostgreSQL 17-alpine image
//   - Database: llm_gateway_test
//   - User/Password: testuser/testpass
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
			"POSTGRES_USER":     "testuser",
			"POSTGRES_PASSWORD": "testpass",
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
	connStr := "postgres://testuser:testpass@" + host + ":" + port.Port() + "/llm_gateway_test?sslmode=disable"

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
