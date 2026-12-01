#!/usr/bin/env bash
# =====================================================================
# tests/archive_tool_liveness_test.sh — 「归档车道可用性」门
#
# ★ 2026-12-02 L273 轮新增。
#
# # 这道门补的是哪块缺口（★ 实测出来的 ★）
#
# 归档工具的块边界按**严格口径**算（★ 与 Go 侧门同源 ★）⇒ ★ 而「不丢块」不变量按
# **宽松口径**查（★ L258 轮刻意如此 ★）⇒ ★ ⇒ 两个口径**不一致** ⇒ ★
# 目标块后面若紧跟一个**非标准段头**的块 ⇒ ★ 严格口径**算不到它** ⇒ ★
# **归档目标块会把它并进来** ⇒ ★ ⇒ 护栏②会挡住（★ 没有数据丢失 ★）⇒ ★ ⇒ ★
# **坏消息：★ 归档车道在那一段上整块卡住 ★**
#
# ★ 而「卡住」这件事原先**没有任何门在看** ⇒ ★ ⇒ 它静默恶化时没人知道 ★★
#   （★ 本轮实测：★ 上游的 4 个 **2 星形态**段头块 ⇒ ★ 主档里 **L266／L271** 两块搬不动 ★）
#
# ⇒ 本门把「**归档车道可用**」变成**可执行判定**：
#
#	C1 ★ 主档里每个**默认搬得动**的块都要搬得动；★ 搬不动的**必须逐条登记在册**
#	    （★ `tests/archive_tool_liveness_baseline.tsv` ★）⇒ ★ ★ 登记之外出现新的搬不动的块
#	    ⇒ ★ **门红** ⇒ ★ ⇒ ★ 「可用性」**不会静默恶化** ★★★
#	    ★ 登记行必须**写理由**（★ 空理由 ⇒ 红 ★）
#	C2 ★ 基线里登记的块若**已能默认搬** ⇒ ★ 那行**过期了** ⇒ ★ 门红（★ 提示删行 ★）
#	C3 ★ 量具自检：★ 把主档副本里**最后一份标准段头**改成非标准形态 ⇒ ★ 必有块变得搬不动
#	    ⇒ ★ **门能看见** ⇒ ★ ⇒ ★ 证明本门**不是恒绿门** ★★★
#
# # 诚实边界（★ 不许把「不判」读成「对」 ★）
#
#	· 本门管的是「**默认路径**」（★ 严格口径 ★）。
#	· **显式豁免口**（★ `ARCHIVE_BLOCK_ALLOW_NONSTANDARD_NEIGHBOUR=1` ⇒ ★ 改用宽松口径
#	  算后继边界、★ **不放宽任何校验** ★）**不在本门判据里** ⇒ ★ ⇒ ★
#	  登记在册的那几块**照样搬得走** ★★
#	· 「**段头形态该由谁统一**」这件事**本门不裁决** ⇒ ★ ★ 登记为待裁决 ★★
#	· 本门**只管本仓这一份主档** ⇒ ★ 归档档里的同款问题**不在判据里** ⇒ ★ 登记为后续项
#
# ★ 与本门配套的其它闭环件（★ L273 轮一起做的 ★）：
#	· `scripts/tools/archive_block.py` 的 `liveness` 子命令（★ 本门调它 ★）
#	· 同文件的 `ARCHIVE_BLOCK_ALLOW_NONSTANDARD_NEIGHBOUR` 豁免口（★ 搬得动的办法 ★）
#	· `Makefile` 的 `guards-archive-tool`（★ 门 ＝ 跑 selftest ＋ 本门 ★）
# =====================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

PASS=0
FAIL=0
ok() { PASS=$((PASS + 1)); printf 'PASS: %s\n' "$*"; }
bad() { printf 'FAIL: %s\n' "$*" >&2; FAIL=$((FAIL + 1)); }

TOOL="scripts/tools/archive_block.py"
MAIN="AGENTS.md"
BASE="tests/archive_tool_liveness_baseline.tsv"

if [[ ! -f "$TOOL" ]]; then
  printf 'FAIL: ★ 归档工具 %s **不存在** ⇒ ★ 本门跑的是一个**空的东西** ★\n' "$TOOL" >&2
  exit 1
fi
if [[ ! -f "$BASE" ]]; then
  printf 'FAIL: ★ 基线 %s **不存在** ⇒ ★ 「搬不动的块」**无处登记** ★\n' "$BASE" >&2
  exit 1
fi

# ── 取 liveness 读数（★ stdout 里是 UNARCHIVABLE 行、★ stderr 是诊断 ★）──
LIV_OUT="$(python3 "$TOOL" liveness "$MAIN" 2>/tmp/archive_liveness_err)"
LIV_RC=$?
if [[ "$LIV_RC" -eq 2 ]]; then
  bad "C1：★ 主档里一个**严格可见**的块都没有 ⇒ ★ 量具失效（★ 门跑的是个空的东西 ★）"
  printf '\n★ 归档车道可用性门：PASS=%d FAIL=%d\n' "$PASS" "$FAIL"
  exit 1
fi
UNARCH="$(printf '%s\n' "$LIV_OUT" | LC_ALL=C grep -E '^UNARCHIVABLE' || true)"

# ── C1：搬不动的块必须逐条登记在册（★ 登记之外出现新的 ⇒ 红 ★）──────────
if [[ -z "$UNARCH" ]]; then
  ok "C1：★ 主档里**没有**搬不动的块 ⇒ ★ 归档车道全通 ★"
else
  while IFS=$'\t' read -r _kind tag csv; do
    [[ -z "${tag:-}" ]] && continue
    row="$(LC_ALL=C grep -vE '^[[:space:]]*(#|$)' "$BASE" \
           | awk -F'\t' -v t="$tag" '$1 == t { print $0 }' | head -1)"
    if [[ -z "$row" ]]; then
      bad "C1：★ 块 $tag **默认搬不动**（★ 会吞 $csv ★）⇒ ★ 而基线里**没有**登记 ⇒ ★ ⇒ ★ 「归档车道可用性」被**静默削弱**了 ⇒ ★ 请登记它、★ 或把被吞块的段头改成标准形态 ★"
    else
      base_csv="$(printf '%s' "$row" | cut -f2)"
      base_why="$(printf '%s' "$row" | cut -f3)"
      if [[ "$base_csv" != "$csv" ]]; then
        bad "C1：★ 块 $tag 搬不动的**原因变了**（★ 实际 $csv ／★ 登记 $base_csv ★）⇒ ★ ⇒ ★ 基线**过期了** ⇒ ★ 请更新那一行 ★"
      elif [[ -z "${base_why//[[:space:]]/}" ]]; then
        bad "C1：★ 基线里 $tag 那行**没有写理由** ⇒ ★ ⇒ ★ 登记必须写理由（★ 不然下一个人不知道怎么处置 ★）★"
      else
        ok "C1：★ 块 $tag 默认搬不动、★ **已登记在册**（★ 会吞 $csv ★）★"
      fi
    fi
  done <<< "$UNARCH"
fi

# ── C2：基线里过期的那几行必须被清掉（★ 否则基线只进不出 ★）────────────
BASE_ROWS="$(LC_ALL=C grep -vE '^[[:space:]]*(#|$)' "$BASE" || true)"
if [[ -z "$BASE_ROWS" ]]; then
  ok "C2：★ 基线**没有**登记任何块 ⇒ ★ 与 C1 互证 ★"
else
  while IFS=$'\t' read -r tag _csv _why; do
    [[ -z "${tag:-}" ]] && continue
    actual="$(printf '%s\n' "$UNARCH" | LC_ALL=C awk -F'\t' -v t="$tag" '$1 == "UNARCHIVABLE" && $2 == t { print $3 }')"
    if [[ -z "$actual" ]]; then
      bad "C2：★ 基线里登记的块 $tag **已能默认搬** ⇒ ★ ⇒ ★ 那行**过期了** ⇒ ★ 请删掉它（★ 基线只进不出、★ 迟早变成噪音 ★）★"
    else
      ok "C2：★ 基线里的 $tag 仍登记在册（★ 仍搬不动 ★）★"
    fi
  done <<< "$BASE_ROWS"
fi

# ── C3：量具自检（★ 证明本门**不是恒绿门** ★）────────────────────────
TMPD="$(mktemp -d)"
trap 'rm -rf "$TMPD"' EXIT
if ! python3 -c '
import io, re, sys
src, dst = sys.argv[1], sys.argv[2]
star = chr(0x2605)
pat = re.compile("^> " + star * 4 + r" \*\*" + star + r" L")
lines = io.open(src, encoding="utf-8").read().split("\n")
idx = [i for i, l in enumerate(lines) if pat.match(l)]
if not idx:
    sys.exit(3)
i = idx[-1]
lines[i] = lines[i].replace("**" + star + " ", "** ")
io.open(dst, "w", encoding="utf-8").write("\n".join(lines))
' "$MAIN" "$TMPD/probe.md"; then
  bad "C3：★ 量具自检：★ 主档里**找不到**一份标准段头可改 ⇒ ★ 本门**读不到东西** ⇒ ★ 量具失效 ★"
else
  PROBE_N="$(python3 "$TOOL" liveness "$TMPD/probe.md" 2>/dev/null | LC_ALL=C grep -cE '^UNARCHIVABLE' || true)"
  REAL_N="$(printf '%s\n' "$UNARCH" | LC_ALL=C grep -cE '^UNARCHIVABLE' || true)"
  REAL_N="${REAL_N:-0}"
  if [[ "${PROBE_N:-0}" -gt "$REAL_N" ]]; then
    ok "C3：★ 量具自检：★ 把最后一份标准段头改成非标准形态 ⇒ ★ **新增**了搬不动的块（★ ${REAL_N} → ${PROBE_N} 个 ★）⇒ ★ 证明本门**不是恒绿门** ★"
  else
    bad "C3：★ 量具自检：★ 改成非标准形态后 ★ 搬不动的块**没有增加**（★ ${REAL_N} → ${PROBE_N} ★）⇒ ★ ⇒ ★ 本门**恒绿** ⇒ ★ 判据没有牙 ★"
  fi
fi

printf '\n★ 归档车道可用性门：PASS=%d FAIL=%d\n' "$PASS" "$FAIL"
[[ "$FAIL" -eq 0 ]] || exit 1
exit 0
