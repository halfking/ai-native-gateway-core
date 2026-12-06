package provider

// candidate_cache_reserve_test.go —— 2026-12-06（L381 轮 · S12 修法③ · 顺带②③）
//
// 本文件钉住两件在 S12 修法③ 里被改掉的行为：
//
//	① **兜底保留区（candReserve）** —— 候选缓存被失效时条目不再被直接丢弃，
//	  而是移进保留区 ⇒ 末次兜底（serveStaleOnGenerationExhausted）**仍能
//	  serve** ⇒ 不再出现「兜底被自己的成因击穿 ⇒ 500」。
//	  ★ 三条硬约束：★ ① 保留区**不进命中路径**；★ ② 保留区条目**同样受**
//	  ★ TTL+grace 窗口约束；★ ③ 保留区**有界**（新条目落库时清掉同 key 的
//	  ★ 陈旧保留条目、失效时清掉已过窗口的条目）。
//
//	② **候选代次失效错误的文本** —— 补上「实际跨越了几代」，而不再只显示
//	  最后一步的 1 代漂移。

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestCandidateInvalidationKeepsReserveForStaleFallback 断言：凭据失效把条目
// 移进保留区之后，末次兜底**仍能 serve** 那条条目。
//
// ★ 这条测试取代了 2026-12-05 L349 轮的**刻画测试**
// ★ （TestCandidateInvalidationDefeatsStaleFallback）★ —— 那条测试断言的正是
// ★ 「失效后兜底手里没有条目 ⇒ 只能 500」★ ⇒ ★ 它是 L367 轮坐实的 500 根因
// ★ 链的最后一环 ★ ⇒ ★ owner 在 L379 轮拍板改掉这条路径（修法③）★ ⇒ ★ 该
// ★ 刻画测试必须随之改写 ★。
func TestCandidateInvalidationKeepsReserveForStaleFallback(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: nonEmptyResolveResponse(), expires: time.Now().Add(time.Minute)},
		},
	}

	// 失效之前：兜底可从主缓存 serve。
	if _, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated); !ok {
		t.Fatal("stale fallback must serve before invalidation")
	}

	// 凭据失效：条目**移进保留区**、代次推进。
	if deleted := client.invalidateCandidateCacheLocal(1); deleted != 1 {
		t.Fatalf("invalidate deleted %d entries, want 1", deleted)
	}
	if client.candGeneration == 0 {
		t.Fatal("invalidation must advance the candidate generation")
	}
	client.mu.RLock()
	_, inCache := client.candCache["model"]
	_, inReserve := client.candReserve["model"]
	client.mu.RUnlock()
	if inCache {
		t.Fatal("invalidated entry must leave the hit-path cache")
	}
	if !inReserve {
		t.Fatal("invalidated entry must be kept in the reserve area")
	}

	// 失效之后：兜底**仍能** serve（★ 这正是修法③ 修掉的那一环 ★）。
	cands, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated)
	if !ok || len(cands) == 0 {
		t.Fatalf("stale fallback after invalidation = (%v, %d candidates), want serve", ok, len(cands))
	}
}

// TestCandidateReserveIsNotUsedAsCurrentCache 断言：保留区**不进命中路径** ——
// fetchCandidateGeneration 的「db 为空 ⇒ 回退到旧缓存」那一支只读 candCache，
// 不读保留区 ⇒ 一条只在保留区里的条目不会被当成「当前缓存」返回。
func TestCandidateReserveIsNotUsedAsCurrentCache(t *testing.T) {
	client := &Client{
		candCache:   map[string]cacheEntry[*resolveResponse]{},
		candReserve: map[string]candidateReserveEntry{},
	}
	client.candReserve["model"] = candidateReserveEntry{
		entry: cacheEntry[*resolveResponse]{
			value:   nonEmptyResolveResponse(),
			expires: time.Now().Add(time.Minute),
		},
	}

	fresh := &resolveResponse{}
	resp, _, err := client.fetchCandidateGeneration("model", client.candGeneration, func() (*resolveResponse, error) {
		return fresh, nil
	})
	if err != nil {
		t.Fatalf("fetch error = %v", err)
	}
	if resp != fresh {
		t.Fatal("reserve entry must not be served as the current cache")
	}
}

// TestCandidateReserveDroppedWhenFreshEntryLands 断言：保留区**有界** ——
// 同一 key 的新鲜条目落库时，那条陈旧的保留条目被丢掉。
func TestCandidateReserveDroppedWhenFreshEntryLands(t *testing.T) {
	client := &Client{
		candCache:   map[string]cacheEntry[*resolveResponse]{},
		candReserve: map[string]candidateReserveEntry{},
	}
	client.candReserve["model"] = candidateReserveEntry{
		entry: cacheEntry[*resolveResponse]{
			value:   nonEmptyResolveResponse(),
			expires: time.Now().Add(time.Minute),
		},
	}

	resp, _, err := client.fetchCandidateGeneration("model", client.candGeneration, func() (*resolveResponse, error) {
		return nonEmptyResolveResponse(), nil
	})
	if err != nil {
		t.Fatalf("fetch error = %v", err)
	}
	if resp == nil {
		t.Fatal("fetch returned no response")
	}
	client.mu.RLock()
	_, stillReserved := client.candReserve["model"]
	_, cached := client.candCache["model"]
	client.mu.RUnlock()
	if stillReserved {
		t.Fatal("fresh entry must drop the stale reserve entry for the same key")
	}
	if !cached {
		t.Fatal("fresh entry must land in the hit-path cache")
	}
}

// TestCandidateReserveRespectsStaleGrace 断言：保留区条目**同样受** TTL+grace
// 窗口约束 —— 过了窗口就不可 serve（保留区不是无限期兜底）。
func TestCandidateReserveRespectsStaleGrace(t *testing.T) {
	client := &Client{
		candCache:   map[string]cacheEntry[*resolveResponse]{},
		candReserve: map[string]candidateReserveEntry{},
	}
	client.candReserve["model"] = candidateReserveEntry{
		entry: cacheEntry[*resolveResponse]{
			value:   nonEmptyResolveResponse(),
			expires: time.Now().Add(-(candidateCacheStaleGrace + time.Minute)),
		},
	}
	if _, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated); ok {
		t.Fatal("reserve entry past the stale grace must not serve")
	}
}

// TestCandidateReservePrunedWhenOutOfWindow 断言：保留区**有界** —— 失效动作
// 顺带清掉已过窗口的保留条目。
func TestCandidateReservePrunedWhenOutOfWindow(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: nonEmptyResolveResponse(), expires: time.Now().Add(time.Minute)},
		},
		candReserve: map[string]candidateReserveEntry{
			"expired": {
				entry: cacheEntry[*resolveResponse]{
					value:   nonEmptyResolveResponse(),
					expires: time.Now().Add(-(candidateCacheStaleGrace + time.Minute)),
				},
			},
		},
	}
	client.invalidateCandidateCacheLocal(1)
	client.mu.RLock()
	_, stale := client.candReserve["expired"]
	client.mu.RUnlock()
	if stale {
		t.Fatal("reserve entry past the stale window must be pruned")
	}
}

// TestCandidateGenerationInvalidatedErrorReportsCrossedGenerations 断言：错误
// 文本里出现「实际跨越了几代」—— 此前只有最后一步的 1 代漂移。
func TestCandidateGenerationInvalidatedErrorReportsCrossedGenerations(t *testing.T) {
	err := &candidateGenerationInvalidatedError{
		queried:      8,
		current:      11,
		firstQueried: 5,
		attempts:     3,
	}
	text := err.Error()
	if !strings.Contains(text, "crossed 6 generations") {
		t.Fatalf("error text = %q, want the crossed generation count", text)
	}
	if !strings.Contains(text, "across 3 attempts") {
		t.Fatalf("error text = %q, want the attempt count", text)
	}
	if !strings.Contains(text, "queried generation 8") {
		t.Fatalf("error text = %q, want the last-step drift kept", text)
	}
}

// TestCandidateGenerationInvalidatedErrorKeepsSingleHopText 断言：只有一步
// 漂移时文本**保持原样**（不制造噪音）。
func TestCandidateGenerationInvalidatedErrorKeepsSingleHopText(t *testing.T) {
	err := &candidateGenerationInvalidatedError{queried: 5, current: 6}
	text := err.Error()
	if strings.Contains(text, "crossed") {
		t.Fatalf("error text = %q, want no span annotation for a single hop", text)
	}
	if !strings.Contains(text, "queried generation 5, current generation 6") {
		t.Fatalf("error text = %q, want the original wording", text)
	}
}
