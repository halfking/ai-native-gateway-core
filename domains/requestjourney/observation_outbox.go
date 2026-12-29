package requestjourney

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	defaultObservationOutboxLease        = time.Minute
	defaultObservationOutboxPollInterval = time.Second
	defaultObservationOutboxBatch        = 32
	// 2026-12-28（full L7 积压收口 · Phase 12 ②）：积压存在时每轮 claim 满批
	// 就立即继续下一轮并把批量翻倍，直到该上限；队列排空后回落到默认批量与
	// pollInterval。旧形态固定 1s 轮询 + 32/批（认领上限 ≈4.8 行/s vs 到达峰值
	// 55.3 行/s）会让 211 的 138 万行积压自我维持。
	maxObservationOutboxBatch = 256
	// claim 失败日志限频：DB 不可用时不至于每个 tick 刷一行。
	observationOutboxClaimErrorLogInterval = 30 * time.Second
	// 2026-12-29（12h 修订审计轮）：租约回收的独立节拍（每 N 轮 claim 跑一次）。
	// ★ 存在理由：租约查询**不能**只挂在 due 批量的余量上（★ due 满批时租约
	// 查询不执行 ⇒ 过期租约的 processing 行永久滞留 ★）；但也**不能**每次都跑
	// （★ 211 索引膨胀时 lease 分支空扫 16s、单次 claim 25s ★）⇒ 折中为
	// 固定节拍 + 独立配额（★ 默认 pollInterval 1s ⇒ 约每 10s 回收一次 ★）。
	observationOutboxLeaseSweepRounds = 10
)

// observationOutboxDB is deliberately the small transactional surface needed
// to make a RequestJourney observation durable before its projections run.
type observationOutboxDB interface {
	Begin(context.Context) (pgx.Tx, error)
}

type journeyEventTxWriter interface {
	ApplyTx(context.Context, pgx.Tx, JourneyEvent) error
}

type claimedObservation struct {
	ID                int64
	Event             JourneyEvent
	Owner             string
	ClaimUntil        time.Time
	ClaimFencingToken int64
	Attempts          int
	PayloadHash       string
}

// ObservationOutbox is a PostgreSQL-backed write-ahead queue for journey
// events. The event reaches the outbox before the asynchronous PostgreSQL and
// Redis projections; the row remains until both idempotent projections succeed.
type ObservationOutbox struct {
	db    observationOutboxDB
	pg    journeyEventWriter
	redis journeyEventWriter
	owner string
	clock func() time.Time

	lease        time.Duration
	pollInterval time.Duration
	batch        int

	lifecycleMu sync.Mutex
	started     bool
	stopped     bool
	stop        chan struct{}
	done        chan struct{}
	workerCtx   context.Context
	cancel      context.CancelFunc

	// claimErrMu guards lastClaimErrLog for the rate-limited claim-failure warn.
	claimErrMu      sync.Mutex
	lastClaimErrLog time.Time

	// leaseSweepRounds counts claim rounds for the independent lease-reclaim
	// cadence (2026-12-29 12h audit round). It is atomic because RunOnce may
	// be driven by the worker goroutine and by direct callers alike.
	leaseSweepRounds atomic.Int64
}

// NewObservationOutbox constructs the durable write-ahead queue used by a
// Recorder in PostgreSQL-backed deployments. It returns nil when the required
// database or PostgreSQL projector is unavailable; callers can then retain the
// memory-only recorder mode.
func NewObservationOutbox(db observationOutboxDB, pg, redis journeyEventWriter, owner string) *ObservationOutbox {
	if db == nil || pg == nil {
		return nil
	}
	if owner == "" {
		owner = "request-journey-observer"
	}
	workerCtx, cancel := context.WithCancel(context.Background())
	return &ObservationOutbox{
		db: db, pg: pg, redis: redis, owner: owner, clock: time.Now,
		lease: defaultObservationOutboxLease, pollInterval: defaultObservationOutboxPollInterval,
		batch: defaultObservationOutboxBatch, stop: make(chan struct{}), done: make(chan struct{}),
		workerCtx: workerCtx, cancel: cancel,
	}
}

// Start begins the immediate-and-periodic outbox delivery worker. It is
// idempotent; a closed outbox is terminal and cannot be restarted.
func (o *ObservationOutbox) Start() {
	if o == nil {
		return
	}
	o.lifecycleMu.Lock()
	if o.started || o.stopped {
		o.lifecycleMu.Unlock()
		return
	}
	o.started = true
	o.lifecycleMu.Unlock()

	go func() {
		defer close(o.done)
		limit := o.baseBatch()
		for {
			if o.workerCtx.Err() != nil {
				return
			}
			claimed := o.runOnceWithLimit(o.workerCtx, limit)
			nextLimit, backlogged := observationOutboxNextDrainLimit(limit, claimed, o.baseBatch(), maxObservationOutboxBatch)
			limit = nextLimit
			if backlogged {
				// 满批 ⇒ 还有到期积压：不等待 pollInterval，立刻继续下一轮
				// （上面的 limit 已按自适应规则翻倍，直到上限）。
				select {
				case <-o.stop:
					return
				case <-o.workerCtx.Done():
					return
				default:
					continue
				}
			}
			timer := time.NewTimer(o.pollInterval)
			select {
			case <-o.stop:
				timer.Stop()
				return
			case <-o.workerCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
}

// baseBatch returns the configured claim batch, defaulting when unset.
func (o *ObservationOutbox) baseBatch() int {
	if o.batch > 0 {
		return o.batch
	}
	return defaultObservationOutboxBatch
}

// observationOutboxNextDrainLimit implements the backlog-adaptive drain
// cadence: a full batch means more due work is waiting, so keep draining
// immediately and double the claim limit up to max; a partial/empty batch
// means the queue is drained, so fall back to the base batch and poll.
func observationOutboxNextDrainLimit(cur, claimed, base, max int) (int, bool) {
	if base <= 0 {
		base = defaultObservationOutboxBatch
	}
	if max < base {
		max = base
	}
	if cur < base {
		cur = base
	}
	if claimed >= cur {
		if cur*2 <= max {
			return cur * 2, true
		}
		return cur, true
	}
	return base, false
}

func setObservationOutboxBypass(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT set_config('app.bypass_rls', 'true', true)`)
	return err
}

// Enqueue commits the durable event before it is reported as accepted. Exact
// replays are idempotent; a different body at the same journey sequence is a
// data conflict rather than an event to silently discard.
func (o *ObservationOutbox) Enqueue(ctx context.Context, event JourneyEvent) error {
	if o == nil || o.db == nil {
		return errors.New("request journey observation outbox is unavailable")
	}
	if err := event.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal request journey observation: %w", err)
	}
	hash := sha256.Sum256(payload)
	payloadHash := hex.EncodeToString(hash[:])
	now := o.clock()

	tx, err := o.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin request journey observation enqueue: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if err := setObservationOutboxBypass(ctx, tx); err != nil {
		return fmt.Errorf("set request journey observation RLS bypass: %w", err)
	}

	tag, err := tx.Exec(ctx, `
		INSERT INTO request_journey_observation_outbox (
			tenant_id, request_id, seq, payload, payload_hash, next_retry_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $6, $6)
		ON CONFLICT (tenant_id, request_id, seq) DO NOTHING`,
		event.TenantID, event.RequestID, event.Seq, string(payload), payloadHash, now)

	if err != nil {
		return fmt.Errorf("enqueue request journey observation: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var existingHash string
		if err := tx.QueryRow(ctx, `
			SELECT payload_hash
			FROM request_journey_observation_outbox
			WHERE tenant_id=$1 AND request_id=$2 AND seq=$3
			FOR UPDATE`, event.TenantID, event.RequestID, event.Seq).Scan(&existingHash); err != nil {
			return fmt.Errorf("load existing request journey observation: %w", err)
		}
		if existingHash != payloadHash {
			return fmt.Errorf("%w: seq %d", ErrSequenceConflict, event.Seq)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit request journey observation enqueue: %w", err)
	}
	return nil
}

// RunOnce claims all currently due observations up to the configured batch and
// drives their PostgreSQL then Redis projections. Errors leave a durable row
// with backoff for a later process to retry. It returns the number of rows
// claimed in this round (a full batch signals a remaining backlog to Start's
// adaptive drain loop).
func (o *ObservationOutbox) RunOnce(ctx context.Context) int {
	return o.runOnceWithLimit(ctx, o.baseBatch())
}

func (o *ObservationOutbox) runOnceWithLimit(ctx context.Context, limit int) int {
	if o == nil || ctx == nil || ctx.Err() != nil {
		return 0
	}
	if limit <= 0 {
		limit = o.baseBatch()
	}
	claims, err := o.claimLimit(ctx, "", "", 0, false, limit)
	if err != nil {
		// 2026-12-28（Phase 12 ③）：旧实现这里静默 return，claim 查询退化
		// （6.69s/次）或 DB 故障在指标与日志里都不可见。改为限频 WARN +
		// 计数指标，并保持轮询继续。
		o.noteClaimFailure(err)
		return 0
	}
	for _, claim := range claims {
		if err := o.deliver(ctx, claim); err != nil {
			_ = o.release(ctx, claim, err)
		}
	}
	return len(claims)
}

// noteClaimFailure records and logs a failed claim, at most one warn per
// observationOutboxClaimErrorLogInterval.
func (o *ObservationOutbox) noteClaimFailure(err error) {
	recordObservationOutboxClaimFailure()
	now := o.clock()
	o.claimErrMu.Lock()
	if !o.lastClaimErrLog.IsZero() && now.Sub(o.lastClaimErrLog) < observationOutboxClaimErrorLogInterval {
		o.claimErrMu.Unlock()
		return
	}
	o.lastClaimErrLog = now
	o.claimErrMu.Unlock()
	slog.Warn("request journey observation outbox claim failed",
		"owner", o.owner,
		"error", err,
	)
}

// Replay claims a specific durable observation using the same lease and
// delivery path as normal recovery. Empty selectors are rejected to prevent a
// broad accidental replay.
func (o *ObservationOutbox) Replay(ctx context.Context, tenantID, requestID string, seq int64) error {
	if tenantID == "" || requestID == "" || seq <= 0 {
		return errors.New("request journey observation replay requires tenant_id, request_id, and positive seq")
	}
	claims, err := o.claim(ctx, tenantID, requestID, seq, true)
	if err != nil {
		return err
	}
	if len(claims) == 0 {
		return nil
	}
	if err := o.deliver(ctx, claims[0]); err != nil {
		_ = o.release(ctx, claims[0], err)
		return err
	}
	return nil
}

func (o *ObservationOutbox) claim(ctx context.Context, tenantID, requestID string, seq int64, force bool) ([]claimedObservation, error) {
	return o.claimLimit(ctx, tenantID, requestID, seq, force, o.baseBatch())
}

func (o *ObservationOutbox) claimLimit(ctx context.Context, tenantID, requestID string, seq int64, force bool, limit int) ([]claimedObservation, error) {
	if limit <= 0 {
		limit = o.baseBatch()
	}
	now := o.clock()
	tx, err := o.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin request journey observation claim: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if err := setObservationOutboxBypass(ctx, tx); err != nil {
		return nil, fmt.Errorf("set request journey observation RLS bypass: %w", err)
	}

	var claims []claimedObservation
	if force {
		query, args := buildObservationOutboxClaimQuery(now, tenantID, requestID, seq, force, limit)
		claims, err = o.scanClaimRows(ctx, tx, query, args)
		if err != nil {
			return nil, err
		}
	} else {
		// 2026-12-28（第二次修订 · 211 实测纠偏）：上一版把 due/lease 两支
		// 放在同一个 CTE + UNION ALL 里，211 现表索引膨胀（死元组未回收）时
		// planner 两支行都会执行完 —— lease 分支在几乎空集合上空扫 16s，
		// 单次 claim 25s（旧 seq 形状 3s）。改为按需两段查询：先取 due 分支
		// （命中 due 部分索引）；只有不足一批时才用 lease 分支补足（回收过期
		// processing 租约）。两条查询都是单表部分索引 + FOR UPDATE SKIP LOCKED。
		dueQuery, dueArgs := buildObservationOutboxDueClaimQuery(now, tenantID, requestID, seq, limit)
		dueClaims, err := o.scanClaimRows(ctx, tx, dueQuery, dueArgs)
		if err != nil {
			return nil, err
		}
		claims = append(claims, dueClaims...)
		// ★ 2026-12-29（12h 修订审计轮；同日 24h 审计轮复核修正）★：
		//	**lease 查询每轮至多执行一次**，配额 = max(due 余量, 节拍配额)。
		//
		//	旧形状的问题①（12h 审计）：lease 查询只在 `limit - len(dueClaims) > 0`
		//	时才跑 ⇒ due 满批时租约查询根本不执行 ⇒ 租约已过期的 processing 行
		//	永远捞不回来（ack 与 release 都要求 claim_until > now() ⇒ 两条路
		//	都是 0 行）⇒ 行永久滞留 status='processing' ⇒ 而 Enqueue 对
		//	同 (tenant,request,seq) 是 ON CONFLICT DO NOTHING ⇒ 再入队被静默吞掉。
		//	⇒ 12h 修法加了一个「每 N 轮独立节拍 + 独立配额」的**第二段** lease 查询。
		//
		//	旧形状的问题②（24h 审计 PROVEN）：12h 修法把节拍查询**追加**在原有
		//	「due 有余量时补 lease」这段之后 ⇒ 节拍轮且 due 未满时，同一事务里
		//	对同一批 `status='processing' AND claim_until < now` 行查**两次**；
		//	FOR UPDATE SKIP LOCKED 只跳过**他人**持有的锁，本事务自己首次查询
		//	刚锁住的行第二次仍会被选中（此时批量 UPDATE 还没跑，谓词仍真）⇒
		//	claims 出现**重复 id** ⇒ 后续循环对同一行做两次 UPDATE，第二次用
		//	已过期的 fencing token 命中 0 行 ⇒ 返回 `claim lost for id …` ⇒
		//	**整个 claim 事务回滚**（每 N 轮、due 未满且存在过期租约行时必然
		//	触发一次失败 tick）。
		//
		//	修法：合并为**一次** lease 查询，配额取两者较大值 ——
		//	  · due 有余量（非节拍轮）：quota = 余量（与旧行为一致）；
		//	  · due 满批（节拍轮）：余量 0 ⇒ quota = 节拍配额（limit/4，下限 8，
		//	    上限 limit）⇒ 只多一次独立配额查询，不重不漏；
		//	  · 两条件同时成立（due 未满 + 节拍轮）：quota = max(余量, 节拍配额)，
		//	    仍只查一次。
		//	★ 为什么不是「每次都跑满量」★：211 实测 lease 分支空扫 16s/
		//	单次 claim 25s ⇒ 靠节拍 + 小配额控制成本（d15dcdfd61 动机不变）。
		leaseQuota := limit - len(claims)
		if o.leaseSweepRounds.Add(1)%observationOutboxLeaseSweepRounds == 0 {
			sweepQuota := limit / 4
			if sweepQuota < 8 {
				sweepQuota = 8
			}
			if sweepQuota > limit {
				sweepQuota = limit
			}
			if sweepQuota > leaseQuota {
				leaseQuota = sweepQuota
			}
		}
		if leaseQuota > 0 {
			leaseQuery, leaseArgs := buildObservationOutboxLeaseClaimQuery(now, tenantID, requestID, seq, leaseQuota)
			leaseClaims, err := o.scanClaimRows(ctx, tx, leaseQuery, leaseArgs)
			if err != nil {
				return nil, err
			}
			claims = append(claims, leaseClaims...)
		}
	}

	for i := range claims {
		claim := &claims[i]
		claim.Owner = o.owner
		claim.ClaimUntil = now.Add(o.lease)
		previousToken := claim.ClaimFencingToken
		if err := tx.QueryRow(ctx, `
			UPDATE request_journey_observation_outbox
			SET status='processing', claim_owner=$2, claim_until=$3,
				claim_fencing_token=claim_fencing_token+1, attempts=attempts+1, updated_at=$4
			WHERE id=$1 AND claim_fencing_token=$5
			RETURNING claim_fencing_token, attempts`,
			claim.ID, claim.Owner, claim.ClaimUntil, now, previousToken,
		).Scan(&claim.ClaimFencingToken, &claim.Attempts); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, fmt.Errorf("request journey observation claim lost for id %d", claim.ID)
			}
			return nil, fmt.Errorf("claim request journey observation outbox: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit request journey observation claim: %w", err)
	}
	for range claims {
		recordObservationOutboxClaim()
	}
	return claims, nil
}

// scanClaimRows runs one claim SELECT inside the caller's transaction and
// decodes its rows into claimedObservation values.
func (o *ObservationOutbox) scanClaimRows(ctx context.Context, tx pgx.Tx, query string, args []any) ([]claimedObservation, error) {
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("select request journey observation outbox: %w", err)
	}
	var claims []claimedObservation
	for rows.Next() {
		var claim claimedObservation
		var payload []byte
		if err := rows.Scan(&claim.ID, &payload, &claim.PayloadHash, &claim.Attempts, &claim.ClaimFencingToken); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan request journey observation outbox: %w", err)
		}
		if err := json.Unmarshal(payload, &claim.Event); err != nil {
			rows.Close()
			return nil, fmt.Errorf("decode request journey observation outbox: %w", err)
		}
		if err := claim.Event.Validate(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("validate request journey observation outbox: %w", err)
		}
		claims = append(claims, claim)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate request journey observation outbox: %w", err)
	}
	rows.Close()
	return claims, nil
}

// buildObservationOutboxClaimQuery renders the force (Replay) claim SQL used
// to replay one identified observation regardless of due time or lease state.
// Non-force claims go through buildObservationOutboxDueClaimQuery and, only
// when that batch is short, buildObservationOutboxLeaseClaimQuery.
//
// 2026-12-28（Phase 12 ① · full L7 积压收口）：原查询把 pending/failed 与
// processing 两族放在一个 OR 里再 ORDER BY created_at，与 552 迁移建的两个
// 部分索引（due(next_retry_at, created_at) WHERE status IN ('pending','failed')、
// lease(claim_until, created_at) WHERE status='processing'）都不匹配 ⇒
// Seq Scan 138 万行 + 860MB 外排、单次 claim 事务 6.69s。现改为单分支
// 部分索引形状 + FOR UPDATE SKIP LOCKED（PostgreSQL 不接受在 UNION 结果上
// 直接挂 FOR UPDATE）。
//
// force（Replay 精确重放）保留原「按 created_at 全量重取」语义：不要求行
// 已到期或租约已过期，且单条身份过滤下最多 1 行。
func buildObservationOutboxClaimQuery(now time.Time, tenantID, requestID string, seq int64, force bool, limit int) (string, []any) {
	if limit <= 0 {
		limit = defaultObservationOutboxBatch
	}
	limitLiteral := strconv.Itoa(limit)
	// Non-force callers must use the split due/lease builders; keep the force
	// predicate here so Replay remains a single round-trip.
	query := `
		SELECT id, payload, payload_hash, attempts, claim_fencing_token
		FROM request_journey_observation_outbox
		WHERE (
			(status IN ('pending', 'failed') AND (next_retry_at <= $1 OR $2))
			OR (status = 'processing' AND ($2 OR claim_until IS NULL OR claim_until < $1))
		)`
	args := []any{now, force}
	if tenantID != "" {
		query += " AND tenant_id=$3 AND request_id=$4 AND seq=$5"
		args = append(args, tenantID, requestID, seq)
	}
	query += " ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT " + limitLiteral
	return query, args
}

// buildObservationOutboxDueClaimQuery claims due pending/failed rows through
// idx_request_journey_observation_outbox_due(next_retry_at, created_at).
func buildObservationOutboxDueClaimQuery(now time.Time, tenantID, requestID string, seq int64, limit int) (string, []any) {
	if limit <= 0 {
		limit = defaultObservationOutboxBatch
	}
	tenantFilter := ""
	args := []any{now}
	if tenantID != "" {
		tenantFilter = " AND tenant_id=$2 AND request_id=$3 AND seq=$4"
		args = append(args, tenantID, requestID, seq)
	}
	query := `
		SELECT id, payload, payload_hash, attempts, claim_fencing_token
		FROM request_journey_observation_outbox
		WHERE status IN ('pending', 'failed') AND next_retry_at <= $1` + tenantFilter + `
		ORDER BY next_retry_at, created_at
		LIMIT ` + strconv.Itoa(limit) + `
		FOR UPDATE SKIP LOCKED`
	return query, args
}

// buildObservationOutboxLeaseClaimQuery reclaims expired processing leases
// through idx_request_journey_observation_outbox_lease(claim_until, created_at).
func buildObservationOutboxLeaseClaimQuery(now time.Time, tenantID, requestID string, seq int64, limit int) (string, []any) {
	if limit <= 0 {
		limit = defaultObservationOutboxBatch
	}
	tenantFilter := ""
	args := []any{now}
	if tenantID != "" {
		tenantFilter = " AND tenant_id=$2 AND request_id=$3 AND seq=$4"
		args = append(args, tenantID, requestID, seq)
	}
	query := `
		SELECT id, payload, payload_hash, attempts, claim_fencing_token
		FROM request_journey_observation_outbox
		WHERE status = 'processing' AND (claim_until IS NULL OR claim_until < $1)` + tenantFilter + `
		ORDER BY claim_until, created_at
		LIMIT ` + strconv.Itoa(limit) + `
		FOR UPDATE SKIP LOCKED`
	return query, args
}

func (o *ObservationOutbox) deliver(ctx context.Context, claim claimedObservation) error {
	pgTxWriter, ok := o.pg.(journeyEventTxWriter)
	if !ok {
		return errors.New("request journey PostgreSQL transaction writer is unavailable")
	}

	tx, err := o.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin request journey observation projection: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if err := setObservationOutboxBypass(ctx, tx); err != nil {
		return fmt.Errorf("set request journey observation RLS bypass: %w", err)
	}
	if err := pgTxWriter.ApplyTx(ctx, tx, claim.Event); err != nil {
		return fmt.Errorf("persist request journey observation: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit request journey observation projection: %w", err)
	}

	if o.redis != nil {
		if err := o.redis.Apply(ctx, claim.Event); err != nil {
			return fmt.Errorf("project request journey observation to redis: %w", err)
		}
	}

	tx, err = o.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin request journey observation ack: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if err := setObservationOutboxBypass(ctx, tx); err != nil {
		return fmt.Errorf("set request journey observation RLS bypass: %w", err)
	}
	tag, err := tx.Exec(ctx, `
		DELETE FROM request_journey_observation_outbox
		WHERE id=$1 AND claim_owner=$2 AND claim_fencing_token=$3
			AND status='processing' AND claim_until > now()`,
		claim.ID, claim.Owner, claim.ClaimFencingToken)
	if err != nil {
		return fmt.Errorf("ack request journey observation: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("request journey observation lease lost before acknowledgement")
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit request journey observation acknowledgement: %w", err)
	}
	recordObservationOutboxAck()
	return nil
}

func (o *ObservationOutbox) release(ctx context.Context, claim claimedObservation, cause error) error {
	now := o.clock()
	delay := 250 * time.Millisecond
	for i := 1; i < claim.Attempts && delay < time.Minute; i++ {
		delay *= 2
	}
	tx, err := o.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin request journey observation retry: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if err := setObservationOutboxBypass(ctx, tx); err != nil {
		return fmt.Errorf("set request journey observation RLS bypass: %w", err)
	}
	tag, err := tx.Exec(ctx, `
		UPDATE request_journey_observation_outbox
		SET status='failed', claim_owner=NULL, claim_until=NULL,
			last_error=$4, next_retry_at=$5, updated_at=$6
		WHERE id=$1 AND claim_owner=$2 AND claim_fencing_token=$3
			AND status='processing' AND claim_until > now()`,
		claim.ID, claim.Owner, claim.ClaimFencingToken, fmt.Sprint(cause), now.Add(delay), now)
	if err != nil {
		return fmt.Errorf("release request journey observation retry: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("request journey observation lease lost before retry")
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit request journey observation retry: %w", err)
	}
	recordObservationOutboxRetry("projection")
	return nil
}

func (o *ObservationOutbox) Close(ctx context.Context) error {
	if o == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	o.lifecycleMu.Lock()
	if !o.stopped {
		o.stopped = true
		close(o.stop)
	}
	started := o.started
	// Cancel in-flight work promptly; unacknowledged rows remain durable for
	// lease-based recovery by the next process.
	o.cancel()
	o.lifecycleMu.Unlock()
	if !started {
		return nil
	}
	select {
	case <-o.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
