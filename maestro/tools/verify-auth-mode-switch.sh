#!/usr/bin/env bash
#
# verify-auth-mode-switch.sh - 认证模式切换验证
#
# 用法:
#   ./verify-auth-mode-switch.sh <base_url> <admin_token>
#
# 参数:
#   base_url     - 目标 URL (例如: https://llm.itestu.cn)
#   admin_token  - 管理员 token (需要 super_admin 权限)
#

set -euo pipefail

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# 检查参数
if [ $# -lt 2 ]; then
    echo "用法: $0 <base_url> <admin_token>"
    echo ""
    echo "参数:"
    echo "  base_url     - 目标 URL (例如: https://llm.itestu.cn)"
    echo "  admin_token  - 管理员 token (需要 super_admin 权限)"
    exit 1
fi

BASE_URL="$1"
ADMIN_TOKEN="$2"

# 移除末尾的斜杠
BASE_URL="${BASE_URL%/}"

echo "=========================================="
echo "认证模式切换验证"
echo "=========================================="
echo ""
echo "目标: $BASE_URL"
echo ""

# 测试计数器
TOTAL=0
PASSED=0
FAILED=0

# 记录初始模式
INITIAL_MODE=""

# 测试函数
run_test() {
    local name="$1"
    TOTAL=$((TOTAL + 1))
    echo ""
    echo -e "${BLUE}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
    echo -e "${BLUE}测试: $name${NC}"
    echo -e "${BLUE}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
}

pass_test() {
    local msg="$1"
    echo -e "${GREEN}✓${NC} $msg"
    PASSED=$((PASSED + 1))
}

fail_test() {
    local msg="$1"
    echo -e "${RED}✗${NC} $msg"
    FAILED=$((FAILED + 1))
}

# 1. 获取当前认证配置
run_test "获取当前认证配置"

response=$(curl -s -w "\n%{http_code}" -X GET "$BASE_URL/api/admin/auth-config" \
    -H "Authorization: Bearer $ADMIN_TOKEN" 2>&1 || true)

http_code=$(echo "$response" | tail -n 1)
body=$(echo "$response" | sed '$d')

if [ "$http_code" != "200" ]; then
    fail_test "获取配置失败 (HTTP $http_code)"
    echo "响应: $body"
    exit 1
fi

# 提取当前模式
INITIAL_MODE=$(echo "$body" | grep -o '"mode":[[:space:]]*"[^"]*"' | head -1 | cut -d'"' -f4 || echo "native")
# ★ 2026-12-08（12h 审计轮 P2-12）：★ 原写法取 **body 里第一个** `configured`
#   ⇒ 不保证落在 casdoor 对象里 ⇒ 改成**结构化**取（★ 切出 casdoor 对象再
#   在它里面找 configured ★）。★ 依据 admin/auth_config.go 的
#   AuthConfigResponse：casdoor 段字段全是标量 ⇒ `[^}]*` 足以框住整个对象。
HAS_CASDOOR=$(echo "$body" | grep -o '"casdoor":[[:space:]]*{[^}]*}' | head -1 | grep -q '"configured":[[:space:]]*true' && echo "true" || echo "false")

pass_test "当前模式: $INITIAL_MODE"
if [ "$HAS_CASDOOR" = "true" ]; then
    pass_test "Casdoor 已配置"
else
    echo -e "${YELLOW}⚠${NC} Casdoor 未配置，将跳过 Casdoor 相关测试"
fi

# 2. 测试模式切换
if [ "$INITIAL_MODE" = "native" ] && [ "$HAS_CASDOOR" = "true" ]; then
    # 测试 Native → Casdoor
    run_test "模式切换: Native → Casdoor"

    response=$(curl -s -w "\n%{http_code}" -X POST "$BASE_URL/api/admin/auth-config/switch" \
        -H "Authorization: Bearer $ADMIN_TOKEN" \
        -H "Content-Type: application/json" \
        -d '{"mode":"casdoor"}' 2>&1 || true)

    http_code=$(echo "$response" | tail -n 1)
    body=$(echo "$response" | sed '$d')

    if [ "$http_code" = "200" ]; then
        pass_test "切换到 Casdoor 模式成功"
    else
        fail_test "切换失败 (HTTP $http_code)"
        echo "响应: $body"
    fi

    # 验证持久化
    sleep 2
    response=$(curl -s -w "\n%{http_code}" -X GET "$BASE_URL/api/admin/auth-config" \
        -H "Authorization: Bearer $ADMIN_TOKEN" 2>&1 || true)

    http_code=$(echo "$response" | tail -n 1)
    body=$(echo "$response" | sed '$d')

    if [ "$http_code" = "200" ]; then
        current_mode=$(echo "$body" | grep -o '"mode":"[^"]*"' | cut -d'"' -f4 || echo "unknown")
        if [ "$current_mode" = "casdoor" ]; then
            pass_test "配置持久化验证通过 (当前模式: casdoor)"
        else
            fail_test "配置未持久化 (当前模式: $current_mode)"
        fi
    else
        fail_test "获取配置失败 (HTTP $http_code)"
    fi

    # 验证会话保护 - token 仍然有效
    response=$(curl -s -w "\n%{http_code}" -X GET "$BASE_URL/api/admin/auth-config" \
        -H "Authorization: Bearer $ADMIN_TOKEN" 2>&1 || true)

    http_code=$(echo "$response" | tail -n 1)

    if [ "$http_code" = "200" ]; then
        pass_test "原有 token 仍然有效 (会话保护正常)"
    else
        fail_test "原有 token 失效 (HTTP $http_code) - 切换破坏了会话！"
    fi

    # 切换回 Native
    run_test "模式切换: Casdoor → Native"

    response=$(curl -s -w "\n%{http_code}" -X POST "$BASE_URL/api/admin/auth-config/switch" \
        -H "Authorization: Bearer $ADMIN_TOKEN" \
        -H "Content-Type: application/json" \
        -d '{"mode":"native"}' 2>&1 || true)

    http_code=$(echo "$response" | tail -n 1)
    body=$(echo "$response" | sed '$d')

    if [ "$http_code" = "200" ]; then
        pass_test "切换回 Native 模式成功"
    else
        fail_test "切换失败 (HTTP $http_code)"
        echo "响应: $body"
    fi

    # 验证持久化
    sleep 2
    response=$(curl -s -w "\n%{http_code}" -X GET "$BASE_URL/api/admin/auth-config" \
        -H "Authorization: Bearer $ADMIN_TOKEN" 2>&1 || true)

    http_code=$(echo "$response" | tail -n 1)
    body=$(echo "$response" | sed '$d')

    if [ "$http_code" = "200" ]; then
        current_mode=$(echo "$body" | grep -o '"mode":"[^"]*"' | cut -d'"' -f4 || echo "unknown")
        if [ "$current_mode" = "native" ]; then
            pass_test "配置持久化验证通过 (当前模式: native)"
        else
            fail_test "配置未持久化 (当前模式: $current_mode)"
        fi
    else
        fail_test "获取配置失败 (HTTP $http_code)"
    fi

elif [ "$INITIAL_MODE" = "casdoor" ]; then
    # 测试 Casdoor → Native
    run_test "模式切换: Casdoor → Native"

    response=$(curl -s -w "\n%{http_code}" -X POST "$BASE_URL/api/admin/auth-config/switch" \
        -H "Authorization: Bearer $ADMIN_TOKEN" \
        -H "Content-Type: application/json" \
        -d '{"mode":"native"}' 2>&1 || true)

    http_code=$(echo "$response" | tail -n 1)
    body=$(echo "$response" | sed '$d')

    if [ "$http_code" = "200" ]; then
        pass_test "切换到 Native 模式成功"
    else
        fail_test "切换失败 (HTTP $http_code)"
        echo "响应: $body"
    fi

    # 验证持久化和会话
    sleep 2
    response=$(curl -s -w "\n%{http_code}" -X GET "$BASE_URL/api/admin/auth-config" \
        -H "Authorization: Bearer $ADMIN_TOKEN" 2>&1 || true)

    http_code=$(echo "$response" | tail -n 1)
    body=$(echo "$response" | sed '$d')

    if [ "$http_code" = "200" ]; then
        current_mode=$(echo "$body" | grep -o '"mode":"[^"]*"' | cut -d'"' -f4 || echo "unknown")
        if [ "$current_mode" = "native" ]; then
            pass_test "配置持久化验证通过 (当前模式: native)"
            pass_test "原有 token 仍然有效 (会话保护正常)"
        else
            fail_test "配置未持久化 (当前模式: $current_mode)"
        fi
    else
        fail_test "获取配置失败或 token 失效 (HTTP $http_code)"
    fi

    # 切换回 Casdoor
    if [ "$HAS_CASDOOR" = "true" ]; then
        run_test "模式切换: Native → Casdoor (恢复)"

        response=$(curl -s -w "\n%{http_code}" -X POST "$BASE_URL/api/admin/auth-config/switch" \
            -H "Authorization: Bearer $ADMIN_TOKEN" \
            -H "Content-Type: application/json" \
            -d '{"mode":"casdoor"}' 2>&1 || true)

        http_code=$(echo "$response" | tail -n 1)

        if [ "$http_code" = "200" ]; then
            pass_test "恢复到 Casdoor 模式成功"
        else
            fail_test "恢复失败 (HTTP $http_code)"
        fi
    fi
else
    echo -e "${YELLOW}⊘ 跳过切换测试 (Casdoor 未配置)${NC}"
fi

# 3. 验证审计日志
run_test "审计日志验证"

response=$(curl -s -w "\n%{http_code}" -X GET "$BASE_URL/api/admin/settings/audit?limit=10" \
    -H "Authorization: Bearer $ADMIN_TOKEN" 2>&1 || true)

http_code=$(echo "$response" | tail -n 1)
body=$(echo "$response" | sed '$d')

if [ "$http_code" = "200" ]; then
    if echo "$body" | grep -q "auth.mode" || echo "$body" | grep -q "auth_mode"; then
        pass_test "审计日志记录了认证模式切换操作"
    else
        echo -e "${YELLOW}⚠${NC} 审计日志中未找到 auth.mode 记录 (可能已轮转)"
    fi
else
    echo -e "${YELLOW}⚠${NC} 无法获取审计日志 (HTTP $http_code)"
fi

# 输出测试统计
echo ""
echo "=========================================="
echo "测试统计"
echo "=========================================="
echo "总计: $TOTAL"
echo "通过: $PASSED"
echo "失败: $FAILED"
echo ""

if [ $FAILED -eq 0 ]; then
    echo -e "${GREEN}✓ 所有验证通过${NC}"
    exit 0
else
    echo -e "${RED}✗ $FAILED 个验证失败${NC}"
    exit 1
fi
