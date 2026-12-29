#!/usr/bin/env python3
"""R15 负控 harness：每组负控必须「变红」，且还原后 sha256 逐字节一致。

判据：负控改坏的是**修法本身**（不是断言）⇒ ⇒ 用例必须变红
⇒ ⇒ 否则那条用例是「假绿」（与 R7-11 用例注释里记的同款坑）。
"""
import hashlib, os, shutil, subprocess, sys, tempfile

REPO = os.path.dirname(os.path.dirname(os.path.realpath(__file__)))
sys.path.insert(0, os.path.join(REPO, "scripts", "lib"))
import gocache


def sha(p):
    return hashlib.sha256(open(p, "rb").read()).hexdigest()


def run_tests(pkg, pattern):
    r = subprocess.run(["go", "test", pkg, "-run", pattern, "-count=1"], cwd=REPO, env=gocache.env("mutate", REPO),
                       capture_output=True, text=True)
    return r.returncode, r.stdout + r.stderr


NEG = [
    ("NC-R16-1", "mcp/control.go",
     'OrgID:           strings.TrimSpace(q.Get("org_id")),',
     'OrgID:           "",',
     "./mcp/", "TestRound16AuditQueryHonorsEveryFilterDimension"),
    # R15-1：审计环的应用／画像／负载三位不再遮。
    ("NC-R15-1", "mcp/server.go",
     "\tif ev.ApplicationCode != \"\" {\n\t\tev.ApplicationCode = maskAuditFreeText(ev.ApplicationCode)\n\t}",
     "\tif ev.ApplicationCode != \"\" {\n\t\tev.ApplicationCode = ev.ApplicationCode\n\t}",
     "./mcp/", "TestRound15AuditWorkloadDimensionsMasked"),
    # R15-2：审计过滤值不再过脱敏器 ⇒ ⇒ 按原值过滤恒零命中。
    ("NC-R15-2", "mcp/audit.go",
     "\t\tfilter.UserID != \"\" && ev.UserID != maskAuditFreeText(filter.UserID) ||",
     "\t\tfilter.UserID != \"\" && ev.UserID != filter.UserID ||",
     "./mcp/", "TestRound15AuditFilterByOriginalValueHits"),
    # R15-3：审批的申请人／裁决人不再遮。
    ("NC-R15-3", "mcp/server.go",
     "\ta.Requester = g.maskControlText(a.Requester)",
     "\ta.Requester = a.Requester",
     "./mcp/", "TestRound15ApprovalRequesterMasked"),
    # R15-4：方法名 label 退回客户端自由文本。
    ("NC-R15-4", "mcp/server.go",
     "\t\trequestsByMethod.WithLabelValues(metricMethodLabel(req.Method)).Inc()",
     "\t\trequestsByMethod.WithLabelValues(req.Method).Inc()",
     "./mcp/", "TestRound15MethodMetricLabelIsBounded"),
    # R15-5：落库前不再归一 scope ⇒ ⇒ 静默降权。
    #
    # ★ 2026-12-27 订正（★ **假绿负控** ★）：原锚点钉在
    #   `mcp/control.go` 的 `handleCreateKey` 里那行
    #   `spec.Scopes = normalizeScopeList(spec.Scopes)`。
    #   而第十六轮 R16-5 把**归一搬到了真正的写入口**（`IssueKey`）
    #   ⇒ ⇒ 那行**仍存在、但不再决定输出**（handler 那次归一是冗余的）
    #   ⇒ ⇒ 负控改它 ⇒ 用例**照样绿** ⇒ ⇒ **假绿**。
    #   ⇒ 而且**两层都改还不够**：handler 层（`mcp/control.go`）与
    #     写入口层（`mcp/auth.go`）**各自都会归一** ⇒ ⇒ 拆掉**任意**
    #     一层 ⇒ ⇒ 另一层**照样归一** ⇒ ⇒ 用例**仍然绿**。
    #   ⇒ 负控必须改**真正决定归一语义的那一处**＝
    #     `normalizeScopeList` 的**实现本体**（`mcp/control_scope.go`）。
    #   ⇒ 这正是第九轮 R8-2 与第十三轮 NC-R13-E/F/G 记的**同款教训**：
    #     **负控必须改真正决定输出的那一处**，而不是「看起来相关的那一行」。
    ("NC-R15-5", "mcp/control_scope.go",
     "func normalizeScopeList(requested []string) []string {\n\tif len(requested) == 0 {\n\t\treturn nil\n\t}\n\tout := make([]string, 0, len(requested))\n\tseen := make(map[string]struct{}, len(requested))\n\tfor _, scope := range requested {\n\t\tscope = strings.TrimSpace(scope)",
     "func normalizeScopeList(requested []string) []string {\n\tif len(requested) == 0 {\n\t\treturn nil\n\t}\n\tout := make([]string, 0, len(requested))\n\tseen := make(map[string]struct{}, len(requested))\n\tfor _, scope := range requested {\n\t\tscope = scope",
     "./mcp/", "TestRound15ScopeWhitespaceNormalizedOnIssue"),
    # ── 第十六／十七轮负控（★ 补齐 R16 侧「零负控覆盖」的缺口 ★）──
    #
    # ★ 为什么补 ★：第十六轮的四条修法（R16-1/2/3/5）**一条负控都没有**
    #   ⇒ ⇒ 负控 harness 全绿**证明不了**那四条被钉住
    #   ⇒ ⇒ 这是「既有门禁本身也要被信任」那条纪律的同款要求。
    #
    # R16-2：审计过滤面的能力域不再过脱敏器 ⇒ ⇒ 双向零命中。
    ("NC-R16-2", "mcp/audit.go",
     "\t\tfilter.Capability != \"\" && ev.Capability != maskAuditFreeText(filter.Capability) ||",
     "\t\tfilter.Capability != \"\" && ev.Capability != filter.Capability ||",
     "./mcp/", "TestRound17CapabilityFilterUsesSameMaskingAsEvent"),
    # R16-3：适配器能力域不再走封闭词表 ⇒ ⇒ 非法能力域被放行。
    ("NC-R16-3", "mcp/control.go",
     "\tif adapter.Capability != \"\" && !ValidCapability(adapter.Capability) {\n\t\treturn fmt.Errorf(\"capability must be one of %s\", strings.Join(ValidCapabilities(), \", \"))\n\t}",
     "\tif false {\n\t\treturn fmt.Errorf(\"capability must be one of %s\", strings.Join(ValidCapabilities(), \", \"))\n\t}",
     "./mcp/", "TestRound16AdapterCapabilityVocabularyClosed"),
    # R16-5：scope 归一不再落在写入口 ⇒ ⇒ 轮换路径漏归一。
    ("NC-R16-5", "mcp/auth.go",
     "\t\tScopes:           normalizeScopeList(spec.Scopes),",
     "\t\tScopes:           spec.Scopes,",
     "./mcp/", "TestRound16ScopeNormalizationCoversRotation"),
    # R16-2：控制面智能体／技能的名称位不再遮 ⇒ ⇒ 名称 PII 回出。
    ("NC-R16-2b", "mcp/server.go",
     "\ta.Name = g.maskControlText(a.Name)",
     "\ta.Name = a.Name",
     "./mcp/", "TestRound16ControlNamesMasked"),
    # R17-1：审计导出面不再共用过滤器装配 ⇒ ⇒ 导出面过滤全失效。
    ("NC-R17-1", "mcp/control.go",
     "\tfilter.Limit = 0\n\tw.Header().Set(\"Content-Type\", \"application/x-ndjson\")",
     "\tfilter = AuditFilter{TenantID: c.auditTenant(r)}\n\tw.Header().Set(\"Content-Type\", \"application/x-ndjson\")",
     "./mcp/", "TestRound17AuditExportHonorsFilterDimensions"),
    # ── 第二十／二十一轮负控（★ 补 R18–R20 零负控覆盖的缺口 ★）──
    #
    # R20：agent 对账的 HMAC 标签比较被摘掉 ⇒ 只剩「脱敏显示值」相等
    #   ⇒ ⇒ 按原值筛选时同占位符的其它身份会混入（或恒零命中）。
    ("NC-R20-1", "mcp/audit.go",
     "&& !hmac.Equal(entry.agentTag, tag) {",
     "&& !hmac.Equal(entry.agentTag, tag) && false {",
     "./mcp/", "TestRound20AgentReconciliation"),
    # R21-1：访问日志的 MCP 审计过滤 PII 参数遮蔽被关掉 ⇒ 原值进日志。
    ("NC-R21-1", "middleware/logging_mw.go",
     "\tif isMCPControlLogPath(path) {",
     "\tif false {",
     "./middleware/", "TestLoggingMiddleware_RedactsMCPAuditFilterPII"),
    # R21-2：JSON 数字字面量重新按「整数限定」放行 ⇒ 小数形态 PII 泄漏。
    ("NC-R21-2", "mcp/redact.go",
     "\tmasked := r.Mask(\"num:\" + literal)",
     "\tif strings.ContainsAny(literal, \".eE\") {\n\t\treturn false, \"\"\n\t}\n\tmasked := r.Mask(\"num:\" + literal)",
     "./mcp/", "TestRound21NumericFractionRedaction"),
    # R21-4（原 R21-1 残余面）：/recommend 的自由文本 q 不再遮蔽 ⇒ 原值进日志。
    ("NC-R21-3", "middleware/logging_mw.go",
     "\t\"q\":                true,\n",
     "",
     "./middleware/", "TestLoggingMiddleware_RedactsMCPRecommendQuery"),
]


def main():
    failures = []
    for name, path, old, new, pkg, pattern in NEG:
        full = os.path.join(REPO, path)
        with tempfile.NamedTemporaryFile(delete=False) as tmp:
            backup = tmp.name
        shutil.copyfile(full, backup)
        before = sha(full)
        try:
            src = open(full, encoding="utf-8").read()
            if src.count(old) != 1:
                print(f"[{name}] SKIP anchor count={src.count(old)}")
                failures.append(name + ":anchor")
                continue
            open(full, "w", encoding="utf-8").write(src.replace(old, new, 1))
            rc, out = run_tests(pkg, pattern)
            red = rc != 0 and f"--- FAIL: {pattern} (" in out
            compiled_fail = "[build failed]" in out
            print(f"[{name}] red={red} rc={rc} build_failed={compiled_fail}")
            if not red or compiled_fail:
                failures.append(name)
                print(out[-1500:])
        finally:
            shutil.copyfile(backup, full)
            os.unlink(backup)
            after = sha(full)
        ok = before == after
        print(f"[{name}] restored_sha_identical={ok} ({before[:16]} / {after[:16]})")
        if not ok:
            failures.append(name + ":sha")
    if failures:
        print("NEGATIVE_CONTROL_FAILED: " + str(failures))
        return 1
    print("ALL_NEGATIVE_CONTROLS_RED_AND_RESTORED")
    return 0


if __name__ == "__main__":
    sys.exit(main())
