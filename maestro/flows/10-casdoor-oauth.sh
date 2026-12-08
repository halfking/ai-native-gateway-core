#!/usr/bin/env bash
# Flow 10: Casdoor OAuth Integration Test
# 
# This script wraps the Maestro YAML flow for Casdoor OAuth testing.
# It provides a shell interface to the declarative YAML test definition.
#
# Usage:
#   bash maestro/flows/10-casdoor-oauth.sh [--env KEY=VALUE ...]
#
# Environment Variables:
#   BASE_URL   - Gateway base URL (default: http://192.168.31.211:8781)
#   CASDOOR_BASE_URL  - Casdoor base URL (default: https://auth.itestu.cn)
#   TEST_USERNAME     - Test user (default: test-oauth-user)
#   TEST_PASSWORD     - Test password (default: TestPass123!)
#   TENANT_ID - Tenant ID (default: default)

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
FLOW_YAML="${SCRIPT_DIR}/10-casdoor-oauth.yaml"

# Default environment variables
export BASE_URL="${BASE_URL:-http://192.168.31.211:8781}"
export CASDOOR_BASE_URL="${CASDOOR_BASE_URL:-https://auth.itestu.cn}"
export TEST_USERNAME="${TEST_USERNAME:-test-oauth-user}"
export TEST_PASSWORD="${TEST_PASSWORD:-TestPass123!}"
export TENANT_ID="${TENANT_ID:-default}"

# Check if Maestro CLI is available
if ! command -v maestro &> /dev/null; then
  echo "ERROR: Maestro CLI not found. Please install from https://maestro.mobile.dev" >&2
    echo "      brew tap mobile-dev-inc/tap && brew install maestro" >&2
    exit 1
fi

# Check if YAML flow exists.
# ★ 2026-12-08（12h 审计轮 P2-14）：★ 原为 `if [[ !-f "${FLOW_YAML}" ]]` ⇒
#   ★ `!` 与 `-f` 之间**少一个空格** ⇒ ★ bash **解析不过** ⇒ ★★ 本脚本
#   ★★ 连语法都过不去 ⇒ ★★ 这道「YAML 不存在就报错退出」的守卫
#   ★★ **从未生效过**（★ 而它恰恰就是「不静默跳过」的那道守卫 ★）★★
#   ★ 同批修：★ 文案里的 `installmaestro` / `notfound` 两处漏空格（★ 会误导运维 ★）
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
echo "Flow 10: CasdoorOAuth Integration Test"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "BASE_URL:  ${BASE_URL}"
echo "CASDOOR_BASE_URL: ${CASDOOR_BASE_URL}"
echo "TEST_USERNAME:    ${TEST_USERNAME}"
echo "TENANT_ID:        ${TENANT_ID}"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo ""

#ExecuteMaestro flow
echo "Executing Maestro flow: ${FLOW_YAML}"
maestro test "${FLOW_YAML}" \
    --env BASE_URL="${BASE_URL}" \
    --env CASDOOR_BASE_URL="${CASDOOR_BASE_URL}" \
    --env TEST_USERNAME="${TEST_USERNAME}" \
    --env TEST_PASSWORD="${TEST_PASSWORD}" \
    --env TENANT_ID="${TENANT_ID}" \
   "${MAESTRO_ARGS[@]}" \
    "$@"

exit_code=$?

if [[ $exit_code -eq 0 ]]; then
    echo ""
 echo "✅ Flow 10 PASSED: Casdoor OAuth integration test completed successfully"
else
    echo ""
   echo "❌ Flow 10 FAILED:CasdoorOAuth integration test failed (exit code: $exit_code)"
fi

exit $exit_code
