// Package bg — metrics.go
//
// Prometheus counters and histograms for the synchronous no-candidate
// probe path added in 2026-07-17. The metrics are intentionally distinct
// from the background NodeProbeWorker counters so dashboards can
// separately attribute "probe runs triggered by an inbound request that
// hit no_candidates" vs "probe runs scheduled by the 30s tick /
// request_failure threshold".
//
// Counters
//
//	llmgw_node_probe_sync_total{outcome="recovered"|"exhausted"|"timeout"|"client_cancel"|"skipped"}
//
//	  recovered  — at least one (cred,model) pair passed both rounds,
//	               the executor retried Execute() and the upstream call
//	               returned 200. The user-facing request succeeded.
//	  exhausted  — every (cred,model) probe failed; the executor returned
//	               503 model_not_found.
//	  timeout    — ProbeSync ctx fired before any candidate recovered.
//	  client_cancel — the client's r.Context() was cancelled (client
//	               disconnected) while we were holding.
//	  skipped    — ProbeSync was a no-op (kill-switch off, candidates
//	               empty, etc.) — kept for trace completeness.
//
// Histogram
//
//	llmgw_node_probe_sync_duration_seconds
//
//	  Wall-clock time spent inside ProbeSync, including the parallel
//	  fan-out + gateway round. Observed at every outcome.
//
// Counter
//
//	llmgw_node_probe_sync_inflight_waiters
//
//	  Gauge of how many request goroutines are currently waiting for an
//	  in-flight background probe to finish (dedup reuse path).
package bg

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	nodeProbeSyncTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llmgw_node_probe_sync_total",
			Help: "Outcomes of synchronous no-candidate probes triggered from the request hot path.",
		},
		[]string{"outcome"},
	)

	nodeProbeSyncDuration = promauto.NewHistogram(prometheus.HistogramOpts{
		Name:    "llmgw_node_probe_sync_duration_seconds",
		Help:    "Wall-clock duration of ProbeSync invocations from the request hot path.",
		Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 3, 5, 8, 15},
	})

	nodeProbeSyncInflightWaiters = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "llmgw_node_probe_sync_inflight_waiters",
		Help: "Number of request goroutines currently blocked on an in-flight background probe (dedup reuse).",
	})

	// 2026-12-21: healthy-key reconciler repairs. A non-zero increase means a
	// DB-verified healthy (tenant, credential, model) pair had a missing or
	// unavailable URSM v2 node key (TTL expiry, Redis turbulence). Normal steady
	// state is zero; alerting on any repair surfaces the alignment gap before
	// a user request pays the first-hop sync-probe stall.
	ursmHealthyKeyRepairedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "llmgw_ursm_healthy_key_repaired_total",
		Help: "Total URSM v2 node keys repaired by the healthy-key reconciler for DB-verified healthy pairs.",
	})

	// R57 §三.2: ProbeConfirm direct pings now share the per-credential ≤2
	// gate with ProbeSync. This counter fires when a ping was skipped
	// because no slot freed up within nodeProbeConfirmSlotWait — the
	// confirm fails OPEN (no degrade) in that case, so sustained non-zero
	// rates mean per-cred probe capacity is undersized for confirm traffic.
	nodeProbeConfirmSlotStarved = promauto.NewCounter(prometheus.CounterOpts{
		Name: "llmgw_node_probe_confirm_slot_starved_total",
		Help: "ProbeConfirm pings skipped on per-credential slot starvation (fail-open, no degrade applied).",
	})

	// 2026-09-03 P1.3: ProbeQueue submission observability.
	//
	// The node_probe submission path (bg/node_probe.go::submitViaQueueSource)
	// now retries bounded (default 3 attempts) with backoff and persists
	// the final error into node_probe_state. These metrics let operators
	// tell apart:
	//   - outcome=success   — task inserted into credential_probe_queue
	//   - outcome=duplicate — peer or earlier attempt already enqueued
	//                          the same dedup_key (normal, not a failure)
	//   - outcome=skipped_ineligible / skipped_out_of_scope — deterministic
	//                          gate rejection (2026-09-05 noise-reduction):
	//                          logged once at Info, never retried,
	//                          node_probe_state left untouched (disabled
	//                          credential/provider is config state, not a
	//                          queue_submit_failed infrastructure failure)
	//   - outcome=failed    — all retries exhausted on a transient error;
	//                          row of node_probe_state now carries
	//                          last_err_code=queue_submit_failed
	//
	// Operators should alert on sustained rate(failed) > 0 because that
	// means the durable probe queue is not draining requests that came
	// from real failures (credential_recovery cannot recover what never
	// reached the queue).
	//
	// source values: request_failure (Submit path) | periodic (pump path).
	nodeProbeQueueSubmissionTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llmgw_node_probe_queue_submission_total",
			Help: "Outcomes of ProbeQueue.Enqueue from the node_probe submission path, by source and outcome.",
		},
		[]string{"source", "outcome"},
	)

	nodeProbeQueueSubmissionRetriesTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llmgw_node_probe_queue_submission_retries_total",
			Help: "Retry attempts (attempts > 1) issued by submitViaQueueSource.",
		},
		[]string{"source"},
	)

	nodeProbeQueueSubmissionDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "llmgw_node_probe_queue_submission_duration_seconds",
			Help:    "Wall-clock duration of submitViaQueueSource including all retry attempts.",
			Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5},
		},
		[]string{"source", "outcome"},
	)

	// 2026-09-25 P0-2 (docs/03-design/perf-2026-09-25-probe-cost-optimization.md
	// §5 改动 2): pair-level skip counter for request_failure triggers.
	// submitViaQueue consults node_probe_state.next_retry_at before enqueueing;
	// when the pair is already in failure-recovery with a fresh schedule
	// (within probe.request_failure_min_gap_seconds), the trigger is skipped to
	// prevent the persistent 429/5xx storm from enqueuing one probe per
	// business failure. A sustained non-zero rate paired with
	// node_probe_queue_submission_total{source="request_failure"} plateaus
	// means the upstream is rate-limiting and the skip is doing its job.
	nodeProbeRequestFailureSkipTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "llmgw_node_probe_request_failure_skip_total",
		Help: "request_failure triggers skipped because the (credential, model) pair is already in failure-recovery with a fresh schedule (probe.request_failure_min_gap_seconds).",
	})

	// 2026-08-29 P2: Hot table promote metrics for monitoring partition migration health.
	//
	// hotTablePromoteFailuresTotal counts promote failures by table label.
	// A rate() > 0 means hot table data is accumulating and not being
	// drained into monthly partitions, which will degrade query performance.
	// Operators should alert on sustained failures (e.g., rate(5m) > 0).
	//
	// Label "table" is the human-readable hot table name from promoteSpecs(),
	// e.g. "_request_logs_hot", "session_bodies_hot", etc.
	hotTablePromoteFailuresTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llm_gateway_hot_table_promote_failures_total",
			Help: "Hot table promote failures by table (label = hot table name from promoteSpecs)",
		},
		[]string{"table"},
	)

	// hotTablePromoteBatchesTotal counts successful promote batches by table.
	// Useful for monitoring promote throughput and comparing against failures.
	hotTablePromoteBatchesTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llm_gateway_hot_table_promote_batches_total",
			Help: "Successful hot table promote batches by table",
		},
		[]string{"table"},
	)

	// hotTablePromoteRowsTotal counts total rows promoted by table.
	// Tracks the volume of data being moved from hot to partition tables.
	hotTablePromoteRowsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llm_gateway_hot_table_promote_rows_total",
			Help: "Total rows promoted from hot to partition tables",
		},
		[]string{"table"},
	)

	// hotTablePromoteDurationSeconds observes promote batch duration by table.
	// High durations may indicate database load or large backlog.
	hotTablePromoteDurationSeconds = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "llm_gateway_hot_table_promote_duration_seconds",
			Help:    "Hot table promote batch duration by table",
			Buckets: []float64{0.1, 0.5, 1, 2, 5, 10, 30, 60},
		},
		[]string{"table"},
	)

	// hotTablePromoteSkippedTotal counts promote attempts skipped due to
	// advisory lock contention (peer gateway holding the lock).
	hotTablePromoteSkippedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llm_gateway_hot_table_promote_skipped_total",
			Help: "Hot table promote attempts skipped due to advisory lock contention",
		},
		[]string{"table"},
	)

	// 2026-10-11（runbook §10.106.29）：analyze 整趟耗时直方图。
	//
	// 为什么补这个指标：promote 路径有 hotTablePromoteDurationSeconds，
	// analyze 路径此前**一个耗时指标都没有**，日志也只记 "tables" 不记耗时
	//（partition_manager.go 里维护者自己写了「历史读数无法回溯 ⇒ 需 2s 采样
	// pg_stat_activity 判定」）。结果是这条每小时做几十秒到上百秒数据库工作、
	// 且受 Go 侧 10min 预算与 SET LOCAL statement_timeout='10min' 双重约束
	// 的路径**无法判断是否正在逼近预算**。
	//
	// 桶按实测口径选：838 落地后单趟基线 51.3s（runbook §10.107.6），
	// 2026-10-11 观测到单趟均 154s，故上界一路铺到 600s（Go 预算）。
	// 不加 label —— 这是整趟粒度的单一序列，label 只会带来基数而无信息。
	analyzeStatsDurationSeconds = promauto.NewHistogram(
		prometheus.HistogramOpts{
			Name:    "llm_gateway_analyze_stats_duration_seconds",
			Help:    "Duration of one analyze_llm_gateway_table_stats pass (whole-pass granularity, only recorded when the throttle slot was actually claimed)",
			Buckets: []float64{5, 15, 30, 60, 90, 120, 180, 300, 600},
		},
	)

	// 2026-08-31 (P2-8 audit-data-closure): per-table gauge tracking how
	// many consecutive promote cycles have been skipped because the
	// advisory lock is held. A persistently positive value indicates a
	// zombie lock — the peer gateway that held the lock has crashed
	// without releasing it. Operators should alert when this gauge stays
	// > 0 for longer than the promoteInterval itself.
	hotTablePromoteZombieLockStreak = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "llm_gateway_hot_table_promote_zombie_lock_streak",
			Help: "Consecutive promote cycles skipped because the advisory lock was held. Resets to 0 when a cycle successfully acquires the lock.",
		},
		[]string{"table"},
	)
	// R47（存储演进批，R46 §五#8）：per-table hot 剩余行数 gauge——promote
	// 排水结束后的水位。持续高于「批量×周期」即排水速度跟不上写入，
	// 是 hot 表 8h 不变式承压的前瞻信号。
	hotTableBacklogRows = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "llm_gateway_hot_table_backlog_rows",
			Help: "Rows remaining in the hot table after each promote drain cycle. Persistently high values mean promote throughput lags write throughput.",
		},
		[]string{"table"},
	)
	// D8-d（审计 §9.152 / §9.153）：`*_default` 分区里的残留行数。
	//
	// 只覆盖「父表另有时间分区」的那一类（默认分区落行 ⇒ 必然存在一个本该有
	// 专属月/日分区的范围）。父表只有 default 一个分区时（stats_event_inbox、
	// system_probe_runs）default 是设计上的唯一落点，不算残留，因此不纳入。
	//
	// 为什么需要它：写进 `*_default` 的行不会被任何 promote 路径搬走
	//（promote_* 搬的是 `*_hot` 表），而补建该月分区会撞上
	// `ERROR: updated partition constraint for default partition ... would be
	// violated by some row` 且不自愈 ⇒ 一行残留即永久卡死该月分区。
	// 该 gauge 是这条自锁唯一的发现手段。
	partitionDefaultResidueRows = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "llm_gateway_partition_default_residue_rows",
			Help: "Rows stranded in a *_default partition whose parent table also has dedicated time partitions. Any value > 0 means the matching monthly/daily partition can no longer be created (self-locking); -1 means the count query failed.",
		},
		[]string{"table"},
	)
	// R48（§五#3 存储演进二批）：oldest-row-age gauge——每张 hot 表内最旧一行
	// 距今的秒数（EXTRACT(EPOCH FROM (now() - MIN(<ts_col>)))）。0 = 表为空。
	// 与 backlog_rows 互补：backlog 看"剩多少"，oldest 看"最旧多久"——
	// 两者一起定位 promote 是否滞后（高 backlog + 大 age = 写入速度跑赢排水）。
	// 观测窗口足够长（sessions 族 TTL 一周）即可裁决 sessions/session_turns/
	// session_bodies 是否纳入 stateTableTTLSpecs 的 enabled 开关。
	hotTableOldestRowAgeSeconds = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "llm_gateway_hot_table_oldest_row_age_seconds",
			Help: "Seconds since the oldest row currently in the hot table. 0 when the table is empty. Persistently large values mean write throughput outpaces promote drain — pair with backlog_rows to confirm.",
		},
		[]string{"table"},
	)

	// R73 审计 N2 收口（R72 §三遗留）：session_turn_logs 聚合积压三件套。
	// pending 行 = expires_at > NOW()（聚合器只消费未过期行，过期未聚合即
	// 永久丢失——这组 gauge 就是「丢失风险」的前瞻水位）。命名沿用 R47/R48
	// hot 表配对惯例：rows 看"剩多少"、pending_sessions 看影响多少会话、
	// oldest_age 看"最旧多久"（高 rows + 大 age = 聚合器跟不上写入或停摆；
	// 全零 = 聚合链路健康）。刷新挂在 runCleanup 的 1h tick（见
	// refreshTurnLogsBacklogGauge）。
	sessionTurnLogsBacklogRows = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "llm_gateway_session_turn_logs_backlog_rows",
		Help: "session_turn_logs rows awaiting aggregation (expires_at > NOW()). Growth means the turn-logs aggregator is falling behind or down; expired-but-unaggregated rows are lost at expiry.",
	})
	sessionTurnLogsBacklogPendingSessions = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "llm_gateway_session_turn_logs_backlog_pending_sessions",
		Help: "Distinct (tenant_id, session_id) pairs with unaggregated session_turn_logs rows. Blast-radius companion to backlog_rows.",
	})
	sessionTurnLogsBacklogOldestAgeSeconds = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "llm_gateway_session_turn_logs_backlog_oldest_age_seconds",
		Help: "Seconds since the oldest unaggregated session_turn_logs row (expires_at > NOW()). 0 when no backlog. Large values with rows>0 mean the aggregator is stalled and the oldest rows are nearest to silent expiry.",
	})

	// metricWorkerRestarts (R53, R51-F13) — self-healing restarts of bg
	// workers after a runFn panic (BaseWorker supervise loop). Label
	// "worker" is the compile-time literal worker name (closed set, ~25
	// values). A sustained rate > 0 on one worker means that worker hits a
	// recurring panic and needs a real fix, not just the backoff.
	metricWorkerRestarts = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llm_gateway_bg_worker_restarts_total",
			Help: "Self-healing restarts of a bg worker after a runFn panic (BaseWorker supervise loop).",
		},
		[]string{"worker"},
	)

	// metricGoroutinePanics (三十七轮审计 §三#5, 2026-09-30) — panics contained
	// by bg.Go/GoArg (one-shot or handshake-bearing goroutines that must not
	// restart). Label "name" is the compile-time literal spawn name. A rate > 0
	// means the contained goroutine died and its function is degraded until
	// process restart — alert, then fix the panic cause.
	metricGoroutinePanics = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llm_gateway_bg_goroutine_panics_total",
			Help: "Panics contained by bg.Go/GoArg (no restart; goroutine is dead until process restart).",
		},
		[]string{"name"},
	)
)

// recordPromoteFailure increments the failure counter for a table.
func recordPromoteFailure(table string) {
	hotTablePromoteFailuresTotal.WithLabelValues(table).Inc()
}

// recordPromoteBatch increments the batch counter and records row count.
func recordPromoteBatch(table string, rows int64) {
	hotTablePromoteBatchesTotal.WithLabelValues(table).Inc()
	hotTablePromoteRowsTotal.WithLabelValues(table).Add(float64(rows))
}

// recordPromoteDuration observes the duration of a promote batch.
func recordPromoteDuration(table string, seconds float64) {
	hotTablePromoteDurationSeconds.WithLabelValues(table).Observe(seconds)
}

// recordPromoteSkipped increments the skipped counter.
func recordPromoteSkipped(table string) {
	hotTablePromoteSkippedTotal.WithLabelValues(table).Inc()
}

// recordAnalyzeDuration observes one whole analyze pass.
//
// Only called when the throttle slot was actually claimed — the skip path
// rolls back before reaching the analyze call, so this series counts real
// passes and not "ticked but skipped" ticks. Keep it that way: mixing the two
// is exactly the mistake that made the log's tables-only line unreadable.
func recordAnalyzeDuration(seconds float64) {
	analyzeStatsDurationSeconds.Observe(seconds)
}

// recordHotTableBacklog sets the post-drain hot table row count (R47).
func recordHotTableBacklog(table string, rows int64) {
	hotTableBacklogRows.WithLabelValues(table).Set(float64(rows))
}

// recordPartitionDefaultResidue sets the row count stranded in a `*_default`
// partition (D8-d). rows < 0 means the count query failed — the gauge keeps a
// -1 sentinel so "could not measure" is never rendered as "empty and healthy".
func recordPartitionDefaultResidue(table string, rows int64) {
	partitionDefaultResidueRows.WithLabelValues(table).Set(float64(rows))
}

// recordHotTableOldestRowAge sets the oldest-row age in seconds (R48 §五#3).
// ageSeconds < 0 表示表为空或查询失败（保持 last value + Warn）。
func recordHotTableOldestRowAge(table string, ageSeconds float64) {
	hotTableOldestRowAgeSeconds.WithLabelValues(table).Set(ageSeconds)
}

// hotTableTSColumn returns the timestamp column name for a hot-table label.
// Defaults to "ts" (canonical for most hot tables in this repo); overrides
// only for tables whose schema is known to use a different column.
//
// R48 §五#3：观测 sessions 族 TTL 裁决前置——需要知道每张表的最旧
// 行落在哪一列。本映射必须与 sql/migrations 中对应表的 CREATE 保持一致，
// 添加新 hot 表时必须同步更新此处。
// R51 (2026-09-21)：移除 harness_hot / session_audit_logs_hot /
// probe_feedback_hot 三条映射——仓库中无这三张表的建表/写入路径（幽灵表），
// 留在白名单里只会让本映射与实际 CREATE 的"必须一致"契约失真。
//
// 2026-09-23 252 PG SQL 日志审计轮：R48 初版映射 10/20 张表与真库不符
// （session_turns/session_bodies/auto_route/candidate_failure_logs 写成
// created_at 实为 ts；request_wal/credit_ledger/tool_usage_stats/handoff_logs
// 走默认 ts 实为 created_at；credential_model_index_hot 实为 bucket；
// supplier_errors_hot 实为 occurred_at），oldest-age gauge 每 promote 周期
// 固定产生 10 条 42703（252 快照 74min 实证），gauge 对这些表从未工作。
// 本映射逐表对照 252 真库 information_schema 重写；真库回归钉在
// hot_ts_column_realdb_test.go（TEST_DATABASE_URL 门控）。
func hotTableTSColumn(label string) string {
	switch label {
	case "request_wal_hot", "credit_ledger", "tool_usage_stats",
		"handoff_logs_hot", "session_memora_hot", "session_censors_hot",
		"session_tools_hot", "session_module_executions_hot",
		"dashboard_access_events_hot", "session_last_requests":
		return "created_at"
	case "credential_model_index_hot":
		// 时间列是 bucket TIMESTAMPTZ（索引刷新的 5min 桶），无 ts/created_at。
		return "bucket"
	case "supplier_errors_hot":
		// V371 建表，时间列 occurred_at。
		return "occurred_at"
	default:
		return "ts"
	}
}

// incPromoteZombieLockStreak (2026-08-31, P2-8) bumps the per-table
// zombie-lock streak counter. Called from partition_manager whenever a
// promote cycle failed to acquire the advisory lock.
func incPromoteZombieLockStreak(table string) {
	hotTablePromoteZombieLockStreak.WithLabelValues(table).Inc()
}

// resetPromoteZombieLockStreak (2026-08-31, P2-8) zeroes the per-table
// streak counter. Called from partition_manager whenever a promote cycle
// successfully acquires the advisory lock, so the gauge reflects
// consecutive-skipped cycles (not lifetime skipped).
func resetPromoteZombieLockStreak(table string) {
	hotTablePromoteZombieLockStreak.WithLabelValues(table).Set(0)
}

// 2026-09-01 P1-B: Materialized view refresh metrics for observability
// of the routing analytics MV refresh cycle (bg/materialized_view_refresher.go).
//
// Label "view" is a closed enum: routing_analytics_7d | routing_audit_summary_7d
// (the two views created by migration 632) | session_client_stats |
// session_client_task_matrix | session_task_stats (migration 357) |
// tuning_signals_5m | tuning_signals_daily (P7.5, added 2026-10-20).
// No high-cardinality dimensions.
//
// ⚠ 2026-10-20 补登：tuning 侧此前**不在闭集里** ⇒ tuning 刷新完全
// 没有指标，协调效果也无尺子（R51 96h 轮）。那一轮把两个 tuning 视图
// 纳入本族，并给 tuning refresher 补上跨实例协调
// （见 bg/tuning_view_refresher.go 文件头）。
var (
	// mvRefreshTotal counts refresh attempts by view and outcome.
	// outcome values: success | failed | skipped_no_lock | skipped_follower | skipped_missing_view
	mvRefreshTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "gateway_mv_refresh_total",
			Help: "Materialized view refresh attempts by view and outcome.",
		},
		[]string{"view", "outcome"},
	)

	// mvRefreshDurationSeconds observes the wall-clock time per refresh.
	// Only observed when outcome=success (failed/skipped refreshes either
	// error out early or skip the DB entirely, so their duration is not
	// meaningful for capacity planning).
	mvRefreshDurationSeconds = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "gateway_mv_refresh_duration_seconds",
			Help:    "Materialized view refresh duration (REFRESH CONCURRENTLY wall time).",
			Buckets: []float64{0.5, 1, 2, 5, 10, 20, 30, 60, 120, 300},
		},
		[]string{"view"},
	)

	// mvRefreshLastSuccessUnix is the unix timestamp of the last successful
	// refresh per view. Paired with time() in Prometheus rules to alert on
	// staleness (e.g., no refresh in >20 minutes = 2 missed cycles).
	mvRefreshLastSuccessUnix = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "gateway_mv_refresh_last_success_unix",
			Help: "Unix timestamp of the last successful materialized view refresh.",
		},
		[]string{"view"},
	)

	// mvRefreshCoordinationResult counts how the cross-instance coordination
	// resolved for each refresh cycle: redis_leader (won Redis token),
	// redis_follower (lost Redis race), redis_fallback (Redis unavailable,
	// used Postgres advisory lock), postgres_lock_held (Postgres advisory
	// lock was already taken by peer), postgres_lock_acquired (Postgres
	// advisory lock successfully acquired).
	mvRefreshCoordinationResult = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "gateway_mv_refresh_coordination_result_total",
			Help: "Cross-instance coordination result for MV refresh cycles.",
		},
		[]string{"result"},
	)

	// P1-D (audit 2026-10-28 §4): node_probe_state mirror write
	// observability. A mirror write failure is the ONE observable point on
	// the "退避阶梯被架空" chain (R149): when the failure UPDATE does not
	// land, next_retry_at stops advancing and the pump re-fires the pair
	// every 45~60s instead of honoring the 5min/6h ladder. Historically this
	// failure was a Warn-only log ("WARN 不是告警" — ursm_persist_alert.go's
	// 701-failure/62h lesson), so these counters turn it into a rateable
	// signal; nodeProbeMirrorWriteFailureStreak feeds the sustained-outage
	// log wording.
	nodeProbeMirrorWriteRetriesTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "llmgw_node_probe_mirror_write_retry_total",
		Help: "Immediate in-cycle retries of a failed node_probe_state mirror write (success-reset or failure-backoff UPDATE).",
	})
	nodeProbeMirrorWriteFailuresTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "llmgw_node_probe_mirror_write_failed_total",
		Help: "node_probe_state mirror writes that failed even after the bounded immediate retry (backoff ladder left unadvanced for these pairs).",
	}, []string{"branch"}) // branch: success|failure
	nodeProbeMirrorWriteFailureStreak = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "llmgw_node_probe_mirror_write_failure_streak",
		Help: "Consecutive node_probe_state mirror write failures (any branch); 0 on the first success.",
	})
)

// recordMVRefreshSuccess records a successful MV refresh with its duration.
func recordMVRefreshSuccess(view string, durationSeconds float64) {
	mvRefreshTotal.WithLabelValues(view, "success").Inc()
	mvRefreshDurationSeconds.WithLabelValues(view).Observe(durationSeconds)
	mvRefreshLastSuccessUnix.WithLabelValues(view).Set(float64(time.Now().Unix()))
}

// recordMVRefreshFailure records a failed MV refresh attempt.
func recordMVRefreshFailure(view string) {
	mvRefreshTotal.WithLabelValues(view, "failed").Inc()
}

// recordMVRefreshSkipped records a skipped refresh with a reason.
// reason should be one of: skipped_no_lock | skipped_follower | skipped_missing_view
func recordMVRefreshSkipped(view, reason string) {
	mvRefreshTotal.WithLabelValues(view, reason).Inc()
}

// recordMVCoordination records the coordination outcome for a refresh cycle.
func recordMVCoordination(result string) {
	mvRefreshCoordinationResult.WithLabelValues(result).Inc()
}
