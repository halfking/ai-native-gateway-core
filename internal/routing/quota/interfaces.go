// Package quota provides interfaces and types for TokenPlan quota-aware routing.
//
// Phase 1-3 Goal: Prioritize paid tokenplan quotas in auto mode to reduce PAYG costs
// by 15-25% and improve quota utilization to 90%+.
//
// Priority Rules:
//  1. Tokenplan suppliers with remaining quota (highest priority)
//  2. Tokenplan suppliers over quota (medium priority, overage charges apply)
//  3. PAYG suppliers (lowest priority, full rate charges)
package quota

import (
	"context"
	"time"
)

// BillingMode defines the billing mode for a supplier.
const (
	BillingModeTokenPlan = "tokenplan" // Tokenplan mode: monthly quota with overage
	BillingModePAYG      = "payg"      // Pay-as-you-go mode: no quota limits
)

// SupplierQuotaStatus represents the quota status for a supplier for a given tenant.
//
// This structure is returned by SupplierQuotaAggregator and cached for 60 seconds
// to reduce database load.
//
// ★ 2026-12-13 12h 审计轮（F5 · P1）★★：本结构此前**没有 json tag**
// ⇒ 实测 `encoding/json` 吐的是 Go 字段名（`{"SupplierID":"openai","MonthlyQuota":100,…}`）
// ⇒ 而 handler 的对外契约（internal/admin/quota_handler.go 的文档契约）与前端
// 读的都是 **snake_case**（`supplier_id` / `monthly_quota` / …）
// ⇒ ★ 字段映射全错 ★
// ⇒ 处置：补 json tag，★ 逐字对齐 handler 文档契约 ★。
type SupplierQuotaStatus struct {
	SupplierID     string    `json:"supplier_id"`     // Supplier identifier (e.g., "openai", "anthropic")
	TenantID       string    `json:"tenant_id"`       // Tenant identifier
	BillingMode    string    `json:"billing_mode"`    // Billing mode: "tokenplan" or "payg"
	MonthlyQuota   int64     `json:"monthly_quota"`   // Monthly quota in tokens (0 for PAYG)
	UsedQuota      int64     `json:"used_quota"`      // Used quota in tokens (0 for PAYG)
	RemainingQuota int64     `json:"remaining_quota"` // Remaining quota (MonthlyQuota - UsedQuota, 0 for PAYG)
	OverageRate    float64   `json:"overage_rate"`    // Overage rate multiplier (e.g., 1.5 means 150% of base rate)
	IsOverQuota    bool      `json:"is_over_quota"`   // True if UsedQuota >= MonthlyQuota for tokenplan
	LastUpdated    time.Time `json:"last_updated"`    // Timestamp of last quota update
}

// ScoredSupplier represents a supplier with a routing priority score based on quota status.
//
// Higher scores indicate higher priority. The scoring logic prioritizes:
//   - Tokenplan suppliers with remaining quota (score: 0.8-1.0)
//   - Tokenplan suppliers over quota (score: 0.4-0.6)
//   - PAYG suppliers (score: 0.0-0.3)
type ScoredSupplier struct {
	SupplierID  string               `json:"supplier_id"`  // Supplier identifier
	Score       float64              `json:"score"`        // Routing priority score (0.0-1.0, higher is better)
	QuotaStatus *SupplierQuotaStatus `json:"quota_status"` // Associated quota status (nil if no quota info)
	Reason      string               `json:"reason"`       // Human-readable reason for the score (for debugging/monitoring)
}

// SupplierQuotaAggregator queries and aggregates quota information across suppliers.
//
// Implementations should:
//   - Query the supplier_billing_aggregates table
//   - Calculate remaining quotas and over-quota status
//   - Use L1 caching (60s TTL) to reduce database load
//   - Emit Prometheus metrics for quota utilization
type SupplierQuotaAggregator interface {
	// GetQuotaStatuses retrieves quota statuses for all suppliers for the given tenant.
	//
	// Returns:
	//   - A slice of SupplierQuotaStatus (empty slice if tenant has no suppliers)
	//   - Error if database query fails or context is cancelled
	//
	// The returned statuses include both tokenplan and PAYG suppliers.
	// Implementations should use caching to avoid repeated database hits.
	GetQuotaStatuses(ctx context.Context, tenantID string) ([]SupplierQuotaStatus, error)
}

// QuotaAwareRouter scores and prioritizes suppliers based on quota availability.
//
// Implementations should:
//   - Integrate with SupplierQuotaAggregator to get quota information
//   - Apply the three-tier priority rules (tokenplan with quota > over quota > PAYG)
//   - Return suppliers sorted by score (descending)
//   - Emit Prometheus metrics for routing decisions
type QuotaAwareRouter interface {
	// ScoreSuppliers scores the given supplier candidates based on quota availability.
	//
	// Parameters:
	//   - ctx: Request context (may contain trace ID for monitoring)
	//   - tenantID: Tenant identifier
	//   - candidates: List of supplier IDs to consider (e.g., ["openai", "anthropic"])
	//
	// Returns:
	//   - A slice of ScoredSupplier, sorted by score descending (highest priority first)
	//   - Error if quota lookup fails or context is cancelled
	//
	// If a candidate has no quota information, it is treated as PAYG (lowest priority).
	ScoreSuppliers(ctx context.Context, tenantID string, candidates []string) ([]ScoredSupplier, error)
}
