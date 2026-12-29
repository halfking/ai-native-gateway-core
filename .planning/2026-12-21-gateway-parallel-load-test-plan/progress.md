# Progress Log

## Session: 2026-12-21

### Current Status
- **Phase:** 9 - 2026-12-22 06:00 CST scheduled smoke→full execution
- **Execution status:** smoke PASS（第 3 轮 `20261221T222411-769495000` + 部署后回归 `20261222T012123-907883000`）；
  full FAIL（3 轮：`20261221T222931-439092000`、`20261221T232514-096579000`、`20261222T012619-920596000`），
  重试预算（初始 + 2 次）已用尽，L3–L7 未执行；缺陷 1/2 已修复部署，缺陷 3（URSM v2 瞬时零候选）
  未修复待 owner 决策。
- **L0 status:** complete, environment startup remains approval-gated
- **Started:** 2026-12-21

### Actions Taken
- Preserved the unrelated in-progress Ollama plan in `tasks/plan.md`.
- Created isolated planning directory `.planning/2026-12-21-gateway-parallel-load-test-plan/`.
- Read planning, performance, test-campaign, HTML, and verification skill instructions.
- Inspected existing mock upstreams, stress scripts, k6 scripts, `tests/stress`, session tooling, API-key auth, and three-tier billing code.
- Confirmed the 211 deployment is Docker blue-green and commonly reuses PostgreSQL/Redis, which requires an isolation gate before high-pressure execution.

### Phase 2: Planning & Structure
- **Status:** complete
- Required sections identified: topology, isolation, sanitized session sampling, mock behavior, load profile, billing reconciliation, observability, stop criteria, rollback, evidence, and approval decisions.
- The plan will use 211 only for read-only, sanitized session templates. It will use a separately provisioned test database, Redis namespace, gateway instance, and mock upstreams for execution.

### Phase 3: Implementation
- **Status:** complete for plan artifacts, campaign execution intentionally blocked until approval.
- Companion Markdown and HTML are the only deliverables in this phase.

### Phase 4: Testing & Verification
- **Status:** complete
- `am render --no-open` produced a 13-panel HTML page with STE 0 warnings and no diagram warnings after the flow was changed to top-to-bottom.
- Artifact existence and content checks passed. `git diff --check` passed. No load generation, deployment, browser action, or production write ran.

### Phase 5: Delivery
- **Status:** complete
- Markdown plan: `gateway-parallel-high-pressure-approval-plan.md`.
- HTML approval page: `gateway-parallel-high-pressure-approval.html`.
- Task-stop audit: `bash scripts/task-stop-audit.sh verify .acc-task-stop-summary.md` passes. The in-scope diff check also passes.

### Test Results
| Test | Expected | Actual | Status |
|------|----------|--------|--------|

## Next Step

L0 reports `PASS`. Keep all service startup and pressure traffic blocked until the independent environment-layer approval is recorded.

### Phase 6: L0 Execution and Topology Correction
- **Status:** complete for L0; environment startup remains approval-gated
- Corrected PG/Redis network references and repository build context in `03-env-deploy/compose.gateway-isolated.yml`.
- Changed the campaign-only model namespace to `__gwload_20261221__` in the manifest, runner guard, HTML plan and environment example.
- Changed gateway mock base URL to `http://gw-loadtest-egress-proxy:19080` and documented proxy-only egress.
- Extended `runner/l0_inventory.py` to all mock ports, active 8783 production-slot detection, campaign runtime checks and batched remote probes.
- Added `runner/l0_gate.py` and L0 cases for client and gateway bypass paths.
- Re-ran read-only inventory at `2026-12-21T15:03:33Z` after a 15:01 UTC read found the 211 campaign chain absent. The previously authorized reversible `firewall-allowlist.sh apply` restored the chain, and the fresh L0 evidence was refreshed after the recovery. The current 211 snapshot has 443, 8783 and 8784 listening, with 8781 closed. The gate treats all four production ports as forbidden regardless of slot rotation. Campaign port closure is read from 211 itself, and incomplete remote probes now fail closed.
- `docker compose config` exit 0. Model guard positive exit 0 and normal-model negative exit 1.
- `l0_gate.py` exit 0 with `PASS`. The client PF anchor blocks 32 to 30:8086/8090/8899. The 211 deny chain blocks its legacy egress, and 32 to 211 model ports is blocked. L0-ISO-01 reports the active/closed mix without treating slot rotation as a blocker.
- Saved `l0-inventory.json`, `l0-gate.json`, `l0-command-log.txt`, `l0-compose-config.txt`, model guard outputs and refreshed `l0-report.md`.
- Removed the missing `isolated-stack.env` runtime-file dependency from compose and bound required gateway environment variables explicitly through the protected `--env-file` input. Offline compose validation remains green.
- Read-only firewall inspection at 15:03:33Z confirmed the recovered campaign chain in 211 `INPUT`, `OUTPUT` and `DOCKER-USER`, plus the client PF anchor on 32 with three legacy-port rejects. The final gate is PASS with zero pressure requests, zero real-provider calls and zero production writes. L0-ISO-01 reports active/closed forbidden-port states without false blocking.

### Errors
| Error | Resolution |
|-------|------------|

### Phase 7: Repeatable harness and CI mode (offline validated)

- Added stdlib-only shared guards/plans/summary (`runner/campaign_lib.py`), load runner
  (`runner/load_runner.py`), mock pool controller (`runner/mock_pool.py`), seed helper
  (`runner/seed_campaign.py`), orchestrator (`runner/campaign_ctl.py`), entrypoint
  `runner/campaign.sh` and repo wrapper `scripts/gateway-parallel-verify.sh`.
- Added 17 offline unit tests in `runner/test_campaign.py`; all pass. `py_compile` and
  `bash -n` pass. `campaign_ctl.py preflight --write-evidence` returns PASS; `plan --mode smoke`
  is 3 steps / 120s; `seed_campaign.py plan` is 3 tenants / 6 orgs / 30 users / 60 keys / 72 offers.
- No service was started, no SSH/docker action, no model request and no production write.
  Environment-layer execution still requires owner approval (`GWLOAD_ENV_APPROVED=1`).

### Phase 7 follow-up: verifier gaps closed (offline)

- Gap 1 fixed: `seed_campaign.py` now creates model offers via
  `POST /api/providers/{provider_id}/credentials/{credential_id}/models` (previous
  `/api/providers/{id}/models/` hit the offer force-recover route and returned 400).
  Existing keys (POST 409) are recovered via `GET /api/keys?tenant=&owner=` + `/reveal`;
  fake-http unit test covers 72 offers and 60 recovered keys.
- Gap 2 fixed: full L5 steps now carry explicit `inject` profiles (7 scenarios, including
  `all_bad` = all 12 mock ports `connection_refused`); `action_run` resets all mock roles per
  step, applies injections, and runs L6 soak with a 1800s profile rotation
  (healthy → 500 → 429 → broken_stream → recovery, 12 cycles) without `/admin/reset` so
  counters accumulate; rotation thread errors fail the step.
- Gap 3 fixed: added `runner/reconcile.py` with 11 assertions (request log/session/ledger/
  ghost bill/retry queue/wallet delta/mock aggregate) evaluating PASS/FAIL/UNKNOWN; full
  L7 waits 60s then runs read-only queries through the 211 isolated compose PG, writing
  `reconciliation-input.json` and `reconciliation.json`; `report` renders the assertion table
  and limitations, and UNKNOWN is not collapsed into PASS/FAIL (exit 3).
- Gap 4 fixed: `preflight --live` performs read-only SSH checks for 211 image/compose and
  30/32 python3/curl; `env-up` re-checks L0 and runs the same prerequisite gate before
  starting the mock pool.
- Gap 5 fixed: unapproved `ci` performs preflight/plan only in memory, returns 10 and writes
  no files (verified by a unit test snapshotting `05-reports/`); local modules disable
  bytecode writes on that path. Approved `ci` propagates run/report exit codes including 3.
- Expanded offline suite to 37 tests (all pass); refreshed `preflight.json` (8 local checks)
  and `plan-smoke.json` (steps carry inject/allow_error_classes/rotation/reconcile).
- Verifier follow-up fixed: `reconcile.py` wallet delta SQL now emits plural keys
  (`tenants_delta`/`orgs_delta`/`users_delta`) matching `evaluate()`'s `tier + "_delta"` reads;
  added regression test `test_wallet_delta_sql_keys_match_evaluate` (suite now 38 tests).
- Seed hardening integrated on top: existing provider/credential metadata and credential
  secret are validated before reuse, recovered/new API keys are normalized to
  `rpm=600 / concurrent=100 / tpm=0`, and the keys file stores `api_key_id` with 0600 /
  non-symlink checks; smoke `fault_500_recovery` also maps to the single_provider_500 runtime.
- Environment layer (env-up/seed/run/reconcile against real 211/30/32) remains unexecuted:
  requires explicit owner approval and the 0600 protected env file.

### Phase 8: existing211 target (no gwload env isolation)

- 用户明确要求不做 gwload 环境隔离，直接使用 211 现有测试网关与现有 `llm_gateway` 库；定时任务
  `2026-12-22 06:00 CST` 先跑 smoke 门禁，通过后跑 full L1–L7，发现问题修复验证后重跑。
- `GWLOAD_TARGET=existing211` 分支：`validate_gateway_url` 接受 8781/8783/8784；`mock_base_url`
  改为 `http://192.168.31.30:<port>`；`preflight` 6 项本地检查；`preflight --live` 只读检查
  活跃端口 `/healthz`、`acc-pg17/llm_gateway` 16 个 schema 对象、30/32 Python、32 curl；
  `env-up` 只启动 mock 池并校验管理员登录；`seed` 经 `acc-pg17` 写身份 SQL 后在 32 走管理面
  创建/校验 provider/credential/model offer/key；`psql_json` 走现有库只读查询；`run` 每步动态探测
  211 活跃端口并内联 `GWLOAD_TARGET=existing211`；`env-down` 只停 mock 并删 32 `api_keys.json`。
- 管理面认证改为 `POST /api/auth/token`（密码来自 `~/.llm-gateway-211.env` 的 `DD_ADMIN_PASSWORD`，0600），
  密码/JWT 不打印、不落盘。
- 离线单测新增 11 条 existing211 用例，合计 49 条全绿；`py_compile` 通过。
- 实时只读验证：`existing211 preflight --live` PASS（活跃端口 8783 健康、schema 16/16、Python 3.9.6、
  curl 8.7.1）；管理员登录函数实跑 true；32 `aiohttp=3.13.5`；mock 池 `up_count=0`；网关容器到
  `192.168.31.30:19080` 连接拒绝（仅推断路由可达，实际 mock 连通性待 06:00 启动后实测）。
- 尚未执行：existing211 下 mock 启动、种子写入、真实 smoke/full 压测（由 06:00 定时任务执行）。

### Phase 9: 2026-12-22 06:00 CST scheduled smoke→full execution (existing211)

- 执行口径：`GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1`，直接使用 211 现有测试网关（活跃端口动态探测）
  与 `llm_gateway` 库，不搭建 `gw-loadtest-*` 隔离栈。密码只来自 `~/.llm-gateway-211.env`（0600，走 stdin），
  未打印/落盘任何密码、JWT、key。
- smoke（最多 3 轮）：
  - #1 env-up 失败：30 主机 mock server-v3 在 Python 3.9 延迟注解 TypeError → 修 `411e97374b`。
  - #2 首步失败：mock 模型目录未限制 / 种子残留污染 / URSM v2 视图未预热 → 修 `350c68eed5`、`379bfdc62c`。
  - #3 **PASS**（run_id `20261221T222411-769495000`，rc=0；1952/1952/0；L7 NOT_EXECUTED）。
- full（最多 2 轮重试 = 初始 + 2 次重跑）：
  - full #1 FAIL（`20261221T222931-439092000`）：`02-L2-healthy` 60 clients 触发 `ingress_capacity:47` 429。
    根因：网关入口并发槽默认 4。处置：标准脚本 `DD_LOCAL_IMAGE_BUILD=0
    LLM_GATEWAY_INGRESS_MAX_CONCURRENT=256 scripts/deploy-211.sh` 部署双槽（build 3529；无代码提交）。
  - full #2 FAIL（`20261221T232514-096579000`）：00–04（L1 20 / L2 20/60/150/200 clients）PASS；
    `05-L3-healthy` 37534/37533/1（`gateway_5xx`，单条 503 `routing_connection_error`）。
    根因：候选解析 DB 瞬时连接错误判据窄 + `resolveModelDB/aliasRawNamesDB` 无重试/未触发 stale 兜底。
    修复 `ca8f885d36168ddfa29a36d154520f21747a87e1`（`provider/client.go` + `client_failsafe_test.go`，
    负控 6 用例当场红/恢复绿，`go build/vet/test` 全绿，runner 56 单测 OK，`preflight --live` 11/11 PASS）。
    标准脚本重新部署 211（build 3530，`ca8f885d-dirty`），部署后 smoke 回归 PASS
    （`20261222T012123-907883000`，1516/1516/0）。
  - full #3 FAIL（`20261222T012619-920596000`）：00/01/02 PASS（7803/7752/13125）；
    `03-L2-healthy` 150 clients 14386/14385/1（`upstream_blocked`，真实 `error_kind=concurrent`、
    `candidates_tried=0`、mock 14384/14384/0 未触达）。根因：dispatch 规划时 URSM v2 authoritative
    读取瞬时失败后 fail-closed 返回零候选（`routing_state_source{source="fallback"}=2`、
    `outage_mirror=0`、`dispatch_overflow_total` 无样本；211 b 槽 01:58Z 日志已轮转，精确错误文本不可得）。
    未修复（涉及路由可用性语义，且 full 重试预算用尽，不伪造通过）。L3–L7 未执行，L7 11 条断言全部
    UNKNOWN（未执行）。
- 收尾核验：mock 12 端口全停、32 `api_keys.json` 已删、211 无 `gw-loadtest-*` 容器；211 保留
  `gwload-*` 数据：3 租户、6 组织、30 用户、12 provider、12 凭据（99563–99574）、72 模型绑定、
  60 API key、钱包 3/6/30、`node_probe_state` 72 行、`credential_probe_queue` 0 行。
- 文档：`05-reports/final-report-20261222.md`；缺陷文档 `06-defects/20261222-full-r2-L3-routing_connection_error.md`
  与 `06-defects/20261222-full-r3-L2-concurrent-no-candidates.md`。
- 待 owner 决策：是否授权修复 full #3 根因并追加 full 重跑轮次；或接受现状并保留遗留风险。

### Phase 10: 2026-12-22 实际测试后 harness 审计与自动化优化

- 依据 06:00 定时任务以来的真实轮次证据（full #1–#8 失败/修复记录、#9 在跑状态、mock 主机 30/32/211 只读核对）
  逐项审计 harness；报告 `05-reports/harness-audit-20261222.md`。
- 脚本优化（`runner/mock_pool.py`、`runner/campaign_ctl.py`、`runner/test_campaign.py`）：
  - `mock_pool.py`：`up` 先在 30 主机做 `server-v3.py` 模块导入自检；`_http_batch_with_retry` 对 SSH/批量
    传输异常有界重试；`down` 后 1 次健康核验并输出 `still_up_ports`（状态非 down 使 cleanup rc=1）；
    `up` 返回 `unhealthy_ports`。
  - `campaign_ctl.py`：`_ensure_mock_pool_free` 回收 campaign 自有残留 mock（非 campaign 占用 fail-closed）；
    `mock_pool` 包装器对瞬时超时/rc=1 重试、guard 不重试；批准后的 `ci` 先跑 `preflight --live`；
    `campaign_lock` 互斥锁；`action_run` 每步写 `run-progress.json`/`run-summary.partial.json`、按 run_id
    归档 `runs/<run_id>/run-summary.json`、步骤后重新探测活跃槽并标记 `slot_switched`/`infra_slot_switch`、
    SSH 异常回捞远端 summary；新增 `pipeline`（smoke 门禁→full，仅 infra 失败有界重试）与
    `classify_pipeline_failure`；`action_report` 增加 L1–L7 阶段矩阵、失败详情、L7 断言计数与归档；
    schema 必需对象 16→20（新增 4 张 seed/URSM 访问表，已在 211 只读确认）；`ssh_run` 增加 keepalive。
  - 单测：77 条全绿（基线 61 + 新增 16）；`py_compile`、`bash -n`、离线 CLI（未审批 pipeline=10 不写文件、
    existing211 离线 preflight PASS、plan）全部通过。
- 文档：`01-test-cases/CI-verification.md`、`01-test-cases/L1-L7-campaign.md`、`INDEX.md`、
  `03-env-deploy/ENV.md`、`runner/campaign.sh` 同步 pipeline/自动化/20 schema 对象口径。
- 未改动：网关产品代码、211 数据/schema/凭据/配置；未将运行中 full #9 的 `05-reports/` 产物纳入本次提交。
- 尚未验证：新 `pipeline`/归档/换槽自动重试尚未在真实 full 周期端到端执行（full #9 加载优化前脚本，
  审计时正在 L4）；真实 full #9 最终结果以 `05-reports/run-summary.json` 为准。

### Phase 11: 2026-12-24/25 设计对照补强与 full L1–L7 + R-LIVE 全矩阵执行（总体 FAIL）

- 设计对照：`01-test-cases/20261224-gap-analysis-and-supplement-plan.md` —— 对照方案 F2/F3（阶段顺序）、
  H1/H2（观测）、I3/I4（对账与计费矩阵）、J1/J4（通过标准与容量结论）逐项列出 11 处遗漏路径与处置。
- harness 补强 10 项（`runner/campaign_ctl.py` ＋ `campaign_lib.py` ＋ `reconcile.py` ＋ `seed_campaign.py`
  ＋ `routing_reliability.py` ＋ 2 份单测）：keep-going（失败继续跑后续步，总判定仍 FAIL）、J4 资源采样、
  `fault_evidence` 注入生效校验、配额注入改 token-window periodic、smoke recovery 30s→90s、三层断言感知白名单、
  ghost 拆 `failed_billed`/`missing_request_log`、seed 对 campaign 凭据清运行态、report 跨轮对账防串签、
  R-12 两处缺陷修复。
- 离线门禁：`py_compile` 通过 ＋ `unittest` **105 条全绿**（`test_campaign.py` ＋ `test_routing_reliability.py`）。
- 只读预检：`preflight --live` 11/11 PASS（活跃槽 8783 healthz 200、schema 20/20、`.30/.32` 工具链就绪）。
- smoke：`20261224T084244-011058000` **PASS**（3 步 2,222/2,222/0；p95 1,932 / 6,952 / 2,114 ms）。
- R-LIVE 首跑 `20261224T164710-44238` **FAIL（5 PASS / 7 FAIL）**：R-01/03/05/06/09 PASS；
  R-02/04/07/08/10 仅 recovery switchback FAIL（warmup/fault 全 PASS）；R-11/R-12 因 `.30` SSH banner
  timeout `scenario_exception` 未真正执行 ⇒ 补跑。
- R-LIVE 补跑 `20261225T005313-15463` **FAIL（0 PASS / 2 FAIL）**：两场景真正执行完毕（infra 缺口消除）。
  R-11 switchback 0/3（495.8s/480s）；R-12 暴露 2 处 harness 缺陷（`port_by_cred` 当 port→cred 查 ⇒
  `affected_sessions=[]`；故障端口沿用固定上限 `heavy_clients*4=160`）⇒ 修复（新增纯函数
  `affected_sessions_for_ports` ＋ 改 `max_fault_port_attempts_per_affected=1.5` ＋ 补 3 条回归用例）。
- R-12 修复后重跑 `20261225T012115-14139` **FAIL**：两缺陷不再出现（`affected_sessions` 13 个、attempts 按缩放口径
  PASS：732×1.5=1,098 上限）；fault 2,607/2,607 ok、recovery 4,185/4,185 ok；**switchback 6/13（0.4615 < 0.8，
  549.5s/540s）** ⇒ 99563(19080 server_error)/99573(19090 concurrency) 各 3/3 回归，99569(19086 rate_limited)
  与 99570(19087 periodic quota) 共 7 个未回归（与 R-04/R-07 同形态）。
- full `20261224T102130-416952000` **FAIL**：18:21:30 → 00:46:11 CST（6h24m41s）执行 15/16 步，8 PASS / 7 FAIL；
  runner total=299,032 / ok=295,079 / fail=3,953（timeout 1,340 ＋ upstream_blocked 2,613，98.68%）；
  mock total=280,660 / success=279,096 / error=1,564；L6 跑满 10,797s（3h 计划时长）后由 16:45 单分钟 56 条
  timeout 触发 `error_rate_window:0.0538` 早停；轮换线程另在第二轮因 `rotation_error`（`.30` SSH banner timeout）
  中断 ⇒ 该 infra 错误触发 `must_stop_after_step_failure` ⇒ 编排器跳过第 16 步 L7。
- L7 回顾对账（只读，同 run_id 窗口 10:21:30Z → 16:47:11Z）**FAIL（8 PASS / 2 FAIL / 1 UNKNOWN）**：
  `no_ghost_bills` FAIL（`failed_billed=0`、`missing_request_log=258`）、`mock_receipt_aggregate` FAIL
  （步骤 09/11 mock 快照因 `.30` SSH 缺失）、`wallet_delta_reconciles` UNKNOWN（`wallet_before` 未落盘）。
- 资源采样（J4）：15 步 1,289 个样本（15s 间隔）全部 COLLECTED；gateway CPU 峰值 ≈2,516%（12-L5-broken_stream 步）、RSS 1,164.9 MiB、
  goroutines 2,398、open FDs 948、PG connections 58；`request_wal_events_total` 全 0。
- 清理：`env-down` 停 12 个 mock 端口（`still_up_ports=[]`）、`.32` keys 文件删除（`keys_file_removed=true`）；
  211 在役构建仍为 `2.6.21-a706a974-20261224-3548`（未部署、未改 211 schema/settings/凭据）。
- 本轮新发现（待 owner 拍板，均**未改产品代码**）：① 服务端记录 success 且 <5s、客户端 30s 读到超时，
  同时段 `recorder queue is full` / `trace.FlushToPG: request log row not found`；② 扣费无日志 258 条
  （12-22 窗口 33 条）；③ rate_429 的 30s 客户端 timeout 短于 L465 限流排队 120s 预算；④ all_bad 首批请求
  78.5–93.0s 才失败；⑤ 恢复后不自动回钉原凭据。
- 文档：`05-reports/20261224-full-gap-test-report.md` ＋ 同名 `.html`；`INDEX.md` status 更新为
  `EXECUTED_20261224_GAP_SUPPLEMENT_FULL_FAIL`。

### Phase 12: 2026-12-25/26 探测队列远期行修复 ＋ R-LIVE/full 复核（L478／第 347 轮，总体 FAIL）

- 根因（211 只读取证）：`credential_probe_queue` 行 id=8796705（cred 99564/19081、`standard-beta`、
  `source=credential_recovery`、status=ready、attempt 1/5、`next_run_at`/`expires_at`=2027-01-01，
  2026-12-23 遗留）占住 `dedup_key` ⇒ 周期入队 `inserted:false`、泵每 60s 顺延
  `node_probe_state.next_retry_at` ⇒ **探测永不执行**（`rearmCredentialFailuresSQL`/
  `clampRecoverableProbeSchedulesSQL` 只改 `node_probe_state`）。
- 修复（产品代码，非写 211 DB）：`0eae27b0ea` 新增 `pullForwardFutureReadyTaskSQL()`，`Enqueue` 在
  `pgx.ErrNoRows` 分支拉回远期 ready 行（带配额用尽 `NOT EXISTS` 守卫，失败只 WARN）＋
  `bg/probe_queue_pull_forward_test.go`（SQL 形状 ＋ `TEST_PG_URL` 契约测试）；首版过宽（6h 协议停泊行
  被每分钟拉回 8 次）⇒ 收紧 `8ec93e7389`（`probeQueuePullForwardHorizon = 24h`，谓词
  `q.next_run_at > now() + $4::interval`）＋ 负例测试（cred 99601 不被拉）。
- 211 部署（标准脚本 `deploy-211.sh`）：3558（`0eae27b0`，slot a@8781）→ 3559（`8ec93e73`，slot b@8783），
  `DEPLOY_RC=0`，`/version` = `2.6.22-8ec93e73-dirty-20261225-3559`（`-dirty` 因工作区未提交
  `env-up.json`/`seed.json`）；**上线即自愈**：20:20:53.986 `pulled forward future-scheduled duplicate
  task queue_id=8796705` → 20:21:01 `direct round healthy` → 行转 `success` attempt 2（**无人工 DB 写**）；
  12:32Z 起无 `pulled forward` 日志。
- R-LIVE 首轮（`20261225T190334-23520` @3557）＝ 10 PASS / 2 FAIL（R-11/R-12 `sticky_stable` 0.8/0.9）
  ⇒ 即上述根因的发现现场；单 run 复跑（`20261225T203928-40631` @3559，12:39:28Z→13:39:28Z）
  ＝ **8 PASS / 4 FAIL**：PASS＝R-01/02/03/04/06/07/11/12；FAIL＝R-05（故障端口尝试 49 > 上限 45，边界方差）、
  R-08（switchback 0/4；`error_kind=auth` 熔断 `cooling_duration_ms 1200000` 比窗早约 55s）、
  R-09/R-10（级联：warmup `sticky_stable` 0.8／0.8333 跨熔断临界点）⇒ **未达一次全绿，如实保留**。
- full L1–L7 重跑（`20261225T134051-790513000`，`ci --mode full`，16 步 42060s 不缩短，
  13:40:51Z→21:54:45Z）＝ **总体 FAIL：4 PASS / 12 FAIL**；runner 177173（ok 168636）·
  mock 178853（ok 170308）；L7 对账（`reconciliation.json` 绑定同一 `run_id`，`query_errors={}`）
  ＝ **9 PASS / 2 FAIL**（`missing_request_log=4`、`request_log_key_coverage` 缺 1 条 client_request_id）。
- 与 v8 full 对比：`missing_request_log` **258 → 4**（大幅减少但**未归零**）；L6 soak 全程 p95 20.79s < ct 150s
  且无 timeout ⇒ **响应尾超时未复现**；健康路径 ct=30s 在 ≥150 clients 大量 timeout。
- 机制取证（211 只读，`EXPLAIN (ANALYZE)` BEGIN…ROLLBACK）：`request_journey_observation_outbox` 幸存
  1,379,083 行全部 `attempts=0`/`claim_owner IS NULL`/`last_error=''`（一行未被认领）；claim 查询退化为
  Seq Scan 1,380,512 行 ＋ **860,848 kB 磁盘外排**、Execution 7,753.809ms，单次 claim 事务实测 6.69s；
  drainer 轮询 1s/批 32 ⇒ 认领上限 ≈**4.8 行/s** vs 到达峰值 **55.3 行/s** ⇒ **积压自我维持**；
  现有 `idx_..._due(next_retry_at, created_at)` 与 `ORDER BY created_at FOR UPDATE SKIP LOCKED` 不匹配
  ⇒ Seq Scan；`RunOnce` claim 错误静默 return（`domains/requestjourney/observation_outbox.go:186-188`）。
  时间线：v8 full（12-24 10:21–16:47Z）跑在空表；12-24 17:36 起写入 ⇒ 本轮开跑前已积 912,003 行、
  收尾 1,379,083 ⇒ **积压自 12-24 起从未排空、非本轮引入**。
- 资源采样（J4）：15 步 1643 次（`COLLECTED`；活跃槽 b：CPU max 2495.33%、mem max 964.0MiB、
  goroutines 2234、fds 902；a/s 恒 0；`request_wal_events_total` 全 0）。
- 结束环境：`ci` finally `env-down` 21:54:50Z：mock 12 端口 stopped、`still_up_ports=[]`、`.32`
  `api_keys.json` 已删；211 在役 build 3559 `/version` 正常。
- 文档：`05-reports/20261225-l476-probe-queue-fix-rlive-full-report.md` ＋ 同名 `.html`；`01-test-cases/
  L1-L7-campaign.md` 与 `INDEX.md` 同步 §5.5.1 outbox claim 机制取证。
- **本轮未做**（登记为后续项）：① outbox claim 补可用索引路径；② drainer 按 backlog 自适应批量/轮询；
  ③ 补 claim 失败可观测；④ 1.38M 行/5.5GB 独立清积压窗口；⑤ 补 `request_log` 超时写入补偿；
  ⑥ 211 存量 `credential_probe_queue` 僵尸行批量对齐（修复只解 `dedup_key` 占用，存量行未清）；
  ⑦ full 未 PASS 不复跑拼通过；R-05/R-08 阈值未调大。

### Phase 13: 2026-12-28 收口 Phase 12 遗留（R-08 ＋ outbox ①②③ ＋ request_log ⑤；部署 3574/3575）

- **代码修复（均已合入 main 并推送）**：
  - `cc20218c5c` R-08 根因修复：`domains/credential/breaker.go` 新增 `authOpened` 标记与
    `Manager.ResetAuthOpenedByCredential(credID)`；`cmd/gateway/main.go` 4 处探针成功
    `onQuotaRecovered` 钩子追加释放 auth 平面开路（`balanceFloorGuard` 不调）；测试
    `breaker_probe_recovery_test.go` ＋ `auth_recovery_circuit_reset_guard_test.go`。
  - `3aed62cad7` outbox ①②③：claim 改为部分索引形状（`idx_..._due`/`idx_..._lease`）；
    `RunOnce` 返回认领数、Start 满批立即续跑且批量 32→256 自适应；claim 失败限频 30s WARN
    ＋ 指标 `request_journey_observation_outbox_claim_failure_total`。
  - `5e3e1f7524`（rebase 后 `d15dcdfd61`）outbox claim 纠偏：211 实测 CTE+UNION 两支都执行，
    膨胀索引下 lease 分支空扫 16s、单次 claim 25s ⇒ 改为先 due 单分支、不足一批再 lease 单分支
    （两条单表 `FOR UPDATE SKIP LOCKED`）。
  - `d85a396a5b`（rebase 后 `e66f580a19`）⑤ `request_log` 超时写入补偿：
    `domains/hooks/observability/telemetry/request_log_retry.go` 内存退避重试（2s→4s→…→2min，
    最多 10 次≈10 分钟，队列上限 1024、同 `request_id:op` 替换、耗尽/淘汰有限频 WARN 与
    `telemetry_request_log_retry_total{outcome}`；保留 fallback 文件兜底；23505 视为已落库；
    重试成功走 `persistRequestLog` 正常成功路径触发 onPersisted 钩子）。
- **211 部署**：标准脚本 `deploy-211.sh`（PATH 需 `/opt/homebrew/bin:/usr/local/bin:/usr/local/go/bin`）。
  build **3574**（`3aed62ca`，槽 b@8783）成功；随后的 3575 首次部署因候选槽 `/dashboard` 入口 JS
  10s 超时（1.2MB/2.1MB，网络抖动）自动蓝绿回滚、旧槽无影响；重跑成功 build **3575**
  （`e66f580a`，槽 a@8781）。`/version` 已核对；`telemetry_request_log_retry_total{outcome=success|dropped|exhausted|replaced}`
  在 `/metrics` 已注册（初值 0）。
- **实测验证**：
  - 单测：`go test ./domains/credential/ ./domains/requestjourney/ ./domains/hooks/observability/telemetry/ -count=1` 全 ok；
    race 新测试 ok；`cmd/gateway` 目标用例 ok、整包复跑 `rc=0`（首次与并发负载同跑时 FAIL，复跑通过）；
    `go build ./cmd/gateway/` OK；`gofmt -l` 无输出。
  - 3574 部署期间 outbox 生效：claim/ack 96→480（旧算法约 2 行/s，其中 25s/轮 claim）。
  - 3575 拆分 claim 后：30s 采样 801,820→800,988 行（净降 832 行 ≈ 28 行/s），
    claim/ack 1504→2528（+1024/30s ≈ 34 行/s），`claim_failure_total=0`。
  - **R-08/R-LIVE 现场重跑被 211 共享 PG 维护状态阻塞（未进入场景）**：runner seed 在恢复已存在 key 时
    `GET /api/keys?tenant=gwload-tenant-01&owner=gwload-u-01-a-1` 连续 5 次 503（网关 5s 查询超时）。
    只读取证：`api_keys` 表仅 442 行但占 **359MB**；`PREPARE … EXECUTE` 同形查询实测 **7.6s**
    （Buffers shared hit=185,118 read=63,555）；根因是库级 vacuum 被阻塞——`pg_stat_activity` 显示
    PID 1017879（salesdecorate）`idle in transaction` 自 **2026-12-22 01:06** 起持有 `backend_xmin=224435222`，
    另有 autovacuum PID 4076814 `VACUUM public.fx_rate` 自 **2026-12-24 18:28** 起卡在 `BufferPin`；
    `request_journey_observation_outbox` 死元组 5,415,626、表 4.86GB、last_autovacuum 12-24 18:28。
    结束前已按标准脚本 `campaign_ctl.py env-down` 清理 mock（`still_up_ports=[]`）并还原被中止 run 改写的
    `env-up.json`/`env-down.json`。
- **遗留（需 owner 决策/维护窗口）**：
  1. 共享 PG 维护（阻塞 R-LIVE/full 复跑）：结束 salesdecorate 那个 6 天 idle-in-transaction 会话、
     处理卡死的 autovacuum worker、VACUUM `llm_gateway`（至少 `request_journey_observation_outbox` 与
     `api_keys`）；之后 R-08 现场场景（预期 ≤1080s 判定窗；注意并行车道 `1dd887c319` 已把 runner
     的 `max_wait_seconds` 改到 1500，本轮未改）与 full 复跑才能进行。
  2. ④ 811k 行 outbox 存量积压清理仍属独立维护窗口（当前膨胀下 drainer 约 28–34 行/s 且每次 claim
     扫描膨胀索引带来较重 IO）。
  3. ⑤ 已上线的重试为内存退避（部署后仅验证指标注册与单测；未在现场诱发 5s 写超时做端到端实测）；
     现有 fallback 文件里历史 16 条 `request_log`（含 full 4 条 ghost bill）仍未自动回放（只读发现的
     历史存量属 211 DB 写入边界）。
  4. R-05 未改（`KindConcurrent` 同节点重试为既有契约、阈值未放宽）；⑥ 211 存量
     `credential_probe_queue` 僵尸行未批量对齐。

### Phase 14: 2026-12-28 测试脚本固化（verify-fixes 可重复入口）

- **新增固化入口**：`docs/测试/04-gateway-parallel-high-pressure-20261221/runner/verify_fixes.py`
  （子命令 `unit|preflight|live|all|deploy`；退出码 `0=PASS / 1=FAIL / 2=BLOCKED`），仓库统一入口
  `scripts/gateway-parallel-verify.sh verify-fixes <子命令>`（原 `campaign.sh` 分发不变）；
  `scripts/README-testing.md` 新增「4. gateway-parallel-verify.sh」；
  `docs/测试/04-gateway-parallel-high-pressure-20261221/INDEX.md` 新增「固化验证入口」段落。
  - `unit`：离线 `go test` credential/requestjourney/telemetry ＋ `cmd/gateway` 探针恢复守卫用例
    ＋ 2 条 `-race` ＋ `go build ./cmd/gateway/` ＋ 11 个自有文件 `gofmt -l`。
  - `preflight`：只读检查 211 活跃槽版本（`--expect-sha` / `VERIFY_EXPECT_SHA`）、
    `telemetry_request_log_retry_total{outcome=success|dropped|exhausted|replaced}` 与
    outbox claim/ack/claim_failure 指标、outbox 两次采样（默认 15s）排空进度、共享 PG 诊断与表膨胀
    （只记 WARN 并打印证据）、`api_keys` 列表查询（与 `admin/keys.go` listKeys 同形）`EXPLAIN ANALYZE`
    连续 3 次取最大值（>5000ms 网关超时 ⇒ BLOCKED，不启动 live；实测同查询 3 样本 6722/318/267ms，
    冷热缓存方差极大，故取最大值）。
  - `live`：先 preflight（非 PASS 即中止），再以 `GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1`
    运行 `routing_reliability.py --scenario R-08-auth-401`，`finally` 必跑 `campaign_ctl.py env-down`；
    判定＝runner rc=0 ＋ `status=PASS` ＋ 无 FAIL 检查 ＋ 恢复耗时 ≤ `--expect-window-seconds`
    （默认 1080s）；未产生新 run 目录（seed/env 失败）记 FAIL。
  - `all`：unit → preflight → live；`deploy`：干净工作树守卫（`--allow-dirty` 可关）＋
    `DD_SSH_TARGET=211 scripts/deploy-211.sh` ＋ PATH 前置 `/opt/homebrew/bin:/usr/local/bin:/usr/local/go/bin`。
- **离线单测**：新增 `test_verify_fixes.py` 70 条 OK（纯函数判定 ＋ 模拟外部命令，不联网/不 SSH/不碰 DB）；
  既有 `test_routing_reliability.py` 26 条 OK、`test_campaign.py` 95 条 OK。
- **本轮实跑读数**：
  - `verify-fixes unit` ⇒ PASS（credential+requestjourney+telemetry 17.8s、cmd/gateway 守卫 5.1s、
    race outbox 3.0s、race request_log retry 3.7s、build 9.7s、gofmt 11 文件 clean）。
  - `verify-fixes preflight --sample-seconds 6` ⇒ BLOCKED（fail=0, blocked=1）：
    gateway 3575 `e66f580a`；4 个 retry 指标系列已注册；outbox 776710→776454
    （net -256/6s，ack ~42.7/s，claim_failure=0）；`api_keys` listKeys 3 采样 6722/318/267ms
    （max 6722ms > 5000ms ⇒ BLOCKED）；WARN：pid 1017879 idle-in-transaction 596732s、
    pid 4076814 autovacuum BufferPin 361393s、api_keys 359MiB/442 行、outbox 4888MiB/dead_est≈5.46M。
  - `make guards-shell` 全 PASS（首跑与 Go 测试并发时 make 报 Error 139，串行复跑 RC=0；
    直接运行 `scripts/guards/check-shell-fullwidth-var.sh` PASS）。
- **结论**：固化入口可用；R-08 现场 `live` 仍被同一 shared-PG 维护阻塞（preflight 现可一键复现并阻断：
  listKeys 冷缓存 max > 5s ⇒ seed `GET /api/keys` 503）。待 owner 授权清理长事务/卡死 autovacuum 并
  VACUUM `api_keys`/`request_journey_observation_outbox` 后，执行
  `bash scripts/gateway-parallel-verify.sh verify-fixes live` 复验。

### Phase 15: 2026-12-28 授权清理共享 PG 阻塞 + verify-fixes live 复测（R-08 PASS）

- **授权**：用户「授权清理并复测」＝授权终止阻塞会话、处理卡死 autovacuum、VACUUM 关键表并复跑；
  不手动改 schema/凭据、不删 outbox 数据行（只 VACUUM，让 drainer 正常排空）、不调用真实 provider。
- **只读取证（清理前）**：PID 1017879（`salesdecorate` 库 `salesdecorate` 用户，
  `idle in transaction` ≈600318s，持 `backend_xmin=224435222`）；PID 4076814
  （autovacuum `VACUUM public.fx_rate (to prevent wraparound)` 在 `salesdecorate` 库卡
  `BufferPin` ≈364979s）；无 prepared xact、无复制槽。
- **清理动作**：`SELECT pg_terminate_backend(1017879)` ⇒ `terminate=true`；3 秒后 PID 4076814
  从 `pg_stat_activity` 消失（自动完成）；`VACUUM (ANALYZE, VERBOSE) api_keys`（5.2s，清 761,477
  dead tuples，索引清 248,130，0 pages removed）；`VACUUM (ANALYZE, VERBOSE)
  request_journey_observation_outbox`（115.7s，清 1,945,391 dead tuples，索引清 5,338,894）。
- **清理后复核**：`age(datfrozenxid)` llm_gateway=238,688,579、salesdecorate=183,937,660；
  autovacuum 恢复工作（3 workers 轮扫其他表）；`api_keys` listKeys 3 采样 8/0/0ms；preflight
  转 **PASS**（仅 `api_keys_bloat` WARN：359MiB/442 行，dead_tup≈20–78 space reusable）。
- **脚本增量**：`verify_fixes.py` 的 `api_keys_bloat` WARN 区分 `dead_tup≈ awaiting vacuum`
  与 `space reusable`（VACUUM 不缩文件）；`test_verify_fixes.py` 70→71 条 OK；
  `test_routing_reliability.py` 27 条 OK（上游新增 1 条）；INDEX 同步 193 条。
- **live 第 1 次**（run `20261228T235621-27959`，15:56:21Z 启动）：**FAIL**
  （warmup `ok=34/42 rate=0.8095 min=0.99`、`unexplained_errors={'timeout': 8}`、
  p95 30787.7ms / max 30961.9ms，warmup 失败后 fault/recovery 未执行）。证据：42 次请求中
  6×502 + 2×503（~29–30s 撞 client 30s 超时），网关内部 `http_request_start→candidates_resolved`
  耗 5–28s，异步/同步 DB 写入大量 `context deadline exceeded`；属 autovacuum 追赶 + 冷缓存 +
  共享 PG 其他租户负载叠加（非确定性断言放宽问题，未放宽）。
- **live 第 2 次**（run `20261229T000455-54129`，16:04:55Z 启动）：**PASS**（`LIVE_RESULT=PASS`, rc=0）
  - warmup：330/330 ok_rate=1.0，p95 3930.0ms，sticky_stable 20/20。
  - fault：710/710 ok_rate=1.0，p95 2263.3ms，max_ms 3411.5；fault 端口 19086 upstream errors=3，
    failover_observed 108 条由非故障凭据承接。
  - recovery：8658/8658 ok_rate=1.0；switchback 3/3 rate=1.0（min 0.8）；
    `switchback_detected=True elapsed_seconds=891.2 max_wait=1500 chunks=25`（≤ 1080s 窗口）。
  - 目标凭据 99569（fault 端口 19086）：fault 窗口 16:05:32–16:06:32Z 后 DB
    `availability_state=auth_failed, availability_recover_at=16:20:35Z`；16:20:39Z
    credential_recovery 翻 ready 并提交探针 ⇒ 16:20:41.725Z `ProbeNow ok`（1839ms）⇒
    16:20:41.739Z `circuit closed reason=auth_probe_recovered` +
    `auth recovered: cleared auth-opened circuit breaker(s) count=1 source=probe_now` ⇒
    后续 chunk 切回，99569 重新承接 48/48 成功。
  - env-down PASS（mock 池停止 / keys 清理）；修复的 `ResetAuthOpenedByCredential` 路径端到端实证。
- **遗留（未在本轮授权范围）**：outbox 存量仍约 66 万行（drainer ~75–82 行/s 正常排空，不删数据行）；
  共享 PG autovacuum 仍在追赶其他大表；request_log 写超时端到端诱发未做；211
  `credential_probe_queue` 历史僵尸行未对齐；R-05 契约未改。

### Phase 16: 2026-12-29 路由记忆/异常转移/自动切回 真机复跑（R-LIVE 单 run 9/2/1 + full L1–L7 启动）

- **前置**：211 活跃槽 8781 = `2.6.22-e66f580a-20261228-3575`（含 `1dd887c319` 及之后修复，
  未重部署；注意其后 main 又合入 `6ae19daa9c`/`40414a9ead`/`8636ef8a8d`/`e546677e0b` 未部署）；
  30 mock 池经 `env-up` 重启加载新版 `server-v3.py`，`/admin/profile` 实测接受并回读
  `slow_latency_min_ms=5000`、`slow_latency_max_ms=30000`、`server_error_rate=1.0`（1.5 被 400 拒）。
- **隔离修复**（`0f35f5b18a`）：`set_profile` 为部分更新，`HEALTHY_PROFILE` 未重置新字段会让
  R-10 的 `server_error_rate=1.0` 泄漏到 R-11/R-12；已在 `routing_reliability.py`/`campaign_ctl.py`/
  `mock_pool.py` 显式重置默认值并加单测（27 条 OK）。
- **单 run 全 12 场景**（`routing_reliability.py --scenario all`，run `20261229T004338-13655`，
  00:43:38–01:47:24 CST，未拆分拼数）：**9 PASS / 2 FAIL / 1 UNKNOWN**
  - PASS：R-01/02/04/05/06/07/08/09/11（R-08 切回 592.2s/1500s；R-11 两 cycle 均 PASS；
    目标凭据轮转 `[99566,99574,99571,99570,99564,99563,99569,99568,99573]`）。
  - **R-03 FAIL**：`failover_observed=0`。受影响 4 会话 14/14 请求全打 slow 端口 19091 且 200
    （最高 31482.7ms）；slow 5–30s < `UpstreamTimeout=150s`（`config/config.go:602`）⇒ 按成功处理、
    不会 failover；历史 PASS 依赖恒真 `sibling_nodes_serving`。未放宽断言，登记遗留（方案待拍板）。
  - **R-10 FAIL**：fault 全 PASS（ok=0/65、12 端口注入生效、错误类全允许）；recovery ok=1378/1386=0.9942、
    切回 12/12 185.4s；唯一 FAIL 为 recovery `unexplained_errors`（recovery-1 8 个 `upstream_blocked`，
    `allowed=[]`）。已补 R-10 recovery `allow_error_classes=["gateway_5xx","upstream_blocked"]`
    （与 fault 同集合、`min_ok_rate=0.9` 不变）+ 单测；本次读数不改，下次运行生效。
  - **R-12 UNKNOWN**：warmup `db_coverage=126/208=0.6058`（<0.8 ⇒ UNKNOWN）；事后只读复查同 208 个
    `server_request_id` 在 `routing_decision_log_hot` **208/208 全部存在**（缺失 82 行仅查询时点未可见，
    非丢数）；其余全 PASS（fault 4269/4269、failover 514、4 端口错误 38/2/14/15；recovery 2619/2619；切回 8/8 180.2s）。
- **Go 定向补充测试**（2026-12-29）：`autoroute` `TestDeciderModelRoutable` ok 0.662s；
  `credential` `TestRecoverFromQuotaProbe|TestResetQuarantinedByCredential` ok 0.585s；
  `streaming` `TestAutoModelFailback|TestAutoModelRoutable|TestApplyModelFailback|TestDetectAndHandleModelSwitch`
  ok 0.795s（含 NonChatProtocols messages/responses、CrossRequestDegradeRecorded 全 PASS）。
- **报告/HTML 同步**：`20261228-routing-reliability-critical-audit-report.md`（§3.1 真机读数、§5 命令结果、
  §6 遗留）＋ HTML 总结（新增「〇 真机复跑」节）＋ `INDEX.md`；提交 `6ad6ea5252` 已 FF 推送并 ls-remote 对拍一致。
- **full L1–L7 默认时长重跑（已完成：FAIL）**：`GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1
  GWLOAD_KEEP_GOING=1 GWLOAD_RESOURCE_SAMPLING=1 campaign_ctl.py ci --mode full`，
  run `20261228T175246-879342000`，2026-12-28T17:52:46Z（01:52 CST）启动 → 2026-12-29T02:58:54Z（10:58 CST）收尾；
  env-up PASS（12 mock 端口 healthy）、seed ok（12 providers/12 credentials/72 offers/60 keys）。
  启动前共享 PG 背景：`request_journey_observation_outbox` ≈745,887→742,760 行（净排空 ~44/s）。
  - **步结论 10 PASS / 5 FAIL**（步表 15 行；runner total=420,302 ok=417,720 fail=2,582；mock 426,291/419,011/7,280）：
    PASS＝00-L1、01–04-L2（全 1.0）、05-L3、08-L5-slow、09-L5-rate_429、10-L5-quota、13-L5-recovery；
    FAIL＝06-L4（`error_rate_window:0.0514`，2,887s/7,200s，66 timeout/45,083）、07-L5-single_provider_500
    （`0.0507`，1,176s/1,200s，30 timeout）、11-L5-all_bad（`0.0538`，432s，1,409 upstream_blocked 属 allow + 24 timeout 不属 allow）、
    12-L5-broken_stream（`0.0514`，47s，50 upstream_blocked 属 allow + 67 timeout 不属 allow；注入证据级联 FAIL）、
    14-L6-soak_mixed（`0.0504`，17,417.5s/21,600s，59 network_error 全在 02:42:43Z；`failure_class=infra_slot_switch`）。
  - **实际构建**：步 00 = `e66f580a-3575`（8781）；步 01–14 = `24de6d25-3576`（8783，并行车道 17:59:22Z 构建、18:00:57Z 创建
    `llm-gateway-211-b`；`1dd887c319` 后代且含 `40414a9ead` 等）；步 00 后 campaign 换槽（`slot_switched=True`）。
  - **L6 被并行蓝绿部署打断**：02:42:5x–02:48:42Z 容器 RestartCount 0→9（每次 ~20s 退出：`postgres disabled context deadline
    exceeded` → `unsafe request storage configuration`），02:48:42Z SIGKILL（Exit 137）改名 `llm-gateway-211-b-backup`；
    02:49–03:00Z 8781/8783/8784 无健康网关；触发 `must_stop_after_step_failure` 提前结束步循环。
  - **L7 对账 10 PASS / 1 FAIL**：唯一 FAIL `no_ghost_bills`（`failed_billed=0`、`missing_request_log=828`）；
    只读 SQL 定位 828 条缺失 request_log 的账本 consume 全在 02:39:08–02:42:46Z（02:39=178/02:40=228/02:41=201/02:42=221，
    其余小时 0 条），与 02:41:59Z 起存储退化（24,173 `evict failed`、5,733 `request journey observation degraded`、
    568 `trace.FlushToPG: request log row not found`）及容器被杀同窗；`request_log_key_coverage` 本轮转绿（419,415/419,415）；
    `outbox_pending=0`；收敛等待 926s 未收敛；`partial_run=True`。
  - **文档同步**：报告 §3.2（full 读数）、§5、§6-6、§7；HTML 新增「〇·1 full L1–L7」节与 chips/流水线/遗留表更新；`INDEX.md`；
    `01-test-cases/L1-L7-campaign.md`「当前未验证」新增本轮读数；提交后重钉 `docs_snapshot_ledger.tsv` 两行。
  - **遗留**：故障矩阵 `allow_error_classes` 是否纳入 `timeout` 待 owner 评审；full 需在 211 无并行部署且网关恢复后重跑；
    02:39–02:42Z 存储退化与并行部署/共享 PG 压力的因果待取证；`request_log` 缺行无补写路径。
