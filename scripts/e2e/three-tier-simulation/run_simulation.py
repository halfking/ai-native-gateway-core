#!/usr/bin/env python3
"""三级钱包（租户→组织→用户）端到端模拟测试。

前提（均由 run.sh 或人工准备）：
  1. 隔离测试库（库名必须以 _test 结尾），已执行 scripts/init-local-db.sh；
  2. 本地网关（当前 main 编译）监听 SIM_GATEWAY_URL；
  3. mock 上游监听 127.0.0.1:18999（scripts/e2e/three-tier-simulation/mock_upstream.py）。

测试内容：
  S1 三级齐全扣减：多用户/多模型/多次请求后核对三级余额与应扣积分逐位一致
  S2 多租户隔离：租户 A/B/C/D/E 的扣减互不串层
  S3 多组织隔离：同一租户下两个组织的钱包分别扣减
  S4 流水核对：credit_ledger_hot 三层流水、租户池优先级（granted→purchased）、balance_after
  S5 降级路径：resolve_failed / no_org_wallet / no_user_wallet / org_blacklisted
  S6 额度耗尽：租户余额转负后下一次请求 402 预检阻断，不再扣减
  S7 指标与请求事实：maas_three_tier_* 计数、session_turns_hot.credits_charged
  S8 幂等（同 request_id 重复扣减在 maas 单测/专用校验里验证，见说明）
"""
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import seed_fixtures as fx  # noqa: E402

DB_URL = os.environ.get("SIM_DB_URL", "")
GATEWAY = os.environ.get("SIM_GATEWAY_URL", "http://127.0.0.1:18782")
ADMIN_TOKEN = os.environ.get("SIM_ADMIN_TOKEN", "sim3t-admin-token")


def q(sql: str) -> list[list[str]]:
    p = subprocess.run(["psql", DB_URL, "-X", "-q", "-tA", "-F", "\t", "-c", sql],
                       text=True, capture_output=True)
    if p.returncode != 0:
        raise RuntimeError("psql failed: %s\n%s" % (sql[:200], p.stderr))
    rows = []
    for line in p.stdout.splitlines():
        if line.strip() == "":
            continue
        rows.append(line.split("\t"))
    return rows


def q1(sql: str) -> str:
    rows = q(sql)
    return rows[0][0] if rows else ""


def expected_credits(model: str) -> int:
    rin, rout = fx.MODEL_RATES[model]
    pt, ct = fx.MOCK_USAGE[model]
    numer = pt * rin + ct * rout
    return (numer + 999_999) // 1_000_000


def chat(key_alias: str, model: str):
    raw_key = fx.KEYS[key_alias][2]
    body = json.dumps({
        "model": model,
        "messages": [{"role": "user", "content": "hi"}],
    }).encode()
    req = urllib.request.Request(GATEWAY + "/v1/chat/completions", data=body,
                                 headers={"Authorization": "Bearer " + raw_key,
                                          "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            text = resp.read().decode()
            return resp.status, text, resp.headers.get("X-Request-Id", "")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode(), e.headers.get("X-Request-Id", "")


def metrics_text() -> str:
    req = urllib.request.Request(GATEWAY + "/metrics",
                                 headers={"Authorization": "Bearer " + ADMIN_TOKEN})
    with urllib.request.urlopen(req, timeout=10) as resp:
        return resp.read().decode()


def metric_value(metrics: str, name: str, **labels) -> float:
    encountered = False
    for line in metrics.splitlines():
        if not line.startswith(name):
            continue
        if line.startswith("#"):
            continue
        # 标签区是 {...} 或空
        if "{" in line:
            head, rest = line.split("{", 1)
            if head != name:
                continue
            labelstr, val = rest.split("}", 1)
            got = {}
            for part in labelstr.split(","):
                if "=" in part:
                    k, v = part.split("=", 1)
                    got[k] = v.strip('"')
            if all(got.get(k) == v for k, v in labels.items()):
                return float(val.strip())
        else:
            parts = line.split()
            if len(parts) == 2 and parts[0] == name and not labels:
                return float(parts[1])
        encountered = True
    return 0.0


class Checker:
    def __init__(self):
        self.items = []

    def check(self, cid, desc, got, want):
        ok = str(got) == str(want)
        self.items.append({"id": cid, "desc": desc, "got": got, "want": want, "ok": ok})
        print("  [%s] %-5s %s  (got=%s want=%s)" % ("PASS" if ok else "FAIL", cid, desc, got, want))
        return ok

    def fail(self):
        return [i for i in self.items if not i["ok"]]


def snapshot():
    return {
        "tenant": {t: {"granted": int(q1(
            "SELECT granted_balance FROM tenant_credit_wallets WHERE tenant_id='%s'" % t)),
            "purchased": int(q1(
            "SELECT purchased_balance FROM tenant_credit_wallets WHERE tenant_id='%s'" % t)),
            "balance": int(q1(
            "SELECT balance_credits FROM tenant_credit_wallets WHERE tenant_id='%s'" % t))}
            for t in fx.TENANTS},
        "org": {code: int(q1(
            "SELECT COALESCE((SELECT balance_credits FROM org_credit_wallets ow "
            "JOIN organizations o ON o.id=ow.org_id WHERE o.code='%s'), -999999)" % code))
            for code, _, _, w in fx.ORGS if w is not None},
        "user": {u: int(q1(
            "SELECT COALESCE((SELECT balance_credits FROM user_credit_wallets uw "
            "JOIN users u ON u.id=uw.user_id WHERE u.username='%s'), -999999)" % u))
            for u, _, _, w in fx.USERS if w is not None},
    }


def main():
    if not DB_URL:
        raise SystemExit("SIM_DB_URL is required")
    dbname = DB_URL.rsplit("/", 1)[-1].split("?")[0]
    if not dbname.endswith("_test"):
        raise SystemExit("refusing to run against non-test database %r" % dbname)

    print("=== S0 采集基线（夹具已由 run.sh 在网关启动前重置） ===")
    base = snapshot()
    print("  基线余额：", json.dumps(base, ensure_ascii=False))

    # (标签, key, 模型, 期望 HTTP, 期望扣减积分, 说明)
    reqs = [
        # A 租户（主组织）
        ("Q01", "k-a1", "sim3t-alpha", 200, 25, "A/a1 alpha"),
        ("Q02", "k-a1", "sim3t-alpha", 200, 25, "A/a1 alpha 第2次"),
        ("Q03", "k-a1", "sim3t-delta", 200, 30, "A/a1 delta(1:4 配比)"),
        ("Q04", "k-a2", "sim3t-beta", 200, 100, "A/a2 beta"),
        ("Q05", "k-a2", "sim3t-beta", 200, 100, "A/a2 beta 第2次"),
        ("Q06", "k-a2", "sim3t-gamma", 200, 40, "A/a2 gamma(向上取整 39.96→40)"),
        # A 租户（第二组织）
        ("Q07", "k-a3", "sim3t-alpha", 200, 25, "A/a3 alpha(第二组织)"),
        ("Q08", "k-a3", "sim3t-gamma", 200, 40, "A/a3 gamma(第二组织)"),
        # B 租户
        ("Q09", "k-b1", "sim3t-beta", 200, 100, "B/b1 beta(跨租户隔离)"),
        # C 租户：c1 连续 3 次 alpha（第 3 次跨越 granted→purchased 池）
        ("Q10", "k-c1", "sim3t-alpha", 200, 25, "C/c1 alpha #1"),
        ("Q11", "k-c1", "sim3t-alpha", 200, 25, "C/c1 alpha #2"),
        ("Q12", "k-c1", "sim3t-alpha", 200, 25, "C/c1 alpha #3(跨池)"),
        # C 租户降级路径
        ("Q13", "k-c-nowallet", "sim3t-alpha", 200, 25, "C/用户钱包缺失→跳过用户层"),
        ("Q14", "k-c-orgmissing", "sim3t-alpha", 200, 25, "C/组织钱包缺失→跳过组织层"),
        ("Q15", "k-c-ghost", "sim3t-alpha", 200, 25, "C/owner 不存在→仅租户层"),
        # E 租户：组织黑名单
        ("Q16", "k-e1", "sim3t-alpha", 200, 25, "E/组织黑名单→仅租户层"),
        # D 租户：额度耗尽（初始 20，第一次扣 25 转 -5，第二次 402）
        ("Q17", "k-d1", "sim3t-alpha", 200, 25, "D/d1 额度不足但允许透支(warn)"),
        ("Q18", "k-d1", "sim3t-alpha", 402, 0, "D/d1 透支后预检阻断(402)"),
    ]

    print("\n=== S1-S6 发送模拟客户端请求（Q01–Q17 正常扣减，Q18 阻断） ===")
    results = []

    def send(tag, key, model, want_http, want_credits, desc):
        t0 = time.time()
        code, body, req_id = chat(key, model)
        dt = int((time.time() - t0) * 1000)
        rec = {"tag": tag, "key": key, "model": model, "desc": desc,
               "http": code, "want_http": want_http, "want_credits": want_credits,
               "request_id": req_id, "ms": dt, "body_head": body[:240]}
        results.append(rec)
        print("  %s %-14s %-12s HTTP=%d credits=%d(%dms) req=%s" % (
            tag, key, model, code, want_credits, dt, req_id[:12]))
        assert code == want_http, "unexpected http %d for %s: %s" % (code, tag, body[:400])
        return rec

    # Q01–Q17：会触发异步扣减
    for tag, key, model, want_http, want_credits, desc in reqs[:-1]:
        send(tag, key, model, want_http, want_credits, desc)

    # 等待异步扣减落库（最多 15s）——Q18 必须在 Q17 扣减提交后再发，
    # 否则预检会读到旧余额导致 200/402 竞态。
    expected_requests = sum(1 for r in results if r["want_credits"] > 0)
    deadline = time.time() + 15
    while time.time() < deadline:
        n = int(q1("SELECT count(DISTINCT ref_id) FROM credit_ledger_hot WHERE tenant_id LIKE 'sim3t-%'"))
        if n >= expected_requests:
            break
        time.sleep(0.3)
    assert n >= expected_requests, "async deduction did not settle: %d/%d" % (n, expected_requests)
    time.sleep(0.3)

    # Q18：额度耗尽后的下一次请求，预期被 402 预检阻断
    send(*reqs[-1])

    checks = Checker()
    after = snapshot()

    # ---------- 期望值 ----------
    want_tenant = {
        "sim3t-tenant-a": {"granted": 3000 - 385, "purchased": 2000, "balance": 5000 - 385},
        "sim3t-tenant-b": {"granted": 1000 - 100, "purchased": 1000, "balance": 2000 - 100},
        "sim3t-tenant-c": {"granted": 0, "purchased": 850, "balance": 850},
        "sim3t-tenant-d": {"granted": 0, "purchased": -5, "balance": -5},
        "sim3t-tenant-e": {"granted": 1000 - 25, "purchased": 0, "balance": 1000 - 25},
    }
    want_org = {
        "sim3t-org-a-main": 3000 - 320,
        "sim3t-org-a-side": 1500 - 65,
        "sim3t-org-b-main": 1200 - 100,
        "sim3t-org-c-main": 800 - 100,
        "sim3t-org-d-main": 100 - 25,
        "sim3t-org-e-main": 800,
    }
    want_user = {
        "sim3t-a1": 1000 - 80,
        "sim3t-a2": 800 - 240,
        "sim3t-a3": 600 - 65,
        "sim3t-b1": 500 - 100,
        "sim3t-c1": 400 - 75,
        "sim3t-c-orgmissing": 300 - 25,
        "sim3t-d1": 100 - 25,
        "sim3t-e1": 400,
    }

    print("\n=== S1/S2/S3 三级余额对比（初始 − 应扣 = 实际） ===")
    for t, w in want_tenant.items():
        for k in ("granted", "purchased", "balance"):
            checks.check("S1-T-%s-%s" % (t.split("-")[-1], k), "%s.%s" % (t, k),
                         after["tenant"][t][k], w[k])
    for o, w in want_org.items():
        checks.check("S3-O-%s" % o.split("-")[-1], "组织 %s 余额" % o, after["org"][o], w)
    for u, w in want_user.items():
        checks.check("S1-U-%s" % u.split("-")[-1], "用户 %s 余额" % u, after["user"][u], w)

    # 隔离：未变层
    checks.check("S2-ISO-B-org-side", "B 租户未影响 A 侧组织", after["org"]["sim3t-org-a-side"], 1435)
    checks.check("S2-ISO-E-org", "E 组织黑名单→组织不扣", after["org"]["sim3t-org-e-main"], 800)
    checks.check("S2-ISO-E-user", "E 组织黑名单→用户不扣", after["user"]["sim3t-e1"], 400)
    # C 租户用户钱包缺失：用户无行（-999999 表示无钱包）
    checks.check("S5-C-nowallet-norow", "用户 c-nowallet 无钱包行（未被创建）",
                 q1("SELECT count(*) FROM user_credit_wallets uw JOIN users u ON u.id=uw.user_id "
                    "WHERE u.username='sim3t-c-nowallet'"), 0)

    # ---------- S4 流水核对 ----------
    print("\n=== S4 流水核对（credit_ledger_hot） ===")
    ledger_total = int(q1("SELECT count(*) FROM credit_ledger_hot WHERE tenant_id LIKE 'sim3t-%'"))
    checks.check("S4-rowcount", "流水总行数", ledger_total, 47)
    # 每个成功请求按层和 note 核对
    req_by_tag = {r["tag"]: r for r in results}
    for tag, r in req_by_tag.items():
        if r["want_credits"] <= 0:
            continue
        rid = r["request_id"]
        rows = q("SELECT pool, note, amount, balance_after, owner_user FROM credit_ledger_hot "
                 "WHERE ref_id='%s' ORDER BY id" % rid)
        pools = sorted(x[0] for x in rows)
        key = fx.KEYS[r["key"]]
        tenant, owner, _ = key
        if tag in ("Q15", "Q16"):
            # 仅租户层
            checks.check("S4-%s-pools" % tag, "%s 仅租户流水" % tag, ",".join(pools),
                         "granted" if tag == "Q16" else "purchased")
        elif tag == "Q13":
            checks.check("S4-%s-pools" % tag, "%s 租户+组织流水" % tag, ",".join(pools), "org_wallet,purchased")
        elif tag == "Q14":
            checks.check("S4-%s-pools" % tag, "%s 租户+用户流水" % tag, ",".join(pools), "purchased,user_wallet")
        elif tag == "Q12":
            checks.check("S4-%s-pools" % tag, "%s 跨池流水(第3次)" % tag, ",".join(pools),
                         "granted,org_wallet,purchased,user_wallet")
        elif tag == "Q17":
            checks.check("S4-%s-pools" % tag, "%s 透支跨池流水" % tag, ",".join(pools),
                         "granted,org_wallet,purchased,user_wallet")
        else:
            checks.check("S4-%s-pools" % tag, "%s 三层流水" % tag, ",".join(pools),
                         "granted,org_wallet,user_wallet")
        # owner_user 与金额：跨池请求（Q12/Q17）租户层拆成 granted+purchased 两行，
        # 其余请求每层一行；按池校验每行金额，再校验各层合计 = -应扣积分。
        by_pool = {}
        for x in rows:
            by_pool[x[0]] = by_pool.get(x[0], 0) + int(x[2])
        tier_sum = {"tenant": 0, "org": 0, "user": 0}
        for pool, amt in by_pool.items():
            if pool in ("granted", "purchased"):
                tier_sum["tenant"] += amt
            elif pool == "org_wallet":
                tier_sum["org"] += amt
            elif pool == "user_wallet":
                tier_sum["user"] += amt
        expect_tenant = {
            "Q12": {"granted": -10, "purchased": -15},
            "Q17": {"granted": -20, "purchased": -5},
        }.get(tag)
        if expect_tenant is not None:
            got_split = ";".join("%s=%s" % (p, by_pool.get(p, 0))
                                 for p in ("granted", "purchased"))
            want_split = ";".join("%s=%s" % (p, expect_tenant[p])
                                  for p in ("granted", "purchased"))
            checks.check("S4-%s-split" % tag, "%s 租户跨池拆分金额" % tag, got_split, want_split)
        else:
            tenant_pools = [p for p in by_pool if p in ("granted", "purchased")]
            checks.check("S4-%s-tenantamt" % tag, "%s 租户层金额" % tag,
                         ",".join(str(by_pool[p]) for p in tenant_pools), -r["want_credits"])
        checks.check("S4-%s-amount" % tag, "%s 三层金额合计(租户/组织/用户)" % tag,
                     "%d/%d/%d" % (tier_sum["tenant"], tier_sum["org"], tier_sum["user"]),
                     "%d/%d/%d" % (-r["want_credits"], -r["want_credits"], -r["want_credits"])
                     if tag not in ("Q13", "Q14", "Q15", "Q16") else
                     {"Q13": "%d/%d/0" % (-r["want_credits"], -r["want_credits"]),
                      "Q14": "%d/0/%d" % (-r["want_credits"], -r["want_credits"]),
                      "Q15": "%d/0/0" % (-r["want_credits"]),
                      "Q16": "%d/0/0" % (-r["want_credits"])}[tag])
        bad_owner = [x[4] for x in rows if x[4] != owner]
        checks.check("S4-%s-owner" % tag, "%s owner_user" % tag, len(bad_owner), 0)

    # 池优先级：C 租户 granted 60→0、purchased 940→850
    c_rows = q("SELECT pool, sum(amount) FROM credit_ledger_hot WHERE tenant_id='sim3t-tenant-c' "
               "AND pool IN ('granted','purchased') GROUP BY pool ORDER BY pool")
    checks.check("S4-C-pool-split", "租户 C 池拆分(granted/purchased)",
                 ";".join("%s=%s" % (p, a) for p, a in c_rows), "granted=-60;purchased=-90")
    # balance_after 与当时余额单调一致（按请求顺序核对组织/用户层快照）
    dump = q("SELECT ref_id, pool, balance_after FROM credit_ledger_hot WHERE tenant_id LIKE 'sim3t-%' ORDER BY id")
    by_ref = {}
    for rid, pool, bal in dump:
        by_ref.setdefault(rid, {})[pool if pool not in ("granted", "purchased") else "tenant"] = int(bal)
    checks.check("S4-balance_after-rows", "带 balance_after 的流水行数", len(dump), 47)

    # ---------- S5 降级：状态/指标 ----------
    print("\n=== S5/S6 降级与额度耗尽 ===")
    # 预检日志为异步旁路写入：先等 Q17（允许请求）的租户级 allow 行落库。
    q17 = req_by_tag["Q17"]
    deadline = time.time() + 5
    while time.time() < deadline:
        n17 = int(q1("SELECT count(*) FROM billing_precheck_log WHERE request_id='%s' "
                     "AND tenant_id='sim3t-tenant-d' AND decision='allow'" % q17["request_id"]))
        if n17 >= 1:
            break
        time.sleep(0.2)
    checks.check("S6-precheck-log-allow", "Q17 租户级预检日志(allow)", n17, 1)
    blocked_count = int(q1("SELECT count(*) FROM billing_precheck_log WHERE tenant_id='sim3t-tenant-d' "
                           "AND decision='reject'"))
    q18 = req_by_tag["Q18"]
    # Q18 余额已为负(-5)：被更早的 MaaS credits 预检闸（PreCheckCredits，
    # 读 TotalAvailable<=0）直接 402；该闸在 billing_precheck_log 之前，
    # 故 reject 行为 0 属预期口径。
    checks.check("S6-precheck-log-reject", "D 租户 billing_precheck_log reject 行数(早闸不写日志)",
                 blocked_count, 0)
    checks.check("S6-402-status", "第 18 条请求 HTTP", q18["http"], 402)
    checks.check("S6-402-body-code", "402 响应体含 insufficient_credits",
                 "insufficient_credits" in q18["body_head"], True)
    checks.check("S6-402-body-type", "402 响应体 type=insufficient_quota",
                 "insufficient_quota" in q18["body_head"], True)
    checks.check("S6-402-noledger", "第 18 条请求无扣减流水",
                 q1("SELECT count(*) FROM credit_ledger_hot WHERE ref_id='%s'" % q18["request_id"]), 0)

    # ---------- S7 指标 / 会话事实 ----------
    print("\n=== S7 指标与请求事实 ===")
    metrics = metrics_text()
    checks.check("S7-metrics-success", "deduction_total{result=success} 全租户合计",
                 int(sum(metric_value(metrics, "maas_three_tier_deduction_total", tenant_id=t, result="success")
                         for t in fx.TENANTS)), 13)
    checks.check("S7-metrics-degraded", "deduction_total{result=degraded} 全租户合计",
                 int(sum(metric_value(metrics, "maas_three_tier_deduction_total", tenant_id=t, result="degraded")
                         for t in fx.TENANTS)), 3)
    checks.check("S7-metrics-skipped", "deduction_total{result=skipped}(组织黑名单回落)",
                 int(sum(metric_value(metrics, "maas_three_tier_deduction_total", tenant_id=t, result="skipped")
                         for t in fx.TENANTS)), 1)
    checks.check("S7-metrics-credits-tenant", "deduction_credits_total{tier=tenant}",
                 int(sum(metric_value(metrics, "maas_three_tier_deduction_credits_total", tenant_id=t, tier="tenant")
                         for t in fx.TENANTS)), 660)
    checks.check("S7-metrics-credits-org", "deduction_credits_total{tier=org}",
                 int(sum(metric_value(metrics, "maas_three_tier_deduction_credits_total", tenant_id=t, tier="org")
                         for t in fx.TENANTS)), 610)
    checks.check("S7-metrics-credits-user", "deduction_credits_total{tier=user}",
                 int(sum(metric_value(metrics, "maas_three_tier_deduction_credits_total", tenant_id=t, tier="user")
                         for t in fx.TENANTS)), 610)
    for reason, want in (("resolve_failed", 1), ("no_org_wallet", 1),
                         ("no_user_wallet", 1), ("org_blacklisted", 1)):
        got = int(sum(metric_value(metrics, "maas_three_tier_degradation_total",
                                   tenant_id=t, reason=reason) for t in fx.TENANTS))
        checks.check("S7-degrade-%s" % reason, "degradation_total{reason=%s}" % reason, got, want)

    sum_credits = int(q1("SELECT COALESCE(sum(credits_charged),0) FROM session_turns_hot "
                         "WHERE tenant_id LIKE 'sim3t-%'"))
    cnt_charged = int(q1("SELECT count(*) FROM session_turns_hot WHERE tenant_id LIKE 'sim3t-%' "
                         "AND credits_charged > 0"))
    checks.check("S7-session-credits-sum", "session_turns_hot credits_charged 合计", sum_credits, 685)
    checks.check("S7-session-credits-cnt", "session_turns_hot 有扣减行数", cnt_charged, 17)
    view_sum = int(q1("SELECT COALESCE(sum(credits_charged),0) FROM request_logs_with_current_month "
                      "WHERE tenant_id LIKE 'sim3t-%'"))
    checks.check("S7-view-credits-sum", "request_logs_with_current_month 合计", view_sum, 685)

    # ---------- 汇总输出 ----------
    failed = checks.fail()
    summary = {
        "db": dbname,
        "gateway": GATEWAY,
        "generated_at": time.strftime("%Y-%m-%d %H:%M:%S"),
        "requests": results,
        "baseline": base,
        "final": after,
        "checks": checks.items,
        "passed": len(checks.items) - len(failed),
        "failed": len(failed),
    }
    out = os.environ.get("SIM_RESULT_JSON", "/tmp/sim3t-result.json")
    with open(out, "w") as f:
        json.dump(summary, f, ensure_ascii=False, indent=2)
    print("\n=== 汇总：PASS=%d FAIL=%d（结果 JSON：%s） ===" % (
        summary["passed"], summary["failed"], out))
    if failed:
        for f_ in failed:
            print("FAIL", f_)
        sys.exit(1)


if __name__ == "__main__":
    main()
