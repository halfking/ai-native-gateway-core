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
import stat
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
CAMPAIGN_KEY_RPM = 600
CAMPAIGN_KEY_CONCURRENT = 100
CAMPAIGN_KEY_TPM = 0
CAMPAIGN_CREDENTIAL_CONCURRENCY = 200
CAMPAIGN_CREDENTIAL_FP_SLOTS = 200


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
            # 2026-12-25: a tenant wallet has three consumption buckets
            # (granted/purchased/balance). Product debit recomputes
            # balance_credits = granted_balance + purchased_balance from the
            # bucket columns, so resetting only balance_credits leaves stale
            # buckets from the previous run and the first charge overwrites the
            # seeded 1e9 balance (wallet_delta_reconciles then sees a mismatch
            # that is a seed artefact, not a product defect). Reset every
            # bucket column on conflict.
            "INSERT INTO tenant_credit_wallets (tenant_id, balance_credits, locked_credits, granted_balance, purchased_balance) "
            f"VALUES ({sql_quote(tcode)}, 1000000000, 0, 1000000000, 0) "
            "ON CONFLICT (tenant_id) DO UPDATE SET "
            "balance_credits = EXCLUDED.balance_credits, "
            "granted_balance = EXCLUDED.granted_balance, "
            "purchased_balance = EXCLUDED.purchased_balance, "
            "locked_credits = EXCLUDED.locked_credits;"
        )
        for org in tenant.get("organizations", []):
            ocode = str(org)
            lines.append(
                "INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, locked_credits, credit_limit_credits, credit_policy) "
                f"SELECT o.id, o.tenant_id, 1000000000, 0, NULL, 'warn' FROM organizations o "
                f"WHERE o.tenant_id = {sql_quote(tcode)} AND o.code = {sql_quote(ocode)} "
                "ON CONFLICT (org_id) DO UPDATE SET "
                "balance_credits = EXCLUDED.balance_credits, "
                "locked_credits = EXCLUDED.locked_credits;"
            )
    for user in expand_users(matrix):
        lines.append(
            "INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, locked_credits, credit_limit_credits, credit_policy) "
            "SELECT u.id, u.tenant_id, 1000000000, 0, NULL, 'warn' FROM users u "
            f"WHERE u.username = {sql_quote(user['user'])} "
            "ON CONFLICT (user_id) DO UPDATE SET "
            "balance_credits = EXCLUDED.balance_credits, "
            "locked_credits = EXCLUDED.locked_credits;"
        )
    lines.append("COMMIT;")
    return "\n".join(lines) + "\n"


def cleanup_probe_pollution_sql() -> str:
    """Remove probe state left over for non-campaign models on campaign creds.

    In-product credential auto-discovery once enrolled generic model names
    (gpt-4o, gpt-4o-mini, glm-4-flash, ...) onto gwload-mock credentials and
    the probe workers kept state/queue rows for them. The bindings are removed
    through the admin API; these rows live in runtime tables that the admin
    API does not clear. Every statement is confined to credentials labelled
    `gwload-cred-%` and rows whose model is outside the campaign prefix.
    """
    cred_scope = (
        "SELECT id FROM credentials WHERE label LIKE 'gwload-cred-%'"
    )
    prefix = lib.MODEL_PREFIX.replace("'", "''")
    return "\n".join([
        "BEGIN;",
        "DELETE FROM credential_probe_queue",
        f" WHERE credential_id IN ({cred_scope})",
        f"   AND COALESCE(raw_model, '') NOT LIKE '{prefix}%';",
        "DELETE FROM node_probe_state",
        f" WHERE credential_id IN ({cred_scope})",
        f"   AND raw_model_name NOT LIKE '{prefix}%';",
        "DELETE FROM model_probe_state",
        f" WHERE credential_id IN ({cred_scope})",
        f"   AND raw_model_name NOT LIKE '{prefix}%';",
        "COMMIT;",
    ]) + "\n"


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


def expected_provider(port: int) -> dict[str, str]:
    lib.validate_mock_port(port)
    return {
        "base_url": lib.mock_base_url(port),
        "protocol": "openai-completions",
    }


def validate_existing_provider(provider: dict[str, Any], port: int) -> None:
    expected = expected_provider(port)
    actual_base = str(provider.get("base_url") or "").rstrip("/")
    actual_protocol = str(provider.get("protocol") or "").strip().lower()
    if actual_base != expected["base_url"] or actual_protocol != expected["protocol"]:
        raise lib.CampaignGuardError(
            f"existing provider {provider.get('code', '')!r} does not match campaign endpoint"
        )
    if provider.get("enabled") is False or provider.get("manual_disabled") is True:
        raise lib.CampaignGuardError(f"existing provider {provider.get('code', '')!r} is disabled")


def validate_existing_credential(
    credential: dict[str, Any], provider_id: int, port: int,
) -> None:
    label = f"gwload-cred-{port}"
    if int(credential.get("provider_id") or 0) != provider_id:
        raise lib.CampaignGuardError(f"credential {label} belongs to another provider")
    if str(credential.get("status") or "").lower() != "active":
        raise lib.CampaignGuardError(f"existing credential {label} is not active")
    if credential.get("manual_disabled") is True:
        raise lib.CampaignGuardError(f"existing credential {label} is manually disabled")
    if str(credential.get("lifecycle_status") or "active").lower() not in ("", "active"):
        raise lib.CampaignGuardError(f"existing credential {label} is not in active lifecycle")
    if str(credential.get("availability_state") or "ready").lower() not in ("", "ready"):
        raise lib.CampaignGuardError(f"existing credential {label} is not route-ready")
    if str(credential.get("quota_state") or "ok").lower() in ("permanently_exhausted", "exhausted"):
        raise lib.CampaignGuardError(f"existing credential {label} has exhausted quota")
    concurrency = credential.get("concurrency_limit")
    fp_slots = credential.get("fp_slot_limit")
    if int(concurrency or 0) != CAMPAIGN_CREDENTIAL_CONCURRENCY or int(fp_slots or 0) != CAMPAIGN_CREDENTIAL_FP_SLOTS:
        raise lib.CampaignGuardError(f"existing credential {label} has unexpected capacity limits")


def credential_state_reset_issues(credential: dict[str, Any]) -> dict[str, Any]:
    """Stale runtime state a rerun must clear before validating the credential.

    Previous fault-injection runs (quota windows, cooldowns, probes while the
    mock pool was down) leave campaign credentials in unavailable states.
    These are runtime states, not configuration; `reset-state` clears exactly
    them for the 12 campaign-owned credentials. Provider/credential identity,
    key match and capacity limits are still validated strictly.
    """
    issues: dict[str, Any] = {}
    availability = str(credential.get("availability_state") or "ready").strip().lower()
    if availability not in ("", "ready"):
        issues["availability_state"] = availability
    lifecycle = str(credential.get("lifecycle_status") or "active").strip().lower()
    if lifecycle not in ("", "active"):
        issues["lifecycle_status"] = lifecycle
    quota = str(credential.get("quota_state") or "ok").strip().lower()
    if quota not in ("", "ok"):
        issues["quota_state"] = quota
    if credential.get("manual_disabled") is True:
        issues["manual_disabled"] = True
    return issues


def reset_campaign_credential_state(
    base: str,
    token: str,
    credential: dict[str, Any],
    port: int,
    http: Callable[..., tuple[int, Any]] = http_json,
) -> dict[str, Any] | None:
    """Clear stale runtime state on a campaign credential via reset-state."""
    issues = credential_state_reset_issues(credential)
    if not issues:
        return None
    label = f"gwload-cred-{port}"
    credential_id = int(credential.get("id") or 0)
    if credential_id <= 0:
        raise lib.CampaignGuardError(f"credential {label} has no id for state reset")
    status, body = http(
        "POST",
        f"{base}/api/routing/credentials/{credential_id}/reset-state",
        token,
        {
            "reason": "gwload seed reset stale runtime state: "
                      + json.dumps(issues, sort_keys=True, ensure_ascii=False),
        },
    )
    if status != 200 or not isinstance(body, dict):
        raise RuntimeError(f"reset-state for {label} failed status={status}")
    details = body.get("details") if isinstance(body.get("details"), dict) else {}
    if details.get("db_committed") is False:
        raise RuntimeError(f"reset-state for {label} not committed")
    return {"label": label, "issues": issues, "endpoint": "reset-state"}


def ensure_key_limits(
    base: str,
    token: str,
    key_id: int,
    http: Callable[..., tuple[int, Any]] = http_json,
    expected_tenant: str = "",
    expected_alias: str = "",
) -> dict[str, Any]:
    """Verify and, when needed, normalize limits on a campaign-owned key."""
    status, detail = http("GET", f"{base}/api/keys/detail/{key_id}", token)
    if status != 200 or not isinstance(detail, dict):
        raise RuntimeError(f"load key {key_id} detail failed status={status}")
    tenant_id = str(detail.get("tenant_id") or "")
    if not tenant_id.startswith("gwload-") or (expected_tenant and tenant_id != expected_tenant):
        raise lib.CampaignGuardError(f"key {key_id} is outside the campaign tenant namespace")
    if expected_alias and str(detail.get("key_alias") or "") != expected_alias:
        raise lib.CampaignGuardError(f"key {key_id} alias does not match the campaign identity")
    if str(detail.get("status") or "active") in ("revoked", "disabled") or detail.get("enabled") is False:
        raise lib.CampaignGuardError(f"key {key_id} is disabled or revoked")
    desired = {
        "rate_limit_rpm": CAMPAIGN_KEY_RPM,
        "rate_limit_concurrent": CAMPAIGN_KEY_CONCURRENT,
        "rate_limit_tpm": CAMPAIGN_KEY_TPM,
    }
    current = {name: detail.get(name) for name in desired}
    if current != desired:
        status, body = http("PATCH", f"{base}/api/keys/{key_id}/limits", token, desired)
        if status != 200:
            raise RuntimeError(f"normalize key {key_id} limits failed status={status}")
        detail.update(desired)
    return detail


def recover_existing_key(
    base: str,
    token: str,
    item: dict[str, str],
    http: Callable[..., tuple[int, Any]] = http_json,
) -> tuple[str, int]:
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
        and str(k.get("owner_user") or "") == item["user"]
        and str(k.get("status") or "active") != "revoked"
    ]
    if not matched:
        raise RuntimeError(f"existing key {item['alias']} not found in key list")
    key_id = int(matched[0]["id"])
    matched_item = matched[0]
    if matched_item.get("enabled") is False or str(matched_item.get("status") or "active") in ("revoked", "disabled"):
        raise lib.CampaignGuardError(f"existing key {item['alias']} is disabled or revoked")
    ensure_key_limits(base, token, key_id, http, item["tenant"], item["alias"])
    status, revealed = http("GET", f"{base}/api/keys/{key_id}/reveal", token)
    if status != 200 or not isinstance(revealed, dict) or not revealed.get("api_key"):
        raise RuntimeError(f"reveal existing key {item['alias']} failed status={status}")
    return str(revealed["api_key"]), key_id


def _read_reusable_keys(path: Path, identities: list[dict[str, str]]) -> list[dict[str, Any]]:
    if not path.exists():
        return []
    if path.is_symlink() or not path.is_file():
        raise lib.CampaignGuardError(f"keys file must be a regular non-symlink file: {path}")
    mode = stat.S_IMODE(path.stat().st_mode)
    if mode & 0o077:
        raise lib.CampaignGuardError(f"keys file permissions too broad: {oct(mode)} (want 0600)")
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        raise lib.CampaignGuardError(f"keys file invalid: {exc}") from exc
    if not isinstance(data, list) or len(data) != len(identities):
        return []
    by_alias = {str(item.get("alias") or ""): item for item in data if isinstance(item, dict)}
    if len(by_alias) != len(identities):
        return []
    for expected in identities:
        item = by_alias.get(expected["alias"])
        if not item or any(str(item.get(field) or "") != expected[field] for field in ("tenant", "org", "user", "alias")):
            return []
        if not str(item.get("key") or "").strip() or int(item.get("api_key_id") or 0) <= 0:
            return []
    return [by_alias[item["alias"]] for item in identities]


def _write_keys_file(path: Path, keys: list[dict[str, Any]]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    if path.is_symlink() or (path.exists() and not path.is_file()):
        raise lib.CampaignGuardError(f"keys file must be a regular non-symlink file: {path}")
    if path.exists() and stat.S_IMODE(path.stat().st_mode) & 0o077:
        raise lib.CampaignGuardError(f"keys file permissions too broad: {oct(stat.S_IMODE(path.stat().st_mode))} (want 0600)")
    flags = os.O_WRONLY | os.O_CREAT | os.O_TRUNC
    if hasattr(os, "O_NOFOLLOW"):
        flags |= os.O_NOFOLLOW
    try:
        fd = os.open(str(path), flags, 0o600)
    except OSError as exc:
        raise lib.CampaignGuardError(f"cannot securely open keys file: {exc}") from exc
    try:
        os.fchmod(fd, 0o600)
        os.write(fd, json.dumps(keys, ensure_ascii=False).encode("utf-8"))
    finally:
        os.close(fd)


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
    provider_rows = {
        str(p.get("code")): p for p in providers_body
        if isinstance(p, dict) and p.get("code") and p.get("id")
    }

    provider_count = 0
    credential_count = 0
    credential_state_resets: list[dict[str, Any]] = []
    model_offer_count = 0
    credential_models_cleared = 0
    extra_models_removed = 0
    for index, port in enumerate(lib.MOCK_PORTS):
        code = f"gwload-mock-{index:02d}"
        if code not in provider_rows:
            expected = expected_provider(port)
            status, body = http(
                "POST",
                f"{base}/api/providers",
                token,
                {
                    "code": code,
                    "display_name": f"Gwload Mock {port}",
                    "base_url": expected["base_url"],
                    "protocol": expected["protocol"],
                },
            )
            if status in (200, 201) and isinstance(body, dict) and body.get("id"):
                provider_rows[code] = {
                    "id": int(body["id"]),
                    "code": code,
                    "base_url": expected_provider(port)["base_url"],
                    "protocol": expected_provider(port)["protocol"],
                    "enabled": True,
                    "manual_disabled": False,
                }
            else:
                raise RuntimeError(f"create provider {code} failed status={status}")
        validate_existing_provider(provider_rows[code], port)
        provider_id = int(provider_rows[code]["id"])
        provider_count += 1

        label = f"gwload-cred-{port}"
        status, creds = http("GET", f"{base}/api/providers/{provider_id}/credentials", token)
        if status != 200 or not isinstance(creds, list):
            raise RuntimeError(f"list credentials failed status={status}")
        existing_rows = {
            str(c.get("label")): c for c in creds
            if isinstance(c, dict) and c.get("label") and c.get("id")
        }
        if label in existing_rows:
            credential_row = existing_rows[label]
            reset_info = reset_campaign_credential_state(base, token, credential_row, port, http=http)
            if reset_info is not None:
                credential_state_resets.append(reset_info)
                status, refreshed = http(
                    "GET", f"{base}/api/providers/{provider_id}/credentials", token
                )
                if status != 200 or not isinstance(refreshed, list):
                    raise RuntimeError(f"list credentials after reset failed status={status}")
                refreshed_rows = {
                    str(c.get("label")): c for c in refreshed
                    if isinstance(c, dict) and c.get("label") and c.get("id")
                }
                if label not in refreshed_rows:
                    raise RuntimeError(f"credential {label} missing after state reset")
                credential_row = refreshed_rows[label]
            validate_existing_credential(credential_row, provider_id, port)
            credential_id = int(credential_row["id"])
            status, revealed = http(
                "POST", f"{base}/api/providers/{provider_id}/credentials/{credential_id}/reveal", token
            )
            if status != 200 or not isinstance(revealed, dict) or revealed.get("api_key") != lib.MOCK_TOKENS[port]:
                raise lib.CampaignGuardError(f"existing credential {label} key does not match campaign mock")
        else:
            status, body = http(
                "POST",
                f"{base}/api/providers/{provider_id}/credentials",
                token,
                {
                    "label": label,
                    "api_key": lib.MOCK_TOKENS[port],
                    "concurrency_limit": CAMPAIGN_CREDENTIAL_CONCURRENCY,
                    "fp_slot_limit": CAMPAIGN_CREDENTIAL_FP_SLOTS,
                },
            )
            if status in (200, 201) and isinstance(body, dict) and body.get("id"):
                credential_id = int(body["id"])
            else:
                raise RuntimeError(f"create credential {label} failed status={status}")
        credential_count += 1

        # Campaign credentials must advertise ONLY the six campaign models.
        # Credential health checks run auto-discovery against the mock
        # /v1/models endpoint and enroll every advertised id as a model offer;
        # historical mock builds returned generic production names (gpt-4o,
        # glm-4, ...), which pulled shared-pool traffic onto the campaign
        # mocks. Clear any non-campaign bindings before (re)creating the six
        # offers so a rerun also heals pre-existing pollution.
        models_url = f"{base}/api/providers/{provider_id}/credentials/{credential_id}/models"
        status, existing_models = http("GET", models_url, token)
        if status != 200 or not isinstance(existing_models, list):
            raise RuntimeError(f"list credential models failed status={status}")
        allowed_models = set(lib.ALL_MODEL_IDS)
        present_models = {
            str(item.get("raw_model_name") or "")
            for item in existing_models
            if isinstance(item, dict)
        }
        extras = sorted(
            name for name in present_models
            if name and name not in allowed_models
        )
        if extras:
            status, cleared = http("DELETE", models_url + "?include_protected=1", token)
            if status != 200 or not isinstance(cleared, dict):
                raise RuntimeError(f"clear credential models failed status={status}")
            credential_models_cleared += 1
            extra_models_removed += len(extras)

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
    keys: list[dict[str, Any]] = []
    reused = 0
    if keys_out and reuse_existing_keys:
        existing = _read_reusable_keys(keys_out, identities)
        if existing:
            for item in existing:
                key_id = int(item["api_key_id"])
                detail = ensure_key_limits(base, token, key_id, http, item["tenant"], item["alias"])
                if str(detail.get("key_alias") or "") != item["alias"] or str(detail.get("tenant_id") or "") != item["tenant"]:
                    raise lib.CampaignGuardError(f"reused key {item['alias']} metadata mismatch")
                status, revealed = http("GET", f"{base}/api/keys/{key_id}/reveal", token)
                if status != 200 or not isinstance(revealed, dict) or str(revealed.get("api_key") or "") != item["key"]:
                    raise lib.CampaignGuardError(f"reused key {item['alias']} secret mismatch")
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
                    "rate_limit_rpm": CAMPAIGN_KEY_RPM,
                },
            )
            key_id = 0
            if status in (200, 201) and isinstance(body, dict) and body.get("api_key") and body.get("id"):
                raw_key = str(body["api_key"])
                key_id = int(body["id"])
            elif status == 409:
                raw_key, key_id = recover_existing_key(base, token, item, http)
                recovered += 1
            else:
                raise RuntimeError(f"create key {item['alias']} failed status={status}")
            keys.append(
                {
                    "key": raw_key,
                    "api_key_id": key_id,
                    "tenant": item["tenant"],
                    "org": item["org"],
                    "user": item["user"],
                    "alias": item["alias"],
                    "device_seed": item["device_seed"],
                }
            )
            ensure_key_limits(base, token, key_id, http, item["tenant"], item["alias"])
    lib.validate_identities(keys)
    if keys_out:
        _write_keys_file(keys_out, keys)
    return {
        "status": "seeded",
        "providers": provider_count,
        "credentials": credential_count,
        "credential_state_resets": len(credential_state_resets),
        "credential_state_reset_details": credential_state_resets,
        "model_offers": model_offer_count,
        "credential_models_cleared": credential_models_cleared,
        "extra_models_removed": extra_models_removed,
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
