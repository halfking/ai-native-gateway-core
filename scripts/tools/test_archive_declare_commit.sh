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

# ★ ★★ **★ 判据 ⑤（★ L369 轮补 ★）：★ 「目标 worktree 在途中 ⇒ 拒绝提交」那道护栏存在且被接线 ★★
# ★ ★★ **★ 为什么这道判据必须补（★ 实测事故 ★）★★：
#   ★ L366 轮跑本工具时、★ 主工作树正处在**并行车道的在途合并** ⇒ ★ ⇒ 本工具的提交动作
#   ★ 把别人的在途合并拖成了本车道的一笔合并提交 ⇒ ★ ⇒ **那是「毁别人在途」** ★
#   ★ ⇒ ⇒ 故：**提交前必须查【这个 worktree 的 git dir 里有没有在途标记】** ★
if ! grep -q "^def worktree_in_flight_state" scripts/tools/archive_block.py; then
    echo "❌ 缺少 worktree_in_flight_state（★ 查 worktree 私有 git dir 的在途标记 ★）"
    exit 1
fi

if ! grep -q "in_flight = worktree_in_flight_state(root)" scripts/tools/archive_block.py; then
    echo "❌ 守卫③ 没有被接进提交路径"
    exit 1
fi

if ! grep -q "正处在【" scripts/tools/archive_block.py; then
    echo "❌ 守卫③ 缺少拒绝说明文案"
    exit 1
fi

echo "✓ 判据 ⑤：在途状态护栏存在且被接进提交路径"

# ★ ★★ **★ 判据 ⑥（★ L369 轮补 ★）：★ 护栏**有牙** —— ★ 真造一个在途状态、★ 看它抓不抓得到 ★★
# ★ ★★ **★ 为什么不能只 grep（★ 量具纪律 ★）★★：
#   ★ 纯 grep 只能证明「**代码写着那行**」⇒ ★ ⇒ **抓不到「它算错了」** ★
#   ★ ⇒ ⇒ 故：★ 真建一个临时 git 仓、★ 造出 `MERGE_HEAD` ⇒ ★ **要求函数必须报出在途** ★
#   ★ ⇒ ⇒ **而【干净仓必须报空】** ⇒ ★ ⇒ **防「永远返回非空」那种一劳永逸式的假绿** ★
if ! python3 - <<'PY'
import importlib.util
import os
import subprocess
import sys
import tempfile

spec = importlib.util.spec_from_file_location(
    'ab', os.path.join('scripts', 'tools', 'archive_block.py'))
ab = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ab)

rc = 0
with tempfile.TemporaryDirectory() as td:
    subprocess.run(['git', 'init', '-q', '-b', 'main', '.'], cwd=td, check=True)
    subprocess.run(['git', '-C', td, 'config', 'user.email', 'gate@example.com'], check=True)
    subprocess.run(['git', '-C', td, 'config', 'user.name', 'gate'], check=True)
    with open(os.path.join(td, 'a.txt'), 'w', encoding='utf-8') as fh:
        fh.write('x\n')
    subprocess.run(['git', '-C', td, 'add', 'a.txt'], check=True)
    subprocess.run(['git', '-C', td, 'commit', '-q', '-m', 'x'], check=True)

    clean = ab.worktree_in_flight_state(td)
    if clean:
        print('FAIL: clean worktree reported in-flight: %r' % (clean,))
        rc = 1

    _rc, gd, _err = ab._git(['rev-parse', '--absolute-git-dir'], td)
    with open(os.path.join(gd.strip(), 'MERGE_HEAD'), 'w', encoding='utf-8') as fh:
        fh.write('deadbeef\n')
    busy = ab.worktree_in_flight_state(td)
    if not busy:
        print('FAIL: MERGE_HEAD present but not detected')
        rc = 1

    os.remove(os.path.join(gd.strip(), 'MERGE_HEAD'))
    os.mkdir(os.path.join(gd.strip(), 'rebase-merge'))
    busy2 = ab.worktree_in_flight_state(td)
    if not busy2:
        print('FAIL: rebase-merge dir present but not detected')
        rc = 1

sys.exit(rc)
PY
then
    echo "❌ 判据 ⑥：在途状态护栏没有抓得住（★ 函数要么不报、要么永远报 ★）"
    exit 1
fi

echo "✓ 判据 ⑥：在途状态护栏有牙（★ 干净仓报空、★ MERGE_HEAD 与 rebase-merge 都报出 ★）"

# ★ ★★ **★ 判据 ⑦（★ L372 轮补 ★）：★ lane 的默认值与告警存在且被接线 ★★
# ★ ★★ **★ 为什么这道判据必须补（★ 实测 ★）★★：
#   ★ 声明册的 `lane` 字段是【跨车道查重】的唯一依据 ⇒ ★ 而 L371 轮实测发现
#   ★ **两条车道的声明笔写的是同一个 lane 标识** ⇒ ★ ⇒ 那道查重分不出车道 ⇒
#   ★ ⇒ **撞车防护被静默削弱** ⇒ ★ ⇒ 故：★ 默认取本仓 git 身份 ＋ 不一致时告警 ★
if ! grep -q "^def default_lane_identity" scripts/tools/archive_block.py; then
    echo "❌ 缺少 default_lane_identity（★ 取本仓 git 身份 ★）"
    exit 1
fi

if ! grep -q "_lane_given = (args.lane or '').strip()" scripts/tools/archive_block.py; then
    echo "❌ declare 没有处理「lane 省略 ⇒ 默认取 git 身份」"
    exit 1
fi

if ! grep -q "跨车道查重按 lane 字段判" scripts/tools/archive_block.py; then
    echo "❌ 缺少「lane 与 git 身份不一致 ⇒ 告警」那段提示"
    exit 1
fi

if ! grep -q "add_argument('lane', nargs='?'" scripts/tools/archive_block.py; then
    echo "❌ argparse 的 lane 仍是必填（★ 省略时该走默认值 ★）"
    exit 1
fi

echo "✓ 判据 ⑦：lane 默认值与不一致告警存在且被接线"

# ★ ★★ **★ 判据 ⑧（★ L372 轮补 ★）：★ 默认身份真能取到（★ 有牙、★ 不是恒返回 ★）★★
if ! python3 - <<'PY'
import importlib.util
import os
import subprocess
import sys
import tempfile

spec = importlib.util.spec_from_file_location(
    'ab', os.path.join('scripts', 'tools', 'archive_block.py'))
ab = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ab)

rc = 0
with tempfile.TemporaryDirectory() as td:
    subprocess.run(['git', 'init', '-q', '-b', 'main', '.'], cwd=td, check=True)
    subprocess.run(['git', '-C', td, 'config', 'user.email', 'lane-owner@example.com'], check=True)
    got = ab.default_lane_identity(td)
    if got != 'lane-owner@example.com':
        print('FAIL: default_lane_identity returned %r' % (got,))
        rc = 1

    # ★ 身份没配时 ⇒ 必须回落到 user.name、★ 再回落到 unknown（★ 不能崩、★ 不能空 ★）
    # ★ ★★ **★ 而【必须先隔离全局配置】★★：★ `git config --get user.email` 在临时仓里
    #   ★ **会取到全局身份**（★ 本机全局就配着 ★）⇒ ★ ⇒ 不隔离就永远走不到回落那一档 ★
    _old_global = os.environ.get('GIT_CONFIG_GLOBAL')
    _old_system = os.environ.get('GIT_CONFIG_SYSTEM')
    os.environ['GIT_CONFIG_GLOBAL'] = os.devnull
    os.environ['GIT_CONFIG_SYSTEM'] = os.devnull
    try:
        with tempfile.TemporaryDirectory() as td2:
            subprocess.run(['git', 'init', '-q', '-b', 'main', '.'], cwd=td2, check=True)
            subprocess.run(['git', '-C', td2, 'config', 'user.name', 'lane-owner'], check=True)
            got2 = ab.default_lane_identity(td2)
            if got2 != 'lane-owner':
                print('FAIL: fallback to user.name returned %r' % (got2,))
                rc = 1

        with tempfile.TemporaryDirectory() as td3:
            subprocess.run(['git', 'init', '-q', '-b', 'main', '.'], cwd=td3, check=True)
            got3 = ab.default_lane_identity(td3)
            if got3 != 'unknown':
                print('FAIL: final fallback returned %r' % (got3,))
                rc = 1
    finally:
        if _old_global is None:
            os.environ.pop('GIT_CONFIG_GLOBAL', None)
        else:
            os.environ['GIT_CONFIG_GLOBAL'] = _old_global
        if _old_system is None:
            os.environ.pop('GIT_CONFIG_SYSTEM', None)
        else:
            os.environ['GIT_CONFIG_SYSTEM'] = _old_system

sys.exit(rc)
PY
then
    echo "❌ 判据 ⑧：默认身份取不到（★ 函数要么不返回、要么恒返回 ★）"
    exit 1
fi

echo "✓ 判据 ⑧：默认身份有牙（★ 取 user.email、★ 回落 user.name、★ 再回落 unknown ★）"

echo ""
echo "=== L307 轮门全部通过 (8/8) ==="
exit 0
