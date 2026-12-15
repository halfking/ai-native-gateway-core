-- ============================================================
-- 迁移 1015 回滚: 删除 subscription_plans 的 admin 写模型 14 列 + billing_configs 3 列
-- 目的：回滚 1015_subscription_plans_commerce_columns.sql
-- 日期：2026-12-15
-- 回滚后果（如实登记）：管理面保存的套餐展示信息（plan_code/display_name/
--   features/window_quotas 等）与租户订阅的套餐关联（billing_configs 的
--   subscription_plan_id/plan_started_at/plan_expires_at）随列删除不可恢复；
--   删除后 admin 面退回到「只读在役表那套写模型（code/tier/name/price_cents）」，
--   而 maas 面（billing/orders/marketing_admin）**不受影响**（它用的是在役那套列）。
-- ============================================================

SET lock_timeout = '5s';
SET statement_timeout = '10min';

BEGIN;

-- 索引先删（列删掉时索引会一并消失，但显式删除让回滚意图可读）
DROP INDEX IF EXISTS public.idx_subscription_plans_plan_code;
DROP INDEX IF EXISTS public.idx_subscription_plans_active;
DROP INDEX IF EXISTS public.idx_subscription_plans_type;
DROP INDEX IF EXISTS public.idx_billing_configs_plan;

ALTER TABLE public.billing_configs
    DROP COLUMN IF EXISTS subscription_plan_id,
    DROP COLUMN IF EXISTS plan_started_at,
    DROP COLUMN IF EXISTS plan_expires_at;

ALTER TABLE public.subscription_plans
    DROP COLUMN IF EXISTS plan_code,
    DROP COLUMN IF EXISTS plan_type,
    DROP COLUMN IF EXISTS display_name,
    DROP COLUMN IF EXISTS description,
    DROP COLUMN IF EXISTS features,
    DROP COLUMN IF EXISTS billing_mode,
    DROP COLUMN IF EXISTS base_price_cents,
    DROP COLUMN IF EXISTS currency,
    DROP COLUMN IF EXISTS monthly_quota,
    DROP COLUMN IF EXISTS overage_rate_cents,
    DROP COLUMN IF EXISTS window_quotas,
    DROP COLUMN IF EXISTS is_active,
    DROP COLUMN IF EXISTS is_featured,
    DROP COLUMN IF EXISTS display_order;

-- 从台账删除迁移记录
DELETE FROM public.schema_migrations WHERE version = '1015';

COMMIT;
