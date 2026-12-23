-- ============================================================
-- 迁移 1018 回滚: 删除三级周期性额度策略表
-- 目的：回滚 1018_period_quota_policies.sql
-- 日期：2026-12-23
-- 回滚后果（如实登记）：所有 tenant/org/user 周期额度配置（daily/weekly/
--   monthly）随表删除不可恢复；数据面预检在表缺失时 fail-open（不拦截）。
-- ============================================================

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

DROP TABLE IF EXISTS public.period_quota_policies;

-- 从台账删除迁移记录
DELETE FROM public.schema_migrations WHERE version = '1018';

COMMIT;
