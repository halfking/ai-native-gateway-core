#!/usr/bin/env python3
"""Campaign orchestrator with CI-style modes and explicit approval gates.

Modes:
  preflight  offline checks (L0 PASS evidence, model/identity/compose guards)
  plan       offline execution plan for smoke/ci/full
  env-up     start mock pool on .30 and isolated compose stack on .211 (approval)
  env-down   stop the isolated stack and mock pool (approval)
  seed       seed isolated DB identities and admin-API providers/keys (approval)
  run        execute smoke or full campaign phases (approval)
  report     aggregate round summaries into campaign report (offline)
  ci         preflight -> plan -> [requires approval] env-up/seed/run/teardown/report
  pipeline   [requires approval] smoke gate -> full, retrying infra failures only
             (bounded attempts; archives per-run summaries under 05-reports/runs/)
"""
from __future__ import annotations

import argparse
import contextlib
import copy
import datetime as dt
import fcntl
import hashlib
import json
import os
import re
import socket
import stat
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))
sys.dont_write_bytecode = True
import campaign_lib as lib  # noqa: E402
import reconcile  # noqa: E402
import seed_campaign  # noqa: E402

RUNNER_DIR = Path(__file__).resolve().parent
CAMPAIGN_DIR = RUNNER_DIR.parent
REPORTS_DIR = CAMPAIGN_DIR / "05-reports"
ROUNDS_DIR = REPORTS_DIR / "rounds"
L0_GATE = REPORTS_DIR / "l0-gate.json"
COMPOSE_DIR = CAMPAIGN_DIR / "03-env-deploy"
COMPOSE_FILE = COMPOSE_DIR / "compose.gateway-isolated.yml"
IDENTITY_MATRIX = CAMPAIGN_DIR / "02-test-data" / "seeds" / "identity-matrix.json"
MODEL_REGISTRY = CAMPAIGN_DIR / "02-test-data" / "seeds" / "model-registry.json"
REMOTE_CONFIG_DIR = "/tmp/gwload-config-20261221"
REMOTE_RUNNER_DIR = "/tmp/gwload-runner-20261221"
REMOTE_SRC_DIR = "/tmp/gwload-src-20261221"
EXIT_APPROVAL = 10
EXIT_UNKNOWN = 3
L0_INVENTORY_SCRIPT = RUNNER_DIR / "l0_inventory.py"
L0_GATE_SCRIPT = RUNNER_DIR / "l0_gate.py"
GATEWAY_IMAGE = "gw-loadtest-gateway:20261221"
EXISTING_ADMIN_ENV = Path.home() / ".llm-gateway-211.env"
EXISTING_REQUIRED_OBJECTS = (
    "tenants",
    "organizations",
    "users",
    "api_keys",
    "providers",
    "credentials",
    "provider_models",
    "tenant_credit_wallets",
    "org_credit_wallets",
    "user_credit_wallets",
    "credit_ledger",
    "credit_ledger_hot",
    "billing_retry_queue",
    "settings_kv",
    "tenant_settings_kv",
    "request_logs_with_current_month",
    "session_turns_with_current_month",
    # Tables touched by seed cleanup / URSM view warmup; missing any of these
    # would fail later in seed instead of failing fast at preflight/env-up.
    "credential_probe_queue",
    "node_probe_state",
    "model_probe_state",
)
MOCK_ROLES = lib.MOCK_ROLES
HEALTHY_PROFILE = {
    "mode": "healthy",
    "latency_distribution": "uniform",
    "latency_min_ms": 20,
    "latency_max_ms": 120,
    "concurrency_limit": 0,
    "rpm_limit": 0,
    "token_quota_total": 0,
    "token_quota_window_seconds": 0,
    # Explicit defaults: set_profile only updates provided keys, so a prior
    # scenario's server_error_rate / slow_latency_* would otherwise persist.
    "server_error_rate": 0.5,
    "slow_latency_min_ms": 5000,
    "slow_latency_max_ms": 30000,
}

REQUIRED_ENV_KEYS = [
    "CAMPAIGN_ID",
    "GW_LOAD_MODEL_PREFIX",
    "POSTGRES_DB",
    "POSTGRES_USER",
    "POSTGRES_PASSWORD",
    "REDIS_PASSWORD",
    "LLM_GATEWAY_SECRET_KEY",
    "LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY",
    "LLM_GATEWAY_JWT_SECRET",
    "LLM_GATEWAY_ADMIN_API_KEY",
    "LLM_GATEWAY_SEED_ADMIN_PASSWORD",
    "GW_LOAD_GATEWAY_PORT",
    "GW_LOAD_PG_PORT",
    "GW_LOAD_REDIS_PORT",
    "GW_LOAD_MOCK_BASE",
]
SECRET_ENV_KEYS = {
    "POSTGRES_PASSWORD",
    "REDIS_PASSWORD",
    "LLM_GATEWAY_SECRET_KEY",
    "LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY",
    "LLM_GATEWAY_JWT_SECRET",
    "LLM_GATEWAY_ADMIN_API_KEY",
    "LLM_GATEWAY_SEED_ADMIN_PASSWORD",
}


def now_utc() -> str:
    return dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def write_json(path: Path, data: Any) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def run_cmd(args: list[str], input_text: str | None = None, timeout: int = 60,
            env: dict[str, str] | None = None) -> tuple[int, str, str]:
    proc = subprocess.run(
        args,
        input=input_text,
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        timeout=timeout,
        env=env,
    )
    return proc.returncode, proc.stdout, proc.stderr


def ssh_run(host: str, command: str, input_text: str | None = None,
            timeout: int = 60) -> tuple[int, str, str]:
    return run_cmd(
        [
            "ssh",
            "-o", "BatchMode=yes",
            "-o", "ConnectTimeout=8",
            # Keep long L4 (2h) / L6 (6h) runner invocations alive across idle
            # periods and transient packet loss on the LAN.
            "-o", "ServerAliveInterval=30",
            "-o", "ServerAliveCountMax=6",
            host,
            command,
        ],
        input_text=input_text,
        timeout=timeout,
    )


def scp_file(host: str, local: Path, remote: str) -> None:
    rc, out, err = run_cmd(
        ["scp", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", str(local), f"{host}:{remote}"],
        timeout=60,
    )
    if rc != 0:
        raise RuntimeError(f"scp {local.name} failed: {err or out}")


def parse_env_file(path: Path) -> dict[str, str]:
    if not path.exists():
        raise lib.CampaignGuardError(f"env file missing: {path}")
    mode = stat.S_IMODE(path.stat().st_mode)
    if mode & 0o077:
        raise lib.CampaignGuardError(f"env file permissions too broad: {oct(mode)} (want 0600)")
    values: dict[str, str] = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, value = line.split("=", 1)
        values[key.strip()] = value.strip()
    missing = [key for key in REQUIRED_ENV_KEYS if not values.get(key)]
    if missing:
        raise lib.CampaignGuardError(f"env file missing keys: {','.join(missing)}")
    if values["CAMPAIGN_ID"] != lib.CAMPAIGN_ID:
        raise lib.CampaignGuardError("env CAMPAIGN_ID mismatch")
    if values["GW_LOAD_MODEL_PREFIX"] != lib.MODEL_PREFIX:
        raise lib.CampaignGuardError("env model prefix mismatch")
    if values["POSTGRES_DB"] != lib.TEST_DB_NAME:
        raise lib.CampaignGuardError("env POSTGRES_DB must be the isolated _test database")
    if values["GW_LOAD_GATEWAY_PORT"] != str(lib.GATEWAY_PORT):
        raise lib.CampaignGuardError("env gateway port mismatch")
    if values["GW_LOAD_PG_PORT"] != "15434" or values["GW_LOAD_REDIS_PORT"] != "16384":
        raise lib.CampaignGuardError("env isolated data port mismatch")
    if values["GW_LOAD_MOCK_BASE"] != "http://gw-loadtest-egress-proxy:19080":
        raise lib.CampaignGuardError("env mock base must use the egress proxy")
    for key in SECRET_ENV_KEYS:
        value = values[key]
        if "<" in value or "GENERATE_IN_SECRET_STORE" in value or value.lower() in ("changeme", "replace"):
            raise lib.CampaignGuardError(f"env secret placeholder not replaced: {key}")
    return values


def resolve_env_file(args: argparse.Namespace) -> Path:
    raw = getattr(args, "env_file", "") or os.environ.get("GWLOAD_ENV_FILE", "")
    if not raw:
        raise lib.CampaignGuardError("protected env file path required via --env-file or GWLOAD_ENV_FILE")
    return Path(raw)


def read_existing_admin_password(path: Path | None = None) -> str:
    """Read DD_ADMIN_PASSWORD from the protected 211 env file without logging it."""
    path = path or EXISTING_ADMIN_ENV
    if path.is_symlink():
        raise lib.CampaignGuardError(f"admin env file must not be a symlink: {path}")
    if not path.is_file():
        raise lib.CampaignGuardError(f"admin env file missing: {path}")
    mode = stat.S_IMODE(path.stat().st_mode)
    if mode & 0o077:
        raise lib.CampaignGuardError(f"admin env file permissions too broad: {oct(mode)} (want 0600)")
    values: dict[str, str] = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, value = line.split("=", 1)
        values[key.strip()] = value.strip()
    password = values.get("DD_ADMIN_PASSWORD", "")
    if not password:
        raise lib.CampaignGuardError("DD_ADMIN_PASSWORD missing in admin env file")
    if "<" in password or password.lower() in ("changeme", "replace"):
        raise lib.CampaignGuardError("DD_ADMIN_PASSWORD placeholder not replaced")
    return password


def login_admin_token(base_url: str, password: str, timeout: int = 15) -> str:
    """Exchange the admin password for a JWT; never prints or returns it to callers."""
    url = lib.validate_gateway_url(base_url).rstrip("/") + "/api/auth/token"
    body = json.dumps({"username": "admin", "password": password}).encode("utf-8")
    req = urllib.request.Request(url, data=body, method="POST")
    req.add_header("Content-Type", "application/json")
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8", errors="replace")
            status = resp.status
    except urllib.error.HTTPError as exc:
        raise RuntimeError(f"admin login failed status={exc.code}") from exc
    except OSError as exc:
        raise RuntimeError(f"admin login request failed: {type(exc).__name__}") from exc
    if status != 200:
        raise RuntimeError(f"admin login failed status={status}")
    try:
        data = json.loads(raw)
    except json.JSONDecodeError as exc:
        raise RuntimeError("admin login response invalid JSON") from exc
    token = ""
    if isinstance(data, dict):
        token = str(data.get("access_token") or "")
        if not token and isinstance(data.get("data"), dict):
            token = str(data["data"].get("access_token") or "")
    if not token:
        raise RuntimeError("admin login response missing access_token")
    return token


def discover_existing_gateway_url(runner: Any = None) -> str:
    """Detect the active 211 gateway port (8781/8783/8784) without hardcoding it."""
    runner = runner or ssh_run
    configured: list[int] = []
    rc, out, err = runner(
        lib.HOST_GATEWAY,
        "grep -n -A6 'upstream ns_llm_gateway_upstream' "
        "/etc/nginx/conf.d/ns-gateway-211.conf || true",
    )
    if rc == 0 and out:
        for match in re.finditer(r"server\s+(?:127\.0\.0\.1|localhost):(\d+)", out):
            port = int(match.group(1))
            if port in lib.EXISTING_211_GATEWAY_PORTS and port not in configured:
                configured.append(port)
    candidates = configured + [
        port for port in (8783, 8781, 8784) if port not in configured
    ]
    checked: list[str] = []
    for port in candidates:
        url = f"http://{lib.HOST_GATEWAY}:{port}"
        rc, out, err = runner(
            lib.HOST_CLIENT,
            f"curl -fsS --max-time 3 {url}/healthz",
        )
        checked.append(f"{port}:{rc}")
        if rc == 0:
            return lib.validate_gateway_url(url)
    raise lib.CampaignGuardError(
        "no healthy existing 211 gateway port among 8781/8783/8784 "
        f"(checked={','.join(checked)})"
    )


def existing_schema_check(runner: Any = None) -> tuple[bool, str]:
    """Read-only check that the live llm_gateway database has all campaign tables/views."""
    runner = runner or ssh_run
    names = ",".join(f"'{name}'" for name in EXISTING_REQUIRED_OBJECTS)
    sql = (
        "SELECT count(*) FROM information_schema.tables "
        f"WHERE table_schema = 'public' AND table_name IN ({names})"
    )
    command = (
        f"docker exec {lib.EXISTING_211_PG_CONTAINER} psql -U {lib.EXISTING_211_PG_USER} "
        f"-d {lib.EXISTING_211_DB_NAME} -Atc \"{sql}\""
    )
    rc, out, err = runner(lib.HOST_GATEWAY, command)
    if rc != 0:
        return False, (err or out).strip()[:200]
    lines = [line.strip() for line in out.splitlines() if line.strip()]
    try:
        found = int(lines[-1]) if lines else -1
    except ValueError:
        return False, f"unexpected psql output: {out.strip()[:120]}"
    expected = len(EXISTING_REQUIRED_OBJECTS)
    if found != expected:
        return False, f"schema objects {found}/{expected} on {lib.EXISTING_211_DB_NAME}"
    return True, f"schema objects {found}/{expected} on {lib.EXISTING_211_DB_NAME}"


def mock_pool(*args: str, timeout: int = 180, attempts: int = 4) -> dict[str, Any]:
    """Invoke mock_pool.py with bounded retry on transient transport failures.

    Guard failures (rc=2) and approval failures (rc=3) are deterministic and
    are never retried. Timeouts, rc=1 mock/SSH errors and malformed JSON are
    retried with a capped backoff; all mock operations are idempotent or
    read-only. 2026-12-25: raised from 2 to 4 attempts with backoff because
    host .30 intermittently failed the SSH banner exchange under load, which
    previously dropped step mock snapshots (fault_evidence UNKNOWN) and left
    the L6 rotation slot thread dead (L7 skipped inline).
    """
    last_error = ""
    for attempt in range(1, max(1, attempts) + 1):
        try:
            rc, out, err = run_cmd(
                [sys.executable, "-B", str(RUNNER_DIR / "mock_pool.py"), *args],
                timeout=timeout,
                env=os.environ.copy(),
            )
        except subprocess.TimeoutExpired as exc:
            last_error = f"timed out after {timeout}s"
            if attempt < attempts:
                time.sleep(min(3.0, 1.0 * attempt))
                continue
            raise RuntimeError(
                f"mock_pool {' '.join(args)} failed: {last_error}"
            ) from exc
        if rc == 0:
            try:
                return json.loads(out)
            except json.JSONDecodeError as exc:
                last_error = f"invalid JSON: {str(exc)[:200]}"
                if attempt < attempts:
                    time.sleep(min(3.0, 1.0 * attempt))
                    continue
                raise RuntimeError(
                    f"mock_pool {' '.join(args)} failed: {last_error}"
                ) from exc
        last_error = f"rc={rc}: {err.strip() or out.strip()}"
        if rc == 1 and attempt < attempts:
            time.sleep(min(3.0, 1.0 * attempt))
            continue
        raise RuntimeError(f"mock_pool {' '.join(args)} failed {last_error}")
    raise RuntimeError(f"mock_pool {' '.join(args)} failed: {last_error}")


_LOCK_STATE: dict[str, Any] = {"depth": 0, "fh": None}


@contextlib.contextmanager
def campaign_lock():
    """Prevent two campaign workflows from overlapping on the control host.

    The lock lives in the temp directory (not 05-reports) so unapproved CI
    still writes nothing inside the repository. Nested acquisitions inside the
    same process (pipeline -> ci) reuse the outer lock.
    """
    if _LOCK_STATE["depth"] > 0:
        _LOCK_STATE["depth"] += 1
        try:
            yield
        finally:
            _LOCK_STATE["depth"] -= 1
        return
    lock_path = Path(tempfile.gettempdir()) / f"gwload-{lib.CAMPAIGN_ID}.lock"
    fh = open(lock_path, "a+", encoding="utf-8")
    try:
        fcntl.flock(fh.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BlockingIOError as exc:
        fh.seek(0)
        holder = fh.read().strip()
        fh.close()
        raise lib.CampaignGuardError(
            f"another campaign workflow is already running ({holder or lock_path})"
        ) from exc
    fh.seek(0)
    fh.truncate()
    fh.write(f"pid={os.getpid()} host={socket.gethostname()} at={now_utc()}\n")
    fh.flush()
    _LOCK_STATE.update(depth=1, fh=fh)
    try:
        yield
    finally:
        _LOCK_STATE.update(depth=0, fh=None)
        try:
            fcntl.flock(fh.fileno(), fcntl.LOCK_UN)
        finally:
            fh.close()


def _ensure_mock_pool_free(evidence: dict[str, Any]) -> None:
    """Reclaim a stale campaign-owned mock pool; fail if ports belong to others.

    mock_pool.down only kills PIDs recorded in this campaign's pid files after
    checking the command line still contains server-v3.py, so cleaning a
    leftover pool from an interrupted run is safe. If ports remain occupied
    afterwards they are not ours and env-up must fail closed.
    """
    existing_mock = mock_pool("status")
    up_count = int(existing_mock.get("up_count", 0))
    if up_count <= 0:
        return
    rc, out, err = ssh_run(lib.HOST_CLIENT, "pgrep -f '[l]oad_runner.py' || true")
    if rc != 0:
        raise lib.CampaignGuardError(
            "cannot verify whether a load_runner is active on "
            f"{lib.HOST_CLIENT}: {(err or out).strip()[:200]}"
        )
    if out.strip():
        raise lib.CampaignGuardError(
            f"active load_runner detected on {lib.HOST_CLIENT}; refusing to reclaim mock pool"
        )
    reclaimed = mock_pool("down")
    after = mock_pool("status")
    if int(after.get("up_count", 0)) > 0:
        raise lib.CampaignGuardError(
            "campaign mock ports are already in use by non-campaign processes "
            f"(up_count={after.get('up_count')})"
        )
    evidence["stale_mock_cleanup"] = {
        "initial_up_count": up_count,
        "stopped_ports": reclaimed.get("stopped_ports", []),
        "still_up_ports": reclaimed.get("still_up_ports", []),
    }


def refresh_l0_gate() -> dict[str, Any]:
    """Re-check network isolation immediately before any environment startup."""
    with tempfile.TemporaryDirectory(prefix="gwload-l0-") as temp_dir:
        inventory_path = Path(temp_dir) / "l0-inventory.json"
        gate_path = Path(temp_dir) / "l0-gate.json"
        inv_rc, inv_out, inv_err = run_cmd(
            [sys.executable, str(L0_INVENTORY_SCRIPT), "--output", str(inventory_path)],
            timeout=180,
        )
        if inv_rc != 0:
            raise lib.CampaignGuardError(
                f"fresh L0 inventory failed rc={inv_rc}: {(inv_err or inv_out)[-400:]}"
            )
        gate_rc, gate_out, gate_err = run_cmd(
            [
                sys.executable,
                str(L0_GATE_SCRIPT),
                "--inventory",
                str(inventory_path),
                "--manifest",
                str(MODEL_REGISTRY),
                "--output",
                str(gate_path),
            ],
            timeout=180,
        )
        try:
            gate = json.loads(gate_path.read_text(encoding="utf-8"))
            inventory = json.loads(inventory_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            raise lib.CampaignGuardError(f"fresh L0 output invalid: {exc}") from exc
        write_json(REPORTS_DIR / "l0-inventory.json", inventory)
        write_json(REPORTS_DIR / "l0-gate.json", gate)
        if gate_rc != 0 or gate.get("status") != "PASS" or gate.get("blocker_count") != 0:
            raise lib.CampaignGuardError(
                f"fresh L0 gate failed rc={gate_rc} status={gate.get('status')} "
                f"blockers={gate.get('blocked_checks')} {(gate_err or gate_out)[-300:]}"
            )
        return gate


def _reset_mock_profiles() -> None:
    """Reset all campaign roles so fault steps cannot inherit prior state."""
    mock_pool("reset")
    profile_json = json.dumps(HEALTHY_PROFILE, separators=(",", ":"))
    mock_pool("profile", "--role", "all", "--profile-json", profile_json)


def _collect_existing_live_checks(runner: Any) -> list[dict[str, Any]]:
    """Read-only prerequisite checks for the live 211 gateway (no writes)."""
    checks: list[dict[str, Any]] = []

    def add(check_id: str, ok: bool, detail: str) -> None:
        checks.append({"id": check_id, "ok": ok, "detail": detail})

    try:
        url = discover_existing_gateway_url(runner)
        add("EXISTING-211-GATEWAY", True, f"active gateway {url} healthz=200 via {lib.HOST_CLIENT}")
    except Exception as exc:
        add("EXISTING-211-GATEWAY", False, f"{type(exc).__name__}: {str(exc)[:160]}")
    ok, detail = existing_schema_check(runner)
    add("EXISTING-211-DB", ok, detail)
    rc, out, err = runner(lib.HOST_MOCK, "python3 --version")
    add("LIVE-30-PYTHON", rc == 0 and "Python 3" in out, (out or err).strip()[:120])
    rc, out, err = runner(lib.HOST_CLIENT, "python3 --version")
    add("LIVE-32-PYTHON", rc == 0 and "Python 3" in out, (out or err).strip()[:120])
    rc, out, err = runner(lib.HOST_CLIENT, "curl --version | head -1")
    add("LIVE-32-CURL", rc == 0 and "curl" in out, (out or err).strip()[:120])
    return checks


def collect_live_checks(runner: Any = None) -> list[dict[str, Any]]:
    """Read-only environment prerequisite checks (no service is started)."""
    runner = runner or ssh_run
    if lib.is_existing_211():
        return _collect_existing_live_checks(runner)
    checks: list[dict[str, Any]] = []

    def add(check_id: str, ok: bool, detail: str) -> None:
        checks.append({"id": check_id, "ok": ok, "detail": detail})

    if os.environ.get("GWLOAD_SYNC_SOURCE") == "1":
        add(
            "LIVE-211-IMAGE",
            True,
            f"image={GATEWAY_IMAGE} build-from-source requested via GWLOAD_SYNC_SOURCE=1",
        )
    else:
        rc, out, err = runner(
            lib.HOST_GATEWAY,
            f"docker image inspect --format '{{{{.Id}}}}' {GATEWAY_IMAGE}",
        )
        image_present = rc == 0 and bool(out.strip())
        add(
            "LIVE-211-IMAGE",
            image_present,
            f"image={GATEWAY_IMAGE} present={image_present} {(err or '').strip()[:120]}",
        )
    rc, out, err = runner(lib.HOST_GATEWAY, "docker compose version --short")
    add("LIVE-211-COMPOSE", rc == 0 and bool(out.strip()), (out or err).strip()[:120])
    rc, out, err = runner(lib.HOST_MOCK, "python3 --version")
    add("LIVE-30-PYTHON", rc == 0 and "Python 3" in out, (out or err).strip()[:120])
    rc, out, err = runner(lib.HOST_CLIENT, "python3 --version")
    add("LIVE-32-PYTHON", rc == 0 and "Python 3" in out, (out or err).strip()[:120])
    rc, out, err = runner(lib.HOST_CLIENT, "curl --version | head -1")
    add("LIVE-32-CURL", rc == 0 and "curl" in out, (out or err).strip()[:120])
    return checks


def env_up_precheck(sync_source: bool, runner: Any = None) -> tuple[bool, str]:
    """Verify prerequisites on 211/30/32 before starting campaign services."""
    runner = runner or ssh_run
    rc, out, err = runner(lib.HOST_GATEWAY, "docker compose version --short")
    if rc != 0 or not out.strip():
        return False, f"docker compose unavailable on 211: {(err or out).strip()[:200]}"
    if not sync_source:
        rc, out, err = runner(
            lib.HOST_GATEWAY,
            f"docker image inspect --format '{{{{.Id}}}}' {GATEWAY_IMAGE}",
        )
        if rc != 0 or not out.strip():
            return False, (
                f"gateway image {GATEWAY_IMAGE} missing on 211; "
                "use GWLOAD_SYNC_SOURCE=1 to build from current source or preload the image"
            )
    rc, out, err = runner(lib.HOST_MOCK, "python3 --version")
    if rc != 0 or "Python 3" not in out:
        return False, f"python3 unavailable on mock host 30: {(err or out).strip()[:200]}"
    rc, out, err = runner(lib.HOST_CLIENT, "python3 --version")
    if rc != 0 or "Python 3" not in out:
        return False, f"python3 unavailable on client host 32: {(err or out).strip()[:200]}"
    rc, out, err = runner(lib.HOST_CLIENT, "curl --version | head -1")
    if rc != 0 or "curl" not in out:
        return False, f"curl unavailable on client host 32: {(err or out).strip()[:200]}"
    return True, "ok"


def compose_remote_cmd(compose_subcommand: str) -> str:
    return (
        f"cd {REMOTE_CONFIG_DIR}/03-env-deploy && "
        "docker compose --env-file ../isolated-stack.env "
        f"-f compose.gateway-isolated.yml {compose_subcommand}"
    )


def preflight(write_evidence: bool, live: bool = False,
              live_runner: Any = None) -> tuple[int, dict[str, Any]]:
    checks: list[dict[str, Any]] = []

    def add(check_id: str, ok: bool, detail: str) -> None:
        checks.append({"id": check_id, "ok": ok, "detail": detail})

    existing = lib.is_existing_211()
    if existing:
        add("TARGET-MODE", True, "target=existing211 (211 existing test gateway; no isolated stack)")
        try:
            read_existing_admin_password()
            add("ADMIN-ENV", True, f"{EXISTING_ADMIN_ENV.name} has DD_ADMIN_PASSWORD (value not displayed)")
        except Exception as exc:
            add("ADMIN-ENV", False, str(exc))
    else:
        gate: dict[str, Any] = {}
        if L0_GATE.exists():
            try:
                gate = json.loads(L0_GATE.read_text(encoding="utf-8"))
            except json.JSONDecodeError:
                gate = {}
        add(
            "L0-GATE",
            bool(gate) and gate.get("status") == "PASS" and gate.get("blocker_count") == 0
            and gate.get("campaign_id") == lib.CAMPAIGN_ID,
            f"status={gate.get('status')} blockers={gate.get('blocker_count')}",
        )
    try:
        lib.load_model_registry(MODEL_REGISTRY)
        add("MODEL-MANIFEST", True, "6 unique campaign models")
    except Exception as exc:
        add("MODEL-MANIFEST", False, str(exc))
    try:
        seed_plan = seed_campaign.plan(IDENTITY_MATRIX)
        ok = (
            seed_plan["tenants"] == 3
            and seed_plan["organizations"] == 6
            and seed_plan["users"] == 30
            and seed_plan["api_keys"] == 60
        )
        add("IDENTITY-MATRIX", ok, f"tenants={seed_plan['tenants']} orgs={seed_plan['organizations']} "
            f"users={seed_plan['users']} keys={seed_plan['api_keys']}")
    except Exception as exc:
        add("IDENTITY-MATRIX", False, str(exc))
    if not existing:
        compose_text = COMPOSE_FILE.read_text(encoding="utf-8") if COMPOSE_FILE.exists() else ""
        compose_ok = all(token in compose_text for token in (
            "gw-loadtest-core-20261221",
            "gw-loadtest-egress-20261221",
            "gw-loadtest-pg-20261221",
            "gw-loadtest-redis-20261221",
            "gw-loadtest-gateway-20261221",
            "gw-loadtest-egress-proxy-20261221",
        ))
        forbidden_prod = [name for name in ("acc-pg17", "llm-gateway-211-a", "llm-gateway-211-b") if name in compose_text]
        add("COMPOSE-ISOLATION", compose_ok and not forbidden_prod,
            f"expected_names={compose_ok} prod_refs={forbidden_prod}")
        compose_rc, compose_out, compose_err = run_cmd(
            [
                "docker",
                "compose",
                "--env-file",
                str(COMPOSE_DIR / "isolated-stack.env.example"),
                "-f",
                str(COMPOSE_FILE),
                "config",
            ],
            timeout=60,
        )
        add(
            "COMPOSE-CONFIG",
            compose_rc == 0,
            "docker compose config passed" if compose_rc == 0 else (compose_err or compose_out)[-300:],
        )
        env_example = (COMPOSE_DIR / "isolated-stack.env.example").read_text(encoding="utf-8")
        secret_leak = any(marker in env_example for marker in ("sk-", "Bearer "))
        add("ENV-EXAMPLE", "GENERATE_IN_SECRET_STORE" in env_example and not secret_leak,
            "placeholders only" if not secret_leak else "secret-like value found")
    try:
        mp = mock_pool("plan")
        add("MOCK-POOL-PLAN", len(mp.get("instances", [])) == 12, f"instances={len(mp.get('instances', []))}")
    except Exception as exc:
        add("MOCK-POOL-PLAN", False, str(exc))
    if live:
        try:
            checks.extend(collect_live_checks(live_runner))
        except Exception as exc:
            add("LIVE-CHECKS", False, f"{type(exc).__name__}: {str(exc)[:160]}")
        add("NO-SERVICE-TOUCHED", True, "preflight --live is read-only; no service started, no DB write")
    else:
        add("NO-SERVICE-TOUCHED", True, "preflight is offline; no SSH/docker/network calls")
    status = "PASS" if all(c["ok"] for c in checks) else "FAIL"
    result = {
        "campaign_id": lib.CAMPAIGN_ID,
        "checked_at_utc": now_utc(),
        "status": status,
        "live": live,
        "checks": checks,
    }
    if write_evidence:
        write_json(REPORTS_DIR / "preflight.json", result)
    return (0 if status == "PASS" else 1), result


def plan_mode(mode: str) -> dict[str, Any]:
    steps = lib.load_phase_plan(mode)
    existing = lib.is_existing_211()
    return {
        "campaign_id": lib.CAMPAIGN_ID,
        "mode": mode,
        "target": lib.campaign_target(),
        "description": lib.MODE_PHASES[mode]["description"],
        "approval_env": f"{lib.APPROVAL_ENV}=1",
        "gateway_url": (
            "auto:http://192.168.31.211:<8781|8783|8784>" if existing else lib.GATEWAY_URL
        ),
        "mock_ports": lib.MOCK_PORTS,
        "models": list(lib.ALL_MODEL_IDS),
        "endpoints": lib.ENDPOINTS,
        "steps": steps,
        "estimated_total_seconds": sum(int(s.get("duration_seconds", 0)) for s in steps),
        "plan_only": True,
    }


def copy_runner_to_client() -> None:
    rc, out, err = ssh_run(lib.HOST_CLIENT, f"mkdir -p {REMOTE_RUNNER_DIR}/results")
    if rc != 0:
        raise RuntimeError(f"mkdir runner dir on client failed: {err or out}")
    for name in ("campaign_lib.py", "load_runner.py", "seed_campaign.py", "model_guard.py"):
        scp_file(lib.HOST_CLIENT, RUNNER_DIR / name, f"{REMOTE_RUNNER_DIR}/{name}")
    scp_file(lib.HOST_CLIENT, MODEL_REGISTRY, f"{REMOTE_RUNNER_DIR}/model-registry.json")
    scp_file(lib.HOST_CLIENT, IDENTITY_MATRIX, f"{REMOTE_RUNNER_DIR}/identity-matrix.json")


def cleanup_environment(
    args: argparse.Namespace,
    volumes: bool = False,
    stop_compose: bool = True,
    stop_mock: bool = True,
    remove_keys: bool = True,
    remove_config: bool = True,
    remove_source: bool = True,
) -> tuple[int, dict[str, Any]]:
    """Stop every campaign component and remove campaign-only secret files."""
    result: dict[str, Any] = {"target": lib.campaign_target()}
    cleanup_codes: list[int] = []
    if lib.is_existing_211():
        # existing211 mode never owns 211 compose/config/source or the live DB.
        stop_compose = False
        remove_config = False
        remove_source = False
    if stop_compose:
        down_cmd = "down -v" if volumes else "down"
        compose_path = f"{REMOTE_CONFIG_DIR}/03-env-deploy/compose.gateway-isolated.yml"
        compose_command = (
            f"if [ -f {compose_path} ]; then {compose_remote_cmd(down_cmd)}; "
            "else echo campaign-compose-absent; fi"
        )
        compose_rc, compose_out, compose_err = ssh_run(
            lib.HOST_GATEWAY, compose_command, timeout=180
        )
        result["compose_down"] = {"rc": compose_rc, "detail": (compose_err or compose_out)[:300]}
        cleanup_codes.append(compose_rc)
    else:
        result["compose_down"] = {"skipped": True}
    if stop_mock:
        try:
            mock_result = mock_pool("down")
            result["mock"] = mock_result
            cleanup_codes.append(0 if mock_result.get("status") == "down" else 1)
        except Exception as exc:
            result["mock"] = {"error": str(exc)}
            cleanup_codes.append(1)
    else:
        result["mock"] = {"skipped": True}
    if remove_keys:
        key_rc, key_out, key_err = ssh_run(
            lib.HOST_CLIENT, f"rm -f {REMOTE_RUNNER_DIR}/api_keys.json"
        )
        result["keys_file_removed"] = key_rc == 0
        result["keys_file_detail"] = (key_err or key_out)[:200]
        cleanup_codes.append(key_rc)
    else:
        result["keys_file_removed"] = False
        result["keys_file_skipped"] = True
    remove_paths = []
    if remove_config:
        remove_paths.append(REMOTE_CONFIG_DIR)
    if remove_source:
        remove_paths.append(REMOTE_SRC_DIR)
    if remove_paths:
        config_rc, config_out, config_err = ssh_run(
            lib.HOST_GATEWAY, f"rm -rf {' '.join(remove_paths)}"
        )
        detail = (config_err or config_out)[:200]
        result["remote_config_removed"] = remove_config and config_rc == 0
        result["remote_config_detail"] = detail if remove_config else "not owned"
        result["remote_source_removed"] = remove_source and config_rc == 0
        result["remote_source_detail"] = detail if remove_source else "not owned"
        cleanup_codes.append(config_rc)
    else:
        result["remote_config_removed"] = False
        result["remote_config_skipped"] = True
        result["remote_source_removed"] = False
        result["remote_source_skipped"] = True
    result["finished_at_utc"] = now_utc()
    cleanup_rc = 0 if all(rc == 0 for rc in cleanup_codes) else 1
    return cleanup_rc, result


def _action_env_up_existing(args: argparse.Namespace) -> int:
    """Start only the mock pool on 30 for the existing 211 gateway target."""
    lib.require_env_approval()
    evidence: dict[str, Any] = {
        "campaign_id": lib.CAMPAIGN_ID,
        "target": lib.TARGET_EXISTING_211,
        "started_at_utc": now_utc(),
    }
    ownership = {"mock": False, "compose": False, "config": False, "source": False}
    setattr(args, "_env_up_ownership", ownership)
    owned_mock = False
    try:
        gateway_url = discover_existing_gateway_url()
        evidence["gateway_url"] = gateway_url
        admin_password = read_existing_admin_password()
        login_admin_token(gateway_url, admin_password)
        evidence["admin_login"] = True
        schema_ok, schema_detail = existing_schema_check()
        if not schema_ok:
            raise lib.CampaignGuardError(f"existing 211 schema prerequisite failed: {schema_detail}")
        evidence["db"] = {"ok": True, "detail": schema_detail}
        for host, label in ((lib.HOST_MOCK, "mock host 30"), (lib.HOST_CLIENT, "client host 32")):
            rc, out, err = ssh_run(host, "python3 --version")
            if rc != 0 or "Python 3" not in out:
                raise lib.CampaignGuardError(
                    f"python3 unavailable on {label}: {(err or out).strip()[:200]}"
                )
        rc, out, err = ssh_run(lib.HOST_CLIENT, "curl --version | head -1")
        if rc != 0 or "curl" not in out:
            raise lib.CampaignGuardError(
                f"curl unavailable on client host 32: {(err or out).strip()[:200]}"
            )
        _ensure_mock_pool_free(evidence)
        owned_mock = True
        ownership["mock"] = True
        evidence["mock"] = mock_pool("up")
        if evidence["mock"].get("status") != "up":
            raise RuntimeError(
                "mock pool did not reach healthy state "
                f"(healthy={evidence['mock'].get('healthy_ports')}/"
                f"{evidence['mock'].get('expected_ports')} "
                f"unhealthy={evidence['mock'].get('unhealthy_ports')})"
            )
        _reset_mock_profiles()
        evidence.update(
            {
                "gateway_health": True,
                "gateway_health_detail": f"{gateway_url}/healthz ok via {lib.HOST_CLIENT}",
                "finished_at_utc": now_utc(),
            }
        )
        write_json(REPORTS_DIR / "env-up.json", evidence)
        print(json.dumps({k: v for k, v in evidence.items() if k != "mock"} | {
            "mock_status": evidence["mock"].get("status"),
            "mock_healthy_ports": evidence["mock"].get("healthy_ports"),
        }, ensure_ascii=False, indent=2))
        return 0
    except Exception as exc:
        cleanup_rc, cleanup = cleanup_environment(
            args,
            stop_compose=False,
            stop_mock=owned_mock,
            remove_keys=False,
            remove_config=False,
            remove_source=False,
        )
        evidence["error"] = str(exc)[:600]
        evidence["cleanup"] = cleanup
        write_json(REPORTS_DIR / "env-up.json", evidence)
        if cleanup_rc != 0:
            raise RuntimeError(f"{exc}; cleanup failed: {json.dumps(cleanup, ensure_ascii=False)[:500]}") from exc
        raise


def action_env_up(args: argparse.Namespace) -> int:
    if lib.is_existing_211():
        return _action_env_up_existing(args)
    lib.require_env_approval()
    env_path = resolve_env_file(args)
    values = parse_env_file(env_path)
    env_text = env_path.read_text(encoding="utf-8")
    evidence: dict[str, Any] = {
        "campaign_id": lib.CAMPAIGN_ID,
        "started_at_utc": now_utc(),
        "env_file_sha256": hashlib.sha256(env_text.encode("utf-8")).hexdigest()[:16],
    }
    owned_mock = False
    owned_compose = False
    owned_config = False
    owned_source = False
    sync_source = os.environ.get("GWLOAD_SYNC_SOURCE") == "1"
    ownership = {"mock": False, "compose": False, "config": False, "source": False}
    setattr(args, "_env_up_ownership", ownership)
    try:
        evidence["l0_gate"] = refresh_l0_gate()
        precheck_ok, precheck_detail = env_up_precheck(sync_source)
        if not precheck_ok:
            raise lib.CampaignGuardError(f"environment prerequisite failed: {precheck_detail}")
        evidence["precheck"] = {"ok": True, "sync_source": sync_source}
        probe_rc, probe_out, probe_err = ssh_run(
            lib.HOST_GATEWAY,
            "if [ -e /tmp/gwload-config-20261221 ]; then echo config-present; fi; "
            "if [ -e /tmp/gwload-src-20261221 ]; then echo source-present; fi; "
            "docker ps --format '{{.Names}}' | grep '^gw-loadtest-' || true",
        )
        if probe_rc != 0:
            raise RuntimeError(f"campaign ownership probe failed: {probe_err or probe_out}")
        if probe_out.strip():
            raise lib.CampaignGuardError("campaign gateway config/source or containers are already in use")
        _ensure_mock_pool_free(evidence)
        # From this point onward any partial start belongs to this invocation
        # and must be cleaned up if a later port or health check fails.
        owned_mock = True
        ownership["mock"] = True
        evidence["mock"] = mock_pool("up")
        if evidence["mock"].get("status") != "up":
            raise RuntimeError(
                "mock pool did not reach healthy state "
                f"(healthy={evidence['mock'].get('healthy_ports')}/"
                f"{evidence['mock'].get('expected_ports')} "
                f"unhealthy={evidence['mock'].get('unhealthy_ports')})"
            )
        _reset_mock_profiles()

        rc, out, err = ssh_run(lib.HOST_GATEWAY, f"mkdir -p {REMOTE_CONFIG_DIR}/03-env-deploy")
        if rc != 0:
            raise RuntimeError(f"mkdir on gateway host failed: {err or out}")
        # The pre-start ownership probe established that this path was absent.
        # Claim it before SCP so partial copies are removed on failure.
        owned_config = True
        ownership["config"] = True
        scp_file(lib.HOST_GATEWAY, COMPOSE_FILE, f"{REMOTE_CONFIG_DIR}/03-env-deploy/compose.gateway-isolated.yml")
        scp_file(lib.HOST_GATEWAY, COMPOSE_DIR / "nginx.stream.conf",
                 f"{REMOTE_CONFIG_DIR}/03-env-deploy/nginx.stream.conf")
        rc, out, err = ssh_run(
            lib.HOST_GATEWAY,
            f"umask 077; cat > {REMOTE_CONFIG_DIR}/isolated-stack.env",
            input_text=env_text,
        )
        if rc != 0:
            raise RuntimeError(f"copy env file to gateway host failed: {err or out}")
        # Compose can create a partial stack before returning a build or
        # health error. The pre-start ownership probe established that these
        # campaign names were absent, so claim cleanup before invoking it.
        owned_compose = True
        ownership["compose"] = True
        if sync_source:
            owned_source = True
            ownership["source"] = True
            rc, out, err = ssh_run(lib.HOST_GATEWAY, f"mkdir -p {REMOTE_SRC_DIR}")
            if rc != 0:
                raise RuntimeError(f"mkdir sync source failed: {err or out}")
            repo_root = RUNNER_DIR.parents[3]
            excludes = [
                ".git", "web/node_modules", "web-mobile", ".build-local", "docs/audit",
                "test-reports", "gateway", ".gocache-compile-gate", ".gocache-script",
                "node_modules", ".DS_Store",
            ]
            tar_cmd = ["tar", "-czf", "-"]
            for pattern in excludes:
                tar_cmd += ["--exclude", pattern]
            tar_cmd += ["-C", str(repo_root), "."]
            tar_proc = subprocess.Popen(tar_cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
            assert tar_proc.stdout is not None
            ssh_proc = subprocess.Popen(
                ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", lib.HOST_GATEWAY,
                 f"tar -xzf - -C {REMOTE_SRC_DIR}"],
                stdin=tar_proc.stdout,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
            )
            tar_proc.stdout.close()
            _, ssh_err = ssh_proc.communicate(timeout=600)
            tar_err = tar_proc.stderr.read().decode("utf-8", errors="replace") if tar_proc.stderr else ""
            tar_proc.wait(timeout=30)
            if tar_proc.returncode != 0 or ssh_proc.returncode != 0:
                raise RuntimeError(f"source sync failed tar={tar_proc.returncode} ssh={ssh_proc.returncode}: "
                                   f"{tar_err[:200]} {ssh_err.decode('utf-8', errors='replace')[:200]}")
            remote_rel = COMPOSE_DIR.relative_to(repo_root)
            rc, out, err = ssh_run(
                lib.HOST_GATEWAY,
                f"mkdir -p {REMOTE_SRC_DIR}/{remote_rel} && cp {REMOTE_CONFIG_DIR}/03-env-deploy/* {REMOTE_SRC_DIR}/{remote_rel}/",
            )
            if rc != 0:
                raise RuntimeError(f"copy compose into synced source failed: {err or out}")
            up_cmd = (
                f"cd {REMOTE_SRC_DIR}/{remote_rel} && "
                "docker compose --env-file /tmp/gwload-config-20261221/isolated-stack.env "
                "-f compose.gateway-isolated.yml up -d --build"
            )
            rc, out, err = ssh_run(lib.HOST_GATEWAY, up_cmd, timeout=1800)
        else:
            rc, out, err = ssh_run(lib.HOST_GATEWAY, compose_remote_cmd("up -d --no-build"), timeout=300)
        if rc != 0:
            raise RuntimeError(f"compose up failed rc={rc}: {(err or out)[:400]}")
        gateway_ok = False
        last_health = ""
        for _ in range(30):
            rc, out, err = ssh_run(
                lib.HOST_CLIENT,
                f"curl -fsS --max-time 3 {lib.GATEWAY_URL}/healthz",
                timeout=15,
            )
            last_health = (out or err).strip()[:120]
            if rc == 0:
                gateway_ok = True
                break
            time.sleep(2)
        if not gateway_ok:
            raise RuntimeError(f"gateway health check failed: {last_health}")
        _rc, containers, _ = ssh_run(
            lib.HOST_GATEWAY,
            "docker ps --format '{{.Names}} {{.Status}}' | grep '^gw-loadtest-' | sort",
        )
        evidence.update(
            {
                "gateway_health": True,
                "gateway_health_detail": last_health,
                "containers": containers.strip().splitlines(),
                "sync_source": sync_source,
                "finished_at_utc": now_utc(),
            }
        )
        write_json(REPORTS_DIR / "env-up.json", evidence)
        print(json.dumps({k: v for k, v in evidence.items() if k != "mock"} | {
            "mock_status": evidence["mock"].get("status"),
            "mock_healthy_ports": evidence["mock"].get("healthy_ports"),
        }, ensure_ascii=False, indent=2))
        return 0
    except Exception as exc:
        cleanup_rc, cleanup = cleanup_environment(
            args,
            stop_compose=owned_compose,
            stop_mock=owned_mock,
            remove_keys=False,
            remove_config=owned_config,
            remove_source=owned_source,
        )
        evidence["error"] = str(exc)[:600]
        evidence["cleanup"] = cleanup
        write_json(REPORTS_DIR / "env-up.json", evidence)
        if cleanup_rc != 0:
            raise RuntimeError(f"{exc}; cleanup failed: {json.dumps(cleanup, ensure_ascii=False)[:500]}") from exc
        raise


def action_env_down(args: argparse.Namespace) -> int:
    lib.require_env_approval()
    evidence: dict[str, Any] = {"campaign_id": lib.CAMPAIGN_ID, "started_at_utc": now_utc()}
    rc, cleanup = cleanup_environment(args, volumes=getattr(args, "volumes", False))
    evidence.update(cleanup)
    evidence["finished_at_utc"] = now_utc()
    write_json(REPORTS_DIR / "env-down.json", evidence)
    print(json.dumps(evidence, ensure_ascii=False, indent=2))
    return 0 if rc == 0 else 1


def _existing_psql(sql: str, timeout: int = 120) -> tuple[int, str, str]:
    command = (
        f"docker exec -i {lib.EXISTING_211_PG_CONTAINER} psql -X -q -t -A "
        f"-v ON_ERROR_STOP=1 -U {lib.EXISTING_211_PG_USER} -d {lib.EXISTING_211_DB_NAME}"
    )
    return ssh_run(lib.HOST_GATEWAY, command, input_text=sql, timeout=timeout)


def _existing_http_json(
    method: str, url: str, token: str, body: dict[str, Any] | None = None,
    timeout: int = 15,
) -> tuple[int, Any]:
    """Admin HTTP call against the existing 211 gateway (token stays in memory)."""
    data = json.dumps(body).encode("utf-8") if body is not None else None
    req = urllib.request.Request(url, data=data, method=method)
    req.add_header("Authorization", f"Bearer {token}")
    if data is not None:
        req.add_header("Content-Type", "application/json")
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8", errors="replace")
            try:
                return resp.status, json.loads(raw) if raw else None
            except json.JSONDecodeError:
                return resp.status, {"raw": raw[:200]}
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode("utf-8", errors="replace")
        try:
            return exc.code, json.loads(raw) if raw else None
        except json.JSONDecodeError:
            return exc.code, {"raw": raw[:200]}


URSM_WARMUP_REASON = "gwload campaign URSM v2 view warmup"


def _tenant_restore_sql(creds: list[dict[str, Any]]) -> str:
    ids = ",".join(str(int(item["id"])) for item in creds)
    cases = " ".join(
        f"WHEN {int(item['id'])} THEN {seed_campaign.sql_quote(str(item.get('tenant_id') or 'default'))}"
        for item in creds
    )
    return (
        "UPDATE credentials SET tenant_id = CASE id "
        f"{cases} ELSE tenant_id END "
        f"WHERE id IN ({ids}) AND label LIKE 'gwload-cred-%';"
    )


def warm_existing_ursm_views(
    gateway_url: str,
    token: str,
    query: Any = None,
    execute: Any = None,
    http: Any = None,
    matrix_path: Path | None = None,
) -> dict[str, Any]:
    """Pre-create URSM v2 node views for every campaign tenant × credential × model.

    URSM v2 authoritative routing keys node state by (tenant, credential,
    raw_model) and treats a missing key as Available=false. Campaign API keys
    belong to gwload-tenant-01..03 while admin-created credentials are owned by
    'default', so a cold tenant filters out every candidate on its first
    request (sync ProbeSync single-flight then only warms one credential per
    model). The focused reset-state admin endpoint writes an available view
    via ApplyAdmin for the credential's current tenant, so this helper cycles
    each campaign credential's tenant_id through the campaign tenants and
    resets it, then restores the original tenant_id. Every call is scoped to
    credentials labelled gwload-cred-% under gwload-mock-* providers.
    """
    query = query or psql_json
    execute = execute or _existing_psql
    http = http or _existing_http_json
    base = lib.validate_gateway_url(gateway_url).rstrip("/")
    matrix = seed_campaign.load_identity_matrix(matrix_path or IDENTITY_MATRIX)
    tenants = [
        str(tenant.get("code") or "")
        for tenant in matrix.get("tenants", [])
        if str(tenant.get("code") or "").startswith("gwload-tenant-")
    ]
    if not tenants:
        raise lib.CampaignGuardError("identity matrix has no gwload tenants")
    creds = query(
        "SELECT COALESCE(json_agg(t ORDER BY t.id), '[]'::json) FROM ("
        " SELECT c.id, c.provider_id, p.code AS provider_code,"
        "        COALESCE(c.tenant_id, '') AS tenant_id"
        " FROM credentials c"
        " JOIN providers p ON p.id = c.provider_id"
        " WHERE c.label LIKE 'gwload-cred-%'"
        "   AND p.code LIKE 'gwload-mock-%'"
        ") t"
    )
    if not isinstance(creds, list):
        raise lib.CampaignGuardError("URSM warmup credential query returned invalid shape")
    expected_codes = {f"gwload-mock-{i:02d}" for i in range(len(lib.MOCK_PORTS))}
    found_codes = {str(item.get("provider_code") or "") for item in creds if isinstance(item, dict)}
    if len(creds) != len(lib.MOCK_PORTS) or found_codes != expected_codes:
        raise lib.CampaignGuardError(
            f"URSM warmup expected {len(lib.MOCK_PORTS)} gwload credentials, "
            f"found {len(creds)} providers={sorted(found_codes)[:4]}"
        )
    ids_sql = ",".join(str(int(item["id"])) for item in creds)
    model_count = len(lib.ALL_MODEL_IDS)
    http_calls = 0
    views_written = 0

    def restore_tenants() -> None:
        rc, out, err = execute(_tenant_restore_sql(creds))
        if rc != 0:
            raise RuntimeError(
                f"URSM warmup tenant restore failed rc={rc}: {(err or out)[:200]}"
            )

    try:
        for tenant in tenants:
            update_sql = (
                f"UPDATE credentials SET tenant_id = {seed_campaign.sql_quote(tenant)} "
                f"WHERE id IN ({ids_sql}) AND label LIKE 'gwload-cred-%';"
            )
            rc, out, err = execute(update_sql)
            if rc != 0:
                raise RuntimeError(
                    f"URSM warmup tenant switch failed rc={rc}: {(err or out)[:200]}"
                )
            for cred in creds:
                cred_id = int(cred["id"])
                url = f"{base}/api/routing/credentials/{cred_id}/reset-state"
                body = {"reason": f"{URSM_WARMUP_REASON} tenant={tenant}"}
                status, resp = http("POST", url, token, body)
                http_calls += 1
                if status != 200 or not isinstance(resp, dict):
                    raise RuntimeError(
                        f"URSM warmup reset-state failed cred={cred_id} "
                        f"tenant={tenant} status={status}"
                    )
                details = resp.get("details") if isinstance(resp.get("details"), dict) else {}
                covered = _to_int(details.get("ursm_v2_models_covered"))
                if not details.get("ursm_v2_admin_applied") or covered != model_count:
                    raise RuntimeError(
                        f"URSM warmup unconfirmed cred={cred_id} tenant={tenant} "
                        f"applied={details.get('ursm_v2_admin_applied')} covered={covered}/{model_count}"
                    )
                views_written += covered
    # ★ 2026-12-22（12h 审计轮 · F5）：KeyboardInterrupt **继承自
    # BaseException 而非 Exception** ⇒ 修前的 `except Exception` 捕不到
    # Ctrl-C ⇒ 预热中途被中断时 restore_tenants() 不会执行 ⇒ 12 条
    # gwload-cred-* 的 tenant_id 永久停在 gwload-tenant-0X（把凭据留在
    # 别人的租户下）。⇒ 改捕 BaseException（同时覆盖 SystemExit）。
    except BaseException:
        restore_tenants()
        raise
    restore_tenants()
    return {
        "tenants": len(tenants),
        "credentials": len(creds),
        "models": model_count,
        "views_written": views_written,
        "http_calls": http_calls,
        "tenant_restored": True,
    }


def _action_seed_existing(args: argparse.Namespace) -> int:
    lib.require_env_approval()
    sql = seed_campaign.identity_sql(seed_campaign.load_identity_matrix(IDENTITY_MATRIX))
    cleanup_sql = seed_campaign.cleanup_probe_pollution_sql()
    rc, out, err = _existing_psql(sql + cleanup_sql)
    if rc != 0:
        raise RuntimeError(f"identity SQL apply failed rc={rc}: {(err or out)[:400]}")
    copy_runner_to_client()
    gateway_url = discover_existing_gateway_url()
    token = login_admin_token(gateway_url, read_existing_admin_password())
    payload = json.dumps({"admin_token": token})
    rc, out, err = ssh_run(
        lib.HOST_CLIENT,
        f"cd {REMOTE_RUNNER_DIR} && GWLOAD_ENV_APPROVED=1 GWLOAD_TARGET=existing211 "
        f"python3 seed_campaign.py admin-seed --gateway-url {gateway_url} "
        f"--identity-matrix {REMOTE_RUNNER_DIR}/identity-matrix.json "
        f"--keys-out {REMOTE_RUNNER_DIR}/api_keys.json --reuse-existing-keys",
        input_text=payload,
        timeout=600,
    )
    if rc != 0:
        raise RuntimeError(f"admin seed failed rc={rc}: {(err or out)[-400:]}")
    lines = [line for line in out.strip().splitlines() if line.strip()]
    result = json.loads(lines[-1]) if lines else {}
    warmup = warm_existing_ursm_views(gateway_url, token)
    evidence = {
        "campaign_id": lib.CAMPAIGN_ID,
        "target": lib.TARGET_EXISTING_211,
        "gateway_url": gateway_url,
        "finished_at_utc": now_utc(),
        "identity_sql_sha256": hashlib.sha256(sql.encode("utf-8")).hexdigest()[:16],
        "probe_pollution_cleanup_sql_sha256": hashlib.sha256(
            cleanup_sql.encode("utf-8")
        ).hexdigest()[:16],
        "admin_seed": result,
        "ursm_warmup": warmup,
    }
    write_json(REPORTS_DIR / "seed.json", evidence)
    print(json.dumps(evidence, ensure_ascii=False, indent=2))
    return 0


def action_seed(args: argparse.Namespace) -> int:
    if lib.is_existing_211():
        return _action_seed_existing(args)
    lib.require_env_approval()
    env_path = resolve_env_file(args)
    values = parse_env_file(env_path)
    sql = seed_campaign.identity_sql(seed_campaign.load_identity_matrix(IDENTITY_MATRIX))
    compose_ctl = f"cd {REMOTE_CONFIG_DIR}/03-env-deploy && docker compose --env-file ../isolated-stack.env -f compose.gateway-isolated.yml"
    rc, out, err = ssh_run(
        lib.HOST_GATEWAY,
        f"{compose_ctl} exec -T gw-loadtest-pg sh -c "
        "'psql -v ON_ERROR_STOP=1 -U \"$POSTGRES_USER\" -d \"$POSTGRES_DB\" -q'",
        input_text=sql,
        timeout=120,
    )
    if rc != 0:
        raise RuntimeError(f"identity SQL apply failed rc={rc}: {(err or out)[:400]}")
    copy_runner_to_client()
    payload = json.dumps({"admin_token": values["LLM_GATEWAY_ADMIN_API_KEY"]})
    env = os.environ.copy()
    env["GWLOAD_ENV_APPROVED"] = "1"
    rc, out, err = ssh_run(
        lib.HOST_CLIENT,
        f"cd {REMOTE_RUNNER_DIR} && GWLOAD_ENV_APPROVED=1 python3 seed_campaign.py admin-seed "
        f"--gateway-url {lib.GATEWAY_URL} --identity-matrix {REMOTE_RUNNER_DIR}/identity-matrix.json "
        f"--keys-out {REMOTE_RUNNER_DIR}/api_keys.json --reuse-existing-keys",
        input_text=payload,
        timeout=300,
    )
    if rc != 0:
        raise RuntimeError(f"admin seed failed rc={rc}: {(err or out)[-400:]}")
    lines = [line for line in out.strip().splitlines() if line.strip()]
    result = json.loads(lines[-1]) if lines else {}
    evidence = {
        "campaign_id": lib.CAMPAIGN_ID,
        "finished_at_utc": now_utc(),
        "identity_sql_sha256": hashlib.sha256(sql.encode("utf-8")).hexdigest()[:16],
        "admin_seed": result,
    }
    write_json(REPORTS_DIR / "seed.json", evidence)
    print(json.dumps(evidence, ensure_ascii=False, indent=2))
    return 0


def read_keys_from_client() -> str:
    rc, out, err = ssh_run(lib.HOST_CLIENT, f"cat {REMOTE_RUNNER_DIR}/api_keys.json")
    if rc != 0 or not out.strip():
        raise lib.CampaignGuardError("api_keys.json missing on client; run seed first")
    json.loads(out)  # validate JSON in memory only
    return out


def _set_all_healthy_profile() -> None:
    profile_json = json.dumps(HEALTHY_PROFILE, separators=(",", ":"))
    mock_pool("profile", "--role", "all", "--profile-json", profile_json)


def _injection_items(inject: Any) -> list[dict[str, Any]]:
    if isinstance(inject, dict):
        return [inject]
    if isinstance(inject, list):
        return [item for item in inject if isinstance(item, dict)]
    return []


def apply_step_mock_profile(step: dict[str, Any]) -> bool:
    """Reset all mock roles to healthy and then apply the step's injections.

    Returns True when a reset happened (counters restart at zero).
    """
    inject = step.get("inject")
    if "inject" not in step:
        inject = lib.scenario_runtime(step.get("scenario", "")).get("inject")
    items = _injection_items(inject)
    _reset_mock_profiles()
    for item in items:
        role = str(item.get("role", ""))
        if role in ("", "reset_all"):
            continue
        profile = item.get("profile", {})
        mock_pool("profile", "--role", role, "--profile-json",
                  json.dumps(profile, separators=(",", ":")))
    return True


def _apply_rotation_slot(slot: dict[str, Any]) -> None:
    """Switch mock profiles for one soak slot without resetting counters."""
    _set_all_healthy_profile()
    for item in _injection_items(slot.get("inject")):
        role = str(item.get("role", ""))
        if role in ("", "reset_all"):
            continue
        profile = item.get("profile", {})
        mock_pool("profile", "--role", role, "--profile-json",
                  json.dumps(profile, separators=(",", ":")))


class RotationRunner:
    """Background profile rotation for the L6 soak step."""

    def __init__(self, slots: list[dict[str, Any]], applier: Any = _apply_rotation_slot):
        self.slots = list(slots)
        self.applier = applier
        self._stop = threading.Event()
        self.error: str | None = None
        self.slot_changes = 0
        self.cycles = 0
        self._thread = threading.Thread(target=self._run, name="soak-rotation", daemon=True)

    def start(self) -> None:
        self._thread.start()

    def _run(self) -> None:
        try:
            while not self._stop.is_set():
                for index, slot in enumerate(self.slots):
                    if self._stop.is_set():
                        return
                    self.applier(slot)
                    self.slot_changes += 1
                    if index == len(self.slots) - 1:
                        self.cycles += 1
                    duration = float(slot.get("duration_seconds", 0))
                    if duration > 0 and self._stop.wait(duration):
                        return
        except Exception as exc:  # noqa: BLE001 - surfaced to the step result
            self.error = f"{type(exc).__name__}: {str(exc)[:300]}"

    def stop(self) -> str | None:
        self._stop.set()
        self._thread.join(timeout=30)
        return self.error


def wait_reconcile_window(duration_seconds: int) -> None:
    if duration_seconds > 0:
        time.sleep(duration_seconds)


def psql_json(sql: str, timeout: int = 120) -> Any:
    """Run a read-only SQL query against the target gateway database on 211."""
    if lib.is_existing_211():
        rc, out, err = _existing_psql(sql, timeout=timeout)
    else:
        compose_ctl = (
            f"cd {REMOTE_CONFIG_DIR}/03-env-deploy && "
            "docker compose --env-file ../isolated-stack.env "
            "-f compose.gateway-isolated.yml"
        )
        rc, out, err = ssh_run(
            lib.HOST_GATEWAY,
            f"{compose_ctl} exec -T gw-loadtest-pg sh -c "
            "'psql -X -q -t -A -v ON_ERROR_STOP=1 -U \"$POSTGRES_USER\" -d \"$POSTGRES_DB\"'",
            input_text=sql,
            timeout=timeout,
        )
    if rc != 0:
        raise RuntimeError(f"psql query failed rc={rc}: {(err or out).strip()[:400]}")
    lines = [line for line in out.splitlines() if line.strip()]
    if not lines:
        raise RuntimeError("psql query returned empty output")
    # psql pretty-prints json/jsonb values with multiple elements across
    # several lines (e.g. json_agg over credentials); parse the whole output
    # first and fall back to the last line for multi-row legacy queries.
    #
    # ★ 2026-12-22（12h 审计轮 · F4）：修前兜底是 json.loads(lines[-1]) ——
    # **只取最后一行** ⇒ ① 多行 JSON 的最后一行往往只是残片（"}" / "  \"b\": 2"）
    #    ⇒ 抛 JSONDecodeError（报错形态误导：看着像「SQL 返回了坏 JSON」，
    #    实际是解析器把多行值切碎）；② **多行结果时静默只保留最后一行**
    #    （前几行无声丢弃，调用方拿到的是子集却以为拿到了全量）。
    # ⇒ 改口径：整段输出先整体解析；整体解析失败则**扫描出全部 JSON 值**
    #    （跳过 psql 的噪声行），恰好 1 个 ⇒ 返回它；多个 ⇒ **显式报错**
    #    （不再静默截断）；0 个 ⇒ 报错并带原始输出片段。
    try:
        return json.loads(out.strip())
    except json.JSONDecodeError:
        pass
    values = _scan_json_values(out)
    if len(values) == 1:
        return values[0]
    if len(values) > 1:
        raise RuntimeError(
            f"psql query returned {len(values)} JSON values; refusing to silently "
            f"truncate to the last one (a campaign query must return a single "
            f"JSON value): {(err or out).strip()[:400]}"
        )
    raise RuntimeError(f"psql query returned no parsable JSON value: {(err or out).strip()[:400]}")


def _scan_json_values(text: str) -> list[Any]:
    """Parse every top-level JSON value in text, skipping non-JSON noise.

    psql may emit notice lines around a value, and a pretty-printed value
    spans several lines. Scanning with raw_decode handles both: a value that
    starts at the next '{' or '[' is decoded in full (multi-line included),
    and anything that is not JSON is skipped.
    """
    decoder = json.JSONDecoder()
    values: list[Any] = []
    index = 0
    length = len(text)
    while index < length:
        char = text[index]
        if char not in "{[":
            index += 1
            continue
        try:
            value, end = decoder.raw_decode(text, index)
        except json.JSONDecodeError:
            index += 1
            continue
        values.append(value)
        index = end
    return values


def collect_wallet_snapshot() -> dict[str, Any]:
    data = reconcile.collect_wallets(psql_json)
    if not isinstance(data, dict):
        raise RuntimeError("wallet snapshot query did not return a JSON object")
    return data


RECONCILE_CONVERGE_TIMEOUT_ENV = "GWLOAD_RECONCILE_CONVERGE_SECONDS"
RECONCILE_CONVERGE_POLL_ENV = "GWLOAD_RECONCILE_CONVERGE_POLL_SECONDS"
DEFAULT_RECONCILE_CONVERGE_TIMEOUT = 900
DEFAULT_RECONCILE_CONVERGE_POLL = 30
CONVERGE_MAX_RECORDED_POLLS = 120
CONVERGE_STABLE_READINGS_REQUIRED = 2


def _env_nonnegative_int(name: str, default: int, minimum: int = 0) -> int:
    raw = (os.environ.get(name) or "").strip()
    if not raw:
        return default
    try:
        value = int(raw)
    except ValueError:
        return default
    return value if value >= minimum else default


def collect_convergence_snapshot(since: str, until: str) -> dict[str, Any]:
    data = psql_json(reconcile.convergence_query(since, until))
    if not isinstance(data, dict):
        raise RuntimeError("convergence query did not return a JSON object")
    return data


def wait_for_reconcile_convergence(
    context: dict[str, Any],
    *,
    timeout_seconds: int | None = None,
    poll_seconds: int | None = None,
    query_runner: Any = None,
    sleep: Any = None,
) -> dict[str, Any]:
    """Wait until the V2 mirror / request log lag has drained before reconciling.

    2026-12-25（L7 收敛等待）：request_logs_with_current_month 由 V2 会话镜像
    派生，镜像写失败进 session_mirror_outbox 异步重放；压测结束后 outbox 需要
    数分钟才排空 ⇒ 立刻对账会把「尚未落库」误判成
    request_log_runner_accounting / no_ghost_bills FAIL（定向复测实测 4,526 条
    缺日志，数分钟后自动追平）。本函数只等待、不改断言：有界超时内轮询
    outbox 待重放行数 + 账本指向但缺 request_log 的行数 + 已落库行数，
    读数写入 reconciliation 输出。
    """
    since = str(context.get("started_at_utc") or "")
    runner_total = _to_int((context.get("runner_totals") or {}).get("total"))
    timeout = (
        _env_nonnegative_int(RECONCILE_CONVERGE_TIMEOUT_ENV, DEFAULT_RECONCILE_CONVERGE_TIMEOUT)
        if timeout_seconds is None else timeout_seconds
    )
    poll = (
        _env_nonnegative_int(RECONCILE_CONVERGE_POLL_ENV, DEFAULT_RECONCILE_CONVERGE_POLL, 1)
        if poll_seconds is None else poll_seconds
    )
    runner = query_runner or collect_convergence_snapshot
    sleeper = sleep or time.sleep
    started = time.monotonic()
    deadline = started + max(0, timeout)
    polls: list[dict[str, Any]] = []
    prev_total: int | None = None
    stable_readings = 0
    converged = False
    last_error: str | None = None
    final_snapshot: dict[str, int] | None = None
    while True:
        elapsed = round(time.monotonic() - started, 3)
        probe_until = now_utc()
        reading: dict[str, Any] = {"at_utc": probe_until, "elapsed_seconds": elapsed}
        try:
            snapshot = runner(since, probe_until)
            if not isinstance(snapshot, dict):
                raise RuntimeError("convergence snapshot is not a JSON object")
            last_error = None
            final_snapshot = {
                "outbox_pending": _to_int(snapshot.get("outbox_pending")),
                "missing_request_log": _to_int(snapshot.get("missing_request_log")),
                "db_total": _to_int(snapshot.get("db_total")),
            }
            reading.update(final_snapshot)
            total = final_snapshot["db_total"]
            if prev_total is not None and total == prev_total:
                stable_readings += 1
            else:
                stable_readings = 0
            prev_total = total
            total_settled = (
                runner_total <= 0
                or total >= runner_total
                or stable_readings >= CONVERGE_STABLE_READINGS_REQUIRED
            )
            if (
                final_snapshot["outbox_pending"] == 0
                and final_snapshot["missing_request_log"] == 0
                and total_settled
            ):
                converged = True
        except Exception as exc:  # noqa: BLE001 - best effort wait; assertions still decide
            last_error = f"{type(exc).__name__}: {str(exc)[:200]}"
            reading["error"] = last_error
            stable_readings = 0
        reading["converged"] = converged
        polls.append(reading)
        if converged:
            break
        if time.monotonic() >= deadline:
            break
        sleeper(poll)
    return {
        "converged": converged,
        "polls": len(polls),
        "elapsed_seconds": round(time.monotonic() - started, 3),
        "timeout_seconds": timeout,
        "poll_seconds": poll,
        "runner_total": runner_total,
        "final": final_snapshot,
        "last_error": last_error,
        "readings": polls[-CONVERGE_MAX_RECORDED_POLLS:],
        "until_utc": now_utc(),
    }


def mock_totals_from_snapshot(snapshot: dict[str, Any]) -> dict[str, int]:
    totals = {"requests_total": 0, "requests_success": 0, "requests_error": 0}
    ports = snapshot.get("ports") if isinstance(snapshot, dict) else {}
    if not isinstance(ports, dict):
        return totals
    for entry in ports.values():
        if not isinstance(entry, dict):
            continue
        metrics = entry.get("metrics")
        counters = metrics.get("counters") if isinstance(metrics, dict) else None
        if not isinstance(counters, dict):
            continue
        for key in totals:
            try:
                totals[key] += int(counters.get(key) or 0)
            except (TypeError, ValueError):
                continue
    return totals


def _to_int(value: Any) -> int:
    try:
        return int(value or 0)
    except (TypeError, ValueError):
        return 0


def step_run_seed(run_id: str, step_id: str) -> int:
    """Derive a stable, per-step request namespace from one campaign run."""
    digest = hashlib.sha256(f"{lib.CAMPAIGN_ID}:{run_id}:{step_id}".encode("utf-8")).digest()
    return int.from_bytes(digest[:8], "big") % 2_000_000_000 or 1


KEEP_GOING_ENV = "GWLOAD_KEEP_GOING"
RESOURCE_SAMPLING_ENV = "GWLOAD_RESOURCE_SAMPLING"
RESOURCE_SAMPLE_SECONDS_ENV = "GWLOAD_RESOURCE_SAMPLE_SECONDS"
MOCK_ROLE_PORTS: dict[str, list[int]] = {
    "healthy": [19080, 19081, 19082, 19083],
    "slow": [19084, 19085],
    "rate": [19086],
    "quota": [19087],
    "flaky": [19088, 19089],
    "constrained": [19090, 19091],
}
INJECTION_ERROR_MODES = {
    "server_error", "rate_limited", "quota_exceeded", "connection_refused",
    "broken_stream", "auth_error",
}


def _snapshot_port_view(snapshot: Any) -> dict[str, dict[str, Any]]:
    ports = snapshot.get("ports") if isinstance(snapshot, dict) else {}
    view: dict[str, dict[str, Any]] = {}
    if not isinstance(ports, dict):
        return view
    for raw_port, entry in ports.items():
        if not isinstance(entry, dict):
            continue
        metrics = entry.get("metrics") if isinstance(entry.get("metrics"), dict) else {}
        counters = metrics.get("counters") if isinstance(metrics.get("counters"), dict) else {}
        profile = entry.get("profile") if isinstance(entry.get("profile"), dict) else {}
        view[str(raw_port)] = {
            "requests_total": _to_int(counters.get("requests_total")),
            "requests_error": _to_int(counters.get("requests_error")),
            "mode": str(profile.get("mode") or ""),
        }
    return view


def step_injection_items(step: dict[str, Any]) -> list[dict[str, Any]]:
    inject = step.get("inject")
    if "inject" not in step:
        inject = lib.scenario_runtime(step.get("scenario", "")).get("inject")
    return [
        item for item in _injection_items(inject)
        if str(item.get("role", "")) not in ("", "reset_all")
    ]


def evaluate_step_evidence(step: dict[str, Any], snapshot: Any) -> dict[str, Any] | None:
    """Check that L5 fault injection was exercised and recovery re-admitted nodes.

    A step that never touches the injected mock ports proves nothing about
    failover; a recovery step that leaves any of the 12 ports without traffic
    did not show the recovered provider re-entering the candidate pool (J1).
    """
    scenario = str(step.get("scenario", ""))
    inject = step.get("inject")
    injections = step_injection_items(step)
    is_recovery = scenario == "recovery" or (
        not injections and inject is not None and "reset_all" in str(inject)
    )
    if not injections and not is_recovery:
        return None
    ports = _snapshot_port_view(snapshot)
    if not ports:
        return {"status": "UNKNOWN", "checks": [], "detail": "mock snapshot unavailable"}
    checks: list[dict[str, Any]] = []

    def add(name: str, ok: bool, detail: str) -> None:
        checks.append({"name": name, "status": "PASS" if ok else "FAIL", "detail": detail})

    if is_recovery:
        missing: list[str] = []
        serving = 0
        for port in lib.MOCK_PORTS:
            info = ports.get(str(port)) or {}
            got = _to_int(info.get("requests_total"))
            mode = str(info.get("mode") or "")
            if got > 0 and mode == "healthy":
                serving += 1
            else:
                missing.append(f"{port}:total={got}:mode={mode or '?'}")
        add(
            "recovery_all_ports_serving", not missing,
            f"ports_serving={serving}/{len(lib.MOCK_PORTS)}"
            + (f" missing={missing}" if missing else ""),
        )
    else:
        for item in injections:
            role = str(item.get("role", ""))
            profile = item.get("profile") if isinstance(item.get("profile"), dict) else {}
            mode = str(profile.get("mode") or "healthy")
            target_ports = list(MOCK_ROLE_PORTS.get(role) or (
                lib.MOCK_PORTS if role == "all" else []
            ))
            if not target_ports:
                add(f"injection_{role}", False, f"unknown mock role: {role}")
                continue
            issues: list[str] = []
            total = 0
            errors = 0
            for port in target_ports:
                info = ports.get(str(port)) or {}
                got = _to_int(info.get("requests_total"))
                err = _to_int(info.get("requests_error"))
                got_mode = str(info.get("mode") or "")
                total += got
                errors += err
                if got <= 0:
                    issues.append(f"{port}:no_requests")
                if mode and got_mode != mode:
                    issues.append(f"{port}:mode={got_mode or '?'}!=expected={mode}")
                expects_errors = mode in INJECTION_ERROR_MODES or (
                    _to_int(profile.get("token_quota_total")) > 0
                )
                if expects_errors and err <= 0:
                    issues.append(f"{port}:no_error_responses")
            add(
                f"injection_{role}", not issues,
                f"role={role} mode={mode} ports={target_ports} requests={total} "
                f"errors={errors}" + (f" issues={issues}" if issues else ""),
            )
    status = "PASS" if all(c["status"] == "PASS" for c in checks) else "FAIL"
    return {"status": status, "checks": checks}


def must_stop_after_step_failure(
    entry: dict[str, Any], summary: dict[str, Any], rc: int,
) -> bool:
    """Return True when failure is a guard/infra condition that must halt the run."""
    if entry.get("infra_error") or entry.get("rotation_error") or entry.get("restore_healthy_error"):
        return True
    if entry.get("failure_class") == "infra_slot_switch":
        return True
    if rc == 2 or _to_int(summary.get("exit_code")) == 2:
        return True
    error_classes = summary.get("error_classes")
    if isinstance(error_classes, dict) and (
        _to_int(error_classes.get("auth_error")) > 0
        or _to_int(error_classes.get("guard_violation")) > 0
    ):
        return True
    return False


def _parse_mem_mib(text: str) -> float | None:
    match = re.match(r"^\s*([0-9.]+)\s*([KMGTP]?i?B)\s*", text or "")
    if not match:
        return None
    value = float(match.group(1))
    unit = match.group(2).upper()
    factors = {
        "B": 1.0 / 1048576.0,
        "KB": 1.0 / 1024.0, "KIB": 1.0 / 1024.0,
        "MB": 1.0, "MIB": 1.0,
        "GB": 1024.0, "GIB": 1024.0,
        "TB": 1048576.0, "TIB": 1048576.0,
    }
    return round(value * factors.get(unit, 1.0), 2)


def _resource_command(port: int) -> str:
    return (
        "bash -s <<'GWEOF'\n"
        "date -u +%Y-%m-%dT%H:%M:%SZ\n"
        "echo '###docker'\n"
        # 蓝绿活跃槽可能是 a(8781) 或 b(8783)；此前只列 b/s，槽位切到 a 后
        # 活跃网关容器的 CPU/内存采样恒为 0（2026-12-25 v9 复测实测）。
        "docker stats --no-stream --format '{{.Name}}|{{.CPUPerc}}|{{.MemUsage}}|{{.PIDs}}' "
        "llm-gateway-211-a llm-gateway-211-b llm-gateway-211-s acc-pg17 salesdecorate-redis 2>/dev/null || true\n"
        "echo '###metrics'\n"
        "KEY=$(sed -n 's/^export LLM_GATEWAY_ADMIN_API_KEY=//p' "
        "/opt/llm-gateway-go-211/env/gateway.env | tr -d '\"' | tr -d \"'\" | head -1)\n"
        "printf 'Authorization: Bearer %s\\n' \"$KEY\" | curl -s -m 5 -H @- "
        f"http://127.0.0.1:{port}/metrics | "
        "grep -E '^(go_goroutines |process_resident_memory_bytes |process_open_fds |"
        "go_gc_duration_seconds_count |request_wal_events_total\\{)' || true\n"
        "echo '###pg'\n"
        "docker exec acc-pg17 psql -U postgres -d llm_gateway -At -F '|' -c "
        "\"select count(*), count(*) filter (where state='active'), "
        "count(*) filter (where wait_event_type='Lock') from pg_stat_activity "
        "where datname='llm_gateway';\" 2>/dev/null || true\n"
        "GWEOF\n"
    )


def parse_resource_sample(text: str, gateway_port: int | None = None) -> dict[str, Any]:
    lines = (text or "").splitlines()
    record: dict[str, Any] = {
        "ts_utc": lines[0].strip() if lines and lines[0].strip().endswith("Z") else now_utc(),
        "gateway_port": gateway_port,
        "docker": {},
        "gateway_metrics": {},
        "request_wal_events": {},
        "pg": {},
    }
    section = ""
    for raw_line in lines[1:]:
        line = raw_line.strip()
        if line.startswith("###"):
            section = line[3:].strip()
            continue
        if not line:
            continue
        if section == "docker":
            parts = line.split("|")
            if len(parts) < 4:
                continue
            name = parts[0].strip()
            try:
                cpu = float(parts[1].strip().rstrip("%"))
            except ValueError:
                cpu = None
            try:
                pids = int(parts[3].strip())
            except ValueError:
                pids = None
            record["docker"][name] = {
                "cpu_percent": cpu,
                "mem_mib": _parse_mem_mib(parts[2]),
                "pids": pids,
            }
        elif section == "metrics":
            if line.startswith("request_wal_events_total{"):
                match = re.match(
                    r'^request_wal_events_total\{event="([^"]+)"\}\s+([0-9.eE+-]+)$', line
                )
                if match:
                    record["request_wal_events"][match.group(1)] = int(float(match.group(2)))
            elif " " in line:
                name, value = line.split(" ", 1)
                try:
                    number = float(value.strip())
                except ValueError:
                    continue
                if name in ("go_goroutines", "process_open_fds", "go_gc_duration_seconds_count"):
                    record["gateway_metrics"][name] = int(number)
                elif name == "process_resident_memory_bytes":
                    record["gateway_metrics"]["rss_mib"] = round(number / 1048576.0, 2)
        elif section == "pg":
            parts = line.split("|")
            if len(parts) >= 3 and all(p.strip().isdigit() for p in parts[:3]):
                record["pg"] = {
                    "connections": int(parts[0]),
                    "active": int(parts[1]),
                    "lock_wait": int(parts[2]),
                }
    return record


def summarize_resource_samples(records: list[dict[str, Any]]) -> dict[str, Any]:
    valid = [r for r in records if isinstance(r, dict) and not r.get("error")]
    series: dict[str, list[float]] = {}
    wal_max: dict[str, int] = {}

    def add(key: str, value: Any) -> None:
        if isinstance(value, (int, float)) and not isinstance(value, bool):
            series.setdefault(key, []).append(float(value))

    for record in valid:
        docker = record.get("docker")
        if isinstance(docker, dict):
            for name, values in docker.items():
                if not isinstance(values, dict):
                    continue
                add(f"docker.{name}.cpu_percent", values.get("cpu_percent"))
                add(f"docker.{name}.mem_mib", values.get("mem_mib"))
                add(f"docker.{name}.pids", values.get("pids"))
        metrics = record.get("gateway_metrics")
        if isinstance(metrics, dict):
            for key, value in metrics.items():
                add(f"gateway.{key}", value)
        pg = record.get("pg")
        if isinstance(pg, dict):
            for key, value in pg.items():
                add(f"pg.{key}", value)
        wal = record.get("request_wal_events")
        if isinstance(wal, dict):
            for key, value in wal.items():
                wal_max[key] = max(wal_max.get(key, 0), _to_int(value))
    summary_series: dict[str, dict[str, float]] = {}
    for key in sorted(series):
        values = series[key]
        if values:
            summary_series[key] = {
                "min": round(min(values), 2),
                "max": round(max(values), 2),
                "avg": round(sum(values) / len(values), 2),
                "last": round(values[-1], 2),
            }
    result: dict[str, Any] = {
        "status": "COLLECTED" if valid else "UNKNOWN",
        "samples": len(records),
        "valid_samples": len(valid),
        "errors": len(records) - len(valid),
        "series": summary_series,
    }
    if wal_max:
        result["request_wal_event_max"] = wal_max
    return result


def _sample_existing_211_resources(port: int | None) -> dict[str, Any]:
    if not port:
        raise RuntimeError("gateway port unavailable for resource sampling")
    rc, out, err = ssh_run(lib.HOST_GATEWAY, _resource_command(port), timeout=15)
    if rc != 0 and not out.strip():
        raise RuntimeError(f"resource sample ssh rc={rc}: {(err or out)[:120]}")
    record = parse_resource_sample(out, port)
    if not record.get("docker") and not record.get("gateway_metrics") and not record.get("pg"):
        raise RuntimeError(f"empty resource sample: {(err or out)[:120]}")
    return record


class ResourceSampler:
    """Periodic 211-side resource/metrics sampler for J4/H2 evidence."""

    def __init__(self, gateway_url: str, out_path: Path, interval: float | None = None,
                 sampler_fn: Any = None):
        match = re.search(r":(\d+)(?:/|$)", gateway_url or "")
        self.port = int(match.group(1)) if match else None
        self.out_path = Path(out_path)
        if interval is None:
            raw = os.environ.get(RESOURCE_SAMPLE_SECONDS_ENV, "15")
            try:
                interval = float(raw)
            except ValueError:
                interval = 15.0
        self.interval = max(1.0, float(interval))
        self.sampler_fn = sampler_fn or _sample_existing_211_resources
        self.records: list[dict[str, Any]] = []
        self._lock = threading.Lock()
        self._stop = threading.Event()
        self.error: str | None = None
        self._thread = threading.Thread(target=self._run, name="resource-sampler", daemon=True)

    def start(self) -> None:
        self._thread.start()

    def _run(self) -> None:
        while not self._stop.is_set():
            try:
                record = self.sampler_fn(self.port)
            except Exception as exc:  # noqa: BLE001 - recorded in evidence, not fatal
                record = {"ts_utc": now_utc(), "error": f"{type(exc).__name__}: {str(exc)[:200]}"}
            with self._lock:
                self.records.append(record)
            if self._stop.wait(self.interval):
                break

    def stop(self) -> dict[str, Any]:
        self._stop.set()
        self._thread.join(timeout=max(5.0, min(self.interval, 30.0)))
        with self._lock:
            records = list(self.records)
        try:
            self.out_path.parent.mkdir(parents=True, exist_ok=True)
            with self.out_path.open("w", encoding="utf-8") as fh:
                for record in records:
                    fh.write(json.dumps(record, ensure_ascii=False) + "\n")
        except OSError as exc:
            self.error = f"{type(exc).__name__}: {str(exc)[:200]}"
        summary = summarize_resource_samples(records)
        summary["interval_seconds"] = self.interval
        if self.error:
            summary["write_error"] = self.error
        return summary


def run_reconciliation(context: dict[str, Any], write: bool = True) -> dict[str, Any]:
    since = str(context.get("started_at_utc") or "")
    until = str(context.get("until_utc") or now_utc())
    snapshot = reconcile.collect(psql_json, since, until)
    result = reconcile.evaluate(
        snapshot,
        context.get("wallet_before"),
        context.get("mock_totals"),
        context.get("runner_totals"),
    )
    result["campaign_id"] = lib.CAMPAIGN_ID
    result["target"] = lib.campaign_target()
    result["generated_at_utc"] = now_utc()
    result["run"] = {key: context.get(key) for key in ("run_id", "mode", "started_at_utc", "until_utc")}
    result["inputs"] = {
        "wallet_before_present": bool(context.get("wallet_before")),
        "wallet_before_error": context.get("wallet_before_error"),
        "mock_totals": context.get("mock_totals"),
        "runner_totals": context.get("runner_totals"),
        "convergence": context.get("convergence"),
    }
    if write:
        write_json(REPORTS_DIR / "reconciliation.json", result)
    return result


def reconciliation_rc(status: str) -> int:
    if status == "PASS":
        return 0
    if status == "FAIL":
        return 1
    return EXIT_UNKNOWN


def action_run(args: argparse.Namespace) -> int:
    lib.require_env_approval()
    mode = args.mode
    steps = lib.load_phase_plan(mode)
    keys_json = read_keys_from_client()
    copy_runner_to_client()
    run_id = dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%S") + f"-{time.time_ns() % 1_000_000_000:09d}"
    ROUNDS_DIR.mkdir(parents=True, exist_ok=True)
    results: list[dict[str, Any]] = []
    failed = False
    unknown = False
    should_reconcile = any(bool(step.get("reconcile")) for step in steps)
    keep_going = os.environ.get(KEEP_GOING_ENV) == "1"
    sampling_enabled = (
        lib.is_existing_211() and os.environ.get(RESOURCE_SAMPLING_ENV, "1") != "0"
    )
    run_started_at = now_utc()
    wallet_before: dict[str, Any] | None = None
    wallet_before_error: str | None = None
    if should_reconcile:
        try:
            wallet_before = collect_wallet_snapshot()
        except Exception as exc:
            wallet_before_error = f"{type(exc).__name__}: {str(exc)[:300]}"
    runner_totals = {"total": 0, "ok": 0, "fail": 0}
    mock_totals = {"requests_total": 0, "requests_success": 0, "requests_error": 0}
    mock_last = {"requests_total": 0, "requests_success": 0, "requests_error": 0}
    reconciliation_status: str | None = None
    partial_path = REPORTS_DIR / "run-summary.partial.json"
    progress_path = REPORTS_DIR / "run-progress.json"
    archive_dir = REPORTS_DIR / "runs" / run_id

    def build_summary(status: str, finished: bool) -> dict[str, Any]:
        return {
            "campaign_id": lib.CAMPAIGN_ID,
            "target": lib.campaign_target(),
            "mode": mode,
            "run_id": run_id,
            "status": status,
            "keep_going": keep_going,
            "started_at_utc": run_started_at,
            "runner_totals": dict(runner_totals),
            "mock_totals": dict(mock_totals),
            "reconciliation_status": reconciliation_status,
            "wallet_before_error": wallet_before_error,
            "steps": results,
            "finished_at_utc": now_utc() if finished else None,
        }

    def save_progress(status: str, **extra: Any) -> None:
        payload: dict[str, Any] = {
            "campaign_id": lib.CAMPAIGN_ID,
            "target": lib.campaign_target(),
            "mode": mode,
            "run_id": run_id,
            "status": status,
            "started_at_utc": run_started_at,
            "total_steps": len(steps),
            "completed_steps": len(results),
            "updated_at_utc": now_utc(),
        }
        payload.update(extra)
        write_json(progress_path, payload)

    def record_step(entry: dict[str, Any], step_id: str, index: int) -> None:
        results.append(entry)
        write_json(partial_path, build_summary("RUNNING", finished=False))
        save_progress(
            "RUNNING",
            current_step=step_id,
            step_index=index,
            last_step=step_id,
            last_status=entry.get("status"),
        )

    save_progress("RUNNING", current_step=None)
    for index, step in enumerate(steps):
        step_id = f"{index:02d}-{step['phase']}-{step['scenario']}"
        step_dir = ROUNDS_DIR / step_id
        step_dir.mkdir(parents=True, exist_ok=True)
        rotation = step.get("rotation")
        rotation_runner: RotationRunner | None = None
        reset_done = False
        clients = int(step.get("clients", 0))
        duration = int(step.get("duration_seconds", 0))
        entry: dict[str, Any] = {
            "step_id": step_id,
            "phase": step["phase"],
            "scenario": step["scenario"],
            "clients": clients,
            "duration_seconds": duration,
            "tiers": step.get("tiers", []),
            "started_at_utc": now_utc(),
        }
        save_progress(
            "RUNNING",
            current_step=step_id,
            step_index=index,
            current_step_started_at_utc=entry["started_at_utc"],
        )
        run_seed = step_run_seed(run_id, step_id)
        entry["run_seed"] = run_seed
        try:
            if rotation:
                _reset_mock_profiles()
                reset_done = True
                rotation_runner = RotationRunner(rotation)
                rotation_runner.start()
            else:
                reset_done = apply_step_mock_profile(step)
        except Exception as exc:
            if rotation_runner is not None:
                rotation_runner.stop()
            entry["status"] = "FAIL"
            entry["infra_error"] = f"{type(exc).__name__}: {str(exc)[:300]}"
            entry["finished_at_utc"] = now_utc()
            record_step(entry, step_id, index)
            failed = True
            break
        entry["mock_reset"] = reset_done
        if clients <= 0:
            wait_reconcile_window(duration)
            if step.get("reconcile"):
                context = {
                    "run_id": run_id,
                    "mode": mode,
                    "started_at_utc": run_started_at,
                    "until_utc": now_utc(),
                    "wallet_before": wallet_before,
                    "wallet_before_error": wallet_before_error,
                    "mock_totals": dict(mock_totals),
                    "runner_totals": dict(runner_totals),
                }
                # 2026-12-25: wait for the V2 mirror outbox / request-log lag to
                # drain before the accounting window is closed; the final
                # until_utc is stamped after convergence so late rows count.
                convergence = wait_for_reconcile_convergence(context)
                context["until_utc"] = convergence.pop("until_utc", now_utc())
                context["convergence"] = convergence
                entry["reconcile_convergence"] = convergence
                write_json(REPORTS_DIR / "reconciliation-input.json", context)
                rec = run_reconciliation(context)
                reconciliation_status = str(rec.get("status", "UNKNOWN"))
                entry["status"] = reconciliation_status
                entry["reconciliation_status"] = reconciliation_status
                if reconciliation_status == "FAIL":
                    failed = True
                elif reconciliation_status != "PASS":
                    unknown = True
            else:
                entry["status"] = "WAITED_RECONCILE_WINDOW"
                entry["note"] = "wait window completed; no reconciliation requested for this step"
            entry["finished_at_utc"] = now_utc()
            record_step(entry, step_id, index)
            if failed or unknown:
                break
            continue
        allow_args: list[str] = []
        for cls in step.get("allow_error_classes", []):
            allow_args += ["--allow-error-class", cls]
        gateway_url = lib.GATEWAY_URL
        if lib.is_existing_211():
            try:
                gateway_url = discover_existing_gateway_url()
            except Exception as exc:
                if rotation_runner is not None:
                    rotation_runner.stop()
                entry["status"] = "FAIL"
                entry["infra_error"] = (
                    f"gateway discovery failed: {type(exc).__name__}: {str(exc)[:300]}"
                )
                entry["finished_at_utc"] = now_utc()
                record_step(entry, step_id, index)
                failed = True
                break
        entry["gateway_url"] = gateway_url
        remote_env = f"PYTHONDONTWRITEBYTECODE=1 GWLOAD_GATEWAY_URL={gateway_url}"
        if lib.is_existing_211():
            remote_env = f"GWLOAD_TARGET=existing211 {remote_env}"
        remote_out = f"{REMOTE_RUNNER_DIR}/results/{run_id}/{step_id}"
        client_timeout = lib.client_timeout_seconds(str(step["scenario"]))
        entry["client_timeout_seconds"] = client_timeout
        command = (
            f"mkdir -p {remote_out} && cd {REMOTE_RUNNER_DIR} && "
            f"{remote_env} python3 load_runner.py "
            f"--model-manifest {REMOTE_RUNNER_DIR}/model-registry.json "
            f"--clients {clients} --duration-seconds {duration} "
            f"--tiers {','.join(step.get('tiers', ['short', 'medium', 'long']))} "
            f"--scenario {step['scenario']} --run-seed {run_seed} "
            f"--timeout-seconds {client_timeout} "
            f"--out-dir {remote_out} --keys-stdin "
            + " ".join(allow_args)
        )
        invocation_error: str | None = None
        recovered_summary: dict[str, Any] | None = None
        resource_sampler: ResourceSampler | None = None
        if sampling_enabled:
            try:
                resource_sampler = ResourceSampler(gateway_url, step_dir / "resources.jsonl")
                resource_sampler.start()
            except Exception as exc:  # noqa: BLE001 - sampling must not block traffic
                entry["resource_sampling_error"] = f"{type(exc).__name__}: {str(exc)[:200]}"
                resource_sampler = None
        try:
            rc, out, err = ssh_run(
                lib.HOST_CLIENT, command, input_text=keys_json,
                timeout=max(120, duration + client_timeout + 60),
            )
        except Exception as exc:
            invocation_error = f"runner invocation failed: {type(exc).__name__}: {str(exc)[:300]}"
            rc, out, err = 1, "", invocation_error
            # The remote runner may have completed even though the local SSH
            # channel Failed/expired; recover its summary before declaring an
            # infra failure.
            try:
                rec_rc, rec_out, _rec_err = ssh_run(
                    lib.HOST_CLIENT, f"cat {remote_out}/summary.json", timeout=30
                )
            except Exception:
                rec_rc, rec_out = 1, ""
            if rec_rc == 0 and rec_out.strip():
                try:
                    parsed = json.loads(rec_out)
                except json.JSONDecodeError:
                    try:
                        parsed = json.loads(rec_out.strip().splitlines()[-1])
                    except (json.JSONDecodeError, IndexError):
                        parsed = None
                if isinstance(parsed, dict) and "exit_code" in parsed:
                    recovered_summary = parsed
                    out = rec_out
                    err = ""
                    rc = int(parsed.get("exit_code", 1))
                    entry["invocation_error"] = invocation_error
        finally:
            if resource_sampler is not None:
                entry["resources"] = resource_sampler.stop()
                resource_sampler = None
        rotation_error: str | None = None
        restore_error: str | None = None
        if rotation_runner is not None:
            rotation_error = rotation_runner.stop()
            entry["rotation_slots"] = rotation_runner.slot_changes
            entry["rotation_cycles"] = rotation_runner.cycles
            if rotation_error:
                entry["rotation_error"] = rotation_error
            try:
                _set_all_healthy_profile()
            except Exception as exc:
                restore_error = f"{type(exc).__name__}: {str(exc)[:200]}"
                entry["restore_healthy_error"] = restore_error
        if recovered_summary is not None:
            summary = recovered_summary
        else:
            try:
                summary = json.loads([line for line in out.splitlines() if line.strip()][-1])
            except (json.JSONDecodeError, IndexError):
                summary = {"error": (err or out)[-400:], "exit_code": rc}
        if invocation_error and recovered_summary is None:
            entry["infra_error"] = invocation_error
        write_json(step_dir / "summary.json", summary)
        entry["runner_rc"] = rc
        entry["summary"] = {
            "total": summary.get("total"),
            "ok": summary.get("ok"),
            "fail": summary.get("fail"),
            "ok_rate": summary.get("ok_rate"),
            "p95_ms": summary.get("p95_ms"),
            "p99_ms": summary.get("p99_ms"),
            "error_classes": summary.get("error_classes"),
            "stopped_reason": summary.get("stopped_reason"),
            "exit_code": summary.get("exit_code", rc),
        }
        runner_totals["total"] += _to_int(summary.get("total"))
        runner_totals["ok"] += _to_int(summary.get("ok"))
        runner_totals["fail"] += _to_int(summary.get("fail"))
        entry["status"] = "PASS" if rc == 0 and summary.get("exit_code", 1) == 0 else "FAIL"
        if rotation_error or restore_error:
            entry["status"] = "FAIL"
        if lib.is_existing_211():
            # A parallel blue-green deployment can retire the slot this step
            # was pinned to. Record the switch and classify a transport-level
            # failure as infrastructure so the pipeline may retry it safely.
            try:
                url_after = discover_existing_gateway_url()
            except Exception as exc:
                entry["gateway_url_after_error"] = f"{type(exc).__name__}: {str(exc)[:200]}"
                if entry["status"] != "PASS":
                    entry.setdefault("failure_class", "infra_slot_switch")
                    entry.setdefault(
                        "infra_error",
                        "active 211 gateway discovery failed after step: "
                        f"{type(exc).__name__}: {str(exc)[:200]}",
                    )
            else:
                entry["gateway_url_after"] = url_after
                if url_after != gateway_url:
                    entry["slot_switched"] = True
                    if entry["status"] != "PASS":
                        entry["failure_class"] = "infra_slot_switch"
                        entry["infra_error"] = (
                            "active 211 gateway slot changed during step: "
                            f"{gateway_url} -> {url_after}"
                        )
        mock_snapshot: Any = None
        try:
            snapshot = mock_pool("snapshot")
            mock_snapshot = snapshot
            write_json(step_dir / "mock-snapshot.json", snapshot)
            post = mock_totals_from_snapshot(snapshot)
            baseline = ({"requests_total": 0, "requests_success": 0, "requests_error": 0}
                        if reset_done else mock_last)
            for key in mock_totals:
                delta = post.get(key, 0) - baseline.get(key, 0)
                if delta > 0:
                    mock_totals[key] += delta
            mock_last = post
            entry["mock_totals_step"] = {
                key: max(0, post.get(key, 0) - baseline.get(key, 0)) for key in mock_totals
            }
        except Exception as exc:
            entry["mock_snapshot_error"] = str(exc)
        fault_evidence = evaluate_step_evidence(step, mock_snapshot)
        if fault_evidence is not None:
            entry["fault_evidence"] = fault_evidence
            if fault_evidence["status"] == "FAIL":
                if entry.get("status") == "PASS":
                    entry["status"] = "FAIL"
                entry["fault_evidence_failure"] = True
            elif fault_evidence["status"] == "UNKNOWN":
                if entry.get("status") == "PASS":
                    entry["status"] = "UNKNOWN"
                entry["fault_evidence_unknown"] = True
        entry["finished_at_utc"] = now_utc()
        record_step(entry, step_id, index)
        if entry["status"] != "PASS":
            if entry["status"] == "FAIL":
                failed = True
            else:
                unknown = True
            if not keep_going:
                break
            if must_stop_after_step_failure(entry, summary, rc):
                break
    # 2026-12-25: reconcile even when an earlier step failed or the loop broke
    # early (e.g. rotation_error / infra stop). The old `not failed` guard left
    # reconciliation-input.json unwritten after an early exit, so L7 came back
    # UNKNOWN with no wallet_before evidence. The reconciliation is read-only
    # (DB queries + ledger evaluation); its verdict is reported alongside the
    # step failures instead of being skipped.
    if should_reconcile and reconciliation_status is None:
        context = {
            "run_id": run_id,
            "mode": mode,
            "started_at_utc": run_started_at,
            "until_utc": now_utc(),
            "wallet_before": wallet_before,
            "wallet_before_error": wallet_before_error,
            "mock_totals": dict(mock_totals),
            "runner_totals": dict(runner_totals),
        }
        if failed:
            context["partial_run"] = True
        convergence = wait_for_reconcile_convergence(context)
        context["until_utc"] = convergence.pop("until_utc", now_utc())
        context["convergence"] = convergence
        write_json(REPORTS_DIR / "reconciliation-input.json", context)
        try:
            rec = run_reconciliation(context)
        except Exception as exc:  # noqa: BLE001 - evidence gathering must not mask step failures
            reconciliation_status = "UNKNOWN"
            write_json(REPORTS_DIR / "reconciliation.json", {
                "status": "UNKNOWN",
                "error": f"{type(exc).__name__}: {str(exc)[:300]}",
                "run_id": run_id,
            })
            unknown = True
        else:
            reconciliation_status = str(rec.get("status", "UNKNOWN"))
            if reconciliation_status == "FAIL":
                failed = True
            elif reconciliation_status != "PASS":
                unknown = True
    if failed:
        overall = "FAIL"
    elif unknown:
        overall = "UNKNOWN"
    else:
        overall = "PASS"
    run_summary = build_summary(overall, finished=True)
    write_json(REPORTS_DIR / "run-summary.json", run_summary)
    write_json(archive_dir / "run-summary.json", run_summary)
    try:
        partial_path.unlink()
    except OSError:
        pass
    save_progress(
        overall,
        current_step=None,
        finished=True,
        finished_at_utc=run_summary["finished_at_utc"],
    )
    print(json.dumps(run_summary, ensure_ascii=False, indent=2))
    return reconciliation_rc(overall)


def action_reconcile(args: argparse.Namespace) -> int:
    lib.require_env_approval()
    raw_input = getattr(args, "input", "") or ""
    input_path = Path(raw_input) if raw_input else REPORTS_DIR / "reconciliation-input.json"
    context: dict[str, Any] = {}
    if input_path.exists():
        try:
            loaded = json.loads(input_path.read_text(encoding="utf-8"))
        except json.JSONDecodeError as exc:
            raise lib.CampaignGuardError(f"reconciliation input invalid JSON: {exc}") from exc
        if isinstance(loaded, dict):
            context = loaded
    elif not (getattr(args, "since", "") and getattr(args, "until", "")):
        raise lib.CampaignGuardError(
            "reconciliation-input.json missing; pass --input or both --since/--until"
        )
    if getattr(args, "since", ""):
        context["started_at_utc"] = args.since
    if getattr(args, "until", ""):
        context["until_utc"] = args.until
    if not context.get("started_at_utc"):
        raise lib.CampaignGuardError("reconciliation requires started_at_utc (--since or input file)")
    context.setdefault("until_utc", now_utc())
    result = run_reconciliation(context)
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return reconciliation_rc(str(result.get("status", "UNKNOWN")))


def action_report(_args: argparse.Namespace) -> int:
    summary_path = REPORTS_DIR / "run-summary.json"
    if not summary_path.exists():
        raise lib.CampaignGuardError("run-summary.json missing; run campaign first")
    run_summary = json.loads(summary_path.read_text(encoding="utf-8"))
    reconciliation: dict[str, Any] | None = None
    rec_path = REPORTS_DIR / "reconciliation.json"
    if rec_path.exists():
        try:
            loaded = json.loads(rec_path.read_text(encoding="utf-8"))
            if isinstance(loaded, dict):
                reconciliation = loaded
        except json.JSONDecodeError:
            reconciliation = None
    current_run_id = run_summary.get("run_id")
    if reconciliation and current_run_id:
        rec_run_id = (reconciliation.get("run") or {}).get("run_id")
        if rec_run_id != current_run_id:
            # A reconciliation from an earlier/manual window (or one without
            # run context) must not sign the current run.
            reconciliation = None
    run_status = str(run_summary.get("status", "UNKNOWN"))
    rec_status = str(reconciliation.get("status", "UNKNOWN")) if reconciliation else "NOT_EXECUTED"
    if run_status == "FAIL" or rec_status == "FAIL":
        overall = "FAIL"
    elif run_status == "UNKNOWN" or rec_status == "UNKNOWN":
        overall = "UNKNOWN"
    else:
        overall = "PASS"
    steps = run_summary.get("steps", [])
    runner_totals = run_summary.get("runner_totals") or {}
    mock_totals = run_summary.get("mock_totals") or {}
    resource_steps = [
        step for step in steps
        if isinstance(step.get("resources"), dict)
        and step["resources"].get("status") == "COLLECTED"
    ]
    resource_samples = sum(
        int((step.get("resources") or {}).get("valid_samples") or 0) for step in resource_steps
    )
    j4_line = (
        f"- J4 容量/资源曲线：`COLLECTED`（{len(resource_steps)} 步，采样 {resource_samples} 次）"
        if resource_steps
        else "- J4 容量/资源曲线：`UNKNOWN`（未采集到资源样本，容量结论保持 `UNKNOWN`）"
    )
    lines = [
        "# 网关并行高压 campaign 摘要（自动生成）",
        "",
        f"- 生成时间：{now_utc()}",
        f"- 目标环境：`{run_summary.get('target', lib.campaign_target())}`",
        f"- mode：`{run_summary.get('mode')}`",
        f"- run_id：`{run_summary.get('run_id')}`",
        f"- 总体：**{overall}**",
        f"- 流量 runner：`{run_status}`",
        f"- L7 对账：`{rec_status}`",
        f"- runner 总计：total={runner_totals.get('total', 0)} "
        f"ok={runner_totals.get('ok', 0)} fail={runner_totals.get('fail', 0)}",
        f"- mock 总计：requests_total={mock_totals.get('requests_total', 0)} "
        f"requests_success={mock_totals.get('requests_success', 0)} "
        f"requests_error={mock_totals.get('requests_error', 0)}",
        j4_line,
        "",
        "| 步骤 | scenario | clients | duration_s | total | ok_rate | p95_ms | p99_ms | error_classes | 结论 |",
        "|---|---|---:|---:|---:|---:|---:|---:|---|---|",
    ]
    for step in steps:
        summary = step.get("summary", {})
        lines.append(
            "| {id} | {sc} | {cl} | {du} | {tot} | {rate} | {p95} | {p99} | {err} | {st} |".format(
                id=step.get("step_id"),
                sc=step.get("scenario"),
                cl=step.get("clients"),
                du=step.get("duration_seconds"),
                tot=summary.get("total", "-"),
                rate=summary.get("ok_rate", "-"),
                p95=summary.get("p95_ms", "-"),
                p99=summary.get("p99_ms", "-"),
                err=json.dumps(summary.get("error_classes", {}), ensure_ascii=False)
                if summary.get("error_classes") is not None else "-",
                st=step.get("status"),
            )
        )
    problem_steps = [
        step for step in steps
        if step.get("infra_error") or step.get("failure_class") or step.get("slot_switched")
    ]
    if problem_steps:
        lines += ["", "## 步骤失败/中断详情", ""]
        for step in problem_steps:
            detail = str(
                step.get("infra_error")
                or step.get("failure_class")
                or ("active gateway slot switched during step")
            )
            suffix = f" [failure_class={step.get('failure_class')}]" if step.get("failure_class") else ""
            lines.append(f"- `{step.get('step_id')}`: {detail[:300]}{suffix}")
    fault_steps = [step for step in steps if isinstance(step.get("fault_evidence"), dict)]
    if fault_steps:
        lines += [
            "",
            "## L5 故障注入 / 恢复证据",
            "",
            "| 步骤 | scenario | 证据结论 | 检查 |",
            "|---|---|---|---|",
        ]
        for step in fault_steps:
            evidence = step["fault_evidence"]
            check_text = "; ".join(
                f"{item.get('name')}={item.get('status')}:{item.get('detail')}"
                for item in evidence.get("checks", [])
                if isinstance(item, dict)
            ).replace("|", "\\|")
            lines.append(
                f"| {step.get('step_id')} | {step.get('scenario')} | "
                f"{evidence.get('status')} | {check_text[:500]} |"
            )
    if resource_steps:
        lines += [
            "",
            "## 资源采样（J4/H2）",
            "",
            "| 步骤 | 样本 | gateway_cpu_max% | gateway_rss_max_MiB | goroutines_max | fds_max | pg_conn_max | redis_mem_max_MiB | wal_event_max |",
            "|---|---:|---:|---:|---:|---:|---:|---:|---|",
        ]
        for step in resource_steps:
            resources = step["resources"]
            series = resources.get("series") if isinstance(resources.get("series"), dict) else {}

            def _peak(*keys: str) -> Any:
                values = [
                    float(series[key]["max"]) for key in keys
                    if isinstance(series.get(key), dict) and series[key].get("max") is not None
                ]
                return round(max(values), 2) if values else "-"

            wal = resources.get("request_wal_event_max") or {}
            wal_text = json.dumps(wal, ensure_ascii=False) if wal else "-"
            lines.append(
                f"| {step.get('step_id')} | {resources.get('valid_samples', 0)} | "
                f"{_peak('docker.llm-gateway-211-a.cpu_percent', 'docker.llm-gateway-211-b.cpu_percent', 'docker.llm-gateway-211-s.cpu_percent')} | "
                f"{_peak('gateway.rss_mib', 'docker.llm-gateway-211-a.mem_mib', 'docker.llm-gateway-211-b.mem_mib', 'docker.llm-gateway-211-s.mem_mib')} | "
                f"{_peak('gateway.go_goroutines')} | {_peak('gateway.process_open_fds')} | "
                f"{_peak('pg.connections')} | {_peak('docker.salesdecorate-redis.mem_mib')} | "
                f"{wal_text[:200]} |"
            )
    if str(run_summary.get("mode")) == "full":
        phase_steps: dict[str, list[dict[str, Any]]] = {}
        for step in steps:
            phase_steps.setdefault(str(step.get("phase")), []).append(step)
        lines += [
            "",
            "## L1–L7 阶段判定",
            "",
            "| 阶段 | 状态 | 说明 |",
            "|---|---|---|",
        ]
        for phase in ("L1", "L2", "L3", "L4", "L5", "L6", "L7"):
            rows = phase_steps.get(phase, [])
            if phase == "L7":
                if reconciliation:
                    detail = f"L7 对账状态 {rec_status}"
                    status = rec_status
                else:
                    detail = "未执行（无 reconciliation.json）"
                    status = "NOT_EXECUTED"
            elif not rows:
                detail = "未执行"
                status = "NOT_EXECUTED"
            else:
                statuses = [str(row.get("status", "UNKNOWN")) for row in rows]
                if any(item == "FAIL" for item in statuses):
                    status = "FAIL"
                elif any(item not in ("PASS",) for item in statuses):
                    status = "UNKNOWN"
                else:
                    status = "PASS"
                detail = ", ".join(
                    f"{row.get('step_id')}={row.get('status')}" for row in rows
                )
            lines.append(f"| {phase} | {status} | {detail} |")
    lines += ["", "## L7 对账", ""]
    if reconciliation:
        assertions = reconciliation.get("assertions", [])
        counts = {"PASS": 0, "FAIL": 0, "UNKNOWN": 0}
        for assertion in assertions:
            key = str(assertion.get("status", "UNKNOWN"))
            counts[key] = counts.get(key, 0) + 1
        lines += [
            f"- 对账状态：**{rec_status}**",
            f"- 断言计数：`PASS={counts.get('PASS', 0)}` "
            f"`FAIL={counts.get('FAIL', 0)}` `UNKNOWN={counts.get('UNKNOWN', 0)}`",
            f"- 窗口：`{reconciliation.get('window', {}).get('since_utc')}` → "
            f"`{reconciliation.get('window', {}).get('until_utc')}`",
            "",
            "| 断言 | 状态 | 证据 |",
            "|---|---|---|",
        ]
        for assertion in assertions:
            detail = str(assertion.get("detail", "")).replace("|", "\\|")
            lines.append(f"| {assertion.get('id')} | {assertion.get('status')} | {detail} |")
        limitations = reconciliation.get("limitations") or []
        if limitations:
            lines += ["", "### 对账限制", ""]
            lines += [f"- {item}" for item in limitations]
        query_errors = reconciliation.get("query_errors") or {}
        if query_errors:
            lines += ["", "### 查询错误", ""]
            lines += [f"- `{key}`: {value}" for key, value in sorted(query_errors.items())]
    else:
        lines += [
            "- 未执行 L7 对账（`reconciliation.json` 不存在）；账务、session 完整性与容量结论保持 `UNKNOWN`。",
            "- L7 断言计数：`PASS=0` `FAIL=0` `UNKNOWN=11`（未执行）。",
        ]
    lines += [
        "",
        "## 结论边界",
        "",
        "- 流量结论来自 runner 侧汇总；账务/会话结论来自目标网关库只读对账（PASS/FAIL/UNKNOWN 分开签署）。",
        "- mock-v3 只提供聚合计数器，不能逐 request ID 对账；"
        + (
            "J4 资源曲线由 existing211 资源采样器采集（见上表），容量结论需按 J4 阈值另行判定。"
            if resource_steps
            else "J4 容量/资源曲线未采集（保持 UNKNOWN）。"
        ),
    ]
    if str(run_summary.get("target", lib.campaign_target())) == lib.TARGET_EXISTING_211:
        lines += [
            "- 测试数据保留：现有 211 网关库中保留 campaign 前缀数据"
            "（`gwload-*` 租户/组织/用户/钱包、`gwload-mock-*` provider/credential/model offer、"
            "60 把 campaign API key）；本轮未删除。",
        ]
    report_text = "\n".join(lines) + "\n"
    report_path = REPORTS_DIR / "campaign-summary.md"
    report_path.write_text(report_text, encoding="utf-8")
    if current_run_id:
        safe_run_id = re.sub(r"[^A-Za-z0-9._-]", "_", str(current_run_id))
        if safe_run_id:
            write_json(REPORTS_DIR / "runs" / safe_run_id / "run-summary.json", run_summary)
            archive_report = REPORTS_DIR / "runs" / safe_run_id / "campaign-summary.md"
            archive_report.parent.mkdir(parents=True, exist_ok=True)
            archive_report.write_text(report_text, encoding="utf-8")
    print(json.dumps({
        "report": str(report_path),
        "status": overall,
        "run_status": run_status,
        "reconciliation_status": rec_status,
    }, ensure_ascii=False))
    return reconciliation_rc(overall)


def action_ci(args: argparse.Namespace) -> int:
    approved = os.environ.get(lib.APPROVAL_ENV) == "1"
    if not approved:
        # Unapproved CI must not write any files (including evidence JSON) and
        # stays offline: no live SSH checks.
        rc, preflight_result = preflight(write_evidence=False, live=False)
        if rc != 0:
            return rc
        plan = plan_mode(args.mode)
        print(json.dumps({
            "status": "PENDING_ENV_APPROVAL",
            "message": f"preflight PASS; set {lib.APPROVAL_ENV}=1 with protected env file to run",
            "mode": args.mode,
            "preflight_status": preflight_result.get("status"),
            "plan_steps": len(plan.get("steps", [])),
            "evidence_written": False,
        }, ensure_ascii=False))
        return EXIT_APPROVAL
    with campaign_lock():
        rc, _preflight_result = preflight(write_evidence=True, live=True)
        if rc != 0:
            return rc
        plan = plan_mode(args.mode)
        write_json(REPORTS_DIR / f"plan-{args.mode}.json", plan)
        workflow_rc = 1
        env_started = False
        ownership: dict[str, bool] = {}
        try:
            up_rc = action_env_up(args)
            ownership = dict(getattr(args, "_env_up_ownership", {}))
            if up_rc != 0:
                workflow_rc = up_rc
            else:
                env_started = True
                if action_seed(args) != 0:
                    workflow_rc = 1
                else:
                    run_rc = action_run(args)
                    report_rc = action_report(args)
                    workflow_rc = run_rc if run_rc != 0 else report_rc
        finally:
            ownership = dict(getattr(args, "_env_up_ownership", ownership))
            if env_started or any(ownership.values()):
                cleanup_rc, cleanup = cleanup_environment(
                    argparse.Namespace(volumes=False),
                    stop_compose=bool(ownership.get("compose", env_started)),
                    stop_mock=bool(ownership.get("mock", env_started)),
                    remove_keys=env_started,
                    remove_config=bool(ownership.get("config", env_started)),
                    remove_source=bool(ownership.get("source", False)),
                )
            else:
                cleanup_rc, cleanup = 0, {
                    "skipped": True,
                    "reason": "env-up did not acquire cleanup ownership",
                    "finished_at_utc": now_utc(),
                }
            write_json(REPORTS_DIR / "env-down.json", {
                "campaign_id": lib.CAMPAIGN_ID,
                "started_at_utc": now_utc(),
                **cleanup,
            })
            if workflow_rc == 0 and cleanup_rc != 0:
                workflow_rc = cleanup_rc
        return workflow_rc


def _read_json_object(path: Path) -> dict[str, Any] | None:
    try:
        loaded = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError):
        return None
    return loaded if isinstance(loaded, dict) else None


def _file_signature(path: Path) -> tuple[int, int] | None:
    try:
        st = path.stat()
    except OSError:
        return None
    return (st.st_mtime_ns, st.st_size)


def classify_pipeline_failure(
    rc: int,
    run_summary: dict[str, Any] | None,
    summary_changed: bool,
) -> tuple[str, bool]:
    """Classify one pipeline attempt as (classification, retryable).

    Only infrastructure failures are retried automatically:
      - a step carrying infra_error / failure_class=infra_slot_switch;
      - an exception before run-summary was written (env-up/seed/SSH failure);
      - cleanup failure after a PASS run-summary.
    Traffic failures (unexplained gateway/upstream errors) and guard failures
    are never retried so real defects cannot be masked by retries.
    """
    if rc == 0:
        return "PASS", False
    if run_summary is not None and summary_changed:
        steps = run_summary.get("steps") or []
        infra_steps = [
            step for step in steps
            if isinstance(step, dict) and (
                step.get("infra_error")
                or step.get("failure_class") == "infra_slot_switch"
            )
        ]
        if infra_steps:
            return "INFRA_RETRYABLE", True
        status = str(run_summary.get("status") or "")
        if status == "PASS":
            return "CLEANUP_RETRYABLE", True
        if status == "UNKNOWN" or rc == EXIT_UNKNOWN:
            return "UNKNOWN", False
        return "TRAFFIC_FAIL", False
    if rc == EXIT_APPROVAL:
        return "APPROVAL_REQUIRED", False
    if rc == 2:
        return "GUARD_FAIL", False
    if rc == EXIT_UNKNOWN:
        return "UNKNOWN", False
    return "INFRA_RETRYABLE", True


def action_pipeline(args: argparse.Namespace) -> int:
    """Run smoke gate then full campaign with bounded infra-only retries."""
    lib.require_env_approval()
    smoke_attempts = max(1, int(getattr(args, "smoke_attempts", 3)))
    full_attempts = max(1, int(getattr(args, "full_attempts", 3)))
    retry_backoff = float(getattr(args, "retry_backoff_seconds", 5.0))
    summary_path = REPORTS_DIR / "run-summary.json"
    attempts_log: list[dict[str, Any]] = []
    stages: dict[str, dict[str, Any]] = {}
    overall = "FAIL"
    final_rc = 1
    with campaign_lock():
        for mode, max_attempts in (("smoke", smoke_attempts), ("full", full_attempts)):
            stage_status = "FAIL"
            stage_rc = 1
            for attempt in range(1, max_attempts + 1):
                before_sig = _file_signature(summary_path)
                stage_args = argparse.Namespace(**vars(args))
                stage_args.mode = mode
                started = now_utc()
                attempt_error = ""
                try:
                    stage_rc = int(action_ci(stage_args))
                except lib.ApprovalRequired as exc:
                    stage_rc = EXIT_APPROVAL
                    attempt_error = str(exc)
                except lib.CampaignGuardError as exc:
                    stage_rc = 2
                    attempt_error = f"{type(exc).__name__}: {str(exc)[:400]}"
                except Exception as exc:  # noqa: BLE001 - classified and recorded
                    stage_rc = 1
                    attempt_error = f"{type(exc).__name__}: {str(exc)[:400]}"
                after_sig = _file_signature(summary_path)
                changed = before_sig != after_sig
                run_summary = _read_json_object(summary_path) if changed else None
                classification, retryable = classify_pipeline_failure(
                    stage_rc, run_summary, changed
                )
                if attempt_error and classification == "INFRA_RETRYABLE":
                    retryable = True
                record = {
                    "mode": mode,
                    "attempt": attempt,
                    "max_attempts": max_attempts,
                    "rc": stage_rc,
                    "classification": classification,
                    "retryable": retryable,
                    "run_id": (run_summary or {}).get("run_id"),
                    "run_status": (run_summary or {}).get("status"),
                    "error": attempt_error,
                    "started_at_utc": started,
                    "finished_at_utc": now_utc(),
                }
                attempts_log.append(record)
                if stage_rc == 0:
                    stage_status = "PASS"
                    break
                stage_status = classification
                if not retryable:
                    break
                if attempt < max_attempts:
                    time.sleep(retry_backoff)
            stages[mode] = {
                "status": stage_status,
                "rc": stage_rc,
                "attempts": sum(1 for item in attempts_log if item["mode"] == mode),
            }
            if stage_rc != 0:
                overall = "UNKNOWN" if stage_status == "UNKNOWN" else "FAIL"
                final_rc = stage_rc
                break
        else:
            overall = "PASS"
            final_rc = 0
    result = {
        "campaign_id": lib.CAMPAIGN_ID,
        "target": lib.campaign_target(),
        "status": overall,
        "rc": final_rc,
        "smoke_attempts": smoke_attempts,
        "full_attempts": full_attempts,
        "stages": stages,
        "attempts": attempts_log,
        "finished_at_utc": now_utc(),
    }
    write_json(REPORTS_DIR / "pipeline-summary.json", result)
    print(json.dumps(result, ensure_ascii=False))
    return final_rc


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Gateway parallel campaign orchestrator")
    sub = parser.add_subparsers(dest="command", required=True)
    pre = sub.add_parser("preflight")
    pre.add_argument("--write-evidence", action="store_true")
    pre.add_argument("--live", action="store_true")
    plan_parser = sub.add_parser("plan")
    plan_parser.add_argument("--mode", choices=sorted(lib.MODE_PHASES.keys()), default="smoke")
    for name in ("env-up", "env-down", "seed", "run", "ci"):
        p = sub.add_parser(name)
        p.add_argument("--env-file", default="")
        if name in ("run", "ci"):
            p.add_argument("--mode", choices=sorted(lib.MODE_PHASES.keys()), default=("smoke" if name == "run" else "ci"))
        if name == "env-down":
            p.add_argument("--volumes", action="store_true")
    pipe = sub.add_parser("pipeline")
    pipe.add_argument("--env-file", default="")
    pipe.add_argument("--smoke-attempts", type=int, default=3)
    pipe.add_argument("--full-attempts", type=int, default=3)
    pipe.add_argument("--retry-backoff-seconds", type=float, default=5.0)
    rec = sub.add_parser("reconcile")
    rec.add_argument("--env-file", default="")
    rec.add_argument("--input", default="")
    rec.add_argument("--since", default="")
    rec.add_argument("--until", default="")
    sub.add_parser("report")
    args = parser.parse_args(argv)
    try:
        if args.command == "preflight":
            rc, result = preflight(args.write_evidence, live=args.live)
            print(json.dumps(result, ensure_ascii=False, indent=2))
            return rc
        if args.command == "plan":
            print(json.dumps(plan_mode(args.mode), ensure_ascii=False, indent=2))
            return 0
        if args.command == "env-up":
            return action_env_up(args)
        if args.command == "env-down":
            return action_env_down(args)
        if args.command == "seed":
            return action_seed(args)
        if args.command == "run":
            return action_run(args)
        if args.command == "reconcile":
            return action_reconcile(args)
        if args.command == "report":
            return action_report(args)
        if args.command == "ci":
            return action_ci(args)
        if args.command == "pipeline":
            return action_pipeline(args)
    except lib.ApprovalRequired as exc:
        print(f"CAMPAIGN_APPROVAL_REQUIRED {exc}", file=sys.stderr)
        return EXIT_APPROVAL
    except lib.CampaignGuardError as exc:
        print(f"CAMPAIGN_GUARD_FAIL {exc}", file=sys.stderr)
        return 2
    except Exception as exc:
        print(f"CAMPAIGN_ERROR {type(exc).__name__}: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
