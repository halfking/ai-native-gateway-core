#!/usr/bin/env bash
# =====================================================================
# scripts/deploy-seq-align.sh — 全局统一 build_seq 取号（L434 轮重写）
# =====================================================================
#
# ★ 语义（★ 2026-12-16 owner 决策 ★）
#
#   ① ★ **同一构建 ⇒ 同一个序号**★：一个 commit 部署到多少台机器都复用同一个号
#      ⇒ 不再「一个部署一个序号」。
#   ② ★ **新构建 ⇒ 全局统一 +1**★：新号 = max(仓内 version.json、部署机 floor、
#      三端在役最高号) + 1 ⇒ 序号在**整个 fleet** 上单调且唯一。
#   ③ ★ **探测不到就拒绝取新号**★（fail-closed）：拿不到任一端在役现状就无法
#      保证全局唯一 ⇒ 拒绝；★ 唯一绕过 = 显式给值 ★
#      `LLM_GATEWAY_BUILD_SEQ_FLEET_MAX=<n>`（★ 运维声明，脚本会打印声明 ★）。
#
# ★ 「同一构建」怎么判（★ 两个来源 ★）
#
#   · **本仓快速路径**：仓内 version.json 的 git_sha == 本次构建 sha ⇒ 直接复用
#     它的 build_seq ⇒ ★ 不联网 ★（★ 第二台机器的部署不依赖探测 ★）。
#   · **fleet 复用**：任一端已有在役 release 的 sha8 == 本次构建 sha ⇒ 复用它的号
#     ⇒ 即使从**全新 checkout** 部署，也能拿到与已部署端**同一个号**。
#   · ★ 两者都要求**源码树干净**（除版本文件外无改动）★ ⇒ 工作树脏时**不复用**
#     （脏树打包出来的 bundle 与该 sha 的已部署内容不同 ⇒ 同号同名会覆盖）。
#
# ★ 211 的在役身份在哪（★ 2026-12-16 实测修正 ★）
#
#   ★ 旧实现只读 `/opt/llm-gateway-go/releases` 与目标机 floor ⇒
#     ★ 实测 211 上**没有 releases 目录、没有 current 软链**★（`/opt/llm-gateway-go`
#     下只有 backups）⇒ 旧探测对 211 实际只拿到 floor，而 floor 是「最后一次取号」
#     不是「在役」⇒ 211 部署失败时会**高估**、回滚后会**错位**。
#   ★ 211 的在役身份在**槽位版本文件**：`<DD_GW_DATA_ROOT>/version/{a,b}.json`
#     （实测 `/opt/kaixuan/data/llm-gateway/version/a.json` ⇒
#       version=2.6.21-0d31fb06-20261215-3453 / git_sha=0d31fb06 / build_seq=3453）
#     ⇒ 本脚本对 211 读**槽位版本文件**（＋ floor ＋ releases 目录若存在）。
#
# ★ 用法
#   bash scripts/deploy-seq-align.sh --probe                 # 人读：三端现状
#   bash scripts/deploy-seq-align.sh --fleet-max             # 机读：fleet 最高号
#   bash scripts/deploy-seq-align.sh --find-build <sha8>     # 机读：该构建已有的号（无则 rc=1）
#   bash scripts/deploy-seq-align.sh --allocate --build-sha <sha8> [--min-seq N] [--dry-run]
#   bash scripts/deploy-seq-align.sh --target 3455           # 兼容保留：能否被采纳
#   bash scripts/deploy-seq-align.sh --prepare 3455          # ★ 已废弃（见下）
#
# ★ --prepare 为什么废弃：它的作用是「把 floor 降下去，好让第二次部署拿到同一个号」。
#   ★ 现在「同构建复用」是**内建语义**、不需要动 floor ⇒ 而降 floor 会破坏单调性
#   ⇒ 本模式保留仅为兼容旧调用，**打印废弃告警且不再改写 floor**。
#
# ★ 退出码：0 成功；1 用法/参数错；2 前置条件不满足；3 探测不完整（fail-closed）。
# =====================================================================

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

# ── 机器级 floor 计数器（★ 与 bump-version.sh 同一口径 ★）──
SEQ_FLOOR_DIR="${LLM_GATEWAY_BUILD_SEQ_FLOOR_DIR:-$HOME/.llm-gateway-go}"
SEQ_FLOOR_FILE="$SEQ_FLOOR_DIR/build_seq.floor"
SEQ_FLOOR_HOLD="$SEQ_FLOOR_DIR/build_seq.hold"

# ── 各环境探测口径 ──
PROBE_SSH_245="${SEQ_ALIGN_SSH_245:-root@8.136.114.245}"
PROBE_SSH_245_PORT="${SEQ_ALIGN_SSH_245_PORT:-25022}"
PROBE_SSH_154="${SEQ_ALIGN_SSH_154:-root@47.97.111.154}"
PROBE_SSH_154_PORT="${SEQ_ALIGN_SSH_154_PORT:-25022}"
PROBE_SSH_211="${SEQ_ALIGN_SSH_211:-211}"
REMOTE_ROOT="${SEQ_ALIGN_REMOTE_ROOT:-/opt/llm-gateway-go}"
# ★ 211 的数据根（与 scripts/deploy-seamless-docker.sh:84 同一默认值）★
DD_GW_DATA_ROOT="${DD_GW_DATA_ROOT:-/opt/kaixuan/data/llm-gateway}"
PROBE_TIMEOUT="${SEQ_ALIGN_PROBE_TIMEOUT:-40}"

usage() {
  sed -n '2,60p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
  exit 1
}

# ── 远端只读探测 ────────────────────────────────────────────────
#
# ★ 2026-12-21（L445 轮）：本文件原先**直接**调 GNU `timeout`——
# ★ 而 `timeout` 属 coreutils、**macOS 上不存在**（只有 `gtimeout`）★★
# ⇒ ★ 在 macOS 上探测三端时，`timeout "$PROBE_TIMEOUT" ssh …` 整条命令
#   **因「command not found」而失败** ⇒ ★ 三端**全部**被读成「读不到」★
#   ⇒ ★ 触发 fail-closed 的「探测不完整 ⇒ 拒绝取新号」★
#   ⇒ ★ **症状**：211 部署在 macOS 上**永远取不到新 build 号**，
#   除非显式声明 fleet 最高号（运维声明语义）★★
#
# ★ 仓内已有同款降级范式（scripts/deploy-local-lib.sh 的 `_dl_timeout`、
#   scripts/deploy-pre-gate.sh 的三级降级）⇒ ★ 本文件**照抄同款**★
#   降级顺序：timeout → gtimeout（macOS coreutils）→ 纯 bash 看门狗。
#   ★ 最后一级**不能**退化成「直接跑」：调用方要的就是别被卡死的 ssh 拖住 ★
#
# ★ 纯 bash 看门狗的语义与 GNU timeout 一致：只对**直接子进程**发信号；
#   超时统一返回 124（GNU timeout 的约定）★
_dsa_have() { command -v "$1" >/dev/null 2>&1; }

_dsa_timeout() {
  local deadline pid rc=0 dur="$1"
  deadline=$(( $(date +%s) + dur ))
  shift
  if _dsa_have timeout; then
    timeout "$dur" "$@"
    return $?
  fi
  if _dsa_have gtimeout; then
    gtimeout "$dur" "$@"
    return $?
  fi
  "$@" &
  pid=$!
  while kill -0 "$pid" 2>/dev/null; do
    if (( $(date +%s) >= deadline )); then      kill -TERM "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
      return 124
    fi
    sleep 0.2
  done
  wait "$pid" 2>/dev/null
  rc=$?
  return $rc
}

# probe_remote_entries <ssh目标> <端口> <env名>
#   stdout：每行 "<seq> <sha8|->"（在役/已存在的 release 与槽位版本）
#   末行固定哨兵 __OK__ ⇒ 没看到哨兵 = 读不到（fail-closed 的判据）
probe_remote_entries() {
  local host="$1" port="$2" env="$3" out=""
  local remote_cmd
  if [[ "$env" == "211" ]]; then
    # ★ 211：槽位版本文件是权威在役身份；releases 目录可能不存在；floor 兜底
    # ★ releases 目录两条规则都出：① 带 8 位 sha 的 ⇒ 可用于「同构建复用」判定；
    #   ② 任意 <数字>-* 形态 ⇒ 只参与 fleet_max（★ 防止目录名形态不同导致漏计 ★）。
    remote_cmd="set +e
ls -1 '$REMOTE_ROOT/releases' 2>/dev/null | sed -n -e 's/^\\([0-9]\\+\\)-\\([0-9a-f]\\{8\\}\\)\$/\\1 \\2/p' -e 's/^\\([0-9]\\+\\)-.*\$/\\1 -/p'
for f in '$DD_GW_DATA_ROOT'/version/*.json; do
  [ -f \"\$f\" ] || continue
  python3 -c 'import json,sys
try:
    d=json.load(open(sys.argv[1]))
except Exception:
    sys.exit(0)
print(int(d.get(\"build_seq\") or 0), (d.get(\"git_sha\") or \"-\")[:8])' \"\$f\" 2>/dev/null
done
v=\$(cat /root/.llm-gateway-go/build_seq.floor 2>/dev/null || echo '')
case \"\$v\" in ''|*[!0-9]*) : ;; *) echo \"\$v -\" ;; esac
echo __OK__"
  else
    remote_cmd="set +e
ls -1 '$REMOTE_ROOT/releases' 2>/dev/null | sed -n -e 's/^\\([0-9]\\+\\)-\\([0-9a-f]\\{8\\}\\)\$/\\1 \\2/p' -e 's/^\\([0-9]\\+\\)-.*\$/\\1 -/p'
echo __OK__"
  fi

  if [[ "$env" == "211" || "$port" == "22" ]]; then
    out="$(_dsa_timeout "$PROBE_TIMEOUT" ssh -o BatchMode=yes -o ConnectTimeout=10 "$host" "$remote_cmd" 2>/dev/null || true)"
  else
    out="$(_dsa_timeout "$PROBE_TIMEOUT" ssh -o BatchMode=yes -o ConnectTimeout=10 -p "$port" "$host" "$remote_cmd" 2>/dev/null || true)"
  fi
  printf '%s\n' "$out"
}

# ── 汇总三端 ────────────────────────────────────────────────────
# 设置全局：FLEET_ENTRIES（"env seq sha" 行）、FLEET_MAX、FLEET_UNREADABLE（空格分隔环境名）
collect_fleet() {
  FLEET_ENTRIES=""
  FLEET_MAX=0
  FLEET_UNREADABLE=""

  local override="${LLM_GATEWAY_BUILD_SEQ_FLEET_MAX:-}"
  if [[ -n "$override" ]]; then
    case "$override" in
      ''|*[!0-9]*) echo "deploy-seq-align: LLM_GATEWAY_BUILD_SEQ_FLEET_MAX 必须是数字，得到 '$override'" >&2; exit 1 ;;
    esac
    FLEET_MAX="$override"
    FLEET_DECLARED=1
    echo "★ 运维声明 fleet 最高号 = ${override}（★ 跳过三端探测 ★）★" >&2
    return 0
  fi
  FLEET_DECLARED=0

  local env host port raw
  for env in 245 154 211; do
    case "$env" in
      245) host="$PROBE_SSH_245"; port="$PROBE_SSH_245_PORT" ;;
      154) host="$PROBE_SSH_154"; port="$PROBE_SSH_154_PORT" ;;
      211) host="$PROBE_SSH_211"; port="22" ;;
    esac
    raw="$(probe_remote_entries "$host" "$port" "$env")"
    # ★ 哨兵判据用**纯 bash**取末行（★ 不用 `printf | grep -q` ★）：
    #   本脚本开了 `set -o pipefail`，而 `grep -q` 命中即退出会关管道 ⇒
    #   `printf` 收到 SIGPIPE ⇒ 整条管道非零 ⇒ 会被误判成「读不到」⇒ fail-closed 误报。
    #   （★ 这正是仓内 pipefail 台账要抓的形态 ★）
    local last_line="${raw##*$'\n'}"
    if [[ "$last_line" != "__OK__" ]]; then
      FLEET_UNREADABLE="$FLEET_UNREADABLE $env"
      continue
    fi
    local line seq sha
    while read -r seq sha; do
      [[ -n "${seq:-}" ]] || continue
      case "$seq" in ''|*[!0-9]*) continue ;; esac
      FLEET_ENTRIES="${FLEET_ENTRIES}${env} ${seq} ${sha:--}
"
      if (( seq > FLEET_MAX )); then FLEET_MAX="$seq"; fi
    done <<< "$raw"
  done
}

require_fleet_readable() {
  if [[ -n "$FLEET_UNREADABLE" ]]; then
    cat >&2 <<EOF
deploy-seq-align: ★ 探测不完整 ⇒ 拒绝取新号（fail-closed）★
  读不到的环境：$FLEET_UNREADABLE
  ★ 拿不到任一端在役现状就无法保证「同序号不同构建」不发生 ⇒ 拒绝取新号。
  ★ 出路（★ 三选一 ★）：
    ① 修好 ssh 连通性后重跑；
    ② 显式声明 fleet 最高号：LLM_GATEWAY_BUILD_SEQ_FLEET_MAX=<n>（★ 运维声明，脚本会打印 ★）；
    ③ 显式给号：--seq <n> / DD_BUILD_SEQ=<n>（★ 走的是「运维声明」语义 ★）。
  ★ 注意：「同一构建复用旧号」这条路径**不需要探测**，不受本拒绝影响。
EOF
    exit 3
  fi
}

# ── floor 锁（mkdir 原子语义，与 bump-version.sh 同形）──────────
seq_floor_acquire() {
  local waited=0 ts now
  while ! mkdir "$SEQ_FLOOR_HOLD" 2>/dev/null; do
    ts=$(cat "$SEQ_FLOOR_HOLD/ts" 2>/dev/null || echo 0)
    now=$(date +%s)
    if (( now - ts > 60 )); then
      rm -rf "$SEQ_FLOOR_HOLD" 2>/dev/null || true
      continue
    fi
    sleep 0.1
    waited=$((waited + 1))
    if (( waited > 150 )); then
      echo "deploy-seq-align: floor 锁等待超时，本次退回无 floor 模式（撞号防护失效，不阻塞）" >&2
      return 1
    fi
  done
  date +%s > "$SEQ_FLOOR_HOLD/ts" 2>/dev/null || true
  return 0
}

seq_floor_release() { rm -rf "$SEQ_FLOOR_HOLD" 2>/dev/null || true; }

seq_floor_read() {
  local v
  v=$(cat "$SEQ_FLOOR_FILE" 2>/dev/null) || v=0
  case "$v" in ''|*[!0-9]*) v=0 ;; esac
  printf '%s' "$v"
}

local_version_seq() {
  python3 -c "import json;print(json.load(open('$REPO_ROOT/version.json')).get('build_seq',0))" 2>/dev/null || echo 0
}

local_version_sha() {
  python3 -c "import json;print((json.load(open('$REPO_ROOT/version.json')).get('git_sha') or '')[:8])" 2>/dev/null || echo ""
}

# ★ 源码树脏 ⇒ 不复用（脏树打包内容与该 sha 的已部署内容不同）★
tree_is_source_dirty() {
  local out
  if ! git -C "$REPO_ROOT" rev-parse --git-dir >/dev/null 2>&1; then
    return 0   # 不是 git 树 ⇒ 保守判脏 ⇒ 不复用
  fi
  out="$(git -C "$REPO_ROOT" status --porcelain --untracked-files=no -- . \
    ':(exclude)VERSION' ':(exclude)version.json' \
    ':(exclude)web/public/version.json' ':(exclude)web/dist/version.json' 2>/dev/null || true)"
  [[ -n "$out" ]]
}

# ── --probe ─────────────────────────────────────────────────────
cmd_probe() {
  local local_floor local_version local_sha
  local_floor="$(seq_floor_read)"
  local_version="$(local_version_seq)"
  local_sha="$(local_version_sha)"

  echo "=== 本机（部署机）==="
  echo "  floor 文件        : $SEQ_FLOOR_FILE"
  echo "  floor 值          : $local_floor"
  echo "  version.json seq  : $local_version"
  echo "  version.json sha  : ${local_sha:-（空）}"

  collect_fleet
  echo "=== 远端（在役身份）==="
  if [[ -n "$FLEET_ENTRIES" ]]; then
    local line
    while IFS= read -r line; do
      [[ -n "$line" ]] || continue
      printf '  %s\n' "$line"
    done <<< "$FLEET_ENTRIES"
  else
    echo "  （无条目）"
  fi
  if [[ -n "$FLEET_UNREADABLE" ]]; then
    echo "  ★ 读不到的环境：$FLEET_UNREADABLE"
  fi
  echo "=== fleet 最高号（★ 取号基准 ★）==="
  echo "  fleet_max : $FLEET_MAX$([[ "$FLEET_DECLARED" == 1 ]] && echo '（运维声明）')"
  echo "  ⇒ 新构建的目标号 = $((FLEET_MAX + 1))"
  if [[ -n "$FLEET_UNREADABLE" ]]; then
    echo "  ★ 探测不完整 ⇒ 取新号会被拒绝（fail-closed）"
  fi
}

# ── --fleet-max ─────────────────────────────────────────────────
cmd_fleet_max() {
  collect_fleet
  require_fleet_readable
  printf '%s\n' "$FLEET_MAX"
}

# ── --find-build <sha8> ─────────────────────────────────────────
cmd_find_build() {
  local want="$1"
  [[ "$want" =~ ^[0-9a-fA-F]{8}$ ]] || { echo "build sha 必须是 8 位十六进制，得到 '$want'" >&2; exit 1; }
  collect_fleet
  require_fleet_readable
  local best=0 env seq sha
  while read -r env seq sha; do
    [[ -n "${seq:-}" ]] || continue
    [[ "$sha" == "$want" ]] || continue
    if (( seq > best )); then best="$seq"; fi
  done <<< "$FLEET_ENTRIES"
  if (( best == 0 )); then
    echo "deploy-seq-align: fleet 里没有 sha8=$want 的在役构建" >&2
    exit 1
  fi
  printf '%s\n' "$best"
}

# ── --allocate --build-sha <sha8> [--min-seq N] [--dry-run] ─────
#   ★ 取号决策的唯一入口（bump-version.sh 与 211 的 --via 路径都走这里）★
cmd_allocate() {
  local build_sha="$1" min_seq="$2" dry_run="$3"
  local local_seq local_sha dirty=0
  local_seq="$(local_version_seq)"
  local_sha="$(local_version_sha)"
  case "$local_seq" in ''|*[!0-9]*) local_seq=0 ;; esac

  if tree_is_source_dirty; then dirty=1; fi

  # ① 本仓快速路径：同一个构建已经取过号 ⇒ 复用（★ 不联网 ★）
  if [[ -n "$build_sha" && "$dirty" == 0 && "$local_sha" == "$build_sha" ]] && (( local_seq > 0 )); then
    if (( min_seq > local_seq )); then
      _floor_advance "$min_seq" "$dry_run"
      echo "★ 复用本仓已取号 ${local_seq}，但 --min-seq ${min_seq} 更高 ⇒ 实得 ${min_seq} ★" >&2
      printf '%s\n' "$min_seq"
      return 0
    fi
    echo "★ 同一构建（sha8=${build_sha}）⇒ 复用本仓已取号 ${local_seq}（★ 不探测、不 +1 ★）★" >&2
    printf '%s\n' "$local_seq"
    return 0
  fi
  if [[ "$dirty" == 1 && -n "$build_sha" && "$local_sha" == "$build_sha" ]]; then
    echo "★ 源码树有改动（版本文件除外）⇒ 不复用 ${local_seq}，按新构建取号 ★" >&2
  fi

  # ② fleet 复用：任一端已在役同一个 sha ⇒ 复用它的号
  collect_fleet
  require_fleet_readable
  local found=0 env seq sha
  if [[ -n "$build_sha" && "$dirty" == 0 ]]; then
    while read -r env seq sha; do
      [[ -n "${seq:-}" ]] || continue
      [[ "$sha" == "$build_sha" ]] || continue
      if (( seq > found )); then found="$seq"; fi
    done <<< "$FLEET_ENTRIES"
  fi
  if (( found > 0 )); then
    if (( min_seq > found )); then
      _floor_advance "$min_seq" "$dry_run"
      echo "★ fleet 已有该构建的号 ${found}，但 --min-seq ${min_seq} 更高 ⇒ 实得 ${min_seq} ★" >&2
      printf '%s\n' "$min_seq"
      return 0
    fi
    echo "★ fleet 已有同一构建（sha8=${build_sha}）在役 ⇒ 复用 ${found}（★ 不 +1 ★）★" >&2
    printf '%s\n' "$found"
    return 0
  fi

  # ③ 新构建：全局统一 +1（锁内读-算-写 floor）
  local base new
  if mkdir -p "$SEQ_FLOOR_DIR" 2>/dev/null && [[ -w "$SEQ_FLOOR_DIR" ]] && seq_floor_acquire; then
    base="$local_seq"
    local fl; fl="$(seq_floor_read)"
    if (( fl > base )); then base="$fl"; fi
    if (( FLEET_MAX > base )); then base="$FLEET_MAX"; fi
    new=$((base + 1))
    if (( min_seq > new )); then new="$min_seq"; fi
    if [[ "$dry_run" != "true" ]]; then
      printf '%s\n' "$new" > "$SEQ_FLOOR_FILE" 2>/dev/null || true
    fi
    seq_floor_release
  else
    base="$local_seq"
    if (( FLEET_MAX > base )); then base="$FLEET_MAX"; fi
    new=$((base + 1))
    if (( min_seq > new )); then new="$min_seq"; fi
    echo "deploy-seq-align: floor 不可用 ⇒ 无 floor 模式（撞号防护失效，不阻塞）" >&2
  fi
  echo "★ 新构建取号：base=max(仓内 $local_seq, floor, fleet $FLEET_MAX)=$base ⇒ $new ★" >&2
  printf '%s\n' "$new"
}

_floor_advance() { # $1=号 $2=dry_run
  local want="$1" dry="$2"
  if [[ "$dry" == "true" ]]; then return 0; fi
  mkdir -p "$SEQ_FLOOR_DIR" 2>/dev/null || return 0
  seq_floor_acquire || return 0
  local cur; cur="$(seq_floor_read)"
  if (( want > cur )); then
    printf '%s\n' "$want" > "$SEQ_FLOOR_FILE" 2>/dev/null || true
  fi
  seq_floor_release
}

# ── --target（兼容保留）─────────────────────────────────────────
cmd_target() {
  local want="$1"
  [[ "$want" =~ ^[0-9]+$ ]] || { echo "目标号必须是非负整数" >&2; exit 1; }
  local local_seq base
  local_seq="$(local_version_seq)"
  base="$(seq_floor_read)"
  if (( local_seq > base )); then base="$local_seq"; fi
  echo "当前 floor/仓内 ⇒ BASE_SEQ=${base} ⇒ 本机 auto 产出=$((base + 1))"
  echo "★ 注意：★ 新语义下取号由 --allocate 决定（★ 同构建复用、全局 +1、探测失败拒绝 ★）"
  if (( want > base + 1 )); then
    echo "★ --seq $want 会被采纳（★ $want > $((base + 1)) ★）★"
  elif (( want == base + 1 )); then
    echo "★ --seq $want 不需要覆盖（★ auto 本身就是 $((base + 1)) ★）★"
  else
    echo "★ ★警告：★ --seq $want **不会生效**（★ 需 > $((base + 1)) ★）★"
    return 2
  fi
}

# ── --prepare（★ 已废弃 ★）──────────────────────────────────────
cmd_prepare() {
  local want="$1"
  [[ "$want" =~ ^[0-9]+$ ]] || { echo "目标号必须是非负整数" >&2; exit 1; }
  cat >&2 <<EOF
★ --prepare 已废弃（2026-12-16）：★ 不再改写 floor ★
  旧语义：把 floor 降到 $((want - 1))，好让第二次部署拿到同一个号。
  ★ 现在「同一构建复用同一个号」是内建语义（--allocate 的本仓快速路径与 fleet 复用），
    不需要、也不应该动 floor —— 降 floor 会破坏单调性。
  ⇒ 直接跑部署即可；确需强制某个号请用 --seq <n>（★ 走「运维声明」语义 ★）。
EOF
  return 2
}

MODE=""
BUILD_SHA=""
MIN_SEQ=0
DRY_RUN="false"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --probe) MODE="probe"; shift ;;
    --fleet-max) MODE="fleet-max"; shift ;;
    --find-build) MODE="find-build"; BUILD_SHA="${2:-}"; shift 2 ;;
    --allocate) MODE="allocate"; shift ;;
    --build-sha) BUILD_SHA="${2:-}"; shift 2 ;;
    --min-seq) MIN_SEQ="${2:-0}"; shift 2 ;;
    --dry-run) DRY_RUN="true"; shift ;;
    --target) MODE="target"; BUILD_SHA="${2:-}"; shift 2 ;;
    --prepare) MODE="prepare"; BUILD_SHA="${2:-}"; shift 2 ;;
    -h|--help) usage ;;
    *) echo "未知参数: $1" >&2; usage ;;
  esac
done

case "$MODE" in
  probe) cmd_probe ;;
  fleet-max) cmd_fleet_max ;;
  find-build) [[ -n "$BUILD_SHA" ]] || usage; cmd_find_build "$BUILD_SHA" ;;
  allocate) cmd_allocate "$BUILD_SHA" "$MIN_SEQ" "$DRY_RUN" ;;
  target) [[ -n "$BUILD_SHA" ]] || usage; cmd_target "$BUILD_SHA" ;;
  prepare) [[ -n "$BUILD_SHA" ]] || usage; cmd_prepare "$BUILD_SHA" ;;
  *) usage ;;
esac
