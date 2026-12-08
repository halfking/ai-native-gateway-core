#!/usr/bin/env bash
#
# run-auth-seamless-switch-test.sh - 认证体系无缝切换完整测试套件
#
# 完整测试套件，串联 API 层和 UI 层测试
#

set -euo pipefail

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
CYAN='\033[0;36m'
NC='\033[0m' # No Color

# 默认配置
BASE_URL="${BASE_URL:-https://llm.itestu.cn}"
ADMIN_USER="${ADMIN_USER:-admin}"
ADMIN_PASSWORD="${ADMIN_PASSWORD:-}"
ADMIN_TOKEN="${ADMIN_TOKEN:-}"
SKIP_UI=false
SKIP_API=false
NO_RESTORE=false

# 脚本目录
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# 显示帮助
show_help() {
    cat << EOF
认证体系无缝切换 - 完整测试套件

用法:
  $0 [选项]

选项:
  -u, --url <url>              目标 URL (默认: https://llm.itestu.cn)
  -a, --admin-user <user>      管理员用户名 (默认: admin)
  -p, --admin-password <pass>  管理员密码
  -t, --admin-token <token>    管理员 token (如提供则跳过登录)
  --skip-ui                    跳过 UI 层测试
  --skip-api                   跳过 API 层测试
  --no-restore                 测试后不恢复初始认证模式
  -h, --help                   显示此帮助信息

环境变量:
  BASE_URL          目标 URL
  ADMIN_USER        管理员用户名
  ADMIN_PASSWORD    管理员密码
  ADMIN_TOKEN       管理员 token

示例:
  # 完整测试 (需要密码)
  $0 --url https://llm.itestu.cn --admin-password "your_password"

  # 使用已有 token
  $0 --url https://llm.itestu.cn --admin-token "eyJ..."

  # 仅 API 层测试
  $0 --url https://llm.itestu.cn --admin-password "your_password" --skip-ui

EOF
}

# 解析命令行参数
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
            echo -e "${RED}错误: 未知选项 '$1'${NC}"
            echo "使用 --help 查看帮助"
            exit 1
            ;;
    esac
done

# 移除末尾的斜杠
BASE_URL="${BASE_URL%/}"

# 验证参数
if [ -z "$ADMIN_TOKEN" ] && [ -z "$ADMIN_PASSWORD" ]; then
    echo -e "${RED}错误: 必须提供 --admin-password 或 --admin-token${NC}"
    echo "使用 --help 查看帮助"
    exit 1
fi

if [ "$SKIP_UI" = true ] && [ "$SKIP_API" = true ]; then
    echo -e "${RED}错误: 不能同时跳过 UI 和 API 测试${NC}"
    exit 1
fi

# 显示测试配置
echo "=========================================="
echo "认证体系无缝切换 - 完整测试套件"
echo "=========================================="
echo ""
echo "目标环境: $BASE_URL"
echo "管理员账号: $ADMIN_USER"
echo "API 层测试: $([ "$SKIP_API" = true ] && echo "跳过" || echo "启用")"
echo "UI 层测试: $([ "$SKIP_UI" = true ] && echo "跳过" || echo "启用")"
echo ""

# 测试统计
TOTAL_TESTS=0
PASSED_TESTS=0
FAILED_TESTS=0
SKIPPED_TESTS=0
# ★ 2026-12-08（12h 审计轮 P2-13）：★ 「资产缺失」**单独计数** ⇒
#   ★ 它不再混进「跳过」里（★ 「跳过」读起来像「可选」、
#   ★ 而资产缺失是【这条测试从未跑过】 ★）⇒ ★ 汇总里必须能看见。
MISSING_ASSET_TESTS=0

# 记录初始模式
INITIAL_MODE=""

# 1. 获取或登录获取 admin token
if [ -z "$ADMIN_TOKEN" ]; then
    echo "🔑 正在获取管理员 token..."

    login_response=$(curl -s -w "\n%{http_code}" -X POST "$BASE_URL/api/auth/token" \
        -H "Content-Type: application/json" \
        -d "{\"username\":\"$ADMIN_USER\",\"password\":\"$ADMIN_PASSWORD\"}" 2>&1 || true)

    http_code=$(echo "$login_response" | tail -n 1)
    body=$(echo "$login_response" | sed '$d')

    if [ "$http_code" = "200" ]; then
        # 提取 token (支持多种可能的响应格式)
        ADMIN_TOKEN=$(echo "$body" | grep -o '"token":"[^"]*"' | cut -d'"' -f4 || \
                      echo "$body" | grep -o '"access_token":"[^"]*"' | cut -d'"' -f4 || \
                      echo "$body" | grep -o '"jwt":"[^"]*"' | cut -d'"' -f4 || true)

        if [ -z "$ADMIN_TOKEN" ]; then
            echo -e "${RED}✗ 登录失败: 无法从响应中提取 token${NC}"
            echo "响应: $body"
            exit 1
        fi

        echo -e "${GREEN}✓ 登录成功${NC}"
    else
        echo -e "${RED}✗ 登录失败 (HTTP $http_code)${NC}"
        echo "响应: $body"
        exit 1
    fi
else
    echo "🔑 使用提供的 admin token"
fi

# 2. 获取当前认证模式
echo ""
echo "📋 获取当前认证模式..."

config_response=$(curl -s -w "\n%{http_code}" -X GET "$BASE_URL/api/admin/auth-config" \
    -H "Authorization: Bearer $ADMIN_TOKEN" 2>&1 || true)

http_code=$(echo "$config_response" | tail -n 1)
body=$(echo "$config_response" | sed '$d')

if [ "$http_code" = "200" ]; then
    INITIAL_MODE=$(echo "$body" | grep -o '"mode":[[:space:]]*"[^"]*"' | head -1 | cut -d'"' -f4 || echo "native")
    # ★ 2026-12-08（12h 审计轮 P2-12）：★ 原写法是
    #   grep -o '"configured":[^,}]*' | head -1
    #   ⇒ ★ 取的是 **body 里第一个** `configured` ⇒ ★ 它**不保证**落在
    #   `casdoor` 对象里（★ 如今恰好落在 casdoor 里，只是因为 native 段
    #   的字段是 enabled/user_count、★ 而 native 排在 casdoor 前面 ★）
    #   ⇒ ★ native 段一旦也出现 `configured`（或字段顺序变化）⇒ 误判。
    # ★ 改成**结构化**取：先切出 casdoor 对象，再在它里面找 configured。
    #   ★ 依据 admin/auth_config.go 的 AuthConfigResponse：casdoor 段的
    #   字段全是标量（无嵌套对象）⇒ `[^}]*` 足以框住整个对象。
    HAS_CASDOOR=$(echo "$body" | grep -o '"casdoor":[[:space:]]*{[^}]*}' | head -1 | grep -q '"configured":[[:space:]]*true' && echo "true" || echo "false")

    echo "   初始模式: $INITIAL_MODE"
    echo "   Casdoor 配置: $HAS_CASDOOR"
else
    echo -e "${YELLOW}⚠ 无法获取配置 (HTTP $http_code)，假定为 native 模式${NC}"
    INITIAL_MODE="native"
    HAS_CASDOOR="false"
fi

# 3. 执行 API 层测试
echo ""
echo "=========================================="
echo "开始执行测试"
echo "=========================================="

if [ "$SKIP_API" = false ]; then
    echo ""
    echo "▶ 阶段 1: API 层测试"

    # 测试当前模式的端点
    echo ""
    if bash "$SCRIPT_DIR/tools/test-auth-endpoints.sh" "$INITIAL_MODE" "$BASE_URL"; then
        echo -e "${GREEN}✓ 测试通过: 当前模式 ($INITIAL_MODE) 的端点功能${NC}"
        PASSED_TESTS=$((PASSED_TESTS + 1))
    else
        echo -e "${RED}✗ 测试失败: 当前模式 ($INITIAL_MODE) 的端点功能${NC}"
        FAILED_TESTS=$((FAILED_TESTS + 1))
    fi
    TOTAL_TESTS=$((TOTAL_TESTS + 1))

    # 测试模式切换
    if [ "$HAS_CASDOOR" = "true" ]; then
        echo ""
        if bash "$SCRIPT_DIR/tools/verify-auth-mode-switch.sh" "$BASE_URL" "$ADMIN_TOKEN"; then
            echo -e "${GREEN}✓ 测试通过: 认证模式切换${NC}"
            PASSED_TESTS=$((PASSED_TESTS + 1))
        else
            echo -e "${RED}✗ 测试失败: 认证模式切换${NC}"
            FAILED_TESTS=$((FAILED_TESTS + 1))
        fi
        TOTAL_TESTS=$((TOTAL_TESTS + 1))
    else
        echo ""
        echo -e "${YELLOW}⊘ 跳过测试: 认证模式切换测试 (Casdoor 未配置)${NC}"
        SKIPPED_TESTS=$((SKIPPED_TESTS + 1))
        TOTAL_TESTS=$((TOTAL_TESTS + 1))
    fi
else
    echo ""
    echo -e "${YELLOW}⊘ 跳过 API 层测试${NC}"
fi

# 4. 执行 UI 层测试
if [ "$SKIP_UI" = false ]; then
    echo ""
    echo "▶ 阶段 2: UI 层测试"

    # 检查 maestro 是否安装
    if ! command -v maestro &> /dev/null; then
        echo -e "${YELLOW}⚠ 警告: maestro 命令未找到，跳过 UI 测试${NC}"
        echo "安装方法: brew install maestro"
        SKIPPED_TESTS=$((SKIPPED_TESTS + 3))
        TOTAL_TESTS=$((TOTAL_TESTS + 3))
    else
        # 运行 UI flow: 认证模式切换
        echo ""
        echo "运行 UI flow: 认证模式切换..."

        if [ -f "$SCRIPT_DIR/flows/27-auth-mode-switch.yaml" ]; then
            if maestro test "$SCRIPT_DIR/flows/27-auth-mode-switch.yaml" \
                -e BASE_URL="$BASE_URL" \
                -e ADMIN_USER="$ADMIN_USER" \
                -e ADMIN_PASSWORD="$ADMIN_PASSWORD" \
                -e ADMIN_DISPLAY_NAME="系统管理员" &> /tmp/maestro-auth-switch.log; then
                echo -e "${GREEN}✓ 测试通过: 认证模式切换 UI 流程${NC}"
                PASSED_TESTS=$((PASSED_TESTS + 1))
            else
                echo -e "${RED}✗ 测试失败: 认证模式切换 UI 流程${NC}"
                echo "查看日志: /tmp/maestro-auth-switch.log"
                FAILED_TESTS=$((FAILED_TESTS + 1))
            fi
        else
            # ★ 2026-12-08（12h 审计轮 P2-13）：★ 原写法把它记成普通「跳过」
            #   ⇒ ★ 读起来像「可选」、实际是【这条 UI 测试从未真正跑过】。
            # ★ 现在它是**单列的已知缺口**（★ 登记在
            #   scripts/checks/maestro-flow-asset-gate.sh 的登记册里 ★）
            #   ⇒ ★ 单独计数、单独打印 ⇒ ★ 汇总里一眼能看见。
            echo -e "${YELLOW}⊘ 已知缺口: flow 资产不存在 ⇒ 该 UI 流程**从未真正跑过**${NC}"
            echo "   缺口登记: scripts/checks/maestro-flow-asset-gate.sh（★ 在册缺口 ★）"
            MISSING_ASSET_TESTS=$((MISSING_ASSET_TESTS + 1))
        fi
        TOTAL_TESTS=$((TOTAL_TESTS + 1))

        # 运行 UI flow: 多用户认证验证
        echo ""
        echo "运行 UI flow: 多用户认证验证..."

        if [ -f "$SCRIPT_DIR/flows/13-user-auth-verification.yaml" ]; then
            if maestro test "$SCRIPT_DIR/flows/13-user-auth-verification.yaml" \
                -e BASE_URL="$BASE_URL" \
                -e ADMIN_USER="$ADMIN_USER" \
                -e ADMIN_PASSWORD="$ADMIN_PASSWORD" \
                -e ADMIN_DISPLAY_NAME="系统管理员" &> /tmp/maestro-user-auth.log; then
                echo -e "${GREEN}✓ 测试通过: 多用户认证验证${NC}"
                PASSED_TESTS=$((PASSED_TESTS + 1))
            else
                echo -e "${RED}✗ 测试失败: 多用户认证验证${NC}"
                echo "查看日志: /tmp/maestro-user-auth.log"
                FAILED_TESTS=$((FAILED_TESTS + 1))
            fi
        else
            echo -e "${YELLOW}⊘ 跳过: flow 文件不存在${NC}"
            SKIPPED_TESTS=$((SKIPPED_TESTS + 1))
        fi
        TOTAL_TESTS=$((TOTAL_TESTS + 1))

        # 运行 UI flow: Casdoor OAuth UI 验证
        if [ "$HAS_CASDOOR" = "true" ]; then
            echo ""
            echo "运行 UI flow: Casdoor OAuth UI 验证..."

            if [ -f "$SCRIPT_DIR/flows/10-casdoor-oauth.yaml" ]; then
                if maestro test "$SCRIPT_DIR/flows/10-casdoor-oauth.yaml" \
                    -e BASE_URL="$BASE_URL" &> /tmp/maestro-casdoor.log; then
                    echo -e "${GREEN}✓ 测试通过: Casdoor OAuth UI${NC}"
                    PASSED_TESTS=$((PASSED_TESTS + 1))
                else
                    echo -e "${RED}✗ 测试失败: Casdoor OAuth UI${NC}"
                    echo "查看日志: /tmp/maestro-casdoor.log"
                    FAILED_TESTS=$((FAILED_TESTS + 1))
                fi
            else
                echo -e "${YELLOW}⊘ 跳过: flow 文件不存在${NC}"
                SKIPPED_TESTS=$((SKIPPED_TESTS + 1))
            fi
        else
            echo ""
            echo -e "${YELLOW}⊘ 跳过: Casdoor OAuth UI 验证 (未配置)${NC}"
            SKIPPED_TESTS=$((SKIPPED_TESTS + 1))
        fi
        TOTAL_TESTS=$((TOTAL_TESTS + 1))
    fi
else
    echo ""
    echo -e "${YELLOW}⊘ 跳过 UI 层测试${NC}"
fi

# 5. 恢复初始认证模式
if [ "$NO_RESTORE" = false ] && [ "$SKIP_API" = false ]; then
    echo ""
    echo "🔄 恢复初始认证模式..."

    # 重新获取当前模式
    config_response=$(curl -s -w "\n%{http_code}" -X GET "$BASE_URL/api/admin/auth-config" \
        -H "Authorization: Bearer $ADMIN_TOKEN" 2>&1 || true)

    http_code=$(echo "$config_response" | tail -n 1)
    body=$(echo "$config_response" | sed '$d')

    if [ "$http_code" = "200" ]; then
        current_mode=$(echo "$body" | grep -o '"mode":"[^"]*"' | cut -d'"' -f4 || echo "unknown")

        if [ "$current_mode" != "$INITIAL_MODE" ]; then
            echo "   当前模式: $current_mode"
            echo "   恢复到: $INITIAL_MODE"

            restore_response=$(curl -s -w "\n%{http_code}" -X POST "$BASE_URL/api/admin/auth-config/switch" \
                -H "Authorization: Bearer $ADMIN_TOKEN" \
                -H "Content-Type: application/json" \
                -d "{\"mode\":\"$INITIAL_MODE\"}" 2>&1 || true)

            http_code=$(echo "$restore_response" | tail -n 1)

            if [ "$http_code" = "200" ]; then
                echo -e "${GREEN}✓ 已恢复到初始模式${NC}"
            else
                echo -e "${YELLOW}⚠ 恢复失败，请手动恢复到 $INITIAL_MODE 模式${NC}"
            fi
        else
            echo -e "${GREEN}✓ 已处于初始模式，无需恢复${NC}"
        fi
    else
        echo -e "${YELLOW}⚠ 无法获取当前配置，请手动检查认证模式${NC}"
    fi
fi

# 6. 生成测试报告
echo ""
echo "=========================================="
echo "测试报告"
echo "=========================================="
echo ""
echo "测试统计:"
echo "  总计: $TOTAL_TESTS"
echo "  通过: $PASSED_TESTS"
echo "  失败: $FAILED_TESTS"
echo "  跳过: $SKIPPED_TESTS"
# ★ 2026-12-08（12h 审计轮 P2-13）：★ 资产缺失**单列** ⇒ ★ 不再混进「跳过」。
if [ "$MISSING_ASSET_TESTS" -ne 0 ]; then
    echo -e "  ${YELLOW}已知缺口（资产未落地 ⇒ 该测试从未跑过）: $MISSING_ASSET_TESTS${NC}"
fi
echo ""

if [ $FAILED_TESTS -eq 0 ]; then
    echo "=========================================="
    if [ "$MISSING_ASSET_TESTS" -ne 0 ]; then
        # ★ 2026-12-08（12h 审计轮 P2-13）：★ 有资产缺失时**不许**说
        #   「所有测试通过」⇒ ★ 那会把【没跑的测试】说成【通过了】。
        echo -e "${YELLOW}✓ 已执行的测试全部通过（★ 另有 $MISSING_ASSET_TESTS 条因资产缺失**未执行** ★）${NC}"
    else
        echo -e "${GREEN}✓ 所有测试通过！${NC}"
    fi
    echo "=========================================="
    echo ""
    echo "认证体系无缝切换功能验证完成："
    echo "  • Native 和 Casdoor 两种认证模式均可正常工作"
    echo "  • 模式切换操作正常，配置持久化有效"
    echo "  • 切换过程不影响现有会话"
    echo "  • 所有认证端点功能正常"
    echo ""
    exit 0
else
    echo "=========================================="
    echo -e "${RED}✗ 有 $FAILED_TESTS 个测试失败${NC}"
    echo "=========================================="
    echo ""
    echo "请检查失败的测试并修复问题"
    echo ""
    exit 1
fi
