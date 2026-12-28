package dispatch

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Hard limits that bound a single request's lifetime in the pipeline.
const (
	// MaxNodeFailures is the number of upstream calls allowed on one node for
	// one request: the initial attempt plus one retry (2026-12-22 policy —
	// each node is tried twice, 5s apart, before dispatch switches to a
	// sibling; auth/quota-fatal failures still switch immediately).
	MaxNodeFailures = 2
	// maxAttempts is the absolute ceiling on total forward attempts across all
	// credentials/models. Prevents a pathological request from churning the
	// whole candidate set; well above any realistic candidate count × retry.
	maxAttempts = 100
	// maxRetryBudget is a sentinel used to force-skip same-credential retry
	// (e.g. on pacing timeout where retrying a saturated credential is futile).
	maxRetryBudget = 1 << 30

	// DefaultOverflowRetryAfter is the suggested client backoff carried by
	// OverflowError (spec gap G9 / N5): without it clients storm-retry a full
	// gateway and turn a queue spike into a retry avalanche.
	DefaultOverflowRetryAfter = 1 * time.Second

	// Retry scheduling backoff ladder (R2.4 / T3-8), aligned with the
	// five-second minimum retry policy: every retry is scheduled at least
	// retryBaseDelay (5s) after the failure. Upstream Retry-After hints, when
	// supplied via ForwardOutcome.RetryAfter, take priority over the ladder
	// but remain clamped to [retryBaseDelay, retryMaxDelay].
	retryBaseDelay = 5 * time.Second
	retryMaxDelay  = 120 * time.Second

	// maxScheduleAhead bounds how far in the future a scheduled request
	// (DueAt) may park in the due heap (v6 G-Ⅱ, 定时请求). Prevents
	// unbounded parking; the executor maps the rejection to a 4xx family
	// error so clients can fix the timestamp.
	maxScheduleAhead = 24 * time.Hour
)

// Sentinel errors produced by the dispatch pipeline. The executor maps these
// to HTTP responses (e.g. ErrNoRoute → 503 + Retry-After).

// errPaceTimeout is returned by a governor when the pacing wait exceeds the
// request's queue-wait budget. The forwarder routes the request to the
// failover mover (try another credential / model).
var errPaceTimeout = errors.New("dispatch: pacing wait exceeded queue budget")

// errCapacitySaturated is returned when all credentials under the current model
// are temporarily at capacity (all queues full). Different from errPaceTimeout
// (single credential queue wait timeout) — this triggers fixed 5s capacity retry
// without marking credentials as tried.
var errCapacitySaturated = errors.New("dispatch: all credentials under model temporarily saturated")

// ErrNoRoute is returned to the Submit caller when no model/credential path
// is available (all tried, or no candidates and model-change disabled).
var ErrNoRoute = errors.New("dispatch: no routable credential/model available")

// ErrOverflow is returned when the entry (Tier-1 model) queue is full and the
// request cannot be admitted.
var ErrOverflow = errors.New("dispatch: entry queue full")

// ErrShutdown is returned when Submit is called after the pipeline stopped.
var ErrShutdown = errors.New("dispatch: pipeline shut down")

// ErrScheduleTooFar is returned by Submit when a scheduled request's DueAt
// lies beyond maxScheduleAhead (v6 G-Ⅱ). The executor maps it to a
// client-error kind (4xx), not an upstream failure.
var ErrScheduleTooFar = errors.New("dispatch: scheduled execution time too far in the future")

// ErrAnswerlessTerminal marks the terminal error of a request whose upstream
// stream ended with its own terminal but produced no assistant answer
// (2026-12-20, Pipeline.terminateOnAnswerlessTerminal). It wraps the concrete
// cause — fmt.Errorf("%w: %w", ErrAnswerlessTerminal, cause) — so the executor
// adapter classifies it with errors.Is instead of sniffing stream reasons,
// while errors.As / errors.Is on the cause chain keep working. The executor
// maps it to a request-shape client error (not retriable): the same request
// re-yields the same result.
var ErrAnswerlessTerminal = errors.New("dispatch: upstream ended without an assistant answer")

// ErrGovernorUnavailable is the strict fail-closed sentinel returned by
// GovernorBackend / Governor implementations when the backend cannot
// honor the admission decision (Redis DOWN, lease renewal failed,
// snapshot stale beyond budget). Forwarders map it to the existing
// capacity-wait ladder (errCapacitySaturated path) so the rest of the
// pipeline — failover movers, snapshot metrics, executor error envelopes —
// stays unchanged.
//
// Errors.Is(err, ErrGovernorUnavailable) is the contract; concrete
// causes wrap it via fmt.Errorf("%w: %w", ErrGovernorUnavailable, cause)
// so root-cause debugging is preserved in logs while the strict-closed
// classification stays machine-readable.
var ErrGovernorUnavailable = errors.New("dispatch: governor backend unavailable")

// ErrLeaseLost marks the DEFINITIVE loss of a TTL-bounded admission lease:
// the shared store no longer holds the token, so the cluster-wide slot is
// gone and the cluster limit no longer accounts for this request. Renewal
// failures that wrap ErrLeaseLost (still also wrapping ErrGovernorUnavailable
// so existing fail-closed classification keeps matching) must abort the
// in-flight stream — keeping it running would exceed the credential limit.
// Transient renewal faults (store unreachable) wrap only
// ErrGovernorUnavailable and are tolerated until one full lease TTL passes
// without a successful renewal (the lease has then necessarily expired
// server-side and the same fail-closed applies).
var ErrLeaseLost = errors.New("dispatch: governor lease lost")

// errGovernorSpecInvalid marks a deterministic, per-credential governor-spec
// error: the spec's mode/limits are invalid or unsupported by the wired
// backend (e.g. rpm_and_concurrent without a redis_enforce backend, or
// missing one of the two limits). Retrying the same policy delta cannot fix
// it, so ApplyPolicy isolates it to that credential with a fail-closed
// unavailableGovernor instead of rejecting the whole revision and poisoning
// every other credential's policy update.
var errGovernorSpecInvalid = errors.New("dispatch: governor spec invalid or unsupported")

// IsPaceTimeout reports whether err is the governor pacing-timeout sentinel.
func IsPaceTimeout(err error) bool { return errors.Is(err, errPaceTimeout) }

// IsCapacitySaturated reports whether err is the capacity-saturation sentinel.
func IsCapacitySaturated(err error) bool { return errors.Is(err, errCapacitySaturated) }

// IsShutdown reports whether err is the pipeline-shutdown sentinel.
func IsShutdown(err error) bool { return errors.Is(err, ErrShutdown) }

// IsOverflow reports whether err is a queue-admission overflow (R1.3).
func IsOverflow(err error) bool { return errors.Is(err, ErrOverflow) }

// IsGovernorUnavailable reports whether err wraps ErrGovernorUnavailable.
// Stage B RedisEnforce / Stage C snapshot / Stage E applier paths use
// this to short-circuit to the fail-closed classification without
// inspecting concrete cause types.
func IsGovernorUnavailable(err error) bool { return errors.Is(err, ErrGovernorUnavailable) }

// OverflowError is the R1.3 admission-refusal error: a dispatch queue (or the
// registry's unfinished watermark, R1.8) is full and the request is rejected
// IMMEDIATELY — zero queue wait — with a suggested Retry-After (G9) so
// well-behaved clients back off instead of storm-retrying.
//
// It wraps the ErrOverflow sentinel, so errors.Is(err, ErrOverflow) keeps
// matching the executor's existing mapping (dispatchErrToExecuteError →
// *ExecuteError{Exhausted: true} → 503 + Retry-After).
type OverflowError struct {
	// Reason is a bounded machine-readable cause
	// (model_queue_full | cred_queue_full | registry_unfinished_full).
	Reason string
	// RetryAfter is the suggested client backoff; > 0 in practice.
	RetryAfter time.Duration
}

func (e *OverflowError) Error() string {
	if e == nil {
		return ErrOverflow.Error()
	}
	if e.RetryAfter > 0 {
		return fmt.Sprintf("dispatch: entry queue full (%s), retry after %s", e.Reason, e.RetryAfter)
	}
	return fmt.Sprintf("dispatch: entry queue full (%s)", e.Reason)
}

// Unwrap anchors the error to the ErrOverflow sentinel.
func (e *OverflowError) Unwrap() error { return ErrOverflow }

// ExhaustionAttempt is one tried model×node combination in an aggregate
// exhaustion summary (R2.4 / UT-FO-05).
type ExhaustionAttempt struct {
	// Model is the resolved model of the attempt.
	Model string
	// ProviderID identifies the routing provider (0 when unknown).
	ProviderID int64
	// CredentialID identifies the upstream credential/node.
	CredentialID int64
	// Reason is the bounded failure classification for that attempt.
	Reason string
}

// ExhaustedError marks combination exhaustion: every candidate model × node
// the ladder could reach has been tried (R2.4 — combination exhaustion takes
// TERMINATION PRIORITY over the 100-attempt budget). It carries the aggregate
// summary (models/nodes/reasons) the spec requires in the terminal error
// body; per ADR-Disp-006 the executor maps it to *ExecuteError{Exhausted}
// (503 + Retry-After) exactly like the legacy exhaustion shape.
//
// Error() and Unwrap() deliberately delegate to the preserved cause so
// callers that pin the concrete upstream error (see TestNoRoute /
// TestLastUpstreamErrorPreserved) keep working; the summary is additive.
type ExhaustedError struct {
	// Cause is the last concrete failure (usually the original upstream
	// error); ErrNoRoute when the request never routed.
	Cause error
	// Attempts is the aggregate model/node/reason summary.
	Attempts []ExhaustionAttempt
}

func (e *ExhaustedError) Error() string {
	if e == nil {
		return ErrNoRoute.Error()
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return ErrNoRoute.Error()
}

// Unwrap preserves errors.Is matching against the concrete cause.
func (e *ExhaustedError) Unwrap() error {
	if e == nil || e.Cause == nil {
		return ErrNoRoute
	}
	return e.Cause
}

// Summary renders the aggregate attempt summary for logs/error envelopes.
func (e *ExhaustedError) Summary() string {
	if e == nil || len(e.Attempts) == 0 {
		return ""
	}
	parts := make([]string, 0, len(e.Attempts))
	for _, a := range e.Attempts {
		parts = append(parts, fmt.Sprintf("%s#%d:%s", a.Model, a.CredentialID, a.Reason))
	}
	return strings.Join(parts, ", ")
}

// AsExhaustedError extracts the aggregate summary when err is (or wraps) an
// ExhaustedError. Exported so the executor layer can surface the summary in
// its *ExecuteError{Exhausted} envelope without duplicating dispatch types.
func AsExhaustedError(err error) (*ExhaustedError, bool) {
	var exhausted *ExhaustedError
	if errors.As(err, &exhausted) {
		return exhausted, true
	}
	return nil, false
}
