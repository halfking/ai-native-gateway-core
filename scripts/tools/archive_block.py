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
import hashlib
import os
import re
import sys

BLOCK_HEAD_RE = re.compile(r'^> ★★★★ \*\*★ (L\d+)（')
BATCH_HEAD_RE = re.compile(r'^# 追加：')
POINTER_ROW_RE = re.compile(r'^> 【归档指针】')


def split_lines(text):
    """按行切开（★ 保留末尾换行产生的空串、★ 与 Go 侧 strings.Split 同构 ★）。"""
    return text.split('\n')


def block_span(lines, tag):
    """返回 (起止 0-based 区间, 正文行数)。（★ 找不到或段头不唯一 ⇒ (None, 0) ★）"""
    idx = -1
    for i, l in enumerate(lines):
        m = BLOCK_HEAD_RE.match(l)
        if m and m.group(1) == tag:
            if idx >= 0:
                return None, 0  # ★ 段头不唯一 ⇒ 交给门判红 ★
            idx = i
    if idx < 0:
        return None, 0
    end = len(lines)
    for j in range(idx + 1, len(lines)):
        if (BLOCK_HEAD_RE.match(lines[j]) or BATCH_HEAD_RE.match(lines[j])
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
    """块正文的 sha256（★ 口径：正文行逐行 '\n' 连接、★ 末尾补一个 '\n' ★）。"""
    body = block_body(lines, span)
    payload = ''.join(l + '\n' for l in body).encode('utf-8')
    return hashlib.sha256(payload).hexdigest()


def list_blocks(path):
    lines = split_lines(open(path, encoding='utf-8').read())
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


def cmd_blocks(args):
    for tag, s, e, count, sha in list_blocks(args.file):
        print(f"{tag}\t§{s}-{e}\t{count} 行\t{sha}")
    return 0


def cmd_extract(args):
    lines = split_lines(open(args.file, encoding='utf-8').read())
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


def cmd_archive(args):
    main_lines = split_lines(open(args.main, encoding='utf-8').read())
    span, count = block_span(main_lines, args.tag)
    if span is None:
        print(f"★ 主档里找不到（或不唯一）块 {args.tag}", file=sys.stderr)
        return 1
    body = block_body(main_lines, span)
    arc_lines = split_lines(open(args.archive, encoding='utf-8').read())
    if any(BLOCK_HEAD_RE.match(l) and BLOCK_HEAD_RE.match(l).group(1) == args.tag
           for l in arc_lines):
        print(f"★ 归档档里已经有 {args.tag} 块 ⇒ 不重复搬", file=sys.stderr)
        return 1

    # ★ ① 归档档：批段头 ＋ 空行 ＋ 块正文（★ 逐字 ★）★★
    batch_lines = [f"# 追加：**{args.date} {args.batch_title}**", ""]
    arc_base = arc_lines[:-1] if arc_lines and arc_lines[-1] == '' else arc_lines[:]
    # ★ 块段头落在归档档里的 1-based 行号：★ 批段头 ＋ 空行 ＋ 正文首行 ★
    # ★ ⚠️ 注意：★ arc_new 末尾那个 '' 对应【最后一行】、★ 不多算一行 ★
    # ★   （★ 本轮当场踩到过一次：★ 工具自己报 23097、★ 而 blocks 口径实测是 23096 ★）★★
    body_start = len(arc_base) + len(batch_lines) + 1
    arc_new = arc_base + batch_lines + body + ['']
    with open(args.archive, 'w', encoding='utf-8') as f:
        f.write('\n'.join(arc_new))

    # ★ ② 主档：留【归档指针】行（★ 按本车道惯例【集中到指针区末尾】★）★★
    ptr = (f"> 【归档指针】{args.tag} 块（{args.date} 轮，{count} 行正文）已逐字归档于 "
           f"`AGENTS-archive-20261031.md`（其 §行 {body_start} 起）"
           "—— 主档不再重复正文。")
    # ★ 找指针区末尾（★ 最后一个【归档指针】行 ★）；★ 没有指针行 ⇒ 落在原位 ★
    # ★ ⚠️ 注意：★ 必须在**删掉原块之后**的主档里找 ★
    # ★   否则下标会因删除而前移 ⇒ ★ 指针行会插到指针区**外面** ★
    # ★   （★ 本轮当场踩到过一次：★ 指针行被插到 §行 255、★ 而指针区在 §行 238–243 ★）★★
    main_new = main_lines[:span[0]] + main_lines[span[1]:]
    ins = None
    for i, l in enumerate(main_new):
        if l.startswith('> 【归档指针】'):
            ins = i + 1
    if ins is None:
        ins = span[0]
    main_new = main_new[:ins] + [ptr] + main_new[ins:]
    with open(args.main, 'w', encoding='utf-8') as f:
        f.write('\n'.join(main_new))
    print(f"★ 已归档 {args.tag}（{count} 行）⇒ 归档档 §行 {body_start} 起")
    return 0


def selftest(args=None):
    """自测（★ 含本轮真缺陷的复现样例 ★）。"""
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
        with open(main_p, 'w', encoding='utf-8') as f:
            f.write('\n'.join([
                "> ★★★★ **★ L903（★ 段头 ★）",
                "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 甲 ★★",
                "> 【归档指针】L900 块（2026-12-01 轮，4 行正文）已逐字归档于 "
                "`AGENTS-archive-20261031.md`（其 §行 1 起）—— 主档不再重复正文。",
                "",
            ]))
        with open(arc_p, 'w', encoding='utf-8') as f:
            f.write('\n'.join([
                "> ★★★★ **★ L900（★ 段头 ★）",
                "> ★★★★★ **① ★★ 【★ 小节一 ★】★★**：★★ 甲 ★★",
                "",
            ]))
        cmd_archive(argparse.Namespace(
            main=main_p, archive=arc_p, tag='L903',
            batch_title='自测批次', date='2026-12-01'))
        arc5 = split_lines(open(arc_p, encoding='utf-8').read())
        md5 = split_lines(open(main_p, encoding='utf-8').read())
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
    print("★ selftest 全绿（★ 5 个样例、★ 含本轮真缺陷的复现与 archive 回读 ★）")
    return 0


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

    p = sub.add_parser('selftest', help='自测')
    p.set_defaults(func=selftest)

    args = ap.parse_args(argv)
    if not getattr(args, 'func', None):
        ap.print_help()
        return 2
    return args.func(args)


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
