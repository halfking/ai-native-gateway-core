#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""第七轮负控实跑（★ 改坏 ⇒ 必须变红 ⇒ 还原后 sha256 逐字节一致 ★）。

★ 为什么要这个工具（★ 本轮实测的教训 ★）★★
	第一次跑负控时，**三条负控的变异根本编译不过** ⇒ shell 只看
	「go test 非零退出」⇒ ⇒ 把「编译失败」当成了「用例红了」
	⇒ ⇒ **假绿**（★ 负控自己也要被验证 ★）★
	⇒ ⇒ 所以这里把三条判据**分开**：
	  ① 变异后**必须能编译**（否则判 INVALID）
	  ② 用例**必须红**（否则判 NOT-RED）
	  ③ 还原后 sha256 **必须逐字节一致**（否则整个收口不可信）
"""

import hashlib
import os
import re
import shutil
import subprocess
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

# ★ 子进程走【专用 GOCACHE】⇒ 不往用户的全局缓存里写「随树变化而失效」的一次性产物 ★
# ★（★ 与 scripts/mutate-dangling-relation-gate.py 等仓内脚本同款 ★
# ★   ⇒ ⇒ `TestScriptFamilyCompileSitesUseDedicatedGoCache` 这道门才认 ★）
for _gc_lib in (os.path.join(ROOT, "scripts", "lib"),
                 os.path.join(ROOT, "scripts", "..", "lib")):
    if os.path.isfile(os.path.path.join(_gc_lib, "gocache.py")):
        sys.path.insert(0, _gc_lib)
        break
try:
    import gocache  # noqa: E402
except ImportError:  # ★ 没有该库 ⇒ 退到默认环境（★ 不静默改口径 ★）
    gocache = None


def child_env():
    """子进程环境（★ GOCACHE 指向专用目录 ★）。"""
    env = dict(os.environ)
    if gocache is not None:
        try:
            env.update(gocache.env("nc-round7", ROOT))
        except Exception:  # ★ pragma: no cover —— 不得因缓存目录问题让负控失效 ★
            pass
    return env


FILES = [
    "mcp/server.go",
    "mcp/proxy.go",
    "mcp/control.go",
    "mcp/control_update_patch.go",
    "mcp/policy.go",
    "mcp/local_tools.go",
    "mcp/types.go",
]
BAK = "/tmp/nc_r7_backup"


def sha_all():
    h = hashlib.sha256()
    for f in FILES:
        h.update(open(os.path.join(ROOT, f), "rb").read())
    return h.hexdigest()


def snapshot():
    for f in FILES:
        dst = os.path.join(BAK, f)
        os.makedirs(os.path.dirname(dst), exist_ok=True)
        shutil.copy2(os.path.join(ROOT, f), dst)


def restore():
    for f in FILES:
        shutil.copy2(os.path.join(BAK, f), os.path.join(ROOT, f))


def mutate(spec):
    """spec = [(file, old, new), ...]；任一 pattern 未命中 ⇒ 返回 False。"""
    for f, old, new in spec:
        path = os.path.join(ROOT, f)
        s = open(path, encoding="utf-8").read()
        if old not in s:
            print("    ★ PATTERN-NOT-FOUND", f, repr(old[:70]))
            return False
        s = s.replace(old, new, 1)
        open(path, "w", encoding="utf-8").write(s)
    return True


def go_test(pattern):
    r = subprocess.run(
        ["go", "test", "./mcp/", "-run", pattern, "-count=1"],
        cwd=ROOT, capture_output=True, text=True, timeout=900, env=child_env(),
    )
    return r.returncode, r.stdout + r.stderr


def run_nc(tag, pattern, spec):
    restore()
    if not mutate(spec):
        print("  NC %-46s INVALID（★ 变异 pattern 未命中 ★）" % tag)
        return
    rc, out = go_test(pattern)
    if "build failed" in out or "cannot use" in out or "undefined:" in out:
        print("  NC %-46s INVALID（★ 变异导致编译失败 ⇒ 负控自身失效 ★）" % tag)
    elif rc == 0 and "\nok " in out:
        print("  NC %-46s *** NOT-RED（★ 假绿 ★）" % tag)
    else:
        n = len(re.findall(r"^--- FAIL", out, re.M))
        print("  NC %-46s RED ok（%d 条用例失败）" % (tag, n))
    restore()


def main():
    os.makedirs(BAK, exist_ok=True)
    snapshot()
    base = sha_all()
    print("★ 基线 sha256（7 文件合记）＝ %s" % base)

    # ── NC-R7-A：SSE 按 id 关联 ⇒ 退回「取最后一个 data 段」 ★
    run_nc(
        "A: extractSSEData 退回取最后一个",
        "TestRound7SSEKeepsResultBeforeTrailingNotification|TestRound7RejectsMismatchedResponseID|TestRound7AcceptsMatchingResponseID",
        [("mcp/proxy.go",
          "func extractSSEData(raw []byte, wantID json.RawMessage) []byte {\n"
          "\tscanner := bufio.NewScanner(bytes.NewReader(raw))\n"
          "\tscanner.Buffer(make([]byte, 0, 64*1024), 8<<20)\n"
          "\tfor scanner.Scan() {",
          "func extractSSEData(raw []byte, wantID json.RawMessage) []byte {\n"
          "\tscanner := bufio.NewScanner(bytes.NewReader(raw))\n"
          "\tscanner.Buffer(make([]byte, 0, 64*1024), 8<<20)\n"
          "\tvar last []byte\n"
          "\tfor scanner.Scan() {"),
         ("mcp/proxy.go",
          "\t\tif sseEventMatchesID([]byte(data), wantID) {\n\t\t\treturn []byte(data)\n\t\t}",
          "\t\tlast = []byte(data)"),
         ("mcp/proxy.go",
          "\t// ★ 没有一条 id 匹配 ⇒ 说明上游没回本次请求的响应\n"
          "\t//   ⇒ 返回空（**不**回退到「最后一个事件」⇒ 那可能是别人的载荷）。\n"
          "\treturn nil",
          "\t_ = wantID\n\treturn last")],
    )

    # ── NC-R7-B：4xx／超时不重试 ⇒ 退回「一律可重试」 ★
    run_nc(
        "B: retryableUpstreamError 恒真",
        "TestRound7DoesNotRetryFatal4xx|TestRound7DoesNotRetryAfterTimeout",
        [("mcp/proxy.go",
          "\tif errors.As(err, &uerr) && uerr.Fatal {\n\t\treturn false\n\t}\n"
          "\tif errors.Is(err, context.DeadlineExceeded) {\n\t\treturn false\n\t}",
          "\tif errors.As(err, &uerr) && uerr.Fatal && false {\n\t\treturn false\n\t}\n"
          "\tif errors.Is(err, context.DeadlineExceeded) && false {\n\t\treturn false\n\t}")],
    )

    # ── NC-R7-C：入参方向大整数保真 ⇒ 退回裸 json.Unmarshal ★
    run_nc(
        "C: decodeArgs 退回裸 Unmarshal",
        "TestRound7PreservesLargeIntegersInArguments|TestRound7UpstreamReceivesExactLargeInteger",
        [("mcp/policy.go",
          "\tif err := decodeJSONUseNumber(raw, &m); err != nil {",
          "\tif err := json.Unmarshal(raw, &m); err != nil {")],
    )

    # ── NC-R7-D：notification 不回响应 ⇒ 退回「总是回响应」 ★
    run_nc(
        "D: notification 也回响应体",
        "TestRound7NotificationDoesNotReply|TestRound7NotificationDoesNotDeflateSuccessRate",
        [("mcp/server.go",
          "\tisNotification := len(req.ID) == 0",
          "\tisNotification := false")],
    )

    # ── NC-R7-E：notification 形态调用不进调用分析 ⇒ 撤掉 ctx 标记 ★
    run_nc(
        "E: 撤掉 withNotification（内层又记 AuditKindCall）",
        "TestRound7NotificationToolCallDoesNotPolluteCallAudit|TestRound7NotificationDoesNotDeflateSuccessRate",
        [("mcp/server.go",
          "\tif isNotification {\n\t\tctx = withNotification(ctx)\n\t}",
          "\tif false {\n\t\tctx = withNotification(ctx)\n\t}")],
    )

    # ── NC-R7-F：resources/read 缺 uri ⇒ 报错 ⇒ 退回「广播」 ★
    run_nc(
        "F: resources/read 缺 uri 退回广播",
        "TestRound7ResourcesReadRequiresURI",
        [("mcp/server.go",
          "\turi := strings.TrimSpace(params.URI)\n"
          "\tif uri == \"\" {\n"
          "\t\treturn forwardTarget{}, Errorf(CodeInvalidParams,\n"
          "\t\t\t\"resources/read requires a non-empty params.uri\")\n"
          "\t}",
          "\turi := strings.TrimSpace(params.URI)\n\t_ = uri")],
    )

    # ── NC-R7-G：方法名指标改用 body ＋ 计数移到鉴权之后
    #            ⇒ 退回「用客户端头 ＋ 计数在鉴权之前」（★ HEAD 的原样 ★） ★
    run_nc(
        "G: 方法名指标退回客户端头 ＋ 计数挪回鉴权之前",
        "TestRound7MethodMetricIgnoresUnauthenticatedHeader",
        [("mcp/server.go",
          '\tmethod := r.Header.Get("Mcp-Method")',
          '\tmethod := r.Header.Get("Mcp-Method")\n'
          '\tif method != "" {\n'
          '\t\trequestsByMethod.WithLabelValues(method).Inc()\n'
          '\t}'),
         ("mcp/server.go",
          '\tif req.Method != "" {\n\t\trequestsByMethod.WithLabelValues(req.Method).Inc()\n\t}',
          '\tif req.Method != "" && false {\n\t\trequestsByMethod.WithLabelValues(req.Method).Inc()\n\t}')],
    )

    # ── NC-R7-H：适配器 patch 字段配平 ⇒ 摘掉 allowed_users ★
    run_nc(
        "H: adapterPatch 摘掉 allowed_users",
        "TestRound7AdapterPutCanChangeEveryWritableField|TestRound7AdapterPatchFieldCoverage",
        [("mcp/control_update_patch.go",
          '\tAllowedUsers    *[]string          `json:"allowed_users"`',
          '\tAllowedUsers    *[]string          `json:"allowed_users_x"`')],
    )

    # ── NC-R7-I：工具 PUT 局部更新 ⇒ 退回「值类型解码」 ★
    #     ★ 用 `in.ToolPatchApply` 不存在的方式实现：把 patch 的 apply 改成
    #       「以零值 Tool 为底」⇒ 未出现的字段全部清空（★ HEAD 的语义 ★） ★
    run_nc(
        "I: 工具 PUT 退回全量覆盖（未出现的字段被清空）",
        "TestRound7ToolPutIsPartialUpdate|TestRound7ToolPutExplicitFalseApplies",
        [("mcp/control_update_patch.go",
          "func (p toolPatch) apply(existing Tool) (Tool, error) {\n\tout := existing",
          "func (p toolPatch) apply(existing Tool) (Tool, error) {\n\tout := Tool{}\n\t_ = existing")],
    )

    restore()
    after = sha_all()
    if base == after:
        print("★ 还原校验：sha256 与基线**逐字节一致**（%s）★" % after)
    else:
        print("★ 还原校验：sha256 **不一致**（★ %s -> %s ★）★" % (base, after))
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
