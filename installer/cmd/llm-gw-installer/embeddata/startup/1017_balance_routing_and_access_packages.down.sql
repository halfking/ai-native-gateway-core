-- ============================================================
-- 迁移 1017 回滚: 删除余额归一化元数据列 + 访问套餐四表
-- 目的：回滚 1017_balance_routing_and_access_packages.sql
-- 日期：2026-12-21
-- 回滚后果（如实登记）：凭据上限时余额/到期时间/计划名义价值/消耗类型的配置
--   随列删除不可恢复；四张访问套餐表（包、成员、授权、价格）整体删除不可恢复；
--   未被任何套餐覆盖的资源仍按既有路由行为工作（包门只对已打包资源生效）。
-- ============================================================

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

DROP TABLE IF EXISTS public.access_package_prices;
DROP TABLE IF EXISTS public.access_package_grants;
DROP TABLE IF EXISTS public.access_package_members;
DROP TABLE IF EXISTS public.access_packages;

ALTER TABLE public.credentials
    DROP CONSTRAINT IF EXISTS credentials_balance_spend_mode_check,
    DROP COLUMN IF EXISTS balance_expiring_usd,
    DROP COLUMN IF EXISTS balance_expires_at,
    DROP COLUMN IF EXISTS balance_period_value_usd,
    DROP COLUMN IF EXISTS balance_spend_mode;

-- 从台账删除迁移记录
DELETE FROM public.schema_migrations WHERE version = '1017';

COMMIT;
