// Package routing provides integration between quota-aware routing and the autoroute pipeline.
//
// Phase 2 Goal: Integrate QuotaAwareRouter into supplier selection to prioritize
// tokenplan quotas and reduce PAYG costs by 15-25%.
package routing

import (
	"context"
	"os"
	"sort"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/internal/routing/quota"
)

// SupplierQuotaIntegration integrates QuotaAwareRouter into the autoroute pipeline.
// It reorders candidates based on supplier quota availability, following the three-tier priority:
//   1. Tokenplan suppliers with remaining quota (highest priority)
//   2. Tokenplan suppliers over quota (medium priority)
//   3. PAYG suppliers (lowest priority)
//
// Feature flag: QUOTA_AWARE_ROUTING_ENABLED (default: false)
// When disabled, candidates pass through unchanged (backward compatible).
type SupplierQuotaIntegration struct {
	quotaRouter          quota.QuotaAwareRouter
	credentialToSupplier func(credentialID int64) string // Maps credential ID to supplier ID (e.g., "openai", "anthropic")
}

// NewSupplierQuotaIntegration creates a new integration instance.
//
// Parameters:
//   - quotaRouter: Phase 1 QuotaAwareRouter implementation
//   - credentialToSupplier: Function to map credential ID to supplier ID
//
// The credentialToSupplier function is typically backed by a database query or cache.
func NewSupplierQuotaIntegration(
	quotaRouter quota.QuotaAwareRouter,
	credentialToSupplier func(credentialID int64) string,
) *SupplierQuotaIntegration {
	return &SupplierQuotaIntegration{
		quotaRouter:          quotaRouter,
		credentialToSupplier: credentialToSupplier,
	}
}

// ReorderByQuotaAwareness reorders candidates based on supplier quota availability.
//
// Algorithm:
//   1. Check feature flag QUOTA_AWARE_ROUTING_ENABLED
//   2. If disabled, return candidates unchanged (backward compatible)
//   3. Extract unique supplier IDs from candidates
//   4. Call quotaRouter.ScoreSuppliers() to get quota-aware scores
//   5. Reorder candidates by combining original score with quota score
//   6. Return reordered candidates
//
// Parameters:
//   - ctx: Request context (may contain trace ID)
//   - candidates: Autoroute candidates already scored (from index.Recommend)
//   - tenantID: Tenant identifier for quota lookup
//
// Returns:
//   - Reordered candidates (or original if feature disabled)
//   - Error if quota lookup fails (non-fatal, logs and returns original)
//
// Backward compatibility:
//   - When QUOTA_AWARE_ROUTING_ENABLED=false, returns input unchanged
//   - When quotaRouter returns no scores, falls back to original order
//   - When credentialToSupplier returns empty, treats as PAYG (lowest priority)
func (s *SupplierQuotaIntegration) ReorderByQuotaAwareness(
	ctx context.Context,
	candidates []autoroute.ScoredCandidate,
	tenantID string,
) ([]autoroute.ScoredCandidate, error) {
	// Step 1: Check feature flag (REQ-07)
	if os.Getenv("QUOTA_AWARE_ROUTING_ENABLED") != "true" {
		return candidates, nil // Backward compatible (REQ-08)
	}

	// Step 2: Empty candidates, return unchanged
	if len(candidates) == 0 {
		return candidates, nil
	}

	// Step 3: Extract unique supplier IDs from candidates
	supplierIDs := make([]string, 0, len(candidates))
	seen := make(map[string]bool)
	credentialToSupplierMap := make(map[int64]string) // Cache for this request

	for _, c := range candidates {
		supplierID := s.credentialToSupplier(c.Candidate.CredentialID)
		if supplierID == "" {
			// No supplier mapping, treat as PAYG (will get lowest score)
			supplierID = "unknown"
		}
		credentialToSupplierMap[c.Candidate.CredentialID] = supplierID

		if !seen[supplierID] {
			supplierIDs = append(supplierIDs, supplierID)
			seen[supplierID] = true
		}
	}

	// Step 4: Call quotaRouter to get quota-aware scores
	scoredSuppliers, err := s.quotaRouter.ScoreSuppliers(ctx, tenantID, supplierIDs)
	if err != nil {
		// Non-fatal: return original order (REQ-08 向后兼容)
		return candidates, err
	}

	// Step 5: Build supplier ID -> quota score map
	quotaScoreMap := make(map[string]float64)
	for _, ss := range scoredSuppliers {
		quotaScoreMap[ss.SupplierID] = ss.Score
	}

	// Step 6: Reorder candidates
	// Strategy: Primary sort by quota score (descending), secondary by original composite score (descending)
	reordered := make([]autoroute.ScoredCandidate, len(candidates))
	copy(reordered, candidates)

	sort.SliceStable(reordered, func(i, j int) bool {
		supplierI := credentialToSupplierMap[reordered[i].Candidate.CredentialID]
		supplierJ := credentialToSupplierMap[reordered[j].Candidate.CredentialID]

		quotaScoreI := quotaScoreMap[supplierI] // 0.0 if not found (PAYG default)
		quotaScoreJ := quotaScoreMap[supplierJ]

		// Primary: quota score (higher is better)
		if quotaScoreI != quotaScoreJ {
			return quotaScoreI > quotaScoreJ
		}

		// Secondary: original composite score (higher is better)
		return reordered[i].Breakdown.Composite > reordered[j].Breakdown.Composite
	})

	return reordered, nil
}
