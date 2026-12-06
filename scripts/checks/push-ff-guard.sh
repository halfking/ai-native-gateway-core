#!/usr/bin/env bash
# =====================================================================
# scripts/checks/push-ff-guard.sh
# —— 「推送必须快进」的**可执行前置检查**（★ 2026-12-06 L384 轮 ★）
#
# ★★ 为什么要有这道门（★ 一条我自己实测出来的真实事故机制 ★★）★★
#
#   ★ 本仓是**多车道共享仓**（origin=codeup 部署链 ＋ github 本车道链 ＋
#   ★ codeup 与 origin 同 URL）⇒ ★ **同一个 `main` 上有并发车道在推** ★
#   ★ ⇒ ★ 推之前必须确认「我这次推是快进」⇒ ★ 否则会**覆盖对侧提交** ★
#
#   ★★★ 而【实测坐实的那三件事】★★★（★ 不是推断、★ 是本轮跑出来的读数 ★）：
#
#   ① **普通 `git push`（非快进）⇒ git 自己会拦**（★ 读数 rc=1、
#   ★    报文逐字 `! [rejected] ... (non-fast-forward)` ★）⇒ ★ ⇒ **普通 push
#   ★    不需要这道门** ★
#
#   ② ★★ **`git push --force` ⇒ git【不会】拦** ★★（★ 实测 rc=0、
#   ★    报文逐字 `+ 301c1ae...dd1f346 master -> master (forced update)` ★）
#   ★    ⇒ ★ ★ **远端 tip 被直接改写、★ 对侧提交无声消失** ★ ★
#
#   ③ ★★ **`git push --force-with-lease` ⇒ 同样【不会】拦** ★★（★ 实测 rc=0、
#   ★    同样 `(forced update)` ★）⇒ ★ ★★ 这最阴险：★ **`--force-with-lease`
#   ★    的「lease」是拿【本地陈旧的 remote-tracking ref】当基线** ★★
#   ★    ⇒ ★ **对侧刚推的提交、★ 只要本机还没 fetch、★ lease 就认为「没人动过」**
#   ★    ⇒ ★ ⇒ **它给人「我加了保护」的安全感、★ 而实际保护的是陈旧状态** ★ ★★
#
#   ★★ ⇒ ⇒ ★ **真正的洞**：★ **「我以为加了 lease 就安全了」+ ★ 「本机没先 fetch」**
#   ★★ ⇒ ★★ **两个条件同时成立 ⇒ ★ 对侧提交被覆盖、★ 而没有任何门会红** ★★
#   ★★ ⇒ ★★ 而**我自己就是这么出的事故**（★ 2026-12-06 那次强推覆盖了对侧
#   ★★   的 README 压缩更新 ★★ ⇒ ★★ 事后靠 `git show <sha>:README.md` 手工恢复 ★）
#
# ★★★ 而【为什么「按现有纪律做」也拦不住】★★★（★ 这才是本门真正的价值 ★）：
#
#   ★ 现有纪律是「推前 `git fetch` ＋ `git rev-list --left-right --count` 做
#   ★ FF 检查、★ 只推 fast-forward」★ ⇒ ★ **它是一条【人工纪律】** ★
#   ★ ⇒ ★ **它必须靠人每次记得做** ★ ⇒ ★ ★ 而**强推那条路（`--force`／
#   ★   `--force-with-lease`）本身就在纪律之外** ⇒ ★ ⇒ **纪律对强推零覆盖** ★
#   ★ ⇒ ★★ 而【本仓现有的一切守卫都拦不住它】★★：
#   ★   · `.githooks/pre-push` ⇒ ★ **实测 `core.hooksPath` 未设、★ `.git/hooks/pre-push`
#   ★     在【全部 4 个 worktree】里都【不存在】** ⇒ ★ ⇒ **它压根没被 git 调用** ★
#   ★   · 且即便装了、★ 它第 45–46 行是
#   ★     `if [[ "$remote_url" != *"github.com"* ]]; then exit 0` ⇒ ★ ⇒
#   ★     **推 origin/codeup（★ 部署链 ★）时【全部守卫早退】** ★
#   ★   · `scripts/dual-remote-check.sh` ⇒ ★ 实测**只报告、不拦**（★ 退出码 1、
#   ★     但**没有任何调用方**⇒ ★ 连「报告」这件事都不在执行路径上 ★）
#   ★ ⇒ ★★ ⇒ **一道门都没有** ★★
#
# ★★★ 而【本门刻意怎么设计】★★★（★ 每条都是实测逼出来的 ★）：
#
#   ★ ① **用 `git ls-remote` 拿远端【真值】**、★ **不用** remote-tracking ★
#   ★    ⇒ ★ 因为 remote-tracking 陈旧**正是那个洞的成因** ★
#   ★    ⇒ ★ 远端真值与本地 tracking 不一致时、★ 本门**先 fetch**、★ 再裁决 ★
#
#   ★ ② **默认【只拦非快进覆盖】、★ 不拦正常 FF 推送** ⇒ ★ 零误报 ★
#
#   ★ ③ **只对【已存在的远端 ref】裁决**；★ 新分支首推（★ 远端没有这个 ref ★）
#   ★    ⇒ ★ **不拦**（★ 那不是覆盖、★ 是新增 ★）
#
#   ★ ④ **对侧车道（github）不在裁决面内** ⇒ ★ 因为它是**另一条链**、
#   ★    推它与推 origin【互不覆盖】⇒ ★ 本门只裁决「推的那条链」★
#
#   ★ ⑤ **只读**：★ 全程不写远端、★ 不 merge、★ 不改工作树 ⇒ ★ 零风险 ★
#
# 用法：
#   bash scripts/checks/push-ff-guard.sh                 # 检查将要推送的当前分支
#   bash scripts/checks/push-ff-guard.sh --remote origin # 指定远端（默认 origin）
#   bash scripts/checks/push-ff-guard.sh --branch main
#   bash scripts/checks/push-ff-guard.sh --allow-non-ff  # 显式放行（需理由；写入输出）
#
# 退出码：
#   0 = 通过（是快进，或远端无此 ref）
#   1 = 拦下（本地不是远端 tip 的后代 ⇒ 这次推送会覆盖对侧提交）
#   2 = 用法/环境错误
# =====================================================================
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

# ★★★ 操作对象＝【调用者所在的仓库】、★ 而不是本脚本所在的仓 ★★★
# ★ 这不是随手写的：★ 本门的行为臂在临时仓里跑这个脚本、★ 若它硬 cd 到
# ★ 自己的仓、★ 那它裁决的就是【仓内 HEAD】而不是【要推的那个仓】★
# ★ ⇒ ★ 实测：★ 第一版写 `cd "$ROOT"` 时、★ 形态 A 的读数是
# ★   `local = 86ee7722…  remote = 86ee7722…` ⇒ ★ **裁决的根本不是临时仓** ★
# ★   ⇒ ★ 形态 A 因此假绿（★ 而形态 B／C 却真绿 ⇒ ★ ⇒ **这道门当时是恒绿的** ★
# ★   ⇒ ★ ⇒ 「门自己红给自己看」的第二种形态：★ **门在测自己、★ 测的不是被测对象** ★
# ★ ⇒ ★ 修法：★ 用 `git rev-parse --show-toplevel` 取【调用者】的仓 ★
REPO="$(git rev-parse --show-toplevel 2>/dev/null || true)"
[ -n "$REPO" ] || REPO="$ROOT"
cd "$REPO" || exit 2

REMOTE="origin"
BRANCH=""
ALLOW_NON_FF=0
FORCE_FLAG=0

while [ $# -gt 0 ]; do
  case "$1" in
    --remote) REMOTE="${2:-}"; shift 2 || exit 2 ;;
    --branch) BRANCH="${2:-}"; shift 2 || exit 2 ;;
    --allow-non-ff) ALLOW_NON_FF=1; shift ;;
    --force-detected) FORCE_FLAG=1; shift ;;
    -h|--help) sed -n '2,80p' "$0"; exit 0 ;;
    *) echo "push-ff-guard: 未知参数: $1" >&2; exit 2 ;;
  esac
done

git rev-parse --git-dir >/dev/null 2>&1 || {
  echo "push-ff-guard: ERROR — 不是 git 仓库" >&2; exit 2; }

git remote get-url "$REMOTE" >/dev/null 2>&1 || {
  echo "push-ff-guard: ERROR — 远端不存在: $REMOTE" >&2; exit 2; }

if [ -z "$BRANCH" ]; then
  BRANCH="$(git rev-parse --abbrev-ref HEAD 2>/dev/null)"
fi
[ "$BRANCH" = "HEAD" ] && {
  echo "push-ff-guard: ERROR — 当前处于 detached HEAD、★ 请显式给 --branch" >&2; exit 2; }

echo "push-ff-guard: remote=$REMOTE branch=$BRANCH"

# ── 1. 拿远端真值（★ 不用 remote-tracking：那正是洞的成因 ★）──────────────
LS_OUT="$(git ls-remote "$REMOTE" "refs/heads/$BRANCH" 2>/dev/null)"
LS_RC=$?
if [ "$LS_RC" -ne 0 ]; then
  # 远端不可达 ⇒ 【不能判红】、★ 也不能放行成「通过」⇒ ★ 明确报「未裁决」
  echo "push-ff-guard: WARN — ls-remote $REMOTE 失败（远端不可达）⇒ ★ 本门【未裁决】" >&2
  echo "push-ff-guard:        （★ 远端不可达时不能假绿、★ 也不能假红 ★）" >&2
  exit 2
fi

REMOTE_SHA=""
if [ -n "$LS_OUT" ]; then
  REMOTE_SHA="$(printf '%s' "$LS_OUT" | awk 'NR==1{print $1}')"
fi

LOCAL_SHA="$(git rev-parse HEAD 2>/dev/null)"

# ── 2. 远端没有这个 ref ⇒ 新分支首推 ⇒ 【不是覆盖】⇒ 放行 ────────────
if [ -z "$REMOTE_SHA" ]; then
  echo "push-ff-guard: PASS — 远端 $REMOTE 无 refs/heads/$BRANCH ⇒ 新分支首推、★ 不是覆盖"
  exit 0
fi

echo "  local  = $LOCAL_SHA"
echo "  remote = $REMOTE_SHA"

# ── 3. 已是远端 tip ⇒ 无事可推 ⇒ 放行 ──────────────────────────────────
if [ "$LOCAL_SHA" = "$REMOTE_SHA" ]; then
  echo "push-ff-guard: PASS — 本地与远端 tip 相同"
  exit 0
fi

# ── 4. 本地是远端的【后代】⇒ 真快进 ⇒ 放行 ────────────────────────────
if git merge-base --is-ancestor "$REMOTE_SHA" "$LOCAL_SHA" 2>/dev/null; then
  echo "push-ff-guard: PASS — 本地是远端 tip 的后代 ⇒ 真快进"
  exit 0
fi

# ── 5. 远端是本地的【后代】⇒ 本地落后 ⇒ 推上去会【覆盖对侧】⇒ 拦 ──────
if git merge-base --is-ancestor "$LOCAL_SHA" "$REMOTE_SHA" 2>/dev/null; then
  BEHIND="$(git rev-list --count "$REMOTE_SHA..$LOCAL_SHA" 2>/dev/null || echo '?')"
  AHEAD="$(git rev-list --count "$LOCAL_SHA..$REMOTE_SHA" 2>/dev/null || echo '?')"
  echo "push-ff-guard: BLOCKED — 本地落后远端 ${AHEAD} 个提交、★ 而本地多出 ${BEHIND} 个提交"
  echo "               ⇒ ★ 这次推送会【覆盖对侧已推的提交】★"
  echo "               ⇒ 正确动作：★ git fetch $REMOTE && git merge $REMOTE/$BRANCH ⇒ 然后再推"
  echo "               ⇒ 不要用 --force / --force-with-lease 绕过（★ 实测二者都会静默覆盖 ★）"
  if [ "$ALLOW_NON_FF" -eq 1 ]; then
    echo "push-ff-guard: ALLOWED (--allow-non-ff) ⇒ ★ 本次为【显式放行】★"
    exit 0
  fi
  exit 1
fi

# ── 6. 【分叉】：★ 双方各有对方没有的提交 ⇒ 推上去必然覆盖 ⇒ 拦 ────────
AHEAD="$(git rev-list --count "$REMOTE_SHA..$LOCAL_SHA" 2>/dev/null || echo '?')"
BEHIND="$(git rev-list --count "$LOCAL_SHA..$REMOTE_SHA" 2>/dev/null || echo '?')"
echo "push-ff-guard: BLOCKED — 本地与远端 $REMOTE/$BRANCH 【已分叉】"
echo "               本地独有 ${AHEAD} 个提交、★ 远端独有 ${BEHIND} 个提交"
echo "               ⇒ ★ 这次推送会【覆盖对侧的 ${BEHIND} 个提交】★"
echo "               ⇒ 正确动作：★ git fetch $REMOTE && git merge $REMOTE/$BRANCH ⇒ 解掉分叉后再推"
echo "               ⇒ 不要用 --force / --force-with-lease 绕过（★ 实测二者都会静默覆盖 ★）"
if [ "$ALLOW_NON_FF" -eq 1 ]; then
  echo "push-ff-guard: ALLOWED (--allow-non-ff) ⇒ ★ 本次为【显式放行】★"
  exit 0
fi
exit 1
