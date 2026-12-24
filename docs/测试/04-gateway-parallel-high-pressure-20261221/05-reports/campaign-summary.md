# 网关并行高压 campaign 摘要（自动生成）

- 生成时间：2026-12-24T16:56:12Z
- 目标环境：`existing211`
- mode：`full`
- run_id：`20261224T102130-416952000`
- 总体：**FAIL**
- 流量 runner：`FAIL`
- L7 对账：`FAIL`
- runner 总计：total=299032 ok=295079 fail=3953
- mock 总计：requests_total=280660 requests_success=279096 requests_error=1564
- J4 容量/资源曲线：`COLLECTED`（15 步，采样 1289 次）

| 步骤 | scenario | clients | duration_s | total | ok_rate | p95_ms | p99_ms | error_classes | 结论 |
|---|---|---:|---:|---:|---:|---:|---:|---|---|
| 00-L1-healthy | healthy | 20 | 600 | 7136 | 1.0 | 2132.0 | 2553.8 | {} | PASS |
| 01-L2-healthy | healthy | 20 | 600 | 7129 | 1.0 | 2200.2 | 2590.5 | {} | PASS |
| 02-L2-healthy | healthy | 60 | 600 | 10827 | 1.0 | 5002.3 | 7458.1 | {} | PASS |
| 03-L2-healthy | healthy | 150 | 600 | 12074 | 1.0 | 11384.8 | 13415.3 | {} | PASS |
| 04-L2-healthy | healthy | 200 | 600 | 11874 | 1.0 | 14885.6 | 17189.7 | {} | PASS |
| 05-L3-healthy | healthy | 60 | 1800 | 30523 | 1.0 | 5198.4 | 7219.3 | {} | PASS |
| 06-L4-healthy | healthy | 150 | 7200 | 3414 | 0.9786 | 19826.8 | 30605.6 | {"timeout": 73} | FAIL |
| 07-L5-single_provider_500 | single_provider_500 | 150 | 1200 | 18424 | 1.0 | 15025.7 | 18416.8 | {} | PASS |
| 08-L5-single_provider_slow | single_provider_slow | 150 | 1200 | 18207 | 0.9573 | 29536.0 | 30789.6 | {"timeout": 777} | PASS |
| 09-L5-rate_429 | rate_429 | 150 | 1200 | 17714 | 0.9934 | 14549.1 | 23729.5 | {"timeout": 117} | FAIL |
| 10-L5-quota_exhausted | quota_exhausted | 150 | 1200 | 18107 | 0.9997 | 15880.4 | 20550.2 | {"timeout": 6} | FAIL |
| 11-L5-all_bad | all_bad | 150 | 1200 | 169 | 0.0 | 30851.5 | 30892.0 | {"timeout": 150, "upstream_blocked": 19} | FAIL |
| 12-L5-broken_stream | broken_stream | 150 | 1200 | 15813 | 0.8358 | 19405.1 | 23462.3 | {"upstream_blocked": 2594, "timeout": 3} | FAIL |
| 13-L5-recovery | recovery | 150 | 1200 | 9581 | 0.9842 | 19744.2 | 30339.0 | {"timeout": 151} | FAIL |
| 14-L6-soak_mixed | soak_mixed | 60 | 21600 | 118040 | 0.9995 | 9402.4 | 12931.9 | {"timeout": 63} | FAIL |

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
| 07-L5-single_provider_500 | single_provider_500 | PASS | injection_flaky=PASS:role=flaky mode=server_error ports=[19088, 19089] requests=1199 errors=591 |
| 08-L5-single_provider_slow | single_provider_slow | PASS | injection_slow=PASS:role=slow mode=slow ports=[19084, 19085] requests=3151 errors=0 |
| 09-L5-rate_429 | rate_429 | UNKNOWN |  |
| 10-L5-quota_exhausted | quota_exhausted | PASS | injection_quota=PASS:role=quota mode=healthy ports=[19087] requests=98 errors=93 |
| 11-L5-all_bad | all_bad | UNKNOWN |  |
| 12-L5-broken_stream | broken_stream | PASS | injection_flaky=PASS:role=flaky mode=broken_stream ports=[19088, 19089] requests=510 errors=510 |
| 13-L5-recovery | recovery | PASS | recovery_all_ports_serving=PASS:ports_serving=12/12 |

## 资源采样（J4/H2）

| 步骤 | 样本 | gateway_cpu_max% | gateway_rss_max_MiB | goroutines_max | fds_max | pg_conn_max | redis_mem_max_MiB | wal_event_max |
|---|---:|---:|---:|---:|---:|---:|---:|---|
| 00-L1-healthy | 35 | 921.59 | 671.9 | 1355.0 | 460.0 | 54.0 | 1939.46 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 01-L2-healthy | 35 | 759.52 | 785.51 | 1349.0 | 456.0 | 52.0 | 2009.09 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 02-L2-healthy | 35 | 1906.68 | 933.2 | 1781.0 | 631.0 | 51.0 | 2076.67 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 03-L2-healthy | 34 | 2375.37 | 1054.24 | 2211.0 | 837.0 | 51.0 | 2122.75 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 04-L2-healthy | 35 | 2181.02 | 1164.89 | 2398.0 | 948.0 | 52.0 | 2183.17 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 05-L3-healthy | 103 | 1512.22 | 1004.0 | 1657.0 | 683.0 | 52.0 | 2353.15 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 06-L4-healthy | 13 | 1771.03 | 1041.41 | 2141.0 | 815.0 | 53.0 | 2409.47 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 07-L5-single_provider_500 | 69 | 2347.11 | 1046.53 | 2126.0 | 835.0 | 55.0 | 2476.03 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 08-L5-single_provider_slow | 71 | 2263.18 | 1077.25 | 2158.0 | 844.0 | 54.0 | 2589.7 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 09-L5-rate_429 | 66 | 2297.24 | 1154.05 | 2096.0 | 878.0 | 56.0 | 2681.86 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 10-L5-quota_exhausted | 65 | 1538.88 | 994.8 | 2134.0 | 837.0 | 54.0 | 2784.26 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 11-L5-all_bad | 2 | 203.05 | 981.9 | 1796.0 | 809.0 | 48.0 | 2672.64 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 12-L5-broken_stream | 69 | 2515.99 | 1091.58 | 2031.0 | 847.0 | 56.0 | 2849.79 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 13-L5-recovery | 49 | 1960.74 | 1100.8 | 2055.0 | 856.0 | 57.0 | 2895.87 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 14-L6-soak_mixed | 608 | 1388.66 | 1143.06 | 1638.0 | 652.0 | 58.0 | 3411.97 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |

## L1–L7 阶段判定

| 阶段 | 状态 | 说明 |
|---|---|---|
| L1 | PASS | 00-L1-healthy=PASS |
| L2 | PASS | 01-L2-healthy=PASS, 02-L2-healthy=PASS, 03-L2-healthy=PASS, 04-L2-healthy=PASS |
| L3 | PASS | 05-L3-healthy=PASS |
| L4 | FAIL | 06-L4-healthy=FAIL |
| L5 | FAIL | 07-L5-single_provider_500=PASS, 08-L5-single_provider_slow=PASS, 09-L5-rate_429=FAIL, 10-L5-quota_exhausted=FAIL, 11-L5-all_bad=FAIL, 12-L5-broken_stream=FAIL, 13-L5-recovery=FAIL |
| L6 | FAIL | 14-L6-soak_mixed=FAIL |
| L7 | FAIL | L7 对账状态 FAIL |

## L7 对账

- 对账状态：**FAIL**
- 断言计数：`PASS=8` `FAIL=2` `UNKNOWN=1`
- 窗口：`2026-12-24T10:21:30Z` → `2026-12-24T16:47:11Z`

| 断言 | 状态 | 证据 |
|---|---|---|
| request_log_presence | PASS | db_total=298733 db_success=295307 runner_total=299032 runner_ok=295079 |
| request_log_key_coverage | PASS | total=298733 client_request_id_present=298733 campaign_prefixed=298733 |
| request_log_runner_accounting | PASS | db_success=295307 runner_ok=295079 diff=228 tolerance=5901 |
| session_turn_complete | PASS | success=295307 success_with_session=295307 missing=0 multi_session=0 duplicate_rows=0 |
| idempotency_no_duplicate_consume | PASS | consume_rows=295522 consume_requests=295522 duplicate_groups=0 |
| tenant_ledger_matches_credits | PASS | billable_success=295264 tenant_charge_ok=295264 |
| three_tier_ledger_consistency | PASS | three-tier tenant-only fallback verified (not_whitelisted): billable=295264 org_present=0 user_present=0 enabled=True observe_only=False whitelist=['quota-e2e-20261216'] |
| no_ghost_bills | FAIL | failed_billed=0 missing_request_log=258 samples=['018bf4b9e22bcec50345b65f3642f627', '02bf84f47fbef44a9678d12952480cd2', '0332ef017c954578d978d461c14e7b2a', '048e9ee77c1af8880573950264b9418b', '0507aac9e08a2869caf374b9c52eb968'] failed_samples=[] missing_samples=['018bf4b9e22bcec50345b65f3642f627', '02bf84f47fbef44a9678d12952480cd2', '0332ef017c954578d978d461c14e7b2a', '048e9ee77c1af8880573950264b9418b', '0507aac9e08a2869caf374b9c52eb968'] |
| retry_queue_converged | PASS | pending=0 failed=0 completed=5 |
| wallet_delta_reconciles | UNKNOWN | wallet_before snapshot missing; rerun campaign with run context |
| mock_receipt_aggregate | FAIL | mock_total=280660 mock_success=279096 < db_success=295307 |

### 对账限制

- mock-v3 只暴露聚合计数器，没有逐请求回执索引；mock 断言只能做聚合覆盖，不能逐个 request ID 对齐。
- J4 资源曲线（CPU/RSS/goroutine/FD/PG 连接池/Redis memory）在 existing211 模式由 campaign_ctl 资源采样器采集（若采集失败或隔离模式则容量结论保持 UNKNOWN）。
- I4 的回落分支矩阵（开关关/observe-only/白名单/组织黑名单/缺钱包）未逐场景独立采样；三层断言按 platform settings 与 billing.three_tier_tenant_whitelist 判定 campaign 租户的期望口径。

## 结论边界

- 流量结论来自 runner 侧汇总；账务/会话结论来自目标网关库只读对账（PASS/FAIL/UNKNOWN 分开签署）。
- mock-v3 只提供聚合计数器，不能逐 request ID 对账；J4 资源曲线由 existing211 资源采样器采集（见上表），容量结论需按 J4 阈值另行判定。
- 测试数据保留：现有 211 网关库中保留 campaign 前缀数据（`gwload-*` 租户/组织/用户/钱包、`gwload-mock-*` provider/credential/model offer、60 把 campaign API key）；本轮未删除。
