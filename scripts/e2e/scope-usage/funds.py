"""Exercise credit, staged subscription periods and the posted-balance API."""
import json
import os
import re
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime
from urllib.parse import urlsplit
from zoneinfo import ZoneInfo

import run_simulation as sim
import seed_fixtures as fx
from exercise import MODEL, OUT, get_json, request, wait_for
from verify_reports import check_fixture, export_check


def main():
    check_fixture()
    if not __debug__ or not re.fullmatch("/llmgw_scope_qa_[0-9a-f]{12}_test", urlsplit(sim.DB_URL).path):
        raise RuntimeError("Requires a disposable sandbox.py database")
    start = str(datetime.now(ZoneInfo("Asia/Shanghai")).date())
    tok = sim.login("admin")[0]
    wallet = "/api/admin/tenants/sim3t-tenant-d/wallet"
    key = fx.KEYS["k-d1"][2]
    sent = []

    def patch(payload):
        return request(wallet, tok, "PATCH", payload)["wallet"]["balance_credits"]

    def charge(expected, balance, remaining=0):
        before = get_json(MODEL + "/test/stats")["calls"]
        st, reply = sim.chat(key, "sim3t-alpha")
        assert st == expected, (st, reply)
        assert get_json(MODEL + "/test/stats")["calls"] - before == (1 if expected == 200 else 0)
        wait_for("SELECT balance_credits FROM tenant_credit_wallets WHERE tenant_id='sim3t-tenant-d'", balance)
        wait_for("""SELECT coalesce(sum(quota_remaining),0) FROM tenant_subscriptions
                    WHERE tenant_id='sim3t-tenant-d' AND status='active'""", remaining)
        sent.append({"status": st, "balance": balance, "quota": remaining})
        print("HTTP", st, "prepaid", balance, "subscription", remaining)

    assert patch({"credit_limit_credits": 0}) == 20
    charge(402, 20)
    assert patch({"credit_limit_credits": 5, "credit_policy": "block"}) == 20
    charge(402, 20)
    assert patch({"credit_policy": "warn"}) == 20
    charge(200, -5)
    charge(402, -5)
    # A repeated click or retry of a confirmed receipt must not credit twice.
    topup = {"topup_credits": 30, "idempotency_key": "scope-test-tenantd-topup-0001"}
    with ThreadPoolExecutor(4) as pool:
        assert list(pool.map(patch, [topup] * 4)) == [25] * 4
    wait_for("SELECT count(*) FROM credit_ledger_with_current_month WHERE entry_type='topup'", 1)
    charge(200, 0)
    charge(402, 0)
    assert patch({"credit_limit_credits": 0}) == 0
    sim.sql("""INSERT INTO subscription_plans(code,tier,name,price_cents,monthly_credits)
         VALUES('scope-plan','basic','scope-plan',0,40);
       INSERT INTO tenant_subscriptions(tenant_id,plan_id,status,period_start,period_end,quota_remaining)
         SELECT 'sim3t-tenant-d',id,'active',now()+interval '1 day',now()+interval '31 days',40
         FROM subscription_plans WHERE code='scope-plan'""")
    charge(402, 0, 40)
    sim.sql("""UPDATE tenant_subscriptions SET period_start=now()-interval '1 day'
               WHERE tenant_id='sim3t-tenant-d'""")
    charge(200, 0, 15)
    charge(402, 0, 15)
    assert patch({"topup_credits": 10, "idempotency_key": "scope-test-tenantd-topup-0002"}) == 10
    charge(200, 0, 0)
    charge(402, 0, 0)
    # Advance only the synthetic periods, never the computer clock.
    sim.sql("""UPDATE tenant_subscriptions SET period_end=now()-interval '1 minute',status='expired'
            WHERE tenant_id='sim3t-tenant-d';
         INSERT INTO tenant_subscriptions(tenant_id,plan_id,status,period_start,period_end,quota_remaining)
           SELECT 'sim3t-tenant-d',id,'active',now(),now()+interval '30 days',40
           FROM subscription_plans WHERE code='scope-plan'""")
    charge(200, 0, 15)
    wait_for("SELECT count(*) FROM usage_facts WHERE tenant_id='sim3t-tenant-d'", len(sent))
    wait_for("""SELECT count(*) FROM credit_ledger_with_current_month WHERE pool='user_wallet'
            AND entry_type='consume' AND tenant_id='sim3t-tenant-d'""", 5)
    assert sim.sql_int("""SELECT count(*) FROM credit_ledger_with_current_month l JOIN usage_facts f
               ON f.request_id=l.ref_id AND f.tenant_id=l.tenant_id
               WHERE f.status<>'success' AND l.entry_type='consume'""") == 0
    today = str(datetime.now(ZoneInfo("Asia/Shanghai")).date())
    url = f"/api/admin/billing/scope-report?scope=tenant&tenant_id=sim3t-tenant-d&start={start}&end={today}"
    statement = request(url + "&table=reconcile", tok)
    days = [dict(zip(statement["columns"], r)) for r in reversed(statement["rows"])]
    assert days and all(a["closing"] == b["opening"] for a, b in zip(days, days[1:]))
    totals = {k: sum(day[k] for day in days) for k in statement["columns"]
              if k not in ("day", "opening", "closing")}
    totals.update(opening=days[0]["opening"], closing=days[-1]["closing"])
    assert totals == dict(requests=len(sent), opening=20, topups=40, adjustments=0,
                          wallet=60, subscription=65, debited=125, credits=125, difference=0, closing=0), totals
    for name in ["reconcile", "requests", "ledger"]:
        path = url + "&table=" + name
        data = request(path, tok)
        export_check(tok, path, data, OUT / f"funds-{name}.xlsx")
    (OUT / "recovery.json").write_text(json.dumps({"samples": sent, "statement": totals}, indent=2))
    print("PASS subscription and credit line reconciliation", totals)


if __name__ == "__main__":
    main()
