#!/usr/bin/env bash
# =====================================================================
# scripts/build-release.sh — 完整发版构建
#
# 功能：
#   - 自动递增版本号（调用 bump-version.sh）
#   - 编译主程序（make build）
#   - 编译安装器（多平台）
#   - 构建 Docker 镜像
#   - 保存离线安装包
#   - 打包完整发版包
#
# 用法：
#   ./scripts/build-release.sh                     # 完整构建
#   ./scripts/build-release.sh --skip-version-bump # 跳过版本递增
#   ./scripts/build-release.sh --platforms linux   # 仅编译 Linux 平台
#
# 输出：
#   dist/release/llm-gateway-go-{VERSION}-full.tar.gz
#   dist/release/metadata.json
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

# 解析参数
SKIP_VERSION_BUMP=false
PLATFORMS="all"

while [[ $# -gt 0 ]]; do
    case $1 in
        --skip-version-bump)
            SKIP_VERSION_BUMP=true
            shift
            ;;
        --platforms)
            PLATFORMS="$2"
            shift 2
            ;;
        *)
            log_error "未知参数: $1"
            exit 1
            ;;
    esac
done

log_info "==================== 开始完整发版构建 ===================="

# 步骤 1: 递增版本号
if [ "$SKIP_VERSION_BUMP" = false ]; then
    log_step "1/7 递增版本号..."
    ./scripts/bump-version.sh
else
    log_warn "跳过版本号递增"
fi

# 读取版本号
VERSION=$(cat VERSION 2>/dev/null || echo "unknown")
log_info "当前版本: ${VERSION}"

# 步骤 2: 编译主程序
log_step "2/7 编译主程序..."
make build

if [ $? -ne 0 ]; then
    log_error "主程序编译失败"
    exit 1
fi

# 步骤 3: 编译安装器
log_step "3/7 编译安装器（多平台）..."
./scripts/build-installer.sh --platforms "$PLATFORMS"

if [ $? -ne 0 ]; then
    log_error "安装器编译失败"
    exit 1
fi

# 步骤 4: 构建 Docker 镜像
log_step "4/7 构建 Docker 镜像..."

# 检查 Dockerfile 是否存在
if [ ! -f "Dockerfile" ]; then
    log_warn "Dockerfile 不存在，跳过镜像构建"
else
    docker build -t kx-llm-gateway-go:${VERSION} .
    docker tag kx-llm-gateway-go:${VERSION} kx-llm-gateway-go:latest
    
    if [ $? -eq 0 ]; then
        log_info "✓ Docker 镜像构建成功"
    else
        log_error "Docker 镜像构建失败"
        exit 1
    fi
fi

# 步骤 5: 保存 Docker 镜像为离线包
log_step "5/7 生成离线安装包..."
mkdir -p dist/offline

if command -v docker &> /dev/null && docker images | grep -q "kx-llm-gateway-go.*${VERSION}"; then
    log_info "保存 Docker 镜像..."
    docker save kx-llm-gateway-go:${VERSION} | gzip > dist/offline/kx-llm-gateway-go-${VERSION}.tar.gz
    
    if [ $? -eq 0 ]; then
        OFFLINE_SIZE=$(du -h dist/offline/kx-llm-gateway-go-${VERSION}.tar.gz | cut -f1)
        log_info "✓ 离线包: ${OFFLINE_SIZE}"
    else
        log_warn "离线包保存失败"
    fi
else
    log_warn "Docker 镜像不存在，跳过离线包生成"
fi

# 步骤 6: 打包完整发版包
log_step "6/7 打包完整发版包..."
mkdir -p dist/release

# 准备发版包内容
RELEASE_DIR="dist/release-tmp"
rm -rf "$RELEASE_DIR"
mkdir -p "$RELEASE_DIR"

# 复制文件
log_info "复制发版文件..."

# 主程序（如果存在）
if [ -d "bin" ]; then
    cp -r bin "$RELEASE_DIR/"
fi

# 安装器
cp -r installer/dist "$RELEASE_DIR/installer"

# 离线包（如果存在）
if [ -d "dist/offline" ] && [ -n "$(ls -A dist/offline 2>/dev/null)" ]; then
    cp -r dist/offline "$RELEASE_DIR/"
fi

# 配置和文档
for file in README.md VERSION version.json docker-compose.yml; do
    if [ -f "$file" ]; then
        cp "$file" "$RELEASE_DIR/"
    fi
done

# 升级脚本
if [ -f "scripts/upgrade.sh" ]; then
    mkdir -p "$RELEASE_DIR/scripts"
    cp scripts/upgrade.sh "$RELEASE_DIR/scripts/"
fi

# 创建 tar.gz
cd dist/release-tmp || exit 1
RELEASE_FILE="../release/llm-gateway-go-${VERSION}-full.tar.gz"
tar -czf "$RELEASE_FILE" .
cd ../..

# 清理临时目录
rm -rf "$RELEASE_DIR"

if [ -f "dist/release/llm-gateway-go-${VERSION}-full.tar.gz" ]; then
    RELEASE_SIZE=$(du -h "dist/release/llm-gateway-go-${VERSION}-full.tar.gz" | cut -f1)
    log_info "✓ 发版包: ${RELEASE_SIZE}"
else
    log_error "发版包生成失败"
    exit 1
fi

# 步骤 7: 生成元数据
log_step "7/7 生成发版元数据..."

SHA256=$(sha256sum "dist/release/llm-gateway-go-${VERSION}-full.tar.gz" | awk '{print $1}')
FILE_SIZE=$(stat -c%s "dist/release/llm-gateway-go-${VERSION}-full.tar.gz" 2>/dev/null || stat -f%z "dist/release/llm-gateway-go-${VERSION}-full.tar.gz")
BUILD_DATE=$(date -u +%Y-%m-%dT%H:%M:%SZ)

cat > dist/release/metadata.json <<EOF
{
    "version": "${VERSION}",
    "build_date": "${BUILD_DATE}",
    "file_name": "llm-gateway-go-${VERSION}-full.tar.gz",
    "file_size": ${FILE_SIZE},
    "sha256": "${SHA256}",
    "platforms": [
        "linux-amd64", "linux-arm64", "linux-mips64le", "linux-loong64",
        "darwin-amd64", "darwin-arm64",
        "windows-amd64", "windows-arm64"
    ],
    "components": {
        "main_binary": true,
        "installer": true,
        "offline_package": $([ -f "dist/offline/kx-llm-gateway-go-${VERSION}.tar.gz" ] && echo "true" || echo "false"),
        "docker_compose": $([ -f "docker-compose.yml" ] && echo "true" || echo "false")
    }
}
EOF

log_info "✓ 元数据已生成"

# 生成摘要
log_info ""
log_info "==================== 构建完成 ===================="
log_info "版本: ${VERSION}"
log_info "发版包: dist/release/llm-gateway-go-${VERSION}-full.tar.gz"
log_info "大小: ${RELEASE_SIZE}"
log_info "SHA256: ${SHA256}"
log_info ""
log_info "下一步:"
log_info "  1. 验证发版包: tar -tzf dist/release/llm-gateway-go-${VERSION}-full.tar.gz | head -20"
log_info "  2. 发布到 ai-native-maintain: ./scripts/release-publish.sh"
log_info "================================================="

exit 0
