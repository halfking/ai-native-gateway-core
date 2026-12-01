#!/usr/bin/env bash
# scripts/guards/check-shell-syntax-sweep.sh
#
# ★★★ 「shell 语法解析」全仓守卫（★ 2026-12-01 新增 ★★★）
#
# ── 这道门为什么存在（★ 真事故，★ 不是假想）────────────────────────────
# ★ §17.8 那条真缺陷：★ `scripts/local-dev/apply-routing-mv-fixup.sh`
#   ⇒ ★★ **bash 3.2 整份解析不过** ⇒ ★★ macOS 上它给出的指引「Invoke manually:
#   ★★ bash …fixup.sh」**自己就是死的** ⇒ ⇒ **用户走进死胡同** ★★
# ★★ 而当时**没有任何机器能拦它**：★★ `guards-shell` 族只有四道门（★ 全角变量／
#   ★★ 反引号／★★ mktemp 模板／★★ 判据恒真 ★★），★ **没有一道看「能不能解析」** ★★
#   ⇒ ★★ 仓内唯一的 `bash -n` 扫（★ `scripts/checks/user-scripts-sync-test.sh` ★★）
#   ⇒ ★★ **只覆盖 `scripts/user/` 的 5 个文件** ⇒ ★★ 缺陷本体**在扫描面之外** ★★
#
# ── 判据（★ 口径写死在这里，★ 免得下一个人按自己的理解改）──────────────
# ★ 扫描面 = **第一行是 shell shebang** 的文件 ＋ **`.sh`/`.bash` 扩展名**的文件
#   ⇒ ★★ 两者取**并集**（★ 本仓实测：★ shebang 口径 937 ★、★★ 扩展名口径 946
#   ⇒ ★★ 并集去跳过后 **929** ★★）★★
#   ⇒ ★★ **只按扩展名会漏 7 个**（★ `.githooks/pre-push`、`scripts/ssh`、
#   ★★ `.env.local.example`… ★★）★★ ⇒ ★★ **只按 shebang 会漏 9 个**（★ 无 shebang 的
#   ★★ `.sh`/`.bash` ★★）★★ ⇒ ⇒ **两个口径缺一不可** ★★
# ★ 扫描面含**未跟踪文件**（★ 与本族其它门同款：★ agent 新建的脚本正是高发区 ★★）
# ★ 判据 = **对每个脚本跑 `bash -n`**（★ 只解析、★ 不执行 ★★）
#   ⇒ ★★ 解析不过 ⇒ ★★ **真缺陷**（★ 连 bash 都读不出来的脚本 ★★）★★
# ★★ **不判 POSIX 合规**：★ `#!/bin/sh` 的脚本**也用 bash 解析**
#   （★ bash 是 sh 的**超集** ★★）⇒ ★★ **不会假红** ★★
#   ⇒ ★★ 若改用 `sh -n` ⇒ ★★ `[[ ]]` 之类 bash-ism 会被误判 ⇒ ★★ 本门**不**那样做 ★★
#
# ── 版本档（★ 一道门、★ 几个解释器就覆盖几档 ★★）────────────────────────
# ★ 本门对**当前可用**的每个 bash 解释器各跑一遍：★★
#   · 载体（★ bash 5.3 ★★）⇒ ★★ 覆盖 **5.x 档** ★★；
#   · macOS 宿主（★ `/bin/bash` 3.2.57 ＋ PATH 的 5.3.20 ★★）⇒ ★★ 覆盖 **3.2 档** ★★
#     ⇒ ★★ **§17.8 那个家族在宿主上被本门抓住** ★★
# ★★ **口径边界（如实登记）★★：★★ **CI 载体只有 bash 5.3** ⇒ ★★ **CI 上只覆盖 5.x 档** ★★
#   ⇒ ★★ **3.2 档在 CI 上跑不了** ⇒ ★★ 那一档只能靠**宿主侧**跑 ⇒ ★★ **不得**据此
#   ⇒ ★★ 宣称「CI 已经守住 bash 3.2 兼容性」 ★★
#
# ── 已知边界（★ 如实登记，★ 不假装覆盖）────────────────────────────────
# ★ ① `bash -n` **不执行**脚本 ⇒ ★★ 运行期错误不在本门范围 ★★；
# ★ ② 本门**只抓语法解析错误**：★ 「用了 bash 4+ 特性但没声明 `requires-bash: 4`」
#   ⇒ ★★ 在 5.x 档**不是语法错误** ⇒ ★★ 本门不判（★ 那是 3.2 档的判据 ★★）；
# ★ ③ 未跟踪但被 `.gitignore` 忽略的文件不在扫描面（★ 与本族其它门同款 ★★）。
#
# ── 三态判据（★ 与仓内既有门同款）──────────────────────────────────────
#   · 枚举面读空（★ 仓库根算错）⇒ **ABORT exit 2**（★ 不是通过）；
#   · 自探针没咬 ⇒ **ABORT exit 2**（★ 结论不可信）；
#   · 有脚本解析不过 ⇒ **FAIL exit 1**（★ 逐条打印 文件：错误）；
#   · 无命中 ⇒ **PASS exit 0**（★ 打印 `shell-syntax-sweep: PASS` ★★）。
set -euo pipefail
trap 'printf "FAIL: 脚本在第 %s 行异常退出（★ 这是门自身的缺陷、★ 不是判据红）\n" "$LINENO" >&2; exit 1' ERR

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
while [ "$REPO_ROOT" != "/" ] && [ ! -e "$REPO_ROOT/.git" ]; do
  REPO_ROOT="$(dirname "$REPO_ROOT")"
done
[ -e "$REPO_ROOT/.git" ] || { echo "ABORT: 找不到 .git，仓库根推断失败" >&2; exit 2; }
cd "$REPO_ROOT"

# ── 跳过集（★ 与本族其它门同源 ★★）─────────────────────────────────────
# ★ `vendor/` = 第三方镜像（★ 不是我们的活代码 ★★）／★ `node_modules/`、`dist/`、
# ★ `build/`、`.venv/`、`__pycache__/` = 生成物与依赖 ★★
# ★★★ 2026-12-01 订正（★ 跨仓审计器那边先踩到 ★★★）：★
#   ★ 旧版写成 `^vendor/`（★ 锚定在**行首** ★★）⇒ ★★ 只对**顶层**的 vendor 生效 ★★
#   ⇒ ★★ **中间层**的 vendor（★ 例 `scripts/deploy-lib/vendor/…` ★★）**不会被跳过** ★★
#   ⇒ ★★ ⇒ 改成**任意层级**（★ `(^|/)vendor/` ★★）
SCAN_SKIP_DIRS='(^|/)(\.git|node_modules|vendor|dist|build|\.venv)/|__pycache__/'

# ── 枚举面（★ 两个口径的**并集** ★★）────────────────────────────────────
# ★★★ 本轮实测踩到的两个坑（★ 都造成**静默漏扫** ★★）：
#   坑①：★ 用 `grep -lI -E '^#!'` 找 shell 脚本 ⇒ ★★ 它匹配的是**任意一行** ★★
#     ⇒ ★★ **markdown 代码块里的示例 shebang 也会命中** ⇒ ★★ 本仓实测多出 **94 个**
#     ⇒ ★★ 假脚本 ⇒ ⇒ ★★ 正解：**只看第一行** ★★
#   坑②：★ 用 `awk '…' $(cat file)` 把文件清单喂给 awk ⇒ ★★ **按空白拆词** ⇒ ★★
#     ⇒ ★★ 含空格/特殊字符的路径全废 ⇒ ★★ 本仓实测 1385 个候选**只活下来 37 个**
#     ⇒ ★★ ⇒ ★★ 正解：**一个 awk 进程 + `getline` 读首行**（★ 不受路径形态影响 ★★）★★
scan_list() {
  local cand
  cand="$(mktemp "${TMPDIR:-/tmp}/syn-cand.XXXXXX")"
  # ① 粗筛：任意行含 shebang 的**被跟踪**文件（★ `git grep` 走索引 ⇒ 快 ★★）
  # ★★★ 2026-12-01 订正（★ 主仓那边的门先踩到同一个洞 ★★★）：
  #   ★ 旧版 `git grep -l -I -E '^#!'`（★ **不带 `-z`** ★★）⇒ ★★ git 对**含非 ASCII 字符的路径**
  #   ★ **加引号**输出（★ 例 `"docs/全面测试/…/aggregate-reports.sh"` ★★）
  #   ⇒ ★★ 下面那个 awk 用 `getline line < f` 读首行 ⇒ ★★ **读不到那个带引号的路径**
  #   ⇒ ★★ ⇒ ★★ **那 27 个非 ASCII 路径的文件在「shebang 口径」里是死条目** ★★
  #   ⇒ ★★★ 本仓实测：**今天实际漏扫 0 个**（★ 那 27 个都是 `.sh` ⇒ **被扩展名口径兜住** ★★）
  #     ⇒ ★★ 但**一旦出现「非 ASCII 路径 ＋ 无扩展名 ＋ shell shebang」的文件就会静默漏掉** ★★
  #   ⇒ ★★ 正解：★ `git grep -z`（★ NUL 分隔、★ 路径原样 ★★）＋ `tr '\0' '\n'`
  #   ⇒ ★★★ 与下面 ② 和 ④ 的口径**统一**（★ 三处都用 NUL 安全的形式 ★★★）
  git grep -l -I -z -E '^#!' -- 2>/dev/null | tr '\0' '\n' > "$cand" || true
  # ② 未跟踪文件（★ 数量通常很少 ★★）
  git ls-files -z --others --exclude-standard 2>/dev/null | tr '\0' '\n' >> "$cand" || true
  # ③ 一个 awk 进程逐个**只读首行**（★ 路径形态无关 ★★）
  LC_ALL=C awk '
    FNR==NR { list[++n]=$0; next }
    END {
      for (i=1;i<=n;i++) {
        f=list[i]
        if ((getline line < f) > 0) {
          if (line ~ /^#!.*(bash|\/sh|env[ \t]+(bash|sh))/) print f
          close(f)
        }
      }
    }' "$cand" /dev/null 2>/dev/null || true
  rm -f "$cand"
  # ④ 扩展名口径（★ 与本族其它门同款 ★★）
  {
    git ls-files -z '*.sh' '*.bash'
    git ls-files -z --others --exclude-standard '*.sh' '*.bash'
  } | tr '\0' '\n'
}

# ── 枚举面自检（★ 读空 ⇒ 门会「一个都不检查」⇒ 必须报出来）────────────
scan_files="$(scan_list | grep -vE "$SCAN_SKIP_DIRS" | LC_ALL=C sort -u)"
scan_count="$(printf '%s\n' "$scan_files" | grep -c . || true)"
if [ "$scan_count" -lt 100 ]; then
  echo "ABORT: 在 ${REPO_ROOT} 只枚举到 ${scan_count} 个 shell 脚本 —— 仓库根很可能算错了" >&2
  exit 2
fi

# ── 版本档（★ 当前可用的每个 bash 各跑一遍 ★★）──────────────────────────
# ★ `bash_all` = 「当前解释器 ＋ `/bin/bash`（★ 若与当前不同版本 ★★）」
bash_all="$(command -v bash)"
if [ -x /bin/bash ]; then
  cur_ver="$("$bash_all" -c 'printf "%s" "${BASH_VERSINFO[0]}.${BASH_VERSINFO[1]}"' 2>/dev/null || echo unknown)"
  bin_ver="$(/bin/bash -c 'printf "%s" "${BASH_VERSINFO[0]}.${BASH_VERSINFO[1]}"' 2>/dev/null || echo unknown)"
  if [ "$cur_ver" != "$bin_ver" ]; then
    bash_all="$bash_all /bin/bash"
  fi
fi
printf 'shell-syntax-sweep: 解释器档：%s（★ 版本：%s ★）\n' \
  "$bash_all" "$(for b in $bash_all; do "$b" -c 'printf "%s " "${BASH_VERSINFO[0]}.${BASH_VERSINFO[1]}"' 2>/dev/null || printf '? '; done)"

# ── 自探针（★ 必须先证明「本门能抓到明知解析不过的脚本」★★）────────────
# ★ 不做这一步 ⇒ ★ 「零命中」与「全绿」不可区分 ⇒ ★★ 恒绿门 ★★
probe_dir="$(mktemp -d "${TMPDIR:-/tmp}/syn-probe.XXXXXX")"
probe_bad="$probe_dir/bad.sh"
printf '#!/usr/bin/env bash\nif [ 1 ]; then\n  echo broken\n' > "$probe_bad"
probe_ok=0
for b in $bash_all; do
  if ! "$b" -n "$probe_bad" >/dev/null 2>&1; then probe_ok=1; fi
done
rm -rf "$probe_dir"
if [ "$probe_ok" -ne 1 ]; then
  echo "ABORT: 自探针没咬（★ 明知解析不过的夹具竟然通过了 ★★）⇒ 本门没有判别力" >&2
  exit 2
fi

# ── 判据执行（★ 逐档跑 ★★）────────────────────────────────────────────
# ★★★ **为什么必须逐文件调用**（★ 本轮实测踩到 ★★★）：★
#   ★ `bash -n a.sh b.sh c.sh` ⇒ ★★ **只解析第一个文件**（★ 后续文件名被当成
#   ★★ 第一个脚本的**参数** ★★）⇒ ★★ **实测 `good bad bad` ⇒ rc=0** ⇒ ★★
#   ⇒ ★★ 批量调用**会静默漏掉后面所有文件** ⇒ ★★ 只能逐文件调 ★★
# ★★ 并行：★ 逐文件调是 929 次进程调用（★ 宿主负载下实测单档 ≈42s ★★）
#   ⇒ ★★ 用 `xargs -P` 并行（★ 实测 -P 8 ⇒ 18s ★★）★★
#   ⇒ ★★ **失败计数用带标记的输出**（★ `SYNTAXFAIL<TAB>路径` ★★）★★
#     ⇒ ★★ **不用 `cut -d: -f1` 切错误串**（★ 仓内有 `docs/a:b/` 这种带冒号的路径 ★★
#     ⇒ ★★ 切出来就不是路径了 ⇒ ★★ 计数失真 ★★）★★
JOBS="${SHELL_SYNTAX_JOBS:-4}"
if ! printf '' | xargs -P 1 true >/dev/null 2>&1; then
  JOBS=1   # ★ xargs 不支持 -P ⇒ 退回串行（★ 宁可慢、★ 不可漏 ★★）
fi

sweep_one_interp() {
  local interp="$1"
  # ★ 逐文件、★ 由包装器打印**带标记**的失败行（★ 路径含冒号也不怕 ★★）
  printf '%s\n' $scan_files \
    | tr '\n' '\0' \
    | xargs -0 -P "$JOBS" -I{} bash -c '
        f="$1"; b="$2"
        "$b" -n "$f" >/dev/null 2>&1 || printf "SYNTAXFAIL\t%s\n" "$f"
      ' _ {} "$interp" 2>/dev/null
}

fail_count=0
checked=0
for b in $bash_all; do
  fails="$(sweep_one_interp "$b")"
  n="$(printf '%s' "$fails" | grep -c 'SYNTAXFAIL' || true)"
  if [ "${n:-0}" -gt 0 ]; then
    printf '%s' "$fails" | grep 'SYNTAXFAIL' | while IFS="$(printf '\t')" read -r _tag f; do
      printf 'FAIL: %s: 解析不过（★ 解释器 %s ★）\n' "$f" "$b"
    done
  fi
  fail_count=$((fail_count + ${n:-0}))
  checked=$((checked + scan_count))
done

if [ "$fail_count" -gt 0 ]; then
  printf 'shell-syntax-sweep: FAIL（★ %s 处解析不过 ★）\n' "$fail_count"
  exit 1
fi

printf 'shell-syntax-sweep: %s 个脚本 × %s 档解释器，全部解析通过\n' "$checked" "$(printf '%s\n' $bash_all | wc -l | tr -d ' ')"
printf 'shell-syntax-sweep: PASS\n'
exit 0
