#!/usr/bin/env bash
# =====================================================================
# tests/archive_tool_ci_wiring_test.sh — 「归档工具自测门在 CI 上真跑」门
#
# ★ 2026-12-01 L271 轮新增。
#
# # 这道门补的是哪块缺口（★ 实测出来的 ★）
#
# 本仓的门接入 CI 的路径是：`.workflow/*.yml` 里某个 step 跑 `make guards-fast`
# ⇒ `guards-fast` 的**依赖链**里列出各道门 ⇒ 门才会被跑到。
#
# ★ 而 `tests/gate_scripts_caller_registry_test.sh` 判的是「**这个门脚本有没有非注释的
#   调用方**」⇒ ★ ⇒ ★ **只要 Makefile 里任意一行提到它就算有调用方** ⇒ ★ ⇒ ★ ★ ★
#   **「有调用方」≠「在 CI 上跑」** ★★★
#
# ⇒ 例：把 `guards-archive-tool` 从 `guards-fast` 的**依赖链**里摘掉、而**保留** target
#   本身 ⇒ ⇒ ★ 登记册门**照样绿**（★ Makefile 里还有那行 ★）⇒ ⇒ ★ 而 CI 上**已经不再跑**
#   ⇒ ⇒ ★ ⇒ ★ **这就是 L199 轮那条教训的同款**（★ 「★ 新加的步永远轮不到跑 ★」★）★★
#
# ★ ⇒ 本门把「**这条门在 CI 上真跑**」变成**可执行判定**：
#
#	C1 ★ 载体上确实有 step 跑 `make guards-fast`（★ 非注释行 ★）
#	C2 ★ `Makefile` 的 `guards-fast:` **依赖链**里确实列着 `guards-archive-tool`
#	C3 ★ `guards-archive-tool:` 的 recipe 里确实跑着
#	     `scripts/tools/archive_block.py selftest`（★ 门 ＝ 跑它的 selftest ★）
#	C3' ★ ★ **同一条 recipe 里还跑着本门自己** ★ ⇒ ★ ⇒ ★ **于是「工具的 selftest 在 CI 上跑」
#	      与「★ 本门自己在 CI 上跑 ★」互相担保** ⇒ ★ ⇒ ★ **任一处被摘 ⇒ ★ 本门当场红** ★★★
#	C4 ★ 量具自检：★ 归档工具与它的 selftest 入口都在
#	C5 ★ ★ 「归档车道可用性门」**也在**这条 recipe 里（★ L273 轮新增 ★）
#	    ⇒ ★ 否则那道门**在 CI 上永远轮不到跑**（★ 正是本门自己判的那个病 ★）★★
#	C6 ★ ★ 「段头形态归属门」**也在**这条 recipe 里（★ L287 轮新增 ★）
#	    ⇒ ★ 同理 ★ ⇒ ★ 那道门**也在**载体链路上 ★★
#
# # 为什么值得单独做一道门（★ 与既有判据的关系 ★）
#
#	`tests/gate_scripts_caller_registry_test.sh`：管「**有没有调用方**」
#	  ⇒ ★ 它**分不清**调用方在 Makefile 的**哪个 target** 里 ★
#	`scripts/ursmcheck/ci_carrier_truth_test.go` C3：管「**有没有 step 调门禁入口**」
#	  ⇒ ★ 它管的是 `make guards` 这个**入口**、★ 不逐个门 ★
#	本门：管「**这一条门**在 CI 上真跑」⇒ ★ ⇒ ★ **前两者互补、★ 本门补中间那一格** ★
#	  ⇒ ★ 仓内**已有先例**：★ `tests/ci_carrier_ir_conversion_wiring_test.sh`（★ IR 转换层门 ★）
#
# ★ 与本门配套的其它闭环件（★ L271 轮一起做的 ★）：
#	· `Makefile` 的 `guards-archive-tool`（★ 门 ＝ 跑 selftest ★）
#	· `tests/gate_scripts_caller_registry_test.sh` 扫描面扩到 `scripts/tools/*.py`
#	  （★ 否则归档工具**不在扫描面** ⇒ ★ 「接线被摘」时**没人会发现** ★）
#
# ★ 诚实边界：★ **「扫描面的构成」这一步没有任何门在看**（★ 撤掉扩面 ⇒ ★ 登记册门照绿 ★）
#   ⇒ ★ ★ 登记为待裁决 ★ ⇒ ★ ★ 本门只管「**这一条门**」的在载体链路上 ★★
# =====================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

PASS=0
FAIL=0
ok() { PASS=$((PASS + 1)); printf 'PASS: %s\n' "$*"; }
bad() { printf 'FAIL: %s\n' "$*" >&2; FAIL=$((FAIL + 1)); }

MAKEFILE="Makefile"
TOOL_REL="scripts/tools/archive_block.py"
TARGET="guards-archive-tool"

# ── C1：载体上确实有 step 跑 `make guards-fast`（★ 非注释行 ★）────────
C1_FOUND=0
for wf in .workflow/*.yml .github/workflows/*.yml; do
  [[ -f "$wf" ]] || continue
  # ★ 剥离注释行（★ 首个非空白字符是 # 的行不算 ★）★
  if grep -vE '^[[:space:]]*#' "$wf" \
      | grep -qE '^[[:space:]]*make[[:space:]]+guards-fast([[:space:]]|$)'; then
    C1_FOUND=1
    ok "C1：★ 载体 $wf 里有**非注释行**的 make guards-fast ★"
    break
  fi
done
[[ "$C1_FOUND" -eq 1 ]] || bad "C1：★ 载体里**没有**任何非注释行调 make guards-fast ⇒ ★ 整个快门族在 CI 上是空转的 ★"

# ── C2：guards-fast 的依赖链里列着这条门 ──────────────────────────
# ★ 口径：★ 取 Makefile 里 guards-fast 那一行的非注释部分（★ 依赖链是单行的 ★）★
FAST_LINE="$(grep -E '^guards-fast:' "$MAKEFILE" | head -1)"
if [[ -z "$FAST_LINE" ]]; then
  bad "C2：★ Makefile 里**找不到** guards-fast: 行 ⇒ ★ 量具失效（★ 不是判红、★ 是没读到 ★）"
else
  FAST_DEPS="${FAST_LINE#guards-fast:}"
  FAST_DEPS="${FAST_DEPS%%#*}"     # ★ 剥掉行尾注释 ★
  if printf '%s' "$FAST_DEPS" | grep -qE "(^|[[:space:]])${TARGET}([[:space:]]|$)"; then
    ok "C2：★ guards-fast 的依赖链里**确实列着** $TARGET ★"
  else
    bad "C2：★ guards-fast 的依赖链里**没有** $TARGET ⇒ ★ ★ 这条门在 CI 上**不会被跑到** ★"
  fi
fi

# ── C3／C3'：该 target 的 recipe 里跑着 selftest **和** 本门自己 ────
# ★ 口径：★ 从 Makefile 里取该 target 起到**下一个 target 声明**之间的 recipe 行 ★
# ★ ⇒ ★ 只取**非注释行**（★ 注释里写不算 ★）★ ★ 沿 ci_carrier_truth_test.go C3 同口径 ★
RECIPE="$(awk -v t="$TARGET:" '
  $0 ~ "^"t { inside=1; next }
  inside && /^[A-Za-z0-9_.-]+:/ { inside=0 }
  inside && $0 !~ /^[[:space:]]*#/ { print }
' "$MAKEFILE")"
if [[ -z "$RECIPE" ]]; then
  bad "C3：★ Makefile 里**读不到** $TARGET 的 recipe ⇒ ★ 量具失效 ★"
elif printf '%s' "$RECIPE" | grep -q "archive_block\.py selftest"; then
  ok "C3：★ $TARGET 的 recipe 里**确实跑着** \`archive_block.py selftest\` ★"
else
  bad "C3：★ $TARGET 的 recipe 里**没有**跑 \`archive_block.py selftest\` ⇒ ★ ★ 门与被验对象脱钩了 ★"
fi

# ★ C3'：★ 这道门**自己**也在载体链路上（★ 自证的最后一环 ★）★★
if printf '%s' "$RECIPE" | grep -q "archive_tool_ci_wiring_test\.sh"; then
  ok "C3'：★ $TARGET 的 recipe 里**同时跑着** 本门 ⇒ ★ ⇒ ★ **本门自己在载体链路上** ★"
else
  bad "C3'：★ $TARGET 的 recipe 里**没有**跑本门 ⇒ ★ ⇒ ★ ★ 本门在 CI 上**跑不到** ⇒ ★ ⇒ ★ 它自己的牙齿是哑的 ★"
fi

# ── C4：量具自检（★ 三条判据都得读得到东西 ★）─────────────────────────
if [[ ! -f "$TOOL_REL" ]]; then
  bad "C4：★ 归档工具 $TOOL_REL **不存在** ⇒ ★ 门跑的是一个**空的东西** ★"
elif ! grep -q 'def selftest' "$TOOL_REL"; then
  bad "C4：★ $TOOL_REL 里**没有** selftest ⇒ ★ 门跑的那个入口**不存在** ★"
else
  ok "C4：★ 量具自检：★ 归档工具与它的 selftest 入口**都在** ★"
fi

# ── C5：★ 「归档车道可用性门」**也在**这条 recipe 里（★ L273 轮新增 ★）──
# ★ ⇒ ★ 否则那道门**在 CI 上永远轮不到跑**（★ 沿本门自己判的 C2 那个病 ★）★★
if [[ -z "$RECIPE" ]]; then
  bad "C5：★ Makefile 里**读不到** $TARGET 的 recipe ⇒ ★ 量具失效 ★"
elif printf '%s' "$RECIPE" | grep -q "archive_tool_liveness_test\.sh"; then
  ok "C5：★ $TARGET 的 recipe 里**确实跑着** 归档车道可用性门 ★"
else
  bad "C5：★ $TARGET 的 recipe 里**没有**跑 归档车道可用性门 ⇒ ★ ⇒ ★ 那道门在 CI 上**永远轮不到跑** ★"
fi

# ── C6：★ 「段头形态归属门」**也在**这条 recipe 里（★ L287 轮新增 ★）──
# ★ ⇒ ★ 否则那道门**在 CI 上永远轮不到跑**（★ 沿本门自己判的 C2 那个病 ★）★★
if [[ -z "$RECIPE" ]]; then
  bad "C6：★ Makefile 里**读不到** $TARGET 的 recipe ⇒ ★ 量具失效 ★"
elif printf '%s' "$RECIPE" | grep -q "archive_tool_forms_test\.sh"; then
  ok "C6：★ $TARGET 的 recipe 里**确实跑着** 段头形态归属门 ★"
else
  bad "C6：★ $TARGET 的 recipe 里**没有**跑 段头形态归属门 ⇒ ⇒ ★ 那道门在 CI 上**永远轮不到跑** ★"
fi

printf '\n★ 归档工具 CI 接线门：PASS=%d FAIL=%d\n' "$PASS" "$FAIL"
[[ "$FAIL" -eq 0 ]] || exit 1
exit 0
