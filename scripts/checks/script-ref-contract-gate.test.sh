#!/usr/bin/env bash
# =====================================================================
# scripts/checks/script-ref-contract-gate.test.sh — G8 契约门的夹具自测（快门）
#
# 对照臂：
#   A 干净引用 → PASS
#   B 断链且未登记 → FAIL 且点名路径
#   C 断链已在白名单（带原因）→ PASS
#   D 陈旧白名单条目（引用已存在）→ FAIL（棘轮）
#   E .json / .sha256 近后缀不误报 → PASS
#   F 注释行里的断链不误报 → PASS
#   G 白名单条目缺原因 → FAIL
#   H 真实仓当前树 → PASS（基线白名单与实况一致）
#   I --root 指向另一棵仓 → 按该仓判定
#   J Makefile.release 断链 → FAIL 且点名（maintain/installer 形态）
#   K Makefile.release 存在 → PASS
#   L *_test.sh 夹具内断链不误报 → PASS
#
# 退出码：0 = 全部对照臂符合预期；1 = 有臂不符合预期；2 = 用法/环境错误。
# =====================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
GATE="$REPO_ROOT/scripts/checks/script-ref-contract-gate.sh"
[ -f "$GATE" ] || { echo "missing $GATE" >&2; exit 2; }

PASS=0
FAIL=0
ok() { PASS=$((PASS + 1)); printf '  ok   - %s\n' "$1"; }
bad() { FAIL=$((FAIL + 1)); printf '  FAIL - %s\n' "$1"; }

WORK="$(mktemp -d "${TMPDIR:-/tmp}/sref-test-XXXXXX")" || exit 2
trap 'cd /; rm -rf "$WORK"' EXIT

mk_fixture() {
  mkdir -p "$1/scripts/checks"
  cp "$GATE" "$1/scripts/checks/script-ref-contract-gate.sh"
}

expect_rc() { # name want_rc got_rc out needle
  local name="$1" want="$2" got="$3" out="$4" needle="$5"
  if [ "$got" != "$want" ]; then
    bad "${name}（期望 rc=${want}，实际 rc=${got}；输出：$(printf '%s' "$out" | tail -3 | tr '\n' ' ')）"
    return
  fi
  if [ -n "$needle" ] && ! printf '%s' "$out" | grep -qF -- "$needle"; then
    bad "${name}（rc 符合但输出缺少 '$needle'）"
    return
  fi
  ok "$name"
}

# ── 臂 A：干净引用 → rc 0 + PASS 行 ──────────────────────────────────
A="$WORK/armA"; mk_fixture "$A"; mkdir -p "$A/scripts"
printf '#!/usr/bin/env bash\nexit 0\n' > "$A/scripts/tool.sh"
printf 'all:\n\t@bash scripts/tool.sh\n' > "$A/Makefile"
out="$(bash "$A/scripts/checks/script-ref-contract-gate.sh" 2>&1)"; rc=$?
expect_rc "臂 A：干净引用通过" 0 "$rc" "$out" "script-ref-contract: PASS"

# ── 臂 B：断链且未登记 → rc 1 + 点名路径 ─────────────────────────────
B="$WORK/armB"; mk_fixture "$B"
printf 'all:\n\t@bash scripts/missing.sh\n' > "$B/Makefile"
out="$(bash "$B/scripts/checks/script-ref-contract-gate.sh" 2>&1)"; rc=$?
expect_rc "臂 B：未登记断链判红并点名" 1 "$rc" "$out" "scripts/missing.sh"

# ── 臂 C：断链已登记白名单（带原因）→ rc 0 ───────────────────────────
C="$WORK/armC"; mk_fixture "$C"
printf 'all:\n\t@bash scripts/missing.sh\n' > "$C/Makefile"
printf 'scripts/missing.sh  # fixture: pending owner decision\n' > "$C/scripts/checks/script-ref-contract.allowlist"
out="$(bash "$C/scripts/checks/script-ref-contract-gate.sh" 2>&1)"; rc=$?
expect_rc "臂 C：白名单内断链通过" 0 "$rc" "$out" "script-ref-contract: PASS"

# ── 臂 D：陈旧白名单条目（引用已存在）→ rc 1 ─────────────────────────
D="$WORK/armD"; mk_fixture "$D"; mkdir -p "$D/scripts"
printf '#!/usr/bin/env bash\nexit 0\n' > "$D/scripts/tool.sh"
printf 'all:\n\t@bash scripts/tool.sh\n' > "$D/Makefile"
printf 'scripts/tool.sh  # stale fixture entry\n' > "$D/scripts/checks/script-ref-contract.allowlist"
out="$(bash "$D/scripts/checks/script-ref-contract-gate.sh" 2>&1)"; rc=$?
expect_rc "臂 D：陈旧白名单条目判红" 1 "$rc" "$out" "stale allowlist entry"

# ── 臂 E：.json / .sha256 近后缀不误报 → rc 0 ────────────────────────
E="$WORK/armE"; mk_fixture "$E"
printf 'all:\n\t@python3 scripts/foo.json\n\t@cat scripts/user/.ssot-manifest.sha256\n' > "$E/Makefile"
out="$(bash "$E/scripts/checks/script-ref-contract-gate.sh" 2>&1)"; rc=$?
expect_rc "臂 E：近后缀不误报" 0 "$rc" "$out" "script-ref-contract: PASS"

# ── 臂 F：注释行里的断链不误报 → rc 0 ───────────────────────────────
F="$WORK/armF"; mk_fixture "$F"
printf '# bash scripts/ghost-comment.sh\nall:\n\t@echo ok # scripts/ghost-inline.sh\n' > "$F/Makefile"
out="$(bash "$F/scripts/checks/script-ref-contract-gate.sh" 2>&1)"; rc=$?
expect_rc "臂 F：注释行不误报" 0 "$rc" "$out" "script-ref-contract: PASS"

# ── 臂 G：白名单条目缺原因 → rc 1 ────────────────────────────────────
G="$WORK/armG"; mk_fixture "$G"
printf 'all:\n\t@bash scripts/missing.sh\n' > "$G/Makefile"
printf 'scripts/missing.sh\n' > "$G/scripts/checks/script-ref-contract.allowlist"
out="$(bash "$G/scripts/checks/script-ref-contract-gate.sh" 2>&1)"; rc=$?
expect_rc "臂 G：白名单缺原因判红" 1 "$rc" "$out" "missing reason"

# ── 臂 H：真实仓当前树 → rc 0（基线白名单与实况一致）───────────────
out="$(bash "$GATE" 2>&1)"; rc=$?
expect_rc "臂 H：真实仓基线一致" 0 "$rc" "$out" "script-ref-contract: PASS"

# ── 臂 I：--root 指向另一棵仓 → 按该仓判定 ───────────────────────────
I="$WORK/armI"; mk_fixture "$I"; mkdir -p "$I/scripts"
printf '#!/usr/bin/env bash\nexit 0\n' > "$I/scripts/tool.sh"
printf 'all:\n\t@bash scripts/tool.sh\n' > "$I/Makefile"
out="$(bash "$GATE" --root "$I" 2>&1)"; rc=$?
expect_rc "臂 I：--root 扫描另一棵树通过" 0 "$rc" "$out" "script-ref-contract: PASS"

# 臂 J：Makefile.release 断链（maintain/installer 形态）→ rc 1 且点名
J="$WORK/armJ"; mk_fixture "$J"
printf 'all:\n\t@$(MAKE) -f Makefile.release build\n' > "$J/Makefile"
out="$(bash "$J/scripts/checks/script-ref-contract-gate.sh" 2>&1)"; rc=$?
expect_rc "臂 J：Makefile.release 断链判红" 1 "$rc" "$out" "Makefile.release"

# 臂 K：Makefile.release 存在 → rc 0
K="$WORK/armK"; mk_fixture "$K"; mkdir -p "$K/scripts"
printf '#!/usr/bin/env bash\nexit 0\n' > "$K/scripts/tool.sh"
printf 'all:\n\t@$(MAKE) -f Makefile.release build\n' > "$K/Makefile"
printf 'build:\n\t@echo ok\n' > "$K/Makefile.release"
out="$(bash "$K/scripts/checks/script-ref-contract-gate.sh" 2>&1)"; rc=$?
expect_rc "臂 K：Makefile.release 存在通过" 0 "$rc" "$out" "script-ref-contract: PASS"

# 臂 L：*_test.sh 夹具内的断链不误报 → rc 0
L="$WORK/armL"; mk_fixture "$L"; mkdir -p "$L/scripts/ci"
printf '#!/usr/bin/env bash\nexit 0\n' > "$L/scripts/tool.sh"
printf 'all:\n\t@bash scripts/tool.sh\n' > "$L/Makefile"
printf '#!/usr/bin/env bash\n# fixture: bash scripts/ghost-fixture.sh\n' > "$L/scripts/ci/check-sample_test.sh"
out="$(bash "$L/scripts/checks/script-ref-contract-gate.sh" 2>&1)"; rc=$?
expect_rc "臂 L：_test.sh 夹具断链不误报" 0 "$rc" "$out" "script-ref-contract: PASS"

if [ "$FAIL" -ne 0 ]; then
  printf 'script-ref-contract-gate.test: FAIL（%d 条不满足）\n' "$FAIL" >&2
  exit 1
fi
printf 'script-ref-contract-gate.test: PASS（%d 条）\n' "$PASS"
exit 0
