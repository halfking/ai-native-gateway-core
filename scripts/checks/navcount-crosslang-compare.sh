#!/usr/bin/env bash
# navcount-crosslang-compare.sh —— 「导航口径」判据的【跨语言命中集对拍】。
#
# ★★ **它回答的是哪个问题 ★★：
#
#   Go 侧载体门（internal/navcountguard）声称「与 TS 活门（navCounts.test.ts）同口径」
#   ⇒ ★ 而「同口径」这句话**不能靠嘴说** ⇒ ★ 得能逐条复算 ★
#   ⇒ ★ 风险：抽取与匹配在 **JS 与 Go 两个正则引擎**里各写了一遍
#     ⇒ ★ 例：JS 的 `\s` 含 `\v`／U+00A0、★ Go 的 `\s` 只有 ASCII 空白
#     ⇒ ★ 差异真出现时、★ 两边给出**不同的命中集**
#   ⇒ ★ Go 包**内部**的对拍（掩码 vs 折叠）验的是「Go 自己两套抽取一致」
#     ⇒ ★ 它**验不到**「Go 的折叠 == TS 的折叠」★ ⇒ ★ **这是真实盲区**
#   ⇒ ★ ⇒ 本脚本把两边的命中集各吐一份、★ **逐字节相等**才算数 ★
#
# ★★ **为什么它【不是门】、★ 而是维护期工具 ★★：
#
#   ★ 命中集**跟着文档走**（★ 稿子一改、★ 命中集就变 ★）
#   ★ ⇒ ★ 若做成「提交一份快照、★ 门断言相等」⇒ ★ 每次改稿子都要重生成 ⇒ ★ 那是摩擦不是门
#   ★ ⇒ ★ 本脚本是**一条可复算的核对方法** ★
#
# ★ 退出码：0 = 两侧逐字节相等；1 = 不等（★ 规则或抽取口径变了 ★）
# ★ 前置：本机要有 node（★ 载体上没有、★ 所以它【不是载体门】★）。
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

if ! command -v node >/dev/null 2>&1; then
  echo "✗ 本机没有 node ⇒ ★ 本脚本是【维护期工具】、★ 需要 node 才能跑 ★" >&2
  exit 2
fi

JS_DUMP="$(mktemp)"
GO_DUMP="$(mktemp)"
trap 'rm -f "$JS_DUMP" "$GO_DUMP"' EXIT

# ① JS 侧（TS 伴随脚本）的命中集
node scripts/scan-nav-count-mismatch.mjs --dump > "$JS_DUMP" || {
  echo "✗ JS 侧吐 dump 失败（★ 脚本本身红了、★ 说明稿子有漂移或真源读不到 ★）" >&2
  exit 1
}

# ② Go 侧（载体门）的命中集
if ! NAVCOUNT_DUMP_FILE="$GO_DUMP" go test ./internal/navcountguard/ -run TestNavCountCrossLangDump -count=1 >/dev/null 2>&1; then
  echo "✗ Go 侧吐 dump 失败（★ 跑测试失败 ★）" >&2
  exit 1
fi

# ③ 逐字节对拍
if diff -u "$JS_DUMP" "$GO_DUMP"; then
  echo "✓ 跨语言命中集逐字节相等（★ JS 侧 == Go 侧 ⇒ ★ 「同口径」这句话算数 ★）"
  exit 0
fi

echo "✗ 跨语言命中集不一致 ⇒ ★ 要么规则表变了、★ 要么两边的抽取口径变了 ★" >&2
echo "★ 处理：先看 diff 定位是哪一条规则；★ 若确认是口径变更、★ 两边都要同步改 ★" >&2
exit 1
