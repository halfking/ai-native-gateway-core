#!/bin/bash
# install.sh — Universal installer for Linux and macOS
# Usage: ./install.sh [--version=X] [--mirror=URL] [--non-interactive]

set -euo pipefail

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

# Configuration
VERSION="${VERSION:-latest}"
MIRROR_URL="${MIRROR_URL:-}"
INTERACTIVE="${INTERACTIVE:-1}"
SKIP_VERIFY="${SKIP_VERIFY:-0}"

# Parse arguments
while [[ $# -gt 0 ]]; do
  case "$1" in
    --version=*)
      VERSION="${1#--version=}"
      shift
      ;;
    --mirror=*)
      MIRROR_URL="${1#--mirror=}"
      shift
      ;;
    --non-interactive)
      INTERACTIVE=0
      shift
      ;;
    --skip-verify)
      SKIP_VERIFY=1
      shift
      ;;
    *)
      echo "Unknown option: $1" >&2
      shift
      ;;
  esac
done

# Detect OS
OS=$(uname -s)
case "$OS" in
  Linux)
    OS_TYPE="linux"
    PKG_MGR=""
    if command -v apt-get &>/dev/null; then
      PKG_MGR="apt"
    elif command -v yum &>/dev/null; then
      PKG_MGR="yum"
    fi
    ;;
  Darwin)
    OS_TYPE="macos"
    ;;
  *)
    echo -e "${RED}ERROR: Unsupported OS: $OS${NC}" >&2
    exit 1
    ;;
esac

echo -e "${GREEN}=== LLM Gateway Installer ===${NC}"
echo "OS: $OS_TYPE"
echo "Version: $VERSION"
echo ""

# Download installer or package
echo "Downloading installer..."

if [[ "$OS_TYPE" == "linux" ]] && [[ -n "$PKG_MGR" ]] && [[ "$VERSION" != "latest" ]]; then
  # Try package manager first
  echo "Installing via $PKG_MGR package manager..."

  if [[ "$PKG_MGR" == "apt" ]]; then
    if [[ $EUID -ne 0 ]]; then
      echo "This command requires root privileges. Please use sudo."
      exit 1
    fi
    apt-get update
    apt-get install -y "llm-gateway=$VERSION"
    echo -e "${GREEN}✓ Installation complete${NC}"
    exit 0
  elif [[ "$PKG_MGR" == "yum" ]]; then
    if [[ $EUID -ne 0 ]]; then
      echo "This command requires root privileges. Please use sudo."
      exit 1
    fi
    yum install -y "llm-gateway-$VERSION"
    echo -e "${GREEN}✓ Installation complete${NC}"
    exit 0
  fi
fi

# Fallback: download binary/package directly
DOWNLOAD_URL="${MIRROR_URL:-https://releases.kxpms.cn/llm-gateway}"

case "$OS_TYPE" in
  linux)
    FILENAME="llm-gateway-${VERSION}-linux-x86_64.tar.gz"
    ;;
  macos)
    FILENAME="llm-gateway-${VERSION}.dmg"
    ;;
esac

FULL_URL="$DOWNLOAD_URL/$FILENAME"

echo "Downloading from: $FULL_URL"
if ! curl -fsSL -o "/tmp/$FILENAME" "$FULL_URL"; then
  echo -e "${RED}Failed to download from $FULL_URL${NC}" >&2
  echo "Trying fallback mirror..."
  FULL_URL="https://cdn.aliyuncs.com/llm-gateway/$FILENAME"
  curl -fsSL -o "/tmp/$FILENAME" "$FULL_URL" || {
    echo -e "${RED}Failed to download installer${NC}" >&2
    exit 1
  }
fi

# Verify checksum if available
if [[ $SKIP_VERIFY -eq 0 ]]; then
  echo "Verifying integrity..."
  CHECKSUM_URL="${FULL_URL}.sha256"
  if curl -fsSL -o "/tmp/${FILENAME}.sha256" "$CHECKSUM_URL" 2>/dev/null; then
    if command -v sha256sum &>/dev/null; then
      (cd /tmp && sha256sum -c "${FILENAME}.sha256") || {
        echo -e "${RED}Checksum verification failed!${NC}" >&2
 exit 1
      }
    elif command -v shasum &>/dev/null; then
      (cd /tmp && shasum -a 256 -c "${FILENAME}.sha256") || {
        echo -e "${RED}Checksum verification failed!${NC}" >&2
 exit 1
      }
    fi
    echo -e "${GREEN}✓ Checksum verified${NC}"
  else
    echo -e "${YELLOW}⚠ Checksum file not found, skipping verification${NC}"
  fi
fi

# Install
echo ""
echo "Installing..."

case "$OS_TYPE" in
  linux)
    tar xzf "/tmp/$FILENAME" -C /opt/llm-gateway/ 2>/dev/null || {
      mkdir -p /opt/llm-gateway
      tar xzf "/tmp/$FILENAME" -C /opt/llm-gateway/
    }
    echo -e "${GREEN}✓ Installation complete${NC}"
    echo "Binary location: /opt/llm-gateway/bin/llm-gw-installer"
    echo "Start with: /opt/llm-gateway/bin/llm-gw-installer"
    ;;
  macos)
    hdiutil attach "/tmp/$FILENAME"
    APP_PATH="/Volumes/LLM Gateway */llm-gateway-gui.app"
    if [[ -d $APP_PATH ]]; then
      cp -r $APP_PATH /Applications/
      echo -e "${GREEN}✓ Installation complete${NC}"
      echo "Application installed to /Applications/llm-gateway-gui.app"
      open /Applications/llm-gateway-gui.app
    else
      echo -e "${RED}Failed to find application in DMG${NC}" >&2
      exit 1
    fi
    hdiutil detach "/Volumes/LLM Gateway "*
    ;;
esac

rm -f "/tmp/$FILENAME" "/tmp/${FILENAME}.sha256"
echo -e "${GREEN}✅ Ready to use!${NC}"
