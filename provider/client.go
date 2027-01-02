package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/credentialfpslot"
	"github.com/kaixuan/llm-gateway-go/domains/credential"
	"github.com/kaixuan/llm-gateway-go/internal/balancenorm"
	"github.com/kaixuan/llm-gateway-go/internal/dbrows"
	"github.com/kaixuan/llm-gateway-go/internal/endpointselect"
	redissafe "github.com/kaixuan/llm-gateway-go/internal/redis"
	"github.com/kaixuan/llm-gateway-go/modelname"
	"github.com/kaixuan/llm-gateway-go/provider/catalog"
	"github.com/kaixuan/llm-gateway-go/secret"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	"github.com/kaixuan/llm-gateway-go/internal/probemode"
)

// Suspicious-exit metrics. Registered once at package init so the
// default Prometheus registry surfaces them via the gateway's existing
// /metrics handler with no further wiring.
//
// outcome labels:
//
//	"dispatched"  — Redis state was suspicious and we fired an async
//	                 DB UPDATE to flip it to "recovering".
//	"noop"         — Redis was empty / state wasn't suspicious.
//	"db_error"     — dispatched, but the async DB UPDATE failed.
//	"cache_error"  — DB UPDATE succeeded, but the cache re-write failed.
//	"no_writer"    — Redis matched suspicious but the async hook was nil
//	                 (test-only path).
//
// suspiciousExitDBDurationSeconds is a histogram of the synchronous DB
// UPDATE inside the async goroutine. The bucket layout is tuned for the
// observed working envelope (50ms p99 target, 1s hard timeout):
//
//	5ms, 10ms, 25ms, 50ms, 100ms, 250ms, 500ms, 1s, 2.5s, 5s
//
// Operators should alert on p99 > 250ms for sustained periods — anything
// beyond that means the async DB UPDATE is in danger of hitting the 1s
// hard timeout and missing the suspicious→recovering transition.
var (
	suspiciousExitOnce       sync.Once
	suspiciousExits          *prometheus.CounterVec
	suspiciousExitDBDuration prometheus.Histogram
)

func registerSuspiciousExitMetrics() {
	suspiciousExitOnce.Do(func() {
		suspiciousExits = prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "llmgw_suspicious_exits_total",
				Help: "Total routing-layer suspicious-exit dispatches and async-write outcomes.",
			},
			[]string{"outcome"},
		)
		suspiciousExitDBDuration = prometheus.NewHistogram(
			prometheus.HistogramOpts{
				Name: "llmgw_suspicious_exit_db_duration_seconds",
				Help: "Wall-clock duration of the async model_probe_state UPDATE during suspicious-exit dispatch.",
				Buckets: []float64{
					0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5,
				},
			},
		)
		prometheus.MustRegister(suspiciousExits, suspiciousExitDBDuration)
	})
}

func init() { registerSuspiciousExitMetrics() }

func recordSuspiciousExit(outcome string) {
	if suspiciousExits == nil {
		return
	}
	suspiciousExits.WithLabelValues(outcome).Inc()
}

func recordSuspiciousExitDBDuration(seconds float64) {
	if suspiciousExitDBDuration == nil {
		return
	}
	suspiciousExitDBDuration.Observe(seconds)
}

// BindingRawModel returns the model_offers identity used for routing state.
// RawModel is the outbound request name and can be shared by several bindings.
// State keyed by RawModel would merge their independent health telemetry.
func (c Candidate) BindingRawModel() string {
	if strings.TrimSpace(c.OfferRawModel) != "" {
		return strings.TrimSpace(c.OfferRawModel)
	}
	return strings.TrimSpace(c.RawModel)
}

type Candidate struct {
	// DirectLocal is a database fact, never accepted from serialized input.
	DirectLocal bool `json:"-"`
	// OmniFreeRank is one-based for explicit routing modes. Zero retains normal load balancing.
	OmniFreeRank     int    `json:"-"`
	CredentialID     int    `json:"credential_id"`
	ProviderID       int    `json:"provider_id"`
	BaseURL          string `json:"base_url"`
	Protocol         string `json:"protocol"`
	CatalogCode      string `json:"catalog_code"`
	Tier             int    `json:"tier"`
	Weight           int    `json:"weight"`
	RawModel         string `json:"model_name"`               // upstream name: COALESCE(outbound_model_name, raw_model_name)
	OfferRawModel    string `json:"raw_model_name,omitempty"` // mo.raw_model_name for transform templates
	StandardizedName string `json:"standardized_name"`
	CanonicalID      *int   `json:"canonical_id,omitempty"`
	// Residency is the model catalog's residency tag
	// (local | domestic_cloud | overseas | unknown), read from
	// models_canonical.residency. It is a fact for the P5 egress gate; the
	// gate itself lives in the security kernel, not in routing.
	Residency        string  `json:"residency"`
	SuccessRate      float64 `json:"success_rate"`
	P95LatencyMs     int     `json:"p95_latency_ms"`
	P50LatencyMs     int     `json:"p50_latency_ms"` // 2026-07-20: 用于 concurrency-aware latency scoring
	ConcurrencyLimit *int    `json:"concurrency_limit"`
	// FpSlotLimit is the fingerprint slot pool size — how many distinct
	// virtual user identities this credential can simulate. Conceptually
	// INDEPENDENT from ConcurrencyLimit (which controls in-flight request
	// count). 0 = unlimited fingerprint pool. Used by credentialfpslot
	// Manager.Acquire as the pool size when picking a stable identity.
	FpSlotLimit *int `json:"fp_slot_limit,omitempty"`
	// 2026-07-15: per-credential client-side RPM cap (migration 407).
	// nil/0 = unlimited (default for paid credentials). Free-pool
	// credentials auto-populate from the free-pool template rpmLimit.
	// Enforced by domains/credential/limiter.go in AcquireAll.
	RPMLimit *int `json:"rpm_limit,omitempty"`
	// 479: 并发/限流模式与队列参数（见 docs/会话优化v2/57）。
	// concurrency: 用 ConcurrencyLimit 做 in-flight 上限; rpm: 用 RPMLimit 做令牌桶;
	// tpm: 用 TPMLimit 做令牌桶(发送前预估 token); disabled: 不限流。
	// 由 domains/dispatch 的凭据队列调速器消费。
	ConcurrencyMode string   `json:"concurrency_mode,omitempty"`
	TPMLimit        *int     `json:"tpm_limit,omitempty"`
	MaxQueueDepth   *int     `json:"max_queue_depth,omitempty"`
	MaxQueueWaitMS  *int     `json:"max_queue_wait_ms,omitempty"`
	BalanceUSD      *float64 `json:"balance_usd"`
	// PlanQuotaUsedPercent mirrors credentials.plan_quota_used_percent — the
	// periodic-plan window utilization (5h / 7d, 0..100) written by the
	// balance-floor / quota probes (zhipu, minimax) and 429-based passive
	// inference. nil = no probe data. Consumed by the router's plan-quota
	// penalty (2026-09-19 cost-aware routing): prefer plan credentials with
	// more remaining window quota so sunk plan cost is used up, without
	// burning any single 5h/weekly window to exhaustion.
	PlanQuotaUsedPercent *float64 `json:"plan_quota_used_percent,omitempty"`
	// Migration 1017 balance routing metadata (enriched in
	// enrichCandidateBalance; nil/empty on pre-migration rows). When all of
	// these are absent, the router keeps the legacy balance penalty formula.
	BalanceExpiringUSD    *float64                 `json:"balance_expiring_usd,omitempty"`
	BalanceExpiresAt      *time.Time               `json:"balance_expires_at,omitempty"`
	BalancePeriodValueUSD *float64                 `json:"balance_period_value_usd,omitempty"`
	BalanceSpendMode      string                   `json:"balance_spend_mode,omitempty"`
	PlanQuotaWindows      []balancenorm.PlanWindow `json:"plan_quota_windows,omitempty"`
	BalanceAvgRequestUSD  *float64                 `json:"balance_avg_request_usd,omitempty"`
	BalanceDailySpendUSD  *float64                 `json:"balance_daily_spend_usd,omitempty"`
	CircuitState          string                   `json:"circuit_state"`
	AvailabilityState     string                   `json:"availability_state"`
	QuotaState            string                   `json:"quota_state"`
	LifecycleStatus       string                   `json:"lifecycle_status"`
	Routable              bool                     `json:"runtime_routable"`
	BlockReason           *string                  `json:"runtime_block_reason"`
	PriceInPer1M          *float64                 `json:"unit_price_in_per_1m"`
	PriceOutPer1M         *float64                 `json:"unit_price_out_per_1m"`
	CacheReadPricePer1M   *float64                 `json:"cache_read_price_per_1m"`
	CacheWritePricePer1M  *float64                 `json:"cache_write_price_per_1m"`
	SupportsPromptCache   bool                     `json:"supports_prompt_cache"`
	CacheMode             string                   `json:"cache_mode"`
	ManualPriority        int                      `json:"manual_priority"`
	// Priority is the explicit operator priority flag on a credential-model
	// binding. It is additive to ManualPriority: routing keeps ManualPriority
	// ordering while callers can surface this boolean in admin projections.
	Priority            bool    `json:"priority"`
	ActiveSessions      int     `json:"active_sessions"`
	ConsecutiveFailures int     `json:"consecutive_failures"`
	CompositeScore      float64 `json:"composite_score"`
	Currency            string  `json:"currency"`
	BillingMode         string  `json:"billing_mode"`

	DynamicPriority *float64 `json:"dynamic_priority,omitempty"`

	// ContextWindow is the upstream model's context window in tokens. Precedence
	// (migration 523): credential×model override (credential_model_bindings
	// .context_window_override) > canonical override (models_canonical
	// .context_window_override) > canonical base (models_canonical.context_window).
	// Used by the Q1/Q2/Q3 client-side context trim path
	// (transformation.CompressMessagesIfNeeded). nil means "unknown" — in which
	// case the trim path is a no-op.
	ContextWindow *int `json:"context_window,omitempty"`
	// SupportsNativeResponses is an opt-in binding capability for verified
	// non-stream native Responses request/response handling. Streaming remains
	// disabled until a separate SSE capability is implemented and verified.
	SupportsNativeResponses bool `json:"supports_native_responses,omitempty"`
	// SupportsNativeResponsesKnown reports whether the binding actually HAS a
	// credential_model_capabilities row, as opposed to falling back to the
	// column default. The projection collapses "never backfilled" and
	// "backfilled with a negative verdict" into the same FALSE, so the bool
	// above cannot answer "do we have evidence?". This is the field that can.
	//
	// It exists for the degraded read path: when the Redis verdict store
	// cannot be read, the durable conclusion to fall back to is the SQL one,
	// and "no row" is a different answer from "row says false".

	// HalfOpen marks this candidate as a half-open fallback attempt: it was
	// retrieved from a secondary query when all normally-routable candidates
	// were unavailable (e.g. cooling, quota exhausted). The dispatcher should
	// give it one attempt, and if it succeeds, the credential will naturally
	// exit the cooling/unavailable state via the normal recovery path.
	// (2026-12-20: G4 半开兜底实施)
	HalfOpen                     bool `json:"half_open,omitempty"`
	SupportsNativeResponsesKnown bool `json:"supports_native_responses_known,omitempty"`
	// SupportsNativeResponsesStream is an independently verified native Responses SSE capability.
	SupportsNativeResponsesStream bool       `json:"supports_native_responses_stream,omitempty"`
	StreamMode                    StreamMode `json:"stream_mode"`
	// RoutedNodeState (2026-10-02, vapeur 遗留 #3) is the node-state the ROUTER
	// already read for this candidate, handed to the executor so the durable
	// Responses gate does not re-read the same key.
	//
	// Why a pointer to a *routing-time snapshot* and not a fresh read: the
	// router's filterHealthyNodes already issued one batched MGET covering every
	// candidate (router.go filterHealthyNodes). The executor's capability gate
	// then issued a second GET of the very same key, then a separate TIME.
	// Passing the already-fetched state removes that second GET.
	//
	// nil means "the router did not run a health filter for this candidate"
	// (authoritative URSM v2 path, FpSlots disabled, or the batch read failed
	// open). Callers MUST fall back to their own read when it is nil — nil is
	// "no snapshot", never "no verdict".
	//
	// json:"-" because this is a per-request routing artifact, not part of the
	// candidate's persisted/SQL-projected shape.
	RoutedNodeState *credentialfpslot.NodeState `json:"-"`
	APIKey          string                      `json:"-"`
	// APIKeys holds additional decrypted keys for multi-key rotation (beyond the
	// primary APIKey). nil/empty for single-key credentials. Index 0 in the
	// rotator corresponds to APIKey (primary); indices 1..N correspond here.
	APIKeys []string `json:"-"`
	// KeyRotator, when non-nil, enables per-credential multi-key round-robin
	// with health tracking. The executor calls ResolveKey before BuildRequest
	// and rewrites APIKey accordingly. nil for single-key credentials.
	KeyRotator *credential.KeyRotator `json:"-"`
	// QualityFixMode mirrors providers.quality_fix_mode (017_quality_fix_mode.sql).
	// Empty string is treated as "off" by every consumer; relay/stream.go
	// and routing/executor_chat.go both short-circuit when the value is
	// blank. Allowed values: "" (off), "off", "detect_only", "fix".
	QualityFixMode string `json:"quality_fix_mode,omitempty"`
	// RecentSuccessRate / RecentSamples are the live last-N success rate from
	// _request_logs (see recent_success_rate() in db/migrations/035). nil when
	// there are no recent samples; in that case the router falls back to the
	// static SuccessRate. Used by router.loadScore as a soft quality signal so
	// a failing-but-not-yet-excluded credential is de-prioritized before it
	// hits the hard-exclude threshold. Added 2026-06-22 (defect ③ soft layer).
	RecentSuccessRate *float64 `json:"recent_success_rate,omitempty"`
	RecentSamples     int      `json:"recent_samples,omitempty"`
	// RecentCacheRate / RecentCacheSamples (P1-B-③, audit 2026-10-28 §4) are
	// the token-weighted cached-input share over the same last-N business
	// rows (migration 915 recent_cache_hit_rate). Consumed by the router's
	// prompt-cache-aware score dimension: a credential whose upstream honors
	// prompt caching for this model is worth more than its raw price suggests
	// (discounted cached input + lower TTFT). nil/low samples = no signal →
	// the dimension is neutral for that candidate (fail-open).
	RecentCacheRate    *float64 `json:"recent_cache_rate,omitempty"`
	RecentCacheSamples int      `json:"recent_cache_samples,omitempty"`
	// NativeEndpoints is the supplier's full set of protocol endpoints
	// (provider_endpoint_protocols rows for this candidate's provider).
	// It feeds the endpointselect.Select() decision that drives the
	// r0924 supplier-protocol-optimization roadmap (§3.5): Stage 1A
	// (protocol+family match → passthrough) requires the per-endpoint
	// (protocol, base_url, vendor_native) quadruple; Stage 2 needs the
	// full vendor_native family group; Stage 4 falls back to the
	// primary (BaseURL, Protocol) above.
	//
	// Pre-r0924 callers that ignore this field see no behavior change
	// because endpointselect is only consulted when the FF_ENDPOINT_SELECTOR
	// flag is on (default off). Legacy dispatcher paths continue using
	// the primary BaseURL/Protocol pair as before.
	//
	// Nil/empty slice = legacy single-endpoint supplier (no
	// provider_endpoint_protocols rows). Select() handles this as the
	// Stage 4 fallback.
	NativeEndpoints []endpointselect.EndpointLite `json:"native_endpoints,omitempty"`
	// ModelFamily is the canonical family of the requested model
	// (models_canonical.family via the matched CTE), carried so the
	// dispatch-side selector call can pass a non-empty wantFamily —
	// wiring the selector's Stage 1B/2/3 family-match stages (A6).
	// Empty when the canonical row is missing or has no family set (the
	// column is NULL there — it is scanned through a *string, see the row
	// loop in loadCandidatesDB); Select() treats empty wantFamily exactly as
	// before (Stage 1C semantics).
	ModelFamily string `json:"model_family,omitempty"`
}

// CalcCost 是**死代码**：全仓零调用者（`grep -rn '\.CalcCost('` = 0）。
//
// 真实的成本计算在 domains/streaming.CalcCost，经 AssignRequestCost 调用
// （domains/streaming/handler.go:6619），价格同样取自本 Candidate 的
// PriceInPer1M 等字段。
//
// ★ 为什么留着它是个坑而不只是冗余：它与活的那份**语义不同**。
//
//	本函数（死）：pIn==0 && pOut==0 → return 0（浮点零，不是 nil）
//	             负值 → 截到 0
//	活的那份：   同样条件 → return nil（=「算不出来」）
//	             负值 → 2026-10-06 起同样 return nil + 记日志
//
// 「截到 0」与「算不出来」在账单上是两件相反的事：前者断言这次免费，
// 后者承认算不出。谁要是照着 docs 里的旧描述调用这个函数，会得到一个
// 与生产记账语义不同的答案，而且没有任何测试会发现（这里零判据覆盖）。
//
// 处置：删除与否是运营决定（它是导出符号，仓外可能有引用），先在此标注
// 真实出口。引用它的文档：docs/db-changelog.md:1563,1617 与
// docs/archive/process/ir-format-optimization/01-现状审计与修正.md:46。
func (c *Candidate) CalcCost(promptTokens, completionTokens int, cacheReadTokens, cacheWriteTokens *int) float64 {
	pIn := float64(0)
	if c.PriceInPer1M != nil {
		pIn = *c.PriceInPer1M
	}
	pOut := float64(0)
	if c.PriceOutPer1M != nil {
		pOut = *c.PriceOutPer1M
	}
	if pIn == 0 && pOut == 0 {
		return 0
	}
	promptCost := float64(promptTokens) * pIn
	if c.CacheReadPricePer1M != nil && cacheReadTokens != nil && *cacheReadTokens > 0 {
		promptCost -= float64(*cacheReadTokens) * pIn
		promptCost += float64(*cacheReadTokens) * *c.CacheReadPricePer1M
	}
	if c.CacheWritePricePer1M != nil && cacheWriteTokens != nil && *cacheWriteTokens > 0 {
		promptCost -= float64(*cacheWriteTokens) * pIn
		promptCost += float64(*cacheWriteTokens) * *c.CacheWritePricePer1M
	}
	cost := (promptCost + float64(completionTokens)*pOut) / 1_000_000.0
	// Prices come from ::float8 columns — a manually edited 'NaN' or a cache
	// price above the input price would otherwise yield NaN/negative cost that
	// propagates silently through billing and sorting.
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 {
		slog.Warn("cost computation out of range; clamped to 0",
			"provider_id", c.ProviderID, "credential_id", c.CredentialID, "raw_model", c.RawModel)
		return 0
	}
	return cost
}

func (c *Candidate) IsAvailable() bool {
	return c.UnavailableReason() == ""
}

// UnavailableReason returns a human-readable reason string when the
// candidate cannot be used, or "" if it is fully available.
//
// 2026-07-05 V25 fix: Changed from short-circuit evaluation to accumulating
// all failure reasons. This improves debuggability when multiple failure
// conditions are present (e.g., routing_blocked + quota_exhausted + circuit_open).
//
// Before V25: returned first reason only
// After V25: returns all reasons joined with "; "
func (c *Candidate) UnavailableReason() string {
	var reasons []string

	if !c.Routable {
		if c.BlockReason != nil && *c.BlockReason != "" {
			reasons = append(reasons, "routing_blocked:"+*c.BlockReason)
		} else {
			reasons = append(reasons, "routing_blocked")
		}
	}
	if c.LifecycleStatus != "" && c.LifecycleStatus != "active" {
		reasons = append(reasons, "lifecycle:"+c.LifecycleStatus)
	}
	// CircuitState is an asynchronous, lossy DB mirror of a per-process
	// breaker, not routing authority. Gating here can strand a healthy
	// credential after restart or prevent the live breaker from receiving
	// its half-open recovery probe. Keep the field for diagnostics; actual
	// admission is enforced by credential.Manager.Allow at dispatch.
	switch c.AvailabilityState {
	case "suspended":
		reasons = append(reasons, "availability:suspended")
	case "auth_failed":
		reasons = append(reasons, "availability:auth_failed")
	case "cooling":
		reasons = append(reasons, "availability:cooling")
	case "rate_limited":
		reasons = append(reasons, "availability:rate_limited")
	case "unreachable":
		reasons = append(reasons, "availability:unreachable")
	}
	switch c.QuotaState {
	case "balance_exhausted":
		reasons = append(reasons, "quota:balance_exhausted")
	case "permanently_exhausted":
		reasons = append(reasons, "quota:permanently_exhausted")
	case "periodic_exhausted":
		reasons = append(reasons, "quota:periodic_exhausted")
	}
	if c.BalanceUSD != nil && *c.BalanceUSD <= 0 {
		reasons = append(reasons, "balance:zero")
	}

	if len(reasons) == 0 {
		return ""
	}
	// Join multiple reasons with "; " for better debuggability
	return strings.Join(reasons, "; ")
}

type Policy struct {
	AlgorithmVersion        int `json:"algorithm_version"`
	RetryPerCredential      int `json:"retry_per_credential"`
	TierFallbackMax         int `json:"tier_fallback_max"`
	CircuitOpenSeconds      int `json:"circuit_open_seconds"`
	CircuitFailureThreshold int `json:"circuit_failure_threshold"`
	CircuitMaxOpenSeconds   int `json:"circuit_max_open_seconds"`
	// StickyTTLSeconds is the sticky-session time-to-live in **seconds**.
	// The DB column is named `sticky_ttl_seconds` and the JSON tag matches
	// the on-the-wire name; the field name itself was previously
	// StickyTTLMilliseconds (causing the value to be interpreted as
	// milliseconds and the effective TTL to collapse to ~60s via the
	// minute-floor in executor.go).  Fix 2026-06-13: rename the field to
	// match the unit carried across the wire, then multiply by
	// time.Second at the use site.
	StickyTTLSeconds       int `json:"sticky_ttl_seconds"`
	TransientFailThreshold int `json:"transient_fail_threshold"`
}

func DefaultPolicy() *Policy {
	return &Policy{
		AlgorithmVersion:        2,
		RetryPerCredential:      1,
		TierFallbackMax:         3,
		CircuitOpenSeconds:      300,
		CircuitFailureThreshold: 5,
		CircuitMaxOpenSeconds:   1800,
		StickyTTLSeconds:        1800, // 30 minutes
		TransientFailThreshold:  2,
	}
}

type planEntry = struct {
	CredentialID int    `json:"credential_id"`
	ProviderID   int    `json:"provider_id"`
	RawModel     string `json:"raw_model"`
	Tier         int    `json:"tier"`
}

type resolveResponse struct {
	ClientModel    string   `json:"client_model"`
	CanonicalName  string   `json:"canonical_name"`
	CanonicalID    *int     `json:"canonical_id"`
	ResolutionPath string   `json:"resolution_path"`
	RawModels      []string `json:"raw_models"`
	// ★★ HasHalfOpen：这份响应里**含半开兜底候选** ★★
	//
	// ★ 2026-12-21（12h 审计轮 · F3）：半开候选的语义是「**给一次**自愈机会」
	//   （见 loadCandidatesDB 的注释与 Candidate.HalfOpen 字段注释）
	//   ⇒ 它**不该**被当成普通候选进 30s 全量候选缓存
	//   ⇒ 否则缓存窗口内所有请求都路由到**同一个仍在 cooling/rate_limited** 的凭据
	//   ⇒ 与本功能目的相反，且会复现「429 自我放大闭环」。
	HasHalfOpen bool              `json:"has_half_open,omitempty"`
	PlanOrder   []planEntry       `json:"plan_order"`
	Candidates  []json.RawMessage `json:"candidates"`
	// Candidate envelopes also pass through JSON on cache hits. Keep the
	// verified credential → provider binding exclusively in this process.
	localProviders map[int]int
}

type cacheEntry[T any] struct {
	value   T
	expires time.Time
	// createdAt 是这条条目**被构建**的时刻（★ 2026-12-06 · L393 轮 ·
	// 读缓存与降级失效竞态轮 ★）。
	//
	// ★ 为什么需要它：★ 末次兜底要判断「这条计划**构建之后**有没有被降级过」
	// ★ ⇒ ⇒ 必须知道计划**有多旧** ★ ⇒ ⇒ 光有 expires 不够（★ expires 是
	// ★ createdAt+TTL ★，★ 且空计划那条 TTL 还不同 ★）★。
	//
	// ★ 零值语义：★ 零值＝「构建于零时刻」★ ⇒ ★ 任何降级都算「构建之后」
	// ★ ⇒ ★ 保守（★ 多挡一次 ★）★ ⇒ ★ 对**手工构造**的测试条目同样安全 ★。
	createdAt time.Time
}

// ★ 2026-12-06（L393 轮 · 读缓存与降级失效竞态轮）：★ L385 轮引入的
// ★ `candidateReserveEntry`（★ 条目级排除集 ★）**退役** ★ ⇒ ★ 本轮把
// ★ 「末次兜底不得 serve 刚被降级凭据」这条判据的**权威**移到
// ★ **客户端级降级台账**（★ `Client.candDemoted` ★）★。
//
// ★ 与它一起退役的还有两个辅助件（★ 名字留在这里、★ 便于台账里的旧引用
// ★ 仍能指到「它们已退役」这件事 ★）：★ `reserveEntryUsesCredential`
// ★ （★ L385 轮的「这条计划用没用这个凭据」判据 ★）与
// ★ `excludeCredentialInReserveLocked`（★ L385 轮的「扫所有用到它的保留条目
// ★ ⇒ 排除集累积」★）★。
//
// ★ 为什么退役（★ 事实依据 ★）：★ 条目级排除集是**降级那一刻**写进条目的
// ★ ⇒ ⇒ 末次兜底若在降级**之前**就把条目**快照**走了 ⇒ ⇒ 那次降级**不在
// ★ 快照里** ⇒ ⇒ 兜底仍会 serve 一条「含刚被降级凭据」的旧计划 ★ ⇒ ★
// ★ 条目级排除集**结构上**关不掉这个窗口 ★。
//
// ★ 台账口径（★ 取代它的理由 ★）：★ 台账记「凭据 → 它**被降级**的时刻」★
// ★ ⇒ ⇒ 末次兜底在**末刻**（★ enrich 之后、返回之前 ★）读它 ★ ⇒ ⇒ 晚到的
// ★ 降级**也能被看见** ★ ⇒ ⇒ 竞态窗口收窄到「读台账 → 返回」（★ 纳秒级 ★）。
//
// ★ 取舍②（★ L385 的「只增不减」★）**依然成立** ★：★ 台账也只增不减 ★
// ★ ⇒ ★ 靠**时间窗剪枝**保证有界（★ ≤ candidateCacheTTL+grace ★）★ ⇒ ★
// ★ 不会因为一次密钥轮换就让兜底少一个可用候选 ★（★ 不制造「假排除」★）★。

// decryptFailureCacheTTL bounds how long we remember a decryption failure
// for a (credential_id) so repeated upstream requests don't keep re-trying
// the same broken secret. Short enough that an operator fixing the secret
// (rotation, keyring reload, ciphertext migration) sees traffic resume
// within one minute without manual intervention.
const decryptFailureCacheTTL = 1 * time.Minute

// decryptFailureCacheMax prevents the negative cache from growing unbounded
// across thousands of credentials. When the cap is reached we evict the
// oldest entries — failure-cache entries are short-lived (1 minute) so
// this only matters in pathological fleets with many broken secrets at once.
const decryptFailureCacheMax = 1024

const (
	candidateCacheTTL        = 30 * time.Second
	candidateEmptyCacheTTL   = 5 * time.Second
	candidateCacheStaleGrace = 30 * time.Second
	candidateGenerationTries = 3
)

var errCandidateCacheInvalidated = errors.New("candidate cache invalidated during lookup")

type candidateGenerationInvalidatedError struct {
	queried uint64
	current uint64
	// ★ 2026-12-06（L381 轮 · S12 修法③ · 顺带③）：★ firstQueried 是本轮
	// ★ 重试链上**第一次**读到的代次、★ attempts 是**累计发生过失效的次数** ★
	// ★ ⇒ ★ current-firstQueried 才是「**实际跨越了几代**」 ★
	// ★ ⇒ ★ 而 queried 只是**最后一步**的漂移 ★（★ 此前只有这一个数、★
	// ★ ⇒ ★ 文本永远只显示 1 步漂移、★ 掩盖了真实跨度 ★）。
	firstQueried uint64
	attempts     int
}

func (e *candidateGenerationInvalidatedError) Error() string {
	if e.attempts > 1 && e.current > e.firstQueried {
		return fmt.Sprintf("%v: queried generation %d, current generation %d (crossed %d generations across %d attempts)",
			errCandidateCacheInvalidated, e.queried, e.current, e.current-e.firstQueried, e.attempts)
	}
	return fmt.Sprintf("%v: queried generation %d, current generation %d", errCandidateCacheInvalidated, e.queried, e.current)
}

// withSpan 返回一份带上「本轮重试链跨越了多少代」的错误副本。
func (e *candidateGenerationInvalidatedError) withSpan(firstQueried uint64, attempts int) *candidateGenerationInvalidatedError {
	return &candidateGenerationInvalidatedError{
		queried:      e.queried,
		current:      e.current,
		firstQueried: firstQueried,
		attempts:     attempts,
	}
}

func (e *candidateGenerationInvalidatedError) Unwrap() error {
	return errCandidateCacheInvalidated
}

type candidateFlightResult struct {
	response   *resolveResponse
	generation uint64
}

func candidateFlightKey(key string, generation uint64) string {
	return fmt.Sprintf("cand:%s:g%d", key, generation)
}

func candidateGenerationChanged(queried, current uint64) bool {
	return queried != current
}

func candidateGenerationRetryError(tries int, cause error) error {
	return fmt.Errorf("candidate lookup invalidated after %d attempts: %w", tries, cause)
}

// candidateLastAttempt reports whether an attempt index inside the
// getCandidates retry loop is the final try. On the final try a just-fetched
// fresh result is served without the generation re-check (owner decision A,
// 2026-12-06, S12 收口): discarding it would push the request into a 500 when
// the invalidation also removed the cached entry the stale fallback needs.
func candidateLastAttempt(attempt int) bool {
	return attempt == candidateGenerationTries-1
}

type Client struct {
	dbPool              *pgxpool.Pool
	redis               *redis.Client
	fernetKey           []byte
	keyring             *secret.Keyring
	asyncExitSuspicious func(credentialID int, rawModel string)
	// candidateFallback（2026-12-04 lite 形态数据面轮）：候选查询的 SQLite
	// 兜底源。full 形态恒 nil（SetDB 后 PG 查询是唯一路径，行为零变化）；
	// lite 形态 dbPool 恒 nil ⇒ Enabled()==false ⇒ getCandidates/ModelKnown/
	// ModelModalityMismatch 三个入口的守卫在返回失败前先问兜底。
	candidateFallback CandidateFallbackSource
	// candCircuit（2026-10-28 routing_schema_error 轮）候选查询组件熔断器：
	// 连续失败 open + 请求 park 延迟到冷却点半开探测。见 candidates_circuit.go。
	candCircuit candidatesCircuit
	// cacheSignal 记录可选 prompt-cache 信号是否处于降级态（缺函数 ⇒ 中性，见
	// candidate_optional_signal.go）。零值即未降级。
	cacheSignal cacheSignalDegrade

	// keyRotator holds per-credential multi-key rotation state (per-key health +
	// round-robin). nil when the DB/keyring isn't configured (single-key mode).
	// Shared across all candidate enrichments so health persists across requests.
	keyRotator *credential.KeyRotator

	mu        sync.RWMutex
	candCache map[string]cacheEntry[*resolveResponse]
	// ★ 2026-12-06（L381 轮 · S12 修法③ · 顺带②）：★ candReserve 是**兜底保留区**
	// ★ —— 候选缓存被失效时**不是直接丢弃**，★ 而是**移到这里** ★。
	//
	// ★ 为什么：★ 末次兜底 serveStaleOnGenerationExhausted 读的是 candCache ★
	// ★ 而失效动作**恰好把那条条目删掉了** ★ ⇒ ★ 兜底被自己的成因击穿 ★
	// ★ ⇒ 三次代次漂移用尽后仍然 500 ★。
	//
	// ★ 口径（★ 三条硬约束 ★）：
	// ★ ① **不进命中路径** —— ★ 只有末次兜底会读它 ★；★ 常规命中路径
	// ★    （getCandidates 的 cache-hit 分支、★ fetchCandidateGeneration 的
	// ★    db_empty 回退）★ **只读 candCache** ★ ⇒ ★ 保留区里的条目**不会**
	// ★    被当成新鲜缓存直接返回 ★。
	// ★ ② **遵守 staleCandidateCacheUsable** —— ★ 保留区条目同样受
	// ★    TTL + candidateCacheStaleGrace 窗口约束 ★ ⇒ ★ 过期即不可 serve ★。
	// ★ ③ **有界** —— ★ 失效时顺带清掉已过窗口的保留条目 ★。
	//
	// ★ 2026-12-06（L385 轮 · 保留区降级边界轮）：★ 每条保留条目**多带一个排除集**
	// ★ —— ★ 「**末次兜底不得 serve**」的凭据集合 ★。★ 降级失效（★ 凭据被摘掉 ★）
	// ★ 会把该凭据列进去 ⇒ ★ 兜底**不会**serve 一条「含刚被降级凭据」的旧计划 ★；
	// ★ 而**还原/轮换/探针恢复**这类「凭据变得可用」的失效**不列** ★ ⇒ ★ 兜底
	// ★ 照常能用它 ★（★ 刻意只挡「假包含」、★ 不制造「假排除」★）。
	//
	// ★ 2026-12-06（L393 轮 · 读缓存与降级失效竞态轮）：★ 条目级排除集**退役**
	// ★ ⇒ ★ 排除判据的权威搬到**客户端级降级台账**（★ `candDemoted` ★）★
	// ★ ⇒ ★ 末次兜底在**末刻**读它 ⇒ ⇒ 晚到的降级也能被看见 ★。
	candReserve    map[string]cacheEntry[*resolveResponse]
	candGeneration uint64
	// candidateServeSnapshotHook 是**测试缝**（★ 2026-12-06 · L393 轮 ★）：
	// ★ 末次兜底在「读完条目快照之后、末刻过滤之前」会调它 ★ ⇒ ★ 单测
	// ★ 可以在那个窗口里落一次降级 ⇒ ★ 钉住「**晚到的降级也被看见**」★。
	// ★ 生产恒 nil ★ ⇒ ★ 零成本 ★。
	candidateServeSnapshotHook func()
	// candDemoted 是「**降级台账**」（★ 2026-12-06 · L393 轮 · 读缓存与
	// 降级失效竞态轮 ★）：★ 凭据 ID ⇒ ★ 它**被降级**的时刻 ★。
	//
	// ★ 它回答的问题是：★ 「这条计划**构建之后**，★ 有没有哪个凭据被降级过」
	// ★ ⇒ ⇒ 末次兜底在**末刻**读它 ⇒ ⇒ **晚到**的降级**也能被看见** ★
	// ★ ⇒ ⇒ 关掉了「读缓存 vs 降级失效」的竞态窗口 ★。
	//
	// ★ 有界：★ 只保留最近 `candidateCacheTTL + candidateCacheStaleGrace`
	// ★ 窗口内的降级（★ 写入时剪枝 ★）⇒ ★ 窗口之外的降级不再影响兜底
	// ★ （★ 那时受影响的条目早已过期 ★）⇒ ★ **不会**永久卡住一个凭据 ★。
	//
	// ★ 只增不减：★ 「凭据变得可用」的失效**不删**台账条目 ★ ⇒ ★ 不会因为
	// ★ 一次密钥轮换就让兜底少一个可用候选 ★（★ 不制造「假排除」★）★。
	candDemoted map[int]time.Time
	polCache    cacheEntry[*Policy]
	keyCache    map[int]cacheEntry[string]
	// keyGeneration prevents a reveal that started before an operator rotates a
	// primary key from putting stale plaintext back into keyCache afterwards.
	keyGeneration map[int]uint64
	// keyCacheNeg memoises "this credential's API key failed to decrypt"
	// for decryptFailureCacheTTL seconds. Previously every request within
	// the 5-minute positive window re-fetched ciphertext from PG and
	// re-tried DecryptAny, generating a steady stream of
	// "enrichWithAPIKeys: reveal failed" warnings and DB scans. With the
	// negative cache we only retry once a minute — the same window as the
	// upstream call health-probe (bg/credential_recovery.go), which is
	// granular enough that an operator-rotated secret is picked up promptly.
	keyCacheNeg map[int]negativeCacheEntry

	sf singleflight.Group
}

var defaultClient *Client

// CandidateFallbackSource 是候选查询的兜底源接口（2026-12-04 lite 形态）：
// lite 形态由 storage/litecatalog.Resolver 实现（SQLite catalog 四表投影），
// 经 SetCandidateFallback 注入。full 形态不注入（nil），PG 查询仍是唯一路径。
// 方法集 = executor 消费面的超集中被 Client 代理的四点；GetProbeCandidates
// （诊断旁路）与 GetPolicy（lite 恒 DefaultPolicy）不代理。
type CandidateFallbackSource interface {
	Enabled() bool
	GetCandidates(ctx context.Context, model, profile, tenantID string) ([]Candidate, *Policy, error)
	GetCandidatesByModality(ctx context.Context, model, profile, tenantID, modality string) ([]Candidate, *Policy, error)
	ModelKnown(ctx context.Context, model string) bool
	ModelModalityMismatch(ctx context.Context, model, profile, tenantID, requestModality string) (*ModalityMismatch, error)
}

// SetCandidateFallback 注入候选兜底源（lite 专用；传 nil 撤销）。
func (c *Client) SetCandidateFallback(fb CandidateFallbackSource) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.candidateFallback = fb
}

// fallbackSnapshot 在 mu 下取兜底源快照（nil = 无兜底）。
func (c *Client) fallbackSnapshot() CandidateFallbackSource {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.candidateFallback
}

func NewClient() *Client {
	c := &Client{
		candCache:     make(map[string]cacheEntry[*resolveResponse]),
		candReserve:   make(map[string]cacheEntry[*resolveResponse]),
		candDemoted:   make(map[int]time.Time),
		keyCache:      make(map[int]cacheEntry[string]),
		keyGeneration: make(map[int]uint64),
	}
	c.asyncExitSuspicious = c.defaultAsyncExitSuspicious
	defaultClient = c
	return c
}

// InvalidateAllCandidateCache clears all cached candidates.
// Call this after credential state changes (quota exhaustion, suspension, etc.)
// to ensure routing picks up the new state without waiting for cache expiry.
func InvalidateAllCandidateCache() {
	if defaultClient == nil {
		return
	}
	defaultClient.InvalidateAllCandidateCache()
}

// InvalidateAllCandidateCache 清空**本实例**的候选缓存，并广播给别的实例。
//
// ★ 实例作用域（而不是只有包级全局）的原因：跨实例失效桥的**订阅端**
//
//	必须能清「自己那一份」缓存 ⇒ 失效逻辑必须是方法，不能只认包级全局
//	（否则多 Client 场景下订阅端会清错对象）。
func (c *Client) InvalidateAllCandidateCache() {
	if c == nil {
		return
	}
	c.invalidateAllCandidateCacheLocal()
	// 2026-11-11（缓存与路由状态即时同步轮）：整库失效也要**跨进程**广播
	//   —— 否则别的实例仍按旧计划挑桶（本地清了、远端没清 ⇒ 远端继续命中
	//   已被判死的桶）。见 candidate_cache_invalidation.go 文件头。
	publishCandidateCacheInvalidation(0)
	// 2026-07-03: 降级为 Debug —— 此函数在每次永久故障/状态变更时都会被调用，
	// Info 级别会在批量故障场景下刷屏日志。
	slog.Debug("candidate cache invalidated (all)")
}

// invalidateAllCandidateCacheLocal 只清本进程的候选缓存，**不广播**。
// 跨实例失效桥的订阅端调用它（回环防护：收到的事件不再往外发）。
func (c *Client) invalidateAllCandidateCacheLocal() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.candGeneration++
	c.candCache = make(map[string]cacheEntry[*resolveResponse])
	// ★ 整库失效时保留区**一起清空** ★ —— 保留区的存在理由只是「让末次兜底
	// ★ 有一条可 serve 的条目」★，★ 而整库失效意味着**全部**条目都不可信 ★。
	// ★ 降级台账**不清** ★ —— ★ 它记的是「凭据被降级」这个**事实** ★
	// ★ 而不是缓存状态 ★ ⇒ ★ 整库失效后若有新条目进保留区 ★ 降级判定
	// ★ 仍然有效 ★（★ 台账自己有**时间窗剪枝** ★ ⇒ 不会永久卡住 ★）。
	c.candReserve = make(map[string]cacheEntry[*resolveResponse])
	c.mu.Unlock()
}

// InvalidateCandidateCacheForCredential (OPT-5, 2026-07-12) clears only
// the cache entries that include the given credential. This avoids
// invalidating the entire cache when a single credential's state
// changes (e.g. quota exhausted, auth revoked) — the previous
// InvalidateAllCandidateCache caused a thundering-herd against the DB
// for every concurrent request on every other credential.
//
// Cost: O(N) over cache entries × O(K) over PlanOrder per entry. Both N
// and K are bounded (cache holds at most a few hundred entries; PlanOrder
// is the candidate count for one model) so the per-call cost is
// negligible compared to the avoided DB roundtrips.
//
// 2026-09-07 (mock system test §5.1/§5.2): the global generation now only
// advances when at least one cached plan actually contained this
// credential. Background probe workers call this for every probe result;
// with a large probe backlog the unconditional bump repeatedly
// invalidated in-flight lookups for unrelated models, surfacing as 500
// "candidate lookup invalidated after N attempts" (3–21% of raw requests
// under 10-way concurrency). An invalidation that deletes nothing cannot
// change any cached plan, so in-flight lookups stay valid.
func InvalidateCandidateCacheForCredential(credentialID int) {
	if defaultClient == nil {
		return
	}
	defaultClient.InvalidateCandidateCacheForCredential(credentialID)
}

// InvalidateCandidateCacheForCredential 清掉**本实例**里 PlanOrder 含该凭据的
// 缓存条目，并把这次失效**广播**给别的实例。
//
// ★ 实例作用域（方法）而不是只有包级全局的原因：跨实例失效桥的订阅端必须
//
//	能清「自己那一份」缓存 ⇒ 失效逻辑必须是方法。
func (c *Client) InvalidateCandidateCacheForCredential(credentialID int) {
	if c == nil || credentialID == 0 {
		return
	}
	c.invalidateCandidateCacheLocal(credentialID)
	// 2026-11-11（缓存与路由状态即时同步轮）：本地清了还不够 ——
	//   **候选计划的内容取决于跨进程的共享事实**（探测判定：
	//   availability_state / broken_confirmed 裁剪，见 brokenPairExcludeSQL），
	//   而判定可能是在**别的进程**里翻的（蓝绿两槽 / 多副本）。
	//   ⇒ 本地失效必须**广播**出去，否则别的实例的缓存里那条
	//   「已被别处判死的桶」还能再活 candidateCacheTTL（30s）⇒
	//   ⇒ 表现就是「路由总是命中不可用或失败的供应商桶」。
	//   广播是**非阻塞**的（队列满即丢弃）⇒ 不把 Redis 延迟带进请求热路径。
	publishCandidateCacheInvalidation(credentialID)
}

// InvalidateCandidateCacheForCredentialDemoting (2026-12-06 · L385 轮 · 保留区降级边界轮)
// 标记「这次失效是因为**凭据被降级**」⇒ 兜底保留区条目**排除**该凭据。
//
// ★ 为什么需要它（★ 与普通失效的差别 ★）：★ 降级失效与还原失效**走同一条**
// ★ 失效路径 ★ ⇒ ★ 若兜底保留区**不区分**二者 ★ ⇒ ★ 末次兜底会 serve 一条
// ★ 「**含刚被降级凭据**」的旧计划 ★ ⇒ ★ 该请求会在那个凭据上吃一次失败 ★
// ★ （★ 随后按计划里的下一个候选继续 failover ★）。
//
// ★ 口径（★ 刻意只挡「**假包含**」★）：★ 降级 ⇒ **列入排除集** ★；
// ★ 还原/轮换/探针恢复 ⇒ **不列** ★ ⇒ ★ 不会因为一次密钥轮换就让兜底
// ★ 少一个可用候选 ★（★ 那会把「兜底」变成「没有兜底」★）。
func (c *Client) InvalidateCandidateCacheForCredentialDemoting(credentialID int) {
	if c == nil || credentialID == 0 {
		return
	}
	c.invalidateCandidateCacheLocalMode(credentialID, true)
	// ★ 跨实例：降级**意图**必须随载荷一起走 ★ ⇒ ★ 否则别的实例的保留区
	// ★ 仍会 serve 一条含刚被降级凭据的旧计划 ★（★ 跨实例才是裸奔的那一侧 ★）。
	publishCandidateCacheInvalidationMode(credentialID, true)
}

// InvalidateCandidateCacheForCredentialDemoting 包级入口（降级语义）：
// 凭据被摘掉 ⇒ 兜底保留区条目**排除**该凭据。
func InvalidateCandidateCacheForCredentialDemoting(credentialID int) {
	if defaultClient == nil {
		return
	}
	defaultClient.InvalidateCandidateCacheForCredentialDemoting(credentialID)
}

// invalidateCandidateCacheLocal 只清本实例里 PlanOrder 含该凭据的缓存条目，
// 返回被删的条目数。**不广播**（跨实例失效桥的订阅端调用它 ⇒ 无回环）。
//
// ★ 语义＝「该凭据的判定变了」（**可能是变得可用**）★ ⇒ ★ 兜底保留区
// ★ **不排除**该凭据 ★（★ 见 invalidateCandidateCacheLocalMode 的 demoting 分支 ★）。
func (c *Client) invalidateCandidateCacheLocal(credentialID int) int {
	return c.invalidateCandidateCacheLocalMode(credentialID, false)
}

// invalidateCandidateCacheLocalMode 是本地失效的**唯一**实现，
// demoting 决定「这次失效**是不是降级**」。
//
// ★ demoting == true（**凭据被降级**）★：★ 条目照旧移进保留区 ★ **并**把该
// ★ 凭据**记进降级台账**（★ `Client.candDemoted` ★）★ ⇒ ★ 末次兜底在
// ★ **末刻**读台账 ⇒ ⇒ **不会** serve 一条含刚被降级凭据的旧计划 ★
// ★ ⇒ ⇒ 连「**降级落在兜底快照之后**」那种晚到的情况**也看得见** ★。
// ★ demoting == false（**中性**事件：★ 轮换、路由参数变更、探针恢复、
// ★ 凭据级判定变化但方向未知 ★）★：★ **不动**台账 ★。
//
// ★ 为什么「变得可用」**不**去删台账条目（★ 取舍★，★ L385 轮坐实、★ 本轮沿用 ★）：
// ★ 方向未知的中性失效**大量存在**（★ 探针的混合方向回调、密钥轮换、
// ★ 路由参数变更、凭据恢复扫描 ★）⇒ ★ 若让它们顺手删台账 ★ ⇒ ★
// ★ 「假包含」立刻回来（★ 一次中性失效就把刚降级的凭据放回兜底 ★）★；
// ★ 而「让降级删台账」也**不行**（★ 中性事件与恢复事件形状相同 ★）。
// ★ ⇒ ★ 台账**只增不减** ★。
//
// ★ 那它会不会**永久**卡住一个凭据？★ 不会 ★ —— ★ 台账只保留最近
// ★ `candidateCacheTTL + candidateCacheStaleGrace` 窗口内的降级 ★
// ★ ⇒ ★ 窗口之外的降级**不再**影响兜底 ★ ⇒ ★ 而那时受影响的条目早已过期 ★
// ★ ⇒ ★ **有界** ★（★ 判据：`filterDemotedCandidates` 的时间窗比较 ★）。
func (c *Client) invalidateCandidateCacheLocalMode(credentialID int, demoting bool) int {
	if c == nil || credentialID == 0 {
		return 0
	}
	c.mu.Lock()
	deleted := 0
	for key, entry := range c.candCache {
		if entry.value == nil {
			delete(c.candCache, key)
			deleted++
			continue
		}
		for _, p := range entry.value.PlanOrder {
			if p.CredentialID == credentialID {
				// ★ 2026-12-06（L381 轮 · S12 修法③ · 顺带②）：★ 条目**移进
				// ★ 兜底保留区**而不是直接丢弃 ★ ⇒ ★ 末次兜底仍有一条可 serve
				// ★ 的条目 ★（★ 失效前它就躺在 candCache 里、★ 失效动作本身
				// ★ 把它删了 ⇒ ★ 兜底被自己的成因击穿 ★）。
				c.reserveCandidateEntryLocked(key, entry)
				delete(c.candCache, key)
				deleted++
				break
			}
		}
	}
	// ★ 降级 ⇒ 把该凭据**记进降级台账** ★ ⇒ ★ 末次兜底在**末刻**读它 ★
	// ★ ⇒ ⇒ 晚到的降级**也看得见** ★（★ 这正是条目级排除集关不掉的窗口 ★）。
	if demoting {
		c.recordDemotionLocked(credentialID, time.Now())
	}
	if deleted > 0 {
		c.candGeneration++
	}
	c.mu.Unlock()
	if deleted > 0 {
		slog.Debug("candidate cache invalidated for credential",
			"credential_id", credentialID,
			"entries_deleted", deleted,
			"demoting", demoting,
		)
	}
	return deleted
}

// recordDemotionLocked 把凭据**记进降级台账**并剪掉过期条目。
// 调用方必须持有 c.mu。
//
// ★ 剪枝口径（★ 有界的依据 ★）：★ 只保留最近
// ★ `candidateCacheTTL + candidateCacheStaleGrace` 窗口内的降级 ★
// ★ ⇒ ★ 窗口之外的降级**不再**影响末次兜底 ★ ⇒ ★ 而那时受影响的条目
// ★ （★ builtAt + TTL + grace ★）**早已过期** ★ ⇒ ★ 剪枝**不会**漏掉
// ★ 任何还能被 serve 的条目 ★。
func (c *Client) recordDemotionLocked(credentialID int, at time.Time) {
	if c.candDemoted == nil {
		c.candDemoted = make(map[int]time.Time)
	}
	c.candDemoted[credentialID] = at
	cutoff := at.Add(-(candidateCacheTTL + candidateCacheStaleGrace))
	for id, when := range c.candDemoted {
		if when.Before(cutoff) {
			delete(c.candDemoted, id)
		}
	}
}

// filterDemotedCandidates 剔除「**计划构建之后**被降级过」的凭据。
//
// ★ 为什么判据是「构建之后」（★ 而不是「被降级过就一律剔除」★）：
// ★ 一条**晚于**降级构建的计划 ⇒ ★ 它**读到的就是降级后的世界** ⇒ ★
// ★ 计划里还有那个凭据 ⇒ ★ 说明世界已经变了（★ 凭据被恢复 ★）⇒ ★
// ★ 不该再挡它 ★ ⇒ ★ 只挡「**假包含**」★（★ 不制造「假排除」★）★。
//
// ★ 为什么在**末刻**求值（★ 本轮的核心 ★）：★ 末次兜底先**快照**条目、
// ★ 再 enrich（★ 可能要解密密钥 ★ ⇒ ★ 毫秒级 ★）、★ 最后才返回 ★
// ★ ⇒ ★ 若排除判据取自**快照时刻**，★ 那么「快照之后才落地」的降级
// ★ **看不见** ★ ⇒ ★ 兜底会 serve 一条含刚被降级凭据的旧计划 ★
// ★ ⇒ ★ 这里**每次 serve 都重新读台账** ★ ⇒ ★ 窗口收窄到
// ★ 「读台账 → 返回」（★ 纳秒级 ★）★。
func (c *Client) filterDemotedCandidates(cands []Candidate, builtAt time.Time) []Candidate {
	if len(cands) == 0 {
		return cands
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.candDemoted) == 0 {
		return cands
	}
	kept := make([]Candidate, 0, len(cands))
	for _, cand := range cands {
		if when, ok := c.candDemoted[cand.CredentialID]; ok && when.After(builtAt) {
			continue
		}
		kept = append(kept, cand)
	}
	return kept
}

// reserveCandidateEntryLocked 把一条被失效的缓存条目**移进**兜底保留区。
// 调用方必须持有 c.mu。
//
// ★ 口径（★ 与 client.go 里 candReserve 字段的注释同源 ★）：
// ★ ① 保留区**只**被末次兜底读 ⇒ **不进命中路径** ★；
// ★ ② 保留区条目**同样受** staleCandidateCacheUsable 的 TTL+grace 窗口约束 ★；
// ★ ③ 保留区**有界** ⇒ 每次写入时顺带清掉已过窗口的条目 ★；
// ★ ④（★ L393 轮 ★）条目**不带**排除集了 ★ —— ★ 排除判据的权威是
// ★   **客户端级降级台账**（★ `Client.candDemoted` ★）★ ⇒ ★ 末次兜底在
// ★   **末刻**读它 ⇒ ⇒ **晚到**的降级也能被看见 ★。
func (c *Client) reserveCandidateEntryLocked(key string, entry cacheEntry[*resolveResponse]) {
	if c.candReserve == nil {
		c.candReserve = make(map[string]cacheEntry[*resolveResponse])
	}
	if _, exists := c.candReserve[key]; !exists {
		c.candReserve[key] = entry
	}
	now := time.Now()
	for k, e := range c.candReserve {
		if !staleCandidateCacheUsable(e, now) {
			delete(c.candReserve, k)
		}
	}
}

// ResetKeyRotatorForCredential clears the shared in-memory multi-key rotation
// state for one credential. Admin key-set changes must call this in addition to
// candidate-cache invalidation; the candidate cache does not own the rotator.
func ResetKeyRotatorForCredential(credentialID int) {
	if defaultClient == nil || credentialID == 0 || defaultClient.keyRotator == nil {
		return
	}
	defaultClient.keyRotator.ResetCredential(credentialID)
	slog.Debug("key rotator reset for credential", "credential_id", credentialID)
}

// ResetKeyRotatorKey clears in-memory health for a single key on a credential.
// Use when only one key's status changed (admin PATCH /keys/{kid} status, or
// operator re-activates a single key) so sibling keys' round-robin health is
// preserved. No-op when the rotator is in single-key mode (the per-credential
// states map has no entry for credentialID, so there is nothing to reset).
func ResetKeyRotatorKey(credentialID, kid int) {
	if defaultClient == nil || credentialID == 0 || defaultClient.keyRotator == nil {
		return
	}
	defaultClient.keyRotator.ResetKey(credentialID, kid)
	slog.Debug("key rotator reset for single key",
		"credential_id", credentialID, "kid", kid)
}

// InvalidateCredentialKeyCache evicts both primary-key caches for one
// credential. The generation fence makes an already in-flight reveal unable
// to reinsert the pre-rotation plaintext after this function returns.
func InvalidateCredentialKeyCache(credentialID int) {
	if defaultClient == nil || credentialID == 0 {
		return
	}
	defaultClient.mu.Lock()
	if defaultClient.keyGeneration == nil {
		defaultClient.keyGeneration = make(map[int]uint64)
	}
	defaultClient.keyGeneration[credentialID]++
	delete(defaultClient.keyCache, credentialID)
	delete(defaultClient.keyCacheNeg, credentialID)
	defaultClient.mu.Unlock()
	slog.Debug("primary key cache invalidated for credential", "credential_id", credentialID)
}

func (c *Client) Enabled() bool {
	// dbPool is written by SetDB (potentially after early readers run); read
	// it under mu to avoid racing a lazy reconfiguration.
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.dbPool != nil
}

func (c *Client) SetDB(pool *pgxpool.Pool, secretKey, credentialEncryptionKey string) {
	// Write under c.mu so concurrent readers (Enabled, fetchReveal, rotator
	// users) never see a partially configured client.
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dbPool = pool
	if key, err := secret.FernetKeyFromSecret(secretKey, credentialEncryptionKey); err == nil {
		c.fernetKey = key
	} else if pool != nil {
		slog.Warn("credential fernet key unavailable; reveal will use RPC fallback", "error", err)
	}
	if kr, kerr := secret.KeyringFromEnv(secretKey, credentialEncryptionKey); kerr == nil {
		c.keyring = kr
	} else if pool != nil {
		slog.Warn("credential keyring unavailable; AES-GCM v1 envelopes will fail to decrypt", "error", kerr)
	}
	if pool != nil {
		// Stop any prior rotator's sweeper before overwriting — a reconfigure
		// path must not leak the previous background goroutine.
		if c.keyRotator != nil {
			c.keyRotator.StopSweeper()
		}
		c.keyRotator = credential.NewKeyRotator()
		// Start the sweeper so a stale KeyStatusInvalid key auto-recovers to
		// active after credential.DefaultInvalidCooldown. Without this, a
		// transient 401 during a key-rotation overlap would permanently eject
		// the key from rotation until an admin ResetKey or a process restart.
		// context.Background() here is fine: the sweeper runs for the lifetime
		// of the rotator, which is the lifetime of the process. StopSweeper
		// above is the explicit shutdown path.
		c.keyRotator.StartSweeper(context.Background())
	}
}

func (c *Client) SetAvailabilityRedis(redisClient *redis.Client) {
	c.redis = redisClient
}

// GetCandidates returns all routable candidates for the given model.
// tenantID: the tenant ID from the request context. Empty string falls back
// to "default" tenant (see loadCandidatesDB) for backward compatibility.
//
// The installed P5 egress gate (if any) is applied here — after the candidate
// cache — so a profile/config change takes effect on the next request without
// waiting for the cache to expire.
func (c *Client) GetCandidates(ctx context.Context, model, profile, tenantID string) ([]Candidate, *Policy, error) {
	cands, policy, err := c.getCandidates(ctx, model, profile, tenantID, "")
	if err != nil {
		return nil, policy, err
	}
	return c.applyCandidateEgressGate(ctx, model, profile, tenantID, "", cands), policy, nil
}

// GetCandidatesByModality returns routable candidates whose canonical model
// matches the requested modality.
func (c *Client) GetCandidatesByModality(ctx context.Context, model, profile, tenantID, modality string) ([]Candidate, *Policy, error) {
	modality = strings.TrimSpace(strings.ToLower(modality))
	cands, policy, err := c.getCandidates(ctx, model, profile, tenantID, modality)
	if err != nil {
		return nil, policy, err
	}
	return c.applyCandidateEgressGate(ctx, model, profile, tenantID, modality, cands), policy, nil
}

func (c *Client) getCandidates(ctx context.Context, model, profile, tenantID, modality string) ([]Candidate, *Policy, error) {
	if !c.Enabled() {
		// lite 兜底：dbPool 恒 nil（Enabled()==false），SQLite 候选源在场时
		// 走它；无兜底时保持原错误语义。
		if fb := c.fallbackSnapshot(); fb != nil && fb.Enabled() {
			if modality == "" {
				return fb.GetCandidates(ctx, model, profile, tenantID)
			}
			return fb.GetCandidatesByModality(ctx, model, profile, tenantID, modality)
		}
		return nil, DefaultPolicy(), fmt.Errorf("provider client not configured")
	}
	routeModel := modelname.NormalizeRouteKey(model)

	// 2026-07-03: Bug #7 fix - include tenantID in cache key
	key := routeModel
	if profile != "" {
		key = routeModel + "|" + profile
	}
	if tenantID != "" {
		key = key + "|" + tenantID
	}
	if modality != "" {
		key = key + "|modality:" + modality
	}

	var invalidatedErr error
	// ★ 2026-12-06（L381 轮 · S12 修法③ · 顺带③）：★ 记下本轮重试链**第一次**
	// ★ 读到的代次与**累计失效次数** ★ ⇒ ★ 末次报出的错误能说清
	// ★ 「**实际跨越了几代**」 ★（★ 而不只是最后一步的 1 代漂移 ★）。
	var firstQueriedGeneration uint64
	invalidations := 0
	for attempt := 0; attempt < candidateGenerationTries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, DefaultPolicy(), err
		}

		cacheState := "miss"
		c.mu.RLock()
		queryGeneration := c.candGeneration
		if attempt == 0 {
			firstQueriedGeneration = queryGeneration
		}
		entry, cacheOK := c.candCache[key]
		if cacheOK && time.Now().Before(entry.expires) {
			cacheState = "hit"
			c.mu.RUnlock()
			policy, _ := c.getPolicyCached(ctx)
			cands := c.enrichWithAPIKeys(ctx, entry.value)
			if !c.candidateGenerationIsCurrent(queryGeneration) {
				invalidatedErr = c.candidateGenerationInvalidatedError(queryGeneration)
				invalidations++
				continue
			}
			if len(cands) == 0 {
				logCandidateDiagnostic("cache_empty",
					"model", routeModel,
					"profile", profile,
					"tenant_id", tenantID,
					"cache_key", key,
					"cache_plan_count", planCount(entry.value),
					"cache_candidate_count", candidateCount(entry.value),
				)
			}
			return cands, policy, nil
		}
		if cacheOK {
			cacheState = "expired"
		}
		c.mu.RUnlock()
		slog.Debug("[candidate_diag] candidate cache lookup",
			"cache_state", cacheState,
			"model", routeModel,
			"profile", profile,
			"tenant_id", tenantID,
			"cache_key", key,
			"generation", queryGeneration,
		)

		resp, shared, err := c.fetchCandidateGeneration(key, queryGeneration, func() (*resolveResponse, error) {
			resp, fetchErr := c.fetchCandidatesDB(ctx, routeModel, profile, tenantID, modality)
			if fetchErr == nil && (planCount(resp) == 0 || candidateCount(resp) == 0) {
				// ★★ 2026-11-12（48h 审计第五轮）：**归因**诊断——★「db_empty」本身
				// ★★ 分不清「模型没登记」与「模型登记了但被状态闸滤空」⇒ ★★ 运维只能
				// ★★ 盯着 db_empty 猜（211 真机：whisper ASR 上游活着却 503 35 次，
				// ★★ 真因是 credentials.status 这道**遗留 v1 闸**把 offer 滤空）。
				// ★★ ⇒ 这里补一次**只在空路径发生**的归因查询（成功路径零开销），
				// ★★ 把「可执行的结论」直接写进日志。
				// ★★ 诊断是**旁路**：查询失败不改结论、不影响返回（见 diagnoseEmptyCandidates）。
				diagArgs := []any{
					"model", routeModel,
					"profile", profile,
					"tenant_id", tenantID,
					"cache_key", key,
					"plan_count", planCount(resp),
					"candidate_count", candidateCount(resp),
				}
				if b, diagErr := c.diagnoseEmptyCandidates(ctx, routeModel, tenantID); diagErr == nil {
					diagArgs = append(diagArgs,
						"offers_total", b.OffersTotal,
						"blocked_credential_missing", b.BlockedByCredentialMissing,
						"blocked_credential_status", b.BlockedByCredentialStatus,
						"blocked_credential_manual_disabled", b.BlockedByCredentialManualDisabled,
						"blocked_credential_lifecycle", b.BlockedByCredentialLifecycle,
						"blocked_credential_quota", b.BlockedByCredentialQuota,
						"blocked_provider_disabled", b.BlockedByProviderDisabled,
						"blocked_provider_tenant", b.BlockedByProviderTenant,
						"blocked_unavailable_reason", b.BlockedByUnavailableReason,
						"likely_cause", b.Summarize(),
						// ★ cause_class 是**有界**归因类（R-76-3 批判审计补）：日志冷却闸
						// 靠它判「归因变了没」⇒ 变了就立刻放行，不必等 5 分钟窗口。
						// 用它而不是 likely_cause 原文：原文含 offer 计数，计数抖动会让
						// 键交替 ⇒ 洪水压不住。
						"cause_class", b.CauseClass(),
					)
				} else {
					diagArgs = append(diagArgs, "diag_error", diagErr.Error(),
						// 归因查询失败 ⇒ 拿不到 breakdown ⇒ 归因类记为 diag_error
						// （有界，且与「未登记 / 配额…」等真实归因区分得开）。
						"cause_class", CauseClassDiagError)
				}
				logCandidateDiagnostic("db_empty", diagArgs...)
			}
			return resp, fetchErr
		})
		if errors.Is(err, errCandidateCacheInvalidated) {
			invalidatedErr = err
			invalidations++
			// 2026-09-07 (mock system test §5.1): the fetch itself succeeded —
			// the response was read from the DB moments ago and is fresher
			// than any cached entry — so serve it directly (uncached) instead
			// of retrying. Deliberately no generation re-check here: serving
			// is the point of this branch.
			if resp != nil {
				policy, _ := c.getPolicyCached(ctx)
				cands := c.enrichWithAPIKeys(ctx, resp)
				if len(cands) == 0 && candidateCount(resp) > 0 {
					logCandidateDiagnostic("enrich_empty",
						"model", routeModel,
						"profile", profile,
						"tenant_id", tenantID,
						"cache_key", key,
						"invalidated_fetch_served", true,
						"plan_count", planCount(resp),
						"candidate_count", candidateCount(resp),
						"enriched_count", len(cands),
					)
				}
				return cands, policy, nil
			}
			continue
		}
		if err != nil {
			// Stale fallback is limited to retryable failures, live contexts,
			// and non-empty entries. Two windows (2026-09-04 availability
			// work): the original 30s grace past expiry, then the wider
			// candidateOutageGrace for a DB that stays down — without the
			// second window every request fails ~60s into a DB outage.
			c.mu.RLock()
			staleEntry, ok := c.candCache[key]
			c.mu.RUnlock()
			now := time.Now()
			serveStale := ok && canServeStaleCandidateCache(ctx, err, staleEntry, now)
			serveOutage := !serveStale && ok && canServeCandidateCacheDuringOutage(ctx, err, staleEntry, now)
			if !serveStale && !serveOutage {
				return nil, DefaultPolicy(), err
			}

			cacheAge := time.Since(staleEntry.expires)
			if serveOutage {
				recordCandidateDiagnostic("db_outage_stale")
				slog.Warn("[candidate_diag] database outage, serving expired cache beyond grace",
					"model", routeModel,
					"profile", profile,
					"tenant_id", tenantID,
					"cache_key", key,
					"cache_age", cacheAge,
					"plan_count", planCount(staleEntry.value),
					"candidate_count", candidateCount(staleEntry.value),
					"db_error", err.Error(),
				)
			} else {
				recordCandidateDiagnostic("db_unavailable")
				slog.Warn("[candidate_diag] database unavailable, serving stale cache",
					"model", routeModel,
					"profile", profile,
					"tenant_id", tenantID,
					"cache_key", key,
					"cache_age", cacheAge,
					"plan_count", planCount(staleEntry.value),
					"candidate_count", candidateCount(staleEntry.value),
					"db_error", err.Error(),
				)
			}

			cands := c.enrichWithAPIKeys(ctx, staleEntry.value)
			if !c.candidateGenerationIsCurrent(queryGeneration) {
				invalidatedErr = c.candidateGenerationInvalidatedError(queryGeneration)
				invalidations++
				continue
			}
			if ctx.Err() != nil || len(cands) == 0 {
				logCandidateDiagnostic("stale_cache_empty",
					"model", routeModel,
					"profile", profile,
					"tenant_id", tenantID,
					"cache_age", cacheAge,
				)
				return nil, DefaultPolicy(), err
			}

			policy, _ := c.getPolicyCached(ctx)
			return cands, policy, nil
		}

		policy, _ := c.getPolicyCached(ctx)
		cands := c.enrichWithAPIKeys(ctx, resp)
		// 2026-12-06 (owner 裁决 A，S12 收口): 末次尝试豁免代次复检——重试循环
		// 已到最后一次时，fetch 刚从 DB 取回新鲜结果，丢弃它只会把请求推向
		// 「兜底无条目 ⇒ 500」（mock-only 压测 S12 2000@c100 实测 37 个 500）。
		// 代次复检防的是「把可能已陈旧的计划写进缓存」；这条路从不写缓存，无
		// 陈旧风险。前两次尝试仍复检，保住既有防陈旧语义（见钉测两条）。
		if !candidateLastAttempt(attempt) && !c.candidateGenerationIsCurrent(queryGeneration) {
			invalidatedErr = c.candidateGenerationInvalidatedError(queryGeneration)
			invalidations++
			continue
		}
		if len(cands) == 0 && candidateCount(resp) > 0 {
			logCandidateDiagnostic("enrich_empty",
				"model", routeModel,
				"profile", profile,
				"tenant_id", tenantID,
				"cache_key", key,
				"singleflight_shared", shared,
				"plan_count", planCount(resp),
				"candidate_count", candidateCount(resp),
				"enriched_count", len(cands),
			)
		}
		return cands, policy, nil
	}

	// ★ 2026-12-06（L381 轮 · S12 修法③ · 顺带③）：★ 把「**实际跨越了几代**」
	// ★ 补进错误 ★ ⇒ ★ 兜底日志与最终错误说的是同一件事 ★
	// ★ （★ 此前文本里只有**最后一步**的 1 代漂移、★ 真实跨度被掩盖 ★）。
	if span, ok := invalidatedErr.(*candidateGenerationInvalidatedError); ok {
		invalidatedErr = span.withSpan(firstQueriedGeneration, invalidations)
	}
	// 2026-09-07 (mock system test §5.1): retries exhausted on repeated
	// invalidations without a usable fetch. Serve a stale-but-usable entry
	// that survived the invalidations rather than failing the request with
	// a 500 — at worst the plan is candidateCacheTTL+grace old, and the
	// next request re-fetches fresh state anyway.
	if cands, policy, ok := c.serveStaleOnGenerationExhausted(ctx, key, invalidatedErr); ok {
		return cands, policy, nil
	}
	return nil, DefaultPolicy(), candidateGenerationRetryError(candidateGenerationTries, invalidatedErr)
}

// serveStaleOnGenerationExhausted is the last-resort fallback of
// getCandidates after candidateGenerationTries consecutive invalidations:
// serve a stale-but-usable cached entry instead of a hard 500. Reports
// whether it served.
//
// ★ 2026-12-06（L385 轮 · 保留区降级边界轮）：★ 兜底**不得** serve 一条
// ★ 「含刚被降级凭据」的旧计划 ★ ⇒ ★ serve 前按**排除判据**过滤候选 ★
// ★（★ 过滤后为空 ⇒ ★ 整条计划不可用 ⇒ ★ **不 serve** ★）。
//
// ★ 2026-12-06（L393 轮 · 读缓存与降级失效竞态轮）：★ 排除判据从「快照时刻的
// ★ 条目级排除集」换成「**末刻**读的客户端级降级台账」★ ⇒ ⇒ 关掉了
// ★ 「降级落在快照之后」那个窗口 ★（★ 详见 filterDemotedCandidates ★）★。
func (c *Client) serveStaleOnGenerationExhausted(ctx context.Context, key string, invalidatedErr error) ([]Candidate, *Policy, bool) {
	if invalidatedErr == nil || ctx.Err() != nil {
		return nil, nil, false
	}
	c.mu.RLock()
	staleEntry, ok := c.candCache[key]
	if !ok {
		staleEntry, ok = c.candReserve[key]
	}
	c.mu.RUnlock()
	if !ok || !staleCandidateCacheUsable(staleEntry, time.Now()) {
		return nil, nil, false
	}
	// ★ 测试缝（★ 2026-12-06 · L393 轮 ★）：★ 在「读完条目」与「末刻过滤」
	// ★ 之间留一个窗口 ★ ⇒ ★ 单测可以在那个窗口里落一次降级 ★ ⇒ ★ 钉住
	// ★ 「晚到的降级也被看见」★。★ 生产恒 nil ★ ⇒ ★ 零成本 ★。
	if c.candidateServeSnapshotHook != nil {
		c.candidateServeSnapshotHook()
	}
	cands := c.enrichWithAPIKeys(ctx, staleEntry.value)
	if len(cands) == 0 {
		return nil, nil, false
	}
	// ★ 排除判据在**末刻**求值（★ 不是快照时刻 ★）★ ⇒ ★ 晚到的降级也看得见 ★。
	kept := c.filterDemotedCandidates(cands, staleEntry.createdAt)
	if len(kept) != len(cands) {
		if len(kept) == 0 {
			// ★ 计划里的候选**全部**是刚被降级的凭据 ⇒ ★ 兜底**不 serve** ★
			// ★ ⇒ ★ 调用方走正常的失败路径 ★（★ 宁可明确失败 ★ 也不把
			// ★ 请求路由到已判死的桶上 ★）。
			slog.Warn("[candidate_diag] stale fallback skipped: every candidate was demoted",
				"cache_key", key,
				"demoted_credentials", len(cands),
			)
			return nil, nil, false
		}
		cands = kept
	}
	recordCandidateDiagnostic("generation_exhausted_stale")
	slog.Warn("[candidate_diag] candidate lookup repeatedly invalidated, serving stale cache",
		"cache_key", key,
		"cache_age", time.Since(staleEntry.expires),
		"plan_count", planCount(staleEntry.value),
		"candidate_count", candidateCount(staleEntry.value),
		"last_error", invalidatedErr.Error(),
	)
	policy, _ := c.getPolicyCached(ctx)
	return cands, policy, true
}

func (c *Client) fetchCandidateGeneration(key string, queryGeneration uint64, fetch func() (*resolveResponse, error)) (*resolveResponse, bool, error) {
	v, err, shared := c.sf.Do(candidateFlightKey(key, queryGeneration), func() (any, error) {
		resp, fetchErr := fetch()
		now := time.Now()

		c.mu.Lock()
		defer c.mu.Unlock()
		if candidateGenerationChanged(queryGeneration, c.candGeneration) {
			// 2026-09-07 (mock system test §5.1): when the DB fetch itself
			// succeeded, return the just-fetched response alongside the
			// invalidated error instead of discarding it. The data is
			// fresher than anything in the cache — it was read moments ago —
			// so the caller can serve it directly (uncached) rather than
			// burning retries and eventually failing the request with 500.
			if fetchErr == nil && resp != nil {
				return candidateFlightResult{response: resp, generation: queryGeneration},
					&candidateGenerationInvalidatedError{queried: queryGeneration, current: c.candGeneration}
			}
			return nil, &candidateGenerationInvalidatedError{queried: queryGeneration, current: c.candGeneration}
		}
		if fetchErr != nil {
			return nil, fetchErr
		}

		current, currentOK := c.candCache[key]
		if currentOK && candidateResponseNonEmpty(current.value) && !candidateResponseNonEmpty(resp) && staleCandidateCacheUsable(current, now) {
			logCandidateDiagnostic("db_empty_fallback",
				"cache_key", key,
				"cache_age", now.Sub(current.expires),
				"plan_count", planCount(resp),
				"candidate_count", candidateCount(resp),
			)
			return candidateFlightResult{response: current.value, generation: queryGeneration}, nil
		}

		cacheTTL := candidateCacheTTL
		if !candidateResponseNonEmpty(resp) {
			cacheTTL = candidateEmptyCacheTTL
		}
		// ★★ 2026-12-21（12h 审计轮 · F3）：**半开候选只吃短 TTL** ★★
		//
		//	★ 半开候选的契约是「给一次自愈机会」（Candidate.HalfOpen 字段注释）
		//	  ⇒ 用 30s 全量 TTL 等于把「一次」变成「30 秒内持续轰击冷却凭据」
		//	  ⇒ 与本功能目的相反（且会复现 429 自我放大闭环）。
		//	★ 短 TTL（candidateEmptyCacheTTL＝5s）保留缓存的减压作用，
		//	  同时把重复窗口从 30s 压到 5s；再叠加下面的陈旧兜底排除，
		//	  半开候选**不会**被端给后续请求。
		if candidateResponseHasHalfOpen(resp) {
			cacheTTL = candidateEmptyCacheTTL
		}
		// ★ 2026-12-06（L381 轮 · S12 修法③ · 顺带②）：★ 新条目落库时**顺手
		// ★ 丢掉同一 key 的兜底保留条目** ★ ⇒ ★ 新鲜数据一到、★ 那条陈旧
		// ★ 保留条目就没有存在意义了 ★（★ 也顺带保证保留区不会无限增长 ★）。
		delete(c.candReserve, key)
		c.candCache[key] = cacheEntry[*resolveResponse]{
			value:     resp,
			expires:   now.Add(cacheTTL),
			createdAt: now,
		}
		return candidateFlightResult{response: resp, generation: queryGeneration}, nil
	})
	if err != nil {
		// Pass the invalidated error through, but keep a successfully
		// fetched response (2026-09-07) so the caller can serve it without
		// retrying — see the invalidated branch in getCandidates.
		result, _ := v.(candidateFlightResult)
		if errors.Is(err, errCandidateCacheInvalidated) && result.response != nil {
			return result.response, shared, err
		}
		return nil, shared, err
	}

	result := v.(candidateFlightResult)
	if !c.candidateGenerationIsCurrent(result.generation) {
		return nil, shared, c.candidateGenerationInvalidatedError(result.generation)
	}
	return result.response, shared, nil
}

func (c *Client) candidateGenerationIsCurrent(queryGeneration uint64) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.candGeneration == queryGeneration
}

func (c *Client) candidateGenerationInvalidatedError(queryGeneration uint64) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return &candidateGenerationInvalidatedError{queried: queryGeneration, current: c.candGeneration}
}

func planCount(resp *resolveResponse) int {
	if resp == nil {
		return 0
	}
	return len(resp.PlanOrder)
}

func candidateCount(resp *resolveResponse) int {
	if resp == nil {
		return 0
	}
	return len(resp.Candidates)
}

func candidateResponseNonEmpty(resp *resolveResponse) bool {
	return planCount(resp) > 0 && candidateCount(resp) > 0
}

// candidateResponseHasHalfOpen 报告这份响应里是否含半开兜底候选。
//
// ★ 2026-12-21（12h 审计轮 · F3）：半开候选的契约是「给一次机会自愈」
//
//	⇒ 它不该被普通候选缓存（30s）与陈旧兜底路径（TTL+30s grace）反复端出去。
func candidateResponseHasHalfOpen(resp *resolveResponse) bool {
	return resp != nil && resp.HasHalfOpen
}

func staleCandidateCacheUsable(entry cacheEntry[*resolveResponse], now time.Time) bool {
	return candidateResponseNonEmpty(entry.value) &&
		// ★ 半开候选不走陈旧兜底（理由同 F3）
		!candidateResponseHasHalfOpen(entry.value) &&
		!entry.expires.IsZero() && now.Before(entry.expires.Add(candidateCacheStaleGrace))
}

func canServeStaleCandidateCache(ctx context.Context, err error, entry cacheEntry[*resolveResponse], now time.Time) bool {
	return ctx != nil && ctx.Err() == nil && isRetryableDBError(err) && staleCandidateCacheUsable(entry, now)
}

// candidateOutageGrace bounds how long an expired-but-present candidate
// cache entry may still serve while the DB query fails with a retryable
// infrastructure error (2026-09-04 availability work). The original
// staleCandidateCacheUsable window (TTL 30s + 30s grace) covers blips;
// without this wider window every relay request fails ~60s into a real DB
// outage because getCandidates is a hard prerequisite of routing.
const candidateOutageGrace = time.Hour

// canServeCandidateCacheDuringOutage reports whether the expired entry may
// be served past the ordinary stale grace because the DB has been down for
// an extended period. Same preconditions as canServeStaleCandidateCache
// (live context, retryable error, non-empty entry) but with the outage
// window; the db_empty_fallback path in fetchCandidateGeneration
// deliberately keeps the SHORT window so a healthy-but-changed DB is never
// masked by hour-old cache.
func canServeCandidateCacheDuringOutage(ctx context.Context, err error, entry cacheEntry[*resolveResponse], now time.Time) bool {
	return ctx != nil && ctx.Err() == nil && isRetryableDBError(err) &&
		candidateResponseNonEmpty(entry.value) &&
		!entry.expires.IsZero() && now.Before(entry.expires.Add(candidateOutageGrace))
}

// logCandidateDiagnostic 是 candidate_diag 事件的统一出口：指标每事件 +1
// （口径=事件发生数，与日志无关），日志按事件分流——
//
//	· `db_empty`：同一 (model, tenant) 在 5 分钟冷却窗内只放行首条
//	  （R-76-3，2026-11-14：211 实测同一不可用模型逐请求重复 427 条/h，
//	  归因结论在处置前不变 ⇒ 重复条压掉、下一条放行时附 suppressed=N；
//	  其余事件罕见或为状态变化信号，逐条保留）。
func logCandidateDiagnostic(event string, args ...any) {
	recordCandidateDiagnostic(event)
	if event == "db_empty" {
		model, tenant, cause := diagArgsKeyFields(args)
		// ★ cause 进键 ⇒ 归因变了就是新键 ⇒ 立刻放行（R-76-3 批判审计补）。
		allowed, suppressed := candidateDiagLogGateInstance.allow(event, model, tenant, cause, time.Now())
		if !allowed {
			return
		}
		if suppressed > 0 {
			args = append(args, "suppressed_repeats", suppressed)
		}
	}
	slog.Warn("[candidate_diag] "+event, args...)
}

// diagArgsKeyFields 从 args（key, value 交替对）里取 "model"、"tenant_id" 与
// "cause_class" 的字符串值；缺失时返回空串（空值仍构成合法键，只是所有缺
// 字段的调用方共享一个桶——与旧行为相比不会更差）。
//
// ★ "cause_class" 是 R-76-3 批判审计补的第三个键字段：有界归因类，
// 让「归因变了 ⇒ 立刻放行」成立（见 candidate_diag_dedup.go 文件头）。
func diagArgsKeyFields(args []any) (model, tenant, cause string) {
	for i := 0; i+1 < len(args); i += 2 {
		key, _ := args[i].(string)
		switch key {
		case "model":
			model, _ = args[i+1].(string)
		case "tenant_id":
			tenant, _ = args[i+1].(string)
		case "cause_class":
			cause, _ = args[i+1].(string)
		}
	}
	return model, tenant, cause
}

func isRetryableDBError(err error) bool {
	if err == nil {
		return false
	}

	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}

	errStr := strings.ToLower(err.Error())
	// 2026-12-22 (gwload full L3 incident): classifyRoutingError maps ANY
	// error text containing "connection"/"timeout"/"deadline exceeded" to
	// routing_connection_error (503). The retry predicate used to match only
	// a hand-picked subset ("connection refused"/"reset"/"closed"), so real
	// pgx/network shapes like "use of closed network connection" or
	// "terminating connection due to administrator command" were neither
	// retried in loadCandidatesByModalityDB nor allowed to serve stale cache
	// (canServeStaleCandidateCache also calls this predicate) ⇒ a single
	// broken pooled connection surfaced as an unexplained 503.
	// Keep this predicate aligned with classifyRoutingError's connection family.
	return errors.Is(err, context.DeadlineExceeded) ||
		strings.Contains(errStr, "connection") ||
		strings.Contains(errStr, "timeout") ||
		strings.Contains(errStr, "broken pipe") ||
		strings.Contains(errStr, "no such host") ||
		strings.Contains(errStr, "deadline exceeded")
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) GetPolicy(ctx context.Context) (*Policy, error) {
	if !c.Enabled() {
		return DefaultPolicy(), nil
	}
	return c.getPolicyCached(ctx)
}

// GetProbeCandidates returns valid provider/credential/model bindings for
// diagnostics when normal routing has no executable candidates. It includes
// transiently unavailable nodes but excludes manual, disabled, and quota-exhausted credentials.
//
// The lookup is restricted to the calling tenant: a request that comes in
// for `tenant=X` will never probe a credential owned by `tenant=default`,
// because that would leak probe traffic and noise into the default
// tenant's request_logs.
func (c *Client) GetProbeCandidates(ctx context.Context, model, profile, tenantID string) ([]Candidate, error) {
	if !c.Enabled() || c.dbPool == nil {
		return nil, fmt.Errorf("routing DB not configured")
	}
	canonical := strings.TrimSpace(modelname.CanonicalizeClientModel(model))
	if canonical == "" {
		return nil, nil
	}
	tenantID = normalizeCandidateTenant(tenantID)
	// 2026-07-17 audit fix (P1): profile was previously a dead parameter.
	// Normalise it the same way resolveModelDB/aliasRawNamesDB do so the
	// alias EXISTS path honours client_profiles (empty matches all, matching
	// the legacy single-profile behaviour).
	profile = strings.TrimSpace(strings.ToLower(profile))
	// 2026-07-17 audit fix (P0): the previous query referenced
	// `ma.canonical_name`, but model_aliases has no such column (only
	// raw_name + canonical_id). PostgreSQL rejected the whole query with
	// "column ma.canonical_name does not exist", so GetProbeCandidates
	// ALWAYS errored and the executor silently fell back to the already-
	// filtered params.Candidates — the no-candidate full-set probe never
	// fired in production.
	//
	// The canonical_name lives on models_canonical, reached via
	// model_aliases.canonical_id OR model_offers.canonical_id. We now match
	// the same 4-path matrix as loadCandidatesByModalityDB
	// (canonical_raw_name / standardized_name / models_canonical via the
	// offer's canonical_id / alias EXISTS) so the probe set lines up with
	// what the router can actually route.
	//
	// The alias JOIN is also downgraded from INNER to LEFT: the previous
	// INNER JOIN dropped every offer that had no model_aliases row, so a
	// model served only via canonical_raw_name (no alias registered) was
	// invisible to probes.
	rows, err := c.dbPool.Query(ctx, `
		SELECT DISTINCT ON (c.id, mo.raw_model_name)
		       c.id::int, p.id::int, p.base_url, p.protocol, `+directLocalSQL+`,
		       COALESCE(mo.outbound_model_name, mo.raw_model_name),
		       mo.raw_model_name, COALESCE(mo.billing_mode, 'per_token'), mo.canonical_id,
		       COALESCE(mc.residency, 'unknown')
		FROM model_offers mo
		JOIN credentials c ON c.id = mo.credential_id
		JOIN providers p ON p.id = c.provider_id
		LEFT JOIN model_name_mapping mnm
		       ON mnm.raw_model_name = mo.canonical_raw_name
		-- ★ 2026-12-30 W4 ★ canonical 解析与主查询 candidateQuerySQLBaseTemplate
		-- 同源（mo.canonical_id → 该 offer 的 active 别名 → standardized_name
		-- 回退）。差别只有一点：主查询 JOIN model_aliases 可能一行变多行（外层
		-- 再过滤/去重）；探测路径是 SELECT DISTINCT ON (c.id, mo.raw_model_name)，
		-- 多行时只会留下任意一条（可能恰好是 disabled canonical 那条 ⇒ 整条
		-- offer 被误过滤）⇒ 这里改用标量子查询，并优先非 disabled 的别名
		-- canonical（ORDER BY 先按是否 disabled 再按 canonical_id LIMIT 1）：
		-- 多别名里只要有一条指向非 disabled canonical 就保留该 offer，与主
		-- 查询按行展开后状态闸保留的结果同义（若全部别名都指向 disabled 则
		-- 仍被状态闸排除）。该解析不带 client_profiles 过滤（过滤只属于下面
		-- 的 EXISTS 匹配臂）。回退子查询保留 status != 'disabled'，与主查询
		-- 完全一致（canonical_id NULL 且只有 disabled canonical 按
		-- standardized_name 命中时 mc 为 NULL、状态闸放行 ⇒ 主查询与探针
		-- 共有的既有边界，本切片只登记不改）。
		LEFT JOIN models_canonical mc ON mc.id = COALESCE(
			mo.canonical_id,
			(SELECT ma.canonical_id FROM model_aliases ma
			  LEFT JOIN models_canonical mca ON mca.id = ma.canonical_id
			  WHERE ma.raw_name = mo.canonical_raw_name
			    AND COALESCE(ma.status, 'active') = 'active'
			  ORDER BY (COALESCE(mca.status, 'active') = 'disabled'), ma.canonical_id
			  LIMIT 1),
			(SELECT mc2.id FROM models_canonical mc2
			  WHERE mc2.canonical_name = mo.standardized_name
			    AND COALESCE(mc2.status, 'active') != 'disabled'
			  ORDER BY mc2.id
			  LIMIT 1))
		WHERE p.tenant_id = $2
		  AND p.enabled = TRUE
		  AND COALESCE(p.manual_disabled, FALSE) = FALSE
		  AND COALESCE(p.base_url, '') <> ''
		  AND COALESCE(p.protocol, '') <> ''
		  AND COALESCE(c.status, 'active') = 'active'
		  AND COALESCE(c.lifecycle_status, 'active') = 'active'
		  AND COALESCE(c.manual_disabled, FALSE) = FALSE
		  AND COALESCE(c.quota_state, 'ok') NOT IN ('permanently_exhausted', 'balance_exhausted', 'periodic_exhausted')
		  AND COALESCE(mo.unavailable_reason, '') NOT LIKE 'manual%'
		  AND (
		    mo.canonical_raw_name = $1
		    OR mo.standardized_name = $1
		    OR mnm.standardized_name = $1
		    OR lower(mc.canonical_name) = $1
		    OR EXISTS (
		        SELECT 1 FROM model_aliases ma
		        WHERE ma.raw_name = $1
		          AND COALESCE(ma.status, 'active') = 'active'
		          AND (
		              ma.client_profiles IS NULL
		              OR cardinality(ma.client_profiles) = 0
		              OR $3 = ANY(ma.client_profiles)
		              OR $3 = ''
		          )
		          AND (
		              (mo.canonical_id IS NOT NULL AND ma.canonical_id = mo.canonical_id)
		              OR (mo.canonical_id IS NULL AND ma.canonical_id IS NULL)
		          )
		    )
		  )
		  -- ★ 2026-12-30 W4 ★ 与主查询同款的 canonical 停用闸：禁用/软删
		  -- （status='disabled'）的 canonical 不得进入无候选探针候选集。
		  AND COALESCE(mc.status, 'active') != 'disabled'
		ORDER BY c.id, mo.raw_model_name, p.id
	`, canonical, tenantID, profile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var candidates []Candidate
	seen := make(map[string]struct{})
	for rows.Next() {
		var candidate Candidate
		if err := rows.Scan(&candidate.CredentialID, &candidate.ProviderID, &candidate.BaseURL, &candidate.Protocol, &candidate.DirectLocal, &candidate.RawModel, &candidate.OfferRawModel, &candidate.BillingMode, &candidate.CanonicalID, &candidate.Residency); err != nil {
			return nil, err
		}
		key := fmt.Sprintf("%d|%s", candidate.CredentialID, candidate.OfferRawModel)
		if _, ok := seen[key]; ok {
			continue
		}
		// 同上：候选加载出口统一归一协议脏值（providers.protocol 无 CHECK）。
		if normalized, normErr := catalog.NormalizeProviderProtocol(candidate.Protocol); normErr == nil {
			candidate.Protocol = normalized
		}
		seen[key] = struct{}{}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 2026-11-28 协议自适应：整批扫描完之后再消解——消解需要「该 provider 声明了
	// 哪些协议可用」，那是一行 provider_settings，按 provider 批量取一次，不按
	// 候选行取。NormalizeProviderProtocol 对 'adaptive' 返回 error（它不在
	// canonical 枚举里），所以选择器会原样活到这一步。
	c.resolveAdaptiveCandidates(ctx, candidates)
	// Probe candidates are a routing candidate surface too (the executor calls
	// this when normal routing yields none). Apply the same P5 egress gate so
	// a Bank tenant cannot probe a restricted-residency model through the
	// no-candidate diagnostics path while normal routing blocks it.
	return c.applyCandidateEgressGate(ctx, model, profile, tenantID, "", candidates), nil
}

// ModelKnown reports whether the model name has any explicitly-registered
// provider offer or alias. It deliberately excludes models_canonical because
// that table is auto-populated on first sighting by resolveModelDB — using
// it would let the auto-insert mask typos in client requests as 503
// "no_candidate" instead of 400 "invalid_model". The check is one cheap
// SQL with three indexed equality predicates on provider_models.standardized_name,
// provider_models.raw_model_name, and model_aliases.raw_name.
func (c *Client) ModelKnown(ctx context.Context, model string) bool {
	if !c.Enabled() {
		// lite 兜底：SQLite 目录在场时由它回答「模型在册与否」。
		if fb := c.fallbackSnapshot(); fb != nil && fb.Enabled() {
			return fb.ModelKnown(ctx, model)
		}
		return false
	}
	if c.dbPool == nil || strings.TrimSpace(model) == "" {
		return false
	}
	lookup := modelname.CanonicalizeClientModel(model)
	if lookup == "" {
		return false
	}
	var found bool
	err := c.dbPool.QueryRow(ctx, modelKnownSQL, lookup).Scan(&found)
	if err != nil {
		return false
	}
	return found
}

const modelKnownSQL = `
		SELECT EXISTS (
			SELECT 1 FROM provider_models
			 WHERE canonical_raw_name = $1
			UNION ALL
			SELECT 1 FROM provider_models
			 WHERE standardized_name = $1
			UNION ALL
			SELECT 1 FROM model_aliases
			 WHERE raw_name = $1
			LIMIT 1
		)
`

func (c *Client) getPolicyCached(ctx context.Context) (*Policy, error) {
	c.mu.RLock()
	if c.polCache.value != nil && time.Now().Before(c.polCache.expires) {
		p := c.polCache.value
		c.mu.RUnlock()
		return p, nil
	}
	c.mu.RUnlock()

	v, err, _ := c.sf.Do("policy", func() (any, error) {
		pol, fetchErr := c.fetchPolicyDB(ctx)
		if fetchErr != nil {
			return DefaultPolicy(), nil
		}
		c.mu.Lock()
		c.polCache = cacheEntry[*Policy]{
			value:   pol,
			expires: time.Now().Add(10 * time.Second),
		}
		c.mu.Unlock()
		return pol, nil
	})
	if err != nil {
		return DefaultPolicy(), nil
	}
	return v.(*Policy), nil
}

// candidateResolveMaxAttempts bounds the transient-error retry budget of the
// candidate-resolution reads (resolveModelDB + aliasRawNamesDB). It mirrors
// loadCandidatesByModalityDB's maxAttempts/backoff contract: a single dead
// pooled connection must not turn into a request-visible 503 while the pool
// still has healthy connections.
const candidateResolveMaxAttempts = 3

// retryResolveRead runs a candidate-resolution DB read (resolveModelDB, which
// also covers aliasRawNamesDB) with retry-on-transient-DB-error. Reads are
// idempotent, so retrying the whole resolution is safe.
func retryResolveRead(ctx context.Context, fn func() (*resolveResponse, error)) (*resolveResponse, error) {
	var lastErr error
	for attempt := 0; attempt < candidateResolveMaxAttempts; attempt++ {
		resp, err := fn()
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if !isRetryableDBError(err) || attempt == candidateResolveMaxAttempts-1 {
			return nil, err
		}
		backoff := time.Duration(50*(attempt+1)) * time.Millisecond
		recordCandidateDiagnostic("db_query_retry")
		slog.Warn("[candidate_diag] resolve model db retry",
			"attempt", attempt+1,
			"max_attempts", candidateResolveMaxAttempts,
			"error", err.Error(),
			"backoff_ms", backoff.Milliseconds(),
		)
		if werr := waitForRetry(ctx, backoff); werr != nil {
			return nil, werr
		}
	}
	return nil, lastErr
}

func (c *Client) fetchCandidatesDB(ctx context.Context, model, profile, tenantID, modality string) (*resolveResponse, error) {
	if c.dbPool == nil {
		return nil, fmt.Errorf("routing DB not configured")
	}
	res, err := retryResolveRead(ctx, func() (*resolveResponse, error) {
		return c.resolveModelDB(ctx, model, profile)
	})
	if err != nil {
		return nil, err
	}
	cands, err := c.loadCandidatesByModalityDB(ctx, res.ClientModel, tenantID, modality)
	if err != nil {
		return nil, err
	}
	res.setCandidatePlan(cands)
	return res, nil
}

func (res *resolveResponse) setCandidatePlan(cands []Candidate) {
	res.localProviders = nil
	res.HasHalfOpen = false
	res.PlanOrder = make([]planEntry, len(cands))
	res.Candidates = make([]json.RawMessage, len(cands))
	for i, cand := range cands {
		if cand.DirectLocal {
			if res.localProviders == nil {
				res.localProviders = make(map[int]int)
			}
			res.localProviders[cand.CredentialID] = cand.ProviderID
		}
		// A half-open plan must not survive as a normal or stale cache entry.
		res.HasHalfOpen = res.HasHalfOpen || cand.HalfOpen
		res.PlanOrder[i] = planEntry{
			CredentialID: cand.CredentialID, ProviderID: cand.ProviderID,
			RawModel: cand.RawModel, Tier: cand.Tier,
		}
		res.Candidates[i], _ = json.Marshal(cand)
	}
}

func (c *Client) resolveModelDB(ctx context.Context, model, profile string) (*resolveResponse, error) {
	profile = strings.TrimSpace(strings.ToLower(profile))
	if profile == "" {
		profile = ""
	}
	// 2026-07-14: every SQL comparison below uses provider_models.canonical_raw_name
	// (or model_aliases.raw_name / models_canonical.canonical_name), all of which are
	// persisted as lowercase. We compare with the lowercase form of the client's
	// request — modelname.CanonicalizeClientModel — so the SQL queries are now plain
	// equality lookups instead of `lower(col) = lower($1)`.
	rawLookup := modelname.CanonicalizeClientModel(model)

	// 2026-06-19 audit: walk the cross-form variant matrix so a
	// request like "claude-sonnet-4.6" matches a DB canonical
	// "claude-sonnet-4-6" (and the inverse).  The first matching
	// variant wins; we record it in ResolutionPath so admins can
	// see why a resolve landed where it did.
	variants := modelname.NormalizeRouteKeyAliases(model)
	if len(variants) == 0 {
		return &resolveResponse{ClientModel: model, ResolutionPath: "direct", RawModels: []string{rawLookup}}, nil
	}

	var canonicalID *int
	var canonicalName string
	var hitVariant string
	var hitPath string

	// (1) canonical_name match across the variant matrix.
	for _, v := range variants {
		err := c.dbPool.QueryRow(ctx, `
			SELECT id, canonical_name
			FROM models_canonical
			WHERE canonical_name = $1
			  AND COALESCE(status, 'active') = 'active'
		`, modelname.CanonicalizeClientModel(v)).Scan(&canonicalID, &canonicalName)
		if err == nil && canonicalID != nil {
			hitVariant = v
			hitPath = "canonical"
			break
		}
		if err != nil && err != pgx.ErrNoRows {
			return nil, err
		}
	}
	if canonicalID != nil {
		raw, err := c.aliasRawNamesDB(ctx, *canonicalID, profile)
		if err != nil {
			return nil, err
		}
		return &resolveResponse{
			ClientModel:    model,
			CanonicalName:  canonicalName,
			CanonicalID:    canonicalID,
			ResolutionPath: variantResolutionPath(hitPath, hitVariant, modelname.NormalizeRouteKey(model)),
			RawModels:      uniqueRawModels(append(raw, model)),
		}, nil
	}

	// (2) alias match across the variant matrix. ORDER BY length(name), name:
	// a raw_name can map to multiple canonicals (discovery seeds the bare
	// family alias for every date-suffix/wrapper-stripped raw, one per
	// provider canonical), so LIMIT 1 without ORDER BY was nondeterministic.
	// Shortest = the most-base/undated row, same tie-break as the matcher.
	for _, v := range variants {
		err := c.dbPool.QueryRow(ctx, `
			SELECT mc.id, mc.canonical_name
			FROM model_aliases ma
			JOIN models_canonical mc ON mc.id = ma.canonical_id
			WHERE ma.raw_name = $1
			  AND COALESCE(ma.status, 'active') = 'active'
			  AND COALESCE(mc.status, 'active') = 'active'
			  AND (
			      ma.client_profiles IS NULL
			      OR cardinality(ma.client_profiles) = 0
			      OR $2 = ANY(ma.client_profiles)
			      OR $2 = ''
			  )
			ORDER BY length(mc.canonical_name), mc.canonical_name
			LIMIT 1
		`, modelname.CanonicalizeClientModel(v), profile).Scan(&canonicalID, &canonicalName)
		if err == nil && canonicalID != nil {
			hitVariant = v
			hitPath = "alias"
			break
		}
		if err != nil && err != pgx.ErrNoRows {
			return nil, err
		}
	}
	if canonicalID != nil {
		raw, err := c.aliasRawNamesDB(ctx, *canonicalID, profile)
		if err != nil {
			return nil, err
		}
		return &resolveResponse{
			ClientModel:    model,
			CanonicalName:  canonicalName,
			CanonicalID:    canonicalID,
			ResolutionPath: variantResolutionPath(hitPath, hitVariant, modelname.NormalizeRouteKey(model)),
			RawModels:      uniqueRawModels(append(raw, model)),
		}, nil
	}

	// (3) full original client_model as a final fallback (covers
	// case-sensitivity edge cases where the operator stored the
	// alias in mixed case). Same deterministic ORDER BY as phase (2).
	if rawLookup != "" && rawLookup != strings.ToLower(modelname.NormalizeRouteKey(model)) {
		err := c.dbPool.QueryRow(ctx, `
			SELECT mc.id, mc.canonical_name
			FROM model_aliases ma
			JOIN models_canonical mc ON mc.id = ma.canonical_id
			WHERE ma.raw_name = $1
			  AND COALESCE(ma.status, 'active') = 'active'
			  AND COALESCE(mc.status, 'active') = 'active'
			  AND (
			      ma.client_profiles IS NULL
			      OR cardinality(ma.client_profiles) = 0
			      OR $2 = ANY(ma.client_profiles)
			      OR $2 = ''
			  )
			ORDER BY length(mc.canonical_name), mc.canonical_name
			LIMIT 1
		`, rawLookup, profile).Scan(&canonicalID, &canonicalName)
		if err == nil && canonicalID != nil {
			raw, err := c.aliasRawNamesDB(ctx, *canonicalID, profile)
			if err != nil {
				return nil, err
			}
			return &resolveResponse{ClientModel: model, CanonicalName: canonicalName, CanonicalID: canonicalID, ResolutionPath: "raw_fallback", RawModels: uniqueRawModels(append(raw, model, rawLookup))}, nil
		}
		if err != nil && err != pgx.ErrNoRows {
			return nil, err
		}
	}
	stdName := modelname.NormalizeRouteKey(model)
	if stdName != "" {
		// Junk-seed guard (2026-09-20): NormalizeRouteKey strips the vendor
		// prefix, so a client model like "claude/opus-5" used to blind-INSERT
		// a truncated canonical row "opus-5" even when claude-opus-5 already
		// existed. Only seed when no active canonical matches stdName under
		// separator/case folding AND stdName is not a bare suffix of an
		// existing longer canonical (the classic truncation shape).
		//
		// R50 fix (2026-09-21, live-DB verified): stdName is dash-form
		// (NormalizeRouteKey output) while the left side folds to
		// underscores — as written, `= $1` never matched and the suffix arm
		// used '%-' which can never match an underscore-folded left side,
		// so BOTH arms were dead and the guard suppressed nothing. Fold
		// stdName to underscores too and match the suffix on '%_'.
		var blocker string
		// R50：守卫谓词收敛为 modelname.JunkSeedGuardSQL 单一实现
		// （dash 形 stdName 对下划线折叠左侧的两臂全死缺陷同修）。
		err := c.dbPool.QueryRow(ctx, modelname.JunkSeedGuardSQL, stdName).Scan(&blocker)
		if err == nil {
			slog.Debug("auto_discovered seed suppressed: existing canonical",
				"client_model", model, "std_name", stdName, "existing", blocker)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("auto_discovered seed guard query failed", "error", err)
		} else {
			_, _ = c.dbPool.Exec(ctx, `
				INSERT INTO models_canonical (canonical_name, family, source, status)
				VALUES ($1, 'unknown', 'auto_discovered', 'active')
				ON CONFLICT (canonical_name) DO NOTHING
			`, stdName)
		}
	}
	return &resolveResponse{ClientModel: model, CanonicalID: nil, CanonicalName: "", ResolutionPath: "direct", RawModels: []string{stdName}}, nil
}

// variantResolutionPath appends ":variant" to the base path when the
// resolving variant differs from the model's normalized form, so the
// routing layer can tell that a cross-form hit happened.
//
//	"claude-sonnet-4.6" → match in canonical_name as "claude-sonnet-4-6"
//	→ ResolutionPath = "canonical:variant"
//
//	"claude-sonnet-4-6" → match in canonical_name as itself
//	→ ResolutionPath = "canonical"
func variantResolutionPath(base, hitVariant, normalized string) string {
	if base == "" {
		return "direct"
	}
	if hitVariant == "" || strings.EqualFold(hitVariant, normalized) {
		return base
	}
	return base + ":variant"
}

func (c *Client) aliasRawNamesDB(ctx context.Context, canonicalID int, profile string) ([]string, error) {
	rows, err := c.dbPool.Query(ctx, `
		SELECT raw_name
		FROM model_aliases
		WHERE canonical_id = $1
		  AND COALESCE(status, 'active') = 'active'
		  AND (
		      client_profiles IS NULL
		      OR cardinality(client_profiles) = 0
		      OR $2 = ANY(client_profiles)
		      OR $2 = ''
		  )
	`, canonicalID, profile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, rows.Err()
}

// loadCandidatesDB returns all routable offers for the given client model.
//
// Matching is done in SQL (P3 of 2026-06-18-model-match-and-404-plan.md):
//
//	lower(mo.raw_model_name) = $1              -- case-insensitive exact
//	OR lower(mo.standardized_name) = $1        -- provider-prefix-stripped exact
//	OR EXISTS alias match (ma.canonical_id = mo.canonical_id)
//
// The standardized_name path was added on 2026-06-23 to fix a class of
// "no available provider" outages: some providers register their model
// offers with a provider-namespaced raw_model_name (e.g.
// "minimaxai/minimax-m3" on NVIDIA NIM builds) while the standardized_name
// column already holds the prefix-stripped form ("minimax-m3"). Without
// this clause, offers whose raw_model_name carries a provider prefix are
// unreachable whenever the alias table is empty — which happens when the
// taxonomy YAML is absent (the TaxonomySync background worker logs
// "aliases:0") or the alias_sync ON CONFLICT clause errors out. The alias
// table remains the canonical source of cross-form name mapping, but
// standardized_name is a reliable, always-populated fallback that closes
// the gap.
//
// This removes the previous Go-side modelname.MatchModelOffer fuzzy filter
// which had family-specific heuristics (dot↔dash rewrites, feature overlap)
// and could over-match across distinct models (e.g. routing a request for
// "minimax-m3" to a credential offering "minimax-m2.7" when the SQL-level
// alias map was stale).
//
// The alias table is populated by discovery/alias_sync.go and by the
// discovery upsert path (modelcatalog.UpsertCredentialModel). New aliases
// for cross-form names (e.g. "claude-opus-4-6" ↔ "claude-opus-4.6") must be
// inserted there, not by adding more family-specific normalization rules
// here.
func (c *Client) loadCandidatesDB(ctx context.Context, clientModel, tenantID string) ([]Candidate, error) {
	return c.loadCandidatesByModalityDB(ctx, clientModel, tenantID, "")
}

// ModalityRoutingStrictEnv 把候选过滤从「语义负证据排除」升级为「只认
// 语义正证据」。
//
// 默认关闭是有意的。打开它意味着：**一个模型必须拿到两轮语义正证据才会
// 进图片/音频候选集**，而存量模型在核实任务跑完之前一条都不满足 ⇒ 全量
// 图片请求 503 no_candidate。所以它是逐环境灰度的开关，不是默认终态。
//
// 默认档（关闭）已经实现了「路由不信任结构级」：结构级「可承载」从不
// 提升路由信任，只有语义负证据能排除一个模型。缺省档与严格档的差别在于
// **未核实**这一态怎么对待——缺省放行（保住可用性），严格档不放行。
const ModalityRoutingStrictEnv = "LLM_GATEWAY_MODALITY_ROUTING_STRICT"

// modalityRoutingStrict 读严格模式开关。缺省 false。
func modalityRoutingStrict() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(ModalityRoutingStrictEnv)))
	switch v {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// modalityVerdictGateSQL 是候选集上的多模态判词闸门（迁移 825）。
//
// 缺省档：排除「所有已探绑定都判负、且没有任何一条是 unknown」的模型。
//
//	read_level='negative' 说明这个模型在**这个供应商**上被实测过读不出内容
//	（外层 NOT EXISTS：没有任何一条非 negative 的证据，含 confirmed 与
//	 unknown）；内层 NOT EXISTS 守着「还有没探透的就不下判词」——一个绑定
//	 超时留下的 unknown 不该把整个模型否掉。
//
//	这条只由语义负证据触发。结构级「可承载」永远不参与：它只说明上游收得
//	下图片内容块，不说明模型看得见，而把后者当前者正是本项目要修的缺陷。
//
// 严格档：在上面那条之外，图片/音频请求还要求该模型该模态存在
// read_level='confirmed' 的证据。$3 为空或为 'text' 的请求不受影响。
func modalityVerdictGateSQL(strict bool) string {
	// $3 is hard-coded rather than parameterised: the gate is only ever used
	// inside candidateQuerySQL, and splicing a backtick-concatenation into
	// the middle of this function would split its own literal into several
	// raw strings, which is exactly the shape sql_comment_syntax_test.go
	// scans for.
	gate := `

		  AND NOT (
		      $3 IN ('vision', 'audio', 'video')
		      AND EXISTS (
		          SELECT 1
		            FROM model_modality_verification mmv
		           WHERE mmv.canonical_id = mc.id
		             AND mmv.modality = $3
		             AND mmv.read_level = 'negative'
		             AND NOT EXISTS (
		                 SELECT 1
		                   FROM model_modality_verification mmv2
		                  WHERE mmv2.canonical_id = mc.id
		                    AND mmv2.modality = $3
		                    AND mmv2.read_level <> 'negative'
		             )
		      )
		  )`
	if !strict {
		return gate
	}
	return gate + `

		  AND NOT (
		      $3 IN ('vision', 'audio', 'video')
		      AND NOT EXISTS (
		          SELECT 1
		            FROM model_modality_verification mmv3
		           WHERE mmv3.canonical_id = mc.id
		             AND mmv3.modality = $3
		             AND mmv3.read_level = 'confirmed'
		      )
		  )`
}

// candidateQuerySQL returns the exact candidate-build SQL text (binding
// params $1=lowercased client model, $2=tenant_id, $3=modality).
//
// 2026-09-25 audit round 8 (D10, 252 real-db EXPLAIN first — 纪律⑳):
// model_offers and v_routable_credential_models are BOTH views over the
// same credential_model_bindings × provider_models base, so the old shape
// joined the full 1,831-row binding set against itself before the $1 match
// predicate pruned it (252 EXPLAIN: view-side join 243ms of a 220-390ms
// query, rows estimate 46 vs 1,830 actual — a 10x misestimate). The rewrite
// materializes the model-match half FIRST (WITH matched AS MATERIALIZED,
// ~20 rows for a hot model) and only then joins credentials/providers,
// the routable view, pricing and recent_success_rate. 252 measured: exec
// 220-390ms → 61ms, planning 195-260ms → 85ms. Result equivalence verified
// on 252 across 8 (model, modality) combos incl. empty-set and vision paths.
// decodeNativeEndpoints converts the JSONB array projected by the
// pep_lateral LEFT JOIN LATERAL in candidateQuerySQL() into the typed
// endpoint slice consumed by endpointselect.Select().
//
// r0926 audit finding #4 (coverage gap): the SQL shape test
// (candidate_query_sql_shape_test.go) only asserts that certain FRAGMENTS
// appear in the query TEXT. Nothing verified the other half of the contract —
// that the jsonb_build_object KEYS match the JSON tags on
// endpointselect.EndpointLite. selector.go states that invariant explicitly
// ("Changing them breaks the SQL projection; if you add a column, update both
// sides"), but a rename of a single struct tag would have kept the shape test
// green while silently producing zero-valued endpoints at runtime, which then
// fall through Stage 1 and quietly degrade every request to Stage 4. That is
// the exact "looks wired, isn't" failure this audit is about.
//
// Extracted as a pure function (not inline in the 60-column scan) purely so
// the correspondence is directly testable without standing up pgx.
func decodeNativeEndpoints(raw []byte, credentialID int) ([]endpointselect.EndpointLite, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var eps []endpointselect.EndpointLite
	if err := json.Unmarshal(raw, &eps); err != nil {
		return nil, fmt.Errorf("scan native endpoints for credential %d: %w", credentialID, err)
	}
	return eps, nil
}

func candidateQuerySQL() string {
	// The graded-modality gate is substituted in rather than inlined: it has
	// two shapes (default / strict), and concatenating it into the middle of
	// this raw string would split the literal in two, which makes every `//`
	// comment below the split point look like a Go comment inside SQL
	// (sql_comment_syntax_test.go) and hides the query's real shape.
	return strings.Replace(candidateQuerySQLBase(),
		"/*MODALITY_VERDICT_GATE*/", modalityVerdictGateSQL(modalityRoutingStrict()), 1)
}

func candidateQuerySQLBase() string {
	// ★ 模态接受臂**不在本文件里抄写**——它由 provider/modality_accept.go 的
	// 唯一片段渲染（$MODALITY → "$3"）。理由见该文件的注释：要防止
	// 「改一份忘另一份」（零候选建议列表那份 SQL 抄本曾经就在 domains/streaming
	// 里各写一遍）。
	// ★ 替换（而不是把片段拼进 raw string 中间）：拼接会把 raw string 拆成
	// 半个 ⇒ sql_comment_syntax_test.go 的扫描器在拆分点失明 ⇒ 那一段里的
	// `//` 注释对门完全隐形（实测见该测试的 TestSQLCommentScanner_SeesPastConcatenation）。
	//   占位符 + strings.Replace 保持主 SQL 是**一个**完整 raw string。
	return strings.Replace(candidateQuerySQLBaseTemplate, "/*MODALITY_ACCEPT_ARMS*/", ModalityAcceptArmsSQL("$3"), 1)
}

// candidateQuerySQLBaseTemplate 是候选集查询的正文；模态接受臂以
// /*MODALITY_ACCEPT_ARMS*/ 占位（见 candidateQuerySQLBase 的替换）。
// ★ 是 var 不是 const：正文里有 `+ brokenPairExcludeSQL(...) +` 的拼接
//
//	⇒ 不是常量表达式。
var candidateQuerySQLBaseTemplate = `
		WITH matched AS MATERIALIZED (
		SELECT mo.*, mc.id AS _mc_id, mc.context_window_override AS _mc_cw_override, mc.context_window AS _mc_cw,
		       mc.released_at AS _mc_released_at, mc.family AS _mc_family,
		       COALESCE(mc.residency, 'unknown') AS _mc_residency
		FROM model_offers mo
		LEFT JOIN model_name_mapping mnm
		       ON mnm.raw_model_name = mo.canonical_raw_name
			LEFT JOIN model_aliases ma
		       ON ma.raw_name = mo.canonical_raw_name
		      AND COALESCE(ma.status, 'active') = 'active'
		LEFT JOIN models_canonical mc ON mc.id = COALESCE(
			mo.canonical_id,
			ma.canonical_id,
			-- (2026-11-29 模型↔供应商匹配链审计): offers whose ONLY canonical
			-- linkage is standardized_name (canonical_id NULL + no ACTIVE alias —
			-- e.g. the alias exists but status='deprecated') still match the WHERE
			-- arms via standardized_name, yet the old join left mc.* NULL ⇒
			-- _mc_family empty ⇒ the endpoint selector falls back to Stage 1C and
			-- the raw→standard→family chain silently breaks for exactly these
			-- rows. Fall back to the canonical whose name equals the offer's
			-- standardized_name so family always resolves through the same
			-- linkage the match arms use.
			(SELECT mc2.id FROM models_canonical mc2
			  WHERE mc2.canonical_name = mo.standardized_name
			    AND COALESCE(mc2.status, 'active') != 'disabled'
			  ORDER BY mc2.id
			  LIMIT 1))
		WHERE (
		      -- (1) exact match on the offer's canonical_raw_name (lowercase)
		      mo.canonical_raw_name = $1
		      -- (2) standardized-name match: the offer's standardized_name column
		      -- holds the prefix-stripped lowercase form (set at upsert time).
		      OR mo.standardized_name = $1
		      -- (3) model_name_mapping lookup: centralized raw->standardized mapping
		      OR mnm.standardized_name = $1
				-- (4) alias match: client_model points to a canonical that this offer belongs to
				OR EXISTS (
				    SELECT 1 FROM model_aliases ma2
				    WHERE ma2.raw_name = $1
				      AND COALESCE(ma2.status, 'active') = 'active'
				      AND (
				          (mo.canonical_id IS NOT NULL AND ma2.canonical_id = mo.canonical_id)
				          OR (mo.canonical_id IS NULL AND ma2.canonical_id IS NULL)
				      )
				)
				-- (5) canonical-id match: legacy offers may retain a provider-prefixed
				-- canonical_raw_name while their canonical_id already points at the
				-- client-facing catalog name. Keep this in sync with admin resolve.
				OR lower(mc.canonical_name) = $1
			)
		  AND COALESCE(mc.status, 'active') != 'disabled'
		  			  AND (
			      /*MODALITY_ACCEPT_ARMS*/
			  )
			  /*MODALITY_VERDICT_GATE*/
		)
SELECT
			c.id::int AS credential_id,
			p.id::int AS provider_id,
			p.base_url,
			p.protocol,
			` + directLocalSQL + `,
			COALESCE(NULLIF(TRIM(p.catalog_code), ''), CASE WHEN mo.billing_mode='free' THEN p.code END, '') AS catalog_code,
			COALESCE(mo.routing_tier, 2)::int AS tier,
			COALESCE(mo.weight, 100)::int AS weight,
			COALESCE(mo.outbound_model_name, mo.raw_model_name) AS model_name,
			COALESCE(mo.standardized_name, '') AS standardized_name,
			COALESCE(mo.success_rate, 0.9)::float8 AS success_rate,
			COALESCE(mo.p95_latency_ms, 9999)::int AS p95_latency_ms,
			c.concurrency_limit,
			-- 2026-08-11 capacity-weighted LB: load concurrency_limit_auto so
			-- the candidate build can derive Weight from effective concurrency
			-- (auto-tuned limit, capped by the manual hard cap). See
			-- applyCapacityWeightedLB and domains/providerprofile/adapters.go
			-- GetModelScale for the canonical EffLimit formula.
			c.concurrency_limit_auto,
			COALESCE(c.fp_slot_limit, 20) AS fp_slot_limit,  -- 2026-06-24: 5→20
		-- 2026-07-15: per-credential RPM cap (migration 407). NULL/0 = unlimited.
		c.rpm_limit,
		-- 479: 并发/限流模式与队列参数（见 docs/会话优化v2/57）。
		COALESCE(c.concurrency_mode, 'concurrency') AS concurrency_mode,
		c.tpm_limit,
		c.max_queue_depth,
		c.max_queue_wait_ms,
				c.balance_usd::float8,
				-- 2026-09-19 成本感知选路：周期性计划窗口用量（5h/7d 探测，
				-- balance_floor_guard / periodic_quota_probe 写入）进入候选，
				-- 供 router 的 plan-quota 惩罚消费。NULL=无探测数据。
				c.plan_quota_used_percent::float8,
			COALESCE(c.circuit_state, 'closed') AS circuit_state,
			COALESCE(c.availability_state, 'ready') AS availability_state,
			COALESCE(c.quota_state, 'ok') AS quota_state,
			COALESCE(c.lifecycle_status, 'active') AS lifecycle_status,
			COALESCE(mo.unit_price_in_per_1m, pp_fb.plan_in)::float8 AS unit_price_in_per_1m,
			COALESCE(mo.unit_price_out_per_1m, pp_fb.plan_out)::float8 AS unit_price_out_per_1m,
			mo.cache_read_price_per_1m::float8 AS cache_read_price_per_1m,
			mo.cache_write_price_per_1m::float8 AS cache_write_price_per_1m,
			-- is_routable comes from the unified VIEW (manual > auto priority).
			-- Spec: 2026-06-12-credential-availability-audit-design §3.1
			COALESCE(v.is_routable, FALSE) AS runtime_routable,
			v.unavailable_reason,
				CASE WHEN cc.capability = 'prompt_caching' AND cc.supported IS TRUE THEN TRUE ELSE FALSE END AS supports_prompt_cache,
				COALESCE(cmcap.supported, FALSE) AS supports_native_responses,
			-- 三态：能力行是否存在。与上面的 COALESCE 并存，后者把
			-- 「没回填过」和「回填了但为 false」压成同一个 FALSE。
			(cmcap.id IS NOT NULL) AS supports_native_responses_known,
			COALESCE(cmstream.supported, FALSE) AS supports_native_responses_stream,
				COALESCE(cmb_mode.stream_mode, 'both') AS stream_mode,
				COALESCE(cc.evidence_json->>'cache_mode', '') AS cache_mode,
				COALESCE(mo.manual_priority, 99)::int AS manual_priority,
			-- 2026-09-07 (678): model_offers 视图补了 priority 列(== manual_priority),
			-- 但更稳的是直接引用 manual_priority:这是视图上唯一非空源,任何历史/未来
			-- priority 别名变化不会再次引入 42703。
			COALESCE(mo.manual_priority, 0) <> 0 AS priority,
			COALESCE(mo.active_sessions, 0)::int AS active_sessions,
			COALESCE(mo.consecutive_failures, 0)::int AS consecutive_failures,
			COALESCE(mo.currency, 'USD') AS currency,
			COALESCE(mo.billing_mode, 'per_token') AS billing_mode,
			mo.raw_model_name,
			COALESCE(mo.context_window_override, mo._mc_cw_override, mo._mc_cw) AS context_window,
			-- 2026-06-19 quality fix mode (017_quality_fix_mode.sql).
			-- Read from providers so the routing executor can pass the
			-- per-provider mode through to the relay stream reader and
			-- the non-stream body post-processor. Empty string means
			-- the column was just added and the row hasn't been backfilled
			-- (will be 'off' on next reconnect after the migration).
			COALESCE(NULLIF(p.quality_fix_mode, ''), 'off') AS quality_fix_mode,
			-- 2026-06-22 last-N success gate (035_routing_recent_success_rate.sql).
			-- Live success rate over the most recent 50 _request_logs rows for
			-- this (credential, outbound_model). rsr.samples=0 when there are
			-- no recent rows (cold start) — caller keeps the pair. rsr.rate is
			-- used both for the hard-exclude filter below and (via the
			-- RecentSuccessRate field) for soft de-prioritization in the router.
			rsr.rate   AS recent_success_rate,
			rsr.samples AS recent_samples,
			-- P1-B-③ (audit 2026-10-28 §4): prompt-cache affinity — see the
			-- chr LATERAL above. Feeds the router's cache dimension
			-- (RecentCacheRate); NULL = no signal → neutral.
			chr.rate   AS recent_cache_rate,
			chr.samples AS recent_cache_samples,
			-- r0924 supplier-protocol-optimization §3.4: per-candidate
			-- JSONB projection of the provider_endpoint_protocols rows
			-- (see pep_lateral LATERAL below). Empty array preserves the
			-- legacy single-endpoint fallback.
			pep_lateral.endpoints AS native_endpoints,
			mo.canonical_id,
			mo._mc_family,
			COALESCE(mo._mc_residency, 'unknown') AS residency
			FROM matched mo
			JOIN credential_model_bindings cmb_mode ON cmb_mode.id = mo.id
			JOIN credentials c ON c.id = mo.credential_id
			JOIN providers p ON p.id = c.provider_id

		LEFT JOIN v_routable_credential_models v
		       ON v.credential_id = mo.credential_id
		      AND (v.raw_model_name = mo.raw_model_name OR v.raw_model_name = mo.standardized_name)
			LEFT JOIN credential_capabilities cc ON cc.credential_id = c.id AND cc.capability = 'prompt_caching'
			LEFT JOIN credential_model_capabilities cmcap
			       ON cmcap.credential_model_binding_id = mo.id
			      AND cmcap.capability = 'native_responses_nonstream'
			LEFT JOIN credential_model_capabilities cmstream
			       ON cmstream.credential_model_binding_id = mo.id
			      AND cmstream.capability = 'native_responses_stream'
			LEFT JOIN LATERAL (
				SELECT
					NULLIF(pp.plan_json->>'input_per_1m', '')::float8 AS plan_in,
					NULLIF(pp.plan_json->>'output_per_1m', '')::float8 AS plan_out
				FROM pricing_plans pp
				WHERE pp.model_canonical_id = mo._mc_id
				  AND pp.effective_to IS NULL
				  AND (pp.credential_id = c.id OR pp.credential_id IS NULL)
				  -- R46 F2: 作用域守卫——排除"其他供应商"的 provider 级行。
				  -- admit 条件放行 credential_id IS NULL 的所有行，其中
				  -- scope='provider' 且 provider_id 属于别的供应商的行此前会
				  -- 落入 ELSE 2 档与全局行（provider_id IS NULL）仅按
				  -- effective_from 决胜负，他供应商较新价格可冒充全局默认价。
				  -- tenant 级行（scope='tenant'）是有意保留的 ELSE 2 档语义。
				  -- 注意（R47 注释精确化）：tier-1 判据 provider_id = p.id 不
				  -- 校验 scope，scope='tenant' 且带 provider_id=p.id 的混合行
				  -- 会落供应商档而非 ELSE 2——CHECK 不禁止该畸形形态，现网
				  -- tenant 行 provider_id 均为 NULL 不触发；数据卫生问题。
				  AND NOT (pp.scope = 'provider' AND pp.provider_id IS NOT NULL AND pp.provider_id <> p.id)
				-- 2026-09-19 成本自动填充优先级：凭据级 > 供应商级 > 全局。
				-- 供应商维护的价格表（scope='provider', provider_id=p.id）
				-- 从此真正参与候选取价，不再与全局行混级靠 effective_from
				-- 决胜负。
				ORDER BY CASE
				           WHEN pp.credential_id = c.id THEN 0
				           WHEN pp.provider_id = p.id THEN 1
				           ELSE 2
				         END,
				         pp.effective_from DESC
				LIMIT 1
			) pp_fb ON TRUE
		-- r0924 supplier-protocol-optimization §3.4: pull the supplier's full
		-- provider_endpoint_protocols set into each candidate row as a JSONB
		-- array. Empty array when the supplier has no endpoint subtable rows
		-- (legacy single-endpoint supplier; selector falls through to Stage 4).
		-- Anchored on p.id (provider) — the join key is the provider, not the
		-- credential, because one credential inherits its provider's entire
		-- endpoint set. Filtered by pep.enabled = TRUE so disabled endpoints
		-- never enter the decision path. Sorted primary-first, then weight
		-- DESC, then id ASC so the JSONB array order matches
		-- endpointselect's endpointPriorityLess comparator.
		--
		-- r0926 audit: the order here is PRESENTATION ONLY. Both selector
		-- entry points (pickBest and pickFamilyHit) re-sort with
		-- sortEndpointsByPriority before choosing, so the wire order cannot
		-- change the pick. It was previously weight ASC while the selector
		-- ranks weight DESC (higher weight = higher priority, the provider
		-- traffic-share semantics) — harmless but actively misleading, since
		-- the old comment claimed the wire order "avoids any post-scan
		-- shuffle", implying the selector trusts it. Aligned to DESC so the
		-- two can no longer drift apart.
		LEFT JOIN LATERAL (
			SELECT COALESCE(jsonb_agg(jsonb_build_object(
				'id',            pep.id,
				'protocol',      pep.protocol,
				'base_url',      pep.base_url,
				'is_primary',    pep.is_primary,
				'vendor_native', COALESCE(pep.vendor_native, ''),
				'enabled',       pep.enabled,
				'weight',        pep.weight,
				'health_status', pep.health_status
			) ORDER BY pep.is_primary DESC, pep.weight DESC, pep.id ASC), '[]'::jsonb) AS endpoints
			FROM provider_endpoint_protocols pep
			WHERE pep.provider_id = p.id AND pep.enabled = TRUE
		) pep_lateral ON TRUE
		-- Last-N success rate over request_logs. LATERAL so each candidate
		-- row carries its own recent (rate, samples). STABLE function, hits
		-- idx_request_logs_credential_ts (credential_id, ts DESC) so the
		-- LIMIT 50 is a 50-row index descent per candidate — not a window
		-- aggregate over the whole partitioned table.
		CROSS JOIN LATERAL recent_success_rate(c.id, mo.raw_model_name, 50) AS rsr
		-- P1-B-③ (audit 2026-10-28 §4): prompt-cache affinity signal — same
		-- last-N business rows, token-weighted cached-input share (migration
		-- 915). Same index-descent cost shape as rsr. NULL/0 samples = no
		-- signal; the router's cache dimension fail-opens to neutral exactly
		-- like rsr at cold start.
		CROSS JOIN LATERAL recent_cache_hit_rate(c.id, mo.raw_model_name, 50) AS chr
			WHERE ` + candidateTenantUsableSQL + `


		  -- 2026-09-25 audit round 8 (D10): the sibling-EXISTS hard gate that was
		  -- disabled here since 2026-08-27 ('AND FALSE' const-folded to TRUE by the
		  -- planner — never executed) was removed from the text; see git history
		  -- (MERGE-AUDIT 2026-08-27) if the lone-candidate fail-open gate is needed.
		  AND COALESCE(c.status, 'active') NOT IN ('disabled')
		  -- v.is_routable is FALSE for any model with manual disable at any layer
		  -- (provider.manual_disabled, credentials.manual_disabled, or cmb.unavailable_reason='manual')
		  AND v.is_routable = TRUE
		  -- 2026-10-08 migration 847: routing_scope hard isolation.
		  -- media_only credentials must never enter text/chat/embedding
		  -- candidate pools (prevents burning media-package keys on standard
		  -- completions). chat_only credentials are excluded from audio/video
		  -- dedicated endpoints. vision/multimodal keep all three scopes so
		  -- chat-embedded vision keys (chat_only/all) and dedicated media
		  -- keys (media_only) both remain selectable.
		  AND (
		      CASE
		        WHEN $3 = '' OR $3 = 'text' OR $3 = 'embedding' THEN
		          COALESCE(c.routing_scope, 'all') IN ('all', 'chat_only')
		        WHEN $3 IN ('audio', 'video', 'image') THEN
		          COALESCE(c.routing_scope, 'all') IN ('all', 'media_only')
		        ELSE
		          TRUE
		      END
		  )
		  -- 2026-06-22 defect (2): drop (credential, model) pairs whose
		  -- model_probe_state is 'broken_confirmed'. The probe worker marks a
		  -- binding broken_confirmed after 3 consecutive targeted-probe
		  -- failures; without this filter the pair stays routable as long as
		  -- the credential-level availability_state is 'ready', so the router
		  -- keeps re-selecting it (the cred-11/minimax-m3 loop).
		  AND ` + brokenPairExcludeSQL("mps", "c.id", "mo.raw_model_name") + `
		  -- 2026-11-14 migration 966: model lifecycle — drop stale models.
		  --
		  -- Semantics (deliberate, see the three arms):
		  --   * manual priority always wins — operators can pin any model;
		  --   * NULL released_at = unknown age ⇒ INCLUDED (fail-open). Most rows
		  --     have no verified date yet; excluding them would empty the pool;
		  --   * known date older than the threshold ⇒ excluded.
		  --
		  -- ★ released_at is read from the CTE projection (_mc_released_at), NOT
		  -- from the models_canonical alias: the outer query selects FROM
		  -- matched mo, where that alias is out of scope (it exists only inside
		  -- the matched CTE). Referencing it here fails PREPARE with
		  -- 42P01/missing-FROM-clause — verified against the 211 schema.
		  --
		  -- ★ The threshold subquery is wrapped in COALESCE(..., '2 years') at
		  -- the OUTER level. Putting COALESCE only inside the subquery is a
		  -- trap: when the settings row is missing the subquery yields no row,
		  -- the age comparison against NULL evaluates to NULL, the OR chain is
		  -- NULL, and every dated model is silently dropped — the exact
		  -- opposite of fail-open. The outer COALESCE makes "no setting" mean
		  -- "use the default".
		  AND (
		      COALESCE(mo.manual_priority, 0) > 0
		      OR mo._mc_released_at IS NULL
		      OR age(now(), mo._mc_released_at) <= COALESCE(
		          (SELECT (value #>> '{}')::interval
		             FROM settings_kv
		            WHERE key = 'model_lifecycle.stale_threshold'),
		          '2 years'::interval
		      )
		  )


		ORDER BY
			-- 2026-09-07 (678): mo.priority 不在视图里;manual_priority>0 等价于"被手动置顶"。
			CASE WHEN COALESCE(mo.manual_priority, 0) > 0 AND COALESCE(c.quota_state, 'ok') = 'ok' THEN 0 ELSE 1 END,
			CASE COALESCE(mo.billing_mode, 'per_token')
				WHEN 'free' THEN 1
				WHEN 'token_plan' THEN 1
				WHEN 'code_plan' THEN 1
				WHEN 'agent_plan' THEN 1
				WHEN 'monthly' THEN 1
				-- 848: duration / per-request media units stay in PAYG round
				-- (explicit ELSE arms keep audio_second|request from ever
				-- matching a plan bucket by accident if billing_mode is mis-set).
				WHEN 'audio_second' THEN 2
				WHEN 'request' THEN 2
				ELSE 2
			END,
			COALESCE(mo.manual_priority, 99),
			COALESCE(mo.routing_tier, 2),
			COALESCE(mo.weight, 100) DESC,
			-- Prefer the live recent rate when present; fall back to the static
			-- (often default 0.9) column. This makes healthy credentials sort
			-- above soft-degraded ones even when the static column is equal.
			COALESCE(rsr.rate, mo.success_rate, 0.9) DESC
	` // closing backtick shares the line (lone trailing backtick confuses the sql_comment_syntax_test scanner)

func (c *Client) loadCandidatesByModalityDB(ctx context.Context, clientModel, tenantID, modality string) ([]Candidate, error) {
	if c.dbPool == nil {
		return nil, nil
	}
	// 2026-07-14: provider_models.canonical_raw_name, model_aliases.raw_name,
	// and standardized_name are all persisted lowercase. The matching
	// columns below are equality-only lookups against this canonical key,
	// so we lowercase the client request once at the boundary instead of
	// wrapping each column in lower(col).
	clientModelLower := modelname.CanonicalizeClientModel(clientModel)

	// 2026-07-03: Bug #7 fix - support tenantID parameter
	// If tenantID is empty, use 'default' as fallback (backward compatibility)
	// ★ 2026-12-05（L350 轮）：回落逻辑收进共享件 normalizeCandidateTenant，
	// ★   与归因 SQL（candidate_empty_diag.go）同源 ⇒ 两条 SQL 的租户口径不可能分叉。
	tenantID = normalizeCandidateTenant(tenantID)

	var rows pgx.Rows
	var err error
	const maxAttempts = 3

	// 候选查询熔断（2026-10-28 routing_schema_error 轮）：open 期不碰库，
	// 把本请求 park 到冷却到期点（半开探测由醒来的第一个请求承担）。
	// 预算语义与事故修正记录见 awaitCircuitProbe。
	if err := c.awaitCircuitProbe(ctx, clientModel, tenantID, modality); err != nil {
		return nil, err
	}

	sqlText := candidateQuerySQL()
	cacheSignalDegraded := c.cacheSignal.degradedAt(time.Now())
	if cacheSignalDegraded {
		// ★ 已在降级态 ⇒ ⇒ 用降级 SQL（★ 降级态由 CAS 保证只有一次进入 ⇒ ⇒
		// ★ 这里拿到的降级 SQL 与当前口径一致）。
		sqlText, _ = candidateQuerySQLWithoutCacheSignal()
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		rows, err = c.dbPool.Query(ctx, sqlText,
			clientModelLower, tenantID, modality)

		if err == nil {
			c.candCircuit.RecordSuccess()
			break
		}

		// 可选信号 fail-open（2026-10-31）：chr 函数缺失不是候选查询故障——降级 SQL
		// 重试一次，且不计入熔断、不消耗瞬态重试预算。
		//
		// ★★★ **2026-10-31 12h 审计轮修正两处**：★★★ ★ ① 降级【不可用】时
		// ★★★ **不许打点说「已中性化」**（★ 旧实现无论降级是否真的生效都打点 ⇒ ⇒
		// ★★★ ⇒ **指标会谎报「已降级」，而查询其实仍在失败** ⇒ ⇒ ⇒ ★★ ⇒ 而那次
		// ★★★ 事故（2026-10-28）形态在指标上就【不可见】了）⇒ ⇒ ★★★ ② 打点与告警
		// ★★★ **只发生一次**（★ CAS ⇒ ⇒ 并发同窗的请求各打一次 ⇒ ⇒ 指标随并发放大
		// ★★★ ⇒ ⇒ 「降级次数」这个口径会被读错）。
		if !cacheSignalDegraded && isCacheSignalAbsent(err) {
			degradedSQL, applied := candidateQuerySQLWithoutCacheSignal()
			if !applied {
				// ★ 模板形态不匹配 ⇒ ⇒ 降级【不可用】⇒ ⇒ ⇒ 不许进入降级态
				// ★（★ 进入降级态但用的还是全量 SQL ⇒ 状态是假的）⇒ ⇒ ⇒
				// ★ 直接按硬失败处理（★ 与修复前行为一致 ⇒ fail-closed）。
				slog.Error("[candidate_diag] optional signal degrade UNAVAILABLE — candidate SQL template shape changed; degrade not applied",
					"model", clientModel, "tenant_id", tenantID,
					"expected_call_shape", candidateCacheSignalCallSQL)
				c.candCircuit.RecordFailure(time.Now())
				return nil, fmt.Errorf("query candidates failed: %w (context: model=%s, tenant_id=%s)", err, clientModel, tenantID)
			}
			first := c.cacheSignal.markDegraded(time.Now())
			cacheSignalDegraded = true
			sqlText = degradedSQL
			if first {
				// ★ 只有【赢得状态切换的那一个请求】才打点/告警 ⇒ ⇒ 指标口径 = 降级
				// ★ 【次数】，而不是【请求数】⇒ ⇒ ⇒ ★ 并发不再放大它。
				recordCandidateDiagnostic("optional_signal_degraded")
				slog.Warn("[candidate_diag] optional signal recent_cache_hit_rate missing — cache dimension degraded to neutral",
					"model", clientModel, "tenant_id", tenantID, "recheck_seconds", candidateCacheSignalRecheck.Seconds())
			}
			attempt--
			continue
		}

		if !isRetryableDBError(err) {
			c.candCircuit.RecordFailure(time.Now())
			return nil, fmt.Errorf("query candidates failed: %w (context: model=%s, tenant_id=%s)", err, clientModel, tenantID)
		}

		if attempt == maxAttempts-1 {
			c.candCircuit.RecordFailure(time.Now())
			return nil, fmt.Errorf("query candidates failed after %d attempts: %w (context: model=%s, tenant_id=%s)", maxAttempts, err, clientModel, tenantID)
		}

		backoff := time.Duration(50*(attempt+1)) * time.Millisecond
		recordCandidateDiagnostic("db_query_retry")
		slog.Warn("[candidate_diag] db query retry",
			"model", clientModel,
			"tenant_id", tenantID,
			"modality", modality,
			"attempt", attempt+1,
			"max_attempts", maxAttempts,
			"error", err.Error(),
			"backoff_ms", backoff.Milliseconds(),
		)

		if err := waitForRetry(ctx, backoff); err != nil {
			// 2026-11-15 P2审计修复: waitForRetry ctx cancel 也要 RecordFailure
			// (halfOpen 探测失败路径——未记失败会让 halfOpen 恒 true 且 openUntil 已过，
			// AllowProbe 永拒，全员秒败 503 直至进程重启)。
			c.candCircuit.RecordFailure(time.Now())
			return nil, fmt.Errorf("wait to retry candidate query failed: %w (context: model=%s, tenant_id=%s)", err, clientModel, tenantID)
		}
	}

	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Candidate
	for rows.Next() {
		var cand Candidate
		var offerRawModel string
		// concurrencyLimitAuto is the tuner-adjusted limit (see
		// credentialhealth/tuner.go); used below to derive a capacity-weighted
		// Weight when the operator has not set an explicit manual weight.
		var concurrencyLimitAuto *int
		var streamMode string
		// nativeEndpointsJSON is the aggregated JSONB array. The LATERAL

		// projection returns [] for providers without endpoint rows.
		var nativeEndpointsJSON []byte
		// modelFamily is a LEFT JOIN column (matched CTE carries mc.family):
		// SQL NULL when the offer resolves to no canonical row OR the
		// canonical row has no family set. pgx refuses to scan NULL into a
		// plain string, and one scan error fails the WHOLE candidate query —
		// (2026-11-29) 211: glm-asr / minimax-asr-1.0 are the two canonical
		// rows with family NULL ⇒ every request for them died with
		// routing_database_error from the moment the column was wired (A6).
		// Same convention as CanonicalID / ContextWindow / BlockReason above.
		var modelFamily *string
		if err := rows.Scan(
			&cand.CredentialID,
			&cand.ProviderID,
			&cand.BaseURL,
			&cand.Protocol,
			&cand.DirectLocal,
			&cand.CatalogCode,
			&cand.Tier,
			&cand.Weight,
			&cand.RawModel,
			&cand.StandardizedName,
			&cand.SuccessRate,
			&cand.P95LatencyMs,
			&cand.ConcurrencyLimit,
			&concurrencyLimitAuto,
			&cand.FpSlotLimit,
			&cand.RPMLimit,
			&cand.ConcurrencyMode,
			&cand.TPMLimit,
			&cand.MaxQueueDepth,
			&cand.MaxQueueWaitMS,
			&cand.BalanceUSD,
			&cand.PlanQuotaUsedPercent,
			&cand.CircuitState,
			&cand.AvailabilityState,
			&cand.QuotaState,
			&cand.LifecycleStatus,
			&cand.PriceInPer1M,
			&cand.PriceOutPer1M,
			&cand.CacheReadPricePer1M,
			&cand.CacheWritePricePer1M,
			&cand.Routable,
			&cand.BlockReason,
			&cand.SupportsPromptCache,
			&cand.SupportsNativeResponses,
			&cand.SupportsNativeResponsesKnown,
			&cand.SupportsNativeResponsesStream,
			&streamMode,
			&cand.CacheMode,

			&cand.ManualPriority,
			&cand.Priority,
			&cand.ActiveSessions,
			&cand.ConsecutiveFailures,
			&cand.Currency,
			&cand.BillingMode,
			&offerRawModel,
			&cand.ContextWindow,
			&cand.QualityFixMode,
			&cand.RecentSuccessRate,
			&cand.RecentSamples,
			&cand.RecentCacheRate,
			&cand.RecentCacheSamples,
			&nativeEndpointsJSON,
			&cand.CanonicalID,
			&modelFamily,
			&cand.Residency,
		); err != nil {
			return nil, err
		}
		// NULL family ⇒ empty wantFamily (selector Stage 1C), never an error.
		if modelFamily != nil {
			cand.ModelFamily = *modelFamily
		}
		cand.OfferRawModel = offerRawModel
		parsedMode, modeErr := ParseStreamMode(streamMode)
		if modeErr != nil {
			cand.StreamMode = StreamMode(streamMode)
			slog.Error("candidate has invalid stream mode; requests will fail closed",
				"credential_id", cand.CredentialID,
				"raw_model", offerRawModel,
				"stream_mode", streamMode,
			)
		} else {
			cand.StreamMode = parsedMode
		}
		// A missing endpoint mapping is represented by [] and leaves the

		// candidate on its protocol fallback path. NULL is not expected from
		// the SQL projection, but a nil scan also safely means no mapping.
		eps, epErr := decodeNativeEndpoints(nativeEndpointsJSON, cand.CredentialID)
		if epErr != nil {
			return nil, epErr
		}
		cand.NativeEndpoints = eps
		// 2026-09-23 协议命名审计：providers.protocol 无 CHECK 约束，历史
		// 行里存在 "openai" 等旧枚举/脏值。候选加载是所有出站分发的唯一
		// 入口，在这里统一归一到 catalog 枚举（"openai"→openai-completions、
		// "openai-response"→openai-responses 等）；无法识别的值保持原样，
		// 由执行器 default 分支按 chat 兼容处理。
		if normalized, normErr := catalog.NormalizeProviderProtocol(cand.Protocol); normErr == nil {
			cand.Protocol = normalized
		}
		applyCapacityWeightedLB(&cand, concurrencyLimitAuto)
		c.maybeExitSuspicious(cand.CredentialID, offerRawModel)
		out = append(out, cand)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// (2026-12-20 G4 半开兜底实施) 当正常候选为空时，尝试找到"最早恢复的被瞬时冷却候选"
	// 作为半开尝试，给它一次机会自愈。这解决了 211 实测的 390 次 no_candidate 零上游尝试问题。
	if len(out) == 0 {
		halfOpenCand, err := c.loadHalfOpenFallback(ctx, clientModel, tenantID, modality)
		if err != nil {
			slog.Warn("半开兜底查询失败，降级为空候选",
				"model", clientModel,
				"tenant", tenantID,
				"error", err.Error())
		} else if halfOpenCand != nil {
			halfOpenCand.HalfOpen = true
			out = []Candidate{*halfOpenCand}
			// ★ 2026-12-21（半开兜底遗留闭合轮 · R1 观测补点）：记录「选择面」计数
			// 按 unavailable_reason（词表值＝有限集合）。与 dispatch 侧的
			// dispatch_failover_total{kind="half_open_failed"} 配对，
			// 成功率 ≈ 1 − half_open_failed / llmgw_half_open_fallback_total。
			halfOpenReason := ""
			if halfOpenCand.BlockReason != nil {
				halfOpenReason = *halfOpenCand.BlockReason
			}
			recordHalfOpenFallback(halfOpenReason)
			slog.Info("半开兜底：从被冷却候选中取最早恢复的一个",
				"model", clientModel,
				"credential_id", halfOpenCand.CredentialID,
				"unavailable_reason", halfOpenCand.BlockReason)
		}
	}

	// 2026-12-21（余额归一化路由与访问套餐）：批量富化余额元数据与 24h 成本
	// 估计（失败 fail-open，不改旧字段），随后执行租户访问套餐门（未打包资源
	// 默认放行；套餐价回写候选价格字段）。
	c.enrichCandidateBalance(ctx, out)
	if gate := currentCandidateAccessGate(); gate != nil && len(out) > 0 {
		out = gate(ctx, tenantID, out)
	}

	// 2026-11-28 协议自适应：候选加载是出站分发的唯一入口，在这里把 'adaptive'
	// 选择器消解成具体协议（见 provider/adaptive_protocol.go）。必须在归一之后：
	// NormalizeProviderProtocol 不认 'adaptive'（它不进 canonical 枚举，否则会
	// 污染 provider_catalog.protocol 的 CHECK 语义），选择器正是靠这一点活到
	// 这里被消解。
	c.resolveAdaptiveCandidates(ctx, out)
	return out, nil
}

// halfOpenCredentialTransientReasons 是「凭据级」瞬时原因词表。
//
// ★ 2026-12-21 审计轮（词表对齐）★
// ★ 首版词表只有 cooling／quota_periodic_exhausted／recent_probe_unreachable 三类，
// ★ 而 211 真库的不可用主体是「凭据级限流」与「绑定级探测失败」
// ★ ⇒ 2026-12-21 实测：满足「有恢复时间」的 600 条不可用 binding 里，
// ★   **命中首版词表的 0 条**（主力是 availability_rate_limited 315、
// ★   binding_unavailable 134、availability_unreachable 15）
// ★ ⇒ ⇒ 半开兜底在生产上近乎死代码（本表按生产真实分类补齐）。
// ★ 仍然**排除**永久性形态：provider_disabled／credential_manual_disabled／
// ★ availability_auth_failed／availability_suspended（永久配额耗尽）等。
var halfOpenCredentialTransientReasons = []string{
	"availability_cooling",      // 凭据级冷却（首版）
	"availability_rate_limited", // 凭据级限流（211 真库主力：1269 条不可用 binding）
	"availability_unreachable",  // 凭据级不可达（网络瞬时）
	"quota_periodic_exhausted",  // 周期配额（视图原因优先级修复后可命中）
	"recent_probe_unreachable",  // 探测失败但可能恢复
}

// halfOpenBindingTransientReasons 是「绑定级」瞬时原因白名单。
//
// ★ 为什么单列一张表 ★：绑定级失败由**模型级**写入路径落 cmb.unavailable_reason
// （probe_timeout／probe_http_429／auto_credential_rate_limit …），
// 视图层把它们合流成 binding_unavailable ⇒ 凭据级词表永远命中不到它们。
// ★ 白名单只收「可自愈」形态 ★：5xx／超时／连接错误／限流 ⇒ 冷却到期后可用；
// ★ **401／403／404（鉴权、权限、模型不存在）不入表** ⇒ 不拿它们做半开试验。
var halfOpenBindingTransientReasons = []string{
	"probe_http_502",
	"probe_http_503",
	"probe_http_504",
	"probe_http_429",
	"probe_timeout",
	"probe_connection_error",
	"auto_credential_rate_limit",
	"auto_credential_transient",
	"auto_credential_timeout",
	"auto_credential_network",
	"auto_credential_upstream_down",
	"auto_credential_upstream_overloaded",
	"auto_credential_stream_timeout",
	"auto_credential_concurrent",
}

// loadHalfOpenFallback queries for a single half-open fallback candidate when
// all normally-routable candidates are unavailable. It looks for credentials
// that are blocked by transient reasons (cooling, rate limit, unreachable,
// periodic quota exhaustion, binding-level probe failures) and returns the one
// with the earliest recovery time.
//
// This implements G4 半开兜底 from the 2026-12-20 upstream stability audit:
// when no_candidate would otherwise return zero upstream attempts, give the
// "soonest-to-recover" candidate one half-open attempt to allow self-healing.
//
// (2026-12-20 G4 实施；2026-12-21 审计轮：词表对齐生产失败分类 ＋ 候选字段补全 ＋
//
//	上游模型名与正常路径同源)
func (c *Client) loadHalfOpenFallback(ctx context.Context, clientModel, tenantID, modality string) (*Candidate, error) {
	if c.dbPool == nil {
		return nil, nil
	}

	tenantID = normalizeCandidateTenant(tenantID)

	query, args := buildHalfOpenFallbackQuery(clientModel, tenantID, modality)

	var cand Candidate
	var blockReason string
	var upstreamModel string
	var offerRawModel string
	var streamMode string
	err := c.dbPool.QueryRow(ctx, query, args...).Scan(
		&cand.CredentialID,
		&cand.ProviderID,
		&cand.BaseURL,
		&cand.Protocol,
		&cand.DirectLocal,
		&cand.CatalogCode,
		&upstreamModel,
		&offerRawModel,
		&blockReason,
		&cand.CanonicalID,
		&cand.StandardizedName,
		&cand.Tier,
		&cand.Weight,
		&cand.SuccessRate,
		&cand.PriceInPer1M,
		&cand.PriceOutPer1M,
		&cand.CacheReadPricePer1M,
		&cand.CacheWritePricePer1M,
		&cand.Currency,
		&cand.BillingMode,
		&streamMode,
		&cand.P95LatencyMs,
		&cand.ActiveSessions,
		&cand.ConsecutiveFailures,
		&cand.ContextWindow,
		&cand.ConcurrencyLimit,
		&cand.RPMLimit,
		&cand.ConcurrencyMode,
		&cand.TPMLimit,
		&cand.MaxQueueDepth,
		&cand.MaxQueueWaitMS,
		&cand.BalanceUSD,
		&cand.PlanQuotaUsedPercent,
		&cand.Residency,
	)
	if err == pgx.ErrNoRows {
		return nil, nil // 没有可用的半开候选
	}
	if err != nil {
		return nil, fmt.Errorf("half-open fallback query failed: %w", err)
	}

	cand.RawModel = upstreamModel
	cand.OfferRawModel = offerRawModel
	cand.StreamMode = StreamMode(streamMode)
	cand.BlockReason = &blockReason
	// ★ 2026-12-21（半开兜底遗留闭合轮 · R5）：Tier / Weight / SuccessRate
	// 不再写死 2 / 100 / 0.5 —— 改由查询从绑定自身取数（默认值与正常路径
	// 对齐：2 / 100 / 0.9，见 buildHalfOpenFallbackQuery 的 SELECT 注释）。
	return &cand, nil
}

// buildHalfOpenFallbackQuery 构造半开兜底的候选查询与参数。
//
// ★ 为什么要单独抽出来 ★：这条 SQL 承载了「哪些失败形态值得做半开试验」
// （词表）与「半开候选带哪些字段」（F2）两条生产语义，
// 而它们此前藏在函数体里 ⇒ **没有任何测试能钉住** ⇒ 首版词表与生产失败分类
// 脱节整整两天、没有任何门发现（本轮审计根因之一）。
// 抽成纯函数后，词表与字段面都能被单测钉住（见 candidate_half_open_query_test.go）。
//
// ★ 2026-12-21（L445 轮）补一条**仍未闭合**的缺口：模型键匹配。
//
// ★ 现象：首版（与本轮词表修复之前）用 `WHERE v.raw_model_name = $1`，
//
//	$1 = clientModel（**客户端面**的小写规范键，如 `glm-5.3-flash`）；
//	而 `v.raw_model_name` 是 `provider_models.raw_model_name` =
//	**供应商面**的名字 —— discovery 明确保持原样（discovery/discovery.go:683-686：
//	「rawName is the PROVIDER-facing name … and is kept unchanged」）。
//
// ★ 主候选查询（candidateQuerySQL）走的是 **model_offers 上的 5 条匹配臂**
//
//	（canonical_raw_name / standardized_name / mnm.standardized_name /
//	model_aliases / lower(canonical_name)），**不是** raw_model_name。
//	⇒ 半开查询只留 raw_model_name 一条，等于把 5 条臂砍到 1 条。
//
// ★ 211 生产实测（2026-12-21 只读核对）：
//
//	· provider_models 共 3421 行，其中 **1156 行（34%）带供应商前缀**
//	  （`z-ai/glm-5.2` / `meta/llama-3.3-70b-instruct` / `minimaxai/minimax-m3` …）
//	⇒ 对这些模型，半开查询恒命中 0 行。
//
// ★ 与本轮词表修复的关系：词表修好的是「**原因**面」，模型键修好的是
//
//	「**模型**面」—— 两者**独立**：原因面对了但模型键不对，仍然命中 0 行。
//	⇒ 本轮词表修复后实测可达行数 = 0（模型键未修）；
//	  本轮模型键修复后实测可达行数 = 1993。
//
// ★ 2026-12-21（R3 轮）再补「**恢复时间**面」★：
//
//	凭据级原因（视图按 credentials 判定）的恢复时间写在 credentials 上
//	（availability_recover_at / quota_recover_at），而 writer.go 的
//	KindQuotaPeriodic 臂与 node_probe_write_through.go 的
//	quotaCredentialSQL(KindQuotaPeriodic) 都只写 credentials、不写
//	cmb.unavailable_recover_at ⇒ 旧谓词（只认 cmb 恢复时间）下
//	quota_periodic_exhausted 分支恒命中 0 行；同一缺口还挡住
//	availability_unreachable（105 条里 85 条 cmb 恢复时间为 NULL）。
//	⇒ 凭据级分支改用 GREATEST(c.availability_recover_at, c.quota_recover_at,
//	  cmb.unavailable_recover_at)（NULL 忽略、全 NULL 才返回 NULL）；绑定级分支
//	  仍只认 cmb 自己的恢复时间。
//	★ 为什么不是 COALESCE ★：2026-12-21 211 只读对照实测 —— COALESCE 会命中
//	  「非空但已过期」的首个字段并提前短路（如 zhima-max 的 availability_recover_at
//	  已过期、而其绑定 cmb 恢复时间/配额恢复时间在未来），**反而排除 17 条旧谓词
//	  原本能命中的行**（凭据级候选 42 vs GREATEST 60）；GREATEST 取最大有效恢复
//	  时间，既覆盖任一层兜底时间，也兼容旧行为（不丢行）。
//
// (2026-12-21 审计轮)
func buildHalfOpenFallbackQuery(clientModel, tenantID, modality string) (string, []interface{}) {
	// 构造占位符 $1, $2, ...：先凭据级词表、再绑定级白名单、最后 modality。
	args := []interface{}{clientModel, tenantID}
	credPlaceholders := make([]string, len(halfOpenCredentialTransientReasons))
	for i := range halfOpenCredentialTransientReasons {
		credPlaceholders[i] = fmt.Sprintf("$%d", len(args)+1)
		args = append(args, halfOpenCredentialTransientReasons[i])
	}
	bindPlaceholders := make([]string, len(halfOpenBindingTransientReasons))
	for i := range halfOpenBindingTransientReasons {
		bindPlaceholders[i] = fmt.Sprintf("$%d", len(args)+1)
		args = append(args, halfOpenBindingTransientReasons[i])
	}

	// ★★ 2026-12-21（12h 审计轮 · F4）：**模态判据改用全仓唯一权威片段** ★★
	//
	//	★ 原形态是**手抄**的 `mc.modality = $N`（精确相等）⇒ 语义与权威片段
	//	  **相反**：文本请求在正常路径接「一切非 embedding 登记模态」、
	//	  在半开池却只接 text；媒体请求正常路径放行 multimodal 登记、
	//	  半开池不可达 ⇒ **半开池 ⊊ 正常池** ⇒ 兜底覆盖不到主力。
	//	★ 现在改用 provider.ModalityAcceptArmsSQL（与正常路径、零候选建议
	//	  列表同一份渲染）⇒ 「改一份忘另一份」的风险消除。
	//	★ 模态参数**恒绑定**（不再按 modality != "" 条件追加）⇒ 占位符编号
	//	  稳定；模态为空时片段首臂 `$N = ''` 恒真 ⇒ 等价于不过滤。
	args = append(args, modality)
	modalityPlaceholder := fmt.Sprintf("$%d", len(args))
	modalityFilter := "AND (" + ModalityAcceptArmsSQL(modalityPlaceholder) + ")"

	// 简化查询：从 v_routable_credential_models 取被瞬时原因排除的候选，
	// 按 credential_model_bindings.unavailable_recover_at 升序取第一个
	query := fmt.Sprintf(`
		SELECT
			v.credential_id,
			v.provider_id,
			p.base_url,
			p.protocol,
			`+directLocalSQL+`,
			COALESCE(NULLIF(TRIM(p.catalog_code), ''), CASE WHEN cmb.billing_mode='free' THEN p.code END, '') AS catalog_code,
			-- ★ 2026-12-21 审计轮：上游模型名必须与正常路径同源。
			-- 正常路径用 COALESCE(mo.outbound_model_name, mo.raw_model_name)，
			-- 首版直接用 raw_model_name ⇒ 对「配了 outbound 别名」的绑定会发错模型
			-- （211 真库实测：12 个 provider_model 有别名、其中 15 条绑定当前不可用）。
			COALESCE(pm.outbound_model_name, v.raw_model_name) AS upstream_model_name,
			v.raw_model_name AS offer_raw_model,
			v.unavailable_reason,
			-- ★ F2 字段补全（2026-12-21 审计轮）：首版只取 7 列 ⇒ 价格／计费模式／
			-- 并发上限／流式模式全空 ⇒ 半开请求的计费与并发控制会退化。
			-- 这里与正常候选同源（model_offers 视图＝cmb ⋈ pm 的投影）。
			v.canonical_id,
			COALESCE(pm.standardized_name, '') AS standardized_name,
			-- ★ 2026-12-21（半开兜底遗留闭合轮 · R5）：Tier／Weight／SuccessRate
			-- 不再由 Go 侧写死 2／100／0.5 —— 改取绑定自身的真值（model_offers 视图
			-- 就是 cmb ⋈ pm 的投影 ⇒ cmb.routing_tier == mo.routing_tier）；
			-- 默认值与正常候选同款（2／100／0.9，见 candidateQuerySQLBaseTemplate）。
			COALESCE(cmb.routing_tier, 2)::int,
			COALESCE(cmb.weight, 100)::int,
			COALESCE(cmb.success_rate, 0.9)::float8,
			-- ★ 2026-12-21（半开兜底遗留闭合轮 · R2）：价格与正常路径同源 ——
			-- 绑定级价缺失时回落到 pricing_plans 档位价（pp_fb LATERAL，优先级
			-- 凭据级 > 供应商级 > 全局，作用域守卫逐字同款）。
			COALESCE(cmb.unit_price_in_per_1m, pp_fb.plan_in)::float8,
			COALESCE(cmb.unit_price_out_per_1m, pp_fb.plan_out)::float8,
			cmb.cache_read_price_per_1m::float8,
			cmb.cache_write_price_per_1m::float8,
			COALESCE(cmb.currency, 'USD') AS currency,
			COALESCE(cmb.billing_mode, 'per_token') AS billing_mode,
			COALESCE(cmb.stream_mode, 'both') AS stream_mode,
			COALESCE(cmb.p95_latency_ms, 0)::int AS p95_latency_ms,
			COALESCE(cmb.active_sessions, 0)::int AS active_sessions,
			COALESCE(cmb.consecutive_failures, 0)::int AS consecutive_failures,
			cmb.context_window_override,
			c.concurrency_limit,
			c.rpm_limit,
			COALESCE(c.concurrency_mode, 'concurrency') AS concurrency_mode,
			c.tpm_limit,
			c.max_queue_depth,
			c.max_queue_wait_ms,
			-- 2026-12-21（余额归一化路由）：半开候选与正常候选同源，必须带出
			-- 总余额与百分比用量，否则 enrichCandidateBalance 只能补到限时/计划
			-- 字段，TotalUSD/PercentUsed 为空 ⇒ 归一化缺输入。
			c.balance_usd::float8,
			c.plan_quota_used_percent::float8,
			COALESCE(mc.residency, 'unknown') AS residency
		FROM v_routable_credential_models v
		JOIN providers p ON p.id = v.provider_id
		JOIN credentials c ON c.id = v.credential_id
		JOIN credential_model_bindings cmb ON cmb.credential_id = v.credential_id
			AND cmb.provider_model_id = v.provider_model_id
		JOIN provider_models pm ON pm.id = cmb.provider_model_id
		-- ★ 2026-12-21（L445 轮 · G4 半开兜底可达性根修 · 模型键匹配）：
		--   经 model_offers 的**多臂匹配**把「客户端模型键」映射到供应商面的
		--   raw_model_name。理由与实测见下方注释块。
		-- ★ 2026-12-21（半开兜底遗留闭合轮）：JOIN 条件从
		--   mo.raw_model_name = pm.raw_model_name 改为 mo.id = cmb.id
		--   ——model_offers.id 就是 credential_model_bindings.id（视图定义），
		--   按 raw_model_name 关联会把同名的**其它**绑定也乘进来
		--   （211 真库实测：不可用绑定 4869 行 × raw_name join = 17835 行，3.7×
		--   扇出），且匹配臂判的是别人的 offer 的 canonical/alias 字段。
		-- ★★ JOIN 顺序：mo 必须先于 mnm/ma/mc ★★
		--   12h 审计轮（07aab12dc9）把 mc 的 JOIN 挪到 mo 之前、而其 ON 条件
		--   引用 mo.canonical_id / ma.canonical_id —— PostgreSQL 不允许
		--   JOIN 引用其后才出现的 FROM 项（211 真库实测直接报
		--   missing FROM-clause entry for table "mo"）⇒ 半开查询整条报错、
		--   兜底静默归零。本处恢复与主候选查询同款的顺序：
		--   mo → mnm → ma → mc。
		JOIN model_offers mo
			ON mo.id = cmb.id
		LEFT JOIN model_name_mapping mnm
		       ON mnm.raw_model_name = mo.canonical_raw_name
		LEFT JOIN model_aliases ma
		       ON ma.raw_name = mo.canonical_raw_name
		      AND COALESCE(ma.status, 'active') = 'active'
		LEFT JOIN models_canonical mc ON mc.id = COALESCE(
			mo.canonical_id,
			ma.canonical_id,
			-- ★ 2026-12-21（12h 审计轮 · F4）：与**正常路径同款**的 canonical 解析
			--   ★ 原形态是「mc.id = pm.canonical_id」⇒ 靠别名或 standardized_name
			--     建立 canonical 链的 offer，其 mc 为 NULL ⇒ 匹配臂(5)
			--     「lower(mc.canonical_name) = $1」失效 ⇒ 这类 offer 半开不可达
			--     （与 e1522daf42 声称的「与主查询同款」不符）。
			(SELECT mc2.id FROM models_canonical mc2
			  WHERE mc2.canonical_name = mo.standardized_name
			    AND COALESCE(mc2.status, 'active') != 'disabled'
			  ORDER BY mc2.id
			  LIMIT 1))
		-- ★ 2026-12-21（半开兜底遗留闭合轮 · R2）：pricing_plans 档位价兜底 ——
		-- 与正常候选查询的 pp_fb LATERAL 同款（有效期内、凭据级 > 供应商级 > 全局、
		-- 排除"其他供应商"的 provider 级行、provider_id IS NULL 的全局行放行）。
		-- 211 真库实测（2026-12-21）：半开池当时 ~1.2k 条绑定的 unit_price_in_per_1m
		-- 为 NULL（多数是 freellm-unified 的 1279 条）⇒ 旧形态按「无价」结算。
		LEFT JOIN LATERAL (
			SELECT
				NULLIF(pp.plan_json->>'input_per_1m', '')::float8 AS plan_in,
				NULLIF(pp.plan_json->>'output_per_1m', '')::float8 AS plan_out
			FROM pricing_plans pp
			WHERE pp.model_canonical_id = mc.id
			  AND pp.effective_to IS NULL
			  AND (pp.credential_id = c.id OR pp.credential_id IS NULL)
			  AND NOT (pp.scope = 'provider' AND pp.provider_id IS NOT NULL AND pp.provider_id <> p.id)
			ORDER BY CASE
			           WHEN pp.credential_id = c.id THEN 0
			           WHEN pp.provider_id = p.id THEN 1
			           ELSE 2
			         END,
			         pp.effective_from DESC
			LIMIT 1
		) pp_fb ON TRUE
		WHERE (
		      mo.canonical_raw_name = $1
		      OR mo.standardized_name = $1
		      OR mnm.standardized_name = $1
		      OR lower(mc.canonical_name) = $1
		      OR EXISTS (
		          SELECT 1
		          FROM model_aliases ma2
		          WHERE ma2.raw_name = $1
		            AND COALESCE(ma2.status, 'active') = 'active'
		            AND (
		                (mo.canonical_id IS NOT NULL AND ma2.canonical_id = mo.canonical_id)
		                OR (mo.canonical_id IS NULL AND ma2.canonical_id IS NULL)
		            )
		      )
		    )
		  AND v.tenant_id = $2
		  AND v.is_routable = FALSE
		  -- ★ 2026-12-21（12h 审计轮 · F5）：**canonical 已停用 ⇒ 不得半开** ★
		  --   ★ 正常路径有这一条（「AND COALESCE(mc.status,'active') != 'disabled'」）
		  --     ⇒ 半开路径漏了它 ⇒ 被运维停用的 canonical，其冷却绑定仍会被
		  --     半开选中 ⇒ 误伤。
		  AND COALESCE(mc.status, 'active') != 'disabled'
		  -- ★ 2026-12-21（R3 轮 · 周期配额半开分支不再不可达）★
		  --   半开候选的「恢复时间」必须按**原因层级**取源：
		  --   · 凭据级原因（视图按 credentials 判定：cooling/rate_limited/
		  --     unreachable/quota_periodic_exhausted/recent_probe_unreachable）
		  --     的恢复时间写在 **credentials** 上（availability_recover_at ／
		  --     quota_recover_at）—— 不是每条写入路径都同步写 cmb：
		  --     writer.go 的 KindQuotaPeriodic 臂与 node_probe_write_through.go
		  --     的 quotaCredentialSQL(KindQuotaPeriodic) 都只写 credentials ⇒
		  --     cmb.unavailable_recover_at 恒为 NULL ⇒ 旧谓词
		  --     （只认 cmb.unavailable_recover_at）下该分支**恒命中 0 行**。
		  --     211 只读实测（2026-12-21）：quota_state='periodic_exhausted' 2 个凭据
		  --     ／33 条绑定；availability_unreachable 105 条里 85 条 cmb 恢复时间
		  --     为 NULL 而 c.availability_recover_at 在未来。
		  --   · 绑定级原因（binding_unavailable ＋ cmb 瞬时白名单）仍**只认
		  --     cmb 自己的恢复时间**（凭据级恢复时间与这条绑定的冷却无关）。
		  --   ⇒ 凭据级分支加凭据级兜底：GREATEST(c.availability_recover_at,
		  --     c.quota_recover_at, cmb.unavailable_recover_at)；
		  --   绑定级分支逐字保持原判据。
		  --   ★ 不用 COALESCE：2026-12-21 211 只读对照实测，COALESCE 会被
		  --   「非空但已过期」的字段提前短路，反而排除 17 条旧谓词能命中的行
		  --   （凭据级候选 42 vs GREATEST 60）；GREATEST 忽略 NULL、取最大
		  --   有效恢复时间 ⇒ 任一层有未来恢复时间即可命中，且不丢旧行为。
		  AND (
		        (
		          v.unavailable_reason IN (%s)
		          AND GREATEST(c.availability_recover_at, c.quota_recover_at, cmb.unavailable_recover_at) IS NOT NULL
		          AND GREATEST(c.availability_recover_at, c.quota_recover_at, cmb.unavailable_recover_at) > NOW()
		        )
		     OR (
		          v.unavailable_reason = 'binding_unavailable'
		          AND cmb.unavailable_reason IN (%s)
		          AND cmb.unavailable_recover_at IS NOT NULL
		          AND cmb.unavailable_recover_at > NOW()
		        )
		  )
		  %s
		  -- 2026-12-20 审计补齐：视图的 CASE 先看 credentials.availability_state，
		  -- 后看 cmb.unavailable_reason='manual' ⇒ 冷却中的凭据上被管理员手动停用的
		  -- 绑定也会显示 availability_cooling；半开兜底不得动手动/受保护绑定。
		  AND LEFT(COALESCE(cmb.unavailable_reason, ''), 6) <> 'manual'
		  AND COALESCE(cmb.admin_protected, FALSE) = FALSE
		ORDER BY
		  CASE
		    WHEN v.unavailable_reason = 'binding_unavailable' THEN cmb.unavailable_recover_at
		    ELSE GREATEST(c.availability_recover_at, c.quota_recover_at, cmb.unavailable_recover_at)
		  END ASC,
		  v.credential_id ASC,
		  v.provider_model_id ASC
		LIMIT 1
	`, strings.Join(credPlaceholders, ","), strings.Join(bindPlaceholders, ","), modalityFilter)

	return query, args
}

// defaultManualWeight is the value the SQL layer fills via COALESCE(mo.weight,
// 100). It doubles as the sentinel for "operator did not set an explicit
// weight", which is how applyCapacityWeightedLB decides whether to override
// the manual weight with a capacity-derived one.
const defaultManualWeight = 100

// capacityWeightFloor / capacityWeightMax clamp the capacity-derived weight so
// a low-capacity credential still gets a non-zero share of first-choice
// attempts (promoteWeightedCandidate skips Weight<=0 candidates) and a
// high-capacity credential cannot monopolise the rotation. The clamp keeps
// the ratio meaningful: a credential with 2× the effective limit gets ~2× the
// first-attempt share, bounded so one giant credential doesn't starve the
// rest of the pool.
const (
	capacityWeightFloor = 1
	capacityWeightMax   = 1000
)

// applyCapacityWeightedLB derives Candidate.Weight from the credential's
// effective concurrency capacity (并发能力), so the router's weighted
// first-choice promotion (promoteWeightedCandidate) distributes session-first
// and error-triggered re-selection across healthy same-level nodes in
// proportion to their capacity — the load-balancing contract the gateway
// promises operators.
//
// Effective limit (mirrors domains/providerprofile/adapters.go GetModelScale):
//   - auto-tuned limit preferred, capped by the manual hard cap
//   - falls back to the manual hard cap when auto is unset
//   - unknown (both nil/0) → leave Weight at the default 100
//
// Override rules:
//   - if the operator set an explicit manual weight (≠ defaultManualWeight),
//     that weight is respected as-is — manual override always wins;
//   - otherwise Weight is set to clamp(effLimit, floor, max);
//   - Weight is never left at 0 (promoteWeightedCandidate treats 0 as
//     "skip", which would silently exclude a capacity-unknown credential).
//
// The derived weight is captured in the 30s candidate cache, so it is reused
// on every cache hit; admin force-enable / state changes invalidate the cache
// and the next rebuild picks up the latest concurrency_limit_auto.
func applyCapacityWeightedLB(cand *Candidate, concurrencyLimitAuto *int) {
	if cand == nil {
		return
	}
	// Respect an explicit operator weight (anything other than the SQL
	// default of 100). This preserves the manual escape hatch. The value is
	// clamped to capacityWeightMax so a stray model_offers.weight of 10^6
	// cannot monopolize the weighted first pick (R28 audit #22a) — the same
	// ceiling the capacity-derived branch already applies.
	if cand.Weight != defaultManualWeight {
		if cand.Weight <= 0 {
			cand.Weight = defaultManualWeight
		} else if cand.Weight > capacityWeightMax {
			cand.Weight = capacityWeightMax
		}
		return
	}
	manual := 0
	if cand.ConcurrencyLimit != nil {
		manual = *cand.ConcurrencyLimit
	}
	auto := 0
	if concurrencyLimitAuto != nil {
		auto = *concurrencyLimitAuto
	}
	eff := auto
	if eff <= 0 {
		eff = manual
	}
	if manual > 0 && eff > manual {
		eff = manual // never break the operator's hard cap
	}
	if eff <= 0 {
		// Capacity unknown — keep the default so the credential still
		// participates in weighted rotation.
		cand.Weight = defaultManualWeight
		return
	}
	eff = clampInt(eff, capacityWeightFloor, capacityWeightMax)
	cand.Weight = eff
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (c *Client) fetchPolicyDB(ctx context.Context) (*Policy, error) {
	if c.dbPool == nil {
		return nil, fmt.Errorf("policy DB not configured")
	}
	var pol Policy
	err := c.dbPool.QueryRow(ctx, `
		SELECT
			COALESCE(algorithm_version, 2)::int,
			COALESCE(retry_per_credential, 1)::int,
			COALESCE(tier_fallback_max, 3)::int,
			COALESCE(circuit_open_seconds, 300)::int,
			COALESCE(circuit_failure_threshold, 5)::int,
			COALESCE(circuit_max_open_seconds, 1800)::int,
			COALESCE(sticky_ttl_seconds, 1800)::int,
			COALESCE(transient_fail_threshold, 2)::int
		FROM routing_policy
		WHERE tenant_id = 'default'
		ORDER BY id
		LIMIT 1
	`).Scan(
		&pol.AlgorithmVersion,
		&pol.RetryPerCredential,
		&pol.TierFallbackMax,
		&pol.CircuitOpenSeconds,
		&pol.CircuitFailureThreshold,
		&pol.CircuitMaxOpenSeconds,
		&pol.StickyTTLSeconds,
		&pol.TransientFailThreshold,
	)
	if err != nil {
		return nil, err
	}
	return normalizePolicy(&pol), nil
}

func normalizePolicy(pol *Policy) *Policy {
	if pol == nil {
		return DefaultPolicy()
	}
	if pol.AlgorithmVersion == 0 {
		pol.AlgorithmVersion = 2
	}
	if pol.RetryPerCredential == 0 {
		pol.RetryPerCredential = 1
	}
	if pol.TierFallbackMax == 0 {
		pol.TierFallbackMax = 3
	}
	if pol.CircuitOpenSeconds == 0 {
		pol.CircuitOpenSeconds = 300
	}
	if pol.CircuitFailureThreshold == 0 {
		pol.CircuitFailureThreshold = 5
	}
	if pol.CircuitMaxOpenSeconds == 0 {
		pol.CircuitMaxOpenSeconds = 1800
	}
	if pol.StickyTTLSeconds == 0 {
		pol.StickyTTLSeconds = 1800
	}
	if pol.TransientFailThreshold == 0 {
		pol.TransientFailThreshold = 2
	}
	return pol
}

func uniqueRawModels(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		key := strings.ToLower(trimmed)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	return out
}

const maxRevealGenerationAttempts = 2

// negativeCacheEntry carries enough information for the cached-error
// metric path to attribute the failure to the original cause (e.g.
// unknown_format) while still letting the cache-amplification series
// count hits independently. msg is the original error string for log
// fidelity; reason is the closed-vocabulary metric label computed at
// write time so cached lookups do not need to re-classify.
type negativeCacheEntry struct {
	value   string
	reason  string
	expires time.Time
}

func (c *Client) RevealAPIKey(ctx context.Context, providerID, credentialID int) (string, error) {
	for attempt := 0; attempt < maxRevealGenerationAttempts; attempt++ {
		c.mu.RLock()
		generation := c.keyGeneration[credentialID]
		if entry, ok := c.keyCache[credentialID]; ok && time.Now().Before(entry.expires) {
			c.mu.RUnlock()
			return entry.value, nil
		}
		if neg, ok := c.keyCacheNeg[credentialID]; ok && time.Now().Before(neg.expires) {
			c.mu.RUnlock()
			// 2026-08-17 P0 fix: avoid re-trying a known-broken decryption for
			// decryptFailureCacheTTL. Previously every request within the 5-minute
			// positive window hit PG + DecryptAny + a "reveal failed" warning;
			// on 154 production this produced 60+ identical log lines per minute
			// for credentials whose secret was actually rotated / corrupted.
			slog.Debug("reveal: decrypt failure cached, skipping retry",
				"credential_id", credentialID,
				"provider_id", providerID,
				"cached_err", neg.value,
				"expires_in", time.Until(neg.expires).String(),
			)
			// Two counter increments: cached (amplification visibility) and
			// the original cause reason (root-cause frequency), both with
			// the same provider_id. The reason was computed at cache
			// write time so the error chain does not need to survive into
			// the cached string form.
			recordCredentialRevealCachedHit(providerID, neg.reason)
			return "", fmt.Errorf("%w (credential_id=%d): %s", secret.ErrRevealCached, credentialID, neg.value)
		}
		c.mu.RUnlock()

		v, err, _ := c.sf.Do(fmt.Sprintf("key:%d:g%d", credentialID, generation), func() (any, error) {
			key, fetchErr := c.fetchReveal(ctx, providerID, credentialID)
			if fetchErr != nil {
				c.cacheRevealFailureIfCurrent(credentialID, generation, fetchErr)
				return "", fetchErr
			}
			c.cacheRevealedKeyIfCurrent(credentialID, generation, key)
			return key, nil
		})

		c.mu.RLock()
		currentGeneration := c.keyGeneration[credentialID]
		c.mu.RUnlock()
		if currentGeneration != generation {
			continue
		}
		if err != nil {
			// DB-outage availability gear (2026-09-04): an infrastructure
			// error must not strip routing of credentials whose plaintext
			// this process revealed recently. Serve the expired positive
			// entry within revealOutageGrace. Generation-bumped (rotated)
			// credentials are exempt — their entry was deleted and must
			// NOT resurface.
			if isRetryableDBError(err) {
				if key, ok := c.getStaleRevealedKey(credentialID); ok {
					slog.Warn("reveal: db unavailable, serving stale key cache",
						"credential_id", credentialID,
						"provider_id", providerID,
						"db_error", err.Error(),
					)
					return key, nil
				}
			}
			return "", err
		}
		return v.(string), nil
	}
	return "", fmt.Errorf("%w (credential_id=%d)", secret.ErrRevealRotation, credentialID)
}

// revealOutageGrace bounds how long an expired positive keyCache entry may
// serve while reveal fetches fail with retryable DB errors. Without it every
// relay request through a cached credential fails 5 minutes into a DB
// outage (the positive TTL), which defeats the candidate-cache outage
// window above. One hour aligns with candidateOutageGrace.
const revealOutageGrace = time.Hour

// getStaleRevealedKey returns the expired-but-present positive entry for a
// credential when its age past expiry is within revealOutageGrace. Only the
// generation-checked positive cache is consulted; negative entries never
// yield a key.
func (c *Client) getStaleRevealedKey(credentialID int) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	entry, ok := c.keyCache[credentialID]
	if !ok || entry.value == "" {
		return "", false
	}
	if time.Since(entry.expires) > revealOutageGrace {
		return "", false
	}
	return entry.value, true
}

func (c *Client) cacheRevealFailureIfCurrent(credentialID int, generation uint64, fetchErr error) {
	if isRetryableDBError(fetchErr) {
		// DB-outage guard (2026-09-04): an unreachable database is not a
		// broken credential. Negative-caching it would flip every reveal to
		// a cached failure for decryptFailureCacheTTL even after the DB
		// recovers, and blocks the stale-serve path above from being tried
		// on the next request.
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.keyGeneration[credentialID] == generation {
		c.recordNegativeCacheLocked(credentialID, fetchErr.Error(), classifyRevealFailure(fetchErr))
	}
}

func (c *Client) cacheRevealedKeyIfCurrent(credentialID int, generation uint64, key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.keyGeneration[credentialID] != generation {
		return
	}
	c.keyCache[credentialID] = cacheEntry[string]{
		value:   key,
		expires: time.Now().Add(5 * time.Minute),
	}
	// Successful reveal invalidates any prior negative entry so the next call
	// doesn't carry forward a stale "broken" signal.
	delete(c.keyCacheNeg, credentialID)
}

// recordNegativeCacheLocked inserts a decrypt-failure entry into
// keyCacheNeg, evicting the oldest entries if the cap is exceeded. Must be
// called with c.mu held for writing. reason is the closed-vocabulary
// metric label for this failure; cached lookups will use it directly
// instead of re-classifying the error string.
func (c *Client) recordNegativeCacheLocked(credentialID int, errMsg, reason string) {
	if c.keyCacheNeg == nil {
		c.keyCacheNeg = make(map[int]negativeCacheEntry)
	}
	if len(c.keyCacheNeg) >= decryptFailureCacheMax {
		// Evict the entry with the earliest expiry; the map is small so a
		// linear scan is cheap and avoids dragging in a heap for a corner
		// case that only fires when there are 1024+ simultaneously broken
		// credentials — by definition a deeper problem than this cache.
		var oldestID int
		var oldestExp time.Time
		first := true
		for id, e := range c.keyCacheNeg {
			if first || e.expires.Before(oldestExp) {
				oldestID = id
				oldestExp = e.expires
				first = false
			}
		}
		delete(c.keyCacheNeg, oldestID)
	}
	c.keyCacheNeg[credentialID] = negativeCacheEntry{
		value:   errMsg,
		reason:  reason,
		expires: time.Now().Add(decryptFailureCacheTTL),
	}
}

func (c *Client) fetchReveal(ctx context.Context, providerID, credentialID int) (string, error) {
	if c.dbPool != nil && (c.keyring != nil || len(c.fernetKey) == 32) {
		return c.fetchRevealDB(ctx, providerID, credentialID)
	}
	return "", fmt.Errorf("%w (no DB, keyring, or fernet key)", secret.ErrRevealNotConfigured)
}

func (c *Client) fetchRevealDB(ctx context.Context, providerID, credentialID int) (string, error) {
	var ciphertext []byte
	err := c.dbPool.QueryRow(ctx, `
		SELECT secret_ciphertext
		FROM credentials
		WHERE id = $1 AND provider_id = $2 AND status <> 'disabled'
	`, credentialID, providerID).Scan(&ciphertext)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "", fmt.Errorf("credential %d: %w", credentialID, secret.ErrRevealNotFound)
		}
		return "", err
	}
	if len(ciphertext) == 0 {
		return "", nil
	}
	// 2026-10-26 多模态标准接口轮：启动期 catalog 播种曾把本地供应商占位
	// key **明文**写进 secret_ciphertext（历史 ensureLocalCredentialsFor-
	// SeededProviders 无加密设施）——不解密直通，否则这些凭据的路由候选
	// 全被丢掉（enrichWithAPIKeys 拿不到 key ⇒ audioCandidateSelection 过
	// 滤 ⇒ no_provider）。精确等于占位常量才直通：密文列出现该值 ⇔ 播种
	// 路径写过它。播种路径现已改走真加密（见 provider/catalog/
	// local_placeholder.go），本分支兜存量。
	if string(ciphertext) == catalog.LocalNoKeyPlaceholder {
		return catalog.LocalNoKeyPlaceholder, nil
	}
	pt, _, err := secret.DecryptAny(string(ciphertext), c.keyring, c.fernetKey)
	if err != nil {
		// Wrap the upstream error with a canonical sentinel so callers
		// (metrics, tests) can classify via errors.Is. The original error
		// also goes into the unwrap chain via %w so errors.Unwrap recovers
		// the underlying decrypt error for diagnostics.
		if errors.Is(err, secret.ErrUnknownFormat) {
			return "", fmt.Errorf("%w: %w", secret.ErrRevealUnknownFormat, err)
		}
		return "", fmt.Errorf("%w: %w", secret.ErrRevealDecrypt, err)
	}
	return string(pt), nil
}

// fetchExtraKeys returns the decrypted extra keys for a credential from the
// credential_keys table (kid_index >= 1, status='active'), ordered by kid_index.
// The primary key (index 0) is NOT included — it lives in credentials and is
// fetched by fetchRevealDB. Returns nil when the table has no rows or when the
// table doesn't exist (graceful degradation for pre-076-migration deployments).
func (c *Client) fetchExtraKeys(ctx context.Context, credentialID int) []string {
	if c.dbPool == nil {
		return nil
	}
	rows, err := c.dbPool.Query(ctx, `
		SELECT secret_ciphertext
		FROM credential_keys
		WHERE credential_id = $1 AND status = 'active'
		ORDER BY kid_index
	`, credentialID)
	if err != nil {
		// table missing (pre-076) or query error — degrade to single-key mode.
		return nil
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var ciphertext []byte
		if err := rows.Scan(&ciphertext); err != nil {
			if dbrows.SkipOrFail("provider.Client.fetchExtraKeys", err) {
				continue
			}
		}
		if len(ciphertext) == 0 {
			continue
		}
		pt, _, err := secret.DecryptAny(string(ciphertext), c.keyring, c.fernetKey)
		if err != nil {
			slog.Warn("fetchExtraKeys: decrypt failed, skipping key",
				"credential_id", credentialID, "error", err)
			continue
		}
		keys = append(keys, string(pt))
	}
	// R66: 多 key 轮转读被静默截断 = 只用前几把 key 试认证，轮转中途
	// 的 key 完全没被尝试，表现为「明明配了备用 key 却持续 401」。
	// 本函数是既定降级通道（query 失败即退化单 key 模式，见上方注释），
	// 故只留痕、不上抛。
	if err := rows.Err(); err != nil {
		slog.Warn("provider.Client.fetchExtraKeys: row iteration aborted; key set truncated",
			"credential_id", credentialID, "error", err, "keys", len(keys))
	}
	return keys
}

func (c *Client) enrichWithAPIKeys(ctx context.Context, rr *resolveResponse) []Candidate {
	if rr == nil {
		return nil
	}

	planSet := make(map[int]bool, len(rr.PlanOrder))
	for _, p := range rr.PlanOrder {
		planSet[p.CredentialID] = true
	}

	var cands []Candidate
	var skippedCount int
	for _, raw := range rr.Candidates {
		var cand Candidate
		if err := json.Unmarshal(raw, &cand); err != nil {
			continue
		}
		if !planSet[cand.CredentialID] {
			continue
		}
		pid, verified := rr.localProviders[cand.CredentialID]
		cand.DirectLocal = verified && pid == cand.ProviderID

		apiKey, err := c.RevealAPIKey(ctx, cand.ProviderID, cand.CredentialID)
		if err != nil {
			// 2026-07-08 P0 fix: 密钥解密失败时不再硬性过滤候选者。
			// 修复场景：当部分或全部候选者的密钥解密失败时（密钥配置错误、
			// 加密版本不兼容等），如果硬性过滤会导致路由器收到空列表，
			// 触发"无可用路由"错误（即使数据库中有可用凭据）。
			//
			// 降级策略：
			// - 保留候选者但标记为不可路由（Routable=false）
			// - 设置 BlockReason 说明原因
			// - 记录警告日志供运维排查
			// - 路由器的 filterAvailable 会过滤掉这些候选者
			//
			// 这样做的好处：
			// 1. 当只有部分密钥解密失败时，其他候选者仍可用
			// 2. 当全部失败时，路由器会进入降级模式（tryDegradedMode）
			// 3. 保留候选者元数据，便于 GetCandidates 调用方诊断
			slog.Warn("enrichWithAPIKeys: reveal failed, marking candidate unavailable",
				"credential_id", cand.CredentialID,
				"provider_id", cand.ProviderID,
				"error", err,
			)
			// Cached failures are already counted by recordCredentialRevealCachedHit
			// inside RevealAPIKey; counting them again here would over-report
			// cache amplification. Only record fresh failures here.
			if !errors.Is(err, secret.ErrRevealCached) {
				recordCredentialRevealFailure(cand.ProviderID, err)
			}
			skippedCount++
			reason := fmt.Sprintf("key_decrypt_failed: %v (credential_id=%d, provider_id=%d)", err, cand.CredentialID, cand.ProviderID)
			cand.Routable = false
			cand.BlockReason = &reason
			cand.APIKey = "" // 确保没有泄漏部分解密的数据
			cands = append(cands, cand)
			continue
		}
		cand.APIKey = apiKey
		// multi-key: fetch extra keys and register with the rotator so the
		// executor can round-robin across all keys for this credential.
		if c.keyRotator != nil {
			extras := c.fetchExtraKeys(ctx, cand.CredentialID)
			if len(extras) > 0 {
				cand.APIKeys = extras
				cand.KeyRotator = c.keyRotator
				// count = 1 primary + len(extras); rotator indices 0..N.
				c.keyRotator.EnsureCred(cand.CredentialID, 1+len(extras))
			}
		}
		cands = append(cands, cand)
	}

	// 2026-07-08: 当有候选者因密钥解密失败被降级时，记录汇总日志
	if skippedCount > 0 {
		slog.Warn("enrichWithAPIKeys: some candidates marked unavailable due to key decrypt failure",
			"total_candidates", len(rr.Candidates),
			"failed_count", skippedCount,
			"available_count", len(cands)-skippedCount,
		)
	}

	planOrder := rr.PlanOrder
	orderMap := make(map[int]int, len(planOrder))
	for i, p := range planOrder {
		orderMap[p.CredentialID] = i
	}

	byID := make(map[int]*Candidate, len(cands))
	for i := range cands {
		byID[cands[i].CredentialID] = &cands[i]
	}

	ordered := make([]Candidate, 0, len(planOrder))
	for _, p := range planOrder {
		if cand, ok := byID[p.CredentialID]; ok {
			ordered = append(ordered, *cand)
		}
	}
	return ordered
}

func (c *Client) maybeExitSuspicious(credentialID int, rawModel string) {
	if c.redis == nil || rawModel == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	// audit-24h-20260828-r4 P2: Use SafeHGetAll to prevent WRONGTYPE errors
	// when the availability key collides with a non-hash type. Errors and
	// empty maps both fall through to recordSuspiciousExit("noop") — the
	// original behaviour for missing or invalid state.
	data, err := redissafe.SafeHGetAll(ctx, c.redis, fmt.Sprintf("llmgw:avail:%d:%s", credentialID, rawModel))
	if err != nil || len(data) == 0 || data["state"] != "suspicious" {
		recordSuspiciousExit("noop")
		return
	}

	if c.asyncExitSuspicious == nil {
		recordSuspiciousExit("no_writer")
		return
	}
	recordSuspiciousExit("dispatched")
	c.asyncExitSuspicious(credentialID, rawModel)
}

// brokenPairExcludeSQL returns the NOT EXISTS clause implementing the
// 2026-06-22 defect-(2) guard: drop (credential, model) pairs the ACTIVE
// probe system has proven broken (three consecutive targeted-probe
// failures). R36 (A-3 sweep): the source table follows the probe mode via
// internal/probemode.GuardStateTable — under the new probe stack the legacy
// model_probe_state is frozen, so reading it here kept frozen
// broken_confirmed rows excluded forever while new-system verdicts never
// reached this filter.
func brokenPairExcludeSQL(alias, credCol, modelCol string) string {
	// Composed with strings.Builder (no raw-string backticks) so the
	// sql_comment_syntax_test backtick-parity scanner cannot mistake the
	// surrounding Go comments for SQL text.
	var b strings.Builder
	b.WriteString("NOT EXISTS (\n")
	b.WriteString("\t\tSELECT 1 FROM " + probemode.GuardStateTable() + " " + alias + "\n")
	b.WriteString("\t\tWHERE " + alias + ".credential_id = " + credCol + "\n")
	b.WriteString("\t\t  AND " + alias + ".raw_model_name = " + modelCol + "\n")
	b.WriteString("\t\t  AND " + alias + ".state = 'broken_confirmed'\n")
	b.WriteString("\t)")
	return b.String()
}

func (c *Client) defaultAsyncExitSuspicious(credentialID int, rawModel string) {
	if c.dbPool == nil || c.redis == nil {
		return
	}
	go func() {
		if probemode.Enabled() {
			// R36 (A-3 sweep): under the new probe mode model_probe_state is a
			// frozen table — this legacy fast-path write has no consumer (the
			// new system's node_probe_state has no 'suspicious' state and
			// re-probes on its own scheduler). Keep the dispatch metric, skip
			// the dead write.
			return
		}
		bgCtx, bgCancel := context.WithTimeout(context.Background(), time.Second)
		defer bgCancel()
		dbStart := time.Now()
		_, err := c.dbPool.Exec(bgCtx, `
			UPDATE model_probe_state
			SET state = 'recovering',
			    next_retry_at = NOW() + INTERVAL '30 seconds',
			    consecutive_successes = 0,
			    consecutive_failures = 0,
			    last_state_change_at = NOW()
			WHERE credential_id = $1
			  AND raw_model_name = $2
			  AND state = 'suspicious'
		`, credentialID, rawModel)
		recordSuspiciousExitDBDuration(time.Since(dbStart).Seconds())
		if err != nil {
			slog.Warn("provider: maybeExitSuspicious db update failed",
				"credential_id", credentialID,
				"raw_model", rawModel,
				"error", err)
			recordSuspiciousExit("db_error")
			return
		}
		nextRetryAt := time.Now().Add(30 * time.Second).UTC().Format(time.RFC3339Nano)
		if cacheErr := c.redis.HSet(bgCtx, fmt.Sprintf("llmgw:avail:%d:%s", credentialID, rawModel), map[string]any{
			"state":         "recovering",
			"updated_at":    time.Now().UTC().Format(time.RFC3339Nano),
			"next_retry_at": nextRetryAt,
			"source":        "call_exit",
		}).Err(); cacheErr != nil {
			slog.Warn("provider: maybeExitSuspicious cache update failed",
				"credential_id", credentialID,
				"raw_model", rawModel,
				"error", cacheErr)
			recordSuspiciousExit("cache_error")
			return
		}
		// 2026-07-03: Bug #3 fix - invalidate candidate cache after suspicious->recovering
		// Without this, router sees stale candidates for 30s
		InvalidateAllCandidateCache()
		recordSuspiciousExit("dispatched")
	}()
}
