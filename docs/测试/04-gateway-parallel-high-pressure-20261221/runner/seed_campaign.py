#!/usr/bin/env python3
"""Render/apply isolated campaign seed data.

Subcommands:
  plan         offline summary of fixtures and generated SQL digest
  render-sql   emit idempotent SQL for tenants/orgs/users/wallets
  admin-seed   run on 192.168.31.32; reads {"admin_token": "..."} from stdin
               and creates providers/credentials/models/API keys via admin API

Raw API keys are written only to --keys-out with mode 0600 when requested and
are never printed to stdout/stderr.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any, Callable

sys.path.insert(0, str(Path(__file__).resolve().parent))
import campaign_lib as lib  # noqa: E402

CAMPAIGN_DIR = Path(__file__).resolve().parent.parent
IDENTITY_MATRIX = CAMPAIGN_DIR / "02-test-data" / "seeds" / "identity-matrix.json"
USERS_PER_ORG = 5
KEYS_PER_USER = 2


def load_identity_matrix(path: Path = IDENTITY_MATRIX) -> dict[str, Any]:
    data = json.loads(path.read_text(encoding="utf-8"))
    if data.get("campaign_id") != lib.CAMPAIGN_ID:
        raise lib.CampaignGuardError("identity matrix campaign mismatch")
    return data


def expand_users(matrix: dict[str, Any]) -> list[dict[str, str]]:
    users: list[dict[str, str]] = []
    for tenant in matrix.get("tenants", []):
        tcode = str(tenant["code"])
        for org in tenant.get("organizations", []):
            ocode = str(org)
            short_tenant = tcode.replace("gwload-tenant-", "")
            short_org = ocode.replace(f"gwload-org-{short_tenant}-", "")
            for idx in range(1, int(matrix.get("users_per_org", USERS_PER_ORG)) + 1):
                username = f"gwload-u-{short_tenant}-{short_org}-{idx}"
                users.append({"tenant": tcode, "org": ocode, "user": username})
    return users


def expand_identities(matrix: dict[str, Any]) -> list[dict[str, str]]:
    items: list[dict[str, str]] = []
    for user in expand_users(matrix):
        for k in range(1, int(matrix.get("keys_per_user", KEYS_PER_USER)) + 1):
            device_seed = f"gwload-fp-{user['tenant']}-{user['org']}-{user['user']}-k{k}"
            items.append(
                {
                    "tenant": user["tenant"],
                    "org": user["org"],
                    "user": user["user"],
                    "alias": f"gwload-key-{user['user']}-k{k}",
                    "device_seed": device_seed,
                }
            )
    return items


def sql_quote(value: str) -> str:
    return "'" + value.replace("'", "''") + "'"


def identity_sql(matrix: dict[str, Any]) -> str:
    lines = [
        "-- Campaign isolated seed SQL (generated; no secrets).",
        "BEGIN;",
        "SET LOCAL lock_timeout = '5s';",
        "SET LOCAL statement_timeout = '30s';",
    ]
    for tenant in matrix.get("tenants", []):
        tcode = str(tenant["code"])
        lines.append(
            "INSERT INTO tenants (code, name, status, description) VALUES "
            f"({sql_quote(tcode)}, {sql_quote(tcode + ' loadtest')}, 'active', 'gwload campaign') "
            "ON CONFLICT (code) DO NOTHING;"
        )
        for org in tenant.get("organizations", []):
            ocode = str(org)
            lines.append(
                "INSERT INTO organizations (tenant_id, code, name, description, is_default, enabled) "
                f"VALUES ({sql_quote(tcode)}, {sql_quote(ocode)}, {sql_quote(ocode)}, 'gwload campaign', "
                "FALSE, TRUE) "
                "ON CONFLICT (tenant_id, code) DO UPDATE SET name = EXCLUDED.name, enabled = TRUE;"
            )
    for user in expand_users(matrix):
        lines.append(
            "INSERT INTO users (tenant_id, username, password_hash, display_name, email, role, enabled, org_id) "
            f"SELECT {sql_quote(user['tenant'])}, {sql_quote(user['user'])}, "
            "'gwload-disabled-not-a-login-hash', "
            f"{sql_quote(user['user'])}, {sql_quote(user['user'] + '@gwload.invalid')}, 'tenant_admin', TRUE, o.id "
            f"FROM organizations o WHERE o.tenant_id = {sql_quote(user['tenant'])} "
            f"AND o.code = {sql_quote(user['org'])} "
            "ON CONFLICT (username) DO UPDATE SET org_id = EXCLUDED.org_id, enabled = TRUE;"
        )
    for tenant in matrix.get("tenants", []):
        tcode = str(tenant["code"])
        lines.append(
            "INSERT INTO tenant_credit_wallets (tenant_id, balance_credits, locked_credits, granted_balance, purchased_balance) "
            f"VALUES ({sql_quote(tcode)}, 1000000000, 0, 1000000000, 0) "
            "ON CONFLICT (tenant_id) DO UPDATE SET balance_credits = EXCLUDED.balance_credits;"
        )
        for org in tenant.get("organizations", []):
            ocode = str(org)
            lines.append(
                "INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, locked_credits, credit_limit_credits, credit_policy) "
                f"SELECT o.id, o.tenant_id, 1000000000, 0, NULL, 'warn' FROM organizations o "
                f"WHERE o.tenant_id = {sql_quote(tcode)} AND o.code = {sql_quote(ocode)} "
                "ON CONFLICT (org_id) DO UPDATE SET balance_credits = EXCLUDED.balance_credits;"
            )
    for user in expand_users(matrix):
        lines.append(
            "INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, locked_credits, credit_limit_credits, credit_policy) "
            "SELECT u.id, u.tenant_id, 1000000000, 0, NULL, 'warn' FROM users u "
            f"WHERE u.username = {sql_quote(user['user'])} "
            "ON CONFLICT (user_id) DO UPDATE SET balance_credits = EXCLUDED.balance_credits;"
        )
    lines.append("COMMIT;")
    return "\n".join(lines) + "\n"


def plan(matrix_path: Path) -> dict[str, Any]:
    matrix = load_identity_matrix(matrix_path)
    users = expand_users(matrix)
    identities = expand_identities(matrix)
    sql = identity_sql(matrix)
    return {
        "campaign_id": lib.CAMPAIGN_ID,
        "tenants": len(matrix.get("tenants", [])),
        "organizations": sum(len(t.get("organizations", [])) for t in matrix.get("tenants", [])),
        "users": len(users),
        "api_keys": len(identities),
        "mock_providers": len(lib.MOCK_PORTS),
        "credentials": len(lib.MOCK_PORTS),
        "model_offers": len(lib.MOCK_PORTS) * len(lib.ALL_MODEL_IDS),
        "identity_sql_sha256": hashlib.sha256(sql.encode("utf-8")).hexdigest(),
        "identity_sql_lines": len(sql.splitlines()),
        "plan_only": True,
    }


def http_json(method: str, url: str, token: str, body: dict[str, Any] | None = None) -> tuple[int, Any]:
    data = json.dumps(body).encode("utf-8") if body is not None else None
    req = urllib.request.Request(url, data=data, method=method)
    req.add_header("Authorization", f"Bearer {token}")
    if data is not None:
        req.add_header("Content-Type", "application/json")
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            raw = resp.read().decode("utf-8")
            try:
                return resp.status, json.loads(raw) if raw else None
            except json.JSONDecodeError:
                return resp.status, {"raw": raw[:200]}
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode("utf-8", errors="replace")
        try:
            return exc.code, json.loads(raw) if raw else None
        except json.JSONDecodeError:
            return exc.code, {"raw": raw[:200]}


def recover_existing_key(
    base: str,
    token: str,
    item: dict[str, str],
    http: Callable[..., tuple[int, Any]] = http_json,
) -> str:
    """Recover the raw key for an already-existing active key (409 on create).

    The isolated DB volume persists across env-down/up while the local keys
    file is removed by env-down; on the next seed the alias already exists, so
    the listed metadata is matched and the admin reveal endpoint returns the
    plaintext (kept only in memory / 0600 keys file, never printed).
    """
    query = urllib.parse.urlencode({"tenant": item["tenant"], "owner": item["user"]})
    status, listed = http("GET", f"{base}/api/keys?{query}", token)
    if status != 200 or not isinstance(listed, list):
        raise RuntimeError(f"list keys for recovery failed status={status}")
    matched = [
        k for k in listed
        if isinstance(k, dict)
        and str(k.get("key_alias") or "") == item["alias"]
        and str(k.get("tenant_id") or "") == item["tenant"]
        and str(k.get("status") or "active") != "revoked"
    ]
    if not matched:
        # Fallback without owner filter in case the key was created without owner.
        status, listed = http("GET", f"{base}/api/keys?{urllib.parse.urlencode({'tenant': item['tenant']})}", token)
        if status == 200 and isinstance(listed, list):
            matched = [
                k for k in listed
                if isinstance(k, dict)
                and str(k.get("key_alias") or "") == item["alias"]
                and str(k.get("tenant_id") or "") == item["tenant"]
                and str(k.get("status") or "active") != "revoked"
            ]
    if not matched:
        raise RuntimeError(f"existing key {item['alias']} not found in key list")
    key_id = int(matched[0]["id"])
    status, revealed = http("GET", f"{base}/api/keys/{key_id}/reveal", token)
    if status != 200 or not isinstance(revealed, dict) or not revealed.get("api_key"):
        raise RuntimeError(f"reveal existing key {item['alias']} failed status={status}")
    return str(revealed["api_key"])


def admin_seed(
    gateway_url: str,
    token: str,
    matrix_path: Path,
    keys_out: Path | None,
    reuse_existing_keys: bool,
    http: Callable[..., tuple[int, Any]] = http_json,
) -> dict[str, Any]:
    base = lib.validate_gateway_url(gateway_url)
    matrix = load_identity_matrix(matrix_path)
    status, providers_body = http("GET", f"{base}/api/providers", token)
    if status != 200 or not isinstance(providers_body, list):
        raise RuntimeError(f"list providers failed status={status}")
    provider_ids = {str(p.get("code")): int(p["id"]) for p in providers_body if p.get("code")}

    provider_count = 0
    credential_count = 0
    model_offer_count = 0
    for index, port in enumerate(lib.MOCK_PORTS):
        code = f"gwload-mock-{index:02d}"
        if code not in provider_ids:
            status, body = http(
                "POST",
                f"{base}/api/providers",
                token,
                {
                    "code": code,
                    "display_name": f"Gwload Mock {port}",
                    "base_url": f"http://gw-loadtest-egress-proxy:{port}",
                    "protocol": "openai-completions",
                },
            )
            if status in (200, 201) and isinstance(body, dict) and body.get("id"):
                provider_ids[code] = int(body["id"])
            else:
                raise RuntimeError(f"create provider {code} failed status={status}")
        provider_id = provider_ids[code]
        provider_count += 1

        label = f"gwload-cred-{port}"
        status, creds = http("GET", f"{base}/api/providers/{provider_id}/credentials", token)
        if status != 200 or not isinstance(creds, list):
            raise RuntimeError(f"list credentials failed status={status}")
        existing = {str(c.get("label")): int(c["id"]) for c in creds if c.get("label") and c.get("id")}
        if label in existing:
            credential_id = existing[label]
        else:
            status, body = http(
                "POST",
                f"{base}/api/providers/{provider_id}/credentials",
                token,
                {
                    "label": label,
                    "api_key": lib.MOCK_TOKENS[port],
                    "concurrency_limit": 200,
                    "fp_slot_limit": 200,
                },
            )
            if status in (200, 201) and isinstance(body, dict) and body.get("id"):
                credential_id = int(body["id"])
            else:
                raise RuntimeError(f"create credential {label} failed status={status}")
        credential_count += 1

        # Credential-scoped model offer route.  POST /api/providers/{id}/models/
        # is NOT a create endpoint: the dispatcher routes it to the offer
        # force-recover handler with an empty offer_id and it returns 400.
        for model in lib.ALL_MODEL_IDS:
            status, _body = http(
                "POST",
                f"{base}/api/providers/{provider_id}/credentials/{credential_id}/models",
                token,
                {
                    "raw_model_name": model,
                    "outbound_model_name": model,
                    "available": True,
                },
            )
            if status in (200, 201, 409):
                model_offer_count += 1
            else:
                raise RuntimeError(f"create model offer {model} failed status={status}")

    identities = expand_identities(matrix)
    keys: list[dict[str, str]] = []
    reused = 0
    if keys_out and reuse_existing_keys and keys_out.exists():
        existing = json.loads(keys_out.read_text(encoding="utf-8"))
        if isinstance(existing, list) and len(existing) >= len(identities):
            keys = existing
            reused = len(existing)
    recovered = 0
    if not keys:
        for item in identities:
            status, body = http(
                "POST",
                f"{base}/api/keys",
                token,
                {
                    "tenant_id": item["tenant"],
                    "owner_user": item["user"],
                    "key_alias": item["alias"],
                    "remark": "gwload campaign key",
                },
            )
            if status in (200, 201) and isinstance(body, dict) and body.get("api_key"):
                raw_key = str(body["api_key"])
            elif status == 409:
                raw_key = recover_existing_key(base, token, item, http)
                recovered += 1
            else:
                raise RuntimeError(f"create key {item['alias']} failed status={status}")
            keys.append(
                {
                    "key": raw_key,
                    "tenant": item["tenant"],
                    "org": item["org"],
                    "user": item["user"],
                    "alias": item["alias"],
                    "device_seed": item["device_seed"],
                }
            )
    lib.validate_identities(keys)
    if keys_out:
        keys_out.parent.mkdir(parents=True, exist_ok=True)
        fd = os.open(str(keys_out), os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        try:
            os.write(fd, json.dumps(keys, ensure_ascii=False).encode("utf-8"))
        finally:
            os.close(fd)
    return {
        "status": "seeded",
        "providers": provider_count,
        "credentials": credential_count,
        "model_offers": model_offer_count,
        "api_keys": len(keys),
        "keys_reused": reused,
        "keys_recovered": recovered,
        "keys_file": str(keys_out) if keys_out else "",
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Campaign seed helper")
    sub = parser.add_subparsers(dest="command", required=True)
    plan_parser = sub.add_parser("plan")
    plan_parser.add_argument("--identity-matrix", default=str(IDENTITY_MATRIX))
    sql_parser = sub.add_parser("render-sql")
    sql_parser.add_argument("--identity-matrix", default=str(IDENTITY_MATRIX))
    admin_parser = sub.add_parser("admin-seed")
    admin_parser.add_argument("--gateway-url", default=lib.GATEWAY_URL)
    admin_parser.add_argument("--identity-matrix", default=str(IDENTITY_MATRIX))
    admin_parser.add_argument("--keys-out", default="")
    admin_parser.add_argument("--reuse-existing-keys", action="store_true")
    args = parser.parse_args(argv)
    try:
        if args.command == "plan":
            print(json.dumps(plan(Path(args.identity_matrix)), ensure_ascii=False, indent=2))
            return 0
        if args.command == "render-sql":
            print(identity_sql(load_identity_matrix(Path(args.identity_matrix))), end="")
            return 0
        if args.command == "admin-seed":
            lib.require_env_approval()
            payload = json.loads(sys.stdin.read() or "{}")
            token = str(payload.get("admin_token", "")).strip()
            if not token:
                raise lib.CampaignGuardError("admin_token missing on stdin")
            result = admin_seed(
                args.gateway_url,
                token,
                Path(args.identity_matrix),
                Path(args.keys_out) if args.keys_out else None,
                args.reuse_existing_keys,
            )
            print(json.dumps(result, ensure_ascii=False))
            return 0
    except lib.ApprovalRequired as exc:
        print(f"SEED_APPROVAL_REQUIRED {exc}", file=sys.stderr)
        return 3
    except lib.CampaignGuardError as exc:
        print(f"SEED_GUARD_FAIL {exc}", file=sys.stderr)
        return 2
    except Exception as exc:
        print(f"SEED_ERROR {type(exc).__name__}: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
