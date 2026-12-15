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
-- ⇒ ⇒ ★★ **原样搬运会制造假绿** ★★
--
-- ★ ★★ 原因：★ 366 的建表语句是 **裸 `CREATE TABLE subscription_plans (`**（★ 无
-- ★ ★★ `IF NOT EXISTS` ★）⇒ ⇒ 若正典通道已有该表 ⇒ 它**建不出来** ⇒ ⇒ 门
-- ★ 转绿（★ 文件已投递 ★）⇒ ⇒ ★★ **但那 14 列永远不会出现** ⇒ ⇒ ★★ 运行时
-- ★ ★★ 仍然 **42703／42P01** ⇒ ⇒ ★★ **门绿 ＋ 运行时红 ＝ 最坏组合** ★★
--
-- ★ ⇒ ⇒ ★★ **出路 A 的唯一正确形态**：★★
-- ★ ★★ **新增一条编号更高的正典增量迁移、对在役表做 `ALTER TABLE ... ADD COLUMN`**
-- ★ ★★ （★ `IF NOT EXISTS` ⇒ **幂等** ★ ⇒ ⇒ 重放安全 ★★）
--
-- # ★★★ L433 轮修订（★ 2026-12-15 部署前实测 ★）：★ 形状容错 ★★★
--
-- ★ ★★ **缘起**：★ 本迁移按「211 在役表的形状」写死了种子 INSERT 的列清单 ⇒ ★
-- ★ ★★ 在 **154/245 的生产库（252 PG）** 上**必炸** ⇒ ⇒ 部署会在迁移步被拦下。
-- ★ ★★ **实测证据**（★ 事务内 ＋ ROLLBACK ＋ 零生产写 ★）：
-- ★ ★★   · `public.subscription_plans` 在 252 PG 上**不是** 211 的 legacy 形状，
-- ★ ★★     而是**老基线建的「计费形状」**（12 列：`id`/`plan_code`(UNIQUE)/
-- ★ ★★     `plan_type`(CHECK tokenplan|api)/`display_name`/`description`/
-- ★ ★★     `billing_model`(CHECK monthly|payg)/`base_price_cents`/`is_active`/
-- ★ ★★     `display_order`/`engine_config`/`created_at`/`updated_at`，**5 行**）★
-- ★ ★★     ⇒ `code`/`tier`/`name`/`price_cents`/`monthly_credits`/`enabled`/
-- ★ ★★       `sort_order` **一个都没有**（实测 `legacy_cols_present = 0`）★
-- ★ ★★   · 原样跑本迁移的种子 ⇒ `ERROR: column "code" of relation
-- ★ ★★     "subscription_plans" does not exist`（**实测逐字**）★
-- ★ ★★   · 且 252 PG 上 **`public.billing_configs` 根本不存在**（实测 0 行；
-- ★ ★★     而 `schema_migrations` 里**记着 1008 已 applied** ⇒ 库与台账不一致
-- ★ ★★     ⇒ 无条件 `ALTER TABLE public.billing_configs` 会 **42704**）★
-- ★ ★★ ⇒ ⇒ ★★ 本迁移**必须按目标表的真实形状分支**，★ 否则「落地即炸」。
--
-- ★ ★★ **本轮改了三处**（★ 都是「按形状分支」，★ 不改语义 ★）：
-- ★ ★★   ① 种子 INSERT ⇒ 包进 `DO` 块：★ **legacy 形状**（★ 211 ★）⇒ 写两套列
-- ★ ★★     ＋ `ON CONFLICT (code) DO NOTHING`；★ **计费形状**（★ 252 PG ★）⇒ 只写
-- ★ ★★     admin 侧那套列 ＋ `ON CONFLICT DO NOTHING`（★ 该形状的 `plan_code` 上
-- ★ ★★     有 UNIQUE ⇒ 幂等 ★）。
-- ★ ★★   ② `billing_configs` 段 ⇒ 包进 `DO` 块：★ **该表不存在就整段跳过**
-- ★ ★★     （★ 252 PG ★）；★ 且外键列类型**跟 `subscription_plans.id` 对齐**
-- ★ ★★     （★ 在役表 id 是 `integer`、基线表是 `bigint` ⇒ 固定 bigint 会报
-- ★ ★★     「Key columns ... are of incompatible types」★）。
-- ★ ★★   ③ `.down.sql` 同款分支：★ 只删**本迁移真正新增过**的列 ⇒ 不会误删
-- ★ ★★     计费形状里**本来就有的** 7 列（★ 删了＝毁数据 ★）。
--
-- # ★★ 幂等性（★ 六点同步门与 `TestPi971MigrationIsIdempotent` 的要求 ★★）
--
-- ★ ① 全部 DDL 用 `IF NOT EXISTS`（★ 列、索引、约束 ★）；
-- ★ ② 无裸 `CREATE TABLE`（★ 表已存在 ⇒ 不碰 ★）；
-- ★ ③ 种子用 `ON CONFLICT ... DO NOTHING`（★ 366 原件无此项 ⇒ 重放会撞唯一键 ★）；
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
-- **可空**（★ 表里已有行 ⇒ 加 NOT NULL 会失败 ★）⇒ ⇒ 「可空 + 唯一索引」
-- 等价于「唯一但允许历史行为空」⇒ 既有行不必回填 ★
CREATE UNIQUE INDEX IF NOT EXISTS idx_subscription_plans_plan_code
    ON public.subscription_plans (plan_code)
    WHERE plan_code IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_subscription_plans_active
    ON public.subscription_plans (is_active)
    WHERE is_active;

CREATE INDEX IF NOT EXISTS idx_subscription_plans_type
    ON public.subscription_plans (plan_type);

-- ───────────────────────────────────────────────────────────────────────────
-- ② billing_configs：补 3 列
-- ───────────────────────────────────────────────────────────────────────────
-- ★ ★★ L433 轮修订（★ 部署前实测 ★）：★ 252 PG 上该表**不存在**（★ 而台账记着
-- ★ ★★ 1008 已 applied ★）⇒ ★★ 无条件 ALTER 会 42704 ⇒ ★★ 整段按「表在不在」
-- ★ ★★ 分支；★ 且外键列类型跟 `subscription_plans.id` 对齐（★ integer vs
-- ★ ★★ bigint 不兼容会报「incompatible types」★）★★
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM information_schema.tables
                WHERE table_schema = 'public' AND table_name = 'billing_configs') THEN
        IF EXISTS (SELECT 1 FROM information_schema.columns
                    WHERE table_schema = 'public' AND table_name = 'subscription_plans'
                      AND column_name = 'id' AND data_type = 'integer') THEN
            ALTER TABLE public.billing_configs
                ADD COLUMN IF NOT EXISTS subscription_plan_id INTEGER REFERENCES public.subscription_plans(id),
                ADD COLUMN IF NOT EXISTS plan_started_at      TIMESTAMPTZ,
                ADD COLUMN IF NOT EXISTS plan_expires_at      TIMESTAMPTZ;
        ELSE
            ALTER TABLE public.billing_configs
                ADD COLUMN IF NOT EXISTS subscription_plan_id BIGINT REFERENCES public.subscription_plans(id),
                ADD COLUMN IF NOT EXISTS plan_started_at      TIMESTAMPTZ,
                ADD COLUMN IF NOT EXISTS plan_expires_at      TIMESTAMPTZ;
        END IF;
        CREATE INDEX IF NOT EXISTS idx_billing_configs_plan
            ON public.billing_configs (subscription_plan_id)
            WHERE subscription_plan_id IS NOT NULL;
    END IF;
END $$;

-- ───────────────────────────────────────────────────────────────────────────
-- ③ 种子套餐（★ 366 原件 5 条 ⇒ 幂等版：★ ON CONFLICT DO NOTHING ★）
-- ───────────────────────────────────────────────────────────────────────────
-- ★ ★★ L433 轮修订（★ 部署前实测 ★）：★ 目标表有两种**互不兼容**的形状 ⇒ ★★
-- ★ ★★ 种子必须**按形状分支**，★ 否则在 252 PG 上 42703（★ 实测逐字：
-- ★ ★★ `column "code" of relation "subscription_plans" does not exist` ★）★★
-- ★ ★★   · **legacy 形状**（★ 211 在役表：★ `code`/`tier`/`name`/`price_cents`/
-- ★ ★★     `monthly_credits`/`enabled`/`sort_order` ★）⇒ 写两套列（★ admin 侧
-- ★ ★★     ＋ maas 侧 ★）⇒ 与 L432 原意一致 ★。
-- ★ ★★   · **计费形状**（★ 252 PG 的老基线表 ★）⇒ 只写 admin 侧那套列
-- ★ ★★     （★ `plan_code` 上有 UNIQUE ⇒ `ON CONFLICT DO NOTHING` 幂等 ★）。
-- ★ ★★ ★ ★★ 而**两种形状都不动**在役表那 5 个 legacy 列（★ 那是 maas 面的
-- ★ ★★     NOT NULL 写模型 ★）⇒ ★ 「两套写模型并存但互不覆盖」。
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM information_schema.columns
                WHERE table_schema = 'public' AND table_name = 'subscription_plans'
                  AND column_name = 'code')
       AND EXISTS (SELECT 1 FROM information_schema.columns
                WHERE table_schema = 'public' AND table_name = 'subscription_plans'
                  AND column_name = 'tier')
       AND EXISTS (SELECT 1 FROM information_schema.columns
                WHERE table_schema = 'public' AND table_name = 'subscription_plans'
                  AND column_name = 'price_cents')
       AND EXISTS (SELECT 1 FROM information_schema.columns
                WHERE table_schema = 'public' AND table_name = 'subscription_plans'
                  AND column_name = 'monthly_credits')
       AND EXISTS (SELECT 1 FROM information_schema.columns
                WHERE table_schema = 'public' AND table_name = 'subscription_plans'
                  AND column_name = 'enabled')
       AND EXISTS (SELECT 1 FROM information_schema.columns
                WHERE table_schema = 'public' AND table_name = 'subscription_plans'
                  AND column_name = 'sort_order') THEN
        -- ── legacy 形状（211 在役表）：两套列一起写 ──────────────────────────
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
             'payg-api-advanced','api', '{"zh":"按量付费（高级）","en":"Pay per call with advanced features"}'::jsonb,
             '{"zh":"按量付费（高级）","en":"Pay per call with advanced features"}'::jsonb,
             '[]'::jsonb, 'pay_as_you_go', 0, 'CNY', NULL, NULL, NULL, true, false, 5)
        ON CONFLICT (code) DO NOTHING;
    ELSE
        -- ── 计费形状（252 PG 老基线表）：只写 admin 侧那套列 ─────────────────
        -- ★ 该形状的 `plan_code` 上有 UNIQUE（`subscription_plans_plan_code_key`）
        -- ★ ⇒ `ON CONFLICT DO NOTHING` 幂等（★ 已有同 plan_code 的行 ⇒ 跳过 ★）
        -- ★ `billing_model` 在该形状上是 NOT NULL + CHECK(monthly|payg) ⇒ 必须给
        -- ★ `display_name` 是 varchar(100) ⇒ 给纯文本（★ 不是 legacy 分支的 JSONB ★）
        INSERT INTO public.subscription_plans
            (plan_code, plan_type, display_name, description, features, billing_mode,
             base_price_cents, currency, monthly_quota, overage_rate_cents, window_quotas,
             is_active, is_featured, display_order, billing_model)
        VALUES
            ('basic-tokenplan',  'tokenplan', 'Basic Token Plan',
             '适合个人和小团队 / For individuals and small teams',
             '[]'::jsonb, 'token_plan', 9900, 'CNY', NULL, NULL, NULL, true, true, 1, 'monthly'),
            ('pro-tokenplan',    'tokenplan', 'Pro Token Plan',
             '适合成长型团队 / For growing teams',
             '[]'::jsonb, 'token_plan', 29900, 'CNY', NULL, NULL, NULL, true, true, 2, 'monthly'),
            ('enterprise-tokenplan', 'tokenplan', 'Enterprise Token Plan',
             '适合企业级场景 / For enterprise use',
             '[]'::jsonb, 'token_plan', 99900, 'CNY', NULL, NULL, NULL, true, false, 3, 'monthly'),
            ('payg-api',         'api', 'PAYG API',
             '按调用量付费 / Pay per call',
             '[]'::jsonb, 'pay_as_you_go', 0, 'CNY', NULL, NULL, NULL, true, false, 4, 'payg'),
            ('payg-api-advanced','api', 'PAYG Advanced API',
             '按量付费（高级） / Pay per call with advanced features',
             '[]'::jsonb, 'pay_as_you_go', 0, 'CNY', NULL, NULL, NULL, true, false, 5, 'payg')
        ON CONFLICT DO NOTHING;
    END IF;
END $$;

-- ───────────────────────────────────────────────────────────────────────────
-- ④ schema_migrations 自登记（★ 幂等：★ ON CONFLICT ★）
-- ───────────────────────────────────────────────────────────────────────────
INSERT INTO public.schema_migrations (version, description)
VALUES ('1015', 'subscription_plans: admin-facing write model (14 columns) + billing_configs plan linkage (3 columns), applied as ALTER on the live table (idempotent, shape-tolerant)')
ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;

COMMIT;

-- ───────────────────────────────────────────────────────────────────────────
-- ★ 实测（★ 部署前的「量具」证据 ★ · 2026-12-15 L433 轮）
-- ───────────────────────────────────────────────────────────────────────────
--
-- ★ ★★ 量的是**哪个环境哪张表**：★ **252 PG（★ 154／245 生产共用的 llm_gateway ★）**
-- ★ ★★ 上的 **`public.subscription_plans`**（★ 实测 **5 行**、★ 计费形状 ★）。
-- ★ ★★ 量的是**哪一段**：★ 上面 ① 的 **ALTER 段**（★ `ADD COLUMN` × 14 ＋
-- ★ ★★ `CREATE INDEX` × 3 ★）—— ★ **不含** ②（★ 该库无 `billing_configs` ⇒
-- ★ ★★ 走分支跳过 ⇒ **0 DDL** ★）与 ③（★ 5 行种子 ⇒ 毫秒级 ★）。
-- ★ ★★ 量出多少：★ **整段 954–1439 ms**（★ 3 次连续实测，★ **含** ssh ＋ psql
-- ★ ★★ 连接开销（★ 约 0.5–0.9s ★）⇒ ★ **DDL 本身 < 500 ms** ★）。
-- ★ ★★ 锁面：★ `ADD COLUMN` ＝ ACCESS EXCLUSIVE（★ 瞬时 ★）＋ `CREATE INDEX`
-- ★ ★★ ＝ SHARE（★ **非 CONCURRENTLY** ⇒ 阻塞写 ★ · ★ 5 行表 ⇒ 毫秒级 ★）。
-- ★ ★★ 预算落法：★ `lock_timeout = '5s'`（★ 等锁超时就快速失败、★ 不堵全库 ★）
-- ★ ★★ ＋ `statement_timeout = '10min'`（★ 按 761／997 先例抬到 10min 量级 ★）
-- ★ ★★ ⇒ ★ **与实测（< 0.5s）之间有 ~600× 余量** ★ ⇒ ★ 预算不是拍脑袋 ★。
-- ★ ★★ 若将来这张表长到**百万行**级别 ⇒ ★ 按 761 先例**另立新迁移**并重测
-- ★ ★★ （★ 不要改本文件的字节 ★ ★ 已 applied 环境改字节＝L23 同款分叉 ★）。
