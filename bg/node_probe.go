// Package bg — node_probe.go
//
// NodeProbeWorker is the new error-triggered node-probe worker mandated
// by the 2026-07-14 spec rewrite.  It supersedes
//   - bg/credential_probe_v2.go         (1h cycle)
//   - bg/model_probe.go                 (5min cycle + consensus)
//   - bg/model_probe_suspicious.go      (2min cycle)
//   - bg/active_probe_worker.go         (5s..15m backoff)
//
// Cadence
// ───────
// Error-triggered.  State machine per (credential_id, raw_model_name)
// lives in node_probe_state.  Backoff ladder:
//
//	attempt 1 → +5s     (immediate on first failure)
//	attempt 2 → +30s
//	attempt 3 → +60s
//	attempt 4 → +5m
//	attempt 5 → +1h
//	attempt 6 → +2h
//	attempt 7+→ +6h    (ladder cap since 2026-07-24, bg/probe_backoff.go;
//	                    rows keep ticking forever — "paused" was removed
//	                    from this mode, only Submit's ON CONFLICT re-arms)
//
// After attempt 7 the row keeps probing on the 6h cadence; the ladder
// resets when the NEXT REAL FAILURE for the same
// (credential, model) arrives — Submit's ON CONFLICT un-pauses it and
// resets the ladder (broken_probe_reviver only touches the legacy
// model_probe_state table, and is a no-op under this new probe mode since
// R36).
//
// Two rounds per attempt
// ──────────────────────
//  1. direct  — POST the upstream provider's base URL using the
//     decrypted credential, mirroring the "isolate_upstream"
//     call in bg/self_check_worker.go.  Verifies the
//     upstream is actually serving traffic.
//  2. gateway — POST the local gateway with the system API key.
//     Verifies the credential is wired into routing and
//     the gateway-side plugins (auth, transform, billing,
//     rate-limit) are not blocking the path.
//
// The direct round is the source of truth for node availability: a
// direct success restores the binding even when the pinned gateway round
// fails (2026-09-08 — gateway-side pin/URSM failures used to keep a healthy
// upstream red). Both rounds must succeed (HTTP 200 + a tool call echo)
// for the attempt to count as a full success; otherwise the backoff
// ladder keeps re-probing.
//
// Outbound X-LLM-Origin-* headers
// ────────────────────────────────
//
//	X-LLM-Origin-Stage : node_probe
//	X-LLM-Origin-Actor : node-probe-worker
//	X-Forwarded-For    : $LLM_GATEWAY_EGRESS_FORWARDED_FOR + egress IP
//	X-Real-IP          : $LLM_GATEWAY_EGRESS_IP
package bg

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/domains/credentialstate"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/httpwrite"
	"github.com/kaixuan/llm-gateway-go/internal/loopback"
	"github.com/kaixuan/llm-gateway-go/internal/providercap"
	"github.com/kaixuan/llm-gateway-go/internal/upstreamurl"
	"github.com/kaixuan/llm-gateway-go/modelname"
	"github.com/kaixuan/llm-gateway-go/secret"
	"github.com/kaixuan/llm-gateway-go/settings"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

const (
	// nodeProbeMaxAttempts matches the length of NodeProbeBackoffChain.
	//
	// ★ 2026-11-26（探测回退周期上限轮）：7 → 5。通用回退梯的末两级
	//   （2h / 6h）被移除 ⇒ 链长 7 → 5 ⇒ 本常量必须同步（它与链长是
	//   绑定关系：一条队列任务的 attempt 上限 = 通用梯的档数）。
	//   ⇒ 一代任务走完 5 档（5s→30s→60s→5m→1h）后交棒给
	//   probe.sustained_failure_recheck_seconds（默认 1h）⇒ ⇒ 持续失败
	//   的对，下一次自动探测**最多等 1 小时**。
	nodeProbeMaxAttempts = 5

	// 30s is a safety-net scan; Submit also wakes the worker immediately.
	nodeProbeTickInterval = 30 * time.Second
	// nodeProbeQueuePumpInterval paces the unified-queue pump that feeds due
	// node_probe_state rows into credential_probe_queue (legacy picker is
	// parked in that mode; without the pump the rows starve the queue).
	nodeProbeQueuePumpInterval = 30 * time.Second
	// nodeProbeQueuePumpBatch caps how many due rows one pump tick enqueues.
	nodeProbeQueuePumpBatch = 20
	// nodeProbeQueuePumpHoldoff advances a pumped row's next_retry_at so the
	// same row is not re-enqueued on every tick while the queue drains it.
	nodeProbeQueuePumpHoldoff = 45 * time.Second
	// ★ 2026-12-21（L445 轮 · 探针自我放大根修）：**凭据级**探针速率上限。
	//
	// ★ 为什么要「凭据级」而不是现有的「对级（pair）级」退避 ★
	//
	// 现有的退避梯子是**每个 (凭据, 模型) 对**独立的：某个对 429 了 ⇒
	// 只有**它自己**排到 1 小时后。但上游的限额是**按凭据**计的
	// （一个 API key 的 RPM/TPM 覆盖它名下**所有**模型）。
	//
	// ★ 211 生产实测（2026-12-21 只读核对）：
	//   · node_probe_state 共 2582 行 / 70 个凭据 ⇒ **平均 36.9 对/凭据**，
	//     极端者凭据 99023 有 **1258 对**；
	//   · 该凭据 2 小时内被探 **2483 轮**、其中 **2260 轮 429**，
	//     而它的**真实业务请求是 0** ⇒ 探针自己是唯一的流量源；
	//   · 每分钟 22~38 轮 ⇒ 单凭据的探针速率**本身**就超过共享免费档的限额
	//     ⇒ 探针把自己的限额打满 ⇒ 探针自己制造 429 ⇒ 429 又把更多对排到 1 小时后
	//     ⇒ 但**其余上千对各自独立重试** ⇒ 速率不降 ⇒ **自我放大闭环**。
	//
	// ★ 后果（这正是 owner 投诉的「探测不够及时、状态经常不更新」）★
	//   探针成功率 = **15/3254 = 0.46%**；direct 429 占 **66%**。
	//   ⇒ 探针不但没测出状态，反而把凭据的 429 状态**自己制造出来**并写进
	//     绑定面 ⇒ 候选被误判为不可用 ⇒ **路由面被污染**。
	//
	// ★ 修法（最小、只降速不改语义）★
	//   在泵查询里加一道**凭据级并发闸**：同一凭据在**最近 N 分钟**内已经发过
	//   M 轮探针 ⇒ 它的其它对本轮不再入队。
	//   ⇒ 凭据的探针总速率被钳到 M/窗口，与它有多少个模型对**无关**。
	//
	// ★ 为什么放在泵（入队侧）而不是执行侧 ★
	//   · 泵是唯一的「批量挑选到期对」入口 ⇒ 一道闸就够；
	//   · 放执行侧会打断「直连轮 + 网关轮」的两轮语义；
	//   · 放泵侧还能让**被闸挡下的对留在库里**（不被误判成已探测）⇒
	//     下个窗口它们自然到期，状态面不会丢。
	nodeProbeCredentialRateCap = 20
	// nodeProbeCredentialRateWindow 是速率闸的观察窗口。
	nodeProbeCredentialRateWindow = 5 * time.Minute
	// nodeProbeScopeSkipRecheck paces the re-evaluation of a row whose probe
	// submission was rejected by the model-scope gate (featured ∪ recent
	// usage). The gate skip returns (false, nil), which the pump cannot
	// distinguish from a successful enqueue and would therefore re-pick the
	// row every 45s holdoff — a self-sustaining skip loop (the residual shape
	// the 2026-11-06 P-1 fix stopped paying retries for). 15 minutes keeps the
	// scope verdict fresh (a model that regains traffic or featured status is
	// picked up by the next Submit/pump within one recheck) at 1/20th of the
	// churn. Fresh real-traffic failures still re-arm immediately via INV-2.
	nodeProbeScopeSkipRecheck = 15 * time.Minute
	// ★ nodeProbeClampBatch caps how many over-scheduled recoverable rows one
	// ★ clamp pass pulls forward (★ the clamp UPDATE is bounded so its row-lock
	// ★ footprint and duration stay predictable; ★ 2026-11-05 · P-11).
	nodeProbeClampBatch = 200
	// ★ nodeProbeClampTimeout is the clamp's **own** budget (★ it used to share
	// ★ the pump's 10s context ⇒ ★ a clamp timeout cancelled the pump query too
	// ★ ⇒ ★ the whole "enqueue due probes" round was lost; ★ 2026-11-05 · P-11).
	nodeProbeClampTimeout = 3 * time.Second
	// A bounded batch keeps a large outage from monopolizing the worker.
	nodeProbeBatchSize = 8

	// nodeProbeInFlightWindow prevents the same (cred, model) from
	// being probed concurrently by two workers / re-deploys.  Set
	// 5 minutes so a re-entry within that window is treated as
	// "still running".
	nodeProbeInFlightWindow = 5 * time.Minute

	// nodeProbeSyncFanout caps how many concurrent (cred, model)
	// direct probes ProbeSync runs in parallel. Mirrors
	// nodeProbeBatchSize so a no_candidate burst does not multiply
	// upstream pressure beyond what the background worker would
	// produce.
	nodeProbeSyncFanout = 8

	// nodeProbePerCredSyncConcurrency (Wave 3 B2③, 2026-09-22) caps
	// concurrent ProbeSync direct probes against ONE credential. The
	// global fanout above bounds worker-wide pressure but a no_candidate
	// burst naming many models on the same credential could still point
	// all 8 slots at a single upstream account; per-credential ≤2 keeps
	// the burst spread across credentials. Design §6.3 "同凭据探测并发≤2".
	nodeProbePerCredSyncConcurrency = 2

	// Flash-blip double-confirm pacing (Wave 3 B2②, 2026-09-22). After a
	// request-path error that would degrade the node, two lightweight
	// direct pings run inside the 2~5s design window; the degrade is
	// applied only when BOTH fail (design §6.3 "闪断双确认").
	nodeProbeConfirmFirstPingDelay = 2 * time.Second
	nodeProbeConfirmPingGap        = 2 * time.Second
	// nodeProbeConfirmBudget bounds the whole confirm (pings + gaps).
	nodeProbeConfirmBudget = 15 * time.Second

	// 2026-09-03 P1.3: bounded retry + persistent failure for
	// submitViaQueueSource. ProbeQueue.Enqueue can fail with transient DB
	// pressure; one-shot failures used to be silently logged (Submit) or
	// delayed until the next pump tick (pumpDueStatesToQueue), so operators
	// had no signal and Submit callers observed no recovery. We now retry
	// up to nodeProbeQueueSubmitMaxAttempts with a small exponential
	// backoff (100ms / 250ms / 500ms) bounded by the caller's ctx, and
	// persist the final error to node_probe_state so the row stays
	// inspectable. The retry budget is small on purpose: queue submission
	// is a single INSERT round-trip, so 3 attempts cover transient
	// connection blips without blocking recovery loops for seconds.
	nodeProbeQueueSubmitMaxAttempts    = 3
	nodeProbeQueueSubmitBaseBackoff    = 100 * time.Millisecond
	nodeProbeQueueSubmitBackoffMult    = 2.5
	nodeProbeQueueSubmitMaxBackoff     = 500 * time.Millisecond
	nodeProbeQueueSubmitFailureHoldoff = 30 * time.Second
	nodeProbeQueueSubmitErrCode        = "queue_submit_failed"
	nodeProbeQueueSubmitErrDetailMax   = 256
)

type NodeProbeStateSink interface {
	ApplyProbeForTenant(ctx context.Context, tenant string, credentialID int, rawModel string, success bool, latencyMs int) error
}

type nodeProbeAuditDB interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// nodeProbeQueryDB is the schedule-side Query seam (2026-12-21, L451 round).
// It is deliberately narrow: the credential-level rate gate needs exactly one
// row with one integer column. *pgxpool.Pool satisfies it in production;
// tests inject a pgxmock pool.
type nodeProbeQueryDB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// NodeProbeWorker polls node_probe_state and executes the two-round
// (direct + gateway) probe for each (credential, model) whose
// next_retry_at has elapsed.
//
// probeDirect and probeGateway use separate HTTP clients:
//   - probeClient — respects the upstream HTTP_PROXY via ProxyFunc,
//     matching the path real user requests take through the gateway.
//   - client — direct (no proxy), used only for the gateway round
//     which hits the local gateway API endpoint.
//
// 2026-07-16 fix: probeDirect previously used the direct client (no proxy),
// which bypassed the proxy resolver and reported false-positive recoveries
// when the proxy was actually broken. Credentials oscillated between
// "available" (probeDirect through proxy-less client → OK) and
// "unavailable" (real requests through proxy → timeout), producing the
// "models briefly work then 5xx" pattern.
type NodeProbeWorker struct {
	db      *pgxpool.Pool
	auditDB nodeProbeAuditDB
	// stateExecDB is the schedule-side Exec seam for the submission/recovery
	// bookkeeping writes (scope-skip defer, quota-recovery re-arm). Production
	// leaves it nil and routes through db; tests inject a mock so the
	// schedule SQL can be exercised without a PG container.
	stateExecDB nodeProbeAuditDB
	// stateQueryDB is the schedule-side **Query** seam for the credential-level
	// rate gate (2026-12-21, L451 round). It mirrors stateExecDB: production
	// leaves it nil and routes through db; tests inject a mock so the gate's
	// counting semantics can be exercised without a PG container.
	//
	// ★ Why a separate seam rather than reusing stateExecDB: the gate needs
	//   Query (to read the two aggregate counts), while stateExecDB only
	//   exposes Exec. Widening nodeProbeAuditDB would ripple into every
	//   implementation of that interface.
	stateQueryDB nodeProbeQueryDB
	// credRate 是「凭据级探针速率闸」的进程内滑动窗口（惰性初始化）。
	// 详见 bg/probe_credential_rate.go：SQL 侧闸读的是滞后的执行面计数，
	// 对上千模型对的凭据没咬住 ⇒ 本轮把闸落到提交点做实。
	credRate       *probeCredentialRateLimiter
	credRateMu     sync.Mutex
	encKey         []byte
	keyring        *secret.Keyring
	apiKey         string
	baseURL        string
	client         *http.Client // direct (no proxy), for probeGateway
	probeClient    *http.Client // proxy-respecting, for probeDirect
	stateObserver  credentialstate.StateObserver
	stateSink      NodeProbeStateSink
	capabilitySink ResponsesCapabilitySink
	// resolveDirectTargetFn is the deterministic test seam for the upstream
	// target lookup; production leaves it nil and uses the database resolver.
	resolveDirectTargetFn func(ctx context.Context, credID int, model string) (plain, outboundModel, baseURL, protocol string, providerID int, modality string, err error)
	loadStateFn           func(context.Context, int, string) (nodeProbeStateRow, error)
	// tenantResolver looks up the tenant ID for a credential. Production
	// wires it to credentials.tenant_id via (*pgxpool.Pool).QueryRow; tests
	// can inject a stub to assert the backfill branch without spinning up
	// a full PG container.
	tenantResolver func(ctx context.Context, credID int) (string, error)
	// stateProvider (2026-07-17) is the READ-side contract used by
	// ProbeSync's reuse path: after a syncWaiter channel closes, we
	// re-check IsAvailable for that (cred,model) so the function can
	// report recovery when cycle() (or another fresh-job goroutine)
	// wrote availability=true. Without this the reuse path always
	// returns false even when the pair did recover, producing a
	// spurious 503. May be nil — in that case reuse-path callers fall
	// back to ctx-driven 503.
	stateProvider credentialstate.StateProvider
	emitter       *ActiveProbeEmitter
	// probeSink (2026-08-11) mirrors the node-probe lifecycle (submitted /
	// in-flight) to the self-check SSE stream. The terminal completed/failed
	// transition is already covered by ActiveProbeEmitter.publishSink; this
	// sink covers the earlier lifecycle stages so the 自检 tab shows the
	// pending → running → done progression. Optional — nil is a no-op.
	probeSink ProbeEventSink

	// probeQueue (2026-08-13, 需求 6 完全统一) routes Submit into the durable
	// credential_probe_queue. When non-nil the worker is in unified-queue mode:
	// Submit enqueues, the legacy loop() stops picking node_probe_state rows,
	// and a ProbeQueueWorker + ProbeService own execution. nil = legacy path.
	probeQueue *ProbeQueue
	// enqueueFn (2026-09-05 noise-reduction) is the submitViaQueueSource test
	// seam over ProbeQueue.Enqueue, following the same injectable-fn style as
	// ProbeService.automaticEligibilityFn. It exists so the deterministic-gate
	// skip (ErrProbeAutomaticIneligible / ErrProbeOutOfScope must not consume
	// the retry budget) can be unit-tested without a live database. Production
	// wiring leaves it nil and enqueue() falls through to probeQueue.Enqueue.
	enqueueFn func(ctx context.Context, task ProbeQueueTask) (int64, bool, error)

	// requestFailureThrottleFn (2026-09-26 P0-2) is the test seam over
	// requestFailureTriggerThrottled's node_probe_state read, same
	// injectable-fn style as enqueueFn. Production leaves it nil and the
	// helper runs the real predicate SQL; unit tests stub it to pin the
	// wiring (skip → no enqueue) without a live database — the SQL semantics
	// themselves are pinned by the TEST_PG_URL-gated contract test.
	requestFailureThrottleFn func(ctx context.Context, credID int, model string, minGapSeconds int) bool

	// gatewayRoutableLookup (2026-11-26 gpt-image 探针风暴轮 · 第三处修正) is
	// the test seam over the routing layer's own eligibility view
	// (v_routable_credential_models). Production leaves it nil and
	// gatewayRoundRoutable runs the real SQL; tests stub it to pin the
	// "pinned gateway round is provably a no_candidate ⇒ skip it" behaviour
	// without a live database.
	gatewayRoutableLookup gatewayRoundRoutableFn

	// gatewayPlanLookup (2026-11-26 第36轮 · 第四处修正) is the test seam
	// over the routing layer's **own candidate resolver**
	// (provider.Client.GetCandidatesByModality — the same entry point the
	// admin routing panel's plan_order uses). Production leaves it nil and
	// gatewayPlanEmpty reports "no lookup ⇒ not empty" (fail-open); tests stub
	// it to pin the "the model has zero candidates at all ⇒ the pinned gateway
	// round can only be a no_candidate ⇒ skip it" behaviour without a live
	// database.
	gatewayPlanLookup gatewayPlanLookupFn

	// Candidate cache invalidation keeps a direct probe result visible to the
	// next routing decision instead of waiting for the provider cache TTL.
	invalidateCandidateCache func(credentialID int)
	// invalidateCandidateCacheDemoting 是「**降级**」语义的失效注入点
	// （2026-12-06 · L385 轮 · 保留区降级边界轮）。
	//
	// ★ 与上面的注入点**分开**（★ 方向相反的两件事 ★）：★ 「判定变了」
	// ★ 的方向**未知** ⇒ ★ 中性事件 **不动**兜底保留区的排除集 ★；
	// ★ 「这个绑定**刚被判死**」⇒ ★ 兜底保留区把该凭据**列入排除集** ★
	// ★ ⇒ ★ 末次兜底**不会** serve 一条含刚被降级凭据的旧计划 ★。
	invalidateCandidateCacheDemoting func(credentialID int)
	// recordCircuitSuccess closes the in-memory breaker as soon as the direct
	// provider probe confirms recovery.
	//
	// ★ P0-a (2026-11-19 审计轮): 补齐 model 分量——熔断器键为
	// "providerID/credentialID/model"，探针恢复必须关闭准入所查的那把
	// breaker。修复前写 legacy 凭据作用域，而熔断状态在 per-model 作用域
	// ⇒ 探针成功也关不掉 breaker。
	recordCircuitSuccess func(providerID, credentialID int, model string)
	// modelQualityTrigger (2026-08-11) requests an on-demand model-IQ re-test
	// for a node whose probe has failed repeatedly (suspicious-action trigger).
	// nil = disabled. Set via SetModelQualityTrigger.
	modelQualityTrigger func(credentialID int, rawModel string, consecutiveFailures int)
	// modelCredibilityTrigger (2026-11-02 B) fires after a successful probe.
	// Independent of the liveness request: the callback should enqueue a
	// separate credibility ScanNode (throttled). Must NOT hang off
	// MarkNodeProbeHealthy (business success is high-frequency).
	// nil = disabled. Set via SetModelCredibilityTrigger.
	modelCredibilityTrigger func(credentialID int, rawModel string)

	stopCh   chan struct{}
	stopOnce sync.Once
	wakeCh   chan struct{}

	mu         sync.Mutex
	inFlight   map[string]struct{} // dedup key: "<credID>|<model>"
	triggers   map[string]nodeProbeTrigger
	wakeTimers map[string]*time.Timer

	// syncWaiters lets ProbeSync callers wait for an in-flight cycle()
	// run to finish instead of issuing a duplicate probe. Closed once
	// per (cred,model) at the end of runOne, AFTER the state-cache
	// writes so any waiter's subsequent re-PlanCandidates observes
	// the recovered availability.
	syncWaitersMu sync.Mutex
	syncWaiters   map[string][]chan struct{}
	// Per-waiter pointers survive a subsequent probe of the same pair; the
	// closed channel publishes the completed round's observation verdict.
	syncWaiterObservations map[chan struct{}]*bool
	inFlightObservations   map[string]bool // guarded by mu; removed by finishProbe

	// credSyncSem (Wave 3 B2③) holds one buffered channel per credential
	// seen by ProbeSync, capping same-credential concurrent direct probes
	// at nodeProbePerCredSyncConcurrency. Entries are never evicted: the
	// map is bounded by the credential count and an idle entry is one
	// empty buffered channel.
	credSyncSem sync.Map // map[int]chan struct{}

	// probeConfirmRound is the Wave 3 B2② test seam over probeDirect for
	// ProbeConfirm. Production leaves it nil.
	probeConfirmRound func(ctx context.Context, credID int, model string) nodeProbeRoundResult

	// decryptFailures / decryptTrippedAt implement the instance-level
	// decrypt circuit (2026-09-17 incident: a dev instance on 252 with a
	// mismatched LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY fired ~1400
	// decrypt failures per hour at the shared production DB). Consecutive
	// upstream-secret decrypt failures ≥ decryptTripThreshold trip the
	// circuit: drainDue stops picking new work for decryptTripCooldown,
	// then half-opens to let ONE probe through — if the operator fixed
	// the key the probe succeeds and resets the counter, otherwise the
	// circuit re-closes. Any successful resolve resets the counter.
	decryptFailures  atomic.Int64
	decryptTrippedAt atomic.Int64 // unix seconds of the last trip; 0 = never
}

// decryptTripThreshold is the consecutive decrypt-failure count that trips
// the instance-level decrypt circuit.
const decryptTripThreshold = 5

// decryptTripCooldown is how long the circuit stays fully closed before a
// half-open probe is allowed through.
const decryptTripCooldown = 15 * time.Minute

// nodeProbeGatewaySideRetryDelay paces node_probe_state retries when the
// direct round failed for a gateway-side reason (see isGatewaySideProbeError):
// the pair is not unhealthy, so the chained backoff ladder must not escalate,
// but we also do not want a misconfigured instance hammering the row every 5s.
const nodeProbeGatewaySideRetryDelay = 15 * time.Minute

// isGatewaySideProbeError reports whether a direct-round errCode describes a
// failure that happened INSIDE this gateway instance — building/resolving the
// endpoint or decrypting the credential secret — rather than an upstream
// health signal. Such failures say "this instance cannot talk to the
// upstream" (missing/mismatched key, keyring misconfig, join corruption),
// NOT "the (credential, model) pair is unhealthy", so they must never be
// written to the shared availability surfaces. The probe_-prefixed forms are
// accepted defensively because updateBindingAvailability persists
// "probe_"+errCode into unavailable_reason.
//
// 2026-09-17 incident: a dev gateway sharing the production DB with a
// different CREDENTIAL_ENCRYPTION_KEY decrypted every legacy envelope to
// "cannot decrypt: unknown format" → endpoint_build →
// credential_model_bindings.available=FALSE (probe_endpoint_build, 5min
// cooldown) on healthy credentials, fighting the production instance's
// successful probes every cycle. This classifier is the shared-state guard.
//
// R40 粒度细分（闭合 R39 §三#3）：guard 有一个被它一并压制的真信号子类——
// 单凭据密文永久损坏（加密用过的 key 已轮转掉 / 行级损伤）。这类失败跟随
// 凭据而不是实例（每个实例都解不开），绑定面却因 guard 永无不可用信号，
// 只剩真实流量 breaker 兜底。识别器见 isDecryptShapedProbeDetail +
// credentialSpecificDecryptFailure。
func isGatewaySideProbeError(errCode string) bool {
	switch errCode {
	case "endpoint_build", "request_build",
		"probe_endpoint_build", "probe_request_build":
		return true
	}
	return false
}

// isDecryptShapedProbeDetail reports whether an endpoint_build errDetail came
// from the credential-secret decrypt step. resolveDirectTarget wraps every
// decrypt error as `decrypt: %w` (ErrUnknownFormat → "decrypt: cannot
// decrypt: unknown format", ErrAADMismatch → "decrypt: secret: AAD
// mismatch…"), and no other endpoint_build path emits that prefix.
func isDecryptShapedProbeDetail(errDetail string) bool {
	return strings.Contains(errDetail, "decrypt: ")
}

// credentialSpecificDecryptFailure reports whether a decrypt-shaped
// gateway-side failure is evidence against THIS credential's envelope rather
// than the instance's key config: the instance-level decrypt circuit counts
// consecutive decrypt failures and trips at decryptTripThreshold, so a
// failure observed while the counter is still below threshold means this
// instance decrypts other credentials fine (any success resets the counter)
// — the failure follows the credential, not the instance. On a genuinely
// misconfigured instance the counter reaches the threshold and trips, which
// both re-enables this suppression and lets deescalateGatewaySideProbeState
// repair the few pre-trip writes.
func (w *NodeProbeWorker) credentialSpecificDecryptFailure(errDetail string) bool {
	if w == nil || !isDecryptShapedProbeDetail(errDetail) {
		return false
	}
	return w.decryptFailures.Load() < decryptTripThreshold
}

// decryptCircuitTripped reports whether the instance-level decrypt circuit
// is currently blocking background probe picks. Logs (rate-limited to once
// per decryptTripCooldown) while tripped. When the cooldown elapses it
// half-opens: the caller is allowed one pick so a fixed key can prove
// itself and reset the counter.
func (w *NodeProbeWorker) decryptCircuitTripped() bool {
	if w == nil {
		return false
	}
	n := w.decryptFailures.Load()
	if n < decryptTripThreshold {
		return false
	}
	now := time.Now().Unix()
	trippedAt := w.decryptTrippedAt.Load()
	if trippedAt == 0 {
		if w.decryptTrippedAt.CompareAndSwap(0, now) {
			slog.Error("node_probe_worker: decrypt circuit OPEN — this instance cannot decrypt credential secrets; background node probes paused",
				"consecutive_decrypt_failures", n,
				"cooldown", decryptTripCooldown.String(),
				"hint", "check LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY / keyring on this instance; wrong keys poison shared availability state")
			return true
		}
		// Lost the CAS race: another goroutine just tripped it; re-read.
		trippedAt = w.decryptTrippedAt.Load()
	}
	if time.Duration(now-trippedAt)*time.Second >= decryptTripCooldown {
		// Half-open: allow exactly one pick. decryptTrippedAt is bumped so
		// subsequent picks stay blocked until this probe's outcome either
		// resets decryptFailures (success) or re-trips via failure #n+1.
		w.decryptTrippedAt.Store(now)
		return false
	}
	return true
}

// recordDecryptFailure / resetDecryptFailures maintain the consecutive-decrypt
// failure counter behind the instance-level decrypt circuit.
func (w *NodeProbeWorker) recordDecryptFailure() {
	if w != nil {
		w.decryptFailures.Add(1)
	}
}

func (w *NodeProbeWorker) resetDecryptFailures() {
	if w == nil {
		return
	}
	// 2026-09-17: if the circuit was OPEN and this success just proved the key
	// config fixed, the rows this instance (or a peer) poisoned while
	// misconfigured are still parked on hours-long ladders / unavailable
	// bindings. Unwind them now instead of waiting out every backoff.
	wasTripped := w.decryptFailures.Load() >= decryptTripThreshold
	w.decryptFailures.Store(0)
	w.decryptTrippedAt.Store(0)
	if wasTripped {
		Go("node_probe.deescalate", func() { w.deescalateGatewaySideProbeState(context.Background()) })
	}
}

type nodeProbeTrigger struct {
	tenantID string
	parentID string
}

// SetStateObserver wires probe results into the router's in-memory and Redis
// state caches. PostgreSQL writes alone are insufficient because routing reads
// the credentialstate cache before it reaches the database.
func (w *NodeProbeWorker) SetStateObserver(observer credentialstate.StateObserver) {
	if w != nil {
		w.stateObserver = observer
	}
}

// SetNodeStateSink wires URSM v2 probe feedback without coupling bg to the
// concrete v2 Manager. It is optional so legacy deployments retain their
// existing credentialstate-only behavior.
func (w *NodeProbeWorker) SetNodeStateSink(sink NodeProbeStateSink) {
	if w != nil {
		w.stateSink = sink
	}
}

// SetResponsesCapabilitySink wires durable capability feedback for native
// Responses evidence gathered by this worker's direct upstream probe.
func (w *NodeProbeWorker) SetResponsesCapabilitySink(sink ResponsesCapabilitySink) {
	if w != nil {
		w.capabilitySink = sink
	}
}

// SetStateProvider wires the READ-side cache so ProbeSync's reuse path
// can re-check IsAvailable after a syncWaiter channel closes. The same
// *credentialstate.Manager satisfies both StateObserver and
// StateProvider, so the same instance is passed to both setters.
func (w *NodeProbeWorker) SetStateProvider(provider credentialstate.StateProvider) {
	if w != nil {
		w.stateProvider = provider
	}
}

// SetEmitter makes node-probe rounds visible in the same request stream as
// legacy active probes. The worker remains usable without telemetry.
func (w *NodeProbeWorker) SetEmitter(emitter *ActiveProbeEmitter) {
	if w != nil {
		w.emitter = emitter
	}
}

// SetProbeSink wires the self-check SSE sink so the node-probe lifecycle
// (submitted / in-flight stages) is mirrored to the 自检 tab. The terminal
// completed/failed transition is emitted by the ActiveProbeEmitter; this sink
// covers the earlier stages so the queue progression is visible. Optional.
func (w *NodeProbeWorker) SetProbeSink(sink ProbeEventSink) {
	if w != nil {
		w.probeSink = sink
	}
}

// SetInvalidateCandidateCache wires the provider cache invalidator used after
// direct probe state changes.
func (w *NodeProbeWorker) SetInvalidateCandidateCache(fn func(credentialID int)) {
	if w != nil {
		w.invalidateCandidateCache = fn
	}
}

// SetInvalidateCandidateCacheDemoting wires the **降级**语义的失效器。
//
// ★ 2026-12-06（L385 轮 · 保留区降级边界轮）：★ 探针**判死**绑定的那一支
// ★ 走这个注入点 ★ ⇒ ⇒ 兜底保留区把该凭据**列入排除集** ★ ⇒ ⇒ 末次兜底
// ★ **不会** serve 含刚被降级凭据的旧计划 ★。
func (w *NodeProbeWorker) SetInvalidateCandidateCacheDemoting(fn func(credentialID int)) {
	if w != nil {
		w.invalidateCandidateCacheDemoting = fn
	}
}

// invalidateCandidateCacheDemotingForCredential 把「该凭据**刚被判死**」
// 通知出去。nil 注入 ⇒ 静默跳过（★ 与中性注入点同款降级语义 ★）。
func (w *NodeProbeWorker) invalidateCandidateCacheDemotingForCredential(credentialID int) {
	if w == nil || w.invalidateCandidateCacheDemoting == nil || credentialID == 0 {
		return
	}
	w.invalidateCandidateCacheDemoting(credentialID)
}

// SetGatewayPlanLookup wires the routing layer's own candidate resolver into
// the worker.
//
// ★ 2026-11-26（第36轮 · 第四处修正）：这条接线让「模型级零候选 ⇒ 钉住的网关轮
// 必然是 no_candidate」这条判据**问被测系统自己**，而不是探针侧抄一份可路由性
// 合取。生产实现见 cmd/gateway/main.go 的 wireGatewayPlanLookup。
func (w *NodeProbeWorker) SetGatewayPlanLookup(fn gatewayPlanLookupFn) {
	if w != nil {
		w.gatewayPlanLookup = fn
	}
}

// SetCircuitRecovery wires the request-path circuit breaker recovery hook.
func (w *NodeProbeWorker) SetCircuitRecovery(fn func(providerID, credentialID int, model string)) {
	if w != nil {
		w.recordCircuitSuccess = fn
	}
}

// SetModelQualityTrigger wires an optional callback invoked when a node probe
// fails twice in a row (attempt >= 2, same source as the active-probe
// submitter's consecutive threshold — NOT nodeProbeMaxAttempts). The
// gateway uses this to request an on-demand model-IQ re-test for the failing
// node (a "suspicious action" trigger, see docs/model-iq/01-design.md §3.4).
// The callback receives (credentialID, rawModel, consecutiveFailures) and must
// be safe to call from the probe goroutine (best-effort; the receiver should
// run the actual test async and log/swallow errors). nil disables the hook.
func (w *NodeProbeWorker) SetModelQualityTrigger(fn func(credentialID int, rawModel string, consecutiveFailures int)) {
	if w != nil {
		w.modelQualityTrigger = fn
	}
}

// SetModelCredibilityTrigger wires the probe-success → credibility hook (B).
// The callback must be non-blocking (NotifyProbeSuccess is).
func (w *NodeProbeWorker) SetModelCredibilityTrigger(fn func(credentialID int, rawModel string)) {
	if w != nil {
		w.modelCredibilityTrigger = fn
	}
}

// SetProbeQueue switches NodeProbeWorker into unified-queue mode (需求 6 完全统一).
// When set, Submit enqueues into the durable credential_probe_queue instead of
// UPSERT-ing node_probe_state, and the legacy loop() stops picking node_probe
// rows (the ProbeQueueWorker + ProbeService own execution). ProbeSync (the
// synchronous request-path probe) is unaffected — it never used the queue. Pass
// nil to revert to the legacy direct path (kill-switch).
func (w *NodeProbeWorker) SetProbeQueue(q *ProbeQueue) {
	if w != nil {
		w.probeQueue = q
	}
}

// UseProbeQueue reports whether Submit routes through the unified queue.
func (w *NodeProbeWorker) UseProbeQueue() bool { return w != nil && w.probeQueue != nil }

// nodeProbeDefaultTimeoutMs 是 node 探针 HTTP 客户端的**默认**超时预算（毫秒）。
//
// ★ 2026-10-27（R152 轮 · D9a）：这个 30_000 以前是**硬编码字面量**
// （`Timeout: 30 * time.Second`，三处）⇒ ⇒ `settings.ErrorProbeTimeoutMs()`
// 对 node 探针**完全无效**（它只喂 `bg.NewActiveProbeExecutor`）
// ⇒ ⇒ ★★ 「可配置的超时」≠「真正执行探针的那个超时」（R150 实测：
// 本地把该键调到 60000 并重启，node 探针**照旧** 30 s 超时 ⇒
// 「健康但慢」的上游被**判死** ⇒ 客户端看到「无 provider」）。
//
// ⇒ 现在它由 `NewNodeProbeWorker` 的第 7 个实参传入（毫秒），
// 生产侧传 `settings.ErrorProbeTimeoutMs()`（1000..60000，默认 30000）。
const nodeProbeDefaultTimeoutMs = 30_000

// NewNodeProbeWorker constructs a worker.  baseURL="" picks
// LLM_GATEWAY_NODE_PROBE_BASE_URL or the local gateway loopback URL.
// apiKey is the system-level API key the worker uses for the gateway
// round; it should be an is_system=true key with read+write on the
// provider model bindings.
//
// proxyFunc is optional.  When non-nil, the direct probe respects the
// upstream HTTP_PROXY configured in the environment so that the probe
// result accurately reflects what real user requests experience
// (instead of reporting a false-positive recovery by bypassing the
// proxy).  Pass upClient.Proxy().ProxyFunc() from main.go.
//
// probeTimeoutMs is the HTTP timeout budget for **both** probe rounds
// (direct upstream + credential-pinned gateway) and for the response
// header wait (R152 轮 · D9a).
//
// ★ 之前这个预算写死为 30 s（`Timeout: 30 * time.Second` 三处）
// ⇒ ⇒ `settings.ErrorProbeTimeoutMs()` 对 node 探针**无效**
// ⇒ ⇒ ★★ 「可配置的超时」≠「真正执行探针的那个超时」
// ⇒ ⇒ ★★ 而 30 s 是一个**边缘预算**（R151 实测：同一对，上游冷/慢时超时被判死，
// 上游热/快时探针成功）⇒ ⇒ ★★ 「健康但慢」的上游会被**反复判死**。
//
// ⚠ 调用方**必须**把 `settings.ErrorProbeTimeoutMs()` 传进来（毫秒）。
// <= 0 ⇒ 回落到 nodeProbeDefaultTimeoutMs（⇒ 永不出现「无超时」的裸奔客户端）。
func NewNodeProbeWorker(db *pgxpool.Pool, encKey []byte, keyring *secret.Keyring, apiKey, baseURL string, proxyFunc func(*http.Request) (*url.URL, error), probeTimeoutMs int) *NodeProbeWorker {
	if baseURL == "" {
		if envURL := strings.TrimSpace(os.Getenv("LLM_GATEWAY_NODE_PROBE_BASE_URL")); envURL != "" {
			baseURL = envURL
		} else {
			baseURL = loopback.GatewayBase() + "/v1"
		}
	}
	probeTimeout := time.Duration(probeTimeoutMs) * time.Millisecond
	if probeTimeout <= 0 {
		probeTimeout = time.Duration(nodeProbeDefaultTimeoutMs) * time.Millisecond
	}
	w := &NodeProbeWorker{
		db:          db,
		auditDB:     db,
		encKey:      encKey,
		keyring:     keyring,
		apiKey:      apiKey,
		baseURL:     baseURL,
		client:      &http.Client{Timeout: probeTimeout},
		stopCh:      make(chan struct{}),
		wakeCh:      make(chan struct{}, 1),
		inFlight:    make(map[string]struct{}),
		triggers:    make(map[string]nodeProbeTrigger),
		wakeTimers:  make(map[string]*time.Timer),
		syncWaiters: make(map[string][]chan struct{}),
	}

	if proxyFunc != nil {
		transport := &http.Transport{
			Proxy:                 proxyFunc,
			IdleConnTimeout:       90 * time.Second,
			ResponseHeaderTimeout: probeTimeout,
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
		}
		httpwrite.TrackTransport(transport)
		w.probeClient = &http.Client{
			Timeout:   probeTimeout,
			Transport: transport,
		}
	} else {
		w.probeClient = w.client
	}

	// tenantResolver is the only path that contacts PG for tenant lookup.
	// It is wired here so production always honours credentials.tenant_id;
	// tests inject a stub via SetTenantResolver.
	if w.db != nil {
		w.tenantResolver = func(ctx context.Context, credID int) (string, error) {
			var tenant string
			err := w.db.QueryRow(ctx,
				"SELECT COALESCE(tenant_id, '') FROM credentials WHERE id = $1", credID,
			).Scan(&tenant)
			return tenant, err
		}
	}

	return w
}

// SetTenantResolver overrides the production PG-backed tenant lookup. Tests
// use it to assert the backfill branch without spinning up a database.
func (w *NodeProbeWorker) SetTenantResolver(fn func(ctx context.Context, credID int) (string, error)) {
	if w == nil {
		return
	}
	w.tenantResolver = fn
}

func (w *NodeProbeWorker) Start(ctx context.Context) {
	if w == nil {
		return
	}
	w.resolveProbeAPIKey(ctx)
	go w.loop(ctx)
	// 2026-09-17 incident follow-up: when the decrypt circuit's shared-state
	// guard ships (or a corrected CREDENTIAL_ENCRYPTION_KEY deploys), rows the
	// misconfigured instance already wrote can still hold hours-future
	// next_retry_at ladders and probe_endpoint_build-poisoned bindings. Sweep
	// them once at startup so recovery does not wait out every backoff.
	Go("node_probe.deescalate", func() { w.deescalateGatewaySideProbeState(ctx) })
	slog.Info("node_probe_worker started",
		"tick_interval", nodeProbeTickInterval,
		"max_attempts", nodeProbeMaxAttempts,
		"api_key_resolved", w.apiKey != "",
	)
}

// deescalateGatewaySideProbeState resets the shared-state residue of
// gateway-side probe failures (decrypt / endpoint build). Those failures were
// never upstream health signals, so their ladder rows and unavailable
// bindings are safe to unwind from ANY instance — the err/reason codes
// themselves identify the writes (see isGatewaySideProbeError). Best-effort,
// bounded, logged; a failed sweep just leaves the rows to age out naturally.
//
// Targets (2026-09-17 05:00–09:08 decrypt storm on the shared 252 DB):
//   - node_probe_state rows parked on endpoint_build/request_build with
//     future next_retry_at → pull to now() so the pump re-verifies the pair
//     with the now-working key (observed: cf=7 ladders parking hzx-2 /
//     minimax-prod-v2 lanes for ~5h AFTER the fix deployed);
//   - credential_model_bindings flipped unavailable by those errors →
//     restore available. R42 caveat: the R40 credential-specific decrypt
//     exemption legitimately writes the same 'probe_endpoint_build' reason
//     (per-credential ciphertext corruption), and this sweep cannot tell
//     the two apart — every restart re-opens those rows until the next
//     probe rewrites them (accepted tradeoff, R40 §一; a dedicated reason
//     tag is the Phase-2 cleanup if the window ever hurts).
func (w *NodeProbeWorker) deescalateGatewaySideProbeState(ctx context.Context) {
	if w == nil || w.db == nil {
		return
	}
	sweepCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	tag, err := w.db.Exec(sweepCtx, `
		UPDATE node_probe_state
		SET next_retry_at = now(),
		    next_retry_seconds = 5,
		    updated_at = now()
		WHERE last_err_code IN ('endpoint_build', 'request_build')
		  AND next_retry_at > now()
	`)
	if err != nil {
		slog.Warn("node_probe_worker: gateway-side ladder de-escalation failed", "error", err)
		return
	}
	if tag.RowsAffected() > 0 {
		slog.Info("node_probe_worker: de-escalated gateway-side probe ladders",
			"rows", tag.RowsAffected(),
			"hint", "these failures were instance config problems (decrypt/endpoint build), not upstream health")
	}
	tag, err = w.db.Exec(sweepCtx, `
		UPDATE credential_model_bindings cmb
		SET available = TRUE,
		    unavailable_reason = NULL,
		    unavailable_at = NULL,
		    unavailable_recover_at = NULL,
		    updated_at = now()
		WHERE cmb.available = FALSE
		  AND COALESCE(cmb.unavailable_reason, '') IN ('probe_endpoint_build', 'probe_request_build')
	`)
	if err != nil {
		slog.Warn("node_probe_worker: gateway-side binding de-escalation failed", "error", err)
		return
	}
	if tag.RowsAffected() > 0 {
		slog.Info("node_probe_worker: restored bindings poisoned by gateway-side probe errors",
			"rows", tag.RowsAffected())
	}
}

// resolveProbeAPIKey preserves the caller-provided data-plane key. Local
// gateway probes traverse AuthMiddleware, which validates only the static
// gateway key; substituting a database system key causes an unrelated 401.
func (w *NodeProbeWorker) resolveProbeAPIKey(ctx context.Context) {
	if w == nil {
		return
	}
	slog.DebugContext(ctx, "node_probe_worker: using configured gateway API key",
		"api_key_resolved", w.apiKey != "")
}

func (w *NodeProbeWorker) Stop() {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() {
		close(w.stopCh)
		w.mu.Lock()
		for key, timer := range w.wakeTimers {
			if timer != nil {
				timer.Stop()
			}
			delete(w.wakeTimers, key)
		}
		w.mu.Unlock()
		if w.client != nil {
			w.client.CloseIdleConnections()
		}
		if w.probeClient != nil && w.probeClient != w.client {
			w.probeClient.CloseIdleConnections()
		}
	})
}

// nodeProbeLoop 退避参数（loop 的 panic 自动重启策略）。
const (
	// R50 引入：panic 重启按 30s 起步、5min 封顶的指数退避。
	nodeProbeLoopInitialBackoff = 30 * time.Second
	nodeProbeLoopMaxBackoff     = 5 * time.Minute
	// R51 审计 P3：loopOnce 只在 panic 或 ctx/stop 时返回，"健康运行"只能
	// 用运行时长度量。上一轮存活 ≥3 个 tick（90s，真正干过活）后的 panic
	// 视作偶发故障——退避重置到起步值，不再被历史 panic 序列把重启间隔
	// 永久钉在封顶值。
	nodeProbeLoopHealthyRunAge = 3 * nodeProbeTickInterval
)

// nodeProbeWorkerRestartsTotal 统计 loop panic 自动重启次数（R51 审计 P3）。
// 只增不减：健康运行重置的是退避，不是计数——用于发现反复 panic 的 worker。
var nodeProbeWorkerRestartsTotal = promauto.NewCounter(prometheus.CounterOpts{
	Name: "llmgw_node_probe_worker_restarts_total",
	Help: "Total number of node_probe_worker loop restarts after a recovered panic.",
})

// nextProbeLoopBackoff 计算 panic 重启后的下一次退避：上一轮健康运行足够久
// 则重置到起步值；否则翻倍、封顶。（原实现无健康重置，且封顶判断有误——
// 240s<5min 会翻成 8min——本函数把封顶修正为真正的 min(×2, 5min)。）
func nextProbeLoopBackoff(prevBackoff, previousRun time.Duration) time.Duration {
	if previousRun >= nodeProbeLoopHealthyRunAge {
		return nodeProbeLoopInitialBackoff
	}
	if prevBackoff < nodeProbeLoopMaxBackoff {
		if next := prevBackoff * 2; next < nodeProbeLoopMaxBackoff {
			return next
		}
	}
	return nodeProbeLoopMaxBackoff
}

// loop 是 loopOnce 的守护包装（R50 审计 P3）：原实现 recover 后直接返回，
// 探测一旦 panic 即静默停摆且无任何调度面感知。现 panic 后按 30s 起步、
// 5min 封顶的指数退避自动重启；ctx 取消 / Stop 时正常退出。
// R51 审计 P3：重启打 Prometheus 计数 + 带累计值/上轮时长的日志；健康运行
// （≥3 tick）后的 panic 重置退避。
func (w *NodeProbeWorker) loop(ctx context.Context) {
	backoff := nodeProbeLoopInitialBackoff
	restarts := 0
	for {
		started := time.Now()
		w.loopOnce(ctx)
		ran := time.Since(started)
		select {
		case <-ctx.Done():
			return
		case <-w.stopCh:
			return
		case <-time.After(backoff):
		}
		// 能走到这里说明上一轮 loopOnce 是 panic 退出（正常退出只经由
		// ctx/stop，那两个分支已在上面 return）。
		restarts++
		nodeProbeWorkerRestartsTotal.Inc()
		backoff = nextProbeLoopBackoff(backoff, ran)
		slog.Warn("node_probe_worker: loop restarted after recovered panic",
			"restarts_total", restarts,
			"previous_run", ran.Round(time.Second),
			"next_backoff", backoff)
	}
}

func (w *NodeProbeWorker) loopOnce(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("node_probe_worker panic", "recover", r)
		}
	}()
	// Unified-queue mode: execution is owned by ProbeQueueWorker + ProbeService.
	// The legacy node_probe_state picker is disabled to avoid double execution.
	// ProbeSync (synchronous request-path probe) does not use this loop.
	if w.UseProbeQueue() {
		slog.Info("node_probe_worker: unified-queue mode, legacy picker disabled")
		// 2026-08-18 fix (glm-5.2 outage): with the picker parked, NOTHING fed
		// the 569 due node_probe_state rows into the queue — the rows sat
		// "ready" on dashboards forever while the durable queue starved
		// (no traffic → no request_failure submissions). Pump due rows into
		// the queue on a slow tick; dedup keys make double-enqueue a no-op.
		pumpTicker := time.NewTicker(nodeProbeQueuePumpInterval)
		defer pumpTicker.Stop()
		w.pumpDueStatesToQueue(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-w.stopCh:
				return
			case <-pumpTicker.C:
				w.pumpDueStatesToQueue(ctx)
			}
		}
	}
	ticker := time.NewTicker(nodeProbeTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.stopCh:
			return
		case <-ticker.C:
			w.drainDue(ctx)
		case <-w.wakeCh:
			w.drainDue(ctx)
		}
	}
}

// SubmitWithSource is Submit with an explicit queue source. source 落到
// credential_probe_queue.source 与 node_probe_runs.trigger_kind，供自检流
// origin 徽章与审计归因消费，必须是 538 迁移 CHECK 约束允许的枚举值
// （request_failure/periodic/external_async/admin/integrity_probe_planner/
// selfcheck）。2026-09-08 审计：主动扫描器（today-success 等）此前走
// Submit 被静默归因为 request_failure，审计与看板全部失真。legacy 直写
// 路径（probeQueue == nil）没有 source 列，回退 Submit 语义。
func (w *NodeProbeWorker) SubmitWithSource(credID int, model, tenantID, parentReqID, source string) {
	if w == nil {
		return
	}
	if model == "" {
		return
	}
	if w.probeQueue != nil {
		if _, err := w.submitViaQueueSource(credID, model, tenantID, parentReqID, source); err != nil {
			slog.Warn("node_probe_worker: submit via queue failed",
				"credential_id", credID, "model", model, "source", source, "error", err)
		}
		return
	}
	w.Submit(credID, model, tenantID, parentReqID)
}

// Submit enqueues a (credID, model) pair for probing.  Called by the
// state manager when a real request fails.  Idempotent: if the row
// is currently in flight (in-memory `inFlight` map in cycle) the
// DB write is a no-op; pickDueAtomically's SKIP LOCKED handles
// cross-instance dedup.
func (w *NodeProbeWorker) Submit(credID int, model, tenantID, parentReqID string) {
	if w == nil {
		return
	}
	if model == "" {
		return
	}
	// Unified-queue mode (需求 6): route through credential_probe_queue instead
	// of UPSERT-ing node_probe_state. The dedup_key is the canonical node-probe
	// ID; ON CONFLICT DO NOTHING preserves any in-flight backoff (no collapse).
	// next_run_at = now+5s mirrors the legacy "first retry in 5s" arming; the
	// queue worker's completeFailure advances the 7-step chain on subsequent
	// failures. MaxAttempts caps the chain at nodeProbeMaxAttempts (5).
	if w.probeQueue != nil {
		w.submitViaQueue(credID, model, tenantID, parentReqID)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// 2026-07-15 P0 fix (B-series cascade follow-up): the previous
	// Submit set in_flight_until = now() + 5 minutes, which the
	// pickDueAtomically filter combined with `in_flight_until <= now()`
	// to dead-letter the row for 5 minutes after every real
	// failure. Worse, after 7 consecutive failures runOne would
	// `paused = TRUE` and never auto-resume. The combined effect
	// was the "I never see the probe after a failure" complaint
	// logged by operators on 2026-07-15 — the worker logged
	// `submit` for each failure but the next cycle's pickDue
	// skipped the row because in_flight_until was always in the
	// future.
	//
	// Fix: Submit now writes a next_retry_at 5 seconds in the future
	// and leaves in_flight_until NULL. Paused rows are unpaused
	// (with consecutive_failures reset) so any fresh real failure
	// can restart the probe cycle. The in-memory `inFlight` map
	// plus the SELECT FOR UPDATE SKIP LOCKED in pickDueAtomically
	// are the only two dedup mechanisms.
	//
	// 2026-07-16 (audit follow-up — backoff collapse): the previous
	// Submit's ON CONFLICT unconditionally took LEAST(next_retry_at,
	// now+5s) and reset consecutive_failures=0. Combined with
	// credentialstate.Manager firing Submit on every failure where
	// ConsecutiveFails>=2, the 5s/30s/60s/5m/1h/2h/24h backoff ladder
	// never advanced — each fresh user failure pulled the row back to
	// the 5s rung and reset the counter, so runOne always computed
	// attempt=1. Result: the same credential could be probed roughly
	// every (round_duration+5s) under sustained failure, producing the
	// "lots of probe tiles in the live stream" symptom operators saw.
	//
	// Fix: ON CONFLICT now only re-arms when the row is EITHER paused
	// (restart the cycle from scratch) OR has no future next_retry_at
	// (a previous Submit's 5s window has already elapsed and runOne
	// has either processed it or is about to). When the row already
	// has a future next_retry_at — i.e. runOne is mid-cycle and the
	// ladder has been legitimately escalated — we update only the
	// audit columns and leave next_retry_at / consecutive_failures /
	// in_flight_until alone, so the backoff chain
	// (5s→30s→60s→5m→1h→2h→24h) can actually advance.
	//
	// consecutive_failures is reset only for paused rows (re-arm from
	// scratch); for already-expired rows it is left at its current
	// value so runOne's increment by 1 (line 331: attempt = state+1)
	// correctly reflects "one more failed probe round on top of the
	// previous ladder position" rather than collapsing back to rung 1.
	//
	// The 2-second flash-protection in Manager.UpdateOnFailure still
	// prevents transient noise (a success within 2s) from re-arming.
	//
	// 2026-09-20 probe-volume policy (INV-2): the re-arm condition gains a
	// healthy-parked branch. Success now parks rows 30 days out
	// (MarkNodeProbeHealthy / mirrorNodeProbeState / runOne success), so a
	// future next_retry_at alone no longer implies "mid-ladder" — it is
	// usually a healthy row parked by design. A fresh REAL failure must
	// restart tracking immediately for exactly those rows. Ladder rows
	// (last_err_code set or consecutive_failures > 0) keep the 2026-07-16
	// semantics: their schedule is left alone so the chain can advance.
	// ★ 2026-12-21（L445 轮 · 探测状态不更新根修）：不再吞掉写错误。
	//
	// 这一行是**探针排期面**的写：写成功 ⇒ 该 (凭据, 模型) 对被 re-arm 到
	// now()+5s，探针下一轮会跑；写失败 ⇒ **排期没写进去** ⇒ 这一对永远
	// 不会被探针再碰 ⇒ 它的状态面停在最后一次写入的快照上。
	//
	// ★ 与 211 生产证据逐字对应：`node_probe_state` 里 `queue_submit_failed`
	//   **62 行**（211 实测，2026-12-21），最早自 2026-11-06 起就不再更新。
	//   那批行的共同形态就是「排期写入失败 ⇒ 没人再探它」。
	//
	// ★ 为什么不能只记日志就算完：写失败时**触发器仍会进内存 map**
	//   （下面的 w.triggers[key] = …）⇒ 内存以为它已被 re-arm，
	//   而库里没有排期 ⇒ 两面不一致 ⇒ 探针以为「排期好了、等 5 秒」，
	//   实际库里那行还挂在旧的 next_retry_at 上 ⇒ **静默不更新**。
	//   ⇒ 记 WARN + 指标，让它可见；排期面的重试由调用方的下一次 Submit 兜底。
	if _, err := writeProbeStatus(ctx, w.db, "probe_rearm", nodeProbeSubmitUpsertSQL(), credID, model); err != nil {
		slog.Warn("node_probe_worker: probe re-arm write failed",
			"credential_id", credID,
			"model", model,
			"error", err,
			"hint", "该 (凭据,模型) 对的排期未写入 ⇒ 它不会再被探针复检，状态面会停在旧快照")
	}
	key := fmt.Sprintf("%d|%s", credID, model)
	w.mu.Lock()
	w.triggers[key] = nodeProbeTrigger{
		tenantID: tenantID,
		parentID: parentReqID,
	}
	if _, exists := w.wakeTimers[key]; !exists {
		w.wakeTimers[key] = time.AfterFunc(5*time.Second, func() {
			w.mu.Lock()
			delete(w.wakeTimers, key)
			w.mu.Unlock()
			nonBlockingWake(w.wakeCh)
		})
	}
	w.mu.Unlock()
	slog.Info("node_probe_worker: submit",
		"credential_id", credID, "model", model,
		"tenant_id", tenantID, "parent_request_id", parentReqID,
	)
	// 2026-08-11: mirror the "probe enqueued" transition to the 自检 SSE
	// stream so the tab shows the pending task immediately. The triggerKind
	// (request_failure / no_candidates) is carried as the Reason for context.
	w.publishProbeEvent(credID, model, "pending", "node_probe", parentReqID, 0)
}

// submitViaQueue is the unified-queue path for Submit. It enqueues a node_probe
// task into credential_probe_queue; the ProbeQueueWorker + ProbeService execute
// it. Best-effort on DB error: the source-parameterized helper
// submitViaQueueSource already retries + persists failures (P1.3), so this
// wrapper only logs at Warn when the helper ultimately fails.
//
// The request_failure pair gate runs once inside submitViaQueueSource, shared
// with other request_failure callers. Periodic submissions bypass that gate.
func (w *NodeProbeWorker) submitViaQueue(credID int, model, tenantID, parentReqID string) {
	if _, err := w.submitViaQueueSource(credID, model, tenantID, parentReqID, "request_failure"); err != nil {
		slog.Warn("node_probe_worker: submit via queue failed",
			"credential_id", credID, "model", model, "source", "request_failure", "error", err)
	}
}

// enqueue routes submitViaQueueSource through ProbeQueue.Enqueue, or the
// injected test seam when wired (see NodeProbeWorker.enqueueFn).
func (w *NodeProbeWorker) enqueue(ctx context.Context, task ProbeQueueTask) (int64, bool, error) {
	if w.enqueueFn != nil {
		return w.enqueueFn(ctx, task)
	}
	return w.probeQueue.Enqueue(ctx, task)
}

// submitViaQueueSource is the source-parameterized enqueue used by Submit
// ("request_failure") and the scheduled pump ("periodic"). The source feeds
// the 自检 stream's origin badge and must stay inside the
// credential_probe_queue.source CHECK constraint.
//
// 2026-09-03 P1.3: bounded retry (default 3 attempts, 100ms / 250ms /
// 500ms backoff) plus persistent failure record. Behaviour:
//   - Each attempt runs under a 1s sub-context; the outer ctx
//     (caller-provided or 5s fallback) bounds total wall time.
//   - Duplicate dedup_keys are treated as success (peer or earlier attempt
//     already enqueued the same task) and recorded under outcome="duplicate".
//   - 2026-09-05 noise-reduction: deterministic gate rejections
//     (ErrProbeAutomaticIneligible / ErrProbeOutOfScope /
//     ErrProbeModelOutOfAutomaticScope) are NOT retried.
//     They are evaluated from current credential/provider state at the queue
//     boundary and cannot flip between retries, so the old retry loop only
//     amplified one rejection into 3 WARNs + 1 ERROR per credential per pump
//     cycle (~75 ERRORs/cycle, docs 2026-09-05-pg-error-audit §5 P1). They
//     are now logged once at Info (mirroring the consumption-side branch in
//     probe_queue_worker.go::processTask), recorded under
//     outcome="skipped_ineligible" / "skipped_out_of_scope", and returned as
//     (false, nil) so no caller re-arms the row or re-logs the failure.
//     node_probe_state is deliberately left untouched (no
//     queue_submit_failed stamp) — a gate rejection is a business skip, not
//     an infrastructure failure.
//   - If all attempts fail on a transient error, the final error is persisted
//     to node_probe_state (UPDATE existing row or INSERT a placeholder row)
//     so operators have a queryable trail and Submit callers observe
//     non-nil error. We do NOT modify consecutive_failures /
//     next_retry_at / paused: those belong to the probe execution layer
//     (runOne) and must not be polluted by infrastructure flakiness.
//   - Every attempt and the final outcome are reflected in
//     llmgw_node_probe_queue_submission_total{source,outcome} and the
//     matching duration histogram so dashboards can alert on sustained
//     outcome=failed rates.
//
// Returns (inserted, err): inserted=true iff this call produced a
// new credential_probe_queue row. False on duplicate, deterministic gate
// skip, or error. The boolean is what pumpDueStatesToQueue's P1.2 holdoff
// branch consults.
func (w *NodeProbeWorker) submitViaQueueSource(credID int, model, tenantID, parentReqID, source string) (bool, error) {
	if w == nil || w.probeQueue == nil {
		err := fmt.Errorf("probe queue not initialized")
		nodeProbeQueueSubmissionTotal.WithLabelValues(source, "failed").Inc()
		return false, err
	}
	if tenantID == "" {
		tenantID = "default"
	}
	if source == "" {
		source = "request_failure"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()

	// 2026-09-26 (P0-2 request_failure pair 级频控): one business failure is
	// enough to schedule verification — the Nth failure in the same minute
	// must not enqueue the Nth probe. Skip when the pair already has a probe
	// scheduled (future next_retry_at on a row with error evidence — the same
	// mid-ladder shape nodeProbeSubmitUpsertSQL refuses to collapse) or the
	// last probe ran within probe.request_failure_min_gap_seconds.
	// Healthy-parked rows carry no error evidence and never trip the gate, so
	// INV-2's immediate re-arm on a fresh real failure is unchanged. 0
	// disables the gate entirely (legacy behavior).
	if source == "request_failure" {
		if gap := settings.ProbeRequestFailureMinGapSeconds(); gap > 0 && w.requestFailureTriggerThrottled(ctx, credID, model, gap) {
			nodeProbeRequestFailureSkipTotal.Inc()
			nodeProbeQueueSubmissionTotal.WithLabelValues(source, "throttled").Inc()
			nodeProbeQueueSubmissionDuration.WithLabelValues(source, "throttled").Observe(time.Since(start).Seconds())
			return false, nil
		}
	}

	// ★ 2026-12-21（审计轮 · L448）：**凭据级探针速率闸在提交点做实** ★
	// 详见 bg/probe_credential_rate.go 的文件头注释。
	// ★ 为什么必须在这里 ★：L445 的 SQL 侧闸以「每行相关子查询」读
	// node_probe_runs ⇒ **同一轮里正在被选中的行不计入已发轮数**
	// ⇒ 闸在单轮内不咬合 ⇒ 211 实测凭据 99023 每 5 分钟窗口被提交 278 次
	// （闸值 20）⇒ 探针自己把上游打成 429 ⇒ 半开兜底 2 小时触发 377 次、
	// 75% 仍落回该凭据 ⇒ 429 自我放大闭环。
	// ★ 只挡批量来源（periodic / selfcheck）★：request_failure（业务信号）
	// 与 admin（人工动作）不挡 —— 详见 probeSourceIsBulk 的注释。
	if probeSourceIsBulk(source) {
		if !w.credentialRateLimiter().allow(credID, nodeProbeCredentialRateCap, nodeProbeCredentialRateWindow) {
			nodeProbeCredentialRateGateTotal.WithLabelValues(source, "credential_rate_cap").Inc()
			nodeProbeQueueSubmissionTotal.WithLabelValues(source, "rate_limited").Inc()
			nodeProbeQueueSubmissionDuration.WithLabelValues(source, "rate_limited").Observe(time.Since(start).Seconds())
			// ★ 排期面延后一个窗口 ★：该对仍留在库里、下个窗口自然到期；
			// 不推它的话泵会在同一批行上空转（队头阻塞饿死其它凭据的探针）。
			w.deferCredentialRateGatedRow(ctx, credID, model)
			return false, nil
		}
	}

	task := ProbeQueueTask{
		CredentialID: int64(credID),
		TenantID:     tenantID,
		RawModel:     model,
		Command:      "node_probe",
		Mode:         "multi_round",
		// 2026-08-13: 常用模型更高优先级（默认 80），抢占式先执行；非常用 60。
		Priority:    FeaturedQueuePriority(model, 60),
		MaxAttempts: nodeProbeMaxAttempts,
		NextRunAt:   time.Now().Add(5 * time.Second),
		Automatic:   source != "admin",
		Source:      source,
		ParentReqID: parentReqID,
		DedupKey:    buildNodeProbeTaskID(credID, model),
	}

	var (
		inserted        bool
		lastErr         error
		firstAttemptErr error
	)
	for attempt := 1; attempt <= nodeProbeQueueSubmitMaxAttempts; attempt++ {
		attemptCtx, attemptCancel := context.WithTimeout(ctx, time.Second)
		_, ins, err := w.enqueue(attemptCtx, task)
		attemptCancel()
		if err == nil {
			inserted = ins
			outcome := "success"
			if !ins {
				outcome = "duplicate"
			}
			nodeProbeQueueSubmissionTotal.WithLabelValues(source, outcome).Inc()
			nodeProbeQueueSubmissionDuration.WithLabelValues(source, outcome).Observe(time.Since(start).Seconds())
			if attempt > 1 {
				slog.Info("node_probe_worker: submit via queue succeeded after retry",
					"credential_id", credID, "model", model, "source", source,
					"attempts", attempt, "inserted", ins)
			} else {
				slog.Info("node_probe_worker: submit via queue",
					"credential_id", credID, "model", model, "source", source, "inserted", ins)
			}
			return inserted, nil
		}
		// 2026-09-05 noise-reduction: deterministic gate rejections must not
		// consume the retry budget. The eligibility gate (probe_queue.go
		// automaticTaskEligible) reads current credential/provider state and
		// the URSM scope gate is static for the process lifetime, so neither
		// can flip between two attempts milliseconds apart. The model-scope
		// gate (2026-11-05, ErrProbeModelOutOfAutomaticScope) belongs here
		// too: featured ∪ recent-usage membership only changes on the
		// minutes-scale tier refresh, never between retries. Omitting it made
		// every out-of-scope model row burn 3 retries + persistSubmitFailure
		// (stamping last_err_code=queue_submit_failed over the real backoff
		// evidence) and the pump failure branch never advanced next_retry_at,
		// i.e. a self-sustaining re-pump loop at one full retry cycle per
		// 45s tick (审计 2026-11-06 P-1, glm-5.3 flood 同族).
		// Mirror the consumption-side branch (probe_queue_worker.go
		// processTask: single Info + settle-as-skip) instead. No
		// persistSubmitFailure: a gate rejection is a business skip, not
		// queue_submit_failed.
		if errors.Is(err, ErrProbeAutomaticIneligible) ||
			errors.Is(err, ErrProbeOutOfScope) ||
			errors.Is(err, ErrProbeModelOutOfAutomaticScope) {
			outcome := "skipped_out_of_scope"
			if errors.Is(err, ErrProbeAutomaticIneligible) {
				outcome = "skipped_ineligible"
			}
			nodeProbeQueueSubmissionTotal.WithLabelValues(source, outcome).Inc()
			nodeProbeQueueSubmissionDuration.WithLabelValues(source, outcome).Observe(time.Since(start).Seconds())
			slog.Info("node_probe_worker: enqueue rejected by deterministic gate, skipped",
				"credential_id", credID, "model", model, "source", source,
				"outcome", outcome, "error", err)
			// ★ 2026-11-07（scope skip 空转治理）：skip 返回 (false, nil)，
			//   泵无法区分「入队成功」与「skip」，会把到期行按 45s holdoff
			//   无限重拾 ⇒ 每行每 45s 一次 scope SQL 空转。这里把**已到期/
			//   即将到期**的行推到 15min 后重评 scope（不动计数与错误字段
			//   ——那是执行层的）；真实流量回来的第一发 Submit（INV-2）仍会
			//   立即 re-arm。
			w.deferScopeSkippedRow(ctx, credID, model)
			return false, nil
		}
		if attempt == 1 {
			firstAttemptErr = err
		}
		lastErr = err
		slog.Warn("node_probe_worker: enqueue via queue failed, retrying",
			"credential_id", credID, "model", model, "source", source,
			"attempt", attempt, "max_attempts", nodeProbeQueueSubmitMaxAttempts,
			"error", err)
		if attempt < nodeProbeQueueSubmitMaxAttempts {
			nodeProbeQueueSubmissionRetriesTotal.WithLabelValues(source).Inc()
			backoff := nodeProbeQueueSubmitBaseBackoff
			for i := 1; i < attempt; i++ {
				backoff = time.Duration(float64(backoff) * nodeProbeQueueSubmitBackoffMult)
				if backoff > nodeProbeQueueSubmitMaxBackoff {
					backoff = nodeProbeQueueSubmitMaxBackoff
					break
				}
			}
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				nodeProbeQueueSubmissionTotal.WithLabelValues(source, "failed").Inc()
				nodeProbeQueueSubmissionDuration.WithLabelValues(source, "failed").Observe(time.Since(start).Seconds())
				return false, fmt.Errorf("enqueue probe task: ctx cancelled mid-retry: %w", ctx.Err())
			case <-timer.C:
			}
		}
	}

	// All attempts exhausted. Persist the failure so operators and the
	// next pump tick can both see it (best-effort: persistence failure
	// must not mask the original enqueue error).
	if w.db != nil {
		w.persistSubmitFailure(credID, model, firstAttemptErr, lastErr)
	}
	nodeProbeQueueSubmissionTotal.WithLabelValues(source, "failed").Inc()
	nodeProbeQueueSubmissionDuration.WithLabelValues(source, "failed").Observe(time.Since(start).Seconds())
	slog.Error("node_probe_worker: enqueue via queue exhausted retries",
		"credential_id", credID, "model", model, "source", source,
		"attempts", nodeProbeQueueSubmitMaxAttempts,
		"last_error", lastErr,
	)
	return false, fmt.Errorf("enqueue probe task: exhausted %d attempts: %w",
		nodeProbeQueueSubmitMaxAttempts, lastErr)
}

// deferScopeSkippedRow paces the scope-gate skip: push a due (or about-to-be-
// due) row's next_retry_at out to the scope recheck horizon so the pump stops
// re-picking it every 45s holdoff. Only the schedule moves — consecutive
// counters, last_err_code and paused belong to the probe execution layer and
// must not be touched by a submission-side gate verdict. Rows parked in the
// future (healthy 30-day parks, mid-ladder schedules) are left alone.
//
// Best-effort: a failed UPDATE must not turn a business skip into a
// submission error (the caller has already returned (false, nil) semantics);
// the next pump tick re-picks the row and the loop is merely the pre-fix
// 45s churn for one more cycle.
// deferScopeSkippedRowSQL is the schedule-only defer for a scope-gate skip.
// The upper bound on next_retry_at (≤ now()+horizon) is load-bearing: it must
// never touch healthy-parked (30-day) or mid-ladder future schedules — only a
// row that is due (or within one horizon of due) may be pushed out.
func deferScopeSkippedRowSQL() string {
	return `
		UPDATE node_probe_state
		SET next_retry_at = now() + $3::interval,
		    updated_at = now()
		WHERE credential_id = $1
		  AND raw_model_name = $2
		  AND paused = FALSE
		  AND next_retry_at <= now() + $3::interval
	`
}

// scheduleExec returns the Exec surface for schedule-side bookkeeping: the
// test seam when injected, the pool otherwise.
func (w *NodeProbeWorker) scheduleExec() nodeProbeAuditDB {
	if w == nil {
		return nil
	}
	if w.stateExecDB != nil {
		return w.stateExecDB
	}
	if w.db == nil {
		return nil
	}
	return w.db
}

func (w *NodeProbeWorker) deferScopeSkippedRow(ctx context.Context, credID int, model string) {
	exec := w.scheduleExec()
	if exec == nil {
		return
	}
	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tag, err := exec.Exec(runCtx, deferScopeSkippedRowSQL(),
		credID, model, fmt.Sprintf("%d seconds", int(nodeProbeScopeSkipRecheck.Seconds())))
	if err != nil {
		slog.Warn("node_probe_worker: scope-skip schedule defer failed",
			"credential_id", credID, "model", model, "error", err)
		return
	}
	if tag.RowsAffected() > 0 {
		slog.Info("node_probe_worker: scope-skipped row rescheduled for scope re-eval",
			"credential_id", credID, "model", model,
			"recheck_seconds", int(nodeProbeScopeSkipRecheck.Seconds()))
	}
}

// RearmCredentialFailures wakes the failed probe rows of a credential whose
// credential-level state just recovered (quota cleared by BalanceQuotaProbe /
// PeriodicQuotaProbe / v2 writeHealth, availability recovered by the 30s
// tick). The per-pair ladder — and the 2026-11-07 quota pin that parks
// quota-failed rows at the announced recover_at — relies on this event to
// verify recovery promptly instead of waiting out the parked horizon: the
// next pump tick (30s) re-enqueues the rows, a direct success restores
// bindings + view routability.
//
// Only scheduling moves: rows with last_direct_ok=TRUE (healthy parks) and
// paused rows are untouched; counters/err fields stay with the execution
// layer. Best-effort — a failed wake costs at most one ladder interval.
// rearmCredentialFailuresSQL wakes only future-scheduled failed rows:
// `next_retry_at > now()` bounds the write to parked/laddered rows (due rows
// are already being picked), `last_direct_ok IS DISTINCT FROM TRUE` keeps
// healthy parks parked, `paused = FALSE` keeps operator pauses respected.
func rearmCredentialFailuresSQL() string {
	return `
		UPDATE node_probe_state
		SET next_retry_at = now(),
		    updated_at = now()
		WHERE credential_id = $1
		  AND paused = FALSE
		  AND next_retry_at > now()
		  AND last_direct_ok IS DISTINCT FROM TRUE
		  -- ★ 2026-11-07（探测浪费根修轮）：凭据处于**带未来重置点的用尽窗口**
		  --   时不做事件回拉 —— 那不是恢复信号，是每次可用性翻转都把全部失败
		  --   行拉回 now() 的放大器（211 实测：用尽凭据的 availability 翻转
		  --   ⇒ 每 2~4 分钟全量重探）。重置点由 quota_periodic_recover 翻 ok
		  --   后（窗口结束、守卫放行）统一回拉；提前充值/重置由凭据级探测
		  --   成功 → writeHealth 翻 ok → onQuotaRecovered 回拉（同样已出窗口）。
		  AND NOT EXISTS (
		      SELECT 1 FROM credentials c
		      WHERE c.id = $1
		        AND c.quota_state IN ('periodic_exhausted', 'balance_exhausted', 'permanently_exhausted')
		        AND c.quota_recover_at IS NOT NULL
		        AND c.quota_recover_at > now()
		  )
	`
}

func (w *NodeProbeWorker) RearmCredentialFailures(credID int) {
	exec := w.scheduleExec()
	if exec == nil || credID <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tag, err := exec.Exec(ctx, rearmCredentialFailuresSQL(), credID)
	if err != nil {
		slog.Warn("node_probe_worker: rearm credential failures failed",
			"credential_id", credID, "error", err)
		return
	}
	if tag.RowsAffected() > 0 {
		slog.Info("node_probe_worker: credential recovered — failed probe rows re-armed for the pump",
			"credential_id", credID, "rows", tag.RowsAffected())
	}
}

// requestFailureTriggerThrottled implements the P0-2 request_failure
// pair-level frequency gate (2026-09-26). It reports whether a
// request_failure trigger for (credID, model) should be skipped because:
//
//   - the pair is mid-ladder with a probe already scheduled —
//     next_retry_at in the future on a row carrying error evidence
//     (recorded err code or pending failure counter, the same evidence
//     pumpDueStatesSQL keys on). Healthy-parked rows never match this
//     arm: a fresh real failure must still re-arm them immediately
//     (INV-2). Mirror semantics of the legacy nodeProbeSubmitUpsertSQL,
//     which likewise refuses to collapse a mid-ladder schedule.
//   - or the last probe ran within minGapSeconds — a probe just executed
//     for this pair; an immediate re-trigger adds no information.
//
// Absent row, read error, or non-positive gap → false (fail open: a
// trigger must not be lost to a flaky read; the gap knob itself is the
// kill-switch). The SQL semantics are pinned by the TEST_PG_URL-gated
// contract test; unit tests stub requestFailureThrottleFn for wiring.
func (w *NodeProbeWorker) requestFailureTriggerThrottled(ctx context.Context, credID int, model string, minGapSeconds int) bool {
	if w == nil || minGapSeconds <= 0 {
		return false
	}
	if w.requestFailureThrottleFn != nil {
		return w.requestFailureThrottleFn(ctx, credID, model, minGapSeconds)
	}
	if w.db == nil {
		return false
	}
	qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var throttled bool
	err := w.db.QueryRow(qCtx, requestFailureThrottleSQL(), credID, model, minGapSeconds).Scan(&throttled)
	if err != nil {
		return false
	}
	return throttled
}

// requestFailureThrottleSQL is the single source of the throttle predicate,
// shared by the production read above and the TEST_PG_URL-gated contract
// test that pins its semantics against a real database. Params: $1 credID,
// $2 model, $3 min gap seconds.
func requestFailureThrottleSQL() string {
	return `
		SELECT (COALESCE(nps.last_err_code, '') <> '' OR COALESCE(nps.consecutive_failures, 0) > 0)
		   AND (nps.next_retry_at > now()
		        OR nps.last_attempt_at > now() - make_interval(secs => $3))
		FROM node_probe_state nps
		WHERE nps.credential_id = $1 AND nps.raw_model_name = $2`
}

// loadConsecutiveFailures reads node_probe_state.consecutive_failures for a
// pair without creating the row (2026-09-26 P0-2, 队列任务代际 attempt 重置).
// ok=false on absent row or read error — callers fail open to the queue
// task's own attempt counter.
func (w *NodeProbeWorker) loadConsecutiveFailures(ctx context.Context, credID int, model string) (int, bool) {
	if w == nil || w.db == nil {
		return 0, false
	}
	qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var cf int
	err := w.db.QueryRow(qCtx, `
		SELECT consecutive_failures FROM node_probe_state
		WHERE credential_id = $1 AND raw_model_name = $2`,
		credID, model).Scan(&cf)
	if err != nil {
		return 0, false
	}
	return cf, true
}

// persistSubmitFailure records the final submission error onto
// node_probe_state. It must NOT modify consecutive_failures /
// next_retry_at / next_retry_seconds / paused — those columns are owned
// by the probe-execution layer (runOne) and pollution here would skew
// the 5s→30s→60s→5m→1h→2h→6h backoff ladder for transient DB blips
// that have nothing to do with upstream health.
//
// We update last_err_code / last_err_detail / updated_at for an existing
// row, or INSERT a placeholder row (next_retry_at=now() so the next
// pump tick picks it up; paused=FALSE; in_flight_until=NULL) so the
// failure is queryable even on a credential that has not yet produced a
// real probe run. The error detail is truncated to
// nodeProbeQueueSubmitErrDetailMax bytes to stay within TEXT bounds.
func (w *NodeProbeWorker) persistSubmitFailure(credID int, model string, firstErr, lastErr error) {
	if w.db == nil || (firstErr == nil && lastErr == nil) {
		return
	}
	detail := lastErr
	if detail == nil {
		detail = firstErr
	}
	detailStr := detail.Error()
	if len(detailStr) > nodeProbeQueueSubmitErrDetailMax {
		detailStr = detailStr[:nodeProbeQueueSubmitErrDetailMax] + "…(truncated)"
	}
	firstStr := ""
	if firstErr != nil {
		firstStr = firstErr.Error()
		if len(firstStr) > nodeProbeQueueSubmitErrDetailMax {
			firstStr = firstStr[:nodeProbeQueueSubmitErrDetailMax] + "…(truncated)"
		}
	}
	// Use a short independent ctx so a caller-cancelled ctx cannot stop us
	// from recording the failure.
	persistCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if _, err := w.db.Exec(persistCtx, `
		UPDATE node_probe_state
		SET last_err_code  = $3,
		    last_err_detail = $4,
		    updated_at      = now()
		WHERE credential_id = $1 AND raw_model_name = $2
	`, credID, model, nodeProbeQueueSubmitErrCode, detailStr); err != nil {
		slog.Warn("node_probe_worker: persist submit failure (update) failed",
			"credential_id", credID, "model", model, "error", err)
		return
	}
	// INSERT path uses ON CONFLICT DO NOTHING so we never overwrite a row
	// that the probe worker has already started managing. Keep the normal
	// probe backoff untouched; this timestamp only rate-limits infrastructure
	// submission failures while the queue/database is unavailable.
	if _, err := w.db.Exec(persistCtx, `
		INSERT INTO node_probe_state (
			credential_id, raw_model_name,
			consecutive_failures, consecutive_successes,
			last_attempt_at, next_retry_at, next_retry_seconds,
			paused, in_flight_until,
			last_direct_ok, last_gateway_ok,
			last_err_code, last_err_detail,
			updated_at
		) VALUES (
			$1, $2, 0, 0,
			NULL, now() + $5::interval, 5,
			FALSE, NULL,
			NULL, NULL,
			$3, $4,
			now()
		)
		ON CONFLICT (credential_id, raw_model_name) DO NOTHING
	`, credID, model, nodeProbeQueueSubmitErrCode, detailStr,
		fmt.Sprintf("%d seconds", int(nodeProbeQueueSubmitFailureHoldoff.Seconds()))); err != nil {
		slog.Warn("node_probe_worker: persist submit failure (insert) failed",
			"credential_id", credID, "model", model, "error", err)
	}
	if firstStr != "" && firstStr != detailStr {
		slog.Warn("node_probe_worker: enqueue retries did not improve the error",
			"credential_id", credID, "model", model,
			"first_error", firstStr, "last_error", detailStr)
	}
}

// pumpDueStatesToQueue feeds due node_probe_state rows into the unified
// credential_probe_queue. In unified-queue mode the legacy picker loop is
// parked, so these rows (written by failures, watchdogs, and the hourly
// healthy-mark reconciler) had no consumer at all — the dashboards kept
// counting them as "ready probes" while zero probes executed (2026-08-18
// glm-5.2 incident: 569 ready / 0 probing, oldest due since 2026-06-19).
// Pumping keeps node_probe_state as the scheduling surface and the queue as
// the execution surface. Enqueue dedup (buildNodeProbeTaskID) makes repeat
// pumps a no-op; the holdoff UPDATE stops a tight re-pump loop.
func (w *NodeProbeWorker) pumpDueStatesToQueue(ctx context.Context) {
	if w == nil || w.db == nil || w.probeQueue == nil {
		return
	}
	qCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// 2026-11-05: pull recoverable futures that still sit beyond the recovery
	// SLA (legacy 1h/2h/6h ladder rows) so a healthy supplier is re-checked
	// within ~5 minutes after deploy without waiting out the old schedule.
	// ★★ 2026-11-05（12h 审计轮 · P-11）：★ clamp **曾经与下面的泵查询共用同一个 10s qCtx**
	//   ★ ⇒ ⇒ clamp 一旦超时/等锁，**同一个 ctx 被取消** ⇒ ⇒ 泵查询随之失败
	//   ★ ⇒ ⇒ 整个这一轮「到期探测入队」直接丢掉（★ 症状与 2026-08-18 那次
	//   ★   「仪表盘显示 ready probes、实际零探测」同类：★ 排空队列的那一步没跑）。
	//   ★ ⇒ ⇒ 现在 clamp 用**自己的 ctx 与自己的预算**，泵的预算不再被它吃掉。
	clampCtx, clampCancel := context.WithTimeout(ctx, nodeProbeClampTimeout)
	w.clampRecoverableProbeSchedules(clampCtx)
	clampCancel()
	rows, err := w.db.Query(qCtx, pumpDueStatesSQL(), nodeProbeQueuePumpBatch,
		int(nodeProbeCredentialRateWindow.Seconds()), nodeProbeCredentialRateCap)
	if err != nil {
		slog.Warn("node_probe_worker: pump due states query failed", "error", err)
		return
	}
	defer rows.Close()
	type dueRow struct {
		credID int
		model  string
		tenant string
	}
	var due []dueRow
	for rows.Next() {
		var r dueRow
		if err := rows.Scan(&r.credID, &r.model, &r.tenant); err != nil {
			slog.Warn("node_probe_worker: pump due states scan failed", "error", err)
			return
		}
		due = append(due, r)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("node_probe_worker: pump due states iterate failed", "error", err)
		return
	}
	for _, r := range due {
		// 'periodic' (not 'request_failure'): these are scheduled re-probes,
		// and the CHECK constraint on credential_probe_queue.source rejects
		// anything outside its enum anyway.
		//
		// 2026-09-03 P1.2 fix: only update next_retry_at when probe submission
		// succeeds. If submission fails, keep the old next_retry_at so the next
		// recovery cycle can retry. This ensures the backoff ladder actually
		// executes probes instead of silently advancing the schedule without
		// doing any work.
		//
		// 2026-09-03 P1.3 follow-on: submitViaQueueSource returns
		// (inserted, error). The `inserted` flag tells us whether THIS call
		// produced a new row in credential_probe_queue (vs. dedup-collapsing
		// an existing one). For the holdoff branch it does not matter —
		// either way the queue now owns the task — so we keep the P1.2
		// behaviour: any non-error advances next_retry_at by
		// nodeProbeQueuePumpHoldoff so the next tick doesn't re-pump before
		// the queue can claim the row.
		if _, err := w.submitViaQueueSource(r.credID, r.model, r.tenant, "", "periodic"); err != nil {
			slog.Warn("node_probe_worker: pump submit failed, will retry in next cycle",
				"credential_id", r.credID, "model", r.model, "error", err)
			continue
		}
		// Submission succeeded (or dedup-collapsed): advance the row so the
		// next tick doesn't re-pump it before the queue has a chance to
		// execute/claim it. Real outcomes (success reset / failure backoff)
		// overwrite this via mirrorNodeProbeState.
		if _, err := w.db.Exec(qCtx, `
				UPDATE node_probe_state
				SET next_retry_at = now() + $3::interval, updated_at = now()
				WHERE credential_id = $1 AND raw_model_name = $2 AND next_retry_at <= now()`,
			r.credID, r.model, fmt.Sprintf("%d seconds", int(nodeProbeQueuePumpHoldoff.Seconds()))); err != nil {
			slog.Warn("node_probe_worker: pump holdoff update failed",
				"credential_id", r.credID, "model", r.model, "error", err)
		}
	}
	if len(due) > 0 {
		slog.Info("node_probe_worker: pumped due states to queue", "count", len(due))
	}
}

// pumpDueStatesSQL is extracted for guard tests (same pattern as
// probe_queue.go reviveExpiredReadySQL). Beyond the paused/due filters it
// applies the SAME automatic-probe eligibility gate the queue enforces at
// Enqueue (automaticProbeEligibilityExistsSQL — credential active +
// lifecycle active + not manually disabled, provider enabled + not manually
// disabled). Rows for disabled credentials/providers are rejected
// deterministically at the queue boundary (ErrProbeAutomaticIneligible), so
// pumping them could never succeed — it only produced the per-cycle
// "enqueue via queue exhausted retries" ERROR spam (3 WARNs + 1 ERROR per
// credential per 30s tick, ~75 ERRORs/cycle; docs
// 2026-09-05-pg-error-audit-and-environment §5 P1). Keeping the gate in
// WHERE (evaluated before ORDER BY/LIMIT) means ineligible rows do not
// consume the nodeProbeQueuePumpBatch slots, and they re-enter the pump
// automatically the moment their credential/provider is re-enabled — probe
// semantics are unchanged, the futile enqueue attempts are gone. The outer
// alias is `cred` so it cannot shadow the EXISTS fragment's own
// `credentials c` / `providers p` aliases.
//
// 2026-09-11 P3 (handoff 2026-09-11-selfcheck-necessity-gate 遗留项 5): the
// pump also filters rows whose binding chain is broken — no
// credential_model_bindings row, dangling cmb.provider_model_id, or
// provider_models.raw_model_name mismatch. resolveDirectTarget returns "no
// rows" for exactly these pairs, so each pumped row ran a full doomed probe
// lifecycle (claim → in-flight tile → endpoint-build failure → audit row)
// and the missing-binding short-circuit in ProbeService.Run then dropped the
// state with a best-effort DELETE — which, on failure, left the row behind
// for the next pump tick to re-enqueue: the same churn loop the necessity
// skip path had, minus the retry or the counters. The pump is the ONLY
// recurring scheduler that ignored the binding chain (every
// credential_recovery path — recoverExpiredBindings, the stale-state
// reconciler, the lookback scan — JOINs it), so filtering here closes the
// loop at its source. The predicate is deliberate EXISTENCE ONLY (no
// available/manual gates): resolveDirectTarget probes any pair whose binding
// merely exists, so a stricter filter would stop pumping probeable rows, and
// a (re)created binding lets the row re-enter the pump automatically —
// mirroring the eligibility gate's re-entry semantics.
//
// 2026-09-20 probe-volume policy (INV-1): the pump only enqueues rows with
// row-level error evidence (recorded err code, pending failure counter, or
// never confirmed healthy). Healthy-parked rows — including legacy rows whose
// 30-day-parked next_retry_at has elapsed — stay out: probing a pair that
// succeeded (business or probe) with zero error signal is exactly the
// "normal-state continuous probing" this policy removes. The first real
// failure flips the row back into this filter via Submit's re-arm.
func pumpDueStatesSQL() string {
	// ★★★ 2026-12-21（12h 审计轮）：**闸改成一次性聚合 ＋ 给「已排」加占用上界** ★★★
	//
	// ★ 缺陷①：闸原本写成**两个逐行相关子查询** ★
	//   ⇒ 代价是 O(候选行数 × 扫描行数) ⇒ 而泵查询只有 10s 超时、
	//     超时即**整轮丢弃**（⇒ 与 2026-08-18「仪表盘显示 ready、实际零探测」同型）
	//   ⇒ 且 credential_probe_queue **没有任何 credential_id 打头的索引**
	//     （四个索引分别以 dedup_key / source_event_id / (priority,next_run_at,id) /
	//      expires_at 打头）⇒ 子查询只能顺序扫描。
	//
	// ★ 缺陷②：「已入队未执行」的计数**没有上界** ★
	//   ⇒ ReviveExpiredReady（bg/probe_queue.go）会把 attempt < max_attempts 的
	//     'ready' 行**无限复活**（只续 TTL、不置 expired）⇒ 某凭据攒够 20 行
	//     僵尸 'ready' 之后，该凭据的闸**恒为假** ⇒ 泵永久不再选它、
	//     恢复路径永久 defer 它 ⇒ 凭据永久不可路由。
	//
	// ★ 修法 ★
	//   ① 两个子查询合并成**两个带 GROUP BY 的 CTE**，各算一次 ⇒ 代价与候选行数无关；
	//   ② 队列侧只计**仍在占用**的行（expires_at > now()）⇒ 僵尸行不再永久锁死凭据。
	return `
		WITH probe_recent AS (
			SELECT npr.credential_id, COUNT(*) AS recent_runs
			  FROM node_probe_runs npr
			 WHERE npr.started_at > now() - make_interval(secs => $2)
			 GROUP BY npr.credential_id
		),
		probe_busy AS (
			SELECT npq.credential_id, COUNT(*) AS busy_rows
			  FROM credential_probe_queue npq
			 WHERE npq.status IN ('ready', 'running')
			   AND npq.expires_at > now()
			 GROUP BY npq.credential_id
		)
		SELECT nps.credential_id, nps.raw_model_name, COALESCE(cred.tenant_id, 'default')
		FROM node_probe_state nps
		JOIN credentials cred ON cred.id = nps.credential_id
		LEFT JOIN probe_recent pr ON pr.credential_id = nps.credential_id
		LEFT JOIN probe_busy  pb ON pb.credential_id = nps.credential_id
		WHERE nps.paused = FALSE AND nps.next_retry_at <= now()
		  AND ` + nodeProbeObservationCadenceSQL("nps") + `
		  AND ` + nodeProbeErrorEvidenceSQL("nps") + `
		  AND ` + automaticProbeEligibilityExistsSQL("nps.credential_id") + `
		  -- ★ 2026-12-21（L445 轮 · 探针自我放大根修）：**凭据级**速率闸。
		  --   对级退避**管不住**凭据级限额（上游限额按 API key 计，覆盖它名下
		  --   所有模型）⇒ 一个有上千个模型对的凭据，每个对各自独立重试 ⇒
		  --   聚合速率无界 ⇒ 探针把自己打 429。
		  --   211 实测：凭据 99023 有 1258 对，2h 内 2483 轮里 2260 轮 429，
		  --   而它的真实业务请求是 0；全局探针成功率 0.46%。
		  --   ⇒ 这里按「最近窗口内该凭据已发过的探针轮数」封顶。
		  --   ★ 判据读的是 node_probe_runs（执行面），不是 node_probe_state
		  --     （排期面）—— 后者只记「排过」，记不住「真发过几轮」。
		  -- ★★ 2026-12-21（L445 轮 · 第二版）：**并上「已入队未执行」的量** ★★
		  --   ★ 原形态只数 node_probe_runs ⇒ ★ 同一窗口内可以「先放 20 个、
		  --     它们还没跑完、再放 20 个」⇒ ★ 实测出现 **30 轮/分钟**的尖峰 ★
		  --   ⇒ ★ 闸不是硬上限 ★
		  --   ★ 修法：把 credential_probe_queue 里 status IN ('ready','running')
		  --     的行**一并计入** ⇒ ★ 「已发 ＋ 已排」才是真实占用 ★
		  --   ⇒ ★ 窗口内总占用 ≤ 闸值 ⇒ ★ 真硬上限 ★
		  -- ★★ 2026-12-21（12h 审计轮 · F1）：**两个逐行相关子查询 ⇒ 两个 CTE 聚合** ★★
		  --   ★ 原形态是 O(候选行数 × 扫描行数) ⇒ 而 credential_probe_queue
		  --     **没有 credential_id 打头的索引** ⇒ 只能顺序扫描；
		  --     泵查询只有 10s 超时、超时即整轮丢弃 ⇒ 这条形态可能让泵直接停摆。
		  --   ★ 现在：两个 CTE 各算一次（GROUP BY credential_id）⇒ LEFT JOIN 命中即用。
		  -- ★★ 同轮 F1：队列侧加**占用上界**（expires_at > now()） ★★
		  --   ★ ReviveExpiredReady 会无限复活 attempt < max_attempts 的 'ready' 行
		  --     ⇒ 无上界的计数会让僵尸行把某凭据的闸**永久压成假** ⇒ 该凭据永不恢复。
		  AND COALESCE(pr.recent_runs, 0) + COALESCE(pb.busy_rows, 0) < $3
		  AND EXISTS (
			SELECT 1
			FROM credential_model_bindings cmb
			JOIN provider_models pm ON pm.id = cmb.provider_model_id
			WHERE cmb.credential_id = nps.credential_id
			  AND pm.raw_model_name = nps.raw_model_name
		  )
		ORDER BY nps.next_retry_at
		LIMIT $1`
}

// clampRecoverableProbeSchedulesSQL pulls next_retry_at forward when a
// recoverable (timeout/network/5xx/429) error row is still scheduled beyond
// the recovery SLA. Permanent parks (404/410/protocol) are left alone.
//
// ★ 2026-11-29（节点误停泊轮）：可恢复清单补 concurrent —— 请求路径写进
// node_probe_state 的错误码（executor 的 transientSuppressErrorCode：上游
// 429/503「并发 / TPM 超限」⇒ concurrent）。探针路径写的是 http_429：同一个
// 上游状况、两套词表，清单只认探针那套 ⇒ 请求路径的可恢复行享受不到恢复
// SLA。211 实证：7 行 concurrent（nvidia cred 8/18/19/23 等，各有成功史）排在
// 30 天后，这道兜底因词表缺项整段失效。
func clampRecoverableProbeSchedulesSQL() string {
	// ★★ 2026-12-05（12h 修订审计轮 · P2-1）：**就地订正可达 population** ——
	//   这条 UPDATE 的谓词是 `next_retry_at > now() + make_interval(secs => $1)`
	//   ⇒ 它**只处理「排期在未来、且超出恢复 SLA」的行**。
	//   ★ 而 2026-12-05 那笔（f51377e6c）补 'queue_submit_failed' 时声称要救的是
	//     「211 实测 62 行，其中 **59 行 next_retry_at 已过期**、5 行自 2026-11-28
	//     起卡住」——**已到期行不在本条的可达范围内** ⇒ 那次改动实际只覆盖
	//     62 行里「排期在未来且超出 SLA」的那一小部分。
	//   ⇒ 已到期行归 pumpDueStatesSQL 管；而那条路径**不含**「可恢复错误码清单」，
	//     只有 观测节奏 / 自动探测资格 / 绑定 EXISTS 等谓词 ⇒ 那 5 行被卡住的
	//     原因**不是错误码词表**（待生产只读核对定性）。
	//   ★ ⇒ 补错误码的**方向仍然是对的**（queue_submit_failed 是系统侧失败、
	//     100% 可恢复），本轮只订正**收益口径**，不改实现。
	// ★★ 2026-11-05（12h 审计轮 · P-11）：★ 这条 UPDATE 原来**没有上界** ⇒
	//   ★ 它要改的行数取决于表有多大 ⇒ ★ 行锁足迹与执行时长都不可预测。
	//   ★ ⇒ 改成【CTE + LIMIT】的一批（★ 先按 next_retry_at 取最「该被拉回」的那批）。
	//   ★ ★★ 为什么用 ctid 而不是业务列：★ node_probe_state **有**唯一键
	//   ★   （node_probe_state_pkey = (credential_id, raw_model_name)；建表迁移
	//   ★   341/402 即带 PRIMARY KEY，规范 schema 见 sql/schema/01-schema.sql，
	//   ★   ★ 211 生产库 2026-11-08 实测确认存在）⇒ 用业务列定位**本可以**工作。
	//   ★   ⇒ 但 ctid 仍有独立价值：**单语句内的物理行标识** ⇒ ★ 即便将来该表
	//   ★   被改造成无唯一键形态，ctid 仍给出严格上界（业务列在无唯一键时会
	//   ★   放大行数 ⇒ 上界失效）。
	//   ★   （★ 若并发事务刚改过该行，ctid 变了 ⇒ 该行这一轮被跳过 ⇒ 无害。）
	// ★★ 2026-11-08（第 51 增量审计 F-2）：★ 原注释断言「node_probe_state
	//   **没有唯一键**」——**该断言与事实相反**（PK 一直存在；341/402 建表即带）。
	//   ★ 实现的 ctid 方案本身安全（且在无唯一键形态下更稳），本轮**只订正事实**、
	//   ★ 不改实现 —— 判据与注释若都建立在一条假事实上，会误导后续维护者。
	return `
		WITH victims AS (
			SELECT ctid
			FROM node_probe_state
			WHERE paused = FALSE
			  AND next_retry_at > now() + make_interval(secs => $1)
			  AND ` + nodeProbeErrorEvidenceSQL("node_probe_state") + `
			  AND COALESCE(consecutive_failures, 0) < $3
			  AND COALESCE(last_err_code, '') <> ''
			  AND lower(COALESCE(last_err_code, '')) NOT LIKE '%404%'
			  AND lower(COALESCE(last_err_code, '')) NOT LIKE '%410%'
			  AND lower(COALESCE(last_err_code, '')) NOT IN (
				'model_not_served', 'probe_http_404', 'http_404', 'http_410',
				'endpoint_build', 'request_build', 'decrypt_failed'
			  )
			  AND (
				lower(last_err_code) LIKE 'timeout%'
				OR lower(last_err_code) LIKE '%network%'
				OR lower(last_err_code) LIKE '%connection%'
				OR lower(last_err_code) LIKE 'http_5%'
				OR lower(last_err_code) IN ('http_429', 'rate_limit', 'upstream_down', 'empty_response',
					'dns_error', 'request_error', 'concurrent',
					-- ★ 2026-12-05（211 生产实测 · 探测状态不更新轮）：补 queue_submit_failed。
					--   这是**系统侧**失败（探针任务没能提交进队列），不是上游故障
					--   ⇒ 100% 可恢复：重排一次就行。此前它不在清单里 ⇒
					--   211 实测 62 行 node_probe_state 落在该错误码，其中 59 行
					--   next_retry_at 已过期却没人来复检（其中 5 行自 2026-11-28
					--   起就卡住 ⇒ 状态一周多没更新过）。
					'queue_submit_failed')
			  )
			ORDER BY next_retry_at DESC
			LIMIT $2
		)
		UPDATE node_probe_state s
		SET next_retry_at = now() + make_interval(secs => $1),
		    next_retry_seconds = $1,
		    updated_at = now()
		FROM victims v
		WHERE s.ctid = v.ctid`
}

func (w *NodeProbeWorker) clampRecoverableProbeSchedules(ctx context.Context) {
	if w == nil || w.db == nil {
		return
	}
	sec := int(probeRecoveryMaxBackoff().Seconds())
	if sec <= 0 {
		sec = 300
	}
	// ★★ 一批上界（★ 防止这条 UPDATE 一次改掉整张表 ⇒ 行锁足迹与时长都可预测）。
	// ★★ 2026-11-07（持续失败升级）：$3 = 阈值 —— consecutive_failures ≥ 阈值的
	//   ★ 行被排除（它们的远期排程是升级裁决，不是遗留漂移；clamp 不得把
	//   ★ 升级拉回 5 分钟）。
	tag, err := w.db.Exec(ctx, clampRecoverableProbeSchedulesSQL(), sec, nodeProbeClampBatch, sustainedFailureAttemptThreshold())
	if err != nil {
		slog.Debug("node_probe_worker: clamp recoverable schedules failed", "error", err)
		return
	}
	if n := tag.RowsAffected(); n > 0 {
		slog.Info("node_probe_worker: clamped recoverable probe schedules to recovery SLA",
			"rows", n, "max_backoff_seconds", sec)
	}
}

// publishProbeTask TaskType uses task.Command so node_probe / integrity_verify /
// selfcheck tasks render with their own type on the 自检 stream (2026-08-13).

// publishProbeEvent is the shared hook for node-probe lifecycle events that
// are NOT the terminal completed/failed (those go through ActiveProbeEmitter).
// It is best-effort: a nil sink or a publish error never blocks the worker.
//
// The task ID is shared with ActiveProbeEmitter.publishSink via
// buildNodeProbeTaskID so the SSE tile is updated in place across the full
// pending → in-flight → completed/failed lifecycle.
func (w *NodeProbeWorker) publishProbeEvent(credID int, model, status, source, reason string, attempt int) {
	if w == nil || w.probeSink == nil {
		return
	}
	w.probeSink.PublishProbeEvent(ProbeStreamEvent{
		ID:           buildNodeProbeTaskID(credID, model),
		TaskType:     "node_probe",
		Source:       source,
		Status:       status,
		CredentialID: int64(credID),
		RawModel:     model,
		Attempt:      attempt,
		Reason:       reason,
		TimestampMs:  time.Now().UnixMilli(),
	})
}

func nonBlockingWake(ch chan<- struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// MarkNodeProbeHealthy is the public hook for code paths outside
// NodeProbeWorker (e.g. the manual "全面探测" / TriggerAllSync flow)
// that successfully probe a (credential, model) pair and want the
// row in node_probe_state to immediately reflect healthy.
//
// Without this, the routing view v_routable_credential_models keeps
// excluding the binding until NodeProbeWorker's natural backoff
// ladder rolls over — up to the 6h ladder cap after the most recent
// failure (the ladder no longer parks rows indefinitely).
//
// The "next_retry_at = now() + 30 days" choice is the 2026-09-20 probe-volume
// policy: park, don't re-arm (docs/probe/2026-09-20-probe-volume-optimization.md).
// The pre-2026-09-20 value (+1h) meant every successful business request armed
// another probe one hour later, so healthy in-use pairs were re-probed
// indefinitely by the pump/reconcile loop. A healthy-parked row
// (last_direct_ok=TRUE, no err, no failure counter) is now invisible to every
// scheduler; the first new real failure re-arms it to now()+5s via Submit's
// ON CONFLICT healthy-parked branch.
//
// 2026-09-08: also writes through to credential_model_bindings and
// credentials (syncHealthyNodeSurfaces). The executor calls this on every
// successful business request, so both statements are guarded to be 0-row
// no-ops when the surfaces are already healthy.
func MarkNodeProbeHealthy(ctx context.Context, db *pgxpool.Pool, credentialID int, rawModel string) error {
	_, err := db.Exec(ctx, `
		INSERT INTO node_probe_state (
			credential_id, raw_model_name,
			consecutive_failures, consecutive_successes,
			last_attempt_at, next_retry_at, next_retry_seconds,
			paused, in_flight_until,
			last_direct_ok, last_gateway_ok,
			last_err_code, last_err_detail,
			updated_at
		) VALUES ($1, $2, 0, 1, now(), now() + interval '30 days', 2592000, FALSE, NULL, TRUE, TRUE, NULL, NULL, now())
		ON CONFLICT (credential_id, raw_model_name) DO UPDATE
		SET consecutive_failures = 0,
		    consecutive_successes = node_probe_state.consecutive_successes + 1,
		    last_attempt_at = now(),
		    next_retry_at = now() + interval '30 days',
		    next_retry_seconds = 2592000,
		    paused = node_probe_state.paused,
		    in_flight_until = NULL,
		    last_direct_ok = TRUE,
		    last_gateway_ok = TRUE,
		    -- ★ 2026-11-17（节点状态漂移轮）：手工下线的标记必须保留 ——
		    -- 兼容视图的「paused AND last_err_code='manual_offline' →
		    -- unknown」这一支依赖它；清掉就变 healthy_confirmed ⇒ 运维面
		    -- 看不到「这个节点是人工下线的」。
		    last_err_code = CASE
			    WHEN node_probe_state.paused AND node_probe_state.last_err_code = 'manual_offline'
			    THEN node_probe_state.last_err_code
			    ELSE NULL END,
		    last_err_detail = CASE
			    WHEN node_probe_state.paused AND node_probe_state.last_err_code = 'manual_offline'
			    THEN node_probe_state.last_err_detail
			    ELSE NULL END,
		    updated_at = now()
	`, credentialID, rawModel)
	if err != nil {
		return err
	}
	return syncHealthyNodeSurfaces(ctx, db, credentialID, rawModel)
}

// finishProbe releases the inFlight slot for key AND detaches every
// ProbeSync caller that attached as a syncWaiter for key, all under a
// single critical section. It is the single completion hook used by
// both cycle() (background probe) and the fresh-job goroutine in
// ProbeSync (synchronous probe), guaranteeing a uniform
// release→detach→close order across the two completion paths.
//
// Order matters: the slot must be released before the waiters are
// detached. A waiter that wakes and immediately retries ProbeSync must
// find the slot free and start a fresh probe. If the slot were still
// held, the retry would register a new waiter whose channel can never
// be closed (this routine deletes the map entry when it fires),
// burning the caller's entire ctx budget.
//
// Closing happens AFTER the in-flight slot release, so any waiter's
// subsequent re-PlanCandidates observes the recovered availability.
func (w *NodeProbeWorker) finishProbe(key string) {
	if w == nil {
		return
	}
	// 2026-08-07 fix: drain the in-flight slot AND the waiters for the
	// round we just completed in one critical section. Doing the two
	// ops under separate locks would let a fresh ProbeSync caller
	// re-register on the same key after the slot was released but
	// before the waiter list was detached — the close loop below
	// would then close the new round's waiter and leave the new
	// round hanging forever (the map entry was deleted, so its
	// channel could never be closed again).
	//
	// The close loop runs OUTSIDE the w.mu critical section: closing
	// the channels can take arbitrarily long and we must not hold
	// w.mu while doing it. The snapshot we hand it is safe — no
	// further goroutine can race in and append to this round's
	// waiter slice because the map entry was deleted under
	// syncWaitersMu first.
	w.mu.Lock()
	delete(w.inFlight, key)
	w.syncWaitersMu.Lock()
	chs := append([]chan struct{}(nil), w.syncWaiters[key]...)
	for _, ch := range chs {
		if observed := w.syncWaiterObservations[ch]; observed != nil {
			*observed = w.inFlightObservations[key]
		}
		delete(w.syncWaiterObservations, ch)
	}
	delete(w.inFlightObservations, key)
	delete(w.syncWaiters, key)
	w.syncWaitersMu.Unlock()
	w.mu.Unlock()
	for _, ch := range chs {
		close(ch)
	}
}

// ProbeSync fans out parallel direct→gateway probes for the supplied
// candidates and reports whether at least one pair recovered.
//
// Behaviour
// ─────────
//   - Total wall time bounded by ctx. The executor passes a 5s timeout
//     derived from the user's r.Context(); client disconnect cancels
//     the inner HTTP requests via the same ctx.
//   - For each (cred, model) that is NOT already in-flight (i.e. the
//     background cycle() did not start it in the last 5 minutes),
//     ProbeSync runs a new direct probe under nodeProbeSyncFanout
//     concurrent goroutines. The first direct.ok pair immediately
//     promotes to a gateway round; if the gateway round also passes
//     the function returns true.
//   - For each (cred, model) that IS in-flight, ProbeSync waits on a
//     per-key channel that cycle() closes at runOne completion. This
//     keeps concurrent no_candidate requests from issuing duplicate
//     probes against the same credential.
//   - The direct round's state-cache writes (updateObservedState +
//     invalidateCandidateCache) are issued the same way cycle() does
//     them, so the routing layer's next PlanCandidates sees the new
//     availability. ProbeSync does NOT modify node_probe_state — the
//     background backoff ladder is the worker's job, not the request's.
//   - Audit rows are written with trigger_kind="sync_request" so
//     dashboards can distinguish synchronous probes from the
//     request_failure / tick-driven ones.
//
// Returns true iff at least one (cred, model) is reachable directly from the
// supplier. The gateway round is still executed and recorded for diagnostics,
// but a gateway-side probe failure must not hide a recovered supplier node
// from the request router.
func (w *NodeProbeWorker) ProbeSync(
	ctx context.Context,
	candidates []credentialstate.NoCandidatesCandidate,
	tenantID string,
	parentReqID string,
) bool {
	start := time.Now()
	defer func() {
		nodeProbeSyncDuration.Observe(time.Since(start).Seconds())
	}()

	if w == nil || len(candidates) == 0 {
		nodeProbeSyncTotal.WithLabelValues("skipped").Inc()
		return false
	}

	type syncJob struct {
		key         string
		credID      int
		model       string
		reuse       bool // wait for in-flight instead of running new
		waitCh      chan struct{}
		observation *bool
	}

	jobs := make([]syncJob, 0, len(candidates))
	freshJobs := make([]syncJob, 0, len(candidates))
	for _, c := range candidates {
		if c.CredentialID == 0 || strings.TrimSpace(c.RawModel) == "" {
			continue
		}
		key := fmt.Sprintf("%d|%s", c.CredentialID, c.RawModel)

		// Single critical section for check + (register waiter | reserve
		// slot). 2026-08-07 fix: the inFlight check and the waiter
		// registration / slot reservation used to be two separate w.mu
		// critical sections, so two concurrent ProbeSync callers for the
		// same key could BOTH observe the slot free and both launch a
		// fresh probe (duplicate direct probes), and a waiter registering
		// between the owner's release and notify would be attached to a
		// map entry that finishProbe had already deleted — its channel
		// could never close. Merging the check, the waiter registration
		// and the reservation under one w.mu critical section makes
		// "one in-flight probe per (cred,model)" hold for synchronous
		// callers too. Lock order: w.mu → syncWaitersMu.
		// URSM publishes a recovery only for the probing tenant. A different
		// tenant cannot reuse that round, even while its gateway audit is pending.
		scoped := w.stateSink != nil && tenantID != ""
		if scoped {
			key = fmt.Sprintf("sync:%d:%s:%s", len(tenantID), tenantID, key)
		}
		w.mu.Lock()
		if _, busy := w.inFlight[key]; busy {
			ch := make(chan struct{})
			w.syncWaitersMu.Lock()
			w.syncWaiters[key] = append(w.syncWaiters[key], ch)
			observed := new(bool)
			if w.syncWaiterObservations == nil {
				w.syncWaiterObservations = make(map[chan struct{}]*bool)
			}
			w.syncWaiterObservations[ch] = observed
			w.syncWaitersMu.Unlock()
			w.mu.Unlock()
			nodeProbeSyncInflightWaiters.Inc()
			jobs = append(jobs, syncJob{key: key, credID: c.CredentialID, model: c.RawModel, reuse: true, waitCh: ch, observation: observed})
			continue
		}
		w.inFlight[key] = struct{}{}
		if !scoped {
			w.triggers[key] = nodeProbeTrigger{tenantID: tenantID, parentID: parentReqID}
		}
		w.mu.Unlock()

		freshJobs = append(freshJobs, syncJob{key: key, credID: c.CredentialID, model: c.RawModel})
		jobs = append(jobs, freshJobs[len(freshJobs)-1])
	}

	type freshResult struct {
		job     syncJob
		direct  nodeProbeRoundResult
		gateway nodeProbeRoundResult
	}

	results := make(chan freshResult, len(freshJobs))
	sem := make(chan struct{}, nodeProbeSyncFanout)
	var wg sync.WaitGroup
	for _, j := range freshJobs {
		j := j
		wg.Add(1)
		Go("node_probe.probeSyncFanout", func() {
			defer wg.Done()
			// Wave 3 B2③: per-credential ≤2 on top of the global fanout.
			// R57 §三.2：获取序为 per-cred → 全局（原为全局先取、goroutine
			// 内后取 per-cred——同凭据 N 个 (cred,model) 突发可在 per-cred
			// 闸前占满全部 8 个全局槽，把其它凭据的热路径探测饿在
			// sem<- 上）。改为先取 per-cred 再取全局：落选的突发 goroutine
			// 停在 credSem<- 上不占全局槽，单凭据最多经 ≤2 闸支配 2 个全
			// 局槽。无死锁：全局槽持有者已持 per-cred 槽，完成路径不再
			// 依赖任何其它资源（锁序不变：w.mu → syncWaitersMu）。
			credSem := w.credSemaphore(j.credID)
			credSem <- struct{}{}
			defer func() { <-credSem }()
			sem <- struct{}{}
			defer func() { <-sem }()
			// Ensure the in-flight slot for THIS key is released and any
			// concurrent ProbeSync caller that attached as a reuse waiter
			// is woken once the probe completes. cycle() would not fire
			// for this key (we own the slot), so without this the waiter
			// would burn its entire ctx budget. finishProbe releases the
			// slot BEFORE notifying, so a woken caller that immediately
			// retries finds the slot free (fresh path) instead of
			// re-registering a waiter that can never be closed.
			defer w.finishProbe(j.key)
			res := freshResult{job: j}
			res.direct = w.probeDirect(ctx, j.credID, j.model)
			// 2026-11-07: direct-round completion is the success evidence
			// timestamp for the write-through freshness guard (a blacklist
			// landing after this instant is newer evidence and must survive).
			directDone := time.Now()
			if res.direct.observationOnly {
				w.markProbeObservationKey(j.key)
				results <- res
				bookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				if err := w.insertNodeProbeRun(bookCtx, j.credID, j.model, "sync_request", 1, 0, res.direct, nodeProbeRoundResult{}, false, start, time.Now(), int(time.Since(start).Milliseconds())); err != nil {
					slog.Warn("node_probe_worker: inconclusive sync audit failed", "error", err)
				}
				return
			}
			// 2026-09-29 (R-vapeur2): URSM 视图写 + 候选缓存失效先行。这个
			// Redis 写是 authoritative 路由唯一的恢复信号（毫秒级、自身已
			// WithoutCancel 免疫 hold 过期），原顺序把它排在 binding/observed/
			// health 各段 DB 簿记之后 —— DB 抖动时每段挂起数秒，视图翻转被
			// 拖到 hold 边界之后，winner 投递随之超时：2026-09-29 gpt-6-astra
			// 事故三次实证（探针成功、视图翻绿、请求仍 503，winner 无人接收）。
			// 提前它使 executor 的 re-plan 立即看到恢复。
			// 2026-08-18: the sync path also drives the URSM v2 authoritative
			// router. Without this write the probe "recovered" only the PG
			// binding while PlanCandidatesWithContext kept rejecting the node
			// for its missing/expired Redis node key, so the executor's retry
			// after ProbeSync returned 503 again (glm-5.2 outage on 154).
			// Success reflects the direct round only: the gateway round is
			// routed through this same URSM filter and can 503 circularly
			// while the key is missing.
			// R42: failures honor the gateway-side predicate (see runOne) —
			// a misconfigured instance must not poison the shared node key.
			if res.direct.ok || w.ursmFailureWritable(res.direct.errCode, res.direct.errDetail) {
				w.updateURSMv2ProbeState(ctx, tenantID, j.credID, j.model, res.direct.ok, res.direct.latencyMs)
			}
			if w.invalidateCandidateCache != nil {
				w.invalidateCandidateCache(j.credID)
			}
			// hold ctx 过期只应终止"等待结果"，不应把收尾簿记腰斩成半态
			// （binding 已写而 audit 永缺）。bookCtx 与 hold 解耦，5s 自限。
			bookCtx, bookCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer bookCancel()
			if res.direct.ok {
				// CRITICAL: update state BEFORE probeGateway so the
				// routing layer sees the restored credential, not the
				// stale cooling state left by the original 5xx.
				// updateBindingAvailability's success branch clears
				// probe_revert_at, so this restore is FINAL — see the
				// 2026-10-13 note below for why it must stay that way.
				// 2026-11-07: evidence timestamp = direct completion (the
				// freshness guard must not clobber a newer blacklist).
				w.updateBindingAvailability(bookCtx, j.credID, j.model, true, "", 0, "", directDone, quotaVerdict{})
				w.updateCredentialHealth(bookCtx, j.credID)
				w.updateObservedState(bookCtx, j.credID, j.model, true, "", time.Now())
				// 2026-10-13: the 2026-08-24 smart-fallback tentative
				// restore (MarkTentativeRestore stamp here, 需求 6 bullet 6)
				// is deliberately NOT re-applied. Its contract needed a
				// "next confirming probe success" to clear the revert
				// deadline; the 2026-09-20 probe-volume park policy makes
				// that confirmation structurally unreachable — a probe
				// success parks node_probe_state for 30 days, every probe
				// scheduler skips parked rows, so probe_revert_at always
				// ran out and ProbeRollback reverted the binding ~15min
				// after every rescue. Each revert produced a fresh
				// no_candidates window whose ProbeSync re-stamped the
				// deadline: a self-sustaining flap loop (154 grok-4.6
				// 2026-10-13: binding flipped probe_revert_timeout at
				// 16:38:08, exactly stamp+15min from the 16:23:11 rescue).
				// A direct-round success is already the restore signal by
				// doctrine (the gateway round is diagnostic-only); real
				// regressions are caught by the request-failure ladder,
				// request_failure-triggered probes and the tick schedulers
				// — none of which depend on the revert deadline.
			} else {
				// 2026-09-17: gateway-side errors (decrypt/endpoint build) must
				// not touch the shared availability surfaces — same doctrine as
				// the tick path. updateBindingAvailability also refuses these
				// errCodes internally; this branch additionally protects the
				// observed-state surface.
				if isGatewaySideProbeError(res.direct.errCode) && !w.credentialSpecificDecryptFailure(res.direct.errDetail) {
					slog.Error("node_probe_worker: gateway-side direct probe error (sync) — not updating availability",
						"credential_id", j.credID,
						"model", j.model,
						"err_code", res.direct.errCode,
						"err_detail", res.direct.errDetail)
				} else {
					// Sync probes carry no ladder attempt context; attempt=1
					// keeps the generic 5-minute cooldown for a first 404 —
					// the tick/queue paths escalate to the model-not-served
					// horizon once their attempt counts confirm it.
					// ★ 2026-11-20（节点探测能力轮）：配额族是**凭据级**判决，
					//   冷却时长取配额 verdict 的 horizon（与探针自己的下一跳
					//   同源）⇒ 同步救援路径不再写「5 分钟」而探针 3 小时后
					//   才动的假账。★ 同步路径**不写凭据配额面**：它不改
					//   node_probe_state（没有连败上下文）⇒ 无法构成佐证。
					syncVerdict, syncIsQuota := probeQuotaVerdict(res.direct)
					w.updateBindingAvailability(bookCtx, j.credID, j.model, false, res.direct.errCode, 1, res.direct.errDetail, time.Time{}, syncVerdict)
					syncHorizon := 5 * time.Minute
					if syncIsQuota {
						syncHorizon = syncVerdict.horizon()
					}
					recoverAt := time.Now().Add(syncHorizon)
					w.updateObservedState(bookCtx, j.credID, j.model, false, res.direct.errCode, recoverAt)
				}
			}
			// 先投递 winner（契约=direct 轮）。gateway round 与 audit 是诊断
			// 簿记：各自要再打一次上游/DB，DB 抖动时同样可能秒级挂起，不应
			// 扣住已成功的恢复。投递后不得再改 res（channel 接收方并发拷贝），
			// gateway 结果走独立变量仅供 audit。
			results <- res
			var gwRound nodeProbeRoundResult
			if res.direct.ok {
				gwRound = w.probeGateway(bookCtx, j.credID, j.model)
			}
			if err := w.emitSyncAudit(bookCtx, j.credID, j.model, res.direct, gwRound, start, parentReqID); err != nil {
				slog.Warn("node_probe_worker: sync audit persist failed",
					"credential_id", j.credID,
					"raw_model", j.model,
					"trigger_kind", "sync_request",
					"parent_request_id", parentReqID,
					"error", err)
			}
		})
	}

	var (
		winnerMu     sync.Mutex
		winnerDirect nodeProbeRoundResult
		winnerGw     nodeProbeRoundResult
		winnerSet    bool
	)

	// 2026-07-27 concurrency fix: winnerSet / winnerDirect / winnerGw were
	// written under winnerMu but read unlocked (the `!winnerSet` fast-path
	// guards and the success log below). Harmless today — only this
	// goroutine writes them — but the mutex was dead weight and the
	// asymmetry invites a real race the moment a second writer appears.
	// Lock both sides consistently instead.
	winnerIsSet := func() bool {
		winnerMu.Lock()
		defer winnerMu.Unlock()
		return winnerSet
	}
	// takeWinner records the first recovered result. Returns nothing; the
	// double-check inside the lock keeps "first writer wins" semantics.
	takeWinner := func(direct, gw nodeProbeRoundResult) {
		winnerMu.Lock()
		if !winnerSet {
			winnerDirect = direct
			winnerGw = gw
			winnerSet = true
		}
		winnerMu.Unlock()
	}

	doneFresh := make(chan struct{})
	Go("node_probe.freshWait", func() {
		wg.Wait()
		close(doneFresh)
	})

drainLoop:
	for {
		select {
		case res := <-results:
			if !winnerIsSet() && probeRecovered(res.direct) {
				takeWinner(res.direct, res.gateway)
				// ★ 2026-12-21（URSM 对齐时延轮）：winner 到达即收工。results
				// 的发送在 URSM 写 + binding/observed 恢复之后，收到 winner 时
				// 路由面已经翻绿；gateway 诊断轮与 audit 由 fresh goroutine 用
				// WithoutCancel 的 bookCtx 自行收尾，不能再扣住调用方。修前这里
				// 继续 drain 直到 doneFresh（所有 fresh goroutine 含 gateway 轮
				// 结束）或 ctx 超时 ⇒ 211 实证直连 5.65s 成功仍等到 hold 上限
				// 10s 才返回（elapsed_ms=10000），端到端多付 4.35s。
				break drainLoop
			}
		case <-doneFresh:
			for {
				select {
				case res := <-results:
					if !winnerIsSet() && probeRecovered(res.direct) {
						takeWinner(res.direct, res.gateway)
					}
				default:
					break drainLoop
				}
			}
		case <-ctx.Done():
			break drainLoop
		}
	}

	// 2026-09-29 (R-vapeur2): ctx 过期与结果投递存在边界竞态 —— 实测投递可
	// 恰好落在 ctx.Done 之后几十毫秒（结果投递含 Redis 写，DB 抖动时被拖到
	// hold 边界）。退出前做一次非阻塞清扫，已到达的恢复不再丢弃。
sweep:
	for {
		select {
		case res := <-results:
			if !winnerIsSet() && probeRecovered(res.direct) {
				takeWinner(res.direct, res.gateway)
			}
		default:
			break sweep
		}
	}

	// Wait for reuse jobs (in-flight background probes OR fresh-job
	// goroutines from another ProbeSync caller) to finish, then re-check
	// availability so we can report recovery when cycle() / the other
	// caller wrote availability=true. Without this re-check the reuse
	// path always returned false even on a genuine recovery, producing
	// a spurious 503 for every dedup-reuse request.
	for i, j := range jobs {
		if !j.reuse {
			continue
		}
		if winnerIsSet() {
			// ★ 2026-12-21：已有 winner（fresh 直连成功，或前一个 reuse
			// waiter 观测到恢复）⇒ 不再等其他在途探测。未等的 waiter 通道
			// 仍由 finishProbe 关闭/清理，这里只立即归还它们的 gauge 名额。
			for _, rest := range jobs[i:] {
				if rest.reuse {
					nodeProbeSyncInflightWaiters.Dec()
				}
			}
			break
		}
		select {
		case <-j.waitCh:
			nodeProbeSyncInflightWaiters.Dec()
			// A background / sibling probe finished. Did it actually
			// mark this (cred,model) available? Re-check the cache.
			// IsAvailable does I/O — call it outside winnerMu.
			if !*j.observation && !winnerIsSet() && w.stateProvider != nil {
				if avail, _ := w.stateProvider.IsAvailable(ctx, j.credID, j.model); avail {
					// We don't have the probe round result here;
					// synthesize a minimal winner record so the
					// success-path log line still fires.
					takeWinner(nodeProbeRoundResult{
						ok:            true,
						providerID:    j.credID,
						outboundModel: j.model,
					}, nodeProbeRoundResult{ok: true})
				}
			}
		case <-ctx.Done():
			nodeProbeSyncInflightWaiters.Dec()
		}
	}

	// Read the winner fields once under the lock, then log from the locals.
	winnerMu.Lock()
	finalSet, finalDirect, finalGw := winnerSet, winnerDirect, winnerGw
	winnerMu.Unlock()

	if finalSet {
		nodeProbeSyncTotal.WithLabelValues("recovered").Inc()
		slog.Info("node_probe_worker: sync probe recovered",
			"credential_id", finalDirect.providerID,
			"outbound_model", finalDirect.outboundModel,
			"direct_status", finalDirect.httpStatus,
			"gateway_status", finalGw.httpStatus,
			"tenant_id", tenantID,
			"parent_request_id", parentReqID,
			"elapsed_ms", time.Since(start).Milliseconds(),
		)
		return true
	}
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			nodeProbeSyncTotal.WithLabelValues("client_cancel").Inc()
		} else {
			nodeProbeSyncTotal.WithLabelValues("timeout").Inc()
		}
	} else {
		nodeProbeSyncTotal.WithLabelValues("exhausted").Inc()
	}
	slog.Info("node_probe_worker: sync probe exhausted",
		"tenant_id", tenantID,
		"parent_request_id", parentReqID,
		"candidates", len(jobs),
		"elapsed_ms", time.Since(start).Milliseconds(),
	)
	return false
}

// probeRecovered reports whether the supplier can serve the credential/model
// pair again. The direct round is authoritative for routing recovery because
// it isolates supplier availability from gateway-side probe failures. The
// gateway round remains an audit signal and is still emitted to diagnostics.
func probeRecovered(direct nodeProbeRoundResult) bool {
	return direct.ok
}

func (w *NodeProbeWorker) markProbeObservation(credID int, model string) {
	w.markProbeObservationKey(fmt.Sprintf("%d|%s", credID, model))
}
func (w *NodeProbeWorker) markProbeObservationKey(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, busy := w.inFlight[key]; busy {
		if w.inFlightObservations == nil {
			w.inFlightObservations = make(map[string]bool)
		}
		w.inFlightObservations[key] = true
	}
}

// A conclusive round schedules next_retry_at after its attempt. An observation
// leaves that authority untouched and advances only last_attempt_at, so pace
// that shape here without borrowing route-visible cooldown or lease fields.
func nodeProbeObservationCadenceSQL(alias string) string {
	return "(" + alias + ".last_attempt_at IS NULL OR " + alias + ".last_attempt_at <= " + alias + ".next_retry_at OR " + alias + ".last_attempt_at <= now() - interval '5 minutes')"
}

const nodeProbeObservationSQL = `UPDATE node_probe_state SET
	last_attempt_at = now()
	WHERE credential_id = $1 AND raw_model_name = $2`

func (w *NodeProbeWorker) recordProbeObservation(ctx context.Context, credID int, model string, releaseOwnedLease bool) error {
	if w.db == nil {
		return nil
	}
	sql := nodeProbeObservationSQL
	if releaseOwnedLease {
		// Only runOne owns a pickDueAtomically lease. Queue and synchronous
		// probes must not clear a different legacy worker's lease.
		sql = strings.Replace(sql, "last_attempt_at = now()", "last_attempt_at = now(), in_flight_until = NULL", 1)
	}
	if _, err := w.db.Exec(ctx, sql, credID, model); err != nil {
		return fmt.Errorf("record inconclusive probe observation: %w", err)
	}
	return nil
}

// credSemaphore returns the per-credential ProbeSync slot channel
// (Wave 3 B2③). Safe for concurrent use; entries are created on first use
// and never evicted (bounded by the credential count).
func (w *NodeProbeWorker) credSemaphore(credID int) chan struct{} {
	if v, ok := w.credSyncSem.Load(credID); ok {
		return v.(chan struct{})
	}
	v, _ := w.credSyncSem.LoadOrStore(credID, make(chan struct{}, nodeProbePerCredSyncConcurrency))
	return v.(chan struct{})
}

// nodeProbeConfirmSlotWait bounds how long ProbeConfirm waits for a
// per-credential direct-probe slot before each ping.
const nodeProbeConfirmSlotWait = 1500 * time.Millisecond

// acquireCredSlotForConfirm takes the shared per-credential ≤2 direct-probe
// gate with a bounded wait. R57 §三.2：ProbeConfirm 原先绕过 per-cred ≤2 闸
// （同凭据 N 模型同时确认 → 2N 并发直连），现在每次 ping 前有界等闸；闸的
// 睡眠窗口（首 ping 延迟/ping 间隔）不占槽。等待超时属容量饥饿而非节点状
// 态证据 → fail-open（false = 未确认损坏，不降级），与「确认才降级」教义
// 一致；ctx 取消仍按既有教义 fail-closed。返回释放函数与是否获得闸。
func (w *NodeProbeWorker) acquireCredSlotForConfirm(ctx context.Context, credID int) (func(), bool) {
	credSem := w.credSemaphore(credID)
	select {
	case credSem <- struct{}{}:
		return func() { <-credSem }, true
	case <-time.After(nodeProbeConfirmSlotWait):
		nodeProbeConfirmSlotStarved.Inc()
		return nil, false
	case <-ctx.Done():
		return nil, false
	}
}

// ProbeConfirm is the Wave 3 B2② flash-blip double confirmation. After a
// request-path error that would degrade the node, the caller defers the
// degrade and asks ProbeConfirm for the verdict: two lightweight direct
// pings run inside the design window (first after 2s, second after another
// 2s, whole confirm bounded by nodeProbeConfirmBudget). The node counts as
// confirmed broken — and the caller applies the deferred degrade — only when
// BOTH pings fail; any success means the error was a transient blip and the
// node keeps its healthy state.
//
// The pings go through probeDirect only: no state writes, no circuit
// recording, no node_probe_state mutation — the confirm must not stack
// breaker or probe-backoff effects on top of the request failure it
// verifies ("只影响状态写入不叠加熔断"). R57 §三.2：每次 ping 受共享的
// per-credential ≤2 直连闸约束（与 ProbeSync 同一 credSemaphore），等待
// 窗口不占槽。
//
// A nil worker or a cancelled context fails CLOSED (returns true) so a
// dead node cannot be kept routable by an unverifiable confirm.
func (w *NodeProbeWorker) ProbeConfirm(ctx context.Context, credID int, model string) bool {
	if w == nil {
		return true
	}
	cctx, cancel := context.WithTimeout(ctx, nodeProbeConfirmBudget)
	defer cancel()
	round := w.probeConfirmRound
	if round == nil {
		round = w.probeDirect
	}
	time.Sleep(nodeProbeConfirmFirstPingDelay)
	release, ok := w.acquireCredSlotForConfirm(cctx, credID)
	if !ok {
		if cctx.Err() == nil {
			// 容量饥饿（非 ctx 取消）：无法验证 ≠ 已确认损坏 → fail-open。
			slog.Warn("node_probe_worker: confirm ping skipped on per-cred slot starvation (fail-open)",
				"credential_id", credID, "model", model)
			return false
		}
		return true
	}
	// R59 audit (S5-F3): release was inlined after round() — a round panic
	// leaked the slot and the per-cred capacity permanently dropped to ≤1.
	// defer makes the release panic-safe.
	first := func() (r nodeProbeRoundResult) {
		defer release()
		return round(cctx, credID, model)
	}()
	if first.ok || first.observationOnly {
		return false
	}
	select {
	case <-cctx.Done():
		return true
	case <-time.After(nodeProbeConfirmPingGap):
	}
	release2, ok := w.acquireCredSlotForConfirm(cctx, credID)
	if !ok {
		if cctx.Err() == nil {
			slog.Warn("node_probe_worker: confirm second ping skipped on per-cred slot starvation (fail-open)",
				"credential_id", credID, "model", model)
			return false
		}
		return true
	}
	second := func() (r nodeProbeRoundResult) {
		defer release2()
		return round(cctx, credID, model)
	}()
	return !second.ok && !second.observationOnly
}

// emitSyncAudit writes a node_probe_runs row for a sync_request probe
// without touching node_probe_state. The columns mirror runOne() so
// downstream dashboards can filter by trigger_kind="sync_request".
func (w *NodeProbeWorker) emitSyncAudit(
	ctx context.Context,
	credID int,
	model string,
	direct nodeProbeRoundResult,
	gw nodeProbeRoundResult,
	startedAt time.Time,
	parentReqID string,
) error {
	auditDB := w.auditDB
	if auditDB == nil {
		auditDB = w.db
	}
	if auditDB == nil {
		return nil
	}
	now := time.Now()
	durationMs := int(now.Sub(startedAt).Milliseconds())
	// 2026-09-10: keep node_probe_runs.success semantics consistent with
	// runOne and probeRecovered — direct-round health. The gateway round
	// stays visible through the gateway_* columns.
	success := direct.ok
	cleaned := make(map[string]string, len(direct.requestHeaders))
	for k, v := range direct.requestHeaders {
		switch k {
		case "Authorization", "X-Api-Key", "x-api-key":
			continue
		}
		cleaned[k] = v
	}
	requestHeadersJSON := probeHeadersJSON(cleaned)

	// The audit row is the evidence of a completed round. It must survive a
	// caller that already gave up its budget — or cancelled outright — or the
	// round is lost exactly when the evidence matters. The insert therefore
	// gets its own budget instead of inheriting the caller's.
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), probePersistenceBudgetTimeout)
	defer cancel()

	_, err := auditDB.Exec(auditCtx, `
		INSERT INTO node_probe_runs (
			credential_id, raw_model_name, trigger_kind, attempt, next_retry_seconds,
			direct_ok, direct_http_status, direct_err_code, direct_latency_ms, direct_err_detail,
			gateway_ok, gateway_http_status, gateway_err_code, gateway_latency_ms, gateway_err_detail,
			success, started_at, completed_at, duration_ms,
			api_model, outbound_model, provider_id,
			request_url, request_headers, request_body, response_body,
			timeout_at_ms, via_proxy,
			trigger_request_id
		) VALUES (
			$1, $2, 'sync_request', 1, 0,
			$3, $4, $5, $6, $7,
			$8, $9, $10, $11, $12,
			$13, $14, $15, $16,
			$17, $18, $19,
			$20, $21::text::jsonb, $22, $23,
			$24, $25,
			$26
		)
	`,
		credID, model,
		direct.ok, direct.httpStatus, direct.errCode, direct.latencyMs, direct.errDetail,
		gw.ok, gw.httpStatus, gw.errCode, gw.latencyMs, gw.errDetail,
		success, startedAt, now, durationMs,
		model, direct.outboundModel, direct.providerID,
		direct.requestURL, requestHeadersJSON, direct.requestBody, direct.responseBody,
		direct.latencyMs, direct.viaProxy,
		parentReqID,
	)
	if err != nil {
		auditPersistFailedTotal.WithLabelValues("sync_request").Inc()
		return fmt.Errorf("insert node_probe_runs sync audit: %w", err)
	}
	return nil
}

func (w *NodeProbeWorker) drainDue(ctx context.Context) {
	// Instance-level decrypt circuit (2026-09-17): when this instance cannot
	// decrypt credential secrets there is no point picking work — every direct
	// round would fail endpoint_build and (before the shared-state guard) pollute
	// the shared availability tables. Paused here; the circuit half-opens after
	// decryptTripCooldown so a working key recovers automatically.
	if w.decryptCircuitTripped() {
		return
	}
	for i := 0; i < nodeProbeBatchSize; i++ {
		if !w.cycle(ctx) {
			return
		}
	}
}

// legacyPickerCredentialRateOK 判断该凭据在最近窗口内是否还有探针配额。
//
// ★ 2026-12-21（L451 轮 · 探针自我放大根修）：**legacy picker 的凭据级速率闸** ★
//
//	★ 缺陷形状：★ legacy picker（drainDue → cycle → pickDueAtomically）与
//	  队列路径是**两条并行的取件面**，但**两条闸**（L445 的 SQL 侧闸在
//	  pumpDueStatesSQL、L448 的提交点闸在 submitViaQueueSource）**都长在队列
//	  路径上** ⇒ ★ legacy picker **完全不受凭据级速率闸约束**
//	  ⇒ 上游限额（按 API key 计，覆盖它名下所有模型）对它**无效**。
//	★ 211 生产实测（2026-12-21 11:0x–11:4x CST，只读核对）：
//	  · 凭据 99023：node_probe_state 1256 行、其中 651 行已到期；
//	    10 分钟内被探 **299 轮**（闸值 20 轮/5min ⇒ 超约 7.4 倍），
//	    逐分钟 8~67 轮；
//	  · ★ 而同窗口业务侧对该凭据的真实请求是 **0**（request_logs 120 行里
//	    credential_id=99023 的 0 行）⇒ 探针自己是唯一的流量源。
//
//	★ 为什么本函数读的是**执行面**（node_probe_runs）而不是排期面：
//	  排期面只记「排过」，记不住「真发过几轮」⇒ 用排期面会把「排了但没发」
//	  也算进去 ⇒ 闸会误判（与 L445 轮同一条纪律）。
//	★ 为什么读不到时**放行**（fail-open）：度量失败不该阻塞恢复
//	  （与 L445 轮 SQL 侧闸、credential_recovery 的闸同一口径）。
//
//	★ 注意：本函数与提交点闸（bg/probe_credential_rate.go）**读的不是同一个面**
//	  —— 提交点闸读**进程内滑动窗口**（同一轮内也咬合），本函数读 **DB 执行面**
//	  （跨实例也成立）⇒ ★ 两者互补：进程内窗口管「单轮内」，DB 计数管「跨实例」。
func (w *NodeProbeWorker) legacyPickerCredentialRateOK(ctx context.Context, credID int) bool {
	if w == nil {
		return true
	}
	query := w.scheduleQuery()
	if query == nil {
		return true
	}
	var used int
	rows, err := query.Query(ctx, legacyPickerCredentialRateSQL, credID,
		int(nodeProbeCredentialRateWindow.Seconds()))
	if err != nil {
		slog.Warn("node_probe_worker: legacy picker rate gate read failed, allowing probe",
			"credential_id", credID, "error", err)
		return true
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&used); err != nil {
			slog.Warn("node_probe_worker: legacy picker rate gate scan failed, allowing probe",
				"credential_id", credID, "error", err)
			return true
		}
	} else {
		// ★ 一行都没有 ⇒ 读不到 ⇒ 放行 ★
		return true
	}
	if err := rows.Err(); err != nil {
		slog.Warn("node_probe_worker: legacy picker rate gate iterate failed, allowing probe",
			"credential_id", credID, "error", err)
		return true
	}
	return used < nodeProbeCredentialRateCap
}

// executionRateQuery returns the Query surface for the **execution-side**
// credential-level rate gate (2026-12-21, L455 round).
//
// ★ Production leaves stateQueryDB nil and routes through db; tests inject a
//
//	mock so the gate's counting semantics can be exercised without a PG
//	container.
//
// ★ Same shape as scheduleQuery on purpose: the two gates read the same
//
//	shared occupancy surface, so they should also share the same seam.
func (w *NodeProbeWorker) executionRateQuery() nodeProbeQueryDB {
	if w == nil {
		return nil
	}
	if w.stateQueryDB != nil {
		return w.stateQueryDB
	}
	if w.db == nil {
		return nil
	}
	return w.db
}

// scheduleQuery returns the Query surface for the credential-level rate gate.
// Production leaves stateQueryDB nil and routes through db; tests inject a
// mock so the gate's counting semantics can be exercised without a PG container.
func (w *NodeProbeWorker) scheduleQuery() nodeProbeQueryDB {
	if w == nil {
		return nil
	}
	if w.stateQueryDB != nil {
		return w.stateQueryDB
	}
	if w.db == nil {
		return nil
	}
	return w.db
}

// legacyPickerCredentialRateSQL 返回某凭据在最近窗口内已发过的探针轮数。
//
// ★ 读**执行面**（node_probe_runs：真发过几轮），不是排期面（node_probe_state：
//
//	只记「排过」）★ —— 与 L445 轮的 SQL 侧闸同一纪律。
//
// ★ 并上「已入队未执行」的量（credential_probe_queue 的 ready/running 行）：
//
//	「已发 ＋ 已排」才是真实占用 ⇒ 窗口内总占用 ≤ 闸值 ⇒ 真硬上限。
const legacyPickerCredentialRateSQL = `
	SELECT
	    (SELECT COUNT(*) FROM node_probe_runs
	     WHERE credential_id = $1
	       AND started_at > now() - make_interval(secs => $2))
	  + (SELECT COUNT(*) FROM credential_probe_queue
	     WHERE credential_id = $1
	       AND status IN ('ready', 'running')
	       AND expires_at > now())`

// worker is in a low-traffic hot path and we want predictable DB pressure.
//
// Cross-instance isolation: pickDueAtomically issues a single
// SELECT ... FOR UPDATE SKIP LOCKED + UPDATE in_flight_until inside
// a transaction, so two gateway instances cannot both pick the same
// (cred, model) row at the same instant.  Combined with the in-memory
// dedup map this guarantees "one in-flight probe per (cred, model)
// globally".
func (w *NodeProbeWorker) cycle(ctx context.Context) bool {
	credID, model, ok, err := w.pickDueAtomically(ctx)
	if err != nil {
		slog.Warn("node_probe_worker: pick due failed", "error", err)
		return false
	}
	if !ok {
		return false
	}
	key := fmt.Sprintf("%d|%s", credID, model)
	w.mu.Lock()
	if _, busy := w.inFlight[key]; busy {
		w.mu.Unlock()
		return false
	}
	w.inFlight[key] = struct{}{}
	trigger := w.triggers[key]
	delete(w.triggers, key)
	w.mu.Unlock()

	// Release the slot and wake any ProbeSync callers that were waiting
	// on this in-flight background probe to complete (dedup reuse).
	// finishProbe releases inFlight BEFORE notifying, so a woken caller
	// that immediately retries finds the slot free (fresh path) instead
	// of re-registering a waiter whose channel could never be closed.
	// runOne's state-manager cache writes are visible to a waiter's
	// subsequent re-PlanCandidates because runOne completes before this
	// deferred call runs.
	defer w.finishProbe(key)

	// ★ 2026-12-21（L451 轮 · 探针自我放大根修）：**凭据级速率闸（legacy picker 面）** ★
	//
	//	★ 为什么这里必须再有一道闸（明明队列路径已有两道）：★
	//	  legacy picker 与队列路径是**两条并行的取件面** ⇒ ★ 队列侧的两道闸
	//	  （L445 的 SQL 侧闸在 pumpDueStatesSQL、L448 的提交点闸在
	//	  submitViaQueueSource）**都长在队列路径上** ⇒ ★ 管不到本路径。
	//	  ⇒ ★ 一旦某次部署/配置让本路径被走到（authoritative 模式漏装队列
	//	  就是这个形态，L451 轮已在 cmd/gateway/main.go 修掉），
	//	  ★ 凭据级速率闸就**形同虚设** ⇒ 本闸是**兼底**。
	//	★ 闸的判据读**执行面**（node_probe_runs）+「已入队未执行」的量
	//	  ⇒ 窗口内总占用 ≤ 闸值（20 轮/5min）⇒ 真硬上限。
	//	★ 读不到时**放行**（fail-open）⇒ 度量失败不阻塞恢复。
	if !w.legacyPickerCredentialRateOK(ctx, credID) {
		nodeProbeCredentialRateGateTotal.WithLabelValues("legacy_picker", "credential_rate_cap").Inc()
		slog.Info("node_probe_worker: legacy picker credential-level rate gate deferred probe",
			"credential_id", credID, "model", model,
			"cap", nodeProbeCredentialRateCap,
			"window", int(nodeProbeCredentialRateWindow.Seconds()))
		// ★ 排期面延后一个窗口 ★：该对仍留在库里、下个窗口自然到期；
		//   不推它的话 picker 会在同一批行上空转（队头阻塞饿死其它凭据的探针）。
		w.deferCredentialRateGatedRow(ctx, credID, model)
		return false
	}

	// ★ 2026-12-21（L451 轮）：**trigger_kind 归因订正** ★
	//
	//	★ 缺陷形状：★ 本路径是**排期复检**（到期的 node_probe_state 行），
	//	  不是业务失败触发 ⇒ ★ 审计行应记 `periodic`（与队列路径的泵同一口径）
	//	  ⇒ ★ 但此前传的是**空串** ⇒ runOne 内默认成 `request_failure`
	//	  ⇒ ★ 看板/审计上「业务失败触发的探针」这一栏里**混着纯排期扫出来的探针**
	//	  ⇒ ★ 归因失真 ⇒ ★ 也让「request_failure 不挡（它是业务信号）」这条
	//	  豁免看起来像是被绕过（其实绕开的是**更底层**的一条面）。
	//	★ 为什么记 periodic 而不是新增枚举：node_probe_runs 的 trigger_kind
	//	  CHECK 约束（迁移 536）不允许新增值，而 periodic 已在枚举内
	//	  ⇒ 复用它零迁移、零审计断档。
	if err := w.runOne(ctx, credID, model, "periodic", trigger); err != nil {
		slog.Warn("node_probe_worker: runOne failed",
			"credential_id", credID, "model", model, "error", err)
	}

	return true
}

// pickDueAtomically selects the next-due (cred, model) row and marks
// it in-flight in a single transaction so concurrent gateway instances
// cannot pick the same row.  Uses SELECT ... FOR UPDATE SKIP LOCKED:
//
//	BEGIN;
//	  SELECT credential_id, raw_model_name
//	    FROM node_probe_state
//	   WHERE paused = FALSE AND next_retry_at <= now()
//	   ORDER BY next_retry_at ASC
//	   LIMIT 1
//	   FOR UPDATE SKIP LOCKED;
//	  UPDATE node_probe_state SET in_flight_until = now() + $1 WHERE ...;
//	COMMIT;
//
// Returns (credID, model, true, nil) on success, (0, "", false, nil)
// when nothing is due.
//
// 2026-07-16: in_flight_until is a post-pick lease, not a submit-time delay.
// Submit leaves it NULL, so filtering it here prevents cross-instance duplicate
// probes without delaying a newly submitted row.
//
// 2026-08-11: the previous 24h activity filter (last_attempt_at/updated_at >=
// now()-24h) silently dropped any node whose probe row had been idle for more
// than a day, so a credential that failed, cooled, then was forgotten would
// never be picked again — recovery depended entirely on the 60s
// credential_recovery tick re-submitting it. Widened to 7 days so a due
// (next_retry_at <= now()) row is always eligible; the bound remains only to
// keep centuries-old orphan rows out of the worker.
//
// 2026-09-08 self-check audit: the scan now applies the same
// automaticProbeEligibilityExistsSQL gate as pumpDueStatesSQL / ProbeQueue
// enqueue. The legacy tick path (LLM_GATEWAY_PROBE_QUEUE_ENABLED=false
// kill-switch) previously probed manually-disabled / retired credentials
// forever — spending probe calls against a credential the operator retired
// and letting the failure path flip its cmb state. Gating here (evaluated
// before ORDER BY/LIMIT) also keeps ineligible rows from consuming the
// pick; they re-enter automatically when the credential is re-enabled.
func (w *NodeProbeWorker) pickDueAtomically(ctx context.Context) (int, string, bool, error) {
	tx, err := w.db.Begin(ctx)
	if err != nil {
		return 0, "", false, err
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck

	var credID int
	var model string
	err = tx.QueryRow(ctx, `
			SELECT credential_id, raw_model_name
			FROM node_probe_state
			WHERE paused = FALSE
			  AND next_retry_at <= now()
			  AND `+nodeProbeObservationCadenceSQL("node_probe_state")+`
			  AND (in_flight_until IS NULL OR in_flight_until <= now())
			  AND (last_direct_ok IS DISTINCT FROM TRUE
			       OR last_gateway_ok IS DISTINCT FROM TRUE)
			  AND (last_attempt_at >= now() - interval '7 days'
			       OR updated_at >= now() - interval '7 days')
			  AND `+automaticProbeEligibilityExistsSQL("node_probe_state.credential_id")+`
		ORDER BY next_retry_at ASC
		LIMIT 1
		FOR UPDATE SKIP LOCKED
	`).Scan(&credID, &model)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return 0, "", false, nil
		}
		return 0, "", false, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE node_probe_state
		   SET in_flight_until = now() + $1::interval
		 WHERE credential_id = $2 AND raw_model_name = $3
	`, fmt.Sprintf("%d seconds", int(nodeProbeInFlightWindow.Seconds())), credID, model); err != nil {
		return 0, "", false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, "", false, err
	}
	return credID, model, true, nil
}

// clampAuditAttempt constrains the attempt number written to node_probe_runs
// to the table's CHECK domain (node_probe_runs_attempt_check: 1..7).
//
// R12 P2 (2026-09-11): since the 2026-07-15 P0 fix removed the pause at
// nodeProbeMaxAttempts, the legacy runOne path keeps incrementing
// node_probe_state.consecutive_failures past 7, and attempt = cf+1 grows
// unbounded — every probe of a long-failing (cred, model) pair then died on
// the audit INSERT with SQLSTATE 23514, losing the audit row after the probe
// had already run. The audit ladder only has 7 rounds, so clamp the audit
// metadata; the true failure count stays authoritative in node_probe_state.
// The unified-queue path clamps task.Attempt to [1, max_attempts] already,
// so this is a no-op there.
func clampAuditAttempt(a int) int {
	if a < 1 {
		return 1
	}
	if a > nodeProbeMaxAttempts {
		return nodeProbeMaxAttempts
	}
	return a
}

// runOne executes the two-round probe and updates the state row +
// audit log accordingly.  triggerKind is recorded on node_probe_runs;
// "" defaults to "request_failure".
func (w *NodeProbeWorker) runOne(ctx context.Context, credID int, model, triggerKind string, trigger nodeProbeTrigger) error {
	if triggerKind == "" {
		triggerKind = "request_failure"
	}
	startedAt := time.Now()

	state, err := w.loadState(ctx, credID, model)
	if err != nil {
		return fmt.Errorf("load state: %w", err)
	}
	attempt := state.ConsecutiveFailures + 1
	// 2026-07-15 P0 fix: previously the worker paused the row forever
	// after nodeProbeMaxAttempts (5) consecutive failures, with no
	// way to unpause except a manual UPDATE. That meant a cred that
	// genuinely recovered (e.g. upstream transient) stayed hidden
	// from the router for hours/days, contributing to the
	// `no_candidates` cascade seen on 2026-07-15 14:00~15:35. We now
	// let the chained backoff in the else branch below stretch the
	// retry interval indefinitely (1h, 4h, 12h, 24h) so the worker
	// naturally throttles itself without permanently abandoning the
	// pair. Submit() below unpauses + resets failure count on any
	// fresh real failure, so the next user-visible 503 will restart
	// the cycle.
	if attempt > nodeProbeMaxAttempts {
		slog.Info("node_probe_worker: attempt cap reached, applying long backoff without pausing",
			"credential_id", credID, "model", model,
			"consecutive_failures", state.ConsecutiveFailures,
			"max_attempts", nodeProbeMaxAttempts)
	}

	// 2026-08-11: mirror the "probe now running" transition. This fires
	// after pickDueAtomically leased the row (the lease is what makes the
	// probe exclusive across instances), so subscribers see pending→in-flight.
	w.publishProbeEvent(credID, model, "in-flight", "node_probe", triggerKind, attempt)

	// Round 1: direct upstream
	direct := w.probeDirect(ctx, credID, model)
	// 2026-11-07: direct-round completion is the success evidence timestamp
	// for the write-through freshness guard (newer blacklists must survive).
	directDone := time.Now()
	if direct.observationOnly {
		w.markProbeObservation(credID, model)
		if err := w.recordProbeObservation(ctx, credID, model, true); err != nil {
			return err
		}
		w.emitProbe(ctx, credID, direct.providerID, model, direct.outboundModel, "direct", attempt, trigger, direct)
		now := time.Now()
		return w.insertNodeProbeRun(ctx, credID, model, triggerKind, attempt, 0, direct, nodeProbeRoundResult{}, false, startedAt, now, int(now.Sub(startedAt).Milliseconds()))
	}
	// CRITICAL: update state BEFORE probeGateway so the routing layer
	// sees the restored credential, not the stale cooling state from
	// the original 5xx or transient failure.
	if direct.ok {
		w.updateBindingAvailability(ctx, credID, model, true, "", 0, "", directDone, quotaVerdict{})
		w.updateCredentialHealth(ctx, credID)
		w.updateObservedState(ctx, credID, model, true, "", time.Now())
		if w.recordCircuitSuccess != nil {
			// model 是绑定级模型名（mo.raw_model_name），与请求路径准入所用的
			// offer 身份一致 ⇒ 关闭的正是准入所查的那把 breaker。
			w.recordCircuitSuccess(direct.providerID, credID, model)
		}
	}
	// 2026-07-24 P0 fix: if direct probe returned endpoint_build with
	// "no rows in result set", it means the (cred, model) pair has no
	// row in credential_model_bindings — this is a configuration
	// problem (a node_probe_state row was created for a model that
	// the credential does not actually serve), NOT an upstream health
	// problem. Counting it as a failure and applying backoff only
	// pollutes the worker with rows that can never succeed and starve
	// the worker from probing other (cred, model) pairs that actually
	// matter. We:
	//   1. write a single audit row to node_probe_runs (for forensics)
	//   2. drop the node_probe_state row (worker stops re-picking it)
	//   3. log a one-shot warning so the operator sees the misconfig
	// Returns success=true so the calling cycle() loop does not retry.
	if isMissingBindingErr(direct) {
		slog.Warn("node_probe_worker: dropping probe for (cred, model) with no credential_model_bindings row",
			"credential_id", credID, "model", model,
			"reason", "endpoint_build + no rows in result set",
			"hint", "check provider_models.raw_model_name ↔ credential_model_bindings.raw_model_name join")
		w.emitProbe(ctx, credID, 0, model, model, "direct", attempt, trigger, direct)
		if _, err := w.db.Exec(ctx, `
			DELETE FROM node_probe_state
			 WHERE credential_id = $1 AND raw_model_name = $2
		`, credID, model); err != nil {
			slog.Warn("node_probe_worker: failed to drop orphan state row",
				"credential_id", credID, "model", model, "error", err)
		}
		// R12 audit closure (2026-09-11): the branch comment promises one
		// node_probe_runs forensic row, but the code never wrote it — the
		// unified ProbeService.Run missing-binding branch does (direct passed
		// for both rounds, success=false, nextSec=0), so dashboards lost the
		// signal on legacy-path drops. Mirror it. The DELETE above already
		// stopped the re-pick churn, so a failed audit write must not undo
		// the cleanup — surface it like the normal legacy path instead.
		now := time.Now()
		if err := w.insertNodeProbeRun(ctx, credID, model, triggerKind, attempt, 0,
			direct, direct, false, startedAt, now, int(now.Sub(startedAt).Milliseconds())); err != nil {
			auditPersistFailedTotal.WithLabelValues(triggerKind).Inc()
			slog.Error("node_probe: node_probe_runs audit insert failed (missing-binding drop)",
				"credential_id", credID, "model", model, "trigger_kind", triggerKind, "error", err)
			return fmt.Errorf("audit insert: %w", err)
		}
		return nil
	}
	// Round 2: gateway — now sees the restored state from the direct round
	//
	// ★ 2026-11-26（gpt-image 探针风暴轮）：直连轮已给出「与 (凭据, 模型, 上游)
	// 绑定」的失败判决时（鉴权/配额/协议族），这一轮可证明是冗余的 —— 钉住同一
	// 把 key、同一个模型、同一个上游，只会把同一个拒绝原样再要一次；而判决只看
	// 直连轮（success := direct.ok）。判据与理由见 probeGatewayRoundRedundant
	// （与统一队列路径共用同一道门，不是两份抄本）。
	//
	// ★ 2026-11-26 第三处修正：还有第二种**可证明冗余** —— 该 (凭据, 模型) 对
	// 此刻在路由层已不可路由时，钉住的网关轮必然 0 候选、永远触达不到上游，
	// 只会多写一条必然失败的业务形态请求记录（211 实测：凭据 99023 的
	// credential_recovery 复检每小时产一条 no_candidate）。判据见
	// probe_gateway_routability.go（问路由层自己的资格视图，判据单源）。
	//
	// ⇒ 直连轮成功时**不**问视图：网关轮此刻的职责是确认路由层看见了已恢复
	// 的状态，而视图可能还停留在上一轮的失败态，问它会误杀这一职责。
	//
	// ★ 2026-11-26 第36轮（第四处修正）：第三种**可证明冗余** —— 路由层对这个
	// **模型**整体就没有候选时（plan_count=0），钉住哪一把凭据都一样是 503
	// no_candidate。判据见 probe_gateway_plan.go（问路由层**自己的**候选解析器）。
	routable := true
	planEmpty := false
	if !direct.ok {
		routable = w.gatewayRoundRoutable(ctx, credID, model)
		// 这条路径的网关轮用 DB 权威模态造 body（见 probeGateway）⇒ 模态参数
		// 必须与它一致，否则「零候选」的结论不成立。
		// ★ 2026-12-21（半开兜底遗留闭合轮）：只在决策会消费 planEmpty 时才查
		// （redundant / !routable 先短路；见 gatewayPlanLookupNeeded）。
		if gatewayPlanLookupNeeded(direct, routable) {
			planEmpty = w.gatewayPlanEmpty(ctx, model, w.probeModalityFor(ctx, credID, model))
		}
	}
	runGateway, skipReason := probeGatewayRoundDecision(direct, routable, planEmpty)
	var gw nodeProbeRoundResult
	if runGateway {
		gw = w.probeGateway(ctx, credID, model)
	} else {
		gw = nodeProbeRoundResult{
			errCode:   skipReason,
			errDetail: probeGatewayRoundSkipDetail(skipReason),
			rootCause: direct.rootCause,
		}
	}

	// 2026-09-10 hzx-2/minimax-prod-v2 incident: the failure ladder and
	// success bookkeeping must reflect the DIRECT round only. The gateway
	// round is a composite E2E request routed through this gateway by model
	// name, so its failure is not always attributable to the probed node:
	// cred 42 (hzx-2) MiniMax-M2.7-highspeed 2026-09-10 12:56–13:01 recorded
	// direct 200 ×5 against the node's own decrypted key while every gateway
	// round returned upstream 401 invalid_key — the healthy node laddered to
	// consecutive_failures=5 within minutes of a manual force-enable and
	// showed as degraded. Same doctrine as probeRecovered (direct-only) and
	// the 2026-08-18 URSM direct-only fix below. The gateway anomaly stays
	// observable: gateway_* columns in node_probe_runs plus last_gateway_ok /
	// last_err_code / last_err_detail now carry the actual gateway outcome in
	// the success branch instead of hardcoded TRUE/NULL.
	success := direct.ok
	// 2026-08-18: URSM availability reflects the direct (upstream) round only.
	// The gateway round is itself routed through the URSM v2 filter; when the
	// node key is missing/expired the round 503s circularly and writing that
	// composite result back as available=0 turned a transient key expiry into
	// a persistent "confirmed unavailable" lockout (glm-5.2 outage on 154).
	// The composite still drives the backoff ladder and audit below.
	// R42 (2026-09-18 audit): the URSM v2 node key lives in Redis shared
	// cluster-wide; writing a failure there for a gateway-side error (this
	// instance's config, not the pair's health) locks the node out of routing
	// on every well-configured instance — the R39 P1-1 poisoning channel via
	// a second surface. Success always writes (it is the recovery signal);
	// failures follow the same predicate as the binding guards, R40
	// credential-specific decrypt exemption included.
	if direct.ok || w.ursmFailureWritable(direct.errCode, direct.errDetail) {
		w.updateURSMv2ProbeState(ctx, trigger.tenantID, credID, model, direct.ok, direct.latencyMs)
	}
	w.emitProbe(ctx, credID, direct.providerID, model, direct.outboundModel, "direct", attempt, trigger, direct)
	w.emitProbe(ctx, credID, direct.providerID, model, direct.outboundModel, "gateway", attempt, trigger, gw)
	if !direct.ok {
		if isGatewaySideProbeError(direct.errCode) && !w.credentialSpecificDecryptFailure(direct.errDetail) {
			// 2026-09-17: gateway-side error (endpoint/request build, decrypt).
			// updateBindingAvailability refuses the shared-state write by itself,
			// and the observed-state surface (updateObservedState below plus the
			// URSM v2 write above — shared Redis) stays untouched via the same
			// predicate — the pair is not unhealthy, this instance is
			// misconfigured.
			// R40 豁免：decrypt 形且熔断未跳闸 = 单凭据密文损坏（跟随凭据）：
			// 走 else 分支真实写绑定/观测面；失败 ladder 仍按 gateway-side
			// 冻结 consecutive_failures（固定 15m backoff，见下方 mirror
			// CASE WHEN）——否则该凭据在绑定面永无不可用信号、只剩真实流量
			// breaker 兜底（R39 §三#3）。
			slog.Error("node_probe_worker: gateway-side direct probe error — not updating availability",
				"credential_id", credID,
				"model", model,
				"err_code", direct.errCode,
				"err_detail", direct.errDetail)
		} else {
			// ★ 2026-11-20（节点探测能力轮）：同一轮失败里**两个面**都要落账。
			//   ① 绑定面（原有）：cmb.available=FALSE + unavailable_reason。
			//   ② 凭据面（新增）：配额族裁决必须**凭据级**落账，否则凭据面仍然
			//      显示 ready/ok（=「节点正常」）而模型不可路由 ⇒ 状态不匹配
			//      （211 实测：apiclaude 凭据 56 对 claude-sonnet-5-5 回
			//      403 INSUFFICIENT_BALANCE，业务面判 quota_permanent 并停用
			//      凭据，探针面却只拉黑绑定 ⇒ 凭据看着正常、模型访问不了）。
			//   ③ 冷却时长必须与**探针自己的下一跳**同源（quotaVerdict.horizon），
			//      否则绑定面写着「5 分钟后复检」而探针行 3 小时后才动 ⇒
			//      复检扫描被探针时钟挡住 ⇒ 实际恢复延迟数小时（更新延迟）。
			verdict, isQuota := probeQuotaVerdict(direct)
			w.updateBindingAvailability(ctx, credID, model, false, direct.errCode, attempt, direct.errDetail, time.Time{}, verdict)
			_, horizon := unavailableBindingHorizonForKind(direct.errCode, verdict, attempt)
			recoverAt := time.Now().Add(horizon)
			w.updateObservedState(ctx, credID, model, false, direct.errCode, recoverAt)
			// ★ 两次连续配额族失败才给凭据定罪（探针是合成流量，单次 403 不足以
			//   摘掉整个凭据的所有模型）。
			if isQuota && attempt >= 2 {
				w.updateCredentialQuotaSurface(ctx, credID, verdict.kind, direct.errDetail)
			}
			// ★ 2026-11-20 L1 收口：鉴权族也写凭据面（availability_state='auth_failed' +
			//   15 分钟恢复窗口），同样要求两次连续失败。
			kind := probeOutcomeKind(direct)
			if isAuthProbeKind(kind) && attempt >= 2 {
				w.updateCredentialAuthSurface(ctx, credID, kind, direct.errDetail)
			}
			// ★ 2026-12-06（L385 轮 · 保留区降级边界轮）：★ 这一支**真的写了
			// ★ 不可用**（★ 绑定面 + 凭据面 ★）⇒ ⇒ 走**降级**注入点 ★ ⇒ ⇒
			// ★ 兜底保留区把该凭据**列入排除集** ★ ⇒ ⇒ 末次兜底**不会**
			// ★ serve 含刚被降级凭据的旧计划 ★。
			//
			// ★ 而下面那句**中性**失效照旧保留（★ 判定变了、★ 方向未知 ★）★
			// ★ ⇒ ★ 排除集**不动** ★（★ 中性事件不得把刚降级的凭据放回兜底 ★）。
			w.invalidateCandidateCacheDemotingForCredential(credID)
		}
	}
	if w.invalidateCandidateCache != nil {
		w.invalidateCandidateCache(credID)
	}
	now := time.Now()
	durationMs := int(now.Sub(startedAt).Milliseconds())

	if success {
		// 2026-09-20 probe-volume policy: success parks the row 30 days out
		// instead of re-arming +1h. The 2026-07-22 BUG #6 fix chose +1h so a
		// silently-changed upstream (key rotation, quota, deprecation) would
		// be re-checked within an hour; in practice it turned every probe
		// success into another probe an hour later, indefinitely, for
		// healthy pairs. Under the error-gated policy the failure detectors
		// (active_probe submitter consecutive_threshold=2, request-path
		// Submit, credential_recovery ticker) own change detection: the first
		// real failure re-arms this row to now()+5s immediately.
		//
		// 2026-09-25 (对健康节点零探测): the parked row must land in the
		// healthy-parked shape — nodeProbeHealthyParkedSQL requires an EMPTY
		// last_err_code, so parking with firstErrCode(direct, gw) (the
		// gateway round's code on a direct-only recovery) kept the row in
		// the stale-state reconciler's candidate set (cmb.available=TRUE AND
		// NOT healthy-parked) and re-probed a provably healthy node every
		// tick. last_err_code/last_err_detail are therefore written as SQL
		// NULL literals (R65 audit A: the pool runs QueryExecModeSimpleProtocol
		// per db/db.go — inline NULL literals are unambiguous, untyped Go nil
		// params are not); the gateway anomaly stays operator-visible via
		// last_gateway_ok = $3 and the node_probe_runs audit row
		// (gateway_err_code/gateway_err_detail).
		if !gw.ok {
			slog.Warn("node_probe_worker: direct round healthy, gateway round failed — node parked, gateway anomaly not laddered",
				"credential_id", credID, "model", model,
				"gateway_err_code", gw.errCode, "gateway_root_cause", gw.rootCause)
		}
		if _, err := w.db.Exec(ctx, `
				UPDATE node_probe_state SET
					consecutive_failures = 0,
					consecutive_successes = consecutive_successes + 1,
					-- 2026-11-07（R4 竞态收口）：证据时刻（direct 轮完成），同
					-- mirrorNodeProbeState 的成功臂 —— R4 审计时序判据量「拉黑 vs
					-- 证据」，不量「拉黑 vs 记账」。
					last_attempt_at = $4,
					next_retry_at = now() + interval '30 days',
					next_retry_seconds = 2592000,
					-- ★ 2026-11-17（节点状态漂移轮）：与队列成功镜像同款 —— 保留
					-- 运维手工下线（paused=TRUE + last_err_code='manual_offline'），
					-- 一次在途探测的成功不得撤销人工下线。
					paused = node_probe_state.paused,
					last_run_id = NULL,
					last_direct_ok = TRUE,
					last_gateway_ok = $3,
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
				WHERE credential_id = $1 AND raw_model_name = $2
			`, credID, model, gw.ok, directDone); err != nil {

			w.logNodeProbeStateUpdateWarning("success", direct.providerID, credID, model, trigger.parentID, err)
		}

		// 2026-07-25 SPEC §3.1.2: success must immediately drop
		// node_probe_failed: invalidate URSM v2 candCache + pg_notify
		if w.invalidateCandidateCache != nil {
			w.invalidateCandidateCache(credID)
		}
		if w.db != nil {
			bgCtx, bgCancel := context.WithTimeout(context.Background(), 2*time.Second)
			if _, err := w.db.Exec(bgCtx, "SELECT pg_notify('auto_route_refresh', $1)", fmt.Sprintf("credentials:UPDATE:%d", credID)); err != nil {
				slog.Warn("node_probe_worker: pg_notify auto_route_refresh failed",
					"credential_id", credID, "model", model, "error", err)
			}
			bgCancel()
		}
		// 2026-11-02 B：探活成功 → 独立可信度扫描（另发标定请求，不复用本轮
		// 探活体）。冷却 / featured / inflight 闸在 NotifyProbeSuccess 内。
		if w.modelCredibilityTrigger != nil {
			w.modelCredibilityTrigger(credID, model)
		}
	} else {
		// 2026-07-15 P0 fix (B-series cascade follow-up): the previous
		// implementation set in_flight_until = now() + 5min on the
		// failure path, which combined with pickDueAtomically's
		// `in_flight_until <= now()` clause meant a 5-minute dead
		// window after every probe — the worker logged `submit` but
		// the next cycle kept skipping it because in_flight_until was
		// still in the future. Worse, when the cycle finally did fire
		// 5 minutes later, runOne's "attempt > maxAttempts" branch set
		// paused=TRUE with no automatic un-pause, so subsequent
		// Submit() calls accumulated more `submit` log lines without
		// ever producing a probe run. The result was silent stuck
		// credentials: cred 19 (NVIDIA) and cred 21 (minimaxi.com
		// direct) stayed paused=TRUE with consecutive_failures=7 for
		// 6+ hours, masking the actual no_candidates outage.
		//
		// Fix: rely on the in-memory `inFlight` map (cycle()) and
		// SELECT ... FOR UPDATE SKIP LOCKED in pickDueAtomically for
		// cross-instance dedup, instead of an in_flight_until column
		// that bypasses both. The DB column now stays NULL after
		// runOne, and the chained backoff in next_retry_at naturally
		// paces retries (30s → 60s → 120s → ...).
		// 2026-09-17: a gateway-side error (decrypt/endpoint build — see
		// isGatewaySideProbeError) is this instance's config problem. The pair
		// is not unhealthy, so the chained ladder must not escalate and
		// consecutive_failures must not advance; pace retries at the fixed
		// gateway-side delay instead of the 5s..24h chain so a misconfigured
		// instance also stops hammering the shared row.
		gatewaySide := isGatewaySideProbeError(direct.errCode)
		// 2026-09-17: share the queue path's err-code-aware policy (404 →
		// model-not-served long horizon on confirmed attempts; network/timeout
		// → short chain; everything else → the 7-step ladder) so the legacy
		// cycle and the queue don't ladder the same pair at different speeds.
		// 2026-09-25: root-cause aware — a protocol-shaped failure (contract
		// mismatch, see probe_root_cause.go) never heals by re-probing, so
		// confirmed protocol failures park at the model-not-served recheck
		// horizon instead of walking the generic ladder.
		backoff := probeBackoffForDirectOutcome(direct.errCode, direct.rootCause, attempt)
		// ★ 2026-11-20（节点探测能力轮）：配额族裁决**不能**走通用梯子。
		//   余额已耗尽的节点，通用梯子每轮都注定失败（211 实测：凭据 56 的
		//   20 个模型对各连败 175~489 次，每 3 小时一轮空打）⇒ 改为停放到
		//   配额复检 horizon，恢复交给凭据级配额探针 + RearmCredentialFailures
		//   事件回拉（提前充值即刻回拉，不降级恢复感知）。
		//   ★ 与绑定面的冷却时长取自同一个 quotaVerdict ⇒ 两个面同一把尺。
		if verdict, isQuota := probeQuotaVerdict(direct); isQuota {
			backoff = probeBackoffForDirectOutcomeKind(verdict, direct.errCode, direct.rootCause, attempt)
		}
		if gatewaySide {
			backoff = nodeProbeGatewaySideRetryDelay
		} else if d, ok := quotaResetAlignedBackoff(ctx, w.db, credID, direct); ok {
			// ★ 2026-11-07 配额重置点对齐（与 queue 路径 probe_service.go 同款）：
			//   配额用尽 + 已知未来 recover_at ⇒ 钉在重置点+60s，用尽期内不再
			//   每 3~5 分钟空打；提前恢复经 RearmCredentialFailures 事件回拉。
			backoff = d
		}
		logProbeRoundRootCause("direct", direct)
		nextRetryAt := now.Add(backoff)
		nextSec := int(backoff.Seconds())
		if _, err := w.db.Exec(ctx, `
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
				WHERE credential_id = $1 AND raw_model_name = $2
			`, credID, model, attempt, nextRetryAt, nextSec,
			direct.ok, gw.ok, firstErrCode(direct, gw), firstErrDetail(direct, gw), gatewaySide); err != nil {

			w.logNodeProbeStateUpdateWarning("failure", direct.providerID, credID, model, trigger.parentID, err)
		}

		// 2026-08-11: suspicious-action hook. When a node has failed 2+ times
		// in a row (the same consecutive_threshold the active_probe submitter
		// uses), request an on-demand model-IQ re-test so the latest IQ value
		// reflects the degraded node. Best-effort, fire-and-forget; the
		// receiver runs the test async and swallows errors. See
		// docs/model-iq/01-design.md §3.4.
		if w.modelQualityTrigger != nil && attempt >= 2 {
			w.modelQualityTrigger(credID, model, attempt)
		}
	}

	// Persist audit row.
	nextSec := int(ChainBackoffIndex(attempt, NodeProbeBackoffChain).Seconds())

	// 准备新字段数据
	requestHeadersJSON := probeHeadersJSON(direct.requestHeaders)

	timeoutAtMs := 0
	if direct.errCode == "network_error" && direct.latencyMs >= 14900 {
		timeoutAtMs = direct.latencyMs
	}

	_, err = w.db.Exec(ctx, `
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
		credID, model, triggerKind, clampAuditAttempt(attempt), nextSec,
		direct.ok, direct.httpStatus, direct.errCode, direct.latencyMs, direct.errDetail,
		gw.ok, gw.httpStatus, gw.errCode, gw.latencyMs, gw.errDetail,
		success, startedAt, now, durationMs,
		model, direct.outboundModel, direct.providerID,
		direct.requestURL, requestHeadersJSON, direct.requestBody, direct.responseBody,
		timeoutAtMs, direct.viaProxy,
	)
	if err != nil {
		// 2026-08-18 Agent B: the legacy runOne path used to swallow this
		// error with _, _ = ... — combined with the trigger_kind CHECK gap
		// that is exactly how node_probe_runs froze. Surface it so the
		// operator sees a gap and can replay the row out-of-band.
		auditPersistFailedTotal.WithLabelValues(triggerKind).Inc()
		slog.Error("node_probe: node_probe_runs audit insert failed (legacy runOne)",
			"credential_id", credID, "model", model, "trigger_kind", triggerKind, "error", err)
		return fmt.Errorf("audit insert: %w", err)
	}
	return nil
}

// isMissingBindingErr reports whether a direct probe round failed
// with the (cred, model)-pair-has-no-credential_model_bindings
// pattern. This happens when a node_probe_state row exists for a
// (cred, model) pair but the underlying JOIN in resolveDirectTarget
// returns zero rows (because credential_model_bindings has no entry
// for that pair). The probe will never succeed without a config fix
// and would otherwise consume the worker's retry budget indefinitely.
//
// Detection: probeDirect sets errCode="endpoint_build" + errDetail
// starting with "build endpoint failed: " whenever resolveDirectTarget
// returns an error. The actual SQL "no rows in result set" sentinel
// bubbles up unchanged from pgx (now wrapped with the
// "no rows in result set: credential_id=... has no enabled+unlocked
// credential_model_bindings for raw_model_name=..." prefix added in
// 2026-07-24). We match either form so a future refactor of the
// error wrapper does not silently re-introduce the bug.
func isMissingBindingErr(r nodeProbeRoundResult) bool {
	if r.errCode != "endpoint_build" {
		return false
	}
	return strings.Contains(r.errDetail, "no rows in result set")
}

type nodeProbeStateRow struct {
	ConsecutiveFailures  int
	ConsecutiveSuccesses int
	Paused               bool
}

func (w *NodeProbeWorker) loadState(ctx context.Context, credID int, model string) (nodeProbeStateRow, error) {
	if w.loadStateFn != nil {
		return w.loadStateFn(ctx, credID, model)
	}
	var s nodeProbeStateRow
	err := w.db.QueryRow(ctx, `
		SELECT consecutive_failures, consecutive_successes, paused
		FROM node_probe_state
		WHERE credential_id = $1 AND raw_model_name = $2
	`, credID, model).Scan(&s.ConsecutiveFailures, &s.ConsecutiveSuccesses, &s.Paused)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return s, nil // never-submitted pair: not an error
		}
		return s, err
	}
	return s, nil
}

type nodeProbeRoundResult struct {
	observationOnly bool // an invalid/incomplete 2xx cannot convict or recover a node
	ok              bool
	providerID      int
	outboundModel   string
	httpStatus      int
	errCode         string
	errDetail       string
	latencyMs       int
	timedOut        bool // true if context deadline or client timeout triggered
	// 2026-07-16: 新增详细字段用于完整记录probe过程
	requestURL       string
	requestHeaders   map[string]string // 已脱敏（不含Authorization/x-api-key）
	requestBody      string
	responseBody     string // sanitized preview, at most 512 bytes
	responseJSONBody string
	viaProxy         bool // probeDirect是否通过代理
	// rootCause（2026-09-25）是本轮失败的根因归类（node/protocol/gateway，
	// 见 probe_root_cause.go）。ok=true 时为空。它回答"是协议问题还是节点的
	// 问题"：protocol 形失败重试梯永远治不好，只能按 6h 长回看停放等配置
	// 修正；gateway 形失败不是节点的错，不得进共享可用性面。
	rootCause ProbeRootCause
	// chatFallback（2026-09-28）标记 ok 来自 responses-unsupported 的 chat
	// 降级复探而非原生 responses 成功——该 (credential, model) 经
	// chat/completions 可用，原生 Responses 未验证。
	chatFallback bool
	// supportsResponses is non-nil only when this round directly exercised a
	// native Responses endpoint and got either a success or explicit
	// unsupported verdict. A successful Chat fallback does not erase false.
	supportsResponses *bool
}

func probeHeadersJSON(headers map[string]string) string {
	if len(headers) == 0 {
		return "{}"
	}
	encoded, err := json.Marshal(headers)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

// probeDirect issues a chat-completion ping directly to the upstream
// provider using the decrypted credential.  Mirrors the structure of
// bg/active_probe_executor.go:Run.
//
// `model` is the raw_model_name (vendor form, e.g. "z-ai/glm-5.2") used to
// resolve the credential via the provider_models JOIN. The actual name sent
// to the upstream in the request body is the outbound_model_name (which may
// differ from raw_model_name for some providers), selected from the DB by
// resolveDirectTarget — mirroring active_probe_executor.go:188-192. Without
// this split, a provider whose outbound_model_name differs from
// raw_model_name would fail the JOIN (since node_probe_state stores
// COALESCE(outbound,raw), the outbound name) and report endpoint_build
// failures for a healthy credential.
//
// The return is NAMED on purpose (P1 fix, 2026-09-26): the defer below
// classifies rootCause + annotates errDetail on the return slot. With an
// unnamed return, every `return r` copies the struct BEFORE the defer runs,
// so callers received rootCause="" — the live metric then defaulted every
// failure to cause=node (llmgw_node_probe_root_cause_total had zero
// protocol/gateway rows on 2251/2252) and probeBackoffForDirectOutcome's
// protocol 6h parking never fired from this path.
func (w *NodeProbeWorker) probeDirect(ctx context.Context, credID int, model string) (r nodeProbeRoundResult) {
	r = nodeProbeRoundResult{errCode: "none"}
	defer func() {
		if err := writeResponsesCapability(ctx, w.capabilitySink, credID, model, r.supportsResponses); err != nil {
			slog.Warn("node_probe_worker: persisting Responses capability failed",
				"credential_id", credID, "model", model, "error", err)
		}
	}()
	// 失败出口统一收口（2026-09-25）：每个失败 return 前不必各自分类，
	// defer 兜底一次 root-cause 分类 + err_detail 标注。ok 时不标注。
	defer func() {
		if !r.ok && !r.observationOnly {
			r.rootCause = classifyProbeRootCause(r.errCode, r.httpStatus, r.responseBody)
			annotateRootCause(&r)
		}
	}()
	resolveTarget := w.resolveDirectTarget
	if w.resolveDirectTargetFn != nil {
		resolveTarget = w.resolveDirectTargetFn
	}
	plain, outboundModel, baseURL, protocol, providerID, modality, err := resolveTarget(ctx, credID, model)
	if err != nil {
		r.errCode = "endpoint_build"
		r.errDetail = fmt.Sprintf("build endpoint failed: %s (cred_id=%d, model=%s)", err.Error(), credID, model)
		return r
	}
	r.providerID = providerID
	r.outboundModel = outboundModel
	// Use the outbound name for the upstream body; fall back to the raw name
	// passed in (matches active_probe_executor.go's OutboundModel→RawModel
	// fallback) so providers whose outbound_model_name differs from
	// raw_model_name still work.
	bodyModel := outboundModel
	if bodyModel == "" {
		bodyModel = model
	}
	shape := probeShapeForModality(bodyModel, protocol, modality)
	endpoint := upstreamurl.Build(baseURL, shape.endpoint)
	body := shape.body

	// 2026-07-16: 记录请求详情
	r.requestURL = endpoint
	r.requestBody = body
	r.viaProxy = (w.probeClient != w.client) // 如果probeClient与client不同，说明使用了代理

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		r.errCode = "request_build"
		r.errDetail = fmt.Sprintf("build request failed: %s (url=%s)", err.Error(), endpoint)
		return r
	}
	if strings.HasPrefix(protocol, "anthropic") {
		req.Header.Set("x-api-key", plain)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+plain)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-LLM-Origin-Stage", "node_probe")
	req.Header.Set("X-LLM-Origin-Actor", "node-probe-worker")
	if v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_EGRESS_IP")); v != "" {
		req.Header.Set("X-Real-IP", v)
	}
	if v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_EGRESS_FORWARDED_FOR")); v != "" {
		req.Header.Set("X-Forwarded-For", v)
	}

	// 记录请求头（脱敏）
	r.requestHeaders = make(map[string]string)
	for k, v := range req.Header {
		// 脱敏：不记录Authorization和x-api-key
		if k != "Authorization" && k != "X-Api-Key" && k != "x-api-key" {
			r.requestHeaders[k] = strings.Join(v, ", ")
		}
	}

	start := time.Now()
	// 2026-07-16 fix: use probeClient (proxy-respecting) instead of client
	// (direct). probeDirect previously bypassed the proxy, reporting
	// false-positive recoveries when the proxy was broken — the credential
	// oscillated between "available" (probe OK, no proxy) and "unavailable"
	// (real requests through proxy → timeout), causing the "models briefly
	// work then 5xx" pattern for non-domestic providers like apiclaude.cc
	// and integrate.api.nvidia.com.
	resp, err := platformProbeDo(withPlatformProbeProvider(ctx, providerID), w.probeClient, req, credID, bodyModel, "node_probe_direct")
	r.latencyMs = int(time.Since(start).Milliseconds())
	if err != nil {
		code, timedOut := classifyProbeNetworkError(err)
		r.errCode = code
		r.timedOut = timedOut
		if timedOut {
			r.errDetail = fmt.Sprintf("upstream timeout after %ds (cred_id=%d, url=%s, model=%s)", int(w.probeClient.Timeout/time.Second), credID, endpoint, bodyModel)
		} else {
			r.errDetail = fmt.Sprintf("upstream %s: %s (cred_id=%d, url=%s, model=%s)", code, err.Error(), credID, endpoint, bodyModel)
		}
		return r
	}
	defer resp.Body.Close()
	r.httpStatus = resp.StatusCode
	responsesProbe := probeDescriptorFor(protocol).ChatProbeEndpoint == upstreamurl.EpResponses

	response, readErr := readCredentialProbeBody(resp.Body)
	setNodeProbeResponse(&r, shape.wire, response, readErr)
	if r.ok || r.observationOnly {
		if responsesProbe && readErr == nil && responsesProbeProtocolEvidence(response) {
			r.supportsResponses = boolEvidence(true)
		}
		// 同协议多 pep：primary 成功后再确认兄弟端点（现网 pep>1=0 ⇒ 空操作）。
		if r.ok {
			r = w.confirmSiblingEndpoints(ctx, r, plain, protocol, credID, providerID, baseURL, bodyModel, shape)
		}
		return r
	}

	// 2026-09-28 vapeur 轮：openai-responses 供应商的多厂商聚合中转对部分
	// 模型族（claude/qwen/doubao/gemini…）在 /v1/responses 上回
	// 「该供应商不支持 Responses API」（400）或「X provider does not support
	// the Responses API」（502），而这些模型的 /v1/chat/completions 全部
	// 200。按供应商协议一刀切打 responses 会把健康节点探成红 → URSM v2
	// 视图 available=0 → 路由整体排除该凭据。降级规则：responses 探针命中
	// 「不支持 Responses API」裁决时，向同一 base_url 补一发 chat 探针；
	// chat 绿 → 该 (credential, model) 经 chat 可用，本轮按成功回报
	// （rootCause 分类在 defer 中只在 !ok 时执行，成功路径不受污染）。
	// chat 也挂 → 维持原 responses 失败结论，附注 fallback 结果。
	if responsesProbe &&
		providercap.ResponsesUnsupportedError(resp.StatusCode, string(response)) {
		r.supportsResponses = boolEvidence(false)
		fallback := responsesChatFallbackRound(ctx, w.probeClient, plain, baseURL, bodyModel, credID)
		r.chatFallback = true
		r.ok, r.observationOnly = fallback.OK, fallback.Inconclusive
		r.httpStatus = fallback.HTTPStatus
		r.responseBody = truncateBodyPreview(fallback.Body)
		r.responseJSONBody = fallback.ResponseJSON
		r.errDetail = responsesUnsupportedDetail(resp.StatusCode, fallback.HTTPStatus, fallback.Body, fallback.LatencyMs, fallback.OK)
		switch {
		case fallback.OK:
			r.errCode = "none"
		case fallback.Inconclusive:
			r.errCode = "probe_response_inconclusive"
		case fallback.HTTPStatus >= 400:
			r.errCode = fmt.Sprintf("http_%d", fallback.HTTPStatus)
		default:
			r.errCode = "network_error"
		}
	}
	if r.ok {
		r = w.confirmSiblingEndpoints(ctx, r, plain, protocol, credID, providerID, baseURL, bodyModel, shape)
	}
	return r
}

func (w *NodeProbeWorker) emitProbe(ctx context.Context, credID, providerID int, model, outboundModel, origin string, attempt int, trigger nodeProbeTrigger, result nodeProbeRoundResult) {
	if w == nil || w.emitter == nil {
		return
	}
	// 2026-07-17 (audit fix): recover the precise ProbeStatus from the
	// round result instead of collapsing every failure to
	// ProbeStatusFailed. Without this, a 429/503/network error on the
	// node_probe path was classified as probe_direct_internal_error /
	// failure_stage="gateway" — i.e. the exact misattribution this whole
	// change set was meant to eliminate. The errCode produced by
	// probeDirect/probeGateway encodes the failure kind:
	//   endpoint_build  -> gateway-side (decrypt/resolve) -> Failed
	//   network_error   -> Network (request_build/transport)
	//   http_<status>   -> mapped from the upstream status code
	status := nodeProbeResultToStatus(result)
	// 2026-09-25: root-cause counter — one increment per failed round, the
	// single counting choke point (logProbeRoundRootCause only logs).
	if !result.observationOnly {
		recordProbeRootCause(origin, result)
	}
	// 2026-07-17: forward the diagnostic detail already collected by
	// probeDirect/probeGateway so the emitter can surface the real
	// request/response context in auto_decision + synthetic traces.
	// Previously these fields were dropped here, which is why probe rows
	// showed only headers on the dashboard.
	w.emitter.Emit(ctx, credID, providerID, trigger.tenantID, model, outboundModel, origin, trigger.parentID, attempt, &ProbeResult{
		Status:          status,
		ObservationOnly: result.observationOnly,
		HTTPStatus:      result.httpStatus,
		ErrCode:         result.errCode,
		ErrMsg:          result.errDetail,
		LatencyMs:       result.latencyMs,
		RootCause:       string(result.rootCause),
		RespPreview:     result.responseBody,
		ResponseBody:    result.responseJSONBody,
		RequestURL:      result.requestURL,
		RequestBody:     result.requestBody,
		ViaProxy:        result.viaProxy,
		StartedAt:       time.Now().Add(-time.Duration(result.latencyMs) * time.Millisecond),
		CompletedAt:     time.Now(),
		// Explicit origin attribution: the node-probe worker bypasses
		// OriginMiddleware, so without these labels the emitted _request_logs
		// row would inherit a stale/empty origin and the dashboard's probe
		// filter (origin_stage = 'node_probe') would miss it. The actor name
		// matches the goroutine label used in logs for cross-referencing.
		OriginStage: "node_probe",
		OriginActor: "node-probe-worker",
	})
}

// nodeProbeResultToStatus maps a nodeProbeRoundResult (ok + httpStatus +
// errCode) onto the fine-grained ProbeStatus taxonomy that
// classifyProbeErrorKind / classifyProbeFailureStage consume. Mirrors the
// HTTP-status mapping in ActiveProbeExecutor.Run so both probe paths emit
// the same error_kind for the same upstream behaviour (e.g. a 429 is
// probe_direct_rate_limited on either path).
func nodeProbeResultToStatus(r nodeProbeRoundResult) ProbeStatus {
	if r.ok {
		return ProbeStatusSuccess
	}
	if r.observationOnly {
		return ProbeStatusSkipped
	}
	switch r.errCode {
	case "endpoint_build":
		return ProbeStatusFailed // gateway-side build error (decrypt/resolve)
	case "timeout":
		// Transport deadline: context cancelled, client Timeout, or a dial
		// timeout. Classified by classifyProbeNetworkError.
		return ProbeStatusTimeout
	case "dns_error", "connection_error", "network_error":
		// Non-deadline transport failures. errCode carries the finer
		// distinction (DNS resolver vs refused dial vs everything else);
		// all map to ProbeStatusNetwork so dashboards/alerts that grouped
		// on the old single "network_error" keep working unchanged.
		return ProbeStatusNetwork
	}
	// errCode is "http_<status>" for non-200 upstream responses.
	if r.httpStatus == 401 || r.httpStatus == 403 {
		return ProbeStatusAuth
	}
	if r.httpStatus == 429 {
		return ProbeStatusRate
	}
	if r.httpStatus >= 500 {
		return ProbeStatusHTTP5xx
	}
	if r.httpStatus >= 400 {
		return ProbeStatusHTTP4xx
	}
	return ProbeStatusFailed
}

// classifyProbeNetworkError maps a transport-layer error returned by
// http.Client.Do into a fine-grained errCode for node_probe_runs.
//
// Before this existed, every non-2xx transport failure collapsed to a single
// "network_error" string, so an operator reading node_probe_runs could not
// tell a DNS resolver outage from a refused dial or a slow upstream — three
// failures that need completely different responses (fix egress DNS vs the
// upstream is down vs upstream is slow). probeGateway was worse: it did not
// even detect timeouts, so a 30s gateway hang was filed as "network_error".
//
// Classification priority (first match wins):
//   - context.DeadlineExceeded → "timeout"     (whole probe budget exhausted)
//   - *url.Error with Timeout()==true → "timeout"
//   - *url.Error wrapping *net.DNSError → "dns_error"
//   - *url.Error wrapping *net.OpError{Op:"dial"} → "connection_error"
//   - bare *net.DNSError → "dns_error" (honoring DNSError.IsTimeout)
//   - bare *net.OpError → "timeout" if Timeout() else "connection_error" if dial
//   - anything else → "network_error"        (TLS, mid-stream reset, body read, …)
//
// Returns (errCode, timedOut). timedOut is redundant with errCode=="timeout"
// but is kept because nodeProbeRoundResult.timedOut is read elsewhere
// (emitProbe / probe_direct_timeout state:* branch in router.go) and the
// audit row still records it as a separate boolean for quick filtering.
//
// This is a pure function on purpose: it has no *NodeProbeWorker receiver so
// it can be unit-tested with synthetic errors instead of a real HTTP hop.
func classifyProbeNetworkError(err error) (errCode string, timedOut bool) {
	if err == nil {
		return "none", false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout", true
	}
	// http.Client.Do always wraps transport errors in *url.Error.
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return "timeout", true
		}
		var dnsErr *net.DNSError
		if errors.As(ue.Err, &dnsErr) {
			if dnsErr.IsTimeout {
				return "timeout", true
			}
			return "dns_error", false
		}
		var opErr *net.OpError
		if errors.As(ue.Err, &opErr) {
			if opErr.Timeout() {
				return "timeout", true
			}
			if opErr.Op == "dial" {
				return "connection_error", false
			}
		}
	}
	// Bare errors (custom Transport, direct dialer use, future callers).
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsTimeout {
			return "timeout", true
		}
		return "dns_error", false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		if opErr.Timeout() {
			return "timeout", true
		}
		if opErr.Op == "dial" {
			return "connection_error", false
		}
	}
	return "network_error", false
}

func (w *NodeProbeWorker) resolveDirectTarget(ctx context.Context, credID int, model string) (string, string, string, string, int, string, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var (
		ciphertext    []byte
		outboundModel string
		baseURL       string
		protocol      string
		providerID    int
		// modality 是 models_canonical.modality（权威模态）。2026-11-02
		// embedding 探针轮新增：探针的形态分发要按**权威**模态走，不能只看
		// 模型名——bge-* 这类名字里没有 embedding 字样的模型名推断会漏判，
		// 于是拿 chat 形态去探 ⇒ 上游 400 ⇒ binding 被探死。
		modality string
	)
	// 2026-11-17：base_url 优先取 provider_endpoint_protocols（与路由候选同表），
	// **且只取协议匹配的行**；没有协议匹配行时回落 providers.base_url。
	// 否则 NIM 等多 endpoint 供应商会出现「探针打主 URL、路由打 pep」的状态/流量错位。
	// ★ 2026-11-17（12h 审计 D1）：回落条件是「无**协议匹配**的 pep 行」，
	//   不是「无 pep 行」——此前 primary 逃逸口会让探针打到别的协议的端点上。
	err := w.db.QueryRow(queryCtx, `
		SELECT c.secret_ciphertext,
		       COALESCE(NULLIF(pm.outbound_model_name, ''), pm.raw_model_name, ''),
		       COALESCE(pep_pick.base_url, p.base_url),
		       COALESCE(p.protocol, 'openai-completions'), p.id,
		       COALESCE(mc.modality, '')
		FROM credentials c
		JOIN providers p ON p.id = c.provider_id
		JOIN credential_model_bindings cmb ON cmb.credential_id = c.id
		JOIN provider_models pm ON pm.id = cmb.provider_model_id
		LEFT JOIN models_canonical mc ON mc.id = pm.canonical_id
		LEFT JOIN LATERAL (
			SELECT pep.base_url
			  FROM provider_endpoint_protocols pep
			 WHERE pep.provider_id = p.id
			   AND pep.enabled = TRUE
			   -- ★ 2026-11-17（12h 审计 D1）：**只取协议匹配的行**。
			   --   此前还有 "OR pep.is_primary = TRUE" 这条逃逸口 ⇒ 没有协议匹配行时
			   --   仍会取 primary pep 行 ⇒ 拿到**别的协议**的端点 URL，
			   --   而探针的请求形态由 p.protocol 决定 ⇒ 用 A 协议打 B 端点 ⇒ 404/400
			   --   ⇒ binding 被判 broken_confirmed ⇒ 供应商整体变暗（而端点其实健康）。
			   --   ★ 现在与路由侧权威判据同口径：
			   --   internal/endpointselect/selector.go Select() 的 Stage1（协议匹配）
			   --   → Stage4（无匹配回落 cand.BaseURL）⇒ 探针与路由不再分叉。
			   AND pep.protocol = COALESCE(p.protocol, 'openai-completions')
			 ORDER BY pep.is_primary DESC,
			          pep.weight DESC,
			          pep.id ASC
			 LIMIT 1
		) pep_pick ON TRUE
		WHERE c.id = $1 AND pm.raw_model_name = $2
		  AND c.status IN ('active', 'cooling', 'degraded')
		  AND c.lifecycle_status = 'active'
		  AND COALESCE(c.manual_disabled, FALSE) = FALSE
		  AND p.enabled = TRUE AND p.manual_disabled = FALSE
		LIMIT 1
	`, credID, model).Scan(&ciphertext, &outboundModel, &baseURL, &protocol, &providerID, &modality)
	if err != nil {
		// 2026-08-18 fix (glm-5.2 outage): the strict gates above conflate
		// "no binding row" (a config problem) with "credential currently
		// status/lifecycle-disabled" (runtime state a probe exists to gather
		// evidence about). Score automation flips lifecycle_status='disabled'
		// on stale data; the probe then fails endpoint-build with "no rows",
		// isMissingBindingErr short-circuits to a fake success, deletes
		// node_probe_state and never writes URSM — the credential becomes
		// unprobeable and unmonitorable. Retry once with only the
		// human-intent gates (credential/provider not manual_disabled +
		// provider enabled) so direct evidence can still be collected for
		// such credentials. Credential-level manual_disabled stays a hard
		// gate in BOTH rounds (2026-09-08 self-check audit): it is exactly
		// the human-intent signal this fallback promises to honour.
		var looseErr error
		looseErr = w.db.QueryRow(queryCtx, `
			SELECT c.secret_ciphertext,
			       COALESCE(NULLIF(pm.outbound_model_name, ''), pm.raw_model_name, ''),
			       COALESCE(pep_pick.base_url, p.base_url),
			       COALESCE(p.protocol, 'openai-completions'), p.id,
			       COALESCE(mc.modality, '')
			FROM credentials c
			JOIN providers p ON p.id = c.provider_id
			JOIN credential_model_bindings cmb ON cmb.credential_id = c.id
			JOIN provider_models pm ON pm.id = cmb.provider_model_id
			LEFT JOIN models_canonical mc ON mc.id = pm.canonical_id
			LEFT JOIN LATERAL (
				SELECT pep.base_url
				  FROM provider_endpoint_protocols pep
				 WHERE pep.provider_id = p.id
				   AND pep.enabled = TRUE
				   -- 同严格臂：只取协议匹配行（与 endpointselect.Select 的
				   -- Stage1 → Stage4 同口径），不走 primary 逃逸口。
				   AND pep.protocol = COALESCE(p.protocol, 'openai-completions')
				 ORDER BY pep.is_primary DESC,
				          pep.weight DESC,
				          pep.id ASC
				 LIMIT 1
			) pep_pick ON TRUE
			WHERE c.id = $1 AND pm.raw_model_name = $2
			  AND COALESCE(c.manual_disabled, FALSE) = FALSE
			  AND p.enabled = TRUE AND p.manual_disabled = FALSE
			LIMIT 1
		`, credID, model).Scan(&ciphertext, &outboundModel, &baseURL, &protocol, &providerID, &modality)
		if looseErr == nil {
			slog.Info("node_probe_worker: probing credential despite non-active status flags",
				"credential_id", credID, "model", model,
				"note", "status/lifecycle gates skipped to collect direct evidence")
			err = nil
		}
	}
	if err != nil {
		// 2026-07-24 P0 fix: surface the missing-binding case explicitly.
		// resolveDirectTarget requires (cred, raw_model_name) to have a
		// row in credential_model_bindings AND a matching provider_models
		// row AND the provider to be enabled+not manual_disabled AND the
		// credential to be active. Any of those conditions failing
		// yields pgx's "no rows in result set" sentinel — without
		// context, the operator sees the same generic string for five
		// different misconfigurations. We rewrap with the original
		// cred/model so the worker (and runOne's isMissingBindingErr
		// short-circuit) can disambiguate from real upstream errors.
		if err.Error() == "no rows in result set" {
			return "", "", "", "", 0, "", fmt.Errorf("no rows in result set: credential_id=%d has no enabled+unlocked credential_model_bindings for raw_model_name=%q (check cmb.available, p.enabled, p.manual_disabled, c.status, c.lifecycle_status)", credID, model)
		}
		return "", "", "", "", 0, "", err
	}
	s := string(ciphertext)
	if !secret.IsV1Envelope(s) {
		return "", "", "", "", 0, "", fmt.Errorf("unsupported secret format")
	}
	if w.keyring == nil {
		return "", "", "", "", 0, "", fmt.Errorf("keyring not configured")
	}
	// 2026-07-15 P0 fix: previously this called DecryptAESGCM directly,
	// which only handles v1:<kid>:<b64> envelopes with a non-legacy kid.
	// v1:legacy:<b64> envelopes (the historical default for credentials
	// created before the v1 multi-kid keyring landed) decode to
	// "unsupported secret format" or to "AES-GCM decryption failed",
	// both surfaced as `endpoint_build` in node_probe_state.last_err_code.
	// The result: every probe of those credentials failed at the
	// endpoint-build step, consecutive_failures climbed to 7, the row
	// got paused (the previous design), and the router lost a
	// perfectly valid minimaxi.com direct candidate. DecryptAny
	// tries AES-GCM first, then falls back to Fernet with the legacy
	// v1:legacy: prefix, matching what the production request path
	// already does via secret.DecryptAny.
	pt, _, err := secret.DecryptAny(s, w.keyring, w.encKey)
	if err != nil {
		// Feed the instance-level decrypt circuit (2026-09-17): consecutive
		// decrypt failures are a strong signal THIS instance's key config is
		// wrong (e.g. dev instance sharing the production DB with a different
		// CREDENTIAL_ENCRYPTION_KEY). See decryptCircuitTripped.
		w.recordDecryptFailure()
		// 2026-07-15 P0 fix: surface the raw error to operator logs.
		// endpoint_build was the only signal in node_probe_state,
		// but the upstream cause (keyring nil? unknown kid? Fernet
		// signature mismatch?) was swallowed. We log the full chain
		// here so the next no_candidates outage is root-causable
		// from a single grep on "node_probe_worker: decrypt failed".
		// 2026-09-08 audit: log only the key id and payload length — the old
		// "envelope_prefix" put ciphertext bytes ("v1:<kid>:<b64>") into the
		// log stream, violating the key-material-never-in-logs baseline.
		slog.Error("node_probe_worker: decrypt failed",
			"credential_id", credID, "model", model,
			"keyring_nil", w.keyring == nil,
			"enc_key_len", len(w.encKey),
			"envelope_kid", decryptEnvelopeKid(s),
			"envelope_len", len(s),
			"error", err.Error())
		return "", "", "", "", 0, "", fmt.Errorf("decrypt: %w", err)
	}
	// Decrypt succeeded — this instance's key config is coherent with the
	// DB's envelopes, so clear the instance-level decrypt circuit.
	w.resetDecryptFailures()
	// 自适应供应商：上面两条 SQL 的 pep 协议匹配拿的是存储值 'adaptive'，
	// 匹配不到任何行 ⇒ baseURL 回落 p.base_url、protocol 仍是选择器（探针落 chat 腿）。
	// 这里按本次探测的模型消解成具体协议（与数据面 catalog.ResolveAdaptiveProtocol
	// 同一个判定体），并按该协议重新对齐 pep 端点；pep 无匹配行则保持回落值。
	protocol, baseURL = w.alignAdaptiveDirectTarget(ctx, providerID, protocol, model, baseURL)
	return string(pt), outboundModel, baseURL, protocol, providerID, modality, nil
}

// probeShape 是「某个模型的一次探针」在**线上**用的完整线形：上游端点、
// 请求体、以及校验响应时用的 wire 形态标签。
//
// 端点与 body 必须由同一处分发：2026-11-02 的 embedding 探针事故正是
// 「body 换了、端点没换」造成的（body 走 embeddings 形态而端点仍打
// /chat/completions ⇒ 上游 404/400）。把三者收在一个结构体里，
// directProbeEndpoint / directProbeBody / 各调用点就不会再各自漂移。
type probeShape struct {
	// endpoint 是上游端点（相对 baseURL 的版本化路径由 upstreamurl.Build 处理）。
	endpoint upstreamurl.Endpoint
	// body 是请求体。
	body string
	// wire 是响应校验用的形态标签：chat / messages / responses / embeddings。
	wire string
}

// probeShapeFor 按「协议 + 模型模态」分发探针线形。
//
// 2026-11-02（embedding 探针轮）：embedding 模型此前拿的是 **chat** 探针形态
// （一条 user 消息 + 端点 /chat/completions）。Ollama 的 chat 端点对 embedding
// 模型直接回 **HTTP 400**（"does not support chat"）⇒ 探针把「探针形态用错」
// 误记成「上游不健康」⇒ updateBindingAvailability 把这个 binding 写成
// available=FALSE / unavailable_reason='probe_http_400' ⇒ 5 分钟内
// /v1/embeddings 对**所有租户**返 503。
//
// 实测（211 部署，provider 19 = 本机 ollama，model qwen3-embedding:0.6b，
// 2026-11-02 01:24:16）：一次 /v1/chat/completions 误请求触发的同步探针
// 就是这次「探死」的元凶 —— 探针形态用错 ⇒ 上游 400 ⇒ binding 被判死。
//
// 与 2026-10-03 音频端点轮同族：那一轮把 audio 模型的探针形态换掉了，
// 但**没有覆盖 embedding**。⇒ embedding 模型必须走 embeddings 端点 +
// embeddings 形态 body（body 由 directProbeBody 一并给出）。
//
// 注意：audio 模型的 body 也换（input_audio / assistant 消息），但端点仍是
// chat/completions（小米 mimo 的 ASR/TTS 都在 chat 端点上）——所以 audio 只
// 换 body 不换端点，embedding 两者都换。
func probeShapeFor(model, protocol string) probeShape {
	return probeShapeForModality(model, protocol, "")
}

// probeShapeForModality 是 probeShapeFor 的**权威模态版**。
//
// modality 传空时退回按模型名推断（modelname.InferModality）；传非空时，
// **只有** "embedding" / "audio" 这两个**正向**模态才覆盖名推断的结果。
// 理由（口径）：
//
//   - 权威来源是 models_canonical.modality（探针的 JOIN 本来就带着这张表，
//     取它不额外花一次查询）。它带 modality_source：'manual' 是最高层的手工
//     覆盖，'inferred'/'semantic' 是机器推导——所以对**正向**模态（embedding /
//     audio）直接采信它。
//   - 'text' 不覆盖名推断：provider_models.modality 这一列在实测里是**陈旧**
//     （211 部署：qwen3-embedding:* 的 provider_models.modality 仍是 'text'，
//     而 models_canonical.modality 已是 'embedding'）。若让 'text' 覆盖名
//     推断，embedding 模型会重新落回 chat 形态 ⇒ 把 2026-11-02 那个事故
//     原样带回来。'text' 是「没有正向信号」，不是「显式否定」。
//   - 名推断仍作为兜底：覆盖 bge-* 这类**名字里没有 embedding 字样**但 DB
//     里 modality 为空/陈旧的模型。
func probeShapeForModality(model, protocol, modality string) probeShape {
	desc := probeDescriptorFor(protocol)
	shape := probeShape{
		endpoint: desc.ChatProbeEndpoint,
		body:     directProbeBodyForModality(model, protocol, modality),
		wire:     nodeProbeWireFormat(protocol),
	}
	if desc.ChatProbeEndpoint != upstreamurl.EpChatCompletions {
		return shape
	}
	switch effectiveProbeModality(model, modality) {
	case "embedding":
		shape.endpoint = upstreamurl.EpEmbeddings
		shape.wire = "embeddings"
	}
	return shape
}

// effectiveProbeModality 合并「DB 权威模态」与「名推断模态」，口径见
// probeShapeForModality 的注释：DB 的正向模态优先，DB 说 text/空则用名推断。
func effectiveProbeModality(model, modality string) string {
	switch strings.ToLower(strings.TrimSpace(modality)) {
	case "embedding", "audio":
		return strings.ToLower(strings.TrimSpace(modality))
	}
	return modelname.InferModality(model)
}

// directProbeEndpoint/directProbeBody 按 nodelist 直连探针的协议分发。
// 2026-09-25：改用 probeDescriptorFor（归一 + providercap.Resolve）统一入口，
// openai-responses 凭据（vapeur/hxt-local）走原生 /v1/responses
// {"input","max_output_tokens"}——其 chat 端点对小 max_tokens 探针 400。
//
// 2026-10-03 音频端点轮：音频模型的探针形态分发。小米实测（token-plan-cn
// 上游）两条硬事实决定了纯文本 "ping" 对音频模型必然 400：
//
//	mimo-v2.5-asr（ASR）  → 400 "ASR request requires a user message with
//	                         input_audio content"
//	mimo-v2.5-tts（TTS）  → 400 "messages must contain an assistant role
//	                         for TTS model"
//
// 探针把任何非 2xx 判失败，URSM 随即将 (cred, model) 标红，路由面永久
// no_candidate——上游完全健康也会被探死。所以 audio 模型的探针必须换形态：
//   - ASR：user 消息只带一段 400ms 的极小 WAV（input_audio）。实测小米
//     200。注意不能带 text part（小米 400 "must not include text parts"）。
//   - TTS：assistant 消息带短文本 + modalities ["text","audio"]，不带
//     voice（小米实测免 voice 200，走默认音色；带 provider 无效音色名
//     反而 400）。TTS 输出会多耗一次合成，用 3 个字把成本压到最小。
//   - audio-chat（gpt-4o-audio 系）：ASR 形态（input_audio）同样是其
//     原生输入，统一走 ASR 分支。
//
// 2026-11-02 embedding 轮：embedding 模型的探针形态分发（端点与 body 都换，
// 见 probeShapeFor 的事故记录）。
func directProbeEndpoint(baseURL, model, protocol string) string {
	return upstreamurl.Build(baseURL, probeShapeFor(model, protocol).endpoint)
}

// probeTinyWAVB64 是 400ms 8kHz 8bit 单声道静音 WAV 的 base64：44 字节头 +
// 3200 字节数据 = 3244 字节，base64 后约 4.3KB（39 轮订正：原注释「约
// 560B」算错了一个数量级——那只是 WAV 头的大小）。
// 静音而非单音：部分供应商对纯音/静音会走不同的解码路径，静音是最不
// 触发内容侧分支的形态；探针只判定「端点收不收音频」，不判定转写质量。
var probeTinyWAVB64 = func() string {
	const sampleRate, durationMS = 8000, 400
	n := sampleRate * durationMS / 1000
	header := make([]byte, 44)
	copy(header[0:4], "RIFF")
	le32(header[4:], uint32(36+n))
	copy(header[8:12], "WAVE")
	copy(header[12:16], "fmt ")
	le32(header[16:], 16)
	le16(header[20:], 1) // PCM
	le16(header[22:], 1) // mono
	le32(header[24:], sampleRate)
	le32(header[28:], sampleRate) // byte rate
	le16(header[32:], 1)          // block align
	le16(header[34:], 8)          // bits
	copy(header[36:40], "data")
	le32(header[40:], uint32(n))
	combined := append(header, make([]byte, n)...)
	return base64.StdEncoding.EncodeToString(combined)
}()

func le32(b []byte, v uint32) {
	b[0] = byte(v)
	b[1] = byte(v >> 8)
	b[2] = byte(v >> 16)
	b[3] = byte(v >> 24)
}

func le16(b []byte, v uint16) {
	b[0] = byte(v)
	b[1] = byte(v >> 8)
}

// ttsProbeShapeName 报告模型名是否是 TTS/语音合成形态（区别于 ASR/audio-chat）。
// 与 streaming 包的语音端点判定、openpocket 的 ttsNameRe 保持同一口径：
// 合成模型收 assistant 文本。
func ttsProbeShapeName(model string) bool {
	m := strings.ToLower(model)
	for _, frag := range []string{
		"tts", "voiceclon", "voicedesign", "voice-clon", "voice-design", "voice-id",
		"text-to-speech", "text_to_speech", "speech-synth", "speak",
		"cosyvoice", "fish-speech", "fishspeech", "f5-tts", "xtts",
	} {
		if strings.Contains(m, frag) {
			return true
		}
	}
	return false
}

func directProbeBody(model, protocol string) string {
	return directProbeBodyForModality(model, protocol, "")
}

// directProbeBodyForModality 是 directProbeBody 的**权威模态版**（口径见
// probeShapeForModality）：modality 非空且为正向模态（embedding / audio）时，
// 以它为准决定探针形态，否则退回按模型名推断。
func directProbeBodyForModality(model, protocol, modality string) string {
	desc := probeDescriptorFor(protocol)
	probeModality := effectiveProbeModality(model, modality)
	// 音频模型探针形态仅在 chat 探针端点上分发；responses 端点的探针
	// 形态（{"input"}）对音频模型同样成立，维持原状。
	if desc.ChatProbeEndpoint == upstreamurl.EpChatCompletions && probeModality == "audio" {
		if ttsProbeShapeName(model) {
			body, _ := json.Marshal(map[string]any{
				"model":      model,
				"modalities": []string{"text", "audio"},
				"messages":   []map[string]any{{"role": "assistant", "content": "你好"}},
				"max_tokens": 32,
				"stream":     false,
			})
			return string(body)
		}
		body, _ := json.Marshal(map[string]any{
			"model": model,
			"messages": []map[string]any{{
				"role": "user",
				"content": []map[string]any{{
					"type":        "input_audio",
					"input_audio": map[string]string{"data": probeTinyWAVB64, "format": "wav"},
				}},
			}},
			"max_tokens": 32,
		})
		return string(body)
	}
	// 2026-11-02 embedding 轮：embedding 模型的探针形态是 embeddings 形态
	// （{"model","input"}），端点由 probeShapeFor 一并换成 /embeddings。
	// 这里发 chat 形态 ⇒ Ollama 直接 400 ⇒ binding 被探死（见 probeShapeFor
	// 的事故记录）。
	if desc.ChatProbeEndpoint == upstreamurl.EpChatCompletions && probeModality == "embedding" {
		body, _ := json.Marshal(map[string]any{
			"model": model,
			"input": "ping",
		})
		return string(body)
	}
	switch desc.ChatProbeEndpoint {
	case upstreamurl.EpMessages:
		body, _ := json.Marshal(map[string]any{
			"model":      model,
			"max_tokens": providercap.ProbePingMaxTokens,
			"messages":   []map[string]any{{"role": "user", "content": "ping"}},
		})
		return string(body)
	case upstreamurl.EpResponses:
		body, _ := json.Marshal(map[string]any{
			"model":             model,
			"input":             "ping",
			"max_output_tokens": providercap.ResponsesProbeMaxOutputTokens,
		})
		return string(body)
	default:
		body, _ := json.Marshal(map[string]any{
			"model":      model,
			"messages":   []map[string]string{{"role": "user", "content": "ping"}},
			"max_tokens": providercap.ProbePingMaxTokens,
		})
		return string(body)
	}
}

func (w *NodeProbeWorker) logNodeProbeStateUpdateWarning(phase string, providerID, credID int, model, parentRequestID string, err error) {
	if err == nil {
		return
	}
	slog.Warn("node_probe_worker: node_probe_state update failed",
		"phase", phase,
		"provider_id", providerID,
		"credential_id", credID,
		"raw_model", model,
		"parent_request_id", parentRequestID,
		"queue", w != nil && w.probeQueue != nil,
		"error", err,
	)
}

// modelNotServedRecheckInterval is the binding cooldown applied when the
// DIRECT probe round returns HTTP 404 on attempt >= 2 of the current failure
// episode: the upstream told us it does not serve this model on this
// credential. That is a catalog mismatch, not a health transient — re-checking
// it every 5 minutes (the generic cooldown) produced the eternal 404 churn
// observed on 2026-09-17 (apigpt "gpt key": 14 models × 7 attempts/24h of
// doomed request_failure probes, every cycle flipping the binding unavailable
// again right after recovery cleared it). 6h matches the ladder's long-tail
// cap so a relay that later adds the model is picked up the same day.
//
// 口径（R40 决议，闭合 R39 §三#2）：attempt 是本轮失败 episode 的探测序号
// （成功/Submit 重置），不是"连续 404 计数"——2026-09-17 事故文档写的
// "连续两次 404"与实现有偏差，按实现口径修文档而非给 node_probe_state 加
// prev_err_code 列：episode 内 404 被瞬时错误间隔后仍升级是更保守的方向
// （6h 自愈重查封顶），不值得为叙事精确性动 schema。
const modelNotServedRecheckInterval = 6 * time.Hour

// isModelNotServedProbeError reports whether a direct-round error code is the
// upstream's "model not found" verdict. Only the DIRECT round may set it — a
// gateway-round 404 usually means "no routable candidates in this gateway",
// which is downstream of the very binding state being written.
func isModelNotServedProbeError(errCode string) bool {
	switch errCode {
	case "http_404", "probe_http_404":
		return true
	}
	return false
}

// unavailableBindingHorizon returns the cooldown horizon for one unavailable
// write. A 404 at attempt >= 2 of the episode escalates to the model-not-served
// horizon; everything else keeps the historical 5 minutes.
func unavailableBindingHorizon(errCode string, attempt int) (reason string, horizon time.Duration) {
	if isModelNotServedProbeError(errCode) && attempt >= 2 {
		return "model_not_served_404", modelNotServedRecheckInterval
	}
	// 2026-11-07（持续失败升级）：绑定冷却与探针梯子同档 —— attempt（跨代
	// 持续）达阈值时从恒 5 分钟升到 sustained_failure_recheck_seconds，让
	// expiredCmbRecoverySQL 的「冷却到期即复检」与梯子同步放慢。阈值以下
	// 行为不变（5 分钟）。
	if attempt >= sustainedFailureAttemptThreshold() {
		return errCode, sustainedFailureRecheck()
	}
	// ★ 2026-11-09（429 闪断族 · 探针对齐限流窗口）：rate 族探针失败写给
	//   绑定的冷却 = 窗口重灌估计（routing.rate.window_refill_seconds，默认
	//   60s）而非 5 分钟——与业务侧 A2/W1 节奏校准**同一窗口口径**。此前
	//   探针 429 会把业务侧 60s 的窗口冷却覆盖拉长成 5min（探针写晚到 ⇒
	//   recover_at 被覆写），紧 RPM 桶被多关 ~4 分钟。窗口口径关闭（0）⇒
	//   逐字节回 5 分钟。
	if classifyProbeErrCode(errCode) == errorsx.KindRateLimit {
		if w := rateWindowRefill(); w > 0 {
			return errCode, w
		}
	}
	return errCode, 5 * time.Minute
}

// unavailableBindingHorizonForKind is the verdict-aware sibling of
// unavailableBindingHorizon.
//
// ★ 2026-11-20（节点探测能力轮）：**绑定面的冷却时长必须与探针自己的下一跳
// 同源**。此前绑定面恒定 5 分钟、而探针行按通用梯子 3 小时后才动 ⇒
// ① 绑定面写的「5 分钟后复检」是**假账**（实际 3 小时后才会有人复检）；
// ② 复检扫描（bg/credential_recovery.go recoverExpiredBindings）以探针行的
// next_retry_at 为准（NOT EXISTS … next_retry_at > now()）⇒ 冷却到期那天
// **没有人来复检** ⇒ 恢复被推迟数小时（更新延迟）。
//
// ⇒ 配额族（重探治不好的判决）统一用 quotaVerdict.horizon()：**两个面同一把尺**。
func unavailableBindingHorizonForKind(errCode string, v quotaVerdict, attempt int) (reason string, horizon time.Duration) {
	if isQuotaProbeKind(v.kind) {
		return string(v.kind), v.horizon()
	}
	return unavailableBindingHorizon(errCode, attempt)
}

// updateBindingAvailability writes the probe verdict onto the shared binding
// surface. evidenceAt is the SUCCESS evidence timestamp (direct-round
// completion / business success time) used by healthyBindingSQL's freshness
// guard; the failure branch ignores it (its own write stamps now()).
//
// verdict carries the probe's quota-family verdict (empty = not a quota
// verdict). ★ 2026-11-20（节点探测能力轮）：失败分支的**冷却时长与绑定理由**
// 由它决定 —— 配额族用配额停放/重置点 horizon（与探针自己的下一跳同源），
// 其余族沿用 attempt-aware 的通用 horizon。
func (w *NodeProbeWorker) updateBindingAvailability(ctx context.Context, credID int, model string, available bool, reason string, attempt int, errDetail string, evidenceAt time.Time, verdict quotaVerdict) {
	if w == nil || w.db == nil {
		return
	}
	// 2026-09-17 shared-state guard: a gateway-side probe error (endpoint
	// build / request build — most commonly "cannot decrypt: unknown format"
	// from a mismatched CREDENTIAL_ENCRYPTION_KEY) describes THIS instance's
	// configuration, not the (credential, model) pair's upstream health.
	// Multiple gateway instances share credential_model_bindings, so writing
	// available=FALSE from a gateway-side error lets one misconfigured
	// instance (observed: 252 dev vs production, ~1400 decrypt failures/hour)
	// repeatedly flip healthy production bindings into 5-minute cooldowns and
	// fight the well-configured instances' successful probes. Refuse the
	// write; the audit trail (node_probe_runs) still records the failure.
	//
	// R40 豁免：decrypt 形且实例解密熔断未跳闸的失败是单凭据密文损坏的证据
	// （跟随凭据而非实例），按真实不可用写下去——见
	// credentialSpecificDecryptFailure。
	if !available && isGatewaySideProbeError(reason) && !w.credentialSpecificDecryptFailure(errDetail) {
		slog.Error("node_probe_worker: refusing to mark binding unavailable from a gateway-side probe error",
			"credential_id", credID,
			"model", model,
			"reason", reason,
			"hint", "gateway-side build/decrypt errors are this instance's config problem, not an upstream health signal")
		return
	}
	if available {
		if evidenceAt.IsZero() {
			evidenceAt = time.Now()
		}
		// ★ 2026-12-21（L445 轮 · 探测状态不更新根修）：不再吞掉写错误。
		// 修前是 `_, _ = w.db.Exec(...)` ⇒ 写失败（锁竞争／连接重置）时探针
		// 结果**静默丢失**，凭据行保留陈旧状态 ⇒ 管理台读到「状态不更新」。
		// 修后：写失败有 WARN 日志 + node_probe_status_write_error_total 指标。
		_, _ = writeProbeStatus(ctx, w.db, "binding_available", healthyBindingSQL(evidenceAt), credID, model, evidenceAt)
		return
	}
	reasonTag, horizon := unavailableBindingHorizon(reason, attempt)
	// ★ 2026-11-20：配额族覆盖上面的通用 horizon —— 绑定面写的恢复时间必须
	//   与探针自己的下一跳**同一个数**（否则绑定面写「5 分钟」、探针 3 小时
	//   后才动 ⇒ 复检扫描被探针时钟挡住 ⇒ 实际恢复延迟数小时）。
	//   绑定理由同步为 probe_quota_<kind> ⇒ 凭据级归因（与
	//   auto_credential_% 同族）⇒ credentialhealth 的 F4 守卫认得它。
	if isQuotaProbeKind(verdict.kind) {
		reasonTag, horizon = string(verdict.kind), verdict.horizon()
	}
	_, _ = writeProbeStatus(ctx, w.db, "binding_unavailable", `
		UPDATE credential_model_bindings cmb
		SET available = FALSE,
		    unavailable_reason = $3,
		    unavailable_at = now(),
		    unavailable_recover_at = now() + $4::interval,
		    updated_at = now()
		FROM provider_models pm
		WHERE pm.id = cmb.provider_model_id
		  AND cmb.credential_id = $1
		  AND pm.raw_model_name = $2
		  AND COALESCE(cmb.admin_protected, FALSE) = FALSE
		  AND COALESCE(cmb.unavailable_reason, '') NOT LIKE 'manual%'
		`, credID, model, "probe_"+reasonTag, fmt.Sprintf("%d seconds", int(horizon.Seconds())))
}

func (w *NodeProbeWorker) updateCredentialHealth(ctx context.Context, credID int) {
	if w == nil || w.db == nil {
		return
	}
	// ★ 2026-12-21（L445 轮 · 探测状态不更新根修）：不再吞掉写错误。
	//
	// 这一行是「探测执行了但状态不更新」的**最直接**机制：探针成功 ⇒
	// 走到这里把凭据面翻回 healthy/ready/ok ⇒ 但写失败时错误被丢掉 ⇒
	// 凭据行保留陈旧的 health_status／availability_state ⇒
	// 管理台与供应商状态页读的就是这一面 ⇒ 运维看到「探针跑了，状态没动」。
	//
	// 211 实测（2026-12-21）：109 条凭据里 43 条 last_probe_at 为 NULL、
	// 24 条超过 24 小时未更新；health_status 分布为
	// healthy 52／unreachable 24／unknown 19／warning 14。
	_, _ = writeProbeStatus(ctx, w.db, "credential_healthy", healthyCredentialSQL(), credID)
}

// ursmFailureWritable reports whether a FAILED direct probe round may write
// its unavailable state to the shared URSM v2 surface (R42, 2026-09-18
// audit). Gateway-side errors (decrypt/endpoint/request build) describe this
// instance, not the pair — except the R40 exemption (credential-specific
// decrypt failure while the instance circuit is not tripped), which follows
// the credential and must surface. Same predicate as the
// updateBindingAvailability/applyOutcome guards; the success path is always
// writable and is checked by the callers before consulting this.
func (w *NodeProbeWorker) ursmFailureWritable(errCode, errDetail string) bool {
	return !isGatewaySideProbeError(errCode) || w.credentialSpecificDecryptFailure(errDetail)
}

func (w *NodeProbeWorker) updateURSMv2ProbeState(ctx context.Context, tenantID string, credID int, model string, success bool, latencyMs int) {
	if w == nil || w.stateSink == nil {
		return
	}
	probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if tenantID == "" && w.tenantResolver != nil {
		resolved, err := w.tenantResolver(probeCtx, credID)
		if err != nil {
			slog.Warn("node_probe_worker: resolve URSM v2 tenant failed",
				"credential_id", credID, "model", model, "error", err)
			return
		}
		tenantID = resolved
	}
	if err := w.stateSink.ApplyProbeForTenant(probeCtx, tenantID, credID, model, success, latencyMs); err != nil {
		slog.Warn("node_probe_worker: URSM v2 probe state write failed",
			"credential_id", credID, "model", model, "tenant_id", tenantID, "error", err)
	}
}

func (w *NodeProbeWorker) updateObservedState(ctx context.Context, credID int, model string, available bool, lastError string, recoverAt time.Time) {
	if w == nil || w.stateObserver == nil {
		return
	}
	state := &credentialstate.State{
		CredentialID:  credID,
		Model:         model,
		Available:     available,
		HealthStatus:  "healthy",
		LastUpdatedAt: time.Now(),
		LastError:     lastError,
		Source:        "node_probe",
	}
	if available {
		now := time.Now()
		state.LastSuccessAt = &now
	} else {
		state.HealthStatus = "unreachable"
		state.RecoverAt = &recoverAt
	}
	w.stateObserver.UpdateFromProbe(ctx, state)
}

// probeGateway issues a chat-completion ping through the local gateway
// using the system API key. This catches routing, auth, transform,
// rate-limit, and compression regressions that a direct call cannot.
//
// Named return for the same defer-mutates-the-return-slot reason as
// probeDirect (P1 fix, 2026-09-26).
// probeModalityFor 读 (credential, raw_model) 的**权威**模态
// （models_canonical.modality）。gateway 轮用它决定探针形态（embedding ⇒
// /embeddings）；直连轮的 resolveDirectTarget 在同一条 JOIN 里顺带取到了这个
// 值，不需要额外查询。
//
// 取不到（DB 不可用 / 没有行 / 该模型没有 canonical 行）时返回 ""，由
// effectiveProbeModality 退回按模型名推断——**探针形态永远有一个兜底**，
// 不会因为这一次查询失败就把形态判错。
func (w *NodeProbeWorker) probeModalityFor(ctx context.Context, credID int, model string) string {
	if w == nil || w.db == nil {
		return ""
	}
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var modality string
	err := w.db.QueryRow(queryCtx, `
		SELECT COALESCE(mc.modality, '')
		FROM provider_models pm
		JOIN credential_model_bindings cmb
		  ON cmb.provider_model_id = pm.id AND cmb.credential_id = $1
		LEFT JOIN models_canonical mc ON mc.id = pm.canonical_id
		WHERE pm.raw_model_name = $2
		LIMIT 1
	`, credID, model).Scan(&modality)
	if err != nil {
		return ""
	}
	return modality
}

func (w *NodeProbeWorker) probeGateway(ctx context.Context, credID int, model string) (r nodeProbeRoundResult) {
	r = nodeProbeRoundResult{errCode: "none"}
	// 与 probeDirect 相同的失败出口收口（2026-09-25）；2026-09-26 起用 gateway
	// 轮专用分类——回环 transport 失败是本实例不可达，不是节点故障。
	defer func() {
		if !r.ok && !r.observationOnly {
			r.rootCause = classifyGatewayRoundRootCause(r.errCode, r.httpStatus, r.responseBody)
			annotateRootCause(&r)
		}
	}()
	// 2026-10-03 音频端点轮：gateway 轮的 body 与 direct 轮同源分发。
	// 此前固定发纯文本 "ping"——对 ASR/TTS 模型，网关会把 ping 转给上游
	// 拿 400（甚至 no_candidate 503），gateway 轮连带失败并写入
	// node_probe_state（last_err_code=http_5xx），与 direct 轮一起把节点
	// 压进冷却。复用 directProbeBody（openai-completions 形态 = 网关面）
	// 后，audio 模型自动换成 input_audio / assistant 消息形态。
	//
	// 2026-11-02 embedding 轮：端点也随模态换（embedding ⇒ /embeddings），
	// 否则网关面同样把 chat 形态打给 embedding 模型并拿 400。
	shape := probeShapeForModality(model, "openai-completions", w.probeModalityFor(ctx, credID, model))
	body := shape.body
	endpoint := upstreamurl.Build(w.baseURL, shape.endpoint)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		r.errCode = "request_build"
		r.errDetail = err.Error()
		return r
	}
	req.Header.Set("Authorization", "Bearer "+w.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-LLM-Origin-Stage", "node_probe")
	req.Header.Set("X-LLM-Origin-Actor", "node-probe-worker")
	if v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_EGRESS_IP")); v != "" {
		req.Header.Set("X-Real-IP", v)
	}
	if v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_EGRESS_FORWARDED_FOR")); v != "" {
		req.Header.Set("X-Forwarded-For", v)
	}
	// 2026-07-17: record request context for diagnostics (mirrors probeDirect).
	r.requestURL = endpoint
	r.requestBody = body
	r.viaProxy = false // gateway probe uses the direct (non-proxy) client
	start := time.Now()
	resp, err := w.client.Do(req)
	r.latencyMs = int(time.Since(start).Milliseconds())
	if err != nil {
		// 2026-08-12: probeGateway previously filed every transport error as
		// "network_error", including 30s hangs. Reuse the direct-round
		// classifier so a gateway timeout is distinguishable from a refused
		// connection in node_probe_runs.gateway_err_code.
		code, timedOut := classifyProbeNetworkError(err)
		r.errCode = code
		r.timedOut = timedOut
		r.errDetail = err.Error()
		return r
	}
	defer resp.Body.Close()
	r.httpStatus = resp.StatusCode
	response, readErr := readCredentialProbeBody(resp.Body)
	setNodeProbeResponse(&r, shape.wire, response, readErr)
	return r
}

func firstErrCode(a, b nodeProbeRoundResult) *string {
	if !a.ok {
		s := a.errCode
		return &s
	}
	if !b.ok {
		s := b.errCode
		return &s
	}
	return nil
}
func firstErrDetail(a, b nodeProbeRoundResult) *string {
	if !a.ok {
		s := truncateStrSC(a.errDetail, 256)
		return &s
	}
	if !b.ok {
		s := truncateStrSC(b.errDetail, 256)
		return &s
	}
	return nil
}

// Used by tests to compute a deterministic dedup hash of (cred, model).
func nodeProbeDedupHash(credID int, model string) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%d|%s", credID, model)))
	return hex.EncodeToString(h[:8])
}

// decryptEnvelopeKid extracts the key id from a "v1:<kid>:<ciphertext>"
// envelope for operator diagnostics without emitting ciphertext bytes.
func decryptEnvelopeKid(envelope string) string {
	parts := strings.SplitN(envelope, ":", 3)
	if len(parts) >= 2 {
		return parts[1]
	}
	return ""
}

// Bound diagnostics independently of the complete response used for validation.
func truncateBodyPreview(body string) string {
	return string(errorsx.SanitizeErrorText([]byte(body), 512))
}

func nodeProbeWireFormat(protocol string) string {
	switch probeDescriptorFor(protocol).ChatProbeEndpoint {
	case upstreamurl.EpMessages:
		return "messages"
	case upstreamurl.EpResponses:
		return "responses"
	default:
		return "chat"
	}
}

func setNodeProbeResponse(r *nodeProbeRoundResult, protocol string, response []byte, readErr error) {
	r.responseBody = truncateBodyPreview(string(response))
	r.responseJSONBody = completeProbeJSONBody(response, readErr)
	if r.httpStatus >= 200 && r.httpStatus < 300 {
		if readErr == nil && probeResponseHasOutput(protocol, response) {
			r.ok = true
			return
		}
		r.observationOnly = true
		r.errCode = "probe_response_inconclusive"
		r.errDetail = "probe returned no verified assistant output"
		if readErr != nil {
			r.errDetail = credentialProbeReadFailure(protocol, r.httpStatus, readErr)
		}
		return
	}
	r.errCode = fmt.Sprintf("http_%d", r.httpStatus)
	r.errDetail = fmt.Sprintf("upstream returned HTTP %d: %s", r.httpStatus, r.responseBody)
	if readErr != nil {
		r.errDetail = credentialProbeReadFailure(protocol, r.httpStatus, readErr)
	}
}
