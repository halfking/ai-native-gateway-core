#!/usr/bin/env python3
"""★ mock-only 构建**上下文体积**契约门（★ 2026-12-05 L355 轮 ★）。

★ 为什么要有这道门：★
★ L354 轮登记的「构建卡死」在 L355 轮**定位到真根因**：
★ `docker compose build --progress plain` 逐拍显示卡在
★ `#6 [internal] load build context`、★ 上下文已传到 **2.88GB 还在涨** ★
★ 而各步 CPU≈0.02% ⇒ ★ **不是 buildkit 卡死、★ 是纯 IO 在搬一个 10GB 的上下文** ★
★ ⇒ ★ 仓内占用实测：★ `.build-local/` **8.6GB**（★ 全是 Go 编译缓存 ★）
★ ＋ `web/` 627MB ＋ `docs/` 195MB ＋ `web-mobile/` 139MB
★ ＋ 根目录 `./gateway`（**118MB 的本地 Mach-O 二进制**）＋ `test-reports/` 78MB
★ ⇒ ★ 合计 **≈10GB** ★

★ 本门守住：★
★   ① **必排项不许丢**：★ 上面那几个可再生的大件必须仍在 .dockerignore 里 ★
★   ② **必留项不许被排**：★ 构建真正需要的输入（★ vendor／i18n／config／web/dist／
★      `.build-local/llm-gateway-go`（★ `Dockerfile.local-arm64` 的 COPY 源 ★）★）
★      一旦被误排 ⇒ ★ 镜像会在**别的**构建里悄悄坏掉 ★
★   ③ **上下文必须是有界的**：★ 按 .dockerignore 规则实算有效上下文体积 ★
★      ⇒ ★ 超过上限就红（★ 这就是「构建卡死」的可测形态 ★）★

★ 零外部依赖：★ 纯 python3 标准库；★ 不调 docker。
"""
from __future__ import annotations

import os
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
DOCKERIGNORE = Path(os.environ.get(
    "MOCK_ONLY_DOCKERIGNORE",
    str(ROOT / ".dockerignore")))

# ★ 负控的子进程必须**不再**跑负控 ⇒ ★ 否则无限递归 ★
IN_NEGATIVE_CONTROL = os.environ.get("MOCK_ONLY_GUARD_NEGATIVE") == "1"

FAILURES: list[str] = []
PASSED = 0
SKIPPED = 0

# ★ 有效上下文的体积上限（★ 实测瘦身后 ≈0.5GB、★ 留足余量 ★）
CONTEXT_LIMIT_BYTES = 2 * 1024 * 1024 * 1024

# ★ 必须排除的可再生大件（★ 规则文本按「.dockerignore 里必须有这一行」判定 ★）
REQUIRED_EXCLUSIONS = [
    ".build-local/.gocache-*",
    "/gateway",
    "test-reports/",
    "web-mobile/node_modules",
]

# ★ 必须**不许**被排除的构建输入（★ 相对仓根 ★）
# ★ 第二项＝「此刻必须存在」；★ 第一项＝「只要求不被规则排除」★
# ★   （★ `.build-local/llm-gateway-go` 是 `Dockerfile.local-arm64` 的 COPY 源、★
# ★     ★ 由本地 arm64 构建脚本在 docker build **之前**生成、★ 此刻可以不存在 ★
# ★     ★ 但**绝不能**被 .dockerignore 排掉 —— ★ 否则那条 COPY 会突然坏掉 ★）
REQUIRED_INPUTS = [
    ("go.mod", True),
    ("go.sum", True),
    ("vendor", True),
    ("i18n/locales", True),
    ("config.example.yaml", True),
    ("web/src", True),
    # web/dist 被 .gitignore 的 dist/ 忽略，干净检出里不存在；仍要求不被 .dockerignore 排除。
    ("web/dist", False),
    (".build-local/llm-gateway-go", False),
]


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


def load_rules() -> list[tuple[str, bool]]:
    """★ 返回 (pattern, negated) 列表 ★。"""
    out: list[tuple[str, bool]] = []
    for raw in DOCKERIGNORE.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        neg = line.startswith("!")
        if neg:
            line = line[1:].strip()
        line = line.rstrip("/")
        if line:
            out.append((line, neg))
    return out


def rule_to_regex(pattern: str) -> re.Pattern[str]:
    """★ 把一条 .dockerignore 规则编成正则 ★（★ 语义贴近 moby 的 patternmatcher ★）。"""
    anchored = pattern.startswith("/")
    pat = pattern.lstrip("/")
    parts: list[str] = []
    for ch in pat:
        if ch == "*":
            parts.append("[^/]*")
        elif ch == "?":
            parts.append("[^/]")
        else:
            parts.append(re.escape(ch))
    body = "".join(parts)
    # ★ `**` 已被上面的逐字符编译拆成两个 `[^/]*` ⇒ ★ 这里按「跨目录」重编 ★
    body = re.sub(r"\[\^/\]\*\[\^/\]\*", ".*", body)
    if anchored:
        return re.compile("^" + body + "(/.*)?$")
    if "/" not in pat:
        # ★ 不含斜杠的规则按「基名 anywhere」匹配（★ 与 moby 一致 ★）
        return re.compile("(^|/)" + body + "(/.*)?$")
    return re.compile("^" + body + "(/.*)?$")


def is_excluded(rel: str, compiled: list[tuple[re.Pattern[str], bool]]) -> bool:
    excluded = False
    for rx, neg in compiled:
        if rx.match(rel):
            excluded = not neg
    return excluded


def effective_context_size(rules: list[tuple[str, bool]]) -> tuple[int, int, list[str]]:
    """★ 按规则实算有效上下文的（字节、文件数、被排掉的大件）★。"""
    compiled = [(rule_to_regex(p), n) for p, n in rules]
    total = 0
    files = 0
    skipped_big: list[str] = []

    def walk(rel_dir: str) -> None:
        nonlocal total, files
        abs_dir = ROOT / rel_dir if rel_dir else ROOT
        try:
            entries = list(os.scandir(abs_dir))
        except OSError:
            return
        for e in entries:
            name = e.name
            rel = f"{rel_dir}/{name}" if rel_dir else name
            try:
                is_dir = e.is_dir(follow_symlinks=False)
            except OSError:
                continue
            if is_excluded(rel, compiled):
                try:
                    size = e.stat(follow_symlinks=False).st_size
                except OSError:
                    size = 0
                skipped_big.append(f"{rel}（顶层条目 {size}B）")
                continue
            if is_dir:
                walk(rel)
            else:
                try:
                    total += e.stat(follow_symlinks=False).st_size
                    files += 1
                except OSError:
                    pass

    walk("")
    return total, files, skipped_big


def case_required_exclusions() -> None:
    print("\n[1] 必排项：★ 可再生的大件必须仍在 .dockerignore 里 ★")
    if not DOCKERIGNORE.exists():
        check("A0 .dockerignore 存在", False, f"{DOCKERIGNORE} 不存在")
        return
    text = DOCKERIGNORE.read_text(encoding="utf-8")
    rules = [ln.strip() for ln in text.splitlines()
             if ln.strip() and not ln.strip().startswith("#")]
    for want in REQUIRED_EXCLUSIONS:
        check(f"A {want} 在 .dockerignore 里", want in rules,
              f"没找到规则 `{want}` ⇒ ★ 构建上下文会重新被撑大 ★")


def case_required_inputs() -> None:
    print("\n[2] 必留项：★ 构建输入不许被误排 ★")
    if not DOCKERIGNORE.exists():
        return
    rules = load_rules()
    compiled = [(rule_to_regex(p), n) for p, n in rules]
    for want, must_exist in REQUIRED_INPUTS:
        p = ROOT / want
        excluded = is_excluded(want, compiled)
        ok = (not excluded) and (p.exists() or not must_exist)
        detail = ""
        if excluded:
            detail = f"{want} 被 .dockerignore 排掉 ⇒ ★ 镜像会在别的构建里悄悄坏掉 ★"
        elif must_exist and not p.exists():
            detail = f"{want} 不存在 ⇒ ★ 构建输入缺失 ★"
        check(f"B {want} {'存在且' if must_exist else ''}**未被**排除", ok, detail)


def case_context_size() -> None:
    print("\n[3] 上下文体积：★ 必须是有界的 ★")
    if not DOCKERIGNORE.exists():
        return
    rules = load_rules()
    total, files, _ = effective_context_size(rules)
    mb = total / (1024 * 1024)
    check(f"C1 有效上下文 {mb:.1f}MB < 上限 {CONTEXT_LIMIT_BYTES / (1024 * 1024):.0f}MB",
          total < CONTEXT_LIMIT_BYTES,
          f"实得 {total}B ⇒ ★ 这就是「构建卡死」的可测形态 ★")
    check(f"C2 有效上下文的文件数合理（★ 实得 {files} ★）", files > 1000,
          f"文件数只有 {files} ⇒ ★ 规则可能把源码也排掉了 ★")


def case_negative_control() -> None:
    """★ D：★ 负控：★ 把必排项删掉 ⇒ A 组必须翻红 ★"""
    print("\n[4] 负控：★ 证明门有牙 ★")
    if IN_NEGATIVE_CONTROL:
        print("  ○ D —— SKIP：★ 负控子进程里不再跑负控（★ 防无限递归 ★）")
        return
    if not DOCKERIGNORE.exists():
        check("D0 .dockerignore 存在", False, f"{DOCKERIGNORE} 不存在")
        return
    import subprocess
    import tempfile
    src = DOCKERIGNORE.read_text(encoding="utf-8")
    broken = "\n".join(ln for ln in src.splitlines()
                       if ".build-local/.gocache-*" not in ln) + "\n"
    check("D0 负控改坏生效（★ 必排项被删掉 ★）", broken != src,
          "负控替换没生效")
    if broken == src:
        return
    with tempfile.TemporaryDirectory() as td:
        bad = Path(td) / "dockerignore.bad"
        bad.write_text(broken, encoding="utf-8")
        env = dict(os.environ,
                   MOCK_ONLY_DOCKERIGNORE=str(bad),
                   MOCK_ONLY_GUARD_NEGATIVE="1")
        proc = subprocess.run([sys.executable, str(Path(__file__).resolve())],
                              capture_output=True, text=True, env=env)
        out = proc.stdout
        check("D1 负控删掉必排项后、★ A 组判据应当翻红（★ 证明 A 真在测 .dockerignore ★）",
              "✗ A .build-local/.gocache-*" in out,
              "删掉必排项后 A 仍然是绿 ⇒ ★ A 没在真的测 .dockerignore ★")


def main() -> int:
    print("mock-only 构建上下文体积契约门（L355 轮）")
    print(f"  dockerignore : {DOCKERIGNORE}")
    case_required_exclusions()
    case_required_inputs()
    case_context_size()
    case_negative_control()
    print()
    if FAILURES:
        print(f"结果: {PASSED} 通过, {len(FAILURES)} 失败")
        for f in FAILURES:
            print(f"  ✗ {f}")
        return 1
    print(f"结果: {PASSED} 通过, 0 失败")
    return 0


if __name__ == "__main__":
    sys.exit(main())
