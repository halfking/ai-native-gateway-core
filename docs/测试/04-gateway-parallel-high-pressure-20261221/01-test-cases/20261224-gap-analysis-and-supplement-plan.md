# 设计对照、遗漏路径与补测方案（2026-12-24）

本文件基于 2026-12-21/22 的实际压测证据，对照方案 F2/F3（阶段顺序）、H1/H2（观测）、
I3/I4（对账与计费矩阵）、J1/J4（通过标准与容量结论）逐项检查，列出遗漏路径、已落地的
harness 补强与补测执行方案。目标：**不放宽任何断言、不伪造通过**，把此前没跑到的阶段/证据补齐。

## 1. 之前测试的取证基线

### 1.1 full #9（`run_id=20261222T064010-915724000`，12-22 14:39–17:08 CST）

- 已执行并通过 L1/L2/L3（步骤 00–05）；在 `06-L4-healthy` 第 67 分钟触发
  `error_rate_window:0.0519` 停止：total=57516、ok=57470、fail=46
  （`timeout` 43、`network_error` 3），p95=17957.4ms、p99=29488.3ms。
- 46 条失败集中在 09:06:32Z–09:07:12Z，客户端完成时间出现空洞；该步 mock snapshot
  因 SSH banner timeout 失败（无 mock 证据），当时也未采资源指标 ⇒ 根因未定。
- **L5 / L6 / L7 从未执行**；L7 的 11 条断言全部 UNKNOWN。
- 已部署在役构建：`2.6.21-a706a974-20261224-3548`（build_seq 3548，12-24 14:47 部署），
  `cf3dc99e22`（R-05/06/07 修复）已包含；当前 main `87d4c1845e` 尚未部署。

### 1.2 full #9 窗口的 L7 只读对账试跑（2026-12-24，只读 211 `llm_gateway`）

用 `--since 2026-12-22T06:40:00Z --until 2026-12-22T09:08:08Z` 实际执行，发现两类问题：

1. **断言口径 bug**：`three_tier_ledger_consistency` 旧逻辑只看
   `billing.three_tier_deduction_enabled=true / observe_only=false`，但 211 的
   `billing.three_tier_tenant_whitelist="quota-e2e-20261216"`，campaign 租户
   `gwload-tenant-*` 不在白名单，网关按设计回落 tenant-only（`not_whitelisted`）。
   旧断言把 `org_present=0 user_present=0` 误判 FAIL。
2. **真实产品发现**：`no_ghost_bills` FAIL，`ghost_bills=33`。拆解后
   `failed_billed=0`、`missing_request_log=33`：33 个 request_id 在 32 客户端
   `requests.jsonl` 中均为 `ok=true status=200` 且 `credit_ledger` 已有 consume（-1），
   但 `request_logs_with_current_month`（来自 `session_turns` + `session_turn_details`）
   查无该行。扩大到全历史共 58 条，分布在 4 个 run、58 个不同 session、全部 4 种入口、
   6 模型和多租户；latency 大多 ≥6s。表现为「成功且扣费但请求日志缺失」。
   - 新断言拆分归因后仍判 **FAIL**（不放宽）。
   - 该问题不在本轮测试方案改动范围（不改网关产品代码），保留为待查缺陷证据：
     样本见 `reconciliation.json` 的 `missing_request_log_samples`。

### 1.3 R 路由可靠性套件（R-LIVE-01..12）

- 12-22 17:33–17:40：R-01 连续 4 次（前 3 次 UNKNOWN/FAIL，第 4 次 PASS）。
- 17:41 大轮：R-02/03/04 PASS；R-05 FAIL（`fault_port_attempts_bounded` 100>60）、
  R-06 FAIL（switchback 0/3，等满 720s）、R-07 FAIL（switchback 0/3，等满 480s）；
  运行中断，无 `run-summary.json`；**R-08..R-12 从未执行**。
- 后续提交 `cf3dc99e22` 已修复 R-05/06/07 相关问题（quota 探针解除 QUARANTINED、
  短配额窗口、R-05 注入延迟与动态上限、注入生效校验），并已含在在役 build 3548。
- R-13（`model=auto` live）仍为已登记的 UNKNOWN 边界。

## 2. 对照整体设计发现的遗漏路径与处置

| # | 设计条目 | 之前状态 / 证据 | 遗漏 | 本轮处置（harness） |
|---:|---|---|---|---|
| 1 | F2 L1–L7 全阶段执行 | full #9 在 L4 中止，L5–L7 永远漏跑 | 旧 orchestrator 任一步失败即 break | 新增 `GWLOAD_KEEP_GOING=1`（默认关）：流量/证据/对账失败继续跑后续步骤并保留总体 **FAIL**；`infra_error`/`infra_slot_switch`/`auth_error`/`guard_violation`/exit 2 仍立即停 |
| 2 | H1/J4 资源曲线 | J4 报告 UNKNOWN，无 CPU/RSS/goroutine/FD/PG/Redis 采样 | 采样器未实现 | existing211 每步后台 15s 采样（`resources.jsonl` + 步摘要）：gateway b/s `docker stats`、`/metrics`（goroutines/RSS/open_fds/GC）、`pg_stat_activity`、Redis 内存、`request_wal_events_total`；报告输出资源峰值表；仅隔离模式/采集失败保持 UNKNOWN |
| 3 | F3/J1 注入生效与恢复入池 | 只看 runner 成功率；未验证注入端口真被请求、恢复后重新入候选 | L5 故障证据缺失 | 新增 `fault_evidence`：注入角色端口 `requests_total>0`、`profile.mode` 匹配、错误类或 token-quota 注入需 `requests_error>0`；healthy/recovery 要求 12 端口均 `mode=healthy` 且 `requests_total>0`；snapshot 不可用记 UNKNOWN；报告新增 L5 证据表 |
| 4 | F3 场景 5 / I4 配额回落 | L5 `quota_exhausted` 用 mock `mode=quota_exceeded`，其 `{"type":"insufficient_quota"}` 429 body 被网关 `errorsx` 归为 `rate_limit`（已用 `go run` 实测），未走配额路径 | 配额耗尽→回落→窗口重置→恢复未被覆盖 | 改用与 R-LIVE-06 一致的 token-window profile：`mode=healthy` + `token_quota_total=1` + `token_quota_window_seconds=300` + `token_quota_exhausted_mode=periodic`（402 + 真实 reset 时刻），1200s 步骤内可完成耗尽/切兄弟/窗口恢复 |
| 5 | F3 场景 7 / J1 recovery | smoke 恢复窗 30s，实测 19089 因 `upstream_down` 初始冷却 30s 整窗 0 请求（成功 12/12 但仍被证据判 FAIL） | 恢复窗短于网关冷却，断言本身不可满足 | smoke `recovery_healthy` 时长 30s→90s（>30s 冷却 + 探针间隔）；full L5 recovery 保持 1200s |
| 6 | I3 三层断言 | 白名单导致的 tenant-only 回落被误判 FAIL | 断言未感知 211 实际 settings | `three_tier_ledger_consistency` 感知 `billing.three_tier_tenant_whitelist` + campaign `tenant_ids`：全部不在白名单 ⇒ 要求 org/user=0 才 PASS（`not_whitelisted`）；在白名单 ⇒ 原严格 org/user 对齐；部分在白名单 ⇒ UNKNOWN |
| 7 | I3 无幽灵账单 | 33 条 missing log 被笼统计为 ghost | 无法区分「失败却扣费」与「成功扣费但日志缺失」 | SQL/断言拆分 `failed_billed` 与 `missing_request_log`（任一 >0 仍 FAIL），分别给样本 |
| 8 | 可重复执行 | 12-24 smoke 首跑被 `gwload-cred-19081` 旧运行态（`availability=unreachable`、`quota_state=periodic_exhausted` 至 2027-01-01）阻断 seed | seed 只校验不清理 campaign 凭据运行态 | seed 在验证前对 `gwload-cred-*` 调 `POST /api/routing/credentials/{id}/reset-state` 清运行态（仅限 campaign 凭据；provider/key/capacity/status 仍严格校验；非 campaign 不触碰），并记录 `credential_state_resets` |
| 9 | I4 回落分支矩阵 | 开关关/observe-only/org blacklist/缺钱包未逐场景独立采样 | 仍无独立样本 | 保持已登记限制（本轮不改 211 settings/schema/凭据）；当前 211 仅覆盖 `not_whitelisted` |
| 10 | R-LIVE 全矩阵 | R-08..R-12 从未执行 | 缺口 | 本轮完整重跑 12 场景（自动 env-up/seed/恢复/清理） |
| 11 | 报告可归因 | 旧 `reconciliation.json`（无 run_id）可被 report 当成本轮结果 | 跨轮证据串签 | report 仅在 `reconciliation.run.run_id == 当前 run_id` 时采纳对账；否则标 `NOT_EXECUTED` |

## 3. 补测执行顺序

1. **离线门禁**：`py_compile` + `unittest`（`test_campaign.py` + `test_routing_reliability.py`，当前 105 条）。
2. **只读预检**：`campaign_ctl.py preflight --live`（活跃端口/schema/工具链）。
3. **smoke 门禁**：`ci --mode smoke`（healthy 60s → 500 故障 30s → 恢复 90s）；
   要求 runner 全成功、L5 证据 PASS、资源采样 COLLECTED、报告对账 NOT_EXECUTED。
4. **R-LIVE 全 12 场景**：独占 mock 池执行 `routing_reliability.py --scenario all
   --heavy-clients 40 --heavy-duration 300`，保存 `routing-reliability/<run_id>/run-summary.json`；
   重点核验修复后的 R-05/06/07 与首次执行的 R-08..R-12。
5. **full L1–L7**：`GWLOAD_KEEP_GOING=1 GWLOAD_RESOURCE_SAMPLING=1` 执行
   `ci --mode full`（默认时长合计约 11.7h：L1 600s + L2 4×600s + L3 1800s + L4 7200s +
   L5 7×1200s + L6 21600s + L7 60s），后台运行并持续观察 `run-progress.json`。
6. **结果核验**：report + `reconciliation.json`（run_id 匹配）；核对
   `fault_evidence` 全 PASS、资源采样每步 COLLECTED、L7 11 条断言状态与证据。

## 4. 判定与不掩盖原则

- `GWLOAD_KEEP_GOING=1` 只改变「是否继续跑后续步骤」，不改变总体结论：任一步 FAIL/UNKNOWN
  或对账 FAIL，最终仍是 FAIL/UNKNOWN。
- L5 证据、资源采样、对账断言均为独立证据面，不用 runner 成功率替代。
- 真实缺陷（如 `missing_request_log`）保持 FAIL 并留样本，不通过修改断言或重试掩盖。
- 既有明确 UNKNOWN 边界：I4 回落分支矩阵、R-13 `model=auto` live、隔离模式真实环境未测。

## 5. 执行结果回执（2026-12-25 回填）

- **smoke**：`20261224T084244-011058000` **PASS**（3 步 2,222/2,222/0；p95 1,932/6,952/2,114 ms）。
- **R-LIVE 全 12 场景首跑**：`20261224T164710-44238` **FAIL（5 PASS / 7 FAIL）**——R-01/03/05/06/09 PASS；
  R-02/04/07/08/10 仅 recovery switchback 断言 FAIL（warmup/fault 全 PASS）；R-11/R-12 因 `.30`
  SSH banner timeout `scenario_exception` 未真正执行，已单独补跑（`20261225T005313-15463`）。
- **full L1–L7**：`20261224T102130-416952000` **FAIL**——执行 15/16 步（8 PASS / 7 FAIL），18:21:30 → 00:46:11 CST；
  runner total=299,032 / ok=295,079 / fail=3,953（timeout 1,340 + upstream_blocked 2,613）；L6 在 3h/6h 因
  `rotation_error`（`.30` SSH banner timeout 中断轮换线程）早停并触发编排器停止，**L7 inline 未执行**。
- **L7 回顾对账**（只读，同 run_id 窗口 10:21:30Z → 16:47:11Z）：**FAIL（8 PASS / 2 FAIL / 1 UNKNOWN）**——
  `no_ghost_bills` FAIL：`failed_billed=0, missing_request_log=258`；`mock_receipt_aggregate` FAIL：mock 快照因
  `.30` SSH 缺失 09/11 两步；`wallet_delta_reconciles` UNKNOWN：`wallet_before` 未落盘。
- **本轮新发现（详见最终报告）**：① 服务端记录 success 且 <5s、客户端 30s 读到超时（L4 30/42、recovery 15/16、
  L6 7/9），同时段网关 recorder/outbox 队列满、`trace.FlushToPG: request log row not found`；② `missing_request_log=258`
  条扣费无日志（12-22 窗口 33 条）；③ rate_429 的 30s 客户端 timeout 短于 L465 限流排队 120s 预算；④ all_bad
  首批请求 78.5–93.0s 才失败而非快速 503；⑤ `.30` SSH banner timeout 导致两步 fault_evidence UNKNOWN、轮换中断。
- **R-11/R-12 补跑**（`20261225T005313-15463`，00:53–01:17 CST）：R-11 **FAIL** —— warmup 20/20、fault-c1
  219/219（19081 delta=11 ≤ 40）、sibling 215 全 PASS；recovery-c1 1,884/1,884 ok，但 `switchback` 0/3
  （rate 0.0 < 0.8）、`switchback_detected` FAIL（elapsed 495.8s / max_wait 480s，chunks=18；原凭据 99564 →
  latest 99566/99571/99567），cycle 1 失败后终止（cycle 2 未执行）。R-12 首跑 **FAIL**：warmup 181/181、
  fault 2,466/2,466（max 37.1s ≤ 135s）、recovery 4,080/4,080 均 ok，但暴露 2 处 harness 缺陷 ——
  ① `execute_scenario` mixed_heavy 分支把 `port_by_cred`（cred→port）当 port→cred 查 ⇒ `affected_sessions=[]`、
  `affected_requests=0` ⇒ `switchback` UNKNOWN、`switchback_detected` 以空集合误报 FAIL；
  ② fault 沿用固定上限 `max_fault_port_requests=heavy_clients*4=160`，未按受影响流量缩放（19090=357 次，而
  14 个 pinned 会话故障期共 764 条受影响请求，0.47 倍；按 R-05 的 `max_fault_port_attempts_per_affected=1.5`
  口径 allowed=1,146）。已修复 `routing_reliability.py`（新增纯函数 `affected_sessions_for_ports` + R-12 改用
  缩放口径）并补回归用例（离线 `unittest` 105 条全绿）；修复后单独重跑 R-12（`20261225T012115-14139`）：
  **FAIL** —— warmup 95/95（db_coverage 1.0）、sticky 40/40 PASS；fault 2,607/2,607 ok（max 95.7s ≤ 135s；
  `fault_port_attempts_bounded` PASS：affected_requests=732×1.5 ⇒ 上限 1,098，delta 19080=105/19086=11/19087=21/19090=293；
  sibling 2,372）；recovery 4,185/4,185 ok，但 `switchback` 6/13 = 0.4615 < 0.8、`switchback_detected` FAIL
  （elapsed 549.5s / max_wait 540s，15 chunks）。明细：99563(19080) 3/3 与 99573(19090) 3/3 回归；
  99569(19086 rate_limited) 3 个与 99570(19087 periodic quota) 4 个共 7 个会话 540s 内未回归
  （与 R-04/R-07 首跑一致）。修复后两处 harness 缺陷不再出现，R-12 的 FAIL 仅由真实 switchback 未达 80% 触发。
- **总体仍为 FAIL**，不将任何 FAIL/UNKNOWN 记作通过；详见 `05-reports/20261224-full-gap-test-report.md`
  与同名 `.html`、自动报告 `05-reports/campaign-summary.md`、对账 `05-reports/reconciliation.json`。
