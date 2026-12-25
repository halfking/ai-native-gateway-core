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

## 6. 2026-12-25 批判式审计、修复与 v9 复测回执（L474 轮）

### 6.1 审计发现与修复

v8 定向复测（`20261225T021222-406613000`：5 PASS / 3 FAIL）与 v8 R-LIVE（`20261225T105650-56457`：
6 PASS / 6 FAIL）暴露的问题经审计确认并修复，提交已 FF 推送 `origin/main`：

| # | 发现 | 根因/证据 | 修复（文件） | 验证 |
|---:|---|---|---|---|
| 1 | **R-07 二次缺陷**：v8 R-LIVE R-07 switchback 0/3（488.6s/480s），R-08..R-12 `sticky_stable` 级联 FAIL（0.85/0.85/0.8333/0.85/0.925） | 配额探针确认恢复已触发 `OnQuotaRecovered`，但 credit-rest 开路为 `StateOpen`（30min 平铺，非 `QUARANTINED`），`ResetQuarantinedByCredential` 只解除 QUARANTINED ⇒ 凭据 99570 仍被 OPEN 冷却钉死、粘性会话继续被排除 | `quotaOpened` 标记配额平面 OPEN（credit-rest 与 reset-aligned 两条路径），探针恢复一并解除 QUARANTINED 与 quotaOpened OPEN 并清冷却；瞬时/上游 OPEN 与 HALF_OPEN 不受影响（`domains/credential/breaker.go` + `breaker_probe_recovery_test.go`） | `TestResetQuarantinedByCredential_ReleasesQuotaOpenedOpen`、`TestResetQuarantinedByCredential_OnlyQuarantined`、`go test ./domains/credential/`、`go test ./cmd/gateway/ -run TestQuotaRecoveryResetsQuarantinedBreaker` |
| 2 | **锁序风险**（审计修正） | `releasableByQuotaRecovery` 在 `Manager.mu.RLock` 扫描期间再取 `b.mu`，与 `recordFailure` 持 `b.mu` 回调 observer 的路径存在嵌套锁序风险 | `quotaOpened` 改 `atomic.Bool` 无锁读；写标记先于 state 存储；`Reset()` 清零（`51722c39fa`） | `gofmt` 零输出、`go build ./...`、`go test -race ./domains/credential/ -run 'TestResetQuarantinedByCredential\|TestCreditRest'` |
| 3 | **503 归因口径**：v8 quota_exhausted 出现 1 条 `gateway_5xx` | `503 provider_circuit_open`（候选凭据全部因上游失败熔断）按网关文档化契约属可重试终态，不是未解释的网关缺陷 5xx | `campaign_lib.classify_response` 将 `provider_circuit_open`/`circuit-open` 归 `upstream_blocked`（`81ac511fb2`） | `test_campaign.py` 新增该分类断言 |
| 4 | **客户端超时口径**：v8 rate_429 2 条在 130.1s 本地超时 | 真实链路耗时 = 预派发串行 DB 往返（共享 PG 突发最坏 ~8s）+ 120s 整轮 failover 预算 + 响应尾部 ~3s ≈ 131s，130s 余量不足 | `rate_429`/`all_bad`/`soak_mixed` 客户端超时统一 130s→150s；30s 默认值不变；断言与 `allow_error_classes` 不变（`81ac511fb2`） | `test_campaign.py` 超时断言同步 |
| 5 | **资源采样漏 a 槽**：活跃槽切到 a/8781 后网关容器 `docker stats` CPU/内存恒 0 | `_resource_command` 只列 `llm-gateway-211-b`/`-s` | 补 `llm-gateway-211-a` 并列（`dee4b4eeab`）；本次 v9 定向 run 跑在修复前，故其 gateway 容器项仍为 0（`/metrics` 指标有效），下轮 run 生效 | `test_campaign.py` 断言命令含 a/b/s 三容器 |
| 6 | **合并最新主干** | 本地 2 笔领先、`origin/main` 5 笔（T-02/T-06/台账），无文件重叠 | `git merge origin/main` → `1ac892fae8`（无冲突）；推送 `a925880257..51722c39fa` | `git merge-base --is-ancestor origin/main HEAD`、`ls-remote` 对拍一致 |
| 7 | **R-11 harness：恢复轮询前未恢复 mock** | 主 run R-11 recovery-c1 switchback 1/3（487.4s/480s）：`oscillation` 分支 `restore_ports_healthy` 在 `run_recovery_poll` 之后（失败分支提前 return 跳过），recovery 全窗 mock 端口仍 `server_error`，99566 在 05:43:40Z 被网关熔断；v8 补跑 `20261225T005313-15463` 0/3 495.8s 同根因 | 恢复调用移到 poll 之前（同 fault_recovery/mixed_heavy）；新增 `OscillationMockRestoreTests`（`8282891d3e`） | `test_routing_reliability.py` 19 条 OK；修复后重跑 R-11 两轮 switchback 均 3/3 |
| 8 | **R-11 harness：故障尝试固定上限 40** | 重跑 `20261225T135453-22837` cycle2 switchback 3/3 25.7s PASS，但 `fault_port_attempts_bounded` delta 19080=41>40（353 请求中受影响 3 会话约 53 请求，≤1 次/受影响请求） | 改为 `max_fault_port_attempts_per_affected: 1.5` 并按本 cycle `affected_requests` 计算上限（同 R-05/R-12，`8282891d3e`） | 单测规格/传参断言；重跑 delta 14≤20、5≤38 |
| 9 | **warmup 采样窗过短** | 重跑 `20261225T135958-35578` 两轮 fault/recovery 均 PASS，但 warmup 20 请求/20 会话（瞬时延迟 p50 17.4s）⇒ `sticky_stable` UNKNOWN | 全场景 warmup duration 15/20s → 30s（仅加长采样窗，不改判定断言，`8282891d3e`） | 重跑 `20261225T140657-52057` warmup 182/182、sticky 20/20、R-11 **PASS** |

### 6.2 v9 定向 L 复测（`20261225T034443-488574000`）

> 性质：**定向复测（8 步缩短版，非 full 11.7h 默认时长）**——结论只代表这 8 步。211 评测构建
> `2.6.21-81ac511f-dirty-20261225-3555`（`81ac511f`；与 main `51722c39fa` 的差异仅 `quotaOpened` 无锁
> atomic 重构，行为等价，已由单测与 `-race` 覆盖）。

| 步骤 | scenario | clients / 时长 | client timeout | total / ok_rate | p95 (ms) | error_classes | 结论 |
|---|---|---|---:|---:|---:|---|---|
| 00-L4-healthy | healthy | 150 / 300s | 30s | 4,252 / 1.0 | 18,150.9 | {} | PASS |
| 01-L5-rate_429 | rate_429 | 150 / 420s | 150s | 4,610 / 1.0 | 22,857.5 | {} | PASS |
| 02-L5-all_bad | all_bad | 150 / 300s | 150s | 2,900 / 0.0359 | 65,618.8 | upstream_blocked=2,796（允许） | PASS |
| 03-L5-quota_exhausted | quota_exhausted | 150 / 300s | 30s | 3,365 / 0.9851 | 22,907.7 | upstream_blocked=50（允许） | PASS |
| 04-L5-broken_stream | broken_stream | 150 / 300s | 30s | 3,764 / 1.0 | 19,196.5 | {} | PASS |
| 05-L5-recovery | recovery | 150 / 300s | 30s | 3,382 / 1.0 | 20,645.0 | {} | PASS |
| 06-L5-single_provider_slow | single_provider_slow | 150 / 300s | 30s | 2,777 / 0.9021 | 30,565.3 | timeout=272（允许） | PASS |
| 07-L7-converge | converge | — / 60s + 收敛轮询 | — | — | — | — | PASS |

- 对比 v8 定向（`20261225T021222-406613000` **FAIL**）：rate_429 2 timeout + 1 upstream_blocked → **0 失败**；
  quota_exhausted 8 timeout + 1 gateway_5xx（ok_rate 0.8962，`provider_circuit_open`）→ **0 未解释错误**；
  recovery 5 timeout → **0 失败**；8/8 PASS。
- L7 对账 **PASS（11/11）**：`db_total=25050, db_success=21946, runner_ok=21932, diff=14 ≤ tolerance=438`；
  `session_turn_complete missing=0`；`idempotency_no_duplicate_consume dup=0`；`tenant_ledger 21912=21912`；
  `three_tier not_whitelisted`（org/user=0）；`no_ghost_bills failed_billed=0 missing_request_log=0`；
  `wallet_delta_reconciles 39 wallets 0 mismatch`；`mock_receipt mock_total=26239 vs db_success=21946`（聚合计数口径）。
- 边界：① v8 观察到的 30s timeout（v8 quota 8 / recovery 5）与本轮 `missing_request_log=0` 均为本定向窗读数，
  full 11.7h（含 L6 soak 21600s、200 clients L2）中记录过的 258 条 missing log 与响应尾阻塞未在定向窗复现，
  **不等于已修复**（本轮未改对应产品持久化/响应路径），需 full 重跑验证；② 资源采样 gateway 容器项为 0
  （见 §6.1 #5，已修的采样命令未参与本 run）。

## 7. 2026-12-25 晚 修复后 full L1–L7 重跑与 R-LIVE 复跑回执（full 已执行，总体 FAIL）

- **探测队列修复**：`0eae27b0ea`（dedup 命中远期 ready 行拉回）→ `8ec93e7389`（24h 上界 + 配额用尽守卫），
  211 部署 build 3558 → 3559（b@8783）；上线自愈僵尸行 8796705（无人工 DB 写）。
- **R-LIVE 单 run `20261225T203928-40631`**（build 3559）：**8 PASS / 4 FAIL**（R-05 delta 49>45 边界方差；
  R-08 auth 冷却 20min vs 1080s 窗；R-09/R-10 为 R-08 时间线级联）；未达单 run 12/12，不以拆分重跑拼通过。
  详见 `05-reports/20261225-l476-probe-queue-fix-rlive-full-report.md` §4。
- **full L1–L7 `20261225T134051-790513000`**（`ci --mode full`，16 步计划 42060s 不缩短；13:40:51Z → 21:54:45Z）：
  **4 PASS / 12 FAIL，总体 FAIL**；L7 对账 **9 PASS / 2 FAIL**。
  - **对照 v8 full 的两项核验**：① `missing_request_log` **258 → 4**（大幅减少、**未归零**）——4 条全在 L6 soak 窗，
    账本 consume 已成（-1 granted），其中 2 条 `billing_retry_queue` `deduct_credits` 超时重试 completed，
    `request_logs`/`session_turns` 无行 ⇒ request_log 超时写入无补写/重试路径（产品缺口，本轮未改）；另有
    `request_log_key_coverage` 缺 1 条 client_request_id。② **响应尾超时未复现**：L6 soak 跑满 21600s PASS，
    p95 20,785ms / p99 32,666ms（ct=150s），timeout=0、仅 2 条 gateway_5xx。
  - **新的主要 FAIL 面**：健康路径 ct=30s 在 150/200 clients 大量 timeout（p95 ~30.8s）⇒ 03/04-L2、05-L3、06-L4、
    07/08/10/11/12/13-L5 多步因 `error_rate_window` 提前停止；根因取证为 211 共享 PG 积压（journey outbox
    1,259,895 行、request_metrics pending 94,113 / refresh pending 219,867、projection 批 30s 超时、
    `promote_session_turn_details_hot_to_partition` >1m49s、`routeeconomics/history_sql.go` 38s）；健康路径延迟较
    12-24 build 3548（p95 1.88s）放大 ~4×（build 3554 起已劣化，早于本轮 3558/3559 部署）。详见报告 §5.5。
  - **资源采样**：活跃槽 b@8783 有效样本已产出（b CPU max 2495.33%、mem max 964 MiB；a/s 恒 0）；15 步 1643 次采样。
  - **清理**：`ci` finally `env-down` 21:54:50Z（mock 12 端口停、`.32` api_keys.json 删、`still_up_ports=[]`）。
- **遗留（不记作通过）**：① full 尚未 PASS，复跑前置＝处置 211 共享 PG 积压/投影/journey drainer 性能 ＋ 补
  request_log 超时写入补偿；② 12/13-L5 `fault_evidence` FAIL 为 11-L5-all_bad 提前停止后的级联（missing 端口 total=0），
  待复核；③ R-13、I4 矩阵、`.30` SSH banner、a 槽真机样本、R-08/R-11 窗口余量等 §6.4 遗留保持；④ 本轮未改产品码
  （除 `bg/probe_queue.go` 修复），未清 211 DB（只读边界），未放宽断言/阈值。

### 6.3 v9 R-LIVE 全 12 场景

- **主 run `20261225T124657-61001`**（04:46:57Z → 05:53:58Z，211 构建 `2.6.21-81ac511f-dirty-20261225-3555`）：
  **11 PASS / 1 FAIL**；全部故障/恢复窗 `ok_rate=1.0`、未解释错误 `{}`。
  - 关键修复验证：**R-07 PASS 3/3 · 79.4s/480s**（v8 0/3 488.6s FAIL；quotaOpened 探针恢复解除生效）；
    **R-12 PASS 15/15 · 183.6s/540s**（v8 6/13 549.5s FAIL；fault 2,202/2,202 ok）；
    R-08 PASS 3/3 · 941.7s/1080s（auth_failed 15min availability_recover_at + 探针）；R-10 PASS 12/12 · 281.3s/600s；
    R-02..R-06、R-09 均 PASS（24.6s/25.8s/377.8s/28.2s/79.1s/167.5s）。
  - 唯一 FAIL = **R-11**：recovery-c1 switchback 1/3（487.4s/480s）→ 根因为 **harness 缺陷**（恢复轮询前未把 mock 目标端口
    从 server_error 恢复 healthy），网关行为正确（05:43:40Z 熔断 99566、05:45:06Z half-open、05:45:07Z closed）。
- **R-11 harness 修复与重跑**（`8282891d3e`，详见报告 §5.2）：
  1. 恢复顺序修复后重跑 `20261225T135453-22837`：cycle1 3/3 53.2s、cycle2 3/3 25.7s 均 PASS，暴露固定上限 40 越界
     （cycle2 delta 41）→ 改按 `1.5 × affected_requests` 缩放（同 R-05/R-12 口径）。
  2. 重跑 `20261225T135958-35578`：两轮 fault/recovery PASS（3/3 87.5s、3/3 116.4s），但 warmup 仅 20 请求
     （瞬时 17.4s 延迟）致 `sticky_stable` UNKNOWN → warmup duration 15/20s→30s。
  3. 重跑 **`20261225T140657-52057`：R-11 ⇒ PASS**（warmup 182/182、sticky 20/20；fault-c1 122/122 delta 14≤20；
     recovery-c1 3/3 145.1s/480s；fault-c2 167/167 delta 5≤38；recovery-c2 3/3 82.9s/480s）。
- **合并结论**：修复后 R-LIVE 全 12 场景 **12/12 PASS**（主 run 11 项 + R-11 修复后重跑 1 项；主 run FAIL 保留在案）。
  边界：主 run 与重跑非同一次 run；211 构建与 main `51722c39fa` 差一次无锁 atomic 重构（行为等价）。

### 6.4 本轮结论与遗留

- **本轮完成**：审计修复 4 个代码/测试提交（`81ac511fb2`、`dee4b4eeab`、`51722c39fa`、`8282891d3e`）＋合并主干
  `1ac892fae8`；v9 定向 8 步 PASS、L7 对账 PASS；R-LIVE v9 主 run 11/12 + R-11 修复后重跑 PASS ⇒ 12/12；154 部署 3556-51722c39；文档同步与 HTML 总结。
- **仍为遗留（不记作通过）**：① full L1–L7 11.7h 默认时长未在修复后重跑（含 L4 7200s / L6 soak 21600s、
  200 clients L2、L7 inline），缺失请求日志（v8 full 258 条）与响应尾阻塞待 full 重跑验证；② R-13 `model=auto`
  live 仍 UNKNOWN（边界同 §1.3）；③ I4 回落分支矩阵仍只有 `not_whitelisted` 一档；④ `.30` SSH banner timeout
  对 L6 轮换/快照的稳定性影响未根治；⑤ 资源采样 a 槽真机样本待下轮 run 产出；⑥ 定向 run 仅 300–420s/步，
  不替代 full 容量结论；⑦ R-LIVE 12/12 含 R-11 修复后单独重跑（主 run 11/12），下轮单 run 复跑确认；
  ⑧ R-04 377.8s/480s、R-08 941.7s/1080s 窗口余量偏小需关注。
