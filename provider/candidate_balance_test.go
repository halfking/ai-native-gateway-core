package provider

import (
	"context"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/balancenorm"
)

func pbf64(v float64) *float64 { return &v }

func TestParsePlanQuotaWindowsShapes(t *testing.T) {
	wrapped := `{"kind":"zhipu_plan","windows":[{"window":"5h","used_percent":80,"reset_at":"2026-12-21T18:00:00Z"}],"max_used_percent":80}`
	ws := parsePlanQuotaWindows(wrapped)
	if len(ws) != 1 || ws[0].Window != "5h" || ws[0].UsedPercent != 80 || ws[0].ResetAt == nil {
		t.Fatalf("wrapped parse got %+v", ws)
	}
	if got := parsePlanQuotaWindows(``); got != nil {
		t.Fatalf("empty raw should yield nil, got %+v", got)
	}
	if got := parsePlanQuotaWindows(`[]`); got != nil {
		t.Fatalf("empty array should yield nil, got %+v", got)
	}
	arr := `[{"window":"7d","used_percent":10}]`
	ws = parsePlanQuotaWindows(arr)
	if len(ws) != 1 || ws[0].Window != "7d" || ws[0].UsedPercent != 10 {
		t.Fatalf("array parse got %+v", ws)
	}
	if got := parsePlanQuotaWindows(`not-json`); got != nil {
		t.Fatalf("invalid json should yield nil, got %+v", got)
	}
}

func TestCandidateHasBalanceMetadata(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name string
		c    Candidate
		want bool
	}{
		{"legacy only", Candidate{BalanceUSD: pbf64(5), BillingMode: "per_token"}, false},
		{"default balanced is legacy", Candidate{BalanceUSD: pbf64(5), BalanceSpendMode: "balanced"}, false},
		{"fast mode is new", Candidate{BalanceSpendMode: balancenorm.SpendModeFast}, true},
		{"deferred mode is new", Candidate{BalanceSpendMode: balancenorm.SpendModeDeferred}, true},
		{"expiring pointer", Candidate{BalanceExpiringUSD: pbf64(0)}, true},
		{"expires at", Candidate{BalanceExpiresAt: &now}, true},
		{"period value", Candidate{BalancePeriodValueUSD: pbf64(50)}, true},
		{"avg cost", Candidate{BalanceAvgRequestUSD: pbf64(0.02)}, true},
		{"daily spend", Candidate{BalanceDailySpendUSD: pbf64(1)}, true},
		{"windows", Candidate{PlanQuotaWindows: []balancenorm.PlanWindow{{Window: "5h", UsedPercent: 10}}}, true},
	}
	for _, tc := range cases {
		if got := tc.c.HasBalanceMetadata(); got != tc.want {
			t.Errorf("%s: HasBalanceMetadata=%v want %v", tc.name, got, tc.want)
		}
	}
}

func TestCandidateBalanceSnapshotAndExhausted(t *testing.T) {
	now := time.Now()
	exp := now.Add(time.Hour)
	c := Candidate{
		CredentialID:          1,
		BillingMode:           "per_token",
		BalanceUSD:            pbf64(0),
		BalanceExpiringUSD:    pbf64(0),
		BalanceExpiresAt:      &exp,
		BalancePeriodValueUSD: pbf64(10),
		BalanceAvgRequestUSD:  pbf64(0.05),
		BalanceDailySpendUSD:  pbf64(1),
		BalanceSpendMode:      balancenorm.SpendModeFast,
		PlanQuotaWindows:      []balancenorm.PlanWindow{{Window: "5h", UsedPercent: 20}},
		PlanQuotaUsedPercent:  pbf64(20),
	}
	s := c.BalanceSnapshot()
	if s.TotalUSD == nil || *s.TotalUSD != 0 || s.ExpiringUSD == nil || s.ExpiresAt == nil ||
		s.PlanValueUSD == nil || s.AvgRequestUSD == nil || s.DailySpendUSD == nil ||
		s.PercentUsed == nil || len(s.Windows) != 1 || s.BillingMode != "per_token" ||
		s.SpendMode != balancenorm.SpendModeFast {
		t.Fatalf("snapshot mapping incomplete: %+v", s)
	}
	if !c.BalanceExhausted(now) {
		t.Fatal("zero usable balance with new metadata should be exhausted")
	}
	legacy := Candidate{BalanceUSD: pbf64(0), BillingMode: "per_token"}
	if legacy.BalanceExhausted(now) {
		t.Fatal("legacy candidate must not be reported exhausted by the new gate")
	}
}

func TestEnrichCandidateBalanceNoPoolIsNoop(t *testing.T) {
	var c Client
	cands := []Candidate{{CredentialID: 1, BalanceUSD: pbf64(3)}}
	c.enrichCandidateBalance(context.Background(), cands)
	if cands[0].HasBalanceMetadata() {
		t.Fatal("nil pool must leave candidates untouched")
	}
}

func TestCandidateAccessGateSetter(t *testing.T) {
	SetCandidateAccessGate(func(ctx context.Context, tenantID string, cands []Candidate) []Candidate {
		return nil
	})
	g := currentCandidateAccessGate()
	if g == nil {
		t.Fatal("gate should be installed")
	}
	if out := g(context.Background(), "t", []Candidate{{CredentialID: 1}}); len(out) != 0 {
		t.Fatalf("expected gate to filter, got %d", len(out))
	}
	SetCandidateAccessGate(nil)
	if currentCandidateAccessGate() != nil {
		t.Fatal("gate should be cleared")
	}
}
