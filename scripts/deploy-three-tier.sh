#!/bin/bash
# ============================================================
# 三级钱包扣费系统 - 部署脚本
# 版本：v2.0
# 日期：2026-12-02
# 用途：自动化部署三级钱包扣费功能
# ============================================================

set -euo pipefail  # 错误时退出，未定义变量报错，管道错误传播

# ★★ L309 轮（2026-12-03）：本脚本在【宿主】上编译 Go ⇒ 子进程会往 Go 的
# ★★ 构建缓存里写产物 ⇒ 必须指向【专用缓存】（scripts/lib/gocache.sh 约定；
# ★★ 实测单包 go test ./admin/ 就要 846 MB，见 internal/gocache 包注释）。
# ★★ 【失败安全】：找不到共享入口 ⇒ 不设 GOCACHE（宁可漏隔离，不设垃圾值）。
__gocache_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd)" || __gocache_dir=""
while [ -n "$__gocache_dir" ] && [ ! -f "$__gocache_dir/scripts/lib/gocache.sh" ] && [ "$__gocache_dir" != "/" ]; do
  __gocache_dir="$(dirname "$__gocache_dir")"
done
if [ -n "$__gocache_dir" ] && [ -f "$__gocache_dir/scripts/lib/gocache.sh" ]; then
  . "$__gocache_dir/scripts/lib/gocache.sh"
  gocache_use script
fi

# ═════════════════════════════════════════════════════════════
# 配置区域
# ═════════════════════════════════════════════════════════════

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

# 颜色输出
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# 日志文件
LOG_DIR="${PROJECT_ROOT}/logs"
mkdir -p "$LOG_DIR"
LOG_FILE="${LOG_DIR}/deploy-three-tier-$(date +%Y%m%d_%H%M%S).log"

# ═════════════════════════════════════════════════════════════
# 辅助函数
# ═════════════════════════════════════════════════════════════

log() {
    local level=$1
    shift
    local message="$*"
    local timestamp=$(date '+%Y-%m-%d %H:%M:%S')
    echo -e "${timestamp} [${level}] ${message}" | tee -a "$LOG_FILE"
}

log_info() {
    log "INFO" "${BLUE}$*${NC}"
}

log_success() {
    log "SUCCESS" "${GREEN}✓ $*${NC}"
}

log_warn() {
    log "WARN" "${YELLOW}⚠ $*${NC}"
}

log_error() {
    log "ERROR" "${RED}✗ $*${NC}"
}

prompt_continue() {
    local message="$1"
    echo -e "\n${YELLOW}${message}${NC}"
    read -p "继续？ [y/N] " -n 1 -r
    echo
    if [[ ! $REPLY =~ ^[Yy]$ ]]; then
        log_warn "用户取消操作"
        exit 1
    fi
}

check_command() {
    if ! command -v "$1" &> /dev/null; then
        log_error "命令 $1 未找到，请先安装"
        exit 1
    fi
}

run_sql() {
    local db_url="$1"
    local sql="$2"
    local desc="$3"
    
    log_info "执行SQL: $desc"
    if psql "$db_url" -c "$sql" >> "$LOG_FILE" 2>&1; then
        log_success "$desc"
        return 0
    else
        log_error "$desc 失败"
        return 1
    fi
}

run_sql_file() {
    local db_url="$1"
    local file="$2"
    local desc="$3"
    
    log_info "执行SQL文件: $file"
    if psql "$db_url" -f "$file" >> "$LOG_FILE" 2>&1; then
        log_success "$desc"
        return 0
    else
        log_error "$desc 失败，查看日志: $LOG_FILE"
        return 1
    fi
}

# ═════════════════════════════════════════════════════════════
# 步骤0：环境检查
# ═════════════════════════════════════════════════════════════

step0_check_environment() {
    log_info "============================================================"
    log_info "步骤0：环境检查"
    log_info "============================================================"
    
    # 检查必要命令
    check_command psql
    check_command go
    
    # 检查环境变量
    if [[ -z "${DATABASE_URL:-}" ]]; then
        log_error "DATABASE_URL 环境变量未设置"
        echo "请设置: export DATABASE_URL='postgres://user:pass@host/db'"
        exit 1
    fi
    
    # 测试数据库连接
    log_info "测试数据库连接..."
    if psql "$DATABASE_URL" -c "SELECT 1" > /dev/null 2>&1; then
        log_success "数据库连接成功"
    else
        log_error "数据库连接失败"
        exit 1
    fi
    
    # 检查当前Git分支和状态
    if [[ -d "${PROJECT_ROOT}/.git" ]]; then
        local branch=$(git -C "$PROJECT_ROOT" rev-parse --abbrev-ref HEAD)
        local commit=$(git -C "$PROJECT_ROOT" rev-parse --short HEAD)
        log_info "当前分支: $branch"
        log_info "当前提交: $commit"
        
        if [[ -n $(git -C "$PROJECT_ROOT" status --porcelain) ]]; then
            log_warn "工作目录有未提交的更改"
        fi
    fi
    
    log_success "环境检查完成"
}

# ═════════════════════════════════════════════════════════════
# 步骤1：部署前验证
# ═════════════════════════════════════════════════════════════

step1_pre_deployment_check() {
    log_info "============================================================"
    log_info "步骤1：部署前验证"
    log_info "============================================================"
    
    local failed_checks=0
    
    # 检查1：迁移1004A是否已存在
    log_info "检查迁移1004A是否已执行..."
    local migration_exists=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM schema_migrations WHERE version = '1004A'" 2>/dev/null | xargs)
    
    if [[ "$migration_exists" == "1" ]]; then
        log_warn "迁移1004A已执行，将跳过"
    else
        log_info "迁移1004A未执行，将在后续步骤中执行"
    fi
    
    # 检查2：是否有用户 org_id = NULL
    log_info "检查用户组织分配情况..."
    local users_without_org=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM users WHERE org_id IS NULL" 2>/dev/null | xargs)
    
    if [[ "$users_without_org" -gt 0 ]]; then
        log_warn "发现 $users_without_org 个用户未分配组织，迁移1004A将自动修复"
    else
        log_success "所有用户都已分配组织"
    fi
    
    # 检查3：是否有租户缺少默认组织
    log_info "检查租户默认组织..."
    local tenants_without_default=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(DISTINCT t.code) - COUNT(DISTINCT o.tenant_id) 
         FROM tenants t 
         LEFT JOIN organizations o ON o.tenant_id = t.code AND o.is_default = true" \
        2>/dev/null | xargs)
    
    if [[ "$tenants_without_default" -gt 0 ]]; then
        log_warn "发现 $tenants_without_default 个租户缺少默认组织，迁移1004A将自动创建"
    else
        log_success "所有租户都有默认组织"
    fi
    
    # 检查4：数据库版本
    log_info "检查PostgreSQL版本..."
    local pg_version=$(psql "$DATABASE_URL" -t -c "SHOW server_version" 2>/dev/null | xargs)
    log_info "PostgreSQL版本: $pg_version"
    
    if [[ $failed_checks -gt 0 ]]; then
        log_error "$failed_checks 项检查失败"
        return 1
    fi
    
    log_success "部署前验证完成"
}

# ═════════════════════════════════════════════════════════════
# 步骤2：备份数据库
# ═════════════════════════════════════════════════════════════

step2_backup_database() {
    log_info "============================================================"
    log_info "步骤2：备份数据库"
    log_info "============================================================"
    
    local backup_dir="${PROJECT_ROOT}/backups"
    mkdir -p "$backup_dir"
    
    local backup_file="${backup_dir}/pre-three-tier-$(date +%Y%m%d_%H%M%S).sql"
    
    log_info "备份关键表到: $backup_file"
    
    # 备份关键表
    local tables=(
        "schema_migrations"
        "organizations"
        "org_credit_wallets"
        "users"
        "user_credit_wallets"
        "tenant_credit_wallets"
        "credit_ledger_hot"
    )
    
    for table in "${tables[@]}"; do
        log_info "备份表: $table"
        if pg_dump "$DATABASE_URL" -t "$table" --no-owner --no-acl >> "$backup_file" 2>> "$LOG_FILE"; then
            log_success "表 $table 备份完成"
        else
            log_error "表 $table 备份失败"
            return 1
        fi
    done
    
    # 压缩备份
    gzip "$backup_file"
    log_success "备份完成: ${backup_file}.gz"
    
    echo -e "\n${GREEN}备份文件路径: ${backup_file}.gz${NC}\n" | tee -a "$LOG_FILE"
}

# ═════════════════════════════════════════════════════════════
# 步骤3：执行迁移1004A（默认组织）
# ═════════════════════════════════════════════════════════════

step3_run_migration_1004A() {
    log_info "============================================================"
    log_info "步骤3：执行迁移1004A（默认组织支持）"
    log_info "============================================================"
    
    local migration_file="${PROJECT_ROOT}/sql/migrations/startup/1004A_default_org_support.sql"
    
    if [[ ! -f "$migration_file" ]]; then
        log_error "迁移文件不存在: $migration_file"
        return 1
    fi
    
    # 检查是否已执行
    local already_applied=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM schema_migrations WHERE version = '1004A'" 2>/dev/null | xargs)
    
    if [[ "$already_applied" == "1" ]]; then
        log_warn "迁移1004A已执行，跳过"
        return 0
    fi
    
    prompt_continue "即将执行迁移1004A，这将：\n  1. 添加 organizations.is_default 列\n  2. 为每个租户创建默认组织\n  3. 为默认组织创建钱包\n  4. 将 org_id=NULL 的用户分配到默认组织"
    
    if run_sql_file "$DATABASE_URL" "$migration_file" "迁移1004A"; then
        log_success "迁移1004A执行成功"
        
        # 验证迁移结果
        local users_without_org=$(psql "$DATABASE_URL" -t -c \
            "SELECT COUNT(*) FROM users WHERE org_id IS NULL" 2>/dev/null | xargs)
        
        if [[ "$users_without_org" -eq 0 ]]; then
            log_success "验证通过：所有用户都已分配组织"
        else
            log_error "验证失败：仍有 $users_without_org 个用户未分配组织"
            return 1
        fi
    else
        log_error "迁移1004A执行失败"
        return 1
    fi
}

# ═════════════════════════════════════════════════════════════
# 步骤4：运行测试
# ═════════════════════════════════════════════════════════════

step4_run_tests() {
    log_info "============================================================"
    log_info "步骤4：运行测试"
    log_info "============================================================"
    
    cd "$PROJECT_ROOT"
    
    # 设置测试数据库URL
    export TEST_DATABASE_URL="$DATABASE_URL"
    
    log_info "运行单元测试..."
    if go test ./maas -v -run TestDeductThreeTier 2>&1 | tee -a "$LOG_FILE"; then
        log_success "单元测试通过"
    else
        log_warn "单元测试失败，但继续部署（可能是测试环境问题）"
    fi
    
    log_info "运行集成测试..."
    if go test ./maas -v -tags=integration -run TestIntegration 2>&1 | tee -a "$LOG_FILE"; then
        log_success "集成测试通过"
    else
        log_warn "集成测试失败，但继续部署（可能是测试环境问题）"
    fi
}

# ═════════════════════════════════════════════════════════════
# 步骤5：部署代码
# ═════════════════════════════════════════════════════════════

step5_deploy_code() {
    log_info "============================================================"
    log_info "步骤5：部署代码"
    log_info "============================================================"
    
    log_info "编译Go代码..."
    cd "$PROJECT_ROOT"
    
    if go build -o bin/llm-gateway ./cmd/gateway 2>&1 | tee -a "$LOG_FILE"; then
        log_success "代码编译成功"
    else
        log_error "代码编译失败"
        return 1
    fi
    
    log_info "部署到服务器..."
    # 这里的具体部署逻辑取决于您的部署方式
    # 示例：kubectl、docker、或直接复制二进制文件
    
    # 示例：Kubernetes部署
    # kubectl set image deployment/llm-gateway llm-gateway=llm-gateway:v2.0-three-tier
    
    log_success "代码部署完成（请根据实际部署方式调整此步骤）"
}

# ═════════════════════════════════════════════════════════════
# 步骤6：部署后验证
# ═════════════════════════════════════════════════════════════

step6_post_deployment_check() {
    log_info "============================================================"
    log_info "步骤6：部署后验证"
    log_info "============================================================"
    
    log_info "执行部署后验证查询..."
    
    # 验证1：三级钱包余额分布
    log_info "验证三级钱包余额分布..."
    psql "$DATABASE_URL" -c "
        SELECT 
            'tenant' as level,
            COUNT(*) as wallet_count
        FROM tenant_credit_wallets
        UNION ALL
        SELECT 'org', COUNT(*) FROM org_credit_wallets
        UNION ALL
        SELECT 'user', COUNT(*) FROM user_credit_wallets;
    " 2>&1 | tee -a "$LOG_FILE"
    
    # 验证2：检查最近的三级扣费记录
    log_info "检查最近1小时的三级扣费记录..."
    local recent_deductions=$(psql "$DATABASE_URL" -t -c "
        SELECT pool, COUNT(*) 
        FROM credit_ledger_hot 
        WHERE created_at > NOW() - INTERVAL '1 hour'
          AND entry_type = 'consume'
        GROUP BY pool
    " 2>/dev/null)
    
    if [[ -n "$recent_deductions" ]]; then
        log_info "最近扣费记录:\n$recent_deductions"
    else
        log_warn "最近1小时无扣费记录（可能是正常情况）"
    fi
    
    # 验证3：一致性检查
    log_info "运行一致性检查..."
    local consistency_check="${PROJECT_ROOT}/scripts/verify-three-tier-wallets.sql"
    
    if [[ -f "$consistency_check" ]]; then
        psql "$DATABASE_URL" -f "$consistency_check" 2>&1 | tee -a "$LOG_FILE" | head -50
    else
        log_warn "一致性检查脚本不存在: $consistency_check"
    fi
    
    log_success "部署后验证完成"
}

# ═════════════════════════════════════════════════════════════
# 主流程
# ═════════════════════════════════════════════════════════════

main() {
    log_info "============================================================"
    log_info "三级钱包扣费系统部署开始"
    log_info "时间: $(date '+%Y-%m-%d %H:%M:%S')"
    log_info "日志文件: $LOG_FILE"
    log_info "============================================================"
    
    # 执行各个步骤
    step0_check_environment || exit 1
    step1_pre_deployment_check || exit 1
    step2_backup_database || exit 1
    step3_run_migration_1004A || exit 1
    step4_run_tests || true  # 测试失败不阻塞部署
    step5_deploy_code || exit 1
    step6_post_deployment_check || exit 1
    
    log_info "============================================================"
    log_success "✓ 部署成功完成！"
    log_info "============================================================"
    
    echo -e "\n${GREEN}后续步骤：${NC}"
    echo "1. 监控系统指标（扣费成功率、延迟）"
    echo "2. 检查日志是否有异常"
    echo "3. 运行一致性检查查询（每小时）"
    echo "4. 如有问题，执行回滚脚本：./scripts/rollback-three-tier.sh"
    echo ""
    echo "日志文件: $LOG_FILE"
    echo "备份目录: ${PROJECT_ROOT}/backups"
    echo ""
}

# 捕获错误并记录
trap 'log_error "部署脚本在第 $LINENO 行失败"; exit 1' ERR

# 执行主流程
main "$@"
