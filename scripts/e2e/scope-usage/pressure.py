"""Race a single remaining grant through two independent gateway processes."""
import json
import os
import re
from concurrent.futures import ThreadPoolExecutor
from http.client import HTTPConnection
from threading import Barrier
from urllib.parse import urlsplit

import run_simulation as sim
import seed_fixtures as fx
from exercise import MODEL, OUT, TENANT, check_metrics, get_json, request, wait_for
from verify_reports import check_fixture


def client(port, key, tenant_wallet):
    connection = HTTPConnection("127.0.0.1", port, timeout=30)
    try:
        payload = {"model": "sim3t-alpha", "messages": [{"role": "user", "content": "hi"}]}
        headers = {"Content-Type": "application/json", "Authorization": "Bearer " + fx.KEYS[key][2]}
        connection.request("POST", "/v1/chat/completions", json.dumps(payload), headers)
        response = connection.getresponse()
        data = json.loads(response.read())
        if response.status == 402:
            # Tenant exhaustion can also be rejected at the earlier subscription gate.
            if tenant_wallet and data.get("error", {}).get("code") == "insufficient_credits":
                assert data["error"]["type"] == "insufficient_quota"
            else:
                assert sim.err_policy(data) == "block", data
        return response.status, response.headers["X-Request-Id"]
    finally:
        connection.close()


def main():
    check_fixture()
    if not __debug__ or not re.fullmatch("/llmgw_scope_qa_[0-9a-f]{12}_test", urlsplit(sim.DB_URL).path):
        raise RuntimeError("Requires a disposable sandbox.py database")
    ports = (urlsplit(sim.GATEWAY).port, int(os.environ["SIM_PEER_PORT"]))
    assert ports[0] != ports[1]
    token = sim.login("admin")[0]
    user = sim.sql_int("SELECT id FROM users WHERE username='sim3t-a1'")
    org = sim.sql_int("SELECT org_id FROM users WHERE username='sim3t-a1'")
    cases = [
        ("tenant", f"/api/admin/tenants/{TENANT}", "daily", ["k-a1", "k-a2", "k-a3"]),
        ("org", f"/api/admin/orgs/{org}", "weekly", ["k-a1", "k-a2", "k-a1"]),
        ("user", f"/api/users/{user}", "monthly", ["k-a1"] * 3),
    ]
    wallets = os.environ["SIM_PRESSURE_MODE"] == "wallet-pressure"
    samples = []
    attempts = 0
    outcomes = {}
    owners = {}
    for scope, base, period, keys in cases:
        path = base + ("/wallet" if wallets else "/period-quotas")

        def used():
            entries = request(path, token)["usage"]
            return next(r["used_credits"] for r in entries if r["period"] == period)

        for sequence, concurrent in enumerate((False, True, False, True)):
            if wallets:
                limit = 25
                request(path, token, "PATCH",
                        {"credit_policy": "block", "credit_limit_credits": 0, "balance_credits": limit})
            else:
                limit = used() + 25
                request(path, token, "PUT", {"period": period, "limit_credits": limit, "overage_policy": "block"})
            # No waits for persistence between clients. The model costs 25 credits.
            barrier = Barrier(len(keys)) if concurrent else None

            def call(index):
                if barrier:
                    barrier.wait(timeout=15)
                return client(ports[(index + sequence // 2) % 2], keys[index], wallets and scope == "tenant")

            if concurrent:
                with ThreadPoolExecutor(max_workers=len(keys)) as clients:
                    results = list(clients.map(call, range(len(keys))))
            else:
                results = [call(0), call(1)]
            codes = [status for status, _ in results]
            if concurrent:
                assert sorted(codes) == [200, 402, 402], (scope, codes)
            else:
                assert codes == [200, 402], (scope, codes)
            for index, (status, rid) in enumerate(results):
                assert rid and rid not in outcomes
                outcomes[rid] = status
                owners[rid] = fx.KEYS[keys[index]][1]
            attempts += len(codes)
            successful = len(samples) + 1
            wait_for("SELECT count(*) FROM usage_facts", attempts)
            wait_for("SELECT count(*) FROM credit_ledger_with_current_month WHERE entry_type='consume'", 3*successful)
            wait_for("SELECT sum(credits_charged) FROM usage_facts", successful*25)
            assert get_json(MODEL + "/test/stats")["calls"] == successful
            if wallets:
                # Read the same resource as the scoped wallet panel.
                details = request(path if scope == "tenant" else base, token)
                account = details["org"] if scope == "org" else details
                assert account["wallet"]["balance_credits"] == 0
            else:
                assert used() == limit, (scope, limit, used())
            samples.append(dict(scope=scope, period=None if wallets else period, concurrent=concurrent, limit=limit, codes=codes))
            print("PASS", samples[-1])
        if wallets:
            request(path, token, "PATCH", {"balance_credits": 5000})
        else:
            request(path + "?period=" + period, token, "DELETE")
    posted = set(sim.sql("""
          SELECT ref_id FROM credit_ledger_with_current_month WHERE entry_type='consume'
          GROUP BY ref_id HAVING count(*)=3 AND count(DISTINCT pool)=3 AND min(amount)=max(amount)
          AND min(amount)=-25 AND bool_or(pool IN ('granted','purchased'))
          AND bool_or(pool='org_wallet') AND bool_or(pool='user_wallet')""").splitlines())
    assert posted == {rid for rid, status in outcomes.items() if status == 200}
    assigned = sim.sql("""
        SELECT l.ref_id,u.username FROM credit_ledger_with_current_month l
        JOIN users u ON u.username=l.owner_user AND u.tenant_id=l.tenant_id
        WHERE l.entry_type='consume' AND
         ((l.pool='org_wallet' AND l.note='org_id:'||u.org_id)
          OR (l.pool='user_wallet' AND l.note='user_id:'||u.id)
          OR l.pool IN ('purchased','granted'))
        GROUP BY l.ref_id,u.username HAVING count(*)=3""").splitlines()
    assert set(assigned) == {rid + "|" + owners[rid] for rid in posted}
    facts = sim.sql("SELECT request_id,status,credits_charged FROM usage_facts").splitlines()
    assert set(facts) == {rid + ("|success|25" if status == 200 else "|failure|0")
                         for rid, status in outcomes.items()}
    check_metrics(12, 300, rejected_per_level=None if wallets else 6,
                  gateways=[f"http://127.0.0.1:{port}" for port in ports])
    (OUT / "pressure.json").write_text(json.dumps(samples, indent=2))
    print("PASS " + os.environ["SIM_PRESSURE_MODE"] + ": 2 gateways, 30 real requests, 12 model calls, 18 blocked, 36 wallet postings")


if __name__ == "__main__":
    main()
