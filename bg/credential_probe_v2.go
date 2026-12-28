package bg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/credentialfpslot"
	"github.com/kaixuan/llm-gateway-go/domains/credentialstate" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/dbrows"
	"github.com/kaixuan/llm-gateway-go/internal/probeutil"
	"github.com/kaixuan/llm-gateway-go/internal/providercap"
	"github.com/kaixuan/llm-gateway-go/internal/upstreamurl"
	met "github.com/kaixuan/llm-gateway-go/metrics" //nolint:depguard // observability for fastReprobeDelay (2026-08-26 P1-2)
	"github.com/kaixuan/llm-gateway-go/provider"
	providercatalog "github.com/kaixuan/llm-gateway-go/provider/catalog"
	"github.com/kaixuan/llm-gateway-go/secret"
)

// CredentialProbeV2 runs every 1 hour to probe credentials with a real
// mini chat completion. Writes health_* + availability_state. Skips
// credentials with manual_disabled=true or lifecycle_status<>'active'
// (the UPDATE WHERE guards enforce this last-resort).
//
// P2 (2026-06-19): after writing auth_failed or unreachable, the credential
// is pushed onto fastReprobeQueue so a follow-up probe fires after
// fastReprobeDelay (default 5 min) instead of waiting for the next hourly
// cycle. This shrinks the detection window for transient failures.
//
// Spec: docs/superpowers/specs/2026-06-12-credential-availability-audit-design.md §5
type CredentialProbeV2 struct {
	db                    *pgxpool.Pool
	encKey                []byte
	keyring               *secret.Keyring
	cache                 *ModelAvailabilityCache
	interval              time.Duration
	fastReprobeDelay      time.Duration
	fastReprobeQueue      chan int // credential IDs
	fastReprobeMu         sync.Mutex
	fastReprobePending    map[int]struct{}
	immediateProbeMu      sync.Mutex
	immediateProbePending map[int]struct{}
	cancel                context.CancelFunc
	done                  chan struct{}
	started               bool
	stopped               bool
	lifecycleMu           sync.Mutex
	probeWG               sync.WaitGroup

	// 新增：状态管理器引用
	stateManager credentialstate.StateObserver

	// chatFallbackModelsFn (2026-11-09 minimax 套餐恢复感知轮 F-A) is the
	// test seam over loadChatFallbackProbeModels. nil → the production
	// SQL read runs; unit tests stub it to avoid a PG dependency.
	chatFallbackModelsFn func(ctx context.Context, credID int, exclude string, limit int) []string

	// F04 (V3 持久化协议能力, 2026-09-30): fpslot 节点状态管理器引用。
	// 探针是协议能力结论的权威来源：它观察到 provider 的
	// "Responses API unsupported" 判定后，除了写 cooldown，还要把该结论
	// 持久化到 (credential, model) 节点，使后续请求不再重复试打一发注定
	// 失败的 Responses。nil / 未启用 Redis 时整条能力写路径 no-op —
	// capabilities 保持缺省，读端继续走实时检测（lite 模式语义）。
	fpSlots *credentialfpslot.Manager

	// onQuotaRecovered is the dispatcher-facing notification fired from
	// cycleAll's healthy-ready success branch. The hook is consulted AFTER
	// writeHealth has flipped the credential back to ready (so the cache
	// invalidation can take effect immediately on the next chat request),
	// with source="cycle_all" so the metric counter and dispatcher handler
	// can distinguish this path from fast_probe and probe_queue. nil → the
	// probe path stays silent (routing layer falls back to candCache TTL).
	// 2026-08-26 quota-recovery-notify fix: closes the
	// "DB says ready but cache still excludes credential" gap.
	onQuotaRecovered func(credID int, source string)

	probeCtxMu sync.RWMutex
	probeCtx   context.Context
}

// NewCredentialProbeV2 builds the background probe-v2 worker. The cycle
// interval and fast-reprobe delay default to 1h / 5min (production) but
// can both be shortened via env for local/test environments:
//
//	LLM_GATEWAY_CRED_PROBE_V2_INTERVAL
//	LLM_GATEWAY_CRED_PROBE_V2_FAST_REPROBE_DELAY
//
// This avoids the "first probe missed mock startup, wait an hour for the
// next tick" failure mode in scenario tests.
func NewCredentialProbeV2(db *pgxpool.Pool, encKey []byte) *CredentialProbeV2 {
	interval := 1 * time.Hour
	// User principle: "按 token 计费、非周期性的节点至少 5 分钟一次探测"
	// (see .handoff/selfcheck-audit-2026-08-26.md §2.1). 5 minutes is the
	// minimum cadence the user is willing to pay for; the reactive fastReprobe
	// path inherits the same cadence. Operators can still override via
	// LLM_GATEWAY_CRED_PROBE_V2_FAST_REPROBE_DELAY if they explicitly accept
	// the higher probe cost.
	fastDelay := 5 * time.Minute
	if v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_CRED_PROBE_V2_INTERVAL")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			interval = d
		} else if err != nil {
			slog.Warn("credential probe v2: invalid LLM_GATEWAY_CRED_PROBE_V2_INTERVAL, using 1h", "value", v, "error", err)
		}
	}
	if v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_CRED_PROBE_V2_FAST_REPROBE_DELAY")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			fastDelay = d
		} else if err != nil {
			slog.Warn("credential probe v2: invalid LLM_GATEWAY_CRED_PROBE_V2_FAST_REPROBE_DELAY, using 5m", "value", v, "error", err)
		}
	}
	probe := &CredentialProbeV2{
		db:                    db,
		encKey:                encKey,
		interval:              interval,
		fastReprobeDelay:      fastDelay,
		fastReprobeQueue:      make(chan int, 64),
		fastReprobePending:    make(map[int]struct{}),
		immediateProbePending: make(map[int]struct{}),
		done:                  make(chan struct{}),
	}
	// 2026-08-26 P1-2: publish the effective delay so the gauge
	// llmgw_routing_fast_reprobe_delay_seconds reflects the chosen value
	// (operator override or 30s default) from process start.
	met.RoutingFastReprobeDelaySeconds.Set(fastDelay.Seconds())
	return probe
}

// CONTRACT: call once at boot, BEFORE Start — the field is written without
// a lock while probe goroutines read it in decryptCiphertext. Runtime key
// rotation would be a data race; switch to atomic.Pointer first if that is
// ever needed (R34 2026-09-17 audit note).
func (c *CredentialProbeV2) SetKeyring(kr *secret.Keyring) {
	c.keyring = kr
}

func (c *CredentialProbeV2) SetAvailabilityCache(cache *ModelAvailabilityCache) {
	c.cache = cache
}

// SetFpSlots wires the fpslot node-state manager used to persist F04 durable
// protocol-capability verdicts (see the fpSlots field doc). Same contract as
// SetKeyring: call once at boot, before Start. nil is valid and means "no
// capability persistence" — the probe keeps its cooldown-only behavior and the
// request path keeps using live Responses detection.
func (c *CredentialProbeV2) SetFpSlots(mgr *credentialfpslot.Manager) {
	c.fpSlots = mgr
}

// SetStateManager 设置状态管理器（新增）
func (c *CredentialProbeV2) SetStateManager(sm credentialstate.StateObserver) {
	c.stateManager = sm
}

// SetOnQuotaRecovered wires the dispatcher-facing notification fired from
// cycleAll's healthy-ready success branch. The (credID, source) signature
// lets the integrator route the label + invalidator from a single closure.
// Safe to call multiple times; the latest non-nil setter wins. nil → the
// probe path stays silent (the routing layer falls back to candCache TTL).
//
// 2026-08-26 quota-recovery-notify fix: without this hook the probe path
// would write healthy into the DB but the routing layer's candidate cache
// would still exclude the credential until TTL elapses, so the first chat
// request after a recharge still picks a fallback node.
func (c *CredentialProbeV2) SetOnQuotaRecovered(fn func(credID int, source string)) {
	if fn == nil {
		return
	}
	c.onQuotaRecovered = fn
}

// SubmitFastProbe queues a delayed credential probe. At most one pending
// delayed probe is allowed per credential: PeriodicQuotaProbe (5 min),
// BalanceQuotaProbe (2 min), and transient-error recovery can otherwise all
// submit the same credential faster than fastReprobeDelay (normally 5 min),
// creating an unbounded pile of sleeping goroutines after the queue consumer
// starts. The pending mark is released when the queued task finishes or when
// a full queue rejects it.
func (c *CredentialProbeV2) SubmitFastProbe(credID int) {
	if c == nil || credID <= 0 {
		return
	}
	// Atomically reject a submission once Stop has begun. Keep the lifecycle
	// lock through the non-blocking send so shutdown cannot leave a pending
	// mark in a queue whose consumer has already exited.
	c.lifecycleMu.Lock()
	if c.stopped {
		c.lifecycleMu.Unlock()
		return
	}
	c.fastReprobeMu.Lock()
	if _, pending := c.fastReprobePending[credID]; pending {
		c.fastReprobeMu.Unlock()
		c.lifecycleMu.Unlock()
		slog.Debug("credential probe v2: fast probe already pending", "credential_id", credID)
		return
	}
	c.fastReprobePending[credID] = struct{}{}
	select {
	case c.fastReprobeQueue <- credID:
		c.fastReprobeMu.Unlock()
		c.lifecycleMu.Unlock()
		slog.Debug("credential probe v2: fast probe submitted", "credential_id", credID)
	default:
		delete(c.fastReprobePending, credID)
		c.fastReprobeMu.Unlock()
		c.lifecycleMu.Unlock()
		slog.Warn("credential probe v2: fast probe queue full", "credential_id", credID)
	}
}

func (c *CredentialProbeV2) releaseFastProbe(credID int) {
	c.fastReprobeMu.Lock()
	delete(c.fastReprobePending, credID)
	c.fastReprobeMu.Unlock()
}

// fastProbeQueueLen exposes the pending fast-probe count for tests and
// diagnostics. A persistently full queue (cap 64) means submissions are
// being dropped — exactly the failure mode StartFastProbeConsumer exists
// to prevent.
func (c *CredentialProbeV2) fastProbeQueueLen() int {
	return len(c.fastReprobeQueue)
}

func (c *CredentialProbeV2) fastProbePendingLen() int {
	c.fastReprobeMu.Lock()
	defer c.fastReprobeMu.Unlock()
	return len(c.fastReprobePending)
}

func (c *CredentialProbeV2) Start(ctx context.Context) {
	c.start(ctx, true)
}

// StartFastProbeConsumer starts ONLY the fast-reprobe queue drain loop,
// skipping the legacy hourly cycleAll. LLM_GATEWAY_USE_NEW_PROBE_MODE=true
// intentionally skips Start() (the new-mode workers own the scheduled
// probe surface), but PeriodicQuotaProbe / BalanceQuotaProbe still submit
// quota-recovery probes into fastReprobeQueue. Without a consumer those
// submissions pile up until the 64-slot queue fills and every subsequent
// probe is silently dropped — observed on 154 production (2026-08-18):
// credentials stuck in permanently_exhausted/suspended for weeks while
// "credential probe v2: fast probe queue full" logged every cycle and the
// upstream had long recovered.
func (c *CredentialProbeV2) StartFastProbeConsumer(ctx context.Context) {
	c.start(ctx, false)
}

func (c *CredentialProbeV2) start(ctx context.Context, legacyCycle bool) {
	ctx, cancel := context.WithCancel(ctx)
	c.lifecycleMu.Lock()
	if c.started || c.stopped {
		c.lifecycleMu.Unlock()
		cancel()
		return
	}
	c.started = true
	c.cancel = cancel
	c.probeCtxMu.Lock()
	c.probeCtx = ctx
	c.probeCtxMu.Unlock()
	c.lifecycleMu.Unlock()
	Go("credential_probe_v2.run", func() { c.run(ctx, legacyCycle) })
	slog.Info("credential probe v2 started",
		"interval", c.interval, "legacy_cycle", legacyCycle)
}

func (c *CredentialProbeV2) Stop() {
	c.lifecycleMu.Lock()
	if c.stopped {
		c.lifecycleMu.Unlock()
		return
	}
	c.stopped = true
	cancel := c.cancel
	started := c.started
	c.lifecycleMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if started {
		<-c.done
	}
	c.probeWG.Wait()
	// A cancelled consumer can leave queue entries that it never received.
	// The worker is terminal after Stop, but clear their marks so lifecycle
	// state remains internally consistent and tests/diagnostics cannot report
	// phantom pending probes.
	c.fastReprobeMu.Lock()
	for credID := range c.fastReprobePending {
		delete(c.fastReprobePending, credID)
	}
	c.fastReprobeMu.Unlock()
}

// ProbeNowAsync executes a credential probe immediately in the background.
// It is used after a caller has already applied its own backoff. Unlike
// SubmitFastProbe, it does not add the separate five-minute fast-reprobe delay.
// At most one immediate probe may run for a credential at once so webhook
// replays and overlapping recovery paths cannot multiply billable probes.
func (c *CredentialProbeV2) ProbeNowAsync(credID int) {
	c.probeNowAsync(credID)
}

// ProbeNowAsyncIfIdle 与 ProbeNowAsync 同语义（立即执行、无 5 分钟延迟），
// 但**回报是否真的排上了队**。
//
// ★ 为什么需要回报（2026-11-26 需求驱动复探轮）：调用方是
//
//	bg.ExhaustedNodeDemandProbe —— 它按「发出去的探测次数」推进回退曲线。
//	若本次提交被同凭据的在跑探针去重掉（immediateProbePending 命中），
//	实际一次探都没发，而调用方却把回退计数 +1 ⇒ 回退虚增 ⇒ 间隔越拖越长
//	（极端情况会拖回「1 小时才发现」的老坑）。
//	⇒ 回报「排上队了吗」让调用方只对**真正发出去的探测**计次。
func (c *CredentialProbeV2) ProbeNowAsyncIfIdle(credID int) bool {
	return c.probeNowAsync(credID)
}

// probeNowAsync 是两者的共同实现；返回值 = 是否真的排上了队。
func (c *CredentialProbeV2) probeNowAsync(credID int) bool {
	if c == nil || credID <= 0 {
		return false
	}
	c.lifecycleMu.Lock()
	if !c.started || c.stopped {
		c.lifecycleMu.Unlock()
		return false
	}
	c.probeCtxMu.RLock()
	ctx := c.probeCtx
	c.probeCtxMu.RUnlock()
	if ctx == nil {
		c.lifecycleMu.Unlock()
		return false
	}
	c.immediateProbeMu.Lock()
	if _, pending := c.immediateProbePending[credID]; pending {
		c.immediateProbeMu.Unlock()
		c.lifecycleMu.Unlock()
		return false
	}
	c.immediateProbePending[credID] = struct{}{}
	c.immediateProbeMu.Unlock()
	c.probeWG.Add(1)
	c.lifecycleMu.Unlock()
	Go("credential_probe_v2.probeNow", func() {
		defer c.probeWG.Done()
		defer func() {
			c.immediateProbeMu.Lock()
			delete(c.immediateProbePending, credID)
			c.immediateProbeMu.Unlock()
		}()
		c.ProbeNow(ctx, credID)
	})
	return true
}

func (c *CredentialProbeV2) run(ctx context.Context, legacyCycle bool) {
	defer close(c.done)

	if legacyCycle {
		// Stagger from v1: v2 fires at minute 30 of each hour, v1 fires at minute 0.
		// On first start, wait until next :30 mark.
		if wait := time.Until(nextHalfHour()); wait > 0 && wait < c.interval {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}

	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()

	if legacyCycle {
		c.cycleAll(ctx)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if legacyCycle {
				c.cycleAll(ctx)
			}
		case credID := <-c.fastReprobeQueue:
			// P2: event-triggered fast reprobe after auth_failed/unreachable.
			// Track the delayed goroutine so Stop waits for its cancellation
			// path and it always releases the per-credential pending mark.
			c.probeWG.Add(1)
			GoArg("credential_probe_v2.fastReprobe", credID, func(id int) {
				defer c.probeWG.Done()
				defer c.releaseFastProbe(id)
				select {
				case <-ctx.Done():
					return
				case <-time.After(c.fastReprobeDelay):
				}
				slog.Info("credential probe v2: fast reprobe triggered",
					"credential_id", id, "delay", c.fastReprobeDelay)
				c.probeOne(ctx, id)
			})
		}
	}
}

func nextHalfHour() time.Time {
	now := time.Now()
	next := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 30, 0, 0, now.Location())
	if now.Minute() >= 30 {
		next = next.Add(1 * time.Hour)
	}
	return next
}

type v2Snapshot struct {
	ID                     int
	ProviderID             int
	Status                 string
	LifecycleStatus        string
	ManualDisabled         bool
	QuotaState             string
	ProviderEnabled        bool
	ProviderManualDisabled bool
	BaseURL                string
	APIKey                 string
	DefaultProbeModel      string
	ProviderProtocol       string
	CatalogCode            string // P3: balance probe vendor routing
	// ProbeConsecutiveFailures is the credential's probe-failure ladder
	// counter (probe-recovery closeout P2, 2026-09-13). The auth backoff
	// in classifyProbeFailure callers derives availability_recover_at from
	// counter+1 so repeated 401/403 probes decay from 15min to a 24h cap.
	ProbeConsecutiveFailures int
}

// cycleAll iterates active credentials, sends /v1/models + mini chat "hi",
// writes back health/availability state.
func (c *CredentialProbeV2) cycleAll(ctx context.Context) {
	timeoutCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	rows, err := c.db.Query(timeoutCtx, `
		SELECT c.id, c.status, c.lifecycle_status, COALESCE(c.manual_disabled, FALSE),
		       COALESCE(c.quota_state, 'ok'),
		       COALESCE(p.enabled, FALSE), COALESCE(p.manual_disabled, FALSE),
		       COALESCE(p.base_url, ''),
		       c.secret_ciphertext,
		       COALESCE(c.default_probe_model, ''),
		       COALESCE(p.protocol, 'openai-completions'),
		       COALESCE(p.catalog_code, ''),
		       COALESCE(c.probe_consecutive_failures, 0), p.id
		FROM credentials c
		JOIN providers p ON p.id = c.provider_id
		WHERE c.status = 'active'
		  AND c.lifecycle_status = 'active'
		  AND COALESCE(c.manual_disabled, FALSE) = FALSE
		  AND COALESCE(p.manual_disabled, FALSE) = FALSE
		  AND COALESCE(p.enabled, FALSE) = TRUE
		  AND COALESCE(c.quota_state, 'ok') NOT IN ('permanently_exhausted', 'balance_exhausted')
		  AND c.availability_state <> 'suspended'
		  -- 2026-09-13 audit round F1: a row with a FUTURE
		  -- availability_recover_at is deliberately parked — auth ladder
		  -- (P2, 15m→24h), rate_limited (60s), unreachable (5min). Probing
		  -- it again now would defeat the ladder: the recovery tick
		  -- releases the row exactly when the backoff expires, and the next
		  -- hourly cycle then re-measures it. Without this gate a
		  -- permanently-revoked key was still hit once per hour (plus the
		  -- fast reprobe) regardless of the ladder.
		  AND (c.availability_recover_at IS NULL OR c.availability_recover_at <= now())
		  AND COALESCE(c.default_probe_model, '') <> ''
		ORDER BY c.id
	`)
	if err != nil {
		slog.Warn("credential probe v2: query failed", "error", err)
		return
	}
	defer rows.Close()

	checked := 0
	healthy := 0
	warn := 0
	failed := 0
	skippedRecentSuccess := 0

	probeStart := time.Now()

	for rows.Next() {
		var s v2Snapshot
		var ciphertext []byte
		if err := rows.Scan(&s.ID, &s.Status, &s.LifecycleStatus, &s.ManualDisabled,
			&s.QuotaState, &s.ProviderEnabled, &s.ProviderManualDisabled,
			&s.BaseURL, &ciphertext, &s.DefaultProbeModel, &s.ProviderProtocol, &s.CatalogCode,
			&s.ProbeConsecutiveFailures, &s.ProviderID); err != nil {
			if dbrows.SkipOrFail("bg.CredentialProbeV2.cycleAll", err) {
				continue
			}
		}

		// 2026-11-28: 自适应协议消解（无模型上下文探针）。
		// credential_probe_v2 不针对具体模型，只能用声明的基协议。
		s.ProviderProtocol = resolveProbeProtocolWithoutModel(timeoutCtx, c.db, s.ProviderID, s.ProviderProtocol)

		// 2026-09-13 closeout (audit R5 / P5): a credential with fresh
		// successful REAL traffic and a currently-green health verdict does
		// not need the hourly synthetic probe — the traffic IS the probe.
		// Skipping it removes the largest healthy-fleet probe cost without
		// touching failure detection: any failure flips health_status away
		// from healthy/unknown (or last_probe_success false), and the row
		// becomes eligible again immediately. Fail-open by design: if
		// last_used_at is NULL the row is probed as before.
		if skipProbeOnRecentTrafficSuccess(timeoutCtx, c.db, s.ID) {
			skippedRecentSuccess++
			continue
		}

		// Decrypt API key (same pattern as credential_cycler.go)
		apiKey, decErr := decryptCiphertext(ciphertext, c.keyring, c.encKey)
		if decErr != nil {
			slog.Warn("credential probe v2: decrypt failed (will mark credential unreachable)",
				"credential_id", s.ID,
				"error", decErr,
			)
			recoverAt := time.Now().Add(5 * time.Minute)
			// #5 (R28): decrypt failure is also a stale-evidence-prone failure
			// write — stamp EvidenceAt so the optimistic gate in writeHealth
			// applies to it as well.
			c.writeHealth(timeoutCtx, s.ID, probeResult{
				HealthStatus:          "unreachable",
				HealthError:           "decrypt failed",
				HealthSource:          "probe",
				AvailabilityState:     "unreachable",
				AvailabilityRecoverAt: &recoverAt,
				StateReasonCode:       "decrypt_failed",
				EvidenceAt:            time.Now(),
			})
			failed++
			continue
		}
		s.APIKey = apiKey

		// #5 (R28, 2026-09-14): per-row evidence timestamp — the failure
		// verdict produced below is only trusted by writeHealth while nobody
		// touched the row's state after this instant.
		rowT0 := time.Now()
		// Verify the probe model is still routable
		var supportsResponses *bool
		ok, errMsg := c.probeCredentialWithCapability(timeoutCtx, s, &supportsResponses)
		checked++

		var pr probeResult
		if ok {
			pr = probeResult{
				HealthStatus:      "healthy",
				HealthLatencyMs:   int(time.Since(probeStart).Milliseconds()),
				HealthSource:      "probe",
				AvailabilityState: "ready",
				QuotaState:        "ok", // 探测成功时主动清除 periodic_exhausted
			}
			healthy++
		} else {
			pr = classifyProbeFailure(errMsg)
			// 2026-09-13 closeout (P2): probe-level auth failures carry an
			// exponential recover_at (15m→24h cap) instead of NULL. The old
			// NULL let the 30s recovery tick flip auth_failed straight back
			// to ready, so a permanently-revoked key oscillated
			// ready→auth_failed→ready every hour with one wasted vendor
			// request per cycle. With the ladder the tick only releases the
			// credential when the backoff expires; a success resets the
			// counter (writeHealth).
			if pr.AvailabilityState == "auth_failed" {
				prRecoverAt := authProbeBackoffRecoverAt(s.ProbeConsecutiveFailures + 1)
				pr.AvailabilityRecoverAt = &prRecoverAt
			}
			pr.HealthLatencyMs = int(time.Since(probeStart).Milliseconds())
			failed++
			if pr.HealthStatus == "warning" {
				warn++
			}
			if failed == 1 || failed%5 == 0 {
				slog.Warn("credential probe v2: probe failed (will write health/availability state)",
					"credential_id", s.ID,
					"health_status", pr.HealthStatus,
					"availability_state", pr.AvailabilityState,
					"error", truncateBody([]byte(errMsg)),
					"failed_so_far", failed,
				)
			}
		}
		pr.HealthProbeModel = s.DefaultProbeModel
		pr.EvidenceAt = rowT0 // #5 (R28): optimistic-concurrency evidence stamp
		pr.SupportsResponses = supportsResponses
		c.writeHealth(timeoutCtx, s.ID, pr)

		// 2026-08-26 quota-recovery-notify fix: after writeHealth has flipped
		// the credential back to ready, notify the dispatcher so the
		// per-credential candidate cache invalidates immediately and the
		// next chat request re-plans with the recovered binding visible
		// (instead of waiting for the candCache TTL or the next 5-min
		// PeriodicQuotaProbe tick). nil hook → silent, routing layer falls
		// back to its TTL. We deliberately reuse the existing
		// AvailabilityState=="ready" check rather than threading a new flag
		// from writeHealth — the dispatcher only cares about "the credential
		// flipped back to routable", and writeHealth is the single writer
		// of availability_state (the routing layer already trusts its
		// verdict).
		if ok && pr.AvailabilityState == "ready" && c.onQuotaRecovered != nil {
			c.onQuotaRecovered(s.ID, "cycle_all")
		}

		// P3: balance probe for supported vendors (only when healthy).
		// Migration 721 (2026-09-18): the WHERE skips rows hand-calibrated
		// by an operator within the last 24h (balance_source='manual') so
		// the hourly automatic probe cannot silently overwrite a manual
		// balance correction. The predicate is the shared
		// ManualBalanceProtectionPredicate (balance_manual_protection.go),
		// also used by the floor guard's candidate SELECT — one constant, no
		// manual syncing.
		if pr.AvailabilityState == "ready" {
			if balUSD, ok := c.probeBalance(timeoutCtx, s); ok {
				if _, err := c.db.Exec(timeoutCtx,
					`UPDATE credentials
					 SET balance_usd = $1,
					     balance_source = 'api',
					     balance_last_checked_at = NOW(),
					     balance_error = NULL
					 WHERE id = $2
					   AND `+ManualBalanceProtectionPredicate,
					balUSD, s.ID,
				); err != nil {
					slog.Warn("credential probe v2: balance_usd write failed",
						"credential_id", s.ID, "error", err)
				} else {
					slog.Debug("credential probe v2: balance_usd updated",
						"credential_id", s.ID, "balance_usd", balUSD)
				}
			} else {
				// R42: same failure stamp as the floor guard — a broken
				// vendor balance endpoint must be visible without waiting
				// for an operator to click ⟳. checked_at is deliberately
				// NOT bumped (hourly cycle cadence unchanged, #12a fail-open)
				// and manual rows are protected by the guard predicate.
				slog.Warn("credential probe v2: balance probe failed",
					"credential_id", s.ID)
				if _, uerr := c.db.Exec(timeoutCtx,
					`UPDATE credentials
					 SET balance_error = $1
					 WHERE id = $2
					   AND `+ManualBalanceProtectionPredicate,
					balanceProbeFailStamp(), s.ID,
				); uerr != nil {
					slog.Warn("credential probe v2: balance_error stamp write failed",
						"credential_id", s.ID, "error", uerr)
				}
			}
		}

		// P2: fast reprobe after unreachable. Route through the
		// deduplicating submitter so cycle scans share the same pending mark and
		// lifecycle handling as quota-triggered probes.
		//
		// 2026-09-13 audit round F2: auth_failed is deliberately NOT fast-
		// reprobed. A 401/403 now carries the exponential ladder in
		// availability_recover_at (15m→24h); a follow-up probe 5 minutes
		// later would burn a vendor request and defeat the decay. unreachable
		// (5min ladder, plausibly transient) keeps the fast reprobe.
		if pr.AvailabilityState == "unreachable" {
			c.SubmitFastProbe(s.ID)
		}

	}
	// R66: 待检批被截断 = 少探若干 credential，而 cycle complete 会带着
	// 偏小的 checked 数照常打出，把「没探到」伪装成「探过且健康」。
	if err := dbrows.Err(rows); err != nil {
		slog.Warn("credential probe v2: row iteration aborted; credential batch truncated",
			"error", err, "checked", checked)
	}

	slog.Info("credential probe v2: cycle complete",
		"checked", checked,
		"healthy", healthy,
		"warning", warn,
		"failed", failed,
		"skipped_recent_success", skippedRecentSuccess,
	)
}

// probeSkipRecentSuccessEnv toggles the P5 recent-success skip in cycleAll.
// Default ON ("成功后不要重复探测"); set to false/0/off to restore the
// probe-every-active-credential-hourly behaviour.
const probeSkipRecentSuccessEnv = "LLM_GATEWAY_PROBE_SKIP_RECENT_SUCCESS"

func probeSkipRecentSuccessEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(probeSkipRecentSuccessEnv)))
	return v == "" || v == "1" || v == "true" || v == "yes" || v == "on"
}

// skipProbeOnRecentTrafficSuccess reports whether a credential's own recent
// request success already proves it healthy, making the synthetic probe
// redundant this cycle (probe-recovery closeout P5, 2026-09-13).
//
// Evidence bar (ANY holds, else the probe runs):
//   - a successful request within the last 30 minutes (last_used_at — the
//     dispatch path stamps it on every routed request), health_status
//     healthy/unknown, and the previous probe did not fail; OR
//   - 2026-09-20 probe-volume policy (INV-5): the credential is healthy, its
//     last probe succeeded, and it has NO candidate failure in the last 24h.
//     Idle-but-healthy credentials no longer get the hourly synthetic probe —
//     normal state has no scheduled probing; errors flip health_status (or
//     log a failure) and make the row eligible again.
//
// DB errors fail OPEN (probe runs) — this is a cost optimization, not a gate.
func skipProbeOnRecentTrafficSuccess(ctx context.Context, db *pgxpool.Pool, credID int) bool {
	if !probeSkipRecentSuccessEnabled() {
		return false
	}
	var ok bool
	err := db.QueryRow(ctx, `
		SELECT (
		    COALESCE(c.last_used_at, to_timestamp(0)) > now() - INTERVAL '30 minutes'
		    AND c.health_status IN ('healthy', 'unknown')
		    AND COALESCE(c.last_probe_success, TRUE)
		) OR (
		    c.health_status = 'healthy'
		    AND COALESCE(c.last_probe_success, FALSE)
		    AND NOT `+credentialFailureEvidenceSQL("c.id", probeFailureEvidenceWindowSQL)+`
		)
		FROM credentials c WHERE c.id = $1
	`, credID).Scan(&ok)
	if err != nil {
		return false
	}
	return ok
}

type probeResult struct {
	HealthStatus          string
	HealthError           string
	HealthLatencyMs       int
	HealthProbeModel      string
	HealthSource          string
	AvailabilityState     string
	AvailabilityRecoverAt *time.Time
	QuotaState            string
	StateReasonCode       string
	// BindingOnly means the probe reached and authenticated the credential,
	// but its selected model is not callable. Only that credential-model
	// node may be removed from routing; sibling models must remain
	// unaffected. 2026-08-26 self-check audit (apigpt / gpt-5.6-terra):
	// distinguishes per-binding model failures from credential-wide
	// failures so writeHealth only acts on the targeted (cmb) row.
	BindingOnly bool
	// ObservationOnly is an inconclusive generation probe, not evidence that
	// the credential or any binding should be removed or restored.
	ObservationOnly bool
	// EvidenceAt is the probe-START timestamp backing this verdict (#5, R28
	// 2026-09-14, optimistic concurrency gate). A failure verdict is only
	// evidence from the past: the probe's network I/O can take tens of
	// seconds, and a state write that lands during the flight (admin
	// reset-state, balance_floor guard pull, writer.go quota branch, …) is
	// FRESHER than the probe's conclusion. writeHealth therefore trusts a
	// failure write only while state_updated_at < EvidenceAt. Success
	// verdicts bypass the gate unconditionally — same semantics as the
	// hard-quota OR-bypass: a live 2xx is the freshest evidence there is.
	// Zero value disables the gate (fail-open) for callers that don't set it.
	EvidenceAt time.Time

	// F04 (V3 持久化协议能力, 2026-09-30): durable protocol-capability
	// verdict observed by THIS probe for pr.HealthProbeModel. Tri-state
	// pointer, not bool:
	//
	//   nil  → no capability evidence in this probe (the overwhelming
	//          majority: chat/availability probes say nothing about
	//          Responses support). Write nothing.
	//   &false → provider returned an explicit "Responses API unsupported"
	//          verdict (providercap.ResponsesUnsupportedError matched) —
	//          persist the durable negative verdict.
	//   &true → this probe's Responses attempt SUCCEEDED — persist the
	//          positive verdict so a prior mislabel self-heals (F04 §3.4).
	//
	// Pointer shape mirrors NodeCapabilities.SupportsResponses: absent must
	// never be conflated with an explicit "unsupported".
	SupportsResponses *bool
}

// loadBoundRawModels returns distinct available raw models bound to a
// credential. A probe-time lookup failure is non-fatal: callers retain the
// default probe model.
func (c *CredentialProbeV2) loadBoundRawModels(ctx context.Context, credID int) []string {
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	rows, err := c.db.Query(queryCtx, `
		SELECT DISTINCT pm.raw_model_name
		FROM credential_model_bindings cmb
		JOIN provider_models pm ON pm.id = cmb.provider_model_id
		WHERE cmb.credential_id = $1
		  AND COALESCE(cmb.available, TRUE) = TRUE
		  AND COALESCE(pm.available, TRUE) = TRUE
		  AND pm.raw_model_name <> ''
	`, credID)
	if err != nil {
		slog.Warn("credential probe v2: loadBoundRawModels query failed",
			"credential_id", credID, "error", err)
		return nil
	}
	defer rows.Close()

	models := make([]string, 0)
	for rows.Next() {
		var model string
		if err := rows.Scan(&model); err != nil {
			slog.Warn("credential probe v2: loadBoundRawModels scan failed",
				"credential_id", credID, "error", err)
			return nil
		}
		models = append(models, model)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("credential probe v2: loadBoundRawModels rows failed",
			"credential_id", credID, "error", err)
		return nil
	}
	return models
}

// uniqueStringSet merges any number of string slices, dedupes, and drops
// empties. Order is preserved by first-seen.
func uniqueStringSet(values ...[]string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, group := range values {
		for _, value := range group {
			if value == "" {
				continue
			}
			if _, ok := seen[value]; ok {
				continue
			}
			seen[value] = struct{}{}
			out = append(out, value)
		}
	}
	return out
}

// probeCredentialWithCapability runs the 2-step probe (GET /v1/models + mini
// chat "hi") and reports any Responses capability evidence for this call.
//
// 2026-06-29 audit: a single failed probe must not declare a credential
// dead. Each step is wrapped in a short-jitter retry loop (0s/2s/5s, see
// internal/probeutil.ProbeRetryDelays) that only retries on transient
// conditions (network errors, 5xx, 408/425/429). 401/403/404/400/422/402
// fail fast because retrying them is pointless and risks masking real
// configuration errors.
// probeCredentialWithCapability returns capability evidence through
// capabilityOut so concurrent probes on the same CredentialProbeV2 cannot
// overwrite or consume each other's verdicts. A nil output means this probe
// observed no Responses capability evidence.
func (c *CredentialProbeV2) probeCredentialWithCapability(ctx context.Context, s v2Snapshot, capabilityOut **bool) (bool, string) {
	if capabilityOut != nil {
		*capabilityOut = nil
	}
	recordCapability := func(supported bool) {
		if capabilityOut == nil {
			return
		}
		verdict := supported
		*capabilityOut = &verdict
	}
	if s.BaseURL == "" {
		return false, "empty base URL"
	}
	ctx = withPlatformProbeProvider(ctx, s.ProviderID)

	httpClient := &http.Client{Timeout: 30 * time.Second}
	// R61 S2-F4 续（2026-09-24）：读面归一——availability_state 的裁决者
	// 不允许裸读 providers.protocol 原值，legacy 别名行会走错探针形态
	// （vapeur 事故类）。probeDescriptorFor 内部先 NormalizeProviderProtocol。
	desc := probeDescriptorFor(s.ProviderProtocol)

	// Step 1: GET /v1/models (skip for anthropic-messages — no /models endpoint)
	if desc.SupportsModelsEndpoint {
		modelsURLs := providercap.ModelsURLCandidates(s.BaseURL, nil, desc)
		if len(modelsURLs) == 0 {
			return true, "" // manifest-only, skip
		}
		// Outer loop: short-jitter retries.
		// Inner loop: walk the candidate URLs (e.g. base/v1/models, base/models).
		// Per attempt we accept the first URL that returns 200. A non-retryable
		// status (401/403/404/400/422) on any URL short-circuits to a final
		// failure; all-URLs-5xx-or-network triggers the next retry.
		var lastErr string
		for _, delay := range probeutil.ProbeRetryDelays {
			if !probeutil.SleepWithCtx(ctx, delay) {
				return false, "ctx canceled during step1 retry: " + ctx.Err().Error()
			}
			step1OK := false
			nonRetryableHit := ""
			for _, u := range modelsURLs {
				req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
				if err != nil {
					continue
				}
				providercap.ApplyAuthHeaders(req, desc, s.APIKey)
				resp, err := platformProbeDo(ctx, httpClient, req, s.ID, s.DefaultProbeModel, "credential_probe_v2_models")
				if err != nil {
					// Network error — record and try next URL within this attempt.
					lastErr = fmt.Sprintf("models endpoint network error: %s", err.Error())
					continue
				}
				body, readErr := readCredentialProbeBody(resp.Body)
				//nolint:errcheck // best-effort close
				resp.Body.Close()
				if resp.StatusCode == 200 {
					step1OK = true
					break
				}
				detail := errorsx.SanitizeErrorText(body, credentialProbeBodyLimit)
				if readErr != nil {
					detail = []byte("response body unavailable: " + readErr.Error())
				}
				if !probeutil.IsProbeRetryableStatus(resp.StatusCode) {
					nonRetryableHit = fmt.Sprintf("status %d: %s", resp.StatusCode, detail)
					break
				}
				lastErr = fmt.Sprintf("status %d: %s", resp.StatusCode, detail)
			}
			if step1OK {
				lastErr = ""
				break
			}
			if nonRetryableHit != "" {
				// nonRetryableHit already carries "status <code>: <body>",
				// so no need to re-list the status codes in the prefix.
				return false, nonRetryableHit
			}
		}
		if lastErr != "" {
			return false, fmt.Sprintf("models endpoint unreachable (after %d attempts): %s",
				len(probeutil.ProbeRetryDelays), lastErr)
		}
	}

	// Step 2: mini chat completion with "hi" — protocol-aware.
	// For anthropic-messages providers (e.g. minimax /anthropic) the openai
	// chat URL 404s, so we hit /v1/messages instead with x-api-key.
	// 2026-09-28 vapeur 轮：openai-responses 供应商改发 responses 原生
	// {"input","max_output_tokens"} 形态——此前把 chat 体 POST 到
	// /responses URL，任何合规 Responses API 都回 400 "Unsupported
	// parameter: 'messages'"（实测），凭据级健康判定从此被污染。responses
	// 被上游判「不支持 Responses API」（聚合中转按模型族分级，实测 claude
	// 400 / qwen 502）时降级一发 chat 探针——该凭据经 chat 仍可用。
	// 2026-11-09（minimax 套餐恢复感知轮 F-A）：runChat 按模型参数化 ——
	// 主探针模型失败后的回退梯（probeChatFallbackModels）需要对**备选绑定
	// 模型**复用同一套协议感知的探测形态，不能只认 DefaultProbeModel。
	runChatModel := func(model string) (bool, string) {
		if desc.ChatProbeEndpoint == upstreamurl.EpMessages {
			msgURL := providercap.ProbeEndpointURL(s.BaseURL, desc)
			if blocked, reason := providercap.EgressBlocked(msgURL); blocked {
				providercap.WarnBlocked("probe_v2.chat", msgURL, reason)
				return false, "egress blocked: " + reason
			}
			return c.miniAnthropic(ctx, httpClient, s.APIKey, model, msgURL, providercap.ProbePingMaxTokens, s.ID)
		}
		probeURL := providercap.ProbeEndpointURL(s.BaseURL, desc)
		if blocked, reason := providercap.EgressBlocked(probeURL); blocked {
			providercap.WarnBlocked("probe_v2.chat", probeURL, reason)
			return false, "egress blocked: " + reason
		}
		// 2026-11-02（模态权威源轮）：**探针模型是 embedding 时不能发 chat
		// 形态** —— 上游必然 400（Ollama 实测 "does not support chat"）⇒
		// classifyProbeFailure 的 default 分支 ⇒ 整凭据 unreachable ⇒ 该凭据
		// 上所有模型 503。⇒ 探针形态按权威模态选（models_canonical.modality）。
		//
		// ★ 只有 chat 端点的 provider 走这一支：messages / responses 协议
		//   本身与模态无关（上游按协议分发），保持既有口径。
		if desc.ChatProbeEndpoint == upstreamurl.EpChatCompletions {
			modality := c.probeModelModality(ctx, s.ID, model)
			if credentialProbeUsesEmbeddings(model, modality, s.ProviderProtocol) {
				embURL := upstreamurl.EmbeddingsURL(strings.TrimRight(s.BaseURL, "/"))
				if blocked, reason := providercap.EgressBlocked(embURL); blocked {
					providercap.WarnBlocked("probe_v2.embeddings", embURL, reason)
					return false, "egress blocked: " + reason
				}
				return c.miniEmbedding(ctx, httpClient, s.APIKey, model, embURL, s.ID)
			}
		}
		if desc.ChatProbeEndpoint == upstreamurl.EpResponses {
			ok, errMsg, respStatus, _ := c.miniResponses(ctx, httpClient, s.APIKey, model, probeURL, s.ID)
			if ok {
				// F04 §3.4 reverse recovery: this probe's Responses attempt
				// succeeded, so any prior "unsupported" verdict for this node
				// is stale and must be flipped back. Without this a single
				// mislabel blocks every Responses request for a full TTL.
				recordCapability(true)
				return true, ""
			}
			// Classification needs the complete bounded diagnostic; the display
			// preview may end before the relay's capability verdict.
			if providercap.ResponsesUnsupportedError(respStatus, errMsg) {
				// F04: durable negative verdict. The cooldown this failure
				// causes expires on its own schedule; the capability does not.
				recordCapability(false)
				chatURL := upstreamurl.Build(strings.TrimRight(s.BaseURL, "/"), upstreamurl.EpChatCompletions)
				if blocked, reason := providercap.EgressBlocked(chatURL); blocked {
					providercap.WarnBlocked("probe_v2.chat", chatURL, reason)
					// 保留原 responses 失败上下文：降级被跳过只作附注，不覆盖归因。
					return false, errMsg + "; chat fallback skipped (egress blocked: " + reason + ")"
				}
				chatOK, chatErr := c.miniChat(ctx, httpClient, s.APIKey, model, chatURL, providercap.ProbePingMaxTokens, s.ID)
				if chatOK {
					return true, ""
				}
				// Keep legs separate: even a trailing native-body keyword can
				// contaminate quota/key/model classification of the final Chat.
				// Bound the log independently of the complete classification text.
				slog.Info("credential probe v2: Responses unsupported before failed Chat fallback",
					"responses_status", respStatus, "responses_error", truncateBody([]byte(errMsg)))
				return false, chatErr
			}
			return ok, errMsg
		}
		return c.miniChat(ctx, httpClient, s.APIKey, model, probeURL, providercap.ProbePingMaxTokens, s.ID)
	}

	runChat := func() (bool, string) {
		return runChatModel(s.DefaultProbeModel)
	}

	var (
		errMsg  string
		lastErr string
	)
	for _, delay := range probeutil.ProbeRetryDelays {
		if !probeutil.SleepWithCtx(ctx, delay) {
			return false, "ctx canceled during step2 retry: " + ctx.Err().Error()
		}
		ok, e := runChat()
		if ok {
			return true, ""
		}
		errMsg = e
		lastErr = e
		// Network / 5xx / 408 / 425 / 429 → retry next loop.
		// Anything else (400, 401, 402, 403, 404, 422) → fail fast.
		if !shouldRetryChatErrMsg(errMsg) {
			// 2026-11-09（minimax 套餐恢复感知轮 F-A）：探测模型专属失败 ⇒
			// 回退梯。211 实证事故（2026-11-07~11-08）：cred 41/42 的
			// default_probe_model=minimax-m3 **不在该账号 Token Plan 覆盖内**，
			// 每次探测吃 429-2056「请升级 Token Plan 套餐或购买积分」（402
			// 余额同理）⇒ 凭据每小时探测永远失败、凭据级挂起整天，而套餐
			// 覆盖模型（MiniMax-M3.1-Flash 等）实测一直在承接真实流量。⇒
			// 配额族失败时对**套餐覆盖的备选绑定模型**各试一发：任一成功 ⇒
			// 走既有成功路径翻 ok/ready（完整恢复链自动接管）；全部失败 ⇒
			// 保留主失败归因原文（回退失败只在日志里，不污染分类）。
			if credentialProbeModelFallbackTrigger(errMsg) {
				if ok := c.probeChatFallbackModels(ctx, s, runChatModel, errMsg); ok {
					return true, ""
				}
			}
			return false, errMsg
		}
	}
	return false, fmt.Sprintf("chat unreachable (after %d attempts): %s",
		len(probeutil.ProbeRetryDelays), lastErr)
}

// credentialProbeModelFallbackTrigger reports whether a failed credential-level
// probe should try alternate bound models before concluding failure.
//
// Trigger set = 探测模型专属的配额族失败（isProbeQuotaFailure 覆盖 402 /
// 429-配额 / 403-余额形态）。这些失败指向**这个探针模型**在**这个账号的
// 计划覆盖/余额**出了问题，同凭据下的兄弟模型可能完全可用 —— 与 401/403
// 鉴权失败（key 级，换模型没用）和 5xx（上游整体故障）形成对照。
//
// 2026-11-09（minimax 套餐恢复感知轮 F-A）。
func credentialProbeModelFallbackTrigger(errMsg string) bool {
	return isProbeQuotaFailure(errMsg)
}

// probeChatFallbackModels retries the credential-level probe against alternate
// chat-capable bound models (probe-model fallback ladder). At most
// probeFallbackModelLimit candidates, one attempt each — bounded cost for the
// hourly BalanceQuotaProbe tick. Candidates prefer models with direct-probe
// success evidence (node_probe_state.last_direct_ok) so a plan-covered working
// model is tried before unverified ones.
//
// 2026-11-09（minimax 套餐恢复感知轮 F-A）。
func (c *CredentialProbeV2) probeChatFallbackModels(
	ctx context.Context,
	s v2Snapshot,
	runChatModel func(string) (bool, string),
	primaryErr string,
) bool {
	if c == nil {
		return false
	}
	loader := c.chatFallbackModelsFn
	if loader == nil {
		if c.db == nil {
			return false
		}
		loader = c.loadChatFallbackProbeModels
	}
	candidates := loader(ctx, s.ID, s.DefaultProbeModel, probeFallbackModelLimit)
	for _, model := range candidates {
		ok, fbErr := runChatModel(model)
		if ok {
			slog.Info("credential probe v2: primary probe model quota-failed but fallback model recovered the probe",
				"credential_id", s.ID,
				"primary_model", s.DefaultProbeModel,
				"fallback_model", model,
				"primary_error", truncateBody([]byte(primaryErr)))
			return true
		}
		slog.Info("credential probe v2: fallback probe model also failed",
			"credential_id", s.ID,
			"fallback_model", model,
			"error", truncateBody([]byte(fbErr)))
	}
	return false
}

// loadChatFallbackProbeModels returns up to `limit` alternate chat-capable
// bound models for a credential, excluding `exclude`. Stable order:
// direct-probe-success models first, then alphabetical — repeated probes pick
// the same candidates. Embedding/audio-modality models are excluded (their
// probe shape differs and they cannot arbitrate a chat quota verdict).
func (c *CredentialProbeV2) loadChatFallbackProbeModels(ctx context.Context, credID int, exclude string, limit int) []string {
	if c == nil || c.db == nil || limit <= 0 {
		return nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rows, err := c.db.Query(queryCtx, `
		SELECT pm.raw_model_name
		FROM credential_model_bindings cmb
		JOIN provider_models pm ON pm.id = cmb.provider_model_id
		LEFT JOIN models_canonical mc ON mc.id = pm.canonical_id
		LEFT JOIN node_probe_state nps
		  ON nps.credential_id = cmb.credential_id
		 AND nps.raw_model_name = pm.raw_model_name
		WHERE cmb.credential_id = $1
		  AND COALESCE(cmb.available, TRUE) = TRUE
		  AND COALESCE(pm.available, TRUE) = TRUE
		  AND pm.raw_model_name <> ''
		  AND pm.raw_model_name <> $2
		  AND COALESCE(mc.modality, 'text') NOT IN ('embedding', 'audio')
		ORDER BY COALESCE(nps.last_direct_ok, FALSE) DESC, pm.raw_model_name
		LIMIT $3
	`, credID, exclude, limit)
	if err != nil {
		slog.Warn("credential probe v2: loadChatFallbackProbeModels query failed",
			"credential_id", credID, "error", err)
		return nil
	}
	defer rows.Close()
	models := make([]string, 0, limit)
	for rows.Next() {
		var model string
		if err := rows.Scan(&model); err != nil {
			return nil
		}
		models = append(models, model)
	}
	if err := rows.Err(); err != nil {
		return nil
	}
	return models
}

// shouldRetryChatErrMsg inspects the errMsg produced by miniChat / miniAnthropic
// and returns true when the underlying failure is transient (network error,
// 5xx, 408, 425, 429). Clear business failures (400/401/402/403/404/422)
// return false so the loop fails fast.
//
// miniChat / miniAnthropic do not return a structured status, so we sniff
// the errMsg. Recognised shapes:
//
//	"chat status 503: ..."  → status 503 → retryable
//	"401/403: ..."         → not retryable
//	"chat unreachable: ..." → network error → retryable
//	"messages status 429: ..." → retryable
//	"endpoint_id_required: ..." → not retryable (config issue)
func shouldRetryChatErrMsg(errMsg string) bool {
	if errMsg == "" {
		// Empty error after a failed chat is unusual; treat as retryable
		// rather than silently declaring success.
		return true
	}
	if strings.HasPrefix(errMsg, "401/403:") ||
		strings.HasPrefix(errMsg, "402 ") ||
		strings.HasPrefix(errMsg, "402:") ||
		strings.Contains(errMsg, "endpoint_id_required") {
		return false
	}
	// Look for "status NNN:" and run through the classifier.
	if code, ok := extractStatusCode(errMsg); ok {
		if code == 429 && errorsx.IsQuotaExhaustion(errorsx.ClassifyErrorWithBody(code, []byte(errMsg))) {
			return false
		}
		return probeutil.IsProbeRetryableStatus(code)
	}
	// No status code visible — assume network/transport level error
	// (chat unreachable, build request, etc.). Always retryable so long
	// as the context is still alive (the loop checks ctx itself).
	return true
}

// extractStatusCode pulls the first "<word> status NNN:" or "status NNN:"
// pattern from a probe errMsg. Returns (code, true) on success.
//
// Recognised shapes produced by miniChat / miniAnthropic:
//
//	"chat status 503: ..."      → 503
//	"messages status 429: ..."  → 429
//	"status 500: ..."           → 500  (defensive; not currently emitted)
func extractStatusCode(s string) (int, bool) {
	const statusWord = "status "
	for _, prefix := range []string{"chat ", "messages ", statusWord} {
		idx := strings.Index(s, prefix)
		if idx < 0 {
			continue
		}
		rest := s[idx+len(prefix):]
		// Parse 3+ digits.
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end < 3 {
			continue
		}
		var code int
		for i := 0; i < end; i++ {
			code = code*10 + int(rest[i]-'0')
		}
		return code, true
	}
	return 0, false
}

// miniEmbedding sends a single-shot /v1/embeddings request with the
// embeddings-native {"model","input"} shape.
//
// 2026-11-02（模态权威源轮）：凭据级探针此前**只有 chat 形态**——
// 对 embedding 探针模型（credentials.default_probe_model 指向 embedding
// 模型，或它为空而 fallbackProbeModel 取到字典序最小的绑定模型）发
// {"model","messages"} ⇒ 上游 400 ⇒ classifyProbeFailure 的 default 分支
// ⇒ HealthStatus/AvailabilityState="unreachable" + 5 分钟 recover ⇒
// **整凭据不可路由 ⇒ 该凭据上所有模型 503**（与 2026-11-02 事故同一族）。
//
// ⇒ 凭据探针也要能按模态选形态，否则一个 embedding-only 凭据会被自己的
// 探针判死。回包用 **embeddings 的 wire** 校验（credential_probe_response_validation.go
// 的 embeddings 臂——此前这条臂**没有任何调用方**）。
func (c *CredentialProbeV2) miniEmbedding(ctx context.Context, httpClient *http.Client, apiKey, model, embeddingsURL string, credIDs ...int) (bool, string) {
	bodyJSON, _ := json.Marshal(map[string]any{
		"model": model,
		"input": "ping",
	})
	req, err := http.NewRequestWithContext(ctx, "POST", embeddingsURL, bytes.NewReader(bodyJSON))
	if err != nil {
		return false, "build embeddings request: " + err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	credID := 0
	if len(credIDs) > 0 {
		credID = credIDs[0]
	}
	resp, err := platformProbeDo(ctx, httpClient, req, credID, model, "credential_probe_v2_embedding")
	if err != nil {
		return false, "embeddings unreachable: " + err.Error()
	}
	//nolint:errcheck // best-effort close
	defer resp.Body.Close()
	body, readErr := readCredentialProbeBody(resp.Body)
	if readErr != nil {
		return false, credentialProbeReadFailure("embeddings", resp.StatusCode, readErr)
	}
	if resp.StatusCode == 200 {
		if credentialProbeHasOutput("embeddings", body) {
			return true, ""
		}
		return false, "embeddings probe response invalid: assistant_output_missing"
	}
	if resp.StatusCode == 404 && probeutil.IsEndpointIDRequiredError(string(body)) {
		return false, fmt.Sprintf("%s: %s", probeutil.EndpointIDRequiredErrCode, truncateBody(body))
	}
	return false, credentialProbeHTTPFailure("embeddings", resp.StatusCode, body)
}

// credentialProbeUsesEmbeddings 决定凭据级探针 step2 是否改用 embeddings
// 形态（POST /embeddings + {"model","input"}）。
//
// 2026-11-02（模态权威源轮）：凭据探针此前**只有 chat 形态** ⇒ 对 embedding
// 探针模型必然 400 ⇒ classifyProbeFailure 的 default 分支 ⇒ 整凭据
// unreachable ⇒ 该凭据上所有模型 503（F27）。
//
// 口径：
//
//	· 只有 chat 端点的 provider 走这一支（messages / responses 协议本身
//	  与模态无关，上游按协议分发）；
//	· 模态取**权威源**（models_canonical.modality），零值时退回名推断
//	  （effectiveProbeModality）——探针形态永远有兜底。
func credentialProbeUsesEmbeddings(probeModel, modality, protocol string) bool {
	desc := probeDescriptorFor(protocol)
	if desc.ChatProbeEndpoint != upstreamurl.EpChatCompletions {
		return false
	}
	return effectiveProbeModality(probeModel, modality) == "embedding"
}

// probeModelModality 返回 (凭据, 模型) 的**权威**模态
// （models_canonical.modality）。
//
// 2026-11-02（模态权威源轮）：凭据级探针此前只会发 chat 形态 ⇒ embedding
// 探针模型必然 400 ⇒ 整凭据被判 unreachable（该凭据上所有模型 503）。
// 口径与直连腿（bg/node_probe.go 的 probeModalityFor）同源：
// **只认正向模态**（embedding / audio）；'text'/空 ⇒ 退回名推断
// （effectiveProbeModality），探针形态永远有兜底。
//
// 取不到（DB 不可用 / 没有行 / 没有 canonical 行）⇒ 返回 ""，由调用方按
// 名推断兜底，不会因为这一次查询失败就把形态判错。
func (c *CredentialProbeV2) probeModelModality(ctx context.Context, credID int, model string) string {
	if c == nil || c.db == nil || strings.TrimSpace(model) == "" {
		return ""
	}
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var modality string
	err := c.db.QueryRow(queryCtx, `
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

func (c *CredentialProbeV2) miniChat(ctx context.Context, httpClient *http.Client, apiKey, model, chatURL string, maxTokens int, credIDs ...int) (bool, string) {
	chatBody := map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": "hi"}},
		"max_tokens": maxTokens,
	}
	bodyJSON, _ := json.Marshal(chatBody)
	req, err := http.NewRequestWithContext(ctx, "POST", chatURL, bytes.NewReader(bodyJSON))
	if err != nil {
		return false, "build chat request: " + err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	credID := 0
	if len(credIDs) > 0 {
		credID = credIDs[0]
	}
	resp, err := platformProbeDo(ctx, httpClient, req, credID, model, "credential_probe_v2_chat")
	if err != nil {
		return false, "chat unreachable: " + err.Error()
	}
	//nolint:errcheck // best-effort close
	defer resp.Body.Close()
	body, readErr := readCredentialProbeBody(resp.Body)
	if readErr != nil {
		return false, credentialProbeReadFailure("chat", resp.StatusCode, readErr)
	}
	bodyStr := string(body)
	if resp.StatusCode == 200 {
		// liveness 叠加（2026-10-27 审计轮语义分家）：assistant 语义输出缺失
		// 时，chat 的 reasoning 有非空文本同样证明凭据背后的服务活着（本地
		// ollama thinking 模型在 32-token 探针载荷下 content 恒空）。
		// deliverability 语义归 credentialProbeHasOutput；本探针问的是 liveness。
		if credentialProbeHasOutput("chat", body) || credentialProbeHasLivenessEvidence("chat", body) {
			return true, ""
		}
		return false, "chat probe response invalid: assistant_output_missing"
	}
	if resp.StatusCode == 404 && probeutil.IsEndpointIDRequiredError(bodyStr) {
		// Volcano Ark and similar providers: this model needs an endpoint ID
		// (outbound_model_name) to be callable.  Use the canonical error code
		// so classifyProbeFailure can map it to a non-fatal state instead of
		// marking the credential unreachable and blocking all streaming.
		return false, fmt.Sprintf("%s: %s", probeutil.EndpointIDRequiredErrCode, truncateBody(body))
	}
	return false, credentialProbeHTTPFailure("chat", resp.StatusCode, body)
}

// miniResponses sends a single-shot /v1/responses request with the
// Responses-native {"input","max_output_tokens"} shape (2026-09-28).
// Used as the probe step 2 for openai-responses providers — posting a chat
// body to /responses 400s on any compliant endpoint ("Unsupported parameter:
// 'messages'", measured on vapeur).
//
// Returns (ok, errMsg, httpStatus, bodyPreview). ok=true on 2xx.
func (c *CredentialProbeV2) miniResponses(ctx context.Context, httpClient *http.Client, apiKey, model, responsesURL string, credIDs ...int) (bool, string, int, string) {
	body := map[string]any{
		"model":             model,
		"input":             "ping",
		"max_output_tokens": providercap.ResponsesProbeMaxOutputTokens,
	}
	bodyJSON, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", responsesURL, bytes.NewReader(bodyJSON))
	if err != nil {
		return false, "build responses request: " + err.Error(), 0, ""
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	credID := 0
	if len(credIDs) > 0 {
		credID = credIDs[0]
	}
	resp, err := platformProbeDo(ctx, httpClient, req, credID, model, "credential_probe_v2_responses")
	if err != nil {
		return false, "responses unreachable: " + err.Error(), 0, ""
	}
	//nolint:errcheck // best-effort close
	defer resp.Body.Close()
	respBody, readErr := readCredentialProbeBody(resp.Body)
	if readErr != nil {
		return false, credentialProbeReadFailure("responses", resp.StatusCode, readErr), resp.StatusCode, ""
	}
	preview := truncateBody(respBody)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if credentialProbeHasOutput("responses", respBody) {
			return true, "", resp.StatusCode, preview
		}
		return false, "responses probe response invalid: assistant_output_missing", resp.StatusCode, preview
	}
	return false, credentialProbeHTTPFailure("responses", resp.StatusCode, respBody), resp.StatusCode, preview
}

func truncateBody(b []byte) string {
	// audit R8 P1: 401/403 error bodies often echo the very credential being
	// probed (Bearer token / sk- key). Redact before the text lands in
	// credentials.health_error, which admin UI renders verbatim; cut on
	// UTF-8 boundaries so CJK bodies stay valid UTF-8 for PostgreSQL.
	return string(errorsx.SanitizeErrorText([]byte(strings.TrimSpace(string(b))), 200))
}

// miniAnthropic sends a single-shot /v1/messages request with x-api-key +
// anthropic-version headers. Used as the probe step 2 for anthropic-messages
// providers (e.g. minimax /anthropic) which don't expose /v1/chat/completions.
//
// Returns (true, "") on 2xx; otherwise the upstream status + body preview.
func (c *CredentialProbeV2) miniAnthropic(ctx context.Context, httpClient *http.Client, apiKey, model, msgURL string, maxTokens int, credIDs ...int) (bool, string) {
	body := map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"messages":   []map[string]string{{"role": "user", "content": "hi"}},
	}
	bodyJSON, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", msgURL, bytes.NewReader(bodyJSON))
	if err != nil {
		return false, "build messages request: " + err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("x-api-key", apiKey)
	}
	req.Header.Set("anthropic-version", "2023-06-01")
	credID := 0
	if len(credIDs) > 0 {
		credID = credIDs[0]
	}
	resp, err := platformProbeDo(ctx, httpClient, req, credID, model, "credential_probe_v2_anthropic")
	if err != nil {
		return false, "messages unreachable: " + err.Error()
	}
	//nolint:errcheck // best-effort close
	defer resp.Body.Close()
	respBody, readErr := readCredentialProbeBody(resp.Body)
	if readErr != nil {
		return false, credentialProbeReadFailure("messages", resp.StatusCode, readErr)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if credentialProbeHasOutput("messages", respBody) {
			return true, ""
		}
		return false, "messages probe response invalid: assistant_output_missing"
	}
	return false, credentialProbeHTTPFailure("messages", resp.StatusCode, respBody)
}

// authProbeBackoffBase is the first-rung recovery delay for a probe-level
// auth failure (probe-recovery closeout P2, 2026-09-13). It matches the
// writer.go KindAuth cooldown so a probe 401/403 and a traffic 401/403 cool
// for the same initial window.
const authProbeBackoffBase = 15 * time.Minute

// authProbeBackoffCap bounds the auth probe ladder. A permanently revoked
// key is re-validated at most once per day at steady state — enough to
// notice a vendor-side unblock within a day, far below any abuse threshold.
const authProbeBackoffCap = 24 * time.Hour

// probeFallbackModelLimit bounds the probe-model fallback ladder (2026-11-09
// minimax 套餐恢复感知轮 F-A)：主探针模型配额族失败后最多再试这么多个备选
// 绑定模型（每个一发）。小时级 BalanceQuotaProbe tick 下这是有界的出网成本
// —— 只在配额族失败时触发，正常探测零额外请求。
const probeFallbackModelLimit = 3

// authProbeBackoffRecoverAt returns the availability_recover_at for the
// n-th consecutive failed auth probe: 15m, 30m, 1h, 2h, 4h, 8h, 16h, then
// capped at 24h. n must be >= 1 (callers pass counter+1). A successful
// probe or successful real traffic resets the counter (writeHealth /
// RestoreOnSuccess), returning the cadence to the first rung.
func authProbeBackoffRecoverAt(n int) time.Time {
	if n < 1 {
		n = 1
	}
	step := n - 1
	if step > 7 {
		step = 7
	}
	d := authProbeBackoffBase << uint(step)
	if d > authProbeBackoffCap || d <= 0 {
		d = authProbeBackoffCap
	}
	return time.Now().Add(d)
}

func classifyProbeFailure(errMsg string) probeResult {
	pr := probeResult{HealthSource: "probe"}
	status, legacyAuth := credentialProbeFailureStatus(errMsg)
	switch {
	case status >= 500 || credentialProbeInvalidResponse(errMsg):
		pr.HealthStatus = "warning"
		pr.HealthError = truncateBody([]byte(errMsg))
		pr.StateReasonCode = "probe_inconclusive"
		pr.ObservationOnly = true
	case (legacyAuth || status == 401 || status == 403) &&
		!isProbeQuotaFailure(errMsg) && !isPerModelChatFailure(errMsg):
		pr.HealthStatus = "unreachable"
		pr.AvailabilityState = "auth_failed"
		pr.HealthError = errMsg
		pr.StateReasonCode = "auth_error"
	case isProbeQuotaFailure(errMsg) || status == 402:
		pr.HealthStatus = "warning"
		pr.AvailabilityState = "suspended"
		pr.HealthError = errMsg
		kind := errorsx.ClassifyErrorWithBody(status, []byte(errMsg))
		pr.StateReasonCode = string(kind)
		switch kind {
		case errorsx.KindQuotaPeriodic:
			pr.QuotaState = "periodic_exhausted"
			recover := errorsx.NextQuotaReset(errMsg, time.Now())
			pr.AvailabilityRecoverAt = &recover
		case errorsx.KindQuotaPermanent:
			pr.QuotaState = "permanently_exhausted"
		default:
			pr.QuotaState = "balance_exhausted"
		}
	case status == 429:
		pr.HealthStatus = "warning"
		pr.AvailabilityState = "rate_limited"
		recover := time.Now().Add(60 * time.Second)
		pr.AvailabilityRecoverAt = &recover
		pr.HealthError = errMsg
		pr.StateReasonCode = "rate_limited"
	case strings.Contains(errMsg, probeutil.EndpointIDRequiredErrCode):
		// 404 InvalidEndpointOrModel — the credential itself is reachable and
		// authenticated, but the chosen default_probe_model needs an endpoint
		// ID (outbound_model_name) to be callable.  We mark health=warning so
		// admins see something is wrong, but availability_state stays "ready"
		// so routing for the OTHER models on this credential is NOT blocked.
		// BindingOnly=true tells writeHealth to flip ONLY the probe model
		// binding to unavailable — sibling bindings must stay routable
		// (apigpt / gpt-5.6-terra audit, 2026-08-26).
		pr.HealthStatus = "warning"
		pr.AvailabilityState = "ready"
		pr.HealthError = errMsg
		pr.StateReasonCode = probeutil.EndpointIDRequiredErrCode
		pr.BindingOnly = true
	case isPerModelChatFailure(errMsg):
		// 2026-08-26 self-check audit: a probe-model "model not found"
		// (404) or "model deprecated" (410) reported by the chat
		// endpoint is a per-binding failure, not a credential-wide one.
		// The credential may still serve sibling models under the same
		// apigpt account — the user's principle is "如果一个模型可用，
		// 默认应该所有模型均可用" and the corollary is "if only the
		// probe_model is broken, sibling models must remain routable".
		// Mark the binding unavailable and keep availability_state='ready'
		// so the routing layer still considers the credential (it just
		// won't pick the broken model until an operator updates
		// default_probe_model).
		//
		// Note: the same upstream message from the /v1/models endpoint
		// is *credential-scoped* — a 404 from /v1/models means the
		// provider refused to enumerate any models for this account
		// (auth/revocation/scope removal). isPerModelChatFailure
		// guards against that path by requiring the chat-level prefix.
		pr.HealthStatus = "warning"
		pr.AvailabilityState = "ready"
		pr.HealthError = errMsg
		pr.StateReasonCode = "model_binding_error"
		pr.BindingOnly = true
	case isProbeRequestRejection(errMsg):
		// 2026-11-02（模态权威源轮 / F27）：上游在**生成通道**上回了
		// 请求侧/绑定级 4xx（400/404/413/414/422）⇒ 证据指向**这条探针
		// 请求**（探针形态与该模型不匹配）或**这一对模型**，**不指向凭据**。
		//
		// ★ 此前这些码落 default 分支 ⇒ HealthStatus/AvailabilityState =
		//   "unreachable" + 5 分钟 recover ⇒ writeHealth 改**凭据级**状态 ⇒
		//   **整凭据不可路由 ⇒ 该凭据上所有模型对所有租户 503**（实测形态：
		//   embedding 探针模型被自己的 chat 探针打成 400）。
		//
		// ★ 处置口径与 2026-11-02 事故的裁决同族：上游 4xx 不进「节点/凭据
		//   不健康」阶梯。⇒ 只记观察，不改凭据状态、不翻绑定
		//   （ObservationOnly ⇒ writeHealth 只写观测行）。
		//
		// ★ 凭据级证据仍然优先：正文像 key 无效/吊销（probeKeyFailureRe）
		//   的走上面的鉴权分支——部分中转用 400 报「Incorrect API key」。
		pr.HealthStatus = "warning"
		pr.AvailabilityState = "ready"
		pr.HealthError = errMsg
		pr.StateReasonCode = "probe_request_rejected"
		pr.ObservationOnly = true
	default:
		pr.HealthStatus = "unreachable"
		pr.AvailabilityState = "unreachable"
		recover := time.Now().Add(5 * time.Minute)
		pr.AvailabilityRecoverAt = &recover
		pr.HealthError = errMsg
		pr.StateReasonCode = "network_error"
	}
	pr.HealthError = truncateBody([]byte(pr.HealthError))
	return pr
}

// Only parse our leading error envelope, never status-like numbers/prefixes in
// provider prose, request IDs or JSON. Legacy combined auth remains fail-closed.
// 2026-11-02（模态权威源轮）：生成通道增加 **embeddings** —— 凭据探针在
// 探针模型是 embedding 时改用 embeddings 形态（miniEmbedding）。
// ★ 它是**生成通道**（与 chat/messages/responses 同级）：「这个端点不收
//
//	这条探针」不构成凭据级证据。
//
// ★ /v1/models 通道（models endpoint）**不是**生成通道：provider 拒绝为
//
//	该账号枚举任何模型 = 凭据级（鉴权吊销 / scope 撤销）⇒ 前缀要求保留。
var generationProbeStatusRe = regexp.MustCompile(`^(?:(?:chat|messages|responses|embeddings) unreachable \(after [0-9]+ attempts\): )?(?:chat|messages|responses|embeddings) status ([0-9]{3}):`)
var credentialProbeStatusRe = regexp.MustCompile(`^(?:(?:chat|messages|responses|embeddings|models endpoint) unreachable \(after [0-9]+ attempts\): )?(?:(?:chat|messages|responses|embeddings) )?status ([0-9]{3}):`)
var credentialProbeLegacyStatusRe = regexp.MustCompile(`^(?:(?:chat|messages|responses|models endpoint) unreachable \(after [0-9]+ attempts\): )?([0-9]{3})(?: |:)`)

func credentialProbeFailureStatus(errMsg string) (int, bool) {
	unwrapped := errMsg
	if i := strings.Index(unwrapped, "): "); i >= 0 &&
		(strings.HasPrefix(unwrapped, "chat unreachable (after ") || strings.HasPrefix(unwrapped, "models endpoint unreachable (after ")) {
		unwrapped = unwrapped[i+3:]
	}
	if strings.HasPrefix(unwrapped, "401/403:") {
		return 0, true
	}
	for _, re := range []*regexp.Regexp{credentialProbeStatusRe, credentialProbeLegacyStatusRe} {
		if m := re.FindStringSubmatch(errMsg); m != nil {
			status, _ := strconv.Atoi(m[1])
			return status, false
		}
	}
	return 0, false
}

// probeKeyFailureRe prevents quota/model prose from exempting an explicit
// invalid/revoked key verdict. Unknown 403s retain the auth-failure default.
var probeKeyFailureRe = regexp.MustCompile(`(?i)(invalid[_ -]?(api[_ -]?)?key|(?:api[_ -]?)?key.{0,20}(?:invalid|revoked|expired|disabled|suspended)|(?:invalid|revoked|expired|disabled|suspended)[_ -]?(?:api[_ -]?)?key|invalid[_ -]?token|authentication[_ -]?(?:failed|error)|unauthorized)`)

func isProbeQuotaFailure(errMsg string) bool {
	status, legacyAuth := credentialProbeFailureStatus(errMsg)
	if legacyAuth || (status != 402 && status != 403 && status != 429) || probeKeyFailureRe.MatchString(errMsg) {
		return false
	}
	kind := errorsx.ClassifyErrorWithBody(status, []byte(errMsg))
	return kind == errorsx.KindQuotaPeriodic || kind == errorsx.KindQuotaPermanent ||
		kind == errorsx.KindQuotaBalance || kind == errorsx.KindQuota
}

// Require a model as the subject and an explicit model access/region verdict;
// account region restrictions and generic permission-denied are NOT binding-only.
var probeModelAccessFailureRe = regexp.MustCompile(`(?i)\b(?:this\s+model|model\s+['"\x60]?[a-z0-9._\-/:]+['"\x60]?)\s+(?:is\s+not\s+available\s+in\s+your\s+region|(?:is\s+)?not\s+available\s+in\s+your\s+region|access\s+(?:is\s+)?denied)|\b(?:do\s+not\s+have|don't\s+have|does\s+not\s+have)\s+(?:access|permission)\s+to\s+(?:this\s+model|(?:the\s+)?model\s+['"\x60]?[a-z0-9._\-/:]+)`)

// isPerModelChatFailure recognises model-scoped 403 access/region failures,
// 404 model-not-found and 410 Gone on generation endpoints only. 401, quota
// failures and ambiguous 403s retain credential-wide handling. The legacy
// combined 401/403 prefix cannot prove a 403 and is deliberately not exempted.
// endpoint_id_required has its own branch and pre-empts the 404 check above.
//
// The chat-level prefix requirement (`chat status 404` or
// `messages status 404`) keeps the same upstream message from the
// /v1/models endpoint (`models endpoint unreachable (...)`) on the
// credential-scoped path — a 404 from /v1/models means the provider
// refused to enumerate any models for this account (auth/revocation/
// scope removal) and must NOT be treated as a single-binding failure.
//
// 2026-10-11 晚（r1018 后续收口）：分类主信号从「厂商措辞」换成
// 「HTTP 状态码」。12272e57c 把 nvidia 的 EOL 措辞（"end of life" /
// "no longer available"）加进措辞表——那是把分类押在上游文案上，上游
// 一改措辞（或换一家措辞不同的厂商）分类就静默翻回凭据级 unreachable，
// probe 风暴复发。改为：410 Gone 本身就是标准化的「资源已永久移除」
// 信号，与正文措辞无关，直接归 binding 级；404 仍然歧义（探针路径写错
// 与模型下线在报文上同形），保留措辞信号作为门槛。
func isPerModelChatFailure(errMsg string) bool {
	switch chatProbeStatusCode(errMsg) {
	case 403:
		// 2026-11-14（suyun 轮）：new_api 的「无权访问 <组名> 分组」403 是
		// 单模型分组权限拒绝（211 cred 71 实证：opus-4-8 探针 403 连败把
		// 整凭据 auth_failed 退避 24h，同凭据 opus-5-5 探针 95 连胜健康）。
		// 词表单源在 errorsx.IsBindingGroupAccessDenied（与两个分类器共用），
		// 此处只加**通道门**（chatProbeStatusCode 已保证生成通道 403）。
		return !probeKeyFailureRe.MatchString(errMsg) && !isProbeQuotaFailure(errMsg) &&
			(probeModelAccessFailureRe.MatchString(errMsg) ||
				errorsx.IsBindingGroupAccessDenied([]byte(errMsg)))
	case 410:
		// chat/messages 通道上的 410 Gone：探针模型已被上游永久移除。
		// 状态码是标准信号，厂商换措辞不影响判定；/v1/models 通道的
		// 410 仍走凭据级（下方提取器只认 chat/messages 前缀）。
		return true
	case 404:
		// 404 有歧义：探针路径配置错与模型下线在报文上同形，保留
		// 措辞门槛（该清单现在只守 404，不再守 410）。
		_, namedModel := errorsx.ModelScopedRejection([]byte(errMsg))
		lower := strings.ToLower(errMsg)
		return namedModel || strings.Contains(lower, "model not found") ||
			strings.Contains(lower, "model has been deprecated") ||
			strings.Contains(lower, "end of life") ||
			strings.Contains(lower, "no longer available")
	}
	return false
}

// isProbeRequestRejection 识别「上游拒收这条探针请求」形态：状态码是
// 请求侧 4xx（400/413/414/422），且**只在生成通道上**
// （chat / messages / responses / embeddings 前缀）。
//
// ★ 为什么要求生成通道前缀：/v1/models 通道的同形报文是**凭据级**——
//
//	provider 拒绝为该账号枚举任何模型（鉴权吊销 / scope 撤销），必须走
//	凭据级分支（见 chatProbeStatusCode 的注释）。
//
// ★ 凭据级证据优先：正文像 key 无效/吊销的（部分中转用 400 报
//
//	"Incorrect API key provided"）不算请求侧拒绝。
//
// ★ embeddings 通道的 404 也归这里：这个端点不提供 embeddings，只说明
//
//	「这一对/这个端点不提供」，**不**说明该凭据的其它模型也不可用
//	⇒ 不得摘掉整凭据。★ chat 通道的裸 404 **不在**这里：既有裁决是
//	凭据级（端点路径错 ⇒ 该凭据上所有模型都探不通），行为不动。
func isProbeRequestRejection(errMsg string) bool {
	if probeKeyFailureRe.MatchString(errMsg) || probeAuthBodyRe.MatchString(errMsg) {
		return false
	}
	switch chatProbeStatusCode(errMsg) {
	case 400, 413, 414, 422:
		return true
	case 404:
		if m := probeChannelRe.FindStringSubmatch(errMsg); m != nil {
			return m[1] == "embeddings"
		}
		return false
	default:
		return false
	}
}

// probeAuthBodyRe 认出「凭据级证据」的正文措辞。
//
// ★ 为什么单开一条：部分中转用 **400** 报「Incorrect API key provided」
//
//	（OpenAI 的规范措辞），而仓内的 probeKeyFailureRe 只认
//	invalid/revoked/expired/disabled/suspended 族 ⇒ 「incorrect」那一支
//	漏掉。⇒ 400 + 这类正文必须仍然走**凭据级**分支（auth_failed），
//	不能因为状态码是 4xx 就当请求侧放过。
//
// ★ 只在本文件的这一个判据里使用（不改 probeKeyFailureRe）：把全局的
//
//	鉴权词表扩大会改变 403 的既有裁决（isPerModelChatFailure 依赖它），
//	那是另一条口径，不在本轮范围内。
var probeAuthBodyRe = regexp.MustCompile(`(?i)(incorrect|invalid|wrong)[_ -]?(api[_ -]?)?key|api[_ -]?key[_ -]?(is[_ -]?)?(incorrect|invalid|wrong)`)

// probeChannelRe 从报文里取生成通道名（chat / messages / responses /
// embeddings）。用于区分「同一状态码在不同通道上的语义不同」。
var probeChannelRe = regexp.MustCompile(`\b(chat|messages|responses|embeddings) status [0-9]{3}:`)

// chatProbeStatusCode extracts the HTTP status code embedded by this
// package's own probe callers ("chat unreachable (after 3 attempts):
// chat status 410: <body>" / "messages status 404: <body>"). The
// prefix is produced by fmt.Sprintf in this file, so it is a stable
// internal contract — unlike the vendor body text after it. Returns 0
// when no well-formed three-digit code is present (including the
// /v1/models channel's "models endpoint unreachable" prefix, which
// must stay credential-scoped).
func chatProbeStatusCode(errMsg string) int {
	if m := generationProbeStatusRe.FindStringSubmatch(errMsg); m != nil {
		code, _ := strconv.Atoi(m[1])
		return code
	}
	return 0
}

// Only an attributable legacy binding warning may be normalized. A failed
// model probe is not evidence to reset credential auth, quota or healthy state.
const bindingProbeCredentialHealthExpr = `CASE
    WHEN health_status = 'warning' AND health_source = 'probe'
      AND state_reason_code IN ('model_binding_error', 'endpoint_id_required')
      AND availability_state = 'ready' AND COALESCE(quota_state, 'ok') = 'ok'
    THEN 'unknown'
    ELSE health_status
END`

const bindingProbeCredentialSQL = `UPDATE credentials
SET health_status = ` + bindingProbeCredentialHealthExpr + `,
    health_error = CASE
        WHEN health_source = 'probe'
          AND state_reason_code IN ('model_binding_error', 'endpoint_id_required')
          AND availability_state = 'ready' AND COALESCE(quota_state, 'ok') = 'ok'
        THEN NULL ELSE health_error END,
    last_probe_at = NOW(),
    probe_consecutive_failures = COALESCE(probe_consecutive_failures, 0) + 1,
    last_probe_success = FALSE
WHERE id = $1
  AND COALESCE(manual_disabled, FALSE) = FALSE
  AND (lifecycle_status = 'active' OR
       (lifecycle_status = 'disabled' AND auto_disabled_at IS NOT NULL))
  AND ($2::timestamptz IS NULL OR COALESCE(state_updated_at, to_timestamp(0)) < $2)`

type bindingProbeExecer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func writeBindingProbeCredential(ctx context.Context, db bindingProbeExecer, credID int, evidenceAt *time.Time) (pgconn.CommandTag, error) {
	return db.Exec(ctx, bindingProbeCredentialSQL, credID, evidenceAt)
}

func (c *CredentialProbeV2) writeBindingProbeEvidence(ctx context.Context, db bindingProbeExecer, credID int, evidenceAt *time.Time, pr probeResult) (pgconn.CommandTag, error) {
	result, err := writeBindingProbeCredential(ctx, db, credID, evidenceAt)
	if err == nil && result.RowsAffected() > 0 {
		c.persistProbeCapability(ctx, credID, pr)
	}
	return result, err
}

// probePersistenceBudgetTimeout is the independent time budget for probe
// persistence (health writes and probe audits).
//
// A probe that exhausted its own deadline used to hand that expired context
// straight to the writer, so the health record it had just produced was
// dropped without a trace: the write failed with "context deadline exceeded"
// and only a warning was logged. Persistence therefore runs on its own
// budget. Only an explicit cancellation — the caller withdrawing the result
// it handed over — stops the write; a deadline that expires mid-write must
// not silently truncate the record.
const probePersistenceBudgetTimeout = 5 * time.Second

// probePersistenceBudget derives the independent persistence budget from ctx.
// The caller's deadline is dropped (it may already be exhausted), but the
// caller's cancellation is still honoured: a cancelled caller no longer owns
// the result, so it must not be written.
func probePersistenceBudget(ctx context.Context) (context.Context, context.CancelFunc) {
	budget, cancel := context.WithTimeout(context.WithoutCancel(ctx), probePersistenceBudgetTimeout)
	stop := context.AfterFunc(ctx, func() {
		// Deadline exhaustion is not a withdrawal — the record still matters.
		// Any other cause (explicit cancel, custom cancel cause) is.
		if !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			cancel()
		}
	})
	return budget, func() {
		stop()
		cancel()
	}
}

// writeHealth persists probe results with manual-disable guard.
// Even if the caller somehow passes a manual_disabled credential, the
// WHERE clause refuses to write.
func (c *CredentialProbeV2) writeHealth(ctx context.Context, credID int, pr probeResult) {
	// An explicit cancellation means the caller withdrew this result: do not
	// write state the caller no longer owns.
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	// The probe's own deadline may already be exhausted, but the health record
	// it just produced must still land: persistence runs on its own budget.
	execCtx, cancel := probePersistenceBudget(ctx)
	defer cancel()
	if pr.ObservationOnly {
		slog.Info("credential probe v2: inconclusive probe; preserving authoritative state",
			"credential_id", credID, "model", pr.HealthProbeModel, "detail", pr.HealthError)
		if c.db != nil {
			if _, err := writeCredentialProbeObservation(execCtx, c.db, credID); err != nil {
				slog.Warn("credential probe v2: observation bookkeeping failed", "credential_id", credID, "error", err)
			}
		}
		c.persistProbeCapability(execCtx, credID, pr)
		return
	}

	var recoverAt *time.Time
	if pr.AvailabilityRecoverAt != nil {
		recoverAt = pr.AvailabilityRecoverAt
	}
	var quotaState *string
	if pr.QuotaState != "" {
		quotaState = &pr.QuotaState
	}
	var stateReason *string
	if pr.StateReasonCode != "" {
		stateReason = &pr.StateReasonCode
	}
	// #5 (R28, 2026-09-14): nil evidence → optimistic gate skipped (fail-open
	// for any caller that doesn't stamp EvidenceAt).
	var evidenceAt *time.Time
	if !pr.EvidenceAt.IsZero() {
		evidenceAt = &pr.EvidenceAt
	}

	if pr.BindingOnly {
		// Do not enter either credential-wide UPDATE below (including the
		// hard-quota fallback). Keep model diagnostics in the binding reason.
		result, err := c.writeBindingProbeEvidence(execCtx, c.db, credID, evidenceAt, pr)
		if err != nil {
			slog.Warn("credential probe v2: binding probe bookkeeping failed", "credential_id", credID, "error", err)
			return
		}
		if result.RowsAffected() == 0 {
			return // manual/lifecycle/stale evidence guard rejected the probe
		}
		c.writeBindingUnavailable(execCtx, credID, pr)
		// Only the failed model is evidenced here; do not mark siblings healthy
		// while credential auth/quota may still be blocking them.
		if c.cache != nil && c.cache.Enabled() && pr.HealthProbeModel != "" {
			if err := c.cache.Set(execCtx, credID, pr.HealthProbeModel, modelAvailabilityFields(
				credID, pr.HealthProbeModel, "model_binding", false, pr.HealthStatus,
				0, 0, nil, pr.HealthSource)); err != nil {
				slog.Warn("credential probe v2: binding cache write failed", "credential_id", credID, "error", err)
			}
		}
		if c.stateManager != nil && pr.HealthProbeModel != "" {
			c.stateManager.UpdateFromProbe(execCtx, &credentialstate.State{
				CredentialID: credID, Model: pr.HealthProbeModel, Available: false,
				HealthStatus: pr.HealthStatus, LastUpdatedAt: time.Now(), LastError: pr.HealthError,
				Source: "probe_v2",
			})
		}
		return
	}

	result, err := c.db.Exec(execCtx, `
		UPDATE credentials
		SET health_status = $1,
		    health_error = $2,
		    health_checked_at = NOW(),
		    health_latency_ms = $3,
		    health_probe_model = $4,
		    health_source = $5,
		    availability_state = $6,
		    availability_recover_at = $7,
		    quota_state = COALESCE($8, quota_state),
		    -- Success and non-periodic quota clear a stale reset timestamp;
		    -- confirmed periodic quota stores its shared-classifier reset.
		    -- A probe without quota evidence preserves the existing reset.
		    quota_recover_at = CASE
		        WHEN COALESCE($8, quota_state) = 'ok' THEN NULL
		        WHEN $8 IN ('balance_exhausted', 'permanently_exhausted') THEN NULL
		        WHEN $8 = 'periodic_exhausted' AND $7::timestamptz IS NOT NULL THEN $7::timestamptz
		        ELSE quota_recover_at
		    END,
		    lifecycle_status = CASE
		        WHEN COALESCE($8, '') = 'ok'
		          AND lifecycle_status = 'disabled'
		          AND auto_disabled_at IS NOT NULL
		        THEN 'active'
		        ELSE lifecycle_status
		    END,
		    auto_enabled_at = CASE
		        WHEN COALESCE($8, '') = 'ok'
		          AND lifecycle_status = 'disabled'
		          AND auto_disabled_at IS NOT NULL
		        THEN NOW()
		        ELSE auto_enabled_at
		    END,
		    auto_enabled_reason = CASE
		        WHEN COALESCE($8, '') = 'ok'
		          AND lifecycle_status = 'disabled'
		          AND auto_disabled_at IS NOT NULL
		        THEN 'periodic_quota_probe_recovered'
		        ELSE auto_enabled_reason
		    END,
		    auto_disabled_at = CASE
		        WHEN COALESCE($8, '') = 'ok'
		          AND lifecycle_status = 'disabled'
		          AND auto_disabled_at IS NOT NULL
		        THEN NULL
		        ELSE auto_disabled_at
		    END,
		    auto_disabled_reason = CASE
		        WHEN COALESCE($8, '') = 'ok'
		          AND lifecycle_status = 'disabled'
		          AND auto_disabled_at IS NOT NULL
		        THEN NULL
		        ELSE auto_disabled_reason
		    END,
		    -- 2026-12-20（211 取证轮）：原因两列描述同一个事件，必须同生同灭。
		    -- 修前只写 code 不写 detail ⇒ 211 上 10 条硬配额行留下
		    -- 「code=auth_error/network_error、detail=[quota_permanent] …」的错位
		    -- （凭据 2/21/26/27/63/72/99034/99035），运维读到的是两个事件。
		    -- 所有权：行上已有配额事件（quota_state 非 ok 且本次探测没有配额结论）
		    -- 时，原因列归配额事件所有，探针不夺；探针自己带配额结论（$8 非空）
		    -- 或行本来就是 quota ok 时，探针是作者 ⇒ 失败写 code+detail、成功两列清空
		    -- （与 bg/node_probe_write_through.go 的 healthyCredentialSQL 同口径）。
		    -- detail 复用已绑定的 $2（health_error，已脱敏截断），不新增参数。
		    state_reason_code = CASE
		        WHEN $8 IS NOT NULL OR COALESCE(quota_state, 'ok') = 'ok' THEN $9
		        ELSE state_reason_code
		    END,
		    state_reason_detail = CASE
		        WHEN NOT ($8 IS NOT NULL OR COALESCE(quota_state, 'ok') = 'ok') THEN state_reason_detail
		        WHEN $9 IS NULL THEN NULL
		        -- 空文本不是「没有事件」：健康探针的 health_error 为空串，
		        -- 落库必须是 NULL 而不是 ''（运维面把 '' 读成「有事件但没内容」）。
		        ELSE NULLIF($2, '')
		    END,
		    state_updated_at = NOW(),
		    -- 2026-09-13 closeout (P2/P3): probe bookkeeping for the auth
		    -- backoff ladder and the quota-probe due gate. Failures climb the
		    -- ladder (recover_at = base << n, capped); any healthy probe
		    -- resets it. last_probe_at feeds the balance/periodic probe
		    -- "due" filter so a dead credential is re-probed on an
		    -- exponential schedule instead of every tick.
		    last_probe_at = NOW(),
		    probe_consecutive_failures = CASE
		        WHEN $1 = 'healthy' THEN 0
		        ELSE COALESCE(credentials.probe_consecutive_failures, 0) + 1
		    END,
		    last_probe_success = ($1 = 'healthy')
		WHERE id = $10
		  AND (
		      lifecycle_status = 'active'
		      OR (
		          lifecycle_status = 'disabled'
		          AND auto_disabled_at IS NOT NULL
		          AND (
		              -- 2026-08-07 P0 死锁修复：periodic_exhausted 且恢复期已到
		              -- 的自动禁用行允许写入（探活成功可自动启用）。
		              (
		                  COALESCE(quota_state, 'ok') = 'periodic_exhausted'
		                  AND (quota_recover_at IS NULL OR quota_recover_at <= now())
		              )
		              -- 2026-09-13 closeout (P3): quota-ok 自动禁用行（可用性
		              -- 低于阈值被自动禁用、availability suspended、recover_at
		              -- NULL）也允许写入——suspended-revalidation 目标集探测它们，
		              -- 成功经下方 CASE 翻回 active/ready，否则这批行没有任何
		              -- 探测写入通道（prod creds 9/13/23/24/25/30）。
		              OR COALESCE(quota_state, 'ok') = 'ok'
		          )
		      )
		  )
		  AND COALESCE(manual_disabled, FALSE) = FALSE
		  -- 2026-12-20（211 取证轮）：balance_floor 属主守卫。修前探针成功会
		  -- 把 floor guard 摘出的行（balance_exhausted + code='balance_floor'）
		  -- 直接写回 ok/ready 并清掉标记 ⇒ 与 guard 的下一轮 sweep 乒乓；而 guard
		  -- 的恢复路径与 balance 探针的豁免都以该标记为键，标记一丢就再也回不来。
		  -- 与 healthyCredentialSQL / writer 配额分支 / balance_quota_probe 同口径。
		  AND COALESCE(state_reason_code, '') <> 'balance_floor'
		  -- 2026-08-07 P0 死锁修复：硬配额守卫必须让"探活实测成功"通过。
		  --
		  -- 旧条件是无条件的 quota_state NOT IN ('permanently_exhausted',
		  -- 'balance_exhausted')，造成一个无法自愈的闭环：
		  --   1. 上游 429 "usage limit exceeded" 被分类为 KindQuotaPermanent
		  --      → quota_state='permanently_exhausted' + availability='suspended'
		  --   2. balance_quota_probe 会挑中它去探测（目标状态就含
		  --      permanently_exhausted），探测甚至返回 200 健康
		  --   3. 但成功分支要写的 quota_state='ok' / availability='ready'
		  --      被这条 WHERE 直接过滤掉 → 0 rows affected
		  --   4. 凭据永久卡死，只能靠 admin force_enable 人工救
		  -- 实测证据（154 生产，2026-08-07）：cred 34 (zhima-1)
		  -- health_status='healthy' 却仍是 permanently_exhausted/suspended。
		  --
		  -- 新语义：只有在"本次探测仍未恢复"时才保留硬配额守卫。
		  -- 探活成功（$8='ok'）说明上游实际已可用（额度重置或用户已充值），
		  -- 这是比历史 quota_state 更新的事实，必须允许翻回 ready。
		  AND (
		      COALESCE($8, '') = 'ok'
		      OR quota_state NOT IN ('permanently_exhausted', 'balance_exhausted')
		  )
		  -- #5 (R28, 2026-09-14): 乐观并发闸。失败结论只是"探测开始时刻"的证据，
		  -- 探测网络 I/O 可长达数十秒，期间其它写者（admin reset-state、floor guard
		  -- 摘出、writer.go 配额分支等）落库的状态更新鲜，不得被旧失败结论覆盖。
		  -- 成功写无条件放行 —— 与上面硬配额 OR-bypass 同语义：探活成功是最新的
		  -- 事实。$11 IS NULL（调用方未盖 EvidenceAt 戳）时闸门失效、照旧写入。
		  AND (
		      COALESCE($8, '') = 'ok'
		      OR $11::timestamptz IS NULL
		      OR COALESCE(state_updated_at, to_timestamp(0)) < $11::timestamptz
		  )
	`, pr.HealthStatus, pr.HealthError, pr.HealthLatencyMs, pr.HealthProbeModel,
		pr.HealthSource, pr.AvailabilityState, recoverAt,
		quotaState, stateReason, credID, evidenceAt)
	if err != nil {
		slog.Warn("credential probe v2: writeHealth failed",
			"credential_id", credID, "health_status", pr.HealthStatus, "error", err)
		return
	}
	if result.RowsAffected() == 0 {
		// #5 (R28, 2026-09-14): 0 rows 有两种成因，日志必须区分 —— 硬配额/
		// 生命周期守卫命中（既有行为），或乐观并发闸拦下竞态丢写（探测期间
		// 状态已被其它写者更新）。判别 SELECT 必须在下面的簿记 UPDATE 之前
		// 执行：簿记只推进探测节奏，不再改写裁决时间。
		okWrite := quotaState != nil && *quotaState == "ok"
		raceLost := false
		if evidenceAt != nil && !okWrite {
			var touchedDuringProbe bool
			if qerr := c.db.QueryRow(execCtx, `
				SELECT COALESCE(state_updated_at, to_timestamp(0)) >= $1
				FROM credentials WHERE id = $2
			`, *evidenceAt, credID).Scan(&touchedDuringProbe); qerr == nil && touchedDuringProbe {
				raceLost = true
			}
		}
		// 硬配额守卫命中（0 rows）：quota_state 保持硬配额权威是对的，但
		// 不能连探针簿记一起吞掉——last_probe_at 供 balance/periodic 探测
		// 的指数到期闸使用，丢失它会把该行钉死在最快节奏（2min tick 每 tick
		// 重打死上游，恰是 f8322dc04 R4 要消灭的轰炸形态；2026-09-14 审计
		// A-P1-1）。失败时用无硬配额守卫的簿记 UPDATE 单独推进梯子；
		// quota_state / lifecycle / auto_* 列一律不动。成功（healthy）被
		// 硬配额守卫挡住的情形不存在（守卫对 $8='ok' 放行）。
		// R27 簿记分支保持无条件（不加 #5 乐观闸条件）：簿记只是探针自身的
		// 节奏记账，不是健康结论，竞态也不能丢。
		if pr.HealthStatus != "healthy" {
			if _, err := c.db.Exec(execCtx, `
				UPDATE credentials
				-- This unguarded fallback owns only the probe cadence.
				-- The quota decision and any newer health evidence must survive.
				SET last_probe_at = NOW(),
				    probe_consecutive_failures = COALESCE(credentials.probe_consecutive_failures, 0) + 1,
				    last_probe_success = FALSE
				WHERE id = $1
				  AND (
				      lifecycle_status = 'active'
				      OR (lifecycle_status = 'disabled' AND auto_disabled_at IS NOT NULL)
				  )
				  AND COALESCE(manual_disabled, FALSE) = FALSE
				  -- 2026-12-20：同主语句的属主守卫 —— floor guard 摘出的行连探针
				  -- 记账都不碰（它的恢复只归 guard）。
				  AND COALESCE(state_reason_code, '') <> 'balance_floor'
				  AND quota_state IN ('permanently_exhausted', 'balance_exhausted')
			`, credID); err != nil {
				slog.Warn("credential probe v2: hard-quota bookkeeping update failed",
					"credential_id", credID, "health_status", pr.HealthStatus, "error", err)
			}
		}
		if raceLost {
			// #5 竞态丢写：失败结论已过期（探测期间状态被更新），属预期
			// 自保护，不是守卫命中 —— 单独文案供日志检索，不算异常。
			slog.Info("credential probe v2: writeHealth dropped stale failure result (state changed during probe)",
				"credential_id", credID, "health_status", pr.HealthStatus,
				"evidence_at", pr.EvidenceAt)
		} else {
			slog.Info("credential probe v2: writeHealth skipped stale result",
				"credential_id", credID, "health_status", pr.HealthStatus)
		}
		// 2026-12-28 第二轮审计修复：3431503472 把健康面从回退里删掉后，
		// 硬配额行的失败探测再也不更新 health_*（health_error/checked_at 永久陈旧）。
		// 这里补一条独立、受 #5 乐观闸门保护的失败健康面更新：簿记语句保持
		// 无条件（R27 契约），健康面只在证据不旧于库内裁决时落库，避免覆盖更新鲜状态；
		// 原因两列 state_reason_* 仍不归探针写（留给配额事件）。
		if pr.HealthStatus != "healthy" {
			if _, err := c.db.Exec(execCtx, `
				UPDATE credentials
				SET health_status = $1,
				    health_error = $2,
				    health_checked_at = NOW(),
				    health_latency_ms = $3,
				    health_probe_model = $4,
				    health_source = $5,
				    availability_state = $6,
				    availability_recover_at = $7,
				    state_updated_at = NOW()
				WHERE id = $8
				  AND (
				      lifecycle_status = 'active'
				      OR (lifecycle_status = 'disabled' AND auto_disabled_at IS NOT NULL)
				  )
				  AND COALESCE(manual_disabled, FALSE) = FALSE
				  AND COALESCE(state_reason_code, '') <> 'balance_floor'
				  AND quota_state IN ('permanently_exhausted', 'balance_exhausted')
				  AND ($9::timestamptz IS NULL OR COALESCE(state_updated_at, to_timestamp(0)) < $9::timestamptz)
			`, pr.HealthStatus, pr.HealthError, pr.HealthLatencyMs, pr.HealthProbeModel,
				pr.HealthSource, pr.AvailabilityState, recoverAt, credID, evidenceAt); err != nil {
				slog.Warn("credential probe v2: hard-quota fresh health update failed",
					"credential_id", credID, "health_status", pr.HealthStatus, "error", err)
			}
		}
		return
	}
	if pr.BindingOnly {
		c.writeBindingUnavailable(execCtx, credID, pr)
	} else if pr.AvailabilityState == "ready" {
		// 2026-08-26 self-check audit (apigpt / gpt-5.6-terra case):
		// restoreBindingOnProbeSuccess clears only the exact probe model's
		// probe-binding or model-level 404/410 reason. For a token-billing
		// credential that was down for balance_exhausted, sibling bindings may
		// also have been marked unavailable via auto_rate_limit / auto_concurrent /
		// continuous_failure during the outage — and restoreBindingOnProbeSuccess
		// would not touch them. Once the credential recovers to 'ready',
		// v_routable_credential_models still filters them out because
		// cmb.available=FALSE, so the operator sees the credential as
		// "ready" but the bound model still routes nowhere.
		//
		// User principle: "if one model under a credential is healthy,
		// all sibling models should be reachable; clear the old model
		// list and replace with the freshly observed list. If the
		// upstream /v1/models fetch fails, do NOT touch the binding
		// list."  We honor that by fanning the recovery across every
		// cmb row under the credential whose current reason is one of
		// the auto-* ladders (the upstream health evidence applies to
		// the whole credential — apigpt's account is healthy, not just
		// gpt-5.6-terra).
		c.restoreAllBindingsOnCredentialSuccess(execCtx, credID, pr.HealthProbeModel)
		c.restoreBindingOnProbeSuccess(execCtx, credID, pr.HealthProbeModel)
	}

	// 2026-08-26 self-check audit: on the healthy-ready branch, fan the
	// cache write across EVERY bound raw model (regardless of the
	// current cmb.available state) so the cache reflects the freshly
	// recovered binding set. On the failure branch, keep the existing
	// cmb.available=TRUE filter — the cache mirrors current DB state
	// when the upstream is sick.
	var writeModels []string
	if !pr.BindingOnly && pr.AvailabilityState == "ready" {
		writeModels = uniqueStringSet([]string{pr.HealthProbeModel}, c.loadBoundRawModelsAll(execCtx, credID))
	} else {
		writeModels = uniqueStringSet([]string{pr.HealthProbeModel}, c.loadBoundRawModels(execCtx, credID))
	}
	if len(writeModels) == 0 {
		writeModels = []string{pr.HealthProbeModel}
	}
	// 2026-08-26 self-check audit (apigpt / gpt-5.6-terra): on the
	// healthy-ready branch the cache must reflect the freshly
	// recovered binding set, including every sibling model the probe
	// indirectly validated. On the failure branch the cache mirrors
	// current DB state (only the models currently marked cmb.available).
	//
	// BindingOnly failures (e.g. probe_model endpoint_id_required,
	// 404 model not found) leave availability_state='ready' so the
	// credential stays routable for sibling models, but the failed
	// model itself must NOT appear "available" in the cache. The
	// cache writes one entry per model in writeModels; the failed
	// model flips to state="model_binding" while siblings stay
	// healthy_confirmed.
	//
	// `available` is shared between the cache fan-out and the
	// StateManager UpdateFromProbe below — both surfaces must agree
	// on whether the probe_model is currently routable. The single
	// source of truth keeps the credentialstate cache in lock-step
	// with the Redis model availability cache so a future router
	// that reads either gets a consistent answer.
	available := pr.AvailabilityState == "ready" && !pr.BindingOnly
	state := pr.HealthStatus
	if state == "healthy" {
		state = "healthy_confirmed"
	}
	if pr.BindingOnly {
		// Per-model probe failure — the credential itself is healthy,
		// only the probe_model binding is down. writeBindingUnavailable
		// has already flipped cmb.available=FALSE for the probe model
		// (see top of writeHealth), so the cache must reflect that.
		state = "model_binding"
	} else if !available && pr.AvailabilityState != "" {
		state = pr.AvailabilityState
	}
	if c.cache != nil && c.cache.Enabled() && pr.HealthProbeModel != "" {
		for _, model := range writeModels {
			// For BindingOnly failures, only the probe model itself
			// should be reported unavailable in the cache; sibling models
			// remain routable.
			modelAvailable := available
			modelState := state
			if pr.BindingOnly && model != pr.HealthProbeModel {
				modelAvailable = true
				modelState = "healthy_confirmed"
			}
			if err := c.cache.Set(execCtx, credID, model, modelAvailabilityFields(
				credID,
				model,
				modelState,
				modelAvailable,
				pr.HealthStatus,
				0,
				0,
				recoverAt,
				pr.HealthSource,
			)); err != nil {
				slog.Warn("credential probe v2: cache write failed",
					"credential_id", credID,
					"probe_model", model,
					"error", err)
			}
		}
	}

	// 新增：同步到状态管理器
	if c.stateManager != nil && len(writeModels) > 0 {
		now := time.Now()
		// Fan the per-model update over writeModels so the
		// StateManager cache mirrors the same binding set the Redis
		// model availability cache just wrote. The single
		// `pr.AvailabilityState == "ready" && !pr.BindingOnly`
		// expression below is the source of truth shared with the
		// cache fan-out — both surfaces must agree on whether each
		// model is currently routable.
		//
		// For BindingOnly failures, only the probe_model itself is
		// down — sibling models stay available. For credential-wide
		// successes, every bound model is fresh-confirmed.
		for _, model := range writeModels {
			lastSuccess := &now
			modelAvailable := available
			if pr.BindingOnly {
				modelAvailable = model != pr.HealthProbeModel
				if model == pr.HealthProbeModel {
					// Probe model failed at the binding level;
					// there is no successful probe timestamp to report.
					lastSuccess = nil
				}
			}
			if pr.AvailabilityState != "ready" {
				lastSuccess = nil
			}
			c.stateManager.UpdateFromProbe(execCtx, &credentialstate.State{
				CredentialID:  credID,
				Model:         model,
				Available:     modelAvailable,
				HealthStatus:  pr.HealthStatus,
				AvgLatencyMs:  pr.HealthLatencyMs,
				LastUpdatedAt: now,
				LastSuccessAt: lastSuccess,
				LastError:     pr.HealthError,

				RecoverAt: recoverAt,
				Source:    "probe_v2",
			})
		}
	}

	// F04 (V3 持久化协议能力, 2026-09-30): persist this probe's durable
	// protocol-capability verdict to the fpslot node state, so subsequent
	// requests on the same (credential, model) skip an attempt that is known
	// to fail instead of re-discovering the same verdict on every request.
	//
	// Scoped to pr.HealthProbeModel only: the verdict is per (credential,
	// model) and was observed against that exact model. Fanning out to
	// writeModels would assert capability for models this probe never
	// touched.
	//
	// Runs after the stateManager fan-out and is best-effort: a Redis hiccup
	// must not fail a health write that already succeeded. A lost capability
	// write degrades to today's behavior (re-detect per request), never to a
	// wrong verdict.
	c.persistProbeCapability(execCtx, credID, pr)
}

func (c *CredentialProbeV2) persistProbeCapability(execCtx context.Context, credID int, pr probeResult) {
	if pr.SupportsResponses != nil && pr.HealthProbeModel != "" && c.fpSlots != nil {
		if err := c.fpSlots.SetSupportsResponses(execCtx, credID, pr.HealthProbeModel, *pr.SupportsResponses); err != nil {
			slog.Warn("credential probe v2: durable capability write failed",
				"credential_id", credID,
				"probe_model", pr.HealthProbeModel,
				"supports_responses", *pr.SupportsResponses,
				"error", err)
		} else {
			slog.Info("credential probe v2: durable capability recorded",
				"credential_id", credID,
				"probe_model", pr.HealthProbeModel,
				"supports_responses", *pr.SupportsResponses)
		}
	}
}

// restoreAllBindingsOnCredentialSuccess is the 2026-08-26 self-check audit
// fix for the apigpt / gpt-5.6-terra recharge scenario. Once the
// credential-level probe comes back healthy (writeHealth sees
// AvailabilityState='ready'), this helper fans the recovery across every
// cmb row under the credential whose current unavailable_reason is an
// eligible auto-* / continuous_failure ladder. Model-specific 404/410 holds
// require positive evidence from the same model and are excluded here.
//
// Why a separate helper:
//   - restoreBindingOnProbeSuccess only clears the exact probe model's
//     `auto_probe_model_binding`, `auto_model_not_found`, or
//     `auto_model_deprecated` reason. Other reasons
//     (auto_rate_limit, auto_concurrent, auto_stream_timeout,
//     continuous_failure) were left untouched even when the underlying
//     upstream was healthy again.
//   - The user's principle: "一旦这个模型成功了，应该先拉取凭据下所有
//     模型清单，如果成功拉到，就清空原来凭据下的模型清单，用新清单
//     替换。"  We honor that with a single credential-scoped UPDATE that
//     reflects "the account is healthy → every binding the upstream
//     accepts is routable".
//
// Hard guards (preserved):
//   - unavailable_reason NOT LIKE 'manual%' — operator pin.
//   - unavailable_reason <> 'model_probe_broken' — permanent broken flag
//     owned by bg/model_probe.go's own recovery ladder.
//   - unavailable_reason <> 'auto_model_not_found' / 'auto_model_deprecated'
//     — model-specific 404/410 evidence. A healthy sibling probe establishes
//     credential reachability, not that every model binding has recovered.
//   - admin_protected = FALSE — admin pin.
//   - cmb.available = FALSE — only flip rows that are currently down.
//
// Mirrors the same clearing to model_offers so /api/routing/resolve
// ("test route") and the admin UI stay in lock-step with the production
// router (v_routable_credential_models). The candidate cache is invalidated
// so the router's next read sees the fresh state.
//
// probeModel is the model the probe actually called; it's logged for
// observability but not used as a filter — the recovery applies to every
// sibling binding, not just the probe model.
func (c *CredentialProbeV2) restoreAllBindingsOnCredentialSuccess(ctx context.Context, credID int, probeModel string) {
	if c.db == nil {
		return
	}
	execCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// 1. Clear cmb rows that an automated ladder had marked unavailable.
	// The predicate intentionally covers:
	//   - continuous_failure    (credentialhealth/checker.go:markDegraded)
	//   - auto_* except model-specific 404/410 reasons
	//                           (domains/credential/writer.go:writeModelLevelFailureOnly)
	//   - auto_probe_model_binding (this file: writeBindingUnavailable)
	//   - probe_*               (bg/node_probe.go — rare under balance_exhausted,
	//     but defensive)
	result, err := c.db.Exec(execCtx, `
		UPDATE credential_model_bindings cmb
		SET available              = TRUE,
		    unavailable_reason     = NULL,
		    unavailable_at         = NULL,
		    unavailable_recover_at = NULL,
		    updated_at             = NOW()
		WHERE cmb.credential_id = $1
		  AND cmb.available = FALSE
		  AND COALESCE(cmb.unavailable_reason, '') NOT LIKE 'manual%'
		  AND COALESCE(cmb.unavailable_reason, '') <> 'model_probe_broken'
		  AND COALESCE(cmb.unavailable_reason, '') <> 'auto_model_not_found'
		  AND COALESCE(cmb.unavailable_reason, '') <> 'auto_model_deprecated'
		  AND COALESCE(cmb.admin_protected, FALSE) = FALSE
	`, credID)
	if err != nil {
		slog.Warn("credential probe v2: restoreAllBindingsOnCredentialSuccess failed",
			"credential_id", credID, "probe_model", probeModel, "error", err)
		return
	}
	cmbRows := int(result.RowsAffected())

	// 2. Mirror to model_offers so /api/routing/resolve and the admin
	// UI match the cmb side. Same guard set as the cmb UPDATE — the
	// mirrors can otherwise drift if a later change adds a guard to
	// one side but not the other.
	moResult, err := c.db.Exec(execCtx, `
		UPDATE model_offers mo
		SET available          = TRUE,
		    unavailable_reason = NULL,
		    unavailable_at     = NULL,
		    updated_at         = NOW()
		WHERE mo.credential_id = $1
		  AND mo.available = FALSE
		  AND COALESCE(mo.unavailable_reason, '') NOT LIKE 'manual%'
		  AND COALESCE(mo.unavailable_reason, '') <> 'model_probe_broken'
		  AND COALESCE(mo.unavailable_reason, '') <> 'auto_model_not_found'
		  AND COALESCE(mo.unavailable_reason, '') <> 'auto_model_deprecated'
		  AND COALESCE(mo.admin_protected, FALSE) = FALSE
	`, credID)
	if err != nil {
		slog.Warn("credential probe v2: restoreAllBindingsOnCredentialSuccess mirror failed",
			"credential_id", credID, "probe_model", probeModel, "error", err)
		// Continue — cmb side succeeded; cache invalidation still applies.
	}
	moRows := int(moResult.RowsAffected())

	if cmbRows > 0 || moRows > 0 {
		slog.Info("credential probe v2: recharge recovery fan-out cleared bindings",
			"credential_id", credID,
			"probe_model", probeModel,
			"cmb_rows", cmbRows,
			"model_offers_rows", moRows,
			"trigger", "apigpt_recharge_2026_08_26",
		)
		provider.InvalidateCandidateCacheForCredential(credID)
	}
}

// loadBoundRawModelsAll returns distinct raw_model_name values bound to a
// credential WITHOUT filtering on cmb.available. Used by the healthy probe
// branch so the cache fan-out reflects the freshly recovered binding set,
// including bindings that had been marked unavailable during the prior
// balance_exhausted window.
//
// Sibling to loadBoundRawModels (which keeps the cmb.available=TRUE filter
// for the failure branch where the cache mirrors current DB state).
//
// fallbackProbeModel picks a probe model for credentials that never had
// default_probe_model configured (2026-09-08: ProbeNow used to skip them
// silently, so quota recovery never fired). Prefer a binding that is still
// routable — an unavailable binding tells us nothing about the credential —
// and only then fall back to any bound model. Results are sorted so the
// choice is stable across ticks.
func (c *CredentialProbeV2) fallbackProbeModel(ctx context.Context, credID int) string {
	pick := func(models []string) string {
		if len(models) == 0 {
			return ""
		}
		sorted := append([]string(nil), models...)
		sort.Strings(sorted)
		return sorted[0]
	}
	if m := pick(c.loadBoundRawModels(ctx, credID)); m != "" {
		return m
	}
	return pick(c.loadBoundRawModelsAll(ctx, credID))
}

// loadBoundRawModelsAll returns distinct raw_model_name values bound to a
// credential WITHOUT filtering on cmb.available. Used by the healthy probe
// branch so the cache fan-out reflects the freshly recovered binding set,
// including bindings that had been marked unavailable during the prior
// balance_exhausted window.
//
// Errors and empty result both return nil — callers fall back to the
// probe-model-only list.
func (c *CredentialProbeV2) loadBoundRawModelsAll(ctx context.Context, credID int) []string {
	if c.db == nil {
		return nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	rows, err := c.db.Query(queryCtx, `
		SELECT DISTINCT pm.raw_model_name
		FROM credential_model_bindings cmb
		JOIN provider_models pm ON pm.id = cmb.provider_model_id
		WHERE cmb.credential_id = $1
		  AND COALESCE(pm.available, TRUE) = TRUE
		  AND pm.raw_model_name <> ''
	`, credID)
	if err != nil {
		slog.Warn("credential probe v2: loadBoundRawModelsAll query failed",
			"credential_id", credID, "error", err)
		return nil
	}
	defer rows.Close()

	models := make([]string, 0)
	for rows.Next() {
		var model string
		if err := rows.Scan(&model); err != nil {
			if dbrows.SkipOrFail("bg.CredentialProbeV2.loadBoundRawModelsAll", err) {
				continue
			}
		} else if model != "" {
			models = append(models, model)
		}
	}
	if err := rows.Err(); err != nil {
		slog.Warn("credential probe v2: loadBoundRawModelsAll rows failed",
			"credential_id", credID, "error", err)
		return nil
	}
	return models
}

// ProbeNow is the unified external entry point for "fire a credential
// probe right now, on demand". It is the API surface used by the bg
// fast-reprobe path (after auth_failed/unreachable) AND reserved for
// future admin manual-trigger endpoints. Auto + manual now share one
// code path so the retry policy (2s/5s backoff) and result handling
// stay in lock-step — admin never has to know whether to retry.
//
// The probe uses probeCredential internally, which already wraps step1
// (GET /v1/models) and step2 (mini chat "hi") in the shared
// probeutil.ProbeRetryDelays loop, so transient upstream issues are
// absorbed before the credential is marked degraded.
//
// ctx should carry an outer deadline; ProbeNow itself enforces a 30s
// upper bound so a slow probe cannot trap the caller. The result is
// persisted via writeHealth (same columns the scheduled cycleAll writes
// to: health_status, availability_state, availability_recover_at, ...).
//
// The probeSource field in the resulting health row identifies the
// caller so the admin UI can distinguish "scheduled hourly probe" from
// "fast reprobe after auth_failed" from "admin manual trigger" without
// cross-referencing logs.
func (c *CredentialProbeV2) ProbeNow(ctx context.Context, credID int) {
	if c == nil || c.db == nil || credID <= 0 {
		return
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	var s v2Snapshot
	var ciphertext []byte
	err := c.db.QueryRow(timeoutCtx, `
		SELECT c.id, c.status, c.lifecycle_status, COALESCE(c.manual_disabled, FALSE),
		       COALESCE(c.quota_state, 'ok'),
		       COALESCE(p.enabled, FALSE), COALESCE(p.manual_disabled, FALSE),
		       COALESCE(p.base_url, ''),
		       c.secret_ciphertext,
		       COALESCE(c.default_probe_model, ''),
		       COALESCE(p.protocol, 'openai-completions'),
		       COALESCE(p.catalog_code, ''),
		       COALESCE(c.probe_consecutive_failures, 0), p.id
		FROM credentials c
		JOIN providers p ON p.id = c.provider_id
		WHERE c.id = $1
		  AND c.status = 'active'
		  AND (
		      c.lifecycle_status = 'active'
		      OR (
		          c.lifecycle_status = 'disabled'
		          AND c.auto_disabled_at IS NOT NULL
		          AND COALESCE(c.manual_disabled, FALSE) = FALSE
		      )
		  )
		  AND COALESCE(c.manual_disabled, FALSE) = FALSE
		  AND p.enabled = TRUE
		  AND COALESCE(p.manual_disabled, FALSE) = FALSE
	`, credID).Scan(
		&s.ID, &s.Status, &s.LifecycleStatus, &s.ManualDisabled,
		&s.QuotaState, &s.ProviderEnabled, &s.ProviderManualDisabled,
		&s.BaseURL, &ciphertext, &s.DefaultProbeModel, &s.ProviderProtocol, &s.CatalogCode,
		&s.ProbeConsecutiveFailures, &s.ProviderID,
	)
	if err != nil {
		slog.Debug("credential probe v2: ProbeNow skipped (credential not active or missing)",
			"credential_id", credID, "error", err)
		return
	}

	// 2026-11-28: 自适应协议消解（无模型上下文探针）。
	s.ProviderProtocol = resolveProbeProtocolWithoutModel(timeoutCtx, c.db, s.ProviderID, s.ProviderProtocol)

	apiKey, decErr := decryptCiphertext(ciphertext, c.keyring, c.encKey)
	if decErr != nil {
		slog.Warn("credential probe v2: ProbeNow decrypt failed",
			"credential_id", credID, "error", decErr)
		return
	}
	s.APIKey = apiKey
	if strings.TrimSpace(s.DefaultProbeModel) == "" {
		s.DefaultProbeModel = c.fallbackProbeModel(timeoutCtx, credID)
	}
	if strings.TrimSpace(s.DefaultProbeModel) == "" {
		slog.Debug("credential probe v2: ProbeNow skipped (no probe model)",
			"credential_id", credID)
		return
	}
	probeStart := time.Now()
	var supportsResponses *bool
	ok, errMsg := c.probeCredentialWithCapability(timeoutCtx, s, &supportsResponses)
	var pr probeResult
	if ok {
		pr = probeResult{
			HealthStatus:      "healthy",
			HealthLatencyMs:   int(time.Since(probeStart).Milliseconds()),
			HealthSource:      "probe_now",
			AvailabilityState: "ready",
			QuotaState:        "ok", // 探测成功时主动清除 periodic_exhausted
		}
		slog.Info("credential probe v2: ProbeNow ok",
			"credential_id", credID,
			"latency_ms", pr.HealthLatencyMs)
	} else {
		pr = classifyProbeFailure(errMsg)
		// 2026-09-13 closeout (P2): same exponential auth ladder as cycleAll —
		// ProbeNow is the executor behind the quota probes and the recovery
		// ticker's immediate submits, so without the ladder a permanently
		// revoked key was re-probed at the caller's fixed cadence forever.
		if pr.AvailabilityState == "auth_failed" {
			prRecoverAt := authProbeBackoffRecoverAt(s.ProbeConsecutiveFailures + 1)
			pr.AvailabilityRecoverAt = &prRecoverAt
		}
		pr.HealthLatencyMs = int(time.Since(probeStart).Milliseconds())
		pr.HealthSource = "probe_now"
		slog.Info("credential probe v2: ProbeNow failed",
			"credential_id", credID,
			"availability_state", pr.AvailabilityState,
			"probe_consecutive_failures", s.ProbeConsecutiveFailures+1,
			"final_error", truncateBody([]byte(errMsg)))
	}
	pr.HealthProbeModel = s.DefaultProbeModel
	// #5 (R28): probeStart was taken immediately before probeCredential — it
	// IS the evidence timestamp for optimistic-concurrency gating.
	pr.EvidenceAt = probeStart
	pr.SupportsResponses = supportsResponses
	c.writeHealth(timeoutCtx, credID, pr)
	if ok && pr.AvailabilityState == "ready" && c.onQuotaRecovered != nil {
		c.onQuotaRecovered(credID, "probe_now")
	}
}

// probeOne is kept as a private alias for the internal fast-reprobe path
// so the existing call site (line 109) compiles unchanged. Prefer
// ProbeNow for any new caller — it is the public, retry-aware entry
// point. probeOne now shares the exact same code path with admin's
// future manual triggers: one unified ProbeNow.
func (c *CredentialProbeV2) probeOne(ctx context.Context, credID int) {
	c.ProbeNow(ctx, credID)
}

// probeBalance fetches the account balance for supported vendors (P3).
// Returns (balanceUSD, true) on success, (0, false) otherwise.
// 2026-09-13: HTTP+JSONPath body moved to providercap.FetchBalanceUSD so
// bg/balance_floor_guard reuses the exact same fetch/parse semantics.
func (c *CredentialProbeV2) probeBalance(ctx context.Context, s v2Snapshot) (float64, bool) {
	// R61 读面归一（同 probeCredential）：balance 描述符解析前先归一；
	// catalogCode 只影响 per-vendor balance 配置，保持原样传递。
	balanceProtocol := s.ProviderProtocol
	if normed, normErr := providercatalog.NormalizeProviderProtocol(balanceProtocol); normErr == nil {
		balanceProtocol = normed
	}
	desc := providercap.Resolve(balanceProtocol, s.CatalogCode)
	balURL := providercap.BalanceURL(s.BaseURL, desc)
	if balURL == "" {
		return 0, false
	}
	// 2026-09-09 audit round 3 (#10): balance probes carry s.APIKey to an
	// admin-configured URL — never send it into a metadata range.
	if blocked, reason := providercap.EgressBlocked(balURL); blocked {
		providercap.WarnBlocked("probe_v2.balance", balURL, reason)
		return 0, false
	}
	balUSD, ok := providercap.FetchBalanceUSD(ctx, nil, balURL, s.APIKey, desc)
	if !ok {
		slog.Debug("credential probe v2: balance probe failed",
			"credential_id", s.ID, "url", balURL)
	}
	return balUSD, ok
}

// decryptCiphertext attempts to decrypt with keyring first, then fallback to
// Fernet (32-byte AES).
func decryptCiphertext(ciphertext []byte, kr *secret.Keyring, encKey []byte) (string, error) {
	if len(ciphertext) == 0 {
		return "", nil
	}
	if kr != nil {
		pt, _, err := secret.DecryptAny(string(ciphertext), kr, encKey)
		if err == nil {
			return string(pt), nil
		}
	}
	if len(encKey) == 32 {
		pt, err := secret.DecryptFernet(ciphertext, encKey)
		if err == nil {
			return pt, nil
		}
	}
	return "", fmt.Errorf("no decryption key available (keyring=%v, fernet=%d bytes)", kr != nil, len(encKey))
}

// writeBindingUnavailable closes a model-scoped probe failure across the
// binding table. Credential-level health was already saved by writeHealth
// (typically reachable/ready), so this helper must never update
// credentials availability or lifecycle fields.
func (c *CredentialProbeV2) writeBindingUnavailable(ctx context.Context, credID int, pr probeResult) {
	if pr.HealthProbeModel == "" {
		return
	}
	if _, err := c.db.Exec(ctx, `
		UPDATE credential_model_bindings cmb
		SET available              = FALSE,
		    unavailable_reason     = 'auto_probe_model_binding',
		    unavailable_at         = NOW(),
		    unavailable_recover_at = NOW() + INTERVAL '7 days',
		    updated_at             = NOW()
		FROM provider_models pm
		WHERE pm.id = cmb.provider_model_id
		  AND cmb.credential_id = $1
		  AND pm.raw_model_name = $2
		  AND COALESCE(cmb.unavailable_reason, '') NOT LIKE 'manual%'
		  AND COALESCE(cmb.admin_protected, FALSE) = FALSE
	`, credID, pr.HealthProbeModel); err != nil {
		slog.Warn("credential probe v2: binding unavailable write failed",
			"credential_id", credID,
			"raw_model", pr.HealthProbeModel,
			"reason", pr.StateReasonCode,
			"error", err)
		return
	}
	// ★ 2026-12-06（L385 轮 · 保留区降级边界轮）：★ 绑定被判死 ⇒ ★ 这是
	// ★ **降级**语义 ★ ⇒ ★ 兜底保留区把该凭据**列入排除集** ★ ⇒ ★
	// ★ 末次兜底**不会** serve 含刚被降级凭据的旧计划 ★。
	provider.InvalidateCandidateCacheForCredentialDemoting(credID)
}

// restoreBindingOnProbeSuccess closes the binding-only self-check loop. It
// restores exactly the model this probe called when that same-model probe
// provides positive evidence. This can clear model-specific 404/410 cooldowns
// without allowing a healthy sibling probe to revive them; manual, admin and
// unrelated automated holds remain untouched.
func (c *CredentialProbeV2) restoreBindingOnProbeSuccess(ctx context.Context, credID int, rawModel string) {
	if rawModel == "" {
		return
	}
	result, err := c.db.Exec(ctx, `
		UPDATE credential_model_bindings cmb
		SET available              = TRUE,
		    unavailable_reason     = NULL,
		    unavailable_at         = NULL,
		    unavailable_recover_at = NULL,
		    updated_at             = NOW()
		FROM provider_models pm
		WHERE pm.id = cmb.provider_model_id
		  AND cmb.credential_id = $1
		  AND pm.raw_model_name = $2
		  AND cmb.available = FALSE
		  AND cmb.unavailable_reason IN ('auto_probe_model_binding', 'auto_model_not_found', 'auto_model_deprecated')
		  AND COALESCE(cmb.admin_protected, FALSE) = FALSE
	`, credID, rawModel)
	if err != nil {
		slog.Warn("credential probe v2: binding recovery write failed",
			"credential_id", credID, "raw_model", rawModel, "error", err)
		return
	}
	if result.RowsAffected() > 0 {
		provider.InvalidateCandidateCacheForCredential(credID)
	}
}
