#!/usr/bin/env python3
"""R12 负控 harness：每组负控必须「变红」，且还原后 sha256 逐字节一致。

★ 与第八轮 R8-2 / 第九轮 NC-R9-G / 第十轮 NC-R10 / 第十一轮 NC-R11 同族纪律 ★：
  **负控自己也要被验证**
  ⇒ 负控必须改「真正决定输出」的那一行
  ⇒ 改「归属键」这类「不决定输出」的中间态 ⇒ 负控不会红 ⇒ 等于没测。

★ 本轮的四条负控对应四条缺陷 ★：
  NC-R12-A ⇒ R12-1（兄弟发现面：资源的 `uri` / 提示词的 `name` 被改写）
  NC-R12-B ⇒ R12-2（审计环的脱敏器不跟 `MCP_GATEWAY_MASK_PII` 走 ⇒ 口径分裂）
  NC-R12-C ⇒ R12-3（`_meta.raw_name` 明文回出 ⇒ R11-1 引入的泄漏回归）
  NC-R12-D ⇒ R12-4（技能的 manifest **键名**被改写 ⇒ 改契约）
"""
import hashlib
import os
import shutil
import subprocess
import sys
import tempfile

REPO = os.path.dirname(os.path.dirname(os.path.realpath(__file__)))
sys.path.insert(0, os.path.join(REPO, "scripts", "lib"))
import gocache


def sha(path):
    with open(path, "rb") as fh:
        return hashlib.sha256(fh.read()).hexdigest()


def run_tests(pattern):
    r = subprocess.run(
        ["go", "test", "./mcp/", "-run", pattern, "-count=1"],
        cwd=REPO, env=gocache.env("mutate", REPO),
        capture_output=True,
        text=True,
    )
    return r.returncode, r.stdout + r.stderr


def apply(path, old, new):
    p = os.path.join(REPO, path)
    with open(p, encoding="utf-8") as fh:
        src = fh.read()
    assert old in src, f"anchor not found in {path}: {old[:80]!r}"
    with open(p, "w", encoding="utf-8") as fh:
        fh.write(src.replace(old, new, 1))


# ── 负控定义：(名称, 文件, 旧片段, 新片段, 必须变红的测试正则) ──
NEG_CONTROLS = [
    # NC-R12-A：把转发面的清单脱敏退回「整份过**值级**脱敏器」
    #   ⇒ ⇒ 资源的 `uri` / 提示词的 `name` 被改写 ⇒ 必须变红
    (
        "NC-R12-A",
        "mcp/server.go",
        "\t\tmasked, ok := maskForwardListContractChecked(merged, g.redactor)",
        "\t\tmasked, ok := maskForwardResult(merged, g.redactor)",
        "TestRound12Forward",
    ),
    # NC-R12-B：把审计环的脱敏器退回**硬编码** `NewRedactor(true)`
    #   ⇒ ⇒ `MCP_GATEWAY_MASK_PII=0` 时两个面**分裂** ⇒ 必须变红
    (
        "NC-R12-B",
        "mcp/server.go",
        "\treturn auditRedactorFor(maskPIIEnabled()).Mask(text)",
        "\treturn NewRedactor(true).Mask(text)",
        "TestRound12AuditRing",
    ),
    # NC-R12-C：把 `_meta` 的脱敏摘掉（回到 R11-1 的「整块原样」）
    #   ⇒ ⇒ 上游原始名明文回出 ⇒ 必须变红
    (
        "NC-R12-C",
        "mcp/server.go",
        "\t\tmasked.Meta = maskToolMetaForDataPlane(v.Meta, r)",
        "\t\tmasked.Meta = v.Meta",
        "TestRound12DataPlaneMeta",
    ),
    # NC-R12-D：把技能的 manifest 退回**值级** `MaskJSONResult`
    #   ⇒ ⇒ manifest 的**键名**被改写 ⇒ 必须变红
    (
        "NC-R12-D",
        "mcp/server.go",
        "\t\tmasked := maskManifestValues(g.redactor, string(s.Manifest))",
        "\t\tmasked := g.redactor.MaskJSONResult(string(s.Manifest))",
        "TestRound12SkillManifest",
    ),
]


def main():
    failures = []
    for name, path, old, new, pattern in NEG_CONTROLS:
        full = os.path.join(REPO, path)
        backup = tempfile.mktemp()
        shutil.copyfile(full, backup)
        before_sha = sha(full)
        try:
            apply(path, old, new)
            rc, out = run_tests(pattern)
            red = rc != 0
            print(f"[{name}] 变红={red} rc={rc}")
            if not red:
                failures.append(name)
                print(out[-3000:])
        finally:
            shutil.copyfile(backup, full)
            after_sha = sha(full)
        identical = before_sha == after_sha
        print(
            f"[{name}] 还原后 sha256 一致={identical}  "
            f"({before_sha[:16]}… / {after_sha[:16]}…)"
        )
        if not identical:
            failures.append(name + ":sha")
    if failures:
        print("NEGATIVE_CONTROL_FAILED:", failures)
        return 1
    print("ALL_NEGATIVE_CONTROLS_RED_AND_RESTORED")
    return 0


sys.exit(main())
