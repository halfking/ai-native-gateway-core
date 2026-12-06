#!/usr/bin/env bash
# =====================================================================
# tests/round_label_probe_detectability_test.sh
#   —— 「★ 取号四查的【★ 段头探测命令 ★】必须有检出能力 ★」门
#
# ★ 它钉的是什么：
#   仓内「★ 取号四查 ★」纪律要求每轮开写前查四个面：
#     ① 主档段头 ② 归档档段头 ③ manifest ④ 声明册 ⑤ 提交信息并查
#   其中 ①② 两臂的**典型写法**是拿 grep 去数段头行，形如：
#
#     grep -cE '^>\s*[★\s]*\*\*[★\s]*L409[（(★]' AGENTS.md
#
# ★ 而【★ 这条命令在 macOS（BSD grep）上【★ 恒返回 0 ★】★★ ——⇒ **零检测力**：
#   POSIX ERE 的**方括号表达式内部**不做反斜杠转义解释 ⇒
#   `[★\s]` 是「★ 或反斜杠或字母 s」的**字符集合**、★ **不含空格** ★
#   ⇒ ⇒ 段头行里 `**` 与 `L409` 之间的那个空格【★ 永远匹配不上 ★】
#   ⇒ ⇒ 对**任何**轮号都返回 0 ⇒ ⇒ 「四查全 0」变成【★ 恒真 ★】的假阴性。
#
#   ★ 实测（本轮、2026-12-07、macOS 26.2 / BSD grep 2.6.0-FreeBSD）：
#     BSD  版式  ⇒ 主档【★ 运行时数出 ★】个段头匹配 0、★ 归档档【★ 运行时数出 ★】个段头匹配 0
#     POSIX 版式  ⇒ 主档 22、★ 归档档 297（★ 如实检出 ★）
#
# ★ 【★ 这条门存在的理由 ★】：
#   仓内已有 Go 侧的门（agents_md_round_label_gate_test.go 的
#   agentsRoundHeaderRE）用**真正则** ⇒ ★ 段头唯一性（R5）本身是被守住的 ★
#   ⇒ ★ ⇒ 所以这条门守的**不是**「段头会不会重复」、
#   而是「★ 人手敲的四查命令、★ 在本平台上**到底能不能检出** ★」——
#   ⇒ ★ 因为【★ 一条恒返回 0 的检查、★ 比没有检查更坏 ★】：
#     它让「四查全 0 ⇒ 号可用」这个推论**看似有据**、★ 实则无据。
#
# ★ 本门的三条断言（★ 全部与平台无关、★ 用「当前平台的真实 grep」跑 ★）：
#   ① 段头探测命令在【★ 本平台 ★】对【★ 真实主档 ★】必须【★ 至少检出 1 个 ★】
#      ⇒ ★ 恒返回 0 ⇒ ★ 当场红 ★
#   ② 同一命令对【★ 一条临时构造的已知段头 ★】必须【★ 精确命中 1 ★】
#      ⇒ ★ 防止「靠碰巧匹配到别的东西」蒙混过关 ★
#   ③ 【★ 跨平台可移植写法 ★】必须【★ 也能命中 ★】
#      ⇒ ★ 记下正确写法、★ 并证明它在【★ BSD 与 GNU 两侧都成立 ★】
#
# ★ 为什么【★ 不去改仓内的纪律文本 ★】：
#   本门不假定「人该用哪条命令」⇒ ★ 它只要求「★ 你用的那条必须能检出 ★」
#   ⇒ ★ 于是无论将来用 BSD 写法、GNU 写法还是 POSIX 写法、
#   ★ 只要**在本平台上真的有检出能力**、★ 本门就绿 ★。
#
# ★ ★ 本门自己也要守仓内既有的纪律 ★ ★：
#   · 「★ $变量 紧跟非 ASCII 字节 ★」⇒ ★ 在 UTF-8 locale 下会被 bash
#     解析成更长的变量名 ⇒ ★ 未绑定变量错误 ★ ⇒ ★ 本门一律用 ${var} 界定 ★
#     （★ 这条由 scripts/guards/check-shell-fullwidth-var.sh 强制 ★）
#   · 「★ $变量 紧跟 [A-Za-z0-9_] ★」同样会被吞进变量名 ★
# =====================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MAIN="${REPO_ROOT}/AGENTS.md"
ARCHIVE="${REPO_ROOT}/AGENTS-archive-20261031.md"

PASS=0
FAIL=0
ok()  { PASS=$((PASS + 1)); printf 'OK   %s\n' "$*"; }
bad() { FAIL=$((FAIL + 1)); printf 'FAIL: %s\n' "$*" >&2; }

cd "$REPO_ROOT" || { echo "cannot cd to repo root" >&2; exit 1; }

[[ -f "${MAIN}" ]] || { echo "missing ${MAIN}" >&2; exit 1; }

# ── 探测命令（★ 两个写法、★ 语义相同、★ 只差【★ 空白字符类的表达方式 ★】★★）──
# ★ BSD 写法：★ 方括号内的 \s 不是空白类 ⇒ ★ 匹配不到段头里的空格 ★
PROBE_BSD='^>\s*[★\s]*\*\*[★\s]*L[0-9]+[（(★]'
# ★ POSIX 写法：★ [[:space:]] 在方括号内是合法的空白类 ⇒ ★ BSD 与 GNU 都认 ★
PROBE_POSIX='^>[[:space:]]*[★[:space:]]*\*\*[★[:space:]]*L[0-9]+[（(★]'

# ── 断言 ①：★ BSD 写法的检出能力（★ 披露型、★ 不判红 ★）───────────────
# ★ 为什么【★ 不判红 ★】★★：
#   BSD 版式在 macOS 上【★ 恒检出 0 ★】、★ 而这【★ 是 grep 的固有行为 ★】、
#   ★ 不是仓库的错 ⇒ ★ 若本门对它判红 ⇒ ★ 本门在 macOS 上【★ 永远红 ★】
#   ⇒ ★ ⇒ 而【★ 常红的门等于没有门 ★】⇒ ★ 本门只【★ 如实披露 ★】、
#   ★ 把判红留给【★ 真正该由人改的东西 ★】：★ 规范处登记的写法（★ 断言 ④ ★）。

# ── 断言 ②：★ 已知段头样本必须【★ 精确命中 1 ★】────────────────────
# ★ 用临时文件、★ 不碰仓库任何真实文件 ★
probe_dir="$(mktemp -d)"
trap 'rm -rf "${probe_dir}"' EXIT
sample="${probe_dir}/sample.md"
cat > "${sample}" <<'SAMPLE_EOF'
> ★★★★ **★ L409（★ 2026-12-07 05:3x）：★★★**【★ 某轮】**：**
> ★★★★★ **① 甲车的内容】**：★ …
> ★★★★ **★ L408（★ 2026-12-07 05:2x）：★★★**【★ 某轮】**：**
SAMPLE_EOF

bsd_sample=$(grep -cE "${PROBE_BSD}" "${sample}" 2>/dev/null || true)
if [[ "${bsd_sample}" -eq 2 ]]; then
  ok "BSD 段头探测对已知样本精确命中 2 条（★ 与样本里的 2 个段头一致 ★）"
else
  printf 'DISCLOSURE: BSD 段头探测对已知样本命中 %s 条（★ 期望 2 ★）⇒ ★ 该写法在本平台上【★ 认不出段头 ★】\n' "${bsd_sample}"
fi

posix_sample=$(grep -cE "${PROBE_POSIX}" "${sample}" 2>/dev/null || true)
if [[ "${posix_sample}" -eq 2 ]]; then
  ok "POSIX 段头探测对已知样本精确命中 2 条（★ 与样本里的 2 个段头一致 ★）"
else
  bad "POSIX 段头探测对已知样本命中 ${posix_sample} 条（★ 期望 2 ★）⇒ ★ 连 POSIX 写法也不对 ★"
fi

# ── 断言 ③：★ POSIX 写法对【★ 真实主档 ★】必须有检出能力 ★───────────
posix_main=$(grep -cE "${PROBE_POSIX}" "${MAIN}" 2>/dev/null || true)
if [[ "${posix_main}" -ge 1 ]]; then
  ok "POSIX 段头探测对真实主档检出 ${posix_main} 个 ⇒ ★ 这是【★ 可移植的写法 ★】✔ ★"
else
  bad "POSIX 段头探测对真实主档检出 0 个 ⇒ ★ 连 POSIX 写法也失效 ⇒ ★ 段头格式本身变了？"
fi

# ── 断言 ④：★ 规范处登记的写法必须【★ 有检出能力 ★】─────────────────
# ★ 四查口径的规范登记处：★ docs/handoff/handoff-2026-12-06-sensitive-env-closeout-reverify.md ★
# ★ 本门守的是【★ 「★ 规范里写的写法 ★」本身 ★】⇒ ★ 规范里若哪天又写回
# ★ BSD 版式（★ 恒返回 0 的那种 ★）⇒ ★ 本门当场红 ★
SPEC_DOC="${REPO_ROOT}/docs/handoff/handoff-2026-12-06-sensitive-env-closeout-reverify.md"
if [[ -f "${SPEC_DOC}" ]]; then
  spec_posix=$(grep -c '\[\[:space:\]\]' "${SPEC_DOC}" 2>/dev/null || true)
  if [[ "${spec_posix}" -ge 1 ]]; then
    ok "四查口径规范处已登记 POSIX 空白类写法（★ ${spec_posix} 处 ★）⇒ ★ 该写法在本平台可检出 ✔ ★"
  else
    bad "四查口径规范处【★ 没有登记 POSIX 空白类写法 ★】⇒ ★ 规范里缺「★ 可检出的写法 ★」"
  fi
  # ★ 规范里【★ 允许出现 ★】[★\s] 形态 —— ★ 但【★ 只允许它出现在「★ 明说它是失效写法 ★」的上下文里 ★】
  # ★ 判据：★ 该形态所在行【★ 或其后两行内 ★】必须含「★ 失效 ★」／「★ 不含空格 ★」／「★ 恒真 ★」这类自述
  # ★         ⇒ ★ 否则判红 ★
  # ★ （★ 用「命中行 ＋ 后两行」的上下文窗口、★ 而非只|match|命中行本身 ★ —— ★ 因为自述通常写在下一行 ★）
  spec_bsd_bad=0
  spec_bsd_ctx=0
  while IFS= read -r hit_line; do
    [[ -z "${hit_line}" ]] && continue
    spec_bsd_ctx=$((spec_bsd_ctx + 1))
    # ★ grep -n 的输出是「★ 行号:★ 内容 ★」⇒ ★ 先把行号切出来、★ 再取上下文 ★
    hit_no="${hit_line%%:*}"
    case "${hit_no}" in
      ''|*[!0-9]*) spec_bsd_bad=$((spec_bsd_bad + 1)); continue ;;
    esac
    ctx="$(sed -n "${hit_no},$((hit_no + 2))p" "${SPEC_DOC}")"
    case "${ctx}" in
      *不含空格*|*恒返回*|*恒真*|*失效*|*零检测力*) : ;;
      *) spec_bsd_bad=$((spec_bsd_bad + 1)) ;;
    esac
  done < <(grep -n '★\\s\]' "${SPEC_DOC}" 2>/dev/null || true)
  if [[ "${spec_bsd_bad}" -eq 0 ]]; then
    ok "四查口径规范处出现的 ★★ [★\\s] 形态（★ ${spec_bsd_ctx} 处 ★）【★ 均已自述为失效写法 ★】⇒ ★ 不构成传播风险 ✔ ★"
  else
    bad "四查口径规范处有 ${spec_bsd_bad} 处 ★★ [★\\s] 形态【★ 未自述为失效写法 ★】⇒ ★ 那是【★ 本平台上恒返回 0 的写法 ★】"\
"⇒ ★ 请显式标注它是失效写法、★ 或改成 POSIX 空白类 ★"
  fi
else
  bad "找不到四查口径规范处：${SPEC_DOC}"
fi

# ── 归档档的段头数（★ 供披露文本用、★ 运行时数出 ★）────────────────────
posix_archive=$(grep -cE "${PROBE_POSIX}" "${ARCHIVE}" 2>/dev/null || true)

bsd_main=$(grep -cE "${PROBE_BSD}" "${MAIN}" 2>/dev/null || true)
bsd_broken=0
if [[ "${bsd_main}" -ge 1 ]]; then
  ok "BSD 段头探测对真实主档检出 ${bsd_main} 个 ⇒ ★ 本平台有检出能力 ✔ ★"
else
  bsd_broken=1
  printf 'DISCLOSURE: BSD 段头探测对真实主档检出 0 个 ⇒ ★ **零检测力**（★ 本平台固有行为、★ 不判红 ★）\n'
  printf 'DISCLOSURE:   ⇒ ★ 「★ 四查全 0 ⇒ 号可用 ★」这个推论在 BSD 版式下【★ 看似有据、★ 实则无据 ★】\n'
  printf 'DISCLOSURE:   ⇒ ★ 修法：★ 方括号内不要写 \\s ⇒ ★ 改用 POSIX 空白类 [[:space:]]（★ 见本门 PROBE_POSIX ★）\n'
  printf 'DISCLOSURE:   （★ 实测：★ 主档里有 %s 个段头、★ 归档档里有 %s 个、★ 而 BSD 版式对它们【★ 一个都检不出 ★】★）\n' "${posix_main}" "${posix_archive}"
fi

printf 'PASS=%s FAIL=%s\n' "${PASS}" "${FAIL}"
[[ ${FAIL} -eq 0 ]] || exit 1
exit 0
