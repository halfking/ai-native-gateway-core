# LLM Gateway — Cross-Platform Installer Packaging Guide

## Overview

This guide documents the complete cross-platform installer packaging solution for LLM Gateway, supporting:
- **Windows**: MSI installers (via WiX Toolset)
- **macOS**: DMG packages with Universal binary support (arm64 + x86_64)
- **Linux**: DEB, RPM, and tar.gz packages
- **Automated CI/CD**: GitHub Actions workflow

## Architecture

```
packaging/
├── common/
│   ├── detect-os.sh   # OS and architecture detection
│   ├── version-manager.sh     # Version parsing from version.json
│   ├── mirrors.conf    # Mirror source configuration
│   └── checksums-generator.sh # SHA256 checksum generation
├── windows/
│   ├── wix/
│   │   └── LlmGateway.wxs     # WiX configuration (XML)
│   ├── variables.ps1   # PowerShell variables
│   └── build-msi.ps1          # MSI build script
├── macos/
│   ├── build-universal.sh            # Universal binary builder
│   ├── build-dmg.sh    # DMG packaging script
│   ├── sign-binaries.sh       # Code signing (optional)
│   └── entitlements.plist     # App entitlements
├── linux/
│   ├── debian/
│   │   ├── control            # Debian package control
│   │   ├── postinst    # Post-install script
│   │   ├── prerm       # Pre-removal script
│   │   └── changelog   # Version changelog
│   ├── rpm/
│   │   └── llm-gateway.spec          # RPM spec file
│   └── build-linux-packages.sh       # DEB/RPM/tar.gz builder
├── ci/
│   └── build-installers.yml   # GitHub Actions workflow
└── package.sh   # Main entry point (enhanced)

scripts/
├── install.sh          # Linux/macOS universal installer
├── install.ps1  # Windows PowerShell installer
├── build-dmg.sh        # macOS DMG builder
└── detect-os.sh        # OS detection utility
```

## Quick Start

### Build All Installers

```bash
# Using main packaging script with version from version.json
./packaging/package.sh

# Or specify version and options
./packaging/package.sh --version=2.6.20 --os=all --arch=all
```

### Platform-Specific Builds

#### Windows MSI
```bash
cd packaging/windows
powershell -ExecutionPolicy Bypass -File build-msi.ps1 -Version 2.6.20
```

#### macOS DMG
```bash
bash scripts/build-dmg.sh
# Universal binary (arm64 + x86_64) automatically built
```

#### Linux Packages
```bash
bash packaging/linux/build-linux-packages.sh ./dist
# Generates: .deb, .rpm, .tar.gz for Linux
```

## Installation Methods

### Method 1: Universal Installers (Recommended)

#### Linux/macOS
```bash
chmod +x scripts/install.sh
./scripts/install.sh --version=2.6.20
```

#### Windows
```powershell
powershell -ExecutionPolicy Bypass -File scripts/install.ps1 -Version 2.6.20
```

### Method 2: Native Package Managers

#### Ubuntu/Debian
```bash
sudo apt-get install ./llm-gateway-2.6.20-amd64.deb
```

#### RedHat/CentOS
```bash
sudo yum install ./llm-gateway-2.6.20-1.x86_64.rpm
```

#### macOS
```bash
hdiutil attach llm-gateway-2.6.20.dmg
cp -r "/Volumes/LLM Gateway/llm-gateway-gui.app" /Applications/
```

### Method 3: Manual Installation

#### Linux tar.gz
```bash
tar xzf llm-gateway-2.6.20-linux-x86_64.tar.gz
sudo cp -r opt/llm-gateway /opt/
sudo /opt/llm-gateway/bin/llm-gw-installer
```

## CI/CD Automation

### GitHub Actions Workflow

Triggered on:
- **Tag push**: `v*.*.*` format (production build)
- **Manual trigger**: via `workflow_dispatch`

The workflow:
1. Detects event type and sets version
2. Builds for each platform in parallel:
   - Windows: Compiles installer binary → builds MSI via WiX
   - macOS: Cross-compiles arm64 + x86_64 → merges with lipo → creates DMG
   - Linux: Builds deb, rpm, tar.gz packages
3. Generates SHA256 checksums
4. Creates GitHub Release with all artifacts
5. Publishes release notes

### Manual Trigger Example
```bash
# Via GitHub CLI
gh workflow run build-installers.yml \
  -f version=2.6.21-rc1

# Or push tag
git tag v2.6.20
git push origin v2.6.20
```

## Version Management

### Single Source of Truth: version.json

All packaging scripts read from `version.json`:
```json
{
  "version": "2.6.20-e145dbc9-20261208-3250",
  "git_tag": "2.6.20",
  "git_sha": "e145dbc9",
  "build_seq": 3250,
  "build_date": "20261208",
  "module": "llm-gateway-go"
}
```

Scripts extract version using `version-manager.sh`:
```bash
source packaging/common/version-manager.sh
echo "VERSION=$VERSION MAJOR=$MAJOR MINOR=$MINOR"
```

## Checksum Verification

All artifacts include SHA256 checksums:

```bash
# Generate checksums
bash packaging/common/checksums-generator.sh \
  --output=checksums.sha256 llm-gateway*.{msi,dmg,deb,rpm,tar.gz}

# Verify downloaded files
sha256sum -c checksums.sha256
# or on macOS:
shasum -a 256 -c checksums.sha256
```

## Code Signing

### macOS Signing (Optional)
```bash
export SIGN_IDENTITY="Developer ID Application"
bash scripts/build-dmg.sh
```

### Windows MSI Signing
Requires `.pfx` certificate:
```powershell
$cert = Get-PfxCertificate -FilePath "mycert.pfx"
Set-AuthenticodeSignature -FilePath "llm-gateway.msi" -Certificate $cert
```

## Mirror Configuration

Mirrors defined in `packaging/common/mirrors.conf`:

```bash
PRIMARY_MIRROR=https://releases.kxpms.cn/llm-gateway
FALLBACK_MIRROR=https://cdn.aliyuncs.com/llm-gateway
GITHUB_RELEASES=https://github.com/official-deploy/llm-gateway/releases/download
```

Installers automatically try in order:
1. Local offline packages (if available)
2. Primary mirror
3. Fallback mirror
4. GitHub releases

## Troubleshooting

### Windows MSI Build Failures
```bash
# Check WiX Toolset is installed
where candle
where light

# Run with verbose output
candle.exe -v LlmGateway.wxs
light.exe -v llm-gateway.wixobj
```

### macOS DMG Issues
```bash
# Verify Universal binary
lipo -info llm-gateway-gui-universal

# Check code signing
codesign -v llm-gateway-gui.app
```

### Linux Package Problems
```bash
# Test deb package
dpkg -c llm-gateway-*.deb | head -20

# Test rpm package
rpm -q --list --package llm-gateway-*.rpm | head -20

# Verify tar.gz structure
tar tzf llm-gateway-*.tar.gz | head -20
```

## Testing

### Local Testing

#### Windows
```powershell
# Run in test VM or sandbox
powershell -ExecutionPolicy Bypass -File install.ps1 -Version 2.6.20
# Verify installation in C:\Program Files\llm-gateway
```

#### macOS
```bash
# Test on both Intel and Apple Silicon Mac
bash scripts/build-dmg.sh
hdiutil attach llm-gateway-*.dmg
# Verify app launches from DMG
```

#### Linux
```bash
# Test in Docker container
docker run -it ubuntu:20.04 bash
apt-get update && apt-get install -y curl
bash scripts/install.sh --non-interactive
llm-gw-installer --version
```

### CI/CD Testing
```bash
# Run GitHub Actions locally with act
act --job=build-linux

# Or test single step
act -j build-windows --platform windows-latest
```

## File Specifications

| File | Type | Size | Architecture |
|------|------|------|--------------|
| llm-gateway-*.msi | Windows Installer | ~50 MB | x86_64 only |
| llm-gateway-*.dmg | macOS Installer | ~100 MB | Universal (arm64+x86_64) |
| llm-gateway-*.deb | Debian Package | ~25 MB | x86_64 |
| llm-gateway-*.rpm | RPM Package | ~25 MB | x86_64 |
| llm-gateway-*.tar.gz | Linux Archive | ~20 MB | x86_64 |

## Security

### Secret Management
Sensitive values use placeholders:
- `PASSWORD` — Registry password
- `team@kxpms.cn` — Email addresses
- `${{ secrets.GITHUB_TOKEN }` — GitHub token

### Code Signing
- **macOS**: Requires Apple Developer ID
- **Windows**: Requires code signing certificate (.pfx)
- **Linux**: Packages signed via GPG (optional)

## Related Documentation

- [version.json Format](../VERSION.md)
- [Build System](../BUILD.md)
- [Deployment Guide](../DEPLOYMENT.md)
- [CI/CD Workflows](./.github/workflows/README.md)

## Support

For issues or questions:
- GitHub Issues: https://github.com/official-deploy/llm-gateway/issues
- Documentation: https://docs.llm-gateway.dev
- Email: team@kxpms.cn

---

**Last Updated**: 2026-12-10  
**Version**: 1.0.0  
**Maintainer**: Official Deploy Team
