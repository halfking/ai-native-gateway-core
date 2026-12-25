package bg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const ProbeQueueTTL = 5 * time.Minute

// ErrProbeLeaseLost means the task was reclaimed or its lease expired before
// this worker wrote its result. Callers must not retry Complete with the stale
// task because a newer owner may already have recorded a result.
var ErrProbeLeaseLost = errors.New("probe queue lease lost")
var ErrProbeOutOfScope = errors.New("probe queue task is outside strict canary scope")
var ErrProbeAutomaticIneligible = errors.New("automatic probe task is not eligible")

// ErrProbeNotNecessary signals that the self-check necessity gate decided the
// probe no longer needs to run (需求: 自检必要性检查). The probe was skipped
// BEFORE execution and its queue row + node_probe_state mirror were already
// removed by the skip path, so callers must not Complete/re-arm the task —
// the row is gone and a newer owner may not exist at all.
var ErrProbeNotNecessary = errors.New("probe queue task is not necessary")

// ProbeScope is implemented by URSM v2 Manager. Keeping this tiny interface
// avoids coupling the durable queue to the URSM package's concrete type.
type ProbeScope interface {
	AllowsIdentity(tenant string, credentialID int, rawModel string) bool
}

type ProbeQueueStatus string

const (
	ProbeQueueReady     ProbeQueueStatus = "ready"
	ProbeQueueRunning   ProbeQueueStatus = "running"
	ProbeQueueSuccess   ProbeQueueStatus = "success"
	ProbeQueueFailed    ProbeQueueStatus = "failed"
	ProbeQueueExpired   ProbeQueueStatus = "expired"
	ProbeQueueCancelled ProbeQueueStatus = "cancelled"
)

type ProbeQueueTask struct {
	ID           int64
	CredentialID int64
	// Automatic distinguishes scheduler/system-generated work from an explicit
	// operator request. Eligibility gates apply only to automatic tasks so
	// manual self-checks remain available for diagnosis and recovery.
	Automatic    bool
	ProviderID   int64
	TenantID     string
	Canonical    string
	RawModel     string
	Outbound     string
	Command      string
	Mode         string
	Priority     int16
	ReasonCode   string
	ReasonDetail string
	Attempt      int
	MaxAttempts  int
	NextRunAt    time.Time
	LeaseUntil   *time.Time
	LeaseToken   string
	Source       string
	SourceEvent  string
	ParentReqID  string
	DedupKey     string
	ExpiresAt    time.Time
}

type ProbeQueueResult struct {
	ID           int64
	Status       ProbeQueueStatus
	ReasonCode   string
	ReasonDetail string
	HTTPStatus   int
	LatencyMs    int
	BodyPreview  string
	NextRunAt    *time.Time
	LeaseUntil   *time.Time
	FinishedAt   *time.Time
}

// ProbeTaskDetailSink is the enriched (OBS-BE5, 25 号 §6) self-check SSE sink.
// bg.ProbeStreamEvent cannot grow fields without touching
// active_probe_emitter.go (owned by another workstream), so the richer
// transition — origin (scheduled|error|manual) and next_retry_at (智能回退
// 下一跳) — travels through this separate structural interface instead.
// *admin.ProbeSSEHub implements PublishProbeTransition directly; main.go wires
// the concrete hub via SetProbeTaskDetailSink. When set, the queue prefers
// this sink for its own lifecycle transitions so each transition is emitted
// exactly once.
type ProbeTaskDetailSink interface {
	PublishProbeTransition(t ProbeTaskTransition)
}

// ProbeTaskTransition is the enriched probe-lifecycle transition carried to
// the 自检 tab SSE stream. All fields map 1:1 onto the admin-side
// ProbeStreamTask; NextRetryAtMs is unix milliseconds (0 = unset/none).
type ProbeTaskTransition struct {
	ID            string // stable lifecycle id (dedup_key based)
	TaskType      string // node_probe | integrity_verify | selfcheck
	Source        string // request_failure | no_candidates | admin | planner ...
	Status        string // pending | in-flight | ok | fail
	CredentialID  int64
	ProviderID    int64
	ProviderName  string // 供应商显示名（2026-08-20 自检 tab 供应商+凭据）
	ProviderCode  string
	RawModel      string
	Attempt       int
	Origin        string // scheduled | error | manual
	Reason        string
	NextRetryAtMs int64 // backoff next hop, 0 = none
	TimestampMs   int64
}

// probeQueueOriginFromSource maps a queue source onto the tri-state display
// origin badge (26 号 §4: origin scheduled/error/manual). Error-triggered
// probes are "error"; admin-created tasks are "manual"; everything else
// (integrity planner, periodic, watchdog) is "scheduled".
func probeQueueOriginFromSource(source string) string {
	switch source {
	case "request_failure", "no_candidates":
		return "error"
	case "admin":
		return "manual"
	default:
		return "scheduled"
	}
}

type ProbeQueue struct {
	db *pgxpool.Pool
	// probeSink (2026-08-11) mirrors enqueue (pending) and claim (in-flight)
	// transitions to the self-check SSE stream. Optional — nil is a no-op.
	probeSink ProbeEventSink
	// detailSink (2026-08-15, OBS-BE5) is the enriched transition sink. When
	// set it takes precedence over probeSink for the queue's own transitions
	// so origin/next_retry_at reach the dashboard without double-emitting.
	detailSink ProbeTaskDetailSink
	scope      ProbeScope
	// providerNameCache (2026-08-20) lets publishProbeTask / publishRearmTransition
	// attach a 供应商 display name to SSE transitions without per-event DB hits.
	// Lazy-loaded, 5-min TTL, never errors out (a cache miss returns empty
	// strings — the dashboard already tolerates a missing provider name).
	providerNameMu      sync.RWMutex
	providerNameCache   map[int64]providerNameEntry
	providerNameExpires time.Time
}

type providerNameEntry struct {
	name string
	code string
}

const providerNameCacheTTL = 5 * time.Minute

func NewProbeQueue(db *pgxpool.Pool) *ProbeQueue {
	return &ProbeQueue{db: db, providerNameCache: map[int64]providerNameEntry{}}
}

// SetProbeSink wires the self-check SSE sink for the durable integrity-probe
// queue lifecycle. Terminal completed/failed is emitted by the
// ProbeQueueWorker's ActiveProbeEmitter; this sink covers enqueue + claim.
func (q *ProbeQueue) SetProbeSink(sink ProbeEventSink) {
	if q != nil {
		q.probeSink = sink
	}
}

// SetProbeTaskDetailSink wires the enriched transition sink (OBS-BE5). When
// set, the queue's own enqueue/claim/re-arm transitions are published through
// it (carrying origin + next_retry_at) instead of the legacy probeSink, so
// each transition is emitted exactly once. Nil (or unset) keeps the legacy
// behaviour. Safe on a nil queue.
func (q *ProbeQueue) SetProbeTaskDetailSink(sink ProbeTaskDetailSink) {
	if q != nil {
		q.detailSink = sink
	}
}

// SetScope installs the strict-canary identity gate for all future enqueues.
func (q *ProbeQueue) SetScope(scope ProbeScope) {
	if q != nil {
		q.scope = scope
	}
}

// lookupProviderName returns the cached display name/code for a provider_id.
// Cache miss or DB failure → empty strings (the dashboard tolerates a missing
// provider name; per-event DB hits would be wasteful given the publish path
// runs on every claim/complete).
//
// The cache is keyed by provider_id (BIGINT PK in the canonical providers
// schema — sql/schema/01-schema.sql) and is refreshed on a 5-minute TTL.
// provider_id is stored as BIGINT in credential_probe_queue — same type, no
// coercion required.
//
// Fallback chain mirrors live_stream_sse.go providerCodeForCredential
// (`NULLIF(display_name) → NULLIF(catalog_code) → NULLIF(code)`); omitting
// catalog_code silently regresses any row whose display_name is empty but
// catalog_code is populated (the canonical "未知供应商" guard).
func (q *ProbeQueue) lookupProviderName(providerID int64) (string, string) {
	if q == nil || providerID == 0 {
		return "", ""
	}
	q.providerNameMu.RLock()
	cacheHit := false
	var entry providerNameEntry
	if q.providerNameCache != nil && time.Now().Before(q.providerNameExpires) {
		if e, ok := q.providerNameCache[providerID]; ok {
			entry = e
			cacheHit = true
		}
	}
	q.providerNameMu.RUnlock()
	if cacheHit {
		return entry.name, entry.code
	}
	if q.db == nil {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	var name, code string
	err := q.db.QueryRow(ctx,
		`SELECT COALESCE(NULLIF(display_name, ''), NULLIF(catalog_code, ''), NULLIF(code, ''), ''),
		        COALESCE(NULLIF(catalog_code, ''), NULLIF(code, ''), '')
		 FROM providers WHERE id = $1`, providerID).Scan(&name, &code)
	if err != nil {
		// Cache miss is not fatal — just log at debug so we don't spam logs on
		// every publish for an unresolved provider (e.g. id removed mid-run).
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Debug("probe queue: provider name lookup failed", "provider_id", providerID, "error", err)
		}
		return "", ""
	}
	q.providerNameMu.Lock()
	q.providerNameCache[providerID] = providerNameEntry{name: name, code: code}
	q.providerNameExpires = time.Now().Add(providerNameCacheTTL)
	q.providerNameMu.Unlock()
	return name, code
}

// publishProbeTask is the shared hook for the durable queue's lifecycle events.
// Best-effort: a nil sink or a publish error never blocks the enqueue/claim.
//
// The task ID uses the dedup_key so the lifecycle (enqueue → claim → terminal)
// collapses into one SSE tile. dedup_key is the natural stable identifier:
// it is set at enqueue time, preserved across retries, and is what Enqueue's
// ON CONFLICT clause uses to recognise a duplicate.
//
// When the enriched detailSink is wired (OBS-BE5) the transition is published
// through it instead — same envelope plus origin + next_retry_at — so the
// 自检 tab can badge scheduled/error/manual and show the backoff next hop
// without double-emitting the event.
func (q *ProbeQueue) publishProbeTask(task ProbeQueueTask, status string) {
	if q == nil {
		return
	}
	providerName, providerCode := q.lookupProviderName(task.ProviderID)
	if q.detailSink != nil {
		q.detailSink.PublishProbeTransition(ProbeTaskTransition{
			ID:            probeQueueLifecycleID(task),
			TaskType:      probeQueueTaskType(task.Command),
			Source:        task.Source,
			Status:        status,
			CredentialID:  task.CredentialID,
			ProviderID:    task.ProviderID,
			ProviderName:  providerName,
			ProviderCode:  providerCode,
			RawModel:      task.RawModel,
			Attempt:       task.Attempt,
			Origin:        probeQueueOriginFromSource(task.Source),
			Reason:        task.Source,
			NextRetryAtMs: probeQueueNextRetryMs(nilIfZero(task.NextRunAt)),
			TimestampMs:   time.Now().UnixMilli(),
		})
		return
	}
	if q.probeSink == nil {
		return
	}
	id := task.DedupKey
	if id == "" {
		id = fmt.Sprintf("integrity:%d", task.ID)
	}
	taskType := task.Command
	if taskType == "" {
		taskType = "integrity_verify"
	}
	q.probeSink.PublishProbeEvent(ProbeStreamEvent{
		ID:           id,
		TaskType:     taskType,
		Source:       task.Source,
		Status:       status,
		CredentialID: task.CredentialID,
		ProviderID:   task.ProviderID,
		ProviderCode: providerCode,
		ProviderName: providerName,
		RawModel:     task.RawModel,
		Attempt:      task.Attempt,
		Reason:       task.Source,
		Scheduled:    task.Source != "request_failure" && task.Source != "no_candidates",
		TimestampMs:  time.Now().UnixMilli(),
	})
}

// publishRearmTransition emits the "failed this attempt, re-armed for the
// next backoff hop" transition (OBS-BE5, 25 号 §6.1 智能回退). There is no
// legacy equivalent — the old stream had no signal for the next retry time —
// so this only fires when the enriched sink is wired. Published after the
// Complete UPDATE succeeds (and only when the lease was still ours), so the
// dashboard never shows a backoff tile for a rolled-back completion.
func (q *ProbeQueue) publishRearmTransition(task ProbeQueueTask, nextRunAt *time.Time) {
	if q == nil || q.detailSink == nil {
		return
	}
	providerName, providerCode := q.lookupProviderName(task.ProviderID)
	q.detailSink.PublishProbeTransition(ProbeTaskTransition{
		ID:            probeQueueLifecycleID(task),
		TaskType:      probeQueueTaskType(task.Command),
		Source:        task.Source,
		Status:        "pending",
		CredentialID:  task.CredentialID,
		ProviderID:    task.ProviderID,
		ProviderName:  providerName,
		ProviderCode:  providerCode,
		RawModel:      task.RawModel,
		Attempt:       task.Attempt,
		Origin:        probeQueueOriginFromSource(task.Source),
		Reason:        task.Source,
		NextRetryAtMs: probeQueueNextRetryMs(nextRunAt),
		TimestampMs:   time.Now().UnixMilli(),
	})
}

// publishRemovedTransition emits the terminal transition for a task that the
// necessity gate skipped and hard-removed (2026-09-11 自检必要性检查). The
// queue row is gone, so without this event the 自检 tab tile would stay
// "in-flight" forever. SSE has no dedicated "skipped" tile — mirror Cancel's
// convention and render terminal-dismissed ("fail") with the skip reason.
func (q *ProbeQueue) publishRemovedTransition(task ProbeQueueTask, reason string) {
	if q == nil {
		return
	}
	providerName, providerCode := q.lookupProviderName(task.ProviderID)
	if q.detailSink != nil {
		q.detailSink.PublishProbeTransition(ProbeTaskTransition{
			ID:           probeQueueLifecycleID(task),
			TaskType:     probeQueueTaskType(task.Command),
			Source:       task.Source,
			Status:       "fail",
			CredentialID: task.CredentialID,
			ProviderID:   task.ProviderID,
			ProviderName: providerName,
			ProviderCode: providerCode,
			RawModel:     task.RawModel,
			Attempt:      task.Attempt,
			Origin:       probeQueueOriginFromSource(task.Source),
			Reason:       reason,
			TimestampMs:  time.Now().UnixMilli(),
		})
		return
	}
	if q.probeSink == nil {
		return
	}
	q.probeSink.PublishProbeEvent(ProbeStreamEvent{
		ID:           probeQueueLifecycleID(task),
		TaskType:     probeQueueTaskType(task.Command),
		Source:       task.Source,
		Status:       "fail",
		CredentialID: task.CredentialID,
		ProviderID:   task.ProviderID,
		ProviderName: providerName,
		ProviderCode: providerCode,
		RawModel:     task.RawModel,
		Attempt:      task.Attempt,
		Reason:       reason,
		TimestampMs:  time.Now().UnixMilli(),
	})
}

// probeQueueLifecycleID mirrors the legacy SSE id convention (dedup_key, or
// integrity:<id> fallback when the key is missing).
func probeQueueLifecycleID(task ProbeQueueTask) string {
	if task.DedupKey != "" {
		return task.DedupKey
	}
	return fmt.Sprintf("integrity:%d", task.ID)
}

// probeQueueTaskType defaults the SSE task_type badge.
func probeQueueTaskType(command string) string {
	if command == "" {
		return "integrity_verify"
	}
	return command
}

// probeQueueNextRetryMs converts a backoff next-run time to unix millis,
// returning 0 (unset) for nil/zero values.
func probeQueueNextRetryMs(t *time.Time) int64 {
	if t == nil || t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// pullForwardFutureReadyTaskSQL restores the dedup contract when a duplicate
// hit is sitting far beyond the queue TTL window: a ready row scheduled past
// now()+TTL cannot be claimed (Claim requires next_run_at <= now()), yet the
// partial unique index on dedup_key keeps turning every fresh Enqueue into
// inserted=false, so the pair is never probed again (2026-12-25 211 evidence:
// credential 99564 / __gwload_20261221__standard-beta, row id 8796705,
// next_run_at=2027-01-01 occupying the dedup key since 2026-12-23; the pump
// logged inserted:false every 60s and aced through R-10 all-down, leaving the
// credential permanently un-routable).
//
// The UPDATE pulls such a row forward to the submitted schedule and gives it a
// fresh TTL. A deliberate far-future pin is preserved: when the credential is
// still inside an active quota-exhaustion window with a future quota_recover_at
// (same guard as rearmCredentialFailuresSQL), quotaResetAlignedBackoff pinned
// the row on purpose and re-probing is wasted work.
//
// ★ 2026-12-25 收紧（部署后 211 实测）：初版以 TTL（5 分钟）为界，上线
// 几秒内就把凭据 62 的 glm-4-9b-chat / glm-asr 等 6 小时停泊行也拉回重探
// （连续失败 893/1240 次，http_400 模型不存在 / http_429 余额不足）⇒ 每
// 1~3 分钟一轮空打。合法非配额停泊最长是 modelNotServedRecheckInterval
// （6h），链尾 1h；因此只有排到 24h 之外的行才不可能属于任何活梯子/停泊。
// 仍处于未来配额用尽窗口的行另有守卫（同 rearmCredentialFailuresSQL）。
const probeQueuePullForwardHorizon = 24 * time.Hour

// Params: $1 dedup_key, $2 submitted next_run_at, $3 TTL interval, $4 horizon interval.
func pullForwardFutureReadyTaskSQL() string {
	return `
		UPDATE credential_probe_queue q
		SET next_run_at = LEAST(q.next_run_at, $2),
		    expires_at = GREATEST($2, now()) + $3::interval,
		    updated_at = now()
		WHERE q.dedup_key = $1
		  AND q.status = 'ready'
		  AND q.next_run_at > now() + $4::interval
		  AND NOT EXISTS (
		      SELECT 1 FROM credentials c
		      WHERE c.id = q.credential_id
		        AND c.quota_state IN ('periodic_exhausted', 'balance_exhausted', 'permanently_exhausted')
		        AND c.quota_recover_at IS NOT NULL
		        AND c.quota_recover_at > now()
		  )
		RETURNING q.id`
}

// Enqueue adds a task once for its active dedup key. A duplicate is a normal
// outcome: another source already owns the same probe within the TTL window.
func (q *ProbeQueue) Enqueue(ctx context.Context, task ProbeQueueTask) (int64, bool, error) {
	if q == nil || q.db == nil {
		return 0, false, fmt.Errorf("enqueue probe failed: database is unavailable (dedup_key=%s)", task.DedupKey)
	}
	if task.Automatic {
		eligible, err := q.automaticTaskEligible(ctx, task)
		if err != nil {
			return 0, false, err
		}
		if !eligible {
			return 0, false, fmt.Errorf("%w: credential_id=%d", ErrProbeAutomaticIneligible, task.CredentialID)
		}
		// ★ 2026-11-07 恢复复检豁免：periodic（泵——只挑错误证据行）与
		// credential_recovery（恢复事件验证探针——目标本就不可用）绕过本门。
		// 否则一个滚出用量窗口的失败对会被永久 skip：失败 → 无流量 → 出窗 →
		// 不能探 → 上游恢复了状态也永不更正（Catch-22）。见
		// probe_model_scope.go 文件头。
		if !automaticProbeSourceBypassesModelScope(task.Source) {
			inScope, scopeErr := q.automaticProbeModelInScope(ctx, task.RawModel)
			if scopeErr != nil {
				// ★ 2026-11-05 审计修：这道门**失败开放** —— 读失败时
				// automaticProbeModelInScope 已按「在范围内」返回 true，并把
				// 错误原样带回供此处记审计。**不要**在这里把 scopeErr 当拒绝：
				// 拒绝 = 把恢复探测挡在门外 = 与门的意图相反。
				slog.Warn("probe queue: model scope check failed, allowing automatic probe",
					"credential_id", task.CredentialID, "model", task.RawModel, "error", scopeErr)
			}
			if !inScope {
				return 0, false, fmt.Errorf("%w: model=%q", ErrProbeModelOutOfAutomaticScope, task.RawModel)
			}
		}
	}
	if task.TenantID == "" {
		task.TenantID = "default"
	}
	if q.scope != nil && !q.scope.AllowsIdentity(task.TenantID, int(task.CredentialID), task.RawModel) {
		return 0, false, fmt.Errorf("%w: tenant=%q credential_id=%d model=%q", ErrProbeOutOfScope, task.TenantID, task.CredentialID, task.RawModel)
	}
	if task.Mode == "" {
		task.Mode = "single"
	}
	if task.Source == "" {
		task.Source = "request_failure"
	}
	if task.MaxAttempts <= 0 {
		task.MaxAttempts = 1
	}
	if _, err := q.db.Exec(ctx, `
		UPDATE credential_probe_queue
		SET status='expired', updated_at=now()
		WHERE dedup_key=$1 AND status IN ('ready','running') AND expires_at <= now()`, task.DedupKey); err != nil {
		return 0, false, fmt.Errorf("enqueue probe failed: expire stale task: %w (dedup_key=%s)", err, task.DedupKey)
	}
	if task.NextRunAt.IsZero() {
		task.NextRunAt = time.Now()
	}
	var id int64
	err := q.db.QueryRow(ctx, `
			INSERT INTO credential_probe_queue (
				credential_id, provider_id, tenant_id, canonical_model, raw_model,
				outbound_model, probe_command, probe_mode, priority, reason_code,
				reason_detail, max_attempts, next_run_at, automatic, source,
				source_event_id, parent_request_id, dedup_key, expires_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,now()+$19)
			ON CONFLICT DO NOTHING
			RETURNING id`, task.CredentialID, task.ProviderID, task.TenantID,
		nilString(task.Canonical), task.RawModel, nilString(task.Outbound),
		task.Command, task.Mode, task.Priority, nilString(task.ReasonCode),
		nilString(task.ReasonDetail), task.MaxAttempts, task.NextRunAt, task.Automatic,
		task.Source, nilString(task.SourceEvent), nilString(task.ParentReqID), task.DedupKey,
		ProbeQueueTTL).Scan(&id)
	if err == pgx.ErrNoRows {
		// ★ 2026-12-25（R-LIVE 探测队列僵尸行根修）：dedup 命中 ≠「队列会在
		//   TTL 内执行」。若占住 dedup_key 的 ready 行被排到 TTL 窗口之后，
		//   Claim（next_run_at <= now()）永远取不走它，而每次 Enqueue 都返回
		//   duplicate（inserted=false），泵据此认为「队列已接管」并推进
		//   node_probe_state.next_retry_at ⇒ 该对永久不再探测（211 实测：
		//   credential 99564 / __gwload_20261221__standard-beta，行 id
		//   8796705，next_run_at=2027-01-01 占住 dedup_key 自 2026-12-23；
		//   泵每 60s 打一行 inserted:false 空转；R-10 全断后该凭据再不可
		//   路由）。这里把排到 24h 之外（超出任何合法停泊上界）的 ready 行
		//   拉回本次提交的排期，恢复「活跃 dedup 行在 TTL 内执行」的契约；
		//   6h 协议/模型停泊等正常停泊与仍处于未来配额用尽窗口的刻意钉住
		//   （与 rearmCredentialFailuresSQL 同款守卫）都不动。
		var pulledID int64
		pErr := q.db.QueryRow(ctx, pullForwardFutureReadyTaskSQL(), task.DedupKey,
			task.NextRunAt,
			fmt.Sprintf("%d seconds", int(ProbeQueueTTL.Seconds())),
			fmt.Sprintf("%d seconds", int(probeQueuePullForwardHorizon.Seconds()))).Scan(&pulledID)
		switch {
		case pErr == nil:
			slog.Info("probe queue: pulled forward future-scheduled duplicate task",
				"queue_id", pulledID, "credential_id", task.CredentialID,
				"model", task.RawModel, "source", task.Source,
				"next_run_at", task.NextRunAt)
		case !errors.Is(pErr, pgx.ErrNoRows):
			// 拉回是恢复性兜底：失败不得把本来正常的 duplicate 结果变成
			// 入队失败（那会让泵写 queue_submit_failed 覆盖真实错误证据）。
			slog.Warn("probe queue: pull forward future-scheduled duplicate failed",
				"credential_id", task.CredentialID, "model", task.RawModel,
				"dedup_key", task.DedupKey, "error", pErr)
		}
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("enqueue probe failed: %w (dedup_key=%s)", err, task.DedupKey)
	}
	// 2026-08-11: mirror the "task enqueued" transition so the 自检 tab shows
	// the pending integrity probe. Only fires on a real insert (dedup hits
	// return false above and skip this).
	task.ID = id
	q.publishProbeTask(task, "pending")
	return id, true, nil
}

// deferProbeTaskByIDSQL 把一条**因速率闸被挡下**的队列行推后一个窗口。
//
// ★★ 2026-12-21（L455／第 324 轮 · 探针速率闸续轮）★★
//
//	★ 为什么是「推后」而不是「置 failed」★
//
//	  置 failed = 判这个对「探过了、没成功」⇒ 它会**永久失去**
//	  credential_recovery 的重入机会 ⇒ 该凭据的绑定永远回不来
//	  （永久不可路由）。
//	  推后 = 「这一轮不探、下个窗口再来」⇒ **恢复语义不变**。
//
//	★ 为什么**不改 attempt** ★
//
//	  attempt 不变 ⇒ 该行不会因为「没探成」而往 attempt=5 走
//	  ⇒ ⇒ **直接掐断「attempt=5 无限自续」那条链**
//	  （211 实测：6h 窗口 attempt=5 占 99.5%）。
//	  ★ 若在这里把 attempt+1 ⇒ 挡一次就消耗一次预算
//	  ⇒ 反而把「被闸挡下」变成「更快地走到终态」⇒ 与本意相反。
//
//	★ 只动 running 行且带 lease_token 校验 ★
//
//	  —— 被闸挡下时该行是 **running**（已被 claim、持有 lease）
//	  —— 这里的 UPDATE 带 lease_token ⇒ 只推**自己持有**的那一行
//	  —— 不会误推别人（另一个副本）持有的行。
//
//	★ ★★ 为什么**不动 lease_token** ★★
//
//	  ProbeQueue.Complete 的 WHERE 是 `id=$1 AND status='running' AND lease_token=$N`
//	  ⇒ ★ 若这里把 lease_token 清成 NULL ⇒ 随后的 Complete 匹配 0 行
//	  ⇒ ⇒ ErrProbeLeaseLost ⇒ **每次被闸挡下都多一条「lease lost」噪音日志**
//	    （bg/probe_queue_worker.go#complete 会把它降级成 Info，不算错，但吵）。
//	  ⇒ ★ 保留 lease_token ⇒ 随后的 Complete **仍然匹配得上**
//	  ⇒ ⇒ 它把 status 写成 'ready'（我们给的 ReasonCode/NextRunAt）
//	  ⇒ ⇒ **一次写入就完成「推后 + 结算」两件事**，没有第二条写、没有竞态窗口。
//	  ★ 而 next_run_at / expires_at 已经被本 UPDATE 推到未来 ⇒
//	    Complete 里的 `expires_at=CASE WHEN $2='ready' THEN now()+$12::interval`
//	    会再刷新一次 TTL（同样的 5 分钟）⇒ 与本 UPDATE 的值一致 ⇒ 幂等。
const deferProbeTaskByIDSQL = `
	UPDATE credential_probe_queue
	SET next_run_at = now() + $2::interval,
	    expires_at = now() + $2::interval,
	    status = 'ready',
	    lease_until = NULL,
	    updated_at = now()
	WHERE id = $1
	  AND status = 'running'
	  AND lease_token = $3::uuid`

// DeferByID 把一条被速率闸挡下的 running 行推后一个窗口。
//
// ★ 与 Complete 的 lease_token 校验同纪律 ★
//
//	—— 只推**本副本持有 lease** 的那一行（lease_token 必须匹配）
//	—— 匹配不上 ⇒ RowsAffected=0 ⇒ 调用方按「没推成」处理（best-effort）
//	★ 返回被推后的行数（0 或 1）★
func (q *ProbeQueue) DeferByID(ctx context.Context, id int64, leaseToken string, window time.Duration) (int64, error) {
	if q == nil || q.db == nil {
		return 0, fmt.Errorf("defer probe task failed: database is unavailable (queue_id=%d)", id)
	}
	if window <= 0 {
		window = ProbeQueueTTL
	}
	tag, err := q.db.Exec(ctx, deferProbeTaskByIDSQL,
		id, fmt.Sprintf("%d seconds", int(window.Seconds())), leaseToken)
	if err != nil {
		return 0, fmt.Errorf("defer probe task failed: %w (queue_id=%d)", err, id)
	}
	return tag.RowsAffected(), nil
}

// Cancel marks all active (ready/running) tasks for a dedup key as cancelled.
// This is the "remove self-check task" half of the public self-check API
// (需求 6, bullet 1: 让外部需要自检的操作不用关心细节，直接增加或删除自检任务).
// Cancelled tasks are skipped by Claim (which only selects status='ready') and
// are terminal-sticky: RequeueExpiredLeases and completeFailure never revive
// them. Returns the number of tasks cancelled and whether the caller held a
// running lease that could not be revoked (in which case the worker will still
// finish the in-flight probe — cancel is best-effort for running tasks).
func (q *ProbeQueue) Cancel(ctx context.Context, dedupKey string) (int64, error) {
	if q == nil || q.db == nil {
		return 0, fmt.Errorf("cancel probe failed: database is unavailable (dedup_key=%s)", dedupKey)
	}
	if dedupKey == "" {
		return 0, fmt.Errorf("cancel probe failed: empty dedup_key")
	}
	tag, err := q.db.Exec(ctx, `
		UPDATE credential_probe_queue
		SET status='cancelled', lease_until=NULL, lease_token=NULL,
		    finished_at=COALESCE(finished_at, now()), updated_at=now()
		WHERE dedup_key=$1 AND status IN ('ready','running')`, dedupKey)
	if err != nil {
		return 0, fmt.Errorf("cancel probe failed: %w (dedup_key=%s)", err, dedupKey)
	}
	if n := tag.RowsAffected(); n > 0 && q.probeSink != nil {
		q.probeSink.PublishProbeEvent(ProbeStreamEvent{
			ID:          dedupKey,
			TaskType:    "integrity_verify",
			Source:      "admin",
			Status:      "fail", // SSE has no "cancelled" tile; render as terminal-dismissed
			Reason:      "cancelled",
			TimestampMs: time.Now().UnixMilli(),
		})
	}
	return tag.RowsAffected(), nil
}

// CancelNodeProbe is a convenience wrapper that derives the canonical node-probe
// dedup key via buildNodeProbeTaskID ("node_probe:<credID>:<model>", sanitized)
// so callers cancelling an error-triggered probe do not need to know the key
// shape, and so it always matches the key used at Enqueue time.
func (q *ProbeQueue) CancelNodeProbe(ctx context.Context, credentialID int64, model string) (int64, error) {
	return q.Cancel(ctx, buildNodeProbeTaskID(int(credentialID), model))
}

// removeSkippedProbeSQL is extracted for guard tests. The necessity-skip path
// hard-DELETES the claimed row (需求: 探测请求从队列及数据库中移除) instead of
// parking it in a terminal status, so the row must be removed from the queue
// AND from the database in one statement. Required invariants:
//   - only the row this worker still owns is touched: status='running' AND
//     lease_token matches (same guard shape as Complete/OwnsLease), so a task
//     whose lease was reclaimed is never deleted by its stale owner;
//   - deleting the row also frees the partial unique dedup index
//     (uq_credential_probe_queue_dedup_active covers ready/running only), so a
//     fresh failure can immediately re-enqueue a new probe for the same node.
func removeSkippedProbeSQL() string {
	return `
		DELETE FROM credential_probe_queue
		WHERE id=$1 AND status='running' AND lease_token=$2::uuid`
}

// Remove deletes a claimed task row from credential_probe_queue entirely —
// the necessity-skip counterpart of Cancel (which keeps the row as a
// 'cancelled' audit record). Used by the self-check necessity gate: when a
// probe is skipped as unnecessary the requirement is removal from the queue
// AND the database, not a terminal status. Lease-guarded: a worker that lost
// its lease removes nothing (returns 0 rows). Deleting the row also releases
// the dedup_key, so a subsequent real failure can enqueue a fresh probe.
func (q *ProbeQueue) Remove(ctx context.Context, task ProbeQueueTask) (bool, error) {
	if q == nil || q.db == nil {
		return false, fmt.Errorf("remove probe failed: database is unavailable (queue_id=%d)", task.ID)
	}
	if task.LeaseToken == "" {
		return false, fmt.Errorf("remove probe failed: empty lease_token (queue_id=%d)", task.ID)
	}
	tag, err := q.db.Exec(ctx, removeSkippedProbeSQL(), task.ID, task.LeaseToken)
	if err != nil {
		return false, fmt.Errorf("remove probe failed: %w (queue_id=%d)", err, task.ID)
	}
	return tag.RowsAffected() > 0, nil
}

// BuildProbeDedupKey derives the canonical dedup key for a probe task so
// external callers (the public POST/DELETE /api/admin/probe/tasks API, 需求 6
// bullet 1) do not need to know the per-command key shape. It must match the
// key the corresponding producer (NodeProbeWorker.submitViaQueue,
// IntegrityProbePlanner) uses so enqueue/cancel collapse on the same row.
func BuildProbeDedupKey(command string, credentialID int64, model string) string {
	switch command {
	case "node_probe", "":
		return buildNodeProbeTaskID(int(credentialID), model)
	case "integrity_verify":
		// matches IntegrityProbePlanner: "integrity:<tenant>:<cred>:<model>";
		// tenant is resolved at enqueue, so the public API uses the tenant-less form.
		return fmt.Sprintf("integrity:%d:%s", credentialID, model)
	default:
		return fmt.Sprintf("%s:%d:%s", command, credentialID, model)
	}
}

// automaticProbeEligibilityExistsSQL is shared by enqueue, claim, and the
// final ProbeService preflight so the eligibility contract cannot drift between
// boundaries. credentialExpr is trusted SQL supplied by this package only.
//
// ★ 2026-11-26（gpt-image 探针风暴轮）：补上**配额死面**这道闸。
// 此前这道闸只看 status/lifecycle/manual_disabled/provider-enabled，**不看
// quota_state** ⇒ 一把已经「余额永久耗尽 / 需要充值」的凭据仍会被自动探针
// 一轮轮地打上游：211 实测凭据 26（apigpt-image / apiclaude.cc）的
// quota_state='permanently_exhausted'、availability_state='auth_failed'，
// 3 天里被探针打出的 gpt-image 请求仍拿到上游 401（"A valid API key is
// required"）—— 那把 key 已经死了，再探一万次也是同一个结果。
//
// ⇒ 判据与既有兄弟循环**逐字同源**（不是新发明）：
//
//	bg/model_probe.go:337 / :761  —— 常用模型强化自检
//	bg/credential_probe_v2.go:457 —— probe-v2 的目标筛选
//
// ⇒ 不会把恢复路径堵死：配额/余额死凭据的复检由**专用**的
// bg/balance_quota_probe.go（BalanceQuotaProbe）与 bg/credential_probe_v2.go
// 的 fast-reprobe 通道负责，它们走的是各自独立的队列/通道，**不经过本闸**
// ⇒ 充值后仍会被拉回。
func automaticProbeEligibilityExistsSQL(credentialExpr string) string {
	return `EXISTS (
		SELECT 1
		FROM credentials c
		JOIN providers p ON p.id = c.provider_id
		WHERE c.id = ` + credentialExpr + `
		  AND COALESCE(c.status, 'active') = 'active'
		  AND COALESCE(c.lifecycle_status, 'active') = 'active'
		  AND COALESCE(c.manual_disabled, FALSE) = FALSE
		  AND COALESCE(p.enabled, FALSE) = TRUE
		  AND COALESCE(p.manual_disabled, FALSE) = FALSE
		  AND COALESCE(c.quota_state, 'ok') NOT IN ('permanently_exhausted', 'balance_exhausted')
	)`
}

func automaticProbeEligibilitySQL() string {
	return "SELECT " + automaticProbeEligibilityExistsSQL("$1")
}

// automaticTaskEligible is the single authoritative eligibility check for
// automatic probes. It deliberately reads current credential/provider state at
// each boundary; manual tasks bypass it so operators can diagnose disabled
// credentials/providers.
func (q *ProbeQueue) automaticTaskEligible(ctx context.Context, task ProbeQueueTask) (bool, error) {
	var eligible bool
	err := q.db.QueryRow(ctx, automaticProbeEligibilitySQL(), task.CredentialID).Scan(&eligible)
	if err != nil {
		return false, fmt.Errorf("check automatic probe eligibility failed: %w (credential_id=%d)", err, task.CredentialID)
	}
	return eligible, nil
}

func (q *ProbeQueue) Claim(ctx context.Context, limit int, lease time.Duration) ([]ProbeQueueTask, error) {
	if q == nil || q.db == nil {
		return nil, fmt.Errorf("claim probes failed: database is unavailable (limit=%d)", limit)
	}
	if limit <= 0 {
		limit = 1
	}
	if lease <= 0 {
		// 2026-08-18 Agent B: default lease bumped 30s → ProbeQueueLeaseDefault
		// (5m) so a direct+gateway+side-effects run that takes >30s cannot be
		// reclaimed by RequeueExpiredLeases and double-settled. The lease
		// heartbeat in ProbeService.Run keeps the window refreshed every
		// ProbeQueueHeartbeatInterval while side effects run.
		lease = ProbeQueueLeaseDefault
	}
	tx, err := q.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("claim probes failed: begin transaction: %w (limit=%d)", err, limit)
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `
			WITH picked AS (
				SELECT q.id FROM credential_probe_queue q
					WHERE q.status='ready' AND q.next_run_at <= now() AND q.expires_at > now() AND q.attempt < q.max_attempts
					  AND (q.automatic = FALSE OR `+automaticProbeEligibilityExistsSQL("q.credential_id")+`)
			ORDER BY priority DESC, next_run_at, id
			FOR UPDATE SKIP LOCKED LIMIT $1
		)
		UPDATE credential_probe_queue q
		SET status='running', attempt=q.attempt+1,
			lease_token=gen_random_uuid(), lease_until=now()+$2,
			started_at=COALESCE(q.started_at, now()), updated_at=now()
		FROM picked WHERE q.id=picked.id
			RETURNING q.id, q.credential_id, q.automatic, COALESCE(q.provider_id,0), q.tenant_id,
				COALESCE(q.canonical_model,''), q.raw_model, COALESCE(q.outbound_model,''),
				q.probe_command, q.probe_mode, q.priority, q.attempt, q.max_attempts,
				q.next_run_at, q.lease_until, q.lease_token::text, q.source, COALESCE(q.source_event_id,''),
				COALESCE(q.parent_request_id,''), q.dedup_key, q.expires_at`, limit, lease)
	if err != nil {
		return nil, fmt.Errorf("claim probes failed: select tasks: %w (limit=%d)", err, limit)
	}
	defer rows.Close()
	var tasks []ProbeQueueTask
	for rows.Next() {
		var task ProbeQueueTask
		if err := rows.Scan(&task.ID, &task.CredentialID, &task.Automatic, &task.ProviderID, &task.TenantID, &task.Canonical,
			&task.RawModel, &task.Outbound, &task.Command, &task.Mode, &task.Priority,
			&task.Attempt, &task.MaxAttempts, &task.NextRunAt, &task.LeaseUntil, &task.LeaseToken,
			&task.Source, &task.SourceEvent, &task.ParentReqID, &task.DedupKey, &task.ExpiresAt); err != nil {
			return nil, fmt.Errorf("claim probes failed: scan task: %w (limit=%d)", err, limit)
		}
		tasks = append(tasks, task)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("claim probes failed: iterate tasks: %w (limit=%d)", err, limit)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("claim probes failed: commit lease: %w (limit=%d)", err, limit)
	}
	// 2026-08-11: mirror the "task claimed/running" transition for each leased
	// task. Fires after the commit so we never publish a started event for a
	// task whose lease was rolled back.
	for _, task := range tasks {
		q.publishProbeTask(task, "in-flight")
	}
	return tasks, nil
}

// completeProbeTaskSQL is extracted for guard tests. The expires_at CASE
// arm is the 2026-08-18 fix: failure re-arms must refresh the task TTL or
// the backoff ladder (up to 6h) always outlives the 5-minute expires_at and
// the task starves to death mid-ladder.
func completeProbeTaskSQL() string {
	return `
		UPDATE credential_probe_queue
		SET status=$2, reason_code=$3, reason_detail=$4, result_http_status=$5,
			result_latency_ms=$6, result_body_preview=$7, next_run_at=COALESCE($8,next_run_at),
			lease_until=$9, finished_at=$10, updated_at=now(),
			expires_at=CASE WHEN $2='ready' THEN now() + $12::interval ELSE expires_at END
		WHERE id=$1 AND status='running' AND lease_token=$11::uuid`
}

func (q *ProbeQueue) Complete(ctx context.Context, task ProbeQueueTask, result ProbeQueueResult) error {
	id := task.ID
	if q == nil || q.db == nil {
		return fmt.Errorf("complete probe failed: database is unavailable (queue_id=%d)", id)
	}
	terminal := result.Status == ProbeQueueSuccess || result.Status == ProbeQueueFailed || result.Status == ProbeQueueExpired
	if terminal && result.FinishedAt == nil {
		now := time.Now()
		result.FinishedAt = &now
	}
	tag, err := q.db.Exec(ctx, completeProbeTaskSQL(),
		id, result.Status, nilString(result.ReasonCode), nilString(result.ReasonDetail),
		result.HTTPStatus, result.LatencyMs, nilString(result.BodyPreview), result.NextRunAt,
		result.LeaseUntil, result.FinishedAt, task.LeaseToken,
		fmt.Sprintf("%d seconds", int(ProbeQueueTTL.Seconds())))
	if err != nil {
		return fmt.Errorf("complete probe failed: %w (queue_id=%d)", err, id)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w (queue_id=%d)", ErrProbeLeaseLost, id)
	}
	// OBS-BE5 (25 号 §6.1 智能回退): a failure re-arm (status back to 'ready'
	// with a future next_run_at) means "this attempt failed; the next backoff
	// hop is scheduled for next_run_at". Mirror it to the SSE stream so the
	// 自检 tab can render the next-hop countdown on the failed tile. This is
	// the ONLY new signal — enqueue/claim transitions keep their existing
	// events; scheduling semantics (first hop only, re-enqueue on expiry) are
	// untouched.
	if result.Status == ProbeQueueReady && result.NextRunAt != nil {
		q.publishRearmTransition(task, result.NextRunAt)
	}
	return nil
}

func (q *ProbeQueue) ExtendLease(ctx context.Context, task ProbeQueueTask, lease time.Duration) error {
	if q == nil || q.db == nil {
		return fmt.Errorf("extend probe lease failed: database is unavailable (queue_id=%d)", task.ID)
	}
	if lease <= 0 {
		lease = ProbeQueueLeaseDefault
	}
	tag, err := q.db.Exec(ctx, `
		UPDATE credential_probe_queue
		SET lease_until=now()+$3, updated_at=now()
		WHERE id=$1 AND status='running' AND lease_token=$2::uuid AND lease_until >= now() AND expires_at > now()`,
		task.ID, task.LeaseToken, lease)
	if err != nil {
		return fmt.Errorf("extend probe lease failed: %w (queue_id=%d)", err, task.ID)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w (queue_id=%d)", ErrProbeLeaseLost, task.ID)
	}
	return nil
}

func (q *ProbeQueue) OwnsLease(ctx context.Context, task ProbeQueueTask) (bool, error) {
	if q == nil || q.db == nil {
		return false, fmt.Errorf("check probe lease failed: database is unavailable (queue_id=%d)", task.ID)
	}
	var owned bool
	err := q.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM credential_probe_queue
			WHERE id=$1 AND status='running' AND lease_token=$2::uuid
			  AND lease_until >= now() AND expires_at > now()
		)`, task.ID, task.LeaseToken).Scan(&owned)
	return owned, err
}
func (q *ProbeQueue) RequeueExpiredLeases(ctx context.Context) (int64, error) {
	if q == nil || q.db == nil {
		return 0, fmt.Errorf("requeue expired probes failed: database is unavailable (queue=credential_probe_queue)")
	}
	result, err := q.db.Exec(ctx, `
		UPDATE credential_probe_queue
		SET status=CASE
				WHEN expires_at <= now() THEN 'expired'
				WHEN attempt >= max_attempts THEN 'failed'
				ELSE 'ready'
			END,
			lease_until=NULL, lease_token=NULL,
			finished_at=CASE WHEN expires_at <= now() OR attempt >= max_attempts THEN now() ELSE finished_at END,
			updated_at=now()
		WHERE status='running' AND lease_until < now()`)
	if err != nil {
		return 0, fmt.Errorf("requeue expired probes failed: %w (queue=credential_probe_queue)", err)
	}
	return result.RowsAffected(), nil
}

// ReviveExpiredReady rescues zombie 'ready' rows whose expires_at already
// elapsed (2026-08-18 glm-5.2 incident: Claim requires expires_at > now(), so
// such rows can never be claimed, yet their dedup_key also blocks a fresh
// Enqueue insert unless the enqueue pre-step notices the expiry — rows left
// behind by a crashed worker or a restart sat forever as "ready but dead",
// and the queue looked alive on dashboards while executing nothing). Rows
// still under the attempt cap get a fresh TTL; rows past the cap or without
// remaining attempts are marked expired so they stop counting as pending.
func (q *ProbeQueue) ReviveExpiredReady(ctx context.Context) (int64, error) {
	if q == nil || q.db == nil {
		return 0, fmt.Errorf("revive expired ready probes failed: database is unavailable (queue=credential_probe_queue)")
	}
	result, err := q.db.Exec(ctx, reviveExpiredReadySQL(),
		fmt.Sprintf("%d seconds", int(ProbeQueueTTL.Seconds())))
	if err != nil {
		return 0, fmt.Errorf("revive expired ready probes failed: %w (queue=credential_probe_queue)", err)
	}
	return result.RowsAffected(), nil
}

// reviveExpiredReadySQL is extracted for guard tests. Required invariants:
// only status='ready' rows with an elapsed expires_at are touched; rows
// still under the attempt cap get a TTL that covers their whole next backoff
// hop (GREATEST(next_run_at, now()) + TTL — otherwise a 30s sweep rewrites a
// deep-backoff row every few minutes for hours); rows at/over the cap are
// marked expired so dashboards stop counting them as pending.
//
// ★★ 2026-12-21（L457／第 326 轮 · 99023 停用后复核）：**不可探凭据的僵尸行
// 不再被复活** ★★
//
//	★ 211 实测（18:59:52 停用 99023 后）：ready 共 654 行，其中 **418 行**
//	  的凭据已不满足自动探针资格（99023 manual_disabled 186 行 ＋
//	  quota_state='permanently_exhausted' 232 行）；Claim 带资格门 ⇒ 它们
//	  **永远取不走**，但本函数不看资格 ⇒ 每 5 分钟给它们续一次 TTL、
//	  UPDATE 一次 ⇒ 10 分钟实测 **505 次复活写**（5 分钟窗口 243/263 ＝ **92%**
//	  落在不可探行上）。
//	  ⇒ 与 Claim / Enqueue 同一个契约（automaticProbeEligibilityExistsSQL）：
//	    - 不可探行**留在原地不写**（expires_at 已过期 ⇒ 不计入在途/待办）；
//	    - **不置 failed / 不删行** ⇒ 凭据恢复可探（重新启用 / 配额恢复）后
//	      下一次 30s sweep 会重新给它们续 TTL、Claim 即可取走
//	      ⇒ **恢复语义不变**（99023 回滚启用时 186 行自动恢复可探）。
//	    - 手工任务（automatic=FALSE）不受此门约束（与 Claim 同口径）。
func reviveExpiredReadySQL() string {
	return `
		UPDATE credential_probe_queue
		SET expires_at=CASE
				WHEN attempt < max_attempts THEN GREATEST(next_run_at, now()) + $1::interval
				ELSE expires_at
			END,
			status=CASE
				WHEN attempt < max_attempts THEN status
				ELSE 'expired'
			END,
			finished_at=CASE WHEN attempt < max_attempts THEN finished_at ELSE now() END,
			updated_at=now()
		WHERE status='ready' AND expires_at <= now()
		  AND (automatic = FALSE OR ` + automaticProbeEligibilityExistsSQL("credential_probe_queue.credential_id") + `)`
}

func nilString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// nilIfZero converts a value time.Time into nil when zero — lets the enqueue
// path share probeQueueNextRetryMs's *time.Time signature.
func nilIfZero(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
