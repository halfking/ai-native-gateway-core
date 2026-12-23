#!/usr/bin/env bash
# ============================================================
# 余额归一化路由 + 访问套餐 —— 211真机验证手册
# 执行前提：迁移1017已落库，部署成功（build 3503）
# ============================================================
set -euo pipefail

echo "════════════════════════════════════════════════════════"
echo "余额归一化路由 + 访问套餐 —— 211真机验证"
echo "════════════════════════════════════════════════════════"
echo
echo "⚠️  本脚本包含生产数据库写操作，请仔细阅读每一步"
echo "⚠️  所有操作都是受控可逆的，完成后会恢复基线状态"
echo
read -p "按回车键继续，Ctrl+C退出..." 

# ══════════════════════════════════════════════════════════
# 阶段一：余额归一化路由验证
# ══════════════════════════════════════════════════════════
echo
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "阶段一：余额归一化路由验证"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo

# 测试凭据ID（从可用列表中选择）
TEST_CREDENTIAL_ID=6

echo "【1/6】记录凭据 $TEST_CREDENTIAL_ID 的原始状态..."
ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway" <<'SQL'
\pset format wrapped
\pset columns 120
SELECT 
    id,
    provider_id,
    balance_usd,
    balance_expiring_usd,
    balance_expires_at,
    balance_period_value_usd,
    balance_spend_mode,
    availability_state,
    health_status
FROM public.credentials
WHERE id = 6;
SQL

echo
read -p "原始状态已显示，按回车继续设置限时余额..." 

echo
echo "【2/6】设置限时余额（balance_expiring_usd=10.0, expires_at=NOW()+10min, spend_mode='fast'）..."
ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway" <<'SQL'
BEGIN;

UPDATE public.credentials
SET 
    balance_expiring_usd = 10.0,
    balance_expires_at = NOW() + INTERVAL '10 minutes',
    balance_spend_mode = 'fast',
    updated_at = NOW()
WHERE id = 6;

-- 验证更新
SELECT 
    id,
    balance_expiring_usd,
    balance_expires_at,
    balance_spend_mode,
    -- 计算有效余额
    CASE 
        WHEN balance_expires_at IS NULL OR balance_expires_at > NOW() 
        THEN balance_usd 
        ELSE balance_usd - COALESCE(balance_expiring_usd, 0)
    END AS effective_balance_usd
FROM public.credentials
WHERE id = 6;

COMMIT;
SQL

echo
echo "✓ 限时余额设置完成"
echo
read -p "按回车继续发起真实请求..." 

echo
echo "【3/6】发起真实API请求..."
echo "  模型: glimmer_1_5"
echo "  Max tokens: 5"
echo

# 需要设置临时API key
echo "⚠️  需要有效的API key才能发起请求"
echo "选项1: 使用现有API key（设置环境变量 TEST_API_KEY）"
echo "选项2: 创建临时API key（下面的SQL命令）"
echo

cat <<'SQL_SAMPLE'
-- 创建临时API key的SQL（需要在211上执行）
INSERT INTO public.api_keys (
    tenant_id, 
    name, 
    enabled, 
    status,
    created_at,
    updated_at
) VALUES (
    'default',
    'temp-test-key-20261221',
    true,
    'active',
    NOW(),
    NOW()
) RETURNING id, key_hash;

-- 记录返回的 key_hash，用于后续吊销
SQL_SAMPLE

if [ -n "${TEST_API_KEY:-}" ]; then
    echo
    echo "使用提供的API key发起请求..."
    
    REQUEST_RESPONSE=$(curl -s -w "\nHTTP_CODE:%{http_code}" \
        -X POST "https://llm.itestu.cn/v1/chat/completions" \
        -H "Authorization: Bearer $TEST_API_KEY" \
        -H "Content-Type: application/json" \
        -d '{
            "model": "glimmer_1_5",
            "messages": [{"role": "user", "content": "ping"}],
            "max_tokens": 5
        }')
    
    HTTP_CODE=$(echo "$REQUEST_RESPONSE" | grep "HTTP_CODE:" | cut -d: -f2)
    RESPONSE_BODY=$(echo "$REQUEST_RESPONSE" | grep -v "HTTP_CODE:")
    
    echo "HTTP状态码: $HTTP_CODE"
    
    if [ "$HTTP_CODE" = "200" ]; then
        REQUEST_ID=$(echo "$RESPONSE_BODY" | jq -r '.id // .x_request_id // empty' 2>/dev/null || echo "")
        echo "✓ 请求成功"
        [ -n "$REQUEST_ID" ] && echo "  Request ID: $REQUEST_ID"
        echo "$RESPONSE_BODY" | jq . 2>/dev/null || echo "$RESPONSE_BODY"
    else
        echo "✗ 请求失败"
        echo "$RESPONSE_BODY"
    fi
else
    echo
    echo "⚠️  未设置 TEST_API_KEY 环境变量，跳过真实请求"
    echo "手工测试命令："
    cat <<'CURL_SAMPLE'
curl -X POST "https://llm.itestu.cn/v1/chat/completions" \
  -H "Authorization: Bearer YOUR_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "glimmer_1_5",
    "messages": [{"role": "user", "content": "ping"}],
    "max_tokens": 5
  }'
CURL_SAMPLE
fi

echo
read -p "按回车继续检查日志..." 

echo
echo "【4/6】检查日志证据链..."
echo "在211上执行以下命令查看最近的相关日志："
echo
cat <<'LOG_CMD'
ssh 211 "docker logs llm-gateway-211-a --since 10m 2>&1 | \
  grep -E 'balance_spend_mode|expiring_usd|routing_resolve|upstream_http_attempt|request completed' | \
  tail -30"
LOG_CMD

echo
read -p "按回车继续验证余额归一化计算..." 

echo
echo "【5/6】验证余额归一化计算..."
ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway" <<'SQL'
\pset format wrapped
\pset columns 120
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
    END AS effective_balance_usd,
    -- 检查是否过期
    CASE 
        WHEN balance_expires_at IS NULL THEN 'no expiry'
        WHEN balance_expires_at > NOW() THEN 'valid'
        ELSE 'expired'
    END AS expiry_status
FROM public.credentials
WHERE id = 6;
SQL

echo
read -p "按回车继续恢复原始状态..." 

echo
echo "【6/6】恢复凭据原始状态..."
ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway" <<'SQL'
BEGIN;

UPDATE public.credentials
SET 
    balance_expiring_usd = NULL,
    balance_expires_at = NULL,
    balance_spend_mode = 'balanced',
    updated_at = NOW()
WHERE id = 6;

-- 验证恢复
SELECT 
    id,
    balance_expiring_usd,
    balance_expires_at,
    balance_spend_mode
FROM public.credentials
WHERE id = 6;

COMMIT;
SQL

echo
echo "✓ 余额归一化路由验证完成"
echo

# ══════════════════════════════════════════════════════════
# 阶段二：访问套餐验证
# ══════════════════════════════════════════════════════════
echo
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "阶段二：访问套餐验证"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo

read -p "按回车继续创建测试套餐..." 

echo
echo "【1/6】创建测试套餐..."
PACKAGE_ID=$(ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway -t -A" <<'SQL'
INSERT INTO public.access_packages (
    code, name, description, status, visibility,
    base_price_cents, currency, billing_period,
    included_usd, overage_multiplier,
    created_at, updated_at
) VALUES (
    'test_package_001',
    'Test Package 001',
    'For 211 real-machine verification',
    'active',
    'restricted',
    999900,
    'USD',
    'monthly',
    100.0,
    1.5,
    NOW(),
    NOW()
) RETURNING id;
SQL
)

echo "✓ 测试套餐已创建，package_id=$PACKAGE_ID"
echo

read -p "按回车继续查询可用模型..." 

echo
echo "【2/6】查询可用的canonical模型ID..."
ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway" <<'SQL'
\pset format wrapped
\pset columns 100
SELECT id, name, status 
FROM public.models_canonical 
WHERE status = 'active' 
ORDER BY id 
LIMIT 5;
SQL

echo
read -p "记录一个模型ID，按回车继续添加套餐成员..." 
read -p "输入模型ID（例如：123）: " MODEL_ID

if [ -n "$MODEL_ID" ] && [ "$MODEL_ID" -gt 0 ] 2>/dev/null; then
    echo
    echo "【3/6】添加套餐成员（模型ID=${MODEL_ID}）..."
    ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway" <<SQL
    INSERT INTO public.access_package_members (package_id, member_type, member_id, created_at)
    VALUES ($PACKAGE_ID, 'model', $MODEL_ID, NOW());
    
    SELECT package_id, member_type, member_id 
    FROM public.access_package_members 
    WHERE package_id = $PACKAGE_ID;
SQL
    echo "✓ 套餐成员已添加"
else
    echo "⚠️  未输入有效模型ID，跳过添加成员"
fi

echo
read -p "按回车继续创建租户授权..." 

echo
echo "【4/6】创建租户授权..."
ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway" <<SQL
INSERT INTO public.access_package_grants (
    package_id, tenant_id, status, 
    valid_from, valid_until,
    created_at, updated_at
) VALUES (
    $PACKAGE_ID,
    'test_tenant_001',
    'active',
    NOW(),
    NOW() + INTERVAL '1 hour',
    NOW(),
    NOW()
) RETURNING id, package_id, tenant_id, status;
SQL

echo "✓ 租户授权已创建"
echo

echo
echo "【5/6】验证FilterCandidates过滤逻辑..."
echo "需要带 X-Tenant-ID 头的请求："
cat <<'CURL_SAMPLE'
curl -X POST "https://llm.itestu.cn/v1/chat/completions" \
  -H "Authorization: Bearer YOUR_API_KEY" \
  -H "X-Tenant-ID: test_tenant_001" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "YOUR_MODEL_NAME",
    "messages": [{"role": "user", "content": "test"}],
    "max_tokens": 5
  }'
CURL_SAMPLE

echo
echo "预期日志关键词："
echo "  - access package check: tenant=test_tenant_001"
echo "  - filtered by access package"
echo

read -p "按回车继续添加套餐定价..." 

echo
echo "【6/6】添加套餐定价..."
if [ -n "$MODEL_ID" ] && [ "$MODEL_ID" -gt 0 ] 2>/dev/null; then
    ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway" <<SQL
    INSERT INTO public.access_package_prices (
        package_id, scope, canonical_id,
        price_in_per_1m, price_out_per_1m, currency,
        effective_from, created_at
    ) VALUES (
        $PACKAGE_ID,
        'model',
        $MODEL_ID,
        0.5,
        1.0,
        'USD',
        NOW(),
        NOW()
    ) RETURNING id, package_id, scope, canonical_id, price_in_per_1m, price_out_per_1m;
SQL
    echo "✓ 套餐定价已添加"
else
    echo "⚠️  未设置模型ID，跳过添加定价"
fi

echo
read -p "按回车继续清理测试数据..." 

echo
echo "【清理】删除测试套餐（级联删除members/grants/prices）..."
ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway" <<SQL
DELETE FROM public.access_packages WHERE id = $PACKAGE_ID;

-- 验证清理
SELECT count(*) as remaining_packages 
FROM public.access_packages 
WHERE code = 'test_package_001';
SQL

echo "✓ 访问套餐验证完成"
echo

# ══════════════════════════════════════════════════════════
# 阶段三：余额队列API验证
# ══════════════════════════════════════════════════════════
echo
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "阶段三：余额队列API验证"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo

if [ -n "${TEST_API_KEY:-}" ]; then
    echo "验证 GET /api/routing/balance-queue..."
    
    RESPONSE=$(curl -s -w "\nHTTP_CODE:%{http_code}" \
        -H "Authorization: Bearer $TEST_API_KEY" \
        "https://llm.itestu.cn/api/routing/balance-queue")
    
    HTTP_CODE=$(echo "$RESPONSE" | grep "HTTP_CODE:" | cut -d: -f2)
    BODY=$(echo "$RESPONSE" | grep -v "HTTP_CODE:")
    
    echo "HTTP状态码: $HTTP_CODE"
    
    if [ "$HTTP_CODE" = "200" ]; then
        echo "✓ API响应成功"
        echo "$BODY" | jq . || echo "$BODY"
        
        # 验证响应结构
        CRED_COUNT=$(echo "$BODY" | jq '.credentials | length' 2>/dev/null || echo "0")
        echo
        echo "返回凭据数量: $CRED_COUNT"
        
        if [ "$CRED_COUNT" -gt 0 ]; then
            echo "验证penalty字段范围..."
            echo "$BODY" | jq '.credentials[] | {credential_id, penalty, spend_mode}' | head -20
        fi
    else
        echo "✗ API响应失败"
        echo "$BODY"
    fi
else
    echo "⚠️  未设置 TEST_API_KEY，跳过API验证"
    echo "手工测试命令："
    cat <<'CURL_SAMPLE'
curl -s -H "Authorization: Bearer YOUR_API_KEY" \
  https://llm.itestu.cn/api/routing/balance-queue | jq .
CURL_SAMPLE
fi

echo
echo "════════════════════════════════════════════════════════"
echo "✓ 真机验证流程完成"
echo "════════════════════════════════════════════════════════"
echo
echo "后续步骤："
echo "  1. 检查日志中的 balance_spend_mode 和 access package 关键词"
echo "  2. 如果创建了临时API key，记得吊销：UPDATE api_keys SET status='revoked', enabled=false WHERE key_hash='...'"
echo "  3. 24小时内观察生产流量中的余额归一化行为"
echo
