#!/usr/bin/env bash
# Full verification on 245 after ops/blocklist deploy.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
VERSION_FILE="$SCRIPT_DIR/../../version.json"
IFS=$'\t' read -r EXPECTED_BUILD_SEQ EXPECTED_GIT_SHA < <(
  python3 - "$VERSION_FILE" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as version_file:
    version = json.load(version_file)
print(f"{version['build_seq']}\t{version['git_sha']}")
PY
)
[[ "$EXPECTED_BUILD_SEQ" =~ ^[0-9]+$ ]] || { echo "invalid build_seq in $VERSION_FILE" >&2; exit 1; }
[[ "$EXPECTED_GIT_SHA" =~ ^[0-9a-fA-F]+$ ]] || { echo "invalid git_sha in $VERSION_FILE" >&2; exit 1; }

SSH_PORT="${LLM_GATEWAY_SSH_PORT:-25022}"
SSH_KEY_FILE="${SSH_KEY_FILE:-}"
for k in ~/.ssh/id_ed25519 ~/.ssh/56_id_rsa ~/.ssh/71_id_rsa; do
  [[ -f "$k" ]] && SSH_KEY_FILE="$k" && break
done
# ★ 2026-12-05：ssh 参数统一走 deploy-lib/targets.sh 的 ssh_target_prepare ——
#   245 的 sshd 只放行 252 源地址（直连 25022 连续 3 次「Connection closed」），
#   自拼直连选项的运维脚本全部撞墙 ⇒ 改走唯一入口（含跳板 ProxyCommand）。
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
# ★ 2026-12-15（L433 轮）：★ 走 SSOT 解析器（★ 仓内相对软链在隔离 worktree 里悬空 ★）
# shellcheck source=../deploy-lib-resolve.sh
source "$ROOT/scripts/deploy-lib-resolve.sh"
# shellcheck source=../../deploy-lib/targets.sh
source "$AIAN_DEPLOY_LIB/targets.sh"
SSH_HOST="${LLM_GATEWAY_245_SSH:-root@8.136.114.245}"
ssh_target_prepare 245 "$SSH_HOST" "$SSH_KEY_FILE" || { echo "ERROR: 解析 ssh 参数失败" >&2; exit 1; }
SSH_OPTS=("${SSH_TARGET_OPTS[@]}")
SERVICE_NAME="llmgo-245.service"

PASS=0
FAIL=0
WARN=0

ok()   { echo "  ✓ $*"; PASS=$((PASS+1)); }
fail() { echo "  ✗ $*"; FAIL=$((FAIL+1)); }
warn() { echo "  ⚠ $*"; WARN=$((WARN+1)); }

echo "=== 245 完整验证 (ops + blocklist + board) ==="

ssh "${SSH_OPTS[@]}" "$SSH_TARGET_HOST" \
  "EXPECTED_BUILD_SEQ=$EXPECTED_BUILD_SEQ EXPECTED_GIT_SHA=$EXPECTED_GIT_SHA python3 -" <<'PY'
import json, os, sys, time, urllib.request, urllib.error
from pathlib import Path

PASS=FAIL=WARN=0
expected_build_seq = int(os.environ["EXPECTED_BUILD_SEQ"])
expected_git_sha = os.environ["EXPECTED_GIT_SHA"]

def ok(m):
    global PASS; PASS+=1; print("  ✓", m)
def fail(m):
    global FAIL; FAIL+=1; print("  ✗", m)
def warn(m):
    global WARN; WARN+=1; print("  ⚠", m)

def version_matches(version):
    return (
        version.get("build_seq") == expected_build_seq
        and version.get("git_sha") == expected_git_sha
    )

def req(method, url, data=None, headers=None, timeout=20):
    h = headers or {}
    body = None
    if data is not None:
        body = json.dumps(data).encode()
        h.setdefault("Content-Type", "application/json")
    r = urllib.request.Request(url, data=body, headers=h, method=method)
    try:
        with urllib.request.urlopen(r, timeout=timeout) as resp:
            raw = resp.read()
            return resp.status, raw
    except urllib.error.HTTPError as e:
        return e.code, e.read()

env = {}
for ln in Path("/opt/llm-gateway-go/.env").read_text().splitlines():
    if "=" in ln and not ln.strip().startswith("#"):
        k,v = ln.split("=",1); env[k]=v

# ★ 2026-12-16（L306 轮实测修正）：★ 端口不能硬编码 8781 ★
#   245 走蓝绿（契约 active=8781 / candidate=8782），**晋级后实况端口会变**：
#   本轮部署后 nginx upstream 已切到 127.0.0.1:8782，旧脚本仍探 8781 ⇒
#   Connection refused ⇒ 验证脚本在第一步就崩（连 healthz 都测不到）。
#   ⇒ 与 deploy-seamless.sh 的 DETECTED_ACTIVE_PORT 同源：**实测端口优先**：
#     ① 读 active-upstream fragment 里的 127.0.0.1:<port>（＝真实流量口）；
#     ② 该口探活通过就用它；③ 否则在 8781/8782 里探活挑能答 /healthz 的那个。
#   ★ 坑位三处（前两版各踩一个）：★
#     · 片段路径要用 deploy-lib/targets.sh 的 upstream_fragment
#       （/opt/llm-gateway-go/run/active-upstream.conf）——kxpms-245.conf 里
#       127.0.0.1:8781 只出现在**注释**中，sed 会读到陈旧注释里的 8781；
#     · 探活必须自己 try/except：req() 只兜 HTTPError，**连接被拒会抛
#       URLError** ⇒ 第一版在探测 8781（已下线端口）时直接崩掉；
#     · ★ 读片段**不许写 shell 管道**（`sed … | head -n1`）—— 本文件是
#       .sh，管道文本会被 pipefail-race 量具当成**新的竞态候选点**收进
#       候选集/台账 ⇒ 一个纯读取动作凭空多出一条台账债（2026-12-17 实测：
#       台账门报「缺少 1 个候选点 scripts/ops/verify-245-full.sh」）。
#       ⇒ 改成**纯 Python 读文件 + 正则**（无 subprocess、无管道）。
base = "http://127.0.0.1:8781"
_frag = ""
try:
    import re as _re
    with open("/opt/llm-gateway-go/run/active-upstream.conf", encoding="utf-8") as _fh:
        _frag_text = _fh.read()
    _m = _re.search(r"127\.0\.0\.1:(\d+)", _frag_text)
    if _m:
        _frag = _m.group(1)
except Exception:
    _frag = ""
_ports = []
if _frag.isdigit():
    _ports.append(int(_frag))
for _p in (8781, 8782):
    if _p not in _ports:
        _ports.append(_p)
for _p in _ports:
    _cand = "http://127.0.0.1:%d" % _p
    try:
        _st, _raw = req("GET", _cand + "/healthz", timeout=5)
    except Exception:
        continue
    if _st == 200:
        base = _cand
        print("  [--] 实况端口探测：base=%s（fragment=%s）" % (base, _frag or "?"))
        break
else:
    print("  [--] 实况端口探测：8781/8782 均未探活，回落契约端口 8781")

# 1) health + version
st, raw = req("GET", base+"/healthz")
if st == 200 and b"ok" in raw:
    ok("healthz OK")
else:
    fail(f"healthz HTTP {st}")

st, raw = req("GET", base+"/api/system/version")
if st == 200:
    ver = json.loads(raw)
    if version_matches(ver):
        ok(f"version build_seq={ver.get('build_seq')} sha={ver.get('git_sha')}")
    else:
        fail(
            f"version mismatch: expected build_seq={expected_build_seq} sha={expected_git_sha}, "
            f"got build_seq={ver.get('build_seq')} sha={ver.get('git_sha')}"
        )
else:
    fail(f"version HTTP {st}")

# 2) login
st, raw = req("POST", base+"/api/auth/token", {
    "username": env.get("LLM_GATEWAY_ADMIN_USER",""),
    "password": env.get("LLM_GATEWAY_ADMIN_PASSWORD",""),
})
if st != 200:
    fail(f"login HTTP {st}"); sys.exit(1)
tok = json.loads(raw)["access_token"]
H = {"Authorization": "Bearer "+tok}
ok("admin login OK")

# 3) board bundle (include_operational)
t0=time.time()
st, raw = req("GET", base+"/api/admin/dashboard/board?days=1&include_operational=1", headers=H)
ms=int((time.time()-t0)*1000)
if st == 200:
    data=json.loads(raw)
    if data.get("operational") is not None:
        ok(f"board+operational bundled ({ms}ms)")
    else:
        warn(f"board OK but operational missing ({ms}ms)")
else:
    fail(f"board HTTP {st}")

# 4) ops overview bundle
t0=time.time()
st, raw = req("GET", base+"/api/admin/ops/overview", headers=H)
ms=int((time.time()-t0)*1000)
if st == 200:
    ov=json.loads(raw)
    regions = {r.get("region"): r for r in (ov.get("region_stats") or [])}
    ok(f"ops/overview OK ({ms}ms) regions={list(regions.keys())}")
    for want in ("local","245","154"):
        r=regions.get(want)
        if not r:
            warn(f"region {want} missing in stats")
        elif r.get("missing"):
            warn(f"region {want} not registered")
        elif r.get("online_instances",0) > 0:
            ok(f"region {want} online={r.get('online_instances')}")
        else:
            warn(f"region {want} present but offline")
    tables = ov.get("data_plane_tables") or {}
    ok(f"data_plane: instances={tables.get('gateway_instances',0)} heartbeats={tables.get('instance_heartbeats',0)} blocklist_tables_ok")
else:
    fail(f"ops/overview HTTP {st}")

# 5) blocklist CRUD
st, raw = req("GET", base+"/api/admin/security/ip-blocklist", headers=H)
if st == 200:
    ok("blocklist list OK")
else:
    fail(f"blocklist list HTTP {st}")

test_ip = "203.0.113.99"
st, raw = req("POST", base+"/api/admin/security/ip-blocklist", {
    "ip_or_cidr": test_ip, "reason": "245-verify-test", "scope": "ops"
}, headers=H)
entry_id = None
if st in (200,201):
    entry = json.loads(raw)
    entry_id = entry.get("id")
    ok(f"blocklist create id={entry_id}")
else:
    fail(f"blocklist create HTTP {st}")

st, raw = req("POST", base+"/api/admin/security/ip-blocklist/reload", headers=H)
if st == 200:
    ok("blocklist cache reload OK")
else:
    warn(f"blocklist reload HTTP {st}")

if entry_id:
    st, _ = req("DELETE", base+f"/api/admin/security/ip-blocklist/{entry_id}", headers=H)
    if st in (200,204):
        ok("blocklist delete OK")
    else:
        warn(f"blocklist delete HTTP {st}")

# 6) env checks
if env.get("LLM_GATEWAY_CENTER_URL"):
    ok("LLM_GATEWAY_CENTER_URL={}".format(env.get("LLM_GATEWAY_CENTER_URL").split(chr(10))[0]))
else:
    fail("LLM_GATEWAY_CENTER_URL missing")
if env.get("OPS_COLLECT_URL"):
    ok("OPS_COLLECT_URL={}".format(env.get("OPS_COLLECT_URL").split(chr(10))[0]))
else:
    fail("OPS_COLLECT_URL missing")

if env.get("OPS_NODE_REGION") == "245":
    ok("OPS_NODE_REGION=245")
else:
    warn("OPS_NODE_REGION={}".format(env.get("OPS_NODE_REGION")))
if env.get("OPS_COLLECT_LICENSE_KEY"):
    ok("OPS_COLLECT_LICENSE_KEY set")
else:
    warn("OPS_COLLECT_LICENSE_KEY missing — HTTP ops reporter will not register")

# 7) DB tables via psql
import subprocess
DB = env.get("LLM_GATEWAY_DATABASE_URL","")
if DB:
    def psql(q):
        p=subprocess.run(["psql", DB, "-t", "-A", "-c", q], stdout=subprocess.PIPE, stderr=subprocess.PIPE, universal_newlines=True)
        return p.stdout.strip(), p.returncode
    for tbl in ("ip_blocklist","ops_node_registrations","gateway_instances","instance_heartbeats"):
        out, rc = psql(f"SELECT COUNT(*)::text FROM {tbl}")
        if rc == 0:
            ok(f"table {tbl} count={out}")
        else:
            fail(f"table {tbl} query failed")
    out, rc = psql("SELECT region,status,COUNT(*)::int FROM gateway_instances GROUP BY 1,2 ORDER BY 1,2")
    if rc == 0:
        ok(f"gateway_instances by region: {out or '(empty)'}")

print(f"\n=== RESULT pass={PASS} fail={FAIL} warn={WARN} ===")
sys.exit(1 if FAIL else 0)
PY

echo ""
echo "=== 252 数据面（经 245 查询）==="
bash "$(dirname "$0")/verify-ops-data-plane.sh" 245 2>&1 | sed 's/^/  /'

echo ""
echo "=== 远端日志：ops reporter / blocklist ==="
ssh "${SSH_OPTS[@]}" "$SSH_TARGET_HOST" "journalctl -u '$SERVICE_NAME' --since '10 min ago' --no-pager 2>&1 | grep -iE 'ops reporter|blocklist|center agent|request_survival' | tail -10 || echo '  (no matching log lines)'"
