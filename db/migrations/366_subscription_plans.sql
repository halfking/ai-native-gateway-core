-- Migration: 添加套餐产品表（subscription_plans）
-- Purpose: 将计费配置抽象为可复用的套餐模板，支持 tokenplan 和 api 两种类型
-- Date: 2026-12-06
-- Status: DRAFT（待评审和编号）

-- ==================== UP ====================

-- 1. 套餐产品表（模板）
CREATE TABLE subscription_plans (
    id BIGSERIAL PRIMARY KEY,
    
    -- 套餐标识
    plan_code VARCHAR(64) UNIQUE NOT NULL,      -- 'basic-tokenplan', 'pro-tokenplan', 'enterprise-api'
    plan_type VARCHAR(32) NOT NULL              -- 'tokenplan' | 'api'
        CHECK (plan_type IN ('tokenplan', 'api')),
    
    -- 展示信息（多语言）
    display_name JSONB NOT NULL,                -- {"zh": "基础版", "en": "Basic Plan"}
    description JSONB,                          -- {"zh": "适合个人和小团队", "en": "For individuals and small teams"}
    features JSONB,                             -- ["feature1", "feature2"]
    
    -- 计费配置
    billing_mode VARCHAR(32) NOT NULL           -- 'token_plan' | 'pay_as_you_go' | 'booster_pack'
        CHECK (billing_mode IN ('pay_as_you_go', 'token_plan', 'booster_pack')),
    base_price_cents BIGINT NOT NULL DEFAULT 0, -- 基础月费（分），pay_as_you_go 为 0
    currency VARCHAR(8) DEFAULT 'CNY',
    
    -- tokenplan 专用字段
    monthly_quota BIGINT,                       -- 月度配额（credits），NULL 表示不限；1 credit = 1分人民币
    overage_rate_cents BIGINT,                 -- 超额费率（分/credit，乘以 100 存储，例如 0.015 分/credit 存为 15）
    
    -- 窗口限额配置（JSONB，所有套餐类型都可用）
    -- 格式：{"five_hour": {"limit": 100000, "policy": "warn"}, "weekly": {...}, "monthly": {...}}
    window_quotas JSONB,
    
    -- 管理字段
    is_active BOOLEAN DEFAULT true,             -- 是否可选（下架的套餐不显示）
    is_featured BOOLEAN DEFAULT false,          -- 是否推荐
    display_order INT DEFAULT 0,                -- 显示顺序
    
    created_at TIMESTAMPTZ DEFAULT NOW(),
    updated_at TIMESTAMPTZ DEFAULT NOW()
);

COMMENT ON TABLE subscription_plans IS '套餐产品表：定义标准套餐模板（tokenplan 和 api 两种类型）';
COMMENT ON COLUMN subscription_plans.plan_type IS '套餐类型：tokenplan（包月套餐，月度配额+窗口限额）| api（按量付费，仅窗口限额）';
COMMENT ON COLUMN subscription_plans.billing_mode IS '计费引擎：pay_as_you_go（PAYG，逐请求扣费）| token_plan（套餐制，月配额+超额计费）| booster_pack（增值包）';
COMMENT ON COLUMN subscription_plans.window_quotas IS '窗口限额：five_hour/weekly/monthly 三种窗口，每种可设 limit 和 policy（warn|block）';
COMMENT ON COLUMN subscription_plans.overage_rate_cents IS '超额费率（分/credit）：存储时乘以 100，例如 0.015 分/credit 存为 15';

CREATE INDEX idx_subscription_plans_active ON subscription_plans(is_active, display_order);
CREATE INDEX idx_subscription_plans_type ON subscription_plans(plan_type, is_active);

-- 2. billing_configs 表添加套餐关联
ALTER TABLE billing_configs 
ADD COLUMN subscription_plan_id BIGINT REFERENCES subscription_plans(id),
ADD COLUMN plan_started_at TIMESTAMPTZ,        -- 套餐生效时间
ADD COLUMN plan_expires_at TIMESTAMPTZ;        -- 套餐过期时间（NULL = 永久有效）

COMMENT ON COLUMN billing_configs.subscription_plan_id IS '关联的套餐ID：NULL 表示自定义配置（不基于标准套餐）';
COMMENT ON COLUMN billing_configs.plan_started_at IS '套餐生效时间：用于计算账单周期';
COMMENT ON COLUMN billing_configs.plan_expires_at IS '套餐过期时间：NULL 表示永久有效（按月自动续费）';

CREATE INDEX idx_billing_configs_plan ON billing_configs(subscription_plan_id);

-- 3. 插入预定义套餐（示例）

-- tokenplan 类型：基础套餐
INSERT INTO subscription_plans (
    plan_code, plan_type, display_name, description, billing_mode, 
    base_price_cents, currency, monthly_quota, overage_rate_cents, window_quotas, 
    is_active, is_featured, display_order
) VALUES (
    'basic-tokenplan',
    'tokenplan',
    '{"zh": "基础套餐", "en": "Basic Plan"}'::jsonb,
    '{"zh": "适合个人和小团队，每月 1000 万积分", "en": "For individuals and small teams, 10M credits/month"}'::jsonb,
    'token_plan',
    100000,  -- ¥1000/月（100000 分）
    'CNY',
    10000000,  -- 1000 万积分/月（通过 model_price_versions 换算 token 消耗）
    15,  -- 0.15 分/积分 超额费率（15/100 = 0.15）
    '{
        "five_hour": {"limit": 100000, "policy": "warn"},
        "weekly": {"limit": 2000000, "policy": "warn"},
        "monthly": {"limit": 10000000, "policy": "block"}
    }'::jsonb,
    true,
    false,
    10
);

-- tokenplan 类型：专业套餐
INSERT INTO subscription_plans (
    plan_code, plan_type, display_name, description, billing_mode,
    base_price_cents, currency, monthly_quota, overage_rate_cents, window_quotas,
    is_active, is_featured, display_order
) VALUES (
    'pro-tokenplan',
    'tokenplan',
    '{"zh": "专业套餐", "en": "Professional Plan"}'::jsonb,
    '{"zh": "适合中型企业，每月 1 亿积分", "en": "For medium businesses, 100M credits/month"}'::jsonb,
    'token_plan',
    500000,  -- ¥5000/月
    'CNY',
    100000000,  -- 1 亿积分/月（通过 model_price_versions 换算 token 消耗）
    10,  -- 0.10 分/积分 超额费率（10/100 = 0.10）
    '{
        "five_hour": {"limit": 1000000, "policy": "warn"},
        "weekly": {"limit": 20000000, "policy": "warn"},
        "monthly": {"limit": 100000000, "policy": "block"}
    }'::jsonb,
    true,
    true,  -- 推荐套餐
    20
);

-- tokenplan 类型：企业套餐
INSERT INTO subscription_plans (
    plan_code, plan_type, display_name, description, billing_mode,
    base_price_cents, currency, monthly_quota, overage_rate_cents, window_quotas,
    is_active, is_featured, display_order
) VALUES (
    'enterprise-tokenplan',
    'tokenplan',
    '{"zh": "企业套餐", "en": "Enterprise Plan"}'::jsonb,
    '{"zh": "适合大型企业，每月 10 亿积分", "en": "For large enterprises, 1B credits/month"}'::jsonb,
    'token_plan',
    5000000,  -- ¥50000/月
    'CNY',
    1000000000,  -- 10 亿积分/月（通过 model_price_versions 换算 token 消耗）
    5,  -- 0.05 分/积分 超额费率（5/100 = 0.05，量大优惠）
    '{
        "five_hour": {"limit": 10000000, "policy": "warn"},
        "weekly": {"limit": 200000000, "policy": "warn"},
        "monthly": {"limit": 1000000000, "policy": "block"}
    }'::jsonb,
    true,
    false,
    30
);

-- api 类型：按量付费（无月费，仅窗口限额防滥用）
INSERT INTO subscription_plans (
    plan_code, plan_type, display_name, description, billing_mode,
    base_price_cents, currency, monthly_quota, overage_rate_cents, window_quotas,
    is_active, is_featured, display_order
) VALUES (
    'payg-api',
    'api',
    '{"zh": "按量付费", "en": "Pay As You Go"}'::jsonb,
    '{"zh": "按实际使用量计费，无基础月费", "en": "Pay for what you use, no monthly fee"}'::jsonb,
    'pay_as_you_go',
    0,  -- 无基础月费
    'CNY',
    NULL,  -- 无月度配额限制
    NULL,  -- 无超额费率（直接按 model_price_versions 实时计费）
    '{
        "five_hour": {"limit": 50000, "policy": "block"},
        "weekly": {"limit": 500000, "policy": "block"}
    }'::jsonb,
    true,
    false,
    40
);

-- api 类型：高级按量付费（更高的窗口限额）
INSERT INTO subscription_plans (
    plan_code, plan_type, display_name, description, billing_mode,
    base_price_cents, currency, monthly_quota, overage_rate_cents, window_quotas,
    is_active, is_featured, display_order
) VALUES (
    'payg-api-advanced',
    'api',
    '{"zh": "按量付费（高级）", "en": "Pay As You Go (Advanced)"}'::jsonb,
    '{"zh": "按实际使用量计费，更高的窗口限额", "en": "Pay for what you use, with higher rate limits"}'::jsonb,
    'pay_as_you_go',
    0,
    'CNY',
    NULL,
    NULL,
    '{
        "five_hour": {"limit": 200000, "policy": "block"},
        "weekly": {"limit": 2000000, "policy": "block"}
    }'::jsonb,
    true,
    false,
    50
);

-- ==================== DOWN ====================

DROP TABLE IF EXISTS subscription_plans CASCADE;
ALTER TABLE billing_configs 
    DROP COLUMN IF EXISTS subscription_plan_id,
    DROP COLUMN IF EXISTS plan_started_at,
    DROP COLUMN IF EXISTS plan_expires_at;
