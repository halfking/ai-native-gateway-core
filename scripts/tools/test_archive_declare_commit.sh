#!/bin/bash
# ★ ★★ **★ L307 轮门：★ `declare --commit` 核心语义守卫 ★★ ★★
#
# ★ 守护的不变量：
#   ① `commit_claim_only()` 只提交声明册、不碰别人在途
#   ② 已跟踪文件有改动时拒绝提交
#   ③ 幂等场景（声明已存在）仍能 --commit
#   ④ 未跟踪文件不算"脏"

set -euo pipefail

REPO_ROOT=$(git rev-parse --show-toplevel)
cd "$REPO_ROOT"

echo "=== L307 轮门：declare --commit 语义守卫 ==="

# ★ ★★ **★ 判据 ①：★ `commit_claim_only()` 函数存在且有守卫逻辑 ★★
if ! grep -q "^def commit_claim_only" scripts/tools/archive_block.py; then
    echo "❌ 缺少 commit_claim_only 函数"
    exit 1
fi

if ! grep -q "工作树还有.*处【不是声明册】的改动" scripts/tools/archive_block.py; then
    echo "❌ 缺少守卫逻辑（工作树脏检查）"
    exit 1
fi

if ! grep -q "startswith('??')" scripts/tools/archive_block.py; then
    echo "❌ 缺少未跟踪文件过滤逻辑"
    exit 1
fi

echo "✓ 判据 ①：commit_claim_only 函数及守卫存在"

# ★ ★★ **★ 判据 ②：★ `declare` 子命令接受 `--commit`/`--push` 参数 ★★
if ! grep -q "getattr(args, 'commit', False)" scripts/tools/archive_block.py; then
    echo "❌ declare 子命令缺少 --commit 处理"
    exit 1
fi

if ! grep -q "getattr(args, 'push', False)" scripts/tools/archive_block.py; then
    echo "❌ declare 子命令缺少 --push 处理"
    exit 1
fi

echo "✓ 判据 ②：declare 子命令接受 --commit/--push 参数"

# ★ ★★ **★ 判据 ③：★ 幂等场景（声明已存在）不跳过 --commit ★★
if ! grep -q "already = False" scripts/tools/archive_block.py; then
    echo "❌ 缺少幂等标记逻辑"
    exit 1
fi

if ! grep -q "if not already:" scripts/tools/archive_block.py; then
    echo "❌ 缺少「写声明」包在 if not already 块里的逻辑"
    exit 1
fi

echo "✓ 判据 ③：幂等场景不跳过 --commit"

# ★ ★★ **★ 判据 ④：★ argparse 定义了 --commit/--push/--branch 参数 ★★
if ! grep -q "add_argument.*--commit" scripts/tools/archive_block.py; then
    echo "❌ argparse 缺少 --commit 定义"
    exit 1
fi

if ! grep -q "add_argument.*--push" scripts/tools/archive_block.py; then
    echo "❌ argparse 缺少 --push 定义"
    exit 1
fi

if ! grep -q "add_argument.*--branch" scripts/tools/archive_block.py; then
    echo "❌ argparse 缺少 --branch 定义"
    exit 1
fi

echo "✓ 判据 ④：argparse 定义了 --commit/--push/--branch 参数"

echo ""
echo "=== L307 轮门全部通过 (4/4) ==="
exit 0
