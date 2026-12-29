package dispatch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/liveactions"
)

// credForwarder is the ② Credential Forwarder for one credential. It owns the
// Tier-2 FIFO queue and the per-credential governor that paces forwarding.
//
// The Governor reference is held under govMu (RWMutex) so Stage F
// ApplyPolicy can replace it atomically without rebuilding the
// forwarder's loop goroutine or invalidating the in-flight attempts
// path. Reads from acquire/release paths take the RLock; the
// snapshot observer holds credMu + govMu.RLock as an ordered pair.
// An admitted request carries the Governor selected for Acquire into its
// execution attempt, so its matching Release is never redirected to a
// replacement Governor.
type credForwarder struct {
	cred      CredentialRef
	queue     atomic.Pointer[chan *QueuedRequest]
	handoffMu sync.Mutex
	depth     atomic.Int64
	limit     atomic.Int64
	gov       Governor
	govMu     sync.RWMutex // protects cf.gov (Stage F: hot-swap by ApplyPolicy)
	pipe      *Pipeline
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	// wakeCh unparks the loop goroutine when the channel is swapped by
	// replaceDepth; the loop re-reads *cf.queue on its next select entry.
	wakeCh chan struct{}
	// pendingOld holds the channel displaced by the most recent grow, so a
	// request that raced the swap and landed in it can be reclaimed.
	pendingOld atomic.Pointer[chan *QueuedRequest]
	// now 是租约续约循环的时钟缝（R32 P2-C）：生产为 nil → time.Now；
	// 钉测注入手动时钟后，lastArmed 的「成功重置/整 TTL 截止」语义可在
	// CI 确定性承重（12h 审计 P2-C：此前只有一次性手工变异背书）。
	now func() time.Time
}

// nowClock 返回续约循环使用的时钟。
func (cf *credForwarder) nowClock() time.Time {
	if cf.now != nil {
		return cf.now()
	}
	return time.Now()
}

func newCredForwarder(cred CredentialRef, queueDepth int, pipe *Pipeline) *credForwarder {
	ctx, cancel := context.WithCancel(context.Background())
	gov := buildForwarderGovernor(pipe, cred)
	cf := &credForwarder{
		cred:   cred,
		gov:    gov,
		pipe:   pipe,
		ctx:    ctx,
		cancel: cancel,
		wakeCh: make(chan struct{}),
	}
	cf.limit.Store(int64(queueDepth))
	q := make(chan *QueuedRequest, queueDepth)
	cf.queue.Store(&q)
	// Track the loop goroutine in the pipeline-wide WaitGroup so Stop() waits
	// for in-flight forwards to finish (concurrency audit 2026-08-13 D3).
	// Safe against Stop's wg.Wait: newCredForwarder is only reached via
	// getOrCreateForwarder under p.credMu with a shutdown guard, so the Add
	// happens-before Stop's credMu section and therefore before wg.Wait.
	// forwarderWg (audit 2026-09-05 C-#2) sub-tracks the same goroutine for
	// the failover shutdown drain (failoverCh producers) — same Add/Done
	// pairing, same safety argument.
	pipe.wg.Add(1)
	pipe.forwarderWg.Add(1)
	go cf.loop()
	return cf
}

// buildForwarderGovernor wraps the policy-aware governor constructor with a
// fallback for the cold-start path. ApplyPolicy itself must fail-closed when
// the backend rejects a spec. The fallback direction depends on the backend
// kind: with the strict redis_enforce backend a cold-start failure returns
// unavailableGovernor{}, whose Acquire always fails with
// ErrGovernorUnavailable — i.e. fail-CLOSED, dispatch to that credential is
// blocked until the publisher's retry installs the real Redis governor.
// The in-process degradation (newGovernor below) only exists for non-strict
// backends (local / nil), where there is no cluster budget to protect.
func buildForwarderGovernor(pipe *Pipeline, cred CredentialRef) Governor {
	gov, err := pipe.governorForCredential(cred, pipe.ActiveRevision())
	if err == nil {
		return gov
	}
	// Deterministic spec errors (e.g. rpm_and_concurrent without Redis, or
	// missing limits) are fail-closed for that credential on EVERY backend
	// kind: degrading to newGovernor() would silently drop the RPM leg and
	// over-admit against the credential's RPM quota.
	if errors.Is(err, errGovernorSpecInvalid) {
		slog.Error("dispatch: cold-start governor spec invalid; credential fails closed",
			"credential_id", cred.CredentialID,
			"provider_id", cred.ProviderID,
			"mode", cred.ConcurrencyMode,
			"error", err)
		return unavailableGovernor{}
	}
	if backend := pipe.GovernorBackend(); backend != nil && backend.Kind() == BackendRedisEnforce {
		slog.Error("dispatch: cold-start governor unavailable; strict backend remains fail-closed",
			"credential_id", cred.CredentialID,
			"provider_id", cred.ProviderID,
			"mode", cred.ConcurrencyMode,
			"error", err)
		return unavailableGovernor{}
	}
	slog.Warn("dispatch: cold-start governor fell back to in-process impl",
		"credential_id", cred.CredentialID,
		"provider_id", cred.ProviderID,
		"mode", cred.ConcurrencyMode,
		"error", err)
	return newGovernor(cred)
}

// govLocked returns the current Governor under govMu.RLock. The returned
// pointer is stable for the duration of the caller's critical section;
// ApplyPolicy swaps it under govMu.Lock so concurrent callers either see
// the old Governor or the new one but never a torn pointer.
func (cf *credForwarder) govLocked() Governor {
	cf.govMu.RLock()
	defer cf.govMu.RUnlock()
	return cf.gov
}

// replaceGov atomically swaps the Governor. Stage F: ApplyPolicy calls
// this once per spec while holding credMu.
func (cf *credForwarder) replaceGov(g Governor) {
	cf.govMu.Lock()
	cf.gov = g
	cf.govMu.Unlock()
}

func (cf *credForwarder) tryReserve() bool {
	for {
		cur := cf.depth.Load()
		if cf.limit.Load() > 0 && cur >= cf.limit.Load() {
			return false
		}
		if cf.depth.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (cf *credForwarder) CurrentDepth() int64 {
	return cf.depth.Load()
}

// Limit returns the configured bounded queue capacity.
func (cf *credForwarder) Limit() int64 {
	return cf.limit.Load()
}

// HasCapacity reports whether another item can be reserved. tryReserve remains
// the atomic admission gate; this helper is only an early routing hint.
func (cf *credForwarder) HasCapacity() bool {
	return cf.limit.Load() <= 0 || cf.depth.Load() < cf.limit.Load()
}

// loop drains the Tier-2 queue. Governor admission happens in this owner
// goroutine, so requests waiting for a credential slot remain visible in the
// bounded queue instead of escaping into unbounded goroutines.
func (cf *credForwarder) loop() {
	// LIFO defers: cf.wg.Wait (registered last) runs first, then the
	// pipeline-wide Done's — the forwarderWg Done (registered FIRST, runs
	// LAST) only fires after every in-flight attempt goroutine has exited,
	// so the failover shutdown drain's forwarderWg.Wait (audit 2026-09-05
	// C-#2) implies no routeFailover producer is still running.
	defer cf.pipe.forwarderWg.Done()
	defer cf.pipe.wg.Done()
	defer cf.wg.Wait()
	for {
		// 2026-09-01 fix (queue/concurrency audit P1): reclaim before every
		// select. replaceDepth's wakeCh send is non-blocking, so the wake can
		// be lost when the loop is not parked on select at that instant (e.g.
		// it is busy in the queue-receive branch) — previously nothing would
		// ever trigger reclaimPendingOld again and a request that raced the
		// channel swap into pendingOld was stranded forever. Checking the
		// atomic pointer at the top of each iteration guarantees that ANY
		// later event (queue send, ctx done, another grow's wake) collects
		// the displaced channel. reclaimPendingOld is a cheap no-op when the
		// pointer is nil.
		cf.reclaimPendingOld()
		select {
		case qr, ok := <-*cf.queue.Load():
			if !ok {
				return
			}
			cf.dispatchOne(qr)
		case <-cf.wakeCh:
			// replaceDepth swapped the channel while we were parked on the old
			// one. Reclaim any request that raced the swap into the displaced
			// channel, then re-enter select to read the new channel.
			cf.reclaimPendingOld()
			continue
		case <-cf.ctx.Done():
			// Drain remaining queued requests and complete them with
			// ErrShutdown so their Submit callers don't block forever on
			// qr.ResultCh. This mirrors runModelDrainer's stopCh handling
			// (pipeline.go runModelDrainer) — the same bug class that
			// Tier-1 was fixed against must not live at Tier-2.
			cf.drainAndComplete()
			return
		}
	}
}

// dispatchOne forwards one popped request: handoff barrier → lane release →
// governor acquire → attempt goroutine. Recover-per-item (the C-#14 pattern
// shared by runTotalDrainer and attempt; audit R8): an unrecovered panic
// previously killed the loop goroutine — this credential's queue stalled
// until Stop and its governor lease stranded until TTL — now the lease is
// released and the request completed before the loop continues.
func (cf *credForwarder) dispatchOne(qr *QueuedRequest) {
	// The producer holds handoffMu while publishing node_enqueued after
	// the channel send. Wait for that publication before the forwarder
	// can emit node_selected, preserving lifecycle order without holding
	// the lock during governor waits or upstream I/O.
	cf.handoffMu.Lock()
	cf.handoffMu.Unlock()
	// A switch writer can block on client I/O. Keep this request's order
	// without stalling unrelated dequeues. Its depth reservation bounds
	// these continuations until acquire finishes, and Stop waits for them.
	if qr.pendingSwitch != nil && (qr.OnDispatchNotice != nil || qr.OnNodeSwitchSummary != nil) {
		cf.wg.Add(1)
		go func() {
			defer cf.wg.Done()
			cf.dispatchAfterHandoff(qr)
		}()
		return
	}
	cf.dispatchAfterHandoff(qr)
}

func (cf *credForwarder) dispatchAfterHandoff(qr *QueuedRequest) {
	var gov Governor
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("cred forwarder loop panic recovered",
				"request_id", qr.ID,
				"credential_id", cf.cred.CredentialID,
				"panic", recovered)
			if gov != nil {
				gov.Release(qr)
			}
			cf.pipe.complete(qr, ForwardOutcome{
				Err:       fmt.Errorf("cred forwarder panic: %v", recovered),
				ErrorKind: "dispatch_panic",
			})
		}
	}()
	// V6-W1.7: the request left the cred lane — return the cluster
	// slot (no-op without a redis backend).
	cf.pipe.releaseLaneAdmission(&qr.clusterCred)
	// Deliver outside queue locks, before acquire can emit wait notices and
	// before a successful attempt can write a response.
	if notice := qr.pendingSwitch; notice != nil {
		qr.pendingSwitch = nil
		qr.notifySwitchSummary(notice.Message)
		qr.deliverNotice(*notice)
	}
	g, acquired := cf.acquire(qr)
	if !acquired {
		return
	}
	gov = g
	depth := cf.depth.Add(-1)
	metricCredQueueDepth.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), cf.cred.ConcurrencyMode).Dec()
	cf.pipe.observeQueue(QueueObservation{Kind: QueueCredentialDepth, CredentialID: cf.cred.CredentialID, Mode: cf.cred.ConcurrencyMode, Depth: depth, Delta: -1, AbsoluteDepth: true})
	cf.wg.Add(1)
	go cf.attempt(qr, gov)
}

// drainAndComplete non-blockingly drains cf.queue, completing every
// still-buffered request with ErrShutdown. Called once on shutdown.
func (cf *credForwarder) drainAndComplete() {
	cf.reclaimPendingOld()
	for {
		select {
		case qr, ok := <-*cf.queue.Load():
			if !ok {
				return
			}
			// V6-W1.7: shutdown drain is also a lane leave.
			cf.pipe.releaseLaneAdmission(&qr.clusterCred)
			depth := cf.depth.Add(-1)
			metricCredQueueDepth.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), cf.cred.ConcurrencyMode).Dec()
			cf.pipe.observeQueue(QueueObservation{Kind: QueueCredentialDepth, CredentialID: cf.cred.CredentialID, Mode: cf.cred.ConcurrencyMode, Depth: depth, Delta: -1, AbsoluteDepth: true})
			cf.pipe.complete(qr, ForwardOutcome{Err: ErrShutdown})
		default:
			return
		}
	}
}

// replaceDepth hot-reloads the forwarder's bounded queue depth without
// rebuilding the loop goroutine. The publisher's catch-up query already fires
// a policy revision when max_queue_depth changes; this is the missing consumer
// side (Stage F residual item).
//
// Shrink (newDepth <= current buffer capacity): the channel is left in place
// and only the admission limit (cf.limit, consulted by tryReserve) moves. An
// oversized buffer is harmless because reservations are already capped at
// cf.limit, so no in-flight request is bounced.
//
// Grow (newDepth > current buffer capacity): a larger channel is allocated and
// any still-buffered requests are moved into it so none are dropped. The loop
// goroutine re-reads *cf.queue on every select entry, so after the swap it
// drains the new channel; pendingOld reclaims the micro-race where a producer
// landed in the old channel after the swap.
func (cf *credForwarder) replaceDepth(newDepth int) {
	if newDepth <= 0 {
		newDepth = 1
	}
	if newDepth <= cap(*cf.queue.Load()) {
		// Shrink / no-op: keep the existing channel; only the admission limit
		// moves. An oversized buffer is harmless — reservations are capped at
		// cf.limit, so no in-flight request is bounced.
		cf.limit.Store(int64(newDepth))
		return
	}
	old := cf.queue.Load()
	nq := make(chan *QueuedRequest, newDepth)
	// Move buffered (not-yet-forwarded) requests into the larger channel so a
	// grow never drops an in-flight request. All fit because newDepth > cap(old).
	for {
		select {
		case qr := <-*old:
			nq <- qr
		default:
			goto swapped
		}
	}
swapped:
	cf.queue.Store(&nq)
	cf.limit.Store(int64(newDepth))
	cf.pendingOld.Store(old)
	// Wake the loop if it is parked on the old channel; the loop re-reads
	// *cf.queue on its next select entry regardless, so a dropped send here
	// only adds latency, not a correctness gap.
	select {
	case cf.wakeCh <- struct{}{}:
	default:
	}
}

// reclaimPendingOld moves any request that raced a grow and landed in the
// displaced channel into the live channel. Called at the top of every loop
// iteration (see loop) and from drainAndComplete (on shutdown) so a raced
// request is never stranded even if the non-blocking wakeCh send was lost.
func (cf *credForwarder) reclaimPendingOld() {
	po := cf.pendingOld.Load()
	if po == nil {
		return
	}
	cf.pendingOld.Store(nil)
	live := cf.queue.Load()
	for {
		select {
		case qr := <-*po:
			select {
			case *live <- qr:
			default:
				// Live channel unexpectedly full; route the request to failover
				// instead of stranding it.
				cf.pipe.releaseLaneAdmission(&qr.clusterCred)
				depth := cf.depth.Add(-1)
				metricCredQueueDepth.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), cf.cred.ConcurrencyMode).Dec()
				cf.pipe.observeQueue(QueueObservation{Kind: QueueCredentialDepth, CredentialID: cf.cred.CredentialID, Mode: cf.cred.ConcurrencyMode, Depth: depth, Delta: -1, AbsoluteDepth: true})
				cf.pipe.complete(qr, ForwardOutcome{Err: ErrShutdown})
			}
		default:
			return
		}
	}
}

// acquireGiveUp computes the governor pace deadline for a request already in
// this credential's Tier-2 queue.
//
//   - budget > 0: hard deadline = now + budget (RPM/TPM and concurrency).
//   - budget == 0 + concurrency mode: zero time.Time → "wait until ctx done"
//     so queued requests park for an in-flight slot instead of instantly
//     pace_timeout → failover (plan A / v4 wait-room semantics).
//   - budget == 0 + RPM/TPM: giveUp = now → immediate pace timeout if saturated
//     (keeps v4 zero-wait rate-bucket behaviour).
func (cf *credForwarder) acquireGiveUp(qr *QueuedRequest, gov Governor) time.Time {
	budget := cf.pipe.queueWaitBudget(qr)
	if budget > 0 {
		return time.Now().Add(budget)
	}
	// 2026-12-28 第二轮审计修复：复合模式的第一步也是并发等待（等槽），
	// 默认 budget=0 时必须与纯并发模式一样零 giveUp（等到 ctx 取消），
	// 否则返回 time.Now() 会让 redis 并发闸在抢槽前就判过期 ⇒ 默认配置 100% 拒流。
	// 复合模式第二步的 RPM 检查在 compositeGovernor 里对零 giveUp 用 5s 短超时。
	if gov.Mode() == ModeConcurrency || gov.Mode() == ModeRPMAndConcurrent {
		return time.Time{}
	}
	return time.Now()
}

// acquireMetricResult maps an Acquire outcome onto the closed-enum result
// labels of dispatch_governor_acquire_total (governor_metrics.go): success
// → ready, pacing timeout → saturated, everything else (governor
// unavailable, ctx canceled) → unknown. The mapping only feeds metrics;
// control flow uses the sentinel checks inline.
func acquireMetricResult(err error) string {
	switch {
	case err == nil:
		return "ready"
	case IsPaceTimeout(err):
		return "saturated"
	default:
		return "unknown"
	}
}

// applyThrottleCap feeds the rate-limit adaptive budget into the governor
// that actually enforces the credential's in-flight cap.
//
// ★ 只有实现了 DynamicCapper 的 governor 会被影响 ★（★ 目前是进程内的
//
//	concurrencyGovernor ★）⇒ ★ redis_enforce 后端的共享预算本轮不覆盖 ★
//	（★ 登记为遗留 L-3 ★）。
func (cf *credForwarder) applyThrottleCap(gov Governor) {
	reg := cf.pipe.ThrottleRegistry()
	if reg == nil {
		return
	}
	dc, ok := gov.(DynamicCapper)
	if !ok {
		return
	}
	eff := reg.EffectiveCap(cf.cred.CredentialID, cf.cred.ConcurrencyLimit)
	// ★ P-3（身份维度上限，★ 默认关闭 ★）：★ 指纹槽位是**身份池**、★ 不是
	//   并发闸 ★（★ 审计 F-1 ★）⇒ ★ 只有 owner 显式打开开关 ★，★ 才让它
	//   参与并发上限计算（★ 取更小者 ★）★。★ 它只能**压低**并发、★ 不会
	//   抬高 ⇒ ★ 风险是欠用、★ 不是超用 ★。
	if cf.pipe.config().RateLimitIdentityCapEnabled && cf.cred.FpSlotLimit > 0 {
		if cf.cred.FpSlotLimit < eff {
			eff = cf.cred.FpSlotLimit
		}
	}
	dc.SetDynamicCap(eff)
	metricThrottleEffectiveCap.WithLabelValues(strconv.Itoa(cf.cred.CredentialID)).Set(float64(eff))
}

// waitThrottle parks the request at the rate-limit admission gate until the
// credential's throttle window expires, the admission deadline passes, or the
// request context is cancelled.
//
// ★ 与既有停泊堆的差别（★ 审计 F-7 ★）：★ 本等待自带 ctx 取消 ⇒ ★ 客户端
//
//	断开 / 管道停机时**不留悬挂条目** ★（★ HeapRetryScheduler 没有取消 API
//	⇒ 条目会滞留 ★）。
func (cf *credForwarder) waitThrottle(ctx context.Context, qr *QueuedRequest) error {
	reg := cf.pipe.ThrottleRegistry()
	if reg == nil || !reg.IsThrottled(cf.cred.CredentialID) {
		return nil
	}
	giveUp := cf.throttleGiveUp(qr)
	start := time.Now()
	// ★ 2026-12-23（L464 轮 · 设计 D-2）：等待期间通过 thinking 通道回送
	//   「正在排队」状态（此前 waitThrottle 阻塞期间客户端只有 15s 心跳，
	//   看不到人类可读原因）。本 goroutine 此刻独占 qr（Tier-2 已交接）。
	if hold := reg.HoldUntil(cf.cred.CredentialID); hold.After(start) {
		wait := hold.Sub(start)
		cappedByDeadline := false
		if !giveUp.IsZero() && giveUp.Before(hold) {
			wait = giveUp.Sub(start)
			cappedByDeadline = true
		}
		if wait > 0 {
			model := qr.resolvedModel()
			msg := fmt.Sprintf("上游供应商限流，正在排队等待（约 %s 后重试）…", waitHint(wait))
			if cappedByDeadline {
				// 等待预算先于节流窗结束 ⇒ 到点会转 failover（切换节点），
				// 不是原地重试；文案必须如实说明。
				msg = fmt.Sprintf("上游供应商限流，正在排队等待（最多约 %s，超时将切换节点）…", waitHint(wait))
			}
			qr.notifyDispatch(DispatchNotice{
				Kind:             NoticeKindQueued,
				Message:          msg,
				ErrorKind:        string(errorsx.KindRateLimit),
				RetryAt:          hold,
				WaitHint:         waitHint(wait),
				FromCredentialID: cf.cred.CredentialID,
				ToCredentialID:   cf.cred.CredentialID,
				FromModel:        model,
				ToModel:          model,
				Vendor:           cf.cred.Vendor,
				Attempt:          qr.AttemptCount,
			})
		}
	}
	err := reg.Wait(ctx, cf.cred.CredentialID, giveUp)
	outcome := "released"
	switch {
	case err == nil:
	case errors.Is(err, ErrThrottleTimeout):
		outcome = "timeout"
	default:
		outcome = "canceled"
	}
	metricThrottleWait.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), outcome).Inc()
	metricThrottleWaitDuration.WithLabelValues(strconv.Itoa(cf.cred.CredentialID)).Observe(time.Since(start).Seconds())
	if err != nil {
		slog.Warn("dispatch: rate-limit throttle wait ended without admission",
			"credential_id", cf.cred.CredentialID,
			"request_id", qr.ID,
			"outcome", outcome,
			"waited_ms", time.Since(start).Milliseconds())
	}
	return err
}

// throttleGiveUp computes the admission deadline for the throttle wait.
//
// ★ 上界取「整轮 failover 预算」（★ failover_deadline.go ★）★：★ 排队时间
//
//	计入整轮预算 ⇒ ★ 排队不会把请求拖成无界等待 ★。
//
// ★ 若该预算被配置成 0（关闭）★ ⇒ 退化为「等节流窗结束」★（★ 窗口本身有
//
//	HoldMax 封顶 ★ ⇒ 仍然有界 ★）。
//
// ★ 另外叠加「队列等待预算」（★ MaxQueueWaitMS ★）★：★ 若运维显式配了它
//
//	⇒ ★ 等待不得超过它 ★（★ 与既有准入语义一致 ★）。
func (cf *credForwarder) throttleGiveUp(qr *QueuedRequest) time.Time {
	giveUp := cf.pipe.failoverDeadlineFor(qr)
	if budget := cf.pipe.queueWaitBudget(qr); budget > 0 {
		queueDeadline := time.Now().Add(budget)
		if giveUp.IsZero() || queueDeadline.Before(giveUp) {
			giveUp = queueDeadline
		}
	}
	return giveUp
}

func (cf *credForwarder) acquire(qr *QueuedRequest) (Governor, bool) {
	// Keep this Governor for the entire admission/attempt lifetime. ApplyPolicy
	// may swap cf.gov after admission, but only this instance owns the acquired
	// capacity or Redis lease.
	gov := cf.govLocked()
	attempt := qr.reserveAttempt(cf.cred)
	giveUp := cf.acquireGiveUp(qr, gov)
	ctx, cancel := context.WithCancel(ctxOf(qr))
	defer cancel()
	go func() {
		select {
		case <-cf.ctx.Done():
			cancel()
		case <-ctx.Done():
		}
	}()

	acquireStart := time.Now()

	// ★ 2026-12-22（限速准入闸轮 · 部件 B/D）★★：
	//   ① 把节流闸的**自适应并发帽**喂给真正执行并发控制的 governor；
	//   ② 若该凭据处于**限速窗**内 ⇒ ★ 在准入处**排队等待** ★
	//      （★ 自带 ctx 取消 ★ ⇒ 客户端断开 / 管道停机不留悬挂项 ★）。
	// ★ 顺序很重要：★ 排队在 Acquire **之前** ⇒ ★ 等待期间**不占**并发额度 ★
	//   ⇒ ★ 不会把「本来就不该打上游」的请求算进在飞水位 ★。
	cf.applyThrottleCap(gov)
	if err := cf.waitThrottle(ctx, qr); err != nil {
		qr.abandonReservedAttempt(attempt.AttemptID)
		depth := cf.depth.Add(-1)
		metricCredQueueDepth.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), cf.cred.ConcurrencyMode).Dec()
		cf.pipe.observeQueue(QueueObservation{Kind: QueueCredentialDepth, CredentialID: cf.cred.CredentialID, Mode: cf.cred.ConcurrencyMode, Depth: depth, Delta: -1, AbsoluteDepth: true})
		if ctxOf(qr).Err() != nil {
			cf.pipe.complete(qr, ForwardOutcome{Err: ctxOf(qr).Err()})
			return nil, false
		}
		if cf.ctx.Err() != nil {
			cf.pipe.complete(qr, ForwardOutcome{Err: ErrShutdown})
			return nil, false
		}
		// ★ 准入截止期到了 ⇒ 交给 failover（★ 可以切到兄弟节点 ★）。
		//   与 pace_timeout 同口径：★ 把该凭据标记为已试 ★ ⇒ ★ 逼着 mover
		//   换节点而不是在同一个被限流的节点上再排一次 ★。
		qr.markTriedCredential(cf.cred.CredentialID)
		qr.CredRetryCount = maxRetryBudget
		metricOverflow.WithLabelValues("throttle_timeout").Inc()
		cf.pipe.observeOverflow("throttle_timeout")
		cf.pipe.routeFailover(qr, ForwardOutcome{Err: err, ErrorKind: string(errorsx.KindRateLimit)})
		return nil, false
	}

	if err := gov.Acquire(ctx, qr, giveUp); err != nil {
		RecordAcquisitionResult(cf.pipe.governorBackendKind(), gov.Mode(),
			acquireMetricResult(err), time.Since(acquireStart).Seconds())
		qr.abandonReservedAttempt(attempt.AttemptID)
		depth := cf.depth.Add(-1)
		metricCredQueueDepth.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), cf.cred.ConcurrencyMode).Dec()
		cf.pipe.observeQueue(QueueObservation{Kind: QueueCredentialDepth, CredentialID: cf.cred.CredentialID, Mode: cf.cred.ConcurrencyMode, Depth: depth, Delta: -1, AbsoluteDepth: true})
		if ctxOf(qr).Err() != nil {
			cf.pipe.complete(qr, ForwardOutcome{Err: ctxOf(qr).Err()})
			return nil, false
		}
		if cf.ctx.Err() != nil {
			cf.pipe.complete(qr, ForwardOutcome{Err: ErrShutdown})
			return nil, false
		}
		if IsPaceTimeout(err) {
			// Mark credential as tried to prevent retry on same credential (P1 fix)
			qr.markTriedCredential(cf.cred.CredentialID)
			qr.CredRetryCount = maxRetryBudget
		}
		metricOverflow.WithLabelValues("pace_timeout").Inc()
		cf.pipe.observeOverflow("pace_timeout")
		cf.pipe.routeFailover(qr, ForwardOutcome{Err: err})
		return nil, false
	}

	// V3.1: Record T6 timestamp (credential queue dequeue, governor acquired)
	RecordAcquisitionResult(cf.pipe.governorBackendKind(), gov.Mode(),
		acquireMetricResult(nil), time.Since(acquireStart).Seconds())
	qr.SetT6_CredDequeued()
	attempt, committed := qr.commitReservedAttempt(attempt.AttemptID)
	if !committed {
		gov.Release(qr)
		depth := cf.depth.Add(-1)
		metricCredQueueDepth.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), cf.cred.ConcurrencyMode).Dec()
		cf.pipe.observeQueue(QueueObservation{Kind: QueueCredentialDepth, CredentialID: cf.cred.CredentialID, Mode: cf.cred.ConcurrencyMode, Depth: depth, Delta: -1, AbsoluteDepth: true})
		cf.pipe.complete(qr, ForwardOutcome{Err: errors.New("dispatch: missing reserved attempt")})
		return nil, false
	}
	// R51-F15: meter extra upstream calls issued inside this admission
	// (reqprobe retries, context-length recovery) back into the admitting
	// governor. nil when the governor has no ExtraCallRecorder capability.
	qr.OnExtraUpstreamCall = extraCallMeterFor(gov, qr)

	// V3.3-OBS OBS-B1 (2026-08-15): node_selected 动作事件（S7 前，最终选定
	// 节点——通过 governor 准入，即将开始转发）。
	cf.pipe.observeQueue(QueueObservation{Kind: QueueGovernorDegraded, CredentialID: cf.cred.CredentialID, Degraded: gov.Mode() == ModeDisabled})
	cf.pipe.liveActions.Emit(ctxOf(qr), liveactions.ActionEvent{
		RequestID:    qr.ID,
		Action:       liveactions.ActionNodeSelected,
		Model:        qr.resolvedModel(),
		CredentialID: cf.cred.CredentialID,
		Detail: map[string]string{
			"attempt": strconv.Itoa(attempt.AttemptNo),
		},
	})
	qr.emitObservation(Observation{
		Type:          ObservationNodeSelected,
		Stage:         StageNodeSelection,
		ResolvedModel: qr.resolvedModel(),
		Model:         attempt.Model,
		ProviderID:    attempt.ProviderID,
		Provider:      attempt.Provider,
		CredentialID:  attempt.CredentialID,
		Attempt:       copyAttemptRef(attempt),
	})

	if !qr.CredEnqueuedAt.IsZero() {
		metricCredQueueWait.WithLabelValues(strconv.Itoa(cf.cred.CredentialID)).Observe(qr.DequeuedAt.Sub(qr.CredEnqueuedAt).Seconds())
	}
	return gov, true
}

// attempt forwards one request after governor admission.
func (cf *credForwarder) attempt(qr *QueuedRequest, gov Governor) {
	defer cf.wg.Done()
	mode := cf.cred.ConcurrencyMode
	attempt, startedAt, started := qr.startAllocatedAttempt()
	if !started {
		gov.Release(qr)
		cf.pipe.complete(qr, ForwardOutcome{Err: errors.New("dispatch: missing allocated attempt")})
		return
	}
	// V4 R1.1: registry pending → in-flight at the dequeue-for-execution
	// boundary (spec §6: upstream attempts are in-flight). Bookkeeping
	// bypass — never gates the forward.
	cf.pipe.registry.MarkInFlight(qr.ID, startedAt)
	qr.emitObservation(Observation{
		Type:          ObservationAttemptStarted,
		Stage:         StageUpstream,
		ResolvedModel: qr.resolvedModel(),
		Model:         attempt.Model,
		ProviderID:    attempt.ProviderID,
		Provider:      attempt.Provider,
		CredentialID:  attempt.CredentialID,
		Attempt:       copyAttemptRef(attempt),
		OccurredAt:    startedAt,
	})
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("dispatch forward panic recovered",
				"request_id", qr.ID,
				"credential_id", cf.cred.CredentialID,
				"panic", recovered,
				// ★ 栈是定位这类 panic 的唯一线索：recover 只记 panic 值的话，
				// 现场只能看到「nil pointer dereference」而看不到位置。
				// 2026-11-17：曾被 squash 提交无声删掉，24h 审计还原。
				"stack", string(debug.Stack()))
			out := ForwardOutcome{Err: fmt.Errorf("forward panic: %v", recovered), ErrorKind: "forward_panic"}
			cf.pipe.emitAttemptFinished(qr, attempt.AttemptID, out)
			cf.pipe.complete(qr, out)
		}
	}()
	// Use the credential's CONFIGURED mode for all metric labels so labels are
	// consistent across queue-depth / dequeued / in-flight. Do NOT use
	// gov.Mode(): a concurrency credential with limit 0 degrades to a
	// noopGovernor whose Mode() returns "disabled", which would mismatch the
	// "concurrency" label used on the queue-depth gauge for the same credential.
	metricDequeued.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), mode).Inc()
	inFlight := cf.pipe.inFlight.Add(1)
	metricInFlight.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), mode).Inc()
	cf.pipe.observeQueue(QueueObservation{Kind: QueueInFlight, InFlight: inFlight, Delta: 1})
	// R73 §3 #6 (round 31): derive a per-attempt context so the lease
	// renewer can fail closed — on definitive lease loss the stream is
	// aborted instead of running on a slot the cluster no longer accounts
	// for. The derived context keeps the parent's client-disconnect
	// semantics; only the renewer's abort cancels it early.
	fwdCtx, cancelFwd := context.WithCancel(ctxOf(qr))
	defer cancelFwd()
	// R32 (P2-A, 12h 审计让行项采纳): executor 对 surviving-stream 的
	// upstream 上下文会 WithoutCancel 剥离 fwdCtx 的整条取消链（客户端断开
	// 与租约中止一起没了）。另铸一条只随租约中止触发的取消源钉进 value：
	// WithoutCancel 保留 value，executor 的 upstreamContext 把它并回
	// detached 流的 Done 集（见 domains/dispatch/detached_abort.go）。
	detachAbort, cancelDetachAbort := context.WithCancel(context.WithoutCancel(fwdCtx))
	defer cancelDetachAbort()
	fwdCtx = WithDetachedStreamAbort(fwdCtx, detachAbort)
	var stopLeaseRenewer func()
	if _, isRenewer := gov.(LeaseRenewer); isRenewer {
		stopLeaseRenewer = cf.startLeaseRenewer(fwdCtx, func() {
			cancelFwd()
			cancelDetachAbort()
		}, gov, qr)
	}
	var releaseOnce sync.Once
	releaseResources := func() {
		releaseOnce.Do(func() {
			// Stop renewing BEFORE freeing the slot: a renewal racing the
			// release could read a just-removed token and report a
			// spurious lease loss.
			if stopLeaseRenewer != nil {
				stopLeaseRenewer()
			}
			RecordRelease(cf.pipe.governorBackendKind(), gov.Mode(), "ready")
			gov.Release(qr)
			inFlight := cf.pipe.inFlight.Add(-1)
			metricInFlight.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), mode).Dec()
			cf.pipe.observeQueue(QueueObservation{Kind: QueueInFlight, InFlight: inFlight, Delta: -1})
		})
	}
	defer releaseResources()

	// cf.cred is the forwarder's creation-time CredentialRef snapshot. The
	// per-request SelectedCred is refreshed on every routing/switch decision and
	// is the only place that knows the current candidate's RawModel/BindingModel
	// (model change, or one credential serving several raw models of the same
	// client model — 2026-12-22 answerless failover round).
	fwdRef := cf.cred
	if sel := qr.SelectedCredentialSnapshot(); sel.CredentialID == cf.cred.CredentialID &&
		(strings.TrimSpace(sel.RawModel) != "" || strings.TrimSpace(sel.BindingModel) != "") {
		fwdRef = sel
	}
	out := cf.pipe.forwardFunc(fwdCtx, qr, fwdRef)

	// ★ 2026-12-22（限速准入闸轮）：★ 上游限流证据落账 ★ ——
	//   ★ 只有 errorsx.KindRateLimit（★ 「上游限流、且该节点应被惩罚」★）才
	//   开节流窗 ★；★ KindRateLimitObserved（★ 上游确实在说限流、★ 但**明确
	//   不惩罚节点** ★）**不开窗** ★ ⇒ ★ 否则会把「不罚节点」反转成「罚节点」★。
	if out.ErrorKind == string(errorsx.KindRateLimit) {
		cf.pipe.noteRateLimit(fwdRef.CredentialID, fwdRef.ConcurrencyLimit, out.RetryAfter)
	}

	// P1 fix: Release capacity based on first-byte boundary
	// - Pre-first-byte failure → release immediately (allow fast retry)
	// - Post-first-byte or success → delay release until after complete
	if !out.BytesSent && out.Err != nil {
		releaseResources() // Early release for pre-first-byte failures
	}

	cf.pipe.emitAttemptFinished(qr, attempt.AttemptID, out)

	if out.Err == nil {
		metricForwarded.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), "success").Inc()
		// ★ 2026-12-22（限速准入闸轮）：★ 上游成功 ⇒ 自适应预算回补 ★
		//   （★ 这是节流闸不会变成单调棘轮的唯一恢复路径 ★）。
		cf.pipe.noteSuccess(fwdRef.CredentialID, fwdRef.ConcurrencyLimit)
		releaseResources() // Publish in-flight zero before waking Submit.
		cf.pipe.complete(qr, out)
		return
	}
	if out.BytesSent {
		// Bytes already left the client: do NOT switch nodes (ADR-Disp-003).
		metricForwarded.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), "fail_postfirstbyte").Inc()
		releaseResources() // Publish in-flight zero before waking Submit.
		cf.pipe.complete(qr, out)
		return
	}
	// Pre-first-byte failure: capacity already released above
	metricForwarded.WithLabelValues(strconv.Itoa(cf.cred.CredentialID), "fail_prefirstbyte").Inc()
	cf.pipe.routeFailover(qr, out)
}

func (p *Pipeline) emitAttemptFinished(qr *QueuedRequest, attemptID string, out ForwardOutcome) {
	attempt, outcome, errorKind, endedAt, ok := qr.finishAttempt(attemptID, out)
	if !ok {
		return
	}
	event := Observation{
		Type:          ObservationAttemptSucceeded,
		Stage:         StageUpstream,
		ResolvedModel: qr.resolvedModel(),
		Model:         attempt.Model,
		ProviderID:    attempt.ProviderID,
		Provider:      attempt.Provider,
		CredentialID:  attempt.CredentialID,
		Attempt:       copyAttemptRef(attempt),
		Outcome:       OutcomeSuccess,
		OccurredAt:    endedAt,
	}
	if out.Err != nil {
		event.Type = ObservationAttemptFailed
		event.Outcome = outcome
		event.ErrorKind = errorKind
		event.HTTPStatus = out.HTTPStatus
	}
	qr.emitObservation(event)
}
