#!/usr/bin/env bash
# =====================================================================
# scripts/checks/maestro-flow-asset-gate.test.sh —— 夹具测试（★ 门自己的自证 ★）
#
# ★★ 为什么需要它（★ 一句话说清 ★★）：
#   ★ 本门判的是【引用集合 vs 资产集合】⇒ ★ **它不需要任何外部依赖**
#     ⇒ ★★ 判据逻辑可以在**没有真仓、没有 maestro、没有设备**的机器上验证 ★★
#     ⇒ ★★ ⇒ 这就是本文件存在的理由 ★★
#
# ★ ★★ 四态自证（★ 本文件的全部内容 ★★）：
#   ★ 臂 A：★ 一条引用指向的 flow **不在仓、也不在登记册** ⇒ ★ **红（EXIT=1）** ★
#   ★ 臂 B：★ 缺失的那条**在登记册里** ⇒ ★ **绿（EXIT=0）**（★ 恒红的门等于没有门 ★）
#   ★ 臂 C：★ 全部引用都对得上 ⇒ ★ **绿（EXIT=0）** ★
#   ★ 臂 D：★ 扫描面里一个 .sh 都没有 ⇒ ★ **ABORT（EXIT=2）**（★ 门坏了 ★）
#
# ★★ 判据的「有牙」靠臂 A 证明：★ 把臂 A 那条缺口登记进登记册 ⇒
#   ★★ 同一个缺口就变绿（★ 臂 B ★）⇒ ★★ ⇒★ **红与绿的差别只来自登记册** ⇒
#   ★★ ⇒★ 门既不是恒绿、也不是恒红 ★★
# =====================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$REPO_ROOT" || exit 1

GATE="scripts/checks/maestro-flow-asset-gate.sh"

PASS=0
FAIL=0
note() { printf '%s\n' "$*"; }
ok()   { printf '  ✔ %s\n' "$*"; PASS=$((PASS+1)); }
bad()  { printf '  ✘ %s\n' "$*" >&2; FAIL=$((FAIL+1)); }

run_gate() {
  # 用法：run_gate <fixture_root> ⇒ 回填 rc
  MAESTRO_FLOW_ASSET_ROOT="$1" bash "$GATE" >"$1/gate.out" 2>&1
  rc=$?
  return 0
}

make_fixture() {
  # 用法：make_fixture <dir> <引用行...>
  local dir="$1"; shift
  mkdir -p "$dir/maestro/flows"
  : >"$dir/maestro/flows/01-a.yaml"
  {
    printf '#!/usr/bin/env bash\n'
    for ref in "$@"; do
      printf 'echo "%s"\n' "$ref"
    done
  } >"$dir/maestro/run-fixture.sh"
}

# ── 臂 A：缺失且**不在登记册** ⇒ 红 ───────────────────────────────────
FIX_A="$(mktemp -d "${TMPDIR:-/tmp}/mfa-a.XXXXXX")"
make_fixture "$FIX_A" "flows/01-a.yaml" "flows/99-missing.yaml"
run_gate "$FIX_A"
if [ "${rc}" -eq 1 ]; then
  ok "臂 A：新缺口判红（EXIT=1）"
else
  bad "臂 A：期望 EXIT=1，实得 ${rc}"
  sed 's/^/      /' "$FIX_A/gate.out"
fi

# ── 臂 B：缺失但**在登记册** ⇒ 绿（★ 不恒红 ★）────────────────────
FIX_B="$(mktemp -d "${TMPDIR:-/tmp}/mfa-b.XXXXXX")"
# ★ ★★ 2026-12-23 L468（D-30）：★ 夹具键换成**仍在册**的 24 号缺口（★ 同臂 E 的理由 ★）
make_fixture "$FIX_B" "flows/01-a.yaml" "flows/24-casdoor-oauth.yaml"
run_gate "$FIX_B"
if [ "${rc}" -eq 0 ]; then
  ok "臂 B：在册缺口不判红（EXIT=0）"
else
  bad "臂 B：期望 EXIT=0，实得 ${rc}"
  sed 's/^/      /' "$FIX_B/gate.out"
fi

# ── 臂 C：全部对得上 ⇒ 绿 ───────────────────────────────────────────
FIX_C="$(mktemp -d "${TMPDIR:-/tmp}/mfa-c.XXXXXX")"
make_fixture "$FIX_C" "flows/01-a.yaml"
run_gate "$FIX_C"
if [ "${rc}" -eq 0 ]; then
  ok "臂 C：引用与资产对得上（EXIT=0）"
else
  bad "臂 C：期望 EXIT=0，实得 ${rc}"
  sed 's/^/      /' "$FIX_C/gate.out"
fi

# ── 臂 D：扫描面为空 ⇒ ABORT ────────────────────────────────────────
FIX_D="$(mktemp -d "${TMPDIR:-/tmp}/mfa-d.XXXXXX")"
mkdir -p "$FIX_D/maestro/flows"
run_gate "$FIX_D"
if [ "${rc}" -eq 2 ]; then
  ok "臂 D：扫描面为空 ⇒ ABORT（EXIT=2）"
else
  bad "臂 D：期望 EXIT=2，实得 ${rc}"
  sed 's/^/      /' "$FIX_D/gate.out"
fi

# ── 臂 E：登记册过期（资产已存在）⇒ 红（★ 台账不许空转 ★）─────────
FIX_E="$(mktemp -d "${TMPDIR:-/tmp}/mfa-e.XXXXXX")"
# ★ ★★ 2026-12-23 L468 12h 审计轮（D-30）：★ **夹具键换成仍在册的 24 号缺口** ★★
#   ⇒ ★ 原夹具用 `27-auth-mode-switch.yaml` ⇒ ★ 而 D-29 已把那条**过期登记删掉** ★
#     （★ 该资产 2026-12-08 已落仓 ⇒ ★ 缺口不再存在 ★★）⇒ ⇒ 臂 E 触发不到「登记册过期」
#     ⇒ ⇒ **自测失配**（★ 期望 EXIT=1、★ 实得 0 ★★）⇒ ⇒ 夹具改用**仍在册**的 24 号 ★★
make_fixture "$FIX_E" "flows/24-casdoor-oauth.yaml"
printf 'appId: demo\n---\n- launchApp\n' >"$FIX_E/maestro/flows/24-casdoor-oauth.yaml"
run_gate "$FIX_E"
if [ "${rc}" -eq 1 ]; then
  ok "臂 E：登记册过期判红（EXIT=1）"
else
  bad "臂 E：期望 EXIT=1，实得 ${rc}"
  sed 's/^/      /' "$FIX_E/gate.out"
fi

# ── 臂 F：形态 B（`${SCRIPT_DIR}/x.yaml`）指向缺失资产 ⇒ 红 ──────────
# ★ 这一臂专门覆盖「壳把 YAML 路径存进变量」的形态（★ 实测：★ 仓内
#   maestro/flows/*.sh 全部是这一形态 ★）⇒ ★ 只抓 `flows/x.yaml` 形态
#   的门会把它们全漏掉 ★。
FIX_F="$(mktemp -d "${TMPDIR:-/tmp}/mfa-f.XXXXXX")"
mkdir -p "$FIX_F/maestro/flows"
{
  printf '#!/usr/bin/env bash\n'
  printf 'SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"\n'
  printf 'FLOW_YAML="${SCRIPT_DIR}/98-via-vars.yaml"\n'
  printf 'maestro test "${FLOW_YAML}"\n'
} >"$FIX_F/maestro/flows/98-wrapper.sh"
run_gate "$FIX_F"
if [ "${rc}" -eq 1 ]; then
  ok "臂 F：形态 B（\${SCRIPT_DIR}）指向缺失资产判红（EXIT=1）"
else
  bad "臂 F：期望 EXIT=1，实得 ${rc}"
  sed 's/^/      /' "$FIX_F/gate.out"
fi

rm -rf "$FIX_A" "$FIX_B" "$FIX_C" "$FIX_D" "$FIX_E" "$FIX_F"

printf '\n'
if [ "${FAIL}" -ne 0 ]; then
  printf 'FAIL: %s 条不符（★ 门的判据逻辑有问题 ★）\n' "$FAIL" >&2
  exit 1
fi
printf 'PASS: %s 条自证全部符合\n' "$PASS"
exit 0
