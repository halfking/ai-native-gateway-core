package dispatch

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// rate_limit_queue.go —— 限流排队轮（2026-12-23 · L465 轮 · 设计 D-1）。
//
// ★ 背景（★ 设计文档 F-6/F-7 ★）：★ 一轮 failover 走到「无兄弟可切 +
// 无模型可换」的终态时，触发 429 的那个请求本身**直接失败**；本轮把它
// 收成「有界排队等待后再走一轮路由」：
//
//	429 → 同节点退避重试 → 切兄弟 → 换模型 → 仍无路可走
//	    → tryRateLimitQueue（本文件）：停泊 retryScheduler（RetryAt = now + delay）
//	    → 到期 onRetryDue：只重置本轮已试集合，重新 dispatch 走完整路由
//
// ★ 有界性（★ 三重上界 ★）★：
//	· 整轮 wall-clock：failoverDeadlineFor（默认 180s）；
//	· 尝试上限：maxAttempts（100，AttemptCount）；
//	· 轮次上限：Config.RateLimitQueueMaxRounds（默认 24）。
//
// ★ 只对 errorsx.KindRateLimit 排队 ★（与节流闸口径一致）：KindRateLimitObserved
// 明确「上游在说限流但不罚节点」⇒ 不为它开窗、也不为它排队。
//
// ★ 本文件先落地**纯函数** planRateLimitQueue（可被虚拟时钟仿真直接驱动），
// 接线（tryRateLimitQueue / onRetryDue / forwarder / executor）在仿真通过后接入。

const (
	// DefaultRateLimitQueuePollMS is the default minimum wait between two
	// rate-limit queue rounds (ms). Bounded inside the 180s failover budget
	// with round cap 24 (24×5s = 120s).
	DefaultRateLimitQueuePollMS = 5000
	// DefaultRateLimitQueueMaxRounds is the default per-request cap on
	// rate-limit queue rounds.
	DefaultRateLimitQueueMaxRounds = 24
)

// rateLimitQueuePlan is the pure decision of one rate-limit queue round.
type rateLimitQueuePlan struct {
	// Park reports whether the request should be parked for another round.
	Park bool
	// Delay is the calculated wait (max of poll interval, remaining throttle
	// window, clamped upstream Retry-After).
	Delay time.Duration
	// RetryAt is the due time (now + Delay).
	RetryAt time.Time
	// NextRound is RateLimitQueueCount+1 when Park is true.
	NextRound int
	// Reason explains a refusal ("not_rate_limit" | "disabled" |
	// "attempt_cap" | "rounds" | "deadline" | "nil_request").
	Reason string
}

// rateLimitQueueReasonDeadline etc. are the refusal reasons surfaced to
// metrics/logs so "why did the queue not park" is answerable.
const (
	rateLimitQueueReasonNotRateLimit = "not_rate_limit"
	rateLimitQueueReasonDisabled     = "disabled"
	rateLimitQueueReasonAttemptCap   = "attempt_cap"
	rateLimitQueueReasonRounds       = "rounds"
	rateLimitQueueReasonDeadline     = "deadline"
	rateLimitQueueReasonNilRequest   = "nil_request"
)

// planRateLimitQueue decides whether a request whose failover round ended on
// a rate_limit failure should be parked in the rate-limit queue.
//
// Pure function: all time inputs are explicit so a discrete-event simulation
// (virtual clock + real ThrottleRegistry) can drive the exact production
// decision without sleeping. holdUntil zero means "no readable throttle
// window"; deadline zero means the failover budget is disabled.
func planRateLimitQueue(qr *QueuedRequest, out ForwardOutcome, cfg Config, now, holdUntil, deadline time.Time) rateLimitQueuePlan {
	if qr == nil {
		return rateLimitQueuePlan{Reason: rateLimitQueueReasonNilRequest}
	}
	kind := firstNonEmpty(out.ErrorKind, qr.LastFailover.ErrorKind)
	if kind == "" && out.Err != nil {
		kind = classifyError(out.Err)
	}
	if kind != string(errorsx.KindRateLimit) {
		return rateLimitQueuePlan{Reason: rateLimitQueueReasonNotRateLimit}
	}
	if !cfg.RateLimitQueueEnabled {
		return rateLimitQueuePlan{Reason: rateLimitQueueReasonDisabled}
	}
	if qr.AttemptCount >= maxAttempts {
		return rateLimitQueuePlan{Reason: rateLimitQueueReasonAttemptCap}
	}
	maxRounds := cfg.RateLimitQueueMaxRounds
	if maxRounds <= 0 {
		maxRounds = DefaultRateLimitQueueMaxRounds
	}
	if qr.RateLimitQueueCount >= maxRounds {
		return rateLimitQueuePlan{Reason: rateLimitQueueReasonRounds}
	}
	pollMS := cfg.RateLimitQueuePollMS
	if pollMS <= 0 {
		pollMS = DefaultRateLimitQueuePollMS
	}
	delay := time.Duration(pollMS) * time.Millisecond
	// Wait at least until the credential's shared throttle window expires so
	// the resumed round does not fire into a still-open window.
	if !holdUntil.IsZero() && holdUntil.After(now) {
		if wait := holdUntil.Sub(now); wait > delay {
			delay = wait
		}
	}
	// Respect an explicit upstream Retry-After hint, clamped to the throttle
	// window cap so a pathological header cannot park the request forever.
	if out.RetryAfter > 0 {
		hint := out.RetryAfter
		if maxHold := time.Duration(cfg.RateLimitThrottleHoldMaxMS) * time.Millisecond; maxHold > 0 && hint > maxHold {
			hint = maxHold
		}
		if hint > delay {
			delay = hint
		}
	}
	retryAt := now.Add(delay)
	if !deadline.IsZero() && !retryAt.Before(deadline) {
		return rateLimitQueuePlan{
			Delay:   delay,
			RetryAt: retryAt,
			Reason:  rateLimitQueueReasonDeadline,
		}
	}
	return rateLimitQueuePlan{
		Park:      true,
		Delay:     delay,
		RetryAt:   retryAt,
		NextRound: qr.RateLimitQueueCount + 1,
	}
}

// tryRateLimitQueue parks a request whose failover round ended on a
// rate_limit failure for one more routing round (D-1). Returns true when the
// request was parked (the caller must return without completing); false
// means the caller should fall through to its legacy terminal path.
//
// Wired at the two terminal branches of tryModelChangeOutcome: ① model
// change disabled (PlanNoRoute → failed) and ② no alternative model left
// (PlanModelChange → no_alternative). The terminal 429 contract is preserved
// when this returns false (budget/rounds/attempts exhausted or switch off).
func (p *Pipeline) tryRateLimitQueue(qr *QueuedRequest, out ForwardOutcome) bool {
	if p == nil || qr == nil {
		return false
	}
	if qr.completed.Load() || qr.abandoned.Load() || ctxOf(qr).Err() != nil {
		return false
	}
	cfg := p.config()
	now := time.Now()
	cred := qr.selectedCredential()
	var holdUntil time.Time
	if p.throttle != nil {
		holdUntil = p.throttle.HoldUntil(cred.CredentialID)
	}
	plan := planRateLimitQueue(qr, out, cfg, now, holdUntil, p.failoverDeadlineFor(qr))
	if !plan.Park {
		switch plan.Reason {
		case rateLimitQueueReasonRounds, rateLimitQueueReasonDeadline, rateLimitQueueReasonAttemptCap:
			metricFailover.WithLabelValues("rate_limit_queue_exhausted").Inc()
			slog.Info("dispatch: rate-limit queue refused",
				"request_id", qr.ID,
				"model", qr.resolvedModel(),
				"credential_id", cred.CredentialID,
				"reason", plan.Reason,
				"rounds", qr.RateLimitQueueCount,
				"attempts", qr.AttemptCount)
		}
		return false
	}
	if p.retryScheduler == nil {
		// Legacy/unit compositions without a timed scheduler keep the
		// pre-2026-12-23 immediate-terminal behavior (rollback-safe).
		return false
	}
	// The pending flag/count must be visible to onRetryDue BEFORE the
	// scheduler can fire — set them before Schedule (mirrors
	// CapacityRetryCount in scheduleCapacityRetry).
	prevRounds := qr.RateLimitQueueCount
	qr.RateLimitQueueCount = plan.NextRound
	qr.RateLimitQueuePending = true
	// ★ 2026-12-23（12h 审计轮 F-1 修正 · 与 scheduleSameCredRetry 同源）★：
	//   Schedule() 一返回，该请求对另一个 failover worker 可见
	//   （picker → onRetryDue → dispatch → failoverCh → worker）⇒ **发布之后**
	//   再读 request 的可变字段就是与那个 worker 竞争。
	//   ⇒ 这里把「要用的 request 状态」在发布前取成快照。
	//   （emitObservation / recordDecision 自身持 journeyMu / journalMu，
	//     不属于该竞争面；notice 序号已改原子计数器。）
	reqID := qr.ID
	attempts := qr.attemptCountSnapshot()
	// ★ LastFailover 是 recordDecision 在 journalMu 下写的投影字段 ⇒ 无锁读它
	//   与另一个 failover worker 的写构成竞争 ⇒ 加锁取快照、★ 且在发布前取。
	prevErrorKind := qr.lastFailoverErrorKind()
	qr.retryNotice.begin()
	defer qr.retryNotice.finish()
	if !p.reserveRetry(qr) || !p.retryScheduler.Schedule(qr, plan.RetryAt) {
		qr.retryNotice.releaseSlot()
		qr.RateLimitQueuePending = false
		qr.RateLimitQueueCount = prevRounds
		metricFailover.WithLabelValues("rate_limit_queue_exhausted").Inc()
		slog.Info("dispatch: rate-limit queue refused",
			"request_id", qr.ID,
			"model", qr.resolvedModel(),
			"credential_id", cred.CredentialID,
			"reason", "scheduler_full")
		return false
	}
	maxRounds := cfg.RateLimitQueueMaxRounds
	if maxRounds <= 0 {
		maxRounds = DefaultRateLimitQueueMaxRounds
	}
	at := plan.RetryAt
	qr.emitObservation(Observation{
		Type:          ObservationRetryScheduled,
		Stage:         StageRetrying,
		ResolvedModel: qr.resolvedModel(),
		Model:         qr.resolvedModel(),
		ProviderID:    int64(cred.ProviderID),
		Provider:      cred.Vendor,
		CredentialID:  int64(cred.CredentialID),
		Attempt:       qr.lastAttemptRef(),
		RetryReason:   "rate_limit_queue",
		RetryAt:       &at,
	})
	qr.recordDecision(JournalEntry{
		Model:        qr.resolvedModel(),
		CredentialID: cred.CredentialID,
		ProviderID:   cred.ProviderID,
		Vendor:       cred.Vendor,
		// Reuse the existing retry_same_cred journal vocabulary so every
		// consumer of NextActionKind (journal→journey bridge, dimension
		// index) keeps its closed enum without a new value.
		Action:     NextActionRetrySameCred,
		ErrorKind:  firstNonEmpty(out.ErrorKind, prevErrorKind, string(errorsx.KindRateLimit)),
		HTTPStatus: out.HTTPStatus,
		Attempt:    attempts,
		At:         now,
	})
	p.registry.MarkRetryScheduled(qr.ID, plan.RetryAt)
	p.queueMirror.MirrorRetryAt(qr.ID, plan.RetryAt)
	p.dimensionIndex.UpdateWaitSnapshot(reqID, attempts, plan.RetryAt, NextActionRetrySameCred, now)
	metricFailover.WithLabelValues("rate_limit_queue").Inc()
	qr.notifyDispatch(DispatchNotice{
		Kind:             NoticeKindQueued,
		Message:          fmt.Sprintf("上游供应商限流，正在排队等待（约 %s 后重试，第 %d/%d 次限流排队）…", waitHint(plan.Delay), plan.NextRound, maxRounds),
		ErrorKind:        firstNonEmpty(out.ErrorKind, string(errorsx.KindRateLimit)),
		RetryAt:          plan.RetryAt,
		WaitHint:         waitHint(plan.Delay),
		FromCredentialID: cred.CredentialID,
		ToCredentialID:   cred.CredentialID,
		FromModel:        qr.resolvedModel(),
		ToModel:          qr.resolvedModel(),
		Vendor:           cred.Vendor,
		Attempt:          attempts,
	})
	slog.Info("dispatch: rate-limit queue parked",
		"request_id", qr.ID,
		"model", qr.resolvedModel(),
		"credential_id", cred.CredentialID,
		"round", plan.NextRound,
		"max_rounds", maxRounds,
		"delay_ms", plan.Delay.Milliseconds(),
		"retry_at", plan.RetryAt)
	return true
}

// resetRateLimitQueueRound clears the per-round tried bookkeeping when a
// rate-limit queue round becomes due so the request can re-route the same
// nodes. TriedModels is deliberately NOT cleared: model-level exhaustion
// stays global for this request (no cross-model infinite loop).
func resetRateLimitQueueRound(qr *QueuedRequest) {
	if qr == nil {
		return
	}
	qr.TriedCredentials = make(map[int]struct{})
	qr.TriedCandidates = make(map[string]struct{})
	qr.CredAttempts = make(map[int]int)
	qr.CredRetryCount = 0
}
