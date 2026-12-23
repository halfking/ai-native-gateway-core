#!/usr/bin/env python3
"""统一台账与逐层下钻端到端自动化验证（2026-12-23）。

前提（由 run.sh 编排）：
  1. 隔离测试库（*_test）已由 seed_fixtures.py 重置夹具（含管理员 admin）；
  2. 本地网关（当前工作树编译）已启动；
  3. 已跑完 run_simulation.py（18 条请求，产生消耗流水与请求事实）。

验证内容：
  L1 钱包变动写流水：通过管理面 PATCH 组织/用户钱包（充值 +500 / 调整 -200 等），
     核对 credit_ledger_hot 写入 topup/adjust 行（金额、balance_after、pool、note、detail）；
     余额不变时不写流水。
  L2 租户台账：GET /api/admin/ledger/report?tenant=... 期初=种子值、消耗/期末与
     SQL 独立聚合和钱包余额一致、恒等式成立、请求明细与 usage_facts 逐条一致、
     组织子行与独立 SQL 一致、租户流水不含 org_wallet/user_wallet。
  L3 组织台账：org_id 下钻到用户子行，核对充值/调整/消耗/期末。
  L4 用户台账：user_id 下钻到逐请求 token/模型/积分，且与组织子行一致。
  L5 错误与边界：未知租户 404、组织不属租户 404、用户不属组织 400、
     未来时间窗（无数据）汇总/请求/流水为空。
"""
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from datetime import datetime, timedelta, timezone

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import seed_fixtures as fx  # noqa: E402

DB_URL = os.environ.get("SIM_DB_URL", "")
GATEWAY = os.environ.get("SIM_GATEWAY_URL", "http://127.0.0.1:18782")
ADMIN_USER = os.environ.get("SIM_ADMIN_USER", "admin")
ADMIN_PASS = os.environ.get("SIM_ADMIN_PASS", "sim3t-admin-pass")
TENANT_A = "sim3t-tenant-a"


def q(sql: str) -> list[list[str]]:
    p = subprocess.run(["psql", DB_URL, "-X", "-q", "-tA", "-F", "\t", "-c", sql],
                       text=True, capture_output=True)
    if p.returncode != 0:
        raise RuntimeError("psql failed: %s\n%s" % (sql[:300], p.stderr))
    rows = []
    for line in p.stdout.splitlines():
        if line.strip() == "":
            continue
        rows.append(line.split("\t"))
    return rows


def q1(sql: str) -> str:
    rows = q(sql)
    return rows[0][0] if rows else ""


def qi(sql: str) -> int:
    v = q1(sql)
    return int(v) if v not in ("", "NULL") else 0


def http_json(method: str, path: str, token: str | None = None, body: dict | None = None):
    data = json.dumps(body).encode() if body is not None else None
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(GATEWAY + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            text = resp.read().decode()
            try:
                return resp.status, json.loads(text)
            except json.JSONDecodeError:
                return resp.status, text
    except urllib.error.HTTPError as e:
        text = e.read().decode()
        try:
            return e.code, json.loads(text)
        except json.JSONDecodeError:
            return e.code, text


def login() -> str:
    code, body = http_json("POST", "/api/auth/token", body={"username": ADMIN_USER, "password": ADMIN_PASS})
    if code != 200 or not isinstance(body, dict) or not body.get("access_token"):
        raise RuntimeError("admin login failed: HTTP %s %s" % (code, str(body)[:300]))
    return body["access_token"]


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


def ledger_sums(scope_where: str, from_iso: str, to_iso: str):
    row = q(
        "SELECT "
        "COALESCE(SUM(amount) FILTER (WHERE entry_type IN ('topup','subscribe')),0),"
        "COALESCE(SUM(amount) FILTER (WHERE entry_type IN ('adjust','refund')),0),"
        "COALESCE(SUM(amount) FILTER (WHERE entry_type='consume'),0),"
        "COALESCE(SUM(amount),0) "
        "FROM credit_ledger_with_current_month "
        "WHERE tenant_id='%s' AND created_at >= '%s' AND created_at < '%s' AND %s"
        % (TENANT_A, from_iso, to_iso, scope_where)
    )[0]
    topup, adjust, consume_sum, net = (int(x) for x in row)
    return {"topup": topup, "adjust": adjust, "consume": -consume_sum, "other": net - topup - adjust - consume_sum, "net": net}


def usage_rows(join_where: str, from_iso: str, to_iso: str):
    base = (
        "SELECT f.request_id, COALESCE(f.raw_model_name,''), f.prompt_tokens, f.completion_tokens, "
        "f.total_tokens, f.credits_charged, f.status "
        "FROM usage_facts f "
    )
    if join_where:
        base += ("JOIN api_keys k ON k.id = f.api_key_id "
                 "JOIN users u ON u.username = k.owner_user AND u.tenant_id = f.tenant_id ")
        base += "WHERE f.tenant_id='%s' AND f.occurred_at >= '%s' AND f.occurred_at < '%s' AND %s " % (
            TENANT_A, from_iso, to_iso, join_where)
    else:
        base += "WHERE f.tenant_id='%s' AND f.occurred_at >= '%s' AND f.occurred_at < '%s' " % (
            TENANT_A, from_iso, to_iso)
    base += "ORDER BY f.occurred_at DESC, f.request_id ASC"
    rows = q(base)
    out = []
    for r in rows:
        out.append({
            "request_id": r[0], "model": r[1], "prompt": int(r[2]), "completion": int(r[3]),
            "total": int(r[4]), "credits": int(r[5]), "status": r[6],
        })
    return out


def check_requests(checks: Checker, prefix: str, got_rows: list, db_rows: list):
    checks.check(prefix + "-req-count-vs-db", "响应请求行数=DB", len(got_rows), min(len(db_rows), 200))
    by_id = {r["request_id"]: r for r in db_rows}
    bad = []
    for r in got_rows:
        d = by_id.get(r["request_id"])
        if not d:
            bad.append(r["request_id"] + ":not-in-db")
            continue
        if (r["model"] != d["model"] or r["prompt_tokens"] != d["prompt"] or
                r["completion_tokens"] != d["completion"] or r["total_tokens"] != d["total"] or
                r["credits_charged"] != d["credits"] or r["status"] != d["status"]):
            bad.append(r["request_id"])
    checks.check(prefix + "-req-fields-vs-db", "逐请求 model/tokens/credits/status 与 DB 一致", len(bad), 0)
    if len(db_rows) <= 200:
        checks.check(prefix + "-req-id-set", "响应 request_id 集合=DB", len(got_rows) == len(db_rows), True)
    if db_rows:
        checks.check(prefix + "-req-model-nonempty", "请求明细均含模型名",
                     all(r["model"] for r in got_rows), True)


def main():
    if not DB_URL:
        raise SystemExit("SIM_DB_URL is required")
    dbname = DB_URL.rsplit("/", 1)[-1].split("?")[0]
    if not dbname.endswith("_test"):
        raise SystemExit("refusing to run against non-test database %r" % dbname)

    checks = Checker()
    now = datetime.now(timezone.utc)
    from_iso = (now - timedelta(hours=3)).strftime("%Y-%m-%dT%H:%M:%SZ")
    to_iso = (now + timedelta(minutes=10)).strftime("%Y-%m-%dT%H:%M:%SZ")
    period_q = "from=%s&to=%s" % (urllib.parse.quote(from_iso), urllib.parse.quote(to_iso))

    token = login()

    # ---------- 固定对象与操作前余额 ----------
    org_main = qi("SELECT id FROM organizations WHERE code='sim3t-org-a-main'")
    org_side = qi("SELECT id FROM organizations WHERE code='sim3t-org-a-side'")
    user_a1 = qi("SELECT id FROM users WHERE username='sim3t-a1'")
    user_a2 = qi("SELECT id FROM users WHERE username='sim3t-a2'")
    org_main_before = qi("SELECT COALESCE(balance_credits,0) FROM org_credit_wallets WHERE org_id=%d" % org_main)
    org_side_before = qi("SELECT COALESCE(balance_credits,0) FROM org_credit_wallets WHERE org_id=%d" % org_side)
    user_a1_before = qi("SELECT COALESCE(balance_credits,0) FROM user_credit_wallets WHERE user_id=%d" % user_a1)
    user_a2_before = qi("SELECT COALESCE(balance_credits,0) FROM user_credit_wallets WHERE user_id=%d" % user_a2)

    print("=== L1 钱包余额变动（管理面 PATCH）→ 台账流水 ===")
    wallet_ops = [
        ("org_topup", "PATCH", "/api/admin/orgs/%d/wallet" % org_main, org_main_before + 500),
        ("org_adjust", "PATCH", "/api/admin/orgs/%d/wallet" % org_side, org_side_before - 200),
        ("user_topup", "PATCH", "/api/users/%d/wallet" % user_a1, user_a1_before + 300),
        ("user_adjust", "PATCH", "/api/users/%d/wallet" % user_a2, user_a2_before - 100),
    ]
    for tag, method, path, target in wallet_ops:
        code, body = http_json(method, path, token=token, body={"balance_credits": target})
        checks.check("L1-%s-http" % tag, "%s HTTP 200" % tag, code, 200)
        got = body.get("wallet", {}).get("balance_credits") if isinstance(body, dict) else None
        checks.check("L1-%s-balance" % tag, "%s 钱包余额落库" % tag, got, target)

    # 余额不变（delta=0）不写流水
    wp_before = qi("SELECT count(*) FROM credit_ledger_hot WHERE tenant_id='%s' AND ref_type='wallet_patch'" % TENANT_A)
    code, _ = http_json("PATCH", "/api/users/%d/wallet" % user_a1, token=token, body={"balance_credits": user_a1_before + 300})
    wp_after = qi("SELECT count(*) FROM credit_ledger_hot WHERE tenant_id='%s' AND ref_type='wallet_patch'" % TENANT_A)
    checks.check("L1-noop-http", "余额不变 PATCH HTTP 200", code, 200)
    checks.check("L1-noop-no-ledger", "余额不变不写流水", wp_after - wp_before, 0)

    wp_rows = q(
        "SELECT entry_type, amount, balance_after, pool, note, ref_type, ref_id, detail::text "
        "FROM credit_ledger_hot WHERE tenant_id='%s' AND ref_type='wallet_patch' ORDER BY id" % TENANT_A
    )
    expected_wp = [
        ("topup", 500, org_main_before + 500, "org_wallet", "org_id:%d" % org_main, "wallet_patch", "admin"),
        ("adjust", -200, org_side_before - 200, "org_wallet", "org_id:%d" % org_side, "wallet_patch", "admin"),
        ("topup", 300, user_a1_before + 300, "user_wallet", "user_id:%d" % user_a1, "wallet_patch", "admin"),
        ("adjust", -100, user_a2_before - 100, "user_wallet", "user_id:%d" % user_a2, "wallet_patch", "admin"),
    ]
    checks.check("L1-wallet-patch-rows", "wallet_patch 流水行数", len(wp_rows), 4)
    wp_bad = []
    for i, exp in enumerate(expected_wp):
        if i >= len(wp_rows):
            wp_bad.append("missing-%d" % i)
            continue
        r = wp_rows[i]
        got = (r[0], int(r[1]), int(r[2]), r[3], r[4], r[5], r[6])
        if got != exp:
            wp_bad.append("%d:%s" % (i, got))
        try:
            d = json.loads(r[7])
            if d.get("delta") != exp[1] or d.get("before") is None or d.get("after") != exp[2] or d.get("operator") != "admin":
                wp_bad.append("%d:detail:%s" % (i, r[7]))
        except Exception:
            wp_bad.append("%d:bad-json" % i)
    checks.check("L1-wallet-patch-fields", "流水字段/balance_after/detail 与操作一致", len(wp_bad), 0)

    # 操作后余额
    org_main_after = org_main_before + 500
    org_side_after = org_side_before - 200
    user_a1_after = user_a1_before + 300
    user_a2_after = user_a2_before - 100

    # ---------- L2 租户台账 ----------
    print("\n=== L2 租户台账（期初/充值/消耗/调整/期末 + 组织子行 + 请求明细） ===")
    code, t = http_json("GET", "/api/admin/ledger/report?tenant=%s&%s" % (TENANT_A, period_q), token=token)
    checks.check("L2-http", "租户台账 HTTP 200", code, 200)
    if code != 200:
        raise SystemExit("tenant ledger failed: %s" % str(t)[:300])
    ts = t["summary"]
    tenant_cur = qi("SELECT COALESCE(granted_balance,0)+COALESCE(purchased_balance,0) FROM tenant_credit_wallets WHERE tenant_id='%s'" % TENANT_A)
    t_sums = ledger_sums("COALESCE(pool,'') NOT IN ('org_wallet','user_wallet')", from_iso, to_iso)
    checks.check("L2-level", "level=tenant", t["level"], "tenant")
    checks.check("L2-opening", "租户期初=种子 5000", ts["opening_balance"], fx.TENANTS[TENANT_A]["granted"] + fx.TENANTS[TENANT_A]["purchased"])
    checks.check("L2-topup", "租户级充值（组织/用户充值不计入）", ts["topup_total"], t_sums["topup"])
    checks.check("L2-consume", "租户消耗=SQL 独立聚合", ts["consume_total"], t_sums["consume"])
    checks.check("L2-adjust", "租户调整=SQL 独立聚合", ts["adjust_total"], t_sums["adjust"])
    checks.check("L2-other", "租户其他净额=SQL 独立聚合", ts["other_total"], t_sums["other"])
    checks.check("L2-closing", "租户期末=当前钱包余额", ts["closing_balance"], tenant_cur)
    checks.check("L2-current", "租户当前余额", ts["current_balance"], tenant_cur)
    checks.check("L2-identity", "恒等式 期初+充值+调整+其他-消耗=期末",
                 ts["opening_balance"] + ts["topup_total"] + ts["adjust_total"] + ts["other_total"] - ts["consume_total"],
                 ts["closing_balance"])
    t_usage = usage_rows("", from_iso, to_iso)
    checks.check("L2-usage-count", "请求数 vs usage_facts", ts["request_count"], len(t_usage))
    checks.check("L2-usage-tokens", "总 tokens vs usage_facts", ts["total_tokens"], sum(r["total"] for r in t_usage))
    checks.check("L2-usage-credits", "请求积分 vs usage_facts", ts["credits_charged"], sum(r["credits"] for r in t_usage))
    check_requests(checks, "L2", t["requests"], t_usage)
    checks.check("L2-requests-not-truncated", "租户请求明细未截断标记", t.get("requests_truncated"), False)
    checks.check("L2-entries-not-truncated", "租户流水未截断标记", t.get("entries_truncated"), False)

    # 组织子行
    org_db = {}
    for r in q(
        "SELECT o.id, o.name, o.code, COALESCE(w.balance_credits,0) FROM organizations o "
        "LEFT JOIN org_credit_wallets w ON w.org_id = o.id WHERE o.tenant_id='%s' ORDER BY o.id" % TENANT_A
    ):
        org_db[int(r[0])] = {"name": r[1], "code": r[2], "balance": int(r[3])}
    children = {c["id"]: c for c in t["children"]}
    checks.check("L2-org-children-count", "组织子行数=DB", len(children), len(org_db))
    checks.check("L2-org-children-ids", "组织子行 id 集合=DB", sorted(children.keys()), sorted(org_db.keys()))
    seed_org = {code: (w if w is not None else 0) for code, tenant, _isd, w in fx.ORGS if tenant == TENANT_A}
    for oid, meta in org_db.items():
        c = children.get(oid)
        if not c:
            continue
        sums = ledger_sums("pool='org_wallet' AND note='org_id:%d'" % oid, from_iso, to_iso)
        tag = "L2-child-%s" % meta["code"]
        checks.check(tag + "-opening", "期初=种子余额", c["opening_balance"], seed_org[meta["code"]])
        checks.check(tag + "-topup", "充值=SQL", c["topup_total"], sums["topup"])
        checks.check(tag + "-consume", "消耗=SQL", c["consume_total"], sums["consume"])
        checks.check(tag + "-adjust", "调整=SQL", c["adjust_total"], sums["adjust"])
        checks.check(tag + "-closing", "期末=当前组织钱包余额", c["closing_balance"], meta["balance"])
        checks.check(tag + "-identity", "恒等式",
                     c["opening_balance"] + c["topup_total"] + c["adjust_total"] + c["other_total"] - c["consume_total"],
                     c["closing_balance"])
    c_main = children[org_main]
    checks.check("L2-child-main-topup-500", "主组织子行含本次充值 +500", c_main["topup_total"], 500)
    c_side = children[org_side]
    checks.check("L2-child-side-adjust-200", "侧组织子行含本次调整 -200", c_side["adjust_total"], -200)

    # 租户流水不含 org_wallet / user_wallet
    bad_pool = [e for e in t["entries"] if e.get("pool") in ("org_wallet", "user_wallet")]
    checks.check("L2-entries-no-child-pool", "租户流水不含组织/用户层 pool", len(bad_pool), 0)
    db_entries = qi(
        "SELECT count(*) FROM credit_ledger_with_current_month WHERE tenant_id='%s' "
        "AND COALESCE(pool,'') NOT IN ('org_wallet','user_wallet') AND created_at >= '%s' AND created_at < '%s'"
        % (TENANT_A, from_iso, to_iso))
    checks.check("L2-entries-count", "租户流水条目数=DB（上限 200）", len(t["entries"]), min(db_entries, 200))

    # ---------- L3 组织台账 ----------
    print("\n=== L3 组织台账（下钻到用户子行） ===")
    code, o = http_json("GET", "/api/admin/ledger/report?tenant=%s&org_id=%d&%s" % (TENANT_A, org_main, period_q), token=token)
    checks.check("L3-http", "组织台账 HTTP 200", code, 200)
    os_ = o["summary"]
    o_sums = ledger_sums("pool='org_wallet' AND note='org_id:%d'" % org_main, from_iso, to_iso)
    checks.check("L3-level", "level=org", o["level"], "org")
    checks.check("L3-org-id", "org_id", o.get("org_id"), org_main)
    checks.check("L3-opening", "组织期初=种子 3000", os_["opening_balance"], 3000)
    checks.check("L3-topup", "组织充值 +500", os_["topup_total"], 500)
    checks.check("L3-topup-sql", "组织充值=SQL", os_["topup_total"], o_sums["topup"])
    checks.check("L3-consume", "组织消耗=SQL", os_["consume_total"], o_sums["consume"])
    checks.check("L3-adjust", "组织调整=SQL", os_["adjust_total"], o_sums["adjust"])
    checks.check("L3-closing", "组织期末=操作后钱包余额", os_["closing_balance"], org_main_after)
    checks.check("L3-identity", "恒等式",
                 os_["opening_balance"] + os_["topup_total"] + os_["adjust_total"] + os_["other_total"] - os_["consume_total"],
                 os_["closing_balance"])

    o_usage = usage_rows("u.org_id=%d" % org_main, from_iso, to_iso)
    checks.check("L3-usage-count", "组织请求数 vs usage_facts", os_["request_count"], len(o_usage))
    checks.check("L3-usage-credits", "组织请求积分 vs usage_facts", os_["credits_charged"], sum(r["credits"] for r in o_usage))
    check_requests(checks, "L3", o["requests"], o_usage)
    checks.check("L3-requests-not-truncated", "组织请求明细未截断标记", o.get("requests_truncated"), False)
    checks.check("L3-entries-not-truncated", "组织流水未截断标记", o.get("entries_truncated"), False)

    user_db = {}
    for r in q(
        "SELECT u.id, u.username, COALESCE(w.balance_credits,0) FROM users u "
        "LEFT JOIN user_credit_wallets w ON w.user_id = u.id "
        "WHERE u.tenant_id='%s' AND u.org_id=%d ORDER BY u.id" % (TENANT_A, org_main)
    ):
        user_db[int(r[0])] = {"username": r[1], "balance": int(r[2])}
    uchildren = {c["id"]: c for c in o["children"]}
    checks.check("L3-user-children-count", "用户子行数=DB", len(uchildren), len(user_db))
    checks.check("L3-user-children-ids", "用户子行 id 集合=DB", sorted(uchildren.keys()), sorted(user_db.keys()))
    seeder = {u: w for u, _tn, _oc, w in fx.USERS}
    for uid, meta in user_db.items():
        c = uchildren.get(uid)
        if not c:
            continue
        sums = ledger_sums("pool='user_wallet' AND note='user_id:%d'" % uid, from_iso, to_iso)
        tag = "L3-child-%s" % meta["username"]
        checks.check(tag + "-opening", "期初=种子余额", c["opening_balance"], seeder[meta["username"]])
        checks.check(tag + "-topup", "充值=SQL", c["topup_total"], sums["topup"])
        checks.check(tag + "-consume", "消耗=SQL", c["consume_total"], sums["consume"])
        checks.check(tag + "-adjust", "调整=SQL", c["adjust_total"], sums["adjust"])
        checks.check(tag + "-closing", "期末=当前用户钱包余额", c["closing_balance"], meta["balance"])
    checks.check("L3-child-a1-topup-300", "用户 a1 子行含本次充值 +300",
                 uchildren[user_a1]["topup_total"], 300)
    checks.check("L3-child-a2-adjust-100", "用户 a2 子行含本次调整 -100",
                 uchildren[user_a2]["adjust_total"], -100)
    bad_pool = [e for e in o["entries"] if e.get("pool") != "org_wallet"]
    checks.check("L3-entries-pool", "组织流水 pool 均为 org_wallet", len(bad_pool), 0)

    # ---------- L4 用户台账 ----------
    print("\n=== L4 用户台账（逐请求明细） ===")
    code, u = http_json(
        "GET", "/api/admin/ledger/report?tenant=%s&org_id=%d&user_id=%d&%s" % (TENANT_A, org_main, user_a1, period_q),
        token=token)
    checks.check("L4-http", "用户台账 HTTP 200", code, 200)
    us = u["summary"]
    u_sums = ledger_sums("pool='user_wallet' AND note='user_id:%d'" % user_a1, from_iso, to_iso)
    checks.check("L4-level", "level=user", u["level"], "user")
    checks.check("L4-username", "username", u.get("username"), "sim3t-a1")
    checks.check("L4-opening", "用户期初=种子 1000", us["opening_balance"], 1000)
    checks.check("L4-topup", "用户充值 +300", us["topup_total"], 300)
    checks.check("L4-topup-sql", "用户充值=SQL", us["topup_total"], u_sums["topup"])
    checks.check("L4-consume", "用户消耗=SQL", us["consume_total"], u_sums["consume"])
    checks.check("L4-adjust", "用户调整=SQL", us["adjust_total"], u_sums["adjust"])
    checks.check("L4-closing", "用户期末=操作后钱包余额", us["closing_balance"], user_a1_after)
    checks.check("L4-identity", "恒等式",
                 us["opening_balance"] + us["topup_total"] + us["adjust_total"] + us["other_total"] - us["consume_total"],
                 us["closing_balance"])
    u_usage = usage_rows("u.id=%d" % user_a1, from_iso, to_iso)
    checks.check("L4-usage-count", "用户请求数 vs usage_facts", us["request_count"], len(u_usage))
    checks.check("L4-usage-tokens", "用户总 tokens vs usage_facts", us["total_tokens"], sum(r["total"] for r in u_usage))
    checks.check("L4-usage-credits", "用户积分 vs usage_facts", us["credits_charged"], sum(r["credits"] for r in u_usage))
    checks.check("L4-requests-nonempty", "用户请求明细非空", len(u["requests"]) > 0, True)
    check_requests(checks, "L4", u["requests"], u_usage)
    checks.check("L4-requests-not-truncated", "用户请求明细未截断标记", u.get("requests_truncated"), False)
    checks.check("L4-entries-not-truncated", "用户流水未截断标记", u.get("entries_truncated"), False)
    bad_owner = [r for r in u["requests"] if r.get("owner_user") != "sim3t-a1"]
    checks.check("L4-requests-owner", "用户请求明细归属均为 sim3t-a1", len(bad_owner), 0)
    bad_pool = [e for e in u["entries"] if e.get("pool") != "user_wallet"]
    checks.check("L4-entries-pool", "用户流水 pool 均为 user_wallet", len(bad_pool), 0)
    checks.check("L4-entries-has-topup", "用户流水含 wallet_patch topup",
                 any(e["entry_type"] == "topup" and e["ref_type"] == "wallet_patch" and e["amount"] == 300 for e in u["entries"]), True)
    checks.check("L4-children-empty", "用户级无子行", len(u["children"]), 0)

    # 用户级（不传 org_id）推导组织并与组织子行一致
    code, u2 = http_json("GET", "/api/admin/ledger/report?tenant=%s&user_id=%d&%s" % (TENANT_A, user_a1, period_q), token=token)
    checks.check("L4-derive-org-http", "仅 user_id 查询 HTTP 200", code, 200)
    checks.check("L4-derive-org-id", "自动推导 org_id", u2.get("org_id"), org_main)
    checks.check("L4-derive-org-name", "自动带出 org_name", u2.get("org_name"), "sim3t-org-a-main")
    checks.check("L4-child-parity-opening", "用户台账期初=组织子行期初", us["opening_balance"], uchildren[user_a1]["opening_balance"])
    checks.check("L4-child-parity-consume", "用户台账消耗=组织子行消耗", us["consume_total"], uchildren[user_a1]["consume_total"])
    checks.check("L4-child-parity-closing", "用户台账期末=组织子行期末", us["closing_balance"], uchildren[user_a1]["closing_balance"])

    # ---------- L5 错误与边界 ----------
    print("\n=== L5 错误与边界 ===")
    code, _ = http_json("GET", "/api/admin/ledger/report?tenant=no-such-tenant&%s" % period_q, token=token)
    checks.check("L5-unknown-tenant-404", "未知租户 404", code, 404)
    code, _ = http_json("GET", "/api/admin/ledger/report?tenant=sim3t-tenant-b&org_id=%d&%s" % (org_main, period_q), token=token)
    checks.check("L5-org-other-tenant-404", "组织不属租户 404", code, 404)
    code, _ = http_json("GET", "/api/admin/ledger/report?tenant=%s&org_id=%d&user_id=%d&%s" % (TENANT_A, org_side, user_a1, period_q), token=token)
    checks.check("L5-user-not-in-org-400", "用户不属组织 400", code, 400)
    code, _ = http_json("GET", "/api/admin/ledger/report?tenant=%s&from=2026-12-23&to=2026-12-01" % TENANT_A, token=token)
    checks.check("L5-bad-range-400", "非法时间窗 400", code, 400)
    code, _ = http_json("GET", "/api/admin/ledger/report?%s" % period_q)
    checks.check("L5-unauth-401", "未认证 401", code, 401)

    future_from = (now + timedelta(hours=1)).strftime("%Y-%m-%dT%H:%M:%SZ")
    future_to = (now + timedelta(hours=2)).strftime("%Y-%m-%dT%H:%M:%SZ")
    code, fut = http_json(
        "GET", "/api/admin/ledger/report?tenant=%s&org_id=%d&user_id=%d&from=%s&to=%s"
        % (TENANT_A, org_main, user_a1, future_from, future_to), token=token)
    checks.check("L5-future-http", "未来时间窗 HTTP 200", code, 200)
    if code == 200:
        fs = fut["summary"]
        checks.check("L5-future-consume-zero", "未来窗消耗 0", fs["consume_total"], 0)
        checks.check("L5-future-requests-empty", "未来窗请求为空", len(fut["requests"]), 0)
        checks.check("L5-future-entries-empty", "未来窗流水为空", len(fut["entries"]), 0)
        checks.check("L5-future-opening-eq-closing", "未来窗期初=期末=当前钱包", fs["opening_balance"], fs["closing_balance"])
        checks.check("L5-future-closing-user", "未来窗期末=用户当前钱包", fs["closing_balance"], user_a1_after)

    failed = checks.fail()
    summary = {
        "db": dbname,
        "gateway": GATEWAY,
        "generated_at": time.strftime("%Y-%m-%d %H:%M:%S"),
        "period": {"from": from_iso, "to": to_iso},
        "wallet_ops": {
            "org_main": {"id": org_main, "before": org_main_before, "after": org_main_after},
            "org_side": {"id": org_side, "before": org_side_before, "after": org_side_after},
            "user_a1": {"id": user_a1, "before": user_a1_before, "after": user_a1_after},
            "user_a2": {"id": user_a2, "before": user_a2_before, "after": user_a2_after},
        },
        "tenant_summary": t["summary"],
        "org_summary": o["summary"],
        "user_summary": u["summary"],
        "checks": checks.items,
        "passed": len(checks.items) - len(failed),
        "failed": len(failed),
    }
    out = os.environ.get("LEDGER_RESULT_JSON", "/tmp/ledger-verify-result.json")
    with open(out, "w") as f:
        json.dump(summary, f, ensure_ascii=False, indent=2)
    print("\n=== 台账验证汇总：PASS=%d FAIL=%d（结果 JSON：%s） ===" % (
        summary["passed"], summary["failed"], out))
    if failed:
        for f_ in failed:
            print("FAIL", f_)
        sys.exit(1)


if __name__ == "__main__":
    main()
