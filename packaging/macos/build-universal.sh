#!/bin/bash
# build-universal.sh — Build Universal (arm64 + x86_64) binaries for macOS

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

# Use dedicated GOCACHE for build isolation
. "${PROJECT_ROOT}/scripts/lib/gocache.sh"
gocache_use macos-universal-build || true
OUTPUT_DIR="${1:-.}"

# ★ 2026-12-13 12h 审计轮（F-P1 · 专用构建缓存门）★★：本脚本落在
# 「在作用域内的编译型脚本」里（★ 真跑 `go build` ★）⇒ 按仓内约定必须指向
# **专用构建缓存**（scripts/lib/gocache.sh 的 gocache_use）⇒ 否则产物会写进
# 用户的全局 GOCACHE。
# ⇒ 失败安全语义与 _fpslot-make-cipher.sh / ia-preview-up.sh 逐字同款：
# ★ 建不出来就不 export（★ 不因此中断打包 ★）。
if [ -f "${PROJECT_ROOT}/scripts/lib/gocache.sh" ]; then
  # shellcheck disable=SC1091
  . "${PROJECT_ROOT}/scripts/lib/gocache.sh"
  gocache_use packaging-macos-universal || true
fi

source "${SCRIPT_DIR}/../common/detect-os.sh"
source "${SCRIPT_DIR}/../common/version-manager.sh"

if [[ "$OS" != "macos" ]]; then
  echo "ERROR: Universal binary build is only supported on macOS" >&2
  exit 1
fi

echo "Building Universal binary for $VERSION..."
echo ""

# Build CLI installer for both architectures
echo "=== Building CLI installer (amd64) ==="
cd "${PROJECT_ROOT}/installer"
GOOS=darwin GOARCH=amd64 go build -ldflags="-s -w -X main.Version=$VERSION" \
  -o "${OUTPUT_DIR}/llm-gw-installer-amd64" ./cmd/llm-gw-installer/

echo "✓ llm-gw-installer-amd64"

echo ""
echo "=== Building CLI installer (arm64) ==="
GOOS=darwin GOARCH=arm64 go build -ldflags="-s -w -X main.Version=$VERSION" \
  -o "${OUTPUT_DIR}/llm-gw-installer-arm64" ./cmd/llm-gw-installer/

echo "✓ llm-gw-installer-arm64"

cd - > /dev/null

# Merge using lipo
echo ""
echo "=== Merging into Universal binary ==="
lipo -create \
  "${OUTPUT_DIR}/llm-gw-installer-amd64" \
  "${OUTPUT_DIR}/llm-gw-installer-arm64" \
  -output "${OUTPUT_DIR}/llm-gw-installer-universal"

chmod +x "${OUTPUT_DIR}/llm-gw-installer-universal"

echo "✓ llm-gw-installer-universal"

# Verify architecture
echo ""
echo "=== Verifying architecture ==="
lipo -info "${OUTPUT_DIR}/llm-gw-installer-universal"

# Build Wails GUI (auto-detects universal)
echo ""
echo "=== Building Wails GUI application ==="
cd "${PROJECT_ROOT}/installer-gui"
wails build -platform darwin/universal -output "llm-gateway-gui" -ldflags "-s -w -X main.Version=$VERSION"

if [[ -d "build/bin/llm-gateway-gui.app" ]]; then
  cp -r "build/bin/llm-gateway-gui.app" "${OUTPUT_DIR}/"
  echo "✓ llm-gateway-gui.app"
else
  echo "⚠️  Wails GUI build may not have created .app bundle"
fi

cd - > /dev/null

echo ""
echo "✅ Universal binary build complete"
