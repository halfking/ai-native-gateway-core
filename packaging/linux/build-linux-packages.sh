#!/bin/bash
# build-linux-packages.sh — Build deb, rpm, and tar.gz packages for Linux

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
OUTPUT_DIR="${1:-.}"

source "${SCRIPT_DIR}/../common/detect-os.sh"
source "${SCRIPT_DIR}/../common/version-manager.sh"

echo "Building Linux packages for $VERSION..."
echo ""

# Create temporary build directory
BUILD_DIR=$(mktemp -d)
trap "rm -rf $BUILD_DIR" EXIT

# ===== DEB PACKAGE =====
echo "=== Building DEB package ==="

DEB_DIR="$BUILD_DIR/deb"
mkdir -p "$DEB_DIR/DEBIAN" "$DEB_DIR/usr/bin" "$DEB_DIR/etc/llm-gateway" "$DEB_DIR/lib/systemd/system"

# Copy binary
if [[ -f "$OUTPUT_DIR/llm-gw-installer" ]]; then
  cp "$OUTPUT_DIR/llm-gw-installer" "$DEB_DIR/usr/bin/llm-gw-installer"
  chmod +x "$DEB_DIR/usr/bin/llm-gw-installer"
else
  echo "ERROR: llm-gw-installer binary not found at $OUTPUT_DIR" >&2
  exit 1
fi

# Calculate installed size
INSTALLED_SIZE=$(du -sk "$DEB_DIR" | awk '{print $1}')

# Create control file
cat > "$DEB_DIR/DEBIAN/control" <<EOF
Package: llm-gateway
Version: $VERSION
Architecture: amd64
Maintainer: Kaixuan Team <team@kxpms.cn>
Installed-Size: $INSTALLED_SIZE
Description: LLM Gateway - API Gateway for Large Language Models
 A cloud-native API gateway for LLM services with
 multi-provider support and intelligent routing.
Homepage: https://github.com/official-deploy/llm-gateway
EOF

# Create postinst (install script)
cat > "$DEB_DIR/DEBIAN/postinst" <<'EOF'
#!/bin/bash
set -e

# Create service user if doesn't exist
if ! id llm-gateway &>/dev/null 2>&1; then
  useradd --system --no-create-home llm-gateway || true
fi

# Enable and start systemd service (optional)
if command -v systemctl &>/dev/null; then
  systemctl daemon-reload || true
  echo "Service can be started with: systemctl start llm-gateway"
fi

echo "LLM Gateway installed successfully"
EOF
chmod +x "$DEB_DIR/DEBIAN/postinst"

# Create prerm (pre-uninstall script)
cat > "$DEB_DIR/DEBIAN/prerm" <<'EOF'
#!/bin/bash
set -e

# Stop service before removing
if command -v systemctl &>/dev/null; then
  systemctl stop llm-gateway || true
fi

echo "LLM Gateway will be uninstalled"
EOF
chmod +x "$DEB_DIR/DEBIAN/prerm"

# Build deb
DEB_FILE="$OUTPUT_DIR/llm-gateway-${VERSION}-amd64.deb"
dpkg-deb --build "$DEB_DIR" "$DEB_FILE"
echo "✓ Created $(basename $DEB_FILE)"

# ===== RPM PACKAGE =====
echo ""
echo "=== Building RPM package ==="

SPEC_FILE="$SCRIPT_DIR/rpm/llm-gateway.spec"
if [[ -f "$SPEC_FILE" ]]; then
  # Create rpmbuild directories
  RPMDIR="$BUILD_DIR/rpmbuild"
  mkdir -p "$RPMDIR"/{SPECS,SOURCES,BUILD,RPMS,SRPMS}

  # Copy binary to sources
  cp "$OUTPUT_DIR/llm-gw-installer" "$RPMDIR/SOURCES/llm-gw-installer-$VERSION"

  # Build with version override
  rpm build -D "_topdir $RPMDIR" \
    -D "version $VERSION" \
    -D "sourcedir $RPMDIR/SOURCES" \
    -bb "$SPEC_FILE" 2>/dev/null || {
    echo "⚠️  RPM build skipped (rpmbuild not available)"
  }

  # Copy result
  if [[ -f "$RPMDIR/RPMS/x86_64"/*.rpm ]]; then
    cp "$RPMDIR/RPMS/x86_64"/*.rpm "$OUTPUT_DIR/"
    echo "✓ Created RPM package"
  fi
else
  echo "⚠️  RPM spec file not found, skipping RPM build"
fi

# ===== TAR.GZ PACKAGE =====
echo ""
echo "=== Building tar.gz package ==="

TAR_DIR="$BUILD_DIR/tarball"
mkdir -p "$TAR_DIR/opt/llm-gateway/bin" "$TAR_DIR/etc/llm-gateway"

cp "$OUTPUT_DIR/llm-gw-installer" "$TAR_DIR/opt/llm-gateway/bin/"
chmod +x "$TAR_DIR/opt/llm-gateway/bin/llm-gw-installer"

# Create symlink in usr/bin
mkdir -p "$TAR_DIR/usr/bin"
ln -s /opt/llm-gateway/bin/llm-gw-installer "$TAR_DIR/usr/bin/llm-gw-installer"

# Add README and LICENSE
if [[ -f "$PROJECT_ROOT/README.md" ]]; then
  cp "$PROJECT_ROOT/README.md" "$TAR_DIR/opt/llm-gateway/"
fi

TAR_FILE="$OUTPUT_DIR/llm-gateway-${VERSION}-linux-x86_64.tar.gz"
(cd "$TAR_DIR" && tar czf "$TAR_FILE" .)
echo "✓ Created $(basename $TAR_FILE)"

echo ""
echo "✅ Linux packages build complete:"
ls -lh "$OUTPUT_DIR"/llm-gateway-${VERSION}* 2>/dev/null || echo "  (packages in $OUTPUT_DIR)"
