package autoroute

// model_alternatives_iq_gate_test.go — 「★ 原模型不在标准智商表里的 fail-open
// 修复 ★」的回归测试（2026-12-29）。
//
// ★ 背景（生产报障的根因与修复）★
//
// 用户报障形态：auto 请求、model=glm-5.3-flash、所有候选 429 ⇒ 整轮硬失败
// 「Rate limited by all providers for model 'glm-5.3-flash'. All 3 candidates
// failed.」，**没有**换到任何备选模型。
//
// 根因：换模梯子（dispatch 的 tryModelChangeOutcome → PlanModelChange）要拿到
// 备选模型，唯一来源是 `Decider.RecommendModelAlternatives`。该函数原本在
// model_alternatives.go:67-70 有 fail-closed 闸：
//
//	_, initialIQ, initialFound := StandardIQMatch(req.InitialModel, 0)
//	if !initialFound {
//	    return nil, ErrNoCandidates  // ← 拒绝所有表外模型
//	}
//
// 而 `StandardIQMatch(model, 0)` 的 `found` 来自 modeliqdata 的参考表
// （modeliqdata/data/standard_iq.json，104 个模型快照）。**表里没有的模型
// ⇒ found=false ⇒ 直接 ErrNoCandidates ⇒ 一条备选都拿不到 ⇒ 换模梯子
// 必然落 no_alternative ⇒ 终态 429。**
//
// 实测：`glm-5.3-flash` **不在**该表里（表里只有 glm-5.2 / glm-5.1 / glm-5 /
// glm-4.7 / glm-4.5 等更旧的 GLM）。而 glm-5.3-flash 正是生产上被选中的
// auto 模型（211 真库 2026-12-17/19 的 4 笔 auto+rate_limit 失败全部是它）。
//
// ★ 修复口径 ★
//
// 改为 **fail-open**（与 standard_iq_gate.go:14-16 设计对齐）：
//   - 表外模型视为 IQ=0，允许所有表内模型作为备选
//   - 参考表是策划快照，不应因滞后而导致新模型会话终止
//   - 表内模型仍按原 IQ 比较逻辑过滤（候选 IQ >= 原模型 IQ）
//
// ⇒ 本测试钉住两种形态：
//
//	① 原模型**在**表里 ⇒ 换模梯子正常拿备选（对照组）
//	② 原模型**不在**表里 ⇒ fail-open，以 IQ=0 处理，返回所有表内备选

import (
	"context"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/modeliqdata"
)

func TestStandardIQMatchUnknownModelIsNotFound(t *testing.T) {
	// 表内模型 ⇒ found=true。
	if _, _, found := StandardIQMatch("claude-sonnet-4-5", 0); !found {
		t.Fatal("claude-sonnet-4-5 must be present in the standard IQ reference table")
	}
	// ★ 表外模型 ⇒ found=false（这正是换模梯子拿不到备选的根因）。
	if _, _, found := StandardIQMatch("glm-5.3-flash", 0); found {
		t.Fatal("glm-5.3-flash is expected to be ABSENT from the standard IQ table; " +
			"if the table gained it, update this test and re-check the model-change ladder")
	}
	// 直接复核参考表，避免测试只钉住代理函数的语义。
	if _, found, _ := modeliqdata.LookupStandardIQ("glm-5.3-flash"); found {
		t.Fatal("standard IQ reference table unexpectedly contains glm-5.3-flash")
	}
}

func TestRecommendModelAlternativesRejectsInitialModelOutsideIQTable(t *testing.T) {
	oldFlags := GetFeatureFlags()
	SetGlobalFeatureFlagsForTest(&FeatureFlags{UseChannelQualityRouting: true})
	defer SetGlobalFeatureFlagsForTest(oldFlags)

	idx := &Index{
		entries: []Candidate{
			{CredentialID: 1, CanonicalID: 1, CanonicalName: "glm-5.3-flash", Tags: []string{"code"}, SuccessRate: 0.86},
			{CredentialID: 2, CanonicalID: 2, CanonicalName: "gpt-6.1-terra", Tags: []string{"code"}, SuccessRate: 0.92},
			// 对照组用的**表内**模型（standard_iq 有行）。
			{CredentialID: 3, CanonicalID: 3, CanonicalName: "claude-sonnet-4-5", Tags: []string{"code"}, SuccessRate: 0.99},
			{CredentialID: 4, CanonicalID: 4, CanonicalName: "claude-opus-4-8", Tags: []string{"code"}, SuccessRate: 0.95},
		},
		lastRefresh: time.Now(),
	}
	decider := NewDecider(&v2TestClassifier{task: TaskCode}, nil, idx, NewMemoryProfileStore())

	// ★ 原模型在表里 ⇒ 正常给出备选（对照组，防止将来把闸改成一刀切拒绝
	//   而无人发现）。
	got, err := decider.RecommendModelAlternatives(context.Background(), ModelAlternativeRequest{
		Task: TaskCode, Profile: ProfileSmart, InitialModel: "claude-sonnet-4-5",
	})
	if err != nil {
		t.Fatalf("control case (initial model inside the IQ table) must yield alternatives: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("control case must yield at least one alternative model")
	}
	for _, m := range got {
		if m == "glm-5.3-flash" || m == "gpt-6.1-terra" {
			t.Fatalf("table-external models must never appear as alternatives: %v", got)
		}
	}

	// ★ 原模型在表外 ⇒ fail-open，以 IQ=0 处理，返回所有表内备选
	//   （不再因参考表快照滞后而导致会话终止）。
	got2, err := decider.RecommendModelAlternatives(context.Background(), ModelAlternativeRequest{
		Task: TaskCode, Profile: ProfileSmart, InitialModel: "glm-5.3-flash",
	})
	if err != nil {
		t.Fatalf("fail-open case (initial model outside IQ table) must yield alternatives: %v", err)
	}
	if len(got2) == 0 {
		t.Fatal("fail-open case must yield at least one alternative model")
	}
	// Verify alternatives are only table-internal models (IQ known)
	for _, m := range got2 {
		if m == "glm-5.3-flash" || m == "gpt-6.1-terra" {
			t.Fatalf("table-external models must never appear as alternatives: %v", got2)
		}
	}
}
