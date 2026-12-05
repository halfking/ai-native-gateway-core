#!/usr/bin/env python3
"""契约门：tests/mock-system-test/mock_only_loadtest.py 的并发 worker 契约。

为什么要有这道门（判据纪律）：
    2026-12-05 的模拟供应商压测实测打出 **160 条**线程栈回溯
    （S12 100 条 + S13 10 条 + S14 50 条），全部是
        TypeError: 'NoneType' object is not iterable
      at run_concurrent → results.extend(local)
    根因：该文件里两种 worker 写法并存——① 返回记录列表；② 写共享闭包
    list 并隐式返回 None。② 在 run_concurrent 收尾时炸掉。
    ⇒ 数据没丢（那三个场景另有一份闭包 list 可用），但**线程带栈死掉**，
      样本归属变成隐式约定，且未来谁改成依赖 run_concurrent 的返回值就会
      静默拿到空列表。

    这道门钉两件事：
      A. 静态：AST 扫描所有 run_concurrent(...) 调用点，被传入的 worker
         **必须**有一条带值的 return（否则门红在函数名上）。
      B. 行为：run_concurrent 对「返回 None」「抛异常」的 worker 必须
         **显式报错**（RuntimeError），而不是静默丢样本或抛线程栈。

零外部依赖：纯 python3 标准库，不碰 docker、不连网关。
"""

from __future__ import annotations

import ast
import importlib.util
import os
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
# 被测文件路径可被环境变量覆盖 —— 只给变异验证用（把改坏的副本喂给门，
# 证明门确实在测东西而不是恒绿）。
TARGET = Path(os.environ.get("MOCK_ONLY_LOADTEST",
                             ROOT / "tests" / "mock-system-test" / "mock_only_loadtest.py"))

failures: list[str] = []
passes = 0


def check(name: str, condition: bool, detail: str = "") -> None:
    global passes
    if condition:
        passes += 1
        print(f"  ok   {name}")
    else:
        failures.append(f"{name}{(': ' + detail) if detail else ''}")
        print(f"  FAIL {name}{(': ' + detail) if detail else ''}")


# ── 载入被测模块（只导入，不执行 main）──────────────────────────────────
spec = importlib.util.spec_from_file_location("mock_only_loadtest", TARGET)
if spec is None or spec.loader is None:
    print(f"FAIL 找不到被测模块 {TARGET}")
    raise SystemExit(1)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

# ── A. 静态：run_concurrent 的每个 worker 都要有带值 return ──────────────
tree = ast.parse(TARGET.read_text(encoding="utf-8"))
module_funcs = {n.name: n for n in tree.body if isinstance(n, ast.FunctionDef)}


def resolve_worker(scope: ast.AST, name: str) -> ast.FunctionDef | None:
    """在**作用域内**解析 worker 定义。

    ★ 不能按名字全局查：该文件里有多个同名 `worker`（burst/S12/S14 各一个）
      ⇒ 全局字典只留最后一个 ⇒ 任何 worker 的违例都会被"另一个合规的同名
      worker"顶掉 ⇒ 门恒绿。所以必须按**所在作用域**解析。
    """
    for n in ast.walk(scope):
        if isinstance(n, ast.FunctionDef) and n.name == name and n is not scope:
            return n
    return module_funcs.get(name)


call_sites: list[tuple[ast.AST, ast.Call]] = []
for scope in ast.walk(tree):
    if not isinstance(scope, (ast.FunctionDef, ast.Module)):
        continue
    for node in ast.walk(scope):
        if isinstance(node, ast.Call) and isinstance(node.func, ast.Name) \
                and node.func.id == "run_concurrent":
            call_sites.append((scope, node))

check("文件中存在 run_concurrent 调用点", len(call_sites) >= 4,
      f"实得 {len(call_sites)}")

for scope, call in call_sites:
    label = f"{getattr(scope, 'name', '<module>')} → {ast.unparse(call)}"
    if not call.args:
        check(f"调用点 {label} 传入 worker", False, "第一个实参缺失")
        continue
    first = call.args[0]
    if not isinstance(first, ast.Name):
        check(f"调用点 {label} 的 worker 是具名函数", False,
              f"实得 {ast.unparse(first)}")
        continue
    fn = resolve_worker(scope, first.id)
    if fn is None:
        check(f"调用点 {label} 的 worker {first.id} 可解析", False, "找不到定义")
        continue
    returns = [n for n in ast.walk(fn) if isinstance(n, ast.Return) and n.value is not None]
    check(f"worker {first.id}（{label}）有带值 return", bool(returns),
          "只找到裸 return / 隐式返回 None ⇒ run_concurrent 收不到它的记录")

# ── B. 行为：契约违例必须显式报错，不能静默丢样本 ───────────────────────
def worker_ok(wid: int) -> list[dict]:
    return [{"ok": True, "wid": wid}]


def worker_none(wid: int):
    return None


def worker_raises(wid: int) -> list[dict]:
    raise RuntimeError("boom")


got = mod.run_concurrent(worker_ok, 4)
check("合规 worker 的记录被全部收集", len(got) == 4, f"实得 {len(got)}")

try:
    mod.run_concurrent(worker_none, 2)
    check("返回 None 的 worker 触发显式错误", False, "没有抛错 ⇒ 样本被静默丢弃")
except RuntimeError as exc:
    check("返回 None 的 worker 触发显式错误", "contract violated" in str(exc), str(exc))
except Exception as exc:  # noqa: BLE001
    check("返回 None 的 worker 触发显式错误", False, f"抛的是 {type(exc).__name__}")

try:
    mod.run_concurrent(worker_raises, 2)
    check("抛异常的 worker 触发显式错误", False, "没有抛错 ⇒ 异常被线程吞掉")
except RuntimeError as exc:
    check("抛异常的 worker 触发显式错误", "contract violated" in str(exc), str(exc))
except Exception as exc:  # noqa: BLE001
    check("抛异常的 worker 触发显式错误", False, f"抛的是 {type(exc).__name__}")

print()
print(f"结果: {passes} 通过, {len(failures)} 失败")
for f in failures:
    print(f"  · {f}")
raise SystemExit(1 if failures else 0)
