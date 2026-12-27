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
#      · ③-b **--via 端到端夹具**（★ 2026-12-27 L522／第 390 轮 ★）：
#        假 ssh（PATH 注入，不联网）在临时「远端目录」里真执行 `bash -s -- <模式标志>`
#        ⇒ ① 无模式标志（只记录不执行）⇒ 命令串是 `bash -s --`、不含 `''` 空参数；
#        ② 干净 git 远端 ＋ `--maestro-only` ⇒ rc=0 ＋ G0 通过 ＋ 远端模式确为
#        maestro-only ＋ ssh 日志只含 `bash -s -- --maestro-only`、**不含 `--via` 自身**
#        （旧写法把 `--via HOST` 也转发 ⇒ 远端再进 --via 分支 ⇒ `bash -s` 下
#        `< "$0"` 读不到脚本必红）；③ 回滚远端 ⇒ rc=1 拦下；④ 非 git 远端 ⇒
#        G0 显式 SKIP、rc=0（本地 cwd 是 git 仓 ⇒ 证明真在远端跑）。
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

# ── ③-b --via 端到端夹具 ─────────────────────────────────────────────
head_ "③-b --via 端到端夹具：只转发模式标志、不转发 --via 自身、空参数不发空串"

if [ ! -f "$PRE_GATE" ]; then
  bad "缺 ${PRE_GATE}（③-b --via 夹具无法执行）"
else
  VIA_BIN="$TMP/via-bin"
  VIA_STUB="$TMP/via-stub"
  mkdir -p "$VIA_BIN" "$VIA_STUB"

  # 假 ssh（PATH 注入，绝不联网）：
  #   ① 把调用记录成「host<TAB>命令串」到 $FAKE_SSH_LOG；
  #   ② 递归深度护栏：≥4 ⇒ exit 95（--via 被转发给远端时会自己调自己）；
  #   ③ FAKE_SSH_NOOP=1 ⇒ 只记录不执行（用于无需真跑的「无模式标志」臂）；
  #   ④ 否则 cd 到 $FAKE_SSH_CWD 后 `exec bash -c "$cmd"`（stdin 由调用方
  #      `< "$0"` 重定向成脚本内容 ⇒ `bash -s` 能读到脚本）。
  cat > "$VIA_BIN/ssh" <<'FAKESSH'
#!/usr/bin/env bash
host="${1:-}"
cmd="${2:-}"
printf '%s\t%s\n' "$host" "$cmd" >> "${FAKE_SSH_LOG:?}"
depth=$(( ${FAKE_SSH_DEPTH:-0} + 1 ))
if [ "$depth" -ge 4 ]; then
  echo "fake-ssh: 递归深度 ≥ 4（--via 被转发给了远端？）" >&2
  exit 95
fi
export FAKE_SSH_DEPTH="$depth"
if [ "${FAKE_SSH_NOOP:-0}" = "1" ]; then
  exit 0
fi
cd "${FAKE_SSH_CWD:?}" || exit 96
exec bash -c "$cmd"
FAKESSH
  chmod +x "$VIA_BIN/ssh"

  # maestro 桩：满足 `command -v maestro`（run_maestro 不因缺命令早退）。
  printf '#!/usr/bin/env bash\nexit 0\n' > "$VIA_STUB/maestro"
  chmod +x "$VIA_STUB/maestro"

  # 造「远端机目录」$1（kind: clean / rollback / non-git）⇒ 输出可 cd 的目录路径。
  make_via_remote() {
    local d="$1" kind="$2"
    if [ "$kind" = "non-git" ]; then
      mkdir -p "$d"
    else
      make_repo "$d"
      d="$d/work"
    fi
    mkdir -p "$d/scripts/checks" "$d/maestro/flows"
    if [ "$kind" != "non-git" ]; then
      cp "$ROOT/scripts/checks/worktree-rollback-guard.sh" "$d/scripts/checks/worktree-rollback-guard.sh"
    fi
    printf '#!/usr/bin/env bash\nexit 0\n' > "$d/scripts/checks/maestro-readme-route-stats-gate.sh"
    printf '#!/usr/bin/env bash\nexit 0\n' > "$d/maestro/run-local.sh"
    printf 'appId: via-fixture\n---\n- launchApp\n' > "$d/maestro/flows/01-via-fixture.yaml"
    if [ "$kind" = "rollback" ]; then
      ( cd "$d" && git read-tree HEAD~1 ) >/dev/null 2>&1
    fi
    printf '%s\n' "$d"
  }

  # 跑一次 --via（$1=远端目录 $2=ssh 日志 $3=NOOP，其余为 deploy-pre-gate 参数）。
  run_via_gate() {
    local cwd="$1" log="$2" noop="$3"; shift 3
    : > "$log"
    ( cd "$ROOT" && env PATH="$VIA_BIN:$VIA_STUB:$PATH" \
        FAKE_SSH_LOG="$log" FAKE_SSH_CWD="$cwd" FAKE_SSH_NOOP="$noop" \
        GATE_MAESTRO_FLOWS=01 GATE_MAESTRO_TIMEOUT=10 ADMIN_PASSWORD=fixture \
        bash "$PRE_GATE" "$@" 2>&1 )
  }

  # ── V0：无模式标志 ＋ 只记录不执行 ⇒ 命令串是 `bash -s --`、不含 '' 空参数 ──
  V0_LOG="$TMP/via-v0.log"
  OUT_V0="$(run_via_gate "$TMP/via-v0-remote" "$V0_LOG" 1 --via fakehost)"; RC_V0=$?
  V0_CMD="$(head -n 1 "$V0_LOG" 2>/dev/null | cut -f2-)"
  if [ "${RC_V0}" -eq 0 ]; then
    ok "V0（--via 无模式标志）⇒ rc=0 转发成功"
  else
    bad "V0（--via 无模式标志）⇒ rc=${RC_V0}（应为 0）"; echo "$OUT_V0" | sed 's/^/      /'
  fi
  if [ "$(wc -l < "$V0_LOG" 2>/dev/null | tr -d ' ')" = "1" ]; then
    ok "V0 只发生 1 次 ssh 调用（无递归）"
  else
    bad "V0 ssh 调用次数不是 1（日志：$(head -3 "$V0_LOG" 2>/dev/null)）"
  fi
  if [ "$(grep -Fc -- "bash -s --" "$V0_LOG" 2>/dev/null || true)" -ge 1 ] \
    && [ "$(grep -Fc -- "''" "$V0_LOG" 2>/dev/null || true)" -eq 0 ] \
    && [ "$(grep -Fc -- "--via" "$V0_LOG" 2>/dev/null || true)" -eq 0 ]; then
    ok "V0 命令串是「bash -s --」（无 '' 空参数、无 --via 自身）：[$V0_CMD]"
  else
    bad "V0 命令串不合规（应含 bash -s --、不含 '' 与 --via）：[$V0_CMD]"
  fi

  # ── V0b/V0c：另外两种转发形态（只记录不执行）──
  V0B_LOG="$TMP/via-v0b.log"
  OUT_V0B="$(run_via_gate "$TMP/via-v0b-remote" "$V0B_LOG" 1 --via fakehost --skip-maestro)"; RC_V0B=$?
  if [ "${RC_V0B}" -eq 0 ] \
    && [ "$(grep -Fc -- "bash -s -- --skip-maestro" "$V0B_LOG" 2>/dev/null || true)" -ge 1 ] \
    && [ "$(grep -Fc -- "--via" "$V0B_LOG" 2>/dev/null || true)" -eq 0 ]; then
    ok "V0b（--via ＋ --skip-maestro）⇒ 命令串含 --skip-maestro、不含 --via 自身"
  else
    bad "V0b 命令串不对（rc=${RC_V0B}）：$(head -3 "$V0B_LOG" 2>/dev/null)"; echo "$OUT_V0B" | sed 's/^/      /'
  fi
  V0C_LOG="$TMP/via-v0c.log"
  OUT_V0C="$(run_via_gate "$TMP/via-v0c-remote" "$V0C_LOG" 1 --via fakehost -- --maestro-only)"; RC_V0C=$?
  if [ "${RC_V0C}" -eq 0 ] \
    && [ "$(grep -Fc -- "bash -s -- --maestro-only" "$V0C_LOG" 2>/dev/null || true)" -ge 1 ] \
    && [ "$(grep -Fc -- "--via" "$V0C_LOG" 2>/dev/null || true)" -eq 0 ]; then
    ok "V0c（--via ＋ -- 之后的参数）⇒ 只转发 -- 之后的 --maestro-only、不含 --via 自身"
  else
    bad "V0c 命令串不对（rc=${RC_V0C}）：$(head -3 "$V0C_LOG" 2>/dev/null)"; echo "$OUT_V0C" | sed 's/^/      /'
  fi

  # ── V1：干净 git 远端 ＋ --maestro-only ⇒ rc=0，G0 通过，远端确为 maestro-only ──
  V1_REMOTE="$(make_via_remote "$TMP/via-clean" clean)"
  V1_LOG="$TMP/via-v1.log"
  OUT_V1="$(run_via_gate "$V1_REMOTE" "$V1_LOG" 0 --via fakehost --maestro-only)"; RC_V1=$?
  if [ "${RC_V1}" -eq 0 ]; then
    ok "V1（--via 干净 git 远端 ＋ --maestro-only）⇒ rc=0"
  else
    bad "V1（--via 干净 git 远端）⇒ rc=${RC_V1}（应为 0）"; echo "$OUT_V1" | sed 's/^/      /'
  fi
  if [ "$(printf '%s' "$OUT_V1" | grep -c "G0: 工作树回滚探测通过" || true)" -gt 0 ]; then
    ok "V1 远端 G0 真跑了并输出「工作树回滚探测通过」"
  else
    bad "V1 输出缺「G0: 工作树回滚探测通过」"; echo "$OUT_V1" | sed 's/^/      /'
  fi
  if [ "$(printf '%s' "$OUT_V1" | grep -c "模式：maestro-only" || true)" -gt 0 ]; then
    ok "V1 远端模式是 maestro-only（模式标志真的转发到了远端）"
  else
    bad "V1 远端模式不是 maestro-only（--maestro-only 被丢弃？）"; echo "$OUT_V1" | sed 's/^/      /'
  fi
  if [ "$(grep -Fc -- "--maestro-only" "$V1_LOG" 2>/dev/null || true)" -ge 1 ] \
    && [ "$(grep -Fc -- "--via" "$V1_LOG" 2>/dev/null || true)" -eq 0 ]; then
    ok "V1 ssh 命令串含 --maestro-only 且不含 --via 自身（只 1 跳）"
  else
    bad "V1 ssh 命令串不对：$(head -3 "$V1_LOG" 2>/dev/null)"
  fi
  if [ "$(grep -Fc -- "fakehost" "$V1_LOG" 2>/dev/null || true)" -ge 1 ]; then
    ok "V1 ssh 目标是 fakehost"
  else
    bad "V1 ssh 目标不是 fakehost"
  fi

  # ── V2：回滚远端（整树 read-tree 旧提交）＋ --maestro-only ⇒ rc=1 拦下 ──
  V2_REMOTE="$(make_via_remote "$TMP/via-rollback" rollback)"
  V2_LOG="$TMP/via-v2.log"
  OUT_V2="$(run_via_gate "$V2_REMOTE" "$V2_LOG" 0 --via fakehost --maestro-only)"; RC_V2=$?
  if [ "${RC_V2}" -eq 1 ]; then
    ok "V2（--via 回滚远端）⇒ rc=1 拦下"
  else
    bad "V2（--via 回滚远端）⇒ rc=${RC_V2}（应为 1）"; echo "$OUT_V2" | sed 's/^/      /'
  fi
  if [ "$(printf '%s' "$OUT_V2" | grep -c "检测到工作树回滚或版本回退" || true)" -gt 0 ]; then
    ok "V2 输出点明了「检测到工作树回滚或版本回退」"
  else
    bad "V2 输出没有点明回滚"; echo "$OUT_V2" | sed 's/^/      /'
  fi
  if [ "$(grep -Fc -- "--via" "$V2_LOG" 2>/dev/null || true)" -eq 0 ]; then
    ok "V2 ssh 命令串不含 --via 自身"
  else
    bad "V2 ssh 命令串夹带了 --via 自身：$(head -3 "$V2_LOG" 2>/dev/null)"
  fi

  # ── V3：非 git 远端（无 guard 文件）⇒ G0 显式 SKIP、rc=0（★ 证明真在远端跑 ★）──
  V3_REMOTE="$(make_via_remote "$TMP/via-nongit" non-git)"
  if git -C "$V3_REMOTE" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    bad "夹具前提不成立：V3 远端目录落在 git 仓内（${V3_REMOTE}）"
  else
    ok "夹具前提：V3 远端目录确实不是 git 工作树（而本地 cwd 是 git 仓）"
  fi
  V3_LOG="$TMP/via-v3.log"
  OUT_V3="$(run_via_gate "$V3_REMOTE" "$V3_LOG" 0 --via fakehost --maestro-only)"; RC_V3=$?
  if [ "${RC_V3}" -eq 0 ]; then
    ok "V3（--via 非 git 远端）⇒ rc=0"
  else
    bad "V3（--via 非 git 远端）⇒ rc=${RC_V3}（应为 0）"; echo "$OUT_V3" | sed 's/^/      /'
  fi
  if [ "$(printf '%s' "$OUT_V3" | grep -c "跳过工作树回滚探测" || true)" -gt 0 ] \
    && [ "$(printf '%s' "$OUT_V3" | grep -c "找不到工作树回滚探测门" || true)" -eq 0 ] \
    && [ "$(printf '%s' "$OUT_V3" | grep -c "G0: 工作树回滚探测通过" || true)" -eq 0 ]; then
    ok "V3 走了非 git 显式 SKIP 分支（不是「找不到门」、也不是本地假绿）"
  else
    bad "V3 没有走非 git 显式 SKIP 分支"; echo "$OUT_V3" | sed 's/^/      /'
  fi
  if [ "$(grep -Fc -- "--via" "$V3_LOG" 2>/dev/null || true)" -eq 0 ]; then
    ok "V3 ssh 命令串不含 --via 自身"
  else
    bad "V3 ssh 命令串夹带了 --via 自身：$(head -3 "$V3_LOG" 2>/dev/null)"
  fi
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
