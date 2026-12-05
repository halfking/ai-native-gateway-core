#!/usr/bin/env bash
# configure-autoupdate.sh — 配置 llm-gateway-go 自更新环境变量
#
# 用法（在 211 服务器上执行）：
#   sudo bash configure-autoupdate.sh
#
# 功能：
#   1. 配置远端源 URL 和认证令牌
#   2. 配置检查间隔
#   3. 重启 llm-gateway-go 服务
#   4. 验证配置是否生效

set -e

# 颜色输出
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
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

# 检查是否以 root 运行
if [ "$EUID" -ne 0 ]; then
    log_error "请以 root 用户运行此脚本"
    log_info "用法: sudo bash $0"
    exit 1
fi

log_info "==================== 配置自更新功能 ===================="

# 步骤 1: 检查服务状态
log_step "1/6 检查 llm-gateway-go 服务状态..."
if ! systemctl is-active --quiet llm-gateway-go; then
    log_warn "llm-gateway-go 服务未运行"
    log_info "当前状态: $(systemctl is-active llm-gateway-go || echo '未运行')"
else
    log_info "✓ llm-gateway-go 服务正在运行"
fi

# 步骤 2: 查找配置文件
log_step "2/6 查找配置文件..."

# 可能的配置文件位置
ENV_FILE_LOCATIONS=(
    "/opt/llm-gateway-go/.env"
    "/opt/llm-gateway-go/config/.env"
    "/etc/llm-gateway-go/.env"
)

ENV_FILE=""
for location in "${ENV_FILE_LOCATIONS[@]}"; do
    if [ -f "$location" ]; then
        ENV_FILE="$location"
        log_info "✓ 找到配置文件: ${ENV_FILE}"
        break
    fi
done

if [ -z "$ENV_FILE" ]; then
    # 创建默认配置文件
    ENV_FILE="/opt/llm-gateway-go/.env"
    log_warn "未找到现有配置文件，将创建: ${ENV_FILE}"
    mkdir -p "$(dirname "$ENV_FILE")"
    touch "$ENV_FILE"
fi

# 步骤 3: 备份原配置文件
log_step "3/6 备份原配置文件..."
BACKUP_FILE="${ENV_FILE}.backup.$(date +%Y%m%d_%H%M%S)"
if [ -f "$ENV_FILE" ] && [ -s "$ENV_FILE" ]; then
    cp "$ENV_FILE" "$BACKUP_FILE"
    log_info "✓ 备份完成: ${BACKUP_FILE}"
else
    log_info "✓ 原配置文件为空，无需备份"
fi

# 步骤 4: 配置环境变量
log_step "4/6 配置环境变量..."

# 远端源 URL（ai-native-maintain）
SOURCE_URL="https://maintain.kxpms.cn"
log_info "远端源 URL: ${SOURCE_URL}"

# 认证令牌（需要从 ai-native-maintain 获取 super_admin 令牌）
# 如果没有令牌，可以先不配置，使用 LICENSE_AUTHORITY_URL 作为 fallback
read -p "是否配置认证令牌？(y/N): " -n 1 -r
echo
if [[ $REPLY =~ ^[Yy]$ ]]; then
    read -p "请输入 ai-native-maintain 的 super_admin 令牌: " SOURCE_TOKEN
else
    SOURCE_TOKEN=""
    log_info "跳过认证令牌配置（将使用 LICENSE_AUTHORITY_URL 作为 fallback）"
fi

# 检查间隔（默认 6 小时，可以改为 1 小时用于测试）
read -p "检查间隔（默认 6h，测试建议 1h）: " CHECK_INTERVAL
CHECK_INTERVAL=${CHECK_INTERVAL:-6h}

# 写入配置文件
log_info "写入配置到 ${ENV_FILE}..."

# 删除旧的自更新配置（如果存在）
sed -i '/^LLM_GATEWAY_UPDATE_SOURCE_URL=/d' "$ENV_FILE" 2>/dev/null || true
sed -i '/^LLM_GATEWAY_UPDATE_SOURCE_TOKEN=/d' "$ENV_FILE" 2>/dev/null || true
sed -i '/^LLM_GATEWAY_UPDATE_CHECK_INTERVAL=/d' "$ENV_FILE" 2>/dev/null || true

# 追加新配置
cat >> "$ENV_FILE" <<EOF

# ========== 自更新配置 ==========
# 配置时间: $(date)
# 远端源 URL（ai-native-maintain）
LLM_GATEWAY_UPDATE_SOURCE_URL=${SOURCE_URL}

EOF

if [ -n "$SOURCE_TOKEN" ]; then
    echo "# 认证令牌（super_admin）" >> "$ENV_FILE"
    echo "LLM_GATEWAY_UPDATE_SOURCE_TOKEN=${SOURCE_TOKEN}" >> "$ENV_FILE"
    echo "" >> "$ENV_FILE"
fi

cat >> "$ENV_FILE" <<EOF
# 检查间隔（支持格式：1h, 30m, 3600s）
LLM_GATEWAY_UPDATE_CHECK_INTERVAL=${CHECK_INTERVAL}
# ========================================

EOF

log_info "✓ 配置已写入"

# 步骤 5: 重启服务
log_step "5/6 重启 llm-gateway-go 服务..."
systemctl restart llm-gateway-go

# 等待服务启动
log_info "等待服务启动..."
sleep 5

# 检查服务状态
if systemctl is-active --quiet llm-gateway-go; then
    log_info "✓ 服务重启成功"
else
    log_error "服务重启失败"
    log_info "查看日志: journalctl -u llm-gateway-go -n 50"
    exit 1
fi

# 步骤 6: 验证配置
log_step "6/6 验证配置..."

# 等待服务完全启动
sleep 3

# 查看启动日志中的自更新配置
log_info "检查启动日志中的自更新配置..."
if journalctl -u llm-gateway-go --since "1 minute ago" | grep -i "autoupdate" | tail -5; then
    log_info "✓ 自更新模块已启动"
else
    log_warn "未在启动日志中找到自更新信息"
fi

# 测试健康检查
log_info "测试健康检查..."
if curl -sf http://localhost:8080/health > /dev/null 2>&1; then
    log_info "✓ 健康检查通过"
else
    log_warn "健康检查失败，服务可能还在启动中"
fi

# 完成
log_info ""
log_info "==================== 配置完成 ===================="
log_info "配置文件: ${ENV_FILE}"
if [ -f "$BACKUP_FILE" ]; then
    log_info "备份文件: ${BACKUP_FILE}"
fi
log_info ""
log_info "下一步:"
log_info "  1. 访问自更新管理页面: https://llmgo.kxpms.cn/admin/self-update"
log_info "  2. 点击 '立即检查更新' 按钮"
log_info "  3. 查看版本状态是否从 'unknown' 变为 'upToDate' 或 'available'"
log_info ""
log_info "如果仍显示 'authentication required'："
log_info "  - 检查 SOURCE_TOKEN 是否正确"
log_info "  - 或者配置 LICENSE_AUTHORITY_URL 环境变量作为 fallback"
log_info ""
log_info "查看实时日志:"
log_info "  journalctl -u llm-gateway-go -f"
log_info "================================================="

exit 0
