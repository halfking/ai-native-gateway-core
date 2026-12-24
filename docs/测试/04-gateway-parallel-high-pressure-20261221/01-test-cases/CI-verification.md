# CI 式交付最终验证模式

目标：每次大版本更新后，用同一套命令完成「预检 → 环境层（需审批）→ 校准/压测 → 对账 → 报告」，
把结果作为交付的最终验证证据。当前 L0 已 PASS；任何环境层动作仍需要 owner 审批。

> **2026-12-22 06:00 起执行口径**：设置 `GWLOAD_TARGET=existing211` 直接使用 211 现有测试网关与
> 现有 `llm_gateway` 库（不搭建隔离 compose 栈、不需要 `GWLOAD_ENV_FILE`；管理员口令取自
> `~/.llm-gateway-211.env`，mock provider 直连 `http://192.168.31.30:<port>`）。
> 未设置 `GWLOAD_TARGET` 时保持原隔离模式行为，本文件旧隔离描述仅作历史保留。

## 模式

| 模式 | 命令 | 是否触达远端 | 用途 |
|---|---|---|---|
| preflight | `bash scripts/gateway-parallel-verify.sh preflight --write-evidence` | 否 | 隔离模式校验 L0 gate、模型/身份/隔离 compose 及 Compose 语法、无占位符（8 项）；`GWLOAD_TARGET=existing211` 校验目标模式、管理员 env 文件、模型/身份/mock 计划（6 项）；产出 `05-reports/preflight.json` |
| preflight --live | `... campaign_ctl.py preflight --live [--write-evidence]` | 只读 SSH | 隔离模式检查 211 镜像/Compose、30 python3、32 python3/curl；existing211 检查 211 活跃端口 `/healthz`、`acc-pg17/llm_gateway` 20 个 schema 对象、30/32 python3、32 curl；不启动任何服务、不写库 |
| plan | `bash scripts/gateway-parallel-verify.sh plan --mode smoke` | 否 | 输出阶段计划 JSON（含 `target`、`gateway_url`、`inject`/`allow_error_classes`/`rotation`/`reconcile`，不执行） |
| 单测 | `python3 -m unittest .../runner/test_campaign.py .../runner/test_routing_reliability.py` | 否 | 105 条离线单测（含 existing211、mock 控制批量/重试/核验、换槽分类、SSH 摘要回捞、pipeline 重试门禁、报告阶段矩阵、fault_evidence、资源采样、白名单对账、seed 凭据状态自愈、R-12 受影响会话映射回归等） |
| smoke / verify | `bash scripts/gateway-parallel-verify.sh verify` | 需审批 | `preflight --live` + 180s 压缩校准（healthy 60s → 500 故障 30s → 恢复 90s）→ `report`；全程持有 campaign 互斥锁 |
| pipeline | `... campaign_ctl.py pipeline [--smoke-attempts 3] [--full-attempts 3]` | 需审批 | 先跑 smoke 门禁，通过后自动跑 full；仅对基础设施失败（mock/SSH 异常、211 换槽）做有界重试，流量/产品失败立即停止；产出 `pipeline-summary.json` |
| full | `... campaign_ctl.py run --mode full`（前置 env-up/seed；完整证据可加 `GWLOAD_KEEP_GOING=1 GWLOAD_RESOURCE_SAMPLING=1`） | 需审批 | 方案 L1–L7：L5 注入 7 个故障场景与注入/恢复证据校验、L6 每 1800s 轮换 profile、L7 等待 60s 后执行只读对账（11 条断言）；existing211 每步 15s 资源采样 |
| reconcile | `... campaign_ctl.py reconcile`（前置 run 或 `--input/--since/--until`） | 需审批 | 只读查询目标网关库（隔离模式走 compose `gw-loadtest-pg`；existing211 走 `acc-pg17` 的 `llm_gateway`，SQL 均按 `gwload-tenant-` 过滤），产出/刷新 `05-reports/reconciliation.json`；退出码 0/1/3 |
| report | `bash scripts/gateway-parallel-verify.sh report` | 否 | 汇总 `run-summary.json` 与 `reconciliation.json`（若有）生成 `05-reports/campaign-summary.md` |

## 审批闸门

- 环境层统一要求 `GWLOAD_ENV_APPROVED=1`；隔离模式另需 `GWLOAD_ENV_FILE`（受保护文件，权限 0600），
  `GWLOAD_TARGET=existing211` 不需要 env 文件（管理员口令从 `~/.llm-gateway-211.env` 读取，0600、非 symlink）。
  所有环境变量必须在每条命令内联携带（不能依赖跨 shell 的 `export`）。
- 未设置审批时：
  - `campaign.sh verify` 在内存中执行 preflight 与 plan（**不写任何文件**，包括
    `preflight.json` / `plan-*.json` / `run-summary.json`），输出 `PENDING_ENV_APPROVAL`
    （含 `evidence_written: false`）并以退出码 **10** 结束。
  - `env-up / seed / run / env-down / reconcile` 直接以 10 退出。
  - `mock_pool.py up|profile|reset` 以 3 退出。
- 审批通过后 `ci` 流程在 `finally` 中执行 `env-down`：隔离模式停容器/停 mock/删除 `.32` key 文件；
  existing211 模式**只**停 mock 并删除 `.32` key 文件（不执行 compose down、不触碰 211 配置/源码/库数据），
  并传播 `run`/`report` 的退出码（含 `3 = UNKNOWN`，不折叠成 1）。
- 隔离模式 `env-up` 在启动 mock 前先刷新只读 L0 inventory/gate，再做环境前置检查
  （211 compose、镜像或 `GWLOAD_SYNC_SOURCE=1`、30/32 python3、32 curl）；existing211 模式 `env-up` 检查
  211 活跃端口健康、`llm_gateway` 20 个 schema 对象、管理员登录、30/32 python3、32 curl，先回收 campaign
  自有残留 mock（仅 pid 文件认领且命令行仍为 `server-v3.py` 的进程）并确认端口空闲后才启动 mock 池；
  任一失败即拒绝启动并只清理本次已启动的 mock。

## 自动化运行与诊断（2026-12-22 实际测试后审计优化）

- **单命令流水线**：`pipeline` = preflight --live → smoke 门禁 → full → report，每个阶段都走完整
  `env-up → seed → run → report → env-down`（env-down 在 finally 执行）。只有被分类为
  `INFRA_RETRYABLE`（步骤带 `infra_error` / `failure_class=infra_slot_switch`、env-up/seed 异常、清理失败）
  的失败才在重试预算内重试；`TRAFFIC_FAIL`（网关/上游错误）、`GUARD_FAIL`、`UNKNOWN` 不重试，避免用重试掩盖缺陷。
- **互斥锁**：批准后的 `ci`/`pipeline` 在控制机临时目录持有 `fcntl` 文件锁（`gwload-<campaign>.lock`），
  另一个工作流同时启动会以 guard 失败退出；未审批 `ci` 不创建锁、不写仓库任何文件。
- **长步骤可观测**：`run` 每步开始/结束刷新 `05-reports/run-progress.json` 与
  `05-reports/run-summary.partial.json`；正常结束后删除 partial，并把最终摘要按 run_id 归档到
  `05-reports/runs/<run_id>/run-summary.json`（`report` 同时归档 `campaign-summary.md`）。
  长步骤 SSH 使用 `ServerAliveInterval=30 / ServerAliveCountMax=6`；SSH 通道异常时先回捞远端
  `results/<run_id>/<step_id>/summary.json`，成功则按真实 summary 判定而非误报 infra 失败。
- **并行部署换槽识别**：existing211 每步结束后重新探测活跃端口；若与步骤开始时不同则记录
  `gateway_url_after`/`slot_switched=true`，步骤失败时归为 `failure_class=infra_slot_switch`，
  `pipeline` 可据此自动重试该轮。步骤开始前仍按 nginx upstream + 32 `/healthz` 动态探测活跃端口。
- **mock 控制加固**：`mock_pool.py` 批量单 SSH + SSH 级异常重试；`up` 先在 30 主机做 `server-v3.py`
  模块导入自检（提前捕获 Python 3.9 运行时注解错误），`down` 后批量核验端口并报告 `still_up_ports`
  （仍有存活则 cleanup rc=1）；批量 `status`/`profile`/`reset`/`snapshot` 均有界重试。
- **schema 检查覆盖写路径**：required objects 从 16 增至 20，补上 `credentials`、
  `credential_probe_queue`、`node_probe_state`、`model_probe_state`（seed 清理与 URSM 预热会访问）。
- **报告自动完整**：`campaign-summary.md` 增加 runner/mock 总计、步骤失败/中断详情；full 模式输出
  L1–L7 阶段判定表（未执行阶段明确 `NOT_EXECUTED`）；L7 输出断言计数；总体状态与退出码保持
  `PASS/FAIL/UNKNOWN` 分开。
- **审核取证**：`05-reports/harness-audit-20261222.md` 记录逐项「实际测试证据 → 优化 → 回归用例」。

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
2. 取得环境层审批后，隔离模式配置受保护 env 文件、existing211 模式内联
   `GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1`，执行 `verify`（smoke，约 2–4 分钟）。
3. 发布候选需要容量/账务结论时，执行 `env-up → seed → run --mode full → report → env-down`；
   `run --mode full` 的 L7 会自动等待并执行只读对账，也可单独跑 `reconcile`。
   existing211 模式一条命令示例：
   `GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 PYTHONDONTWRITEBYTECODE=1 python3 .../campaign_ctl.py ci --mode smoke`，
   通过后再执行 `... ci --mode full`。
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
  `billing.three_tier*` 开关与 `tenant_whitelist` 自适应（不在白名单要求 org/user=0；
  在白名单严格三层对齐；部分白名单 UNKNOWN）。
- `no_ghost_bills` 拆分 `failed_billed` 与 `missing_request_log`（任一 >0 仍 FAIL）；
  `report` 只采纳 `run.run_id == 当前 run_id` 的对账文件。
- 已知限制：mock-v3 只有聚合计数器，无逐请求回执索引；J4 资源曲线在 existing211 由
  15s 采样器采集（未采集保持 UNKNOWN）；I4 回落分支矩阵未逐场景独立采样。
- 2026-12-24 设计对照与补测方案见
  `20261224-gap-analysis-and-supplement-plan.md`。

## 本地已验证 / 未验证

已执行：
- `python3 -m py_compile .../runner/*.py`
- `unittest` 105 条全绿（2026-12-24 设计对照补强后 104 条；2026-12-25 R-12 harness 修复新增
  `affected_sessions_for_ports` 回归与缩放阈值规格断言后 105 条：含 mock 批量/重试/导入自检/down 核验、
  env-up 残留 mock 回收、runner 活跃时拒绝回收、换槽分类、SSH 摘要回捞、pipeline 仅 infra 重试、报告阶段矩阵、
  schema 20 对象、fault_evidence、资源采样解析、白名单三层断言、ghost 拆分、seed 凭据状态自愈等；
  原 61 条基线全保留）
- `campaign_ctl.py preflight --write-evidence`：隔离模式 `PASS`（8 项本地检查）；
  `GWLOAD_TARGET=existing211 ... preflight`：`PASS`（6 项）
- `GWLOAD_TARGET=existing211 ... preflight --live`：2026-12-21 实跑 `PASS`（11 项：活跃端口 8783 健康、
  `llm_gateway` 16/16 schema 对象（2026-12-22 已扩为 20 对象，4 张新增表在 211 只读确认存在）、
  30/32 Python 3.9.6、32 curl 8.7.1；只读）
- 管理面登录函数实跑 `admin_login_ok=true`（不打印 token）；32 `aiohttp=3.13.5`；mock 池当前 `up_count=0`；
  网关容器到 `192.168.31.30:19080` 返回连接拒绝（仅推断路由可达，实际 mock 连通性待 06:00 启动后实测）
- `campaign_ctl.py plan --mode smoke`：3 步 / 120s；`--mode full`：16 步 / 42060s
- `seed_campaign.py plan`：3 租户 / 6 组织 / 30 用户 / 60 key / 72 模型 offer

未执行（待 2026-12-22 06:00 CST 定时任务或环境层实际执行）：
- 启动 mock 池、existing211 下的身份 SQL/管理面种子、真实 smoke/full 压测与 L7 对账
- existing211 下的真实数据写入（预计保留 `gwload-*` 租户/组织/用户/钱包、`gwload-mock-*` provider/
  credential/model offer 与 60 把 campaign API key）

隔离模式 `env-up` 在启动 mock 前会重新运行只读 L0 inventory/gate；existing211 模式不运行隔离 L0，
但启动前会重新探测 211 活跃端口/库 schema/管理员登录，任一失败即拒绝启动。
