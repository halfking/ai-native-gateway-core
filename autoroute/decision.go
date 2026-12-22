package autoroute

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/routingopt"
)

// Decision is the top-level output of Decider.Decide. Consumed by
// relay/handler.go to:
//  1. Substitute the model field with ChosenModel
//  2. Add X-Gw-Auto-Decision header
//  3. Persist auto_decision JSONB to _request_logs
type Decision struct {
	// ChosenModel is the canonical_name of the winning credential's model.
	// The relay substitutes this into the request body's "model" field
	// before forwarding upstream.
	ChosenModel string

	// ChosenCredentialID identifies the credential that will be used.
	ChosenCredentialID int64

	// ChosenRawModel is the upstream-visible name (may differ from
	// ChosenModel when canonical maps to multiple raw_model variants).
	ChosenRawModel string

	// TaskType is the classified task type (primary).
	TaskType TaskType

	// Confidence is the classification confidence (0-1).
	Confidence float64

	// Profile is the profile actually used (header → sticky → default).
	Profile Profile

	// Classifier records which path produced the classification
	// ("heuristic", "llm", "default").
	Classifier string

	// Reason is the human-readable explanation (shown in admin UI).
	Reason string

	// ExternalUsage is provider-reported classifier usage for server-side audit.
	ExternalUsage *ExternalClassifierUsage

	// CandidatesTopN is the top-N candidates sorted by descending score.
	// The first element is the winner. Used for audit and admin UI.
	CandidatesTopN []ScoredCandidate

	// TierFailoverModels is the in-process, canonical model sequence for
	// pre-first-byte dispatch recovery. It starts with the selected model,
	// retains score ordering within a tier, and lists lower configured tiers only
	// after the active tier. It is intentionally separate from CandidatesTopN:
	// the latter is a capped audit view and must not hide viable fallbacks.
	TierFailoverModels []string

	// ReselectCandidates is the in-process **wide** ladder (canonical model
	// names, hottest first) used by the gateway's zero-candidate reselect
	// path: when the selected model turns out to have no routable candidate,
	// the gateway walks this ladder instead of giving up with a 503.
	//
	// It exists because the decision pool itself is the 48h hot top-3
	// (see recommend_v2.go / getHotTop3Canonicals) — a 3-model pool whose
	// members can all be unusable at the same moment, while hundreds of
	// other models are routable. See reselect.go for the full rationale.
	//
	// Unlike CandidatesTopN this is NOT part of the audit view: it is never
	// serialised into the response header or the auto_decision JSONB.
	ReselectCandidates []string

	// EnabledFeatures records which routing sub-features were active when
	// this decision was produced. Used for auditability and wire/header propagation.
	EnabledFeatures []string

	// CacheReused is true when the decision was served from the session
	// intent cache without reclassification. Used for event-level audit.
	CacheReused bool

	// FallbackUsed is true when the winning candidate came from the 48-hour
	// popularity fallback rather than normal scoring. Used for event-level audit.
	FallbackUsed bool

	// FilterReasons records why candidates were excluded by hard gates
	// (RT-1 MinStandardIQ today). nil when no gate fired — so flag-off
	// decisions serialise byte-identically to the pre-gate wire format.
	FilterReasons []string

	// RoleFallbackLayer（R52, 2026-10-01）记录 role 路由的偏好是**第几层**
	// 命中的："kind" = SelectLLM 的 kind 偏好层（多为轻量池低价模型）；
	// "mainstream" = 整层不可用后落到的重量池兜底层。空串表示 role 路由
	// 未介入（flag-off / 无偏好 / 让位），omitempty 保证不介入时序列化
	// 字节级不变。运维用它回答"低价模型是不是在整层掉线"。
	RoleFallbackLayer string `json:"role_fallback_layer,omitempty"`

	// DecidedAt is the wall-clock time when the decision was made.
	DecidedAt time.Time

	// RoutingSource (M2): explicit_default/implicit_tag/override_pin/session_cache.
	RoutingSource string

	// Embedding shadow fields are populated only when a sampled shadow call succeeds.
	EmbeddingShadowTask       string  `json:"embedding_shadow_task,omitempty"`
	EmbeddingShadowSimilarity float64 `json:"embedding_shadow_similarity,omitempty"`

	// V3 treatment attribution is populated only for requests that participate
	// in an enabled rollout. Empty values mean the request was not enrolled.
	ExperimentID      string    `json:"experiment,omitempty"`
	Treatment         Treatment `json:"treatment,omitempty"`
	AssignmentVersion string    `json:"assignment_version,omitempty"`
	AssignmentKeyHash string    `json:"assignment_key_hash,omitempty"`

	// SessionRole/TaskKind（R48, 2026-09-20）是 role 路由审计字段：会话
	// 角色（X-Gw-Agent-Role / Source-Actor 推断）与细粒度任务类型。
	// 仅 AUTO_ROLE_ROUTING_ENABLED 开启时填充（无论是否命中提升）；
	// flag-off / 无角色信息时保持零值 + omitempty，序列化字节与
	// 特性加入前一致。经 decisionToWire 进 X-Gw-Auto-Decision 头与
	// _request_logs.auto_decision JSONB。
	SessionRole string `json:"session_role,omitempty"`
	TaskKind    string `json:"task_kind,omitempty"`

	// Tier (2026-11-15) is the selected model tier from V3 tier selection.
	// One of: "tier-a" (high-performance), "tier-b" (standard), "tier-c" (economy).
	// Populated only when TierSelector is wired and tier selection succeeds.
	// Empty when tier selection is disabled or fails.
	Tier string `json:"tier,omitempty"`

	// TierReason (2026-11-15) explains how the tier was selected.
	// Examples: "explicit header override", "depth-based degradation: depth=2",
	// "task_type=coding → tier-b (source: global)".
	// Empty when tier selection is disabled.
	TierReason string `json:"tier_reason,omitempty"`

	// TierSource (2026-11-15) identifies the tier selection authority.
	// One of: "header", "depth", "tenant", "global", "default", "confidence_escalation".
	// Empty when tier selection is disabled.
	TierSource string `json:"tier_source,omitempty"`

	// ★ 2026-11-17 审计轮 P1（F-AUTO-02）：第二层「确认」语义的过程内字段。
	//
	//	Layer1TaskType：第一层（启发式）判定的任务类型（第二层过门时才有值）。
	//	Layer2Confirmed：第二层是否**确认**了第一层的任务类型。
	//
	//	★ 刻意**不进**审计视图（json:"-"）⇒ 响应头与 auto_decision JSONB
	//	  字节级不变（与 ReselectCandidates 的同款约定）。
	//	可观测性走指标 llmgw_autoroute_llm_confirm_total（见 metrics.go）。
	Layer1TaskType  TaskType `json:"-"`
	Layer2Confirmed bool     `json:"-"`
}

// RoutingOptimizer is the P2.2 routing optimization plugin interface.
// Implemented in the routingopt package. The Decider calls plugin hooks
// (PreClassify, PostClassify, RecommendModel) during Decide() when optimizer != nil.
//
// Design: docs/p2-ml-routing/p2.2-routing-optimization-plugin-design.md §2.2
// Default implementation: routingopt.DefaultOptimizer (no-op passthrough)
//
// Note: To avoid circular import between autoroute and routingopt, all parameters
// use interface{} instead of concrete types. Real implementations should type-assert:
//   - PreClassify signals: interface{} (*ClassificationSignals)
//   - PostClassify taskType: string (TaskType value)
type RoutingOptimizer interface {
	// PreClassify enriches classification signals before classification.
	// Parameter signals: interface{} (*ClassificationSignals expected)
	// Returns enhanced signals (with GetOriginal() method) or an error.
	// Errors are logged; the Decider proceeds with unmodified signals.
	PreClassify(ctx context.Context, signals interface{}) (enhanced interface{}, err error)

	// PostClassify adjusts confidence after classification.
	// Parameter taskType: string (TaskType value like "code", "chat")
	// Returns adjusted confidence [0.0, 1.0] or an error. Errors are logged;
	// the Decider proceeds with the original confidence.
	PostClassify(ctx context.Context, taskType string, confidence float64) (float64, error)

	// RecommendModel re-ranks candidates using multi-objective optimization.
	// Returns optimized candidates or an error. Errors are logged; the Decider
	// proceeds with the original candidate list.
	RecommendModel(ctx context.Context, candidates interface{}, context interface{}) (interface{}, error)

	// RecordFeedback records routing outcomes for learning (fire-and-forget).
	RecordFeedback(ctx context.Context, feedback interface{}) error

	// GetStats returns optimizer statistics for admin API.
	GetStats(ctx context.Context) (interface{}, error)
}

// QuotaIntegration is the Phase 2 interface for quota-aware supplier reordering.
//
// Design: REQ-06 (Phase 2) - Integrate QuotaAwareRouter into supplier selection
// to prioritize tokenplan quotas and reduce PAYG costs by 15-25%.
//
// When set on Decider, suppliers are reordered after index.Recommend() but before
// optimizer plugins and admin overrides, so quota prioritization applies broadly
// while still allowing higher-precedence controls (pins, explicit defaults) to win.
//
// Feature flag: QUOTA_AWARE_ROUTING_ENABLED (default: false)
// Implementation: internal/routing.SupplierQuotaIntegration
type QuotaIntegration interface {
	// ReorderByQuotaAwareness reorders candidates based on supplier quota availability.
	//
	// Parameters:
	//   - ctx: Request context (may contain trace ID)
	//   - candidates: Autoroute candidates already scored (from index.Recommend)
	//   - tenantID: Tenant identifier for quota lookup
	//
	// Returns:
	//   - Reordered candidates (or original if feature disabled or error occurs)
	//   - Error if quota lookup fails (non-fatal, caller should log and continue)
	//
	// Backward compatibility:
	//   - When QUOTA_AWARE_ROUTING_ENABLED=false, returns input unchanged
	//   - When error occurs, returns input unchanged (graceful degradation)
	ReorderByQuotaAwareness(ctx context.Context, candidates []ScoredCandidate, tenantID string) ([]ScoredCandidate, error)
}

// IndexAccessor is the minimal interface Decider needs from autoroute.Index.
// Defined as an interface so tests can inject stubs without standing up
// the full PG pool + 5-min refresh machinery.
type IndexAccessor interface {
	Recommend(task TaskType, sigs ClassificationSignals, profile Profile, topN int) []ScoredCandidate
	Snapshot() []Candidate
	LastRefresh() time.Time
}

// Decider orchestrates the auto-route pipeline:
//
//  1. Resolve profile (header > sticky > default)
//  2. Classify (heuristic, with LLM fallback if confidence < threshold)
//  3. Score candidates (via index)
//  4. Return Decision
//
// All inputs are read-only after construction (except the index, which
// is refreshed by bg/auto_index_refresher.go).
type Decider struct {
	classifier          Classifier    // heuristic
	fallback            Classifier    // optional LLM
	shadowClassifier    Classifier    // optional embedding shadow
	shadowSampleRate    float64       // sampled fraction, default 1%
	shadowSlots         chan struct{} // bounds classifiers that ignore cancellation
	shadowMu            sync.RWMutex
	index               IndexAccessor        // candidate pool
	profileStore        ProfileStore         // per-API-Key sticky profile
	intentCache         *SessionIntentCache  // per-session intent cache (v2.0.4)
	tuningStore         *TuningStore         // optional dynamic params (v2.1)
	overrideStore       *OverrideStore       // optional admin ban/pin overrides (P7.6)
	defaultRoutingStore *DefaultRoutingStore // optional explicit default routing (M2)
	workTypeRouteStore  *WorkTypeRouteStore  // optional work_type_model_route strict tiers (V2 bridge)

	// roleLLMRouter（R48）optional role × kind LLM 偏好（role_task_llm_mapping
	// 表 + 内存默认表）。nil = role 路由未装配；灰度开关 AutoRoleRoutingEnabled
	// 在 Decide/DecideV2 内检查。
	roleLLMRouter *RoleLLMRouter

	// tierSelector (2026-11-15) implements V3 3-tier model selection strategy.
	// When nil, tier selection is disabled and no tier filtering occurs.
	// When set, SelectTier() is called after classification to determine tier-a/b/c,
	// and the tier is passed to index.Recommend() for model filtering.
	//
	// Priority: X-Gw-Model-Tier header > Agent depth >= 2 > Tenant config > Global config > Default
	// Design: docs/03-design/02-feature-design/design/AUTO_MODEL_OPTIMIZATION_V3_PLAN.md
	tierSelector *TierSelector

	// optimizer is the P2.2 routing optimization plugin. When nil (default),
	// the Decider operates in baseline mode (no optimization). When set, the
	// plugin hooks (PreClassify, PostClassify, RecommendModel) are called
	// during Decide(). Plugin errors are logged and do not block routing.
	//
	// Design: docs/p2-ml-routing/p2.2-routing-optimization-plugin-design.md
	// Injection: decider.SetOptimizer(routingopt.NewDefaultOptimizer())
	// Feature flag: ROUTING_OPT_ENABLED=false (default)
	optimizer RoutingOptimizer // P2.2: nil = disabled

	// quotaIntegration (Phase 2) integrates QuotaAwareRouter into supplier selection.
	// When nil (default), quota-aware routing is disabled. When set, suppliers are
	// reordered based on tokenplan quota availability to reduce PAYG costs.
	//
	// Feature flag: QUOTA_AWARE_ROUTING_ENABLED=false (default)
	// Design: REQ-06, REQ-07, REQ-08
	quotaIntegration QuotaIntegration // Phase 2: nil = disabled

	// treatmentRollout overrides the process-wide V3 flag snapshot when set.
	// It is primarily useful for controlled tests and embedded deployments.
	treatmentRollout *RolloutConfig

	// DefaultProfile is used when no header AND no sticky entry exists.
	DefaultProfile Profile

	// TenantResolver maps apiKeyID → tenant code. When nil, only platform-level rows resolve.
	TenantResolver func(apiKeyID int) string

	// LLMConfidenceThreshold: heuristic results below this trigger LLM
	// fallback. Default: 0.7.
	LLMConfidenceThreshold float64

	// StickyTTL controls how long a sticky profile persists for an API
	// key without a header. Default: 30 minutes.
	StickyTTL time.Duration

	// IntentCacheTTL controls how long a session intent is cached.
	// Default: 10 minutes.
	IntentCacheTTL time.Duration

	// TopN is the size of CandidatesTopN stored in auto_decision.
	// Default: 3.
	TopN int

	// CachedChoiceValidator decides whether a cached session choice is still
	// routable (2026-11-16 auto 模式可用性轮).
	//
	// nil ⇒ use the default DB-backed check (validateCachedChoiceDetailed via
	// the index's pool). It fails OPEN: no pool or a query error ⇒ "still
	// routable" ⇒ the cached choice is kept.
	//
	// The seam exists so the invalidation path is testable without a database
	// — the reported symptom ("原来的模型不可用") lives entirely in this
	// branch, and a branch that cannot be exercised cannot be trusted.
	CachedChoiceValidator func(ctx context.Context, credentialID int64, canonicalName string) bool

	// ModelRoutableChecker overrides the "is this model still routable"
	// probe used by the model-failback path (2026-12-22, L461).
	//
	// nil ⇒ probe the live index (Index.HasRoutableModel — the same
	// availability predicate the decision path uses). The seam exists so
	// the failback branch is testable without a database index.
	ModelRoutableChecker ModelRoutableFunc
}

// NewDecider wires the pieces. classifier is required; fallback and
// profileStore are optional (pass nil to disable).
//
// Defaults applied:
//   - DefaultProfile            : ProfileSmart
//   - LLMConfidenceThreshold    : 0.7
//   - StickyTTL                 : 30 minutes
//   - IntentCacheTTL            : 10 minutes (auto-creates SessionIntentCache)
//   - TopN                      : 3
func NewDecider(classifier Classifier, fallback Classifier, index IndexAccessor, profileStore ProfileStore) *Decider {
	return &Decider{
		classifier:             classifier,
		fallback:               fallback,
		index:                  index,
		profileStore:           profileStore,
		intentCache:            NewSessionIntentCache(10 * time.Minute),
		DefaultProfile:         ProfileSmart,
		LLMConfidenceThreshold: 0.7,
		shadowSampleRate:       0.01,
		shadowSlots:            make(chan struct{}, 32),
		StickyTTL:              30 * time.Minute,
		IntentCacheTTL:         10 * time.Minute,
		TopN:                   3,
	}
}

// ResolveWorkType validates a concrete work type key against the active route snapshot.
func (d *Decider) ResolveWorkType(key string) (TaskType, bool) {
	if d == nil || d.workTypeRouteStore == nil {
		return "", false
	}
	l1, ok := d.workTypeRouteStore.ResolveWorkType(key)
	if !ok {
		return "", false
	}
	return TaskType(l1), true
}

func (d *Decider) SetIntentCache(c *SessionIntentCache) {
	d.intentCache = c
}

// SetTuningStore wires a dynamic parameter store. When set, the Decider
// reads the LLM-fallback threshold from the store on every classify call
// (atomic pointer load, zero overhead). Pass nil to use the static
// LLMConfidenceThreshold field.
func (d *Decider) SetTuningStore(ts *TuningStore) {
	d.tuningStore = ts
}

// SetOverrideStore wires admin-authored routing overrides (ban/pin).
func (d *Decider) SetOverrideStore(store *OverrideStore) {
	d.overrideStore = store
}

// SetDefaultRoutingStore wires the explicit default routing store (M2).
func (d *Decider) SetDefaultRoutingStore(store *DefaultRoutingStore) {
	d.defaultRoutingStore = store
}

// SetWorkTypeRouteStore wires the work_type_model_route store that bridges
// admin-configured task→model preferences into the V2 routing path.
func (d *Decider) SetWorkTypeRouteStore(store *WorkTypeRouteStore) {
	d.workTypeRouteStore = store
}

// SetRoleLLMRouter wires the R48 role × kind LLM preference router.
// Pass nil to disable（灰度关闭仍可装配，Decide 侧还会检查 flag）。
func (d *Decider) SetRoleLLMRouter(r *RoleLLMRouter) {
	d.roleLLMRouter = r
}

// SetTierSelector wires the V3 3-tier model selection strategy.
// When set, tier selection is performed after classification and the result
// is passed to model recommendation for tier-based filtering.
// Pass nil to disable tier selection (default behavior).
//
// Design: AUTO_MODEL_OPTIMIZATION_V3_PLAN.md Section 2.4
func (d *Decider) SetTierSelector(ts *TierSelector) {
	d.tierSelector = ts
}

// SetShadowClassifier wires the optional embedding classifier used for
// sampled observability. It never changes the primary routing result.
func (d *Decider) SetShadowClassifier(c Classifier) {
	d.shadowMu.Lock()
	d.shadowClassifier = c
	d.shadowMu.Unlock()
}

// SetShadowSampleRate configures the fraction of requests sent to shadow.
func (d *Decider) SetShadowSampleRate(rate float64) {
	if rate < 0 {
		rate = 0
	}
	if rate > 1 {
		rate = 1
	}
	d.shadowMu.Lock()
	d.shadowSampleRate = rate
	d.shadowMu.Unlock()
}

// SetTenantResolver wires the apiKeyID -> tenantID resolver used by Decide
// to look up tenant-scoped default routing rows (the top two priority
// levels: tenant_profile / tenant_generic). Without a resolver the tenantID
// is always 0 and tenant-scoped defaults silently never match, so any
// tenant-level rule an operator configures is dead data. The resolver is
// expected to be cheap (single-row PK lookup) and must return an empty string when the
// key is unknown / unauthenticated (falling back to platform-level rows).
func (d *Decider) SetTenantResolver(fn func(apiKeyID int) string) {
	d.TenantResolver = fn
}

// SetOptimizer wires the P2.2 routing optimization plugin. Pass nil to disable
// optimization (baseline mode). When set, the plugin hooks (PreClassify,
// PostClassify, RecommendModel) are called during Decide(). Plugin errors are
// logged and do not block routing.
//
// Usage:
//
//	decider.SetOptimizer(routingopt.NewDefaultOptimizer())
//	decider.SetOptimizer(nil) // disable
//
// Feature flag: ROUTING_OPT_ENABLED (default: false)
// Design: docs/p2-ml-routing/p2.2-routing-optimization-plugin-design.md
func (d *Decider) SetOptimizer(opt RoutingOptimizer) {
	d.optimizer = opt
}

// SetTreatmentRollout overrides the process-wide V3 rollout for this decider.
// Passing nil restores the global feature-flag configuration.
func (d *Decider) SetTreatmentRollout(cfg *RolloutConfig) {
	if cfg == nil {
		d.treatmentRollout = nil
		return
	}
	copy := *cfg
	d.treatmentRollout = &copy
}

func (d *Decider) treatmentConfig() RolloutConfig {
	if d != nil && d.treatmentRollout != nil {
		return *d.treatmentRollout
	}
	flags := GetFeatureFlags()
	if flags == nil {
		return RolloutConfig{}
	}
	return RolloutConfig{
		Experiment:     flags.AutoOptimizationV3Experiment,
		Version:        flags.AutoOptimizationV3Version,
		Enabled:        flags.AutoOptimizationV3Enabled,
		ShadowOnly:     flags.AutoOptimizationV3ShadowOnly,
		VariantPercent: flags.AutoOptimizationV3VariantPct,
		Scope:          flags.AutoOptimizationV3Scope,
		AutoRollback:   flags.AutoOptimizationV3AutoRollback,
	}
}

// effectiveLLMThreshold returns the dynamic threshold from the tuning
// store, or the static field when no store is wired.
func (d *Decider) effectiveLLMThreshold() float64 {
	if d.tuningStore != nil {
		return d.tuningStore.LLMConfidenceThreshold()
	}
	return d.LLMConfidenceThreshold
}

// Decide runs the full pipeline. Returns the Decision (always non-nil on
// success). Errors only when ALL paths fail — in that case the caller
// (relay handler) should fall back to the gateway default model.
//
// Parameters:
//
//	ctx              : request context (used for timeout propagation)
//	sigs             : request fingerprint
//	apiKeyID         : the resolved API key ID (0 for unauthenticated)
//	headerProfile    : X-Gw-Auto-Profile header value (empty = no override)
//	taskHint         : X-Gw-Task-Hint header value (optional client hint)
//	sessionID        : X-Gw-Session-Id (empty = no session, always reclassify)
//
// Side effects:
//
//   - Updates sticky profile for apiKeyID (best-effort)
//   - Caches intent for sessionID (10min TTL, best-effort)
//   - Returns Decision including the chosen model + top-N candidates
func (d *Decider) Decide(ctx context.Context, sigs ClassificationSignals, apiKeyID int, headerProfile string, taskHint TaskType, sessionID string) (*Decision, error) {
	// F-7: record end-to-end routing decision latency on every return path.
	defer recordDecisionLatency(time.Now())

	if ctx == nil {
		ctx = context.Background()
	}
	requestedWorkType := workTypeFromContext(ctx)
	if requestedWorkType != "" {
		if l1, ok := d.ResolveWorkType(requestedWorkType); ok {
			taskHint = l1
		} else {
			requestedWorkType = ""
		}
	}
	learningActive := len(d.workTypeRouteStore.learnedCandidates(requestedWorkType)) > 0
	// A cached winner cannot carry the learned recovery plan. Bypassing the
	// cache for learned work also keeps the winner out of cache on opt-out.
	useIntentCache := !learningActive && sessionID != "" && d.intentCache != nil
	if useIntentCache {
		// 2026-07-27 concurrency fix: use IncrementHit so the read-modify-write
		// of HitCount happens under a single write lock. The previous
		// Get→HitCount++→Put pattern raced across concurrent requests on the
		// same session (same count read, last Put wins → hits undercounted,
		// drift threshold fires late).
		if cached, ok := d.intentCache.IncrementHit(sessionID); ok {
			// R48: 会话角色变化即身份变化（同 session_id 从 main 切到 worker
			// 属于上游复用 ID），缓存的角色路由结论必须失效重判。仅 flag 开启
			// 时检查——flag-off 缓存行为字节级不变。
			if d.roleRoutingActive() && normalizeAgentRole(cached.Role) != normalizeAgentRole(sigs.AgentRole) {
				d.intentCache.Invalidate(sessionID)
				recordCacheMiss()
			} else if d.roleRoutingActive() &&
				normalizeTaskKind(cached.Kind) != normalizeTaskKind(ClassifyTaskKind(sigs)) {
				// R49 修订（2026-09-20 审计 P1）：同会话同角色下 task_kind 跨轮
				// 变化同样是路由身份变化——首轮"总结一下"缓存轻池后，第二轮
				// "深入分析"若复用缓存，kind 路由在 TTL/50hit 内静默失效。
				// kind 分类是纯函数（微秒级），失效代价可忽略；旧缓存 Kind 为
				// 空时与 unknown 归一同形，不会误伤纯闲聊会话。
				d.intentCache.Invalidate(sessionID)
				recordCacheMiss()
			} else if cached.WorkType != requestedWorkType {
				d.intentCache.Invalidate(sessionID)
				recordCacheMiss() // F-7: workType mismatch invalidated cache
			} else if !d.cacheChoiceStillRoutable(ctx, cached) {
				// 2026-11-16（auto 模式可用性轮）：粘性目标已经不可路由 ⇒
				// 作废缓存并重新决策，而不是继续把会话钉在一个已经死了的
				// 模型/凭据上。
				//
				// magpie 的同款规则：「粘性目标正在休息 ⇒ 不用它，会话自然让给
				// 下一个」（magpie internal/gateway/affinity.go:599-600）。
				//
				// 211 实测：会话 gw_455af85c-… 连续 55 轮全落在 glm-5.2，最后
				// 一轮 203ms 直接失败；credential 62 的绑定全是 available=true
				// 但凭据已被置 suspended/periodic_exhausted ⇒ 旧校验只看绑定会
				// 误判「还可用」。
				d.intentCache.Invalidate(sessionID)
				recordCacheMiss()
			} else if !shouldReclassify(cached.TaskType, sigs, cached.HitCount) {
				recordCacheHit() // F-7: cache reused
				decision := &Decision{
					ChosenModel:        cached.ChosenModel,
					ChosenCredentialID: cached.CredentialID,
					ChosenRawModel:     cached.ChosenModel,
					TaskType:           cached.TaskType,
					Confidence:         cached.Confidence,
					Profile:            cached.Profile,
					Classifier:         "session_cache",
					Reason:             "reused session intent (within " + d.IntentCacheTTL.String() + " TTL)",
					// R52 审计订正（既有缺陷，非本次引入）：V1 缓存命中从不置
					// CacheReused，V2 自 0662c2ba9（2026-06-29）起置——两条路径
					// 在同一个 commit 里分叉，V1 侧至今未补。后果不是"少个字段"：
					// CacheReused 无 omitempty，经 autoRouteDecision 落进
					// X-Gw-Auto-Decision 与 _request_logs.auto_decision，
					// **每一次 V1 缓存命中都被记成 cache_reused=false**，运维
					// 与 cmd/autoroute-e2e-audit 会得出"会话缓存从未命中"的
					// 相反结论。补齐后 V1/V2 审计口径一致。
					CacheReused:   true,
					DecidedAt:     time.Now(),
					RoutingSource: "session_cache",
				}
				// R48: 缓存命中也带角色/任务类型审计字段（flag 开启时）；
				// 旧缓存（flag-off 期写入）缺 kind 时归一为 unknown，避免
				// 同一请求流里 audit 字段时有时无。
				if d.roleRoutingActive() {
					decision.SessionRole = string(normalizeAgentRole(cached.Role))
					decision.TaskKind = string(normalizeTaskKind(cached.Kind))
					// R52: 兜底层归属必须跟着缓存走，否则首轮落主流模型、
					// 后续缓存轮审计字段空成""，主流层用量被系统性低估。
					decision.RoleFallbackLayer = cached.RoleFallbackLayer
					// R53: 缓存命中轮同样埋点。刻意与首轮对齐——缓存轮**确实**
					// 在用重量模型服务这个请求，排除它会让"主流层占比"低报真实
					// 成本；SQL 侧 auto_decision 在缓存轮同样带 role_fallback_layer
					// （同一字段同一路径），两边不漏不多。非空才埋：flag-off 期
					// 写下的旧缓存该字段是空串，埋进去会把"机制没开"记成"命中过"。
					if decision.RoleFallbackLayer != "" {
						recordRoleFallbackLayer(decision.RoleFallbackLayer)
					}
				}
				d.annotateTreatment(ctx, apiKeyID, decision)
				d.populateShadow(ctx, sigs, decision)
				return decision, nil
			} else {
				recordCacheMiss() // F-7: shouldReclassify triggered
			}
		} else {
			recordCacheMiss() // F-7: session not in cache
		}
	} else {
		if sessionID != "" {
			recordCacheMiss() // F-7: cache disabled but sessionID present
		}
	}

	// P2.2: attach request metadata so optimizer hooks can read
	// userID/session/client without changing the interface signatures.
	if d.optimizer != nil {
		ctx = routingopt.WithRequestMeta(ctx, routingopt.RequestMeta{
			UserID:     apiKeyID,
			SessionID:  sessionID,
			ClientType: sigs.ClientType,
		})
	}

	// Step 1: resolve profile (header > sticky > default)
	profile := d.resolveProfile(ctx, apiKeyID, headerProfile)

	// P2.2: PreClassify plugin hook (enhance signals before classification)
	if d.optimizer != nil {
		enhanced, err := d.optimizer.PreClassify(ctx, &sigs)
		if err != nil {
			slog.WarnContext(ctx, "optimizer.PreClassify failed, using original signals",
				"err", err, "api_key_id", apiKeyID)
		} else if enhanced != nil {
			// Extract Original signals from the enhanced wrapper.
			// The interface{} type is used to avoid circular dependency;
			// real implementation returns *routingopt.EnhancedSignals with GetOriginal() method.
			if e, ok := enhanced.(interface{ GetOriginal() interface{} }); ok {
				if orig := e.GetOriginal(); orig != nil {
					if origSigs, ok := orig.(*ClassificationSignals); ok {
						sigs = *origSigs
					}
				}
			}
		}
	}

	// Step 2: classify
	cls, err := d.classify(ctx, sigs, taskHint)
	if err != nil {
		// Both heuristic AND LLM fallback failed — use default chat
		cls = &Classification{
			Primary:    TaskChat,
			Confidence: 0.3,
			Classifier: "default",
			Reason:     "classification failed: " + err.Error(),
		}
	}

	// P2.2: PostClassify plugin hook (adjust confidence after classification)
	if d.optimizer != nil {
		adjustedConf, err := d.optimizer.PostClassify(ctx, string(cls.Primary), cls.Confidence)
		if err != nil {
			slog.WarnContext(ctx, "optimizer.PostClassify failed, using original confidence",
				"err", err, "task_type", cls.Primary, "confidence", cls.Confidence)
		} else {
			// Clamp adjusted confidence to [0.0, 1.0]
			if adjustedConf < 0.0 {
				adjustedConf = 0.0
			}
			if adjustedConf > 1.0 {
				adjustedConf = 1.0
			}
			cls.Confidence = adjustedConf
		}
	}

	// Step 3: score candidates
	task := string(cls.Primary)
	prof := string(profile)
	resultTopN := d.TopN
	if resultTopN <= 0 {
		resultTopN = 3
	}
	candidateTopN := resultTopN
	// R48: role 路由开启且请求带可路由角色时，偏好模型可能在 top-N 之外，
	// 需要全候选窗口（与 work-type/pin 同一处理）。
	// R49 修订（2026-09-20 审计 P1）：门禁交给 SelectLLM 返回值——原实现先按
	// roleRoutedRoles（仅 worker/planner/orchestrator）拦门，SelectLLM 内部
	// "DB 行对任意角色生效（admin 显式给 main 配行可达）"的语义被调用方短路，
	// main/unknown 的 DB 行成死数据。flag 开启即询 SelectLLM，返回非空才算命中。
	// R52（2026-10-01）：解析收敛到 resolveRolePrefs（V1/V2 共用单点），
	// 主流兜底层在这里并入，V1/V2 逐层回退口径不再各写一遍。
	rolePlan := d.resolveRolePrefs(sigs)
	roleKind := rolePlan.kind
	rolePrefs := rolePlan.prefs
	roleRoutingOn := len(rolePrefs) > 0
	if d.workTypeRouteStore != nil &&
		(d.workTypeRouteStore.HasRoutes(task) || requestedWorkType != "") {
		if poolSize := len(d.index.Snapshot()); poolSize > candidateTopN {
			candidateTopN = poolSize
		}
	}
	if roleRoutingOn {
		if poolSize := len(d.index.Snapshot()); poolSize > candidateTopN {
			candidateTopN = poolSize
		}
	}
	if d.overrideStore != nil && len(d.overrideStore.GetPins(task, prof)) > 0 {
		if poolSize := len(d.index.Snapshot()); poolSize > candidateTopN {
			candidateTopN = poolSize
		}
	}
	recommended := d.index.Recommend(cls.Primary, sigs, profile, candidateTopN)

	// Phase 2: Quota-aware reordering (REQ-06)
	// Reorder suppliers based on tokenplan quota availability to reduce PAYG costs.
	// Runs after index.Recommend but before optimizer plugins and admin overrides,
	// so quota prioritization applies broadly while higher-precedence controls still win.
	if d.quotaIntegration != nil {
		tenantID := ""
		if d.TenantResolver != nil {
			tenantID = d.TenantResolver(apiKeyID)
		}
		if reordered, err := d.quotaIntegration.ReorderByQuotaAwareness(ctx, recommended, tenantID); err != nil {
			// Non-fatal error: log and continue with original order (graceful degradation)
			slog.WarnContext(ctx, "quota-aware reordering failed, continuing with original order",
				"error", err, "tenant_id", tenantID)
		} else {
			recommended = reordered
		}
	}

	// P2.2: plugin re-ranking. Runs before explicit-default/override so
	// admin pins and tenant defaults keep precedence over the optimizer.
	// P2.5: cls/sigs additionally feed the ONNX ML re-ranker's features.
	recommended = d.recommendWithOptimizer(ctx, recommended, cls, sigs, profile, apiKeyID, sessionID, sigs.ClientType)

	// Step 3a (M2): explicit default routing.
	routingSource := "implicit_tag"
	if flags := GetFeatureFlags(); flags != nil && flags.UseExplicitDefault && d.defaultRoutingStore != nil {
		tenantID := ""
		if d.TenantResolver != nil {
			tenantID = d.TenantResolver(apiKeyID)
		}
		if res, ok := d.defaultRoutingStore.Resolve(string(cls.Primary), string(profile), tenantID); ok {
			prevWinner := ""
			if len(recommended) > 0 {
				prevWinner = recommended[0].Candidate.CanonicalName
			}
			recommended = promoteCanonical(recommended, res.CanonicalModel)
			if len(recommended) > 0 && recommended[0].Candidate.CanonicalName == res.CanonicalModel && prevWinner != res.CanonicalModel {
				routingSource = "explicit_default"
			}
		}
	}

	if d.overrideStore != nil {
		recommended = d.overrideStore.FilterBanned(recommended, task, prof)
	}
	// R48 修订（2026-09-20，245 e2e 实测抓到）：role 偏好必须在 work-type
	// tier 过滤之前算出并并入 tier 豁免名单（该参数仅用于过滤豁免，无 pin
	// 提升语义），否则 tier 配置不含偏好模型时 role_route 静默让位，
	// 违背文档化级联 pin > role_route > work_type tier。与 V2 同修。
	// R49 修订（2026-09-20 审计 P2）：V1 tier 豁免并入 pins，与 V2 对齐——
	// V1 原样传 rolePrefs 时，admin pin 不在 tier 配置内会被硬过滤、后置
	// PromotePins 空转（V2 自 ebfab01ac 起即为 append(pins, rolePrefs...)）。
	// R52 副作用（已知且刻意）：rolePrefs 现在含主流兜底层，于是这 5 个
	// 重量池模型对 role 路由请求**同样免疫 tier 硬过滤**。取舍：若豁免
	// 不跟随，运维一条 tier 配置就能把兜底层彻底否掉，"低价不可用时选
	// 主流模型"将名存实亡。代价是 role 路由请求下 tier 计划的排他性被
	// 削弱一层——但兜底层只在 kind 层整层缺席时才可能胜出，影响有界。
	// 需要严格 tier 排他的部署：关掉本层（AUTO_ROLE_ROUTING_MAINSTREAM_FALLBACK=false）。
	pins := []string(nil)
	if d.overrideStore != nil {
		pins = d.overrideStore.GetPins(task, prof)
	}
	var tierFailoverModels []string
	if store := d.workTypeRouteStore; store != nil {
		routes := store.routesForPolicy(task, requestedWorkType)
		if learningActive {
			tierFailoverModels = store.tierFailoverModelsWithRoutes(recommended, routes)
		}
		recommended = store.applyTierPolicyWithRoutes(recommended, routes, append(pins, rolePrefs...))
	}

	// Step 3b（R48, 2026-09-20）: role × kind promotion —— work-type tier
	// policy 之后、pin promote 之前插入，admin pin 仍是最强约束。
	// 仅 AUTO_ROLE_ROUTING_ENABLED 开启 + 子代理角色（worker/planner/
	// orchestrator）时介入；偏好列表中首个在候选池的模型提升到首位，
	// 整层皆不在则由 R52 兜底层接住（主流池），两层皆无才静默让位。
	// flag-off / main / unknown 路径零改动（字节级不变）。
	preRoleWinner := ""
	if len(recommended) > 0 {
		preRoleWinner = recommended[0].Candidate.CanonicalName
	}
	roleFallbackLayer := ""
	if len(rolePrefs) > 0 {
		if promoted, hit := promoteFirstPresent(recommended, rolePrefs); hit != "" {
			recommended = promoted
			roleFallbackLayer = layerName(rolePlan.layerOf(hit))
			// R53: 埋点与审计字段同源（同一个 layerName 结果），只在本
			// 路径命中时递增——rolePrefs 非空即 role 路由已介入，无需
			// 再查 flag（resolveRolePrefs 在 flag-off 时返回空 plan）。
			recordRoleFallbackLayer(roleFallbackLayer)
			if hit != preRoleWinner {
				routingSource = "role_route"
				tierFailoverModels = withRoleFailoverHead(tierFailoverModels, rolePrefs, recommended)
			}
		}
	}

	beforePinWinner := ""
	if len(recommended) > 0 {
		beforePinWinner = recommended[0].Candidate.CanonicalName
	}
	if d.overrideStore != nil {
		recommended = d.overrideStore.PromotePins(recommended, task, prof)
	}
	if len(recommended) > 0 && recommended[0].Candidate.CanonicalName != beforePinWinner {
		routingSource = "override_pin"
		tierFailoverModels = withRoleFailoverHead(tierFailoverModels, []string{recommended[0].Candidate.CanonicalName}, recommended)
	}
	if len(recommended) > resultTopN {
		recommended = recommended[:resultTopN]
	}

	if len(recommended) == 0 {
		return nil, errors.New("autoroute: no candidates match task type " + string(cls.Primary))
	}

	winner := recommended[0]
	if winner.Breakdown.RouteTier == "learned" && routingSource != "override_pin" && routingSource != "role_route" {
		routingSource = "work_type_route"
	}

	decision := &Decision{
		ChosenModel:        winner.Candidate.CanonicalName,
		ChosenCredentialID: winner.Candidate.CredentialID,
		ChosenRawModel:     winner.Candidate.RawModel,
		TaskType:           cls.Primary,
		Confidence:         cls.Confidence,
		Profile:            profile,
		Classifier:         cls.Classifier,
		Reason:             cls.Reason,
		ExternalUsage:      cls.ExternalUsage,
		CandidatesTopN:     recommended,
		TierFailoverModels: tierFailoverModels,
		// 根修 5：宽退路池（48h 热度榜 LIMIT 32）——V1 与 V2 同款字段语义，
		// 避免 V1/V2 退路能力分叉（V1 不是默认路径，但字段契约一致）。
		ReselectCandidates: reselectCandidatesForAccessor(ctx, d.index, winner.Candidate.CanonicalName, ReselectPoolLimit),
		DecidedAt:          time.Now(),
		RoutingSource:      routingSource,
		RoleFallbackLayer:  roleFallbackLayer,
		// ★ 2026-11-17 审计轮 P1（F-AUTO-02）：第二层「确认」结论**进程内**保留。
		//	不进响应头 / 不进 auto_decision JSONB（审计视图字节级不变）。
		Layer1TaskType:  cls.Layer1TaskType,
		Layer2Confirmed: cls.Layer2Confirmed,
	}
	// R48: role 路由审计字段（flag 开启时；无论是否命中提升都记录观察值）。
	if d.roleRoutingActive() {
		decision.SessionRole = string(normalizeAgentRole(sigs.AgentRole))
		decision.TaskKind = string(normalizeTaskKind(roleKind))
	}

	// V3 Tier Selection (2026-11-15): Perform tier-based model filtering if enabled.
	// Priority: X-Gw-Model-Tier header > Agent depth >= 2 > Tenant config > Global config > Default
	// Extract from context (set by maybeResolveAuto via X-Gw-Agent-Depth header).
	if d.tierSelector != nil {
		if flags := GetFeatureFlags(); flags != nil && flags.EnableTierSelection {
			agentDepth := agentDepthFromContext(ctx)
			tierInput := TierSelectionInput{
				TaskType:   cls.Primary,
				Confidence: cls.Confidence,
				AgentDepth: agentDepth,
				TenantID:   "", // Populated from apiKeyID if needed
				HeaderTier: "", // Will be extracted from request headers in handler
			}
			if tierResult, err := d.tierSelector.SelectTier(ctx, tierInput); err == nil && tierResult != nil {
				decision.Tier = tierResult.Tier
				decision.TierReason = tierResult.Reason
				decision.TierSource = tierResult.ConfigSource
				// The learned recovery plan already contains the canonical
				// model names required by dispatch.
				if len(decision.TierFailoverModels) == 0 {
					decision.TierFailoverModels = tierResult.FallbackTiers
				}
			}
		}
	}

	d.annotateTreatment(ctx, apiKeyID, decision)
	d.populateShadow(ctx, sigs, decision)
	// P2.2: fire-and-forget feedback for the learning loop (fresh decisions only).
	d.recordFeedbackAsync(ctx, decision, apiKeyID, sessionID, sigs.ClientType)

	// A refresh may have supplied learned routes after the cache check.
	if useIntentCache && winner.Breakdown.RouteTier != "learned" {
		cachedPut := CachedIntent{
			TaskType:     decision.TaskType,
			WorkType:     requestedWorkType,
			ChosenModel:  decision.ChosenModel,
			CredentialID: decision.ChosenCredentialID,
			Profile:      decision.Profile,
			Confidence:   decision.Confidence,
			Classifier:   decision.Classifier,
		}
		// R48: 角色/任务类型随 intent 缓存（flag 开启时），跨轮复用不退化。
		if d.roleRoutingActive() {
			cachedPut.Role = normalizeAgentRole(sigs.AgentRole)
			cachedPut.Kind = normalizeTaskKind(roleKind)
			cachedPut.RoleFallbackLayer = roleFallbackLayer
		}
		d.intentCache.Put(sessionID, cachedPut)
	}

	return decision, nil
}

// roleRoutingActive 报告 R48 role 路由是否具备生效条件：
// flag 开启 + router 已装配。集中的判定点（缓存路径/promotion/审计字段
// 三处共用），保证 flag-off 时三条路径行为完全一致。
func (d *Decider) roleRoutingActive() bool {
	if d == nil || d.roleLLMRouter == nil {
		return false
	}
	if flags := GetFeatureFlags(); flags == nil || !flags.AutoRoleRoutingEnabled {
		return false
	}
	return true
}

// rolePrefPlan 是 R52 引入的 role 偏好解析结果。prefs 是**逐层展开**后的
// 有序列表：前 kindLayerLen 个是 kind 偏好层，其后是主流兜底层。
// 记长度而不是记层切片，是为了让 layerOf 用一次索引比较回答"命中第几层"
// ——layerOf 是纯函数，两条决策路径（V1/V2）共用同一口径，不会分叉。
type rolePrefPlan struct {
	kind         TaskKind
	prefs        []string
	kindLayerLen int
}

// layerOf 返回命中模型所在的层：1 = kind 偏好层，2 = 主流兜底层，
// 0 = 不在计划内（调用方不该拿到这种 hit）。
func (p rolePrefPlan) layerOf(hit string) int {
	if hit == "" {
		return 0
	}
	for i, name := range p.prefs {
		if name != hit {
			continue
		}
		if i < p.kindLayerLen {
			return 1
		}
		return 2
	}
	return 0
}

// layerName 把层号渲染成 Decision.RoleFallbackLayer 的取值。
// 取值常量（RoleLayerKind / RoleLayerMainstream）与 Prometheus 埋点共用，
// 避免"审计字段写 kind、指标记 mainstream"这类分叉——那会让告警在
// 真实的整层掉线上保持沉默。
func layerName(layer int) string {
	switch layer {
	case 1:
		return RoleLayerKind
	case 2:
		return RoleLayerMainstream
	default:
		return ""
	}
}

// resolveRolePrefs 是 role 偏好解析的**单一点**：kind 判定 → SelectLLM →
// （可选）追加主流兜底层。V1/V2 两条决策路径都必须走这里，任何一条自己
// 拼偏好表都会让"逐层回退"口径分叉。
//
// 兜底层默认开启（AutoRoleMainstreamFallback），因此每个 kind 的最终
// 偏好都至少有一层主流模型可落：轻量层整层不可用时不再静默让位。
func (d *Decider) resolveRolePrefs(sigs ClassificationSignals) rolePrefPlan {
	if !d.roleRoutingActive() {
		return rolePrefPlan{}
	}
	kind := ClassifyTaskKind(sigs)
	prefs := d.roleLLMRouter.SelectLLM(normalizeAgentRole(sigs.AgentRole), kind)
	kindLayerLen := len(prefs)
	if d.roleMainstreamFallbackActive() {
		prefs = withMainstreamFallback(prefs)
	}
	return rolePrefPlan{kind: kind, prefs: prefs, kindLayerLen: kindLayerLen}
}

// roleMainstreamFallbackActive 报告主流兜底层是否启用。与
// roleRoutingActive 一样只读全局 flags，不做 nil 之外的额外判断——父开关
// 由调用顺序保证（resolveRolePrefs 先判 roleRoutingActive）。
func (d *Decider) roleMainstreamFallbackActive() bool {
	if d == nil {
		return false
	}
	flags := GetFeatureFlags()
	if flags == nil {
		return false
	}
	return flags.AutoRoleMainstreamFallback
}

// normalizeAgentRole 把空值/非法值统一为 RoleUnknown（信号字段零值是 ""，
// 与枚举的 "unknown" 语义相同，比较前先归一）。
func normalizeAgentRole(r AgentRole) AgentRole {
	if r == "" {
		return RoleUnknown
	}
	return r
}

// normalizeTaskKind 同 normalizeAgentRole：空值归一为 KindUnknown，
// 保证审计字段在新鲜决策与缓存命中两条路径上形态一致。
func normalizeTaskKind(k TaskKind) TaskKind {
	if k == "" {
		return KindUnknown
	}
	return k
}

type shadowResult struct {
	classification *Classification
	vector         []float32
}

func (d *Decider) populateShadow(ctx context.Context, sigs ClassificationSignals, decision *Decision) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.shadowMu.RLock()
	classifier := d.shadowClassifier
	rate := d.shadowSampleRate
	slots := d.shadowSlots
	d.shadowMu.RUnlock()
	if classifier == nil || rate <= 0 || randomFloat64() >= rate {
		return
	}
	if slots == nil {
		d.shadowMu.Lock()
		if d.shadowSlots == nil {
			d.shadowSlots = make(chan struct{}, 32)
		}
		slots = d.shadowSlots
		d.shadowMu.Unlock()
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		slog.Warn("autoroute: embedding shadow capacity exhausted")
		return
	}

	shadowCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	result := make(chan shadowResult, 1)
	errCh := make(chan error, 1)
	go func() {
		if embedding, ok := classifier.(*EmbeddingClassifier); ok {
			classification, vector, err := embedding.ClassifyWithVector(shadowCtx, sigs)
			if err != nil {
				errCh <- err
				return
			}
			result <- shadowResult{classification: classification, vector: vector}
			return
		}
		classification, err := classifier.Classify(shadowCtx, sigs)
		if err != nil {
			errCh <- err
			return
		}
		result <- shadowResult{classification: classification}
	}()

	select {
	case shadow := <-result:
		if shadow.classification == nil || !isValidTaskType(shadow.classification.Primary) {
			slog.Warn("autoroute: embedding shadow returned invalid classification")
			return
		}
		decision.EmbeddingShadowTask = string(shadow.classification.Primary)
		decision.EmbeddingShadowSimilarity = shadow.classification.Confidence
		if len(shadow.vector) > 0 {
			if embedding, ok := classifier.(*EmbeddingClassifier); ok {
				go func() {
					updateCtx, updateCancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer updateCancel()
					if err := embedding.UpdateCentroidEMA(updateCtx, decision.TaskType, shadow.vector); err != nil {
						slog.Warn("autoroute: embedding shadow EMA update failed", "error", err)
					}
				}()
			}
		}
	case err := <-errCh:
		slog.Warn("autoroute: embedding shadow classify failed", "error", err)
	case <-shadowCtx.Done():
		slog.Warn("autoroute: embedding shadow timed out", "error", shadowCtx.Err())
	}
}

// randomFloat64 is isolated for deterministic replacement in tests if needed.
func randomFloat64() float64 { return rand.Float64() }

// resolveProfile applies the profile precedence:
//
//  1. X-Gw-Auto-Profile header (if valid)
//  2. Sticky entry for apiKeyID (if not expired)
//  3. DefaultProfile (ProfileSmart by default)
//
// Side effect: if the header overrides a stale sticky entry, persist the
// new value via ProfileStore.Put (best-effort, error swallowed).
func (d *Decider) resolveProfile(ctx context.Context, apiKeyID int, header string) Profile {
	// (1) Header override
	if h := normaliseProfile(header); h != "" {
		// v2.0.3 audit fix #18: skip sticky write for api_key_id=0
		// (unauthenticated requests, e.g. ad-hoc curl). Avoids polluting
		// the sticky table with junk entries.
		if apiKeyID > 0 && d.profileStore != nil {
			if err := d.profileStore.Put(ctx, apiKeyID, h, d.StickyTTL); err != nil {
				slog.Warn("autoroute: sticky profile write failed",
					"error", err, "api_key_id", apiKeyID, "profile", h)
			}
		} else if h != "" && apiKeyID == 0 {
			slog.Debug("autoroute: header profile set but api_key_id=0, sticky not persisted",
				"profile", h)
		}
		return h
	}
	// (2) Sticky entry
	if apiKeyID > 0 && d.profileStore != nil {
		if p, ok := d.profileStore.Get(ctx, apiKeyID); ok {
			return p
		}
	}
	// (3) Default
	return d.DefaultProfile
}

// normaliseProfile trims and lowercases the header value, validating
// it against AllProfiles. Returns "" if invalid.
func normaliseProfile(raw string) Profile {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	for _, p := range AllProfiles {
		if string(p) == s {
			return p
		}
	}
	return ""
}

// classify runs the heuristic, then escalates to LLM fallback if needed.
//
// Task hint precedence:
//
//   - If taskHint is provided (X-Gw-Task-Hint header) and is a valid
//     TaskType, skip heuristic entirely (high trust in client hint).
//   - Otherwise run heuristic; if confidence < threshold and LLM
//     fallback is configured, escalate.
//
// Errors:
//   - Task hint invalid → ignored, falls through to heuristic
//   - Heuristic error → return error（不升级 LLM：本地信号都解析失败时
//     外部分类器更无从下手；由 Decide/DecideV2 兜 default chat）
//   - LLM error       → fail-open 保留 heuristic 结果（低置信度），不向调用方传错
func (d *Decider) classify(ctx context.Context, sigs ClassificationSignals, hint TaskType) (*Classification, error) {
	if isValidTaskType(hint) {
		return &Classification{
			Primary:    hint,
			Confidence: 0.9, // trusted client hint
			Classifier: "heuristic",
			Reason:     "client-provided task hint",
		}, nil
	}
	if d.classifier == nil {
		return nil, fmt.Errorf("no classifier configured")
	}
	cls, err := d.classifier.Classify(ctx, sigs)
	if err != nil {
		return nil, fmt.Errorf("heuristic: %w", err)
	}
	if cls.Confidence >= d.effectiveLLMThreshold() {
		return cls, nil
	}
	if d.fallback == nil {
		slog.Debug("autoroute: low confidence, no LLM fallback",
			"confidence", cls.Confidence,
			"task", cls.Primary,
		)
		return cls, nil
	}
	slog.Info("autoroute: escalating to LLM fallback",
		"heuristic_confidence", cls.Confidence,
		"heuristic_task", cls.Primary,
	)
	llmCls, llmErr := d.fallback.Classify(ctx, sigs)
	if llmErr != nil {
		// ★ 2026-11-17 审计轮 P2（F-AUTO-07）：**禁用态不该报 WARN**。
		//
		//	默认部署没有配 LLMGatewayAutoLLMEndpoint ⇒ DisabledCaller 恒返回
		//	ErrLLMDisabled ⇒ 原实现对**每个**低置信请求都打
		//	「escalating to LLM fallback」(Info) + 「LLM fallback failed」(Warn)
		//	⇒ 一条**看起来像故障**的 WARN 刷屏 ⇒ 运维会误判为事故。
		//	⇒ 禁用态降到 Debug，并把 outcome 记成 disabled（与指标口径一致）。
		if errors.Is(llmErr, ErrLLMDisabled) {
			slog.Debug("autoroute: LLM fallback disabled by configuration; keeping heuristic result",
				"heuristic_confidence", cls.Confidence,
				"heuristic_task", cls.Primary,
			)
			RecordLLMConfirmMetric(string(cls.Primary), "disabled")
			return cls, nil
		}
		// LLM fallback failed → return heuristic result at low confidence
		slog.Warn("autoroute: LLM fallback failed", "error", llmErr)
		RecordLLMConfirmMetric(string(cls.Primary), "fallback_failed")
		return cls, nil
	}
	// R44: fallback 结果低于升级阈值时保留 heuristic winner。
	//
	// ★ 2026-11-17 审计轮 P1（F-AUTO-03）：这道门此前对 LLM 槽**恒不触发**，
	//
	//	因为 LLM 槽恒返硬编码 0.85（默认阈值 0.7）⇒
	//	「任何被解析出来的答案」都能替换本地启发式并经 intentCache 粘住整个会话。
	//	⇒ 现在第二层的置信度由**匹配质量**决定（exact 0.85 / alias 0.80 /
	//	  fuzzy 0.55）⇒ 模糊匹配出来的答案（0.55）**过不了门** ⇒
	//	  保留第一层。这道门第一次成为真正的护栏。
	if llmCls.Confidence < d.effectiveLLMThreshold() {
		slog.Info("autoroute: fallback confidence below threshold, keeping heuristic result",
			"fallback_classifier", llmCls.Classifier,
			"fallback_confidence", llmCls.Confidence,
			"threshold", d.effectiveLLMThreshold(),
			"heuristic_task", cls.Primary,
		)
		RecordLLMConfirmMetric(string(cls.Primary), "below_threshold")
		return cls, nil
	}

	// ★ 2026-11-17 审计轮 P1（F-AUTO-02）：**确认语义**。
	//
	//	第二层现在不只「替换」第一层，而是**对照**第一层给出结论：
	//	  · 第二层答的任务类型 == 第一层 ⇒ **确认**（confirmed）；
	//	  · 第二层答的任务类型 != 第一层 ⇒ **推翻**（overturned）。
	//	两者的第一层结论都被保留（进程内字段）⇒
	//	「第二层到底确认了没有」这个问题**现在可以被回答**，
	//	而这正是 PI 智能体被要求承担的职责。
	confirmed := llmCls.Primary == cls.Primary
	llmCls.Layer1TaskType = cls.Primary
	llmCls.Layer1Confidence = cls.Confidence
	llmCls.Layer2TaskType = llmCls.Primary
	llmCls.Layer2Confirmed = confirmed

	outcome := "overturned"
	if confirmed {
		outcome = "confirmed"
	}
	RecordLLMConfirmMetric(string(llmCls.Primary), outcome)
	slog.Info("autoroute: second layer verdict",
		"layer1_task", cls.Primary,
		"layer1_confidence", cls.Confidence,
		"layer2_task", llmCls.Primary,
		"layer2_confidence", llmCls.Confidence,
		"layer2_quality", llmCls.Layer2Quality,
		"confirmed", confirmed,
	)
	return llmCls, nil
}

func isValidTaskType(t TaskType) bool {
	for _, v := range AllTaskTypes {
		if v == t {
			return true
		}
	}
	return false
}

// ProfileStore is the persistence interface used by Decider for sticky
// profile memory. Implemented by a DB-backed store (PostgreSQL +
// in-memory cache) wired in cmd/gateway/main.go.
//
// Get returns (profile, true) when a non-expired entry exists for the
// api key. (profile, false) means no sticky state — caller should fall
// back to DefaultProfile.
//
// Put is best-effort — errors are logged but do not block the request.
type ProfileStore interface {
	Get(ctx context.Context, apiKeyID int) (Profile, bool)
	Put(ctx context.Context, apiKeyID int, p Profile, ttl time.Duration) error
}

// DBProfileStore is the production-grade, multi-instance-safe
// implementation of ProfileStore. Sticky state is persisted to the
// api_key_auto_profile table (added in v2.0.0 SQL migration).
//
// A small in-process cache (1-minute TTL) absorbs the hot path so we
// do not hammer PG on every request. After 1 min, the cache is
// considered stale and we re-read from DB.
//
// v2.0.3 audit fix #14: replaced MemoryProfileStore (single-process)
// for multi-instance deployments. MemoryProfileStore is still
// available for tests.
type DBProfileStore struct {
	pool *pgxpool.Pool

	// Cache with 1-minute TTL (so sticky preference survives at most
	// 1 minute across the cluster). For stronger consistency, set
	// cacheTTL=0 (always read from DB).
	cacheTTL time.Duration

	mu   sync.RWMutex
	rows map[int]cachedProfile
}

type cachedProfile struct {
	profile   Profile
	expiresAt time.Time
}

// NewDBProfileStore wires the DB-backed store. pool is required.
// cacheTTL is the local cache window; default 1 minute.
func NewDBProfileStore(pool *pgxpool.Pool) *DBProfileStore {
	return &DBProfileStore{
		pool:     pool,
		cacheTTL: 1 * time.Minute,
		rows:     make(map[int]cachedProfile),
	}
}

// Get implements ProfileStore.
//
// Order of operations:
//  1. Check in-process cache (RLock). If fresh, return.
//  2. If miss or stale, query api_key_auto_profile.
//  3. If found, update cache and return.
//  4. If not found, return "" + false (caller falls back to default).
func (s *DBProfileStore) Get(ctx context.Context, apiKeyID int) (Profile, bool) {
	if apiKeyID <= 0 {
		return "", false
	}

	// 1. Cache check
	s.mu.RLock()
	e, ok := s.rows[apiKeyID]
	s.mu.RUnlock()
	if ok && time.Now().Before(e.expiresAt) {
		return e.profile, true
	}

	// 2. DB read
	var profile string
	err := s.pool.QueryRow(ctx, `
		SELECT profile FROM api_key_auto_profile
		WHERE api_key_id = $1
	`, apiKeyID).Scan(&profile)
	if err != nil {
		// No row or DB error. We log the error but return false so
		// the caller falls back to default. Caching an empty profile
		// would mask DB outages.
		if !errors.Is(err, pgxNoRows()) {
			slog.Warn("DBProfileStore.Get query failed", "error", err, "api_key_id", apiKeyID)
		}
		return "", false
	}

	p := Profile(profile)
	s.setCache(apiKeyID, p)
	return p, true
}

// Put implements ProfileStore. Upserts the row and updates the local
// cache so subsequent reads in this process are immediate.
func (s *DBProfileStore) Put(ctx context.Context, apiKeyID int, p Profile, ttl time.Duration) error {
	if apiKeyID <= 0 {
		return fmt.Errorf("api_key_id must be > 0")
	}
	if p != ProfileSmart && p != ProfileSpeedFirst && p != ProfileCostFirst {
		return fmt.Errorf("invalid profile: %q", p)
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO api_key_auto_profile (api_key_id, profile, first_chosen_at, last_used_at, updated_at)
		VALUES ($1, $2, NOW(), NOW(), NOW())
		ON CONFLICT (api_key_id) DO UPDATE SET
		    profile = EXCLUDED.profile,
		    last_used_at = NOW(),
		    updated_at = NOW()
	`, apiKeyID, p)
	if err != nil {
		return fmt.Errorf("upsert sticky profile: %w", err)
	}
	s.setCache(apiKeyID, p)
	return nil
}

func (s *DBProfileStore) setCache(apiKeyID int, p Profile) {
	s.mu.Lock()
	s.rows[apiKeyID] = cachedProfile{
		profile:   p,
		expiresAt: time.Now().Add(s.cacheTTL),
	}
	s.mu.Unlock()
}

// pgxNoRows returns the sentinel error for "no rows" from pgx so we
// can detect the not-found case without an import cycle.
func pgxNoRows() error {
	return errPgxNoRows
}

var errPgxNoRows = errors.New("no rows in result set")

// MemoryProfileStore is a process-local implementation of ProfileStore.
// Suitable for single-instance deployments and tests. For multi-instance
// deployments, swap in a DB-backed implementation that reads from
// api_key_auto_profile (see docs/2026-06-15-auto-route-mode.sql).
//
// Concurrency: protected by sync.RWMutex. Entries are removed lazily on
// read (no background cleanup goroutine — saves 1 goroutine per process).
type MemoryProfileStore struct {
	entries map[int]memoryProfileEntry
	mu      sync.RWMutex
	now     func() time.Time // injectable for tests
}

type memoryProfileEntry struct {
	profile   Profile
	expiresAt time.Time
}

// NewMemoryProfileStore constructs an empty in-memory store.
func NewMemoryProfileStore() *MemoryProfileStore {
	return &MemoryProfileStore{
		entries: make(map[int]memoryProfileEntry),
		now:     time.Now,
	}
}

// Get implements ProfileStore.
func (s *MemoryProfileStore) Get(_ context.Context, apiKeyID int) (Profile, bool) {
	s.mu.RLock()
	e, ok := s.entries[apiKeyID]
	s.mu.RUnlock()
	if !ok {
		return "", false
	}
	if s.now().After(e.expiresAt) {
		// Expired — lazy delete
		s.mu.Lock()
		delete(s.entries, apiKeyID)
		s.mu.Unlock()
		return "", false
	}
	return e.profile, true
}

// Put implements ProfileStore.
func (s *MemoryProfileStore) Put(_ context.Context, apiKeyID int, p Profile, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[apiKeyID] = memoryProfileEntry{
		profile:   p,
		expiresAt: s.now().Add(ttl),
	}
	return nil
}

// promoteCanonical (M2): move matched candidate to front; no-op if absent.
func promoteCanonical(candidates []ScoredCandidate, model string) []ScoredCandidate {
	if model == "" || len(candidates) == 0 {
		return candidates
	}
	idx := -1
	for i, c := range candidates {
		if c.Candidate.CanonicalName == model {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return candidates
	}
	out := make([]ScoredCandidate, 0, len(candidates))
	out = append(out, candidates[idx])
	out = append(out, candidates[:idx]...)
	out = append(out, candidates[idx+1:]...)
	return out
}
