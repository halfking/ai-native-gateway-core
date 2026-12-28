#!/usr/bin/env python3
"""Control the 12 mock-v3 processes on 192.168.31.30 (host Python).

Only ports 19080-19091 are ever touched. Legacy 8086/8090/8899 are rejected.
`plan` is fully offline; write actions require GWLOAD_ENV_APPROVED=1.
"""
from __future__ import annotations

import argparse
import json
import re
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
        "server_error_rate": 0.5,
        "slow_latency_min_ms": 5000,
        "slow_latency_max_ms": 30000,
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

    ★ 停进程前先认领：只在进程命令行仍是 server-v3.py 时才停
    （PID 被别的进程复用 ⇒ 不动它，echo already），避免误杀他人进程。
    ★ 2026-12-22：mock 主机 30 是 macOS，没有 /proc。旧判据直接读
    /proc/<pid>/environ|cmdline 会报错并污染批量输出（且核对恒失效）。
    改为：有 /proc 用 /proc（Linux），否则用 ps eww -p PID -o command=（macOS
    可显示进程环境）读取 MOCK_MODELS；命令行用 ps -p PID -o command= 判定。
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
        # ★ pid 文件名必须按本实例插值（写成普通字符串 ⇒ 字面量 "pid-{port}"
        #   落到远端 ⇒ 读不到进程信息 ⇒ 核对恒失效）。
        f"_pid=$(cat pid-{port}); "
        f"_cur_cmd=$(ps -p \"$_pid\" -o command= 2>/dev/null || true); "
        "if [ -r \"/proc/$_pid/environ\" ]; then "
        "_cur_models=$(tr '\\0' '\\n' < \"/proc/$_pid/environ\" 2>/dev/null "
        "| sed -n 's/^MOCK_MODELS=//p'); "
        "else "
        "_cur_models=$(ps eww -p \"$_pid\" -o command= 2>/dev/null "
        "| sed -n 's/.*MOCK_MODELS=\\([^ ]*\\).*/\\1/p' | head -1); "
        "fi; "
        "if [ \"$_cur_models\" = \"$MOCK_MODELS_EXPECT\" ]; then echo already; "
        "elif echo \"$_cur_cmd\" | grep -q 'server-v3.py'; then "
        f"kill \"$_pid\" 2>/dev/null; sleep 1; "
        f"{start}echo restarted; "
        "else echo already; fi; "
        f"else {start}echo started; fi"
    )


_REMOTE_IMPORT_PY = r'''
import importlib.util, sys
path = sys.argv[1]
spec = importlib.util.spec_from_file_location("mock_server_v3_import_check", path)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
print("import-ok")
'''


def action_up() -> dict[str, Any]:
    if not MOCK_SERVER.exists():
        raise lib.CampaignGuardError(f"mock server missing: {MOCK_SERVER}")
    rc, out = ssh(lib.HOST_MOCK, f"mkdir -p {shlex.quote(REMOTE_DIR)}")
    if rc != 0:
        raise RuntimeError(f"remote mkdir failed rc={rc}: {out}")
    rc, out = scp_to(lib.HOST_MOCK, MOCK_SERVER, f"{REMOTE_DIR}/server-v3.py")
    if rc != 0:
        raise RuntimeError(f"scp failed rc={rc}: {out}")
    # Import the server module on host 30 before starting any port. This runs
    # module-level code (not __main__) and catches host-Python runtime errors
    # such as Python 3.9 annotation evaluation failures that would otherwise
    # surface only after all 12 nohup processes silently die.
    rc, out = ssh(
        lib.HOST_MOCK,
        f"cd {shlex.quote(REMOTE_DIR)} && python3 -B -c "
        f"{shlex.quote(_REMOTE_IMPORT_PY)} server-v3.py",
        timeout=30,
    )
    if rc != 0 or "import-ok" not in out:
        raise RuntimeError(
            f"mock server import check failed rc={rc} on {lib.HOST_MOCK}: {out[:400]}"
        )
    started: list[int] = []
    mock_models = ",".join(lib.ALL_MODEL_IDS)
    lines: list[str] = []
    for item in instances():
        port = item["port"]
        profile_json = json.dumps(ROLE_PROFILES[item["role"]], separators=(",", ":"))
        remote = mock_start_command(
            port, item["token"], item["state_file"], profile_json, mock_models
        )
        lines.append(f"printf 'PORT:{port} '; {remote}")
    rc, out = ssh(lib.HOST_MOCK, "sh -c " + shlex.quote("\n".join(lines)), timeout=120)
    if rc != 0:
        raise RuntimeError(f"start mock batch failed rc={rc}: {out[:300]}")
    status_by_port: dict[int, str] = {}
    for match in re.finditer(r"PORT:(\d+)\s+(started|restarted|already)", out):
        status_by_port[int(match.group(1))] = match.group(2)
    missing = [item["port"] for item in instances() if item["port"] not in status_by_port]
    if missing:
        raise RuntimeError(f"start mock batch missing ports {missing}: {out[:300]}")
    started = [port for port in lib.MOCK_PORTS if status_by_port.get(port) in ("started", "restarted")]
    healthy = 0
    last_status: dict[str, Any] = {}
    for _ in range(10):
        try:
            last_status = action_status()
        except Exception:
            healthy = 0
        else:
            healthy = int(last_status.get("up_count", 0))
        if healthy == len(lib.MOCK_PORTS):
            break
        time.sleep(0.5)
    ports_status = last_status.get("ports")
    if isinstance(ports_status, dict) and ports_status:
        unhealthy = [
            port for port in lib.MOCK_PORTS
            if not (ports_status.get(str(port)) or {}).get("up")
        ]
    elif healthy < len(lib.MOCK_PORTS):
        unhealthy = list(lib.MOCK_PORTS)
    else:
        unhealthy = []
    return {"status": "up" if healthy == len(lib.MOCK_PORTS) else "degraded",
            "started_ports": started, "healthy_ports": healthy,
            "expected_ports": len(lib.MOCK_PORTS), "unhealthy_ports": unhealthy}


def action_down() -> dict[str, Any]:
    lines = [f"cd {shlex.quote(REMOTE_DIR)} 2>/dev/null || exit 0"]
    for port in lib.MOCK_PORTS:
        lines.append(
            f"if [ -f pid-{port} ]; then "
            f"pid=$(cat pid-{port}); "
            "cmd=$(ps -p \"$pid\" -o command= 2>/dev/null || true); "
            "case \"$cmd\" in "
            f"*server-v3.py*) kill \"$pid\" 2>/dev/null || true; "
            "i=0; while kill -0 \"$pid\" 2>/dev/null && [ \"$i\" -lt 20 ]; do "
            "sleep 0.1; i=$((i+1)); done; "
            f"printf 'STOP:{port} killed\\n';; "
            f"*) printf 'STOP:{port} skip\\n';; esac; "
            f"rm -f pid-{port}; fi"
        )
    rc, out = ssh(lib.HOST_MOCK, "sh -c " + shlex.quote("\n".join(lines)), timeout=120)
    if rc != 0:
        raise RuntimeError(f"stop mock batch failed rc={rc}: {out[:300]}")
    stopped = [int(match.group(1)) for match in re.finditer(r"STOP:(\d+)\s+killed", out)]
    still_up: list[int] = []
    verify_error = ""
    try:
        # After a deliberate stop, connection-refused is the expected answer;
        # one verification attempt avoids retrying every port on a healthy stop.
        after = action_status(attempts=1)
        ports = after.get("ports") if isinstance(after.get("ports"), dict) else {}
        still_up = [
            port for port in lib.MOCK_PORTS
            if (ports.get(str(port)) or {}).get("up")
        ]
    except Exception as exc:  # noqa: BLE001 - surfaced as degraded cleanup rc
        verify_error = f"{type(exc).__name__}: {str(exc)[:200]}"
    status = "down" if not still_up and not verify_error else "degraded"
    result: dict[str, Any] = {
        "status": status,
        "stopped_ports": stopped,
        "still_up_ports": still_up,
    }
    if verify_error:
        result["verify_error"] = verify_error
    return result


_REMOTE_HTTP_PY = r'''
import http.client, json, sys
items = json.loads(sys.argv[1])
out = []
for item in items:
    port = int(item["port"])
    path = item["path"]
    method = item.get("method", "GET")
    body = item.get("body")
    name = item.get("name", "")
    rc = 0
    text = ""
    try:
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
        payload = body.encode("utf-8") if body is not None else None
        headers = {"Content-Type": "application/json"} if body is not None else {}
        conn.request(method, path, body=payload, headers=headers)
        resp = conn.getresponse()
        text = resp.read().decode("utf-8", "replace")
        rc = 0 if 200 <= resp.status < 300 else 22
        conn.close()
    except Exception as exc:
        rc = 1
        text = f"{type(exc).__name__}: {exc}"
    out.append({"port": port, "path": path, "name": name, "rc": rc, "response": text})
print(json.dumps(out, ensure_ascii=False))
'''


def _remote_http_batch(items: list[dict[str, Any]], timeout: int = 90) -> list[dict[str, Any]]:
    """Run a batch of mock admin HTTP calls inside one SSH invocation on host 30."""
    payload = []
    for item in items:
        port = int(item["port"])
        lib.validate_mock_port(port)
        payload.append({
            "port": port,
            "path": item["path"],
            "method": item.get("method", "GET"),
            "body": item.get("body"),
            "name": item.get("name", ""),
        })
    command = (
        f"python3 -c {shlex.quote(_REMOTE_HTTP_PY)} "
        f"{shlex.quote(json.dumps(payload, ensure_ascii=False, separators=(',', ':')))}"
    )
    rc, out = ssh(lib.HOST_MOCK, command, timeout=timeout)
    parsed: list[dict[str, Any]] | None = None
    if rc == 0:
        for line in reversed(out.splitlines()):
            line = line.strip()
            if not line.startswith("["):
                continue
            try:
                value = json.loads(line)
            except json.JSONDecodeError:
                continue
            if isinstance(value, list):
                parsed = value
                break
    if rc != 0 or parsed is None or len(parsed) != len(payload):
        raise RuntimeError(
            f"mock http batch failed rc={rc} expected={len(payload)} "
            f"got={0 if parsed is None else len(parsed)}: {out[:300]}"
        )
    return parsed


def _http_batch_with_retry(
    items: list[dict[str, Any]],
    label: str,
    attempts: int = 5,
    response_limit: int | None = 400,
    raise_on_failure: bool = True,
) -> dict[tuple[int, str, str], dict[str, Any]]:
    # 2026-12-25: host .30 intermittently failed the SSH banner exchange under
    # load ("rc=255 ... Connection timed out during banner exchange"). 3 tries
    # with 0.5s/1.0s backoff were too short to ride out the stall; 5 tries with
    # capped 1..3s backoff keep mock profile/reset/snapshot operations reliable.
    pending = list(items)
    results: dict[tuple[int, str, str], dict[str, Any]] = {}
    tried = 0
    while pending and tried < attempts:
        tried += 1
        try:
            batch = _remote_http_batch(pending)
        except Exception as exc:  # noqa: BLE001 - SSH/batch transport can fail transiently
            if tried < attempts:
                time.sleep(min(3.0, 1.0 * tried))
                continue
            raise RuntimeError(
                f"mock {label} batch failed after {tried} attempt(s): "
                f"{type(exc).__name__}: {str(exc)[:600]}"
            ) from exc
        by_key = {
            (int(item["port"]), str(item["path"]), str(item.get("name", ""))): item
            for item in batch
        }
        next_pending: list[dict[str, Any]] = []
        for item in pending:
            key = (int(item["port"]), str(item["path"]), str(item.get("name", "")))
            got = by_key.get(key)
            if got is None:
                raise RuntimeError(f"mock {label} missing response for port {key[0]} path {key[1]}")
            response = str(got.get("response", ""))
            if response_limit is not None:
                response = response[:response_limit]
            results[key] = {"rc": int(got.get("rc", 1)), "response": response, "attempts": tried}
            if results[key]["rc"] != 0:
                next_pending.append(item)
        pending = next_pending
        if pending and tried < attempts:
            time.sleep(min(3.0, 1.0 * tried))
    if raise_on_failure:
        failed = [
            str(key[0])
            for key, value in results.items()
            if value["rc"] != 0
        ]
        if failed:
            detail = "; ".join(
                f"{key[0]}:rc={value['rc']}:{value['response'][:120]}"
                for key, value in results.items() if value["rc"] != 0
            )
            raise RuntimeError(f"mock {label} failed on ports {failed} ({detail[:600]})")
    return results


def _post_profile(ports: list[int], profile: dict[str, Any]) -> dict[str, Any]:
    body = json.dumps(profile, separators=(",", ":"))
    items = [
        {"port": port, "path": "/admin/profile", "method": "POST", "body": body}
        for port in ports
    ]
    results = _http_batch_with_retry(items, "profile update")
    return {
        str(port): results[(port, "/admin/profile", "")]
        for port in ports
    }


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
    items = [
        {"port": port, "path": "/admin/reset", "method": "POST"}
        for port in lib.MOCK_PORTS
    ]
    results = _http_batch_with_retry(items, "reset", response_limit=200)
    return {
        "status": "reset",
        "results": {str(port): results[(port, "/admin/reset", "")] for port in lib.MOCK_PORTS},
    }


def _scrub_token(value: Any) -> Any:
    if isinstance(value, dict):
        return {k: _scrub_token(v) for k, v in value.items() if k != "token"}
    if isinstance(value, list):
        return [_scrub_token(v) for v in value]
    return value


def action_snapshot(out_path: str) -> dict[str, Any]:
    snapshot: dict[str, Any] = {"campaign_id": lib.CAMPAIGN_ID, "ports": {}}
    endpoints = (
        ("metrics", "/admin/metrics"),
        ("profile", "/admin/profile"),
        ("quota", "/admin/quota"),
    )
    items = [
        {"port": port, "path": path, "method": "GET", "name": name}
        for port in lib.MOCK_PORTS
        for name, path in endpoints
    ]
    results = _http_batch_with_retry(
        items, "snapshot", response_limit=None, raise_on_failure=False
    )
    for port in lib.MOCK_PORTS:
        entry: dict[str, Any] = {}
        for name, path in endpoints:
            got = results[(port, path, name)]
            out = got["response"]
            if got["rc"] != 0:
                entry[name] = {"rc": got["rc"], "error": out[:200]}
                continue
            try:
                entry[name] = _scrub_token(json.loads(out))
            except json.JSONDecodeError:
                entry[name] = {"rc": got["rc"], "raw": out[:200]}
        snapshot["ports"][str(port)] = entry
    if out_path:
        Path(out_path).parent.mkdir(parents=True, exist_ok=True)
        Path(out_path).write_text(json.dumps(snapshot, ensure_ascii=False, indent=2), encoding="utf-8")
    return snapshot


def action_status(attempts: int = 2) -> dict[str, Any]:
    items = [
        {"port": port, "path": "/healthz", "method": "GET"}
        for port in lib.MOCK_PORTS
    ]
    results = _http_batch_with_retry(
        items, "status", attempts=attempts, response_limit=200, raise_on_failure=False
    )
    status: dict[str, Any] = {}
    for port in lib.MOCK_PORTS:
        got = results[(port, "/healthz", "")]
        status[str(port)] = {"up": got["rc"] == 0, "detail": got["response"][:200]}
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
