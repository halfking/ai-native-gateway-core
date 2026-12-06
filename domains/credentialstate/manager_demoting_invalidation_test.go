package credentialstate

// manager_demoting_invalidation_test.go —— 2026-12-06（L385 轮 · 保留区降级边界轮）
//
// 本文件钉住「**降级**」与「**中性**」两个失效出口**方向相反、不可混用**这条契约。
//
// ★ 为什么需要它（★ 事实依据 ★）：★ 兜底保留区（candReserve）要区分两件
// ★ 方向相反的事 ★ —— ★ 「凭据被判死」（★ 降级 ★ ⇒ ★ 兜底**不得** serve
// ★ 一条含它的旧计划 ★）与「凭据恢复」（★ 变得可用 ★ ⇒ ★ 兜底**照常**能用
// ★ 它 ★）★。
//
// ★ 本 manager 里有三处失效 ★：★ ① 永久失败 ⇒ 判死（★ **降级** ★）；
// ★ ② 连续失败进冷却（★ **降级** ★）；★ ③ 探针把 Available 从 false 翻成
// ★ true（★ **恢复** ★ ⇒ ★ 中性 ★）★。
//
// ★ 若三者都走**同一个**出口 ⇒ ★ 降级与恢复**分不出来** ★ ⇒ ★
// ★ 「假包含」（把刚判死的凭据放回兜底）与「假排除」（把刚恢复的凭据挡在
// ★ 兜底外）是同一个 bug 的两面 ★。
//
// ★ 而【★ 本文件钉的是**出口选择**本身 ★】：★ 降级臂**必须**走降级出口 ★
// ★（★ 未接线时回落普通出口 ⇒ ★ 保底「失效照旧发生」★）★。

import "testing"

// TestDemotingOutletPreferredOverNeutral 断言：降级通知**优先**走降级出口。
func TestDemotingOutletPreferredOverNeutral(t *testing.T) {
	m := &Manager{}
	neutral := 0
	demoting := 0
	m.SetInvalidateCandidateCache(func(int) { neutral++ })
	m.SetInvalidateCandidateCacheDemoting(func(int) { demoting++ })

	m.invalidateCandidateCacheDemotingForCredential(42)

	if demoting != 1 {
		t.Fatalf("demoting invalidations = %d, want 1", demoting)
	}
	if neutral != 0 {
		t.Fatalf("neutral invalidations = %d, want 0 (the degrade arm must not use the neutral outlet)", neutral)
	}
}

// TestDemotingOutletFallsBackToNeutral 断言：降级出口**没接线**时回落普通出口
// ⇒ ★ 失效**照旧发生**（★ 不因为新出口没装就让缓存不失效 ★）。
func TestDemotingOutletFallsBackToNeutral(t *testing.T) {
	m := &Manager{}
	neutral := 0
	m.SetInvalidateCandidateCache(func(int) { neutral++ })

	m.invalidateCandidateCacheDemotingForCredential(42)

	if neutral != 1 {
		t.Fatalf("neutral invalidations = %d, want 1 (the fallback must keep the invalidation alive)", neutral)
	}
}

// TestDemotingOutletNilManagerIsNoOp 断言：nil manager **不炸**。
func TestDemotingOutletNilManagerIsNoOp(t *testing.T) {
	var m *Manager
	m.invalidateCandidateCacheDemotingForCredential(42)
}
