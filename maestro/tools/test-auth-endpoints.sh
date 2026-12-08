#!/usr/bin/env bash
#
# test-auth-endpoints.sh - 认证端点功能测试
#
# 用法:
#   ./test-auth-endpoints.sh <mode> <base_url>
#
# 参数:
#   mode      - 认证模式: native 或 casdoor
#   base_url  - 目标 URL (例如: https://llm.itestu.cn)
#

set -euo pipefail

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

# 检查参数
if [ $# -lt 2 ]; then
    echo "用法: $0 <mode> <base_url>"
    echo ""
    echo "参数:"
    echo "  mode      - 认证模式: native 或 casdoor"
    echo "  base_url  - 目标 URL (例如: https://llm.itestu.cn)"
    exit 1
fi

MODE="$1"
BASE_URL="$2"

# 移除末尾的斜杠
BASE_URL="${BASE_URL%/}"

echo "=========================================="
echo "认证端点功能测试"
echo "=========================================="
echo ""
echo "模式: $MODE"
echo "目标: $BASE_URL"
echo ""

# 测试计数器
TOTAL=0
PASSED=0
FAILED=0

# 测试函数
test_endpoint() {
    local name="$1"
    local method="$2"
    local endpoint="$3"
    local expected_codes="$4"  # 逗号分隔的可接受状态码

    TOTAL=$((TOTAL + 1))

    echo -n "  测试: $name ... "

    # 执行请求
    if [ "$method" = "GET" ]; then
        response=$(curl -s -w "\n%{http_code}" -X GET "$BASE_URL$endpoint" 2>&1 || true)
    elif [ "$method" = "POST" ]; then
        response=$(curl -s -w "\n%{http_code}" -X POST "$BASE_URL$endpoint" \
            -H "Content-Type: application/json" \
            -d '{}' 2>&1 || true)
    fi

    # 提取状态码 (最后一行)
    http_code=$(echo "$response" | tail -n 1)

    # 检查状态码是否在预期范围内
    if echo "$expected_codes" | grep -q "$http_code"; then
        echo -e "${GREEN}✓${NC} (HTTP $http_code)"
        PASSED=$((PASSED + 1))
        return 0
    else
        echo -e "${RED}✗${NC} (HTTP $http_code, 期望: $expected_codes)"
        FAILED=$((FAILED + 1))
        return 1
    fi
}

if [ "$MODE" = "native" ]; then
    echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
    echo "Native 模式端点测试"
    echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
    echo ""

    # Native 登录端点
    test_endpoint "Native 登录端点" "POST" "/api/auth/token" "400,401,200"

    # Native 登出端点
    # ★ 2026-12-08（12h 审计轮 P2-10）：★ 原为 `/api/admin/logout` ——
    #   ★ 后端**没有**这个路由（★ 实测 admin/handler.go:1200 注册的是
    #   `POST /api/auth/logout` ★）⇒ ★ 本脚本测的是一个**不存在的端点**
    #   ⇒ ★ 测出来永远是 404 ⇒ ★ 「端点可用」这件事**从未被验证过**。
    test_endpoint "Native 登出端点" "POST" "/api/auth/logout" "401,200"

    # 验证码端点
    test_endpoint "验证码端点" "GET" "/api/auth/captcha" "200,404"

    # 公共端点 - 获取配置
    test_endpoint "获取认证配置" "GET" "/api/admin/auth-config" "401,200"

elif [ "$MODE" = "casdoor" ]; then
    echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
    echo "Casdoor 模式端点测试"
    echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
    echo ""

    # Casdoor OAuth 登录端点 (应返回重定向或 URL)
    test_endpoint "Casdoor OAuth 登录" "GET" "/api/auth/casdoor/login" "302,200,500"

    # Casdoor OAuth 回调端点 (无参数时应返回错误)
    test_endpoint "Casdoor OAuth 回调" "GET" "/api/auth/casdoor/callback" "400,401,302"

    # 通用登出端点
    # ★ 2026-12-08（12h 审计轮 P2-10）：★ 同上，改为后端真实注册的
    #   `POST /api/auth/logout`（★ admin/handler.go:1200 ★）。
    test_endpoint "登出端点" "POST" "/api/auth/logout" "401,200"

    # 公共端点 - 获取配置
    test_endpoint "获取认证配置" "GET" "/api/admin/auth-config" "401,200"

else
    echo -e "${RED}错误: 未知的认证模式 '$MODE'${NC}"
    echo "支持的模式: native, casdoor"
    exit 1
fi

echo ""
echo "=========================================="
echo "测试统计"
echo "=========================================="
echo "总计: $TOTAL"
echo "通过: $PASSED"
echo "失败: $FAILED"
echo ""

if [ $FAILED -eq 0 ]; then
    echo -e "${GREEN}✓ 所有端点测试通过${NC}"
    exit 0
else
    echo -e "${RED}✗ $FAILED 个测试失败${NC}"
    exit 1
fi
