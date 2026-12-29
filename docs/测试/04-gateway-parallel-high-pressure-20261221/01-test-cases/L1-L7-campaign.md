# L1–L7 可重复执行 campaign 与 CI 模式

本文件描述已落地的可重复 runner（`runner/campaign.sh`）如何承载方案 F/I/J 阶段的 L1–L7，
以及如何作为「大版本更新后的交付最终验证」在 CI 式流程中调用。

> **2026-12-22 06:00 起执行口径（覆盖旧隔离口径）**：用户明确不要 gwload 环境隔离，直接使用 211
> 现有测试网关与现有 `llm_gateway` 库；隔离模式（18881、独立 PG/Redis）保留为默认代码兼容路径，
> 但不用于 06:00 定时任务。

## 固定口径

- campaign：`gateway-parallel-high-pressure-20261221`
- 模型前缀：`__gwload_20261221__`（仅 6 个，见 `02-test-data/seeds/model-registry.json`）
- 拓扑：`192.168.31.32` 客户端、`192.168.31.30` mock 池（19080–19091）、
  `192.168.31.211:<活跃端口>` 现有 gateway（`GWLOAD_TARGET=existing211`；端口自动探测 8781/8783/8784）
- 数据库：existing211 使用 211 容器 `acc-pg17` 的 `llm_gateway` 库（所有对账 SQL 按 `gwload-tenant-` 过滤）；
  隔离模式仍用 `llm_gateway_loadtest_20261221_test`（`_test` 后缀）
- 测试数据前缀：`gwload-*` 租户/组织/用户/钱包、`gwload-mock-*` provider/credential/model offer、
  60 把 campaign API key；测试结束后保留在库中并在报告列出
- 禁止目标：30 的 8086/8090/8899、任何真实域名或真实 provider；existing211 只允许测试 mock 流量
- 凭据：只从受保护 env 文件（`~/.llm-gateway-211.env` 的 `DD_ADMIN_PASSWORD`，0600）与标准输入
  进入进程，不进入 argv、日志、JSONL 或报告；管理面 JWT 不打印、不落盘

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

`smoke` / `ci` 模式是面向发布门禁的压缩版（总计约 180s）：

1. `healthy`：20 clients × 60s，覆盖 6 模型、3 档会话、4 种入口
   （`/v1/chat/completions` 非流式与 SSE、`/v1/messages`、`/v1/responses`）。
2. `fault_500_recovery`：flaky mock 组切到 `server_error`，允许 `gateway_5xx`/`upstream_blocked`。
3. `recovery_healthy`：重置 mock profile 后恢复 healthy，不允许任何未解释错误；
   时长 90s（> `upstream_down` 初始冷却 30s + 探针间隔），否则恢复窗内无法观察被注入
   凭据重新进入候选（J1）。

### L5 / L6 故障注入语义

- 每个 L5 步骤开始前先 `/admin/reset` 全部 12 个 mock 端口并恢复 healthy profile，再按场景注入，
  不继承上一场景状态：
  - `single_provider_500`：flaky 组 `mode=server_error`
  - `single_provider_slow`：slow 组 `mode=slow`
  - `rate_429`：rate 组 `mode=rate_limited`
  - `quota_exhausted`：quota 组用 token 窗口 profile（`mode=healthy`、
    `token_quota_total=1`、`token_quota_window_seconds=300`、
    `token_quota_exhausted_mode=periodic`）返回 402 + 真实 reset 时刻。
    注：mock `mode=quota_exceeded` 的裸 `insufficient_quota` 429 body 会被网关
    `errorsx` 归为 `rate_limit`（不是配额族），不能用它覆盖配额路径。
  - `all_bad`：全部 12 端口 `mode=connection_refused`
  - `broken_stream`：flaky 组 `mode=broken_stream`
  - `recovery`：`reset_all` 恢复 healthy
- 注入错误类通过 `--allow-error-class` 传给 runner，未解释错误仍按停止条件失败。
- **客户端超时与失败预算口径（2026-12-25 对齐）**：失败预算 >30s 的场景显式抬高客户端超时——
  `rate_429` / `all_bad` / `soak_mixed` 为 **150s**（= 120s 整轮 failover 预算 + 预派发串行 DB 往返实测最坏
  ~8s + 响应尾部 ~3s 的有界余量）；其余场景保持 30s 默认值不变。150s 仅用于拿到终态错误类，
  `allow_error_classes` 与断言不变（未允许的 timeout 仍判 FAIL）。
- **错误类映射**：`503 provider_circuit_open` / `circuit_open`（候选凭据全部因上游失败熔断）按网关
  文档化契约归 `upstream_blocked`（可重试终态，非未解释 5xx）；其它 5xx 仍归 `gateway_5xx`。
- **故障注入/恢复证据（`fault_evidence`）**：每步结束后按 mock snapshot 校验——
  注入角色端口必须 `requests_total>0`、`profile.mode` 与注入一致；错误类或 token-quota
  注入必须 `requests_error>0`；healthy/recovery 步骤要求 12 个端口均 `mode=healthy`
  且 `requests_total>0`（只看成功率不足以通过 J1）。snapshot 不可用记 `UNKNOWN`；
  证据 FAIL/UNKNOWN 会把步骤标为 FAIL/UNKNOWN。报告输出 `L5 故障注入 / 恢复证据` 表。
- **失败后继续（可选）**：`GWLOAD_KEEP_GOING=1`（默认关）时，流量失败/证据失败/对账失败
  会继续执行后续步骤以便收集全阶段证据，但总体仍为 FAIL；`infra_error`、
  `failure_class=infra_slot_switch`、`auth_error`/`guard_violation`、runner exit 2 仍立即停止。
- **资源采样（J4/H2）**：existing211 默认每 15s 采集一次（`GWLOAD_RESOURCE_SAMPLING=0`
  可关闭，`GWLOAD_RESOURCE_SAMPLE_SECONDS` 调间隔）：gateway 容器 `docker stats`（a/b/s 三槽，
  覆盖蓝绿切换后活跃槽为 a/8781 的情形；2026-12-25 修复前只列 b/s 导致 a 槽 CPU/内存恒 0）、
  `/metrics`（`go_goroutines`、`process_resident_memory_bytes`、`process_open_fds`、
  `go_gc_duration_seconds_count`、`request_wal_events_total{event}`）、
  `pg_stat_activity`（连接/活跃/锁等待）、Redis 内存；写 `rounds/<step>/resources.jsonl`
  并在步骤摘要与报告中给出峰值。隔离模式不采集（J4 保持 `UNKNOWN`）。
- L6 在 21600s 内按 1800s 周期（healthy 600s → 500 300s → rate_429 300s → broken_stream 300s
  → recovery 300s）用后台线程轮换 mock profile；轮换不调用 `/admin/reset`（保留聚合计数器），
  结束后恢复 healthy。允许错误类取各故障槽位并集。

### L7 只读对账

- full 模式在 L7 等待 60s 后自动执行只读对账（`reconcile.py` + `campaign_ctl.py`；existing211 走
  `acc-pg17` 的 `llm_gateway`，隔离模式走 compose `gw-loadtest-pg`）；也可单独运行 `campaign_ctl.py reconcile`。
- 11 条断言：`request_log_presence`、`request_log_key_coverage`、
  `request_log_runner_accounting`、`session_turn_complete`、`idempotency_no_duplicate_consume`、
  `tenant_ledger_matches_credits`、`three_tier_ledger_consistency`、`no_ghost_bills`、
  `retry_queue_converged`、`wallet_delta_reconciles`、`mock_receipt_aggregate`。
- 状态分 `PASS / FAIL / UNKNOWN`，总体按 `FAIL > UNKNOWN > PASS`；`run` 退出码 `0/1/3`。
- 对账产物：`05-reports/reconciliation-input.json`（run 窗口/钱包 before/runner+mock 汇总）与
  `05-reports/reconciliation.json`（断言、限制、查询错误）。`report` 只在
  `reconciliation.run.run_id == 当前 run_id` 时采纳对账，缺失/异轮/手工窗口的旧文件不签当前报告。
- `three_tier_ledger_consistency` 按 211 当前 settings 判定：读取
  `billing.three_tier_deduction_enabled` / `observe_only` / `tenant_whitelist` 与窗口内
  campaign `tenant_ids`；全部不在白名单 ⇒ 期望 tenant-only（org/user=0 才 PASS，
  detail 记 `not_whitelisted`）；在白名单 ⇒ 严格三层对齐；部分在白名单 ⇒ `UNKNOWN`。
- `no_ghost_bills` 区分 `failed_billed`（失败请求却扣费）与 `missing_request_log`
  （有 consume 但无 request log），任一 >0 仍 FAIL 并附样本；旧口径 `ghost_bills` 保留。
- 限制：mock-v3 只有聚合计数器无逐请求回执索引；J4 资源曲线在 existing211 由采样器采集
  （未采集时保持 `UNKNOWN`）；I4 回落矩阵（开关关/observe-only/org blacklist/缺钱包）
  未逐场景独立采样，当前 211 仅覆盖白名单回落（`not_whitelisted`）。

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

# 环境层：existing211（2026-12-22 06:00 起使用的路径；每条命令内联变量）
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 PYTHONDONTWRITEBYTECODE=1 \
  python3 docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign_ctl.py preflight --live
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 PYTHONDONTWRITEBYTECODE=1 \
  python3 docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign_ctl.py ci --mode smoke
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 PYTHONDONTWRITEBYTECODE=1 \
  python3 docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign_ctl.py ci --mode full

# 完整测试（全阶段证据）：中途流量/证据失败继续跑后续步骤但总体保留 FAIL；
# 默认开启 15s 资源采样（隔离模式不采样）
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 GWLOAD_KEEP_GOING=1 \
  GWLOAD_RESOURCE_SAMPLING=1 PYTHONDONTWRITEBYTECODE=1 \
  python3 docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign_ctl.py ci --mode full

# 全自动流水线（推荐给后续定时/CI）：smoke 门禁通过后自动跑 full；
# 仅重试 infra 失败（mock/SSH 异常、并行部署换槽），流量失败立即停止并保留证据
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 PYTHONDONTWRITEBYTECODE=1 \
  python3 docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign_ctl.py \
  pipeline --smoke-attempts 3 --full-attempts 3

# 隔离模式（默认路径，保持兼容；需 GWLOAD_ENV_FILE 指向 0600 受保护 env 文件）
GWLOAD_ENV_APPROVED=1 GWLOAD_ENV_FILE=/path/to/isolated-stack.env \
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

- **2026-12-29 早 full L1–L7 默认时长重跑已执行完，总体 FAIL**（`ci --mode full`，`run_id=20261228T175246-879342000`，
  2026-12-28T17:52:46Z → 2026-12-29T02:58:54Z，15 步 00–14 含 L6 与循环后 L7 对账）：**10 PASS / 5 FAIL**（PASS：00-L1 healthy、
  01/02/03/04-L2 healthy 20/60/150/200c、05-L3、08-L5-single_provider_slow、09-L5-rate_429、10-L5-quota、13-L5-recovery；
  FAIL：06-L4、07-L5-single_provider_500、11-L5-all_bad、12-L5-broken_stream、14-L6-soak_mixed）。
  - 实际构建：步 00（8781 槽）=`2.6.22-e66f580a-20261228-3575`；步 01–14 经 campaign 换槽切到 8783（`llm-gateway-211-b`，
    镜像 `725e0486625e`，`2.6.22-24de6d25-20261229-3576`，构建 17:59:22Z，含 `1dd887c319` 之后修复）；`slot_switched=True`。
  - 5 个 FAIL 全部是 `error_rate_window` 熔断（窗 60s / ≥20 样本 / 阈值 0.05，未放宽）：06-L4 `0.0514`（2,887s，66 timeout 属 allow 外）；
    07 `0.0507`（1,176s，30 timeout 集中 t+1106–1116s）；11 `0.0538`（432s，1,409 `upstream_blocked` 属 allow + 24 timeout 不属）；
    12 `0.0514`（47s，50 `upstream_blocked` 属 allow + 67 timeout 不属；19088 注入证据级联 FAIL `no_requests`）；
    14-L6 `0.0504`（17,417.5s / 21,600s，217,743 req ok 99.97%，59 network_error 全在 02:42:43Z）。
  - **L6 被并行蓝绿部署打断（非代码回归）**：02:42:5x–02:48:42Z `llm-gateway-211-b` RestartCount 0→9（每次 ~20s
    `postgres disabled: context deadline exceeded retry_budget 20s` → `requires reachable PostgreSQL` → exit 1），
    02:48:42Z 被 SIGKILL（Exit 137）改名 `-b-backup`；acc-pg17 健康（106/500 连接、RestartCount=0）；
    campaign 自动判 `failure_class=infra_slot_switch`（`no healthy existing 211 gateway port among 8781/8783/8784`）⇒
    `must_stop_after_step_failure` 提前结束，L7 走循环后对账并记 `partial_run=True`。网关日志同窗 24,173
    `session_lifecycle: evict failed`、5,733 `request journey observation degraded`、707 `billing engine gate` fail-open。
  - L7 对账 `reconciliation.json`：**10 PASS / 1 FAIL**（`query_errors={}`；收敛 26 次 926s 未收敛、`outbox_pending=0`）：
    唯一 FAIL `no_ghost_bills` `missing_request_log=828`（`failed_billed=0`、`ledger_requests=417,937`）——只读 SQL 定位
    828 条账本 consume `created_at` 全部落在 02:39:08–02:42:46Z（按小时 17–01 时 0 条 / 02 时 828 条；按分钟 02:39=178 /
    02:40=228 / 02:41=201 / 02:42=221），与存储退化 + 容器被杀同窗；其余 `request_log_key_coverage` 419,415/419,415 本轮转绿、
    `tenant_ledger_matches_credits` 417,109/417,109、`wallet_delta_reconciles` 39 钱包 0 偏差、`retry_queue_converged` pending=0。
  - 报告 §3.2：`05-reports/20261228-routing-reliability-critical-audit-report.md`；摘要 `05-reports/run-summary.json`、
    `05-reports/reconciliation.json`、`05-reports/campaign-summary.md`；`ci` finally 已 `env-down`（10:58 CST）。
- **full 尚未 PASS 的遗留（本轮新增登记）**：① 故障矩阵 `allow_error_classes` 缺 `timeout` 类属规格/阈值问题待 owner 评审；
  ② 211 无并行部署且网关恢复后需重跑 full；③ 02:39–02:42Z 存储退化因果（evict/observation degraded 暴增）待取证；
  ④ request_log 缺行无补写路径（828 条与 2026-12-25 的 4 条同源）。
- **2026-12-25 晚 full L1–L7 默认时长重跑已执行完，总体 FAIL**（`ci --mode full`，`run_id=20261225T134051-790513000`，
  16 步计划 42060s 不缩短；实际 13:40:51Z → 21:54:45Z）：**4 PASS / 12 FAIL**（PASS：00-L1 healthy、01/02-L2 healthy 20/60c、
  09-L5-rate_429、14-L6-soak_mixed（满 21600s）；FAIL：03/04-L2 healthy 150/200c、05-L3、06-L4、07/08/10/11/12/13-L5、15-L7）。
  - L7 对账 `reconciliation.json`：**9 PASS / 2 FAIL**；`no_ghost_bills` `missing_request_log=4`（v8 full 258 → 4，未归零；
    4 条全在 L6 soak 窗、账本 consume 已成、其中 2 条 `billing_retry_queue` `deduct_credits` 超时重试 completed、
    request_log 无补写路径）；`request_log_key_coverage` 缺 1 条 client_request_id；L7 收敛 913s > 900s（恒 missing=4）。
  - v8 响应尾超时**未复现**（L6 soak p95 20.79s / p99 32.67s，ct=150s 下 timeout=0、仅 2 条 gateway_5xx）。
  - 但健康路径 ct=30s 在 ≥150 clients 大量 timeout（03/04 步 p95 ~30.8s）⇒ L2–L5 多步 `error_rate_window` 提前停止；
    根因取证为 211 共享 PG 积压（journey outbox 1,259,895 行、metrics pending 94,113 / refresh pending 219,867、
    projection 批 30s 超时、`promote_session_turn_details_hot_to_partition` >1m49s），健康延迟较 12-24 build 3548（p95 1.88s）
    放大 ~4×（build 3554 起即已劣化，早于本轮 3558/3559 部署）。
  - **积压机制（只读取证，报告 §5.5.1）**：journey outbox 的 claim 查询退化为 `Seq Scan`（1,380,512 行 + **860 MB 磁盘外排**，
    单事务实测 **6.69 s**），而 drainer 轮询 **1 s** / 单批 **32** 行 ⇒ 认领上限 ≈**4.8 行/s**，到达峰值 **55.3 行/s**
    ⇒ 积压**自我维持**。幸存 1,379,083 行**全部** `attempts=0` / `claim_owner=NULL` / `last_error=''` ⇒ **一行都没被认领**
    （实际认领率 3.99%，即 96% 从未被认领）；现有索引 `idx_..._due(next_retry_at, created_at) WHERE status IN ('pending','failed')`
    与 `ORDER BY created_at FOR UPDATE SKIP LOCKED` 不匹配 ⇒ planner 走 Seq Scan。
    时间线：v8 full（12-24 10:21–16:47Z）跑在**空表**上；12-24 18:00Z 起首次写入且**此后从未排空**；本轮开跑前已积 **912,003** 行
    ⇒ 12-24 基线 PASS 与本轮 FAIL 的差异由「DB 是否空」解释，**非本轮代码改动**。
  - 12/13-L5 fault_evidence FAIL（12 步 19088/19089 `requests=0`；13 步 `ports_serving=4/12`、missing 端口 total=0）发生在
    11-L5-all_bad 提前停止后的级联，登记为待复核。
  - 报告：`05-reports/20261225-l476-probe-queue-fix-rlive-full-report.md` / `.html`；摘要 `05-reports/run-summary.json`、
    `05-reports/reconciliation.json`、`05-reports/campaign-summary.md`；`ci` finally 已 `env-down`（21:54:50Z）。
- **修复后 full 尚未 PASS**；复跑前置：处置 211 共享 PG 积压/投影与 journey drainer 性能、补 request_log 超时写入补偿
  （本轮未改这些路径、未清 211 DB、不放宽断言）。
  本轮新增待处置项（报告 §5.5.1(f)，**本轮未执行**）：① claim 查询补可用索引路径；② drainer 按 backlog 自适应批量/轮询
  （名义 32 行/s 本就低于到达峰值 55.3 行/s）；③ 补 drainer 失败可观测（`RunOnce` 对 claim 错误**静默 return**，
  `domains/requestjourney/observation_outbox.go:181#RunOnce`，积压期间零告警）；④ 1.38M 行 / 5.5 GB 历史积压需独立处置窗口
  （DELETE + VACUUM 或分区裁剪），不宜与压测同窗。
- **2026-12-25 修复后定向复测（非 full）**：8 步缩短版 run_id `20261225T034443-488574000` 8/8 PASS、L7 对账 PASS
  （历史记录，详见 `05-reports/20261225-audit-fix-targeted-retest-report.md`）。
- **资源采样**：`dee4b4eeab` 补列 a/b/s 三槽后，本轮 full 已采到活跃槽 b@8783 有效样本（b CPU max 2495.33% / mem max 964 MiB，
  a/s 恒 0）；a 槽活跃时的真机样本仍未产出（待 a 槽在役 run）。
- 以下为 2026-12-22 历史边界（保留）：
- 2026-12-22 06:00 定时任务已实际执行：smoke 经修复后 PASS；full 前几轮暴露并修复了 ingress 并发、候选
  解析 DB 重试、URSM v2 读瞬时失败/部署关闸、mock 控制超时等问题；审计时（16:3x）修复后 full #9 正在
  跑 L4（已通过 L1–L3），最终结果以 `05-reports/run-summary.json` 为准。
- 2026-12-22 测试后新增的自动化能力（`pipeline`、按 run_id 归档/进度、换槽/SSH 回捞、mock 自愈与导入自检）
  已通过 77 条离线单测、`py_compile` 与离线 CLI 校验；**尚未在真实 full 周期中端到端跑过**（full #9
  启动时加载的是优化前脚本）。
- 隔离模式下的 env-up / seed / run / reconcile 仍未对真实 211/30/32 执行。
- L7 对账 SQL 已按现有库 schema 只读试跑通过；修复后 full #9 的 L7 尚未执行，结果待其完成。
  J4 容量签署仍不在本 runner 采集范围（保持 `UNKNOWN`）。
