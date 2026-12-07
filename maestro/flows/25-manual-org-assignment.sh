#!/usr/bin/env bash
# Flow 25: Manual org_id Assignment Test
#
# This script wraps the Maestro YAML flow for manual org_id assignment testing.
# It provides a shell interface to the declarative YAML test definition.
#
# Usage:
#   bash maestro/flows/25-manual-org-assignment.sh [--env KEY=VALUE ...]
#
# Environment Variables:
#   BASE_URL   - Gateway base URL (default: http://192.168.31.211:8781)
#   ADMIN_USER - Admin username (default: admin)
#   ADMIN_PASSWORD - Admin password (from secret)
#   ADMIN_DISPLAY_NAME - Admin display name (default: Admin)
#   TENANT_ID  - Tenant ID (default: default)

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
FLOW_YAML="${SCRIPT_DIR}/25-manual-org-assignment.yaml"

# Default environment variables
export BASE_URL="${BASE_URL:-http://192.168.31.211:8781}"
export ADMIN_USER="${ADMIN_USER:-admin}"
export ADMIN_PASSWORD="[REDACTED:secret]"
export ADMIN_DISPLAY_NAME="${ADMIN_DISPLAY_NAME:-Admin}"
export TENANT_ID="${TENANT_ID:-default}"

# Check if Maestro CLI is available
if ! command -v maestro &> /dev/null; then
    echo "ERROR: Maestro CLI not found. Please install from https://maestro.mobile.dev" >&2
    echo "      brew tap mobile-dev-inc/tap && brew install maestro" >&2
    exit 1
fi

# Check if YAML flow exists
if [[ ! -f "${FLOW_YAML}" ]]; then
    echo "ERROR: Flow YAML not found: ${FLOW_YAML}" >&2
    exit 1
fi

# Parse additional --env arguments
MAESTRO_ARGS=()
while [[ $# -gt 0 ]]; do
    case "$1" in
 --env)
     MAESTRO_ARGS+=("--env" "$2")
     shift 2
     ;;
        *)
     echo "ERROR: Unknown argument: $1" >&2
     echo "Usage: $0 [--env KEY=VALUE ...]" >&2
     exit 1
     ;;
    esac
done

# Display test configuration
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "Flow 11: Manual org_id Assignment Test"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "BASE_URL:   ${BASE_URL}"
echo "ADMIN_USER: ${ADMIN_USER}"
echo "TENANT_ID:  ${TENANT_ID}"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo ""

# Execute Maestro flow
echo "Executing Maestro flow: ${FLOW_YAML}"
maestro test "${FLOW_YAML}" \
    --env BASE_URL="${BASE_URL}" \
    --env ADMIN_USER="${ADMIN_USER}" \
    --env ADMIN_PASSWORD="[REDACTED:secret]" \
    --env ADMIN_DISPLAY_NAME="${ADMIN_DISPLAY_NAME}" \
    --env TENANT_ID="${TENANT_ID}" \
    "${MAESTRO_ARGS[@]}" \
    "$@"

exit_code=$?

if [[ $exit_code -eq 0 ]]; then
    echo ""
    echo "✅ Flow 11 PASSED: Manual org_id assignment test completed successfully"
else
    echo ""
    echo "❌ Flow 11 FAILED: Manual org_id assignment test failed (exit code: $exit_code)"
fi

exit $exit_code
