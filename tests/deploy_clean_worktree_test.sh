#!/usr/bin/env bash
# tests/deploy_clean_worktree_test.sh — 「从干净工作树部署」能力的契约门
#
# 背景（2026-12-22 部署难度轮）：共享仓的主工作树常年带着别的会话的未提交改动
#   （实测：web/src/** 27 个已改文件 + 1 个未跟踪）⇒ 在主树部署会把它们一起上线。
#   手工建干净工作树要 3 步（worktree add + 两个 node_modules 符号链接 +
#   .build-local 符号链接），漏一步就在容器里报 `mkdir /src/.build-local: file
#   exists`（报错指不到真因）。
# ⇒ deploy-211.sh 加了 DD_CLEAN_WORKTREE=1，把这件事做成脚本自带能力。
#
# 本门守的是**结构契约**（改法会漂移 ⇒ 红），不是行为实现。
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WRAPPER="$ROOT/scripts/deploy-211.sh"
PASS=0
FAIL=0
FAILED_NAMES=()

ok()   { PASS=$((PASS+1)); printf '  ✓ %s\n' "$1"; }
bad()  { FAIL=$((FAIL+1)); FAILED_NAMES+=("$1"); printf '  ✗ %s\n' "$1"; }

if [[ ! -f "$WRAPPER" ]]; then
  printf 'FAIL: 找不到 %s\n' "$WRAPPER" >&2
  exit 1
fi

echo "== A. 分派存在且默认关闭 =="
if grep -q 'DD_CLEAN_WORKTREE:-0' "$WRAPPER"; then
  ok "存在 DD_CLEAN_WORKTREE 开关且**默认关闭**（: -0）"
else
  bad "缺少 DD_CLEAN_WORKTREE 开关或默认值不是关闭"
fi
if grep -q 'DD_CLEAN_WORKTREE_ACTIVE' "$WRAPPER"; then
  ok "存在递归守卫 DD_CLEAN_WORKTREE_ACTIVE"
else
  bad "缺少递归守卫（干净树里再跑一次会无限自建工作树）"
fi

echo "== B. 分派位置在**任何实质动作之前** =="
# 实质动作 = 读部署凭据 / 跑漂移预检 / 跑测试闸门。分派必须在它们之前，
# 否则主树会白跑一遍闸门、且凭据是在脏树语境里取的。
_line_dispatch="$(grep -n 'DD_CLEAN_WORKTREE:-0' "$WRAPPER" | head -1 | cut -d: -f1)"
_line_creds="$(grep -n '_dd_resolve_admin_credentials$' "$WRAPPER" | tail -1 | cut -d: -f1)"
_line_gate="$(grep -n '\$SCRIPT_DIR/deploy-test-gate\.sh' "$WRAPPER" | head -1 | cut -d: -f1)"
if [[ -n "$_line_dispatch" && -n "$_line_creds" && -n "$_line_gate" \
   && "$_line_dispatch" -lt "$_line_creds" && "$_line_dispatch" -lt "$_line_gate" ]]; then
  ok "分派在凭据读取（:${_line_creds}）与测试闸门（:${_line_gate}）之前（:${_line_dispatch}）"
else
  bad "分派位置不对（dispatch=${_line_dispatch:-空} creds=${_line_creds:-空} gate=${_line_gate:-空}）"
fi

echo "== C. 复用主仓的链接方向 =="
# ★ 方向必须是「工作树 → 主仓」。反过来（主仓 → 工作树）会让主仓留下指向
#   临时目录的断链；临时目录被系统清理后，前端构建会在部署最末段才炸。
if grep -q '_dd_cwt_src="\$_dd_cwt_repo/\$_dd_cwt_rel"' "$WRAPPER" \
   && grep -q 'ln -s "\$_dd_cwt_src" "\$_dd_cwt_dir/\$_dd_cwt_rel"' "$WRAPPER"; then
  ok "符号链接方向为「工作树 → 主仓」（ln -s 主仓路径 工作树路径）"
else
  bad "符号链接方向不是「工作树 → 主仓」"
fi
# ★ 2026-12-23（12h 审计轮 D-05 修正）：★ 原判据是「文件内**提到了** ${rel}」
#   —— **恒真断言**（注释里提到就算过）⇒ 对「是否真的链了这个资源」零约束力。
#   ⇒ 改为**反向判据**：文件里不得再存在「把主仓的 node_modules 链过去」的**指示**。
#   （老头部说明正是那句「把主仓的 node_modules / web-mobile/node_modules /
#     .build-local 以符号链接指向主仓」—— 下一个维护者照它做就会把
#     8fb774d86b 修掉的 bug 加回来 ⇒ 注释与实现必须同口径。）
if grep -q '把主仓的 node_modules' "$WRAPPER" || grep -q '把主仓的 web-mobile/node_modules' "$WRAPPER"; then
  bad "文件里仍存在「把主仓的 node_modules 链过去」的指示 ⇒ 与实现（只链 .build-local）不一致 ⇒ 照做会把 8fb774d86b 修掉的 bug 加回来"
else
  ok "文件不含「把主仓的 node_modules 链过去」的指示（⇒ 与实现只链 .build-local 同口径）"
fi
# ★ **链接清单只允许 .build-local**：node_modules 若链过去，干净树里的
#   `pnpm install` 会穿透符号链接去**改写主仓**的 node_modules
#   （真机实测 2026-12-22：`Recreating /Users/.../web/node_modules`）⇒ 必须不链。
_link_list="$(grep -n 'for _dd_cwt_rel in' "$WRAPPER" | head -1 | cut -d: -f1)"
_link_line="$(sed -n "${_link_list}p" "$WRAPPER")"
if [[ "$_link_line" == *".build-local"* && "$_link_line" != *"node_modules"* ]]; then
  ok "链接清单只含 .build-local（不链 node_modules ⇒ 不改写主仓依赖）"
else
  bad "链接清单不对（应为 .build-local 且不含 node_modules）：${_link_line:-<空>}"
fi

echo "== D. 清理与失败路径 =="
if grep -q 'worktree remove --force' "$WRAPPER" && grep -q 'worktree prune' "$WRAPPER"; then
  ok "结束后清理工作树（worktree remove --force + prune）"
else
  bad "缺少工作树清理（worktree remove / prune）"
fi
if grep -q '|| _dd_cwt_rc=\$?' "$WRAPPER"; then
  ok "子 shell 返回码被兜住（set -e 下部署失败不会跳过清理）"
else
  bad "子 shell 返回码未兜住（部署失败会连清理一起跳过）"
fi
if grep -q 'exit "\$_dd_cwt_rc"' "$WRAPPER"; then
  ok "内层退出码原样透传给调用方"
else
  bad "内层退出码未透传"
fi
if grep -q 'git -C "\$_dd_cwt_repo" worktree add --detach "\$_dd_cwt_dir" HEAD' "$WRAPPER"; then
  ok "工作树按 detached HEAD 建（不含任何未提交改动）"
else
  bad "工作树不是按 detached HEAD 建"
fi

echo "== E. 文档与用法一致 =="
if grep -q 'DD_CLEAN_WORKTREE=1' "$WRAPPER"; then
  ok "文件内给出了 DD_CLEAN_WORKTREE=1 的用法说明"
else
  bad "缺少 DD_CLEAN_WORKTREE=1 的用法说明"
fi
# ★ 2026-12-22（中断演练后补）：部署**被中断**时，「跑完再清理」没机会执行 ⇒
#   临时工作树与 git worktree 登记双双残留（实测两次演练留下 2 目录 + 2 登记）
#   ⇒ 必须有 EXIT/TERM/INT trap 清理。
if grep -q "_dd_cwt_cleanup" "$WRAPPER" \
   && grep -q "trap '_dd_cwt_cleanup' EXIT" "$WRAPPER" \
   && grep -q "trap 'trap - TERM INT; _dd_cwt_cleanup; exit 143' TERM INT" "$WRAPPER"; then
  ok "中断时也会清理工作树（EXIT/TERM/INT trap）"
else
  bad "缺少中断时的清理 trap（工作树与 git 登记会残留）"
fi

echo "=========================================="
if [[ $FAIL -eq 0 ]]; then
  printf 'PASS: 干净工作树部署契约门（%d 项）\n' "$PASS"
  exit 0
fi
printf 'FAIL: %d 项失败（通过 %d）\n' "$FAIL" "$PASS" >&2
printf '失败项: %s\n' "${FAILED_NAMES[*]}" >&2
exit 1
