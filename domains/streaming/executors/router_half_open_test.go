package executors

import (
	"context"
	"testing"
	"time"

	ursmv2api "github.com/kaixuan/llm-gateway-go/domains/ursm/v2/api"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// (2026-12-20 G4 半开兜底补齐) 半开候选由 loadHalfOpenFallback 构造：
// Routable=false + HalfOpen=true。此前只豁免了 executor 的
// dispatchCandidateAllowed 与 embeddings 过滤，Router 的三处可用性门
// 仍会按 IsAvailable()==false 把它过滤掉 ⇒ chat 主路径在半开兜底时
// 仍返回 no_candidate。以下三条回归锁定三处门的半开豁免。

func halfOpenCandidate() provider.Candidate {
	reason := "availability_cooling"
	return provider.Candidate{
		CredentialID: 1,
		ProviderID:   1,
		RawModel:     "m",
		Tier:         2,
		Routable:     false,
		BlockReason:  &reason,
		HalfOpen:     true,
	}
}

// TestPlanCandidates_HalfOpenSurvivesAuthoritativeUnavailable 验证
// authoritative 模式下（URSM 视图判节点不可用）半开候选仍能通过
// filteredByViews；同条件的普通不可用候选仍被过滤（负控）。
func TestPlanCandidates_HalfOpenSurvivesAuthoritativeUnavailable(t *testing.T) {
	build := func() *Router {
		mgr, mr := buildV2Manager(t, ursmv2api.ModeAuthoritative)
		seedV2Node(t, mr, 1, "m", 1, false) // 运行态视图：不可用
		r := NewRouter(nil, nil)
		r.URSMv2 = mgr
		return r
	}

	halfOpen := halfOpenCandidate()
	out := build().PlanCandidatesWithContext(
		context.Background(), []provider.Candidate{halfOpen}, nil,
		&provider.Policy{}, nil, "t", "m", "req-half-open",
	)
	if len(out) != 1 || !out[0].HalfOpen {
		t.Fatalf("半开候选必须在 authoritative 过滤后保留；got %d（%+v）", len(out), out)
	}

	normal := halfOpenCandidate()
	normal.HalfOpen = false
	out = build().PlanCandidatesWithContext(
		context.Background(), []provider.Candidate{normal}, nil,
		&provider.Policy{}, nil, "t", "m", "req-normal-unavailable",
	)
	if len(out) != 0 {
		t.Fatalf("非半开的不可用候选必须仍被过滤；got %d", len(out))
	}
}

// TestFilterAvailable_KeepsHalfOpen 验证非 authoritative / DB-only 路径。
func TestFilterAvailable_KeepsHalfOpen(t *testing.T) {
	cands := []provider.Candidate{
		halfOpenCandidate(),
		{CredentialID: 2, ProviderID: 1, RawModel: "m", Routable: false},
	}
	out := filterAvailable(cands)
	if len(out) != 1 || !out[0].HalfOpen {
		t.Fatalf("filterAvailable 应只保留半开候选；got %d（%+v）", len(out), out)
	}
}

// TestLegacyStateBackend_FilterAvailable_KeepsHalfOpen 验证 LegacyStateBackend
// 在 StateManager 放行但 DB 字段不可用时仍保留半开候选。
func TestLegacyStateBackend_FilterAvailable_KeepsHalfOpen(t *testing.T) {
	stateMgr := &mockStateProvider{
		enabled: true,
		available: map[string]bool{
			makeKey(1, "m"): true,
		},
	}
	backend := &LegacyStateBackend{sm: stateMgr}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	out := backend.FilterAvailable(ctx, []provider.Candidate{halfOpenCandidate()})
	if len(out) != 1 || !out[0].HalfOpen {
		t.Fatalf("LegacyStateBackend 应保留半开候选；got %d（%+v）", len(out), out)
	}
}
