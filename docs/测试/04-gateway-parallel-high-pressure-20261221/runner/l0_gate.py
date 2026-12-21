#!/usr/bin/env python3
"""Evaluate the read-only L0 evidence without starting any service or request."""
from __future__ import annotations

import argparse
import json
from pathlib import Path


def read_json(path: Path) -> dict:
    return json.loads(path.read_text(encoding="utf-8"))


def add_check(results: list[dict[str, object]], name: str, ok: bool, detail: str) -> None:
    results.append({"id": name, "status": "PASS" if ok else "BLOCKED", "detail": detail})


def endpoint_state(inventory: dict, section: str, endpoint: str) -> bool | None:
    value = inventory.get(section, {}).get(endpoint)
    if not isinstance(value, dict) or "ok" not in value:
        return None
    return bool(value["ok"])


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--inventory", required=True, type=Path)
    parser.add_argument("--manifest", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()

    inventory = read_json(args.inventory)
    manifest = read_json(args.manifest)
    checks: list[dict[str, object]] = []

    hosts = inventory.get("hosts", {})
    host_ok = all(
        hosts.get(role, {}).get("ping", {}).get("ok")
        and hosts.get(role, {}).get("ssh", {}).get("ok")
        for role in ("client", "mock", "gateway")
    )
    add_check(checks, "L0-NET-01-02", host_ok, "client/mock/gateway ping and SSH fingerprints are present")

    required_closed = [
        *(f"192.168.31.211:{port}" for port in (18881, 18883, 15434, 16384)),
        *(f"192.168.31.30:{port}" for port in range(19080, 19092)),
    ]
    closed_states = [endpoint_state(inventory, "local_tcp", endpoint) for endpoint in required_closed]
    closed_ok = all(state is False for state in closed_states)
    add_check(
        checks,
        "L0-ISO-02-03",
        closed_ok,
        f"{sum(state is False for state in closed_states)}/{len(required_closed)} campaign listeners are closed",
    )

    forbidden = [f"192.168.31.211:{port}" for port in (443, 8781, 8783, 8784)]
    forbidden_states = [endpoint_state(inventory, "local_tcp", endpoint) for endpoint in forbidden]
    active_forbidden = [endpoint for endpoint, state in zip(forbidden, forbidden_states) if state is True]
    closed_forbidden = [endpoint for endpoint, state in zip(forbidden, forbidden_states) if state is False]
    add_check(
        checks,
        "L0-ISO-01",
        all(state is not None for state in forbidden_states),
        f"forbidden target states are known; active={','.join(active_forbidden) or 'none'}; reserved_closed={','.join(closed_forbidden) or 'none'}",
    )

    client_to_gateway = inventory.get("remote_tcp", {}).get("client_to_gateway", {})
    client_forbidden_states = [
        client_to_gateway.get(endpoint, {}).get("ok") if isinstance(client_to_gateway, dict) else None
        for endpoint in forbidden
    ]
    add_check(
        checks,
        "L0-ISO-05",
        all(state is False for state in client_forbidden_states),
        "192.168.31.32 must not reach any existing 211 model endpoint",
    )

    client_to_mock = inventory.get("remote_tcp", {}).get("client_to_mock", {})
    remote_mock = inventory.get("remote_tcp", {}).get("gateway_to_mock", {})
    mock_test_endpoints = [f"192.168.31.30:{port}" for port in range(19080, 19092)]
    client_mock_states = [
        client_to_mock.get(endpoint, {}).get("ok") if isinstance(client_to_mock, dict) else None
        for endpoint in mock_test_endpoints
    ]
    add_check(checks, "L0-ISO-06", all(state is False for state in client_mock_states), "192.168.31.32 must not bypass the 211 gateway to reach mock ports")

    gateway_mock_states = [
        remote_mock.get(endpoint, {}).get("ok") if isinstance(remote_mock, dict) else None
        for endpoint in mock_test_endpoints
    ]
    add_check(checks, "L0-ISO-07", all(state is False for state in gateway_mock_states), "211 host must reach mock ports only through the egress proxy network")

    legacy_8086 = remote_mock.get("192.168.31.30:8086", {}).get("ok") if isinstance(remote_mock, dict) else None
    add_check(checks, "L0-ISO-04", legacy_8086 is False, "211 must not reach the existing mock/provider port 8086")

    campaign_containers = str(hosts.get("gateway", {}).get("ssh", {}).get("campaign_containers", "unknown"))
    campaign_networks = str(hosts.get("gateway", {}).get("ssh", {}).get("campaign_networks", "unknown"))
    no_campaign_runtime = campaign_containers == "" and campaign_networks == ""
    add_check(checks, "L0-RUNTIME-01", no_campaign_runtime, "campaign containers and networks are absent")

    prefix = manifest.get("model_prefix")
    models = [str(item.get("id", "")) for item in manifest.get("models", [])]
    models_ok = bool(
        prefix == "__gwload_20261221__"
        and models
        and len(models) == len(set(models))
        and all(model.startswith(prefix) for model in models)
    )
    add_check(checks, "L0-DATA-01", models_ok, f"{len(models)} unique models use the exact campaign prefix")

    no_side_effects = (
        inventory.get("pressure_started") is False
        and inventory.get("real_provider_calls") is False
        and inventory.get("production_write") is False
    )
    add_check(checks, "L0-SAFETY-01", no_side_effects, "inventory records zero pressure, real-provider calls and production writes")

    blockers = [item for item in checks if item["status"] == "BLOCKED"]
    status = "PASS" if not blockers else "ISOLATION_REMEDIATION_REQUIRED"
    result = {
        "status": status,
        "campaign_id": inventory.get("campaign_id"),
        "model_prefix": prefix,
        "pressure_requests": 0,
        "real_provider_calls": 0,
        "production_writes": 0,
        "checks": checks,
        "blocker_count": len(blockers),
        "blocked_checks": [item["id"] for item in blockers],
    }
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(result, ensure_ascii=False))
    return 0 if status == "PASS" else 2


if __name__ == "__main__":
    raise SystemExit(main())
