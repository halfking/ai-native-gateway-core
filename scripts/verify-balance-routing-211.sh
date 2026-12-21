#!/usr/bin/env bash
# ============================================================
# scripts/verify-balance-routing-211.sh
# 余额归一化路由 + 访问套餐 —— 211真机验证（受控可逆写）
# ============================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# 211 真库只读查询（acc_super / llm_gateway，docker exec 免口令）
db_remote_read_211() {
    local sql="$1"
    ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway -t -A -c \"$sql\"" 2>/dev/null
}

echo "════════════════════════════════════════════════════════"
echo "余额归一化路由 + 访问套餐 —— 211真机验证"
echo "════════════════════════════════════════════════════════"
echo

# 验证目标
GATEWAY_URL="${GATEWAY_URL:-https://llm.itestu.cn}"
TEST_CREDENTIAL_ID="${TEST_CREDENTIAL_ID:-}"
TEST_MODEL="${TEST_MODEL:-glimmer_1_5}"

if [ -z "$TEST_CREDENTIAL_ID" ]; then
    echo "请设置 TEST_CREDENTIAL_ID 环境变量（用于测试的凭据ID）"
    exit 1
fi

echo "【配置】"
echo "  Gateway URL: $GATEWAY_URL"
echo "  测试凭据ID: $TEST_CREDENTIAL_ID"
echo "  测试模型: $TEST_MODEL"
echo

# ══════════════════════════════════════════════════════════
# 阶段一：余额归一化路由验证
# ══════════════════════════════════════════════════════════
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "阶段一：余额归一化路由验证"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo

# 1. 记录原始状态
echo "【1/6】记录凭据 $TEST_CREDENTIAL_ID 的原始状态..."
SQL_GET_ORIGINAL="
SELECT 
    id,
    balance_usd,
    balance_expiring_usd,
    balance_expires_at,
    balance_period_value_usd,
    balance_spend_mode,
    availability_state,
    health_status
FROM public.credentials
WHERE id = $TEST_CREDENTIAL_ID;
"
ORIGINAL_STATE=$(db_remote_read_211 "$SQL_GET_ORIGINAL")
echo "$ORIGINAL_STATE"
echo

# 2. 设置限时余额（受控写）
echo "【2/6】设置限时余额：balance_expiring_usd=10.0, expires_at=NOW()+10min..."
EXPIRY_TIME=$(date -u -v+10M '+%Y-%m-%d %H:%M:%S')
# 注意：这里需要实际的写权限，示例仅展示逻辑
cat > /tmp/set_expiring_balance.sql <<EOF
-- 受控写：设置限时余额
UPDATE public.credentials
SET 
    balance_expiring_usd = 10.0,
    balance_expires_at = NOW() + INTERVAL '10 minutes',
    balance_spend_mode = 'fast'
WHERE id = $TEST_CREDENTIAL_ID;
EOF

echo "SQL已生成到 /tmp/set_expiring_balance.sql"
echo "⚠️  需要在211上以写权限执行此SQL"
echo "    或使用 db_remote_write_211 函数（需配置写凭据）"
echo

# 3. 验证路由逻辑读取
echo "【3/6】验证路由逻辑能否读取限时余额..."
SQL_CHECK_BALANCE="
SELECT 
    id,
    balance_usd,
    balance_expiring_usd,
    balance_expires_at,
    balance_spend_mode,
    -- 计算有效余额（限时部分未过期则算入）
    CASE 
        WHEN balance_expires_at IS NULL OR balance_expires_at > NOW() 
        THEN balance_usd 
        ELSE balance_usd - COALESCE(balance_expiring_usd, 0)
    END AS effective_balance_usd
FROM public.credentials
WHERE id = $TEST_CREDENTIAL_ID;
"
BALANCE_STATE=$(db_remote_read_211 "$SQL_CHECK_BALANCE")
echo "$BALANCE_STATE"
echo

# 4. 发起真实请求
echo "【4/6】发起真实请求验证路由行为..."
echo "  POST $GATEWAY_URL/v1/chat/completions"
echo "  Model: $TEST_MODEL"
echo "  Max tokens: 5"
echo

# 生成请求体（需要实际的 API key）
if [ -z "${TEST_API_KEY:-}" ]; then
    echo "⚠️  请设置 TEST_API_KEY 环境变量"
    echo "    示例: export TEST_API_KEY=\$(cat ~/.llm-gateway-211.key)"
else
    REQUEST_ID=$(curl -s -X POST "$GATEWAY_URL/v1/chat/completions" \
        -H "Authorization: Bearer $TEST_API_KEY" \
        -H "Content-Type: application/json" \
        -d "{
            \"model\": \"$TEST_MODEL\",
            \"messages\": [{\"role\": \"user\", \"content\": \"ping\"}],
            \"max_tokens\": 5
        }" | jq -r '.id // empty')
    
    if [ -n "$REQUEST_ID" ]; then
        echo "✓ 请求成功，request_id: $REQUEST_ID"
    else
        echo "✗ 请求失败"
    fi
fi
echo

# 5. 检查日志证据链
echo "【5/6】检查日志中的余额路由证据..."
echo "  查找包含 'balance_spend_mode' 或 'expiring' 的日志行"
echo "  （需要在211上执行: docker logs llm-gateway-211-a | grep -i balance）"
echo

# 6. 恢复原始状态
echo "【6/6】恢复凭据原始状态..."
cat > /tmp/restore_balance.sql <<EOF
-- 恢复原始状态
UPDATE public.credentials
SET 
    balance_expiring_usd = NULL,
    balance_expires_at = NULL,
    balance_spend_mode = 'balanced'
WHERE id = $TEST_CREDENTIAL_ID;
EOF
echo "SQL已生成到 /tmp/restore_balance.sql"
echo

# ══════════════════════════════════════════════════════════
# 阶段二：访问套餐验证
# ══════════════════════════════════════════════════════════
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "阶段二：访问套餐验证"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo

# 1. 创建测试套餐
echo "【1/4】创建测试套餐..."
cat > /tmp/create_test_package.sql <<EOF
-- 创建测试套餐
INSERT INTO public.access_packages (
    code, name, description, status, visibility,
    base_price_cents, currency, billing_period,
    included_usd, overage_multiplier
) VALUES (
    'test_package_001',
    'Test Package 001',
    'For 211 real-machine verification',
    'active',
    'restricted',
    999900,  -- 9999.00 USD
    'USD',
    'monthly',
    100.0,   -- 包含100 USD额度
    1.5      -- 超额1.5倍计费
) RETURNING id;
EOF
echo "SQL已生成到 /tmp/create_test_package.sql"
echo "⚠️  需要在211上执行并记录返回的 package_id"
echo

# 2. 添加套餐成员
echo "【2/4】添加套餐成员（模型/供应商/凭据）..."
echo "  示例SQL见 /tmp/add_package_members.sql"
cat > /tmp/add_package_members.sql <<EOF
-- 假设上一步返回的 package_id = 1
-- 添加模型成员（需要实际的 canonical_id）
INSERT INTO public.access_package_members (package_id, member_type, member_id)
VALUES 
    (1, 'model', 123),  -- 替换为实际的 canonical_id
    (1, 'provider', 456);  -- 替换为实际的 provider_id
EOF
echo

# 3. 创建租户授权
echo "【3/4】创建租户授权..."
cat > /tmp/create_package_grant.sql <<EOF
-- 授权给测试租户
INSERT INTO public.access_package_grants (
    package_id, tenant_id, status, valid_from, valid_until
) VALUES (
    1,  -- 替换为实际的 package_id
    'test_tenant_001',
    'active',
    NOW(),
    NOW() + INTERVAL '1 hour'
) RETURNING id;
EOF
echo "SQL已生成到 /tmp/create_package_grant.sql"
echo

# 4. 验证 FilterCandidates 逻辑
echo "【4/4】验证 FilterCandidates 过滤逻辑..."
echo "  需要带 X-Tenant-ID: test_tenant_001 请求并检查日志"
echo "  日志应包含套餐过滤相关信息"
echo

# ══════════════════════════════════════════════════════════
# 阶段三：余额队列 API 验证
# ══════════════════════════════════════════════════════════
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "阶段三：余额队列 API 验证"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo

echo "【验证】GET $GATEWAY_URL/api/routing/balance-queue"
if [ -n "${TEST_API_KEY:-}" ]; then
    RESPONSE=$(curl -s -w "\nHTTP_CODE:%{http_code}" \
        -H "Authorization: Bearer $TEST_API_KEY" \
        "$GATEWAY_URL/api/routing/balance-queue")
    
    HTTP_CODE=$(echo "$RESPONSE" | grep "HTTP_CODE:" | cut -d: -f2)
    BODY=$(echo "$RESPONSE" | grep -v "HTTP_CODE:")
    
    echo "HTTP状态码: $HTTP_CODE"
    if [ "$HTTP_CODE" = "200" ]; then
        echo "✓ API响应成功"
        echo "$BODY" | jq . || echo "$BODY"
    else
        echo "✗ API响应失败"
        echo "$BODY"
    fi
else
    echo "⚠️  需要设置 TEST_API_KEY 环境变量"
fi
echo

echo "════════════════════════════════════════════════════════"
echo "验证脚本执行完毕"
echo "════════════════════════════════════════════════════════"
echo
echo "后续步骤："
echo "  1. 在211上以写权限执行 /tmp/*.sql 文件"
echo "  2. 发起真实请求并观察日志"
echo "  3. 验证完成后清理测试数据"
echo "  4. 吊销测试 API key（如果创建了临时key）"
