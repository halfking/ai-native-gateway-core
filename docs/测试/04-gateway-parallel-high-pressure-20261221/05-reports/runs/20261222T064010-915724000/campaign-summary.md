# 网关并行高压 campaign 摘要（自动生成）

- 生成时间：2026-12-22T09:09:50Z
- 目标环境：`existing211`
- mode：`full`
- run_id：`20261222T064010-915724000`
- 总体：**FAIL**
- 流量 runner：`FAIL`
- L7 对账：`NOT_EXECUTED`
- runner 总计：total=150282 ok=150236 fail=46
- mock 总计：requests_total=92938 requests_success=92938 requests_error=0
- J4 容量/资源曲线：`UNKNOWN`（本 runner 未采集 CPU/RSS/goroutine/FD/PG/Redis 曲线）

| 步骤 | scenario | clients | duration_s | total | ok_rate | p95_ms | p99_ms | error_classes | 结论 |
|---|---|---:|---:|---:|---:|---:|---:|---|---|
| 00-L1-healthy | healthy | 20 | 600 | 11820 | 1.0 | 1756.0 | 2587.2 | {} | PASS |
| 01-L2-healthy | healthy | 20 | 600 | 12042 | 1.0 | 1669.4 | 2094.9 | {} | PASS |
| 02-L2-healthy | healthy | 60 | 600 | 12551 | 1.0 | 4156.0 | 4899.4 | {} | PASS |
| 03-L2-healthy | healthy | 150 | 600 | 11286 | 1.0 | 12557.4 | 18830.0 | {} | PASS |
| 04-L2-healthy | healthy | 200 | 600 | 11827 | 1.0 | 13870.9 | 15055.7 | {} | PASS |
| 05-L3-healthy | healthy | 60 | 1800 | 33240 | 1.0 | 4928.9 | 6130.1 | {} | PASS |
| 06-L4-healthy | healthy | 150 | 7200 | 57516 | 0.9992 | 17957.4 | 29488.3 | {"timeout": 43, "network_error": 3} | FAIL |

## L1–L7 阶段判定

| 阶段 | 状态 | 说明 |
|---|---|---|
| L1 | PASS | 00-L1-healthy=PASS |
| L2 | PASS | 01-L2-healthy=PASS, 02-L2-healthy=PASS, 03-L2-healthy=PASS, 04-L2-healthy=PASS |
| L3 | PASS | 05-L3-healthy=PASS |
| L4 | FAIL | 06-L4-healthy=FAIL |
| L5 | NOT_EXECUTED | 未执行 |
| L6 | NOT_EXECUTED | 未执行 |
| L7 | NOT_EXECUTED | 未执行（无 reconciliation.json） |

## L7 对账

- 未执行 L7 对账（`reconciliation.json` 不存在）；账务、session 完整性与容量结论保持 `UNKNOWN`。
- L7 断言计数：`PASS=0` `FAIL=0` `UNKNOWN=11`（未执行）。

## 结论边界

- 流量结论来自 runner 侧汇总；账务/会话结论来自目标网关库只读对账（PASS/FAIL/UNKNOWN 分开签署）。
- mock-v3 只提供聚合计数器，不能逐 request ID 对账；J4 容量/资源曲线不在本 runner 采集范围。
- 测试数据保留：现有 211 网关库中保留 campaign 前缀数据（`gwload-*` 租户/组织/用户/钱包、`gwload-mock-*` provider/credential/model offer、60 把 campaign API key）；本轮未删除。
