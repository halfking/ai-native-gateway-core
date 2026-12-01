#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""docs_snapshot_line_probe.py —— docs 快照树上的行号真错探针（L254 轮落仓）。

★★ ★★ 三条实现坑（★ 本轮逐条踩过、★ 写在这里免得下一个人再踩 ★★）★★
  ① `git cat-file --batch-check` 的输出第一列是 **blob SHA**（★ 不是输入原文 ★）
     ⇒ ★ **不能靠回显输入来配对**（★ 只有 missing 时才回显 ★）★★
  ② **流式管道的写入竞态**：★ 一边写请求、★ 一边按序读响应 ⇒ ★ 读端不知道
     请求是否已全部发出 ⇒ ★ 读到响应数不足 ⇒ ★ **后面所有 pair 的结果全是垃圾**
     ⇒ ★ 表现为「大批假越界」 ★★ ⇒ ★ **正解**：★ `bytes.NewReader` ＋ `Output()` ★★
  ③ `--batch` 的输出是「header ＋ 原样 body（size 字节）＋ **额外一个换行**」
     ⇒ ★ body 末尾**自带**换行与**不带**换行**长得不一样** ⇒ ★ 解析必须**无条件**
     在 body 之后多消费一个字节 ★★

★ 本探针用 `git cat-file --batch-check`（★ 判存在 ★）＋ `git cat-file --batch`
  （★ 取行数、★ **一次性喂全部、读全量** ★）⇒ ★ **零竞态** ★
  （★ L254 轮那版用 `ls-tree` ⇒ ★ 全量约 **10 分钟** ★；★ 换成 batch-check ⇒ ★ 全量约 **26 秒** ★
   ★ ⇒ ★ **快 23 倍** ⇒ ★ 这就是「它能进 CI 快门预算」的**前置** ★）


目标：在 **docs 每份文件的快照树**（= 它最后一次被改的那笔提交）上，
      实测每一处行号引用「能不能定位到当时的文件」＋「行号有没有越界」。

★ 关键洞察（★ 省掉了最贵的一步 ★）★★
  ledger 里的 snapshot_sha ＝ 该文件**最后一次被改**的提交
  ⇒ ⇒ ★ **当前工作树里该文件的内容 == 快照内容** ⇒ ★ **不需要 git show 那份 md** ★
  ⇒ ⇒ ★ 只需要在**被引用文件**那侧回到快照树 ★
"""

import os
import re
import subprocess
import sys
from collections import defaultdict

REF_RE = re.compile(
    r'([A-Za-z0-9_./\-]+\.(?:go|sql|ts|tsx|js|mjs|sh|yml|yaml|md|py|toml|json)):(\d+)(?:-(\d+))?')
ANCHOR_RE = re.compile(
    r'([A-Za-z0-9_./\-]+\.(?:go|sql|ts|tsx|js|mjs|sh|yml|yaml|md|py|toml|json)):(\d+)(?:-(\d+))?#([A-Za-z0-9_\-]+)')
REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))  # ★ 仓根 ★


def git(*args, **kw):
    return subprocess.run(['git'] + list(args), cwd=REPO, capture_output=True, text=True, **kw)


def load_ledger():
    rows = []
    with open(f'{REPO}/scripts/ursmcheck/docs_snapshot_ledger.tsv', encoding='utf-8') as f:
        next(f)
        for line in f:
            if not line.strip():
                continue
            p = line.rstrip('\n').split('\t')
            rows.append({'file': p[0], 'sha': p[1], 'date': p[2], 'refs': int(p[3]), 'anchored': int(p[4])})
    return rows


def candidate_paths(doc, raw):
    """一个引用在仓里的候选路径（★ 按可判定顺序 ★）。"""
    out = []
    r = raw.lstrip('./')
    if r.startswith('docs/'):
        out.append(r)
    else:
        out.append(r)                                   # 仓根相对
        out.append('docs/' + r)                        # docs 根相对
        d = doc.rsplit('/', 1)[0] if '/' in doc else ''
        if d:
            out.append(f'{d}/{r}')                      # 同目录相对
    seen, uniq = set(), []
    for p in out:
        if p and p not in seen:
            seen.add(p)
            uniq.append(p)
    return uniq


def main():
    limit = int(sys.argv[1]) if len(sys.argv) > 1 else 0
    rows = load_ledger()
    if limit:
        rows = rows[:limit]

    # ① 收集每个快照树需要的候选路径
    per_sha = defaultdict(set)
    docs_refs = []
    total_refs = 0
    for row in rows:
        try:
            with open(f"{REPO}/{row['file']}", encoding='utf-8') as f:
                txt = f.read()
        except FileNotFoundError:
            continue
        for m in REF_RE.finditer(txt):
            total_refs += 1
            line = int(m.group(2))
            end = int(m.group(3)) if m.group(3) else None
            cands = candidate_paths(row['file'], m.group(1))
            docs_refs.append({'doc': row['file'], 'sha': row['sha'], 'raw': m.group(1),
                              'line': line, 'end': end, 'cands': cands})
            for c in cands:
                per_sha[row['sha']].add(c)

    print(f"★ 文档 {len(rows)} 份 ／ 引用 {total_refs} 处 ／ 唯一快照树 {len(per_sha)} 棵", file=sys.stderr)

    # ② 判存在：`git cat-file --batch-check`（★ 只认 **blob** ★）
    #
    # ★ ★★ 为什么不用 `git ls-tree`（★ L254 轮那版 ★）★★
    #   `ls-tree` 要**每棵树跑一次**（★ 1,050 棵 ⇒ ★ 全量约 10 分钟 ★）
    #   ⇒ ★ 换成 `batch-check` 一次批量问完 ⇒ ★ **全量约 26 秒（★ 快 23 倍 ★）** ★★
    # ★ ⇒ ★ 这就是「它能进 CI 快门预算」的**前置**（★ 而 Go 侧的门化是下一步 ★）★★
    #
    # ★ ⚠️ **两条硬约束**（★ 踩过、★ 写死在这里 ★）★★
    #   ① **只认 `blob`**：★ 目录路径在 batch-check 里回的是 **tree** ★
    #      ⇒ ★ 若把 tree 当「文件存在」⇒ ★ 候选路径命中目录后就**不再试后面的候选** ★
    #      ⇒ ★ 目录的 size（★ 字节数 ★）被当成行数 ⇒ ★ **大批假越界** ★★
    #   ② **只向 `--batch` 问【已判存在】的 pair**：★ git 对**不存在的路径**
    #      在 `--batch` 下的输出**不可预期** ⇒ ★ 混进去会让**后面所有 pair 错位** ★★
    blob_of = {}      # (sha, path) -> blob sha
    all_pairs = sorted({(sha, p) for sha, ps in per_sha.items() for p in ps})
    for i in range(0, len(all_pairs), 2000):
        chunk = all_pairs[i:i + 2000]
        payload = ''.join(f'{sha}:{path}\n' for sha, path in chunk).encode()
        r = subprocess.run(['git', 'cat-file', '--batch-check'], cwd=REPO,
                           input=payload, capture_output=True)
        for (sha, path), line in zip(chunk, r.stdout.decode('utf-8', 'replace').split('\n')):
            f = line.split()
            if len(f) >= 3 and f[1] == 'blob':     # ★ 只认 blob、★ 目录（tree）不算 ★
                blob_of[(sha, path)] = f[0]
        if (i // 2000) % 5 == 0:
            print(f"  ★ batch-check 进度 {i}/{len(all_pairs)}", file=sys.stderr)

    # ③ 批量取 blob 内容算行数（★ 分批 communicate：★ 一次性写满管道会死锁 ★）
    need = sorted({(d['sha'], c) for d in docs_refs for c in d['cands']
                   if (d['sha'], c) in blob_of})
    linecount = {}
    BATCH = 200
    for bi in range(0, len(need), BATCH):
        chunk = need[bi:bi + BATCH]
        payload = ''.join(f'{sha}:{path}\n' for sha, path in chunk).encode()
        r = subprocess.run(['git', 'cat-file', '--batch'], cwd=REPO, input=payload,
                           capture_output=True)
        out = r.stdout
        pos = 0
        for (sha, path) in chunk:
            nl = out.find(b'\n', pos)
            if nl < 0:
                break
            header = out[pos:nl].decode('utf-8', 'replace')
            pos = nl + 1
            parts = header.split()
            if len(parts) < 3:
                continue
            size = int(parts[2])
            body = out[pos:pos + size]
            pos += size + 1
            linecount[(sha, path)] = body.count(b'\n') + (0 if body.endswith(b'\n') else 1)
        if (bi // BATCH) % 20 == 0:
            print(f"  ★ cat-file 进度 {bi}/{len(need)}", file=sys.stderr)

    # ④ 判定
    stat = defaultdict(int)
    details = []
    for d in docs_refs:
        found = None
        for c in d['cands']:
            if (d['sha'], c) in linecount:
                found = c
                break
        if found is None:
            # ★ 当前树里这些候选路径存在吗？★ 存在 ⇒ 「引用了一个当时还不存在的文件」★★
            cur = any(os.path.exists(f'{REPO}/{c}') for c in d['cands'])
            if cur:
                stat['pre'] += 1
                details.append(('pre', d, None))
            else:
                stat['unresolvable'] += 1
                details.append(('unresolvable', d, None))
            continue
        stat['located'] += 1
        n = linecount[(d['sha'], found)]
        d['resolved'] = found
        d['file_lines'] = n
        if d['line'] > n:
            stat['oob_start'] += 1
            details.append(('oob_start', d, found))
        elif d['end'] is not None and d['end'] > n:
            stat['oob_end'] += 1
            details.append(('oob_end', d, found))
        else:
            stat['in_range'] += 1

    print(f"\n★ 引用总数        = {total_refs}")
    print(f"★ 可定位（快照树里找得到那个文件）= {stat['located']}")
    print(f"★ 引用超前于文件存在（★ 当前树有、★ 快照树当时没有 ★）= {stat['pre']}")
    print(f"★ 路径不可解析（★ 当前树也没有 ★）= {stat['unresolvable']}")
    print(f"★ 行号在范围内    = {stat['in_range']}")
    print(f"★ 起点越界        = {stat['oob_start']}")
    print(f"★ 终点越界        = {stat['oob_end']}")
    out_path = sys.argv[2] if len(sys.argv) > 2 else '/tmp/l254/probe_details.tsv'
    with open(out_path, 'w', encoding='utf-8') as f:
        f.write('kind\tdoc\tsha\traw\tresolved\tline\tend\tfile_lines\n')
        for kind, d, found in details:
            if kind != 'in_range':
                f.write(f"{kind}\t{d['doc']}\t{d['sha']}\t{d['raw']}\t{found or ''}\t{d['line']}\t{d['end'] or ''}\t{d.get('file_lines','')}\n")
    print("★ 明细已写 " + out_path)


if __name__ == '__main__':
    main()
