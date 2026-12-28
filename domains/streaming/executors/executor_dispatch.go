package executors

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/credentialfpslot"
	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/domains/transformation"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/hotconfig"
	"github.com/kaixuan/llm-gateway-go/internal/endpointselect"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/internal/liveactions"
	"github.com/kaixuan/llm-gateway-go/internal/requestflow"
	"github.com/kaixuan/llm-gateway-go/internal/routedmodel"
	"github.com/kaixuan/llm-gateway-go/internal/runctx"
	"github.com/kaixuan/llm-gateway-go/metrics"
	"github.com/kaixuan/llm-gateway-go/provider"
	providercatalog "github.com/kaixuan/llm-gateway-go/provider/catalog"
	"github.com/kaixuan/llm-gateway-go/settings"
	upstreampkg "github.com/kaixuan/llm-gateway-go/upstream"
)

// executor_dispatch.go implements the multi-tier dispatch pipeline
// (domains/dispatch) — per-credential queues, peak-flattening governor,
// tiered credential/model failover. Since AUDIT_24H B2b (2026-08-17) this is
// the ONLY execute path: the dispatch_v2.enabled kill-switch and the legacy
// synchronous candidate loop in Execute were retired. The dispatch path
// reuses the SAME primitives (Router, Limiter, Circuit, FpSlots,
// executeOpenAI/executeAnthropic) so streaming/retry/state semantics are
// preserved. The MM-1/MM-2 outbound attachment transforms were ported here
// from the retired loop (they had silently never run under dispatch). See
// docs/会话优化v2/57-多层队列调度架构设计方案.md.

// dispatchCtx carries the per-request context the shared pipeline's adapters
// need. Stored in QueuedRequest.Payload so the long-lived Pipeline (built once)
// can serve every request without per-request closure allocation.
type dispatchCtx struct {
	params         *ExecParams
	candidates     []provider.Candidate
	byModel        map[string][]provider.Candidate
	initialModel   string
	holder         string
	fpSlotDegraded bool
	// fpTail carries the candidates the fingerprint-slot partition demoted
	// (preemptable first, then slotless; fpTailTier maps each credential to
	// its tier). They are failover targets, never first choices: dispatchRoute
	// appends them only on a re-route, after a failure or a capacity wait.
	fpTail        []provider.Candidate
	fpTailByModel map[string][]provider.Candidate
	fpTailTier    map[int]string
	retryPerCred  int
	tTotal        time.Time
	stickyCredID  *int // session-affinity pin (honored on first attempt; excluded once tried)
	// stickyFailed / stickyFailKind (2026-09-19 会话保持): 本请求内 sticky
	// 钉住的凭据是否被尝试过且失败，及其最终错误类型。由 dispatchForward
	// 失败分支记录（pipeline 对同一请求的 attempt 串行，无需加锁），
	// recordDispatchSuccess 据此决定会话"保持原绑定"还是"迁移到新节点"。
	stickyFailed   bool
	stickyFailKind errorsx.ErrorKind

	// Submit may return on cancellation while a planner is finishing. Keep
	// the returned trace detached from subsequent planning evaluations.
	traceMu     sync.Mutex
	routeRounds []TraceRound

	// attemptSeq counts the upstream attempts of this request (1-based).
	//
	// 2026-12-28（12h 审计 P2-1）：2026-08-17 的 AUDIT_24H B2b 重构把老执行
	// 路径（executor.go 内联候选循环）整体退役，改由 dispatch 管线独占候选
	// 周期；该循环里「凭据故障转移之间重置流捕获器」的那一行
	// （params.Capture.Reset()）随循环一起被删掉，而 dispatch 管线内没有任何
	// 接管者（domains/dispatch 全域零 audit.Capture 引用）。请求级的
	// *audit.StreamCapture 因此被所有候选尝试共享 ⇒ 失败尝试的 chunk 计数、
	// 响应正文与 interrupted 标志会并入成功尝试的审计行（失败凭据的半截正文
	// 出现在成功行的 stream_text_content 里）。attemptSeq 用于恢复「第 2 次
	// 尝试起先重置捕获器」的老语义。
	attemptSeq atomic.Int32
}

// resetCaptureForAttempt 把请求级流捕获器对齐到本次尝试的起点。
//
// 第 1 次尝试不重置（捕获器本就是请求新建的）；第 2 次尝试起重置，语义与
// 2026-08-17 之前老执行路径完全一致（executor.go 内联候选循环中的
// params.Capture.Reset()）。Reset() 自身保留 finalFinish / supplierTimeoutReason
// （请求级诊断证据，见 domains/hooks/audit/audit.go 的 KEEP 注释），清零的只是
// 逐尝试的 chunk 计数 / 正文 / 标志位。
//
// 判定用「捕获器是否存在」而非老路径的 params.IsStream 代理条件：捕获器一旦
// 存在，它记的就是「本次尝试」的数据，必须按尝试隔离；老路径的 IsStream 只是
// 「有没有捕获器」的粗略代理（捕获器由 handler 按流式请求创建）。
func (d *dispatchCtx) resetCaptureForAttempt() {
	if d == nil || d.params == nil {
		return
	}
	if d.attemptSeq.Add(1) <= 1 {
		return
	}
	if d.params.Capture == nil {
		return
	}
	d.params.Capture.Reset()
}

// SetDispatchPipeline wires the V2 dispatch pipeline. The pipeline is the
// sole execution path; a nil pipeline is a startup wiring error and causes
// Execute to fail explicitly rather than falling back to a legacy loop.
func (e *Executor) SetDispatchPipeline(p *dispatch.Pipeline) { e.dispatchPipeline = p }

// SetDispatchModelRecommender wires the autoroute decision service used after
// the current model's credentials are exhausted before the first byte.
func (e *Executor) SetDispatchModelRecommender(d DispatchModelRecommender) {
	e.dispatchModelRecommender = d
}

// NewDispatchPipeline builds the shared, long-lived dispatch.Pipeline with
// adapters that read per-request context from QueuedRequest.Payload. Call once
// at startup (cmd/gateway), then SetDispatchPipeline + pipeline.Start().
//
// R28-Q-1 (2026-09-30 round 29): hotCfg seeds the pipeline from the
// llmgw_dispatch_* hotconfig keys. It was previously accepted by
// dispatch.Deps but never passed, so every knob (total queue capacity,
// queue depth, worker counts, retry budgets) was permanently stuck at
// DefaultConfig in production. Pass nil to keep the defaults (tests).
func (e *Executor) NewDispatchPipeline(hotCfg *hotconfig.Config) *dispatch.Pipeline {
	deps := dispatch.Deps{
		RouteFunc:            e.dispatchRoute,
		ModelResolveFunc:     e.dispatchResolveModel,
		ModelRecommendFunc:   e.dispatchRecommendModels,
		ForwardFunc:          e.dispatchForward,
		AllowModelChangeFunc: dispatch.IsModelChangeEnabled,
	}
	if hotCfg != nil {
		cfg := dispatch.LoadConfig(hotCfg)
		hot := &atomic.Value{}
		hot.Store(&cfg)
		deps.HotCfg = hot
	}
	return dispatch.NewPipeline(deps)
}

// dispatchRoute is the executor-supplied RouteFunc: it re-ranks the request's
// planned candidates via the Router, drops unavailable / already-tried ones,
// and maps them to dispatch.CredentialRef (best first).
func (e *Executor) dispatchRoute(ctx context.Context, qr *dispatch.QueuedRequest) ([]dispatch.CredentialRef, error) {
	dctx, ok := qr.Payload.(*dispatchCtx)
	if !ok || dctx == nil {
		return nil, errDispatchBadPayload
	}
	// Honor session sticky pinning on the first attempt so prompt-cache
	// affinity (Anthropic/OpenAI cache) and session continuity are preserved.
	// Once the sticky cred is tried-and-failed it is in qr.TriedCredentials
	// and naturally excluded here, so failover is unaffected.
	var sticky *int
	if !qr.HasTriedCandidates() {
		sticky = dctx.stickyCredID
	}
	model := qr.ResolvedModelSnapshot()
	planned := e.Router.PlanCandidatesPinned(
		ctx, e.dispatchCandidatesForModel(ctx, dctx, model), sticky, dctx.params.PinCredentialID, dctx.params.Policy, nil,
		dctx.params.TenantID, dctx.params.ClientModel, dctx.params.RequestID,
	)
	refs := dispatchRefsFor(qr, planned, dctx.params.PinCredentialID)
	// 2026-08-13: X-LLM-Pin-Credential hard filter. A trusted internal caller
	// (self-check / node-probe) pinned routing to one credential; drop every
	// other candidate so the probe verdict is attributable to that exact node.
	// If the pinned credential is unavailable/absent the request will exhaust
	// and fail with a clear no-candidate error rather than silently spilling to
	// a different node.
	if pin := dctx.params.PinCredentialID; pin != nil {
		filtered := make([]dispatch.CredentialRef, 0, 1)
		for _, r := range refs {
			if r.CredentialID == *pin {
				filtered = append(filtered, r)
			}
		}
		dctx.recordRouteOrder(model, filtered)
		return filtered, nil
	}
	refs = e.dispatchRouteSoftRank(refs)
	// ★ 2026-11-28（glm-5.3-flash 单候选 429 事故）：指纹槽降档的候选在这里
	// 加入梯子——只在**primary 已经帮不上忙**时：已有候选失败过、排队等过
	// 容量、或 primary 在 Router 可用性门下一个不剩（此时不放尾档就是零尝试
	// 直接「无路由」）。其余首试路径与修前逐字一致；primary 全败即可接着切，
	// 而不是直接终态「All providers unavailable」。
	if len(refs) == 0 || qr.HasTriedCandidates() || qr.CapacityRetryCount > 0 {
		refs = append(refs, e.fpTailRefs(ctx, dctx, qr, model, refs)...)
	}
	// ★ 2026-12-23（L464 轮 · 设计 D-3）：路由把「处于本进程限流窗」的候选全部
	//   过滤掉时，正常规划为空 ⇒ 请求会直接 no-route 终态。这里把节流注册表
	//   命中的候选交回调度器（进入 Tier-2 并在 waitThrottle 排队 + 发 thinking
	//   状态），再交由限流排队轮收口。只在空集且无 pin 时生效。
	if len(refs) == 0 {
		refs = e.throttledFallbackRefs(ctx, dctx, qr, model)
	}
	// V3.3-OBS OBS-B1 (2026-08-15): dispatch_v2 路径的 credential_selected
	// 动作事件（S5，Router.PlanCandidates 输出，best-first 首个 ref）。
	if len(refs) > 0 {
		e.liveActions.Emit(ctx, liveactions.ActionEvent{
			RequestID:    qr.ID,
			Action:       liveactions.ActionCredentialSelected,
			Model:        qr.ResolvedModelSnapshot(),
			CredentialID: refs[0].CredentialID,
			Detail: map[string]string{
				"candidates": strconv.Itoa(len(refs)),
			},
		})
	}
	dctx.recordRouteOrder(model, refs)
	return refs, nil
}

func (d *dispatchCtx) recordRouteOrder(model string, refs []dispatch.CredentialRef) {
	candidates := make([]TraceCandidate, 0, len(refs))
	for _, ref := range refs {
		candidates = append(candidates, traceCandidateForRef(ref))
	}
	d.traceMu.Lock()
	defer d.traceMu.Unlock()
	d.routeRounds = append(d.routeRounds, TraceRound{Model: model, Candidates: candidates})
}

func (d *dispatchCtx) decisionTrace() *Trace {
	d.traceMu.Lock()
	defer d.traceMu.Unlock()
	if len(d.routeRounds) == 0 {
		return nil
	}
	return &Trace{
		ExecutionSource:   "dispatch",
		PlannedModel:      d.routeRounds[0].Model,
		PlannedCandidates: d.routeRounds[0].Candidates,
		RerouteRounds:     append([]TraceRound(nil), d.routeRounds[1:]...),
	}
}

func traceCandidateForRef(ref dispatch.CredentialRef) TraceCandidate {
	return TraceCandidate{ProviderID: ref.ProviderID, CredentialID: ref.CredentialID,
		ProviderName: ref.Vendor, RawModel: ref.RawModel, BindingModel: ref.BindingModel,
		Tier: ref.RoutingTier, BillingMode: ref.BillingMode, ConfiguredWeight: ref.RoutingWeight,
		DynamicPriority: ref.DynamicPriority}
}

// dispatchRefsFor maps planned candidates to dispatch refs, dropping the
// unavailable and the already-tried ones.
func dispatchRefsFor(qr *dispatch.QueuedRequest, planned []provider.Candidate, pin *int) []dispatch.CredentialRef {
	refs := make([]dispatch.CredentialRef, 0, len(planned))
	for _, c := range planned {
		ref := candidateToRef(c)
		if !dispatchCandidateAllowed(c, pin) || qr.HasTriedCandidate(ref) {
			continue
		}
		refs = append(refs, ref)
	}
	return refs
}

// fpTailRefs plans the fingerprint-slot tail for a re-route and maps it to
// refs that do not duplicate the primary set.
//
// ★ The tail goes through the same Router availability gate as the primary
// set. A circuit_open preflight rejection is terminal in the failover ladder
// (errorsx terminalActionKind), so a demoted candidate whose breaker opened
// since the request started must not reach Forward — it would end the request
// before a later, healthy sibling. Within the tail, preemptable candidates
// stay ahead of slotless ones whatever the re-rank did: preempting an idle
// holder still yields a real slot, a slotless run does not.
//
// 2026-11-29 订正：上面「熔断预检拒绝会终结请求」已不成立 —— dispatch 规划层
// 现在把准入拒绝落空进兄弟切换（switchSiblingOnTerminal）。Router 可用性门
// 照旧：已熔断的候选不该再被送到 Forward 去烧一次准入。
func (e *Executor) fpTailRefs(ctx context.Context, dctx *dispatchCtx, qr *dispatch.QueuedRequest, model string, primary []dispatch.CredentialRef) []dispatch.CredentialRef {
	tail := dctx.fpTailForModel(model)
	if len(tail) == 0 {
		return nil
	}
	planned := e.Router.PlanCandidatesPinned(
		ctx, tail, nil, dctx.params.PinCredentialID, dctx.params.Policy, nil,
		dctx.params.TenantID, dctx.params.ClientModel, dctx.params.RequestID,
	)
	refs := make([]dispatch.CredentialRef, 0, len(planned))
	slotless := make([]dispatch.CredentialRef, 0, len(planned))
	for _, c := range planned {
		ref := candidateToRef(c)
		if refHasCandidate(primary, c) || qr.HasTriedCandidate(ref) || !dispatchCandidateAllowed(c, nil) {
			continue
		}
		if dctx.fpTailTier[c.CredentialID] == "preemptable" {
			refs = append(refs, ref)
		} else {
			slotless = append(slotless, ref)
		}
	}
	if len(refs)+len(slotless) == 0 {
		return nil
	}
	slog.Info("dispatch: fingerprint-slot tail joined the failover ladder",
		"request_id", dctx.params.RequestID,
		"model", model,
		"preemptable", len(refs),
		"slotless", len(slotless),
	)
	return append(refs, slotless...)
}

func refHasCredential(refs []dispatch.CredentialRef, credentialID int) bool {
	for _, r := range refs {
		if r.CredentialID == credentialID {
			return true
		}
	}
	return false
}

// refHasCandidate reports whether refs already contains this exact
// credential+raw-model candidate. Different raw models served by the same
// credential are distinct failover candidates (2026-12-22).
func refHasCandidate(refs []dispatch.CredentialRef, c provider.Candidate) bool {
	candRef := candidateToRef(c)
	for _, r := range refs {
		if !candidateRefKeyEqual(r, candRef) {
			continue
		}
		return true
	}
	return false
}

func candidateRefKeyEqual(a, b dispatch.CredentialRef) bool {
	if a.CredentialID != b.CredentialID {
		return false
	}
	rawA, rawB := strings.TrimSpace(a.RawModel), strings.TrimSpace(b.RawModel)
	bindA, bindB := strings.TrimSpace(a.BindingModel), strings.TrimSpace(b.BindingModel)
	if rawA == "" && rawB == "" && bindA == "" && bindB == "" {
		// Legacy callers/tests without raw-model metadata: credential identity
		// is all the candidate key has.
		return true
	}
	return strings.EqualFold(rawA, rawB) && strings.EqualFold(bindA, bindB)
}

// matchCandidateForRef picks the routed candidate for a dispatch ref. An exact
// candidate+raw-model match wins; a ref without raw-model metadata (legacy
// callers/tests) degrades to the first candidate on that credential.
func matchCandidateForRef(cands []provider.Candidate, ref dispatch.CredentialRef) provider.Candidate {
	for _, c := range cands {
		if candidateMatchesRef(c, ref) {
			return c
		}
	}
	if strings.TrimSpace(ref.RawModel) == "" {
		for _, c := range cands {
			if c.CredentialID == ref.CredentialID {
				return c
			}
		}
	}
	return provider.Candidate{}
}

// candidateMatchesRef selects the exact routed candidate for a dispatch ref.
// A ref without RawModel (legacy callers/tests) degrades to credential match.
func candidateMatchesRef(c provider.Candidate, ref dispatch.CredentialRef) bool {
	if c.CredentialID != ref.CredentialID {
		return false
	}
	wantRaw := strings.TrimSpace(ref.RawModel)
	if wantRaw != "" && !strings.EqualFold(strings.TrimSpace(c.RawModel), wantRaw) {
		return false
	}
	wantBind := strings.TrimSpace(ref.BindingModel)
	if wantBind != "" && strings.TrimSpace(c.BindingRawModel()) != "" &&
		!strings.EqualFold(strings.TrimSpace(c.BindingRawModel()), wantBind) {
		return false
	}
	return true
}

// fpTailForModel returns the demoted candidates for a model. Only the
// request's initial model has any: alternate models are resolved unpartitioned.
func (d *dispatchCtx) fpTailForModel(model string) []provider.Candidate {
	if d == nil {
		return nil
	}
	if model == "" || model == d.initialModel {
		return d.fpTail
	}
	return d.fpTailByModel[model]
}

// annotateFpTail records the demotion state on a failure context: how many
// candidates were demoted, and whether this failure happened on one of them.
func (d *dispatchCtx) annotateFpTail(extra map[string]any, credentialID int) {
	if d == nil || extra == nil || len(d.fpTail) == 0 {
		return
	}
	extra["fp_demoted_candidates"] = len(d.fpTail)
	if tier, ok := d.fpTailTier[credentialID]; ok {
		extra["fp_slot_tier"] = tier
	}
}

// throttledFallbackRefs offers rate-limit-windowed candidates back to the
// dispatcher when the normal route plan came back empty (D-3, 2026-12-23).
//
// Why: URSM authoritative / availability filters can drop every candidate
// while the credential is still inside this process's shared throttle window;
// without this fallback the request would fail no-route immediately instead
// of parking at the admission gate and telling the client (thinking channel)
// that it is queued. Only fires on an empty route with no probe pin, keeps
// DB-level gates (dispatchCandidateAllowed), skips already-tried candidates,
// and never adds non-throttled candidates (true no-route stays no-route).
func (e *Executor) throttledFallbackRefs(ctx context.Context, dctx *dispatchCtx, qr *dispatch.QueuedRequest, model string) []dispatch.CredentialRef {
	if e == nil || e.dispatchPipeline == nil || dctx == nil || dctx.params == nil {
		return nil
	}
	reg := e.dispatchPipeline.ThrottleRegistry()
	if reg == nil {
		return nil
	}
	refs := throttledFallbackRefs(
		e.dispatchCandidatesForModel(ctx, dctx, model),
		qr,
		dctx.params.PinCredentialID,
		reg.IsThrottled,
	)
	if len(refs) > 0 {
		metrics.RecordDispatchThrottledFallback(len(refs))
		slog.Info("dispatch: throttled candidates offered to the rate-limit queue",
			"request_id", dctx.params.RequestID,
			"model", model,
			"candidates", len(refs))
	}
	return refs
}

// throttledFallbackRefs is the pure core of D-3 (unit-testable without a
// full Executor / Router).
func throttledFallbackRefs(
	cands []provider.Candidate,
	qr *dispatch.QueuedRequest,
	pin *int,
	isThrottled func(int) bool,
) []dispatch.CredentialRef {
	if len(cands) == 0 || pin != nil || isThrottled == nil {
		return nil
	}
	out := make([]dispatch.CredentialRef, 0, len(cands))
	for _, c := range cands {
		if !dispatchCandidateAllowed(c, nil) {
			continue
		}
		ref := candidateToRef(c)
		if qr != nil && qr.HasTriedCandidate(ref) {
			continue
		}
		if !isThrottled(c.CredentialID) {
			continue
		}
		out = append(out, ref)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (e *Executor) dispatchRouteSoftRank(refs []dispatch.CredentialRef) []dispatch.CredentialRef {
	if !e.capacityAwareSortOn || e.capacityAwareSnapFn == nil {
		return refs
	}
	return dispatch.ApplySoftPenalty(refs, e.capacityAwareSnapFn)
}

// dispatchCandidateAllowed preserves a trusted probe pin that the router has
// already rescued from runtime availability filtering; ordinary traffic still
// requires the candidate's normal availability gate.
// (2026-12-20 G4 半开兜底修复) 半开候选即使不可用也必须尝试。
func dispatchCandidateAllowed(candidate provider.Candidate, pinCredentialID *int) bool {
	return pinCredentialID != nil || candidate.HalfOpen || candidate.IsAvailable()
}

// dispatchResolveModel returns the requested concrete model plus request-scoped
// alternatives. Auto-route has already rewritten the request body and candidate
// list before Execute; the fallback list is explicitly carried in ExecParams so
// dispatch does not have to infer intent from the rewritten body.
func (e *Executor) dispatchResolveModel(_ context.Context, requested string, _ []string) (string, []string, error) {
	return requested, nil, nil
}

func (e *Executor) dispatchRecommendModels(ctx context.Context, qr *dispatch.QueuedRequest, tried []string) ([]string, error) {
	dctx, ok := qr.Payload.(*dispatchCtx)
	if !ok || dctx == nil || dctx.params == nil {
		return nil, errDispatchBadPayload
	}
	params := dctx.params
	if e.dispatchModelRecommender == nil || !params.DispatchAllowModelChange {
		return nil, autoroute.ErrNoCandidates
	}
	models, err := e.dispatchModelRecommender.RecommendModelAlternatives(ctx, autoroute.ModelAlternativeRequest{
		Task:            autoroute.TaskType(params.DispatchAutoTask),
		Signals:         params.DispatchAutoSignals,
		Profile:         autoroute.Profile(params.DispatchAutoProfile),
		SessionID:       params.SessionID,
		WorkType:        params.DispatchAutoWorkType,
		InitialModel:    dctx.initialModel,
		TriedModels:     append([]string(nil), tried...),
		PreferredModels: append([]string(nil), params.DispatchModelAlternatives...),
	})
	if err != nil || params.DispatchModelAllowed == nil {
		return models, err
	}
	allowed := make([]string, 0, len(models))
	for _, model := range models {
		if params.DispatchModelAllowed(ctx, model) {
			allowed = append(allowed, model)
		}
	}
	if len(allowed) == 0 {
		return nil, autoroute.ErrNoCandidates
	}
	return allowed, nil
}

// dispatchForward is the executor-supplied ForwardFunc: one per-candidate
// upstream attempt.
func (e *Executor) dispatchForward(ctx context.Context, qr *dispatch.QueuedRequest, ref dispatch.CredentialRef) dispatch.ForwardOutcome {
	dctx, ok := qr.Payload.(*dispatchCtx)
	if !ok || dctx == nil {
		return dispatch.ForwardOutcome{Err: errDispatchBadPayload}
	}
	// ForwardFunc 收到的是凭据级 forwarder 创建时缓存的 cf.cred 快照：同一
	// 凭据被重路由到别的 raw model（换模型），或同一凭据服务同一 client
	// model 下多个 raw model（如 211 minimax-m3.1-flash 的 Flash/Preview）时，
	// cf.cred 的 RawModel 会过期。每请求的 SelectedCred 才是本次选中的候选。
	target := ref
	if sel := qr.SelectedCredentialSnapshot(); sel.CredentialID == ref.CredentialID {
		if strings.TrimSpace(sel.RawModel) != "" || strings.TrimSpace(sel.BindingModel) != "" {
			target = sel
		}
	}
	cands := e.dispatchCandidatesForModel(ctx, dctx, qr.ResolvedModelSnapshot())
	cand := matchCandidateForRef(cands, target)
	if cand.CredentialID == 0 {
		// The ref may point at a demoted (fingerprint-slot tail) candidate.
		cand = matchCandidateForRef(dctx.fpTailForModel(qr.ResolvedModelSnapshot()), target)
	}
	if cand.CredentialID == 0 {
		return dispatch.ForwardOutcome{Err: errDispatchNoCandidate}
	}
	attemptRef, ok := qr.ActiveAttemptRef()
	if !ok {
		return dispatch.ForwardOutcome{Err: errDispatchMissingAttempt}
	}
	// ActionUpstreamRequest is emitted by beginUpstreamAttempt immediately
	// before the real HTTP call. Dispatch preparation can still fail in the
	// circuit, limiter, or key rotator and must not look like provider traffic.
	//
	// 逐尝试的审计捕获器隔离在 forwardForDispatch 内完成（见该函数内的
	// P2-1 注释）：那是「本次上游尝试真正开始」的唯一收敛点。
	return e.forwardForDispatch(dctx, cand, attemptRef.AttemptID, qr.FirstSemanticByteCallback(), qr.OnExtraUpstreamCall, ctx)
}

// selectDispatchEndpoint resolves a candidate only when the selector flag is
// enabled. An unavailable native executor must never receive selector traffic.
//
// A6 (2026-11-28 owner 拍板): wantFamily now flows from the candidate's
// canonical family (models_canonical.family via provider.Candidate.ModelFamily)
// instead of a constant empty string, activating the selector's Stage 1B/2/3
// family-match stages. Family candidates are preferred only WITHIN the same
// protocol (protocol match outranks family match by design, see
// internal/endpointselect stage ordering), so a family mismatch can never
// redirect traffic to a different wire format — worst case is Stage 4
// primary fallback, identical to the pre-A6 behavior.
func selectDispatchEndpoint(cand provider.Candidate, clientProtocol string, flags *settings.P4FeatureFlags) provider.Candidate {
	if flags == nil || !flags.EndpointSelectorEnabled {
		// r0926 P4 审计遗留（十六轮 E6c）：flag-off 的主端点回退此前完全
		// 不可观测——灰度判读分不清「没开选择器」与「选择器决策回退」。
		// Debug 级 + Enabled 前置（十八轮 M-5）：避免 flag-off 热路径上
		// 每请求无条件装箱 4 个 slog 参数。
		if slog.Default().Enabled(context.Background(), slog.LevelDebug) {
			slog.Debug("endpoint_selector_decision: flag off, primary endpoint fallback",
				"model", cand.RawModel, "base_url", cand.BaseURL,
				"client_protocol", clientProtocol,
				"match_rule", "flag_off_fallback")
		}
		return cand
	}
	endpoints := make([]endpointselect.EndpointLite, 0, len(cand.NativeEndpoints))
	for _, ep := range cand.NativeEndpoints {
		if ep.Protocol == providercatalog.ProtocolOllamaNative && !flags.OllamaNativeEnabled {
			continue
		}
		endpoints = append(endpoints, ep)
	}
	if clientProtocol == "" {
		clientProtocol = providercatalog.ProtocolOpenAICompletions
	}
	// A6: pass the candidate's canonical family as wantFamily. The selector
	// itself normalizes matching against EndpointLite.VendorNative (both are
	// free discovery-canonical family strings); empty family keeps the
	// historical Stage 1C semantics unchanged.
	decision := endpointselect.Select(endpointselect.CandidateLite{
		BaseURL: cand.BaseURL, Protocol: cand.Protocol, NativeEndpoints: endpoints,
	}, endpointselect.Protocol(clientProtocol), cand.ModelFamily)
	if decision.Protocol == endpointselect.ProtocolOllamaNative && !flags.OllamaNativeEnabled {
		return cand
	}
	// r0926 audit finding #2: the decision's MatchRule / EndpointID /
	// VendorNative / Passthrough were computed and then dropped on the floor.
	// docs §6.4 / AC8 require them as trace attributes, and without them the
	// gray release is unobservable — you cannot tell stage1c from stage4, nor
	// prove the canary only moved traffic you intended. Emitted ONLY when the
	// selector is on, so the flag-off path keeps its zero-overhead claim.
	//
	// Known gap (recorded, not fixed here): Decision.Passthrough is reported
	// but never consumed — P5 owns the byte-level passthrough executor. Every
	// stage1a hit still goes through the IR-bridged Ollama executor.
	slog.Info("endpoint_selector_decision",
		"match_rule", decision.MatchRule,
		"client_protocol", clientProtocol,
		"want_family", cand.ModelFamily,
		"endpoint_protocol", string(decision.Protocol),
		"endpoint_id", decision.EndpointID,
		"vendor_native", decision.VendorNative,
		"passthrough", decision.Passthrough,
		"primary_protocol", cand.Protocol,
		"primary_base_url", cand.BaseURL,
		"decision_base_url", decision.BaseURL,
		"native_endpoint_count", len(endpoints),
	)
	cand.BaseURL, cand.Protocol = decision.BaseURL, string(decision.Protocol)
	return cand
}

// dispatchRoute names which executor the protocol switch should hand the
// attempt to. It is a pure function of (protocol, flags) so the FF contract
// is unit-testable without standing up an upstream.
type dispatchRoute int

const (
	routeOpenAI       dispatchRoute = iota // default: /v1/chat/completions
	routeAnthropic                         // /v1/messages
	routeOllamaNative                      // Ollama /api/chat (NDJSON)
	routeGeminiNative                      // Gemini /v1beta/models/{m}:generateContent
)

// classifyDispatchRoute maps a candidate protocol onto its executor.
//
// r0926 audit finding #1 (critical, flag-gate regression): before P4 the
// dispatch switch had no ollama-native case, so a candidate whose
// providers.protocol was "ollama-native" fell through to `default` and was
// served by executeOpenAI against Ollama's OpenAI-compatible endpoint
// (POST /v1/chat/completions — documented in docs/vendor-formats/ollama.md
// "兼容模式"). The P4 wiring replaced that fallthrough with a hard
// KindUnsupportedFeature while FF_OLLAMA_NATIVE=false.
//
// That is a live outage, not a conservative default:
//
//   - "ollama" is an accepted alias that NormalizeProviderProtocol maps to
//     "ollama-native" (provider/catalog/protocol_normalize.go), and the V800
//     backfill copies providers.protocol verbatim into the endpoint table, so
//     ollama-native primaries exist in real catalogs.
//   - The hard fail was reachable with BOTH flags off, i.e. it was not
//     gated by any rollout lever, and setting FF_OLLAMA_NATIVE=false did not
//     restore the old path — so the one documented rollback (docs §5.3)
//     could not undo it.
//
// Contract: FF_OLLAMA_NATIVE=false must be byte-equivalent to pre-P4
// dispatch. So a disabled ollama-native candidate degrades to routeOpenAI
// (the legacy compat path), NOT to an error. Enabling the flag is what
// switches the request onto /api/chat. Note this cannot mis-route traffic
// the selector chose: selectDispatchEndpoint already filters ollama-native
// endpoints out of the selector input while the flag is off, so the only way
// to land here is the provider's own primary protocol — exactly the
// pre-P4 situation.
func classifyDispatchRoute(protocol string, flags *settings.P4FeatureFlags) dispatchRoute {
	ollamaNative := flags != nil && flags.OllamaNativeEnabled
	switch protocol {
	case providercatalog.ProtocolAnthropicMessages:
		return routeAnthropic
	case providercatalog.ProtocolOllamaNative:
		if ollamaNative {
			return routeOllamaNative
		}
		return routeOpenAI
	case providercatalog.ProtocolGeminiGenerate:
		// 2026-10-27（Gemini 转换面补全轮）: the Gemini native executor
		// now exists (executor_gemini.go). Until it did, every
		// gemini-generate candidate was skipped with
		// KindUnsupportedFeature ⇒ a provider configured with the Gemini
		// native protocol could never be used, even though the catalog
		// advertises it and the protocol normalizer maps "gemini" onto it.
		return routeGeminiNative
	default:
		return routeOpenAI
	}
}

// meterExtraUpstreamCall charges the admitting credential governor for an
// extra upstream call issued inside the protocol retry loop (reqprobe
// param-strip / mode-fallback retries, context-length recovery, R51-F15).
// Nil-safe: legacy (non-dispatch) executions carry no meter.
func meterExtraUpstreamCall(params *ExecParams) {
	if params != nil && params.ExtraUpstreamCall != nil {
		params.ExtraUpstreamCall()
	}
}

// candidateToRef maps a routing candidate into dispatch's decoupled view.
func candidateToRef(c provider.Candidate) dispatch.CredentialRef {
	r := dispatch.CredentialRef{
		CredentialID:    c.CredentialID,
		ProviderID:      c.ProviderID,
		Vendor:          c.CatalogCode,
		RawModel:        c.RawModel,
		BindingModel:    c.BindingRawModel(),
		RoutingTier:     c.Tier,
		BillingMode:     c.BillingMode,
		RoutingWeight:   c.Weight,
		DynamicPriority: c.DynamicPriority,
		HalfOpen:        c.HalfOpen, // (2026-12-20 G4) 传递半开标记到调度层
	}
	mode := c.ConcurrencyMode
	if mode == "" {
		mode = "concurrency"
	}
	r.ConcurrencyMode = mode
	if c.ConcurrencyLimit != nil {
		r.ConcurrencyLimit = *c.ConcurrencyLimit
	}
	if c.RPMLimit != nil {
		r.RPMLimit = *c.RPMLimit
	}
	if c.TPMLimit != nil {
		r.TPMLimit = *c.TPMLimit
	}
	if c.MaxQueueDepth != nil {
		r.MaxQueueDepth = *c.MaxQueueDepth
	}
	if c.MaxQueueWaitMS != nil {
		r.MaxQueueWaitMS = *c.MaxQueueWaitMS
	}
	// ★ 2026-12-22（限速准入闸轮 · P-3）：★ 透传指纹槽上限 ★ —— ★ 但它
	//   **默认不参与**并发上限计算（★ 指纹槽是身份池、★ 不是并发闸 ★），
	//   只有 Config.RateLimitIdentityCapEnabled 打开时才生效（★ owner 拍板 ★）。
	if c.FpSlotLimit != nil {
		r.FpSlotLimit = *c.FpSlotLimit
	}
	return r
}

// dispatchExecutionContext keeps the dispatch wait lifecycle aligned with the
// upstream request. Ordinary streams inherit client cancellation. Only an
// explicit session owner detaches so pending/durable capture can finish after
// disconnect. SurvivalAttempt only identifies retry ownership; ordinary
// survival requests must still release dispatch and upstream resources when
// the client leaves. Non-streaming requests always keep the client context.
func dispatchExecutionContext(params *ExecParams) (context.Context, context.CancelFunc) {
	if params == nil || params.R == nil {
		return context.WithCancel(context.Background())
	}
	if params.IsStream && params.StreamSurvivesClientCancel {
		parent := context.WithoutCancel(params.R.Context())
		if !params.SurvivalDeadline.IsZero() {
			return context.WithDeadline(parent, params.SurvivalDeadline)
		}
		return context.WithTimeout(parent, detachedStreamMaxLifetime)
	}
	return context.WithCancel(params.R.Context())
}

func copyDispatchAttemptMetadata(ee *ExecuteError, qr *dispatch.QueuedRequest) {
	if ee == nil || qr == nil {
		return
	}
	dctx, _ := qr.Payload.(*dispatchCtx)
	if dctx != nil && dctx.params != nil && dctx.params.UpstreamAttempts != nil {
		ee.Tried = dctx.params.UpstreamAttempts.Used()
	}
}

// executeViaDispatch is the V2 entry point called from Execute. It packages
// the per-request context into a QueuedRequest and blocks on Pipeline.Submit.
func (e *Executor) executeViaDispatch(
	params *ExecParams,
	candidates []provider.Candidate,
	holder string,
	fpSlotDegraded bool,
	stickyCredID *int,
	fpTail []provider.Candidate,
	fpTailPreemptable int,
) (*ExecuteResult, error) {
	if e.dispatchPipeline == nil {
		return nil, errDispatchPipelineNotWired
	}
	requestedModel := params.Model
	if requestedModel == "" {
		requestedModel = params.ClientModel
	}
	fpTailTier := make(map[int]string, len(fpTail))
	for i, cand := range fpTail {
		tier := "slotless"
		if i < fpTailPreemptable {
			tier = "preemptable"
		}
		fpTailTier[cand.CredentialID] = tier
	}
	dctx := &dispatchCtx{
		params:         params,
		candidates:     candidates,
		byModel:        mapCandidatesByModel(candidates),
		initialModel:   requestedModel,
		holder:         holder,
		fpSlotDegraded: fpSlotDegraded,
		fpTail:         fpTail,
		fpTailByModel:  mapCandidatesByModel(fpTail),
		fpTailTier:     fpTailTier,
		// Dispatch mover owns same-node retry. Protocol-local loops must perform
		// exactly one HTTP call or retry ownership multiplies (mover × protocol).
		retryPerCred: 0,
		tTotal:       time.Now(),
		stickyCredID: stickyCredID,
	}
	dispatchCtx, cancelDispatch := dispatchExecutionContext(params)
	defer cancelDispatch()
	qr := dispatch.NewQueuedRequest(params.RequestID, params.TenantID, requestedModel, dispatchCtx, dctx)
	qr.GatewayInstanceID = params.JourneyGatewayInstanceID
	qr.JourneySharedSeq = params.JourneySeq
	qr.JourneyTerminal = params.JourneyTerminal
	// V3.1 waterfall: thread SessionID so WaterfallRequest can carry it for the
	// admin /sessions/{id}/timeline endpoint. Empty for one-shot traffic.
	qr.SessionID = params.SessionID
	qr.EstimatedTokens = estimatePromptTokens(params)
	qr.AllowModelChange = params.DispatchAllowModelChange
	qr.AllowProviderChange = params.DispatchAllowProviderChange
	// ★ 2026-12-22（审计轮 · F1）：**不再**在这里硬编码每节点重试次数。
	// 原来写死 `dispatch.MaxNodeFailures-1` ⇒ 请求级覆盖永远 ≥0 ⇒
	// planner 的 retryBudgetOf 永远走请求值 ⇒ 管线配置里的热配置
	// llmgw_dispatch_retry_per_credential（README 有文档）在生产**从未生效**
	// （死配置）。现在留 -1（= 用管线配置）：默认值仍是 MaxNodeFailures-1，
	// 但运维改热配置即刻生效（cmd/gateway/main_dispatch.go 的 Reload 同步）。
	qr.RetryPerCredential = -1
	qr.ModelAlternatives = append([]string(nil), params.DispatchModelAlternatives...)
	// v6 G-Ⅱ: 定时请求 due time flows into the pipeline's due heap.
	qr.DueAt = params.DispatchDueAt
	// v6 G-Ⅲ: bridge structured dispatch notices to the handler's thinking
	// writer (params.OnNodeJump → preStream `: thinking:` SSE comment). The
	// callback must stay non-blocking — handler.go writes through the
	// serialized stream writer and detaches on failure.
	qr.OnDispatchNotice = bridgeDispatchNotice(params)

	result, err := e.dispatchPipeline.Submit(dispatchCtx, qr)
	trace := dctx.decisionTrace()
	if err != nil {
		// Wrap dispatch outcomes into *ExecuteError so the handler's
		// Exhausted branch (handler.go:3878) emits 503 + Retry-After (not
		// 502) and goal-retry (isRetriableError) recognises the kind. A raw
		// dispatch error would fall through to the generic 502 path.
		// Still attach T0–T9 so failure _request_logs rows keep queue latency.
		ee := dispatchErrToExecuteError(err)
		// 2026-12-22（节点重试/循环轮）：dispatch 已完成「每节点 2 次、5s 间隔、
		// 走完一轮候选」的重试阶梯；外层 handler 的重试循环不得再开第二轮。
		ee.DispatchRetryHandled = true
		if ee.AnswerlessTerminal {
			// The capture is still the one this request streamed through:
			// read the finish reason / token counts before anything resets it.
			ee.Answerless = buildAnswerlessTerminalDetail(params)
		}
		// W1-A（2026-11-18）：熔断耗尽时把「客户端该等多久」算出来带上。
		// 数据源是熔断器自己的冷却截止（唯一权威），不是写死的常数 ——
		// 熔断退避是指数的，写死必然与实际不符。
		if ee.LastKind == errorsx.KindCircuitOpen {
			// ★ 2026-12-02：一次读完熔断器侧的两份事实（等多久 + 什么错触发），
			// 且必须来自**同一把** breaker（见 circuitOpenBreakerInfoOf）。
			info := circuitOpenBreakerInfoOf(e.Circuit, candidates)
			ee.RetryAfterSeconds = info.RetryAfterSeconds
			ee.CircuitOpenCause = info.CauseKind
		}
		if trace != nil {
			trace.FailureReason = string(ee.LastKind)
			ee.Trace = trace
		}
		copyDispatchAttemptMetadata(ee, qr)
		copyQueueTimestampsToError(ee, qr)
		return nil, ee
	}
	if res, ok := result.(*ExecuteResult); ok && res != nil {
		if trace != nil {
			chosen := traceCandidateForRef(candidateToRef(res.Candidate))
			trace.Chosen = &chosen
			res.Trace = trace
		}
		if params.UpstreamAttempts != nil {
			calls := params.UpstreamAttempts.Used()
			res.UpstreamCalls = &calls
		}
		copyQueueTimestamps(res, qr)
		return res, nil
	}
	slog.Warn("dispatch: unexpected result type", "request_id", params.RequestID)
	ee := &ExecuteError{LastErr: errDispatchBadResult, Exhausted: true, LastKind: errorsx.KindTransient, Trace: trace}
	copyQueueTimestampsToError(ee, qr)
	return nil, ee
}

// bridgeDispatchNotice builds the QueuedRequest.OnDispatchNotice transport
// bridge for one request's ExecParams (v6 G-Ⅲ). Notice transport by request
// shape:
//
//   - non-streaming responses have no `: thinking:` SSE channel. Since
//     2026-09-07 they surface notices through the FailoverNoticeHeader
//     response header instead: when params.FailoverNotices is wired, the
//     notice is collected and the header digest is (re)written in place —
//     headers are still mutable because notices are pre-first-byte by
//     construction (ADR-Disp-003) and a non-streaming response commits
//     only with its final body. A non-streaming request WITHOUT a wired
//     collector keeps the legacy behaviour: dropped + counted in
//     metrics.DispatchNoticeDroppedTotal (reason=non_streaming), which is
//     now a real anomaly signal worth alerting on;
//   - a streaming request whose preStream keepalive was never initialized
//     (feature disabled / startPreStreamKeepalive failed) silently swallows
//     the notice inside the handler's `if preStream != nil` guard.
//     params.PreStreamPrepared mirrors exactly that condition — all three
//     protocol entries (handler.go / messages.go / responses.go) set it
//     together with the preStream writer.
//
// The prestream_uninit drop is counted in metrics.DispatchNoticeDroppedTotal.
// The recording is side-effect free: the bridge runs the exact same calls as
// the previous inline closure, so streaming transport behaviour is bit-for-bit
// unchanged.
func bridgeDispatchNotice(params *ExecParams) func(dispatch.DispatchNotice) {
	return func(notice dispatch.DispatchNotice) {
		// Audit 2026-09-08 #3: request_flow coverage for dispatch V2 candidate
		// switches. The notice already carries the from→to endpoints and the
		// failover cause — record the line BEFORE the transport branches so it
		// fires even when the client-facing channel drops the notice
		// (non-streaming without a collector, prestream_uninit). Same
		// zero-blocking semantics as every other requestflow.Log call site.
		// DispatchNotice carries no provider_id, so the field stays 0 here
		// (credential_id + from/to_credential_id identify the transition).
		if notice.Kind == dispatch.NoticeKindNodeSwitch || notice.Kind == dispatch.NoticeKindModelSwitch {
			var requestID string
			if params != nil {
				requestID = params.RequestID
			}
			requestflow.Log(requestflow.Event{
				Stage:            "dispatch",
				RequestID:        requestID,
				Model:            notice.ToModel,
				CredentialID:     notice.ToCredentialID,
				Kind:             string(notice.Kind),
				Action:           "switch_node",
				Reason:           notice.ErrorKind,
				Retryable:        true,
				Attempt:          notice.Attempt,
				FromCredentialID: notice.FromCredentialID,
				ToCredentialID:   notice.ToCredentialID,
			})
		}
		if params != nil && !params.IsStream && params.FailoverNotices != nil {
			params.FailoverNotices.Add(notice)
			if params.W != nil {
				if v := params.FailoverNotices.HeaderValue(); v != "" {
					params.W.Header().Set(FailoverNoticeHeader, v)
				}
			}
			if params.OnNodeJump != nil {
				params.OnNodeJump(notice.Message)
			}
			return
		}
		if params == nil || params.OnNodeJump == nil {
			metrics.RecordDispatchNoticeDropped(string(notice.Kind), dispatchNoticeDropReason(params))
			return
		}
		if !params.PreStreamPrepared {
			// Still invoke the callback — the handler closure itself decides
			// (and drops) when preStream is nil; we only observe the fact so
			// the drop rate is measurable.
			metrics.RecordDispatchNoticeDropped(string(notice.Kind), dispatchNoticeDropReason(params))
		}
		params.OnNodeJump(notice.Message)
	}
}

// dispatchNoticeDropReason maps a dropped notice onto the closed reason enum:
// a non-streaming request without a wired FailoverNotices collector can never
// surface notices (no SSE channel, no header digest), while any other drop
// means a streaming request's preStream channel was not initialized.
func dispatchNoticeDropReason(params *ExecParams) string {
	if params == nil || !params.IsStream {
		return metrics.DispatchNoticeDropReasonNonStreaming
	}
	return metrics.DispatchNoticeDropReasonPreStreamUninit
}

// dispatchErrToExecuteError maps a dispatch.Pipeline error to *ExecuteError
// with an errorsx kind that drives the handler's HTTP status + goal-retry.
func dispatchErrToExecuteError(err error) *ExecuteError {
	switch {
	case IsContextBudgetError(err):
		return &ExecuteError{LastErr: err, Exhausted: true, LastKind: errorsx.KindContextLength}
	case errors.Is(err, errorsx.ErrOutputPolicyBlocked):
		return &ExecuteError{LastErr: err, Exhausted: false, LastKind: errorsx.KindContentFilter}
	case errors.Is(err, dispatch.ErrAnswerlessTerminal):
		// 2026-12-20（211 日志取证轮）：上游有终态无答案（思考吃满输出预算 /
		// 只输出思考后 stop）⇒ dispatch 已按策略在首次出现时终态。真实 kind 是
		// empty_response —— 修前落 default 分支被**塌成 KindTransient** ⇒ handler
		// 回 503 model_not_found「No available provider」＋retryable=true，且
		// isRetriableError(transient)=true 让外层重试循环把同一个必然复现的
		// 请求再打一遍。KindEmptyResponse 两头都关掉：handler 渲染请求形态错误
		// 并给出处理办法，isRetriableError 对它返回 false。
		return &ExecuteError{LastErr: err, Exhausted: true, LastKind: errorsx.KindEmptyResponse, AnswerlessTerminal: true}
	case errors.Is(err, context.Canceled):
		return &ExecuteError{LastErr: err, Exhausted: false, LastKind: errorsx.KindCanceled}
	case errors.Is(err, dispatch.ErrNoRoute), errors.Is(err, dispatch.ErrOverflow):
		// All routes/queues exhausted → 503 + Retry-After; retryable.
		return &ExecuteError{LastErr: err, Exhausted: true, LastKind: errorsx.KindConcurrent}
	case errors.Is(err, context.DeadlineExceeded):
		return &ExecuteError{LastErr: err, Exhausted: true, LastKind: errorsx.KindTimeout}
	case errors.Is(err, dispatch.ErrScheduleTooFar):
		// 定时请求的 due time 超出允许窗口：客户端参数问题，不可重试。
		return &ExecuteError{LastErr: err, Exhausted: true, LastKind: errorsx.KindClientBug}
	case dispatchExhaustedByCircuitOpen(err):
		// ★ 2026-11-18 W1-A：熔断把候选打空 ⇒ 真实 kind 是 circuit_open。
		// 修前落到下面的 default 分支被**塌成 KindTransient** ⇒ 客户端拿到
		// 503 + error.code=model_not_found + error.kind=transient，运维在
		// _request_logs 里也只能按 transient 过滤 ⇒ 「我们主动熔断了」与
		// 「上游挂了」分不开，而两者的处置是相反的（退避重试 vs 换节点/上报）。
		//
		// ★ 判定看的是尝试摘要（每一条尝试都是 circuit_open 才算），
		// 详见 executor_circuit_open.go 的口径说明。
		//
		// ★ 2026-12-02（211 claude-sonnet-5-5 事故轮）：把「被熔断拒掉的候选」
		//   的**真实条数**与明细带上（Attempts 此前恒空）。
		//   根因：客户端文案用的 Tried 是**上游出站次数**，而熔断预检拒
		//   **不出站** ⇒ 恒 0 ⇒ 客户端长期看到 "All 0 candidate(s)"，
		//   与真实被拒的候选数（211 实测 3 条）矛盾。
		ee := &ExecuteError{LastErr: err, Exhausted: true, LastKind: errorsx.KindCircuitOpen}
		if ex, ok := dispatch.AsExhaustedError(err); ok {
			for _, a := range ex.Attempts {
				if a.Reason != string(errorsx.KindCircuitOpen) {
					continue
				}
				ee.CircuitOpenCandidates++
				ee.Attempts = append(ee.Attempts, AttemptRecord{
					ProviderID:   int(a.ProviderID),
					CredentialID: int(a.CredentialID),
					RawModel:     a.Model,
					Kind:         errorsx.KindCircuitOpen,
					Reason:       a.Reason,
				})
			}
		}
		return ee
	default:
		// 2026-09-07 (mock system test §5.3): the exhaustion cause chain
		// (ExhaustedError.Unwrap) preserves the last concrete upstream error.
		// When that is a rate limit, surface KindRateLimit instead of the
		// blanket KindTransient so the handler's exhausted branch can return
		// HTTP 429 + Retry-After to the client instead of 503 model_not_found
		// (which stripped the Retry-After contract). Other upstream kinds
		// deliberately keep the legacy transient mapping — their handler-side
		// classification is unchanged.
		if upstreamRateLimitKind(err) {
			return &ExecuteError{LastErr: err, Exhausted: true, LastKind: errorsx.KindRateLimit}
		}
		// 2026-11-11（claude-fable-5-2 事故轮 · 第二层）：请求**形态**错误
		// （上游 4xx，如 "requires adaptive thinking"）此前在此塌成
		// KindTransient ⇒ EffectiveRetryable(transient)=true ⇒ 同一个坏请求
		// 被**盲重试**（211 日志实证：all 2 candidates failed —— 两个凭据各
		// 被试一次，纯浪费且放大上游压力），且 request_logs 的 error_kind
		// 记成 transient / 兜底 model_not_found，运维读到的是误导性分类。
		//
		// ★ 为什么在这里取：ExhaustedError.Cause 是最后一个具体上游失败
		// （*upstream.Error，带真实 Kind），而本函数此前只认 rate_limit，
		// 其余一律 transient ⇒ **真实 kind 在这里被丢弃**。
		//
		// ★ 只放行「请求侧」族，不放行全部：请求侧错误重试无意义（换候选
		// 也一样会被拒），而 transient / network 等仍然走原路径（保留既有
		// 重试与恢复语义，零回归面）。
		if kind := upstreamRequestSideKind(err); kind != "" {
			return &ExecuteError{LastErr: err, Exhausted: true, LastKind: kind}
		}
		if ce, ok := err.(*dispatchErr); ok && ce != nil {
			// Forward-path sentinels (circuit open / fp saturated / keys
			// exhausted / no candidate): treat as transient exhaustion.
			return &ExecuteError{LastErr: err, Exhausted: true, LastKind: errorsx.KindTransient}
		}
		return &ExecuteError{LastErr: err, Exhausted: true, LastKind: errorsx.KindTransient}
	}
}

// upstreamRequestSideKind returns the upstream error kind when that kind is
// **request-side**（证据指向「这次请求」本身，而不是节点/容量）。
//
// 2026-11-11（claude-fable-5-2 事故轮 · 第二层）：请求形态错误（上游 4xx）
// 此前在 dispatchErrToExecuteError 的 default 分支塌成 KindTransient ⇒
// ① EffectiveRetryable(transient)=true ⇒ 同一个坏请求被盲重试；
// ② request_logs 的 error_kind 记成 transient（甚至兜底 model_not_found）⇒
// 运维读到的是误导性分类。
//
// ★ 范围纪律：只放行 errorsx.IsRequestSideError 族（request_rejected /
// context_length / content_filter / tool_call_id_mismatch / unsupported_feature
// 等）—— 这些换候选也是同样被拒，重试纯属浪费。transient / network /
// rate_limit 等**不在**本族，保持既有路径不变（零回归面）。
//
// ★ 2026-11-13（r1051 审计轮）：凭据级致命错误（auth / quota_permanent /
// quota_periodic / quota_balance）此前注释说「不在本族」⇒ 被塌成 transient
// ⇒ DB 落 error_kind='transient'（211 活体复现）。但这些错误**换候选也无意义**
// （同凭据在所有候选上都失效），且 handler 的 credential 分支依赖精确 kind
// 分类 → 必须在此放行，保证 LastKind 传递不失真。credential writer 的状态
// 写入路径独立（executor 内已完成），本函数只负责 ExecuteError.LastKind 字段
// 赋值 → 放行不改变凭据状态写入语义。
//
// ★ 2026-12-03：模型不可用错误（model_not_found / model_deprecated）单独放行。
// 虽不属 IsRequestSideError，但 handler 的 isExhaustedByKind 依赖精确 kind
// 识别以触发 auto 模型的候选切换逻辑。若被塌成 transient，auto 路由会在首次
// model_not_found 后中断，而非继续尝试其他可用模型。
func upstreamRequestSideKind(err error) errorsx.ErrorKind {
	var ue *upstreampkg.Error
	if !errors.As(err, &ue) || ue == nil || ue.Kind == "" {
		return ""
	}
	// 2026-11-13: 凭据级致命错误单独放行（虽不属 IsRequestSideError，但
	// 换候选无意义 + handler 依赖精确分类）。
	if errorsx.IsCredentialFatal(ue.Kind) {
		return ue.Kind
	}
	// 2026-12-03: 模型不可用错误单独放行（handler 依赖精确分类触发 auto 切换）。
	if ue.Kind == errorsx.KindModelNotFound || ue.Kind == errorsx.KindModelDeprecated {
		return ue.Kind
	}
	if !errorsx.IsRequestSideError(ue.Kind) {
		return ""
	}
	return ue.Kind
}

// upstreamRateLimitKind reports whether the dispatch error chain terminates
// in an upstream rate-limit error (HTTP 429 classified by the upstream
// client), unwrapping through ExhaustedError.Cause and fmt.Errorf wrappers.
func upstreamRateLimitKind(err error) bool {
	var ue *upstreampkg.Error
	return errors.As(err, &ue) && ue != nil && ue.Kind == errorsx.KindRateLimit
}

func (e *Executor) dispatchCandidatesForModel(ctx context.Context, d *dispatchCtx, model string) []provider.Candidate {
	if d == nil {
		return nil
	}
	if d.params != nil && d.params.R != nil && inferencepath.Local(d.params.R.Context()) {
		if model != "" && model != d.initialModel {
			return nil
		}
		return provider.RestrictInference(d.params.R.Context(), d.candidates)
	}
	if model == "" || model == d.initialModel {
		return d.candidates
	}
	if cands := d.candidatesForModel(model); len(cands) > 0 {
		return cands
	}
	if e.Provider == nil || d.params == nil {
		return nil
	}
	var (
		cands  []provider.Candidate
		policy *provider.Policy
		err    error
	)
	// ★ F11：换替代模型时的候选解析**必须过请求模态门**。此前这里在
	// DispatchRequestModality 为空时走无模态过滤的 GetCandidates（$3=''
	// ⇒ 全放行）⇒ 登记为其它模态的绑定（典型：embedding）会被选成替代
	// 模型 ⇒ 上游 400 ⇒ 该绑定翻红 ⇒ 与 2026-11-02 事故同族。
	//
	// ★ 模态为空的唯一合法含义是「本次请求没有模态概念」（模态接受判据的
	// 全放行臂）；有模态时 provider 过滤不了 ⇒ 宁可不换模型，也不换成一个
	// 模态不对的模型。
	cands, policy, err = e.resolveCandidatesByModality(ctx, model,
		d.params.ClientID.Fingerprint.ClientProfile, d.params.TenantID, d.params.RequestModality)
	if err != nil || len(cands) == 0 {
		slog.Warn("dispatch: alternate model candidate resolve failed",
			"request_id", d.params.RequestID, "model", model, "error", err)
		return nil
	}
	cands, _ = filterCandidatesByStreamMode(cands, d.params.IsStream)
	if len(cands) == 0 {
		slog.Info("dispatch: alternate model has no candidates for requested stream mode",
			"request_id", d.params.RequestID, "model", model, "is_stream", d.params.IsStream)
		return nil
	}
	if policy != nil {
		d.params.Policy = policy
	}
	if d.byModel == nil {
		d.byModel = map[string][]provider.Candidate{}
	}
	d.byModel[model] = cands
	return cands
}

func (d *dispatchCtx) candidatesForModel(model string) []provider.Candidate {
	if d == nil {
		return nil
	}
	if model == "" {
		return d.candidates
	}
	return d.byModel[model]
}

func mapCandidatesByModel(candidates []provider.Candidate) map[string][]provider.Candidate {
	if len(candidates) == 0 {
		return nil
	}
	out := make(map[string][]provider.Candidate)
	for _, c := range candidates {
		if c.StandardizedName != "" {
			out[c.StandardizedName] = append(out[c.StandardizedName], c)
		}
	}
	return out
}

// forwardCommittedBytes reports whether any client-visible byte already left
// the gateway for this attempt.
//
// ★ 判据与 forwardForDispatch 内部的一致（ClientSemanticBytesVisible 优先，
// 流式再退到 Capture 的 chunk 计数）—— 同一个「首字节边界」定义，不能两处
// 各写一套。
//
// ★ 用途：格式类守卫（上游输出畸形）允许换兄弟节点重试，但**只限客户端
// 还没收到任何字节**的情况；已经提交过内容的响应重放会把同一段内容发两遍。
func forwardCommittedBytes(params *ExecParams) bool {
	if params == nil {
		return false
	}
	if params.ClientSemanticBytesVisible != nil && params.ClientSemanticBytesVisible.Load() {
		return true
	}
	if params.IsStream && params.Capture != nil {
		// 2026-12-07（211 生产取证轮）：同 mayRetryInterruptedStream 的三态
		// 口径 —— 只有「助手答案已出客户端」才禁止换兄弟节点重试；
		// 只有 reasoning（思考）出客户端时，重试不会重复任何客户端会误认
		// 为「回答」的内容 ⇒ 允许重试。
		if params.Capture.AnswerVisibility() == audit.ClientAnswerVisible {
			return true
		}
	}
	return false
}

func localDestinationChanged() dispatch.ForwardOutcome {
	return dispatch.ForwardOutcome{
		Err:        fmt.Errorf("local inference destination changed"),
		ErrorKind:  string(errorsx.KindRequestRejected),
		HTTPStatus: http.StatusServiceUnavailable,
	}
}

// forwardForDispatch performs ONE upstream forward attempt for a candidate and
// returns the dispatch outcome. Mirrors the per-candidate core of the legacy
// loop (fp slot → circuit → Limiter.AcquireAllNoCredLayer → key rotator →
// executeOpenAI/executeAnthropic → success/error side effects) but returns
// control to the dispatch mover on pre-firstbyte failure.
func (e *Executor) forwardForDispatch(dctx *dispatchCtx, cand provider.Candidate, attemptID string, firstSemanticByte func(), extraUpstreamCall func(), dispatchContexts ...context.Context) (out dispatch.ForwardOutcome) {
	// 2026-12-28（12h 审计 P2-1）：在真正发起本次上游调用之前，把请求级流
	// 捕获器对齐到本次尝试的起点。dispatch 管线对同一请求的多次尝试串行执行
	// 且共享同一个 *audit.StreamCapture，若不在此处隔离，第 2 次尝试的审计行
	// 会并入第 1 次（失败）尝试的 chunk 计数 / 响应正文 / interrupted 标志
	// —— 失败凭据吐出的半截正文会出现在成功行的 stream_text_content 里。
	//
	// 2026-08-17 的 AUDIT_24H B2b 重构退役了老执行路径（executor.go 内联候选
	// 循环），该循环里「凭据故障转移之间重置捕获器」的一行随循环一起被删，
	// 且 dispatch 管线内无接管者（domains/dispatch 全域零 audit.Capture 引用）。
	// 语义与老路径一致：第 1 次尝试不重置（捕获器本就是请求新建的），第 2 次
	// 尝试起重置。Reset() 自身保留 finalFinish / supplierTimeoutReason
	// （请求级诊断证据，见 domains/hooks/audit/audit.go 的 KEEP 注释）。
	dctx.resetCaptureForAttempt()
	paramsCopy := *dctx.params
	if len(dispatchContexts) > 0 && dispatchContexts[0] != nil {
		paramsCopy.R = paramsCopy.R.WithContext(inferencepath.Inherit(dispatchContexts[0], paramsCopy.R.Context()))
	}
	if !paramsCopy.allowsInferenceAttempt(cand) {
		return localDestinationChanged()
	}
	paramsCopy.DispatchAttempt = true
	paramsCopy.DispatchAttemptID = attemptID
	paramsCopy.ExtraUpstreamCall = extraUpstreamCall
	visibility := &atomic.Bool{}
	paramsCopy.ClientSemanticBytesVisible = visibility
	paramsCopy.FirstSemanticByteCallback = func() {
		visibility.Store(true)
		if firstSemanticByte != nil {
			firstSemanticByte()
		}
		if paramsCopy.IsStream && paramsCopy.OnRoutedModel != nil {
			paramsCopy.OnRoutedModel(routedmodel.Canonical(cand.StandardizedName))
		}
	}
	params := &paramsCopy
	startedAt := time.Now()
	probeConsumed := false
	healthEvidence := false
	failureLogged := false
	defer func() {
		if recovered := recover(); recovered != nil {
			out = dispatch.ForwardOutcome{Err: fmt.Errorf("dispatch forward panic: %v", recovered)}
			if params.localInference() {
				// Recover the retry category before removing upstream text from
				// both the error shared with later attempts and the diagnostic.
				out.ErrorKind = string(classifyExecError(out.Err))
				recovered = "[omitted]"
				out.Err = errors.New("dispatch forward panic: [omitted]")
			}
			// ★ 栈随错误一起带走：executor 这层 recover 不记栈 ⇒ 现场只剩
			// 一句「invalid memory address or nil pointer dereference」。
			// 2026-11-17：曾被 squash 提交无声删掉，24h 审计还原。
			slog.Error("dispatch forward panic recovered",
				"panic", recovered,
				"stack", string(debug.Stack()))
		}
		if IsContextBudgetError(out.Err) {
			// No provider call occurred: capacity mismatch must not become a
			// health sample, circuit failure, credential cooldown or error log.
			out.ErrorKind = string(errorsx.KindRequestRejected)
			out.HTTPStatus = http.StatusUnprocessableEntity
			if probeConsumed && e.Circuit != nil {
				e.Circuit.ReleaseProbe(cand.ProviderID, cand.CredentialID, circuitScopeModel(cand))
			}
			return
		}
		if errors.Is(out.Err, errorsx.ErrOutputPolicyBlocked) {
			// A local policy rejection is not evidence against this node. Skip
			// candidate failure logs, health trackers and the outcome reducer.
			out.ErrorKind = string(errorsx.KindContentFilter)
			out.HTTPStatus = http.StatusForbidden
			if probeConsumed && e.Circuit != nil {
				e.Circuit.ReleaseProbe(cand.ProviderID, cand.CredentialID, circuitScopeModel(cand))
			}
			// ★ 2026-11-17（可重试性审计轮）：格式类守卫拦下的是**上游输出
			// 的格式错**（工具参数不是合法 JSON / 脱敏结果不是合法 JSON /
			// 帧无法重新编码），不是内容敏感 ⇒ 它既不是策略终态，也不是节点
			// 故障证据 ⇒ 换一个兄弟节点再问一次是有意义的恢复动作。
			//
			// 归责：errorsx.KindRequestRejected ⇒ ActionSwitchNode（跨候选
			// 故障转移）+ PenaltyNone（不冷却凭据、不计熔断、不扇出探针），
			// 与「上游拒收但无法归因的 4xx」同族处置。
			//
			// ★ 硬边界：**客户端尚未收到任何字节**才可重试。已经提交过内容
			// 的流式响应重放会把同一段内容发两遍 ⇒ 那种情况必须保持终态。
			if errorsx.IsFormatGuardBlock(out.Err) && !forwardCommittedBytes(params) {
				out.ErrorKind = string(errorsx.KindRequestRejected)
			}
			return
		}
		if out.Err != nil {
			// 2026-12-22（错误审计）：把上游 Retry-After / X-RateLimit-Reset
			// 解析出的提示传给 dispatch。此前 ForwardOutcome.RetryAfter 在
			// 整个生产路径从未被赋值（管道已通、水源未接）⇒ 429 重试只能落
			// 固定的 5s 档。现在调度层在 [5s,120s] 内优先尊重上游提示。
			out.RetryAfter = retryAfterFromExecError(out.Err)
			kind := classifyExecError(out.Err)
			// ★ 2026-11-29（节点无感切换轮）：预检分支已经带出的精确 kind 必须活过
			//   这个 defer。修前这里无条件按错误消息重新分类 ⇒ 熔断哨兵
			//   "dispatch: circuit open" 被归成 transient ⇒ 规划层看到的是「节点
			//   瞬时故障」⇒ 先在熔断打开的节点上再排同节点重试（5s、10s 档），预算
			//   用完才切兄弟。211 受控实测：一次预检拒绝之后同一请求又等了 9.2 秒、
			//   在同一节点上再被拒一次才切走；candidate_failure_logs 里每条
			//   circuit_open 后 14ms 都跟着一条误标 transient 的重复行。
			//   只认预检分支显式给出的 kind；普通上游错误路径本就由同一分类器
			//   得出 kind，保留与否结果相同。
			if out.ErrorKind != "" {
				kind = errorsx.ErrorKind(out.ErrorKind)
			}
			out.ErrorKind = string(kind)
			out.HTTPStatus = dispatchHTTPStatus(out.Err)
			if e.FailureLogger != nil && !failureLogged {
				extra := buildEnhancedErrorContext(params, kind, out.Err, len(dctx.candidates), params.AttemptNo)
				if extra == nil {
					extra = map[string]any{}
				}
				extra["failure_stage"], extra["preflight_reason"] = dispatchFailureStage(out.Err)
				extra["supplier"] = cand.CatalogCode
				dctx.annotateFpTail(extra, cand.CredentialID)
				e.FailureLogger.ForInference(params.R.Context()).LogFailureWithKind(
					params.R.Header.Get("X-Request-Id"), tenantFromCtx(params.R), params.SessionID,
					cand.CredentialID, cand.ProviderID, cand.RawModel, params.AttemptNo,
					out.Err, kind, nil, nil, extra,
				)
				failureLogged = true
			}
			// 2026-09-08 audit (re-wiring): the legacy sync candidate loop that
			// called HealthTracker.OnError was retired in f7eb0eb1b and nothing
			// re-attached the failure side — the 80% hard-degrade, kind-gradient
			// thresholds, probe gating and concurrency auto-tune all went dark,
			// and the admin sliding window only ever accumulated successes
			// (monitor showed a permanent 100%). The dispatch defer is the one
			// funnel every candidate failure passes through.
			// 2026-09-09 audit round 3: pre-upstream admission rejections
			// (circuit open / key rotation exhausted / concurrency admission —
			// exactly the sentinels dispatchFailureStage maps to a stage) never
			// reached the provider, and the checker's skip list does NOT cover
			// circuit_open/rate_limit — under load they accumulated into the 1h
			// window and hard-degraded healthy credentials (self-reinforcing
			// circuit). Only upstream-evidenced failures feed the tracker.
			if _, preflightReason := dispatchFailureStage(out.Err); preflightReason == "" &&
				e.HealthTracker != nil && cand.CredentialID > 0 {
				e.HealthTracker.OnError(params.R.Context(), cand.CredentialID, cand.StandardizedName, kind,
					params.R.Header.Get("X-Request-Id"))
			}
		} else if result, ok := out.Result.(*ExecuteResult); ok && result != nil && result.Response != nil {
			out.HTTPStatus = result.Response.StatusCode
		}
		sideEffectCtx, cancel := runctx.DetachedTimeout(params.R.Context(), 5*time.Second)
		defer cancel()
		decision, applied := e.reduceDispatchForwardOutcome(sideEffectCtx, params, cand, attemptID, out, startedAt, healthEvidence)
		if probeConsumed && e.Circuit != nil && !dispatchOutcomeConsumesProbe(decision, applied) {
			e.Circuit.ReleaseProbe(cand.ProviderID, cand.CredentialID, circuitScopeModel(cand))
		}
	}()

	if err := e.checkCandidateContextSpec(params, cand); err != nil {
		return dispatch.ForwardOutcome{Err: err, ErrorKind: string(errorsx.KindRequestRejected), HTTPStatus: http.StatusUnprocessableEntity}
	}

	// ── FP slot (best-effort). A slot can become saturated after the
	// prefilter but before this queued request reaches Forward. Degrade at the
	// actual Acquire point as well; fingerprint isolation must not turn a
	// healthy provider into a request failure under concurrent dispatch. ──
	var fpLease *credentialfpslot.Lease
	if e.FpSlots != nil && e.FpSlots.Enabled() && !params.InternalRequest {
		// Internal traffic never holds an identity slot (ExecParams.InternalRequest).
		lease, ok := e.FpSlots.Acquire(params.R.Context(), cand.CredentialID, cand.FpSlotLimit, dctx.holder, fpSlotTenantID(params))
		if !ok {
			dctx.fpSlotDegraded = true
			fpSlotDegradedTotal.WithLabelValues(params.ClientModel, "acquire_saturated").Inc()
			slog.Warn("dispatch fp slot saturated, running without slot",
				"request_id", params.RequestID,
				"credential_id", cand.CredentialID,
				"provider_id", cand.ProviderID,
			)
			// 2026-08-30 P1: 记录 fpSlot 饱和降级到 candidate_failure_logs_hot
			// 审计发现：fpSlot 饱和未被记录，运维无法看到哪些 credential 频繁触发限流降级
			// 2026-08-31 复审改用 KindFpSlotSaturated（而非 KindRateLimit）：
			// 此路径是降级继续（请求仍会执行并大概率成功），且是网关侧按指纹的
			// 准入信号，与上游 429 的供应商质量问题不同桶，避免污染
			// provider_error_details 的 rate_limit 统计与凭据质量评估。
			logDispatchPreflightRejection(e.FailureLogger, params, cand, dctx, startedAt,
				errDispatchFpSlotSaturated, errorsx.KindFpSlotSaturated,
				map[string]any{
					"degraded_continue": true,
					"rejection_type":    "fp_slot_saturated",
					"candidates_left":   len(dctx.candidates),
				},
			)
		} else {
			fpLease = lease
			// Wave 3 B14: hard cap on how long one dispatch may hold a
			// slot. Previously only the stream timeout bounded the hold;
			// a wedged upstream that dodged every timeout pinned the slot
			// until the Redis TTL self-expired (≤30 min), draining the
			// credential's concurrency budget. The watchdog force-releases
			// at fpSlotLeaseHardCap and counts the breach; Release is
			// idempotent and the Released() check keeps a queued normal
			// release from being miscounted.
			armFpSlotLeaseDeadline(e.FpSlots, lease)
		}
	}

	// ── Circuit breaker (fail-open when the module is disabled) ──
	// W1 缺口① (2026-11-19): 改为 per-model 粒度，单模型故障不连坐
	// ★ P0-a (2026-11-19 审计轮): model 分量改用 circuitScopeModel（offer
	// 身份），与记账/探针释放完全一致；此前这里用 cand.RawModel（出站名），
	// 而记账用 cand.BindingRawModel() ⇒ 两处落在不同的 breaker 上。
	circuitOpen := !settings.IsEnabled("circuit_degradation")
	if !circuitOpen {
		probeConsumed = e.Circuit.AllowPerModel(cand.ProviderID, cand.CredentialID, circuitScopeModel(cand))
		circuitOpen = !probeConsumed
	}
	if circuitOpen && settings.IsEnabled("circuit_degradation") {
		releaseFpLease(e.FpSlots, fpLease)

		// 2026-08-29 P1: 记录熔断拒绝到 candidate_failure_logs_hot
		// 审计发现：circuit-open 错误未记录，运维无法看到哪些 credential 处于熔断状态
		extra := map[string]any{
			"circuit_open":   true,
			"rejection_type": "circuit_breaker",
		}
		// 获取熔断器状态用于诊断
		// W1 缺口① (2026-11-19): 改为 per-model 查询
		// ★ P0-a (2026-11-19 审计轮): 补齐 credentialID——原签名
		// GetPerModel(providerID, model) 在多凭据同模型下会取到别的凭据的
		// breaker，诊断面板因此显示错误的 circuit_state。
		if e.Circuit != nil {
			if breaker := e.Circuit.GetPerModel(cand.ProviderID, cand.CredentialID, circuitScopeModel(cand)); breaker != nil {
				extra["circuit_state"] = breaker.State().String()
				extra["circuit_consecutive_failures"] = breaker.ConsecutiveFailures()
			}
		}
		logDispatchPreflightRejection(e.FailureLogger, params, cand, dctx, startedAt,
			errDispatchCircuitOpen, errorsx.KindCircuitOpen, extra)
		// ★ 2026-11-29：这次拒绝已经按精确 kind 记过一行；不让 defer 的通用失败
		//   记账再写第二行（修前那一行恒为按消息分类的 transient）。
		failureLogged = true

		// 2026-10-01 R73: carry ErrorKind on the outcome. It was dropped
		// here, so the planner could only fall back to classifying the
		// message string "dispatch: circuit open" — which matches no regex in
		// errorsx/classify.go and lands on the KindTransient fallback,
		// i.e. a preflight rejection that made no upstream call was
		// retried against the same already-open circuit.
		// ★ 2026-11-29 订正：R73 把 kind 带上了 outcome，但 forwardForDispatch 的
		//   defer 随后按消息重新分类并覆写 ⇒ 规划层实际看到的仍是 transient（同上）。
		//   defer 现在保留预检分支给出的 kind。
		return dispatch.ForwardOutcome{Err: errDispatchCircuitOpen, ErrorKind: string(errorsx.KindCircuitOpen)}
	}

	// ── Outer concurrency layers (global/pool/identity/key). The credential
	// layer + RPM are owned by the dispatch governor → use the no-cred-layer
	// variant to avoid double-counting. ──
	release, acquireErr := e.Limiter.AcquireAllNoCredLayer(
		params.R.Context(),
		cand.ProviderID,
		cand.CredentialID,
		params.ClientID.IdentityHash,
		params.KeyID,
		params.KeyConcurrentLimit,
	)
	if acquireErr != nil {
		releaseFpLease(e.FpSlots, fpLease)
		if probeConsumed && e.Circuit != nil {
			e.Circuit.ReleaseProbe(cand.ProviderID, cand.CredentialID, circuitScopeModel(cand))
			probeConsumed = false
		}

		// 2026-08-29 P1: 记录并发限流拒绝到 candidate_failure_logs_hot
		// 审计发现：并发限流拒绝未记录，无法统计因并发限流导致的失败
		logDispatchPreflightRejection(e.FailureLogger, params, cand, dctx, startedAt,
			acquireErr, errorsx.KindRateLimit,
			map[string]any{
				"rate_limit_rejection": true,
				"rejection_type":       "concurrency_limiter",
				"candidates_left":      len(dctx.candidates),
			})

		return dispatch.ForwardOutcome{Err: acquireErr}
	}

	var result *ExecuteResult
	var execErr error
	func() {
		releasePeak := e.PeakCollector != nil
		if releasePeak {
			e.PeakCollector.Acquire(int64(cand.CredentialID), cand.RawModel)
		}
		defer func() {
			if releasePeak {
				e.PeakCollector.Release(int64(cand.CredentialID), cand.RawModel)
			}
			release()
			releaseFpLease(e.FpSlots, fpLease)
		}()

		// multi-key rotation (same as legacy loop).
		if cand.KeyRotator != nil {
			idx := cand.KeyRotator.ResolveKey(cand.CredentialID, -1)
			if idx < 0 {
				execErr = errDispatchKeysExhausted
				// 2026-08-30 P1: 记录 key 轮询耗尽到 candidate_failure_logs_hot
				// 审计发现：所有 api key 都标记为不可用时，credential 仍会被选入
				// 候选队列并最终在第一个请求处失败。运营需要看到这类"凭据已耗尽"
				// 事件来诊断配额/欠费/封号场景。failureLogged=true 抑制 post-block
				// 的通用 LogFailure（后者会用 KindTransient 替换分类）。
				logDispatchPreflightRejection(e.FailureLogger, params, cand, dctx, startedAt,
					errDispatchKeysExhausted, errorsx.KindRateLimit,
					map[string]any{
						"rejection_type": "key_rotation_exhausted",
					})
				failureLogged = true
				return
			} else if idx >= 1 && idx-1 < len(cand.APIKeys) {
				cand.APIKey = cand.APIKeys[idx-1]
			}
		}

		// ── P4.2: r0924 supplier-protocol-optimization endpoint selector ───
		// When FF_ENDPOINT_SELECTOR is enabled, consult endpointselect.Select()
		// to resolve the actual (BaseURL, Protocol) this attempt should use.
		// The decision may override the candidate's primary endpoint when a
		// native protocol endpoint exists (Stage 1A passthrough), or keep the
		// primary unchanged (Stage 4 fallback). The local cand copy is modified
		// so all downstream URL construction and protocol dispatch paths see the
		// resolved values without per-site patching.
		//
		// When the flag is off, cand.BaseURL and cand.Protocol remain at their
		// SQL-loaded primary values (legacy routing behavior, zero overhead).
		p4flags := settings.GetP4Flags()
		cand = selectDispatchEndpoint(cand, params.ClientProtocol, p4flags)
		if !params.allowsInferenceAttempt(cand) {
			out = localDestinationChanged()
			return
		}

		// ── MM-1/MM-2 outbound attachment transforms ─────────────────
		// Native Responses candidates must transform their own preserved
		// Responses envelope; legacy candidates continue using the Chat body.
		attachmentBody := params.BodyBytes
		nativeBody := cand.Protocol == providercatalog.ProtocolOpenAIResponses && (cand.SupportsNativeResponses || cand.SupportsNativeResponsesStream) && len(params.ResponsesBodyBytes) > 0
		if nativeBody {
			attachmentBody = params.ResponsesBodyBytes
		}
		// Ported from the retired legacy sync candidate loop (AUDIT_24H

		// B2b, 2026-08-17). Per-candidate: derive the attempt body from the
		// ORIGINAL body so a failover from a URL-mode provider to a
		// data-URI-only provider never inherits rewritten URLs. Until this
		// port the dispatch path silently skipped both hooks — the loop was
		// their only consumer, so the feature had been inert in production
		// since dispatch_v2 became the default path.
		execParams := params
		if !params.localInference() && e.AttachmentURLRewriter != nil && len(params.AttachmentMetadata) > 0 {
			var newBody []byte
			var n int
			if params.ClientProtocol == providercatalog.ProtocolAnthropicMessages {
				// E-P2-3 (doc 20): Anthropic-protocol clients bridged to a
				// URL-mode OpenAI provider — rewrite the Anthropic base64
				// source blocks to url sources before the bridge conversion
				// maps them to image_url.
				newBody, n = e.AttachmentURLRewriter.RewriteAnthropicBody(
					attachmentBody, params.AttachmentMetadata, cand.CatalogCode)
			} else {
				newBody, n = e.AttachmentURLRewriter.RewriteOpenAIBody(
					attachmentBody, params.AttachmentMetadata, cand.CatalogCode)
			}
			if n > 0 {
				cp := *params
				if nativeBody {
					cp.ResponsesBodyBytes = newBody
				} else {
					cp.BodyBytes = newBody
				}
				execParams = &cp
			}

		}
		// MM-2 (doc 19): URL 拉取回退——目标 provider 矩阵判定不支持 url
		// source 而出站 body 以网关 URL 引用附件时，取回内容重新内联
		// base64。flag-off（nil）零开销直通。
		if !params.localInference() && e.AttachmentURLFetchFallback != nil && !nativeBody {
			if newBody, n := e.AttachmentURLFetchFallback.InlineOpenAIBody(
				execParams.BodyBytes, params.AttachmentMetadata, cand.CatalogCode); n > 0 {
				cp := *execParams
				cp.BodyBytes = newBody
				execParams = &cp
			}
		}

		healthEvidence = true
		// Audit-2026-08-29: native Responses stream capability is verified
		// independently of the non-stream capability. A credential that opts
		// in to native_responses_stream only must still be usable here; the
		// executeOpenAI gate (executor_chat.go:374-382) accepts both forms,
		// so the dispatch gate has to mirror that contract or stream-only
		// candidates are silently dropped before the gate even fires.
		//
		// Fix-2026-09-25: when the native Responses capability is not
		// verified (credential_model_capabilities row absent/supported=false),
		// fall back to Chat Completions instead of hard-blocking. The
		// capability table is opt-in and currently empty by default, so a
		// hard gate would make every openai-responses provider unusable
		// until an external probe populates it. executeOpenAI already
		// selects ChatCompletionsURL when both capability flags are false.
		if cand.Protocol == providercatalog.ProtocolOpenAIResponses &&
			!cand.SupportsNativeResponses &&
			!cand.SupportsNativeResponsesStream {
			if slog.Default().Enabled(context.Background(), slog.LevelDebug) {
				slog.Debug("native responses capability not enabled, falling back to chat completions",
					"credential_id", cand.CredentialID,
					"model", cand.RawModel,
					"protocol", cand.Protocol,
				)
			}
		}
		switch classifyDispatchRoute(cand.Protocol, p4flags) {
		case routeAnthropic:
			result, execErr = e.executeAnthropic(execParams, cand, dctx.retryPerCred, dctx.tTotal, fpLease)
		case routeOllamaNative:
			result, execErr = e.executeOllama(execParams, cand, dctx.retryPerCred, dctx.tTotal, fpLease)
		case routeGeminiNative:
			// 2026-10-27（Gemini 转换面补全轮）: the Gemini native
			// executor. Replaces the previous hard
			// KindUnsupportedFeature skip, which made every
			// gemini-generate provider dead configuration.
			result, execErr = e.executeGemini(execParams, cand, dctx.retryPerCred, dctx.tTotal, fpLease)
		default:
			// Includes the ollama-native candidate while
			// FF_OLLAMA_NATIVE=false — see classifyDispatchRoute for why
			// that must degrade to the OpenAI-compat path rather than fail.
			result, execErr = e.executeOpenAI(execParams, cand, dctx.retryPerCred, dctx.tTotal, fpLease)
		}
	}()

	if out.Err != nil {
		return out
	}
	if errors.Is(execErr, errorsx.ErrOutputPolicyBlocked) {
		return dispatch.ForwardOutcome{Err: execErr, ErrorKind: string(errorsx.KindContentFilter), HTTPStatus: http.StatusForbidden}
	}
	if IsContextBudgetError(execErr) {
		return dispatch.ForwardOutcome{Err: execErr, ErrorKind: string(errorsx.KindRequestRejected), HTTPStatus: http.StatusUnprocessableEntity}
	}
	if execErr == nil {
		e.recordDispatchSuccess(params, cand, result, dctx)
		return dispatch.ForwardOutcome{Result: result}
	}

	bytesSent := params.ClientSemanticBytesVisible != nil && params.ClientSemanticBytesVisible.Load()
	if !bytesSent && params.IsStream && params.Capture != nil {
		// 2026-12-07（211 生产取证轮）：「字节已出」判据改为**助手答案是否已出**
		// ——reasoning 帧不是助手答案，不构成「不可重复发送」的客户端可见内容
		// （见 capture.AnswerVisibility 的三态口径）。
		if params.Capture.AnswerVisibility() == audit.ClientAnswerVisible {
			bytesSent = true
		}
	}
	kind := e.recordDispatchError(params, cand, execErr)

	// 2026-09-19 会话保持：sticky 钉住的凭据被尝试且失败时记录错误类型，
	// 供成功路径判定"瞬时失败保持会话 / 严重失败迁移会话"。
	// pipeline 对同一请求的 attempt 严格串行（failover mover 单owner），
	// 这里无需加锁。
	if dctx.stickyCredID != nil && cand.CredentialID == *dctx.stickyCredID {
		dctx.stickyFailed = true
		dctx.stickyFailKind = kind
	}

	// Audit 2026-09-08 #3: request_flow coverage for dispatch V2 stream
	// interruptions. forwardForDispatch is the funnel every protocol
	// executor's mid-stream failure passes through; the reason/resumable
	// fields already extracted for the failure log carry the interruption
	// position (reason) here too. Client disconnects surface on the same
	// line with reason client_cancel/client_disconnected and KindCanceled.
	var sie *streamInterruptedError
	if errors.As(execErr, &sie) && sie != nil {
		if sie.terminalRendered {
			// 2026-09-23 critique round: the bridge already put a protocol
			// terminal on the wire (§11.6 eof_without_done / timeout /
			// anthropic interruption frames). Mark the error so the shared
			// post-loop handlers blackhole further wire writes instead of
			// stacking a second terminal (observed live: eof_without_done
			// frame followed by a misleading "No available provider…"
			// exhausted envelope). %w keeps the streamInterruptedError
			// errors.As chain intact for this block below.
			execErr = fmt.Errorf("%w (%w)", execErr, errorsx.ErrProtocolTerminalRendered)
		}
		logDispatchStreamInterrupted(params, cand, kind, sie, bytesSent)
		// Audit R9 candidate 17: bytesSent=true is by construction the
		// terminal decision point (dispatcher completes without failover,
		// see dispatch/forwarder.go ADR-Disp-003 guard) — emit the
		// post-first-byte `: thinking:` side-band here, once.
		maybeNotifyMidStreamFailure(params, sie, bytesSent)
	}

	// candidate_failure_logs (migration 300 + V358 session_id): one row per
	// failed dispatch attempt. Ported from the retired legacy sync loop —
	// both of ee2565046's call sites (generic per-candidate failure +
	// mid-stream interruption) lived in the loop, so without this port the
	// table (and V358's session-scoped aggregation) would have no writer.
	// streamInterruptedError carries no *upstream.Error; pass the classified
	// kind explicitly there — the message-based fallback would flatten e.g.
	// KindNetwork to transient.
	if e.FailureLogger != nil && !failureLogged {
		perAttemptMs := int(time.Since(startedAt).Milliseconds())
		extra := buildEnhancedErrorContext(params, kind, execErr, len(dctx.candidates), params.AttemptNo)
		if extra == nil {
			extra = map[string]any{}
		}
		extra["supplier"] = cand.CatalogCode
		if sie != nil {
			extra["stream_reason"] = sie.reason
			extra["stream_resumable"] = sie.resumable
			extra["upstream_status_code"] = sie.statusCode
			extra["upstream_raw_error"] = sie.rawError
			e.FailureLogger.ForInference(params.R.Context()).LogFailureWithKind(
				params.R.Header.Get("X-Request-Id"),
				tenantFromCtx(params.R),
				params.SessionID,
				cand.CredentialID,
				cand.ProviderID,
				cand.RawModel,
				params.AttemptNo,
				execErr,
				kind,
				nil,
				&perAttemptMs,
				extra,
			)
			failureLogged = true
		} else {

			e.FailureLogger.ForInference(params.R.Context()).LogFailure(
				params.R.Header.Get("X-Request-Id"),
				tenantFromCtx(params.R),
				params.SessionID,
				cand.CredentialID,
				cand.ProviderID,
				cand.RawModel,
				params.AttemptNo,
				execErr,
				nil, // latency_ms: end-to-end candidate latency, not tracked per dispatch forward
				&perAttemptMs,
				extra,
			)
			failureLogged = true
		}

	}

	// An answerless terminal is only actionable while no assistant answer
	// reached the client (bytesSent above): once the answer is visible the
	// forwarder completes on ADR-Disp-003 and a second terminal must not be
	// stacked after a rendered one.
	answerless := sie != nil && !bytesSent && !sie.terminalRendered &&
		errorsx.IsAnswerlessStreamReason(sie.reason)

	return dispatch.ForwardOutcome{
		Err:                execErr,
		BytesSent:          bytesSent,
		FatalCredential:    errorsx.IsCredentialFatal(kind),
		AnswerlessTerminal: answerless,
		ErrorKind:          string(kind),
		HTTPStatus:         dispatchHTTPStatus(execErr),
	}
}

// recordDispatchSuccess applies non-authoritative routing side effects
// (sticky, route recorder, health tracker, and mnf reset). Focused subset of
// the legacy loop's success block (executor.go:2566-2696).
//
// 2026-09-19 会话保持：dctx 携带 sticky 钉扎凭据的本请求失败史——
// 瞬时错误 failover 成功后不重写 sticky（会话留在原节点，保住 prompt-cache
// 亲和）；严重错误（IsCredentialFatal）或 sticky 节点本请求未被尝试
// （被可用性过滤=冷却/熔断）时正常重写到实际服务节点（会话迁移）。
func (e *Executor) recordDispatchSuccess(params *ExecParams, cand provider.Candidate, result *ExecuteResult, dctx *dispatchCtx) {
	sideEffectCtx, sideEffectCancel := runctx.DetachedTimeout(params.R.Context(), 5*time.Second)
	defer sideEffectCancel()
	e.recordStickySuccess(params, cand.CredentialID, dctx)
	if e.Recorder != nil && e.legacyWritersEnabled() {
		e.Recorder.RecordSuccess(sideEffectCtx, cand.CredentialID, cand.RawModel)
	}
	e.resetMnfStreak(params, cand.CredentialID)
	requestID := params.R.Header.Get("X-Request-Id")
	if requestID == "" {
		requestID = "async-" + time.Now().Format("20060102T150405.000")
	}
	if e.HealthTracker != nil {
		e.HealthTracker.OnSuccess(sideEffectCtx, cand.CredentialID, cand.StandardizedName, latencyOr(result, 0), requestID)
	}
}

// recordDispatchError classifies the error and retains model-not-found audit
// and streak tracking. Node-health state and circuit writes are reducer-owned.
// retryAfterFromExecError extracts the upstream's requested wait hint from the
// error chain (0 when absent). dispatch.NextRetryDelay clamps it to [5s,120s]
// and applies jitter with a hard 5s floor.
func retryAfterFromExecError(err error) time.Duration {
	var ue *upstreampkg.Error
	if errors.As(err, &ue) && ue != nil && ue.RetryAfter > 0 {
		return ue.RetryAfter
	}
	return 0
}

func (e *Executor) recordDispatchError(params *ExecParams, cand provider.Candidate, err error) errorsx.ErrorKind {
	// Stream converters return a typed interruption without wrapping an
	// *upstream.Error. Preserve that kind (including an output-policy block)
	// instead of flattening its message into KindTransient and retrying a
	// response that the gateway has already rejected.
	var interrupted *streamInterruptedError
	if errors.As(err, &interrupted) && interrupted != nil && interrupted.kind != "" {
		return interrupted.kind
	}
	kind := classifyExecError(err)
	sideEffectCtx, sideEffectCancel := runctx.DetachedTimeout(params.R.Context(), 5*time.Second)
	defer sideEffectCancel()
	if mnf, ok := err.(*modelNotFoundError); ok {
		mnfKind := mnf.resolvedKind()
		e.recordModelNotFound(sideEffectCtx, mnf.credentialID, mnf.rawModel, mnf.body, mnf.status, mnfKind)
		e.recordMnfStreak(params, cand.CredentialID)
	} else {
		if code, ok := transientSuppressErrorCode(kind); ok {
			// 2026-09-14 audit O2: arm the 5-minute (credential, model) routing
			// suppression on transient dispatch failures so the 48h fallback
			// pool stops re-selecting a pair that just failed (its composite is
			// a constant 50 and sees no Reliability feedback). Free-tier pairs
			// arm a 60s window instead (2026-09-15 free-capacity plan).
			e.recordTransientDispatchFailure(sideEffectCtx, cand.CredentialID, cand.RawModel, code, cand.BillingMode)
		}
		// 2026-10-31 B2（magpie 四域对比刷新轮 §五 B2）：429 沉底信号写入。
		// 只有 KindRateLimit 进 sink（容量/短窗限流——配额未满的形态）；
		// quota 类不写键（那是 rest 不是 sink——判据④）。信号在
		// planByTier 尾段把该候选沉到未被限流者之后（RateSinkTTL=5min）。
		if kind == errorsx.KindRateLimit {
			e.Router.MarkRateLimited(sideEffectCtx, cand.CredentialID, cand.RawModel)
		}
	}
	return kind
}

// estimatePromptTokens returns a rough pre-send token estimate for tpm pacing.
// It reuses the same chars/3.5 heuristic the auto_route path applies, so the
// tpm governor charges an approximation of the real prompt size instead of a
// flat fixed cost. A 0 (empty/unknown body) return is intentional: the tpm
// governor then falls back to its conservative defaultTokenEstimate.
func estimatePromptTokens(params *ExecParams) int {
	if params == nil || len(params.BodyBytes) == 0 {
		return 0
	}
	return transformation.EstimateTokens(params.BodyBytes)
}

func latencyOr(r *ExecuteResult, def int) int {
	if r != nil && r.LatencyMs > 0 {
		return r.LatencyMs
	}
	return def
}

// copyQueueTimestamps copies V3.1 T0–T9 timestamps from the finished
// QueuedRequest onto ExecuteResult for telemetry persistence.
func copyQueueTimestamps(res *ExecuteResult, qr *dispatch.QueuedRequest) {
	if res == nil || qr == nil {
		return
	}
	t0, t1, t2, t3, t4, t5, t6, t7, t8, t9 := extractQueueTimestamps(qr)
	res.T0ArrivedAt = t0
	res.T1TotalEnqueuedAt = t1
	res.T2TotalDequeuedAt = t2
	res.T3ModelEnqueuedAt = t3
	res.T4ModelDequeuedAt = t4
	res.T5CredEnqueuedAt = t5
	res.T6CredDequeuedAt = t6
	res.T7ForwardStartAt = t7
	res.T8ResponseStartAt = t8
	res.T9ResponseEndAt = t9
}

// copyQueueTimestampsToError attaches the same T0–T9 set onto ExecuteError
// so failure rows can still persist queue latency.
func copyQueueTimestampsToError(ee *ExecuteError, qr *dispatch.QueuedRequest) {
	if ee == nil || qr == nil {
		return
	}
	t0, t1, t2, t3, t4, t5, t6, t7, t8, t9 := extractQueueTimestamps(qr)
	ee.T0ArrivedAt = t0
	ee.T1TotalEnqueuedAt = t1
	ee.T2TotalDequeuedAt = t2
	ee.T3ModelEnqueuedAt = t3
	ee.T4ModelDequeuedAt = t4
	ee.T5CredEnqueuedAt = t5
	ee.T6CredDequeuedAt = t6
	ee.T7ForwardStartAt = t7
	ee.T8ResponseStartAt = t8
	ee.T9ResponseEndAt = t9
}

func extractQueueTimestamps(qr *dispatch.QueuedRequest) (
	t0, t1, t2, t3, t4, t5, t6, t7, t8, t9 *time.Time,
) {
	if qr == nil {
		return
	}
	return qr.StageTimestamps()
}

// sentinel errors for the dispatch forward path.
var (
	errDispatchPipelineNotWired = newDispatchErr("dispatch: pipeline not wired")
	errDispatchNoCandidate      = newDispatchErr("dispatch: candidate not found in planned list")
	errDispatchMissingAttempt   = newDispatchErr("dispatch: missing active attempt")
	errDispatchBadResult        = newDispatchErr("dispatch: unexpected result type")
	errDispatchBadPayload       = newDispatchErr("dispatch: payload is not *dispatchCtx")
	errDispatchFpSlotSaturated  = newDispatchErr("dispatch: fp slot saturated")
	errDispatchCircuitOpen      = newDispatchErr("dispatch: circuit open")
	errDispatchKeysExhausted    = newDispatchErr("dispatch: all keys exhausted")
)

// fpSlotLeaseHardCap (Wave 3 B14, design §3): the ceiling on how long one
// dispatch may hold an FP-slot lease. Previously the stream timeout was the
// only bound; a wedged upstream that dodged every timeout pinned the slot
// until the Redis TTL self-expired (≤30 min), draining the credential's
// concurrency budget. After the cap the watchdog force-releases the slot —
// the request itself keeps running, but it no longer occupies a concurrency
// slot (the design's adjudicated trade: a bounded accounting violation
// instead of an unbounded hold).
//
// R56 audit: the watchdog now goes through Manager.ReleaseHard, which
// deletes the slot key. The ordinary Release's keepalive refresh (EXPIRE,
// "DO NOT delete" identity semantics) left the slot counted as occupied and
// re-armed a fresh full TTL — the forced release did not free anything.
const fpSlotLeaseHardCap = 300 * time.Second

// armFpSlotLeaseDeadline arms the B14 watchdog for one dispatch lease.
// time.AfterFunc allocates a single one-shot timer; the handle is stored on
// the lease so a normal release stops it instead of leaving up to hardCap of
// pending timers per request behind (R56 audit: timer pileup at high QPS).
func armFpSlotLeaseDeadline(m *credentialfpslot.Manager, lease *credentialfpslot.Lease) {
	armFpSlotLeaseDeadlineFor(m, lease, fpSlotLeaseHardCap)
}

func armFpSlotLeaseDeadlineFor(m *credentialfpslot.Manager, lease *credentialfpslot.Lease, hardCap time.Duration) {
	if m == nil || lease == nil || !m.Enabled() || lease.Unlimited || hardCap <= 0 {
		return
	}
	lease.SetWatchdogTimer(time.AfterFunc(hardCap, func() {
		enforceFpSlotLeaseDeadline(m, lease)
	}))
}

func enforceFpSlotLeaseDeadline(m *credentialfpslot.Manager, lease *credentialfpslot.Lease) {
	if lease.Released() {
		return
	}
	// ReleaseHard performs the actual slot-key deletion synchronously (this
	// already runs on the timer goroutine). Its result is the breach
	// attribution: when the ordinary release won the race between our
	// Released() check and the Redis call, performed=false and this is NOT a
	// hard-cap breach (R56 audit: the old pre-increment counted queued
	// normal releases as breaches whenever the release queue was backed up).
	performed := false
	if m != nil && m.Enabled() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		performed = m.ReleaseHard(ctx, lease)
	}
	if !performed {
		return
	}
	fpSlotLeaseForcedReleaseTotal.Inc()
	slog.Warn("fp slot lease exceeded hard cap, forcing release",
		"credential_id", lease.CredentialID,
		"slot_index", lease.SlotIndex,
		"holder", lease.Holder,
		"tenant_id", lease.TenantID,
		"cap", fpSlotLeaseHardCap,
	)
}

// logDispatchPreflightRejection is the shared writer for pre-upstream
// admission rejections (fp-slot saturation, circuit-open, limiter rejection,
// key-rotation exhaustion). Consolidates the boilerplate that was previously
// inlined four times in forwardForDispatch and gives every preflight rejection
// the same shape on candidate_failure_logs_hot:
//
//   - explicit kind so the dashboard can filter "circuit_open" /
//     "rate_limit" / "fp_slot_saturated" independently of the upstream-error
//     classifiers (which can't tell why an attempt was rejected before any
//     HTTP call)
//   - rejection_type + candidates_left in the JSON context so the operator
//     can see how many siblings are still eligible
//   - perAttemptLatencyMs only (no end-to-end latency), matching the legacy
//     candidate-loop convention
//
// nil-safe: writer == nil skips only the hot-table write (mirrors LogFailure's
// own contract); the request_flow line above it still fires.
func logDispatchPreflightRejection(
	writer *CandidateFailureWriter,
	params *ExecParams,
	cand provider.Candidate,
	dctx *dispatchCtx,
	startedAt time.Time,
	rejErr error,
	kind errorsx.ErrorKind,
	extra map[string]any,
) {
	if params == nil || dctx == nil || rejErr == nil {
		return
	}
	if extra == nil {
		extra = map[string]any{}
	}
	if _, ok := extra["candidates_left"]; !ok {
		extra["candidates_left"] = len(dctx.candidates)
	}
	extra["supplier"] = cand.CatalogCode
	// Audit 2026-09-08 #3: request_flow coverage for dispatch V2 preflight
	// rejections (fp-slot saturation / circuit-open / limiter / key-rotation).
	// Fires independently of the failure-log writer so the rejection is
	// visible on the request_flow channel even when the hot-table writer is
	// not wired. rejection_type is the low-cardinality reason; the errorsx
	// kind goes on the kind field.
	requestflow.Log(requestflow.Event{
		Stage:        "preflight",
		RequestID:    params.RequestID,
		Model:        cand.RawModel,
		ProviderID:   cand.ProviderID,
		CredentialID: cand.CredentialID,
		Kind:         string(kind),
		Action:       "preflight_reject",
		Reason:       preflightRejectionReason(extra, rejErr),
		Retryable:    true,
		Attempt:      params.AttemptNo,
	})
	if writer == nil {
		return
	}
	perAttemptMs := int(time.Since(startedAt).Milliseconds())
	writer.ForInference(params.R.Context()).LogFailureWithKind(
		params.R.Header.Get("X-Request-Id"),
		tenantFromCtx(params.R),
		params.SessionID,
		cand.CredentialID,
		cand.ProviderID,
		cand.RawModel,
		params.AttemptNo,
		rejErr,
		kind,
		nil,
		&perAttemptMs,
		extra,
	)
}

// logDispatchStreamInterrupted emits the request_flow stream_interrupted line
// for one dispatch V2 forward outcome (audit 2026-09-08 #3). Pure observation,
// zero blocking: requestflow.Log is a fire-and-forget slog write.
//
// 2026-09-23 (live evidence df60575b): report sie.kind — the executor's
// first-hand interruption classification (e.g. upstream_down for
// eof_without_done) — when present, instead of the message-based
// reclassification used for credential cooling (eofWithoutDoneRe maps the
// same text to stream_timeout for short-cooling). The two legitimately
// disagree and the flow channel is the operator's source of truth.
// committed reflects whether any client-visible chunk actually went out
// (previously hardcoded false even for committed streams).
func logDispatchStreamInterrupted(
	params *ExecParams,
	cand provider.Candidate,
	kind errorsx.ErrorKind,
	sie *streamInterruptedError,
	committed bool,
) {
	reportedKind := kind
	if sie != nil && sie.kind != "" {
		reportedKind = sie.kind
	}
	requestflow.Log(requestflow.Event{
		Stage:        "dispatch",
		RequestID:    params.RequestID,
		Model:        cand.RawModel,
		ProviderID:   cand.ProviderID,
		CredentialID: cand.CredentialID,
		Kind:         string(reportedKind),
		Action:       "stream_interrupted",
		Reason:       sie.reason,
		Retryable:    sie.resumable,
		Committed:    committed,
		Attempt:      params.AttemptNo,
	})
}

// preflightRejectionReason picks the low-cardinality rejection_type every
// logDispatchPreflightRejection call site stamps into extra; the raw error
// message is only the fallback when a future call site forgets the stamp.
func preflightRejectionReason(extra map[string]any, rejErr error) string {
	if rt, ok := extra["rejection_type"].(string); ok && rt != "" {
		return rt
	}
	return rejErr.Error()
}

type dispatchErr struct{ msg string }

func (e *dispatchErr) Error() string { return e.msg }

func newDispatchErr(msg string) error { return &dispatchErr{msg: msg} }
