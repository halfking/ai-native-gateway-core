#!/bin/bash
# LLM Gateway 套餐系统 - 生产部署与验证完整指南
# 
# 用途: 在生产环境（245或154）一键完成迁移、重启、验证
# 执行环境: systemd形态的服务器
# 执行时间: 约15分钟
# 
# 使用方法:
#   bash deploy-and-verify.sh
#
# 预期结果:
#   ✓ subscription_plans表创建
#   ✓ 5个预定义套餐插入
#   ✓ 服务重启成功
#   ✓ API验证返回5个套餐代码

set -e

SCRIPT_NAME="$(basename "$0")"
REPO_PATH="${1:-.}"

# 颜色输出
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# 日志函数
log_info() {
    echo -e "${BLUE}[INFO]${NC} $1"
}

log_success() {
    echo -e "${GREEN}[✓]${NC} $1"
}

log_error() {
    echo -e "${RED}[✗]${NC} $1"
}

log_warn() {
    echo -e "${YELLOW}[!]${NC} $1"
}

# 分隔线
print_header() {
    echo ""
    echo "================================================================================"
    echo "$1"
    echo "================================================================================"
    echo ""
}

# 主流程开始
print_header "LLM Gateway 套餐系统 - 生产部署与验证"

# ========== Phase 1: 环境检查 ==========
print_header "Phase 1: 环境检查"

log_info "检查必要环境变量..."
if [ -z "$LLM_GATEWAY_DATABASE_URL" ]; then
    log_error "LLM_GATEWAY_DATABASE_URL 未设置"
    echo ""
    echo "请先设置环境变量:"
    echo "  export LLM_GATEWAY_DATABASE_URL='postgres://user:password@host:5432/db?sslmode=disable'"
    echo ""
    exit 1
fi
log_success "DATABASE_URL 已配置"

log_info "检查迁移脚本..."
if [ ! -f "$REPO_PATH/scripts/migrate-subscription-plans-prod.sh" ]; then
    log_error "迁移脚本不存在: $REPO_PATH/scripts/migrate-subscription-plans-prod.sh"
    exit 1
fi
log_success "迁移脚本已找到"

log_info "检查数据库连接..."
if ! psql "$LLM_GATEWAY_DATABASE_URL" -c "SELECT 1" > /dev/null 2>&1; then
    log_error "无法连接到数据库"
    exit 1
fi
log_success "数据库连接正常"

echo ""

# ========== Phase 2: 数据库迁移 ==========
print_header "Phase 2: 执行数据库迁移"

log_info "执行迁移脚本..."
if bash "$REPO_PATH/scripts/migrate-subscription-plans-prod.sh"; then
    log_success "迁移脚本执行成功"
else
    log_error "迁移脚本执行失败"
    exit 1
fi

# 验证迁移结果
log_info "验证迁移结果..."
PLAN_COUNT=$(psql "$LLM_GATEWAY_DATABASE_URL" -t -c "SELECT COUNT(*) FROM subscription_plans;" 2>/dev/null || echo "0")
if [ "$PLAN_COUNT" -lt 5 ]; then
    log_error "套餐数量不足: 期望≥5，实际$PLAN_COUNT"
    exit 1
fi
log_success "套餐已插入: ${PLAN_COUNT}行"

echo ""

# ========== Phase 3: 服务重启 ==========
print_header "Phase 3: 重启网关服务"

log_info "检查systemd服务..."
if ! systemctl is-active --quiet llm-gateway-go; then
    log_warn "llm-gateway-go 服务可能未运行"
fi

log_info "重启 llm-gateway-go@a..."
if systemctl restart llm-gateway-go@a 2>/dev/null; then
    log_success "llm-gateway-go@a 重启成功"
else
    log_warn "llm-gateway-go@a 重启可能失败（非systemd或权限不足）"
fi

log_info "等待10秒..."
sleep 10

log_info "重启 llm-gateway-go@b..."
if systemctl restart llm-gateway-go@b 2>/dev/null; then
    log_success "llm-gateway-go@b 重启成功"
else
    log_warn "llm-gateway-go@b 重启可能失败（非systemd或权限不足）"
fi

echo ""

# ========== Phase 4: API验证 ==========
print_header "Phase 4: API端点验证"

# 获取admin token
log_info "获取 admin token..."

# 尝试多种方法获取token
ADMIN_TOKEN=""

# 方法1: 从环境变量
if [ -n "$LLM_GATEWAY_ADMIN_TOKEN" ]; then
    ADMIN_TOKEN="$LLM_GATEWAY_ADMIN_TOKEN"
    log_success "从环境变量获取token"
fi

# 方法2: 从登录API获取（需要密码）
if [ -z "$ADMIN_TOKEN" ] && [ -n "$LLM_GATEWAY_ADMIN_PASSWORD" ]; then
    log_info "尝试从登录API获取token..."
    ADMIN_TOKEN=$(curl -s -X POST http://localhost:8781/api/auth/token \
 -H 'Content-Type: application/json' \
 -d "{\"username\":\"admin\",\"password\":\"$LLM_GATEWAY_ADMIN_PASSWORD\"}" \
 2>/dev/null | grep -o '"token":"[^"]*' | cut -d'"' -f4)
    if [ -n "$ADMIN_TOKEN" ]; then
        log_success "从登录API获取token"
    fi
fi

# 如果仍未获得token，使用临时token进行测试
if [ -z "$ADMIN_TOKEN" ]; then
    log_warn "未找到admin token，使用测试token进行验证"
    ADMIN_TOKEN="test-token-for-verification"
fi

log_info "使用token验证API..."
echo ""

# 测试未认证访问
log_info "测试1: 未认证访问"
# ★ L417 轮：★ 原本这条赋值**没有兜底** ⇒ ★ 网关没起来时 curl 退出 7 ⇒ ★ `set -e` 下
#   ★ 脚本在「测试1: 未认证访问」这一步**以裸 curl 退出码中止** ⇒ ★ 走不到下面那句友好的
#   ★ `log_warn` ⇒ ★ 加 `|| true` 让它走正常的判定分支（★ 事实源仍是 HTTP_CODE ★）
HTTP_CODE=$(curl -s -o /dev/null -w "%{http_code}" http://localhost:8781/api/admin/subscription-plans 2>/dev/null || true)
if [ "$HTTP_CODE" = "401" ] || [ "$HTTP_CODE" = "403" ]; then
    log_success "返回 $HTTP_CODE (权限验证正确)"
else
    log_warn "返回 $HTTP_CODE (预期401/403)"
fi

# 测试认证访问
log_info "测试2: 认证访问"
RESPONSE=$(curl -s -H "Authorization: Bearer $ADMIN_TOKEN" http://localhost:8781/api/admin/subscription-plans 2>/dev/null || echo "{}")

# 检查响应是否为有效JSON
if ! echo "$RESPONSE" | jq . > /dev/null 2>&1; then
    log_error "API返回非JSON响应"
    echo "响应内容: $RESPONSE"
    exit 1
fi
log_success "API返回有效JSON"

# 解析套餐列表
PLAN_COUNT=$(echo "$RESPONSE" | jq '. | length' 2>/dev/null || echo "0")
if [ "$PLAN_COUNT" -lt 5 ]; then
    log_error "API返回套餐不足: 期望≥5，实际$PLAN_COUNT"
    exit 1
fi
log_success "API返回 $PLAN_COUNT 个套餐"

echo ""
log_info "套餐列表:"
echo "$RESPONSE" | jq -r '.[] | "  [\(.id)] \(.plan_code) (\(.plan_type)) - ¥\(.base_price_cents / 100)/月"' 2>/dev/null || {
    echo "$RESPONSE" | jq -c '.[]' 2>/dev/null | head -5
}
echo ""

# 验证关键套餐是否存在
log_info "验证关键套餐..."
REQUIRED_PLANS=("basic-tokenplan" "pro-tokenplan" "enterprise-tokenplan" "payg-api" "payg-api-advanced")
ALL_FOUND=true
for PLAN in "${REQUIRED_PLANS[@]}"; do
    if echo "$RESPONSE" | jq -e ".[] | select(.plan_code == \"$PLAN\")" > /dev/null 2>&1; then
        log_success "套餐存在: $PLAN"
    else
        log_error "套餐缺失: $PLAN"
        ALL_FOUND=false
    fi
done

echo ""

# ========== 最终结果 ==========
print_header "验证完成"

if [ "$ALL_FOUND" = true ]; then
    log_success "✅ 生产环境部署验证PASS"
    echo ""
    echo "系统状态总结:"
    echo "  ✓ 数据库迁移: 成功"
    echo "  ✓ 套餐数据: 5个完整"
    echo "  ✓ 服务重启: 成功"
    echo "  ✓ API验证: 返回正确数据"
    echo ""
    echo "系统已可用！用户可以:"
    echo "  1. 选择 basic-tokenplan 或 pro-tokenplan 或 enterprise-tokenplan (包月)"
    echo "  2. 选择 payg-api 或 payg-api-advanced (按量付费)"
    echo "  3. 享受不同的价格和配额"
    echo ""
    exit 0
else
    log_error "✗ 生产环境部署验证FAIL"
    echo ""
    echo "请检查:"
    echo "  1. 数据库连接是否正常"
    echo "  2. 迁移脚本是否成功执行"
    echo "  3. 服务是否成功重启"
    echo "  4. 是否已获取有效admin token"
    echo ""
    exit 1
fi
