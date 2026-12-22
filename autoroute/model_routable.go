package autoroute

// model_routable.go — 「某个模型当前是否还可路由」的对外探针。
//
// 2026-12-22（L461／第 330 轮「路由记忆与回切」轮新增）。
//
// 为什么需要它：auto 会话命中**会话意图缓存**时，Decision 里既没有
// CandidatesTopN 也没有 ReselectCandidates（autoroute/decision.go 的缓存
// 命中分支只回填 ChosenModel/ChosenCredentialID）。⇒ 「原模型是否已经恢复」
// 这道判断**不能**只看决策对象，否则在生产里（会话缓存命中是常态）永远
// 判不出「已恢复」⇒ 回切永远不发生。
//
// 判据与决策路径同源：索引里的候选经过**同一套实时可用性过滤**
//（credential 可用态 / 配额态 / 熔断 / 绑定可用位 / 节点探针），不可路由
// 的候选（UnavailableReason != ""）不计入。

import "context"

// ModelRoutableFunc overrides the model-routability probe.
//
// It is a test seam (same pattern as CachedChoiceValidator): production
// leaves it nil and the probe falls back to the live index.
type ModelRoutableFunc func(ctx context.Context, canonicalName string) bool

// ModelRoutable reports whether the canonical model currently has at least
// one routable candidate.
//
// Failure semantics are fail-open on "we don't know": a nil decider, a
// non-index accessor (test stub) or an empty name all answer false — the
// caller must not switch back to a model it cannot verify.
func (d *Decider) ModelRoutable(ctx context.Context, canonicalName string) bool {
	if d == nil || canonicalName == "" {
		return false
	}
	if d.ModelRoutableChecker != nil {
		return d.ModelRoutableChecker(ctx, canonicalName)
	}
	idx, ok := d.index.(*Index)
	if !ok || idx == nil {
		return false
	}
	return idx.HasRoutableModel(canonicalName)
}
