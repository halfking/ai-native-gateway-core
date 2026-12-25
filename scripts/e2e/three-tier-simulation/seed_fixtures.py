#!/usr/bin/env python3
"""三级钱包端到端模拟：造数（租户/组织/用户/钱包/模型费率/上游/凭据/API Key/开关）。

只允许对数据库名以 `_test` 结尾的隔离库执行（fail-closed，防误写生产库）。
"""
import hashlib
import hmac
import os
import subprocess
import sys

# 与网关启动参数约定的 HMAC 密钥（LLM_GATEWAY_SECRET_KEY）
SECRET_KEY = os.environ.get("SIM_SECRET_KEY", "sim3t-secret-key-2026")

# 模型 → (credits_per_1m_in, credits_per_1m_out)。manual 标志打开 ⇒ 不受全局折扣影响。
MODEL_RATES = {
    "sim3t-alpha": (10000, 30000),   # 1:3
    "sim3t-beta": (20000, 60000),    # 1:3
    "sim3t-gamma": (15000, 45000),   # 1:3
    "sim3t-delta": (10000, 40000),   # 1:4
}

# 与 mock_upstream.py 的 USAGE 保持一致
MOCK_USAGE = {
    "sim3t-alpha": (1000, 500),
    "sim3t-beta": (2000, 1000),
    "sim3t-gamma": (333, 777),
    "sim3t-delta": (1000, 500),
}

TENANTS = {
    "sim3t-tenant-a": {"granted": 3000, "purchased": 2000, "limit": None, "policy": "warn"},
    "sim3t-tenant-b": {"granted": 1000, "purchased": 1000, "limit": None, "policy": "warn"},
    "sim3t-tenant-c": {"granted": 60, "purchased": 940, "limit": None, "policy": "warn"},
    # Q17 borrows exactly five. The scope suite separately verifies that
    # a zero line rejects this charge before the model is called.
    "sim3t-tenant-d": {"granted": 20, "purchased": 0, "limit": 5, "policy": "warn"},
    "sim3t-tenant-e": {"granted": 1000, "purchased": 0, "limit": None, "policy": "warn"},
}

ORGS = [
    # (code, tenant, is_default, wallet_balance|None)
    ("sim3t-org-a-main", "sim3t-tenant-a", True, 3000),
    ("sim3t-org-a-side", "sim3t-tenant-a", False, 1500),
    ("sim3t-org-b-main", "sim3t-tenant-b", True, 1200),
    ("sim3t-org-c-main", "sim3t-tenant-c", True, 800),
    ("sim3t-org-c-nowallet", "sim3t-tenant-c", False, None),
    ("sim3t-org-d-main", "sim3t-tenant-d", True, 100),
    ("sim3t-org-e-main", "sim3t-tenant-e", True, 800),
]

USERS = [
    # (username, tenant, org_code, wallet_balance|None)
    ("sim3t-a1", "sim3t-tenant-a", "sim3t-org-a-main", 1000),
    ("sim3t-a2", "sim3t-tenant-a", "sim3t-org-a-main", 800),
    ("sim3t-a3", "sim3t-tenant-a", "sim3t-org-a-side", 600),
    ("sim3t-b1", "sim3t-tenant-b", "sim3t-org-b-main", 500),
    ("sim3t-c1", "sim3t-tenant-c", "sim3t-org-c-main", 400),
    ("sim3t-c-nowallet", "sim3t-tenant-c", "sim3t-org-c-main", None),
    ("sim3t-c-orgmissing", "sim3t-tenant-c", "sim3t-org-c-nowallet", 300),
    ("sim3t-d1", "sim3t-tenant-d", "sim3t-org-d-main", 100),
    ("sim3t-e1", "sim3t-tenant-e", "sim3t-org-e-main", 400),
]

# 客户端模拟：key 名 → (tenant, owner_user, raw_key)
KEYS = {
    "k-a1": ("sim3t-tenant-a", "sim3t-a1", "sk-sim3t-a1-4f2a9c01"),
    "k-a2": ("sim3t-tenant-a", "sim3t-a2", "sk-sim3t-a2-7b1e3d02"),
    "k-a3": ("sim3t-tenant-a", "sim3t-a3", "sk-sim3t-a3-9c4f5e03"),
    "k-b1": ("sim3t-tenant-b", "sim3t-b1", "sk-sim3t-b1-2d6a8b04"),
    "k-c1": ("sim3t-tenant-c", "sim3t-c1", "sk-sim3t-c1-6e8b0c05"),
    "k-c-nowallet": ("sim3t-tenant-c", "sim3t-c-nowallet", "sk-sim3t-c-nowallet-1f3a9d06"),
    "k-c-orgmissing": ("sim3t-tenant-c", "sim3t-c-orgmissing", "sk-sim3t-c-orgmissing-4b7c2e07"),
    "k-c-ghost": ("sim3t-tenant-c", "sim3t-ghost", "sk-sim3t-c-ghost-8d5e6f08"),
    "k-d1": ("sim3t-tenant-d", "sim3t-d1", "sk-sim3t-d1-3e7f2a10"),
    "k-e1": ("sim3t-tenant-e", "sim3t-e1", "sk-sim3t-e1-0a9b1c09"),
}


def key_hash(raw_key: str) -> str:
    return hmac.new(SECRET_KEY.encode(), raw_key.encode(), hashlib.sha256).hexdigest()


def sql_lit(s: str) -> str:
    return "'" + s.replace("'", "''") + "'"


def build_seed_sql(mock_port: int = 18999) -> str:
    if not isinstance(mock_port, int) or not 1024 <= mock_port <= 65535:
        raise ValueError('invalid local provider port')
    parts = ["BEGIN;"]
    # 清理旧夹具（仅 sim3t- 前缀）
    parts.append("""
DELETE FROM credit_ledger_hot WHERE tenant_id LIKE 'sim3t-%';
DELETE FROM maas_credit_consumption_buckets WHERE tenant_id LIKE 'sim3t-%';
DELETE FROM billing_precheck_log WHERE tenant_id LIKE 'sim3t-%';
DELETE FROM usage_facts WHERE tenant_id LIKE 'sim3t-%';
DELETE FROM session_turns_hot WHERE tenant_id LIKE 'sim3t-%';
DELETE FROM sessions WHERE tenant_id LIKE 'sim3t-%';
DELETE FROM api_keys WHERE tenant_id LIKE 'sim3t-%';
DELETE FROM user_credit_wallets WHERE tenant_id LIKE 'sim3t-%';
DELETE FROM org_credit_wallets WHERE tenant_id LIKE 'sim3t-%';
DELETE FROM users WHERE tenant_id LIKE 'sim3t-%';
DELETE FROM organizations WHERE tenant_id LIKE 'sim3t-%';
DELETE FROM tenant_credit_wallets WHERE tenant_id LIKE 'sim3t-%';
DELETE FROM tenants WHERE code LIKE 'sim3t-%';
DELETE FROM credential_model_bindings WHERE credential_id IN (
  SELECT c.id FROM credentials c JOIN providers p ON p.id=c.provider_id WHERE p.code LIKE 'sim3t-%');
DELETE FROM credentials WHERE provider_id IN (SELECT id FROM providers WHERE code LIKE 'sim3t-%');
DELETE FROM provider_models WHERE provider_id IN (SELECT id FROM providers WHERE code LIKE 'sim3t-%');
DELETE FROM providers WHERE code LIKE 'sim3t-%';
DELETE FROM model_credit_rates WHERE canonical_id IN (
  SELECT id FROM models_canonical WHERE canonical_name LIKE 'sim3t-%');
DELETE FROM models_canonical WHERE canonical_name LIKE 'sim3t-%';
DELETE FROM settings_kv WHERE key LIKE 'billing.three_tier_%';
""")
    # 租户 + 钱包
    for code, w in TENANTS.items():
        limit = "NULL" if w["limit"] is None else str(w["limit"])
        bal = w["granted"] + w["purchased"]
        parts.append(
            f"INSERT INTO tenants (code, name, status) VALUES ({sql_lit(code)}, {sql_lit(code)}, 'active');\n"
            f"INSERT INTO tenant_credit_wallets (tenant_id, balance_credits, granted_balance, purchased_balance, "
            f"credit_limit_credits, credit_policy) VALUES ({sql_lit(code)}, {bal}, {w['granted']}, {w['purchased']}, {limit}, {sql_lit(w['policy'])});"
        )
    # 组织 + 钱包
    for code, tenant, is_default, wallet in ORGS:
        parts.append(
            f"INSERT INTO organizations (tenant_id, code, name, is_default, enabled) "
            f"VALUES ({sql_lit(tenant)}, {sql_lit(code)}, {sql_lit(code)}, {'true' if is_default else 'false'}, true);"
        )
        if wallet is not None:
            parts.append(
                f"INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_policy) "
                f"SELECT id, tenant_id, {wallet}, 'warn' FROM organizations WHERE code={sql_lit(code)};"
            )
    # 用户 + 钱包
    for username, tenant, org_code, wallet in USERS:
        parts.append(
            f"INSERT INTO users (tenant_id, username, org_id, password_hash, role, enabled) "
            f"SELECT {sql_lit(tenant)}, {sql_lit(username)}, id, 'x', 'tenant_admin', true "
            f"FROM organizations WHERE code={sql_lit(org_code)};"
        )
        if wallet is not None:
            parts.append(
                f"INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, credit_policy) "
                f"SELECT id, tenant_id, {wallet}, 'warn' FROM users WHERE username={sql_lit(username)};"
            )
    # 模型 + 人工费率
    for name, (rin, rout) in MODEL_RATES.items():
        parts.append(
            f"INSERT INTO models_canonical (canonical_name, display_name, modality, status) "
            f"VALUES ({sql_lit(name)}, {sql_lit(name)}, 'text', 'active');\n"
            f"INSERT INTO model_credit_rates (canonical_id, credits_per_1m_in, credits_per_1m_out, "
            f"credits_per_1m_cache_in, credits_per_1m_cache_out, manual_in, manual_out) "
            f"SELECT id, {rin}, {rout}, {rin}, {rout}, true, true FROM models_canonical WHERE canonical_name={sql_lit(name)};"
        )
    # 供应商 + 凭据 + 模型绑定
    parts.append(f"""
INSERT INTO providers (code, display_name, kind, category, protocol, base_url, enabled, manual_disabled)
VALUES ('sim3t-mock', 'Sim3T Mock Upstream', 'cloud', 'official', 'openai-completions',
        'http://127.0.0.1:{mock_port}/v1', true, false);
INSERT INTO credentials (provider_id, label, secret_ciphertext, status, health_status,
                         lifecycle_status, availability_state, quota_state, fp_slot_limit, concurrency_limit)
SELECT id, 'sim3t-mock-key', 'local-no-key'::bytea, 'active', 'healthy',
       'active', 'ready', 'ok', 20, 20
FROM providers WHERE code='sim3t-mock';
INSERT INTO provider_models (provider_id, raw_model_name, canonical_id, standardized_name,
                             outbound_model_name, canonical_raw_name, modality, available)
SELECT p.id, mc.canonical_name, mc.id, mc.canonical_name, mc.canonical_name, mc.canonical_name, 'text', true
FROM providers p JOIN models_canonical mc ON mc.canonical_name LIKE 'sim3t-%'
WHERE p.code='sim3t-mock';
INSERT INTO credential_model_bindings (credential_id, provider_model_id, routing_tier, weight,
                                       available, billing_mode, stream_mode)
SELECT c.id, pm.id, 1, 100, true, 'per_token', 'both'
FROM credentials c JOIN provider_models pm ON pm.provider_id = c.provider_id
WHERE c.label='sim3t-mock-key';
""")
    # API Keys（application_id=9 是 seed 自带的 default 应用）
    for alias, (tenant, owner, raw) in KEYS.items():
        prefix = raw[:12]
        parts.append(
            f"INSERT INTO api_keys (application_id, tenant_id, key_hash, key_prefix, owner_user, "
            f"enabled, status, data_sensitivity) VALUES (9, {sql_lit(tenant)}, {sql_lit(key_hash(raw))}, "
            f"{sql_lit(prefix)}, {sql_lit(owner)}, true, 'active', 'internal');"
        )
    # 三层开关：开启、非观测、白名单 = 五个模拟租户、组织黑名单 = E 的组织
    whitelist = ",".join(TENANTS.keys())
    parts.append(f"""
INSERT INTO settings_kv (key, value, value_type, scope, category, updated_at, updated_by) VALUES
('billing.three_tier_deduction_enabled', 'true'::jsonb, 'bool', 'platform', 'rate_limit', now(), 'sim3t'),
('billing.three_tier_observe_only', 'false'::jsonb, 'bool', 'platform', 'rate_limit', now(), 'sim3t'),
('billing.three_tier_tenant_whitelist', to_jsonb({sql_lit(whitelist)}::text), 'string', 'platform', 'rate_limit', now(), 'sim3t'),
('billing.three_tier_org_blacklist', to_jsonb((SELECT id::text FROM organizations WHERE code='sim3t-org-e-main')), 'string', 'platform', 'rate_limit', now(), 'sim3t')
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now(), updated_by = 'sim3t';
""")
    # 本地模拟管理员账号（super_admin）：供台账/钱包 PATCH 等管理面端到端调用。
    # 仅落在隔离测试库；密码哈希对应 sim3t-admin-pass（bcrypt cost 10）。
    parts.append("""
INSERT INTO organizations (tenant_id, code, name, is_default, enabled)
VALUES ('default', 'sim3t-admin-org', 'sim3t admin org', false, true)
ON CONFLICT (tenant_id, code) DO NOTHING;
INSERT INTO users (tenant_id, username, org_id, password_hash, role, enabled, must_change_password)
SELECT 'default', 'admin', o.id,
       '$2a$10$gnzhOS.ZsUDGlm6IW6kN8ubiWMx4w5g8Xm4hg.C9KBId302wes81i',
       'super_admin', true, false
FROM organizations o
WHERE o.tenant_id = 'default' AND o.code = 'sim3t-admin-org'
ON CONFLICT (username) DO UPDATE
SET password_hash = EXCLUDED.password_hash,
    role = 'super_admin',
    enabled = true,
    must_change_password = false,
    org_id = EXCLUDED.org_id;
""")
    parts.append("COMMIT;")
    return "\n".join(parts)


def psql(db_url: str, sql: str, capture=False):
    cmd = ["psql", db_url, "-v", "ON_ERROR_STOP=1", "-q", "-X", "-tA"]
    if capture:
        cmd += ["-c", sql]
    else:
        cmd += []
    p = subprocess.run(cmd, input=None if capture else sql, text=True,
                       capture_output=True)
    if p.returncode != 0:
        raise RuntimeError("psql failed: %s\n%s" % (p.stdout, p.stderr))
    return p.stdout


def seed(db_url: str):
    dbname = db_url.rsplit("/", 1)[-1].split("?")[0]
    if not dbname.endswith("_test"):
        raise SystemExit(f"refusing to seed non-test database {dbname!r} (must end with _test)")
    psql(db_url, build_seed_sql(int(os.environ.get("SIM_MOCK_PORT", "18999"))))
    print("seeded sim3t fixtures into", dbname)


if __name__ == "__main__":
    url = sys.argv[1] if len(sys.argv) > 1 else (os.environ.get("SIM_DB_URL") or os.environ.get("DATABASE_URL") or "")
    if not url:
        raise SystemExit("SIM_DB_URL is required")
    seed(url)
