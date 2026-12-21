// Package bg — credential_selfcheck.go
//
// CredentialSelfcheckWorker is the new per-credential daily self-check
// worker mandated by the 2026-07-14 spec rewrite. It uses one tenant-scoped
// featured/recent-model primary and only due automatic failed bindings as
// recovery follow-ups.
package bg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kaixuan/llm-gateway-go/internal/providercap"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/loopback"
	"github.com/kaixuan/llm-gateway-go/ratelimit"
	"github.com/kaixuan/llm-gateway-go/recentmodels"
	"github.com/kaixuan/llm-gateway-go/settings"
	"github.com/redis/go-redis/v9"
)

const credentialSelfcheckCycleInterval = 5 * time.Minute
const credentialSelfcheckWindow = 15 * time.Minute

// credentialSelfcheckBatchSize bounds the number of credentials sampled per
// cycle. A single credential per five-minute tick made a 109-credential
// fleet take roughly nine hours to rotate through. Sixteen keeps the normal
// healthy-path cycle bounded. Slow upstream timeouts can extend a cycle, so
// this is a throughput budget rather than a hard fleet-rotation SLA.
const credentialSelfcheckBatchSize = 16

// credentialSelfcheckCandidateScanFactor lets a worker look past credentials
// currently claimed by another instance. The advisory lock in runCredential
// remains the authoritative claim. Over-fetching only supplies enough ordered
// candidates for this cycle's batch after lock contention and stale rows are
// skipped.
const credentialSelfcheckCandidateScanFactor = 4

// credentialSelfcheckBatchAbortError marks failures that happened before an
// HTTP round could begin. These are usually shared DB/routing infrastructure
// failures, so cycleOnce must stop rather than multiplying the outage across
// the over-fetched batch. A successful no-routable placeholder remains a
// credential-local result and is intentionally left unmarked.
type credentialSelfcheckBatchAbortError struct{ err error }

func (e *credentialSelfcheckBatchAbortError) Error() string { return e.err.Error() }
func (e *credentialSelfcheckBatchAbortError) Unwrap() error { return e.err }

func markCredentialSelfcheckBatchAbort(err error) error {
	if err == nil {
		return nil
	}
	return &credentialSelfcheckBatchAbortError{err: err}
}

func isCredentialSelfcheckBatchAbort(err error) bool {
	var target *credentialSelfcheckBatchAbortError
	return errors.As(err, &target)
}

func credentialSelfcheckCandidateScanLimit(batchSize int) int {
	if batchSize <= 0 {
		return 0
	}
	return batchSize * credentialSelfcheckCandidateScanFactor
}

type credentialSelfcheckDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

type credentialSelfcheckConn interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Release(discard bool)
}

type credentialSelfcheckConnPool interface {
	Acquire(ctx context.Context) (credentialSelfcheckConn, error)
}

type pgxCredentialSelfcheckPool struct{ pool *pgxpool.Pool }

func (p pgxCredentialSelfcheckPool) Acquire(ctx context.Context) (credentialSelfcheckConn, error) {
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	return pgxCredentialSelfcheckConn{Conn: conn}, nil
}

type pgxCredentialSelfcheckConn struct{ *pgxpool.Conn }

func (c pgxCredentialSelfcheckConn) Release(discard bool) {
	if discard {
		conn := c.Hijack()
		_ = conn.Close(context.Background())
		return
	}
	c.Conn.Release()
}

// CredentialSelfcheckWorker handles daily checks for credentials with recent
// failures. Redis is optional; a seven-day database fallback preserves the
// same business-request source when Redis is unavailable.
type CredentialSelfcheckWorker struct {
	db       credentialSelfcheckDB
	connPool credentialSelfcheckConnPool
	apiKey   string
	baseURL  string
	client   *http.Client

	stopCh      chan struct{}
	stopOnce    sync.Once
	startOnce   sync.Once
	lifecycleMu sync.Mutex
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	probeSink   ProbeEventSink
	redis       *redis.Client
	// invalidateCandidateCache flushes this credential's local and Redis-backed
	// candidate snapshots after a health transition changes routability.
	invalidateCandidateCache func(credentialID int)
	// invalidateCandidateCacheDemoting marks a credential that the selfcheck
	// just proved unreachable. The demoting path also excludes stale reserve
	// plans until a later recovery invalidation.
	invalidateCandidateCacheDemoting func(credentialID int)

	// P0-3 (probe-cost-optimization §5) rate-limit circuit breaker state.
	// These fields are touched only by the worker loop goroutine. Provider
	// rate limits stop fallbacks for the current credential; only a response
	// marked by this gateway can seed the one-cycle shared-key cooldown.
	gatewayRateLimitedInRun     bool
	gatewayOnlyFailureInRun     bool
	lastCycleGatewayRateLimited bool
}

func (w *CredentialSelfcheckWorker) SetProbeSink(sink ProbeEventSink) {
	if w != nil {
		w.probeSink = sink
	}
}

// SetRedisClient wires the shared tenant-scoped seven-day usage ranking.
func (w *CredentialSelfcheckWorker) SetRedisClient(client *redis.Client) {
	if w != nil {
		w.redis = client
	}
}

// SetInvalidateCandidateCache wires the candidate-cache invalidator used when
// selfcheck changes a credential health state that the routable view consumes.
func (w *CredentialSelfcheckWorker) SetInvalidateCandidateCache(fn func(credentialID int)) {
	if w != nil {
		w.invalidateCandidateCache = fn
	}
}

// SetInvalidateCandidateCacheDemoting wires the demotion-aware invalidator for
// credential-scoped auth and network failures.
func (w *CredentialSelfcheckWorker) SetInvalidateCandidateCacheDemoting(fn func(credentialID int)) {
	if w != nil {
		w.invalidateCandidateCacheDemoting = fn
	}
}

func (w *CredentialSelfcheckWorker) publishSelfcheck(credentialID int, runID int64, status string) {
	if w == nil || w.probeSink == nil {
		return
	}
	w.probeSink.PublishProbeEvent(ProbeStreamEvent{
		ID:           fmt.Sprintf("selfcheck:%d:%d", credentialID, runID),
		TaskType:     "selfcheck",
		Source:       "selfcheck",
		Status:       status,
		CredentialID: int64(credentialID),
		Scheduled:    true,
		Reason:       "daily_selfcheck",
		TimestampMs:  time.Now().UnixMilli(),
	})
}

func NewCredentialSelfcheckWorker(db *pgxpool.Pool, apiKey, baseURL string) *CredentialSelfcheckWorker {
	if baseURL == "" {
		if envURL := strings.TrimSpace(os.Getenv("LLM_GATEWAY_SELF_CHECK_BASE_URL")); envURL != "" {
			baseURL = envURL
		} else {
			baseURL = loopback.GatewayBase() + "/v1"
		}
	}
	worker := &CredentialSelfcheckWorker{
		db:      db,
		apiKey:  apiKey,
		baseURL: baseURL,
		client:  &http.Client{Timeout: 30 * time.Second},
		stopCh:  make(chan struct{}),
	}
	if db != nil {
		worker.connPool = pgxCredentialSelfcheckPool{pool: db}
	}
	return worker
}

func (w *CredentialSelfcheckWorker) Start(parent context.Context) {
	if w == nil {
		return
	}
	w.startOnce.Do(func() {
		w.lifecycleMu.Lock()
		select {
		case <-w.stopCh:
			w.lifecycleMu.Unlock()
			return
		default:
		}
		ctx, cancel := context.WithCancel(parent)
		w.cancel = cancel
		w.wg.Add(1)
		w.lifecycleMu.Unlock()
		go w.loop(ctx)
		slog.Info("credential_selfcheck_worker started", "cycle_interval", credentialSelfcheckCycleInterval, "window", credentialSelfcheckWindow)
	})
}

func (w *CredentialSelfcheckWorker) Stop() {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() {
		close(w.stopCh)
		w.lifecycleMu.Lock()
		cancel := w.cancel
		w.lifecycleMu.Unlock()
		if cancel != nil {
			cancel()
		}
	})
	w.wg.Wait()
}

func (w *CredentialSelfcheckWorker) loop(ctx context.Context) {
	defer w.wg.Done()
	ticker := time.NewTicker(credentialSelfcheckCycleInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.stopCh:
			return
		case <-ticker.C:
			w.cycleOnceRecovered(ctx)
		}
	}
}

// cycleOnceRecovered 守护单轮 selfcheck cycle（R51 审计 P2：loop goroutine
// 原先无任何 recover，单次 panic 即整进程崩溃）——panic 记日志后 tick 循环继续。
func (w *CredentialSelfcheckWorker) cycleOnceRecovered(ctx context.Context) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("credential_selfcheck_worker: cycle panic recovered", "recover", rec)
		}
	}()
	w.cycleOnce(ctx)
}

func (w *CredentialSelfcheckWorker) cycleOnce(ctx context.Context) {
	if w == nil || w.db == nil || w.connPool == nil {
		return
	}
	credIDs, err := w.pickDueCredentials(ctx, credentialSelfcheckCandidateScanLimit(credentialSelfcheckBatchSize))
	if err != nil {
		slog.Warn("credential_selfcheck_worker: pick due credential failed", "error", err)
		return
	}
	if len(credIDs) == 0 || w.connPool == nil {
		return
	}
	ranCount := 0
	for i, credID := range credIDs {
		ran, err := w.runCredential(ctx, credID)
		if err != nil {
			slog.Warn("credential_selfcheck_worker: runOne failed", "credential_id", credID, "error", err)
			// A false `ran` means the worker could not acquire the claim, could
			// not re-check its due watermark, or failed before an HTTP round.
			// Retrying the rest of an over-fetched batch would multiply a shared
			// pool/DB outage by up to 64 three-second attempts. Errors after an
			// HTTP round remain credential-local and may continue to the next
			// candidate.
			if !ran {
				return
			}
		}
		if ran {
			ranCount++
		}
		if ran && (w.gatewayOnlyFailureInRun ||
			(w.gatewayRateLimitedInRun && settings.GetPlatformBool("probe.selfcheck.ratelimit_abort", true))) {
			slog.Warn("credential_selfcheck_worker: gateway admission failure, stopping batch",
				"credential_id", credID,
				"credentials_remaining", len(credIDs)-i-1,
			)
			break
		}
		if ranCount >= credentialSelfcheckBatchSize {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-w.stopCh:
			return
		default:
		}
	}
}

func (w *CredentialSelfcheckWorker) runCredential(ctx context.Context, credID int) (bool, error) {
	lockCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	conn, err := w.connPool.Acquire(lockCtx)
	cancel()
	if err != nil {
		return false, err
	}
	discardConn := false
	defer func() { conn.Release(discardConn) }()
	lockCtx, cancel = context.WithTimeout(ctx, 3*time.Second)
	var locked bool
	err = conn.QueryRow(lockCtx, `SELECT pg_try_advisory_lock($1)`, credID).Scan(&locked)
	cancel()
	if err != nil {
		return false, err
	}
	if !locked {
		return false, nil
	}
	defer func() {
		unlockCtx, unlockCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer unlockCancel()
		var unlocked bool
		if unlockErr := conn.QueryRow(unlockCtx, `SELECT pg_advisory_unlock($1)`, credID).Scan(&unlocked); unlockErr != nil || !unlocked {
			discardConn = true
		}
	}()
	due, err := w.credentialStillDue(ctx, credID)
	if err != nil {
		return false, err
	}
	if !due {
		return false, nil
	}
	err = w.runOne(ctx, credID)
	if err != nil && isCredentialSelfcheckBatchAbort(err) {
		return false, err
	}
	return true, err
}

const credentialSelfcheckDueSQL = `
	SELECT EXISTS (
		SELECT 1
		FROM credentials c
		LEFT JOIN LATERAL (
			SELECT MAX(completed_at) AS last_at
			FROM self_check_runs scr
			WHERE scr.model_name = 'cred-' || c.id::text
		) l ON TRUE
		WHERE c.id = $2
		  AND c.status = 'active'
		  AND c.lifecycle_status = 'active'
		  AND COALESCE(c.manual_disabled, FALSE) = FALSE
		  AND COALESCE(l.last_at, '1970-01-01'::timestamptz) < now() - $1::interval
	)`

func (w *CredentialSelfcheckWorker) credentialStillDue(ctx context.Context, credentialID int) (bool, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var due bool
	if err := w.db.QueryRow(queryCtx, credentialSelfcheckDueSQL,
		fmt.Sprintf("%d seconds", int(credentialSelfcheckWindow.Seconds())), credentialID).Scan(&due); err != nil {
		return false, err
	}
	return due, nil
}

func (w *CredentialSelfcheckWorker) pickDueCredential(ctx context.Context) (int, bool, error) {
	ids, err := w.pickDueCredentials(ctx, 1)
	if err != nil {
		return 0, false, err
	}
	if len(ids) == 0 {
		return 0, false, nil
	}
	return ids[0], true, nil
}

func (w *CredentialSelfcheckWorker) pickDueCredentials(ctx context.Context, limit int) ([]int, error) {
	if limit <= 0 {
		return nil, nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := w.db.Query(queryCtx, `
		SELECT c.id
		FROM credentials c
		-- ★ 2026-10-20（迁移 890，v1 族退役）：原先的 **v1 臂**
		-- （LEFT JOIN LATERAL ... e，证据源是 v1 热表）整条删除。
		-- 理由：v1 族被 DROP 后，同一条 FROM 里提到 v1 关系会让**整条
		-- 语句** 42P01（不是「那条臂失败」）⇒ 整个 pickDueCredential 崩掉。
		-- 而它本来就已经是「非承重臂」：下面的 se 臂（会话族）从 2026-10-02
		-- 起就是硬前置，停写后 v1 臂恒空（证据源冻结）⇒ 两者等价。
		--
		-- 丢掉的能力（如实登记，与 2026-10-02 审计同一判断）：
		-- 「探针最近失败 ⇒ 现在去复检」这条**快捷信号**。探针流量按设计
		-- 不走 session 写路径 ⇒ 会话族里根本没有探针行。
		-- 但这不是能力丢失：探针系统本身（node_probe / node_probe_state）
		-- 不受该门管，仍会直接发现不健康；selfcheck 用 v1 探针失败行只是
		-- 取证捷径。保住的是**业务失败**的检测（停写后仍有效）。
		-- 下面这条臂是**唯一的**错误证据臂，也是**硬过滤**
		-- （se.last_error_at IS NOT NULL），不是排序。
		--
		-- 2026-10-02 审计（补臂当时）：session 族臂指向 SSOT（不受 S4 停写门管），
		-- 补它的理由是「v1 臂停写后恒空 ⇒ 没有任何凭据能通过 ⇒ 自检**自己静默**」，
		-- 与 credential_recovery 的 lookbackCandidateSQL 同形（方向 ②：证据缺失）。
		--
		-- 真库实测（2026-10-02，24h 窗口，按凭据去重）：
		--   v1 侧有报错的凭据 41，session 侧 15，**两侧都有 15，只有 v1 有 26**。
		-- 再按 origin_stage 拆那 26：**全部是 node_probe**。
		-- ⇒ 业务失败在两族都有（15/15 重合），探针失败**只存在于 v1**——
		--    因为探针流量按设计不走 session 写路径，**它无法被端口**。
		--
		-- 所以本臂的定位要写清楚：
		--   - 保住的是**业务失败**的检测（停写后仍有效）；
		--   - 放弃的是「探针最近失败 ⇒ 现在去复检」这条**快捷信号**。
		-- 后者不是能力丢失：探针系统本身（node_probe / node_probe_state）不受该门管，
		-- 仍会直接发现不健康。selfcheck 用 v1 探针失败行只是取证捷径。
		-- ⇒ 因此**不门控整个自检 worker**（那会连同仍然有效的故障发现一起停掉），
		--   靠这条臂把「止错」的部分保住。
		--
		-- ★ 890（v1 族退役）后本臂的凭据 id 用 CAST（session_turns.credential_id
		-- 是 text，c.id 是 bigint）。
		--
		-- ⚠️ 必须同时读 **hot 与父表**两个面（§9.28）。会话族的写方只写
		-- session_turns_hot，冷行由 promote_session_turns_hot_to_partition
		-- 搬到分区父表，**两者的边界随 promote 节奏移动**（本机实测边界在
		-- 2026-10-02 06:06:31 / 06:07:14，父表落后 hot 约 8.7 小时）。
		-- 只读父表 ⇒ **对最新轮次盲**，而最新轮次恰恰是刚失败、最该被抓的那些。
		-- 710 视图用的是 session_turns_hot UNION ALL session_turns（同款惯例），
		-- 直读方必须照做。
		LEFT JOIN LATERAL (
			SELECT MAX(st.ts) AS last_error_at
			FROM (
				SELECT ts, success, status_code, credential_id, partition_date FROM session_turns
				UNION ALL
				SELECT ts, success, status_code, credential_id, partition_date FROM session_turns_hot
			) st
			WHERE st.credential_id = c.id::text
			  AND st.ts >= now() - interval '24 hours'
			  -- R32（12h 审计 P2-D）：session_turns 按 RANGE(partition_date)
			  -- 分区，ts 谓词不参与分区裁剪——EXPLAIN 实测 7 叶子 6 个 Seq
			  -- Scan（text 等值也用不上 credential_id 的 bigint CASE 表达式
			  -- 索引），LATERAL 对每候选全扫所有分区。行窗 ⊂ 24h ⇒ 其
			  -- partition_date ≥ date(now()-24h) 恒成立，谓词是恒真收窄
			  -- （语义不变），让 planner 把父表裁到今天/昨天两个分区。
			  AND st.partition_date >= (now() - interval '24 hours')::date
			  AND (st.success = FALSE OR COALESCE(st.status_code, 0) >= 400)
		) se ON se.last_error_at IS NOT NULL
		LEFT JOIN LATERAL (
			SELECT MAX(completed_at) AS last_at
			FROM self_check_runs scr
			WHERE scr.model_name = 'cred-' || c.id::text
		) l ON TRUE
		WHERE c.status = 'active'
		  AND c.lifecycle_status = 'active'
		  AND COALESCE(c.manual_disabled, FALSE) = FALSE
		  AND COALESCE(l.last_at, '1970-01-01'::timestamptz) < now() - $1::interval
		-- 2026-09-08: least-recently-checked first. With a 15m window and a
		-- bounded batch per 5m tick, newest-error-first let noisy credentials
		-- starve everything else; rotating on l.last_at guarantees every
		-- erroring credential gets its turn.
		-- 排序键：COALESCE(e.last_error_at, se.last_error_at) → se.last_error_at。
		-- 原先是 COALESCE(...) 是因为 v1 臂在停写后恒为 NULL，而 PostgreSQL 的
		-- DESC 默认 NULLS FIRST，会把 NULL 群体全部挤到最前、丢掉「最近报错优先」
		-- 的排序语义。v1 臂删除后只剩一个非空来源，COALESCE 随之消失。
		ORDER BY COALESCE(l.last_at, '1970-01-01'::timestamptz) ASC,
		         se.last_error_at DESC, c.id
		LIMIT $2`, fmt.Sprintf("%d seconds", int(credentialSelfcheckWindow.Seconds())), limit)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	ids := make([]int, 0, limit)
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

func (w *CredentialSelfcheckWorker) runOne(ctx context.Context, credentialID int) error {
	previousGatewayRateLimited := w.lastCycleGatewayRateLimited
	w.gatewayOnlyFailureInRun = false
	w.gatewayRateLimitedInRun = false
	pick, err := w.pickModels(ctx, credentialID)
	if err != nil {
		return fmt.Errorf("pick models: %w", markCredentialSelfcheckBatchAbort(err))
	}
	if len(pick.models) == 0 {
		// No HTTP round ran, so this cycle has no new gateway admission evidence.
		// Preserve the previous-cycle cooldown until a later run completes an
		// HTTP round without a shared-key 429.
		w.gatewayRateLimitedInRun = false
		startedAt := time.Now()
		runID, ierr := w.insertRun(ctx, credentialID, startedAt, 0)
		if ierr != nil {
			return fmt.Errorf("insert no-routable placeholder run: %w", markCredentialSelfcheckBatchAbort(ierr))
		}
		if ferr := w.finalizeRun(ctx, runID, startedAt, "failed", "no_eligible_model", 0, 0, false, 0, 0, "none", fmt.Sprintf("no_eligible_models: credential %d has no ranked or due failed binding", credentialID), []string{}); ferr != nil {
			return fmt.Errorf("finalize no-routable placeholder run: %w", markCredentialSelfcheckBatchAbort(ferr))
		}
		// No HTTP request ran. Keep credential health/probe evidence untouched
		// rather than recording a synthetic failed probe for a catalog/routing
		// gap that says nothing about the upstream credential.
		w.publishSelfcheck(credentialID, runID, "fail")
		return fmt.Errorf("credential %d has no routable models", credentialID)
	}
	startedAt := time.Now()
	runID, err := w.insertRun(ctx, credentialID, startedAt, len(pick.models))
	if err != nil {
		return fmt.Errorf("insert run: %w", markCredentialSelfcheckBatchAbort(err))
	}
	w.publishSelfcheck(credentialID, runID, "in-flight")

	// P0-3 (probe-cost-optimization §5): a cycle that follows a rate-limit
	// abort probes only the primary model, once. Memory clears on the first
	// cycle that finishes without a 429.
	models := pick.models
	ratelimitAbort := settings.GetPlatformBool("probe.selfcheck.ratelimit_abort", true)
	if ratelimitAbort && previousGatewayRateLimited && len(models) > 1 {
		slog.Warn("credential_selfcheck_worker: previous cycle hit gateway shared-key limit, primary-only this cycle",
			"credential_id", credentialID, "candidates_suppressed", len(models)-1)
		models = models[:1]
	}
	var attempted []string
	lastErrType, lastErrDetail := "none", ""
	lastFailureGatewayRateLimited := false
	hadToolCall, success := false, false
	totalRounds, successRounds, totalTokens, totalLatency := 0, 0, 0, 0
	for i, model := range models {
		strategy := pick.strategy
		if i > 0 {
			strategy = fmt.Sprintf("fallback_%d", i)
		}
		attempted = append(attempted, model)
		r := w.doRequest(ctx, credentialID, model)
		totalRounds++
		totalTokens += r.Tokens
		totalLatency += r.LatencyMs
		hadToolCall = hadToolCall || r.HadToolCall
		if r.Success {
			success, successRounds, lastErrType, lastErrDetail = true, successRounds+1, "none", ""
			lastFailureGatewayRateLimited = false
			slog.Info("credential_selfcheck_worker: model ok", "credential_id", credentialID, "model", model, "strategy", strategy, "latency_ms", r.LatencyMs)
			break
		}
		lastErrType, lastErrDetail = r.ErrType, r.ErrDetail
		lastFailureGatewayRateLimited = r.GatewayRateLimited
		slog.Warn("credential_selfcheck_worker: model failed", "credential_id", credentialID, "model", model, "strategy", strategy, "err_type", r.ErrType)
		// A local gateway transport/admission failure means the request did not
		// provide evidence about this credential. Every fallback round would
		// repeat the same local failure, so stop the run immediately.
		if isSelfcheckGatewayOnlyError(r.ErrType) {
			slog.Warn("credential_selfcheck_worker: gateway-only failure, aborting remaining candidates this cycle",
				"credential_id", credentialID, "candidates_suppressed", len(models)-i-1)
			break
		}
		// P0-3 abort: a rate-limit rejection means this credential (or the
		// self-check key itself) is throttled for the whole cycle — walking
		// the remaining candidates only amplifies the load and feeds the
		// failure matrix. Terminate the fallback loop for this cycle.
		if r.RateLimited && ratelimitAbort {
			slog.Warn("credential_selfcheck_worker: rate-limited, aborting remaining candidates this cycle",
				"credential_id", credentialID, "model", model, "err_detail", r.ErrDetail, "candidates_suppressed", len(models)-i-1)
			break
		}
	}
	// Inter-cycle memory is reserved for this gateway's shared-key admission
	// response. Provider/unknown 429s are scoped to the current credential run.
	w.lastCycleGatewayRateLimited = w.gatewayRateLimitedInRun && ratelimitAbort
	status := "success"
	if !success {
		status = "failed"
	}
	avgLatency := 0
	if totalRounds > 0 {
		avgLatency = totalLatency / totalRounds
	}
	if err := w.finalizeRun(ctx, runID, startedAt, status, pick.strategy, totalRounds, successRounds, hadToolCall, totalTokens, avgLatency, selfcheckPersistedErrorType(lastErrType), lastErrDetail, attempted); err != nil {
		return fmt.Errorf("finalize run: %w", err)
	}
	lastModel := ""
	if len(attempted) > 0 {
		lastModel = attempted[len(attempted)-1]
	}
	var statusWriteErr error
	// The shared-key bit is scoped to the final failed round. A preceding
	// gateway 429 must not hide later credential evidence when the legacy
	// fallback walk is enabled.
	if err := w.updateCredentialSelfcheckStatus(ctx, credentialID, success, avgLatency, lastModel, lastErrType, lastErrDetail, startedAt, lastFailureGatewayRateLimited); err != nil {
		statusWriteErr = fmt.Errorf("update credential status: %w", err)
		slog.Warn("credential_selfcheck: credential status write failed", "credential_id", credentialID, "error", err)
		if rerr := w.requeueSelfcheckRun(ctx, runID); rerr != nil {
			slog.Warn("credential_selfcheck: failed to requeue after status write failure", "credential_id", credentialID, "run_id", runID, "error", rerr)
		}
	}
	if err := w.auditToSystemProbeRuns(ctx, runID, credentialID, pick.models, startedAt, status); err != nil {
		slog.Warn("credential_selfcheck: audit write failed", "credential_id", credentialID, "error", err)
	}
	if status == "failed" {
		w.publishSelfcheck(credentialID, runID, "fail")
	} else {
		w.publishSelfcheck(credentialID, runID, "ok")
	}
	if statusWriteErr != nil {
		return statusWriteErr
	}
	return nil
}

func (w *CredentialSelfcheckWorker) requeueSelfcheckRun(ctx context.Context, runID int64) error {
	// The status write may have failed because the worker context expired. Keep
	// the retry marker independent of that request context so a finalized run
	// does not silently become a 15-minute hole in the credential rotation.
	queryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_, err := w.db.Exec(queryCtx, `
		UPDATE self_check_runs
		SET completed_at = NULL, status = 'retrying'
		WHERE id = $1 AND completed_at IS NOT NULL`, runID)
	return err
}

// selfcheckCredentialStatusSQL mirrors the credential health/probe bookkeeping
// used by the other probe workers, while deliberately leaving availability,
// quota, reason, and shared state-transition ownership to their existing
// writers. The candidate CTE captures whether health evidence was older than
// the selfcheck before the UPDATE. Health fields change only for that stale
// health row when the round produced a positive health verdict, while probe
// cadence fields still record every executed selfcheck. Inconclusive rounds
// therefore remain observation-only and cannot refresh the health timestamp
// used by recovery. This avoids suppressing selfcheck bookkeeping after
// MarkNodeProbeHealthy's own write-through while preserving a newer external
// health verdict. state_updated_at is deliberately not used as a freshness
// guard because the selfcheck's own routing write-through advances it before
// this bookkeeping statement runs.
const selfcheckCredentialStatusSQL = `
	WITH candidate AS (
		SELECT id,
		       COALESCE(health_checked_at, to_timestamp(0)) < $7::timestamptz AS health_is_stale,
		       NULLIF($2::text, '') IS NOT NULL AS has_health_evidence
		FROM credentials
		WHERE id = $1
		  AND COALESCE(manual_disabled, FALSE) = FALSE
		  AND (lifecycle_status = 'active' OR
		       (lifecycle_status = 'disabled' AND auto_disabled_at IS NOT NULL))
		  AND COALESCE(state_reason_code, '') <> 'balance_floor'
		FOR UPDATE
	), updated AS (
		UPDATE credentials c
		SET health_status = CASE
			WHEN candidate.health_is_stale AND candidate.has_health_evidence THEN $2
		        ELSE c.health_status
		    END,
		    health_error = CASE
		        WHEN candidate.health_is_stale AND candidate.has_health_evidence THEN NULLIF($3::text, '')
		        ELSE c.health_error
		    END,
		    health_checked_at = CASE
		        WHEN candidate.health_is_stale AND candidate.has_health_evidence THEN NOW()
		        ELSE c.health_checked_at
		    END,
		    health_source = CASE
		        WHEN candidate.health_is_stale AND candidate.has_health_evidence THEN 'probe'
		        ELSE c.health_source
		    END,
		    health_latency_ms = CASE
		        WHEN candidate.health_is_stale AND candidate.has_health_evidence THEN $4
		        ELSE c.health_latency_ms
		    END,
		    health_probe_model = CASE
		        WHEN candidate.health_is_stale AND candidate.has_health_evidence THEN NULLIF($5::text, '')
		        ELSE c.health_probe_model
		    END,
		    last_probe_at = NOW(),
		    last_probe_success = $6,
		    probe_consecutive_failures = CASE
		        WHEN $6 THEN 0
		        ELSE COALESCE(c.probe_consecutive_failures, 0) + 1
		    END
		FROM candidate
		WHERE c.id = candidate.id
		RETURNING candidate.health_is_stale AND candidate.has_health_evidence AS health_is_stale
	)
	SELECT COALESCE(bool_or(health_is_stale), FALSE), COUNT(*) > 0
	FROM updated`

func selfcheckHealthStatus(success bool, errType string) string {
	if success {
		return "healthy"
	}
	if isSelfcheckGatewayOnlyError(errType) {
		// The selfcheck talks to the local gateway. A transport timeout,
		// listener failure, or rejected selfcheck API key is gateway evidence,
		// not evidence about the pinned upstream credential. Demoting every
		// credential on those failures would turn one gateway outage into a
		// fleet-wide routing outage.
		return ""
	}
	switch errType {
	case string(errorsx.KindNetwork), string(errorsx.KindAuth), string(errorsx.KindAuthRevoked):
		return "unreachable"
	default:
		// A rate limit, quota, model, or malformed-response failure is only
		// observation evidence. Return an empty status so the SQL records probe
		// cadence while preserving the existing credential health surface.
		return ""
	}
}

func isSelfcheckGatewayOnlyError(errType string) bool {
	switch errType {
	case "timeout", "http_000", credentialSelfcheckGatewayAuthError, credentialSelfcheckGatewayInternalError:
		return true
	default:
		return false
	}
}

func (w *CredentialSelfcheckWorker) updateCredentialSelfcheckStatus(
	ctx context.Context,
	credentialID int,
	success bool,
	latencyMs int,
	model string,
	errType string,
	errDetail string,
	evidenceAt time.Time,
	gatewayOnly bool,
) error {
	if !success && (gatewayOnly || isSelfcheckGatewayOnlyError(errType)) {
		// No upstream request reached the pinned credential. Do not advance
		// health_checked_at or the quota-probe backoff fields, because those
		// timestamps are evidence gates used by credential recovery. The
		// self_check_runs row still records the gateway failure for diagnosis.
		slog.Warn("credential_selfcheck_worker: skipping credential status for gateway-only failure",
			"credential_id", credentialID, "err_type", errType)
		return nil
	}
	healthStatus := selfcheckHealthStatus(success, errType)
	if success {
		errDetail = ""
	}
	statusCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, healthUpdated, err := writeCredentialSelfcheckStatus(statusCtx, w.db, selfcheckCredentialStatusSQL,
		credentialID, healthStatus, errDetail, latencyMs, model, success, evidenceAt)
	if err != nil {
		return err
	}
	if result.ZeroRows {
		slog.Warn("credential_selfcheck_worker: credential status write skipped",
			"credential_id", credentialID, "reason", "newer state or protected credential")
	}
	if result.Rows > 0 && healthUpdated && healthStatus != "" {
		if healthStatus == "unreachable" && w.invalidateCandidateCacheDemoting != nil {
			w.invalidateCandidateCacheDemoting(credentialID)
		} else if w.invalidateCandidateCache != nil {
			w.invalidateCandidateCache(credentialID)
		}
	}
	return nil
}

// writeCredentialSelfcheckStatus keeps the selfcheck-specific CTE result
// visible to the caller. The first returned column says whether health fields
// were updated, and the second says whether probe bookkeeping matched a row.
// Both signals are needed to avoid marking stale reserve plans when a newer
// health verdict won the optimistic race.
func writeCredentialSelfcheckStatus(
	ctx context.Context,
	db credentialSelfcheckDB,
	sql string,
	args ...any,
) (probeStatusWriteResult, bool, error) {
	result := probeStatusWriteResult{}
	if db == nil {
		err := fmt.Errorf("credential selfcheck status write: nil db pool")
		nodeProbeStatusWriteTotal.WithLabelValues("credential_selfcheck", "error").Inc()
		nodeProbeStatusWriteErrorTotal.WithLabelValues("credential_selfcheck").Inc()
		return result, false, err
	}
	var healthUpdated, wrote bool
	if err := db.QueryRow(ctx, sql, args...).Scan(&healthUpdated, &wrote); err != nil {
		nodeProbeStatusWriteTotal.WithLabelValues("credential_selfcheck", "error").Inc()
		nodeProbeStatusWriteErrorTotal.WithLabelValues("credential_selfcheck").Inc()
		slog.Warn("credential_selfcheck_worker: credential status write failed", "error", err)
		return result, false, err
	}
	if !wrote {
		result.ZeroRows = true
		nodeProbeStatusWriteTotal.WithLabelValues("credential_selfcheck", "zero_rows").Inc()
		return result, false, nil
	}
	result.Rows = 1
	nodeProbeStatusWriteTotal.WithLabelValues("credential_selfcheck", "ok").Inc()
	return result, healthUpdated, nil
}

type pickModelsResult struct {
	models   []string
	strategy string // "featured" | "recent" | "fallback"
}

type selfcheckBinding struct {
	raw          string
	standardized string
}

// pickModels selects one primary whose raw or standardized identity is present
// in featured ∪ recent. Due automatic failed bindings are the only appendages.
func (w *CredentialSelfcheckWorker) pickModels(ctx context.Context, credentialID int) (pickModelsResult, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var tenant string
	if err := w.db.QueryRow(queryCtx, `
		SELECT c.tenant_id
		FROM credentials c JOIN providers p ON p.id = c.provider_id
		WHERE c.id = $1
		  AND COALESCE(c.status, 'active') = 'active'
		  AND COALESCE(c.lifecycle_status, 'active') = 'active'
		  AND COALESCE(c.manual_disabled, FALSE) = FALSE
		  AND COALESCE(p.enabled, FALSE) = TRUE
		  AND COALESCE(p.manual_disabled, FALSE) = FALSE`, credentialID).Scan(&tenant); err != nil {
		if err == pgx.ErrNoRows {
			return pickModelsResult{}, nil
		}
		return pickModelsResult{}, err
	}
	bindings, err := w.selfcheckBindings(queryCtx, credentialID, true)
	if err != nil {
		return pickModelsResult{}, err
	}
	failed, err := w.selfcheckBindings(queryCtx, credentialID, false)
	if err != nil {
		return pickModelsResult{}, err
	}
	featured, err := w.selfcheckFeatured(queryCtx, tenant)
	if err != nil {
		return pickModelsResult{}, err
	}
	// 2026-09-22 审计修正（探测量策略 INV-3）：shared Redis 榜单 TTL=7 天
	// （recentmodels.TTL，tenant 级），直接选主模型可能选中 4-7 天前用过的
	// 模型，越出"3 天内使用过"的探测范围。先按本凭据 3 天业务使用集合收窄
	// （查询失败 fail-open 保留原榜单，与必要性门禁同姿态）。
	recent := w.recentInUsageWindow(queryCtx, credentialID, tenant, recentmodels.Read(queryCtx, w.redis, tenant, 10))
	primary, strategy := selectSelfcheckPrimary(bindings, featured, recent)
	if primary == "" {
		recent, err := w.selfcheckRecentFallback(queryCtx, credentialID, tenant)
		if err != nil {
			return pickModelsResult{}, err
		}
		primary, strategy = selectSelfcheckPrimary(bindings, featured, recent)
	}
	out := make([]string, 0, 1+len(failed))
	seen := make(map[string]struct{}, 1+len(failed))
	if primary == "" {
		strategy = "failed_model"
	} else {
		out = append(out, primary)
		seen[recentmodels.Normalize(primary)] = struct{}{}
	}
	for _, binding := range failed {
		key := recentmodels.Normalize(binding.raw)
		if key == "" {
			key = recentmodels.Normalize(binding.standardized)
		}
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, binding.raw)
	}
	return pickModelsResult{models: out, strategy: strategy}, nil
}

func (w *CredentialSelfcheckWorker) selfcheckBindings(ctx context.Context, credentialID int, available bool) ([]selfcheckBinding, error) {
	rows, err := w.db.Query(ctx, `
		SELECT DISTINCT pm.raw_model_name, COALESCE(pm.standardized_name, pm.raw_model_name)
		FROM credentials c
		JOIN providers p ON p.id = c.provider_id
		JOIN credential_model_bindings cmb ON cmb.credential_id = c.id
		JOIN provider_models pm ON pm.id = cmb.provider_model_id
		WHERE c.id = $1
		  AND COALESCE(c.status, 'active') = 'active'
		  AND COALESCE(c.lifecycle_status, 'active') = 'active'
		  AND COALESCE(c.manual_disabled, FALSE) = FALSE
		  AND COALESCE(p.enabled, FALSE) = TRUE
		  AND COALESCE(p.manual_disabled, FALSE) = FALSE
		  AND COALESCE(cmb.available, FALSE) = $2
		  AND COALESCE(cmb.unavailable_reason, '') NOT LIKE 'manual%'
		  AND COALESCE(cmb.admin_protected, FALSE) = FALSE
		  AND ($2 = TRUE OR cmb.unavailable_recover_at IS NOT NULL AND cmb.unavailable_recover_at <= now())
		  AND ($2 = FALSE OR EXISTS (
			SELECT 1 FROM v_routable_credential_models v
			WHERE v.binding_id = cmb.id AND v.is_routable = TRUE
		  ))
		ORDER BY COALESCE(pm.standardized_name, pm.raw_model_name), pm.raw_model_name`, credentialID, available)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]selfcheckBinding, 0)
	for rows.Next() {
		var binding selfcheckBinding
		if err := rows.Scan(&binding.raw, &binding.standardized); err != nil {
			return nil, err
		}
		if binding.raw != "" {
			out = append(out, binding)
		}
	}
	return out, rows.Err()
}

// selfcheckFeatured returns the static featured model set for primary-model
// selection. ★ 2026-11-11（断链⑦）：与 model_tier/watchdog 统一为双源
// （routing_policy ∪ models_canonical.featured）+ raw 变体展开 —— 此前只读
// routing_policy 裸名 ⇒ 命名空间形态绑定（z-ai/glm-5.3-flash 等）在深度
// 自检里永远选不上 featured primary，与探针分层口径分叉。
func (w *CredentialSelfcheckWorker) selfcheckFeatured(ctx context.Context, tenant string) ([]string, error) {
	return QueryStaticFeaturedModels(ctx, w.db, tenant)
}

// recentInUsageWindow narrows the shared seven-day Redis ranking (tenant-scoped,
// recentmodels.TTL=7d) to models with real (non-probe) business traffic on THIS
// credential within the 24h probe scope window (探测量策略 INV-3). An empty
// in-window result means the ranking carries nothing policy-probeable; the
// caller then falls through to the 24h DB fallback. Query errors fail OPEN
// (ranking kept as-is) — same posture as the necessity gate: this is an
// optimization over a verification probe already bounded to one per run.
func (w *CredentialSelfcheckWorker) recentInUsageWindow(ctx context.Context, credentialID int, tenant string, recent []recentmodels.Entry) []recentmodels.Entry {
	if len(recent) == 0 {
		return recent
	}
	used, err := w.recentUsageModels(ctx, credentialID, tenant)
	if err != nil {
		slog.Debug("credential_selfcheck_worker: 24h usage filter unavailable, keeping shared ranking",
			"credential_id", credentialID, "error", err)
		return recent
	}
	return filterRecentEntriesByUsage(recent, used)
}

// recentUsageModels returns the normalized set of models with successful
// business (non-probe) traffic on the credential within probeUsageWindowInterval
// (24 hours). Normalization matches recentmodels.Normalize so ZSET members and
// client_model variants compare equal.
func (w *CredentialSelfcheckWorker) recentUsageModels(ctx context.Context, credentialID int, tenant string) (map[string]struct{}, error) {
	rows, err := w.db.Query(ctx, `
		SELECT DISTINCT rl.client_model
		-- ★ 890（v1 族退役）：源换成会话族热腿（v1 热表已 DROP）。
		-- 窗口 3 天 ≫ hot 保留期 8h，v1 侧本来就只看得到最近 8h ⇒ 口径不变。
		-- rl.client_model 在会话族里同名同义（来自 session_turn_details）。
		FROM `+db.SessionFamilyTurnsHotSourceSQL()+` rl
		WHERE rl.credential_id = $1
		  AND rl.tenant_id = $2
		  AND rl.ts >= now() - `+probeUsageWindowInterval+`
		  AND rl.success = TRUE
		  -- 会话族没有 quality_flags ⇒ 用会话族那条探针排除谓词。
		  AND `+fmt.Sprintf(probeTrafficExclusionPredicateSession, "rl", "rl", "rl")+`
		  AND COALESCE(rl.client_model, '') <> ''`, credentialID, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]struct{})
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			continue
		}
		if n := recentmodels.Normalize(m); n != "" {
			out[n] = struct{}{}
		}
	}
	return out, rows.Err()
}

// filterRecentEntriesByUsage keeps only ranking entries whose normalized model
// is in the in-window usage set (pure — unit-testable without a database).
func filterRecentEntriesByUsage(recent []recentmodels.Entry, used map[string]struct{}) []recentmodels.Entry {
	if len(recent) == 0 || len(used) == 0 {
		return nil
	}
	out := make([]recentmodels.Entry, 0, len(recent))
	for _, entry := range recent {
		if _, ok := used[recentmodels.Normalize(entry.Model)]; ok {
			out = append(out, entry)
		}
	}
	return out
}

func (w *CredentialSelfcheckWorker) selfcheckRecentFallback(ctx context.Context, credentialID int, tenant string) ([]recentmodels.Entry, error) {
	rows, err := w.db.Query(ctx, `
		SELECT model, COUNT(*)::int AS count
		FROM (
			SELECT COALESCE(mc.canonical_name, mc2.canonical_name, rl.client_model) AS model
			-- ★ 890（v1 族退役）：源换成会话族热腿（v1 热表已 DROP）。
			-- 窗口 3 天 ≫ hot 保留期 8h，v1 侧本来就只看得到最近 8h ⇒ 口径不变。
			FROM `+db.SessionFamilyTurnsHotSourceSQL()+` rl
			LEFT JOIN models_canonical mc ON mc.id = rl.canonical_id
			LEFT JOIN LATERAL (
				SELECT canonical_id FROM model_aliases
				WHERE raw_name = lower(rl.client_model) AND status = 'active' LIMIT 1
			) ma ON TRUE
			LEFT JOIN models_canonical mc2 ON mc2.id = ma.canonical_id
			WHERE rl.credential_id = $1
			  AND rl.tenant_id = $2
			  -- 2026-11-05: 24h usage scope (INV-3; was 3 days / earlier 7 days)
			  AND rl.ts >= now() - `+probeUsageWindowInterval+`
			  AND rl.success = TRUE
			  -- R50: exclusion — the probe gateway round carries no 'probe'
			  -- flag, only the origin arm let it count as usage here.
			  -- ★ 890：会话族没有 quality_flags ⇒ 用会话族那条探针排除谓词。
			  AND `+fmt.Sprintf(probeTrafficExclusionPredicateSession, "rl", "rl", "rl")+`
			  AND COALESCE(rl.client_model, '') <> ''
		) ranked
		GROUP BY model ORDER BY count DESC, model LIMIT 10`, credentialID, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]recentmodels.Entry, 0)
	for rows.Next() {
		var entry recentmodels.Entry
		if err := rows.Scan(&entry.Model, &entry.Count); err != nil {
			return nil, err
		}
		if entry.Model != "" {
			out = append(out, entry)
		}
	}
	return out, rows.Err()
}

func selectSelfcheckPrimary(bindings []selfcheckBinding, featured []string, recent []recentmodels.Entry) (string, string) {
	featuredSet := make(map[string]struct{}, len(featured))
	for _, model := range featured {
		if normalized := recentmodels.Normalize(model); normalized != "" {
			featuredSet[normalized] = struct{}{}
		}
	}
	scores := make(map[string]int, len(recent))
	for _, entry := range recent {
		if normalized := recentmodels.Normalize(entry.Model); normalized != "" && entry.Count > scores[normalized] {
			scores[normalized] = entry.Count
		}
	}
	type candidate struct {
		raw, name string
		score     int
		featured  bool
	}
	var candidates []candidate
	seen := map[string]struct{}{}
	for _, binding := range bindings {
		keys := []string{recentmodels.Normalize(binding.raw), recentmodels.Normalize(binding.standardized)}
		key := keys[0]
		if key == "" {
			key = keys[1]
		}
		if key == "" {
			continue
		}
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		c := candidate{raw: binding.raw, name: binding.standardized}
		if c.name == "" {
			c.name = binding.raw
		}
		for _, alias := range keys {
			if score := scores[alias]; score > c.score {
				c.score = score
			}
			if _, ok := featuredSet[alias]; ok {
				c.featured = true
			}
		}
		if c.featured || c.score > 0 {
			candidates = append(candidates, c)
		}
	}
	if len(candidates) == 0 {
		return "", ""
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		if candidates[i].featured != candidates[j].featured {
			return candidates[i].featured
		}
		if candidates[i].name != candidates[j].name {
			return candidates[i].name < candidates[j].name
		}
		return candidates[i].raw < candidates[j].raw
	})
	strategy := "recent"
	if candidates[0].featured {
		strategy = "featured"
	}
	return candidates[0].raw, strategy
}

type credentialSelfcheckRound struct {
	Success     bool
	HadToolCall bool
	Tokens      int
	LatencyMs   int
	HTTPCode    int
	ErrType     string
	ErrDetail   string
	// RateLimited is the P0-3 abort signal: the round failed with a
	// rate-limit rejection (gateway 429 / gw_rpm_exceeded / key_throttled).
	// runOne terminates the credential's remaining candidates on sight.
	RateLimited bool
	// GatewayRateLimited distinguishes the gateway's own shared-key admission
	// from a provider 429. Only the former may seed inter-cycle worker state.
	GatewayRateLimited bool
}

const (
	credentialSelfcheckGatewayAuthError     = "gateway_auth"
	credentialSelfcheckGatewayInternalError = "gateway_internal"
)

// selfcheckPersistedErrorType keeps worker-internal gateway classifications
// inside the canonical self_check_runs.error_type CHECK constraint. The
// in-memory gateway-only values remain available to protect credential health
// state, while the durable run uses the existing worker-only internal bucket.
func selfcheckPersistedErrorType(errType string) string {
	if isSelfcheckGatewayOnlyError(errType) {
		return "internal"
	}
	return errType
}

func isSelfcheckGatewayAuthResponse(status int, body []byte) bool {
	if status != http.StatusUnauthorized {
		return false
	}
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return false
	}
	code := envelope.Error.Code
	if code == "" {
		code = envelope.Code
	}
	return code == "invalid_key" || code == "missing_key"
}

func isSelfcheckGatewayOnlyResponse(status int, body []byte) bool {
	if status < http.StatusInternalServerError {
		return false
	}
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(envelope.Error.Code))
	if code == "" {
		code = strings.ToLower(strings.TrimSpace(envelope.Code))
	}
	if code == "" {
		return false
	}
	switch code {
	case "internal_panic", "routing_database_error", "routing_schema_error", "executor_unavailable":
		return true
	default:
		return strings.HasPrefix(code, "gw_") ||
			strings.HasPrefix(code, "gateway_") ||
			strings.HasPrefix(code, "routing_") ||
			strings.HasPrefix(code, "executor_")
	}
}

// isSelfcheckRateLimit reports whether the round's failure is a rate-limit
// rejection — the P0-3 abort trigger. HTTP 429 covers both the gateway's own
// limiter (gw_rpm_exceeded / gw_key_throttled early-exits surface as 429 with
// a rate_limit_error body) and an upstream 429 passed through the pinned
// credential; the classified kind and detail markers catch deployments that
// surface the same throttles on a non-429 status.
func isSelfcheckRateLimit(status int, errType, detail string) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	if errType == string(errorsx.KindRateLimit) {
		return true
	}
	for _, marker := range []string{"gw_rpm_exceeded", "gw_key_throttled", "key_throttled", "rate_limit_exceeded"} {
		if strings.Contains(detail, marker) {
			return true
		}
	}
	return false
}

func (w *CredentialSelfcheckWorker) doRequest(ctx context.Context, credentialID int, model string) credentialSelfcheckRound {
	pingBody, _ := json.Marshal(map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": "ping"}}, "max_tokens": providercap.ProbePingMaxTokens})
	r := w.doHTTP(ctx, credentialID, model, string(pingBody), false)
	if !r.Success {
		return r
	}
	toolBody, _ := json.Marshal(map[string]any{"model": model, "messages": []map[string]any{{"role": "user", "content": "用 get_current_time 工具查询当前北京时间，只调用工具，不要输出其他。"}}, "max_tokens": 64, "tools": []map[string]any{selfCheckToolDef}})
	return w.doHTTP(ctx, credentialID, model, string(toolBody), true)
}

func (w *CredentialSelfcheckWorker) doHTTP(ctx context.Context, credentialID int, model, body string, expectTool bool) credentialSelfcheckRound {
	r := credentialSelfcheckRound{ErrType: "none"}
	if credentialID <= 0 {
		r.ErrType, r.ErrDetail = "unattributed", "credential_selfcheck: missing credential_id for pin; refusing to attribute"
		return r
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.baseURL+"/chat/completions", strings.NewReader(body))
	if err != nil {
		r.ErrType, r.ErrDetail = credentialSelfcheckGatewayInternalError, err.Error()
		w.gatewayOnlyFailureInRun = true
		return r
	}
	req.Header.Set("Authorization", "Bearer "+w.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-LLM-Origin-Stage", "self_check")
	req.Header.Set("X-LLM-Origin-Actor", "credential-selfcheck-worker")
	req.Header.Set("X-LLM-Pin-Credential", strconv.Itoa(credentialID))
	if v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_EGRESS_IP")); v != "" {
		req.Header.Set("X-Real-IP", v)
	}
	if v := strings.TrimSpace(os.Getenv("LLM_GATEWAY_EGRESS_FORWARDED_FOR")); v != "" {
		req.Header.Set("X-Forwarded-For", v)
	}
	start := time.Now()
	resp, err := w.client.Do(req)
	r.LatencyMs = int(time.Since(start).Milliseconds())
	if err != nil {
		if ctx.Err() != nil {
			r.ErrType, r.ErrDetail = "timeout", "context cancelled"
		} else {
			r.ErrType, r.ErrDetail = "http_000", err.Error()
		}
		w.gatewayOnlyFailureInRun = true
		return r
	}
	defer resp.Body.Close()
	r.HTTPCode = resp.StatusCode
	r.GatewayRateLimited = resp.Header.Get(ratelimit.GatewayRateLimitScopeHeader) == ratelimit.GatewayRateLimitScopeSharedKey
	buf := make([]byte, 8192)
	n, _ := resp.Body.Read(buf)
	if resp.StatusCode != http.StatusOK {
		body := buf[:n]
		r.ErrType = string(errorsx.ClassifyErrorWithBody(resp.StatusCode, body))
		r.ErrDetail = truncateStrSC(string(body), 200)
		if isSelfcheckGatewayAuthResponse(resp.StatusCode, body) {
			r.ErrType = credentialSelfcheckGatewayAuthError
		}
		if isSelfcheckGatewayOnlyResponse(resp.StatusCode, body) {
			r.ErrType = credentialSelfcheckGatewayInternalError
		}
		if isSelfcheckGatewayOnlyError(r.ErrType) {
			w.gatewayOnlyFailureInRun = true
		}
		if isSelfcheckRateLimit(resp.StatusCode, r.ErrType, r.ErrDetail) {
			r.RateLimited = true
			w.gatewayRateLimitedInRun = w.gatewayRateLimitedInRun || r.GatewayRateLimited
		}
		return r
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					ID string `json:"id"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(buf[:n], &parsed); err != nil {
		r.ErrType, r.ErrDetail = "parse_error", "json unmarshal failed: "+err.Error()
		return r
	}
	if len(parsed.Choices) == 0 {
		r.ErrType, r.ErrDetail = "empty_response", "no choices in response"
		return r
	}
	r.Success, r.Tokens = true, parsed.Usage.TotalTokens
	r.HadToolCall = len(parsed.Choices[0].Message.ToolCalls) > 0
	if expectTool && !r.HadToolCall {
		slog.Info("credential_selfcheck_worker: expected tool call but model did not call", "model", model)
	}
	return r
}

func (w *CredentialSelfcheckWorker) insertRun(ctx context.Context, credentialID int, startedAt time.Time, attemptCount int) (int64, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var id int64
	err := w.db.QueryRow(queryCtx, `INSERT INTO self_check_runs (model_name, started_at, status, tenant_id) VALUES ($1, $2, 'running', 'default') RETURNING id`, fmt.Sprintf("cred-%d", credentialID), startedAt).Scan(&id)
	return id, err
}

func (w *CredentialSelfcheckWorker) finalizeRun(ctx context.Context, runID int64, startedAt time.Time, status, strategy string, roundsTotal, roundsSuccess int, hadToolCall bool, totalTokens, avgLatency int, errType, errDetail string, attempted []string) error {
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	attemptedJSON, _ := json.Marshal(attempted)
	completedAt := time.Now()
	_, err := w.db.Exec(queryCtx, `
		UPDATE self_check_runs SET completed_at = $2, duration_ms = $3, status = $4,
			rounds_total = $5, rounds_success = $6, had_tool_call = $7, total_tokens = $8,
			avg_latency_ms = $9, error_type = $10, error_detail = $11,
			selection_strategy = $12, attempted_models = $13::text::jsonb WHERE id = $1`,
		runID, completedAt, int(completedAt.Sub(startedAt).Milliseconds()), status, roundsTotal, roundsSuccess, hadToolCall, totalTokens, avgLatency, errType, errDetail, strategy, string(attemptedJSON))
	return err
}

func (w *CredentialSelfcheckWorker) auditToSystemProbeRuns(ctx context.Context, taskID int64, credentialID int, models []string, startedAt time.Time, status string) error {
	if len(models) == 0 {
		return nil
	}
	probeStatus := "success"
	if status == "failed" {
		probeStatus = "failed"
	}
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := w.db.Exec(queryCtx, `
		INSERT INTO system_probe_runs (task_id, task_type, automaticity, credential_id, raw_model, source, worker_id, status, started_at, finished_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		taskID, "chat_tool", "automatic", credentialID, models[0], "legacy_selfcheck", "credential-selfcheck-worker", probeStatus, startedAt, time.Now())
	return err
}
