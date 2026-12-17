-- ═══════════════════════════════════════════════════════════════════════════
-- fix_promote_session_turns_unique_key_alignment.sql
--
-- 用途：修 session_turns_hot 排水死循环（252 实测卡死 9 天，hot 积压 57.5 万行）
--
-- 根因（2026-12-17 03:1x 实测）：
--   批选取的 NOT EXISTS 按 (tenant_id, request_id) 过滤「已归档」行，
--   但分区唯一索引 session_turns_2026_12_tenant_id_session_id_turn_no_partitio_key
--   是 (tenant_id, session_id, turn_no, partition_date) 无谓词唯一索引。
--   实测冲突样本：hot id=1084401（request_id=bc53a3ac…, ts 12-08 06:28:53.713）
--   vs 分区 id=1084257（request_id=186546be…, ts 12-08 06:29:06.222）
--   —— 同 (tenant, session, turn_no, partition_date) 但 request_id 不同
--   ⇒ NOT EXISTS 放行 ⇒ INSERT 撞唯一索引 ⇒ 整批（CTE）回滚 ⇒ 每 tick 必败。
--
-- 修法：批选取与冲突统计两处 NOT EXISTS/EXISTS 的口径对齐到唯一索引四元组
--   (tenant_id, session_id, turn_no, partition_date)。
--   其余逻辑（advisory 锁、ensure 分区、CTE 批删批插、返回值）逐字保留原样。
--
-- 副作用评估：改为四元组后，同键已归档的行不再进批 ⇒ 不会再撞唯一索引；
--   因 request_id 不同而「漏过滤」的行也不再进入批 ⇒ 由死循环变为跳过。
--   行为语义：同键重复的 hot 行会被永久留在 hot 表（也不再 promote），
--   这类行本就是重复冗余（分区侧已有同键行）。
--
-- 部署面：仅 252 数据库函数体替换（CREATE OR REPLACE，保留 DEFAULT 签名）；
--   仓库侧同源文件 session_turns_hot_bootstrap.sql 的对齐提交属另一轮
--   （涉及 installer 嵌入数据与门禁，不在本清理目标内，已登记）。
--
-- 幂等性：CREATE OR REPLACE 幂等，可重复执行。
-- ═══════════════════════════════════════════════════════════════════════════

\set ON_ERROR_STOP on

CREATE OR REPLACE FUNCTION public.promote_session_turns_hot_to_partition(
    p_retention INTERVAL DEFAULT '8 hours',
    p_batch_size INTEGER DEFAULT 5000
) RETURNS BIGINT
LANGUAGE plpgsql
AS $func$
DECLARE
    v_moved BIGINT := 0;
    v_conflicts BIGINT := 0;
    v_partition_date DATE;
    v_partition REGCLASS;
    v_session RECORD;
    v_request RECORD;
BEGIN
    IF p_retention IS NULL OR p_retention <= INTERVAL '0 seconds' THEN
        RAISE EXCEPTION 'p_retention must be a positive interval';
    END IF;
    IF p_batch_size IS NULL OR p_batch_size < 1 OR p_batch_size > 100000 THEN
        RAISE EXCEPTION 'p_batch_size must be between 1 and 100000';
    END IF;
    IF to_regclass('public.session_turns_hot') IS NULL
       OR to_regclass('public.session_turns') IS NULL THEN
        RAISE EXCEPTION 'session_turns hot and parent tables must both exist';
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_partitioned_table
        WHERE partrelid = 'public.session_turns'::regclass
    ) THEN
        RAISE EXCEPTION 'public.session_turns must remain partitioned';
    END IF;
    PERFORM pg_advisory_xact_lock(
        hashtextextended('public.promote_session_turns_hot_to_partition', 0)
    );
    CREATE TEMP TABLE IF NOT EXISTS session_turns_promotion_batch (
        id BIGINT NOT NULL,
        partition_date DATE NOT NULL,
        tenant_id TEXT NOT NULL,
        session_id TEXT NOT NULL,
        request_id TEXT NOT NULL,
        PRIMARY KEY (id, partition_date)
    ) ON COMMIT DROP;
    TRUNCATE session_turns_promotion_batch;

    INSERT INTO session_turns_promotion_batch (
        id, partition_date, tenant_id, session_id, request_id
    )
    SELECT h.id, h.partition_date, h.tenant_id, h.session_id, h.request_id
    FROM public.session_turns_hot h
    WHERE h.ts < statement_timestamp() - p_retention
      AND NOT EXISTS (
          SELECT 1
          FROM public.session_turns archived
          WHERE archived.tenant_id = h.tenant_id
            AND archived.session_id = h.session_id
            AND archived.turn_no = h.turn_no
            AND archived.partition_date = h.partition_date
      )
    ORDER BY h.ts, h.id, h.partition_date
    LIMIT p_batch_size;

    SELECT count(*) INTO v_conflicts
    FROM (
        SELECT 1
        FROM public.session_turns_hot h
        WHERE h.ts < statement_timestamp() - p_retention
          AND EXISTS (
              SELECT 1
              FROM public.session_turns archived
              WHERE archived.tenant_id = h.tenant_id
                AND archived.session_id = h.session_id
                AND archived.turn_no = h.turn_no
                AND archived.partition_date = h.partition_date
          )
        LIMIT p_batch_size
    ) conflicts;
    IF v_conflicts > 0 THEN
        RAISE WARNING 'session_turns promote skipped % duplicate hot rows already present in partitions',
            v_conflicts;
    END IF;

    FOR v_session IN
        SELECT tenant_id, session_id FROM session_turns_promotion_batch
        GROUP BY tenant_id, session_id ORDER BY tenant_id, session_id
    LOOP
        PERFORM pg_advisory_xact_lock(
            public.session_turns_advisory_lock_key(v_session.tenant_id, v_session.session_id)
        );
    END LOOP;

    FOR v_request IN
        SELECT tenant_id, request_id FROM session_turns_promotion_batch
        GROUP BY tenant_id, request_id ORDER BY tenant_id, request_id
    LOOP
        PERFORM pg_advisory_xact_lock(
            public.session_turns_advisory_lock_key(
                v_request.tenant_id,
                'request:' || v_request.request_id
            )
        );
    END LOOP;

    FOR v_partition_date IN
        SELECT DISTINCT partition_date FROM session_turns_promotion_batch
    LOOP
        PERFORM public.ensure_sessions_v2_partitions(v_partition_date);
        v_partition := to_regclass(
            format('public.session_turns_%s', to_char(v_partition_date, 'YYYY_MM'))
        );
        IF v_partition IS NULL OR NOT EXISTS (
            SELECT 1 FROM pg_inherits
            WHERE inhparent = 'public.session_turns'::regclass
              AND inhrelid = v_partition
        ) THEN
            RAISE EXCEPTION 'no attached session_turns partition for partition_date %',
                v_partition_date;
        END IF;
    END LOOP;

    WITH moved AS (
        DELETE FROM public.session_turns_hot h
        USING session_turns_promotion_batch b
        WHERE h.id = b.id
          AND h.partition_date = b.partition_date
        RETURNING
            h.id, h.session_id, h.turn_no, h.tenant_id, h.request_id,
            h.project_id, h.namespace, h.parent_request_id, h.task_type,
            h.ts, h.submit_mode, h.compression_applied,
            h.compression_strategy, h.compression_meta,
            h.compression_tokens_saved, h.injection_verdict,
            h.output_verdict, h.model, h.provider, h.credential_id,
            h.prompt_tokens, h.completion_tokens, h.cache_read_tokens,
            h.cache_write_tokens, h.cost_usd, h.latency_ms, h.status_code,
            h.success, h.error_kind, h.source_kind, h.quality,
            h.partition_date, h.attachment_count, h.attachment_total_bytes,
            h.multimodal_types, h.attempt_no, h.tools, h.title, h.summary, h.digest,
            h.aggregate_applied_at, h.t0_arrived_at,
            h.t1_total_enqueued_at, h.t2_total_dequeued_at,
            h.t3_model_enqueued_at, h.t4_model_dequeued_at,
            h.t5_cred_enqueued_at, h.t6_cred_dequeued_at,
            h.t7_forward_start_at, h.t8_response_start_at, h.t9_response_end_at,
            h.client_protocol, h.upstream_protocol, h.ir_metadata
    ), inserted AS (
        INSERT INTO public.session_turns (
            id, session_id, turn_no, tenant_id, request_id,
            project_id, namespace, parent_request_id, task_type,
            ts, submit_mode, compression_applied, compression_strategy,
            compression_meta, compression_tokens_saved, injection_verdict,
            output_verdict, model, provider, credential_id, prompt_tokens,
            completion_tokens, cache_read_tokens, cache_write_tokens,
            cost_usd, latency_ms, status_code, success, error_kind,
            source_kind, quality, partition_date, attachment_count,
            attachment_total_bytes, multimodal_types, attempt_no, tools,
            title, summary, digest, aggregate_applied_at, t0_arrived_at,
            t1_total_enqueued_at, t2_total_dequeued_at,
            t3_model_enqueued_at, t4_model_dequeued_at,
            t5_cred_enqueued_at, t6_cred_dequeued_at,
            t7_forward_start_at, t8_response_start_at, t9_response_end_at,
            client_protocol, upstream_protocol, ir_metadata
        )
        SELECT
            id, session_id, turn_no, tenant_id, request_id,
            project_id, namespace, parent_request_id, task_type,
            ts, submit_mode, compression_applied, compression_strategy,
            compression_meta, compression_tokens_saved, injection_verdict,
            output_verdict, model, provider, credential_id, prompt_tokens,
            completion_tokens, cache_read_tokens, cache_write_tokens,
            cost_usd, latency_ms, status_code, success, error_kind,
            source_kind, quality, partition_date, attachment_count,
            attachment_total_bytes, multimodal_types, attempt_no, tools,
            title, summary, digest, aggregate_applied_at, t0_arrived_at,
            t1_total_enqueued_at, t2_total_dequeued_at,
            t3_model_enqueued_at, t4_model_dequeued_at,
            t5_cred_enqueued_at, t6_cred_dequeued_at,
            t7_forward_start_at, t8_response_start_at, t9_response_end_at,
            client_protocol, upstream_protocol, ir_metadata
        FROM moved
        RETURNING 1
    )
    SELECT count(*) INTO v_moved FROM inserted;

    RETURN v_moved;
END;
$func$;
