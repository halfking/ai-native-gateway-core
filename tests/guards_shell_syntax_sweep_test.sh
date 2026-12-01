#!/usr/bin/env bash
# tests/guards_shell_syntax_sweep_test.sh
#
# ★★★ 「shell 语法解析」全仓门的**自测**（★ 2026-12-01 新增 ★★★）
#
# ── 为什么需要（★ 与主仓那边同一条教训 ★★）──────────────────────────────
# ★★ 这道门判的是「全仓 shell 脚本能不能被 bash 解析」。而它的**覆盖面**是可错的：
#   ★ 2026-12-01 实测：★ 旧版 `git grep -l -I -E '^#!'`（★ **不带 `-z`** ★★）
#     ⇒ ★★ git 对**含非 ASCII 字符的路径**加引号 ⇒ ★★ 下面的 awk 读不到那个路径
#     ⇒ ★★ ⇒ ★★ **非 ASCII 路径**的文件在「shebang 口径」里是**死条目** ⇒ ★★ 静默漏扫 ★★
#   ⇒ ★★ 覆盖面错**不会让门变红**、★ **只会让门少判几个文件** ⇒ ★★ **假绿** ★★
#   ⇒ ★★ 所以必须配**负向用例**（★ 塞一个**明知会踩**的夹具 ⇒ ★ 断言门能抓到它 ★★）
#
# ★★ 断言口径（★ 与本仓其它 test.sh 同款纪律 ★★）：
#   **断言精确退出码**，★ 不靠「输出里有没有某句话」判成败
#   ⇒ ★ 否则「因用法/环境错误而红」会被当成「预期红」⇒ 用例**假绿**通过。
#
# ★★ 夹具必须是**真 git 仓**：★ 门靠 `.git` 推断仓库根（★ 找不到 ⇒ ABORT exit 2 ★★）
#   ⇒ ★★ 而且门只扫**被跟踪的文件** ⇒ ★★ 夹具必须 `git add` ★★
#
# ★★ 夹具的脚本面必须 **>=100**（★ 门有「面规模过小 ⇒ ABORT」的自检 ★★）
#   ⇒ ★ 所以要**灌**一批无害脚本（★ 否则用例会被「面读空」提前打断 ★★）
#
# 退出码：0 = 全部用例符合预期；1 = 有用例不符合预期；2 = 用法/环境错误。
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GATE="$REPO_ROOT/scripts/guards/check-shell-syntax-sweep.sh"
[ -f "$GATE" ] || { echo "找不到 $GATE" >&2; exit 2; }
command -v git >/dev/null 2>&1 || { echo "SKIP: 缺 git ⇒ **不计入绿**" >&2; exit 78; }

PASS=0
FAIL=0
ok()  { echo "  ok   - $1"; PASS=$((PASS + 1)); }
bad() { echo "  FAIL - $1"; FAIL=$((FAIL + 1)); }

WORK="$(mktemp -d "${TMPDIR:-/tmp}/syn-sweep-test-XXXXXX")" || exit 2
trap 'cd /; rm -rf "$WORK"' EXIT

OUT="$WORK/out.txt"
ERR="$WORK/err.txt"

# ── 建一个夹具仓（★ 真 git 仓 + ★ 灌够脚本面 ★★）──────────────────────
mk_fixture() {
  local dir="$1" i
  mkdir -p "$dir/scripts/guards" "$dir/bulk" || exit 2
  ( cd "$dir" && git init -q . && git config user.email t@example.invalid && git config user.name t ) || exit 2
  # ★ 门靠**自己所在位置**向上找 `.git` ⇒ ★ 必须把门**复制进夹具** ★★
  cp "$GATE" "$dir/scripts/guards/check-shell-syntax-sweep.sh" || exit 2
  chmod +x "$dir/scripts/guards/check-shell-syntax-sweep.sh"
  i=0
  while [ "$i" -lt 120 ]; do
    printf '#!/usr/bin/env bash\ntrue\n' > "$dir/bulk/s$i.sh"
    i=$((i + 1))
  done
  ( cd "$dir" && git add -A >/dev/null 2>&1 ) || exit 2
}

# ── 跑门（★ 退出码落到 RC、★ 输出落到 $OUT/$ERR ★★）────────────────────
run_gate() {
  local dir="$1"
  ( cd "$dir" && bash "$dir/scripts/guards/check-shell-syntax-sweep.sh" ) > "$OUT" 2> "$ERR"
  RC=$?
}

# ══ T1：★ 干净夹具 ⇒ 绿（★ 且必须打印 PASS 行 ★★）══
F1="$WORK/f1"
mk_fixture "$F1"
run_gate "$F1"
if [ "$RC" = "0" ]; then
  ok "T1 干净夹具 ⇒ exit 0"
else
  bad "T1 期望 exit 0、实际 $RC"
  sed -n '1,8p' "$OUT" "$ERR" | sed 's/^/        /'
fi
if grep -q '^shell-syntax-sweep: PASS$' "$OUT"; then
  ok "T1b 打印了 PASS 行（★ 「退出码 0 ⇏ 门跑了」的守卫 ★★）"
else
  bad "T1b 期望输出里有 PASS 行"
fi

# ══ T2：★★★ **关键回归用例**：★ **非 ASCII 路径 ＋ 无扩展名** 的坏脚本必须被判红 ★★★
#   ★★ 这一档是「shebang 口径」独有的覆盖面（★ 扩展名口径看不见它 ★★）
#   ⇒ ★★ 旧版把路径加引号 ⇒ ★★ awk 读不到首行 ⇒ ★★ **静默漏掉** ⇒ ★★ 假绿 ★★
F2="$WORK/f2"
mk_fixture "$F2"
printf '#!/usr/bin/env bash\nif [ 1 ]; then\n  echo broken\n' > "$F2/脚本-无扩展名-解析不过"
( cd "$F2" && git add -A >/dev/null 2>&1 ) || exit 2
run_gate "$F2"
if [ "$RC" = "1" ]; then
  ok "T2 非 ASCII 路径＋无扩展名的坏脚本 ⇒ exit 1（★ 加引号那个洞已修 ★★）"
else
  bad "T2 期望 exit 1（★ 这一档必须被判出 ★★）、实际 $RC"
  sed -n '1,10p' "$OUT" "$ERR" | sed 's/^/        /'
fi

# ══ T3：★★★ **非 ASCII 路径 ＋ `.sh` 扩展名** 的坏脚本也必须被判红 ★★★
F3="$WORK/f3"
mk_fixture "$F3"
printf '#!/usr/bin/env bash\nif [ 1 ]; then\n  echo broken\n' > "$F3/脚本-解析不过.sh"
( cd "$F3" && git add -A >/dev/null 2>&1 ) || exit 2
run_gate "$F3"
if [ "$RC" = "1" ]; then
  ok "T3 非 ASCII 路径＋.sh 的坏脚本 ⇒ exit 1"
else
  bad "T3 期望 exit 1、实际 $RC"
  sed -n '1,10p' "$OUT" "$ERR" | sed 's/^/        /'
fi

# ══ T4：★ 普通坏脚本 ⇒ exit 1（★ 基本能力回归 ★★）══
F4="$WORK/f4"
mk_fixture "$F4"
printf '#!/usr/bin/env bash\nif [ 1 ]; then\n  echo broken\n' > "$F4/broken.sh"
( cd "$F4" && git add -A >/dev/null 2>&1 ) || exit 2
run_gate "$F4"
if [ "$RC" = "1" ]; then
  ok "T4 普通坏脚本 ⇒ exit 1"
else
  bad "T4 期望 exit 1、实际 $RC"
  sed -n '1,10p' "$OUT" "$ERR" | sed 's/^/        /'
fi

# ══ T5：★★ **负向用例**：★ 面规模过小 ⇒ ABORT（★ 不得 PASS ★★）══
F5="$WORK/f5"
mkdir -p "$F5/scripts/guards" || exit 2
( cd "$F5" && git init -q . && git config user.email t@example.invalid && git config user.name t ) || exit 2
cp "$GATE" "$F5/scripts/guards/check-shell-syntax-sweep.sh" || exit 2
chmod +x "$F5/scripts/guards/check-shell-syntax-sweep.sh"
printf '#!/usr/bin/env bash\ntrue\n' > "$F5/only.sh"
( cd "$F5" && git add -A >/dev/null 2>&1 ) || exit 2
run_gate "$F5"
if [ "$RC" = "2" ]; then
  ok "T5 面规模过小 ⇒ exit 2（★ ABORT、★ **不是** PASS ★★）"
else
  bad "T5 期望 exit 2（★ 面规模自检 ★★）、实际 $RC"
  sed -n '1,6p' "$OUT" "$ERR" | sed 's/^/        /'
fi

echo
echo "PASS=$PASS FAIL=$FAIL"
[ "$FAIL" -eq 0 ] || exit 1
exit 0
