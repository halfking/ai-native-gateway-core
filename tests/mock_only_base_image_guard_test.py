#!/usr/bin/env python3
"""mock-only 栈的**基础镜像口径契约门**（★ 2026-12-05 L354 轮 ★）。

★ 为什么要有这道门：★
★ `MOCK_GO_IMAGE` / `MOCK_RUNTIME_IMAGE` / `MOCK_PG_IMAGE` 这几个变量名
★ **长得像「产物镜像」**、★ 实则是「**构建基础镜像**」★
★ ⇒ ★ 而 harness 的用法注记里**没有一句话点破这一点** ★
★ ⇒ 本轮实测：★ `MOCK_GO_IMAGE=lgw-mock-only-gateway:local` ⇒ ★
★   mock-upstream 构建报 **exit 127**（★ ＝ 容器里没有 `go` ★）★
★   ⇒ ★ 而那句报错**完全看不出**是传错了镜像 ★
★   ⇒ ★ 而且它**第一次能起栈**是靠 buildkit 的**陈旧缓存**掩盖的 ★

★ 本门守住：★
★   ① **产物镜像 ≠ 基础镜像**（★ compose 里的产物标签必须写死、★ 不许被基础变量顶掉 ★）
★   ② **起栈前有守卫**（★ harness 必须 source 并调用那个守卫 ★
★      ⇒ ★ 且守卫**不能**被 `.env` 早退分支绕过去 ★）
★   ③ **守卫真的有牙**（★ 对着「有 go 的基础镜像」必须放行、★
★      对着「没有 go 的产物镜像」必须拦下、★ 且报错里要带**可抄的替代值** ★）
★   ④ **URSM 模式必须钉死**（★ L354 轮实测出的第七处量具不一致 ★）

★ 零外部依赖：★ 纯 python3 标准库；★ 行为部分需要 docker（★ 缺 docker 时**跳过**、★ 不算失败 ★）。
"""
from __future__ import annotations

import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
GUARD = Path(os.environ.get(
    "MOCK_ONLY_GUARD",
    str(ROOT / "tests" / "mock-system-test" / "base-image-guard.sh")))
HARNESS = Path(os.environ.get(
    "MOCK_ONLY_HARNESS",
    str(ROOT / "tests" / "mock-system-test" / "run-mock-only.sh")))
COMPOSE = Path(os.environ.get(
    "MOCK_ONLY_COMPOSE",
    str(ROOT / "tests" / "mock-system-test" / "docker-compose.mock-only.yml")))

FAILURES: list[str] = []
PASSED = 0
SKIPPED = 0

# ★ 负控的子进程必须**不再**跑负控 ⇒ ★ 否则无限递归 ★
IN_NEGATIVE_CONTROL = os.environ.get("MOCK_ONLY_GUARD_NEGATIVE") == "1"


def check(name: str, condition: bool, detail: str = "") -> None:
    global PASSED
    if condition:
        PASSED += 1
        print(f"  ✓ {name}")
    else:
        FAILURES.append(f"{name}：{detail}")
        print(f"  ✗ {name} —— {detail}")


def skip(name: str, why: str) -> None:
    global SKIPPED
    SKIPPED += 1
    print(f"  ○ {name} —— SKIP：{why}")


def bash_func_body(text: str, name: str) -> str | None:
    """★ 取一个顶层 bash 函数的函数体（★ 顶层函数的收尾 '}' 在第 0 列 ★）。"""
    m = re.search(rf"^{re.escape(name)}\(\)\s*\{{", text, re.M)
    if not m:
        return None
    start = m.end()
    end = text.find("\n}", start)
    if end == -1:
        return None
    return text[start:end]


def run_guard(var: str, image: str, cmd: str, default: str) -> tuple[int, str]:
    """★ 真跑一次守卫，★ 返回（退出码、★ stderr）★。"""
    proc = subprocess.run(
        ["bash", "-c",
         'source "$1" || exit 3; '
         'assert_base_image_has_cmd "$2" "$3" "$4" "$5"',
         "_", str(GUARD), var, image, cmd, default],
        capture_output=True, text=True)
    return proc.returncode, proc.stderr


def case_compose_wiring() -> None:
    """★ A：★ 产物镜像标签与基础镜像变量必须分开 ★"""
    print("\n[1] compose 接线：★ 产物镜像 ≠ 基础镜像 ★")
    if not COMPOSE.exists():
        check("A0 compose 存在", False, f"{COMPOSE} 不存在")
        return
    text = COMPOSE.read_text(encoding="utf-8")
    code = [ln for ln in text.splitlines() if not ln.strip().startswith("#")]

    out_tags = {m.group(1) for m in re.finditer(r"^\s*image:\s*(\S+)\s*$", "\n".join(code), re.M)}
    check("A1 compose 里的产物镜像标签是写死的 lgw-mock-only-gateway:local",
          bool(out_tags & {
              "lgw-mock-only-gateway:local",
              "${MOCK_GATEWAY_IMAGE:-lgw-mock-only-gateway:local}",
          }),
          f"实得 {sorted(out_tags)}")

    # ★ 基础镜像**不许**被写成产物镜像标签（★ 那正是本轮踩的坑 ★）
    bad = [ln.strip() for ln in code
           if "GO_BASE_IMAGE" in ln and "lgw-mock-only-gateway" in ln]
    check("A2 基础镜像变量不许指向产物镜像（★ 那是 exit 127 的来源 ★）",
          not bad, "；".join(bad))

    check("A3 基础镜像走 ${MOCK_GO_IMAGE:-…} 形态",
          any("GO_BASE_IMAGE: ${MOCK_GO_IMAGE" in ln for ln in code),
          "compose 里找不到 GO_BASE_IMAGE: ${MOCK_GO_IMAGE:-…}")

    check("A4 compose 头部写明了这些变量是**基础镜像**",
          "base images" in text.lower() and "MOCK_GO_IMAGE" in text,
          "compose 头部没写 base images / MOCK_GO_IMAGE")


def case_harness_guard() -> None:
    """★ B：★ harness 必须 source 并调用守卫、★ 且调用点在起栈之前 ★"""
    print("\n[2] harness 接线：★ 起栈前必须过守卫 ★")
    if not HARNESS.exists():
        check("B0 harness 存在", False, f"{HARNESS} 不存在")
        return
    text = HARNESS.read_text(encoding="utf-8")

    check("B1 harness source 了 base-image-guard.sh",
          re.search(r"^\s*(source|\.)\s+\"?\$?\{?SCRIPT_DIR\}?/base-image-guard\.sh\"?", text, re.M)
          is not None,
          "没找到 source base-image-guard.sh")
    check("B2 harness 调用了守卫（★ assert_base_image_has_cmd ★）",
          "assert_base_image_has_cmd" in text, "没找到守卫调用")

    up_body = bash_func_body(text, "stack_up")
    check("B3 stack_up 存在", up_body is not None, "找不到 stack_up()")
    if up_body is None:
        return

    # ★ 守卫调用必须在 stack_up 里、★ 且在 compose up 之前 ★
    guard_at = up_body.find("assert_base_images")
    # 2026-12-07 起 stack_up 写成 up_flags=(-d) 再 ${COMPOSE[@]} up "${up_flags[@]}"。
    # 只找字面 "up -d" 会得到 -1，把已经放在 compose up 之前的守卫误判为缺失。
    compose_at = -1
    for marker in ("up -d", '"${COMPOSE[@]}" up', "compose up"):
        at = up_body.find(marker)
        if at >= 0 and (compose_at < 0 or at < compose_at):
            compose_at = at
    check("B4 stack_up 里、★ 在 compose up 之前调用了守卫",
          0 <= guard_at < compose_at,
          f"guard@{guard_at} compose@{compose_at}")

    # ★ ★★ 关键：★ 守卫**不能**只写在 pick_env 里 ★
    # ★ 因为 pick_env 在 `.env` 存在时会**提前 return 0**（★ 那是宿主机钉镜像的分支 ★）
    # ★ ⇒ ★ 守卫写在 pick_env 里、★ 那条分支就绕过了它 ★
    pick_body = bash_func_body(text, "pick_env") or ""
    check("B5 守卫调用**不在** pick_env 里（★ 否则 .env 分支会绕过它 ★）",
          "assert_base_image_has_cmd" not in pick_body,
          "守卫写在 pick_env 里 ⇒ .env 早退分支会绕过它")

    # ★ 守卫用的取值必须能覆盖 .env 里钉的镜像（★ 否则 .env 分支拿不到值 ★）
    check("B6 harness 有「有效取值」解析（★ shell → .env → compose 默认 ★）",
          "mock_base_image_value" in text,
          "harness 里没有 mock_base_image_value ⇒ .env 分支取不到基础镜像值")


def case_guard_teeth() -> dict[str, bool]:
    """★ C：★ 守卫对「有 go 的基础镜像」放行、★ 对「产物镜像」拦下 ★"""
    print("\n[3] 守卫行为：★ 放行 / 拦下 ★")
    result: dict[str, bool] = {}
    if not GUARD.exists():
        check("C0 守卫文件存在", False, f"{GUARD} 不存在")
        return result
    if shutil.which("docker") is None:
        skip("C1–C4 行为验证", "本机没有 docker")
        return result

    base = "golang:1.27.4-alpine"
    probe = subprocess.run(["docker", "image", "inspect", base],
                           capture_output=True, text=True)
    if probe.returncode != 0:
        skip("C1–C4 行为验证", f"本机没有 {base} 基础镜像")
        return result

    rc, err = run_guard("MOCK_GO_IMAGE", base, "go", base)
    result["base_ok"] = rc == 0
    check("C1 有 go 的基础镜像 ⇒ 守卫放行", rc == 0, f"退出码={rc} stderr={err[:200]}")

    product = "lgw-mock-only-gateway:local"
    out_img = subprocess.run(["docker", "image", "inspect", product],
                             capture_output=True, text=True)
    if out_img.returncode != 0:
        skip("C2–C4 产物镜像负控", f"本机没有 {product}")
        return result

    rc2, err2 = run_guard("MOCK_GO_IMAGE", product, "go", base)
    result["product_blocked"] = rc2 != 0
    check("C2 产物镜像（★ 没有 go 工具链 ★）⇒ 守卫必须拦下",
          rc2 != 0, f"退出码={rc2} ⇒ ★ 拦不住本轮那个 exit 127 ★")

    check("C3 拦下时报错里必须带**可抄的替代值**",
          base in err2, f"stderr 里没有 {base}：{err2[:300]}")
    check("C4 拦下时报错里必须点名变量（★ 要让人知道改哪个 ★）",
          "MOCK_GO_IMAGE" in err2, f"stderr 里没有变量名：{err2[:300]}")

    # ★ 同一张产物镜像当**运行时基础镜像**用（★ sh 探测会通过、★ 必须靠产物标记拦住 ★）
    rc3, err3 = run_guard("MOCK_RUNTIME_IMAGE", product, "sh", "alpine:3.22")
    check("C5 产物镜像当运行时基础镜像 ⇒ 同样必须拦下",
          rc3 != 0, f"退出码={rc3} ⇒ ★ 只查标签不够、★ 产物标记没生效 ★")
    return result


def case_negative_control(result: dict[str, bool]) -> None:
    """★ D：★ 负控：★ 把守卫改成永远放行 ⇒ C2 必须翻红 ★"""
    print("\n[4] 负控：★ 证明门有牙 ★")
    if IN_NEGATIVE_CONTROL:
        print("  ○ D —— SKIP：★ 负控子进程里不再跑负控（★ 防无限递归 ★）")
        return
    if not GUARD.exists():
        check("D0 守卫文件存在", False, f"{GUARD} 不存在")
        return
    if not result.get("product_blocked"):
        skip("D1 负控", "★ C2 本轮被跳过（★ 没有 docker 或没有产物镜像 ★）⇒ 负控无从谈起 ★")
        return
    with tempfile.TemporaryDirectory() as td:
        bad = Path(td) / "guard_bad.sh"
        src = GUARD.read_text(encoding="utf-8")
        # ★ 把守卫的**判定体整个换掉**（★ 让它永远放行 ★）
        broken, n = re.subn(
            r"assert_base_image_has_cmd\(\)\s*\{.*?\n\}",
            "assert_base_image_has_cmd() {\n  return 0\n}",
            src, count=1, flags=re.S)
        check("D0 负控改坏生效（★ 守卫体被替换掉 ★）", n == 1 and broken != src,
              "负控替换没生效")
        if n != 1:
            return
        bad.write_text(broken, encoding="utf-8")
        env = dict(os.environ,
                   MOCK_ONLY_GUARD=str(bad),
                   MOCK_ONLY_GUARD_NEGATIVE="1")
        proc = subprocess.run([sys.executable, str(Path(__file__).resolve())],
                              capture_output=True, text=True, env=env)
        out = proc.stdout
        check("D1 负控把守卫改弱后、★ C2 那条判据应当翻红（★ 证明 C2 真在测守卫 ★）",
              "✗ C2" in out,
              "改弱守卫后 C2 仍然是绿 ⇒ ★ C2 没在真的测守卫 ★")


def case_ursm_mode_pinned() -> None:
    """★ E：★ URSM 模式必须钉死（★ L354 轮实测出的第七处量具不一致 ★）"""
    print("\n[5] URSM 模式口径：★ 钉死、★ 不许继承默认值 ★")
    if not COMPOSE.exists():
        check("E0 compose 存在", False, f"{COMPOSE} 不存在")
        return
    text = COMPOSE.read_text(encoding="utf-8")

    m = re.search(r"^\s*URSM_V2_MODE:\s*\"?([A-Za-z0-9_\-]+)\"?\s*$", text, re.M)
    check("E1 compose 显式钉了 URSM_V2_MODE",
          m is not None,
          "compose 里找不到 URSM_V2_MODE ⇒ ★ 它继承默认值 authoritative ★")
    mode = m.group(1) if m else ""
    check("E2 钉的值**不是** authoritative（★ mock 栈的数据面身份没有租户 ★）",
          mode in ("shadow", "off"),
          f"URSM_V2_MODE={mode!r} ⇒ ★ authoritative 会硬拒空租户 seed ★")
    check("E3 compose 里写明了「租户」这个理由（★ 口径与理由不许脱钩 ★）",
          "租户" in text,
          "compose 头部没写明租户口径 ⇒ ★ 后人会不知道为什么钉这个 ★")
    check("E4 mock 栈的数据面身份是环境静态键（★ 耦合关系要留在文件里 ★）",
          "LLM_GATEWAY_API_KEY" in text,
          "compose 里没有 LLM_GATEWAY_API_KEY ⇒ ★ 静态键这条前提变了 ★")


def main() -> int:
    print("mock-only 基础镜像口径契约门（L354 轮）")
    print(f"  guard   : {GUARD}")
    print(f"  harness : {HARNESS}")
    print(f"  compose : {COMPOSE}")
    case_compose_wiring()
    case_harness_guard()
    teeth = case_guard_teeth()
    case_negative_control(teeth)
    case_ursm_mode_pinned()
    print()
    if FAILURES:
        print(f"结果: {PASSED} 通过, {len(FAILURES)} 失败" + (f", {SKIPPED} 跳过" if SKIPPED else ""))
        for f in FAILURES:
            print(f"  ✗ {f}")
        return 1
    print(f"结果: {PASSED} 通过, 0 失败" + (f", {SKIPPED} 跳过" if SKIPPED else ""))
    return 0


if __name__ == "__main__":
    sys.exit(main())
