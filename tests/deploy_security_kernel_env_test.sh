#!/usr/bin/env bash
# F3 (2026-12-24 audit): security kernel / bank profile switches must survive
# both local runtime shapes (Docker --env-file and native dl_load_env_file).
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
source "$ROOT/scripts/deploy-local-lib.sh" || { printf 'FATAL: cannot source deploy-local-lib.sh\n' >&2; exit 1; }
TASK_TMP="$(mktemp -d -t security-kernel-env.XXXXXX)"
trap 'rm -rf "$TASK_TMP"' EXIT
export LLM_GATEWAY_ROOT="$TASK_TMP/root"

KEYS=(
  LLM_GATEWAY_SECURITY_KERNEL_ENABLED
  LLM_GATEWAY_SECURITY_KERNEL_MODE
  LLM_GATEWAY_SECURITY_KERNEL_TENANTS
  LLM_GATEWAY_SECURITY_KERNEL_POINTS
  LLM_GATEWAY_SECURITY_KERNEL_POINT_P0
  LLM_GATEWAY_SECURITY_KERNEL_POINT_P1
  LLM_GATEWAY_SECURITY_KERNEL_POINT_P2
  LLM_GATEWAY_SECURITY_KERNEL_POINT_P3
  LLM_GATEWAY_SECURITY_KERNEL_POINT_P4
  LLM_GATEWAY_SECURITY_KERNEL_POINT_P5
  LLM_GATEWAY_SECURITY_KERNEL_POINT_P6
  LLM_GATEWAY_SECURITY_KERNEL_POINT_P7
  LLM_GATEWAY_SECURITY_KERNEL_EVAL_TIMEOUT_MS
  LLM_GATEWAY_SECURITY_KERNEL_ALLOW_LOCAL_FALLBACK
  LLM_GATEWAY_SECURITY_KERNEL_LOCAL_MODEL
  LLM_GATEWAY_SECURITY_KERNEL_POLICY_VERSION
  LLM_GATEWAY_BANK_SECURITY_PROFILE
  LLM_GATEWAY_BANK_SECURITY_TENANTS
  LLM_GATEWAY_PROMPT_INJECTION_ENFORCE
  LLM_GATEWAY_TRUSTED_JUDGE_HOSTS
)

assert_value() {
  local file="$1" key="$2" expected="$3"
  if ! grep -Fqx "$key=$expected" "$file"; then
    printf 'FAIL: emitted runtime environment must contain %s=%s\n' "$key" "$expected" >&2
    printf '      matched line: %s\n' "$(grep -n "^$key" "$file" || echo '<missing>')" >&2
    exit 1
  fi
}

for shape in 0 1; do
  export DL_DOCKER="$shape"
  for k in "${KEYS[@]}"; do unset "$k"; done
  dl_write_env "$TASK_TMP/runtime.env" 8782
  for k in "${KEYS[@]}"; do
    assert_value "$TASK_TMP/runtime.env" "$k" ''
  done
  for k in "${KEYS[@]}"; do
    export "$k=probe-$k"
  done
  dl_write_env "$TASK_TMP/runtime.env" 8782
  for k in "${KEYS[@]}"; do
    assert_value "$TASK_TMP/runtime.env" "$k" "probe-$k"
  done
done
printf 'PASS: %d security kernel/bank switches survive host and docker runtime environment\n' "${#KEYS[@]}"
