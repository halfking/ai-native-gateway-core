#!/usr/bin/env python3
"""Persistent-session load agent for routing reliability scenarios.

Runs on the client host (192.168.31.32).  Unlike load_runner.py (which creates
a new session per tier cycle), this agent keeps one fixed session id per client
for the whole phase so that a sticky binding established in a warmup phase
survives across fault/recovery phases driven by routing_reliability.py.

Only campaign models (``__gwload_20261221__*``) are allowed.  Keys arrive via
stdin (``--keys-stdin``) and are never logged.
"""
from __future__ import annotations

import argparse
import asyncio
import json
import sys
import time
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))
sys.dont_write_bytecode = True
import campaign_lib as lib  # noqa: E402


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--gateway-url", required=True)
    parser.add_argument("--model", required=True)
    parser.add_argument("--clients", type=int, default=8)
    parser.add_argument("--duration-seconds", type=float, default=15.0)
    parser.add_argument("--run-seed", type=int, default=0)
    parser.add_argument("--phase", default="phase")
    parser.add_argument("--session-prefix", default="rr")
    parser.add_argument("--endpoint", default="chat", choices=["chat", "chat_stream"])
    parser.add_argument("--timeout-seconds", type=float, default=30.0)
    parser.add_argument("--out-dir", required=True)
    parser.add_argument("--keys-stdin", action="store_true")
    return parser.parse_args(argv)


def load_identities(keys_stdin: bool) -> list[dict[str, Any]]:
    raw = sys.stdin.read() if keys_stdin else ""
    if not raw.strip():
        raise lib.CampaignGuardError("identities missing: pass --keys-stdin JSON")
    try:
        data = json.loads(raw)
    except json.JSONDecodeError as exc:
        raise lib.CampaignGuardError(f"identities JSON invalid: {exc}") from exc
    if not isinstance(data, list) or not data:
        raise lib.CampaignGuardError("identities must be a non-empty JSON array")
    identities: list[dict[str, Any]] = []
    for item in data:
        if not isinstance(item, dict):
            raise lib.CampaignGuardError("identity entry must be an object")
        key = str(item.get("key", "")).strip()
        if not key:
            raise lib.CampaignGuardError("identity key missing")
        identities.append(
            {
                "key": key,
                "tenant": str(item.get("tenant", "")).strip(),
                "org": str(item.get("org", "")).strip(),
                "user": str(item.get("user", "")).strip(),
                "alias": str(item.get("alias", "")).strip(),
                "device_seed": str(item.get("device_seed", "")).strip()
                or lib.identity_seed(key),
            }
        )
    lib.validate_identities(identities)
    return identities


async def _one_request(
    session: Any,
    identity: dict[str, Any],
    request_id: str,
    session_id: str,
    model: str,
    endpoint: str,
    phase: str,
    client_id: int,
    seq: int,
    base_url: str,
) -> dict[str, Any]:
    import aiohttp

    content = (
        f"gwload-rr phase={phase} client={client_id} seq={seq} "
        "synthetic reliability probe. Reply with a short acknowledgement."
    )
    payload = lib.build_payload(endpoint, model, content)
    headers = lib.build_headers(identity, request_id, session_id, endpoint)
    record: dict[str, Any] = {
        "ts_utc": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "phase": phase,
        "client_id": client_id,
        "seq": seq,
        "client_request_id": request_id,
        "server_request_id": "",
        "session_id": session_id,
        "session_hash": lib.session_hash(session_id),
        "model_requested": model,
        "endpoint": endpoint,
        "status": 0,
        "ok": False,
        "error_class": "",
        "latency_ms": 0.0,
    }
    started = time.perf_counter()
    status = 0
    error_class = ""
    try:
        async with session.post(base_url + lib.ENDPOINTS[endpoint], json=payload, headers=headers) as resp:
            status = resp.status
            record["server_request_id"] = resp.headers.get("X-Request-Id", "")
            if endpoint == "chat_stream" and 200 <= status < 300:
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
    return record


async def run_async(args: argparse.Namespace, identities: list[dict[str, Any]]) -> int:
    import aiohttp

    base_url = lib.validate_gateway_url(args.gateway_url)
    allowed = lib.allowed_models(
        str(Path(__file__).resolve().parent / "model-registry.json")
    )
    lib.guard_model(args.model, allowed)
    out_dir = Path(args.out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)
    records_path = out_dir / "requests.jsonl"
    summary_path = out_dir / "summary.json"
    if records_path.exists():
        records_path.unlink()

    timeout = aiohttp.ClientTimeout(total=args.timeout_seconds)
    connector = aiohttp.TCPConnector(limit=max(4, args.clients * 2), ssl=False)
    deadline = time.monotonic() + args.duration_seconds
    import threading

    write_lock = threading.Lock()

    async with aiohttp.ClientSession(timeout=timeout, connector=connector) as shared_session:

        async def client_loop(client_id: int) -> None:
            identity = identities[client_id % len(identities)]
            # Gateway sanitizeGwSessionHeader only accepts gw_/gt_/gs_ prefixed
            # X-Gw-Session-Id values; anything else becomes "" (fresh session
            # every request, no L1 sticky key). Ensure the gw_ namespace.
            prefix = args.session_prefix
            if not prefix.startswith(("gw_", "gt_", "gs_")):
                prefix = "gw_" + prefix
            session_id = f"{prefix}-{args.run_seed}-c{client_id}"
            seq = 0
            while time.monotonic() < deadline:
                seq += 1
                request_id = lib.client_request_id(
                    args.run_seed, client_id, seq, client_id * 1000 + seq
                )
                record = await _one_request(
                    shared_session,
                    identity,
                    request_id,
                    session_id,
                    args.model,
                    args.endpoint,
                    args.phase,
                    client_id,
                    seq,
                    base_url,
                )
                with write_lock:
                    with records_path.open("a", encoding="utf-8") as fh:
                        fh.write(json.dumps(record, ensure_ascii=False) + "\n")

        await asyncio.gather(*[client_loop(i) for i in range(args.clients)])

    records: list[dict[str, Any]] = []
    if records_path.exists():
        for line in records_path.read_text(encoding="utf-8").splitlines():
            if line.strip():
                records.append(json.loads(line))
    meta = {
        "scenario": args.phase,
        "phase": args.phase,
        "model": args.model,
        "clients": args.clients,
        "duration_seconds": args.duration_seconds,
        "run_seed": args.run_seed,
        "session_prefix": args.session_prefix,
        "endpoint": args.endpoint,
    }
    summary = lib.summarize_records(records, meta)
    summary["phase"] = args.phase
    summary["clients"] = args.clients
    summary["model"] = args.model
    summary["sessions"] = sorted({r.get("session_id", "") for r in records})
    summary_path.write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    print(json.dumps(summary, ensure_ascii=False))
    return 0


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    try:
        lib.validate_gateway_url(args.gateway_url)
        if args.clients < 1 or args.duration_seconds <= 0:
            raise lib.CampaignGuardError("clients>=1 and duration_seconds>0 required")
        identities = load_identities(args.keys_stdin)
        return asyncio.run(run_async(args, identities))
    except lib.CampaignGuardError as exc:
        print(f"RR_AGENT_GUARD_FAIL {exc}", file=sys.stderr)
        return 2
    except lib.ApprovalRequired as exc:
        print(f"RR_AGENT_APPROVAL_REQUIRED {exc}", file=sys.stderr)
        return 3


if __name__ == "__main__":
    raise SystemExit(main())
