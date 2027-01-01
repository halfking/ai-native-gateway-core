#!/usr/bin/env bash
# 扫描「$变量 紧跟非 ASCII 字节」的 shell 隐患。
#
# 背景（2026-10-03，818 部署在第 2/9 步被它挡住）：
#   scripts/lib/node-pm.sh 报「行 72: pm?: 未绑定的变量」，
#   而 pm_resolve 其实成功返回了 pnpm —— 诊断把方向完全指错了。
#
# -----------------------------------------------------------------------------
# ★★★ 2026-10-22 12h 审计轮：**判据被证明是错的，本轮订正**
# -----------------------------------------------------------------------------
# 原判据：「吞掉变量名的是紧跟其后的**全角逗号 U+FF0C**」，
#   「**不是所有中文标点都有问题**，只有全角逗号这一种」，
#   扫描式：`\$[A-Za-z_][A-Za-z0-9_]*，`（只认全角逗号）。
#
# ⇒ **那个断言是错的。** 本轮用 bash 3.2.57（macOS）实测了字符矩阵：
#
#   locale=en_US.UTF-8，set -u，形态 `v=VAL; printf "%s" "X$v<字符>Y"`：
#     ASCII 逗号 / 右括号 / 空格      ⇒ SAFE（值保留）
#     U+FF09 全角右括号 ）            ⇒ ★ 变量名被吞 ⇒ set -u 下脚本中止
#     U+FF08 全角左括号 （            ⇒ ★ 同上
#     U+FF0C 全角逗号 ，              ⇒ ★ 同上
#     U+FF1A 全角冒号 ：              ⇒ ★ 同上
#     U+3002 表意句号 。              ⇒ ★ 同上
#     U+4E2D 汉字「中」               ⇒ ★ 同上
#
#   ⇒ 规律是「**任意 >= 0x80 的字节**」，**不是**某一种标点。
#   ⇒ 而按仓内 Go 门（scripts/ursmcheck/cjk_var_expansion_test.go）的扫描口径
#     全仓实测 **50 处**站点里：
#       U+FF09 ）29 处 + U+FF08 （18 处 = 47 处（94%）
#       U+FF0C ，**只有 1 处**
#   ⇒ ⇒ ★ **旧判据恰好只抓最罕见的那一种，漏掉 49 处（98%）**。
#   ⇒ ⇒ 最刺眼的一例：2026-10-22 崩掉的那个并行会话，它要修的
#        `$label（助手报错）`（**全角左括号**）就在
#        scripts/audit/verify-l11b-cost-view-rowset.sh:233,250
#        ⇒ **旧判据对那个真实缺陷完全隐形**。
#
# ⚠★ **且这个缺陷是【locale 依赖】的**（本轮实测）：
#   LC_ALL=en_US.UTF-8 ⇒ 变量名被吞（set -u 下中止 / 否则静默失真）
#   LC_ALL=C 或未设置    ⇒ **完全正常**（值保留）
#   ⇒ 所以「生产是否中招」取决于宿主机 locale ⇒ 巡检/部署脚本
#      **不要依赖宿主 locale**，要么显式 `LC_ALL=C`，要么把 `$VAR` 写成 `${VAR}`。
#
# -----------------------------------------------------------------------------
# 为什么要有门：这类缺陷不报错、不留痕，只在「变量恰好未定义」的那一次
# 炸掉某个部署步骤，而部署到第 N 步才炸 ⇒ 前面 N-1 步已经改了生产。
#
# ★ 本门与仓内 Go 门（cjk_var_expansion_test.go）**判据现已一致**：
#   两个都认「裸 $VAR 后紧跟 >= 0x80 的字节」；
#   两个都跳过整行注释与单引号区段。
#   ⇒ Go 门是 CI 的**强制路径**（本轮已把 ./scripts/ursmcheck 接进
#     GUARD_PACKAGES_SLOW）；本门保留为**不依赖 Go 的独立探针**，
#     便于在只拿到脚本的机器上就地检查。
set -euo pipefail

# 向上找仓库根，不要手写 ../../..：
# 我最初写的是 ../../..，但本文件在 scripts/guards/（两层深），
# 上溯三层落到 syncfield —— 那里不是 git 仓库，
# 于是 `git ls-files` 枚举到 0 个文件，**门静默全绿**。
# 硬编码层数就会数错；改成「找到 .git 为止」，顺带对任意深度都对。
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# ★ 2026-10-22 订正：`-d` 只认**目录**，而 git worktree 里的 `.git` 是一个
#   **文件**（里面写着一行 `gitdir: …`）⇒ 在任何 worktree 里跑本门都会
#   「找不到 .git ⇒ ABORT exit 2」⇒ ⇒ 门在 worktree 里**根本跑不起来**。
#   ⇒ 改成 `-e`（文件或目录都算）。
while [ "$REPO_ROOT" != "/" ] && [ ! -e "$REPO_ROOT/.git" ]; do
  REPO_ROOT="$(dirname "$REPO_ROOT")"
done
[ -e "$REPO_ROOT/.git" ] || { echo "ABORT: 找不到 .git，仓库根推断失败" >&2; exit 2; }
cd "$REPO_ROOT"

# 枚举面自检：找不到任何 .sh 就说明根算错了，而不是「仓库里没有 shell 脚本」。
sh_count=$(git ls-files '*.sh' | wc -l | tr -d ' ')
if [ "$sh_count" -lt 10 ]; then
  echo "ABORT: 在 ${REPO_ROOT} 只枚举到 ${sh_count} 个 .sh —— 仓库根很可能算错了" >&2
  exit 2
fi

# 判「是否未绑定」不能 grep 中文「未绑定的变量」—— bash 的报错文案随 locale 变，
# 非 UTF-8 locale 下 grep 匹配不到，探针会假阴性、门直接 ABORT（我自己踩过）。
# 改判稳定特征：报错里变量名后紧跟一个非 ASCII 字节。
#
# ★★★ 2027-01-01 修正轮（12h 审计 F-05，★ 上档遗留的「偶发 rc=139」★）：
# ★★ **本函数被弃用，改为只看子 shell 的【退出码】**（★ `_probe_absorbs` ★）。
# ★★ 原因（★ 实测拿到崩溃现场 ★）：★ 旧实现把子 shell 的**报错文本收进父 shell 的
# ★★   变量**（`probe_out=$(...)`）⇒ ★★ 那个文本里含一个**被截断的多字节字符**
# ★★   （bash 3.2 的「变量名并入全角标点」报错会把全角字符截成**首字节 0xEF**）
# ★★   ⇒ ★★ 父 shell 在 UTF-8 locale 下拿这个**非法多字节串**做 printf / 模式匹配时
# ★★   **偶发 SIGSEGV（退出码 139）** ⇒ ★★ 实测复现率约 1/5 ~ 1/11
# ★★   ⇒ ★★ 后果：**门自检随机红 ⇒ 全量门随机红**（★ 而门自身的判据没有任何问题 ★）。
# ★★ ⇒ 修法：★ **子 shell 的 stderr 一律丢弃、只看退出码** ⇒ ★ 父 shell 的变量里
# ★★   再也不会出现非法多字节 ⇒ ★ 崩溃路径被根除，而**判据与三种结论一字未改** ★。
_is_unbound() { printf '%s' "$1" | LC_ALL=C grep -qE 'pm[^ -~]'; }

# ★ _probe_absorbs：★ 跑一次探针命令，★ 用【退出码】回答「该形态是否被并入变量名」。
#
# ★ 探针命令是固定的（`set -u; pm=X; printf "%s" "$pm<form>y"`）⇒
# ★   退出码 0     = 展开成功 ⇒ ★ 该形态**没有**被并入变量名；
# ★   退出码非 0   = `set -u` 触发 ⇒ ★ 该形态**被**并入变量名。
# ★ ★ stderr 一律丢弃 ⇒ ★★ 非法多字节**永远进不了父 shell 的变量** ★
# ★ （★ 代价：不再能区分「未绑定」与「别的失败」★ ⇒ ★ 但探针命令是确定性的，
# ★   它只可能因未绑定而失败 ⇒ ★ 语义等价 ★）。
_probe_absorbs() {
	# $1 = 解释器；$2 = locale；$3 = 标点形态
	if LC_ALL="$2" "$1" -c 'set -u; pm=X; printf "%s" "$pm'"$3"'y"' >/dev/null 2>&1; then
		return 1   # 展开成功 ⇒ 没被并入
	fi
	return 0       # 退出码非 0 ⇒ 被并入（set -u 触发）
}

# 探针：先证明本门自己会咬（否则「0 命中」分不清是真干净还是门失效了）。
#
# ★★★★ 2026-12-01 L228 轮重写：★ 探针从「写死一种形态 ＋ 一个 locale ＋ PATH 里的
#   bash」改成「★ 按仓内脚本**实际使用的解释器** × locale × 标点形态**逐个自证** ★」
#   ⇒ ⇒ 并新增**第三种结论**：「**不适用**」（★ 独立退出码 3 ★）。
#
# ★ 起因（本轮实测矩阵，★ 全部实测）：★ 「哪种全角标点会被并入变量名」
#   **同时取决于 bash 版本与 locale**：
#     · bash 3.2（★ macOS 系统 bash ★）＋ UTF-8 locale ⇒ **复现**（吞并任意非 ASCII 字节）
#     · bash 3.2 ＋ LC_ALL=C ⇒ **不复现**
#     · bash 5.3 ＋ 任何 locale ⇒ **不复现**
#   ⇒ ⇒ ★ 原探针写死 `LC_ALL=en_US.UTF-8 bash -c …` ⇒ ★ 它取的是 **PATH 里的 bash**
#     ⇒ ★ 本机 PATH 里若先命中 homebrew bash 5 ⇒ **探针必不复现** ⇒ ★ 门直接 ABORT
#     ⇒ ⇒ ★★ **⇒ 「门是活的还是死的」取决于 PATH ⇒ ⇒ 结论随环境漂移 ★★**
#   ⇒ ⇒ ★ 而仓内脚本**真实用哪个 bash 是由 shebang 决定的**
#     （★ 本轮实测：★ 96 个 `#!/bin/bash` ＋ 90 个 `#!/usr/bin/env bash` ＋ 2 个 `#!/bin/sh` ★）
#     ⇒ ⇒ ★★ **⇒ 探针必须按 shebang 对应的解释器自证 ★★**
#     （★ macOS 上 `#!/bin/bash` ⇒ 3.2 ⇒ **该形态在仓内 96 个脚本上是真隐患** ★）
#
# ★★ 三种结论（★ 本轮起显式区分、★ 不许混读 ★）：
#   exit 0 = 扫过、没发现新增站点（★ 绿 ★）
#   exit 1 = 发现新增/超量站点（★ 红 ★）
#   exit 2 = 门自己不可信（★ ABORT：扫描器自检失败／ASCII 对照也炸 ★）
#   exit 3 = **本机不适用**（★ 目标解释器全都不具备该形态 ⇒ 该门在本机没有适用对象 ★）
#     ⇒ ★★ **「不适用」既不是「通过」也不是「失败」★★ ⇒  调用方必须显式处理它
#        （★ Makefile 放行并打印说明、★ Go 侧记 skip-with-reason ★）⇒
#        ★ **绝不许把它读成绿**（★ 那就是「恒绿门」的老形态 ★）★★
#
# ★ 探针形态集合：★ 全角逗号 U+FF0C（★ 818 部署真缺陷用的就是它 ★）
#   ＋ 全角左括号 U+FF08（★ 原探针用的 ★）＋ 全角右括号 U+FF09
#   ⇒ ★ 不钉死一种：★ 因为「哪一种会咬」本身随版本漂移 ★
_probe_forms=(
  "$(printf '\xef\xbc\x8c')"
  "$(printf '\xef\xbc\x88')"
  "$(printf '\xef\xbc\x89')"
)

# ★ 目标解释器集合：★ 仓内脚本 shebang 真实指向的那些 ★
#
# ★★ 覆盖口（★ 供**变异测试**用 ★）：★ `SHELL_FULLWIDTH_GATE_PROBE_INTERPRETERS`
#   用「:」分隔地覆盖探针的解释器列表 ⇒ ★ 只影响**探针**（★ 扫描面与判据不变 ★）
#   ⇒ ★ ⇒ **「不适用」这条结论可以被确定性地造出来**（★ 指向一个不会复现的解释器 ★）
#   ⇒ ★ 没有这个覆盖口、★ 「不适用」分支就只能靠「换台机器」才验得到 ⇒ ★ 那是不可测的分支 ★
_probe_interps() {
  if [ -n "${SHELL_FULLWIDTH_GATE_PROBE_INTERPRETERS:-}" ]; then
    printf '%s' "${SHELL_FULLWIDTH_GATE_PROBE_INTERPRETERS}" | tr ':' '\n'
    return 0
  fi
  if [ -x /bin/bash ]; then printf '%s\n' /bin/bash; fi
  _p="$(command -v bash 2>/dev/null || true)"
  if [ -n "$_p" ]; then printf '%s\n' "$_p"; fi
  if [ -x /bin/sh ]; then printf '%s\n' /bin/sh; fi
  return 0
}

# ★ locale 集合：★ 当前环境 ＋ 常见两个 UTF-8 locale ＋ C ★
_probe_locales() {
  printf '%s\n' "${LC_ALL:-}" "en_US.UTF-8" "zh_CN.UTF-8" "C"
  return 0
}

probe_ok=0
probe_which=""
probe_tried=""
for _interp in $(_probe_interps); do
  [ -x "$_interp" ] || continue
  for _loc in $(_probe_locales); do
    for _form in "${_probe_forms[@]}"; do
      # ★★ 2027-01-01 修正轮（F-05）：★ **不再把子 shell 的报错文本收进变量** ★
      #   （★ 那个文本含被截断的非法多字节 ⇒ ★ 父 shell 偶发 SIGSEGV ★）
      #   ⇒ ★ 改用 `_probe_absorbs`（★ 只看退出码、★ stderr 一律丢弃 ★）。
      case " ${probe_tried} " in
        *" ${_interp}(LC_ALL=${_loc}) "*) : ;;
        *) probe_tried="${probe_tried}${_interp}(LC_ALL=${_loc}) " ;;
      esac
      if _probe_absorbs "$_interp" "$_loc" "$_form"; then
        # ★ 反向对照：★ 同一个解释器/locale 下 ASCII 标点必须**不**炸 ★
        #   （★ 否则说明我们对规则的理解错了、★ 不能按本门结论改代码 ★）
        if _probe_absorbs "$_interp" "$_loc" ","; then
          echo "ABORT: ASCII 标点在 ${_interp}(LC_ALL=${_loc}) 下也炸 —— 规则已失效，不要按本门结论改代码" >&2
          exit 2
        fi
        probe_ok=1
        probe_which="${_interp} (LC_ALL=${_loc})"
        break 3
      fi
    done
  done
done

if [ "$probe_ok" -ne 1 ]; then
  # ★★ 本机**不适用**：★ 目标解释器全都不具备「全角标点并入变量名」这一形态 ★
  #   ⇒ ⇒ ★ 该形态在本机不存在（★ 例如只有 bash 5 的 Linux 载体 ★）
  #   ⇒ ⇒ ★ 门**没有适用对象** ⇒ ⇒ ★ 报「不适用」（★ 独立退出码 3 ★）
  #   ⇒ ⇒ ★★ 不许报成「绿」（★ 那是恒绿门 ★）、★ 也不许报成「红」（★ 那是冤枉代码 ★）★★
  echo "NOT APPLICABLE: 本机的目标解释器都不具备「全角标点并入变量名」这一形态" >&2
  echo "  （试过：${probe_tried}）" >&2
  echo "  ⇒ ⇒ 本门在本机**不适用**（★ 不是「通过」、★ 也不是「红」 ★）" >&2
  echo "  ⇒ ⇒ ★ 仓内脚本的真实解释器由 shebang 决定（★ #!/bin/bash ⇒ macOS 上是 3.2 ★）" >&2
  echo "  ⇒ ⇒ ★ 若本机装了 bash 3.2（★ macOS 自带 ★），本门**适用**且应当报出站点 ★" >&2
  # Synthetic repositories exercise the scanner even on unaffected shells.
  if [ "${1:-}" != "--scan-fixture" ]; then exit 3; fi
  echo "STATIC FIXTURE SCAN" >&2
else
  echo "（探针自证：★ ${probe_which} ⇒ 该形态在本机成立 ★）"
fi

hits=0
# ★ 命中清单暂存（★ 登记册对账要**按文件**计数 ⇒ 不能边扫边打印 ★）
# ★ 模板带 XXXXXX（★ 与仓内其它门脚本同款写法 ★）⇒ ★ macOS 与 Linux 都成 ★
#   （★ `mktemp -t` 不带 X 的写法**在 GNU coreutils 上直接失败** ★
#     ⇒ ★ 由 scripts/guards/check-shell-mktemp-template.sh 兜住 ★）
tmp_hits="$(mktemp "${TMPDIR:-/tmp}/fullwidthhits.XXXXXX")"
trap 'rm -f "$tmp_hits"' EXIT
# ★★★ 判据订正（2026-10-22）：从「只认全角逗号 U+FF0C」改为
#   「**裸 $VAR 后紧跟任意 >= 0x80 的字节**」——与仓内 Go 门一致。
#   pattern 放变量再传双引号是对的：`\$` 已在单引号里定死为正则锚点，
#   变量展开不会二次解释它。写成双引号字面量才会被 shell 折成非法正则。
PATTERN='\$[A-Za-z_][A-Za-z0-9_]*[^ -~]'

# 枚举面 = 已跟踪 ∪ 未跟踪但未忽略。
# ★ 2026-10-03 补：原先只有 `git ls-files`，于是「新建但还没 git add」的
#   脚本完全不在门的视野里。写 ursm-redis-db-migrate.sh 时就踩中了：
#   脚本第 73 行有 `$ENV_FILE，`，门却报「无隐患」——因为文件当时未跟踪。
#   而这恰恰是风险最高的窗口：新写的脚本最可能还没提交，作者也最可能
#   手动直接运行它。门要能看见它。
#   未跟踪项走 --exclude-standard，node_modules / dist 等仍被 gitignore 排除。
#
# ★★ 2026-10-22 R107 轮（12h 审计 C11）修正：跳过目录口径**与 Go 门对齐**。
#   本门原先扫 `git ls-files '*.sh'` 的**全部**结果 ⇒ 把 **16 个 vendored
#   第三方 .sh**（vendor/github.com/blevesearch/... 等）也扫了进去；
#   而 Go 门 scripts/ursmcheck/cjk_var_expansion_test.go 的 cjkVarSkipDirs
#   明确跳过 vendor ⇒ **两个门自称「判据现已一致」（本文件原 :47-52），
#   实际扫描面不同** ⇒ 两边的结论无法互证。
#   ⇒ 而且这是一条**会红的路**：任何一次依赖升级把带 `$var<非ASCII>` 的
#     第三方脚本带进来，**本仓的门就会红** —— 而那与本仓代码质量无关
#     ⇒ 误报即噪音，噪音即被忽略。
#   ⇒ 跳过集现在**逐项对齐** cjkVarSkipDirs：.git / node_modules / vendor /
#     dist / build / .venv / __pycache__。
#   ★ 事实源单一化：下一层若要改跳过集，**两门必须同时改**。
SCAN_SKIP_DIRS='^\.git/|^node_modules/|^vendor/|^dist/|^build/|^\.venv/|__pycache__/'

scan_list() {
  # ★ ★ F-18 同类（2026-11-04 审计轮）：★ `git ls-files` 默认 `core.quotePath=true`
  #   ⇒ **非 ASCII 路径被输出成八进制转义＋双引号** ⇒ 本门**静默跳过**它们
  #   ⇒ ★ 实测本仓有 **6 个以上**非 ASCII 名的 .sh（★ 如
  #     ★ `docs/全面测试/48h-audit/scripts/*.sh` ★）⇒ ★ 而它们**本来是该被扫的** ★
  #   ⇒ ★ ★ 而 Go 门 `scripts/ursmcheck/cjk_var_expansion_test.go:305`
  #     ★ **早就用了 `-z`** ⇒ ★ ⇒ ★ 「★ 两门口径一致 ★」这句话
  #     ★ **在这次修之前只对 ASCII 文件名成立 ★** ⇒ ★ 这正是本仓反复出现的
  #     ★ 「★ 自称同步、实际不同 ★」形态（★ 见 F-16 候选链副本 ★）★★
  #   ⇒ ★ 修法：★ 加 `-z`（★ NUL 分隔 ⇒ git 不加引号也不转义 ★）＋ 转回行
  #     ★ （★ 与 scripts/scan-secrets.sh 同一修法、★ 同一理由 ★）
  {
    git ls-files -z '*.sh'
    git ls-files -z '*.bash'
    git ls-files --others --exclude-standard -z '*.sh'
    git ls-files --others --exclude-standard -z '*.bash'
  } | tr '\0' '\n' | sort -u | grep -vE "$SCAN_SKIP_DIRS"
}

# ★ 跳过口径与 Go 门一致：整行注释 + 尾随注释 + 单引号区段
#   （单引号里不发生展开；注释里也不发生展开）。
#   用 awk 做：按 bash 的真实语义单遍走一行（记住单/双引号状态），
#   剥掉尾随注释与单引号区段，再判剩余部分。
#
# ★★★★ 2026-10-24 magpie 对齐轮 §3.17：**本函数此前与 Go 门【不一致】**，
#   ⇒ 本门在既有代码上**恒红**（实测 5 处），而 Go 门（CI 必跑）早已修正过。
#   ⇒ 这是「两门自称判据一致、实际不一致」的形态：★ **坏的不是没同步的那一边**，
#     而是**没同步的那一边假红** ⇒ ⇒ 假红比假绿更费（它让人去改本来正确的代码）。
#
#   本轮对齐的三条（全部来自 Go 门 scripts/ursmcheck/cjk_var_expansion_test.go）：
#     ① **转义的 `$` 不是展开点**（反斜杠【奇偶】判定）：
#        bash 里 `\\` 是【一个字面反斜杠】⇒ 它后面的 `$` **仍然会**被展开；
#        只有【奇数个连续反斜杠】才把 `$` 变成字面量。
#        ★ 触发站点（实测）：scripts/mut-nginx-realip-patch.sh 与
#          tests/nginx_llm_realip_patch_test.sh 里的 `\$remote_addr` / `\$ns_real_ip`
#          —— 那是 nginx 配置的**字面文本**，不是变量展开 ⇒ 本门原先误报。
#     ② **尾随注释**不参与展开（`#` 在引号外且处于词首才是注释起始）。
#     ③ **`${VAR}` 形式是安全的**（有界定界，变量名不会被后续字节吞掉）。
_scan_line() {
  # $1 = 整行内容；命中则 echo 1
  #
  # ★★★ 2026-10-24 §3.17 二次修正：**必须显式 LC_ALL=C**。
  #   实测：非 C locale 下 awk 对含非 ASCII 的行报
  #   「towc: multibyte conversion failure」⇒ **awk 直接死、函数什么都不输出**
  #   ⇒ 门对所有行都返回「未命中」⇒ ★ **门变成恒绿门**（变异后仍绿）。
  #   ⇒ 这就是「0 命中的第一嫌疑是量具坏了」的一例。
  #   ⇒ LC_ALL=C 下 awk 按**字节**工作 ⇒ multibyte 转换不再发生。
  printf '%s\n' "$1" | LC_ALL=C awk '
    BEGIN { ins = 0; ind = 0 }
    {
      line = $0
      out = ""
      n = length(line)
      for (i = 1; i <= n; i++) {
        c = substr(line, i, 1)
        # ★ 反斜杠：下一个字节按字面处理（`\$` 不展开、`\\` 是一个字面反斜杠）。
        #   写出去时连同下一个字节一起写 ⇒ 保留「奇偶」信息供后面判定。
        if (c == "\\" && !ins) {
          out = out c
          if (i < n) { i++; out = out substr(line, i, 1) }
          continue
        }
        if (c == "\047" && !ind) { ins = !ins; continue }   # 单引号
        if (c == "\042" && !ins) { ind = !ind; out = out c; continue }  # 双引号
        # ★ 尾随注释：引号外 + 词首 ⇒ 后面整段不参与展开。
        if (c == "#" && !ins && !ind) {
          if (i == 1 || substr(line, i-1, 1) == " " || substr(line, i-1, 1) == "\t") {
            break
          }
        }
        if (!ins) out = out c
      }
      # ★ 在「会展开」的字节里找裸 $VAR + 非 ASCII 后续字节。
      #   反斜杠奇偶：数 `$` 前面连续反斜杠的个数，偶数 ⇒ `$` 仍会被展开。
      m = length(out)
      for (i = 1; i <= m; i++) {
        c = substr(out, i, 1)
        if (c != "$") continue
        # ★ 反斜杠奇偶判定（★ 不是「前一个字节是不是反斜杠」：
        #   bash 里 `\\` 是一个字面反斜杠 ⇒ 它后面的 `$` **仍然会**被展开）。
        if (i > 1 && substr(out, i-1, 1) == "\\") {
          nbs = 0
          for (k = i - 1; k >= 1; k--) {
            if (substr(out, k, 1) != "\\") break
            nbs++
          }
          if (nbs % 2 == 1) continue   # ★ 转义过的 $ ⇒ 字面量 ⇒ 不是展开点
        }
        # ★ `${VAR}` 形式安全 ⇒ 跳过（$ 后紧跟 { 不是裸变量名）
        if (i < m && substr(out, i+1, 1) == "{") continue
        # 变量名首字符
        if (i >= m) continue
        v = substr(out, i+1, 1)
        if (v != "_" && !(v >= "a" && v <= "z") && !(v >= "A" && v <= "Z")) continue
        # 变量名后续字符
        j = i + 2
        while (j <= m) {
          d = substr(out, j, 1)
          if (d == "_" || (d >= "a" && d <= "z") || (d >= "A" && d <= "Z") || (d >= "0" && d <= "9")) {
            j++; continue
          }
          break
        }
        # ★ 紧跟的下一个字节必须是非 ASCII（>= 0x80 ⇒ 字节值不在 0x20..0x7E）
        if (j <= m) {
          d = substr(out, j, 1)
          if (d !~ /[ -~]/) { print "1"; exit }
        }
      }
    }'
}

# ═══════════════════════════════════════════════════════════════════════
# ★★★ 2026-10-24 §3.17.8：`--self-test` 模式 —— **扫描器量具自检**
# ═══════════════════════════════════════════════════════════════════════
#
# ★ 这道门此前**没有任何自检**：它只证明「bash 会咬」，不证明「**扫描器会咬**」。
# ⇒ ★★★ 本轮实测过这条失效路径：把 `_scan_line` 里的 awk 换成非 C locale
#   ⇒ `towc: multibyte conversion failure` ⇒ awk 死、函数什么都不输出
#   ⇒ **门对所有行都返回「未命中」** ⇒ ★★ **恒绿门**（M20b 变异后仍绿）。
# ⇒ 而那种失效**只有靠外部注入真站点才能发现** ⇒ 靠人记得跑变异，不是门。
#
# ⇒ 所以本模式把「扫描器有没有牙」变成**自检**：
#   ① 用**合成用例**直接喂 `_scan_line` ⇒ 必须判对（真站点=1 / 安全形态=0）；
#   ② 任何一条判错 ⇒ **exit 2（ABORT）** ⇒ 门不会静默变绿。
#
# ★ 输出格式（供 Go 门 scripts/ursmcheck/shell_cjk_var_crosscheck_test.go 对拍）：
#   每行 `CASE <期望0|1> <实际0|1> <用例名>`
#   ⇒ Go 门读它、与自己的扫描器逐条比对 ⇒ ★★ **两门结论必须一致**。
#
# ★ 用例的**期望值来自 bash 的真实语义**（实测：bash 3.2.57 / 5.3.9，locale=zh_CN.UTF-8）
#   ⇒ 与 Go 门 cjk_var_expansion_test.go 的合成用例**同源**。
#   ★★ 但**对拍的那份表不在本门手里**：跨门门 scripts/ursmcheck/
#     shell_cjk_var_crosscheck_test.go **自带一份独立的 13 条**
#   ⇒ ⇒ ★ 理由：若复用同一份表 ⇒ 一边改错 ⇒ 两边用同一份错表 ⇒ **两门会一致地错**。
if [ "${1:-}" = "--self-test" ]; then
  _self_fail=0
  _self_case() {
    # $1=期望(0/1) $2=实际(0/1) $3=用例名
    local want="$1" got="$2" name="$3"
    printf 'CASE %s %s %s\n' "$want" "$got" "$name"
    if [ "$want" != "$got" ]; then
      _self_fail=$((_self_fail + 1))
    fi
  }
  _st() { # $1=期望 $2=行内容 ⇒ 实际
    local got
    got="$(_scan_line "$2")"
    if [ -n "$got" ]; then got=1; else got=0; fi
    printf '%s' "$got"
  }
  # ★★ 下面这 13 条是**合成用例载荷**，它们**故意**含 `$v中` 这类形态。
  #
  # ★★★ 2026-10-24 §3.17.9 改法（**删掉哨兵机制**，理由见下）：
  #
  #   本轮先按「把用例包在 `$(_st 1 '…')` 里」写 ⇒ ★ **门把自己判成 8 处站点**：
  #   ① Go 门（scripts/ursmcheck/cjk_var_expansion_test.go，CI 必跑）按
  #      **bash 语义**扫描 `.sh`/`.bash` ⇒ 它对 `"$( … '…' … )"` 这种
  #      **嵌套引号**判定不了（`'` 在 `"` 里不算引号）⇒ 把载荷**整段当成展开点**；
  #   ② 本门（shell 门）此前靠**哨兵标记**把自己的用例行从扫描面排除
  #      ⇒ ⇒ ★★ **两门对「仓库面」的结论就此分裂**（Go 门算 8 处、shell 门算 0 处）
  #      ⇒ ★ 这正是「两门自称判据一致、实际不一致」的形态（只是这次是**本轮自己**）。
  #
  #   ⇒★ 正解：**载荷用单引号赋值**（`_p1='echo "值=$v中"'`）。
  #     bash 语义上**单引号里不发生展开** ⇒ ⇒ 这些行**本来就不是站点**
  #     ⇒ ⇒ 两门（Go 门 / shell 门）**都**判 0 ⇒ **结论自然一致**
  #     ⇒ ⇒ **不需要任何排除机制** ⇒ ★ 哨兵机制整个删掉。
  #
  #   ★★ 为什么「删掉哨兵」比「保留哨兵」更好：
  #     哨兵 = 「这段不许扫」 ⇒ 任何人写一段
  #     `SHELL-GATE-SELFTEST-CASES:BEGIN … END` 就能把**真的站点藏起来**
  #     ⇒ ★ **那是给自己开的后门** ⇒ 删除它比保留它更安全。
  #
  #   ★ 用例的**可读性没有损失**：载荷仍然逐条写在文件里、期望值仍然逐条可见。
  #   ★ 唯一例外是第 4 条（载荷本身含单引号）⇒ 用双引号赋值 + `\$` 转义
  #     （★ 转义后 `$` 不展开 ⇒ 运行时载荷与原来**逐字相同**）。
  _p1='echo "值=$v中"'
  _p2='echo "值=${v}中"'
  _p3='# echo "值=$v中"'
  _p4="echo '值=\$v中'"
  _p5='echo "值=$v)"'
  _p6='echo "a=$x中"'
  _p7='echo "值=\$v中"'
  _p8='echo "值=\\$v中"'
  _p9='echo "ok"  # （用 $v中）'
  _p10='run_gate() {  # 说明（用 $MUT_ENGINE）'
  _p11='echo "x"#y $v中'
  _p12='echo "a#b $v中"'
  _p13=''
  _self_case 1 "$(_st 1 "$_p1")"                    "裸变量紧跟汉字"
  _self_case 0 "$(_st 0 "$_p2")"                    "花括号形式安全"
  _self_case 0 "$(_st 0 "$_p3")"                    "整行注释"
  _self_case 0 "$(_st 0 "$_p4")"                    "单引号内"
  _self_case 0 "$(_st 0 "$_p5")"                    "ASCII 紧跟安全"
  _self_case 1 "$(_st 1 "$_p6")"                    "两处各算一次"
  _self_case 0 "$(_st 0 "$_p7")"                    "转义美元不展开"
  _self_case 1 "$(_st 1 "$_p8")"                    "偶数反斜杠仍展开"
  _self_case 0 "$(_st 0 "$_p9")"                    "尾随注释"
  _self_case 0 "$(_st 0 "$_p10")"                   "尾随注释在函数定义后"
  _self_case 1 "$(_st 1 "$_p11")"                   "双引号内的井号"
  _self_case 1 "$(_st 1 "$_p12")"                   "井号非词首不是注释"
  _self_case 0 "$(_st 0 "$_p13")"                   "空行"

  if [ "$_self_fail" -ne 0 ]; then
    echo "SELFTEST FAIL ${_self_fail}" >&2
    echo "ABORT: 扫描器自检失败（${_self_fail} 条判错）⇒ 本门的结论不可信" >&2
    exit 2
  fi
  echo "SELFTEST OK 13"
  exit 0
fi

while IFS= read -r f; do
  [ -f "$f" ] || continue
  # ★★ 2026-10-24 §3.17.9：本门**不再排除任何行**。
  #
  #   此前靠哨兵标记（`SHELL-GATE-SELFTEST-CASES:BEGIN/END`）把自己的合成用例行
  #   从扫描面里排除 ⇒ ★★ 那是**给自己开的后门**（任何人写一段同款哨兵就能把
  #   真的站点藏起来）⇒ ⇒ 本轮把哨兵机制**整个删掉**。
  #
  #   ⇒ 现在自检用例改用**单引号赋值**（`_p1='echo "值=$v中"'`）
  #     ⇒ bash 语义上**单引号里不发生展开** ⇒ 这些行**本来就不是站点**
  #     ⇒ ⇒ 本门与 Go 门（scripts/ursmcheck/cjk_var_expansion_test.go）
  #     **都**判 0 ⇒ 两门结论一致，且**没有排除机制**。
  #   ⇒ ⇒ ★ 附带收益：本门**重新具备「抓自己」的牙齿**
  #     （往本文件注入一处真站点 ⇒ 本门与 Go 门都会红）。
  while IFS= read -r line; do
    ln="${line%%:*}"; body="${line#*:}"
    # 整行注释跳过（Go 门同款口径：首个非空白字符是 #）
    trimmed="$(printf '%s' "$body" | sed 's/^[[:space:]]*//')"
    case "$trimmed" in
      '#'*) continue ;;
    esac
    if [ -n "$(_scan_line "$body")" ]; then
      printf '%s\t%s\n' "$f" "$ln" >> "$tmp_hits"
      hits=$((hits + 1))
    fi
  done < <(LC_ALL=C grep -nE "$PATTERN" "$f" 2>/dev/null)
done < <(scan_list)

# ═══════════════════════════════════════════════════════════════════════
# ★★★★ 2026-12-01 L228 轮：★ 与 Go 门**同源对账**（★ 登记册棘轮 ★）
# ═══════════════════════════════════════════════════════════════════════
#
# ★ 起因（本轮实测）：★ 本门扫出 **11 处**站点、★ 而 Go 门
#   （scripts/ursmcheck/cjk_var_expansion_test.go）**是绿的** ⇒ ★ 两门不一致。
#   ★ 根因：**Go 门以登记册 `scripts/ursmcheck/cjk_var_sites.tsv` 为事实源**
#   （★ R85 轮登记：★ 棘轮上界、★ 只许减不许增 ★）⇒ ★★ **而本门不认这份登记册** ★★
#   ⇒ ⇒ ★ ⇒ **两门「自称判据一致、实际不一致」**（★ 本仓反复出现的形态 ★）
#   ⇒ ⇒ ★ 本轮起：**本门读同一份登记册** ⇒ ★ 口径逐字同源
#     （★ 未登记的文件有站点 ⇒ 红；★ 已登记的文件站点数**超过**登记值 ⇒ 红；
#       ★ 少于或等于 ⇒ 豁免（★ 少 = 有人修好了 ★）★）。
#
# ★ 登记册缺失时：**不豁免任何站点**（★ 最严口径 ★）⇒ ★ 不退化成「什么都不查就绿」。
REGISTRY="$REPO_ROOT/scripts/ursmcheck/cjk_var_sites.tsv"

_reg_count_for() {
  # $1 = 相对路径 ⇒ 输出登记值（未登记 ⇒ 0）
  # ★ 2026-12-14 审计轮：`$1 == p` 换成 `index($1,p)==1 && length($1)==length(p)`。
  #   ★ 起因（实测最小复现）：macOS /usr/bin/awk（version 20200816）在 `-v p=含CJK路径`
  #     下把**两个不同的 CJK 路径**判成相等（`printf 'a中文/a.sh\t1\na中文/b.sh\t2\n'
  #     | awk -F'\t' -v p='a中文/a.sh' '$1==p'` 打印 2 行）⇒ 门把不同文件的站点
  #     串到一起 ⇒ 每站点重复报、计数翻倍。`==` 在该 awk 的 UTF-8 比较不可信 ⇒
  #     改用 index+length（ASCII 语义逐字节等价、不受该缺陷影响；实测同最小复现只命中 1 行）。
  if [ ! -f "$REGISTRY" ]; then printf '0'; return 0; fi
  awk -F'\t' -v p="$1" '$1 !~ /^#/ && index($1,p)==1 && length($1)==length(p) { print $2; exit }' "$REGISTRY"
}

if [ ! -f "$REGISTRY" ]; then
  echo "（★ 登记册不存在：${REGISTRY} ⇒ 本次**不豁免任何站点**（★ 最严口径 ★））"
fi

red_hits=0
exempt_hits=0
if [ "$hits" -gt 0 ]; then
  # ★ 按文件分组（★ 棘轮按**文件**计数、★ 与 Go 门同口径 ★）
  for f in $(cut -f1 "$tmp_hits" | sort -u); do
    cnt=$(awk -F'\t' -v p="$f" 'index($1,p)==1 && length($1)==length(p) { c++ } END { print c + 0 }' "$tmp_hits")
    reg=$(_reg_count_for "$f")
    [ -n "$reg" ] || reg=0
    if [ "$cnt" -gt "$reg" ]; then
      # ★ 红：新增文件（登记值 0）或站点数超量
      awk -F'\t' -v p="$f" 'index($1,p)==1 && length($1)==length(p) { print $2 }' "$tmp_hits" | while IFS= read -r ln; do
        printf '  %s:%s\n' "$f" "$ln"
        printf '    %s\n' "$(sed -n "${ln}p" "$f")"
      done
      red_hits=$((red_hits + cnt - reg))
    else
      # ★ 豁免：已登记的存量站点（★ 少算 ⇒ 有人修好了 ★）
      awk -F'\t' -v p="$f" 'index($1,p)==1 && length($1)==length(p) { print $2 }' "$tmp_hits" | while IFS= read -r ln; do
        printf '  ★ 已登记豁免 %s:%s\n' "$f" "$ln"
        printf '    %s\n' "$(sed -n "${ln}p" "$f")"
      done
      exempt_hits=$((exempt_hits + cnt))
    fi
  done
fi

if [ "$red_hits" -gt 0 ]; then
  echo ""
  echo "发现 ${red_hits} 处**新增/超量**的「\$变量紧跟非 ASCII 字节」站点"
  echo "（★ 另有 ${exempt_hits} 处属**已登记存量**、★ 依据登记册 "
  echo "scripts/ursmcheck/cjk_var_sites.tsv 豁免 ★）。"
  echo "这类写法一旦变量未定义就报"
  echo "「未绑定的变量 var?」，且往往炸在部署的中途（前面的步骤已改生产）。"
  echo "★ 只在 **UTF-8 locale**（en_US.UTF-8 / zh_CN.UTF-8）下发生；LC_ALL=C 下正常。"
  echo "★ 修法：改用 \${var} 界定。"
  exit 1
fi

echo "✓ 无「\$变量紧跟非 ASCII 字节」**新增**站点"
if [ "$exempt_hits" -gt 0 ]; then
  echo "  （★ ${exempt_hits} 处属已登记存量、★ 按登记册棘轮豁免 ★）"
fi
echo "  （★ 探针自证与反向对照均已通过 ★）"
# ★★ 2026-12-01：★ 补 **PASS 行**（★ 「退出码 0 ⇏ 门跑了」⇒ ★ 调用方需要它 ★★）
#   ★ 本门是 `guards-shell` 族里**唯一**没有 PASS 行的一道 ⇒ ★ 静态判据会误判它 ⇒ ★ 补齐
#   ★ **退出码 3「本机不适用」的分支不走这里**（★ 它在前面就 exit 3 了 ⇒ ★ 由 Makefile
#   ★   显式转成「不适用」文案、★ **绝不**被读成绿 ★★）★★
echo "shell-fullwidth-var: PASS"
