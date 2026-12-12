package quota

import (
	"context"
	"fmt"
	"sort"
)

// DefaultQuotaAwareRouter is the default implementation of QuotaAwareRouter.
//
// It scores supplier candidates based on their quota availability, prioritizing:
//  1. Tokenplan suppliers with remaining quota (score 0.9-1.0)
//  2. Tokenplan suppliers over quota (score ~0.5)
//  3. PAYG suppliers or unknown suppliers (score ~0.2)
type DefaultQuotaAwareRouter struct {
	aggregator SupplierQuotaAggregator
}

// NewDefaultQuotaAwareRouter creates a new DefaultQuotaAwareRouter.
func NewDefaultQuotaAwareRouter(aggregator SupplierQuotaAggregator) *DefaultQuotaAwareRouter {
	return &DefaultQuotaAwareRouter{
		aggregator: aggregator,
	}
}

// ScoreSuppliers scores the given supplier candidates based on quota availability.
//
// Returns suppliers sorted by score descending (highest priority first).
// If a candidate has no quota information, it is treated as PAYG (low priority).
func (r *DefaultQuotaAwareRouter) ScoreSuppliers(
	ctx context.Context,
	tenantID string,
	candidates []string,
) ([]ScoredSupplier, error) {
	// Handle empty candidates
	if len(candidates) == 0 {
		return []ScoredSupplier{}, nil
	}

	// Get quota statuses from aggregator
	statuses, err := r.aggregator.GetQuotaStatuses(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("get quota statuses for tenant %s: %w", tenantID, err)
	}

	// Build supplierID -> status map for fast lookup
	statusMap := make(map[string]*SupplierQuotaStatus)
	for i := range statuses {
		statusMap[statuses[i].SupplierID] = &statuses[i]
	}

	// Score each candidate
	scored := make([]ScoredSupplier, 0, len(candidates))
	for _, candidateID := range candidates {
		status, hasQuota := statusMap[candidateID]
		score, reason := calculateScore(candidateID, hasQuota, status)

		scoredSupplier := ScoredSupplier{
			SupplierID:  candidateID,
			Score:       score,
			QuotaStatus: status, // nil if no quota info
			Reason:      reason,
		}
		scored = append(scored, scoredSupplier)
	}

	// Sort by score descending (highest priority first)
	sort.Slice(scored, func(i, j int) bool {
		return scored[i].Score > scored[j].Score
	})

	return scored, nil
}

// calculateScore computes the routing priority score for a supplier.
//
// Scoring rules:
//   - Tokenplan with remaining quota: 0.9-1.0 (based on remaining ratio)
//   - Tokenplan over quota: 0.5 (fixed)
//   - PAYG: 0.2 (fixed)
//   - No quota info: 0.2 (treated as PAYG)
func calculateScore(supplierID string, hasQuota bool, status *SupplierQuotaStatus) (float64, string) {
	// No quota information: treat as PAYG (low priority)
	if !hasQuota || status == nil {
		return 0.2, "no quota info, treated as PAYG"
	}

	// PAYG mode: low priority
	if status.BillingMode == BillingModePAYG {
		return 0.2, "PAYG mode"
	}

	// Tokenplan mode
	if !status.IsOverQuota {
		// Has remaining quota: high priority, score based on remaining ratio
		if status.MonthlyQuota > 0 {
			ratio := float64(status.RemainingQuota) / float64(status.MonthlyQuota)
			score := 0.9 + ratio*0.1 // Maps [0%, 100%] -> [0.9, 1.0]
			return score, fmt.Sprintf("tokenplan with %.0f%% quota remaining", ratio*100)
		}
		// Edge case: monthly_quota = 0 for tokenplan (should not happen)
		return 0.9, "tokenplan with quota (quota=0)"
	}

	// Tokenplan over quota: medium priority
	overage := status.UsedQuota - status.MonthlyQuota
	// ★ 2026-12-13 12h 审计轮（F8 · P2）★★：MonthlyQuota 为 0 时，
	// `float64(overage) * 100.0 / float64(status.MonthlyQuota)` 是 0/0
	// ⇒ 实测吐 `tokenplan over quota by NaN%`（★ NaN 进了面向人的文案 ★）。
	// ⇒ 该状态**可达**：migrations/V023__supplier_billing_aggregates.sql 里
	// monthly_quota DEFAULT 0 且 billing_mode 允许 tokenplan。
	// ⇒ 处置：除零前判 MonthlyQuota > 0 ⇒ 不再出现 NaN 文案。
	if status.MonthlyQuota > 0 {
		overagePercent := float64(overage) * 100.0 / float64(status.MonthlyQuota)
		return 0.5, fmt.Sprintf("tokenplan over quota by %.0f%%", overagePercent)
	}
	return 0.5, "tokenplan over quota (monthly_quota=0 ⇒ 超额比例不可计算)"
}
