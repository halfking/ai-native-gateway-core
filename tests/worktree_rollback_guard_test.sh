#!/usr/bin/env bash
# =====================================================================
# tests/worktree_rollback_guard_test.sh
# —— 「工作树回滚探测门」的行为门（★ 2026-12-27 L509／第 377 轮 ★）
#
# ★★ 为什么要有这道门 ★★
#
#   被验对象＝`scripts/checks/worktree-rollback-guard.sh`
#   （★ 12h 修订审计 F6：本仓曾出现「索引树+工作树整体等于旧提交树」的
#   ★ 回滚形态：54 个文件已暂存、VERSION 从 …-3564 回退到 …-3556 ★）
#
# ★★ 本门守的不变量（★ 机器可判 ★）★★
#   ① 被验脚本存在、★ 可用 `bash` 调用 ★
#   ② **行为臂**（★ 全部在 `mktemp -d` 造的临时仓里跑、★ 不改仓内文件 ★）：
#      · 形态 A【干净仓】⇒ rc=0 ＋ PASS
#      · 形态 B【整树回退到祖先：git read-tree <旧提交>】⇒ rc=1 ＋ 点明旧提交
#      · 形态 B2【部分回退：git checkout <旧提交> -- .】⇒ rc=1 ＋ 点明部分回退
#      · 形态 C【工作树 VERSION 回退（未暂存）】⇒ rc=1
#      · 形态 D【version.json build_seq 回退（未暂存）】⇒ rc=1
#      · 形态 E【普通暂存改动（不改版本、非祖先树）】⇒ rc=0（零误报）
#      · 形态 E2【祖先→HEAD 只新增文件、索引再暂存一个新文件】⇒ rc=0
#        （★ 专钉「部分回退」判据的误报边界：新增路径不构成回退 ★）
#      · 形态 F【版本号前进（暂存 bump）】⇒ rc=0（零误报）
#      · 形态 G【非 git 目录】⇒ rc=2（★ 不能假绿、★ 也不能假红 ★）
#      · 形态 H【索引 VERSION 回退而工作树是新的】⇒ rc=1（★ 索引臂 ★）
#      · 形态 I【工作树版本文件缺失（HEAD 存在）】⇒ rc=1
#   ③ **载体臂**：★ 本门在 Makefile 有非注释行调用方、★ `guards` 与
#      `guards-fast` 两个 target 都含 `guards-worktree-rollback`、
#      ★ `scripts/deploy-pre-gate.sh` 有非注释行调用被验脚本且有非 git
#      显式 SKIP 分支 ★
#   ④ **恒绿护栏**：★ 判据跑起来的条数低于下限 ⇒ 门必须红 ★
#   ⑤ **负控自证**：★ 把被验脚本换成「恒放行」变异体、★ 用【同一组判据】
#      重跑本门 ⇒ ★ 本门必须整体红（★ 且红在形态 B 上 ★）★
#
# ★ 零依赖：纯 bash3.2 + git ⇒ 可进 CI 快门族 ★
# =====================================================================
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT" || exit 2

REL_TARGET="${WORKTREE_ROLLBACK_GUARD_TARGET:-scripts/checks/worktree-rollback-guard.sh}"
case "$REL_TARGET" in
  /*) TARGET="$REL_TARGET" ;;
  *)  TARGET="$ROOT/$REL_TARGET" ;;
esac

PASS=0
FAIL=0
ok()  { echo "  ✓ $1"; PASS=$((PASS + 1)); }
bad() { echo "  ✗ $1"; FAIL=$((FAIL + 1)); }
head_() { echo; echo "── $1 ─────────────────────────────"; }

# ── ① 存在性 ─────────────────────────────────────────────────────────
head_ "① 被验脚本存在且可用 bash 调用"
if [ ! -f "$TARGET" ]; then
  echo "ERROR: 缺 $TARGET" >&2
  exit 2
fi
ok "存在：${REL_TARGET}"

# ── 造临时仓的工具 ────────────────────────────────────────────────────
# 历史形态：commit1（base：f ＋ VERSION/version.json = 100）
#           commit2（HEAD：加 g ＋ VERSION/version.json = 200）
make_repo() {
  local d="$1"
  mkdir -p "$d"
  git init -q "$d/work"
  (
    cd "$d/work" || exit 1
    git config user.email t@t
    git config user.name t
    git config commit.gpgsign false
    printf '2.6.22-aaaa1111-20261220-100\n' > VERSION
    printf '{\n  "version": "2.6.22-aaaa1111-20261220-100",\n  "build_seq": 100\n}\n' > version.json
    echo base > f
    git add VERSION version.json f
    git commit -qm base
    echo b > g
    printf '2.6.22-bbbb2222-20261221-200\n' > VERSION
    printf '{\n  "version": "2.6.22-bbbb2222-20261221-200",\n  "build_seq": 200\n}\n' > version.json
    git add g VERSION version.json
    git commit -qm second
  ) >/dev/null 2>&1
}

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# ── ② 行为臂 ─────────────────────────────────────────────────────────
head_ "② 行为臂：真实形态"

# ── 形态 A：干净仓 ⇒ rc=0 ＋ PASS ────────────────────────────────────
A="$TMP/a"; make_repo "$A"
OUT_A="$(cd "$A/work" && bash "$TARGET" 2>&1)"; RC_A=$?
if [ "${RC_A}" -eq 0 ]; then
  ok "形态 A（干净仓）⇒ rc=0 放行"
else
  bad "形态 A（干净仓）⇒ rc=${RC_A}（应为 0）"; echo "$OUT_A" | sed 's/^/      /'
fi
if [ "$(printf '%s' "$OUT_A" | grep -c "PASS" || true)" -gt 0 ]; then
  ok "形态 A 的输出标了 PASS"
else
  bad "形态 A 的输出没有 PASS 标记"
fi

# ── 形态 B：整树回退到祖先（git read-tree <旧提交>）⇒ rc=1 ──────────
B="$TMP/b"; make_repo "$B"
B_SHA="$(cd "$B/work" && git rev-parse HEAD~1 2>/dev/null)"
( cd "$B/work" && git read-tree "$B_SHA" ) >/dev/null 2>&1
OUT_B="$(cd "$B/work" && bash "$TARGET" 2>&1)"; RC_B=$?
if [ "${RC_B}" -eq 1 ]; then
  ok "形态 B（整树回退到祖先）⇒ rc=1 拦下"
else
  bad "形态 B（整树回退到祖先）⇒ rc=${RC_B}（应为 1）"; echo "$OUT_B" | sed 's/^/      /'
fi
if [ "$(printf '%s' "$OUT_B" | grep -c "整树快照回退" || true)" -gt 0 ]; then
  ok "形态 B 的输出点明了「整树快照回退」"
else
  bad "形态 B 的输出没有点明「整树快照回退」"; echo "$OUT_B" | sed 's/^/      /'
fi
if [ "$(printf '%s' "$OUT_B" | grep -c "${B_SHA:0:7}" || true)" -gt 0 ]; then
  ok "形态 B 的输出带上了旧提交号 ${B_SHA:0:7}"
else
  bad "形态 B 的输出没有带旧提交号 ${B_SHA:0:7}"; echo "$OUT_B" | sed 's/^/      /'
fi

# ── 形态 B2：部分回退（git checkout <旧提交> -- .）⇒ rc=1 ───────────
B2="$TMP/b2"; make_repo "$B2"
B2_SHA="$(cd "$B2/work" && git rev-parse HEAD~1 2>/dev/null)"
( cd "$B2/work" && git checkout -q "$B2_SHA" -- . ) >/dev/null 2>&1
OUT_B2="$(cd "$B2/work" && bash "$TARGET" 2>&1)"; RC_B2=$?
if [ "${RC_B2}" -eq 1 ]; then
  ok "形态 B2（checkout 旧提交 -- . 部分回退）⇒ rc=1 拦下"
else
  bad "形态 B2（部分回退）⇒ rc=${RC_B2}（应为 1）"; echo "$OUT_B2" | sed 's/^/      /'
fi
if [ "$(printf '%s' "$OUT_B2" | grep -c "部分回退" || true)" -gt 0 ]; then
  ok "形态 B2 的输出点明了「部分回退」"
else
  bad "形态 B2 的输出没有点明「部分回退」"; echo "$OUT_B2" | sed 's/^/      /'
fi

# ── 形态 C：工作树 VERSION 回退（未暂存）⇒ rc=1 ─────────────────────
C="$TMP/c"; make_repo "$C"
( cd "$C/work" && printf '2.6.22-aaaa1111-20261220-100\n' > VERSION ) >/dev/null 2>&1
OUT_C="$(cd "$C/work" && bash "$TARGET" 2>&1)"; RC_C=$?
if [ "${RC_C}" -eq 1 ]; then
  ok "形态 C（工作树 VERSION 回退）⇒ rc=1 拦下"
else
  bad "形态 C（工作树 VERSION 回退）⇒ rc=${RC_C}（应为 1）"; echo "$OUT_C" | sed 's/^/      /'
fi
if [ "$(printf '%s' "$OUT_C" | grep -c "版本回退" || true)" -gt 0 ]; then
  ok "形态 C 的输出点明了「版本回退」"
else
  bad "形态 C 的输出没有点明「版本回退」"; echo "$OUT_C" | sed 's/^/      /'
fi

# ── 形态 D：version.json build_seq 回退（未暂存）⇒ rc=1 ─────────────
D="$TMP/d"; make_repo "$D"
(
  cd "$D/work" || exit 1
  printf '{\n  "version": "2.6.22-bbbb2222-20261221-150",\n  "build_seq": 150\n}\n' > version.json
) >/dev/null 2>&1
OUT_D="$(cd "$D/work" && bash "$TARGET" 2>&1)"; RC_D=$?
if [ "${RC_D}" -eq 1 ]; then
  ok "形态 D（version.json build_seq 回退）⇒ rc=1 拦下"
else
  bad "形态 D（version.json 回退）⇒ rc=${RC_D}（应为 1）"; echo "$OUT_D" | sed 's/^/      /'
fi
if [ "$(printf '%s' "$OUT_D" | grep -c "version.json" || true)" -gt 0 ]; then
  ok "形态 D 的输出点明了 version.json"
else
  bad "形态 D 的输出没有点明 version.json"; echo "$OUT_D" | sed 's/^/      /'
fi

# ── 形态 E：普通暂存改动 ⇒ rc=0（零误报）────────────────────────────
E="$TMP/e"; make_repo "$E"
( cd "$E/work" && echo changed > f && echo new > n && git add f n ) >/dev/null 2>&1
OUT_E="$(cd "$E/work" && bash "$TARGET" 2>&1)"; RC_E=$?
if [ "${RC_E}" -eq 0 ]; then
  ok "形态 E（普通暂存改动）⇒ rc=0 放行（零误报）"
else
  bad "形态 E（普通暂存改动）⇒ rc=${RC_E}（应为 0）"; echo "$OUT_E" | sed 's/^/      /'
fi
if [ "$(printf '%s' "$OUT_E" | grep -c "PASS" || true)" -gt 0 ]; then
  ok "形态 E 的输出标了 PASS"
else
  bad "形态 E 的输出没有 PASS 标记"
fi

# ── 形态 E2：祖先→HEAD 只新增文件、索引再暂存一个新文件 ⇒ rc=0 ─────
# ★ 为什么必须钉这一臂：★ 「部分回退」判据要求「索引树相对祖先只有新增路径」
# ⇒ ★ 而「祖先→HEAD 只加过文件 ＋ 现在又暂存一个新文件」恰好也满足该形态
# ⇒ ★ 若判据只查前一半、★ 这一形态就会被**误判成回退** ★ ⇒ ★ 必须再要求
# 「所有已暂存路径在该祖先中**已存在**」才成立 ★（本臂即该边界的零误报钉测）。
E2="$TMP/e2"
mkdir -p "$E2"
git init -q "$E2/work"
(
  cd "$E2/work" || exit 1
  git config user.email t@t
  git config user.name t
  git config commit.gpgsign false
  printf '2.6.22-bbbb2222-20261221-200\n' > VERSION
  printf '{\n  "version": "2.6.22-bbbb2222-20261221-200",\n  "build_seq": 200\n}\n' > version.json
  echo base > f
  git add VERSION version.json f
  git commit -qm base
  echo g > g
  git add g
  git commit -qm add-g
  echo n > n
  git add n
) >/dev/null 2>&1
OUT_E2="$(cd "$E2/work" && bash "$TARGET" 2>&1)"; RC_E2=$?
if [ "${RC_E2}" -eq 0 ]; then
  ok "形态 E2（祖先只增文件＋暂存新文件）⇒ rc=0 放行（零误报）"
else
  bad "形态 E2（祖先只增文件＋暂存新文件）⇒ rc=${RC_E2}（应为 0）"; echo "$OUT_E2" | sed 's/^/      /'
fi
if [ "$(printf '%s' "$OUT_E2" | grep -c "PASS" || true)" -gt 0 ]; then
  ok "形态 E2 的输出标了 PASS"
else
  bad "形态 E2 的输出没有 PASS 标记"
fi

# ── 形态 F：版本号前进（暂存 bump）⇒ rc=0（零误报）──────────────────
F="$TMP/f"; make_repo "$F"
(
  cd "$F/work" || exit 1
  printf '2.6.22-cccc3333-20261222-201\n' > VERSION
  printf '{\n  "version": "2.6.22-cccc3333-20261222-201",\n  "build_seq": 201\n}\n' > version.json
  echo x >> f
  git add VERSION version.json f
) >/dev/null 2>&1
OUT_F="$(cd "$F/work" && bash "$TARGET" 2>&1)"; RC_F=$?
if [ "${RC_F}" -eq 0 ]; then
  ok "形态 F（版本号前进 ＋ 暂存改动）⇒ rc=0 放行（零误报）"
else
  bad "形态 F（版本号前进）⇒ rc=${RC_F}（应为 0）"; echo "$OUT_F" | sed 's/^/      /'
fi

# ── 形态 G：非 git 目录 ⇒ rc=2 ────────────────────────────────────────
G="$TMP/g"; mkdir -p "$G"
if (cd "$G" && git rev-parse --is-inside-work-tree >/dev/null 2>&1); then
  bad "形态 G 夹具不成立：临时目录落在 git 仓内 ⇒ 本臂测不到东西"
else
  OUT_G="$(cd "$G" && bash "$TARGET" 2>&1)"; RC_G=$?
  if [ "${RC_G}" -eq 2 ]; then
    ok "形态 G（非 git 目录）⇒ rc=2（★ 不假绿、不假红 ★）"
  else
    bad "形态 G（非 git 目录）⇒ rc=${RC_G}（应为 2）"; echo "$OUT_G" | sed 's/^/      /'
  fi
fi

# ── 形态 H：索引 VERSION 回退而工作树是新的 ⇒ rc=1（索引臂）────────
H="$TMP/h"; make_repo "$H"
(
  cd "$H/work" || exit 1
  git checkout -q HEAD~1 -- VERSION
  printf '2.6.22-bbbb2222-20261221-200\n' > VERSION
) >/dev/null 2>&1
OUT_H="$(cd "$H/work" && bash "$TARGET" 2>&1)"; RC_H=$?
if [ "${RC_H}" -eq 1 ]; then
  ok "形态 H（索引 VERSION 回退、工作树新）⇒ rc=1 拦下"
else
  bad "形态 H（索引 VERSION 回退）⇒ rc=${RC_H}（应为 1）"; echo "$OUT_H" | sed 's/^/      /'
fi
if [ "$(printf '%s' "$OUT_H" | grep -c "（索引）" || true)" -gt 0 ]; then
  ok "形态 H 的输出点明了「（索引）」"
else
  bad "形态 H 的输出没有点明「（索引）」"; echo "$OUT_H" | sed 's/^/      /'
fi

# ── 形态 I：工作树版本文件缺失（HEAD 存在）⇒ rc=1 ───────────────────
I="$TMP/i"; make_repo "$I"
( cd "$I/work" && rm -f VERSION ) >/dev/null 2>&1
OUT_I="$(cd "$I/work" && bash "$TARGET" 2>&1)"; RC_I=$?
if [ "${RC_I}" -eq 1 ]; then
  ok "形态 I（工作树版本文件缺失）⇒ rc=1 拦下"
else
  bad "形态 I（工作树版本文件缺失）⇒ rc=${RC_I}（应为 1）"; echo "$OUT_I" | sed 's/^/      /'
fi
if [ "$(printf '%s' "$OUT_I" | grep -c "版本文件缺失" || true)" -gt 0 ]; then
  ok "形态 I 的输出点明了「版本文件缺失」"
else
  bad "形态 I 的输出没有点明「版本文件缺失」"; echo "$OUT_I" | sed 's/^/      /'
fi

# ── ③ 载体臂 ─────────────────────────────────────────────────────────
head_ "③ 载体臂：真载体里有非注释行调用方"

if [ "$(grep -vE '^[[:space:]]*#' Makefile 2>/dev/null | grep -c 'worktree_rollback_guard_test.sh' || true)" -gt 0 ]; then
  ok "Makefile 有非注释行调用本测试脚本"
else
  bad "★ Makefile 里没有非注释行调用 worktree_rollback_guard_test.sh ⇒ 本门没有载体 ★"
fi

if [ "$(grep -vE '^[[:space:]]*#' Makefile 2>/dev/null | grep -E '^guards-fast:' | grep -c 'guards-worktree-rollback' || true)" -gt 0 ]; then
  ok "Makefile 的 guards-fast 含 guards-worktree-rollback"
else
  bad "★ Makefile 的 guards-fast 不含 guards-worktree-rollback ⇒ CI 快门族跑不到 ★"
fi

if [ "$(grep -vE '^[[:space:]]*#' Makefile 2>/dev/null | grep -E '^guards:' | grep -c 'guards-worktree-rollback' || true)" -gt 0 ]; then
  ok "Makefile 的 guards 含 guards-worktree-rollback"
else
  bad "★ Makefile 的 guards 不含 guards-worktree-rollback ★"
fi

PRE_GATE="$ROOT/scripts/deploy-pre-gate.sh"
if [ -f "$PRE_GATE" ]; then
  if [ "$(grep -vE '^[[:space:]]*#' "$PRE_GATE" 2>/dev/null | grep -c 'worktree-rollback-guard.sh' || true)" -gt 0 ]; then
    ok "deploy-pre-gate.sh 有非注释行调用被验脚本"
  else
    bad "★ deploy-pre-gate.sh 里没有非注释行调用 worktree-rollback-guard.sh ★"
  fi
  if [ "$(grep -vE '^[[:space:]]*#' "$PRE_GATE" 2>/dev/null | grep -c 'is-inside-work-tree' || true)" -gt 0 ]; then
    ok "deploy-pre-gate.sh 有非 git 工作树的显式 SKIP 分支"
  else
    bad "★ deploy-pre-gate.sh 缺非 git 工作树的显式 SKIP 分支（部署机仅产物时不应恒红）★"
  fi
else
  bad "缺 $PRE_GATE"
fi

# ── ④ 恒绿护栏 ───────────────────────────────────────────────────────
head_ "④ 恒绿护栏：判据必须真的跑起来"
if [ "${PASS}" -ge 20 ]; then
  ok "本门已执行 ${PASS} 条判据（⇒ 量具有牙）"
else
  bad "本门只执行了 ${PASS} 条判据（< 20）⇒ ★ 量具可能失效 ★"
fi

# ── ⑤ 负控自证 ───────────────────────────────────────────────────────
head_ "⑤ 负控自证：换成「恒放行」变异体 ⇒ 本门必须整体红"
if [ -n "${WORKTREE_ROLLBACK_GUARD_TARGET:-}" ]; then
  ok "负控递归层（★ 本层跳过负控臂 ★）"
else
  MUT="$TMP/mutant.sh"
  {
    echo '#!/usr/bin/env bash'
    echo 'echo "worktree-rollback-guard: PASS"'
    echo 'exit 0'
  } > "$MUT"
  chmod +x "$MUT"
  ( cd "$ROOT" && WORKTREE_ROLLBACK_GUARD_TARGET="$MUT" bash "$ROOT/tests/worktree_rollback_guard_test.sh" ) >"$TMP/mut.log" 2>&1
  MUT_RC=$?
  if [ "${MUT_RC}" -ne 0 ]; then
    ok "变异体下本门整体红（rc=${MUT_RC}）⇒ ★ 本门对无牙守卫有反应 ★"
  else
    bad "★ 变异体下本门仍然全绿（rc=0）⇒ ★ ★ 本门【对无牙守卫没反应】★"
  fi
  if [ "$(grep -c "形态 B" "$TMP/mut.log" 2>/dev/null || true)" -gt 0 ]; then
    ok "负控确实红在「形态 B」上（★ 不是别处误红 ★）"
  else
    bad "负控的失败日志里没有「形态 B」⇒ ★ 红在别处 ⇒ 判据归属不明"
  fi
fi

# ── 汇总 ─────────────────────────────────────────────────────────────
echo
echo "════ worktree_rollback_guard_test ════"
echo "PASS=$PASS FAIL=$FAIL"
[ "$FAIL" -eq 0 ] || exit 1
exit 0
