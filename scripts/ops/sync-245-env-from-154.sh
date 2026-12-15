#!/usr/bin/env bash
# 从 154 同步 245 缺失的关键 env（admin 登录等）。
set -euo pipefail

SSH_PORT="${LLM_GATEWAY_SSH_PORT:-${SSH_PORT:-25022}}"
SSH_KEY_154="${SSH_KEY_154:-${SSH_KEY_FILE:-}}"
SSH_KEY_245="${SSH_KEY_245:-${SSH_KEY_FILE:-}}"
[[ -n "$SSH_KEY_154" && -f "$SSH_KEY_154" ]] || { echo "ERROR: missing SSH_KEY_154" >&2; exit 1; }
[[ -n "$SSH_KEY_245" && -f "$SSH_KEY_245" ]] || { echo "ERROR: missing SSH_KEY_245" >&2; exit 1; }
SSH_154="${LLM_GATEWAY_154_SSH:-root@47.97.111.154}"
SSH_245="${LLM_GATEWAY_245_SSH:-root@8.136.114.245}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
# ★ 2026-12-05：ssh/scp 参数统一走 deploy-lib/targets.sh 的 ssh_target_prepare ——
#   245 的 sshd 只放行 252 源地址，直连 25022 必被关闭连接 ⇒ scp 到 245 同样
#   必须走跳板（ProxyCommand 对 scp 同样适用）。
# ★ 2026-12-15（L433 轮 · 部署前实测）：★ **必须走 SSOT 解析器**、★ 不能直连仓内软链 ★
#   ★ 现象：★ `scripts/deploy-lib` 是**相对软链**（★ ../../../deploy-lib ★）⇒ 只在
#     ★ **规范 checkout 深度**下解析得到 ⇒ ★ 隔离 worktree（★ /tmp/lgw-r433 ★）里**悬空** ★
#     ⇒ ★ 本脚本此前**硬编码** `source "$SCRIPT_DIR/../../deploy-lib/targets.sh"` ⇒
#       ★ 在隔离树里报 `scripts/deploy-lib/targets.sh: No such file or directory` ★
#   ★ 修法：★ 改用 `deploy-lib-resolve.sh`（★ 候选链第一顺位是 `$AIAN_DEPLOY_LIB` ★
#     ★ ⇒ 调用方显式指定即生效、★ 永不被覆盖 ★）⇒ ★ 与部署入口（★ deploy-245.sh ★）
#       ★ 以及兄弟 ops 脚本**同一份解析口径** ★
# shellcheck source=../deploy-lib-resolve.sh
source "$ROOT/scripts/deploy-lib-resolve.sh"
# shellcheck source=../deploy-lib/targets.sh
source "$AIAN_DEPLOY_LIB/targets.sh"
ssh_target_prepare 154 "$SSH_154" "$SSH_KEY_154" || { echo "解析 154 的 ssh 参数失败" >&2; exit 1; }
SSH_OPTS_154=("${SSH_TARGET_OPTS[@]}")
SSH_HOST_154="$SSH_TARGET_HOST"
ssh_target_prepare 245 "$SSH_245" "$SSH_KEY_245" || { echo "解析 245 的 ssh 参数失败" >&2; exit 1; }
SSH_OPTS_245=("${SSH_TARGET_OPTS[@]}")
SCP_OPTS_245=("${SSH_TARGET_SCP_OPTS[@]}")
SSH_245="$SSH_TARGET_HOST"
TMP="/tmp/llm-gateway-154-admin-keys.$$"
trap 'rm -f "$TMP"' EXIT

echo "[sync-245-env] 从 154 导出 admin 键..."
ssh "${SSH_OPTS_154[@]}" "$SSH_HOST_154" \
  "grep -E '^LLM_GATEWAY_(ADMIN_USER|ADMIN_PASSWORD|PUBLIC_URL)=' /etc/llm-gateway-go/env" >"$TMP"
[[ -s "$TMP" ]] || { echo "ERROR: 154 未找到 ADMIN 键" >&2; exit 1; }

echo "[sync-245-env] 合并到 245 .env..."
scp "${SCP_OPTS_245[@]}" \
  "$TMP" "$SSH_245:/tmp/llm-154-admin-keys.env"
ssh "${SSH_OPTS_245[@]}" "$SSH_245" "python3 - <<'PY'
import shutil, time
from pathlib import Path

src = Path('/tmp/llm-154-admin-keys.env')
env_path = Path('/opt/llm-gateway-go/.env')
bak = Path(f'/opt/llm-gateway-go/.env.bak.sync154.{time.strftime(\"%Y%m%d-%H%M%S\")}')
shutil.copy2(env_path, bak)

incoming = {}
for line in src.read_text().splitlines():
    line = line.strip()
    if line and '=' in line:
        k, v = line.split('=', 1)
        incoming[k] = v
if 'LLM_GATEWAY_ADMIN_PASSWORD' in incoming:
    incoming['LLM_GATEWAY_SEED_ADMIN_PASSWORD'] = incoming['LLM_GATEWAY_ADMIN_PASSWORD']

lines = env_path.read_text().splitlines()
out, added = [], []
for ln in lines:
    if ln.startswith('LLM_GATEWAY_') and '=' in ln:
        key = ln.split('=', 1)[0]
        if key in incoming:
            out.append(f'{key}={incoming[key]}')
            added.append(key)
            del incoming[key]
        else:
            out.append(ln)
    else:
        out.append(ln)
if out and out[-1].strip():
    out.append('')
if incoming:
    out.append('# synced from 154')
    for k in sorted(incoming):
        out.append(f'{k}={incoming[k]}')
        added.append(k)
env_path.write_text('\n'.join(out) + '\n')
try:
    src.unlink()
except FileNotFoundError:
    pass
print('backup:', bak)
print('keys:', ','.join(sorted(set(added))))
PY"

echo "[sync-245-env] 同步 admin 密码到 users 表..."
bash "$SCRIPT_DIR/sync-admin-password-from-env.sh" 245

echo "[sync-245-env] 验证登录..."
ssh "${SSH_OPTS_245[@]}" "$SSH_245" "python3 - <<'PY'
import json, urllib.request
from pathlib import Path
env = {}
for ln in Path('/opt/llm-gateway-go/.env').read_text().splitlines():
    if '=' in ln and not ln.strip().startswith('#'):
        k, v = ln.split('=', 1)
        env[k] = v
for req in ('LLM_GATEWAY_ADMIN_USER', 'LLM_GATEWAY_ADMIN_PASSWORD'):
    if req not in env or not env[req]:
        raise SystemExit(f'missing {req}')
body = json.dumps({'username': env['LLM_GATEWAY_ADMIN_USER'], 'password': env['LLM_GATEWAY_ADMIN_PASSWORD']}).encode()
req = urllib.request.Request('http://127.0.0.1:8781/api/auth/token', data=body, headers={'Content-Type': 'application/json'}, method='POST')
with urllib.request.urlopen(req, timeout=15) as r:
    print('login HTTP', r.status)
PY"

echo "[sync-245-env] ✓ 245 环境已更正"
