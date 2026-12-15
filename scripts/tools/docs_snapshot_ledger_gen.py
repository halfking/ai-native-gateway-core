#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""docs_snapshot_ledger_gen.py —— docs 快照台账的**生成器**（★ 2026-12-01 L257 轮落仓 ★）

★★ ★★ 为什么这个生成器本轮才落仓（★ L257 轮实测抓到的真缺口 ★）★★
  ★ L253 轮只落了**门**（`docs_snapshot_gate_test.go`）＋ **台账**（`docs_snapshot_ledger.tsv` ★）
  ★ ⇒ ★ **生成台账的那段代码没落仓** ⇒ ★ 谁要新增登记、★ 就只能**手写** ★
  ★ ⇒ ★ ★★ **L257 轮实测后果**：★ 上游新增两份 handoff 文档时、★ 手写登记了两行、
    ★ ★ **sha 是编的**（★ `75a31d3266…`／`4587c53612…` ⇒ ★ **在本仓历史里根本查不到** ★）
  ★ ⇒ ★ 后果链：★ ① 台账门 C4（★ 历史树必须可寻址 ★）**当场红** ✔
                ★ ② 本轮新门把「查不到的树」当成「文件当时不存在」⇒ ★ **误报 2 条新真错** ✔
                ③ ⇒ ⇒ ★ **一个假的登记值能同时污染两道门** ★★
  ★ ⇒ ⇒ ★★ **正解**：★ **登记必须由工具产出** ⇒ ★ 编不出来 ★
    ★ 本生成器就是那道「**产出真值**」的工具 ★★

★ 关键口径（★ 与门侧一致、★ 两侧必须同款 ★）★★
  ★ `snapshot_sha` ＝ 该文件**最后一次被改**的提交（★ 不是第一次引入 ★）
    ⇒ ★ 那笔提交的树 ＝ **它当时的树** ★
    ⇒ ★ **当前工作树里该文件的内容 == 快照内容**（★ L254 轮已逐字对拍、★ 零差异 ★）
  ★ `refs` ／ `anchored_refs` ＝ 实测出来的（★ **不手填** ★）

★ ★★ 为什么「最后一次修改」而不是「第一次引入」★★
  ★ 文档被改过 ⇒ ★ 它的行号引用可能随之更新 ⇒ ★★
  ★ ⇒ ★ 只有「最后修改」那笔提交的树、★ 才与它的**最终内容**对应 ★★

★★ ★★ ★★ 【★ 最容易踩的坑：★ blob hash ≠ commit SHA ★★】★★
  ★ `git hash-object <file>` 给的是【**blob hash**】、★ **不是**本工具要写的【commit SHA】★★
  ★ ⇒ ★ 手填时写成 blob hash ⇒ ★ **门会红「在本仓历史里不可寻址」**
    （★ 因为门判的是【**提交**在历史里存在】、★ 而 blob 不在 `git cat-file` 的 **commit** 类目里 ★）★
  ★ ⇒ ★ 两种 sha 对同一份文档「**看着都对**」（★ blob 描述内容、★ commit 描述树 ★）
    ★★ ⇒ ★★ **不写下来、★ 下一轮就会再踩一次** ★★
  ★ ⇒ ★★ **正解**：★ 本工具用 `git log -1 --format=%H -- <path>` 取**最后一次修改的提交** ★★
    ★ ★★ 而【**不要手抄**】★★ ⇒ ★ 用本工具或 `git log -1` 取值 ★

★★ ★★ ★★ 【★ 诚实边界：★ **本工具的口径**没有**完全复原 L253 轮的台账 ★★】★★
  ★ L253 轮只落了**门** ＋ **台账**、★ **生成台账的那段代码从未落仓** ⇒ ★
    ★ **仓内不可考据**（★ 查 `git show 0badeabce4 --stat` ⇒ ★ 只有门与台账、★ 没有脚本 ★）★
  ★ ⇒ ★ 本轮**实测了 8 种候选口径**并**量化「能复现台账的比例」**：★★
  ★   ★ `bulk-plain`（★ 全历史一次扫、★ 首次出现即答案 ★）⇒ ★ **1,777 / 1,782（99.7%）** ★
  ★   ★ `bulk-nomerges` ⇒ ★ **1,777 / 1,782（99.7%）** ★
  ★   ★ `bulk-fp`（★ `--first-parent` ★）⇒ ★ **437 / 1,782（24.5%）** ★
  ★   ★ `bulk-nomerges-fp` ⇒ ★ **446 / 1,782（25.0%）** ★
  ★   ★ `bulk-m-only`（★ `--diff-filter=M` ★）⇒ ★ **604 / 1,782（33.9%）** ★
  ★   ★ 逐文件口径：★ `git log -1` 原样 ⇒ ★ 命中 3 / 3（★ 那几行的最后修改**就是 merge 本身** ★）★
  ★ ⇒ ⇒ ★ **残余 1 行**（★ `docs/audit/2026-09-17-credential-probe-false-unavailable-incident.md` ★）：
  ★   ★ 台账 `c7e22762`（★ **第一父线**上的真实改动 ★）／★ `git log -1` 给 `59f770cf`（★ merge 本身 ★）
  ★   ★ ⇒ ★ **那一条的精确规则**（★ 「沿第一父链、★ 取该文件相对第一父真正变化的最后一笔」★）
  ★     **本轮没有把它写成代码**（★ 判据可推、★ 但仓内无法验证它对其它行也成立 ★
  ★     ⇒ ★ **不写没被验证过的代码** ★ ⇒ ★ 登记为**待裁决** ★）
  ★ ⇒ ⇒ ★★ **⇒ 本工具的定位是「**批量口径的快速工具 ＋ 台账对拍器**」★★
  ★   ★ ★ **`--out` 不得直接覆盖台账**（★ 它会改动那几行的 sha ★）★★
  ★   ★ ★ **正确用法**：★ `--check` 看差异、★ **人工逐条裁决**后再决定要不要重生成 ★★
  ★ ⇒ ★ **本轮的门不受影响**：★ 门的判定读的是**台账里已有的 sha**（★ 那几行的树已被 L254 轮
  ★   与本轮**双向实测**过：★ 「当前内容 == 快照内容」零差异 ★）⇒ ★ **生成器口径与判定口径是两件事** ★

★★ ★★ 三条实现坑（★ 承自 L253 轮的实测、★ 别再踩 ★）★★
  ① git 对**非 ASCII 路径**会加引号并转义（★ `--name-only` 输出里是 `"docs/12\\345\\260\\217…"` ★）
    ⇒ ★ 批量解析对中文路径**逐条失配** ⇒ ★ **必须用 `-z`**（★ git 不给路径加引号 ★）
  ② **merge 提交默认不输出 `--name-only`** ⇒ ★ 「最后修改发生在 merge 里」的文档
    在批量扫描里**根本看不见**（★ 实测有 **3** 份 ★）⇒ ★ 必须**逐文件权威查询**补齐
  ③ **两种量具给出两个数时**（★ L253 轮实测 **1,427 vs 933** ★）⇒ ★ **不要先信快的那个**
    ⇒ ★ 要回去找**最慢但最准**的那条路（★ `git log -1 --format=%H -- <path>` ★）
    ⇒ ★ 而且慢的那条必须**抽样对拍**、★ 否则「慢」也可能只是「另一种错」

用法：
    python3 scripts/tools/docs_snapshot_ledger_gen.py            # ★ 打印到 stdout ★
    python3 scripts/tools/docs_snapshot_ledger_gen.py --out <路径> # ★ 落盘 ★
    python3 scripts/tools/docs_snapshot_ledger_gen.py --check <台账路径>  # ★ 对拍已有台账 ★
"""

import argparse
import hashlib
import os
import re
import subprocess
import sys

REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

REF_RE = re.compile(
    r'([A-Za-z0-9_./\-]+\.(?:go|sql|ts|tsx|js|mjs|sh|yml|yaml|md|py|toml|json)):(\d+)(?:-(\d+))?')
ANCHOR_RE = re.compile(
    r'([A-Za-z0-9_./\-]+\.(?:go|sql|ts|tsx|js|mjs|sh|yml|yaml|md|py|toml|json)):(\d+)(?:-(\d+))?#([A-Za-z0-9_\-]+)')


def git(*args):
    return subprocess.run(['git'] + list(args), cwd=REPO, capture_output=True, text=True)


def docs_with_refs():
    """扫 `docs/` 下所有**含行号引用**的 md（★ 返回相对路径列表 ★）。"""
    out = []
    for dirpath, dirnames, filenames in os.walk(os.path.join(REPO, 'docs')):
        dirnames[:] = [d for d in dirnames if d != 'node_modules']
        for fn in filenames:
            if not fn.endswith('.md'):
                continue
            p = os.path.join(dirpath, fn)
            rel = os.path.relpath(p, REPO).replace(os.sep, '/')
            try:
                with open(p, encoding='utf-8') as f:
                    txt = f.read()
            except (OSError, UnicodeDecodeError):
                continue
            if REF_RE.search(txt):
                out.append(rel)
    out.sort()
    return out


def last_change_sha(rel):
    """一个文件**最后一次被改**的提交（★ 权威逐文件查询 ★）。

    ★ ★★ **口径 ＝ `git log -1` 的原样**（★ 本轮实测 ★）★★
      ★ ★ **不要**自己加 `--first-parent`／`--no-merges`（★ 本轮三次都踩了 ★）★★
      ★ ⇒ ★ 台账里 **1,781 行**的 sha 就是这么来的（★ L253 轮生成 ★）⇒ ★ 口径**不能改** ★
      ★ ⇒ ★ 实测反例①（★ 加 `--first-parent` ⇒ ★ **1,335 行**不符 ★）：
        ★ `docs/01-requirements/SYSTEM_REQUIREMENTS.md`
        ⇒ ★ 无 first-parent 给 `100e6f83`（★ ★ 台账值 ★）／★ 加了给 `2d586a2a`（★ ★ 不符 ★）★
      ★ ⇒ ★ 实测反例②（★ 加 `--no-merges` ⇒ ★ **18 行**不符 ★）：
        ★ `docs/04-implementation/plan/2026-08-27-phase0-drift-metrics-inventory.md`
        ⇒ ★ 台账记 `362f2b88`（★ **它自己就是个 merge 提交** ★）
        ⇒ ★ ⇒ ★★ **台账口径**是「含 merge 的、★ 拓扑序最靠前的那笔」★★
          （★ 该 merge 被**多份文档共用** ⇒ ★ ★ 这是批量扫描的产物、★ 不是一个笔误 ★）
      ★ ⇒ ★ **git log 是按拓扑序排的**（★ merge 提交排在其父之前 ★）⇒ ★ 「最后一次」的
        ★ 判据**依赖拓扑序**、★ 不是「时间最晚」⇒ ★ **别自己重排** ★★
    """
    # ★ ★★ **口径 ＝ `git log -1 -- <path>` 的原样**（★ 本轮实测钉死 ★）★★
    #   ★ ★★ **本轮实测过 8 种候选口径、★ 量化「能复现台账的比例」★★
    #     ⇒ ★ `bulk-plain`（★ 全历史一次扫、★ 首次出现即答案 ★）命中 **1,777 / 1,782（99.7%）** ★
    #     ⇒ ★ 逐文件口径里、★ **`git log -1` 原样**能逐条命中 ★
    #   ★ ⇒ ★ **台账口径 ＝ 「批量扫、★ 扫不到的逐文件补齐」**（★ 与 L253 轮头注释写的一致 ★）
    #   ★ ⇒ ★ ★ **扫不到的那几行**（★ 实测 4 行 ★）＝ ★ merge 引入的 ＋ 路径特殊的 ★
    #   ★   ⇒ ★ **逐文件补齐时必须用 `git log -1` 的原样**（★ **不能**加 `--no-merges`／`--first-parent` ★）
    #   ★ ⇒ ★ 实测反例①：★ 加 `--no-merges` ⇒ ★ 那 4 行里的 3 行给出**别的**值（★ 台账值不对 ★）
    #   ★ ⇒ ★ 实测反例②：★ 加 `--first-parent` ⇒ ★ **1,335 行**不符（★ `git log` 按**拓扑序**排 ★）
    #   ★ ⇒ ★ 实测反例③：★ `--no-merges` 口径下、★ 台账里那条 `362f2b88` **它自己就是个 merge 提交**
    #     ⇒ ★ ⇒ ★★ **台账口径是「含 merge 的、★ 拓扑序最靠前的那笔」** ★★
    # ★ ★★ **补齐口径 ＝ `git log -1 -- <path>` 的原样**（★ 含 merge ★）★★
    #   ★ ★★ **两段口径合起来 ＝ 本工具的完整口径** ★★
    #   ★ **① 批量段**（★ 全历史一次扫、★ 首次出现即答案 ★）⇒ ★ 含 merge 提交 ★
    #     ⇒ ★ 实测命中 **1,777 / 1,782（99.7%）** ★
    #   ★ **② 补齐段**（★ 批量扫不到的那几行 ★）⇒ ★ `git log -1` 原样 ★
    #     ⇒ ★ 实测补齐命中 3 / 3（★ 那几行的最后修改**就是 merge 本身** ★）★
    r = git('log', '-1', '--format=%H', '--', rel)
    s = r.stdout.strip()
    if not s:
        return ''
    t = git('cat-file', '-t', s).stdout.strip()
    if t != 'commit':
        return ''
    return s


def bulk_last_change(files):
    """★ 批量算「最后一次被改」的提交（★ 快口径 ★）。

    ★ 口径（★ L253 轮已逐条验证过的 ★）：★★
      ★ ① `git log --name-only -z --format=...` 一次扫全部历史 ⇒ ★ **非 ASCII 路径不被加引号转义**
        （★ 坑① ★）★★
      ★ ② **merge 提交默认不输出 `--name-only`** ⇒ ★ 批量会漏掉「最后修改发生在 merge 里」的文件
        （★ 坑② ★）⇒ ★ **那些必须逐文件补齐**（★ 下面做 ★）★★
      ★ ③ **「最后一次被改」不是「第一次引入」** ⇒ ★ 要**从新到旧**扫、★ **首次命中即答案** ★★
      ★ ④ ★★ **不要加 `--first-parent`**（★ 本轮实测 ★）★★
        ★ 加了会让 **1,335 行**与台账不符（★ 因为 `git log` 是按**拓扑序**排的 ★）★★

    ★ ★★ **分隔符与字节序必须写对**（★ 本轮实测连踩两次 ★）★★
      ★ `--name-only -z` 的文件名列表本身就用 **NUL** 分隔 ⇒ ★ 若 sha 也用 NUL 前缀，
        ★ **两者无法区分** ⇒ ★ 解析时会把**上一笔**提交的文件名配到**这一笔**的 sha 上
        ⇒ ⇒ ★ **实测后果**：★ `docs/…/ARCHITECTURE.md` 的「最后修改」被算成**更早**的一笔
        ⇒ ⇒ ★ **146 行台账 sha 与权威查询不符**（★ 台账是对的、★ **量具错了** ★）
      ★ ⇒ ★ 正解：★ sha 行用 **\\x01** 前缀（★ 文件名列表里不会出现 \\x01 ★）★
      ★ ⇒ ★ 且 **字节序是「sha 在前、文件名在后」**（★ 实测：`\\x01<sha>\\0\\n<file>\\0` ★）
        ⇒ ★ 切分后文件名前**带一个换行**（★ `\\n` ★）⇒ ★ **必须剥掉**、★
          ★ 否则文件名匹配不上 ⇒ ★ **配对错位**（★ 这是本轮第二次踩同一个坑 ★）★
    """
    out = {}
    if not files:
        return out
    # ★ ★★ 注意：★ 本函数**只当快速提示**、★ **不产生结论** ★（★ merge 场景会偏 ★）
    r = subprocess.run(
        ['git', 'log', '--name-only', '-z', '--format=%x01%H'],
        cwd=REPO, capture_output=True)
    raw = r.stdout
    sha = ''
    for part in raw.split(b'\x00'):
        if not part:
            continue
        s = part.decode('utf-8', 'replace')
        if s.startswith('\x01'):
            cand = s[1:].strip()
            sha = cand if re.fullmatch(r'[0-9a-f]{40}', cand) else ''
            continue
        # ★ 文件名块：★ **剥掉前导换行**（★ `git` 在 sha 与文件名之间放了一个 `\n` ★）★
        name = s.lstrip('\n')
        if not name:
            continue
        if sha and name not in out:
            out[name] = sha
    return out


def sha_date(sha):
    r = git('show', '-s', '--format=%ad', '--date=short', sha)
    return r.stdout.strip()


# ★★ ★★ 【★ L418 轮新增：★ 内容核验 ＋ 逐文件权威回退 ★】★★
#
# ★ **为什么要有这一段（★ 本轮实测、★ 不是推测 ★）★★：
#
#   ★ ① 批量口径 `git log --name-only -z` **看不见 merge 提交改的文件**
#     （★ merge 默认不输出 `--name-only` ★）⇒ ★ **它的「首次命中」可能是【更早】的那笔**
#   ★ ⇒ ★ 实测台账里有 **20 份文档**、★ 批量口径给的是**更早**的一笔
#     ⇒ ★ ★ ⇒ **那 20 行的 snapshot_sha 指向的树里、★ 该文件的内容 ≠ 当前内容** ★
#   ★ ⇒ ★ **门 `docs_snapshot_freshness_gate_test.go` 会红**（★ 它判的是「内容一致」 ★）
#   ★ ⇒ ★ ⇒ **本生成器必须自己把这一段补上**（★ 否则每轮都要手工救火 ★）
#
#   ★ ② 符号链接：★ **git 的树里存的是【链接目标文本】**、★ 而 `git hash-object`
#     **会跟随链接**算目标文件的内容 ⇒ ★ ⇒ **核验时必须按 git 的口径算** ★
#
# ★ **这一段的口径（★ 与门 `docs_snapshot_freshness_gate_test.go` 同款 ★）★★：
#
#   ★ 「登记的 sha 所在树里、★ 该文件的 blob」必须等于「当前工作树里、★ 该文件的 blob」
#   ★ ⇒ ★ 不匹配时 ⇒ ★ **回退到逐文件权威口径** `git log -1 -- <path>`（★ 含 merge ★）
#   ★ ⇒ ★ 仍不匹配 ⇒ ★ **保留原值**（★ 让门红、★ 而不是悄悄放过 ★）
def blob_at(sha, rel):
    """该 sha 所在树里、该路径的 blob（★ 空串 ＝ 没有该路径 ★）。"""
    if not sha:
        return ''
    p = subprocess.run(
        ['git', 'cat-file', '--batch-check'], cwd=REPO, capture_output=True,
        text=True, input='%s:%s\n' % (sha, rel))
    f = p.stdout.split()
    if len(f) >= 3 and f[1] == 'blob':
        return f[0]
    return ''


def worktree_blob(rel):
    """当前工作树里该文件的 blob（★ 按 git 的口径：★ 符号链接算链接目标文本 ★）。"""
    p = os.path.join(REPO, rel)
    try:
        if os.path.islink(p):
            data = os.readlink(p).encode('utf-8')
        else:
            with open(p, 'rb') as fh:
                data = fh.read()
    except OSError:
        return ''
    h = hashlib.sha1()
    h.update(b'blob %d\x00' % len(data))
    h.update(data)
    return h.hexdigest()


def content_verified_sha(rel, sha):
    """核验 sha 的内容口径；★ 不匹配则回退到逐文件权威口径 ★。"""
    if not sha:
        return sha, ''
    want = worktree_blob(rel)
    if not want:
        return sha, ''
    if blob_at(sha, rel) == want:
        return sha, ''
    # ★ 回退：★ 逐文件权威口径（含 merge）★
    alt = last_change_sha(rel)
    if alt and blob_at(alt, rel) == want:
        return alt, 'bulk-missed-merge'
    return sha, 'unresolved'


def build():
    files = docs_with_refs()
    bulk = bulk_last_change(files)
    print(f'★ 批量口径命中 {len(bulk)} 个文件', file=sys.stderr)
    rows = []
    slow = 0
    repaired = 0
    unresolved = 0
    for i, rel in enumerate(files):
        p = os.path.join(REPO, rel)
        with open(p, encoding='utf-8') as f:
            txt = f.read()
        refs = len(REF_RE.findall(txt))
        anchored = len(ANCHOR_RE.findall(txt))
        # ★ ★★ **两段口径（★ 与 L253 轮一致、★ 本轮实测钉死 ★）★★
        #   ★ ① **批量优先**（★ 全历史一次扫、★ 首次出现即答案 ★）：★ 含 merge 提交 ★
        #   ★ ② 批量**没命中**时（★ merge 引入的、★ 或路径特殊的 ★）⇒ ★ **逐文件补齐**
        #     ⇒ ★ 补齐口径用 `--no-merges`（★ 排除 merge ★）
        #   ★ ⇒ ★ ★ 这就是 L253 轮台账头注释里写的那条：★
        #     「对没命中的**逐文件权威查询**补齐」 ★★
        sha = bulk.get(rel, '')
        if not sha:
            slow += 1
            sha = last_change_sha(rel)
        rows.append((rel, sha, sha_date(sha) if sha else '', refs, anchored))
        if (i + 1) % 400 == 0:
            print(f'  ★ 进度 {i+1}/{len(files)}', file=sys.stderr)
    print(f'★ 逐文件补齐 {slow} 个', file=sys.stderr)
    # ★ ★★ **L418 轮新增：★ 内容核验 ＋ 逐文件权威回退 ★** ★★
    rows = verify_content(rows)
    print(f'★ 内容核验：★ 回退到逐文件权威口径 {REPAIRED[0]} 个、★ 仍不匹配 {UNRESOLVED[0]} 个',
          file=sys.stderr)
    return rows


# REPAIRED／UNRESOLVED ＝ 核验过程的计数（★ 供 build 打印 ★）。
REPAIRED = [0]
UNRESOLVED = [0]


def verify_content(rows):
    """内容核验：★ 登记的树里该文件的 blob 必须等于当前内容 ★。

    ★ **批量核验（★ 一次进程问完全部 ★）**：★ `git cat-file --batch-check` ★
    ★ **只对不匹配的行做逐文件权威回退**（★ 实测 1,856 行里只有 20 行需要 ★）★
    """
    if not rows:
        return rows
    pairs = [(r[1], r[0]) for r in rows if r[1]]
    tree = {}
    if pairs:
        inp = ''.join('%s:%s\n' % (sha, rel) for sha, rel in pairs)
        pr = subprocess.run(
            ['git', 'cat-file', '--batch-check'], cwd=REPO, capture_output=True,
            text=True, input=inp)
        lines = pr.stdout.rstrip('\n').split('\n')
        for i, line in enumerate(lines):
            if i >= len(pairs):
                break
            f = line.split()
            if len(f) >= 3 and f[1] == 'blob':
                tree[pairs[i][1]] = f[0]
    out = []
    for rel, sha, date, refs, anchored in rows:
        want = worktree_blob(rel)
        got = tree.get(rel, '')
        if not sha or not want or got == want:
            out.append((rel, sha, date, refs, anchored))
            continue
        alt = last_change_sha(rel)
        if alt and blob_at(alt, rel) == want:
            REPAIRED[0] += 1
            out.append((rel, alt, sha_date(alt), refs, anchored))
            continue
        UNRESOLVED[0] += 1
        out.append((rel, sha, date, refs, anchored))
    return out


def load_existing_notes(path):
    # ★ 读既有台账里的 note 列（★ 按文件路径索引 ★）。
    #
    # ★★ 为什么需要它（★ 2026-12-15 L432 轮实测到的缺陷 ★★）★★
    #
    # ★ `render()` 只在「sha 不可寻址」时写 note、★ **其余情形一律写空** ⇒ ⇒
    # ★ **每轮重钉登记册 ⇒ 人工写的 note 会被静默抹掉** ★
    # ★ ⇒ 实测三轮都观察到同一条并行车道行的 note 消失、★ 每轮都要手工补回 ⇒
    # ★ ⇒ **这是「重钉 ⇒ 丢信息」的静默副作用、★ 不是操作失误** ⇒
    # ★ ⇒ **修法：★ 生成时把既有 note 带过来 ★**（★ 既有为空则仍为空 ★）
    #
    # ★ 只对「既有台账里 note 非空」的行生效；★ 新增行仍是空 ★。
    notes = {}
    if not path or not os.path.exists(path):
        return notes
    with open(path, encoding='utf-8') as f:
        for line in f:
            line = line.rstrip('\n')
            if not line.strip() or line.startswith('#') or line.startswith('file\t'):
                continue
            parts = line.split('\t')
            if len(parts) >= 6:
                note = '\t'.join(parts[5:]).strip()
                if note:
                    notes[parts[0]] = note
    return notes


def render(rows, existing_notes=None):
    existing_notes = existing_notes or {}
    out = ['file\tsnapshot_sha\tsnapshot_date\trefs\tanchored_refs\tnote']
    for rel, sha, date, refs, anchored in rows:
        note = ''
        if not sha:
            note = '★ 最后修改提交不可寻址（★ 需人工核 ★）'
        else:
            # ★ 沿用既有台账里人工写过的 note（★ 避免每轮重钉都把它抹掉 ★）。
            note = existing_notes.get(rel, '')
        out.append(f'{rel}\t{sha}\t{date}\t{refs}\t{anchored}\t{note}')
    return '\n'.join(out) + '\n'


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--out', help='★ 落盘路径 ★')
    ap.add_argument('--check', help='★ 与既有台账对拍（★ 逐条 ★） ★')
    args = ap.parse_args()

    rows = build()
    # ★ 生成前先读既有台账的 note（★ 沿用人工写过的说明、★ 避免重钉把它抹掉 ★）。
    existing_notes = load_existing_notes(args.out or args.check)
    text = render(rows, existing_notes)

    if args.check:
        cur = open(args.check, encoding='utf-8').read().split('\n')
        cur = [l for l in cur if l.strip() and not l.startswith('#')]
        # ★★★ 2026-12-16（★ 12h 审计轮修 ★★）：★★ **表头必须从两侧同时剔除** ★★
        #   旧写法：`cur` 侧**保留**表头行（★ 表头不以 '#' 开头 ★）⇒ 而 `new` 侧
        #   用 `[1:]` **剔掉了**表头 ⇒ ⇒ **两侧口径不对称** ⇒ ⇒ 差集 `only_cur`
        #   **恒含表头那一行** ⇒ ⇒ ★ **`--check` 恒返回 1（恒红）** ★ ⇒ ⇒
        #   仓内所有「`--check` 实测绿」的读数其实是「**仍不匹配 0 个**为真、
        #   **但退出码是 1**」被读成了绿（★ 例如 6bbf275fce 的提交说明 ★）。
        #   ⇒ 本轮把表头从 `cur` 侧也剔除 ⇒ ⇒ 两侧口径对齐 ⇒ ⇒ 退出码**重新有意义**。
        #   （★ 表头行 = `file\tsnapshot_sha\t…` ★ ⇒ 按「首列是不是 file」判定 ★）
        header = 'file\tsnapshot_sha'
        cur = [l for l in cur if not l.startswith(header)]
        new = [l for l in text.split('\n') if l.strip()][1:]
        cs = set(cur)
        ns = set(new)
        print(f'★ 既有台账 {len(cs)} 行 ／ 实测 {len(ns)} 行')
        only_cur = sorted(cs - ns)
        only_new = sorted(ns - cs)
        print(f'★ 仅既有台账有 {len(only_cur)} 行 ／ 仅实测有 {len(only_new)} 行')
        for l in only_cur[:10]:
            print('   仅台账：', l)
        for l in only_new[:10]:
            print('   仅实测：', l)
        return 0 if not only_cur and not only_new else 1

    if args.out:
        with open(args.out, 'w', encoding='utf-8') as f:
            f.write(text)
        print(f'★ 已写 {args.out}（★ {len(rows)} 行 ★）', file=sys.stderr)
    else:
        sys.stdout.write(text)
    return 0


if __name__ == '__main__':
    sys.exit(main())
