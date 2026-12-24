#!/usr/bin/env python3
"""L7 reconciliation for the isolated campaign database (read-only).

This module is stdlib-only.  SQL building and evaluation are pure functions so
they can be unit tested offline; execution is injected by campaign_ctl.py
(which runs the queries through the isolated compose PG container on 211).

Assertion statuses are PASS / FAIL / UNKNOWN:
  - FAIL    : the evidence contradicts the required accounting invariant
  - UNKNOWN : the evidence needed to decide was missing or not applicable
"""
from __future__ import annotations

import argparse
import json
import re
from typing import Any, Callable

TENANT_PREFIX = "gwload-tenant-"
TS_RE = re.compile(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$")

ASSERTION_IDS = (
    "request_log_presence",
    "request_log_key_coverage",
    "request_log_runner_accounting",
    "session_turn_complete",
    "idempotency_no_duplicate_consume",
    "tenant_ledger_matches_credits",
    "three_tier_ledger_consistency",
    "no_ghost_bills",
    "retry_queue_converged",
    "wallet_delta_reconciles",
    "mock_receipt_aggregate",
)

LIMITATIONS = [
    "mock-v3 只暴露聚合计数器，没有逐请求回执索引；mock 断言只能做聚合覆盖，不能逐个 request ID 对齐。",
    "J4 资源曲线（CPU/RSS/goroutine/FD/PG 连接池/Redis memory）在 existing211 模式由 campaign_ctl 资源采样器采集（若采集失败或隔离模式则容量结论保持 UNKNOWN）。",
    "I4 的回落分支矩阵（开关关/observe-only/白名单/组织黑名单/缺钱包）未逐场景独立采样；三层断言按 platform settings 与 billing.three_tier_tenant_whitelist 判定 campaign 租户的期望口径。",
]


def _check_ts(value: str) -> str:
    if not TS_RE.match(value or ""):
        raise ValueError(f"timestamp must be UTC ISO-8601 seconds: {value!r}")
    return value


def _render(sql: str, since: str, until: str) -> str:
    return (
        sql.replace("{{SINCE}}", _check_ts(since))
        .replace("{{UNTIL}}", _check_ts(until))
        .replace("{{PREFIX}}", TENANT_PREFIX)
    )


_WINDOW_LEDGER = """
SELECT tenant_id, ref_id, ref_type, pool, entry_type, amount, note, created_at
FROM credit_ledger_hot
WHERE tenant_id LIKE '{{PREFIX}}%'
  AND created_at >= '{{SINCE}}'::timestamptz
  AND created_at <= '{{UNTIL}}'::timestamptz
UNION ALL
SELECT tenant_id, ref_id, ref_type, pool, entry_type, amount, note, created_at
FROM credit_ledger
WHERE tenant_id LIKE '{{PREFIX}}%'
  AND created_at >= '{{SINCE}}'::timestamptz
  AND created_at <= '{{UNTIL}}'::timestamptz
"""

_QUERIES: dict[str, str] = {
    "settings": """
SELECT json_build_object(
  'platform', COALESCE((SELECT json_object_agg(key, value) FROM settings_kv
                        WHERE key LIKE 'billing.three_tier%'), '{}'::json),
  'tenant', COALESCE((SELECT json_object_agg(tenant_id || ':' || key, value)
                      FROM tenant_settings_kv
                      WHERE key LIKE 'billing.three_tier%'
                        AND tenant_id LIKE '{{PREFIX}}%'), '{}'::json)
)
""",
    "requests": """
WITH r AS (
  SELECT * FROM request_logs_with_current_month
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND ts >= '{{SINCE}}'::timestamptz
    AND ts <= '{{UNTIL}}'::timestamptz
)
SELECT json_build_object(
  'total', count(*),
  'success', count(*) FILTER (WHERE success IS TRUE),
  'fail', count(*) FILTER (WHERE success IS FALSE),
  'with_session', count(*) FILTER (WHERE COALESCE(gw_session_id, '') <> ''),
  'success_with_session', count(*) FILTER (WHERE success IS TRUE AND COALESCE(gw_session_id, '') <> ''),
  'credits_sum', COALESCE(sum(COALESCE(credits_charged, 0)), 0),
  'client_req_present', count(*) FILTER (WHERE COALESCE(client_request_id, '') <> ''),
  'client_req_campaign', count(*) FILTER (WHERE COALESCE(client_request_id, '') LIKE 'gwload-req-%'),
  'distinct_tenants', count(DISTINCT tenant_id),
  'distinct_models', count(DISTINCT COALESCE(client_model, '')),
  'unknown_credential', count(*) FILTER (WHERE credential_id IS NULL)
) FROM r
""",
    "sessions": """
WITH r AS (
  SELECT request_id, tenant_id, success, COALESCE(gw_session_id, '') AS gw_session_id
  FROM request_logs_with_current_month
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND ts >= '{{SINCE}}'::timestamptz
    AND ts <= '{{UNTIL}}'::timestamptz
),
t AS (
  SELECT tenant_id, request_id, count(*) AS row_count,
         count(DISTINCT session_id) AS sessions
  FROM session_turns_with_current_month
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND ts >= '{{SINCE}}'::timestamptz
    AND ts <= '{{UNTIL}}'::timestamptz
  GROUP BY tenant_id, request_id
)
SELECT json_build_object(
  'requests_total', count(*),
  'success_requests', count(*) FILTER (WHERE r.success IS TRUE),
  'requests_with_session', count(*) FILTER (WHERE r.gw_session_id <> ''),
  'success_with_session', count(*) FILTER (WHERE r.success IS TRUE AND r.gw_session_id <> ''),
  'covered', count(*) FILTER (WHERE r.gw_session_id <> '' AND t.request_id IS NOT NULL),
  'success_covered', count(*) FILTER (WHERE r.success IS TRUE AND r.gw_session_id <> '' AND t.request_id IS NOT NULL),
  'success_missing', count(*) FILTER (WHERE r.success IS TRUE AND r.gw_session_id <> '' AND t.request_id IS NULL),
  'multi_session', count(*) FILTER (WHERE t.request_id IS NOT NULL AND t.sessions > 1),
  'duplicate_turn_rows', count(*) FILTER (WHERE t.request_id IS NOT NULL AND t.row_count > 1)
) FROM r
LEFT JOIN t ON t.request_id = r.request_id AND t.tenant_id = r.tenant_id
""",
    "ledger_summary": """
WITH l AS (
  SELECT tenant_id, ref_id, ref_type, pool, entry_type, amount
  FROM credit_ledger_hot
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND created_at >= '{{SINCE}}'::timestamptz
    AND created_at <= '{{UNTIL}}'::timestamptz
  UNION ALL
  SELECT tenant_id, ref_id, ref_type, pool, entry_type, amount
  FROM credit_ledger
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND created_at >= '{{SINCE}}'::timestamptz
    AND created_at <= '{{UNTIL}}'::timestamptz
),
c AS (
  SELECT tenant_id, ref_id AS request_id, pool, sum(amount) AS amount, count(*) AS rows
  FROM l
  WHERE entry_type = 'consume' AND ref_type = 'request'
  GROUP BY tenant_id, ref_id, pool
)
SELECT json_build_object(
  'consume_rows', COALESCE((SELECT sum(rows) FROM c), 0),
  'consume_requests', COALESCE((SELECT count(*) FROM (SELECT DISTINCT tenant_id, request_id FROM c) s), 0),
  'duplicate_keys', COALESCE((SELECT count(*) FROM c WHERE rows > 1), 0),
  'hot_rows', (SELECT count(*) FROM l WHERE entry_type = 'consume' AND pool IS NOT NULL),
  'hot_consume_rows', (SELECT count(*) FROM credit_ledger_hot
                       WHERE tenant_id LIKE '{{PREFIX}}%'
                         AND created_at >= '{{SINCE}}'::timestamptz
                         AND created_at <= '{{UNTIL}}'::timestamptz
                         AND entry_type = 'consume'),
  'parent_consume_rows', (SELECT count(*) FROM credit_ledger
                          WHERE tenant_id LIKE '{{PREFIX}}%'
                            AND created_at >= '{{SINCE}}'::timestamptz
                            AND created_at <= '{{UNTIL}}'::timestamptz
                            AND entry_type = 'consume'),
  'non_request_consume', (SELECT count(*) FROM l
                          WHERE entry_type = 'consume' AND COALESCE(ref_type, '') <> 'request')
)
""",
    "ledger_request_alignment": """
WITH r AS (
  SELECT tenant_id, request_id, success, COALESCE(credits_charged, 0)::bigint AS credits
  FROM request_logs_with_current_month
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND ts >= '{{SINCE}}'::timestamptz
    AND ts <= '{{UNTIL}}'::timestamptz
),
l AS (
  SELECT tenant_id, ref_id AS request_id, pool, amount
  FROM credit_ledger_hot
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND created_at >= '{{SINCE}}'::timestamptz
    AND created_at <= '{{UNTIL}}'::timestamptz
    AND entry_type = 'consume' AND ref_type = 'request'
  UNION ALL
  SELECT tenant_id, ref_id AS request_id, pool, amount
  FROM credit_ledger
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND created_at >= '{{SINCE}}'::timestamptz
    AND created_at <= '{{UNTIL}}'::timestamptz
    AND entry_type = 'consume' AND ref_type = 'request'
),
a AS (
  SELECT tenant_id, request_id,
         sum(amount) FILTER (WHERE pool IN ('subscription_quota', 'granted', 'purchased')) AS tenant_amt,
         sum(amount) FILTER (WHERE pool = 'org_wallet') AS org_amt,
         sum(amount) FILTER (WHERE pool = 'user_wallet') AS user_amt,
         count(*) FILTER (WHERE pool IN ('subscription_quota', 'granted', 'purchased')) AS tenant_rows,
         count(*) FILTER (WHERE pool = 'org_wallet') AS org_rows,
         count(*) FILTER (WHERE pool = 'user_wallet') AS user_rows
  FROM l GROUP BY tenant_id, request_id
)
SELECT json_build_object(
  'requests', count(*),
  'success_requests', count(*) FILTER (WHERE r.success IS TRUE),
  'billable_success', count(*) FILTER (WHERE r.success IS TRUE AND r.credits > 0),
  'success_zero_credits', count(*) FILTER (WHERE r.success IS TRUE AND r.credits = 0),
  'tenant_charge_ok', count(*) FILTER (WHERE r.success IS TRUE AND r.credits > 0
                                      AND COALESCE(a.tenant_amt, 0) = -r.credits),
  'tenant_mismatch', count(*) FILTER (WHERE r.success IS TRUE
                                     AND COALESCE(a.tenant_amt, 0) <> -r.credits),
  'tenant_mismatch_samples', COALESCE(
      (array_agg(r.request_id ORDER BY r.request_id)
       FILTER (WHERE r.success IS TRUE AND COALESCE(a.tenant_amt, 0) <> -r.credits))[1:5],
      '{}'::text[]),
  'org_present', count(*) FILTER (WHERE COALESCE(a.org_rows, 0) > 0),
  'org_mismatch', count(*) FILTER (WHERE COALESCE(a.org_rows, 0) > 0 AND a.org_amt <> -r.credits),
  'user_present', count(*) FILTER (WHERE COALESCE(a.user_rows, 0) > 0),
  'user_mismatch', count(*) FILTER (WHERE COALESCE(a.user_rows, 0) > 0 AND a.user_amt <> -r.credits),
  'failed_with_consume', count(*) FILTER (
      WHERE r.success IS FALSE
        AND (COALESCE(a.tenant_rows, 0) > 0 OR COALESCE(a.org_rows, 0) > 0 OR COALESCE(a.user_rows, 0) > 0)),
  'failed_with_consume_samples', COALESCE(
      (array_agg(r.request_id ORDER BY r.request_id)
       FILTER (WHERE r.success IS FALSE
                 AND (COALESCE(a.tenant_rows, 0) > 0 OR COALESCE(a.org_rows, 0) > 0 OR COALESCE(a.user_rows, 0) > 0)))[1:5],
      '{}'::text[]),
  'tenant_ids', COALESCE(json_agg(DISTINCT r.tenant_id ORDER BY r.tenant_id), '[]'::json)
) FROM r
LEFT JOIN a ON a.tenant_id = r.tenant_id AND a.request_id = r.request_id
""",
    "ghost_bills": """
WITH led AS (
  SELECT tenant_id, ref_id, ref_type, entry_type
  FROM credit_ledger_hot
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND created_at >= '{{SINCE}}'::timestamptz
    AND created_at <= '{{UNTIL}}'::timestamptz
  UNION ALL
  SELECT tenant_id, ref_id, ref_type, entry_type
  FROM credit_ledger
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND created_at >= '{{SINCE}}'::timestamptz
    AND created_at <= '{{UNTIL}}'::timestamptz
),
l AS (
  SELECT DISTINCT tenant_id, ref_id AS request_id
  FROM led WHERE entry_type = 'consume' AND ref_type = 'request'
),
r AS (
  SELECT tenant_id, request_id, success
  FROM request_logs_with_current_month
  WHERE tenant_id LIKE '{{PREFIX}}%'
),
x AS (
  SELECT l.tenant_id, l.request_id,
         r.request_id IS NULL AS missing,
         COALESCE(r.success, false) AS req_success
  FROM l
  LEFT JOIN r ON r.tenant_id = l.tenant_id AND r.request_id = l.request_id
)
SELECT json_build_object(
  'ledger_requests', count(*),
  'ghost_bills', count(*) FILTER (WHERE missing OR NOT req_success),
  'failed_billed', count(*) FILTER (WHERE NOT missing AND NOT req_success),
  'missing_request_log', count(*) FILTER (WHERE missing),
  'ghost_samples', COALESCE(
      (array_agg(request_id ORDER BY request_id)
       FILTER (WHERE missing OR NOT req_success))[1:5],
      '{}'::text[]),
  'failed_billed_samples', COALESCE(
      (array_agg(request_id ORDER BY request_id)
       FILTER (WHERE NOT missing AND NOT req_success))[1:5],
      '{}'::text[]),
  'missing_request_log_samples', COALESCE(
      (array_agg(request_id ORDER BY request_id)
       FILTER (WHERE missing))[1:5],
      '{}'::text[])
) FROM x
""",
    "retry_queue": """
SELECT json_build_object(
  'total', count(*),
  'pending', count(*) FILTER (WHERE status IN ('pending', 'retrying')),
  'completed', count(*) FILTER (WHERE status = 'completed'),
  'failed', count(*) FILTER (WHERE status = 'failed'),
  'failed_samples', COALESCE(
      (array_agg(request_id || ' attempts=' || attempts || ' error=' || COALESCE(left(last_error, 60), '') ORDER BY id)
       FILTER (WHERE status = 'failed'))[1:5],
      '{}'::text[])
) FROM billing_retry_queue
WHERE tenant_id LIKE '{{PREFIX}}%'
  AND created_at >= '{{SINCE}}'::timestamptz
""",
    "wallet_now": """
SELECT json_build_object(
  'tenants', COALESCE(
      (SELECT json_object_agg(tenant_id, balance_credits::text)
       FROM tenant_credit_wallets WHERE tenant_id LIKE '{{PREFIX}}%'), '{}'::json),
  'orgs', COALESCE(
      (SELECT json_object_agg(org_id::text, balance_credits::text)
       FROM org_credit_wallets WHERE tenant_id LIKE '{{PREFIX}}%'), '{}'::json),
  'users', COALESCE(
      (SELECT json_object_agg(user_id::text, balance_credits::text)
       FROM user_credit_wallets WHERE tenant_id LIKE '{{PREFIX}}%'), '{}'::json)
)
""",
    "ledger_wallet_deltas": """
WITH led AS (
  SELECT tenant_id, pool, note, amount
  FROM credit_ledger_hot
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND created_at >= '{{SINCE}}'::timestamptz
    AND created_at <= '{{UNTIL}}'::timestamptz
    AND entry_type = 'consume'
  UNION ALL
  SELECT tenant_id, pool, note, amount
  FROM credit_ledger
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND created_at >= '{{SINCE}}'::timestamptz
    AND created_at <= '{{UNTIL}}'::timestamptz
    AND entry_type = 'consume'
)
SELECT json_build_object(
  'tenants_delta', COALESCE((
      SELECT json_object_agg(tenant_id, total::text) FROM (
        SELECT tenant_id, sum(amount) AS total FROM led
        WHERE pool IN ('subscription_quota', 'granted', 'purchased')
        GROUP BY tenant_id) s), '{}'::json),
  'orgs_delta', COALESCE((
      SELECT json_object_agg(org_id, total::text) FROM (
        SELECT substring(note FROM 'org_id:([0-9]+)') AS org_id, sum(amount) AS total
        FROM led WHERE pool = 'org_wallet' AND note ~ 'org_id:[0-9]+'
        GROUP BY 1) s
      WHERE org_id IS NOT NULL), '{}'::json),
  'users_delta', COALESCE((
      SELECT json_object_agg(user_id, total::text) FROM (
        SELECT substring(note FROM 'user_id:([0-9]+)') AS user_id, sum(amount) AS total
        FROM led WHERE pool = 'user_wallet' AND note ~ 'user_id:[0-9]+'
        GROUP BY 1) s
      WHERE user_id IS NOT NULL), '{}'::json)
)
""",
}


def build_queries(since: str, until: str) -> dict[str, str]:
    return {name: _render(sql, since, until) for name, sql in _QUERIES.items()}


def wallet_query() -> str:
    return _render(_QUERIES["wallet_now"], "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z")


# 对账前的收敛探针（不是一条断言查询，故不放进 _QUERIES / collect）。
#
# 2026-12-25（定向复测定位）：request_logs_with_current_month 由 V2 会话镜像
# 表派生，而镜像写失败走 session_mirror_outbox 异步重放；压测结束后 outbox
# 需要数分钟才排空 ⇒ 立刻对账会把「尚未落库」误判成
# request_log_runner_accounting / no_ghost_bills FAIL。探针只读三项：
#   - outbox_pending：租户限定的 pending/claimed 行数（0 = 无待重放）；
#   - missing_request_log：窗口内 consume 账本指向但 request_log 还缺的行数；
#   - db_total：窗口内已落库 request_log 行数（与 runner 计数对拍是否追平）。
_CONVERGENCE_QUERY = """
WITH ob AS (
  SELECT count(*) AS outbox_pending
  FROM session_mirror_outbox
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND status IN ('pending', 'claimed')
),
l AS (
  SELECT tenant_id, ref_id AS request_id
  FROM credit_ledger_hot
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND created_at >= '{{SINCE}}'::timestamptz
    AND created_at <= '{{UNTIL}}'::timestamptz
    AND entry_type = 'consume' AND ref_type = 'request'
  UNION ALL
  SELECT tenant_id, ref_id AS request_id
  FROM credit_ledger
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND created_at >= '{{SINCE}}'::timestamptz
    AND created_at <= '{{UNTIL}}'::timestamptz
    AND entry_type = 'consume' AND ref_type = 'request'
),
d AS (
  SELECT DISTINCT tenant_id, request_id
  FROM request_logs_with_current_month
  WHERE tenant_id LIKE '{{PREFIX}}%'
    AND ts >= '{{SINCE}}'::timestamptz
    AND ts <= '{{UNTIL}}'::timestamptz
),
m AS (
  SELECT count(*) AS missing_request_log
  FROM (SELECT DISTINCT tenant_id, request_id FROM l) l2
  LEFT JOIN d ON d.tenant_id = l2.tenant_id AND d.request_id = l2.request_id
  WHERE d.request_id IS NULL
)
SELECT json_build_object(
  'outbox_pending', (SELECT outbox_pending FROM ob),
  'missing_request_log', (SELECT missing_request_log FROM m),
  'db_total', (SELECT count(*) FROM d)
)
"""


def convergence_query(since: str, until: str) -> str:
    return _render(_CONVERGENCE_QUERY, since, until)


def collect(
    query_runner: Callable[[str], Any],
    since: str,
    until: str,
) -> dict[str, Any]:
    """Run every reconciliation query, recording per-query errors."""
    data: dict[str, Any] = {}
    errors: dict[str, str] = {}
    for name, sql in build_queries(since, until).items():
        try:
            data[name] = query_runner(sql)
        except Exception as exc:  # noqa: BLE001 - recorded as UNKNOWN input
            errors[name] = f"{type(exc).__name__}: {str(exc)[:200]}"
    return {"window": {"since_utc": since, "until_utc": until}, "data": data, "errors": errors}


def collect_wallets(query_runner: Callable[[str], Any]) -> dict[str, Any]:
    return query_runner(wallet_query())


def _as_bool(value: Any) -> bool:
    if isinstance(value, bool):
        return value
    if isinstance(value, str):
        return value.strip().lower() == "true"
    return False


def _as_int(value: Any, default: int = 0) -> int:
    try:
        return int(value)
    except (TypeError, ValueError):
        return default


def _as_tenant_list(value: Any) -> list[str]:
    """Parse a settings value that may be a JSON string/array or comma list.

    `settings_kv` stores strings, so a JSON-encoded string arrives as
    `"tenant-a"`; a JSON array arrives as `["tenant-a","tenant-b"]`.
    """
    if value is None:
        return []
    parsed: Any = value
    if isinstance(value, str):
        text = value.strip()
        if not text:
            return []
        try:
            parsed = json.loads(text)
        except json.JSONDecodeError:
            parsed = text
    if isinstance(parsed, str):
        items = [item.strip() for item in re.split(r"[\s,]+", parsed) if item.strip()]
    elif isinstance(parsed, (list, tuple)):
        items = [str(item).strip() for item in parsed if str(item).strip()]
    else:
        return []
    return [item for item in items if item]


def _assertion(assertion_id: str, status: str, detail: str) -> dict[str, Any]:
    return {"id": assertion_id, "status": status, "detail": detail}


def evaluate(
    snapshot: dict[str, Any],
    wallet_before: dict[str, Any] | None = None,
    mock_totals: dict[str, Any] | None = None,
    runner_totals: dict[str, Any] | None = None,
) -> dict[str, Any]:
    data = snapshot.get("data", {})
    errors = snapshot.get("errors", {})
    assertions: list[dict[str, Any]] = []

    def unknown(assertion_id: str, name: str) -> dict[str, Any]:
        return _assertion(assertion_id, "UNKNOWN", f"{name} query failed: {errors.get(name, 'missing')}")

    req = data.get("requests")
    sess = data.get("sessions")
    summary = data.get("ledger_summary")
    align = data.get("ledger_request_alignment")
    ghost = data.get("ghost_bills")
    retry = data.get("retry_queue")
    wallets = data.get("wallet_now")
    deltas = data.get("ledger_wallet_deltas")
    settings = data.get("settings") or {}

    # 1. request log presence
    if "requests" in errors or req is None:
        assertions.append(unknown("request_log_presence", "requests"))
    else:
        total = _as_int(req.get("total"))
        success = _as_int(req.get("success"))
        if runner_totals and _as_int(runner_totals.get("total")) > 0:
            runner_total = _as_int(runner_totals.get("total"))
            runner_ok = _as_int(runner_totals.get("ok"))
            if total == 0:
                assertions.append(_assertion("request_log_presence", "FAIL",
                                             f"runner issued {runner_total} requests but DB has 0"))
            elif success == 0 and runner_ok > 0:
                assertions.append(_assertion("request_log_presence", "FAIL",
                                             f"runner succeeded {runner_ok} times but DB success=0"))
            else:
                assertions.append(_assertion(
                    "request_log_presence", "PASS",
                    f"db_total={total} db_success={success} runner_total={runner_total} runner_ok={runner_ok}"))
        elif total > 0 and success > 0:
            assertions.append(_assertion("request_log_presence", "PASS",
                                         f"db_total={total} db_success={success}"))
        else:
            assertions.append(_assertion("request_log_presence", "UNKNOWN",
                                         f"no runner totals and db_total={total} db_success={success}"))

    # 2. client request id key coverage
    if "requests" in errors or req is None:
        assertions.append(unknown("request_log_key_coverage", "requests"))
    else:
        total = _as_int(req.get("total"))
        present = _as_int(req.get("client_req_present"))
        campaign_req = _as_int(req.get("client_req_campaign"))
        if total == 0:
            assertions.append(_assertion("request_log_key_coverage", "UNKNOWN", "no request log rows in window"))
        elif present < total or campaign_req < total:
            assertions.append(_assertion(
                "request_log_key_coverage", "FAIL",
                f"total={total} client_request_id_present={present} campaign_prefixed={campaign_req}"))
        else:
            assertions.append(_assertion(
                "request_log_key_coverage", "PASS",
                f"total={total} client_request_id_present={present} campaign_prefixed={campaign_req}"))

    # 3. runner accounting (DB success vs runner ok)
    if runner_totals is None or _as_int(runner_totals.get("total")) == 0:
        assertions.append(_assertion("request_log_runner_accounting", "UNKNOWN",
                                     "runner totals unavailable"))
    elif "requests" in errors or req is None:
        assertions.append(unknown("request_log_runner_accounting", "requests"))
    else:
        db_success = _as_int(req.get("success"))
        runner_ok = _as_int(runner_totals.get("ok"))
        tolerance = max(5, int(0.02 * max(runner_ok, 1)))
        diff = abs(db_success - runner_ok)
        if diff > tolerance:
            assertions.append(_assertion(
                "request_log_runner_accounting", "FAIL",
                f"db_success={db_success} runner_ok={runner_ok} diff={diff} tolerance={tolerance}"))
        else:
            assertions.append(_assertion(
                "request_log_runner_accounting", "PASS",
                f"db_success={db_success} runner_ok={runner_ok} diff={diff} tolerance={tolerance}"))

    # 4. session turn completeness
    if "sessions" in errors or sess is None or "requests" in errors or req is None:
        if "sessions" in errors:
            assertions.append(unknown("session_turn_complete", "sessions"))
        else:
            assertions.append(unknown("session_turn_complete", "requests"))
    else:
        success = _as_int(req.get("success"))
        success_with_session = _as_int(req.get("success_with_session"))
        missing = _as_int(sess.get("success_missing"))
        multi = _as_int(sess.get("multi_session"))
        dup = _as_int(sess.get("duplicate_turn_rows"))
        if success == 0:
            assertions.append(_assertion("session_turn_complete", "UNKNOWN", "no successful requests"))
        elif missing > 0 or multi > 0 or dup > 0 or success_with_session < success:
            assertions.append(_assertion(
                "session_turn_complete", "FAIL",
                f"success={success} success_with_session={success_with_session} missing={missing} "
                f"multi_session={multi} duplicate_rows={dup}"))
        else:
            assertions.append(_assertion(
                "session_turn_complete", "PASS",
                f"success={success} success_with_session={success_with_session} missing=0 "
                f"multi_session=0 duplicate_rows=0"))

    # 5. idempotency: no duplicate consume rows per (tenant, request, pool)
    if "ledger_summary" in errors or summary is None:
        assertions.append(unknown("idempotency_no_duplicate_consume", "ledger_summary"))
    else:
        dup_keys = _as_int(summary.get("duplicate_keys"))
        if dup_keys > 0:
            assertions.append(_assertion(
                "idempotency_no_duplicate_consume", "FAIL",
                f"duplicate (tenant,request_id,pool) consume groups={dup_keys}"))
        else:
            assertions.append(_assertion(
                "idempotency_no_duplicate_consume", "PASS",
                f"consume_rows={_as_int(summary.get('consume_rows'))} "
                f"consume_requests={_as_int(summary.get('consume_requests'))} duplicate_groups=0"))

    # 6. tenant ledger amounts match credits_charged
    if "ledger_request_alignment" in errors or align is None:
        assertions.append(unknown("tenant_ledger_matches_credits", "ledger_request_alignment"))
    else:
        billable = _as_int(align.get("billable_success"))
        mismatch = _as_int(align.get("tenant_mismatch"))
        if mismatch > 0:
            assertions.append(_assertion(
                "tenant_ledger_matches_credits", "FAIL",
                f"billable_success={billable} tenant_mismatch={mismatch} "
                f"samples={align.get('tenant_mismatch_samples')}"))
        elif billable == 0:
            assertions.append(_assertion(
                "tenant_ledger_matches_credits", "UNKNOWN",
                f"billable_success=0 success_zero_credits={_as_int(align.get('success_zero_credits'))}"))
        else:
            assertions.append(_assertion(
                "tenant_ledger_matches_credits", "PASS",
                f"billable_success={billable} tenant_charge_ok={_as_int(align.get('tenant_charge_ok'))}"))

    # 7. three-tier ledger consistency (adaptive to current settings)
    if "ledger_request_alignment" in errors or align is None:
        assertions.append(unknown("three_tier_ledger_consistency", "ledger_request_alignment"))
    else:
        platform = settings.get("platform") if isinstance(settings, dict) else {}
        if not isinstance(platform, dict):
            platform = {}
        enabled = _as_bool(platform.get("billing.three_tier_deduction_enabled"))
        observe = _as_bool(platform.get("billing.three_tier_observe_only"))
        whitelist = _as_tenant_list(platform.get("billing.three_tier_tenant_whitelist"))
        campaign_tenants = align.get("tenant_ids")
        if not isinstance(campaign_tenants, list):
            campaign_tenants = []
        campaign_tenants = [str(item) for item in campaign_tenants if str(item)]
        if whitelist and campaign_tenants:
            eligible_tenants = [t for t in campaign_tenants if t in whitelist]
            expected_three_tier = bool(eligible_tenants) and len(eligible_tenants) == len(campaign_tenants)
            mixed_whitelist = bool(eligible_tenants) and len(eligible_tenants) != len(campaign_tenants)
        elif whitelist:
            # Backward-compatible inference when tenant_ids is unavailable.
            expected_three_tier = any(t.startswith(TENANT_PREFIX) for t in whitelist)
            mixed_whitelist = False
        else:
            expected_three_tier = True
            mixed_whitelist = False
        billable = _as_int(align.get("billable_success"))
        org_present = _as_int(align.get("org_present"))
        user_present = _as_int(align.get("user_present"))
        org_mismatch = _as_int(align.get("org_mismatch"))
        user_mismatch = _as_int(align.get("user_mismatch"))
        if org_mismatch > 0 or user_mismatch > 0:
            assertions.append(_assertion(
                "three_tier_ledger_consistency", "FAIL",
                f"org_mismatch={org_mismatch} user_mismatch={user_mismatch}"))
        elif mixed_whitelist:
            assertions.append(_assertion(
                "three_tier_ledger_consistency", "UNKNOWN",
                "billing.three_tier_tenant_whitelist covers only part of campaign tenants "
                f"(whitelist={whitelist} tenants={campaign_tenants}); aggregate alignment cannot decide"))
        elif enabled and not observe and expected_three_tier:
            if billable == 0:
                assertions.append(_assertion(
                    "three_tier_ledger_consistency", "UNKNOWN",
                    "three-tier enabled but billable_success=0"))
            elif org_present < billable or user_present < billable:
                assertions.append(_assertion(
                    "three_tier_ledger_consistency", "FAIL",
                    f"three-tier enabled: billable={billable} org_present={org_present} "
                    f"user_present={user_present}"))
            else:
                assertions.append(_assertion(
                    "three_tier_ledger_consistency", "PASS",
                    f"three-tier enabled: billable={billable} org_present={org_present} "
                    f"user_present={user_present}"))
        else:
            reason = (
                "not_whitelisted"
                if bool(whitelist) and not expected_three_tier
                else ("observe_only" if observe else "disabled")
            )
            if org_present > 0 or user_present > 0:
                assertions.append(_assertion(
                    "three_tier_ledger_consistency", "FAIL",
                    f"three-tier expected tenant-only ({reason}) but org_present={org_present} "
                    f"user_present={user_present} whitelist={whitelist}"))
            else:
                assertions.append(_assertion(
                    "three_tier_ledger_consistency", "PASS",
                    f"three-tier tenant-only fallback verified ({reason}): "
                    f"billable={billable} org_present=0 user_present=0 enabled={enabled} "
                    f"observe_only={observe} whitelist={whitelist}"))

    # 8. no ghost bills (consume rows only for successful requests)
    if "ghost_bills" in errors or ghost is None:
        assertions.append(unknown("no_ghost_bills", "ghost_bills"))
    else:
        ghost_bills = _as_int(ghost.get("ghost_bills"))
        raw_failed = ghost.get("failed_billed")
        raw_missing = ghost.get("missing_request_log")
        if raw_failed is None and raw_missing is None:
            failed_billed = ghost_bills
            missing_log = 0
        else:
            failed_billed = _as_int(raw_failed)
            missing_log = _as_int(raw_missing)
        total_bad = failed_billed + missing_log
        if total_bad > 0:
            assertions.append(_assertion(
                "no_ghost_bills", "FAIL",
                f"failed_billed={failed_billed} missing_request_log={missing_log} "
                f"samples={ghost.get('ghost_samples')} "
                f"failed_samples={ghost.get('failed_billed_samples')} "
                f"missing_samples={ghost.get('missing_request_log_samples')}"))
        else:
            assertions.append(_assertion(
                "no_ghost_bills", "PASS",
                f"ledger_requests={_as_int(ghost.get('ledger_requests'))} "
                f"failed_billed=0 missing_request_log=0"))

    # 9. retry queue convergence
    if "retry_queue" in errors or retry is None:
        assertions.append(unknown("retry_queue_converged", "retry_queue"))
    else:
        pending = _as_int(retry.get("pending"))
        failed = _as_int(retry.get("failed"))
        samples = retry.get("failed_samples") or []
        missing_error = [s for s in samples if isinstance(s, str) and s.rstrip().endswith("error=")]
        if pending > 0:
            assertions.append(_assertion(
                "retry_queue_converged", "FAIL",
                f"pending/retrying={pending} total={_as_int(retry.get('total'))}"))
        elif failed > 0 and missing_error:
            assertions.append(_assertion(
                "retry_queue_converged", "FAIL",
                f"failed={failed} without root cause samples={missing_error}"))
        else:
            assertions.append(_assertion(
                "retry_queue_converged", "PASS",
                f"pending=0 failed={failed} completed={_as_int(retry.get('completed'))}"))

    # 10. hot+parent ledger union reconciles with wallet deltas
    if "wallet_now" in errors or wallets is None or "ledger_wallet_deltas" in errors or deltas is None:
        assertions.append(unknown("wallet_delta_reconciles", "ledger_wallet_deltas"))
    elif not wallet_before:
        assertions.append(_assertion("wallet_delta_reconciles", "UNKNOWN",
                                     "wallet_before snapshot missing; rerun campaign with run context"))
    else:
        mismatches: list[str] = []
        checked = 0
        for tier in ("tenants", "orgs", "users"):
            before_map = wallet_before.get(tier, {}) if isinstance(wallet_before, dict) else {}
            after_map = wallets.get(tier, {}) if isinstance(wallets, dict) else {}
            delta_map = deltas.get(tier + "_delta", {}) if isinstance(deltas, dict) else {}
            if not isinstance(before_map, dict):
                before_map = {}
            if not isinstance(after_map, dict):
                after_map = {}
            if not isinstance(delta_map, dict):
                delta_map = {}
            for key in sorted(set(before_map) | set(after_map) | set(delta_map)):
                if key not in after_map:
                    mismatches.append(f"{tier}:{key}:missing_after")
                    continue
                expected = _as_int(before_map.get(key, 0)) + _as_int(delta_map.get(key, 0))
                actual = _as_int(after_map.get(key, 0))
                checked += 1
                if actual != expected:
                    mismatches.append(f"{tier}:{key}:expected={expected}:actual={actual}")
        if mismatches:
            assertions.append(_assertion(
                "wallet_delta_reconciles", "FAIL",
                f"checked={checked} mismatches={len(mismatches)} samples={mismatches[:5]}"))
        else:
            assertions.append(_assertion(
                "wallet_delta_reconciles", "PASS",
                f"checked_wallets={checked} mismatches=0 "
                f"hot_rows={_as_int((summary or {}).get('hot_consume_rows'))} "
                f"parent_rows={_as_int((summary or {}).get('parent_consume_rows'))}"))

    # 11. mock aggregate coverage
    if not mock_totals:
        assertions.append(_assertion("mock_receipt_aggregate", "UNKNOWN", "mock snapshot unavailable"))
    elif req is None:
        assertions.append(unknown("mock_receipt_aggregate", "requests"))
    else:
        mock_total = _as_int(mock_totals.get("requests_total"))
        mock_success = _as_int(mock_totals.get("requests_success"))
        db_success = _as_int(req.get("success"))
        if _as_int(req.get("total")) > 0 and mock_total == 0:
            assertions.append(_assertion(
                "mock_receipt_aggregate", "FAIL",
                f"db has {req.get('total')} requests but mock counters are 0"))
        elif mock_total < db_success:
            assertions.append(_assertion(
                "mock_receipt_aggregate", "FAIL",
                f"mock_total={mock_total} mock_success={mock_success} < db_success={db_success}"))
        else:
            assertions.append(_assertion(
                "mock_receipt_aggregate", "PASS",
                f"mock_total={mock_total} mock_success={mock_success} db_success={db_success} "
                "(aggregate counters only; mock-v3 has no per-request receipt index)"))

    statuses = {a["status"] for a in assertions}
    if "FAIL" in statuses:
        overall = "FAIL"
    elif "UNKNOWN" in statuses:
        overall = "UNKNOWN"
    else:
        overall = "PASS"
    return {
        "status": overall,
        "assertions": assertions,
        "limitations": list(LIMITATIONS),
        "window": snapshot.get("window"),
        "query_errors": errors,
        "data": data,
    }


def plan() -> dict[str, Any]:
    return {
        "campaign_id": "gateway-parallel-high-pressure-20261221",
        "assertion_ids": list(ASSERTION_IDS),
        "queries": list(_QUERIES.keys()),
        "tenant_prefix": TENANT_PREFIX,
        "ledger_sources": ["credit_ledger_hot", "credit_ledger"],
        "limitations": list(LIMITATIONS),
        "plan_only": True,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="L7 reconciliation helpers (read-only)")
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("plan")
    args = parser.parse_args(argv)
    if args.command == "plan":
        print(json.dumps(plan(), ensure_ascii=False, indent=2))
        return 0
    return 1


if __name__ == "__main__":
    raise SystemExit(main())
