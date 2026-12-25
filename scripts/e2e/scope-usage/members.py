"""Real account moves, multiple model clients and repeatable legacy ledger checks."""
import json
import re
from datetime import datetime, timedelta
from urllib.parse import urlsplit
from zoneinfo import ZoneInfo

import run_simulation as sim
import seed_fixtures as fx
from exercise import MODEL, OUT, TENANT, get_json, maestro, request, wait_for
from verify_reports import check_fixture, export_check


def main():
    check_fixture()
    if not __debug__ or not re.fullmatch("/llmgw_scope_qa_[0-9a-f]{12}_test", urlsplit(sim.DB_URL).path):
        raise RuntimeError("Requires a disposable sandbox.py database")
    token = sim.login("admin")[0]
    member = sim.sql_int("SELECT id FROM users WHERE username='sim3t-a2'")
    first = sim.sql_int("SELECT org_id FROM users WHERE username='sim3t-a2'")
    second = sim.sql_int("SELECT org_id FROM users WHERE username='sim3t-a3'")
    assert 0 < first != second and member > 0
    key = fx.KEYS["k-a2"][2]
    path = f"/api/users/{member}"
    request(path, token, "PUT", {"role": "user"})
    assert sim.chat(key)[0] == 200
    assert sim.chat(fx.KEYS["k-a1"][2], "sim3t-gamma")[0] == 200
    wait_for("SELECT count(*) FROM credit_ledger_with_current_month WHERE pool='org_wallet'", 2)
    request(f"/api/admin/orgs/{second}/members", token, "POST", {"user_id": member})
    assert request(path, token)["org"]["id"] == second
    maestro("admin", second, member, key=key, flow="members")
    wait_for("SELECT count(*) FROM usage_facts", 4)
    wait_for("SELECT count(*) FROM request_metrics WHERE org_id IS NOT NULL", 4)
    assert sim.sql_int("SELECT count(*) FROM organizations WHERE code='scope-qa' AND name='Quota Review'") == 1
    assert sim.sql(f"SELECT org_id,role,display_name FROM users WHERE id={member}") == f"{first}|user|Review Member"
    assert get_json(MODEL + "/test/stats")["calls"] == 4
    today = datetime.now(ZoneInfo("Asia/Shanghai")).date()
    base = f"/api/admin/billing/scope-report?start={today-timedelta(days=2)}&end={today}"
    checks = {}
    for scope, subject, size, total in (("tenant", TENANT, 4, 130), ("org", first, 3, 105),
                                        ("org", second, 1, 25), ("user", member, 3, 90)):
        url = f"{base}&scope={scope}&{scope}_id={subject}"
        for table in ["models", "requests", "reconcile"]:
            report = request(url + "&table=" + table, token)
            rows = [dict(zip(report["columns"], r)) for r in report["rows"]]
            assert sum(r.get("requests", 1) for r in rows) == size, (scope, table, rows)
            assert sum(r["credits"] for r in rows) == total, (scope, table, rows)
            assert all(r.get("difference", 0) == 0 for r in rows), (scope, table, rows)
            if table == "models" and scope == "tenant":
                assert {r["username"] for r in rows} == {"sim3t-a1", "sim3t-a2"}
                assert any(r["resource:sim3t-alpha"] == 2 and r["resource:sim3t-gamma"] == 1 for r in rows)
        checks[f"{scope}-{subject}"] = {"requests": size, "credits": total}
        export_check(token, url + "&table=reconcile", report, OUT / f"{scope}-{subject}.xlsx")
    ledger = f"/api/admin/ledger/report?tenant={TENANT}"
    for org, charge in ((first, 65), (second, 25)):
        detail = request(f"{ledger}&org_id={org}&user_id={member}", token)
        child = next(c for c in request(f"{ledger}&org_id={org}", token)["children"] if c["id"] == member)
        for item in (detail["summary"], child):
            assert item["other_total"] == 0 and item["consume_total"] == charge, item
            assert all(item[col] is None for col in ("opening_balance", "closing_balance", "current_balance"))
        assert all(row["balance_after"] is None for row in detail["entries"])
    unscoped = request(f"{ledger}&user_id={member}", token)["summary"]
    assert unscoped["current_balance"] == 710 and unscoped["consume_total"] == 90
    (OUT / "transfer.json").write_text(json.dumps(checks, indent=2))
    print("PASS end-to-end organization creation, profile edit, promotion, demotion, transfer and split history", checks)


if __name__ == "__main__":
    main()
