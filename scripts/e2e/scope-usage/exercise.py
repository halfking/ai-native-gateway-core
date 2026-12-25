"""Maestro drives real controls. The independent client checks HTTP, PG and mock counts."""
import json
import os
import re
import subprocess
import time
import urllib.request
from pathlib import Path
from urllib.parse import urlsplit

import run_simulation as sim
import seed_fixtures as fx
from verify_reports import check_fixture

HERE = Path(__file__).resolve().parent
OUT = Path(os.environ["SCOPE_EVIDENCE"])
MODEL = "http://127.0.0.1:" + str(int(os.environ["SIM_MOCK_PORT"]))
TOOLS = "http://127.0.0.1:" + str(int(os.environ["SIM_TOOLS_PORT"]))
TENANT = sim.TENANT_A
KEY = fx.KEYS["k-a3"][2]


def get_json(url):
    with urllib.request.urlopen(url, timeout=3) as response:
        return json.load(response)


def wait_for(query, expected):
    for _ in range(140):
        got = sim.sql(query)
        if got == str(expected):
            return
        time.sleep(.15)
    raise AssertionError((query, got, expected))


def check_metrics(charged, credits, rejected_per_level=None, gateways=None):
    """Compare actual Prometheus counters with independent client expectations."""
    totals = {"success": 0, "degraded": 0, "failure": 0}
    tiers = ("tenant", "org", "user")
    debits = dict.fromkeys(tiers, 0)
    blocked = dict.fromkeys(tiers, 0)
    for base in gateways or [sim.GATEWAY]:
        assert re.fullmatch(r"http://127\.0\.0\.1:\d+", base)
        req = urllib.request.Request(base + "/metrics", headers={"Authorization": "Bearer sim3t-admin-token"})
        with urllib.request.urlopen(req, timeout=30) as res:
            for line in res:
                if not line.startswith((b"maas_three_tier_deduction", b"maas_precheck_decisions_total{")):
                    continue
                key, _, sample = line.decode().partition("{")
                labels, value = sample.split("}", 1)
                labels = dict(re.findall(r'(\w+)="([^"]*)"', labels))
                amount = float(value.split()[0])
                assert amount.is_integer(), key
                if key == "maas_precheck_decisions_total" and labels.get("decision") == "reject":
                    blocked[labels["scope"]] += int(amount)
                elif labels.get("tenant_id") == TENANT:
                    if key == "maas_three_tier_deduction_credits_total":
                        debits[labels["tier"]] += int(amount)
                    elif key == "maas_three_tier_deduction_total" and labels["result"] in totals:
                        totals[labels["result"]] += int(amount)
    observed = {"transactions": totals, "credits": debits, "rejections": blocked}
    (OUT / "metrics.json").write_text(json.dumps(observed, indent=2))
    assert totals == {"success": charged, "degraded": 0, "failure": 0}, totals
    assert debits == dict.fromkeys(tiers, credits), debits
    if rejected_per_level is not None:
        assert blocked == dict.fromkeys(tiers, rejected_per_level), blocked
    print("PASS metrics", observed)


def request(path, token, method="GET", body=None, status=(200,)):
    code, result = sim.api(method, path, token, body)
    if code not in status:
        raise AssertionError((method, path, code, str(result)[:240]))
    return result


def rpc(method, tool="", fail=False):
    params = {"name": tool, "arguments": {"fail": fail}} if tool else {}
    return sim.api("POST", "/mcp", KEY, {"jsonrpc": "2.0", "id": 3, "method": method, "params": params})


def maestro(admin, org, user, key=KEY, flow="verify"):
    fields = dict(BASE_URL=os.environ["SCOPE_UI"], GATEWAY=sim.GATEWAY, MODEL_URL=MODEL, TOOLS_URL=TOOLS,
                  SIM_KEY=key, ADMIN_USER=admin, ADMIN_PASSWORD=sim.PASSWORD, ADMIN_DISPLAY_NAME=admin,
                  ORG_ID=str(org), USER_ID=str(user), TENANT_ID=TENANT)
    assert re.fullmatch(r"http://127\.0\.0\.1:\d+", fields["BASE_URL"])
    cmd = ["maestro", "test", "--headless", "--no-ansi", "--screen-size", "1440x1400",
           "--test-output-dir", OUT / "maestro", "--debug-output", OUT / "maestro"]
    for key, value in fields.items():
        cmd.extend(["-e", key + "=" + value])
    proc = subprocess.run([*cmd, HERE / "maestro" / (flow + ".yaml")],
                          env={**os.environ, "MAESTRO_CLI_NO_ANALYTICS": "1",
                               "MAESTRO_CLI_ANALYSIS_NOTIFICATION_DISABLED": "true"}, timeout=720)
    if proc.returncode:
        raise RuntimeError("Maestro failed. Inspect the step log and hierarchy.")


def verify_ui(org, user):
    # One 25-credit debit, three recoveries of 25 and one gamma charge of 40.
    wait_for("SELECT count(*) FROM usage_facts WHERE tenant_id='sim3t-tenant-a'", 9)
    assert get_json(MODEL + "/test/stats")["calls"] == 5
    assert get_json(TOOLS)["calls"]["/catalog/mcp"] == 3
    for source, condition, expected in (
        ("tenant", "tenant_id='sim3t-tenant-a'", 4960),
        ("org", f"org_id={org}", 1440),
        ("user", f"user_id={user}", 510),
    ):
        wait_for(f"SELECT balance_credits FROM {source}_credit_wallets WHERE {condition}", expected)
    wait_for("""SELECT count(*) FROM (
        SELECT ref_id FROM credit_ledger_with_current_month WHERE tenant_id='sim3t-tenant-a'
        AND entry_type='consume' GROUP BY ref_id
        HAVING count(*)=3 AND count(DISTINCT pool)=3 AND min(amount)=max(amount)) posted""", 5)
    wait_for("SELECT count(*) FROM credit_ledger_with_current_month WHERE entry_type='topup'", 3)
    wait_for("SELECT count(*) FROM period_quota_policies", 0)
    wait_for("SELECT count(*) FROM mcp_scope_blocks", 0)
    wait_for("SELECT count(*) FROM mcp_call_facts WHERE outcome='denied'", 4)
    print("PASS Maestro: 5 dispatched, 4 refused, 140 credits per level, balances 4960/1440/510")


def verify_policies(token, org, user):
    # Reuse a real session for the six requests so grouping and drilldown
    # cannot pass if the report silently treats each request as a session.
    session = sim.sql("""SELECT a.gw_session_id FROM request_context_attrs a JOIN usage_facts f
          ON f.request_id=a.request_id AND f.tenant_id=a.tenant_id
         WHERE f.status='success' AND a.gw_session_id LIKE 'gw_%' ORDER BY f.occurred_at LIMIT 1""")
    assert session.startswith("gw_"), "Missing session on the first successful chat"

    def chat():
        return sim.api("POST", "/v1/chat/completions", KEY,
                       {"model": model, "messages": [{"role": "user", "content": "continue"}]},
                       {"X-Gw-Session-Id": session})[0]

    for target in [f"/api/admin/tenants/{TENANT}", f"/api/admin/orgs/{org}", f"/api/users/{user}"]:
        path = target + "/model-policies"
        model = "sim3t-delta"
        request(path, token, "POST", {"canonical_name": model, "mode": "deny", "reason": "fixture"},
                status=(200, 201))
        rows = request(path, token)["policies"]
        rule = next(p for p in rows if p["canonical_name"] == model)
        before = get_json(MODEL + "/test/stats")["calls"]
        for endpoint in ("/v1/models", "/v1beta/models"):
            listed = json.dumps(request(endpoint, KEY))
            assert model not in listed and "sim3t-alpha" in listed, (endpoint, target)
        assert chat() == 403
        assert get_json(MODEL + "/test/stats")["calls"] == before
        request(path + "/" + str(rule["id"]), token, "DELETE")
        assert model in json.dumps(request("/v1/models", KEY))
        assert chat() == 200
    print("PASS model lists, refusal before dispatch and recovery on all three levels")


def main():
    check_fixture()
    if not __debug__ or not re.fullmatch("/llmgw_scope_qa_[0-9a-f]{12}_test", urlsplit(sim.DB_URL).path):
        raise RuntimeError("Requires a disposable sandbox.py database")
    assert sim.sql_int("SELECT count(*) FROM usage_facts") == 0
    assert sim.sql_int("SELECT count(*) FROM credit_ledger_with_current_month") == 0
    assert get_json(MODEL + "/test/stats") == {"mock": "sim3t", "calls": 0}
    assert get_json(TOOLS) == {"mock": "scope-tools", "calls": {}}
    token = sim.login("admin")[0]
    org = sim.sql_int("SELECT org_id FROM users WHERE username='sim3t-a3'")
    user = sim.sql_int("SELECT id FROM users WHERE username='sim3t-a3'")
    key_id = sim.sql_int("SELECT id FROM api_keys WHERE owner_user='sim3t-a3'")
    assert min(org, user, key_id) > 0
    for service in ["catalog", "ticket"]:
        request("/api/admin/mcp/adapters", token, "POST",
                {"name": service, "endpoint": TOOLS + "/" + service, "enabled": True,
                 "tenant_id": TENANT, "capability": "code"}, (200, 201))
    path = f"/api/admin/billing/mcp-access?scope=user&user_id={user}"
    assert rpc("tools/list")[0] == 401
    request(path, token, "PUT", {"key_id": key_id, "mode": "read"})
    assert "catalog__lookup" in json.dumps(rpc("tools/list")[1])
    assert rpc("tools/call", "catalog__lookup")[0] == 403
    assert get_json(TOOLS)["calls"] == {}
    request(path, token, "PUT", {"key_id": key_id, "mode": "execute"})
    maestro("admin", org, user)
    verify_ui(org, user)
    verify_policies(token, org, user)
    code, failed = rpc("tools/call", "ticket__lookup", fail=True)
    assert code == 200 and failed["result"]["isError"]
    wait_for("SELECT count(*) FROM mcp_call_facts WHERE outcome='error' AND service='ticket'", 1)
    wait_for("SELECT count(*) FROM usage_facts WHERE tenant_id='sim3t-tenant-a'", 15)
    wait_for("SELECT count(*) FROM credit_ledger_with_current_month WHERE pool='user_wallet' AND entry_type='consume'", 8)

    assert get_json(MODEL + "/test/stats")["calls"] == 8
    assert get_json(TOOLS)["calls"] == {"/catalog/mcp": 3, "/ticket/mcp": 1}
    check_metrics(8, 230, rejected_per_level=1)
    wait_for("""SELECT count(*) FROM request_metrics m JOIN usage_facts f
                ON m.source_fact_id=f.fact_id AND m.occurred_at=f.occurred_at
                AND m.tenant_id=f.tenant_id AND m.fact_request_id=f.request_id
                WHERE nullif(m.session_id,'') IS NOT NULL AND nullif(m.org_id,'') IS NOT NULL""", 15)


if __name__ == "__main__":
    main()
