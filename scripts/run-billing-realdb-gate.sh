#!/usr/bin/env bash
# requires-bash: 4
# ★ 本脚本用了 bash 4+ 特性（★ 第 115 行 mapfile）⇒ macOS 自带 bash 3.2 跑不了
# ★ ⇒ 运行前提是 bash ≥ 4（Linux 主机）★。
# ★ 2026-12-07 L417 轮补：★ 此前未声明 ⇒ 按仓内约定「没有声明 ⇒ 必须能在
# ★ bash 3.2 上跑」⇒ sql/schema 的 shell_bash_prereq_declaration_gate_test.go 判红。
# run-billing-realdb-gate —— maas/billing 包的**真库**判据专用入口。
#
# ★ 为什么它必须独立于 scripts/run-realdb-gate.sh ★：
#   那支脚本的名单、存在性自检、反向自检、分母统计**全部绑定在 ./bg/ 包**
#   （★ 名单是 bg/ 下的文件名、★ 反向自检扫的是 bg/*_realdb_test.go ★）
#   ⇒ ⇒ 把 maas/billing 的门塞进去会**破坏它的分母语义**（★ 那是它全部读数
#   可信的基础 ★）⇒ ★ ⇒ 而【maas/billing 的真库腿用【另一个 DSN 变量】】
#   （★ `LLM_GATEWAY_BILLING_TEST_DSN`、★ 而 bg/ 那支用 `TEST_DATABASE_URL` ★）
#   ⇒ ⇒ **两条通道的 DSN 指向不同的库、★ 库名守卫口径也不同**（★ billing 那条
#   会 INSERT、★ 所以它带 internal/testguard 的隔离库守卫 ★）⇒ ★ ⇒ **必须
#   独立成一支** ★
#
# ★ 而【它治的是哪个病】★★：★ maas/billing 的真库门在裸 `go test ./maas/billing/`
#   下**静默 t.Skip**（★ DSN 未设时 ★）⇒ ★ ⇒ 而【「折叠掉的 SKIP」与「通过」在
#   输出上无法区分】★ ⇒ ★ ⇒ 2026-12-05 L343 轮实测就撞到了这个病：★ **那道门
#   独自抓出了上游 loader 的剥层口径缺陷**（★ 而它在本地一直是 SKIP、★ 从未
#   提供过任何证据 ★）⇒ ★ ⇒ **所以它必须有【一个能被主动调用的入口】** ★
#
# 用法：
#   LLM_GATEWAY_BILLING_TEST_DSN='postgres://...' scripts/run-billing-realdb-gate.sh
#   scripts/run-billing-realdb-gate.sh --list        # 只列登记了哪些，不连库
#
# 退出码（★ 脚本层三态可区分 ★）：
#   0  全部真库判据真跑且通过
#   1  有判据 FAIL
#   2  DSN 未设置（**不是通过** —— 这是「没跑成」）
#
# ★ 而【★ 通过 make 调用时、★ 这三态会被压成一态 ★】★★：★ GNU make 对 recipe
#   失败**一律**退出 2 ⇒ ★ ⇒ 「缺 DSN（脚本退 2）」与「有判据红（脚本退 1）」
#   在 make 层**都是 2** ⇒ ★ ⇒ **要区分请直接调本脚本、看退出码与输出**
#   （★ 2026-12-06 实测订正 ★：★ 本脚本头原先写的是「在 make 层也可区分」、★ 而实测不成立 ★）
#
# ⚠ 与 bg/ 那支同款：★ **跑之前请确认 DSN 指向一次性库**。
#   maas/billing 的真库门会 INSERT（★ billing_configs 等 ★）⇒ ★ ⇒ 它自带
#   internal/testguard 的隔离库守卫（★ 目标不是一次性库 ⇒ 那条腿 SKIP ★），
#   但**守卫是第二道闸**、★ 第一道仍是「别把 DSN 指向产品库」。

set -uo pipefail

# ★★ 专用构建缓存 ★★
# ★ 本脚本会跑 `go test ./maas/billing/` ⇒ ⇒ 它是仓内「编译型脚本」⇒ ⇒ 而
# ★ `scripts/ursmcheck/gocache_script_family_guard_test.go` 的判据③要求：
# ★ **在作用域内的编译型脚本必须把 GOCACHE 指向专用目录** ⇒ ⇒ 否则它的 go
# ★ 子进程会往【用户的全局缓存】里写产物（★ 实测单包 `go test ./admin/` 就要
# ★ 846 MB ★）⇒ ⇒ ★ 而【本轮末补上这一段、★ 正是被那道门点名的后果】★★
# ★
# ★ 【失败安全】（★ 与 `scripts/run-realdb-gate.sh` 逐字同款 ★）：★ 找不到共享
# ★ 入口 ⇒ ⇒ **不设 GOCACHE**（★ 宁可漏隔离、★ 也不要把 GOCACHE 设成垃圾值
# ★ ⇒ ⇒ 那会让 go 直接报错 ⇒ ⇒ 把脚本弄坏 ★）。
__gocache_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd)" || __gocache_dir=""
while [ -n "$__gocache_dir" ] && [ ! -f "$__gocache_dir/scripts/lib/gocache.sh" ] && [ "$__gocache_dir" != "/" ]; do
  __gocache_dir="$(dirname "$__gocache_dir")"
done
if [ -n "$__gocache_dir" ] && [ -f "$__gocache_dir/scripts/lib/gocache.sh" ]; then
  . "$__gocache_dir/scripts/lib/gocache.sh"
  gocache_use billing-realdb-gate
fi

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT" || exit 1

# 真库判据的过滤表达式：文件名单独列在下面，不靠命名通配 ——
# 漏一个文件名 = 静默少跑一条判据，而那种漏是看不见的。
BILLING_REALDB_FILES=(
  db_pack_manager_realdb_test.go
  window_quota_lister_realdb_test.go
  window_quota_realdb_test.go
)

# ⚠ 名单必须与磁盘**逐字一致**。任何不存在的文件名都会被 go test 静默忽略
#   （-run 对不存在的文件不报错），所以下面先做存在性自检。
missing=0
for f in "${BILLING_REALDB_FILES[@]}"; do
  if [[ ! -f "maas/billing/$f" ]]; then
    printf 'run-billing-realdb-gate: 名单里的 maas/billing/%s 在磁盘上不存在\n' "$f" >&2
    missing=$((missing + 1))
  fi
done
if (( missing > 0 )); then
  printf 'run-billing-realdb-gate: %d 个文件不存在，名单已腐化，拒绝运行\n' "$missing" >&2
  exit 1
fi

# 反向自检：磁盘上有而名单里没有的 realdb 文件。
# 少了它 = 有人新写了判据却没登记，而「没登记」的默认表现就是不跑。
on_disk=$(cd "$REPO_ROOT/maas/billing" && ls -1 *_realdb_test.go 2>/dev/null | sort)
in_list=$(printf '%s\n' "${BILLING_REALDB_FILES[@]}" | sort)
unlisted=$(comm -23 <(printf '%s\n' "$on_disk") <(printf '%s\n' "$in_list"))
if [[ -n "$unlisted" ]]; then
  printf 'run-billing-realdb-gate: 以下真库判据文件未登记进本脚本，**它们不会被跑**：\n' >&2
  printf '  %s\n' "$unlisted" >&2
  printf '  新增判据必须登记到 BILLING_REALDB_FILES，否则等于没写。\n' >&2
  exit 1
fi

if [[ "${1:-}" == "--list" ]]; then
  printf 'run-billing-realdb-gate: 登记真库判据 %d 个文件（未连库）\n' "${#BILLING_REALDB_FILES[@]}"
  printf '%s\n' "${BILLING_REALDB_FILES[@]}" | sed 's/^/  /'
  exit 0
fi

DSN="${LLM_GATEWAY_BILLING_TEST_DSN:-}"
if [[ -z "$DSN" ]]; then
  printf 'run-billing-realdb-gate: LLM_GATEWAY_BILLING_TEST_DSN 未设置\n' >&2
  printf '  ⇒ **没跑成**（不是通过）。裸 go test 下这些判据会静默 SKIP，\n' >&2
  printf '    引用它们的状态时必须写 PASS=N/SKIP=M，不能只写「全绿」。\n' >&2
  printf '  ⇒ 真要跑 ⇒ 显式 export 一个指向**一次性库**的 DSN（★ 库名须含 _it 或\n' >&2
  printf '    scratch/e2e/tmp/bench/itgate、★ 否则那条腿会因守卫而 SKIP ★）。\n' >&2
  exit 2
fi

printf 'run-billing-realdb-gate: %d 个真库判据文件，连库执行中…\n' "${#BILLING_REALDB_FILES[@]}"

# 从登记文件里抽出全部 `func TestXxx(` 名 ⇒ 精确圈定子集。
mapfile -t declared_tests < <(
  for f in "${BILLING_REALDB_FILES[@]}"; do
    grep -oE '^func (Test[A-Za-z0-9_]+)\(' "maas/billing/$f" 2>/dev/null | sed -E 's/^func //; s/\($//'
  done | sort -u
)
if (( ${#declared_tests[@]} == 0 )); then
  printf 'run-billing-realdb-gate: 从登记文件里没抽到任何 Test 函数名，拒绝运行\n' >&2
  printf '  （函数抽取失效会让读数变成 0/0/0，而 0/0/0 看起来像「全过」）\n' >&2
  exit 1
fi

# build tag 检查：带 `//go:build` 的文件默认不参与编译 ⇒ 声明数 > 实跑数。
tagged=0
for f in "${BILLING_REALDB_FILES[@]}"; do
  if head -5 "maas/billing/$f" 2>/dev/null | grep -qE '^//go:build'; then
    printf 'run-billing-realdb-gate: maas/billing/%s 带 //go:build，默认构建下不参与编译\n' "$f" >&2
    tagged=$((tagged + 1))
  fi
done
if (( tagged > 0 )); then
  exit 1
fi

run_expr="^($(IFS='|'; echo "${declared_tests[*]}"))$"

# -v：SKIP 必须逐条可见。不用 -v 的话 SKIP 行会被 go test 折叠掉，
# 而「折叠掉的 SKIP」与「通过」在输出上无法区分 —— 那正是本脚本要治的病。
subset=$(go test ./maas/billing/ -count=1 -v -timeout=900s -run "$run_expr" 2>&1)

passed=$(printf '%s\n' "$subset" | grep -cE '^--- PASS')
failed=$(printf '%s\n' "$subset" | grep -cE '^--- FAIL')
skipped=$(printf '%s\n' "$subset" | grep -cE '^--- SKIP')
declared_n=${#declared_tests[@]}

# 第二道自检：跑出来的用例数必须等于声明的用例数。
# 少一个 = 有用例名没被 go test 匹配上，而那会让读数**少报**失败。
observed=$(printf '%s\n' "$subset" | grep -cE '^--- (PASS|FAIL|SKIP)')
if (( observed != declared_n )); then
  printf 'run-billing-realdb-gate: 声明 %d 个用例，实测只跑出 %d 个 —— 读数不可信，拒绝汇报\n' \
    "$declared_n" "$observed" >&2
  printf '  （少跑的用例不会变红，它只会从读数里消失）\n' >&2
  printf '%s\n' "$subset" >&2
  exit 1
fi

printf '\nrun-billing-realdb-gate: 真库判据读数 —— PASS=%d / FAIL=%d / SKIP=%d（分母=登记判据 %d 个用例）\n' \
  "$passed" "$failed" "$skipped" "$declared_n"

if (( failed > 0 )); then
  printf '%s\n' "$subset" >&2
  exit 1
fi

# ★ 而【SKIP 不是通过】★★：★ 本仓的纪律是「A skip is NOT evidence」。
#   所以这里**明确报出 SKIP 数**（★ 上面那行已经有了 ★）⇒ ★ ⇒ 而【若全部
#   SKIP、★ 那意味着这条腿没提供任何证据】★ ⇒ ★ ⇒ 显式点出来。
if (( passed == 0 && skipped > 0 )); then
  printf 'run-billing-realdb-gate: ⚠ 全部 SKIP、零 PASS —— **这条腿没提供任何证据**\n' >&2
  printf '  （多半是 DSN 指到了非隔离库、★ 被 internal/testguard 的守卫挡下了 ★）\n' >&2
  exit 1
fi

exit 0
