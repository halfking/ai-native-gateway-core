package metricsstore

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/lib/pq"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var projectionWaitSeconds = promauto.NewHistogram(prometheus.HistogramOpts{
	Name:    "gateway_request_metrics_projection_wait_seconds",
	Help:    "Duration from enqueuing a request metrics change to acknowledging its committed projection batch.",
	Buckets: []float64{1, 5, 15, 30, 60, 120, 180, 240, 300, 450, 600, 1800},
})

// ProjectionProcessor refreshes the canonical rows from facts. The queue and the
// historical cursor are independent and share one commit with publication.
type ProjectionProcessor struct{ db *sql.DB }

func NewProjectionProcessor(db *sql.DB) *ProjectionProcessor {
	return &ProjectionProcessor{db: db}
}

func (p *ProjectionProcessor) Run(ctx context.Context, cfg Config) {
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	waitForSlot := false
	for {
		for range cfg.MaxRoundsPerTick {
			n, err := p.processBatch(ctx, cfg.BatchSize, waitForSlot)
			// A slot that times out can reacquire the row before our next tick.
			// Queue once after contention so the next rollback hands it over.
			waitForSlot = errors.Is(err, errProjectionBusy)
			if waitForSlot {
				break
			}
			if err != nil && ctx.Err() == nil {
				slog.Error("request metrics projection batch failed", "error", err)
			}
			if err != nil || n < cfg.BatchSize {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

var errProjectionBusy = errors.New("projection checkpoint already claimed")

const waitProjectionSQL = `
	SELECT singleton FROM public.request_metrics_projection_state
	WHERE singleton FOR UPDATE`
const lockProjectionSQL = waitProjectionSQL + " SKIP LOCKED"

// Keep the per-request probes below the tenant filter. OFFSET 0 prevents
// PostgreSQL from flattening them into a scan of a tenant's entire 48-hour
// window for each pending key when partition statistics lag. The API key
// directory can have many dead versions, so read each required id once.
const projectBatchSQL = `
WITH state AS (
	SELECT cursor_fact_id, cursor_occurred_at
	FROM public.request_metrics_repair_state
	WHERE singleton AND NOT backfill_complete
), history AS MATERIALIZED (
	SELECT f.fact_id, f.tenant_id, f.request_id, f.occurred_at
	FROM public.usage_facts f
	WHERE (f.fact_id, f.occurred_at) > (
		SELECT cursor_fact_id, cursor_occurred_at FROM state
	)
	ORDER BY f.fact_id, f.occurred_at LIMIT $1
), pending AS MATERIALIZED (
    SELECT kind, tenant_id, request_id, occurred_at, enqueued_at
    FROM public.request_metrics_refresh_pending
    ORDER BY enqueued_at, kind, tenant_id, request_id, occurred_at
    LIMIT $1 FOR UPDATE
), released_pending AS MATERIALIZED (
    SELECT fact_id, occurred_at FROM public.request_metrics_pending
    ORDER BY enqueued_at, fact_id, occurred_at LIMIT $1 FOR UPDATE
), keys AS MATERIALIZED (
    SELECT tenant_id, request_id, occurred_at FROM history
    UNION
    SELECT f.tenant_id, f.request_id, f.occurred_at FROM released_pending p
    JOIN LATERAL (
        SELECT f.tenant_id, f.request_id, f.occurred_at
        FROM public.usage_facts f
        WHERE f.fact_id=p.fact_id AND f.occurred_at=p.occurred_at
        OFFSET 0
    ) f ON true
    UNION
    SELECT tenant_id, request_id, occurred_at FROM pending WHERE kind='fact'
    UNION
    SELECT f.tenant_id, f.request_id, f.occurred_at
    FROM pending p
    JOIN LATERAL (
        SELECT f.tenant_id, f.request_id, f.occurred_at
        FROM public.usage_facts f
        WHERE f.request_id=p.request_id
          AND f.occurred_at > p.occurred_at - interval '24 hours'
          AND f.occurred_at <= p.occurred_at + interval '24 hours'
        OFFSET 0
    ) f ON f.tenant_id=p.tenant_id
    WHERE p.kind='dimension'
), latest AS MATERIALIZED (
    SELECT f.* FROM keys k
    JOIN LATERAL (
        SELECT f.* FROM public.usage_facts f
        WHERE f.tenant_id=k.tenant_id AND f.request_id=k.request_id AND f.occurred_at=k.occurred_at
        ORDER BY f.revision DESC, f.finalized_at DESC, f.fact_id DESC LIMIT 1
    ) f ON true
), key_labels AS MATERIALIZED (
	SELECT k.id, k.tenant_id, k.key_prefix, k.owner_user
	FROM public.api_keys k
	WHERE k.id = ANY(ARRAY(SELECT DISTINCT api_key_id FROM latest WHERE api_key_id IS NOT NULL))
), normalized AS (
	SELECT f.*, coalesce(nullif(upper(btrim(f.cost_currency)),''), CASE
		-- The terminal inbox writer copies Event.CostUSD into cost_amount.
		-- That writer emits revision 1 and a stable terminal event key.
		-- An old zero without a currency may be an absent CostUSD pointer.
		WHEN f.source='stats_event_inbox' AND f.revision=1
		 AND f.event_id=f.request_id||':request_terminal:0' AND f.request_id<>''
		 AND f.cost_amount<>0 THEN 'USD' END) AS normalized_cost_currency,
		-- ★ 2026-11-26 12h 审计轮 clamp 修复（main d3ef50593 移植，随 V2 合并回归）：
		--   usage_facts token 列 bigint（537）vs request_metrics INTEGER（983）⇒
		--   单条 >2^31 坏 fact 整批回滚死循环 ⇒ 全租户 V2 统计停摆。投影侧按
		--   INTEGER 上界钳制（同 stats_event_inbox 负值守卫先例）。
	-- ★★ 2026-11-30 第 80 轮：**去掉上界、保留负值守卫**（★ 真库集成测试红门根因之一 ★）
	--   ★ 原钳制的理由（INTEGER 上界）**已不成立**：★ 983j 迁移
	--     （sql/migrations/startup/983j_request_metrics_973_repair.sql）已把
	--     request_metrics 的 token/latency 列 ALTER 成 bigint ⇒ 生产库实测
	--     prompt/completion/cached/reasoning/total/image/audio/video/latency_ms/ttft_ms
	--     **全是 bigint**（usage_facts 侧同样全是 bigint）⇒ 单条 >2^31 **不再溢出**。
	--   ★ 留着上界的代价：★ 真实大用量被**静默截断**到 2147483647
	--     （实测：夹具写入 3000000000 ⇒ 投影读出 2147483647）⇒ 计量失真且无告警。
	--   ★ **负值守卫（greatest(...,0)）保留**：★ 它与上界是两件独立的事 ——
	--     负值来自上游坏 fact（stats_event_inbox 负值先例）⇒ 必须归零；
	--     ★ 且下方 cached_tokens 的 CASE 用 least(clamped_prompt_tokens,...) < 0
	--     判负 ⇒ 守卫被删会连带改坏那条语义。
	--   ★ ⇒ 只去掉过时的上界，不动仍在服役的负值守卫。
		greatest(coalesce(f.prompt_tokens,0),0) AS clamped_prompt_tokens,
		greatest(coalesce(f.completion_tokens,0),0) AS clamped_completion_tokens,
		greatest(coalesce(f.cache_read_tokens,0),0) AS clamped_cache_read_tokens,
		greatest(coalesce(f.cache_write_tokens,0),0) AS clamped_cache_write_tokens,
		greatest(coalesce(f.reasoning_tokens,0),0) AS clamped_reasoning_tokens,
		greatest(coalesce(f.total_tokens,0),0) AS clamped_total_tokens,
		greatest(coalesce(f.image_tokens,0),0) AS clamped_image_tokens,
		greatest(coalesce(f.audio_tokens,0),0) AS clamped_audio_tokens,
		greatest(coalesce(f.video_tokens,0),0) AS clamped_video_tokens,
		greatest(coalesce(f.latency_ms,0),0) AS clamped_latency_ms,
		greatest(coalesce(f.ttft_ms,0),0) AS clamped_ttft_ms
	FROM latest f
), published AS (
	INSERT INTO public.request_metrics AS rm (
		request_id, fact_request_id, tenant_id, occurred_at, occurred_date, billing_date,
		provider_id, credential_id, credential_label, provider_code, provider_name, outbound_model, canonical_id, raw_model_name,
		user_id, person_key, client_id, client_model, agent_name, client_ip, identity_hash, task_type, owner_user,
		org_id,
		session_id, task_id, api_key_id, api_key_prefix, api_key_owner_user, application_id, application_code, work_type, session_intent, compression_applied, client_cancelled,
		protocol, modality, attachment_count,
		prompt_tokens, completion_tokens, cached_tokens, cache_write_tokens, cache_input_tokens,
		reasoning_tokens, total_tokens, image_tokens, audio_tokens, video_tokens,
		cost_cents, cost_amount, cost_currency, credits_charged, status, traffic_class,
		error_kind, latency_ms, ttft_ms, usage_source, source_revision, source_finalized_at, source_fact_id, source)
	SELECT chr(1)||jsonb_build_array(f.tenant_id,f.request_id)::text, f.request_id,
		f.tenant_id, f.occurred_at, (f.occurred_at AT TIME ZONE 'UTC')::date,
		(f.occurred_at AT TIME ZONE 'UTC')::date,
		f.provider_id, f.credential_id, NULLIF(cred.label,''), p.code, COALESCE(NULLIF(p.display_name,''),p.code),
		COALESCE(mc.canonical_name, NULLIF(f.raw_model_name,'')),
		f.canonical_id, NULLIF(f.raw_model_name,''),
		NULLIF(f.end_user_id,''),
		COALESCE(NULLIF(CASE WHEN f.end_user_id LIKE '{%' THEN substring(f.end_user_id from '"device_id"\s*:\s*"([^"]*)"')
		          ELSE f.end_user_id END,''), NULLIF(f.person_hash,'')),
		NULLIF(c.virtual_client_id,''), NULLIF(l.client_model,''), COALESCE(NULLIF(c.agent_name,''), NULLIF(l.agent_name,'')),
		COALESCE(c.client_ip,l.client_ip), COALESCE(NULLIF(c.identity_hash,''), NULLIF(l.identity_hash,'')),
		NULLIF(l.task_type,''), COALESCE(post.owner_user, NULLIF(c.owner_user,''), NULLIF(l.api_key_owner_user,''), NULLIF(k.owner_user,'')),
		-- A charge may be projected after a key reassignment or member transfer.
		COALESCE(post.org_id, u.org_id::text),
		COALESCE(NULLIF(c.gw_session_id,''), NULLIF(l.gw_session_id,'')),
		COALESCE(NULLIF(c.gw_task_id,''), NULLIF(l.gw_task_id,'')), f.api_key_id, k.key_prefix, COALESCE(post.owner_user,NULLIF(l.api_key_owner_user,''),NULLIF(c.owner_user,''),NULLIF(k.owner_user,'')), f.application_id, NULLIF(c.application_code,''),
		NULLIF(l.work_type,''), NULLIF(btrim(s.user_intent),''), l.compression_applied, l.client_cancelled,
		COALESCE(NULLIF(l.client_protocol,''), NULLIF(l.egress_protocol,'')),
		CASE WHEN COALESCE(l.attachment_count,0)>0
		        OR (f.image_tokens>0)::int + (f.audio_tokens>0)::int + (f.video_tokens>0)::int > 1 THEN 'multimodal'
		     WHEN f.image_tokens>0 THEN 'image'
		     WHEN f.audio_tokens>0 THEN 'audio'
		     WHEN f.video_tokens>0 THEN 'video'
		     ELSE 'text' END,
		COALESCE(l.attachment_count,0),
		f.clamped_prompt_tokens, f.clamped_completion_tokens, f.clamped_cache_read_tokens, f.clamped_cache_write_tokens,
		CASE WHEN coalesce(f.usage_source,'') NOT IN ('llm','corrected')
		          OR least(f.clamped_prompt_tokens,f.clamped_cache_read_tokens,f.clamped_cache_write_tokens) < 0 THEN NULL
		     WHEN f.clamped_cache_read_tokens=0 AND f.clamped_cache_write_tokens=0 THEN f.clamped_prompt_tokens
		     WHEN lower(btrim(l.egress_protocol))='anthropic-messages'
		          THEN f.clamped_prompt_tokens+f.clamped_cache_read_tokens+f.clamped_cache_write_tokens
		     WHEN lower(btrim(l.egress_protocol)) IN ('openai-completions','openai-responses','gemini-generate')
		          AND f.clamped_cache_write_tokens=0 AND f.clamped_cache_read_tokens<=f.clamped_prompt_tokens THEN f.clamped_prompt_tokens
		     ELSE NULL END,
		f.clamped_reasoning_tokens, f.clamped_total_tokens, f.clamped_image_tokens, f.clamped_audio_tokens, f.clamped_video_tokens,
		CASE WHEN f.normalized_cost_currency='USD' THEN round(f.cost_amount*100)::bigint ELSE 0 END,
		f.cost_amount, f.normalized_cost_currency, f.credits_charged, f.status, f.traffic_class,
		f.error_kind, NULLIF(f.clamped_latency_ms,0), NULLIF(f.clamped_ttft_ms,0), NULLIF(f.usage_source,''), f.revision, f.finalized_at, f.fact_id, 'async_processor'
	FROM normalized f
	LEFT JOIN public.providers p ON p.id=f.provider_id
	LEFT JOIN public.credentials cred ON cred.id=f.credential_id AND cred.provider_id=f.provider_id
	LEFT JOIN key_labels k ON k.id=f.api_key_id AND k.tenant_id=f.tenant_id
	LEFT JOIN public.models_canonical mc ON mc.id=f.canonical_id
	LEFT JOIN LATERAL (
		SELECT a.gw_session_id, a.gw_task_id, a.virtual_client_id, a.owner_user, a.application_code, a.agent_name, a.client_ip, a.identity_hash
		FROM public.request_context_attrs a
		WHERE a.tenant_id=f.tenant_id AND a.request_id=f.request_id
		  AND a.ts >= f.occurred_at - interval '24 hours' AND a.ts < f.occurred_at + interval '24 hours'
		ORDER BY abs(extract(epoch FROM a.ts-f.occurred_at)), a.ts DESC LIMIT 1
	) c ON true
	LEFT JOIN LATERAL (
		SELECT r.gw_session_id, r.gw_task_id, r.attachment_count, r.client_protocol, r.egress_protocol, r.client_model, r.task_type, r.agent_name, r.client_ip, r.identity_hash, r.work_type, r.api_key_owner_user,
		       NULLIF(btrim(r.compression_strategy),'') IS NOT NULL AS compression_applied,
		       CASE WHEN r.stream_interrupted IS FALSE THEN false
		            WHEN r.stream_interrupted IS TRUE THEN lower(COALESCE(NULLIF(btrim(r.failure_detail_code),''),NULLIF(btrim(r.error_kind),''))) IN ('client_cancel','client_disconnected') END AS client_cancelled
		FROM public.request_logs_with_current_month r
		WHERE r.tenant_id=f.tenant_id AND r.request_id=f.request_id
		  AND r.ts >= f.occurred_at - interval '24 hours' AND r.ts < f.occurred_at + interval '24 hours'
		ORDER BY abs(extract(epoch FROM r.ts-f.occurred_at)), r.ts DESC LIMIT 1
	) l ON true
	LEFT JOIN LATERAL (
		SELECT max(NULLIF(e.owner_user,'')) AS owner_user,
		       COALESCE(max(substring(e.note FROM 8)) FILTER (WHERE e.pool='org_wallet' AND left(e.note,7)='org_id:'),
		                max(NULLIF(e.detail->>'org_id',''))) AS org_id
		FROM (
			SELECT tenant_id, owner_user, pool, note, detail
			FROM public.credit_ledger_with_current_month
			WHERE ref_type='request' AND ref_id=f.request_id AND entry_type='consume'
			OFFSET 0
		) e
		WHERE f.credits_charged>0 AND e.tenant_id=f.tenant_id
	) post ON true
	LEFT JOIN public.users u
		ON u.username = COALESCE(post.owner_user, NULLIF(l.api_key_owner_user,''), NULLIF(c.owner_user,''), NULLIF(k.owner_user,''))
		AND u.tenant_id=f.tenant_id
		AND u.org_id IS NOT NULL
		-- No charge (e.g. a rejected request) means no settlement snapshot.
		-- Do not infer a past organization from a later membership change.
		AND u.updated_at<=f.occurred_at
	LEFT JOIN LATERAL (
		SELECT s.user_intent FROM public.session_summaries s
		WHERE s.tenant_id=f.tenant_id
		  AND s.session_key=COALESCE(NULLIF(c.gw_session_id,''),NULLIF(l.gw_session_id,''))
		OFFSET 0
	) s ON true
	ON CONFLICT (request_id, occurred_at) DO UPDATE SET
		provider_id=EXCLUDED.provider_id, credential_id=EXCLUDED.credential_id, credential_label=EXCLUDED.credential_label,
		provider_code=EXCLUDED.provider_code, provider_name=EXCLUDED.provider_name,
		outbound_model=EXCLUDED.outbound_model, canonical_id=EXCLUDED.canonical_id,
		raw_model_name=EXCLUDED.raw_model_name, user_id=EXCLUDED.user_id,
		person_key=EXCLUDED.person_key, client_id=EXCLUDED.client_id,
		client_model=EXCLUDED.client_model, agent_name=EXCLUDED.agent_name, client_ip=EXCLUDED.client_ip,
		identity_hash=EXCLUDED.identity_hash, task_type=EXCLUDED.task_type, owner_user=COALESCE(NULLIF(rm.owner_user,''),EXCLUDED.owner_user),
		-- A retry after a member transfer must not rewrite historical ownership.
		org_id=COALESCE(NULLIF(rm.org_id,''),EXCLUDED.org_id),
		session_id=EXCLUDED.session_id, task_id=EXCLUDED.task_id, api_key_owner_user=COALESCE(NULLIF(rm.api_key_owner_user,''),EXCLUDED.api_key_owner_user),
		api_key_id=EXCLUDED.api_key_id, api_key_prefix=EXCLUDED.api_key_prefix,
		application_id=EXCLUDED.application_id, application_code=EXCLUDED.application_code,
		work_type=EXCLUDED.work_type, session_intent=EXCLUDED.session_intent, compression_applied=EXCLUDED.compression_applied, client_cancelled=EXCLUDED.client_cancelled,
		protocol=EXCLUDED.protocol, modality=EXCLUDED.modality, attachment_count=EXCLUDED.attachment_count,
		prompt_tokens=EXCLUDED.prompt_tokens, completion_tokens=EXCLUDED.completion_tokens,
		cached_tokens=EXCLUDED.cached_tokens, cache_write_tokens=EXCLUDED.cache_write_tokens, cache_input_tokens=EXCLUDED.cache_input_tokens,
		reasoning_tokens=EXCLUDED.reasoning_tokens, total_tokens=EXCLUDED.total_tokens,
		image_tokens=EXCLUDED.image_tokens, audio_tokens=EXCLUDED.audio_tokens, video_tokens=EXCLUDED.video_tokens,
		cost_cents=EXCLUDED.cost_cents, cost_amount=EXCLUDED.cost_amount, cost_currency=EXCLUDED.cost_currency,
		credits_charged=EXCLUDED.credits_charged, status=EXCLUDED.status, traffic_class=EXCLUDED.traffic_class,
		error_kind=EXCLUDED.error_kind, latency_ms=EXCLUDED.latency_ms, ttft_ms=EXCLUDED.ttft_ms,
		usage_source=EXCLUDED.usage_source, source_revision=EXCLUDED.source_revision,
		source_finalized_at=EXCLUDED.source_finalized_at, source_fact_id=EXCLUDED.source_fact_id,
		source=EXCLUDED.source, updated_at=clock_timestamp()
    RETURNING 1
), removed AS (
    DELETE FROM public.request_metrics m USING keys k
    WHERE (m.tenant_id,m.fact_request_id,m.occurred_at)=(k.tenant_id,k.request_id,k.occurred_at) AND m.source_fact_id IS NOT NULL
      AND NOT EXISTS (SELECT 1 FROM latest f
          WHERE (f.tenant_id,f.request_id,f.occurred_at)=(k.tenant_id,k.request_id,k.occurred_at))
), acknowledged AS (
    DELETE FROM public.request_metrics_refresh_pending q USING pending p
    WHERE (q.kind,q.tenant_id,q.request_id,q.occurred_at)=(p.kind,p.tenant_id,p.request_id,p.occurred_at)
    RETURNING GREATEST(0, extract(epoch FROM clock_timestamp()-q.enqueued_at))::double precision AS waiting_seconds
), acknowledged_released AS (
    DELETE FROM public.request_metrics_pending q USING released_pending p
    WHERE (q.fact_id,q.occurred_at)=(p.fact_id,p.occurred_at)
    RETURNING GREATEST(0, extract(epoch FROM clock_timestamp()-q.enqueued_at))::double precision AS waiting_seconds
), head AS (
	SELECT fact_id, occurred_at FROM history ORDER BY fact_id DESC, occurred_at DESC LIMIT 1
), advanced AS (
	UPDATE public.request_metrics_repair_state s
	SET cursor_fact_id=COALESCE((SELECT fact_id FROM head),s.cursor_fact_id),
	    cursor_occurred_at=COALESCE((SELECT occurred_at FROM head),s.cursor_occurred_at),
	    backfill_complete=s.backfill_complete OR (SELECT count(*) FROM history)<$1,
	    updated_at=clock_timestamp()
	WHERE singleton
	RETURNING cursor_fact_id, cursor_occurred_at, backfill_complete, updated_at
), advanced_released AS (
	UPDATE public.request_metrics_projection_state s
	SET cursor_fact_id = CASE WHEN (a.cursor_fact_id, a.cursor_occurred_at) > (s.cursor_fact_id, s.cursor_occurred_at)
		THEN a.cursor_fact_id ELSE s.cursor_fact_id END,
	    cursor_occurred_at = CASE WHEN (a.cursor_fact_id, a.cursor_occurred_at) > (s.cursor_fact_id, s.cursor_occurred_at)
		THEN a.cursor_occurred_at ELSE s.cursor_occurred_at END,
	    backfill_complete = s.backfill_complete OR a.backfill_complete,
	    updated_at = a.updated_at
	FROM advanced a WHERE s.singleton
)
SELECT GREATEST((SELECT count(*) FROM history),(SELECT count(*) FROM acknowledged),(SELECT count(*) FROM acknowledged_released)),
       ARRAY(SELECT waiting_seconds FROM acknowledged UNION ALL SELECT waiting_seconds FROM acknowledged_released)
`

func (p *ProjectionProcessor) ProcessBatch(ctx context.Context, batchSize int) (int, error) {
	// One-shot callers always yield to an active publisher.
	n, err := p.processBatch(ctx, batchSize, false)
	if errors.Is(err, errProjectionBusy) {
		return 0, nil
	}
	return n, err
}

func (p *ProjectionProcessor) processBatch(ctx context.Context, batchSize int, waitForSlot bool) (int, error) {
	// A queued worker can wait up to one old-slot batch. Keep the actual
	// projection on its original deadline, separate from that lock wait.
	const batchBudget = 30 * time.Second
	budget, lockQuery := batchBudget, lockProjectionSQL
	if waitForSlot {
		budget += batchBudget
		lockQuery = waitProjectionSQL
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if batchSize <= 0 {
		batchSize = 100
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// The batch is bounded, but the partitioned input and lateral joins can
	// trigger expensive JIT compilation even when only a few keys are pending.
	if _, err := tx.ExecContext(ctx, "SET LOCAL app.bypass_rls = 'true'; SET LOCAL jit = off"); err != nil {
		return 0, err
	}

	var locked bool
	lockCtx, stopLock := context.WithTimeout(ctx, batchBudget)
	err = tx.QueryRowContext(lockCtx, lockQuery).Scan(&locked)
	stopLock()
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errProjectionBusy
	} else if err != nil {
		return 0, err
	}
	workCtx, stopWork := context.WithTimeout(ctx, batchBudget)
	defer stopWork()
	var processed int
	var waitingSeconds pq.Float64Array
	if err := tx.QueryRowContext(workCtx, projectBatchSQL, batchSize).Scan(&processed, &waitingSeconds); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	for _, seconds := range waitingSeconds {
		projectionWaitSeconds.Observe(seconds)
	}
	return processed, nil
}
