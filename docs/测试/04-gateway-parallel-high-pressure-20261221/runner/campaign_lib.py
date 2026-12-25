#!/usr/bin/env python3
"""Shared safety guards, workload plans and summaries for the campaign.

This module is stdlib-only so it can be unit tested on the control host
without aiohttp or network access.
"""
from __future__ import annotations

import copy
import hashlib
import json
import os
import urllib.parse
from pathlib import Path
from typing import Any, Iterable

CAMPAIGN_ID = "gateway-parallel-high-pressure-20261221"
MODEL_PREFIX = "__gwload_20261221__"
HOST_CLIENT = "192.168.31.32"
HOST_MOCK = "192.168.31.30"
HOST_GATEWAY = "192.168.31.211"
GATEWAY_PORT = 18881
GATEWAY_URL = f"http://{HOST_GATEWAY}:{GATEWAY_PORT}"
MOCK_PORTS = list(range(19080, 19092))
MOCK_TOKENS = {port: f"mock-{port}" for port in MOCK_PORTS}
FORBIDDEN_GATEWAY_PORTS = (443, 8781, 8783, 8784)
LEGACY_MOCK_PORTS = (8086, 8090, 8899)
TEST_DB_NAME = "llm_gateway_loadtest_20261221_test"
APPROVAL_ENV = "GWLOAD_ENV_APPROVED"
TARGET_ENV = "GWLOAD_TARGET"
TARGET_ISOLATED = "isolated"
TARGET_EXISTING_211 = "existing211"
EXISTING_211_GATEWAY_PORTS = (8781, 8783, 8784)
EXISTING_211_DB_NAME = "llm_gateway"
EXISTING_211_PG_CONTAINER = "acc-pg17"
EXISTING_211_PG_USER = "postgres"

MODEL_ALIASES = {
    "mini": f"{MODEL_PREFIX}mini-alpha",
    "standard": f"{MODEL_PREFIX}standard-beta",
    "pro": f"{MODEL_PREFIX}pro-gamma",
    "ultra": f"{MODEL_PREFIX}ultra-alpha",
    "vision": f"{MODEL_PREFIX}vision-beta",
    "tool": f"{MODEL_PREFIX}tool-gamma",
}
ALL_MODEL_IDS = tuple(MODEL_ALIASES.values())

TIER_SEQUENCES: dict[str, list[tuple[str, str]]] = {
    "short": [
        ("mini", "plain"),
        ("standard", "mixed-language"),
        ("tool", "json-tool"),
    ],
    "medium": [
        ("standard", "plain"),
        ("pro", "code"),
        ("standard", "long-context"),
        ("tool", "json-tool"),
        ("ultra", "streaming"),
        ("standard", "mixed-language"),
    ],
}
LONG_MODEL_CYCLE = ["mini", "standard", "pro", "ultra", "vision", "tool"]
SHAPES = ["plain", "mixed-language", "code", "json-tool", "long-context", "streaming"]
ENDPOINTS = {
    "chat": "/v1/chat/completions",
    "chat_stream": "/v1/chat/completions",
    "messages": "/v1/messages",
    "responses": "/v1/responses",
}
TIER_ENDPOINT_CYCLE = ["chat", "chat_stream", "messages", "responses"]

MOCK_ROLES = ("healthy", "slow", "rate", "quota", "flaky", "constrained")
MOCK_MODES = (
    "healthy", "slow", "rate_limited", "quota_exceeded", "auth_error",
    "server_error", "timeout", "connection_refused", "broken_stream",
    "flaky", "tool_error", "data_format_error", "context_length_exceeded",
    "invalid_request", "rate_limit_burst",
)

# Each fault scenario first resets every mock role to healthy and then applies
# its profile.  allowed_error_classes only document the injected failure
# classes; they are fed to load_runner --allow-error-class so injected faults
# are not counted as unexplained gateway failures.
SCENARIO_INJECTIONS: dict[str, dict[str, Any]] = {
    "single_provider_500": {
        "inject": [{"role": "flaky", "profile": {"mode": "server_error"}}],
        "allow_error_classes": ["gateway_5xx", "upstream_blocked"],
    },
    "single_provider_slow": {
        "inject": [{"role": "slow", "profile": {"mode": "slow"}}],
        "allow_error_classes": ["timeout", "gateway_5xx", "upstream_blocked"],
    },
    "rate_429": {
        "inject": [{"role": "rate", "profile": {"mode": "rate_limited"}}],
        "allow_error_classes": ["rate_limited_upstream", "upstream_blocked", "gateway_5xx"],
    },
    "quota_exhausted": {
        # Do NOT use mode=quota_exceeded here: its bare {"type":"insufficient_quota"}
        # 429 body is classified by the gateway as rate_limit (errorsx
        # classify_quota_code_characterization_test pins that behavior), so it
        # never exercises the quota_periodic path. Use the same token-window
        # profile as R-LIVE-06: 402 + "quota will reset at ..." within 300s,
        # so the 1200s L5 step covers exhaustion, failover and recovery.
        "inject": [{
            "role": "quota",
            "profile": {
                "mode": "healthy",
                "token_quota_total": 1,
                "token_quota_window_seconds": 300,
                "token_quota_exhausted_mode": "periodic",
            },
        }],
        "allow_error_classes": ["quota_exhausted", "rate_limited_upstream", "upstream_blocked"],
    },
    "all_bad": {
        "inject": [{"role": "all", "profile": {"mode": "connection_refused"}}],
        "allow_error_classes": ["upstream_blocked", "gateway_5xx"],
    },
    "broken_stream": {
        "inject": [{"role": "flaky", "profile": {"mode": "broken_stream"}}],
        "allow_error_classes": ["gateway_5xx", "stream_truncated", "upstream_blocked"],
    },
    "recovery": {
        "inject": [{"role": "reset_all", "profile": {}}],
        "allow_error_classes": [],
    },
}

# L6 soak rotates healthy and fault profiles on a fixed cycle.  The durations
# sum to 1800s so the 21600s soak runs 12 full cycles.  Profiles are switched
# without /admin/reset so mock counters accumulate across the soak.
SOAK_ROTATION: list[dict[str, Any]] = [
    {
        "slot": "healthy",
        "duration_seconds": 600,
        "inject": [],
        "allow_error_classes": [],
    },
    {
        "slot": "single_provider_500",
        "duration_seconds": 300,
        "inject": SCENARIO_INJECTIONS["single_provider_500"]["inject"],
        "allow_error_classes": SCENARIO_INJECTIONS["single_provider_500"]["allow_error_classes"],
    },
    {
        "slot": "rate_429",
        "duration_seconds": 300,
        "inject": SCENARIO_INJECTIONS["rate_429"]["inject"],
        "allow_error_classes": SCENARIO_INJECTIONS["rate_429"]["allow_error_classes"],
    },
    {
        "slot": "broken_stream",
        "duration_seconds": 300,
        "inject": SCENARIO_INJECTIONS["broken_stream"]["inject"],
        "allow_error_classes": SCENARIO_INJECTIONS["broken_stream"]["allow_error_classes"],
    },
    {
        "slot": "recovery",
        "duration_seconds": 300,
        "inject": [],
        "allow_error_classes": [],
    },
]


def _soak_allowed_errors() -> list[str]:
    allowed: set[str] = set()
    for slot in SOAK_ROTATION:
        allowed.update(slot.get("allow_error_classes", []))
    return sorted(allowed)


def scenario_runtime(scenario: str) -> dict[str, Any]:
    """Return inject/allow_error_classes/rotation/reconcile for a scenario."""
    if scenario == "soak_mixed":
        return {
            "inject": None,
            "allow_error_classes": _soak_allowed_errors(),
            "rotation": SOAK_ROTATION,
            "reconcile": False,
        }
    if scenario == "converge":
        return {
            "inject": [{"role": "reset_all", "profile": {}}],
            "allow_error_classes": [],
            "rotation": None,
            "reconcile": True,
        }
    if scenario in ("healthy", "recovery_healthy"):
        return {
            "inject": [{"role": "reset_all", "profile": {}}],
            "allow_error_classes": [],
            "rotation": None,
            "reconcile": False,
        }
    if scenario == "fault_500_recovery":
        scenario = "single_provider_500"
    spec = SCENARIO_INJECTIONS.get(scenario, {})
    return {
        "inject": spec.get("inject"),
        "allow_error_classes": list(spec.get("allow_error_classes", [])),
        "rotation": None,
        "reconcile": False,
    }


# 2026-12-25: 客户端超时口径对齐产品侧失败预算。
# load_runner 默认 --timeout-seconds 30 短于产品侧整轮失败预算
# （dispatch DefaultFailoverDeadlineMS=120000；L465 限流排队最长 120s），
# 于是客户端在网关给出终态前先本地超时（status=0），runner 只记
# "timeout" 错误类，既看不到真实终态错误类（upstream_blocked/503 等），
# 又把未列入 allow_error_classes 的 timeout 计成未解释失败。
# 只对失败预算确实 >30s 的场景抬高客户端超时，其余场景保持 30s 不变。
# 2026-12-25 定向复测（v8）：rate_429 两条 chat_stream 在 130.1s 本地超时，
# 而服务端 t9 在客户端放弃前 ~2s 已结束 ⇒ 真实链路耗时 = 预派发延迟
# （211 共享 PG 突发下实测最坏 ~8s）+ 120s failover 预算 + 尾部 ~3s ≈ 131s，
# 130s 余量不足。统一抬到 150s（有界余量，仍只覆盖预算 >30s 的场景）。
CLIENT_TIMEOUT_DEFAULT_SECONDS = 30
SCENARIO_CLIENT_TIMEOUTS: dict[str, int] = {
    "rate_429": 150,    # L465 限流排队预算 120s + 预派发/尾部实测最坏 ~11s
    "all_bad": 150,     # dispatch failover 整轮预算 120s + 同上余量
    "soak_mixed": 150,  # 轮换含 rate_429 slot
}


def client_timeout_seconds(scenario: str) -> int:
    """Return the load_runner client timeout (seconds) for a scenario."""
    return int(SCENARIO_CLIENT_TIMEOUTS.get(scenario, CLIENT_TIMEOUT_DEFAULT_SECONDS))


# Phase matrix from plan section F2.  Durations are seconds.
PHASES: dict[str, dict[str, Any]] = {
    "L1": {
        "name": "business-calibration",
        "steps": [
            {
                "scenario": "healthy",
                "clients": 20,
                "duration_seconds": 600,
                "tiers": ["short", "medium", "long"],
            }
        ],
    },
    "L2": {
        "name": "concurrency-calibration",
        "steps": [
            {"scenario": "healthy", "clients": c, "duration_seconds": 600,
             "tiers": ["short", "medium", "long"]}
            for c in (20, 60, 150, 200)
        ],
    },
    "L3": {
        "name": "steady-baseline",
        "steps": [
            {"scenario": "healthy", "clients": 60, "duration_seconds": 1800,
             "tiers": ["short", "medium", "long"]},
        ],
    },
    "L4": {
        "name": "high-pressure-main",
        "steps": [
            {"scenario": "healthy", "clients": 150, "duration_seconds": 7200,
             "tiers": ["short", "medium", "long"]},
        ],
    },
    "L5": {
        "name": "fault-matrix",
        "steps": [
            {"scenario": s, "clients": 150, "duration_seconds": 1200,
             "tiers": ["short", "medium", "long"]}
            for s in (
                "single_provider_500",
                "single_provider_slow",
                "rate_429",
                "quota_exhausted",
                "all_bad",
                "broken_stream",
                "recovery",
            )
        ],
    },
    "L6": {
        "name": "long-soak",
        "steps": [
            {"scenario": "soak_mixed", "clients": 60, "duration_seconds": 21600,
             "tiers": ["short", "medium", "long"]},
        ],
    },
    "L7": {
        "name": "converge-reconcile",
        "steps": [
            {"scenario": "converge", "clients": 0, "duration_seconds": 60,
             "tiers": []},
        ],
    },
}

# CI modes bound runtime while keeping the same workload mix and assertions.
MODE_PHASES: dict[str, dict[str, Any]] = {
    "smoke": {
        "description": "Fast release gate: L1 calibration + healthy => 500 fault => recovery",
        "steps": [
            {"phase": "L1", "scenario": "healthy", "clients": 20,
             "duration_seconds": 60, "tiers": ["short", "medium", "long"],
             "inject": [{"role": "reset_all", "profile": {}}],
             "allow_error_classes": [], "rotation": None, "reconcile": False},
            {"phase": "L1", "scenario": "fault_500_recovery", "clients": 20,
             "duration_seconds": 30, "tiers": ["short", "medium", "long"],
             "inject": [{"role": "flaky", "profile": {"mode": "server_error"}}],
             "allow_error_classes": ["gateway_5xx", "upstream_blocked"],
             "rotation": None, "reconcile": False},
            {"phase": "L1", "scenario": "recovery_healthy", "clients": 20,
             # 90s > upstream_down initial cooling (30s) + probe interval, so
             # the injected provider can be observed re-entering candidates
             # (J1: success rate alone is not enough).
             "duration_seconds": 90, "tiers": ["short", "medium", "long"],
             "inject": [{"role": "reset_all", "profile": {}}],
             "allow_error_classes": [], "rotation": None, "reconcile": False},
        ],
    },
    "ci": {
        "description": "smoke alias for delivery pipelines",
        "steps": "smoke",
    },
    "full": {
        "description": "Plan phases L1-L7: L5 fault matrix injects mock faults, "
                       "L6 soak rotates profiles, L7 waits then reconciles",
        "steps": "full",
    },
}


class CampaignGuardError(ValueError):
    """Raised when a value crosses the campaign isolation boundary."""


class ApprovalRequired(RuntimeError):
    """Raised when an environment-layer action lacks explicit approval."""


def require_env_approval() -> None:
    if os.environ.get(APPROVAL_ENV) != "1":
        raise ApprovalRequired(
            f"environment action requires {APPROVAL_ENV}=1 (owner approval for isolated stack)"
        )


def load_model_registry(path: str | Path) -> list[dict[str, Any]]:
    data = json.loads(Path(path).read_text(encoding="utf-8"))
    if data.get("campaign_id") != CAMPAIGN_ID:
        raise CampaignGuardError(f"manifest campaign_id must be {CAMPAIGN_ID}")
    if data.get("model_prefix") != MODEL_PREFIX:
        raise CampaignGuardError(f"manifest prefix must be {MODEL_PREFIX}")
    models = list(data.get("models", []))
    ids = [str(item.get("id", "")) for item in models]
    if len(models) != 6 or len(set(ids)) != len(ids):
        raise CampaignGuardError("manifest must contain 6 unique models")
    if any(not model.startswith(MODEL_PREFIX) for model in ids):
        raise CampaignGuardError("manifest contains a non-campaign model")
    if tuple(ids) != ALL_MODEL_IDS:
        raise CampaignGuardError("manifest model ids must match the fixed campaign set")
    return models


def allowed_models(manifest_path: str | Path) -> set[str]:
    return {str(item["id"]) for item in load_model_registry(manifest_path)}


def guard_model(model: str, allowed: Iterable[str]) -> None:
    allowed_set = set(allowed)
    if not isinstance(model, str) or not model.startswith(MODEL_PREFIX) or model not in allowed_set:
        raise CampaignGuardError(f"model outside campaign namespace: {model!r}")


def campaign_target() -> str:
    """Return the campaign target mode: isolated (default) or existing211."""
    raw = os.environ.get(TARGET_ENV, "").strip()
    if not raw:
        return TARGET_ISOLATED
    if raw not in (TARGET_ISOLATED, TARGET_EXISTING_211):
        raise CampaignGuardError(f"unknown {TARGET_ENV}: {raw!r}")
    return raw


def is_existing_211() -> bool:
    return campaign_target() == TARGET_EXISTING_211


def validate_gateway_url(url: str) -> str:
    parsed = urllib.parse.urlsplit(url)
    if parsed.scheme != "http" or parsed.username or parsed.password:
        raise CampaignGuardError("gateway URL must be plain http without credentials")
    try:
        port = parsed.port
    except ValueError as exc:
        raise CampaignGuardError("gateway URL has invalid port") from exc
    if parsed.hostname != HOST_GATEWAY:
        raise CampaignGuardError(f"gateway URL must target {HOST_GATEWAY}")
    if parsed.path not in ("", "/") or parsed.query or parsed.fragment:
        raise CampaignGuardError("gateway URL must not carry path, query or fragment")
    if is_existing_211():
        if port not in EXISTING_211_GATEWAY_PORTS:
            raise CampaignGuardError(
                f"existing211 gateway URL must target {HOST_GATEWAY}:8781|8783|8784"
            )
        return f"http://{HOST_GATEWAY}:{port}"
    if port != GATEWAY_PORT:
        raise CampaignGuardError(
            f"gateway URL must target {HOST_GATEWAY}:{GATEWAY_PORT}"
        )
    return f"http://{HOST_GATEWAY}:{GATEWAY_PORT}"


def validate_test_dsn(dsn: str) -> str:
    """Validate an isolated DSN and return a non-reversible fingerprint."""
    if not dsn:
        raise CampaignGuardError("DSN is empty")
    parsed = urllib.parse.urlsplit(dsn)
    if parsed.scheme not in ("postgres", "postgresql"):
        raise CampaignGuardError("DSN must be a postgres URL")
    db = (parsed.path or "").lstrip("/")
    if not db.endswith("_test"):
        raise CampaignGuardError("database name must end with _test")
    if db != TEST_DB_NAME:
        raise CampaignGuardError(f"database name must be {TEST_DB_NAME}")
    return hashlib.sha256(dsn.encode("utf-8")).hexdigest()[:16]


def validate_mock_port(port: int) -> int:
    if port not in MOCK_PORTS:
        raise CampaignGuardError(f"mock port {port} outside campaign range")
    if port in LEGACY_MOCK_PORTS:
        raise CampaignGuardError(f"mock port {port} is a legacy service port")
    return port


def mock_base_url(port: int) -> str:
    """Base URL the gateway uses to reach a campaign mock upstream."""
    validate_mock_port(port)
    if is_existing_211():
        return f"http://{HOST_MOCK}:{port}"
    return f"http://gw-loadtest-egress-proxy:{port}"


def validate_identities(identities: list[dict[str, Any]]) -> None:
    if not identities:
        raise CampaignGuardError("at least one identity is required")
    for item in identities:
        key = item.get("key")
        if not isinstance(key, str) or not key.strip():
            raise CampaignGuardError("identity key missing")
        for field in ("tenant", "org", "user", "device_seed"):
            if not isinstance(item.get(field), str) or not item[field].strip():
                raise CampaignGuardError(f"identity field missing: {field}")
        if not item["tenant"].startswith("gwload-"):
            raise CampaignGuardError("identity tenant must use gwload- prefix")
        if not item["org"].startswith("gwload-"):
            raise CampaignGuardError("identity org must use gwload- prefix")
        if not item["user"].startswith("gwload-"):
            raise CampaignGuardError("identity user must use gwload- prefix")


def identity_seed(key: str) -> str:
    return "gwload-fp-" + hashlib.sha256(key.encode("utf-8")).hexdigest()[:16]


def session_hash(session_id: str) -> str:
    return hashlib.sha256(session_id.encode("utf-8")).hexdigest()[:16]


def client_request_id(run_seed: int, client_id: int, turn: int, nonce: int) -> str:
    return f"gwload-req-{run_seed}-{client_id}-{turn}-{nonce}"


def build_content(shape: str, turn: int, run_seed: int) -> str:
    tag = f"gwload synthetic seed={run_seed} turn={turn}"
    if shape == "plain":
        return f"{tag} plain request. Reply with a short synthetic acknowledgement."
    if shape == "mixed-language":
        return f"{tag} 合成探测请求 / synthetic mixed-language probe. 请返回简短确认。"
    if shape == "code":
        return (
            f"{tag} code request:\n```python\n"
            "def gwload_placeholder(x: int) -> int:\n    return x + 1\n```\n"
            "Explain the return value in one line."
        )
    if shape == "json-tool":
        return json.dumps(
            {
                "instruction": tag,
                "tool_name": "gwload_synthetic_tool",
                "arguments": {"item": f"placeholder-{turn}", "count": turn},
            },
            ensure_ascii=False,
        )
    if shape == "long-context":
        block = f"[gwload segment turn={turn}] synthetic context padding. "
        return tag + " long-context request:\n" + (block * (6 + turn))
    if shape == "streaming":
        return f"{tag} streaming probe with several words for chunked delivery."
    raise CampaignGuardError(f"unknown content shape: {shape}")


def build_payload(endpoint_key: str, model: str, content: str) -> dict[str, Any]:
    guard_model(model, ALL_MODEL_IDS)
    if endpoint_key in ("chat", "chat_stream"):
        return {
            "model": model,
            "messages": [{"role": "user", "content": content}],
            "max_tokens": 16,
            "stream": endpoint_key == "chat_stream",
        }
    if endpoint_key == "messages":
        return {
            "model": model,
            "max_tokens": 16,
            "messages": [{"role": "user", "content": content}],
            "stream": False,
        }
    if endpoint_key == "responses":
        return {
            "model": model,
            "input": content,
            "max_output_tokens": 16,
            "stream": False,
        }
    raise CampaignGuardError(f"unknown endpoint: {endpoint_key}")


def build_headers(
    identity: dict[str, Any],
    request_id: str,
    session_id: str,
    endpoint_key: str,
) -> dict[str, str]:
    headers = {
        "Content-Type": "application/json",
        "Authorization": f"Bearer {identity['key']}",
        "X-Gw-Client-Request-Id": request_id,
        "X-Gw-Session-Id": session_id,
        "X-Device-Seed": identity["device_seed"],
        "User-Agent": "gwload-runner/1.0",
    }
    if endpoint_key == "messages":
        headers["anthropic-version"] = "2023-06-01"
    if endpoint_key == "chat_stream":
        headers["Accept"] = "text/event-stream"
    return headers


def build_session_turns(
    tier: str,
    registry: Iterable[str] = ALL_MODEL_IDS,
    run_seed: int = 0,
    session_index: int = 0,
) -> list[dict[str, Any]]:
    allowed = set(registry)
    for model in allowed:
        guard_model(model, allowed)
    endpoint_offset = session_index % len(TIER_ENDPOINT_CYCLE)
    turns: list[dict[str, Any]] = []
    if tier in TIER_SEQUENCES:
        sequence = TIER_SEQUENCES[tier]
    elif tier == "long":
        turn_count = 11 + (run_seed + session_index) % 10
        sequence = [
            (LONG_MODEL_CYCLE[i % len(LONG_MODEL_CYCLE)], SHAPES[i % len(SHAPES)])
            for i in range(turn_count)
        ]
    else:
        raise CampaignGuardError(f"unknown session tier: {tier}")

    for index, (alias, shape) in enumerate(sequence):
        model = MODEL_ALIASES[alias]
        guard_model(model, allowed)
        endpoint_key = TIER_ENDPOINT_CYCLE[(index + endpoint_offset) % len(TIER_ENDPOINT_CYCLE)]
        if tier == "long" and index in (0, len(sequence) - 1):
            endpoint_key = "chat_stream"
        turns.append(
            {
                "turn": index + 1,
                "model": model,
                "shape": shape,
                "endpoint": endpoint_key,
                "stream": endpoint_key == "chat_stream",
            }
        )
    return turns


def classify_response(status: int, body_text: str = "") -> str:
    if 200 <= status < 300:
        return "ok"
    low = (body_text or "").lower()
    if "ingress_capacity_exceeded" in low:
        return "ingress_capacity"
    if (
        "no available provider" in low
        or "quota exhausted" in low
        or "balance exhausted" in low
        # 503 provider_circuit_open 是网关文档化契约：候选凭据都被上游失败
        # 熔断（auth/quota/transient 等），message 带 "temporarily
        # circuit-open (cause: ...)"。它是上游被阻断的可重试终态，不是未解释
        # 的网关缺陷 5xx（2026-12-25 L5 quota_exhausted 定向复测实测一条）。
        or "provider_circuit_open" in low
        or "circuit-open" in low
        or ("provider" in low and ("disabled" in low or "unavailable" in low))
    ):
        return "upstream_blocked"
    if status == 402:
        return "quota_exhausted"
    if status == 429:
        return "rate_limited_upstream"
    if status in (401, 403):
        return "auth_error"
    if status == 404:
        return "not_found"
    if status == 400:
        return "invalid_request"
    if status >= 500:
        return "gateway_5xx"
    return f"http_{status}"


def percentile(values: list[float], p: float) -> float:
    if not values:
        return 0.0
    ordered = sorted(values)
    idx = min(len(ordered) - 1, max(0, int(round((p / 100.0) * (len(ordered) - 1)))))
    return ordered[idx]


def _empty_bucket() -> dict[str, Any]:
    return {
        "count": 0,
        "ok": 0,
        "fail": 0,
        "latencies_ms": [],
        "errors": {},
    }


def _add_to_bucket(bucket: dict[str, Any], record: dict[str, Any]) -> None:
    bucket["count"] += 1
    bucket["latencies_ms"].append(float(record.get("latency_ms", 0.0)))
    if record.get("ok"):
        bucket["ok"] += 1
    else:
        bucket["fail"] += 1
        error_class = str(record.get("error_class", "unknown"))
        bucket["errors"][error_class] = bucket["errors"].get(error_class, 0) + 1


def _finalize_bucket(bucket: dict[str, Any]) -> dict[str, Any]:
    latencies = bucket.pop("latencies_ms")
    bucket["p50_ms"] = round(percentile(latencies, 50), 1)
    bucket["p95_ms"] = round(percentile(latencies, 95), 1)
    bucket["p99_ms"] = round(percentile(latencies, 99), 1)
    return bucket


def summarize_records(
    records: list[dict[str, Any]],
    meta: dict[str, Any] | None = None,
) -> dict[str, Any]:
    groups: dict[str, dict[str, dict[str, Any]]] = {
        "model": {},
        "endpoint": {},
        "shape": {},
        "tenant": {},
        "tier": {},
        "scenario": {},
    }
    total = 0
    ok = 0
    errors: dict[str, int] = {}
    all_latencies: list[float] = []
    missing_server_request_id = 0
    unknown_credential_id = 0
    for record in records:
        total += 1
        latency = float(record.get("latency_ms", 0.0))
        all_latencies.append(latency)
        if record.get("ok"):
            ok += 1
        else:
            error_class = str(record.get("error_class", "unknown"))
            errors[error_class] = errors.get(error_class, 0) + 1
        if not record.get("server_request_id"):
            missing_server_request_id += 1
        if str(record.get("credential_id", "unknown")) == "unknown":
            unknown_credential_id += 1
        for key, field in (
            ("model", "model_requested"),
            ("endpoint", "endpoint"),
            ("shape", "shape"),
            ("tenant", "tenant"),
            ("tier", "tier"),
            ("scenario", "scenario"),
        ):
            value = str(record.get(field, "unknown"))
            bucket = groups[key].setdefault(value, _empty_bucket())
            _add_to_bucket(bucket, record)

    summary: dict[str, Any] = {
        "campaign_id": CAMPAIGN_ID,
        "total": total,
        "ok": ok,
        "fail": total - ok,
        "ok_rate": round(ok / total, 4) if total else 0.0,
        "p50_ms": round(percentile(all_latencies, 50), 1),
        "p95_ms": round(percentile(all_latencies, 95), 1),
        "p99_ms": round(percentile(all_latencies, 99), 1),
        "error_classes": errors,
        "missing_server_request_id": missing_server_request_id,
        "unknown_credential_id": unknown_credential_id,
        "by_model": {k: _finalize_bucket(v) for k, v in groups["model"].items()},
        "by_endpoint": {k: _finalize_bucket(v) for k, v in groups["endpoint"].items()},
        "by_shape": {k: _finalize_bucket(v) for k, v in groups["shape"].items()},
        "by_tenant": {k: _finalize_bucket(v) for k, v in groups["tenant"].items()},
        "by_tier": {k: _finalize_bucket(v) for k, v in groups["tier"].items()},
        "by_scenario": {k: _finalize_bucket(v) for k, v in groups["scenario"].items()},
    }
    if meta:
        summary["meta"] = meta
    return summary


def unexplained_failures(
    summary: dict[str, Any],
    allowed_error_classes: Iterable[str] = (),
) -> dict[str, int]:
    allowed = set(allowed_error_classes)
    return {
        error_class: count
        for error_class, count in summary.get("error_classes", {}).items()
        if error_class not in allowed and count > 0
    }


def summary_exit_code(
    summary: dict[str, Any],
    allowed_error_classes: Iterable[str] = (),
    stopped_reason: str | None = None,
) -> int:
    errors = summary.get("error_classes", {})
    if errors.get("auth_error", 0) > 0:
        return 2
    unexplained = unexplained_failures(summary, allowed_error_classes)
    if unexplained or stopped_reason:
        return 1
    return 0


def load_phase_plan(mode: str) -> list[dict[str, Any]]:
    if mode not in MODE_PHASES:
        raise CampaignGuardError(f"unknown mode: {mode}")
    spec = MODE_PHASES[mode]
    steps = spec["steps"]
    if steps == "smoke":
        steps = MODE_PHASES["smoke"]["steps"]
    elif steps == "full":
        out: list[dict[str, Any]] = []
        for phase_name, phase in PHASES.items():
            for step in phase["steps"]:
                runtime = scenario_runtime(step["scenario"])
                out.append(
                    {
                        "phase": phase_name,
                        "phase_name": phase["name"],
                        "scenario": step["scenario"],
                        "clients": step["clients"],
                        "duration_seconds": step["duration_seconds"],
                        "tiers": step["tiers"],
                        "inject": copy.deepcopy(runtime.get("inject")),
                        "allow_error_classes": list(runtime.get("allow_error_classes", [])),
                        "rotation": copy.deepcopy(runtime.get("rotation")),
                        "reconcile": bool(runtime.get("reconcile", False)),
                    }
                )
        return out
    return [copy.deepcopy(step) for step in steps]
