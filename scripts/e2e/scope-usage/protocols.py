"""Assert the same quota boundary on four public protocols and verify audio settlement."""
import json
import re
import urllib.error
import urllib.request
from urllib.parse import urlsplit

import run_simulation as sim
import seed_fixtures as fx
from exercise import MODEL, OUT, TENANT, check_metrics, get_json, request, wait_for
from verify_reports import check_fixture


def audio_form(case):
    # The fixture provider only examines the part name. No recording or media is needed.
    text = '--test\r\nContent-Disposition: form-data; name="model"\r\n\r\nsim3t-delta\r\n'
    if case.startswith("stream"):
        text += '--test\r\nContent-Disposition: form-data; name="stream"\r\n\r\ntrue\r\n'
    text += f'--test\r\nContent-Disposition: form-data; name="file"; filename="{case}.wav"\r\n'
    return (text + 'Content-Type: audio/wav\r\n\r\nfixture\r\n--test--\r\n').encode()


def main():
    check_fixture()
    if not __debug__ or not re.fullmatch("/llmgw_scope_qa_[0-9a-f]{12}_test", urlsplit(sim.DB_URL).path):
        raise RuntimeError("Requires a disposable sandbox.py database")
    key = fx.KEYS["k-a1"][2]
    token = sim.login("admin")[0]
    uid, org = sim.sql("SELECT id,org_id FROM users WHERE username='sim3t-a1'").split("|")
    rules = [
        ("tenant", f"/api/admin/tenants/{TENANT}/period-quotas", "daily"),
        ("org", f"/api/admin/orgs/{org}/period-quotas", "weekly"),
        ("user", f"/api/users/{uid}/period-quotas", "monthly"),
    ]
    samples = {}
    balances = f"""SELECT
        (SELECT balance_credits FROM tenant_credit_wallets WHERE tenant_id='{TENANT}'),
        (SELECT balance_credits FROM org_credit_wallets WHERE org_id={int(org)}),
        (SELECT balance_credits FROM user_credit_wallets WHERE user_id={int(uid)})"""
    opening = list(map(int, sim.sql(balances).split("|")))
    for _, path, _ in rules:
        request(path.removesuffix("/period-quotas") + "/wallet", token, "PATCH",
                {"credit_limit_credits": 0, "credit_policy": "block"})

    def send(path, data, status, cost):
        multipart = isinstance(data, bytes)
        headers = {"Authorization": "Bearer " + key, "X-Request-Id": "client-duplicate",
                   "anthropic-version": "2023-06-01",
                   "Content-Type": "multipart/form-data; boundary=test" if multipart else "application/json"}
        body = data if multipart else json.dumps(data).encode()
        req = urllib.request.Request(sim.GATEWAY + "/v1/" + path, body, headers=headers)
        try:
            response = urllib.request.urlopen(req, timeout=25)
        except urllib.error.HTTPError as exc:
            response = exc
        with response:
            reply = response.read()
            rid = response.headers.get("X-Request-Id")
            assert rid and rid != "client-duplicate" and rid not in samples, (rid, path)
            assert response.status == status, (path, status, response.status, reply[:140])
            if status == 402:
                err = json.loads(reply)["error"]
                for secret in ("used=", "limit=", "balance=", "in-flight estimates", "current_balance", "available_credit"):
                    assert secret not in reply.decode(), (path, secret)
                if path == "chat/completions":
                    assert err["code"] == "billing_insufficient_balance" and err["details"]["policy"] == "block"
                    assert err["details"].get("period") == period and err["details"].get("scope") == scope, err
                    assert "top up" not in err["message"].lower() and err["details"]["resets_at"].endswith("Z")
                else:
                    assert err["type"] == "insufficient_quota" and "period quota exceeded" in err["message"], err
            samples[rid] = {"protocol": path, "status": status, "cost": cost}
            return reply

    def holds(table, count):
        rid = next(reversed(samples))
        assert re.fullmatch("[a-zA-Z0-9_-]+", rid)
        rows = sim.sql(f"SELECT scope FROM {table} WHERE request_id='{rid}' ORDER BY scope").splitlines()
        assert rows == (["org", "tenant", "user"] if count == 3 else []), (table, rid, rows)

    def usage(path, period):
        return next(u["used_credits"] for u in request(path, token)["usage"] if u["period"] == period)

    def expect_postings():
        wait_for("SELECT count(*) FROM usage_facts", len(samples))
        wait_for("SELECT count(*) FROM credit_ledger_with_current_month WHERE entry_type='consume'",
                 3 * sum(item["cost"] > 0 for item in samples.values()))
        facts = sim.sql("""SELECT f.request_id,f.status,coalesce(f.credits_charged,0),
                    coalesce(string_agg(l.pool,',' ORDER BY l.pool),''),
                    coalesce(-min(l.amount),0),coalesce(-max(l.amount),0)
              FROM usage_facts f JOIN stats_event_dedup d USING(event_id,occurred_at)
              LEFT JOIN credit_ledger_with_current_month l ON l.ref_id=f.request_id
              AND l.tenant_id=f.tenant_id AND l.entry_type='consume'
              GROUP BY f.request_id,f.status,f.credits_charged""").splitlines()
        assert len(facts) == len(samples)
        for fact in facts:
            rid, status, credits, pools, high, low = fact.split("|")
            cost = samples[rid]["cost"]
            assert status == ("success" if cost else "failure"), (rid, status)
            assert pools == ("granted,org_wallet,user_wallet" if cost else ""), fact
            assert int(credits) == int(high) == int(low) == cost, fact
        total = sum(item["cost"] for item in samples.values())
        assert list(map(int, sim.sql(balances).split("|"))) == [b - total for b in opening]

    chat = {"model": "sim3t-alpha", "messages": [{"role": "user", "content": "test"}], "max_tokens": 2}
    send("chat/completions", chat, 200, 25)
    # Positive control: unlimited wallets would never create a hold and could
    # make the following invalid-input cleanup checks pass vacuously.
    holds("wallet_credit_reservations", 3)
    expect_postings()
    for scope, path, period in rules:
        assert usage(path, period) == 25
        request(path, token, "PUT", {"period": period, "limit_credits": 25, "overage_policy": "block"})
        for endpoint, payload in [
            ("chat/completions", chat), ("messages", chat),
            ("responses", {"model": "sim3t-alpha", "input": "test", "max_output_tokens": 4}),
            ("audio/transcriptions", audio_form("json_measured")),
        ]:
            send(endpoint, payload, 402, 0)
        request(path + "?period=" + period, token, "DELETE")
        assert get_json(MODEL + "/test/stats")["calls"] == 1
        print("PASS", scope, period, "four 402s, no upstream calls")
    expect_postings()
    for _, path, period in rules:
        request(path, token, "PUT", {"period": period, "limit_credits": 26, "overage_policy": "block"})
    # A syntactically rejected upload must not occupy the last credit, even
    # before any asynchronous usage event or timeout can release the hold.
    malformed = b'--test\r\nContent-Disposition: form-data; name="model"\r\n\r\nsim3t-delta\r\n--test--\r\n'
    send("audio/transcriptions", malformed, 400, 0)
    holds("period_quota_reservations", 0)
    holds("wallet_credit_reservations", 0)
    send("audio/transcriptions", audio_form("json_minimum"), 200, 1)
    holds("period_quota_reservations", 3)
    holds("wallet_credit_reservations", 3)
    wait_for("SELECT sum(credits_charged) FROM usage_facts", 26)
    for _, path, period in rules:
        request(path, token, "PUT", {"period": period, "limit_credits": 100, "overage_policy": "block"})
    invalid = {**chat, "messages": [{"role": "system", "content": "no question"}]}
    reply = send("chat/completions", invalid, 400, 0)
    assert json.loads(reply)["error"]["code"] == "no_user_message"
    holds("period_quota_reservations", 0)
    holds("wallet_credit_reservations", 0)
    print("PASS three-level holds observed on valid requests, both invalid inputs released all holds")
    for case, status, cost in [
        ("json_error", 502, 0), ("json_malformed", 502, 0), ("stream_error", 200, 0),
        ("stream_unknown", 200, 0), ("stream_late_error", 200, 0),
        ("json_measured", 200, 9), ("json_billed", 200, 5), ("stream_billed", 200, 4),
    ]:
        body = send("audio/transcriptions", audio_form(case), status, cost)
        if case.startswith("stream"):
            assert b"data:" in body
        print("PASS", case, status, "expected credits", cost)
    expect_postings()
    for _, path, period in rules:
        assert usage(path, period) == 44, (path, period)
    assert get_json(MODEL + "/test/stats")["calls"] == 10
    check_metrics(5, 44, rejected_per_level=4)
    (OUT / "protocols.json").write_text(json.dumps(list(samples.values()), indent=2))
    print("PASS protocols: 24 real requests, 12 blocked, 7 uncharged errors, 5 charged, 44 credits per tier")


if __name__ == "__main__":
    main()
