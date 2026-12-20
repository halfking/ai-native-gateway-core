-- Migration 1016: v_routable_credential_models —— 周期配额耗尽的原因词不再被
-- availability_suspended 遮蔽（G4 半开兜底 F1 根因修复）
--
-- Date: 2026-12-21
--
-- Root cause:
--   视图 unavailable_reason 的 CASE 顺序是「availability_* → quota_*」，
--   而周期配额耗尽的写入路径（domains/credential/writer.go 的 KindQuotaPeriodic）
--   **同时**把 credentials.quota_state 置为 'periodic_exhausted'、
--   把 credentials.availability_state 置为 'suspended'。
--   ⇒ CASE 先命中 'availability_suspended' 分支 ⇒ 视图对外报的原因词是
--     'availability_suspended'，而不是 'quota_periodic_exhausted'
--   ⇒ provider/client.go#loadHalfOpenFallback 的瞬时词表里那三个
--     'quota_periodic_exhausted' 分支**永远命中不到**
--   ⇒ G4 的「周期配额半开兜底」在生产上是不可达分支。
--
-- Fix:
--   在 availability_* 分支之后、'suspended' 分支之前插入一条更精确的分支：
--   周期配额耗尽一律报 'quota_periodic_exhausted'。
--   ★ 为什么不动写入路径 ★：availability_state='suspended' 还承载
--   「人工处置挂起 / 鉴权吊销 / 永久配额耗尽」等语义，
--   改写入路径的影响面（管理台状态、探针恢复、auto_revoke）远大于视图口径修正。
--   ★ 为什么这条分支是安全的 ★：is_routable 的判据**不变**
--   （quota_state='periodic_exhausted' 仍不在可路由集合内）
--   ⇒ 只影响「对外报什么原因」，不影响「谁能被路由到」。
--
-- 口径核对（211 真库 2026-12-21）：
--   - 视图 is_routable=FALSE 的原因分布里，quota_* 只有 quota_permanently_exhausted
--     （17 条）——'quota_periodic_exhausted' 计数为 0，正是被 suspended 遮蔽的证据。
--   - 迁移后：周期配额凭据报 'quota_periodic_exhausted'（半开词表内），
--     永久/余额配额仍报 'quota_permanently_exhausted' / 'quota_balance_exhausted'
--     （不在半开词表内 ⇒ 不会被半开试验）。
--
-- Idempotent: YES —— CREATE OR REPLACE VIEW
-- Downstream: 无（只改视图的 CASE 顺序与注释，不改任何表结构）

BEGIN;

CREATE OR REPLACE VIEW public.v_routable_credential_models AS
SELECT
    cmb.id AS binding_id,
    cmb.credential_id,
    cmb.provider_model_id,
    c.tenant_id,
    p.id AS provider_id,
    c.label AS credential_label,
    pm.raw_model_name,
    pm.canonical_id,
    cmb.billing_mode,
    c.plan_type,
    cmb.plan_type_origin,
    (
        p.enabled
        AND COALESCE(p.manual_disabled, FALSE) = FALSE
        AND c.status = 'active'
        AND c.lifecycle_status = 'active'
        AND COALESCE(c.manual_disabled, FALSE) = FALSE
        AND c.availability_state = 'ready'
        AND c.quota_state NOT IN ('permanently_exhausted', 'balance_exhausted', 'periodic_exhausted')
        AND pm.available = TRUE
        AND cmb.available = TRUE
        AND cmb.unavailable_reason IS DISTINCT FROM 'manual'
        AND COALESCE(c.health_status, 'unknown') IN ('healthy', 'unknown')
        AND NOT EXISTS (
            SELECT 1
            FROM node_probe_state nps
            WHERE nps.credential_id = cmb.credential_id
              AND nps.raw_model_name = pm.raw_model_name
              AND nps.last_direct_ok = FALSE
              AND nps.next_retry_at > now()
        )
    ) AS is_routable,
    CASE
        WHEN NOT p.enabled THEN 'provider_disabled'
        WHEN COALESCE(p.manual_disabled, FALSE) THEN 'provider_manual_disabled'
        WHEN c.status <> 'active' THEN 'credential_status_' || c.status
        WHEN c.lifecycle_status <> 'active' THEN 'lifecycle_' || c.lifecycle_status
        WHEN COALESCE(c.manual_disabled, FALSE) THEN 'credential_manual_disabled'
        WHEN c.availability_state = 'cooling' THEN 'availability_cooling'
        WHEN c.availability_state = 'rate_limited' THEN 'availability_rate_limited'
        WHEN c.availability_state = 'auth_failed' THEN 'availability_auth_failed'
        WHEN c.availability_state = 'unreachable' THEN 'availability_unreachable'
        -- ★ 2026-12-21（G4 F1 根因）：周期配额耗尽必须先于 'suspended' 判定。
        -- 写入路径同时置 quota_state='periodic_exhausted' + availability_state='suspended'
        -- ⇒ 原顺序下对外报 'availability_suspended'，把「可恢复的周期配额」
        -- 伪装成「人工挂起」，半开兜底词表里那一条分支永远命中不到。
        WHEN c.quota_state = 'periodic_exhausted' THEN 'quota_periodic_exhausted'
        WHEN c.availability_state = 'suspended' THEN 'availability_suspended'
        WHEN c.quota_state IN ('permanently_exhausted', 'balance_exhausted', 'periodic_exhausted') THEN 'quota_' || c.quota_state
        WHEN c.health_status = 'unreachable' AND c.health_checked_at > now() - interval '1 hour' THEN 'recent_probe_unreachable'
        WHEN NOT pm.available THEN 'model_unavailable'
        WHEN cmb.unavailable_reason = 'manual' THEN 'model_manual_disabled'
        WHEN NOT cmb.available THEN 'binding_unavailable'
        WHEN EXISTS (
            SELECT 1
            FROM node_probe_state nps
            WHERE nps.credential_id = cmb.credential_id
              AND nps.raw_model_name = pm.raw_model_name
              AND nps.last_direct_ok = FALSE
              AND nps.next_retry_at > now()
        ) THEN 'node_probe_failed'
        ELSE NULL
    END AS unavailable_reason
FROM public.credential_model_bindings cmb
JOIN public.credentials c ON c.id = cmb.credential_id
JOIN public.providers p ON p.id = c.provider_id
JOIN public.provider_models pm ON pm.id = cmb.provider_model_id;

GRANT SELECT ON public.v_routable_credential_models TO PUBLIC;

COMMENT ON VIEW public.v_routable_credential_models IS
    'Routable credential-model bindings with quota/availability state gates. '
    'Sync with sql/objects/views/v_routable_credential_models.sql. '
    'Updated by migration 460 (2026-07-27) to add periodic_exhausted to quota_state check. '
    'Updated by migration 1016 (2026-12-21) to report quota_periodic_exhausted before availability_suspended.';

COMMIT;
