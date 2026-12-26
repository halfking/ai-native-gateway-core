#!/usr/bin/env python3
"""R13 负控 harness：每组负控必须「变红」，且还原后 sha256 逐字节一致。

★ 与第八轮 R8-2 / 第九轮 NC-R9-G / 第十轮 NC-R10 / 第十一轮 NC-R11 /
  第十二轮 NC-R12 同族纪律 ★：
  **负控自己也要被验证**
  ⇒ 负控必须改「真正决定输出」的那一行
  ⇒ 改「归属键」这类「不决定输出」的中间态 ⇒ 负控不会红 ⇒ 等于没测。

★ 本轮的四条负控对应四条缺陷 ★：
  NC-R13-A ⇒ R13-1（审批的申请理由不过脱敏器）
  NC-R13-B ⇒ R13-2（工具的原始名不过脱敏器）
  NC-R13-C ⇒ R13-3 / R13-4（审计写入前不过脱敏器）
  NC-R13-D ⇒ R13-5（manifest 的键名位不过脱敏器）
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
    # NC-R13-A：把审批的脱敏摘掉
    #   ⇒ ⇒ 申请理由原样回出 ⇒ 必须变红
    (
        "NC-R13-A",
        "mcp/control.go",
        '\t_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", c.gateway.maskApprovalForControl(in))',
        '\t_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", in)',
        "TestRound13ApprovalReason",
    ),
    # NC-R13-B：把工具原始名的脱敏摘掉
    #   ⇒ ⇒ 四条面原样回出上游自述的原始名 ⇒ 必须变红
    (
        "NC-R13-B",
        "mcp/server.go",
        "\tt.RawName = g.maskControlText(t.RawName)",
        "\tt.RawName = t.RawName",
        "TestRound13ToolRawName",
    ),
    # NC-R13-C：把审计写入前的脱敏摘掉
    #   ⇒ ⇒ 审计环带上明文工具名与 detail ⇒ 必须变红
    (
        "NC-R13-C",
        "mcp/audit.go",
        "\tev = maskAuditEventFreeText(ev)",
        "\t// NC-R13-C: masking removed",
        "TestRound13AuditRing",
    ),
    # NC-R13-D：把 manifest 键名的脱敏摘掉
    #   ⇒ ⇒ PII 从键名位漏出 ⇒ 必须变红
    (
        "NC-R13-D",
        "mcp/server.go",
        "\t\t\t\tmasked := r.Mask(value)\n"
        "\t\t\t\t// ★ 键名**总是**登记进作用域（★ 与 `MaskJSONResult` 同款 ★）",
        "\t\t\t\tmasked := value\n"
        "\t\t\t\t// ★ 键名**总是**登记进作用域（★ 与 `MaskJSONResult` 同款 ★）",
        "TestRound13SkillManifestKeyName",
    ),
    # NC-R13-E：把 `Method` / `Reason` 的脱敏摘掉
    #   ⇒ ⇒ 客户端自填的方法名原样进审计环 ⇒ 必须变红
    (
        "NC-R13-E",
        "mcp/server.go",
        "\tif ev.Method != \"\" {\n\t\tev.Method = maskAuditFreeText(ev.Method)\n\t}\n"
        "\tif ev.Reason != \"\" {\n\t\tev.Reason = maskAuditFreeText(ev.Reason)\n\t}",
        "\t// NC-R13-E: method/reason masking removed",
        "TestRound13AuditRingMasksClientMethodName",
    ),
    # NC-R13-F：把 `Detail` 的**递归**摘掉（退回只遮顶层字符串）
    #   ⇒ ⇒ 嵌套容器内部（`[]string` 的 scope）原样 ⇒ 必须变红
    (
        "NC-R13-F",
        "mcp/server.go",
        "\t\tdetail[k] = maskAuditDetailValue(v)",
        "\t\ts, _ := v.(string)\n\t\tdetail[k] = maskAuditFreeText(s)",
        "TestRound13AuditRingMasksNestedDetail",
    ),
    # NC-R13-G：把控制面**凭证**的脱敏摘掉
    #   ⇒ ⇒ 凭证的七个用户自填自由文本位原样回出 ⇒ 必须变红
    (
        "NC-R13-G",
        "mcp/control.go",
        "\t\tkeys[i] = c.gateway.maskKeyForControl(keys[i])",
        "\t\t// NC-R13-G: key masking removed",
        "TestRound13ControlPlaneKeyFreeText",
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
