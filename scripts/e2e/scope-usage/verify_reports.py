"""Compare local scoped JSON, exported Excel cells, terminal facts and postings."""
import io
import json
import math
import os
import sys
import urllib.parse
import urllib.request
from datetime import datetime, timedelta
from pathlib import Path
from zoneinfo import ZoneInfo

import openpyxl
from local_db import simulation_source

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "org-user-quota-simulation"))
import run_simulation as sim  # noqa: E402


def check_fixture():
    db = simulation_source(sim.DB_URL)
    gateway = urllib.parse.urlsplit(sim.GATEWAY)
    if (db.hostname != "127.0.0.1" or not db.path.endswith("_test")
            or gateway.hostname != "127.0.0.1" or gateway.scheme != "http"
            or gateway.path or gateway.query or gateway.fragment or gateway.username):
        raise RuntimeError("A loopback simulation gateway and a local *_test database are required")
    if sim.sql("SELECT current_database()") != db.path[1:]:
        raise RuntimeError("Unexpected fixture database")
    if sim.sql_int("SELECT count(*) FROM providers WHERE code='sim3t-mock' AND base_url LIKE 'http://127.0.0.1:%'") != 1:
        raise RuntimeError("Missing local model provider")


def same_cell(actual, expected):
    if expected is None or expected == "":
        return actual in (None, "")
    if isinstance(expected, (float, int)):
        if isinstance(expected, int) and abs(expected) > 999999999999999:
            return str(expected) == actual
        return isinstance(actual, (float, int)) and math.isclose(actual, expected, rel_tol=1e-12, abs_tol=1e-12)
    return actual == expected


def export_check(token, path, table, target):
    request = urllib.request.Request(sim.GATEWAY + path + "&format=xlsx&lang=en",
                                     headers={"Authorization": "Bearer " + token})
    with urllib.request.urlopen(request, timeout=35) as response:
        assert "spreadsheetml.sheet" in response.headers.get("Content-Type", "")
        payload = response.read()
    workbook = openpyxl.load_workbook(io.BytesIO(payload), read_only=True)
    try:
        assert workbook.sheetnames == ["Report", "Filters"]
        assert table["timezone"] in workbook["Filters"]["A1"].value or "members" in path
        rows = list(workbook["Report"].rows)
        assert len(rows) == len(table["rows"]) + 1, (target.name, "rows", len(rows))
        headers = [cell.value for cell in rows[0]]
        assert headers == [c.removeprefix("resource:") for c in table["columns"]], (target.name, headers)
        checked = 0
        for n, (row, data) in enumerate(zip(rows[1:], table["rows"]), 2):
            assert len(row) == len(data)
            for column, cell, expected in zip(headers, row, data):
                if cell.data_type == "f" or not same_cell(cell.value, expected):
                    raise AssertionError((target.name, n, column, cell.value, expected))
                checked += 1
        target.write_bytes(payload)
        return checked
    finally:
        workbook.close()


def verify():
    check_fixture()
    if not __debug__:
        raise RuntimeError("Run without -O so assertions cannot be disabled")
    out = Path(os.environ["SCOPE_EVIDENCE"])
    out.mkdir(parents=True, exist_ok=True)
    token = sim.login("admin")[0]
    user = sim.sql_int("SELECT id FROM users WHERE username='sim3t-a3'")
    org = sim.sql_int("SELECT org_id FROM users WHERE username='sim3t-a3'")
    assert user > 0 and org > 0
    today = datetime.now(ZoneInfo("Asia/Shanghai")).date()
    window = {"start": str(today - timedelta(days=6)), "end": str(today)}
    stats = {}
    # Compare against independently expected facts, not just the same API in
    # two formats. The clean suite has one account and no historical postings.
    expected = set(sim.sql("SELECT request_id FROM usage_facts WHERE tenant_id='sim3t-tenant-a'").splitlines())
    assert len(expected) == 15, len(expected)
    for level, identity in (("tenant", sim.TENANT_A), ("org", org), ("user", user), ("all", None)):
        params = {"scope": level, **window}
        if identity:
            params[level + "_id"] = str(identity)
        tables = {}
        kinds = ["models", "mcp", "calls"]
        if level != "all":
            kinds += ["sessions", "requests", "reconcile", "ledger"]
            if level != "user":
                kinds.append("members")
        for kind in kinds:
            for metric in (["requests", "tokens", "credits"] if kind == "models" else ["requests"]):
                q = urllib.parse.urlencode({**params, "table": kind, "metric": metric})
                path = "/api/admin/billing/scope-report?" + q
                status, table = sim.api("GET", path, token)
                assert status == 200, (q, status)
                assert table["rows"], (level, kind, "empty fixtures")
                assert table["timezone"] == "Asia/Shanghai"
                name = kind if metric == "requests" else kind + "-" + metric
                tables[name] = [dict(zip(table["columns"], row)) for row in table["rows"]]
                file = out / f"{level}-{name}.xlsx"
                checked = export_check(token, path, table, file)
                stats[file.name] = {"cells": checked, "rows": len(table["rows"])}
        for name, key in [("models", "requests"), ("models-tokens", "tokens"),
                          ("models-credits", "credits"), ("mcp", "requests")]:
            for row in tables[name]:
                assert sum(v for k, v in row.items() if k.startswith("resource:")) == row[key]
                assert row["success"] + row["failures"] + row["denied"] == row["requests"]
        assert sum(r["requests"] for r in tables["mcp"]) == len(tables["calls"])
        for detail in tables["mcp"]:
            for column, count in detail.items():
                if column.startswith("resource:"):
                    assert count == sum(c["service"] == column[9:] and c["user_id"] == detail["user_id"]
                                        and c["tenant"] == detail["tenant"] and c["username"] == detail["username"]
                                        for c in tables["calls"])
        assert len(tables["models"]) == len(tables["mcp"]) == 1
        for report, counts in (("models", (15, 8, 7, 0)), ("mcp", (8, 3, 4, 1))):
            row = tables[report][0]
            assert tuple(row[k] for k in ("requests", "success", "denied", "failures")) == counts, (level, row)
        if level == "all":
            continue
        requests = tables["requests"]
        assert len(requests) == len(expected) and {r["request_id"] for r in requests} == expected, level
        assert all(str(r["org_id"]) == str(org) and r["user_id"] == user and r["session_id"] for r in requests)
        assert all(r["difference"] == 0 for r in requests), level
        assert sum(r["debited"] for r in requests) == 230
        group = max(tables["sessions"], key=lambda r: r["requests"])
        assert group["requests"] >= 4, (level, "session reuse", group)
        session = group["session_id"]
        drill = urllib.parse.urlencode({**params, "table": "requests", "session": session})
        status, rows = sim.api("GET", "/api/admin/billing/scope-report?" + drill, token)
        assert status == 200 and len(rows["rows"]) == group["requests"]
        assert {r[rows["columns"].index("request_id")] for r in rows["rows"]} == {
            r["request_id"] for r in requests if r["session_id"] == session}
        for kind in ("sessions", "models", "reconcile"):
            assert sum(r["requests"] for r in tables[kind]) == len(requests)
            assert sum(r["credits"] for r in tables[kind]) == sum(r["credits"] for r in requests)
        for row in tables["reconcile"]:
            assert row["difference"] == 0, (level, row)
            assert row["opening"] + row["topups"] + row["adjustments"] - row["wallet"] == row["closing"]
            assert row["credits"] - row["subscription"] - row["wallet"] == row["difference"]
        assert sum(r["debited"] for r in tables["reconcile"]) == -sum(
            r["amount"] for r in tables["ledger"] if r["entry_type"] == "consume")
        if level == "user":
            for row in tables["models"]:
                for col, count in row.items():
                    if col.startswith("resource:"):
                        assert count == sum(r["model"] == col[9:] for r in requests)
            for row in requests:
                if row["status"] != "success":
                    assert row["credits"] == row["debited"] == 0
        print(level, "requests", len(requests), "billed", sum(r["credits"] for r in requests),
              "debited", sum(r["debited"] for r in tables["reconcile"]))
    (out / "verification.json").write_text(json.dumps(stats, indent=2) + "\n")
    print(len(stats), "Excel files,", sum(v["cells"] for v in stats.values()), "data cells checked")


if __name__ == "__main__":
    verify()
