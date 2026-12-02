#!/bin/bash
# ============================================================
# 三级钱包扣费系统 - 回滚脚本
# 版本：v2.0
# 日期：2026-12-02
# 用途：紧急回滚三级钱包扣费功能
# 警告：此脚本会回滚数据库Schema和代码，请谨慎使用
# ============================================================

set -euo pipefail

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
NC='\033[0m'

# 日志文件
LOG_DIR="${PROJECT_ROOT}/logs"
mkdir -p "$LOG_DIR"
LOG_FILE="${LOG_DIR}/rollback-three-tier-$(date +%Y%m%d_%H%M%S).log"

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
    echo -e "\n${RED}${message}${NC}"
    read -p "确认继续？输入 'ROLLBACK' 确认: " -r
    echo
    if [[ "$REPLY" != "ROLLBACK" ]]; then
        log_warn "用户取消回滚操作"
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

# ═════════════════════════════════════════════════════════════
# 步骤0：回滚前检查
# ═════════════════════════════════════════════════════════════

step0_pre_rollback_check() {
    log_info "============================================================"
    log_info "步骤0：回滚前检查"
    log_info "============================================================"
    
    # 检查环境变量
    if [[ -z "${DATABASE_URL:-}" ]]; then
        log_error "DATABASE_URL 环境变量未设置"
        exit 1
    fi
    
    # 测试数据库连接
    log_info "测试数据库连接..."
    if ! psql "$DATABASE_URL" -c "SELECT 1" > /dev/null 2>&1; then
        log_error "数据库连接失败"
        exit 1
    fi
    
    # 检查迁移状态
    log_info "检查迁移状态..."
    local migration_1004A=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM schema_migrations WHERE version = '1004A'" 2>/dev/null | xargs)
    
    local migration_1004B=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM schema_migrations WHERE version = '1004B'" 2>/dev/null | xargs)
    
    if [[ "$migration_1004A" == "0" ]]; then
        log_warn "迁移1004A未执行，无需回滚Schema"
    else
        log_info "迁移1004A已执行，将回滚"
    fi
    
    if [[ "$migration_1004B" == "1" ]]; then
        log_warn "迁移1004B已执行，回滚可能较复杂（NOT NULL约束）"
    fi
    
    # 检查最近的扣费记录
    log_info "检查最近1小时的三级扣费情况..."
    local recent_org_deductions=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM credit_ledger_hot 
         WHERE pool = 'org_wallet' 
         AND created_at > NOW() - INTERVAL '1 hour'" 2>/dev/null | xargs)
    
    local recent_user_deductions=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM credit_ledger_hot 
         WHERE pool = 'user_wallet' 
         AND created_at > NOW() - INTERVAL '1 hour'" 2>/dev/null | xargs)
    
    if [[ "$recent_org_deductions" -gt 0 ]] || [[ "$recent_user_deductions" -gt 0 ]]; then
        log_warn "检测到最近1小时有三级扣费记录："
        log_warn "  组织级扣费: $recent_org_deductions 条"
        log_warn "  用户级扣费: $recent_user_deductions 条"
        log_warn "回滚可能影响这些扣费记录的一致性"
    fi
    
    log_success "回滚前检查完成"
}

# ═════════════════════════════════════════════════════════════
# 步骤1：创建回滚前快照
# ═════════════════════════════════════════════════════════════

step1_create_snapshot() {
    log_info "============================================================"
    log_info "步骤1：创建回滚前快照"
    log_info "============================================================"
    
    local snapshot_dir="${PROJECT_ROOT}/backups/pre-rollback"
    mkdir -p "$snapshot_dir"
    
    local snapshot_file="${snapshot_dir}/snapshot-$(date +%Y%m%d_%H%M%S).sql"
    
    log_info "创建快照: $snapshot_file"
    
    # 快照关键表
    local tables=(
        "schema_migrations"
        "organizations"
        "org_credit_wallets"
        "users"
        "user_credit_wallets"
    )
    
    for table in "${tables[@]}"; do
        log_info "快照表: $table"
        pg_dump "$DATABASE_URL" -t "$table" --no-owner --no-acl >> "$snapshot_file" 2>> "$LOG_FILE"
    done
    
    gzip "$snapshot_file"
    log_success "快照已保存: ${snapshot_file}.gz"
}

# ═════════════════════════════════════════════════════════════
# 步骤2：回滚代码
# ═════════════════════════════════════════════════════════════

step2_rollback_code() {
    log_info "============================================================"
    log_info "步骤2：回滚代码"
    log_info "============================================================"
    
    log_info "切换到稳定版本..."
    
    # 示例：Kubernetes回滚
    # kubectl rollout undo deployment/llm-gateway
    
    # 示例：Git回滚到上一个标签
    # cd "$PROJECT_ROOT"
    # git checkout <previous-stable-tag>
    # make build && make deploy
    
    log_warn "请根据实际部署方式手动回滚代码"
    log_warn "示例命令："
    log_warn "  - Kubernetes: kubectl rollout undo deployment/llm-gateway"
    log_warn "  - Docker: docker service update --rollback llm-gateway"
    log_warn "  - 二进制: 恢复之前的二进制文件"
    
    prompt_continue "代码回滚完成后，按Enter继续"
}

# ═════════════════════════════════════════════════════════════
# 步骤3：回滚迁移1004B（如果已执行）
# ═════════════════════════════════════════════════════════════

step3_rollback_migration_1004B() {
    log_info "============================================================"
    log_info "步骤3：回滚迁移1004B（NOT NULL约束）"
    log_info "============================================================"
    
    local migration_1004B=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM schema_migrations WHERE version = '1004B'" 2>/dev/null | xargs)
    
    if [[ "$migration_1004B" == "0" ]]; then
        log_info "迁移1004B未执行，跳过"
        return 0
    fi
    
    log_warn "回滚迁移1004B..."
    
    # 移除NOT NULL约束
    run_sql "$DATABASE_URL" "ALTER TABLE users ALTER COLUMN org_id DROP NOT NULL;" \
        "移除users.org_id的NOT NULL约束"
    
    # 删除触发器
    run_sql "$DATABASE_URL" "DROP TRIGGER IF EXISTS trg_ensure_user_has_org ON users;" \
        "删除自动分配组织触发器"
    
    run_sql "$DATABASE_URL" "DROP FUNCTION IF EXISTS ensure_user_has_org();" \
        "删除触发器函数"
    
    # 移除迁移记录
    run_sql "$DATABASE_URL" "DELETE FROM schema_migrations WHERE version = '1004B';" \
        "移除迁移1004B记录"
    
    log_success "迁移1004B回滚完成"
}

# ═════════════════════════════════════════════════════════════
# 步骤4：回滚迁移1004A（默认组织）
# ═════════════════════════════════════════════════════════════

step4_rollback_migration_1004A() {
    log_info "============================================================"
    log_info "步骤4：回滚迁移1004A（默认组织）"
    log_info "============================================================"
    
    local migration_1004A=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM schema_migrations WHERE version = '1004A'" 2>/dev/null | xargs)
    
    if [[ "$migration_1004A" == "0" ]]; then
        log_info "迁移1004A未执行，跳过"
        return 0
    fi
    
    prompt_continue "⚠️ 警告：回滚迁移1004A将：\n  1. 删除所有默认组织\n  2. 删除默认组织的钱包\n  3. 将使用默认组织的用户的org_id设为NULL\n  4. 移除is_default列\n这可能导致数据丢失！"
    
    log_warn "开始回滚迁移1004A..."
    
    # 1. 记录受影响的用户（用于审计）
    log_info "记录受影响的用户..."
    psql "$DATABASE_URL" -c "
        SELECT u.id, u.username, u.tenant_id, o.code as org_code
        FROM users u
        INNER JOIN organizations o ON o.id = u.org_id
        WHERE o.is_default = true
        ORDER BY u.tenant_id, u.id
    " > "${LOG_DIR}/affected_users_$(date +%Y%m%d_%H%M%S).txt" 2>&1
    
    # 2. 将使用默认组织的用户的org_id设为NULL
    run_sql "$DATABASE_URL" "
        UPDATE users u
        SET org_id = NULL
        FROM organizations o
        WHERE u.org_id = o.id AND o.is_default = true;
    " "将默认组织用户的org_id设为NULL"
    
    # 3. 删除默认组织的钱包
    run_sql "$DATABASE_URL" "
        DELETE FROM org_credit_wallets w
        USING organizations o
        WHERE w.org_id = o.id AND o.is_default = true;
    " "删除默认组织钱包"
    
    # 4. 删除默认组织
    run_sql "$DATABASE_URL" "
        DELETE FROM organizations WHERE is_default = true;
    " "删除默认组织"
    
    # 5. 删除索引
    run_sql "$DATABASE_URL" "
        DROP INDEX IF EXISTS idx_orgs_tenant_default_unique;
    " "删除唯一索引"
    
    run_sql "$DATABASE_URL" "
        DROP INDEX IF EXISTS idx_orgs_is_default;
    " "删除is_default索引"
    
    # 6. 删除is_default列
    run_sql "$DATABASE_URL" "
        ALTER TABLE organizations DROP COLUMN IF EXISTS is_default;
    " "删除is_default列"
    
    # 7. 移除迁移记录
    run_sql "$DATABASE_URL" "
        DELETE FROM schema_migrations WHERE version = '1004A';
    " "移除迁移1004A记录"
    
    log_success "迁移1004A回滚完成"
    log_warn "受影响的用户列表已保存到: ${LOG_DIR}/affected_users_*.txt"
}

# ═════════════════════════════════════════════════════════════
# 步骤5：清理三级扣费的ledger记录（可选）
# ═════════════════════════════════════════════════════════════

step5_cleanup_ledger() {
    log_info "============================================================"
    log_info "步骤5：清理三级扣费ledger记录（可选）"
    log_info "============================================================"
    
    echo -e "\n${YELLOW}是否删除三级扣费的ledger记录？${NC}"
    echo "  - 删除：清理org_wallet和user_wallet的记录（推荐用于测试环境）"
    echo "  - 保留：保留所有ledger记录（推荐用于生产环境，便于审计）"
    read -p "输入 'DELETE' 删除，或按Enter跳过: " -r
    echo
    
    if [[ "$REPLY" == "DELETE" ]]; then
        log_warn "删除三级扣费ledger记录..."
        
        # 备份即将删除的记录
        local backup_file="${LOG_DIR}/deleted_ledger_$(date +%Y%m%d_%H%M%S).csv"
        psql "$DATABASE_URL" -c "
            COPY (
                SELECT * FROM credit_ledger_hot 
                WHERE pool IN ('org_wallet', 'user_wallet')
            ) TO STDOUT WITH CSV HEADER
        " > "$backup_file" 2>&1
        
        log_info "ledger记录已备份到: $backup_file"
        
        # 删除记录
        run_sql "$DATABASE_URL" "
            DELETE FROM credit_ledger_hot 
            WHERE pool IN ('org_wallet', 'user_wallet');
        " "删除三级扣费ledger记录"
        
        log_success "ledger记录已清理"
    else
        log_info "保留ledger记录"
    fi
}

# ═════════════════════════════════════════════════════════════
# 步骤6：回滚后验证
# ═════════════════════════════════════════════════════════════

step6_post_rollback_check() {
    log_info "============================================================"
    log_info "步骤6：回滚后验证"
    log_info "============================================================"
    
    # 验证1：检查迁移状态
    log_info "检查迁移状态..."
    local migration_1004A=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM schema_migrations WHERE version = '1004A'" 2>/dev/null | xargs)
    
    if [[ "$migration_1004A" == "0" ]]; then
        log_success "迁移1004A已回滚"
    else
        log_error "迁移1004A回滚失败"
    fi
    
    # 验证2：检查is_default列是否存在
    log_info "检查is_default列..."
    local has_is_default=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM information_schema.columns 
         WHERE table_name = 'organizations' AND column_name = 'is_default'" 2>/dev/null | xargs)
    
    if [[ "$has_is_default" == "0" ]]; then
        log_success "is_default列已移除"
    else
        log_warn "is_default列仍然存在"
    fi
    
    # 验证3：检查默认组织
    local default_orgs=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM organizations WHERE code = 'default'" 2>/dev/null | xargs)
    
    if [[ "$default_orgs" == "0" ]]; then
        log_success "默认组织已清理"
    else
        log_warn "仍有 $default_orgs 个默认组织存在"
    fi
    
    # 验证4：统计org_id=NULL的用户
    local users_without_org=$(psql "$DATABASE_URL" -t -c \
        "SELECT COUNT(*) FROM users WHERE org_id IS NULL" 2>/dev/null | xargs)
    
    log_info "org_id=NULL的用户数: $users_without_org"
    
    log_success "回滚后验证完成"
}

# ═════════════════════════════════════════════════════════════
# 主流程
# ═════════════════════════════════════════════════════════════

main() {
    log_info "============================================================"
    log_error "⚠️ 三级钱包扣费系统回滚开始"
    log_info "时间: $(date '+%Y-%m-%d %H:%M:%S')"
    log_info "日志文件: $LOG_FILE"
    log_info "============================================================"
    
    echo -e "\n${RED}╔═══════════════════════════════════════════════════╗${NC}"
    echo -e "${RED}║                                                   ║${NC}"
    echo -e "${RED}║           ⚠️  警告：回滚操作 ⚠️                    ║${NC}"
    echo -e "${RED}║                                                   ║${NC}"
    echo -e "${RED}║  此操作将回滚三级钱包扣费功能，包括：              ║${NC}"
    echo -e "${RED}║  - 删除默认组织和相关钱包                          ║${NC}"
    echo -e "${RED}║  - 将用户的org_id设为NULL                         ║${NC}"
    echo -e "${RED}║  - 移除Schema变更                                 ║${NC}"
    echo -e "${RED}║                                                   ║${NC}"
    echo -e "${RED}║  请确保：                                          ║${NC}"
    echo -e "${RED}║  1. 已通知相关团队                                 ║${NC}"
    echo -e "${RED}║  2. 已创建数据库备份                              ║${NC}"
    echo -e "${RED}║  3. 已评估回滚影响                                ║${NC}"
    echo -e "${RED}║                                                   ║${NC}"
    echo -e "${RED}╚═══════════════════════════════════════════════════╝${NC}\n"
    
    prompt_continue "⚠️ 确认执行回滚操作（此操作不可逆）"
    
    # 执行各个步骤
    step0_pre_rollback_check || exit 1
    step1_create_snapshot || exit 1
    step2_rollback_code || exit 1
    step3_rollback_migration_1004B || exit 1
    step4_rollback_migration_1004A || exit 1
    step5_cleanup_ledger || true
    step6_post_rollback_check || exit 1
    
    log_info "============================================================"
    log_success "✓ 回滚完成！"
    log_info "============================================================"
    
    echo -e "\n${GREEN}回滚后续步骤：${NC}"
    echo "1. 验证系统功能正常"
    echo "2. 检查应用日志"
    echo "3. 通知相关团队回滚已完成"
    echo "4. 保留回滚日志用于审计"
    echo ""
    echo "日志文件: $LOG_FILE"
    echo "快照目录: ${PROJECT_ROOT}/backups/pre-rollback"
    echo "受影响用户列表: ${LOG_DIR}/affected_users_*.txt"
    echo ""
}

# 捕获错误并记录
trap 'log_error "回滚脚本在第 $LINENO 行失败"; exit 1' ERR

# 执行主流程
main "$@"
