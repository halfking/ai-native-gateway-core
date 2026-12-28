package dispatch

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Concurrency modes (mirror credentials.concurrency_mode CHECK, migration 479).
const (
	ModeConcurrency      = "concurrency"        // in-flight hard cap (DeepSeek/智谱/Kimi)
	ModeRPM              = "rpm"                // requests-per-minute token bucket (OpenAI/Gemini/Groq)
	ModeTPM              = "tpm"                // tokens-per-minute token bucket (OpenAI/Anthropic/Azure)
	ModeRPMAndConcurrent = "rpm_and_concurrent" // RPM + concurrent composite (NVIDIA, etc.)
	ModeDisabled         = "disabled"           // no limiting
)

// CredentialRef is dispatch's minimal, decoupled view of a credential. The
// executor adapts provider.Candidate → CredentialRef. dispatch never imports
// the provider package (avoids the executors↔dispatch cycle).
type CredentialRef struct {
	CredentialID     int
	ProviderID       int
	ConcurrencyMode  string
	ConcurrencyLimit int    // in-flight cap (concurrency mode); 0 = unlimited
	RPMLimit         int    // req/min (rpm mode); 0 = unlimited
	TPMLimit         int    // tokens/min (tpm mode); 0 = unlimited
	MaxQueueDepth    int    // 0 = use global Config.MaxQueueDepth
	MaxQueueWaitMS   int    // 0 = use global Config.MaxQueueWaitMS
	Vendor           string // 原厂/供应商, for stats labels

	// FpSlotLimit is the credential's fingerprint-slot pool size (how many
	// DISTINCT user identities the credential may serve at once).
	//
	// ★ 语义提醒（★ 审计 2026-12-22 · F-1 ★）：★ 指纹槽位是**身份池**、
	//   **不是并发闸** ★（★ credentialfpslot/slot.go 的注释原文：
	//   「fp_slot_limit = max distinct USER IDENTITIES」★）⇒ ★ 默认**不**
	//   把它当并发上限用 ★。
	//
	// ★ 它只在 Config.RateLimitIdentityCapEnabled 为真时才参与并发上限
	//   计算（★ 默认关闭 ⇒ owner 显式拍板 ★）。
	FpSlotLimit int

	// Routing metadata is carried through the final ordering and copied into
	// the decision log. Governor admission uses the fields above.
	RawModel     string
	BindingModel string
	RoutingTier  int

	// HalfOpen marks this credential as a half-open fallback attempt: it was
	// retrieved from a secondary query when all normally-routable candidates
	// were unavailable. If the half-open attempt fails, dispatch should NOT
	// retry on the same credential (it's inherently unreliable), but instead
	// return no_candidate immediately.
	// (2026-12-20 G4 半开兜底调度器侧实施)
	HalfOpen        bool
	BillingMode     string
	RoutingWeight   int
	DynamicPriority *float64
}

// ForwardOutcome is what ForwardFunc returns.
type ForwardOutcome struct {
	// Result is the opaque success payload (e.g. *executors.ExecuteResult).
	// dispatch never inspects it; it is forwarded to the Submit caller.
	Result any
	// BytesSent is true if any byte reached the client (first-byte
	// boundary). When true, a subsequent error MUST NOT trigger a
	// cross-credential switch — the request is completed with the error
	// (ADR-Disp-003).
	BytesSent bool
	// FatalCredential is true when Err is a credential-fatal upstream
	// failure (quota exhausted / auth revoked). The mover skips the
	// same-credential retry ladder for such errors: retrying a dead
	// credential only re-yields the same upstream rejection, wastes a
	// concurrency slot, and delays the switch to a healthy sibling
	// (incident afd75c81…). The executor pre-computes this flag from
	// errorsx.IsCredentialFatal so the dispatch package stays decoupled
	// from errorsx (see the import-cycle guard on CredentialRef).
	FatalCredential bool
	// AnswerlessTerminal is true when Err is an upstream stream that ended
	// with its own terminal but produced no assistant answer (the executor
	// adapter sets it from errorsx.IsAnswerlessStreamReason, only while no
	// answer reached the client).
	//
	// 2026-12-22（answerless 无感切换轮）：它是可恢复证据而非首现终态 ——
	// 规划层按 KindEmptyResponse 的可重试梯子处理（同节点重试 → 优先切可用
	// 兄弟候选），只有重试/候选全部耗尽后才以 ErrAnswerlessTerminal 专属
	// 终态结束；终态 outcome 保留 Err 与 ErrorKind（不是 attempt_cap 溢出）。
	AnswerlessTerminal bool
	// ErrorKind and HTTPStatus are optional bounded diagnostics supplied by the
	// executor adapter. Dispatch falls back to a coarse local classification.
	ErrorKind string
	// RetryAfter is the upstream Retry-After hint (R2.4: upstream hints take
	// priority over the dispatch backoff ladder, clamped to [5s, 120s]).
	// 0 = no hint. Populated by the executor adapter when the upstream
	// supplies one; dispatch never parses headers itself.
	RetryAfter time.Duration
	// HTTPStatus is the upstream status for terminal events when known.
	HTTPStatus int
	Err        error
}

// QueuedRequest is the unit of work flowing through the pipeline.
//
// INVARIANT (single-owner): at any instant exactly one executor goroutine
// owns a *QueuedRequest (hand-off, never shared). The mutable failover
// fields below are therefore safe to mutate WITHOUT a mutex — the single
// current owner is the only writer.
type QueuedRequest struct {
	ID       string // request_id
	TenantID string
	// GatewayInstanceID completes the stable lifecycle observation identity. Callers
	// wiring an ObservationSink must populate it before Submit.
	GatewayInstanceID string
	// SessionID is the Sessions V2 textual identifier (public.sessions.session_id).
	// It is distinct from the numeric public.sessions.id surrogate key used by
	// admin session_pk resolution. Populated by the executor from ExecParams.SessionID
	// so admin /sessions/{id}/timeline can group in-flight + completed requests by
	// session. Empty for one-shot traffic (probe / health checks).
	SessionID      string
	RequestedModel string // client model (may be "auto")
	ResolvedModel  string // set by the dispatcher after auto-resolution
	modelMu        sync.RWMutex

	// Ctx is the request context. Used by governors/forwarders for pacing
	// waits and to observe client disconnect.
	Ctx context.Context

	// Payload is opaque to dispatch. RouteFunc/ForwardFunc interpret it
	// (e.g. *executors.ExecParams).
	Payload any

	// Request-level failover policy. The Pipeline-wide switches are kill
	// switches; these fields are the per-request authority derived by the caller
	// from the original client model and routing constraints.
	AllowModelChange    bool
	AllowProviderChange bool
	// RetryPerCredential overrides Config.RetryPerCredential when >= 0. This
	// keeps policy.RetryPerCredential=0 meaningful for requests that must
	// switch immediately after a pre-firstbyte failure.
	RetryPerCredential int
	ModelAlternatives  []string
	InitialProviderID  int

	// CredAttempts counts the upstream attempts already spent on each
	// credential (node) for this request, keyed by credential id.
	// Failover tracking — single-owner mutation (same discipline as
	// TriedCredentials / TriedCandidates).
	//
	// ★ 2026-12-22（审计轮 · F2）：「每个节点最多 2 次请求」是**节点级**
	//   约束，而候选级排除（TriedCandidates）只覆盖 (凭据, raw model) 对 ——
	//   生产上同一个凭据可同时服务多个 raw model（211：凭据 42 同时服务
	//   MiniMax-M3.1-Flash 与 MiniMax-M3.1-Flash-Preview）⇒ 候选级预算会让
	//   同一节点被请求 4 次。CredAttempts 把预算落到凭据粒度：节点预算用满
	//   ⇒ 该节点的全部候选（所有 raw model）一并退出路由面。
	CredAttempts map[int]int

	// NodeAttemptBudget is the maximum number of upstream attempts one
	// credential (node) may receive for this request. 0 = use the package
	// default (MaxNodeFailures). Set by the dispatcher from the effective
	// retry budget so the hot-config knob and the per-node cap stay coherent.
	NodeAttemptBudget int

	// EstimatedTokens is the pre-send token estimate used by the tpm
	// governor. 0 = unknown (the tpm governor uses a conservative fixed cost).
	EstimatedTokens int

	// SelectedCred is the credential the dispatcher/mover chose for the
	// current attempt. Set before enqueueing into a Tier-2 credential queue.
	SelectedCred   CredentialRef
	selectedCredMu sync.RWMutex

	// OnNodeSwitchSummary reports a provider-neutral failover summary to the
	// request's transport. It is called only after a sibling credential has
	// been selected and successfully re-enqueued.
	OnNodeSwitchSummary func(message string)

	// OnDispatchNotice delivers structured requeue/wait/switch notices to the
	// request's transport (v6 G-Ⅲ). Unlike OnNodeSwitchSummary it fires on
	// EVERY requeue site (same-cred retry, credential switch, model switch,
	// capacity wait, scheduled park/due). The executor bridges it to the
	// handler's `: thinking:` SSE comment writer so the client sees progress
	// without the frames entering the conversation. Callbacks must be
	// non-blocking; dispatch wraps them with recover.
	OnDispatchNotice func(notice DispatchNotice)

	// The credential queue transfers ownership of this notice with the
	// request. Only the receiving forwarder may touch the response writer.
	pendingSwitch *DispatchNotice

	noticeWriterMu sync.Mutex
	retryNotice    retryNoticeHandoff

	// OnExtraUpstreamCall meters an extra upstream HTTP call issued inside
	// the current admission without a fresh Governor Acquire: reqprobe
	// param-strip / mode-fallback retries and context-length recovery
	// (R51-F15). Set by the credential forwarder right after admission; nil
	// for legacy (non-dispatch) executions and governors without the
	// ExtraCallRecorder capability. Must be non-blocking.
	OnExtraUpstreamCall func()

	// DueAt schedules future execution (定时请求, v6 G-Ⅱ). Zero = immediate.
	// A future DueAt parks the request in the pipeline's due heap when the
	// total drainer pops it; the promoter re-admits it into Tier-0 at the due
	// time. Capped by maxScheduleAhead at Submit.
	DueAt time.Time

	// LastFailover is the 回队打标 (v6 G-Ⅴ): the previous round's error kind,
	// model/credential executed, and the decided next action. Written under
	// the single-owner invariant at every requeue site. Since V6-W1.6 (R9)
	// it is a PROJECTION of the AttemptJournal tail, refreshed by
	// recordDecision — the journal is the authority.
	LastFailover FailoverMarker

	// lastFailure is the concrete outcome of the most recent upstream
	// failure (real err + bounded diagnostics such as ErrorKind / HTTPStatus /
	// AnswerlessTerminal). Single-owner like LastFailover: written by the
	// failover mover when it takes ownership and read by the dispatcher when
	// it owns the request again. It exists because LastFailover only carries
	// bounded diagnostics, not the concrete error — terminal sites reached
	// without the triggering outcome (deadline expiry after a wait, model
	// change landing on a model whose nodes were all tried in the global
	// round) still need to preserve the REAL kind and cause.
	lastFailure ForwardOutcome

	// AttemptJournal is the per-request execution trace (V6-W1.6 R9):
	// one entry per requeue/terminal decision, bounded at journalCapacity.
	// Written only via recordDecision under the single-owner invariant.
	AttemptJournal []JournalEntry
	// Counts is the cumulative per-action view of the journal (R12: the
	// attempt limit authority remains AttemptCount).
	Counts ActionCounts
	// RequestClass mirrors ir.RequestClass as a plain string ("immediate" |
	// "scheduled") so dispatch stays decoupled from internal/ir (E14).
	// Empty is derived from DueAt via requestClass().
	RequestClass string
	// journalSeq is the last allocated journal sequence number.
	journalSeq int
	// journalMu serializes recordDecision/JournalSnapshot against the
	// ownership-handoff races (audit 2026-09-10 P0): dispatch/failover can
	// still be writing a post-I/O decision while Submit's ctx-expiry path
	// runs complete() on another goroutine — both append to AttemptJournal.
	journalMu sync.Mutex

	// noticeSeq orders DispatchNotice delivery per request.
	//
	// ★ 2026-12-23（12h 审计轮 F-1 修正）：★ 原为普通 int，prepareNotice 的
	//   `qr.noticeSeq++` 在【请求已发布给重试调度器之后】仍可能执行 ⇒ 与另一个
	//   failover worker 的同字段写竞争（同一类「发布后访问 request」缺陷）。
	//   ⇒ 改为原子计数器：盖章不再依赖「独占所有权」这一易碎前提。
	noticeSeq atomic.Int64

	// ResultCh signals completion to the Submit caller. Capacity 1; sent on
	// exactly once (guarded by the completed atomic).
	ResultCh chan ForwardOutcome

	// Failover tracking — single-owner mutation.
	TriedCredentials map[int]struct{}
	// TriedCandidates tracks individual routed candidates (credential + raw
	// model pair) that already failed under the current model. One credential
	// may serve several raw models of the same client model (e.g. 211
	// minimax-m3.1-flash: MiniMax-M3.1-Flash and MiniMax-M3.1-Flash-Preview
	// on credential 42); credential-level exclusion alone cannot switch
	// between them.
	TriedCandidates map[string]struct{}
	TriedModels     map[string]struct{}
	// CredRetryCount is the same-credential error retry count (upstream 5xx/timeout).
	// Used for exponential backoff on actual failures.
	CredRetryCount int
	// CapacityRetryCount is the same-model capacity wait count.
	// Used for capacity exhaustion fixed 5s retry, does not trigger exponential backoff.
	CapacityRetryCount int
	// AttemptCount is the total number of forward attempts across all
	// credentials. Bounded by maxAttempts to prevent a request from looping
	// through an unbounded candidate set under pathological conditions.
	AttemptCount int
	// RateLimitQueuePending is set while the request is parked in the
	// retryScheduler as a rate-limit queue round (2026-12-23). onRetryDue
	// reads it to reset the per-round tried bookkeeping and re-route.
	RateLimitQueuePending bool
	// RateLimitQueueCount is how many rate-limit queue rounds this request
	// has parked for (bounded by Config.RateLimitQueueMaxRounds).
	RateLimitQueueCount int

	// Dispatch observation sequencing and attempt state are separately synchronized:
	// streaming can report first semantic byte while the forward goroutine is
	// returning, and sinks must still observe strictly increasing seq order.
	journeyMu sync.Mutex
	// JourneySeq is the last allocated lifecycle observation sequence. Producers
	// that emit request_received/route_resolved before dispatch may seed it before
	// Submit; dispatch then continues monotonically from that value.
	JourneySeq atomic.Int64
	// JourneySharedSeq and JourneyTerminal are populated by request handlers.
	// They let handler and dispatch events share one sequence/terminal owner.
	JourneySharedSeq *atomic.Int64
	JourneyTerminal  *atomic.Bool
	observationEmit  observationEmitter
	attemptMu        sync.Mutex
	attempts         []*dispatchAttempt
	currentAttempt   *dispatchAttempt

	// ===== 10-Stage Queue Timestamps (V3.1 Enhancement) =====
	// These timestamps enable precise performance analysis and bottleneck diagnosis.
	// See: docs/会话优化v3/01-需求分析与架构设计.md §2.2.6
	//
	// stages replaces the former T0..T9 pointer fields: one inline array plus
	// a set bitmask instead of nine per-stage heap allocations. Writes follow
	// the single-owner invariant; the forward-start and response-start slots
	// are additionally written under attemptMu (journey.go). Cross-package
	// consumers must take detached copies via StageTimestamps — never alias
	// the array, because failover re-enqueue rewrites earlier slots.
	stages   [reqStageCount]time.Time
	stageSet uint16
	stageMu  sync.RWMutex

	// Legacy fields (kept for backward compatibility, map to new timestamps)
	EnqueuedAt     time.Time // Deprecated: use ReqStageTotalEnqueued
	CredEnqueuedAt time.Time // Deprecated: use ReqStageCredEnqueued
	DequeuedAt     time.Time // Deprecated: use ReqStageCredDequeued

	// completed guarantees ResultCh is sent on exactly once even if a bug
	// would otherwise double-complete.
	completed atomic.Bool
	// totalQueueDone makes total execution admission release exactly once when
	// cancellation races with the FIFO drainer.
	totalQueueDone atomic.Bool

	// V6-W1.7 cluster queue-backend admission tokens. Stored by the owner
	// goroutine BEFORE the queue handoff; released via take-once swap at the
	// leave points (drainers / cancel / complete sweep), so racing releasers
	// return exactly one token each.
	clusterTotal atomic.Pointer[Admission]
	clusterModel atomic.Pointer[Admission]
	clusterCred  atomic.Pointer[Admission]

	// abandoned is set by Submit when the caller's ctx expired before the
	// pipeline finished. complete() then drops the result (no reader left).
	abandoned atomic.Bool

	// vendor snapshot for stats labels (from SelectedCred at enqueue time).
	vendor   string
	vendorMu sync.RWMutex
}

// NewQueuedRequest constructs a QueuedRequest ready for Pipeline.Submit.
func NewQueuedRequest(id, tenantID, model string, ctx context.Context, payload any) *QueuedRequest {
	now := time.Now()
	qr := &QueuedRequest{
		ID:                 id,
		TenantID:           tenantID,
		RequestedModel:     model,
		Ctx:                ctx,
		Payload:            payload,
		ResultCh:           make(chan ForwardOutcome, 1),
		TriedCredentials:   make(map[int]struct{}),
		TriedCandidates:    make(map[string]struct{}),
		CredAttempts:       make(map[int]int),
		TriedModels:        make(map[string]struct{}),
		RetryPerCredential: -1,

		EnqueuedAt: now, // Legacy: backward compatibility
	}
	// V3.1: initialize Stage 1 (arrival)
	qr.setStage(ReqStageArrived, now)
	return qr
}

func (qr *QueuedRequest) resolvedModel() string {
	qr.modelMu.RLock()
	model := qr.ResolvedModel
	qr.modelMu.RUnlock()
	return model
}

// ResolvedModelSnapshot is the cross-package read path for ResolvedModel.
// Model changes during failover (tryModelChange) happen under modelMu, so
// readers outside domains/dispatch (e.g. the executor RouteFunc/ForwardFunc
// adapters) must not read the bare field.
func (qr *QueuedRequest) ResolvedModelSnapshot() string {
	return qr.resolvedModel()
}

func (qr *QueuedRequest) setResolvedModel(model string) {
	qr.modelMu.Lock()
	qr.ResolvedModel = model
	qr.modelMu.Unlock()
}

func (qr *QueuedRequest) selectedCredential() CredentialRef {
	qr.selectedCredMu.RLock()
	ref := qr.SelectedCred
	qr.selectedCredMu.RUnlock()
	return ref
}

func (qr *QueuedRequest) setSelectedCredential(ref CredentialRef) {
	qr.selectedCredMu.Lock()
	qr.SelectedCred = ref
	qr.selectedCredMu.Unlock()
}

// SelectedCredentialSnapshot is the cross-package read path for the
// currently-selected candidate ref. ForwardFunc receives the credential
// forwarder's creation-time CredentialRef snapshot (cf.cred), which can go
// stale when the same credential is re-routed to a different raw model (model
// change) or when one credential serves several raw models of the same client
// model; the per-request SelectedCred is updated on every routing decision.
func (qr *QueuedRequest) SelectedCredentialSnapshot() CredentialRef {
	return qr.selectedCredential()
}

func (qr *QueuedRequest) selectedVendor() string {
	qr.vendorMu.RLock()
	vendor := qr.vendor
	qr.vendorMu.RUnlock()
	return vendor
}

func (qr *QueuedRequest) setVendor(vendor string) {
	qr.vendorMu.Lock()
	qr.vendor = vendor
	qr.vendorMu.Unlock()
}

func (qr *QueuedRequest) markTriedCredential(id int) {
	qr.TriedCredentials[id] = struct{}{}
}

// markTriedModel records a model as exhausted for this request.
func (qr *QueuedRequest) markTriedModel(model string) {
	if model == "" {
		return
	}
	qr.TriedModels[model] = struct{}{}
}

// HasTriedCredential reports whether the credential was already exhausted.
// Exported so the executor-supplied RouteFunc can filter tried credentials.
func (qr *QueuedRequest) HasTriedCredential(id int) bool {
	_, ok := qr.TriedCredentials[id]
	return ok
}

// hasTriedCredential is the internal alias.
func (qr *QueuedRequest) hasTriedCredential(id int) bool { return qr.HasTriedCredential(id) }

// candidateKeyOf identifies one routed candidate: the credential plus the raw
// model it forwards to. RawModel/BindingModel are matched case-insensitively
// and trimmed; candidates without a raw model (legacy callers/tests) still get
// a stable key per credential.
func candidateKeyOf(ref CredentialRef) string {
	return strconv.Itoa(ref.ProviderID) + ":" + strconv.Itoa(ref.CredentialID) + ":" +
		strings.ToLower(strings.TrimSpace(ref.RawModel)) + ":" +
		strings.ToLower(strings.TrimSpace(ref.BindingModel))
}

// markTriedCandidate records that this exact candidate failed for the current
// model. It does NOT exclude sibling raw models under the same credential.
//
// ★ 2026-12-22（12h 审计轮 · FIX-8）：同期的 unmarkTriedCandidate（回滚
// 候选标记）与 unmarkTriedCredential 已随 peekCapacitySwitch 的移除一起
// 变成**无调用方的死代码** ⇒ 一并删除（Go 编译器不报未使用的私有方法，
// 死代码只能靠调用方 grep 发现）。
func (qr *QueuedRequest) markTriedCandidate(ref CredentialRef) {
	if qr.TriedCandidates == nil {
		qr.TriedCandidates = make(map[string]struct{})
	}
	qr.TriedCandidates[candidateKeyOf(ref)] = struct{}{}
}

// HasTriedCandidate reports whether the candidate is already exhausted under
// the current model: either its credential was excluded wholesale or this
// exact credential+raw-model pair failed. Exported for the executor RouteFunc.
func (qr *QueuedRequest) HasTriedCandidate(ref CredentialRef) bool {
	if qr.hasTriedCredential(ref.CredentialID) {
		return true
	}
	// ★ 2026-12-22（审计轮 · F2）：节点级预算用满 ⇒ 该节点的所有 raw model
	//   候选一并退出（否则同一凭据可被请求 2×raw model 数次）。
	if qr.credBudgetExhausted(ref.CredentialID) {
		return true
	}
	_, ok := qr.TriedCandidates[candidateKeyOf(ref)]
	return ok
}

// recordCredAttempt books one upstream attempt against the credential's node
// budget. Called by the mover for every failed attempt on that credential.
//
// ★ 准入拒绝（熔断打开 / 指纹槽饱和）**没有出站**，不消耗节点预算 —— 它们
//
//	在 errorsx 里是终态族，梯子本来就会立刻切走。
func (qr *QueuedRequest) recordCredAttempt(credID int) {
	if qr == nil || credID == 0 {
		return
	}
	if qr.CredAttempts == nil {
		qr.CredAttempts = make(map[int]int)
	}
	qr.CredAttempts[credID]++
}

// credAttemptCount returns how many upstream attempts the credential already
// received for this request.
func (qr *QueuedRequest) credAttemptCount(credID int) int {
	if qr == nil || qr.CredAttempts == nil {
		return 0
	}
	return qr.CredAttempts[credID]
}

// nodeAttemptBudget returns the effective per-node attempt budget.
func (qr *QueuedRequest) nodeAttemptBudget() int {
	if qr == nil || qr.NodeAttemptBudget <= 0 {
		return MaxNodeFailures
	}
	return qr.NodeAttemptBudget
}

// credAttemptBudgetLeft returns how many more upstream attempts the
// credential may receive (0 = exhausted).
func (qr *QueuedRequest) credAttemptBudgetLeft(credID int) int {
	left := qr.nodeAttemptBudget() - qr.credAttemptCount(credID)
	if left < 0 {
		return 0
	}
	return left
}

// credBudgetExhausted reports whether the credential's node budget is used up.
func (qr *QueuedRequest) credBudgetExhausted(credID int) bool {
	return qr.credAttemptBudgetLeft(credID) <= 0
}

// hasTriedCandidate is the internal alias.
func (qr *QueuedRequest) hasTriedCandidate(ref CredentialRef) bool { return qr.HasTriedCandidate(ref) }

// HasTriedCandidates reports whether any credential/candidate has been marked
// tried under the current model (used by route stickiness and retry gating).
func (qr *QueuedRequest) HasTriedCandidates() bool {
	return len(qr.TriedCredentials) > 0 || len(qr.TriedCandidates) > 0
}

// ===== V3.1: 10-Stage Timestamp Slots =====

// ReqStage identifies one of the ten lifecycle timestamp slots.
type ReqStage uint8

const (
	ReqStageArrived       ReqStage = iota // Stage 1: Request arrival
	ReqStageTotalEnqueued                 // Stage 2: Total queue enqueue
	ReqStageTotalDequeued                 // Stage 3: Total queue dequeue (model routing start)
	ReqStageModelEnqueued                 // Stage 4: Model queue enqueue
	ReqStageModelDequeued                 // Stage 5: Model queue dequeue (credential selection)
	ReqStageCredEnqueued                  // Stage 6: Credential queue enqueue
	ReqStageCredDequeued                  // Stage 7: Credential queue dequeue (governor acquired)
	ReqStageForwardStart                  // Stage 8: Request forwarding to upstream
	ReqStageResponseStart                 // Stage 9: First byte received from upstream
	ReqStageResponseEnd                   // Stage 10: Response stream completed
	reqStageCount
)

// stageSetBit asserts at compile time that the stage bitmask (uint16) can
// hold every stage flag; adding an 11th..16th stage stays safe, a 17th
// fails the build instead of silently wrapping.
const stageSetBit = 1 << (reqStageCount - 1)

var _ [0]struct{} = [stageSetBit >> 16]struct{}{}

// setStage records t for the stage. Callers must hold the single-owner
// invariant (ReqStageForwardStart / ReqStageResponseStart are written under
// attemptMu by journey.go).
func (qr *QueuedRequest) setStage(s ReqStage, t time.Time) {
	qr.stageMu.Lock()
	qr.stages[s] = t
	qr.stageSet |= 1 << s
	qr.stageMu.Unlock()
}

// ReqStageTime returns the recorded timestamp for the stage; the zero time
// when the stage has not been recorded yet.
func (qr *QueuedRequest) ReqStageTime(s ReqStage) time.Time {
	qr.stageMu.RLock()
	t := qr.stages[s]
	qr.stageMu.RUnlock()
	return t
}

// SetReqStageTime installs an explicit timestamp for the stage. Production
// code should prefer the stage-specific SetTn_* helpers (time.Now());
// SetReqStageTime serves journey paths that already hold the event time and
// tests seeding deterministic values.
func (qr *QueuedRequest) SetReqStageTime(s ReqStage, t time.Time) {
	qr.setStage(s, t)
}

// StageTimestamps returns detached copies of the ten lifecycle timestamps:
// exactly one heap allocation per call, nil for stages never recorded.
// Returned pointers never alias request state, so later rewrites (failover
// re-enqueue) cannot mutate previously extracted values.
func (qr *QueuedRequest) StageTimestamps() (t0, t1, t2, t3, t4, t5, t6, t7, t8, t9 *time.Time) {
	qr.stageMu.RLock()
	stageSet := qr.stageSet
	box := qr.stages
	qr.stageMu.RUnlock()
	if stageSet == 0 {
		return
	}
	if stageSet&(1<<ReqStageArrived) != 0 {
		t0 = &box[ReqStageArrived]
	}
	if stageSet&(1<<ReqStageTotalEnqueued) != 0 {
		t1 = &box[ReqStageTotalEnqueued]
	}
	if stageSet&(1<<ReqStageTotalDequeued) != 0 {
		t2 = &box[ReqStageTotalDequeued]
	}
	if stageSet&(1<<ReqStageModelEnqueued) != 0 {
		t3 = &box[ReqStageModelEnqueued]
	}
	if stageSet&(1<<ReqStageModelDequeued) != 0 {
		t4 = &box[ReqStageModelDequeued]
	}
	if stageSet&(1<<ReqStageCredEnqueued) != 0 {
		t5 = &box[ReqStageCredEnqueued]
	}
	if stageSet&(1<<ReqStageCredDequeued) != 0 {
		t6 = &box[ReqStageCredDequeued]
	}
	if stageSet&(1<<ReqStageForwardStart) != 0 {
		t7 = &box[ReqStageForwardStart]
	}
	if stageSet&(1<<ReqStageResponseStart) != 0 {
		t8 = &box[ReqStageResponseStart]
	}
	if stageSet&(1<<ReqStageResponseEnd) != 0 {
		t9 = &box[ReqStageResponseEnd]
	}
	return
}

// ===== V3.1: 9-Stage Timestamp Setters =====
// These methods are called at each pipeline stage to record timing for performance analysis.

// SetT1_TotalEnqueued records Stage 2: Total queue enqueue
func (qr *QueuedRequest) SetT1_TotalEnqueued() {
	qr.setStage(ReqStageTotalEnqueued, time.Now())
}

// SetT2_TotalDequeued records Stage 3: Total queue dequeue (model routing start)
func (qr *QueuedRequest) SetT2_TotalDequeued() {
	qr.setStage(ReqStageTotalDequeued, time.Now())
}

// SetT3_ModelEnqueued records Stage 4: Model queue enqueue
func (qr *QueuedRequest) SetT3_ModelEnqueued() {
	qr.setStage(ReqStageModelEnqueued, time.Now())
}

// SetT4_ModelDequeued records Stage 5: Model queue dequeue (credential selection)
func (qr *QueuedRequest) SetT4_ModelDequeued() {
	qr.setStage(ReqStageModelDequeued, time.Now())
}

// SetT5_CredEnqueued records Stage 6: Credential queue enqueue
func (qr *QueuedRequest) SetT5_CredEnqueued() {
	now := time.Now()
	qr.setStage(ReqStageCredEnqueued, now)
	qr.CredEnqueuedAt = now // Legacy: backward compatibility
}

// SetT6_CredDequeued records Stage 7: Credential queue dequeue (governor acquired)
func (qr *QueuedRequest) SetT6_CredDequeued() {
	now := time.Now()
	qr.setStage(ReqStageCredDequeued, now)
	qr.DequeuedAt = now // Legacy: backward compatibility
}

// SetT7_ForwardStart records Stage 8: Request forwarding to upstream
func (qr *QueuedRequest) SetT7_ForwardStart() {
	qr.setStage(ReqStageForwardStart, time.Now())
}

// SetT8_ResponseStart is the compatibility alias for MarkFirstSemanticByte.
// New streaming integrations should call MarkFirstSemanticByte directly.
func (qr *QueuedRequest) SetT8_ResponseStart() {
	qr.MarkFirstSemanticByte()
}

// SetT9_ResponseEnd records Stage 10: Response stream completed
func (qr *QueuedRequest) SetT9_ResponseEnd() {
	qr.setStage(ReqStageResponseEnd, time.Now())
}

// GetQueueWaitDuration returns total time spent waiting in queues (T0→T6)
func (qr *QueuedRequest) GetQueueWaitDuration() time.Duration {
	qr.stageMu.RLock()
	t0, t6 := qr.stages[ReqStageArrived], qr.stages[ReqStageCredDequeued]
	qr.stageMu.RUnlock()
	if t6.IsZero() {
		return 0
	}
	return t6.Sub(t0)
}

// GetUpstreamLatency returns time from forward start to first byte (T7→T8)
func (qr *QueuedRequest) GetUpstreamLatency() time.Duration {
	qr.stageMu.RLock()
	t7, t8 := qr.stages[ReqStageForwardStart], qr.stages[ReqStageResponseStart]
	qr.stageMu.RUnlock()
	if t7.IsZero() || t8.IsZero() {
		return 0
	}
	return t8.Sub(t7)
}

// GetStreamingDuration returns response body transfer time (T8→T9)
func (qr *QueuedRequest) GetStreamingDuration() time.Duration {
	qr.stageMu.RLock()
	t8, t9 := qr.stages[ReqStageResponseStart], qr.stages[ReqStageResponseEnd]
	qr.stageMu.RUnlock()
	if t8.IsZero() || t9.IsZero() {
		return 0
	}
	return t9.Sub(t8)
}

// GetTotalDuration returns end-to-end time (T0→T9)
func (qr *QueuedRequest) GetTotalDuration() time.Duration {
	qr.stageMu.RLock()
	t0, t9 := qr.stages[ReqStageArrived], qr.stages[ReqStageResponseEnd]
	qr.stageMu.RUnlock()
	if t9.IsZero() {
		return 0
	}
	return t9.Sub(t0)
}

// stageSeconds returns end.Sub(start) in seconds when both timestamps are
// recorded and end >= start. Used by Prometheus stage histograms.
func stageSeconds(start, end time.Time) (float64, bool) {
	if start.IsZero() || end.IsZero() {
		return 0, false
	}
	d := end.Sub(start)
	if d < 0 {
		return 0, false
	}
	return d.Seconds(), true
}
