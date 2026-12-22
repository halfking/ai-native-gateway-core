package autoroute

// routing_reliability_test.go — auto 请求的「模型级记忆 / 恢复后切回」现状钉测
// （2026-12-22 路由可靠性轮审计）。
//
// 与节点级 sticky（executors/sticky_preserve_test.go）不同，auto 请求的
// 模型级行为分两条路径：
//   1. 默认 V2 路径（UseChannelQualityRouting=true、UseCacheRevalidation=false，
//      即未设置 AUTO_USE_CACHE_REVALIDATION / AUTO_ENABLE_V2 时的生产默认）：
//      每次 auto 请求都重新分类 + 重新评分（不消费会话缓存），原模型恢复可用
//      并重新进入候选池后，评分若把它排回第一则自动回到原模型——这是
//      「靠重判隐式切回」，不是显式记忆。
//   2. 会话缓存路径（UseCacheRevalidation=true，V1 Decide 与 V2 DecideV2 的
//      缓存命中分支）：缓存钉住上次选中的模型；当它不可路由时作废并重判，
//      新模型写入缓存后，原模型恢复也不会主动切回——这是审计登记的
//      语义缺口（G2），本文件用 characterization test 钉住当前行为。

import (
	"context"
	"testing"
	"time"
)

// TestRoutingReliabilityV2Default_ReDecidesAndReturnsToRecoveredOriginalModel
// 钉住默认 V2 路径（无缓存复用）下的模型级切回：
//   - 首次请求选评分更高的 M1；
//   - M1 从候选池消失（不可用）→ 下一次请求自动选 M2；
//   - M1 恢复重新进入候选池 → 下一次请求自动回到 M1（重判路径的切回）。
func TestRoutingReliabilityV2Default_ReDecidesAndReturnsToRecoveredOriginalModel(t *testing.T) {
	cls := &stubClassifier{
		name: "heuristic",
		out:  &Classification{Primary: TaskCode, Confidence: 0.9, Classifier: "heuristic"},
	}
	m1 := Candidate{
		CredentialID: 11, CanonicalID: 1, CanonicalName: "model-a", RawModel: "model-a",
		ProviderCategory: "official", SuccessRate: 0.99, P95LatencyMs: 500,
		UnitPriceInPer1M: 1, UnitPriceOutPer1M: 1, Tags: []string{"code"},
	}
	m2 := Candidate{
		CredentialID: 22, CanonicalID: 2, CanonicalName: "model-b", RawModel: "model-b",
		ProviderCategory: "third_party_relay", SuccessRate: 0.7, P95LatencyMs: 4000,
		UnitPriceInPer1M: 50, UnitPriceOutPer1M: 50, Tags: []string{"code"},
	}
	idx := NewIndex()
	idx.entries = []Candidate{m1, m2}

	d := NewDecider(cls, nil, idx, NewMemoryProfileStore())
	d.TopN = 3

	oldFlags := GetFeatureFlags()
	defer SetGlobalFeatureFlagsForTest(oldFlags)
	// Production default: V2 path on (channel quality), cache revalidation off.
	SetGlobalFeatureFlagsForTest(&FeatureFlags{UseChannelQualityRouting: true})

	const sess = "sess-rr-model-memory"
	decide := func() string {
		dec, err := d.DecideWithFeatureFlags(context.Background(), ClassificationSignals{}, 1, "", "", sess)
		if err != nil {
			t.Fatalf("decide: %v", err)
		}
		return dec.ChosenModel
	}

	if got := decide(); got != "model-a" {
		t.Fatalf("first decision = %q, want model-a", got)
	}

	// M1 不可用（从候选池消失）→ 自动路由到可用模型 M2。
	idx.entries = []Candidate{m2}
	if got := decide(); got != "model-b" {
		t.Fatalf("after model-a unavailable, decision = %q, want model-b", got)
	}

	// M1 恢复可用 → 自动切回原模型 M1。
	idx.entries = []Candidate{m1, m2}
	if got := decide(); got != "model-a" {
		t.Fatalf("after model-a recovered, decision = %q, want model-a (switch-back)", got)
	}
}

// TestDecide_CachePinnedPath_NoSwitchBackToRecoveredOriginalModel 记录审计
// 缺口 G2 的当前行为（characterization）：
//
// 开启会话缓存重校验的路径（V1 Decide；V2 DecideV2 在 UseCacheRevalidation=true
// 时同构）里，原模型 M1 不可路由 ⇒ 缓存作废并重判为 M2 ⇒ 缓存写入 M2。
// 此后 M1 恢复可路由：缓存重校验只验证「当前缓存目标 M2」，不记忆原模型 M1
// ⇒ 继续复用 M2，不会自动切回 M1（直到 TTL 到期或 M2 也失效重判）。
//
// 若未来实现「原模型记忆 + 恢复切回」（例如把 M1 存入返回目标并在恢复
// 可路由时优先返回），本测试会变红并应同步更新为期望切回 M1。
func TestDecide_CachePinnedPath_NoSwitchBackToRecoveredOriginalModel(t *testing.T) {
	idx := &stubIndex{cands: []ScoredCandidate{
		{Candidate: Candidate{CanonicalName: "model-a", CredentialID: 11}},
		{Candidate: Candidate{CanonicalName: "model-b", CredentialID: 22}},
	}}
	d := NewDecider(staleIntentClassifier{}, nil, idx, nil)
	d.intentCache = NewSessionIntentCache(10 * time.Minute)

	const sess = "sess-rr-cache-gap"
	first, err := d.Decide(context.Background(), ClassificationSignals{}, 1, "", "", sess)
	if err != nil {
		t.Fatalf("first decide: %v", err)
	}
	if first.ChosenModel != "model-a" {
		t.Fatalf("first decision = %q, want model-a", first.ChosenModel)
	}

	// M1 dies: pool drops it and revalidation rejects the cached choice.
	idx.cands = []ScoredCandidate{
		{Candidate: Candidate{CanonicalName: "model-b", CredentialID: 22}},
	}
	d.CachedChoiceValidator = func(_ context.Context, _ int64, model string) bool {
		return model == "model-b"
	}
	second, err := d.Decide(context.Background(), ClassificationSignals{}, 1, "", "", sess)
	if err != nil {
		t.Fatalf("second decide: %v", err)
	}
	if second.ChosenModel != "model-b" || second.CacheReused {
		t.Fatalf("failover decision = (%q, reused=%v), want (model-b, false)", second.ChosenModel, second.CacheReused)
	}

	// M1 recovers: both models routable again. Current behavior: cache still
	// pins M2 and revalidation only checks M2 → M2 is reused (no switch-back).
	idx.cands = []ScoredCandidate{
		{Candidate: Candidate{CanonicalName: "model-a", CredentialID: 11}},
		{Candidate: Candidate{CanonicalName: "model-b", CredentialID: 22}},
	}
	d.CachedChoiceValidator = func(context.Context, int64, string) bool { return true }
	third, err := d.Decide(context.Background(), ClassificationSignals{}, 1, "", "", sess)
	if err != nil {
		t.Fatalf("third decide: %v", err)
	}
	if third.ChosenModel != "model-b" || !third.CacheReused {
		t.Fatalf("after model-a recovered, cache-pinned path = (%q, reused=%v), want current behavior (model-b, true)",
			third.ChosenModel, third.CacheReused)
	}
}
