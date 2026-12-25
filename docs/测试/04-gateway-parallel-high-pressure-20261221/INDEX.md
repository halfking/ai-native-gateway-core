# 网关并行高压压测 campaign

> **2026-12-22 06:00 CST 定时任务执行口径（最新，覆盖旧的隔离方案）**：不搭建 `gw-loadtest-*` 隔离栈、
> 不使用隔离 PG/Redis/egress proxy、不新增隔离防火墙；直接使用 211 现有测试网关（活跃槽端口自动探测
> 8781/8783/8784，当前 8781（a 槽，2026-12-25））和现有 `llm_gateway` 库（容器 `acc-pg17`），写入 campaign 前缀测试数据后压测。
> 运行 env：`GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1`；管理面用 `~/.llm-gateway-211.env` 的
> `DD_ADMIN_PASSWORD` 走 `POST /api/auth/token` 取 JWT（不打印、不落盘）；mock provider 基址直连
> `http://192.168.31.30:<19080..19091>`。隔离方案文档与 L0 证据仅作历史保留，不用于本次执行。

- campaign_id: `gateway-parallel-high-pressure-20261221`
- status: `EXECUTED_20261225_AUDIT_FIX_V9_RLIVE_12OF12_FULL_PENDING`（2026-12-25 批判式审计修复与复测：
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
  `plan --mode smoke|full`、114 条 `unittest`（`test_campaign.py` 95 + `test_routing_reliability.py` 19）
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
