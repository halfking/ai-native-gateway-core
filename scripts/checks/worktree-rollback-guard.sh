#!/usr/bin/env bash
# =====================================================================
# scripts/checks/worktree-rollback-guard.sh
# —— 「工作树/索引被整体回滚 + 版本回退」探测门（★ 2026-12-27 L509／第 377 轮 ★）
#
# ★★ 为什么要有这道门（★ 12h 修订审计 F6，P3 ★★）★★
#
#   本仓曾出现：`llm-gateway-go` 的**索引树与工作树整体等于上游旧提交**的树
#   （`git status` 呈现 54 个文件已暂存、`VERSION` 随之从 `…-3564` 回退到
#   `…-3556`）。任何 `git checkout <旧提交> -- .` / `git read-tree` / 误用
#   stash 都会造出同款形态 ⇒ ★ 而此前**没有任何门**会喊一声 ★。
#
# ★★ 三道判据（★ 全部只读裁决、★ 不改工作树/索引 ★）★★
#
#   ① **整树快照回退**：`git write-tree` ≠ `HEAD^{tree}`、★ 且该树逐字等于
#      HEAD 的某个祖先提交的树 ⇒ BLOCKED（★ 报出那个旧提交 ★）。
#   ② **部分回退（近窗祖先）**：`git checkout <旧提交> -- .` 形态 ——
#      索引树与某个近窗祖先 C 相比**只有「新增路径」**（★ 没有修改/删除 ★）、
#      且所有已暂存路径在 C 中都存在 ⇒ ★ 说明索引把 C 存在的文件整体退回成了
#      C 的内容 ⇒ BLOCKED。★ 近窗大小可用环境变量
#      `WORKTREE_ROLLBACK_GUARD_WINDOW` 覆盖（默认 200）。
#      ★ 为什么需要它：★ `VERSION` 只在发布提交才变（★ 实测近 79 个提交同版本 ★）
#      ⇒ ★ 同版本窗口内的部分回退、★ 版本单调性臂**抓不到** ★。
#   ③ **版本单调性**：`VERSION` / `version.json` 的 build_seq（版本尾部数字）
#      在工作树与索引中都**不允许小于 HEAD 的同文件值**（★ 只许前进 ★）；
#      HEAD 有而工作树/索引缺失也算回退。★ 解析失败 ⇒ WARN（不拦，避免误伤）。
#
# ★★ 副作用说明 ★★：判据 ①/② 调用 `git write-tree` ⇒ ★ 可能向对象库写入新的
#   tree 对象 ★（★ 不改索引、不改工作树 ★）；其余命令全部只读。
#
# ★★ 口径 ★★：操作对象＝**调用者所在的 git 工作树**（`git rev-parse
#   --show-toplevel`）⇒ ★ 测试可在临时仓里跑、★ 不裁决脚本自身所在的仓 ★。
#
# 用法：
#   bash scripts/checks/worktree-rollback-guard.sh
#   WORKTREE_ROLLBACK_GUARD_WINDOW=500 bash scripts/checks/worktree-rollback-guard.sh
#   bash scripts/checks/worktree-rollback-guard.sh --help
#
# 退出码：
#   0 = 通过（无整树/部分回退、版本未回退）
#   1 = 拦下（检测到回滚形态或版本回退）
#   2 = 用法/环境错误（非 git 工作树、HEAD 不存在、未知参数）
# =====================================================================
set -uo pipefail

usage() {
  awk 'NR>1 && /^set -uo/{exit} NR>1' "$0"
}

while [ $# -gt 0 ]; do
  case "$1" in
    -h|--help) usage; exit 0 ;;
    *) echo "worktree-rollback-guard: 未知参数: $1" >&2; exit 2 ;;
  esac
done

if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  echo "worktree-rollback-guard: ERROR — 当前目录不是 git 工作树" >&2
  exit 2
fi

REPO="$(git rev-parse --show-toplevel 2>/dev/null || true)"
if [ -z "$REPO" ]; then
  echo "worktree-rollback-guard: ERROR — 无法定位仓库根" >&2
  exit 2
fi
cd "$REPO" || exit 2

if ! git rev-parse --verify -q HEAD >/dev/null 2>&1; then
  echo "worktree-rollback-guard: ERROR — 仓库没有 HEAD 提交" >&2
  exit 2
fi

HEAD_TREE="$(git rev-parse 'HEAD^{tree}' 2>/dev/null || true)"
if [ -z "$HEAD_TREE" ]; then
  echo "worktree-rollback-guard: ERROR — 无法读取 HEAD^{tree}" >&2
  exit 2
fi

WRITE_TREE="$(git write-tree 2>/dev/null || true)"
if [ -z "$WRITE_TREE" ]; then
  echo "worktree-rollback-guard: BLOCKED — git write-tree 失败（索引存在未合并冲突？）"
  exit 1
fi

TMPD="$(mktemp -d)"
trap 'rm -rf "$TMPD"' EXIT
BLOCKS="$TMPD/blocks.txt"
WARNS="$TMPD/warns.txt"
: > "$BLOCKS"
: > "$WARNS"

add_block() { printf '%s\n' "$1" >> "$BLOCKS"; }
add_warn()  { printf '%s\n' "$1" >> "$WARNS"; }

# ── ① 整树快照回退 ──────────────────────────────────────────────────────
EXACT_HIT=""
if [ "$WRITE_TREE" != "$HEAD_TREE" ]; then
  EXACT_HIT="$(git log --format='%T %H' HEAD 2>/dev/null | awk -v t="$WRITE_TREE" '!found && $1 == t { print $2; found = 1 }')"
  if [ -n "$EXACT_HIT" ]; then
    EXACT_SUBJ="$(git log -1 --format='%h %s' "$EXACT_HIT" 2>/dev/null || true)"
    add_block "整树快照回退：git write-tree（${WRITE_TREE:0:10}）逐字等于祖先提交 ${EXACT_SUBJ} 的树（★ git checkout/read-tree 或 stash 误用所致？）"
  fi
fi

# ── ② 部分回退（近窗祖先，★ checkout <old> -- . 形态 ★）────────────────
if [ -z "$EXACT_HIT" ] && [ "$WRITE_TREE" != "$HEAD_TREE" ]; then
  STAGED_FILE="$TMPD/staged.txt"
  if ! git diff --cached --name-only HEAD > "$STAGED_FILE" 2>/dev/null; then
    : > "$STAGED_FILE"
  fi
  if [ -s "$STAGED_FILE" ]; then
    WINDOW="${WORKTREE_ROLLBACK_GUARD_WINDOW:-200}"
    case "$WINDOW" in
      ''|*[!0-9]*) WINDOW=200 ;;
      0) WINDOW=200 ;;
    esac
    ANC_FILE="$TMPD/ancestors.txt"
    git log --format='%T %H' -n $((WINDOW + 1)) HEAD 2>/dev/null | awk 'NR > 1' > "$ANC_FILE"
    PARTIAL_HIT=""
    while read -r C_TREE C_SHA; do
      [ -n "$C_TREE" ] || continue
      [ -n "$C_SHA" ] || continue
      MDT="$(git diff --name-only --diff-filter=MDT "$C_TREE" "$WRITE_TREE" 2>/dev/null || true)"
      if [ -n "$MDT" ]; then
        continue
      fi
      C_LIST="$TMPD/c_list.txt"
      if ! git ls-tree -r --name-only "$C_TREE" > "$C_LIST" 2>/dev/null; then
        continue
      fi
      MISSING="$(grep -Fxv -f "$C_LIST" "$STAGED_FILE" 2>/dev/null || true)"
      if [ -z "$MISSING" ]; then
        PARTIAL_HIT="$C_SHA"
        break
      fi
    done < "$ANC_FILE"
    if [ -n "$PARTIAL_HIT" ]; then
      PARTIAL_SUBJ="$(git log -1 --format='%h %s' "$PARTIAL_HIT" 2>/dev/null || true)"
      add_block "部分回退（近窗 ${WINDOW} 祖先）：索引树与祖先提交 ${PARTIAL_SUBJ} 相比只多出 C 中不存在的路径、★ 且已暂存路径全部退回成 C 的内容（★ checkout <old> -- . 形态 ★）"
    fi
  fi
fi

# ── ③ 版本单调性（★ VERSION / version.json ★）──────────────────────────
seq_of_version_file() {
  awk -F- 'NF > 1 { s = $NF; gsub(/[[:space:]]/, "", s); if (s ~ /^[0-9]+$/) print s }'
}

seq_of_version_json() {
  awk '
    match($0, /"build_seq"[[:space:]]*:[[:space:]]*[0-9]+/) {
      s = substr($0, RSTART, RLENGTH)
      gsub(/[^0-9]/, "", s)
      print s
      exit
    }'
}

for VF in VERSION version.json; do
  if ! git cat-file -e "HEAD:${VF}" 2>/dev/null; then
    continue
  fi
  HEAD_TEXT="$(git show "HEAD:${VF}" 2>/dev/null || true)"
  if [ "$VF" = "VERSION" ]; then
    HEAD_SEQ="$(printf '%s\n' "$HEAD_TEXT" | seq_of_version_file)"
  else
    HEAD_SEQ="$(printf '%s\n' "$HEAD_TEXT" | seq_of_version_json)"
  fi
  if [ -z "$HEAD_SEQ" ]; then
    add_warn "${VF}：HEAD 的 build_seq 无法解析 ⇒ 跳过该文件的单调性断言"
    continue
  fi

  # 工作树（磁盘）版本
  if [ ! -f "$VF" ]; then
    add_block "版本文件缺失（HEAD 存在）：${VF} 在工作树中不存在"
  else
    DISK_TEXT="$(cat "$VF" 2>/dev/null || true)"
    if [ "$VF" = "VERSION" ]; then
      DISK_SEQ="$(printf '%s\n' "$DISK_TEXT" | seq_of_version_file)"
    else
      DISK_SEQ="$(printf '%s\n' "$DISK_TEXT" | seq_of_version_json)"
    fi
    if [ -z "$DISK_SEQ" ]; then
      add_warn "${VF}（工作树）：build_seq 无法解析 ⇒ 跳过单调性断言"
    elif [ "$DISK_SEQ" -lt "$HEAD_SEQ" ]; then
      add_block "版本回退：${VF}（工作树）build_seq ${DISK_SEQ} < HEAD ${HEAD_SEQ}（★ 版本号只许前进 ★）"
    fi
  fi

  # 索引版本
  if ! git cat-file -e ":${VF}" 2>/dev/null; then
    add_block "版本文件缺失（HEAD 存在）：${VF} 在索引中不存在（★ 已暂存删除？★）"
  else
    IDX_TEXT="$(git show ":${VF}" 2>/dev/null || true)"
    if [ "$VF" = "VERSION" ]; then
      IDX_SEQ="$(printf '%s\n' "$IDX_TEXT" | seq_of_version_file)"
    else
      IDX_SEQ="$(printf '%s\n' "$IDX_TEXT" | seq_of_version_json)"
    fi
    if [ -z "$IDX_SEQ" ]; then
      add_warn "${VF}（索引）：build_seq 无法解析 ⇒ 跳过单调性断言"
    elif [ "$IDX_SEQ" -lt "$HEAD_SEQ" ]; then
      add_block "版本回退：${VF}（索引）build_seq ${IDX_SEQ} < HEAD ${HEAD_SEQ}（★ 版本号只许前进 ★）"
    fi
  fi
done

if [ -s "$WARNS" ]; then
  while IFS= read -r WLINE; do
    echo "worktree-rollback-guard: WARN — ${WLINE}"
  done < "$WARNS"
fi

if [ -s "$BLOCKS" ]; then
  while IFS= read -r BLINE; do
    echo "worktree-rollback-guard: BLOCKED — ${BLINE}"
  done < "$BLOCKS"
  echo "worktree-rollback-guard: BLOCKED — 检测到回滚形态或版本回退 ⇒ ★ 禁止据此进入部署流程 ★"
  exit 1
fi

echo "worktree-rollback-guard: PASS — 无整树/近窗部分回退、版本号未回退"
exit 0
