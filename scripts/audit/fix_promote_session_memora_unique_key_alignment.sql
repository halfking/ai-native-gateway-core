-- ═══════════════════════════════════════════════════════════════════════════
-- fix_promote_session_memora_unique_key_alignment.sql
--
-- 用途：修 session_memora_hot 排水死循环（252 实测：154 网关日志 12-16 16:22 起
--   「promote failed ... duplicate key ... session_memora_2026_12_tenant_id_
--    session_id_partition_date_key」每 tick 必败；hot 积压 18.9 万行 / 116MB）
--
-- 根因（与 session_turns 同型，第二实例）：
--   INSERT 的 ON CONFLICT 只声明 (id, partition_date)（主键），但分区上还有
--   第二把唯一键 (tenant_id, session_id, partition_date)。同键行已存在于分区时
--   ON CONFLICT 不覆盖第二把键 ⇒ 整批 CTE 回滚 ⇒ 死循环。
--
-- 修法：ON CONFLICT 扩为同时覆盖两把键不可行（一个 INSERT 只能一个冲突目标集），
--   改为批选取阶段排除「已存在于分区（任一键）」的行——与 turn_details 的
--   三键 NOT EXISTS 过滤同型（该表在仓内已有正确范式）。
--   其余逻辑（advisory 锁、CTE、只删已插入行）逐字保留。
--
-- 副作用评估：命中任一键的重复行将永久留在 hot（不再 promote）——与 turns 修复
--   同语义，这类行本就是分区已有的冗余。
--
-- 幂等性：CREATE OR REPLACE 幂等，可重复执行。
-- 仓库同源：installer/.../startup/706_session_family_s1a.sql:287（对齐属后续轮）
-- ═══════════════════════════════════════════════════════════════════════════

\set ON_ERROR_STOP on

CREATE OR REPLACE FUNCTION public.promote_session_memora_hot_to_partition(
    retention_window INTERVAL DEFAULT '8 hours',
    batch_size INTEGER DEFAULT 5000
) RETURNS TABLE (moved_count BIGINT)
LANGUAGE plpgsql
AS $func$
DECLARE
    cutoff_ts timestamptz;
BEGIN
    IF retention_window IS NULL OR retention_window <= interval '0 seconds' THEN
        RAISE EXCEPTION 'retention_window must be positive';
    END IF;
    IF batch_size IS NULL OR batch_size < 1 THEN
        RAISE EXCEPTION 'batch_size must be >= 1';
    END IF;
    cutoff_ts := now() - retention_window;
    IF NOT pg_try_advisory_xact_lock(hashtext('public.promote_session_memora_hot_to_partition')) THEN
        RETURN QUERY SELECT 0::bigint;
        RETURN;
    END IF;
    WITH to_move AS (
        SELECT id, session_id, tenant_id, client_env, initial_context,
               created_at, partition_date
        FROM public.session_memora_hot h
        WHERE h.created_at < cutoff_ts
          AND NOT EXISTS (
              SELECT 1 FROM public.session_memora p
              WHERE p.id = h.id AND p.partition_date = h.partition_date
          )
          AND NOT EXISTS (
              SELECT 1 FROM public.session_memora p
              WHERE p.tenant_id = h.tenant_id
                AND p.session_id = h.session_id
                AND p.partition_date = h.partition_date
          )
        ORDER BY h.created_at
        LIMIT batch_size
        FOR UPDATE SKIP LOCKED
    ),
    inserted AS (
        INSERT INTO public.session_memora
            (id, session_id, tenant_id, client_env, initial_context,
             created_at, partition_date)
        SELECT id, session_id, tenant_id, client_env, initial_context,
               created_at, partition_date
        FROM to_move
        ON CONFLICT (id, partition_date) DO NOTHING
        RETURNING id, partition_date
    ),
    deleted AS (
        DELETE FROM public.session_memora_hot h
        USING inserted i
        WHERE h.id = i.id AND h.partition_date = i.partition_date
        RETURNING 1
    )
    SELECT count(*) INTO moved_count FROM deleted;
    RETURN QUERY SELECT moved_count;
END;
$func$;
