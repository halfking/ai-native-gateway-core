#!/usr/bin/env bash
# Repo-level entrypoint for the gateway parallel high-pressure campaign harness.
# Set GWLOAD_TARGET=existing211 to run against the existing 211 test gateway
# (otherwise the isolated compose target is used).
#
#   bash scripts/gateway-parallel-verify.sh preflight
#   bash scripts/gateway-parallel-verify.sh plan --mode smoke
#   bash scripts/gateway-parallel-verify.sh verify      # CI smoke mode (requires env approval to execute)
#   bash scripts/gateway-parallel-verify.sh verify-fixes unit|preflight|live|all|deploy
#       # solidified verification for the Phase 12/13 fixes (R-08, outbox drain, request_log retry)
#
# See docs/测试/04-gateway-parallel-high-pressure-20261221/01-test-cases/CI-verification.md
set -euo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if [[ "${1:-}" == "verify-fixes" ]]; then
  shift
  PYTHON="${PYTHON:-python3}"
  exec "$PYTHON" -B "$ROOT_DIR/docs/测试/04-gateway-parallel-high-pressure-20261221/runner/verify_fixes.py" "$@"
fi
exec bash "$ROOT_DIR/docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign.sh" "$@"
