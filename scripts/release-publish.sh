#!/usr/bin/env bash
# =====================================================================
# scripts/release-publish.sh — 发布到 ai-native-maintain
#
# 功能：
#   - 验证发版包完整性
#   - 上传到 ai-native-maintain 发版服务器
#   - 触发镜像源同步（可选）
#
# 前置条件：
#   - 已运行 build-release.sh 生成发版包
#   - 设置环境变量 RELEASE_TOKEN（发版认证 token）
#   - 设置环境变量 MAINTAIN_URL（默认: https://maintain.kxpms.cn）
#
# 用法：
#   export RELEASE_TOKEN="your-token-here"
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
if [ -z "$RELEASE_TOKEN" ]; then
    log_error "未设置 RELEASE_TOKEN 环境变量"
    log_info "用法: export RELEASE_TOKEN=\"your-token-here\""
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

# 步骤 1: 验证发版包存在
log_step "1/5 验证发版包..."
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
log_step "2/5 验证校验和..."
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
log_step "3/5 检查 ai-native-maintain 连接..."
if ! curl -sf "${MAINTAIN_URL}/health" > /dev/null 2>&1; then
    log_error "无法连接到 ai-native-maintain: ${MAINTAIN_URL}"
    log_warn "请检查："
    log_warn "  1. URL 是否正确"
    log_warn "  2. 网络连接是否正常"
    log_warn "  3. ai-native-maintain 服务是否运行"
    exit 1
fi

log_info "✓ 连接正常"

# 步骤 4: 上传发版包
log_step "4/5 上传发版包到 ai-native-maintain..."

# 创建临时响应文件
RESPONSE_FILE=$(mktemp)
trap "rm -f $RESPONSE_FILE" EXIT

HTTP_CODE=$(curl -w "%{http_code}" -o "$RESPONSE_FILE" \
    -X POST \
    -H "Authorization: Bearer ${RELEASE_TOKEN}" \
    -F "file=@${RELEASE_FILE}" \
    -F "metadata=@${METADATA_FILE}" \
    "${MAINTAIN_URL}/api/v1/releases/upload" 2>/dev/null)

if [ "$HTTP_CODE" = "200" ] || [ "$HTTP_CODE" = "201" ]; then
    log_info "✓ 上传成功"
    
    # 解析响应
    if command -v jq &> /dev/null && [ -s "$RESPONSE_FILE" ]; then
        RELEASE_ID=$(jq -r '.release_id' "$RESPONSE_FILE" 2>/dev/null || echo "unknown")
        DOWNLOAD_URL=$(jq -r '.download_url' "$RESPONSE_FILE" 2>/dev/null || echo "unknown")
        
        if [ "$RELEASE_ID" != "unknown" ]; then
            log_info "发版 ID: ${RELEASE_ID}"
        fi
        if [ "$DOWNLOAD_URL" != "unknown" ]; then
            log_info "下载链接: ${DOWNLOAD_URL}"
        fi
    fi
elif [ "$HTTP_CODE" = "401" ]; then
    log_error "认证失败 (401)"
    log_error "请检查 RELEASE_TOKEN 是否正确"
    exit 1
elif [ "$HTTP_CODE" = "409" ]; then
    log_warn "版本冲突 (409)"
    log_warn "该版本 ${VERSION} 已存在"
    
    # 询问是否覆盖（需要交互）
    if [ -t 0 ]; then
        read -p "是否覆盖已存在的版本？(y/N) " -n 1 -r
        echo
        if [[ $REPLY =~ ^[Yy]$ ]]; then
            log_info "尝试覆盖..."
            HTTP_CODE=$(curl -w "%{http_code}" -o "$RESPONSE_FILE" \
                -X PUT \
                -H "Authorization: Bearer ${RELEASE_TOKEN}" \
                -F "file=@${RELEASE_FILE}" \
                -F "metadata=@${METADATA_FILE}" \
                "${MAINTAIN_URL}/api/v1/releases/${VERSION}" 2>/dev/null)
            
            if [ "$HTTP_CODE" = "200" ]; then
                log_info "✓ 覆盖成功"
            else
                log_error "覆盖失败 (${HTTP_CODE})"
                cat "$RESPONSE_FILE"
                exit 1
            fi
        else
            log_info "取消发布"
            exit 0
        fi
    else
        log_error "非交互模式下不允许覆盖"
        exit 1
    fi
else
    log_error "上传失败 (HTTP ${HTTP_CODE})"
    if [ -s "$RESPONSE_FILE" ]; then
        cat "$RESPONSE_FILE"
    fi
    exit 1
fi

# 步骤 5: 触发镜像源同步（可选）
log_step "5/5 触发镜像源同步..."

SYNC_RESPONSE=$(curl -s -X POST \
    -H "Authorization: Bearer ${RELEASE_TOKEN}" \
    "${MAINTAIN_URL}/api/v1/releases/${VERSION}/sync" 2>/dev/null || echo "")

if [ -n "$SYNC_RESPONSE" ]; then
    if echo "$SYNC_RESPONSE" | jq -e '.success' > /dev/null 2>&1; then
        log_info "✓ 镜像源同步已触发"
    else
        log_warn "镜像源同步触发失败（可能未实现此功能）"
    fi
else
    log_warn "跳过镜像源同步（服务器未支持）"
fi

# 完成
log_info ""
log_info "==================== 发布完成 ===================="
log_info "版本: ${VERSION}"
log_info "状态: 已上传到 ai-native-maintain"
log_info ""
log_info "下一步:"
log_info "  1. 在 ai-native-maintain 管理界面验证发版"
log_info "  2. 通知用户新版本可用"
log_info "  3. 监控下载和安装统计"
log_info "================================================="

exit 0
