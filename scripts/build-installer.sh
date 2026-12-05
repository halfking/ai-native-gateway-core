#!/usr/bin/env bash
# =====================================================================
# scripts/build-installer.sh — 编译安装器（多平台）
#
# 功能：
#   - 编译 installer 为多平台二进制
#   - 支持 Linux/macOS/Windows (amd64/arm64)
#   - 支持国产平台（mips64le/loong64）
#   - 输出到 installer/dist/
#
# 用法：
#   ./scripts/build-installer.sh                    # 编译所有平台
#   ./scripts/build-installer.sh --platforms linux  # 仅编译 Linux
#
# 输出：
#   installer/dist/llm-gw-installer-{OS}-{ARCH}[.exe]
#
# =====================================================================

set -e

cd "$(dirname "$0")/.." || exit 1
PROJECT_ROOT=$(pwd)

# 颜色输出
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

log_info() {
    echo -e "${GREEN}[INFO]${NC} $*"
}

log_warn() {
    echo -e "${YELLOW}[WARN]${NC} $*"
}

log_error() {
    echo -e "${RED}[ERROR]${NC} $*"
}

# 检查 installer 目录
if [ ! -d "installer" ]; then
    log_error "installer 目录不存在"
    exit 1
fi

cd installer || exit 1

# 读取版本号
VERSION=$(cat ../VERSION 2>/dev/null || echo "unknown")
GIT_SHA=$(git rev-parse --short HEAD 2>/dev/null || echo "unknown")
BUILD_DATE=$(date +%Y%m%d-%H%M%S)

log_info "开始编译安装器"
log_info "版本: $VERSION"
log_info "Git SHA: $GIT_SHA"
log_info "构建时间: $BUILD_DATE"

# 清理旧产物
log_info "清理旧产物..."
rm -rf dist
mkdir -p dist

# 编译参数
LDFLAGS="-s -w"
LDFLAGS="$LDFLAGS -X main.Version=$VERSION"
LDFLAGS="$LDFLAGS -X main.GitSHA=$GIT_SHA"
LDFLAGS="$LDFLAGS -X main.BuildDate=$BUILD_DATE"

# 解析命令行参数
PLATFORMS="all"
while [[ $# -gt 0 ]]; do
    case $1 in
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

# 编译函数
build_platform() {
    local os=$1
    local arch=$2
    local output_name="llm-gw-installer-${os}-${arch}"
    
    if [ "$os" = "windows" ]; then
        output_name="${output_name}.exe"
    fi
    
    log_info "编译: ${os}/${arch} -> dist/${output_name}"
    
    GOOS=$os GOARCH=$arch go build \
        -ldflags="$LDFLAGS" \
        -o "dist/${output_name}" \
        ./cmd/llm-gw-installer/
    
    if [ $? -eq 0 ]; then
        local size=$(du -h "dist/${output_name}" | cut -f1)
        log_info "✓ ${output_name} (${size})"
    else
        log_error "✗ ${os}/${arch} 编译失败"
        return 1
    fi
}

# 编译所有平台
if [ "$PLATFORMS" = "all" ] || [ "$PLATFORMS" = "linux" ]; then
    log_info "=== 编译 Linux 平台 ==="
    build_platform linux amd64
    build_platform linux arm64
    build_platform linux mips64le  # 龙芯
    build_platform linux loong64   # 龙架构
fi

if [ "$PLATFORMS" = "all" ] || [ "$PLATFORMS" = "darwin" ]; then
    log_info "=== 编译 macOS 平台 ==="
    build_platform darwin amd64
    build_platform darwin arm64
fi

if [ "$PLATFORMS" = "all" ] || [ "$PLATFORMS" = "windows" ]; then
    log_info "=== 编译 Windows 平台 ==="
    build_platform windows amd64
    build_platform windows arm64
fi

# 生成校验和
log_info "生成校验和..."
cd dist || exit 1
sha256sum llm-gw-installer-* > SHA256SUMS
cd ..

# 统计
BINARY_COUNT=$(ls -1 dist/llm-gw-installer-* 2>/dev/null | wc -l)
TOTAL_SIZE=$(du -sh dist 2>/dev/null | cut -f1)

log_info ""
log_info "==================== 编译完成 ===================="
log_info "二进制数量: ${BINARY_COUNT}"
log_info "总大小: ${TOTAL_SIZE}"
log_info "输出目录: ${PROJECT_ROOT}/installer/dist/"
log_info ""
log_info "下一步: 运行 ./scripts/build-release.sh 打包完整发版包"
log_info "================================================="

exit 0
