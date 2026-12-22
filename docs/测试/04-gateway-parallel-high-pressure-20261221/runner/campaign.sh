#!/usr/bin/env bash
# Campaign entrypoint for the 211 gateway parallel high-pressure test.
#
# Target modes:
#   default            -> isolated 211 stack (needs GWLOAD_ENV_FILE, 0600 protected env)
#   GWLOAD_TARGET=existing211 -> existing 211 test gateway + llm_gateway DB (no isolation stack)
#
# Offline/safe:
#   campaign.sh preflight [--live]            # local/guards (--live is read-only SSH)
#   campaign.sh plan --mode smoke|full|ci     # execution plan JSON (no network)
#   campaign.sh verify                        # CI entry: preflight + smoke (needs approval to execute)
#   campaign.sh pipeline                      # smoke gate then full, auto-retry infra only (needs approval)
#   campaign.sh report                        # aggregate summary + reconciliation if present
#
# Environment layer (requires GWLOAD_ENV_APPROVED=1):
#   campaign.sh env-up | seed | run --mode smoke|full | reconcile | env-down
#
# Unlike the legacy scripts/run-gateway-loadtest.sh TODO branches, this harness
# enforces the campaign model prefix, fixed hosts/ports, approval gates, and
# writes evidence under 05-reports/.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PYTHON="${PYTHON:-python3}"

if [[ "${1:-}" == "verify" ]]; then
  shift
  exec "$PYTHON" "$SCRIPT_DIR/campaign_ctl.py" ci --mode smoke "$@"
fi
exec "$PYTHON" "$SCRIPT_DIR/campaign_ctl.py" "$@"
