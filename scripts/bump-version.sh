#!/usr/bin/env bash
# =====================================================================
# scripts/bump-version.sh — 版本号统一管理（SSOT: version.json）
#
# 用法:
#   ./scripts/bump-version.sh                  # 自动 +1 build_seq
#   ./scripts/bump-version.sh --seq 945        # 强制设定值
#   ./scripts/bump-version.sh --dry-run        # 只打印，不写
#   source scripts/bump-version.sh             # 导出环境变量给上游用
#
# 维护的 3 个文件（保持 lockstep）:
#   version.json           (仓库根, 结构化)  **SSOT**
#   VERSION                (兼容旧 binary)   字符串格式
#   web/public/version.json (前端静态展示)
#   web/dist/version.json   (前端 build 产物)
#
# 历史:
#   - 2026-07-10 统一为 version.json 单一来源 (admin/misc.go 重构)
#     * 废弃：.deploy_seq / build_seq / 分散的环境变量
#     * 新增：env 变量 LLM_GATEWAY_VERSION_FILE 作为实例级 version.json 覆盖通道
#
# 计算规则:
#   git tag → <tag>
#   short git sha → <8 chars>
#   date → YYYYMMDD
#   seq → ★ **全局统一取号**（L434 轮，owner 决策 2026-12-16）★，实现在
#         scripts/deploy-seq-align.sh --allocate（本脚本只做委托 + 写文件）：
#     · **同一构建**（version.json 的 git_sha == 本次 HEAD）⇒ **复用**它的 build_seq
#       ⇒ 一个 commit 部署到 245/154/211 都拿**同一个号** ⇒ 不再「一个部署一个序号」。
#     · **新构建** ⇒ max(仓内 seq, 部署机 floor, **三端在役最高号**) + 1
#       ⇒ 序号在**整个 fleet** 上单调且唯一（★ 不再是机器级计数器 ★）。
#     · **探测不到任一端 ⇒ 拒绝取新号**（fail-closed）；唯一绕过是显式声明
#       `LLM_GATEWAY_BUILD_SEQ_FLEET_MAX=<n>`。
#     · 源码树脏（版本文件除外）时**不复用**——脏树打包内容与该 sha 的已部署内容
#       不同，同号同名会互相覆盖。
#     · --seq N 仍尊重：仅当 N > 自动值时覆盖（⇒ 运维声明的强制号）。
#
#   ★ 历史（★ 供对照，**均已被上面的新语义取代** ★）：
#     · 2026-09-19 工单曾定「每次编译都 +1」，理由是同代码重复部署会撞
#       deploy-seamless.sh upload_release 的「拒绝覆盖活跃 release」防线。
#       ★ 现在「同构建同号」是**要求**；撞防线时的出口是**显式 --seq**
#       （★ 不再靠「每次自动 +1」回避 ★）。
#     · 2026-09-26 的「机器级 floor」只防**同一部署机**上的并发撞号，跨环境不可比
#       （2026-11-06 实录：211=2957 vs 245/154=2938）⇒ ★ 已被 fleet 探测取代 ★；
#       floor 仍保留为**本机**兜底（并发双 checkout 场景）。
#
# 导出变量:
#   BUILD_VERSION / BUILD_GIT_TAG / BUILD_GIT_SHA /
#   BUILD_DATE / BUILD_SEQ / VERSION_STRING
# =====================================================================

set -euo pipefail

# 支持 bash 直接调用和 source 两种模式
if [[ -n "${BASH_SOURCE[0]:-}" ]]; then
  SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
else
  SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
fi
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$PROJECT_ROOT"

VERSION_FILE="$PROJECT_ROOT/VERSION"
VERSION_JSON="$PROJECT_ROOT/version.json"
WEB_PUBLIC_VERSION_JSON="$PROJECT_ROOT/web/public/version.json"
WEB_DIST_VERSION_JSON="$PROJECT_ROOT/web/dist/version.json"

# Windows 部署宿主（Git Bash + 原生 Windows python）：python3 -c 代码串内
# 嵌入的 $VERSION_JSON 若是 MSYS POSIX 形态（/z/...），MSYS 参数转换不覆盖
# 串内路径，native python 打不开 → CURRENT_SEQ 回退 0 → bump 产出 seq=1
# 击穿单调性。cygpath -m 转为 Z:/... 混合形态；macOS 无 cygpath 时原样回退。
if command -v cygpath >/dev/null 2>&1; then
  VERSION_JSON_PY="$(cygpath -m "$VERSION_JSON" 2>/dev/null || printf %s "$VERSION_JSON")"
else
  VERSION_JSON_PY="$VERSION_JSON"
fi

# ── 参数 ────────────────────────────────────────────────────────
TARGET_SEQ=""
DRY_RUN=false
while [[ $# -gt 0 ]]; do
  case "$1" in
    --seq)     TARGET_SEQ="$2"; shift 2 ;;
    --dry-run) DRY_RUN=true; shift ;;
    -h|--help) sed -n '2,34p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "bump-version: 未知参数 $1" >&2; exit 1 ;;
  esac
done

# ── 读取当前版本 ────────────────────────────────────────────────
[[ -f "$VERSION_JSON" ]] || { echo "bump-version: $VERSION_JSON 不存在" >&2; exit 1; }

# 用 python 解析 JSON (避免 grep 复杂正则多语言问题)
CURRENT_SEQ=$(python3 -c "import json; print(json.load(open('$VERSION_JSON_PY'))['build_seq'])" 2>/dev/null \
  || echo 0)
CURRENT_GIT_SHA=$(python3 -c "import json; print(json.load(open('$VERSION_JSON_PY')).get('git_sha',''))" 2>/dev/null \
  || echo "")
CURRENT_VERSION=$(python3 -c "import json; print(json.load(open('$VERSION_JSON_PY'))['version'])" 2>/dev/null \
  || echo "v0.0.0")

# git tag (e.g. "v2.4.1") — 这是 NEW_VERSION 的 tag 部分
# 跳过 archive/* / sr-* / release/* 等工作分支 tag；只有 semver 风格的
# X.Y.Z 才应当出现在 git_tag 字段。仓库同时存在 v 前缀（v2.4.1）与裸
# semver（2.5.x，2026-09 起）两种 tag，按版本号统一取最新 —— 此前 v 前缀
# 优先，遗留的 v2.5.0 会遮蔽后续裸 2.5.x，版本随每次 bump 回落（2026-09-05
# 部署 stamp 由 2.5.3 回退 2.5.0 即此因）。两种都缺失时仍回落 v0.0.0。
GIT_TAG=$(
  {
    git tag --list 'v[0-9]*.[0-9]*.[0-9]*'
    git tag --list '[0-9]*.[0-9]*.[0-9]*'
  } | awk '{ bare=$0; sub(/^v/, "", bare); print bare "\t" $0 }' \
    | sort -t. -k1,1n -k2,2n -k3,3n \
    | tail -n 1 | cut -f2
)
if [[ -z "$GIT_TAG" ]]; then
  GIT_TAG="v0.0.0"
fi
GIT_TAG_PATCH=$(echo "$GIT_TAG" | sed 's/^v//')   # "2.4.1"

# 新版本号
HEAD_SHA=$(git rev-parse --short=8 HEAD 2>/dev/null || echo "$CURRENT_GIT_SHA")
HEAD_DATE=$(date -u +%Y%m%d)

# build_seq = ★ **全局统一取号**（见下方「取号」段与文件头「计算规则」）★。
#
# ★ 被取代的两条旧策略（★ 留痕，勿再复活 ★）：
#   · 2026-09 中旬「git_sha/build_date 未变则保持原 seq」→ 2026-09-19 工单否决，
#     2026-12-16 **owner 重新采纳**（理由变了：现在要的是**跨环境同号对齐**，
#     而撞 upload_release「拒绝覆盖活跃 release」防线时的出口改为**显式 --seq**）。
#   · 2026-09-26「max(version.json, 机器级 floor) + 1」→ 机器级计数器跨环境不可比
#     （2026-11-06 实录：211=2957 vs 245/154=2938）⇒ ★ 基准升级为 fleet 在役最高号 ★。
#   ★ floor 仍保留为**本机**兜底（并发双 checkout 撞号），锁用 mkdir 原子语意
#     （POSIX 通用，macOS 无 flock(1)、Git Bash 同样可用），等待有界 15s，
#     持锁崩溃留下的 hold 目录 60s 后可被后来者安全接管 —— ★ 全部实现在
#     scripts/deploy-seq-align.sh 内（★ 单一临界区 ★）。

# ── 取号：★ 全局统一 ★（L434 轮：委托 scripts/deploy-seq-align.sh --allocate）──
#
#   ★ 语义（★ 2026-12-16 owner 决策 ★）：
#     · **同一构建**（仓内 version.json 的 git_sha == 本次 HEAD）⇒ **复用**它的
#       build_seq（★ 不 +1、不联网 ★）⇒ 一个 commit 部署到 245/154/211 都拿
#       **同一个号** ⇒ 不再「一个部署一个序号」。
#     · **新构建** ⇒ **全局统一 +1**：max(仓内 seq, 部署机 floor, 三端在役最高号) + 1。
#     · **探测不到任一端** ⇒ **拒绝取新号**（fail-closed）；唯一绕过是显式声明
#       `LLM_GATEWAY_BUILD_SEQ_FLEET_MAX=<n>`。
#     · ★ 源码树脏（版本文件除外）时**不复用**——脏树打包内容与该 sha 的已部署
#       内容不同，同号同名会互相覆盖。
#   ★ --seq N 语义不变：仅当 N > 自动值时覆盖（⇒ 运维声明的强制号，
#     也是「同一台机器重发同一构建」时的出口）。
#   ★ floor 的锁与读写**全部在 deploy-seq-align.sh 内**（单一临界区，不再两处各写一份）。
ALLOC_ARGS=(--allocate --build-sha "$HEAD_SHA")
if [[ -n "$TARGET_SEQ" ]]; then
  case "$TARGET_SEQ" in
    ''|*[!0-9]*) echo "bump-version: --seq 必须是数字，得到 '$TARGET_SEQ'" >&2; exit 1 ;;
  esac
  ALLOC_ARGS+=(--min-seq "$TARGET_SEQ")
fi
if [[ "$DRY_RUN" == "true" ]]; then
  ALLOC_ARGS+=(--dry-run)
fi

if ! NEW_SEQ="$(bash "$SCRIPT_DIR/deploy-seq-align.sh" "${ALLOC_ARGS[@]}")"; then
  echo "bump-version: ★ 全局取号失败（★ 见上方 deploy-seq-align 的说明 ★）⇒ 中止，不写任何版本文件" >&2
  exit 1
fi
case "$NEW_SEQ" in
  ''|*[!0-9]*) echo "bump-version: 取号结果非法 '$NEW_SEQ' ⇒ 中止" >&2; exit 1 ;;
esac
NEW_VERSION="${GIT_TAG_PATCH}-${HEAD_SHA}-${HEAD_DATE}-${NEW_SEQ}"
NOW_DATE=$(date -u +%Y-%m-%d)

echo "📌 bump-version"
echo "   current: seq=$CURRENT_SEQ version=$CURRENT_VERSION"
echo "   target:  seq=$NEW_SEQ version=$NEW_VERSION"
echo "   date:    $HEAD_DATE"

# ── dry-run 提前退出 ─────────────────────────────────────────────
if [[ "$DRY_RUN" == "true" ]]; then
  echo "   [dry-run] 不写文件"
  return 2>/dev/null || exit 0
fi

# ── 写文件 (SSOT: version.json) ──────────────────────────────────
write_version_files() {
  # 1. VERSION (兼容旧 binary)
  printf '%s\n' "$NEW_VERSION" > "$VERSION_FILE"

  # 2-4. JSON 三个 (结构化)
  python3 - "$VERSION_JSON" "$WEB_PUBLIC_VERSION_JSON" "$WEB_DIST_VERSION_JSON" \
    "$NEW_VERSION" "$NEW_SEQ" "$HEAD_SHA" "$HEAD_DATE" <<'PY'
import json, sys, os
vjson, wp_vjson, wd_vjson, version, seq, sha, date = sys.argv[1:]
data = {
  "version": version,
  "git_tag": version.split("-")[0],
  "git_sha": sha,
  "build_seq": int(seq),
  "build_date": date,
  "module": "llm-gateway-go",
}
out = json.dumps(data, indent=2) + "\n"
for p in [vjson, wp_vjson, wd_vjson]:
    os.makedirs(os.path.dirname(p), exist_ok=True)
    with open(p, "w") as f: f.write(out)
PY
}

write_version_files
echo "✅ 已更新 4 个版本文件 (SSOT: version.json)"
echo "   - $VERSION_JSON (后端 SSOT)"
echo "   - $VERSION_FILE (兼容旧 binary)"
echo "   - $WEB_PUBLIC_VERSION_JSON (前端静态)"
echo "   - $WEB_DIST_VERSION_JSON (前端构建产物)"
echo ""
echo "📦 部署时只需上传 version.json 到服务器即可"
echo "   scp version.json root@154:/opt/llm-gateway-go/version.json"

# ── 导出变量 ────────────────────────────────────────────────────
BUILD_VERSION="$GIT_TAG_PATCH"
BUILD_GIT_TAG="$GIT_TAG"
BUILD_GIT_SHA="$HEAD_SHA"
BUILD_DATE="$HEAD_DATE"
BUILD_SEQ="$NEW_SEQ"
VERSION_STRING="$NEW_VERSION"
export BUILD_VERSION BUILD_GIT_TAG BUILD_GIT_SHA BUILD_DATE BUILD_SEQ VERSION_STRING
