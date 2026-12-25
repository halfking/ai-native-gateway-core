"""Measured cost can exceed an estimate. Check debt, blocking and recovery."""
import json
import re
import urllib.error
import urllib.request
from urllib.parse import urlsplit

import run_simulation as sim
import seed_fixtures as fx
from exercise import MODEL, OUT, TENANT, get_json, request, wait_for
from protocols import audio_form
from verify_reports import check_fixture


def main():
    check_fixture()
    if not __debug__ or not re.fullmatch("/llmgw_scope_qa_[0-9a-f]{12}_test", urlsplit(sim.DB_URL).path):
        raise RuntimeError("Requires a disposable sandbox.py database")
    tok = sim.login("admin")[0]
    uid, org = map(int, sim.sql("SELECT id,org_id FROM users WHERE username='sim3t-a1'").split("|"))
    subjects = (f"/api/admin/tenants/{TENANT}", f"/api/admin/orgs/{org}", f"/api/users/{uid}")
    balances = f"""SELECT
        (SELECT balance_credits FROM tenant_credit_wallets WHERE tenant_id='{TENANT}'),
        (SELECT balance_credits FROM org_credit_wallets WHERE org_id={org}),
        (SELECT balance_credits FROM user_credit_wallets WHERE user_id={uid})"""
    samples = []
    for path in subjects:
        request(path + "/wallet", tok, "PATCH", {"balance_credits": 1, "credit_policy": "block", "credit_limit_credits": 0})
        request(path + "/period-quotas", tok, "PUT", {"period": "daily", "overage_policy": "block", "limit_credits": 1})

    def transcribe(case, status, cost, closing, reason=None):
        headers = {"Authorization": "Bearer " + fx.KEYS["k-a1"][2], "Content-Type": "multipart/form-data; boundary=test"}
        req = urllib.request.Request(sim.GATEWAY + "/v1/audio/transcriptions", audio_form(case), headers)
        before = get_json(MODEL + "/test/stats")["calls"]
        try:
            response = urllib.request.urlopen(req, timeout=25)
        except urllib.error.HTTPError as exc:
            response = exc
        with response:
            rid = response.headers["X-Request-Id"]
            assert rid and re.fullmatch("[a-zA-Z0-9_-]+", rid)
            body = response.read()
            assert response.status == status, (status, response.status, body[:100])
            if status == 402:
                assert b"used=" not in body and b"balance=" not in body
                err = json.loads(body)["error"]
                assert err["code"] == "billing_insufficient_balance" and err["type"] == "insufficient_quota"
                assert err["message"].startswith(reason), (reason, err)
        assert get_json(MODEL + "/test/stats")["calls"] - before == int(status == 200)
        wait_for(f"SELECT credits_charged FROM usage_facts WHERE request_id='{rid}'", cost)
        wait_for(balances, "|".join([str(closing)] * 3))
        postings = sim.sql(f"""SELECT
            COALESCE(-sum(amount) FILTER (WHERE pool IN ('granted','purchased','subscription_quota')),0),
            COALESCE(-sum(amount) FILTER (WHERE pool='org_wallet'),0),
            COALESCE(-sum(amount) FILTER (WHERE pool='user_wallet'),0)
            FROM credit_ledger_with_current_month WHERE ref_id='{rid}' AND entry_type='consume'""")
        assert postings == "|".join([str(cost)] * 3), postings
        samples.append(dict(status=status, cost=cost, closing=closing, reason=reason))
        print("PASS", samples[-1])

    # ASR's final duration is known only after a successful transcription.
    transcribe("json_measured", 200, 9, -8)
    transcribe("json_minimum", 402, 0, -8, "Insufficient available credits")
    for i, path in enumerate(subjects):
        request(path + "/wallet", tok, "PATCH", {"topup_credits": 9, "idempotency_key": f"restore-metered-{i}"})
    transcribe("json_minimum", 402, 0, 1, "daily period quota exceeded (tenant)")
    for path in subjects:
        request(path + "/period-quotas", tok, "PUT", {"period": "daily", "overage_policy": "block", "limit_credits": 10})
    transcribe("json_minimum", 200, 1, 0)
    for path in subjects:
        usage = request(path + "/period-quotas", tok)["usage"]
        assert next(u["used_credits"] for u in usage if u["period"] == "daily") == 10
    (OUT / "metering.json").write_text(json.dumps(samples, indent=2))
    print("PASS metering: 4 requests, 2 blocked, actual cost 10, balance 0 at every level")


if __name__ == "__main__":
    main()
