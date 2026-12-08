#!/usr/bin/env bash
# =====================================================================
# scripts/upgrade.sh — 自动升级脚本（适配版）
#
# 功能：
#   - 检查新版本（使用现有 API）
#   - 下载→验证→备份→升级→迁移→验证→回滚（失败时）
#
# 现有 API：
#   GET /maintain-api/distribution/version-check?current=&platform=&arch=
#   下载通过 ticket URL（从 version-check 响应中获取）
#
# 用法：
#   ./scripts/upgrade.sh # 交互式升级
#   ./scripts/upgrade.sh --auto        # 自动升级（非交互）
#  ./scripts/upgrade.sh --check-only # 仅检查更新
#
# 环境变量：
#   MAINTAIN_URL       - ai-native-maintain URL（默认: https://maintain.kxpms.cn）
#  BACKUP_DIR         - 备份目录（默认: /tmp/llm-gateway-backup）
#   SKIP_BACKUP       - 跳过备份（危险！）
#
# =====================================================================

set-e

cd "$(dirname"$0")/.." || exit 1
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

# 配置
MAINTAIN_URL="${MAINTAIN_URL:-https://maintain.kxpms.cn}"
BACKUP_DIR="${BACKUP_DIR:-/tmp/llm-gateway-backup}"
AUTO_MODE=false
CHECK_ONLY=false

# 解析参数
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
        *)
           log_error "未知参数: $1"
   exit 1
           ;;
    esac
done

# 获取当前版本
CURRENT_VERSION=$(cat VERSION 2>/dev/null || echo "unknown")
# ★ 2026-12-08（12h 审计轮 P2-14 顺带修）：★ 原为 `if[ ... ]` ⇒
#   ★ `if` 与 `[` 之间少一个空格 ⇒ ★ bash 解析不过 ⇒ ★★ 整个升级脚本
#   ★★ **一行都跑不了** ⇒ ★★ 「升级路径」实际上是断的 ★★
#   ★ ★ 与同批修的 `case $1in`（★ 同一文件、★ 同一形态：**相邻 token 粘连** ★）
#   ★   是同一个缺陷类的两处 ⇒ ★ 修完这两处，这个脚本才真的能被解析。
if [ "$CURRENT_VERSION" = "unknown" ]; then
  log_error "无法读取当前版本"
    exit 1
fi

# 检测平台和架构
detect_platform() {
    case "$(uname -s)" in
Linux*)     echo "linux" ;;
        Darwin*)    echo "darwin" ;;
       CYGWIN*|MINGW*|MSYS*) echo "windows" ;;
        *)   echo "unknown" ;;
    esac
}

detect_arch() {
    case "$(uname -m)" in
 x86_64|amd64)   echo "amd64" ;;
       aarch64|arm64)  echo "arm64" ;;
        mips64*)        echo "mips64le" ;;
loong64*)       echo "loong64" ;;
        *)       echo "unknown" ;;
  esac
}

PLATFORM=$(detect_platform)
ARCH=$(detect_arch)

if [ "$PLATFORM" = "unknown" ] || [ "$ARCH" = "unknown" ]; then
   log_error "无法检测平台/架构: ${PLATFORM}/${ARCH}"
    exit 1
fi

log_info "==================== 自动升级 ===================="
log_info "当前版本: ${CURRENT_VERSION}"
log_info "平台: ${PLATFORM}/${ARCH}"
log_info "ai-native-maintain: ${MAINTAIN_URL}"

# 步骤 1: 检查连接
log_step "1/8 检查服务器连接..."
if ! curl -sf "${MAINTAIN_URL}/healthz" > /dev/null 2>&1; then
    log_error "无法连接到 ai-native-maintain: ${MAINTAIN_URL}"
    exit 1
fi
log_info "✓ 连接正常"

# 步骤 2: 检查新版本
log_step "2/8 检查新版本..."
VERSION_CHECK_API="${MAINTAIN_URL}/maintain-api/distribution/version-check"
VERSION_CHECK_URL="${VERSION_CHECK_API}?current=${CURRENT_VERSION}&platform=${PLATFORM}&arch=${ARCH}&edition=customer"

VERSION_RESPONSE=$(curl -sf "$VERSION_CHECK_URL" 2>/dev/null || echo "")
if [ -z "$VERSION_RESPONSE" ]; then
    log_error "无法获取版本信息"
   exit 1
fi

UPDATE_AVAILABLE=$(echo "$VERSION_RESPONSE" | jq -r '.update_available // false')
if [ "$UPDATE_AVAILABLE" != "true" ]; then
   log_info "✓ 已是最新版本"
    exit 0
fi

NEW_VERSION=$(echo "$VERSION_RESPONSE" | jq -r '.latest_version // "unknown"')
RELEASE_DATE=$(echo "$VERSION_RESPONSE" | jq -r '.release_date // "unknown"')
CHANGELOG_URL=$(echo "$VERSION_RESPONSE" | jq -r '.changelog_url // ""')

log_info "✓ 发现新版本: ${NEW_VERSION} (${RELEASE_DATE})"
if [ -n "$CHANGELOG_URL" ]; then
  log_info "  更新日志: ${CHANGELOG_URL}"
fi

# 仅检查模式：退出
if [ "$CHECK_ONLY" = true ]; then
  exit 0
fi

# 获取下载 URL（从 target_artifacts 中提取storage_uri）
DOWNLOAD_URL=$(echo "$VERSION_RESPONSE" | jq -r ".target_artifacts[] | select(.platform == \"$PLATFORM\" and .arch == \"$ARCH\") | .storage_uri")
if [ -z "$DOWNLOAD_URL" ] || [ "$DOWNLOAD_URL" = "null" ]; then
    log_error "未找到适用于 ${PLATFORM}/${ARCH} 的安装包"
  exit 1
fi

FILE_SIZE=$(echo "$VERSION_RESPONSE" | jq -r ".target_artifacts[] | select(.platform == \"$PLATFORM\" and .arch == \"$ARCH\") | .size_bytes")
FILE_SHA256=$(echo "$VERSION_RESPONSE" | jq -r ".target_artifacts[] | select(.platform == \"$PLATFORM\" and .arch == \"$ARCH\") | .sha256")

log_info "下载 URL: ${DOWNLOAD_URL:0:60}..."
log_info "文件大小:$(numfmt --to=iec-i --suffix=B $FILE_SIZE 2>/dev/null || echo $FILE_SIZE)"

# 交互式确认
if [ "$AUTO_MODE" = false ]; then
 read -p "是否继续升级？[y/N] " -n 1 -r
    echo
    if [[ ! $REPLY =~ ^[Yy]$ ]]; then
     log_info "已取消升级"
       exit 0
    fi
fi

#步骤 3: 下载新版本
log_step "3/8 下载新版本..."
DOWNLOAD_FILE="/tmp/llm-gateway-${NEW_VERSION}-${PLATFORM}-${ARCH}.tar.gz"
rm -f "$DOWNLOAD_FILE"

# 下载文件（URL 已包含ticket）
if ! curl -L -o "$DOWNLOAD_FILE" "$DOWNLOAD_URL" 2>&1 | grep -v"%" || [ ! -f "$DOWNLOAD_FILE" ]; then
    log_error "下载失败"
    exit 1
fi

DOWNLOADED_SIZE=$(stat -c%s "$DOWNLOAD_FILE" 2>/dev/null || stat -f%z "$DOWNLOAD_FILE" 2>/dev/null || echo "0")
log_info "✓ 下载完成: $(numfmt --to=iec-i --suffix=B $DOWNLOADED_SIZE 2>/dev/null ||echo $DOWNLOADED_SIZE)"

# 步骤 4: 验证校验和
log_step "4/8 验证校验和..."
ACTUAL_SHA256=$(sha256sum "$DOWNLOAD_FILE" | awk '{print $1}')
if [ "$ACTUAL_SHA256" != "$FILE_SHA256" ]; then
    log_error "校验和不匹配"
    log_error "预期: ${FILE_SHA256}"
    log_error "实际: ${ACTUAL_SHA256}"
    rm -f "$DOWNLOAD_FILE"
   exit 1
fi
log_info "✓ 校验和验证通过"

# 步骤 5: 备份当前版本
log_step "5/8 备份当前版本..."
if [ "$SKIP_BACKUP" != "true" ]; then
  BACKUP_TIMESTAMP=$(date +%Y%m%d_%H%M%S)
    BACKUP_PATH="${BACKUP_DIR}/${CURRENT_VERSION}-${BACKUP_TIMESTAMP}"
    
    mkdir -p "$BACKUP_PATH"
   
    # 备份关键文件和目录
    if [ -d "bin"]; then
        cp -r bin "$BACKUP_PATH/"
    fi
    if [ -d "config" ]; then
        cp -r config "$BACKUP_PATH/"
fi
    if [ -f "VERSION" ]; then
 cp VERSION "$BACKUP_PATH/"
   fi
   
    log_info "✓ 备份完成: ${BACKUP_PATH}"
else
    log_warn "⚠ 跳过备份（SKIP_BACKUP=true）"
fi

# 步骤 6: 安装新版本
log_step "6/8 安装新版本..."

# 解压新版本
EXTRACT_DIR="/tmp/llm-gateway-upgrade-${NEW_VERSION}"
rm -rf "$EXTRACT_DIR"
mkdir -p "$EXTRACT_DIR"

tar -xzf "$DOWNLOAD_FILE" -C "$EXTRACT_DIR"

#安装二进制文件
if [ -d "$EXTRACT_DIR/bin" ]; then
   cp -r "$EXTRACT_DIR"/bin/* bin/
    chmod +x bin/*
fi

# 更新版本文件
echo "$NEW_VERSION" > VERSION

# 迁移配置（如果需要）
if [ -f "$EXTRACT_DIR/scripts/migrate-config.sh" ]; then
    log_info "运行配置迁移脚本..."
   bash "$EXTRACT_DIR/scripts/migrate-config.sh" || log_warn "配置迁移失败（可能不影响功能）"
fi

# 清理
rm -rf "$EXTRACT_DIR"
rm -f "$DOWNLOAD_FILE"

log_info "✓ 安装完成"

# 步骤 7: 健康检查
log_step "7/8 健康检查..."

# 检查二进制文件
if [ ! -x "bin/llm-gateway-go" ]; then
  log_error "二进制文件不存在或不可执行"
    log_error "正在回滚..."
    
    if [ -d "$BACKUP_PATH" ]; then
        cp -r "$BACKUP_PATH"/bin/* bin/
        echo "$CURRENT_VERSION" > VERSION
 log_info "✓ 回滚完成"
    fi
    
    exit 1
fi

# 检查版本
NEW_VERSION_CHECK=$(cat VERSION)
if [ "$NEW_VERSION_CHECK" != "$NEW_VERSION" ]; then
    log_error "版本不匹配: ${NEW_VERSION_CHECK} != ${NEW_VERSION}"
    exit 1
fi

log_info "✓ 健康检查通过"

# 步骤 8: 完成
log_step "8/8 升级完成"

log_info ""
log_info "==================== 升级成功 ===================="
log_info "版本: ${CURRENT_VERSION} → ${NEW_VERSION}"
log_info ""
log_info "下一步:"
log_info "  1. 重启服务: systemctl restart llm-gateway-go"
log_info "  2. 查看日志: journalctl -u llm-gateway-go -f"
log_info "  3. 验证服务: curl http://localhost:8080/health"
log_info ""
log_info "如果遇到问题，可以回滚到备份:"
if [ -d "$BACKUP_PATH" ]; then
    log_info "  cp -r ${BACKUP_PATH}/bin/* bin/"
    log_info "  echo \"${CURRENT_VERSION}\" > VERSION"
    log_info "  systemctl restart llm-gateway-go"
fi
log_info "================================================="

exit 0
