package executors

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaixuan/llm-gateway-go/credentialfpslot"
	"github.com/kaixuan/llm-gateway-go/domains/credential"      //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/credentialstate" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	ursmv2 "github.com/kaixuan/llm-gateway-go/domains/ursm/v2"
	ursmv2api "github.com/kaixuan/llm-gateway-go/domains/ursm/v2/api"
	"github.com/kaixuan/llm-gateway-go/domains/ursm/v2/shadow"
	"github.com/kaixuan/llm-gateway-go/domains/ursm/v2/statesource"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/routeeconomics"
	met "github.com/kaixuan/llm-gateway-go/metrics" //nolint:depguard // routing credential observability (2026-08-23 hzx-2 audit)
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/settings"
)

var tierOrder = [4]int{1, 2, 3, 9}

const ursmShadowQueueSize = 128

type ursmShadowTask struct {
	manager   *ursmv2.Manager
	seeds     []ursmv2.CandidateSeed
	legacyIDs []string
	tenant    string
	canonical string
	requestID string
}

type ursmShadowWorker struct {
	mu      sync.RWMutex
	queue   chan ursmShadowTask
	stop    chan struct{}
	done    chan struct{}
	stopped bool
	observe func(ursmShadowTask)
}

func newURSMShadowWorker(size int, observe func(ursmShadowTask)) *ursmShadowWorker {
	if size < 1 {
		size = 1
	}
	if observe == nil {
		observe = observeURSMv2Shadow
	}
	w := &ursmShadowWorker{
		queue:   make(chan ursmShadowTask, size),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
		observe: observe,
	}
	go w.run()
	return w
}

func (w *ursmShadowWorker) run() {
	defer close(w.done)
	for {
		select {
		case task := <-w.queue:
			w.observe(task)
		case <-w.stop:
			for {
				select {
				case <-w.queue:
					continue
				default:
					return
				}
			}
		}
	}
}

func (w *ursmShadowWorker) enqueue(task ursmShadowTask) bool {
	if w == nil {
		return false
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.stopped {
		return false
	}
	select {
	case w.queue <- task:
		return true
	default:
		return false
	}
}

func (w *ursmShadowWorker) stopAndWait() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if !w.stopped {
		w.stopped = true
		close(w.stop)
	}
	w.mu.Unlock()
	<-w.done
}

type Router struct {
	Sticky  *StickyCache
	Limiter *credential.Limiter

	// RecentHistory is installed before the router starts serving.
	RecentHistory func(time.Time) *routeeconomics.Snapshot
	// LiveLoad returns the current in-flight count for a credential-model
	// pair. This is the authoritative signal for load-aware P2C selection —
	// the Limiter's credential semaphore is intentionally bypassed by the
	// dispatch path (AcquireAllNoCredLayer), so the Limiter alone always
	// reports 0 in production. PeakCollector (which is acquired/released by
	// the dispatch path) is the source of truth. Nil means "unavailable,
	// fall back to Limiter only" (preserves pre-fix behaviour for tests
	// that don't wire the collector).
	LiveLoad interface {
		GetLiveConcurrent(credID int64, model string) int64
	}
	// FpSlots is the credential-level concurrency tracker. When set,
	// loadScore includes FP slot pressure in its P2C selection.
	FpSlots interface {
		Enabled() bool
		Stats(ctx context.Context, credentialID int, limit *int) (slotLimit, used, free *int)
		GetNodeState(ctx context.Context, credentialID int, model string) (*credentialfpslot.NodeState, error)
		GetNodeStatesBatch(ctx context.Context, keys []credentialfpslot.NodeStateKey) ([]*credentialfpslot.NodeState, error)
	}
	// weightCounters isolates deterministic weighted selection by candidate set.
	// Soft-cap rotation (audit 2026-09-14 R28 #22b): each nextWeightCounter call
	// bumps weightCountersTotal; past weightCounterSoftCap the whole map is
	// swapped for a fresh one so unbounded candidate-set churn cannot grow it
	// forever. The counter only drives the weighted round-robin phase, so a
	// rotation merely restarts that phase from 0 — no correctness impact;
	// weightCountersMu only serializes the rare wholesale swap.
	weightCounters      sync.Map
	weightCountersMu    sync.Mutex
	weightCountersTotal atomic.Uint64
	// PriorityRoutingEnabled controls the priority candidate bucket. It defaults
	// to true and can be disabled at process start for an emergency rollback.
	PriorityRoutingEnabled bool

	shadowMu      sync.Mutex
	shadowWorker  *ursmShadowWorker
	shadowStopped bool

	// 新增：状态管理器引用（向后兼容）
	StateManager credentialstate.StateProvider

	// URSMv2 (2026-07-21, URSM v2 plan T16): 在 canary / authoritative 模式下，
	// PlanCandidates 会委托 v2 Manager.Plan 重新排序/过滤候选，v2 返回 nil 时
	// 回退到原有 ordered 切片。Nil 即保留所有旧行为（main.go 未 wire，运行时为 nil）。
	//
	// 2026-07-26 URSM v1→v2 统一: 旧字段 URSM (v1) 已删除，main.go 从未给它
	// 赋值过，运行时恒为 nil。Router 唯一的 URSM 入口是 URSMv2。
	URSMv2 *ursmv2.Manager

	// 新增：路由评分权重配置（Phase 1）
	LoadScoreWeights LoadScoreWeights

	// EnvWeights (R48 §3 A2)：6 个维度权重（sticky/recency/balance/
	// planQuota/headroom/capacity）在 NewRouter 时一次性从 env 解析并 clamp
	// 后缓存。calculateLoadScore 热路径直接读 struct 字段，省去每个候选
	// 每次 planByTier 的 envFloat+clampEnvWeight 调用（n=10 场景下省
	// 60 次 hash lookup + ParseFloat + 临时字符串分配）。
	// 与 LoadScoreWeights 字段不同：后者承载 cost/IQ/等 "业务参数"（可
	// 经 admin/routing/scoring-weights 注入）；EnvWeights 只承载 "环境
	// 启动常量"，两者职责分离。
	EnvWeights *LoadScoreEnvWeights

	// TimeoutConfig (Phase 2, 2026-07-23): Dynamic timeout calculation
	// based on context size, historical latency, and network conditions.
	// Hot-reloads config from system_settings table every 30 seconds.
	TimeoutConfig TimeoutCalculator

	// PressureAwareEnabled (Phase 2.3, 2026-07-24): 启用压力感知路由
	// 当启用时，Router 会根据 FpSlots/Limiter 的压力信号调整候选节点权重
	// 默认 false，通过环境变量 PRESSURE_AWARE_ROUTING 控制
	PressureAwareEnabled bool

	// StickyLoad (2026-09-19 sticky-session load balancing): 每凭据
	// 5 分钟 sticky 会话滑窗 + 最近请求时间信号，供 calculateLoadScore
	// 的 sticky/recency 惩罚项消费。nil = 未接线（惩罚恒 0，评分与
	// 历史公式逐字节一致）。planCandidates 每请求触发一次 Refresh
	//（内部按 refresh TTL 节流 + 单飞）。
	StickyLoad StickyLoadView

	// CircuitRecovery (P0-A, 2026-10-28 两层路由审计 G1) 内存熔断面的
	// 恢复时刻查询（credential.Manager.RecoveredAt 的窄接口）。恢复期
	// 渐进回流量（recoveryPenaltyForCandidate / recoveryRampFactor）用它
	// 读「breaker 从非 CLOSED 拉回 CLOSED」的时刻。nil = 未接线
	//（breaker 侧信号不参与，NodeState 侧 RoutedNodeState 信号仍可用）。
	// 两种路由模式（legacy / URSM authoritative）下 executor 都在调
	// Circuit.RecordSuccess，所以这条信号面在生产两模式下都有写入。
	//
	// ★ P0-a (2026-11-19 审计轮)：补齐 model 分量——熔断器键为
	// "providerID/credentialID/model"，恢复期 ramp 必须读准入所查的同一把
	// breaker；此前读 legacy 凭据作用域，读到的是另一把 breaker 的恢复时刻。
	CircuitRecovery interface {
		RecoveredAt(providerID, credentialID int, model string) time.Time
	}

	// ShadowStrategy (GW-03, omni-ref2): 可选的路由策略，仅用于 shadow 评分
	// 对比，不改变实际选中候选。nil = 现状（P2C 行为零变化）。
	// 非 nil 时，planByTier 在每个 tier bucket 用 ShadowStrategy 独立评分，
	// 记录 agreed/disagreed metric（llmgw_routing_shadow_strategy_outcomes_total）。
	// 通过环境变量 LLM_GATEWAY_ROUTING_SHADOW_STRATEGY 选择策略构造。
	ShadowStrategy Strategy

	// RateSink (2026-10-31 B2, magpie 四域对比刷新轮 §五 B2「429 沉底排序」):
	// 近期 429 信号的写入/读取面。写入在 executor 的 429 失败路径
	//（MarkRateLimited），读取在 planByTier 尾段（近期被 429 的候选沉到
	// 未被限流者之后）。nil = 未接线（排序零变化——旧行为）。
	RateSink *RateSink

	// outageFallbackActive (2026-09-04 availability gear) tracks whether the
	// URSM v2 outage fallback is currently serving so engage/disengage are
	// logged once per transition instead of once per request.
	outageFallbackActive atomic.Bool
}

func NewRouter(sticky *StickyCache, lim *credential.Limiter) *Router {
	ew := DefaultLoadScoreEnvWeights() // R48 §3 A2：7 维度 env 启动期预解析（P0-A 起含 recovery）
	return &Router{
		Sticky:                 sticky,
		Limiter:                lim,
		LoadScoreWeights:       DefaultLoadScoreWeights(), // Phase 1: 使用默认权重
		EnvWeights:             &ew,                       // R48 §3 A2：缓存到 Router
		PriorityRoutingEnabled: true,
		RateSink:               NewRateSink(nil), // B2（429 沉底排序）：默认进程内实现，零额外依赖
	}
}

func (r *Router) PlanCandidates(
	candidates []provider.Candidate,
	stickyCredentialID *int,
	policy *provider.Policy,
	egressPreference []string,
) []provider.Candidate {
	return r.PlanCandidatesWithContext(context.Background(), candidates, stickyCredentialID, policy, egressPreference, "", "", "")
}

// PlanCandidatesWithContext plans one request using a single URSM recovery
// snapshot. The legacy PlanCandidates wrapper remains for non-request callers.
func (r *Router) PlanCandidatesWithContext(
	requestCtx context.Context,
	candidates []provider.Candidate,
	stickyCredentialID *int,
	policy *provider.Policy,
	egressPreference []string,
	tenantID string,
	canonical string,
	requestID string,
) (result []provider.Candidate) {
	return r.planCandidates(requestCtx, candidates, stickyCredentialID, nil, policy, egressPreference, tenantID, canonical, requestID)
}

// PlanCandidatesPinned is the probe-pin-aware variant used by the executor
// when params.PinCredentialID is set (trusted self-check / node-probe callers
// only; OriginMiddleware strips the header for everyone else). probePin
// bypasses the URSM v2 / state-backend runtime availability filters for that
// one credential — the whole point of a probe is to test a node the router
// currently distrusts, so filtering it out deadlocks recovery: the pinned
// gateway round can never succeed while the node is marked unavailable, so
// the probe verdict can never flip the node back to available (glm-5.2
// all-provider lockout on 154, 2026-08-18). DB-level business gates
// (lifecycle/status/manual disable) still apply — those are admin decisions,
// not runtime health evidence.
func (r *Router) PlanCandidatesPinned(
	requestCtx context.Context,
	candidates []provider.Candidate,
	stickyCredentialID *int,
	probePin *int,
	policy *provider.Policy,
	egressPreference []string,
	tenantID string,
	canonical string,
	requestID string,
) (result []provider.Candidate) {
	return r.planCandidates(requestCtx, candidates, stickyCredentialID, probePin, policy, egressPreference, tenantID, canonical, requestID)
}

func (r *Router) planCandidates(
	requestCtx context.Context,
	candidates []provider.Candidate,
	stickyCredentialID *int,
	probePin *int,
	policy *provider.Policy,
	egressPreference []string,
	tenantID string,
	canonical string,
	requestID string,
) (result []provider.Candidate) {
	if requestCtx == nil {
		requestCtx = context.Background()
	}
	candidates = deduplicateCandidates(candidates)
	if len(candidates) == 0 {
		return nil
	}
	shadowInput := append([]provider.Candidate(nil), candidates...)
	var shadowLegacy []provider.Candidate
	shadowLegacySet := false
	if r.URSMv2 != nil && (r.URSMv2.Mode() == ursmv2api.ModeShadow || r.URSMv2.Mode() == ursmv2api.ModeCanary) {
		defer func() {
			legacy := result
			if shadowLegacySet {
				legacy = shadowLegacy
			}
			r.enqueueURSMv2Shadow(shadowInput, legacy, tenantID, canonical, requestID)
		}()
	}

	// S-3 (Step 5 round 1): decide and record the OUTER
	// routing_state_source label exactly once per request. The inner
	// NodeMirror source (hit/miss/stale) is exposed by
	// FilterAndScoreReadyWithSource and recorded there. The outer
	// label here is the routing decision's source (authoritative /
	// fallback / canary / off); the spec §8.2 + §11.4 require both
	// inner and outer be observable.
	//
	// The stateRecorded flag guards against double-recording on the
	// canary branch (where v2 is consulted but the request also
	// short-circuits to a non-v2 path). One call per
	// PlanCandidatesWithContext invocation is the contract.
	outerSourceRecorded := false
	recordOuterSource := func(src statesource.RoutingStateSource) {
		if outerSourceRecorded {
			return
		}
		outerSourceRecorded = true
		statesource.RecordRoutingStateSource(src)
		// Spec §12 GAP 3: also attribute the outer source to this
		// requestID so recordInitialRequestLog can persist it into
		// _request_logs metadata (compression_meta JSONB until a
		// dedicated column is migrated). Best-effort; a dropped entry
		// leaves the row with empty routing metadata, never a failure.
		RecordRoutingSourceForRequest(requestID, src)
	}

	// Capture one bounded Ready result. This value is reused for both v2
	// filtering and backend selection below.
	var readySnapshot *bool
	if r.URSMv2 != nil && (r.URSMv2.Mode() == ursmv2api.ModeAuthoritative || r.URSMv2.Mode() == ursmv2api.ModeCanary) {
		ready := r.readURSMV2ReadySnapshot(requestCtx, requestID, canonical)
		readySnapshot = &ready
	}

	// outageServed (2026-09-04 availability gear): set when the authoritative
	// v2 read path was unavailable because Redis is unreachable and the router
	// served a degraded read-only decision from the URSM node mirror instead.
	// The Manager owns the reachability proof — a reachable Redis (deliberate
	// gate closure, recovery race) always refuses the fallback — so this gear
	// can never bypass a recovery-gate closure.
	var outageServed bool
	if r.URSMv2 != nil && r.URSMv2.Mode() == ursmv2api.ModeAuthoritative {
		seeds := make([]ursmv2.CandidateSeed, 0, len(candidates))
		for _, c := range candidates {
			seeds = append(seeds, ursmv2.CandidateSeed{
				ProviderID:   c.ProviderID,
				CredentialID: c.CredentialID,
				RawModel:     c.BindingRawModel(),
				Canonical:    firstNonEmpty(c.StandardizedName, canonical),
				TenantID:     tenantID,
				PriceIn:      derefPrice(c.PriceInPer1M),
				PriceOut:     derefPrice(c.PriceOutPer1M),
				BillingMode:  c.BillingMode,
				Trust:        0,
				BaseURLMs:    c.P50LatencyMs,
			})
		}
		filteredByViews := func(views []ursmv2api.NodeView) []provider.Candidate {
			allow := make(map[string]bool, len(views))
			for _, v := range views {
				if v.Available {
					allow[seedLookupKey(v.ProviderID, v.CredentialID, v.RawModel)] = true
				}
			}
			filtered := make([]provider.Candidate, 0, len(candidates))
			for i, c := range candidates {
				// (2026-12-20 G4 半开兜底修复) 半开候选 DB 判为不可路由 ⇒ 运行态视图必判不可用；
				// 在 Router 层豁免它，否则到不了 executor 的 dispatchCandidateAllowed。
				if allow[seedLookupKey(seeds[i].ProviderID, c.CredentialID, c.BindingRawModel())] || c.HalfOpen ||
					(probePin != nil && c.CredentialID == *probePin) {
					filtered = append(filtered, c)
				}
			}
			return filtered
		}

		if readySnapshot != nil && *readySnapshot {
			// Use the S-3 variant so the inner NodeMirror source is
			// recorded into the shared counter. The returned enum is
			// intentionally not consulted here — the router records the
			// OUTER label, not the inner one. Bounded retry for transient
			// read failures (2026-12-22 full #3 root fix).
			views, err := r.filterAndScoreURSMV2Authoritative(requestCtx, seeds, *readySnapshot, requestID, canonical)
			if err != nil {
				slog.Warn("router: URSM v2 FilterAndScore failed, rejecting authoritative route",
					"error", err,
					"seed_count", len(seeds),
					"mode", r.URSMv2.Mode(),
				)
				if kept := r.tryURSMOutageFallback(requestCtx, candidates, seeds, probePin); len(kept) > 0 {
					candidates = kept
					outageServed = true
					recordOuterSource(statesource.StateSourceOutageMirror)
				} else {
					recordOuterSource(statesource.StateSourceFallback)
					return nil
				}
			} else {
				recordOuterSource(statesource.StateSourceAuthoritative)
				if r.outageFallbackActive.CompareAndSwap(true, false) {
					slog.Info("router: URSM v2 outage fallback disengaged (authoritative read path healthy again)")
				}
				candidates = filteredByViews(views)
				if len(candidates) == 0 {
					// 2026-09-28 vapeur 轮：authoritative 视图全拒且此处原为静默
					// return nil，executor 只剩 "availability_check_failed:N" 的
					// 推断值（UnavailableReason 为空时该字符串是兜底推断），
					// vapeur 探红事故从请求日志完全无法归因。补一条带视图样本
					// 的 WARN：下一轮 no-candidates 突发可从单行日志区分
					// "FilterAndScore 没回视图（无覆盖）"还是"视图显式红"。
					var viewSample []string
					for i, v := range views {
						if i >= 5 {
							break
						}
						viewSample = append(viewSample, fmt.Sprintf("prov=%d cred=%d model=%s avail=%v", v.ProviderID, v.CredentialID, v.RawModel, v.Available))
					}
					slog.Warn("router: URSM v2 authoritative view filtered out every candidate",
						"request_id", requestID,
						"model", canonical,
						"input_candidates", len(seeds),
						"views_returned", len(views),
						"view_sample", viewSample,
					)
					return nil
				}
			}
		} else {
			// Strict authoritative mode never substitutes DB-only or legacy state
			// while the recovery gate is closed. A route may resume only after v2
			// coverage has been revalidated and the gate has reopened.
			//
			// 2026-09-04 availability exception: when the Ready read failed
			// because Redis itself is unreachable (as opposed to the gate being
			// deliberately closed), the outage gear may serve read-only routing
			// from the node mirror, bounded by URSM_V2_OUTAGE_GRACE_SECONDS.
			if kept := r.tryURSMOutageFallback(requestCtx, candidates, seeds, probePin); len(kept) > 0 {
				candidates = kept
				outageServed = true
				recordOuterSource(statesource.StateSourceOutageMirror)
			} else {
				recordOuterSource(statesource.StateSourceFallback)
				return nil
			}
		}
	}

	// 2026-07-24 Phase 2.3: 应用压力惩罚（feature flag 控制）
	// 在 URSM v2 过滤之后，根据 FpSlots/Limiter 压力调整权重
	// 注意：完整调用在 stateBackend 定义之后（见下方）

	// 2026-07-24 Phase 1: 使用统一的状态后端接口，消除散落的条件判断。
	// 一次性决定使用 URSM v2 / StateManager / DB-only 哪套系统。
	ctx, cancel := context.WithTimeout(requestCtx, 50*time.Millisecond)
	defer cancel()
	var stateBackend StateBackend
	if outageServed {
		// Outage gear: candidates were already availability-filtered by the
		// node mirror above; selectStateBackendWithReady would return the
		// rejecting backend because the ready snapshot is false against a
		// dead Redis.
		stateBackend = &OutageMirrorStateBackend{}
	} else {
		stateBackend = selectStateBackendWithReady(r.URSMv2, r.StateManager, ctx, readySnapshot)
	}
	available := stateBackend.FilterAvailable(ctx, candidates)

	// Probe-pin rescue: a pinned self-check probe must survive runtime
	// availability filtering (see PlanCandidatesPinned). Rescue from the
	// pre-filter candidate list so the len(available)==0 early return below
	// cannot starve the probe of its only candidate.
	if probePin != nil {
		available = rescuePinnedCandidate(candidates, available, *probePin)
	}

	// 2026-07-25 Phase 2.4: 标记 Feature flag 状态（供外部观察）
	SetPressureAwareRoutingEnabled(r.PressureAwareEnabled)

	// 2026-07-24 Phase 2.3: 应用压力惩罚（在 StateBackend 过滤之后）
	// 此时可用候选已经确定，对它们应用压力惩罚
	if r.PressureAwareEnabled && len(available) > 0 {
		pressureCtx, pressureCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		r.applyPressurePenalty(pressureCtx, available, stateBackend.Name())
		pressureCancel()
	}

	if len(available) == 0 {
		// Build a per-reason breakdown so the next "all providers failed at
		// the same time" outage can be root-caused from this log line alone.
		//
		// 2026-07-13 fix: also query StateManager for each candidate's
		// in-memory rejection reason (e.g. cooling/transient). Previously
		// only `c.UnavailableReason()` was consulted, but candidates filtered
		// by the state manager have an empty UnavailableReason() and were
		// logged as `unknown`. We now surface the actual StateManager reason
		// so operators can see *why* the candidate was rejected without
		// having to correlate with credential_state_log separately.
		reasonCounts := make(map[string]int, 8)
		var sampleReasons []string
		queryCtx, queryCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer queryCancel()
		for _, c := range candidates {
			reason := c.UnavailableReason()
			// 2026-08-02 (spec §10 Step 5 C-1): authoritative 模式下
			// StateManager 必须零调用。当前靠 URSMv2Backend no-op +
			// PlanCandidates 早期过滤保证"不可达"，此处补显式 guard，
			// 避免任何未来重构意外触发 StateManager 读路径。
			if reason == "" && !stateBackend.IsAuthoritative() && r.StateManager != nil && r.StateManager.Enabled() {
				if _, smReason := r.StateManager.IsAvailable(queryCtx, c.CredentialID, c.RawModel); smReason != "" {
					reason = "state:" + smReason
				}
			}
			if reason == "" {
				reason = "unknown"
			}
			reasonCounts[reason]++
			if len(sampleReasons) < 5 {
				sampleReasons = append(sampleReasons, fmt.Sprintf(
					"cred=%d prov=%d reason=%s", c.CredentialID, c.ProviderID, reason,
				))
			}
		}

		if stateBackend.IsAuthoritative() {
			slog.Warn("router: authoritative URSM v2 rejected all candidates", "total", len(candidates), "reasons", reasonCounts)
			return nil
		}
		if len(candidates) <= 2 {
			degradedCandidates := r.tryDegradedMode(queryCtx, candidates)
			if len(degradedCandidates) > 0 {
				slog.Warn("router: degraded mode activated, using transiently unavailable candidates",
					"total_candidates", len(candidates),
					"degraded_count", len(degradedCandidates),
					"reasons", reasonCounts,
					"state_backend", stateBackend.Name(),
					"degraded_override", true,
					"route_override", "degraded_override",
					"fallback_reason", "transient_unavailable",
					"effective_route_status", "degraded",
				)
				return degradedCandidates
			}
		}

		slog.Warn("router: all candidates unavailable",
			"total", len(candidates),
			"reasons", reasonCounts,
			"sample", sampleReasons,
		)
		return nil
	}

	// 2026-07-24 Phase 1: 仅在非 authoritative 模式下执行 FpSlots 健康检查。
	// URSM v2 authoritative 已包含冷却期和健康状态判断，无需重复过滤。
	if !stateBackend.IsAuthoritative() {
		available = r.filterHealthyNodes(available)
		if probePin != nil {
			available = rescuePinnedCandidate(candidates, available, *probePin)
		}

		// 2026-08-23 (hzx-2 audit): all-candidates-cooling fallback.
		//
		// When filterHealthyNodes removes every candidate (typical when a
		// pool-wide outage tripped every node's Disabled=true), the original
		// code returned nil and the request got 503. Periodic-quota nodes
		// like hzx-2 would never recover because they couldn't even get a
		// single request through to validate the upstream.
		//
		// We relax only in the non-authoritative path (URSM v2 authoritative
		// still gates on its single source of truth) and only when there is
		// no probePin (the probe-pin path is a strict, intentional
		// override). The fallback picks the candidate with the smallest
		// DisabledUntil so the "freshest" cooldown goes first. A future
		// real request through that candidate triggers the Lua cooldown-
		// expired + success branch and the natural recovery resumes.
		if len(available) == 0 && probePin == nil && r.FpSlots != nil {
			fallback := r.chooseLeastCooledCandidate(candidates)
			if fallback != nil {
				slog.Warn("router: all candidates in cooldown, falling back to least-cooled",
					"request_id", requestID,
					"credential_id", fallback.CredentialID,
					"model", fallback.RawModel,
					"provider_id", fallback.ProviderID,
					"cooling_fallback", true,
					"degraded_override", true,
					"route_override", "cooling_fallback",
					"fallback_reason", "all_candidates_cooling",
					"effective_route_status", "degraded",
				)
				met.RoutingCoolingFallbackTotal.WithLabelValues("all_unusable").Inc()
				available = []provider.Candidate{*fallback}
			}
		}
	}

	// Round 1: token_plan / code_plan / agent_plan / free — always before PAYG.
	// Round 2: token (按量). Executor skips saturated round-1 creds and falls through.
	available = r.attachRecentPriority(available)
	round1, round2 := splitByBillingRound(available)
	// 2026-09-19: 触发 sticky 会话滑窗的跨实例快照刷新（TTL 节流 + 单飞，
	// 纯内存模式 no-op）。放在可用性过滤之后，只刷新真正会参与评分的凭据。
	if r.StickyLoad != nil && len(available) > 0 {
		ids := make([]int, 0, len(available))
		for _, c := range available {
			ids = append(ids, c.CredentialID)
		}
		r.StickyLoad.Refresh(ids)
	}
	// R48 §4 B 方案：取一次 Snapshot(ids) 整批快照，calculateLoadScore
	// 直接读 stratIn.StickySnapshot 替代每候选 Info()×2 的写锁争用。
	// 空 available 时 skip；老 StickyLoad 实现缺 Snapshot 方法时也 skip
	// （type assertion 失败自动 nil，calculateLoadScore 回退 Info()）。
	var stickySnapshot map[int]StickyLoadInfo
	if r.StickyLoad != nil && len(available) > 0 {
		ids := make([]int, 0, len(available))
		for _, c := range available {
			ids = append(ids, c.CredentialID)
		}
		stickySnapshot = r.StickyLoad.Snapshot(ids)
	}
	stratIn := StrategyInput{
		Policy:           policy,
		EgressPreference: egressPreference,
		TenantID:         tenantID,
		Canonical:        canonical,
		RequestID:        requestID,
		LoadScoreWeights: r.LoadScoreWeights,
		StickySnapshot:   stickySnapshot,
		// P1-A (2026-10-28 两层路由审计 G3)：离群是【池】的属性 —— 池统计在
		// filterHealthyNodes 之后的完整候选集上算一次（这里），随上下文下发。
		// 池太浅（合格样本 <3）时 ComputeSuccessRatePoolStats 返回 nil ⇒
		// calculateLoadScore 的离群惩罚恒 0，行为与未接线逐字节一致。
		SuccessRatePoolStats: ComputeSuccessRatePoolStats(available),
		// ★ 2026-10-31 12h 审计轮 P2-2：候选总数上限在**请求边界**读一次
		//   （settings 读 settings_kv ⇒ 一次无缓存 SELECT）⇒ 下发给 planByTier。
		//   ★ 此前它在 planByTier 内部读 ⇒ 一请求读 1~2 次，且让 planByTier
		//   ★ 变成会做 I/O 的函数。★ 形状与 SuccessRatePoolStats 完全一致。
		//   ★ 0 = 未配置 ⇒ planByTier 回退到自带读数 ⇒ 行为与接线前一致。
		MaxCandidates: settings.RoutingMaxCandidates(),
	}
	// P1-C-② shadow (audit 2026-10-28 §4): count what the proposed
	// unknown-price→pool-median policy WOULD do, per request, without
	// changing any score. Median over priced Round-2 candidates (USD after
	// the FX fold — reuse calculateCostPenalty's normalization so the shadow
	// reads the same ruler as the live penalty).
	observeUnknownPricePool(available)
	ordered := r.planByTier(requestCtx, round1, policy, stratIn)
	if len(round2) > 0 {
		ordered = append(ordered, r.planByTier(requestCtx, round2, policy, stratIn)...)
	}

	// Note (2026-07-07 audit): an earlier "session-aware" rotation
	// of the full `ordered` slice lived here. It was added in cf65803f to spread
	// new-session traffic when loadScore values tie, but it rotated ACROSS tiers
	// — which violates tier priority semantics (a tier-3 candidate could be
	// tried before a tier-1 candidate). Per-tier weighted selection is performed
	// inside planByTier, so cross-tier rotation remains unnecessary and harmful.

	if stickyCredentialID != nil {
		ordered = prioritizeSticky(ordered, *stickyCredentialID)
	}

	if len(egressPreference) > 0 {
		ordered = applyProtocolAffinity(ordered, egressPreference)
	}

	if r.URSMv2 != nil && (r.URSMv2.Mode() == ursmv2api.ModeShadow || r.URSMv2.Mode() == ursmv2api.ModeCanary) {
		shadowLegacy = append([]provider.Candidate(nil), ordered...)
		shadowLegacySet = true
	}

	if r.URSMv2 != nil && r.URSMv2.Mode() == ursmv2api.ModeCanary && (r.URSMv2.StrictCanary() || r.URSMv2.ShouldUseV2(tenantID, canonical, requestID)) {
		if r.URSMv2.StrictCanary() {
			scoped, legacy := splitStrictCanaryCandidates(r.URSMv2, tenantID, ordered)
			if len(scoped) > 0 {
				v2Ordered := r.planWithURSMv2Context(scoped, requestCtx, tenantID, canonical, requestID, readySnapshot != nil && *readySnapshot)
				if probePin != nil {
					v2Ordered = rescuePinnedCandidate(scoped, v2Ordered, *probePin)
				}
				ordered = append(v2Ordered, legacy...)
				if len(v2Ordered) > 0 {
					recordOuterSource(statesource.StateSourceCanary)
				} else {
					recordOuterSource(statesource.StateSourceFallback)
				}
			}
		} else if v2Ordered := r.planWithURSMv2Context(ordered, requestCtx, tenantID, canonical, requestID, readySnapshot != nil && *readySnapshot); v2Ordered != nil {
			ordered = v2Ordered
			recordOuterSource(statesource.StateSourceCanary)
		} else {
			// Canary is allowed to retain the legacy ordering on a v2 read
			// failure, but that degraded decision must be visible to the
			// promotion gate rather than counted as a successful canary route.
			recordOuterSource(statesource.StateSourceFallback)
		}
	}

	// S-3: if we got here without recording an outer source, the
	// request did not consult v2 (off / shadow / canary-but-rolled-
	// out / v2 manager nil). Record Off so the per-request metric
	// surface stays closed.
	if !outerSourceRecorded {
		recordOuterSource(statesource.StateSourceOff)
	}

	// Priority routing observability: classify the first-attempt candidate
	// after every reordering pass (tier/billing, sticky, affinity, canary)
	// has settled. ordered[0] is what the executor will try first, so this
	// is the point where "did the priority bucket actually absorb traffic"
	// becomes measurable. Only recorded when the feature flag is on so the
	// no_priority_candidates baseline doesn't mask flag-off deployments.
	if r.PriorityRoutingEnabled && len(ordered) > 0 {
		met.RoutingPriorityCandidatesSelectedTotal.WithLabelValues(classifyPrioritySelection(ordered)).Inc()
	}

	return ordered
}

// tryURSMOutageFallback attempts the URSM v2 Redis-outage availability gear
// (2026-09-04). It returns the availability-filtered candidate list, or nil
// when the gear cannot serve — disabled via URSM_V2_OUTAGE_GRACE_SECONDS=0,
// Redis actually reachable (deliberate gate closure / recovery race — the
// Manager PING refuses, so this gear can never bypass the recovery gate),
// or the node mirror holds no entries inside the outage window. The caller
// falls back to its normal rejection path in that case.
func (r *Router) tryURSMOutageFallback(
	ctx context.Context,
	candidates []provider.Candidate,
	seeds []ursmv2.CandidateSeed,
	probePin *int,
) []provider.Candidate {
	views, err := r.URSMv2.FilterAndScoreOutageFallback(ctx, seeds)
	if err != nil {
		return nil
	}
	allow := make(map[string]bool, len(views))
	for _, v := range views {
		if v.Available {
			allow[seedLookupKey(v.ProviderID, v.CredentialID, v.RawModel)] = true
		}
	}
	filtered := make([]provider.Candidate, 0, len(candidates))
	for i, c := range candidates {
		// (2026-12-20 G4 半开兜底修复) 半开候选 DB 判为不可路由 ⇒ 运行态视图必判不可用；
		// 在 Router 层豁免它，否则到不了 executor 的 dispatchCandidateAllowed。
		if allow[seedLookupKey(seeds[i].ProviderID, c.CredentialID, c.BindingRawModel())] || c.HalfOpen ||
			(probePin != nil && c.CredentialID == *probePin) {
			filtered = append(filtered, c)
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	if r.outageFallbackActive.CompareAndSwap(false, true) {
		slog.Warn("router: URSM v2 outage fallback ENGAGED — serving read-only routing from the node mirror while Redis is unreachable",
			"candidates", len(candidates),
			"kept", len(filtered),
			"hint", "window bounded by URSM_V2_OUTAGE_GRACE_SECONDS; routing state is frozen at the outage moment",
		)
	}
	return filtered
}

// classifyPrioritySelection maps the final ordered candidate list to the
// outcome label of llmgw_routing_priority_candidates_selected_total:
// priority_only (first attempt is priority-eligible),
// spillover_to_non_priority (priority candidates exist but a standard
// candidate is attempted first), or no_priority_candidates (baseline).
func classifyPrioritySelection(ordered []provider.Candidate) string {
	if len(ordered) == 0 {
		return "no_priority_candidates"
	}
	if isPriorityBucketEligible(ordered[0]) {
		return "priority_only"
	}
	for _, c := range ordered {
		if isPriorityBucketEligible(c) {
			return "spillover_to_non_priority"
		}
	}
	return "no_priority_candidates"
}

func (r *Router) enqueueURSMv2Shadow(candidates, legacyOrder []provider.Candidate, tenant, canonical, requestID string) {
	if r.URSMv2 == nil {
		return
	}
	if !r.URSMv2.ShouldSampleShadow(tenant, canonical, requestID) {
		shadow.Record(shadow.OutcomeSampledOut)
		shadow.RecordEnqueueResult("sampled_out")
		return
	}

	seeds := make([]ursmv2.CandidateSeed, 0, len(candidates))
	for _, c := range candidates {
		seeds = append(seeds, candidateSeed(c, tenant, canonical))
	}
	legacyIDs := make([]string, 0, len(legacyOrder))
	for _, c := range legacyOrder {
		legacyIDs = append(legacyIDs, seedLookupKey(c.ProviderID, c.CredentialID, c.RawModel))
	}
	task := ursmShadowTask{
		manager: r.URSMv2, seeds: seeds, legacyIDs: legacyIDs,
		tenant: tenant, canonical: canonical, requestID: requestID,
	}
	worker := r.getOrStartShadowWorker()
	switch {
	case worker == nil:
		// 2026-08-31 (P2-3): distinguish worker-stopped from queue-full so
		// the operator can alert on production-load back-pressure without
		// being distracted by clean shutdowns.
		shadow.Record(shadow.OutcomeDropped)
		shadow.RecordEnqueueResult("worker_stopped")
	case !worker.enqueue(task):
		// Queue at capacity (128). This is the silently-dropped path the
		// audit flagged: under production load a saturated shadow queue
		// skews the comparison set, so we surface it as a labelled metric
		// in addition to the legacy OutcomeDropped aggregation.
		shadow.Record(shadow.OutcomeDropped)
		shadow.RecordEnqueueResult("queue_full")
		slog.Warn("ursm v2 shadow queue full; dropping observation",
			"tenant", tenant, "canonical", canonical, "request_id", requestID,
			"queue_capacity", ursmShadowQueueSize)
	default:
		shadow.RecordEnqueueResult("enqueued")
	}
}

func (r *Router) getOrStartShadowWorker() *ursmShadowWorker {
	if r == nil {
		return nil
	}
	r.shadowMu.Lock()
	defer r.shadowMu.Unlock()
	if r.shadowStopped {
		return nil
	}
	if r.shadowWorker == nil {
		r.shadowWorker = newURSMShadowWorker(ursmShadowQueueSize, nil)
	}
	return r.shadowWorker
}

// StopShadowWorker stops shadow observation and discards queued work. It is
// idempotent and primarily exists so tests and explicit application shutdowns
// can bound the worker lifecycle.
func (r *Router) StopShadowWorker() {
	if r == nil {
		return
	}
	r.shadowMu.Lock()
	r.shadowStopped = true
	worker := r.shadowWorker
	r.shadowWorker = nil
	r.shadowMu.Unlock()
	worker.stopAndWait()
}

func splitStrictCanaryCandidates(manager *ursmv2.Manager, tenant string, candidates []provider.Candidate) (scoped, legacy []provider.Candidate) {
	if manager == nil || !manager.StrictCanary() {
		return candidates, nil
	}
	for _, candidate := range candidates {
		if manager.AllowsIdentity(tenant, candidate.CredentialID, candidate.BindingRawModel()) {
			scoped = append(scoped, candidate)
		} else {
			legacy = append(legacy, candidate)
		}
	}
	return scoped, legacy
}

func candidateSeed(c provider.Candidate, tenant, canonical string) ursmv2.CandidateSeed {
	return ursmv2.CandidateSeed{
		ProviderID: c.ProviderID, CredentialID: c.CredentialID, RawModel: c.BindingRawModel(),
		Canonical: firstNonEmpty(c.StandardizedName, canonical), TenantID: tenant,
		PriceIn: derefPrice(c.PriceInPer1M), PriceOut: derefPrice(c.PriceOutPer1M),
		BillingMode: c.BillingMode, BaseURLMs: c.P50LatencyMs, DynamicPriority: c.DynamicPriority,
	}
}

func observeURSMv2Shadow(task ursmShadowTask) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	ready, err := task.manager.ReadyWithError(ctx)
	if err != nil {
		shadow.Record(shadow.OutcomeError)
		return
	}
	if !ready {
		shadow.Record(shadow.OutcomeNotReady)
		return
	}

	v2Ordered, err := task.manager.PlanReadyObserved(ctx, task.seeds, task.tenant, task.canonical, true)
	if err != nil {
		shadow.Record(shadow.OutcomeError)
		return
	}

	v2IDs := make([]string, 0, len(v2Ordered))
	for _, seed := range v2Ordered {
		v2IDs = append(v2IDs, seedLookupKey(seed.ProviderID, seed.CredentialID, seed.RawModel))
	}
	diff := shadow.Compute(task.requestID, task.tenant, task.canonical, task.legacyIDs, v2IDs)
	outcome := diff.Outcome()
	shadow.Record(outcome)
	if diff.HasTop1Mismatch() {
		shadow.Record(shadow.OutcomeTop1Mismatch)
	}
	if outcome != shadow.OutcomeIdentical {
		slog.Debug("ursm.v2: shadow routing diff",
			"request_id", task.requestID,
			"tenant_id", task.tenant,
			"canonical_model", task.canonical,
			"type", outcome,
			"legacy_order", task.legacyIDs,
			"v2_order", v2IDs,
		)
	}
}

// planWithURSMv2Context is the request-aware variant used by canary routing.
// It uses PlanReadyWithSource so the inner NodeMirror source
// (hit/miss/stale/fallback) is auto-recorded by the manager (same
// contract as the authoritative path). The router records the outer
// Canary label separately — the S-3 spec §8.2 invariant requires
// both inner and outer to be observable.
func (r *Router) planWithURSMv2Context(fallback []provider.Candidate, requestCtx context.Context, tenant, canonical, requestID string, ready bool) []provider.Candidate {
	if r.URSMv2 == nil || len(fallback) == 0 {
		return nil
	}
	seeds := make([]ursmv2.CandidateSeed, 0, len(fallback))
	lookup := make(map[string]provider.Candidate, len(fallback))
	for _, c := range fallback {
		key := seedLookupKey(c.ProviderID, c.CredentialID, c.BindingRawModel())
		lookup[key] = c
		seeds = append(seeds, candidateSeed(c, tenant, canonical))
	}
	ctx, cancel := context.WithTimeout(requestCtx, 50*time.Millisecond)
	defer cancel()
	// Use PlanReadyWithSource so the inner NodeMirror source is
	// recorded via the manager's FilterAndScoreReadyWithSource path.
	// The error path falls back to the existing ordered slice in the
	// caller; the inner source for the error case is empty (the
	// outer router records StateSourceFallback).
	ordered, _, err := r.URSMv2.PlanReadyWithSource(ctx, seeds, tenant, canonical, ready)
	if err != nil {
		return nil
	}
	if len(ordered) == 0 {
		return nil
	}
	out := make([]provider.Candidate, 0, len(ordered))
	for _, s := range ordered {
		if c, ok := lookup[seedLookupKey(s.ProviderID, s.CredentialID, s.RawModel)]; ok {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// returns nil when v2 declines (off mode, not ready, FilterAndScore error,
// empty result) so the caller falls back to the existing ordered slice.
//
// The v2 manager operates on []CandidateSeed, not []provider.Candidate, so
// the router builds the seed list from the *post-filter* candidates (so we
// preserve the legacy availability/health filters that already ran above)
// and then maps the v2-ordered seeds back to the upstream provider.Candidate
// via a (CredentialID, RawModel) lookup.
//
// 2026-07-21, URSM v2 plan T16.
func (r *Router) planWithURSMv2(fallback []provider.Candidate) []provider.Candidate {
	if r.URSMv2 == nil {
		return nil
	}
	// Build CandidateSeeds from the post-filter candidates. We re-use the
	// fallback slice as the seed source rather than the raw input, so v2 only
	// ranks candidates the legacy router considered routable.
	seeds := make([]ursmv2.CandidateSeed, 0, len(fallback))
	lookup := make(map[string]provider.Candidate, len(fallback))
	for _, c := range fallback {
		key := seedLookupKey(c.ProviderID, c.CredentialID, c.BindingRawModel())
		lookup[key] = c
		seeds = append(seeds, ursmv2.CandidateSeed{
			ProviderID:   c.ProviderID,
			CredentialID: c.CredentialID,
			RawModel:     c.BindingRawModel(),
			Canonical:    c.StandardizedName,
			TenantID:     "", // TODO(T20): plumb tenant through PlanCandidates.
			PriceIn:      derefPrice(c.PriceInPer1M),
			PriceOut:     derefPrice(c.PriceOutPer1M),
			BillingMode:  c.BillingMode,
			Trust:        0,
			BaseURLMs:    c.P50LatencyMs,
		})
	}
	if len(seeds) == 0 {
		return nil
	}

	// Bounded ctx so v2 slowness can never block the request hot path.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	ordered := r.URSMv2.Plan(ctx, seeds, "", "")
	if len(ordered) == 0 {
		return nil
	}

	out := make([]provider.Candidate, 0, len(ordered))
	for _, s := range ordered {
		key := seedLookupKey(s.ProviderID, s.CredentialID, s.RawModel)
		c, ok := lookup[key]
		if !ok {
			continue
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		// v2 returned seeds we couldn't map back; treat as no-op so the
		// existing fallback slice stays in use.
		return nil
	}
	return out
}

func seedLookupKey(providerID, credentialID int, rawModel string) string {
	return strconv.Itoa(providerID) + "|" + strconv.Itoa(credentialID) + "|" + rawModel
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func derefPrice(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

// deduplicateCandidates keeps one route slot per provider/credential/model.
// Repeated binding rows must not amplify one upstream failure into multiple
// attempts against the same credential or consume its slots repeatedly.
func deduplicateCandidates(candidates []provider.Candidate) []provider.Candidate {
	seen := make(map[string]struct{}, len(candidates))
	result := make([]provider.Candidate, 0, len(candidates))
	for _, candidate := range candidates {
		key := fmt.Sprintf("%d:%d:%s", candidate.ProviderID, candidate.CredentialID, strings.ToLower(candidate.RawModel))
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, candidate)
	}
	return result
}

// planWithURSM 已删除 2026-07-26 (URSM v1→v2 统一)
// v1 入口 (r.URSM) 在 main.go 中从未 wire，运行时恒为 nil，该函数为死代码。
//
// planLegacy 已删除 2026-09-05（round2 审计 C 轴清理清单）：
// 唯一调用方 planWithURSM 删除后 planLegacy 一直为 deprecated 占位，全仓零引用。

func splitByBillingRound(cands []provider.Candidate) (round1, round2 []provider.Candidate) {
	for _, c := range cands {
		if provider.IsPreferredPlanBilling(c.BillingMode) {
			round1 = append(round1, c)
		} else {
			round2 = append(round2, c)
		}
	}
	return round1, round2
}

func (r *Router) planByTier(ctx context.Context, candidates []provider.Candidate, policy *provider.Policy, stratIn StrategyInput) []provider.Candidate {
	if len(candidates) == 0 {
		return nil
	}

	byTier := make(map[int][]provider.Candidate)
	for _, c := range candidates {
		byTier[c.Tier] = append(byTier[c.Tier], c)
	}

	tiersUsed := 0
	var ordered []provider.Candidate
	for _, tier := range tierOrder {
		bucket := byTier[tier]
		if len(bucket) == 0 {
			continue
		}

		// Load-aware P2C ordering. (The Thompson-Sampling Bandit branch was
		// removed 2026-09-19: Router.Bandit was never wired in production —
		// always nil since main.go disabled the block — so the dead branch
		// and its dedicated test file were deleted together.)
		// Only a fully ranked tier opts out of P2C and the first-hop lottery.
		ranked := true
		for _, c := range bucket {
			if c.OmniFreeRank <= 0 {
				ranked = false
				break
			}
		}
		sorted := bucket
		if ranked {
			sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].OmniFreeRank < sorted[j].OmniFreeRank })
		} else {
			sorted = p2cOrder(bucket, r)
		}

		// Two-layer priority routing (2026-09-19): partition the P2C order
		// into 优先层（flag + ok quota + headroom）→ 常规层（标准节点）→
		// 兜底层（已满的优先节点）。Within-layer P2C order is preserved, so
		// priority nodes balance among themselves; the standard layer serves
		// traffic only when the priority layer is fully saturated; saturated
		// priority nodes stay available as the last failover resort.
		// lottoLen bounds the first-hop lottery to the serving segment.
		lottoLen := len(sorted)
		if r.PriorityRoutingEnabled {
			sorted, lottoLen = partitionBySelectionLayer(sorted, r)
		} else {
			// 2026-12-21（余额归一化路由）：未启用两层优先级时也把归一化
			// 耗尽的候选沉到尾部并移出首跳抽签，避免首跳撞已耗尽凭据。
			sorted, lottoLen = sinkExhaustedCandidates(sorted, lottoLen)
		}

		// 2026-10-31 B1（magpie 四域对比刷新轮 §五 B1 满槽候选预跳）：
		// LiveLoad 已满的候选沉到列表尾部（不丢弃——还是合法的 failover 候选），
		// 省掉「派发给满槽凭据 → governor 等 5s 超时 → 烧一个 attempt」的
		// 注定失败。信号实时（Router.LiveLoad），两层优先级分区之后跑：分区
		// 是「层间」语义，本步是「层内」微调，相对顺序逐元素保持（stable）。
		// 无 LiveLoad / 无满槽信号时零变化（fail-open，与既有评分同款）。
		// lottoLen 随沉底收缩（首跳抽签不许抽到满槽者）。
		if r.LiveLoad != nil {
			sorted, lottoLen = sinkSaturatedCandidates(sorted, lottoLen, r)
		}

		// 2026-10-31 B2（magpie 四域对比刷新轮 §五 B2「429 沉底排序」）：
		// 近期被 429（SinkTTL 窗内）的候选沉到未被限流者之后，先沉者在前。
		// 与 A2 的分工：冷却升级管「摘出一段时间」，sink 管「回来时的顺序」
		// ——没有它，冷却一过凭据带着与从未失败者相同的分数回队首又撞 429。
		// nil = 未接线 ⇒ 逐元素零变化。排在 B1 之后（先按实时满槽沉底，
		// 再按近期 429 沉底——两个信号独立，读数都 fail-open）。
		if r.RateSink != nil {
			sorted = r.applyRateSinkOrder(ctx, sorted)
		}

		// GW-03: shadow strategy diff（仅观测，不改顺序）。
		// 在 weighted selection 之前对比 ShadowStrategy 首选 vs 实际首选。
		if r.ShadowStrategy != nil {
			r.scoreWithShadow(ctx, bucket, sorted, stratIn)
		}

		// Weight controls the first attempt. Remaining candidates retain the
		// health-aware order produced above for failover.
		if !ranked && len(sorted) > 1 {
			counter := r.nextWeightCounter(sorted)
			// 2026-09-19 sticky-session load balancing: 首跳抽签份额按三新
			// 惩罚折算——sticky 会话多/刚被请求/余额低的节点份额缩小
			//（floor 0.1，绝不归零，硬隔离仍由冷却过滤负责）。未接线
			// tracker 或无变化时返回 nil，走纯 Weight 原路径。2026-09-19
			// 成本感知轮把计划额度惩罚折入同一公式。
			lottery := firstHopLotteryWeights(sorted, r)
			// Layer gate: the weighted lottery must stay inside the serving
			// segment (priority layer when it has headroom, else the standard
			// layer), otherwise a high-weight lower-priority candidate gets
			// promoted to index 0 and receives the first attempt early.
			if r.PriorityRoutingEnabled && lottoLen > 0 && lottoLen < len(sorted) {
				promoted := promoteWeightedCandidateWithWeights(sorted[:lottoLen], counter, headSliceOrNil(lottery, lottoLen))
				merged := make([]provider.Candidate, 0, len(sorted))
				merged = append(merged, promoted...)
				merged = append(merged, sorted[lottoLen:]...)
				sorted = merged
			} else {
				sorted = promoteWeightedCandidateWithWeights(sorted, counter, lottery)
			}
		}

		ordered = append(ordered, sorted...)
		tiersUsed++
		if tiersUsed >= policy.TierFallbackMax {
			break
		}
	}

	// 2026-10-30 magpie 对比轮（docs/research/2026-10-30-*.md §四 P0-1）：
	// 候选总数上限走 routing.max_candidates 热加载（默认仍 12，clamp [4,48]）。
	// 大凭据池场景可调大铺开、坏凭据场景调小收紧费用放大面；未配置时与
	// 旧硬编码逐字节同值。
	//
	// ★ 2026-10-31 12h 审计轮 P2-2：★ 优先用**请求边界读好的**值
	//   （stratIn.MaxCandidates，planCandidates 读一次）⇒ ★ 本函数保持纯函数
	//   （不再自己做 settings DB 往返）⇒ ★ 每请求少 1~2 次无缓存 SELECT。
	//   ★ 0 = 调用方没接线 ⇒ 回退到自带的热加载读数（既有测试调用面不变）。
	maxTotal := stratIn.MaxCandidates
	if maxTotal <= 0 {
		maxTotal = settings.RoutingMaxCandidates()
	}
	if maxTotal <= 0 {
		maxTotal = 12
	}
	if len(ordered) > maxTotal {
		ordered = ordered[:maxTotal]
	}
	return ordered
}

// weightCounterSoftCap (audit 2026-09-14 R28 #22b) bounds the weightCounters
// map: past this many cumulative counter allocations the map is swapped for a
// fresh one (weighted round-robin phase restarts at 0 — diagnostic/phase-only
// state, no correctness impact). Var (not const) so tests can pin the
// rotation with a tiny cap.
var weightCounterSoftCap uint64 = 100_000

func (r *Router) nextWeightCounter(cands []provider.Candidate) uint64 {
	identities := make([]string, 0, len(cands))
	for _, c := range cands {
		identities = append(identities, fmt.Sprintf("%d:%d:%s", c.ProviderID, c.CredentialID, c.RawModel))
	}
	sort.Strings(identities)

	// Soft cap: rotate the whole map once the cumulative allocation count
	// crosses the threshold. Double-checked under the mutex so concurrent
	// callers rotate once; a racing LoadOrStore on the old map is harmless
	// (the counter only phases the weighted lottery).
	if r.weightCountersTotal.Add(1) > weightCounterSoftCap {
		r.weightCountersMu.Lock()
		if r.weightCountersTotal.Load() > weightCounterSoftCap {
			r.weightCounters = sync.Map{}
			r.weightCountersTotal.Store(0)
		}
		r.weightCountersMu.Unlock()
	}

	counter, _ := r.weightCounters.LoadOrStore(strings.Join(identities, "|"), &atomic.Uint64{})
	return counter.(*atomic.Uint64).Add(1) - 1
}

func promoteWeightedCandidate(cands []provider.Candidate, counter uint64) []provider.Candidate {
	return promoteWeightedCandidateWithWeights(cands, counter, nil)
}

func headSliceOrNil(weights []int, head int) []int {
	if weights == nil {
		return nil
	}
	return weights[:head]
}

// promoteWeightedCandidateWithWeights 与 promoteWeightedCandidate 逻辑一致，
// 但允许调用方传入与 cands 下标对齐的有效权重（effWeights）。effWeights
// 为 nil 或某元素 ≤0 时该候选回退自身 Weight——nil 路径与原实现逐行为一致。
// 2026-09-19: planByTier 用它把 sticky 会话/最近请求/余额惩罚折算进首跳
// 加权轮询的份额，权重排序键（provider:cred:model）保持不变。
func promoteWeightedCandidateWithWeights(cands []provider.Candidate, counter uint64, effWeights []int) []provider.Candidate {
	if len(cands) <= 1 {
		return cands
	}

	weightOf := func(i int, c provider.Candidate) int {
		if effWeights != nil && i < len(effWeights) && effWeights[i] > 0 {
			return effWeights[i]
		}
		return c.Weight
	}

	type weightedCandidate struct {
		cand provider.Candidate
		w    int
	}
	stable := make([]weightedCandidate, len(cands))
	for i, c := range cands {
		stable[i] = weightedCandidate{cand: c, w: weightOf(i, c)}
	}
	sort.SliceStable(stable, func(i, j int) bool {
		if stable[i].cand.ProviderID != stable[j].cand.ProviderID {
			return stable[i].cand.ProviderID < stable[j].cand.ProviderID
		}
		if stable[i].cand.CredentialID != stable[j].cand.CredentialID {
			return stable[i].cand.CredentialID < stable[j].cand.CredentialID
		}
		return stable[i].cand.RawModel < stable[j].cand.RawModel
	})

	totalWeight := 0
	for _, c := range stable {
		if c.w > 0 {
			totalWeight += c.w
		}
	}
	if totalWeight == 0 {
		return cands
	}

	position := int(counter % uint64(totalWeight))
	position = position * weightStride(totalWeight) % totalWeight
	winner := stable[0]
	for _, c := range stable {
		if c.w <= 0 {
			continue
		}
		if position < c.w {
			winner = c
			break
		}
		position -= c.w
	}

	winnerIndex := 0
	for i, c := range cands {
		if c.ProviderID == winner.cand.ProviderID && c.CredentialID == winner.cand.CredentialID && c.RawModel == winner.cand.RawModel {
			winnerIndex = i
			break
		}
	}
	if winnerIndex == 0 {
		return cands
	}

	out := append([]provider.Candidate(nil), cands...)
	copy(out[1:winnerIndex+1], out[:winnerIndex])
	out[0] = winner.cand
	return out
}

func weightStride(totalWeight int) int {
	stride := totalWeight*618/1000 + 1
	for greatestCommonDivisor(stride, totalWeight) != 1 {
		stride++
	}
	return stride
}

func greatestCommonDivisor(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func filterAvailable(cands []provider.Candidate) []provider.Candidate {
	var out []provider.Candidate
	for _, c := range cands {
		// (2026-12-20 G4 半开兜底修复) 半开候选自带 Routable=false ⇒
		// IsAvailable() 恒 false；它存在的意义就是绕过可用性门被尝试一次。
		if c.IsAvailable() || c.HalfOpen {
			out = append(out, c)
		}
	}
	return out
}

func (r *Router) filterHealthyNodes(candidates []provider.Candidate) []provider.Candidate {
	if r.FpSlots == nil || !r.FpSlots.Enabled() {
		return candidates
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	// 2026-08-15: batch MGET instead of one GET per candidate — the serial
	// loop amplified routing latency by Redis RTT × N (up to 12 candidates)
	// on the request hot path (docs/会话优化v3/29 §B1). On a batch error we
	// fail open exactly like the per-candidate error path did.
	keys := make([]credentialfpslot.NodeStateKey, len(candidates))
	for i, cand := range candidates {
		keys[i] = credentialfpslot.NodeStateKey{CredentialID: cand.CredentialID, Model: cand.RawModel}
	}
	states, err := r.FpSlots.GetNodeStatesBatch(ctx, keys)
	if err != nil {
		slog.Warn("router: batch node state read failed, failing open", "error", err)
		return candidates
	}

	healthy := make([]provider.Candidate, 0, len(candidates))
	filtered := make([]provider.Candidate, 0)
	now := time.Now()
	for i, cand := range candidates {
		state := states[i]
		// 2026-10-02 (vapeur 遗留 #3): hand the already-fetched state to the
		// executor so its durable Responses gate does not re-GET the same key.
		//
		// Attached whenever a state object came back — including candidates
		// about to be filtered out below: the unhealthy copies are dropped
		// here and never reach the executor, so the extra attachment on them
		// is dead weight, not a contract. Both branches below return the
		// candidate by value, so the pointer travels with the Candidate
		// struct through p2cOrder / promoteWinner / the retry loop into
		// executeOpenAI.
		//
		// Left nil on the two paths that must NOT claim a snapshot:
		//   · batch read error → this function returned early, states unused;
		//   · state == nil     → nothing was read for this key.
		// nil means "no snapshot" (caller re-reads), never "no verdict".
		if state != nil {
			cand.RoutedNodeState = state
		}
		if state == nil || state.IsUsable(now) || cand.HalfOpen {
			// ★ 2026-12-21（L445 轮 · G4 半开兜底补齐）：半开候选豁免健康门。
			//
			// 为什么：G4 半开兜底的语义是「候选池为空时，取最早恢复的瞬时被冷却
			// 候选，标 HalfOpen，**被尝试一次**」（provider/client.go#loadHalfOpenFallback）。
			// 但半开候选自带 Routable=false ⇒ 其 Redis NodeState 通常也带
			// DisabledUntil（它正是因为被冷却才进半开池的）⇒ state.IsUsable(now)
			// 恒 false ⇒ 这里会把它整条丢掉。
			//
			// 为什么此前没被抓住：本函数**只在 FpSlots 启用时**才过滤
			// （:1377 `if r.FpSlots == nil || !r.FpSlots.Enabled() { return candidates }`），
			// 且「全部候选被过滤」时会 fail-open（:1434）⇒ 半开候选独苗时仍能出去。
			// ⇒ **只有当同时存在一个健康的兄弟候选时**，半开候选才被静默丢掉 ——
			// 这恰恰是「单节点故障时应该尝试半开兜底」最需要它的场景。
			//
			// 与另外三处豁免同口径：d463d8dab4 给了 filteredByViews 两处
			// （authoritative 主路径 + outage 回退）、filterAvailable、LegacyStateBackend.FilterAvailable；
			// 本处是第四处漏网的过滤门。
			healthy = append(healthy, cand)
			continue
		}
		slog.Debug("router: route node filtered out",
			"credential_id", cand.CredentialID,
			"model", cand.RawModel,
			"disabled", state.Disabled,
			"failure_count", state.FailureCount,
			"consecutive_failures", state.ConsecutiveFailureStreak(now),
		)
		filtered = append(filtered, cand)
	}
	if len(healthy) == 0 && len(filtered) > 0 {
		slog.Warn("router: all route nodes filtered by health state, failing open",
			"total", len(candidates),
			"filtered", len(filtered),
		)
		return candidates
	}
	return healthy
}

// chooseLeastCooledCandidate returns the candidate whose NodeState has the
// smallest DisabledUntil (or no cooldown at all). nil when none of the
// candidates have a NodeState with DisabledUntil set.
//
// 2026-08-23 (hzx-2 audit): used by the all-candidates-cooling fallback
// to pick the "freshest" cooldown so the recovery probe lands on the node
// most likely to have recovered. Candidates with no NodeState (never seen
// in this Redis instance) are treated as DisabledUntil=0 — first in line.
func (r *Router) chooseLeastCooledCandidate(candidates []provider.Candidate) *provider.Candidate {
	if len(candidates) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	keys := make([]credentialfpslot.NodeStateKey, len(candidates))
	for i, cand := range candidates {
		keys[i] = credentialfpslot.NodeStateKey{CredentialID: cand.CredentialID, Model: cand.RawModel}
	}
	states, err := r.FpSlots.GetNodeStatesBatch(ctx, keys)
	if err != nil {
		slog.Warn("router: chooseLeastCooledCandidate node-state read failed",
			"error", err)
		// Fail-open: return the first candidate so the request still
		// has a path; the natural cooldown-expired branch in Lua will
		// re-clear Disabled if the upstream has actually recovered.
		return &candidates[0]
	}
	bestIdx := 0
	bestUntil := int64(1<<62 - 1)
	now := time.Now().Unix()
	// picked/pickedIdx track WHICH index won. They must be kept together:
	// the early-exit branches (nil state, cooldown already expired) select an
	// index that is generally NOT bestIdx, and attaching states[bestIdx] to a
	// candidate picked at another index would pair it with another node's
	// snapshot. picked is a copy, never a pointer into the caller's slice:
	// attaching RoutedNodeState must not mutate the caller's candidate list.
	var picked provider.Candidate
	pickedIdx := -1
	for i, s := range states {
		if s == nil {
			// No node state ⇒ never disabled ⇒ most eligible.
			picked, pickedIdx = candidates[i], i
			break
		}
		until := s.DisabledUntil
		if until <= now {
			picked, pickedIdx = candidates[i], i
			break
		}
		if until < bestUntil {
			bestUntil = until
			bestIdx = i
		}
	}
	if pickedIdx < 0 {
		picked, pickedIdx = candidates[bestIdx], bestIdx
	}
	// 2026-10-02 (vapeur 遗留 #3): this path already paid the same batched
	// MGET, so the executor's durable Responses gate can reuse it too.
	picked.RoutedNodeState = states[pickedIdx]
	return &picked
}

func p2cOrder(cands []provider.Candidate, r *Router) []provider.Candidate {
	if len(cands) <= 1 {
		return cands
	}

	pool := make([]provider.Candidate, len(cands))
	copy(pool, cands)
	out := make([]provider.Candidate, 0, len(pool))

	ctx := context.Background()

	for len(pool) > 0 {
		if len(pool) == 1 {
			out = append(out, pool[0])
			break
		}

		minCost := cheapestCost(pool)
		closePool := make([]provider.Candidate, 0, len(pool))
		for _, c := range pool {
			cost := blendedCost(c)
			if cost == 0 || cost <= minCost*1.10 {
				closePool = append(closePool, c)
			}
		}
		samplePool := closePool
		if len(samplePool) < 2 {
			samplePool = pool
		}

		a, b := randomPair(samplePool)
		scoreA := loadScore(a, r, ctx)
		scoreB := loadScore(b, r, ctx)
		chosen := a
		if scoreB < scoreA {
			chosen = b
		} else if scoreB == scoreA {
			// 2026-06-25: When load scores are equal, P2C previously always
			// picked 'a' (first random sample), biasing distribution 83/17.
			// 2026-08-13: extend the tie-break to be capacity-proportional so
			// failover ordering stays weighted by provider concurrency capacity
			// (Candidate.Weight). Each side wins with probability ∝ its Weight;
			// equal weights collapse to the original 50/50 anti-bias coin flip.
			chosen = pickWeightedTie(a, b)
		}

		out = append(out, chosen)
		pool = removeCandidate(pool, chosen)
	}
	return out
}

func blendedCost(c provider.Candidate) float64 {
	in := 0.0
	out := 0.0
	if c.PriceInPer1M != nil {
		in = *c.PriceInPer1M
	}
	if c.PriceOutPer1M != nil {
		out = *c.PriceOutPer1M
	}
	return in + out
}

func cheapestCost(pool []provider.Candidate) float64 {
	min := 0.0
	for _, c := range pool {
		cost := blendedCost(c)
		if cost > 0 {
			if min == 0 || cost < min {
				min = cost
			}
		}
	}
	return min
}

func loadScore(c provider.Candidate, r *Router, ctx context.Context) float64 {
	// Phase 1 改进：使用新的评分方法
	return calculateLoadScore(c, r, ctx, r.LoadScoreWeights, StrategyInput{})
}

func randomPair(pool []provider.Candidate) (provider.Candidate, provider.Candidate) {
	n := len(pool)
	i := rand.Intn(n)
	j := rand.Intn(n - 1)
	if j >= i {
		j++
	}
	return pool[i], pool[j]
}

// pickWeightedTie breaks a P2C load-score tie by capacity weight (Candidate.Weight,
// derived from the credential's concurrency capacity). Each candidate wins with
// probability proportional to its Weight, so the failover sequence remains
// capacity-proportional instead of an unweighted coin flip. Equal (or both
// unknown/zero) weights collapse to the original 50/50 anti-bias behavior, so
// homogeneous pools still distribute evenly.
func pickWeightedTie(a, b provider.Candidate) provider.Candidate {
	wa := a.Weight
	wb := b.Weight
	if wa <= 0 && wb <= 0 {
		if rand.Intn(2) == 0 {
			return b
		}
		return a
	}
	if wa <= 0 {
		wa = 1
	}
	if wb <= 0 {
		wb = 1
	}
	if rand.Float64() < float64(wa)/float64(wa+wb) {
		return a
	}
	return b
}

func removeCandidate(pool []provider.Candidate, target provider.Candidate) []provider.Candidate {
	for i, c := range pool {
		if c.CredentialID == target.CredentialID && c.ProviderID == target.ProviderID {
			return append(pool[:i], pool[i+1:]...)
		}
	}
	return pool
}

// rescuePinnedCandidate guarantees the probe-pinned credential survives a
// runtime availability filter. If the pin is already present in filtered the
// slice returns unchanged; otherwise the pinned candidate is appended (from
// pre, the pre-filter list) so a self-check probe can still reach the node it
// is explicitly testing. DB-level gates already ran before `pre` was built,
// so business-disabled credentials are NOT resurrected here.
func rescuePinnedCandidate(pre, filtered []provider.Candidate, pinID int) []provider.Candidate {
	for _, c := range filtered {
		if c.CredentialID == pinID {
			return filtered
		}
	}
	for _, c := range pre {
		if c.CredentialID == pinID {
			out := make([]provider.Candidate, 0, len(filtered)+1)
			out = append(out, filtered...)
			return append(out, c)
		}
	}
	return filtered
}

func prioritizeSticky(ordered []provider.Candidate, stickyID int) []provider.Candidate {
	var sticky, rest []provider.Candidate
	for _, c := range ordered {
		if c.CredentialID == stickyID {
			sticky = append(sticky, c)
		} else {
			rest = append(rest, c)
		}
	}
	return append(sticky, rest...)
}

func applyProtocolAffinity(ordered []provider.Candidate, pref []string) []provider.Candidate {
	if len(pref) == 0 || len(ordered) <= 1 {
		return ordered
	}
	prefIndex := make(map[string]int, len(pref))
	for i, p := range pref {
		prefIndex[p] = i
	}
	defaultRank := len(prefIndex)

	sort.SliceStable(ordered, func(i, j int) bool {
		ri := prefIndex[ordered[i].Protocol]
		if _, ok := prefIndex[ordered[i].Protocol]; !ok {
			ri = defaultRank
		}
		rj := prefIndex[ordered[j].Protocol]
		if _, ok := prefIndex[ordered[j].Protocol]; !ok {
			rj = defaultRank
		}
		if ri != rj {
			return ri < rj
		}
		// Same protocol rank: preserve the incoming order. Affinity's
		// job is to group preferred protocols first, never to re-rank
		// within a group — the earlier SuccessRate fallback silently
		// erased the priority bucket, sticky pin, weighted first
		// attempt, and tier/billing ordering in the single-protocol
		// common case (the default egress preference is one protocol).
		return false
	})
	return ordered
}

// ScoringWeights defines the weights for composite score calculation
type ScoringWeights struct {
	Price           float64 `json:"price"`
	SessionLoad     float64 `json:"session_load"`
	FailurePenalty  float64 `json:"failure_penalty"`
	DefaultPriceCNY float64 `json:"default_price_cny"`
	DefaultPriceUSD float64 `json:"default_price_usd"`
}

// DefaultScoringWeights returns the default scoring weights
func DefaultScoringWeights() ScoringWeights {
	return ScoringWeights{
		Price:           10,
		SessionLoad:     5,
		FailurePenalty:  20,
		DefaultPriceCNY: 5.0,
		DefaultPriceUSD: 5.0,
	}
}

// CalculateCompositeScore computes the composite score for a candidate
// Lower score = higher priority. Free models (cost=0) get score=0 (highest priority)
func CalculateCompositeScore(c provider.Candidate, weights ScoringWeights) float64 {
	// Free models get highest priority (score=0)
	cost := blendedCost(c)
	if cost == 0 {
		return 0
	}

	// Start with manual priority (1-99)
	score := float64(c.ManualPriority)

	// Normalize cost based on currency
	var defaultPrice float64
	if c.Currency == "CNY" {
		defaultPrice = weights.DefaultPriceCNY
	} else {
		defaultPrice = weights.DefaultPriceUSD
	}
	if defaultPrice <= 0 {
		defaultPrice = 5.0
	}
	score += (cost / defaultPrice) * weights.Price

	// Session load (0-1)
	if c.ConcurrencyLimit != nil && *c.ConcurrencyLimit > 0 {
		load := float64(c.ActiveSessions) / float64(*c.ConcurrencyLimit)
		if load > 1 {
			load = 1
		}
		score += load * weights.SessionLoad
	}

	// Failure penalty
	score += float64(c.ConsecutiveFailures) * weights.FailurePenalty

	return score
}

// isPriorityBucketEligible mirrors the SQL ORDER BY predicate
// CASE WHEN COALESCE(mo.priority, FALSE) AND COALESCE(c.quota_state,'ok')='ok'
// THEN 0 ELSE 1 END — a candidate sorts into the priority bucket only when
// its priority flag is set AND its quota_state is ok (or absent).
func isPriorityBucketEligible(c provider.Candidate) bool {
	return c.Priority && (c.QuotaState == "" || c.QuotaState == "ok")
}

// stablePartitionPriority reorders candidates so that priority-bucket
// candidates come before standard ones, preserving the relative order
// within each group. This keeps the P2C ordering intact inside each
// sub-group while lifting priority candidates to the front — the same
// semantics as the SQL ORDER BY priority bucket.
func stablePartitionPriority(cands []provider.Candidate) []provider.Candidate {
	if len(cands) <= 1 {
		return cands
	}
	prio := make([]provider.Candidate, 0, len(cands))
	rest := make([]provider.Candidate, 0, len(cands))
	for _, c := range cands {
		if isPriorityBucketEligible(c) {
			prio = append(prio, c)
		} else {
			rest = append(rest, c)
		}
	}
	return append(prio, rest...)
}

// isPriorityLayerEligible extends the SQL priority-bucket predicate with the
// two-layer saturation rule (2026-09-19): a priority candidate belongs to the
// priority LAYER only while it still has concurrency headroom. A saturated
// priority node is not dropped — it becomes the last-resort segment, after
// every healthy standard node, so the standard layer is used exactly when
// every priority node is full or gated.
func isPriorityLayerEligible(c provider.Candidate, r *Router) bool {
	return isPriorityBucketEligible(c) && !priorityNodeSaturated(c, r)
}

// priorityNodeSaturated reports whether a priority node has consumed its full
// concurrency capacity at planning time. Capacity-unknown candidates fail
// open (never saturated): without a limit there is no headroom to measure and
// the governor still enforces whatever upstream limit exists. The signal
// sources mirror calculateConcurrencyScore (LiveLoad first, Limiter fallback).
func priorityNodeSaturated(c provider.Candidate, r *Router) bool {
	if r == nil {
		return false
	}
	capacity := concurrencyCapacity(c, r)
	if capacity <= 0 {
		return false
	}
	used := liveInFlight(c, r)
	if used <= 0 && r.Limiter != nil {
		used = int64(r.Limiter.Credential(c.ProviderID, c.CredentialID).Used())
	}
	return used >= int64(capacity)
}

// partitionBySelectionLayer reorders candidates into the two-layer priority
// structure (2026-09-19, docs/design/2026-09-19-two-layer-priority-and-cost-
// routing.md §1) with a last-resort tail:
//
//	L1  优先层  — priority flag AND ok quota_state AND concurrency headroom
//	L2  常规层  — standard nodes (no flag / gated quota)
//	L3  兜底层  — saturated priority nodes, still routable as failover
//
// Relative order is preserved within each layer, so P2C load balancing keeps
// working inside the layer that serves traffic. lottoLen is the length of the
// leading segment the first-hop weighted lottery may draw from: L1 when any
// priority node has headroom, else L2 when a standard node exists, else the
// whole list. This is the routing-time counterpart of dispatch's
// ApplySoftPenalty, which re-checks governor saturation at dispatch time —
// two independent readings of the same saturation contract.
func partitionBySelectionLayer(cands []provider.Candidate, r *Router) (ordered []provider.Candidate, lottoLen int) {
	if len(cands) <= 1 || r == nil {
		return stablePartitionPriority(cands), len(cands)
	}
	l1 := make([]provider.Candidate, 0, len(cands))
	l2 := make([]provider.Candidate, 0, len(cands))
	l2Exhausted := make([]provider.Candidate, 0, len(cands))
	l3 := make([]provider.Candidate, 0, len(cands))
	for _, c := range cands {
		// 2026-12-21（余额归一化路由）：归一化耗尽（usable<=0）的候选不参与
		// 首跳——优先节点归入兜底层 L3（与满槽优先节点同层），标准节点沉到
		// 常规层尾部；仍有非耗尽候选时 lottoLen 不覆盖它们。
		exhausted := candidateBalanceExhausted(c)
		switch {
		case isPriorityLayerEligible(c, r) && !exhausted:
			l1 = append(l1, c)
		case isPriorityBucketEligible(c):
			// Priority-flagged with ok quota but saturated or balance-exhausted
			// → last resort.
			l3 = append(l3, c)
		case exhausted:
			l2Exhausted = append(l2Exhausted, c)
		default:
			l2 = append(l2, c)
		}
	}
	l2Combined := append(l2, l2Exhausted...)
	ordered = make([]provider.Candidate, 0, len(cands))
	ordered = append(ordered, l1...)
	ordered = append(ordered, l2Combined...)
	ordered = append(ordered, l3...)
	switch {
	case len(l1) > 0:
		lottoLen = len(l1)
	case len(l2) > 0:
		lottoLen = len(l1) + len(l2)
	case len(l2Exhausted) > 0:
		// Only exhausted standard candidates remain before L3 — the lottery
		// must still have somebody to draw from.
		lottoLen = len(l1) + len(l2Combined)
	default:
		lottoLen = len(ordered)
	}
	return ordered, lottoLen
}

// sinkExhaustedCandidates moves normalized-exhausted candidates to the tail
// (preserving relative order) and shrinks lottoLen so the first-hop lottery
// cannot draw them while non-exhausted candidates exist. Used when two-layer
// priority partitioning is disabled. Legacy candidates (no 1017 metadata) are
// never treated as exhausted here, keeping pre-migration behavior unchanged.
func sinkExhaustedCandidates(cands []provider.Candidate, lottoLen int) ([]provider.Candidate, int) {
	if len(cands) <= 1 {
		return cands, lottoLen
	}
	open := make([]provider.Candidate, 0, len(cands))
	sunk := make([]provider.Candidate, 0, len(cands))
	for _, c := range cands {
		if candidateBalanceExhausted(c) {
			sunk = append(sunk, c)
		} else {
			open = append(open, c)
		}
	}
	if len(sunk) == 0 {
		return cands, lottoLen
	}
	ordered := append(open, sunk...)
	if len(open) > 0 && lottoLen > len(open) {
		lottoLen = len(open)
	}
	return ordered, lottoLen
}

// sinkSaturatedCandidates (2026-10-31 B1, magpie 四域对比刷新轮 §五 B1
// 「满槽候选预跳」) moves candidates whose live concurrency is already at
// capacity to the tail of the slice — without dropping them. A saturated
// candidate is still a legitimate failover resort (the governor will admit
// it once a slot frees), but sending the first attempt to one burns a
// guaranteed-busy attempt (governor wait → timeout → next candidate), which
// is exactly the "满槽凭据烧 attempt" cost the laneMate contract avoids at
// planning time.
//
// Signal: Router.LiveLoad (real-time in-flight counts). Capacity comes from
// the same two sources priorityNodeSaturated uses (candidate snapshot when
// LiveLoad is wired, else the Limiter). Capacity-unknown candidates fail
// open (never sunk): without a limit there is no headroom to measure.
// Zero-change guarantee: no LiveLoad / no saturated candidates ⇒ the returned
// slice is element-identical to the input (same order, same lottoLen).
//
// lottoLen shrinks with the sink so the first-hop weighted lottery cannot
// draw a saturated candidate into index 0; when everything is saturated
// lottoLen stays at len (somebody has to go first — the tail is the list).
func sinkSaturatedCandidates(cands []provider.Candidate, lottoLen int, r *Router) ([]provider.Candidate, int) {
	if len(cands) <= 1 || r == nil || r.LiveLoad == nil {
		return cands, lottoLen
	}
	open := make([]provider.Candidate, 0, len(cands))
	sunk := make([]provider.Candidate, 0, len(cands))
	for _, c := range cands {
		if candidateSaturatedLive(c, r) {
			sunk = append(sunk, c)
		} else {
			open = append(open, c)
		}
	}
	if len(sunk) == 0 {
		return cands, lottoLen
	}
	ordered := append(open, sunk...)
	// Contract: the lottery may only draw from the open segment. Everything
	// saturated ⇒ keep the original lottoLen (the tail is the whole list).
	newLotto := len(open)
	if newLotto == 0 {
		newLotto = lottoLen
		if newLotto <= 0 {
			newLotto = len(ordered)
		}
	}
	if lottoLen > newLotto {
		lottoLen = newLotto
	}
	return ordered, lottoLen
}

// candidateSaturatedLive reports whether this candidate's live in-flight
// count has reached its concurrency capacity at planning time. Same signal
// pair as priorityNodeSaturated (LiveLoad first, Limiter fallback), applied
// to every candidate rather than only priority-flagged ones. Capacity-unknown
// ⇒ false (fail open).
func candidateSaturatedLive(c provider.Candidate, r *Router) bool {
	if r == nil {
		return false
	}
	capacity := concurrencyCapacity(c, r)
	if capacity <= 0 {
		return false
	}
	used := liveInFlight(c, r)
	if used <= 0 && r.Limiter != nil {
		used = int64(r.Limiter.Credential(c.ProviderID, c.CredentialID).Used())
	}
	return used >= int64(capacity)
}

// CompareCandidatePriority returns true when a should sort before b.
// Priority bucket takes precedence over billing round, mirroring the
// SQL ORDER BY: priority AND quota_state='ok' ⇒ 0, else 1.
func CompareCandidatePriority(a, b provider.Candidate) bool {
	pa, pb := isPriorityBucketEligible(a), isPriorityBucketEligible(b)
	if pa != pb {
		return pa
	}
	ra, rb := provider.BillingRound(a.BillingMode), provider.BillingRound(b.BillingMode)
	if ra != rb {
		return ra < rb
	}
	if a.CompositeScore != b.CompositeScore {
		return a.CompositeScore < b.CompositeScore
	}
	if a.ManualPriority != b.ManualPriority {
		return a.ManualPriority < b.ManualPriority
	}
	if a.Tier != b.Tier {
		return a.Tier < b.Tier
	}
	return a.CredentialID < b.CredentialID
}

// SortByCompositeScore sorts candidates by billing round then composite score (ascending).
func SortByCompositeScore(candidates []provider.Candidate, weights ScoringWeights) []provider.Candidate {
	for i := range candidates {
		candidates[i].CompositeScore = CalculateCompositeScore(candidates[i], weights)
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		return CompareCandidatePriority(candidates[i], candidates[j])
	})

	return candidates
}

// tryDegradedMode 尝试在单候选者场景下启用降级模式。
// 当唯一的候选者因为瞬态原因（cooling, rate_limited, suspicious）被过滤时，
// 降级使用该候选者而不是返回 model_not_found，避免完全失败。
//
// 这是针对 2026-07-03 minimax-m3 model_not_found 问题的修复：
// 当只有1个候选者且因瞬态原因不可用时，系统会进入完全失败状态，
// 即使该候选者可能在几秒后恢复。降级模式允许在这种情况下继续使用该候选者。
//
// 2026-07-04: 单候选者降级逻辑
//
// 2026-07-14: 增加 StateManager 感知。可用性过滤不修改候选结构体，被内存态
// （state:timeout / state:rate_limit 等）过滤掉的候选
// UnavailableReason() 仍是空串。若不在此处补查 StateManager，单点候选被瞬态内存态
// 拒绝时降级永远不触发，直接 0 节点 503（生产事故 ba9fc64f 即此路径）。
// 查询的 reason 与 PlanCandidates 统计分支（router.go reasonCounts）同源：
// state.LastError == string(errKind)，见 credentialstate/manager.go:218,437。
func (r *Router) tryDegradedMode(ctx context.Context, candidates []provider.Candidate) []provider.Candidate {
	var degradedCandidates []provider.Candidate

	for _, c := range candidates {
		reason := c.UnavailableReason()

		// 候选 DB 字段全可用（UnavailableReason 为空）时，回落到 StateManager
		// 查内存态原因。reason 以 "state:" 前缀标记来源，与 PlanCandidates 统计
		// 分支的 "state:"+smReason 拼法保持一致，便于日志关联。
		if reason == "" && r.StateManager != nil && r.StateManager.Enabled() {
			if _, smReason := r.StateManager.IsAvailable(ctx, c.CredentialID, c.RawModel); smReason != "" {
				reason = "state:" + smReason
			}
		}

		if isTransientUnavailableReason(reason) {
			slog.Info("router: degraded mode candidate accepted",
				"credential_id", c.CredentialID,
				"provider_id", c.ProviderID,
				"model", c.RawModel,
				"reason", reason,
				"degraded_override", true,
				"route_override", "degraded_override",
				"fallback_reason", reason,
				"effective_route_status", "degraded",
			)

			degradedCandidates = append(degradedCandidates, c)
		}
	}

	return degradedCandidates
}

// isTransientUnavailableReason 判断不可用原因是否为瞬态的。
// 瞬态原因包括：
// - availability:cooling - 冷却期，通常几分钟后恢复
// - availability:rate_limited - 速率限制，通常几秒到几分钟后恢复
// - availability:suspended - 临时暂停，可能很快恢复
//
// 以及 StateManager 内存态原因（state:<errKind>，对应 credentialstate/manager.go
// isTransient 四个错误种类，触发 5min cooling）：
//   - state:timeout / state:stream_timeout - 上游超时
//   - state:rate_limit - 上游限流
//   - state:upstream_down - 上游不可用
//   - state:empty_response - 上游 200 + 空流 (NIM 13% 偶发)，同次请求内可能恢复；
//     errorsx.KindEmptyResponse 设计意图明确说"a transient empty burst must
//     not hard-exclude the credential"（classify.go line 60-78）。把这个 kind
//     加到瞬态分支，让单候选降级继续尝试，避免 cred 19 (NIM/endless) 这种
//     "上游正常但 StateManager 标了 empty_response → 0 候选 503" 的误判。
//
// 永久原因（不应降级使用）：
// - availability:auth_failed - 认证失败，需要人工修复
// - quota:balance_exhausted - 余额耗尽，需要充值
// - lifecycle:disabled - 已禁用，需要人工启用
// - state:auth / state:auth_revoked / state:model_not_found / state:quota_permanent
//
// 2026-07-04: 单候选者降级逻辑
// 2026-07-14: 增加 state:<errKind> 瞬态分支。用 errorsx 常量字符串值而非魔法串，
// 与 credentialstate/manager.go:248-251 的 isTransient 集合保持一致，避免漂移。
// 2026-07-18: 增加 state:empty_response（对齐 KindEmptyResponse 设计意图）。
// 2026-07-18: 增加 state:probe_direct_timeout，避免 active probe 探测超时
// 把单候选降级拒之门外。
func isTransientUnavailableReason(reason string) bool {
	switch reason {
	case "availability:cooling",
		"availability:rate_limited",
		"availability:suspended":
		return true
	case "state:" + string(errorsx.KindTimeout),
		"state:" + string(errorsx.KindStreamTimeout),
		"state:" + string(errorsx.KindRateLimit),
		"state:" + string(errorsx.KindUpstreamDown),
		// Without this the single-candidate degraded-mode rescue stops
		// covering overload-shaped 502s and the request fails with no
		// candidates even though the upstream is only shedding load.
		"state:" + string(errorsx.KindUpstreamOverloaded),
		"state:" + string(errorsx.KindEmptyResponse),
		"state:probe_direct_timeout":
		return true
	default:
		return false
	}
}

// ---------------------------------------------------------------------------
// Pressure-Aware Routing - Phase 2.3 (2026-07-24)
// ---------------------------------------------------------------------------

// getPressureSignals 获取候选节点的压力信号
// 返回 FpSlots 压力和 Limiter 压力（0-1 之间）
func (r *Router) getPressureSignals(
	ctx context.Context,
	candidate provider.Candidate,
) (fpPressure, limiterPressure float64) {
	// FpSlots 压力
	if r.FpSlots != nil && candidate.FpSlotLimit != nil && *candidate.FpSlotLimit > 0 {
		// 类型断言获取 FingerprintSlotManager
		if fpManager, ok := r.FpSlots.(interface {
			GetPressure(ctx context.Context, credentialID int, slotLimit int) (float64, error)
		}); ok {
			pressure, err := fpManager.GetPressure(ctx, candidate.CredentialID, *candidate.FpSlotLimit)
			if err == nil {
				fpPressure = pressure
			} else {
				// 错误时 fpPressure 保持为 0（fail-open）
				slog.Debug("fpslot pressure query failed",
					"credential_id", candidate.CredentialID,
					"error", err,
				)
				RecordPressureQueryFailure("fpslot")
			}
		}
	}

	// Limiter 压力
	if r.Limiter != nil {
		limiterPressure = r.Limiter.GetPressure(candidate.CredentialID, candidate.ProviderID, "")
	}

	return fpPressure, limiterPressure
}

// applyPressurePenalty 根据压力信号调整候选节点的权重
// 注意：这会修改 candidates 的 Weight 字段
// 调用方需确保已检查 PressureAwareEnabled == true
//
// 参数:
//   - ctx: 上下文
//   - candidates: 候选节点列表
//   - backendName: StateBackend 名称（用于 Prometheus 标签）
func (r *Router) applyPressurePenalty(ctx context.Context, candidates []provider.Candidate, backendName string) {
	if len(candidates) == 0 {
		return
	}

	if backendName == "" {
		backendName = "unknown"
	}

	for i := range candidates {
		// 获取压力信号
		fpPressure, limiterPressure := r.getPressureSignals(ctx, candidates[i])

		// 2026-07-25 Phase 2.4: 记录压力信号到 Prometheus
		if fpPressure > 0 {
			RecordPressureSignal("fp_slots", candidates[i].CredentialID, fpPressure)
		}
		if limiterPressure > 0 {
			RecordPressureSignal("limiter", candidates[i].CredentialID, limiterPressure)
		}

		// 计算压力惩罚
		penalty := calculatePressurePenalty(fpPressure, limiterPressure)

		// 调整权重（降低高压力节点的权重）
		if penalty > 0 {
			originalWeight := candidates[i].Weight
			// 原始权重为 0 时保持不变（不参与压力调整）
			if originalWeight <= 0 {
				continue
			}
			newWeight := int(float64(originalWeight) * (1 - penalty))
			if newWeight < 1 {
				newWeight = 1 // 保留最小权重 1
			}
			candidates[i].Weight = newWeight

			// 2026-07-25 Phase 2.4: 记录到 Prometheus
			RecordPressurePenalty(backendName, candidates[i].RawModel, penalty)

			// 记录惩罚日志（仅在惩罚 > 10% 时）
			if penalty > 0.1 {
				slog.Debug("router: applied pressure penalty",
					"credential_id", candidates[i].CredentialID,
					"provider_id", candidates[i].ProviderID,
					"raw_model", candidates[i].RawModel,
					"backend", backendName,
					"fp_pressure", fpPressure,
					"limiter_pressure", limiterPressure,
					"penalty", penalty,
					"weight_before", originalWeight,
					"weight_after", newWeight,
				)
			}
		}
	}

	// 重新排序（按调整后的权重）
	sortCandidatesByWeight(candidates)
}

// sortCandidatesByWeight 按权重降序排序候选节点
// Weight 越高，优先级越高
func sortCandidatesByWeight(candidates []provider.Candidate) {
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Weight > candidates[j].Weight
	})
}
