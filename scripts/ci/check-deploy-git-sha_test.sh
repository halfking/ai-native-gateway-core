#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
TARGET="$SCRIPT_DIR/check-deploy-git-sha.sh"

pass_case() {
  local name="$1"
  local payload="$2"
  shift 2
  if ! printf '%s' "$payload" | bash "$TARGET" --stdin "$@" >/dev/null 2>&1; then
    echo "FAIL test '$name': expected exit 0" >&2
    exit 1
  fi
}

fail_case() {
  local name="$1"
  local payload="$2"
  shift 2
  if printf '%s' "$payload" | bash "$TARGET" --stdin "$@" >/dev/null 2>&1; then
    echo "FAIL test '$name': expected non-zero exit" >&2
    exit 1
  fi
}

pass_case "clean-ready" '{"status":"ok","ready":true,"git_sha":"6e86259c58"}'
pass_case "expected-sha-prefix" '{"status":"ok","ready":true,"git_sha":"6e86259c"}' --expected-sha 6e86259c58abc
pass_case "allow-not-ready" '{"status":"starting","ready":false,"git_sha":"6e86259c"}' --allow-not-ready

fail_case "dirty-sha" '{"status":"ok","ready":true,"git_sha":"6e5266c9-dirty"}'
fail_case "empty-sha" '{"status":"ok","ready":true,"git_sha":""}'
fail_case "missing-sha" '{"status":"ok","ready":true}'
fail_case "sha-mismatch" '{"status":"ok","ready":true,"git_sha":"11111111"}' --expected-sha 22222222
fail_case "not-ready" '{"status":"ok","ready":false,"git_sha":"6e86259c"}'
fail_case "bad-status" '{"status":"degraded","ready":true,"git_sha":"6e86259c"}'
fail_case "invalid-json" 'not-json'

echo "PASS: all check-deploy-git-sha.sh tests passed (10/10)"
