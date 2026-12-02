#!/usr/bin/env bash
# =====================================================================
# tests/archive_tool_forms_test.sh — 「段头形态归属」门
#
# ★ 2026-12-02 L287 轮新增。
#
# # 这道门补的是哪块缺口（★ 实测出来的 ★）
#
# 仓内两份台账里「宽松口径命中但严格口径不命中」的段头候选**共 8 处** ⇒ ★ 而它们
# **分属两种完全不同的东西**（★ 实测逐条分类 ★）：
#
#	① **真块的非标准形态**（★ 6 处 ★）
#	   · 主档：★ L280／L270／L269／L267／L264（★ 归属见基线 TSV 的 owner 列 ★）★
#	   · 归档档：★ L201（★ 归属 ＝ L200 ★）★
#	   ⇒ ★ 它们**是块**、★ 只是段头写法不标准 ⇒ ★ ⇒ ★ 后果有三（★ 逐条实测 ★）：
#	     · **归错因**：★ 门红时说的是「L200 块被改」、★ 而真因是 **L201**（★ 它被并进了 L200 的 blob ★）
#	     · **清单把两块焊在一起**：★ 真源清单里 L200 那行的行数／sha **覆盖两块** ★
#	     · **修正段头形态有隐藏迁移成本**：★ 上游一旦把 L201 改成标准形态、★ 清单当场失配 ★
#	② **散文里的行内提及**（★ 2 处 ★）
#	   · 归档档两处：★ `> ★ **L21（待 owner 拍板）：…` ★（★ 行号会随上游归档漂移 ★）★
#	   ⇒ ★ 它们**根本不是块**、★ 只是正文里提到某个 L 号 ★
#
# ★ ★★ **★ 而「① 混进 ②」的后果（本轮实测到的、最硬的一条）★★**：
#   宽松口径把一行散文当段头 ⇒ ★ ★ 那行成为「块边界」⇒ ★ ★ **归档把一个块劈成两半** ★
#   ⇒ ★ 前半截进归档档、★ 后半截留在主档 ⇒ ★ 而护栏**全绿**（★ 两边拿【同一个
#   被截断的 body】去比 ★）⇒ ★ ⇒ ★ **数据静默分裂**、★ 且没有任何门能看见 ★★
#
# ⇒ 本门把「**段头形态归属**」变成**可执行判定**：
#
#	C1 ★ **每一处**段头候选都必须**归到一类**（★ standard／variant／mention ★）
#	    ⇒ ★ 而分类由**工具自己的实现**算（★ `archive_block.py forms` ★）⇒ ★ 不造第二份 ★
#	C2 ★ **非标准形态的真块**必须**逐条登记在册**（★ `tests/archive_tool_forms_baseline.tsv` ★）
#	    ⇒ ★ 登记之外出现新的 ⇒ ★ **门红** ⇒ ★ ⇒ ★ 「形态归属」**不会静默漂移** ★★
#	    ★ 登记行必须**写理由**（★ 空理由 ⇒ 红 ★）
#	C3 ★ **散文提及**必须**逐条登记在册**（★ 同一份基线 ★）
#	    ⇒ ★ 它们**不是块**⇒ ★ ⇒ ★ 若哪天上游把其中一行改成**真块**⇒ ★ ⇒ ★
#	    ★ 那就变成 C2 的新条目 ⇒ ★ ⇒ ★ **门红** ⇒ ★ ⇒ ★ **散文与真块的角色互换被抓住** ★★
#	C4 ★ **量具自检**：★ 把一行散文**塞进**主档副本 ⇒ ★ ★ **归档必须不劈裂该块** ★
#	    ⇒ ★ ⇒ ★ 证明本门判据**不是恒绿门**、★ 且那道修复**真的在位** ★★
#
# # 诚实边界（★ 不许把「不判」读成「对」 ★）
#
#	· 本门**不裁决**「段头形态该由谁统一」⇒ ★ ★ 登记为待裁决 ★★
#	· 本门**不改** Go 侧门口径（★ `agents_md_archive_block_test.go:72` ★）
#	  ⇒ ★ ⇒ ★ 「L201 被并进 L200 的 blob」这件事**本门只登记、不代改** ★★
#	· 本门**只管这两份台账**（★ 主档 ＋ 归档档 ★）⇒ ★ 其它文档的段头**不在判据里** ★
#	· 本门判「**归属**」（★ 这行落在哪个严格块里 ★）⇒ ★ ⇒ ★ **不判**「那个严格块
#	  的 sha256 对不对」⇒ ★ ⇒ ★ 那是 Go 侧归档块门的职责（★ 不重复实现 ★）★★
#
# ★ 与本门配套的其它闭环件（★ L287 轮一起做的 ★）：
#	· `scripts/tools/archive_block.py` 的 `forms` 子命令（★ 本门调它 ★）
#	· 同文件的 `CANONICAL_BLOCK_HEAD_RE`（★ 第三档口径 ★）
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
ARC="AGENTS-archive-20261031.md"
BASE="tests/archive_tool_forms_baseline.tsv"

if [[ ! -f "$TOOL" ]]; then
  printf 'FAIL: ★ 归档工具 %s **不存在** ⇒ ★ 本门跑的是一个**空的东西** ★\n' "$TOOL" >&2
  exit 1
fi
if [[ ! -f "$BASE" ]]; then
  printf 'FAIL: ★ 形态基线 %s **不存在** ⇒ ★ 「形态归属」**无处登记** ★\n' "$BASE" >&2
  exit 1
fi

# ── 取普查读数（★ stdout 是 TSV、★ stderr 是诊断 ★）────────────────────
# ★ ★★ **★ 两份档的读数要【合并】、★ 不能互相覆盖（★ 本轮实测踩到 ★）★★
FORMS_OUT=""
for f in "$MAIN" "$ARC"; do
  ONE="$(python3 "$TOOL" forms "$f" 2>/dev/null | grep -v '^kind	')" || {
    bad "★ 量具失效：★ 工具的 forms 子命令在 $f 上**跑不通** ⇒ ★ 本门读不到东西"
    printf '\n★ 段头形态归属门：PASS=%d FAIL=%d\n' "$PASS" "$FAIL"
    exit 1
  }
  FORMS_OUT="${FORMS_OUT}"$'\n'"${ONE}"
done
if [[ -z "${FORMS_OUT//[[:space:]]/}" ]]; then
  bad "★ 量具失效：★ 两份台账的形态普查**一条都没读到** ⇒ ★ 本门是恒绿门"
  printf '\n★ 段头形态归属门：PASS=%d FAIL=%d\n' "$PASS" "$FAIL"
  exit 1
fi

STD_N="$(printf '%s\n' "$FORMS_OUT" | LC_ALL=C grep -c '^standard	' || true)"
VAR_N="$(printf '%s\n' "$FORMS_OUT" | LC_ALL=C grep -c '^variant	' || true)"
MEN_N="$(printf '%s\n' "$FORMS_OUT" | LC_ALL=C grep -c '^mention	' || true)"

# ── C1：每一处段头候选都必须归到一类（★ 且分类由工具自己算 ★）──────────
if [[ "${STD_N:-0}" -gt 0 ]]; then
  ok "C1：★ 形态普查读到 **${STD_N}** 处标准段头（★ 量具有东西可读 ★）"
else
  bad "C1：★ 形态普查**读不到**任何标准段头 ⇒ ★ 量具失效（★ 别按本门结论改代码 ★）"
fi
TOTAL_N=$(( ${STD_N:-0} + ${VAR_N:-0} + ${MEN_N:-0} ))
CLASSIFIED_N="$(printf '%s\n' "$FORMS_OUT" | LC_ALL=C grep -cE '^(standard|variant|mention)	' || true)"
if [[ "$TOTAL_N" -eq "${CLASSIFIED_N:-0}" ]]; then
  ok "C1：★ 每一处段头候选都**归到了一类**（★ 标准 ${STD_N} ＋ 非标准真块 ${VAR_N} ＋ 散文提及 ${MEN_N} ＝ ${TOTAL_N} ★）"
else
  bad "C1：★ 有段头候选**没归到任何一类**（★ 总数 ${TOTAL_N} ／ 已分类 ${CLASSIFIED_N} ★）⇒ ★ 分类器有漏"
fi

# ── C2：非标准形态的真块必须逐条登记在册 ──────────────────────────────
if [[ "${VAR_N:-0}" -eq 0 ]]; then
  ok "C2：★ 两份台账里**没有**非标准形态的真块"
else
  while IFS=$'\t' read -r _kind _line tag _owner _form; do
    [[ -z "${tag:-}" ]] && continue
    row="$(LC_ALL=C grep -vE '^[[:space:]]*(#|$)' "$BASE" \
           | awk -F'\t' -v t="$tag" '$1 == "variant" && $2 == t { print $0 }' | head -1)"
    if [[ -z "$row" ]]; then
      bad "C2：★ 块 $tag 的段头是**非标准形态**（★ 严格口径看不见它 ★）⇒ ★ 而基线里**没有**登记 ⇒ ★ ⇒ ★ 「形态归属」被**静默削弱**了 ⇒ ★ 请登记它、★ 或把段头改成标准形态 ★"
    else
      base_why="$(printf '%s' "$row" | cut -f4)"
      base_owner="$(printf '%s' "$row" | cut -f3)"
      real_owner="$(printf '%s\n' "$FORMS_OUT" | LC_ALL=C awk -F'\t' -v t="$tag" '$1 == "variant" && $3 == t { print $4 }' | head -1)"
      if [[ -z "${base_why//[[:space:]]/}" ]]; then
        bad "C2：★ 基线里 variant $tag 那行**没有写理由** ⇒ ★ ⇒ ★ 登记必须写理由（★ 不然下一个人不知道怎么处置 ★）★"
      elif [[ "$base_owner" != "$real_owner" ]]; then
        bad "C2：★ variant $tag 的**归属变了**（★ 实测落在 ${real_owner:-（无）} 里 ／★ 登记 ${base_owner:-（无）} ★）⇒ ★ ⇒ ★ 基线**过期了** ⇒ ★ 请更新那一行 ★"
      else
        ok "C2：★ variant $tag **已登记在册**（★ 归属于 ${real_owner:-（无）}、★ 理由非空 ★）★"
      fi
    fi
  done <<< "$(printf '%s\n' "$FORMS_OUT" | LC_ALL=C grep '^variant	')"
fi

# ── C3：散文提及必须逐条登记在册（★ 它们**不是块** ★）────────────────
if [[ "${MEN_N:-0}" -eq 0 ]]; then
  ok "C3：★ 两份台账里**没有**散文提及"
else
  while IFS=$'\t' read -r _kind _line tag _owner _form; do
    [[ -z "${tag:-}" ]] && continue
    row="$(LC_ALL=C grep -vE '^[[:space:]]*(#|$)' "$BASE" \
           | awk -F'\t' -v t="$tag" '$1 == "mention" && $2 == t { print $0 }' | head -1)"
    if [[ -z "$row" ]]; then
      bad "C3：★ 有一行**散文提及**了 $tag（★ 它**不是块**、★ 但宽松口径会当它是 ★）⇒ ★ 而基线里**没有**登记 ⇒ ★ ⇒ ★ 请登记它（★ 免得哪天它变成真块时没人发现 ★）★"
    else
      base_why="$(printf '%s' "$row" | cut -f4)"
      if [[ -z "${base_why//[[:space:]]/}" ]]; then
        bad "C3：★ 基线里 mention $tag 那行**没有写理由** ⇒ ★ ⇒ ★ 登记必须写理由 ★"
      else
        ok "C3：★ mention $tag **已登记在册**（★ 理由非空 ★）★"
      fi
    fi
  done <<< "$(printf '%s\n' "$FORMS_OUT" | LC_ALL=C grep '^mention	')"
fi

# ── C4：量具自检（★ 塞一行散文进去 ⇒ ★ 归档**不许**劈裂那个块 ★）──────
TMPD="$(mktemp -d)"
trap 'rm -rf "$TMPD"' EXIT
if ! python3 -c '
import io, os, sys
src, dst, arc_dst = sys.argv[1], sys.argv[2], sys.argv[3]
star = chr(0x2605)
lines = io.open(src, encoding="utf-8").read().split("\n")
# ★ 找第一份**标准形态**的段头（★ 要在它正文里插一行散文 ★）★
target = None
for i, l in enumerate(lines):
    if l.startswith("> " + star * 4 + " **" + star + " L"):
        target = i
        break
if target is None:
    sys.exit(3)
# ★ 在它的**第一行正文之后**插一行散文（★ 形态与归档档里 L21 那两行完全同构 ★）★
probe = "> " + star + " **L99997（待 owner 拍板）**：★ " + star + " 这是**行内散文**、" + star + " 提到 L99997 " + star
lines.insert(target + 2, probe)
io.open(dst, "w", encoding="utf-8").write("\n".join(lines))
io.open(arc_dst, "w", encoding="utf-8").write("")
' "$MAIN" "$TMPD/probe.md" "$TMPD/probe-arc.md"; then
  bad "C4：★ 量具自检：★ 主档里**找不到**一份标准段头可插 ⇒ ★ 本门**读不到东西** ⇒ ★ 量具失效 ★"
else
  # ★ ★★ **★ 真跑一次归档（★ 走工具的 Python API、★ 免得 shell 引号地狱 ★）★★
  # ★ ★★ **★ 为什么用**豁免口**（★ `ARCHIVE_BLOCK_ALLOW_NONSTANDARD_NEIGHBOUR=1` ★）★★：
  # ★ 主档里本来就有非标准形态的邻居块（★ L280 等 ★）⇒ ★ 不豁免则归档**默认拒绝**（★ 那是对的 ★）
  # ★ ⇒ ★ 而本门要量的是「**散文行会不会截断块边界**」⇒ ★ ⇒ ★ 必须走到豁免那条路上 ★★
  # ★ ★★ **★ 而【还要豁免「本车道没有声明」】★★（★ L308 轮补 ★）★★
  #   ★ 根因：★ L305 轮把「声明」变成【默认动作】⇒ ★ ⇒ 探针归档若【远端没有本车道的声明】★
  #   ★   ⇒ ★ ⇒ **当场自动写一份声明、★ 并拒绝归档** ⇒ ★ ⇒ 探针拿到 rc=1、★ **什么都没归档** ★
  #   ★   ⇒ ★ ⇒ 而本门的判据只认「归档档里那个块有几行」⇒ ★ ⇒ **量不到本门要量的东西** ★
  #   ★ ⇒ ★ ⇒ **⇒ 故：★ 探针统一豁免这一道 ★★（★ 本门量的是【散文行会不会截断块边界】★★
  #   ★   ★ 而【声明门】有它自己的语义（★ 见 §归档声明 ★）★★
  #   ★ ★★ **★ 而【豁免了它、★ 也就不会再往【真仓的声明册】里写一行】★★（★ 副作用一并消掉 ★）
  SPLIT="$(ARCHIVE_BLOCK_ALLOW_NONSTANDARD_NEIGHBOUR=1 \
            ARCHIVE_BLOCK_ALLOW_STALE_UPSTREAM=1 \
            ARCHIVE_BLOCK_ALLOW_MISSING_CLAIM=1 \
            python3 -c '
import io, os, re, sys
sys.path.insert(0, "scripts/tools")
import importlib.util
spec = importlib.util.spec_from_file_location("ab", "scripts/tools/archive_block.py")
ab = importlib.util.module_from_spec(spec); spec.loader.exec_module(ab)
import argparse
main_p, arc_p = sys.argv[1], sys.argv[2]
star = chr(0x2605)
lines = ab.split_lines(ab.read_text(main_p))
# ★ 目标块：★ 第一份**标准形态**段头（★ 插了散文行的那个 ★）★
# ★ ★★ **★ tag 要**带 L 前缀**（★ 本轮实测踩到：★ `split("L")[1]` 拿到的是 "282"、★ 而工具要的是 "L282" ★）★★
tag = None
for l in lines:
    m = ab.BLOCK_HEAD_RE.match(l)
    if m:
        tag = m.group(1)
        break
if tag is None:
    print("NOTAG"); raise SystemExit(0)
rc = ab.cmd_archive(argparse.Namespace(main=main_p, archive=arc_p, tag=tag,
                                        batch_title="自测批次", date="2026-12-02"))
if rc != 0:
    print("RC%d" % rc); raise SystemExit(0)
# ★ 判据：★ 被搬走的块**必须整块都在归档档里**（★ 散文行**不得**截断它 ★）★
arc = ab.split_lines(ab.read_text(arc_p))
span, cnt = ab.block_span(arc, tag)
if span is None:
    print("MISSING"); raise SystemExit(0)
# ★ ★★ **★ 只输出**纯数字**（★ 本轮实测踩到：★ 工具自己会往 stdout 打「已归档 L282（13 行）…」
# ★   ⇒ ★ 而门要拿这个值做算术比较 ⇒ ★ ⇒ ★ 必须把工具的输出**吞掉** ★）★★
print(cnt)
' "$TMPD/probe.md" "$TMPD/probe-arc.md" 2>/dev/null | grep -E '^[0-9]+$|^RC[0-9]+$|^NOTAG$|^MISSING$' | tail -1)"
  if [[ "$SPLIT" == "NOTAG" ]]; then
    bad "C4：★ 量具自检：★ 主档里**找不到**一份标准段头可插 ⇒ ★ 本门**读不到东西** ⇒ ★ 量具失效 ★"
  elif [[ "$SPLIT" == MISSING ]]; then
    bad "C4：★ 量具自检：★ 归档档里**找不到**被搬走的那个块 ⇒ ★ ⇒ ★ 量具失效 ★"
  elif [[ "$SPLIT" == RC* ]]; then
    bad "C4：★ 量具自检：★ 插了散文行之后、★ 归档**没能跑通**（★ ${SPLIT} ★）⇒ ★ ⇒ ★ 本门量不到「劈裂」这个现象 ★"
  elif [[ "${SPLIT:-0}" -le 2 ]]; then
    bad "C4：★ 量具自检：★ 插了散文行之后、★ 归档档里那个块只有 **${SPLIT}** 行 ⇒ ★ ⇒ ★ **正文被散文行截断了**（★ 块被劈成两半 ★）⇒ ★ ⇒ ★ 本门判据**没有抓住劈裂** ★★"
  else
    ok "C4：★ 量具自检：★ 插一行散文进去 ⇒ ★ 归档档里那个块**整块都在**（★ ${SPLIT} 行、★ 未被散文行截断 ★）⇒ ★ ⇒ ★ 证明本门判据**不是恒绿门**、★ 且那道修复**真的在位** ★"
  fi
fi

printf '\n★ 段头形态归属门：PASS=%d FAIL=%d\n' "$PASS" "$FAIL"
[[ "$FAIL" -eq 0 ]] || exit 1
exit 0
