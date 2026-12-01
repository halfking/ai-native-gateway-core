#!/usr/bin/env bash
# tests/guards_shell_pass_line_test.sh
#
# ★★★ 「门必须有 PASS 行」调用方判据（★ 2026-12-01 新增 ★★★）
#
# ── 这道判据为什么存在（★ 通用判据，★ 不是本仓特有 ★★）────────────────
# ★★ **退出码 0 ⇏ 门跑了** ★★
#   ⇒ ★★ 一道门如果**什么都没做**就 `exit 0` ⇒ ★★ 调用方**完全看不出来** ⇒ ★★
#   ⇒ ★★ 而 §17.8 的教训正是这一族：★ 「看起来跑过了、★ 其实没跑」 ★★
#   ⇒ ★★ 本仓的既有约定：**每道 shell 门在成功时打印一行 `<slug>: PASS`** ★★
#     （★ `shell-vacuous-assertion: PASS`／★ `shell-mktemp-template: PASS`／
#     ★   `shell-backtick-substitution: PASS`／★ `shell-fullwidth-var: PASS`／
#     ★   `shell-syntax-sweep: PASS` ★★）★★
#   ⇒ ★★ 本判据把那条约定**变成机器可验的**：★ 新增门若忘了打印 PASS 行 ⇒ ★★ 当场红 ★★
#
# ── 三段判据（★ 缺一不可 ★★）──────────────────────────────────────────
#   ① **静态**：★ 每个 `scripts/guards/check-shell-*.sh` 必须含字面量
#      `<slug>: PASS`（★ slug ＝ 文件名去 `check-` 前缀、去 `.sh` 后缀 ★★）
#      ⇒ ★★ 漏打印 ⇒ ★★ 红 ★★（★ **新增门的第一道关** ★★）
#   ② **动态负例**：★ 造一个「**退出码 0 但不打印 PASS 行**」的假门 ⇒ ★★
#      ★★ 判据必须**把它抓出来** ⇒ ★★ 否则「判据恒绿」与「判据有效」不可区分 ★★
#   ③ **动态正例**：★ 真跑几道**快门** ⇒ ★★ 必须**既退出码 0、又输出 PASS 行** ★★
#      ⇒ ★★ 证明约定在运行时真的成立（★ 而不只是文件里有那行字 ★★）
#
# ── 已知边界（★ 如实登记，★ 不假装覆盖）────────────────────────────────
# ★ ① 「shell 语法解析」全仓门（★ `guards-shell-syntax` ★★）**不在 ③ 里跑**
#   （★ 宿主实测双档 ≈37~53s ⇒ ★★ 放进快门会拖垮预算 ★★）
#   ⇒ ★★ 它由 ① **静态**守住 ⇒ ★★ 动态由 `guards-shell` 本身在**同一 CI 作业**里覆盖 ★★
#   ⇒ ★★ **不得**据此宣称「每道门的动态行为都在本判据里验过」 ★★
# ★ ② 「全角变量」门的**退出码 3「本机不适用」**分支不走 PASS 行
#   ⇒ ★★ 那一路必须**显式打印「不适用」**、★ **绝不**被读成绿 ⇒ ★★ 由 Makefile 显式处理 ★★
# ★ ③ 本判据只管 `scripts/guards/check-shell-*.sh`（★ shell 门族 ★★）
#   ⇒ ★★ Go 门（★ `internal/*guard` ★★）有**另一套**接线判据（★ `scripts/checks/guards-sync.sh` ★★）
#
# 退出码：0 = 判据成立；1 = 有门违反约定；2 = 用法/环境错误。
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT" || exit 2

PASS_N=0
FAIL_N=0
ok() { printf '  ok   - %s\n' "$1"; PASS_N=$((PASS_N + 1)); }
bad() { printf '  FAIL - %s\n' "$1"; FAIL_N=$((FAIL_N + 1)); }

# ── 检查函数（★ ① 与 ② 共用同一份实现 ★★）────────────────────────────
# ★ 用法：check_gate_has_pass_line <门文件路径> ⇒ ★ 返回 0 = 合规 / 1 = 不合规
check_gate_has_pass_line() {
  local file="$1"
  local base slug
  base="$(basename "$file")"
  slug="${base#check-}"
  slug="${slug%.sh}"
  grep -q -- "$slug: PASS" "$file"
}

# ── ① 静态判据：★ 每道 shell 门必须声明自己的 PASS 行 ★────────────────
printf '== ① 静态：每道 shell 门必须含 <slug>: PASS ==\n'
gate_files="$(ls scripts/guards/check-shell-*.sh 2>/dev/null || true)"
gate_count="$(printf '%s\n' "$gate_files" | grep -c . || true)"
if [ "$gate_count" -lt 3 ]; then
  echo "ABORT: 只找到 ${gate_count} 道 shell 门 —— 仓库根很可能算错了" >&2
  exit 2
fi
for g in $gate_files; do
  if check_gate_has_pass_line "$g"; then
    ok "$(basename "$g") 声明了 PASS 行"
  else
    bad "$(basename "$g") **没有** PASS 行（★ slug: PASS ★★）⇒ 调用方无法确认它真跑了"
  fi
done

# ── ② 动态负例：★ 「rc=0 但无 PASS 行」的假门必须被抓出来 ★─────────────
printf '== ② 动态负例：rc=0 但无 PASS 行的假门必须被判红 ==\n'
fake_dir="$(mktemp -d "${TMPDIR:-/tmp}/passline.XXXXXX")" || exit 2
trap 'rm -rf "$fake_dir"' EXIT
fake_gate="$fake_dir/check-shell-fake.sh"
printf '#!/usr/bin/env bash\n# 假门：★ 什么都不做就 exit 0（★ 正是「退出码 0 ⇏ 门跑了」的那一族 ★★）\nexit 0\n' > "$fake_gate"
if check_gate_has_pass_line "$fake_gate"; then
  bad "★ 假门被判成合规 ⇒ **判据恒绿** ⇒ 判据没有判别力（★ 必须重写 ★）"
else
  ok "假门被正确判红（★ 判据有判别力 ★★）"
fi
# ★★ 对照：★ 给同一个假门补上 PASS 行 ⇒ ★★ 必须被判成合规 ★★
#   ⇒ ★★ 否则「判据恒红」与「判据有效」同样不可区分 ★★
printf '#!/usr/bin/env bash\necho "shell-fake: PASS"\nexit 0\n' > "$fake_gate"
if check_gate_has_pass_line "$fake_gate"; then
  ok "补上 PASS 行后被判成合规（★ 反向对照通过 ★★）"
else
  bad "★ 补了 PASS 行仍被判红 ⇒ 判据恒红（★ 必须重写 ★）"
fi

# ── ③ 动态正例：★ 真跑几道快门 ⇒ ★ 必须既 rc=0 又输出 PASS 行 ★─────────
printf '== ③ 动态正例：真跑快门，必须既 rc=0 又输出 PASS 行 ==\n'
for g in check-shell-vacuous-assertion check-shell-mktemp-template check-shell-backtick-substitution; do
  script="scripts/guards/${g}.sh"
  [ -f "$script" ] || { bad "${g}: 门脚本不存在"; continue; }
  out="$(bash "$script" 2>&1)"
  rc=$?
  slug="${g#check-}"
  if [ "$rc" -ne 0 ]; then
    bad "${g}: 退出码 ${rc}（★ 期望 0 ★★）"
    printf '%s\n' "$out" | tail -3 | sed 's/^/         /'
    continue
  fi
  if printf '%s\n' "$out" | grep -q -- "${slug}: PASS"; then
    ok "${g}: rc=0 且输出含 ${slug}: PASS"
  else
    bad "${g}: rc=0 但输出**没有** ${slug}: PASS（★ 「退出码 0 ⇏ 门跑了」 ★★）"
    printf '%s\n' "$out" | tail -3 | sed 's/^/         /'
  fi
done

printf '\nPASS=%s FAIL=%s\n' "$PASS_N" "$FAIL_N"
[ "$FAIL_N" -eq 0 ] || exit 1
exit 0
