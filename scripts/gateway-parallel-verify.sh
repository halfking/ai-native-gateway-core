#!/usr/bin/env bash
# Repo-level entrypoint for the gateway parallel high-pressure campaign harness.
# Set GWLOAD_TARGET=existing211 to run against the existing 211 test gateway
# (otherwise the isolated compose target is used).
#
#   bash scripts/gateway-parallel-verify.sh preflight
#   bash scripts/gateway-parallel-verify.sh plan --mode smoke
#   bash scripts/gateway-parallel-verify.sh verify      # CI smoke mode (requires env approval to execute)
#
# See docs/测试/04-gateway-parallel-high-pressure-20261221/01-test-cases/CI-verification.md
set -euo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
exec bash "$ROOT_DIR/docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign.sh" "$@"
