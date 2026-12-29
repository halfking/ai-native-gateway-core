# 网关并行高压压测 campaign

> **2026-12-22 06:00 CST 定时任务执行口径（最新，覆盖旧的隔离方案）**：不搭建 `gw-loadtest-*` 隔离栈、
> 不使用隔离 PG/Redis/egress proxy、不新增隔离防火墙；直接使用 211 现有测试网关（活跃槽端口自动探测
> 8781/8783/8784，当前 8783（b 槽，2026-12-25 20:3x 起，build 3559））和现有 `llm_gateway` 库（容器 `acc-pg17`），写入 campaign 前缀测试数据后压测。
> 运行 env：`GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1`；管理面用 `~/.llm-gateway-211.env` 的
> `DD_ADMIN_PASSWORD` 走 `POST /api/auth/token` 取 JWT（不打印、不落盘）；mock provider 基址直连
> `http://192.168.31.30:<19080..19091>`。隔离方案文档与 L0 证据仅作历史保留，不用于本次执行。

- campaign_id: `gateway-parallel-high-pressure-20261221`
- status: `EXECUTED_20261225_PROBE_QUEUE_FIX_RLIVE_8OF12_FULL_FAIL`（2026-12-25 晚：探测队列远期 ready 行修复
  `0eae27b0ea` → 收紧 24h 上界 `8ec93e7389`，211 部署 build 3558 → 3559（b@8783，`/version` `2.6.22-8ec93e73-dirty-20261225-3559`）；
  修复上线即自愈僵尸行 8796705（日志 `pulled forward … queue_id=8796705`，无人工 DB 写）；R-LIVE 单 run 复跑
  `20261225T203928-40631` **8 PASS / 4 FAIL**（R-05 边界方差 49>45、R-08 auth 冷却 20min vs 1080s、R-09/R-10 级联；未达单 run 12/12）；
  **full L1–L7 重跑 `20261225T134051-790513000` 总体 FAIL**（16 步 4 PASS / 12 FAIL；L6 soak 21600s PASS、响应尾超时未复现；
  L7 对账 9 PASS / 2 FAIL：`missing_request_log=4`（v8 258→4，4 条全在 L6 soak，账本 consume 已成、2 条 billing_retry_queue
  deduct_credits 超时重试 completed、request_log 无补写路径）、`request_log_key_coverage` 缺 1 条 client_request_id）；
  健康路径延迟放大 ~4× 归因 211 共享 PG 积压（journey outbox 1,259,895 行、metrics pending/refresh 31 万条、projection 30s 超时）；
  `ci` finally env-down 21:54:50Z（mock 停、`api_keys.json` 删）；报告：`05-reports/20261225-l476-probe-queue-fix-rlive-full-report.md` / `.html`；
  历史：`EXECUTED_20261225_AUDIT_FIX_V9_RLIVE_12OF12_FULL_PENDING`（2026-12-25 批判式审计修复与复测：
  修复提交 `81ac511fb2`（R-07 二次缺陷 quotaOpened + 超时口径 150s + 503 归因）、`dee4b4eeab`（资源采样 a 槽）、
  `51722c39fa`（quotaOpened 无锁 atomic）、`8282891d3e`（R-11 harness 恢复顺序 + 故障尝试按流量有界 + warmup 30s）；
  合并主干 `1ac892fae8`；v9 定向 L 8 步 **8/8 PASS**、L7 对账 **11/11 PASS**（`20261225T034443-488574000`）；
  R-LIVE 主 run `20261225T124657-61001` **11 PASS / 1 FAIL**（R-11 harness 缺陷，保留在案）＋ 修复后 R-11 重跑
  `20261225T140657-52057` **PASS** ⇒ **12/12 PASS**；154 无感部署 `3556-51722c39` seq 3556 active 8781；
  离线测试 114 条 OK（test_campaign 95 + test_routing_reliability 19）；full L1–L7 11.7h 修复后未重跑仍为遗留；
  报告：`05-reports/20261225-audit-fix-targeted-retest-report.md` / `.html`；
  历史：`EXECUTED_20261224_GAP_SUPPLEMENT_FULL_FAIL`（full `20261224T102130-416952000` 15/16 步 8 PASS/7 FAIL，
  L6 rotation_error 早停、L7 inline 未执行、回顾对账 8 PASS/2 FAIL/1 UNKNOWN；v8 R-LIVE 首跑 5 PASS/7 FAIL
  `20261224T164710-44238`，v8 基线 `20261225T105650-56457` 6 PASS/6 FAIL；详见 `05-reports/20261224-full-gap-test-report.md`）
- harness 审计/自动化：`05-reports/harness-audit-20261222.md`（2026-12-22 实际测试后的脚本审计与优化）
- 设计对照/遗漏路径/补测方案：`01-test-cases/20261224-gap-analysis-and-supplement-plan.md`
  （2026-12-24：keep-going、fault_evidence、J4 资源采样、白名单对账、ghost 拆分、配额注入修正、seed 自愈）
- 补强后执行报告（full + R-LIVE + 回顾对账）：`05-reports/20261224-full-gap-test-report.md`
  （HTML 可视化：`05-reports/20261224-full-gap-test-report.html`）
- 2026-12-25 批判式审计/修复与 v9 定向复测 + R-LIVE 复跑报告：`05-reports/20261225-audit-fix-targeted-retest-report.md`
  （HTML 图表总结：`05-reports/20261225-audit-fix-targeted-retest-report.html`）
- 2026-12-28 路由记忆/异常转移/自动切回 批判式审计与修复报告：
  `05-reports/20261228-routing-reliability-critical-audit-report.md`
  （HTML 图表总结：`../../audit/2026-12/2026-12-28-路由记忆与回切-批判式审计总结.html`；
  产品修复：模型级实时回切/跨请求降级/三协议接线/熔断持锁复核；runner/mock 修复：R-10 确定性全断、注入与 failover 观测断言、
  场景 session 隔离、目标凭据轮转、R-03 slow 字段、恢复窗口；离线 Go 与 Python 26 条全绿；**2026-12-29 真机复跑**：211 活跃槽 `2.6.22-e66f580a-20261228-3575`（含 `1dd887c319` 及之后修复）、30 mock 池已重启加载新字段，单 run 全 12 场景 `20261229T004338-13655` = **9 PASS / 2 FAIL / 1 UNKNOWN**（R-03 FAIL `failover_observed=0`：slow 5–30s < `UpstreamTimeout=150s` 不触发 failover；R-10 FAIL recovery-1 8 个 `upstream_blocked` 未在 recovery allowed=[]，已补规格+单测待下次验证；R-12 UNKNOWN warmup `db_coverage=0.6058`；其余 9 PASS）；**full L1–L7 默认时长重跑 `20261228T175246-879342000` 总体 FAIL**（15 步 10 PASS / 5 FAIL；步 00 在 `2.6.22-e66f580a-20261228-3575`，步 01–14 换槽到 `2.6.22-24de6d25-20261229-3576`；FAIL＝06-L4、07-single_provider_500、11-all_bad、12-broken_stream 熔断 `error_rate_window` 未放宽阈值，14-L6-soak 熔断于 `failure_class=infra_slot_switch`：并行蓝绿部署杀 8783 槽致 02:42:43Z 全 network_error；L7 对账 10 PASS / 1 FAIL，唯一 `no_ghost_bills` `missing_request_log=828` 全落在 02:39:08–02:42:46Z 存储退化窗）
- 2026-12-25 晚 探测队列远期行修复 + 211 部署 + R-LIVE 单 run 复跑 + full L1–L7 重跑报告：
  `05-reports/20261225-l476-probe-queue-fix-rlive-full-report.md`
  （HTML 图表总结：`05-reports/20261225-l476-probe-queue-fix-rlive-full-report.html`；
  R-LIVE 证据 `05-reports/routing-reliability/20261225T190334-23520/`、`20261225T203928-40631/`；
 full 摘要 `05-reports/run-summary.json`、`05-reports/reconciliation.json`、`05-reports/campaign-summary.md`、`05-reports/rounds/`；
 full FAIL 根因机制见报告 §5.5.1：211 journey outbox claim 查询退化为 Seq Scan（单事务 6.69 s）而 drainer 轮询 1 s/批 32
 ⇒ 认领上限 ≈4.8 行/s vs 到达峰值 55.3 行/s，1,379,083 行**一行未被认领**（attempts=0），积压自 12-24 18:00Z 起从未排空
 ⇒ v8 基线 PASS / 本轮 FAIL 的差异由「DB 是否空」解释，非本轮代码改动）
- source_plan: `../../../.planning/2026-12-21-gateway-parallel-load-test-plan/gateway-parallel-high-pressure-approval-plan.md`
- model_prefix: `__gwload_20261221__`
- pressure_traffic_started: `false`
- real_provider_calls: `forbidden`
- production_write: `forbidden`

## Fixed topology

| host | role | endpoint | state |
|---|---|---|---|
| current host | control, plan, evidence | local workspace | active |
| 192.168.31.32 | synthetic request client | SSH-prepared runner host | campaign PF blocks legacy direct egress, L0 PASS |
| 192.168.31.30 | mock provider host | Python mock-v3 on 19080–19091 | L0 evidence complete, not started |
| 192.168.31.211 | isolated gateway stack | dedicated gateway port 18881 | ports checked, allowlist PASS on 211, stack not started |
| 192.168.31.211 existing stack | read-only session sample source | existing 443/8781/8783/8784 | no test traffic |

## Current gate

L0 is PASS after a privileged, campaign-owned PF anchor on 192.168.31.32 blocks 192.168.31.30:8086/8090/8899. This phase still does not start the pressure runner, send model requests, change the existing 211 stack, or read raw production session bodies. Independent mock, gateway, PG and Redis startup requires a separate environment approval. The 211 campaign chain was re-applied after a 15:01 UTC read found it absent, then passed again at 15:03:33 UTC.

## Evidence index

- `05-reports/l0-inventory.json` records the host and port checks.
- `05-reports/l0-gate.json` records the machine-evaluated L0 decision and blockers.
- `05-reports/l0-command-log.txt` records commands and exit codes without secrets.
- `05-reports/l0-compose-config.txt` records the offline compose topology after placeholder scrubbing.
- `05-reports/model-guard-positive.json` and `05-reports/model-guard-negative.txt` record model namespace controls.
- `05-reports/l0-report.md` records the gate decision and open items.
- `05-reports/l0-firewall-allowlist.txt` records the reversible 211 firewall change and before/after state.
- `03-env-deploy/isolated-stack.env.example` contains placeholders only.
- `03-env-deploy/compose.gateway-isolated.yml` defines the independent 211 stack.
- `03-env-deploy/firewall-check.md` records the host firewall evidence, applied allowlist and rollback path.
- `02-test-data/seeds/model-registry.json` is the model-prefix source of truth.
- `runner/model_guard.py` rejects any model outside the campaign prefix.
- `05-reports/l0-report.md` records the PASS gate, client PF anchor and remaining environment-approval boundary.

## 可重复测试 harness（离线已校验）

- 入口：`bash scripts/gateway-parallel-verify.sh preflight|plan|verify|pipeline|env-up|seed|run|reconcile|report|env-down`
- 离线模式：`preflight`（默认隔离模式 8 项本地检查；`GWLOAD_TARGET=existing211` 时为 6 项本地检查 PASS）、
  `preflight --live`（只读追加检查；existing211 下探测活跃端口、20 个 schema 对象、30/32 python3、32 curl）、
  `plan --mode smoke|full`、193 条 `unittest`（`test_campaign.py` 95 + `test_routing_reliability.py` 27 + `test_verify_fixes.py` 71）
- CI 式模式：`verify`（smoke：healthy 60s → 500 故障 30s → 恢复 30s）；`full` 覆盖 L1–L7 默认时长：
  L5 注入 7 个故障场景、L6 每 1800s 轮换 profile、L7 等待 60s 后执行只读对账（11 条断言，PASS/FAIL/UNKNOWN）
- 自动化流水线：`pipeline` 先跑 smoke 门禁再跑 full，仅对基础设施失败（mock/SSH 异常、并行部署换槽）
  做有界重试，流量/产品失败不重试；每轮进度写 `run-progress.json`/`run-summary.partial.json`，
  最终摘要与报告按 run_id 归档到 `05-reports/runs/<run_id>/`；批准后的 `ci`/`pipeline` 持有
  `fcntl` 互斥锁并先执行只读 `preflight --live`
- 环境层动作（env-up/seed/run/reconcile/env-down）需 `GWLOAD_ENV_APPROVED=1`：
  - 默认隔离模式另需受保护 `GWLOAD_ENV_FILE`（0600）；未审批 `ci/verify` 返回 10 且不写任何文件
  - `GWLOAD_TARGET=existing211`：无需 env 文件；env-up 只启动 30 的 mock 池并校验 211 健康/库/管理员登录，
    seed 通过 `acc-pg17` 写身份 SQL 再在 32 调管理面创建 provider/credential/model offer/key，env-down 只停 mock
    并删 32 上的 `api_keys.json`，不触碰 211 compose/配置/源码/库数据
- 每次 run 为每个阶段生成独立的请求种子；existing211 下每步重新探测 211 活跃端口并内联
  `GWLOAD_TARGET=existing211 GWLOAD_GATEWAY_URL=...`；env-up 失败时只清理由本次调用取得的 mock 等所有权
- 已落地脚本：`runner/campaign_lib.py`、`runner/load_runner.py`、`runner/mock_pool.py`、
  `runner/seed_campaign.py`、`runner/reconcile.py`、`runner/campaign_ctl.py`、`runner/campaign.sh`、
  `runner/test_campaign.py`
- 用例与 CI 说明：`01-test-cases/L1-L7-campaign.md`、`01-test-cases/CI-verification.md`
- 离线证据：`05-reports/preflight.json`、`05-reports/plan-smoke.json`

## 固化验证入口（Phase 12/13 遗留修复：R-08 / outbox / request_log 重试）

- 入口：`bash scripts/gateway-parallel-verify.sh verify-fixes unit|preflight|live|all|deploy`
  （实现在 `runner/verify_fixes.py`；退出码 `0=PASS / 1=FAIL / 2=BLOCKED`）
  - `unit`：离线 Go 单测（credential / requestjourney / telemetry）＋ `cmd/gateway` 探针恢复守卫用例
    ＋ 两条 `-race` 用例 ＋ `go build ./cmd/gateway/` ＋ 11 个自有文件 `gofmt -l`
  - `preflight`：只读检查 211 活跃槽版本（`--expect-sha` / `VERIFY_EXPECT_SHA`）、
    `telemetry_request_log_retry_total{outcome=success|dropped|exhausted|replaced}` 与
    `request_journey_observation_outbox_{claim_total,ack_total,claim_failure_total}` 指标已注册、
    outbox 两次采样（默认 15s）排空进度、共享 PG 维护状态（长 idle-in-transaction、卡死 autovacuum）
    与表膨胀（只记 `WARN` 并打印证据，不阻断 live）、`api_keys` 列表查询（与 `admin/keys.go` listKeys
    同形）`EXPLAIN ANALYZE` 连续 3 次取最大值（>5000ms 网关超时 ⇒ `BLOCKED`，不启动 live）
  - `live`：先跑 preflight（非 PASS 即中止），再以 `GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1`
    运行 `routing_reliability.py --scenario R-08-auth-401`，`finally` 必跑 `campaign_ctl.py env-down`；
    判定＝runner rc=0 ＋ `status=PASS` ＋ 恢复耗时 ≤ `--expect-window-seconds`（默认 1080s）＋ 无 FAIL 检查项
  - `all`：`unit -> preflight -> live`，任一 FAIL/BLOCKED 即停
  - `deploy`：干净工作树守卫（可用 `--allow-dirty`）＋ 标准 `DD_SSH_TARGET=211 scripts/deploy-211.sh`
    ＋ PATH 前置 `/opt/homebrew/bin:/usr/local/bin:/usr/local/go/bin`（规避非交互 shell 找不到 docker/node）
- 离线单测：`test_verify_fixes.py` 71 条（纯函数判定＋模拟外部命令，不联网/不 SSH/不碰 DB）
- 使用说明：`scripts/README-testing.md`「4. gateway-parallel-verify.sh」；本轮实测记录与 211 现状见
  `.planning/2026-12-21-gateway-parallel-load-test-plan/progress.md` Phase 13/14

