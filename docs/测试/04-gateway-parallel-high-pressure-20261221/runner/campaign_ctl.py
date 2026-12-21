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
"""
from __future__ import annotations

import argparse
import datetime as dt
import hashlib
import json
import os
import stat
import subprocess
import sys
import time
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))
import campaign_lib as lib  # noqa: E402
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
        ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", host, command],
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


def mock_pool(*args: str) -> dict[str, Any]:
    rc, out, err = run_cmd(
        [sys.executable, str(RUNNER_DIR / "mock_pool.py"), *args],
        timeout=180,
        env=os.environ.copy(),
    )
    if rc != 0:
        raise RuntimeError(f"mock_pool {' '.join(args)} failed rc={rc}: {err.strip() or out.strip()}")
    return json.loads(out)


def compose_remote_cmd(compose_subcommand: str) -> str:
    return (
        f"cd {REMOTE_CONFIG_DIR}/03-env-deploy && "
        "docker compose --env-file ../isolated-stack.env "
        f"-f compose.gateway-isolated.yml {compose_subcommand}"
    )


def preflight(write_evidence: bool) -> tuple[int, dict[str, Any]]:
    checks: list[dict[str, Any]] = []

    def add(check_id: str, ok: bool, detail: str) -> None:
        checks.append({"id": check_id, "ok": ok, "detail": detail})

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
    env_example = (COMPOSE_DIR / "isolated-stack.env.example").read_text(encoding="utf-8")
    secret_leak = any(marker in env_example for marker in ("sk-", "Bearer "))
    add("ENV-EXAMPLE", "GENERATE_IN_SECRET_STORE" in env_example and not secret_leak,
        "placeholders only" if not secret_leak else "secret-like value found")
    try:
        mp = mock_pool("plan")
        add("MOCK-POOL-PLAN", len(mp.get("instances", [])) == 12, f"instances={len(mp.get('instances', []))}")
    except Exception as exc:
        add("MOCK-POOL-PLAN", False, str(exc))
    add("NO-SERVICE-TOUCHED", True, "preflight is offline; no SSH/docker/network calls")
    status = "PASS" if all(c["ok"] for c in checks) else "FAIL"
    result = {
        "campaign_id": lib.CAMPAIGN_ID,
        "checked_at_utc": now_utc(),
        "status": status,
        "checks": checks,
    }
    if write_evidence:
        write_json(REPORTS_DIR / "preflight.json", result)
    return (0 if status == "PASS" else 1), result


def plan_mode(mode: str) -> dict[str, Any]:
    steps = lib.load_phase_plan(mode)
    return {
        "campaign_id": lib.CAMPAIGN_ID,
        "mode": mode,
        "description": lib.MODE_PHASES[mode]["description"],
        "approval_env": f"{lib.APPROVAL_ENV}=1",
        "gateway_url": lib.GATEWAY_URL,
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


def action_env_up(args: argparse.Namespace) -> int:
    lib.require_env_approval()
    env_path = resolve_env_file(args)
    values = parse_env_file(env_path)
    env_text = env_path.read_text(encoding="utf-8")
    evidence: dict[str, Any] = {
        "campaign_id": lib.CAMPAIGN_ID,
        "started_at_utc": now_utc(),
        "env_file_sha256": hashlib.sha256(env_text.encode("utf-8")).hexdigest()[:16],
    }
    evidence["mock"] = mock_pool("up")
    if evidence["mock"].get("status") != "up":
        raise RuntimeError("mock pool did not reach healthy state")

    rc, out, err = ssh_run(lib.HOST_GATEWAY, f"mkdir -p {REMOTE_CONFIG_DIR}/03-env-deploy")
    if rc != 0:
        raise RuntimeError(f"mkdir on gateway host failed: {err or out}")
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

    sync_source = os.environ.get("GWLOAD_SYNC_SOURCE") == "1"
    if sync_source:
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
        evidence["error"] = (err or out)[:600]
        write_json(REPORTS_DIR / "env-up.json", evidence)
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
    rc, containers, _ = ssh_run(
        lib.HOST_GATEWAY,
        "docker ps --format '{{.Names}} {{.Status}}' | grep '^gw-loadtest-' | sort",
    )
    evidence.update(
        {
            "gateway_health": gateway_ok,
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
    return 0 if gateway_ok else 1


def action_env_down(args: argparse.Namespace) -> int:
    lib.require_env_approval()
    evidence: dict[str, Any] = {"campaign_id": lib.CAMPAIGN_ID, "started_at_utc": now_utc()}
    down_cmd = "down -v" if getattr(args, "volumes", False) else "down"
    rc, out, err = ssh_run(lib.HOST_GATEWAY, compose_remote_cmd(down_cmd), timeout=180)
    evidence["compose_down"] = {"rc": rc, "detail": (err or out)[:300]}
    evidence["mock"] = mock_pool("down")
    rc, out, _ = ssh_run(lib.HOST_CLIENT, f"rm -f {REMOTE_RUNNER_DIR}/api_keys.json")
    evidence["keys_file_removed"] = rc == 0
    evidence["finished_at_utc"] = now_utc()
    write_json(REPORTS_DIR / "env-down.json", evidence)
    print(json.dumps(evidence, ensure_ascii=False, indent=2))
    return 0 if rc == 0 else 1


def action_seed(args: argparse.Namespace) -> int:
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


def apply_step_mock_profile(step: dict[str, Any]) -> None:
    inject = step.get("inject")
    scenario = step.get("scenario", "")
    if isinstance(inject, dict):
        role = str(inject.get("role", ""))
        profile = inject.get("profile", {})
        if role == "reset_all":
            mock_pool("reset")
            mock_pool("profile", "--role", "healthy", "--profile-json", "{}")
        else:
            mock_pool("profile", "--role", role, "--profile-json", json.dumps(profile))
        return
    if scenario in ("healthy", "recovery_healthy", "converge", "soak_mixed"):
        mock_pool("reset")
        mock_pool("profile", "--role", "healthy", "--profile-json", "{}")


def action_run(args: argparse.Namespace) -> int:
    lib.require_env_approval()
    mode = args.mode
    steps = lib.load_phase_plan(mode)
    keys_json = read_keys_from_client()
    copy_runner_to_client()
    run_id = dt.datetime.now().strftime("%Y%m%d-%H%M%S")
    ROUNDS_DIR.mkdir(parents=True, exist_ok=True)
    results: list[dict[str, Any]] = []
    failed = False
    for index, step in enumerate(steps):
        step_id = f"{index:02d}-{step['phase']}-{step['scenario']}"
        step_dir = ROUNDS_DIR / step_id
        step_dir.mkdir(parents=True, exist_ok=True)
        apply_step_mock_profile(step)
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
        if clients <= 0:
            entry["status"] = "SKIPPED_RECONCILE_WINDOW"
            entry["note"] = "L7 converge/reconcile handled externally; waiting window only"
            results.append(entry)
            continue
        allow_args: list[str] = []
        for cls in step.get("allow_error_classes", []):
            allow_args += ["--allow-error-class", cls]
        remote_out = f"{REMOTE_RUNNER_DIR}/results/{run_id}/{step_id}"
        command = (
            f"mkdir -p {remote_out} && cd {REMOTE_RUNNER_DIR} && "
            f"GWLOAD_GATEWAY_URL={lib.GATEWAY_URL} python3 load_runner.py "
            f"--model-manifest {REMOTE_RUNNER_DIR}/model-registry.json "
            f"--clients {clients} --duration-seconds {duration} "
            f"--tiers {','.join(step.get('tiers', ['short', 'medium', 'long']))} "
            f"--scenario {step['scenario']} --out-dir {remote_out} --keys-stdin "
            + " ".join(allow_args)
        )
        rc, out, err = ssh_run(lib.HOST_CLIENT, command, input_text=keys_json, timeout=max(120, duration + 120))
        summary: dict[str, Any] = {}
        try:
            summary = json.loads([line for line in out.splitlines() if line.strip()][-1])
        except (json.JSONDecodeError, IndexError):
            summary = {"error": (err or out)[-400:], "exit_code": rc}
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
        entry["status"] = "PASS" if rc == 0 and summary.get("exit_code", 1) == 0 else "FAIL"
        try:
            write_json(step_dir / "mock-snapshot.json", mock_pool("snapshot", "--out", ""))
        except Exception as exc:
            entry["mock_snapshot_error"] = str(exc)
        entry["finished_at_utc"] = now_utc()
        results.append(entry)
        if entry["status"] != "PASS":
            failed = True
            break
    run_summary = {
        "campaign_id": lib.CAMPAIGN_ID,
        "mode": mode,
        "run_id": run_id,
        "status": "FAIL" if failed else "PASS",
        "steps": results,
        "finished_at_utc": now_utc(),
    }
    write_json(REPORTS_DIR / "run-summary.json", run_summary)
    print(json.dumps(run_summary, ensure_ascii=False, indent=2))
    return 0 if not failed else 1


def action_report(_args: argparse.Namespace) -> int:
    summary_path = REPORTS_DIR / "run-summary.json"
    if not summary_path.exists():
        raise lib.CampaignGuardError("run-summary.json missing; run campaign first")
    run_summary = json.loads(summary_path.read_text(encoding="utf-8"))
    lines = [
        "# 网关并行高压 campaign 摘要（自动生成）",
        "",
        f"- 生成时间：{now_utc()}",
        f"- mode：`{run_summary.get('mode')}`",
        f"- run_id：`{run_summary.get('run_id')}`",
        f"- 总体：**{run_summary.get('status')}**",
        "",
        "| 步骤 | scenario | clients | duration_s | total | ok_rate | p95_ms | p99_ms | error_classes | 结论 |",
        "|---|---|---:|---:|---:|---:|---:|---:|---|---|",
    ]
    for step in run_summary.get("steps", []):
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
    lines += [
        "",
        "## 结论边界",
        "",
        "- 本摘要只汇总 runner 侧的请求统计；账务对账、session 完整性与 J4 容量结论必须在 L7 对账后另行签署。",
        "- 未执行 L7 时，容量与账务项保持 `UNKNOWN`。",
    ]
    report_path = REPORTS_DIR / "campaign-summary.md"
    report_path.write_text("\n".join(lines) + "\n", encoding="utf-8")
    print(json.dumps({"report": str(report_path), "status": run_summary.get("status")}, ensure_ascii=False))
    return 0 if run_summary.get("status") == "PASS" else 1


def action_ci(args: argparse.Namespace) -> int:
    rc, preflight_result = preflight(write_evidence=True)
    if rc != 0:
        return rc
    plan = plan_mode(args.mode)
    write_json(REPORTS_DIR / f"plan-{args.mode}.json", plan)
    if os.environ.get(lib.APPROVAL_ENV) != "1":
        print(json.dumps({"status": "PENDING_ENV_APPROVAL",
                          "message": f"preflight PASS; set {lib.APPROVAL_ENV}=1 with protected env file to run",
                          "mode": args.mode}, ensure_ascii=False))
        return EXIT_APPROVAL
    up_rc = action_env_up(args)
    if up_rc != 0:
        return up_rc
    try:
        if action_seed(args) != 0:
            return 1
        run_rc = action_run(args)
        report_rc = action_report(args)
        return 0 if run_rc == 0 and report_rc == 0 else 1
    finally:
        action_env_down(argparse.Namespace(volumes=False))


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Gateway parallel campaign orchestrator")
    sub = parser.add_subparsers(dest="command", required=True)
    pre = sub.add_parser("preflight")
    pre.add_argument("--write-evidence", action="store_true")
    plan_parser = sub.add_parser("plan")
    plan_parser.add_argument("--mode", choices=sorted(lib.MODE_PHASES.keys()), default="smoke")
    for name in ("env-up", "env-down", "seed", "run", "ci"):
        p = sub.add_parser(name)
        p.add_argument("--env-file", default="")
        if name in ("run", "ci"):
            p.add_argument("--mode", choices=sorted(lib.MODE_PHASES.keys()), default=("smoke" if name == "run" else "ci"))
        if name == "env-down":
            p.add_argument("--volumes", action="store_true")
    sub.add_parser("report")
    args = parser.parse_args(argv)
    try:
        if args.command == "preflight":
            rc, result = preflight(args.write_evidence)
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
        if args.command == "report":
            return action_report(args)
        if args.command == "ci":
            return action_ci(args)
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
