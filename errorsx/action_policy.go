package errorsx

import "time"

// ActionPhase identifies the request lifecycle phase in which an error was
// observed. It is intentionally independent from any transport package so the
// same policy can be used by dispatch, streaming, and durable workers.
type ActionPhase string

const (
	PhaseUpstream   ActionPhase = "upstream"
	PhaseStreaming  ActionPhase = "streaming"
	PhaseSettlement ActionPhase = "settlement"
)

// ActionCommitState is the policy-layer projection of a stream commit state.
// Metadata can be discarded safely; content/tool/terminal output is already
// client-visible and cannot be transparently replayed.
type ActionCommitState int

const (
	ActionCommitNone ActionCommitState = iota
	ActionCommitMetadata
	ActionCommitContent
	ActionCommitToolCall
	ActionCommitTerminal
)

// NextAction is the side-effect-free instruction produced by DecideNextAction.
// Callers execute the instruction; this package never sleeps, switches nodes,
// writes a response, or mutates provider state.
type NextAction string

const (
	ActionRetrySameNode  NextAction = "retry_same_node"
	ActionSwitchNode     NextAction = "switch_node"
	ActionWaitRecovery   NextAction = "wait_recovery"
	ActionResumeBlocked  NextAction = "resume_blocked"
	ActionFailTerminal   NextAction = "fail_terminal"
	ActionClientCanceled NextAction = "client_canceled"
	ActionFailClosed     NextAction = "fail_closed"
)

func (a NextAction) String() string { return string(a) }

// DecisionContext carries the request, route, workflow, and client state needed
// to turn an ErrorKind into one next action. IDs are copied into ActionDecision
// for logs and observations, so consumers do not need to rebuild correlation.
// ActionNode identifies a provider/credential/model combination without any
// credential material. It is the stable fingerprint used to prevent a request
// from cycling back into an exhausted route.
type ActionNode struct {
	Model        string
	ProviderID   int
	CredentialID int
}

// PriorAttempt is a bounded, content-free projection of one earlier attempt or
// routing decision. Callers may build it from dispatch journal/attempt records;
// the policy never mutates or appends to the supplied history.
type PriorAttempt struct {
	Seq                int
	AttemptNo          int
	Model              string
	ProviderID         int
	CredentialID       int
	Kind               ErrorKind
	Action             NextAction
	RetryAfter         time.Duration
	Committed          bool
	ClientDisconnected bool
}

// DecisionHistory is the request-local history needed for loop prevention.
// Entries should be oldest-to-newest and bounded by the caller (the dispatch
// journal currently uses a 128-entry ring). TriedNodes is an explicit snapshot
// of the caller's monotonic exclusion set and is not inferred from counts.
type DecisionHistory struct {
	PriorAttempts []PriorAttempt
	TriedNodes    []ActionNode
	TriedModels   []string
	Terminal      bool
	LastSeq       int
}

// Clone returns a detached history snapshot suitable for passing across a
// retry boundary. The policy never mutates caller-owned slices.
func (h DecisionHistory) Clone() DecisionHistory {
	out := h
	out.PriorAttempts = append([]PriorAttempt(nil), h.PriorAttempts...)
	out.TriedNodes = append([]ActionNode(nil), h.TriedNodes...)
	out.TriedModels = append([]string(nil), h.TriedModels...)
	return out
}

// DecisionContext carries the request, route, workflow, and client state needed
// to turn an ErrorKind into one next action. IDs are copied into ActionDecision
// for logs and observations, so consumers do not need to rebuild correlation.
type DecisionContext struct {
	RequestID      string
	TenantID       string
	SessionID      string
	ClientProtocol string

	Phase              ActionPhase
	AttemptNo          int
	SameNodeRetryCount int
	MaxSameNodeRetries int
	RemainingAttempts  int

	ProviderID          int
	CredentialID        int
	ResolvedModel       string
	HasAlternateNode    bool
	AllowProviderChange bool
	AllowModelChange    bool
	History             DecisionHistory

	CommitState           ActionCommitState
	SemanticOutputVisible bool
	ClientDisconnected    bool

	// AnswerlessTerminal narrows KindEmptyResponse to one specific evidence
	// shape: the upstream ended the stream with its own terminal (finish_reason
	// / message_stop / [DONE], or a clean EOF after it) but never produced an
	// assistant answer — the model spent the whole output budget on reasoning,
	// or stopped without content. Set by the executor adapter only (see
	// IsAnswerlessStreamReason); the streams that end WITHOUT a terminal
	// (empty_stream_no_content / early_empty_detection) keep the retry ladder.
	//
	// 2026-12-22（answerless 无感切换轮）口径订正：answerless 不再「首次出现
	// 即终态」。它与 KindEmptyResponse 同族 —— 先在重试预算内同节点重试，
	// 有可用兄弟候选时由 dispatch 优先切换过去；只有重试/候选全部耗尽后才
	// 落入 ReasonAnswerlessTerminal 专属终态。修前首现即终态导致生产上
	// minimax-m3.1-flash 无答案终态直接把请求终结给客户端、一次换节点都不
	// 尝试（211 实测）。
	AnswerlessTerminal bool

	Kind       ErrorKind
	HTTPStatus int
	RetryAfter time.Duration
}

// ReasonAnswerlessTerminal is the decision reason for the terminal decision
// once an answerless upstream terminal has exhausted retries/candidates
// (DecisionContext.AnswerlessTerminal).
const ReasonAnswerlessTerminal = "answerless_output"

// ReasonAnswerlessRetry is the reason code for a same-node retry driven by an
// answerless upstream terminal while the node-local retry budget remains.
const ReasonAnswerlessRetry = "answerless_output_retry"

// ReasonAnswerlessSwitch is the reason code for switching to an alternate
// candidate after an answerless upstream terminal when the same-node retry
// budget is exhausted.
const ReasonAnswerlessSwitch = "answerless_output_switch"

// IsAnswerlessStreamReason reports whether a stream-interruption reason means
// "the upstream completed the stream but produced no assistant answer". Both
// members are emitted only after the upstream's own terminal was observed
// (stream.go, anthropic_bridge.go, anthropic_stream.go, responses_bridge.go).
func IsAnswerlessStreamReason(reason string) bool {
	switch reason {
	case "openai_empty_response", "anthropic_empty_response":
		return true
	default:
		return false
	}
}

// ActionDecision is a pure policy result. The side-effect flags are intents for
// the owning layer and are deliberately not coupled to breaker/probe APIs.
type ActionDecision struct {
	Action                  NextAction
	Kind                    ErrorKind
	ReasonCode              string
	HistorySeq              int
	LoopDetected            bool
	AlreadyAttempted        bool
	ExhaustedSameNodeBudget bool
	ExhaustedCandidateSpace bool
	AvoidCurrentNode        bool
	RetryAfter              time.Duration

	PreserveClientConnection  bool
	RequiresUncommittedOutput bool
	RecordProviderFailure     bool
	RecordCredentialFailure   bool
	RecordCredentialState     bool

	RequestID      string
	TenantID       string
	SessionID      string
	ClientProtocol string
	Phase          ActionPhase
	AttemptNo      int
	ProviderID     int
	CredentialID   int
	ResolvedModel  string
}

func (d ActionDecision) withContext(ctx DecisionContext) ActionDecision {
	d.RequestID = ctx.RequestID
	d.TenantID = ctx.TenantID
	d.SessionID = ctx.SessionID
	d.ClientProtocol = ctx.ClientProtocol
	d.Phase = ctx.Phase
	d.AttemptNo = ctx.AttemptNo
	d.ProviderID = ctx.ProviderID
	d.CredentialID = ctx.CredentialID
	d.ResolvedModel = ctx.ResolvedModel
	d.Kind = ctx.Kind
	return d
}

func validateDecisionHistory(history DecisionHistory) string {
	if history.LastSeq < 0 {
		return "invalid_history_seq"
	}
	previous := 0
	for _, entry := range history.PriorAttempts {
		if entry.Seq > 0 && entry.Seq <= previous {
			return "history_seq_not_monotonic"
		}
		if entry.Seq > 0 {
			previous = entry.Seq
		}
	}
	for _, node := range history.TriedNodes {
		if node.Model == "" || node.CredentialID <= 0 {
			return "invalid_history_node"
		}
	}
	return ""
}

func historyContainsTriedNode(history DecisionHistory, node ActionNode) bool {
	for _, tried := range history.TriedNodes {
		if tried == node {
			return true
		}
	}
	return false
}

func historyContainsNode(history DecisionHistory, node ActionNode) bool {
	if node.Model == "" || node.CredentialID <= 0 {
		return false
	}
	for _, tried := range history.TriedNodes {
		if tried == node {
			return true
		}
	}
	for _, prior := range history.PriorAttempts {
		if prior.Model == node.Model && prior.ProviderID == node.ProviderID && prior.CredentialID == node.CredentialID {
			return true
		}
	}
	return false
}

func historyNodeRetryCount(history DecisionHistory, node ActionNode) int {
	count := 0
	for _, prior := range history.PriorAttempts {
		if prior.Model == node.Model && prior.ProviderID == node.ProviderID && prior.CredentialID == node.CredentialID && prior.Action == ActionRetrySameNode {
			count++
		}
	}
	return count
}

func retryableActionKind(kind ErrorKind) bool {
	switch kind {
	case KindEmptyResponse, KindTransient, KindTimeout, KindNetwork, KindStreamTimeout, KindConcurrent,
		KindUpstreamOverloaded, KindUpstreamDown:
		return true
	default:
		return false
	}
}

func terminalActionKind(kind ErrorKind) bool {
	switch kind {
	case KindAuthRevoked, KindQuotaPermanent, KindModelNotFound,
		KindModelDeprecated, KindContextLength, KindUnsupportedFeature,
		KindContentFilter, KindConversion, KindUpstreamContextLoss,
		KindToolCallIdMismatch, KindClientBug,
		// 2026-09-01 (P1-1 24h-audit round2): KindCircuitOpen /
		// KindFpSlotSaturated are pure gateway-side admission signals
		// written by dispatch preflight rejections (executor_dispatch.go
		// logDispatchPreflightRejection). No upstream call was made, so an
		// upstream retry (same node or sibling) must not be triggered from
		// this policy layer — the dispatch governor already re-plans the
		// next candidate when the breaker/slot rejects one. Mapping them
		// terminal (fail-terminal with the kind as reason) keeps them out
		// of the unmapped-kind fail-closed default.
		//
		// ★ 2026-11-29 订正：上一段里「dispatch governor 会重新规划下一个
		//   候选」在梯子里并不存在 —— dispatch 的 PlanAfterFailure 把这里返回的
		//   fail-terminal 直接落成请求终态，被拒节点之后的兄弟节点一次都不试
		//   （211 实证 24h：183 次熔断预检拒绝 / 71 个请求）。本层「终态」的
		//   含义只是**不得同节点重试**；「换兄弟节点」由 dispatch 规划层按
		//   IsGatewayAdmissionRejection 落空进切换梯子。本函数的返回值不变。
		KindCircuitOpen, KindFpSlotSaturated:
		return true
	default:
		return false
	}
}

// IsGatewayAdmissionRejection reports whether kind is a gateway-side
// admission signal raised BEFORE any upstream call (breaker open,
// fingerprint slot saturated). The attempt never reached the provider, so
// the evidence says nothing about the node's upstream health: the caller
// must neither retry the same node (see terminalActionKind) nor end the
// request on it — it must move on to a sibling candidate.
func IsGatewayAdmissionRejection(kind ErrorKind) bool {
	switch kind {
	case KindCircuitOpen, KindFpSlotSaturated:
		return true
	default:
		return false
	}
}

// DecideNextAction is the single request-level interpretation of an error.
// Empty responses and transport interruptions are retried on the same node
// only while output remains uncommitted and the node-local budget remains.
// Once that budget is exhausted, the caller may switch to a sibling node.
func DecideNextAction(ctx DecisionContext) ActionDecision {
	base := ActionDecision{}.withContext(ctx)
	base.HistorySeq = ctx.History.LastSeq

	if err := validateDecisionHistory(ctx.History); err != "" {
		base.Action = ActionFailClosed
		base.ReasonCode = err
		base.LoopDetected = true
		return base
	}
	if ctx.History.Terminal {
		base.Action = ActionFailClosed
		base.ReasonCode = "history_terminal"
		base.LoopDetected = true
		return base
	}
	current := ActionNode{Model: ctx.ResolvedModel, ProviderID: ctx.ProviderID, CredentialID: ctx.CredentialID}
	base.AlreadyAttempted = historyContainsNode(ctx.History, current)
	// A prior attempt is normal for a bounded same-node retry. Only an
	// explicit tried/exhausted node marks a loop: dispatch owns that monotonic
	// exclusion set and clears it only when the model changes.
	currentTried := historyContainsTriedNode(ctx.History, current)
	if currentTried && ctx.Kind != KindCanceled && ctx.CommitState < ActionCommitContent && !ctx.SemanticOutputVisible {
		base.LoopDetected = true
		base.AvoidCurrentNode = true
	}
	effectiveRetryCount := ctx.SameNodeRetryCount
	if historyRetries := historyNodeRetryCount(ctx.History, current); historyRetries > effectiveRetryCount {
		effectiveRetryCount = historyRetries
	}

	if ctx.ClientDisconnected || ctx.Kind == KindCanceled {
		base.Action = ActionClientCanceled
		base.ReasonCode = "client_canceled"
		return base
	}

	if ctx.Kind == "" {
		base.Action = ActionFailClosed
		base.ReasonCode = "missing_error_kind"
		return base
	}

	if ctx.CommitState >= ActionCommitContent || ctx.SemanticOutputVisible {
		if retryableActionKind(ctx.Kind) || ctx.Kind == KindRateLimit || ctx.Kind == KindConcurrent || ctx.Kind == KindUpstreamDown || ctx.Kind == KindUpstreamOverloaded {
			base.Action = ActionResumeBlocked
			base.ReasonCode = "committed_output"
			base.RequiresUncommittedOutput = true
			base.RecordProviderFailure = true
			return base
		}
	}

	if terminalActionKind(ctx.Kind) {
		base.Action = ActionFailTerminal
		base.ReasonCode = string(ctx.Kind)
		return base
	}

	if retryableActionKind(ctx.Kind) {
		// 2026-12-22（answerless 无感切换轮）：answerless 终态走与
		// KindEmptyResponse 同一条可恢复梯子（同节点重试 → 兄弟切换 →
		// 耗尽终态），只在 reason 上保留专属标识；不再「首次出现即终态」。
		answerless := ctx.AnswerlessTerminal && ctx.Kind == KindEmptyResponse
		base.PreserveClientConnection = true
		base.RequiresUncommittedOutput = true
		base.RecordProviderFailure = true
		if !base.LoopDetected && effectiveRetryCount < ctx.MaxSameNodeRetries && ctx.RemainingAttempts > 0 {
			base.Action = ActionRetrySameNode
			base.ReasonCode = "precommit_transient_retry"
			if answerless {
				base.ReasonCode = ReasonAnswerlessRetry
			}
			if ctx.RetryAfter > 0 {
				base.RetryAfter = ctx.RetryAfter
			}
			return base
		}
		if ctx.HasAlternateNode && ctx.RemainingAttempts > 0 {
			base.Action = ActionSwitchNode
			base.ReasonCode = "node_retry_budget_exhausted"
			if answerless {
				base.ReasonCode = ReasonAnswerlessSwitch
			}
			return base
		}
		base.Action = ActionFailTerminal
		base.ReasonCode = "recovery_exhausted"
		if answerless {
			base.ReasonCode = ReasonAnswerlessTerminal
		}
		return base
	}

	switch ctx.Kind {
	case KindRequestRejected:
		// 上游拒收了这个请求，而错误体里没有任何模型级/凭据级/配额级/限流级
		// 裁决 ⇒ 证据指向**这次请求**，不指向节点（2026-11-02 事故的放大器段）。
		//
		// 本分支的三个「不」与一个「要」：
		//   · 不盲重试同一节点——同一 body 必然再败（IsRetryable 也不含本 kind，
		//     executor 根本不会构造 retryableError）；
		//   · 不写任何共享节点健康状态——RecordProviderFailure /
		//     RecordCredentialFailure / RecordCredentialState / EnqueueProbe
		//     全部保持 false ⇒ 凭据不冷却、熔断不计数、绑定不翻红、
		//     探针不扇出（归责见 errorsx.PenaltyOf → PenaltyNone）。
		//   · 要**换一个兄弟候选**：400/413/422 可能是**这一把钥匙**的权限或
		//     参数档位问题，兄弟凭据可能能服务同一个模型。生产实测（211，
		//     2026-11-02）：943 个在册模型里 198 个由 ≥4 个凭据服务、366 个
		//     由 ≥2 个凭据服务 ⇒ 跨凭据故障转移有实质价值，不能因 4xx 关掉。
		//     没有兄弟候选时（HasAlternateNode=false）由下面的收尾逻辑降级为
		//     fail-terminal，语义仍是「这次请求失败」。
		base.Action = ActionSwitchNode
		base.ReasonCode = "upstream_request_rejected"
		if ctx.RemainingAttempts <= 0 {
			// 没有下一次尝试的预算 ⇒ 这次请求到此为止（语义仍是「失败」）。
			base.Action = ActionFailTerminal
			base.ReasonCode = "no_attempt_budget:" + base.ReasonCode
		}
	case KindRateLimitObserved:
		// ★ 2026-11-10（审计 F50）：上游用**请求侧状态码**回了一个**限流
		//   形态**的正文（`{"error":{"message":"rate limit exceeded"}}`）。
		//
		// 本分支的三个「不」与一个「要」——与 KindRequestRejected 完全同族：
		//   · 不盲重试同一节点——同一 body 必然再败（IsRetryable 也不含本 kind，
		//     executor 根本不会构造 retryableError）；
		//   · 不写任何共享节点健康状态——RecordProviderFailure /
		//     RecordCredentialFailure / RecordCredentialState 全部保持 false
		//     ⇒ 凭据不冷却、熔断不计数、绑定不翻红、探针不扇出、**连败不累计**
		//     （归责见 errorsx.PenaltyOf → PenaltyNone）。
		//   · **不**继承 KindRateLimit 的等待型恢复（ActionWaitRecovery +
		//     RecordProviderFailure）——那会把「上游说了一句限流」变成
		//     「这个节点限流了」⇒ 过度冷却 ⇒ 事故的放大器。
		//   · 要**换一个兄弟候选**：这一把钥匙的配额/档位可能正好撞上上游
		//     的速率限制，兄弟凭据可能没有（生产实测：943 个在册模型里 366 个
		//     由 ≥2 个凭据服务、198 个由 ≥4 个服务）⇒ 跨凭据故障转移有实质价值。
		//     没有兄弟候选时（HasAlternateNode=false）由下面的收尾逻辑降级为
		//     fail-terminal，语义仍是「这次请求失败」。
		base.Action = ActionSwitchNode
		base.ReasonCode = "upstream_rate_limit_observed"
		if ctx.RemainingAttempts <= 0 {
			base.Action = ActionFailTerminal
			base.ReasonCode = "no_attempt_budget:" + base.ReasonCode
		}
	case KindModelUnavailable:
		// 上游确定性地不提供这一对 (凭据,模型)（裸 404：账号里没有这个模型，
		// 或这个凭据的端点路径配错）。证据指向**这一对**，不指向账号。
		//
		// 本分支的三个「不」与一个「要」：
		//   · 不盲重试同一节点——同一对必然再败（IsRetryable 也不含本 kind）；
		//   · 不记凭据失败、**不改凭据状态**——RecordCredentialFailure /
		//     RecordCredentialState 保持 false ⇒ 账号不冷却、熔断不计数；
		//   · 不扇出探针——EnqueueProbe 保持 false（绑定级冷却由绑定级阶梯
		//     与探针自愈承担，不需要在请求路径上立刻扇出）；
		//   · 要**换一个兄弟候选**：404 可能是**这一把钥匙**的权限/档位问题，
		//     兄弟凭据可能能服务同一个模型（生产实测：943 个在册模型里 366 个
		//     由 ≥2 个凭据服务、198 个由 ≥4 个服务）⇒ 跨凭据故障转移有实质
		//     价值，不能因 404 关掉（这正是不能复用终态 KindModelNotFound 的原因）。
		//     没有兄弟候选时（HasAlternateNode=false）由下面的收尾逻辑降级为
		//     fail-terminal，语义仍是「这次请求失败」。
		base.Action = ActionSwitchNode
		base.ReasonCode = "upstream_model_unavailable"
		if ctx.RemainingAttempts <= 0 {
			// 没有下一次尝试的预算 ⇒ 这次请求到此为止（语义仍是「失败」）。
			base.Action = ActionFailTerminal
			base.ReasonCode = "no_attempt_budget:" + base.ReasonCode
		}
	case KindContextBudgetExceeded:
		// 2026-11-19（F7 修复）：网关侧 bucket 预算超限（auto 选了小窗口模型
		// 处理大上下文请求）⇒ 这是**路由错误**，不是节点故障。
		//
		// 本分支的三个「不」与一个「要」——与 KindRequestRejected 同族：
		//   · 不盲重试同一节点——同一 body + 同一小窗口模型必然再败；
		//   · 不写任何共享节点健康状态——RecordProviderFailure /
		//     RecordCredentialFailure / RecordCredentialState 全部保持 false
		//     ⇒ 凭据不冷却、熔断不计数、绑定不翻红、探针不扇出、连败不累计
		//     （归责见 errorsx.PenaltyOf → PenaltyNone）；
		//   · 不终止请求——与 KindContextLength（上游 400/422 真超窗口）不同，
		//     bucket 预算超限**可以通过换到更大窗口的模型解决**；
		//   · 要**换模型**（model-change）：兄弟凭据仍是同一模型 ⇒ 候选内换
		//     凭据解决不了；必须换到更大窗口的模型（如 glm-5.2 → glm-5.3）。
		//     dispatch 的 tryModelChangeOutcome 会处理「无候选模型」的兜底。
		//     没有兄弟候选/模型时由下游收尾逻辑降级为 fail-terminal。
		base.Action = ActionSwitchNode
		base.ReasonCode = "context_budget_exceeded_switch_model"
		if ctx.RemainingAttempts <= 0 {
			base.Action = ActionFailTerminal
			base.ReasonCode = "no_attempt_budget:" + base.ReasonCode
		}
	case KindAuth:
		base.Action = ActionSwitchNode
		base.ReasonCode = "credential_auth_failed"
		base.RecordCredentialFailure = true
		base.RecordCredentialState = true
	case KindQuota, KindQuotaPeriodic, KindQuotaBalance:
		// Quota recovery is a wait-state at task level. Dispatch may still
		// switch away from the fatal credential before reaching this policy;
		// this result keeps durable/survival workers from hot-looping while the
		// quota window or balance state recovers.
		base.Action = ActionWaitRecovery
		base.ReasonCode = "credential_quota_exhausted"
		base.RecordCredentialFailure = true
		base.RecordCredentialState = true
		base.RetryAfter = ctx.RetryAfter
		if base.RetryAfter <= 0 {
			base.RetryAfter = defaultRecoveryDelay(ctx.Kind)
		}
	case KindRateLimit, KindUpstreamDown, KindNoAvailableChannel:
		base.Action = ActionWaitRecovery
		base.ReasonCode = string(ctx.Kind)
		base.RecordProviderFailure = true
		base.PreserveClientConnection = true
		base.RetryAfter = ctx.RetryAfter
		if base.RetryAfter <= 0 {
			base.RetryAfter = defaultRecoveryDelay(ctx.Kind)
		}
	default:
		base.Action = ActionFailClosed
		base.ReasonCode = "unmapped_kind:" + string(ctx.Kind)
	}

	if base.Action == ActionSwitchNode && !ctx.HasAlternateNode {
		base.Action = ActionFailTerminal
		base.ReasonCode = "no_alternate_node:" + base.ReasonCode
	}
	return base
}

func defaultRecoveryDelay(kind ErrorKind) time.Duration {
	switch kind {
	case KindRateLimit:
		return 30 * time.Second
	case KindConcurrent, KindUpstreamOverloaded:
		return 5 * time.Second
	case KindNoAvailableChannel:
		return 15 * time.Minute
	default:
		return 2 * time.Second
	}
}
