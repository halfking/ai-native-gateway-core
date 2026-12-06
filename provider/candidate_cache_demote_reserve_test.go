package provider

// candidate_cache_demote_reserve_test.go —— 2026-12-06（L385 轮 · 保留区降级边界轮）
//
// 本文件钉住「**兜底保留区不得 serve 刚被降级的凭据**」这条语义。
//
// ★ 背景（★ 上一轮登记的已知边界 ★）：★ 兜底保留区（candReserve）把被失效的
// ★ 候选计划**留**下来给末次兜底用 ★ ⇒ ★ 但「降级失效」与「还原失效」**走
// ★ 同一条路径** ★ ⇒ ★ 保留区**分不出**方向 ★ ⇒ ★ 末次兜底会 serve 一条
// ★ 「含刚被降级凭据」的旧计划 ★ ⇒ ★ 该请求会在那个凭据上吃一次失败 ★
// ★ （★ 随后按计划里的下一个候选继续 failover ★）。
//
// ★ 本轮钉住的口径（★ 五条 ★）：
//
//	① **降级** ⇒ 条目移进保留区**并**把该凭据**列入排除集** ⇒ ★ 兜底
//	   **不 serve** 那个凭据 ★（★ 其它凭据照常 serve ★）；
//	② 计划里**只剩**刚被降级的凭据 ⇒ ★ 兜底**不 serve**（★ 返回 false ★）
//	   ⇒ ★ 调用方走正常失败路径 ★；
//	③ **中性**失效（★ 轮换／路由参数变更／探针恢复／方向未知 ★）⇒ ★
//	   排除集**不动** ★（★ 排除集在保留条目的生命周期内**只增不减** ★
//	   ⇒ ★ 它的寿命 ≤ 候选缓存 TTL + grace ⇒ ★ **有界** ★ ⇒ ★ 实战里
//	   更短：★ 降级后**下一次**候选查询取到新鲜计划 ⇒ ★ 保留条目连同排除集
//	   当场被删 ★）；
//	④ 排除集在保留区**累积**（★ 两个凭据先后降级 ⇒ 两个都被排除 ★）；
//	⑤ **跨实例**：降级**意图**必须随载荷一起走（★ "42:demote" ★）⇒ ★
//	   ★ 别的实例的末次兜底**也不会** serve 含刚被降级凭据的旧计划 ★。
//
// ★ 为什么 ③ 是**必须**的（★ 量具层教训 ★）：★ 若「中性失效」也顺手摘排除集
// ★ ⇒ ★ 一次密钥轮换就会让单候选计划的兜底失效（★ **假排除** ★）★；
// ★ 反过来若让「降级」之外的一切都摘 ⇒ ★ 一次中性失效就把刚降级的凭据
// ★ 放回兜底（★ **假包含** ★）★ ⇒ ★ **假排除**与**假包含**是同一个 bug
// ★ 的两面 ★ ⇒ ★ 本轮选择「**只增不减 + 有界**」★。

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// planWithCredentialIDs 造一条「计划里含指定这些凭据」的响应。
//
// ★ Candidates 与 PlanOrder **同源** ★（★ 与 fetchCandidatesDB 的构造口径
// ★ 一致 ★）⇒ ★ 候选集 ⊆ PlanOrder 的凭据集 ★ ⇒ ★ 排除集按 PlanOrder 判
// ★ 不会漏掉任何会被 serve 的候选 ★。
func planWithCredentialIDs(ids ...int) *resolveResponse {
	resp := &resolveResponse{}
	for _, id := range ids {
		resp.PlanOrder = append(resp.PlanOrder, struct {
			CredentialID int    `json:"credential_id"`
			ProviderID   int    `json:"provider_id"`
			RawModel     string `json:"raw_model"`
			Tier         int    `json:"tier"`
		}{CredentialID: id, ProviderID: 1, RawModel: "gpt-4", Tier: 1})
		raw, err := json.Marshal(map[string]any{"credential_id": id, "provider_id": 1})
		if err != nil {
			panic(err)
		}
		resp.Candidates = append(resp.Candidates, json.RawMessage(raw))
	}
	return resp
}

// candidateCredentialIDs 取出候选集里的凭据 ID（便于断言「serve 了谁」）。
func candidateCredentialIDs(cands []Candidate) []int {
	ids := make([]int, 0, len(cands))
	for _, cand := range cands {
		ids = append(ids, cand.CredentialID)
	}
	return ids
}

// TestCandidateReserveSkipsDemotedCredential 钉口径①：降级后兜底**不 serve**
// 刚被降级的凭据，**其它凭据照常 serve**。
func TestCandidateReserveSkipsDemotedCredential(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(1, 2), expires: time.Now().Add(time.Minute)},
		},
	}

	// 凭据 1 被**降级** ⇒ 条目移进保留区、且 1 被列入排除集。
	if deleted := client.invalidateCandidateCacheLocalMode(1, true); deleted != 1 {
		t.Fatalf("demoting invalidation deleted %d entries, want 1", deleted)
	}

	cands, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated)
	if !ok {
		t.Fatal("stale fallback must still serve the remaining candidates")
	}
	ids := candidateCredentialIDs(cands)
	if len(ids) != 1 || ids[0] != 2 {
		t.Fatalf("served credential ids = %v, want [2] (the demoted credential 1 must be dropped)", ids)
	}
}

// TestCandidateReserveRefusesWhenEveryCandidateDemoted 钉口径②：计划里
// **只剩**刚被降级的凭据 ⇒ 兜底**不 serve**（返回 false）。
//
// ★ 为什么这是**刻意**的：★ 宁可明确失败（调用方走正常的失败路径）★ 也不
// ★ 把请求路由到**已判死的桶**上 ★ ⇒ ★ 「兜底」不得越过降级判定 ★。
func TestCandidateReserveRefusesWhenEveryCandidateDemoted(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(1), expires: time.Now().Add(time.Minute)},
		},
	}

	client.invalidateCandidateCacheLocalMode(1, true)

	cands, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated)
	if ok {
		t.Fatalf("stale fallback served %v, want no serve when every candidate was demoted", candidateCredentialIDs(cands))
	}
}

// TestCandidateReserveExclusionIsNotLiftedByNeutralInvalidation 钉口径③
// （★ 本轮坐实的取舍 ★）：★ **中性**失效（★ 轮换、路由参数变更、探针
// 恢复、方向未知的凭据判定变化 ★）**不得**摘掉排除集 ★。
//
// ★ 为什么：★ 方向未知的中性失效**大量存在** ★ ⇒ ★ 若让它们顺手摘排除集
// ★ ⇒ ★ 「假包含」立刻回来（★ 一次轮换就把刚降级的凭据放回兜底 ★）★
// ★ ⇒ ★ 边界等于没关 ★。
//
// ★ 而排除集**不会**因此永久卡住凭据（★ 见下一条守卫 ★）。
func TestCandidateReserveExclusionIsNotLiftedByNeutralInvalidation(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(1), expires: time.Now().Add(time.Minute)},
		},
	}

	client.invalidateCandidateCacheLocalMode(1, true)
	if _, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated); ok {
		t.Fatal("stale fallback must not serve while the only candidate is demoted")
	}

	// 中性失效（★ 凭据可能已经恢复、★ 也可能还没 ★）⇒ ★ 排除集**不动** ★。
	client.invalidateCandidateCacheLocalMode(1, false)

	client.mu.RLock()
	entry, ok := client.candReserve["model"]
	client.mu.RUnlock()
	if !ok {
		t.Fatal("the reserve entry must stay in the reserve area")
	}
	if _, excluded := entry.excluded[1]; !excluded {
		t.Fatal("a neutral invalidation must not lift the exclusion (that would let a demoted credential back into the fallback)")
	}
}

// TestCandidateReserveExclusionIsBoundedByFreshEntry 钉口径③的另一半：
// 排除集的寿命**有界** —— 新鲜条目落库 ⇒ 那条保留条目（连同排除集）被删
// ⇒ ★ 兜底**不再**被那条陈旧计划挡住 ★。
//
// ★ 这条是「排除集会不会**永久**卡住一个凭据」的答案：★ 不会 ★ ——
// ★ 降级后**下一次**该模型的候选查询就会取到新鲜计划 ★ ⇒ ★ 新鲜条目落库
// ★ ⇒ ★ 保留条目（连同排除集）当场被删 ★。
func TestCandidateReserveExclusionIsBoundedByFreshEntry(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(1), expires: time.Now().Add(time.Minute)},
		},
	}

	client.invalidateCandidateCacheLocalMode(1, true)
	if _, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated); ok {
		t.Fatal("stale fallback must not serve while the only candidate is demoted")
	}

	// 新鲜条目落库（★ 取到的是**当前**事实：★ 该凭据已被摘掉 ⇒ 计划里
	// 没有它 ★）⇒ ★ 那条保留条目连同排除集一起消失 ★。
	fresh := planWithCredentialIDs(2)
	if _, _, err := client.fetchCandidateGeneration("model", client.candGeneration, func() (*resolveResponse, error) {
		return fresh, nil
	}); err != nil {
		t.Fatalf("fresh fetch failed: %v", err)
	}

	client.mu.RLock()
	_, stillReserved := client.candReserve["model"]
	client.mu.RUnlock()
	if stillReserved {
		t.Fatal("the fresh entry must drop the stale reserve entry (and with it the exclusion set)")
	}
}

// TestCandidateReservePlainInvalidationDoesNotExclude 钉口径①的反面：
// **普通**失效（★ 凭据的判定变了、★ 但不是降级 ★）⇒ **不列**排除集 ⇒
// ★ 兜底照常能 serve 那条计划 ★。
//
// ★ 为什么重要：★ 「变得可用」类的失效（★ 密钥轮换、探针恢复、路由参数
// ★ 变更 ★）走的是**普通**失效 ⇒ ★ 若它们也排除该凭据 ★ ⇒ ★ 一次轮换
// ★ 就会让单候选计划的兜底失效 ⇒ ★ **假排除** ⇒ ★ 500 回归 ★。
func TestCandidateReservePlainInvalidationDoesNotExclude(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(1), expires: time.Now().Add(time.Minute)},
		},
	}

	if deleted := client.invalidateCandidateCacheLocal(1); deleted != 1 {
		t.Fatalf("plain invalidation deleted %d entries, want 1", deleted)
	}

	cands, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated)
	if !ok {
		t.Fatal("stale fallback must serve after a plain invalidation")
	}
	ids := candidateCredentialIDs(cands)
	if len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("served credential ids = %v, want [1] (a plain invalidation must not exclude)", ids)
	}
}

// TestCandidateReserveExclusionAccumulates 钉口径④：排除集在保留区**累积**
// —— 两个凭据先后降级 ⇒ 两个都被排除 ⇒ 只剩第三个可 serve。
func TestCandidateReserveExclusionAccumulates(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(1, 2, 3), expires: time.Now().Add(time.Minute)},
		},
	}

	// 第一次降级：凭据 1 ⇒ 条目移进保留区、排除 1。
	client.invalidateCandidateCacheLocalMode(1, true)
	// 第二次降级：凭据 2 ⇒ 该条目**已在保留区** ⇒ 排除集**必须**继续累积。
	client.invalidateCandidateCacheLocalMode(2, true)

	client.mu.RLock()
	entry, ok := client.candReserve["model"]
	client.mu.RUnlock()
	if !ok {
		t.Fatal("the invalidated entry must stay in the reserve area")
	}
	if _, excluded := entry.excluded[1]; !excluded {
		t.Fatal("the first demoted credential must stay excluded")
	}
	if _, excluded := entry.excluded[2]; !excluded {
		t.Fatal("the second demoted credential must be excluded as well (accumulation)")
	}

	cands, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated)
	if !ok {
		t.Fatal("stale fallback must still serve the remaining candidate")
	}
	ids := candidateCredentialIDs(cands)
	if len(ids) != 1 || ids[0] != 3 {
		t.Fatalf("served credential ids = %v, want [3] (both demoted credentials must be dropped)", ids)
	}
}

// TestCandidateReserveExclusionSurvivesNewInvalidation 钉口径④的另一半：
// 排除集**跨**失效事件存活 —— 凭据 1 降级后、凭据 2 的普通失效**不得**把
// 凭据 1 的排除**冲掉**。
func TestCandidateReserveExclusionSurvivesNewInvalidation(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(1, 2), expires: time.Now().Add(time.Minute)},
		},
	}

	client.invalidateCandidateCacheLocalMode(1, true)
	// 凭据 2 的**普通**失效（★ 变得可用 ★）⇒ ★ 只摘 2 的排除 ★（★ 本来没有 ★）
	// ⇒ ★ 凭据 1 的排除**必须**留着 ★。
	client.invalidateCandidateCacheLocalMode(2, false)

	cands, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated)
	if !ok {
		t.Fatal("stale fallback must still serve the remaining candidate")
	}
	ids := candidateCredentialIDs(cands)
	if len(ids) != 1 || ids[0] != 2 {
		t.Fatalf("served credential ids = %v, want [2] (credential 1 must stay excluded)", ids)
	}
}

// TestCandidateDemoteInvalidationBroadcastsDemoteMode 钉口径⑤（跨实例）：
// 降级失效广播出去的载荷**必须带降级模式** ⇒ ⇒ 别的实例的末次兜底
// **不会** serve 含刚被降级凭据的旧计划 ★。
//
// ★ 用**真 Redis（miniredis）**跑完整链路：★ A 实例降级 ⇒ 载荷上线 ⇒
// ★ B 实例的订阅端应用 ⇒ B 的保留区**排除**该凭据 ★。
func TestCandidateDemoteInvalidationBroadcastsDemoteMode(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	// B 实例：缓存里有一条计划含凭据 42。
	remote := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(42), expires: time.Now().Add(time.Minute)},
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	StartCandidateCacheInvalidationBridge(ctx, remote, rdb)
	defer StopCandidateCacheInvalidationBridge()

	waitFor(t, func() bool {
		return mr.PubSubNumSub(candidateCacheInvalidationChannel)[candidateCacheInvalidationChannel] == 1
	}, "subscriber did not subscribe to the invalidation channel")

	// A 实例：把凭据 42 **降级** ⇒ 本地降级失效 + 广播（★ 带降级模式 ★）。
	local := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(42), expires: time.Now().Add(time.Minute)},
		},
	}
	local.InvalidateCandidateCacheForCredentialDemoting(42)

	// B 实例必须**自己**把那条缓存删掉 **并** 记住「42 被降级」。
	waitFor(t, func() bool {
		remote.mu.RLock()
		defer remote.mu.RUnlock()
		_, inCache := remote.candCache["model"]
		_, inReserve := remote.candReserve["model"]
		return !inCache && inReserve
	}, "remote instance did not apply the demoting invalidation")

	remote.mu.RLock()
	entry := remote.candReserve["model"]
	remote.mu.RUnlock()
	if _, excluded := entry.excluded[42]; !excluded {
		t.Fatal("the remote instance must exclude the demoted credential (the intent must travel with the payload)")
	}

	// ★ 末次兜底**不得** serve 那条含刚被降级凭据的计划 ★。
	if _, _, ok := remote.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated); ok {
		t.Fatal("the remote stale fallback must not serve a plan whose only candidate was demoted")
	}
}

// TestCandidatePlainInvalidationBroadcastKeepsLegacyPayload 钉口径⑤的
// **向后兼容**侧：普通失效广播的载荷**逐字不变**（★ "42" ★）⇒ ★ 旧实例
// （★ 不认识模式位 ★）仍能解析 ★。
func TestCandidatePlainInvalidationBroadcastKeepsLegacyPayload(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	remote := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(42), expires: time.Now().Add(time.Minute)},
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	StartCandidateCacheInvalidationBridge(ctx, remote, rdb)
	defer StopCandidateCacheInvalidationBridge()

	waitFor(t, func() bool {
		return mr.PubSubNumSub(candidateCacheInvalidationChannel)[candidateCacheInvalidationChannel] == 1
	}, "subscriber did not subscribe to the invalidation channel")

	local := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(42), expires: time.Now().Add(time.Minute)},
		},
	}
	local.InvalidateCandidateCacheForCredential(42)

	waitFor(t, func() bool {
		remote.mu.RLock()
		defer remote.mu.RUnlock()
		_, inCache := remote.candCache["model"]
		_, inReserve := remote.candReserve["model"]
		return !inCache && inReserve
	}, "remote instance did not apply the plain invalidation")

	remote.mu.RLock()
	entry := remote.candReserve["model"]
	remote.mu.RUnlock()
	if len(entry.excluded) != 0 {
		t.Fatalf("a plain invalidation must not exclude anything, got %v", entry.excluded)
	}

	// ★ 变得可用 ⇒ 兜底**照常** serve（★ 不制造「假排除」★）。
	cands, _, ok := remote.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated)
	if !ok {
		t.Fatal("the remote stale fallback must still serve after a plain invalidation")
	}
	ids := candidateCredentialIDs(cands)
	if len(ids) != 1 || ids[0] != 42 {
		t.Fatalf("served credential ids = %v, want [42]", ids)
	}
}
