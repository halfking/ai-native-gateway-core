#!/usr/bin/env python3
"""Campaign load runner for the target 211 gateway (isolated or existing211; executed on .32).

Design constraints from the plan:
- API keys only via stdin (--keys-stdin) or environment; never argv/output/records.
- Every model is validated against the campaign manifest before send.
- Each client runs sessions sequentially; concurrency equals active client loops.
- Output is JSONL records plus a summary JSON, with no prompt/response bodies.
- Non-zero exit codes: 1 unexplained failures/stop, 2 auth or guard violation.
"""
from __future__ import annotations

import argparse
import asyncio
import json
import os
import sys
import time
from collections import deque
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))
import campaign_lib as lib  # noqa: E402

DEFAULT_MANIFEST = Path(__file__).resolve().parent.parent / "02-test-data" / "seeds" / "model-registry.json"


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="Gateway parallel campaign load runner")
    parser.add_argument("--gateway-url", default=os.environ.get("GWLOAD_GATEWAY_URL", lib.GATEWAY_URL))
    parser.add_argument("--model-manifest", default=str(DEFAULT_MANIFEST))
    parser.add_argument("--clients", type=int, default=20)
    parser.add_argument("--duration-seconds", type=float, default=0.0)
    parser.add_argument("--rounds", type=int, default=0, help="sessions per client when duration is 0")
    parser.add_argument("--tiers", default="short,medium,long")
    parser.add_argument("--scenario", default="healthy")
    parser.add_argument("--run-seed", type=int, default=0)
    parser.add_argument("--out-dir", default="")
    parser.add_argument("--keys-stdin", action="store_true")
    parser.add_argument("--allow-error-class", action="append", default=[])
    parser.add_argument("--max-error-rate", type=float, default=0.05)
    parser.add_argument("--stop-window-seconds", type=float, default=60.0)
    parser.add_argument("--stop-min-samples", type=int, default=20)
    parser.add_argument("--timeout-seconds", type=float, default=30.0)
    parser.add_argument("--max-requests", type=int, default=0, help="0 = unlimited")
    parser.add_argument("--plan-only", action="store_true")
    return parser.parse_args(argv)


def load_identities(args: argparse.Namespace) -> list[dict[str, Any]]:
    raw = ""
    if args.keys_stdin:
        raw = sys.stdin.read()
    else:
        raw = os.environ.get("GWLOAD_API_KEYS_JSON", "")
    if not raw.strip():
        raise lib.CampaignGuardError(
            "identities missing: pass --keys-stdin JSON or set GWLOAD_API_KEYS_JSON"
        )
    try:
        data = json.loads(raw)
    except json.JSONDecodeError as exc:
        raise lib.CampaignGuardError(f"identities JSON invalid: {exc}") from exc
    if not isinstance(data, list):
        raise lib.CampaignGuardError("identities must be a JSON array")
    identities: list[dict[str, Any]] = []
    for item in data:
        if not isinstance(item, dict):
            raise lib.CampaignGuardError("identity entry must be an object")
        key = str(item.get("key", "")).strip()
        if not key:
            raise lib.CampaignGuardError("identity key missing")
        identity = {
            "key": key,
            "tenant": str(item.get("tenant", "")).strip(),
            "org": str(item.get("org", "")).strip(),
            "user": str(item.get("user", "")).strip(),
            "alias": str(item.get("alias", "")).strip(),
            "device_seed": str(item.get("device_seed", "")).strip() or lib.identity_seed(key),
        }
        identities.append(identity)
    lib.validate_identities(identities)
    return identities


def build_plan(args: argparse.Namespace, allowed: set[str]) -> dict[str, Any]:
    tiers = [t.strip() for t in args.tiers.split(",") if t.strip()]
    if not tiers:
        raise lib.CampaignGuardError("at least one tier required")
    for tier in tiers:
        lib.build_session_turns(tier, allowed, args.run_seed, 0)
    sample_tier = tiers[0]
    return {
        "campaign_id": lib.CAMPAIGN_ID,
        "gateway_url": lib.validate_gateway_url(args.gateway_url),
        "scenario": args.scenario,
        "clients": args.clients,
        "duration_seconds": args.duration_seconds,
        "rounds": args.rounds,
        "tiers": tiers,
        "models": sorted(allowed),
        "sample_session": {
            "tier": sample_tier,
            "turns": lib.build_session_turns(sample_tier, allowed, args.run_seed, 0),
        },
        "allow_error_classes": sorted(set(args.allow_error_class)),
        "max_error_rate": args.max_error_rate,
        "plan_only": True,
    }


async def _run_one(
    session: Any,
    identity: dict[str, Any],
    request_id: str,
    session_id: str,
    turn: dict[str, Any],
    client_id: int,
    args: argparse.Namespace,
    base_url: str,
) -> dict[str, Any]:
    import aiohttp  # lazy import so --plan-only and unit tests need no aiohttp

    endpoint_key = turn["endpoint"]
    path = lib.ENDPOINTS[endpoint_key]
    content = lib.build_content(turn["shape"], turn["turn"], args.run_seed)
    payload = lib.build_payload(endpoint_key, turn["model"], content)
    headers = lib.build_headers(identity, request_id, session_id, endpoint_key)
    record: dict[str, Any] = {
        "ts_utc": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "scenario": args.scenario,
        "client_id": client_id,
        "client_request_id": request_id,
        "server_request_id": "",
        "session_hash": lib.session_hash(session_id),
        "tenant": identity["tenant"],
        "org": identity["org"],
        "user": identity["user"],
        "model_requested": turn["model"],
        "model_returned": "",
        "endpoint": endpoint_key,
        "turn": turn["turn"],
        "tier": turn["tier"] if "tier" in turn else "",
        "shape": turn["shape"],
        "status": 0,
        "ok": False,
        "error_class": "",
        "latency_ms": 0.0,
        "retry_count": 0,
        "attempts": [],
        "credential_id": "unknown",
        "upstream_model": "",
    }
    started = time.perf_counter()
    status = 0
    error_class = ""
    try:
        async with session.post(base_url + path, json=payload, headers=headers) as resp:
            status = resp.status
            record["server_request_id"] = resp.headers.get("X-Request-Id", "")
            record["credential_id"] = (
                resp.headers.get("X-Gw-Credential-Id")
                or resp.headers.get("X-Credential-Id")
                or "unknown"
            )
            record["upstream_model"] = (
                resp.headers.get("X-Gw-Upstream-Model")
                or resp.headers.get("X-Gw-Routed-Model")
                or ""
            )
            if endpoint_key == "chat_stream" and 200 <= status < 300:
                chunks = 0
                tail = b""
                async for chunk in resp.content.iter_any():
                    chunks += 1
                    tail = (tail + chunk)[-64:]
                if chunks == 0 or b"[DONE]" not in tail:
                    error_class = "stream_truncated"
                else:
                    error_class = "ok"
            else:
                body_bytes = await resp.read()
                body_text = body_bytes[:4096].decode("utf-8", errors="replace")
                if 200 <= status < 300:
                    try:
                        parsed = json.loads(body_text) if body_text else {}
                        if isinstance(parsed, dict) and isinstance(parsed.get("model"), str):
                            record["model_returned"] = parsed["model"]
                    except json.JSONDecodeError:
                        pass
                    error_class = "ok"
                else:
                    error_class = lib.classify_response(status, body_text)
    except asyncio.TimeoutError:
        status = 0
        error_class = "timeout"
    except aiohttp.ClientError:
        status = 0
        error_class = "network_error"
    latency_ms = (time.perf_counter() - started) * 1000.0
    record["status"] = status
    record["latency_ms"] = round(latency_ms, 2)
    record["error_class"] = error_class
    record["ok"] = error_class == "ok"
    record["attempts"] = [
        {"index": 1, "status": status, "latency_ms": record["latency_ms"], "error_class": error_class}
    ]
    return record


async def run_async(args: argparse.Namespace, identities: list[dict[str, Any]]) -> int:
    import aiohttp

    base_url = lib.validate_gateway_url(args.gateway_url)
    allowed = lib.allowed_models(args.model_manifest)
    tiers = [t.strip() for t in args.tiers.split(",") if t.strip()]
    for tier in tiers:
        lib.build_session_turns(tier, allowed, args.run_seed, 0)
    rounds = args.rounds
    if args.duration_seconds <= 0 and rounds <= 0:
        rounds = 1
    out_dir = Path(args.out_dir or f"./gwload-results/{args.scenario}-{int(time.time())}")
    out_dir.mkdir(parents=True, exist_ok=True)
    records_path = out_dir / "requests.jsonl"
    summary_path = out_dir / "summary.json"

    stop_event = asyncio.Event()
    stop_reason: list[str] = []
    write_lock = asyncio.Lock()
    state = {"sent": 0}
    window: deque[tuple[float, bool, str]] = deque()
    allowed_errors = set(args.allow_error_class)

    def register_stop(reason: str) -> None:
        if not stop_event.is_set():
            stop_reason.append(reason)
            stop_event.set()

    def note_result(now: float, record: dict[str, Any]) -> None:
        window.append((now, bool(record["ok"]), str(record["error_class"])))
        if record["error_class"] == "auth_error":
            register_stop("auth_error")
        if record["error_class"] == "guard_violation":
            register_stop("guard_violation")
        cutoff = now - args.stop_window_seconds
        while window and window[0][0] < cutoff:
            window.popleft()
        if len(window) >= args.stop_min_samples:
            explained = sum(
                1 for _, ok, error_class in window
                if not ok and error_class not in allowed_errors
            )
            rate = explained / len(window)
            if rate > args.max_error_rate:
                register_stop(f"error_rate_window:{rate:.4f}")

    async def client_loop(client_id: int) -> None:
        aiohttp_session = shared_session
        cycle = 0
        while not stop_event.is_set():
            if args.max_requests and state["sent"] >= args.max_requests:
                return
            if args.duration_seconds > 0 and time.monotonic() >= deadline:
                return
            if rounds > 0 and cycle >= rounds:
                return
            tier = tiers[(client_id + cycle) % len(tiers)]
            identity = identities[client_id % len(identities)]
            session_id = f"gwload-sess-{args.run_seed}-{client_id}-{cycle}"
            turns = lib.build_session_turns(tier, allowed, args.run_seed, client_id + cycle)
            for turn in turns:
                if stop_event.is_set():
                    return
                if args.duration_seconds > 0 and time.monotonic() >= deadline:
                    return
                state["sent"] += 1
                request_id = lib.client_request_id(
                    args.run_seed, client_id, turn["turn"], cycle
                )
                turn_with_tier = dict(turn)
                turn_with_tier["tier"] = tier
                record = await _run_one(
                    aiohttp_session,
                    identity,
                    request_id,
                    session_id,
                    turn_with_tier,
                    client_id,
                    args,
                    base_url,
                )
                record["tier"] = tier
                now = time.monotonic()
                note_result(now, record)
                async with write_lock:
                    with records_path.open("a", encoding="utf-8") as fh:
                        fh.write(json.dumps(record, ensure_ascii=False) + "\n")
            cycle += 1

    started_at = time.monotonic()
    deadline = started_at + args.duration_seconds if args.duration_seconds > 0 else float("inf")
    timeout = aiohttp.ClientTimeout(total=args.timeout_seconds)
    connector = aiohttp.TCPConnector(limit=max(4, args.clients * 2), ssl=False)
    async with aiohttp.ClientSession(timeout=timeout, connector=connector) as shared_session:
        tasks = [asyncio.create_task(client_loop(i)) for i in range(args.clients)]
        await asyncio.gather(*tasks)
    wall_seconds = time.monotonic() - started_at

    records: list[dict[str, Any]] = []
    if records_path.exists():
        for line in records_path.read_text(encoding="utf-8").splitlines():
            if line.strip():
                records.append(json.loads(line))
    meta = {
        "scenario": args.scenario,
        "clients": args.clients,
        "tiers": tiers,
        "duration_seconds": args.duration_seconds,
        "timeout_seconds": args.timeout_seconds,
        "rounds": rounds if rounds > 0 else None,
        "run_seed": args.run_seed,
        "wall_seconds": round(wall_seconds, 2),
        "allowed_error_classes": sorted(allowed_errors),
        "max_error_rate": args.max_error_rate,
        "models": sorted(allowed),
    }
    summary = lib.summarize_records(records, meta)
    reason = stop_reason[0] if stop_reason else None
    summary["stopped_reason"] = reason
    summary["exit_code"] = lib.summary_exit_code(summary, allowed_errors, reason)
    summary_path.write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    print(json.dumps(summary, ensure_ascii=False))
    return int(summary["exit_code"])


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    try:
        allowed = lib.allowed_models(args.model_manifest)
        if args.plan_only:
            print(json.dumps(build_plan(args, allowed), ensure_ascii=False, indent=2))
            return 0
        lib.validate_gateway_url(args.gateway_url)
        identities = load_identities(args)
        if args.clients < 1:
            raise lib.CampaignGuardError("clients must be >= 1")
        return asyncio.run(run_async(args, identities))
    except lib.CampaignGuardError as exc:
        print(f"LOAD_RUNNER_GUARD_FAIL {exc}", file=sys.stderr)
        return 2
    except lib.ApprovalRequired as exc:
        print(f"LOAD_RUNNER_APPROVAL_REQUIRED {exc}", file=sys.stderr)
        return 3


if __name__ == "__main__":
    raise SystemExit(main())
