"""Manage policy on one gateway and send requests to a second, warmed node."""
import json
import os
import re
import time
import urllib.error
import urllib.request
from urllib.parse import urlsplit

import run_simulation as sim
from exercise import KEY, MODEL, OUT, TENANT, check_metrics, get_json, request, wait_for
from verify_reports import check_fixture


def main():
    check_fixture()
    if not __debug__ or not re.fullmatch("/llmgw_scope_qa_[0-9a-f]{12}_test", urlsplit(sim.DB_URL).path):
        raise RuntimeError("Requires a disposable sandbox.py database")
    peer = "http://127.0.0.1:" + str(int(os.environ["SIM_PEER_PORT"]))
    assert peer != sim.GATEWAY
    token = sim.login("admin")[0]
    uid, org = map(int, sim.sql("SELECT id,org_id FROM users WHERE username='sim3t-a3'").split("|"))
    model = "sim3t-alpha"
    chat = json.dumps({"model": model, "messages": [{"role": "user", "content": "check"}]}).encode()
    samples = []
    outcomes = {}

    def query(path, body=None):
        req = urllib.request.Request(peer + path, body,
                                     {"Authorization": "Bearer " + KEY, "Content-Type": "application/json"})
        try:
            response = urllib.request.urlopen(req, timeout=30)
        except urllib.error.HTTPError as exc:
            response = exc
        with response:
            return response.status, response.read(), response.headers.get("X-Request-Id")

    def check(scope, allowed):
        # Only poll discovery. Never retry a billable request to get a pass.
        start = time.monotonic()
        while True:
            code, data, _ = query("/v1/models")
            assert code == 200, code
            if (model.encode() in data) == allowed or time.monotonic() - start >= 4:
                break
            time.sleep(.05)
        elapsed = time.monotonic() - start
        before = get_json(MODEL + "/test/stats")["calls"]
        status, _, rid = query("/v1/chat/completions", chat)
        assert rid and rid not in outcomes
        outcomes[rid] = allowed
        delta = get_json(MODEL + "/test/stats")["calls"] - before
        seen = model.encode() in data
        row = dict(scope=scope, allowed=allowed, listed=seen, chat=status, upstream=delta, seconds=round(elapsed, 3))
        samples.append(row)
        (OUT / "peers.json").write_text(json.dumps(samples, indent=2))
        assert (seen, status, delta) == (allowed, 200 if allowed else 403, int(allowed)), row
        assert elapsed < 5, row
        print("PASS peer", row)

    check("initial", True)
    for scope, path in [
        ("tenant", f"/api/admin/tenants/{TENANT}"), ("org", f"/api/admin/orgs/{org}"), ("user", f"/api/users/{uid}")
    ]:
        rules = path + "/model-policies"
        request(rules, token, "POST", {"canonical_name": model, "mode": "deny", "reason": "peer"},
                status=(200, 201))
        rule = next(p for p in request(rules, token)["policies"] if p["canonical_name"] == model)
        check(scope, False)
        request(rules + "/" + str(rule["id"]), token, "DELETE")
        check(scope, True)
        if scope != "tenant":
            for active in (False, True):
                request(path, token, "PATCH" if scope == "org" else "PUT", {"enabled": active})
                check(scope + "-active", active)
    wait_for("SELECT count(*) FROM usage_facts", 11)
    wait_for("SELECT count(*) FROM credit_ledger_with_current_month WHERE entry_type='consume'", 18)
    facts = sim.sql("SELECT request_id,status,credits_charged FROM usage_facts").splitlines()
    assert set(facts) == {rid + ("|success|25" if allowed else "|failure|0") for rid, allowed in outcomes.items()}
    posted = sim.sql(f"""SELECT ref_id FROM credit_ledger_with_current_month
        WHERE entry_type='consume' AND owner_user='sim3t-a3' AND tenant_id='{TENANT}'
          AND (pool IN ('granted','purchased') OR (pool='org_wallet' AND note='org_id:{org}')
                OR (pool='user_wallet' AND note='user_id:{uid}'))
        GROUP BY ref_id HAVING count(DISTINCT pool)=3 AND min(amount)=max(amount) AND min(amount)=-25""")
    assert set(posted.splitlines()) == {rid for rid, allowed in outcomes.items() if allowed}
    check_metrics(6, 150, gateways=[sim.GATEWAY, peer])
    print("PASS peers: 11 requests, 5 blocked, 6 charged, 150 credits per level")


if __name__ == "__main__":
    main()
