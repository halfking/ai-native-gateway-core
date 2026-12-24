#!/usr/bin/env bash
# Check the actual deploy fragments without starting a container.
set -euo pipefail
engine="$(dirname "$0")/deploy-seamless-docker.sh"
ENV_FILE="$(mktemp)"
trap 'rm -f "$ENV_FILE"' EXIT
grep -Eq 'DD_REQUEST_METRICS_WAIT_SECS OMNIFREE_ENABLED ' "$engine"
read_switch="$(sed -n '/^if .*OMNIFREE_ENABLED.*ENV_FILE/,/^case .*OMNIFREE_ENABLED/p' "$engine")"
persist="$(sed -n '/^  if .*OMNIFREE_ENABLED/,/^  fi/p' "$engine")"
inject="$(sed -n '/^if .* -n .*OMNIFREE_ENABLED/,/^fi$/p' "$engine")"
die() { exit 2; }
check() {
  local OMNIFREE_ENABLED="$1"
  local -a GW_ENV=()
  eval "$read_switch"
  eval "$persist" >"$ENV_FILE"
  eval "$inject"
  [[ "$(cat "$ENV_FILE")" == "export OMNIFREE_ENABLED=$2" ]]
  [[ "${GW_ENV[*]}" == "-e OMNIFREE_ENABLED=$2" ]]
}
check true true
check '' true
check false false
check '' false
if ( check invalid invalid ); then exit 1; fi
echo 'OmniFree switch forwarding, persistence, rollback and validation PASS'
