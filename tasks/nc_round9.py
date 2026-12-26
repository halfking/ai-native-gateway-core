#!/usr/bin/env python3
"""R9 负控 harness：每组负控必须「变红」，且还原后 sha256 逐字节一致。"""
import hashlib, os, shutil, subprocess, sys, tempfile

REPO = os.path.dirname(os.path.dirname(os.path.realpath(__file__)))
sys.path.insert(0, os.path.join(REPO, "scripts", "lib"))
import gocache

def sha(path):
    return hashlib.sha256(open(path, "rb").read()).hexdigest()

def run_tests(pattern):
    r = subprocess.run(["go", "test", "./mcp/", "-run", pattern, "-count=1"],
                       cwd=REPO, env=gocache.env("mutate", REPO), capture_output=True, text=True)
    return r.returncode, r.stdout + r.stderr

def apply(path, old, new):
    p = os.path.join(REPO, path)
    src = open(p, encoding="utf-8").read()
    assert old in src, f"anchor not found in {path}"
    open(p, "w", encoding="utf-8").write(src.replace(old, new, 1))

# ── 负控定义：(名称, 文件, 旧片段, 新片段, 必须变红的测试正则) ──
NEG_CONTROLS = [
    # NC-R9-E：把「值位归属键判定」短路成「永不脱敏」⇒ 自由文本位漏过 ⇒ 必须变红
    ("NC-R9-E", "mcp/schema_mask.go",
     "case cur.isObject && cur.hasPending && schemaFreeTextValueKeys[cur.pendingKey]:",
     "case cur.isObject && cur.hasPending && false && schemaFreeTextValueKeys[cur.pendingKey]:",
     "TestRound9SchemaFreeTextIsStillMasked|TestRound9SchemaDefaultAndExampleAreMasked|TestRound9ControlToolSchemaIsMasked"),
    # NC-R9-G：把**键名字面量本身**也过值级脱敏（★ 复现旧 `MaskJSONResult` 口径 ★）
    #   ⇒ 属性名被改写 ⇒ 必须变红
    #   ★ 注意：**不能**只改 `pendingKey`（那只是归属键，**不决定输出**）
    #   ⇒ ⇒ 负控必须改**真正写出键名字面量**的那一行 ★
    ("NC-R9-G", "mcp/schema_mask.go",
     "\t\t\t\tframes[len(frames)-1].pendingKey = value\n\t\t\t\tframes[len(frames)-1].hasPending = true\n\t\t\t\tout.WriteString(literal)",
     "\t\t\t\tframes[len(frames)-1].pendingKey = value\n\t\t\t\tframes[len(frames)-1].hasPending = true\n\t\t\t\tout.WriteString(r.MaskToolResult(literal))",
     "TestRound9SchemaPropertyNamesAreNotRewritten|TestRound9SchemaRequiredIdentifiersAreNotRewritten"),
    # NC-R9-H：把「数字字面量一律原样」改成「也过值级脱敏」⇒ minimum 变字符串 ⇒ 必须变红
    ("NC-R9-H", "mcp/schema_mask.go",
     "\t\t\tout.WriteString(raw[i:end])\n\t\t\tcur := top()",
     "\t\t\tout.WriteString(r.MaskToolResult(raw[i:end]))\n\t\t\tcur := top()",
     "TestRound9SchemaNumericLiteralsKeepTheirType"),
    # NC-R9-F：把 splitHostPort 退回 LastIndex 版本 ⇒ IPv6 对端不被采信 ⇒ 必须变红
    ("NC-R9-F", "mcp/bootstrap.go",
     "\thost, port, err := net.SplitHostPort(addr)\n\tif err == nil {\n\t\treturn host, port, nil\n\t}",
     "\thost, port, err := \"\", \"\", fmt.Errorf(\"nc\")\n\tif err == nil {\n\t\treturn host, port, nil\n\t}",
     "TestRound9IPv6PeerIsTrustedWhenConfigured"),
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
        print(f"[{name}] 还原后 sha256 一致={identical}  ({before_sha[:16]}… / {after_sha[:16]}…)")
        if not identical:
            failures.append(name + ":sha")
    if failures:
        print("NEGATIVE_CONTROL_FAILED:", failures)
        return 1
    print("ALL_NEGATIVE_CONTROLS_RED_AND_RESTORED")
    return 0

sys.exit(main())
