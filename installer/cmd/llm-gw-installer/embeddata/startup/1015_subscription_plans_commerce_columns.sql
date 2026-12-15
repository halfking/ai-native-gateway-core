-- 1015_subscription_plans_commerce_columns.sql
--
-- ★ ★★ 2026-12-15（L432 轮 · owner 裁决③「366 投递缺口族」出路 A）：★★
-- ★ ★★ 把 `subscription_plans` 的**第二套写模型**（★ admin 面用的 14 列 ★）与
-- ★ ★★ `billing_configs` 的 3 列，**对在役表**补齐 —— ★ ★★ 而不是把冻结通道的
-- ★ ★★ `db/migrations/366_subscription_plans.sql` 原样搬进投递通道 ★★
--
-- # ★★★ 为什么不能「原样搬运 366」（★ L418 裁决单已查实 ★★★）
--
-- ★ ★★ 正典通道**已经存在一张同名同表**（★ `007_maas_billing.sql` 建表 ＋
-- ★ ★★ `934_subscription_plan_commerce_columns.sql` 补 9 列 ★）⇒ ⇒ ★★★ 而它的
-- ★ ★★ 形状与 366 **完全不同**（★ `code`/`tier`/`name`/`price_cents`… ★）★★
-- ⇒ ⇒ ★★★ **原样搬运会制造假绿** ★★★
--
-- ★ ★★ 原因：★ 366 的建表语句是 **裸 `CREATE TABLE subscription_plans (`**（★ 无
-- ★ ★★ `IF NOT EXISTS` ★）⇒ ⇒ 若正典通道已有该表 ⇒ 它**建不出来** ⇒ ⇒ 门
-- ★ ★★ 转绿（★ 文件已投递 ★）⇒ ⇒ ★★ **但那 14 列永远不会出现** ⇒ ⇒ ★★ 运行时
-- ★ ★★ 仍然 **42703／42P01** ⇒ ⇒ ★★ **门绿 ＋ 运行时红 ＝ 最坏组合** ★★
--
-- ★ ★★ ⇒ ⇒ **出路 A 的唯一正确形态**：★★
-- ★ ★★ **新增一条编号更高的正典增量迁移、对在役表做 `ALTER TABLE ... ADD COLUMN`**
-- ★ ★★ （★ `IF NOT EXISTS` ⇒ **幂等** ★ ⇒ ⇒ 重放安全 ★★）
--
-- # ★★ 幂等性（★ 六点同步门与 `TestPi971MigrationIsIdempotent` 的要求 ★★）
--
-- ★ ① 全部 DDL 用 `IF NOT EXISTS`（★ 列、索引、约束 ★）；
-- ★ ② 无裸 `CREATE TABLE`（★ 表已存在 ⇒ 不碰 ★）；
-- ★ ③ 种子用 `ON CONFLICT DO NOTHING`（★ 366 原件无此项 ⇒ 重放会撞唯一键 ★）；
-- ★ ④ 写 `schema_migrations` 自登记行、★ 带 `ON CONFLICT`（★ 否则重放报错 ★）。

-- ───────────────────────────────────────────────────────────────────────────
-- ① subscription_plans：补 admin 面写模型需要的 14 列
-- ───────────────────────────────────────────────────────────────────────────
BEGIN;

-- ★ ★★ 锁守卫（★ 沿 1011／1012／1014 口径 ★）：★★
-- ★ 本迁移对在役表做 ADD COLUMN（★ 强锁 DDL ★）⇒ ★ 若等锁期间无超时、★
-- ★ ★★ 会把全库堵住（★ 参见仓内 §44 ★★）⇒ ⇒ ★★ **必须自带 lock_timeout ★★ ★
-- ★ ★★ 而 statement_timeout 给足 10min（★ 改列元数据在大事务表上可能较慢 ★★）★★
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

ALTER TABLE public.subscription_plans
    ADD COLUMN IF NOT EXISTS plan_code          VARCHAR(64),
    ADD COLUMN IF NOT EXISTS plan_type          VARCHAR(32) NOT NULL DEFAULT 'tokenplan',
    ADD COLUMN IF NOT EXISTS display_name       JSONB       NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS description        JSONB,
    ADD COLUMN IF NOT EXISTS features           JSONB,
    ADD COLUMN IF NOT EXISTS billing_mode       VARCHAR(32) NOT NULL DEFAULT 'token_plan',
    ADD COLUMN IF NOT EXISTS base_price_cents   BIGINT      NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS currency           VARCHAR(8)  DEFAULT 'CNY',
    ADD COLUMN IF NOT EXISTS monthly_quota      BIGINT,
    ADD COLUMN IF NOT EXISTS overage_rate_cents BIGINT,
    ADD COLUMN IF NOT EXISTS window_quotas      JSONB,
    ADD COLUMN IF NOT EXISTS is_active          BOOLEAN     DEFAULT true,
    ADD COLUMN IF NOT EXISTS is_featured        BOOLEAN     DEFAULT false,
    ADD COLUMN IF NOT EXISTS display_order      INT         DEFAULT 0;

-- ★ `plan_code` 在 366 原件里是 `UNIQUE NOT NULL`；★ 在**在役表**上它只能是
-- ★ **可空**（★ 表里已有行 ⇒ 加 NOT NULL 会失败 ★）⇒ ⇒ 「可空 + 唯一索引」
-- ★ 等价于「唯一但允许历史行为空」⇒ ⇒ 既有行不必回填 ★
CREATE UNIQUE INDEX IF NOT EXISTS idx_subscription_plans_plan_code
    ON public.subscription_plans (plan_code)
    WHERE plan_code IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_subscription_plans_active
    ON public.subscription_plans (is_active)
    WHERE is_active;

CREATE INDEX IF NOT EXISTS idx_subscription_plans_type
    ON public.subscription_plans (plan_type);

-- ───────────────────────────────────────────────────────────────────────────
-- ② billing_configs：补 3 列（★ 366 原件无 IF NOT EXISTS ⇒ 重放会炸 ★）
-- ───────────────────────────────────────────────────────────────────────────
ALTER TABLE public.billing_configs
    ADD COLUMN IF NOT EXISTS subscription_plan_id BIGINT REFERENCES public.subscription_plans(id),
    ADD COLUMN IF NOT EXISTS plan_started_at      TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS plan_expires_at      TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_billing_configs_plan
    ON public.billing_configs (subscription_plan_id)
    WHERE subscription_plan_id IS NOT NULL;

-- ───────────────────────────────────────────────────────────────────────────
-- ③ 种子套餐（★ 366 原件 5 条 ★ ⇒ ★ 幂等版：★ ON CONFLICT DO NOTHING ★）
-- ───────────────────────────────────────────────────────────────────────────
-- ★ ★★ **只填 admin 面那套列**（★ `plan_code` 等 ★）⇒ ⇒ **不动在役表的
-- ★ ★★ `code`/`tier`/`name`/`price_cents`/`monthly_credits`（★ 那些是 NOT NULL
-- ★ ★★ 且已被 maas 面写入 ★）⇒ ⇒ ★★ **两套写模型并存但互不覆盖** ★★
-- ★ ★★ ⇒ ★ ★★ 这正是 admin 面查询 `subscription_plans` 时要的那套形状 ★★
INSERT INTO public.subscription_plans
    (code, tier, name, price_cents, monthly_credits, enabled, sort_order,
     plan_code, plan_type, display_name, description, features, billing_mode,
     base_price_cents, currency, monthly_quota, overage_rate_cents, window_quotas,
     is_active, is_featured, display_order)
VALUES
    ('basic-tokenplan',  'basic', '基础版',   9900,  0, true, 1,
     'basic-tokenplan',  'tokenplan', '{"zh":"基础版","en":"Basic Plan"}'::jsonb,
     '{"zh":"适合个人和小团队","en":"For individuals and small teams"}'::jsonb,
     '[]'::jsonb, 'token_plan', 9900, 'CNY', NULL, NULL, NULL, true, true, 1),
    ('pro-tokenplan',    'pro',   '专业版',  29900,  0, true, 2,
     'pro-tokenplan',    'tokenplan', '{"zh":"专业版","en":"Pro Plan"}'::jsonb,
     '{"zh":"适合成长型团队","en":"For growing teams"}'::jsonb,
     '[]'::jsonb, 'token_plan', 29900, 'CNY', NULL, NULL, NULL, true, true, 2),
    ('enterprise-tokenplan', 'max', '企业版', 99900, 0, true, 3,
     'enterprise-tokenplan', 'tokenplan', '{"zh":"企业版","en":"Enterprise Plan"}'::jsonb,
     '{"zh":"适合企业级场景","en":"For enterprise use"}'::jsonb,
     '[]'::jsonb, 'token_plan', 99900, 'CNY', NULL, NULL, NULL, true, false, 3),
    ('payg-api',         'basic', '按量 API',    0,  0, true, 4,
     'payg-api',         'api', '{"zh":"按量付费","en":"Pay as you go"}'::jsonb,
     '{"zh":"按调用量付费","en":"Pay per call"}'::jsonb,
     '[]'::jsonb, 'pay_as_you_go', 0, 'CNY', NULL, NULL, NULL, true, false, 4),
    ('payg-api-advanced','pro',   '按量 API 高级版', 0, 0, true, 5,
     'payg-api-advanced','api', '{"zh":"按量付费（高级）","en":"Pay as you go (advanced)"}'::jsonb,
     '{"zh":"按调用量付费，含高级能力","en":"Pay per call with advanced features"}'::jsonb,
     '[]'::jsonb, 'pay_as_you_go', 0, 'CNY', NULL, NULL, NULL, true, false, 5)
ON CONFLICT (code) DO NOTHING;

-- ───────────────────────────────────────────────────────────────────────────
-- ④ schema_migrations 自登记（★ 幂等：★ ON CONFLICT ★）
-- ───────────────────────────────────────────────────────────────────────────
INSERT INTO public.schema_migrations (version, description)
VALUES ('1015', 'subscription_plans: admin-facing write model (14 columns) + billing_configs plan linkage (3 columns), applied as ALTER on the live table (idempotent)')
ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;

COMMIT;
