package dispatch

import (
	"runtime"

	"github.com/kaixuan/llm-gateway-go/hotconfig"
)

// Config holds the hot-reloadable dispatch tuning knobs. All keys MUST carry
// the `llmgw_` prefix or hotconfig's WHERE key LIKE 'llmgw_%' filter skips
// them (see hotconfig/hotconfig.go:87). Mirror of the LoadNodeFailoverConfig
// pattern (executors/node_failover.go:110).
//
// ── Capacity layering (会话优化 v4 R1.3/R1.8, three DISTINCT semantics) ──
// Do not collapse these into one knob:
//
//  1. Observation projection (domains/requestjourney): 100 total / 30 per
//     model / 100 per node — DISPLAY capacity only (llmgw_request_history_*).
//     Being squeezed out of a projection never affects execution.
//  2. Scheduling queues (this package): MaxQueueDepth = 300 per Tier-1 model
//     lane and Tier-2 credential lane — EXECUTION admission bound
//     (llmgw_dispatch_max_queue_depth). Full ⇒ immediate overflow (R1.3);
//     the same bound doubles as the registry's unfinished admission limit so
//     pending+in-flight work can never exceed one queue's worth (R1.8).
//  3. Request registry (registry.go): RegistryCapacity = 1000 total entries
//     — bookkeeping bound, NOT a rejection threshold
//     (llmgw_dispatch_registry_capacity). Pressure evicts the oldest
//     completed entry; CompletedWatermark = 50 (soft, FIFO by completed_at).
type Config struct {
	// TotalQueueCapacity is the Tier-0 total FIFO admission bound — a
	// bounded waiting room from Submit until the request moves into its
	// model lane. The slot is released on that hand-off (or client cancel),
	// NOT held for the request's full lifecycle: model/credential queues and
	// in-flight forwards are governed by MaxQueueDepth and the governors.
	// Registry bookkeeping does not participate in this bound. Default 1000.
	TotalQueueCapacity int

	// MaxQueueDepth is the per-credential Tier-2 (and per-model Tier-1)
	// queue capacity (the "waiting room"). 0 = unlimited (discouraged).
	// Default 300 since v4 (was 1024): full ⇒ reject immediately with an
	// overflow error instead of buffering unbounded work (R1.3).
	MaxQueueDepth int
	// MaxModelLanes bounds the per-model lane map (R28-Q-2): a key holder
	// sending high-cardinality fake model names previously grew the map and
	// its drainer goroutines without limit. Lanes idle for
	// ModelLaneIdleSeconds are reclaimed; the cap is the hard backstop and
	// failing admission on it is loud, not silent.
	MaxModelLanes int
	// ModelLaneIdleSeconds reclaims an empty lane's drainer after this much
	// idle time (R28-Q-2). 0 disables idle reclaim.
	ModelLaneIdleSeconds int
	// MaxQueueWaitMS is the longest a request may wait across the pipeline
	// before the forwarder gives up pacing and routes to failover.
	// Default 0 since v4 (was 5000): admission is zero-wait — a saturated
	// governor fails over immediately instead of parking the request
	// (R1.3). Values <= 0 mean NO wait (the old 30s hard floor was
	// removed; see Pipeline.queueWaitBudget).
	MaxQueueWaitMS int
	// StatsBuffer is the Tier-3 event-bus channel capacity. Events are
	// dropped (and counted) when full so stats never block the hot path.
	StatsBuffer int
	// DispatcherWorkers is the ① Model Dispatcher worker-pool size (执行器
	// 数量, v6 G-Ⅰ). Zero-value/absent config falls back to
	// AdaptiveWorkerCount() — CPU cores minus one — because dispatchers do
	// CPU-side scheduling work (model resolve, route, requeue tagging).
	// Upstream HTTP forwarding is deliberately NOT sized by CPU: per-attempt
	// goroutines are bounded by the per-credential Governors
	// (concurrency/RPM/TPM), which is what aligns output to the vendor's
	// declared limits.
	DispatcherWorkers int
	// FailoverWorkers is the ③ Failover Mover worker-pool size (same
	// adaptive default as DispatcherWorkers).
	FailoverWorkers int
	// RetryPerCredential is the same-credential retry budget before a
	// credential is marked tried and the mover switches credentials. Default
	// MaxNodeFailures-1 = 1 (one initial attempt + one retry = two requests
	// per node, each retry at least retryBaseDelay=5s later). 0 = no same-cred
	// retry (switch immediately on pre-firstbyte failure).
	RetryPerCredential int
	// RegistryCapacity bounds the request lifecycle registry's total
	// entries. NOT a rejection threshold: pressure evicts the oldest
	// completed entry (R1.1). Hotconfig: llmgw_dispatch_registry_capacity.
	RegistryCapacity int
	// CompletedWatermark is the registry's completed-entry soft watermark:
	// completed entries beyond it are evicted FIFO by completed_at.
	// Pending/in-flight entries are never evicted (R1.8). Hotconfig:
	// llmgw_dispatch_completed_watermark. 0 keeps the default.
	CompletedWatermark int
	// DimensionTTLSeconds is the per-entry TTL of the per-dimension
	// membership index (v6 G-Ⅳ, 分维队列). 0 keeps the default (900).
	// Hotconfig: llmgw_dispatch_dimension_ttl_seconds.
	DimensionTTLSeconds int
	// DimensionCapacity is the per-dimension ring capacity (v6 G-Ⅳ).
	// 0 keeps the default (128); negative disables the index.
	// Hotconfig: llmgw_dispatch_dimension_capacity.
	DimensionCapacity int
	// RetryBudgetPercent is the P0-C in-flight retry budget slope (Envoy
	// form): parked same-credential retries may exceed active×percent/100 by
	// at most RetryBudgetFloor before the budget bites. 0/negative disables
	// the budget entirely (legacy unlimited parking). Default 25 (=25%),
	// floor 10 — audit 2026-10-28 §4 P0-C. Hotconfig:
	// llmgw_dispatch_retry_budget_percent / llmgw_dispatch_retry_budget_floor.
	RetryBudgetPercent int
	// RetryBudgetFloor is the +10 constant of the retry budget; it keeps tiny
	// deployments (single-digit active) from tripping the budget on noise.
	RetryBudgetFloor int
	// RetryBudgetEnforce switches the retry budget from shadow (count only)
	// to enforce (refuse scheduler admission → the mover falls through to the
	// sibling switch ladder). Default false: observe the exceed rate first
	// (audit 2026-10-28 §4 P0-C: "先 shadow 观测预算触达率再 enforce").
	// Hotconfig: llmgw_dispatch_retry_budget_enforce.
	RetryBudgetEnforce bool
	// RetryJitterEnabled flips the dispatch-layer ±20% retry-backoff jitter.
	// Default true (anti retry-storm is the P0-C goal); false restores the
	// exact pre-P0-C deterministic ladder. Hotconfig:
	// llmgw_dispatch_retry_jitter_enabled.
	RetryJitterEnabled bool
	// FailoverDeadlineMS is the wall-clock budget of one whole failover round
	// (from request arrival, across same-node retries, credential switches,
	// capacity waits and model changes). When the budget is exhausted the
	// request terminates with the REAL upstream error kind preserved.
	// Default 180000 (180s). 0 disables the budget (legacy unbounded ladder).
	// Hotconfig: llmgw_dispatch_failover_deadline_ms.
	FailoverDeadlineMS int

	// ── 限速准入闸（2026-12-22 · 限速准入闸轮）──
	//
	// RateLimitThrottleEnabled turns the whole admission gate on. Default
	// true: the gate only *adds* a shared throttle window + an adaptive cap
	// that can only lower an already-configured cap, so it cannot raise the
	// upstream concurrency. Hotconfig:
	// llmgw_dispatch_rate_limit_throttle_enabled.
	RateLimitThrottleEnabled bool
	// RateLimitThrottleShrinkPercent is the adaptive-budget shrink factor in
	// percent (70 = cut 30% per rate-limit evidence). Clamped to [1,100].
	// Hotconfig: llmgw_dispatch_rate_limit_throttle_shrink_percent.
	RateLimitThrottleShrinkPercent int
	// RateLimitThrottleHoldBaseMS is the minimum throttle window in ms
	// (default 1000). Clamped to [100, 600000].
	// Hotconfig: llmgw_dispatch_rate_limit_throttle_hold_base_ms.
	RateLimitThrottleHoldBaseMS int
	// RateLimitThrottleHoldMaxMS caps the throttle window in ms
	// (default 60000). Clamped to [HoldBase, 600000].
	// Hotconfig: llmgw_dispatch_rate_limit_throttle_hold_max_ms.
	RateLimitThrottleHoldMaxMS int
	// RateLimitThrottleRecoverStep is how much adaptive budget one upstream
	// success restores (default 1). Clamped to >= 1.
	// Hotconfig: llmgw_dispatch_rate_limit_throttle_recover_step.
	RateLimitThrottleRecoverStep int
	// ── 限流排队轮（2026-12-23 · 限流排队与 thinking 回送轮）──
	//
	// RateLimitQueueEnabled turns the rate-limit queue round on. Default
	// true: when a failover round ends with a rate_limit failure and there
	// is still budget left, the request is parked and re-routed instead of
	// failing immediately. false restores the legacy immediate-terminal
	// behavior (rollback switch). Hotconfig:
	// llmgw_dispatch_rate_limit_queue_enabled.
	RateLimitQueueEnabled bool
	// RateLimitQueuePollMS is the minimum wait between two rate-limit queue
	// rounds (and the fallback poll interval when no throttle window is
	// readable). Default 5000, clamped to [100, 60000]. Hotconfig:
	// llmgw_dispatch_rate_limit_queue_poll_ms.
	RateLimitQueuePollMS int
	// RateLimitQueueMaxRounds bounds how many rate-limit queue rounds one
	// request may park for. Default 24, clamped to [1, 1000]. Hotconfig:
	// llmgw_dispatch_rate_limit_queue_max_rounds.
	RateLimitQueueMaxRounds int
	// RateLimitIdentityCapEnabled turns the **identity-dimension** cap on.
	//
	// ★ 默认 false（★ owner 取舍 ★）：★ 指纹槽位是**身份池**（★ 审计 F-1：
	//   credentialfpslot/slot.go 的注释原文「fp_slot_limit = max distinct
	//   USER IDENTITIES」★）⇒ ★ 把它当并发闸用会**改变既有并发语义** ★
	//   （★ 一个身份可以占多个并发槽 ★）⇒ ★ 必须由 owner 显式拍板 ★。
	// Hotconfig: llmgw_dispatch_rate_limit_identity_cap_enabled.
	RateLimitIdentityCapEnabled bool
}

// DefaultFailoverDeadlineMS is the default wall-clock budget of one failover
// round: 180 seconds (2026-12-29 owner ruling; raised from 120s to cover the
// 3-minute binding rate-limit cooldown; pre-gate worst case ~190s).
const DefaultFailoverDeadlineMS = 180000

// adaptiveWorkerBounds clamp AdaptiveWorkerCount.
const (
	adaptiveWorkerMin = 2
	adaptiveWorkerMax = 32
)

// AdaptiveWorkerCount returns the default executor-pool size: CPU cores minus
// one, clamped to [2, 32] (v6 G-Ⅰ). The "-1" reserves one core for the
// runtime (GC, netpoll) and the request-handling goroutines feeding the
// queues. Hotconfig keys can still pin an exact count.
func AdaptiveWorkerCount() int {
	n := runtime.NumCPU() - 1
	if n < adaptiveWorkerMin {
		n = adaptiveWorkerMin
	}
	if n > adaptiveWorkerMax {
		n = adaptiveWorkerMax
	}
	return n
}

// DefaultConfig returns conservative defaults used when hotconfig is absent.
func DefaultConfig() Config {
	workers := AdaptiveWorkerCount()
	return Config{
		TotalQueueCapacity:             1000,
		MaxQueueDepth:                  300,
		MaxModelLanes:                  4096,
		ModelLaneIdleSeconds:           600,
		MaxQueueWaitMS:                 0,
		StatsBuffer:                    256,
		DispatcherWorkers:              workers,
		FailoverWorkers:                workers,
		RetryPerCredential:             MaxNodeFailures - 1,
		RegistryCapacity:               DefaultRegistryCapacity,
		CompletedWatermark:             DefaultCompletedWatermark,
		DimensionTTLSeconds:            DefaultDimensionTTLSeconds,
		DimensionCapacity:              DefaultDimensionCapacity,
		RetryBudgetPercent:             25,
		RetryBudgetFloor:               10,
		RetryBudgetEnforce:             false,
		RetryJitterEnabled:             true,
		FailoverDeadlineMS:             DefaultFailoverDeadlineMS,
		RateLimitThrottleEnabled:       true,
		RateLimitThrottleShrinkPercent: DefaultThrottleShrinkPercent,
		RateLimitThrottleHoldBaseMS:    DefaultThrottleHoldBaseMS,
		RateLimitThrottleHoldMaxMS:     DefaultThrottleHoldMaxMS,
		RateLimitThrottleRecoverStep:   DefaultThrottleRecoverStep,
		RateLimitQueueEnabled:          true,
		RateLimitQueuePollMS:           DefaultRateLimitQueuePollMS,
		RateLimitQueueMaxRounds:        DefaultRateLimitQueueMaxRounds,
		RateLimitIdentityCapEnabled:    false,
	}
}

// LoadConfig reads dispatch tuning from hotconfig (live-reloadable). hotCfg
// may be nil (returns DefaultConfig). Worker counts default to the adaptive
// CPU-based value when the key is unset.
func LoadConfig(hotCfg *hotconfig.Config) Config {
	if hotCfg == nil {
		return DefaultConfig()
	}
	workers := AdaptiveWorkerCount()
	return Config{
		TotalQueueCapacity:   clampInt(hotCfg.GetInt("llmgw_dispatch_total_queue_capacity", 1000), 1, 100000),
		MaxQueueDepth:        clampInt(hotCfg.GetInt("llmgw_dispatch_max_queue_depth", 300), 0, 100000),
		MaxModelLanes:        clampInt(hotCfg.GetInt("llmgw_dispatch_max_model_lanes", 4096), 16, 100000),
		ModelLaneIdleSeconds: clampInt(hotCfg.GetInt("llmgw_dispatch_model_lane_idle_seconds", 600), 0, 86400),
		MaxQueueWaitMS:       clampInt(hotCfg.GetInt("llmgw_dispatch_max_queue_wait_ms", 0), 0, 60000),
		StatsBuffer:          clampInt(hotCfg.GetInt("llmgw_dispatch_stats_buffer", 256), 0, 4096),
		DispatcherWorkers:    clampInt(hotCfg.GetInt("llmgw_dispatch_dispatcher_workers", workers), 1, 256),
		FailoverWorkers:      clampInt(hotCfg.GetInt("llmgw_dispatch_failover_workers", workers), 1, 256),
		RetryPerCredential:   clampInt(hotCfg.GetInt("llmgw_dispatch_retry_per_credential", MaxNodeFailures-1), 0, MaxNodeFailures-1),
		RegistryCapacity:     clampInt(hotCfg.GetInt(HotKeyRegistryCapacity, DefaultRegistryCapacity), 1, 100000),
		CompletedWatermark:   clampInt(hotCfg.GetInt(HotKeyCompletedWatermark, DefaultCompletedWatermark), 0, 100000),
		DimensionTTLSeconds:  clampInt(hotCfg.GetInt("llmgw_dispatch_dimension_ttl_seconds", DefaultDimensionTTLSeconds), 1, 86400),
		DimensionCapacity:    clampInt(hotCfg.GetInt("llmgw_dispatch_dimension_capacity", DefaultDimensionCapacity), -1, 100000),
		RetryBudgetPercent:   clampInt(hotCfg.GetInt("llmgw_dispatch_retry_budget_percent", 25), 0, 100),
		RetryBudgetFloor:     clampInt(hotCfg.GetInt("llmgw_dispatch_retry_budget_floor", 10), 0, 100000),
		RetryBudgetEnforce:   hotCfg.GetBool("llmgw_dispatch_retry_budget_enforce", false),
		RetryJitterEnabled:   hotCfg.GetBool("llmgw_dispatch_retry_jitter_enabled", true),
		// 0 = disabled; upper bound 1h keeps a typo from disabling the gate by accident.
		FailoverDeadlineMS:             clampInt(hotCfg.GetInt("llmgw_dispatch_failover_deadline_ms", DefaultFailoverDeadlineMS), 0, 3600000),
		RateLimitThrottleEnabled:       hotCfg.GetBool("llmgw_dispatch_rate_limit_throttle_enabled", true),
		RateLimitThrottleShrinkPercent: clampInt(hotCfg.GetInt("llmgw_dispatch_rate_limit_throttle_shrink_percent", DefaultThrottleShrinkPercent), 1, 100),
		RateLimitThrottleHoldBaseMS:    clampInt(hotCfg.GetInt("llmgw_dispatch_rate_limit_throttle_hold_base_ms", DefaultThrottleHoldBaseMS), 100, 600000),
		RateLimitThrottleHoldMaxMS:     clampInt(hotCfg.GetInt("llmgw_dispatch_rate_limit_throttle_hold_max_ms", DefaultThrottleHoldMaxMS), 100, 600000),
		RateLimitThrottleRecoverStep:   clampInt(hotCfg.GetInt("llmgw_dispatch_rate_limit_throttle_recover_step", DefaultThrottleRecoverStep), 1, 1000),
		RateLimitQueueEnabled:          hotCfg.GetBool("llmgw_dispatch_rate_limit_queue_enabled", true),
		RateLimitQueuePollMS:           clampInt(hotCfg.GetInt("llmgw_dispatch_rate_limit_queue_poll_ms", DefaultRateLimitQueuePollMS), 100, 60000),
		RateLimitQueueMaxRounds:        clampInt(hotCfg.GetInt("llmgw_dispatch_rate_limit_queue_max_rounds", DefaultRateLimitQueueMaxRounds), 1, 1000),
		RateLimitIdentityCapEnabled:    hotCfg.GetBool("llmgw_dispatch_rate_limit_identity_cap_enabled", false),
	}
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
