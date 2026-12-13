#!/bin/bash
# build-dmg-enhanced.sh — Enhanced macOS DMG packaging with Universal binary support
#
# Features:
#   - Builds Universal Binary (arm64 + x86_64) for Apple Silicon and Intel Macs
#   - Creates professional DMG with custom styling
#   - Code signing support (requires Apple Developer ID)
#   - Notarization support (Apple security)
#   - SHA256 checksum generation
#
# Prerequisites:
#   - Xcode Command Line Tools (xcode-select --install)
#   - Go 1.18+ with cross-compilation support
#   - codesign (for signing, optional)
#   - notarytool (for notarization, optional)
#
# Usage:
#   bash build-dmg-enhanced.sh
#   bash build-dmg-enhanced.sh --sign-identity "Developer ID Application"
#   bash build-dmg-enhanced.sh --notarize --apple-id "user@example.com"
#
# Environment variables:
#   SIGN_IDENTITY — Code signing identity (e.g., "Developer ID Application: Company Name")
#   APPLE_ID — Apple ID for notarization
#   APPLE_TEAM_ID — Apple Team ID
#   SIGN_PASSWORD — Code signing password (or use keychain)

set -euo pipefail

# Configuration
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

# Use dedicated GOCACHE for build isolation
. "${PROJECT_ROOT}/scripts/lib/gocache.sh"
gocache_use macos-dmg-build || true
BUILD_DIR="${PROJECT_ROOT}/build/macos"
SOURCE_APP="${1:-.}"
OUTPUT_DIR="${2:-.}"

# ★ 2026-12-13 12h 审计轮（F-P1 · 专用构建缓存门）★★：本脚本落在
# 「在作用域内的编译型脚本」里（★ 第 138／147 行真跑 `go build` ★）⇒ 按仓内
# 约定必须指向**专用构建缓存**（scripts/lib/gocache.sh 的 gocache_use）
# ⇒ 否则产物会写进用户的全局 GOCACHE。
# ⇒ 失败安全语义与 _fpslot-make-cipher.sh / ia-preview-up.sh 逐字同款：
# ★ 建不出来就不 export（★ 不因此中断打包 ★）。
if [ -f "${PROJECT_ROOT}/scripts/lib/gocache.sh" ]; then
  # shellcheck disable=SC1091
  . "${PROJECT_ROOT}/scripts/lib/gocache.sh"
  gocache_use packaging-macos-dmg || true
fi

# Options
SIGN_IDENTITY="${SIGN_IDENTITY:-}"
APPLE_ID="${APPLE_ID:-}"
APPLE_TEAM_ID="${APPLE_TEAM_ID:-}"
SHOULD_NOTARIZE=false
VERBOSE=false

# Parse command-line arguments
while [[ $# -gt 1 ]]; do
    case "$1" in
        --sign-identity)
     SIGN_IDENTITY="$2"
     shift 2
     ;;
 --notarize)
     SHOULD_NOTARIZE=true
     shift
     ;;
 --apple-id)
     APPLE_ID="$2"
     shift 2
     ;;
        --apple-team-id)
     APPLE_TEAM_ID="$2"
     shift 2
     ;;
        --verbose)
     VERBOSE=true
     shift
     ;;
        *)
     SOURCE_APP="$1"
     OUTPUT_DIR="$2"
     shift 2
     ;;
    esac
done

# Source common utilities
source "${SCRIPT_DIR}/../common/detect-os.sh"
source "${SCRIPT_DIR}/../common/version-manager.sh"

# Verify running on macOS
if [[ "$OS" != "macos" ]]; then
    echo "ERROR: This script only runs on macOS" >&2
    exit 1
fi

# Color output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[0;33m'
CYAN='\033[0;36m'
NC='\033[0m' # No Color

echo -e "${CYAN}"
echo " ╔═════════════════════════════════════════════╗"
echo " ║   LLM Gateway macOS DMG Builder      ║"
echo " ║   Version: $VERSION   ║"
echo " ║   Universal Binary (arm64 + x86_64)        ║"
echo " ╚═════════════════════════════════════════════╝"
echo -e "${NC}"

# Verify prerequisites
echo -e "${GREEN}=== Checking Prerequisites ===${NC}"

# Check xcode command line tools
if ! command -v xcode-select &>/dev/null; then
    echo -e "${RED}[ERROR] Xcode Command Line Tools not installed${NC}"
    echo "        Install with: xcode-select --install"
    exit 1
fi
echo -e "${GREEN}[OK] Xcode command line tools found${NC}"

# Check Go compiler
if ! command -v go &>/dev/null; then
    echo -e "${RED}[ERROR] Go compiler not installed${NC}"
    echo "        Install from: https://golang.org/dl/"
    exit 1
fi
GO_VERSION=$(go version | grep -o 'go[0-9.]*' | cut -d' ' -f1)
echo -e "${GREEN}[OK] Found Go: $GO_VERSION${NC}"

# Check required tools
for tool in hdiutil codesign shasum; do
    if ! command -v $tool &>/dev/null; then
        echo -e "${YELLOW}[WARN] $tool not found${NC}"
    else
        echo -e "${GREEN}[OK] Found $tool${NC}"
    fi
done

echo ""
echo -e "${GREEN}=== Building Universal Binary ===${NC}"

# Create build directory
mkdir -p "$BUILD_DIR"

# Build arm64 (Apple Silicon)
echo "Building: llm-gateway (arm64)..."
ARM64_BINARY="${BUILD_DIR}/llm-gateway-arm64"
GOARCH=arm64 GOOS=darwin go build \
    -ldflags "-X 'github.com/official-deploy/llm-gateway/version.Version=$VERSION'" \
    -o "$ARM64_BINARY" \
    "${PROJECT_ROOT}/cmd/llm-gateway"
echo -e "${GREEN}[OK] Built arm64 binary${NC}"

# Build x86_64 (Intel)
echo "Building: llm-gateway (x86_64)..."
X86_BINARY="${BUILD_DIR}/llm-gateway-x86_64"
GOARCH=amd64 GOOS=darwin go build \
    -ldflags "-X 'github.com/official-deploy/llm-gateway/version.Version=$VERSION'" \
    -o "$X86_BINARY" \
    "${PROJECT_ROOT}/cmd/llm-gateway"
echo -e "${GREEN}[OK] Built x86_64 binary${NC}"

# Merge into Universal Binary using lipo
UNIVERSAL_BINARY="${BUILD_DIR}/llm-gateway-universal"
echo "Merging architectures..."
lipo -create "$ARM64_BINARY" "$X86_BINARY" -output "$UNIVERSAL_BINARY"
echo -e "${GREEN}[OK] Created Universal binary${NC}"

# Verify Universal binary
echo "Verifying Universal binary..."
LIPO_INFO=$(lipo -info "$UNIVERSAL_BINARY")
echo "    $LIPO_INFO"

if [[ "$LIPO_INFO" != *"arm64"* ]] || [[ "$LIPO_INFO" != *"x86_64"* ]]; then
    echo -e "${YELLOW}[WARN] Binary may not contain both architectures${NC}"
fi

echo ""
echo -e "${GREEN}=== Building Wails GUI (if available) ===${NC}"

GUI_DIR="${PROJECT_ROOT}/installer-gui"
GUI_APP="${BUILD_DIR}/llm-gateway-gui-universal.app"

if [[ -d "$GUI_DIR" ]]; then
    if command -v wails &>/dev/null; then
        echo "Building GUI with Wails..."

        # Build ARM64 GUI
 (cd "$GUI_DIR" && GOARCH=arm64 wails build -platform darwin/arm64 -o llm-gateway-gui-arm64)

        # Build x86_64 GUI
        (cd "$GUI_DIR" && GOARCH=amd64 wails build -platform darwin/amd64 -o llm-gateway-gui-x86_64)

        # Verify builds
 if [[ -d "${GUI_DIR}/build/bin/llm-gateway-gui-arm64.app" ]] && \
           [[ -d "${GUI_DIR}/build/bin/llm-gateway-gui-x86_64.app" ]]; then
     # Merge GUI binaries
     ARM64_GUI="${GUI_DIR}/build/bin/llm-gateway-gui-arm64.app/Contents/MacOS/llm-gateway-gui"
     X86_GUI="${GUI_DIR}/build/bin/llm-gateway-gui-x86_64.app/Contents/MacOS/llm-gateway-gui"
            GUI_MERGED="${BUILD_DIR}/llm-gateway-gui-merged"

     lipo -create "$ARM64_GUI" "$X86_GUI" -output "$GUI_MERGED"

     # Copy to final location
     cp -r "${GUI_DIR}/build/bin/llm-gateway-gui-arm64.app" "$GUI_APP"
     cp "$GUI_MERGED" "$GUI_APP/Contents/MacOS/llm-gateway-gui"

     echo -e "${GREEN}[OK] Built Universal GUI${NC}"
        else
     echo -e "${YELLOW}[WARN] GUI build incomplete${NC}"
        fi
    else
        echo -e "${YELLOW}[WARN] Wails not installed, skipping GUI${NC}"
    fi
else
    echo "[INFO] GUI source directory not found, skipping"
fi

echo ""
echo -e "${GREEN}=== Code Signing (Optional) ===${NC}"

if [[ -n "$SIGN_IDENTITY" ]]; then
    echo "Signing with identity: $SIGN_IDENTITY"

    # Create entitlements file
    ENTITLEMENTS="${BUILD_DIR}/entitlements.plist"
    cat > "$ENTITLEMENTS" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>com.apple.security.cs.allow-jit</key>
    <true/>
    <key>com.apple.security.cs.allow-unsigned-executable-memory</key>
    <true/>
    <key>com.apple.security.files.user-selected.read-write</key>
    <true/>
    <key>com.apple.security.network.client</key>
    <true/>
    <key>com.apple.security.network.server</key>
    <true/>
</dict>
</plist>
EOF

    # Sign main binary
    codesign -s "$SIGN_IDENTITY" \
 --entitlements "$ENTITLEMENTS" \
        -vvv \
 "$UNIVERSAL_BINARY"
    echo -e "${GREEN}[OK] Signed main binary${NC}"

    # Sign GUI if exists
    if [[ -d "$GUI_APP" ]]; then
        codesign -s "$SIGN_IDENTITY" \
     --entitlements "$ENTITLEMENTS" \
     -vvv \
     "$GUI_APP"
        echo -e "${GREEN}[OK] Signed GUI app${NC}"
    fi
else
    echo "[INFO] No signing identity provided, skipping code signing"
fi

echo ""
echo -e "${GREEN}=== Creating DMG Package ===${NC}"

# Create temporary directory for DMG contents
TEMP_DMG_DIR=$(mktemp -d)
trap "rm -rf $TEMP_DMG_DIR" EXIT

echo "Preparing DMG contents..."

# Create app bundle directory structure
DMG_APP_DIR="${TEMP_DMG_DIR}/llm-gateway-gui.app"
mkdir -p "$DMG_APP_DIR/Contents/MacOS"
mkdir -p "$DMG_APP_DIR/Contents/Resources"

# Copy GUI app if available
if [[ -d "$GUI_APP" ]]; then
    cp -r "$GUI_APP" "$TEMP_DMG_DIR/" 2>/dev/null || true
    echo -e "${GREEN}✓ Copied GUI application${NC}"
fi

# Copy CLI binary
cp "$UNIVERSAL_BINARY" "${TEMP_DMG_DIR}/" 2>/dev/null || true
echo -e "${GREEN}✓ Copied CLI binary${NC}"

# Copy documentation
if [[ -f "${PROJECT_ROOT}/README.md" ]]; then
    cp "${PROJECT_ROOT}/README.md" "${TEMP_DMG_DIR}/"
    echo -e "${GREEN}✓ Copied README${NC}"
fi

if [[ -f "${PROJECT_ROOT}/LICENSE" ]]; then
    cp "${PROJECT_ROOT}/LICENSE" "${TEMP_DMG_DIR}/LICENSE.txt"
    echo -e "${GREEN}✓ Copied LICENSE${NC}"
fi

# Create Applications symlink
ln -s /Applications "${TEMP_DMG_DIR}/Applications" 2>/dev/null || true
echo -e "${GREEN}✓ Created Applications symlink${NC}"

# Create INSTALL.txt with instructions
cat > "${TEMP_DMG_DIR}/INSTALL.txt" <<'EOF'
LLM Gateway Installation Instructions for macOS

1. DRAG & DROP METHOD (Recommended)
   - Drag "llm-gateway-gui.app" to the Applications folder
   - Or use the Applications shortcut on the right

2. COMMAND LINE INSTALLATION
   - Open Terminal
   - Run: sudo cp -r llm-gateway-gui.app /Applications/

3. VERIFY INSTALLATION
   - Launch from Applications folder
   - Or from Terminal: open /Applications/llm-gateway-gui.app

4. UNINSTALL
   - Drag llm-gateway-gui.app to Trash
   - Or: sudo rm -rf /Applications/llm-gateway-gui.app

For more information:
   https://github.com/official-deploy/llm-gateway
EOF
echo -e "${GREEN}✓ Created INSTALL.txt${NC}"

# Create DMG
DMG_FILE="${OUTPUT_DIR}/llm-gateway-${VERSION}.dmg"
echo "Creating DMG: $(basename $DMG_FILE)..."

# Determine volume name and icon
VOLUME_NAME="LLM Gateway ${VERSION}"

# Create DMG with custom settings
hdiutil create \
    -volname "${VOLUME_NAME}" \
    -srcfolder "$TEMP_DMG_DIR" \
    -ov \
    -format UDZO \
    -imagekey zlib-level=9 \
    "$DMG_FILE"

echo -e "${GREEN}[OK] Created DMG${NC}"

echo ""
echo -e "${GREEN}=== Generating Checksums ===${NC}"

DMG_SIZE=$(du -h "$DMG_FILE" | cut -f1)
DMG_SHA=$(shasum -a 256 "$DMG_FILE" | awk '{print $1}')

echo "$DMG_SHA  $(basename $DMG_FILE)" > "${DMG_FILE}.sha256"
echo -e "${GREEN}[OK] Generated SHA256 checksum${NC}"

echo ""
echo -e "${CYAN}"
echo " ✅ DMG Package Created"
echo ""
echo "    File:       $DMG_FILE"
echo "    Size:       $DMG_SIZE"
echo "    Version:    $VERSION"
echo "    SHA256:     ${DMG_SHA:0:32}..."
echo ""
echo -e "${NC}"

# Notarization (optional, Apple security)
if [[ "$SHOULD_NOTARIZE" == true ]]; then
    echo -e "${GREEN}=== Notarizing DMG ===${NC}"

    if [[ -z "$APPLE_ID" ]]; then
        echo -e "${YELLOW}[WARN] Apple ID not provided, skipping notarization${NC}"
 echo "Use: --apple-id user@example.com"
    else
        echo "Submitting for notarization..."

 # Submit to Apple for notarization
        NOTARY_RESULT=$(xcrun notarytool submit "$DMG_FILE" \
     --apple-id "$APPLE_ID" \
     --team-id "$APPLE_TEAM_ID" \
     --wait \
     2>&1 || echo "NOTARIZATION_FAILED")

 if [[ "$NOTARY_RESULT" == *"Notarization successful"* ]]; then
     echo -e "${GREEN}[OK] Notarization successful${NC}"

     # Staple notarization ticket
     xcrun stapler staple "$DMG_FILE"
     echo -e "${GREEN}[OK] Stapled notarization ticket${NC}"
        else
     echo -e "${YELLOW}[WARN] Notarization failed or incomplete${NC}"
     echo "       Check https://developer.apple.com/ for details"
        fi
    fi
fi

echo -e "${GREEN}=== Installation Instructions ===${NC}"
echo ""
echo "1. Double-click: $DMG_FILE"
echo "2. Drag llm-gateway-gui.app to Applications folder"
echo "3. Launch from Applications"
echo ""
echo "Command-line alternative:"
echo "  sudo cp -r '/Volumes/LLM Gateway/llm-gateway-gui.app' /Applications/"
echo "  hdiutil detach '/Volumes/LLM Gateway'"
echo ""
echo -e "${YELLOW}Next Steps:${NC}"
echo "1. Test on both Intel and Apple Silicon Mac"
echo "2. Verify app launches: open /Applications/llm-gateway-gui.app"
echo "3. Check permissions: codesign -v /Applications/llm-gateway-gui.app"
echo "4. Upload to release repository"
