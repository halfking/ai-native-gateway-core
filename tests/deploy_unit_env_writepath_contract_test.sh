#!/usr/bin/env bash
# =====================================================================
# tests/deploy_unit_env_writepath_contract_test.sh
# —— 「systemd 单元必须给 env 落点目录留写权限」契约门
#
# ★ 这道门守什么（2026-12-06 真机实测暴露的真缺陷）★
#
#   现象（245，2026-12-06 真机）：
#     系统配置页「敏感 env 直改」在 245/154 上 **必然 500**。
#     逐字错误：「backup failed: open /etc/llm-gateway-go/env.bak.…:
#                read-only file system」
#
#   根因（两层，缺一不可）：
#     ① unit 模板写 ProtectSystem=full ⇒ **/etc 整棵树被 bind mount 成只读**
#        ⇒ 落笔第一步（建备份 + 建临时文件）就 EROFS；
#     ② 产品侧 fileWritableByProcess **只查属主/权限位、不查挂载只读**
#        ⇒ preview 谎报 writable:true ⇒ UI 承诺了一件做不到的事。
#
#   本门守的是 ①（部署模板这一层）：**凡是要跑「敏感 env 直改」的
#   systemd 单元，都必须显式 ReadWritePaths 放开 env 落点目录**。
#
# ★ 为什么这道门要有牙（负控）★
#   判据若只看「模板里有没有 ReadWritePaths 这一行字」，
#   ⇒ 一个**写错路径**的 ReadWritePaths 也能通过（字面量在、但目录不对）
#   ⇒ 那就是「遮蔽型假绿」。
#   ⇒ 故本门**逐条点名具体路径**，且带一条负控：
#      把 ReadWritePaths 改成别的目录 ⇒ 子进程里必须翻红。
#
# ★ 覆盖面
#   · deploy/llmgo-245-canary@.service      （245 蓝绿候选）
#   · deploy/llm-gateway-go-canary@.service （154 蓝绿候选）
#
# 用法：bash tests/deploy_unit_env_writepath_contract_test.sh
# 退出码：0=全绿；1=有红（逐条打印判据形态）
# =====================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

PASS=0
FAIL=0

ok()   { printf '  ✓ %s\n' "$*"; PASS=$((PASS+1)); }
err()  { printf '  ✗ %s\n' "$*"; FAIL=$((FAIL+1)); }

# 需要的 env 落点目录（与 admin/env_source.go 的 envSSOTPath 同口径）。
REQUIRED_DIR="/etc/llm-gateway-go"

# ── 判据 1：每个蓝绿候选 unit 都必须放开 REQUIRED_DIR 的写权限 ──────────
UNITS=(
  "deploy/llmgo-245-canary@.service"
  "deploy/llm-gateway-go-canary@.service"
)

# ★ bash 3.2（macOS 自带）+ set -u：空数组展开会报 "unbound variable" ★
#   ⇒ 用计数守卫，而不是 ${UNITS[@]} 无条件展开。
UNIT_COUNT=${#UNITS[@]}

for (( i=0; i<UNIT_COUNT; i++ )); do
  u="${UNITS[$i]}"
  if [[ ! -f "${u}" ]]; then
    err "${u}：文件不存在（unit 模板缺失）"
    continue
  fi
  if grep -qx "ReadWritePaths=${REQUIRED_DIR}" "${u}"; then
    ok "${u}：ReadWritePaths=${REQUIRED_DIR} 存在"
  else
    err "${u}：缺少 ReadWritePaths=${REQUIRED_DIR} ⇒ ProtectSystem=full 会把 ${REQUIRED_DIR} 挂成只读 ⇒ 敏感 env 直改必然 EROFS/500"
  fi
done

# ── 判据 2：ProtectSystem=full 必须仍在（不得为图省事整体关掉沙箱）──────
#   门的存在意义是「**只放开这一个目录**」⇒ 整体关掉 ProtectSystem
#   是**更差**的形态 ⇒ 必须被门挡住。
for (( i=0; i<UNIT_COUNT; i++ )); do
  u="${UNITS[$i]}"
  [[ -f "${u}" ]] || continue
  if grep -qx "ProtectSystem=full" "${u}"; then
    ok "${u}：ProtectSystem=full 仍在（沙箱未被整体放开）"
  else
    err "${u}：ProtectSystem=full 不在了 ⇒ 修法是「整体关沙箱」而不是「只放开 env 目录」⇒ 安全面被无声放宽"
  fi
done

# ── 判据 3（负控）：ReadWritePaths 指向别的目录 ⇒ 判据 1 必须翻红 ─────────
#   做法：把模板复制到临时树、把 ReadWritePaths 改成别的目录、
#   用同一套判据重跑 ⇒ 必须判成「不合格」。
#
#   ★ 为什么要单独做这一条而不是只测真实模板 ★
#   ⇒ 只测真实模板只能证明「现在是绿的」，不能证明「门有牙」；
#   ⇒ 而「门没牙」的表现恰恰是**修完还是红的**，此时看不出来。
NEG_TMP="$(mktemp -d)"
trap 'rm -rf "$NEG_TMP"' EXIT
mkdir -p "$NEG_TMP/deploy"
for (( i=0; i<UNIT_COUNT; i++ )); do
  u="${UNITS[$i]}"
  base="$(basename "${u}")"
  # 把 ReadWritePaths 改成**另一个**目录（路径存在但不是 env 落点）。
  sed "s#^ReadWritePaths=.*#ReadWritePaths=/opt/some-other-dir#" "${u}" > "$NEG_TMP/deploy/$base"
  if grep -qx "ReadWritePaths=${REQUIRED_DIR}" "$NEG_TMP/deploy/$base"; then
    err "负控失败：$base 的 ReadWritePaths 改成别的目录后，判据 1 仍判绿 ⇒ 门没有牙"
  else
    ok "负控：$base 的 ReadWritePaths 改成 /opt/some-other-dir 后，判据 1 如期翻红（门有牙）"
  fi
done

# ── 判据 4（负控）：把 ReadWritePaths 整行删掉 ⇒ 判据 1 必须翻红 ─────────
for (( i=0; i<UNIT_COUNT; i++ )); do
  u="${UNITS[$i]}"
  base="$(basename "${u}")"
  grep -v '^ReadWritePaths=' "${u}" > "$NEG_TMP/deploy/$base.del"
  if grep -qx "ReadWritePaths=${REQUIRED_DIR}" "$NEG_TMP/deploy/$base.del"; then
    err "负控失败：$base 删掉 ReadWritePaths 行后，判据 1 仍判绿 ⇒ 门没有牙"
  else
    ok "负控：$base 删掉 ReadWritePaths 行后，判据 1 如期翻红（门有牙）"
  fi
done

echo
echo "── 结果：PASS=${PASS} FAIL=${FAIL}"
if (( FAIL > 0 )); then
  echo "RESULT: FAIL"
  exit 1
fi
echo "RESULT: PASS"
exit 0
