# 网关并行高压 campaign 摘要（自动生成）

- 生成时间：2026-12-24T08:41:06Z
- 目标环境：`existing211`
- mode：`smoke`
- run_id：`20261224T083845-994763000`
- 总体：**FAIL**
- 流量 runner：`FAIL`
- L7 对账：`FAIL`
- runner 总计：total=1536 ok=1536 fail=0
- mock 总计：requests_total=1567 requests_success=1539 requests_error=28
- J4 容量/资源曲线：`COLLECTED`（3 步，采样 9 次）

| 步骤 | scenario | clients | duration_s | total | ok_rate | p95_ms | p99_ms | error_classes | 结论 |
|---|---|---:|---:|---:|---:|---:|---:|---|---|
| 00-L1-healthy | healthy | 20 | 60 | 801 | 1.0 | 1813.2 | 2351.3 | {} | PASS |
| 01-L1-fault_500_recovery | fault_500_recovery | 20 | 30 | 342 | 1.0 | 6901.5 | 8245.2 | {} | PASS |
| 02-L1-recovery_healthy | recovery_healthy | 20 | 30 | 393 | 1.0 | 1886.1 | 2058.7 | {} | FAIL |

## L5 故障注入 / 恢复证据

| 步骤 | scenario | 证据结论 | 检查 |
|---|---|---|---|
| 00-L1-healthy | healthy | PASS | recovery_all_ports_serving=PASS:ports_serving=12/12 |
| 01-L1-fault_500_recovery | fault_500_recovery | PASS | injection_flaky=PASS:role=flaky mode=server_error ports=[19088, 19089] requests=45 errors=28 |
| 02-L1-recovery_healthy | recovery_healthy | FAIL | recovery_all_ports_serving=FAIL:ports_serving=11/12 missing=['19089:total=0:mode=healthy'] |

## 资源采样（J4/H2）

| 步骤 | 样本 | gateway_cpu_max% | gateway_rss_max_MiB | goroutines_max | fds_max | pg_conn_max | redis_mem_max_MiB | wal_event_max |
|---|---:|---:|---:|---:|---:|---:|---:|---|
| 00-L1-healthy | 4 | 399.65 | 502.41 | 1352.0 | 443.0 | 53.0 | 1641.47 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 01-L1-fault_500_recovery | 3 | 303.7 | 527.4 | 1352.0 | 454.0 | 49.0 | 1615.87 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 02-L1-recovery_healthy | 2 | 480.66 | 502.3 | 1332.0 | 457.0 | 50.0 | 1667.07 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |

## L7 对账

- 对账状态：**FAIL**
- 断言计数：`PASS=7` `FAIL=1` `UNKNOWN=3`
- 窗口：`2026-12-22T06:40:00Z` → `2026-12-22T09:08:08Z`

| 断言 | 状态 | 证据 |
|---|---|---|
| request_log_presence | PASS | db_total=150246 db_success=150246 |
| request_log_key_coverage | PASS | total=150246 client_request_id_present=150246 campaign_prefixed=150246 |
| request_log_runner_accounting | UNKNOWN | runner totals unavailable |
| session_turn_complete | PASS | success=150246 success_with_session=150246 missing=0 multi_session=0 duplicate_rows=0 |
| idempotency_no_duplicate_consume | PASS | consume_rows=150272 consume_requests=150272 duplicate_groups=0 |
| tenant_ledger_matches_credits | PASS | billable_success=150239 tenant_charge_ok=150239 |
| three_tier_ledger_consistency | PASS | three-tier tenant-only fallback verified (not_whitelisted): billable=150239 org_present=0 user_present=0 enabled=True observe_only=False whitelist=['quota-e2e-20261216'] |
| no_ghost_bills | FAIL | failed_billed=0 missing_request_log=33 samples=['009b1d2fdd01bdec7156899bcd22a1bf', '06772c9d0db79d9779711a58322328b9', '0bfaa9aff91be3ba3fb3313f3c5c8552', '0ecad0ebd80f18e154907f54180856d8', '1b80f5620fa749621464fbf79998ff27'] failed_samples=[] missing_samples=['009b1d2fdd01bdec7156899bcd22a1bf', '06772c9d0db79d9779711a58322328b9', '0bfaa9aff91be3ba3fb3313f3c5c8552', '0ecad0ebd80f18e154907f54180856d8', '1b80f5620fa749621464fbf79998ff27'] |
| retry_queue_converged | PASS | pending=0 failed=0 completed=0 |
| wallet_delta_reconciles | UNKNOWN | wallet_before snapshot missing; rerun campaign with run context |
| mock_receipt_aggregate | UNKNOWN | mock snapshot unavailable |

### 对账限制

- mock-v3 只暴露聚合计数器，没有逐请求回执索引；mock 断言只能做聚合覆盖，不能逐个 request ID 对齐。
- J4 资源曲线（CPU/RSS/goroutine/FD/PG 连接池/Redis memory）在 existing211 模式由 campaign_ctl 资源采样器采集（若采集失败或隔离模式则容量结论保持 UNKNOWN）。
- I4 的回落分支矩阵（开关关/observe-only/白名单/组织黑名单/缺钱包）未逐场景独立采样；三层断言按 platform settings 与 billing.three_tier_tenant_whitelist 判定 campaign 租户的期望口径。

## 结论边界

- 流量结论来自 runner 侧汇总；账务/会话结论来自目标网关库只读对账（PASS/FAIL/UNKNOWN 分开签署）。
- mock-v3 只提供聚合计数器，不能逐 request ID 对账；J4 资源曲线由 existing211 资源采样器采集（见上表），容量结论需按 J4 阈值另行判定。
- 测试数据保留：现有 211 网关库中保留 campaign 前缀数据（`gwload-*` 租户/组织/用户/钱包、`gwload-mock-*` provider/credential/model offer、60 把 campaign API key）；本轮未删除。
