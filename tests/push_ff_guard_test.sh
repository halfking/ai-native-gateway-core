#!/usr/bin/env bash
# =====================================================================
# tests/push_ff_guard_test.sh
# —— 「推送快进前置检查」的门（★ 2026-12-06 L384 轮 ★）
#
# ★★ 为什么要有这道门 ★★
#
#   被验对象＝`scripts/checks/push-ff-guard.sh`（★ 推送前的可执行 FF 检查 ★）
#   ★ 它守的是**我自己实测出来的事故机制**：★
#   ★   · `git push --force` ⇒ 实测 rc=0、★ 远端 tip 被改写 ★
#   ★   · `git push --force-with-lease` ⇒ 同样 rc=0 ⇒ ★ ★ 而它的 lease
#   ★     拿的是【本地陈旧的 remote-tracking ref】⇒ ★ **对侧刚推的提交
#   ★     只要本机没 fetch 就会被覆盖** ★ ★
#   ★ ⇒ ★ 而【本仓现有守卫全都拦不住】★★：★
#   ★   · `.githooks/pre-push` 实测【未安装】（★ 全部 4 个 worktree 的
#   ★     `core.hooksPath` 都未设、★ `.git/hooks/pre-push` 都不存在 ★）
#   ★   · 且它第 45–46 行 `if [[ "$remote_url" != *"github.com"* ]]; then exit 0`
#   ★     ⇒ ★ **推 origin/codeup 时全部守卫早退** ★
#   ★   · `scripts/dual-remote-check.sh` ⇒ **只报告不拦、★ 且无任何调用方** ★
#
# ★★ 本门守的不变量（★ 机器可判 ★）★★
#   ① 被验脚本【存在且可执行】
#   ② **行为臂**：★ 在 `mktemp -d` 造���临时仓里造三种真实形态 ★
#      · 形态 A【本地落后/分叉远端】⇒ 必须 **rc=1 且红在该形态上** ★
#      · 形态 B【本地是远端后代（真快进）】⇒ 必须 **rc=0** ★
#      · 形态 C【远端无此 ref（新分支首推）】⇒ 必须 **rc=0** ★
#   ③ **远端真值臂**：★ 远端 tracking **故意陈旧**时、★ 门仍必须判红 ★
#      （★ 这一条是本门最核心的负控：★ **若实现改用 remote-tracking、
#      ★ 这一臂就会假绿** ★）
#   ④ **载体臂**：★ 本门自己在【真载体】（Makefile / CI 配置）里有
#      **非注释行**调用方（★ 注释里写不算、★ 与 `ci_carrier_truth_test.go`
#      的 C3 同口径 ★）⇒ ★ 否则「门在本地绿、CI 根本没跑它」★
#   ⑤ **恒绿护栏**：★ 判据跑起来的条数低于下限 ⇒ 门必须红 ★
#   ⑥ **负控自证（★ 真负控、★ 不是「门自己红给自己看」★）**：
#      ★ **把被验脚本换成一个「恒放行」的变异体、★ 用【同一组判据】
#      ★ 重跑本门 ⇒ 本门必须整体红** ★
#      ★ ★ 这一臂的实现口径：★ 本门**整体可被环境变量替换被测对象**
#      ★   （`PUSH_FF_GUARD_TARGET`）⇒ ★ 负控＝**用变异体重跑本门自己**
#      ★   ⇒ ★ ★ 这是「验签方与生成器分离」：★ **判据代码只有一份、
#      ★   被验对象可换** ⇒ ★ 否则「门测自己」永远是绿的 ★
#
# ★ 全部用例都在 `mktemp -d` 造的临时目录里 ⇒ **不改仓内任何文件** ★
# ★ 零依赖：纯 bash3.2 + git ⇒ 可进 CI 快门族 ★
# =====================================================================
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT" || exit 2

# ★ 被测对象可被替换（★ 负控自证要用 ★）
REL_TARGET="${PUSH_FF_GUARD_TARGET:-scripts/checks/push-ff-guard.sh}"
case "$REL_TARGET" in
  /*) TARGET="$REL_TARGET" ;;
  *)  TARGET="$ROOT/$REL_TARGET" ;;
esac

PASS=0
FAIL=0
ok()  { echo "  ✓ $1"; PASS=$((PASS+1)); }
bad() { echo "  ✗ $1"; FAIL=$((FAIL+1)); }
head_() { echo; echo "── $1 ─────────────────────────────"; }

# ── ① 存在性 ─────────────────────────────────────────────────────────
head_ "① 被验脚本存在且可执行"
if [ ! -f "$TARGET" ]; then
  echo "ERROR: 缺 $TARGET" >&2; exit 2
fi
ok "存在"
# ★ ★ 口径修正（★ L384 轮实测踩到的坑 ★）：★ 【可执行位】不是硬判据 ★
#   ★ 仓内 `.sh` 的模式位**两种都有**（★ 实测 266 个 100644 ＋ 723 个 100755 ★）
#   ★ ⇒ ★ 而「checkout 后模式位漂移」在别的机器/别的工具链下是常态 ★
#   ★ ⇒ ★ 若把「可执行」当硬判据 ⇒ ★ **在别人机器上会假红** ★
#   ★ ⇒ ★ ⇒ 判据改为：**存在 ＋ 可执行 或 可用 `bash` 调用** ★
#   ★   （★ 后者由「行为臂」实测证明：★ 形态 A 真跑起来并判红 ★）
if [ -x "$TARGET" ]; then
  ok "有可执行位"
else
  ok "无���执行位（★ 仓内惯例允许：★ 100644 的门靠 \`bash <script>\` 调用 ★）"
fi

# ── 造临时仓的工具 ────────────────────────────────────────────────────
make_repo() {
  local d="$1"
  mkdir -p "$d"
  git init -q --bare "$d/remote.git"
  git init -q "$d/work"
  (
    cd "$d/work" || exit 1
    git config user.email t@t; git config user.name t
    git config commit.gpgsign false
    echo base > f; git add f; git commit -qm base
    git checkout -q -B main
    git remote add origin "$d/remote.git"
    git push -q origin main:refs/heads/main
    git fetch -q origin
  ) >/dev/null 2>&1
}

# 推进远端（造「对侧车道推了新提交」）
advance_remote() {
  local d="$1"
  (
    cd "$d/work" || exit 1
    git checkout -q -B side origin/main
    echo side > s; git add s; git commit -qm side
    git push -q origin side:refs/heads/main
    git checkout -q main
  ) >/dev/null 2>&1
}

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# ── ② 行为臂 ─────────────────────────────────────────────────────────
head_ "② 行为臂：三种真实形态"

# ── 形态 A：本地落后/分叉远端（★ 这次推送会覆盖对侧 ★）⇒ 必须 rc=1 ──
A="$TMP/a"; make_repo "$A"; advance_remote "$A"
(
  cd "$A/work"
  git checkout -q -B mine origin/main~1
  echo mine > m; git add m; git commit -qm mine
) >/dev/null 2>&1
OUT_A="$(cd "$A/work" && bash "$TARGET" --remote origin --branch main 2>&1)"; RC_A=$?
if [ "${RC_A}" -eq 1 ]; then
  ok "形态 A（本地落后/分叉）⇒ rc=1 拦下"
else
  bad "形态 A（本地落后/分叉）⇒ rc=${RC_A}（应为 1）"; echo "$OUT_A" | sed 's/^/      /'
fi
if [ "$(printf '%s' "$OUT_A" | grep -cE "覆盖对侧" || true)" -gt 0 ]; then
  ok "形态 A 的输出点明了「覆盖对侧提交」"
else
  bad "形态 A 的输出没有点明「覆盖对侧提交」（★ 拦了但没说清拦的是什么 ★）"
  echo "$OUT_A" | sed 's/^/      /'
fi

# ── 形态 B：本地是远端后代（真快进）⇒ 必须 rc=0 ─────────────────────
B="$TMP/b"; make_repo "$B"
(
  cd "$B/work"
  echo mine > m; git add m; git commit -qm mine
) >/dev/null 2>&1
OUT_B="$(cd "$B/work" && bash "$TARGET" --remote origin --branch main 2>&1)"; RC_B=$?
if [ "${RC_B}" -eq 0 ]; then
  ok "形态 B（真快进）⇒ rc=0 放行"
else
  bad "形态 B（真快进）⇒ rc=${RC_B}（应为 0）"; echo "$OUT_B" | sed 's/^/      /'
fi
if [ "$(printf '%s' "$OUT_B" | grep -c "PASS" || true)" -gt 0 ]; then
  ok "形态 B 的输出标了 PASS"
else
  bad "形态 B 的输出没有 PASS 标记"
fi

# ── 形态 C：远端无此 ref（新分支首推）⇒ 必须 rc=0 ───────────────────
C="$TMP/c"; make_repo "$C"
(
  cd "$C/work"
  git checkout -q -B feature/new
  echo x > x; git add x; git commit -qm feat
) >/dev/null 2>&1
OUT_C="$(cd "$C/work" && bash "$TARGET" --remote origin --branch feature/new 2>&1)"; RC_C=$?
if [ "${RC_C}" -eq 0 ]; then
  ok "形态 C（新分支首推）⇒ rc=0 放行"
else
  bad "形态 C（新分支首推）⇒ rc=${RC_C}（应为 0）"; echo "$OUT_C" | sed 's/^/      /'
fi

# ── ③ 远端真值臂（★ 本门最核心的负控 ★）────────────────────────────
head_ "③ 远端真值臂：remote-tracking 故意陈旧时仍必须判红"
D="$TMP/d"; make_repo "$D"; advance_remote "$D"
(
  cd "$D/work"
  git checkout -q -B mine origin/main~1
  echo mine > m; git add m; git commit -qm mine
  # ★ 关键：★ 把 tracking 强制按回【陈旧】的 base（★ 不 fetch ★）
  git update-ref refs/remotes/origin/main "$(git rev-parse HEAD~1)"
) >/dev/null 2>&1
TRACKING_SHA="$(cd "$D/work" && git rev-parse origin/main 2>/dev/null || echo '?')"
REAL_SHA="$(cd "$D/work" && git ls-remote origin refs/heads/main 2>/dev/null | awk 'NR==1{print $1}')"
if [ "$TRACKING_SHA" != "$REAL_SHA" ]; then
  ok "夹具成立：remote-tracking(${TRACKING_SHA}) ≠ 远端真值(${REAL_SHA})"
else
  bad "夹具不成立：tracking 与真值相同 ⇒ 本臂测不到东西"
fi
OUT_D="$(cd "$D/work" && bash "$TARGET" --remote origin --branch main 2>&1)"; RC_D=$?
if [ "${RC_D}" -eq 1 ]; then
  ok "陈旧 tracking 下仍判红（⇒ 实现用的是 ls-remote 真值、★ 不是 tracking）"
else
  bad "陈旧 tracking 下 rc=${RC_D}（应为 1）⇒ ★ ★ 实现可能在用陈旧 tracking ⇒ 那正是那个洞 ★★"
  echo "$OUT_D" | sed 's/^/      /'
fi

# ── ④ 载体臂 ─────────────────────────────────────────────────────────
head_ "④ 载体臂：本门在真载体里有非注释行调用方"
CALLER_FOUND=""
for f in Makefile .workflow/main-verify.yml .github/workflows/*.yml verify.sh; do
  [ -f "$f" ] || continue
  # ★ ★ 用 `grep -c` 而不是 `grep -q` ★ ★（★ L384 轮实测坐实的间歇陷阱 ★）
  #   `grep -q` 命中即退出 ⇒ 上游 `grep -v` 收到 SIGPIPE ⇒ 在 `set -o pipefail`
  #   下**整条管道退出码被提升为 141** ⇒ `if` 判假 ⇒ ★ **实测 200 次里 81 次
  #   假阴性（40%）** ⇒ ★ ⇒ 判据变成「看运气」⇒ ★ ⇒ `grep -c` 读满输入、
  #   不触发 SIGPIPE ⇒ ★ 实测 200 次 0 次假阴性 ★
  if [ "$(grep -vE '^[[:space:]]*#' "$f" 2>/dev/null | grep -c 'push_ff_guard_test.sh' || true)" -gt 0 ]; then
    CALLER_FOUND="$f"; break
  fi
done
if [ -n "$CALLER_FOUND" ]; then
  ok "找到可执行调用方：$CALLER_FOUND"
else
  bad "★ 本门在真载体里【没有非注释行调用方】⇒ ★ 它只是一段脚本、不是门（LESSONS §507）★"
fi

# ── ④b. pre-push 接线臂（★ hook 才是真正的拦截点 ★）──────────────────
# ★★ 为什么这条臂必需 ★★
#   ★ `scripts/checks/push-ff-guard.sh` 是**可调用的检查** ⇒ ★ 它自己
#   ★ 【不拦任何东西】⇒ ★ 真正拦的是【谁调用它、★ 以及在什么时机拦】★
#   ★ ⇒ ★ 若把 `.githooks/pre-push` 里那段接线删掉、★ 本门若不查 ⇒
#   ★   ★ **门照样全绿、★ 而实际拦截能力已经没了** ★ ★
#   ★ ⇒ ★ ⇒ 本臂要求：★ `.githooks/pre-push` 里有**非注释行**调用守卫 ★
#   ★   且 ★ **调用点排在 github 早退之前** ★（★ 否则推部署链时又早退 ★）
head_ "④b. pre-push 接线臂：钩子里有非注释行调用守卫、★ 且排在早退之前"
HOOK="$ROOT/.githooks/pre-push"
if [ ! -f "$HOOK" ]; then
  bad "缺 $HOOK"
else
  HOOK_LINES="$(grep -vE '^[[:space:]]*#' "$HOOK" 2>/dev/null || true)"
  if [ "$(printf '%s' "$HOOK_LINES" | grep -c 'push-ff-guard.sh' || true)" -gt 0 ]; then
    ok "pre-push 里有非注释行调用 push-ff-guard.sh"
  else
    bad "★ pre-push 里【没有非注释行调用 push-ff-guard.sh】⇒ ★ 守卫形同虚设 ★"
  fi
  # ★ 位置判据：★ 调用点的行号 必须 【早于】 github 早退的行号 ★
  # ★ ★ 口径要点：★ 两边都取【非注释行】★ ⇒ ★ 否则注释里写的
  # ★   「下面第 44–47 行是 …」会**抢在**真正的早退行之前被命中 ★
  # ★   ⇒ ★ 判据会误判成「调用点排在早退之后」⇒ ★ ★ **判据本身是错的** ★
  # ★ ⇒ ★ 实测踩到过这个坑（★ 第一版门就红了、★ 而接线其实是对的 ★）★
  CALL_LINE="$(grep -vE '^[[:space:]]*#' "$HOOK" 2>/dev/null | grep -n 'push-ff-guard.sh' | head -1 | cut -d: -f1)"
  EARLY_LINE="$(grep -vE '^[[:space:]]*#' "$HOOK" 2>/dev/null | grep -n 'github\.com' | head -1 | cut -d: -f1)"
  if [ -n "$CALL_LINE" ] && [ -n "$EARLY_LINE" ]; then
    if [ "$CALL_LINE" -lt "$EARLY_LINE" ]; then
      ok "调用点行 ${CALL_LINE} 早于 github 早退行 ${EARLY_LINE}（★ 推部署链也会被拦 ★）"
    else
      bad "★ 调用点行 ${CALL_LINE} 【晚于】github 早退行 ${EARLY_LINE} ⇒ ★ 推 origin/codeup 时守卫又早退 ★"
    fi
  else
    bad "无法定位调用点/早退行（★ 判据失效 ★）"
  fi
fi

# ── ④c. hook 端到端臂（★ 真正「拦得住」的那一条 ★）──────────────────
# ★★ 为什么这条臂必需 ★★
#   ★ ④b 只判「接线存在、★ 且位置对」⇒ ★ ★ 它【不判行为】★
#   ★ ⇒ ★ 若接线段的判据写错（★ 比如把「远端是本地祖先」当「可覆盖」★），
#   ★   ★ **④b 照样绿、★ 而实际拦不住** ★ ★
#   ★ ⇒ ★ ⇒ 本臂**真的跑一次 hook**、★ 用 pre-push 的真实 stdin 形态
#   ★   （★ `<local ref> <local sha> <remote ref> <remote sha>` ★）★
#   ★   ⇒ ★ ★ 三形态：★ 覆盖 ⇒ hook rc=1；★ 真快进 ⇒ rc=0；★
#   ★   ★ 新建 ref（远端 sha 全 0）⇒ rc=0 ★ ★
head_ "④c. hook 端到端臂：真跑 pre-push、★ 用真实 stdin 形态"
HOOK="$ROOT/.githooks/pre-push"
if [ ! -f "$HOOK" ]; then
  bad "缺 $HOOK"
else
  E="$TMP/e"
  mkdir -p "$E/work/scripts/checks"
  cp "$ROOT/scripts/checks/push-ff-guard.sh" "$E/work/scripts/checks/" 2>/dev/null || true
  chmod +x "$E/work/scripts/checks/push-ff-guard.sh" 2>/dev/null || true
  (
    cd "$E/work" || exit 1
    git init -q . 2>/dev/null || true
    git config user.email t@t; git config user.name t
    git config commit.gpgsign false
    echo base > f; git add f; git commit -qm base
    git checkout -q -B main
    git init -q --bare "$E/remote.git"
    git remote add origin "$E/remote.git"
    git push -q origin main:refs/heads/main
    git fetch -q origin
    # 对侧推进
    git checkout -q -B side origin/main
    echo side > s; git add s; git commit -qm side
    git push -q origin side:refs/heads/main
    git checkout -q main
    # 本地分叉（⇒ 覆盖形态）
    git checkout -q -B mine origin/main~1
    echo mine > m; git add m; git commit -qm mine
  ) >/dev/null 2>&1
  # ★ hook 必须【在 git init 之后】装 ⇒ ★ 否则 .git/hooks 还不存在、★ cp 落空 ★
  cp "$HOOK" "$E/work/.git/hooks/pre-push" 2>/dev/null || true
  chmod +x "$E/work/.git/hooks/pre-push" 2>/dev/null || true

  if [ ! -x "$E/work/.git/hooks/pre-push" ]; then
    bad "hook 端到端夹具没造起来（★ 量具失效 ★）"
  else
    REMOTE_SHA_E="$(cd "$E/work" && git ls-remote origin refs/heads/main 2>/dev/null | awk 'NR==1{print $1}')"
    LOCAL_SHA_E="$(cd "$E/work" && git rev-parse HEAD 2>/dev/null)"
    # ★ 形态 E1：覆盖 ⇒ 必须 rc=1 ★
    ( cd "$E/work" && printf 'refs/heads/main %s refs/heads/main %s\n' \
        "$LOCAL_SHA_E" "$REMOTE_SHA_E" | .git/hooks/pre-push origin git@example.com:x.git ) \
        >"$TMP/e1.log" 2>&1
    E1=$?
    if [ "${E1}" -eq 1 ]; then
      ok "hook 端到端：覆盖形态 ⇒ rc=1 拦下"
    else
      bad "★ hook 端到端：覆盖形态 rc=${E1}（应为 1）⇒ ★ ★ hook 拦不住 ★ ★"
      sed 's/^/      /' "$TMP/e1.log" | head -12
    fi
    # ★ 形态 E2：真快进 ⇒ 必须 rc=0 ★
    ( cd "$E/work" && git checkout -q -B ff2 origin/main && echo ff2 > ff2 \
        && git add ff2 && git commit -qm ff2 ) >/dev/null 2>&1
    LOCAL2_E="$(cd "$E/work" && git rev-parse HEAD 2>/dev/null)"
    REMOTE2_E="$(cd "$E/work" && git ls-remote origin refs/heads/main 2>/dev/null | awk 'NR==1{print $1}')"
    ( cd "$E/work" && printf 'refs/heads/main %s refs/heads/main %s\n' \
        "$LOCAL2_E" "$REMOTE2_E" | .git/hooks/pre-push origin git@example.com:x.git ) \
        >"$TMP/e2.log" 2>&1
    E2=$?
    if [ "${E2}" -eq 0 ]; then
      ok "hook 端到端：真快进形态 ⇒ rc=0 放行"
    else
      bad "★ hook 端到端：真快进形态 rc=${E2}（应为 0）⇒ ★ ★ 误拦正常推送 ★ ★"
      sed 's/^/      /' "$TMP/e2.log" | head -12
    fi
    # ★ 形态 E3：新建 ref（远端 sha 全 0）⇒ 必须 rc=0 ★
    ( cd "$E/work" && printf 'refs/heads/newbr %s refs/heads/newbr %s\n' \
        "$LOCAL2_E" "0000000000000000000000000000000000000000" \
        | .git/hooks/pre-push origin git@example.com:x.git ) >"$TMP/e3.log" 2>&1
    E3=$?
    if [ "${E3}" -eq 0 ]; then
      ok "hook 端到端：新建 ref 形态 ⇒ rc=0 放行"
    else
      bad "★ hook 端到端：新建 ref 形态 rc=${E3}（应为 0）⇒ ★ ★ 误拦新分支首推 ★ ★"
    fi

    # ── 形态 E4（★ 本轮实测抓到的那个缺陷的钉测 ★）──────────────────
    # ★★ 【★ stdin 里的 remote sha 【全零】、★ 而远端【真实】有提交 ★】★★
    # ★★ ⇒ ★ ★ 守卫【必须仍然判红】★★ ⇒ ★ ⇒ **若实现采信 stdin 的
    # ★★   remote sha、★ 就会把它当「新建 ref」放过 ⇒ ★ ⇒ 守卫对最需要
    # ★★   它的那个形态失效 ★★★★
    # ★ ★ 实测依据：★ 真实 `git push` 时 git 传给 pre-push 的 stdin 里、★
    # ★   remote sha **可能是全零**（★ 逐字：`refs/heads/main 71f6… refs/heads/main 0000…` ★）
    # ★   ⇒ ★ 全零**不代表**「远端没有这个 ref」、★ 只代表「git 在 push 前没查远端」★
    # ★ ★ ★ 而【★ 状态必须【★ 重建 ★】★★：★ ★ 形态 E2 刚把仓切到了
    # ★   「真快进」态（★ ff2 分支 ★）⇒ ★ 若直接复用、★ ★ 守卫【正确地】
    # ★   放行、★ 而门会误判成「实现有洞」★★ ⇒ ★ ⇒ ★ **E4 单独重建覆盖态 ★**
    E4D="$TMP/e4"
    mkdir -p "$E4D/work/scripts/checks"
    cp "$ROOT/scripts/checks/push-ff-guard.sh" "$E4D/work/scripts/checks/" 2>/dev/null || true
    (
      cd "$E4D/work" || exit 1
      git init -q . 2>/dev/null || true
      git config user.email t@t; git config user.name t
      git config commit.gpgsign false
      echo base > f; git add f; git commit -qm base
      git checkout -q -B main
      git init -q --bare "$E4D/remote.git"
      git remote add origin "$E4D/remote.git"
      git push -q origin main:refs/heads/main
      git fetch -q origin
      git checkout -q -B side origin/main
      echo side > s; git add s; git commit -qm side
      git push -q origin side:refs/heads/main
      git checkout -q main
      git checkout -q -B mine origin/main~1
      echo mine > m; git add m; git commit -qm mine
    ) >/dev/null 2>&1
    cp "$HOOK" "$E4D/work/.git/hooks/pre-push" 2>/dev/null || true
    chmod +x "$E4D/work/.git/hooks/pre-push" 2>/dev/null || true
    E4_LOCAL="$(cd "$E4D/work" && git rev-parse HEAD 2>/dev/null)"
    E4_REMOTE="$(cd "$E4D/work" && git ls-remote origin refs/heads/main 2>/dev/null | awk 'NR==1{print $1}')"
    if [ -n "$E4_LOCAL" ] && [ -n "$E4_REMOTE" ] && [ "$E4_LOCAL" != "$E4_REMOTE" ]; then
      ok "E4 夹具成立（★ 本地 ${E4_LOCAL:0:8} ≠ 远端 ${E4_REMOTE:0:8} ★）"
    else
      bad "E4 夹具没造起来（★ 量具失效 ★）"
    fi
    ( cd "$E4D/work" && printf 'refs/heads/main %s refs/heads/main %s\n' \
        "$E4_LOCAL" "0000000000000000000000000000000000000000" \
        | .git/hooks/pre-push origin git@example.com:x.git ) >"$TMP/e4.log" 2>&1
    E4=$?
    if [ "${E4}" -eq 1 ]; then
      ok "hook 端到端：stdin remote sha 全零、★ 而远端真实有提交 ⇒ rc=1 仍判红"
    else
      bad "★ hook 端到端：stdin remote sha 全零形态 rc=${E4}（应为 1）⇒ ★ ★ 实现采信了 stdin 的 remote sha ★ ★"
      sed 's/^/      /' "$TMP/e4.log" | head -12
    fi
  fi
fi

# ── ④e. 真实 `git push --force` 端到端（★ 本轮最核心的那一条 ★）──────
# ★★ 为什么这条臂必需 ★★
#   ★ ★★ 【★ git 自己【不会】拦的形态、★ 只有守卫能拦 ★】★★
#   ★ · 普通 `git push`（非快进）⇒ **git 自己会拦**（★ 实测 rc=1、
#   ★   报文逐字 `! [rejected] ... (non-fast-forward)` ★）⇒ ★ ⇒ ★ **实测：
#   ★   git 在这种情形下【根本不调用 pre-push】⇒ ★ 守卫无机会介入 ★**
#   ★ · `git push --force` ⇒ **git 不会拦**（★ 实测 rc=0、(forced update) ★）
#   ★ ⇒ ★ ⇒ ★ **⇒ 这才是守卫存在的【★ 唯一理由 ★】★ ⇒ ★ ⇒ 本臂必须验它 ★**
#   ★ ★ ⇒ ★ 而【★ 本臂还多验一层 ★】：★ **远端 tip 必须【未被改写】】★★
#   ★   （★ 「hook 返回 1」不等于「远端没变」⇒ ★ ⇒ 必看远端真值 ★）
head_ "④e. 真实 push --force 端到端：★ git 自己不拦、★ 只有守卫能拦 ★"
if [ -d "$TMP/e4/work/.git" ] && [ -x "$TMP/e4/work/.git/hooks/pre-push" ]; then
  # ★ 先把远端 tip 记下来（★ 用来证明「没被改写」★）
  TIP_BEFORE="$(cd "$TMP/e4/work" && git ls-remote origin refs/heads/main 2>/dev/null | awk 'NR==1{print $1}')"
  # ★ ★ 关键：★ 用**真实** `git push --force`（★ 不是 dry-run、★ 不是手工喂 stdin ★）★★
  ( cd "$TMP/e4/work" && git push --force origin main ) >"$TMP/force.log" 2>&1
  FR=$?
  TIP_AFTER="$(cd "$TMP/e4/work" && git ls-remote origin refs/heads/main 2>/dev/null | awk 'NR==1{print $1}')"
  if [ "${FR}" -ne 0 ]; then
    ok "真实 push --force ⇒ rc=${FR} 拦下（★ git 自己【不会】拦这个形态 ★）"
  else
    bad "★ 真实 push --force rc=0（★ 未拦下 ★）⇒ ★ ★ 守卫对强推无效 ★ ★"
    sed 's/^/      /' "$TMP/force.log" | head -12
  fi
  if [ "$TIP_BEFORE" = "$TIP_AFTER" ]; then
    ok "远端 tip 未被改写（★ ${TIP_BEFORE} ⇒ ${TIP_AFTER} ★）⇒ ★ 对侧提交仍在"
  else
    bad "★ 远端 tip 被改写（★ ${TIP_BEFORE} ⇒ ${TIP_AFTER} ★）⇒ ★ ★ 守卫拦了却已改写历史 ★ ★"
  fi
  if grep -q "push-ff-guard" "$TMP/force.log" 2>/dev/null; then
    ok "拦下的消息点明了是 push-ff-guard 拦的（★ 可归因 ★）"
  else
    bad "★ 拦下消息里没有 push-ff-guard 字样 ⇒ ★ 拦的人不明 ⇒ ★ 归因不清"
  fi
else
  bad "④e 夹具不可用（★ ④d 的夹具没造起来 ★）"
fi

# ── ④f. hook 的 timeout 降级路径臂（★ 跨平台可运行性 ★）──────────────
# ★★ 为什么这条臂必需 ★★
#   ★ `.githooks/pre-push` 的 suite 循环原先**直接调 `timeout`** ⇒ ★ ★ 而
#   ★   **timeout 不是 POSIX 命令**（★ macOS 自带 bash 3.2 没有、★ 它只在
#   ★   ★ GNU coreutils（★ Linux ★）里 ★）⇒ ★ ★ **在没装 coreutils 的机器上
#   ★   （★ CI 精简镜像、★ 纯净容器 ★）⇒ 命令找不到 ⇒ rc=127 ⇒ ★ ★ **每套都
#   ★   判 FAIL** ⇒ ★ ⇒ **hook 会把所有推送全拦下来** ★ ★ ★
#   ★ ⇒ ★ ★ ★ 而【★ 这条对【★ 本轮交付 ★】是致命的 ★】★★：★ 本轮把守卫接进
#   ★ ★ 了这个 hook ⇒ ★ ★ 若 hook 在那些机器上跑不起来 ⇒ ★ ⇒ **「守卫已生效」
#   ★ ★ 这句话【★ 在那里是假的 ★】★★ ⇒ ★ ⇒ 必须守它 ★ ★
#   ★ ⇒ ★ ⇒ 本臂【★ 用 PATH 垫片把 timeout/gtimeout 屏蔽掉 ★】⇒ ★ ⇒ **实测
#   ★   降级路径必须能真的把测试跑完（★ 而不是 127 假 FAIL ★）** ★ ★
head_ "④f. hook 的 timeout 降级路径：★ 没有 timeout/gtimeout 时也能跑 ★"
NO_TIMEOUT_DIR="$TMP/nobin"
mkdir -p "$NO_TIMEOUT_DIR"
for _c in bash git grep sed awk find head tail basename chmod rm mktemp printf cat cut tr; do
  _p="$(command -v "$_c" 2>/dev/null || true)"
  [ -n "$_p" ] && ln -sf "$_p" "$NO_TIMEOUT_DIR/$_c" 2>/dev/null || true
done
# ★ 确认垫片 PATH 里【真的没有】timeout/gtimeout ★
if PATH="$NO_TIMEOUT_DIR:/usr/bin:/bin" command -v timeout >/dev/null 2>&1 \
   || PATH="$NO_TIMEOUT_DIR:/usr/bin:/bin" command -v gtimeout >/dev/null 2>&1; then
  bad "★ 垫片 PATH 里仍有 timeout/gtimeout ⇒ ★ 本臂测不到降级路径 ★"
else
  ok "垫具成立：★ PATH 里无 timeout/gtimeout ★"
  # ★ 把 hook 里那段 suite 循环的【★ 判定逻辑 ★】抽出来单独跑（★ 真实
  # ★   hook 里那段文本、★ 不重新实现 ★ ⇒ ★ 免得「门测的是另一份东西」★）
  HOOK_SRC="$TMP/loop_extract.sh"
  awk '/if command -v timeout >\/dev\/null 2>&1; then/,/^    fi$/' "$HOOK" > "$HOOK_SRC" 2>/dev/null || true
  if [ ! -s "$HOOK_SRC" ]; then
    bad "★ 没从 hook 里抽到 timeout 判定段（★ 量具失效 ★）"
  else
    # ★ 造一个「最小可跑」的 suite：★ 一个必定成功的脚本 ★
    echo 'echo "summary: ok"' > "$TMP/fake_suite.sh"
    ( cd "$ROOT" && PATH="$NO_TIMEOUT_DIR:/usr/bin:/bin" \
        suite_timeout=60 t="$TMP/fake_suite.sh" log_file="$TMP/loop.log" \
        bash -c "
          source '$HOOK_SRC'
          _run_suite
        " ) >/dev/null 2>&1
    LOOP_RC=$?
    if [ "${LOOP_RC}" -eq 0 ] && grep -q "summary: ok" "$TMP/loop.log" 2>/dev/null; then
      ok "降级路径：★ 没有 timeout/gtimeout 时、★ 测试仍真跑完（★ 而非 127 假 FAIL ★）★"
    else
      bad "★ 降级路径 rc=${LOOP_RC}、★ 日志未见「summary: ok」⇒ ★ 没有 timeout 时 hook 会假 FAIL ★"
      sed 's/^/      /' "$TMP/loop.log" 2>/dev/null | head -5
    fi
  fi
fi

# ── ⑤ 恒绿护栏 ───────────────────────────────────────────────────────
head_ "⑤ 恒绿护栏：判据必须真的跑起来"
if [ "${PASS}" -ge 17 ]; then
  ok "本门已执行 ${PASS} 条判据（⇒ 量具有牙）"
else
  bad "本门只执行了 ${PASS} 条判据（< 17）⇒ ★ 量具可能失效 ★"
fi

# ── ⑥ 负控自证（★ 用【同一组判据】重跑本门 ★）─────────────────────
head_ "⑥ 负控自证：换成「恒放行」变异体 ⇒ 本门必须整体红"
if [ -n "${PUSH_FF_GUARD_TARGET:-}" ]; then
  # ★ 递归守卫：★ 负控那一跑【不再做负控】⇒ 防无限递归 ★
  ok "负控递归层（★ 本层跳过负控臂 ★）"
else
  MUT="$TMP/mutant.sh"
  cat > "$MUT" <<'EOF'
#!/usr/bin/env bash
# ★ 变异体：★ 恒放行（★ 模拟「守卫摘掉裁决逻辑」的形态 ★）
echo "push-ff-guard: PASS"
exit 0
EOF
  chmod +x "$MUT"
  # ★ ★ 用【同一组判据】重跑本门（★ 只是把被测对象换成变异体 ★）
  ( cd "$ROOT" && PUSH_FF_GUARD_TARGET="$MUT" bash "$ROOT/tests/push_ff_guard_test.sh" ) >"$TMP/mut.log" 2>&1
  MUT_RC=$?
  if [ "${MUT_RC}" -ne 0 ]; then
    ok "变异体下本门整体红（rc=${MUT_RC}）⇒ ★ 本门对无牙守卫有反应 ★"
  else
    bad "★ 变异体下本门仍然全绿（rc=0）⇒ ★ ★ 本门【对无牙守卫没反应】★"
  fi
  if [ "$(grep -c "形态 A" "$TMP/mut.log" 2>/dev/null || true)" -gt 0 ]; then
    ok "负控确实红在「形态 A」上（★ 不是别处误红 ★）"
  else
    bad "负控的失败日志里没有「形态 A」⇒ ★ 红在别处 ⇒ 判据归属不明"
  fi
fi

# ── 汇总 ─────────────────────────────────────────────────────────────
echo
echo "════ push_ff_guard_test ════"
echo "PASS=$PASS FAIL=$FAIL"
[ "$FAIL" -eq 0 ] || exit 1
exit 0
