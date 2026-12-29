# 网关并行高压 campaign 摘要（自动生成）

- 生成时间：2026-12-29T02:58:54Z
- 目标环境：`existing211`
- mode：`full`
- run_id：`20261228T175246-879342000`
- 总体：**FAIL**
- 流量 runner：`FAIL`
- L7 对账：`FAIL`
- runner 总计：total=420302 ok=417720 fail=2582
- mock 总计：requests_total=426291 requests_success=419011 requests_error=7280
- J4 容量/资源曲线：`COLLECTED`（15 步，采样 1828 次）

| 步骤 | scenario | clients | duration_s | total | ok_rate | p95_ms | p99_ms | error_classes | 结论 |
|---|---|---:|---:|---:|---:|---:|---:|---|---|
| 00-L1-healthy | healthy | 20 | 600 | 6451 | 1.0 | 2787.3 | 3664.5 | {} | PASS |
| 01-L2-healthy | healthy | 20 | 600 | 9099 | 1.0 | 2345.0 | 2996.1 | {} | PASS |
| 02-L2-healthy | healthy | 60 | 600 | 9812 | 1.0 | 5909.1 | 7221.2 | {} | PASS |
| 03-L2-healthy | healthy | 150 | 600 | 8508 | 1.0 | 16654.9 | 18982.8 | {} | PASS |
| 04-L2-healthy | healthy | 200 | 600 | 9507 | 1.0 | 20030.9 | 22911.6 | {} | PASS |
| 05-L3-healthy | healthy | 60 | 1800 | 27229 | 1.0 | 6213.6 | 8401.5 | {} | PASS |
| 06-L4-healthy | healthy | 150 | 7200 | 45083 | 0.9985 | 14385.1 | 17709.2 | {"timeout": 66} | FAIL |
| 07-L5-single_provider_500 | single_provider_500 | 150 | 1200 | 16211 | 0.9981 | 17635.2 | 23485.5 | {"timeout": 30} | FAIL |
| 08-L5-single_provider_slow | single_provider_slow | 150 | 1200 | 16971 | 0.9483 | 30084.7 | 30844.2 | {"timeout": 877} | PASS |
| 09-L5-rate_429 | rate_429 | 150 | 1200 | 17680 | 1.0 | 16091.6 | 22225.3 | {} | PASS |
| 10-L5-quota_exhausted | quota_exhausted | 150 | 1200 | 17272 | 1.0 | 15877.2 | 19504.6 | {} | PASS |
| 11-L5-all_bad | all_bad | 150 | 1200 | 1563 | 0.0832 | 104162.2 | 150249.7 | {"upstream_blocked": 1409, "timeout": 24} | FAIL |
| 12-L5-broken_stream | broken_stream | 150 | 1200 | 460 | 0.7457 | 30583.1 | 30976.5 | {"upstream_blocked": 50, "timeout": 67} | FAIL |
| 13-L5-recovery | recovery | 150 | 1200 | 16713 | 1.0 | 16890.4 | 20915.0 | {} | PASS |
| 14-L6-soak_mixed | soak_mixed | 60 | 21600 | 217743 | 0.9997 | 9082.2 | 13771.2 | {"network_error": 59} | FAIL |

## 步骤失败/中断详情

- `00-L1-healthy`: active gateway slot switched during step
- `14-L6-soak_mixed`: active 211 gateway discovery failed after step: CampaignGuardError: no healthy existing 211 gateway port among 8781/8783/8784 (checked=8783:7,8781:7,8784:7) [failure_class=infra_slot_switch]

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
| 07-L5-single_provider_500 | single_provider_500 | PASS | injection_flaky=PASS:role=flaky mode=server_error ports=[19088, 19089] requests=859 errors=436 |
| 08-L5-single_provider_slow | single_provider_slow | PASS | injection_slow=PASS:role=slow mode=slow ports=[19084, 19085] requests=2881 errors=0 |
| 09-L5-rate_429 | rate_429 | PASS | injection_rate=PASS:role=rate mode=rate_limited ports=[19086] requests=265 errors=265 |
| 10-L5-quota_exhausted | quota_exhausted | PASS | injection_quota=PASS:role=quota mode=healthy ports=[19087] requests=57 errors=53 |
| 11-L5-all_bad | all_bad | PASS | injection_all=PASS:role=all mode=connection_refused ports=[19080, 19081, 19082, 19083, 19084, 19085, 19086, 19087, 19088, 19089, 19090, 19091] requests=3542 errors=3542 |
| 12-L5-broken_stream | broken_stream | FAIL | injection_flaky=FAIL:role=flaky mode=broken_stream ports=[19088, 19089] requests=1 errors=1 issues=['19088:no_requests', '19088:no_error_responses'] |
| 13-L5-recovery | recovery | PASS | recovery_all_ports_serving=PASS:ports_serving=12/12 |

## 资源采样（J4/H2）

| 步骤 | 样本 | gateway_cpu_max% | gateway_rss_max_MiB | goroutines_max | fds_max | pg_conn_max | redis_mem_max_MiB | wal_event_max |
|---|---:|---:|---:|---:|---:|---:|---:|---|
| 00-L1-healthy | 34 | 703.02 | 733.7 | 1449.0 | 543.0 | 58.0 | 2291.71 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 01-L2-healthy | 35 | 905.79 | 708.5 | 1531.0 | 478.0 | 58.0 | 2290.69 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 02-L2-healthy | 35 | 1016.54 | 739.8 | 1606.0 | 575.0 | 36.0 | 2316.29 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 03-L2-healthy | 35 | 1979.33 | 993.0 | 2109.0 | 820.0 | 36.0 | 2351.1 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 04-L2-healthy | 35 | 2424.62 | 1002.0 | 2294.0 | 920.0 | 38.0 | 2352.13 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 05-L3-healthy | 105 | 1017.78 | 879.2 | 1605.0 | 629.0 | 39.0 | 2459.65 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 06-L4-healthy | 168 | 2486.33 | 859.9 | 2028.0 | 769.0 | 39.0 | 2594.82 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 07-L5-single_provider_500 | 69 | 2574.44 | 866.4 | 2026.0 | 779.0 | 40.0 | 2620.42 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 08-L5-single_provider_slow | 71 | 2756.35 | 910.6 | 2109.0 | 801.0 | 41.0 | 2672.64 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 09-L5-rate_429 | 70 | 2158.97 | 909.5 | 2002.0 | 801.0 | 38.0 | 2693.12 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 10-L5-quota_exhausted | 70 | 1962.83 | 923.0 | 2134.0 | 845.0 | 38.0 | 2748.42 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 11-L5-all_bad | 28 | 2561.54 | 966.8 | 2029.0 | 892.0 | 56.0 | 2728.96 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 12-L5-broken_stream | 4 | 2384.07 | 999.6 | 1922.0 | 881.0 | 43.0 | 2699.26 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 13-L5-recovery | 70 | 2500.04 | 978.5 | 2281.0 | 1004.0 | 41.0 | 2781.18 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 14-L6-soak_mixed | 999 | 1990.82 | 1069.06 | 1628.0 | 708.0 | 46.0 | 3131.39 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |

## L1–L7 阶段判定

| 阶段 | 状态 | 说明 |
|---|---|---|
| L1 | PASS | 00-L1-healthy=PASS |
| L2 | PASS | 01-L2-healthy=PASS, 02-L2-healthy=PASS, 03-L2-healthy=PASS, 04-L2-healthy=PASS |
| L3 | PASS | 05-L3-healthy=PASS |
| L4 | FAIL | 06-L4-healthy=FAIL |
| L5 | FAIL | 07-L5-single_provider_500=FAIL, 08-L5-single_provider_slow=PASS, 09-L5-rate_429=PASS, 10-L5-quota_exhausted=PASS, 11-L5-all_bad=FAIL, 12-L5-broken_stream=FAIL, 13-L5-recovery=PASS |
| L6 | FAIL | 14-L6-soak_mixed=FAIL |
| L7 | FAIL | L7 对账状态 FAIL |

## L7 对账

- 对账状态：**FAIL**
- 断言计数：`PASS=10` `FAIL=1` `UNKNOWN=0`
- 窗口：`2026-12-28T17:52:46Z` → `2026-12-29T02:58:25Z`

| 断言 | 状态 | 证据 |
|---|---|---|
| request_log_presence | PASS | db_total=419415 db_success=417143 runner_total=420302 runner_ok=417720 |
| request_log_key_coverage | PASS | total=419415 client_request_id_present=419415 campaign_prefixed=419415 |
| request_log_runner_accounting | PASS | db_success=417143 runner_ok=417720 diff=577 tolerance=8354 |
| session_turn_complete | PASS | success=417143 success_with_session=417143 missing=0 multi_session=0 duplicate_rows=0 |
| idempotency_no_duplicate_consume | PASS | consume_rows=417937 consume_requests=417937 duplicate_groups=0 |
| tenant_ledger_matches_credits | PASS | billable_success=417109 tenant_charge_ok=417109 |
| three_tier_ledger_consistency | PASS | three-tier tenant-only fallback verified (not_whitelisted): billable=417109 org_present=0 user_present=0 enabled=True observe_only=False whitelist=['quota-e2e-20261216'] |
| no_ghost_bills | FAIL | failed_billed=0 missing_request_log=828 samples=['0009b9b031cbe7a27d5685592712a910', '005337a55d39b13130625d6c41bd1575', '01109a6dbe7788b1454404a4369a86a2', '011d8efd53e98ef0180d9db105466df6', '013fa4a5031c8725e8d5ec3d4656932b'] failed_samples=[] missing_samples=['0009b9b031cbe7a27d5685592712a910', '005337a55d39b13130625d6c41bd1575', '01109a6dbe7788b1454404a4369a86a2', '011d8efd53e98ef0180d9db105466df6', '013fa4a5031c8725e8d5ec3d4656932b'] |
| retry_queue_converged | PASS | pending=0 failed=0 completed=0 |
| wallet_delta_reconciles | PASS | checked_wallets=39 mismatches=0 hot_rows=408474 parent_rows=9463 |
| mock_receipt_aggregate | PASS | mock_total=426291 mock_success=419011 db_success=417143 (aggregate counters only; mock-v3 has no per-request receipt index) |

### 对账限制

- mock-v3 只暴露聚合计数器，没有逐请求回执索引；mock 断言只能做聚合覆盖，不能逐个 request ID 对齐。
- J4 资源曲线（CPU/RSS/goroutine/FD/PG 连接池/Redis memory）在 existing211 模式由 campaign_ctl 资源采样器采集（若采集失败或隔离模式则容量结论保持 UNKNOWN）。
- I4 的回落分支矩阵（开关关/observe-only/白名单/组织黑名单/缺钱包）未逐场景独立采样；三层断言按 platform settings 与 billing.three_tier_tenant_whitelist 判定 campaign 租户的期望口径。

## 结论边界

- 流量结论来自 runner 侧汇总；账务/会话结论来自目标网关库只读对账（PASS/FAIL/UNKNOWN 分开签署）。
- mock-v3 只提供聚合计数器，不能逐 request ID 对账；J4 资源曲线由 existing211 资源采样器采集（见上表），容量结论需按 J4 阈值另行判定。
- 测试数据保留：现有 211 网关库中保留 campaign 前缀数据（`gwload-*` 租户/组织/用户/钱包、`gwload-mock-*` provider/credential/model offer、60 把 campaign API key）；本轮未删除。
