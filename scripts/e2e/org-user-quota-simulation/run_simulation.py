#!/usr/bin/env python3
"""权限层级（租户管理员 > 组织管理员 > 普通用户）＋ 组织成员/用户组织归属 ＋
三级（租户/组织/用户）额度与用量 端到端模拟验证（2026-12-23）。

隔离测试库（*_test）＋ 本地网关（run.sh 启动）＋ mock 上游；零生产写。
断言覆盖：
  P1 权限矩阵（tenant_admin / org_admin / user 的读与写边界）
  P2 组织 CRUD（tenant_admin 本租户；org_admin 只读本组织；默认组织不可删）
  P3 组织成员生命周期（添加/设为组织管理员/降级/移出回默认组织/负控）
  P4 用户 CRUD + 所属组织归属（建号选组织、更新组织、详情含 org/wallet）
  P5 一次性额度（钱包：租户/组织/用户三级 PATCH，权限边界）
  P6 周期性额度 CRUD + 数据面预检（warn 放行 / block 402 / enabled=false / 删除恢复）
  P7 用量统计（usage-stats 三级 scope + 权限收窄 + 与 SQL 对账）
  P8 周期额度用量与 SQL 对账 + 组织成员钱包字段形状
"""
import hashlib
import hmac
import json
import os
import secrets
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from datetime import datetime, timezone

DB_URL = os.environ.get("SIM_DB_URL", "postgres://xutaohuang@127.0.0.1:5432/llmgw_tier3_sim_test?sslmode=disable")
GATEWAY = os.environ.get("SIM_GATEWAY_URL", "http://127.0.0.1:18784")
RESULT_JSON = os.environ.get("SIM_RESULT_JSON", "/tmp/result-org-user-quota.json")
SECRET_KEY = os.environ.get("SIM_SECRET_KEY", "sim3t-secret-key-2026")
PASSWORD = "sim3t-admin-pass"
# bcrypt cost 10 hash of PASSWORD（与 three-tier-simulation/seed_fixtures.py 同一哈希）
PASSWORD_HASH = "$2a$10$gnzhOS.ZsUDGlm6IW6kN8ubiWMx4w5g8Xm4hg.C9KBId302wes81i"
NEW_USER_PASSWORD = "SimAcc!2026"
# setup_fixtures re-creates DB rows after the gateway has loaded its snapshot.
# Distinct secrets prevent a previous run's cached key ID from being reused.
RAW_U2_KEY = "sk-simacc-u2-" + secrets.token_hex(12)
RAW_U1_KEY = "sk-simacc-u1-" + secrets.token_hex(12)

TENANT_A = "sim3t-tenant-a"
TENANT_B = "sim3t-tenant-b"
ORG_MAIN = "sim3t-org-a-main"
ORG_SIDE = "sim3t-org-a-side"
ORG_B = "sim3t-org-b-main"

PASS = 0
FAIL = 0
FAILURES = []
SECTIONS = {}


def section(name):
    SECTIONS.setdefault(name, {"pass": 0, "fail": 0})
    return name


def check(sec, name, cond, detail=""):
    global PASS, FAIL
    s = SECTIONS.setdefault(sec, {"pass": 0, "fail": 0})
    if cond:
        PASS += 1
        s["pass"] += 1
        print(f"  PASS [{sec}] {name}")
    else:
        FAIL += 1
        s["fail"] += 1
        FAILURES.append(f"[{sec}] {name}: {detail}")
        print(f"  FAIL [{sec}] {name} :: {detail}")


def sql(q, capture=True):
    cmd = ["psql", DB_URL, "-v", "ON_ERROR_STOP=1", "-q", "-X"]
    if capture:
        cmd.append("-tA")
    cmd += ["-c", q]
    p = subprocess.run(cmd, text=True, capture_output=True)
    if p.returncode != 0:
        raise RuntimeError(f"psql failed: {p.stderr}\nSQL: {q[:500]}")
    return p.stdout.strip()


def sql_int(q, default=-1):
    try:
        out = sql(q)
        return int(out.splitlines()[0]) if out else default
    except Exception:
        return default


def key_hash(raw):
    return hmac.new(SECRET_KEY.encode(), raw.encode(), hashlib.sha256).hexdigest()


def api(method, path, token=None, body=None, headers=None):
    url = GATEWAY + path
    data = None
    hdrs = {"Accept": "application/json"}
    if body is not None:
        data = json.dumps(body).encode()
        hdrs["Content-Type"] = "application/json"
    if token:
        hdrs["Authorization"] = "Bearer " + token
    if headers:
        hdrs.update(headers)
    req = urllib.request.Request(url, data=data, headers=hdrs, method=method)
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            raw = resp.read().decode("utf-8", "replace")
            try:
                parsed = json.loads(raw)
            except Exception:
                parsed = raw
            return resp.status, parsed
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", "replace")
        try:
            parsed = json.loads(raw)
        except Exception:
            parsed = raw
        return e.code, parsed


def err_code(body):
    if isinstance(body, dict):
        err = body.get("error")
        if isinstance(err, dict):
            return err.get("code")
    return None


def err_policy(body):
    if isinstance(body, dict):
        err = body.get("error")
        if isinstance(err, dict):
            details = err.get("details")
            if isinstance(details, dict):
                return details.get("policy")
    return None


def login(username, password=PASSWORD):
    st, body = api("POST", "/api/auth/token", body={"username": username, "password": password})
    if st != 200 or not isinstance(body, dict) or not body.get("access_token"):
        raise RuntimeError(f"login {username} failed: {st} {body}")
    return body["access_token"], body


def chat(raw_key, model="sim3t-alpha"):
    body = {"model": model, "messages": [{"role": "user", "content": "hi"}]}
    return api("POST", "/v1/chat/completions", token=raw_key, body=body)


def setup_fixtures():
    """在 seed_fixtures.py（sim3t-* 基础夹具）之后追加本轮账号与 API Key。"""
    # 清掉隔离库里上一轮的周期额度策略与 simacc-* 账号/key（仅测试库）。
    sql("DELETE FROM period_quota_policies;")
    sql("DELETE FROM api_keys WHERE owner_user LIKE 'simacc-%' OR key_prefix LIKE 'sk-simacc%';")
    sql("DELETE FROM users WHERE username LIKE 'simacc-%';")

    users = [
        ("simacc-tadmin", TENANT_A, ORG_MAIN, "tenant_admin"),
        ("simacc-badmin", TENANT_B, ORG_B, "tenant_admin"),
        ("simacc-oadmin", TENANT_A, ORG_SIDE, "org_admin"),
        ("simacc-user1", TENANT_A, ORG_MAIN, "user"),
        ("simacc-user2", TENANT_A, ORG_SIDE, "user"),
        ("simacc-plain", TENANT_A, ORG_MAIN, "user"),
    ]
    for username, tenant, org_code, role in users:
        sql(f"""
        INSERT INTO users (tenant_id, username, org_id, password_hash, role, roles, enabled, must_change_password)
        SELECT {sql_lit(tenant)}, {sql_lit(username)}, o.id, {sql_lit(PASSWORD_HASH)},
               {sql_lit(role)}, ARRAY[{sql_lit(role)}], true, false
        FROM organizations o WHERE o.code = {sql_lit(org_code)};
        """)
    for raw, owner in ((RAW_U1_KEY, "simacc-user1"), (RAW_U2_KEY, "simacc-user2")):
        sql(f"""
        INSERT INTO api_keys (application_id, tenant_id, key_hash, key_prefix, owner_user,
                              enabled, status, data_sensitivity)
        VALUES (9, {sql_lit(TENANT_A)}, {sql_lit(key_hash(raw))}, {sql_lit(raw[:12])},
                {sql_lit(owner)}, true, 'active', 'internal');
        """)


def sql_lit(s):
    return "'" + s.replace("'", "''") + "'"


def ids():
    d = {}
    d["a_main_id"] = sql_int(f"SELECT id FROM organizations WHERE code='{ORG_MAIN}'")
    d["a_side_id"] = sql_int(f"SELECT id FROM organizations WHERE code='{ORG_SIDE}'")
    d["b_main_id"] = sql_int(f"SELECT id FROM organizations WHERE code='{ORG_B}'")
    for u in ("simacc-tadmin", "simacc-oadmin", "simacc-user1", "simacc-user2", "simacc-plain", "simacc-badmin", "sim3t-a1"):
        d[u] = sql_int(f"SELECT id FROM users WHERE username='{u}'")
    return d


def main():
    setup_fixtures()
    ID = ids()
    for k in ("a_main_id", "a_side_id", "b_main_id", "simacc-tadmin", "simacc-oadmin", "simacc-user1", "simacc-user2", "simacc-plain", "simacc-badmin", "sim3t-a1"):
        assert ID[k] > 0, f"fixture id missing: {k}={ID[k]}"

    tok_admin, _ = login("admin", PASSWORD)
    tok_tadmin, _ = login("simacc-tadmin")
    tok_oadmin, _ = login("simacc-oadmin")
    tok_plain, _ = login("simacc-plain")
    tok_user1, _ = login("simacc-user1")
    tok_badmin, _ = login("simacc-badmin")

    # ── P1 权限矩阵 ────────────────────────────────────────────────────
    S = "P1-permissions"
    section(S)
    st, b = api("GET", f"/api/admin/tenants/{TENANT_A}", tok_tadmin)
    check(S, "tenant_admin GET own tenant -> 200", st == 200 and isinstance(b, dict) and b.get("code") == TENANT_A, f"{st} {b}")
    st, _ = api("GET", f"/api/admin/tenants/{TENANT_B}", tok_tadmin)
    check(S, "tenant_admin GET other tenant -> 403", st == 403, str(st))
    st, _ = api("GET", "/api/admin/tenants", tok_tadmin)
    check(S, "tenant_admin list tenants -> 403", st == 403, str(st))
    st, _ = api("PATCH", f"/api/admin/tenants/{TENANT_A}", tok_tadmin, {"name": "x"})
    check(S, "tenant_admin PATCH own tenant -> 403", st == 403, str(st))
    st, _ = api("GET", f"/api/admin/tenants/{TENANT_A}/users", tok_tadmin)
    check(S, "tenant_admin GET own tenant/users -> 403", st == 403, str(st))
    st, b = api("GET", f"/api/admin/tenants/{TENANT_A}/wallet", tok_tadmin)
    check(S, "tenant_admin GET own tenant wallet -> 200", st == 200 and isinstance(b, dict), f"{st} {b}")
    st, _ = api("GET", f"/api/admin/tenants/{TENANT_A}/period-quotas", tok_tadmin)
    check(S, "tenant_admin GET own tenant period-quotas -> 200", st == 200, str(st))

    st, b = api("GET", "/api/admin/orgs", tok_tadmin)
    check(S, "tenant_admin GET orgs -> 200 且仅本租户", st == 200 and isinstance(b, list) and len(b) > 0 and all(o.get("tenant_id") == TENANT_A for o in b), f"{st} {str(b)[:200]}")
    st, b = api("GET", f"/api/admin/orgs/{ID['a_side_id']}", tok_tadmin)
    check(S, "tenant_admin GET own org detail -> 200", st == 200 and isinstance(b, dict) and "org" in b and "members" in b, f"{st} {str(b)[:120]}")
    st, _ = api("GET", f"/api/admin/orgs/{ID['b_main_id']}", tok_tadmin)
    check(S, "tenant_admin GET other-tenant org -> 403", st == 403, str(st))

    st, b = api("GET", f"/api/admin/orgs/{ID['a_side_id']}", tok_oadmin)
    check(S, "org_admin GET own org detail -> 200", st == 200 and b.get("org", {}).get("id") == ID["a_side_id"], f"{st} {str(b)[:120]}")
    st, _ = api("GET", f"/api/admin/orgs/{ID['a_main_id']}", tok_oadmin)
    check(S, "org_admin GET other org detail -> 403", st == 403, str(st))
    st, b = api("GET", "/api/admin/orgs", tok_oadmin)
    check(S, "org_admin GET orgs -> 仅本组织 1 条", st == 200 and isinstance(b, list) and len(b) == 1 and b[0].get("id") == ID["a_side_id"], f"{st} {str(b)[:200]}")
    st, _ = api("PATCH", f"/api/admin/orgs/{ID['a_side_id']}", tok_oadmin, {"name": "x"})
    check(S, "org_admin PATCH own org -> 403", st == 403, str(st))
    st, _ = api("POST", "/api/admin/orgs", tok_oadmin, {"tenant_id": TENANT_A, "code": "simacc-x", "name": "x"})
    check(S, "org_admin POST create org -> 403", st == 403, str(st))
    st, b = api("GET", "/api/users", tok_oadmin)
    ok = st == 200 and isinstance(b, list) and len(b) > 0 and all((u.get("org") or {}).get("id") == ID["a_side_id"] for u in b)
    check(S, "org_admin GET users -> 仅本组织成员", ok, f"{st} {str(b)[:200]}")

    for meth, path, body in (
        ("GET", "/api/users", None),
        ("GET", "/api/admin/orgs", None),
        ("GET", f"/api/admin/tenants/{TENANT_A}", None),
        ("GET", f"/api/admin/orgs/{ID['a_side_id']}/period-quotas", None),
        ("GET", f"/api/admin/billing/usage-stats?scope=tenant&tenant_id={TENANT_A}", None),
    ):
        st, _ = api(meth, path, tok_plain, body)
        check(S, f"user 角色 {meth} {path} -> 403", st == 403, str(st))

    # ── P2 组织 CRUD ───────────────────────────────────────────────────
    S = "P2-org-crud"
    section(S)
    st, b = api("POST", "/api/admin/orgs", tok_tadmin, {"tenant_id": TENANT_A, "code": "simacc-new-org", "name": "SimAcc New", "description": "d1"})
    new_org_id = b.get("id") if isinstance(b, dict) else None
    check(S, "tenant_admin create org in own tenant -> 201", st == 201 and isinstance(new_org_id, int) and b.get("wallet") is not None, f"{st} {b}")
    st, _ = api("POST", "/api/admin/orgs", tok_tadmin, {"tenant_id": TENANT_B, "code": "simacc-x2", "name": "x"})
    check(S, "tenant_admin create org in other tenant -> 403", st == 403, str(st))
    st, b = api("PATCH", f"/api/admin/orgs/{new_org_id}", tok_tadmin, {"name": "SimAcc Renamed", "description": "d2", "enabled": False})
    org = b.get("org", {}) if isinstance(b, dict) else {}
    check(S, "tenant_admin PATCH org (改名/描述/停用) -> 200", st == 200 and org.get("name") == "SimAcc Renamed" and org.get("enabled") is False, f"{st} {str(b)[:200]}")
    st, b = api("GET", "/api/admin/orgs", tok_tadmin)
    check(S, "新建组织出现在 orgs 列表", st == 200 and any(o.get("id") == new_org_id for o in b), f"{st}")
    st, _ = api("DELETE", f"/api/admin/orgs/{ID['a_main_id']}", tok_tadmin)
    check(S, "删除默认组织 -> 400", st == 400, str(st))
    st, b = api("DELETE", f"/api/admin/orgs/{new_org_id}", tok_tadmin)
    check(S, "tenant_admin DELETE 新建组织 -> 200", st == 200 and isinstance(b, dict) and b.get("deleted") == new_org_id, f"{st} {b}")
    st, b = api("GET", "/api/admin/orgs", tok_tadmin)
    check(S, "已删除组织不再出现", st == 200 and not any(o.get("id") == new_org_id for o in b), f"{st}")

    # ── P3 组织成员生命周期 ─────────────────────────────────────────────
    S = "P3-org-members"
    section(S)
    u1 = ID["simacc-user1"]
    u2 = ID["simacc-user2"]
    st, b = api("POST", f"/api/admin/orgs/{ID['a_side_id']}/members", tok_tadmin, {"user_id": u1})
    check(S, "tenant_admin 添加成员到 a-side -> 200 added", st == 200 and b.get("status") == "added" and b.get("user_id") == u1, f"{st} {b}")
    org_u1 = sql_int(f"SELECT org_id FROM users WHERE id={u1}")
    check(S, "添加成员后 users.org_id = a-side", org_u1 == ID["a_side_id"], str(org_u1))
    st, b = api("GET", f"/api/users/{u1}", tok_tadmin)
    check(S, "用户详情 org.id 同步为 a-side", st == 200 and (b.get("org") or {}).get("id") == ID["a_side_id"], f"{st} {str(b)[:200]}")

    st, b = api("PATCH", f"/api/admin/orgs/{ID['a_side_id']}/members/{u1}", tok_tadmin, {"role": "org_admin"})
    check(S, "tenant_admin 设为组织管理员 -> 200", st == 200 and b.get("role") == "org_admin", f"{st} {b}")
    db_role, db_roles = sql(f"SELECT role, array_to_string(COALESCE(roles, '{{}}'), ',') FROM users WHERE id={u1}").split("|")
    check(S, "DB role=org_admin 且 roles=[org_admin]", db_role == "org_admin" and db_roles == "org_admin", f"{db_role} / {db_roles}")

    tok_u1_oa, login_body = login("simacc-user1")
    check(S, "晋升后重新登录 token 角色为 org_admin", login_body.get("user", {}).get("role") == "org_admin" and login_body.get("user", {}).get("roles") == ["org_admin"], str(login_body.get("user")))
    st, b = api("GET", f"/api/admin/orgs/{ID['a_side_id']}", tok_u1_oa)
    check(S, "新 org_admin GET 本组织 -> 200", st == 200, str(st))
    st, _ = api("PATCH", f"/api/admin/orgs/{ID['a_side_id']}", tok_u1_oa, {"name": "x"})
    check(S, "新 org_admin PATCH 本组织 -> 403（组织操作仅租户管理员）", st == 403, str(st))
    st, _ = api("POST", f"/api/admin/orgs/{ID['a_side_id']}/members", tok_u1_oa, {"user_id": ID["simacc-plain"]})
    check(S, "新 org_admin POST 成员 -> 403", st == 403, str(st))
    st, b = api("GET", "/api/users", tok_u1_oa)
    check(S, "新 org_admin GET users -> 仅本组织", st == 200 and all((u.get("org") or {}).get("id") == ID["a_side_id"] for u in b), f"{st}")
    st, b = api("GET", f"/api/users/{u2}", tok_u1_oa)
    check(S, "新 org_admin GET 本组织普通用户详情 -> 200", st == 200 and b.get("id") == u2, f"{st} {str(b)[:150]}")
    st, b = api("PUT", f"/api/users/{u2}", tok_u1_oa, {"display_name": "Renamed By OrgAdmin"})
    check(S, "新 org_admin 改本组织普通用户显示名 -> 200", st == 200 and b.get("display_name") == "Renamed By OrgAdmin", f"{st} {str(b)[:150]}")
    st, _ = api("PUT", f"/api/users/{u2}", tok_u1_oa, {"org_id": ID["a_main_id"]})
    check(S, "新 org_admin 把用户移出本组织 -> 403", st == 403, str(st))
    st, _ = api("GET", f"/api/users/{ID['sim3t-a1']}", tok_u1_oa)
    check(S, "新 org_admin GET 其他组织用户详情 -> 404（作用域查询不可见）", st in (403, 404), str(st))
    st, _ = api("DELETE", f"/api/users/{ID['sim3t-a1']}", tok_u1_oa)
    check(S, "新 org_admin DELETE 其他组织用户 -> 403", st == 403, str(st))
    st, _ = api("PUT", f"/api/users/{u1}/password", tok_u1_oa, {"password": NEW_USER_PASSWORD})
    check(S, "新 org_admin 重置自己密码 -> 403", st == 403, str(st))
    st, b = api("POST", "/api/users", tok_u1_oa, {"username": "simacc-by-oadmin", "password": NEW_USER_PASSWORD, "role": "user", "display_name": "By OA"})
    created_by_oa = b.get("id") if isinstance(b, dict) else None
    check(S, "新 org_admin 建号（role=user）-> 201 且归属本组织", st == 201 and isinstance(created_by_oa, int) and (b.get("org") or {}).get("id") == ID["a_side_id"], f"{st} {str(b)[:200]}")
    st, _ = api("POST", "/api/users", tok_u1_oa, {"username": "simacc-bad-role", "password": NEW_USER_PASSWORD, "role": "org_admin"})
    check(S, "新 org_admin 建 org_admin -> 403", st == 403, str(st))
    st, _ = api("POST", "/api/users", tok_u1_oa, {"username": "simacc-bad-role2", "password": NEW_USER_PASSWORD, "role": "tenant_admin"})
    check(S, "新 org_admin 建 tenant_admin -> 403", st == 403, str(st))

    # 降级回普通用户 → token 失效（重新登录为 user）
    st, b = api("PATCH", f"/api/admin/orgs/{ID['a_side_id']}/members/{u1}", tok_tadmin, {"role": "user"})
    check(S, "tenant_admin 降级为普通用户 -> 200", st == 200 and b.get("role") == "user", f"{st} {b}")
    tok_u1_user, login_body = login("simacc-user1")
    check(S, "降级后登录角色为 user", login_body.get("user", {}).get("role") == "user", str(login_body.get("user")))
    st, _ = api("GET", "/api/users", tok_u1_user)
    check(S, "降级后 GET /api/users -> 403", st == 403, str(st))

    # 移出成员 → 迁回默认组织
    st, b = api("DELETE", f"/api/admin/orgs/{ID['a_side_id']}/members/{u1}", tok_tadmin)
    check(S, "移出成员 -> 200 moved_to_org_id=默认组织", st == 200 and b.get("moved_to_org_id") == ID["a_main_id"] and b.get("role") == "user", f"{st} {b}")
    db_org = sql_int(f"SELECT org_id FROM users WHERE id={u1}")
    check(S, "移出后 users.org_id = a-main（默认组织）", db_org == ID["a_main_id"], str(db_org))

    # 负控
    st, _ = api("DELETE", f"/api/admin/orgs/{ID['a_main_id']}/members/{ID['simacc-tadmin']}", tok_tadmin)
    check(S, "移出默认组织成员 -> 400", st == 400, str(st))
    st, _ = api("PATCH", f"/api/admin/orgs/{ID['a_main_id']}/members/{ID['simacc-tadmin']}", tok_tadmin, {"role": "user"})
    check(S, "通过成员接口改 tenant_admin 角色 -> 400", st == 400, str(st))
    st, _ = api("PATCH", f"/api/admin/orgs/{ID['a_side_id']}/members/{u2}", tok_tadmin, {"role": "tenant_admin"})
    check(S, "成员角色非法（tenant_admin）-> 400", st == 400, str(st))
    st, _ = api("POST", f"/api/admin/orgs/{ID['a_side_id']}/members", tok_tadmin, {"user_id": ID["simacc-badmin"]})
    check(S, "添加跨租户用户 -> 400", st == 400, str(st))
    st, _ = api("POST", f"/api/admin/orgs/{ID['a_side_id']}/members", tok_tadmin, {"user_id": 999999})
    check(S, "添加不存在用户 -> 404", st == 404, str(st))
    st, _ = api("POST", f"/api/admin/orgs/{ID['a_side_id']}/members", tok_tadmin, {})
    check(S, "添加成员缺参 -> 400", st == 400, str(st))

    # ── P4 用户 CRUD + 组织归属 ─────────────────────────────────────────
    S = "P4-user-crud-org"
    section(S)
    st, b = api("POST", "/api/users", tok_tadmin, {
        "username": "simacc-created", "password": NEW_USER_PASSWORD, "tenant_id": TENANT_A,
        "role": "user", "org_id": ID["a_side_id"], "display_name": "Sim Created", "email": "created@simacc.test",
    })
    created = b.get("id") if isinstance(b, dict) else None
    check(S, "tenant_admin 建号指定组织 -> 201 且 org=a-side", st == 201 and isinstance(created, int) and (b.get("org") or {}).get("id") == ID["a_side_id"], f"{st} {str(b)[:200]}")
    check(S, "新建用户 must_change_password=true（首登强制改密）", isinstance(b, dict) and b.get("must_change_password") is True, str(b.get("must_change_password")))
    st, _ = api("POST", "/api/users", tok_tadmin, {"username": "simacc-same-level", "password": NEW_USER_PASSWORD, "tenant_id": TENANT_A, "role": "tenant_admin"})
    check(S, "tenant_admin 建同级 tenant_admin -> 403", st == 403, str(st))
    st, _ = api("POST", "/api/users", tok_tadmin, {"username": "simacc-other-tenant", "password": NEW_USER_PASSWORD, "tenant_id": TENANT_B, "role": "user"})
    check(S, "tenant_admin 跨租户建号 -> 403", st == 403, str(st))
    st, b = api("PUT", f"/api/users/{created}", tok_tadmin, {"org_id": ID["a_main_id"], "display_name": "Sim Created 2", "email": "created2@simacc.test"})
    org = b.get("org") if isinstance(b, dict) else None
    check(S, "更新用户所属组织（a-side -> a-main）-> 200", st == 200 and isinstance(org, dict) and org.get("id") == ID["a_main_id"] and b.get("display_name") == "Sim Created 2", f"{st} {str(b)[:200]}")
    st, _ = api("PUT", f"/api/users/{created}", tok_tadmin, {"org_id": ID["b_main_id"]})
    check(S, "更新用户到跨租户组织 -> 400", st == 400, str(st))
    st, b = api("GET", f"/api/users/{created}", tok_tadmin)
    check(S, "用户详情含 org 与 org_wallet", st == 200 and isinstance(b, dict) and (b.get("org") or {}).get("id") == ID["a_main_id"] and "org_wallet" in b, f"{st} {str(b)[:200]}")
    st, b = api("PUT", f"/api/users/{created}/password", tok_tadmin, {"password": NEW_USER_PASSWORD + "x"})
    check(S, "tenant_admin 重置用户密码 -> 200", st == 200 and b.get("status") == "password_reset", f"{st} {b}")
    st, _ = api("DELETE", f"/api/users/{created}", tok_oadmin)
    check(S, "org_admin 删除其他组织用户 -> 403", st == 403, str(st))
    st, _ = api("DELETE", f"/api/users/{created}", tok_tadmin)
    check(S, "tenant_admin 删除用户 -> 200", st == 200, str(st))
    st, _ = api("GET", f"/api/users/{created}", tok_tadmin)
    check(S, "已删除用户详情 -> 404", st == 404, str(st))
    st, _ = api("DELETE", f"/api/users/{created_by_oa}", tok_oadmin)
    check(S, "org_admin 删除本组织普通用户 -> 200", st == 200, str(st))
    st, _ = api("GET", f"/api/users/{created_by_oa}", tok_tadmin)
    check(S, "org_admin 删除后用户不可见 -> 404", st == 404, str(st))

    # ── P5 一次性额度（钱包） ───────────────────────────────────────────
    S = "P5-wallets"
    section(S)
    st, b = api("PATCH", f"/api/admin/tenants/{TENANT_A}/wallet", tok_tadmin, {"credit_policy": "warn", "credit_limit_credits": "unlimited"})
    check(S, "tenant_admin PATCH 本租户钱包 -> 200", st == 200 and isinstance(b, dict) and b.get("wallet", {}).get("credit_policy") == "warn", f"{st} {str(b)[:200]}")
    st, _ = api("PATCH", f"/api/admin/tenants/{TENANT_B}/wallet", tok_tadmin, {"credit_policy": "warn"})
    check(S, "tenant_admin PATCH 他租户钱包 -> 403", st == 403, str(st))
    st, b = api("PATCH", f"/api/admin/orgs/{ID['a_side_id']}/wallet", tok_tadmin, {"credit_limit_credits": 2000, "credit_policy": "warn"})
    check(S, "tenant_admin PATCH 本租户组织钱包 limit=2000 -> 200", st == 200 and b.get("wallet", {}).get("credit_limit_credits") == 2000, f"{st} {str(b)[:200]}")
    st, b = api("PATCH", f"/api/admin/orgs/{ID['a_side_id']}/wallet", tok_tadmin, {"credit_limit_credits": "unlimited"})
    check(S, "tenant_admin PATCH 组织钱包还原 unlimited -> 200", st == 200 and b.get("wallet", {}).get("credit_limit_credits") is None, f"{st} {str(b)[:200]}")
    st, _ = api("PATCH", f"/api/admin/orgs/{ID['a_side_id']}/wallet", tok_oadmin, {"credit_policy": "warn"})
    check(S, "org_admin PATCH 组织钱包 -> 403", st == 403, str(st))
    st, b = api("PATCH", f"/api/users/{u2}/wallet", tok_oadmin, {"credit_limit_credits": 777, "credit_policy": "warn"})
    check(S, "org_admin PATCH 本组织普通用户钱包 limit=777 -> 200", st == 200 and b.get("wallet", {}).get("credit_limit_credits") == 777, f"{st} {str(b)[:200]}")
    st, b = api("GET", f"/api/users/{u2}", tok_oadmin)
    check(S, "用户详情 wallet.credit_limit_credits=777", st == 200 and (b.get("wallet") or {}).get("credit_limit_credits") == 777, f"{st} {str(b)[:200]}")
    st, b = api("PATCH", f"/api/users/{u2}/wallet", tok_oadmin, {"credit_limit_credits": "unlimited"})
    check(S, "org_admin PATCH 用户钱包还原 unlimited -> 200", st == 200 and b.get("wallet", {}).get("credit_limit_credits") is None, f"{st} {str(b)[:200]}")
    st, _ = api("PATCH", f"/api/users/{ID['simacc-oadmin']}/wallet", tok_oadmin, {"credit_policy": "warn"})
    check(S, "org_admin PATCH 自己钱包 -> 403", st == 403, str(st))
    st, _ = api("PATCH", f"/api/users/{ID['sim3t-a1']}/wallet", tok_oadmin, {"credit_policy": "warn"})
    check(S, "org_admin PATCH 其他组织用户钱包 -> 403", st == 403, str(st))
    st, _ = api("PATCH", f"/api/users/{ID['simacc-badmin']}/wallet", tok_tadmin, {"credit_policy": "warn"})
    check(S, "tenant_admin PATCH 跨租户用户钱包 -> 403", st == 403, str(st))

    # ── P6 周期性额度 CRUD + 数据面预检 ─────────────────────────────────
    S = "P6-period-quota"
    section(S)
    base = f"/api/admin/tenants/{TENANT_A}/period-quotas"
    st, _ = api("PUT", base, tok_tadmin, {"period": "hourly", "limit_credits": 1, "overage_policy": "block"})
    check(S, "PUT 非法 period -> 400", st == 400, str(st))
    st, _ = api("PUT", base, tok_tadmin, {"period": "daily", "limit_credits": -1, "overage_policy": "warn"})
    check(S, "PUT 负限额 -> 400", st == 400, str(st))
    st, _ = api("PUT", base, tok_tadmin, {"period": "daily", "limit_credits": 10, "overage_policy": "deny"})
    check(S, "PUT 非法 overage_policy -> 400", st == 400, str(st))
    st, _ = api("DELETE", base, tok_tadmin)
    check(S, "DELETE 缺 period 参数 -> 400", st == 400, str(st))
    st, _ = api("PUT", f"/api/admin/tenants/{TENANT_B}/period-quotas", tok_tadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "block"})
    check(S, "tenant_admin PUT 他租户周期额度 -> 403", st == 403, str(st))
    st, _ = api("PUT", f"/api/admin/orgs/{ID['a_side_id']}/period-quotas", tok_oadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "block"})
    check(S, "org_admin PUT 组织周期额度 -> 403", st == 403, str(st))
    st, _ = api("DELETE", f"/api/admin/orgs/{ID['a_side_id']}/period-quotas?period=daily", tok_oadmin)
    check(S, "org_admin DELETE 组织周期额度 -> 403", st == 403, str(st))
    st, b = api("GET", f"/api/admin/orgs/{ID['a_side_id']}/period-quotas", tok_oadmin)
    check(S, "org_admin GET 本组织周期额度（只读）-> 200", st == 200 and isinstance(b, dict), f"{st} {str(b)[:200]}")
    st, b = api("PUT", f"/api/users/{u2}/period-quotas", tok_oadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "block"})
    check(S, "org_admin PUT 本组织普通用户周期额度 -> 200", st == 200, f"{st} {b}")
    st, _ = api("DELETE", f"/api/users/{u2}/period-quotas?period=daily", tok_oadmin)
    check(S, "org_admin DELETE 本组织普通用户周期额度 -> 200", st == 200, f"{st} {b}")
    st, _ = api("PUT", f"/api/users/{ID['simacc-oadmin']}/period-quotas", tok_oadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "block"})
    check(S, "org_admin PUT 自己周期额度 -> 403", st == 403, str(st))
    st, _ = api("PUT", f"/api/users/{ID['sim3t-a1']}/period-quotas", tok_oadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "block"})
    check(S, "org_admin PUT 其他组织用户周期额度 -> 403", st == 403, str(st))
    st, _ = api("PUT", f"/api/users/{ID['simacc-badmin']}/period-quotas", tok_tadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "block"})
    check(S, "tenant_admin PUT 跨租户用户周期额度 -> 403", st == 403, str(st))

    # 租户级周期额度 + 数据面
    st, b = api("PUT", base, tok_tadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "block", "enabled": True})
    check(S, "PUT 租户 daily block limit=1 -> 200", st == 200 and b.get("policy", {}).get("overage_policy") == "block" and b.get("policy", {}).get("enabled") is True, f"{st} {b}")
    st, b = api("GET", base, tok_tadmin)
    pol = b.get("policies", []) if isinstance(b, dict) else []
    usage = b.get("usage", []) if isinstance(b, dict) else []
    check(S, "GET 租户周期额度含 daily 策略与 3 条周期用量", st == 200 and any(p.get("period") == "daily" for p in pol) and len(usage) == 3, f"{st} {str(b)[:200]}")
    st, b = chat("sk-sim3t-a1-4f2a9c01")
    check(S, "数据面：租户 daily block 超限 -> 402 且 policy=block", st == 402 and err_policy(b) == "block", f"{st} {b}")
    st, b = api("PUT", base, tok_tadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "warn", "enabled": True})
    check(S, "PUT 租户 daily warn -> 200", st == 200, str(st))
    st, b = chat("sk-sim3t-a1-4f2a9c01")
    check(S, "数据面：租户 daily warn 超限 -> 200 放行", st == 200, f"{st} {str(b)[:120]}")
    st, b = api("PUT", base, tok_tadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "block", "enabled": False})
    check(S, "PUT 租户 daily block enabled=false -> 200", st == 200, str(st))
    st, b = chat("sk-sim3t-a1-4f2a9c01")
    check(S, "数据面：enabled=false 规则不参与预检 -> 200", st == 200, f"{st} {str(b)[:120]}")
    st, b = api("PUT", base, tok_tadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "block", "enabled": True})
    st, b = chat("sk-sim3t-a1-4f2a9c01")
    check(S, "数据面：重新启用 block -> 402", st == 402, f"{st} {str(b)[:120]}")
    st, b = api("DELETE", base + "?period=daily", tok_tadmin)
    check(S, "DELETE 租户 daily -> 200 deleted=true", st == 200 and b.get("deleted") is True, f"{st} {b}")
    st, b = api("GET", base, tok_tadmin)
    check(S, "DELETE 后 policies 不再含 daily", st == 200 and not any(p.get("period") == "daily" for p in b.get("policies", [])), f"{st} {str(b)[:200]}")
    st, b = chat("sk-sim3t-a1-4f2a9c01")
    check(S, "数据面：删除规则后恢复 200", st == 200, f"{st} {str(b)[:120]}")

    # 组织级周期额度 + 数据面
    org_base = f"/api/admin/orgs/{ID['a_side_id']}/period-quotas"
    st, b = api("PUT", org_base, tok_tadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "block", "enabled": True})
    check(S, "PUT 组织 daily block limit=1 -> 200", st == 200, f"{st} {b}")
    st, b = chat("sk-sim3t-a3-9c4f5e03")
    check(S, "数据面：组织 daily block 超限 -> 402", st == 402 and err_policy(b) == "block", f"{st} {str(b)[:200]}")
    st, b = api("PUT", org_base, tok_tadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "warn", "enabled": True})
    check(S, "PUT 组织 daily warn -> 200", st == 200, str(st))
    st, b = chat("sk-sim3t-a3-9c4f5e03")
    check(S, "数据面：组织 daily warn 超限 -> 200", st == 200, f"{st} {str(b)[:120]}")
    st, b = api("DELETE", org_base + "?period=daily", tok_tadmin)
    check(S, "DELETE 组织 daily -> 200 deleted=true", st == 200 and b.get("deleted") is True, f"{st} {b}")
    st, b = chat("sk-sim3t-a3-9c4f5e03")
    check(S, "数据面：组织规则删除后恢复 200", st == 200, f"{st} {str(b)[:120]}")

    # 用户级周期额度 + 数据面（org_admin 操作本组织普通用户）
    user_base = f"/api/users/{u2}/period-quotas"
    st, b = api("PUT", user_base, tok_oadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "block", "enabled": True})
    check(S, "org_admin PUT 用户 daily block limit=1 -> 200", st == 200, f"{st} {b}")
    st, b = chat(RAW_U2_KEY)
    check(S, "数据面：用户 daily block 超限 -> 402", st == 402 and err_policy(b) == "block", f"{st} {str(b)[:200]}")
    st, b = api("PUT", user_base, tok_tadmin, {"period": "daily", "limit_credits": 1, "overage_policy": "warn", "enabled": True})
    check(S, "tenant_admin PUT 用户 daily warn -> 200", st == 200, str(st))
    st, b = chat(RAW_U2_KEY)
    check(S, "数据面：用户 daily warn 超限 -> 200", st == 200, f"{st} {str(b)[:120]}")
    st, b = api("DELETE", user_base + "?period=daily", tok_oadmin)
    check(S, "org_admin DELETE 用户 daily -> 200 deleted=true", st == 200 and b.get("deleted") is True, f"{st} {b}")
    st, b = chat(RAW_U2_KEY)
    check(S, "数据面：用户规则删除后恢复 200", st == 200, f"{st} {str(b)[:120]}")
    st, b = api("PUT", user_base, tok_tadmin, {"period": "monthly", "limit_credits": 1000, "overage_policy": "warn"})
    check(S, "PUT 用户 monthly warn -> 200", st == 200, f"{st} {b}")
    st, b = api("GET", user_base, tok_oadmin)
    check(S, "org_admin GET 用户周期额度含 monthly 策略", st == 200 and any(p.get("period") == "monthly" for p in b.get("policies", [])), f"{st} {str(b)[:200]}")
    st, b = api("DELETE", user_base + "?period=monthly", tok_oadmin)
    check(S, "org_admin DELETE 用户 monthly -> 200", st == 200 and b.get("deleted") is True, f"{st} {b}")

    # super_admin 跨租户
    st, b = api("GET", f"/api/admin/tenants/{TENANT_B}/period-quotas", tok_admin)
    check(S, "super_admin GET 任意租户周期额度 -> 200", st == 200, str(st))
    st, b = api("PUT", f"/api/admin/tenants/{TENANT_B}/period-quotas", tok_admin, {"period": "weekly", "limit_credits": 50, "overage_policy": "block"})
    check(S, "super_admin PUT 任意租户周期额度 -> 200", st == 200, f"{st} {b}")
    st, b = api("DELETE", f"/api/admin/tenants/{TENANT_B}/period-quotas?period=weekly", tok_admin)
    check(S, "super_admin DELETE 任意租户周期额度 -> 200", st == 200 and b.get("deleted") is True, f"{st} {b}")

    # ── P7 用量统计（真实聚合 + 权限收窄 + SQL 对账）──────────────────
    S = "P7-usage-stats"
    section(S)
    # 等 usage_facts 异步写入稳定
    prev = -1
    stable = 0
    for _ in range(30):
        cnt = sql_int(f"SELECT count(*) FROM usage_facts WHERE tenant_id='{TENANT_A}'", 0)
        if cnt == prev:
            stable += 1
            if stable >= 2:
                break
        else:
            stable = 0
            prev = cnt
        time.sleep(1.0)
    today = datetime.now(timezone.utc).strftime("%Y-%m-%d")
    sql_sum = sql_int(f"SELECT COALESCE(SUM(credits_charged),0)::bigint FROM usage_facts WHERE tenant_id='{TENANT_A}' AND occurred_at >= '{today}T00:00:00Z' AND occurred_at < '{today}T23:59:59.999999Z'", 0)
    sql_cnt = sql_int(f"SELECT count(*) FROM usage_facts WHERE tenant_id='{TENANT_A}'", 0)
    st, b = api("GET", f"/api/admin/billing/usage-stats?scope=tenant&tenant_id={TENANT_A}&start={today}&end={today}", tok_tadmin)
    ok = st == 200 and isinstance(b, dict) and b.get("total_requests") == sql_cnt and int(round(b.get("consumed_credits", -1))) == sql_sum
    check(S, "tenant_admin usage-stats tenant 与 SQL 对账一致", ok, f"{st} api={b} sql_cnt={sql_cnt} sql_sum={sql_sum}")
    check(S, "tenant 用量 > 0（确有计费请求）", sql_cnt >= 1 and sql_sum > 0, f"cnt={sql_cnt} sum={sql_sum}")

    st, _ = api("GET", f"/api/admin/billing/usage-stats?scope=tenant&tenant_id={TENANT_B}&start={today}&end={today}", tok_tadmin)
    check(S, "tenant_admin 他租户 tenant scope -> 403", st == 403, str(st))
    st, b = api("GET", f"/api/admin/billing/usage-stats?scope=org&tenant_id={TENANT_A}&org_id={ID['a_side_id']}&start={today}&end={today}", tok_tadmin)
    check(S, "tenant_admin 本租户 org scope -> 200", st == 200 and isinstance(b, dict) and "consumed_credits" in b, f"{st} {str(b)[:150]}")
    st, _ = api("GET", f"/api/admin/billing/usage-stats?scope=org&tenant_id={TENANT_A}&org_id={ID['b_main_id']}&start={today}&end={today}", tok_tadmin)
    check(S, "tenant_admin 非本租户 org scope -> 403", st == 403, str(st))
    st, b = api("GET", f"/api/admin/billing/usage-stats?scope=user&tenant_id={TENANT_A}&user_id={u2}&start={today}&end={today}", tok_tadmin)
    check(S, "tenant_admin 本租户 user scope -> 200", st == 200 and isinstance(b, dict), f"{st} {str(b)[:150]}")
    st, _ = api("GET", f"/api/admin/billing/usage-stats?scope=user&tenant_id={TENANT_A}&user_id={ID['simacc-badmin']}&start={today}&end={today}", tok_tadmin)
    check(S, "tenant_admin 他租户 user scope -> 403", st == 403, str(st))

    st, b = api("GET", f"/api/admin/billing/usage-stats?scope=org&tenant_id={TENANT_A}&org_id={ID['a_side_id']}&start={today}&end={today}", tok_oadmin)
    check(S, "org_admin 本组织 org scope -> 200", st == 200 and isinstance(b, dict), f"{st} {str(b)[:150]}")
    st, _ = api("GET", f"/api/admin/billing/usage-stats?scope=org&tenant_id={TENANT_A}&org_id={ID['a_main_id']}&start={today}&end={today}", tok_oadmin)
    check(S, "org_admin 他组织 org scope -> 403", st == 403, str(st))
    st, _ = api("GET", f"/api/admin/billing/usage-stats?scope=tenant&tenant_id={TENANT_A}&start={today}&end={today}", tok_oadmin)
    check(S, "org_admin tenant scope -> 403", st == 403, str(st))
    st, b = api("GET", f"/api/admin/billing/usage-stats?scope=user&tenant_id={TENANT_A}&user_id={u2}&start={today}&end={today}", tok_oadmin)
    check(S, "org_admin 本组织用户 scope -> 200", st == 200 and isinstance(b, dict), f"{st} {str(b)[:150]}")
    st, _ = api("GET", f"/api/admin/billing/usage-stats?scope=user&tenant_id={TENANT_A}&user_id={ID['sim3t-a1']}&start={today}&end={today}", tok_oadmin)
    check(S, "org_admin 他组织用户 scope -> 403", st == 403, str(st))
    st, _ = api("GET", f"/api/admin/billing/usage-stats?scope=tenant&tenant_id={TENANT_A}&start={today}&end={today}", tok_plain)
    check(S, "普通用户 usage-stats -> 403", st == 403, str(st))

    # ── P8 周期额度用量与 SQL 对账 + 成员钱包字段 ──────────────────────
    S = "P8-quota-usage-crosscheck"
    section(S)
    # 稳定后再取（避免与刚结束的 requests 竞态）
    prev = -1
    stable = 0
    for _ in range(20):
        cnt = sql_int(f"SELECT count(*) FROM usage_facts WHERE tenant_id='{TENANT_A}'", 0)
        if cnt == prev:
            stable += 1
            if stable >= 2:
                break
        else:
            stable = 0
            prev = cnt
        time.sleep(0.5)
    sql_sum = sql_int(f"SELECT COALESCE(SUM(credits_charged),0)::bigint FROM usage_facts WHERE tenant_id='{TENANT_A}' AND occurred_at >= '{today}T00:00:00Z' AND occurred_at < '{today}T23:59:59.999999Z'", 0)
    st, b = api("GET", base, tok_tadmin)
    usage = {u.get("period"): u for u in (b.get("usage") or [])} if isinstance(b, dict) else {}
    check(S, "租户周期用量 daily.used_credits == SQL 当日合计", st == 200 and usage.get("daily", {}).get("used_credits") == sql_sum, f"{st} api={usage.get('daily')} sql={sql_sum}")
    check(S, "租户周期用量 monthly.used_credits == SQL 当月合计", usage.get("monthly", {}).get("used_credits") == sql_sum, f"api={usage.get('monthly')} sql={sql_sum}")
    check(S, "周期用量带 period_start/period_end", all(usage.get(p, {}).get("period_start") and usage.get(p, {}).get("period_end") for p in ("daily", "weekly", "monthly")), str(usage))

    st, b = api("GET", f"/api/admin/orgs/{ID['a_side_id']}", tok_tadmin)
    members = b.get("members", []) if isinstance(b, dict) else []
    check(S, "组织详情 members 非空且带 user_wallet/org_wallet 字段", st == 200 and len(members) > 0 and all(("user_wallet" in m and "org_wallet" in m) for m in members), f"{st} n={len(members)}")
    m_ids = [m.get("id") for m in members]
    check(S, "组织成员含本组织用户（u2 / oadmin）且不含已移出的 u1", u2 in m_ids and ID["simacc-oadmin"] in m_ids and u1 not in m_ids, str(m_ids))

    # ── 汇总 ────────────────────────────────────────────────────────────
    out = {
        "generated_at": datetime.now(timezone.utc).isoformat(),
        "gateway": GATEWAY,
        "pass": PASS,
        "fail": FAIL,
        "sections": SECTIONS,
        "failures": FAILURES,
    }
    with open(RESULT_JSON, "w") as f:
        json.dump(out, f, ensure_ascii=False, indent=2)
    print("\n================ 汇总 ================")
    for name, s in SECTIONS.items():
        print(f"{name}: PASS={s['pass']} FAIL={s['fail']}")
    print(f"TOTAL: PASS={PASS} FAIL={FAIL}")
    print(f"result json: {RESULT_JSON}")
    if FAIL > 0:
        print("\n失败明细:")
        for f in FAILURES:
            print(" -", f)
        sys.exit(1)


if __name__ == "__main__":
    main()
