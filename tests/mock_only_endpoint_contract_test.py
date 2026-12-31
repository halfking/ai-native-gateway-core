#!/usr/bin/env python3
"""契约门：★ 量具调用的端点必须在产品路由表里真实存在 ★（★ 2026-12-05 L353 轮 ★）。

★★ 为什么要有这道门（★ 一条真缺口、★ 上一轮实测撞到 ★）★★
    上一轮的模拟供应商压测里，`tests/mock-system-test/mock_only_loadtest.py`
    对每条凭据调了
        POST /api/providers/{pid}/credentials/{cid}/recover
    ★ **而产品里根本没有这个端点** ★（★ 凭据级子路径只有 reset-availability／
    reset-quota／reset-fp-slots／release-fp-slot／fp-slot-stats／
    default-probe-model／pick-default-probe-model ★）
    ⇒ 终版报告里那 **4 条 404** 就是它 ⇒ ★ **那条腿实为空操作** ★
    ⇒ ★ 而【为什么没当场发现】★ ＝ **没人拿产品自己的路由表去对拍量具调了什么** ★

★★ 这道门钉三件事 ★★
    A. ★ 存在性：★ 量具声明的每个端点（含起栈脚本里的）都必须能在**产品的真实路由表**里
       解析出来 ⇒ 解析不出来 ⇒ **红**（★ 报出是哪一个端点 ★）
    B. ★ 单一真源：★ 压测脚本里**代码中的** `/api/...` 字符串必须全部来自
       `ADMIN_ENDPOINTS` 表 ⇒ 出现表外的端点 ⇒ **红**（★ 防止「绕过表偷偷加端点」 ★）
    C. ★ 负控（★ 证明门有牙 ★）：★ 修前那条路径（`.../credentials/{cid}/recover`）
       必须**解析不出来**；★ 而且它**不许**出现在量具的端点表里 ⇒ 否则门恒绿 ★

★★ 判定口径（★ 「解析」怎么算 ★）★★
    ① **字面路由**：★ 全仓 `mux.HandleFunc("<字面量>"`（★ 去掉 `GET `/`POST ` 等方法前缀 ★）
       ⇒ 路径逐字命中即算存在（★ 走 ServeMux 的前缀/字面匹配 ★）。
    ② **前缀路由**（★ `/api/providers/` ★）：★ 产品的 `handleProviders` 是
       「剥掉 provider id 后，对**剩余串**做一层**扁平** switch」⇒ ★ 于是
       ★ 剩余串要么命中它的一级标签、★ 要么形如 `credentials/<cid>/<动作>`
       ★ 而动作必须落在 `handleProviderCredentials` 的动作标签集里。
    ★ ⇒ ★ **两级都按「那一层自己的标签集」判** ★ ⇒ ★ 不会把 provider 级的
       `toggle` 误当成凭据级动作（★ 那是叶子并集判法的假绿 ★）。

★★ 诚实边界（★ 本门【不】判什么 ★）★★
    ★ **只判「端点存在」** ★ ⇒ ★ 不判鉴权级别（★ superAdmin vs admin ★）、
    ★ 不判方法是否被接受、★ 不判语义对不对、★ 不判响应体内容。
    ★ ★ 而【为什么仍值得】★★：★ 上一轮那个缺陷的**性质**正是「调了不存在的端点」★
    ★ ⇒ ★ 本门把**这一类**关死、★ 而 404 这一族症状随之消失 ★★★

零外部依赖：纯 python3 标准库，不碰 docker、不连网关。
"""

from __future__ import annotations

import ast
import os
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
# ★ 被测文件可被环境变量覆盖 —— 只给变异验证用（★ 把改坏的副本喂给门、★ 证明门在测东西 ★）
TARGET = Path(os.environ.get(
    "MOCK_ONLY_ENDPOINT_TARGET",
    ROOT / "tests" / "mock-system-test" / "mock_only_loadtest.py"))
SHELL_TARGET = Path(os.environ.get(
    "MOCK_ONLY_ENDPOINT_SHELL",
    ROOT / "tests" / "mock-system-test" / "run-mock-only.sh"))
PRODUCT_DIR = Path(os.environ.get(
    "MOCK_ONLY_ENDPOINT_PRODUCT",
    ROOT / "admin"))

failures: list[str] = []
passes = 0


def check(name: str, condition: bool, detail: str = "") -> None:
    global passes
    if condition:
        passes += 1
        print(f"  ✓ {name}")
    else:
        failures.append(f"{name}" + (f" —— {detail}" if detail else ""))
        print(f"  ✗ {name}" + (f" —— {detail}" if detail else ""))


# ── 产品路由表抽取 ────────────────────────────────────────────────
def _skip_non_product_go(go: Path) -> bool:
    """测试夹具里的 mux 注册不是产品路由表。

    admin/testdata/arrive/arrival_test.go 注册了前缀 "/api/"。
    抽取器会把它当成产品前缀路由，并按该夹具 handler 正文判断动作。
    夹具只回固定 JSON，正文不含 reset-availability 等动作，
    于是产品里真实存在的 /api/providers/ 路由被误判为不存在。
    """
    return "vendor" in go.parts or "testdata" in go.parts or go.name.endswith("_test.go")


HANDLE_FUNC_RE = re.compile(r'mux\.HandleFunc\(\s*"([^"]+)"')
CASE_RE = re.compile(r'^\tcase "([^"]+)":')

# ★ `/api/providers/` 这个前缀路由**已被两级 dispatch 精确建模**（★ handleProviders 一级标签
# ★ ＋ handleProviderCredentials 凭据级动作 ★）⇒ ★ 前缀兜底分支必须**排除**它 ★
# ★ 否则「`/api/providers/{pid}/credentials/{cid}/recover`」会被前缀匹配成「存在」★
# ★ ⇒ ★ 负控失效、★ 门失去牙 ★
MODELLED_PREFIX_ROUTES = {"/api/providers/"}


def literal_routes(product_dir: Path) -> set[str]:
    """全仓 `mux.HandleFunc("<字面量>")` 的路径集合（★ 去掉方法前缀 ★）。"""
    out: set[str] = set()
    for go in product_dir.parent.rglob("*.go"):
        if _skip_non_product_go(go):
            continue
        try:
            text = go.read_text(encoding="utf-8", errors="replace")
        except OSError:
            continue
        for m in HANDLE_FUNC_RE.finditer(text):
            lit = m.group(1).strip()
            if " " in lit:      # ★ "GET /api/keys" 形态 ⇒ 只取路径 ★
                lit = lit.split(" ", 1)[1]
            out.add(lit)
    return out


def _call_args(text: str, start: int) -> str:
    """从 `(` 开始取出配对括号内的实参文本。"""
    depth = 1
    i = start
    while i < len(text) and depth:
        c = text[i]
        if c == "(":
            depth += 1
        elif c == ")":
            depth -= 1
        i += 1
    return text[start:i - 1]


def literal_routes_with_handlers(product_dir: Path) -> dict[str, str]:
    """前缀字面路由 → 真正处理它的 handler 名。

    ★ 为什么要它：★ 产品把 `POST /api/providers/credentials/{cid}/force-recover`
    ★ 注册成**前缀路由** `/api/providers/credentials/` ＋ handler 自己解析尾段
    ★ ⇒ ★ 只看「字面路由集合」会判它**不存在** ★
    ⇒ ★ 本表把「前缀路由 ⇒ handler」也纳入判定 ★
    """
    out: dict[str, str] = {}
    for go in product_dir.parent.rglob("*.go"):
        if _skip_non_product_go(go):
            continue
        try:
            text = go.read_text(encoding="utf-8", errors="replace")
        except OSError:
            continue
        for m in re.finditer(r'mux\.HandleFunc\(\s*"([^"]+)"\s*,\s*', text):
            lit = m.group(1).strip()
            if " " in lit:
                lit = lit.split(" ", 1)[1]
            args = _call_args(text, m.end())
            names = re.findall(r"\.([A-Za-z0-9_]+)", args)
            # ★ 只有**带尾斜杠**的才是前缀路由（★ Go 的 ServeMux：★ 无尾斜杠＝精确匹配 ★）
            if names and lit.endswith("/"):
                # ★ 最内层那个才是真正处理请求的 handler（★ 外层是中间件包装 ★）
                out.setdefault(lit, names[-1])
    return out


def handler_body(product_dir: Path, handler: str) -> str:
    """某个 handler 函数的源码正文（★ 到下一个顶层 func 为止 ★）。"""
    for go in product_dir.rglob("*.go"):
        try:
            lines = go.read_text(encoding="utf-8", errors="replace").split("\n")
        except OSError:
            continue
        for idx, line in enumerate(lines):
            if line.startswith(f"func (h *Handler) {handler}("):
                body = [line]
                for nxt in lines[idx + 1:]:
                    if nxt.startswith("func "):
                        break
                    body.append(nxt)
                return "\n".join(body)
    return ""


def handler_case_labels(product_dir: Path, func: str) -> set[str]:
    """某个 handler 函数体内**一层缩进**的 `case "…"` 标签集（★ 即该层的合法叶子 ★）。"""
    labels: set[str] = set()
    for go in product_dir.rglob("*.go"):
        try:
            lines = go.read_text(encoding="utf-8", errors="replace").split("\n")
        except OSError:
            continue
        inside = False
        for line in lines:
            if line.startswith(f"func (h *Handler) {func}("):
                inside = True
                continue
            if inside:
                if line.startswith("func "):
                    break
                m = CASE_RE.match(line)
                if m:
                    labels.add(m.group(1))
    return labels


# ── 量具端点表抽取 ────────────────────────────────────────────────
TABLE_RE = re.compile(r"ADMIN_ENDPOINTS[^=]*=\s*\{(.*?)\n\}", re.S)
ENTRY_RE = re.compile(r'"([^"]+)"\s*:\s*\(\s*"([A-Z]+)"\s*,\s*"([^"]+)"\s*\)')


def endpoint_table(target: Path) -> dict[str, tuple[str, str]]:
    text = target.read_text(encoding="utf-8", errors="replace")
    m = TABLE_RE.search(text)
    if not m:
        return {}
    return {name: (method, path) for name, method, path in ENTRY_RE.findall(m.group(1))}


def code_api_literals(target: Path) -> list[str]:
    """代码里出现的 `/api/...` 字符串常量（★ **不含** docstring 与注释 ★）。"""
    tree = ast.parse(target.read_text(encoding="utf-8", errors="replace"))
    docstrings: set[int] = set()
    for node in ast.walk(tree):
        if isinstance(node, (ast.Module, ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)):
            body = getattr(node, "body", None)
            if body and isinstance(body[0], ast.Expr) and isinstance(body[0].value, ast.Constant) \
                    and isinstance(body[0].value.value, str):
                docstrings.add(id(body[0].value))
    out: list[str] = []
    for node in ast.walk(tree):
        if isinstance(node, ast.Constant) and isinstance(node.value, str):
            if id(node) in docstrings:
                continue
            for lit in re.findall(r"/api/[A-Za-z0-9_./{}$-]*", node.value):
                out.append(lit)
    return out


# ── 解析（★ 「这个路径在产品里存在吗」 ★）──────────────────────────
def normalize(path: str) -> str:
    """把 `{pid}`／`{cid}` 换成占位数字（★ 便于逐字比对 ★）。"""
    return path.replace("{pid}", "95001").replace("{cid}", "95002")


def resolves(path: str, literals: set[str], level1: set[str], level2: set[str],
             prefix_handlers: dict[str, str] | None = None,
             product_dir: Path | None = None) -> tuple[bool, str]:
    """判一个路径能否在产品路由表里解析出来；★ 返回 (是否解析成功, 理由) ★。"""
    p = normalize(path)
    if p in literals:
        return True, "字面路由"
    # ★ 前缀路由（★ handler 自己解析尾段的那种 ★）★
    if prefix_handlers and product_dir:
        # ★ 只认 /api/ 前缀（★ 根路由 "/" 匹配一切、★ 不该参与判定 ★）
        # ★ 且**最长优先**（★ 命中最具体的那条 ★）
        for route, handler in sorted(prefix_handlers.items(),
                                     key=lambda kv: (-len(kv[0]), kv[0])):
            if not route.startswith("/api/"):
                continue
            if route in MODELLED_PREFIX_ROUTES:
                continue          # ★ 已由两级 dispatch 精确建模 ★
            if not p.startswith(route):
                continue
            segs = [s for s in p[len(route):].split("/") if s]
            action = segs[-1] if segs else ""
            body = handler_body(product_dir, handler)
            if action and f'"{action}"' in body:
                return True, f"前缀路由 {route} ＋ handler {handler} 认动作「{action}」"
            return False, f"前缀路由 {route} 的 handler {handler} 里没有动作「{action}」"
    if p.startswith("/api/providers/"):
        rest = p[len("/api/providers/"):]
        seg = rest.split("/", 1)
        sub = seg[1] if len(seg) > 1 else ""
        if sub == "":
            return True, "供应商列表根"
        if sub in level1:
            return True, f"handleProviders 一级标签「{sub}」"
        if sub.startswith("credentials/"):
            tail = sub[len("credentials/"):]
            parts = tail.split("/", 1)
            if len(parts) > 1 and parts[1] in level2:
                return True, f"凭据级动作「{parts[1]}」"
            return False, f"凭据级动作「{parts[1] if len(parts) > 1 else ''}」不在产品动作标签集里"
        return False, f"剩余串「{sub}」既不是 handleProviders 的一级标签、也不是凭据级路径"
    return False, "既不是字面路由、也不在 /api/providers/ 前缀路由的解析范围里"


def main() -> int:
    print("契约门：量具端点 ⇄ 产品路由表 逐条对拍")
    print(f"  被测量具脚本: {TARGET}")

    literals = literal_routes(PRODUCT_DIR)
    prefix_handlers = literal_routes_with_handlers(PRODUCT_DIR)
    level1 = handler_case_labels(PRODUCT_DIR, "handleProviders")
    level2 = handler_case_labels(PRODUCT_DIR, "handleProviderCredentials")
    check("产品路由表抽取没空转（字面路由非空）", len(literals) > 100, f"实得 {len(literals)}")
    check("产品路由表抽取没空转（一级标签非空）", len(level1) > 5, f"实得 {len(level1)}")
    check("产品路由表抽取没空转（凭据级动作标签非空）", len(level2) > 3, f"实得 {len(level2)}")

    table = endpoint_table(TARGET)
    check("量具端点表存在且非空", len(table) > 0, f"实得 {len(table)}")

    # ── A. 存在性 ──────────────────────────────────────────────
    for name, (method, path) in sorted(table.items()):
        ok, why = resolves(path, literals, level1, level2, prefix_handlers, PRODUCT_DIR)
        check(f"端点「{name}」在产品里存在（{method} {path}）", ok, why)

    # 起栈脚本里的 /api 字面量（★ 也在判域内 ★）
    if SHELL_TARGET.exists():
        sh_text = SHELL_TARGET.read_text(encoding="utf-8", errors="replace")
        for lit in sorted(set(re.findall(r"/api/[A-Za-z0-9_./-]*", sh_text))):
            ok, why = resolves(lit, literals, level1, level2, prefix_handlers, PRODUCT_DIR)
            check(f"起栈脚本的端点「{lit}」在产品里存在", ok, why)

    # ── B. 单一真源 ───────────────────────────────────────────
    table_paths = {normalize(p) for _, p in table.values()}
    for lit in sorted(set(code_api_literals(TARGET))):
        norm = normalize(lit)
        covered = norm in table_paths or any(norm.startswith(p.rstrip("/")) for p in table_paths)
        check(f"代码里的端点字面量「{lit}」来自端点表", covered, "出现了表外的 /api 端点")

    # ── C. 负控（★ 证明门有牙 ★）──────────────────────────────
    dead = "/api/providers/{pid}/credentials/{cid}/recover"
    ok, _ = resolves(dead, literals, level1, level2, prefix_handlers, PRODUCT_DIR)
    check("负控：修前那条路径解析不出来（门有牙）", not ok, "它竟然解析成功了 ⇒ 词汇抽取可能已失效")
    check("负控：修前那条路径不在量具端点表里",
          all(normalize(p) != normalize(dead) for _, p in table.values()),
          "端点表里仍有那条不存在的路径")

    print()
    print(f"结果: {passes} 通过, {len(failures)} 失败")
    for f in failures:
        print(f"  · {f}")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
