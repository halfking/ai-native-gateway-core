#!/bin/bash
# build-universal.sh — Build Universal (arm64 + x86_64) binaries for macOS

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

# Use dedicated GOCACHE for build isolation
. "${PROJECT_ROOT}/scripts/lib/gocache.sh"
gocache_use macos-universal-build || true
OUTPUT_DIR="${1:-.}"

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
