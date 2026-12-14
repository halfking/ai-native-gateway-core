package routing

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/internal/routing/quota"
)

// TestReorderByQuotaAwareness_FlagDisabled tests backward compatibility (REQ-08).
// When QUOTA_AWARE_ROUTING_ENABLED is false or unset, candidates should pass through unchanged.
func TestReorderByQuotaAwareness_FlagDisabled(t *testing.T) {
	// Setup: mock router and integration
	mockAggregator := quota.NewMockSupplierQuotaAggregator()
	quotaRouter := quota.NewDefaultQuotaAwareRouter(mockAggregator)
	integration := NewSupplierQuotaIntegration(quotaRouter, mockCredentialToSupplier)

	// Setup: test candidates (deepseek should be first originally)
	candidates := []autoroute.ScoredCandidate{
		{
			Candidate: autoroute.Candidate{CredentialID: 3, CanonicalName: "deepseek-v3"},
			Breakdown: autoroute.ScoringBreakdown{Composite: 85.0},
		},
		{
			Candidate: autoroute.Candidate{CredentialID: 1, CanonicalName: "gpt-4"},
			Breakdown: autoroute.ScoringBreakdown{Composite: 80.0},
		},
		{
			Candidate: autoroute.Candidate{CredentialID: 2, CanonicalName: "claude-3"},
			Breakdown: autoroute.ScoringBreakdown{Composite: 75.0},
		},
	}

	// Test cases: flag disabled scenarios
	testCases := []struct {
		name      string
		flagValue string
	}{
		{"flag unset", ""},
		{"flag false", "false"},
		{"flag invalid", "invalid"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Setup: set flag
			if tc.flagValue != "" {
				os.Setenv("QUOTA_AWARE_ROUTING_ENABLED", tc.flagValue)
			} else {
				os.Unsetenv("QUOTA_AWARE_ROUTING_ENABLED")
			}
			defer os.Unsetenv("QUOTA_AWARE_ROUTING_ENABLED")

			// Execute
			ctx := context.Background()
			reordered, err := integration.ReorderByQuotaAwareness(ctx, candidates, "test-tenant-001")

			// Verify: no error, candidates unchanged
			if err != nil {
				t.Errorf("expected no error, got %v", err)
			}
			if len(reordered) != len(candidates) {
				t.Errorf("expected %d candidates, got %d", len(candidates), len(reordered))
			}
			// Verify order unchanged
			for i := range candidates {
				if reordered[i].Candidate.CredentialID != candidates[i].Candidate.CredentialID {
					t.Errorf("candidate %d: expected ID %d, got %d",
						i, candidates[i].Candidate.CredentialID, reordered[i].Candidate.CredentialID)
				}
			}
		})
	}
}

// TestReorderByQuotaAwareness_FlagEnabled tests quota-aware reordering (REQ-06, REQ-07).
// When flag is enabled, candidates should be reordered by quota priority.
func TestReorderByQuotaAwareness_FlagEnabled(t *testing.T) {
	// Setup: mock router with default test data
	// Default data: openai (tokenplan, 50% remaining), anthropic (tokenplan, over quota), deepseek (PAYG)
	mockAggregator := quota.NewMockSupplierQuotaAggregator()
	quotaRouter := quota.NewDefaultQuotaAwareRouter(mockAggregator)
	integration := NewSupplierQuotaIntegration(quotaRouter, mockCredentialToSupplier)

	// Setup: enable flag
	os.Setenv("QUOTA_AWARE_ROUTING_ENABLED", "true")
	defer os.Unsetenv("QUOTA_AWARE_ROUTING_ENABLED")

	// Setup: test candidates (originally sorted by composite score: deepseek > openai > anthropic)
	candidates := []autoroute.ScoredCandidate{
		{
			Candidate: autoroute.Candidate{CredentialID: 3, CanonicalName: "deepseek-v3"}, // PAYG, score ~0.2
			Breakdown: autoroute.ScoringBreakdown{Composite: 85.0},
		},
		{
			Candidate: autoroute.Candidate{CredentialID: 1, CanonicalName: "gpt-4"}, // openai, tokenplan with quota, score ~0.95
			Breakdown: autoroute.ScoringBreakdown{Composite: 80.0},
		},
		{
			Candidate: autoroute.Candidate{CredentialID: 2, CanonicalName: "claude-3"}, // anthropic, tokenplan over quota, score 0.5
			Breakdown: autoroute.ScoringBreakdown{Composite: 75.0},
		},
	}

	// Execute
	ctx := context.Background()
	reordered, err := integration.ReorderByQuotaAwareness(ctx, candidates, "test-tenant-001")

	// Verify: no error
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	// Verify: reordered by quota priority (openai > anthropic > deepseek)
	expectedOrder := []int64{1, 2, 3} // openai, anthropic, deepseek
	if len(reordered) != len(expectedOrder) {
		t.Fatalf("expected %d candidates, got %d", len(expectedOrder), len(reordered))
	}

	for i, expectedID := range expectedOrder {
		if reordered[i].Candidate.CredentialID != expectedID {
			t.Errorf("position %d: expected credential ID %d, got %d",
				i, expectedID, reordered[i].Candidate.CredentialID)
		}
	}
}

// TestReorderByQuotaAwareness_EmptyCandidates tests empty input handling.
func TestReorderByQuotaAwareness_EmptyCandidates(t *testing.T) {
	// Setup
	mockAggregator := quota.NewMockSupplierQuotaAggregator()
	quotaRouter := quota.NewDefaultQuotaAwareRouter(mockAggregator)
	integration := NewSupplierQuotaIntegration(quotaRouter, mockCredentialToSupplier)

	os.Setenv("QUOTA_AWARE_ROUTING_ENABLED", "true")
	defer os.Unsetenv("QUOTA_AWARE_ROUTING_ENABLED")

	// Execute: empty candidates
	ctx := context.Background()
	reordered, err := integration.ReorderByQuotaAwareness(ctx, []autoroute.ScoredCandidate{}, "test-tenant-001")

	// Verify: no error, empty result
	if err != nil {
		t.Errorf("expected no error, got %v", err)
	}
	if len(reordered) != 0 {
		t.Errorf("expected empty result, got %d candidates", len(reordered))
	}
}

// TestReorderByQuotaAwareness_QuotaLookupFailure tests error handling (REQ-08).
// When quota lookup fails, should return original order (non-fatal degradation).
func TestReorderByQuotaAwareness_QuotaLookupFailure(t *testing.T) {
	// Setup: mock router that returns error
	mockAggregator := &quota.MockSupplierQuotaAggregator{
		Err: errors.New("database connection failed"),
	}
	quotaRouter := quota.NewDefaultQuotaAwareRouter(mockAggregator)
	integration := NewSupplierQuotaIntegration(quotaRouter, mockCredentialToSupplier)

	os.Setenv("QUOTA_AWARE_ROUTING_ENABLED", "true")
	defer os.Unsetenv("QUOTA_AWARE_ROUTING_ENABLED")

	// Setup: test candidates
	candidates := []autoroute.ScoredCandidate{
		{
			Candidate: autoroute.Candidate{CredentialID: 3, CanonicalName: "deepseek-v3"},
			Breakdown: autoroute.ScoringBreakdown{Composite: 85.0},
		},
		{
			Candidate: autoroute.Candidate{CredentialID: 1, CanonicalName: "gpt-4"},
			Breakdown: autoroute.ScoringBreakdown{Composite: 80.0},
		},
	}

	// Execute
	ctx := context.Background()
	reordered, err := integration.ReorderByQuotaAwareness(ctx, candidates, "test-tenant-001")

	// Verify: error returned but candidates unchanged (graceful degradation)
	if err == nil {
		t.Error("expected error, got nil")
	}
	if len(reordered) != len(candidates) {
		t.Errorf("expected %d candidates, got %d", len(candidates), len(reordered))
	}
	// Verify order unchanged
	for i := range candidates {
		if reordered[i].Candidate.CredentialID != candidates[i].Candidate.CredentialID {
			t.Errorf("candidate %d: expected ID %d, got %d",
				i, candidates[i].Candidate.CredentialID, reordered[i].Candidate.CredentialID)
		}
	}
}

// TestReorderByQuotaAwareness_SecondarySort tests secondary sort by composite score.
// When two candidates have the same quota score, should sort by original composite score.
func TestReorderByQuotaAwareness_SecondarySort(t *testing.T) {
	// Setup: mock router with two PAYG suppliers (same quota score)
	mockAggregator := &quota.MockSupplierQuotaAggregator{
		Statuses: []quota.SupplierQuotaStatus{
			{
				SupplierID:  "deepseek",
				BillingMode: quota.BillingModePAYG,
			},
			{
				SupplierID:  "minimax",
				BillingMode: quota.BillingModePAYG,
			},
		},
	}
	quotaRouter := quota.NewDefaultQuotaAwareRouter(mockAggregator)
	integration := NewSupplierQuotaIntegration(quotaRouter, mockCredentialToSupplier)

	os.Setenv("QUOTA_AWARE_ROUTING_ENABLED", "true")
	defer os.Unsetenv("QUOTA_AWARE_ROUTING_ENABLED")

	// Setup: candidates with different composite scores
	candidates := []autoroute.ScoredCandidate{
		{
			Candidate: autoroute.Candidate{CredentialID: 4, CanonicalName: "minimax-m3"}, // PAYG, composite 70
			Breakdown: autoroute.ScoringBreakdown{Composite: 70.0},
		},
		{
			Candidate: autoroute.Candidate{CredentialID: 3, CanonicalName: "deepseek-v3"}, // PAYG, composite 85
			Breakdown: autoroute.ScoringBreakdown{Composite: 85.0},
		},
	}

	// Execute
	ctx := context.Background()
	reordered, err := integration.ReorderByQuotaAwareness(ctx, candidates, "test-tenant-001")

	// Verify: no error
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	// Verify: sorted by composite score (both have same quota score 0.2)
	// deepseek (85.0) should be first, minimax (70.0) second
	expectedOrder := []int64{3, 4}
	for i, expectedID := range expectedOrder {
		if reordered[i].Candidate.CredentialID != expectedID {
			t.Errorf("position %d: expected credential ID %d, got %d",
				i, expectedID, reordered[i].Candidate.CredentialID)
		}
	}
}

// mockCredentialToSupplier maps credential IDs to supplier IDs for testing.
func mockCredentialToSupplier(credentialID int64) string {
	mapping := map[int64]string{
		1: "openai",    // gpt-4
		2: "anthropic", // claude-3
		3: "deepseek",  // deepseek-v3
		4: "minimax",   // minimax-m3
	}
	return mapping[credentialID]
}
