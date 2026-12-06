package executors

import (
	"context"
	"log/slog"
	"time"

	"github.com/kaixuan/llm-gateway-go/credentialhealth"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/redis/go-redis/v9"
)

// HealthTracker wraps the credentialhealth package for executor integration.
type HealthTracker struct {
	recorder *credentialhealth.Recorder
	tuner    *credentialhealth.Tuner
	checker  *credentialhealth.Checker
}

// NewHealthTracker creates a health tracker for the executor.
func NewHealthTracker(
	redisClient *redis.Client,
	db credentialhealth.DBQuerier,
	windowTTL time.Duration,
	maxSize int,
) *HealthTracker {
	if redisClient == nil || db == nil {
		return nil // disabled
	}

	recorder := credentialhealth.NewRecorder(redisClient, windowTTL, maxSize)
	tuner := credentialhealth.NewTuner(db, credentialhealth.DefaultTunerConfig())

	// 2026-07-16 P0 fix: Initialize prober to prevent false positive degradation.
	// DBProber checks recent call history (last 30s). If there's a successful
	// call, don't mark degraded even if failure rate > 80% (prevents client
	// disconnect / timeout from degrading healthy credentials).
	prober := credentialhealth.NewDBProber(recorder, 30*time.Second)

	// Wire the candidate-cache invalidator so a continuous-failure flip
	// of (cred, model) is visible to the next request — without this, the
	// 30s availableModelsCache would still serve the just-degraded
	// binding until TTL expiry. (2026-06-22 audit, Fix C1.)
	checkerCfg := credentialhealth.DefaultCheckerConfig()
	checkerCfg.Prober = prober
	// ★ 2026-12-06（L385 轮 · 保留区降级边界轮）：★ 这一路是「连续失败翻判
	// ★ ⇒ **降级**语义 ★ ⇒ ★ 兜底保留区把该凭据**列入排除集** ★ ⇒ ★
	// ★ 末次兜底**不会** serve 一条含刚被降级凭据的旧计划 ★。
	checkerCfg.InvalidateCandidateCache = provider.InvalidateCandidateCacheForCredentialDemoting
	checker := credentialhealth.NewChecker(recorder, db, checkerCfg)

	return &HealthTracker{
		recorder: recorder,
		tuner:    tuner,
		checker:  checker,
	}
}

// Enabled returns true if health tracking is enabled.
func (h *HealthTracker) Enabled() bool {
	return h != nil && h.recorder != nil && h.tuner != nil && h.checker != nil
}

// healthWriteSlots bounds concurrently-running health side-effect goroutines
// (2026-09-09 audit round 3): OnSuccess/OnError previously spawned one
// unbounded goroutine per request — under an upstream incident every failed
// candidate spawned one holding PG/Redis I/O for up to 10s, so a failure
// storm flooded the shared connection pools with thousands of goroutines.
// Drop-on-full loses window entries, never requests. The skew only appears
// while the bound is saturated, i.e. exactly when the chain is already
// failing; the alternative (unbounded spawn) took the pools down every
// incident.
var healthWriteSlots = make(chan struct{}, 32)

// spawnHealthWrite runs fn on the bounded semaphore with drop-on-full and a
// per-goroutine panic guard (a panicking side effect must not kill the
// process, and must not hold its slot).
func spawnHealthWrite(fn func()) {
	select {
	case healthWriteSlots <- struct{}{}:
	default:
		slog.Debug("health_tracker: write bound reached, side effect dropped")
		return
	}
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Warn("health_tracker: side effect panicked", "panic", rec)
			}
			<-healthWriteSlots
		}()
		fn()
	}()
}

// OnSuccess records a successful call and checks for auto-scaleup opportunity.
//
// NOTE on context: callers pass params.R.Context() so the signature is
// uniform with the request lifecycle, but the actual I/O happens in a
// detached goroutine. The request context is canceled the moment the
// handler returns (well before this goroutine runs its Redis pipeline),
// so we must NOT use the caller's ctx inside the goroutine — doing so
// would surface every Append as a "context canceled" error and the
// sliding window would record nothing. We detach with
// context.WithoutCancel (Go 1.21+) plus a bounded timeout so a slow
// Redis can't leak goroutines indefinitely.
func (h *HealthTracker) OnSuccess(ctx context.Context, credentialID int, model string, latencyMs int, requestID string) {
	if !h.Enabled() {
		return
	}

	// Record success in sliding window (async, bounded, non-blocking).
	spawnHealthWrite(func() {
		bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		entry := credentialhealth.CallEntry{
			RequestID: requestID,
			Timestamp: time.Now().UnixMilli(),
			Success:   true,
			LatencyMs: latencyMs,
		}
		if err := h.recorder.Append(bgCtx, credentialID, model, entry); err != nil {
			slog.Warn("health_tracker: failed to record success",
				"credential_id", credentialID,
				"model", model,
				"error", err)
		}
	})

	// Note: Auto-scaleup is handled by background worker, not per-request
}

// OnError records a failed call, triggers concurrency adjustment, and checks for continuous failure.
//
// The three actions (record / tune / check) run in a SINGLE goroutine and
// in that fixed order, rather than three parallel goroutines. Rationale:
//  1. Parallel goroutines let the checker race the tuner — the checker
//     could mark the credential degraded based on the window BEFORE the
//     tuner lowered the limit, producing a double penalty.
//  2. Every failed candidate spawns one of these, and under a sync-retry
//     storm (120s loop × N candidates) three goroutines per failure
//     floods PG. One goroutine keeps the fan-out bounded.
//
// See P0-1 / P2-6 in the 2026-06-22 audit for details.
//
// The context is detached from the caller's request context for the same
// reason as OnSuccess — the request is already over when this runs.
func (h *HealthTracker) OnError(ctx context.Context, credentialID int, model string, errKind errorsx.ErrorKind, requestID string) {
	if !h.Enabled() {
		return
	}

	spawnHealthWrite(func() {
		// Bound the whole record→tune→check chain so a slow PG can't
		// hold a goroutine open indefinitely; 10s is ample for two
		// queries + one write.
		bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()

		// 1. Record failure in sliding window first so the tuner/checker
		//    below observe the freshest data.
		entry := credentialhealth.CallEntry{
			RequestID: requestID,
			Timestamp: time.Now().UnixMilli(),
			Success:   false,
			LatencyMs: 0,
			ErrorKind: string(errKind),
		}
		if err := h.recorder.Append(bgCtx, credentialID, model, entry); err != nil {
			slog.Warn("health_tracker: failed to record failure",
				"credential_id", credentialID,
				"model", model,
				"error", err)
			// Don't return: tuner/checker can still run against the
			// previously-recorded window.
		}

		// 2. Trigger concurrency auto-tune (429/503 → decrease).
		if err := h.tuner.OnError(bgCtx, credentialID, model, errKind); err != nil {
			slog.Warn("health_tracker: tuner failed",
				"credential_id", credentialID,
				"model", model,
				"error_kind", errKind,
				"error", err)
		}

		// 3. Check for continuous failure (80% over 1h → degraded).
		if err := h.checker.CheckAndUpdate(bgCtx, credentialID, model); err != nil {
			slog.Warn("health_tracker: checker failed",
				"credential_id", credentialID,
				"model", model,
				"error", err)
		}
	})
}
