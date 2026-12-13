//go:build e2e

// Package e2e provides cost analysis tests for TokenPlan quota routing Phase 2.
package e2e

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestCostAnalysis_RealisticScenario tests cost savings with a realistic scenario.
//
// Scenario: Small startup with 3 suppliers
//   - anthropic: tokenplan 1M tokens/month, base=0.015 CNY/1K, overage=0.030 CNY/1K
//   - openai: tokenplan 2M tokens/month, base=0.012 CNY/1K, overage=0.024 CNY/1K
//   - minimax: PAYG, rate=0.050 CNY/1K (expensive fallback)
//
// Request distribution: 1000 requests, 10K tokens each (10M tokens total)
//
// Expected behavior:
//   - Baseline (random): ~50% anthropic, ~33% openai, ~17% minimax
//   - Phase 2 (quota-aware): Maximize tokenplan usage, minimize PAYG
//
// Target: > 15% cost savings
func TestCostAnalysis_RealisticScenario(t *testing.T) {
	scenario := CostAnalysisScenario{
		Name: "Small Startup - 3 Suppliers",
		Suppliers: []SupplierCostProfile{
			{
				SupplierID:   "anthropic",
				BillingMode:  "tokenplan",
				BaseRate:     0.015, // CNY per 1K tokens
				OverageRate:  0.030, // CNY per 1K tokens (2x base)
				MonthlyQuota: 1000000,
				UsedQuota:    0,
			},
			{
				SupplierID:   "openai",
				BillingMode:  "tokenplan",
				BaseRate:     0.012,
				OverageRate:  0.024, // 2x base
				MonthlyQuota: 2000000,
				UsedQuota:    0,
			},
			{
				SupplierID:  "minimax",
				BillingMode: "payg",
				BaseRate:    0.050, // Expensive fallback
			},
		},
		Requests: generateRequests(1000, 10000), // 1000 requests × 10K tokens = 10M tokens
	}

	// Run cost analysis
	baselineCost, phase2Cost, savingsPercent := RunCostAnalysis(scenario)

	// Print report
	PrintCostAnalysisReport(scenario, baselineCost, phase2Cost, savingsPercent)

	// Assert: Cost savings >= 15%
	assert.GreaterOrEqual(t, savingsPercent, 15.0,
		"Cost savings should be >= 15%% (actual: %.2f%%)", savingsPercent)

	// Assert: Phase 2 cost < Baseline cost
	assert.Less(t, phase2Cost, baselineCost,
		"Phase 2 cost should be less than baseline cost")

	t.Logf("✅ Cost analysis passed: %.1f%% savings (target: >= 15%%)", savingsPercent)
}

// TestCostAnalysis_HighVolumeScenario tests cost savings with high request volume.
//
// Scenario: Medium company with high volume
//   - anthropic: tokenplan 5M tokens/month
//   - openai: tokenplan 10M tokens/month
//   - minimax: PAYG
//
// Request distribution: 5000 requests, 5K tokens each (25M tokens total)
//
// This scenario tests quota exhaustion behavior: total tokens (25M) exceed
// total tokenplan quota (15M), so ~10M tokens will use overage or PAYG.
func TestCostAnalysis_HighVolumeScenario(t *testing.T) {
	scenario := CostAnalysisScenario{
		Name: "Medium Company - High Volume",
		Suppliers: []SupplierCostProfile{
			{
				SupplierID:   "anthropic",
				BillingMode:  "tokenplan",
				BaseRate:     0.015,
				OverageRate:  0.030,
				MonthlyQuota: 5000000,
				UsedQuota:    0,
			},
			{
				SupplierID:   "openai",
				BillingMode:  "tokenplan",
				BaseRate:     0.012,
				OverageRate:  0.024,
				MonthlyQuota: 10000000,
				UsedQuota:    0,
			},
			{
				SupplierID:  "minimax",
				BillingMode: "payg",
				BaseRate:    0.050,
			},
		},
		Requests: generateRequests(5000, 5000), // 5000 requests × 5K tokens = 25M tokens
	}

	// Run cost analysis
	baselineCost, phase2Cost, savingsPercent := RunCostAnalysis(scenario)

	// Print report
	PrintCostAnalysisReport(scenario, baselineCost, phase2Cost, savingsPercent)

	// Assert: Cost savings >= 15%
	assert.GreaterOrEqual(t, savingsPercent, 15.0,
		"Cost savings should be >= 15%% (actual: %.2f%%)", savingsPercent)

	t.Logf("✅ High volume cost analysis passed: %.1f%% savings", savingsPercent)
}

// TestCostAnalysis_TokenPlanOnlyScenario tests scenario with only tokenplan suppliers.
//
// Scenario: Enterprise with multiple tokenplans, no PAYG
//   - anthropic: tokenplan 3M tokens/month (30% used)
//   - openai: tokenplan 5M tokens/month (50% used)
//   - deepseek: tokenplan 2M tokens/month (10% used)
//
// Request distribution: 2000 requests, 8K tokens each (16M tokens total)
//
// This tests prioritization among multiple tokenplans.
func TestCostAnalysis_TokenPlanOnlyScenario(t *testing.T) {
	scenario := CostAnalysisScenario{
		Name: "Enterprise - TokenPlan Only",
		Suppliers: []SupplierCostProfile{
			{
				SupplierID:   "anthropic",
				BillingMode:  "tokenplan",
				BaseRate:     0.015,
				OverageRate:  0.030,
				MonthlyQuota: 3000000,
				UsedQuota:    900000, // 30% used
			},
			{
				SupplierID:   "openai",
				BillingMode:  "tokenplan",
				BaseRate:     0.012,
				OverageRate:  0.024,
				MonthlyQuota: 5000000,
				UsedQuota:    2500000, // 50% used
			},
			{
				SupplierID:   "deepseek",
				BillingMode:  "tokenplan",
				BaseRate:     0.010,
				OverageRate:  0.020,
				MonthlyQuota: 2000000,
				UsedQuota:    200000, // 10% used
			},
		},
		Requests: generateRequests(2000, 8000), // 2000 requests × 8K tokens = 16M tokens
	}

	// Run cost analysis
	baselineCost, phase2Cost, savingsPercent := RunCostAnalysis(scenario)

	// Print report
	PrintCostAnalysisReport(scenario, baselineCost, phase2Cost, savingsPercent)

	// Assert: Cost savings >= 15%
	assert.GreaterOrEqual(t, savingsPercent, 15.0,
		"Cost savings should be >= 15%% (actual: %.2f%%)", savingsPercent)

	t.Logf("✅ TokenPlan-only cost analysis passed: %.1f%% savings", savingsPercent)
}

// generateRequests generates a list of simulated requests with uniform token size.
func generateRequests(count int, tokensPerRequest int64) []RequestSimulation {
	requests := make([]RequestSimulation, count)
	for i := 0; i < count; i++ {
		requests[i] = RequestSimulation{Tokens: tokensPerRequest}
	}
	return requests
}
