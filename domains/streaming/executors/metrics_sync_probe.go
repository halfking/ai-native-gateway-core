package executors

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// syncNoCandidateProbeRecoveredHold measures wall-clock time from entering the
// no-candidate probe hold until the retried request succeeds. It includes the
// synchronous probe budget plus the retry execution, which is the latency a
// user actually pays on a first hop whose URSM node key is missing/unavailable
// (211 2026-12-21 glimmer_1_5 incident: 17.45s = 10s hold + 7.43s retry).
// Alerting on its p95 surfaces alignment regressions before they become
// recurring 503/timeout reports.
var syncNoCandidateProbeRecoveredHold = promauto.NewHistogram(prometheus.HistogramOpts{
	Name:    "llmgw_sync_no_candidate_probe_recovered_hold_seconds",
	Help:    "Wall-clock time from no-candidate probe hold start until the retried request succeeds.",
	Buckets: []float64{0.5, 1, 2, 3, 5, 8, 10, 15, 20, 30},
})
