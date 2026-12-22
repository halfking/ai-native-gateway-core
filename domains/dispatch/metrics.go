package dispatch

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Metrics are flat, domain-prefixed promauto gauges/counters/histograms
// (matches the per-package style in alerting/metrics.go and
// metrics/auto_summary_metrics.go). Label cardinality is closed-enum per the
// guard in metrics/label_cardinality_guard_test.go.

var (
	// metricModelQueueDepth (Stage C.3) — labels dropped from {model}.
	// The Tier-1 model queue is now aggregated across all models. Per-model
	// depth moved to slog.Debug ("dispatch: model enqueue/dequeue",
	// "model", name) so SREs investigating a hot model can still see
	// individual series by toggling log-level=debug on the gateway.
	// The metric name is preserved so existing dashboards keep working
	// (sum across all models).
	metricModelQueueDepth = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dispatch_model_queue_depth",
		Help: "Aggregate depth of the Tier-1 model queue across all models.",
	}, []string{})

	metricModelQueueWait = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_model_queue_wait_seconds",
		Help:    "Time a request spent in the Tier-1 model queue before dispatch.",
		Buckets: prometheus.ExponentialBuckets(0.005, 2, 12), // 5ms .. ~20s
	}, []string{})

	metricCredQueueDepth = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dispatch_cred_queue_depth",
		Help: "Current depth of the Tier-2 credential queue.",
	}, []string{"credential", "mode"})

	metricCredQueueWait = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_cred_queue_wait_seconds",
		Help:    "Time a request spent in the Tier-2 credential queue before forwarding.",
		Buckets: prometheus.ExponentialBuckets(0.005, 2, 12),
	}, []string{"credential"})

	metricInFlight = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dispatch_in_flight",
		Help: "Requests currently being forwarded (past the governor, before completion).",
	}, []string{"credential", "mode"})

	metricDequeued = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_dequeued_total",
		Help: "Requests dequeued from a credential queue for forwarding.",
	}, []string{"credential", "mode"})

	metricForwarded = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_forwarded_total",
		Help: "Forward attempts by outcome.",
	}, []string{"credential", "result"}) // result: success|fail_prefirstbyte|fail_postfirstbyte

	// metricExtraUpstreamCalls (R53, R51-F15) — extra upstream calls issued
	// inside one admission (reqprobe param-strip / mode-fallback retries,
	// context-length recovery) that were charged back to the credential
	// governor. mode: rpm|tpm. Concurrency admissions hold their slot for
	// the whole admission and never appear here.
	metricExtraUpstreamCalls = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_extra_upstream_calls_total",
		Help: "Extra upstream calls inside one admission, charged to the credential governor (R51-F15).",
	}, []string{"mode"})

	metricOverflow = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_overflow_total",
		Help: "Requests that could not be enqueued and were redirected/rejected.",
		// reason (de-facto closed enum, see dispatch sites): cred_queue_full|
		// model_queue_full|pace_timeout|no_route|shutdown|total_queue_full|
		// dispatch_observation_full|total_queue_full_on_due|failover_ctx_done
		// (failover_ctx_done = audit 2026-09-14 R28 #15a: routeFailover saw an
		// already-canceled request ctx and completed the qr instead of parking
		// it on failoverCh).
	}, []string{"reason"})

	// metricAnswerlessTerminal counts requests ended on the upstream stream
	// that completed without an assistant answer AFTER same-node retries and
	// candidate failover were exhausted (2026-12-22; previously counted
	// first-occurrence terminals). model = resolved model, so the per-model
	// rate is visible (211 forensics: one model accounted for the whole
	// population).
	metricAnswerlessTerminal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_answerless_terminal_total",
		Help: "Requests ended on an upstream stream that completed without an assistant answer after retry and candidate failover were exhausted.",
	}, []string{"model"})

	// ===== V6-W1.7: dual-backend queue admission (集群准入/容量, 10 号文档) =====
	// Admit/Release are bumped at the pipeline integration plane; Rejected
	// counts cluster-capacity refusals; Degraded flips 1 when the redis
	// backend fail-opens to local bounds (admission is fail-open — the
	// Governor keeps the opposite, fail-closed, direction).
	metricQueueBackendAdmit = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_queue_backend_admit_total",
		Help: "Cluster queue-backend admissions (total waiting room + lane reservations).",
	}, []string{"backend", "lane"}) // lane: total|model|credential

	metricQueueBackendRelease = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_queue_backend_release_total",
		Help: "Cluster queue-backend releases (must mirror admit_total per lane).",
	}, []string{"backend", "lane"})

	metricQueueBackendRejected = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_queue_backend_rejected_total",
		Help: "Admissions refused because the CLUSTER capacity is full (distinct from per-instance dispatch_overflow_total).",
	}, []string{"backend", "lane"})

	metricQueueBackendDegraded = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dispatch_queue_backend_degraded",
		Help: "1 when the queue backend has fail-opened to local admission bounds (redis unreachable); back to 0 on recovery.",
	}, []string{"backend"})

	metricQueueBackendHeld = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dispatch_queue_backend_held",
		Help: "Admissions currently held by THIS instance per lane (reconcile against the cluster sum for leak detection).",
	}, []string{"backend", "lane"})

	// metricCredentialFull counts pre-reserve routing skips: dispatch skipped a
	// credential because its Tier-2 queue was already at capacity. Distinct
	// from metricOverflow{reason="cred_queue_full"} (post-reserve overflow).
	// Labels match metricDequeued / metricInFlight so Grafana panels can
	// correlate skip rate with throughput per (credential, mode).
	metricCredentialFull = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_credential_full_total",
		Help: "Pre-reserve routing skips caused by a Tier-2 credential queue being at capacity.",
	}, []string{"credential", "mode"})

	metricFailover = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_failover_total",
		Help: "Failover transitions by kind.",
	}, []string{"kind"}) // kind: cred_retry|cred_switch|model_change|half_open_failed|failover_deadline|rate_limit_queue|rate_limit_queue_exhausted

	// metricRetryBudgetExceeded (P0-C, audit 2026-10-28 §4) counts same-
	// credential retry admissions seen above the Envoy-form budget
	// (active×percent+floor). mode=shadow (default) counts without acting;
	// mode=enforce counts refusals that fell through to the sibling switch
	// ladder. Shadow-vs-enforce rate comparison decides when to flip
	// llmgw_dispatch_retry_budget_enforce.
	metricRetryBudgetExceeded = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_retry_budget_exceeded_total",
		Help: "Same-credential retries above the in-flight retry budget (active×N%+floor), by mode.",
	}, []string{"mode"}) // mode: shadow|enforce

	metricStatsDrop = promauto.NewCounter(prometheus.CounterOpts{
		Name: "dispatch_stats_drop_total",
		Help: "Tier-3 stats events dropped because the event bus was full.",
	})

	// metricJournalSnapshotDropped (audit 2026-09-05 C-#4) counts terminal
	// journal snapshots dropped before delivery to the JournalSink: the
	// bounded delivery queue was full (queue_full) or the pipeline was
	// already stopped when complete() ran (stopped). Terminal journal
	// delivery is best-effort by contract, same as observations.
	metricJournalSnapshotDropped = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_journal_snapshot_dropped_total",
		Help: "Terminal journal snapshots dropped before JournalSink delivery.",
	}, []string{"reason"}) // reason: queue_full|stopped

	// ===== 限速准入闸（2026-12-22 · 限速准入闸轮）=====
	//
	// metricThrottleHit counts upstream rate-limit evidences that opened or
	// extended a credential's throttle window.
	metricThrottleHit = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_rate_limit_throttle_hit_total",
		Help: "Upstream rate-limit evidences that opened/extended a credential's throttle window.",
	}, []string{"credential"})

	// metricThrottleWait counts admission waits parked by the throttle gate,
	// by outcome (released|timeout|canceled).
	metricThrottleWait = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_rate_limit_throttle_wait_total",
		Help: "Admission waits parked by the rate-limit throttle gate, by outcome.",
	}, []string{"credential", "outcome"}) // outcome: released|timeout|canceled

	// metricThrottleWaitDuration observes how long a parked admission waited.
	metricThrottleWaitDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_rate_limit_throttle_wait_seconds",
		Help:    "Seconds a request waited at the rate-limit throttle gate.",
		Buckets: []float64{0.05, 0.1, 0.5, 1, 2, 5, 10, 30, 60, 120},
	}, []string{"credential"})

	// metricThrottleEffectiveCap exposes the adaptive in-flight cap per
	// credential (0 = unlimited / not shrunk).
	metricThrottleEffectiveCap = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "dispatch_rate_limit_throttle_effective_cap",
		Help: "Effective in-flight cap after the rate-limit adaptive budget (0 = unlimited).",
	}, []string{"credential"})

	// metricThrottleSiblingPreferred counts routing decisions that skipped a
	// throttled credential in favour of an available sibling.
	metricThrottleSiblingPreferred = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_rate_limit_sibling_preferred_total",
		Help: "Routing decisions that preferred an available sibling over a throttled credential.",
	}, []string{"credential"})

	// ===== v6 G-Ⅳ: per-dimension membership index (分维队列) counters =====
	metricDimensionTracked = promauto.NewCounter(prometheus.CounterOpts{
		Name: "dispatch_dimension_tracked_total",
		Help: "Request→dimension memberships registered in the per-dimension index (model/credential/provider).",
	})

	metricDimensionEvicted = promauto.NewCounter(prometheus.CounterOpts{
		Name: "dispatch_dimension_evicted_total",
		Help: "Dimension entries evicted by TTL expiry or ring-capacity pressure.",
	})

	// ===== v6 G-Ⅱ: scheduled requests (定时请求) =====
	metricScheduledParked = promauto.NewCounter(prometheus.CounterOpts{
		Name: "dispatch_scheduled_parked_total",
		Help: "Scheduled requests parked in the due heap (DueAt in the future) at Tier-0 drain.",
	})

	metricScheduledDue = promauto.NewCounter(prometheus.CounterOpts{
		Name: "dispatch_scheduled_due_total",
		Help: "Scheduled requests re-admitted into Tier-0 after their DueAt elapsed.",
	})

	// ===== v6 G-Ⅲ: client-visible dispatch notices (think 通道) =====
	metricDispatchNotice = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_notice_total",
		Help: "Client-visible dispatch notices emitted (bridged to the : thinking: SSE comment channel).",
	}, []string{"kind"}) // kind: retry|node_switch|model_switch|queued|scheduled

	// ===== V3.1: 9-stage lifecycle histograms (T0–T9) =====
	// Observed once per completed request in Pipeline.complete().
	// Label "result" is a closed enum: success|fail_prefirstbyte|fail_postfirstbyte|shutdown|error.
	// Buckets: short stages use 5ms..~20s; end-to-end / streaming use 50ms..~14min.

	stageBucketsShort = prometheus.ExponentialBuckets(0.005, 2, 12) // 5ms .. ~20s
	stageBucketsLong  = prometheus.ExponentialBuckets(0.05, 2, 14)  // 50ms .. ~14min

	// T0→T6: total time spent waiting in all queues before forward.
	metricStageQueueWaitT0T6 = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_stage_queue_wait_seconds",
		Help:    "T0→T6: time from request arrival to credential-queue dequeue (all queue wait).",
		Buckets: stageBucketsShort,
	}, []string{"result"})

	// T1→T2: wait inside the total/model admission queue.
	metricStageTotalQueueT1T2 = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_stage_total_queue_seconds",
		Help:    "T1→T2: time spent in the total (admission) queue.",
		Buckets: stageBucketsShort,
	}, []string{"result"})

	// T3→T4: wait inside the per-model queue before credential selection.
	metricStageModelQueueT3T4 = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_stage_model_queue_seconds",
		Help:    "T3→T4: time spent in the Tier-1 model queue.",
		Buckets: stageBucketsShort,
	}, []string{"result"})

	// T5→T6: wait inside the per-credential queue (governor pacing).
	metricStageCredQueueT5T6 = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_stage_cred_queue_seconds",
		Help:    "T5→T6: time spent in the Tier-2 credential queue before governor admission.",
		Buckets: stageBucketsShort,
	}, []string{"result"})

	// T2→T5: routing + credential selection overhead (between total-dequeue and cred-enqueue).
	metricStageRoutingT2T5 = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_stage_routing_seconds",
		Help:    "T2→T5: model routing and credential selection overhead.",
		Buckets: stageBucketsShort,
	}, []string{"result"})

	// T6→T7: gap from governor acquire to upstream forward start.
	metricStageAcquireT6T7 = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_stage_acquire_seconds",
		Help:    "T6→T7: time from credential dequeue to forward start.",
		Buckets: stageBucketsShort,
	}, []string{"result"})

	// T7→T8: upstream TTFB (time to first byte).
	metricStageUpstreamT7T8 = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_stage_upstream_seconds",
		Help:    "T7→T8: upstream latency from forward start to first response byte.",
		Buckets: stageBucketsShort,
	}, []string{"result"})

	// T8→T9: streaming / response body transfer duration.
	metricStageStreamingT8T9 = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_stage_streaming_seconds",
		Help:    "T8→T9: response streaming duration from first byte to completion.",
		Buckets: stageBucketsLong,
	}, []string{"result"})

	// T0→T9: end-to-end request lifetime inside dispatch.
	metricStageTotalT0T9 = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dispatch_stage_total_seconds",
		Help:    "T0→T9: end-to-end dispatch lifetime from arrival to response end.",
		Buckets: stageBucketsLong,
	}, []string{"result"})
	// metricModelLaneAdmissionRejectedTotal (R28-Q-2) — lane-cap admission
	// rejections, labeled by model (cardinality already bounded by the cap).
	metricModelLaneAdmissionRejectedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dispatch_model_lane_admission_rejected_total",
		Help: "Admissions rejected because the per-model lane map hit MaxModelLanes.",
	}, []string{"model"})
)
