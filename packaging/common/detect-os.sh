#!/bin/bash
# detect-os.sh — Detect operating system and architecture
# Usage: source detect-os.sh; echo $OS $ARCH

set -euo pipefail

# Detect OS
OS=$(uname -s)
case "$OS" in
  Linux)
    OS="linux"
    ;;
  Darwin)
    OS="macos"
    ;;
  MINGW* | MSYS* | CYGWIN*)
    OS="windows"
    ;;
  *)
    echo "ERROR: Unsupported OS: $OS" >&2
    exit 1
    ;;
esac

# Detect architecture
ARCH=$(uname -m)
case "$ARCH" in
  x86_64 | amd64)
    ARCH="x86_64"
    ;;
  aarch64 | arm64)
    ARCH="arm64"
    ;;
  armv7l)
    ARCH="armv7"
    ;;
  *)
    echo "ERROR: Unsupported architecture: $ARCH" >&2
    exit 1
    ;;
esac

export OS ARCH
