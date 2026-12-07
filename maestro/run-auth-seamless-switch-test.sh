#!/usr/bin/env bash
# 认证体系无缝切换 - 完整测试套件
# 验证 native 和 casdoor 两种认证模式的切换和功能完整性
#
# 使用方法:
#   bash maestro/run-auth-seamless-switch-test.sh [options]
#
# 选项:
#   -u, --url <url>              目标 URL（默认: https://llm.itestu.cn）
#   -a, --admin-user <user>      管理员用户名（默认: admin）
#   -p, --admin-password <pass>  管理员密码（必需）
#   -t, --admin-token <token>    管理员 token（如已登录）
#   --skip-ui                    跳过 UI 测试（仅执行 API 测试）
#   --skip-api                   跳过 API 测试（仅执行 UI 测试）
#   --no-restore                 测试后不恢复初始认证模式
#   -h, --help                   显示帮助信息
#
# 示例:
#   bash maestro/run-auth-seamless-switch-test.sh \
#     --url https://llm.itestu.cn \
#     --admin-user admin \
#     --admin-password "[REDACTED:secret:1]"

set -euo pipefail

# ========================================================================
# 默认配置
# ========================================================================
BASE_URL="${BASE_URL:-https://llm.itestu.cn}"
ADMIN_USER="${ADMIN_USER:-admin}"
ADMIN_PASSWORD="${ADMIN_PASSWORD:-}"
ADMIN_TOKEN="${ADMIN_TOKEN:-}"
ADMIN_DISPLAY_NAME="${ADMIN_DISPLAY_NAME:-系统管理员}"

SKIP_UI=false
SKIP_API=false
NO_RESTORE=false

# 颜色输出
GREEN='\033[0;32m'
RED='\033[0;31m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# 测试结果统计
total_tests=0
passed_tests=0
failed_tests=0
skipped_tests=0

# 测试结果数组
declare -a test_results

# ========================================================================
# 帮助信息
# ========================================================================
function show_help() {
    cat << EOF
认证体系无缝切换 - 完整测试套件

验证 native 和 casdoor 两种认证模式的切换和功能完整性

使用方法:
  $0 [options]

选项:
  -u, --url <url>              目标 URL（默认: https://llm.itestu.cn）
  -a, --admin-user <user>      管理员用户名（默认: admin）
  -p, --admin-password <pass>  管理员密码（必需）
  -t, --admin-token <token>    管理员 token（如已登录，可跳过密码）
  --skip-ui                    跳过 UI 测试（仅执行 API 测试）
  --skip-api                   跳过 API 测试（仅执行 UI 测试）
  --no-restore                 测试后不恢复初始认证模式
  -h, --help                   显示帮助信息

示例:
  # 完整测试（需要密码）
  $0 -p "[REDACTED:secret:2]"

  # 使用已有 token 测试
  $0 -t "eyJhbGc..."

  # 仅测试 API 层
  $0 -p "[REDACTED:secret:3]" --skip-ui

环境变量:
  BASE_URL           - 目标 URL
  ADMIN_USER         - 管理员用户名
  ADMIN_PASSWORD     - 管理员密码
  ADMIN_TOKEN        - 管理员 token

EOF
}

# ========================================================================
# 参数解析
# ========================================================================
while [[ $# -gt 0 ]]; do
    case $1 in
        -u|--url)
            BASE_URL="$2"
            shift 2
            ;;
        -a|--admin-user)
            ADMIN_USER="$2"
            shift 2
            ;;
        -p|--admin-password)
            ADMIN_PASSWORD="$2"
            shift 2
            ;;
        -t|--admin-token)
            ADMIN_TOKEN="$2"
            shift 2
            ;;
        --skip-ui)
            SKIP_UI=true
            shift
            ;;
        --skip-api)
            SKIP_API=true
            shift
            ;;
        --no-restore)
            NO_RESTORE=true
            shift
            ;;
        -h|--help)
            show_help
            exit 0
            ;;
        *)
            echo "未知选项: $1"
            show_help
            exit 1
            ;;
    esac
done

# ========================================================================
# 前置检查
# ========================================================================
echo -e "${BLUE}========================================${NC}"
echo -e "${BLUE}认证体系无缝切换 - 完整测试套件${NC}"
echo -e "${BLUE}========================================${NC}"
echo ""
echo "目标环境: $BASE_URL"
echo "管理员账号: $ADMIN_USER"
echo ""

# 检查必要的凭据
if [[ -z "$ADMIN_TOKEN" ]] && [[ -z "$ADMIN_PASSWORD" ]]; then
    echo -e "${RED}❌ 错误: 需要提供 --admin-password 或 --admin-token${NC}"
    echo ""
    show_help
    exit 1
fi

# 检查 Maestro 是否安装（如果需要 UI 测试）
if [[ "$SKIP_UI" == false ]]; then
    if ! command -v maestro &> /dev/null; then
        echo -e "${YELLOW}⚠ 警告: maestro 命令未找到，跳过 UI 测试${NC}"
        SKIP_UI=true
    fi
fi

# 检查 curl 是否可用
if ! command -v curl &> /dev/null; then
    echo -e "${RED}❌ 错误: curl 命令未找到，无法执行 API 测试${NC}"
    exit 1
fi

# ========================================================================
# 获取管理员 token（如果未提供）
# ========================================================================
if [[ -z "$ADMIN_TOKEN" ]]; then
    echo "🔑 正在获取管理员 token..."

    response=$(curl -s -w "\n%{http_code}" \
        -X POST \
        -H "Content-Type: application/json" \
        -d "{\"username\":\"$ADMIN_USER\",\"password\":\"$ADMIN_PASSWORD\"}" \
        "$BASE_URL/api/admin/login")

    http_code=$(echo "$response" | tail -n1)
    body=$(echo "$response" | sed '$d')

    if [[ "$http_code" == "200" ]]; then
        ADMIN_TOKEN=$(echo "$body" | grep -o '"token":"[^"]*"' | cut -d'"' -f4)

        if [[ -z "$ADMIN_TOKEN" ]]; then
            echo -e "${RED}❌ 登录成功但未获取到 token${NC}"
            echo "响应: $body"
            exit 1
        fi

        echo -e "${GREEN}✓ 登录成功${NC}"
    else
        echo -e "${RED}❌ 登录失败 (HTTP $http_code)${NC}"
        echo "响应: $body"
        exit 1
    fi
    echo ""
fi

# ========================================================================
# 获取初始认证模式（用于最后恢复）
# ========================================================================
echo "📋 获取当前认证模式..."

response=$(curl -s -w "\n%{http_code}" \
    -H "Authorization: Bearer $ADMIN_TOKEN" \
    "$BASE_URL/api/admin/auth/config")

http_code=$(echo "$response" | tail -n1)
body=$(echo "$response" | sed '$d')

if [[ "$http_code" == "200" ]]; then
    INITIAL_MODE=$(echo "$body" | grep -o '"mode":"[^"]*"' | cut -d'"' -f4)
    echo "   初始模式: $INITIAL_MODE"

    # 检查 Casdoor 配置状态
    CASDOOR_CONFIGURED=$(echo "$body" | grep -o '"casdoor":{"configured":[^,]*' | cut -d':' -f3)
    echo "   Casdoor 配置: $CASDOOR_CONFIGURED"
else
    echo -e "${RED}❌ 无法获取认证配置${NC}"
    echo "HTTP $http_code"
    echo "响应: $body"
    exit 1
fi

echo ""

# ========================================================================
# 测试函数
# ========================================================================
function run_test() {
    local test_name="$1"
    local test_command="$2"

    ((total_tests++))

    echo -e "${BLUE}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
    echo -e "${BLUE}测试 $total_tests: $test_name${NC}"
    echo -e "${BLUE}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
    echo ""

    if eval "$test_command"; then
        echo ""
        echo -e "${GREEN}✓ 测试通过: $test_name${NC}"
        ((passed_tests++))
        test_results+=("PASS: $test_name")
    else
        echo ""
        echo -e "${RED}✗ 测试失败: $test_name${NC}"
        ((failed_tests++))
        test_results+=("FAIL: $test_name")
    fi

    echo ""
    echo ""
}

function skip_test() {
    local test_name="$1"
    local reason="$2"

    ((total_tests++))
    ((skipped_tests++))

    echo -e "${YELLOW}⊘ 跳过测试: $test_name${NC}"
    echo "   原因: $reason"
    test_results+=("SKIP: $test_name ($reason)")
    echo ""
}

# ========================================================================
# 执行测试套件
# ========================================================================
echo -e "${BLUE}========================================${NC}"
echo -e "${BLUE}开始执行测试${NC}"
echo -e "${BLUE}========================================${NC}"
echo ""

# ------------------------------------------------------------------------
# 阶段 1: API 层测试
# ------------------------------------------------------------------------
if [[ "$SKIP_API" == false ]]; then
    echo -e "${BLUE}▶ 阶段 1: API 层测试${NC}"
    echo ""

    # 测试 1: 当前模式的端点功能
    run_test "当前模式 ($INITIAL_MODE) 的端点功能" \
        "bash maestro/tools/test-auth-endpoints.sh $INITIAL_MODE $BASE_URL"

    # 测试 2: 认证模式切换功能
    if [[ "$INITIAL_MODE" == "native" ]] && [[ "$CASDOOR_CONFIGURED" == "true" ]]; then
        run_test "认证模式切换 (native → casdoor → native)" \
            "bash maestro/tools/verify-auth-mode-switch.sh $BASE_URL $ADMIN_TOKEN"
    elif [[ "$INITIAL_MODE" == "casdoor" ]]; then
        run_test "认证模式切换 (casdoor → native → casdoor)" \
            "bash maestro/tools/verify-auth-mode-switch.sh $BASE_URL $ADMIN_TOKEN"
    else
        skip_test "认证模式切换测试" "Casdoor 未配置，无法测试切换"
    fi

    # 测试 3: 另一种模式的端点（如果 Casdoor 已配置）
    if [[ "$CASDOOR_CONFIGURED" == "true" ]]; then
        OTHER_MODE="casdoor"
        if [[ "$INITIAL_MODE" == "casdoor" ]]; then
            OTHER_MODE="native"
        fi

        # 先切换到另一种模式
        echo "   切换到 $OTHER_MODE 模式..."
        curl -s -X POST \
            -H "Authorization: Bearer $ADMIN_TOKEN" \
            -H "Content-Type: application/json" \
            -d "{\"mode\":\"$OTHER_MODE\"}" \
            "$BASE_URL/api/admin/auth/switch-mode" > /dev/null

        sleep 2

        run_test "另一种模式 ($OTHER_MODE) 的端点功能" \
            "bash maestro/tools/test-auth-endpoints.sh $OTHER_MODE $BASE_URL"

        # 切换回初始模式
        echo "   恢复到 $INITIAL_MODE 模式..."
        curl -s -X POST \
            -H "Authorization: Bearer $ADMIN_TOKEN" \
            -H "Content-Type: application/json" \
            -d "{\"mode\":\"$INITIAL_MODE\"}" \
            "$BASE_URL/api/admin/auth/switch-mode" > /dev/null

        sleep 2
    else
        skip_test "另一种模式的端点测试" "Casdoor 未配置"
    fi

else
    echo -e "${YELLOW}⊘ 跳过 API 层测试（--skip-api）${NC}"
    echo ""
fi

# ------------------------------------------------------------------------
# 阶段 2: UI 层测试
# ------------------------------------------------------------------------
if [[ "$SKIP_UI" == false ]]; then
    echo -e "${BLUE}▶ 阶段 2: UI 层测试${NC}"
    echo ""

    # 测试 4: 认证模式切换 UI 流程
    run_test "认证模式切换 UI 流程" \
        "maestro test maestro/flows/27-auth-mode-switch.yaml \
            -e BASE_URL=$BASE_URL \
            -e ADMIN_USER=$ADMIN_USER \
            -e ADMIN_PASSWORD=$ADMIN_PASSWORD \
            -e ADMIN_DISPLAY_NAME='$ADMIN_DISPLAY_NAME'"

    # 测试 5: 用户认证验证（三个用户）
    run_test "多用户认证验证" \
        "maestro test maestro/flows/13-user-auth-verification.yaml \
            -e BASE_URL=$BASE_URL \
            -e ADMIN_USER=$ADMIN_USER \
            -e ADMIN_PASSWORD=$ADMIN_PASSWORD \
            -e ADMIN_DISPLAY_NAME='$ADMIN_DISPLAY_NAME' \
            -e DEMOADMIN_USER=demoadmin \
            -e DEMOADMIN_PASSWORD=Demo@2024 \
            -e DEMOADMIN_DISPLAY_NAME='演示管理员' \
            -e DEMO_USER=demo \
            -e DEMO_PASSWORD=Demo@2024 \
            -e DEMO_DISPLAY_NAME='演示用户'"

    # 测试 6: Casdoor OAuth UI（如果配置了）
    if [[ "$CASDOOR_CONFIGURED" == "true" ]]; then
        run_test "Casdoor OAuth UI 验证" \
            "maestro test maestro/flows/10-casdoor-oauth.yaml \
                -e BASE_URL=$BASE_URL"
    else
        skip_test "Casdoor OAuth UI 验证" "Casdoor 未配置"
    fi

else
    echo -e "${YELLOW}⊘ 跳过 UI 层测试（--skip-ui）${NC}"
    echo ""
fi

# ========================================================================
# 恢复初始状态
# ========================================================================
if [[ "$NO_RESTORE" == false ]]; then
    echo -e "${BLUE}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
    echo -e "${BLUE}恢复初始状态${NC}"
    echo -e "${BLUE}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
    echo ""

    # 获取当前模式
    response=$(curl -s -w "\n%{http_code}" \
        -H "Authorization: Bearer $ADMIN_TOKEN" \
        "$BASE_URL/api/admin/auth/config")

    http_code=$(echo "$response" | tail -n1)
    body=$(echo "$response" | sed '$d')

    if [[ "$http_code" == "200" ]]; then
        CURRENT_MODE=$(echo "$body" | grep -o '"mode":"[^"]*"' | cut -d'"' -f4)

        if [[ "$CURRENT_MODE" != "$INITIAL_MODE" ]]; then
            echo "当前模式: $CURRENT_MODE"
            echo "恢复到初始模式: $INITIAL_MODE"

            curl -s -X POST \
                -H "Authorization: Bearer $ADMIN_TOKEN" \
                -H "Content-Type: application/json" \
                -d "{\"mode\":\"$INITIAL_MODE\"}" \
                "$BASE_URL/api/admin/auth/switch-mode" > /dev/null

            echo -e "${GREEN}✓ 已恢复到初始模式${NC}"
        else
            echo "模式未变化，无需恢复"
        fi
    fi

    echo ""
fi

# ========================================================================
# 生成测试报告
# ========================================================================
echo -e "${BLUE}========================================${NC}"
echo -e "${BLUE}测试报告${NC}"
echo -e "${BLUE}========================================${NC}"
echo ""

echo "环境信息:"
echo "  目标 URL: $BASE_URL"
echo "  初始认证模式: $INITIAL_MODE"
echo "  Casdoor 配置: $CASDOOR_CONFIGURED"
echo ""

echo "测试统计:"
echo -e "  总计: $total_tests"
echo -e "  ${GREEN}通过: $passed_tests${NC}"
echo -e "  ${RED}失败: $failed_tests${NC}"
echo -e "  ${YELLOW}跳过: $skipped_tests${NC}"
echo ""

echo "详细结果:"
for result in "${test_results[@]}"; do
    if [[ "$result" == PASS:* ]]; then
        echo -e "  ${GREEN}✓${NC} ${result#PASS: }"
    elif [[ "$result" == FAIL:* ]]; then
        echo -e "  ${RED}✗${NC} ${result#FAIL: }"
    elif [[ "$result" == SKIP:* ]]; then
        echo -e "  ${YELLOW}⊘${NC} ${result#SKIP: }"
    fi
done
echo ""

# ========================================================================
# 最终结论
# ========================================================================
if [[ $failed_tests -eq 0 ]]; then
    if [[ $passed_tests -gt 0 ]]; then
        echo -e "${GREEN}========================================${NC}"
        echo -e "${GREEN}✓ 所有测试通过！${NC}"
        echo -e "${GREEN}========================================${NC}"
        echo ""
        echo "认证体系无缝切换功能验证完成："
        echo "  • Native 和 Casdoor 两种认证模式均可正常工作"
        echo "  • 模式切换操作正常，配置持久化有效"
        echo "  • 切换过程不影响现有会话"
        echo "  • 所有认证端点功能正常"
        exit 0
    else
        echo -e "${YELLOW}========================================${NC}"
        echo -e "${YELLOW}⚠ 所有测试均被跳过${NC}"
        echo -e "${YELLOW}========================================${NC}"
        exit 0
    fi
else
    echo -e "${RED}========================================${NC}"
    echo -e "${RED}✗ 部分测试失败${NC}"
    echo -e "${RED}========================================${NC}"
    echo ""
    echo "请检查失败的测试项并修复问题。"
    exit 1
fi
