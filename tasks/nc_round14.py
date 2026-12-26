#!/usr/bin/env python3
"""R14 负控 harness：每组负控必须「变红」，且还原后 sha256 逐字节一致。"""
import hashlib, os, shutil, subprocess, sys, tempfile

REPO = os.path.dirname(os.path.dirname(os.path.realpath(__file__)))
sys.path.insert(0, os.path.join(REPO, "scripts", "lib"))
import gocache

def sha(p):
    return hashlib.sha256(open(p, "rb").read()).hexdigest()

def run_tests(pkg, pattern):
    r = subprocess.run(["go", "test", pkg, "-run", pattern, "-count=1"],
                       cwd=REPO, env=gocache.env("mutate", REPO), capture_output=True, text=True)
    return r.returncode, r.stdout + r.stderr

NEG = [
    ("NC-R14-1", "mcp/control.go", "\tif unknown := unknownScopes(spec.Scopes); len(unknown) > 0 {",
     "\tif unknown := unknownScopes(spec.Scopes); false && len(unknown) > 0 {", "./mcp/", "TestRound14UnknownScopeRejectedOnIssue"),
    ("NC-R14-2", "mcp/server.go", "\t\tev.UserID = maskAuditFreeText(ev.UserID)",
     "\t\tev.UserID = ev.UserID", "./mcp/", "TestRound14AuditIdentityDimensionsMasked"),
    ("NC-R14-3a", "mcp/auth.go", "\tfor _, scope := range WriteScopes() {",
     "\tfor _, scope := range []string{} {", "./mcp/", "TestRound14SharedScopesKeepWriteScope"),
    ("NC-R14-3b", "mcp/control_scope.go", "\tfor _, scope := range WriteScopes() {",
     "\tfor _, scope := range []string{} {", "./mcp/", "TestRound14ControlPlaneCanIssueWriteScope"),
    ("NC-R14-4-metrics", "mcp/server.go", "\tmetricTool := g.metricToolLabel(ctx, id.TenantID, adapter, params.Name)",
     "\tmetricTool := params.Name", "./mcp/", "TestRound14MetricsToolLabelIsBounded"),
    ("NC-R14-5", "mcp/server.go", "\tk.UserID = g.maskControlText(k.UserID)",
     "\tk.UserID = k.UserID", "./mcp/", "TestRound14ControlPlaneIdentityDimensionsMasked"),
    ("NC-R14-detail-nested", "mcp/server.go", "\t\tout := maskAuditDetailKeys(val)",
     "\t\tout := func() map[string]any { c := map[string]any{}; for kk, vv := range val { c[kk] = vv }; return c }()", "./mcp/", "TestRound14AuditDetailKeyNamesMaskedAtEveryLevel"),
    ("NC-R14-detail-collision", "mcp/server.go", "\t\tout[uniqueJSONKey(maskAuditFreeText(k), used)] = v",
     "\t\t_ = used\n\t\tout[maskAuditFreeText(k)] = v", "./mcp/", "TestRound14AuditDetailKeyCollisionKeepsBothValues"),
]

def main():
    failures = []
    for name, path, old, new, pkg, pattern in NEG:
        full = os.path.join(REPO, path)
        backup = tempfile.mktemp()
        shutil.copyfile(full, backup)
        before = sha(full)
        try:
            src = open(full, encoding="utf-8").read()
            assert src.count(old) == 1, f"{name}: anchor count {src.count(old)}"
            open(full, "w", encoding="utf-8").write(src.replace(old, new, 1))
            rc, out = run_tests(pkg, pattern)
            red = rc != 0
            compiled_fail = "[build failed]" in out
            print(f"[{name}] red={red} rc={rc} build_failed={compiled_fail}")
            if not red or compiled_fail:
                failures.append(name)
                print(out[-2000:])
        finally:
            shutil.copyfile(backup, full)
            after = sha(full)
        ok = before == after
        print(f"[{name}] restored_sha_identical={ok} ({before[:16]} / {after[:16]})")
        if not ok:
            failures.append(name + ":sha")
    print("NEGATIVE_CONTROL_FAILED: " + str(failures) if failures else "ALL_NEGATIVE_CONTROLS_RED_AND_RESTORED")
    return 1 if failures else 0

sys.exit(main())
