#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""archive_block.py —— 台账块归档工具（★ L253 轮落仓 ★）。

★ 为什么要有这个工具（★ 落笔前的实测取证 ★）★★

本仓的台账（`AGENTS.md`）会随轮次增长，★ 超过 `TestAgentsMdSizeRatchet` 的
524,288 字节上限时，★ 按仓内既有惯例把**最旧一块**的正文逐字搬进
`AGENTS-archive-20261031.md`、★ 主档原位留一行【归档指针】★。

而本轮在核「归档档里的块到底完不完整」时实测到：★★
  ★ 归档工具（★ 一直是各轮临时写在 /tmp 下的 ★）用「**空行**」当块尾 ★
  ⇒ ⇒ ★ 块内那个空行之后的**尾部小节**（★ 典型形态：①–⑦ ＋ 空行 ＋ ⑧⑨ ★）
  ★ **被切成两块** ★ ⇒ ⇒ ★ 搬进归档档的只有前半截 ★
  ⇒ ⇒ ★ 后半截（★ ⑧⑨ ★）漂在主档的指针区附近 ⇒ ⇒ ★ 后续归档再把它当噪声清掉
  ⇒ ⇒ ★ **永久丢失** ★★
  ⇒ ⇒ ★ 而「指针行声称的行数」与「归档档里实测的行数」**两边都自洽**
  ⇒ ⇒ ★ **任何基于行数的判据都抓不到它** ★★

★ 铁证（★ 本轮逐条回读 git 历史得到 ★）★★
  ★ L222 块在 `a1587553b6` 的主档里是 **11 行**（★ 段头 ＋ ①–⑦ ＋ 空行 ＋ ⑧⑨ ★）
  ★ 而归档档里只剩 **8 行**（★ 段头 ＋ ①–⑦ ★）⇒ ⇒ ★ **⑧⑨ 两段被归档动作吃掉** ★★

★★ 所以这个工具的核心义务只有一条：★★
  ★★ **块边界必须按「下一个块段头／归档批次段头／【归档指针】行」判定，★★
      而不是按「空行」判定；★★
      并且搬运时**逐字搬运整块**（★ 含块内空行与尾部小节 ★）。★★ ★★

★ 计数口径（★ 写死、★ 免得各轮各算各的 ★）★★
  ★ 块正文 ＝ 从块段头行起，★ 到**下一个**块段头（`> ★★★★ **★ L…`）／
    归档批次段头（`# 追加：`）／【归档指针】行（`> 【归档指针】`）**之前一行**为止的行数
    （★ **含块内空行** ★）；
  ★ 块在档末时算到文件末尾（★ 不计文件末尾换行产生的空串 ★）；
  ★ 块尾的**空行**是分隔符、★ 不是正文 ⇒ 不计 ★。
  ★ ★ 与 `scripts/ursmcheck/agents_md_archive_pointer_test.go` 的抽取器**同一口径** ★
  ★ ★（★ 两份独立实现 ⇒ 门能抓住任一份算错 ★）★★

★ 用法 ★★
    python3 scripts/tools/archive_block.py blocks <file>
        列出该文件里的所有块（★ 号、★ 起止行、★ 正文行数、★ sha256 ★）

    python3 scripts/tools/archive_block.py extract <file> <Lxxx>
        打印某块的正文（★ 逐字、★ 行末不加工 ★）

    python3 scripts/tools/archive_block.py manifest <archive-file>
        输出块真源清单（★ TSV：块号／正文行数／sha256 ★）

    python3 scripts/tools/archive_block.py archive <main> <archive> <Lxxx> <批次标题> <日期>
        把主档里 <Lxxx> 块逐字搬进归档档、★ 主档原位留【归档指针】行 ★

    python3 scripts/tools/archive_block.py selftest
        自测（★ 含「块内有空行 ＋ 尾部小节」这个**本轮真缺陷的复现样例** ★）
"""

import argparse
import fcntl
import hashlib
import os
import re
import stat
import subprocess
import sys
import tempfile

BLOCK_HEAD_RE = re.compile(r'^> ★★★★ \*\*★ (L\d+)（')
BATCH_HEAD_RE = re.compile(r'^# 追加：')
POINTER_ROW_RE = re.compile(r'^> 【归档指针】')

# ★ ★★ **★ 宽松段头正则（★ L258 轮：★ 独立复审判出的第 2 条缺陷 ★）★★
# ★ 仓内归档档里**实际有三种**段头写法（★ 实测 ★）：
# ★   ① `> ★★★★ **★ L72（`  （162 份、★ 标准形态 ★）
# ★   ② `> ★ **L21（`       （2 份、★ 另一种形态 ★）
# ★   ③ `> ★★★ **★ L201（`  （1 份、★ 3 星变体 ★）
# ★ 而**严格正则只认 ①** ⇒ ★ ⇒ ②③ 那 **3 份块**对工具**完全不可见** ★
# ★ ⇒ ★ 而 Go 侧门的正则（★ `agents_md_archive_block_test.go:72` ★）**与本处严格正则同形** ★
# ★ ⇒ ★ ⇒ 「这 3 份块既不在真源清单、★ 也不被任何门判」★ ⇒ ★ **登记为待裁决、★ 不代改** ★
# ★ ⇒ ★ 而**护栏①（跨车道查重）必须看得见它们** ⇒ ★ 否则它拦不住「上游已归档 L201」这种撞车 ★
# ★ ⇒ ★ ⇒ ★ 故：★ **检测**用宽松口径、★ **计块边界**仍用严格口径（★ 与门同源 ★）★★
LOOSE_BLOCK_HEAD_RE = re.compile(r'^> ★+\s*\**\s*(?:★\s*)?(L\d+)（')

# ★ ★★ **★ 第三档段头正则（★ L287 轮：★ 「段头形态归属」轮 ★）★★
# ★ ★★ **★ 为什么要有第三档（★ 实测出来的、★ 不是设计出来的 ★）★★
# ★ 上面那个宽松口径有个**致命缺陷**：★ 它把「**正文里一行散文**」也当成块段头 ★
# ★   （★ 判据是「行首有 ★ ＋ 后面跟着 `L\d+（`」★ ⇒ ★ 而散文行**恰好长这样** ★）
# ★ ★★ **★ 本轮实测到的真缺陷（四条危害里最硬的一条）★★**：
# ★   ★ 宽松口径命中一行散文 ⇒ ★ 那行成为「块边界」⇒ ★ ★ **归档把一个块劈成两半** ★
# ★   ★ ⇒ ★ 前半截进归档档、★ 后半截留在主档 ⇒ ★ 而护栏**全绿**（★ 两边拿【同一个被截断的 body】去比 ★）★
# ★   ★ ⇒ ★ **数据静默分裂**、★ 且没有任何门能看见 ★★
# ★ ★★ **★ 第三档的判据（★ 实测：★ 212 处宽松命中里**零误差** ★）★★**：
# ★   ★ 「**≥3 颗星** ＋ `**` 加粗 ＋ `L\d+（`」★ ⇒ ★
# ★   ★ · 真块段头（★ 2 星形态 `> ★★★★ **L280（` ／ 3 星形态 `> ★★★ **★ L201（` ★）**全部命中** ★
# ★   ★ · 散文行（★ `> ★ **L21（待 owner 拍板）：…` ★）**全部不命中** ★
# ★ ★★ **★ 为什么用「星数」而不是「括号里有日期」★★**：
# ★   ★ 两个判据在**当前 212 处**上**完全一致**（★ 实测交叉表零分歧 ★）⇒ ★ 但
# ★   ★ 「括号里有日期」是**内容**判据 ⇒ ★ 上游哪天把段头写成「L300（某轮，…）」（★ 无日期 ★）
# ★   ★ ⇒ ★ 那个真块就**不可见**了 ⇒ ★ ⇒ ★ **星数是结构判据、★ 更抗内容漂移** ★
# ★ ★★ **★ 口径分工（三档、★ 各司其职 ★）★★**：
# ★   ★ **严格档**（`BLOCK_HEAD_RE`）⇒ ★ **计块边界**（★ 与 Go 侧门**同源** ★）⇒ ★ **一字不动** ★
# ★   ★ **第三档**（`CANONICAL_BLOCK_HEAD_RE`）⇒ ★ **判「这是不是一块」**（★ 检测／查重／不丢块／豁免口 ★）
# ★   ★ **宽松档**（`LOOSE_BLOCK_HEAD_RE`）⇒ ★ **只做诊断超集**（★ `forms` 普查子命令用 ★）
# ★     ⇒ ★ 它**不再参与任何判据**（★ 否则散文误认 ⇒ ★ 数据分裂 ★）★★
CANONICAL_BLOCK_HEAD_RE = re.compile(r'^> ★{3,} \*\*★?\s*(L\d+)（')

# ★ ★★ **★ 归档声明册（★ L300 轮新增 ★）★★ ★★
#
# ★ ★★ **为什么需要它（★ 跨车道查重的【时间窗缺口】 ★）★★：
#
#	★ 护栏①（★ 跨车道查重 ★）查的是 **`origin/main` 的归档档** ⇒ ★ 它只看得见
#	  【**已经落地**】的那份 ⇒ ⇒ **两车道从同一基线并行、★ 谁都还没落笔时**
#	  ⇒ ⇒ **双方都查不到对方** ⇒ ⇒ **双双通过** ⇒ ⇒ **撞车只在【合并时】暴露** ★★
# ⇒ ⇒ ★★ **⇒ 而【声明】把查重从【时间窗】变成【先后】★★**：
#	  ★ 车道 A 先把「我要归档 L277」写成一份**入库的声明**并推上去 ⇒ ★
#	  ★ 车道 B 归档前**先 fetch＋ 看声明册** ⇒ ★ **看得见 A 的声明** ⇒ ★ ⇒ **让路** ★★
# ⇒ ⇒ ★★ **⇒ 所以声明必须是【仓内的、纳入版本控制的】★** ⇒ ★ 否则它自己也要靠 push 传播、
#	  ★ 而【推了但还没合并】的窗口照样存在 ★★
#
# ★ 声明册的列（★ 5 列、★ TAB 分隔 ★）：
#	★ `block`（★ 要归档的块号 ★）／ `lane`（★ 声明方标识 ★）／ `declared_at`（★ ISO 时间 ★）
#	★ `base`（★ 声明时的 `origin/main` SHA、★ 用于判【声明是否已过期】 ★）／ `note`（★ 理由 ★）
DECLARE_LEDGER_REL = 'scripts/ursmcheck/archive_declare_ledger.tsv'

# ★ 声明行正则（★ 严格形态 ★）：★ `L277	lane	2026-12-02T17:00:00	sha	理由 ★`
DECLARE_ROW_RE = re.compile(
    r'^(L\d+)\t([^\t]+)\t([^\t]+)\t([^\t]+)\t([^\t]*)$')


def read_text(path):
    """读文本（★ 非法 UTF-8 字节用 `surrogateescape` 保留、★ 往返**逐字一致** ★）。

    ★ ★★ **为什么要它（★ 本轮真踩到 ★）★★：
    ★ 默认的 `errors='strict'` ⇒ ★ 档里**一个**非法字节 ⇒ ★ 整个读操作抛异常 ★
    ★ ⇒ ★ 而**抛异常的那一步之后**、★ 若代码已经 `open(path, 'w')` ⇒ ★ **原文件已被截断** ★
    ★ ⇒ ★ 本轮就因此把 **6MB 的归档档清成了 0 字节** ⇒ ⇒ ★ 所以「读」也必须**不抛** ★★
    ★ ★★ **★ 追加：★ `newline=''`（★ 逐字搬运的前提 ★）★★：
    ★ 默认的通用换行（★ `newline=None` ★）会把**读**到的 CRLF **改成 LF** ⇒ ★ ⇒ 写回去时
    ★ ⇒ 文件的换行**被悄悄改掉** ⇒ ★ ⇒ 「逐字搬运」的承诺**破掉** ⇒ ★ ⇒ 故：★ 读也**不翻译** ★★
    """
    with open(path, encoding='utf-8', errors='surrogateescape', newline='') as f:
        return f.read()


def write_text_atomic(path, text):
    """原子写（★ 先写临时文件、★ **成功之后**才替换目标 ★）。

    ★ ★★ **为什么必须原子（★ 本轮真踩到 ★）★★：
    ★ 直接 `open(path, 'w')` ⇒ ★ **先把目标截断**、★ 再写 ⇒ ★ 写失败（★ 例：★
    ★   遇到一个编不出去的字符 ★）⇒ ★ **原文件已经没了** ★★
    ★ ⇒ ★ 本轮真的把 **6MB 的归档档清成 0 字节** ⇒ ⇒ ★ 所以这条是**数据丢失防线** ★★
    ★ ⇒ ★ 代价只有「同目录多一个临时文件」⇒ ★ 换「失败时原文件毫发无损」 ★★ ★★
    ★ ★★ **★ 本轮补的三条（★ 都是「并发／逐字」层面的 ★）★★：
    ★ ① **临时文件名必须唯一**（★ `tempfile.mkstemp` ★）⇒ ★ ⇒ 两个写者**不会共用**一个临时文件 ★
    ★    （★ 原实现用固定的 `<path>.tmp` ⇒ ★ ⇒ 一个进程 `os.replace` 把它挪走之后、★ 另一个进程
    ★      的 `os.replace` 就报「No such file or directory」★ ⇒ ★ ⇒ **那条车道白干** ★）★★
    ★ ② **权限位必须原样保留**（★ `chmod` ★）⇒ ★ ⇒ `mkstemp` 造的是 0600 ⇒ ★ ⇒ 不 chmod 的话
    ★    目标文件的权限**被悄悄改掉**（★ 实测 0664 → 0600 ★）★★
    ★ ③ **换行必须逐字保留**（★ `newline=''` ★）⇒ ★ ⇒ 默认的通用换行会把 CRLF **改成 LF** ★★
    """
    d = os.path.dirname(os.path.abspath(path))
    fd, tmp = tempfile.mkstemp(dir=d, prefix=os.path.basename(path) + '.', suffix='.tmp')
    try:
        with os.fdopen(fd, 'w', encoding='utf-8', errors='surrogateescape', newline='') as f:
            f.write(text)
        # ★ 权限位：★ 目标存在 ⇒ ★ **原样保留**；★ 不存在 ⇒ ★ 按「新建文件」的默认口径 ★
        try:
            mode = stat.S_IMODE(os.stat(path).st_mode)
        except OSError:
            umask = os.umask(0)
            os.umask(umask)
            mode = 0o666 & ~umask
        os.chmod(tmp, mode)
        os.replace(tmp, path)
    except BaseException:
        # ★ ★★ **★ 失败时**清掉临时文件**（★ L258 轮：★ 独立复审抓到的残留 ★）★★：
        # ★ 否则一次写失败 ⇒ ★ 工作树里留下一个 `AGENTS.md.tmp` ⇒ ★
        # ★ ⇒ ★ 而它会被「冲突标记门」之类的扫到、★ 也会污染提交 ★★
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise


def acquire_archive_lock(archive_path):
    """拿归档档的**排他互斥锁**（★ 返回 fd ★）。

    ★ ★★ **★ 为什么必须互斥（★ 本轮真撞到 ★）★★：
    ★ 归档是「读主档 → 读归档档 → 算 → 写归档档 → 写主档」的**读改写** ⇒ ★
    ★ ⇒ 两个进程**各搬一块**时**必然交错** ⇒ ★ ⇒ 后写的那个把先写的**整份覆盖** ★
    ★ ⇒ ★ 而主档那边**同时**被两个进程各改一次 ⇒ ★ ⇒ 【归档指针】行与正文**对不上** ★
    ★ ⇒ ★ ⇒ 「指针行说已归档、★ 而正文**哪儿都没有**」★★（★ 这就是丢块 ★）★★
    ★ ⇒ ★ ⇒ 故：★ 用**排他 advisory 锁**（★ `fcntl.flock` ★）把整个
    ★ 「读 → 校验 → 写 → 回滚」临界区**串行化** ★★ ★★
    ★ ★★ **★ 锁文件放在归档档旁边（★ `<archive>.lock` ★）★★：
    ★ 锁必须**双方都认**同一个文件 ⇒ ★ ⇒ 放同目录最省心（★ 同一文件系统、★ 路径唯一 ★）
    ★ ⇒ ★ 而**不能删**（★ 删了就会出现「两个进程各锁一个 inode」的经典漏洞 ★）★★
    """
    lock_path = os.path.abspath(archive_path) + '.lock'
    fd = os.open(lock_path, os.O_CREAT | os.O_RDWR, 0o644)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX)
    except BaseException:
        os.close(fd)
        raise
    return fd


def release_archive_lock(fd):
    """释放归档档的互斥锁（★ 异常路径也必须走到 ★）。"""
    try:
        fcntl.flock(fd, fcntl.LOCK_UN)
    finally:
        os.close(fd)


def split_lines(text):
    """按行切开（★ 保留末尾换行产生的空串、★ 与 Go 侧 strings.Split 同构 ★）。"""
    return text.split('\n')


def block_span(lines, tag, head_re=BLOCK_HEAD_RE):
    """返回 (起止 0-based 区间, 正文行数)。（★ 找不到或段头不唯一 ⇒ (None, 0) ★）

    ★ ★★ **★ 为什么参数化正则（★ L258 轮 ★）★★：
    ★ **计块边界**必须与 Go 侧门**同口径**（★ 严格形态 ★）⇒ ★ 默认 `BLOCK_HEAD_RE` ★
    ★ 而**检测「这一块在不在」**要看得见**非标准写法** ⇒ ★ 传 `CANONICAL_BLOCK_HEAD_RE`（★ L287 轮 ★）
    ★ ⇒ ★ **一份实现、多种口径**（★ 不造第二份 ★）★★
    ★ ★★ **★ L287 轮：★ 这里原本传的是宽松口径 ★★★
    ★ ⇒ ★ 而宽松口径**连散文都算段头** ⇒ ★ ⇒ ★ 用它算后继边界 ⇒ ★ ⇒
    ★ ⇒ ★ **归档把一个块劈成两半**（★ 实测：★ 前半截进归档档、★ 后半截留在主档 ★）
    ★ ⇒ ★ ⇒ ★ 而护栏**全绿** ⇒ ★ ⇒ ★ **数据静默分裂** ⇒ ★ ⇒ ★ 故改成第三档 ★★
    """
    idx = -1
    for i, l in enumerate(lines):
        m = head_re.match(l)
        if m and m.group(1) == tag:
            if idx >= 0:
                return None, 0  # ★ 段头不唯一 ⇒ 交给门判红 ★
            idx = i
    if idx < 0:
        return None, 0
    end = len(lines)
    for j in range(idx + 1, len(lines)):
        if (head_re.match(lines[j]) or BATCH_HEAD_RE.match(lines[j])
                or POINTER_ROW_RE.match(lines[j])):
            end = j
            break
    if end == len(lines) and end > 0 and lines[end - 1] == '':
        end -= 1  # ★ 文件末尾换行切出的空串、★ 不是一行正文 ★
    while end > idx + 1 and lines[end - 1].strip() == '':
        end -= 1  # ★ 块尾空行是分隔符、★ 不是正文 ★
    return (idx, end), end - idx


def block_body(lines, span):
    """取块正文（★ 逐字、★ 不做任何加工 ★）。"""
    s, e = span
    return lines[s:e]


def body_sha256(lines, span):
    """块正文的 sha256（★ 口径：正文行逐行 '\n' 连接、★ 末尾补一个 '\n' ★）。

    ★ ★★ **★ 追加：★ 编码必须带 `surrogateescape`（★ 本轮修 ★）★★：
    ★ `read_text` 用 `errors='surrogateescape'` 读 ⇒ ★ ⇒ 档里的非法字节在**内存里**是
    ★ U+DC80–U+DCFF 这些**代理字符** ⇒ ★ ⇒ 而默认的 `.encode('utf-8')` **编不出去**
    ★ ⇒ ★ ⇒ **抛 `UnicodeEncodeError`** ⇒ ★ ⇒ `blocks`／`manifest` 直接崩 ★
    ★ ⇒ ★ ⇒ 故：★ 编码也用 `surrogateescape` ⇒ ★ ⇒ 那些字节**原样编回去** ★★
    """
    body = block_body(lines, span)
    payload = ''.join(l + '\n' for l in body).encode('utf-8', 'surrogateescape')
    return hashlib.sha256(payload).hexdigest()


def list_blocks(path):
    lines = split_lines(read_text(path))
    out = []
    for i, l in enumerate(lines):
        m = BLOCK_HEAD_RE.match(l)
        if not m:
            continue
        tag = m.group(1)
        span, count = block_span(lines, tag)
        if span is None:
            out.append((tag, i + 1, i + 1, -1, 'DUPLICATE'))
            continue
        out.append((tag, span[0] + 1, span[1], count, body_sha256(lines, span)))
    return out


def block_tags(lines):
    """返回档里全部块段头的标签集合（★ 同一标签有两份也只算一份 ★）。

    ★ ★★ **★ 为什么用**第三档**口径（★ L287 轮 ★）★★：
    ★ 严格口径下、★ 归档档里 `> ★★★ **★ L201（` 那种写法的块**根本不被计入** ⇒ ★
    ★ ⇒ ★ 「不许丢块」的不变量就**覆盖不到它们** ⇒ ★ ⇒ ★ 用第三档 ★
    ★ ★★ **★ 而为什么**不用**更宽的宽松口径（★ 本轮实测的教训 ★）★★**：
    ★ 宽松口径会把「**正文里一行散文**」也当成段头 ⇒ ★ ⇒ 「不许丢块」的不变量
    ★ **保护了一个根本不存在的块**、★ 且那行散文会成为「块边界」⇒ ★ ⇒
    ★ ★ **归档把一个块劈成两半**（★ 实测：★ 前半截进归档档、★ 后半截留在主档 ★）
    ★ ⇒ ★ 而护栏**全绿**（★ 两边拿【同一个被截断的 body】去比 ★）⇒ ★ ⇒ **数据静默分裂** ★★
    ★ ⇒ ★ 所以第三档的口径是：**结构判据**（★ ≥3 颗星 ＋ `**` ＋ `L\d+（` ★）★★
    """
    out = set()
    for l in lines:
        m = CANONICAL_BLOCK_HEAD_RE.match(l)
        if m:
            out.add(m.group(1))
    return out


def canonical_head_count(lines, tag):
    """数「某标签的段头在档里出现几次」（★ 第三档口径、★ 含非标准写法 ★）。

    ★ ★★ **★ 为什么第三档要数「**恰好一份**」（★ L287 轮 ★）★★**：
    ★ 落位判据问的是「**这个标签的块**在归档档里**落到位了没有**」⇒ ★ ⇒ ★
    ★ 若宽松口径把一行散文也算进来 ⇒ ★ 份数变成 2 ⇒ ★ ⇒ ★ **假拒绝**（★ 真块已落位、★
    ★ 却被判成「没落位」★）⇒ ★ ⇒ ★ 而这正是本轮实测到的**数据分裂**的另一半 ★★
    """
    n = 0
    for l in lines:
        m = CANONICAL_BLOCK_HEAD_RE.match(l)
        if m and m.group(1) == tag:
            n += 1
    return n


def archived_body_is(lines, tag, body):
    """档里该块的正文是否与 `body` **逐字相同**（★ 落位判据 ★）。

    ★ ★★ **★ 为什么要有它（★ L258 轮：★ 独立复审判出的第 3 条缺陷 ★）★★：
    ★ 护栏②原先只看得见「**段头还在不在**」⇒ ★ ⇒ 下面两种丢法它**全放行** ★
    ★   ① **正文被截断**（★ L222 的尾部小节形态 ★）⇒ ★ 两边都少内容、★ 段头还在 ★
    ★   ② **整块没进档** ⇒ ★ 段头也不在 ⇒ ★ 护栏②原先**也不报**（★ 它只比标签集合 ★）★★
    ★ ⇒ ★ ⇒ ★ 故：★ 归档档里该块必须**恰好一份段头**、★ 且正文**逐字相同** ★★
    """
    span, _ = block_span(lines, tag)
    if span is None:
        return False
    return block_body(lines, span) == body


def lost_blocks(old_lines, new_lines, allowed=()):
    """返回「旧档里有、★ 新档里没了」的块标签（★ `allowed` 里的除外 ★）。

    ★ ★★ **★ 这是「归档不许丢块」的不变量（★ L258 轮 ★）★★：
    ★ 归档动作**只允许追加**（★ 把主档的一块搬进归档档 ★）⇒ ★ 归档档里**既有的块一个都不许消失** ★
    ★ ⇒ ★ 而主档那边**只允许**消失「正在归档的那一块」⇒ ★ 其余块一个都不许消失 ★
    ★ ⇒ ★ ★ **为什么这比「备份」更强（★ 本轮的取舍 ★）**：★
    ★   备份只能让你**事后恢复**；★ 而不变量让损失**根本不发生** ⇒ ★ ⇒ ★ **首选** ★
    """
    old = block_tags(old_lines)
    new = block_tags(new_lines)
    return sorted((old - new) - set(allowed))


def neighbour_forms(lines, tags):
    """返回「这些块的段头实际长什么样」（★ 逐字、★ 供诊断打印用 ★）。

    ★ ★★ **★ 为什么用第三档而不是宽松口径（★ L287 轮 ★）★★**：
    ★ 它列的是「**真块**的段头长什么样」⇒ ★ ⇒ ★ 若用宽松口径 ⇒ ★ 一行散文也会被列进来
    ★ ⇒ ★ ⇒ ★ **诊断会把散文说成块** ⇒ ★ ⇒ ★ 而本轮实测：★ 那正是**数据分裂**的源头 ★★
    """
    forms = {}
    for l in lines:
        m = CANONICAL_BLOCK_HEAD_RE.match(l)
        if m and m.group(1) in tags and m.group(1) not in forms:
            forms[m.group(1)] = l
    return forms


def swallowed_neighbours(lines, span, tag):
    """返回「落在目标块的严格区间里、★ 而属于别的块」的标签（★ 会被一起搬走 ★）。

    ★ ★★ **★ 为什么要有它（★ L273 轮 ★）★★：
    ★ 归档的块边界按**严格口径**算（★ 与 Go 侧门同源 ★）⇒ ★ 而非标准写法（★ `> ★★★★ **L264（` ★）
    ★ 对严格口径**不可见** ⇒ ★ ⇒ 目标块后面若紧跟这样一个块 ⇒ ★ **严格口径算不到它** ⇒ ★
    ★ ⇒ **归档目标块会把它并进来** ⇒ ★ ⇒ ★ **护栏②会挡住**（★ 没有数据丢失 ★）⇒ ★ ⇒
    ★ ⇒ ★ **坏消息：★ 归档车道在那一段上整块卡住**、★ 而「卡住」这件事没有任何门知道 ★★
    ★ ★★ **★ L287 轮：★ 判据从「宽松」换成「第三档」（★ 原因见上面 `block_tags` 的注释 ★）★★：
    ★ 宽松口径**连散文都算块** ⇒ ★ ⇒ ★ 「会吞掉哪些块」这个答案里混着**根本不是块的东西**
    ★ ⇒ ★ ⇒ ★ 而它会**真的把块边界截断在那一行** ⇒ ★ ⇒ ★ **数据静默分裂** ★★
    ★ ⇒ ★ 第三档只看**真块**（★ 结构判据 ★）⇒ ★ ⇒ ★ 答案里没有散文 ⇒ ★ ⇒ ★ 边界不被散文截断 ★★
    """
    out = []
    for j in range(span[0] + 1, span[1]):
        m = CANONICAL_BLOCK_HEAD_RE.match(lines[j])
        if m and m.group(1) != tag and m.group(1) not in out:
            out.append(m.group(1))
    return out


def unarchivable_blocks(lines):
    """返回「默认搬不动的块」清单（★ 每项：★ 目标块 ＋ 它会吞掉哪些块 ★）。

    ★ ★★ **★ 为什么要有它（★ L273 轮 ★）★★：
    ★ 「归档车道可用」这件事原先**没有任何门在看** ⇒ ★ ⇒ 它静默恶化时没人知道 ★
    ★ ⇒ ★ ⇒ 本函数把「卡住」变成**可列举、可登记、可回归**的事实 ★
    ★ ⇒ ★ ★ 而判据**只用工具自己的实现**（★ 不造第二份 ★）★★
    """
    out = []
    seen = set()
    for l in lines:
        m = BLOCK_HEAD_RE.match(l)
        if not m:
            continue
        tag = m.group(1)
        if tag in seen:
            continue
        seen.add(tag)
        span, _count = block_span(lines, tag)
        if span is None:
            out.append({'tag': tag, 'swallowed': [], 'note': '段头不唯一'})
            continue
        sw = swallowed_neighbours(lines, span, tag)
        if sw:
            out.append({'tag': tag, 'swallowed': sw, 'note': ''})
    return out


def build_archive_content(arc_lines, body, batch_title, date):
    """算出归档档的**新内容**（★ 纯函数、★ 只算不写 ★）。

    ★ ★★ **★ 为什么要把它提成纯函数（★ L258 轮 ★）★★：
    ★ 归档要改**两个文件**（★ 归档档 ＋ 主档 ★）⇒ ★ 若第一步算错 ⇒ ★
    ★ ⇒ ★ **两份都算完、★ 都校验过、★ 才落盘** ⇒ ★ ⇒ ★ 不会留「搬了一半」的状态 ★
    ★ ⇒ ★ 而「算」这一步**必须能被单独测**（★ 负控要能注入一个「会丢块」的算错 ★）★
    """
    batch_lines = [f"# 追加：**{date} {batch_title}**", ""]
    arc_base = arc_lines[:-1] if arc_lines and arc_lines[-1] == '' else arc_lines[:]
    # ★ 块段头落在归档档里的 1-based 行号：★ 批段头 ＋ 空行 ＋ 正文首行 ★
    # ★ ⚠️ 注意：★ arc_new 末尾那个 '' 对应【最后一行】、★ 不多算一行 ★
    # ★   （★ L256 轮当场踩到过一次：★ 工具自己报 23097、★ 而 blocks 口径实测是 23096 ★）★★
    body_start = len(arc_base) + len(batch_lines) + 1
    return arc_base + batch_lines + body + [''], body_start


def build_main_content(main_lines, span, tag, date, count, body_start):
    """算出主档的**新内容**（★ 纯函数、★ 只算不写 ★）。

    ★ ★★ **★ 为什么要把它提成纯函数（★ L258 轮 ★）★★：
    ★ 与 `build_archive_content` **同款** ⇒ ★ 两份内容都**可被单独测** ★
    ★ ⇒ ★ 负控才能对**两侧**各注入一次「会丢块」的算错 ⇒ ★ ⇒ ★ 不变量**两侧都有牙齿** ★
    """
    ptr = (f"> 【归档指针】{tag} 块（{date} 轮，{count} 行正文）已逐字归档于 "
           f"`AGENTS-archive-20261031.md`（其 §行 {body_start} 起）"
           "—— 主档不再重复正文。")
    # ★ 找指针区末尾（★ 最后一个【归档指针】行 ★）；★ 没有指针行 ⇒ 落在原位 ★
    # ★ ⚠️ 注意：★ 必须在**删掉原块之后**的主档里找 ★
    # ★   否则下标会因删除而前移 ⇒ ★ 指针行会插到指针区**外面** ★
    # ★   （★ L256 轮当场踩到过一次：★ 指针行被插到 §行 255、★ 而指针区在 §行 238–243 ★）★★
    main_new = main_lines[:span[0]] + main_lines[span[1]:]
    ins = None
    for i, l in enumerate(main_new):
        if l.startswith('> 【归档指针】'):
            ins = i + 1
    if ins is None:
        ins = span[0]
    return main_new[:ins] + [ptr] + main_new[ins:]


def upstream_fetch(archive_path):
    """把 `origin/main` **取最新**（★ 返回 (ok, 说明) ★）。

    ★ ★★ **★ 为什么必须先 fetch（★ L258 轮：★ 独立复审判出的第 1 条缺陷 ★）★★：
    ★ 原实现直接读**本地那份** `origin/main` 引用 ⇒ ★ ★ **从不 fetch** ⇒ ★
    ★ ⇒ ★ 而它**恰恰是跨车道撞车的唯一防线** ⇒ ★ ⇒ ★ **陈旧引用下它静默放行** ★
    ★ ⇒ ★ ⇒ ★ 而「陈旧引用」在真实工作流里是**最常见的时序**（★ 上游刚推、本地还没 fetch ★）★★
    ★ ⇒ ★ ⇒ ★ 故：★ **先 fetch、★ 再比**；★ fetch 失败 ⇒ ★ **拒绝**（★ 而不是放行 ★）★★
    """
    root = os.path.dirname(os.path.abspath(archive_path))
    try:
        out = subprocess.run(['git', '-C', root, 'fetch', '--quiet', 'origin', 'main'],
                             capture_output=True, timeout=180)
    except (OSError, subprocess.SubprocessError) as e:
        return False, f'fetch origin main 失败（★ {e} ★）'
    if out.returncode != 0:
        err = out.stderr.decode('utf-8', 'replace').strip().replace('\n', ' ')
        return False, f'fetch origin main 失败（★ {err} ★）'
    return True, '已 fetch origin main'


def repo_root():
    """取仓根目录（★ `git rev-parse --show-toplevel` ★）。"""
    try:
        out = subprocess.run(['git', 'rev-parse', '--show-toplevel'],
                             capture_output=True, timeout=30)
        if out.returncode == 0:
            t = out.stdout.decode('utf-8', 'replace').strip()
            if t:
                return t
    except (OSError, subprocess.SubprocessError):
        pass
    # ★ 兜底：★ 脚本自己在 `scripts/tools/` 下 ⇒ ★ 往上三层就是仓根 ★
    return os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))


def repo_relative_path(root, path):
    """算「`path` 相对**仓根**」的路径（★ 供 `git show <rev>:<path>` 用 ★）。

    ★ ★★ **★ 为什么不能用 `os.path.basename`（★ 本轮修 ★）★★：
    ★ `git show <rev>:<path>` 里的 `<path>` 是**相对仓根**的（★ 不是相对 cwd ★）⇒ ★
    ★ ⇒ 归档档若在**子目录**里 ⇒ ★ ⇒ 只给 basename ⇒ ★ ⇒ 那个对象**根本不存在** ⇒ ★
    ★ ⇒ ⇒ 上游那份**取不到** ⇒ ★ ⇒ 跨车道查重**静默失效**（★ 护栏①形同虚设 ★）★★
    ★ ⇒ ★ ⇒ 故：★ 用 `git rev-parse --show-prefix` 拿「当前目录相对仓根的前缀」★★
    """
    try:
        out = subprocess.run(['git', '-C', root, 'rev-parse', '--show-prefix'],
                             capture_output=True, timeout=30)
    except (OSError, subprocess.SubprocessError):
        return None
    if out.returncode != 0:
        return None
    prefix = out.stdout.decode('utf-8', 'replace').strip()
    base = os.path.basename(path)
    return os.path.join(prefix, base) if prefix else base


def upstream_archive_text(archive_path):
    """取「上游 `origin/main` 那份归档档」的内容（★ 取不到 ⇒ 返回 None ★）。

    ★ ★★ **★ 为什么需要它（★ L256/L257 轮实测撞到 ★）★★：
    ★ 两车道并行归档同一块 ⇒ ★ 各看各的树 ⇒ ★ **各自的归档档里都还没有** ⇒ ★
    ★ ⇒ ★ 两边都通过「归档档里没有 ⇒ 可以搬」的检查 ⇒ ★ ⇒ ★ **合并后两份都在** ★
    ★ ⇒ ⇒ ★ 而指针行门要求「归档档里某块的段头**唯一**」⇒ ★ ⇒ ★ **合并后必红** ★
    ★ ⇒ ⇒ ★ ⇒ ★ 所以搬之前必须**看一眼上游那份** ★★
    ★ ★★ **★ 而检测必须用**宽松**口径（★ L258 轮 ★）★★：
    ★ 上游那份里若有 `> ★★★ **★ L201（` 这种写法 ⇒ ★ 严格口径看不见 ⇒ ★ **假绿** ★
    ★ ★★ **★ 路径必须**相对仓根**（★ 本轮修 ★）★★：
    ★ 原实现用 `os.path.basename` ⇒ ★ ⇒ 归档档在子目录时**取不到**上游那份 ⇒ ★
    ★ ⇒ ⇒ 护栏①**静默失效** ⇒ ★ ⇒ 故：★ 改用 `repo_relative_path` ★★
    """
    root = os.path.dirname(os.path.abspath(archive_path))
    rel = repo_relative_path(root, archive_path)
    if rel is None:
        return None
    try:
        out = subprocess.run(['git', '-C', root, 'show', f'origin/main:{rel}'],
                             capture_output=True, timeout=30)
    except (OSError, subprocess.SubprocessError):
        return None
    if out.returncode != 0:
        return None
    return out.stdout.decode('utf-8', errors='surrogateescape')


def cmd_blocks(args):
    for tag, s, e, count, sha in list_blocks(args.file):
        print(f"{tag}\t§{s}-{e}\t{count} 行\t{sha}")
    return 0


def cmd_extract(args):
    lines = split_lines(read_text(args.file))
    span, _ = block_span(lines, args.tag)
    if span is None:
        print(f"★ 找不到（或不唯一）块 {args.tag}", file=sys.stderr)
        return 1
    for l in block_body(lines, span):
        print(l)
    return 0


def cmd_manifest(args):
    print("block\tlines\tsha256")
    for tag, _s, _e, count, sha in list_blocks(args.file):
        if count < 0:
            continue
        print(f"{tag}\t{count}\t{sha}")
    return 0


# ★ ★★ **★ 远端声明册读取（★ L300 轮新增 ★）★★ ★★
def upstream_declare_ledger(root):
    """取 `origin/main` 上那份**归档声明册**的内容（★ 取不到 ⇒ 返回 None ★）。"""
    rel = DECLARE_LEDGER_REL
    out = subprocess.run(['git', '-C', root, 'show', f'origin/main:{rel}'],
                         capture_output=True, text=True, timeout=60)
    if out.returncode != 0:
        return None
    return out.stdout


# ★ ★★ **★ 声明册解析（★ 纯函数 ★）★★ ★★
def parse_declare_ledger(text):
    """解析声明册（★ 返回 [(block, lane, at, base, note), ...] ★）。

    ★ ★★ **★口径：★ 跳过 `#` 注释行与空行 ★★★
    ★ 而【同一块的多条声明】全部保留（★ 谁先谁后由声明时间决定 ★）
    """
    rows = []
    for ln in split_lines(text or ''):
        if not ln.strip() or ln.startswith('#'):
            continue
        m = DECLARE_ROW_RE.match(ln)
        if not m:
            continue
        rows.append((m.group(1), m.group(2), m.group(3), m.group(4), m.group(5)))
    return rows


# ★ ★★ **★ 护栏①的扩展：★ 远端有没有【别人对这一块的声明】 ★★ ★★
# ★ ★★ **★ 本车道标识（★ L305 轮新增 ★）★★ ★★
#
# ★ ★★ **★ 为什么需要它 ★★：
# ★   「自己的声明不算撞车」这条判据 ⇒ ★ ⇒ **必须能认出「自己」是谁** ⇒ ★ ⇒ 需要一个
# ★   【车道标识】。而【若没有它】⇒ ★ ⇒ **空字符串会匹配任何一条声明的 lane** ⇒ ★ ⇒
# ★   ⇒ **自己的声明也会被当成别人的** ⇒ ★ ⇒ **正常流程被自己拦住** ★★
# ★ ⇒ ⇒ **⇒ 所以必须有【一个稳定的、本车道唯一的】标识** ★★
#
# ★ ★★ **★ 标识从哪来（★ 优先级 ★）★★：
# ★   ① 环境变量 `ARCHIVE_BLOCK_LANE`（★ 显式指定、★ 优先级最高 ★）
# ★   ② `git config user.email`（★ 本机默认身份、★ 天然区分车道 ★）
# ★   ③ 退化：`local`（★ ★ **不推荐**：★ 它【不是】车道唯一的 ★ ⇒ ★
# ★      ⇒ ★ 而【两台机器都叫 local】⇒ ★ ⇒ **彼此看不见对方的声明** ⇒ ★ ⇒ 缺口仍在 ★★）
def current_lane(root, override=''):
    """取本车道标识（★ override ＞ 环境变量 ＞ git config user.email ＞ local ★）。"""
    if override:
        return override
    env = os.environ.get('ARCHIVE_BLOCK_LANE', '')
    if env:
        return env
    # ★ ★★ **★ 为什么【显式分作用域读】（★ 本轮实测踩到的 ★）★★：
    #	★ `git config user.email`（★ **不带作用域** ★）读的是【任意一层】⇒ ★ ⇒
    #	  ★ **读到的可能是全局的、★ 而全局那份在所有机器上都一样** ⇒ ★ ⇒
    #	  ★ ⇒ **不区分车道** ⇒ ★ ⇒ **而【本地那份】才是【本机专属】的** ★★
    #	★ ⇒ ⇒ **⇒ 所以【先读本地、★ 再读全局】**（★ 顺序有意义：★ 本地优先 ★）
    for scope in ('--local', '--global'):
        try:
            out = subprocess.run(['git', '-C', root, 'config', scope, 'user.email'],
                                 capture_output=True, text=True, timeout=30)
            em = out.stdout.strip()
            if out.returncode == 0 and em:
                return em
        except (OSError, subprocess.SubprocessError):
            pass
    # ★ ★★ **★ 而【退化到 `local`】意味着「★ 不区分车道 ★」⇒ ★ ⇒ **必须明说** ★★
    #   ★ （★ 两台机器都叫 local ⇒ ★ ⇒ 彼此看不见对方的声明 ⇒ ★ ⇒ 缺口仍在 ★）
    print('★ ★★ 警告：★ 本车道标识退到了 `local`（★ 环境变量与 git config user.email 都没有 ★）'
          '⇒ ★ ★ **这【不区分车道】** ⇒ ★ ⇒ **两台机器都叫 local 时、★ 彼此看不见对方的声明** ★★',
          file=sys.stderr)
    return 'local'


# ★ ★★ **★ 查【本车道自己】的声明（★ L305 轮新增 ★）★★ ★★
def own_claim_rows(root, tag, lane):
    """远端声明册里、★ 【本车道】对 `tag` 的声明（★ 返回 [(lane, at, base, note)] ★）。

    ★ ★★ **★ 为什么要单独一个函数（★ 而不是复用 `remote_claims_for`）★★：
    ★   `remote_claims_for` 会**过滤掉自己的**（★ 它判的是「别人的」★）⇒ ★ ⇒
    ★   ⇒ **而这里要的恰恰是「自己的」** ⇒ ★ ⇒ 必须另写一条 ★★
    """
    text = upstream_declare_ledger(root)
    if text is None:
        return []
    out = []
    for (blk, ln, at, base, note) in parse_declare_ledger(text):
        if blk != tag:
            continue
        if lane and ln != lane:
            continue
        out.append((ln, at, base, note))
    return out


# ★ ★★ **★ 写【本车道】的声明（★ L305 轮新增 ★）★★ ★★
def write_own_claim(root, tag, lane, note):
    """把一条声明写进**本地**声明册（★ 返回该行的位置描述 ★）。

    ★ ★★ **★ 为什么【只写本地】而不直接推远端 ★★：
    ★   归档工具是**纯文件操作**（★ 它不碰 git、★ 不提交、不推送 ★）⇒ ★ ⇒
    ★   ⇒ **替车道提交与推送**是【越权】⇒ ★ ⇒ **⇒ 本工具只负责【把声明写出来】★★**
    ★   ⇒ ★ ⇒ **⇒ 而【推上远端】必须由车道自己做**（★ 这是本轮登记的【诚实边界】 ★）
    """
    path = os.path.join(root, DECLARE_LEDGER_REL)
    rows = parse_declare_ledger(read_text(path) if os.path.exists(path) else '')
    for (blk, ln, _at, _base, _note) in rows:
        if blk == tag and ln == lane:
            return f'{DECLARE_LEDGER_REL}（★ 已有、★ 未重复追加 ★）'
    base = ''
    try:
        base = subprocess.run(['git', '-C', root, 'rev-parse', 'origin/main'],
                              capture_output=True, text=True, timeout=30).stdout.strip()
    except (OSError, subprocess.SubprocessError):
        pass
    at = subprocess.run(['date', '+%Y-%m-%dT%H:%M:%S'],
                        capture_output=True, text=True).stdout.strip()
    os.makedirs(os.path.dirname(path), exist_ok=True)
    header = ''
    if not os.path.exists(path):
        header = ('# archive_declare_ledger.tsv —— ★ 归档声明册（★ L300 轮新增 ★）★\n'
                  '# ★ 记录「哪条车道声明要归档哪一块」⇒ ★ 让跨车道查重从【时间窗】变成【先后】★★\n'
                  '# ★ 列：block／lane／declared_at／base／note ★\n')
    with open(path, 'a', encoding='utf-8') as f:
        if header:
            f.write(header)
        f.write(f'{tag}\t{lane}\t{at}\t{base}\t{note}\n')
    return f'{DECLARE_LEDGER_REL}（★ 第 {len(rows)+1} 条 ★）'


def remote_claims_for(root, tag, lane, archive_path=None):
    """远端声明册里、★ 【别人】对 `tag` 的**未过期**声明（★ 返回 [(lane, at, base, note)] ★）。

    ★ ★★ **★ 为什么【自己的声明】不算撞车 ★★**：
    ★   本车道自己声明了 L277、★ 然后自己归档 L277 ⇒ ★ 这是**正常流程**
    ★   ⇒ ★ ⇒ 护栏不能把自己的声明当撞车 ★★

    ★ ★★ **★ 为什么【过期声明】不算撞车（★ 本轮实测逼出来的 ★）★★**：
    ★  声明册是**追加型**的 ⇒ ★ 一条声明一旦写下就**永远在那儿** ⇒ ★
    ★   ⇒ ★ **若没有过期语义、★ 那条声明会永久拦住【所有后续车道】归档那一块** ⇒ ★ ⇒ **而那一块
    ★   可能早就被别人归档完了** ⇒ ★ ⇒ **⇒ 声明必须能过期** ★★
    ★   ⇒ ★ 过期判据（★ 机械可判 ★）：★ **声明时的 `base`（★ origin/main 的 SHA ★）
    ★    已经是当前 `origin/main` 的祖先 ⇒ ★ 说明【那块在那之后已经被处理过了】⇒ ★ 声明过期 ★★
    """
    text = upstream_declare_ledger(root)
    if text is None:
        return []
    out = []
    for (blk, ln, at, base, note) in parse_declare_ledger(text):
        if blk != tag:
            continue
        if lane and ln == lane:
            continue
        out.append((ln, at, base, note))
    # ★ ★★ **★ 过滤掉已过期的声明（★ L306 轮：★ 把启发式换成【绝对判据】★★ ★★
    #
    # ★ ★★ **★ 两条判据、★ 但【不是并集】——★ A【优先】、★ B 只兜底 ★★ ★★
    # ★ ⇒ ★ （★ 本轮先写成并集、★ 实测无效：★ B 的假过期照样放行 ★⇒ ★ ★ **⇒ 所以必须是【A 取代 B】** ★★）★★
    #
    # ★ ★★ **★ 判据 A（★ 绝对判据、★ 本轮新增 ★）**：★ **该块在远端归档档里已有副本** ★★
    #	★ ⇒ ★ ⇒ **直接看事实**（★ 「那块到底搬走了没有」★）⇒ ★ ⇒ **不是推断** ★★
    #	★ ⇒ ★ ⇒ **而【判据 B判不出来的那种情形】、★ 它判得出来**（★ 见下面 B 的局限 ★）★★
    #
    # ★ ★★ **★ 判据 B（★ 启发式、★ 沿 L305 轮那条 ★）**：★ **声明时的 `base` 已是当前
    #   `origin/main` 的祖先** ⇒ ★ ⇒ 「那块在那之后已被处理过」⇒ ★ 声明过期 ★★
    #	★ ★★ **而【B 的局限】（★ 本轮实测定位 ★）**：★ B判的是【时间关系】、★ 而【时间关系
    #	  不等于【那块被处理了】** ⇒ ★ ⇒ **★ B 会【假过期】**：★ ★ ★ **★ 一个【还没归档】的块、
    #	  ★ 只要有人【在它声明之后】推了任何一笔提交、★ 它就【被判过期】⇒ ★ ⇒ **★ 那道护栏
    #	  就在那一刻【静默失效】了 ★★★** ⇒ ★ ⇒ **★ 而 A 不会（★ A 只看【归档档里有没有那块】★★）★★
    #
    # ★ ⇒ ⇒ ★★ **⇒ 而【为什么两条都留】**：★ ★ ★ **A 是【绝对】的、★ 但它只覆盖【远端归档档
    #   里已经有副本】的情形；★ 而【本地已经搬走、★ 远端还没同步】那种情形 ⇒ ★ ⇒ **A 看不到**
    #   ⇒ ★ ⇒ **★ 而 B 能看到（★ base 是祖先 ⇒ 那笔搬走的提交已进远端 ★）⇒ ★ ⇒ **两条互补** ★★
    # ⇒ ★ ⇒ **⇒ 所以取【并集】：★ 两条任一成立就放过、★ 【不误拦】优先于【不漏拦】 ★★ ★★
    #
    # ★ ⇒ ★★ **⇒ 而【实测规模】**：★ 远端归档档 209 块 ／ 主档 15 块 ／ **零重叠**（★ 本轮实测 ★）★★
    cur = ''
    try:
        cur = subprocess.run(['git', '-C', root, 'rev-parse', 'origin/main'],
                              capture_output=True, text=True, timeout=30).stdout.strip()
    except (OSError, subprocess.SubprocessError):
        pass
    # ★ 判据 A 的输入：★ 远端那份归档档（★ 取不到 ⇒ A 判不了、★ 只靠 B ★）
    up_lines = None
    if archive_path is not None:
        up_text = upstream_archive_text(archive_path)
        if up_text is not None:
            up_lines = split_lines(up_text)
    live = []
    for (ln, at, base, note) in out:
        # ★ ★★ **★ 判据 A（★ 绝对判据、★ 【优先】 ★）★★ ★★
        #   ★ ⇒ ★ 「该块在远端归档档里已有副本」⇒ ★ ⇒ **事实**、★ 而非推断 ★★
        #   ★ ⇒ ★ ⇒ **【这是【绝对】的】：★ 它只回答「那块到底搬走了没有」★★
        #   ★ ⇒ ★ ⇒ **★ 而【B 那种【假过期】、★ 它一个都救不回来】★** ⇒ ★ ⇒ **⇒ A 必须【优先】、★
        #     ★ 【不是并集】★**（★ 本轮实测踩到：★ 先写成并集、★ ⇒ ★ B 的假过期照样放行 ★⇒ ★ ★ **实测无效** ★）★★
        #   ★ ⇒ ★ ⇒ **★ 而【A 判不出来时】（★ 取不到远端归档档 ★）⇒ ★ ⇒ 才退回 B ★★
        if up_lines is not None:
            if canonical_head_count(up_lines, tag) > 0:
                # ★ 远端归档档里已有这一块 ⇒ ★ 绝对过期 ⇒ ★ 放过 ★
                continue
            # ★ ★★ **★ 而【远端归档档里【没有】这一块】⇒ ★ ⇒ **那条声明【还活着】** ★★
            #   ★ ⇒ ★ ⇒ **★ 不许再拿 B 来判它过期**（★ B 是启发式、★ 会假过期 ★）
            #   ★ ⇒ ★ ⇒ **★ ⇒ ⇒ 这就是【A 取代 B】的完整形态 ★★
            live.append((ln, at, base, note))
            continue
        # ★ 判据 B（★ 只在【A 判不了】时兜底 ★）：★ base 已是当前 origin/main 的祖先 ⇒ ★ 启发式过期 ★
        if cur and base and len(base) == 40 and len(cur) == 40:
            r = subprocess.run(['git', '-C', root, 'merge-base', '--is-ancestor', base, cur],
                               capture_output=True)
            if r.returncode == 0:
                continue
        live.append((ln, at, base, note))
    return live


# ★ ★★ **★ 提交一份声明（★ L307 轮新增 ★）★★ ★★
#
# ★ ★★ **★ 为什么【只提交那一个文件】、★ 而不用普通的 `git add -A` ★★：
#
#	★ 这是**共享仓**（★ 并发车道在同一棵工作树上各自推进 ★）⇒ ★ ⇒ 工作树里【随时有别人的
#	  在途改动】⇒ ★ ⇒ **普通的 `git add -A` 会把【别人的半成品】一起提交** ★★
#	★ ⇒ ★ ⇒ **★ 而那会造成「把别人未提交的半成品塞进 main」⇒ ★ ⇒ 必须避免 ★★
#	★ ⇒ ★ ⇒ **⇒ 所以用【临时 index】（★ `GIT_INDEX_FILE` ＋ `git read-tree HEAD` ★）★★
#	  ★ ⇒ ★ **只把声明册加进去** ⇒ ★ ⇒ **提交里只有那一个文件** ★★
#	  ★ ⇒ ★ **且【不动用户的暂存区】**（★ 提交后 `unset GIT_INDEX_FILE` ＋ `git reset` ★）★★
#
# ★ ★★ **★ 而【为什么不直接 push 当前 HEAD】★★：★ push 当前 HEAD 会把【所有本地提交】
#   ★ 一起推上去 ⇒ ★ ⇒ **可能推走别人已经提交、但还没推的提交** ⇒ ★ ⇒ **而【那不是本工具该做的事】**
#   ★ ⇒ ★ ⇒ **⇒ 所以本函数【自己造一笔提交】（★ 只含声明册 ★）、★ 再【单独推那一笔】★★ ★★
def worktree_in_flight_state(root):
    """查【这个 worktree】是不是正处在合并／拣选／变基／回滚中（★ 返回原因或空串 ★）。

    ★ ★★ **★ 为什么要按【worktree 自己的 git dir】查、而不是按【仓根】查 ★★★：
    ★   ★ 合并／拣选／变基／回滚的标记都落在**各自的 worktree 私有 git dir** 里 ★
    ★   ⇒ ★ ★★ **主工作树在合并中、并不代表 linked worktree 也在合并中** ★★
    ★   ⇒ ★ ⇒ **查错地方 ⇒ 误拒（把干净的 linked worktree 也拒掉）、★ 或是【漏掉真正的在途】** ★
    ★   ⇒ ★ ⇒ **判据必须落在【本 worktree 的 git dir】上** ★
    """
    rc, gd_out, _err = _git(['rev-parse', '--absolute-git-dir'], root)
    if rc != 0 or not gd_out.strip():
        return ''
    gd = gd_out.strip()
    for name, why in (('MERGE_HEAD', '合并'), ('CHERRY_PICK_HEAD', '拣选'),
                      ('REBASE_HEAD', '变基'), ('REVERT_HEAD', '回滚')):
        if os.path.exists(os.path.join(gd, name)):
            return why
    for d in ('rebase-merge', 'rebase-apply'):
        if os.path.isdir(os.path.join(gd, d)):
            return '变基'
    return ''


def commit_claim_only(root, ledger_rel, message, branch='main'):
    """只提交声明册那一个文件（★ 返回 (ok, 说明, 新提交 SHA) ★）。

    ★ ★★ **★ 返回 ok=False 的情形（★ 都要说清 ★）★★：
    ★   ① 本地有【未提交】的改动（★ 不只是声明册 ★）⇒ ★ ⇒ **拒绝对齐 HEAD**（★ 避免踩到别人 ★）
    ★   ② 【本地 HEAD ≠ origin/<branch>】⇒ ★ ⇒ **拒绝**（★ L308 轮补 ★）
    ★   ③ `git add`／`commit` 失败 ⇒ ★ ⇒ 原样报出
    """
    # ★ ★★ **★ 守卫 ①：★ 工作树脏 ⇒ ★ 直接拒绝（★ 免得把别人的在途一起带上 ★）★★
    # ★ ★★ **★ 而【`-uall` 是必须的】★★（★ L308 轮补 ★）
    #   ★ 默认的 `--porcelain` 会把【未跟踪的目录】折叠成**一条** `?? scripts/ursmcheck/` ★
    #   ★ ⇒ ★ ⇒ 而本函数要比对的是【声明册那个文件】★ ⇒ ★ ⇒ **折叠后永远对不上** ★
    #   ★ ⇒ ★ ⇒ **⇒ 结果：★ 工具会把自己刚写的声明册当成【别人的在途】⇒ ★ ⇒ 一律拒绝** ★
    #   ★ ⇒ ★ ⇒ **⇒ 故：★ 必须 `-uall`（★ 逐个文件列出来 ★）才谈得上比对 ★★
    st = subprocess.run(['git', '-C', root, 'status', '--porcelain', '-uall'],
                        capture_output=True, text=True)
    if st.returncode != 0:
        return False, f'git status 失败（★ {st.stderr.strip()} ★）', ''
    dirty = []
    for ln in st.stdout.splitlines():
        if not ln.strip():
            continue
        # ★ ★★ **★ 而【未跟踪文件（`??`）不算脏】★★（★ L307 轮补 ★）
        #   ★ 未跟踪文件不会被 `git commit` 带上（★ 只有 `M`／`A` 会被带上 ★）★
        #   ★ ⇒ ★ ⇒ **只守【已修改】与【已暂存】**、★ 不守未跟踪 ★★
        if ln.startswith('??'):
            continue
        # ★ ★★ **★ 而【声明册自己的改动】不算脏 ★★（★ 那正是本函数要提交的 ★）
        path = ln[3:].strip().strip('"')
        if path == ledger_rel:
            continue
        dirty.append(ln)
    if dirty:
        return False, (f'工作树还有 {len(dirty)} 处【不是声明册】的改动 ⇒ ★ '
                       f'★ **拒绝提交**（★ 免得把别人的在途一起带上 ★）★ ⇒ ★ '
                       f'⇒ ★ 请先处理它们、★ 或手工提交声明册 ★'), ''
    # ★ ★★ **★ 守卫 ②（★ L308 轮补 ★）：★ 【本地不能在远端【后面】】★★
    #
    #	★ 守卫 ① 只守了【【未提交】的在途】（★ 那是工作树里别人改了一半的 ★）⇒ ★ ⇒
    #	★ **漏了【【已提交、但还没推】的在途】** ⇒ ★ ⇒ 而【已提交但没推】的在途**同样会被推走】★★
    #	★ （★ 因为新提交的父提交就是 HEAD ★ ⇒ ★ ⇒ 推它 = 把 HEAD 之后的一切都推上去 ★）★★
    #	★ ⇒ ★ ⇒ **⇒ 所以在【推】那一侧必须验【这一推会加进几笔提交】**（★ 见 cmd_declare ★）★★
    #	★ ⇒ ★ ⇒ 而【这里】只守一件【更靠前】的事：★ **本地不能在远端后面** ★
    #	  ★ ⇒ ★ 不然新提交的基座是【陈旧的】⇒ ★ ⇒ 推上去要么被拒、★ 要么把别人的改动【顶掉】★★
    rc_r, ref_out, ref_err = _git(['rev-parse', '--verify', f'refs/remotes/origin/{branch}'], root)
    if rc_r != 0 or not ref_out.strip():
        return False, (f'远端分支 origin/{branch} 不存在（★ 先 fetch ★）⇒ ★ '
                       f'★ **拒绝提交**（★ 免得推走别人的提交 ★）⇒ ★ '
                       f'★ {ref_err.strip()} ★'), ''
    remote_sha = ref_out.strip()
    rc_a, _, _ = _git(['merge-base', '--is-ancestor', f'origin/{branch}', 'HEAD'], root)
    if rc_a != 0:
        return False, (f'本地 HEAD（★ 不含 origin/{branch} 的 {remote_sha[:12]} ★）'
                       f'⇒ ★ **拒绝提交**（★ 本地在远端【后面】⇒ ★ 基座陈旧 ★）★ ⇒ ★ '
                       f'⇒ ★ 请先 fetch ＋ 把本地对齐远端、★ 或手工提交声明册 ★'), ''
    # ★ ★★ **★ 用【临时 index】⇒ ★ 提交里只有声明册 ★★ ★★
    # ★ ★★ 而【临时 index 要落在【真的 git dir】里】⇒ ★ ⇒ 用 `git rev-parse --absolute-git-dir` 取
    #   （★ 而【不是】拼 `<root>/.git` ★ ⇒ ★ 因为 worktree/submodule 下 `.git` 是**文件**、★ 不是目录 ★）★★
    rc_gd, gd_out, gd_err = _git(['rev-parse', '--absolute-git-dir'], root)
    if rc_gd != 0 or not gd_out.strip():
        return False, f'git rev-parse --absolute-git-dir 失败（★ {gd_err.strip()} ★）', ''
    idx = os.path.join(gd_out.strip(), 'archive-declare-index.tmp')
    env = dict(os.environ)
    env['GIT_INDEX_FILE'] = idx
    try:
        if os.path.exists(idx):
            os.remove(idx)
        r = subprocess.run(['git', '-C', root, 'read-tree', 'HEAD'],
                           capture_output=True, text=True, env=env)
        if r.returncode != 0:
            return False, f'git read-tree 失败（★ {r.stderr.strip()} ★）', ''
        r = subprocess.run(['git', '-C', root, 'add', '--', ledger_rel],
                           capture_output=True, text=True, env=env)
        if r.returncode != 0:
            return False, f'git add 失败（★ {r.stderr.strip()} ★）', ''
        # ★ ★★ **★ 而【提交前先问【有没有东西可提交】】★★（★ L308 轮补 ★）★★
        #   ★ 幂等场景（★ 声明已在册、★ 且【已经提交过】 ★）⇒ ★ ⇒ 暂存区为空 ⇒ ★ ⇒ `git commit`
        #   ★ 会以「nothing to commit」失败 ⇒ ★ ⇒ **那不是失败、★ 那是【已经提交过了】** ★★
        #   ★ ⇒ ★ ⇒ **⇒ 改成【如实报「已在册且已提交」】★ 而【不是】报一个假失败 ★★
        chk = subprocess.run(['git', '-C', root, 'diff', '--cached', '--quiet'],
                             capture_output=True, text=True, env=env)
        if chk.returncode == 0:
            head = subprocess.run(['git', '-C', root, 'rev-parse', 'HEAD'],
                                  capture_output=True, text=True, env=env).stdout.strip()
            return True, f'声明已在册且【已提交】（★ 本次无新改动 ★）', head
        # ★ ★★ **★ 守卫③（★ L369 轮补 ★）：★ 目标 worktree 正处在【合并／拣选／变基】中 ⇒ ★ 直接拒绝 ★★
        #
        #	★ 起因（★ **实测事故**、★ 不是推断 ★）：★ L366 轮跑本工具时、★ 主工作树正处在**并行车道的
        #	  在途合并**（★ `MERGE_HEAD` 在、★ 四处 `UU` 冲突 ★）⇒ ★ ⇒ 本工具的提交动作把**别人的在途
        #	  合并**拖成了本车道的一笔合并提交 ⇒ ★ ⇒ **那是「毁别人在途」** ★
        #	⇒ ⇒ ★ ⇒ 故：★ **提交前必须查【这个 worktree 的 git dir 里有没有在途标记】** ★
        #	  （★ `MERGE_HEAD`／`CHERRY_PICK_HEAD`／`REBASE_HEAD`／`REVERT_HEAD`／`rebase-merge`／
        #	    `rebase-apply` ★）⇒ ★ ⇒ **命中任一 ⇒ 拒绝提交、★ 并说明那是别人的活** ★
        #
        #	★ 而【为什么守卫①顶不上这道】★★：★ 守卫①只守【工作树脏】⇒ ★ 而**合并冲突进行中时工作树
        #	  本来就是脏的** ⇒ ★ ⇒ 守卫①会先以「工作树脏」为由拒绝（★ 拒绝对了、★ 但**理由误导** ★）
        #	  ⇒ ★ ⇒ **而【合并【还没冲突】的阶段】工作树是干净的** ⇒ ★ ⇒ 守卫①放行 ⇒ ★ ⇒
        #	  **那一提交会把别人的合并直接结掉** ⇒ ★ ⇒ **必须另立一道「在途状态」判据** ★★
        #
        #	★ 而【为什么按【worktree 的 git dir】查、而不是按【仓根】查】★★：★ 合并／拣选／变基的标记
        #	  都落在**各自的 worktree 私有 git dir** 里 ⇒ ★ ⇒ **主工作树在合并中、并不代表 linked
        #	  worktree 也在合并中** ⇒ ★ ⇒ **查错地方 ⇒ 误拒、★ 或是【漏掉真正的在途】** ★
        in_flight = worktree_in_flight_state(root)
        if in_flight:
            return False, (f'目标 worktree 正处在【{in_flight}】中（★ 那是**别人的在途** ★）'
                           f'⇒ ★ **拒绝提交**（★ 提交会把别人的合并／拣选／变基**直接结掉** ★）'
                           f'⇒ ★ 请换一个干净的 worktree 再跑本工具 ★'), ''
        r = subprocess.run(['git', '-C', root, 'commit', '-q', '-m', message],
                           capture_output=True, text=True, env=env)
        if r.returncode != 0:
            return False, f'git commit 失败（★ {r.stderr.strip()} ★）', ''
        sha = subprocess.run(['git', '-C', root, 'rev-parse', 'HEAD'],
                             capture_output=True, text=True, env=env).stdout.strip()
        # ★ ★★ **★ 而【提交完必须【把【真实 index】同步到新 HEAD】】★★（★ L308 轮补 ★）★★
        #
        #	★ 临时 index 提交完后：★ **HEAD 前进了一笔**、★ 而【真实 index 还停在旧 HEAD】★★
        #	★ ⇒ ★ ⇒ 声明册在真实 index 里就变成【「已删除」】（★ `D ` ★）⇒ ★ ⇒
        #	★ ⇒ **谁下一个 `git commit`（★ 不带 -a ★）就会把声明册【删掉】** ⇒ ★ ⇒ **声明全灭** ★★
        #	★ ⇒ ★ ⇒ **⇒ 故：★ 把 HEAD 里那一条【原样搬进真实 index】★★
        #
        #	★ 而【用 `update-index --cacheinfo` 而不是 `git add`】★★（★ 关键差别 ★）
        #	  ★ `git add` 会把【工作树当前的内容】写进 index ⇒ ★ ⇒ **别人此刻写进去的新内容会被【暂存】** ★
        #	  ★ ⇒ ★ ⇒ 那是【顶掉别人的在途】⇒ ★ ⇒ **不可接受** ★★
        #	  ★ 而 `cacheinfo` 只写【HEAD 里那一个 blob】⇒ ★ ⇒ 工作树的新内容仍如实显示为【未暂存的改动】★★
        rc_ls, ls_out, ls_err = _git(['ls-tree', 'HEAD', '--', ledger_rel], root)
        if rc_ls != 0 or not ls_out.strip():
            return False, (f'git ls-tree HEAD -- {ledger_rel} 失败（★ {ls_err.strip()} ★）'
                           f'⇒ ★ **提交已成功、★ 但真实 index 没同步**（★ 请手工 `git add {ledger_rel}` ★）'), ''
        _parts = ls_out.split()
        if len(_parts) < 3:
            return False, (f'git ls-tree 输出异常（★ {ls_out.strip()} ★）'
                           f'⇒ ★ **提交已成功、★ 但真实 index 没同步**（★ 请手工 `git add {ledger_rel}` ★）'), ''
        rc_ui, _, ui_err = _git(['update-index', '--add', '--cacheinfo',
                                 _parts[0], _parts[2], ledger_rel], root)
        if rc_ui != 0:
            return False, (f'git update-index 失败（★ {ui_err.strip()} ★）'
                           f'⇒ ★ **提交已成功、★ 但真实 index 没同步**'
                           f'（★ 请手工 `git add {ledger_rel}` ★）'), ''
        # ★ ★★ **★ 而【提交完必须【把 index 复原】★★：★ 临时 index 用完就删 ★★
        #   ★ ⇒ ★ **用户的真实 index（★ 暂存区 ★）全程没被碰过** ★★
        if os.path.exists(idx):
            os.remove(idx)
        return True, f'已提交声明（★ 只含 {ledger_rel} ★）', sha
    finally:
        if os.path.exists(idx):
            try:
                os.remove(idx)
            except OSError:
                pass


# ★ ★★ **★ declare 子命令（★ L300 轮新增 ★）★★ ★★
def default_lane_identity(root):
    """取本仓的 git 身份（★ 优先 `user.email` ★）⇒ ★ 用作声明册的默认 lane 标识 ★。

    ★ ★★ **★ 为什么要有这个默认值（★ L372 轮补 ★）★★★：
    ★   ★ 声明册的 `lane` 字段是【跨车道查重】的**唯一依据**（★ 工具按它判断「这条声明
    ★     是不是别的车道写的」★）⇒ ★ ⇒ ★ **两条车道一旦共用同一个标识、★ 那道查重就
    ★     分不出车道** ⇒ ★ ⇒ **谁声明的、谁都当成自己声明的** ⇒ ★ ⇒ **撞车防护形同虚设** ★
    ★   ⇒ ★ ⇒ **默认取提交者自己的身份** ⇒ ★ ⇒ **不同车道默认就写出不同的标识** ⇒ ★ ⇒
    ★     **那道查重才真正起作用** ★
    ★   ⇒ ★ ⇒ ★ 而【显式给了 lane、★ 但它与本仓 git 身份不一致】★ ⇒ ★ ⇒ **当场告警**
    ★     （★ 不拦、★ 只提示 ★）⇒ ★ ⇒ **拦下来会打断对侧的在途动作、★ 而提示足够** ★
    """
    for key in ('user.email', 'user.name'):
        rc, out, _err = _git(['config', '--get', key], root)
        if rc == 0 and out.strip():
            return out.strip()
    return 'unknown'


def cmd_declare(args):
    """登记一条「本车道将归档哪一块」的声明（★ 追加进声明册 ★）。

    ★ ★★ **★ 为什么声明要【入库】而不是【写在 /tmp】 ★★**：
    ★   写在 /tmp ⇒ ★ 对方看不见 ⇒ ★ ⇒ **缺口原封不动** ★★
    ★   ⇒ ★ 写进仓内、★ 提交并推上去 ⇒ ★ ⇒ 对方 **fetch 就能看见** ★★
    """
    root = repo_root()
    # ★ ★★ **★ lane 的取值口径（★ L372 轮补 ★）★★：
    #   ★ **省略 ⇒ 默认取本仓 git 身份**（★ 那样不同车道默认就写出不同标识 ★）
    #   ★ **给了但与 git 身份不一致 ⇒ 当场告警**（★ 不拦、★ 只提示 ★）
    _lane_given = (args.lane or '').strip()
    _lane_mine = default_lane_identity(root)
    if not _lane_given:
        args.lane = _lane_mine
        print(f'★ 未给 lane ⇒ ★ **默认取本仓 git 身份**（★ {args.lane} ★）'
              f'⇒ ★ 不同车道默认就写出不同标识、★ 跨车道查重才分得出车道 ★', file=sys.stderr)
    else:
        args.lane = _lane_given
        if _lane_mine and args.lane != _lane_mine:
            print(f'★ ★★ **注意**：★ 你给的 lane（★ {args.lane} ★）与本仓 git 身份'
                  f'（★ {_lane_mine} ★）不一致 ⇒ ★ ⇒ **跨车道查重按 lane 字段判「是不是本车道」**'
                  f' ⇒ ★ ⇒ **若多车道共用同一标识、★ 那道查重就分不出车道** ★',
                  file=sys.stderr)
    path = os.path.join(root, args.ledger)
    rows = parse_declare_ledger(open(path, encoding='utf-8').read()
 if os.path.exists(path) else '')
    # ★ 幂等：★ 同一车道对同一块的重复声明不追加（★ 避免声明册自己膨胀 ★）
    # ★ ★★ **★ 而【幂等时【不能直接 return】】★★（★ L308 轮补 ★）★
    #   ★ 上一版在这里 `return 0` ⇒ ★ ⇒ **`--commit`／`--push` 被静默跳过** ⇒ ★ ⇒
    #   ★ ⇒ **「声明已在册、但没提交」这个状态永远修不掉**（★ 而【那正是本命令要解决的 ★）★★
    #   ★ ⇒ ★ ⇒ **⇒ 改成【只跳过【追加】、★ 不跳过【提交/推送】】★★
    already = False
    for (blk, ln, _at, _base, _note) in rows:
        if blk == args.tag and ln == args.lane:
            print(f'★ 声明册里已有 {args.lane} 对 {args.tag} 的声明 ⇒ 不重复追加', file=sys.stderr)
            already = True
            break
    if not already:
        base = ''
        try:
            base = subprocess.run(['git', '-C', root, 'rev-parse', 'origin/main'],
                                  capture_output=True, text=True, timeout=30).stdout.strip()
        except (OSError, subprocess.SubprocessError):
            pass
        at = args.at or ''
        if not at:
            at = subprocess.run(['date', '+%Y-%m-%dT%H:%M:%S'],
     capture_output=True, text=True).stdout.strip()
        # ★ ★★ 而【dirname 可能为空】（★ `--ledger foo.tsv` 这种【没有目录部分】的写法 ★）⇒ ★ ⇒
        #   ★ 只在【真有目录部分】时才 makedirs（★ 否则 `os.makedirs('')` 会抛 FileNotFoundError ★）★★
        _dir = os.path.dirname(path)
        if _dir:
            os.makedirs(_dir, exist_ok=True)
        header = ''
        if not os.path.exists(path):
            header = ('# archive_declare_ledger.tsv —— ★ 归档声明册（★ L300 轮新增 ★）★\n'
                      '# ★ 记录「哪条车道声明要归档哪一块」⇒ ★ 让跨车道查重从【时间窗】变成【先后】★★\n'
                      '# ★ 列：block／lane／declared_at／base／note ★\n')
        with open(path, 'a', encoding='utf-8') as f:
            if header:
                f.write(header)
            f.write(f'{args.tag}\t{args.lane}\t{at}\t{base}\t{args.note}\n')
        print(f'★ 已登记声明：★ {args.lane} 声明要归档 {args.tag}（★ base={base[:12]} ★）⇒ '
              f'★ **请提交并推送这份声明**、★ 否则对方看不见 ★★', file=sys.stderr)
    # ★ ★★ **★ `--commit`（★ L307 轮新增 ★）：★ 只提交声明册那一个文件 ★★ ★★
    if getattr(args, 'commit', False):
        # ★ ★★ **★ 而【要提交的是【这次真正写的那本册子】】★★（★ L308 轮补 ★）
        #   ★ ⇒ ★ 用 `args.ledger`（★ 而【不是】写死的 `DECLARE_LEDGER_REL` ★ ⇒ ★ 否则
        #   ★ `--ledger` 指向别处时会【提交错文件】／【把真册子误判成别人的脏改动 ★）★★
        ok, why, sha = commit_claim_only(root, args.ledger,
                                         f'chore(archive-declare): 声明 {args.tag}（★ {args.lane} ★）',
                                         branch=args.branch)
        if not ok:
            print(f'★ ★★ **没能提交声明**：★ {why} ★★', file=sys.stderr)
            return 1
        print(f'★ ★★ {why} ⇒ ★ 提交 = {sha[:12]} ★★', file=sys.stderr)
        # ★ ★★ **★ `--push`：★ 只推【那一笔】⇒ ★ 不推别人的提交 ★★ ★★
        if getattr(args, 'push', False):
            # ★ ★★ **★ 而【推之前必须验【这一推会加进几笔提交】】★★（★ L308 轮补 ★）★★
            #   ★ 工具承诺的是【只推那一笔】⇒ ★ ⇒ **【会被加进远端的提交数】必须 ≤ 1** ★
            #   ★ ⇒ ★ n == 1 ⇒ ★ 就是本工具刚造的那一笔（★ 合法 ★）
            #   ★ ⇒ ★ n == 0 ⇒ ★ 远端已经有它了（★ 幂等重跑 ★）⇒ ★ 不用推、★ 也不当失败 ★
            #   ★ ⇒ ★ n >  1 ⇒ ★ ⇒ **本地还压着别人的提交** ⇒ ★ ⇒ **拒绝**（★ 推走它们不是本工具该做的事 ★）
            rc_n, n_out, n_err = _git(['rev-list', '--count',
                                       f'origin/{args.branch}..{sha}'], root)
            if rc_n != 0:
                return False, f'git rev-list --count 失败（★ {n_err.strip()} ★）', ''
            n_add = n_out.strip()
            if n_add == '0':
                print(f'★ ★★ 远端 origin/{args.branch} 已有这一笔（★ 无新提交 ★）'
                      f'⇒ ★ 不用推 ★★', file=sys.stderr)
            elif n_add != '1':
                print(f'★ ★★ **拒绝推送**：★ 这一推会加进 {n_add} 笔提交'
                      f'（★ 而本工具只承诺推 1 笔 ★）⇒ ★ ⇒ '
                      f'★ **本地压着别人的提交**、★ 推走它们不是本工具该做的事 ★★', file=sys.stderr)
                return 1
            else:
                pr = subprocess.run(['git', '-C', root, 'push', 'origin', f'{sha}:refs/heads/{args.branch}'],
                                    capture_output=True, text=True)
                if pr.returncode != 0:
                    print(f'★ ★★ 推送失败（★ {pr.stderr.strip()} ★）⇒ ★ ★ **声明还在本地**、★ 对方仍看不见 ★★', file=sys.stderr)
                    return 1
                print(f'★ ★★ 已推送声明到 origin/{args.branch}（★ {sha[:12]} ★）★★', file=sys.stderr)
        else:
            print(f'★   ⇒ ★ 还没推（★ 加 `--push` 可自动推 ★）★', file=sys.stderr)
    return 0


def cmd_archive(args):
    """把主档里的一块搬进归档档（★ 并在主档留一行【归档指针】 ★）。

    ★ ★★ **★ 互斥（★ 本轮修 ★）★★：
    ★ 归档是**读改写** ⇒ ★ ⇒ 并发的两条车道**必然交错** ⇒ ★ ⇒ 后写的**覆盖**先写的 ★
    ★ ⇒ ★ ⇒ 丢块（★ 指针行说已归档、★ 而正文哪儿都没有 ★）★★
    ★ ⇒ ★ ⇒ 故：★ 整个「读 → 校验 → 写 → 回滚」临界区**持排他锁** ★★
    """
    try:
        lock_fd = acquire_archive_lock(args.archive)
    except OSError as e:
        print(f"★ 拿不到归档档的互斥锁（★ {e} ★）⇒ ★ **拒绝归档**"
              f"（★ 并发归档会丢块 ★）", file=sys.stderr)
        return 1
    try:
        return _cmd_archive_locked(args)
    finally:
        release_archive_lock(lock_fd)


def _cmd_archive_locked(args):
    """★ `cmd_archive` 的**临界区本体**（★ 调用方必须**已持锁** ★）。

    ★ ★★ **★ 三道护栏（★ L258 轮：★ 把本轮撞到的两种形态变成工具自己的步骤 ★）★★：
    ★ ① **跨车道查重**：★ 搬之前先看一眼 `origin/main` 的归档档 ⇒ ★
    ★   ★ 若上游**已经有**这一块 ⇒ ★ **拒绝**并指向 `adopt`（★ 两车道各搬一次 ⇒ 合并后必红 ★）★
    ★ ② **不丢块不变量**：★ 归档档里**既有的块一个都不许消失**、★ 主档里除正在归档的那块外一个都不许消失 ★
    ★ ③ **先算后写**：★ **两份内容都算完、★ 都校验过、★ 才落盘** ⇒ ★ 不会留「搬了一半」的状态 ★
    """
    ok, why = upstream_fetch(args.archive)
    if not ok:
        if os.environ.get('ARCHIVE_BLOCK_ALLOW_STALE_UPSTREAM') == '1':
            print(f"★ ★★ {why} ⇒ ★ **显式豁免**（★ `ARCHIVE_BLOCK_ALLOW_STALE_UPSTREAM=1` ★）"
                  f"⇒ ★ 跨车道查重基于**陈旧**引用 ★★", file=sys.stderr)
        else:
            print(f"★ ★★ {why} ⇒ ★ **拒绝归档**（★ 跨车道查错不可信 ⇒ ★ 宁可停下 ★）★★\n"
                  f"★   ★ 若确实没有可用上游（★ 非 git 仓／离线 ★）⇒ ★ "
                  f"设 `ARCHIVE_BLOCK_ALLOW_STALE_UPSTREAM=1` **显式**豁免 ★★",
                  file=sys.stderr)
            return 1
    # ★ ★★ **★ 护栏①的扩展（★ L300 轮新增 ★）：★ 查远端的【声明】 ★★★
    # ★ ★★ **★ 为什么【放在 block_span 之前】（★ 本轮实测 ★）★★：
    # ★   声明检查必须【先于任何块边界判定】⇒ ★ 否则【更早的护栏】会先以【别的理由】拒绝 ⇒
    # ★   ⇒ ★ **调用方看到的会是「严格边界吞邻居」而不是「远端已有人声明」** ⇒ ★ ⇒ **信息误导** ★★
    # ★ ⇒ ★★ **⇒ 而【块存在性】不能被它掩盖 ⇒ ★ ⇒ 先确认块在主档里、★ 再查声明 ★★
    # ★ ★★ **★ 为什么【放在这里】（★ 本轮实测踩出来的 ★）★★：★
    # ★   声明检查必须【先于】任何块边界计算 ⇒ ★ 否则【更早的护栏】会先以【别的理由】拒绝 ⇒
    # ★   ⇒ ★ **调用方看到的会是「严格边界吞邻居」而不是「远端已有人声明」** ⇒ ★ ⇒ **信息误导** ★★
    #
    # ★ ★★ **★ 为什么这一步【不可省】（★ 实测三次撞车的共同形态 ★）★★：
    #
    #	★ 上面的查重读的是 **`origin/main` 的归档档** ⇒ ★ 它只看得见【已落地的】★
    #	  ⇒ ⇒ **两车道从同一基线并行、★ 谁都还没落笔时** ⇒ ★ **双方都查不到对方** ★★
    #	⇒ ⇒ ⇒ **双双通过** ⇒ ⇒ ⇒ **撞车只在【合并时】暴露** ⇒ ⇒ ⇒ **本轮实测撞过三次** ★★
    #
    # ★ ⇒ ⇒ **⇒ 而【声明】把查重从【时间窗】变成【先后】★★**：
    #	★ 车道 A 先把声明**提交并推送** ⇒ ★ 车道 B 归档前 fetch ⇒ ★ **看得见 A 的声明** ★
    #	⇒ ⇒ ⇒ **B 让路**（★ 或与 A 协商 ★）⇒ ⇒ ⇒ **撞车不再发生** ★★
    #
    # ★ ★★ **★ 为什么【声明】能看见、★ 而【归档档】看不见 ★**：
    #	★ 声明是一次**单独的提交** ⇒ ★ 它**先于**归档那一笔到达远端 ⇒ ★ ★
    #	★ ⇒ 而【双方都还没落笔】的窗口里、★ **至少有一方已经落了声明** ⇒ ★ ⇒ **缺口被补上** ★★
    root = repo_root()
    lane = current_lane(root, os.environ.get('ARCHIVE_BLOCK_LANE', ''))
    claims = remote_claims_for(root, args.tag, lane, args.archive)
    # ★ ★★ **★ 护栏①的扩展之二（★ L305 轮新增 ★）：★ 「本车道没有声明」⇒ ★ 自动写一份 ＋ 拒绝归档 ★★★
    #
    # ★ ★★ **★ 为什么【必须这样】（★ 本轮实测的读数 ★）★★：
    #
    #	★ L300 轮把声明机制做出来了、★ 但它是【车道手动跑的一条命令】⇒ ★ ⇒
    #	  ★ **「忘声明」这个洞还在** ⇒ ★ ⇒ **而那正是这道护栏失效的根因** ★★
    #	★ ⇒ ⇒ **⇒ 所以本轮把「声明」变成【默认动作】：★ 归档时若【远端没有本车道的声明】★**
    #	  ★ ⇒ **工具当场自动写一份声明、★ 并拒绝归档** ★★
    #	  ★ ⇒ **⇒ 「忘声明」从【可能发生】变成【当场失败】** ★★
    #
    # ★ ★★ **★ 而【为什么不能「自动写完就继续归档」】★★：
    #	★ 声明必须**先于**归档到达远端、★ 对方才看得见 ⇒ ★ ⇒ **同一笔提交里的声明对方看不见**
    #	  ★ ⇒ ★ ⇒ **⇒ 所以必须【分成两笔】：★ 第一笔声明（先推）、★ 第二笔归档 ★★
    #	  ★ ⇒ ★ ★ **而工具只能保证【第一笔被写出来】⇒ ★ ⇒ 剩下的【提交与推送】必须由车道做** ★★
    #	  ★ ⇒ ★ ⇒ **★ 而这正是本轮要登记的【诚实边界】：★ 工具能保证【声明被写出来】、
    #	    ★ **保证不了【它被推上远端】⇒ ★ ⇒ 而【那一步只有车道能做】 ★★ ★★
    #
    # ★ ★★ **★ 而【为什么不能【硬性前置】（★ 即「没有声明就不许归档」、★ 连自动写都不要 ★）★★：
    #	★ 实测：★ 历史上归档了 **216 块**、★ 而声明册【今天零条】⇒ ★ ⇒
    #	  ★ ⇒ **硬性前置会立刻挡住全部历史用法** ⇒ ★ ⇒ **⇒ 不可行** ★★
    #	★ ⇒ ⇒ **⇒ 而【自动写 ＋ 拒绝】这条：★ 它【不要求历史有声明】、★ 只要求【以后每一次有】 ★★
    #
    # ★ ★★ **★ 而【豁免口】★★：★ `ARCHIVE_BLOCK_ALLOW_MISSING_CLAIM=1` ⇒ ★ 跳过这一步
    #   （★ 沿既有 `ARCHIVE_BLOCK_ALLOW_REMOTE_CLAIM` 的同款形态 ★）
    own_claims = own_claim_rows(root, args.tag, lane)
    if not own_claims and os.environ.get('ARCHIVE_BLOCK_ALLOW_MISSING_CLAIM') != '1':
        written = write_own_claim(root, args.tag, lane,
 f'★ 自动登记（★ 归档前发现远端没有本车道的声明 ★）★')
        print(f"★ ★★ 远端声明册里**没有本车道（★ {lane} ★）对 {args.tag} 的声明** ⇒ ★ "
              f"★ ⇒ ★ **【忘声明】这个洞从【可能发生】变成【当场失败】** ★★", file=sys.stderr)
        print(f"★   已自动写好声明：★ {written} ⇒ ★ **请先把它提交并推送、★ 再重跑归档** ★★",
              file=sys.stderr)
        print(f"★   （★ 声明必须**先于**归档到达远端、★ 对方才看得见 ⇒ ★ ⇒ **同一笔提交里的声明对方看不见** ★）",
              file=sys.stderr)
        print(f"★   ⇒ ★ 若确实不需要声明（★ 例：★ 单车道、★ 无并行归档风险 ★）⇒ ★ "
              f"★ 设 `ARCHIVE_BLOCK_ALLOW_MISSING_CLAIM=1` **显式**豁免 ★★", file=sys.stderr)
        return 1
    if claims:
        lanes = ', '.join(sorted({c[0] for c in claims}))
        print(f"★ ★★ 远端声明册里**有别车道对 {args.tag} 的声明**（★ {lanes} ★）⇒ ★ "
              f"★ 这是**两车道并行归档同一块**的撞车（★ 而归档档里还看不见它 ⇒ ★ "
              f"★ 那正是【时间窗缺口】★）⇒ ⇒ ★ **请让给对方**（★ 或改归档另一块 ★）★★",
              file=sys.stderr)
        for (ln, at, base, note) in claims:
            print(f"★   声明：★ lane={ln} at={at} base={base[:12]} note={note}", file=sys.stderr)
        if os.environ.get('ARCHIVE_BLOCK_ALLOW_REMOTE_CLAIM') == '1':
            print(f"★ ★★ **显式豁免**（★ `ARCHIVE_BLOCK_ALLOW_REMOTE_CLAIM=1` ★）⇒ ★ 继续归档 ★★",
                  file=sys.stderr)
        else:
            return 1

    main_lines = split_lines(read_text(args.main))
    span, count = block_span(main_lines, args.tag)
    if span is None:
        print(f"★ 主档里找不到（或不唯一）块 {args.tag}", file=sys.stderr)
        return 1
    body = block_body(main_lines, span)

    # ★ ★★ **★ L273 轮：★ 「严格边界会吞掉邻居块」的处置 ★★
    #   ★ 默认：**拒绝**（★ 行为不变 ★）＋ ★ **说清根因与下一步** ⇒ ★ 不再是「天书式拒绝」 ★
    #   ★ 显式豁免口：`ARCHIVE_BLOCK_ALLOW_NONSTANDARD_NEIGHBOUR=1` ⇒ ★ **改用宽松口径算后继边界**
    #     ⇒ ★ 只影响「目标块往后到哪儿为止」、★ **不放宽任何校验**（★ 护栏①②③ 全照旧 ★）★★
    swallowed = swallowed_neighbours(main_lines, span, args.tag)
    if swallowed:
        if os.environ.get('ARCHIVE_BLOCK_ALLOW_NONSTANDARD_NEIGHBOUR') == '1':
            canon_span, canon_count = block_span(main_lines, args.tag,
                                                head_re=CANONICAL_BLOCK_HEAD_RE)
            if canon_span is not None:
                span, count = canon_span, canon_count
                body = block_body(main_lines, span)
                swallowed = []
                print("★ ★★ 已**显式豁免**（★ `ARCHIVE_BLOCK_ALLOW_NONSTANDARD_NEIGHBOUR=1` ★）"
                      "⇒ ★ 本次**用第三档口径**算块边界（★ 只影响目标块的后继边界、★ 不放宽任何校验 ★）★",
                      file=sys.stderr)
        if swallowed:
            forms = neighbour_forms(main_lines, swallowed)
            print(f"★ 块 {args.tag} 的**严格边界**会吞掉这些块（★ {swallowed} ★）⇒ ⇒ **拒绝归档**"
                  f"（★ 归档不许把别的块一起搬走 ★）", file=sys.stderr)
            for t, f in forms.items():
                print(f"★   ⇒ ★ 被吞的块 {t} 的段头形态是 {f[:100]!r} ⇒ ★ **严格口径看不见它**"
                      f"（★ 标准形态是 `> ★★★★ **★ {t}（` ★）", file=sys.stderr)
            print("★   ⇒ ★ **下一步（★ 两条路、★ 任选 ★）**：★ ① 把那个块的段头改成**标准形态**"
                  "（★ 本轮不代改 ★）；★ ② 设 `ARCHIVE_BLOCK_ALLOW_NONSTANDARD_NEIGHBOUR=1`"
                  "**显式豁免**（★ 改用宽松口径算后继边界、★ 不放宽任何校验 ★）★", file=sys.stderr)
            return 1

    arc_lines = split_lines(read_text(args.archive))
    if canonical_head_count(arc_lines, args.tag):
        print(f"★ 归档档里已经有 {args.tag} 块 ⇒ 不重复搬", file=sys.stderr)
        return 1

    # ★ ★★ **★ 护栏①：★ 跨车道查重（★ L256/L257 轮实测撞到 ★）★★
    #   ★ ★★ **★ 第 1 步：★ **先 fetch**（★ 复审判出的第 1 条缺陷 ★）★★
    #   ★ 不 fetch ⇒ ★ 拿的是**陈旧引用** ⇒ ★ ⇒ ★ 上游刚归档的那块看不见 ⇒ ★ ⇒ ★ **静默放行** ★
    up = upstream_archive_text(args.archive)
    if up is None:
        # ★ ★★ **★ 本轮修：★ 这里原先只**警告**然后**放行** ⇒ ★ ⇒ **fail open** ★
        #   ★ ★★ 护栏①自己的政策是「取不到上游 ⇒ **拒绝**」（★ 见上面的 fetch 失败分支 ★）
        #   ★ ⇒ ★ ⇒ 这里也必须**一致**：★ 取不到上游那份 ⇒ ★ ⇒ **拒绝归档** ★★
        #   ★ ⇒ ★ ⇒ 否则「护栏①形同虚设」⇒ ★ ⇒ 两车道各搬一次 ⇒ ★ ⇒ 合并后必红 ★
        #   ★ ⇒ ★ ⇒ 显式豁免口与 fetch 失败那条**同一个**（★ `ARCHIVE_BLOCK_ALLOW_STALE_UPSTREAM` ★）★★
        if os.environ.get('ARCHIVE_BLOCK_ALLOW_STALE_UPSTREAM') == '1':
            print(f"★ ★★ 未取到 origin/main 的归档档 ⇒ ★ **显式豁免**"
                  f"（★ `ARCHIVE_BLOCK_ALLOW_STALE_UPSTREAM=1` ★）⇒ ★ 跳过跨车道查重 ★★",
                  file=sys.stderr)
        else:
            print(f"★ ★★ 未取到 origin/main 的归档档 ⇒ ★ **拒绝归档**"
                  f"（★ 跨车道查重不可信 ⇒ ★ 宁可停下 ★）★★\n"
                  f"★   ★ 若确实没有可用上游（★ 非 git 仓／离线 ★）⇒ ★ "
                  f"设 `ARCHIVE_BLOCK_ALLOW_STALE_UPSTREAM=1` **显式**豁免 ★★",
                  file=sys.stderr)
            return 1
    else:
        up_lines = split_lines(up)
        # ★ ⚠️ 用**宽松**口径（★ 复审判出的第 2 条缺陷 ★）：★ 上游那份里若有
        # ★ `> ★★★ **★ L201（` 这种写法 ⇒ ★ 严格口径看不见 ⇒ ★ **假绿** ★
        if canonical_head_count(up_lines, args.tag):
            print(f"★ 上游（origin/main）的归档档里**已经有** {args.tag} 块 ⇒ "
                  f"★ 这是**两车道各归档一次**的撞车 ⇒ ★ 请改用 `adopt`"
                  f"（★ 只删主档正文 ＋ 补指针行 ★）★", file=sys.stderr)
            return 1

    # ★ ---- 先把两份新内容都算出来（★ 还不写 ★）★★
    arc_new, body_start = build_archive_content(arc_lines, body, args.batch_title, args.date)

    # ★ ★★ **★ 主档侧：★ 删正文 ＋ 在指针区末尾补一行【归档指针】★（★ 纯函数、★ 可测 ★）★★
    main_new = build_main_content(main_lines, span, args.tag, args.date, count, body_start)

    # ★ ★★ **★ 护栏②：★ 不丢块不变量（★ 先算后写、★ 两份都过了才落盘 ★）★★
    lost_arc = lost_blocks(arc_lines, arc_new)
    if lost_arc:
        print(f"★ 归档档里这些块**会消失**（★ {lost_arc} ★）⇒ ⇒ **拒绝归档**"
              f"（★ 归档只许追加、★ 一个都不许丢 ★）", file=sys.stderr)
        return 1
    lost_main = lost_blocks(main_lines, main_new, allowed={args.tag})
    if lost_main:
        print(f"★ 主档里这些块**会消失**（★ {lost_main} ★）⇒ ⇒ **拒绝归档**"
              f"（★ 除正在归档的那一块外、★ 一个都不许丢 ★）", file=sys.stderr)
        return 1

    # ★ ★★ **★ 护栏②的落位判据（★ 复审判出的第 3 条缺陷 ★）★★
    #   ★ 原先的护栏②只比「标签集合」⇒ ★ ⇒ 下面两种丢法它**全放行** ★
    #   ★   ① 正文被截断（★ L222 的尾部小节形态 ★）★ ② **整块没进归档档** ★
    #   ★ ⇒ ★ ⇒ ★ 故：★ 归档档里该块必须**恰好一份段头**、★ 且正文**逐字相同** ★★
    n_head = canonical_head_count(arc_new, args.tag)
    if n_head != 1:
        print(f"★ 归档档新内容里 {args.tag} 块有 **{n_head} 份段头**（★ 应恰好 1 份 ★）"
              f"⇒ ⇒ **拒绝归档**（★ 这一块**没落到**归档档里 ★）", file=sys.stderr)
        return 1
    if not archived_body_is(arc_new, args.tag, body):
        print(f"★ 归档档新内容里 {args.tag} 块的正文**与主档那份不一致**"
              f"（★ 截断／丢失 ★）⇒ ⇒ **拒绝归档**", file=sys.stderr)
        return 1

    # ★ ★★ **★ 护栏③：★ 两份都校验过 ⇒ 才落盘；★ 且**跨文件原子** ★★
    #   ★ ★★ **★ 为什么改成跨文件原子（★ 复审判出的第 4 条缺陷 ★）★★：
    #   ★ 原实现是「写归档档 ⇒ 再写主档」⇒ ★ 若第二次写失败 ⇒ ★ **归档档已写、★ 主档没写** ★
    #   ★ ⇒ ★ ⇒ ★ 正好落在「**同一块两处都在**」那个状态（★ 门会红、★ 而正文并不丢 ★）★★
    #   ★ ⇒ ★ ⇒ ★ 故：★ **主档写失败 ⇒ 把归档档回滚**（★ 原内容就在内存里 ★）⇒ ★ 两文件要么都写、★ 要么都没写 ★★
    arc_old = read_text(args.archive)
    arc_written = '\n'.join(arc_new)
    try:
        write_text_atomic(args.archive, arc_written)
    except OSError as e:
        print(f"★ 写归档档失败（★ {e} ★）⇒ ★ 主档**未动**（★ 两文件要么都写、★ 要么都没写 ★）",
              file=sys.stderr)
        return 1
    try:
        write_text_atomic(args.main, '\n'.join(main_new))
    except OSError as e:
        # ★ ★★ **★ 本轮修：★ 回滚必须是**有条件**的 ★★
        #   ★ 原实现**无条件**把内存里那份旧快照写回去 ⇒ ★ ⇒ 若此刻**别的车道**
        #   ★   已经往归档档里**追加**了自己的块 ⇒ ★ ⇒ 这一下把**人家的块回滚没了** ★
        #   ★ ⇒ ★ ⇒ 又是丢块（★ 而且是「看不见的丢」★）★★
        #   ★ ⇒ ★ ⇒ 故：★ **先回读**、★ 只有当归档档**仍是我写的那些字节**时才回滚 ★
        #   ★ ⇒ ★ ⇒ 期间被改过 ⇒ ★ ⇒ **不**覆盖（★ 无脑覆盖＝删别人的数据 ★）★★
        try:
            arc_now = read_text(args.archive)
        except OSError as e2:
            print(f"★ ★★ 写主档失败（★ {e} ★）且**回读归档档也失败**（★ {e2} ★）★★\n"
                  f"★   ★ ⇒ 归档档可能停在中间态 ⇒ ★ **必须手工核对** ★★", file=sys.stderr)
            return 1
        if arc_now != arc_written:
            print(f"★ ★★ 写主档失败（★ {e} ★）⇒ ★ 而归档档**已被别的车道改过**"
                  f"（★ 现在那份不是我写的 ★）★★\n"
                  f"★   ★ ⇒ **不**回滚（★ 无脑回滚会把人家的块**回滚掉** ★）⇒ ★ "
                  f"**必须手工核对**（★ 归档档此刻可能停在中间态 ★）★★", file=sys.stderr)
            return 1
        try:
            write_text_atomic(args.archive, arc_old)
        except OSError as e2:
            print(f"★ ★★ 写主档失败（★ {e} ★）且**回滚归档档也失败**（★ {e2} ★）★★\n"
                  f"★   ★ ⇒ 归档档可能停在中间态 ⇒ ★ **必须手工核对** ★★", file=sys.stderr)
            return 1
        print(f"★ 写主档失败（★ {e} ★）⇒ ★ 已**回滚归档档**（★ 两文件都没变 ★）", file=sys.stderr)
        return 1
    print(f"★ 已归档 {args.tag}（{count} 行）⇒ 归档档 §行 {body_start} 起")
    return 0


def cmd_liveness(args):
    """★ 「归档车道可用性」：★ 报告主档里**默认搬不动**的块 ★

    ★ ★★ **★ 为什么要有这个子命令（★ L273 轮 ★）★★：
    ★ 「归档车道可用」这件事原先**没有任何门在看** ⇒ ★ ⇒ 它静默恶化时没人知道 ★
    ★ ⇒ ★ ⇒ 本子命令把「卡住」变成**可列举、可登记、可回归**的事实 ★
    ★ ⇒ ★ ★ 而判据**只用工具自己的实现**（★ 不造第二份 ★）★★
    """
    lines = split_lines(read_text(args.main))
    strict = []
    for l in lines:
        m = BLOCK_HEAD_RE.match(l)
        if m and m.group(1) not in strict:
            strict.append(m.group(1))
    if not strict:
        print("★ 主档里一个**严格可见**的块都没有 ⇒ ★ 量具失效（★ 门会据此判红 ★）", file=sys.stderr)
        return 2
    bad = unarchivable_blocks(lines)
    print(f"★ liveness：★ 严格可见块 {len(strict)} 个、★ 默认搬不动的 {len(bad)} 个")
    for b in bad:
        print(f"UNARCHIVABLE\t{b['tag']}\t{','.join(b['swallowed'])}")
    for b in bad:
        forms = neighbour_forms(lines, b['swallowed'])
        for t, f in forms.items():
            print(f"FORM\t{b['tag']}\t{t}\t{f[:100]}")
    return 1 if bad else 0


def form_census(lines):
    """返回「这段文字里每一处段头候选」的分类清单（★ 纯函数、★ 只算不写 ★）。

    ★ ★★ **★ 这就是「段头形态归属」的可枚举形式（★ L287 轮 ★）★★
    ★ ★★ **★ 为什么要有它（★ 逐条实测出来的 ★）★★：
    ★ 仓内两份台账里、★ 「宽松口径命中但严格口径不命中」的行**共 8 处** ⇒ ★ 而它们
    ★ **分属两种完全不同的东西**（★ 不分清 ⇒ ★ 就没法处置 ★）：
    ★   ① **真块的非标准形态**（★ 6 处：★ 主档 L280／L270／L269／L267／L264 ＋ 归档档 L201 ★）
    ★      ⇒ ★ 它们**是块**、★ 只是段头写法不标准 ⇒ ★ ⇒ ★ 归谁管、★ 怎么迁、★ 归错因时怎么定位 ★
    ★   ② **散文里的行内提及**（★ 2 处：★ 归档档 §20174／§20769 的 `> ★ **L21（待 owner 拍板）：…` ★）
    ★      ⇒ ★ 它们**根本不是块**、★ 只是正文里提到某个 L 号 ⇒ ★ ⇒ ★ **不该被任何块边界算进去** ★
    ★ ⇒ ★ ⇒ ★ 混在一起的后果（★ 实测 ★）：★ ② 被当成块边界 ⇒ ★ ⇒ ★ **归档把块劈成两半** ★
    ★ ★★ **★ 三档分类（★ 判据与本文件的 `CANONICAL_BLOCK_HEAD_RE` 同源 ★）★★**：
    ★   · `standard`  ⇒ ★ 严格口径命中（★ `> ★★★★ **★ LNNN（` ★）⇒ ★ Go 侧门看得见 ★
    ★   · `variant`   ⇒ ★ 第三档命中、★ 严格口径不命中（★ **真块、★ 非标准形态** ★）
    ★   · `mention`   ⇒ ★ 宽松口径命中、★ 第三档不命中（★ **散文行、★ 不是块** ★）
    ★ ⇒ ★ ⇒ ★ **每一处都给出它的「归属」**：★ 它落在**哪个严格块**的区间里 ★
    ★ ⇒ ★ ⇒ ★ 归属不清的（★ 不在任何严格块区间里 ★）单独标出 ⇒ ★ ★ 这就是「归错因」的定位依据 ★★
    """
    strict_spans = []
    for i, l in enumerate(lines):
        m = BLOCK_HEAD_RE.match(l)
        if not m:
            continue
        span, _ = block_span(lines, m.group(1), BLOCK_HEAD_RE)
        if span is not None and m.group(1) not in [t for t, _, _ in strict_spans]:
            strict_spans.append((m.group(1), span[0], span[1]))

    def owner_of(idx):
        """返回「第 idx 行落在哪个严格块里」（★ 没有 ⇒ None ★）。"""
        best = None
        for tag, s, e in strict_spans:
            if s <= idx < e:
                if best is None or s > best[1]:
                    best = (tag, s, e)
        return best

    out = []
    for i, l in enumerate(lines):
        m = LOOSE_BLOCK_HEAD_RE.match(l)
        if not m:
            continue
        if BLOCK_HEAD_RE.match(l):
            kind = 'standard'
        elif CANONICAL_BLOCK_HEAD_RE.match(l):
            kind = 'variant'
        else:
            kind = 'mention'
        own = owner_of(i)
        out.append({
            'line': i + 1,
            'tag': m.group(1),
            'kind': kind,
            'owner': own[0] if own else '',
            'form': l[:120],
        })
    return out


def cmd_forms(args):
    """★ 「段头形态普查」：★ 把每一处段头候选**分类 + 归属** ★

    ★ ★★ **★ 为什么要有这个子命令（★ L287 轮 ★）★★
    ★ 「非标准段头」这条债的真实成本**不只是「对门不可见」**（★ 逐条实测 ★）：
    ★   ① **归错因**：★ 门红时说的是「L200 块被改」、★ 而真因是 **L201**（★ 它被并进了 L200 的 blob ★）
    ★   ② **清单把两块焊在一起**：★ 真源清单里 L200 那行的行数／sha **覆盖两块** ★
    ★   ③ **修正段头形态有隐藏迁移成本**：★ 上游一旦把 L201 改成标准形态、★ 清单当场失配 ★
    ★   ④ ★★ **归档把块劈成两半**（★ 本轮新发现、★ 最硬的一条 ★）：★
    ★      宽松口径把一行散文当段头 ⇒ ★ 那行成为块边界 ⇒ ★ **前半截进归档档、★ 后半截留在主档** ★
    ★      ⇒ ★ 而护栏**全绿**（★ 两边拿【同一个被截断的 body】去比 ★）⇒ ★ ⇒ **数据静默分裂** ★★
    ★ ⇒ ★ ⇒ ★ 所以「形态归属」必须变成**可枚举、可登记、可回归**的事实 ⇒ ★ ⇒ ★ **本子命令** ★★
    ★ ★★ **★ 输出格式（★ TSV、★ 机器可读 ★）★★**：
    ★   `kind <TAB> line <TAB> tag <TAB> owner <TAB> form` ★
    ★   · `kind`  ＝ `standard` ／ `variant` ／ `mention` ★
    ★   · `owner` ＝ 落进去的那个**严格块**的 L 号（★ 没有 ⇒ 空 ★）★★
    """
    lines = split_lines(read_text(args.file))
    rows = form_census(lines)
    print("kind	line	tag	owner	form")
    for r in rows:
        print(f"{r['kind']}\t{r['line']}\t{r['tag']}\t{r['owner']}\t{r['form']}")
    n_std = sum(1 for r in rows if r['kind'] == 'standard')
    n_var = sum(1 for r in rows if r['kind'] == 'variant')
    n_men = sum(1 for r in rows if r['kind'] == 'mention')
    print(f"★ 形态普查：★ {args.file} ⇒ ★ 标准 {n_std} 处、★ **非标准形态真块 {n_var} 处**、★ "
          f"★ **散文提及 {n_men} 处** ★", file=sys.stderr)
    if n_std == 0:
        print("★ 这份档里一份标准段头都匹配不到 ⇒ ★ 量具失效（★ 别按本读数下结论 ★）", file=sys.stderr)
        return 2
    return 0


def cmd_adopt(args):
    """★ 「收编」：★ 归档档里**已有**该块、★ 而主档里还留着它的正文 ★
    ⇒ ★ 删掉主档正文、★ 按工具的格式补一行【归档指针】 ★

    ★ ★★ **★ 为什么要有这个子命令（★ L256 轮实测撞到 ★）★★：
    ★ 两车道并行归档同一块时 ⇒ ★ 一边把块搬进归档档、★ 另一边**把块留在主档里** ★
    ★ ⇒ ★ 结果是「**同一块正文两处都在**」（★ 内容同哈希、★ 结构是两份 ★）★
    ★ ⇒ ★ 而现有门**全绿**（★ 因为它们只对拍「清单 ↔ 归档档」与「指针行 ↔ 清单」★）★
    ★ ⇒ ★ ⇒ 「归档档里有、主档里也有」这个状态**没人抓** ⇒ ★ **本子命令就是它的处置手段** ★
    ★ ★★ **★ 互斥（★ 本轮修 ★）★★：
    ★ 它也是「读主档 → 改 → 写主档」的**读改写** ⇒ ★ ⇒ 与 `archive` 并发时**互相覆盖** ★
    ★ ⇒ ★ ⇒ 故：★ 与 `archive` **共用同一把锁**（★ 同一个 `<archive>.lock` ★）★★
    """
    try:
        lock_fd = acquire_archive_lock(args.archive)
    except OSError as e:
        print(f"★ 拿不到归档档的互斥锁（★ {e} ★）⇒ ★ **拒绝收编**"
              f"（★ 并发改主档会丢块 ★）", file=sys.stderr)
        return 1
    try:
        return _cmd_adopt_locked(args)
    finally:
        release_archive_lock(lock_fd)


def _cmd_adopt_locked(args):
    """★ `cmd_adopt` 的**临界区本体**（★ 调用方必须**已持锁** ★）。"""
    main_lines = split_lines(read_text(args.main))
    arc_lines = split_lines(read_text(args.archive))

    span, count = block_span(main_lines, args.tag)
    if span is None:
        print(f"★ 主档里找不到（或不唯一）块 {args.tag}", file=sys.stderr)
        return 1
    # ★ ★★ **★ 第三档口径找段头（★ 上游那份可能是非标准写法 ★）★★
    # ★ ★★ **★ 为什么不是宽松口径（★ L287 轮 ★）★★**：
    # ★ 宽松口径会把「**正文里一行散文**」也算成段头 ⇒ ★ ⇒ ★ 于是 `arc_idx` 里
    # ★ 可能**多出一行散文** ⇒ ★ ⇒ ★ `body_start` 指错位置 ⇒ ★ ⇒ ★ **指针行声称的 §行与实测不符**
    # ★ ⇒ ★ ⇒ ★ 而护栏**看不出来**（★ 它比的是「两份内容逐字相同」、★ 而两份都取自同一个错边界 ★）★★
    arc_idx = [i for i, l in enumerate(arc_lines)
               if CANONICAL_BLOCK_HEAD_RE.match(l) and CANONICAL_BLOCK_HEAD_RE.match(l).group(1) == args.tag]
    if not arc_idx:
        print(f"★ 归档档里没有 {args.tag} 块 ⇒ ★ 请先用 `archive` 搬过去", file=sys.stderr)
        return 1
    body_start = arc_idx[0] + 1

    # ★ ★★ **★ 一致性校验（★ 复审判出的第 5 条缺陷 ★）★★
    #   ★ 原实现**不看两份内容是否一致**就删主档正文 ⇒ ★ ⇒ ★ 两车道版本不同 ⇒ ★
    #   ★ ⇒ ★ 「只存在于本地车道的那几行」被**静默丢弃** ⇒ ★ ⇒ ★ 指针行声称的行数还与归档档对不上 ★★
    #   ★ ⇒ ★ ⇒ ★ 故：★ 两份**必须逐字相同**（★ 这是 L256 轮撞车处置的前提 ★）★ ★ 不一致 ⇒ ★ **拒绝**（★ 人工裁决 ★）★★
    arc_span, _ = block_span(arc_lines, args.tag, CANONICAL_BLOCK_HEAD_RE)
    if arc_span is None:
        print(f"★ 归档档里 {args.tag} 块的段头**不唯一** ⇒ ⇒ **拒绝**（★ 需人工裁决 ★）", file=sys.stderr)
        return 1
    if block_body(arc_lines, arc_span) != block_body(main_lines, span):
        print(f"★ 归档档那份与主档那份**内容不一致** ⇒ ⇒ **拒绝**"
              f"（★ 两车道版本不同 ⇒ ★ 需人工裁决、★ 不能静默丢弃一份 ★）", file=sys.stderr)
        return 1

    # ★ ★★ **★ 复用 `build_main_content`（★ 不造第二份实现 ★）★★
    main_new = build_main_content(main_lines, span, args.tag, args.date, count, body_start)
    # ★ ★★ **★ 也过护栏②（★ 不丢块不变量 ★）★★
    lost = lost_blocks(main_lines, main_new, allowed={args.tag})
    if lost:
        print(f"★ 主档里这些块**会消失**（★ {lost} ★）⇒ ⇒ **拒绝**"
              f"（★ 除正在收编的那一块外、★ 一个都不许丢 ★）", file=sys.stderr)
        return 1
    write_text_atomic(args.main, '\n'.join(main_new))
    print(f"★ 已收编 {args.tag}（{count} 行）⇒ 主档正文已删、★ 指针行已留（其 §行 {body_start} 起）")
    return 0


def _selftest_sample_count():
    """数出【本仓里定义的样例个数】（★ **运行时数出**、★ **不写死** ★）。

    ★ ★★ **★ 为什么不能写死 ★**：
    ★   写死就会**漂移**（★ 上一轮加样例⑱、★ 而那句「18 个样例」没跟着改 ⇒ ★ ⇒
    ★   ⇒ **输出里报的是错的数**（★ 而【这个数】是给人看的【量具读数】 ★）★★
    ★   ⇒ ★ ⇒ **⇒ 故：★ 从【源码里数样例标签】★★
    """
    try:
        import inspect
        src = inspect.getsource(_selftest_body) + inspect.getsource(selftest_v2)
    except (OSError, TypeError):
        return 0
    return len(set(re.findall(r'样例([①-⑳]+[\'′]?)', src)))


def selftest(args=None):
    """自测（★ 含本轮真缺陷的复现样例 ★）。"""
    bad = []

    # ★ ★★ **★ 关键：★ 显式豁免「先 fetch」这一步（★ L258 轮 ★）★★
    # ★ 否则临时目录里**没有可用上游** ⇒ ★ 护栏①会在**入口**就拒绝 ⇒ ★
    # ★ ⇒ ★ 而样例⑨／⑨'／⑩ 期望的「拒绝」**照样发生** ⇒ ★ ⇒ ★ **负控打错了护栏** ⇒ ★
    # ★ ⇒ ★ ⇒ ★ **那是一条假绿**（★ 沿 L228 轮「量具也有盲区」的教训 ★）★★
    # ★ ⇒ ★ ⇒ ★ 故：★ 自测**统一显式豁免**、★ 让每个负控**精确**落在它要验的护栏上 ★★
    _old_allow = os.environ.get('ARCHIVE_BLOCK_ALLOW_STALE_UPSTREAM')
    os.environ['ARCHIVE_BLOCK_ALLOW_STALE_UPSTREAM'] = '1'
    # ★ ★★ **★ 而【「本车道没有声明」也要显式豁免】★★（★ L308 轮补 ★）★★
    #   ★ 根因：★ L305 轮把「声明」变成【默认动作】⇒ ★ ⇒ 归档时若【远端没有本车道的声明】★
    #   ★   ⇒ ★ ⇒ **当场自动写一份声明、★ 并拒绝归档**（★ 见 `_cmd_archive_locked` ★）★★
    #   ★ ⇒ ★ ⇒ 而自测在【临时目录】里跑、★ **本车道当然没有声明** ⇒ ★ ⇒ 样例⑤ 被这道门挡住 ⇒ ★ ⇒ **自测红** ★
    #   ★ ⇒ ★ ⇒ **⇒ 所以自测统一显式豁免这一道 ★★（★ 自测测的是【归档机制】、★
    #   ★   而【声明门】有它自己的语义（★ 见 §归档声明 ★）★★
    _old_claim = os.environ.get('ARCHIVE_BLOCK_ALLOW_MISSING_CLAIM')
    os.environ['ARCHIVE_BLOCK_ALLOW_MISSING_CLAIM'] = '1'
    # ★ ★★ **★ 而【还要把 cwd 换成一个【临时 git 仓】】★★（★ L308 轮补 ★）★★
    #   ★ 根因：★ `repo_root()` 是靠【进程 cwd】找仓根的（★ `git rev-parse --show-toplevel` ★）
    #   ★ ⇒ ★ ⇒ 自测在【临时目录】里跑时、★ 它解析到的是【真仓】⇒ ★ ⇒
    #   ★   ⇒ **自测会读到真仓的文件、★ 甚至把声明写进真仓的声明册** ★
    #   ★ ⇒ ★ ⇒ **⇒ 那意味着「跑一次门就把工作树弄脏」⇒ ★ ⇒ 而【那是门自己的副作用】★★
    #   ★ ⇒ ★ ⇒ **⇒ 故：★ 把 cwd 换成一个【临时 git 仓】⇒ ★ ⇒ 真仓【读不到、★ 更写不到】★★
    import tempfile as _tf_sel
    _sel_td = _tf_sel.TemporaryDirectory()
    _sel_cwd0 = os.getcwd()
    try:
        os.chdir(_sel_td.name)
        subprocess.run(['git', 'init', '-q', '-b', 'main', '.'], cwd=_sel_td.name,
                       capture_output=True)
        return _selftest_body(args)
    finally:
        try:
            os.chdir(_sel_cwd0)
        except OSError:
            pass
        _sel_td.cleanup()
        if _old_claim is None:
            os.environ.pop('ARCHIVE_BLOCK_ALLOW_MISSING_CLAIM', None)
        else:
            os.environ['ARCHIVE_BLOCK_ALLOW_MISSING_CLAIM'] = _old_claim
        if _old_allow is None:
            os.environ.pop('ARCHIVE_BLOCK_ALLOW_STALE_UPSTREAM', None)
        else:
            os.environ['ARCHIVE_BLOCK_ALLOW_STALE_UPSTREAM'] = _old_allow


def _selftest_body(args):
    """自测主体（★ 被 `selftest` 包一层、★ 只为统一豁免 fetch ★）。"""
    bad = []

    # ★ 样例①：★ 块内有空行 ＋ 空行之后还有尾部小节（★ L222 的真形态 ★）★★
    lines = split_lines(
        "> ★★★★ **★ L900（★ 段头 ★）\n"
        "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 甲 ★★\n"
        "> ★★★★★ **② ★★ 【★ 小节二 ★】★★**：★★ 乙 ★★\n"
        "\n"
        "> ★★★★★ **③ ★★ 【★ 尾部小节 ★】★★**：★★ 丙 ★★\n"
        "\n"
        "> 【归档指针】L899 块（2026-12-01 轮，3 行正文）已逐字归档于 "
        "`AGENTS-archive-20261031.md`（其 §行 1 起）—— 主档不再重复正文。\n")
    span, count = block_span(lines, 'L900')
    # ★ 口径：★ 含块内空行 ⇒ 段头 ＋ ① ＋ ② ＋ 空行 ＋ ③ ＝ 5 行 ★
    if count != 5:
        bad.append(f"★ 样例①：块行数应为 5（★ 段头 ＋ ① ＋ ② ＋ 空行 ＋ ③ ★）、★ 实测 {count}")
    body = block_body(lines, span)
    if len(body) != 5 or '尾部小节' not in body[4]:
        bad.append("★ 样例①：★ 尾部小节被切掉了 ⇒ 工具复现了本轮那个缺陷")

    # ★ 样例②：★ 用「空行当边界」的错误口径会切掉多少（★ 复现缺陷的指纹 ★）★★
    wrong = 0
    for i, l in enumerate(lines):
        if BLOCK_HEAD_RE.match(l):
            wrong = i
            break
    naive = 0
    for j in range(wrong + 1, len(lines)):
        if lines[j].strip() == '':
            break
        naive += 1
    if naive != 2:
        bad.append(f"★ 样例②：★ 「空行当边界」应切在 2 行处、★ 实测 {naive} ⇒ 复现样例失真")

    # ★ 样例③：★ 块尾空行不算正文 ★
    lines3 = split_lines(
        "> ★★★★ **★ L901（★ 段头 ★）\n"
        "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 甲 ★★\n"
        "\n")
    _, c3 = block_span(lines3, 'L901')
    if c3 != 2:
        bad.append(f"★ 样例③：★ 块尾空行不应计入正文、★ 实测 {c3}")

    # ★ 样例④：★ 段头不唯一 ⇒ 拒绝 ★
    lines4 = split_lines(
        "> ★★★★ **★ L902（★ 段头 ★）\n"
        "> 【归档指针】L901 块（2026-12-01 轮，2 行正文）已逐字归档于 "
        "`AGENTS-archive-20261031.md`（其 §行 1 起）—— 主档不再重复正文。\n"
        "> ★★★★ **★ L902（★ 重复段头 ★）\n")
    s4, c4 = block_span(lines4, 'L902')
    if s4 is not None:
        bad.append("★ 样例④：★ 段头不唯一时应当拒绝、★ 而实测给了区间")

    # ★ 样例⑤：★ 真跑一次 archive、★ 再回读核对「指针行声称的 §行」＝「实测块段头行」★★
    # ★ （★ 本轮当场踩到过这个 1 行偏差：★ 工具自报 23097、★ 实测 23096 ★）★★
    import tempfile
    with tempfile.TemporaryDirectory() as td:
        main_p = os.path.join(td, 'AGENTS.md')
        arc_p = os.path.join(td, 'AGENTS-archive-20261031.md')
        write_text_atomic(main_p, '\n'.join([
            "> ★★★★ **★ L903（★ 段头 ★）",
            "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 甲 ★★",
            "> 【归档指针】L900 块（2026-12-01 轮，4 行正文）已逐字归档于 "
            "`AGENTS-archive-20261031.md`（其 §行 1 起）—— 主档不再重复正文。",
            "",
        ]))
        write_text_atomic(arc_p, '\n'.join([
            "> ★★★★ **★ L900（★ 段头 ★）",
            "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 甲 ★★",
            "",
        ]))
        cmd_archive(argparse.Namespace(
            main=main_p, archive=arc_p, tag='L903',
            batch_title='自测批次', date='2026-12-01'))
        arc5 = split_lines(read_text(arc_p))
        md5 = split_lines(read_text(main_p))
        span5, _ = block_span(arc5, 'L903')
        s5 = span5[0] if span5 else None
        if s5 is None:
            bad.append("★ 样例⑤：★ 归档后归档档里找不到 L903 块")
        else:
            claimed = None
            for l in md5:
                if l.startswith('> 【归档指针】L903 块'):
                    m = re.search(r'§行 (\d+) 起', l)
                    if m:
                        claimed = int(m.group(1))
            if claimed != s5 + 1:
                bad.append(f"★ 样例⑤：★ 指针行声称 §行 {claimed}、★ 而实测块段头在 §行 {s5 + 1} ⇒ ★ 差 {claimed - (s5 + 1)} 行 ★")
        # ★ 指针行必须落在**指针区末尾**（★ 而不是 R 索引区中间 ★）★★
        ptr_idx = [i for i, l in enumerate(md5) if l.startswith('> 【归档指针】')]
        if len(ptr_idx) != 2 or ptr_idx[1] != ptr_idx[0] + 1:
            bad.append(f"★ 样例⑤：★ 指针行没落在指针区末尾（★ 下标 {ptr_idx} ★）")

    for b in bad:
        print(b)
    if bad:
        return 1
    # ★ ★★ 样例⑥：★ 非法 UTF-8 字节**逐字往返**（★ 本轮真踩到 ★）★★
    # ★ 起因：★ shell 变量展开把非 ASCII 字节变成 surrogate ⇒ ★ 读档时抛异常 ★
    # ★ ⇒ ★ 而写档用 `open(path, 'w')` ⇒ ★ **先截断** ⇒ ★ **6MB 归档档清成 0 字节** ★
    import tempfile as _tf
    with _tf.TemporaryDirectory() as td:
        p = os.path.join(td, 'bad.md')
        raw = b'# head\n\xbc\x9a tail\n'
        with open(p, 'wb') as f:
            f.write(raw)
        text = read_text(p)
        out = os.path.join(td, 'out.md')
        write_text_atomic(out, text)
        with open(out, 'rb') as f:
            got = f.read()
        if got != raw:
            print(f"★ 样例⑥失败：★ 非法字节**没有逐字往返**（★ 原 {raw!r} ／ ★ 实得 {got!r} ★）")
            return 1
        print("★ 样例⑥通过：★ 非法 UTF-8 字节**逐字往返**（★ 不抛异常、★ 不丢字节 ★）")

    # ★ ★★ 样例⑦：★ 原子写：★ **写失败时原文件毫发无损**（★ 数据丢失防线 ★）★★
    with _tf.TemporaryDirectory() as td:
        p = os.path.join(td, 'keep.md')
        with open(p, 'w', encoding='utf-8') as f:
            f.write('原内容\n')
        before = open(p, 'rb').read()
        # ★ 造一个「写不进去」的目标：★ 目录不存在 ⇒ ★ `open(tmp, 'w')` 直接抛 ★
        bad = os.path.join(td, 'no-such-dir', 'x.md')
        try:
            write_text_atomic(bad, '新内容\n')
            print("★ 样例⑦失败：★ 写失败时**居然没抛异常**")
            return 1
        except OSError:
            pass
        after = open(p, 'rb').read()
        if after != before:
            print("★ 样例⑦失败：★ 写失败后**别的文件被改了**（★ 原子性没守住 ★）")
            return 1
        print("★ 样例⑦通过：★ 写失败时**原文件毫发无损**（★ 原子写守住 ★）")

    # ★ ★★ 样例⑧：★ `adopt`：★ 归档档已有该块、★ 主档里还有正文 ⇒ ★ 删主档正文 ＋ 补指针行 ★★
    with _tf.TemporaryDirectory() as td:
        main_p = os.path.join(td, 'AGENTS.md')
        arc_p = os.path.join(td, 'AGENTS-archive-20261031.md')
        write_text_atomic(main_p, '\n'.join([
            "> ★★★★ **★ L905（★ 段头 ★）",
            "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 甲 ★★",
            "> 【归档指针】L900 块（2026-12-01 轮，2 行正文）已逐字归档于 "
            "`AGENTS-archive-20261031.md`（其 §行 1 起）—— 主档不再重复正文。",
            "",
        ]))
        write_text_atomic(arc_p, '\n'.join([
            "> ★★★★ **★ L905（★ 段头 ★）",
            "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 甲 ★★",
            "",
        ]))
        rc = cmd_adopt(argparse.Namespace(main=main_p, archive=arc_p, tag='L905',
                                           date='2026-12-01'))
        if rc != 0:
            print("★ 样例⑧失败：★ adopt 退出码非 0")
            return 1
        got = read_text(main_p)
        if '★ L905（' in got:
            print("★ 样例⑧失败：★ adopt 之后**主档里还有那段正文**")
            return 1
        if '【归档指针】L905 块' not in got:
            print("★ 样例⑧失败：★ adopt 之后**没留指针行**")
            return 1
        print("★ 样例⑧通过：★ adopt 删掉主档正文 ＋ 留【归档指针】行（★ 段头行号回读归档档 ★）")

    # ★ ★★ **★ 样例⑨：★ 不丢块不变量（★ 负控 ＋ 变异自证 ★）★★
    #   ★ 负控：★ 把「算新内容」这一步**注入一个会丢块的算错** ⇒ ★ 门必须**拒绝** ⇒ ★ 且**两个文件都一字未动** ★
    #   ★ ⇒ ★ 这才是「不变量有牙齿」的证明（★ 光测纯函数不够 ★）
    with _tf.TemporaryDirectory() as td:
        main_p = os.path.join(td, 'AGENTS.md')
        arc_p = os.path.join(td, 'AGENTS-archive-20261031.md')
        write_text_atomic(main_p, '\n'.join([
            "> ★★★★ **★ L907（★ 段头 ★）",
            "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 甲 ★★",
            "",
        ]))
        write_text_atomic(arc_p, '\n'.join([
            "> ★★★★ **★ L906（★ 段头 ★）",
            "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 乙 ★★",
            "",
        ]))
        before_main = open(main_p, 'rb').read()
        before_arc = open(arc_p, 'rb').read()

        # ★ 纯函数本身：★ 旧档有 L906、★ 新档没有 ⇒ ★ 应当报出来 ★
        lost = lost_blocks(split_lines(read_text(arc_p)),
                           split_lines(read_text(arc_p))[:0])
        if lost != ['L906']:
            print(f"★ 样例⑨失败：★ `lost_blocks` 应当报出 ['L906']、★ 实测 {lost}")
            return 1

        # ★ ★★ **★ 变异自证：★ 注入一个「会丢 L906」的算错 ★★ ★
        orig_build = globals()['build_archive_content']

        def buggy_build(arc_lines, body, batch_title, date):
            new, start = orig_build(arc_lines, body, batch_title, date)
            return [l for l in new if '★ L906（' not in l], start

        globals()['build_archive_content'] = buggy_build
        try:
            rc = cmd_archive(argparse.Namespace(
                main=main_p, archive=arc_p, tag='L907',
                batch_title='自测批次', date='2026-12-01'))
        finally:
            globals()['build_archive_content'] = orig_build
        if rc == 0:
            print("★ 样例⑨失败：★ 注入「会丢块」的算错后、★ 归档**居然成功了**")
            return 1
        if open(main_p, 'rb').read() != before_main or open(arc_p, 'rb').read() != before_arc:
            print("★ 样例⑨失败：★ 拒绝归档后、★ **文件还是被改了**（★ 不变量没守住 ★）")
            return 1
        print("★ 样例⑨通过：★ 注入「会丢块」的算错 ⇒ ★ 归档**被拒** ＋ **两个文件都一字未动** ★")

        # ★ ★★ **★ 样例⑨'：★ **主档侧**也要有牙齿（★ 负控 ＋ 变异自证 ★）★★
        #   ★ 注入一个「把主档里**另一块**也删掉」的算错 ⇒ ★ 门必须**拒绝** ★
        with _tf.TemporaryDirectory() as td2:
            main_p2 = os.path.join(td2, 'AGENTS.md')
            arc_p2 = os.path.join(td2, 'AGENTS-archive-20261031.md')
            write_text_atomic(main_p2, '\n'.join([
                "> ★★★★ **★ L911（★ 段头 ★）",
                "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 甲 ★★",
                "> ★★★★ **★ L912（★ 段头 ★）",
                "> ★★★★★ **① ★★ 【★ 小节二 ★】★★**：★★ 乙 ★★",
                "",
            ]))
            write_text_atomic(arc_p2, '\n'.join([
                "> ★★★★ **★ L906（★ 段头 ★）",
                "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 乙 ★★",
                "",
            ]))
            before_main2 = open(main_p2, 'rb').read()
            before_arc2 = open(arc_p2, 'rb').read()
            orig_main = globals()['build_main_content']

            def buggy_main(main_lines, span, tag, date, count, body_start):
                out = orig_main(main_lines, span, tag, date, count, body_start)
                return [l for l in out if '★ L912（' not in l]

            globals()['build_main_content'] = buggy_main
            try:
                rc = cmd_archive(argparse.Namespace(
                    main=main_p2, archive=arc_p2, tag='L911',
                    batch_title='自测批次', date='2026-12-01'))
            finally:
                globals()['build_main_content'] = orig_main
            if rc == 0:
                print("★ 样例⑨'失败：★ 注入「主档侧会丢块」的算错后、★ 归档**居然成功了**")
                return 1
            if open(main_p2, 'rb').read() != before_main2 or open(arc_p2, 'rb').read() != before_arc2:
                print("★ 样例⑨'失败：★ 拒绝归档后、★ **文件还是被改了**")
                return 1
            print("★ 样例⑨'通过：★ 主档侧注入「会丢块」的算错 ⇒ ★ 归档**被拒** ＋ **两个文件都一字未动** ★")

    # ★ ★★ **★ 样例⑩：★ 跨车道查重（★ 两车道各归档一次 ⇒ 合并后必红 ★）★★
    with _tf.TemporaryDirectory() as td:
        main_p = os.path.join(td, 'AGENTS.md')
        arc_p = os.path.join(td, 'AGENTS-archive-20261031.md')
        # ★ 上游那份（origin/main）：★ **已经有** L908 ⇒ ★ 而**本地**那份**还没有** ⇒ ★ 正是撞车形态 ★
        # ★ ⚠️ 注意：★ L908 **只能**出现在「上游那份」里（★ 提交进 git 的那份 ★）★
        # ★   若它也出现在本地文件里 ⇒ ★ 触发的是「本地已有 ⇒ 不重复搬」⇒ ★ **跨车道检查根本没跑到** ★
        # ★   ⇒ ★ **那是一条假绿**（★ 本轮当场踩到过一次 ★）★★
        arc_up = '\n'.join([
            "> ★★★★ **★ L908（★ 段头 ★）",
            "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 丙 ★★",
            "",
        ])
        arc_local = '\n'.join([
            "> ★★★★ **★ L906（★ 段头 ★）",
            "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 乙 ★★",
            "",
        ])
        write_text_atomic(arc_p, arc_up)
        write_text_atomic(main_p, '\n'.join([
            "> ★★★★ **★ L908（★ 段头 ★）",
            "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 丙 ★★",
            "",
        ]))
        # ★ 造一个假的「上游」：★ refs/remotes/origin/main 指向当前提交 ★
        for cmd in (['git', 'init', '-q'],
                    ['git', '-c', 'user.email=t@t', '-c', 'user.name=t', 'add', '-A'],
                    ['git', '-c', 'user.email=t@t', '-c', 'user.name=t', 'commit', '-q', '-m', 'x'],
                    ['git', 'update-ref', 'refs/remotes/origin/main', 'HEAD']):
            r = subprocess.run(cmd, cwd=td, capture_output=True)
            if r.returncode != 0:
                print(f"★ 样例⑩失败：★ 造不出假上游（★ {cmd} ★）：{r.stderr!r}")
                return 1
        # ★ ★★ **★ 关键一步：★ 把本地那份换成「**没有** L908」的版本 ★★ ★
        #   （★ 这才是真实形态：★ 上游已归档、★ 本车道的工作树还没归档 ★）
        write_text_atomic(arc_p, arc_local)
        if '★ L908（' in read_text(arc_p):
            print("★ 样例⑩失败：★ 本地那份里**还有** L908 ⇒ ★ 测的就不是跨车道检查了")
            return 1
        before_main = open(main_p, 'rb').read()
        before_arc = open(arc_p, 'rb').read()
        rc = cmd_archive(argparse.Namespace(
            main=main_p, archive=arc_p, tag='L908',
            batch_title='自测批次', date='2026-12-01'))
        if rc == 0:
            print("★ 样例⑩失败：★ 上游**已有**该块时、★ 归档**居然成功了**")
            return 1
        if open(main_p, 'rb').read() != before_main or open(arc_p, 'rb').read() != before_arc:
            print("★ 样例⑩失败：★ 拒绝归档后、★ **文件还是被改了**")
            return 1
        print("★ 样例⑩通过：★ 上游已有该块 ⇒ ★ 归档**被拒** ＋ **两个文件都一字未动** ★")

    # ★ ★★ **★ L258 轮新增的 ⑪–⑯（★ 逐条钉死独立复审判出的 5 条缺陷 ★）★★
    if not selftest_v2():
        return 1

    print(f"★ selftest 全绿（★ {_selftest_sample_count()} 个样例、★ 含本轮真缺陷的复现与 archive 回读 ＋ 非法字节往返 ＋ 原子写 ＋ adopt ＋ 不丢块不变量 ＋ 跨车道查重 ＋ **陈旧引用 ＋ 正文截断 ＋ 整块丢失 ＋ 写失败回滚 ＋ adopt 不一致 ＋ 非标准写法 ＋ **非标准段头邻居块**（★ 默认拒绝 ＋ 诊断 ＋ 显式豁免口 ★）★★）")
    return 0


# -*- coding: utf-8 -*-
"""L258 轮 · 新增负控（★ 逐条钉死独立复审判出的 5 条缺陷 ★）。

★ ★★ **★ 为什么要新增这些样例（★ 本轮最要紧的一件事 ★）★★：
★ 独立复审（★ verifier ★）判本轮实现 **FAIL** ⇒ ★ 给出 **5 条可复现的缺陷** ★
★ ⇒ ★ ⇒ ★ 而其中 **4 条是「假绿 / 静默放行 / 数据丢失」** ⇒ ★
★ ⇒ ★ ⇒ ★ 故：★ 每条缺陷都必须有**一个会失败在它上面**的负控 ⇒ ★
★ ⇒ ★ ⇒ ★ **不然下一轮就没人知道它被修过**（★ 沿 L228 轮「量具也有盲区」的教训 ★）★★
"""


def _git(args, cwd, env=None):
    """跑一条 git 命令（★ 返回 (rc, stdout, stderr) ★）。

    ★ ★★ **★ 而【env】是给【临时 index】那条链用的**（★ `GIT_INDEX_FILE` ★）★★
    ★ ⇒ ★ 不传时行为与从前**逐字相同**（★ 免得动到别的调用点 ★）★★
    """
    r = subprocess.run(['git'] + args, cwd=cwd, capture_output=True, env=env)
    return (r.returncode,
            r.stdout.decode('utf-8', 'replace'),
            r.stderr.decode('utf-8', 'replace'))


def _block_lines(tag, tail='丙'):
    """造一个「标准写法」的块（★ 段头 ＋ 两行正文 ★）。"""
    return [
        f"> ★★★★ **★ {tag}（★ 段头 ★）",
        f"> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 甲 ★★",
        f"> ★★★★★ **② ★★ 【★ 小节二 ★】★★**：★★ {tail} ★★",
        "",
    ]


def selftest_v2():
    """L258 轮新增负控（★ ⑪–⑯ ★）。返回 True＝全绿。"""
    import tempfile as _tf
    ok = True

    def fail(msg):
        nonlocal ok
        ok = False
        print(f"★ ★★ 失败：★ {msg} ★★")

    # ═══ ★ ★★ **★ 样例⑪：★ 陈旧 `origin/main` ⇒ ★ 旧行为**放行**、★ fetch 后**拒绝** ★★ ★★★
    # ★ ★★ **★ 这是复审的**头号缺陷**（★ 护栏①读陈旧引用、★ 从不 fetch ★）★★
    with _tf.TemporaryDirectory() as td:
        origin = os.path.join(td, 'origin.git')
        laneB = os.path.join(td, 'laneB')
        laneA = os.path.join(td, 'laneA')
        if _git(['init', '--bare', '-q', origin], td)[0] != 0:
            fail('样例⑪：造不出裸 origin 仓')
            return False
        # ★ ★★ **★ 而【裸仓的 HEAD 必须指向【真要推的那条分支】】★★（★ L308 轮修 ★）★★
        #   ★ 根因：★ `git init --bare` 建的 HEAD 指向 **refs/heads/master**（★ 本机没设
        #   ★   `init.defaultBranch` ★）⇒ ★ ⇒ 而下面 laneB 推的是 **`main`** ⇒ ★ ⇒
        #   ★   ⇒ **`git clone` 检出的是【不存在的 master】⇒ ★ ⇒ clone 出来是【空工作树】** ★
        #   ★ ⇒ ★ ⇒ **⇒ 后续 `laneA/AGENTS.md` 不存在 ⇒ ★ ⇒ 自测在这一步【抛 FileNotFoundError】** ★
        #   ★ ⇒ ★ ⇒ **⇒ 所以这里把裸仓的 HEAD 对齐到 main（★ 与推送目标同名 ★）★★
        if _git(['symbolic-ref', 'HEAD', 'refs/heads/main'], origin)[0] != 0:
            fail('样例⑪：裸 origin 仓的 HEAD 对齐到 main 失败')
            return False
        os.makedirs(laneB)
        _git(['init', '-q'], laneB)
        _git(['config', 'user.email', 't@t'], laneB)
        _git(['config', 'user.name', 't'], laneB)
        write_text_atomic(os.path.join(laneB, 'AGENTS.md'), '\n'.join(_block_lines('L900')))
        write_text_atomic(os.path.join(laneB, 'AGENTS-archive-20261031.md'),
                          '\n'.join(_block_lines('L906', '乙')))
        _git(['add', '-A'], laneB)
        _git(['commit', '-q', '-m', 'init'], laneB)
        _git(['remote', 'add', 'origin', origin], laneB)
        _git(['push', '-q', 'origin', 'HEAD:main'], laneB)
        # ★ laneA：★ clone ⇒ 此刻它的 `origin/main` 停在 init 提交 ★
        if _git(['clone', '-q', origin, laneA], td)[0] != 0:
            fail('样例⑪：clone 失败')
            return False
        # ★ laneB 把 L900 归档并推上去 ⇒ ★ 而 laneA **不 fetch** ⇒ ★ 它的引用是**陈旧的** ★
        rc = cmd_archive(argparse.Namespace(
            main=os.path.join(laneB, 'AGENTS.md'),
            archive=os.path.join(laneB, 'AGENTS-archive-20261031.md'),
            tag='L900', batch_title='自测批次', date='2026-12-01'))
        if rc != 0:
            fail(f'样例⑪：laneB 归档 L900 应当成功（★ 实测 rc={rc} ★）')
            return False
        _git(['add', '-A'], laneB)
        _git(['commit', '-q', '-m', 'archive L900'], laneB)
        _git(['push', '-q', 'origin', 'HEAD:main'], laneB)
        # ★ ★★ **★ 变体 1：★ **不 fetch**（★ 模拟修复前的行为 ★）⇒ ★ 应当**放行** ★★
        orig_fetch = globals()['upstream_fetch']

        def no_fetch(archive_path):
            return True, '★ 假装 fetch 过（★ 其实没动 ref ★）'

        globals()['upstream_fetch'] = no_fetch
        try:
            rc_stale = cmd_archive(argparse.Namespace(
                main=os.path.join(laneA, 'AGENTS.md'),
                archive=os.path.join(laneA, 'AGENTS-archive-20261031.md'),
                tag='L900', batch_title='自测批次', date='2026-12-01'))
        finally:
            globals()['upstream_fetch'] = orig_fetch
        if rc_stale != 0:
            fail(f'样例⑪：**不 fetch** 时应当**放行**（★ 陈旧引用的旧行为 ★）、★ 实测 rc={rc_stale}')
            return False
        print("★ 样例⑪（前半）：★ 陈旧引用下**旧行为确实放行**（★ 复审说的假绿、★ 已复现 ★）")
        # ★ 恢复 laneA 的工作树（★ 上面那次放行真的写了文件 ★）
        _git(['checkout', '--', '.'], laneA)
        # ★ ★★ **★ 变体 2：★ **真 fetch** ⇒ ★ 应当**拒绝**（★ 这就是本轮修掉的那条 ★）★★
        before_main = open(os.path.join(laneA, 'AGENTS.md'), 'rb').read()
        before_arc = open(os.path.join(laneA, 'AGENTS-archive-20261031.md'), 'rb').read()
        rc_fresh = cmd_archive(argparse.Namespace(
            main=os.path.join(laneA, 'AGENTS.md'),
            archive=os.path.join(laneA, 'AGENTS-archive-20261031.md'),
            tag='L900', batch_title='自测批次', date='2026-12-01'))
        if rc_fresh == 0:
            fail('样例⑪：fetch 之后、上游已有该块 ⇒ ★ 归档**居然成功了**（★ 假绿 ★）')
            return False
        if (open(os.path.join(laneA, 'AGENTS.md'), 'rb').read() != before_main
                or open(os.path.join(laneA, 'AGENTS-archive-20261031.md'), 'rb').read() != before_arc):
            fail('样例⑪：拒绝归档后、★ **文件还是被改了**')
            return False
        print("★ 样例⑪通过：★ fetch 后**拒绝**跨车道撞车 ＋ **两个文件都一字未动** ★")

    # ═══ ★ ★★ **★ 样例⑫：★ 正文被截断 ⇒ ★ 护栏②的内容不变量必须拒绝 ★★ ★★★
    with _tf.TemporaryDirectory() as td:
        main_p = os.path.join(td, 'AGENTS.md')
        arc_p = os.path.join(td, 'AGENTS-archive-20261031.md')
        write_text_atomic(main_p, '\n'.join(_block_lines('L920')))
        write_text_atomic(arc_p, '\n'.join(_block_lines('L906', '乙')))
        before_main = open(main_p, 'rb').read()
        before_arc = open(arc_p, 'rb').read()
        orig = globals()['build_archive_content']

        def truncate(arc_lines, body, batch_title, date):
            new, start = orig(arc_lines, body, batch_title, date)
            return new[:-2] + [''], start  # ★ 砍掉正文最后一行（★ L222 的尾部小节形态 ★）

        globals()['build_archive_content'] = truncate
        try:
            rc = cmd_archive(argparse.Namespace(
                main=main_p, archive=arc_p, tag='L920',
                batch_title='自测批次', date='2026-12-01'))
        finally:
            globals()['build_archive_content'] = orig
        if rc == 0:
            fail('样例⑫：正文被截断时、★ 归档**居然成功了**（★ 尾部小节会永久丢失 ★）')
            return False
        if open(main_p, 'rb').read() != before_main or open(arc_p, 'rb').read() != before_arc:
            fail('样例⑫：拒绝归档后、★ **文件还是被改了**')
            return False
        print("★ 样例⑫通过：★ 正文被截断 ⇒ ★ 归档**被拒** ＋ **两个文件都一字未动** ★")

    # ═══ ★ ★★ **★ 样例⑬：★ 整块没进归档档 ⇒ ★ 落位判据必须拒绝 ★★ ★★★
    with _tf.TemporaryDirectory() as td:
        main_p = os.path.join(td, 'AGENTS.md')
        arc_p = os.path.join(td, 'AGENTS-archive-20261031.md')
        write_text_atomic(main_p, '\n'.join(_block_lines('L921')))
        write_text_atomic(arc_p, '\n'.join(_block_lines('L906', '乙')))
        before_main = open(main_p, 'rb').read()
        before_arc = open(arc_p, 'rb').read()
        orig = globals()['build_archive_content']

        def drop_all(arc_lines, body, batch_title, date):
            batch_lines = [f"# 追加：**{date} {batch_title}**", ""]
            arc_base = arc_lines[:-1] if arc_lines and arc_lines[-1] == '' else arc_lines[:]
            return arc_base + batch_lines + [''], len(arc_base) + len(batch_lines) + 1

        globals()['build_archive_content'] = drop_all
        try:
            rc = cmd_archive(argparse.Namespace(
                main=main_p, archive=arc_p, tag='L921',
                batch_title='自测批次', date='2026-12-01'))
        finally:
            globals()['build_archive_content'] = orig
        if rc == 0:
            fail('样例⑬：整块没进归档档时、★ 归档**居然成功了**（★ 该块会彻底消失 ★）')
            return False
        if open(main_p, 'rb').read() != before_main or open(arc_p, 'rb').read() != before_arc:
            fail('样例⑬：拒绝归档后、★ **文件还是被改了**')
            return False
        print("★ 样例⑬通过：★ 整块没落进归档档 ⇒ ★ 归档**被拒** ＋ **两个文件都一字未动** ★")

    # ═══ ★ ★★ **★ 样例⑭：★ 主档写失败 ⇒ ★ 归档档必须**回滚**（★ 两文件要么都写、★ 要么都没写 ★）★★ ★★★
    with _tf.TemporaryDirectory() as td:
        main_dir = os.path.join(td, 'main')
        arc_dir = os.path.join(td, 'arc')
        os.makedirs(main_dir)
        os.makedirs(arc_dir)
        main_p = os.path.join(main_dir, 'AGENTS.md')
        arc_p = os.path.join(arc_dir, 'AGENTS-archive-20261031.md')
        write_text_atomic(main_p, '\n'.join(_block_lines('L922')))
        write_text_atomic(arc_p, '\n'.join(_block_lines('L906', '乙')))
        before_main = open(main_p, 'rb').read()
        before_arc = open(arc_p, 'rb').read()
        # ★ ★★ **★ 为何不用 `chmod 500`（★ L271 轮改的 ★）★★：
        # ★ `chmod 500` 只对**非 root** 有效 ⇒ ★ 而 CI 载体**可能以 root 跑** ⇒ ★
        # ★ ⇒ ★ 那时写**根本不会失败** ⇒ ★ ⇒ ★ 样例会**假红**（★ 红在一个不存在的缺陷上 ★）★★
        # ★ ⇒ ★ ⇒ ★ 故改为**定向注入**：★ 只让「写主档」这一步抛 `OSError` ⇒ ★
        # ★ ⇒ ★ 与 uid、★ 与平台、★ 与 umask **全无关** ⇒ ★ ⇒ ★ **载体稳定** ★★
        # ★ ⇒ ★ 而「真实写失败」那条路径由 `write_text_atomic` 自己保证（★ 样例⑦覆盖原子性 ★）★★
        orig_write = globals()['write_text_atomic']

        def fail_on_main(path, text):
            if os.path.abspath(path) == os.path.abspath(main_p):
                raise OSError(13, 'Permission denied', path)
            return orig_write(path, text)

        globals()['write_text_atomic'] = fail_on_main
        try:
            rc = cmd_archive(argparse.Namespace(
                main=main_p, archive=arc_p, tag='L922',
                batch_title='自测批次', date='2026-12-01'))
        finally:
            globals()['write_text_atomic'] = orig_write
        if rc == 0:
            fail('样例⑭：主档写失败时、★ 归档**居然报成功**')
            return False
        if open(arc_p, 'rb').read() != before_arc:
            fail('样例⑭：主档写失败后、★ **归档档没回滚**（★ 停在中间态 ★）')
            return False
        if open(main_p, 'rb').read() != before_main:
            fail('样例⑭：主档写失败后、★ 主档**还是被改了**')
            return False
        print("★ 样例⑭通过：★ 主档写失败 ⇒ ★ 归档档**已回滚** ＋ 两文件**都没变** ★")

    # ═══ ★ ★★ **★ 样例⑮：★ `adopt` 两份内容不一致 ⇒ ★ 必须拒绝（★ 不许静默丢弃一份 ★）★★ ★★★
    with _tf.TemporaryDirectory() as td:
        main_p = os.path.join(td, 'AGENTS.md')
        arc_p = os.path.join(td, 'AGENTS-archive-20261031.md')
        write_text_atomic(main_p, '\n'.join(_block_lines('L923', '丁')))
        write_text_atomic(arc_p, '\n'.join(_block_lines('L923', '戊')))
        before_main = open(main_p, 'rb').read()
        rc = cmd_adopt(argparse.Namespace(
            main=main_p, archive=arc_p, tag='L923', date='2026-12-01'))
        if rc == 0:
            fail('样例⑮：两份内容不一致时、★ `adopt` **居然成功了**（★ 静默丢弃一份 ★）')
            return False
        if open(main_p, 'rb').read() != before_main:
            fail('样例⑮：拒绝后、★ 主档**还是被改了**')
            return False
        print("★ 样例⑮通过：★ `adopt` 两份不一致 ⇒ ★ **被拒** ＋ 主档**一字未动** ★")

    # ═══ ★ ★★ **★ 样例⑯：★ 上游那份用**非标准写法**（★ 3 星变体 ★）⇒ ★ 护栏①必须检出 ★★ ★★★
    with _tf.TemporaryDirectory() as td:
        main_p = os.path.join(td, 'AGENTS.md')
        arc_p = os.path.join(td, 'AGENTS-archive-20261031.md')
        # ★ 上游那份里 L908 的段头是 `> ★★★ **★ L908（`（★ 仓内真实先例：★ L201 ★）★★
        arc_up = '\n'.join([
            "> ★★★ **★ L908（★ 段头 ★）",
            "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 丙 ★★",
            "",
        ])
        arc_local = '\n'.join(_block_lines('L906', '乙'))
        write_text_atomic(arc_p, arc_up)
        write_text_atomic(main_p, '\n'.join(_block_lines('L908', '丙')))
        for cmd in (['git', 'init', '-q'],
                    ['git', '-c', 'user.email=t@t', '-c', 'user.name=t', 'add', '-A'],
                    ['git', '-c', 'user.email=t@t', '-c', 'user.name=t', 'commit', '-q', '-m', 'x'],
                    ['git', 'update-ref', 'refs/remotes/origin/main', 'HEAD']):
            if subprocess.run(cmd, cwd=td, capture_output=True).returncode != 0:
                fail(f'样例⑯：造不出假上游（★ {cmd} ★）')
                return False
        # ★ 本地那份换成「**没有** L908」的版本（★ 上游已归档、★ 本车道还没 ★）
        write_text_atomic(arc_p, arc_local)
        before_main = open(main_p, 'rb').read()
        before_arc = open(arc_p, 'rb').read()
        rc = cmd_archive(argparse.Namespace(
            main=main_p, archive=arc_p, tag='L908',
            batch_title='自测批次', date='2026-12-01'))
        if rc == 0:
            fail('样例⑯：上游那份用**非标准写法**时、★ 归档**居然成功了**（★ 假绿 ★）')
            return False
        if open(main_p, 'rb').read() != before_main or open(arc_p, 'rb').read() != before_arc:
            fail('样例⑯：拒绝归档后、★ **文件还是被改了**')
            return False
        print("★ 样例⑯通过：★ 上游用**非标准写法** ⇒ ★ 护栏①**照样检出** ＋ 两文件**一字未动** ★")

    # ═══ ★ ★★ **★ 样例⑰：★ 严格边界会吞掉「非标准段头」的邻居块 ⇒ ★ 默认拒绝 ＋ 说清根因 ＋ 显式豁免口可用 ★★ ★★★
    # ★ ★★ **★ 这是 L273 轮实测到的真形态（★ 上游的 2 星段头块 ★）★★
    with _tf.TemporaryDirectory() as td:
        main_p = os.path.join(td, 'AGENTS.md')
        arc_p = os.path.join(td, 'AGENTS-archive-20261031.md')
        # ★ 目标块 L930（★ 标准写法 ★）后面紧跟一个 **2 星形态** 的块 L931（★ 非标准 ★）★★
        main_lines = _block_lines('L930') + [
            "> ★★★★ **L931（★ 段头 ★）",
            "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 乙 ★★",
            "",
        ]
        write_text_atomic(main_p, '\n'.join(main_lines))
        write_text_atomic(arc_p, '')
        before_main = open(main_p, 'rb').read()
        before_arc = open(arc_p, 'rb').read()

        # ── ★ ① 默认：★ 拒绝 ＋ 两文件一字未动 ＋ **诊断要说清根因与下一步** ★
        rc = cmd_archive(argparse.Namespace(
            main=main_p, archive=arc_p, tag='L930',
            batch_title='自测批次', date='2026-12-01'))
        if rc == 0:
            fail('样例⑰：严格边界会吞掉邻居块时、★ 归档**居然成功了**（★ 会丢块 ★）')
            return False
        if open(main_p, 'rb').read() != before_main or open(arc_p, 'rb').read() != before_arc:
            fail('样例⑰：拒绝归档后、★ **文件还是被改了**')
            return False
        # ★ 诊断必须**指名**被吞的块、★ 并给出**下一步**（★ 不然操作者无从下手 ★）
        import io as _io
        import contextlib as _ctx
        buf = _io.StringIO()
        with _ctx.redirect_stderr(buf):
            cmd_archive(argparse.Namespace(
                main=main_p, archive=arc_p, tag='L930',
                batch_title='自测批次', date='2026-12-01'))
        diag = buf.getvalue()
        if 'L931' not in diag:
            fail(f'样例⑰：诊断里**没有**指名被吞的块 L931（★ 实测诊断：{diag.strip()[:200]} ★）')
            return False
        if 'ARCHIVE_BLOCK_ALLOW_NONSTANDARD_NEIGHBOUR' not in diag:
            fail('样例⑰：诊断里**没有**给出显式豁免口（★ 操作者无从下手 ★）')
            return False

        # ── ★ ② 量具有牙：★ `unarchivable_blocks` 必须**指名**那个搬不动的块 ★
        bad = unarchivable_blocks(split_lines(read_text(main_p)))
        if not bad or bad[0]['tag'] != 'L930' or 'L931' not in bad[0]['swallowed']:
            fail(f'样例⑰：`unarchivable_blocks` 没指出 L930 会被 L931 吞（★ 实测 {bad} ★）')
            return False

        # ── ★ ③ 显式豁免口：★ 改用宽松口径 ⇒ ★ 搬成功 ＋ **邻居块仍在主档**（★ 没被吞 ★）★★
        os.environ['ARCHIVE_BLOCK_ALLOW_NONSTANDARD_NEIGHBOUR'] = '1'
        try:
            rc = cmd_archive(argparse.Namespace(
                main=main_p, archive=arc_p, tag='L930',
                batch_title='自测批次', date='2026-12-01'))
        finally:
            os.environ.pop('ARCHIVE_BLOCK_ALLOW_NONSTANDARD_NEIGHBOUR', None)
        if rc != 0:
            fail(f'样例⑰：显式豁免后归档**应当成功**（★ 实测 rc={rc} ★）')
            return False
        main_after = split_lines(read_text(main_p))
        if not any('L931（' in l for l in main_after):
            fail('样例⑰：豁免后、★ 邻居块 L931 **从主档消失了**（★ 还是被吞了 ★）')
            return False
        arc_after = split_lines(read_text(arc_p))
        span, count = block_span(arc_after, 'L930')
        if span is None or count != 3:
            fail(f'样例⑰：豁免后、★ 归档档里 L930 的正文**不对**（★ 实测行数 {count} ★）')
            return False
        if any('L931（' in l for l in arc_after):
            fail('样例⑰：豁免后、★ 邻居块 L931 **被搬进了归档档**（★ 还是被吞了 ★）')
            return False
        print("★ 样例⑰通过：★ 严格边界会吞邻居块 ⇒ ★ 默认**拒绝** ＋ 两文件一字未动 ＋ 诊断指名 L931 并给出豁免口 ＋ "
              "豁免后搬成功且 **L931 仍在主档**（★ 没被吞 ★）★")

    # ═══ ★ ★★ **★ 样例⑱：★ 「段头形态归属」三分类判据（★ L287 轮 ★）★★ ★★★
    # ★ ★★ **★ 这是本轮的核心判据（★ 它决定归档会不会把块劈成两半 ★）★★
    star = chr(0x2605)
    # ★ 造一份**四种行**的档：★ 标准段头 ／ 2 星变体 ／ 3 星变体 ／ 散文提及 ★
    census_lines = [
        '> ' + star * 4 + ' **' + star + ' L900（★ 标准形态 ★）',
        '> ' + star * 5 + ' **① ★★ 正文一 ★★',
        '> ' + star * 4 + ' **L901（★ 2 星变体 ★）',
        '> ' + star * 5 + ' **② ★★ 正文二 ★★',
        '> ' + star * 3 + ' **' + star + ' L902（★ 3 星变体 ★）',
        '> ' + star * 5 + ' **③ ★★ 正文三 ★★',
        '> ' + star + ' **L903（待 owner 拍板）**：★ 行内散文提及 ★',
        '> ' + star * 5 + ' **④ ★★ 正文四 ★★',
        '',
    ]
    census = form_census(census_lines)
    by_tag = {}
    for r in census:
        by_tag.setdefault(r['tag'], []).append(r)

    # ── ① 标准段头 ⇒ `standard`（★ Go 侧门看得见 ★）──
    if not by_tag.get('L900') or by_tag['L900'][0]['kind'] != 'standard':
        fail('样例⑱：★ 标准形态的段头**没有**被判成 standard（★ 实测 %s ★）'
             % (by_tag.get('L900'),))
        return False
    # ── ② 2 星变体 ⇒ `variant`（★ 真块、★ 非标准形态 ★）──
    if not by_tag.get('L901') or by_tag['L901'][0]['kind'] != 'variant':
        fail('样例⑱：★ 2 星形态的段头**没有**被判成 variant（★ 实测 %s ★）'
             % (by_tag.get('L901'),))
        return False
    # ── ③ 3 星变体 ⇒ `variant`（★ 同上 ★）──
    if not by_tag.get('L902') or by_tag['L902'][0]['kind'] != 'variant':
        fail('样例⑱：★ 3 星形态的段头**没有**被判成 variant（★ 实测 %s ★）'
             % (by_tag.get('L902'),))
        return False
    # ── ④ 散文提及 ⇒ `mention`（★ **不是块** ★）──
    if not by_tag.get('L903') or by_tag['L903'][0]['kind'] != 'mention':
        fail('样例⑱：★ 散文里的行内提及**没有**被判成 mention（★ 实测 %s ★）'
             % (by_tag.get('L903'),))
        return False
    # ── ⑤ 块标签集合**不得**包含散文提及的那个号（★ 那是「不丢块」不变量的保护对象 ★）──
    if 'L903' in block_tags(census_lines):
        fail('样例⑱：★ 散文提及 L903 **被算成了一个块**（★ 实测标签集合 %s ★）'
             % (sorted(block_tags(census_lines)),))
        return False
    # ── ⑥ 但**真块变体必须在里面**（★ 否则「不丢块」就覆盖不到它们 ★）──
    tags = block_tags(census_lines)
    if 'L901' not in tags or 'L902' not in tags:
        fail('样例⑱：★ 真块变体 L901／L902 **不在**标签集合里（★ 实测 %s ★）'
             % (sorted(tags),))
        return False
    # ── ⑦ 归属：★ 两个变体都落在 L900 的严格区间里（★ 这就是「归错因」的定位依据 ★）──
    for t in ('L901', 'L902'):
        own = by_tag[t][0]['owner']
        if own != 'L900':
            fail('样例⑱：★ 变体 %s 的归属**不是** L900（★ 实测 %r ★）' % (t, own))
            return False
    print('★ 样例⑱通过：★ 三分类判据（★ standard／variant／mention ★）★ 与归属（★ 变体归到 L900 ★）★ '
          '全部正确、★ 且散文提及**不算块**、★ 真块变体**仍被保护** ★')

    return ok


def main(argv):
    ap = argparse.ArgumentParser(description='台账块归档工具')
    sub = ap.add_subparsers(dest='cmd')

    p = sub.add_parser('blocks', help='列出所有块')
    p.add_argument('file')
    p.set_defaults(func=cmd_blocks)

    p = sub.add_parser('extract', help='打印某块正文')
    p.add_argument('file')
    p.add_argument('tag')
    p.set_defaults(func=cmd_extract)

    p = sub.add_parser('manifest', help='输出块真源清单（TSV）')
    p.add_argument('file')
    p.set_defaults(func=cmd_manifest)

    p = sub.add_parser('archive', help='把主档里的一块搬进归档档')
    p.add_argument('main')
    p.add_argument('archive')
    p.add_argument('tag')
    p.add_argument('batch_title')
    p.add_argument('date')
    p.set_defaults(func=cmd_archive)

    p = sub.add_parser('adopt', help='★ 归档档里已有该块、★ 主档里还留着正文 ⇒ 删主档正文 ＋ 补指针行 ★')
    p.add_argument('main')
    p.add_argument('archive')
    p.add_argument('tag')
    p.add_argument('date')
    p.set_defaults(func=cmd_adopt)

    p = sub.add_parser('declare', help='★ 登记「本车道将归档哪一块」的声明（★ L300 轮新增 ★）')
    p.add_argument('tag', help='★ 要归档的块号（★ 例：L277 ★）')
    p.add_argument('lane', nargs='?', default='',
                   help='★ 声明方标识（★ 省略时默认取本仓 git 身份 user.email ★）★ 例：lane-a ★')
    p.add_argument('--ledger', default=DECLARE_LEDGER_REL, help='★ 声明册路径（★ 相对仓根 ★）')
    p.add_argument('--at', default='', help='★ 声明时间（★ ISO格式 ★；★ 默认取当前时间 ★）')
    p.add_argument('--note', default='', help='★ 理由（★ 可空 ★）')
    p.add_argument('--commit', action='store_true',
                   help='★ 提交这条声明（★ 只提交声明册、★ 不动别人的在途 ★）★')
    p.add_argument('--push', action='store_true',
                   help='★ 连同提交一起推送（★ 只推那一笔 ★）★')
    p.add_argument('--branch', default='main', help='★ 推送的分支（★ 默认 main ★）')
    p.set_defaults(func=cmd_declare)

    p = sub.add_parser('liveness', help='★ 「归档车道可用性」：★ 报告主档里默认搬不动的块 ★')
    p.add_argument('main')
    p.set_defaults(func=cmd_liveness)

    p = sub.add_parser('forms', help='★ 「段头形态普查」：★ 分类 ＋ 归属 ★')
    p.add_argument('file')
    p.set_defaults(func=cmd_forms)

    p = sub.add_parser('selftest', help='自测')
    p.set_defaults(func=selftest)

    args = ap.parse_args(argv)
    if not getattr(args, 'func', None):
        ap.print_help()
        return 2
    return args.func(args)


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
