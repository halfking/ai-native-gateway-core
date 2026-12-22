# 网关并行高压压测最终报告（2026-12-22 06:00 CST 定时任务）

- 任务：在 211 现有测试网关 + 现有 `llm_gateway` 库（`GWLOAD_TARGET=existing211`）先跑 smoke 门禁，
  通过后跑 full L1–L7；本次 full 重试预算（初始 + 2 次重跑）**已全部用完**，最终 full 仍 FAIL。
- 最终结论：**smoke = PASS（第 3 轮通过，另有一次部署后回归 smoke PASS）；full = FAIL（3 轮均失败，
  停在 full 第 3 轮 `03-L2-healthy`，L3–L7 未执行）**。
- 数据边界：未删除任何历史数据；仅保留 campaign 前缀 `gwload-*` 测试数据（清单见 §5）；mock 已停、
  32 主机 `api_keys.json` 已删除、211 无 `gw-loadtest-*` 隔离容器；未调用真实 provider、未轮换 211 凭据、
  未改 211 schema、未删除非 `gwload-*` 数据。
- 当前 211 网关状态：蓝绿双槽 `b@8783`（active，build 3530，`ca8f885d-dirty`，
  `LLM_GATEWAY_INGRESS_MAX_CONCURRENT=256`，`REPLICA_COUNT=2`）+ `s@8784`（traffic-only），
  nginx upstream 双行；PG `acc-pg17` 未重启。

## 1. smoke 结果

| 轮次/用途 | run_id | rc | 步骤与结果 | 退出原因 |
|---|---|---|---|---|
| smoke #1（06:00 起点） | — | 非 0 | `env-up` 失败 | mock server-v3 在 30 主机 Python 3.9 下报延迟注解 `TypeError`；修复提交 `411e97374b` |
| smoke #2 | — | 非 0 | 首步失败 | mock 模型目录未限制 / campaign 种子残留污染 / URSM v2 视图未预热；修复提交 `350c68eed5`、`379bfdc62c` |
| **smoke #3** | `20261221T222411-769495000` | **0** | `00-L1-healthy` 1025/1025（ok_rate 1.0，p95 1508.9ms，p99 1642.6ms）<br>`01-L1-fault_500_recovery` 438/438（p95 1764.2ms，p99 7522.1ms，error_classes `{}`，mock 注入错误 27 条）<br>`02-L1-recovery_healthy` 489/489（p95 1578.3ms，p99 1711.2ms）<br>runner 总计 1952/1952/0；campaign-summary 总体 **PASS**，L7 `NOT_EXECUTED` | 正常完成（rc=0） |
| smoke 部署后回归（build 3530） | `20261222T012123-907883000` | **0** | `00-L1-healthy` 798/798（p95 2395.2ms）<br>`01-L1-fault_500_recovery` 317/317（p95 6657.9ms）<br>`02-L1-recovery_healthy` 401/401（p95 2454.9ms）<br>总计 1516/1516/0；总体 **PASS** | 正常完成（rc=0） |

## 2. full 结果（L1–L7 各阶段）

| full 轮次 | run_id | 开始/结束（UTC） | 结果与停点 |
|---|---|---|---|
| full #1（初始） | `20261221T222931-439092000` | 22:29:31 → 22:50:42 | `00-L1-healthy` PASS 8255/8255；`01-L2-healthy` PASS 7971/7971；`02-L2-healthy`（60 clients）**FAIL**：79/32/47（ok_rate 0.4051，`ingress_capacity=47`，`stopped_reason=error_rate_window:1.0000`）；L3–L7 未执行 |
| full #2（重试 #1） | `20261221T232514-096579000` | 23:25:14 → 00:49:10 | 00–04（L1 20 / L2 20/60/150/200 clients）全部 PASS；`05-L3-healthy`（60 clients/1800s）**FAIL**：37534/37533/1（`gateway_5xx=1`，单条 503 `routing_connection_error`）；L4–L7 未执行 |
| full #3（重试 #2） | `20261222T012619-920596000` | 01:26:19 → 02:08:32 | `00-L1-healthy` PASS 7803/7803；`01-L2-healthy` PASS 7752/7752；`02-L2-healthy` PASS 13125/13125；`03-L2-healthy`（150 clients）**FAIL**：14386/14385/1（ok_rate 0.9999，p95 9028.2ms，`upstream_blocked=1`，真实 `error_kind=concurrent`、`candidates_tried=0`、未触达 upstream）；L3–L7 未执行，`reconciliation_status=null` |

### L1–L7 阶段判定（以最终 full #3 为准，含前两轮历史）

| 阶段 | 状态 | 说明 |
|---|---|---|
| L1 healthy | **PASS** | full #3 `00-L1-healthy` 7803/7803；smoke 亦 PASS |
| L2 healthy（20/60/150/200 clients） | **FAIL** | full #3：20→PASS、60→PASS、150→FAIL（1 条 concurrent）；full #2 曾把 20/60/150/200 全部打 PASS |
| L3 healthy（60 clients/1800s） | **NOT_EXECUTED（full #3）** | full #2 曾执行并失败于 1 条 routing_connection_error（已修复部署；full #3 未运行到 L3） |
| L4 混合场景 | **NOT_EXECUTED** | 三轮 full 均未到达 |
| L5 故障注入（7 场景） | **NOT_EXECUTED** | 未在真机验证 |
| L6 soak（1800s profile 轮换） | **NOT_EXECUTED** | 未在真机验证 |
| L7 对账（等待 60s + 11 条断言） | **NOT_EXECUTED** | 无 `reconciliation.json`；账务/session/容量结论保持 UNKNOWN |

### L7 11 条断言计数

对账未执行（未产生断言结果），按 UNKNOWN 口径登记：**PASS = 0，FAIL = 0，UNKNOWN（未执行/未采集）= 11**。

| # | 断言 id | 状态 |
|---|---|---|
| 1 | `request_log_presence` | UNKNOWN（未执行） |
| 2 | `request_log_key_coverage` | UNKNOWN（未执行） |
| 3 | `request_log_runner_accounting` | UNKNOWN（未执行） |
| 4 | `session_turn_complete` | UNKNOWN（未执行） |
| 5 | `idempotency_no_duplicate_consume` | UNKNOWN（未执行） |
| 6 | `tenant_ledger_matches_credits` | UNKNOWN（未执行） |
| 7 | `three_tier_ledger_consistency` | UNKNOWN（未执行） |
| 8 | `no_ghost_bills` | UNKNOWN（未执行） |
| 9 | `retry_queue_converged` | UNKNOWN（未执行） |
| 10 | `wallet_delta_reconciles` | UNKNOWN（未执行） |
| 11 | `mock_receipt_aggregate` | UNKNOWN（未执行） |

## 3. 修复清单与提交

| 缺陷 | 处置 | 提交 / 部署 | 验证 |
|---|---|---|---|
| smoke 启动（mock Python 3.9 延迟注解） | `scripts/mocks/llm-mock-upstream/server-v3.py` 兼容 Python 3.9 | `411e97374b` | smoke 第 3 轮 12 端口启动、env-up PASS |
| smoke 种子/模型目录/URSM 视图 | mock 模型目录限制 + campaign URSM v2 视图清理/预热 | `350c68eed5` | smoke 第 3 轮 PASS |
| smoke seed JSON 多行解析 | `campaign_ctl.py` `psql_json` 支持跨行美化 JSON | `379bfdc62c` | 单测 + smoke 第 3 轮 PASS |
| full #1 ingress 429（默认并发槽 4） | 标准脚本部署 211 双槽，`LLM_GATEWAY_INGRESS_MAX_CONCURRENT=256` 持久化 env | 无代码提交；部署 build 3529（`73c707e2-dirty`），日志 `/tmp/gwload-deploy-256.log` | full #2 L2 20/60/150/200 全 PASS；full #3 L2 20/60 PASS |
| full #2 候选解析 DB 瞬时连接错误 503 | `provider/client.go`：`isRetryableDBError` 对齐连接族 + `retryResolveRead` 3 次重试（50/100ms）覆盖 `resolveModelDB`；`provider/client_failsafe_test.go` 新增 11 个用例/负控 | `ca8f885d36168ddfa29a36d154520f21747a87e1`；部署 build 3530（`ca8f885d-dirty`），日志 `/tmp/gwload-deploy-fix.log` | `go build ./...`、`go vet ./provider/`、`go test ./provider/` 全绿；负控 6 用例当场红/恢复绿；runner 56 单测 OK；`preflight --live` 11/11 PASS；部署后 smoke PASS；full #3 未再出现 `routing_connection_error` |
| full #3 单条 503 `concurrent`（dispatch 零候选） | **未修复**：根因归到 URSM v2 authoritative 读取瞬时失败后 fail-closed 返回零候选（`routing_state_source{source="fallback"}=2`、`outage_mirror=0`，`dispatch_overflow_total` 无样本，请求未触达 mock）；详见 `06-defects/20261222-full-r3-L2-concurrent-no-candidates.md` | 无 | 不适用（待 owner 决策） |

## 4. 证据路径

- 仓库内（本次 full #3 产物）：
  - `05-reports/run-summary.json`、`05-reports/campaign-summary.md`
  - `05-reports/rounds/00-L1-healthy/`、`01-L2-healthy/`、`02-L2-healthy/`、`03-L2-healthy/`
    （各含 `summary.json`、`mock-snapshot.json`；`03-L2-healthy/summary.json` 为失败证据）
  - `05-reports/env-up.json`、`05-reports/env-down.json`、`05-reports/seed.json`、
    `05-reports/preflight.json`、`05-reports/plan-full.json`、`05-reports/plan-smoke.json`
  - `06-defects/20261222-full-r2-L3-routing_connection_error.md`、
    `06-defects/20261222-full-r3-L2-concurrent-no-candidates.md`
- 运行日志（本地 `/tmp`）：`/tmp/gwload-ci-smoke.log`（smoke #3）、`/tmp/gwload-ci-full.log`（full #1）、
  `/tmp/gwload-ci-full2.log`（full #2）、`/tmp/gwload-ci-full3.log`（full #3）、
  `/tmp/gwload-smoke-postdeploy.log`、`/tmp/gwload-deploy-256.log`、`/tmp/gwload-deploy-fix.log`。
- 历史轮次备份（本地 `/tmp`）：`/tmp/gwload-backup-pre-full2/`（smoke #3 日志与 full #1 报告）、
  `/tmp/gwload-backup-full2/`、`/tmp/gwload-backup-full2-verify/`（full #2 报告）、
  `/tmp/gwload-smoke-postdeploy/`（部署后 smoke 报告）。
- 32 主机原始请求记录：`/tmp/gwload-runner-20261221/results/20261222T012619-920596000/03-L2-healthy/requests.jsonl`
  （第 295 行为 full #3 唯一失败请求）；full #2 失败请求位于同根目录 `20261221T232514-096579000/05-L3-healthy/`。
- 211 只读数据库取证：`request_logs_with_current_month`、`routing_decision_log_with_current_month`、
  `route_incident_events`、`request_stage_events`（full #3 请求 `d59477251e04b706e394930534fa349d`；
  full #2 请求 `1df0c2f29f597aa3cd4ccf46c8e8a062`）。

## 5. 211 库中保留的 `gwload-*` 数据清单（收尾只读复核）

| 类别 | 数量 | 标识 |
|---|---:|---|
| 租户 tenants | 3 | `gwload-tenant-01..03` |
| 组织 organizations | 6 | `gwload-org-*` |
| 用户 users | 30 | `gwload-u-*` |
| provider | 12 | `gwload-mock-00..11`（code `gwload-mock-%`） |
| credentials | 12 | `gwload-cred-19080..19091`（id 99563–99574） |
| model offers / 绑定 | 72 | `__gwload_20261221__` 前缀 6 模型 × 12 凭据 |
| API keys | 60 | tenant `gwload-tenant-01..03` 各 20 把 |
| tenant_credit_wallets | 3 | 对应 3 个 campaign 租户 |
| org_credit_wallets | 6 | 对应 6 个 campaign 组织 |
| user_credit_wallets | 30 | 对应 30 个 campaign 用户 |
| node_probe_state | 72 | campaign 凭据 × 6 模型的 campaign 行（无其他污染行） |
| credential_probe_queue | 0 | campaign 凭据行数 0 |

环境收尾状态：`env-down` 已完成——30 主机 mock 12 端口（19080–19091）全部停止并已核验端口关闭，
32 主机 `/tmp/gwload-runner-20261221/api_keys.json` 已删除，211 无 `gw-loadtest-*` 容器，
无残留 runner/mock 进程。

## 6. 遗留风险与未验证项

1. **full 未通过**：3 轮 full（初始 + 2 次重试）全部失败，按任务约定重试预算已用尽；L3–L6 从未在真机
   完整执行，L7 11 条对账断言从未评估（全部 UNKNOWN）。
2. **full #3 根因未修**：URSM v2 authoritative 瞬时读取失败导致单条请求零候选 503（1/14386）；
   fail-closed 是否接受、是否加重试需 owner 决策；修复后仍需真机 full 验证。
3. **L5/L6 未验证**：7 个故障注入场景、1800s soak profile 轮换仅离线单测覆盖，无真机证据。
4. **账务/会话/幂等未对账**：因 L7 未执行，三层账本一致性、幽灵账单、钱包差值、session 完整性、
   retry queue 收敛均 UNKNOWN；未发现异常不等于已证明正确。
5. **J4 容量曲线 UNKNOWN**：runner 未采集 CPU/RSS/goroutine/FD/PG/Redis 曲线。
6. **211 日志保留极短**：网关 json-file 10MB×3、PG 100MB×3，故障后数十分钟即轮转，后续排障需及时
   拉取日志或扩大保留。
7. **数据保留**：`gwload-*` 数据按要求保留在 211 现有库中，未清理；如需清理需另行授权。

## 7. 停点与 owner 决策

- **停在哪一步**：full 第 3 轮 `03-L2-healthy`（150 clients，2026-12-22 09:58:19 CST 单条请求失败，
  10:08:32 CST 步骤退出 rc=1、full 退出 FAIL），随后 `env-down` 完成。未继续启动第 4 轮 full。
- **需要 owner 决策**：
  1. 是否授权修复 full #3 根因（URSM v2 权威读取瞬时错误的 fail-closed/有界重试策略），
     并决定是否追加超出「初始 + 2 次」的 full 重跑轮次；
  2. 或者接受当前「smoke PASS / full 因单条瞬态失败 FAIL」作为本轮结果，仅登记遗留风险；
  3. 211 中保留的 `gwload-*` 数据是否继续保留。
