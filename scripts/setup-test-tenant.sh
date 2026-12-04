#!/bin/bash
#
# Week 1 Day 2: 测试租户窗口配额配置脚本
# 用途: 创建/验证测试租户配置，以支持指标采集验证
#
# 使用方法:
#   bash setup-test-tenant.sh [db_host] [db_user] [db_name]
#   例: bash setup-test-tenant.sh 172.16.2.210 postgres llm_gateway
#

set -e

DB_HOST="${1:-172.16.2.210}"
DB_USER="${2:-postgres}"
DB_NAME="${3:-llm_gateway}"
DB_PORT="${4:-5432}"

echo "🚀 Week 1 Day 2: 测试租户窗口配额配置"
echo "================================================"
echo "数据库: $DB_HOST:$DB_PORT / $DB_NAME"
echo "用户: $DB_USER"
echo

# Step 1: 检查现有配置
echo "📋 Step 1: 检查现有的窗口配额配置..."
echo

PSQL_CMD="psql -h $DB_HOST -p $DB_PORT -U $DB_USER -d $DB_NAME"

echo "$ $PSQL_CMD -c \"SELECT tenant_id, billing_mode, jsonb_array_length(engine_config->'window_quotas') as quota_count FROM billing_configs WHERE engine_config->>'window_quotas' IS NOT NULL AND jsonb_array_length(engine_config->'window_quotas') > 0 ORDER BY tenant_id;\""
echo

$PSQL_CMD << 'SQL'
SELECT 
    tenant_id, 
    billing_mode, 
    jsonb_array_length(engine_config->'window_quotas') as quota_count
FROM billing_configs
WHERE engine_config->>'window_quotas' IS NOT NULL
  AND jsonb_array_length(engine_config->'window_quotas') > 0
ORDER BY tenant_id;
SQL

echo
echo "✅ 现有配置检查完成"
echo

# Step 2: 创建测试租户 (如不存在)
echo "📋 Step 2: 创建测试租户..."
echo

$PSQL_CMD << 'SQL'
INSERT INTO tenants (code, name, created_at, updated_at)
VALUES ('metrics-test', 'Metrics Test Tenant', NOW(), NOW())
ON CONFLICT (code) DO NOTHING;

SELECT tenant_id, code, name FROM tenants WHERE code = 'metrics-test';
SQL

echo
echo "✅ 测试租户创建完成"
echo

# Step 3: 配置窗口配额
echo "📋 Step 3: 为测试租户配置窗口配额..."
echo "   配置内容:"
echo "   - five_hour window: limit=1000000, policy=warn"
echo "   - weekly window: limit=5000000, policy=block"
echo

$PSQL_CMD << 'SQL'
INSERT INTO billing_configs (
    tenant_id, 
    billing_mode, 
    engine_config,
    created_at,
    updated_at
)
VALUES (
    'metrics-test',
    'token_plan',
    jsonb_build_object(
        'monthly_credits', 10000000,
 'window_quotas', jsonb_build_array(
     jsonb_build_object(
  'window', 'five_hour',
  'limit_credits', 1000000,
  'overage_policy', 'warn'
     ),
            jsonb_build_object(
  'window', 'weekly',
         'limit_credits', 5000000,
         'overage_policy', 'block'
     )
        )
    ),
    NOW(),
    NOW()
)
ON CONFLICT (tenant_id) DO UPDATE
SET engine_config = EXCLUDED.engine_config,
    updated_at = NOW();

-- 验证配置
SELECT 
    tenant_id, 
    billing_mode,
    engine_config->>'monthly_credits' as monthly_limit,
    engine_config->'window_quotas' as window_quotas
FROM billing_configs 
WHERE tenant_id = 'metrics-test';
SQL

echo
echo "✅ 窗口配额配置完成"
echo

# Step 4: 生成测试数据 (模拟使用量)
echo "📋 Step 4: 生成测试使用量数据..."
echo "   注: 这会创建模拟的窗口用量记录"
echo

$PSQL_CMD << 'SQL'
-- 确保表存在（如不存在创建）
CREATE TABLE IF NOT EXISTS window_quota_usage (
    id BIGSERIAL PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    window_kind TEXT NOT NULL,
    window_start TIMESTAMP NOT NULL,
    tokens_used BIGINT NOT NULL,
    created_at TIMESTAMP DEFAULT NOW()
);

-- 清除旧的测试数据
DELETE FROM window_quota_usage 
WHERE tenant_id = 'metrics-test';

-- 插入测试数据: five_hour window 用量
INSERT INTO window_quota_usage (
    tenant_id,
    window_kind,
    window_start,
    tokens_used,
    created_at
)
VALUES 
    ('metrics-test', 'five_hour', date_trunc('hour', NOW() - interval '5 hours'), 350000, NOW()),
    ('metrics-test', 'five_hour', date_trunc('hour', NOW() - interval '4 hours'), 200000, NOW()),
    ('metrics-test', 'five_hour', date_trunc('hour', NOW() - interval '3 hours'), 150000, NOW());

-- 插入测试数据: weekly window 用量
INSERT INTO window_quota_usage (
    tenant_id,
    window_kind,
    window_start,
    tokens_used,
    created_at
)
VALUES 
    ('metrics-test', 'weekly', date_trunc('week', NOW()), 1200000, NOW()),
    ('metrics-test', 'weekly', date_trunc('week', NOW()), 800000, NOW());

-- 验证插入
SELECT 
    tenant_id,
    window_kind,
    SUM(tokens_used) as total_used,
    COUNT(*) as record_count,
    MIN(window_start) as earliest,
    MAX(window_start) as latest
FROM window_quota_usage
WHERE tenant_id = 'metrics-test'
GROUP BY tenant_id, window_kind
ORDER BY window_kind;
SQL

echo
echo "✅ 测试数据生成完成"
echo

# Step 5: 显示完整配置摘要
echo "📊 配置摘要"
echo "================================================"
echo

$PSQL_CMD << 'SQL'
-- 窗口配额配置
SELECT 
    t.tenant_id,
    t.billing_mode,
    jsonb_array_elements(t.engine_config->'window_quotas')->>'window' as window_type,
    (jsonb_array_elements(t.engine_config->'window_quotas')->>'limit_credits')::bigint as limit_credits,
    jsonb_array_elements(t.engine_config->'window_quotas')->>'overage_policy' as overage_policy
FROM billing_configs t
WHERE t.tenant_id = 'metrics-test'
ORDER BY window_type;
SQL

echo
echo "📊 使用量数据"
echo

$PSQL_CMD << 'SQL'
SELECT 
    tenant_id,
    window_kind,
    SUM(tokens_used) as total_used,
    COUNT(*) as records
FROM window_quota_usage
WHERE tenant_id = 'metrics-test'
GROUP BY tenant_id, window_kind
ORDER BY window_kind;
SQL

echo
echo "🎉 Week 1 Day 2 Step 1-2 完成！"
echo "================================================"
echo
echo "下一步:"
echo "1. 查看服务日志: tail -f /path/to/gateway.log | grep 'billing metrics'"
echo "2. 等待 1-2 分钟让采集器运行"
echo "3. 查询 /metrics 端点:"
echo "   curl -s http://llmgo.kxpms.cn/metrics | grep billing_window_quota"
echo
