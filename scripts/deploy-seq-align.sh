#!/usr/bin/env bash
# =====================================================================
# scripts/deploy-seq-align.sh —跨环境 build_seq 对齐工具（L433 轮新增）
# =====================================================================
#
# ★ 为什么需要它（★ 2026-12-15 实测 ★）
#
#   ★ 现象：★ 三个环境各用各的 seq 计数器 ⇒ 同一个「编译序号」在三个环境
#     指向**不同的构建** ⇒ 排查时无法用编号对齐版本 ⇒
#     ★ 实测：★ 211 目标机 floor = 3453（跑 3453-0d31fb06）、
#       本机 floor = 3259、245 在役 3257、154 在役 3251
#       ⇒ **245/154 比 211 落后近 200 号** ⇒ 差额随各环境部署频次持续累积。
#
#   ★ 根因（★ 读码自证 ★）：★ seq 的「机器级 floor 计数器」在**部署机 HOME** 下
#     （scripts/bump-version.sh:136 ⇒ `${LLM_GATEWAY_BUILD_SEQ_FLOOR_DIR:-$HOME/.llm-gateway-go}`）
#     ⇒ ★ 245/154 走 systemd 路径 ⇒ 读**部署机**的 floor；
#     ★ 而 211 走 docker 路径 ⇒ 整个 seq 块跑在**目标机**上
#     （scripts/deploy-seamless-docker.sh:4302 ⇒ 用目标机 /root/.llm-gateway-go/build_seq.floor）
#     ⇒ ★ **两套计数器互不可见** ⇒ 211 的号可以（且实际）远高于 245/154 ★
#     ⇒ ★ 这是**设计形状**、不是丢号（★ scripts/bump-version.sh:34-39 已自述 ★）。
#
#   ★ 本工具做什么：★ **不新增第三套计数器** ⇒ ★ 只做「取一个 fleet 级目标号」
#     ＋ 「让本次部署的两台机器拿到**同一个**号」★。
#
# ★ 用法
#   bash scripts/deploy-seq-align.sh --probe            # ★ 只探测各环境现状 ★
#   bash scripts/deploy-seq-align.sh --target 3454       # ★ 打印该号能否被采纳 ★
#   bash scripts/deploy-seq-align.sh --prepare3454      # ★ 落到 floor、供两次部署复用 ★
#
# ★ 「两次部署同号」怎么做到的（★ 读码自证 ★）
#
#   ★ scripts/bump-version.sh 的取号规则（★ 第 179-201 行 ★）：
#     BASE_SEQ = max(version.json 的 build_seq, floor 文件里的值)
#     NEW_SEQ  = BASE_SEQ + 1
#     ★ 再加一条：★ `--seq N` **仅当 N > NEW_SEQ 时**才覆盖（★ 第 186-188 行 ★）
#       ⇒ ★ 所以「第二次部署拿同一个号」不能靠再传一次 `--seq` ★
#         （★ 实测：★ 第一次跑完后 floor=3453、version.json=3453 ⇒
#           第二次 `--seq 3453` 失效 ⇒ 实得 **3454** ★）
#     ⇒ ★ 唯一办法：★ **第二次部署前把 floor 降到3452** ⇒ BASE=3452 ⇒
#       NEW=3453 ⇒ `--seq 3453` 不生效也不会更差 ⇒ ★ 实得 3453 ✔
#
#   ★ 这是对「floor 单调递增」保证的**显式破例** ⇒ ★ 故本工具：
#     ① 默认**只读**（--probe / --target）；
#     ② --prepare 必须**显式**调用、且打印破例说明；
#     ③ 破例范围**仅限 floor 文件**、不碰版本文件、不碰远端。
#
# ★ 为什么「降 floor」是安全的（★ 论证 ★）
#   ★ floor 的作用是**防同一台部署机上的并发部署撞号**（★ bump-version.sh:27-32 ★）。
#   ★ 本次是**串行**部署 245 → 154（★ 两台不同机器、★ 各自远端 releases 目录独立 ★）
#     ⇒ ★ 不存在「同一部署机并发」⇒ ★ 降 floor 不会引入撞号 ⇒ ★ 安全 ★。
#   ★ 且：★ 两个目标机器上的 release 目录名是 `<seq>-<sha8>`（★ deploy-seamless.sh:1230 ★）
#     ⇒ ★ 同 seq 同 sha ⇒ **两台机器上目录同名但物理隔离** ⇒ 互不冲突 ★。
#
# ★ 退出码：0 ＝成功；1 ＝ 用法/参数错；2 ＝ 前置条件不满足（★ 如目标号已被占 ★）。
# =====================================================================

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

# ── 机器级 floor 计数器（★ 与 bump-version.sh 同一口径 ★）──
SEQ_FLOOR_DIR="${LLM_GATEWAY_BUILD_SEQ_FLOOR_DIR:-$HOME/.llm-gateway-go}"
SEQ_FLOOR_FILE="$SEQ_FLOOR_DIR/build_seq.floor"

# ── 各环境的探测口径 ──
#   ★ 245/154：★ 在役 release目录名 =<seq>-<sha8> ⇒ 取「最大的 seq」
#   ★ 211：★ 目标机 /root/.llm-gateway-go/build_seq.floor（★ docker 路径的计数器 ★）
PROBE_SSH_245="${SEQ_ALIGN_SSH_245:-root@8.136.114.245}"
PROBE_SSH_245_PORT="${SEQ_ALIGN_SSH_245_PORT:-25022}"
PROBE_SSH_154="${SEQ_ALIGN_SSH_154:-root@47.97.111.154}"
PROBE_SSH_154_PORT="${SEQ_ALIGN_SSH_154_PORT:-25022}"
PROBE_SSH_211="${SEQ_ALIGN_SSH_211:-211}"
REMOTE_ROOT="/opt/llm-gateway-go"

usage() {
  sed -n '2,60p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
  exit 1
}

# probe_remote_seq <ssh目标> <端口>
#   ★ 远端只读：★ 读在役 release 的最大 seq ＋（211 另读目标机 floor）★
probe_remote_seq() {
  local host="$1" port="$2" out=""
  if [[ "$host" == "211" || "$port" == "22" ]]; then
    out="$(timeout 40 ssh -o BatchMode=yes -o ConnectTimeout=10 "$host" \
      'ls -1 /opt/llm-gateway-go/releases 2>/dev/null | sed -n "s/^\([0-9]\+\)-.*/\1/p" | sort -n | tail -1; cat /root/.llm-gateway-go/build_seq.floor 2>/dev/null' 2>/dev/null || true)"
  else
    out="$(timeout 40 ssh -o BatchMode=yes -o ConnectTimeout=10 -p "$port" "$host" \
      'ls -1 /opt/llm-gateway-go/releases 2>/dev/null | sed -n "s/^\([0-9]\+\)-.*/\1/p" | sort -n | tail -1' 2>/dev/null || true)"
  fi
  printf '%s' "$out"
}

cmd_probe() {
  local local_floor local_version
  local_floor="$(cat "$SEQ_FLOOR_FILE" 2>/dev/null || echo 0)"
  local_version="$(python3 -c "import json;print(json.load(open('version.json')).get('build_seq',0))" 2>/dev/null || echo 0)"

  echo "=== 本机（部署机）==="
  echo "  floor 文件        : $SEQ_FLOOR_FILE"
  echo "  floor 值          : $local_floor"
  echo "  version.json seq  : $local_version"

  local s245 s154 s211
  s245="$(probe_remote_seq "$PROBE_SSH_245" "$PROBE_SSH_245_PORT" | tail -1)"
  s154="$(probe_remote_seq "$PROBE_SSH_154" "$PROBE_SSH_154_PORT" | tail -1)"
  s211="$(probe_remote_seq "$PROBE_SSH_211" 22)"
  echo "=== 远端（在役 release 的最大 seq）==="
  echo "  245 在役 seq      : ${s245:-（读不到）}"
  echo "  154 在役 seq      : ${s154:-（读不到）}"
  echo "  211 在役 seq      : $(printf '%s' "$s211" | head -1 | sed 's/^$/（读不到）/')"
  echo "  211 目标机 floor  : $(printf '%s' "$s211" | tail -1 | sed 's/^$/（读不到）/')"
  echo "=== fleet 最高号（★ 取号时用这个做基准 ★）==="
  local max=0 v
  for v in "$local_floor" "$local_version" "$s245" "$s154" "$(printf '%s' "$s211" | head -1)" "$(printf '%s' "$s211" | tail -1)"; do
    case "$v" in
      ''|*[!0-9]*) continue ;;
    esac
    (( v > max )) && max="$v"
  done
  echo "  fleet_max : $max"
  echo "  ⇒建议的 fleet 目标号 = $((max + 1))"
}

cmd_target() {
  local want="$1"
  [[ "$want" =~ ^[0-9]+$ ]] || { echo "目标号必须是非负整数" >&2; exit 1; }
  local local_floor
  local_floor="$(cat "$SEQ_FLOOR_FILE" 2>/dev/null || echo 0)"
  local base=$local_floor
  local v
  v="$(python3 -c "import json;print(json.load(open('version.json')).get('build_seq',0))" 2>/dev/null || echo 0)"
  (( v > base )) && base="$v"
  echo "当前 floor=${local_floor}、version.json=${v} ⇒ BASE_SEQ=${base} ⇒ auto 产出=$((base + 1))"
  if (( want > base + 1 )); then
    echo "★ --seq $want 会被采纳（★ $want > $((base + 1)) ★）★"
  elif (( want == base + 1 )); then
    echo "★ --seq $want 不需要覆盖（★ auto 本身就是 $((base + 1)) ★）★"
  else
    echo "★ ★警告：★ --seq $want **不会生效**（★ 需 > $((base + 1)) ★）⇒ 实得 $((base + 1)) ★"
    echo "   ⇒ 要拿到 ${want}，★ 须先把 floor 降到 $((want - 1)) ★（--prepare）★"
    return 2
  fi
}

cmd_prepare() {
  local want="$1"
  [[ "$want" =~ ^[0-9]+$ ]] || { echo "目标号必须是非负整数" >&2; exit 1; }
  local local_floor
  local_floor="$(cat "$SEQ_FLOOR_FILE" 2>/dev/null || echo 0)"
  echo "===准备让多次部署拿到同一个 seq $want ==="
  echo "  当前 floor : $local_floor"
  if (( local_floor >= want )); then
    echo "  ⇒ floor 降到 $((want - 1))（★ 显式破例：★ 对 floor 单调递增保证的一次回退 ★）"
    echo "  ⇒ 破例安全：★ 本次是**串行**部署 245 → 154（★ 两台不同机器、★ 远端 releases 目录独立 ★）"
    echo "  ⇒          ⇒ 不存在「同一部署机并发」⇒ ⇒ 不会撞号 ★"
    mkdir -p "$SEQ_FLOOR_DIR"
    printf '%s\n' "$((want - 1))" > "$SEQ_FLOOR_FILE"
 else
    echo "  ⇒ floor 已是 $local_floor < $want ⇒ **无需改动**（★ 保持单调 ★）"
  fi
  echo "  新 floor    : $(cat "$SEQ_FLOOR_FILE")"
  echo "  ⇒ 现在跑：★ bash scripts/deploy-245.sh --seq $want ★ ⇒ 实得 $want"
  echo "  ⇒ 第二次跑：★ bash scripts/deploy-154.sh --seq $want ★ ⇒ **须先再执行一次本脚本**（★ floor 已被推到 $want ★）"
}

MODE=""
ARG=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --probe) MODE="probe"; shift ;;
    --target) MODE="target"; ARG="${2:-}"; shift 2 ;;
    --prepare) MODE="prepare"; ARG="${2:-}"; shift 2 ;;
    -h|--help) usage ;;
    *) echo "未知参数: $1" >&2; usage ;;
  esac
done

case "$MODE" in
  probe) cmd_probe ;;
  target) [[ -n "$ARG" ]] || usage; cmd_target "$ARG" ;;
  prepare) [[ -n "$ARG" ]] || usage; cmd_prepare "$ARG" ;;
  *) usage ;;
esac
