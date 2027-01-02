package quota

import "testing"

func TestEffective_EmptyConstraintsUnbounded(t *testing.T) {
	got := Effective(SubjectInput{SubjectID: "u1", TenantID: "t1"})
	if !got.Allowed || !got.Unbounded {
		t.Fatalf("expected allowed & unbounded, got %+v", got)
	}
	if got.BindingConstraint != nil {
		t.Fatalf("expected nil binding constraint, got %+v", got.BindingConstraint)
	}
	if len(got.Constraints) != 0 || len(got.ByDimension) != 0 {
		t.Fatalf("expected empty constraints/byDimension, got %+v", got)
	}
}

func TestEffective_TightestSameDimensionUSD(t *testing.T) {
	got := Effective(SubjectInput{
		SubjectID: "user-1",
		TenantID:  "tenant-a",
		Wallets: []WalletCreditsInput{
			// 5000 credits at 10 credits/cent => 500 usd_cents
			{Scope: "tenant", Name: "w-tenant", BalanceCredits: 5000, CreditsPerUSDCent: 10},
			// 1200 credits at 10 credits/cent => 120 usd_cents (tighter)
			{Scope: "user", Name: "w-user", BalanceCredits: 1200, CreditsPerUSDCent: 10},
		},
		TenantBudget: &TenantBudgetInput{
			TenantID:      "tenant-a",
			LimitUSDCents: 10000,
			UsedUSDCents:  2000, // 8000 remaining
		},
		APIKeyBudget: &APIKeyBudgetInput{
			APIKeyID: "key-1",
			LimitUSD: 1.00, // 100 usd_cents
			UsedUSD:  0.25, // 25 usd_cents => 75 remaining (tightest!)
		},
		TeamBudget: &TeamBudgetInput{
			TeamID:        "team-1",
			LimitUSDCents: 500,
			UsedUSDCents:  100, // 400 remaining
		},
	})

	if !got.Allowed || got.Unbounded {
		t.Fatalf("expected allowed & bounded, got %+v", got)
	}
	usd, ok := got.ByDimension[DimensionUSDCents]
	if !ok {
		t.Fatalf("missing usd_cents dimension")
	}
	if usd.Source != SourceAPIKeyBudget || usd.Remaining != 75 || usd.Limit != 100 || usd.Used != 25 {
		t.Fatalf("expected api_key_budget with 75 remaining, got %+v", usd)
	}
	if got.BindingConstraint == nil || got.BindingConstraint.Source != SourceAPIKeyBudget {
		t.Fatalf("expected binding constraint to be api_key_budget, got %+v", got.BindingConstraint)
	}
}

func TestEffective_MultiDimensionAndExhaustedBlocks(t *testing.T) {
	got := Effective(SubjectInput{
		SubjectID: "user-2",
		TenantBudget: &TenantBudgetInput{
			TenantID:      "t1",
			LimitUSDCents: 1000,
			UsedUSDCents:  100, // 900 remaining
		},
		WindowQuotas: []WindowQuotaInput{
			{Window: "5h", Scope: "user", Dimension: DimensionTokens, Limit: 100000, Used: 90000}, // 10k remaining (10%)
			{Window: "1m", Scope: "key", Dimension: DimensionRequests, Limit: 60, Used: 60},       // exhausted!
		},
		PeriodQuotas: []PeriodQuotaInput{
			{Name: "monthly-cap", Scope: "tenant", Period: "monthly", Dimension: DimensionTokens, Limit: 500000, Used: 100000},
		},
	})

	if got.Allowed {
		t.Fatalf("expected Allowed=false when any constraint is exhausted, got %+v", got)
	}
	if got.BindingConstraint == nil || got.BindingConstraint.Source != SourceWindowQuota || got.BindingConstraint.Dimension != DimensionRequests {
		t.Fatalf("expected exhausted window request quota as binding, got %+v", got.BindingConstraint)
	}
	if !got.BindingConstraint.Exhausted || got.BindingConstraint.Remaining != 0 {
		t.Fatalf("expected exhausted & remaining=0, got %+v", got.BindingConstraint)
	}
	tok := got.ByDimension[DimensionTokens]
	if tok.Source != SourceWindowQuota || tok.Remaining != 10000 {
		t.Fatalf("expected 5h window token quota (10000 rem) to beat monthly cap, got %+v", tok)
	}
}

func TestEffective_ZeroAndNegativeEdges(t *testing.T) {
	// 1. Negative wallet balance => exhausted.
	negWallet := Effective(SubjectInput{
		Wallets: []WalletCreditsInput{
			{Scope: "user", BalanceCredits: -50, CreditsPerUSDCent: 1},
		},
	})
	if negWallet.Allowed || negWallet.BindingConstraint == nil || !negWallet.BindingConstraint.Exhausted {
		t.Fatalf("expected negative wallet to block: %+v", negWallet)
	}

	// 2. Zero limit => exhausted.
	zeroLimit := Effective(SubjectInput{
		TenantBudget: &TenantBudgetInput{TenantID: "t0", LimitUSDCents: 0, UsedUSDCents: 0},
	})
	if zeroLimit.Allowed || !zeroLimit.BindingConstraint.Exhausted {
		t.Fatalf("expected zero limit to block: %+v", zeroLimit)
	}

	// 3. Negative used value clamped to 0 (cannot inflate remaining above limit).
	negUsed := Effective(SubjectInput{
		TeamBudget: &TeamBudgetInput{TeamID: "tm1", LimitUSDCents: 200, UsedUSDCents: -50},
	})
	if !negUsed.Allowed || negUsed.BindingConstraint.Used != 0 || negUsed.BindingConstraint.Remaining != 200 {
		t.Fatalf("expected negative used clamped to 0, got %+v", negUsed.BindingConstraint)
	}

	// 4. Fractional USD conversion is conservative (floor limit, ceil used).
	frac := Effective(SubjectInput{
		APIKeyBudget: &APIKeyBudgetInput{APIKeyID: "k-frac", LimitUSD: 1.009, UsedUSD: 0.001},
	})
	if !frac.Allowed || frac.BindingConstraint.Limit != 100 || frac.BindingConstraint.Used != 1 || frac.BindingConstraint.Remaining != 99 {
		t.Fatalf("expected conservative rounding (limit=100, used=1, rem=99), got %+v", frac.BindingConstraint)
	}

	// 5. Over-spent constraint clamps Remaining to 0 and marks Exhausted.
	over := Effective(SubjectInput{
		PeriodQuotas: []PeriodQuotaInput{
			{Name: "p1", Period: "daily", Dimension: DimensionTokens, Limit: 100, Used: 250},
		},
	})
	if over.Allowed || over.BindingConstraint.Remaining != 0 || !over.BindingConstraint.Exhausted {
		t.Fatalf("expected overspent quota exhausted with remaining=0, got %+v", over.BindingConstraint)
	}
}
