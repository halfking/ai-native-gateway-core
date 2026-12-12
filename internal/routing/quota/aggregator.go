package quota

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// DefaultSupplierQuotaAggregator is the default implementation of SupplierQuotaAggregator.
//
// It queries the supplier_billing_aggregates table to retrieve quota information
// for all suppliers associated with a given tenant.
//
// Implementation notes:
//   - No caching at this level (caching is handled by QuotaCache in T4)
//   - RemainingQuota is calculated as MAX(0, monthly_quota - used_quota)
//   - IsOverQuota is true when billing_mode='tokenplan' AND used_quota >= monthly_quota
//   - PAYG suppliers have MonthlyQuota=0, UsedQuota=0, IsOverQuota=false
type DefaultSupplierQuotaAggregator struct {
	pool pgxQuerier
}

// pgxQuerier is a minimal interface for pgx queries (supports both *pgxpool.Pool and pgxmock).
type pgxQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// NewDefaultSupplierQuotaAggregator creates a new DefaultSupplierQuotaAggregator.
func NewDefaultSupplierQuotaAggregator(pool pgxQuerier) *DefaultSupplierQuotaAggregator {
	return &DefaultSupplierQuotaAggregator{pool: pool}
}

// GetQuotaStatuses retrieves quota statuses for all suppliers for the given tenant.
//
// Returns an empty slice (not nil) if the tenant has no suppliers.
// Returns an error if the database query fails or if any row cannot be scanned.
func (a *DefaultSupplierQuotaAggregator) GetQuotaStatuses(ctx context.Context, tenantID string) ([]SupplierQuotaStatus, error) {
	const query = `
		SELECT
			tenant_id,
			supplier_id,
			billing_mode,
			monthly_quota,
			used_quota,
			overage_rate,
			last_updated
		FROM supplier_billing_aggregates
		WHERE tenant_id = $1
		ORDER BY supplier_id ASC
	`

	rows, err := a.pool.Query(ctx, query, tenantID)
	if err != nil {
		return nil, fmt.Errorf("query quota statuses for tenant %s: %w", tenantID, err)
	}
	defer rows.Close()

	var statuses []SupplierQuotaStatus

	for rows.Next() {
		var (
			tenantIDCol    string
			supplierID     string
			billingMode    string
			monthlyQuota   int64
			usedQuota      int64
			overageRate    float64
			lastUpdated    time.Time
		)

		err := rows.Scan(
			&tenantIDCol,
			&supplierID,
			&billingMode,
			&monthlyQuota,
			&usedQuota,
			&overageRate,
			&lastUpdated,
		)
		if err != nil {
			return nil, fmt.Errorf("scan quota row for tenant %s: %w", tenantID, err)
		}

		// Calculate remaining quota (never negative)
		remainingQuota := monthlyQuota - usedQuota
		if remainingQuota < 0 {
			remainingQuota = 0
		}

		// Determine if over quota (only applies to tokenplan)
		isOverQuota := false
		if billingMode == BillingModeTokenPlan && usedQuota >= monthlyQuota {
			isOverQuota = true
		}

		status := SupplierQuotaStatus{
			SupplierID:     supplierID,
			TenantID:       tenantIDCol,
			BillingMode:    billingMode,
			MonthlyQuota:   monthlyQuota,
			UsedQuota:      usedQuota,
			RemainingQuota: remainingQuota,
			OverageRate:    overageRate,
			IsOverQuota:    isOverQuota,
			LastUpdated:    lastUpdated,
		}

		statuses = append(statuses, status)
	}

	// Check for errors during row iteration
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate quota rows for tenant %s: %w", tenantID, err)
	}

	// Return empty slice (not nil) if no results
	if statuses == nil {
		statuses = []SupplierQuotaStatus{}
	}

	return statuses, nil
}
