package dispatch

// node_attempt_budget_test.go — 2026-12-22（审计轮 · F2/F3 回归面）。
//
// ★ 被钉住的产品口径（2026-12-22 用户口径）：
//   「每个节点重试一次（相当于请求 2 次），一直不成功就把所有可用的节点都
//    试过，直至完成一个循环或者成功；重试间隔 ≥5 秒。」
//
// ★ 本文件钉的是「节点 = 凭据」这一粒度：生产上同一凭据可同时服务多个
//   raw model（211：凭据 42 ⇒ MiniMax-M3.1-Flash + MiniMax-M3.1-Flash-Preview），
//   候选级预算会让同一节点被请求 4 次 ⇒ 与口径不符。
//
// 覆盖三条不变量：
//   ① 节点级预算：任一凭据（含其全部 raw model）的上游请求数 ≤ 2；
//   ② 瞬态失败：节点的第 2 次请求仍然是**同一个 raw model**（原样重试）；
//   ③ 空答案（answerless）失败：节点的第 2 次请求改投**同节点的兄弟 raw
//      model**（重复同一个必然失败的空答案调用是纯浪费）。

import (
	"context"
	"errors"
	"testing"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// twoRawModelCred builds the 211 shape: one credential serving two raw models.
func twoRawModelCred(id int) (flash CredentialRef, preview CredentialRef) {
	flash = CredentialRef{ProviderID: 14, CredentialID: id, Vendor: "minimax",
		RawModel: "MiniMax-M3.1-Flash", BindingModel: "MiniMax-M3.1-Flash",
		ConcurrencyMode: ModeConcurrency, ConcurrencyLimit: 5}
	preview = CredentialRef{ProviderID: 14, CredentialID: id, Vendor: "minimax",
		RawModel: "MiniMax-M3.1-Flash-Preview", BindingModel: "MiniMax-M3.1-Flash-Preview",
		ConcurrencyMode: ModeConcurrency, ConcurrencyLimit: 5}
	return flash, preview
}

func transientOutcome() ForwardOutcome {
	return ForwardOutcome{Err: errors.New("upstream 503"), ErrorKind: string(errorsx.KindTransient), HTTPStatus: 503}
}

func answerlessOutcomeFor() ForwardOutcome {
	return ForwardOutcome{
		Err:                errors.New("stream_interrupted: openai_empty_response"),
		ErrorKind:          string(errorsx.KindEmptyResponse),
		AnswerlessTerminal: true,
	}
}

// TestNodeBudgetCapsCredentialAcrossRawModels 节点级预算：同一凭据的 2 个
// raw model 合计最多 2 次上游请求 —— 瞬态失败后第 2 次仍是同一个 raw model，
// 再失败即整节点退出路由面（不再回到兄弟 raw model 上补刀）。
func TestNodeBudgetCapsCredentialAcrossRawModels(t *testing.T) {
	flash, preview := twoRawModelCred(42)
	other := cred(7, ModeConcurrency, 5)

	calls := map[string]int{}
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {flash, preview, other}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
		calls[c.RawModel]++
		if c.CredentialID == 42 {
			return transientOutcome()
		}
		return ForwardOutcome{}
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("node-budget", "t", "m", context.Background(), nil)
	qr.AllowProviderChange = true
	res, err := p.Submit(context.Background(), qr)
	if err != nil {
		t.Fatalf("expected the sibling credential to serve, got err: %v", err)
	}
	if res != "ok:cred7:call1" {
		t.Fatalf("res = %v, want ok:cred7:call1", res)
	}
	if calls[flash.RawModel] != 2 {
		t.Fatalf("flash calls = %d, want 2 (initial + one same-node retry)", calls[flash.RawModel])
	}
	if calls[preview.RawModel] != 0 {
		t.Fatalf("preview calls = %d, want 0 (the node's budget was already spent)", calls[preview.RawModel])
	}
	if calls[other.RawModel] != 1 {
		t.Fatalf("other calls = %d, want 1", calls[other.RawModel])
	}
	if got := qr.credAttemptCount(42); got != 2 {
		t.Fatalf("credential 42 attempts = %d, want 2 (node budget)", got)
	}
}

// TestAnswerlessSpendsNodeBudgetOnSiblingRawModel 空答案形态：节点的第 2 次
// 请求改投同节点的兄弟 raw model（不重复那个必然再失败的调用），节点总次数
// 仍然是 2 次。
func TestAnswerlessSpendsNodeBudgetOnSiblingRawModel(t *testing.T) {
	flash, preview := twoRawModelCred(42)
	other := cred(7, ModeConcurrency, 5)

	calls := map[string]int{}
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {flash, preview, other}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
		calls[c.RawModel]++
		if c.RawModel == flash.RawModel {
			return answerlessOutcomeFor()
		}
		return ForwardOutcome{}
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("answerless-sibling", "t", "m", context.Background(), nil)
	qr.AllowProviderChange = true
	res, err := p.Submit(context.Background(), qr)
	if err != nil {
		t.Fatalf("expected the sibling raw model to answer, got err: %v", err)
	}
	if res != "ok:cred42:call2" {
		t.Fatalf("res = %v, want ok:cred42:call2", res)
	}
	if calls[flash.RawModel] != 1 {
		t.Fatalf("flash calls = %d, want 1 (no repeated answerless call)", calls[flash.RawModel])
	}
	if calls[preview.RawModel] != 1 {
		t.Fatalf("preview calls = %d, want 1 (the node's second attempt)", calls[preview.RawModel])
	}
	if calls[other.RawModel] != 0 {
		t.Fatalf("other credential must not be touched, calls = %d", calls[other.RawModel])
	}
}

// TestAnswerlessBothRawModelsFailThenSwitch 空答案在同节点的两个 raw model
// 上都失败 ⇒ 节点预算用满 ⇒ 切到下一个凭据；节点总请求数仍是 2 次。
func TestAnswerlessBothRawModelsFailThenSwitch(t *testing.T) {
	flash, preview := twoRawModelCred(42)
	other := cred(7, ModeConcurrency, 5)

	calls := map[string]int{}
	f := &fakeDeps{
		refsByModel:  map[string][]CredentialRef{"m": {flash, preview, other}},
		forwardCalls: map[int]int{},
	}
	f.forwardFn = func(_ context.Context, _ *QueuedRequest, c CredentialRef) ForwardOutcome {
		calls[c.RawModel]++
		if c.CredentialID == 42 {
			return answerlessOutcomeFor()
		}
		return ForwardOutcome{}
	}
	p := f.pipeline()
	p.Start()
	defer p.Stop()

	qr := NewQueuedRequest("answerless-both", "t", "m", context.Background(), nil)
	qr.AllowProviderChange = true
	res, err := p.Submit(context.Background(), qr)
	if err != nil {
		t.Fatalf("expected the other credential to serve, got err: %v", err)
	}
	if res != "ok:cred7:call1" {
		t.Fatalf("res = %v, want ok:cred7:call1", res)
	}
	if calls[flash.RawModel] != 1 || calls[preview.RawModel] != 1 {
		t.Fatalf("calls = %v, want flash=1 preview=1 (node budget = 2)", calls)
	}
	if calls[other.RawModel] != 1 {
		t.Fatalf("other calls = %d, want 1", calls[other.RawModel])
	}
	if got := qr.credAttemptCount(42); got != 2 {
		t.Fatalf("credential 42 attempts = %d, want 2 (node budget)", got)
	}
}

// TestPlanAfterFailure_RefusesSameCredRetryWhenNodeBudgetSpent 规划层：节点
// 预算用满 ⇒ 不得再给同节点重试（哪怕中央策略还在说 retry）。
func TestPlanAfterFailure_RefusesSameCredRetryWhenNodeBudgetSpent(t *testing.T) {
	cfg := DefaultConfig()
	qr := planQR("node-budget-plan")
	qr.AllowProviderChange = true
	qr.setSelectedCredential(cred(42, ModeConcurrency, 5))

	out := transientOutcome()
	// 预算未用满 ⇒ 允许同节点重试。
	d := PlanAfterFailure(qr, out, cfg)
	if d.Action != NextActionRetrySameCred {
		t.Fatalf("with budget left = %+v, want %v", d, NextActionRetrySameCred)
	}
	// 预算用满 ⇒ 必须落空到兄弟切换。
	qr.recordCredAttempt(42)
	qr.recordCredAttempt(42)
	d = PlanAfterFailure(qr, out, cfg)
	if d.Action == NextActionRetrySameCred {
		t.Fatalf("with the node budget spent = %+v, must fall through to the sibling switch", d)
	}
}
