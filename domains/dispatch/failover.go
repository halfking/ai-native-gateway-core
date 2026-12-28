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
	qr.lastFailure = out
	cred := qr.selectedCredential()
	model := qr.resolvedModel()
	// ★ 2026-12-22（审计轮 · F2）：这次失败消耗该**节点**（凭据）的一次上游
	//   额度 —— 节点预算用满 ⇒ 该节点的全部 raw model 候选一并退出路由面
	//   （否则同凭据多 raw model 时，同一节点会被请求 2×raw model 数次）。
	//   准入拒绝（熔断打开 / 指纹槽饱和）**没有出站**，不消耗额度。
	if !errorsx.IsGatewayAdmissionRejection(errorsx.ErrorKind(out.ErrorKind)) {
		qr.recordCredAttempt(cred.CredentialID)
	}
	// ★ 2026-12-22（L460／第 329 轮 · R-1）：整轮 failover 总时长预算闸。
	//   预算耗尽后不再重试/切凭据/换模型，直接用**真实错误 kind** 终态。
	if p.failoverDeadlineExceeded(qr, time.Now()) {
		p.terminateOnFailoverDeadline(qr, out)
		return
	}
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
	// ★ 2026-12-22（节点重试/循环轮）：统一重试阶梯为「每个节点先重试一次
	//   （共 2 次请求，间隔 ≥5s）→ 再切下一个可用节点 → 走完一个循环或成功」。
	//   旧版对容量信号 / answerless 终端走 peekCapacitySwitch「优先切兄弟」，
	//   会跳过同节点的唯一一次重试，与新策略不一致；现在所有可重试失败都先
	//   走完本节点的重试预算（plan 层决定），预算耗尽才进入 (2/3) 切换。
	switch d.Action {
	case NextActionRetrySameCred:
		// ★ 2026-12-22（审计轮 · F2）：同节点的第 2 次请求优先投给**同凭据的
		//   兄弟 raw model**（仅 answerless 形态）。生产证据：211 上凭据 42 同时
		//   服务 MiniMax-M3.1-Flash 与 MiniMax-M3.1-Flash-Preview，而对同一个
		//   空答案调用重复请求必然再失败一次（211 21 天 0 次救回）⇒ 与其把节点
		//   的最后一次额度烧在同一个必然失败的调用上，不如换一把同节点的钥匙。
		//   节点总次数不变（仍是「每节点 2 次请求」），只是这两次不必是同一
		//   个 raw model。
		if sibling, ok := p.siblingRawModelCandidate(qr, cred, out); ok {
			qr.markTriedCandidate(cred)
			p.selectCredential(qr, sibling)
			// thinking 通道告知客户端「换目标了」——与历史上的同凭据换 raw
			// model 切换同款口径（node_switch，From/To 凭据相同）。
			qr.notifyDispatch(DispatchNotice{
				Kind:             NoticeKindNodeSwitch,
				Message:          fmt.Sprintf("上游未返回答案（empty_response），正在切换到同一节点的另一个模型（%s → %s）重试...", cred.RawModel, sibling.RawModel),
				ErrorKind:        firstNonEmpty(out.ErrorKind, classifyError(err)),
				FromCredentialID: cred.CredentialID,
				ToCredentialID:   sibling.CredentialID,
				FromModel:        qr.resolvedModel(),
				ToModel:          qr.resolvedModel(),
				Vendor:           sibling.Vendor,
				Attempt:          qr.CredRetryCount + 1,
			})
			cred = sibling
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
		qr.notifySwitchSummary(failoverSummary(out.ErrorKind, out.HTTPStatus, "retry"))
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
		//
		// ★ 2026-12-22（12h 审计轮 · F1）：**两个 reason 都要接**。
		//   原先只判 `d.Reason == errorsx.ReasonAnswerlessTerminal`，但那个
		//   reason 只有在中央策略自己走到 ActionFailTerminal 时才产生 ⇒
		//   attempt cap 的早退（planner.go:300 `AttemptCount >= maxAttempts`
		//   ⇒ reasonAttemptCap）会**抢先**命中 ⇒ answerless 请求在 attempt cap
		//   上丢失 ErrAnswerlessTerminal 信封 ⇒ 执行器的
		//   `errors.Is(err, dispatch.ErrAnswerlessTerminal)` 不命中 ⇒ 客户端
		//   拿不到 400 + retryable=false + 可执行办法，被降级成 503/transient。
		//   ⇒ answerless 形态（out.AnswerlessTerminal）无论 planner 给出哪个
		//   终态 reason，都走 answerless 专属收官，保留真实 ErrorKind。
		if out.AnswerlessTerminal && (d.Reason == errorsx.ReasonAnswerlessTerminal || d.Reason == reasonAttemptCap) {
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
	// 2026-12-22（answerless 无感切换轮）：先只标记「失败的候选」
	// （凭据 + raw model 对）。同一凭据可能还有别的 raw model 候选
	// （211 minimax-m3.1-flash：同一凭据 42 下的 Flash 与 Flash-Preview）
	// ——整体标记凭据会把它们一并排除，切换就永远不会发生。
	qr.markTriedCandidate(cred)
	p.invalidateSessionAffinity(qr, fromCredID)
	qr.CredRetryCount = 0

	// 2026-09-01 P0 fix: plan the switch BEFORE journaling so we can record
	// complete from/to endpoints in one entry. This preserves the journal
	// contract that recordDecision updates LastFailover to the tail entry.
	refs, _ := p.routeFunc(ctxOf(qr), qr)
	// C-#12 recheck: the entry guard predates routeFunc, a long cross-package
	// callback (Router.PlanCandidatesPinned). A cancel that won the terminal
	// CAS while it ran must win here too.
	if qr.completed.Load() || qr.abandoned.Load() {
		return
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

		// ★ 2026-12-22（L460／第 329 轮 · R-1）：总时长预算耗尽 ⇒ 不再开
		//   新的上游尝试（保留真实 kind 终态）。
		if p.failoverDeadlineExceeded(qr, time.Now()) {
			p.terminateOnFailoverDeadline(qr, out)
			return
		}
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
		// Publishing the request also publishes the notice. A fast sibling
		// could otherwise commit headers while this worker was updating them.
		qr.pendingSwitch = &switchNotice
		if p.tryEnqueueCred(ref, qr) {
			return
		}
		qr.pendingSwitch = nil // admission failed; this worker still owns qr
		// 2026-12-22（节点重试/循环轮）：入队被拒（队列满）不得把该候选标成
		// 已试 —— 否则这个可用节点一次都没试就被跳过，违背「所有可用节点都
		// 要试过」。改为原地等待容量（5s 一轮，预算耗尽才升级换模型/终态），
		// 候选保持未试状态供下一轮路由再次选中。
		if p.shutdown.Load() {
			p.complete(qr, ForwardOutcome{Err: ErrShutdown})
			return
		}
		slog.Info("dispatch: credential queue full during switch, parking capacity wait",
			"request_id", qr.ID, "credential_id", ref.CredentialID, "model", qr.resolvedModel())
		p.scheduleCapacityRetry(qr)
		return
	}

	// (4) All credentials under this model exhausted → model-change.
	slog.Info("dispatch: all credentials exhausted under model, trying model-change",
		"request_id", qr.ID, "model", qr.resolvedModel(),
		"tried_creds", len(qr.TriedCredentials))
	p.tryModelChangeOutcome(qr, out)
}

// siblingRawModelCandidate returns an untried sibling raw model served by the
// same credential, when the upstream returned an answerless terminal and the
// credential still has node budget left.
//
// ★ 2026-12-22（审计轮 · F2）：「每节点最多 2 次请求」是节点级约束，而
//
//	候选级排除只覆盖 (凭据, raw model) 对 —— 生产上同一凭据可服务多个 raw
//	model（211：凭据 42 ⇒ Flash + Flash-Preview）⇒ 若不显式分配，节点的第 2
//	次额度会被烧在同一个必然重复失败的调用上。空答案形态尤其明显：211 21 天
//	11,496 次空答案尝试里，同节点重试与兄弟切换 0 次救回 ⇒ 同一 raw model
//	的重复调用是纯浪费，把这次额度交给同节点的兄弟 raw model 才有信息增益。
//
// 只在「answerless 终端」形态启用：其它形态（网络/5xx）的第 2 次请求应当
// 原样重试同一个 raw model（上游瞬态与具体模型无关）。
func (p *Pipeline) siblingRawModelCandidate(qr *QueuedRequest, cred CredentialRef, out ForwardOutcome) (CredentialRef, bool) {
	if qr == nil || p == nil {
		return CredentialRef{}, false
	}
	if !out.AnswerlessTerminal || errorsx.ErrorKind(out.ErrorKind) != errorsx.KindEmptyResponse {
		return CredentialRef{}, false
	}
	if qr.credAttemptBudgetLeft(cred.CredentialID) <= 0 {
		return CredentialRef{}, false
	}
	refs, err := p.routeFunc(ctxOf(qr), qr)
	if err != nil {
		return CredentialRef{}, false
	}
	for _, ref := range refs {
		if ref.CredentialID != cred.CredentialID {
			continue
		}
		if ref.RawModel == cred.RawModel {
			continue
		}
		if qr.hasTriedCandidate(ref) {
			continue
		}
		return ref, true
	}
	return CredentialRef{}, false
}

func failoverSummary(errorKind string, status int, action string) string {
	kind := firstNonEmpty(errorKind, "upstream_error")
	if action == "switch" && isQuotaErrorKind(kind) {
		return "upstream node quota exhausted; switching to the next available node"
	}
	// ★ 2026-12-23（L464 轮 · 设计 D-4）：限流专用文案（三面共用）。只新增
	//   rate_limit 分支，upstream_down 等既有文案保持逐字不变（钉测）。
	if kind == "rate_limit" {
		if action == "switch" {
			return "上游供应商限流（HTTP 429），正在切换到备用节点..."
		}
		return "上游供应商限流（HTTP 429），正在排队等待重试..."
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
	// ★ 2026-12-22（L460／第 329 轮 · R-1）：总时长预算已耗尽 ⇒ 不再等
	//   退避（保留真实 kind 终态）。
	if p.failoverDeadlineExceeded(qr, time.Now()) {
		p.terminateOnFailoverDeadline(qr, out)
		return true
	}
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
	if p.retryScheduler != nil {
		// 2026-12-22：客户端已取消/断开 ⇒ 不再出站有限等待或切换。
		if ctxOf(qr).Err() != nil {
			p.complete(qr, ForwardOutcome{Err: ctxOf(qr).Err()})
			return true
		}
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
		// 2026-12-22 硬下限：抖动可能把 5s 首档压到 4s，违背「重试间隔至少
		// 5 秒」的产品口径 ⇒ 抖动后再次钳到 retryBaseDelay 之下不落。
		delay := ApplyRetryJitter(NextRetryDelay(qr.CredRetryCount, out.RetryAfter), nil)
		if delay < retryBaseDelay {
			delay = retryBaseDelay
		}
		retryAt := time.Now().Add(delay)
		// ★ 2026-12-22（L460／第 329 轮 · R-1）：唤醒时刻已越过总预算 ⇒
		//   不等一轮必然超时的退避，直接按真实 kind 终态。
		if p.failoverDeadlineBlocks(qr, retryAt) {
			p.terminateOnFailoverDeadline(qr, out)
			return true
		}
		at := retryAt
		observation.RetryAt = &at
		qr.emitObservation(observation)
		p.registry.MarkRetryScheduled(qr.ID, retryAt)
		p.queueMirror.MirrorRetryAt(qr.ID, retryAt)
		// ★ 2026-12-23（12h 审计轮 F-1 修正）：★ **发布前**取齐全部快照 ——
		//   Schedule() 一返回，该请求对另一个 failover worker 可见
		//   （picker → onRetryDue → dispatch → failoverCh → worker）⇒ 发布之后
		//   再读 qr 的可变字段就是与那个 worker 竞争。
		//   实测（go test -race ./domains/dispatch/）：qr.CredRetryCount 的写
		//   （failover.go:249 换凭据分支）与读（本函数内 retryNotice）报出
		//   "WARNING: DATA RACE"，且 deterministic 复现。
		//   ⇒ 修法取【判据层】：把「读 request 状态」全部移到发布之前，
		//   发布之后只投递**已盖好序号的**通知（deliverNotice 只读 request 的
		//   不可变字段 ID / OnDispatchNotice）。
		reqID := qr.ID
		attempts := qr.attemptCountSnapshot()
		notice := qr.prepareNotice(p.retryNotice(qr, out, err, retryAt, errorKind))
		qr.retryNotice.begin()
		defer qr.retryNotice.finish()
		if p.reserveRetry(qr) && p.retryScheduler.Schedule(qr, retryAt) {
			// v6 G-Ⅲ/G-Ⅴ: waiting notice + pending projection.
			p.dimensionIndex.UpdateWaitSnapshot(reqID, attempts, retryAt, NextActionRetrySameCred, time.Now())
			qr.deliverNotice(notice)
			return true
		}
		qr.retryNotice.releaseSlot()
		// 2026-12-22：调度器拒绝（已关闭 / 堆满）时**不得**退化为立即重试
		// （旧实现直接 tryEnqueueCred ⇒ 0s 间隔）。返回 false 让调用方进入
		// 兄弟切换/终态梯子，保证任何重试都不小于 5s。
		qr.notifyDispatch(p.retryNotice(qr, out, err, time.Time{}, errorKind))
		return false
	}
	// Legacy composition without a RetryScheduler (unit tests only): keep the
	// historical immediate re-enqueue so dependency-free pipelines still work.
	// Production always wires NewDefaultRetryScheduler in main_dispatch_pipeline.
	qr.emitObservation(observation)
	qr.notifyDispatch(p.retryNotice(qr, out, err, time.Time{}, errorKind))
	if p.tryEnqueueCred(cred, qr) {
		return true
	}
	if p.shutdown.Load() {
		p.complete(qr, ForwardOutcome{Err: ErrShutdown})
		return true
	}
	// Queue full: park the capacity wait instead of skipping the node.
	p.scheduleCapacityRetry(qr)
	return true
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
func (p *Pipeline) onRetryDue(qr *QueuedRequest, _ time.Time) {
	if qr != nil {
		qr.retryNotice.after(func() { p.startRetry(qr) })
	}
}

// Keep the notice and the following dispatch in one continuation: the
// writer must be released before the next attempt can touch its headers.
// Even a capacity retry may emit a notice while selecting a new route.
func (p *Pipeline) startRetry(qr *QueuedRequest) {
	slot := qr.retryNotice.takeSlot()
	if slot == nil {
		p.resumeRetry(qr)
		return
	}
	// Stop takes modelMu after setting shutdown and before waiting for wg.
	// As with model drainers, no new worker can join beyond that barrier.
	p.modelMu.Lock()
	if p.shutdown.Load() {
		p.modelMu.Unlock()
		<-slot
		p.complete(qr, ForwardOutcome{Err: ErrShutdown})
		return
	}
	p.wg.Add(1)
	p.modelMu.Unlock()
	go func() {
		defer p.wg.Done()
		defer func() {
			<-slot
			if recovered := recover(); recovered != nil {
				p.complete(qr, ForwardOutcome{Err: fmt.Errorf("retry panic: %v", recovered), ErrorKind: "dispatch_panic"})
			}
		}()
		p.resumeRetry(qr)
	}()
}

func (p *Pipeline) resumeRetry(qr *QueuedRequest) {
	if qr.completed.Load() || qr.abandoned.Load() {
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
	// ★ 2026-12-22（L460／第 329 轮 · R-1）：热配置把预算调小后，已停泊的
	//   重试到期时可能已越过总预算 ⇒ 不再出站，按真实 kind 终态。
	if p.failoverDeadlineExceeded(qr, time.Now()) {
		p.terminateOnFailoverDeadline(qr, lastFailureOutcome(qr))
		return
	}
	p.registry.MarkInFlight(qr.ID, time.Now())
	p.queueMirror.ClearRetryAt(qr.ID)

	// ★ 2026-12-23（L464 轮 · 设计 D-1）：限流排队轮到期 ⇒ 清本轮已试集合、
	//   发 thinking 恢复通知、重新走完整路由（健康节点优先）。
	if qr.RateLimitQueuePending {
		qr.RateLimitQueuePending = false
		resetRateLimitQueueRound(qr)
		cred := qr.selectedCredential()
		model := qr.resolvedModel()
		slog.Info("dispatch: rate-limit queue resumed",
			"request_id", qr.ID,
			"model", model,
			"credential_id", cred.CredentialID,
			"round", qr.RateLimitQueueCount)
		qr.notifyDispatch(DispatchNotice{
			Kind:             NoticeKindRetry,
			Message:          "上游供应商限流等待结束，正在重新尝试…",
			ErrorKind:        string(errorsx.KindRateLimit),
			FromCredentialID: cred.CredentialID,
			ToCredentialID:   cred.CredentialID,
			FromModel:        model,
			ToModel:          model,
			Vendor:           cred.Vendor,
			Attempt:          qr.AttemptCount,
		})
		if p.shutdown.Load() {
			p.complete(qr, ForwardOutcome{Err: ErrShutdown})
			return
		}
		if err := ctxOf(qr).Err(); err != nil {
			p.complete(qr, ForwardOutcome{Err: err})
			return
		}
		p.dispatch(qr)
		return
	}

	// Distinguish capacity retry from error retry
	if qr.CapacityRetryCount > 0 {
		// Capacity retry → re-route to all credentials (don't fix to one credential)
		p.dispatch(qr)
	} else {
		// Error retry → re-enqueue to the same credential
		if !p.tryEnqueueCred(qr.selectedCredential(), qr) {
			if p.shutdown.Load() {
				p.complete(qr, ForwardOutcome{Err: ErrShutdown})
				return
			}
			// 2026-12-22：重试到期时队列刚好满 ⇒ 不再直接失败（OverflowError
			// 会终结请求），改为容量等待 5s 后再路由，保留候选与重试机会。
			p.scheduleCapacityRetry(qr)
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
