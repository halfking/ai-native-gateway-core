package executors

import (
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/credentialfpslot"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// (2026-12-21 L445 轮 · G4 半开兜底补齐第四处门)
//
// G4 半开兜底的语义（provider/client.go#loadHalfOpenFallback）：候选池为空时，
// 取最早恢复的瞬时被冷却候选、标 HalfOpen，**被尝试一次**。
//
// 半开候选自带 Routable=false ⇒ IsAvailable() 恒 false。它存在的唯一意义
// 就是**绕过可用性门**被试一次。
//
// d463d8dab4 补了三处门（filteredByViews 两处 + filterAvailable +
// LegacyStateBackend.FilterAvailable），但**漏了 filterHealthyNodes**。
//
// 为什么这个缺口特别隐蔽：
//   ① 本函数只在 FpSlots 启用时才过滤（:1377）；
//   ② 「全部候选被过滤」时 fail-open（:1434）⇒ 半开候选**独苗**时仍能出去。
//   ⇒ **只有当同时存在一个健康的兄弟候选时**，半开候选才被静默丢掉 ——
//     这恰恰是「主节点故障、应该尝试半开兜底」最需要它的场景。
//
// 下面两条回归：
//   正控：半开候选 + 一个健康兄弟 ⇒ 半开候选必须保留
//   负控：同条件下**普通**（非半开）冷却候选仍被过滤（防止豁免过宽）

// cooledNodeStateForHalfOpen 造一个「冷却中」的节点状态（IsUsable 恒 false）。
func cooledNodeStateForHalfOpen(credentialID int, model string, now time.Time) *credentialfpslot.NodeState {
	return &credentialfpslot.NodeState{
		CredentialID:   credentialID,
		Model:          model,
		Disabled:       true,
		DisabledUntil:  now.Add(10 * time.Minute).Unix(),
		DisabledReason: "cooldown",
		FailureCount:   9,
	}
}

// TestFilterHealthyNodes_HalfOpenSurvivesWithHealthySibling 验证：
// 半开候选在 Redis 节点状态判它「冷却中」时，且同时存在一个健康兄弟候选，
// 半开候选**不得**被健康门丢掉（正控）。
//
// 负控：同条件下普通冷却候选仍被过滤 —— 证明豁免只对 HalfOpen 生效。
func TestFilterHealthyNodes_HalfOpenSurvivesWithHealthySibling(t *testing.T) {
	now := time.Now()

	halfOpen := provider.Candidate{
		CredentialID: 1,
		ProviderID:   1,
		RawModel:     "m",
		Routable:     false,
		HalfOpen:     true,
	}
	healthySibling := provider.Candidate{
		CredentialID: 2,
		ProviderID:   1,
		RawModel:     "m",
		Routable:     true,
	}
	// 普通（非半开）冷却候选 —— 负控：必须仍被过滤
	plainCooling := provider.Candidate{
		CredentialID: 1,
		ProviderID:   1,
		RawModel:     "m2",
		Routable:     false,
	}

	// stubFpSlots.GetNodeStatesBatch 按下标顺序返回状态，与候选切片一一对应。
	stub := &stubFpSlots{
		states: []*credentialfpslot.NodeState{
			cooledNodeStateForHalfOpen(1, "m", now),  // 半开候选：冷却中 ⇒ 修前被丢
			nil,                                      // 健康兄弟：无状态 ⇒ 可用
			cooledNodeStateForHalfOpen(1, "m2", now), // 普通冷却候选：负控
		},
	}
	r := &Router{FpSlots: stub}

	out := r.filterHealthyNodes([]provider.Candidate{halfOpen, healthySibling, plainCooling})

	var sawHalfOpen, sawPlainCooling bool
	for _, c := range out {
		if c.HalfOpen {
			sawHalfOpen = true
		}
		if !c.HalfOpen && c.CredentialID == 1 && c.RawModel == "m2" {
			sawPlainCooling = true
		}
	}
	if !sawHalfOpen {
		t.Fatalf("半开候选必须豁免健康门（Redis 判冷却中时）；过滤后 got %+v", out)
	}
	if sawPlainCooling {
		t.Fatalf("普通冷却候选必须仍被健康门过滤（负控：豁免不得过宽）；过滤后 got %+v", out)
	}
	if len(out) != 2 {
		t.Fatalf("期望恰好保留 2 个（半开 + 健康兄弟）；got %d: %+v", len(out), out)
	}
}

// TestFilterHealthyNodes_HalfOpenOnlyCandidateStillSurvives 验证：
// 半开候选**独苗**（无健康兄弟）时仍能出去 —— 这是 fail-open 分支，
// 修前也能过，本条锁住「不能因为本轮修复把独苗路径弄坏」。
func TestFilterHealthyNodes_HalfOpenOnlyCandidateStillSurvives(t *testing.T) {
	now := time.Now()
	halfOpen := provider.Candidate{
		CredentialID: 1,
		ProviderID:   1,
		RawModel:     "m",
		Routable:     false,
		HalfOpen:     true,
	}
	stub := &stubFpSlots{
		states: []*credentialfpslot.NodeState{cooledNodeStateForHalfOpen(1, "m", now)},
	}
	r := &Router{FpSlots: stub}

	out := r.filterHealthyNodes([]provider.Candidate{halfOpen})
	if len(out) != 1 || !out[0].HalfOpen {
		t.Fatalf("半开候选独苗时必须保留；got %d: %+v", len(out), out)
	}
}
