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
// ★ ★★ 2026-12-06（L393 轮 · 读缓存与降级失效竞态轮）**机制已换** ★★：★
// 本文件原先钉的「**条目级排除集**」（★ 排除集随保留条目生灭 ★）★★ 已退役 ★★
// ★ ⇒ ★ 排除判据的权威换成「**客户端级降级台账**」（★ `Client.candDemoted` ★）
// ★ ＋ 「**条目构建时刻**」（★ `cacheEntry.createdAt` ★）★ ⇒ ★ 末次兜底在
// ★ **末刻**（★ enrich 之后、返回之前 ★）求值 ★ ⇒ ★ 晚到的降级**也看得见** ★。
//
// ★ 为什么条目级排除集**结构上**关不掉那个窗口（★ L393 轮坐实 ★）：★
// 排除集是**降级那一刻**写进条目的 ★ ⇒ ★ 末次兜底若在降级**之前**就把条目
// ★ **快照**走了 ⇒ ★ 那次降级**不在快照里** ⇒ ★ 兜底仍会 serve 含刚被降级
// ★ 凭据的旧计划 ★ ⇒ ★ 排除集**不是**这条边界的解法 ★。
//
// ★ 本文件钉住的口径（★ 五条 ★）：
//
//	① **降级** ⇒ 条目移进保留区**并**把该凭据**记进降级台账** ⇒ ★ 兜底
//	   **不 serve** 那个凭据 ★（★ 其它凭据照常 serve ★）；
//	② 计划里**只剩**刚被降级的凭据 ⇒ ★ 兜底**不 serve**（★ 返回 false ★）
//	   ⇒ ★ 调用方走正常失败路径 ★；
//	③ **中性**失效（★ 轮换／路由参数变更／探针恢复／方向未知 ★）⇒ ★
//	   台账**不动** ★（★ 台账在窗口内**只增不减** ★ ⇒ ★ 靠**时间窗剪枝**
//	   保证有界 ⇒ ★ 实战里更短：★ 降级后**下一次**候选查询取到新鲜计划 ⇒
//	   ★ 那条陈旧保留条目当场被删 ★）；
//	④ 台账**累积**（★ 两个凭据先后降级 ⇒ 两个都被排除 ★）；
//	⑤ **跨实例**：降级**意图**必须随载荷一起走（★ "42:demote" ★）⇒ ★
//	   ★ 别的实例的末次兜底**也不会** serve 含刚被降级凭据的旧计划 ★。
//
// ★ 为什么 ③ 是**必须**的（★ 量具层教训 ★）：★ 若「中性失效」也顺手摘台账
// ★ ⇒ ★ 一次密钥轮换就会让单候选计划的兜底失效（★ **假排除** ★）★；
// ★ 反过来若让「降级」之外的一切都摘 ⇒ ★ 一次中性失效就把刚降级的凭据
// ★ 放回兜底（★ **假包含** ★）★ ⇒ ★ **假排除**与**假包含**是同一个 bug
// ★ 的两面 ★ ⇒ ★ 本轮选择「**只增不减 + 有界**」★。
//
// ★ 「晚到的降级」那条（★ 降级落在兜底快照之后 ★）由 L393 轮的新守卫
// ★ （★ `provider/candidate_cache_demote_race_test.go` ★）单独立钉 ★。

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
// ★ 一致 ★）⇒ ★ 候选集 ⊆ PlanOrder 的凭据集 ★ ⇒ ★ 降级台账按 PlanOrder 判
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

	// 凭据 1 被**降级** ⇒ 条目移进保留区、且 1 被记进降级台账。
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
// 恢复、方向未知的凭据判定变化 ★）**不得**摘掉降级台账条目 ★。
//
// ★ 为什么：★ 方向未知的中性失效**大量存在** ★ ⇒ ★ 若让它们顺手摘台账
// ★ ⇒ ★ 「假包含」立刻回来（★ 一次轮换就把刚降级的凭据放回兜底 ★）★
// ★ ⇒ ★ 边界等于没关 ★。
//
// ★ 而台账**不会**因此永久卡住凭据（★ 见下一条守卫 ★）。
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

	// 中性失效（★ 凭据可能已经恢复、★ 也可能还没 ★）⇒ ★ 台账**不动** ★。
	client.invalidateCandidateCacheLocalMode(1, false)

	client.mu.RLock()
	_, inLedger := client.candDemoted[1]
	client.mu.RUnlock()
	if !inLedger {
		t.Fatal("a neutral invalidation must not lift the demotion ledger entry (that would let a demoted credential back into the fallback)")
	}
}

// TestCandidateReserveExclusionIsBoundedByFreshEntry 钉口径③的另一半：
// 兜底陈旧计划的寿命**有界** —— 新鲜条目落库 ⇒ 那条保留条目被删
// ⇒ ★ 兜底**不再**被那条陈旧计划挡住 ★。
//
// ★ 这条是「降级台账会不会**永久**卡住一个凭据」的答案：★ 不会 ★ ——
// ★ 降级后**下一次**该模型的候选查询就会取到新鲜计划 ★ ⇒ ★ 新鲜条目落库
// ★ ⇒ ★ 保留条目当场被删 ★。
// ★ （★ 台账本身**另有**时间窗剪枝兜底 ⇒ ★ 见
// ★ `provider/candidate_cache_demote_race_test.go` 里的剪枝守卫 ★）★。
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
	// 没有它 ★）⇒ ★ 那条保留条目一起消失 ★。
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
		t.Fatal("the fresh entry must drop the stale reserve entry (the stale plan must not keep blocking the fallback)")
	}
}

// TestCandidateReservePlainInvalidationDoesNotExclude 钉口径①的反面：
// **普通**失效（★ 凭据的判定变了、★ 但不是降级 ★）⇒ **不记**降级台账 ⇒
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

// TestCandidateReserveExclusionAccumulates 钉口径④：降级台账**累积**
// —— 两个凭据先后降级 ⇒ 两个都被排除 ⇒ 只剩第三个可 serve。
func TestCandidateReserveExclusionAccumulates(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(1, 2, 3), expires: time.Now().Add(time.Minute)},
		},
	}

	// 第一次降级：凭据 1 ⇒ 条目移进保留区、台账记下 1。
	client.invalidateCandidateCacheLocalMode(1, true)
	// 第二次降级：凭据 2 ⇒ 该条目**已在保留区** ⇒ 台账**必须**继续累积。
	client.invalidateCandidateCacheLocalMode(2, true)

	client.mu.RLock()
	_, demotedFirst := client.candDemoted[1]
	_, demotedSecond := client.candDemoted[2]
	client.mu.RUnlock()
	if !demotedFirst {
		t.Fatal("the first demoted credential must stay in the demotion ledger")
	}
	if !demotedSecond {
		t.Fatal("the second demoted credential must be in the demotion ledger as well (accumulation)")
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
// 降级台账**跨**失效事件存活 —— 凭据 1 降级后、凭据 2 的普通失效**不得**把
// 凭据 1 的记录**冲掉**。
func TestCandidateReserveExclusionSurvivesNewInvalidation(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(1, 2), expires: time.Now().Add(time.Minute)},
		},
	}

	client.invalidateCandidateCacheLocalMode(1, true)
	// 凭据 2 的**普通**失效（★ 变得可用 ★）⇒ ★ 台账里**没有** 2 可摘 ★
	// ⇒ ★ 凭据 1 的记录**必须**留着 ★。
	client.invalidateCandidateCacheLocalMode(2, false)

	cands, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated)
	if !ok {
		t.Fatal("stale fallback must still serve the remaining candidate")
	}
	ids := candidateCredentialIDs(cands)
	if len(ids) != 1 || ids[0] != 2 {
		t.Fatalf("served credential ids = %v, want [2] (credential 1 must stay in the demotion ledger)", ids)
	}
}

// TestCandidateDemoteInvalidationBroadcastsDemoteMode 钉口径⑤（跨实例）：
// 降级失效广播出去的载荷**必须带降级模式** ⇒ ⇒ 别的实例的末次兜底
// **不会** serve 含刚被降级凭据的旧计划 ★。
//
// ★ 用**真 Redis（miniredis）**跑完整链路：★ A 实例降级 ⇒ 载荷上线 ⇒
// ★ B 实例的订阅端应用 ⇒ B 的降级台账**记下**该凭据 ★。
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
	_, demotedRemotely := remote.candDemoted[42]
	remote.mu.RUnlock()
	if !demotedRemotely {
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
	ledgerSize := len(remote.candDemoted)
	remote.mu.RUnlock()
	if ledgerSize != 0 {
		t.Fatalf("a plain invalidation must not record any demotion, got %d ledger entries", ledgerSize)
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

// TestCandidateDemotionExcludesCredentialFromFirstBroadcast applies the two
// publications one at a time, so a fallback between them is deterministic.
func TestCandidateDemotionExcludesCredentialFromFirstBroadcast(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	ctx := context.Background()
	sub := rdb.Subscribe(ctx, candidateCacheInvalidationChannel)
	defer sub.Close()
	if _, err := sub.ReceiveTimeout(ctx, 3*time.Second); err != nil {
		t.Fatal(err)
	}

	remote := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: planWithCredentialIDs(42, 43), expires: time.Now().Add(time.Minute)},
		},
	}
	bridge := &candidateInvalidationBridge{rdb: rdb}
	bridge.publishOne(ctx, candidateInvalidationEvent{credentialID: 42, demoting: true})
	seen := make(map[string]bool)
	for n := 1; n <= 2; n++ {
		reply, err := sub.ReceiveTimeout(ctx, 3*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		msg, ok := reply.(*redis.Message)
		if !ok {
			t.Fatalf("unexpected subscription reply %T", reply)
		}
		seen[msg.Payload] = true
		id, demoting, valid := decodeCandidateCacheInvalidation(msg.Payload)
		if !valid || id != 42 {
			t.Fatalf("unexpected invalidation %q", msg.Payload)
		}
		remote.invalidateCandidateCacheLocalMode(id, demoting)
		cands, _, served := remote.serveStaleOnGenerationExhausted(ctx, "model", errCandidateCacheInvalidated)
		if ids := candidateCredentialIDs(cands); !served || len(ids) != 1 || ids[0] != 43 {
			t.Errorf("after publication %d (%q), fallback served %v, want [43]", n, msg.Payload, ids)
		}
	}
	if !seen["42"] || !seen["42:demote"] {
		t.Fatalf("need both legacy and demotion payloads, got %v", seen)
	}
}
