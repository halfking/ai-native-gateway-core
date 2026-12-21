#!/usr/bin/env bash
# Campaign entrypoint for the isolated 211 gateway parallel high-pressure test.
#
# Offline/safe:
#   campaign.sh preflight                     # L0 evidence + guards (no network)
#   campaign.sh plan --mode smoke|full        # execution plan JSON (no network)
#   campaign.sh verify                        # CI entry: preflight + smoke (needs approval to execute)
#
# Environment layer (requires GWLOAD_ENV_APPROVED=1 and GWLOAD_ENV_FILE=<0600 protected env>):
#   campaign.sh env-up | seed | run --mode smoke|full | env-down | report
#
# Unlike the legacy scripts/run-gateway-loadtest.sh TODO branches, this harness
# enforces the campaign model prefix, isolated _test DB name, fixed hosts/ports,
# approval gates, and writes evidence under 05-reports/.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PYTHON="${PYTHON:-python3}"

if [[ "${1:-}" == "verify" ]]; then
  shift
  exec "$PYTHON" "$SCRIPT_DIR/campaign_ctl.py" ci --mode smoke "$@"
fi
exec "$PYTHON" "$SCRIPT_DIR/campaign_ctl.py" "$@"
