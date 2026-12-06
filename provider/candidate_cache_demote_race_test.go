package provider

// candidate_cache_demote_race_test.go —— 2026-12-06（L393 轮 · 读缓存与降级失效竞态轮）
//
// 本文件钉住「**末次兜底在末刻求值降级台账**」这条语义 ★ ⇒ ★ 关掉 L385 轮
// 登记的已知边界⑧⑩bis②（★ 「读缓存 vs 降级失效」竞态 ★）★。
//
// ★ 竞态的形状（★ L393 轮只读取证 ★）：★
//
//	末次兜底（serveStaleOnGenerationExhausted）的顺序是：
//	  ① **快照**条目（candCache → candReserve）★
//	  ② enrich（★ 可能要解密密钥 ⇒ **毫秒级** ★）★
//	  ③ 返回 ★
//
// ★ 而「降级失效」发生在 ① 与 ③ 之间时 ★ ⇒ ★ 那次降级**不在快照里** ★
// ⇒ ★ 兜底会 serve 一条「含刚被降级凭据」的旧计划 ★。
//
// ★ L385 轮的**条目级排除集**（★ 排除集在**降级那一刻**写进条目 ★）★
// ⇒ ★ **结构上**关不掉这个窗口 ★（★ 快照早于降级 ⇒ 快照里没有排除 ★）★。
//
// ★ 本轮的机制（★ 取代条目级排除集 ★）：★
//
//	① **客户端级降级台账** `Client.candDemoted`（★ 凭据 → 它**被降级**的时刻 ★）★
//	② **条目构建时刻** `cacheEntry.createdAt` ★
//	③ **末刻求值**：★ ③ 之前**每次 serve 都重新读台账** ★
//
// ★ 判据＝「台账时刻 > 条目构建时刻 ⇒ 剔除该凭据」★ ⇒ ★ 晚到的降级**看得见** ★
// ⇒ ★ 窗口收窄到「读台账 → 返回」（★ 纳秒级 ★）★。
//
// ★ 本文件五条守卫 ★：
//
//	N1 ★ 晚到的降级**看得见**（★ 核心回归守卫 ★）：★ 用测试缝
//	   （candidateServeSnapshotHook）★ 在「快照之后、末刻过滤之前」落一次降级
//	   ⇒ ★ 断言被降级的凭据**不**被 serve ★ ⇒ ★ 这条守卫**能区分新旧机制**
//	   （★ 旧机制下快照里没有排除 ⇒ 它会翻红 ★）★。
//	N2 ★ 计划**构建于降级之后** ⇒ ★ **不**剔除（★ 不制造「假排除」 ★）★。
//	N3 ★ 台账**有界**：★ 窗口（TTL+grace）之外的降级被剪掉 ★。
//	N4 ★ **中性**失效**不写**台账（★ 方向未知 ⇒ 不猜 ★）★。
//	N5 ★ 降级**推进候选代次** ⇒ ★ 命中路径（★ enrich 之后复查代次 ★）
//	   **自己**丢弃旧计划 ⇒ ★ 命中路径**不需要**挂排除集（★ 零热路径成本 ★）★。

import (
	"context"
	"testing"
	"time"
)

// TestCandidateStaleFallbackSeesLateDemotion 钉 N1（★ 本轮的核心回归守卫 ★）：
// 降级落在「**快照之后、末刻过滤之前**」⇒ ★ 末次兜底**不得** serve 那个
// 刚被降级的凭据 ★。
//
// ★ 为什么它**能区分新旧机制**（★ 这是它作为回归守卫的价值 ★）：★
// L385 轮的排除集在**降级那一刻**写进条目 ⇒ ★ 降级若落在快照之后 ⇒ ★
// 快照里的排除集是**空的** ⇒ ★ 旧机制会 serve 出被降级的凭据 ⇒ ★ 本守卫
// 在旧机制下**必然翻红** ★ ⇒ ★ 它不是「改了又改回来也能过」的摆设 ★。
//
// ★ 而本轮机制（★ 末刻读**客户端级降级台账** ★）★ ⇒ ★ 末刻那次读**看得见**
// ★ 晚到的降级 ⇒ ★ 被降级的凭据在返回前被剔除 ★。
func TestCandidateStaleFallbackSeesLateDemotion(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			// createdAt 明确早于降级时刻 ⇒ ★ 「这条计划是降级**之前**构建的」★。
			"model": {
				value:     planWithCredentialIDs(1, 2),
				expires:   time.Now().Add(time.Minute),
				createdAt: time.Now().Add(-time.Minute),
			},
		},
		candDemoted: map[int]time.Time{},
	}

	hookFired := false
	client.candidateServeSnapshotHook = func() {
		hookFired = true
		// ★ 降级落在「读完条目」与「末刻过滤」之间 ★ ⇒ ★ 快照里没有它 ★。
		client.invalidateCandidateCacheLocalMode(1, true)
	}

	cands, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated)
	if !hookFired {
		t.Fatal("the snapshot hook did not fire (the test seam must run between the snapshot and the last-moment filter)")
	}

	client.mu.RLock()
	_, inLedger := client.candDemoted[1]
	client.mu.RUnlock()
	if !inLedger {
		t.Fatal("the late demotion must reach the demotion ledger (the ledger is what the last-moment filter reads)")
	}

	if !ok {
		t.Fatal("stale fallback must still serve the surviving candidate")
	}
	ids := candidateCredentialIDs(cands)
	if len(ids) != 1 || ids[0] != 2 {
		t.Fatalf("served credential ids = %v, want [2] (a demotion that lands after the snapshot must still be seen at the last moment)", ids)
	}
}

// TestCandidateStaleFallbackKeepsPlanBuiltAfterDemotion 钉 N2：★ 计划**构建于
// 降级之后** ⇒ ★ **不**剔除那个凭据 ★ ⇒ ★ **不制造「假排除」** ★。
//
// ★ 为什么这条侧必须有（★ 量具层教训 ★）：★ 判据若写成「被降级过就一律剔除」
// ★ ⇒ ★ 一个**已经恢复**的凭据（★ 探针恢复、密钥轮换 ★）会被**永久**挡在
// ★ 兜底之外 ⇒ ★ 单候选计划的兜底失效 ⇒ ★ **500 回归** ★。
//
// ★ 而「计划构建于降级之后」⇒ ★ 它**读到的就是降级后的世界** ★ ⇒ ★ 计划里
// ★ 还有那个凭据 ⇒ ★ 说明世界已经变了（★ 凭据被恢复 ★）⇒ ★ 不该再挡它 ★。
func TestCandidateStaleFallbackKeepsPlanBuiltAfterDemotion(t *testing.T) {
	client := &Client{
		candCache:   map[string]cacheEntry[*resolveResponse]{},
		candDemoted: map[int]time.Time{},
	}

	// 先降级凭据 1（★ 缓存里没有它 ⇒ 只是把它记进台账 ★）。
	client.invalidateCandidateCacheLocalMode(1, true)

	client.mu.RLock()
	demotedAt := client.candDemoted[1]
	client.mu.RUnlock()
	if demotedAt.IsZero() {
		t.Fatal("the demotion must be recorded in the ledger")
	}

	// 一条**晚于**降级构建的计划（★ 读到的就是降级后的世界 ★）。
	client.mu.Lock()
	client.candCache["model"] = cacheEntry[*resolveResponse]{
		value:     planWithCredentialIDs(1),
		expires:   time.Now().Add(time.Minute),
		createdAt: demotedAt.Add(time.Second),
	}
	client.mu.Unlock()

	cands, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated)
	if !ok {
		t.Fatal("stale fallback must serve a plan that was built after the demotion")
	}
	ids := candidateCredentialIDs(cands)
	if len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("served credential ids = %v, want [1] (a plan built after the demotion must not be excluded)", ids)
	}
}

// TestCandidateDemotionLedgerIsPrunedOutsideWindow 钉 N3：★ 台账**有界** ——
// 窗口（★ candidateCacheTTL + candidateCacheStaleGrace ★）之外的降级被**剪掉**
// ★ ⇒ ★ 台账不会随时间无限增长 ★。
//
// ★ 剪枝**不会**漏掉任何还能被 serve 的条目（★ 这是剪枝口径的依据 ★）：★
// 一条计划的可 serve 窗口是「**构建时刻 + TTL + grace**」★ ⇒ ★ 若某次降级
// ★ 已被剪掉（★ 距今 > TTL + grace ★）⇒ ★ 那时**任何**比它更早的计划都早已
// ★ 过期 ⇒ ★ 剪掉它**不影响**任何还活着的条目 ★。
func TestCandidateDemotionLedgerIsPrunedOutsideWindow(t *testing.T) {
	client := &Client{
		candCache:   map[string]cacheEntry[*resolveResponse]{},
		candDemoted: map[int]time.Time{},
	}

	// 一条**远超**窗口的旧降级（★ 手工塞进台账 ★）。
	client.candDemoted[99] = time.Now().Add(-2 * (candidateCacheTTL + candidateCacheStaleGrace))

	// 一次新的降级 ⇒ ★ 顺带剪枝 ★。
	client.invalidateCandidateCacheLocalMode(1, true)

	client.mu.RLock()
	_, stillThere := client.candDemoted[99]
	_, fresh := client.candDemoted[1]
	client.mu.RUnlock()
	if stillThere {
		t.Fatal("a demotion older than the TTL+grace window must be pruned from the ledger")
	}
	if !fresh {
		t.Fatal("the fresh demotion must stay in the ledger")
	}
}

// TestCandidatePlainInvalidationLeavesDemotionLedgerEmpty 钉 N4：★ **中性**
// 失效（★ 凭据的判定变了、★ 但方向未知 ★）**不写**台账 ★。
//
// ★ 为什么重要：★ 方向未知的中性失效**大量存在**（★ 探针的混合方向回调、
// ★ 密钥轮换、路由参数变更、凭据恢复扫描 ★）⇒ ★ 若让它们也记台账 ⇒ ★
// 「假排除」立刻回来（★ 一次轮换就让单候选计划的兜底失效 ⇒ ★ **500 回归** ★）★。
func TestCandidatePlainInvalidationLeavesDemotionLedgerEmpty(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(1), expires: time.Now().Add(time.Minute)},
		},
		candDemoted: map[int]time.Time{},
	}

	if deleted := client.invalidateCandidateCacheLocal(1); deleted != 1 {
		t.Fatalf("plain invalidation deleted %d entries, want 1", deleted)
	}

	client.mu.RLock()
	size := len(client.candDemoted)
	client.mu.RUnlock()
	if size != 0 {
		t.Fatalf("demotion ledger size = %d, want 0 (a plain invalidation is direction-neutral)", size)
	}
}

// TestCandidateDemotionAdvancesGenerationSoHitPathDropsStalePlan 钉 N5：★
// 降级**推进候选代次** ★ ⇒ ★ 命中路径（★ getCandidates 的命中分支在 enrich
// ★ **之后**复查代次 ★）**自己**丢弃那条旧计划 ⇒ ★ 命中路径**不需要**挂
// 排除集（★ 零热路径成本 ★）★。
//
// ★ 这是本轮**只读**取证得到的结论（★ E1 ★）★ ⇒ ★ 现在把它钉成守卫 ★
// ⇒ ★ 哪天有人把命中分支的代次复查删掉 ⇒ ★ 本守卫会提醒复核 ★。
func TestCandidateDemotionAdvancesGenerationSoHitPathDropsStalePlan(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(1), expires: time.Now().Add(time.Minute)},
		},
		candDemoted: map[int]time.Time{},
	}

	client.mu.RLock()
	before := client.candGeneration
	client.mu.RUnlock()

	client.invalidateCandidateCacheLocalMode(1, true)

	client.mu.RLock()
	after := client.candGeneration
	client.mu.RUnlock()
	if after <= before {
		t.Fatalf("candidate generation = %d, want > %d (the hit path re-checks the generation after enrich, so a demotion must advance it)", after, before)
	}
}
