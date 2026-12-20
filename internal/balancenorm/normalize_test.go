package balancenorm

import (
	"math"
	"testing"
	"time"
)

func fptr(v float64) *float64 { return &v }

func approx(t *testing.T, name string, got, want, eps float64) {
	t.Helper()
	if math.IsNaN(got) || math.IsInf(got, 0) || math.Abs(got-want) > eps {
		t.Fatalf("%s = %v, want %v (±%v)", name, got, want, eps)
	}
}

func TestMonetaryExpiringBalanceNormalization(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	exp := now.Add(48 * time.Hour)
	s := Snapshot{
		TotalUSD:      fptr(20),
		ExpiringUSD:   fptr(15),
		ExpiresAt:     &exp,
		AvgRequestUSD: fptr(0.05),
		DailySpendUSD: fptr(1),
		BillingMode:   "per_token",
		SpendMode:     SpendModeBalanced,
	}
	n := Normalize(s, DefaultOptions(now))
	if !n.Known || n.Mode != "monetary" {
		t.Fatalf("expected known monetary, got %+v", n)
	}
	approx(t, "UsableUSD", n.UsableUSD, 20, 1e-9)
	approx(t, "PermanentUSD", n.PermanentUSD, 5, 1e-9)
	approx(t, "ExpiringUSD", n.ExpiringUSD, 15, 1e-9)
	approx(t, "AtRiskUSD", n.AtRiskUSD, 15, 1e-9)
	approx(t, "EstimatedRequests", n.EstimatedRequests, 400, 1e-9)
	approx(t, "RequiredDailyBurnUSD", n.RequiredDailyBurnUSD, 7.5, 1e-9)
	// natural projection = $2, shortfall = $13 => 13/15
	approx(t, "Urgency", n.Urgency, 13.0/15.0, 1e-9)
	approx(t, "Risk", n.Risk, 0, 1e-9)
	approx(t, "Penalty", n.Penalty, -0.20*(13.0/15.0), 1e-9)
	if n.Exhausted {
		t.Fatal("20 USD usable must not be exhausted")
	}
}

func TestExpiredPortionIsDropped(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	exp := now.Add(-time.Hour)
	s := Snapshot{
		TotalUSD:    fptr(20),
		ExpiringUSD: fptr(15),
		ExpiresAt:   &exp,
		SpendMode:   SpendModeBalanced,
	}
	n := Normalize(s, DefaultOptions(now))
	approx(t, "UsableUSD", n.UsableUSD, 5, 1e-9)
	approx(t, "ExpiringUSD", n.ExpiringUSD, 0, 1e-9)
	approx(t, "PermanentUSD", n.PermanentUSD, 5, 1e-9)
	if n.Deadline != nil {
		t.Fatalf("expired deadline must not be reported: %v", n.Deadline)
	}
	approx(t, "Urgency", n.Urgency, 0, 1e-9)
}

func TestZeroOrAllExpiredIsExhausted(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	exp := now.Add(-time.Minute)
	n := Normalize(Snapshot{
		TotalUSD:    fptr(10),
		ExpiringUSD: fptr(10),
		ExpiresAt:   &exp,
		SpendMode:   SpendModeFast,
	}, DefaultOptions(now))
	if !n.Exhausted || n.UsableUSD != 0 {
		t.Fatalf("all-expired balance must be exhausted, got %+v", n)
	}
	approx(t, "Penalty", n.Penalty, 1, 1e-9)
}

func TestPercentPlanWindowNormalization(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	reset := now.Add(5 * time.Hour)
	reset2 := now.Add(48 * time.Hour)
	s := Snapshot{
		PlanValueUSD:  fptr(50),
		BillingMode:   "token_plan",
		AvgRequestUSD: fptr(0.05),
		Windows: []PlanWindow{
			{Window: "5h", UsedPercent: 80, ResetAt: &reset},
			{Window: "7d", UsedPercent: 20, ResetAt: &reset2},
		},
		SpendMode: SpendModeBalanced,
	}
	n := Normalize(s, DefaultOptions(now))
	if !n.Known || n.Mode != "plan" {
		t.Fatalf("expected known plan, got %+v", n)
	}
	approx(t, "PlanRemainingUSD", n.PlanRemainingUSD, 10, 1e-9)
	approx(t, "UsableUSD", n.UsableUSD, 10, 1e-9)
	approx(t, "EstimatedRequests", n.EstimatedRequests, 200, 1e-9)
	approx(t, "HoursToDeadline", n.HoursToDeadline, 5, 1e-6)
	approx(t, "RequiredDailyBurnUSD", n.RequiredDailyBurnUSD, 48, 1e-6)
	if n.Deadline == nil || !n.Deadline.Equal(reset) {
		t.Fatalf("deadline must be earliest reset, got %v", n.Deadline)
	}
	// no natural spend: urgency = 1 - (5/24)/7
	approx(t, "Urgency", n.Urgency, 1-(5.0/24.0)/7.0, 1e-6)
	approx(t, "Risk", n.Risk, 0, 1e-9)
	approx(t, "Penalty", n.Penalty, -0.20*n.Urgency, 1e-9)
}

func TestPercentPlanWithoutNotionalFailsOpen(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	reset := now.Add(5 * time.Hour)
	n := Normalize(Snapshot{
		PercentUsed: fptr(80),
		BillingMode: "token_plan",
		Windows:     []PlanWindow{{Window: "5h", UsedPercent: 80, ResetAt: &reset}},
		SpendMode:   SpendModeDeferred,
	}, DefaultOptions(now))
	if n.Known {
		t.Fatal("percent without notional value must not claim Known")
	}
	approx(t, "Penalty", n.Penalty, 0, 1e-9)
	if n.Exhausted {
		t.Fatal("unknown notional must not be marked exhausted")
	}
}

func TestSpendModePenaltyOrdering(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	exp := now.Add(2 * 24 * time.Hour)
	base := func(mode string) Snapshot {
		return Snapshot{
			TotalUSD:      fptr(3), // risk = 1 - 3/5 = 0.4
			ExpiringUSD:   fptr(2),
			ExpiresAt:     &exp,
			DailySpendUSD: fptr(0.1),
			AvgRequestUSD: fptr(0.05),
			SpendMode:     mode,
		}
	}
	opts := DefaultOptions(now)
	fast := Normalize(base(SpendModeFast), opts)
	balanced := Normalize(base(SpendModeBalanced), opts)
	deferred := Normalize(base(SpendModeDeferred), opts)
	// urgency: atRisk 2 - 0.1*2 = 1.8 shortfall => 0.9
	approx(t, "urgency", fast.Urgency, 0.9, 1e-9)
	if !(fast.Penalty < balanced.Penalty && balanced.Penalty < deferred.Penalty) {
		t.Fatalf("expected fast < balanced < deferred, got %v / %v / %v",
			fast.Penalty, balanced.Penalty, deferred.Penalty)
	}
	if fast.Penalty < MinPenalty || deferred.Penalty > 1 {
		t.Fatalf("penalties out of bounds: %v %v", fast.Penalty, deferred.Penalty)
	}
}

func TestLegacyCompatibility(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	// No new metadata and snapshot constructed the legacy way: caller uses
	// LegacyPenalty; normalize alone on plain TotalUSD behaves as balanced.
	cases := []struct {
		bal  *float64
		mode string
		want float64
	}{
		{nil, "per_token", 0},
		{fptr(10), "per_token", 0},
		{fptr(0), "per_token", 1},
		{fptr(1), "per_token", 0.8},
		{fptr(0.1), "free", 0},
		{fptr(0.1), "token_plan", 0},
	}
	for _, tc := range cases {
		got := LegacyPenalty(tc.bal, tc.mode, 5)
		if got != tc.want {
			t.Errorf("LegacyPenalty(%v,%s)=%v want %v", tc.bal, tc.mode, got, tc.want)
		}
	}
	// New-path balanced snapshot with plain balance must equal legacy penalty.
	n := Normalize(Snapshot{TotalUSD: fptr(1), BillingMode: "per_token", SpendMode: SpendModeBalanced}, DefaultOptions(now))
	approx(t, "balanced plain penalty", n.Penalty, 0.8, 1e-9)
	if HasNewMetadata(Snapshot{TotalUSD: fptr(1)}) {
		t.Fatal("plain snapshot must not be classified as new metadata")
	}
	if !HasNewMetadata(Snapshot{TotalUSD: fptr(1), SpendMode: SpendModeBalanced}) {
		t.Fatal("spend mode present must be new metadata")
	}
}

func TestNaNInputsAreSafe(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	nan := math.NaN()
	n := Normalize(Snapshot{
		TotalUSD:      fptr(nan),
		ExpiringUSD:   fptr(nan),
		AvgRequestUSD: fptr(nan),
		DailySpendUSD: fptr(nan),
		BillingMode:   "per_token",
	}, DefaultOptions(now))
	if math.IsNaN(n.Penalty) || math.IsInf(n.Penalty, 0) {
		t.Fatalf("NaN leaked into penalty: %v", n.Penalty)
	}
}

func TestBuildQueuePriorityBoundaryAndBalanceOrdering(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	exp := now.Add(6 * time.Hour)
	snap := func(mode string, bal float64) Snapshot {
		return Snapshot{
			TotalUSD:    fptr(bal),
			ExpiringUSD: fptr(bal),
			ExpiresAt:   &exp,
			SpendMode:   mode,
			BillingMode: "per_token",
		}
	}
	// Same priority level: fast < balanced < deferred by penalty.
	items := []QueueItem{
		{CredentialID: 3, Priority: PriorityKey{PriorityBucket: false, BillingRound: 2, ManualPriority: 99, Tier: 2}, Snapshot: snap(SpendModeDeferred, 10)},
		{CredentialID: 2, Priority: PriorityKey{PriorityBucket: false, BillingRound: 2, ManualPriority: 99, Tier: 2}, Snapshot: snap(SpendModeBalanced, 10)},
		{CredentialID: 1, Priority: PriorityKey{PriorityBucket: false, BillingRound: 2, ManualPriority: 99, Tier: 2}, Snapshot: snap(SpendModeFast, 10)},
		// Higher priority level with deferred mode and zero balance: must stay first.
		{CredentialID: 9, Priority: PriorityKey{PriorityBucket: true, BillingRound: 2, ManualPriority: 99, Tier: 2}, Snapshot: Snapshot{TotalUSD: fptr(0), BillingMode: "per_token", SpendMode: SpendModeDeferred}},
	}
	q := BuildQueue(items, DefaultOptions(now))
	if q[0].CredentialID != 9 {
		t.Fatalf("priority bucket item must stay first regardless of balance/mode, got %d", q[0].CredentialID)
	}
	if q[1].CredentialID != 1 || q[2].CredentialID != 2 || q[3].CredentialID != 3 {
		t.Fatalf("same-level ordering must be fast<balanced<deferred, got %d,%d,%d,%d",
			q[0].CredentialID, q[1].CredentialID, q[2].CredentialID, q[3].CredentialID)
	}
}

func TestBuildQueueExhaustedSinksWithinSameLevel(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	key := PriorityKey{PriorityBucket: false, BillingRound: 2, ManualPriority: 99, Tier: 2}
	items := []QueueItem{
		{CredentialID: 1, Priority: key, Snapshot: Snapshot{TotalUSD: fptr(0), BillingMode: "per_token", SpendMode: SpendModeFast}},
		{CredentialID: 2, Priority: key, Snapshot: Snapshot{TotalUSD: fptr(1), BillingMode: "per_token", SpendMode: SpendModeBalanced}},
	}
	q := BuildQueue(items, DefaultOptions(now))
	if q[0].CredentialID != 2 || q[1].CredentialID != 1 {
		t.Fatalf("exhausted candidate must sink within same level, got %d,%d", q[0].CredentialID, q[1].CredentialID)
	}
}
