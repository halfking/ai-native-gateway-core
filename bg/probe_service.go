// bg/probe_service.go — unified queue-driven probe execution owner.
//
// ProbeService is the single execution+side-effect owner for self-check probes
// fed through the durable credential_probe_queue (需求 6). It replaces the
// ad-hoc per-worker HTTP executors with one place that:
//
//   - runs the two-round probe (direct upstream THEN credential-pinned gateway)
//     and restores routing-visible state when the direct upstream round succeeds;
//   - applies all post-probe side effects (binding/credential/observed state,
//     circuit success, candidate-cache invalidate, URSM v2, model-IQ trigger,
//     pg_notify);
//   - writes the node_probe_runs audit row (errors are surfaced, not swallowed);
//   - keeps the queue lease alive via periodic heartbeat while the rounds and
//     side effects run, so a second worker cannot reclaim and double-settle
//     a task whose original owner is still applying side effects;
//   - returns a ProbeQueueResult so the queue's Complete records the outcome
//     and re-arms backoff in-place (the queue row is the primary state).
//
// It reuses NodeProbeWorker's battle-tested probeDirect + state-mutation
// helpers (same package) and ActiveProbeExecutor.RunGateway for the pinned
// gateway round (X-LLM-Pin-Credential, so the gateway round attributes to the
// exact node under test — 需求 6 bullet 5).
//
// node_probe_state is mirrored for backward compatibility with existing
// dashboard/recovery readers during the transition; the queue row is the
// source of truth for dedup/lease/backoff (C11 will drop the mirror).
package bg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/kaixuan/llm-gateway-go/settings"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// ProbeQueueLeaseDefault is the default per-task lease for the unified
// credential_probe_queue (2026-08-18 Agent B, handoff §7 P1 fix).
//
// Background: the previous default was 30s. A node_probe task owns two
// serial HTTP rounds — direct upstream (≤ 15s timeout) and credential-pinned
// gateway (≤ 15s timeout) — plus URSM v2 / node_probe_state mirror / pg_notify
// / candidate-cache invalidate side effects. With any slow upstream or DB
// contention the total wall time easily exceeds 30s, so the queue's
// RequeueExpiredLeases can hand the same task to another worker that
// double-applies the side effects while the first owner is still finishing
// (lost / duplicate settlement — handoff §7 P1).
//
// 5 minutes is a deliberately conservative ceiling: it covers the realistic
// 99.9-percentile of (direct + gateway + side effects) and leaves wide margin
// for slow LLM upstreams. Concurrent ownership is prevented by the
// lease_token compare in Complete() and the heartbeat below, not by a tight
// lease window.
const ProbeQueueLeaseDefault = 5 * time.Minute

// ProbeQueueHeartbeatInterval is how often Run() extends the lease while the
// two-round probe + side effects are still running. Set well below
// ProbeQueueLeaseDefault so a single missed extension can never hand the task
// to another worker; multiple missed extensions just stretch the worst case
// before takeover, not the common case.
//
// Declared as a var (not const) so tests can swap in a shorter interval —
// 60s would force every heartbeat-cadence test to wait the full minute.
var ProbeQueueHeartbeatInterval = 60 * time.Second

var (
	// ErrProbeHeartbeatFailed means the lease extension could not be confirmed.
	// It is distinct from ErrProbeLeaseLost: a transient database failure must
	// stop the current owner, but does not prove that another owner reclaimed it.
	ErrProbeHeartbeatFailed = errors.New("probe service lease heartbeat failed")

	auditPersistFailedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llmgw_node_probe_audit_persist_failed_total",
			Help: "node_probe_runs audit INSERT failures (must be zero on healthy deployments).",
		},
		[]string{"queue_source"},
	)
	auditUnknownSourceTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llmgw_node_probe_audit_unknown_source_total",
			Help: "task.Source values not present in knownTriggerKind — operator should extend migration 536.",
		},
		[]string{"source"},
	)
	heartbeatExtendedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llmgw_node_probe_lease_heartbeat_extended_total",
			Help: "Number of lease heartbeat extensions that succeeded while ProbeService.Run was active.",
		},
		[]string{"caller"},
	)
	leaseLostTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llmgw_node_probe_lease_lost_total",
			Help: "Number of times ExtendLease / OwnsLease returned ErrProbeLeaseLost during a probe run.",
		},
		[]string{"caller"},
	)
)

// knownTriggerKind maps every task.Source value that the unified queue can
// carry into the trigger_kind enum actually allowed by
// node_probe_runs_trigger_kind_check (migration 536). Anything outside this
// set is logged as "audit_unknown_source" and recorded under
// "request_failure" so the INSERT can never be rejected — losing the trigger
// attribution is strictly better than losing the whole audit row (and the
// duration/error/success evidence that goes with it). Keep this set in sync
// with migration 536.
var knownTriggerKind = map[string]struct{}{
	"request_failure":         {},
	"manual":                  {},
	"credential_recovery":     {},
	"sync_request":            {},
	"periodic":                {},
	"admin":                   {},
	"integrity_probe_planner": {},
	"selfcheck":               {},
	"external_async":          {},
}

// NormalizeTriggerKind returns a value guaranteed to be accepted by the
// node_probe_runs_trigger_kind_check constraint. Unknown values fall back to
// "request_failure" and increment a counter (audit_unknown_source_total) so
// the operator can detect a missing migration / typo / new source that needs
// to be added to the enum.
func NormalizeTriggerKind(source string) (canonical string, unknown bool) {
	if source == "" {
		return "request_failure", false
	}
	if _, ok := knownTriggerKind[source]; ok {
		return source, false
	}
	auditUnknownSourceTotal.WithLabelValues(source).Inc()
	slog.Warn("probe_service: unknown trigger_kind mapped to request_failure (migration 536?)", "source", source)
	return "request_failure", true
}

// ErrProbeAuditPersistFailed signals that the audit row INSERT into
// node_probe_runs failed. The probe itself (direct + gateway + side effects)
// may have already applied routing-visible state; callers must still call
// ProbeQueue.Complete so the task is released from its lease, but the error
// must be surfaced via metric / log so the operator can replay the audit row
// out-of-band and so the dashboards stop showing a silent gap.
var ErrProbeAuditPersistFailed = errors.New("probe_service: node_probe_runs audit insert failed")

// ProbeService is the queue-facing facade over NodeProbeWorker's probe logic.
type ProbeService struct {
	worker   *NodeProbeWorker
	executor *ActiveProbeExecutor

	// queue (2026-08-18, Agent B) lets Run() periodically extend the lease
	// while the two-round probe + side effects run. Optional — when nil
	// (tests), heartbeat is a no-op and the lease defaults are still safe
	// because the queue's Complete() guards on lease_token + status='running'.
	queue *ProbeQueue
	scope ProbeScope

	// Necessity-gate seams (2026-09-11 自检必要性检查). healthEvidence is the
	// Redis-backed node-state reader (URSM v2 adapter in production); when
	// nil the gate is disabled and every probe runs. The *Fn fields are the
	// injectable counterparts used by focused unit tests — see
	// probe_necessity.go for the condition semantics.
	healthEvidence  NodeHealthEvidenceSource
	siblingModelsFn func(ctx context.Context, credID int, model string) ([]string, error)
	lastProbeRunFn  func(ctx context.Context, credID int, model string) (*nodeProbeRunSummary, error)
	removeSkippedFn func(ctx context.Context, task ProbeQueueTask, reason string)
	// twoSiblingSuccessesFn overrides condition ③'s evidence lookup
	// (2026-09-20 probe-volume policy, INV-4): bool = "credential already has
	// two recently probe-verified models and the pair carries no error state".
	// error fails open (probe runs). Tests stub it; production uses the SQL
	// path in probe_necessity.go.
	twoSiblingSuccessesFn func(ctx context.Context, credID int, model string) (bool, error)
	// skipQueue overrides the queue the skip-removal path runs through —
	// tests stub it (Remove + publishRemovedTransition) instead of building
	// a *ProbeQueue on a live pgxpool. Production leaves it nil so removal
	// goes through queue.
	skipQueue probeSkipQueue
	// deleteStateFn overrides the node_probe_state mirror delete in the
	// skip-removal path (tests only; production uses
	// worker.deleteNodeProbeState). The returned error drives the bounded
	// immediate retry + persistent-failure accounting in
	// deleteNodeProbeStateMirror (see probe_necessity.go).
	deleteStateFn func(ctx context.Context, credID int, model string) error

	// Test seams keep Run behavior testable without an upstream, gateway, or DB.
	// Production construction leaves these nil and uses the worker methods below.
	directRoundFn  func(context.Context, int, string) nodeProbeRoundResult
	gatewayRoundFn func(context.Context, int, string) gatewayProbeResult
	applyOutcomeFn func(context.Context, probeOutcome)
	// modelScopeFn (2026-11-08 T-P1) overrides the automatic-probe model-scope
	// check (featured ∪ recent-usage, automaticProbeModelInScope). Tests stub
	// it to drive the gate deterministically without building a *ProbeQueue on
	// a live pgxpool; production leaves it nil and goes through the queue
	// method. The source bypass (automaticProbeSourceBypassesModelScope) is
	// applied OUTSIDE this seam so stubs see post-bypass semantics.
	modelScopeFn func(ctx context.Context, model string) (bool, error)
	// heartbeatFn defaults to ProbeQueue.ExtendLease but can be overridden in
	// tests to assert the lease-extension cadence without touching the DB.
	heartbeatFn func(context.Context, ProbeQueueTask, time.Duration) error
	// stateFailuresFn (2026-09-26 P0-2) overrides the
	// node_probe_state.consecutive_failures read that keeps the failure
	// ladder position alive across queue task generations (see Run). Tests
	// stub it; production leaves it nil and Run reads through
	// worker.loadConsecutiveFailures (fail-open on absent row / read error).
	stateFailuresFn func(ctx context.Context, credID int, model string) (int, bool)
	// automaticEligibilityFn defaults to the queue's current-state check and is
	// injectable for focused service tests without a live database.
	automaticEligibilityFn func(context.Context, ProbeQueueTask) (bool, error)
	// leaseCheckFn defaults to ProbeQueue.OwnsLease but can be overridden in
	// tests so the audit-insert path is reachable without a live queue DB.
	leaseCheckFn func(context.Context, ProbeQueueTask) (bool, error)
	// executionRateQueryFn (2026-12-21, L455 round) is the read seam for the
	// execution-side credential rate gate. Production leaves it nil and falls
	// through to the shared pool (cross-replica by construction); tests inject
	// a pgxmock pool so the gate's counting semantics can be exercised without
	// a PG container.
	executionRateQueryFn nodeProbeQueryDB
}

// NewProbeService wires the service. worker supplies probeDirect + side-effect
// helpers; executor supplies the pinned gateway round. When executor is absent,
// the service builds the same pinned request from the worker's gateway config.
func NewProbeService(worker *NodeProbeWorker, executor *ActiveProbeExecutor) *ProbeService {
	return &ProbeService{worker: worker, executor: executor}
}

// SetProbeQueue wires the durable queue so Run() can periodically refresh the
// lease while the probe runs. Safe on a nil receiver and a nil queue.
func (s *ProbeService) SetProbeQueue(q *ProbeQueue) {
	if s != nil {
		s.queue = q
	}
}

// SetScope installs the same identity gate used by the durable queue.
func (s *ProbeService) SetScope(scope ProbeScope) {
	if s != nil {
		s.scope = scope
	}
}

// SetLeaseCheckFn wires a custom lease-ownership hook for tests. Production
// leaves it nil and falls through to ProbeQueue.OwnsLease.
func (s *ProbeService) SetLeaseCheckFn(fn func(context.Context, ProbeQueueTask) (bool, error)) {
	if s != nil {
		s.leaseCheckFn = fn
	}
}

type gatewayProbeResult struct {
	round  nodeProbeRoundResult
	pinned bool
}

type probeOutcome struct {
	credentialID int
	model        string
	direct       nodeProbeRoundResult
	gateway      nodeProbeRoundResult
	success      bool
	// attempt feeds the 404 model-not-served escalation (2nd confirmed 404
	// → long re-check horizon) in applyOutcome; 0 means "unknown, keep the
	// generic 5-minute cooldown".
	attempt int
	// evidenceAt is the direct-round completion time (2026-11-07 write-through
	// freshness guard): the success restore must only clear blacklists that
	// predate this instant. It doubles as the success mirror's
	// last_attempt_at so the R4 audit's timing predicate measures against the
	// evidence, not the bookkeeping.
	evidenceAt time.Time
	recoverAt  time.Time
}

// Run executes one queued probe task end-to-end and returns the queue result.
// attempt comes from the task (incremented by ProbeQueue.Claim); the service
// does not consult node_probe_state for the attempt number.
//
// Side-effect / lease ownership invariants (2026-08-18, Agent B, handoff §7 P1):
//  1. A lease heartbeat goroutine starts before the first round and stops
//     after the audit row is written; while the heartbeat is alive the queue
//     will not RequeueExpiredLeases this task.
//  2. The audit INSERT into node_probe_runs MUST return its error to the
//     caller — silent swallow (the pre-fix behaviour at lines 373-398)
//     produced the 2026-08-17 13:45 audit freeze. The error is wrapped with
//     ErrProbeAuditPersistFailed so the worker can still complete the queue
//     row (side effects already applied) while logging / alerting the gap.
//  3. If the heartbeat discovers the lease was already lost (ExtendLease
//     returned ErrProbeLeaseLost) the function short-circuits with an error
//     so a second worker can take over without double-applying side effects.
func (s *ProbeService) Run(ctx context.Context, task ProbeQueueTask) (ProbeQueueResult, error) {
	credID := int(task.CredentialID)
	model := task.RawModel
	if s == nil || s.worker == nil {
		return ProbeQueueResult{Status: ProbeQueueFailed, ReasonCode: "probe_service_not_configured"},
			fmt.Errorf("probe service not configured")
	}
	if s.scope != nil && !s.scope.AllowsIdentity(task.TenantID, int(task.CredentialID), task.RawModel) {
		return ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: "probe_out_of_scope"},
			fmt.Errorf("%w: tenant=%q credential_id=%d model=%q", ErrProbeOutOfScope, task.TenantID, task.CredentialID, task.RawModel)
	}
	if task.Automatic {
		check := s.automaticEligibilityFn
		if check == nil && s.queue != nil {
			check = s.queue.automaticTaskEligible
		}
		if check == nil {
			return ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: "automatic_probe_eligibility_unavailable"},
				fmt.Errorf("%w: eligibility checker unavailable", ErrProbeAutomaticIneligible)
		}
		eligible, err := check(ctx, task)
		if err != nil {
			return ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: "automatic_probe_eligibility_check_failed"}, err
		}
		if !eligible {
			return ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: "automatic_probe_ineligible"},
				fmt.Errorf("%w: credential_id=%d", ErrProbeAutomaticIneligible, task.CredentialID)
		}
		// ★ 2026-11-07 恢复复检豁免（与提交侧 probe_queue.go enqueue 成对）：
		// periodic（泵——只挑错误证据行）与 credential_recovery（恢复事件
		// 验证探针——目标本就不可用）绕过模型范围门。见 probe_model_scope.go
		// 文件头。
		//
		// ★★ 2026-11-08（T-P1 探测空转根修）：豁免必须**两端成对** —— 只豁免
		// 提交侧会造出两端闸不对称：泵按 periodic 入队成功 → 这里仍按范围
		// 拒收 → settle success + 泵 45s holdoff ⇒ 每对每 45s 一条
		// 「success 但零探测」的队列任务无限循环（211 实测 2026-11-08：24h
		// 159,313 条任务、150,298 条 success、~400 对 last_attempt 冻结 3 天，
		// reason_code=automatic_probe_model_out_of_scope 占 12,778/2h）。
		// 豁免成对后，periodic 行的真实探测结果（梯子）接管调度，空转收敛。
		inScopeFn := s.modelScopeFn
		if inScopeFn == nil && s.queue != nil {
			inScopeFn = s.queue.automaticProbeModelInScope
		}
		if inScopeFn != nil && !automaticProbeSourceBypassesModelScope(task.Source) {
			inScope, scopeErr := inScopeFn(ctx, model)
			if scopeErr != nil {
				// ★ 2026-11-05 审计修：失败开放（见 probe_model_scope.go）。
				// 读失败时 automaticProbeModelInScope 已返回 inScope=true；
				// 这里只记告警，**不**把它当拒绝 —— 拒绝会把恢复探测挡死。
				slog.Warn("probe service: model scope check failed, allowing automatic probe",
					"credential_id", task.CredentialID, "model", model, "error", scopeErr)
			}
			if !inScope {
				// 确定性范围拒收：状态行推到 15min 后重评（与提交侧
				// deferScopeSkippedRow 同 pacing）——防御未来两端闸再漂移时
				// 退化成 45s 空转而非永动。
				if s.worker != nil {
					s.worker.deferScopeSkippedRow(ctx, credID, model)
				}
				return ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: "automatic_probe_model_out_of_scope"},
					fmt.Errorf("%w: model=%q", ErrProbeModelOutOfAutomaticScope, model)
			}
		}
	}
	triggerKind, _ := NormalizeTriggerKind(task.Source)
	trigger := nodeProbeTrigger{tenantID: task.TenantID, parentID: task.ParentReqID}
	attempt := task.Attempt
	if attempt <= 0 {
		attempt = 1
	}
	startedAt := time.Now()

	// Necessity gate (2026-09-11 自检必要性检查): automatic node_probe tasks
	// get one last look at the current Redis node state + previous probe
	// cycle BEFORE any probe work starts. When either skip condition holds
	// the probe is not executed at all and the request is removed from the
	// queue and the database (removeSkippedProbe), so the worker must not
	// Complete it — ErrProbeNotNecessary tells it so. Manual (admin)
	// tasks bypass the gate: operators explicitly asked for evidence, and
	// the queue's own eligibility convention keeps manual probes available
	// for diagnosis. Evidence read errors fail open (probe executes).
	//
	// The gate runs on the queue worker's loop (Workers=1 by default) with
	// the claim lease already ticking, so the evidence reads are bounded by
	// probeNecessityGateTimeout — an over-budget read fails open exactly
	// like an error instead of stalling the whole probe pipeline.
	if task.Automatic {
		gateCtx, gateCancel := context.WithTimeout(ctx, probeNecessityGateTimeout)
		reasonCode, detail, err := s.probeUnnecessary(gateCtx, task)
		gateCancel()
		if err != nil {
			slog.Debug("probe_necessity: gate unavailable, running probe",
				"queue_id", task.ID, "credential_id", credID, "model", model, "error", err)
		} else if reasonCode != "" {
			probeNecessitySkipTotal.WithLabelValues(reasonCode).Inc()
			s.removeSkippedProbe(ctx, task, reasonCode+": "+detail)
			return ProbeQueueResult{
				Status:       ProbeQueueSuccess,
				ReasonCode:   reasonCode,
				ReasonDetail: detail,
			}, fmt.Errorf("%w: %s (queue_id=%d cred=%d model=%s)", ErrProbeNotNecessary, reasonCode, task.ID, credID, model)
		}
	}

	// ★★ 2026-12-21（L455／第 324 轮 · 探针速率闸续轮）：**执行面**的
	// ★★ 凭据级速率闸 ★★
	//
	//	★ 为什么闸必须落在**这里**（在真正发探针之前）：★
	//	  L445 / L448 / L451 三轮的闸**全部在入队面**
	//	  ⇒ 而 211 实测（2026-12-21 13:5x–14:4x CST，只读）：
	//	    · 凭据 99023 30 分钟**只入队 32 次**、却**执行了 389 轮**；
	//	    · 6 小时窗口 attempt 分布 1→9 / 2→15 / 3→9 / 4→4 / **5→7186**
	//	      ⇒ 99.5% 的执行是同一条链的**最后一级在重放**；
	//	    · 触发词表判定 395/397 轮是 `credential_recovery`
	//	      ⇒ 该词只可能来自队列路径 ⇒ **队列消费面在高速空转**。
	//	  ⇒ ⇒ 真因：**闸只长在入队面，而 94% 的执行来自消费面的重试链自续**
	//	  ⇒ ⇒ 一条**已经入队、可以无限重试**的链，每重试一次就真打一次上游
	//	  ⇒ ⇒ 入队面的闸再严也管不住它。
	//
	//	★ 落点选在**执行面**的另一个好处：★ 判据读共享 DB ⇒ **天然跨副本**
	//	  ⇒ ⇒ 前轮登记的 R3／R5／R10（「双副本下上限 2× 闸值」）**顺带解决**
	//	  —— 不需要再单独造一套跨副本计数机制。
	//	  ★ 实测总量是闸值的 20~50 倍 ⇒ 差的是**两个数量级**而不是 2 倍
	//	  ⇒ 跨副本是**对的方向、错的层**。
	//
	//	★ 挡下时**推后**而不是置 failed ★
	//	  —— 置 failed = 该对永久失去重入机会 ⇒ 绑定永远回不来（永久不可路由）；
	//	  —— 推后 = 「这一轮不探、下个窗口再来」⇒ **恢复语义不变**。
	//	★ 且被推后的行 **attempt 不变** ⇒ 它不会因为「没探成」而往 attempt=5 走
	//	  ⇒ ⇒ **直接掐断本轮定位到的那条 attempt=5 自续链**。
	//
	//	★ 只挡批量来源（periodic / credential_recovery / selfcheck）★
	//	  —— request_failure（业务信号）与 admin（人工动作）不挡。
	if task.Automatic && probeExecutionRateGateSourceBlocked(task.Source) {
		gateCtx, gateCancel := context.WithTimeout(ctx, probeExecutionRateGateTimeout)
		allowed := s.probeExecutionRateOK(gateCtx, credID)
		gateCancel()
		if !allowed {
			probeExecutionRateGateTotal.WithLabelValues(task.Source).Inc()
			slog.Info("probe_service: execution-side credential rate gate deferred task",
				"queue_id", task.ID, "credential_id", credID, "model", model,
				"source", task.Source,
				"cap", probeExecutionRateCap,
				"window", int(probeExecutionRateWindow.Seconds()))
			s.deferExecutionRateGatedTask(ctx, task)
			return executionRateGateDeferredResult(time.Now()), nil
		}
	}

	// 2026-09-26 (P0-2 队列任务代际 attempt 重置): task.Attempt is
	// generation-local — every time the pump re-enqueues a pair after a task
	// generation exhausts max_attempts, the counter restarts at 1 and the
	// ladder collapsed back to the 5s rung (protocol-class pairs even got two
	// fresh fast probes per generation before re-parking at 6h). The ladder
	// position is node-state-owned: attempt is the greater of the task's own
	// count and node_probe_state.consecutive_failures+1 — the same arithmetic
	// legacy runOne uses — so consecutive generations keep climbing toward the
	// 6h cap instead of restarting. Absent row / read error fails open to the
	// task's own count (first generation, or a row dropped by the necessity
	// gate above).
	if read := s.stateFailuresFn; read != nil {
		if cf, ok := read(ctx, credID, model); ok && cf+1 > attempt {
			attempt = cf + 1
		}
	} else if cf, ok := s.worker.loadConsecutiveFailures(ctx, credID, model); ok && cf+1 > attempt {
		attempt = cf + 1
	}

	// Lease heartbeat (2026-08-18): refresh lease_until every
	// ProbeQueueHeartbeatInterval while Run() does its work. Without this, a
	// direct+gateway+side-effects run that takes >30s (the old lease window)
	// can be reclaimed by RequeueExpiredLeases and re-executed by another
	// worker — the second worker then double-applies URSM / circuit success
	// / node_probe_state mirror and double-spends the attempt budget.
	hbCtx, hbCancel := s.startLeaseHeartbeat(ctx, task)
	defer hbCancel()

	s.worker.publishProbeEvent(credID, model, "in-flight", "node_probe", triggerKind, attempt)
	if err := probeRunContextErr(ctx, hbCtx, task); err != nil {
		// Lease lost mid-run via heartbeat cancellation of hbCtx. Side effects
		// have not been applied yet; bail with a "settle-as-no-op" success so
		// the queue worker can release the lease without retrying or double
		// attributing. Parent ctx cancellation (request shutdown) propagates
		// as-is so the caller sees the real cause.
		if errors.Is(err, ErrProbeLeaseLost) && ctx.Err() == nil {
			return ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: "lease_lost_during_run"}, nil
		}
		return ProbeQueueResult{}, err
	}

	// Round 1 is evidence. Per the FR-5 timely-recovery contract (see
	// applyOutcome), a direct success DOES restore routing-visible state
	// immediately — the optional pinned gateway round only refines the
	// evidence, it is not a gate.
	direct := s.directRound(hbCtx, credID, model)
	// 2026-11-07: direct-round completion is the success evidence timestamp —
	// it feeds the write-through freshness guard and the success mirror's
	// last_attempt_at (a blacklist landing after this instant is newer
	// evidence and must survive; the R4 audit measures against it).
	directDone := time.Now()
	if err := probeRunContextErr(ctx, hbCtx, task); err != nil {
		if errors.Is(err, ErrProbeLeaseLost) && ctx.Err() == nil {
			return ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: "lease_lost_during_run"}, nil
		}
		return ProbeQueueResult{}, err
	}
	if direct.observationOnly {
		// Settle the task without a health verdict. Only the observation clock
		// changes; routing/backoff state and any legacy picker lease survive.
		if err := s.worker.recordProbeObservation(hbCtx, credID, model, false); err != nil {
			return ProbeQueueResult{}, err
		}
		s.worker.emitProbe(hbCtx, credID, direct.providerID, model, direct.outboundModel, "direct", attempt, trigger, direct)
		now := time.Now()
		result := ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: direct.errCode, ReasonDetail: direct.errDetail}
		if err := s.insertAuditRowWithLeaseCheck(ctx, hbCtx, task, credID, model, triggerKind, attempt, 0, direct, nodeProbeRoundResult{}, false, startedAt, now, int(now.Sub(startedAt).Milliseconds())); err != nil {
			auditPersistFailedTotal.WithLabelValues(task.Source).Inc()
			return result, fmt.Errorf("%w: %v", ErrProbeAuditPersistFailed, err)
		}
		return result, nil
	}

	// Missing-binding short-circuit: a (cred, model) with no binding row is a
	// config problem, not a health problem. Emit one audit row, drop the state,
	// and report success so the queue does not retry forever.
	if isMissingBindingErr(direct) {
		slog.Warn("probe_service: dropping probe for (cred, model) with no binding row",
			"credential_id", credID, "model", model)
		s.worker.emitProbe(hbCtx, credID, 0, model, model, "direct", attempt, trigger, direct)
		// Stays best-effort: since pumpDueStatesSQL filters binding-less
		// pairs (2026-09-11 P3, handoff 遗留项 5), no recurring scheduler
		// revisits a pair whose binding chain is broken, so this branch is
		// one-shot (manual tasks, or tasks enqueued before the binding
		// vanished). A failed DELETE can at worst leave one orphan row that
		// the pump picks up again only once the binding is (re)created —
		// at which point it probes normally — so the skip path's
		// retry/counter machinery would not change the outcome here.
		_ = s.worker.deleteNodeProbeState(hbCtx, credID, model)
		// Still write the audit row so dashboards don't lose the signal.
		now := time.Now()
		if err := s.insertAuditRowWithLeaseCheck(hbCtx, hbCtx, task, credID, model, triggerKind, attempt, 0, direct, direct, false, startedAt, now, int(now.Sub(startedAt).Milliseconds())); err != nil {
			auditPersistFailedTotal.WithLabelValues(task.Source).Inc()
			return ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: "missing_binding_dropped"}, fmt.Errorf("%w: %v", ErrProbeAuditPersistFailed, err)
		}
		return ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: "missing_binding_dropped"}, nil
	}

	// Round 2 must be pinned to the same credential. A legacy unpinned gateway
	// response is retained as an explicit failure result and cannot restore state.
	//
	// ★ 2026-11-26（gpt-image 探针风暴轮）：直连轮已经给出「与 (凭据, 模型,
	// 上游) 绑定」的失败判决时（鉴权/配额/协议族），这一轮**可证明是冗余的**
	// —— 它钉住同一把 key、同一个模型、同一个上游，只会把同一个拒绝原样再要
	// 一次（多一次上游请求 + 多一条必然失败的请求记录），而判决本来就只看
	// 直连轮。判据与理由见 probeGatewayRoundRedundant（单一判据）。
	//
	// ★ 2026-11-26 第三处修正：第二种**可证明冗余** —— 该 (凭据, 模型) 对此刻
	// 在路由层已不可路由时，钉住的网关轮必然 0 候选、永远触达不到上游，只会
	// 多写一条必然失败的业务形态请求记录（211 实测：凭据 99023 的
	// credential_recovery 复检每小时产一条 no_candidate）。判据见
	// probe_gateway_routability.go（问路由层自己的资格视图，判据单源）。
	//
	// ⇒ 直连轮成功时**不**问视图：网关轮此刻的职责是确认路由层看见了已恢复的
	// 状态，而视图可能还停留在上一轮的失败态，问它会误杀这一职责。
	//
	// ★ 2026-11-26 第36轮（第四处修正）：再加第三种**可证明冗余** —— 路由层对这个
	// **模型**整体就没有候选时（plan_count=0；211 实测切流后仍发出的 15 轮
	// 503 全部如此），钉住哪一把凭据都一样是 no_candidate。判据见
	// probe_gateway_plan.go（问路由层**自己的**候选解析器，不抄合取）。
	routable := true
	planEmpty := false
	if !direct.ok {
		routable = s.worker.gatewayRoundRoutable(hbCtx, credID, model)
		// 这条路径的网关轮用空的 raw modality 造 body（ProbeTarget 不带 Modality）
		// ⇒ 模态参数与它一致（纯文本 ⇒ "text"；embedding 形状 ⇒ /v1/embeddings）。
		// ★ 2026-12-21（半开兜底遗留闭合轮）：只在决策会消费 planEmpty 时才查
		// （redundant / !routable 先短路；见 gatewayPlanLookupNeeded）。
		if gatewayPlanLookupNeeded(direct, routable) {
			planEmpty = s.worker.gatewayPlanEmpty(hbCtx, model, "")
		}
	}
	runGateway, skipReason := probeGatewayRoundDecision(direct, routable, planEmpty)
	gateway := gatewayProbeResult{round: nodeProbeRoundResult{rootCause: direct.rootCause}}
	if runGateway {
		gateway = s.gatewayRound(hbCtx, credID, model)
	} else {
		gateway.round.errCode = skipReason
		gateway.round.errDetail = probeGatewayRoundSkipDetail(skipReason)
	}
	// ★ 2026-11-26 12h 审计轮：跳过时网关轮**没有真跑** ⇒ 它的 httpStatus /
	// latencyMs 恒为 0 ⇒ 队列主状态（credential_probe_queue.result_http_status /
	// result_latency_ms）会变成 0/0，★ **把直连轮真实的 429/502 与延迟抹掉** ★
	// （队列主状态是复检面板与退避判定的读数面 ⇒ 0/0 = 「没有信息」）。
	// ⇒ 跳过时**队列结果**取直连轮的读数（★ 直连轮才是这一轮真跑过的那一次 ★）；
	// ⇒ 但**不**把它写进网关轮自己的列（node_probe_runs.gateway_http_status /
	// gateway_latency_ms 必须继续如实表示「网关轮没跑」⇒ 那里保持 0/0 + 跳过码 ★）。
	gatewaySkipped := !runGateway
	if err := probeRunContextErr(ctx, hbCtx, task); err != nil {
		if errors.Is(err, ErrProbeLeaseLost) && ctx.Err() == nil {
			return ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: "lease_lost_during_run"}, nil
		}
		return ProbeQueueResult{}, err
	}
	gw := gateway.round
	if gw.ok && !gateway.pinned {
		gw.ok = false
		gw.errCode = "gateway_pin_unsupported"
		gw.errDetail = "legacy gateway probe cannot prove credential attribution"
	}
	// ★ 队列主状态该记哪一次的读数（★ 见上面 gatewaySkipped 的说明 ★）：
	//   网关轮真跑过 ⇒ 记网关轮；★ 网关轮被跳过 ⇒ 记**直连轮**（那一轮真跑过）★
	// ⇒ 队列结果不再是「0/0 = 没有信息」。
	queueHTTPStatus, queueLatencyMs := gw.httpStatus, gw.latencyMs
	if gatewaySkipped {
		queueHTTPStatus, queueLatencyMs = direct.httpStatus, direct.latencyMs
	}

	// 2026-09-25 (对健康节点零探测 / "错误的探测要搞清楚是协议问题还是节点的
	// 问题"): the composite `direct.ok && gw.ok && pinned` verdict regressed
	// the 2026-09-10 hzx-2 doctrine in unified-queue mode — a direct-verified
	// healthy node whose GATEWAY round failed (gateway 5xx, pin unsupported)
	// settled as ProbeQueueFailed, armed mirrorNodeProbeState's failure
	// branch (last_err_code = gateway code, consecutive_failures = attempt,
	// backoff re-arm), and the volume pump then re-enqueued the pair at every
	// ladder rung: a provably healthy node probed forever because the
	// gateway side of the house was broken. The direct round is the node
	// verdict (it dials the upstream with the credential's own key); the
	// gateway round only refines evidence and its anomaly is reported, never
	// laddered. Same semantics as legacy runOne (`success := direct.ok`).
	success := direct.ok
	if err := probeRunContextErr(ctx, hbCtx, task); err != nil {
		// Bail BEFORE side effects (URSM update + applyOutcome + mirror +
		// notify) so the other worker that reclaimed this task does not
		// see competing writes from us.
		if errors.Is(err, ErrProbeLeaseLost) && ctx.Err() == nil {
			return ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: "lease_lost_during_run"}, nil
		}
		return ProbeQueueResult{}, err
	}
	// The direct upstream round is the recovery signal for authoritative URSM.
	// The pinned gateway round depends on that same URSM key and may fail while
	// the key is absent; using the composite result here would renew the lockout.
	// R42: failures honor the gateway-side predicate (see runOne) — a
	// misconfigured instance must not poison the shared node key.
	if direct.ok || s.worker.ursmFailureWritable(direct.errCode, direct.errDetail) {
		s.worker.updateURSMv2ProbeState(hbCtx, trigger.tenantID, credID, model, direct.ok, direct.latencyMs)
	}
	s.worker.emitProbe(hbCtx, credID, direct.providerID, model, direct.outboundModel, "direct", attempt, trigger, direct)
	s.worker.emitProbe(hbCtx, credID, direct.providerID, model, direct.outboundModel, "gateway", attempt, trigger, gw)
	now := time.Now()
	s.applyOutcome(hbCtx, probeOutcome{
		credentialID: credID,
		model:        model,
		direct:       direct,
		gateway:      gw,
		success:      success,
		attempt:      attempt,
		evidenceAt:   directDone,
	})
	durationMs := int(now.Sub(startedAt).Milliseconds())

	// 2026-09-25: the ladder is node-owned — pace it from the DIRECT round's
	// err code + root cause only. With success = direct.ok this branch now
	// runs exclusively on direct failures, so the gateway round can no
	// longer shorten/lengthen the node's retry schedule. errCode drives the
	// featured-multiplier exemption and the audit/queue ReasonCode below.
	errCode := direct.errCode
	backoff := probeBackoffForDirectOutcome(direct.errCode, direct.rootCause, attempt)
	// ★ 2026-11-20（节点探测能力轮）：配额族裁决**不能**走通用梯子 —— 余额已
	//   耗尽的节点每轮都注定失败（211 实测：凭据 56 的 20 个模型对各连败
	//   175~489 次，通用梯尾 × 常用模型 50% 折算 = 每 3 小时一轮空打）⇒ 改为
	//   停放到配额复检 horizon。恢复感知不降级：凭据级配额探针发现充值后触发
	//   RearmCredentialFailures 把本行拉回 now()，泵 30s 内接管验证。
	outcomeKind := probeOutcomeKind(direct)
	quotaFamily := isQuotaProbeKind(outcomeKind)
	if quotaFamily {
		verdict, _ := probeQuotaVerdict(direct)
		backoff = probeBackoffForDirectOutcomeKind(verdict, direct.errCode, direct.rootCause, attempt)
	}
	// ★ 2026-11-07 配额重置点对齐：配额用尽且 quota_recover_at 已知在未来
	//   ⇒ 把下一跳钉在重置点+60s，用尽期内不再每 3~5 分钟空打一次（见
	//   probe_recovery_policy.go 头注）。提前恢复（充值/提前重置）由凭据级
	//   BalanceQuotaProbe/v2 发现，成功事件经 RearmCredentialFailures 把本行
	//   拉回 now()，泵 30s 内接管 —— 恢复检测 SLA 不因钉住而劣化。
	quotaPinned := false
	if d, ok := quotaResetAlignedBackoff(hbCtx, s.worker.db, credID, direct); ok {
		backoff = d
		quotaPinned = true
	}
	// 2026-08-13: 常用模型失败回退缩短（probe.featured_backoff_multiplier，默认
	// 50% → 更快重试恢复）；非常用按标准 7 步链。仅影响失败后的下次重试间隔，
	// 不降低探测深度（仍走 direct+gateway 双轮）。
	// Audit fix #6: clamp to ≥5s — at pct=1 the first rung (5s) would truncate
	// to 0s and produce a busy retry loop; the spec Min is 20 (enforced there),
	// but a defensive floor here guards against future chain rungs <5s.
	// 2026-09-17: a confirmed model-not-served 404 must NOT be shortened — the
	// multiplier exists to re-verify transient failures faster, and halving a
	// catalog-mismatch horizon just re-churns the 404. 2026-09-25: the same
	// protection extends to every protocol-shaped failure (contract mismatch
	// parked at 6h by probeBackoffForDirectOutcome must not be shortened back
	// into a churn loop).
	if globalIsFeaturedModel(model, "") && !isModelNotServedProbeError(errCode) && direct.rootCause != ProbeRootCauseProtocol && !quotaPinned && !quotaFamily {
		if pct := settings.GetPlatformInt("probe.featured_backoff_multiplier", 50); pct > 0 && pct < 100 {
			scaled := time.Duration(float64(backoff) * float64(pct) / 100.0)
			if scaled < 5*time.Second {
				scaled = 5 * time.Second
			}
			backoff = scaled
		}
	}
	// 2026-09-17 (R39): a gateway-side error (decrypt/endpoint build) is this
	// instance's config problem, not pair unhealthiness — pace the queue path
	// at the fixed gateway-side delay exactly like the legacy runOne ladder,
	// overriding both the chained ladder and the featured multiplier.
	if isGatewaySideProbeError(errCode) {
		backoff = nodeProbeGatewaySideRetryDelay
	}
	nextSec := int(backoff.Seconds())
	if nextSec <= 0 {
		nextSec = 5 // defensive floor for sub-second backoff (audit #6)
	}
	// 2026-09-25: operator-facing "协议还是节点" verdict for the node-verdict
	// round (counter fires per round in emitProbe).
	logProbeRoundRootCause("direct", direct)
	// Mirror the legacy runOne success-branch warn: a parked (healthy) node
	// with a failing gateway round must still surface the gateway anomaly.
	if success && (!gw.ok || !gateway.pinned) {
		slog.Warn("probe_service: direct round healthy, gateway round degraded — node parked, gateway anomaly not laddered",
			"credential_id", credID, "model", model,
			"gateway_ok", gw.ok, "gateway_pinned", gateway.pinned,
			"gateway_err_code", gw.errCode, "gateway_root_cause", gw.rootCause)
	}

	// Mirror into node_probe_state for backward compat with existing dashboard /
	// recovery readers during the transition (C11 will drop this).
	if err := probeRunContextErr(ctx, hbCtx, task); err != nil {
		// applyOutcome already ran above. If lease was lost, skip mirror +
		// notify + audit (insertAuditRowWithLeaseCheck also guards). Bail
		// with a success-shaped no-op result.
		if errors.Is(err, ErrProbeLeaseLost) && ctx.Err() == nil {
			return ProbeQueueResult{Status: ProbeQueueSuccess, ReasonCode: "lease_lost_during_run"}, nil
		}
		return ProbeQueueResult{}, err
	}
	// 2026-11-07（R4 竞态收口）：成功镜写的 last_attempt_at 用**证据时刻**
	// （direct 轮完成）而不是记账时刻 —— 落在 (证据, 记账) 窗口内的业务拉黑
	// 是更新的证据，须存活且不被 R4 审计误判；失败镜写沿用完成时刻 now。
	mirrorNow := now
	if success {
		mirrorNow = directDone
	}
	s.worker.mirrorNodeProbeState(hbCtx, credID, model, attempt, success, direct, gw, mirrorNow, backoff)

	if direct.ok {
		s.worker.notifyAutoRouteRefresh(hbCtx, credID)
	} else {
		if s.worker.modelQualityTrigger != nil && attempt >= 2 {
			s.worker.modelQualityTrigger(credID, model, attempt)
		}
	}

	// Persist the audit row. Errors are surfaced (NOT swallowed) so the
	// operator can detect a missing migration / schema drift / DB outage
	// without staring at a frozen audit table. The worker still calls
	// ProbeQueue.Complete afterwards because side effects were already
	// applied; the error only escapes so it is logged + counted.
	auditErr := s.insertAuditRowWithLeaseCheck(ctx, hbCtx, task, credID, model, triggerKind, attempt, nextSec, direct, gw, success, startedAt, now, durationMs)
	if auditErr != nil {
		auditPersistFailedTotal.WithLabelValues(task.Source).Inc()
	}

	// 2026-09-25: a direct-verified node settles the task terminal — NO
	// NextRunAt, so the queue worker cannot re-arm a healthy node. When the
	// gateway round degraded, the reason rides along as observability-only
	// metadata (the same settle shape as probe_out_of_scope / lease_lost):
	// dashboards keep the "why is last_gateway_ok false" answer without the
	// queue mistaking it for a node failure.
	successResult := func() ProbeQueueResult {
		res := ProbeQueueResult{
			Status:     ProbeQueueSuccess,
			HTTPStatus: direct.httpStatus,
			LatencyMs:  direct.latencyMs,
		}
		if !gateway.pinned {
			res.ReasonCode = "gateway_pin_unsupported"
			res.ReasonDetail = gw.errDetail
		} else if !gw.ok {
			res.ReasonCode = "gateway_round_degraded"
			res.ReasonDetail = fmt.Sprintf("%s: %s", gw.errCode, gw.errDetail)
		}
		return res
	}

	// Build the queue result. On success the task is terminal; on failure the
	// queue worker re-arms in-place up to max_attempts using next_run_at.
	if auditErr != nil {
		// Side effects already applied — still settle the queue row so the
		// lease is released and the task is not retried. AuditErr is returned
		// so the caller can emit metric + log + alert.
		//
		// Two distinct failure modes must be distinguishable to the caller:
		//   - errors.Is(auditErr, ErrProbeLeaseLost)  → another worker took
		//     over; drop queue Complete as a no-op. Bubble the error up
		//     unwrapped (still tagged with context) so the worker can
		//     errors.Is it without surprises.
		//   - everything else (pgx / CHECK rejection / DB outage) → wrap
		//     with ErrProbeAuditPersistFailed so the operator / alert
		//     path can detect the audit freeze.
		var wrappedErr error
		switch {
		case errors.Is(auditErr, ErrProbeLeaseLost):
			wrappedErr = fmt.Errorf("%w (queue_id=%d cred=%d model=%s)", ErrProbeLeaseLost, task.ID, credID, model)
		default:
			wrappedErr = fmt.Errorf("%w (queue_id=%d cred=%d model=%s): %v", ErrProbeAuditPersistFailed, task.ID, credID, model, auditErr)
		}
		if success {
			return successResult(), wrappedErr
		}
		nextRetryAt := now.Add(backoff)
		return ProbeQueueResult{
			Status:       ProbeQueueFailed,
			ReasonCode:   errCode,
			ReasonDetail: firstErrDetailString(direct, gw),
			HTTPStatus:   queueHTTPStatus,
			LatencyMs:    queueLatencyMs,
			NextRunAt:    &nextRetryAt,
		}, wrappedErr
	}

	if success {
		return successResult(), nil
	}
	nextRetryAt := now.Add(backoff)
	return ProbeQueueResult{
		Status:       ProbeQueueFailed,
		ReasonCode:   errCode,
		ReasonDetail: firstErrDetailString(direct, gw),
		HTTPStatus:   queueHTTPStatus,
		LatencyMs:    queueLatencyMs,
		NextRunAt:    &nextRetryAt,
	}, nil
}

// probeRunContextErr translates cancellation of the heartbeat context into a
// typed error while preserving the caller's cancellation. The heartbeat context
// is the context used by all probe and side-effect operations.
func probeRunContextErr(parent, heartbeat context.Context, task ProbeQueueTask) error {
	if err := parent.Err(); err != nil {
		return err
	}
	if err := heartbeat.Err(); err != nil {
		cause := context.Cause(heartbeat)
		if cause == nil {
			cause = err
		}
		if errors.Is(cause, ErrProbeLeaseLost) {
			return fmt.Errorf("%w (queue_id=%d)", ErrProbeLeaseLost, task.ID)
		}
		return fmt.Errorf("%w (queue_id=%d): %v", ErrProbeHeartbeatFailed, task.ID, cause)
	}
	return nil
}

// startLeaseHeartbeat launches a goroutine that refreshes the lease window
// every ProbeQueueHeartbeatInterval. The returned context is cancelled by
// the returned cancel function so the heartbeat stops as soon as Run() is
// about to return. If no queue is wired (tests), this returns ctx and a
// no-op cancel.
func (s *ProbeService) startLeaseHeartbeat(parent context.Context, task ProbeQueueTask) (context.Context, context.CancelFunc) {
	if s == nil || s.queue == nil || task.LeaseToken == "" {
		return parent, func() {}
	}
	hbCtx, cancelCause := context.WithCancelCause(parent)
	cancel := func() { cancelCause(nil) }
	extend := s.heartbeatFn
	if extend == nil {
		extend = s.queue.ExtendLease
	}
	SpawnLoop(hbCtx, "probe_service.heartbeat", func(context.Context) {
		ticker := time.NewTicker(ProbeQueueHeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				if err := extend(hbCtx, task, ProbeQueueLeaseDefault); err != nil {
					// ErrProbeLeaseLost means another worker has already
					// reclaimed this task. Stop heartbeating immediately and
					// cancel the run context so Run() bails before writing
					// side effects that the new owner may also be writing.
					if errors.Is(err, ErrProbeLeaseLost) {
						leaseLostTotal.WithLabelValues("probe_service").Inc()
					} else {
						slog.Warn("probe_service: lease heartbeat failed", "queue_id", task.ID, "error", err)
					}
					slog.Warn("probe_service: lease heartbeat stopped — bailing to avoid double-settlement",
						"queue_id", task.ID, "error", err)
					if errors.Is(err, ErrProbeLeaseLost) {
						cancelCause(ErrProbeLeaseLost)
					} else {
						cancelCause(fmt.Errorf("%w: %v", ErrProbeHeartbeatFailed, err))
					}
					return
				}
				heartbeatExtendedTotal.WithLabelValues("probe_service").Inc()
			}
		}
	})
	return hbCtx, cancel
}

// insertAuditRowWithLeaseCheck writes the audit row, but first verifies that
// the worker still holds the lease (cheap SELECT). If the lease was already
// reclaimed, returns ErrProbeLeaseLost without writing the audit row so we
// don't double-attribute (cred, model) outcomes to two workers. Otherwise the
// pgx Exec error is returned to the caller, which logs + alerts.
//
// Why the lease check first: a heartbeat that fired in the gap between the
// last round and the audit insert can already be late, in which case the
// second owner may be writing its own audit row. Inserting ours would
// produce two rows for the same (queue_id, attempt) which downstream joins
// (v_probe_queue_snapshot) cannot disambiguate.
func (s *ProbeService) insertAuditRowWithLeaseCheck(ctx, hbCtx context.Context, task ProbeQueueTask, credID int, model, triggerKind string,
	attempt, nextSec int, direct, gw nodeProbeRoundResult, success bool, startedAt, now time.Time, durationMs int) error {
	if s == nil || s.worker == nil {
		return nil
	}
	if s.queue != nil && task.LeaseToken != "" {
		check := s.leaseCheckFn
		if check == nil {
			check = s.queue.OwnsLease
		}
		owned, err := check(hbCtx, task)
		if err != nil {
			slog.Warn("probe_service: lease ownership check failed — skipping audit insert",
				"queue_id", task.ID, "error", err)
			return fmt.Errorf("lease check: %w", err)
		}
		if !owned {
			leaseLostTotal.WithLabelValues("probe_service_audit").Inc()
			slog.Warn("probe_service: lease no longer owned — skipping audit insert to avoid double attribution",
				"queue_id", task.ID, "credential_id", credID, "model", model)
			return ErrProbeLeaseLost
		}
	}
	return s.worker.insertNodeProbeRun(ctx, credID, model, triggerKind, attempt, nextSec,
		direct, gw, success, startedAt, now, durationMs)
}

func (s *ProbeService) directRound(ctx context.Context, credID int, model string) nodeProbeRoundResult {
	if s.directRoundFn != nil {
		return s.directRoundFn(ctx, credID, model)
	}
	return s.worker.probeDirect(ctx, credID, model)
}

// gatewayRound runs the gateway probe round, preferring the executor's pinned
// round (X-LLM-Pin-Credential -> exact node) when configured. The legacy result
// is explicit about its lack of attribution so it can never recover the node.
func (s *ProbeService) gatewayRound(ctx context.Context, credID int, model string) gatewayProbeResult {
	if s.gatewayRoundFn != nil {
		return s.gatewayRoundFn(ctx, credID, model)
	}
	target := &ProbeTarget{CredentialID: credID, RawModel: model}
	if s.executor != nil && s.executor.GatewayEnabled() {
		pr := s.executor.RunGateway(ctx, target)
		return gatewayProbeResult{round: probeResultToRound(model, pr), pinned: true}
	}
	if s.worker != nil && s.worker.client != nil && s.worker.baseURL != "" {
		fallback := NewActiveProbeExecutor(nil, nil, nil, 0)
		fallback.SetGateway(s.worker.baseURL, s.worker.apiKey, s.worker.client)
		pr := fallback.RunGateway(ctx, target)
		return gatewayProbeResult{round: probeResultToRound(model, pr), pinned: true}
	}
	return gatewayProbeResult{round: nodeProbeRoundResult{
		errCode:   "gateway_pin_unsupported",
		errDetail: "legacy gateway probe cannot prove credential attribution",
		rootCause: ProbeRootCauseGateway,
	}, pinned: false}
}

func (s *ProbeService) applyOutcome(ctx context.Context, outcome probeOutcome) {
	if outcome.direct.observationOnly {
		return
	}
	if s.applyOutcomeFn != nil {
		s.applyOutcomeFn(ctx, outcome)
		return
	}
	if outcome.direct.ok {
		s.worker.updateBindingAvailability(ctx, outcome.credentialID, outcome.model, true, "", 0, "", outcome.evidenceAt, quotaVerdict{})
		if s.worker.db != nil {
			s.worker.updateCredentialHealth(ctx, outcome.credentialID)
		}
		s.worker.updateObservedState(ctx, outcome.credentialID, outcome.model, true, "", time.Now())
		if s.worker.recordCircuitSuccess != nil {
			// outcome.model 是绑定级模型名（mo.raw_model_name），与请求路径
			// 准入所用的 offer 身份一致（★ P0-a 2026-11-19 审计轮）。
			s.worker.recordCircuitSuccess(outcome.direct.providerID, outcome.credentialID, outcome.model)
		}
	} else {
		errCode := "gateway_probe_failed"
		if code := firstErrCode(outcome.direct, outcome.gateway); code != nil && *code != "" {
			errCode = *code
		}
		// 2026-09-17: gateway-side errors (decrypt/endpoint build) describe
		// this instance's config, not the pair's upstream health — never write
		// them to the shared availability surfaces. updateBindingAvailability
		// refuses these errCodes internally; guard observed state here too.
		// R40 豁免：decrypt 形且实例解密熔断未跳闸 = 单凭据密文损坏（跟随
		// 凭据而非实例），放行到真实不可用写入（R39 §三#3）。
		if isGatewaySideProbeError(errCode) && !s.worker.credentialSpecificDecryptFailure(outcome.direct.errDetail) {
			slog.Error("probe_service: gateway-side probe error — not updating availability",
				"credential_id", outcome.credentialID,
				"model", outcome.model,
				"err_code", errCode)
		} else {
			// 2026-09-17: the binding write and the observed-state cool window
			// must agree. A direct-round 404 confirmed twice escalates to the
			// model-not-served horizon (6h) instead of the generic 5 minutes,
			// so the pair stops flapping unavailable→cooldown→re-probe→404.
			// The errCode handed down is the DIRECT round's when present —
			// only direct evidence can convict the pair.
			directErrCode := errCode
			if outcome.direct.errCode != "" && outcome.direct.errCode != "none" {
				directErrCode = outcome.direct.errCode
			}
			// ★ 2026-11-20（节点探测能力轮）：配额族裁决要**凭据级**落账，
			//   否则凭据面仍显示 ready/ok（=「节点正常」）而模型不可路由
			//   （211 实测：apiclaude 凭据 56 对 claude-sonnet-5-5 回 403
			//   INSUFFICIENT_BALANCE，业务面停用凭据、探针面只拉黑绑定 ⇒
			//   两个面给出矛盾的答案）。冷却时长同步走 quotaVerdict 口径，
			//   与探针自己的下一跳同源（绑定面不再写「5 分钟」假账）。
			verdict, isQuota := probeQuotaVerdict(outcome.direct)
			s.worker.updateBindingAvailability(ctx, outcome.credentialID, outcome.model, false, directErrCode, outcome.attempt, outcome.direct.errDetail, time.Time{}, verdict)
			_, horizon := unavailableBindingHorizonForKind(directErrCode, verdict, outcome.attempt)
			s.worker.updateObservedState(ctx, outcome.credentialID, outcome.model, false, directErrCode, time.Now().Add(horizon))
			// ★ 两次连续配额族失败才给凭据定罪（探针是合成流量）。
			if isQuota && outcome.attempt >= 2 {
				s.worker.updateCredentialQuotaSurface(ctx, outcome.credentialID, verdict.kind, outcome.direct.errDetail)
			}
			// ★ 2026-11-20 L1 收口：鉴权族也写凭据面（availability_state='auth_failed' +
			//   15 分钟恢复窗口），同样要求两次连续失败。
			kind := probeOutcomeKind(outcome.direct)
			if isAuthProbeKind(kind) && outcome.attempt >= 2 {
				s.worker.updateCredentialAuthSurface(ctx, outcome.credentialID, kind, outcome.direct.errDetail)
			}
		}
	}
	if s.worker.invalidateCandidateCache != nil {
		s.worker.invalidateCandidateCache(outcome.credentialID)
	}
}

// probeResultToRound converts an executor ProbeResult into the worker's round
// shape so the audit/side-effect code stays unified across both gateway paths.
func probeResultToRound(model string, pr *ProbeResult) nodeProbeRoundResult {
	r := nodeProbeRoundResult{
		ok:            pr != nil && pr.Status == ProbeStatusSuccess,
		httpStatus:    0,
		errCode:       "none",
		outboundModel: model,
	}
	if pr == nil {
		r.errCode = "gateway_not_configured"
		return r
	}
	r.httpStatus = pr.HTTPStatus
	r.observationOnly = pr.ObservationOnly
	r.latencyMs = pr.LatencyMs
	r.requestURL = pr.RequestURL
	r.requestBody = pr.RequestBody
	r.responseBody = pr.ResponseBody
	r.timedOut = pr.Status == ProbeStatusTimeout
	if !r.ok {
		if pr.ErrCode != "" {
			r.errCode = pr.ErrCode
		} else {
			r.errCode = string(pr.Status)
		}
		r.errDetail = pr.ErrMsg
		// 2026-09-25: classify when the producer didn't (legacy executor
		// rounds carry no RootCause yet). errCode+status+body preview are the
		// same evidence probeDirect classifies from. 2026-09-26: gateway-round
		// specific classifier — loopback transport failures are this
		// instance's fault (see classifyGatewayRoundRootCause).
		r.rootCause = ProbeRootCause(pr.RootCause)
		if r.rootCause == "" && !r.observationOnly {
			r.rootCause = classifyGatewayRoundRootCause(r.errCode, r.httpStatus, r.responseBody)
		}
	}
	return r
}

// firstErrDetailString is the string form of firstErrDetail (nil-safe).
func firstErrDetailString(a, b nodeProbeRoundResult) string {
	if d := firstErrDetail(a, b); d != nil {
		return *d
	}
	return ""
}

// --- NodeProbeWorker helpers extracted from runOne for reuse by ProbeService ---
// These are thin wrappers so the side-effect/audit SQL lives in one place
// (node_probe.go) and both the legacy cycle() path and the queue path share it.

// deleteNodeProbeState drops a node_probe_state row (orphan cleanup and the
// necessity skip path). Best-effort: the DELETE error is logged here AND
// returned, so callers that care about the churn a surviving row causes
// (deleteNodeProbeStateMirror's bounded retry) can react.
func (w *NodeProbeWorker) deleteNodeProbeState(ctx context.Context, credID int, model string) error {
	if w.db == nil {
		return nil
	}
	if _, err := w.db.Exec(ctx, `DELETE FROM node_probe_state WHERE credential_id = $1 AND raw_model_name = $2`,
		credID, model); err != nil {
		slog.Warn("probe_service: failed to drop orphan state row",
			"credential_id", credID, "model", model, "error", err)
		return err
	}
	return nil
}

func (w *NodeProbeWorker) notifyAutoRouteRefresh(ctx context.Context, credID int) {
	if w.db == nil {
		return
	}
	bgCtx, bgCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer bgCancel()
	if _, err := w.db.Exec(bgCtx, "SELECT pg_notify('auto_route_refresh', $1)", fmt.Sprintf("credentials:UPDATE:%d", credID)); err != nil {
		slog.Warn("probe_service: pg_notify auto_route_refresh failed", "credential_id", credID, "error", err)
	}
}

// nodeProbeMirrorWriteRetryDelay is the pause before the one immediate
// mirror-write retry (P1-D, audit 2026-10-28 §4). Same shape — and same
// reasoning — as probeNecessityMirrorDeleteRetryDelay: transient DB faults
// (lock wait, pooled-connection blip) dominate the failure mass, so one
// bounded in-cycle retry absorbs them; a still-failing write escalates to
// llmgw_node_probe_mirror_write_failed_total + an ERROR log rather than
// being retried forever. A var (not const) so tests can shrink it.
var nodeProbeMirrorWriteRetryDelay = 200 * time.Millisecond

// nodeProbeMirrorWriteSustainedStreak = from which consecutive-failure count
// the log wording switches to "sustained outage" (ursm_persist_alert.go
// parity: one failure may be a blip; a streak means the backoff ladder is
// being bypassed for every pair on every probe).
const nodeProbeMirrorWriteSustainedStreak = 3

// nodeProbeMirrorWriteStreak counts consecutive mirror-write failures across
// both branches; reset to 0 on the first success. Guarded by the worker's
// own usage pattern (mirror writes are serialized per worker round).
var nodeProbeMirrorWriteStreak atomic.Int64

// nodeProbeMirrorWriteEscalation decides how one mirror-write failure is
// logged (extracted so tests can pin the wording ladder without a DB —
// same "测函数不测接线" lesson as ursm_persist_alert.go). streak is the
// inclusive consecutive count; sustained outages must read differently
// from single blips so alert rules can grade them.
func nodeProbeMirrorWriteEscalation(streak int64, branch string) (slog.Level, string) {
	if streak >= nodeProbeMirrorWriteSustainedStreak {
		return slog.LevelError,
			"node_probe_worker: mirror write FAILED CONTINUOUSLY (backoff ladder unadvanced — pairs re-fire every pump tick until writes recover)"
	}
	return slog.LevelError, "node_probe_worker: mirror " + branch + " write failed after immediate retry (ladder for this pair is unadvanced; next probe rewrites it)"
}

// execMirrorWrite runs one mirror UPDATE with the P1-D bounded-retry
// wrapper: metrics + streak + graded ERROR logs, no silent Warn.
func (w *NodeProbeWorker) execMirrorWrite(ctx context.Context, branch, summary string, exec func() error) {
	err := exec()
	if err == nil {
		if nodeProbeMirrorWriteStreak.Swap(0) > 0 {
			slog.InfoContext(ctx, "node_probe_worker: mirror write recovered",
				"branch", branch)
		}
		return
	}
	// One bounded immediate retry absorbs transient faults in-cycle.
	select {
	case <-time.After(nodeProbeMirrorWriteRetryDelay):
	case <-ctx.Done():
		nodeProbeMirrorWriteRetriesTotal.Inc()
		nodeProbeMirrorWriteFailuresTotal.WithLabelValues(branch).Inc()
		streak := nodeProbeMirrorWriteStreak.Add(1)
		nodeProbeMirrorWriteFailureStreak.Set(float64(streak))
		slog.ErrorContext(ctx, "node_probe_worker: mirror write retry abandoned — context done",
			"branch", branch, "credential_model", summary, "streak", streak,
			"write_error", err.Error(), "ctx_error", ctx.Err())
		return
	}
	nodeProbeMirrorWriteRetriesTotal.Inc()
	if err = exec(); err == nil {
		if nodeProbeMirrorWriteStreak.Swap(0) > 0 {
			slog.InfoContext(ctx, "node_probe_worker: mirror write recovered after retry",
				"branch", branch)
		}
		return
	}
	nodeProbeMirrorWriteFailuresTotal.WithLabelValues(branch).Inc()
	streak := nodeProbeMirrorWriteStreak.Add(1)
	nodeProbeMirrorWriteFailureStreak.Set(float64(streak))
	lvl, msg := nodeProbeMirrorWriteEscalation(streak, branch)
	slog.Log(ctx, lvl, msg,
		"branch", branch, "credential_model", summary, "streak", streak, "error", err)
}

// mirrorNodeProbeState writes the success-reset / failure-backoff UPDATE to
// node_probe_state so legacy dashboard + recovery readers stay consistent
// during the transition (queue row remains the primary state).
//
// ★ R149 轮：写失败**不再静默吞掉**。实测证明这条路径会「看起来跑了、
// 却没落地」：探针失败的结果若没写进 node_probe_state，路由闸门那一列
// （next_retry_at）就只剩 pump 的 45 秒投递 holdoff 在推进 ⇒ 5 分钟/6 小时
// 的退避阶梯被架空 ⇒ 上游长期不可用时该 (凭据×模型) 每 45~60 秒就被重新
// 放回候选池。
// ★ P1-D 轮（audit 2026-10-28 §4）：R149 只把 Warn 留在了日志里 ——
// 「WARN 不是告警」（ursm_persist_alert.go 的 701 次/62 小时教训）。本轮把
// 写失败升级为：指标（retry/failed/streak）+ 有限重试（1 次 in-cycle）+
// 分级 ERROR（连续 3 次起改用「持续停摆」措辞）。路由行为仍不改变。
func (w *NodeProbeWorker) mirrorNodeProbeState(ctx context.Context, credID int, model string, attempt int, success bool,
	direct, gw nodeProbeRoundResult, now time.Time, backoff time.Duration) {
	if direct.observationOnly {
		return
	}
	if w.db == nil {
		return
	}
	if success {
		// 2026-09-20 probe-volume policy: park 30 days instead of re-arming
		// +1h — a probe success must not schedule the next probe. A new real
		// failure re-arms via Submit's healthy-parked branch (+5s).
		// 2026-09-25 (对健康节点零探测): last_err_code stays NULL — parking a
		// gateway-round failure code here would keep the direct-verified row
		// out of the healthy-parked shape and feed the stale-state
		// reconciler / pump an endless "error" that is not the node's. The
		// gateway outcome stays visible via last_gateway_ok = gw.ok.
		w.execMirrorWrite(ctx, "success", fmt.Sprintf("%d|%s", credID, model), func() error {
			_, err := w.db.Exec(ctx, `
				UPDATE node_probe_state SET
					consecutive_failures = 0,
					consecutive_successes = consecutive_successes + 1,
					-- 2026-11-07（R4 竞态收口）：last_attempt_at = 证据时刻（探测
					-- 直连轮完成 / 业务成功时刻），不是本记账语句的 now() ——
					-- R4 审计的时序判据（unavailable_at <= last_attempt_at）必须
					-- 度量「拉黑 vs 证据」，而不是「拉黑 vs 记账」，否则落在
					-- (证据, 记账) 窗口内的合法业务拉黑会被误判为 write-through
					-- 缺口。
					last_attempt_at = $4,
					next_retry_at = now() + interval '30 days',
					next_retry_seconds = 2592000,
					-- ★ 2026-11-17（节点状态漂移轮）：paused 必须**保留**。
					-- 运维手工下线写的是 paused=TRUE + last_err_code='manual_offline'
					-- （admin/credential_monitor.go 的 manual_offline 分支）⇒
					-- 探针成功把它清成 FALSE ⇒ 该行重新进入 pump 的候选集
					-- （pumpDueStatesSQL 要求 paused=FALSE）⇒ **运维的下线被一次
					-- 在途探测任务悄悄撤销**。业务成功腿（node_probe.go 的
					-- MarkNodeProbeHealthy）早就保留 paused ⇒ 这里对齐同一口径。
					paused = node_probe_state.paused,
					last_direct_ok = TRUE,
					last_gateway_ok = $3,
					-- 手工下线的标记同样必须保留：兼容视图的
					-- 「paused AND last_err_code='manual_offline' → unknown」
					-- 这一支依赖它，清掉就变成 healthy_confirmed ⇒ 运维面
					-- 看不到「这个节点是人工下线的」。
					last_err_code = CASE
						WHEN node_probe_state.paused AND node_probe_state.last_err_code = 'manual_offline'
						THEN node_probe_state.last_err_code
						ELSE NULL END,
					last_err_detail = CASE
						WHEN node_probe_state.paused AND node_probe_state.last_err_code = 'manual_offline'
						THEN node_probe_state.last_err_detail
						ELSE NULL END,
					in_flight_until = NULL,
					updated_at = now()
				WHERE credential_id = $1 AND raw_model_name = $2`, credID, model, gw.ok, now)
			return err
		})
		return
	}
	// 2026-09-17 (R39): mirror the legacy runOne ladder's gateway-side guard —
	// an endpoint/request build failure is THIS instance's config problem
	// (e.g. it cannot decrypt credentials), not pair unhealthiness. Without
	// the CASE WHEN below, a wrong-key instance rescheduling its own durable
	// queue tasks advanced consecutive_failures on the SHARED row until
	// v_node_probe_state_compat projected broken_confirmed (cf>=3) and
	// brokenPairExcludeSQL excluded the pair from routing cluster-wide.
	gatewaySide := false
	if c := firstErrCode(direct, gw); c != nil {
		gatewaySide = isGatewaySideProbeError(*c)
	}
	nextRetryAt := now.Add(backoff)
	nextSec := int(backoff.Seconds())
	// ★ 2026-11-07（探测浪费根修轮 · W9）：失败镜像改 **upsert**（非 gateway-side
	//   失败才建行）。原实现是纯 UPDATE —— 队列模式下没有任何写点创建
	//   node_probe_state 行（legacy Submit 的 upsert 在队列模式不跑；
	//   MarkNodeProbeHealthy 只在业务成功时建行）⇒ 从未被业务触达过的对
	//   （211 实测：凭据 35 族，cf=-1）永远没有行 ⇒ cf 不累积 ⇒ attempt 恒为
	//   任务代内计数（1..7）⇒ 持续失败升级永不触发，每次恢复事件翻转都从
	//   梯底重开一代。gateway-side 失败保持**不建行**（R39 语义：实例的配置
	//   问题不是对的健康信号，不该在这个共享面上留证据）。
	if gatewaySide {
		w.execMirrorWrite(ctx, "failure", fmt.Sprintf("%d|%s", credID, model), func() error {
			_, err := w.db.Exec(ctx, `
				UPDATE node_probe_state SET
					consecutive_failures = CASE WHEN $10::boolean THEN node_probe_state.consecutive_failures ELSE $3 END,
					consecutive_successes = 0,
					last_attempt_at = now(),
					next_retry_at = $4,
					next_retry_seconds = $5,
					last_direct_ok = $6,
					last_gateway_ok = $7,
					last_err_code = $8,
					last_err_detail = $9,
					in_flight_until = NULL,
					updated_at = now()
				WHERE credential_id = $1 AND raw_model_name = $2`,
				credID, model, attempt, nextRetryAt, nextSec,
				direct.ok, gw.ok, firstErrCode(direct, gw), firstErrDetail(direct, gw), gatewaySide)
			return err
		})
		return
	}
	w.execMirrorWrite(ctx, "failure", fmt.Sprintf("%d|%s", credID, model), func() error {
		_, err := w.db.Exec(ctx, `
			INSERT INTO node_probe_state (
				credential_id, raw_model_name,
				consecutive_failures, consecutive_successes,
				last_attempt_at, next_retry_at, next_retry_seconds,
				paused, in_flight_until,
				last_direct_ok, last_gateway_ok,
				last_err_code, last_err_detail,
				updated_at
			) VALUES ($1, $2, $3, 0, now(), $4, $5, FALSE, NULL, $6, $7, $8, $9, now())
			ON CONFLICT (credential_id, raw_model_name) DO UPDATE SET
				-- ★ 2026-11-17（12h 审计 D2）：**人工下线标记不得被失败臂抹掉**。
				--   本臂是队列模式下的活写点（mirrorNodeProbeState），此前
				--   last_err_code = $8 无条件覆盖 ⇒ 管理端手工下线的行
				--   （paused + last_err_code='manual_offline'）一旦有探测失败回写，
				--   标记就没了 ⇒ v_node_probe_state_compat
				--   （paused AND last_err_code='manual_offline' → 'unknown'）
				--   不再命中 ⇒ 节点从「人工下线」翻成 suspicious/broken_confirmed。
				--   5453fbb1d 只补了 legacy 臂（nodeProbeSubmitUpsertSQL，默认不活），
				--   活失败臂仍是缺口 ⇒ 这里按同一判据补齐。
				--   ★ 同时不动计数：与 legacy 臂同口径，避免下线标记被「洗成新周期」。
				consecutive_failures = CASE
					WHEN node_probe_state.paused = TRUE AND node_probe_state.last_err_code = 'manual_offline'
					THEN node_probe_state.consecutive_failures
					ELSE $3
				END,
				consecutive_successes = 0,
				last_attempt_at = now(),
				next_retry_at = $4,
				next_retry_seconds = $5,
				last_direct_ok = $6,
				last_gateway_ok = $7,
				last_err_code = CASE
					WHEN node_probe_state.paused = TRUE AND node_probe_state.last_err_code = 'manual_offline'
					THEN node_probe_state.last_err_code
					ELSE $8
				END,
				last_err_detail = $9,
				in_flight_until = NULL,
				updated_at = now()`,
			credID, model, attempt, nextRetryAt, nextSec,
			direct.ok, gw.ok, firstErrCode(direct, gw), firstErrDetail(direct, gw))
		return err
	})
}

// insertNodeProbeRun writes the forensic audit row (mirrors runOne's INSERT).
// The pre-fix version swallowed the pgx Exec error (_, _ = ...). 2026-08-18
// Agent B: errors are returned to the caller so the audit gap shows up in
// metrics + logs + dashboards (the 2026-08-17 13:45 freeze was caused by this
// silent swallow + a CHECK constraint that rejected unified-queue sources).
func (w *NodeProbeWorker) insertNodeProbeRun(ctx context.Context, credID int, model, triggerKind string,
	attempt, nextSec int, direct, gw nodeProbeRoundResult, success bool, startedAt, now time.Time, durationMs int) error {
	// Same auditDB seam as emitSyncAudit: auditDB (interface, mockable) first,
	// falling back to the pool. In production they are the same pool.
	// Note: a nil *pgxpool.Pool assigned to the interface is non-nil, so the
	// pool must be nil-checked before the assignment.
	auditDB := w.auditDB
	if auditDB == nil {
		if w.db == nil {
			return nil
		}
		auditDB = w.db
	}
	if auditDB == nil {
		return nil
	}
	// R12 P2: keep the audit column inside the attempt_check domain (1..7).
	attempt = clampAuditAttempt(attempt)
	requestHeadersJSON := probeHeadersJSON(direct.requestHeaders)
	timeoutAtMs := 0
	if direct.errCode == "network_error" && direct.latencyMs >= 14900 {
		timeoutAtMs = direct.latencyMs
	}
	_, err := auditDB.Exec(ctx, `
		INSERT INTO node_probe_runs (
			credential_id, raw_model_name, trigger_kind, attempt, next_retry_seconds,
			direct_ok, direct_http_status, direct_err_code, direct_latency_ms, direct_err_detail,
			gateway_ok, gateway_http_status, gateway_err_code, gateway_latency_ms, gateway_err_detail,
			success, started_at, completed_at, duration_ms,
			api_model, outbound_model, provider_id,
			request_url, request_headers, request_body, response_body,
			timeout_at_ms, via_proxy
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9, $10,
			$11, $12, $13, $14, $15,
			$16, $17, $18, $19,
			$20, $21, $22,
			$23, $24::text::jsonb, $25, $26,
			$27, $28
		)`,
		credID, model, triggerKind, attempt, nextSec,
		direct.ok, direct.httpStatus, direct.errCode, direct.latencyMs, direct.errDetail,
		gw.ok, gw.httpStatus, gw.errCode, gw.latencyMs, gw.errDetail,
		success, startedAt, now, durationMs,
		model, direct.outboundModel, direct.providerID,
		direct.requestURL, requestHeadersJSON, direct.requestBody, direct.responseBody,
		timeoutAtMs, direct.viaProxy,
	)
	if err != nil {
		// Caller already increments the metric and wraps with
		// ErrProbeAuditPersistFailed; here we just surface the raw pgx error
		// with enough context for the operator to triage (likely CHECK
		// rejection / DB outage / unique violation).
		slog.Error("probe_service: node_probe_runs audit insert failed",
			"credential_id", credID, "model", model, "trigger_kind", triggerKind, "error", err)
		return err
	}
	return nil
}
