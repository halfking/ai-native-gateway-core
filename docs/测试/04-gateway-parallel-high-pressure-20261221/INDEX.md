# 网关并行高压压测 campaign

> **2026-12-22 06:00 CST 定时任务执行口径（最新，覆盖旧的隔离方案）**：不搭建 `gw-loadtest-*` 隔离栈、
> 不使用隔离 PG/Redis/egress proxy、不新增隔离防火墙；直接使用 211 现有测试网关（活跃槽端口自动探测
> 8781/8783/8784，当前 8783）和现有 `llm_gateway` 库（容器 `acc-pg17`），写入 campaign 前缀测试数据后压测。
> 运行 env：`GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1`；管理面用 `~/.llm-gateway-211.env` 的
> `DD_ADMIN_PASSWORD` 走 `POST /api/auth/token` 取 JWT（不打印、不落盘）；mock provider 基址直连
> `http://192.168.31.30:<19080..19091>`。隔离方案文档与 L0 证据仅作历史保留，不用于本次执行。

- campaign_id: `gateway-parallel-high-pressure-20261221`
- status: `EXECUTED_20261222_SMOKE_PASS_FULL_FAIL`（10:16 快照：smoke 第 3 轮 PASS；前 3 轮 full FAIL；
  后续缺陷修复后 full #9 于 14:39 重跑，审计时（16:3x）已通过 00–05 步、L4 运行中，最终结果以
  `05-reports/run-summary.json` 为准；历史报告见 `05-reports/final-report-20261222.md`，缺陷见 `06-defects/`）
- harness 审计/自动化：`05-reports/harness-audit-20261222.md`（2026-12-22 实际测试后的脚本审计与优化）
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
  `plan --mode smoke|full`、77 条 `unittest`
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
