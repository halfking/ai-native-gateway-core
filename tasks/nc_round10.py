#!/usr/bin/env python3
"""R10 负控 harness：每组负控必须「变红」，且还原后 sha256 逐字节一致。

★ 与第八轮 R8-2 / 第九轮 NC-R9-G 同族纪律 ★：**负控自己也要被验证**
  ⇒ 负控必须改**真正决定输出**的那一行 ⇒ 改「归属键」这类
  「不决定输出」的中间态 ⇒ 负控不会红 ⇒ 等于没测。
"""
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
    assert old in src, f"anchor not found in {path}: {old[:60]!r}"
    open(p, "w", encoding="utf-8").write(src.replace(old, new, 1))

# ── 负控定义：(名称, 文件, 旧片段, 新片段, 必须变红的测试正则) ──
NEG_CONTROLS = [
    # NC-R10-A：把「容器内自由文本」判定短路成「永不脱敏」
    #   ⇒ default / example 的**对象·数组**内部字符串漏过 ⇒ 必须变红
    ("NC-R10-A", "mcp/schema_mask.go",
     "\t\t\tcase cur.inFreeText:\n\t\t\t\tmasked = r.MaskToolResult(value)",
     "\t\t\tcase false && cur.inFreeText:\n\t\t\t\tmasked = r.MaskToolResult(value)",
     "TestRound10SchemaContainerFreeTextIsMasked"),

    # NC-R10-B：把**写响应面**的脱敏调用摘掉（适配器 PUT）
    #   ⇒ PUT /adapters 回出注册面原文 ⇒ 必须变红
    ("NC-R10-B", "mcp/control.go",
     '_ = httpx.WriteJSON(w, http.StatusOK, "application/json", controlAdapterView(c.gateway.maskAdapterForControl(merged), controlIdentity(r)))',
     '_ = httpx.WriteJSON(w, http.StatusOK, "application/json", controlAdapterView(merged, controlIdentity(r)))',
     "TestRound10ControlWriteResponsesAreMasked"),

    # NC-R10-C：把**工具 POST 响应面**的脱敏调用摘掉 ⇒ 必须变红
    ("NC-R10-C", "mcp/control.go",
     '_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", c.gateway.maskToolForControl(in))',
     '_ = httpx.WriteJSON(w, http.StatusCreated, "application/json", in)',
     "TestRound10ControlWriteResponsesAreMasked"),

    # NC-R10-D：把 XFF 解析退回「取第一跳」⇒ 伪造前缀被采信 ⇒ 必须变红
    #   ★ 必须改**真正写出返回值**的那一行 ★
    ("NC-R10-D", "mcp/bootstrap.go",
     "\t\t\tif !trustedProxyPeer(hop) {\n\t\t\t\tchainClient = hop\n\t\t\t\tbreak\n\t\t\t}",
     "\t\t\tif !trustedProxyPeer(hop) {\n\t\t\t\tchainClient = strings.TrimSpace(strings.Split(fwd, \",\")[0])\n\t\t\t\tbreak\n\t\t\t}",
     "TestRound10ClientIPIgnoresSpoofedXFFPrefix"),

    # NC-R10-E：把 X-Real-IP 的**互证**判定摘掉（无条件优先采信）
    #   ⇒ 211 的 nginx 原样透传客户端自带的 X-Real-IP ⇒ 伪造生效 ⇒ 必须变红
    ("NC-R10-E", "mcp/bootstrap.go",
     "\t\tif real := strings.TrimSpace(r.Header.Get(\"X-Real-IP\")); real != \"\" &&\n\t\t\tnet.ParseIP(real) != nil && real == chainClient {\n\t\t\treturn real\n\t\t}",
     "\t\tif real := strings.TrimSpace(r.Header.Get(\"X-Real-IP\")); real != \"\" &&\n\t\t\tnet.ParseIP(real) != nil {\n\t\t\treturn real\n\t\t}",
     "TestRound10ClientIPRejectsSpoofedXRealIP"),

    # NC-R10-F：把适配器的**兄弟自由文本**（DisplayName / UseCases / Tags / Work）脱敏摘掉
    #   ⇒ 同一响应体里一个遮了、四个没遮 ⇒ 必须变红
    ("NC-R10-F", "mcp/server.go",
     "\ta.DisplayName = g.maskControlText(a.DisplayName)\n\ta.Description = g.maskControlText(a.Description)\n\ta.Instructions = g.maskControlText(a.Instructions)\n\ta.UseCases = g.maskControlTexts(a.UseCases)\n\ta.Tags = g.maskControlTexts(a.Tags)\n\ta.Work = g.maskControlTexts(a.Work)",
     "\ta.Description = g.maskControlText(a.Description)\n\ta.Instructions = g.maskControlText(a.Instructions)",
     "TestRound10AdapterSiblingFreeTextIsMasked"),

    # NC-R10-G：把 /catalog 的三组数组改回**从原文克隆** ⇒ 目录面又漏 ⇒ 必须变红
    ("NC-R10-G", "mcp/catalog.go",
     "\t\t\tUseCases:    maskedAdapter.UseCases,\n\t\t\tTags:        maskedAdapter.Tags,\n\t\t\tWork:        maskedAdapter.Work,",
     "\t\t\tUseCases:    cloneStrings(adapter.UseCases),\n\t\t\tTags:        cloneStrings(adapter.Tags),\n\t\t\tWork:        cloneStrings(adapter.Work),",
     "TestRound10AdapterSiblingFreeTextIsMasked"),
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
