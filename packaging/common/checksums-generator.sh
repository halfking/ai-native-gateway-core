#!/bin/bash
# checksums-generator.sh — Generate SHA256 checksums for all build artifacts
# Usage: ./checksums-generator.sh [--output=file.sha256] [--verify] <files...>

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUTPUT_FILE=""
VERIFY_MODE=0

# Parse arguments
while [[ $# -gt 0 ]]; do
  case "$1" in
    --output=*)
      OUTPUT_FILE="${1#--output=}"
      shift
      ;;
    --verify)
      VERIFY_MODE=1
      shift
      ;;
    -*)
      echo "ERROR: Unknown option $1" >&2
      exit 1
      ;;
    *)
      break
      ;;
  esac
done

if [[ $VERIFY_MODE -eq 1 ]]; then
  # Verify mode: check SHA256 against file
  if [[ -z "$OUTPUT_FILE" ]]; then
    echo "ERROR: --output required for --verify mode" >&2
    exit 1
  fi
  if [[ ! -f "$OUTPUT_FILE" ]]; then
    echo "ERROR: Checksum file not found: $OUTPUT_FILE" >&2
    exit 1
  fi

  if command -v sha256sum &>/dev/null; then
    if sha256sum -c "$OUTPUT_FILE"; then
      echo "✓ All checksums verified successfully"
      exit 0
    else
      echo "✗ Checksum verification failed" >&2
      exit 1
    fi
  else
    # macOS: use shasum -a 256
    if shasum -a 256 -c "$OUTPUT_FILE"; then
      echo "✓ All checksums verified successfully"
      exit 0
    else
      echo "✗ Checksum verification failed" >&2
      exit 1
    fi
  fi
fi

# Generate mode: compute SHA256 for given files
if [[ $# -eq 0 ]]; then
  echo "ERROR: No files specified for checksum generation" >&2
  exit 1
fi

TEMP_FILE=$(mktemp)
trap "rm -f $TEMP_FILE" EXIT

for file in "$@"; do
  if [[ ! -f "$file" ]]; then
    echo "WARNING: File not found: $file" >&2
    continue
  fi

  if command -v sha256sum &>/dev/null; then
    sha256sum "$file" >> "$TEMP_FILE"
  else
    # macOS: use shasum -a 256
    shasum -a 256 "$file" >> "$TEMP_FILE"
  fi
done

# Output result
if [[ -z "$OUTPUT_FILE" ]]; then
  cat "$TEMP_FILE"
else
  cp "$TEMP_FILE" "$OUTPUT_FILE"
  echo "Checksums written to $OUTPUT_FILE"
  wc -l "$OUTPUT_FILE"
fi
