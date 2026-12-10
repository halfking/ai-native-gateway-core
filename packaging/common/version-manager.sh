#!/bin/bash
# version-manager.sh — Parse version from version.json and export version variables
# Usage: source version-manager.sh; echo $VERSION $MAJOR $MINOR $PATCH $BUILD

set -euo pipefail

# Find version.json (search upward from script directory)
PROJECT_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
VERSION_FILE="$PROJECT_ROOT/version.json"

if [[ ! -f "$VERSION_FILE" ]]; then
  echo "ERROR: version.json not found at $VERSION_FILE" >&2
  exit 1
fi

# Parse version.json using jq (fallback to grep/sed if jq not available)
if command -v jq &>/dev/null; then
  VERSION=$(jq -r '.version' "$VERSION_FILE")
  MAJOR=$(jq -r '.git_tag' "$VERSION_FILE" | cut -d. -f1)
  MINOR=$(jq -r '.git_tag' "$VERSION_FILE" | cut -d. -f2)
  PATCH=$(jq -r '.git_tag' "$VERSION_FILE" | cut -d. -f3)
  BUILD=$(jq -r '.build_seq' "$VERSION_FILE")
  GIT_SHA=$(jq -r '.git_sha' "$VERSION_FILE")
  BUILD_DATE=$(jq -r '.build_date' "$VERSION_FILE")
else
  # Fallback: use grep/sed
  VERSION=$(grep '"version"' "$VERSION_FILE" | head -1 | cut -d'"' -f4)
  MAJOR=$(grep '"git_tag"' "$VERSION_FILE" | head -1 | cut -d'"' -f4 | cut -d. -f1)
  MINOR=$(grep '"git_tag"' "$VERSION_FILE" | head -1 | cut -d'"' -f4 | cut -d. -f2)
  PATCH=$(grep '"git_tag"' "$VERSION_FILE" | head -1 | cut -d'"' -f4 | cut -d. -f3)
  BUILD=$(grep '"build_seq"' "$VERSION_FILE" | head -1 | cut -d':' -f2 | tr -d ' ,')
  GIT_SHA=$(grep '"git_sha"' "$VERSION_FILE" | head -1 | cut -d'"' -f4)
  BUILD_DATE=$(grep '"build_date"' "$VERSION_FILE" | head -1 | cut -d'"' -f4)
fi

# Validate version format
if [[ -z "$VERSION" ]] || [[ -z "$MAJOR" ]]; then
  echo "ERROR: Failed to parse version from $VERSION_FILE" >&2
  exit 1
fi

export VERSION MAJOR MINOR PATCH BUILD GIT_SHA BUILD_DATE
