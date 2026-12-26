#!/usr/bin/env python3
"""R11 负控 harness：每组负控必须「变红」，且还原后 sha256 逐字节一致。

★ 与第八轮 R8-2 / 第九轮 NC-R9-G / 第十轮 NC-R10 同族纪律 ★：
  **负控自己也要被验证**
  ⇒ 负控必须改「真正决定输出」的那一行
  ⇒ 改「归属键」这类「不决定输出」的中间态 ⇒ 负控不会红 ⇒ 等于没测。

★ 本轮的三条负控对应三条缺陷 ★：
  NC-R11-A ⇒ R11-1（数据面清单面**改写契约**：工具名 / schema 的契约位）
  NC-R11-B ⇒ R11-2（审计环带上游自述的自由文本）
  NC-R11-C ⇒ R11-3（控制面的智能体自由文本）
  NC-R11-D ⇒ R11-3（控制面的技能自由文本）
  NC-R11-E ⇒ R11-1 的另一半（数据面 schema 走**值级**脱敏器）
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
    # NC-R11-A：把数据面清单面改回「整份 payload 过**值级**脱敏器」
    #   ⇒ 值级脱敏器**按设计**改写键名 ⇒ ⇒ 工具名 / schema 契约位被改写
    #   ⇒ ⇒ `TestRound11DataPlanePreservesContractFields` 必须变红
    #   ⇒ ⇒ `TestRound11DataPlaneListedToolIsCallable` 也必须变红（404）
    (
        "NC-R11-A",
        "mcp/server.go",
        '\tpayload := map[string]any{"tools": maskToolViewsForDataPlane(views, g.redactor)}\n'
        '\traw, err := json.Marshal(payload)\n'
        '\tif err != nil {\n'
        '\t\treturn nil, Errorf(CodeInternalError, "marshal tools list: %s", err.Error()), http.StatusInternalServerError\n'
        '\t}\n'
        '\tif g.redactor != nil {\n'
        '\t\t// ★ fail-closed：清单**必须**是合法 JSON ⇒ 不可解析 ⇒ 不交出清单。\n'
        '\t\tvar probe map[string]any\n'
        '\t\tif err := decodeJSONUseNumber(raw, &probe); err != nil {\n'
        '\t\t\treturn nil, Errorf(CodeInternalError, "mask tools list failed"), http.StatusInternalServerError\n'
        '\t\t}\n'
        '\t}',
        '\tpayload := map[string]any{"tools": views}\n'
        '\traw, err := json.Marshal(payload)\n'
        '\tif err != nil {\n'
        '\t\treturn nil, Errorf(CodeInternalError, "marshal tools list: %s", err.Error()), http.StatusInternalServerError\n'
        '\t}\n'
        '\tif g.redactor != nil {\n'
        '\t\tmasked := g.redactor.MaskJSONResult(string(raw))\n'
        '\t\traw = []byte(masked)\n'
        '\t}',
        "TestRound11DataPlane",
    ),
    # NC-R11-B：把审计环的 `Work` 填值退回**原样**
    #   ⇒ ⇒ 明文 PII 落进审计环（**长期留存面**）⇒ 必须变红
    (
        "NC-R11-B",
        "mcp/server.go",
        "\t\tevent.Work = maskAuditFreeText(adapter.Work[0])",
        "\t\tevent.Work = adapter.Work[0]",
        "TestRound11AuditRing",
    ),
    # NC-R11-C：把智能体的脱敏摘掉（列表面）
    #   ⇒ ⇒ `GET /agents` 原样回出 ⇒ 必须变红
    (
        "NC-R11-C",
        "mcp/control.go",
        "\tmasked = append(masked, c.gateway.maskAgentForControl(a))",
        "\tmasked = append(masked, a)",
        "TestRound11ControlAgentAndSkill",
    ),
    # NC-R11-D：把技能的脱敏摘掉（列表面）
    #   ⇒ ⇒ `GET /skills` 原样回出 ⇒ 必须变红
    (
        "NC-R11-D",
        "mcp/control.go",
        "\tmasked = append(masked, c.gateway.maskSkillForControl(s))",
        "\tmasked = append(masked, s)",
        "TestRound11ControlAgentAndSkill",
    ),
    # NC-R11-E：把数据面的 schema 脱敏摘掉（**回到修法之前**）
    #   ⇒ ⇒ schema 里的自由文本（`description`）原样回出
    #   ⇒ ⇒ `TestRound11DataPlanePreservesContractFields` 必须变红
    (
        "NC-R11-E",
        "mcp/server.go",
        "\t\tmaskedSchema := g.maskToolSchema(t.InputSchema)",
        "\t\tmaskedSchema := t.InputSchema",
        "TestRound11DataPlane",
    ),
    # NC-R11-F：把**注解**的脱敏摘掉
    #   ⇒ ⇒ 上游注解里的自由文本（`title`）原样回出 ⇒ 必须变红
    (
        "NC-R11-F",
        "mcp/server.go",
        "\t\tmasked.Annotations = maskAnnotationsForDataPlane(v.Annotations, r)",
        "\t\tmasked.Annotations = v.Annotations",
        "TestRound11DataPlaneAnnotations",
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

