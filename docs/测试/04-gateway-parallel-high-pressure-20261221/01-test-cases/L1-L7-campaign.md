# L1–L7 可重复执行 campaign 与 CI 模式

本文件描述已落地的可重复 runner（`runner/campaign.sh`）如何承载方案 F/I/J 阶段的 L1–L7，
以及如何作为「大版本更新后的交付最终验证」在 CI 式流程中调用。当前仓库内只完成了离线校验，
**尚未启动任何服务或发送模型请求**；真正执行需要独立环境层审批。

## 固定口径

- campaign：`gateway-parallel-high-pressure-20261221`
- 模型前缀：`__gwload_20261221__`（仅 6 个，见 `02-test-data/seeds/model-registry.json`）
- 拓扑：`192.168.31.32` 客户端、`192.168.31.30` mock 池（19080–19091）、
  `192.168.31.211:18881` 独立 gateway（独立 PG/Redis）
- 数据库：`llm_gateway_loadtest_20261221_test`（必须以 `_test` 结尾）
- 禁止目标：211 的 443/8781/8783/8784、30 的 8086/8090/8899、任何真实域名或真实 provider
- 凭据：只从受保护的 env 文件/标准输入进入进程，不进入 argv、日志、JSONL 或报告

## 阶段矩阵

| 阶段 | runner 步骤（方案 F2） | 默认时长 | 入口 |
|---|---|---:|---|
| L1 | 20 clients、healthy、short/medium/long 三档 | 600s | `run --mode full`（smoke 用 60s 压缩版） |
| L2 | 20/60/150/200 clients 各一段 healthy | 4×600s | full |
| L3 | 60 clients healthy 稳态 | 1800s | full |
| L4 | 150 clients healthy 高压主场 | 7200s | full |
| L5 | 150 clients × 7 个故障/恢复场景 | 7×1200s | full |
| L6 | 60 clients soak（每 1800s 轮换 healthy/故障/恢复 profile） | 21600s（12 周期） | full |
| L7 | 收敛与对账（runner 不产生流量） | 60s 等待窗 | full 自动执行只读对账；也可单独 `reconcile` |

`smoke` / `ci` 模式是面向发布门禁的压缩版（总计约 120s）：

1. `healthy`：20 clients × 60s，覆盖 6 模型、3 档会话、4 种入口
   （`/v1/chat/completions` 非流式与 SSE、`/v1/messages`、`/v1/responses`）。
2. `fault_500_recovery`：flaky mock 组切到 `server_error`，允许 `gateway_5xx`/`upstream_blocked`。
3. `recovery_healthy`：重置 mock profile 后恢复 healthy，不允许任何未解释错误。

### L5 / L6 故障注入语义

- 每个 L5 步骤开始前先 `/admin/reset` 全部 12 个 mock 端口并恢复 healthy profile，再按场景注入，
  不继承上一场景状态：
  - `single_provider_500`：flaky 组 `mode=server_error`
  - `single_provider_slow`：slow 组 `mode=slow`
  - `rate_429`：rate 组 `mode=rate_limited`
  - `quota_exhausted`：quota 组 `mode=quota_exceeded`
  - `all_bad`：全部 12 端口 `mode=connection_refused`
  - `broken_stream`：flaky 组 `mode=broken_stream`
  - `recovery`：`reset_all` 恢复 healthy
- 注入错误类通过 `--allow-error-class` 传给 runner，未解释错误仍按停止条件失败。
- L6 在 21600s 内按 1800s 周期（healthy 600s → 500 300s → rate_429 300s → broken_stream 300s
  → recovery 300s）用后台线程轮换 mock profile；轮换不调用 `/admin/reset`（保留聚合计数器），
  结束后恢复 healthy。允许错误类取各故障槽位并集。

### L7 只读对账

- full 模式在 L7 等待 60s 后自动执行只读对账（`reconcile.py` + `campaign_ctl.py` 的隔离 compose
  `psql` 路径）；也可单独运行 `campaign_ctl.py reconcile`。
- 11 条断言：`request_log_presence`、`request_log_key_coverage`、
  `request_log_runner_accounting`、`session_turn_complete`、`idempotency_no_duplicate_consume`、
  `tenant_ledger_matches_credits`、`three_tier_ledger_consistency`、`no_ghost_bills`、
  `retry_queue_converged`、`wallet_delta_reconciles`、`mock_receipt_aggregate`。
- 状态分 `PASS / FAIL / UNKNOWN`，总体按 `FAIL > UNKNOWN > PASS`；`run` 退出码 `0/1/3`。
- 对账产物：`05-reports/reconciliation-input.json`（run 窗口/钱包 before/runner+mock 汇总）与
  `05-reports/reconciliation.json`（断言、限制、查询错误）。
- 限制：mock-v3 只有聚合计数器无逐请求回执索引；J4 资源曲线未采集，容量保持 `UNKNOWN`；
  I4 回落矩阵未逐场景独立采样。

## 每个请求记录什么（G1 契约）

runner 在客户端主机写两份产物：

- `requests.jsonl`：每请求一行，字段含 `client_request_id`、`server_request_id`
  （响应头 `X-Request-Id`）、`session_hash`、`tenant/org/user` 测试代号、`model_requested`、
  `model_returned`、`endpoint`、`tier`、`turn`、`shape`、`scenario`、`status`、`ok`、
  `error_class`、`latency_ms`、`attempts`、`credential_id`、`upstream_model`。
  不写 prompt、响应正文、Authorization、DSN 或真实用户名。
- `summary.json`：总计、成功率、p50/p95/p99、错误分类、按模型/入口/形状/租户/档位/场景分组、
  缺失 `server_request_id` 数量、`credential_id=unknown` 数量、停止原因与退出码。

## 退出码

| 退出码 | 含义 |
|---:|---|
| 0 | 通过（或仅出现 `--allow-error-class` 允许的注入错误） |
| 1 | 未解释错误、停止条件触发、对账 FAIL 或 runner/工作流失败 |
| 2 | guard 失败（模型前缀/网关地址/身份非法）或出现 `auth_error`（runner 侧） |
| 3 | `campaign_ctl.py run/reconcile/report`：对账 `UNKNOWN`；`mock_pool/seed/load_runner`：需要 `GWLOAD_ENV_APPROVED=1` |
| 10 | `campaign_ctl.py ci/env-up/seed/run/env-down/reconcile` 未取得环境层审批 |

`campaign_ctl.py` 的停止条件：出现 `auth_error` 立即停；滚动窗口（默认 60s / 最少 20 样本）
内未解释错误率 > 5% 即停；任何步骤失败后不再进入下一步，并在结果里标记 `FAIL`。
步骤失败后不对剩余流量做“部分对账”；对账只在完整的 run 窗口内执行。

## 命令

所有命令都在仓库根目录执行：

```bash
# 离线（不联网、不起服务）
bash scripts/gateway-parallel-verify.sh preflight --write-evidence
bash scripts/gateway-parallel-verify.sh plan --mode smoke
python3 -m unittest docs/测试/04-gateway-parallel-high-pressure-20261221/runner/test_campaign.py

# 环境层（需 owner 明确批准后，按受保护 env 文件执行）
export GWLOAD_ENV_APPROVED=1
export GWLOAD_ENV_FILE=/path/to/isolated-stack.env   # chmod 0600，不含占位符
python3 docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign_ctl.py preflight --live
bash scripts/gateway-parallel-verify.sh env-up
bash scripts/gateway-parallel-verify.sh seed
bash scripts/gateway-parallel-verify.sh run --mode full
python3 docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign_ctl.py reconcile
bash scripts/gateway-parallel-verify.sh report
bash scripts/gateway-parallel-verify.sh env-down
```

`preflight --live` 只读检查 211 镜像/Compose、30 python3、32 python3/curl，不启动任何服务。
`env-up` 在启动 mock 前先刷新只读 L0 inventory/gate，再执行同样的环境前置检查；默认要求 211 上已有
`gw-loadtest-gateway:20261221` 镜像（`up -d --no-build`）。若需从当前仓库源码构建，设置
`GWLOAD_SYNC_SOURCE=1`：脚本会把源码（排除 `.git`、`web/node_modules`、`.build-local` 等）同步到
211 的 `/tmp/gwload-src-20261221` 后 `up -d --build`。

`seed` 分两段：
1. 在 211 的隔离 PG 内执行由身份矩阵生成的幂等 SQL（3 租户 / 6 组织 / 30 用户 / 三类钱包）。
2. 在 `.32` 上调用 admin API 创建/校验 12 个 mock provider、12 条 credential、72 条模型 offer
   （`POST /api/providers/{provider_id}/credentials/{credential_id}/models`，12 × 6）和
   60 把测试 API key；复用已有 provider/credential 时校验 base_url/协议/容量/凭据 key 一致，
   已存在 key（POST 409）通过 key 列表 + detail + reveal 找回并校验明文，统一把 key 限额
   归一到 `rpm=600 / concurrent=100 / tpm=0`。原始 key（带 `api_key_id`）只写入 `.32` 的
   `/tmp/gwload-runner-20261221/api_keys.json`（0600，拒绝符号链接与过宽权限），`env-down` 时删除。

## 当前未验证（诚实边界）

- 本文件的脚本已完成离线单测（35 条）与 `py_compile`，但 **env-up / seed / run / reconcile
  尚未对真实 211/30/32 执行**（用户本轮明确选择「先补齐可重复测试脚本」，不启动服务）。
- `seed` 对当前 schema 的字段假设（`users.username` 唯一、三类钱包列名、admin API 契约）
  在首次真实执行时仍需按 211 实际库校验。
- L7 对账 SQL 已按仓库源码契约构造并通过纯函数单测，但真实隔离库视图/表列仍待首次执行校验；
  J4 容量签署仍不在本 runner 采集范围（保持 `UNKNOWN`）。
