# Gateway parallel high-pressure harness 审计与自动化优化（2026-12-22）

- 审计对象：`docs/测试/04-gateway-parallel-high-pressure-20261221/runner/` 与入口脚本
- 审计依据：2026-12-22 06:00 CST 定时任务的实际 smoke/full 轮次证据（`05-reports/`、`06-defects/`、
  `/tmp/gwload-ci-full*.log`、32 主机 `results/` 记录，以及 211/30/32 只读核对）
- 审计时运行状态：修复后 full #9（`ci --mode full`，14:39 启动）仍在运行，已通过 00–05 步、正在跑
  `06-L4-healthy`（7200s）；本次脚本优化未中断该进程，full #9 加载的是优化前脚本。

## 1. 实际测试暴露的 harness 问题

| # | 实际证据 | 问题 | 处置 |
|---|---|---|---|
| A1 | smoke #1：30 主机 Python 3.9 加载 `server-v3.py` 抛延迟注解 `TypeError`，12 端口未起 | mock 启动前无主机侧导入自检，失败要到 `env-up` 后才出现 | `mock_pool.py::action_up` 在 scp 后先执行模块导入自检（不跑 `__main__`），失败即带输出中止；`unittest` 新增失败即停用例 |
| A2 | full #6 / #8：`mock_pool.py snapshot/profile` 180s 超时；`mock_snapshot_error` 被记在 PASS 步骤上 | 旧版逐端口 SSH 建连（12–36 次）在慢 SSH 下超时；部分修复后，批量传输层异常仍直接失败不重试 | `_http_batch_with_retry` 对 SSH/批量异常做有界重试（3 次）；`campaign_ctl.mock_pool` 对超时/rc=1 瞬时错误重试 1 次（guard rc=2/3 不重试）；`snapshot` 调用去掉空 `--out ""` 参数 |
| A3 | full #7：`CAMPAIGN_GUARD_FAIL campaign mock ports are already in use`；full #8 `env-down` 只报告 `stopped_ports:[19085]` 且 rc=0 | 中断后残留 campaign mock 使下一轮 env-up 直接失败；旧 `action_down` 逐端口 SSH 且 stop 后不核验端口 | `_ensure_mock_pool_free` 在 env-up 启动前回收 campaign 自有残留（`mock_pool.down` 仅认领 pid 文件且命令行含 `server-v3.py` 的进程），仍有端口占用则 fail-closed（非 campaign 不误杀）；`action_down` 批量停后 1 次健康核验并返回 `still_up_ports`，状态非 `down` 时 cleanup rc=1 |
| A4 | full #5：runner 直连旧活跃槽 `8783`，并行车道蓝绿切换后该槽退出，产生 45 条 `network_error` | 步骤中途活跃槽被并行部署切换时，失败被当成普通流量失败，无法自动重试 | existing211 每步结束后重新探测活跃端口，记录 `gateway_url_after` 与 `slot_switched`；步骤失败时标 `failure_class=infra_slot_switch` + `infra_error`，供 pipeline 仅对基础设施失败重试 |
| A5 | 每轮 full 手工重跑并重定向 `/tmp/gwload-ci-full2..9.log`；旧证据被新轮覆盖，靠手动备份 `/tmp/gwload-backup-*` | 无单命令 smoke→full 编排、无互斥保护、无历史归档与长步骤进度 | 新增 `pipeline` 命令（smoke 门禁→full，仅 `INFRA_RETRYABLE` 重试，`TRAFFIC_FAIL`/`GUARD_FAIL`/`UNKNOWN` 不重试）；批准后的 `ci`/`pipeline` 持 `fcntl` 互斥锁；`run` 每步写 `run-progress.json` 与 `run-summary.partial.json`，结束后按 run_id 归档 `runs/<run_id>/run-summary.json`；`report` 归档 `campaign-summary.md` |
| A6 | `preflight.json` 实际为 `live:false`；已批准 `ci` 未先跑实时只读预检 | 活跃端口/库/工具链问题要到 env-up 才暴露 | 已批准 `ci` 先执行 `preflight --write-evidence --live`；未审批路径保持离线且不写任何文件/不建锁 |
| A7 | full #9 seed 写 `credentials` 与 `credential_probe_queue`/`node_probe_state`/`model_probe_state`，但 schema 检查只覆盖 16 个对象 | 这些表缺失会在 seed 阶段才失败 | `EXISTING_REQUIRED_OBJECTS` 扩为 20（新增 4 张表，已在 211 只读确认存在） |
| A8 | L4 7200s / L6 21600s 通过单条 ssh 连接等待；若 SSH 通道断开，runner 可能已完成却被误判失败 | 长步骤 SSH 无保活、失败后不回捞远端 summary | `ssh_run` 增加 `ServerAliveInterval=30` / `ServerAliveCountMax=6`；调用异常时读取 32 主机 `results/<run_id>/<step_id>/summary.json`，有效则按真实 summary 判定并记录 `invocation_error` |
| A9 | 自动 `campaign-summary.md` 只列已执行步骤，full 失败时不展示未执行的 L1–L7 阶段、L7 断言计数与 infra 失败详情 | 报告不完整，需要人工写 `final-report-20261222.md` 补矩阵 | 报告增加 runner/mock 总计、步骤失败/中断详情、full 模式 L1–L7 阶段判定表（未执行标 `NOT_EXECUTED`）、L7 断言 `PASS/FAIL/UNKNOWN` 计数；按 run_id 归档 |

## 2. 未改动边界

- 未修改网关产品代码、211 schema/凭据/配置、30 mock 服务脚本；未启动/停止/重启任何服务。
- 未修改 `05-reports/` 中被运行中 full #9 写入的产物，也未包含进本次提交。
- 测试数据保留口径不变：不删除 211 库中 `gwload-*` 数据；`env-down` 仍只停 mock、删 32 `api_keys.json`。
- 不使用稳定 nginx 443 域名入口替代活跃槽探测：保持既有约束「只允许 runner 探测到的活跃网关 URL」，
  中途换槽以检测 + infra 重试处理。

## 3. 自动化使用方式

```bash
# 离线门禁（无副作用）
python3 -m py_compile docs/测试/04-gateway-parallel-high-pressure-20261221/runner/*.py
PYTHONDONTWRITEBYTECODE=1 python3 -B -m unittest \
  docs/测试/04-gateway-parallel-high-pressure-20261221/runner/test_campaign.py

# 后续定时/CI 单命令（existing211）：smoke 门禁 -> full，仅 infra 失败有界重试
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 PYTHONDONTWRITEBYTECODE=1 \
  python3 -B docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign_ctl.py \
  pipeline --smoke-attempts 3 --full-attempts 3

# 运行中观察
cat docs/测试/04-gateway-parallel-high-pressure-20261221/05-reports/run-progress.json
cat docs/测试/04-gateway-parallel-high-pressure-20261221/05-reports/pipeline-summary.json

# 单轮分阶段（保持兼容）
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 PYTHONDONTWRITEBYTECODE=1 \
  python3 -B docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign_ctl.py ci --mode smoke
```

退出码语义不变：`0 PASS / 1 FAIL / 2 guard / 3 UNKNOWN（run/reconcile/report）或缺少审批（mock_pool/seed/load_runner） / 10 缺少环境层审批`。
失败分类：`INFRA_RETRYABLE`（步骤 `infra_error` 或 `infra_slot_switch`、env-up/seed 抛出非 guard 异常、清理失败）、
`TRAFFIC_FAIL`、`GUARD_FAIL`、`UNKNOWN`、`APPROVAL_REQUIRED`。

## 4. 本次回归验证（离线）

- `python3 -m py_compile .../runner/*.py`：通过
- `PYTHONDONTWRITEBYTECODE=1 python3 -B -m unittest .../runner/test_campaign.py`：**Ran 77 tests ... OK**
  （基线 61 条 + 新增 16 条：mock 导入自检/失败即停、SSH 级批量重试、down 残留报告、env-up 残留回收与
  非 campaign 拒绝、32 上存在活跃 load_runner 时拒绝回收、cleanup 降级 rc、换槽分类、SSH 摘要回捞、`pipeline` 仅 infra 重试与 traffic 失败不重试、
  `classify_pipeline_failure` 矩阵、full 报告阶段矩阵/失败详情、SSH keepalive、mock_pool wrapper 重试与
  guard 不重试、schema 20 对象）
- `bash -n runner/campaign.sh scripts/gateway-parallel-verify.sh`：通过
- CLI 离线：`campaign_ctl.py --help` / `pipeline --help` 正常；未审批 `pipeline` 返回 10 且不写文件；
  `GWLOAD_TARGET=existing211 ... preflight` PASS（6 项）；`plan --mode smoke` 正常
- 实机只读复核：211 `llm_gateway` 存在新增的 4 张 schema 表；nginx upstream 当前包含 8781/8784；
  32 → `https://llm.itestu.cn/healthz` 200（仅核对，未纳入脚本路径）

## 5. 尚未验证（诚实边界）

- `pipeline`、锁、归档/进度、换槽自动重试、新报告模板尚未在真实 full 周期端到端执行（full #9 使用优化前脚本）。
- 本轮未重跑 `preflight --live`（避免与在跑 full #9 争用 30/211 读取；schema 4 表已单独只读确认）。
- 211 并行部署仍在进行时，仍可能出现未被 `slot_switched` 捕获的同端口重启类中断；失败会保留原始
  `network_error` 证据，不会伪造通过。
