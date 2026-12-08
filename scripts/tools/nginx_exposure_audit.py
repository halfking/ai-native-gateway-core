#!/usr/bin/env python3
# ---------------------------------------------------------------------------
# File:          scripts/tools/nginx_exposure_audit.py
# Purpose:       审计 nginx 的「请求体必落盘 ⇒ 缺 proxy_request_buffering off
#                ⇒ 磁盘/inode 一坏就吐 500 HTML」这一暴露面。
# Status:        active
# Idempotent:    YES（★ 只读：★ 本工具只读配置、只打印，★ 不写任何文件 ★）
# Changelog:
#   2026-12-09  v1.0  初始版本（L422／第 293 轮收口）
#                 - 判定口径：★ 有效 client_max_body_size > 缓冲阈值 ★
#                   且 ★ 有效 proxy_request_buffering ≠ off ★ ⇒ 暴露
#                 - 继承口径：http → server → location（★ 缺失即继承 ★）
#                 - include 展开（★ 只读、★ 深度受限 ★）
#                 - --json / --conf / --main / --buffer-threshold
# ---------------------------------------------------------------------------
# 用法：
#   # 审计一台机器的完整 nginx 配置树（★ 跟随 nginx.conf 的 include ★）
#   python3 scripts/tools/nginx_exposure_audit.py --main /etc/nginx/nginx.conf
#
#   # 审计仓内的配置片段（★ 无 http 父级、★ 顶层 server 当作 http 的孩子 ★）
#   python3 scripts/tools/nginx_exposure_audit.py --conf deploy
#
#   # 在 245 上跑（★ 该机无 inode、★ 脚本从 stdin 进、★ 不落盘 ★）
#   ssh 245 'python3 - --main /etc/nginx/nginx.conf' < scripts/tools/nginx_exposure_audit.py
#
# 退出码：0 = 无暴露面；1 = 有暴露面；2 = 用法/IO 错误。
#
# ★★ 为什么要有这个工具（★ 2026-12-09 L422 轮实测 ★）★★
#
# ★ 那一轮的手工判据是「★ client_max_body_size > 1 MB ⇒ 请求体必落盘 ★」，
# ★ 但**手工 grep 逐文件量 client_max_body_size 会漏掉 http 级继承** ★：
# ★ 实测 245 的 /etc/nginx/nginx.conf 在 http 级就有 `client_max_body_size 100m;`
# ★ ⇒ ★ 凡是**自己没有写** client_max_body_size 的 vhost，★ 实际生效值是 100m ★
# ★ ⇒ ★ 「★ 文件里没有 client_max_body_size ★」不等于「★ 这个 vhost 不暴露 ★」 ★
# ⇒ ⇒ ★ 所以本工具的判定必须按**继承后的有效值**算 ★ ★
#
# ★★ 而 nginx 的落盘阈值是 **client_body_buffer_size**（★ 默认 1m ★）★★
# ★ —— 请求体一旦超过它就要写 client_body_temp_path 下的临时文件 ★
# ★ ⇒ ★ 磁盘/inode 一坏（★ 245 的 inode 分配失效 ★）⇒ nginx 吐 500 HTML ★
#
# ★★ 判定公式（★ 与 L422 轮的现场判据同款、★ 但补上了继承 ★）★★
#
#   暴露 ⇔ 该 location 有 proxy_pass
#        ∧ 有效 client_max_body_size > 缓冲阈值（★ 默认 1 MiB ★）
#        ∧ 有效 proxy_request_buffering ≠ off
#
# ★ 意即：★ 「★ 允许收大请求 ★」＋「★ 还要把请求体落盘 ★」★ ＝ 活的 500 HTML 面 ★
# ★ 不依赖 from __future__ import annotations：★ 245 上是 Python 3.6、★ 那儿没有这个 feature ★
import argparse
import glob
import json
import os
import re
import sys

DEFAULT_BUFFER_THRESHOLD = 1024 * 1024  # ★ 1 MiB ＝ nginx client_body_buffer_size 默认值 ★

# ★ 块类型：★ 只有 http / server / location 三层参与继承链 ★
INHERITING = ("http", "server", "location")


class Node:
    """一个 nginx 配置块（★ 或一个顶层指令 ★）。"""

    __slots__ = ("kind", "name", "args", "children", "line", "src")

    def __init__(self, kind, name="", args="", line=0, src=""):
        self.kind = kind          # ★ "block" / "http" / "server" / "location" / "other" ★
        self.name = name
        self.args = args
        self.children = []
        self.line = line
        self.src = src


def strip_comment(line: str) -> str:
    """去掉行尾注释（★ 尊重引号 ★）。"""
    out = []
    quote = None
    for ch in line:
        if quote:
            out.append(ch)
            if ch == quote:
                quote = None
            continue
        if ch in "\"'":
            quote = ch
            out.append(ch)
            continue
        if ch == "#":
            break
        out.append(ch)
    return "".join(out)


def tokenize(text: str):
    """把配置文本切成 (kind, value, line) 流。"""
    tokens = []
    buf = []
    line = 1
    start_line = 1
    in_quote = None

    def flush():
        nonlocal buf
        val = "".join(buf).strip()
        if val:
            # ★ 一条语句里的每个词都是独立 token ★
            #   （★ 否则 "client_max_body_size 256m" 会变成一个词、★ 指令名就认不出来 ★）
            for piece in val.split():
                tokens.append(("word", piece, start_line))
        buf = []

    for ch in text:
        if ch == "\n":
            line += 1
            if in_quote is None:
                flush()
                start_line = line
            else:
                buf.append(" ")
            continue
        if in_quote:
            buf.append(ch)
            if ch == in_quote:
                in_quote = None
            continue
        if ch in "\"'":
            in_quote = ch
            buf.append(ch)
            continue
        if ch == ";":
            flush()
            tokens.append((";", "", line))
            start_line = line
            continue
        if ch == "{":
            flush()
            tokens.append(("{", "", line))
            start_line = line
            continue
        if ch == "}":
            flush()
            tokens.append(("}", "", line))
            start_line = line
            continue
        buf.append(ch)
    flush()
    return tokens


def parse_tokens(tokens, src, seen=None):
    """把 token 流解析成块树。

    ★★ include 的语义 ★★：★ nginx 的 include 是**就地展开** ⇒ ★ 被包含文件的块
    ★ 就是**所在块的孩子**（★ http 级 include ⇒ 它的 server 继承 http 级的
    ★ client_max_body_size／proxy_request_buffering ★；★ server 级 include ⇒
    ★ 它的 location 继承该 server 的设置 ★）★
    ★ ⇒ ★ 所以这里必须**把被包含文件的块拼进当前节点** ★
    ★ ⇒ ★ **不能**把被包含文件当成独立根来解析（★ 那样会丢掉 http 级继承 ★
    ★ ⇒ ★ 那些「自己没写 client_max_body_size 的 vhost」会被**静默跳过** ★
    ★ ⇒ ★ **那正是本工具第一版把 245 判成「无暴露面」的假绿根因** ★）
    """
    if seen is None:
        seen = set()
    pos = 0

    def parse_block(kind, name, args, line):
        nonlocal pos
        node = Node(kind, name, args, line, src)
        while pos < len(tokens):
            tkind, tval, tline = tokens[pos]
            if tkind == "}":
                pos += 1
                return node
            if tkind == ";":
                pos += 1
                continue
            if tkind == "{":
                pos += 1
                continue
            # ★ 一个指令：★ 词 + 可选参数 + { 或 ; ★
            words = [tval]
            p = pos + 1
            while p < len(tokens) and tokens[p][0] == "word":
                words.append(tokens[p][1])
                p += 1
            if p < len(tokens) and tokens[p][0] == "{":
                pos = p + 1
                child_kind = words[0]
                child_args = " ".join(words[1:])
                if child_kind not in INHERITING:
                    child_kind = "other"
                node.children.append(parse_block(child_kind, words[0], child_args, tokens[p][2]))
                continue
            if p < len(tokens) and tokens[p][0] == ";":
                pos = p + 1
                if words[0] == "include":
                    # ★ include：★ 就地展开被包含文件的块 ★
                    pattern = words[1] if len(words) > 1 else ""
                    for inc in included_files(pattern, os.path.dirname(src) or "."):
                        if inc in seen:
                            continue
                        seen.add(inc)
                        inc_roots = parse_file(inc, seen)
                        for r in inc_roots:
                            node.children.append(r)
                else:
                    node.children.append(Node("directive", words[0], " ".join(words[1:]), tline, src))
                continue
            pos = p
        return node

    roots = []
    while pos < len(tokens):
        tkind, tval, tline = tokens[pos]
        if tkind in (";", "{", "}"):
            pos += 1
            continue
        words = [tval]
        p = pos + 1
        while p < len(tokens) and tokens[p][0] == "word":
            words.append(tokens[p][1])
            p += 1
        if p < len(tokens) and tokens[p][0] == "{":
            pos = p + 1
            kind = words[0]
            if kind not in INHERITING:
                kind = "other"
            roots.append(parse_block(kind, words[0], " ".join(words[1:]), tokens[p][2]))
            continue
        if p < len(tokens) and tokens[p][0] == ";":
            pos = p + 1
            roots.append(Node("directive", words[0], " ".join(words[1:]), tline, src))
            continue
        pos = p
    return roots


def parse_size(value: str):
    """把 '256m' / '64M' / '1024' 解析成字节数；★ 解析不了返回 None ★。"""
    v = (value or "").strip().lower()
    if not v:
        return None
    m = re.match(r"^(\d+)\s*([kmg]?)b?$", v)
    if not m:
        return None
    num = int(m.group(1))
    unit = m.group(2)
    mult = {"": 1, "k": 1024, "m": 1024 ** 2, "g": 1024 ** 3}[unit]
    return num * mult


def find_directives(node, name):
    """取某个块里**直接**子级的某指令（★ 不下钻子块 ★）。"""
    return [c for c in node.children if c.kind == "directive" and c.name == name]


def effective(node, name, inherited=None):
    """取直接子级指令的值；★ 没有就继承 ★。"""
    hits = find_directives(node, name)
    if hits:
        return hits[0].args.split()[0] if hits[0].args else ""
    return inherited


def server_label(server):
    names = find_directives(server, "server_name")
    if names:
        return names[0].args or "(no server_name)"
    return "(no server_name)"




def audit_server(server, http_ctx, buffer_threshold, out, seen=None):
    """审计一个 server 块。"""
    if seen is None:
        seen = set()
    srv_cmbs = effective(server, "client_max_body_size", http_ctx.get("cmbs"))
    srv_prb = effective(server, "proxy_request_buffering", http_ctx.get("prb"))
    srv_has_pass = bool(find_directives(server, "proxy_pass"))

    def check(loc, loc_kind, loc_args, line):
        cmbs = effective(loc, "client_max_body_size", srv_cmbs)
        prb = effective(loc, "proxy_request_buffering", srv_prb)
        has_pass = bool(find_directives(loc, "proxy_pass")) or srv_has_pass
        if not has_pass:
            return
        raw = (cmbs or "").strip()
        if raw == "0":
            # ★ client_max_body_size 0 = **不检查上限**（★ nginx 语义 ★）
            # ★ ⇒ 任何大小的请求体都收 ⇒ ★ > 1 MiB 的必然要落盘 ⇒ ★ 暴露 ★
            size = None
            unlimited = True
        else:
            unlimited = False
            size = parse_size(raw) if raw else None
            if size is None:
                return  # ★ 解析不了就当没暴露（★ 不猜 ★）
            if size <= buffer_threshold:
                return
        if unlimited is False and size is None:
            return
        if (prb or "").lower() == "off":
            return
        out.append({
            "file": loc.src,
            "line": loc.line,
            "server": server_label(server),
            "location": "%s %s" % (loc_kind, loc_args) if loc_args else loc_kind,
            "client_max_body_size": cmbs or "(none)",
            "client_max_body_size_bytes": size if size is not None else -1,
            "proxy_request_buffering": prb or "(default: on)",
        })

    for child in server.children:
        if child.kind == "location":
            check(child, "location", child.args, child.line)
        elif child.kind == "directive" and child.name == "proxy_pass":
            # ★ server 级 proxy_pass：★ 它对 server 下所有 location 生效 ★
            check(server, "server", "", child.line)
        elif child.kind == "directive" and child.name == "include":
            # ★ server 块内的 include：★ 里面的 location 属于本 server、★
            # ★ 不解析就会**整类漏掉**（★ 245 的 00-security-hardening.snippet、★
            # ★ 252 的 default.d／snippets 都是这一类 ★）
            pat = child.args.split()[0] if child.args else ""
            base = os.path.dirname(server.src) or "."
            for inc in included_files(pat, base):
                if inc in seen:
                    continue
                seen.add(inc)
                for r in parse_file(inc):
                    if r.kind == "location":
                        check(r, "location", r.args, r.line)
                    elif r.kind == "server":
                        audit_server(r, http_ctx, buffer_threshold, out, seen)




def audit_roots(roots, buffer_threshold):
    """审计一批顶层块。"""
    out = []
    http_ctx = {"cmbs": None, "prb": None}
    for root in roots:
        if root.kind == "http":
            ctx = {
                "cmbs": effective(root, "client_max_body_size", None),
                "prb": effective(root, "proxy_request_buffering", None),
            }
            for srv in root.children:
                if srv.kind == "server":
                    audit_server(srv, ctx, buffer_threshold, out)
        elif root.kind == "server":
            # ★ 片段文件：★ 顶层 server 当作 http 的孩子 ★
            audit_server(root, {"cmbs": None, "prb": None}, buffer_threshold, out)
    return out


def included_files(pattern, base_dir):
    """★ 解析一个 include 模式 ⇒ 返回命中的文件（★ 相对路径按所在文件的目录解 ★）。"""
    import glob as _glob
    if not pattern:
        return []
    if not os.path.isabs(pattern):
        pattern = os.path.join(base_dir, pattern)
    return [p for p in sorted(_glob.glob(pattern)) if os.path.isfile(p)]


# ★ PARSED_FILES 记录**真正读过**的文件（★ 供 files_scanned 如实上报 ★）
PARSED_FILES = []


def parse_file(path, seen=None):
    try:
        with open(path, "r", encoding="utf-8", errors="replace") as fh:
            text = fh.read()
    except OSError as exc:
        print("nginx_exposure_audit: 读不到 %s（%s）" % (path, exc), file=sys.stderr)
        return []
    if path not in PARSED_FILES:
        PARSED_FILES.append(path)
    tokens = tokenize(_strip_comments(text))
    return parse_tokens(tokens, path, seen)


def _strip_comments(text):
    return "\n".join(strip_comment(line) for line in text.splitlines())


def excluded(rel, patterns):
    """★ 相对路径是否被 --exclude 排除（★ fnmatch 或目录前缀 ★）。"""
    import fnmatch
    for pat in patterns:
        if fnmatch.fnmatch(rel, pat):
            return True
        if rel.startswith(pat.rstrip("/") + "/"):
            return True
        if fnmatch.fnmatch(os.path.basename(rel), pat):
            return True
    return False


def collect_conf_files(paths, patterns=(), globs=("*.conf",)):
    """★ 收集待审的 nginx 配置文件。

    ★ 目录扫描只认 ``*.conf``：★ nginx 的 ``include /etc/nginx/conf.d/*.conf``
    ★ **只加载**以 .conf 结尾的文件（★ 实测 252 上有几百个 .bak / .disabled /
    ★ .pre-hardening 快照、★ 它们**不被加载**、★ 审它们是假绿 ★）
    ★ ⇒ 需要审快照时用 --include-glob 显式加口径。
    """
    files = []
    for p in paths:
        if os.path.isdir(p):
            for root, _dirs, names in os.walk(p):
                for name in sorted(names):
                    if not any(fnmatch_any(name, g) for g in globs):
                        continue
                    if name.endswith(".RETIRED"):
                        continue
                    full = os.path.join(root, name)
                    rel = os.path.relpath(full, p)
                    if excluded(rel, patterns):
                        continue
                    files.append(full)
        elif os.path.isfile(p):
            files.append(p)
    return sorted(set(files))


def fnmatch_any(name, pattern):
    """★ 名字是否匹配任一 glob（★ fnmatch 语义 ★）。"""
    import fnmatch
    return fnmatch.fnmatch(name, pattern)


def main(argv=None):
    ap = argparse.ArgumentParser(description="审计 nginx 请求体落盘暴露面")
    ap.add_argument("--main", action="append", default=[], help="nginx.conf（★ 跟随 include、★ 取 http 级继承 ★）")
    ap.add_argument("--conf", action="append", default=[], help="★ 配置文件或目录（★ 可重复 ★）")
    ap.add_argument("--buffer-threshold", type=int, default=DEFAULT_BUFFER_THRESHOLD,
                    help="client_body_buffer_size 阈值（★ 字节、★ 默认 1 MiB ★）")
    ap.add_argument("--exclude", action="append", default=[],
                    help="★ 排除模式（★ 相对扫描根的相对路径、★ fnmatch 或目录前缀 ★）")
    ap.add_argument("--include-glob", action="append", default=[],
                    help="★ 额外要审的文件名 glob（★ 默认只有 *.conf、★ 审快照时才需要 ★）")
    ap.add_argument("--json", action="store_true", help="输出 JSON")
    args = ap.parse_args(argv)

    if not args.main and not args.conf:
        ap.print_usage(sys.stderr)
        return 2

    roots = []
    for main_path in args.main:
        roots.extend(parse_file(main_path, set()))
    globs = tuple(["*.conf"] + list(args.include_glob))
    for conf in collect_conf_files(args.conf, args.exclude, globs):
        roots.extend(parse_file(conf, set()))

    findings = audit_roots(roots, args.buffer_threshold)
    scanned = sorted(set(PARSED_FILES))

    if args.json:
        print(json.dumps({"threshold": args.buffer_threshold,
                          "files_scanned": len(scanned),
                          "findings": findings},
                         ensure_ascii=False, indent=2))
    else:
        if not findings:
            print("nginx_exposure_audit: 无暴露面（阈值 %d 字节）" % args.buffer_threshold)
        else:
            print("nginx_exposure_audit: 发现 %d 处暴露面（阈值 %d 字节）" % (len(findings), args.buffer_threshold))
            for f in findings:
                print("  %s:%d  server=%s  location=%s  client_max_body_size=%s  proxy_request_buffering=%s"
                      % (f["file"], f["line"], f["server"], f["location"],
                         f["client_max_body_size"], f["proxy_request_buffering"]))
    return 1 if findings else 0


if __name__ == "__main__":
    sys.exit(main())
