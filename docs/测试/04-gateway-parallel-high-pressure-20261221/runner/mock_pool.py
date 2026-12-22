#!/usr/bin/env python3
"""Control the 12 mock-v3 processes on 192.168.31.30 (host Python).

Only ports 19080-19091 are ever touched. Legacy 8086/8090/8899 are rejected.
`plan` is fully offline; write actions require GWLOAD_ENV_APPROVED=1.
"""
from __future__ import annotations

import argparse
import json
import shlex
import subprocess
import sys
import time
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))
import campaign_lib as lib  # noqa: E402

REPO_ROOT = Path(__file__).resolve().parents[4]
MOCK_SERVER = REPO_ROOT / "scripts" / "mocks" / "llm-mock-upstream" / "server-v3.py"
REMOTE_DIR = "/tmp/gwload-mock-20261221"
ROLE_PORTS: dict[str, list[int]] = {
    "healthy": [19080, 19081, 19082, 19083],
    "slow": [19084, 19085],
    "rate": [19086],
    "quota": [19087],
    "flaky": [19088, 19089],
    "constrained": [19090, 19091],
}
# Synthetic alias covering all 12 campaign ports; kept after the concrete roles
# so mock_role(port) still reports the per-port role.
ROLE_PORTS["all"] = list(lib.MOCK_PORTS)
ROLE_PROFILES: dict[str, dict[str, Any]] = {
    "healthy": {
        "mode": "healthy",
        "latency_distribution": "uniform",
        "latency_min_ms": 20,
        "latency_max_ms": 120,
        "concurrency_limit": 0,
        "rpm_limit": 0,
        "token_quota_total": 0,
    },
    "slow": {
        "mode": "healthy",
        "latency_distribution": "uniform",
        "latency_min_ms": 2000,
        "latency_max_ms": 8000,
    },
    "rate": {"mode": "healthy", "rpm_limit": 30},
    "quota": {"mode": "healthy", "token_quota_total": 1000, "token_quota_window_seconds": 60},
    "flaky": {"mode": "flaky"},
    "constrained": {"mode": "healthy", "concurrency_limit": 2, "concurrency_overflow": "reject"},
}


def ssh(host: str, command: str, timeout: int = 20) -> tuple[int, str]:
    proc = subprocess.run(
        [
            "ssh",
            "-o",
            "BatchMode=yes",
            "-o",
            "ConnectTimeout=8",
            host,
            command,
        ],
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        timeout=timeout,
    )
    return proc.returncode, proc.stdout.strip()


def scp_to(host: str, source: Path, target: str) -> tuple[int, str]:
    proc = subprocess.run(
        ["scp", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", str(source), f"{host}:{target}"],
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        timeout=30,
    )
    return proc.returncode, proc.stdout.strip()


def mock_role(port: int) -> str:
    for role, ports in ROLE_PORTS.items():
        if port in ports:
            return role
    raise lib.CampaignGuardError(f"port {port} has no role")


def instances() -> list[dict[str, Any]]:
    out = []
    for port in lib.MOCK_PORTS:
        role = mock_role(port)
        out.append(
            {
                "port": lib.validate_mock_port(port),
                "host": lib.HOST_MOCK,
                "token": lib.MOCK_TOKENS[port],
                "role": role,
                "state_file": f"{REMOTE_DIR}/state-{port}.json",
                "pid_file": f"{REMOTE_DIR}/pid-{port}",
                "log_file": f"{REMOTE_DIR}/log-{port}.txt",
                "profile": ROLE_PROFILES[role],
            }
        )
    return out


def plan() -> dict[str, Any]:
    return {
        "campaign_id": lib.CAMPAIGN_ID,
        "host": lib.HOST_MOCK,
        "remote_dir": REMOTE_DIR,
        "server_script": str(MOCK_SERVER),
        "models": list(lib.ALL_MODEL_IDS),
        "ports": list(lib.MOCK_PORTS),
        "forbidden_ports": list(lib.LEGACY_MOCK_PORTS),
        "roles": ROLE_PORTS,
        "instances": instances(),
        "actions": {
            "up": "scp server-v3.py then start 12 detached Python processes with pid/state files",
            "down": "kill only PIDs recorded in pid files after command identity check",
            "profile": "POST /admin/profile on selected role ports",
            "reset": "POST /admin/reset on all campaign ports",
            "snapshot": "GET /admin/metrics,/admin/profile,/admin/quota on all ports",
        },
        "plan_only": True,
    }


def mock_start_command(
    port: int,
    token: str,
    state_file: str,
    profile_json: str,
    mock_models: str,
) -> str:
    """Build the remote command that ensures one mock instance is running.

    ★ 2026-12-22（12h 审计轮 · F6）：「already」分支**不应用 MOCK_MODELS**
    ⇒ 上一轮已起的 mock 仍按**旧模型目录**跑（例如 350c68eed5 限制模型目录
    之前起的进程仍暴露 gpt-4o / glm-4）⇒ 压测打到不该暴露的模型。
    ⇒ already 分支改为**核对运行中进程的环境**：MOCK_MODELS 与当前目录不一致
    ⇒ 按本脚本自己的 pid 文件停掉并按当前环境重启（echo restarted）。

    ★ 停进程前先认领：只在 /proc/<pid>/cmdline 仍是 server-v3.py 时才停
    （PID 被别的进程复用 ⇒ 不动它，echo already），避免误杀他人进程。
    """
    start = (
        f"nohup env MOCK_PORT={port} MOCK_TOKEN={shlex.quote(token)} "
        f"MOCK_MODELS={shlex.quote(mock_models)} "
        f"MOCK_STATE_FILE={shlex.quote(state_file)} "
        f"MOCK_PROFILE_JSON={shlex.quote(profile_json)} "
        f"python3 server-v3.py > log-{port}.txt 2>&1 < /dev/null & "
        f"echo $! > pid-{port}; "
    )
    return (
        f"cd {shlex.quote(REMOTE_DIR)} && "
        f"MOCK_MODELS_EXPECT={shlex.quote(mock_models)} && "
        f"if [ -f pid-{port} ] && kill -0 \"$(cat pid-{port})\" 2>/dev/null; then "
        # ★ 这两行必须带 f 前缀：pid 文件名要按本实例插值（写成普通字符串
        #   ⇒ 字面量 "pid-{port}" 落到远端 ⇒ 读不到 environ ⇒ 核对恒失效）。
        f"_cur_models=\"$(tr '\\0' '\\n' < /proc/$(cat pid-{port})/environ 2>/dev/null "
        f"| sed -n 's/^MOCK_MODELS=//p')\"; "
        f"_cur_cmd=\"$(tr '\\0' ' ' < /proc/$(cat pid-{port})/cmdline 2>/dev/null)\"; "
        "if [ \"$_cur_models\" = \"$MOCK_MODELS_EXPECT\" ]; then echo already; "
        "elif echo \"$_cur_cmd\" | grep -q 'server-v3.py'; then "
        f"kill \"$(cat pid-{port})\" 2>/dev/null; sleep 1; "
        f"{start}echo restarted; "
        "else echo already; fi; "
        f"else {start}echo started; fi"
    )


def action_up() -> dict[str, Any]:
    if not MOCK_SERVER.exists():
        raise lib.CampaignGuardError(f"mock server missing: {MOCK_SERVER}")
    rc, out = ssh(lib.HOST_MOCK, f"mkdir -p {shlex.quote(REMOTE_DIR)}")
    if rc != 0:
        raise RuntimeError(f"remote mkdir failed rc={rc}: {out}")
    rc, out = scp_to(lib.HOST_MOCK, MOCK_SERVER, f"{REMOTE_DIR}/server-v3.py")
    if rc != 0:
        raise RuntimeError(f"scp failed rc={rc}: {out}")
    started: list[int] = []
    mock_models = ",".join(lib.ALL_MODEL_IDS)
    for item in instances():
        port = item["port"]
        profile_json = json.dumps(ROLE_PROFILES[item["role"]], separators=(",", ":"))
        remote = mock_start_command(
            port, item["token"], item["state_file"], profile_json, mock_models
        )
        rc, out = ssh(lib.HOST_MOCK, remote)
        if rc != 0:
            raise RuntimeError(f"start mock {port} failed rc={rc}: {out}")
        if out.strip() in ("started", "restarted"):
            started.append(port)
    healthy = 0
    for item in instances():
        port = item["port"]
        for _ in range(10):
            rc, out = ssh(lib.HOST_MOCK, f"curl -fsS --max-time 2 http://127.0.0.1:{port}/healthz")
            if rc == 0:
                healthy += 1
                break
    return {"status": "up" if healthy == len(lib.MOCK_PORTS) else "degraded",
            "started_ports": started, "healthy_ports": healthy,
            "expected_ports": len(lib.MOCK_PORTS)}


def action_down() -> dict[str, Any]:
    stopped: list[int] = []
    for port in lib.MOCK_PORTS:
        remote = (
            f"cd {shlex.quote(REMOTE_DIR)} && "
            f"if [ -f pid-{port} ]; then "
            f"pid=$(cat pid-{port}); "
            "cmd=$(ps -p \"$pid\" -o command= 2>/dev/null || true); "
            "case \"$cmd\" in *server-v3.py*) kill \"$pid\" 2>/dev/null || true; echo killed;; "
            "*) echo skip;; esac; "
            f"rm -f pid-{port}; fi"
        )
        rc, out = ssh(lib.HOST_MOCK, remote)
        if rc == 0 and out.strip() == "killed":
            stopped.append(port)
    return {"status": "down", "stopped_ports": stopped}


def _admin_post(port: int, path: str, body: str | None = None,
                attempts: int = 3) -> dict[str, Any]:
    """POST a mock admin control call with bounded retries for transient failures.

    The controller makes sequential ssh+curl calls to 12 ports per profile/reset
    step; a single transient connection/HTTP failure used to abort the whole
    load step. Retries stay bounded (3 attempts, short backoff) and the final
    non-zero result is preserved with its response for diagnosis.
    """
    lib.validate_mock_port(port)
    data_arg = f"--data {shlex.quote(body)} " if body is not None else ""
    remote = (
        "curl -fsS --max-time 10 -X POST -H 'Content-Type: application/json' "
        f"{data_arg}http://127.0.0.1:{port}{path}"
    )
    result: dict[str, Any] = {}
    for attempt in range(1, attempts + 1):
        rc, out = ssh(lib.HOST_MOCK, remote)
        result = {"rc": rc, "response": out[:400], "attempts": attempt}
        if rc == 0:
            return result
        if attempt < attempts:
            time.sleep(0.5 * attempt)
    return result


def _post_profile(ports: list[int], profile: dict[str, Any]) -> dict[str, Any]:
    results: dict[str, Any] = {}
    body = json.dumps(profile, separators=(",", ":"))
    for port in ports:
        results[str(port)] = _admin_post(port, "/admin/profile", body)
    failed = [port for port, item in results.items() if item["rc"] != 0]
    if failed:
        detail = "; ".join(
            f"{port}:rc={results[port]['rc']}:{results[port]['response'][:120]}"
            for port in failed[:4]
        )
        raise RuntimeError(f"mock profile update failed on ports {failed} ({detail})")
    return results


def action_profile(role: str, profile_json: str) -> dict[str, Any]:
    if role == "reset_all":
        return action_reset()
    if role != "all" and role not in ROLE_PORTS:
        raise lib.CampaignGuardError(f"unknown mock role: {role}")
    if role == "all":
        ports = list(lib.MOCK_PORTS)
        base: dict[str, Any] = {}
    elif role in ROLE_PROFILES:
        ports = ROLE_PORTS[role]
        base = dict(ROLE_PROFILES[role])
    else:
        raise lib.CampaignGuardError(f"role has no ports: {role}")
    profile = base
    if profile_json:
        override = json.loads(profile_json)
        if not isinstance(override, dict):
            raise lib.CampaignGuardError("profile override must be a JSON object")
        profile.update(override)
    return {"role": role, "profile": profile, "results": _post_profile(ports, profile)}


def action_reset() -> dict[str, Any]:
    results: dict[str, Any] = {}
    for port in lib.MOCK_PORTS:
        results[str(port)] = _admin_post(port, "/admin/reset")
    failed = [port for port, item in results.items() if item["rc"] != 0]
    if failed:
        detail = "; ".join(
            f"{port}:rc={results[port]['rc']}:{results[port]['response'][:120]}"
            for port in failed[:4]
        )
        raise RuntimeError(f"mock reset failed on ports {failed} ({detail})")
    return {"status": "reset", "results": results}


def _scrub_token(value: Any) -> Any:
    if isinstance(value, dict):
        return {k: _scrub_token(v) for k, v in value.items() if k != "token"}
    if isinstance(value, list):
        return [_scrub_token(v) for v in value]
    return value


def action_snapshot(out_path: str) -> dict[str, Any]:
    snapshot: dict[str, Any] = {"campaign_id": lib.CAMPAIGN_ID, "ports": {}}
    for port in lib.MOCK_PORTS:
        entry: dict[str, Any] = {}
        for name, path in (
            ("metrics", "/admin/metrics"),
            ("profile", "/admin/profile"),
            ("quota", "/admin/quota"),
        ):
            rc, out = ssh(lib.HOST_MOCK, f"curl -sS --max-time 5 http://127.0.0.1:{port}{path}")
            try:
                entry[name] = _scrub_token(json.loads(out)) if rc == 0 else {"rc": rc, "error": out[:200]}
            except json.JSONDecodeError:
                entry[name] = {"rc": rc, "raw": out[:200]}
        snapshot["ports"][str(port)] = entry
    if out_path:
        Path(out_path).parent.mkdir(parents=True, exist_ok=True)
        Path(out_path).write_text(json.dumps(snapshot, ensure_ascii=False, indent=2), encoding="utf-8")
    return snapshot


def action_status() -> dict[str, Any]:
    status: dict[str, Any] = {}
    for port in lib.MOCK_PORTS:
        rc, out = ssh(lib.HOST_MOCK, f"curl -fsS --max-time 2 http://127.0.0.1:{port}/healthz")
        status[str(port)] = {"up": rc == 0, "detail": out[:200]}
    return {"host": lib.HOST_MOCK, "ports": status,
            "up_count": sum(1 for item in status.values() if item["up"])}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Mock pool controller (192.168.31.30 only)")
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("plan")
    sub.add_parser("up")
    sub.add_parser("down")
    sub.add_parser("status")
    sub.add_parser("reset")
    profile_parser = sub.add_parser("profile")
    profile_parser.add_argument("--role", required=True)
    profile_parser.add_argument("--profile-json", default="")
    snapshot_parser = sub.add_parser("snapshot")
    snapshot_parser.add_argument("--out", default="")
    args = parser.parse_args(argv)

    try:
        if args.command == "plan":
            print(json.dumps(plan(), ensure_ascii=False, indent=2))
            return 0
        if args.command == "up":
            lib.require_env_approval()
            result = action_up()
        elif args.command == "down":
            lib.require_env_approval()
            result = action_down()
        elif args.command == "status":
            result = action_status()
        elif args.command == "reset":
            lib.require_env_approval()
            result = action_reset()
        elif args.command == "profile":
            lib.require_env_approval()
            result = action_profile(args.role, args.profile_json)
        elif args.command == "snapshot":
            result = action_snapshot(args.out)
        else:
            raise lib.CampaignGuardError(f"unknown command {args.command}")
        print(json.dumps(result, ensure_ascii=False, indent=2))
        return 0
    except lib.ApprovalRequired as exc:
        print(f"MOCK_POOL_APPROVAL_REQUIRED {exc}", file=sys.stderr)
        return 3
    except lib.CampaignGuardError as exc:
        print(f"MOCK_POOL_GUARD_FAIL {exc}", file=sys.stderr)
        return 2
    except Exception as exc:  # network/ssh failures
        print(f"MOCK_POOL_ERROR {type(exc).__name__}: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
