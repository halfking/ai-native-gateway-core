#!/usr/bin/env bash
# pg-crash-scene.sh —— PG 崩溃【现场报告】工具（★ 全程只读 ★）
#
# ★ 为什么需要它（★ 2026-12-02 第 169 轮取证时缺的那一环 ★）：
#   PG 的 postmaster 崩了以后，**它自己不会说原因** —— 因为那条本该写下来的
#   FATAL 行**恰好就是写不进去的那一行**（★ 实测：崩溃 PID 在当日日志里各自
#   **0 条**自己的行 ★）⇒ ⇒ ★ 而「崩溃瞬间」的 IO 现场也随崩溃一起消失了
#   ⇒ ⇒ ★ **⇒ 只能【提前把现场攒着】、崩溃后立刻导出来** ★
#
# ★ 本脚本做什么：★ 给定一个时间窗，★ 导出：
#   ① 该窗口内每一次 `server process ... exited with exit code` 的**前后 30 行**
#   ② 该窗口内 checkpoint 的**写耗时序列**（★ 判断「崩溃前是否先有一次超长写」 ★）
#   ③ PG 容器的关键状态（★ RestartCount／OOMKilled／ExitCode／启动时刻／Mounts ★）
#   ④ **容器自己的 cgroup IO 计数**（★ rbytes／wbytes／rios／wios ★）
#      —— ★ 这是【按容器、★ 分读写】的量 ⇒ ★ 它【不受宿主其它负载干扰】 ★
#   ⑤ 宿主的 IO 与容量瞬时读数（★ iostat／df／vm_stat ★）
#   ⑥ **常驻采样器的对应窗口**（★ 若采样器在跑 ⇒ ★ 直接把那一段的行贴出来 ★）
#
# ★ **★ 关于 ④ 与 ⑤ 的口径差别（★ 本轮实测后才分清 ★）★★**：
#   ★ ⑤ 的 `iostat` 是 **macOS 口径**：★ **物理盘合并吞吐**、★ **不分读写**、
#     ★ **不分卷** ⇒ ⇒ ★ 它**只能**回答「整块物理盘忙不忙」、★ **不能**回答
#     「PG 的写有没有落到底盘」 ★
#   ★ ④ 的 cgroup 计数才是 **块设备层**的字节数 ⇒ ★ **写卡住时它会【停住】**
#     ⇒ ⇒ ★ 所以**判「写有没有落地」看 ④，★ 判「整盘忙不忙」看 ⑤** ★
#
# ★ **只读保证**：★ 本脚本**只** cat／grep／df／iostat／vm_stat／docker inspect ／
#   docker exec cat ／ docker stats ⇒ ★ **不写 PG 数据目录、★ 不改容器、
#   ★ 不发任何 SQL** ★
#
# ★ 退出码（★ 契约：★ 与仓内监控脚本同款 ★）：
#   0 ＝ 窗口内【无】崩溃事件
#   1 ＝ 窗口内【有】崩溃事件（★ 现场已导出到 stdout ★）
#   2 ＝ 【量具不可用】（★ 容器不在／日志文件不存在／参数非法 ★）
#
# ★ 用法：
#   pg-crash-scene.sh                     # 默认看最近 60 分钟
#   pg-crash-scene.sh --minutes 180       # 看最近 3 小时
#   pg-crash-scene.sh --container other   # 换一个 PG 容器
#   pg-crash-scene.sh --scene-log PATH    # 指定常驻采样器的日志文件

set -uo pipefail

CONTAINER="llm-gateway-pg"
MINUTES=60
CONTEXT=30
SCENE_LOG="${HOME}/Library/Logs/ilmgw-pg-scene/scene-$(date +%Y%m%d).log"

usage() {
  cat <<'USAGE'
用法：pg-crash-scene.sh [--minutes N] [--container NAME] [--context N] [--scene-log PATH]
  --minutes N     回看窗口（默认 60）
  --container C   PG 容器名（默认 llm-gateway-pg）
  --context N     每个崩溃事件前后的行数（默认 30）
  --scene-log P   常驻采样器日志（默认 ~/Library/Logs/ilmgw-pg-scene/scene-YYYYMMDD.log）
USAGE
}

while [ $# -gt 0 ]; do
  case "$1" in
    --minutes)   MINUTES="${2:-60}"; shift 2 ;;
    --container) CONTAINER="${2:-llm-gateway-pg}"; shift 2 ;;
    --context)   CONTEXT="${2:-30}"; shift 2 ;;
    --scene-log) SCENE_LOG="${2:-}"; shift 2 ;;
    -h|--help)   usage; exit 0 ;;
    *) echo "未知参数：$1" >&2; usage; exit 2 ;;
  esac
done

case "$MINUTES" in
  ''|*[!0-9]*) echo "--minutes 必须是正整数" >&2; exit 2 ;;
esac
[ "$MINUTES" -gt 0 ] || { echo "--minutes 必须 > 0" >&2; exit 2; }
case "$CONTEXT" in
  ''|*[!0-9]*) echo "--context 必须是正整数" >&2; exit 2 ;;
esac

echo "=============================================================="
echo "PG 崩溃现场报告  容器=${CONTAINER}  窗口=最近 ${MINUTES} 分钟  上下文=${CONTEXT} 行"
echo "生成时刻：$(date '+%Y-%m-%d %H:%M:%S %Z')"
echo "=============================================================="

# ---- ① 容器在不在 ----
if ! docker inspect "$CONTAINER" >/dev/null 2>&1; then
  echo "[量具不可用] 容器 ${CONTAINER} 不存在" >&2
  exit 2
fi

echo ""
echo "--- ① 容器关键状态（★ 判断是【容器崩】还是【进程崩】 ★）---"
docker inspect "$CONTAINER" --format 'RestartCount={{.RestartCount}} OOMKilled={{.State.OOMKilled}} ExitCode={{.State.ExitCode}} StartedAt={{.State.StartedAt}}' 2>/dev/null || true
docker inspect "$CONTAINER" --format 'Image={{.Config.Image}} Mounts={{range .Mounts}}{{.Source}} -> {{.Destination}} {{end}}' 2>/dev/null || true

# ---- ② 找日志文件（★ 取容器内最新的那个 ★）----
LOG=$(docker exec "$CONTAINER" sh -c 'ls -t /var/lib/postgresql/data/log/*.log 2>/dev/null | head -1' 2>/dev/null)
if [ -z "${LOG:-}" ]; then
  echo "[量具不可用] 容器内找不到 PG 日志文件" >&2
  exit 2
fi
echo ""
echo "日志文件：${LOG}"

# ---- ③ 窗口内的崩溃事件（★ 先取时间戳、再回容器里按行定位 ★）----
echo ""
echo "--- ② 窗口内的崩溃事件 ---"
SINCE=$(date -v-"${MINUTES}"M '+%Y-%m-%d %H:%M:%S' 2>/dev/null || date -d "${MINUTES} minutes ago" '+%Y-%m-%d %H:%M:%S' 2>/dev/null)
if [ -z "${SINCE:-}" ]; then
  echo "[量具不可用] 算不出窗口起点（date 不认 -v/-d）" >&2
  exit 2
fi
echo "窗口起点：${SINCE}"

# ★ 把整份日志拉到本地再处理（★ 只读；★ 日志是文本、★ 量级几 MB ★）
# ★ L379 轮（★ owner 已授权 ★）：★ GNU coreutils（★ Linux ★）要求 `mktemp -t` 的模板含
#   **≥3 个连续 X**、★ 而 macOS 容忍没有 ⇒ ★ ⇒ ★ **在生产 Linux 上这道脚本会直接失败** ★★
#   ⇒ ★ 改成与全仓惯例一致的 `pgcrashscene.XXXXXX`（★ 口径见 scripts/guards/
#   check-shell-mktemp-template.sh ★、★ 本仓其它 mktemp 调用一律带 XXXXXX ★）★
TMP=$(mktemp -t pgcrashscene.XXXXXX)
trap 'rm -f "$TMP" "$TMP.crash"' EXIT
docker exec "$CONTAINER" cat "$LOG" > "$TMP" 2>/dev/null || true
if [ ! -s "$TMP" ]; then
  echo "[量具不可用] 拉不到日志内容" >&2
  exit 2
fi

CRASH_COUNT=0
awk -v since="$SINCE" '
  index($0, "exited with exit code") > 0 {
    ts = substr($0, 1, 19)
    if (ts >= since) { print NR "\t" ts }
  }
' "$TMP" > "$TMP.crash"

# ★★ 变量名**不能**叫 LINENO：★ 那是 bash 的【特殊变量】（当前行号、★ 只读 ★）
#   ⇒ ★ `read -r LINENO TS` 会**静默地**不赋值 ⇒ ★ 而 LINENO 保持成【脚本自身的行号】
#   ⇒ ⇒ ★ sed 于是去截了**完全无关**的行 ⇒ ★ ★ 实测踩过：★ 报「第 118 行」而实际是第 79815 行 ★★
#   ⇒ ⇒ ★ 故这里用 CRASH_LINE ★
while IFS=$'\t' read -r CRASH_LINE TS; do
  [ -n "${CRASH_LINE:-}" ] || continue
  CRASH_COUNT=$((CRASH_COUNT + 1))
  START=$((CRASH_LINE - CONTEXT))
  [ "$START" -lt 1 ] && START=1
  END=$((CRASH_LINE + CONTEXT))
  echo ""
  echo "=== 崩溃事件 #$CRASH_COUNT  ${TS}  （日志第 ${CRASH_LINE} 行）==="
  echo "--- 崩溃前 ${CONTEXT} 行 ---"
  sed -n "${START},${CRASH_LINE}p" "$TMP"
  echo "--- 崩溃后 ${CONTEXT} 行 ---"
  sed -n "$((CRASH_LINE + 1)),${END}p" "$TMP"

  # ---- ★ 采样器对应窗口（★ 把「崩前最后几十分钟的 IO 读数」直接贴出来 ★）----
  # ★★ BSD date 的 `-v` 必须写在 `-f` **前面** ★★
  #   ⇒ ★ 写反了（`-f ... -v-30M`）★ 不会报错、★ 只会用默认格式覆盖输出 ★
  #   ⇒ ⇒ ★ 实测踩过：★ 窗口算成了「Wed Dec  2 17:20:45 CST 2026」★
  #   ⇒ ⇒ ★ 于是 awk 的字符串比较【全部落空】⇒ ★ 工具【安静地】打印了一个空段 ★
  #   ⇒ ⇒ ★ 而这类「量具自己坏了却不喊」的坑、★ 只有【自检】能挡住 ⇒ ★ 故下面验格式 ★
  if [ -n "${SCENE_LOG:-}" ] && [ -f "$SCENE_LOG" ]; then
    WIN_START=$(date -j -v-30M -f '%Y-%m-%d %H:%M:%S' "$TS" '+%Y-%m-%d %H:%M:%S' 2>/dev/null || echo "")
    WIN_END=$(date -j -v+10M -f '%Y-%m-%d %H:%M:%S' "$TS" '+%Y-%m-%d %H:%M:%S' 2>/dev/null || echo "")
    case "$WIN_START" in
      ????-??-??\ ??\:??\:??) ;;
      *) WIN_START=""; WIN_END="" ;;
    esac
    if [ -n "$WIN_START" ] && [ -n "$WIN_END" ]; then
      echo "--- 采样器窗口（★ 崩前 30 分钟 ～ 崩后 10 分钟 ★）---"
      awk -v s="$WIN_START" -v e="$WIN_END" '
        substr($0, 1, 1) == "[" {
          t = substr($0, 2, 19)
          if (t >= s && t <= e) print
        }
      ' "$SCENE_LOG"
    else
      echo "--- 采样器窗口（★ 量具不可用：★ 算不出窗口（★ date 的 -v/-f 顺序或格式不对 ★）★）---"
    fi
  fi
done < "$TMP.crash"

if [ "$CRASH_COUNT" -eq 0 ]; then
  echo ""
  echo "（★ 窗口内无崩溃事件 ★）"
fi

# ---- ④ 窗口内的 checkpoint 写耗时序列（★ 判断「先有一次超长写」 ★）----
echo ""
echo "--- ③ 窗口内的 checkpoint 写耗时（★ write= 那一段 ★）---"
awk -v since="$SINCE" '
  index($0, "checkpoint complete") > 0 {
    ts = substr($0, 1, 19)
    if (ts >= since) {
      s = $0
      i = index(s, "write=")
      if (i > 0) {
        rest = substr(s, i + 6)
        j = index(rest, " s")
        if (j > 0) print ts "  write=" substr(rest, 1, j - 1) " s"
      }
    }
  }
' "$TMP"

# ---- ⑤ 容器自己的 cgroup IO 计数（★ 按容器、★ 分读写 ★）----
echo ""
echo "--- ④ 容器 cgroup IO 计数（★ rbytes/wbytes/rios/wios ★）---"
echo "（★ 这是【块设备层】字节数 ⇒ ★ 写卡住时【wbytes 会停住】 ★）"
docker exec "$CONTAINER" sh -c 'cat /sys/fs/cgroup/io.stat 2>/dev/null' 2>/dev/null || echo "（cgroup io.stat 不可用）"
echo ""
echo "docker stats 累计读/写："
docker stats --no-stream --format '{{.Name}} | BlockIO={{.BlockIO}} | CPU={{.CPUPerc}} | Mem={{.MemUsage}}' "$CONTAINER" 2>/dev/null || echo "（docker stats 不可用）"

# ---- ⑥ 宿主 IO 与容量瞬时读数 ----
echo ""
echo "--- ⑤ 宿主 IO 瞬时读数（★ iostat ★）---"
echo "（★ macOS iostat 是【物理盘合并吞吐】、★ 不分读写、★ 不分卷 ★）"
echo "（★ ⇒ 它只能回答「整盘忙不忙」、★ 不能回答「PG 的写有没有落盘」 ★）"
iostat -d -c 1 -w 1 2>/dev/null | head -8 || echo "（iostat 不可用）"
echo ""
echo "--- ⑥ 容量与 inode ---"
df -h /System/Volumes/Data 2>/dev/null | head -2 || df -h / | head -2
df -i /System/Volumes/Data 2>/dev/null | head -2 || true
echo ""
echo "--- ⑦ 内存余量（★ Pages free × 16KB ★）---"
vm_stat 2>/dev/null | head -4

rm -f "$TMP.crash"
echo ""
echo "=============================================================="
if [ "$CRASH_COUNT" -gt 0 ]; then
  echo "结论：窗口内发现 ${CRASH_COUNT} 次崩溃事件（★ 现场见上 ★）"
  exit 1
fi
echo "结论：窗口内无崩溃事件"
exit 0
