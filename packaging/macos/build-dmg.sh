#!/bin/bash
# build-dmg.sh — Create macOS DMG package from application binaries

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
DMG_NAME="${1:-llm-gateway.dmg}"
SOURCE_APP="${2:-.}"

source "${SCRIPT_DIR}/../common/detect-os.sh"
source "${SCRIPT_DIR}/../common/version-manager.sh"

if [[ "$OS" != "macos" ]]; then
  echo "ERROR: DMG build is only supported on macOS" >&2
  exit 1
fi

echo "Creating DMG: $DMG_NAME (v$VERSION)..."

# Create temporary directory for DMG contents
TEMP_DMG_DIR=$(mktemp -d)
trap "rm -rf $TEMP_DMG_DIR" EXIT

echo "=== Preparing DMG contents ==="

# Copy application
if [[ -d "$SOURCE_APP/llm-gateway-gui.app" ]]; then
  cp -r "$SOURCE_APP/llm-gateway-gui.app" "$TEMP_DMG_DIR/"
  echo "✓ Copied application"
else
  echo "ERROR: llm-gateway-gui.app not found at $SOURCE_APP" >&2
  exit 1
fi

# Copy documentation
if [[ -f "$PROJECT_ROOT/README.md" ]]; then
  cp "$PROJECT_ROOT/README.md" "$TEMP_DMG_DIR/README.md"
  echo "✓ Copied README"
fi

if [[ -f "$PROJECT_ROOT/LICENSE" ]]; then
  cp "$PROJECT_ROOT/LICENSE" "$TEMP_DMG_DIR/LICENSE.txt"
  echo "✓ Copied LICENSE"
fi

# Create Applications symlink
ln -s /Applications "$TEMP_DMG_DIR/Applications"
echo "✓ Created Applications symlink"

# Create temporary DMG (uncompressed for modification)
TEMP_DMG=$(mktemp).dmg
hdiutil create -volname "LLM Gateway $VERSION" -srcfolder "$TEMP_DMG_DIR" \
  -ov -format UDZO -imagekey zlib-level=9 "$TEMP_DMG"

echo "✓ Created temporary DMG"

# Apply layout using AppleScript (optional)
if command -v osascript &>/dev/null && [[ -f "$SCRIPT_DIR/dmg-layout.applescript" ]]; then
  echo "=== Applying DMG layout ==="
  osascript "$SCRIPT_DIR/dmg-layout.applescript" "$TEMP_DMG" || \
    echo "⚠️  DMG layout customization skipped"
fi

# Move to final location and compress
mv "$TEMP_DMG" "$DMG_NAME"
echo ""
echo "✅ DMG created: $(ls -lh "$DMG_NAME" | awk '{print $9, "(" $5 ")"}')"

# Generate checksum
if command -v shasum &>/dev/null; then
  shasum -a 256 "$DMG_NAME" > "${DMG_NAME}.sha256"
  cat "${DMG_NAME}.sha256"
fi
