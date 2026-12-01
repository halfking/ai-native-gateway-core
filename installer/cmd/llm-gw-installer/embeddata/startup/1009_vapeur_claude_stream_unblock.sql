-- 1009_vapeur_claude_stream_unblock.sql
-- Flip Vapeur Claude bindings back to stream_mode='both'.
--
-- 背景（2026-12-01 r1061 事故轮，211 生产活体复放）：
--   迁移 868（2026-10-03）把 Vapeur Claude 绑定置为 non_stream_only，
--   依据是「上游对该组合拒绝流式」。2026-12-01 14:4x +08 在 211 上
--   直打 vapeur（api.vapeur.ai/v1/messages，credential 99042）实测：
--   claude-sonnet-5-5 + stream:true ⇒ 200 且 SSE 内容逐 token 正常
--   （网关日志 upstream_call_starting is_stream=true ⇒ upstream 200）。
--   ⇒ 868 的限制已过期（上游语义升级；与 adaptive-thinking 2026-11-13
--   翻转同款形态：同中继同模型的老约束被上游静默放开）。
--
-- 事故链：apiclaude（唯一 stream=both 的 claude-sonnet-5-5 供应商族）
--   502 故障窗 ⇒ 仅剩 vapeur 可路由 ⇒ ZCode 流式请求撞上 stream-mode
--   门（868 配套的 filterCandidatesByStreamMode，executor.go）⇒
--   "all 0 candidates failed: no candidate permits stream requests" ⇒
--   客户端 unsupported_feature 硬失败。解封 vapeur 后，故障窗内流式
--   请求可落到 vapeur（实测 200），整族不再有"全候选被流式门清零"
--   的形态。
--
-- 范围：只翻「当前仍为 non_stream_only」的 vapeur claude 绑定；
--   幂等（IS DISTINCT FROM）；其余供应商/模型的绑定零触碰。
-- 回滚：1009 down 还原为 non_stream_only（同 868 种子口径）。

-- ★ 2026-12-01 L253 轮补事务包裹（★ 门 `TestMultiStatementStartupMigrationsAreTransactionWrapped`
--   指出本迁移是【多语句且未包裹】、★ 且不在基线 pin 里 ⇒ ★ 不能靠豁免台账糊过去 ★
--   ⇒ ★ 按 1007／1008 同款形态补 BEGIN/COMMIT ＋ 锁守卫（★ 机械补全、★ 不改语义 ★）★★
BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

UPDATE public.credential_model_bindings cmb
SET stream_mode = 'both',
    updated_at = NOW()
FROM public.credentials c
JOIN public.providers p ON p.id = c.provider_id
JOIN public.provider_models pm ON pm.provider_id = p.id
WHERE cmb.credential_id = c.id
  AND cmb.provider_model_id = pm.id
  AND lower(p.code) = 'vapeur'
  AND (
      lower(pm.raw_model_name) LIKE 'claude%'
      OR lower(COALESCE(pm.standardized_name, '')) LIKE 'claude%'
      OR lower(COALESCE(pm.outbound_model_name, '')) LIKE 'claude%'
  )
  AND cmb.stream_mode IS DISTINCT FROM 'both';

COMMENT ON COLUMN public.credential_model_bindings.stream_mode IS
    'Allowed client transport for this credential-model binding: both (default), stream_only, or non_stream_only. 1009 (2026-12-01) re-opened vapeur claude to streaming after live verification showed the upstream accepts it (868 restriction obsolete).';

COMMIT;
