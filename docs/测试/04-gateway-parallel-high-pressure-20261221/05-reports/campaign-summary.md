# 网关并行高压 campaign 摘要（自动生成）

- 生成时间：2026-12-22T02:08:32Z
- 目标环境：`existing211`
- mode：`full`
- run_id：`20261222T012619-920596000`
- 总体：**FAIL**
- 流量 runner：`FAIL`
- L7 对账：`NOT_EXECUTED`
- J4 容量/资源曲线：`UNKNOWN`（本 runner 未采集 CPU/RSS/goroutine/FD/PG/Redis 曲线）

| 步骤 | scenario | clients | duration_s | total | ok_rate | p95_ms | p99_ms | error_classes | 结论 |
|---|---|---:|---:|---:|---:|---:|---:|---|---|
| 00-L1-healthy | healthy | 20 | 600 | 7803 | 1.0 | 2106.5 | 2727.4 | {} | PASS |
| 01-L2-healthy | healthy | 20 | 600 | 7752 | 1.0 | 2198.6 | 2756.3 | {} | PASS |
| 02-L2-healthy | healthy | 60 | 600 | 13125 | 1.0 | 3937.9 | 4848.9 | {} | PASS |
| 03-L2-healthy | healthy | 150 | 600 | 14386 | 0.9999 | 9028.2 | 10374.5 | {"upstream_blocked": 1} | FAIL |

## L7 对账

- 未执行 L7 对账（`reconciliation.json` 不存在）；账务、session 完整性与容量结论保持 `UNKNOWN`。

## 结论边界

- 流量结论来自 runner 侧汇总；账务/会话结论来自目标网关库只读对账（PASS/FAIL/UNKNOWN 分开签署）。
- mock-v3 只提供聚合计数器，不能逐 request ID 对账；J4 容量/资源曲线不在本 runner 采集范围。
- 测试数据保留：现有 211 网关库中保留 campaign 前缀数据（`gwload-*` 租户/组织/用户/钱包、`gwload-mock-*` provider/credential/model offer、60 把 campaign API key）；本轮未删除。
