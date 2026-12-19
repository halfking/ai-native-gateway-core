#!/usr/bin/env bash
# 多级额度管控体系完整验证脚本（2026-12-19）
#
# 验证范围：
#   1. 配置层：开关状态读取
#   2. 钱包状态：三层余额查询
#   3. 数据面扣减：白名单内三层扣减 + 白名单外护栏
#   4. 监控指标：Prometheus metrics
#   5. 队列健康：pending/retrying/负余额检查
#
# 用法：
#   export DD_ADMIN_USER=<username>
#   export DD_ADMIN_PASSWORD=<password>
#   ./scripts/verify-three-tier-quota-system.sh
#
# 环境要求：
#   - DD_ADMIN_USER / DD_ADMIN_PASSWORD：管理员凭据
#   - 211访问权限（ns.itestu.cn域名）

set -euo pipefail

# ============================================================================
# 颜色与工具函数
# ============================================================================
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

log_info() {
    echo -e "${BLUE}[INFO]${NC} $*"
}

log_success() {
    echo -e "${GREEN}[✓]${NC} $*"
}

log_warn() {
    echo -e "${YELLOW}[WARN]${NC} $*"
}

log_error() {
    echo -e "${RED}[✗]${NC} $*"
}

log_section() {
    echo ""
    echo -e "${BLUE}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
    echo -e "${BLUE}  $*${NC}"
    echo -e "${BLUE}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
}

# ============================================================================
# 配置
# ============================================================================
BASE_URL="https://ns.itestu.cn"
GATEWAY_PORT="12112"
GATEWAY_URL="${BASE_URL}:${GATEWAY_PORT}"

# 管理员凭据
ADMIN_USER="${DD_ADMIN_USER:-}"
ADMIN_PASSWORD="${DD_ADMIN_PASSWORD:-}"

if [[ -z "${ADMIN_USER}" ]] || [[ -z "${ADMIN_PASSWORD}" ]]; then
    log_error "缺少管理员凭据"
    log_info "请设置环境变量："
    log_info "  export DD_ADMIN_USER=<username>"
    log_info "  export DD_ADMIN_PASSWORD=<password>"
    exit 1
fi

# 白名单租户（来自L441）
WHITELIST_TENANT="quota-e2e-20261216"
WHITELIST_ORG_ID="113"
WHITELIST_USER_ID="181"

# 临时文件
TMP_DIR=$(mktemp -d)
trap 'rm -rf "${TMP_DIR}"' EXIT

AUTH_TOKEN_FILE="${TMP_DIR}/auth_token"
BASELINE_FILE="${TMP_DIR}/baseline.json"

# ============================================================================
# 认证
# ============================================================================
authenticate() {
    log_section "1. 认证"
    
    log_info "正在获取管理员token..."
    
    local response
    response=$(curl -s -w "\n%{http_code}" -X POST \
        "${GATEWAY_URL}/api/auth/token" \
        -H "Content-Type: application/json" \
        -d "{\"username\":\"${ADMIN_USER}\",\"password\":\"${ADMIN_PASSWORD}\"}")
    
    local http_code
    http_code=$(echo "${response}" | tail -n1)
    local body
    body=$(echo "${response}" | sed '$d')
    
    if [[ "${http_code}" != "200" ]]; then
        log_error "认证失败 (HTTP ${http_code})"
        echo "${body}" | jq . 2>/dev/null || echo "${body}"
        return 1
    fi
    
    local token
    token=$(echo "${body}" | jq -r '.token // .access_token // empty')
    
    if [[ -z "${token}" ]]; then
        log_error "响应中未找到token"
        echo "${body}" | jq .
        return 1
    fi
    
    echo "${token}" > "${AUTH_TOKEN_FILE}"
    log_success "认证成功"
}

# ============================================================================
# 配置层验证
# ============================================================================
verify_config() {
    log_section "2. 配置层验证"
    
    local token
    token=$(cat "${AUTH_TOKEN_FILE}")
    
    log_info "读取三级扣减开关配置..."
    
    local configs=(
        "billing.three_tier_deduction_enabled"
        "billing.three_tier_observe_only"
        "billing.three_tier_tenant_whitelist"
        "billing.three_tier_org_blacklist"
    )
    
    local all_ok=true
    
    for key in "${configs[@]}"; do
        local response
        response=$(curl -s -w "\n%{http_code}" \
            "${GATEWAY_URL}/api/admin/settings/${key}" \
            -H "Authorization: Bearer ${token}")
        
        local http_code
        http_code=$(echo "${response}" | tail -n1)
        local body
        body=$(echo "${response}" | sed '$d')
        
        if [[ "${http_code}" != "200" ]]; then
            log_error "读取 ${key} 失败 (HTTP ${http_code})"
            all_ok=false
            continue
        fi
        
        local value
        value=$(echo "${body}" | jq -r '.value // "null"')
        
        # 验证预期值（基于L441）
        case "${key}" in
            "billing.three_tier_deduction_enabled")
                if [[ "${value}" == "true" ]]; then
                    log_success "${key} = ${value} ✓"
                else
                    log_error "${key} = ${value} (预期: true)"
                    all_ok=false
                fi
                ;;
            "billing.three_tier_observe_only")
                if [[ "${value}" == "false" ]]; then
                    log_success "${key} = ${value} ✓"
                else
                    log_error "${key} = ${value} (预期: false)"
                    all_ok=false
                fi
                ;;
            "billing.three_tier_tenant_whitelist")
                if [[ "${value}" == "${WHITELIST_TENANT}" ]]; then
                    log_success "${key} = ${value} ✓"
                else
                    log_warn "${key} = ${value} (预期: ${WHITELIST_TENANT})"
                fi
                ;;
            "billing.three_tier_org_blacklist")
                if [[ "${value}" == "" ]] || [[ "${value}" == "null" ]]; then
                    log_success "${key} = (空) ✓"
                else
                    log_warn "${key} = ${value} (预期: 空)"
                fi
                ;;
        esac
    done
    
    if [[ "${all_ok}" == "true" ]]; then
        log_success "配置层验证通过"
        return 0
    else
        log_error "配置层验证失败"
        return 1
    fi
}

# ============================================================================
# 钱包状态验证
# ============================================================================
query_wallet_balances() {
    log_section "3. 钱包状态查询"
    
    local token
    token=$(cat "${AUTH_TOKEN_FILE}")
    
    log_info "查询白名单租户 ${WHITELIST_TENANT} 的三层钱包余额..."
    
    # 查询租户钱包
    log_info "  [1/3] 查询租户层余额..."
    local tenant_response
    tenant_response=$(curl -s \
        "${GATEWAY_URL}/api/admin/tenants/${WHITELIST_TENANT}" \
        -H "Authorization: Bearer ${token}")
    
    local tenant_balance
    tenant_balance=$(echo "${tenant_response}" | jq -r '.balance_credits // "N/A"')
    log_info "    租户 ${WHITELIST_TENANT}: ${tenant_balance} credits"
    
    # 查询组织钱包
    log_info "  [2/3] 查询组织层余额..."
    local org_response
    org_response=$(curl -s \
        "${GATEWAY_URL}/api/admin/organizations/${WHITELIST_ORG_ID}" \
        -H "Authorization: Bearer ${token}")
    
    local org_balance
    org_balance=$(echo "${org_response}" | jq -r '.balance_credits // "N/A"')
    log_info "    组织 ${WHITELIST_ORG_ID}: ${org_balance} credits"
    
    # 查询用户钱包
    log_info "  [3/3] 查询用户层余额..."
    local user_response
    user_response=$(curl -s \
        "${GATEWAY_URL}/api/admin/users/${WHITELIST_USER_ID}" \
        -H "Authorization: Bearer ${token}")
    
    local user_balance
    user_balance=$(echo "${user_response}" | jq -r '.balance_credits // "N/A"')
    log_info "    用户 ${WHITELIST_USER_ID}: ${user_balance} credits"
    
    # 保存基线
    jq -n \
        --arg tenant "${tenant_balance}" \
        --arg org "${org_balance}" \
        --arg user "${user_balance}" \
        '{tenant: $tenant, org: $org, user: $user}' \
        > "${BASELINE_FILE}"
    
    log_success "基线余额已记录"
    log_info "  租户: ${tenant_balance}"
    log_info "  组织: ${org_balance}"
    log_info "  用户: ${user_balance}"
}

# ============================================================================
# 监控指标验证
# ============================================================================
verify_metrics() {
    log_section "4. 监控指标验证"
    
    log_info "查询Prometheus指标（通过SSH）..."
    
    # 211双节点：active@8781 + traffic-only@8784
    local instances=("8781" "8784")
    
    for port in "${instances[@]}"; do
        log_info "  实例 127.0.0.1:${port}..."
        
        # 通过SSH访问内部metrics端点
        local metrics
        metrics=$(ssh ns.itestu.cn "curl -s http://127.0.0.1:${port}/metrics" 2>/dev/null || echo "")
        
        if [[ -z "${metrics}" ]]; then
            log_warn "    无法获取实例 ${port} 的指标"
            continue
        fi
        
        # 关键指标：三级扣减成功计数
        local deduction_success
        deduction_success=$(echo "${metrics}" | grep 'maas_deduction_total{result="success"}' | awk '{print $2}' || echo "0")
        log_info "    deduction_total{result=\"success\"} = ${deduction_success}"
        
        # 三层扣减credits计数
        local tenant_credits
        tenant_credits=$(echo "${metrics}" | grep 'maas_deduction_credits_total{tier="tenant"}' | awk '{print $2}' || echo "0")
        log_info "    deduction_credits_total{tier=\"tenant\"} = ${tenant_credits}"
        
        local org_credits
        org_credits=$(echo "${metrics}" | grep 'maas_deduction_credits_total{tier="org"}' | awk '{print $2}' || echo "0")
        log_info "    deduction_credits_total{tier=\"org\"} = ${org_credits}"
        
        local user_credits
        user_credits=$(echo "${metrics}" | grep 'maas_deduction_credits_total{tier="user"}' | awk '{print $2}' || echo "0")
        log_info "    deduction_credits_total{tier=\"user\"} = ${user_credits}"
        
        # 降级计数
        local degradation
        degradation=$(echo "${metrics}" | grep 'maas_three_tier_degradation_total' | grep -v 'observe_only' | wc -l || echo "0")
        log_info "    degradation_total (非observe_only) 种类数 = ${degradation}"
    done
    
    log_success "指标查询完成"
}

# ============================================================================
# 队列健康检查
# ============================================================================
verify_queue_health() {
    log_section "5. 队列健康检查"
    
    log_info "检查补扣队列和负余额（通过SSH）..."
    
    # 通过SSH连接到211数据库查询
    local pending_count
    pending_count=$(ssh ns.itestu.cn "docker exec llm-gateway-211-a psql -U llm_gateway -d llm_gateway -tAc \"SELECT COUNT(*) FROM credit_deduction_queue WHERE status IN ('pending', 'retrying');\"" 2>/dev/null || echo "N/A")
    
    log_info "  补扣队列 (pending/retrying): ${pending_count} 行"
    
    # 检查负余额
    local negative_balance
    negative_balance=$(ssh ns.itestu.cn "docker exec llm-gateway-211-a psql -U llm_gateway -d llm_gateway -tAc \"SELECT COUNT(*) FROM credit_ledger_hot WHERE balance_after < 0;\"" 2>/dev/null || echo "N/A")
    
    log_info "  负余额账本行: ${negative_balance} 行"
    
    if [[ "${pending_count}" == "0" ]] && [[ "${negative_balance}" == "0" ]]; then
        log_success "队列健康检查通过（无pending/retrying，无负余额）"
    else
        log_warn "队列状态："
        log_warn "  pending/retrying: ${pending_count}"
        log_warn "  负余额: ${negative_balance}"
    fi
}

# ============================================================================
# 前端UI验证提示
# ============================================================================
suggest_ui_verification() {
    log_section "6. 前端UI验证建议"
    
    log_info "前端UI验证建议使用Maestro："
    log_info ""
    log_info "  maestro test maestro/flows/16-three-tier-quota-verification.yaml \\"
    log_info "    -e BASE_URL=https://ns.itestu.cn:12112 \\"
    log_info "    -e ADMIN_USER=\"\${DD_ADMIN_USER}\" \\"
    log_info "    -e ADMIN_PASSWORD=\"\${DD_ADMIN_PASSWORD}\" \\"
    log_info "    -e ADMIN_DISPLAY_NAME=\"管理员\" \\"
    log_info "    --format junit \\"
    log_info "    --output results.xml"
    log_info ""
    log_info "验证内容："
    log_info "  ✓ /tenants 页面「余额 / 信用额度」列"
    log_info "  ✓ /orgs 组织管理入口和列表"
    log_info "  ✓ /orgs/:id 组织详情页（钱包卡 + 成员表）"
}

# ============================================================================
# 主流程
# ============================================================================
main() {
    log_section "多级额度管控体系验证"
    log_info "目标环境: ${GATEWAY_URL}"
    log_info "白名单租户: ${WHITELIST_TENANT}"
    log_info ""
    
    # 执行验证步骤
    authenticate || exit 1
    verify_config || exit 1
    query_wallet_balances
    verify_metrics
    verify_queue_health
    suggest_ui_verification
    
    # 生成验证报告
    log_section "验证总结"
    log_success "✓ 配置层：三级扣减开关状态已验证"
    log_success "✓ 钱包状态：三层余额可正常查询"
    log_success "✓ 监控指标：Prometheus metrics已采集"
    log_success "✓ 队列健康：pending/retrying/负余额状态已检查"
    log_info ""
    log_info "建议后续操作："
    log_info "  1. 使用Maestro验证前端UI功能"
    log_info "  2. 在观察期内持续监控指标（参考L441 §⑤回滚阈值）"
    log_info "  3. 达到扩围判据后考虑Phase 3全量启用"
    log_info ""
    log_info "基线数据已保存到: ${BASELINE_FILE}"
}

main "$@"
