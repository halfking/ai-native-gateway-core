#!/usr/bin/env bash
# 认证模式切换验证工具
# 验证 native 和 casdoor 两种认证模式的切换和端点可用性
#
# 使用方法:
#   bash maestro/tools/verify-auth-mode-switch.sh <base_url> <admin_token>
#
# 示例:
#   bash maestro/tools/verify-auth-mode-switch.sh https://llm.itestu.cn "eyJhbGc..."

set -euo pipefail

BASE_URL="${1:-http://localhost:8781}"
ADMIN_TOKEN="${2:-}"

if [[ -z "$ADMIN_TOKEN" ]]; then
    echo "❌ 错误: 需要提供 admin token"
    echo "用法: $0 <base_url> <admin_token>"
    exit 1
fi

echo "🔍 认证模式切换验证工具"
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
# 测试 1: 获取当前认证配置
# ========================================================================
echo "📋 测试 1: 获取当前认证配置"
response=$(curl -s -w "\n%{http_code}" \
    -H "Authorization: Bearer $ADMIN_TOKEN" \
    "$BASE_URL/api/admin/auth/config")

http_code=$(echo "$response" | tail -n1)
body=$(echo "$response" | sed '$d')

if [[ "$http_code" == "200" ]]; then
    current_mode=$(echo "$body" | grep -o '"mode":"[^"]*"' | cut -d'"' -f4)
    echo "   当前模式: $current_mode"

    native_enabled=$(echo "$body" | grep -o '"native":{"enabled":[^,]*' | cut -d':' -f3)
    echo "   Native 启用: $native_enabled"

    casdoor_configured=$(echo "$body" | grep -o '"casdoor":{"configured":[^,]*' | cut -d':' -f3)
    echo "   Casdoor 配置: $casdoor_configured"

    check "获取认证配置成功"
else
    echo "   HTTP $http_code"
    echo "   响应: $body"
    false
    check "获取认证配置失败"
fi

initial_mode="$current_mode"
echo ""

# ========================================================================
# 测试 2: 验证当前模式的认证端点
# ========================================================================
echo "📋 测试 2: 验证当前模式的认证端点"

if [[ "$current_mode" == "native" ]]; then
    # 测试 native 登录端点
    response=$(curl -s -w "\n%{http_code}" \
        -X POST \
        -H "Content-Type: application/json" \
        -d '{"username":"test_nonexistent","password":"wrong"}' \
        "$BASE_URL/api/admin/login")

    http_code=$(echo "$response" | tail -n1)

    # 应该返回 401（端点存在，但凭据错误）
    if [[ "$http_code" == "401" ]]; then
        check "Native 登录端点可用（返回 401 符合预期）"
    else
        echo "   预期 401，实际 $http_code"
        false
        check "Native 登录端点异常"
    fi
elif [[ "$current_mode" == "casdoor" ]]; then
    # 测试 Casdoor OAuth 端点
    response=$(curl -s -w "\n%{http_code}" \
        "$BASE_URL/api/auth/casdoor/login")

    http_code=$(echo "$response" | tail -n1)

    # 应该返回 302（重定向到 Casdoor）或 200（返回登录 URL）
    if [[ "$http_code" == "302" ]] || [[ "$http_code" == "200" ]]; then
        check "Casdoor OAuth 端点可用"
    else
        echo "   预期 302 或 200，实际 $http_code"
        false
        check "Casdoor OAuth 端点异常"
    fi
fi

echo ""

# ========================================================================
# 测试 3: 切换认证模式（如果配置允许）
# ========================================================================
echo "📋 测试 3: 尝试切换认证模式"

# 确定目标模式
if [[ "$current_mode" == "native" ]]; then
    target_mode="casdoor"

    # 检查 Casdoor 是否已配置
    if [[ "$casdoor_configured" == "false" ]]; then
        echo -e "${YELLOW}⚠${NC} Casdoor 未配置，跳过切换到 Casdoor 测试"
        echo ""
    else
        # 尝试切换到 Casdoor
        response=$(curl -s -w "\n%{http_code}" \
            -X POST \
            -H "Authorization: Bearer $ADMIN_TOKEN" \
            -H "Content-Type: application/json" \
            -d '{"mode":"casdoor"}' \
            "$BASE_URL/api/admin/auth/switch-mode")

        http_code=$(echo "$response" | tail -n1)
        body=$(echo "$response" | sed '$d')

        if [[ "$http_code" == "200" ]]; then
            new_mode=$(echo "$body" | grep -o '"new_mode":"[^"]*"' | cut -d'"' -f4)
            echo "   切换成功: native → $new_mode"
            check "切换到 Casdoor 模式"
        else
            echo "   HTTP $http_code"
            echo "   响应: $body"
            false
            check "切换到 Casdoor 模式失败"
        fi

        # 等待切换生效
        sleep 2

        # 验证切换后的配置
        response=$(curl -s -w "\n%{http_code}" \
            -H "Authorization: Bearer $ADMIN_TOKEN" \
            "$BASE_URL/api/admin/auth/config")

        http_code=$(echo "$response" | tail -n1)
        body=$(echo "$response" | sed '$d')

        if [[ "$http_code" == "200" ]]; then
            current_mode=$(echo "$body" | grep -o '"mode":"[^"]*"' | cut -d'"' -f4)
            if [[ "$current_mode" == "casdoor" ]]; then
                check "配置持久化验证（已切换到 Casdoor）"
            else
                echo "   预期 casdoor，实际 $current_mode"
                false
                check "配置持久化验证失败"
            fi
        fi
    fi
else
    # 当前是 Casdoor，切换回 Native
    target_mode="native"

    response=$(curl -s -w "\n%{http_code}" \
        -X POST \
        -H "Authorization: Bearer $ADMIN_TOKEN" \
        -H "Content-Type: application/json" \
        -d '{"mode":"native"}' \
        "$BASE_URL/api/admin/auth/switch-mode")

    http_code=$(echo "$response" | tail -n1)
    body=$(echo "$response" | sed '$d')

    if [[ "$http_code" == "200" ]]; then
        new_mode=$(echo "$body" | grep -o '"new_mode":"[^"]*"' | cut -d'"' -f4)
        echo "   切换成功: casdoor → $new_mode"
        check "切换到 Native 模式"
    else
        echo "   HTTP $http_code"
        echo "   响应: $body"
        false
        check "切换到 Native 模式失败"
    fi

    # 等待切换生效
    sleep 2

    # 验证切换后的配置
    response=$(curl -s -w "\n%{http_code}" \
        -H "Authorization: Bearer $ADMIN_TOKEN" \
        "$BASE_URL/api/admin/auth/config")

    http_code=$(echo "$response" | tail -n1)
    body=$(echo "$response" | sed '$d')

    if [[ "$http_code" == "200" ]]; then
        current_mode=$(echo "$body" | grep -o '"mode":"[^"]*"' | cut -d'"' -f4)
        if [[ "$current_mode" == "native" ]]; then
            check "配置持久化验证（已切换到 Native）"
        else
            echo "   预期 native，实际 $current_mode"
            false
            check "配置持久化验证失败"
        fi
    fi
fi

echo ""

# ========================================================================
# 测试 4: 验证切换后原有会话仍然有效
# ========================================================================
echo "📋 测试 4: 验证原有会话有效性"

response=$(curl -s -w "\n%{http_code}" \
    -H "Authorization: Bearer $ADMIN_TOKEN" \
    "$BASE_URL/api/admin/auth/config")

http_code=$(echo "$response" | tail -n1)

if [[ "$http_code" == "200" ]]; then
    check "原有 token 仍然有效（切换未破坏会话）"
else
    echo "   HTTP $http_code"
    false
    check "原有 token 失效（切换破坏了会话）"
fi

echo ""

# ========================================================================
# 测试 5: 切换回初始模式（恢复环境）
# ========================================================================
echo "📋 测试 5: 恢复初始认证模式"

if [[ "$current_mode" != "$initial_mode" ]]; then
    response=$(curl -s -w "\n%{http_code}" \
        -X POST \
        -H "Authorization: Bearer $ADMIN_TOKEN" \
        -H "Content-Type: application/json" \
        -d "{\"mode\":\"$initial_mode\"}" \
        "$BASE_URL/api/admin/auth/switch-mode")

    http_code=$(echo "$response" | tail -n1)

    if [[ "$http_code" == "200" ]]; then
        echo "   已恢复到初始模式: $initial_mode"
        check "恢复初始模式"
    else
        echo -e "${YELLOW}⚠${NC} 未能恢复到初始模式，请手动检查"
        false
        check "恢复初始模式失败"
    fi
else
    echo "   当前模式已是初始模式，无需恢复"
    check "模式保持一致"
fi

echo ""

# ========================================================================
# 测试 6: 检查审计日志（可选）
# ========================================================================
echo "📋 测试 6: 验证审计日志记录"

response=$(curl -s -w "\n%{http_code}" \
    -H "Authorization: Bearer $ADMIN_TOKEN" \
    "$BASE_URL/api/admin/settings/audit?limit=5")

http_code=$(echo "$response" | tail -n1)
body=$(echo "$response" | sed '$d')

if [[ "$http_code" == "200" ]]; then
    # 检查是否有 auth.mode 相关的审计记录
    if echo "$body" | grep -q "auth.mode"; then
        echo "   发现 auth.mode 审计记录"
        check "审计日志记录正常"
    else
        echo "   未发现 auth.mode 审计记录（可能审计日志未启用或记录已过期）"
        check "审计日志验证（无记录）"
    fi
else
    echo -e "${YELLOW}⚠${NC} 无法访问审计日志端点（可能需要更高权限）"
    echo "   HTTP $http_code"
fi

echo ""

# ========================================================================
# 总结报告
# ========================================================================
echo "========================================"
echo "测试总结"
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
