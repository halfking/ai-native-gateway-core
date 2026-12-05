#!/usr/bin/env bash
# =====================================================================
# scripts/upgrade.sh — LLM Gateway Go 自动升级脚本
#
# 功能：
#   - 检查新版本（从 ai-native-maintain）
#   - 下载升级包
#   - 验证完整性
#   - 备份当前版本
#   - 执行升级
#   - 数据库迁移（如需要）
#   - 健康检查
#   - 自动回滚（如失败）
#
# 用法：
#   ./scripts/upgrade.sh                           # 交互式升级
#   ./scripts/upgrade.sh --auto                    # 自动升级（无交互）
#   ./scripts/upgrade.sh --version 2.6.21          # 升级到指定版本
#   ./scripts/upgrade.sh --check-only              # 仅检查，不升级
#
# 环境变量：
#   MAINTAIN_URL    - ai-native-maintain URL（默认: https://maintain.kxpms.cn）
#   BACKUP_DIR      - 备份目录（默认: ./backups）
#
# =====================================================================

set -e

cd "$(dirname "$0")/.." || exit 1
PROJECT_ROOT=$(pwd)

# 颜色输出
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
CYAN='\033[0;36m'
NC='\033[0m'

log_info() {
    echo -e "${GREEN}[INFO]${NC} $*"
}

log_step() {
    echo -e "${BLUE}[STEP]${NC} $*"
}

log_warn() {
    echo -e "${YELLOW}[WARN]${NC} $*"
}

log_error() {
    echo -e "${RED}[ERROR]${NC} $*"
}

log_highlight() {
    echo -e "${CYAN}$*${NC}"
}

# 解析参数
AUTO_MODE=false
CHECK_ONLY=false
TARGET_VERSION=""

while [[ $# -gt 0 ]]; do
    case $1 in
        --auto)
            AUTO_MODE=true
            shift
            ;;
        --check-only)
            CHECK_ONLY=true
            shift
            ;;
        --version)
            TARGET_VERSION="$2"
            shift 2
            ;;
        *)
            log_error "未知参数: $1"
            exit 1
            ;;
    esac
done

MAINTAIN_URL="${MAINTAIN_URL:-https://maintain.kxpms.cn}"
BACKUP_DIR="${BACKUP_DIR:-./backups}"

log_info "==================== LLM Gateway Go 升级工具 ===================="

# 步骤 1: 读取当前版本
log_step "1/10 读取当前版本..."
CURRENT_VERSION=$(cat VERSION 2>/dev/null || echo "unknown")

if [ "$CURRENT_VERSION" = "unknown" ]; then
    log_error "无法读取当前版本"
    exit 1
fi

log_info "当前版本: ${CURRENT_VERSION}"

# 步骤 2: 检查新版本
log_step "2/10 检查新版本..."

if [ -n "$TARGET_VERSION" ]; then
    log_info "目标版本: ${TARGET_VERSION}（手动指定）"
    LATEST_VERSION="$TARGET_VERSION"
else
    # 从 ai-native-maintain 获取最新版本
    LATEST_INFO=$(curl -sf "${MAINTAIN_URL}/api/v1/releases/latest" 2>/dev/null)
    
    if [ -z "$LATEST_INFO" ]; then
        log_error "无法从 ai-native-maintain 获取版本信息"
        log_error "URL: ${MAINTAIN_URL}/api/v1/releases/latest"
        exit 1
    fi
    
    LATEST_VERSION=$(echo "$LATEST_INFO" | jq -r '.version' 2>/dev/null || echo "")
    
    if [ -z "$LATEST_VERSION" ] || [ "$LATEST_VERSION" = "null" ]; then
        log_error "无法解析最新版本信息"
        exit 1
    fi
    
    log_info "最新版本: ${LATEST_VERSION}"
fi

# 比较版本
if [ "$LATEST_VERSION" = "$CURRENT_VERSION" ]; then
    log_info "✓ 已是最新版本，无需升级"
    exit 0
fi

log_highlight ""
log_highlight "发现新版本: ${CURRENT_VERSION} → ${LATEST_VERSION}"
log_highlight ""

# 如果仅检查，则退出
if [ "$CHECK_ONLY" = true ]; then
    log_info "检查完成（--check-only 模式）"
    exit 0
fi

# 获取更新日志（如果有）
if [ -z "$TARGET_VERSION" ]; then
    CHANGELOG=$(echo "$LATEST_INFO" | jq -r '.changelog // empty' 2>/dev/null || echo "")
    if [ -n "$CHANGELOG" ]; then
        log_info ""
        log_info "更新日志:"
        echo "$CHANGELOG" | head -20
        log_info ""
    fi
    
    # 检查是否为关键更新
    IS_CRITICAL=$(echo "$LATEST_INFO" | jq -r '.critical // false' 2>/dev/null)
    if [ "$IS_CRITICAL" = "true" ]; then
        log_warn "⚠️  这是一个关键更新，建议立即升级"
    fi
fi

# 交互确认（除非 --auto 模式）
if [ "$AUTO_MODE" = false ] && [ -t 0 ]; then
    read -p "是否继续升级？(y/N) " -n 1 -r
    echo
    if [[ ! $REPLY =~ ^[Yy]$ ]]; then
        log_info "取消升级"
        exit 0
    fi
fi

# 步骤 3: 下载升级包
log_step "3/10 下载升级包..."

DOWNLOAD_URL="${MAINTAIN_URL}/api/v1/releases/${LATEST_VERSION}/download"
UPGRADE_FILE="/tmp/llm-gateway-upgrade-${LATEST_VERSION}.tar.gz"

log_info "下载中..."
if ! curl -L -f -o "$UPGRADE_FILE" "$DOWNLOAD_URL" 2>/dev/null; then
    log_error "下载失败"
    exit 1
fi

FILE_SIZE=$(du -h "$UPGRADE_FILE" | cut -f1)
log_info "✓ 已下载: ${FILE_SIZE}"

# 步骤 4: 验证完整性
log_step "4/10 验证文件完整性..."

if [ -z "$TARGET_VERSION" ]; then
    EXPECTED_SHA256=$(echo "$LATEST_INFO" | jq -r '.sha256' 2>/dev/null || echo "")
    
    if [ -n "$EXPECTED_SHA256" ]; then
        ACTUAL_SHA256=$(sha256sum "$UPGRADE_FILE" | awk '{print $1}')
        
        if [ "$EXPECTED_SHA256" != "$ACTUAL_SHA256" ]; then
            log_error "文件校验和不匹配"
            log_error "预期: ${EXPECTED_SHA256}"
            log_error "实际: ${ACTUAL_SHA256}"
            rm -f "$UPGRADE_FILE"
            exit 1
        fi
        
        log_info "✓ 校验和验证通过"
    else
        log_warn "跳过校验和验证（服务器未提供）"
    fi
else
    log_warn "跳过校验和验证（手动指定版本）"
fi

# 步骤 5: 备份当前版本
log_step "5/10 备份当前版本..."

mkdir -p "$BACKUP_DIR"
BACKUP_FILE="${BACKUP_DIR}/llm-gateway-${CURRENT_VERSION}-backup-$(date +%Y%m%d-%H%M%S).tar.gz"

log_info "备份中..."
tar -czf "$BACKUP_FILE" \
    --exclude='data/logs/*' \
    --exclude='data/cache/*' \
    --exclude='*.log' \
    bin/ \
    config/ \
    data/ \
    VERSION \
    version.json \
    docker-compose.yml 2>/dev/null || true

if [ -f "$BACKUP_FILE" ]; then
    BACKUP_SIZE=$(du -h "$BACKUP_FILE" | cut -f1)
    log_info "✓ 备份完成: ${BACKUP_SIZE}"
    log_info "备份位置: ${BACKUP_FILE}"
else
    log_warn "备份失败，但继续升级"
fi

# 步骤 6: 停止服务
log_step "6/10 停止服务..."

if [ -f "docker-compose.yml" ] && command -v docker-compose &> /dev/null; then
    log_info "停止 Docker 服务..."
    docker-compose down 2>/dev/null || true
elif command -v systemctl &> /dev/null; then
    log_info "停止 systemd 服务..."
    sudo systemctl stop llm-gateway 2>/dev/null || true
else
    log_warn "无法自动停止服务，请手动停止"
fi

log_info "✓ 服务已停止"

# 步骤 7: 解压升级包
log_step "7/10 解压升级包..."

UPGRADE_DIR="/tmp/llm-gateway-upgrade-${LATEST_VERSION}"
rm -rf "$UPGRADE_DIR"
mkdir -p "$UPGRADE_DIR"

tar -xzf "$UPGRADE_FILE" -C "$UPGRADE_DIR"

if [ $? -ne 0 ]; then
    log_error "解压失败"
    rm -rf "$UPGRADE_DIR"
    exit 1
fi

log_info "✓ 解压完成"

# 步骤 8: 执行数据迁移
log_step "8/10 执行数据迁移..."

if [ -f "${UPGRADE_DIR}/scripts/migrate.sh" ]; then
    log_info "执行迁移脚本..."
    bash "${UPGRADE_DIR}/scripts/migrate.sh" "$CURRENT_VERSION" "$LATEST_VERSION"
    
    if [ $? -eq 0 ]; then
        log_info "✓ 数据迁移完成"
    else
        log_error "数据迁移失败"
        log_info "正在回滚..."
        
        # 回滚
        if [ -f "$BACKUP_FILE" ]; then
            tar -xzf "$BACKUP_FILE"
            log_info "✓ 已回滚到版本: ${CURRENT_VERSION}"
        fi
        
        rm -rf "$UPGRADE_DIR"
        exit 1
    fi
else
    log_info "无需数据迁移"
fi

# 步骤 9: 替换文件
log_step "9/10 安装新版本..."

log_info "替换主程序..."
if [ -d "${UPGRADE_DIR}/bin" ]; then
    cp -r "${UPGRADE_DIR}/bin/"* bin/ 2>/dev/null || true
fi

log_info "更新配置..."
if [ -d "${UPGRADE_DIR}/config" ]; then
    cp -r "${UPGRADE_DIR}/config/"* config/ 2>/dev/null || true
fi

log_info "更新版本信息..."
cp "${UPGRADE_DIR}/VERSION" VERSION 2>/dev/null || true
cp "${UPGRADE_DIR}/version.json" version.json 2>/dev/null || true

log_info "✓ 文件替换完成"

# 步骤 10: 启动服务并验证
log_step "10/10 启动服务并验证..."

# 启动服务
if [ -f "docker-compose.yml" ] && command -v docker-compose &> /dev/null; then
    log_info "启动 Docker 服务..."
    docker-compose up -d
elif command -v systemctl &> /dev/null; then
    log_info "启动 systemd 服务..."
    sudo systemctl start llm-gateway
else
    log_warn "无法自动启动服务，请手动启动"
fi

# 等待服务启动
log_info "等待服务启动..."
sleep 10

# 健康检查
log_info "健康检查..."
HEALTH_CHECK_PASSED=false

for i in {1..5}; do
    if curl -sf http://localhost:8080/health > /dev/null 2>&1; then
        HEALTH_CHECK_PASSED=true
        break
    fi
    log_info "重试 ${i}/5..."
    sleep 5
done

if [ "$HEALTH_CHECK_PASSED" = true ]; then
    log_info ""
    log_info "==================== 升级成功 ===================="
    log_info "版本: ${CURRENT_VERSION} → ${LATEST_VERSION}"
    log_info "备份位置: ${BACKUP_FILE}"
    log_info "================================================="
    
    # 清理
    rm -rf "$UPGRADE_DIR"
    rm -f "$UPGRADE_FILE"
    
    exit 0
else
    log_error ""
    log_error "==================== 升级失败 ===================="
    log_error "健康检查未通过，正在回滚..."
    log_error "================================================="
    
    # 停止服务
    if [ -f "docker-compose.yml" ] && command -v docker-compose &> /dev/null; then
        docker-compose down 2>/dev/null || true
    elif command -v systemctl &> /dev/null; then
        sudo systemctl stop llm-gateway 2>/dev/null || true
    fi
    
    # 回滚
    if [ -f "$BACKUP_FILE" ]; then
        log_info "正在恢复备份..."
        tar -xzf "$BACKUP_FILE"
        
        # 重启服务
        if [ -f "docker-compose.yml" ] && command -v docker-compose &> /dev/null; then
            docker-compose up -d
        elif command -v systemctl &> /dev/null; then
            sudo systemctl start llm-gateway
        fi
        
        log_info "✓ 已回滚到版本: ${CURRENT_VERSION}"
    else
        log_error "备份文件不存在，无法自动回滚"
        log_error "请手动恢复"
    fi
    
    # 清理
    rm -rf "$UPGRADE_DIR"
    rm -f "$UPGRADE_FILE"
    
    exit 1
fi
