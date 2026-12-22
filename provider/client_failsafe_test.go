package provider

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestIsRetryableDBError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{
			name:     "nil error",
			err:      nil,
			expected: false,
		},
		{
			name:     "ErrNoRows should not retry",
			err:      pgx.ErrNoRows,
			expected: false,
		},
		{
			name:     "context deadline exceeded should retry",
			err:      context.DeadlineExceeded,
			expected: true,
		},
		{
			name:     "connection refused should retry",
			err:      errors.New("connection refused"),
			expected: true,
		},
		{
			name:     "timeout should retry",
			err:      errors.New("i/o timeout"),
			expected: true,
		},
		{
			name:     "connection reset should retry",
			err:      errors.New("connection reset by peer"),
			expected: true,
		},
		{
			name:     "broken pipe should retry",
			err:      errors.New("broken pipe"),
			expected: true,
		},
		// 2026-12-22: classifyRoutingError turns any "connection"/"timeout"/
		// "deadline exceeded" text into routing_connection_error (503). The
		// retry predicate must cover the same connection family so these
		// shapes don't bypass both the DB retry and the stale-cache fallback.
		{
			name:     "connection family: use of closed network connection should retry",
			err:      errors.New("failed to receive message: read tcp 172.18.0.2:51714->172.18.0.2:5432: use of closed network connection"),
			expected: true,
		},
		{
			name:     "connection family: terminating connection should retry",
			err:      errors.New("FATAL: terminating connection due to administrator command (SQLSTATE 57P01)"),
			expected: true,
		},
		{
			name:     "connection family: server closed the connection should retry",
			err:      errors.New("failed to receive message: server closed the connection unexpectedly"),
			expected: true,
		},
		{
			name:     "connection family: failed to acquire connection should retry",
			err:      errors.New("failed to acquire connection: conn closed"),
			expected: true,
		},
		{
			name:     "deadline exceeded text should retry",
			err:      errors.New("context deadline exceeded"),
			expected: true,
		},
		{
			name:     "SQL syntax error should not retry",
			err:      errors.New("syntax error at or near"),
			expected: false,
		},
		{
			name:     "schema error missing FROM-clause should not retry",
			err:      errors.New(`missing FROM-clause entry for table "mc" (SQLSTATE 42P01)`),
			expected: false,
		},
		{
			name:     "schema error relation does not exist should not retry",
			err:      errors.New(`relation "model_offers" does not exist`),
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isRetryableDBError(tt.err)
			if got != tt.expected {
				t.Errorf("isRetryableDBError() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestWaitForRetryReturnsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := waitForRetry(ctx, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("waitForRetry() error = %v, want context.Canceled", err)
	}
}

func TestRetryResolveReadRetriesTransientError(t *testing.T) {
	var attempts atomic.Int32
	resp, err := retryResolveRead(context.Background(), func() (*resolveResponse, error) {
		if attempts.Add(1) == 1 {
			return nil, errors.New("failed to receive message: read tcp 172.18.0.2:51714->172.18.0.2:5432: use of closed network connection")
		}
		return nonEmptyResolveResponse(), nil
	})
	if err != nil {
		t.Fatalf("retryResolveRead() error = %v, want nil after retry", err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("retryResolveRead() attempts = %d, want 2", attempts.Load())
	}
	if resp == nil {
		t.Fatal("retryResolveRead() resp = nil, want response from successful retry")
	}
}

func TestRetryResolveReadDoesNotRetryNonRetryableError(t *testing.T) {
	var attempts atomic.Int32
	_, err := retryResolveRead(context.Background(), func() (*resolveResponse, error) {
		attempts.Add(1)
		return nil, errors.New("syntax error at or near")
	})
	if err == nil {
		t.Fatal("retryResolveRead() error = nil, want original non-retryable error")
	}
	if attempts.Load() != 1 {
		t.Fatalf("retryResolveRead() attempts = %d, want 1", attempts.Load())
	}
}

func TestRetryResolveReadStopsAfterMaxAttempts(t *testing.T) {
	var attempts atomic.Int32
	_, err := retryResolveRead(context.Background(), func() (*resolveResponse, error) {
		attempts.Add(1)
		return nil, errors.New("connection reset by peer")
	})
	if err == nil {
		t.Fatal("retryResolveRead() error = nil, want last retryable error")
	}
	if attempts.Load() != candidateResolveMaxAttempts {
		t.Fatalf("retryResolveRead() attempts = %d, want %d", attempts.Load(), candidateResolveMaxAttempts)
	}
}

func TestRetryResolveReadHonorsContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var attempts atomic.Int32
	_, err := retryResolveRead(ctx, func() (*resolveResponse, error) {
		attempts.Add(1)
		return nil, errors.New("connection reset by peer")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("retryResolveRead() error = %v, want context.Canceled", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("retryResolveRead() attempts = %d, want 1", attempts.Load())
	}
}

func BenchmarkIsRetryableDBError(b *testing.B) {
	err := errors.New("connection refused")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = isRetryableDBError(err)
	}
}

func nonEmptyResolveResponse() *resolveResponse {
	return &resolveResponse{
		PlanOrder: []struct {
			CredentialID int    `json:"credential_id"`
			ProviderID   int    `json:"provider_id"`
			RawModel     string `json:"raw_model"`
			Tier         int    `json:"tier"`
		}{{CredentialID: 1, ProviderID: 1, RawModel: "gpt-4", Tier: 1}},
		Candidates: []json.RawMessage{json.RawMessage(`{"credential_id":1}`)},
	}
}

func TestCandidateCacheSuccessfulEmptyResponseUsesBoundedStaleEntry(t *testing.T) {
	existing := nonEmptyResolveResponse()
	empty := &resolveResponse{}
	client := &Client{candCache: map[string]cacheEntry[*resolveResponse]{
		"model": {value: existing, expires: time.Now().Add(-time.Second)},
	}}

	got, _, err := client.fetchCandidateGeneration("model", 0, func() (*resolveResponse, error) {
		return empty, nil
	})
	if err != nil {
		t.Fatalf("empty lookup error = %v", err)
	}
	if got != existing {
		t.Fatalf("successful transient empty lookup = %#v, want bounded stale response", got)
	}
	client.mu.RLock()
	cached := client.candCache["model"].value
	client.mu.RUnlock()
	if cached != existing {
		t.Fatalf("transient empty lookup overwrote old cache: %#v", cached)
	}
}

func TestCandidateCacheSuccessfulEmptyResponseReplacesExpiredStaleEntry(t *testing.T) {
	existing := nonEmptyResolveResponse()
	empty := &resolveResponse{}
	client := &Client{candCache: map[string]cacheEntry[*resolveResponse]{
		"model": {value: existing, expires: time.Now().Add(-candidateCacheStaleGrace)},
	}}

	got, _, err := client.fetchCandidateGeneration("model", 0, func() (*resolveResponse, error) {
		return empty, nil
	})
	if err != nil {
		t.Fatalf("empty lookup error = %v", err)
	}
	if got != empty {
		t.Fatalf("empty lookup after stale grace = %#v, want fresh empty response", got)
	}
	client.mu.RLock()
	cached := client.candCache["model"].value
	client.mu.RUnlock()
	if cached != empty || candidateResponseNonEmpty(cached) {
		t.Fatalf("empty lookup after stale grace did not replace old cache: %#v", cached)
	}
}

func TestCandidateCacheGenerationBlocksInFlightWriteback(t *testing.T) {
	client := &Client{candCache: make(map[string]cacheEntry[*resolveResponse]), candGeneration: 2}
	resp, _, err := client.fetchCandidateGeneration("model", 1, func() (*resolveResponse, error) {
		return nonEmptyResolveResponse(), nil
	})
	// 2026-09-07: the fresh response is returned alongside the invalidated
	// error so getCandidates can serve it (uncached) instead of failing.
	if resp == nil || !errors.Is(err, errCandidateCacheInvalidated) {
		t.Fatalf("stale generation = (%#v, %v), want fresh response with invalidated error", resp, err)
	}
	if len(client.candCache) != 0 {
		t.Fatal("stale generation wrote into cache")
	}
}

func TestCandidateFlightKeyIncludesGeneration(t *testing.T) {
	oldKey := candidateFlightKey("gpt-4|default", 7)
	newKey := candidateFlightKey("gpt-4|default", 8)
	if oldKey == newKey {
		t.Fatalf("different generations share flight key %q", oldKey)
	}
	if oldKey != "cand:gpt-4|default:g7" {
		t.Fatalf("candidateFlightKey() = %q, want generation-qualified key", oldKey)
	}
}

func TestCandidateGenerationDoesNotShareOldFlight(t *testing.T) {
	client := &Client{candCache: make(map[string]cacheEntry[*resolveResponse])}
	oldStarted := make(chan struct{})
	releaseOld := make(chan struct{})
	oldDone := make(chan error, 1)
	var oldCalls atomic.Int32
	var newCalls atomic.Int32

	go func() {
		_, _, err := client.fetchCandidateGeneration("model", 0, func() (*resolveResponse, error) {
			oldCalls.Add(1)
			close(oldStarted)
			<-releaseOld
			return nonEmptyResolveResponse(), nil
		})
		oldDone <- err
	}()
	<-oldStarted

	client.mu.Lock()
	client.candGeneration = 1
	client.mu.Unlock()

	newResp, shared, err := client.fetchCandidateGeneration("model", 1, func() (*resolveResponse, error) {
		newCalls.Add(1)
		return nonEmptyResolveResponse(), nil
	})
	if err != nil {
		t.Fatalf("new generation lookup error = %v", err)
	}
	if shared {
		t.Fatal("new generation lookup unexpectedly shared old flight")
	}
	if newResp == nil || newCalls.Load() != 1 {
		t.Fatalf("new generation fetch calls = %d, response = %#v", newCalls.Load(), newResp)
	}

	close(releaseOld)
	if err := <-oldDone; !errors.Is(err, errCandidateCacheInvalidated) {
		t.Fatalf("old generation error = %v, want invalidated error", err)
	}
	if oldCalls.Load() != 1 {
		t.Fatalf("old generation fetch calls = %d, want 1", oldCalls.Load())
	}
}

func TestCandidateGenerationMismatchServesFreshWithoutCaching(t *testing.T) {
	client := &Client{candCache: make(map[string]cacheEntry[*resolveResponse])}
	started := make(chan struct{})
	release := make(chan struct{})
	staleResp := nonEmptyResolveResponse()
	result := make(chan struct {
		resp *resolveResponse
		err  error
	}, 1)

	go func() {
		resp, _, err := client.fetchCandidateGeneration("model", 0, func() (*resolveResponse, error) {
			close(started)
			<-release
			return staleResp, nil
		})
		result <- struct {
			resp *resolveResponse
			err  error
		}{resp: resp, err: err}
	}()
	<-started

	client.mu.Lock()
	client.candGeneration = 1
	client.mu.Unlock()
	close(release)

	got := <-result
	// 2026-09-07: the fetched response is returned (serve-don't-cache) even
	// though the generation changed mid-flight; it must not enter the cache.
	if got.resp == nil {
		t.Fatal("generation-mismatched fetch dropped the fresh response")
	}
	if !errors.Is(got.err, errCandidateCacheInvalidated) {
		t.Fatalf("generation-mismatched error = %v, want invalidated error", got.err)
	}
	client.mu.RLock()
	_, cached := client.candCache["model"]
	client.mu.RUnlock()
	if cached {
		t.Fatal("generation-mismatched response was written to cache")
	}
}

func TestCandidateGenerationRepeatedInvalidationReturnsBoundedError(t *testing.T) {
	client := &Client{candCache: make(map[string]cacheEntry[*resolveResponse])}
	var attempts int
	var invalidatedErr error

	for attempts = 0; attempts < candidateGenerationTries; attempts++ {
		client.mu.RLock()
		generation := client.candGeneration
		client.mu.RUnlock()

		_, _, err := client.fetchCandidateGeneration("model", generation, func() (*resolveResponse, error) {
			client.mu.Lock()
			client.candGeneration++
			client.mu.Unlock()
			return nonEmptyResolveResponse(), nil
		})
		if !errors.Is(err, errCandidateCacheInvalidated) {
			t.Fatalf("attempt %d error = %v, want invalidated error", attempts+1, err)
		}
		invalidatedErr = err
	}

	err := candidateGenerationRetryError(attempts, invalidatedErr)
	if !errors.Is(err, errCandidateCacheInvalidated) {
		t.Fatalf("bounded retry error = %v, want invalidated cause", err)
	}
	if !strings.Contains(err.Error(), "after 3 attempts") {
		t.Fatalf("bounded retry error = %q, want explicit attempt limit", err)
	}
}

func TestCandidateCacheInvalidationAdvancesGeneration(t *testing.T) {
	old := defaultClient
	defer func() { defaultClient = old }()

	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: nonEmptyResolveResponse()},
		},
	}
	defaultClient = client

	InvalidateAllCandidateCache()
	if client.candGeneration != 1 || len(client.candCache) != 0 {
		t.Fatalf("all invalidation = generation %d, cache size %d; want generation 1 and empty cache", client.candGeneration, len(client.candCache))
	}
	client.candCache["model"] = cacheEntry[*resolveResponse]{value: nonEmptyResolveResponse()}
	InvalidateCandidateCacheForCredential(1)
	if client.candGeneration != 2 || len(client.candCache) != 0 {
		t.Fatalf("credential invalidation = generation %d, cache size %d; want generation 2 and empty cache", client.candGeneration, len(client.candCache))
	}
}

// TestCredentialInvalidationWithoutPlanMatchSkipsGenerationBump pins the
// 2026-09-07 granularity fix (mock system test §5.1/§5.2): invalidating a
// credential that appears in no cached plan deletes nothing and must NOT
// advance the global generation — background probe writes for unrelated
// credentials previously invalidated in-flight lookups for every model,
// surfacing as 500 "candidate lookup invalidated after N attempts".
func TestCredentialInvalidationWithoutPlanMatchSkipsGenerationBump(t *testing.T) {
	old := defaultClient
	defer func() { defaultClient = old }()

	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: nonEmptyResolveResponse()}, // plan contains credential 1 only
		},
		candGeneration: 7,
	}
	defaultClient = client

	InvalidateCandidateCacheForCredential(42)
	if client.candGeneration != 7 {
		t.Fatalf("unrelated credential invalidation advanced generation to %d, want 7", client.candGeneration)
	}
	if len(client.candCache) != 1 {
		t.Fatalf("unrelated credential invalidation deleted entries: %d remain, want 1", len(client.candCache))
	}
}

// TestServeStaleOnGenerationExhausted pins the 2026-09-07 fallback: when
// repeated invalidations exhaust the retry budget, a stale-but-usable entry
// is served instead of failing the request; dead contexts and unusable
// entries still fail.
func TestServeStaleOnGenerationExhausted(t *testing.T) {
	entry := cacheEntry[*resolveResponse]{
		value:   nonEmptyResolveResponse(),
		expires: time.Now().Add(-time.Second), // expired but inside stale grace
	}

	client := &Client{candCache: map[string]cacheEntry[*resolveResponse]{"model": entry}}
	cands, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated)
	if !ok || len(cands) == 0 {
		t.Fatalf("stale fallback = (%v, %d candidates), want serve", ok, len(cands))
	}

	// No previous invalidation: refuse.
	if _, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", nil); ok {
		t.Fatal("nil invalidated error must not serve stale")
	}
	// Entry past the stale grace: refuse.
	expired := cacheEntry[*resolveResponse]{
		value:   nonEmptyResolveResponse(),
		expires: time.Now().Add(-(candidateCacheStaleGrace + time.Minute)),
	}
	client2 := &Client{candCache: map[string]cacheEntry[*resolveResponse]{"model": expired}}
	if _, _, ok := client2.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated); ok {
		t.Fatal("entry past stale grace must not serve")
	}
	// Dead context: refuse.
	client3 := &Client{candCache: map[string]cacheEntry[*resolveResponse]{"model": entry}}
	if _, _, ok := client3.serveStaleOnGenerationExhausted(canceledCtx(), "model", errCandidateCacheInvalidated); ok {
		t.Fatal("canceled context must not serve stale")
	}
}

// TestCandidateInvalidationDefeatsStaleFallback (2026-12-05 L349 轮·S12 定性)
// ★★ 2026-12-06（L381 轮 · S12 修法③ · owner 拍板）：★★ 本条**刻画测试的
// ★★ 断言已被改写** ★★ —— owner 裁决「③ 只在 EffectRestoreBinding 真改了
// ★★ 绑定状态时才失效候选缓存」★ ★，★ 而**失效动作本身也不再把条目直接
// ★★ 丢弃**（★ 条目移进兜底保留区 candReserve ★）★ ★ ⇒ ★ 末次兜底**不再**
// ★★ 被自己的成因击穿 ★★。
// ★★ 根因链与实测读数见：★ docs/audit/2026-12/2026-12-06-L381-S12修法3与
// ★★ 兜底保留区.md ★★。
// ★★ 改写后的断言在：★ provider/candidate_cache_reserve_test.go
// ★★ 的 TestCandidateInvalidationKeepsReserveForStaleFallback ★★。
// ★★ 双修合流（2026-12-06 本轮）：★★ 同日并行车另按 owner 裁决 A 实施了
// ★★ 「末次尝试豁免代次复检」（candidateLastAttempt，见下方
// ★★ TestCandidateLastAttempt… 两条钉测）—— 两修法正交互补：③治失效源头、
// ★★ A 保末次不丢新鲜结果；本块只覆盖「兜底有保留区可供」那一半。
func TestCandidateInvalidationDefeatsStaleFallback(t *testing.T) {
	client := &Client{
		candCache: map[string]cacheEntry[*resolveResponse]{
			"model": {value: nonEmptyResolveResponse(), expires: time.Now().Add(time.Minute)},
		},
	}

	// 失效之前：兜底是可用的。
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

	// 失效之后：兜底**仍能** serve —— ★ 这与 2026-12-05 的刻画相反 ★
	// ★ （★ 那正是 L367 轮坐实的 500 根因链的最后一环 ★）。
	if _, _, ok := client.serveStaleOnGenerationExhausted(context.Background(), "model", errCandidateCacheInvalidated); !ok {
		t.Fatal("after invalidation the stale fallback must still serve from the reserve area")
	}
}

// TestCandidateLastAttemptExemptsGenerationRecheck (2026-12-06 owner 裁决 A·S12 收口·钉测①)
// 末次尝试豁免代次复检的两半判据：
//
//	(a) 判定函数本身：只有末次（attempt == candidateGenerationTries-1）豁免；
//	(b) 行为机制：末次 serve 的「刚查到的结果」不写缓存——写缓存的唯一位置在
//	    fetchCandidateGeneration 的未失效分支里；invalidated+resp 分支
//	    （fetch 成功但代次已变）同样不写缓存。豁免路径复用后者语义，缓存里
//	    不会出现「新代次名下的旧查询计划」。
func TestCandidateLastAttemptExemptsGenerationRecheck(t *testing.T) {
	if candidateGenerationTries != 3 {
		t.Fatalf("candidateGenerationTries = %d, test assumes 3", candidateGenerationTries)
	}
	if candidateLastAttempt(0) || candidateLastAttempt(1) {
		t.Fatal("attempts 0 and 1 must still re-check the generation (front two attempts keep the anti-stale-write semantics)")
	}
	if !candidateLastAttempt(2) {
		t.Fatal("the final attempt must be exempt from the generation re-check")
	}
	if candidateLastAttempt(3) {
		t.Fatal("out-of-range attempt index must not silently widen the exemption")
	}

	// (b) invalidated+resp 分支不写缓存：调用后缓存里不得出现该键。
	client := &Client{candCache: map[string]cacheEntry[*resolveResponse]{}}
	fetchCalled := false
	resp, _, err := client.fetchCandidateGeneration("model", 0, func() (*resolveResponse, error) {
		fetchCalled = true
		// 模拟「fetch 成功之后、闭包代次检查之前被并发失效」：删条目 + 推进代次。
		client.mu.Lock()
		client.candCache["model"] = cacheEntry[*resolveResponse]{value: nonEmptyResolveResponse(), expires: time.Now().Add(time.Minute)}
		client.candGeneration = 0
		client.mu.Unlock()
		client.invalidateCandidateCacheLocal(1)
		return nonEmptyResolveResponse(), nil
	})
	if err == nil {
		t.Fatal("invalidated fetch must surface the invalidated error")
	}
	if !errors.Is(err, errCandidateCacheInvalidated) {
		t.Fatalf("error = %v, want errCandidateCacheInvalidated", err)
	}
	if !fetchCalled || resp == nil {
		t.Fatal("a successful fetch must keep its response alongside the invalidated error")
	}
	client.mu.RLock()
	_, cached := client.candCache["model"]
	client.mu.RUnlock()
	if cached {
		t.Fatal("the invalidated fetch path must not write the cache — the last-attempt exemption serves from it uncached")
	}
}

// TestCandidateFreshFetchRecheckGuardIsWired (2026-12-06 owner 裁决 A·S12 收口·钉测②)
// 结构钉测（仓内惯例，同 TestCandidateFamilyScan_Binding）：fresh-fetch 成功路径
// 的代次复检必须被 candidateLastAttempt 守卫（末次豁免），且该守卫必须长在
// 「fetch 成功」那条 return 之前——而不是别的复检点。防止后续重构把豁免
// 静默删掉（删掉即回到 37/2000 的 500 形态）或挪到会误伤前两次尝试的位置。
func TestCandidateFreshFetchRecheckGuardIsWired(t *testing.T) {
	src := readProviderFile(t, "client.go")

	// fresh-fetch 成功路径的锚：singleflight 返回后的正常供出分支。
	fnAt := strings.Index(src, "singleflight_shared\", shared,")
	if fnAt < 0 {
		t.Fatal("fresh-fetch success branch anchor not found")
	}
	body := src[:fnAt]
	// 该分支里的复检行必须带 candidateLastAttempt 守卫。
	recheckAt := strings.LastIndex(body, "if !candidateLastAttempt(attempt) && !c.candidateGenerationIsCurrent(queryGeneration) {")
	if recheckAt < 0 {
		t.Fatal("fresh-fetch re-check must be guarded by candidateLastAttempt(attempt) — " +
			"the last attempt must serve the just-fetched result without the generation re-check (owner decision A)")
	}
	// 守卫与供出 return 之间不得出现缓存写入（「且不写缓存」判据）。
	after := src[recheckAt:]
	returnAt := strings.Index(after, "return cands, policy, nil")
	if returnAt < 0 {
		t.Fatal("fresh-fetch branch return not found")
	}
	segment := after[:returnAt]
	if strings.Contains(segment, "c.candCache[") {
		t.Fatal("the exemption path must not write the candidate cache between the re-check guard and the return")
	}
}

func TestStaleCandidateCacheAgeIsBounded(t *testing.T) {
	now := time.Unix(1000, 0)
	entry := cacheEntry[*resolveResponse]{value: nonEmptyResolveResponse(), expires: now}

	if !staleCandidateCacheUsable(entry, now.Add(candidateCacheStaleGrace-time.Nanosecond)) {
		t.Fatal("entry inside stale grace should be usable")
	}
	if staleCandidateCacheUsable(entry, now.Add(candidateCacheStaleGrace)) {
		t.Fatal("entry at stale grace boundary must be rejected")
	}
}

func TestCandidateResponseNonEmptyRejectsEmptyPlan(t *testing.T) {
	if candidateResponseNonEmpty(&resolveResponse{}) {
		t.Fatal("empty candidate response must not be considered usable")
	}
}

func TestCanServeStaleCandidateCacheRequiresRetryableLiveContext(t *testing.T) {
	now := time.Unix(1000, 0)
	entry := cacheEntry[*resolveResponse]{value: nonEmptyResolveResponse(), expires: now}

	if !canServeStaleCandidateCache(context.Background(), errors.New("connection refused"), entry, now.Add(time.Second)) {
		t.Fatal("retryable error with live context should allow stale fallback")
	}
	if canServeStaleCandidateCache(context.Background(), errors.New("syntax error"), entry, now.Add(time.Second)) {
		t.Fatal("non-retryable error must not allow stale fallback")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if canServeStaleCandidateCache(ctx, errors.New("connection refused"), entry, now.Add(time.Second)) {
		t.Fatal("canceled context must not allow stale fallback")
	}
}
