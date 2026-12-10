#!/bin/bash
# llm-gateway-go Linux packaging script for Debian and RPM
# Builds native packages for Debian 11+, Ubuntu 20.04+, CentOS 8+, RHEL 8+
#
# Usage:
#   ./build-linux-packages.sh [VERSION] [--deb-only] [--rpm-only] [--sign]
#
# Examples:
#   ./build-linux-packages.sh v1.0.0           # Build both DEB and RPM
#   ./build-linux-packages.sh v1.0.0 --deb-only      # Build only DEB packages
#   ./build-linux-packages.sh v1.0.0 --sign          # Sign packages with GPG

set -e

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
PACKAGING_DIR="$SCRIPT_DIR"
BUILD_DIR="${BUILD_DIR:-$PROJECT_ROOT/.build-linux-packages}"
OUTPUT_DIR="${OUTPUT_DIR:-$PROJECT_ROOT/dist}"

# Package configuration
PACKAGE_NAME="llm-gateway-go"
PACKAGE_VERSION="${1:-v1.0.0}"
BUILD_DEB="${BUILD_DEB:-true}"
BUILD_RPM="${BUILD_RPM:-true}"
SIGN_PACKAGES="${SIGN_PACKAGES:-false}"
GPG_KEY_ID="${GPG_KEY_ID:-.}"

# Utility functions
log_info() {
    echo "[$(date +'%Y-%m-%d %H:%M:%S')] INFO: $*"
}

log_warn() {
    echo "[$(date +'%Y-%m-%d %H:%M:%S')] WARN: $*" >&2
}

log_error() {
    echo "[$(date +'%Y-%m-%d %H:%M:%S')] ERROR: $*" >&2
    exit 1
}

# ════════════════════════════════════════════════════════════════════════════
# Check command line arguments
# ════════════════════════════════════════════════════════════════════════════

check_args() {
    for arg in "$@"; do
        case "$arg" in
            --deb-only)
  BUILD_RPM=false
         ;;
     --rpm-only)
  BUILD_DEB=false
         ;;
     --sign)
         SIGN_PACKAGES=true
         ;;
     *)
  ;;
        esac
    done
}

# ════════════════════════════════════════════════════════════════════════════
# Check prerequisites
# ════════════════════════════════════════════════════════════════════════════

check_prerequisites() {
    log_info "Checking prerequisites..."

    local required_tools=()

    if [ "$BUILD_DEB" = true ]; then
        required_tools+=("debhelper" "dpkg" "dpkg-buildpackage")
    fi

    if [ "$BUILD_RPM" = true ]; then
        required_tools+=("rpm" "rpmbuild" "rpmspec")
    fi

    if [ "$SIGN_PACKAGES" = true ]; then
        required_tools+=("gpg")
    fi

    for tool in "${required_tools[@]}"; do
 if ! command -v "$tool" &> /dev/null; then
     log_warn "Tool not found: $tool"
     log_info "Install with: sudo apt-get install $tool (Debian/Ubuntu)"
     log_info "  or: sudo yum install $tool (CentOS/RHEL)"
        fi
    done

    log_info "✓ Prerequisites check completed"
}

# ════════════════════════════════════════════════════════════════════════════
# Prepare build environment
# ════════════════════════════════════════════════════════════════════════════

prepare_build_env() {
    log_info "Preparing build environment..."

    # Clean and create directories
    rm -rf "$BUILD_DIR" "$OUTPUT_DIR"
    mkdir -p "$BUILD_DIR" "$OUTPUT_DIR"

    # Create staging directory structure
    mkdir -p "$BUILD_DIR/$PACKAGE_NAME-$PACKAGE_VERSION"

    log_info "✓ Build environment prepared at: $BUILD_DIR"
}

# ════════════════════════════════════════════════════════════════════════════
# Copy package files
# ════════════════════════════════════════════════════════════════════════════

copy_package_files() {
    log_info "Copying packaging files..."

    # Copy Debian files
    if [ "$BUILD_DEB" = true ]; then
        mkdir -p "$BUILD_DIR/debian"
        cp -r "$PACKAGING_DIR/debian/"* "$BUILD_DIR/debian/" 2>/dev/null || {
     log_warn "Debian files not found in $PACKAGING_DIR/debian/"
        }
    fi

    # Copy RPM spec file
    if [ "$BUILD_RPM" = true ]; then
        mkdir -p "$BUILD_DIR/rpm"
 cp "$PACKAGING_DIR/rpm/"*.spec "$BUILD_DIR/rpm/" 2>/dev/null || {
     log_warn "RPM spec files not found"
        }
    fi

    # Copy systemd files
    mkdir -p "$BUILD_DIR/systemd"
    cp "$PACKAGING_DIR/systemd/"* "$BUILD_DIR/systemd/" 2>/dev/null || {
        log_warn "Systemd files not found"
    }

    log_info "✓ Packaging files copied"
}

# ════════════════════════════════════════════════════════════════════════════
# Validate packaging files
# ════════════════════════════════════════════════════════════════════════════

validate_packages() {
    log_info "Validating packaging files..."

    if [ "$BUILD_DEB" = true ]; then
        local required_deb_files=(
     "debian/control"
            "debian/preinst"
     "debian/postinst"
     "debian/postrm"
     "debian/conffiles"
        )

        for file in "${required_deb_files[@]}"; do
     if [ ! -f "$BUILD_DIR/$file" ]; then
  log_error "Missing Debian file: $file"
            fi
        done

 # Validate control file format
        if ! grep -q "^Package:" "$BUILD_DIR/debian/control"; then
     log_error "Invalid Debian control file format"
        fi

 log_info "✓ Debian packaging files validated"
    fi

    if [ "$BUILD_RPM" = true ]; then
        if [ ! -f "$BUILD_DIR/rpm/llm-gw-installer.spec" ]; then
     log_error "Missing RPM spec file: rpm/llm-gw-installer.spec"
        fi

        # Validate spec file format
        if ! grep -q "^Name:" "$BUILD_DIR/rpm/llm-gw-installer.spec"; then
            log_error "Invalid RPM spec file format"
        fi

        log_info "✓ RPM packaging files validated"
    fi
}

# ════════════════════════════════════════════════════════════════════════════
# Build Debian packages
# ════════════════════════════════════════════════════════════════════════════

build_deb_packages() {
    if [ "$BUILD_DEB" = true ]; then
        log_info "Building Debian packages..."

        # Create control file from template
        local control_file="$BUILD_DIR/debian/control"

        # Validate control file exists and has required fields
        if [ ! -f "$control_file" ]; then
     log_error "Debian control file not found"
        fi

        log_info "✓ Debian package files prepared"
 log_info ""
        log_info "To build Debian packages, run:"
 log_info "  cd $BUILD_DIR"
        log_info "  dpkg-buildpackage -us -uc -b"
 log_info ""
    fi
}

# ════════════════════════════════════════════════════════════════════════════
# Build RPM packages
# ════════════════════════════════════════════════════════════════════════════

build_rpm_packages() {
    if [ "$BUILD_RPM" = true ]; then
        log_info "Building RPM packages..."

        local spec_file="$BUILD_DIR/rpm/llm-gw-installer.spec"

        if [ ! -f "$spec_file" ]; then
     log_error "RPM spec file not found"
        fi

 # Prepare RPM build environment
        mkdir -p "$HOME/.rpmmacros" "$BUILD_DIR/rpmbuild"/{BUILD,RPMS,SPECS,SOURCES,SRPMS,tmp}

        # Copy spec file to SPECS directory
 cp "$spec_file" "$BUILD_DIR/rpmbuild/SPECS/"

        log_info "✓ RPM package files prepared"
 log_info ""
        log_info "To build RPM packages, run:"
        log_info "  cd $BUILD_DIR/rpmbuild"
 log_info "  rpmbuild --define='_topdir %{pwd}' -bb SPECS/llm-gw-installer.spec"
 log_info ""
    fi
}

# ════════════════════════════════════════════════════════════════════════════
# Generate package metadata
# ════════════════════════════════════════════════════════════════════════════

generate_metadata() {
    log_info "Generating package metadata..."

    cat > "$OUTPUT_DIR/PACKAGING_INFO.txt" <<EOF
LLM Gateway Packaging Information
==================================

Project: llm-gateway-go
Version: $PACKAGE_VERSION
Build Date: $(date -u +'%Y-%m-%d %H:%M:%S UTC')
Build Directory: $BUILD_DIR
Output Directory: $OUTPUT_DIR

Supported Platforms:

Debian-based:
  - Debian 11 Bullseye or later
  - Ubuntu 20.04 LTS or later

RPM-based:
  - CentOS 8+
  - RHEL 8+
  - Fedora 33+
  - Amazon Linux 2

Architecture Support:
  - x86_64 (Intel/AMD 64-bit)
  - aarch64 (ARM 64-bit)

Package Files:
  - llm-gateway-go_${PACKAGE_VERSION}_amd64.deb       (Debian/Ubuntu 64-bit)
  - llm-gateway-go_${PACKAGE_VERSION}_arm64.deb       (Debian/Ubuntu ARM)
  - llm-gateway-go-${PACKAGE_VERSION}-1.x86_64.rpm   (RPM-based 64-bit)
  - llm-gateway-go-${PACKAGE_VERSION}-1.aarch64.rpm  (RPM-based ARM)

Dependencies:
  Runtime:
    - Docker >= 20.10
    - Docker Compose >= 1.29
    - PostgreSQL client >= 12
    - Redis >= 6.0
    - curl, jq
    - systemd >= 219

Configuration Files:
  - /etc/llm-gateway/.env       (Environment variables)
  - /etc/llm-gateway/docker-compose.yml (Docker Compose configuration)
  - /etc/llm-gateway/config.yaml (Application configuration)
  - /etc/systemd/system/llm-gateway.service
  - /etc/systemd/system/llm-gateway.socket

Data Directories:
  - /var/lib/llm-gateway/db/data        (PostgreSQL data)
  - /var/lib/llm-gateway/redis/data     (Redis data)
  - /var/lib/llm-gateway/attachments    (Application attachments)
  - /var/lib/llm-gateway/backups        (Backup directory)
  - /var/log/llm-gateway  (Application logs)

System User:
  - User: llmgw (UID: 1800)
  - Group: llmgw (GID: 1800)
  - Home: /var/lib/llm-gateway

Installation Instructions:

For Debian/Ubuntu:
  sudo apt-get install -y ./llm-gateway-go_${PACKAGE_VERSION}_amd64.deb

For CentOS/RHEL:
  sudo yum install -y ./llm-gateway-go-${PACKAGE_VERSION}-1.x86_64.rpm

Verification:
  sudo systemctl status llm-gateway
  sudo journalctl -u llm-gateway -f

Documentation:
  https://codeup.aliyun.com/kaixuan/official-deploy/llm-gateway-go

EOF

    log_info "✓ Package metadata generated"
}

# ════════════════════════════════════════════════════════════════════════════
# Generate build instructions document
# ════════════════════════════════════════════════════════════════════════════

generate_build_instructions() {
    log_info "Generating build instructions..."

    cat > "$OUTPUT_DIR/BUILD_INSTRUCTIONS.md" <<'EOF'
# LLM Gateway Linux Package Building

This document provides instructions for building native Debian and RPM packages
for the llm-gateway-go project.

## Directory Structure

```
packaging/linux-deb-rpm/
├── debian/
│   ├── control   # Package metadata
│   ├── preinst          # Pre-installation script
│   ├── postinst  # Post-installation script
│   ├── postrm           # Post-removal script
│   └── conffiles        # Configuration files list
├── rpm/
│   └── llm-gw-installer.spec  # RPM specification
└── systemd/
    ├── llm-gateway.service    # Systemd service unit
    └── llm-gateway.socket     # Systemd socket unit (optional)
```

## Building Debian Packages

### Prerequisites

```bash
sudo apt-get install -y \
    debhelper \
    dpkg-dev \
    devscripts \
    lintian \
    fakeroot \
    build-essential
```

### Build Steps

1. Navigate to the build directory:
```bash
cd /path/to/build/debian
```

2. Build the package:
```bash
dpkg-buildpackage -us -uc -b
```

3. Verify the package:
```bash
lintian ../llm-gateway-go_*.deb
```

4. Install the package:
```bash
sudo dpkg -i ../llm-gateway-go_*.deb
```

## Building RPM Packages

### Prerequisites

```bash
sudo yum install -y \
    rpm-build \
    rpmdevtools \
    rpmlint \
    mock
```

### Build Steps

1. Create RPM build environment:
```bash
rpmdev-setuptree
```

2. Copy spec file:
```bash
cp packaging/linux-deb-rpm/rpm/llm-gw-installer.spec ~/rpmbuild/SPECS/
```

3. Build the package:
```bash
rpmbuild -bb ~/rpmbuild/SPECS/llm-gw-installer.spec
```

4. Verify the package:
```bash
rpmlint ~/rpmbuild/RPMS/x86_64/llm-gateway-go-*.rpm
```

5. Install the package:
```bash
sudo yum install -y ~/rpmbuild/RPMS/x86_64/llm-gateway-go-*.rpm
```

## Signing Packages (Optional)

### Sign Debian Packages

```bash
dpkg-sig --sign builder ../llm-gateway-go_*.deb
dpkg-sig --verify ../llm-gateway-go_*.deb
```

### Sign RPM Packages

```bash
rpmsign --addsign ~/rpmbuild/RPMS/x86_64/llm-gateway-go-*.rpm
rpm --checksig ~/rpmbuild/RPMS/x86_64/llm-gateway-go-*.rpm
```

## Cross-Platform Building

### Build for Multiple Architectures

Debian:
```bash
dpkg-buildpackage -us -uc -b -a amd64
dpkg-buildpackage -us -uc -b -a arm64
```

RPM:
```bash
rpmbuild -bb --define='_arch x86_64' SPECS/llm-gw-installer.spec
rpmbuild -bb --define='_arch aarch64' SPECS/llm-gw-installer.spec
```

## Post-Installation Verification

After installation, verify the package:

```bash
# Check service status
systemctl status llm-gateway

# View service logs
journalctl -u llm-gateway -n 50

# Check configuration files
ls -la /etc/llm-gateway/

# Check data directories
ls -la /var/lib/llm-gateway/

# Verify socket activation
systemctl status llm-gateway.socket
```

## Troubleshooting

### Lintian Warnings

For Debian packages, some warnings are acceptable:
- File not in any `*.la` control file
- Files installed to non-standard locations

### RPMlint Warnings

Common warnings that can be ignored:
- Missing changelog entry
- File listed twice
- Unusual permissions

### Build Failures

1. Ensure all build dependencies are installed
2. Check disk space (requires at least 1 GiB)
3. Verify package metadata files exist
4. Check systemd files for syntax errors

## Directory Permissions After Installation

```
/etc/llm-gateway/       750  root:llmgw
/etc/llm-gateway/.env          640  root:llmgw
/var/lib/llm-gateway/          700  llmgw:llmgw
/var/lib/llm-gateway/db/       700  llmgw:llmgw
/var/lib/llm-gateway/redis/    700  llmgw:llmgw
/var/log/llm-gateway/          755  llmgw:llmgw
/run/llm-gateway/       755  llmgw:llmgw
```

## Configuration After Installation

1. Edit environment file:
```bash
sudo nano /etc/llm-gateway/.env
```

2. Set proper permissions:
```bash
sudo chmod 640 /etc/llm-gateway/.env
sudo chown root:llmgw /etc/llm-gateway/.env
```

3. Start the service:
```bash
sudo systemctl start llm-gateway
sudo systemctl enable llm-gateway
```

## Uninstallation

Debian:
```bash
sudo apt-get remove llm-gateway-go
sudo apt-get purge llm-gateway-go  # Also remove configuration
```

RPM:
```bash
sudo yum remove llm-gateway-go
sudo rpm --erase llm-gateway-go
```

## References

- [Debian Policy Manual](https://www.debian.org/doc/debian-policy/)
- [RPM Package Management](https://rpm.org/)
- [systemd Unit File Documentation](https://www.freedesktop.org/software/systemd/man/systemd.unit.html)
- [Docker Installation Guide](https://docs.docker.com/install/)
EOF

    log_info "✓ Build instructions generated"
}

# ════════════════════════════════════════════════════════════════════════════
# Display summary
# ════════════════════════════════════════════════════════════════════════════

display_summary() {
    log_info ""
    log_info "════════════════════════════════════════════════════════════════"
    log_info "Linux Packaging Preparation Complete"
    log_info "════════════════════════════════════════════════════════════════"
    log_info ""
    log_info "Package Version: $PACKAGE_VERSION"
    log_info "Build Directory: $BUILD_DIR"
    log_info "Output Directory: $OUTPUT_DIR"
    log_info ""

    if [ "$BUILD_DEB" = true ]; then
 log_info "✓ Debian Package Files:"
        log_info "  - debian/control"
        log_info "  - debian/preinst"
        log_info "  - debian/postinst"
        log_info "  - debian/postrm"
 log_info "  - debian/conffiles"
 log_info ""
    fi

    if [ "$BUILD_RPM" = true ]; then
 log_info "✓ RPM Package Files:"
        log_info "  - rpm/llm-gw-installer.spec"
        log_info ""
    fi

    log_info "✓ Systemd Unit Files:"
    log_info "  - systemd/llm-gateway.service"
    log_info "  - systemd/llm-gateway.socket"
    log_info ""
    log_info "Next Steps:"
    log_info ""

    if [ "$BUILD_DEB" = true ]; then
 log_info "  For Debian packages:"
        log_info "    1. dpkg-buildpackage -us -uc -b"
        log_info "    2. lintian *.deb (verify)"
        log_info ""
    fi

    if [ "$BUILD_RPM" = true ]; then
        log_info "  For RPM packages:"
        log_info "    1. rpmbuild -bb rpm/llm-gw-installer.spec"
 log_info "    2. rpmlint *.rpm (verify)"
        log_info ""
    fi

    log_info "Documentation:"
    log_info "  - $OUTPUT_DIR/BUILD_INSTRUCTIONS.md"
    log_info "  - $OUTPUT_DIR/PACKAGING_INFO.txt"
    log_info ""
}

# ════════════════════════════════════════════════════════════════════════════
# Main Execution
# ════════════════════════════════════════════════════════════════════════════

main() {
    log_info "LLM Gateway Linux Package Builder"
    log_info "Version: $PACKAGE_VERSION"
    log_info ""

    check_args "$@"
    check_prerequisites
    prepare_build_env
    copy_package_files
    validate_packages
    build_deb_packages
    build_rpm_packages
    generate_metadata
    generate_build_instructions
    display_summary
}

main "$@"
