package dispatch

import (
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/hotconfig"
)

// rate_limit_queue_test.go —— 限流排队轮 L1 单测（设计 D-1/D-4/D-5，方案 §③）。

func rlqBaseConfig() Config {
	cfg := DefaultConfig()
	cfg.RateLimitQueueEnabled = true
	cfg.RateLimitQueuePollMS = 5000
	cfg.RateLimitQueueMaxRounds = 24
	cfg.RateLimitThrottleHoldMaxMS = 60000
	return cfg
}

func rlqOutcome(kind string) ForwardOutcome {
	return ForwardOutcome{
		ErrorKind:  kind,
		HTTPStatus: 429,
	}
}

// T-1.1: delay = max(poll, remaining throttle window, clamped Retry-After).
func TestPlanRateLimitQueueDelayInputs(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	cfg := rlqBaseConfig()

	// ① poll dominates when no window and no hint.
	qr := NewQueuedRequest("r", "t", "m", nil, nil)
	p := planRateLimitQueue(qr, rlqOutcome("rate_limit"), cfg, now, time.Time{}, time.Time{})
	if !p.Park || p.Delay != 5*time.Second {
		t.Fatalf("plain poll: %+v, want Park delay=5s", p)
	}

	// ② remaining throttle window dominates poll.
	hold := now.Add(12 * time.Second)
	p = planRateLimitQueue(qr, rlqOutcome("rate_limit"), cfg, now, hold, time.Time{})
	if !p.Park || p.Delay != 12*time.Second {
		t.Fatalf("hold window: %+v, want delay=12s", p)
	}

	// ③ Retry-After hint dominates, clamped to HoldMax.
	cfgShort := cfg
	cfgShort.RateLimitThrottleHoldMaxMS = 10000
	out := rlqOutcome("rate_limit")
	out.RetryAfter = 90 * time.Second
	p = planRateLimitQueue(qr, out, cfgShort, now, time.Time{}, time.Time{})
	if !p.Park || p.Delay != 10*time.Second {
		t.Fatalf("clamped retry-after: %+v, want delay=10s (HoldMax)", p)
	}
	// ④ a smaller Retry-After does not shorten the poll interval.
	out.RetryAfter = 1 * time.Second
	p = planRateLimitQueue(qr, out, cfg, now, time.Time{}, time.Time{})
	if !p.Park || p.Delay != 5*time.Second {
		t.Fatalf("small retry-after: %+v, want delay=5s (poll floor)", p)
	}
}

// T-1.2: round cap refuses further parking.
func TestPlanRateLimitQueueRoundCap(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	cfg := rlqBaseConfig()
	cfg.RateLimitQueueMaxRounds = 3
	qr := NewQueuedRequest("r", "t", "m", nil, nil)
	qr.RateLimitQueueCount = 3
	p := planRateLimitQueue(qr, rlqOutcome("rate_limit"), cfg, now, time.Time{}, time.Time{})
	if p.Park || p.Reason != rateLimitQueueReasonRounds {
		t.Fatalf("plan = %+v, want refuse reason=rounds", p)
	}
	qr.RateLimitQueueCount = 2
	p = planRateLimitQueue(qr, rlqOutcome("rate_limit"), cfg, now, time.Time{}, time.Time{})
	if !p.Park || p.NextRound != 3 {
		t.Fatalf("plan = %+v, want Park NextRound=3", p)
	}
}

// T-1.3: a wake time at/after the failover deadline refuses parking.
func TestPlanRateLimitQueueDeadline(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	cfg := rlqBaseConfig()
	qr := NewQueuedRequest("r", "t", "m", nil, nil)

	// Wake exactly at the deadline → refused (must be strictly before).
	p := planRateLimitQueue(qr, rlqOutcome("rate_limit"), cfg, now, time.Time{}, now.Add(5*time.Second))
	if p.Park || p.Reason != rateLimitQueueReasonDeadline {
		t.Fatalf("plan = %+v, want refuse reason=deadline", p)
	}
	// Wake before the deadline → parked.
	p = planRateLimitQueue(qr, rlqOutcome("rate_limit"), cfg, now, time.Time{}, now.Add(6*time.Second))
	if !p.Park {
		t.Fatalf("plan = %+v, want Park", p)
	}
	// Zero deadline = budget disabled → parked.
	p = planRateLimitQueue(qr, rlqOutcome("rate_limit"), cfg, now, time.Time{}, time.Time{})
	if !p.Park {
		t.Fatalf("plan = %+v, want Park with disabled deadline", p)
	}
}

// T-1.4: attempt cap refuses parking.
func TestPlanRateLimitQueueAttemptCap(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	cfg := rlqBaseConfig()
	qr := NewQueuedRequest("r", "t", "m", nil, nil)
	qr.AttemptCount = maxAttempts
	p := planRateLimitQueue(qr, rlqOutcome("rate_limit"), cfg, now, time.Time{}, time.Time{})
	if p.Park || p.Reason != rateLimitQueueReasonAttemptCap {
		t.Fatalf("plan = %+v, want refuse reason=attempt_cap", p)
	}
}

// T-1.5: only KindRateLimit queues; observed/upstream_down never do.
func TestPlanRateLimitQueueNonRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	cfg := rlqBaseConfig()
	qr := NewQueuedRequest("r", "t", "m", nil, nil)
	for _, kind := range []string{"", "upstream_down", "rate_limit_observed", "timeout_conflict"} {
		p := planRateLimitQueue(qr, rlqOutcome(kind), cfg, now, time.Time{}, time.Time{})
		if p.Park || p.Reason != rateLimitQueueReasonNotRateLimit {
			t.Fatalf("kind %q: plan = %+v, want refuse reason=not_rate_limit", kind, p)
		}
	}
}

// T-1.6: hot switch off (or nil request) refuses parking.
func TestPlanRateLimitQueueDisabledAndNil(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	cfg := rlqBaseConfig()
	cfg.RateLimitQueueEnabled = false
	qr := NewQueuedRequest("r", "t", "m", nil, nil)
	p := planRateLimitQueue(qr, rlqOutcome("rate_limit"), cfg, now, time.Time{}, time.Time{})
	if p.Park || p.Reason != rateLimitQueueReasonDisabled {
		t.Fatalf("plan = %+v, want refuse reason=disabled", p)
	}
	p = planRateLimitQueue(nil, rlqOutcome("rate_limit"), cfg, now, time.Time{}, time.Time{})
	if p.Park || p.Reason != rateLimitQueueReasonNilRequest {
		t.Fatalf("plan = %+v, want refuse reason=nil_request", p)
	}
}

// T-1.7: defaults and LoadConfig fallbacks stay coherent.
func TestRateLimitQueueConfigDefaults(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.RateLimitQueueEnabled {
		t.Fatal("RateLimitQueueEnabled default must be true")
	}
	if DefaultRateLimitQueuePollMS != 5000 {
		t.Fatalf("DefaultRateLimitQueuePollMS = %d, want 5000", DefaultRateLimitQueuePollMS)
	}
	if cfg.RateLimitQueuePollMS != DefaultRateLimitQueuePollMS {
		t.Fatalf("RateLimitQueuePollMS = %d, want %d", cfg.RateLimitQueuePollMS, DefaultRateLimitQueuePollMS)
	}
	if DefaultRateLimitQueueMaxRounds != 24 {
		t.Fatalf("DefaultRateLimitQueueMaxRounds = %d, want 24", DefaultRateLimitQueueMaxRounds)
	}
	if cfg.RateLimitQueueMaxRounds != DefaultRateLimitQueueMaxRounds {
		t.Fatalf("RateLimitQueueMaxRounds = %d, want %d", cfg.RateLimitQueueMaxRounds, DefaultRateLimitQueueMaxRounds)
	}
	// hotCfg present but keys unset → same defaults (LoadConfig fallbacks).
	loaded := LoadConfig(&hotconfig.Config{})
	if loaded.RateLimitQueueEnabled != true ||
		loaded.RateLimitQueuePollMS != DefaultRateLimitQueuePollMS ||
		loaded.RateLimitQueueMaxRounds != DefaultRateLimitQueueMaxRounds {
		t.Fatalf("LoadConfig fallback for rate-limit queue = %+v", loaded)
	}
	// Disabled gate via nil hotconfig path keeps DefaultConfig.
	if got := LoadConfig(nil); got.RateLimitQueuePollMS != cfg.RateLimitQueuePollMS {
		t.Fatalf("LoadConfig(nil) = %+v", got)
	}
}

// T-1.8: rate_limit gets dedicated Chinese notice copy; upstream_down is pinned
// by failover_summary_test.go (not touched here).
func TestFailoverSummaryRateLimitCopy(t *testing.T) {
	if got, want := failoverSummary("rate_limit", 429, "switch"), "上游供应商限流（HTTP 429），正在切换到备用节点..."; got != want {
		t.Fatalf("switch summary = %q, want %q", got, want)
	}
	if got, want := failoverSummary("rate_limit", 429, "retry"), "上游供应商限流（HTTP 429），正在排队等待重试..."; got != want {
		t.Fatalf("retry summary = %q, want %q", got, want)
	}
}

// T-2.7 (unit half): resetRateLimitQueueRound clears the per-round tried
// bookkeeping but keeps TriedModels.
func TestResetRateLimitQueueRoundKeepsTriedModels(t *testing.T) {
	qr := NewQueuedRequest("r", "t", "m", nil, nil)
	qr.markTriedCredential(1)
	qr.markTriedCandidate(CredentialRef{CredentialID: 1, ProviderID: 1, RawModel: "raw"})
	qr.recordCredAttempt(1)
	qr.CredRetryCount = 3
	qr.markTriedModel("m")

	resetRateLimitQueueRound(qr)

	if len(qr.TriedCredentials) != 0 || len(qr.TriedCandidates) != 0 || len(qr.CredAttempts) != 0 || qr.CredRetryCount != 0 {
		t.Fatalf("per-round bookkeeping not cleared: creds=%v cands=%v attempts=%v retry=%d",
			qr.TriedCredentials, qr.TriedCandidates, qr.CredAttempts, qr.CredRetryCount)
	}
	if _, ok := qr.TriedModels["m"]; !ok {
		t.Fatal("TriedModels must be preserved across a rate-limit queue round")
	}
}
