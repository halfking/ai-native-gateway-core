package dispatch

import (
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/liveactions"
)

// failoverItem pairs a request with the pre-firstbyte error that caused the
// forwarder to hand it to the ③ mover.
type failoverItem struct {
	qr  *QueuedRequest
	out ForwardOutcome
}

// runFailover is a ③ Failover Mover worker.
//
// Shutdown (audit 2026-09-05 C-#2): every item still buffered in failoverCh
// when stopCh fires is completed with ErrShutdown instead of being orphaned —
// a dropped qr means its Submit caller blocks on qr.ResultCh until ctx
// expiry. Mirrors runDispatcher's shutdownDrainDispatchIn. See
// TestStopDrainsFailoverChResidue.
func (p *Pipeline) runFailover() {
	defer p.wg.Done()
	for {
		select {
		case it, ok := <-p.failoverCh:
			if !ok {
				return
			}
			if p.shutdown.Load() {
				// stopCh is already closed and the select randomly picked the
				// receive branch: buffered residue. Complete directly instead
				// of walking the failover ladder on a stopped pipeline.
				p.complete(it.qr, ForwardOutcome{Err: ErrShutdown})
				continue
			}
			// C-#14 (audit round2): the failover ladder runs planner/router
			// callbacks; recover per item so one panic cannot kill the worker
			// goroutine and the process (same pattern as forwarder.attempt).
			func() {
				defer func() {
					if recovered := recover(); recovered != nil {
						slog.Error("failover worker panic recovered",
							"request_id", it.qr.ID, "panic", recovered)
						p.complete(it.qr, ForwardOutcome{
							Err:       fmt.Errorf("failover panic: %v", recovered),
							ErrorKind: "failover_panic",
						})
					}
				}()
				p.move(it.qr, it.out)
			}()
		case <-p.stopCh:
			p.shutdownDrainFailover()
			return
		}
	}
}

// shutdownDrainFailover completes every item still buffered in failoverCh
// with ErrShutdown (audit 2026-09-05 C-#2).
//
// Ordering guarantee: the sole producers of failoverCh are the
// credForwarder loop goroutines (routeFailover from acquire/attempt).
// Waiting for them FIRST — after a credMu barrier that makes the producer
// set final (newCredForwarder is only reached via getOrCreateForwarder under
// credMu with a shutdown guard) — guarantees nothing is handed to failoverCh
// after the drain observes it empty. forwarderWg.Done fires after the loop's
// cf.wg.Wait, so in-flight attempt goroutines (which may also call
// routeFailover) are included.
func (p *Pipeline) shutdownDrainFailover() {
	p.credMu.Lock()
	p.credMu.Unlock() // barrier: producer set is now final (no new forwarders)
	p.forwarderWg.Wait()
	for {
		select {
		case it := <-p.failoverCh:
			p.complete(it.qr, ForwardOutcome{Err: ErrShutdown})
		default:
			return
		}
	}
}

// move implements the failover ladder (decisions in planner.go, V6-W1.6 R11):
//  1. same-credential retry while under the request retry budget (deferred
//     until retry_at when a RetryScheduler is wired, v4 T3-8);
//  2. switch to another available credential under the same provider/model;
//  3. cross-provider credential switch only when the request allows it;
//  4. model-change only when both global and request-level switches allow it;
//  5. terminal → complete with the aggregate exhaustion error when every
//     model×node combination was tried (R2.4: combination exhaustion takes
//     TERMINATION PRIORITY over the 100-attempt budget), otherwise with the
//     real upstream error.
//
// The attempt cap (maxAttempts) is enforced at each CONTINUATION step below
// rather than at the top of the ladder: when the combination is exhausted the
// ladder's terminal sites fire first, so exhaustion always wins over budget
// (UT-FO-05).
func (p *Pipeline) move(qr *QueuedRequest, out ForwardOutcome) {
	// Cancellation race guard (audit 2026-09-05 C-#1): Submit's ctx.Done path
	// may have already CAS-won complete() and stamped the terminal journal
	// entry in the caller's goroutine while this item sat in failoverCh. The
	// journal/counts/attempt fields recordDecision mutates are unsynchronized,
	// so a mover that lost the terminal race must not touch them (it also must
	// not burn another attempt/slot for a caller that already left).
	if qr == nil || qr.completed.Load() || qr.abandoned.Load() {
		return
	}
	err := out.Err
	cred := qr.selectedCredential()
	model := qr.resolvedModel()
	// (1) Same-credential retry — planner decision: skipped for
	// credential-fatal errors (retrying a quota-exhausted / auth-revoked
	// credential deterministically re-yields the same upstream rejection,
	// wasting a concurrency slot and delaying the switch to a healthy
	// sibling; mirrors the legacy executor loop's errorsx.IsCredentialFatal
	// → continue path, executor.go:3510).
	d := PlanAfterFailure(qr, out, p.config())
	// ★ 2026-12-21（R1 观测补点）：半开候选失败时 planner 返回
	// Reason="half_open_failed" 且 Action=""（不再同凭据重试、落到换凭据）。
	// 此前这个原因只存在于单测里 —— **没有日志、没有计数** ⇒ 「盯
	// half_open_failed 计数」在生产上恒为 0（不可观测）⇒ 半开的失败面
	// 无法做 24h 观察。这里补一条指标 + 一条日志（与 175 行那条同样只读决策）。
	if d.Reason == "half_open_failed" {
		metricFailover.WithLabelValues("half_open_failed").Inc()
		slog.Info("dispatch: half-open attempt failed, switching without same-credential retry",
			"request_id", qr.ID,
			"model", model,
			"credential_id", cred.CredentialID,
			"provider_id", cred.ProviderID,
			"error_kind", out.ErrorKind,
			"http_status", out.HTTPStatus,
			"attempts", qr.AttemptCount)
	}
	// ★ 2026-11-29（节点无感切换轮）：容量类信号（上游 429/503「并发 / TPM
	//   超限」）在规划层落在「同节点重试」族 ⇒ 梯子先在**同一个满载节点**上
	//   再等两轮（5s、10s 档）才切走。211 实证（9.5h）：同节点重试 20 次里
	//   17 次再次失败，每次白等 6~17 秒；而换节点的 40 次中位只需 0.16 秒。
	//   节点说「我此刻满了」不等于请求有错 —— 有空闲兄弟就先切过去，
	//   没有兄弟才回到同节点重试（单节点模型的恢复能力不变）。
	capacityFirst, peekedRefs := p.peekCapacitySwitch(qr, out, d)
	// C-#12 recheck（peek 里的 routeFunc 是跨包长回调）：期间赢得终态竞争的
	// 取消必须胜出 —— 输掉竞争的 mover 不得再碰 qr。
	if qr.completed.Load() || qr.abandoned.Load() {
		return
	}
	switch d.Action {
	case NextActionRetrySameCred:
		if capacityFirst {
			// 兄弟能马上接手 ⇒ 跳过同节点重试，直接进 (2/3)；路由结果复用 peek。
			break
		}
		qr.CredRetryCount++
		metricFailover.WithLabelValues("cred_retry").Inc()
		// v6 G-Ⅴ (回队打标) + W1.6 R9 (执行轨迹): journal the previous
		// round's error kind, the model/node that failed, and the decided
		// next action before the request parks back into the pending set.
		// recordDecision refreshes LastFailover as the journal-tail projection.
		qr.recordDecision(JournalEntry{
			Model:        model,
			CredentialID: cred.CredentialID,
			ProviderID:   cred.ProviderID,
			Vendor:       cred.Vendor,
			Action:       NextActionRetrySameCred,
			ErrorKind:    firstNonEmpty(out.ErrorKind, classifyError(err)),
			HTTPStatus:   out.HTTPStatus,
			Attempt:      qr.AttemptCount,
		})
		if qr.OnNodeSwitchSummary != nil {
			qr.OnNodeSwitchSummary(failoverSummary(out.ErrorKind, out.HTTPStatus, "retry"))
		}
		// V3.3-OBS OBS-B1 (2026-08-15): node_switch 动作事件，retry=true、
		// retry_seq 递增时前端打特别标（24 号 §1）。
		p.emitNodeSwitch(qr, cred.CredentialID, cred.CredentialID, "cred_retry", true, qr.CredRetryCount)
		if p.scheduleSameCredRetry(qr, out, err) {
			return
		}
		// Re-enqueue failed (queue full) → fall through to credential switch.
	case NextActionFailed:
		// The planner refused the continuation. An answerless upstream
		// terminal that reached this branch has exhausted its retry and
		// candidate ladder (2026-12-22: it is no longer first-occurrence
		// terminal): complete with the real error and kind so the journal
		// reads failed(empty_response) and the client gets the real cause
		// instead of an attempt-cap envelope.
		if out.AnswerlessTerminal && d.Reason == errorsx.ReasonAnswerlessTerminal {
			p.terminateOnAnswerlessTerminal(qr, out)
			return
		}
		// R12 attempt_cap: the planner refused the continuation.
		p.terminateOnAttemptCap(qr, out)
		return
	}

	// (2/3) Switch credential under the current model, honoring provider scope.
	fromCredID := cred.CredentialID
	fromProviderID := cred.ProviderID
	refs := peekedRefs
	if !capacityFirst {
		// 2026-12-22（answerless 无感切换轮）：先只标记「失败的候选」
		// （凭据 + raw model 对）。同一凭据可能还有别的 raw model 候选
		// （211 minimax-m3.1-flash：同一凭据 42 下的 Flash 与 Flash-Preview）
		// ——整体标记凭据会把它们一并排除，切换就永远不会发生。
		qr.markTriedCandidate(cred)
	}
	p.invalidateSessionAffinity(qr, fromCredID)
	qr.CredRetryCount = 0

	if !capacityFirst {
		// 2026-09-01 P0 fix: plan the switch BEFORE journaling so we can record
		// complete from/to endpoints in one entry. This preserves the journal
		// contract that recordDecision updates LastFailover to the tail entry.
		refs, _ = p.routeFunc(ctxOf(qr), qr)
		// C-#12 recheck: the entry guard predates routeFunc, a long cross-package
		// callback (Router.PlanCandidatesPinned). A cancel that won the terminal
		// CAS while it ran must win here too.
		if qr.completed.Load() || qr.abandoned.Load() {
			return
		}
	}
	next, scoped := PlanSwitchCred(qr, refs)
	for _, id := range scoped {
		qr.markTriedCredential(id)
	}
	// 只有在真正离开这把凭据（切到另一个凭据）或本模型已无候选时，才把旧
	// 凭据整体标记为已试；同凭据换 raw model 不标记（保留同凭据兄弟候选的
	// 可路由性），跨凭据切换则保持旧语义（后续重路由不得再选旧凭据）。
	if next == nil || next.CredentialID != fromCredID {
		qr.markTriedCredential(fromCredID)
	}

	// v6 G-Ⅴ + W1.6 R9: the credential-exhaustion round is journaled before
	// hunting for the sibling so the tail always reflects the LAST executed node.
	// 2026-09-01 P0 fix: populate FromCredentialID/ToCredentialID so the
	// journal→journey bridge can emit valid EventNodeSwitched events.
	journalEntry := JournalEntry{
		Model:            model,
		CredentialID:     fromCredID,
		ProviderID:       fromProviderID,
		Vendor:           cred.Vendor,
		Action:           NextActionSwitchCred,
		ErrorKind:        firstNonEmpty(out.ErrorKind, classifyError(err)),
		HTTPStatus:       out.HTTPStatus,
		Attempt:          qr.AttemptCount,
		FromCredentialID: fromCredID,
		FromProviderID:   fromProviderID,
	}
	if next != nil {
		// Found a switch target: fill To fields
		journalEntry.ToCredentialID = next.CredentialID
		journalEntry.ToProviderID = next.ProviderID
	}
	qr.recordDecision(journalEntry)

	if next == nil {
		// No sibling credential available under this model → model change.
		p.tryModelChangeOutcome(qr, out)
		return
	}

	for {
		// Already consumed next from the first plan above
		if next == nil {
			next, scoped = PlanSwitchCred(qr, refs)
			for _, id := range scoped {
				qr.markTriedCredential(id)
			}
			if next == nil {
				break
			}
		}
		ref := *next
		next = nil // consume the planned switch

		// Continuation step: the attempt budget guards it (R12).
		if AttemptBudgetLeft(qr) <= 0 {
			p.terminateOnAttemptCap(qr, out)
			return
		}
		fromCred := qr.selectedCredential().CredentialID
		fromModel := qr.resolvedModel()
		p.selectCredential(qr, ref)
		metricFailover.WithLabelValues("cred_switch").Inc()
		// Prepare the switch notice while this goroutine still owns qr; it
		// is delivered only after the enqueue succeeds (see below).
		switchNotice := qr.prepareNotice(DispatchNotice{
			Kind:             NoticeKindNodeSwitch,
			Message:          failoverSummary(out.ErrorKind, out.HTTPStatus, "switch"),
			ErrorKind:        firstNonEmpty(out.ErrorKind, classifyError(err)),
			FromCredentialID: fromCred,
			ToCredentialID:   ref.CredentialID,
			FromModel:        fromModel,
			ToModel:          qr.resolvedModel(),
			Vendor:           ref.Vendor,
			Attempt:          qr.AttemptCount,
		})
		// V3.3-OBS OBS-B1 (2026-08-15): node_switch 动作事件（跨凭据切换）。
		p.emitNodeSwitch(qr, fromCred, ref.CredentialID, "cred_switch", false, 0)
		qr.emitObservation(Observation{
			Type:             ObservationNodeSwitched,
			Stage:            StageRetrying,
			ResolvedModel:    fromModel,
			Model:            fromModel,
			ProviderID:       int64(ref.ProviderID),
			Provider:         ref.Vendor,
			CredentialID:     int64(ref.CredentialID),
			FromCredentialID: int64(fromCred),
			ToCredentialID:   int64(ref.CredentialID),
			Attempt:          qr.lastAttemptRef(),
			SwitchReason:     "cred_switch",
		})
		if p.tryEnqueueCred(ref, qr) {
			if qr.OnNodeSwitchSummary != nil {
				qr.OnNodeSwitchSummary(failoverSummary(out.ErrorKind, out.HTTPStatus, "switch"))
			}
			// v6 G-Ⅲ: route-switch notice rides the thinking channel so the
			// client sees the failover without it entering the conversation.
			// The notice was prepared (seq-stamped) BEFORE the Tier-2 handoff
			// so this goroutine no longer reads mutable qr state after the
			// forwarder took ownership.
			qr.deliverNotice(switchNotice)
			return
		}
		qr.markTriedCandidate(ref)
	}

	// (4) All credentials under this model exhausted → model-change.
	slog.Info("dispatch: all credentials exhausted under model, trying model-change",
		"request_id", qr.ID, "model", qr.resolvedModel(),
		"tried_creds", len(qr.TriedCredentials))
	p.tryModelChangeOutcome(qr, out)
}

// capacitySignalKind reports whether the error kind is the upstream's
// "I am at capacity right now" signal (429/503/529 concurrent-limit,
// overload-shaped 5xx): the node is not broken and the request is not wrong —
// this node simply has no room at this moment, which says nothing about a
// sibling.
func capacitySignalKind(kind errorsx.ErrorKind) bool {
	switch kind {
	case errorsx.KindConcurrent, errorsx.KindUpstreamOverloaded:
		return true
	default:
		return false
	}
}

// answerlessSwitchSignal reports whether the failure is an answerless upstream
// terminal (the stream reached its own terminal without an assistant answer).
// 2026-12-22（answerless 无感切换轮）：与容量信号同款优先切兄弟 —— 同一请求
// 在另一个候选上可能给出答案（如另一 raw model / 另一凭据），先在原节点上
// 重试只会再烧一轮生成。
func answerlessSwitchSignal(out ForwardOutcome) bool {
	return out.AnswerlessTerminal && errorsx.ErrorKind(out.ErrorKind) == errorsx.KindEmptyResponse
}

// peekCapacitySwitch reports whether a capacity-signal failure should skip the
// planner's same-node retry because a sibling can take over right now, and
// returns the routed refs for the switch stage to reuse.
//
// ★ 2026-11-29（节点无感切换轮）：errorsx 把 concurrent / upstream_overloaded
//
//	归入「可同节点重试」族（瞬断类通用口径），于是上游回「并发 / TPM 超限」
//	时梯子先在同一个满载节点上再排两轮队才切走。有兄弟时这是纯等待。
//
// 实现约束（两条都是为了「切换的代价与修前完全一样」）：
//   - RouteFunc 只过滤「已试」凭据 ⇒ 要问「还有谁」，必须先把失败凭据标记
//     为已试再路由。没有兄弟就把标记撤回（同一同步段内、mover 独占 qr），
//     调用方照旧走同节点重试 —— 容量信号不是放弃唯一节点的理由。
//   - 路由结果原样交给 (2/3) 复用 ⇒ 一次切换仍然只有一次 routeFunc 调用、
//     一条 credential_selected 事件。
//
// 返回 true 且 refs 非空时调用方必须直接进入切换阶段；期间若请求已终态
// （取消赢了竞争），同样返回 true 让调用方的 recheck 立即退出。
func (p *Pipeline) peekCapacitySwitch(qr *QueuedRequest, out ForwardOutcome, d Decision) (bool, []CredentialRef) {
	if qr == nil || d.Action != NextActionRetrySameCred {
		return false, nil
	}
	if !capacitySignalKind(errorsx.ErrorKind(out.ErrorKind)) && !answerlessSwitchSignal(out) {
		return false, nil
	}
	cred := qr.selectedCredential()
	_, hadCandidate := qr.TriedCandidates[candidateKeyOf(cred)]
	qr.markTriedCandidate(cred)
	refs, _ := p.routeFunc(ctxOf(qr), qr)
	if qr.completed.Load() || qr.abandoned.Load() {
		return true, refs
	}
	ready := make([]CredentialRef, 0, len(refs))
	for i := range refs {
		// 与 PlanSwitchCred 同一判据：未试过 + 供应商域允许。候选级比较让
		// 同凭据下的其它 raw model 候选仍可接手（RouteFunc 可能未按候选过滤）。
		if qr.hasTriedCandidate(refs[i]) {
			continue
		}
		if !providerSwitchAllowed(qr, refs[i].ProviderID) {
			continue
		}
		// 「马上接手」还得排得进它的队列：兄弟的 Tier-2 队列也满了 ⇒ 视同没有
		// 兄弟，留在原节点重试（与修前一致）—— 否则切过去以后入队失败，请求
		// 会一路落到换模型/终态，反而比修前更差。判据与 selectAndEnqueue 同款。
		if f := p.getForwarderIfExists(refs[i].CredentialID); f != nil && !f.HasCapacity() {
			continue
		}
		ready = append(ready, refs[i])
	}
	if len(ready) == 0 {
		if !hadCandidate { // 只撤回自己刚打的那一刀（同节点重试后该候选仍可路由）
			qr.unmarkTriedCandidate(cred)
		}
		return false, nil
	}
	// 真正要离开这把凭据时才整体标记旧凭据（跨凭据切换保持旧语义）；同凭据
	// 换 raw model 时只保留候选级标记，不排除同凭据兄弟候选。
	if ready[0].CredentialID != cred.CredentialID {
		qr.markTriedCredential(cred.CredentialID)
	}
	return true, ready
}

func failoverSummary(errorKind string, status int, action string) string {
	kind := firstNonEmpty(errorKind, "upstream_error")
	if action == "switch" && isQuotaErrorKind(kind) {
		return "upstream node quota exhausted; switching to the next available node"
	}
	if kind == "empty_response" {
		if action == "switch" {
			return "上游未返回答案（empty_response），正在切换到下一个可用节点..."
		}
		return "上游未返回答案（empty_response），正在重试..."
	}
	statusText := ""
	if status > 0 {
		statusText = " (HTTP " + strconv.Itoa(status) + ")"
	}
	if action == "retry" {
		return "上游请求暂时失败（" + kind + statusText + "），正在重试..."
	}
	return "上游请求失败（" + kind + statusText + "），正在切换到备用节点..."
}

func isQuotaErrorKind(errorKind string) bool {
	switch errorKind {
	case "quota", "quota_balance", "quota_periodic", "quota_permanent", "quota_exhausted",
		"upstream_quota_balance", "upstream_quota_periodic", "upstream_quota_permanent":
		return true
	default:
		return false
	}
}

// scheduleSameCredRetry emits the retry_scheduled journey event and either
// parks the request until retry_at (RetryScheduler wired, v4 T3-8) or
// re-enqueues immediately (legacy behavior). Returns true when the request
// left the mover (scheduled or enqueued).
func (p *Pipeline) scheduleSameCredRetry(qr *QueuedRequest, out ForwardOutcome, err error) bool {
	cred := qr.selectedCredential()
	observation := Observation{
		Type:          ObservationRetryScheduled,
		Stage:         StageRetrying,
		ResolvedModel: qr.resolvedModel(),
		Model:         qr.resolvedModel(),
		ProviderID:    int64(cred.ProviderID),
		Provider:      cred.Vendor,
		CredentialID:  int64(cred.CredentialID),
		Attempt:       qr.lastAttemptRef(),
		RetryReason:   firstNonEmpty(out.ErrorKind, classifyError(err)),
	}
	errorKind := observation.RetryReason
	if p.retryScheduler != nil && ctxOf(qr).Err() == nil {
		// P0-C retry budget runs BEFORE any event emission: in enforce mode an
		// over-budget refusal falls through to the sibling ladder without
		// emitting retry_scheduled at all (nothing was scheduled).
		// P0-C 验收轮修正（2026-10-28）：首版此处 return p.tryEnqueueCred(cred,
		// qr) —— 拒绝后又同凭据立即入队，梯子结构与放行完全相同 ⇒ 仿真实测
		// 总上游尝试次数 off=shadow=enforce=600，预算 enforce 零效果（方案
		// 原文「超预算的重试直接走 failover 换凭据而不是等退避」与
		// observeRetryBudget 自己的注释说的都是落到换凭据梯子）。
		// return false ⇒ 调用方落入既有 switch-credential 梯子（含队列满
		// 同款路径）：超预算重试不再等退避也不在同凭据上继续烧尝试。
		if !p.observeRetryBudget(qr) {
			qr.notifyDispatch(p.retryNotice(qr, out, err, time.Time{}, errorKind))
			return false
		}
		// Timed retry: registry parks back to pending with retry_at
		// (spec §6), the event carries retry_at, and the scheduler re-injects
		// the request at the due time.
		// P0-C (audit 2026-10-28 §4): ±20% jitter desynchronizes parked
		// cohorts so a same-instant upstream outage cannot re-fire as a
		// synchronized retry wave (thundering herd).
		retryAt := time.Now().Add(ApplyRetryJitter(NextRetryDelay(qr.CredRetryCount, out.RetryAfter), nil))
		at := retryAt
		observation.RetryAt = &at
		qr.emitObservation(observation)
		p.registry.MarkRetryScheduled(qr.ID, retryAt)
		p.queueMirror.MirrorRetryAt(qr.ID, retryAt)
		if p.retryScheduler.Schedule(qr, retryAt) {
			// v6 G-Ⅲ/G-Ⅴ: waiting notice + pending projection.
			p.dimensionIndex.UpdateWait(qr, retryAt, NextActionRetrySameCred, time.Now())
			qr.notifyDispatch(p.retryNotice(qr, out, err, retryAt, errorKind))
			return true
		}
		// Scheduler refused (closed) → fall back to the immediate enqueue
		// without re-emitting the event above.
		qr.notifyDispatch(p.retryNotice(qr, out, err, time.Time{}, errorKind))
		return p.tryEnqueueCred(cred, qr)
	}
	qr.emitObservation(observation)
	qr.notifyDispatch(p.retryNotice(qr, out, err, time.Time{}, errorKind))
	return p.tryEnqueueCred(cred, qr)
}

// observeRetryBudget is the P0-C retry-budget counter (shadow first): when a
// same-credential retry is about to park, compare the aggregate in-flight
// gauge against the Envoy-form budget
//
//	budget = active×25% + 10   (hotconfig: llmgw_dispatch_retry_budget_percent /
//	                           llmgw_dispatch_retry_budget_floor)
//
// exceeded_total{mode} counts over-budget sightings; enforce=1 ALSO returns
// false for the scheduler path so the caller falls through to its existing
// immediate switch-credential ladder (a refused admission is always safe —
// the scheduler is best-effort and never the owner of record). Shadow mode
// (default, enforce off) only counts: observe first, enforce later.
func (p *Pipeline) observeRetryBudget(qr *QueuedRequest) bool {
	cfg := p.config()
	if cfg.RetryBudgetPercent <= 0 {
		return true // budget disabled (percent 0/negative ⇒ legacy unlimited)
	}
	budget := int64(p.inFlight.Load())*int64(cfg.RetryBudgetPercent)/100 + int64(cfg.RetryBudgetFloor)
	parked := int64(p.retryScheduler.Len())
	if parked < budget {
		return true
	}
	mode := "shadow"
	if cfg.RetryBudgetEnforce {
		mode = "enforce"
		metricRetryBudgetExceeded.WithLabelValues(mode).Inc()
		return false
	}
	metricRetryBudgetExceeded.WithLabelValues(mode).Inc()
	return true
}

// retryNotice builds the same-credential retry notice (v6 G-Ⅲ).
func (p *Pipeline) retryNotice(qr *QueuedRequest, out ForwardOutcome, err error, retryAt time.Time, errorKind string) DispatchNotice {
	cred := qr.selectedCredential()
	model := qr.resolvedModel()
	notice := DispatchNotice{
		Kind:             NoticeKindRetry,
		Message:          failoverSummary(out.ErrorKind, out.HTTPStatus, "retry"),
		ErrorKind:        errorKind,
		FromCredentialID: cred.CredentialID,
		ToCredentialID:   cred.CredentialID,
		FromModel:        model,
		ToModel:          model,
		Vendor:           cred.Vendor,
		Attempt:          qr.CredRetryCount,
	}
	if !retryAt.IsZero() {
		notice.RetryAt = retryAt
		notice.WaitHint = waitHint(time.Until(retryAt))
		notice.Message = fmt.Sprintf("%s（等待 %s 后第 %d 次重试）",
			notice.Message, notice.WaitHint, qr.CredRetryCount)
	}
	return notice
}

// onRetryDue is the RetryScheduler pickup: the parked request re-enters
// in-flight (UT-DQ-04) and is re-enqueued on its scheduled credential.
func (p *Pipeline) onRetryDue(qr *QueuedRequest, retryAt time.Time) {
	if qr == nil || qr.completed.Load() || qr.abandoned.Load() {
		return // already terminal or caller left (client cancel raced the timer)
	}
	if p.shutdown.Load() {
		p.complete(qr, ForwardOutcome{Err: ErrShutdown})
		return
	}
	if ctxOf(qr).Err() != nil {
		p.complete(qr, ForwardOutcome{Err: ctxOf(qr).Err()})
		return
	}
	p.registry.MarkInFlight(qr.ID, time.Now())
	p.queueMirror.ClearRetryAt(qr.ID)

	// Distinguish capacity retry from error retry
	if qr.CapacityRetryCount > 0 {
		// Capacity retry → re-route to all credentials (don't fix to one credential)
		p.dispatch(qr)
	} else {
		// Error retry → re-enqueue to the same credential
		if !p.tryEnqueueCred(qr.selectedCredential(), qr) {
			// R1.3: admission refused at re-enqueue → immediate overflow.
			p.complete(qr, ForwardOutcome{Err: &OverflowError{Reason: "cred_queue_full", RetryAfter: DefaultOverflowRetryAfter}})
		}
	}
}

// terminateOnAttemptCap is the global safety net: cap total forward attempts
// so a request can never churn an unbounded candidate set. The terminal
// outcome is built by the planner (attemptCapOutcome, R12): the aggregate
// exhaustion envelope (ADR-Disp-006 mapping) stamped with the attempt_cap
// reason so the journal terminal entry reads failed(attempt_cap).
func (p *Pipeline) terminateOnAttemptCap(qr *QueuedRequest, out ForwardOutcome) {
	metricOverflow.WithLabelValues("attempt_cap").Inc()
	p.observeOverflow("attempt_cap")
	slog.Warn("dispatch: attempt cap reached, giving up",
		"request_id", qr.ID, "attempts", qr.AttemptCount,
		"tried_creds", len(qr.TriedCredentials))
	p.complete(qr, attemptCapOutcome(qr, out))
}

// terminateOnAnswerlessTerminal completes the request once an answerless
// upstream terminal has exhausted same-node retries and candidate failover
// (2026-12-22; previously it ended on the first attempt). Unlike
// terminateOnAttemptCap it is not an overflow: ErrorKind passes through, the
// cause is wrapped in ErrAnswerlessTerminal (and in the aggregate
// ExhaustedError like every terminal that made attempts), and no overflow
// counter is bumped. The model-change ladder is deliberately not offered: the
// node is available and behaved, and the client asked for this model — the
// fix is in the request shape, which the executor's client error spells out.
func (p *Pipeline) terminateOnAnswerlessTerminal(qr *QueuedRequest, out ForwardOutcome) {
	metricAnswerlessTerminal.WithLabelValues(qr.resolvedModel()).Inc()
	slog.Info("dispatch: upstream ended without an assistant answer, ending request after retry/failover exhausted",
		"request_id", qr.ID,
		"model", qr.resolvedModel(),
		"provider_id", qr.selectedCredential().ProviderID,
		"credential_id", qr.selectedCredential().CredentialID,
		"attempts", qr.AttemptCount)
	terminal := out
	terminal.Err = exhaustedTerminal(qr, fmt.Errorf("%w: %w", ErrAnswerlessTerminal, terminalErr(out.Err)))
	p.complete(qr, terminal)
}

func (p *Pipeline) retryBudget(qr *QueuedRequest) int {
	return retryBudgetOf(qr, p.config())
}

func terminalErr(err error) error {
	if err != nil {
		return err
	}
	return ErrNoRoute
}

// emitNodeSwitch emits the node_switch action event (V3.3-OBS OBS-B1,
// 24 号 §2: from/to/reason/retry/retry_seq)。
func (p *Pipeline) emitNodeSwitch(qr *QueuedRequest, fromCred, toCred int, reason string, retry bool, retrySeq int) {
	if p == nil || qr == nil {
		return
	}
	p.liveActions.Emit(ctxOf(qr), liveactions.ActionEvent{
		RequestID:    qr.ID,
		Action:       liveactions.ActionNodeSwitch,
		Model:        qr.resolvedModel(),
		CredentialID: toCred,
		Retry:        retry,
		RetrySeq:     retrySeq,
		Detail: map[string]string{
			"from_credential_id": strconv.Itoa(fromCred),
			"to_credential_id":   strconv.Itoa(toCred),
			"reason":             reason,
		},
	})
}
