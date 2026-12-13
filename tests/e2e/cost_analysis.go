// Package e2e provides cost analysis for TokenPlan quota routing Phase 2.
//
// This file calculates theoretical cost savings by comparing:
//   - Baseline (Phase 1 前): Random supplier selection (no quota awareness)
//   - Phase 2: Quota-aware supplier selection (prioritize tokenplan with quota)
//
// Goal: Demonstrate > 15% cost savings (REQ-11)
package e2e

import (
	"fmt"
	"math/rand"
)

// SupplierCostProfile defines the cost structure for a supplier.
type SupplierCostProfile struct {
	SupplierID   string
	BillingMode  string  // "tokenplan" or "payg"
	BaseRate     float64 // Cost per 1K tokens (CNY)
	OverageRate  float64 // Cost per 1K tokens when over quota (CNY)
	MonthlyQuota int64   // Monthly quota in tokens (0 for PAYG)
	UsedQuota    int64   // Used quota in tokens
}

// RemainingQuota returns the remaining quota for tokenplan suppliers.
func (s *SupplierCostProfile) RemainingQuota() int64 {
	if s.BillingMode != "tokenplan" {
		return 0
	}
	remaining := s.MonthlyQuota - s.UsedQuota
	if remaining < 0 {
		return 0
	}
	return remaining
}

// IsOverQuota returns true if the supplier is over quota.
func (s *SupplierCostProfile) IsOverQuota() bool {
	if s.BillingMode != "tokenplan" {
		return false
	}
	return s.UsedQuota >= s.MonthlyQuota
}

// CostPer1KTokens returns the actual cost per 1K tokens for this request.
func (s *SupplierCostProfile) CostPer1KTokens(tokens int64) float64 {
	if s.BillingMode == "payg" {
		return s.BaseRate
	}

	// Tokenplan: check if within quota
	if s.UsedQuota+tokens <= s.MonthlyQuota {
		// Within quota: free (already paid in subscription)
		return 0.0
	}

	// Over quota: use overage rate
	return s.OverageRate
}

// RequestSimulation simulates a single LLM request.
type RequestSimulation struct {
	Tokens int64 // Request size in tokens
}

// CostAnalysisScenario defines a cost analysis scenario.
type CostAnalysisScenario struct {
	Name      string
	Suppliers []SupplierCostProfile
	Requests  []RequestSimulation
}

// RunCostAnalysis calculates cost savings for a scenario.
//
// Returns:
//   - baselineCost: Cost without quota awareness (random selection)
//   - phase2Cost: Cost with quota awareness (prioritize tokenplan)
//   - savingsPercent: (baselineCost - phase2Cost) / baselineCost * 100
func RunCostAnalysis(scenario CostAnalysisScenario) (baselineCost, phase2Cost, savingsPercent float64) {
	// Baseline: Random supplier selection (simulate Phase 1 前)
	baselineCost = simulateBaselineRouting(scenario)

	// Phase 2: Quota-aware routing (prioritize tokenplan with quota)
	phase2Cost = simulateQuotaAwareRouting(scenario)

	// Calculate savings
	if baselineCost > 0 {
		savingsPercent = (baselineCost - phase2Cost) / baselineCost * 100
	}

	return baselineCost, phase2Cost, savingsPercent
}

// simulateBaselineRouting simulates random supplier selection (no quota awareness).
func simulateBaselineRouting(scenario CostAnalysisScenario) float64 {
	totalCost := 0.0
	suppliers := make([]SupplierCostProfile, len(scenario.Suppliers))
	copy(suppliers, scenario.Suppliers)

	rng := rand.New(rand.NewSource(42)) // Fixed seed for reproducibility

	for _, req := range scenario.Requests {
		// Randomly select a supplier
		idx := rng.Intn(len(suppliers))
		supplier := &suppliers[idx]

		// Calculate cost for this request
		cost := supplier.CostPer1KTokens(req.Tokens) * float64(req.Tokens) / 1000.0
		totalCost += cost

		// Update supplier's used quota
		if supplier.BillingMode == "tokenplan" {
			supplier.UsedQuota += req.Tokens
		}
	}

	return totalCost
}

// simulateQuotaAwareRouting simulates quota-aware routing (Phase 2).
//
// Priority:
//  1. Tokenplan with remaining quota (highest priority)
//  2. Tokenplan over quota (medium priority)
//  3. PAYG (lowest priority)
func simulateQuotaAwareRouting(scenario CostAnalysisScenario) float64 {
	totalCost := 0.0
	suppliers := make([]SupplierCostProfile, len(scenario.Suppliers))
	copy(suppliers, scenario.Suppliers)

	for _, req := range scenario.Requests {
		// Select supplier using quota-aware logic
		selectedIdx := selectSupplierByQuota(suppliers)
		supplier := &suppliers[selectedIdx]

		// Calculate cost for this request
		cost := supplier.CostPer1KTokens(req.Tokens) * float64(req.Tokens) / 1000.0
		totalCost += cost

		// Update supplier's used quota
		if supplier.BillingMode == "tokenplan" {
			supplier.UsedQuota += req.Tokens
		}
	}

	return totalCost
}

// selectSupplierByQuota selects a supplier based on quota-aware logic.
//
// Priority:
//  1. Tokenplan with most remaining quota
//  2. Tokenplan over quota (if no tokenplan has quota)
//  3. PAYG (if no tokenplan exists)
func selectSupplierByQuota(suppliers []SupplierCostProfile) int {
	bestIdx := -1
	bestScore := -1.0

	for i, s := range suppliers {
		var score float64

		if s.BillingMode == "tokenplan" {
			if !s.IsOverQuota() {
				// Has remaining quota: high priority
				ratio := float64(s.RemainingQuota()) / float64(s.MonthlyQuota)
				score = 0.9 + ratio*0.1 // Maps [0%, 100%] -> [0.9, 1.0]
			} else {
				// Over quota: medium priority
				score = 0.5
			}
		} else {
			// PAYG: low priority
			score = 0.2
		}

		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}

	if bestIdx == -1 {
		// Fallback: select first supplier
		return 0
	}

	return bestIdx
}

// PrintCostAnalysisReport prints a formatted cost analysis report.
func PrintCostAnalysisReport(scenario CostAnalysisScenario, baselineCost, phase2Cost, savingsPercent float64) {
	fmt.Printf("Cost Analysis Report: %s\n", scenario.Name)
	fmt.Println("=" + string(make([]byte, 60)))
	fmt.Printf("Suppliers: %d\n", len(scenario.Suppliers))
	for _, s := range scenario.Suppliers {
		fmt.Printf("  - %s (%s): base=%.4f CNY/1K, quota=%dK/%dK\n",
			s.SupplierID, s.BillingMode, s.BaseRate, s.UsedQuota/1000, s.MonthlyQuota/1000)
	}
	fmt.Printf("Requests: %d (total tokens: %d)\n", len(scenario.Requests), totalTokens(scenario.Requests))
	fmt.Println()
	fmt.Printf("Baseline Cost (random):       %.2f CNY\n", baselineCost)
	fmt.Printf("Phase 2 Cost (quota-aware):   %.2f CNY\n", phase2Cost)
	fmt.Printf("Savings:                      %.2f CNY (%.1f%%)\n", baselineCost-phase2Cost, savingsPercent)
	fmt.Println()

	if savingsPercent >= 15.0 {
		fmt.Printf("✅ PASS: Savings %.1f%% >= 15%% (target met)\n", savingsPercent)
	} else {
		fmt.Printf("❌ FAIL: Savings %.1f%% < 15%% (target not met)\n", savingsPercent)
	}
}

// totalTokens sums up all request tokens.
func totalTokens(requests []RequestSimulation) int64 {
	total := int64(0)
	for _, r := range requests {
		total += r.Tokens
	}
	return total
}
