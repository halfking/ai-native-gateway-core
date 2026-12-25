# 网关并行高压 campaign 摘要（自动生成）

- 生成时间：2026-12-25T21:54:45Z
- 目标环境：`existing211`
- mode：`full`
- run_id：`20261225T134051-790513000`
- 总体：**FAIL**
- 流量 runner：`FAIL`
- L7 对账：`FAIL`
- runner 总计：total=177173 ok=168636 fail=8537
- mock 总计：requests_total=178853 requests_success=170308 requests_error=8545
- J4 容量/资源曲线：`COLLECTED`（15 步，采样 1643 次）

| 步骤 | scenario | clients | duration_s | total | ok_rate | p95_ms | p99_ms | error_classes | 结论 |
|---|---|---:|---:|---:|---:|---:|---:|---|---|
| 00-L1-healthy | healthy | 20 | 600 | 3233 | 1.0 | 9402.6 | 13406.4 | {} | PASS |
| 01-L2-healthy | healthy | 20 | 600 | 3511 | 1.0 | 8922.6 | 13690.9 | {} | PASS |
| 02-L2-healthy | healthy | 60 | 600 | 4478 | 1.0 | 15925.7 | 25070.2 | {} | PASS |
| 03-L2-healthy | healthy | 150 | 600 | 327 | 0.8838 | 30702.1 | 30958.3 | {"timeout": 38} | FAIL |
| 04-L2-healthy | healthy | 200 | 600 | 219 | 0.0868 | 30968.3 | 30970.4 | {"timeout": 200} | FAIL |
| 05-L3-healthy | healthy | 60 | 1800 | 7323 | 0.9924 | 18530.4 | 28670.4 | {"timeout": 56} | FAIL |
| 06-L4-healthy | healthy | 150 | 7200 | 397 | 0.8186 | 30640.5 | 30790.9 | {"timeout": 72} | FAIL |
| 07-L5-single_provider_500 | single_provider_500 | 150 | 1200 | 286 | 0.8601 | 30922.0 | 30927.9 | {"timeout": 40} | FAIL |
| 08-L5-single_provider_slow | single_provider_slow | 150 | 1200 | 8397 | 0.7578 | 30999.2 | 31005.5 | {"timeout": 2029, "http_499": 5} | FAIL |
| 09-L5-rate_429 | rate_429 | 150 | 1200 | 9493 | 0.9996 | 31825.8 | 40561.8 | {"upstream_blocked": 4} | PASS |
| 10-L5-quota_exhausted | quota_exhausted | 150 | 1200 | 804 | 0.9565 | 29898.6 | 30806.7 | {"timeout": 35} | FAIL |
| 11-L5-all_bad | all_bad | 150 | 1200 | 5424 | 0.0485 | 79362.2 | 114446.4 | {"upstream_blocked": 5146, "gateway_5xx": 2, "timeout": 13} | FAIL |
| 12-L5-broken_stream | broken_stream | 150 | 1200 | 1025 | 0.2829 | 30417.1 | 30854.9 | {"upstream_blocked": 675, "timeout": 60} | FAIL |
| 13-L5-recovery | recovery | 150 | 1200 | 169 | 0.0533 | 13526.9 | 14065.4 | {"upstream_blocked": 160} | FAIL |
| 14-L6-soak_mixed | soak_mixed | 60 | 21600 | 132087 | 1.0 | 20785.4 | 32666.5 | {"gateway_5xx": 2} | PASS |
| 15-L7-converge | converge | 0 | 60 | - | - | - | - | - | FAIL |

## L5 故障注入 / 恢复证据

| 步骤 | scenario | 证据结论 | 检查 |
|---|---|---|---|
| 00-L1-healthy | healthy | PASS | recovery_all_ports_serving=PASS:ports_serving=12/12 |
| 01-L2-healthy | healthy | PASS | recovery_all_ports_serving=PASS:ports_serving=12/12 |
| 02-L2-healthy | healthy | PASS | recovery_all_ports_serving=PASS:ports_serving=12/12 |
| 03-L2-healthy | healthy | PASS | recovery_all_ports_serving=PASS:ports_serving=12/12 |
| 04-L2-healthy | healthy | PASS | recovery_all_ports_serving=PASS:ports_serving=12/12 |
| 05-L3-healthy | healthy | PASS | recovery_all_ports_serving=PASS:ports_serving=12/12 |
| 06-L4-healthy | healthy | PASS | recovery_all_ports_serving=PASS:ports_serving=12/12 |
| 07-L5-single_provider_500 | single_provider_500 | PASS | injection_flaky=PASS:role=flaky mode=server_error ports=[19088, 19089] requests=62 errors=35 |
| 08-L5-single_provider_slow | single_provider_slow | PASS | injection_slow=PASS:role=slow mode=slow ports=[19084, 19085] requests=1380 errors=0 |
| 09-L5-rate_429 | rate_429 | PASS | injection_rate=PASS:role=rate mode=rate_limited ports=[19086] requests=51 errors=51 |
| 10-L5-quota_exhausted | quota_exhausted | PASS | injection_quota=PASS:role=quota mode=healthy ports=[19087] requests=19 errors=17 |
| 11-L5-all_bad | all_bad | PASS | injection_all=PASS:role=all mode=connection_refused ports=[19080, 19081, 19082, 19083, 19084, 19085, 19086, 19087, 19088, 19089, 19090, 19091] requests=6019 errors=6019 |
| 12-L5-broken_stream | broken_stream | FAIL | injection_flaky=FAIL:role=flaky mode=broken_stream ports=[19088, 19089] requests=0 errors=0 issues=['19088:no_requests', '19088:no_error_responses', '19089:no_requests', '19089:no_error_responses'] |
| 13-L5-recovery | recovery | FAIL | recovery_all_ports_serving=FAIL:ports_serving=4/12 missing=['19080:total=0:mode=healthy', '19081:total=0:mode=healthy', '19083:total=0:mode=healthy', '19085:total=0:mode=healthy', '19086:total=0:mode=healthy', '19088:total=0:mode=healthy', '19089:total=0:mode=healthy', '19091:total=0:mode=healthy'] |

## 资源采样（J4/H2）

| 步骤 | 样本 | gateway_cpu_max% | gateway_rss_max_MiB | goroutines_max | fds_max | pg_conn_max | redis_mem_max_MiB | wal_event_max |
|---|---:|---:|---:|---:|---:|---:|---:|---|
| 00-L1-healthy | 35 | 645.84 | 551.8 | 1408.0 | 590.0 | 39.0 | 2755.58 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 01-L2-healthy | 36 | 549.9 | 572.91 | 1349.0 | 531.0 | 36.0 | 2762.75 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 02-L2-healthy | 35 | 2203.79 | 628.7 | 1615.0 | 580.0 | 35.0 | 2772.99 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 03-L2-healthy | 4 | 2495.33 | 659.1 | 2017.0 | 759.0 | 33.0 | 2785.28 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 04-L2-healthy | 3 | 2222.37 | 696.9 | 2234.0 | 893.0 | 32.0 | 2778.11 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 05-L3-healthy | 67 | 2269.38 | 677.5 | 1537.0 | 670.0 | 36.0 | 2793.47 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 06-L4-healthy | 5 | 2107.89 | 796.2 | 1920.0 | 873.0 | 34.0 | 2771.97 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 07-L5-single_provider_500 | 4 | 2270.93 | 724.5 | 2036.0 | 866.0 | 35.0 | 2779.14 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 08-L5-single_provider_slow | 71 | 2000.26 | 790.6 | 2041.0 | 902.0 | 36.0 | 2809.86 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 09-L5-rate_429 | 70 | 1981.07 | 867.0 | 2090.0 | 875.0 | 37.0 | 2806.78 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 10-L5-quota_exhausted | 7 | 1823.37 | 774.3 | 2004.0 | 872.0 | 36.0 | 2789.38 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 11-L5-all_bad | 58 | 2083.25 | 866.2 | 1960.0 | 875.0 | 39.0 | 2808.83 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 12-L5-broken_stream | 8 | 2132.32 | 850.4 | 1833.0 | 788.0 | 45.0 | 2816.0 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 13-L5-recovery | 1 | 1726.2 | 727.8 | 1457.0 | - | 33.0 | 2722.82 | - |
| 14-L6-soak_mixed | 1239 | 2105.78 | 964.0 | 1660.0 | 654.0 | 61.0 | 2900.99 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |

## L1–L7 阶段判定

| 阶段 | 状态 | 说明 |
|---|---|---|
| L1 | PASS | 00-L1-healthy=PASS |
| L2 | FAIL | 01-L2-healthy=PASS, 02-L2-healthy=PASS, 03-L2-healthy=FAIL, 04-L2-healthy=FAIL |
| L3 | FAIL | 05-L3-healthy=FAIL |
| L4 | FAIL | 06-L4-healthy=FAIL |
| L5 | FAIL | 07-L5-single_provider_500=FAIL, 08-L5-single_provider_slow=FAIL, 09-L5-rate_429=PASS, 10-L5-quota_exhausted=FAIL, 11-L5-all_bad=FAIL, 12-L5-broken_stream=FAIL, 13-L5-recovery=FAIL |
| L6 | PASS | 14-L6-soak_mixed=PASS |
| L7 | FAIL | L7 对账状态 FAIL |

## L7 对账

- 对账状态：**FAIL**
- 断言计数：`PASS=9` `FAIL=2` `UNKNOWN=0`
- 窗口：`2026-12-25T13:40:51Z` → `2026-12-25T21:54:19Z`

| 断言 | 状态 | 证据 |
|---|---|---|
| request_log_presence | PASS | db_total=177166 db_success=169187 runner_total=177173 runner_ok=168636 |
| request_log_key_coverage | FAIL | total=177166 client_request_id_present=177165 campaign_prefixed=177165 |
| request_log_runner_accounting | PASS | db_success=169187 runner_ok=168636 diff=551 tolerance=3372 |
| session_turn_complete | PASS | success=169187 success_with_session=169187 missing=0 multi_session=0 duplicate_rows=0 |
| idempotency_no_duplicate_consume | PASS | consume_rows=168671 consume_requests=168671 duplicate_groups=0 |
| tenant_ledger_matches_credits | PASS | billable_success=168667 tenant_charge_ok=168667 |
| three_tier_ledger_consistency | PASS | three-tier tenant-only fallback verified (not_whitelisted): billable=168667 org_present=0 user_present=0 enabled=True observe_only=False whitelist=['quota-e2e-20261216'] |
| no_ghost_bills | FAIL | failed_billed=0 missing_request_log=4 samples=['1b965acd3bb49162ca64899137a28a26', '5b4249406b25060b638851d1b2b3c262', '9dc9e97f7b157c857666f666b1b6c94e', 'ccea528421e6d068ed5a8a64d8c82fab'] failed_samples=[] missing_samples=['1b965acd3bb49162ca64899137a28a26', '5b4249406b25060b638851d1b2b3c262', '9dc9e97f7b157c857666f666b1b6c94e', 'ccea528421e6d068ed5a8a64d8c82fab'] |
| retry_queue_converged | PASS | pending=0 failed=0 completed=37 |
| wallet_delta_reconciles | PASS | checked_wallets=39 mismatches=0 hot_rows=168671 parent_rows=0 |
| mock_receipt_aggregate | PASS | mock_total=178853 mock_success=170308 db_success=169187 (aggregate counters only; mock-v3 has no per-request receipt index) |

### 对账限制

- mock-v3 只暴露聚合计数器，没有逐请求回执索引；mock 断言只能做聚合覆盖，不能逐个 request ID 对齐。
- J4 资源曲线（CPU/RSS/goroutine/FD/PG 连接池/Redis memory）在 existing211 模式由 campaign_ctl 资源采样器采集（若采集失败或隔离模式则容量结论保持 UNKNOWN）。
- I4 的回落分支矩阵（开关关/observe-only/白名单/组织黑名单/缺钱包）未逐场景独立采样；三层断言按 platform settings 与 billing.three_tier_tenant_whitelist 判定 campaign 租户的期望口径。

## 结论边界

- 流量结论来自 runner 侧汇总；账务/会话结论来自目标网关库只读对账（PASS/FAIL/UNKNOWN 分开签署）。
- mock-v3 只提供聚合计数器，不能逐 request ID 对账；J4 资源曲线由 existing211 资源采样器采集（见上表），容量结论需按 J4 阈值另行判定。
- 测试数据保留：现有 211 网关库中保留 campaign 前缀数据（`gwload-*` 租户/组织/用户/钱包、`gwload-mock-*` provider/credential/model offer、60 把 campaign API key）；本轮未删除。
