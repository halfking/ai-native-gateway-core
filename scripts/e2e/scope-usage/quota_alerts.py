"""Exercise the monthly budget gate through chat, billing and a loopback webhook."""
import json
import os
import queue
import re
import threading
import time
import urllib.request
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import urlsplit

import run_simulation as sim
import seed_fixtures as fixtures
from exercise import MODEL, OUT, get_json, wait_for
from verify_reports import check_fixture


class Receiver(BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path != "/alerts":
            self.send_error(404)
            return
        event = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.events.put(event)
        self.send_response(200)
        self.end_headers()


def counters():
    req = urllib.request.Request(sim.GATEWAY + "/metrics",
                                 headers={"Authorization": "Bearer sim3t-admin-token"})
    with urllib.request.urlopen(req, timeout=5) as response:
        metrics = response.read().decode()
    counts = {"ok": 0, "dedupe": 0, "error": 0, "other_suppressed": 0}
    for line in metrics.splitlines():
        if line.startswith('llmgw_alert_router_dispatched_total{channel="webhook",'):
            counts["ok" if 'status="ok"' in line else "error"] += int(float(line.split()[1]))
        elif line.startswith("llmgw_alert_router_suppressed_total{"):
            counts["dedupe" if 'reason="dedupe"' in line else "other_suppressed"] += int(float(line.split()[1]))
    return counts


def exercise(events):
    cases = [
        ("unset", "k-a1", 0, None, 0, "warn", 200, "silent"),
        ("zero-budget", "k-a1", 25, 0, .8, "hard", 200, "silent"),
        ("disabled", "k-a1", 50, 50, 0, "warn", 200, "silent"),
        ("below", "k-a1", 75, 125, .8, "hard", 200, "silent"),
        ("exact-threshold", "k-a1", 100, 125, .8, "hard", 200, "send"),
        ("hard-at-limit", "k-a1", 125, 125, .8, "hard", 429, "dedupe"),
        ("raised-budget", "k-a1", 125, 250, .8, "hard", 200, "silent"),
        ("other-tenant", "k-b1", 0, 20, .8, "warn", 200, "silent"),
        ("warn-over", "k-b1", 25, 20, .8, "warn", 200, "send"),
        ("warn-repeat", "k-b1", 50, 20, .8, "warn", 200, "dedupe"),
        ("before-full", "k-c1", 0, 25, 1, "hard", 200, "silent"),
        ("full-and-blocked", "k-c1", 25, 25, 1, "hard", 429, "send"),
    ]
    results = [dict(case=case, tenant=fixtures.KEYS[key][0], spent=spent, budget=budget,
                    threshold=threshold, mode=mode, expected_http=status, expected_action=action,
                    result="NOT_RUN") for case, key, spent, budget, threshold, mode, status, action in cases]
    assert sim.sql("SELECT cents_per_credit=1 FROM maas_settings WHERE id=1") == "t"

    def probe(record, case, key, spent, budget, threshold, mode, status, action):
        tenant, _, raw = fixtures.KEYS[key]
        usage = f"""SELECT COALESCE(sum(credits),0) FROM maas_credit_consumption_buckets
                    WHERE tenant_id='{tenant}' AND bucket_start >= date_trunc('month', now(), 'UTC')"""
        wait_for(usage, spent)
        if budget is not None:
            sim.sql(f"""INSERT INTO tenant_budgets
                (tenant_id,monthly_budget_cents,quota_alert_threshold,enforcement_mode)
                VALUES ('{tenant}',{budget},{threshold},'{mode}')
                ON CONFLICT(tenant_id) DO UPDATE SET monthly_budget_cents=excluded.monthly_budget_cents,
                quota_alert_threshold=excluded.quota_alert_threshold,enforcement_mode=excluded.enforcement_mode""")
        else:
            assert sim.sql(f"SELECT count(*) FROM tenant_budgets WHERE tenant_id='{tenant}'") == "0"
        before = counters()
        calls = get_json(MODEL + "/test/stats")["calls"]
        actual, body = sim.chat(raw)
        delta = get_json(MODEL + "/test/stats")["calls"] - calls
        record.update(actual_http=actual, upstream_calls=delta, counters_before=before)
        assert actual == status, (case, actual, str(body)[:200])
        assert delta == int(status == 200), (case, delta)
        if status == 429:
            record["error_code"] = body["error"]["code"]
            assert body["error"]["code"] == "tenant_budget_exceeded", (case, body)
        closing = spent + 25 * delta
        wait_for(usage, closing)
        event = None
        if action == "send":
            try:
                event = events.get(timeout=5)
            except queue.Empty:
                raise AssertionError(f"{case}: no webhook received within 5s") from None
            assert event["key"] == "tenant_quota_threshold:" + tenant, (case, event)
            assert event["severity"] == "warning" and event["source"] == "tenant_budget_gate", event
            assert event["labels"] == {"tenant_id": tenant, "threshold": f"{threshold:.0%}",
                                       "enforcement_mode": mode}, event
            assert event["message"] == f"tenant={tenant} spent={spent}/{budget} cents threshold={threshold:.2%} mode={mode}", event
        expected = before.copy()
        expected["ok"] += int(action == "send")
        expected["dedupe"] += int(action == "dedupe")
        deadline = time.monotonic() + 5
        while counters() != expected and time.monotonic() < deadline:
            time.sleep(.1)
        try:
            unexpected = events.get(timeout=.5)
        except queue.Empty:
            pass
        else:
            raise AssertionError((case, unexpected))
        after = counters()
        record.update(closing=int(sim.sql(usage)), webhook=event, counters_after=after)
        assert record["closing"] == closing, record
        assert get_json(MODEL + "/test/stats")["calls"] == calls + delta, record
        assert after == expected, (case, before, after, expected)
        print("PASS", case, actual, delta, closing, action, after)

    for record, inputs in zip(results, cases):
        try:
            probe(record, *inputs)
            record["result"] = "PASS"
        except Exception as exc:
            record.update(result="FAIL", reason=str(exc))
            raise
        finally:
            (OUT / "quota-alerts.json").write_text(json.dumps(results, indent=2))


if __name__ == "__main__":
    if not __debug__ or not re.fullmatch("/llmgw_scope_qa_[0-9a-f]{12}_test", urlsplit(sim.DB_URL).path):
        raise RuntimeError("Requires a disposable sandbox.py database and enabled assertions")
    check_fixture()
    with HTTPServer(("127.0.0.1", int(os.environ["SIM_ALERT_PORT"])), Receiver) as server:
        server.events = queue.Queue()
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()
        try:
            exercise(server.events)
        finally:
            server.shutdown()
            worker.join()
