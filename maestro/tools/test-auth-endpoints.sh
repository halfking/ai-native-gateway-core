#!/usr/bin/env bash
# 认证端点测试工具
# 验证 native 或 casdoor 模式下的认证端点功能
#
# 使用方法:
#   bash maestro/tools/test-auth-endpoints.sh <mode> <base_url>
#
# 示例:
#   bash maestro/tools/test-auth-endpoints.sh native https://llm.itestu.cn
#   bash maestro/tools/test-auth-endpoints.sh casdoor https://llm.itestu.cn

set -euo pipefail

MODE="${1:-native}"
BASE_URL="${2:-http://localhost:8781}"

if [[ "$MODE" != "native" ]] && [[ "$MODE" != "casdoor" ]]; then
    echo "❌ 错误: 模式必须是 'native' 或 'casdoor'"
    echo "用法: $0 <native|casdoor> <base_url>"
    exit 1
fi

echo "🔍 认证端点测试工具"
echo "模式: $MODE"
echo "目标: $BASE_URL"
echo ""

# 颜色输出
GREEN='\033[0;32m'
RED='\033[0;31m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

pass_count=0
fail_count=0

function check() {
    local name="$1"
    if [[ $? -eq 0 ]]; then
        echo -e "${GREEN}✓${NC} $name"
        ((pass_count++))
    else
        echo -e "${RED}✗${NC} $name"
        ((fail_count++))
    fi
}

# ========================================================================
# Native 模式测试
# ========================================================================
if [[ "$MODE" == "native" ]]; then
    echo "📋 测试 Native 认证端点"
    echo ""

    # 测试 1: 登录端点存在性（使用错误凭据）
    echo "测试 1: 登录端点可达性"
    response=$(curl -s -w "\n%{http_code}" \
        -X POST \
        -H "Content-Type: application/json" \
        -d '{"username":"nonexistent","password":"wrong"}' \
        "$BASE_URL/api/admin/login")

    http_code=$(echo "$response" | tail -n1)
    body=$(echo "$response" | sed '$d')

    if [[ "$http_code" == "401" ]] || [[ "$http_code" == "400" ]]; then
        echo "   端点返回 $http_code（符合预期）"
        check "Native 登录端点可达"
    else
        echo "   预期 401/400，实际 $http_code"
        echo "   响应: $body"
        false
        check "Native 登录端点异常"
    fi
    echo ""

    # 测试 2: 登出端点
    echo "测试 2: 登出端点可达性"
    response=$(curl -s -w "\n%{http_code}" \
        -X POST \
        "$BASE_URL/api/admin/logout")

    http_code=$(echo "$response" | tail -n1)

    if [[ "$http_code" == "200" ]] || [[ "$http_code" == "401" ]]; then
        echo "   端点返回 $http_code"
        check "Native 登出端点可达"
    else
        echo "   预期 200/401，实际 $http_code"
        false
        check "Native 登出端点异常"
    fi
    echo ""

    # 测试 3: 验证码端点（如果启用）
    echo "测试 3: 验证码端点可达性"
    response=$(curl -s -w "\n%{http_code}" \
        "$BASE_URL/api/admin/captcha")

    http_code=$(echo "$response" | tail -n1)

    if [[ "$http_code" == "200" ]] || [[ "$http_code" == "404" ]]; then
        echo "   端点返回 $http_code"
        check "验证码端点检查"
    else
        echo "   预期 200/404，实际 $http_code"
        false
        check "验证码端点异常"
    fi
    echo ""

    # 测试 4: 会话验证端点
    echo "测试 4: 会话验证端点"
    response=$(curl -s -w "\n%{http_code}" \
        -H "Authorization: Bearer invalid_token" \
        "$BASE_URL/api/admin/auth/config")

    http_code=$(echo "$response" | tail -n1)

    if [[ "$http_code" == "401" ]]; then
        echo "   端点正确拒绝无效 token（返回 401）"
        check "会话验证机制正常"
    else
        echo "   预期 401，实际 $http_code"
        false
        check "会话验证机制异常"
    fi
    echo ""

# ========================================================================
# Casdoor 模式测试
# ========================================================================
elif [[ "$MODE" == "casdoor" ]]; then
    echo "📋 测试 Casdoor 认证端点"
    echo ""

    # 测试 1: OAuth 登录端点
    echo "测试 1: Casdoor OAuth 登录端点"
    response=$(curl -s -w "\n%{http_code}" \
        -L \
        "$BASE_URL/api/auth/casdoor/login")

    http_code=$(echo "$response" | tail -n1)
    body=$(echo "$response" | sed '$d')

    # 应该重定向到 Casdoor 或返回登录 URL
    if [[ "$http_code" == "302" ]] || [[ "$http_code" == "200" ]]; then
        echo "   端点返回 $http_code"

        # 检查是否包含 Casdoor 相关信息
        if echo "$body" | grep -qi "casdoor\|auth.itestu.cn"; then
            echo "   响应包含 Casdoor 相关信息"
            check "Casdoor OAuth 登录端点正常"
        else
            echo "   响应未包含 Casdoor 信息"
            check "Casdoor OAuth 登录端点配置可能有误"
        fi
    else
        echo "   预期 302/200，实际 $http_code"
        echo "   响应: $body"
        false
        check "Casdoor OAuth 登录端点异常"
    fi
    echo ""

    # 测试 2: OAuth 回调端点存在性
    echo "测试 2: Casdoor OAuth 回调端点"
    response=$(curl -s -w "\n%{http_code}" \
        "$BASE_URL/api/auth/casdoor/callback")

    http_code=$(echo "$response" | tail -n1)

    # 没有参数应该返回错误（但端点存在）
    if [[ "$http_code" == "400" ]] || [[ "$http_code" == "401" ]] || [[ "$http_code" == "302" ]]; then
        echo "   端点返回 $http_code（端点存在）"
        check "Casdoor OAuth 回调端点存在"
    else
        echo "   预期 400/401/302，实际 $http_code"
        false
        check "Casdoor OAuth 回调端点异常"
    fi
    echo ""

    # 测试 3: 登出端点
    echo "测试 3: 登出端点可达性"
    response=$(curl -s -w "\n%{http_code}" \
        -X POST \
        "$BASE_URL/api/admin/logout")

    http_code=$(echo "$response" | tail -n1)

    if [[ "$http_code" == "200" ]] || [[ "$http_code" == "401" ]]; then
        echo "   端点返回 $http_code"
        check "登出端点可达"
    else
        echo "   预期 200/401，实际 $http_code"
        false
        check "登出端点异常"
    fi
    echo ""

    # 测试 4: 验证 Native 登录端点被禁用（可选）
    echo "测试 4: 验证 Native 登录端点状态"
    response=$(curl -s -w "\n%{http_code}" \
        -X POST \
        -H "Content-Type: application/json" \
        -d '{"username":"test","password":"test"}' \
        "$BASE_URL/api/admin/login")

    http_code=$(echo "$response" | tail -n1)
    body=$(echo "$response" | sed '$d')

    # 在 Casdoor 模式下，Native 端点可能被禁用或返回特定错误
    if [[ "$http_code" == "403" ]] || [[ "$http_code" == "400" ]]; then
        echo "   Native 端点正确返回 $http_code（Casdoor 模式下预期行为）"
        check "Native 端点在 Casdoor 模式下正确处理"
    elif [[ "$http_code" == "401" ]]; then
        echo -e "${YELLOW}⚠${NC} Native 端点仍可访问（返回 401）"
        echo "   提示：Casdoor 模式下 Native 端点可能应该被禁用"
        check "Native 端点检查（警告：仍可访问）"
    else
        echo "   HTTP $http_code"
        echo "   响应: $body"
        false
        check "Native 端点状态异常"
    fi
    echo ""
fi

# ========================================================================
# 通用测试：公共端点
# ========================================================================
echo "📋 通用测试：公共端点"
echo ""

# 测试公共页面（不需要认证）
echo "测试 5: 公共页面可访问性"
response=$(curl -s -w "\n%{http_code}" \
    "$BASE_URL/")

http_code=$(echo "$response" | tail -n1)

if [[ "$http_code" == "200" ]]; then
    echo "   主页返回 200"
    check "公共页面可访问"
else
    echo "   预期 200，实际 $http_code"
    false
    check "公共页面访问异常"
fi
echo ""

# 测试登录页面
echo "测试 6: 登录页面可访问性"
response=$(curl -s -w "\n%{http_code}" \
    "$BASE_URL/login")

http_code=$(echo "$response" | tail -n1)

if [[ "$http_code" == "200" ]]; then
    echo "   登录页面返回 200"
    check "登录页面可访问"
else
    echo "   预期 200，实际 $http_code"
    false
    check "登录页面访问异常"
fi
echo ""

# ========================================================================
# 总结报告
# ========================================================================
echo "========================================"
echo "测试总结 - $MODE 模式"
echo "========================================"
echo -e "通过: ${GREEN}$pass_count${NC}"
echo -e "失败: ${RED}$fail_count${NC}"
echo ""

if [[ $fail_count -eq 0 ]]; then
    echo -e "${GREEN}✓ 所有测试通过${NC}"
    exit 0
else
    echo -e "${RED}✗ 部分测试失败${NC}"
    exit 1
fi
