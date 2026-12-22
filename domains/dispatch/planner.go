package dispatch

import (
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// Planner (V6-W1.6 R11, docs/架构优化v6/09-ir-class-journal-decoupling.md):
// the PURE decision layer between the state layer (QueuedRequest markers:
// DueAt/Class/Tried*/Counts/Journal/LastFailover) and the queue-management
// pipeline. Planner functions read qr/outcome/candidates and return the next
// Decision; they never mutate state, perform I/O, take locks or spawn
// goroutines (invariant 5: same inputs → same Decision). The pipeline only
// executes Decisions — enqueue/park/complete/notify.
//
// Behavioral equivalence with the pre-planner failover ladder is pinned by
// the full dispatch test suite (hard gate: zero test modifications).

// Decision is the planner output consumed by the pipeline executor.
type Decision struct {
	// Action is the decided next step. "" means "fall through": the caller
	// continues to the next ladder stage (credential switch → model change
	// → terminal).
	Action NextActionKind
	// NextCred is the switch_cred target (Action == switch_cred).
	NextCred *CredentialRef
	// NextModel is the switch_model target (Action == switch_model).
	NextModel string
	// RetryAt is the wake-up time for wait-class actions (capacity_wait).
	RetryAt time.Time
	// Reason documents the trigger (error_kind / no_route / capacity /
	// attempt_cap …) for tests, logs and the journal vocabulary.
	Reason string
	// Terminal carries the final outcome for terminal Decisions
	// (Action == failed); the executor completes the request with it.
	Terminal *ForwardOutcome
}

// reasonAttemptCap is the R12 terminal vocabulary: the 100-attempt budget is
// the single authoritative limit (AttemptCount); a capped request ends with
// a failed(attempt_cap) journal entry.
const reasonAttemptCap = "attempt_cap"

// Capacity-wait pacing (main flow D): 5s × 12 rounds = 60s of queue-full
// polling before the ladder escalates to model-change.
const (
	capacityRetryDelay = 5 * time.Second
	maxCapacityRetries = 12
)

// AttemptBudgetLeft (R12) reports the forwards remaining under the
// maxAttempts=100 cap: first try + retries + node switches + model switches
// all count. AttemptCount is the limit authority; ActionCounts are a
// classification view (≤1 skew allowed: pace_timeout never sends).
func AttemptBudgetLeft(qr *QueuedRequest) int {
	if qr == nil {
		return maxAttempts
	}
	return maxAttempts - qr.AttemptCount
}

// retryBudgetOf resolves the same-credential retry budget: the
// request-level override (RetryPerCredential ≥ 0) wins over the pipeline
// config.
func retryBudgetOf(qr *QueuedRequest, cfg Config) int {
	if qr != nil && qr.RetryPerCredential >= 0 {
		return qr.RetryPerCredential
	}
	if cfg.RetryPerCredential >= 0 {
		return cfg.RetryPerCredential
	}
	return 0
}

func decisionHistoryOf(qr *QueuedRequest) errorsx.DecisionHistory {
	if qr == nil {
		return errorsx.DecisionHistory{}
	}
	// audit 2026-09-11: take ONE locked snapshot — the previous unlocked
	// len(qr.AttemptJournal) raced recordDecision's append/shift and could
	// disagree with the snapshot iterated below.
	snapshot := qr.JournalSnapshot()
	history := errorsx.DecisionHistory{LastSeq: len(snapshot)}
	for _, entry := range snapshot {
		history.PriorAttempts = append(history.PriorAttempts, errorsx.PriorAttempt{
			Seq: entry.Seq, AttemptNo: entry.Attempt, Model: entry.Model,
			ProviderID: entry.ProviderID, CredentialID: entry.CredentialID,
			Kind: errorsx.ErrorKind(entry.ErrorKind), Action: centralAction(entry.Action),
		})
	}
	cred := qr.selectedCredential()
	resolvedModel := qr.resolvedModel()
	for credentialID := range qr.TriedCredentials {
		history.TriedNodes = append(history.TriedNodes, errorsx.ActionNode{
			Model: resolvedModel, ProviderID: cred.ProviderID, CredentialID: credentialID,
		})
	}
	for model := range qr.TriedModels {
		history.TriedModels = append(history.TriedModels, model)
	}
	if len(history.PriorAttempts) > 0 {
		last := history.PriorAttempts[len(history.PriorAttempts)-1]
		history.Terminal = last.Action == errorsx.ActionFailTerminal || last.Action == errorsx.ActionClientCanceled
	}
	return history
}

func centralAction(action NextActionKind) errorsx.NextAction {
	switch action {
	case NextActionRetrySameCred:
		return errorsx.ActionRetrySameNode
	case NextActionSwitchCred:
		return errorsx.ActionSwitchNode
	case NextActionSwitchModel:
		return errorsx.ActionSwitchNode
	case NextActionCompleted:
		return errorsx.ActionFailTerminal
	case NextActionCanceled:
		return errorsx.ActionClientCanceled
	case NextActionFailed:
		return errorsx.ActionFailTerminal
	default:
		return ""
	}
}

func isCentralPolicyKind(kind errorsx.ErrorKind) bool {
	switch kind {
	case errorsx.KindTransient, errorsx.KindTimeout, errorsx.KindNetwork,
		errorsx.KindRateLimit, errorsx.KindAuth, errorsx.KindQuota,
		errorsx.KindUpstreamDown, errorsx.KindCanceled, errorsx.KindClientBug,
		// 2026-11-02：request_rejected 必须登记在这里。
		//
		// 本函数是**闭集**：不在表里的 kind 会被下面的
		// `kind = errorsx.KindTransient` **重写**——而 KindTransient 正是
		// 2026-11-02 事故的放大器形态（盲重试 + 把 (凭据,模型) 按 http_5xx
		// 拉黑 5 分钟 + 3 连败后整凭据 cooling）。漏登记 ⇒ 本轮修复静默失效。
		errorsx.KindRequestRejected,
		// 2026-11-10（审计 F50）：rate_limit_observed 必须登记在这里。
		//
		// ★ 同上：不在表里的 kind 会被下面的 `kind = errorsx.KindTransient`
		//   **重写**——而 KindTransient 正是 2026-11-02 事故的放大器形态
		//   （盲重试 + 把 (凭据,模型) 按 http_5xx 拉黑 5 分钟 + 3 连败后
		//   整凭据 cooling ⇒ 全租户 503）。
		//   ★ 本 kind 的语义恰恰是「**不**惩罚节点」（上游用 4xx 回了限流
		//   形态的正文 ⇒ 证据指向这次请求，不指向节点）⇒ 漏登记 ⇒ 这条
		//   修复**静默失效**，而且是往**更狠**的方向失效。
		errorsx.KindRateLimitObserved,
		// 2026-11-02（4xx 归因族收口轮）：model_unavailable 必须登记在这里。
		//
		// 本函数是**闭集**：不在表里的 kind 会被下面的
		// `kind = errorsx.KindTransient` **重写**——而 KindTransient 正是
		// 2026-11-02 事故的放大器形态（盲重试 + 把 (凭据,模型) 按 http_5xx
		// 拉黑 5 分钟 + 3 连败后整凭据 cooling）。漏登记 ⇒ 本轮修复静默失效。
		errorsx.KindModelUnavailable,
		errorsx.KindConcurrent, errorsx.KindAuthRevoked, errorsx.KindQuotaPeriodic,
		errorsx.KindQuotaBalance, errorsx.KindQuotaPermanent, errorsx.KindModelNotFound,
		errorsx.KindStreamTimeout, errorsx.KindToolCallIdMismatch, errorsx.KindContextLength,
		// 2026-11-19: context_budget_exceeded 必须登记在这里。
		//
		// ★ 同上：不在表里的 kind 会被下面的 `kind = errorsx.KindTransient`
		//   **重写**——而 KindTransient 正是 2026-11-02 事故的放大器形态。
		// ★ 本 kind 的语义是「auto 选错 bucket（小窗口模型处理大上下文任务）
		//   ⇒ 应该换模到更大窗口模型」⇒ 漏登记 ⇒ 被重写成 transient ⇒
		//   盲重试 + 惩罚节点 ⇒ 修复静默失效。
		errorsx.KindContextBudgetExceeded,
		errorsx.KindUnsupportedFeature, errorsx.KindModelDeprecated, errorsx.KindContentFilter,
		errorsx.KindEmptyResponse, errorsx.KindConversion, errorsx.KindUpstreamContextLoss,
		errorsx.KindUpstreamOverloaded, errorsx.KindNoAvailableChannel,
		// 2026-10-01 R73: these two were missing. errorsx
		// terminalActionKind (action_policy.go:247-256) classifies
		// circuit_open / fp_slot_saturated as TERMINAL on purpose — they are
		// pure gateway-side admission signals emitted by dispatch preflight
		// rejections, no upstream call was made, so re-trying the same node
		// only burns a concurrency slot and delays the switch to a healthy
		// sibling. They fell through to the legacy-label bucket below, were
		// rewritten to KindTransient, and became ActionRetrySameNode —
		// contradicting both the errorsx policy and PlanAfterFailure's own
		// FatalCredential short-circuit above.
		// （终态 ⇒ 不得同节点重试；「换兄弟节点」见 switchSiblingOnTerminal。）
		errorsx.KindCircuitOpen, errorsx.KindFpSlotSaturated:
		return true
	default:
		return false
	}
}

// waitRecoveryRetryableKind reports whether an ActionWaitRecovery kind is an
// upstream transient that deserves one same-node retry (≥5s later) before the
// ladder switches to a sibling. quota 族在到达这里前已被 FatalCredential 短路
// （凭据级确定性失败，直接切）；no_available_channel 是通道级「无后端」，同样
// 直接切。
func waitRecoveryRetryableKind(kind errorsx.ErrorKind) bool {
	switch kind {
	case errorsx.KindRateLimit, errorsx.KindUpstreamDown:
		return true
	default:
		return false
	}
}

// switchSiblingOnTerminal reports whether a fail-terminal kind still owes the
// request a sibling switch before the ladder may give up.
//
// errorsx 的「终态」含义是**不得同节点重试**；PlanAfterFailure 此前把它直接
// 落成 NextActionFailed ⇒ 请求在刚失败的候选上结束，兄弟节点一次都不试。
// 下面两类的证据只指向**刚失败的这一对 (凭据, 模型)**，不指向请求本身：
//
//   - 网关侧准入拒绝（熔断打开 / 指纹槽饱和）：这次尝试根本没出站，
//     节点的上游健康没有被检验。211 实证（24h）：183 次熔断预检拒绝 /
//     71 个请求，时序一律是 circuit_open ⇒ 请求终态 ⇒ handler goal-retry
//     又打同一个凭据。
//   - model_not_found / model_deprecated：这一把钥匙不提供这个模型（或已
//     弃用），兄弟凭据可能提供。211 实证（24h）：18 笔终态 model_not_found
//     的同一时刻 ±10 分钟内都有别的凭据成功服务同一模型。
//
// 两类的落点都是 fall-through 进 move 的 (2/3) 兄弟切换；兄弟穷尽后仍由
// tryModelChangeOutcome 以原 kind 终态 —— 客户端契约不变（全部熔断 ⇒
// circuit_open + Retry-After；全部不认这个模型 ⇒ model_not_found）。
func switchSiblingOnTerminal(kind errorsx.ErrorKind) bool {
	if errorsx.IsGatewayAdmissionRejection(kind) {
		return true
	}
	switch kind {
	case errorsx.KindModelNotFound, errorsx.KindModelDeprecated:
		return true
	default:
		return false
	}
}

// PlanAfterFailure decides the failover ladder's first step after a
// pre-firstbyte failure: same-credential retry while the per-credential
// budget lasts and the error is not credential-fatal (a fatal credential
// deterministically re-yields the same rejection, so the budget is saved for
// a healthy sibling). The attempt cap gates the continuation (R12);
// fall-through lets the executor proceed to the credential switch.
func PlanAfterFailure(qr *QueuedRequest, out ForwardOutcome, cfg Config) Decision {
	if qr == nil {
		return Decision{Action: NextActionFailed, Reason: "nil_request"}
	}

	// Credential-fatal failures deterministically re-yield the same upstream
	// rejection; retrying the same node wastes a concurrency slot and delays
	// the switch to a healthy sibling. Short-circuit before the central policy
	// evaluates the kind so history cannot inflate the apparent retry count.
	if out.FatalCredential {
		return Decision{Reason: "cred_fatal"}
	}

	// ★★ 2026-12-21（12h 审计轮 · F8）：**kind 先算出来**，因为半开短路
	//   必须让开「客户端取消」这一类 ★
	//
	//	★ 原形态：半开短路在 DecideNextAction **之前** ⇒ 绕过了
	//	  ActionClientCanceled（KindCanceled 属 isCentralPolicyKind 闭集）
	//	  ⇒ 半开候选失败时返回 {Reason:"half_open_failed"}（Action 为空）
	//	  ⇒ failover 的 switch 两个 case 都不匹配 ⇒ 落到「换凭据」
	//	  ⇒ **客户端已断开仍继续出站**。
	//	★ 这一段 kind 计算与下面的中央策略**逐字同源**（只是提前）⇒ 判定不漂移。
	kind := errorsx.ErrorKind(out.ErrorKind)
	if kind == "deadline_exceeded" {
		kind = errorsx.KindTimeout
	}
	if kind != "" && !isCentralPolicyKind(kind) {
		// Dispatch historically carried bounded labels such as upstream_503
		// rather than the errorsx taxonomy. Preserve the old recoverable
		// planner behavior for those legacy labels until callers migrate.
		kind = errorsx.KindTransient
	}
	if kind == "" {
		if out.Err == nil {
			// Legacy planner callers may provide only the queue failure shape;
			// retain their bounded same-node retry contract rather than treating
			// an absent diagnostic as an upstream outage.
			kind = errorsx.KindTransient
		} else {
			kind = errorsx.ClassifyError(out.Err, nil)
		}
	}

	// (2026-12-20 G4 半开兜底调度器侧实施) Half-open fallback candidates
	// are inherently unreliable (they were blocked by transient reasons like
	// cooling or quota exhaustion). If a half-open attempt fails, do NOT retry
	// on the same credential — immediately switch to an alternate candidate or
	// return no_candidate. This prevents wasting retry budget on a credential
	// that is known to be in a degraded state.
	//
	// ★ 2026-12-21（12h 审计轮 · F8）：**客户端取消时让开这条短路** ★
	//   ⇒ 让中央策略判终止（ActionClientCanceled）⇒ 客户端已断开就不再出站。
	cred := qr.selectedCredential()
	if cred.HalfOpen && kind != errorsx.KindCanceled {
		return Decision{Reason: "half_open_failed"}
	}

	// Hard cap on the total forward attempts: at maxAttempts the request has
	// no budget left for any retry or switch, and the attempt-cap vocabulary
	// (failed(attempt_cap)) must be the terminal signal. This short-circuit
	// matches the legacy ladder so the journal vocabulary stays stable.
	if qr.AttemptCount >= maxAttempts {
		return Decision{Action: NextActionFailed, Reason: reasonAttemptCap}
	}

	// ★ 2026-11-17：格式类守卫（redact_invalid / tool_json_invalid /
	//   frame_encode_failed）可换兄弟节点重试是有意义的恢复动作，但
	//   网关侧脱敏产物非法 JSON 往往会在**所有**节点上复现 ⇒ 无上限换节点
	//   会空耗整条候选链。⇒ 格式守卫只允许「首失败 + 一次兄弟切换」
	//   （AttemptCount>=2 时已试过两个候选），再失败即终态。
	if errorsx.IsFormatGuardBlock(out.Err) && qr.AttemptCount >= 2 {
		return Decision{Action: NextActionFailed, Reason: "format_guard_switch_budget"}
	}

	// ★ kind 已在本函数上半段算好（2026-12-21 12h 审计轮 · F8：为半开短路
	//   让开「客户端取消」而提前）⇒ 这里不再重复计算。
	cred = qr.selectedCredential()
	action := errorsx.DecideNextAction(errorsx.DecisionContext{
		RequestID:          qr.ID,
		TenantID:           qr.TenantID,
		SessionID:          qr.SessionID,
		Phase:              errorsx.PhaseUpstream,
		AttemptNo:          qr.AttemptCount,
		SameNodeRetryCount: qr.CredRetryCount,
		MaxSameNodeRetries: retryBudgetOf(qr, cfg),
		RemainingAttempts:  AttemptBudgetLeft(qr),
		ProviderID:         cred.ProviderID,
		CredentialID:       cred.CredentialID,
		ResolvedModel:      qr.resolvedModel(),
		// The planner is invoked before it queries sibling candidates. Treat
		// the route ladder as potentially available here; PlanSwitchCred and
		// the model ladder remain responsible for proving a concrete target.
		HasAlternateNode: true,
		// Narrow KindEmptyResponse to the answerless-terminal shape when the
		// adapter observed it. 2026-12-22: it now follows the same retryable
		// ladder (answerless_output_retry / _switch, terminal answerless_output
		// only after retries/candidates are exhausted) instead of failing on
		// the first occurrence.
		AnswerlessTerminal: out.AnswerlessTerminal,
		Kind:               kind,
		RetryAfter:         out.RetryAfter,
		History:            decisionHistoryOf(qr),
	})
	if action.Action == errorsx.ActionFailClosed || action.Action == errorsx.ActionClientCanceled {
		return Decision{Action: NextActionFailed, Reason: action.ReasonCode}
	}
	// Trust the central policy: it already folds retry budget, attempt cap,
	// history-derived retry count, and node switches into a single decision.
	// Returning Action here is authoritative; downstream stages (PlanSwitchCred,
	// PlanModelChange, attempt-cap terminal) handle the fall-through cases.
	switch action.Action {
	case errorsx.ActionRetrySameNode:
		// ★ 2026-12-22（审计轮 · F2）：节点级尝试预算用满 ⇒ 不得再在同节点
		//   重试（哪怕中央策略还在说 retry）⇒ 落空进兄弟切换。同凭据多
		//   raw model 时，这一条才是「每节点最多 2 次请求」的最后一道闸。
		if qr.credAttemptBudgetLeft(cred.CredentialID) <= 0 {
			return Decision{Reason: action.ReasonCode}
		}
		return Decision{Action: NextActionRetrySameCred, Reason: action.ReasonCode}
	case errorsx.ActionWaitRecovery:
		// 2026-12-22（节点重试/循环轮）：429 / 5xx 类上游瞬态（rate_limit /
		// upstream_down）此前在 dispatch 里直接落入换兄弟，一次同节点重试都
		// 不做 ⇒ 不符合「每个节点先重试一次（共 2 次请求，间隔 ≥5s）再切下
		// 一个节点」的统一策略。这里把可重试的等待族接回同节点重试预算：
		//   - 有预算 ⇒ RetrySameCred（由 scheduleSameCredRetry 按 ≥5s 退避，
		//     上游 Retry-After 更长时优先采用）；
		//   - 预算耗尽 ⇒ 落空回到兄弟切换；
		//   - no_available_channel 是「整条通道没有可用后端」的确定性信号，
		//     重试同一节点无意义 ⇒ 仍然直接切兄弟。
		if waitRecoveryRetryableKind(kind) && !action.LoopDetected &&
			qr.CredRetryCount < retryBudgetOf(qr, cfg) &&
			qr.credAttemptBudgetLeft(cred.CredentialID) > 0 &&
			AttemptBudgetLeft(qr) > 0 {
			return Decision{Action: NextActionRetrySameCred, Reason: action.ReasonCode}
		}
		return Decision{Reason: action.ReasonCode}
	case errorsx.ActionClientCanceled:
		return Decision{Action: NextActionFailed, Reason: "client_canceled"}
	case errorsx.ActionFailTerminal, errorsx.ActionResumeBlocked:
		// ★ 2026-11-29：终态 = 不得同节点重试；证据只指向这一对 (凭据, 模型)
		//   的 kind 还欠请求一次兄弟切换（成因与 211 实证见
		//   switchSiblingOnTerminal）。此处落空 ⇒ move 继续 (2/3)。
		if action.Action == errorsx.ActionFailTerminal && switchSiblingOnTerminal(kind) {
			return Decision{Reason: action.ReasonCode}
		}
		return Decision{Action: NextActionFailed, Reason: action.ReasonCode}
	default:
		// ActionSwitchNode / ActionFailClosed / empty action deliberately fall
		// through to sibling selection; PlanSwitchCred and PlanModelChange then
		// pick the next concrete target. The attempt cap and fatal-credential
		// short-circuits above remain in place.
		return Decision{Reason: action.ReasonCode}
	}
}

// PlanSwitchCred scans the routed candidates in priority order for the
// first one the request may switch to under the current model: not already
// tried, and within the provider scope. Candidates skipped only because of
// provider scope are reported in scoped so the executor preserves the
// legacy bookkeeping of marking them tried. A nil next means every
// candidate is consumed → the model-change ladder.
func PlanSwitchCred(qr *QueuedRequest, refs []CredentialRef) (next *CredentialRef, scoped []int) {
	for i := range refs {
		// 2026-12-22（answerless 无感切换轮）：候选级已试判断 —— 同一凭据下
		// 不同 raw model 的候选（如 minimax-m3.1-flash 的 Flash / Preview）
		// 可以互相切换；凭据整体被排除时 HasTriedCandidate 仍返回 true。
		if qr.hasTriedCandidate(refs[i]) {
			continue
		}
		if !providerSwitchAllowed(qr, refs[i].ProviderID) {
			scoped = append(scoped, refs[i].CredentialID)
			continue
		}
		ref := refs[i]
		return &ref, scoped
	}
	return nil, scoped
}

// providerSwitchAllowed reports whether the request may use a credential of
// the given provider: yes when unscoped (InitialProviderID unset), same
// provider, or cross-provider switching is allowed.
func providerSwitchAllowed(qr *QueuedRequest, providerID int) bool {
	if qr == nil || qr.InitialProviderID == 0 || providerID == 0 {
		return true
	}
	if providerID == qr.InitialProviderID {
		return true
	}
	return qr.AllowProviderChange
}

// PlanNoRoute decides the no-candidate branch of the model ladder: continue
// via model-change (the executor then fetches alternatives and re-plans
// with PlanModelChange) or terminate with the original cause.
func PlanNoRoute(qr *QueuedRequest, modelChangeEnabled bool) Decision {
	if modelChangeEnabled && qr.AllowModelChange {
		return Decision{Reason: "model_change"}
	}
	return Decision{Action: NextActionFailed, Reason: "model_change_disabled"}
}

// PlanModelChange picks the first untried alternative model. A fall-through
// Decision means the combination space is exhausted — the terminal with
// exhaustion priority over the attempt budget (R2.4).
func PlanModelChange(qr *QueuedRequest, alts []string) Decision {
	for _, a := range alts {
		if _, tried := qr.TriedModels[a]; !tried {
			return Decision{Action: NextActionSwitchModel, NextModel: a, Reason: "no_node"}
		}
	}
	return Decision{Reason: "no_alternative"}
}

// PlanCapacityWait (main flow D) decides the capacity-requeue pacing: wait
// capacityRetryDelay while under maxCapacityRetries rounds; a fall-through
// Decision escalates to the model-change ladder. RetryAt derives from the
// passed now so the planner stays pure.
func PlanCapacityWait(qr *QueuedRequest, now time.Time) Decision {
	if qr.CapacityRetryCount >= maxCapacityRetries {
		return Decision{Reason: "capacity_saturated"}
	}
	return Decision{
		Action:  NextActionCapacityWait,
		RetryAt: now.Add(capacityRetryDelay),
		Reason:  "capacity_saturated",
	}
}

// attemptCapOutcome builds the terminal outcome for the attempt-cap
// termination (R12): the aggregate ExhaustedError envelope over the last
// cause, stamped with the attempt_cap reason so the journal terminal entry
// reads failed(attempt_cap). Combination exhaustion (checked before the
// budget in the ladder) keeps priority — this outcome is only reached with
// candidates remaining.
func attemptCapOutcome(qr *QueuedRequest, out ForwardOutcome) ForwardOutcome {
	terminal := out
	terminal.ErrorKind = reasonAttemptCap
	terminal.Err = exhaustedTerminal(qr, terminalErr(out.Err))
	return terminal
}

// exhaustedTerminal wraps a terminal cause with the aggregate combination
// summary (R2.4/UT-FO-05). Never-routed requests (zero attempts) keep the
// plain sentinel — ErrNoRoute stays distinguishable for the 503 mapping.
// The wrapper delegates Error()/Unwrap() to the cause so existing callers
// that pin the concrete upstream error keep working.
func exhaustedTerminal(qr *QueuedRequest, cause error) error {
	if qr == nil || qr.AttemptCount == 0 {
		return cause
	}
	return &ExhaustedError{Cause: cause, Attempts: qr.exhaustionAttempts()}
}
