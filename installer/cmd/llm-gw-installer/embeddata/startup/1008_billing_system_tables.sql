-- Migration 1008: layered billing system tables (billing engine
-- pluginization campaign Phase 1-5 wiring package).
--
-- 背景：maas/billing 是 2026-11-29 新增的计费引擎插件化战役（按量付费/
-- 套餐制/增值包三引擎 + 多级缓存 + loader + admin API）。原迁移
-- maas/billing/migrations/001_create_billing_tables.sql 存在 P0 语法错误
-- （表级 UNIQUE(tenant_id, COALESCE(user_id,'')) 非法 PG 语法，12h 审计
-- A-1：空库实测 syntax error at or near "("）且不在任何投递通道
-- （internal/schemadelivery/known_undelivered.go 台账登记的四张表）。
--
-- 本迁移按接线包处置方案把四张表搬进部署通道：
--   billing_configs     计费配置（租户/用户级，引擎配置 JSONB）
--   api_key_billing_map API Key → 计费配置映射（热数据识别）
--   billing_plans       套餐定义（含 3 个默认套餐）
--   booster_packs       增值包（预付费配额包）
--
-- A-1 修正：表级 UNIQUE 改为表达式唯一索引
--   uq_billing_configs_tenant_user (tenant_id, (COALESCE(user_id,'')))
--   —— upsert 语句（maas/billing/admin_api.go UpdateBillingConfig）的
--   ON CONFLICT (tenant_id, (COALESCE(user_id,''))) 目标与本索引表达式
--   逐字配对。
--
-- 幂等性：CREATE TABLE/INDEX IF NOT EXISTS + DROP TRIGGER IF EXISTS +
-- INSERT ON CONFLICT DO NOTHING（2026-11-29 realdb 实测连跑两遍全绿）。
-- 外键依赖：api_key_billing_map.api_key_id REFERENCES api_keys(id)
--   （api_keys 为既有表，admin/keys.go 建档路径）。

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

-- ============================================================================
-- 1. 计费配置表
-- ============================================================================
CREATE TABLE IF NOT EXISTS billing_configs (
    id                bigserial PRIMARY KEY,
    tenant_id         text NOT NULL,
    user_id           text,
    billing_mode      text NOT NULL CHECK (billing_mode IN ('pay_as_you_go', 'token_plan', 'booster_pack', 'custom')),
    plan_id           bigint,
    engine_config     jsonb NOT NULL DEFAULT '{}',
    discount_rules    jsonb DEFAULT '[]',
    quota_limits      jsonb,
    cache_priority    int DEFAULT 5 CHECK (cache_priority BETWEEN 1 AND 10),
    cache_ttl_seconds int DEFAULT 300 CHECK (cache_ttl_seconds > 0),
    preload_hint      boolean DEFAULT false,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);

-- ★ A-1 修正：表达式唯一索引（NULL user_id 归一为空串参与唯一性）。
--   ON CONFLICT 推断目标必须与索引表达式逐字匹配。
CREATE UNIQUE INDEX IF NOT EXISTS uq_billing_configs_tenant_user
    ON billing_configs (tenant_id, (COALESCE(user_id, '')));

CREATE INDEX IF NOT EXISTS idx_billing_configs_tenant ON billing_configs(tenant_id);
CREATE INDEX IF NOT EXISTS idx_billing_configs_mode ON billing_configs(billing_mode);
CREATE INDEX IF NOT EXISTS idx_billing_configs_preload ON billing_configs(preload_hint) WHERE preload_hint = true;

COMMENT ON TABLE billing_configs IS '计费配置表，存储租户和用户的计费模式配置 (billing engine pluginization, migration 1008)';
COMMENT ON COLUMN billing_configs.billing_mode IS '计费模式: pay_as_you_go, token_plan, booster_pack, custom';
COMMENT ON COLUMN billing_configs.engine_config IS '引擎特定配置（JSON格式）';
COMMENT ON COLUMN billing_configs.cache_priority IS '缓存优先级（1-10），10最高';

-- ============================================================================
-- 2. API Key计费映射表
-- ============================================================================
CREATE TABLE IF NOT EXISTS api_key_billing_map (
    api_key_id        bigint PRIMARY KEY REFERENCES api_keys(id) ON DELETE CASCADE,
    billing_config_id bigint NOT NULL REFERENCES billing_configs(id) ON DELETE CASCADE,
    last_used_at      timestamptz,
    request_count_1h  bigint DEFAULT 0 CHECK (request_count_1h >= 0),
    cache_warm        boolean DEFAULT false,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_hot_keys ON api_key_billing_map(request_count_1h DESC, last_used_at DESC);
CREATE INDEX IF NOT EXISTS idx_billing_config ON api_key_billing_map(billing_config_id);

COMMENT ON TABLE api_key_billing_map IS 'API Key到计费配置的映射，支持热数据识别 (migration 1008)';
COMMENT ON COLUMN api_key_billing_map.request_count_1h IS '最近1小时请求数（用于热数据识别）';
COMMENT ON COLUMN api_key_billing_map.cache_warm IS '是否已预加载到缓存';

-- ============================================================================
-- 3. 套餐定义表
-- ============================================================================
CREATE TABLE IF NOT EXISTS billing_plans (
    plan_id           bigserial PRIMARY KEY,
    plan_name         text NOT NULL,
    description       text,
    monthly_quota     bigint NOT NULL CHECK (monthly_quota > 0),
    base_price_cents  bigint NOT NULL CHECK (base_price_cents >= 0),
    overage_rate      numeric(10,4) NOT NULL CHECK (overage_rate >= 0),
    currency          text NOT NULL DEFAULT 'CNY',
    is_active         boolean DEFAULT true,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_plans_active ON billing_plans(is_active) WHERE is_active = true;
CREATE UNIQUE INDEX IF NOT EXISTS idx_plans_name ON billing_plans(plan_name) WHERE is_active = true;

COMMENT ON TABLE billing_plans IS '套餐定义表，存储包月套餐配置 (migration 1008)';
COMMENT ON COLUMN billing_plans.monthly_quota IS '月度配额（tokens或credits）';
COMMENT ON COLUMN billing_plans.base_price_cents IS '基础月费（分）';
COMMENT ON COLUMN billing_plans.overage_rate IS '超额费率（分/单位）';

-- ============================================================================
-- 4. 增值包表
-- ============================================================================
CREATE TABLE IF NOT EXISTS booster_packs (
    pack_id           bigserial PRIMARY KEY,
    tenant_id         text NOT NULL,
    pack_type         text NOT NULL,
    quota_amount      bigint NOT NULL CHECK (quota_amount > 0),
    remaining_amount  bigint NOT NULL CHECK (remaining_amount >= 0),
    price_cents       bigint NOT NULL CHECK (price_cents >= 0),
    currency          text NOT NULL,
    purchased_at      timestamptz NOT NULL,
    expires_at        timestamptz,
    status            text NOT NULL CHECK (status IN ('active', 'depleted', 'expired')),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CHECK (remaining_amount <= quota_amount),
    CHECK (expires_at IS NULL OR expires_at > purchased_at)
);

CREATE INDEX IF NOT EXISTS idx_tenant_packs ON booster_packs(tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_packs_expires ON booster_packs(expires_at) WHERE expires_at IS NOT NULL AND status = 'active';

COMMENT ON TABLE booster_packs IS '增值包表，存储预付费增值包信息 (migration 1008)';
COMMENT ON COLUMN booster_packs.status IS '状态: active, depleted, expired';

-- ============================================================================
-- 5. 触发器：自动更新updated_at
-- ============================================================================
CREATE OR REPLACE FUNCTION update_updated_at_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END;
$$ language 'plpgsql';

DROP TRIGGER IF EXISTS update_billing_configs_updated_at ON billing_configs;
CREATE TRIGGER update_billing_configs_updated_at BEFORE UPDATE ON billing_configs
    FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

DROP TRIGGER IF EXISTS update_api_key_billing_map_updated_at ON api_key_billing_map;
CREATE TRIGGER update_api_key_billing_map_updated_at BEFORE UPDATE ON api_key_billing_map
    FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

DROP TRIGGER IF EXISTS update_billing_plans_updated_at ON billing_plans;
CREATE TRIGGER update_billing_plans_updated_at BEFORE UPDATE ON billing_plans
    FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

DROP TRIGGER IF EXISTS update_booster_packs_updated_at ON booster_packs;
CREATE TRIGGER update_booster_packs_updated_at BEFORE UPDATE ON booster_packs
    FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

-- ============================================================================
-- 6. 初始数据
-- ============================================================================

-- 插入默认套餐
INSERT INTO billing_plans (plan_name, description, monthly_quota, base_price_cents, overage_rate, currency) VALUES
    ('Standard', '标准套餐 - 100万tokens/月', 1000000, 100000, 0.015, 'CNY'),
    ('Professional', '专业套餐 - 500万tokens/月', 5000000, 450000, 0.012, 'CNY'),
    ('Enterprise', '企业套餐 - 2000万tokens/月', 20000000, 1600000, 0.010, 'CNY')
ON CONFLICT DO NOTHING;

-- ★ 台账自登记（≥952 双账本纪律：迁移必须自己把行写进 public.schema_migrations，
--   否则部署通道应用后运行时台账无行 ⇒ 连续性门／漂移报告假红；1005 同款）。
INSERT INTO public.schema_migrations (version, description)
VALUES ('1008', 'layered billing system tables (billing engine pluginization wiring package)')
ON CONFLICT (version) DO NOTHING;

COMMIT;
