#!/bin/bash
# LLM Gateway 套餐系统迁移脚本
# 用途: 在生产环境执行数据库迁移，创建subscription_plans表和5个预定义套餐
# 执行环境: 245或154的systemd服务环境
# 执行方式: bash migrate-subscription-plans.sh

set -e

echo "=================================="
echo "套餐系统数据库迁移"
echo "=================================="
echo ""

# 获取数据库连接信息（从systemd服务环境变量）
if [ -z "$LLM_GATEWAY_DATABASE_URL" ]; then
    echo "❌ 错误: LLM_GATEWAY_DATABASE_URL 环境变量未设置"
    echo "   请在systemd服务中配置或手动设置此变量"
    exit 1
fi

echo "✓ 数据库连接已配置"
echo ""

# 解析DATABASE_URL获取连接参数
# 格式: postgres://user:password@host:port/database?sslmode=disable

DB_URL="$LLM_GATEWAY_DATABASE_URL"

echo "Step 1: 创建subscription_plans表..."
echo ""

psql "$DB_URL" <<'SQL'
-- 创建subscription_plans表（如果不存在）
CREATE TABLE IF NOT EXISTS subscription_plans (
    id BIGSERIAL PRIMARY KEY,
    plan_code VARCHAR(64) UNIQUE NOT NULL,
    plan_type VARCHAR(32) NOT NULL CHECK (plan_type IN ('tokenplan', 'api')),
    display_name JSONB NOT NULL,
    description JSONB,
    billing_mode VARCHAR(32) NOT NULL CHECK (billing_mode IN ('pay_as_you_go', 'token_plan', 'booster_pack')),
    base_price_cents BIGINT NOT NULL DEFAULT 0,
    currency VARCHAR(8) DEFAULT 'CNY',
    monthly_quota BIGINT,
    overage_rate_cents BIGINT,
    window_quotas JSONB,
    is_active BOOLEAN DEFAULT true,
    is_featured BOOLEAN DEFAULT false,
    display_order INT DEFAULT 0,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    updated_at TIMESTAMPTZ DEFAULT NOW()
);

COMMENT ON TABLE subscription_plans IS '套餐产品表：定义标准套餐模板';
COMMENT ON COLUMN subscription_plans.plan_type IS 'tokenplan（包月）| api（按量付费）';
COMMENT ON COLUMN subscription_plans.window_quotas IS '窗口限额配置：five_hour/weekly/monthly';

-- 创建索引
CREATE INDEX IF NOT EXISTS idx_subscription_plans_code ON subscription_plans(plan_code);
CREATE INDEX IF NOT EXISTS idx_subscription_plans_type ON subscription_plans(plan_type);
CREATE INDEX IF NOT EXISTS idx_subscription_plans_active ON subscription_plans(is_active);
SQL

echo "✓ subscription_plans表已创建"
echo ""

echo "Step 2: 插入5个预定义套餐..."
echo ""

psql "$DB_URL" <<'SQL'
INSERT INTO subscription_plans (plan_code, plan_type, display_name, billing_mode, base_price_cents, monthly_quota, window_quotas, is_active, display_order)
VALUES
  (
    'basic-tokenplan',
    'tokenplan',
    '{"zh":"基础套餐","en":"Basic Plan"}',
    'token_plan',
    100000,
    10000000,
    '{"five_hour":{"limit":100000,"policy":"warn"},"weekly":{"limit":2000000,"policy":"warn"},"monthly":{"limit":10000000,"policy":"block"}}',
    true,
    10
  ),
  (
    'pro-tokenplan',
    'tokenplan',
    '{"zh":"专业套餐","en":"Pro Plan"}',
    'token_plan',
    500000,
    50000000,
    '{"five_hour":{"limit":500000,"policy":"warn"},"weekly":{"limit":10000000,"policy":"warn"},"monthly":{"limit":50000000,"policy":"block"}}',
    true,
    20
  ),
  (
    'enterprise-tokenplan',
    'tokenplan',
    '{"zh":"企业套餐","en":"Enterprise Plan"}',
    'token_plan',
    5000000,
    500000000,
    '{"five_hour":{"limit":5000000,"policy":"warn"},"weekly":{"limit":100000000,"policy":"warn"},"monthly":{"limit":500000000,"policy":"block"}}',
    true,
    30
  ),
  (
    'payg-api',
    'api',
    '{"zh":"按量付费","en":"Pay as You Go"}',
    'pay_as_you_go',
    0,
    NULL,
    '{}',
    true,
    40
  ),
  (
    'payg-api-advanced',
    'api',
    '{"zh":"高级按量","en":"Advanced PAYG"}',
    'pay_as_you_go',
    0,
    NULL,
    '{}',
    true,
    50
  )
ON CONFLICT (plan_code) DO NOTHING;
SQL

echo "✓ 预定义套餐已插入"
echo ""

echo "Step 3: 验证迁移结果..."
echo ""

# 检查套餐数量
PLAN_COUNT=$(psql "$DB_URL" -t -c "SELECT COUNT(*) FROM subscription_plans;")
echo "✓ 套餐总数: $PLAN_COUNT"

# 显示套餐列表
echo ""
echo "预定义套餐列表:"
psql "$DB_URL" <<'SQL'
SELECT 
  id,
  plan_code,
  plan_type,
  base_price_cents/100.0 as price_yuan,
  monthly_quota,
  is_active
FROM subscription_plans
ORDER BY display_order;
SQL

echo ""
echo "=================================="
echo "✅ 迁移完成"
echo "=================================="
echo ""

echo "下一步:"
echo "1. 重启网关服务:"
echo "   systemctl restart llm-gateway-go@a"
echo "   sleep 10"
echo "   systemctl restart llm-gateway-go@b"
echo ""
echo "2. 验证API:"
echo "   curl -s http://localhost:8080/api/admin/subscription-plans \\"
echo "     -H 'Authorization: Bearer <admin-token>' | jq '.[] | .plan_code'"
echo ""
echo "3. 预期输出:"
echo "   \"basic-tokenplan\""
echo "   \"pro-tokenplan\""
echo "   \"enterprise-tokenplan\""
echo "   \"payg-api\""
echo "   \"payg-api-advanced\""
echo ""
