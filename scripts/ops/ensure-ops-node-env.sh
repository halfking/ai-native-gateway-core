#!/usr/bin/env bash
# Ensure OPS_NODE_REGION (and center-agent enablement) on local / 245 / 154.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"

# ★ 2026-12-15（L433 轮 · 部署前实测）：★ **必须走 SSOT 解析器**、★ 不能直连仓内软链 ★
#   ★ 现象：★ 在**隔离 worktree**（★ /tmp/lgw-r433 ★）里部署 245 时本脚本报
#     ★ `scripts/deploy-lib/targets.sh: No such file or directory` ★
#     ⇒ ★ 该步 WARN「OPS_NODE_REGION 设置失败、★ 继续部署」⇒ ★ 245 的 env 里 region
#       字段长期停留在旧值（★ 该步是**静默降级**、★ 不阻断部署 ★）
#   ★ 根因与修法：★ 同 sync-admin-password-from-env.sh（★ **完全同源** ★）★
#     ·根因＝`scripts/deploy-lib` 是相对软链（★ ../../../deploy-lib ★）⇒ 隔离 worktree 里悬空
#     · 修法＝改用 scripts/deploy-lib-resolve.sh（★ SSOT 解析器 ★）
#       ⇒ ★ 第一顺位 `$AIAN_DEPLOY_LIB` ⇒ ★ 调用方显式指定即生效 ★
# shellcheck source=../deploy-lib-resolve.sh
source "$ROOT/scripts/deploy-lib-resolve.sh"
# shellcheck source=../deploy-lib/targets.sh
source "$AIAN_DEPLOY_LIB/targets.sh"

TARGET="${1:-}"
REGION="${2:-$TARGET}"

usage() {
  echo "用法: $0 <local|245|154> [region]" >&2
  exit 1
}

[[ -n "$TARGET" ]] || usage
case "$TARGET" in
  local|245|154) ;;
  *) usage ;;
esac

case "$REGION" in
  local|245|154|unknown) ;;
  *) REGION="$TARGET" ;;
esac

SSH_PORT="${LLM_GATEWAY_SSH_PORT:-${SSH_PORT:-25022}}"
# ★ 2026-12-05 —— ssh 参数统一走 deploy-lib/targets.sh 的 ssh_target_prepare ——
#   本脚本此前自己拼 SSH_OPTS 直连，245 必然失败：245 的 sshd 只放行 252
#   源地址（2026-12-05 实测：直连 25022 连续 3 次 "Connection closed"，
#   从 252 发起同端口直连成功）。⇒ 部署时该步 WARN「OPS_NODE_REGION 设置失败」
#   并继续 ⇒ 245 的 env 里的 region 字段长期停留在旧值。
#   ⇒ 现在与 ssh-retry.sh、sync-admin-password-from-env.sh 共用同一入口。
# shellcheck source=../../deploy-lib/targets.sh
source "$AIAN_DEPLOY_LIB/targets.sh"
ssh_target_prepare "$TARGET" || { echo "ERROR: 解析 $TARGET 的 ssh 参数失败" >&2; exit 1; }
[[ -n "$SSH_TARGET_KEY" && -f "$SSH_TARGET_KEY" ]] || { echo "ERROR: missing SSH key for $TARGET" >&2; exit 1; }
SSH_OPTS=("${SSH_TARGET_OPTS[@]}")

env_file_for_target() {
  case "$1" in
    154) printf '%s\n' "/etc/llm-gateway-go/env" ;;
    245) printf '%s\n' "/opt/llm-gateway-go/.env" ;;
    *) printf '%s\n' "" ;;
  esac
}

upsert_env_keys() {
  local file=$1
  python3 - "$file" "$REGION" <<'PY'
import sys
from pathlib import Path

path = Path(sys.argv[1])
region = sys.argv[2]
wanted = {
    "LLM_GATEWAY_CENTER_URL": "https://llm.kxpms.cn",
    "OPS_NODE_REGION": region,
    "OPS_CENTER_AGENT_DISABLED": "0",
    "OPS_COLLECT_URL": "https://llm.kxpms.cn",
}
# 2026-08-17: 显式指定 encoding='utf-8'。Python 3.6 的 pathlib.Path.read_text()
# 默认走 locale.getpreferredencoding()，在 245 (LANG=C) 上是 ASCII；env 文件若含
# 中文注释/破折号等 UTF-8 字节，read_text() 会抛 UnicodeDecodeError。
lines = path.read_text(encoding='utf-8').splitlines() if path.exists() else []
out, touched = [], set()
for ln in lines:
    if (ln.startswith("LLM_GATEWAY_CENTER_URL=") or
            ln.startswith("OPS_NODE_REGION=") or
            ln.startswith("OPS_CENTER_AGENT_DISABLED=") or
            ln.startswith("OPS_COLLECT_URL=")):
        key = ln.split("=", 1)[0]
        if key in wanted:
            out.append(f"{key}={wanted[key]}")
            touched.add(key)
            continue
    out.append(ln)
if out and out[-1].strip():
    out.append("")
missing = [k for k in wanted if k not in touched]
if missing:
    out.append("# ops node telemetry (centeragent → 252 gateway_instances)")
    for k in sorted(missing):
        out.append(f"{k}={wanted[k]}")
path.parent.mkdir(parents=True, exist_ok=True)
path.write_text("\n".join(out).rstrip() + "\n", encoding='utf-8')
print("updated", path, "region=", region)
PY
}

if [[ "$TARGET" == "local" ]]; then
  local_env="$ROOT/.env"
  if [[ ! -f "$local_env" ]]; then
    cp "$ROOT/.env.example" "$local_env"
  fi
  upsert_env_keys "$local_env"
  mkdir -p "$HOME/.local/share/kx-gateway" /var/lib/kx-gateway 2>/dev/null || true
  echo "[ensure-ops-node-env] ✓ local .env OPS_NODE_REGION=$REGION"
  exit 0
fi

ENV_FILE="$(env_file_for_target "$TARGET")"
case "$TARGET" in
  154) SSH_HOST="${LLM_GATEWAY_154_SSH:-root@47.97.111.154}" ;;
  245) SSH_HOST="${LLM_GATEWAY_245_SSH:-root@8.136.114.245}" ;;
esac
# 目标机地址可能被环境变量覆盖（LLM_GATEWAY_245_SSH 等）⇒ 重解一次，
# 让 ProxyCommand 的转发目标与实际目标一致。
ssh_target_prepare "$TARGET" "$SSH_HOST" || { echo "ERROR: 解析 $TARGET 的 ssh 参数失败" >&2; exit 1; }
# 跳板由 ssh_target_prepare 统一注入（ProxyCommand），此处不再自行拼装。
echo "[ensure-ops-node-env] 更新 $TARGET ($ENV_FILE) region=$REGION"
ssh "${SSH_OPTS[@]}" "$SSH_TARGET_HOST" "python3 - <<'PY'
import shutil, time
from pathlib import Path

env_path = Path('$ENV_FILE')
region = '$REGION'
bak = env_path.with_suffix(env_path.suffix + f'.bak.ops.{time.strftime(\"%Y%m%d-%H%M%S\")}')
if env_path.exists():
    shutil.copy2(env_path, bak)
wanted = {
    'LLM_GATEWAY_CENTER_URL': 'https://llm.kxpms.cn',
    'OPS_NODE_REGION': region,
    'OPS_CENTER_AGENT_DISABLED': '0',
    'OPS_COLLECT_URL': 'https://llm.kxpms.cn',
}
# 2026-08-17: 显式 encoding='utf-8'，避免 Python 3.6 + LANG=C 默认 ASCII 抛
# UnicodeDecodeError（见上文同源 fix 注释）。
lines = env_path.read_text(encoding='utf-8').splitlines() if env_path.exists() else []
out, touched = [], set()
for ln in lines:
    if (ln.startswith('LLM_GATEWAY_CENTER_URL=') or
            ln.startswith('OPS_NODE_REGION=') or
            ln.startswith('OPS_CENTER_AGENT_DISABLED=') or
            ln.startswith('OPS_COLLECT_URL=')):
        key = ln.split('=', 1)[0]
        if key in wanted:
            out.append(f'{key}={wanted[key]}')
            touched.add(key)
            continue
    out.append(ln)
if out and out[-1].strip():
    out.append('')
missing = [k for k in wanted if k not in touched]
if missing:
    out.append('# ops node telemetry (centeragent → 252 gateway_instances)')
    for k in sorted(missing):
        out.append(f'{k}={wanted[k]}')
env_path.parent.mkdir(parents=True, exist_ok=True)
env_path.write_text('\\n'.join(out).rstrip() + '\\n', encoding='utf-8')
print('backup:', bak)
print('region:', region)
PY"
ssh "${SSH_OPTS[@]}" "$SSH_TARGET_HOST" "mkdir -p /var/lib/kx-gateway && chmod 700 /var/lib/kx-gateway"
echo "[ensure-ops-node-env] ✓ $TARGET 已设置 OPS_NODE_REGION=$REGION"
