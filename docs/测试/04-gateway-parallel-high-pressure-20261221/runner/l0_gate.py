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
    return endpoint_value(inventory.get(section, {}), endpoint)


def endpoint_value(section: object, endpoint: str) -> bool | None:
    if not isinstance(section, dict):
        return None
    value = section.get(endpoint)
    if not isinstance(value, dict) or "ok" not in value:
        return None
    if value.get("probe_ok") is False:
        return None
    return bool(value["ok"])


def remote_endpoint_states(inventory: dict, group: str, endpoints: list[str]) -> list[bool | None]:
    section = inventory.get("remote_tcp", {}).get(group)
    if not isinstance(section, dict):
        return [None for _ in endpoints]
    probe = section.get("_probe")
    if not isinstance(probe, dict) or probe.get("ok") is not True:
        return [None for _ in endpoints]
    return [endpoint_value(section, endpoint) for endpoint in endpoints]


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
    campaign_ports = [f"192.168.31.211:{port}" for port in (18881, 18883, 15434, 16384)]
    campaign_listener_states = [endpoint_state(inventory, "campaign_listener_state", endpoint) for endpoint in campaign_ports]
    mock_closed_states = [endpoint_state(inventory, "local_tcp", endpoint) for endpoint in required_closed[len(campaign_ports) :]]
    closed_states = campaign_listener_states + mock_closed_states
    closed_ok = all(state is False for state in closed_states)
    add_check(
        checks,
        "L0-ISO-02-03",
        closed_ok,
        f"{sum(state is False for state in closed_states)}/{len(required_closed)} campaign listeners are closed",
    )

    forbidden = [f"192.168.31.211:{port}" for port in (443, 8781, 8783, 8784)]
    # Client-side probes only prove the network path. Once the deny rules are
    # active, they would incorrectly report a live server listener as closed.
    listener_states = inventory.get("gateway_listener_state", {})
    listener_probe = listener_states.get("_probe") if isinstance(listener_states, dict) else None
    if (
        isinstance(listener_states, dict)
        and isinstance(listener_probe, dict)
        and listener_probe.get("ok") is True
        and all(endpoint in listener_states for endpoint in forbidden)
    ):
        forbidden_states = [endpoint_state(inventory, "gateway_listener_state", endpoint) for endpoint in forbidden]
    else:
        forbidden_states = [None for _ in forbidden]
    active_forbidden = [endpoint for endpoint, state in zip(forbidden, forbidden_states) if state is True]
    closed_forbidden = [endpoint for endpoint, state in zip(forbidden, forbidden_states) if state is False]
    add_check(
        checks,
        "L0-ISO-01",
        all(state is not None for state in forbidden_states),
        f"gateway-host listener states are known; active={','.join(active_forbidden) or 'none'}; closed={','.join(closed_forbidden) or 'none'}",
    )

    client_forbidden_states = remote_endpoint_states(inventory, "client_to_gateway", forbidden)
    add_check(
        checks,
        "L0-ISO-05",
        all(state is False for state in client_forbidden_states),
        "192.168.31.32 must not reach any existing 211 model endpoint",
    )

    mock_test_endpoints = [f"192.168.31.30:{port}" for port in range(19080, 19092)]
    client_mock_states = remote_endpoint_states(inventory, "client_to_mock", mock_test_endpoints)
    add_check(
        checks,
        "L0-ISO-06",
        all(state is False for state in client_mock_states),
        "192.168.31.32 must not bypass the 211 gateway to reach campaign mock ports",
    )

    legacy_mock_endpoints = [f"192.168.31.30:{port}" for port in (8086, 8090, 8899)]
    client_legacy_states = remote_endpoint_states(inventory, "client_to_mock", legacy_mock_endpoints)
    add_check(
        checks,
        "L0-ISO-06-LEGACY",
        all(state is False for state in client_legacy_states),
        "192.168.31.32 must not reach known legacy mock/provider ports directly",
    )

    gateway_mock_states = remote_endpoint_states(inventory, "gateway_to_mock", mock_test_endpoints)
    add_check(checks, "L0-ISO-07", all(state is False for state in gateway_mock_states), "211 host must reach mock ports only through the egress proxy network")

    gateway_legacy_states = remote_endpoint_states(inventory, "gateway_to_mock", legacy_mock_endpoints)
    add_check(
        checks,
        "L0-ISO-04",
        all(state is False for state in gateway_legacy_states),
        "211 must not reach known legacy mock/provider ports directly",
    )

    firewall = inventory.get("gateway_firewall_state", {})
    firewall_rules = str(firewall.get("rules", "")) if isinstance(firewall, dict) else ""
    firewall_tokens = [
        "### INPUT",
        "### OUTPUT",
        "### DOCKER-USER",
        "### GWLOAD_L0_20261221",
        "GWLOAD-L0-20261221 -j GWLOAD_L0_20261221",
        "--ctorigdstport 443",
        "--ctorigdstport 8781",
        "--ctorigdstport 8783",
        "--ctorigdstport 8784",
        "! -s 192.168.31.32/32",
        "--ctorigdstport 18881",
        "-d 192.168.31.30/32 -p tcp -m tcp --dport 8086",
        "-d 192.168.31.30/32 -p tcp -m tcp --dport 8090",
        "-d 192.168.31.30/32 -p tcp -m tcp --dport 8899",
    ]
    firewall_ok = bool(isinstance(firewall, dict) and firewall.get("ok") and all(token in firewall_rules for token in firewall_tokens))
    add_check(
        checks,
        "L0-ISO-08",
        firewall_ok,
        "campaign firewall chain is active, DNAT-safe, blocks legacy 211/30 paths and reserves 18881 for the designated client",
    )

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
