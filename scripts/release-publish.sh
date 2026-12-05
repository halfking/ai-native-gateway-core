#!/usr/bin/env bash
# =====================================================================
# scripts/release-publish.sh — 发布到 ai-native-maintain（适配版）
#
# 功能：
#   - 验证发版包完整性
#   - 上传到 ai-native-maintain 发版服务器（使用现有 API）
#   - 自动为多平台生成独立包
#
# 现有 API：
#   POST /maintain-api/admin/downloads/artifacts
#   需要：Authorization（super_admin） + X-Tenant: default
#
# 前置条件：
#   - 已运行 build-release.sh 生成发版包
#   - 设置环境变量 ADMIN_TOKEN（super_admin 令牌）
#   - 设置环境变量 MAINTAIN_URL（默认: https://maintain.kxpms.cn）
#
# 用法：
#   export ADMIN_TOKEN="[REDACTED:secret:1]"
#   ./scripts/release-publish.sh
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

# 检查环境变量
if [ -z "$ADMIN_TOKEN" ]; then
    log_error "未设置 ADMIN_TOKEN 环境变量"
    log_info "用法: export ADMIN_TOKEN='[REDACTED:secret:2]"your-super-admin-token\"'"
    log_info "说明: 需要 super_admin 角色的令牌"
    exit 1
fi

MAINTAIN_URL="${MAINTAIN_URL:-https://maintain.kxpms.cn}"
log_info "ai-native-maintain URL: ${MAINTAIN_URL}"

# 读取版本号
VERSION=$(cat VERSION 2>/dev/null || echo "unknown")
if [ "$VERSION" = "unknown" ]; then
    log_error "无法读取版本号"
    exit 1
fi

log_info "==================== 开始发布流程 ===================="
log_info "版本: ${VERSION}"

# 步骤 1: 验证完整发版包存在
log_step "1/6 验证发版包..."
RELEASE_FILE="dist/release/llm-gateway-go-${VERSION}-full.tar.gz"
METADATA_FILE="dist/release/metadata.json"

if [ ! -f "$RELEASE_FILE" ]; then
    log_error "发版包不存在: ${RELEASE_FILE}"
    log_info "请先运行: ./scripts/build-release.sh"
    exit 1
fi

if [ ! -f "$METADATA_FILE" ]; then
    log_error "元数据文件不存在: ${METADATA_FILE}"
    exit 1
fi

FILE_SIZE=$(du -h "$RELEASE_FILE" | cut -f1)
log_info "✓ 发版包: ${FILE_SIZE}"

# 步骤 2: 验证校验和
log_step "2/6 验证校验和..."
EXPECTED_SHA256=$(jq -r '.sha256' "$METADATA_FILE")
ACTUAL_SHA256=$(sha256sum "$RELEASE_FILE" | awk '{print $1}')

if [ "$EXPECTED_SHA256" != "$ACTUAL_SHA256" ]; then
    log_error "校验和不匹配"
    log_error "预期: ${EXPECTED_SHA256}"
    log_error "实际: ${ACTUAL_SHA256}"
    exit 1
fi

log_info "✓ 校验和验证通过"

# 步骤 3: 检查 ai-native-maintain 连接
log_step "3/6 检查 ai-native-maintain 连接..."
if ! curl -sf "${MAINTAIN_URL}/healthz" > /dev/null 2>&1; then
    log_error "无法连接到 ai-native-maintain: ${MAINTAIN_URL}"
    log_warn "请检查："
    log_warn "  1. URL 是否正确"
    log_warn "  2. 网络连接是否正常"
    log_warn "  3. ai-native-maintain 服务是否运行"
    exit 1
fi

log_info "✓ 连接正常"

# 步骤 4: 解压发版包，提取各平台安装器
log_step "4/6 准备平台特定文件..."

UPLOAD_TEMP_DIR="/tmp/llm-gateway-upload-${VERSION}"
rm -rf "$UPLOAD_TEMP_DIR"
mkdir -p "$UPLOAD_TEMP_DIR"

# 解压完整发版包
tar -xzf "$RELEASE_FILE" -C "$UPLOAD_TEMP_DIR"

# 检查安装器目录
INSTALLER_DIR="$UPLOAD_TEMP_DIR/installer"
if [ ! -d "$INSTALLER_DIR" ]; then
    log_error "发版包中未找到 installer 目录"
    exit 1
fi

log_info "✓ 发版包已解压"

# 步骤 5: 上传各平台安装器
log_step "5/6 上传各平台安装器到 ai-native-maintain..."

UPLOAD_API="${MAINTAIN_URL}/maintain-api/admin/downloads/artifacts"
SUCCESS_COUNT=0
TOTAL_COUNT=0

# 遍历所有安装器文件
for installer_file in "$INSTALLER_DIR"/llm-gw-installer-*; do
    if [ ! -f "$installer_file" ]; then
        continue
    fi
    
    TOTAL_COUNT=$((TOTAL_COUNT + 1))
    filename=$(basename "$installer_file")
    
    # 解析文件名：llm-gw-installer-{platform}-{arch}[.exe]
    # 例如：llm-gw-installer-linux-amd64
    if [[ $filename =~ llm-gw-installer-([^-]+)-([^\.]+)(\.exe)?$ ]]; then
        platform="${BASH_REMATCH[1]}"
        arch="${BASH_REMATCH[2]}"
    else
        log_warn "跳过无法解析的文件名: $filename"
        continue
    fi
    
    log_info "上传: ${platform}/${arch} ..."
    
    # 创建临时响应文件
    RESPONSE_FILE=$(mktemp)
    
    # 上传文件
    HTTP_CODE=$(curl -w "%{http_code}" -o "$RESPONSE_FILE" \
        -X POST \
        -H "Authorization: Bearer ${ADMIN_TOKEN}" \
        -H "X-Tenant: default" \
        -F "file=@${installer_file}" \
        -F "version=${VERSION}" \
        -F "platform=${platform}" \
        -F "arch=${arch}" \
        -F "edition=customer" \
        "${UPLOAD_API}" 2>/dev/null)
    
    if [ "$HTTP_CODE" = "200" ] || [ "$HTTP_CODE" = "201" ]; then
        log_info "  ✓ ${platform}/${arch} 上传成功"
        SUCCESS_COUNT=$((SUCCESS_COUNT + 1))
    elif [ "$HTTP_CODE" = "401" ]; then
        log_error "  ✗ ${platform}/${arch} 认证失败 (401)"
        log_error "    请检查 ADMIN_TOKEN 是否正确，且具有 super_admin 角色"
        cat "$RESPONSE_FILE"
    elif [ "$HTTP_CODE" = "409" ]; then
        log_warn "  ⚠ ${platform}/${arch} 已存在 (409)"
        SUCCESS_COUNT=$((SUCCESS_COUNT + 1))
    else
        log_error "  ✗ ${platform}/${arch} 上传失败 (HTTP ${HTTP_CODE})"
        if [ -s "$RESPONSE_FILE" ]; then
            cat "$RESPONSE_FILE"
        fi
    fi
    
    rm -f "$RESPONSE_FILE"
done

# 清理临时目录
rm -rf "$UPLOAD_TEMP_DIR"

log_info "上传完成: ${SUCCESS_COUNT}/${TOTAL_COUNT} 成功"

if [ "$SUCCESS_COUNT" -eq 0 ]; then
    log_error "没有文件上传成功"
    exit 1
fi

# 步骤 6: 验证发版可见性
log_step "6/6 验证发版..."

# 检查版本是否在公开列表中
VERSIONS_API="${MAINTAIN_URL}/maintain-api/distribution/versions"
VERSIONS_RESPONSE=$(curl -sf "$VERSIONS_API" 2>/dev/null || echo "")

if echo "$VERSIONS_RESPONSE" | jq -e ".versions[] | select(.version == \"$VERSION\")" > /dev/null 2>&1; then
    log_info "✓ 版本 ${VERSION} 已在公开列表中"
else
    log_warn "版本 ${VERSION} 尚未在公开列表中（可能需要等待索引更新）"
fi

# 完成
log_info ""
log_info "==================== 发布完成 ===================="
log_info "版本: ${VERSION}"
log_info "上传成功: ${SUCCESS_COUNT}/${TOTAL_COUNT} 个平台"
log_info ""
log_info "下一步:"
log_info "  1. 在 ai-native-maintain 管理界面验证发版"
log_info "  2. 测试下载和安装: curl \"${MAINTAIN_URL}/maintain-api/distribution/version-check?current=0.0.0&platform=linux&arch=amd64\""
log_info "  3. 通知用户新版本可用"
log_info "================================================="

exit 0
