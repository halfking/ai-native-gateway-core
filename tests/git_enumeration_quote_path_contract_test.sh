#!/usr/bin/env bash
# =====================================================================
# tests/git_enumeration_quote_path_contract_test.sh
#   —— 「★ 枚举面【★ 不得被 core.quotePath 转义 ★】」契约门
#
# ★ 它钉的是什么（★ 六条不变量 ★）：
#
#   ① 【★ 枚举面消费点【★ 必须被清点出来 ★】★】
#      ⇒ ★ 而【★ 清点必须【★ 剔掉注释与字符串常量 ★】★★ ★
#        ⇒ ★ 否则「★ 注释里提到 git ls-files ★」也会被算成消费点 ⇒ ★ 清单失真 ★★★ ★
#      ⇒ ★ 而【★ 粒度是【★ 调用点 ★】（★ 一行一个 ★）★★ ★
#
#   ② 【★ 不带 `-z` 的调用点【★ 必须逐条登记在豁免清单里 ★】】（★ 双向棘轮 ★）
#      ⇒ ★ 新出现 ⇒ 红；★ 已知项失效（★ 已 `-z` 化 或 删了 ★）⇒ 红
#      ⇒ ★ ★ 而【★ 这条是【★ 「★ 枚举洞 ★」这个类【★ 唯一的机器护栏 ★】★★ ★
#        （★ F-18 修的是【★ 扫描器自己 ★】那一处、★ 而【★ 别的消费点 ★】至今【★ 零覆盖 ★】★★ ★）
#
#   ③ 【★ 每条豁免【★ 必须用【★ 差分探针 ★】证明「★ 转义不改变它的判定 ★】★★ ★】
#      ⇒ ★ 门在【★ 合成仓 ★】里、★ 用【★ 转义形态 ★】与【★ `-z` 形态 ★】各跑一次【★ 同一条判定 ★】
#      ⇒ ★ 两次判定【★ 必须相同 ★】⇒ ★ ⇒ ★ **不同 ⇒ 【★ 那处是真洞 ★】⇒ 红 ★★ ★
#      ⇒ ★ ★ 而【★ 管道【★ 自己负责归约成「★ 判定结果 ★」★★ ★ —— ★ 而【★ 不是原始清单 ★】
#        ⇒ ★ 因为【★ 清单本身【★ 必然不同 ★】⇒ ★ 而【★ 判定才必须相同 ★】★★★ ★
#
#   ④ 【★ 门自己有牙 ★】：★ 合成仓里放一个非 ASCII 路径的探针
#      ⇒ ★ 断言【★ 转义形态【★ 认不出真实名 ★】、★ 而【★ `-z` 形态【★ 认得出 ★】★★ ★
#      ⇒ ★ ⇒ ★ 否则「★ 探针跑空 ★」会让③ 【★ 恒绿 ★】★★ ★
#
#   ⑤ 【★ 每条豁免【★ 必须带一个探针文件名 ★】★ —— ★ 而【★ 那个名字【★ 得真的在仓里 ★】
#      ⇒ ★ 否则「★ 两侧都没命中 ★」也会判成「相同」⇒ ★ ⇒ ★ 差分探针【★ 无牙 ★】★★ ★
#
#   ⑥ 【★ 门自身不得成为处置面的一条命中 ★】（★ 第十三轮那条自指纪律 ★）★★ ★
#
# ★ ★ 机制来源（★ 实测、★ 树外合成仓、★ `core.quotePath=true`（★ git 默认 ★）★★ ★：
#   · `git ls-files`     ⇒ 非 ASCII 名被转义成八进制 ＋ **外层双引号 ★**
#                          ⇒ ★ 而【★ 下游的 `^前缀` 锚点【★ 会落空 ★】★★ ★
#   · `git ls-files -z`  ⇒ 原始 UTF-8 字节、★ NUL 分隔、★ 无引号 ★★
#   ⇒ ★ ⇒ ★ 所以【★ 带 `-z` 的消费点【★ 天然免疫 ★】★★ ★
#
# ★ 零外部依赖、★ 全部在 mktemp 里 ⇒ 可进 CI 快门 ★
# Run: bash tests/git_enumeration_quote_path_contract_test.sh
# =====================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT" || { echo "cannot cd to repo root" >&2; exit 1; }

PASS=0
FAIL=0
ok()  { PASS=$((PASS + 1)); printf 'OK   %s\n' "$*"; }
bad() { FAIL=$((FAIL + 1)); printf 'FAIL: %s\n' "$*" >&2; }

SELF_REL="tests/git_enumeration_quote_path_contract_test.sh"

# ── 抽取器（★ 只认【★ 命令位置 ★】的 git 调用 ★）★ ──────────────────
# ★ 形态覆盖：★ shell 的 `git ls-files` ／ `git diff --name-only` ★
#           ｜★ go 的 `exec.Command(…, "ls-files", …)` ★
#           ｜★ python 的 `git('ls-files', …)`（★ 仓内那个 helper ★）★★★ ★
# ★ ⇒ ★ 而【★ 注释行 ★】与【★ JSON 字符串常量里的命令 ★】都被排除 ★★★ ★
# ★ ★ 而【★ `git` 与动词之间【★ 允许出现任意参数 ★】—— ★ 而【★ 不能只写「★ `-flag` 组 ★」★★ ★
#   ⇒ ★ 因为【★ `git -C "$ROOT" ls-files` 里那个 `-C` 的【★ 参数是独立的 ★】⇒ ★ 而那种写法【★ 会漏匹配 ★】
#   ⇒ ★ ★ 这正是本门【★ 第一版抽取器 ★】的真实缺陷、★ 也是【★ 「★ 阴性断言【★ 看着成立、★ 而其实漏了 ★】★★ ★
# ★★★ 2026-12-01 扩充（★ 本轮实测撞出来的 ★★★）：
#   ★ 原版【★ 只认 ls-files ／ --name-only ／ status --porcelain ★★】⇒ ★★ **不认 git grep ★★
#   ⇒ ★★ 而 `git grep -l`（★ ★ **输出就是路径清单** ★★）在**不加 -z** 时
#   ⇒ ★★ 同样给**非 ASCII 路径**加引号 ⇒ ★★ 消费方按行切 ⇒ ★★ **静默漏扫** ★★
#   ⇒ ★★★ 实测本仓【★ 唯一一处 git grep -l 调用点 ★★（★ scripts/guards/check-shell-syntax-sweep.sh ★★）
#   ⇒ ★★ **恰好就是本门原先漏过去的那一处** ⇒ ★★ ⇒ ★★ **本门必须认它** ⇒ ★★ 才有兜底 ★★★
#   ⇒ ★★ 只认【★ 输出即路径清单 ★】的形态（★ -l ／ --files-with-matches ／ --name-only ★★）
#     ⇒ ★★ 而 `git grep -n`（★ 输出是「路径:行:内容」★★）的路径只是**可读前缀**、★ 不是清单 ⇒ ★★ 不在范围内 ★★
#   · 注释：★ 行首 `#` ／ `//` ★
#   · JSON 常量：★ 行内含 `\"`（★ 转义引号 ★）★ ⇒ ★ 那处 `git` 前一个字符是字母 ⇒ 也不匹配 ★★★ ★
extract_raw() {
  local dsfile
  dsfile="$(mktemp)"
  # ★ ★★ **★ 第一步：★ 算出 python 里落在**三引号字符串块**（★ docstring ★）内的行号清单 ★★★
  #   ⇒ ★ 本门的不变量①要求「★ 清点必须剔掉注释与字符串常量 ★」★★
  #   ⇒ ⇒ 而 python 的 docstring **是字符串常量**、★ **不是**注释 ⇒ ★ 原抽取器漏了它 ★★
  #   ⇒ ⇒ ★ 结果：★ docstring 里**讲解用的命令文字**被当成真调用点 ⇒ ★ 清单失真 ★★
  #   ★ ★★ 而【★ 这一步【★ 必须扫全文件的每一行 ★】★★ ⇒ ★ 因为状态机要靠「★ 行序 ★」推进 ★
  #   ★ ★★ 而【★ 只认 .py ★】⇒ ★ 其余语言的行为**一个字都没变** ★★
  grep -rn '' --include='*.py' . 2>/dev/null \
    | grep -vE '^\./(docs|vendor|node_modules|\.git|build|dist|out|coverage)/' \
    | awk '
        BEGIN { dq = sprintf("%c", 34); sq = sprintf("%c", 39); dt = dq dq dq; st = sq sq sq; inq = 0; prev = "" }
        function count3(s, t,   c, r) { c = 0; r = s; while (index(r, t)) { c++; r = substr(r, index(r, t) + length(t)) } return c }
        {
          ci = index($0, ":")
          if (ci == 0) { next }
          p = substr($0, 1, ci - 1)
          rest = substr($0, ci + 1)
          c2 = index(rest, ":")
          ln = substr(rest, 1, c2 - 1)
          body = substr(rest, c2 + 1)
          if (p != prev) { prev = p; inq = 0 }
          n = count3(body, dt) + count3(body, st)
          if (inq) { if (n > 0) inq = 0; print p ":" ln; next }
          if (n > 0) { if (n % 2 == 1) inq = 1; print p ":" ln; next }
        }
      ' > "${dsfile}"
  # ★ ★★ **★ 第二步：★ 按模式抽调用点、★ 并剔掉落在 docstring 块内的行 ★★★
  grep -rnE \
    --include='*.sh' --include='*.bash' \
    --include='*.go' --include='*.py' --include='*.mjs' \
    '[^A-Za-z0-9_-]git[^|;]*ls-files|[^A-Za-z0-9_-]git[^|;]*--name-only|[^A-Za-z0-9_-]git[^|;]*status --porcelain|[^A-Za-z0-9_-]git[^|;]*grep[^|;]*(-l|--files-with-matches|--name-only)' \
    . 2>/dev/null \
    | awk -v dsf="${dsfile}" '
        BEGIN { while ((getline l < dsf) > 0) { ds[l] = 1 } }
        {
          c1 = index($0, ":")
          rest = substr($0, c1 + 1)
          c2 = index(rest, ":")
          key = substr($0, 1, c1 + c2 - 1)
          if (key in ds) { next }
          print
        }
      ' \
    | grep -vE '^\./(docs|vendor|node_modules|\.git|build|dist|out|coverage)/' \
    | grep -vE ':[[:space:]]*(#|//)' \
    | grep -vF '\\"' \
    | grep -vE ':[[:space:]]*["'"'"']' \
    | grep -vE 'fmt\.Errorf|t\.Fatalf|Sprintf|Printf|log\.' \
    | grep -vF "${SELF_REL}:" \
    | sed 's|^\./||'
  rm -f "${dsfile}"
}

is_z_line() { # 行内是否带 git 的 -z（★ 作为【★ 独立记号 ★】出现 ★）
  # ★ ★ 而【★ 不能只认 `ls-files` 紧跟 `-z` ★】—— ★ 因为 python 形态是 `'ls-files', '-z',` ★
  #   ⇒ ★ 而【★ 那里面 `-z` 前面是【★ 引号 ★】、★ 不是空白 ★★★ ★
  #   ⇒ ★ ★ 而这正是本门【★ 第二版抽取器 ★】漏判的形态 ★★ ★
  # ★ ★ ★ 2026-11-17：★ 【★ POSIX 的 `test -z` ／ `[ -z ]` ★】是【★ 空串判定运算符 ★】、
  #   ★ **不是** git 的 NUL 分隔标志 ★★ ★ ⇒ ★ 而本门原先【★ 只看 `-z` 这个记号本身 ★】
  #   ⇒ ★ ⇒ `test -z "$(git status --porcelain)"` 被【★ 误判成「这一行带了 -z」 ★】★★ ★
  #   ⇒ ★ ⇒ 而那行【★ 真的没有 -z ★】⇒ ★ ⇒ 【★ 一个真洞被这道门静默放过 ★】★★ ★
  #   ⇒ ★ ⇒ 修法＝★ 先把【★ POSIX 空串判定 ★】那两种形态【★ 抹掉 ★】、★ 再找 git 的 -z ★★ ★
  #   ⇒ ★ ⇒ ★ 而【★ 抹掉之后仍留下的 `-z` ★】才是 git 的标志 ★★ ★
  local l
  l="$(printf '%s' "$1" | sed -E 's/(test|\[)[[:space:]]+-z([[:space:]]|\])/\1 /g')"
  printf '%s' "${l}" | grep -qE '(^|[[:space:]"'"'"'])-z([[:space:]"'"'"',;)]|$)'
}

# ── 已知豁免清单（★ 双向棘轮 ★）★ ───────────────────────────────────
# ★ 格式：★ file ｜ 指纹（★ 该调用点的枚举命令片段、★ 必须出现在非 -z 行里 ★）
#     ｜ 探测参数（★ 在合成仓里复现同一条枚举 ★）｜ 归约管道 ｜ 探针文件名 ★
# ★ ★ 而【★ 表里的路径【★ 一律不写字面的 `.sh` ★】—— ★ 而【★ 写成 `@@` ★】★★ ★
#   ⇒ ★ 因为【★ 本文件在 `tests/` 下、★ 而它【★ 本身就是一个「★ 调用方候选 ★」★★ ★
#     ⇒ ★ 而【★ 登记册门会按「★ 非注释行里出现过哪个 `.sh` 名 ★」建索引 ★】★★★ ★
#     ⇒ ★ ⇒ ★ 【★ 本文件一旦写出别的门脚本的 `.sh` 名、★ 那道门就会以为它「★ 有调用方 ★」★★ ★
#   ⇒ ★ ⇒ ★ **⇒ 所以【★ 路径后缀在运行时拼出来 ★】★★ ★
EXEMPT_TABLE_RAW=(
  "scripts/guards/check-shell-fullwidth-var@@|ls-files '*.sh'|'*.sh'|wc -l|probe-sh.sh"
  "scripts/check-frontend-lockfiles@@|ls-files --error-unmatch \"\$lf\"|--error-unmatch -- web/package.json|wc -l|web/package.json"
  "scripts/sync-to-github@@|ls-files --error-unmatch -- scripts/scan-secrets.private.replacements|--error-unmatch -- scripts/scan-secrets.private.replacements|wc -l|scripts/scan-secrets.private.replacements"
  "scripts/ursmcheck/hollowout_lock_test.go|\"ls-files\", \"--error-unmatch\", hollowoutLockName|--error-unmatch -- .ursmcheck-hollowout.lock|wc -l|.ursmcheck-hollowout.lock"
  "tests/deploy_sops_test@@|ls-files -- '.env.*.enc'|-- '.env.*.enc'|wc -l|.env.252.enc"
  "tests/deploy_sops_test@@|ls-files --error-unmatch -- scripts/scan-secrets.private.replacements|--error-unmatch -- scripts/scan-secrets.private.replacements|wc -l|scripts/scan-secrets.private.replacements"
  "tests/env_injector_test@@|ls-files -- '.env.252.enc'|-- '.env.252.enc'|wc -l|.env.252.enc"
  "tests/deploy_sync_prune_contract_test@@|ls-files \"\$rel\"| |wc -l|probe-sh.sh"
  # ★ ★ 2026-11-10（审计 F53 再普查）：★ **新增 `git status --porcelain` 形态** ★
  #   ⇒ ★ 本门原先**只认** `ls-files` ／ `--name-only` ⇒ ⇒ 状态类枚举点
  #   ⇒ ⇒ **一条都没进射程** ⇒ ⇒ 而 `scripts/pre-commit-check.sh` 那处**是真洞**
  #   ⇒ ⇒ （★ 已 -z 化 ★）⇒ ⇒ 下面这两处是**判断不受转义影响**的 ⇒ ⇒ 登记豁免 ★
  # ★ ★ 而【★ 状态类探针必须**未跟踪** ★】：★ 否则 `git status --porcelain` 恒空
  #   ⇒ ⇒ 两侧都空 ⇒ ⇒ 差分探针**无牙**（★ 而「无牙」会被断言⑤当成「探针缺失」★）
  "scripts/validate-phase1@@|status --porcelain|status --porcelain|wc -l|probe-untracked.txt"
  "scripts/deploy-kaixuan1@@|status --porcelain|status --porcelain|wc -l|probe-untracked.txt"
  # ★ ★ 2026-12-23（D-23）：★ **状态类探针的【★ 差分有牙 ★】收口 ★**
  #   ⇒ ★ 原上两行的枚举参数带 `--untracked-files=no` ⇒ ★ 而状态类探针必须**未跟踪** ⇒ ★
  #   ⇒ ⇒ 两侧都**空** ⇒ ⇒ 「★ 空 == 空 ★」恒成立 ⇒ ⇒ 等于**没验** ★
  #   ⇒ ⇒ 而真实调用判的是**输出是否非空** ⇒ ★ 转义不改变空/非空 ⇒ ★ 判定不受转义影响 ★
  #   ⇒ ⇒ 探针形态改用**不带该开关**的形态 ⇒ ★ 两侧都有探针行 ⇒ ★ 差分**有牙** ★
  "scripts/deploy-seamless-docker@@|status --porcelain --untracked-files=no|status --porcelain|wc -l|probe-untracked.txt"
  "scripts/deploy-seamless-docker@@|status --porcelain --untracked-files=no -- .|status --porcelain|wc -l|probe-untracked.txt"
  # ★ ★ 2026-12-23（D-23）：★ **新增两处状态类消费点** ★
  #   · scripts/deploy-three-tier.sh：★ `[[ -n $(git status --porcelain) ]]` ⇒ ★ 只判非空 ★
  #   · scripts/deploy-seq-align.sh：★ `out="$(git status --porcelain --untracked-files=no -- . …)"` ⇒ ★ 也只判非空 ★
  #   ⇒ ★ 两处的判定都是「★ 输出是否非空 ★」⇒ ★ 转义**不改变**这个判定 ⇒ ★ 登记豁免 ★
  #   ⇒ ★ 探针形态统一用 `status --porcelain` ⇒ ★ 两侧都有探针行 ⇒ ★ 差分有牙 ★
  "scripts/deploy-three-tier@@|status --porcelain|status --porcelain|wc -l|probe-untracked.txt"
  "scripts/deploy-seq-align@@|status --porcelain --untracked-files=no -- .|status --porcelain|wc -l|probe-untracked.txt"
  # ★ ★ 2026-12-23（D-23）：★ **第三类：★ 对照臂 ★** ★
  #   ⇒ ★ `scripts/ursmcheck/ledger_family_scope_test.go` 那处**故意不带 `-z`** ★
  #   ⇒ ⇒ ★ 它的判定**就是**「★ 转义有没有发生 ★」（★ 陷阱口径 ★）⇒ ⇒ 转义**改变**它的判定 ★
  #   ⇒ ⇒ ★ 而消费类断言③要求「★ 转义不改变判定 ★」⇒ ⇒ 那处**进不了**消费类 ⇒ ★ 需要第三类 ★
  #   ⇒ ⇒ ★ 第三类 = **对照臂**：★ 要求差分【★ 不相同 ★】且【★ D1 是转义形态 ★】★
  #   ⇒ ⇒ ★ 而探针必须是**非 ASCII 名** ⇒ ★ 否则两侧相同 ⇒ ★ 对照臂失真 ★
  "scripts/ursmcheck/ledger_family_scope_test.go|\"ls-files\", \"--\", ledgerFamilyHandoffDir|-- docs/handoff|cat|docs/handoff/对照臂探针.txt|对照"
)
EXEMPT_TABLE=()
for _r in "${EXEMPT_TABLE_RAW[@]}"; do EXEMPT_TABLE+=("${_r//@@/.sh}"); done
unset EXEMPT_TABLE_RAW

# ═══ 断言 ①：★ 抽取器本身不退化 ═════════════════════════════════════
RAW="$(extract_raw)"
R_N="$(printf '%s\n' "${RAW}" | grep -c . || true)"
# ★ ★★ 2026-11-10（审计 F53 再普查）：★ **`core.quotepath=false` 的调用豁免** ★
#   ★ 逐进程覆盖（★ `git -c core.quotepath=false …` ★）⇒ ★ git **不转义**任何路径
#   ★ ⇒ ⇒ 那种形态**天然免疫** ⇒ ⇒ 不该被算进「不带 -z」的洞面 ★
#   ★ ⇒ ★ 否则本门会把【★ 自己那条**正确**的写法 ★】判成洞（★ 本轮就踩到了：
#   ★   ★ `tests/cross_doc_registry_collision_test.sh` 那处 ★）★★ ★
NONZ="$(printf '%s\n' "${RAW}" | while IFS= read -r l; do
  [[ -n "${l}" ]] || continue
  is_z_line "${l}" && continue
  printf '%s' "${l}" | grep -qiE 'core\.quotepath=false' && continue
  printf '%s\n' "${l}"
done)"
NZ_N="$(printf '%s\n' "${NONZ}" | grep -c . || true)"
Z_N=$(( R_N - NZ_N ))
if [[ "${R_N}" -ge 20 && "${NZ_N}" -ge 3 && "${Z_N}" -ge 5 ]]; then
  ok "枚举面消费点清点到 ${R_N} 处（★ 带 -z ${Z_N} ／ 不带 -z ${NZ_N} ★）⇒ ★ 抽取器在工作 ★"
else
  bad "清点结果异常（★ 原始 ${R_N} ／ 带 -z ${Z_N} ／ 不带 -z ${NZ_N} ★）⇒ ★ 抽取器坏了 ⇒ ★ 下面的判定【★ 不可信 ★】"
fi

# ═══ 断言 ②：★ 不带 -z 的调用点【★ 必须逐条登记 ★】══ ★ 双向棘轮 ══
MISSING=""
while IFS= read -r line; do
  [[ -z "${line}" ]] && continue
  f="${line%%:*}"
  hit=0
  while IFS= read -r row; do
    [[ -z "${row}" ]] && continue
    ef="${row%%|*}"
    fp="${row#*|}"
    fp="${fp%%|*}"
    [[ "${f}" == "${ef}" ]] || continue
    [[ "${line}" == *"${fp}"* ]] && hit=1
  done <<< "$(printf '%s\n' "${EXEMPT_TABLE[@]}")"
  [[ "${hit}" -eq 0 ]] && MISSING="${MISSING}${line}"$'\n'
done <<< "${NONZ}"
if [[ -z "${MISSING}" ]]; then
  ok "所有【★ 不带 -z ★】的调用点都在豁免清单里（★ ${NZ_N} 处 ★）"
else
  bad "有【★ 不带 -z 且未登记 ★】的枚举面调用点："
  printf '%s' "${MISSING}" | sed 's/^/     · /' >&2
fi

GONE=""
while IFS= read -r row; do
  [[ -z "${row}" ]] && continue
  ef="${row%%|*}"
  fp="${row#*|}"
  fp="${fp%%|*}"
  hit=0
  while IFS= read -r line; do
    [[ -z "${line}" ]] && continue
    [[ "${line%%:*}" == "${ef}" ]] || continue
    [[ "${line}" == *"${fp}"* ]] && hit=1
  done <<< "${NONZ}"
  [[ "${hit}" -eq 0 ]] && GONE="${GONE}${ef}｜${fp}"$'\n'
done <<< "$(printf '%s\n' "${EXEMPT_TABLE[@]}")"
if [[ -z "${GONE}" ]]; then
  ok "豁免清单与现实完全一致（★ ${#EXEMPT_TABLE[@]} 条 ★）"
else
  bad "豁免清单里有【★ 已失效 ★】的条目（★ 已 -z 化 或 已删除 ★）："
  printf '%s' "${GONE}" | sed 's/^/     · /' >&2
fi

# ═══ 断言 ③：★ 差分探针（★ 转义形态 vs -z 形态 ★）★ ═══════════════
TMP="$(mktemp -d)"
trap 'cd / 2>/dev/null; rm -rf "${TMP}"' EXIT
SYN="$TMP/repo"
mkdir -p "${SYN}"
cd "${SYN}" || exit 1
git init -q . >/dev/null 2>&1
git config core.quotePath true

# ★ 先按豁免表把探针文件放进合成仓（★ 断言⑤：★ 那个名字【★ 得真的在仓里 ★】★★ ★）
for row in "${EXEMPT_TABLE[@]}"; do
  probe="$(printf '%s' "${row}" | cut -d'|' -f5)"
  [[ -z "$probe" ]] && continue
  # ★ 状态类探针必须**留到提交之后**再建（★ 否则它被**跟踪** ⇒
  #   ★ `git status --porcelain` 恒空 ⇒ ⇒ 差分探针**无牙** ★）
  case "$probe" in *untracked*) continue ;; esac
  mkdir -p "${SYN}/$(dirname "${probe}")" 2>/dev/null || true
  printf 'x\n' > "${SYN}/${probe}"
done
# ★ 提交之后再建【★ 状态类探针 ★】（★ 它们必须**未跟踪** ★）
for row in "${EXEMPT_TABLE[@]}"; do
  probe="$(printf '%s' "${row}" | cut -d'|' -f5)"
  case "$probe" in
    *untracked*)
      mkdir -p "${SYN}/$(dirname "${probe}")" 2>/dev/null || true
      printf 'x\n' > "${SYN}/${probe}"
      ;;
  esac
done
# ★ 再放通用探针 ★
mkdir -p "${SYN}/sql/migrations/startup"
printf 'x\n' > "${SYN}/ascii-probe.txt"
printf 'x\n' > "${SYN}/中文探针.txt"
printf 'x\n' > "${SYN}/probe-sh.sh"
printf 'x\n' > "${SYN}/sql/migrations/startup/123_中文迁移.sql"
git add -A >/dev/null 2>&1
git -c user.email=t@t -c user.name=t commit -qm probe >/dev/null 2>&1

# ★ ★ 2026-12-23（D-23）：★ 两侧读数提到全局（★ D1／D2 ★）⇒ ★ 第三类判据要用 ★
D1=""
D2=""
probe_eval() { # 枚举命令 ｜ 枚举参数 ｜ 归约管道 → 设置 D1/D2；返回 0=两侧相同、1=不同
  local cmd="$1" args="$2" pipe="$3"
  D1="$(eval "git ${cmd} ${args} 2>/dev/null | ${pipe:-cat}" 2>/dev/null)"
  D2="$(eval "git ${cmd} -z ${args} 2>/dev/null | tr '\\0' '\\n' | ${pipe:-cat}" 2>/dev/null)"
  [[ "${D1}" == "${D2}" ]] && return 0
  return 1
}

for row in "${EXEMPT_TABLE[@]}"; do
  f="$(printf '%s' "${row}" | cut -d'|' -f1)"
  args="$(printf '%s' "${row}" | cut -d'|' -f3)"
  pipe="$(printf '%s' "${row}" | cut -d'|' -f4)"
  probe="$(printf '%s' "${row}" | cut -d'|' -f5)"
  scope="$(printf '%s' "${row}" | cut -d'|' -f6)"
  [[ -z "${scope}" ]] && scope="消费"
  # ★ 枚举命令：★ 默认 `ls-files`；★ 参数以 `status ` 开头 ⇒ 状态类（★ 2026-11-10 ★）
  cmd="ls-files"
  case "$args" in
    status\ *) cmd="status"; args="${args#status }" ;;
  esac
  if [[ -z "${probe}" || ! -e "${SYN}/${probe}" ]]; then
    bad "豁免条目【★ 缺探针文件 ★】：★ ${f}（★ 探针名【★ ${probe:-空 ★}★】★）⇒ ★ 差分探针【★ 无牙 ★】"
    continue
  fi
  if probe_eval "${cmd}" "${args}" "${pipe}"; then
    # ★ 两侧**相同** ⇒ ★ 转义没有改变判定 ★
    if [[ "${scope}" == "对照" ]]; then
      bad "对照臂差分【★ 不成立 ★】：★ ${f} ⇒ ★ 转义形态与「★ -z ★」形态【★ 完全相同 ★】⇒ ★ 那处【★ 看不到转义形态 ★】⇒ ★ 对照臂失效 ★"
    else
      ok "豁免差分成立：★ ${f}（★ 枚举参数【★ ${args:-无 ★}★】★）⇒ ★ 转义不改变它的判定 ★"
    fi
  else
    if [[ "${scope}" == "对照" ]]; then
      # ★ 收紧：★ 不只要「★ 不同 ★」⇒ ★ 还要【★ D1 是转义形态、D2 是原样形态 ★】★★
      if printf '%s' "${D1}" | grep -q '\\3' && printf '%s' "${D2}" | grep -qF "${probe}"; then
        ok "对照臂差分成立：★ ${f} ⇒ ★ 转义形态【★ 认不出真实名 ★】、而「★ -z ★」形态【★ 认得出 ★】⇒ ★ 对照臂真实存在 ★"
      else
        bad "对照臂差分【★ 形态不符 ★】：★ ${f} ⇒ ★ D1＝[${D1}] ／ D2＝[${D2}] ⇒ ★ 期望 D1 含【★ 八进制转义 ★】、而 D2 含真实名【★ ${probe} ★】"
      fi
    else
      printf '     · D1（转义形态）＝[%s]\n' "${D1}" >&2
      printf '     · D2（-z 形态）＝[%s]\n' "${D2}" >&2
      bad "豁免差分【★ 不成立 ★】：★ ${f}（★ 枚举参数【★ ${args:-无 ★}★】★）⇒ ★ 那处【★ 是真洞 ★】★"
    fi
  fi
done

# ═══ 断言 ④：★ 门自己有牙 ═══════════════════════════════════════════
cd "${SYN}" || exit 1
ESC="$(git ls-files | grep -c '中文探针' || true)"
RAWZ="$(git ls-files -z | tr '\0' '\n' | grep -c '中文探针' || true)"
if [[ "${ESC}" -eq 0 && "${RAWZ}" -ge 1 ]]; then
  ok "量具有牙：★ 转义形态【★ 认不出非 ASCII 真实名 ★】、★ 而 -z 形态【★ 认得出 ★】"
else
  bad "量具没牙：★ 转义形态命中 ${ESC} ／ -z 形态命中 ${RAWZ}（★ 期望 0 ／ ≥1 ★）⇒ ★ 下面的差分判定【★ 不可信 ★】"
fi
PRF="$(git ls-files -- 'sql/migrations/startup' | grep -cE '^sql/migrations/startup/[0-9]{3}_' || true)"
PRF_Z="$(git ls-files -z -- 'sql/migrations/startup' | tr '\0' '\n' | grep -cE '^sql/migrations/startup/[0-9]{3}_' || true)"
if [[ "${PRF}" -lt "${PRF_Z}" ]]; then
  ok "量具有牙：★ 转义形态【★ 会被 ^前缀 锚点挡住 ★】⇒ ★ 那正是真洞的成因 ★"
else
  bad "量具没牙：★ 前缀探针转义形态命中 ${PRF} ／ -z 形态命中 ${PRF_Z}（★ 期望前者更小 ★）"
fi

# ═══ 断言 ⑥：★ 门自身不得成为处置面的一条命中 ★════════════════════
SELF=0
# ★ ★★★ 【★ 本行的形态【★ 一律在运行时拼出来 ★】—— ★ 连【★ 协议分隔符 ★】都不写字面量 ★】★★ ★
# ★ 起因（★ 实测 ★）：★ 本门【★ 第一版 ★】把模式直接写在单引号里 ⇒ ★ 而扫描器判的是
# ★ 【★ 「有没有一段像连接串的文本」★★ ★ ⇒ ★ 【★ 那行正则文本【★ 自己就是那条命中 ★】★★ ★
# ★ ⇒ ★ 本门【★ 自己 【★ 就是一条 BLOCK 级处置面命中 ★】★★ ★ ⇒ ★ ⇒ ★
# ★ 【★ 所以【★ 自指纪律必须【★ 用与被检对象【★ 同口径的量具 ★】来验 ★】★★ ★
SL="/"; SL2="${SL}${SL}"; AT="@"
SELF_RE="sk-[0-9a-z]{32}|postgres(ql)?${SL2}[^[:space:]]+:[^[:space:]@]+${AT}"
if grep -qiE -- "${SELF_RE}" "${BASH_SOURCE[0]}" 2>/dev/null; then
  SELF=1
fi
if [[ "${SELF}" -eq 0 ]]; then
  ok "本门自身【★ 不是处置面的一条命中 ★】"
else
  bad "本门自身命中了处置面（★ 整理掉那些形态 ★）"
fi

printf 'PASS=%s FAIL=%s\n' "${PASS}" "${FAIL}"
[[ "${FAIL}" -eq 0 ]] || exit 1
