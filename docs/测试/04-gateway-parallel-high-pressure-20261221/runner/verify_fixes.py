#!/usr/bin/env python3
"""Solidified verification entry for the Phase 12/13 gateway fixes.

This script turns the ad-hoc checks used while closing the Phase 12 legacy
items into repeatable commands:

  unit       Offline Go tests/build/gofmt for the fixes:
             - R-08  auth-opened breaker released on probe-confirmed recovery
             - outbox indexable claim + adaptive drain + observability
             - request_log transient-write retry compensation
  preflight  Read-only 211 checks before any live run:
             - active gateway version/build
             - new metrics registered (request_log retry, outbox counters)
             - outbox drain progress (two samples)
             - shared-PG diagnostics: listKeys query latency vs the gateway's
               5s timeout (over timeout = BLOCKED), plus WARN-only evidence for
               vacuum blockers, stuck autovacuum and table bloat
  live       Run the R-LIVE R-08 scenario on 211 after a PASS preflight and
             always run campaign_ctl.py env-down afterwards; reports the run
             directory, runner verdict, and recovery elapsed vs the expected
             window.
  all        unit -> preflight -> live
  deploy     Standard deploy-211.sh with a clean-worktree guard and PATH that
             includes docker (the non-interactive shell pitfall).

Exit codes: 0 = PASS, 1 = FAIL, 2 = BLOCKED (a measured live precondition is
violated, e.g. listKeys query over the 5s gateway timeout).

Usage (from anywhere):
  python3 -B docs/测试/04-gateway-parallel-high-pressure-20261221/runner/verify_fixes.py unit
  bash scripts/gateway-parallel-verify.sh verify-fixes preflight
  bash scripts/gateway-parallel-verify.sh verify-fixes live
"""
from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any

HERE = Path(__file__).resolve().parent
REPO_ROOT = HERE.parents[3]
REPORTS_ROOT = HERE.parent / "05-reports"
ROUTING_REPORTS = REPORTS_ROOT / "routing-reliability"

HOST_SSH = os.environ.get("VERIFY_SSH_HOST", "211")
HOST_GATEWAY = os.environ.get("VERIFY_GATEWAY_HOST", "192.168.31.211")
GATEWAY_PORTS = (8783, 8781, 8784)
PG_CONTAINER = "acc-pg17"
PG_DB = "llm_gateway"
RETRY_METRIC = "telemetry_request_log_retry_total"
RETRY_OUTCOMES = ("success", "dropped", "exhausted", "replaced")
OUTBOX_METRICS = (
    "request_journey_observation_outbox_claim_total",
    "request_journey_observation_outbox_ack_total",
    "request_journey_observation_outbox_claim_failure_total",
)
METRIC_GREP = (
    "telemetry_request_log_retry_total|"
    "request_journey_observation_outbox_(claim_total|ack_total|claim_failure_total)"
)
LIST_KEYS_TIMEOUT_MS = 5000.0
LIST_KEYS_EXPLAIN_SAMPLES = 3
DEFAULT_R08_WINDOW_SECONDS = 1080.0
EXIT_PASS, EXIT_FAIL, EXIT_BLOCKED = 0, 1, 2

GO_FILES_OUT_OF_FMT = (
    "domains/credential/breaker.go",
    "domains/credential/breaker_probe_recovery_test.go",
    "domains/credential/breaker_scope_test.go",
    "cmd/gateway/main.go",
    "cmd/gateway/auth_recovery_circuit_reset_guard_test.go",
    "domains/requestjourney/observation_outbox.go",
    "domains/requestjourney/observation_outbox_test.go",
    "domains/requestjourney/recorder_metrics.go",
    "domains/hooks/observability/telemetry/client.go",
    "domains/hooks/observability/telemetry/request_log_retry.go",
    "domains/hooks/observability/telemetry/request_log_retry_test.go",
)

_PROM_LINE_RE = re.compile(r"^([a-zA-Z_:][a-zA-Z0-9_:]*)(\{[^}]*\})?\s+(\S+)\s*$")
_RECOVERY_MS_RE = re.compile(r"Execution Time:\s*([0-9.]+)\s*ms")


# --------------------------------------------------------------------------
# Small pure helpers (unit-tested in test_verify_fixes.py)
# --------------------------------------------------------------------------
def parse_prometheus_lines(lines: list[str]) -> dict[str, float]:
    """Parse the subset of Prometheus text format used by the checks."""
    out: dict[str, float] = {}
    for raw in lines:
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        m = _PROM_LINE_RE.match(line)
        if not m:
            continue
        name, labels, value = m.group(1), m.group(2) or "", m.group(3)
        try:
            out[name + labels] = float(value)
        except ValueError:
            continue
    return out


def retry_metric_key(outcome: str) -> str:
    return f'{RETRY_METRIC}{{outcome="{outcome}"}}'


def evaluate_version(info: dict[str, Any], expect_sha: str | None = None) -> tuple[str, str]:
    version = str(info.get("version", "?"))
    sha = str(info.get("git_sha", ""))
    detail = (
        f"port={info.get('_port', '?')} version={version} "
        f"build_seq={info.get('build_seq', '?')} git_sha={sha} url={info.get('_url', '?')}"
    )
    if not expect_sha:
        return "INFO", detail
    want = expect_sha.strip().lower()
    got = sha.strip().lower()
    ok = bool(got) and (got.startswith(want) or want.startswith(got))
    return ("PASS" if ok else "FAIL"), detail + f" expected_sha={expect_sha}"


def evaluate_outbox_drain(
    first: dict[str, Any], second: dict[str, Any], interval_seconds: float
) -> tuple[str, str]:
    """Judge whether the outbox drainer is making progress between two samples."""
    d_rows = int(first["rows"]) - int(second["rows"])
    d_claim = int(second["claim_total"]) - int(first["claim_total"])
    d_ack = int(second["ack_total"]) - int(first["ack_total"])
    d_fail = int(second["claim_failure_total"]) - int(first["claim_failure_total"])
    rate = (d_ack / interval_seconds) if interval_seconds > 0 else 0.0
    net = f"-{d_rows}" if d_rows >= 0 else f"+{-d_rows}"
    detail = (
        f"rows {first['rows']}->{second['rows']} (net {net} in {interval_seconds:.0f}s, "
        f"ack_delta={d_ack} ~{rate:.1f}/s, claim_delta={d_claim}, "
        f"claim_failure_delta={d_fail})"
    )
    if d_fail > 0:
        return "FAIL", detail + " — outbox claim failures increasing"
    if int(first["rows"]) == 0:
        return "PASS", detail + " — outbox empty"
    if d_ack <= 0 and d_rows <= 0:
        return "FAIL", detail + " — backlog present but no drain progress"
    return "PASS", detail


def parse_list_keys_latencies_ms(explain_output: str) -> list[float]:
    values: list[float] = []
    for m in _RECOVERY_MS_RE.finditer(explain_output or ""):
        try:
            values.append(float(m.group(1)))
        except ValueError:
            continue
    return values


def parse_list_keys_latency_ms(explain_output: str) -> float | None:
    values = parse_list_keys_latencies_ms(explain_output)
    return values[0] if values else None


def parse_pipe_rows(output: str, columns: int) -> list[list[str]]:
    rows: list[list[str]] = []
    for line in (output or "").splitlines():
        line = line.strip()
        if not line:
            continue
        parts = line.split("|")
        if len(parts) < columns:
            continue
        rows.append(parts)
    return rows


def evaluate_pg_preflight(snapshot: dict[str, Any]) -> list[tuple[str, str, str]]:
    """Turn read-only PG diagnostics into PASS/WARN/FAIL/BLOCKED findings."""
    findings: list[tuple[str, str, str]] = []
    idle = snapshot.get("idle_blockers") or []
    stuck_av = snapshot.get("stuck_autovacuum") or []
    api_latency = snapshot.get("api_keys_latency_ms")
    api_latency_samples = snapshot.get("api_keys_latency_samples") or []
    sample_note = ""
    if api_latency_samples:
        sample_note = " [samples: " + ", ".join(f"{s:.0f}ms" for s in api_latency_samples) + "]"
    api_bytes = int(snapshot.get("api_keys_bytes") or 0)
    api_live = int(snapshot.get("api_keys_live") or 0)
    api_dead = int(snapshot.get("api_keys_dead") or 0)
    outbox_dead = int(snapshot.get("outbox_dead") or 0)
    outbox_bytes = int(snapshot.get("outbox_bytes") or 0)
    outbox_live = int(snapshot.get("outbox_live") or 0)

    for err in snapshot.get("query_errors") or []:
        findings.append(("FAIL", "pg_query_error", f"{err} — cannot verify preflight without diagnostics"))

    if api_latency is None:
        findings.append(("FAIL", "api_keys_latency", "could not measure listKeys EXPLAIN latency"))
    elif api_latency > LIST_KEYS_TIMEOUT_MS:
        findings.append(
            (
                "BLOCKED",
                "api_keys_latency",
                f"listKeys query max {api_latency:.0f}ms > {LIST_KEYS_TIMEOUT_MS:.0f}ms gateway timeout "
                f"(R-LIVE seed/GET /api/keys will return 503){sample_note}",
            )
        )
    else:
        findings.append(
            (
                "PASS",
                "api_keys_latency",
                f"listKeys query max {api_latency:.0f}ms (< {LIST_KEYS_TIMEOUT_MS:.0f}ms){sample_note}",
            )
        )

    if idle:
        sample = "; ".join(
            f"pid={r[0]} user={r[1]} age_s={r[2]}" for r in idle[:3]
        )
        findings.append(
            (
                "WARN",
                "vacuum_blocker",
                f"{len(idle)} idle-in-transaction session(s) > 1h hold backend_xmin and block vacuum "
                f"(maintenance/owner action; does not block R-LIVE by itself): {sample}",
            )
        )
    if stuck_av:
        sample = "; ".join(
            f"pid={r[0]} age_s={r[1]} wait={r[2]}/{r[3]}" for r in stuck_av[:3]
        )
        findings.append(
            (
                "WARN",
                "stuck_autovacuum",
                f"{len(stuck_av)} autovacuum worker(s) > 1h (maintenance/owner action): {sample}",
            )
        )

    if api_bytes > 0 and api_live > 0 and api_bytes / api_live > 64 * 1024 and api_bytes > 50 * 1024 * 1024:
        if api_dead > 10_000:
            cause = f"dead_tup={api_dead} awaiting vacuum"
        else:
            cause = f"dead_tup={api_dead} (space reusable; VACUUM does not shrink the file)"
        findings.append(
            (
                "WARN",
                "api_keys_bloat",
                f"api_keys size={api_bytes / (1024 * 1024):.0f}MiB for {api_live} live rows "
                f"({api_bytes / api_live / 1024:.0f}KiB/row, {cause})",
            )
        )
    elif api_bytes > 0 and api_live > 0:
        findings.append(("INFO", "api_keys_bloat", f"api_keys size={api_bytes / (1024 * 1024):.1f}MiB rows={api_live}"))

    if outbox_dead > 1_000_000:
        findings.append(
            (
                "WARN",
                "outbox_bloat",
                f"outbox size={outbox_bytes / (1024 * 1024):.0f}MiB live={outbox_live} "
                f"dead_est={outbox_dead} (drain scans bloated index until vacuum runs)",
            )
        )
    return findings


def summarize_r08_result(result: dict[str, Any], expected_window: float | None) -> dict[str, Any]:
    """Extract runner verdict, recovery elapsed, and window compliance."""
    recovery = (result.get("evidence") or {}).get("recovery") or {}
    elapsed = recovery.get("elapsed_seconds")
    failed_checks = [
        str(c.get("name", "?")) for c in (result.get("checks") or []) if c.get("status") == "FAIL"
    ]
    window_exceeded = bool(
        expected_window is not None and elapsed is not None and float(elapsed) > float(expected_window)
    )
    return {
        "status": result.get("status"),
        "elapsed_seconds": elapsed,
        "detected": recovery.get("detected"),
        "failed_checks": failed_checks,
        "window_exceeded": window_exceeded,
        "expected_window": expected_window,
    }


# --------------------------------------------------------------------------
# External command wrappers
# --------------------------------------------------------------------------
def say(status: str, name: str, detail: str) -> None:
    print(f"[{status}] {name}: {detail}", flush=True)


def ssh_run(command: str, input_text: str | None = None, timeout: int = 40) -> tuple[int, str, str]:
    args = ["ssh", "-o", "ConnectTimeout=8", "-o", "BatchMode=yes", HOST_SSH, command]
    try:
        cp = subprocess.run(
            args, input=input_text, capture_output=True, text=True, timeout=timeout
        )
        return cp.returncode, cp.stdout, cp.stderr
    except Exception as exc:  # noqa: BLE001
        return 255, "", f"{type(exc).__name__}: {exc}"


def http_get(url: str, timeout: float = 5.0) -> tuple[int, str]:
    req = urllib.request.Request(url, headers={"User-Agent": "verify-fixes/1.0"})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return int(resp.status), resp.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as exc:
        try:
            body = exc.read().decode("utf-8", "replace")
        except Exception:  # noqa: BLE001
            body = ""
        return int(exc.code), body
    except Exception:  # noqa: BLE001
        return 0, ""


def discover_gateway(fetch: Any = http_get) -> dict[str, Any] | None:
    found: list[dict[str, Any]] = []
    for port in GATEWAY_PORTS:
        url = f"http://{HOST_GATEWAY}:{port}"
        status, body = fetch(f"{url}/version")
        if status != 200 or not body:
            continue
        try:
            info = json.loads(body)
        except ValueError:
            continue
        if not isinstance(info, dict):
            continue
        info["_port"] = port
        info["_url"] = url
        found.append(info)
    if not found:
        return None
    found.sort(key=lambda i: (-int(i.get("build_seq") or 0), int(i["_port"])))
    return found[0]


def container_for_port(port: int, runner: Any = ssh_run) -> str | None:
    rc, out, _ = runner("docker ps --format '{{.Names}}|{{.Ports}}'")
    if rc != 0:
        return None
    for line in out.splitlines():
        if "|" not in line:
            continue
        name, ports = line.split("|", 1)
        if f":{port}->" in ports and ("llm-gateway" in name or "gateway" in name):
            return name.strip()
    return None


def fetch_metrics(container: str, port: int, runner: Any = ssh_run) -> dict[str, float] | None:
    """Return parsed metrics, ``{}`` when /metrics is reachable but lacks the
    grep'd series, or ``None`` when /metrics could not be read at all."""
    command = (
        f"T=$(docker exec {container} printenv LLM_GATEWAY_ADMIN_API_KEY); "
        f"curl -s -m 8 -w '\\n__HTTP__=%{{http_code}}\\n' -H \"Authorization: Bearer $T\" "
        f"http://127.0.0.1:{port}/metrics | grep -E '{METRIC_GREP}|__HTTP__='"
    )
    rc, out, _ = runner(command)
    if rc != 0 and not out:
        return None
    status = None
    metric_lines: list[str] = []
    for line in out.splitlines():
        stripped = line.strip()
        if stripped.startswith("__HTTP__="):
            status = stripped.split("=", 1)[1].strip()
        else:
            metric_lines.append(line)
    if status is not None and status != "200":
        return None
    parsed = parse_prometheus_lines(metric_lines)
    if status is None and not parsed:
        return None
    return parsed


def psql(sql: str, runner: Any = ssh_run, timeout: int = 40) -> tuple[int, str, str]:
    command = f"docker exec -i {PG_CONTAINER} psql -U postgres -d {PG_DB} -At -v ON_ERROR_STOP=1"
    return runner(command, input_text=sql, timeout=timeout)


def metric_value(metrics: dict[str, float], key: str) -> float:
    return float(metrics.get(key, 0.0))


def _go_env() -> dict[str, str]:
    env = os.environ.copy()
    extras = [p for p in ("/opt/homebrew/bin", "/usr/local/bin", "/usr/local/go/bin") if Path(p).is_dir()]
    current = env.get("PATH", "")
    env["PATH"] = ":".join(extras + ([current] if current else []))
    return env


# --------------------------------------------------------------------------
# Subcommands
# --------------------------------------------------------------------------
def cmd_unit(_args: argparse.Namespace) -> int:
    env = _go_env()
    go = shutil.which("go", path=env["PATH"])
    gofmt = shutil.which("gofmt", path=env["PATH"])
    if not go:
        say("FAIL", "go", "go binary not found in PATH")
        print("UNIT_RESULT=FAIL", flush=True)
        return EXIT_FAIL
    failures = 0
    with tempfile.TemporaryDirectory(prefix="verify-fixes-") as tmp:
        steps: list[tuple[str, list[str]]] = [
            (
                "go test credential+requestjourney+telemetry",
                [go, "test", "./domains/credential/", "./domains/requestjourney/",
                 "./domains/hooks/observability/telemetry/", "-count=1"],
            ),
            (
                "go test cmd/gateway auth-breaker guards",
                [go, "test", "./cmd/gateway/", "-run",
                 "TestQuotaRecoveryResetsQuarantinedBreaker|TestAuthProbeRecoveryResetsAuthOpenedBreaker",
                 "-count=1"],
            ),
            (
                "go test -race requestjourney outbox",
                [go, "test", "-race", "./domains/requestjourney/", "-run", "ObservationOutbox", "-count=1"],
            ),
            (
                "go test -race telemetry request_log retry",
                [go, "test", "-race", "./domains/hooks/observability/telemetry/", "-run", "Retry", "-count=1"],
            ),
            ("go build cmd/gateway", [go, "build", "-o", str(Path(tmp) / "gateway"), "./cmd/gateway/"]),
        ]
        for name, cmd in steps:
            started = time.time()
            cp = subprocess.run(cmd, cwd=str(REPO_ROOT), env=env, capture_output=True, text=True)
            elapsed = time.time() - started
            if cp.returncode == 0:
                say("PASS", name, f"rc=0 ({elapsed:.1f}s)")
            else:
                failures += 1
                say("FAIL", name, f"rc={cp.returncode} ({elapsed:.1f}s)")
                tail = ((cp.stdout or "") + "\n" + (cp.stderr or "")).strip().splitlines()[-15:]
                for line in tail:
                    print("    " + line, flush=True)

        if gofmt:
            missing = [f for f in GO_FILES_OUT_OF_FMT if not (REPO_ROOT / f).is_file()]
            if missing:
                say("WARN", "gofmt", f"files missing from tree: {missing}")
            else:
                cp = subprocess.run(
                    [gofmt, "-l", *GO_FILES_OUT_OF_FMT],
                    cwd=str(REPO_ROOT), env=env, capture_output=True, text=True,
                )
                dirty = [ln for ln in cp.stdout.splitlines() if ln.strip()]
                if cp.returncode != 0 or dirty:
                    failures += 1
                    say("FAIL", "gofmt", f"needs formatting: {dirty or cp.stderr.strip()}")
                else:
                    say("PASS", "gofmt", f"{len(GO_FILES_OUT_OF_FMT)} owned files clean")
        else:
            say("FAIL", "gofmt", "gofmt binary not found in PATH")
            failures += 1

    print(f"UNIT_RESULT={'PASS' if failures == 0 else 'FAIL'}", flush=True)
    return EXIT_PASS if failures == 0 else EXIT_FAIL


def _collect_pg_snapshot() -> dict[str, Any]:
    snapshot: dict[str, Any] = {
        "idle_blockers": [],
        "stuck_autovacuum": [],
        "api_keys_bytes": 0,
        "api_keys_live": 0,
        "api_keys_dead": 0,
        "api_keys_latency_ms": None,
        "api_keys_latency_samples": [],
        "outbox_bytes": 0,
        "outbox_live": 0,
        "outbox_dead": 0,
        "query_errors": [],
    }
    idle_sql = (
        "SELECT pid||'|'||coalesce(usename,'')||'|'||"
        "coalesce(round(extract(epoch from now()-xact_start))::bigint::text,'0')||'|'||"
        "coalesce(left(regexp_replace(query,E'\\n',' ','g'),60),'') "
        "FROM pg_stat_activity WHERE state='idle in transaction' "
        "AND xact_start IS NOT NULL AND now()-xact_start > interval '1 hour' "
        "ORDER BY xact_start LIMIT 5;"
    )
    rc, out, err = psql(idle_sql)
    if rc == 0:
        snapshot["idle_blockers"] = parse_pipe_rows(out, 3)
    else:
        snapshot["query_errors"].append(f"idle_blockers: {err[:120]}")

    av_sql = (
        "SELECT pid||'|'||coalesce(round(extract(epoch from now()-xact_start))::bigint::text,'0')||'|'||"
        "coalesce(wait_event_type,'')||'|'||coalesce(wait_event,'')||'|'||coalesce(left(query,60),'') "
        "FROM pg_stat_activity WHERE query ILIKE 'autovacuum%' "
        "AND xact_start IS NOT NULL AND now()-xact_start > interval '1 hour' LIMIT 5;"
    )
    rc, out, err = psql(av_sql)
    if rc == 0:
        snapshot["stuck_autovacuum"] = parse_pipe_rows(out, 4)
    else:
        snapshot["query_errors"].append(f"stuck_autovacuum: {err[:120]}")

    api_sql = (
        "SELECT pg_relation_size('api_keys')||'|'||(SELECT count(*) FROM api_keys)||'|'||"
        "coalesce((SELECT n_dead_tup FROM pg_stat_user_tables WHERE relname='api_keys'),0);"
    )
    rc, out, err = psql(api_sql)
    if rc == 0:
        rows = parse_pipe_rows(out, 2)
        if rows:
            try:
                snapshot["api_keys_bytes"] = int(rows[0][0])
                snapshot["api_keys_live"] = int(rows[0][1])
                if len(rows[0]) >= 3:
                    snapshot["api_keys_dead"] = int(rows[0][2])
            except ValueError:
                pass
    else:
        snapshot["query_errors"].append(f"api_keys: {err[:120]}")

    outbox_sql = (
        "SELECT pg_relation_size('request_journey_observation_outbox')||'|'||count(*)||'|'||"
        "coalesce((SELECT n_dead_tup FROM pg_stat_user_tables "
        "WHERE relname='request_journey_observation_outbox'),0) "
        "FROM request_journey_observation_outbox;"
    )
    rc, out, err = psql(outbox_sql, timeout=60)
    if rc == 0:
        rows = parse_pipe_rows(out, 3)
        if rows:
            try:
                snapshot["outbox_bytes"] = int(rows[0][0])
                snapshot["outbox_live"] = int(rows[0][1])
                snapshot["outbox_dead"] = int(rows[0][2])
            except ValueError:
                pass
    else:
        snapshot["query_errors"].append(f"outbox: {err[:120]}")

    # Mirrors the real admin/keys.go listKeys SELECT list + WHERE/ORDER BY so
    # the measured latency reflects the seed/GET /api/keys path (the deployed
    # gateway wraps it in a 5s context). Three EXPLAIN ANALYZE runs in one
    # session: the max is used because a bloated heap can flip plans between
    # runs (observed 566ms vs 5570ms for the same query).
    explain_sql = (
        "PREPARE vf_klist(text,text,text,bool) AS "
        "SELECT ak.id, ak.key_prefix, ak.owner_user, ak.enabled, "
        "COALESCE(ak.status, 'active') AS status, ak.expires_at, "
        "ak.budget_usd::float8, ak.rate_limit_rpm, app.code AS application_code, "
        "COALESCE(ak.is_system, FALSE) AS is_system, "
        "COALESCE(ak.default_client_profile, app.default_client_profile), "
        "ak.last_used_at, ak.remark, ak.total_requests, ak.total_prompt_tokens, "
        "ak.total_completion_tokens, COALESCE(ak.total_cost_usd, 0)::float8, "
        "ak.last_request_at, ak.tenant_id, ak.key_alias, ak.created_at, "
        "COALESCE(ak.capabilities, '[]'::jsonb) "
        "FROM api_keys ak JOIN applications app ON app.id = ak.application_id "
        "WHERE ($1 = '' OR app.code = $1) AND ($2 = '' OR ak.tenant_id = $2) "
        "AND ($3 = '' OR ak.owner_user = $3) "
        "AND ($4 OR COALESCE(ak.status, 'active') <> 'revoked') ORDER BY ak.id DESC;\n"
        + (
            "EXPLAIN (ANALYZE) EXECUTE vf_klist('', 'gwload-tenant-01', 'gwload-u-01-a-1', false);\n"
            * LIST_KEYS_EXPLAIN_SAMPLES
        )
    )
    rc, out, err = psql(explain_sql, timeout=180)
    if rc != 0:
        snapshot["query_errors"].append(f"list_keys_latency: {err[:120]}")
    else:
        samples = parse_list_keys_latencies_ms(out)
        if len(samples) < LIST_KEYS_EXPLAIN_SAMPLES:
            snapshot["query_errors"].append(
                f"list_keys_latency: expected {LIST_KEYS_EXPLAIN_SAMPLES} EXPLAIN samples, "
                f"got {len(samples)}"
            )
        else:
            snapshot["api_keys_latency_samples"] = samples
            snapshot["api_keys_latency_ms"] = max(samples)
    return snapshot


def _outbox_sample(container: str, port: int) -> dict[str, Any] | None:
    metrics = fetch_metrics(container, port)
    if metrics is None:
        return None
    rc, out, _ = psql("SELECT count(*) FROM request_journey_observation_outbox;", timeout=60)
    if rc != 0:
        return None
    try:
        rows = int(out.strip().splitlines()[-1])
    except (ValueError, IndexError):
        return None
    return {
        "rows": rows,
        "claim_total": int(metric_value(metrics, "request_journey_observation_outbox_claim_total")),
        "ack_total": int(metric_value(metrics, "request_journey_observation_outbox_ack_total")),
        "claim_failure_total": int(
            metric_value(metrics, "request_journey_observation_outbox_claim_failure_total")
        ),
    }


def cmd_preflight(args: argparse.Namespace) -> int:
    fails = 0
    blocked = 0

    info = discover_gateway()
    if info is None:
        say("FAIL", "gateway", f"no healthy gateway on {HOST_GATEWAY}:{GATEWAY_PORTS}")
        print("PREFLIGHT_RESULT=FAIL", flush=True)
        return EXIT_FAIL
    status, detail = evaluate_version(info, getattr(args, "expect_sha", None))
    say(status, "gateway_version", detail)
    if status == "FAIL":
        fails += 1

    port = int(info["_port"])
    container = container_for_port(port)
    if not container:
        say("FAIL", "container", f"no llm-gateway container found mapping port {port}")
        print("PREFLIGHT_RESULT=FAIL", flush=True)
        return EXIT_FAIL
    say("PASS", "container", f"{container} serves port {port}")

    metrics = fetch_metrics(container, port)
    if metrics is None:
        say("FAIL", "metrics", "could not read /metrics with admin token (HTTP error/timeout)")
        fails += 1
    else:
        missing_retry = [o for o in RETRY_OUTCOMES if retry_metric_key(o) not in metrics]
        if missing_retry:
            say("FAIL", "request_log_retry_metric",
                f"missing outcomes {missing_retry} — deployed build lacks request_log retry compensation")
            fails += 1
        else:
            say("PASS", "request_log_retry_metric",
                "all 4 outcome series registered: " + ", ".join(
                    f"{o}={metric_value(metrics, retry_metric_key(o)):.0f}" for o in RETRY_OUTCOMES
                ))
        missing_outbox = [m for m in OUTBOX_METRICS if m not in metrics]
        if missing_outbox:
            say("FAIL", "outbox_metrics", f"missing metrics: {missing_outbox}")
            fails += 1
        else:
            say("PASS", "outbox_metrics", "claim/ack/claim_failure counters present")

    sample_seconds = max(1, int(getattr(args, "sample_seconds", 15)))
    first = _outbox_sample(container, port)
    if first is None:
        say("FAIL", "outbox_drain", "could not read outbox sample metrics/row count")
        fails += 1
    else:
        time.sleep(sample_seconds)
        second = _outbox_sample(container, port)
        if second is None:
            say("FAIL", "outbox_drain", "could not read second outbox sample")
            fails += 1
        else:
            status, detail = evaluate_outbox_drain(first, second, float(sample_seconds))
            say(status, "outbox_drain", detail)
            if status == "FAIL":
                fails += 1

    snapshot = _collect_pg_snapshot()
    findings = evaluate_pg_preflight(snapshot)
    for status, name, detail in findings:
        say(status, name, detail)
        if status == "FAIL":
            fails += 1
        elif status == "BLOCKED":
            blocked += 1

    if fails:
        result = "FAIL"
    elif blocked:
        result = "BLOCKED"
    else:
        result = "PASS"
    print(f"PREFLIGHT_RESULT={result} (fail={fails}, blocked={blocked})", flush=True)
    if fails:
        return EXIT_FAIL
    if blocked:
        return EXIT_BLOCKED
    return EXIT_PASS


def _run_env_down(env: dict[str, str]) -> None:
    cmd = [sys.executable, "-B", str(HERE / "campaign_ctl.py"), "env-down"]
    cp = subprocess.run(cmd, cwd=str(HERE), env=env, capture_output=True, text=True, timeout=240)
    if cp.returncode == 0:
        say("PASS", "env_down", "mock pool stopped / keys file cleaned")
    else:
        say("WARN", "env_down", f"rc={cp.returncode}: {((cp.stderr or '') + (cp.stdout or ''))[-200:].strip()}")


def cmd_live(args: argparse.Namespace) -> int:
    if not getattr(args, "skip_preflight", False):
        rc = cmd_preflight(args)
        if rc != EXIT_PASS:
            label = "BLOCKED" if rc == EXIT_BLOCKED else "FAIL"
            print(f"LIVE_ABORTED: preflight={label} — fix the blocker before running R-08", flush=True)
            return rc
    else:
        say("WARN", "preflight", "skipped by --skip-preflight")

    env = os.environ.copy()
    env["GWLOAD_TARGET"] = "existing211"
    env["GWLOAD_ENV_APPROVED"] = "1"
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    env["PATH"] = _go_env()["PATH"]

    before = {p.name for p in ROUTING_REPORTS.iterdir() if p.is_dir()} if ROUTING_REPORTS.is_dir() else set()
    cmd = [sys.executable, "-u", "-B", str(HERE / "routing_reliability.py"),
           "--scenario", "R-08-auth-401"]
    say("INFO", "r08", f"running: GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 {' '.join(cmd)}")
    rr_rc = 1
    try:
        cp = subprocess.run(cmd, cwd=str(HERE), env=env)
        rr_rc = cp.returncode
    except KeyboardInterrupt:
        say("WARN", "r08", "interrupted")
    finally:
        if not getattr(args, "keep_env", False):
            _run_env_down(env)
        else:
            say("WARN", "env_down", "skipped by --keep-env (run env-down manually)")

    after_dirs = sorted(
        (p for p in ROUTING_REPORTS.iterdir() if p.is_dir() and p.name not in before),
        key=lambda p: p.stat().st_mtime,
    ) if ROUTING_REPORTS.is_dir() else []
    if not after_dirs:
        say("FAIL", "r08", f"runner rc={rr_rc} produced no new run directory (seed/env failure — see output above)")
        print("LIVE_RESULT=FAIL", flush=True)
        return EXIT_FAIL
    run_dir = after_dirs[-1]
    result_path = run_dir / "R-08-auth-401" / "result.json"
    if not result_path.is_file():
        say("FAIL", "r08", f"runner rc={rr_rc} run={run_dir.name} missing {result_path.name}")
        print("LIVE_RESULT=FAIL", flush=True)
        return EXIT_FAIL
    result = json.loads(result_path.read_text(encoding="utf-8"))
    window = getattr(args, "expect_window_seconds", DEFAULT_R08_WINDOW_SECONDS)
    summary = summarize_r08_result(result, window)
    say("INFO", "r08_result", f"run={run_dir} status={summary['status']} "
        f"recovery_elapsed_s={summary['elapsed_seconds']} detected={summary['detected']} "
        f"expected_window_s={window} window_exceeded={summary['window_exceeded']} "
        f"failed_checks={summary['failed_checks']}")
    ok = rr_rc == 0 and summary["status"] == "PASS" and not summary["window_exceeded"]
    if summary["window_exceeded"]:
        say("FAIL", "r08_window",
            f"recovery elapsed {summary['elapsed_seconds']}s > {window}s (Phase 12 acceptance window)")
    if summary["failed_checks"]:
        say("FAIL", "r08_checks", f"failed: {summary['failed_checks']}")
    say("PASS" if ok else "FAIL", "r08", f"runner_rc={rr_rc} status={summary['status']}")
    print(f"LIVE_RESULT={'PASS' if ok else 'FAIL'}", flush=True)
    return EXIT_PASS if ok else EXIT_FAIL


def cmd_deploy(args: argparse.Namespace) -> int:
    env = _go_env()
    env["DD_SSH_TARGET"] = "211"
    cp = subprocess.run(["git", "status", "--porcelain"], cwd=str(REPO_ROOT),
                        capture_output=True, text=True)
    dirty = [ln for ln in cp.stdout.splitlines() if ln.strip()]
    if dirty and not getattr(args, "allow_dirty", False):
        say("FAIL", "deploy", f"worktree dirty ({len(dirty)} paths); deploy builds the current tree — "
            "commit/stash or use a clean worktree (or pass --allow-dirty)")
        for line in dirty[:10]:
            print("    " + line, flush=True)
        return EXIT_FAIL
    bash = shutil.which("bash", path=env["PATH"]) or "/bin/bash"
    cmd = [bash, str(REPO_ROOT / "scripts" / "deploy-211.sh")]
    say("INFO", "deploy", f"DD_SSH_TARGET=211 {bash} scripts/deploy-211.sh")
    cp = subprocess.run(cmd, cwd=str(REPO_ROOT), env=env)
    say("PASS" if cp.returncode == 0 else "FAIL", "deploy", f"rc={cp.returncode}")
    return EXIT_PASS if cp.returncode == 0 else EXIT_FAIL


def cmd_all(args: argparse.Namespace) -> int:
    rc = cmd_unit(args)
    if rc != EXIT_PASS:
        print("ALL_RESULT=FAIL (unit failed)", flush=True)
        return rc
    rc = cmd_preflight(args)
    if rc != EXIT_PASS:
        label = "BLOCKED" if rc == EXIT_BLOCKED else "FAIL"
        print(f"ALL_RESULT={label} (preflight stopped live run)", flush=True)
        return rc
    args.skip_preflight = True
    rc = cmd_live(args)
    print(f"ALL_RESULT={'PASS' if rc == EXIT_PASS else 'FAIL'}", flush=True)
    return rc


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="verify_fixes.py",
        description="Solidified verification for Phase 12/13 fixes (R-08, outbox drain, request_log retry).",
        epilog="Exit codes: 0=PASS, 1=FAIL, 2=BLOCKED (environment/maintenance blocker).",
    )
    sub = parser.add_subparsers(dest="command")
    common = argparse.ArgumentParser(add_help=False)
    common.add_argument("--expect-sha", default=os.environ.get("VERIFY_EXPECT_SHA"),
                        help="expected deployed git_sha prefix (default: $VERIFY_EXPECT_SHA)")
    common.add_argument("--sample-seconds", type=int, default=15,
                        help="outbox drain sampling interval in preflight (default 15)")

    sub.add_parser("unit", help="run offline Go tests/build/gofmt for the fixes")

    p_pre = sub.add_parser("preflight", parents=[common],
                           help="read-only 211 checks: version, metrics, outbox drain, PG blockers")
    p_pre.set_defaults(func=cmd_preflight)

    p_live = sub.add_parser("live", parents=[common],
                            help="run R-LIVE R-08 on 211 (runs preflight first, env-down always)")
    p_live.add_argument("--skip-preflight", action="store_true", help="do not run preflight first")
    p_live.add_argument("--keep-env", action="store_true", help="do not run env-down after the scenario")
    p_live.add_argument("--expect-window-seconds", type=float, default=DEFAULT_R08_WINDOW_SECONDS,
                        help=f"R-08 recovery acceptance window in seconds (default {DEFAULT_R08_WINDOW_SECONDS:.0f})")
    p_live.set_defaults(func=cmd_live)

    p_all = sub.add_parser("all", parents=[common],
                           help="unit -> preflight -> live (stops on FAIL/BLOCKED)")
    p_all.add_argument("--keep-env", action="store_true", help="do not run env-down after the scenario")
    p_all.add_argument("--expect-window-seconds", type=float, default=DEFAULT_R08_WINDOW_SECONDS)
    p_all.set_defaults(func=cmd_all)

    p_dep = sub.add_parser("deploy", help="standard deploy-211.sh with clean-tree guard and PATH fix")
    p_dep.add_argument("--allow-dirty", action="store_true", help="allow deploying a dirty tree")
    p_dep.set_defaults(func=cmd_deploy)

    unit_parser = sub.choices.get("unit")
    if unit_parser is not None:
        unit_parser.set_defaults(func=cmd_unit)
        unit_parser.add_argument("--expect-sha", default=argparse.SUPPRESS)
        unit_parser.add_argument("--sample-seconds", type=int, default=argparse.SUPPRESS)
    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    if not getattr(args, "func", None):
        args = parser.parse_args(["unit"] + list(argv or []))
    return int(args.func(args))


if __name__ == "__main__":
    sys.exit(main())
