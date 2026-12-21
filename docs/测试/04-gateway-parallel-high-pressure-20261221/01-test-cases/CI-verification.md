# CI 式交付最终验证模式

目标：每次大版本更新后，用同一套命令完成「预检 → 环境层（需审批）→ 校准/压测 → 对账 → 报告」，
把结果作为交付的最终验证证据。当前 L0 已 PASS；任何环境层动作仍需要 owner 审批。

## 模式

| 模式 | 命令 | 是否触达远端 | 用途 |
|---|---|---|---|
| preflight | `bash scripts/gateway-parallel-verify.sh preflight --write-evidence` | 否 | 校验 L0 gate、模型/身份/隔离 compose 及 Compose 语法、无占位符；8 项本地检查；产出 `05-reports/preflight.json` |
| preflight --live | `... campaign_ctl.py preflight --live [--write-evidence]` | 只读 SSH | 在本地 8 项之外检查 211 镜像/Compose、30 python3、32 python3/curl；不启动任何服务、不写库 |
| plan | `bash scripts/gateway-parallel-verify.sh plan --mode smoke` | 否 | 输出阶段计划 JSON（含 `inject`/`allow_error_classes`/`rotation`/`reconcile`，不执行） |
| 单测 | `python3 -m unittest .../runner/test_campaign.py` | 否 | 38 条离线单测（含 1 条「未审批 ci 不写文件」、1 条钱包 delta 键名对拍） |
| smoke / verify | `bash scripts/gateway-parallel-verify.sh verify` | 需审批 | `preflight` + 120s 压缩校准（healthy → 500 故障 → 恢复）→ `report` |
| full | `... campaign_ctl.py run --mode full`（前置 env-up/seed） | 需审批 | 方案 L1–L7：L5 注入 7 个故障场景、L6 每 1800s 轮换 profile、L7 等待 60s 后执行只读对账（11 条断言） |
| reconcile | `... campaign_ctl.py reconcile`（前置 run 或 `--input/--since/--until`） | 需审批 | 只读查询隔离 PG（211 compose 容器内 `psql`），产出/刷新 `05-reports/reconciliation.json`；退出码 0/1/3 |
| report | `bash scripts/gateway-parallel-verify.sh report` | 否 | 汇总 `run-summary.json` 与 `reconciliation.json`（若有）生成 `05-reports/campaign-summary.md` |

## 审批闸门

- 环境层统一要求 `GWLOAD_ENV_APPROVED=1` 与 `GWLOAD_ENV_FILE`（受保护文件，权限 0600）。
- 未设置审批时：
  - `campaign.sh verify` 在内存中执行 preflight 与 plan（**不写任何文件**，包括
    `preflight.json` / `plan-*.json` / `run-summary.json`），输出 `PENDING_ENV_APPROVAL`
    （含 `evidence_written: false`）并以退出码 **10** 结束。
  - `env-up / seed / run / env-down / reconcile` 直接以 10 退出。
  - `mock_pool.py up|profile|reset` 以 3 退出。
- 审批通过后 `ci` 流程在 `finally` 中执行 `env-down`（停容器、停 mock、删除 `.32` 上的 key 文件），
  并传播 `run`/`report` 的退出码（含 `3 = UNKNOWN`，不折叠成 1）。
- `env-up` 在启动 mock 前先刷新只读 L0 inventory/gate，再做环境前置检查
  （211 compose、镜像或 `GWLOAD_SYNC_SOURCE=1`、30/32 python3、32 curl）；任一失败即拒绝启动并清理。

## 退出码

| 退出码 | 组件 | 含义 |
|---:|---|---|
| 0 | 全部 | PASS |
| 1 | 全部 | FAIL（未解释错误、步骤失败、对账 FAIL、工作流失败） |
| 2 | load_runner/seed/ctl | guard 失败或 auth_error |
| 3 | `campaign_ctl.py run/reconcile/report` | **UNKNOWN**（对账查询缺证据、断言无法判定等；与 PASS/FAIL 分开） |
| 3 | `mock_pool.py` / `seed_campaign.py` / `load_runner.py` | 缺少 `GWLOAD_ENV_APPROVED=1` |
| 10 | `campaign_ctl.py`（`ci/env-up/seed/run/env-down/reconcile`） | 缺少环境层审批 |

## 建议的大版本发布链路

1. 合并/构建完成，在控制机执行 `preflight` + `plan`（永远可跑，无副作用）。
2. 取得环境层审批后，配置受保护 env 文件，执行 `verify`（smoke，约 2–4 分钟）。
3. 发布候选需要容量/账务结论时，执行 `env-up → seed → run --mode full → report → env-down`；
   `run --mode full` 的 L7 会自动等待并执行只读对账，也可单独跑 `reconcile`。
4. 把 `05-reports/preflight.json`、`run-summary.json`、`reconciliation.json`、
   `reconciliation-input.json`、`campaign-summary.md` 与各 round 的 `summary.json` 作为交付证据归档。

## L7 对账口径与已知限制

- 断言（11 条）：`request_log_presence`、`request_log_key_coverage`、
  `request_log_runner_accounting`、`session_turn_complete`、`idempotency_no_duplicate_consume`、
  `tenant_ledger_matches_credits`、`three_tier_ledger_consistency`、`no_ghost_bills`、
  `retry_queue_converged`、`wallet_delta_reconciles`、`mock_receipt_aggregate`。
- 每条断言输出 `PASS / FAIL / UNKNOWN`，总体按 `FAIL > UNKNOWN > PASS` 取状态。
- 账本读取 `credit_ledger_hot UNION ALL credit_ledger`；请求/会话读取
  `request_logs_with_current_month` / `session_turns_with_current_month`；三层断言按当前
  `billing.three_tier*` 开关自适应。
- 已知限制：mock-v3 只有聚合计数器，无逐请求回执索引；J4 资源曲线未采集，容量保持 UNKNOWN；
  I4 回落分支矩阵未逐场景独立采样。

## 本地已验证 / 未验证

已执行：
- `python3 -m py_compile .../runner/*.py`
- 38 条 `unittest` 全绿（guard、会话计划、payload/header、错误分类、汇总/退出码、种子计划与
  credential 模型 offer 路由/409 key 恢复、L5 注入/L6 轮换计划、mock 控制、live preflight、
  L7 对账断言与 PASS/FAIL/UNKNOWN、report、离线 CLI 与审批闸门、未审批 ci 零文件写入）
- `campaign_ctl.py preflight --write-evidence`：`PASS`（8 项本地检查全部通过，无远端操作）
- `campaign_ctl.py plan --mode smoke`：3 步 / 120s；`--mode full`：16 步 / 42060s
- `seed_campaign.py plan`：3 租户 / 6 组织 / 30 用户 / 60 key / 72 模型 offer

未执行（需环境层审批）：
- 启动 mock 池、211 独立 compose 栈、SQL 种子、admin API 种子、真实 smoke/full 压测
- `preflight --live` 对真实 211/30/32 的 SSH 检查（单测用 fake runner 覆盖）
- L7 SQL 对真实隔离库 schema 的执行（当前仅离线构造与纯函数单测）

`env-up` 在启动 mock 前会重新运行只读 L0 inventory/gate。如果生产端口或旧 mock/provider
路径重新可达，环境层启动会被拒绝，不会启动 campaign 服务。
