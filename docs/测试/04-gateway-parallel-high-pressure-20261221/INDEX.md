# 网关并行高压压测 campaign

- campaign_id: `gateway-parallel-high-pressure-20261221`
- status: `L0_PASS_READY_FOR_ENVIRONMENT`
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

- 入口：`bash scripts/gateway-parallel-verify.sh preflight|plan|verify|env-up|seed|run|reconcile|report|env-down`
- 离线模式：`preflight`（8 项本地检查 PASS）、`preflight --live`（只读追加 211 镜像/Compose、30/32 前置检查）、
  `plan --mode smoke|full`、38 条 `unittest`
- CI 式模式：`verify`（smoke：healthy 60s → 500 故障 30s → 恢复 30s）；`full` 覆盖 L1–L7 默认时长：
  L5 注入 7 个故障场景、L6 每 1800s 轮换 profile、L7 等待 60s 后执行只读对账（11 条断言，PASS/FAIL/UNKNOWN）
- 环境层动作（env-up/seed/run/reconcile/env-down）需 `GWLOAD_ENV_APPROVED=1` 与受保护 `GWLOAD_ENV_FILE`（0600）；
  未审批 `ci/verify` 返回 10 且不写任何文件
- 每次 run 为每个阶段生成独立的请求种子；env-up 在失败时只清理由本次调用取得的 mock、compose、配置和源码目录所有权
- 已落地脚本：`runner/campaign_lib.py`、`runner/load_runner.py`、`runner/mock_pool.py`、
  `runner/seed_campaign.py`、`runner/reconcile.py`、`runner/campaign_ctl.py`、`runner/campaign.sh`、
  `runner/test_campaign.py`
- 用例与 CI 说明：`01-test-cases/L1-L7-campaign.md`、`01-test-cases/CI-verification.md`
- 离线证据：`05-reports/preflight.json`、`05-reports/plan-smoke.json`
