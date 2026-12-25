"""Test the same already-warmed key before, during and after suspension."""
import json
import re
import urllib.error
import urllib.request
from urllib.parse import urlsplit

import run_simulation as sim
import seed_fixtures as fx
from exercise import MODEL, OUT, get_json, request, wait_for
from protocols import audio_form
from verify_reports import check_fixture


def main():
    check_fixture()
    if not __debug__ or not re.fullmatch("/llmgw_scope_qa_[0-9a-f]{12}_test", urlsplit(sim.DB_URL).path):
        raise RuntimeError("Requires a disposable sandbox.py database")
    token = sim.login("admin")[0]
    uid, org = map(int, sim.sql("SELECT id,org_id FROM users WHERE username='sim3t-a3'").split("|"))
    key = fx.KEYS["k-a3"][2]
    model = "sim3t-alpha"
    chat = {"model": model, "messages": [{"role": "user", "content": "check"}], "max_tokens": 2}
    probes = [("chat/completions", chat), ("messages", chat),
              ("responses", {"model": model, "input": "check", "max_output_tokens": 2}),
              ("audio/transcriptions", audio_form("json_measured"))]
    checks = []

    def send(path, body):
        multipart = isinstance(body, bytes)
        headers = {"Authorization": "Bearer " + key, "anthropic-version": "2023-06-01",
                   "Content-Type": "multipart/form-data; boundary=test" if multipart else "application/json"}
        req = urllib.request.Request(sim.GATEWAY + "/v1/" + path, body if multipart else json.dumps(body).encode(),
                                     headers=headers)
        try:
            response = urllib.request.urlopen(req, timeout=25)
        except urllib.error.HTTPError as exc:
            response = exc
        with response:
            response.read()
            rid = response.headers["X-Request-Id"]
            assert rid
            return response.status, rid

    def catalog(active):
        for path in ("/v1/models", "/v1beta/models"):
            code, data = sim.api("GET", path, key)
            assert code == 200 and (model in json.dumps(data)) == active, (path, code, active)

    catalog(True)
    assert send(*probes[0])[0] == 200
    for number, (subject, method, uri) in enumerate([
        ("user", "PUT", f"/api/users/{uid}"), ("org", "PATCH", f"/api/admin/orgs/{org}")
    ], 1):
        request(uri, token, method, {"enabled": False})
        before = get_json(MODEL + "/test/stats")["calls"]
        results = [send(*probe) for probe in probes]
        codes = [status for status, _ in results]
        assert codes == [403] * 4, (subject, codes)
        assert get_json(MODEL + "/test/stats")["calls"] == before
        catalog(False)
        request(uri, token, method, {"enabled": True})
        catalog(True)
        assert send(*probes[0])[0] == 200
        assert get_json(MODEL + "/test/stats")["calls"] == before + 1
        wait_for("SELECT count(*) FROM usage_facts", 1 + 5 * number)
        wait_for("SELECT count(*) FROM credit_ledger_with_current_month WHERE entry_type='consume'", 3 * (1 + number))
        rejected = set(sim.sql("SELECT request_id FROM usage_facts WHERE status='failure' AND credits_charged=0").splitlines())
        assert all(rid in rejected for _, rid in results)
        checks.append({"scope": subject, "denied": codes, "restored": 200})
        print("PASS same-key suspension and reactivation", checks[-1])
    assert sim.sql_int("SELECT sum(credits_charged) FROM usage_facts") == 75
    assert sim.sql_int("""SELECT count(*) FROM usage_facts f JOIN credit_ledger_with_current_month l
                    ON l.tenant_id=f.tenant_id AND l.ref_id=f.request_id AND l.entry_type='consume'
                    WHERE f.status='failure'""") == 0
    (OUT / "access.json").write_text(json.dumps(checks, indent=2))
    print("PASS access: 11 requests, 8 blocked before dispatch, 3 charged, 75 credits per level")


if __name__ == "__main__":
    main()
