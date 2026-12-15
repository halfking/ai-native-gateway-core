-- ============================================================
-- 迁移 1015 回滚: 删除 subscription_plans 的 admin 写模型列 + billing_configs 3 列
-- 目的：回滚 1015_subscription_plans_commerce_columns.sql
-- 日期：2026-12-15
--
-- ★ ★★ L433 轮修订（★ 部署前实测 ★）：★ **按形状分支** ★
--   实测事实：同一张表 `public.subscription_plans` 在两个环境里是**两种形状**——
--     · legacy 形状（211 在役表）：有 code/tier/name/price_cents/monthly_credits/
--       enabled/sort_order ⇒ ★ 1015 的 14 列**全是新增** ⇒ 回滚删 14 列。
--     · 计费形状（252 PG 老基线表）：**本来就有** plan_code/plan_type/
--       display_name/description/base_price_cents/is_active/display_order
--       ⇒ ★★ 回滚若照抄「删 14 列」⇒ **会删掉 7 个本来就有的列** ⇒
--       ★★ 那就是毁数据（★ 连 `plan_code` 上的 UNIQUE 约束一起没 ★）★★
--       ⇒ ★★ 所以**只删本迁移真正新增过的那几列**。
--   billing_configs 侧同理：表不存在 ⇒ 整段跳过。
--
-- 回滚后果（如实登记）：管理面保存的套餐展示信息（features/billing_mode/
--   currency/monthly_quota/overage_rate_cents/window_quotas/is_featured 等
--   本迁移新增列上的值）与租户订阅的套餐关联（billing_configs 的
--   subscription_plan_id/plan_started_at/plan_expires_at）随列删除不可恢复；
--   在 legacy 形状上还会一并删除 plan_code/plan_type/display_name/description/
--   base_price_cents/is_active/display_order（★ 那 7 列是 1015 在该形状上加的 ★）；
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

DO $$
BEGIN
    -- ① billing_configs：表在才动它，且外键列类型跟 subscription_plans.id 对齐
    IF EXISTS (SELECT 1 FROM information_schema.tables
                WHERE table_schema = 'public' AND table_name = 'billing_configs') THEN
        ALTER TABLE public.billing_configs
            DROP COLUMN IF EXISTS subscription_plan_id,
            DROP COLUMN IF EXISTS plan_started_at,
            DROP COLUMN IF EXISTS plan_expires_at;
    END IF;

    -- ② subscription_plans：按形状决定删哪些列
    IF EXISTS (SELECT 1 FROM information_schema.columns
                WHERE table_schema = 'public' AND table_name = 'subscription_plans'
                  AND column_name = 'code')
       AND EXISTS (SELECT 1 FROM information_schema.columns
                WHERE table_schema = 'public' AND table_name = 'subscription_plans'
                  AND column_name = 'tier')
       AND EXISTS (SELECT 1 FROM information_schema.columns
                WHERE table_schema = 'public' AND table_name = 'subscription_plans'
                  AND column_name = 'price_cents') THEN
        -- legacy 形状：1015 加的 14 列全是新增 ⇒ 全删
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
    ELSE
        -- 计费形状：★ 只删 1015 **新增**的那 7 列 ★
        -- （plan_code/plan_type/display_name/description/base_price_cents/
        --   is_active/display_order 是该形状**本来就有的** ⇒ 不碰 ★）
        ALTER TABLE public.subscription_plans
            DROP COLUMN IF EXISTS features,
            DROP COLUMN IF EXISTS billing_mode,
            DROP COLUMN IF EXISTS currency,
            DROP COLUMN IF EXISTS monthly_quota,
            DROP COLUMN IF EXISTS overage_rate_cents,
            DROP COLUMN IF EXISTS window_quotas,
            DROP COLUMN IF EXISTS is_featured;
    END IF;
END $$;

-- 从台账删除迁移记录
DELETE FROM public.schema_migrations WHERE version = '1015';

COMMIT;
