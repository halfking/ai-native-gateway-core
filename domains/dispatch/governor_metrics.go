package dispatch

// governor_metrics.go — Stage C closed-enum metric allowlist + emit helpers.
//
// ADR-0003 §"Stage C — Metrics & snapshot pipeline" locks four closed-enum
// label sets for the governor metric surface:
//
//   - backend ∈ {local, redis_enforce, redis_shadow}   (mirrors GovernorBackendKind)
//   - mode    ∈ {concurrency, rpm, tpm, disabled}      (mirrors queued_request.go Mode*)
//   - result  ∈ {ready, saturated, invalid_token, unknown}  (mirrors Lua return codes)
//   - state   ∈ {ready, queue_full, governor_saturated, unknown}  (mirrors SnapshotState)
//
// All governor metric registrations in this package MUST go through the
// typed wrappers below. The wrappers verify Opts.VariableLabels at
// construction (panic on mismatch) AND warm every known value at init time
// (panic on unknown value). At emit time, helpers reject off-list values
// with a slog warn — callers should never panic their hot-path goroutine
// over a label typo; the registration guard is where the typo surfaces.
//
// Out-of-tree dashboards/alerts that key on these labels MUST be kept in
// sync with the constants; renaming a value is a coordinate break.

import (
	"fmt"
	"log/slog"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Closed-enum value sets. Append-only. Coordinated with:
//
//	GovernorBackendKind (governor_backend.go),
//	ModeConcurrency / ModeRPM / ModeTPM / ModeDisabled (queued_request.go),
//	SnapshotState*     (governor_snapshot.go).
var (
	backendValues = []GovernorBackendKind{
		BackendLocal,
		BackendRedisEnforce,
		BackendRedisShadow,
	}
	modeValues = []string{
		ModeConcurrency,
		ModeRPM,
		ModeTPM,
		ModeDisabled,
	}
	// resultValues covers the four Lua / snapshot outcomes the governor
	// surface reports. "unknown" is the Sentinel used when the snapshot
	// itself was rejected (BackendErr != nil) — emit helpers should skip
	// it, not surface it.
	resultValues = []string{
		"ready",
		"saturated",
		"invalid_token",
		"unknown",
	}
	stateValues = []string{
		string(SnapshotStateReady),
		string(SnapshotStateQueueFull),
		string(SnapshotStateGovernorSaturated),
		string(SnapshotStateUnknown),
		// 2026-12-22（限速准入闸轮 · 部件 C）：限速节流窗内的凭据。
		// ★ 闭集只增不改（★ 见 governor_snapshot.go 的坐标兼容性说明 ★）。
		string(SnapshotStateRateLimited),
	}
)

// mustEqualLabelSet panics if want != got (slice equality, order-sensitive
// because Prometheus labels are positional in registration).
func mustEqualLabelSet(labelName string, want, got []string) {
	if len(want) != len(got) {
		panic(fmt.Sprintf(
			"dispatch: governor metric label %q variableLabels mismatch: got=%v want=%v",
			labelName, got, want))
	}
	for i := range want {
		if want[i] != got[i] {
			panic(fmt.Sprintf(
				"dispatch: governor metric label %q variableLabels mismatch at index %d: got=%q want=%q",
				labelName, i, got[i], want[i]))
		}
	}
}

// warmCounterValues runs WithLabelValues(v).Add(0) for every value in
// want so each known label combination exists at registration time. This
// mirrors domains/ursm/v2/shadow/metrics.go:42-46 and is required for the
// cardinality guard's Describe-channel emit to report every label.
func warmCounterValues(vec *prometheus.CounterVec, want []string, panicLabel string) {
	for _, v := range want {
		func() {
			defer func() {
				if r := recover(); r != nil {
					panic(fmt.Sprintf(
						"dispatch: governor metric warming failed for label %q value=%q: %v",
						panicLabel, v, r))
				}
			}()
			vec.WithLabelValues(v).Add(0)
		}()
	}
}

// warmGaugeValues mirrors warmCounterValues for GaugeVec.
func warmGaugeValues(vec *prometheus.GaugeVec, want []string, panicLabel string) {
	for _, v := range want {
		func() {
			defer func() {
				if r := recover(); r != nil {
					panic(fmt.Sprintf(
						"dispatch: governor metric warming failed for label %q value=%q: %v",
						panicLabel, v, r))
				}
			}()
			vec.WithLabelValues(v).Set(0)
		}()
	}
}

// warmHistogramValues mirrors warmCounterValues for HistogramVec.
func warmHistogramValues(vec *prometheus.HistogramVec, want []string, panicLabel string) {
	for _, v := range want {
		func() {
			defer func() {
				if r := recover(); r != nil {
					panic(fmt.Sprintf(
						"dispatch: governor metric warming failed for label %q value=%q: %v",
						panicLabel, v, r))
				}
			}()
			vec.WithLabelValues(v).Observe(0)
		}()
	}
}

// ─── typed wrappers ──────────────────────────────────────────────────────

// MustNewBackendCounterVec builds a CounterVec with the closed-enum
// backend label set. Panics if variableLabels does not equal {backend}
// (single-entry set, value drawn from backendValues).
func MustNewBackendCounterVec(opts prometheus.CounterOpts, variableLabels []string) *prometheus.CounterVec {
	want := []string{"backend"}
	mustEqualLabelSet("backend", want, variableLabels)
	vec := promautoMustNewCounterVec(opts, variableLabels)
	warmCounterValues(vec, backendStrings(), "backend")
	return vec
}

// MustNewModeHistogramVec builds a HistogramVec with the closed-enum mode
// label set. Panics on mismatch with {mode}.
func MustNewModeHistogramVec(opts prometheus.HistogramOpts, variableLabels []string) *prometheus.HistogramVec {
	want := []string{"mode"}
	mustEqualLabelSet("mode", want, variableLabels)
	vec := promautoMustNewHistogramVec(opts, variableLabels)
	warmHistogramValues(vec, modeValues, "mode")
	return vec
}

// MustNewStateGaugeVec builds a GaugeVec with the closed-enum state label
// set. Panics on mismatch with {state}.
func MustNewStateGaugeVec(opts prometheus.GaugeOpts, variableLabels []string) *prometheus.GaugeVec {
	want := []string{"state"}
	mustEqualLabelSet("state", want, variableLabels)
	vec := promautoMustNewGaugeVec(opts, variableLabels)
	warmGaugeValues(vec, stateValues, "state")
	return vec
}

// MustNewResultCounterVec builds a CounterVec with the closed-enum result
// label set. Panics on mismatch with {result}.
func MustNewResultCounterVec(opts prometheus.CounterOpts, variableLabels []string) *prometheus.CounterVec {
	want := []string{"result"}
	mustEqualLabelSet("result", want, variableLabels)
	vec := promautoMustNewCounterVec(opts, variableLabels)
	warmCounterValues(vec, resultValues, "result")
	return vec
}

// MustNewBackendModeHistogramVec builds a HistogramVec with {backend, mode}.
// Panics on label-set mismatch.
func MustNewBackendModeHistogramVec(opts prometheus.HistogramOpts, variableLabels []string) *prometheus.HistogramVec {
	want := []string{"backend", "mode"}
	mustEqualLabelSet("backend+mode", want, variableLabels)
	vec := promautoMustNewHistogramVec(opts, variableLabels)
	warmHistogramVec2D(vec, backendStrings(), modeValues)
	return vec
}

// MustNewBackendModeStateGaugeVec builds a GaugeVec with {backend, mode, state}.
func MustNewBackendModeStateGaugeVec(opts prometheus.GaugeOpts, variableLabels []string) *prometheus.GaugeVec {
	want := []string{"backend", "mode", "state"}
	mustEqualLabelSet("backend+mode+state", want, variableLabels)
	vec := promautoMustNewGaugeVec(opts, variableLabels)
	warmGaugeVec3D(vec, backendStrings(), modeValues, stateValues)
	return vec
}

// MustNewBackendModeResultCounterVec builds a CounterVec with {backend, mode, result}.
func MustNewBackendModeResultCounterVec(opts prometheus.CounterOpts, variableLabels []string) *prometheus.CounterVec {
	want := []string{"backend", "mode", "result"}
	mustEqualLabelSet("backend+mode+result", want, variableLabels)
	vec := promautoMustNewCounterVec(opts, variableLabels)
	warmCounterVec3D(vec, backendStrings(), modeValues, resultValues)
	return vec
}

// ─── emit helpers ────────────────────────────────────────────────────────

var (
	metricGovernorAcquire = MustNewBackendModeResultCounterVec(prometheus.CounterOpts{
		Name: "dispatch_governor_acquire_total",
		Help: "Acquisitions attempted by (backend, mode, result).",
	}, []string{"backend", "mode", "result"})

	metricGovernorAcquireLatency = MustNewBackendModeResultCounterVec(prometheus.CounterOpts{
		Name: "dispatch_governor_acquire_seconds_total",
		Help: "Cumulative seconds spent waiting on governor Acquire (counter of observation-time · count).",
	}, []string{"backend", "mode", "result"})

	metricGovernorRelease = MustNewBackendModeResultCounterVec(prometheus.CounterOpts{
		Name: "dispatch_governor_release_total",
		Help: "Releases attempted by (backend, mode, result).",
	}, []string{"backend", "mode", "result"})

	metricGovernorSnapshotState = MustNewBackendModeStateGaugeVec(prometheus.GaugeOpts{
		Name: "dispatch_governor_snapshot_state",
		Help: "Number of credentials observed in each GovernorSnapshot.State during the last observation tick (0 for states no credential is in).",
	}, []string{"backend", "mode", "state"})

	metricGovernorSnapshotAgeMS = MustNewBackendModeHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_governor_snapshot_age_ms",
		Help:    "Millisecond age of each emitted GovernorSnapshot.",
		Buckets: prometheus.ExponentialBuckets(50, 2, 10), // 50ms .. ~25s
	}, []string{"backend", "mode"})

	metricGovernorUnknownLabelDrops = promautoMustNewCounter(prometheus.CounterOpts{
		Name: "dispatch_governor_unknown_label_drops_total",
		Help: "Emit attempts dropped because a label value was outside the closed-enum allowlist.",
	})

	// metricGovernorLeaseLost counts admission leases lost while a stream
	// was in flight (R73 §3 #6 renewal wiring, round 31): either the
	// renewal returned definitive loss (expired/evicted on the Redis
	// side) or a full lease TTL elapsed without a successful renewal.
	// Every increment corresponds to a stream aborted fail-closed to
	// restore the cluster-wide limit invariant. Sustained non-zero rates
	// mean Redis availability problems or TTLs set below realistic
	// stream durations.
	metricGovernorLeaseLost = promautoMustNewCounter(prometheus.CounterOpts{
		Name: "dispatch_governor_lease_lost_total",
		Help: "Admission leases lost while a stream was in flight; the stream was aborted fail-closed (R73 §3 #6).",
	})
)

// RecordAcquisitionResult emits a governor acquisition outcome. backend
// must be one of backendValues; mode one of modeValues; result one of
// resultValues. Off-list values are slog-warned and dropped (the counter
// is incremented so operators can spot mislabel regressions in dashboards).
func RecordAcquisitionResult(backend GovernorBackendKind, mode, result string, durSeconds float64) {
	if !isBackend(string(backend)) || !isMode(mode) || !isResult(result) {
		slog.Warn("dispatch: RecordAcquisitionResult skipped off-list label",
			"backend", string(backend), "mode", mode, "result", result)
		metricGovernorUnknownLabelDrops.Inc()
		return
	}
	metricGovernorAcquire.WithLabelValues(string(backend), mode, result).Inc()
	if durSeconds > 0 {
		metricGovernorAcquireLatency.WithLabelValues(string(backend), mode, result).Add(durSeconds)
	}
}

// RecordRelease emits a governor release outcome. Off-list labels are
// warned-and-dropped, same as RecordAcquisitionResult.
func RecordRelease(backend GovernorBackendKind, mode, result string) {
	if !isBackend(string(backend)) || !isMode(mode) || !isResult(result) {
		slog.Warn("dispatch: RecordRelease skipped off-list label",
			"backend", string(backend), "mode", mode, "result", result)
		metricGovernorUnknownLabelDrops.Inc()
		return
	}
	metricGovernorRelease.WithLabelValues(string(backend), mode, result).Inc()
}

// RecordSnapshot emits a single snapshot. It is a one-element
// RecordSnapshotBatch and carries the same caveat: the {backend, mode, state}
// gauge is an AGGREGATE over every credential sharing those two labels, so
// emitting one snapshot at a time makes the gauge describe only the last
// snapshot written. Production callers must use RecordSnapshotBatch with a
// whole tick's worth of snapshots (the governor snapshot observer does).
func RecordSnapshot(snap GovernorSnapshot) {
	RecordSnapshotBatch([]GovernorSnapshot{snap})
}

// RecordSnapshotBatch publishes one observation tick's snapshots.
//
// 2026-10-01 R73 (audit of domains/dispatch): this used to be a per-snapshot
// loop that set the observed state to 1 and every other state to 0. Because
// the gauge carries no credential label, the LAST credential visited in a
// tick overwrote every other credential's state — with two or more
// credentials, one saturated credential zeroed the ready reading of every
// healthy one, and a credential that went away left its state stuck at 1
// forever. Operators saw "no credential saturated" during a real saturation.
//
// The gauge is now a per-tick COUNT per (backend, mode, state), which is
// order-independent, self-clearing (a state no credential is in is set to
// 0 on every tick that touched that backend/mode pair), and cardinality
// stays bounded by the closed enums — no credential label is introduced.
//
// This is a coordinate break for dashboards that read the old flag
// semantics (`== 1` becomes `> 0`; `== 0` becomes `== 0` still meaning "no
// credential in this state", which is now finally true).
func RecordSnapshotBatch(snaps []GovernorSnapshot) {
	if len(snaps) == 0 {
		return
	}
	type backendMode struct{ backend, mode string }
	counts := make(map[backendMode]map[string]int, 4)
	seenPair := make(map[backendMode]struct{}, 4)
	var ages []struct {
		backend, mode string
		ageMS         float64
	}
	for _, snap := range snaps {
		if !isBackend(snap.Backend) || !isMode(snap.Mode) {
			slog.Warn("dispatch: RecordSnapshot skipped off-list label",
				"backend", snap.Backend, "mode", snap.Mode, "state", string(snap.State))
			metricGovernorUnknownLabelDrops.Inc()
			continue
		}
		if snap.State == SnapshotStateUnknown {
			// BackendErr != nil in this branch; it is the normal "backend
			// faulted" path that downstream treats as not-saturated, so it
			// contributes to no state count.
			continue
		}
		pair := backendMode{snap.Backend, snap.Mode}
		if counts[pair] == nil {
			counts[pair] = make(map[string]int, len(stateValues))
			seenPair[pair] = struct{}{}
		}
		counts[pair][string(snap.State)]++
		if snap.AgeMS > 0 {
			ages = append(ages, struct {
				backend, mode string
				ageMS         float64
			}{snap.Backend, snap.Mode, float64(snap.AgeMS)})
		}
	}
	for pair := range seenPair {
		for _, s := range stateValues {
			metricGovernorSnapshotState.WithLabelValues(pair.backend, pair.mode, s).
				Set(float64(counts[pair][s]))
		}
	}
	for _, a := range ages {
		metricGovernorSnapshotAgeMS.WithLabelValues(a.backend, a.mode).Observe(a.ageMS)
	}
}

// ─── allowlist membership ────────────────────────────────────────────────

func isBackend(s string) bool {
	for _, v := range backendStrings() {
		if v == s {
			return true
		}
	}
	return false
}

func isMode(s string) bool {
	for _, v := range modeValues {
		if v == s {
			return true
		}
	}
	return false
}

func isResult(s string) bool {
	for _, v := range resultValues {
		if v == s {
			return true
		}
	}
	return false
}

func backendStrings() []string {
	out := make([]string, len(backendValues))
	for i, v := range backendValues {
		out[i] = string(v)
	}
	return out
}

// ─── promauto adapters ──────────────────────────────────────────────────
//
// promauto.MustRegister and promauto.New*Vec panic on registration
// conflicts (e.g. duplicate name). Routing them through small wrappers
// keeps the panic message prefix uniform with the allowlist panics above.

// ─── promauto adapters ──────────────────────────────────────────────────
//
// promauto.New*Vec panic on registration conflicts (e.g. duplicate name).
// Routing them through small wrappers keeps the panic message prefix
// uniform with the allowlist panics above.

func promautoMustNewCounterVec(opts prometheus.CounterOpts, variableLabels []string) *prometheus.CounterVec {
	return promauto.NewCounterVec(opts, variableLabels)
}

func promautoMustNewHistogramVec(opts prometheus.HistogramOpts, variableLabels []string) *prometheus.HistogramVec {
	return promauto.NewHistogramVec(opts, variableLabels)
}

func promautoMustNewGaugeVec(opts prometheus.GaugeOpts, variableLabels []string) *prometheus.GaugeVec {
	return promauto.NewGaugeVec(opts, variableLabels)
}

func promautoMustNewCounter(opts prometheus.CounterOpts) prometheus.Counter {
	return promauto.NewCounter(opts)
}

// ─── multi-dimensional warm helpers ─────────────────────────────────────

func warmHistogramVec2D(vec *prometheus.HistogramVec, a, b []string) {
	for _, x := range a {
		for _, y := range b {
			func() {
				defer func() {
					if r := recover(); r != nil {
						panic(fmt.Sprintf(
							"dispatch: governor metric warming failed for (backend=%s, mode=%s): %v",
							x, y, r))
					}
				}()
				vec.WithLabelValues(x, y).Observe(0)
			}()
		}
	}
}

func warmGaugeVec3D(vec *prometheus.GaugeVec, a, b, c []string) {
	for _, x := range a {
		for _, y := range b {
			for _, z := range c {
				func() {
					defer func() {
						if r := recover(); r != nil {
							panic(fmt.Sprintf(
								"dispatch: governor metric warming failed for (backend=%s, mode=%s, state=%s): %v",
								x, y, z, r))
						}
					}()
					vec.WithLabelValues(x, y, z).Set(0)
				}()
			}
		}
	}
}

func warmCounterVec3D(vec *prometheus.CounterVec, a, b, c []string) {
	for _, x := range a {
		for _, y := range b {
			for _, z := range c {
				func() {
					defer func() {
						if r := recover(); r != nil {
							panic(fmt.Sprintf(
								"dispatch: governor metric warming failed for (backend=%s, mode=%s, result=%s): %v",
								x, y, z, r))
						}
					}()
					vec.WithLabelValues(x, y, z).Add(0)
				}()
			}
		}
	}
}
