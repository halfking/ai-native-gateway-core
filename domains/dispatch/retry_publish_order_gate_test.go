package dispatch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ★ 2026-12-23（12h 审计轮 F-1 修正）★
//
// 本文件是「发布后不得再访问 request」这条不变量的**源码门**。
//
// ── 背景（缺陷 F-1）──────────────────────────────────────────────────
// 重试调度器 `HeapRetryScheduler.Schedule(qr, retryAt)` 一旦返回，该 request
// 立刻对**另一个 failover worker** 可见：
//
//	picker → onRetryDue → dispatch → routeFailover → failoverCh → 另一个 worker
//
// ⇒ 发布之后，任何对 request **可变字段**的读写都可能与那个 worker 竞争。
// 实测（`go test -race ./domains/dispatch/`）确定性报出：
//
//	WARNING: DATA RACE
//	  Write at ... failover.go:249  (*Pipeline).move()      → qr.CredRetryCount = 0
//	  Previous read at ... failover.go:615 (*Pipeline).retryNotice() → qr.CredRetryCount
//
// ── 修法（判据层）────────────────────────────────────────────────────
// ① 所有「要读的 request 状态」在**发布之前**取成快照；
// ② 发布之后只投递**已盖好序号的**通知（deliverNotice 只读不可变字段）；
// ③ `qr.AttemptCount` 的读走 `attemptCountSnapshot()`（与写同锁 attemptMu）；
// ④ `qr.noticeSeq` 改原子计数器（盖章不再依赖「独占所有权」这一易碎前提）。
//
// ── 为什么用源码门而不是行为测试 ─────────────────────────────────────
// 该竞争**只在 -race 下可见**；而仓内的竞态检测目标 `make test-race-core`
// **没有接进 CI 载体**（见本轮审计报告 F-2）⇒ 纯行为测试会长期「绿着绿着」
// 直到有人手动跑 -race。本门是**零依赖、毫秒级、每次 CI 都跑**的兜底：
// 一旦有人把「读 request」挪回发布之后，本门立刻转红。

// funcBody extracts the source text of a top-level function by name.
func funcBody(t *testing.T, file, fn string) string {
	t.Helper()
	path := filepath.Join(".", file)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	src := string(raw)
	start := strings.Index(src, "func "+fn+"(")
	if start < 0 {
		t.Fatalf("%s: function %s not found", file, fn)
	}
	rest := src[start:]
	// The next top-level "func " (at column 0) ends this function.
	if idx := strings.Index(rest[1:], "\nfunc "); idx >= 0 {
		rest = rest[:idx+1]
	}
	return rest
}

// assertOrder asserts that every marker appears before the anchor.
func assertOrder(t *testing.T, where, body string, anchor string, markers ...string) {
	t.Helper()
	anchorIdx := strings.Index(body, anchor)
	if anchorIdx < 0 {
		t.Fatalf("%s: anchor %q not found", where, anchor)
	}
	for _, m := range markers {
		idx := strings.Index(body, m)
		if idx < 0 {
			t.Errorf("%s: expected %q to be present (it is the snapshot/read that must happen before %q)", where, m, anchor)
			continue
		}
		if idx > anchorIdx {
			t.Errorf("%s: %q appears AFTER %q ⇒ the request state is read after the request was "+
				"published to the retry scheduler ⇒ another failover worker may mutate it concurrently "+
				"(data race, see 12h 审计报告 F-1)", where, m, anchor)
		}
	}
}

// assertNoAfter asserts that none of the forbidden markers appears after the
// anchor (used for "must not read the request after publishing it").
func assertNoAfter(t *testing.T, where, body string, anchor string, forbidden ...string) {
	t.Helper()
	anchorIdx := strings.Index(body, anchor)
	if anchorIdx < 0 {
		t.Fatalf("%s: anchor %q not found", where, anchor)
	}
	tail := body[anchorIdx:]
	for _, m := range forbidden {
		if strings.Contains(tail, m) {
			t.Errorf("%s: %q appears AFTER %q ⇒ the request state is read after the request was "+
				"published to the retry scheduler ⇒ another failover worker may mutate it concurrently "+
				"(data race, see 12h 审计报告 F-1 / F-03c)", where, m, anchor)
		}
	}
}

// TestScheduleSameCredRetryPublishOrder pins the publish-last invariant for the
// same-credential retry path.
func TestScheduleSameCredRetryPublishOrder(t *testing.T) {
	body := funcBody(t, "failover.go", "(p *Pipeline) scheduleSameCredRetry")
	assertOrder(t, "scheduleSameCredRetry", body,
		"p.retryScheduler.Schedule(",
		"qr.prepareNotice(",
		"qr.attemptCountSnapshot()",
		"p.retryNotice(",
	)
}

// TestRateLimitQueuePublishOrder pins the same invariant for the new
// rate-limit queue round (ba88ea91f6 introduced the same anti-pattern).
func TestRateLimitQueuePublishOrder(t *testing.T) {
	body := funcBody(t, "rate_limit_queue.go", "(p *Pipeline) tryRateLimitQueue")
	assertOrder(t, "tryRateLimitQueue", body,
		"p.retryScheduler.Schedule(",
		"qr.attemptCountSnapshot()",
		"reqID := qr.ID",
		"qr.lastFailoverErrorKind()",
	)
	// ★ 2026-12-23（F-03c 局部收口）★：发布之后**不得**再直读 request 的
	//   可变字段 —— AttemptCount 走快照、LastFailover 走加锁读取器。
	assertNoAfter(t, "tryRateLimitQueue", body,
		"p.retryScheduler.Schedule(",
		"qr.AttemptCount",
		"qr.LastFailover.",
	)
}

// TestNoticeSeqIsAtomic pins that the notice sequence no longer relies on the
// single-owner invariant (a plain int++ would race once the request has been
// published).
func TestNoticeSeqIsAtomic(t *testing.T) {
	raw, err := os.ReadFile("notice.go")
	if err != nil {
		t.Fatalf("read notice.go: %v", err)
	}
	src := string(raw)
	if strings.Contains(src, "qr.noticeSeq++") {
		t.Errorf("notice.go: `qr.noticeSeq++` is a plain non-atomic increment ⇒ racing with another " +
			"worker that stamps the same request's notice (see 12h 审计报告 F-1)")
	}
	if !strings.Contains(src, "qr.noticeSeq.Add(1)") {
		t.Errorf("notice.go: expected the notice sequence to be stamped with the atomic Add(1)")
	}
}

// TestDimensionIndexUpdateWaitUsesSnapshot pins that the dimension index no
// longer reads qr.AttemptCount without the attemptMu that guards its writer.
func TestDimensionIndexUpdateWaitUsesSnapshot(t *testing.T) {
	body := funcBody(t, "dimension_index.go", "(ix *DimensionIndex) UpdateWait")
	if strings.Contains(body, "qr.AttemptCount") {
		t.Errorf("dimension_index.go: UpdateWait reads qr.AttemptCount directly ⇒ unsynchronized read of a " +
			"field whose writer (commitReservedAttempt) holds attemptMu (see 12h 审计报告 F-1)")
	}
	if !strings.Contains(body, "attemptCountSnapshot()") {
		t.Errorf("dimension_index.go: UpdateWait must take the attempt count through attemptCountSnapshot()")
	}
}
