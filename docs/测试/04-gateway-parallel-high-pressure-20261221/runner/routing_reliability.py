#!/usr/bin/env python3
"""Routing reliability live scenarios (sticky memory / failover / switch-back).

Implements the R-LIVE matrix in ``01-test-cases/R-routing-reliability.md``:

  warmup (healthy, fixed sessions) -> pick a pinned credential/port -> inject a
  per-port mock fault -> verify clients stay successful via sibling nodes ->
  restore the port to healthy -> poll until pinned sessions switch back to the
  original node.

Evidence per phase:
  * agent ``requests.jsonl`` / ``summary.json`` copied from 192.168.31.32
  * mock per-port counters delta (ports 19080-19091 are 1:1 with credentials)
  * read-only 211 query on ``routing_decision_log_hot`` joined by
    ``server_request_id`` (32-hex without dashes -> uuid) for chosen credential

Writes only ``05-reports/routing-reliability/<run_id>/`` (new directory; never
touches full-campaign reports or shared runner code).  Mock profiles are
restored to healthy in ``finally``.  Requires ``GWLOAD_TARGET=existing211``
and ``GWLOAD_ENV_APPROVED=1``; ``model=auto`` live is refused by design.
"""
from __future__ import annotations

import argparse
import copy
import datetime as dt
import json
import math
import os
import re
import sys
import time
import uuid
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))
sys.dont_write_bytecode = True
import campaign_lib as lib  # noqa: E402
import campaign_ctl as ctl  # noqa: E402
import mock_pool  # noqa: E402

RUNNER_DIR = Path(__file__).resolve().parent
REPORTS_ROOT = ctl.CAMPAIGN_DIR / "05-reports" / "routing-reliability"
AGENT_LOCAL = RUNNER_DIR / "routing_reliability_agent.py"
AGENT_REMOTE = f"{ctl.REMOTE_RUNNER_DIR}/routing_reliability_agent.py"
DEFAULT_MODEL = lib.MODEL_ALIASES["standard"]

HEALTHY_PROFILE: dict[str, Any] = {
    "mode": "healthy",
    "latency_distribution": "uniform",
    "latency_min_ms": 20,
    "latency_max_ms": 120,
    "concurrency_limit": 0,
    "rpm_limit": 0,
    "token_quota_total": 0,
    "token_quota_window_seconds": 0,
    "token_quota_exhausted_mode": "periodic",
    "concurrency_overflow": "reject",
    # set_profile is a partial update, so healthy reset must explicitly
    # restore the 2026-12-28 mock fields; otherwise R-10's
    # server_error_rate=1.0 leaks into R-11/R-12 server_error faults.
    "server_error_rate": 0.5,
    "slow_latency_min_ms": 5000,
    "slow_latency_max_ms": 30000,
}

EXPECTED_CRED_BY_PORT = {
    19080: 99563,
    19081: 99564,
    19082: 99565,
    19083: 99566,
    19084: 99567,
    19085: 99568,
    19086: 99569,
    19087: 99570,
    19088: 99571,
    19089: 99572,
    19090: 99573,
    19091: 99574,
}


# ---------------------------------------------------------------------------
# Pure helpers (offline unit-testable)
# ---------------------------------------------------------------------------


def normalize_request_id(raw: str) -> str:
    """Normalize gateway X-Request-Id (32 hex) / uuid into 32 lowercase hex."""
    return re.sub(r"[^0-9a-f]", "", str(raw or "").lower())


def parse_db_rows(out: str) -> dict[str, dict[str, Any]]:
    """Parse psql -t -A rows: hexid|cred|t/f|error_class|failure_detail_code."""
    rows: dict[str, dict[str, Any]] = {}
    for line in (out or "").splitlines():
        line = line.strip()
        if not line:
            continue
        parts = line.split("|", 4)
        if len(parts) < 3:
            continue
        key = normalize_request_id(parts[0])
        if not key:
            continue
        try:
            cred = int(parts[1])
        except ValueError:
            continue
        rows[key] = {
            "chosen_credential_id": cred,
            "success": parts[2].strip().lower() in ("t", "true"),
            "error_class": parts[3].strip() if len(parts) > 3 else "",
            "failure_detail_code": parts[4].strip() if len(parts) > 4 else "",
        }
    return rows


def summarize_records(records: list[dict[str, Any]]) -> dict[str, Any]:
    total = len(records)
    ok = sum(1 for r in records if r.get("ok"))
    errors: dict[str, int] = {}
    latencies = [float(r.get("latency_ms", 0.0)) for r in records]
    for r in records:
        if not r.get("ok"):
            cls = str(r.get("error_class", "unknown") or "unknown")
            errors[cls] = errors.get(cls, 0) + 1
    return {
        "total": total,
        "ok": ok,
        "failed": total - ok,
        "ok_rate": round(ok / total, 4) if total else 0.0,
        "error_classes": errors,
        "p95_ms": round(lib.percentile(latencies, 95), 1) if latencies else 0.0,
        "max_ms": round(max(latencies), 1) if latencies else 0.0,
    }


def session_trajectories(
    records: list[dict[str, Any]],
    decisions: dict[str, dict[str, Any]],
) -> dict[str, list[dict[str, Any]]]:
    """Map session_hash -> ordered chosen-credential rows for ok requests."""
    by_session: dict[str, list[tuple[int, dict[str, Any]]]] = {}
    for r in records:
        if not r.get("ok"):
            continue
        key = normalize_request_id(r.get("server_request_id", ""))
        row = decisions.get(key)
        if row is None:
            continue
        seq = int(r.get("seq", 0) or 0)
        sess = str(r.get("session_hash", ""))
        by_session.setdefault(sess, []).append(
            (seq, {"chosen_credential_id": row["chosen_credential_id"]})
        )
    out: dict[str, list[dict[str, Any]]] = {}
    for sess, items in by_session.items():
        items.sort(key=lambda pair: pair[0])
        out[sess] = [row for _seq, row in items]
    return out


def analyze_warmup(
    records: list[dict[str, Any]],
    decisions: dict[str, dict[str, Any]],
) -> dict[str, Any]:
    """Derive per-session pinned credential and sticky stability from warmup."""
    ok_total = sum(1 for r in records if r.get("ok"))
    trajectories = session_trajectories(records, decisions)
    matched_ok = sum(len(v) for v in trajectories.values())
    pinned: dict[str, int] = {}
    stable_sessions = 0
    multi_sessions = 0
    for sess, rows in trajectories.items():
        creds = [row["chosen_credential_id"] for row in rows]
        counts: dict[int, int] = {}
        for c in creds:
            counts[c] = counts.get(c, 0) + 1
        pinned[sess] = max(counts.items(), key=lambda kv: (kv[1], -kv[0]))[0]
        if len(creds) >= 2:
            multi_sessions += 1
            if len(counts) == 1:
                stable_sessions += 1
    cred_sessions: dict[int, list[str]] = {}
    for sess, cred in pinned.items():
        cred_sessions.setdefault(cred, []).append(sess)
    return {
        "ok_total": ok_total,
        "matched_ok": matched_ok,
        "db_coverage": round(matched_ok / ok_total, 4) if ok_total else 0.0,
        "pinned": pinned,
        "cred_sessions": cred_sessions,
        "multi_sessions": multi_sessions,
        "stable_sessions": stable_sessions,
        "sticky_stable_rate": (
            round(stable_sessions / multi_sessions, 4) if multi_sessions else 0.0
        ),
    }


def select_target_cred(
    cred_sessions: dict[int, list[str]],
    exclude: set[int] | None = None,
) -> int | None:
    """Pick the pinned credential to fault: most sessions, then smallest id.

    ``exclude`` rotates targets across scenarios in one run. Without it every
    fault scenario picked the same credential (v9 run 20261225T124657-61001:
    R-02..R-11 all targeted 99566/19083), so only one credential/node was ever
    exercised. Falls back to the full set once every candidate was used.
    """
    if not cred_sessions:
        return None
    excluded = exclude or set()
    candidates = {
        cred: sessions
        for cred, sessions in cred_sessions.items()
        if cred not in excluded
    }
    if not candidates:
        candidates = cred_sessions
    return sorted(
        candidates.items(), key=lambda kv: (-len(kv[1]), kv[0])
    )[0][0]


def session_prefix_for_scenario(scenario_id: str) -> str:
    """Deterministic per-scenario session namespace for the load agent.

    All scenarios share one ``--run-seed``; with the agent's default prefix
    (``rr``) identical session IDs recur across scenarios and carry sticky
    credential bindings from a previous scenario into the next warmup. Prefix
    per scenario keeps warmup/fault/recovery on the same sessions while
    isolating scenarios from each other.
    """
    safe = re.sub(r"[^A-Za-z0-9_-]", "-", str(scenario_id or "")).strip("-")
    return f"rr-{safe or 'scenario'}"


def count_failover_requests(
    records: list[dict[str, Any]],
    decisions: dict[str, dict[str, Any]],
    affected_sessions: list[str],
    pinned: dict[str, int],
    port_by_cred: dict[int, int],
    fault_ports: list[int],
) -> int:
    """Count ok requests from affected sessions served by a non-fault credential.

    ``sibling_nodes_serving > 0`` is nearly always true because unaffected
    sessions keep driving the other ports. This counts actual failover for the
    affected sessions (ok response + decision row on a credential whose mock
    port is not faulted and differs from the session's pinned credential).
    """
    affected = set(affected_sessions)
    fault_creds = {
        cred for cred, port in port_by_cred.items() if port in set(fault_ports)
    }
    if not affected or not fault_creds:
        return 0
    count = 0
    for r in records:
        if not r.get("ok"):
            continue
        sess = str(r.get("session_hash", ""))
        if sess not in affected:
            continue
        row = decisions.get(normalize_request_id(r.get("server_request_id", "")))
        if row is None:
            continue
        cred = row["chosen_credential_id"]
        if cred in fault_creds:
            continue
        if pinned.get(sess) == cred:
            continue
        count += 1
    return count


def affected_sessions_for_ports(
    cred_sessions: dict[int, list[str]],
    port_by_cred: dict[int, int],
    fault_ports: list[int],
) -> list[str]:
    """Sessions pinned to any credential serving one of the fault ports.

    port_by_cred is credential_id -> mock port (fetch_credential_map), so the
    lookup must invert it. Looking up by port returns None for every port and
    silently yields an empty affected set (R-12 run 20261225T005313-15463).
    """
    wanted_ports = set(fault_ports)
    fault_creds = {
        cred for cred, port in port_by_cred.items() if port in wanted_ports
    }
    return [
        sess
        for cred, sessions in cred_sessions.items()
        if cred in fault_creds
        for sess in sessions
    ]


def check(name: str, status: str, detail: str) -> dict[str, Any]:
    return {"name": name, "status": status, "detail": detail}


def judge_common(
    stats: dict[str, Any],
    *,
    min_ok_rate: float,
    allow_error_classes: list[str],
    max_latency_ms: float | None = None,
    max_ok_rate: float | None = None,
) -> list[dict[str, Any]]:
    checks: list[dict[str, Any]] = []
    if stats["total"] == 0:
        checks.append(check("requests_present", "FAIL", "no requests recorded"))
        return checks
    ok_ok = stats["ok_rate"] >= min_ok_rate
    checks.append(
        check(
            "ok_rate",
            "PASS" if ok_ok else "FAIL",
            f"ok={stats['ok']}/{stats['total']} rate={stats['ok_rate']} min={min_ok_rate}",
        )
    )
    if max_ok_rate is not None:
        ceiling_ok = stats["ok_rate"] <= max_ok_rate
        checks.append(
            check(
                "ok_rate_ceiling",
                "PASS" if ceiling_ok else "FAIL",
                f"ok={stats['ok']}/{stats['total']} rate={stats['ok_rate']} max={max_ok_rate}",
            )
        )
    allowed = set(allow_error_classes)
    unexplained = {
        cls: n for cls, n in stats["error_classes"].items() if cls not in allowed
    }
    checks.append(
        check(
            "unexplained_errors",
            "PASS" if not unexplained else "FAIL",
            f"errors={stats['error_classes']} allowed={sorted(allowed)} unexplained={unexplained}",
        )
    )
    if max_latency_ms is not None:
        bound_ok = stats["max_ms"] <= max_latency_ms
        checks.append(
            check(
                "bounded_latency",
                "PASS" if bound_ok else "FAIL",
                f"max_ms={stats['max_ms']} bound={max_latency_ms}",
            )
        )
    return checks


def judge_warmup(
    stats: dict[str, Any],
    warm: dict[str, Any],
    *,
    min_ok_rate: float,
) -> list[dict[str, Any]]:
    checks = judge_common(stats, min_ok_rate=min_ok_rate, allow_error_classes=[])
    if warm["matched_ok"] == 0:
        checks.append(check("sticky_baseline", "UNKNOWN", "no routing_decision_log_hot matches"))
        return checks
    coverage_ok = warm["db_coverage"] >= 0.8
    if not coverage_ok:
        checks.append(
            check(
                "db_coverage",
                "UNKNOWN",
                f"matched_ok={warm['matched_ok']}/{warm['ok_total']} coverage={warm['db_coverage']}",
            )
        )
    if warm["multi_sessions"] > 0:
        stable_ok = warm["sticky_stable_rate"] >= 0.95
        checks.append(
            check(
                "sticky_stable",
                "PASS" if stable_ok else "FAIL",
                f"stable={warm['stable_sessions']}/{warm['multi_sessions']} "
                f"rate={warm['sticky_stable_rate']}",
            )
        )
    else:
        checks.append(check("sticky_stable", "UNKNOWN", "no session had >=2 matched ok requests"))
    return checks


def compute_mock_delta(
    before: dict[str, Any], after: dict[str, Any]
) -> dict[str, Any]:
    delta: dict[str, Any] = {}
    for port in lib.MOCK_PORTS:
        key = str(port)
        b = before.get(key, {}).get("requests_total", 0)
        a = after.get(key, {}).get("requests_total", 0)
        delta[key] = int(a) - int(b)
    return delta


def compute_mock_error_delta(
    before: dict[str, Any], after: dict[str, Any]
) -> dict[str, int]:
    delta: dict[str, int] = {}
    for port in lib.MOCK_PORTS:
        key = str(port)
        b = before.get(key, {}).get("requests_error", 0)
        a = after.get(key, {}).get("requests_error", 0)
        delta[key] = int(a) - int(b)
    return delta


def judge_fault(
    stats: dict[str, Any],
    mock_delta: dict[str, Any],
    fault_ports: list[int],
    *,
    min_ok_rate: float,
    allow_error_classes: list[str],
    max_fault_port_requests: int | None,
    max_latency_ms: float | None,
    check_siblings: bool = True,
    affected_requests: int | None = None,
    max_attempts_per_affected: float | None = None,
    fault_port_errors: int | None = None,
    min_fault_port_errors: int | None = None,
    max_ok_rate: float | None = None,
    min_fault_port_requests: int | None = None,
    min_each_fault_port_requests: int | None = None,
    fault_port_error_deltas: dict[str, int] | None = None,
    min_each_fault_port_errors: int | None = None,
    failover_requests: int | None = None,
    min_failover_requests: int = 1,
) -> list[dict[str, Any]]:
    checks = judge_common(
        stats,
        min_ok_rate=min_ok_rate,
        allow_error_classes=allow_error_classes,
        max_latency_ms=max_latency_ms,
        max_ok_rate=max_ok_rate,
    )
    worst_port = None
    worst = 0
    if fault_ports:
        worst_port = max(
            sorted(fault_ports), key=lambda p: mock_delta.get(str(p), 0)
        )
        worst = mock_delta.get(str(worst_port), 0)
    if (
        max_attempts_per_affected is not None
        and affected_requests is not None
        and fault_ports
    ):
        # Sticky memory means pinned sessions keep probing the original node
        # once per client request; bound should scale with the traffic those
        # sessions actually sent (not a fixed constant that ignores how many
        # sessions were pinned to the faulted credential).
        allowed = max(1, int(math.ceil(affected_requests * max_attempts_per_affected)))
        ok = affected_requests > 0 and worst <= allowed
        checks.append(
            check(
                "fault_port_attempts_bounded",
                "PASS" if ok else "FAIL",
                f"fault_ports={fault_ports} "
                f"delta={ {str(p): mock_delta.get(str(p), 0) for p in fault_ports} } "
                f"affected_requests={affected_requests} factor={max_attempts_per_affected} "
                f"max_allowed={allowed}",
            )
        )
    elif max_fault_port_requests is not None and fault_ports:
        ok = worst <= max_fault_port_requests
        checks.append(
            check(
                "fault_port_attempts_bounded",
                "PASS" if ok else "FAIL",
                f"fault_ports={fault_ports} delta={ {str(p): mock_delta.get(str(p), 0) for p in fault_ports} } "
                f"max_allowed={max_fault_port_requests}",
            )
        )
    if min_fault_port_errors is not None and worst_port is not None:
        errs = int(fault_port_errors or 0)
        ok = errs >= int(min_fault_port_errors)
        checks.append(
            check(
                "fault_injection_observed",
                "PASS" if ok else "FAIL",
                f"fault_port={worst_port} upstream_errors={errs} "
                f"min_required={min_fault_port_errors}",
            )
        )
    if fault_ports and min_fault_port_requests is not None:
        deltas = {str(p): int(mock_delta.get(str(p), 0)) for p in fault_ports}
        requests_max = max(deltas.values(), default=0)
        ok = requests_max >= int(min_fault_port_requests)
        checks.append(
            check(
                "fault_port_requests_observed",
                "PASS" if ok else "FAIL",
                f"requests_delta={deltas} max={requests_max} "
                f"min_required={min_fault_port_requests}",
            )
        )
    if fault_ports and min_each_fault_port_requests is not None:
        deltas = {str(p): int(mock_delta.get(str(p), 0)) for p in fault_ports}
        ok = all(v >= int(min_each_fault_port_requests) for v in deltas.values())
        checks.append(
            check(
                "fault_ports_all_touched",
                "PASS" if ok else "FAIL",
                f"requests_delta={deltas} min_each={min_each_fault_port_requests}",
            )
        )
    if min_each_fault_port_errors is not None and fault_ports:
        err_deltas = {
            str(p): int((fault_port_error_deltas or {}).get(str(p), 0))
            for p in fault_ports
        }
        ok = all(v >= int(min_each_fault_port_errors) for v in err_deltas.values())
        checks.append(
            check(
                "fault_port_errors_all_ports",
                "PASS" if ok else "FAIL",
                f"errors_by_port={err_deltas} min_each={min_each_fault_port_errors}",
            )
        )
    if check_siblings:
        healthy_ports = [p for p in lib.MOCK_PORTS if p not in set(fault_ports)]
        sibling_total = sum(mock_delta.get(str(p), 0) for p in healthy_ports)
        checks.append(
            check(
                "sibling_nodes_serving",
                "PASS" if sibling_total > 0 else "FAIL",
                f"sibling_upstream_requests={sibling_total}",
            )
        )
        if failover_requests is not None:
            ok = failover_requests >= int(min_failover_requests)
            checks.append(
                check(
                    "failover_observed",
                    "PASS" if ok else "FAIL",
                    f"affected_ok_served_by_non_fault_cred={failover_requests} "
                    f"min_required={min_failover_requests}",
                )
            )
    return checks


def switchback_ratio(
    trajectories: dict[str, list[dict[str, Any]]],
    pinned: dict[str, int],
    affected_sessions: list[str],
) -> dict[str, Any]:
    matched = 0
    detail: dict[str, dict[str, Any]] = {}
    for sess in affected_sessions:
        rows = trajectories.get(sess) or []
        if not rows:
            detail[sess] = {"pinned": pinned.get(sess), "latest": None}
            continue
        latest = rows[-1]["chosen_credential_id"]
        detail[sess] = {"pinned": pinned.get(sess), "latest": latest}
        if latest == pinned.get(sess):
            matched += 1
    total = len(affected_sessions)
    return {
        "matched": matched,
        "total": total,
        "rate": round(matched / total, 4) if total else 0.0,
        "detail": detail,
    }


def judge_recovery(
    stats: dict[str, Any],
    ratio: dict[str, Any],
    *,
    min_ok_rate: float,
    allow_error_classes: list[str],
    min_switchback_rate: float,
) -> list[dict[str, Any]]:
    checks = judge_common(
        stats,
        min_ok_rate=min_ok_rate,
        allow_error_classes=allow_error_classes,
    )
    if ratio["total"] == 0:
        checks.append(check("switchback", "UNKNOWN", "no affected sessions tracked"))
    else:
        ok = ratio["rate"] >= min_switchback_rate
        checks.append(
            check(
                "switchback",
                "PASS" if ok else "FAIL",
                f"returned={ratio['matched']}/{ratio['total']} rate={ratio['rate']} "
                f"min={min_switchback_rate}",
            )
        )
    return checks


def aggregate_status(checks: list[dict[str, Any]]) -> str:
    statuses = {c["status"] for c in checks}
    if "FAIL" in statuses:
        return "FAIL"
    if "UNKNOWN" in statuses:
        return "UNKNOWN"
    return "PASS"


# ---------------------------------------------------------------------------
# Scenario definitions
# ---------------------------------------------------------------------------


def scenario_specs(
    heavy_clients: int = 40,
    heavy_duration: int = 300,
) -> dict[str, dict[str, Any]]:
    common_recovery = {
        # 480s left almost no margin for R-08 (941.7s/1080s observed) and was
        # tight for R-04 (377.8s/480s); threshold unchanged, only the wait cap.
        "max_wait_seconds": 600,
        "chunk_seconds": 20,
        "min_switchback_rate": 0.8,
        "timeout_seconds": 60,
        "min_ok_rate": 0.99,
        "allow_error_classes": [],
    }
    warmup = {"clients": 20, "duration_seconds": 30, "timeout_seconds": 30}
    specs: list[dict[str, Any]] = [
        {
            "id": "R-01-healthy",
            "kind": "healthy",
            "description": "healthy baseline + per-session sticky credential stability",
            "warmup": {"clients": 12, "duration_seconds": 30, "timeout_seconds": 30},
            "min_ok_rate": 0.99,
        },
        {
            "id": "R-02-transient-500",
            "kind": "fault_recovery",
            "description": "server_error 500 on pinned port -> failover -> recover -> switch back",
            "warmup": dict(warmup),
            "fault": {
                "profile": {"mode": "server_error"},
                "clients": 20,
                "duration_seconds": 60,
                "timeout_seconds": 90,
                "allow_error_classes": [],
                "min_ok_rate": 0.99,
                "max_fault_port_requests": 40,
                "max_latency_ms": None,
                "min_fault_port_requests": 1,
                "min_fault_port_errors": 1,
            },
            "recovery": dict(common_recovery),
        },
        {
            "id": "R-03-slow",
            "kind": "fault_recovery",
            "description": "slow upstream on pinned port -> failover bounded -> switch back",
            "warmup": dict(warmup),
            "fault": {
                # server-v3 slow mode uses slow_latency_*; latency_min/max are
                # for healthy mode and were silently ignored before (2000-8000
                # in the spec vs hardcoded 5000-30000 in the mock).
                "profile": {
                    "mode": "slow",
                    "slow_latency_min_ms": 5000,
                    "slow_latency_max_ms": 30000,
                },
                "clients": 20,
                "duration_seconds": 60,
                "timeout_seconds": 60,
                "allow_error_classes": [],
                "min_ok_rate": 0.95,
                "max_fault_port_requests": None,
                "max_fault_port_attempts_per_affected": 1.5,
                "max_latency_ms": 60000,
                # slow mode returns 200 after sleeping; no requests_error delta
                "min_fault_port_requests": 1,
            },
            "recovery": dict(common_recovery),
        },
        {
            "id": "R-04-rate-429",
            "kind": "fault_recovery",
            "description": "rate_limited 429 on pinned port -> failover -> switch back",
            "warmup": dict(warmup),
            "fault": {
                "profile": {"mode": "rate_limited"},
                "clients": 20,
                "duration_seconds": 60,
                "timeout_seconds": 150,
                "allow_error_classes": [],
                "min_ok_rate": 0.99,
                "max_fault_port_requests": 40,
                "max_latency_ms": 130000,
                "min_fault_port_requests": 1,
                "min_fault_port_errors": 1,
            },
            "recovery": dict(common_recovery),
        },
        {
            "id": "R-05-concurrency-503",
            "kind": "fault_recovery",
            "description": "concurrency_limit reject 503 on pinned port -> failover -> switch back",
            "warmup": dict(warmup),
            "fault": {
                "profile": {
                    "mode": "healthy",
                    "concurrency_limit": 1,
                    "concurrency_overflow": "reject",
                    # Hold the single slot long enough that pinned sessions
                    # actually collide and receive 503 (without this, 200-500ms
                    # latency + ~3 pinned sessions rarely exceeded concurrency 1
                    # → almost no rejects in run 20261222T174150-4757).
                    "latency_min_ms": 1000,
                    "latency_max_ms": 1400,
                },
                "clients": 20,
                "duration_seconds": 60,
                "timeout_seconds": 150,
                "allow_error_classes": [],
                "min_ok_rate": 0.99,
                "max_fault_port_requests": None,
                "max_fault_port_attempts_per_affected": 1.5,
                "min_fault_port_requests": 1,
                "min_fault_port_errors": 1,
                "max_latency_ms": 130000,
            },
            "recovery": dict(common_recovery),
        },
        {
            "id": "R-06-quota-periodic-402",
            "kind": "fault_recovery",
            "description": "quota_exhausted 402 periodic on pinned port -> failover -> switch back",
            "warmup": dict(warmup),
            "fault": {
                "profile": {
                    "mode": "healthy",
                    "token_quota_total": 1,
                    # Short window so the mock's period reset + the gateway's
                    # inferred quota_recover_at are both exercised in real time
                    # (90s > 60s fault window; recovery poll starts ~62s and
                    # quota resets ~90s after fault setup).
                    "token_quota_window_seconds": 90,
                    "token_quota_exhausted_mode": "periodic",
                },
                "clients": 20,
                "duration_seconds": 60,
                "timeout_seconds": 150,
                "allow_error_classes": [],
                "min_ok_rate": 0.99,
                "max_fault_port_requests": 20,
                "max_latency_ms": 130000,
                "min_fault_port_requests": 1,
                "min_fault_port_errors": 1,
            },
            "recovery": {
                **common_recovery,
                "max_wait_seconds": 720,
                "chunk_seconds": 20,
            },
        },
        {
            "id": "R-07-quota-permanent-402",
            "kind": "fault_recovery",
            "description": "quota_exhausted 402 permanent (balance_exhausted) on pinned port",
            "warmup": dict(warmup),
            "fault": {
                "profile": {
                    "mode": "healthy",
                    "token_quota_total": 1,
                    "token_quota_window_seconds": 3600,
                    "token_quota_exhausted_mode": "permanent",
                },
                "clients": 20,
                "duration_seconds": 60,
                "timeout_seconds": 150,
                "allow_error_classes": [],
                "min_ok_rate": 0.99,
                "max_fault_port_requests": 20,
                "max_latency_ms": 130000,
                "min_fault_port_requests": 1,
                "min_fault_port_errors": 1,
            },
            "recovery": dict(common_recovery),
        },
        {
            "id": "R-08-auth-401",
            "kind": "fault_recovery",
            "description": "auth_error 401 on pinned port -> failover -> recover -> switch back",
            "warmup": dict(warmup),
            "fault": {
                "profile": {"mode": "auth_error"},
                "clients": 20,
                "duration_seconds": 60,
                "timeout_seconds": 150,
                "allow_error_classes": [],
                "min_ok_rate": 0.99,
                "max_fault_port_requests": 20,
                "max_latency_ms": 130000,
                "min_fault_port_requests": 1,
                "min_fault_port_errors": 1,
            },
            "recovery": {
                **common_recovery,
                # Observed 941.7s in v9; 1080s was only 14% margin.
                "max_wait_seconds": 1500,
                "chunk_seconds": 30,
            },
        },
        {
            "id": "R-09-network-refused",
            "kind": "fault_recovery",
            "description": "connection_refused/upstream_down on pinned port -> failover -> switch back",
            "warmup": dict(warmup),
            "fault": {
                "profile": {"mode": "connection_refused"},
                "clients": 20,
                "duration_seconds": 60,
                "timeout_seconds": 150,
                "allow_error_classes": [],
                "min_ok_rate": 0.99,
                "max_fault_port_requests": 40,
                "max_latency_ms": 130000,
                "min_fault_port_requests": 1,
                "min_fault_port_errors": 1,
            },
            "recovery": dict(common_recovery),
        },
        {
            "id": "R-10-all-down",
            "kind": "all_down",
            "description": "all 12 ports server_error -> bounded failure with allowed classes -> recovery",
            "warmup": {"clients": 12, "duration_seconds": 30, "timeout_seconds": 30},
            "fault": {
                # Deterministic 100% server_error: the default 50% rate let
                # every request succeed in v9 (fault ok=85/85, error_classes={},
                # allow_error_classes never exercised).
                "profile": {"mode": "server_error", "server_error_rate": 1.0},
                "clients": 12,
                "duration_seconds": 45,
                "timeout_seconds": 140,
                "allow_error_classes": ["gateway_5xx", "upstream_blocked"],
                "min_ok_rate": 0.0,
                "max_ok_rate": 0.0,
                "max_fault_port_requests": None,
                "max_latency_ms": 135000,
                "min_fault_port_requests": 1,
                "min_fault_port_errors": 1,
            },
            "recovery": {
                **common_recovery,
                "max_wait_seconds": 720,
                "chunk_seconds": 30,
                "min_ok_rate": 0.9,
                # Restoring all 12 ports cannot be instantaneous: credentials
                # opened by the 100% server_error fault can still answer
                # gateway_5xx / upstream_blocked during the first recovery
                # chunk until probes release them (run 20261229T004338-13655
                # recovery-1: 8 upstream_blocked of 290, ok_rate 0.9724).
                # Same allowed classes as the fault window; min_ok_rate
                # stays 0.9 (a broken recovery still fails the rate check).
                "allow_error_classes": ["gateway_5xx", "upstream_blocked"],
            },
        },
        {
            "id": "R-11-oscillation",
            "kind": "oscillation",
            "description": "pinned port fault->recover->fault->recover twice; switch back each cycle",
            "warmup": dict(warmup),
            "cycles": 2,
            "fault": {
                "profile": {"mode": "server_error"},
                "clients": 20,
                "duration_seconds": 45,
                "timeout_seconds": 90,
                "allow_error_classes": [],
                "min_ok_rate": 0.99,
                # Scale with traffic sent by sessions pinned to the faulted
                # credential (same convention as R-05 / R-12). A fixed 40 was
                # exceeded by cycle 2 of run 20261225T135453-22837: the 3
                # affected sessions sent enough requests to try the pinned
                # node 41 times (>1 per affected request), all failovers OK.
                "max_fault_port_requests": None,
                "max_fault_port_attempts_per_affected": 1.5,
                "min_fault_port_requests": 1,
                "min_fault_port_errors": 1,
                "max_latency_ms": None,
            },
            "recovery": dict(common_recovery),
        },
        {
            "id": "R-12-mixed-heavy",
            "kind": "mixed_heavy",
            "description": (
                f"{heavy_clients} clients x {heavy_duration}s mixed faults on 4 ports "
                "(server_error / rate_limited / quota periodic / concurrency reject)"
            ),
            "warmup": {"clients": heavy_clients, "duration_seconds": 30, "timeout_seconds": 30},
            "fault": {
                "port_profiles": {
                    "19080": {"mode": "server_error"},
                    "19086": {"mode": "rate_limited"},
                    "19087": {
                        "mode": "healthy",
                        "token_quota_total": 1,
                        # 360s > 300s fault window, resets shortly after restore
                        # so the periodic quota node can switch back in-poll.
                        "token_quota_window_seconds": 360,
                        "token_quota_exhausted_mode": "periodic",
                    },
                    "19090": {
                        "mode": "healthy",
                        "concurrency_limit": 1,
                        "concurrency_overflow": "reject",
                    },
                },
                "clients": heavy_clients,
                "duration_seconds": heavy_duration,
                "timeout_seconds": 150,
                "allow_error_classes": [],
                "min_ok_rate": 0.98,
                # Scale with traffic sent by sessions pinned to the 4 faulted
                # credentials (same convention as R-05). A fixed constant
                # (heavy_clients*4=160) ignored 14 pinned sessions / 764
                # affected requests and flagged 19090=357 attempts in run
                # 20261225T005313-15463 even though that is <0.5 per request.
                "max_fault_port_requests": None,
                "max_fault_port_attempts_per_affected": 1.5,
                "min_fault_port_requests": 1,
                "min_each_fault_port_requests": 1,
                "min_fault_port_errors": 1,
                "min_each_fault_port_errors": 1,
                "max_latency_ms": 135000,
            },
            "recovery": {
                "max_wait_seconds": 600,
                "chunk_seconds": 30,
                "min_switchback_rate": 0.8,
                "timeout_seconds": 60,
                "min_ok_rate": 0.99,
                "allow_error_classes": [],
            },
        },
    ]
    return {spec["id"]: spec for spec in specs}


# ---------------------------------------------------------------------------
# Live plumbing
# ---------------------------------------------------------------------------


def now_utc() -> str:
    return dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def require_live_guards(model: str) -> None:
    if not lib.is_existing_211():
        raise lib.CampaignGuardError("GWLOAD_TARGET=existing211 is required for live scenarios")
    lib.require_env_approval()
    if model == "auto":
        raise lib.CampaignGuardError(
            "model=auto live is disabled: production auto decisions can score non-campaign "
            "models / real providers and mock-v3 cannot inject faults per model; covered offline"
        )
    if model not in lib.ALL_MODEL_IDS:
        raise lib.CampaignGuardError(f"model must be one of {list(lib.ALL_MODEL_IDS)}")


def fetch_credential_map() -> dict[int, int]:
    sql = "SELECT id, label FROM credentials WHERE label LIKE 'gwload-cred-%' ORDER BY id;"
    rc, out, err = ctl._existing_psql(sql, timeout=30)
    if rc != 0:
        raise lib.CampaignGuardError(f"credential lookup failed: {(err or out)[:200]}")
    port_by_cred: dict[int, int] = {}
    for line in out.splitlines():
        line = line.strip()
        if not line or "|" not in line:
            continue
        cred_s, label = line.split("|", 1)
        match = re.search(r"gwload-cred-(\d+)$", label.strip())
        if not match:
            continue
        port = int(match.group(1))
        if port not in lib.MOCK_PORTS:
            continue
        port_by_cred[int(cred_s)] = port
    if len(port_by_cred) != len(lib.MOCK_PORTS):
        raise lib.CampaignGuardError(
            f"expected {len(lib.MOCK_PORTS)} gwload credentials, got {len(port_by_cred)}"
        )
    cred_by_port = {v: k for k, v in port_by_cred.items()}
    if cred_by_port != EXPECTED_CRED_BY_PORT:
        raise lib.CampaignGuardError(
            f"credential->port mapping drifted: {cred_by_port} != {EXPECTED_CRED_BY_PORT}"
        )
    return port_by_cred


def check_no_active_traffic() -> None:
    for pattern in (
        # pgrep -f matches the full argv; on macOS python may exec the
        # framework Python.app path (not prefixed with "python3"), so do not
        # anchor on "python3". The [x] bracket keeps the pattern from matching
        # the remote shell's own command line.
        "[l]oad_runner[.]py",
        "[r]outing_reliability_agent[.]py",
    ):
        rc, out, err = ctl.ssh_run(lib.HOST_CLIENT, f"pgrep -f '{pattern}' || true")
        if rc != 0:
            raise lib.CampaignGuardError(
                f"cannot check active runners on {lib.HOST_CLIENT}: {(err or out)[:200]}"
            )
        if out.strip():
            raise lib.CampaignGuardError(
                f"active runner detected on {lib.HOST_CLIENT} ({pattern}); refuse to overlap"
            )


def run_campaign_ctl(subcommand: str, timeout: int = 600) -> None:
    env = os.environ.copy()
    env["GWLOAD_TARGET"] = lib.TARGET_EXISTING_211
    env["GWLOAD_ENV_APPROVED"] = "1"
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    rc, out, err = ctl.run_cmd(
        [sys.executable, "-B", str(RUNNER_DIR / "campaign_ctl.py"), subcommand],
        timeout=timeout,
        env=env,
    )
    if rc != 0:
        raise RuntimeError(
            f"campaign_ctl {subcommand} failed rc={rc}: {(err or out)[-500:]}"
        )


def ensure_environment() -> tuple[bool, str]:
    """Ensure mock pool (12 ports) and client keys are present; return (started, keys_json)."""
    status = ctl.mock_pool("status")
    up = int(status.get("up_count", 0))
    started = False
    if up == 0:
        run_campaign_ctl("env-up", timeout=600)
        started = True
        status = ctl.mock_pool("status")
        up = int(status.get("up_count", 0))
    if up != len(lib.MOCK_PORTS):
        raise lib.CampaignGuardError(f"mock pool incomplete up_count={up}/{len(lib.MOCK_PORTS)}")
    ctl.copy_runner_to_client()
    ctl.scp_file(lib.HOST_CLIENT, AGENT_LOCAL, AGENT_REMOTE)
    try:
        keys_json = ctl.read_keys_from_client()
    except lib.CampaignGuardError:
        run_campaign_ctl("seed", timeout=900)
        keys_json = ctl.read_keys_from_client()
    return started, keys_json


def teardown_environment(started: bool) -> None:
    if not started:
        return
    try:
        run_campaign_ctl("env-down", timeout=300)
    except Exception as exc:  # noqa: BLE001
        print(f"WARN env-down failed: {type(exc).__name__}: {exc}", file=sys.stderr)


def reset_all_mock_healthy() -> None:
    mock_pool._post_profile(list(lib.MOCK_PORTS), HEALTHY_PROFILE)
    mock_pool.action_reset()


def apply_port_profile(port: int, profile: dict[str, Any]) -> None:
    lib.validate_mock_port(port)
    mock_pool._post_profile([port], profile)


def restore_ports_healthy(ports: list[int]) -> None:
    for port in ports:
        apply_port_profile(port, HEALTHY_PROFILE)


def mock_metrics_snapshot() -> dict[str, Any]:
    items = [
        {"port": port, "path": "/admin/metrics", "method": "GET", "name": "metrics"}
        for port in lib.MOCK_PORTS
    ]
    results = mock_pool._http_batch_with_retry(
        items, "rr metrics snapshot", response_limit=None, raise_on_failure=False
    )
    out: dict[str, Any] = {}
    for port in lib.MOCK_PORTS:
        got = results[(port, "/admin/metrics", "metrics")]
        if got["rc"] != 0:
            raise RuntimeError(
                f"mock metrics failed on port {port}: {got['response'][:160]}"
            )
        try:
            data = json.loads(got["response"])
        except json.JSONDecodeError as exc:
            raise RuntimeError(f"mock metrics invalid JSON on port {port}") from exc
        counters = data.get("counters", {}) if isinstance(data, dict) else {}
        out[str(port)] = {
            "requests_total": int(counters.get("requests_total", 0)),
            "requests_error": int(counters.get("requests_error", 0)),
            "mode": str(data.get("mode", "")) if isinstance(data, dict) else "",
        }
    return out


def query_phase_decisions(since_utc: str, expect_rows: bool) -> dict[str, Any]:
    sql = (
        "SELECT replace(request_id::text,'-',''), chosen_credential_id, success, "
        "coalesce(error_class,''), coalesce(failure_detail_code,'')\n"
        "FROM routing_decision_log_hot\n"
        f"WHERE ts >= '{since_utc}'::timestamptz AND model LIKE '%gwload_20261221%';\n"
    )
    last_err = ""
    for attempt in range(4):
        rc, out, err = ctl._existing_psql(sql, timeout=30)
        if rc == 0:
            rows = parse_db_rows(out)
            if rows or not expect_rows or attempt == 3:
                return {"rows": rows, "error": None}
            time.sleep(2)
            continue
        last_err = (err or out)[:200]
        time.sleep(2)
    return {"rows": {}, "error": last_err or "psql failed"}


def run_agent_phase(
    runtime: dict[str, Any],
    scenario_id: str,
    phase_name: str,
    *,
    clients: int,
    duration_seconds: int,
    timeout_seconds: float,
) -> dict[str, Any]:
    remote_out = (
        f"{ctl.REMOTE_RUNNER_DIR}/results/{runtime['run_id']}/{scenario_id}/{phase_name}"
    )
    command = (
        f"mkdir -p {remote_out} && cd {ctl.REMOTE_RUNNER_DIR} && "
        f"GWLOAD_TARGET=existing211 PYTHONDONTWRITEBYTECODE=1 "
        f"python3 routing_reliability_agent.py "
        f"--gateway-url {runtime['gateway_url']} --model {runtime['model']} "
        f"--clients {clients} --duration-seconds {duration_seconds} "
        f"--run-seed {runtime['run_seed']} --phase {phase_name} "
        f"--session-prefix {session_prefix_for_scenario(scenario_id)} "
        f"--timeout-seconds {timeout_seconds} "
        f"--out-dir {remote_out} --keys-stdin"
    )
    started_utc = now_utc()
    rc, out, err = ctl.ssh_run(
        lib.HOST_CLIENT,
        command,
        input_text=runtime["keys_json"],
        timeout=max(120, int(duration_seconds) + 240),
    )
    if rc != 0:
        raise RuntimeError(
            f"agent phase {phase_name} failed rc={rc}: {(err or out)[-400:]}"
        )
    summary: dict[str, Any] = {}
    for line in reversed(out.splitlines()):
        line = line.strip()
        if line.startswith("{") and line.endswith("}"):
            try:
                summary = json.loads(line)
                break
            except json.JSONDecodeError:
                continue
    if not summary:
        stats_rc, stats_out, _ = ctl.ssh_run(
            lib.HOST_CLIENT, f"cat {remote_out}/summary.json", timeout=30
        )
        if stats_rc != 0:
            raise RuntimeError(f"missing agent summary for {phase_name}")
        summary = json.loads(stats_out)

    local_dir = runtime["run_dir"] / scenario_id / phase_name
    local_dir.mkdir(parents=True, exist_ok=True)
    # scp_file expects a local Path for the source; fetch via ssh cat into files.
    for fname in ("summary.json", "requests.jsonl"):
        f_rc, f_out, f_err = ctl.ssh_run(
            lib.HOST_CLIENT, f"cat {remote_out}/{fname}", timeout=60
        )
        if f_rc != 0:
            raise RuntimeError(f"fetch {fname} for {phase_name} failed: {(f_err or f_out)[:200]}")
        (local_dir / fname).write_text(f_out, encoding="utf-8")

    records: list[dict[str, Any]] = []
    for line in (local_dir / "requests.jsonl").read_text(encoding="utf-8").splitlines():
        if line.strip():
            records.append(json.loads(line))

    time.sleep(1.5)
    decisions = query_phase_decisions(started_utc, expect_rows=bool(records))
    stats = summarize_records(records)
    stats["started_at_utc"] = started_utc
    stats["finished_at_utc"] = now_utc()
    return {
        "phase": phase_name,
        "stats": stats,
        "records": records,
        "decisions": decisions["rows"],
        "db_error": decisions["error"],
    }


def read_build_info(gateway_url: str) -> dict[str, Any]:
    rc, out, _err = ctl.ssh_run(lib.HOST_CLIENT, f"curl -fsS --max-time 5 {gateway_url}/healthz")
    if rc != 0:
        return {"error": "healthz failed"}
    try:
        data = json.loads(out)
    except json.JSONDecodeError:
        return {"raw": out[:300]}
    keep = ("version", "git_sha", "build_seq", "ready")
    if isinstance(data, dict):
        return {k: data.get(k) for k in keep if k in data}
    return {"raw": str(data)[:300]}


# ---------------------------------------------------------------------------
# Scenario execution
# ---------------------------------------------------------------------------


def execute_phase(
    runtime: dict[str, Any],
    scenario_id: str,
    phase_name: str,
    *,
    clients: int,
    duration_seconds: int,
    timeout_seconds: float,
    setup: Any | None = None,
) -> dict[str, Any]:
    if setup is not None:
        setup()
    before = mock_metrics_snapshot()
    result = run_agent_phase(
        runtime,
        scenario_id,
        phase_name,
        clients=clients,
        duration_seconds=duration_seconds,
        timeout_seconds=timeout_seconds,
    )
    after = mock_metrics_snapshot()
    result["mock_before"] = before
    result["mock_after"] = after
    result["mock_delta"] = compute_mock_delta(before, after)
    result["mock_error_delta"] = compute_mock_error_delta(before, after)
    return result


def phase_effective_ports(spec: dict[str, Any], fault_ports: list[int]) -> dict[int, dict[str, Any]]:
    if "port_profiles" in spec:
        return {int(p): dict(prof) for p, prof in spec["port_profiles"].items()}
    profile = dict(spec.get("profile") or {})
    return {p: dict(profile) for p in fault_ports}


def run_recovery_poll(
    runtime: dict[str, Any],
    scenario_id: str,
    spec: dict[str, Any],
    *,
    affected_sessions: list[str],
    pinned: dict[str, int],
    label_prefix: str = "recovery",
) -> dict[str, Any]:
    rspec = spec["recovery"]
    max_wait = int(rspec["max_wait_seconds"])
    chunk = int(rspec["chunk_seconds"])
    started_at = time.monotonic()
    chunks: list[dict[str, Any]] = []
    all_records: list[dict[str, Any]] = []
    final_ratio: dict[str, Any] = {"matched": 0, "total": len(affected_sessions), "rate": 0.0, "detail": {}}
    idx = 0
    detected = False
    while True:
        elapsed = time.monotonic() - started_at
        if elapsed >= max_wait and idx > 0:
            break
        idx += 1
        remaining = max(5, min(chunk, int(max_wait - elapsed)))
        res = execute_phase(
            runtime,
            scenario_id,
            f"{label_prefix}-{idx}",
            clients=spec["warmup"]["clients"] if "warmup" in spec else rspec.get("clients", 12),
            duration_seconds=remaining,
            timeout_seconds=float(rspec.get("timeout_seconds", 60)),
            setup=None,
        )
        chunks.append({
            "phase": res["phase"],
            "stats": res["stats"],
            "mock_delta": res["mock_delta"],
            "db_error": res["db_error"],
        })
        all_records.extend(res["records"])
        trajectories = session_trajectories(res["records"], res["decisions"])
        final_ratio = switchback_ratio(trajectories, pinned, affected_sessions)
        if final_ratio["rate"] >= float(rspec["min_switchback_rate"]):
            detected = True
            break
    elapsed_sec = round(time.monotonic() - started_at, 1)
    stats = summarize_records(all_records)
    checks = judge_recovery(
        stats,
        final_ratio,
        min_ok_rate=float(rspec.get("min_ok_rate", 0.99)),
        allow_error_classes=list(rspec.get("allow_error_classes", [])),
        min_switchback_rate=float(rspec["min_switchback_rate"]),
    )
    checks.append(
        check(
            "switchback_detected",
            "PASS" if detected else "FAIL",
            f"detected={detected} elapsed_seconds={elapsed_sec} max_wait={max_wait} "
            f"chunks={len(chunks)} ratio={final_ratio['rate']}",
        )
    )
    return {
        "stats": stats,
        "chunks": chunks,
        "ratio": final_ratio,
        "elapsed_seconds": elapsed_sec,
        "detected": detected,
        "checks": checks,
    }


def execute_scenario(
    spec: dict[str, Any],
    runtime: dict[str, Any],
    port_by_cred: dict[int, int],
) -> dict[str, Any]:
    scenario_id = spec["id"]
    kind = spec["kind"]
    checks: list[dict[str, Any]] = []
    evidence: dict[str, Any] = {"id": scenario_id, "kind": kind, "description": spec["description"]}

    # Reset every port to a clean healthy profile + zero counters.
    reset_all_mock_healthy()

    warm_spec = spec["warmup"]
    warm_res = execute_phase(
        runtime,
        scenario_id,
        "warmup",
        clients=int(warm_spec["clients"]),
        duration_seconds=int(warm_spec["duration_seconds"]),
        timeout_seconds=float(warm_spec.get("timeout_seconds", 30)),
        setup=None,
    )
    warm_stats = warm_res["stats"]
    warm = analyze_warmup(warm_res["records"], warm_res["decisions"])
    warm_checks = judge_warmup(
        warm_stats, warm, min_ok_rate=float(spec.get("min_ok_rate", 0.99))
    )
    checks.extend({**c, "phase": "warmup"} for c in warm_checks)
    evidence["warmup"] = {
        "stats": warm_stats,
        "db_error": warm_res["db_error"],
        "matched_ok": warm["matched_ok"],
        "ok_total": warm["ok_total"],
        "db_coverage": warm["db_coverage"],
        "pinned": warm["pinned"],
        "cred_sessions": {
            str(k): v for k, v in warm["cred_sessions"].items()
        },
        "sticky_stable_rate": warm["sticky_stable_rate"],
        "mock_delta": warm_res["mock_delta"],
    }
    if kind == "healthy":
        result = aggregate_status(checks)
        return {"id": scenario_id, "status": result, "checks": checks, "evidence": evidence}

    if not warm["pinned"] or not warm["cred_sessions"]:
        checks.append(
            check(
                "target_selection",
                "UNKNOWN",
                "cannot pick a pinned credential from warmup (no DB matches)",
            )
        )
        return {"id": scenario_id, "status": "UNKNOWN", "checks": checks, "evidence": evidence}

    warmup_failed = any(c["status"] == "FAIL" for c in checks)
    if warmup_failed:
        evidence["note"] = "warmup baseline failed; fault/recovery not executed"
        return {"id": scenario_id, "status": "FAIL", "checks": checks, "evidence": evidence}

    pinned: dict[str, int] = warm["pinned"]
    target_history: list[int] = runtime.setdefault("target_history", [])

    if kind in ("fault_recovery", "oscillation", "mixed_heavy", "all_down"):
        if kind == "fault_recovery":
            target_cred = select_target_cred(
                warm["cred_sessions"], exclude=set(target_history)
            )
            assert target_cred is not None
            target_history.append(target_cred)
            target_port = port_by_cred[target_cred]
            fault_ports = [target_port]
            affected_sessions = list(warm["cred_sessions"].get(target_cred, []))
            evidence["target"] = {
                "credential_id": target_cred,
                "port": target_port,
                "affected_sessions": affected_sessions,
                "rotation_history": list(target_history),
            }
        elif kind == "mixed_heavy":
            port_profiles = phase_effective_ports(spec["fault"], [])
            fault_ports = sorted(port_profiles)
            affected_sessions = affected_sessions_for_ports(
                warm["cred_sessions"], port_by_cred, fault_ports
            )
            evidence["target"] = {
                "fault_ports": fault_ports,
                "affected_sessions": affected_sessions,
            }
        elif kind == "all_down":
            fault_ports = list(lib.MOCK_PORTS)
            affected_sessions = list(pinned)
            evidence["target"] = {
                "fault_ports": fault_ports,
                "affected_sessions": affected_sessions,
            }
        else:  # oscillation
            target_cred = select_target_cred(
                warm["cred_sessions"], exclude=set(target_history)
            )
            assert target_cred is not None
            target_history.append(target_cred)
            target_port = port_by_cred[target_cred]
            fault_ports = [target_port]
            affected_sessions = list(warm["cred_sessions"].get(target_cred, []))
            evidence["target"] = {
                "credential_id": target_cred,
                "port": target_port,
                "affected_sessions": affected_sessions,
                "rotation_history": list(target_history),
            }
        evidence.setdefault("target", {})["fault_ports"] = fault_ports

        if kind == "oscillation":
            cycles = int(spec.get("cycles", 2))
            fault_cfg = spec["fault"]
            profile = dict(fault_cfg["profile"])
            cycle_results = []
            for cycle in range(1, cycles + 1):
                res = execute_phase(
                    runtime,
                    scenario_id,
                    f"fault-c{cycle}",
                    clients=int(fault_cfg["clients"]),
                    duration_seconds=int(fault_cfg["duration_seconds"]),
                    timeout_seconds=float(fault_cfg.get("timeout_seconds", 90)),
                    setup=lambda p=profile: apply_port_profile(target_port, p),
                )
                affected_set = set(affected_sessions)
                affected_requests = sum(
                    1 for r in res["records"] if str(r.get("session_hash", "")) in affected_set
                )
                fault_port_error_deltas = {
                    str(p): int(res["mock_error_delta"].get(str(p), 0))
                    for p in fault_ports
                }
                fault_port_errors = max(fault_port_error_deltas.values(), default=0)
                failover_requests = count_failover_requests(
                    res["records"],
                    res["decisions"],
                    affected_sessions,
                    pinned,
                    port_by_cred,
                    fault_ports,
                )
                fchecks = judge_fault(
                    res["stats"],
                    res["mock_delta"],
                    fault_ports,
                    min_ok_rate=float(fault_cfg.get("min_ok_rate", 0.99)),
                    allow_error_classes=list(fault_cfg.get("allow_error_classes", [])),
                    max_fault_port_requests=fault_cfg.get("max_fault_port_requests"),
                    max_latency_ms=fault_cfg.get("max_latency_ms"),
                    check_siblings=True,
                    affected_requests=affected_requests,
                    max_attempts_per_affected=fault_cfg.get(
                        "max_fault_port_attempts_per_affected"
                    ),
                    fault_port_errors=fault_port_errors,
                    min_fault_port_errors=fault_cfg.get("min_fault_port_errors"),
                    max_ok_rate=fault_cfg.get("max_ok_rate"),
                    min_fault_port_requests=fault_cfg.get("min_fault_port_requests"),
                    min_each_fault_port_requests=fault_cfg.get(
                        "min_each_fault_port_requests"
                    ),
                    fault_port_error_deltas=fault_port_error_deltas,
                    min_each_fault_port_errors=fault_cfg.get(
                        "min_each_fault_port_errors"
                    ),
                    failover_requests=failover_requests,
                )
                checks.extend({**c, "phase": f"fault-c{cycle}"} for c in fchecks)
                # Recovery means "upstream is healthy again, poll for switch-back".
                # The mock port MUST be restored BEFORE the poll (same as the
                # fault_recovery / mixed_heavy path below). Previously this call
                # sat after the poll, so recovery polled for up to 480s while the
                # pinned port kept returning server_error (R-11 run
                # 20261225T124657-61001: switchback 1/3 after 487.4s, gateway
                # legitimately circuit-broke 99566 at 05:43:40Z).
                restore_ports_healthy([target_port])
                rec = run_recovery_poll(
                    runtime,
                    scenario_id,
                    spec,
                    affected_sessions=affected_sessions,
                    pinned=pinned,
                    label_prefix=f"recovery-c{cycle}",
                )
                checks.extend({**c, "phase": f"recovery-c{cycle}"} for c in rec["checks"])
                cycle_results.append({
                    "cycle": cycle,
                    "fault_stats": res["stats"],
                    "fault_mock_delta": res["mock_delta"],
                    "fault_mock_error_delta": res["mock_error_delta"],
                    "affected_requests": affected_requests,
                    "failover_requests": failover_requests,
                    "recovery": {
                        "stats": rec["stats"],
                        "ratio": rec["ratio"],
                        "elapsed_seconds": rec["elapsed_seconds"],
                        "detected": rec["detected"],
                    },
                })
                if any(c["status"] == "FAIL" for c in fchecks + rec["checks"]):
                    evidence["cycles"] = cycle_results
                    evidence["note"] = f"stopped after cycle {cycle} failure"
                    return {
                        "id": scenario_id,
                        "status": aggregate_status(checks),
                        "checks": checks,
                        "evidence": evidence,
                    }
            evidence["cycles"] = cycle_results
            return {
                "id": scenario_id,
                "status": aggregate_status(checks),
                "checks": checks,
                "evidence": evidence,
            }

        # Single fault window for fault_recovery / mixed_heavy / all_down
        fault_cfg = spec["fault"]
        port_profiles = phase_effective_ports(fault_cfg, fault_ports)

        def apply_fault() -> None:
            for port in fault_ports:
                apply_port_profile(port, port_profiles.get(port, HEALTHY_PROFILE))

        res = execute_phase(
            runtime,
            scenario_id,
            "fault",
            clients=int(fault_cfg["clients"]),
            duration_seconds=int(fault_cfg["duration_seconds"]),
            timeout_seconds=float(fault_cfg.get("timeout_seconds", 90)),
            setup=apply_fault,
        )
        affected_set = set(affected_sessions)
        affected_requests = sum(
            1 for r in res["records"] if str(r.get("session_hash", "")) in affected_set
        )
        fault_port_error_deltas = {
            str(p): int(res["mock_error_delta"].get(str(p), 0)) for p in fault_ports
        }
        fault_port_errors = max(fault_port_error_deltas.values(), default=0)
        failover_requests = count_failover_requests(
            res["records"],
            res["decisions"],
            affected_sessions,
            pinned,
            port_by_cred,
            fault_ports,
        )
        fault_checks = judge_fault(
            res["stats"],
            res["mock_delta"],
            fault_ports,
            min_ok_rate=float(fault_cfg.get("min_ok_rate", 0.99)),
            allow_error_classes=list(fault_cfg.get("allow_error_classes", [])),
            max_fault_port_requests=fault_cfg.get("max_fault_port_requests"),
            max_latency_ms=fault_cfg.get("max_latency_ms"),
            check_siblings=(kind != "all_down"),
            affected_requests=affected_requests,
            max_attempts_per_affected=fault_cfg.get(
                "max_fault_port_attempts_per_affected"
            ),
            fault_port_errors=fault_port_errors,
            min_fault_port_errors=fault_cfg.get("min_fault_port_errors"),
            max_ok_rate=fault_cfg.get("max_ok_rate"),
            min_fault_port_requests=fault_cfg.get("min_fault_port_requests"),
            min_each_fault_port_requests=fault_cfg.get("min_each_fault_port_requests"),
            fault_port_error_deltas=fault_port_error_deltas,
            min_each_fault_port_errors=fault_cfg.get("min_each_fault_port_errors"),
            failover_requests=failover_requests,
        )
        checks.extend({**c, "phase": "fault"} for c in fault_checks)
        evidence["fault"] = {
            "stats": res["stats"],
            "mock_delta": res["mock_delta"],
            "mock_error_delta": res["mock_error_delta"],
            "fault_port_errors": fault_port_errors,
            "fault_port_error_deltas": fault_port_error_deltas,
            "affected_requests": affected_requests,
            "failover_requests": failover_requests,
            "db_error": res["db_error"],
            "port_profiles": {str(k): v for k, v in port_profiles.items()},
        }

        # Restore faulted ports to healthy and poll until switch-back.
        restore_ports_healthy(fault_ports)
        recovery = run_recovery_poll(
            runtime,
            scenario_id,
            spec,
            affected_sessions=affected_sessions,
            pinned=pinned,
            label_prefix="recovery",
        )
        checks.extend({**c, "phase": "recovery"} for c in recovery["checks"])
        evidence["recovery"] = {
            "stats": recovery["stats"],
            "ratio": recovery["ratio"],
            "chunks": recovery["chunks"],
            "elapsed_seconds": recovery["elapsed_seconds"],
            "detected": recovery["detected"],
        }

    return {
        "id": scenario_id,
        "status": aggregate_status(checks),
        "checks": checks,
        "evidence": evidence,
    }


def write_json(path: Path, data: Any) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def list_plan(heavy_clients: int, heavy_duration: int) -> dict[str, Any]:
    specs = scenario_specs(heavy_clients, heavy_duration)
    return {
        "campaign_id": lib.CAMPAIGN_ID,
        "model_default": DEFAULT_MODEL,
        "scenarios": [
            {
                "id": s["id"],
                "kind": s["kind"],
                "description": s["description"],
                "warmup": s.get("warmup"),
                "fault": s.get("fault"),
                "recovery": s.get("recovery"),
            }
            for s in specs.values()
        ],
        "plan_only": True,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--scenario", action="append", default=[], help="scenario id (repeatable) or 'all'")
    parser.add_argument("--list", action="store_true", help="offline scenario list (no approval)")
    parser.add_argument("--plan", action="store_true", help="offline plan JSON (no approval)")
    parser.add_argument("--model", default=DEFAULT_MODEL)
    parser.add_argument("--heavy-clients", type=int, default=40)
    parser.add_argument("--heavy-duration", type=int, default=300)
    parser.add_argument("--run-seed", type=int, default=int(time.time()) % 100000)
    args = parser.parse_args(argv)

    specs = scenario_specs(args.heavy_clients, args.heavy_duration)
    if args.list or args.plan:
        if args.plan:
            print(json.dumps(list_plan(args.heavy_clients, args.heavy_duration), ensure_ascii=False, indent=2))
        else:
            for sid, spec in specs.items():
                print(f"{sid}\t{spec['kind']}\t{spec['description']}")
        return 0

    selected: list[str] = []
    for name in args.scenario:
        if name == "all":
            selected.extend(specs)
        elif name in specs:
            selected.append(name)
        else:
            print(f"RR_GUARD_FAIL unknown scenario: {name}", file=sys.stderr)
            return 2
    if not selected:
        print("RR_GUARD_FAIL no scenario selected (use --scenario ID or --list)", file=sys.stderr)
        return 2
    # de-duplicate preserving order
    selected = list(dict.fromkeys(selected))

    try:
        require_live_guards(args.model)
        with ctl.campaign_lock():
            check_no_active_traffic()
            port_by_cred = fetch_credential_map()
            started_env, keys_json = ensure_environment()
            started = False
            try:
                gateway_url = ctl.discover_existing_gateway_url()
                build_info = read_build_info(gateway_url)
                run_id = dt.datetime.now().strftime("%Y%m%dT%H%M%S") + f"-{os.getpid()}"
                run_dir = REPORTS_ROOT / run_id
                run_dir.mkdir(parents=True, exist_ok=True)
                runtime = {
                    "run_id": run_id,
                    "run_dir": run_dir,
                    "gateway_url": gateway_url,
                    "model": args.model,
                    "run_seed": args.run_seed,
                    "keys_json": keys_json,
                    # Shared across scenarios so select_target_cred rotates
                    # the faulted credential instead of always hitting 99566.
                    "target_history": [],
                }
                started = True
                manifest = {
                    "run_id": run_id,
                    "campaign_id": lib.CAMPAIGN_ID,
                    "started_at_utc": now_utc(),
                    "gateway_url": gateway_url,
                    "gateway_build": build_info,
                    "model": args.model,
                    "run_seed": args.run_seed,
                    "heavy_clients": args.heavy_clients,
                    "heavy_duration": args.heavy_duration,
                    "scenarios": selected,
                    "environment_started_by_runner": started_env,
                }
                write_json(run_dir / "run.json", manifest)
                results = []
                for sid in selected:
                    print(f"[rr] {sid} ...", flush=True)
                    try:
                        res = execute_scenario(specs[sid], runtime, port_by_cred)
                    except Exception as exc:  # noqa: BLE001
                        res = {
                            "id": sid,
                            "status": "FAIL",
                            "checks": [check("scenario_exception", "FAIL", f"{type(exc).__name__}: {str(exc)[:400]}")],
                            "evidence": {},
                        }
                    write_json(run_dir / sid / "result.json", res)
                    results.append(res)
                    print(f"[rr] {sid} => {res['status']}", flush=True)
                statuses = [r["status"] for r in results]
                overall = "FAIL" if "FAIL" in statuses else ("UNKNOWN" if "UNKNOWN" in statuses else "PASS")
                summary = {
                    **manifest,
                    "finished_at_utc": now_utc(),
                    "overall_status": overall,
                    "results": [
                        {
                            "id": r["id"],
                            "status": r["status"],
                            "checks": r["checks"],
                        }
                        for r in results
                    ],
                }
                write_json(run_dir / "run-summary.json", summary)
                print(json.dumps({"run_id": run_id, "overall_status": overall,
                                  "results": [{"id": r["id"], "status": r["status"]} for r in results]},
                                 ensure_ascii=False))
                return 0 if overall == "PASS" else (3 if overall == "UNKNOWN" else 1)
            finally:
                try:
                    reset_all_mock_healthy()
                except Exception as exc:  # noqa: BLE001
                    print(f"WARN restoring healthy mock failed: {exc}", file=sys.stderr)
                teardown_environment(started_env)
    except lib.ApprovalRequired as exc:
        print(f"RR_APPROVAL_REQUIRED {exc}", file=sys.stderr)
        return 3
    except lib.CampaignGuardError as exc:
        print(f"RR_GUARD_FAIL {exc}", file=sys.stderr)
        return 2
    except Exception as exc:  # noqa: BLE001
        print(f"RR_ERROR {type(exc).__name__}: {str(exc)[:500]}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
