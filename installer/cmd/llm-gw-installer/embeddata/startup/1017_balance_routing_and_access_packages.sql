-- ============================================================
-- 迁移 1017: 余额归一化路由元数据 + 租户访问套餐四表
-- 目的：
--   ① credentials 增加余额归一化所需四列（限时余额、到期时间、计划名义价值、
--      消耗类型），支撑「限时余额与总余额、百分比与金额」落到可比绝对量值；
--   ② 新增 access_packages / access_package_members / access_package_grants /
--      access_package_prices 四表，支撑「模型/节点/供应商组成套餐包，只允许
--      特定租户使用」与统一套餐定价。
-- 口径：
--   · 不改写既有 balance_usd / balance_currency / balance_floor_usd 语义；
--     balance_expiring_usd 是 balance_usd 内的限时部分，balance_spend_mode
--     默认 'balanced'（旧行自动获得默认值，行为不变）。
--   · 四张套餐表均为新表（CREATE TABLE IF NOT EXISTS），grant 与 price 随
--     包删除级联；member 为多态引用（无外键），由应用层校验。
-- 依赖：providers / credentials / models_canonical 既有表（多态引用不建外键）
-- 日期：2026-12-21
-- 幂等：ALTER TABLE ADD COLUMN IF NOT EXISTS ＋ CREATE TABLE IF NOT EXISTS ＋
--       CREATE INDEX IF NOT EXISTS ＋ 约束 DO 块 ＋ 台账自登记 ON CONFLICT
--       DO UPDATE ＋ 自带 BEGIN/COMMIT ⇒ 重放安全。
--
-- 实测（2026-12-21，本地一次性 Postgres 17.11 容器，stub credentials 表
--       1000 行 + schema_migrations）：
--   · 首次 apply：墙钟约 0.11s（含 docker exec 连接开销；DDL 本身毫秒级，
--     ADD COLUMN 为元数据级、四张新表为空表建 3 条索引扫 0 行）；
--   · 幂等重放：约 0.08s（NOTICE 跳过已存在列/表/索引）；
--   · down + up 往返：约 0.09s。
--   · 预算落法：lock_timeout='5s'（等锁快速失败不堵全库）＋
--     statement_timeout='10min'（对 0.11s 实测有 >5000× 余量；211 credentials
--     仅百行级、套餐四表全新建 ⇒ 无大表扫描风险）。
-- ============================================================

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

-- ───────────────────────────────────────────────────────────────────────────
-- ① credentials：余额归一化元数据（既有 balance_usd 继续表示 USD 等值总额）
-- ───────────────────────────────────────────────────────────────────────────
ALTER TABLE public.credentials
    ADD COLUMN IF NOT EXISTS balance_expiring_usd   NUMERIC(14,6),
    ADD COLUMN IF NOT EXISTS balance_expires_at     TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS balance_period_value_usd NUMERIC(14,6),
    ADD COLUMN IF NOT EXISTS balance_spend_mode     TEXT NOT NULL DEFAULT 'balanced';

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
         WHERE conname = 'credentials_balance_spend_mode_check'
           AND conrelid = 'public.credentials'::regclass
    ) THEN
        ALTER TABLE public.credentials
            ADD CONSTRAINT credentials_balance_spend_mode_check
            CHECK (balance_spend_mode IN ('fast', 'balanced', 'deferred'));
    END IF;
END $$;

COMMENT ON COLUMN public.credentials.balance_expiring_usd IS
    'Limited-time portion included in balance_usd (USD-equivalent); drops out of usable balance after balance_expires_at';
COMMENT ON COLUMN public.credentials.balance_expires_at IS
    'Expiry timestamp of the limited-time balance portion (balance_expiring_usd)';
COMMENT ON COLUMN public.credentials.balance_period_value_usd IS
    'Notional USD value of a 100%-remaining periodic plan window; converts plan_quota_used_percent / plan_quota_windows into a comparable USD amount';
COMMENT ON COLUMN public.credentials.balance_spend_mode IS
    'Routing consumption policy: fast (burn quickly), balanced (default), deferred (preserve balance)';

-- ───────────────────────────────────────────────────────────────────────────
-- ② access_packages：套餐包定义 + 订阅/超额计费条款
-- ───────────────────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS public.access_packages (
    id                 BIGSERIAL PRIMARY KEY,
    code               TEXT NOT NULL UNIQUE,
    name               TEXT NOT NULL,
    description        TEXT,
    status             TEXT NOT NULL DEFAULT 'active'
                       CHECK (status IN ('active', 'disabled')),
    visibility         TEXT NOT NULL DEFAULT 'restricted'
                       CHECK (visibility IN ('restricted', 'public')),
    base_price_cents   BIGINT NOT NULL DEFAULT 0 CHECK (base_price_cents >= 0),
    currency           TEXT NOT NULL DEFAULT 'USD',
    billing_period     TEXT NOT NULL DEFAULT 'monthly'
                       CHECK (billing_period IN ('monthly', 'quarterly', 'yearly', 'one_time')),
    included_usd       NUMERIC(14,6) NOT NULL DEFAULT 0 CHECK (included_usd >= 0),
    overage_multiplier NUMERIC(8,4) NOT NULL DEFAULT 1.0 CHECK (overage_multiplier >= 0),
    effective_from     TIMESTAMPTZ,
    effective_to       TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMENT ON TABLE public.access_packages IS
    'Access package definition: bundles of model/provider/credential members plus billing terms (base price, included USD, overage multiplier)';

-- ───────────────────────────────────────────────────────────────────────────
-- ③ access_package_members：套餐包成员（多态引用：模型/供应商/凭据节点）
-- ───────────────────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS public.access_package_members (
    package_id  BIGINT NOT NULL REFERENCES public.access_packages(id) ON DELETE CASCADE,
    member_type TEXT NOT NULL CHECK (member_type IN ('model', 'provider', 'credential')),
    member_id   BIGINT NOT NULL CHECK (member_id > 0),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (package_id, member_type, member_id)
);

CREATE INDEX IF NOT EXISTS idx_access_package_members_member
    ON public.access_package_members (member_type, member_id);

COMMENT ON TABLE public.access_package_members IS
    'Package members (polymorphic): model => models_canonical.id, provider => providers.id, credential => credentials.id (a node is a credential)';

-- ───────────────────────────────────────────────────────────────────────────
-- ④ access_package_grants：租户授权（restricted 包需要有效 grant 才允许访问）
-- ───────────────────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS public.access_package_grants (
    id          BIGSERIAL PRIMARY KEY,
    package_id  BIGINT NOT NULL REFERENCES public.access_packages(id) ON DELETE CASCADE,
    tenant_id   VARCHAR(128) NOT NULL,
    status      TEXT NOT NULL DEFAULT 'active'
                CHECK (status IN ('active', 'suspended', 'revoked')),
    valid_from  TIMESTAMPTZ NOT NULL DEFAULT now(),
    valid_until TIMESTAMPTZ,
    created_by  TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (package_id, tenant_id)
);

CREATE INDEX IF NOT EXISTS idx_access_package_grants_tenant
    ON public.access_package_grants (tenant_id, status);

COMMENT ON TABLE public.access_package_grants IS
    'Tenant grants for restricted access packages; active grant with valid_from <= now < valid_until (NULL = open-ended) permits access';

-- ───────────────────────────────────────────────────────────────────────────
-- ⑤ access_package_prices：套餐作用域定价（credential > provider > model > default）
-- ───────────────────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS public.access_package_prices (
    id                     BIGSERIAL PRIMARY KEY,
    package_id             BIGINT NOT NULL REFERENCES public.access_packages(id) ON DELETE CASCADE,
    scope                  TEXT NOT NULL DEFAULT 'default'
                           CHECK (scope IN ('default', 'model', 'provider', 'credential')),
    canonical_id           BIGINT,
    provider_id            BIGINT,
    credential_id          BIGINT,
    price_in_per_1m        NUMERIC(14,6) CHECK (price_in_per_1m IS NULL OR price_in_per_1m >= 0),
    price_out_per_1m       NUMERIC(14,6) CHECK (price_out_per_1m IS NULL OR price_out_per_1m >= 0),
    cache_read_price_per_1m  NUMERIC(14,6) CHECK (cache_read_price_per_1m IS NULL OR cache_read_price_per_1m >= 0),
    cache_write_price_per_1m NUMERIC(14,6) CHECK (cache_write_price_per_1m IS NULL OR cache_write_price_per_1m >= 0),
    currency               TEXT NOT NULL DEFAULT 'USD',
    effective_from         TIMESTAMPTZ NOT NULL DEFAULT now(),
    effective_to           TIMESTAMPTZ,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (
        (scope = 'default')
        OR (scope = 'model' AND canonical_id IS NOT NULL)
        OR (scope = 'provider' AND provider_id IS NOT NULL)
        OR (scope = 'credential' AND credential_id IS NOT NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_access_package_prices_package
    ON public.access_package_prices (package_id, scope);

COMMENT ON TABLE public.access_package_prices IS
    'Package-scoped unit prices (USD per 1M tokens); resolution order credential > provider > model > default, then latest effective_from and smallest package_id';

-- ── 台账自登记（≥952 双账本纪律：迁移必须自己把行写进 public.schema_migrations）──
INSERT INTO public.schema_migrations (version, description)
VALUES ('1017', 'balance routing metadata on credentials + access packages (members/grants/prices) for tenant-scoped packages and unified pricing')
ON CONFLICT (version) DO UPDATE SET description = EXCLUDED.description;

COMMIT;
