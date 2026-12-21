#!/usr/bin/env python3
# Read-only L0 inventory for the fixed three-host topology.
from __future__ import annotations

import argparse
import datetime as dt
import json
import platform
import shutil
import socket
import subprocess
from pathlib import Path

CAMPAIGN = "gateway-parallel-high-pressure-20261221"
PREFIX = "__gwload_20261221__"
HOSTS = {"client": "192.168.31.32", "mock": "192.168.31.30", "gateway": "192.168.31.211"}
MOCK_PORTS = list(range(19080, 19092))
LEGACY_MOCK_PORTS = [8086, 8090, 8899]
CAMPAIGN_PORTS = [("192.168.31.211", port) for port in (18881, 18883, 15434, 16384)]
FORBIDDEN_GATEWAY_PORTS = [("192.168.31.211", port) for port in (443, 8781, 8783, 8784)]


def run(args: list[str], timeout: int = 10) -> tuple[int, str]:
    try:
        proc = subprocess.run(args, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=timeout)
    except (OSError, subprocess.TimeoutExpired) as exc:
        return 124, type(exc).__name__
    return proc.returncode, proc.stdout.strip()


def ping(host: str) -> dict[str, object]:
    rc, output = run(["ping", "-c", "1", "-W", "1000", host], timeout=5)
    return {"ok": rc == 0, "returncode": rc, "first_line": output.splitlines()[0] if output else ""}


def tcp(host: str, port: int) -> dict[str, object]:
    if not shutil.which("nc"):
        return {"ok": False, "probe_ok": False, "returncode": 127, "reason": "nc_missing"}
    rc, _ = run(["nc", "-z", "-w", "2", host, str(port)], timeout=5)
    return {"ok": rc == 0, "probe_ok": rc != 124, "returncode": rc}


def ssh_inventory(host: str) -> dict[str, object]:
    remote = r'''printf 'hostname=%s\n' "$(hostname)"
printf 'os=%s\n' "$(uname -srm)"
if command -v sysctl >/dev/null 2>&1; then printf 'cpu=%s\n' "$(sysctl -n hw.ncpu 2>/dev/null || printf unknown)"; printf 'memory_bytes=%s\n' "$(sysctl -n hw.memsize 2>/dev/null || printf unknown)"; else printf 'cpu=%s\n' "$(nproc 2>/dev/null || printf unknown)"; printf 'memory_bytes=unknown\n'; fi
if command -v docker >/dev/null 2>&1 && docker version --format '{{.Server.Version}}' >/dev/null 2>&1; then printf 'docker=available\n'; printf 'container_count=%s\n' "$(docker ps -q 2>/dev/null | wc -l | tr -d ' ')"; printf 'gateway_names=%s\n' "$(docker ps --format '{{.Names}}' 2>/dev/null | grep -E '^llm-gateway-211' | tr '\n' ',' || true)"; printf 'campaign_containers=%s\n' "$(docker ps -a --format '{{.Names}}' 2>/dev/null | grep -E '^gw-loadtest-' | tr '\n' ',' || true)"; printf 'campaign_networks=%s\n' "$(docker network ls --format '{{.Name}}' 2>/dev/null | grep -E '^gw-loadtest-' | tr '\n' ',' || true)"; else printf 'docker=unavailable\n'; printf 'container_count=unknown\n'; printf 'gateway_names=unknown\n'; printf 'campaign_containers=unknown\n'; printf 'campaign_networks=unknown\n'; fi
if command -v python3 >/dev/null 2>&1; then printf 'python3=%s\n' "$(python3 --version 2>&1)"; python3 -c 'import aiohttp; print("aiohttp=available")' 2>/dev/null || printf 'aiohttp=unavailable\n'; else printf 'python3=unavailable\n'; printf 'aiohttp=unknown\n'; fi
if command -v ps >/dev/null 2>&1; then printf 'load_processes=%s\n' "$(ps -eo comm 2>/dev/null | grep -Ei 'loadtest|locust|k6' | grep -v grep | tr '\n' ',' || true)"; fi'''
    rc, output = run(["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", host, remote], timeout=15)
    facts: dict[str, object] = {"ok": rc == 0, "returncode": rc}
    for line in output.splitlines():
        if "=" in line:
            key, value = line.split("=", 1)
            facts[key] = value
    return facts


def remote_tcp(source: str, targets: list[tuple[str, int]]) -> dict[str, object]:
    checks: dict[str, object] = {f"{host}:{port}": {"ok": False, "probe_ok": False, "returncode": 124} for host, port in targets}
    probes = " ".join(f"{host}:{port}" for host, port in targets)
    command = (
        "for target in " + probes + "; do host=${target%:*}; port=${target##*:}; "
        "if nc -z -w 2 \"$host\" \"$port\" >/dev/null 2>&1; then "
        "printf '%s ok=1 rc=0\\n' \"$target\"; "
        "else printf '%s ok=0 rc=%s\\n' \"$target\" \"$?\"; fi; done"
    )
    rc, output = run(["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", source, command], timeout=45)
    seen: set[str] = set()
    for line in output.splitlines():
        parts = line.split()
        if len(parts) != 3 or "=" not in parts[1] or "=" not in parts[2]:
            continue
        endpoint = parts[0]
        values = {part.split("=", 1)[0]: part.split("=", 1)[1] for part in parts[1:]}
        try:
            probe_rc = int(values.get("rc", str(rc)))
        except ValueError:
            probe_rc = rc
        checks[endpoint] = {
            "ok": values.get("ok") == "1",
            "probe_ok": rc == 0 and probe_rc != 124,
            "returncode": probe_rc,
        }
        seen.add(endpoint)
    expected = {f"{host}:{port}" for host, port in targets}
    checks["_probe"] = {
        "ok": rc == 0 and seen == expected,
        "returncode": rc,
        "reason": "ok" if rc == 0 and seen == expected else "ssh_or_endpoint_probe_incomplete",
    }
    return checks


def remote_listener_state(host: str, ports: list[int]) -> dict[str, object]:
    """Read listener state on the destination host, independent of reachability."""
    checks: dict[str, object] = {}
    port_list = " ".join(str(port) for port in ports)
    command = (
        "if ! command -v ss >/dev/null 2>&1; then printf 'listener_tool=missing\\n'; exit 127; fi; "
        f"for port in {port_list}; do "
        "if ss -H -lnt 2>/dev/null | awk -v port=\"$port\" '$4 ~ (\":\" port \"$\") {found=1} END {exit found ? 0 : 1}'; then "
        "printf 'port=%s listening=1\\n' \"$port\"; "
        "else printf 'port=%s listening=0\\n' \"$port\"; fi; done"
    )
    rc, output = run(["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", host, command], timeout=15)
    for line in output.splitlines():
        parts = line.split()
        if len(parts) != 2 or not parts[0].startswith("port=") or not parts[1].startswith("listening="):
            continue
        port = parts[0].split("=", 1)[1]
        checks[f"{host}:{port}"] = {
            "ok": parts[1].split("=", 1)[1] == "1",
            "probe_ok": rc == 0,
            "returncode": 0 if parts[1].endswith("=1") else 1,
        }
    if not checks:
        return {"_probe": {"ok": False, "returncode": rc, "reason": "listener_state_unavailable"}}
    expected = {f"{host}:{port}" for port in ports}
    observed = set(checks)
    checks["_probe"] = {
        "ok": rc == 0 and observed == expected,
        "returncode": rc,
        "reason": "ok" if rc == 0 and observed == expected else "ssh_or_listener_probe_incomplete",
    }
    return checks


def remote_firewall_state(host: str) -> dict[str, object]:
    """Read only the campaign-owned firewall chain and its jump points."""
    command = (
        "for chain in INPUT OUTPUT DOCKER-USER GWLOAD_L0_20261221; do "
        "printf '%s\\n' \"### $chain\"; iptables -S \"$chain\" 2>&1 || true; done"
    )
    rc, output = run(["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", host, command], timeout=15)
    return {"ok": rc == 0, "returncode": rc, "rules": output}


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--output", required=True)
    args = parser.parse_args()
    result: dict[str, object] = {
        "campaign_id": CAMPAIGN,
        "model_prefix": PREFIX,
        "checked_at_utc": dt.datetime.now(dt.timezone.utc).isoformat(),
        "pressure_started": False,
        "real_provider_calls": False,
        "production_write": False,
        "local": {
            "hostname": socket.gethostname(),
            "os": platform.platform(),
            "repo_head": run(["git", "rev-parse", "HEAD"])[1],
            "docker_cli": bool(shutil.which("docker")),
        },
        "hosts": {},
        "local_tcp": {},
        "remote_tcp": {},
        "campaign_listener_state": {},
        "gateway_listener_state": {},
        "gateway_firewall_state": {},
        "notes": [
            "211 existing 443, 8781, 8783 and 8784 are forbidden traffic targets",
            "192.168.31.30 mock uses host Python because Docker is unavailable to SSH user",
            "all campaign ports, mock ports and known legacy mock ports are checked without starting listeners",
            "model requests were not sent during L0",
            "gateway listener state is read on 211 itself so firewall blocks are not mistaken for closed listeners",
            "campaign listener state is read on 211 itself so a filtered 18881 probe is not mistaken for an open port",
            "client-to-mock legacy ports are checked because the client must not bypass 211",
        ],
    }
    for role, host in HOSTS.items():
        result["hosts"][role] = {"ip": host, "ping": ping(host), "ssh": ssh_inventory(host)}

    result["campaign_listener_state"] = remote_listener_state("192.168.31.211", [18881, 18883, 15434, 16384])
    result["gateway_listener_state"] = remote_listener_state("192.168.31.211", [443, 8781, 8783, 8784])
    result["gateway_firewall_state"] = remote_firewall_state("192.168.31.211")

    for host, port in FORBIDDEN_GATEWAY_PORTS + CAMPAIGN_PORTS + [("192.168.31.30", port) for port in MOCK_PORTS]:
        result["local_tcp"][f"{host}:{port}"] = tcp(host, port)

    result["remote_tcp"]["client_to_gateway"] = remote_tcp("192.168.31.32", CAMPAIGN_PORTS[:2] + FORBIDDEN_GATEWAY_PORTS)
    mock_targets = [("192.168.31.30", port) for port in MOCK_PORTS]
    legacy_mock_targets = [("192.168.31.30", port) for port in LEGACY_MOCK_PORTS]
    result["remote_tcp"]["client_to_mock"] = remote_tcp("192.168.31.32", mock_targets + legacy_mock_targets)
    result["remote_tcp"]["gateway_to_mock"] = remote_tcp("192.168.31.211", mock_targets + legacy_mock_targets)

    result["expected_state"] = {
        "forbidden_gateway_ports": [f"{host}:{port}" for host, port in FORBIDDEN_GATEWAY_PORTS],
        "campaign_ports_must_be_closed": [f"{host}:{port}" for host, port in CAMPAIGN_PORTS],
        "mock_ports_must_be_closed": [f"192.168.31.30:{port}" for port in MOCK_PORTS],
        "legacy_mock_ports_must_be_blocked": [f"192.168.31.30:{port}" for port in LEGACY_MOCK_PORTS],
        "model_prefix": PREFIX,
        "pressure_started": False,
    }

    output = Path(args.output)
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"L0 inventory written to {output}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
