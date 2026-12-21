#!/usr/bin/env python3
"""Validate the campaign model namespace without making network calls."""
from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

DEFAULT_PREFIX = "__gwload_20261221__"


def load_models(path: Path) -> list[str]:
    data = json.loads(path.read_text(encoding="utf-8"))
    models = [str(item["id"]) for item in data.get("models", [])]
    prefix = str(data.get("model_prefix", ""))
    if prefix != DEFAULT_PREFIX:
        raise ValueError(f"manifest prefix must be {DEFAULT_PREFIX!r}")
    return models


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--manifest", required=True)
    parser.add_argument("--model", action="append", default=[])
    parser.add_argument("--prefix", default=DEFAULT_PREFIX)
    args = parser.parse_args()

    manifest = Path(args.manifest)
    if not manifest.exists():
        print(f"MODEL_GUARD_FAIL missing_manifest={manifest}", file=sys.stderr)
        return 2
    try:
        allowed = load_models(manifest)
    except (OSError, ValueError, json.JSONDecodeError) as exc:
        print(f"MODEL_GUARD_FAIL manifest_error={type(exc).__name__}", file=sys.stderr)
        return 2

    if args.prefix != DEFAULT_PREFIX:
        print("MODEL_GUARD_FAIL prefix_override_not_allowed", file=sys.stderr)
        return 2
    if len(allowed) != len(set(allowed)) or not allowed:
        print("MODEL_GUARD_FAIL duplicate_or_empty_manifest", file=sys.stderr)
        return 2
    if any(not model.startswith(DEFAULT_PREFIX) for model in allowed):
        print("MODEL_GUARD_FAIL manifest_contains_non_campaign_model", file=sys.stderr)
        return 2
    if args.model:
        invalid = [model for model in args.model if model not in allowed or not model.startswith(DEFAULT_PREFIX)]
        if invalid:
            print("MODEL_GUARD_FAIL invalid_model_input", file=sys.stderr)
            return 1
    print(json.dumps({"status": "PASS", "prefix": DEFAULT_PREFIX, "model_count": len(allowed)}, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
