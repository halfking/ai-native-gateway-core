# 网关并行高压 campaign 摘要（自动生成）

- 生成时间：2026-12-24T08:45:59Z
- 目标环境：`existing211`
- mode：`smoke`
- run_id：`20261224T084244-011058000`
- 总体：**PASS**
- 流量 runner：`PASS`
- L7 对账：`NOT_EXECUTED`
- runner 总计：total=2222 ok=2222 fail=0
- mock 总计：requests_total=2268 requests_success=2237 requests_error=31
- J4 容量/资源曲线：`COLLECTED`（3 步，采样 12 次）

| 步骤 | scenario | clients | duration_s | total | ok_rate | p95_ms | p99_ms | error_classes | 结论 |
|---|---|---:|---:|---:|---:|---:|---:|---|---|
| 00-L1-healthy | healthy | 20 | 60 | 773 | 1.0 | 1932.1 | 2088.0 | {} | PASS |
| 01-L1-fault_500_recovery | fault_500_recovery | 20 | 30 | 347 | 1.0 | 6951.8 | 8332.2 | {} | PASS |
| 02-L1-recovery_healthy | recovery_healthy | 20 | 90 | 1102 | 1.0 | 2114.2 | 2557.8 | {} | PASS |

## L5 故障注入 / 恢复证据

| 步骤 | scenario | 证据结论 | 检查 |
|---|---|---|---|
| 00-L1-healthy | healthy | PASS | recovery_all_ports_serving=PASS:ports_serving=12/12 |
| 01-L1-fault_500_recovery | fault_500_recovery | PASS | injection_flaky=PASS:role=flaky mode=server_error ports=[19088, 19089] requests=47 errors=31 |
| 02-L1-recovery_healthy | recovery_healthy | PASS | recovery_all_ports_serving=PASS:ports_serving=12/12 |

## 资源采样（J4/H2）

| 步骤 | 样本 | gateway_cpu_max% | gateway_rss_max_MiB | goroutines_max | fds_max | pg_conn_max | redis_mem_max_MiB | wal_event_max |
|---|---:|---:|---:|---:|---:|---:|---:|---|
| 00-L1-healthy | 4 | 452.04 | 523.14 | 1356.0 | 465.0 | 49.0 | 1660.93 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 01-L1-fault_500_recovery | 2 | 779.36 | 509.1 | 1358.0 | 461.0 | 50.0 | 1616.9 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |
| 02-L1-recovery_healthy | 6 | 531.2 | 542.76 | 1400.0 | 485.0 | 51.0 | 1709.06 | {"fallback_write_failure": 0, "queue_overflow": 0, "replay_attempt": 0, "replay_failure": 0, "replay_marker": 0, "replay_success": 0, "unrecoverable_fallback": 0} |

## L7 对账

- 未执行 L7 对账（`reconciliation.json` 不存在）；账务、session 完整性与容量结论保持 `UNKNOWN`。
- L7 断言计数：`PASS=0` `FAIL=0` `UNKNOWN=11`（未执行）。

## 结论边界

- 流量结论来自 runner 侧汇总；账务/会话结论来自目标网关库只读对账（PASS/FAIL/UNKNOWN 分开签署）。
- mock-v3 只提供聚合计数器，不能逐 request ID 对账；J4 资源曲线由 existing211 资源采样器采集（见上表），容量结论需按 J4 阈值另行判定。
- 测试数据保留：现有 211 网关库中保留 campaign 前缀数据（`gwload-*` 租户/组织/用户/钱包、`gwload-mock-*` provider/credential/model offer、60 把 campaign API key）；本轮未删除。
