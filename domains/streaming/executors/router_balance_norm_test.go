package executors

import (
	"math"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/balancenorm"
	"github.com/kaixuan/llm-gateway-go/provider"
)

func bf64(v float64) *float64 { return &v }

// TestBalancePenaltyNormalizedExpiring: 限时余额的紧迫度让 balanced 惩罚转负
// （优先消耗限时余额），而健康非限时凭据仍为 0。
func TestBalancePenaltyNormalizedExpiring(t *testing.T) {
	expires := time.Now().Add(48 * time.Hour)
	a := provider.Candidate{
		CredentialID:         1,
		BillingMode:          "per_token",
		BalanceUSD:           bf64(20),
		BalanceExpiringUSD:   bf64(15),
		BalanceExpiresAt:     &expires,
		BalanceAvgRequestUSD: bf64(0.05),
		BalanceDailySpendUSD: bf64(1),
		BalanceSpendMode:     balancenorm.SpendModeBalanced,
	}
	b := provider.Candidate{
		CredentialID:     2,
		BillingMode:      "per_token",
		BalanceUSD:       bf64(30),
		BalanceSpendMode: balancenorm.SpendModeBalanced,
		BalanceExpiresAt: nil,
	}
	pa := balancePenaltyForCandidate(a)
	if math.Abs(pa-(-0.20*(13.0/15.0))) > 0.02 {
		t.Fatalf("expiring balanced penalty = %v, want ~-0.173", pa)
	}
	if pa >= 0 {
		t.Fatalf("expiring balance must get a negative penalty, got %v", pa)
	}
	if pb := balancePenaltyForCandidate(b); pb != 0 {
		t.Fatalf("healthy non-expiring balance penalty = %v, want 0", pb)
	}
	n, ok := normalizedBalanceForCandidate(a)
	if !ok {
		t.Fatal("expected normalized balance metadata")
	}
	if math.Abs(n.EstimatedRequests-400) > 1e-6 {
		t.Fatalf("estimated requests = %v, want 400", n.EstimatedRequests)
	}
}

// TestSpendModeOrdering: 同余额下 fast < balanced < deferred。
func TestSpendModeOrdering(t *testing.T) {
	expires := time.Now().Add(24 * time.Hour)
	mk := func(mode string) provider.Candidate {
		return provider.Candidate{
			CredentialID:         1,
			BillingMode:          "per_token",
			BalanceUSD:           bf64(20),
			BalanceExpiringUSD:   bf64(10),
			BalanceExpiresAt:     &expires,
			BalanceDailySpendUSD: bf64(0.5),
			BalanceSpendMode:     mode,
		}
	}
	fast := balancePenaltyForCandidate(mk(balancenorm.SpendModeFast))
	balanced := balancePenaltyForCandidate(mk(balancenorm.SpendModeBalanced))
	deferred := balancePenaltyForCandidate(mk(balancenorm.SpendModeDeferred))
	if !(fast < balanced && balanced < deferred) {
		t.Fatalf("expected fast < balanced < deferred, got fast=%v balanced=%v deferred=%v", fast, balanced, deferred)
	}
}

// TestPlanWindowNormalization: 百分比周期计划用最紧窗口剩余比例 × 名义价值
// 折算 USD 等值，并产出预计请求数与紧迫度。
func TestPlanWindowNormalization(t *testing.T) {
	reset := time.Now().Add(5 * time.Hour)
	c := provider.Candidate{
		CredentialID:          1,
		BillingMode:           "token_plan",
		PlanQuotaUsedPercent:  bf64(80),
		BalancePeriodValueUSD: bf64(50),
		BalanceAvgRequestUSD:  bf64(0.05),
		BalanceSpendMode:      balancenorm.SpendModeBalanced,
		PlanQuotaWindows: []balancenorm.PlanWindow{
			{Window: "5h", UsedPercent: 80, ResetAt: &reset},
		},
	}
	n, ok := normalizedBalanceForCandidate(c)
	if !ok {
		t.Fatal("expected normalized plan view")
	}
	if n.Mode != "plan" {
		t.Fatalf("mode = %q, want plan", n.Mode)
	}
	if math.Abs(n.UsableUSD-10) > 1e-6 {
		t.Fatalf("usable USD = %v, want 10", n.UsableUSD)
	}
	if math.Abs(n.EstimatedRequests-200) > 1e-6 {
		t.Fatalf("estimated requests = %v, want 200", n.EstimatedRequests)
	}
	if n.Urgency <= 0.9 {
		t.Fatalf("5h-reset plan urgency should be ~0.97, got %v", n.Urgency)
	}
	if !(n.Penalty < 0) {
		t.Fatalf("balanced plan with urgency should have negative penalty, got %v", n.Penalty)
	}
}

// TestPartitionBySelectionLayer_BalanceExhausted:
//   - 优先节点余额耗尽 ⇒ 归入兜底层（排到健康标准节点之后），lotto 不含它；
//   - 标准节点余额耗尽 ⇒ 沉到常规层尾部，仍排在优先兜底层之前；
//   - 仅剩耗尽标准节点时 lotto 覆盖它们（必须有人接首跳）。
func TestPartitionBySelectionLayer_BalanceExhausted(t *testing.T) {
	lim := 2
	priorityExhausted := provider.Candidate{
		CredentialID: 1, ProviderID: 1, RawModel: "m", Tier: 2, Weight: 100,
		ManualPriority: 1, Priority: true, QuotaState: "ok", ConcurrencyLimit: &lim,
		BillingMode: "per_token", BalanceUSD: bf64(0), BalanceSpendMode: balancenorm.SpendModeFast,
	}
	standardHealthy := provider.Candidate{
		CredentialID: 2, ProviderID: 1, RawModel: "m", Tier: 2, Weight: 100,
		BillingMode: "per_token", BalanceUSD: bf64(20),
	}
	standardExhausted := provider.Candidate{
		CredentialID: 3, ProviderID: 1, RawModel: "m", Tier: 2, Weight: 100,
		BillingMode: "per_token", BalanceUSD: bf64(0), BalanceSpendMode: balancenorm.SpendModeFast,
	}
	r := layerRouter(nil)

	got, lotto := partitionBySelectionLayer([]provider.Candidate{priorityExhausted, standardHealthy}, r)
	if got[0].CredentialID != 2 || got[1].CredentialID != 1 {
		t.Fatalf("health standard must lead over exhausted priority, got %v", []int{got[0].CredentialID, got[1].CredentialID})
	}
	if lotto != 1 {
		t.Fatalf("lottery must exclude exhausted priority node, lotto=%d", lotto)
	}

	got, lotto = partitionBySelectionLayer([]provider.Candidate{standardHealthy, standardExhausted}, r)
	if got[0].CredentialID != 2 || got[1].CredentialID != 3 {
		t.Fatalf("exhausted standard must sink to L2 tail, got %v", []int{got[0].CredentialID, got[1].CredentialID})
	}
	if lotto != 1 {
		t.Fatalf("lottery must exclude exhausted standard while healthy exists, lotto=%d", lotto)
	}

	got, lotto = partitionBySelectionLayer([]provider.Candidate{standardExhausted}, r)
	if len(got) != 1 || lotto != 1 {
		t.Fatalf("single exhausted candidate must remain lottery-eligible, got len=%d lotto=%d", len(got), lotto)
	}
}

func TestSinkExhaustedCandidatesWithoutPriorityRouting(t *testing.T) {
	healthy := provider.Candidate{CredentialID: 1, ProviderID: 1, RawModel: "m", BillingMode: "per_token", BalanceUSD: bf64(20)}
	exhausted := provider.Candidate{
		CredentialID: 2, ProviderID: 1, RawModel: "m", BillingMode: "per_token",
		BalanceUSD: bf64(0), BalanceSpendMode: balancenorm.SpendModeFast,
	}
	got, lotto := sinkExhaustedCandidates([]provider.Candidate{exhausted, healthy}, 2)
	if got[0].CredentialID != 1 || got[1].CredentialID != 2 {
		t.Fatalf("exhausted candidate must sink, got %v", []int{got[0].CredentialID, got[1].CredentialID})
	}
	if lotto != 1 {
		t.Fatalf("lotto must shrink to healthy segment, got %d", lotto)
	}
}

// TestFirstHopLotteryBalanceShareTilt: 余额惩罚折入首跳抽签 —— 限时余额
// 候选份额高于普通候选，deferred 候选份额低于普通候选。
func TestFirstHopLotteryBalanceShareTilt(t *testing.T) {
	expires := time.Now().Add(24 * time.Hour)
	mk := func(id int, mode string, expiring *float64, expiresAt *time.Time) provider.Candidate {
		return provider.Candidate{
			CredentialID: id, ProviderID: 1, RawModel: "m", Weight: 100, SuccessRate: 1.0,
			BillingMode: "per_token", BalanceUSD: bf64(20),
			BalanceExpiringUSD: expiring, BalanceExpiresAt: expiresAt,
			BalanceDailySpendUSD: bf64(0.5), BalanceSpendMode: mode,
		}
	}
	cands := []provider.Candidate{
		mk(1, balancenorm.SpendModeFast, bf64(10), &expires),
		mk(2, balancenorm.SpendModeBalanced, nil, nil),
		mk(3, balancenorm.SpendModeDeferred, nil, nil),
	}
	weights := firstHopLotteryWeights(cands, nil)
	if len(weights) != 3 {
		t.Fatalf("expected adjusted weights, got %v", weights)
	}
	fast, balanced, deferred := weights[0], weights[1], weights[2]
	if fast <= balanced {
		t.Fatalf("fast/urgent share must exceed balanced: fast=%d balanced=%d", fast, balanced)
	}
	if deferred >= balanced {
		t.Fatalf("deferred share must be below balanced: deferred=%d balanced=%d", deferred, balanced)
	}
}

// TestBalanceQueuePriorityBoundary: 余额队列排序——优先级维度最高（绝不跨层），
// 同级内 non-exhausted 在前 → penalty 升序 → urgency 降序。
func TestBalanceQueuePriorityBoundary(t *testing.T) {
	now := time.Now()
	expires := now.Add(48 * time.Hour)
	items := []balancenorm.QueueItem{
		{
			CredentialID: 1,
			Priority:     balancenorm.PriorityKey{PriorityBucket: true, BillingRound: 2, ManualPriority: 10, Tier: 2},
			Snapshot: balancenorm.Snapshot{
				TotalUSD: bf64(1), SpendMode: balancenorm.SpendModeBalanced, BillingMode: "per_token",
			},
		},
		{
			CredentialID: 2,
			Priority:     balancenorm.PriorityKey{PriorityBucket: false, BillingRound: 1, ManualPriority: 1, Tier: 1},
			Snapshot: balancenorm.Snapshot{
				TotalUSD: bf64(20), ExpiringUSD: bf64(10), ExpiresAt: &expires,
				DailySpendUSD: bf64(0.5), SpendMode: balancenorm.SpendModeFast, BillingMode: "token_plan",
			},
		},
		{
			CredentialID: 3,
			Priority:     balancenorm.PriorityKey{PriorityBucket: false, BillingRound: 1, ManualPriority: 1, Tier: 1},
			Snapshot: balancenorm.Snapshot{
				TotalUSD: bf64(20), ExpiringUSD: bf64(10), ExpiresAt: &expires,
				DailySpendUSD: bf64(0.5), SpendMode: balancenorm.SpendModeBalanced, BillingMode: "token_plan",
			},
		},
		{
			CredentialID: 4,
			Priority:     balancenorm.PriorityKey{PriorityBucket: false, BillingRound: 1, ManualPriority: 1, Tier: 1},
			Snapshot: balancenorm.Snapshot{
				TotalUSD: bf64(20), ExpiringUSD: bf64(10), ExpiresAt: &expires,
				DailySpendUSD: bf64(0.5), SpendMode: balancenorm.SpendModeDeferred, BillingMode: "token_plan",
			},
		},
		{
			CredentialID: 5,
			Priority:     balancenorm.PriorityKey{PriorityBucket: false, BillingRound: 1, ManualPriority: 1, Tier: 1},
			Snapshot: balancenorm.Snapshot{
				TotalUSD: bf64(0), SpendMode: balancenorm.SpendModeBalanced, BillingMode: "per_token",
			},
		},
	}
	q := balancenorm.BuildQueue(items, balancenorm.DefaultOptions(now))
	order := make([]int, len(q))
	for i, it := range q {
		order[i] = it.CredentialID
	}
	// Priority bucket first (even with much worse balance); then same priority
	// level: fast < balanced < deferred < exhausted.
	want := []int{1, 2, 3, 4, 5}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("queue order = %v, want %v", order, want)
		}
	}
}

// TestLegacyBalanceCompatibility: 无新元数据时新旧路径结果一致。
func TestLegacyBalanceCompatibility(t *testing.T) {
	c := provider.Candidate{CredentialID: 1, BillingMode: "per_token", BalanceUSD: bf64(1)}
	if got := balancePenaltyForCandidate(c); got < 0.799 || got > 0.801 {
		t.Fatalf("legacy penalty = %v, want ~0.8", got)
	}
	if candidateBalanceExhausted(c) {
		t.Fatal("legacy candidate without new metadata must not be marked exhausted")
	}
}
