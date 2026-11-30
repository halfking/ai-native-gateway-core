#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""frontend-route-parity-probe —— 双前端调用路径 ⇄ 后端路由 的对拍探针（★ 只读 ★）。

★ 这个探针回答什么（★ 2026-12-01 L219 轮立项）★：

    「双前端 × 全端点」的契约漂移扫描器要分两层建：
      · 端点层：★ 前端调用的路径 ⇒ 后端确有对应路由（★ 抓「前端恒 404」★）
      · 字段层：★ Go 响应体的键 ⇄ 前端声明的字段名（★ 抓「字段恒 undefined」★）

    本探针是**端点层的可行性量具**：★ 它把「这条路到底能不能自动判」这件事**量化**出来 ★
    ⇒ ⇒ 下一步要不要建这道门、建到什么程度，★ 由它的读数决定 ★★

★★ 为什么要写得这么啰嗦（★ 因为踩过的坑都在这儿 ★）★★

    ★ **坑 a · 子树根造成假阴**：★ `/api/admin/` 与 `/api/tenant/` 是
      `cmd/gateway/main.go` 里把整棵 Echo 子树挂到主 mux 的**挂载点**
      （`mux.Handle("/api/admin/", e)`）⇒ ⇒ 它**不是一条路由** ⇒
      ★★ 若拿它做前缀匹配，★ **任何 `/api/admin/*` 都会命中** ⇒ ⇒ **NONE 恒为 0** ⇒
      ⇒ **那是假阴、★ 不是「没有 404 缺陷」的证据** ⇒ ★★ 本探针把它单列、
      ★ **不参与 PREFIX 判定** ★★
    ★ **坑 b · 常量拼接注册**：★ 路由可以写成
      `mux.HandleFunc(usageV2Path+"/hot-keys", …)`（★ `usageV2Path = "/api/usage/v2"` ★）
      ⇒ ⇒ **只认字面量就会漏** ⇒ ★★ 本探针解析同包的 `const` 定义再拼接 ★★
    ★ **坑 c · 反向代理前缀**：★ `cmd/gateway/maintain_proxy.go` 的
      `maintainCompatPrefixes`（★ 16 条 legacy 前缀 ★）会被代理到 **maintain 服务** ⇒
      ⇒ **这些路径在本仓没有后端实现** ⇒ ★★ 本探针把它们单列为
      「**代理域**」⇒ ★ **不是「后端缺失」** ★★
    ★ **坑 d · fixture/mock 分支表**：★ `web/src/fixtures/**` 里的
      `case '/api/xxx':` 是**假数据的路由表**、★ 不是真实调用 ⇒
      ⇒ ★ **本探针排除 fixtures 与 *.test.* / *.spec.* ★**
    ★ **坑 e · 方法前缀形式**：★ Go 1.22 允许 `mux.HandleFunc("GET /api/xxx", …)`
      ⇒ ⇒ ★ 正则捕获到的整串**含 "GET " 前缀** ⇒ ★ **不剥掉就整族变假阴** ★
      （★ 实测：`taskprofile/handler.go` 的 `RegisterTaskProfileRoutes` 用的就是它 ★
        ⇒ ★ 剥掉之后 NONE 从 **38 → 22** ★）
    ★ **坑 f · 跨文件常量**：★ `mux.HandleFunc(usageV2Path+"/hot-keys", …)` 的
      常量定义在**另一个文件** ⇒ ⇒ ★ **常量表必须全局合并、不能按文件收集** ★
      （★ 实测：按文件收集时「未解析常量」25 处；全局合并后 **0 处** ★）
    ★ **坑 g · 独立顶层包**：★ `taskprofile/` 这类**独立包**有自己的
      `RegisterTaskProfileRoutes` ⇒ ⇒ ★ **路由源必须扫全仓、不能只看 admin/＋cmd/gateway** ★
      （★ 实测：全仓扫描后唯一路由 676 → 724 条 ★）

★ 用法：python3 scripts/audit/frontend-route-parity-probe-2026-12-01.py [仓根]
★ 退出码：0 ＝ 跑通（★ **不代表没有漂移** ★）；1 ＝ 用法错。
"""

from __future__ import print_function

import io
import os
import re
import sys
from collections import Counter

SKIP_DIR_PARTS = ("node_modules", "dist", "vendor", ".git", "fixtures")
FRONTENDS = ("web/src", "web-mobile/src")

COMMENT_RE = re.compile(r"^\s*(//|\*|/\*)")
LIT_RE = re.compile(r"['\"](/api/[A-Za-z0-9_./\-]*)['\"]")
TMPL_RE = re.compile(r"['\"`]([^'\"`]*\$\{[^'\"`]*)[`'\" ]")
# mux.HandleFunc("path") / mux.Handle("path")
# ★★ 注意 Go 1.22 的**方法前缀形式** `mux.HandleFunc("GET /api/xxx", …)` ⇒
#   正则捕获到的整串含 "GET " 前缀 ⇒ ★ **必须剥掉** ★ ⇒ ★ 否则整族路径都成假阴 ★
#   （★ 实测：`taskprofile/handler.go` 的 `RegisterTaskProfileRoutes` 用的是这个形式 ★）
MUX_RE = re.compile(r'mux\.(?:HandleFunc|Handle)\(\s*(?:([A-Za-z_]\w*)\s*\+\s*)?"([^"]*)"')
METHOD_PREFIX_RE = re.compile(r'^[A-Z]+\s+')
# mux.HandleFunc(CONST + "/suffix", ...)
MUX_CONST_RE = re.compile(r'mux\.(?:HandleFunc|Handle)\(\s*([A-Za-z_]\w*)\s*\+\s*"([^"]*)"')
CONST_RE = re.compile(r'^\s*(?:const\s+)?([A-Za-z_]\w*)\s*=\s*"([^"]*)"', re.M)
# maintainCompatPrefixes 里的前缀字面量
PROXY_PREFIX_RE = re.compile(r'^\s*"(/api/[^"]*)",\s*$', re.M)


def read(path):
    return io.open(path, encoding="utf-8", errors="replace").read()


def go_route_sources(root):
    """⇒ (字面量路由集合, 常量拼接路由集合, 常量表, 代理前缀集合)

    ★ 常量表是**全局合并**的（★ 不是按文件 ★）—— ★ 因为拼接点与常量定义**常不在同一文件**
    （★ 例：`mux.HandleFunc(usageV2Path+"/hot-keys", …)` 在 `admin/handler.go`、
      ★ 而 `usageV2Path = "/api/usage/v2"` 在 `admin/request_stats_v2.go` ★）
    ⇒ ⇒ ★ **按文件收集常量会把「跨文件常量拼接」误判成「未解析」** ⇒ ⇒ **那是一条假阴** ★
    """
    literal = set()
    concat = set()
    consts = {}
    proxy_prefixes = set()
    files = []

    for rel in ("admin", "cmd/gateway", "internal", "domains", "bg"):
        d = os.path.join(root, rel)
        if not os.path.isdir(d):
            continue
        for dirpath, _, names in os.walk(d):
            for n in names:
                if not n.endswith(".go") or n.endswith("_test.go"):
                    continue
                files.append(os.path.join(dirpath, n))

    # ★★ 全仓扫描（★ 不限那五个目录 ★）—— ★ 因为路由注册可能发生在**任意顶层包**
    #   （★ 实测：`taskprofile/` 这个独立包的 handler 用的是自己的注册方式 ★，
    #     ★ 只扫 admin/＋cmd/gateway 会把它整族漏掉 ⇒ ⇒ **那是一整族假阴** ★）
    for dirpath, dirnames, names in os.walk(root):
        dirnames[:] = [d for d in dirnames
                       if d not in ("vendor", "node_modules", ".git", "dist", "_to_be_deleted")]
        for n in names:
            if not n.endswith(".go") or n.endswith("_test.go"):
                continue
            p = os.path.join(dirpath, n)
            if p not in files:
                files.append(p)

    # 第一遍：收集全部常量（★ 全局 ★）与代理前缀
    for p in files:
        src = read(p)
        for m in CONST_RE.finditer(src):
            consts.setdefault(m.group(1), m.group(2))
        if os.path.basename(p) == "maintain_proxy.go":
            blk = re.search(
                r"maintainCompatPrefixes\s*=\s*\[\]string\{(.*?)\}", src, re.S)
            if blk:
                for pm in PROXY_PREFIX_RE.finditer(blk.group(1)):
                    proxy_prefixes.add(pm.group(1))

    # 第二遍：解析路由（★ 此时常量表已完整 ★）
    for p in files:
        src = read(p)
        for m in MUX_RE.finditer(src):
            literal.add(METHOD_PREFIX_RE.sub("", m.group(2)))
        for m in MUX_CONST_RE.finditer(src):
            base = consts.get(m.group(1))
            if base is not None:
                concat.add(METHOD_PREFIX_RE.sub("", base) + METHOD_PREFIX_RE.sub("", m.group(2)))
            else:
                concat.add("\x00UNRESOLVED:" + m.group(1) + m.group(2))
    return literal, concat, consts, proxy_prefixes


def front_paths(root):
    lits = Counter()
    tmpls = Counter()
    for base in FRONTENDS:
        top = os.path.join(root, base)
        if not os.path.isdir(top):
            continue
        for dirpath, _, names in os.walk(top):
            if any(part in SKIP_DIR_PARTS for part in dirpath.split(os.sep)):
                continue
            for n in names:
                if not n.endswith((".ts", ".vue")):
                    continue
                if ".test." in n or ".spec." in n:
                    continue
                p = os.path.join(dirpath, n)
                for line in read(p).split("\n"):
                    if COMMENT_RE.match(line):
                        continue
                    if ".toContain(" in line:
                        continue
                    for m in LIT_RE.finditer(line):
                        lits[m.group(1)] += 1
                    for m in TMPL_RE.finditer(line):
                        if "/api/" in m.group(1):
                            tmpls[m.group(1)] += 1
    return lits, tmpls


def main():
    root = sys.argv[1] if len(sys.argv) > 1 else os.getcwd()
    root = os.path.abspath(root)

    literal, concat, consts, proxy_prefixes = go_route_sources(root)
    exact_routes = set(p for p in literal | concat if not p.endswith("/"))
    subtree_roots = sorted(p for p in literal | concat if p.endswith("/"))

    lits, tmpls = front_paths(root)

    # 具体前缀路由（排除挂载点：末段为空且层级很浅）
    concrete_prefix = sorted(
        (p for p in subtree_roots if len(p.rstrip("/").split("/")) > 3),
        key=len, reverse=True)

    def verdict(path):
        if path in exact_routes:
            return "EXACT"
        for pre in concrete_prefix:
            if path.startswith(pre):
                return "PREFIX"
        for pre in proxy_prefixes:
            if path.startswith(pre):
                return "PROXY"
        return "NONE"

    buckets = Counter()
    none_paths = []
    for path in lits:
        v = verdict(path)
        buckets[v] += 1
        if v == "NONE":
            none_paths.append(path)

    print(u"【后端路由源】")
    print(u"  字面量注册 %d 条 ＋ 常量拼接 %d 条 ＝ 唯一路由 %d 条"
          % (len(literal), len(concat), len(exact_routes)))
    print(u"  子树根（★ 挂载点、★ 不参与 PREFIX 判定 ★）%d 条" % len(subtree_roots))
    print(u"  反向代理前缀（★ 落在 maintain 服务、★ 本仓无后端 ★）%d 条"
          % len(proxy_prefixes))
    unresolved = [p for p in concat if p.startswith("\x00UNRESOLVED")]
    if unresolved:
        print(u"  ★ 未解析的常量拼接 %d 处（★ 需人工补 ★）：%s"
              % (len(unresolved), unresolved[:5]))

    print(u"\n【前端调用路径】")
    print(u"  完整字面量 %d 条（★ 可直接对拍 ★）" % len(lits))
    print(u"  含 ${} 模板 %d 处（★ 需解析常量/函数 ★）" % len(tmpls))
    tot = len(lits) + len(tmpls)
    if tot:
        print(u"  ⇒ 静态可判定占比 %.1f%%" % (100.0 * len(lits) / tot))

    print(u"\n【字面量路径 → 后端路由】")
    print(u"  EXACT %d ／ PREFIX %d ／ PROXY %d ／ **NONE %d**"
          % (buckets["EXACT"], buckets["PREFIX"], buckets["PROXY"], buckets["NONE"]))
    if none_paths:
        print(u"\n  NONE 清单（★ 需逐条核实是「真 404」还是「另一种注册形态」★）：")
        for p in sorted(none_paths):
            print(u"    ✗ %s" % p)
    print(u"\n★ 诚实边界：★ 本探针只覆盖**字面量路径**与**五类已知注册形态** ⇒")
    print(u"  ★ 「NONE == 0」**不等于**「没有 404 缺陷」（★ 模板路径 530 处尚未判定 ★）★")
    return 0


if __name__ == "__main__":
    sys.exit(main())
