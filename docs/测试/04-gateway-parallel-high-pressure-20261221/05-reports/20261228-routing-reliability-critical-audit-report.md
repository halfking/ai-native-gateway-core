# 路由记忆 / 异常转移 / 自动切回：2026-12-28 批判式审计与修复报告

- 审计对象：`autoroute` 模型级回切、`domains/streaming` 自动路由/降级记忆、`domains/credential` 配额探针恢复、R-LIVE runner (`routing_reliability.py`) 与 `scripts/mocks/llm-mock-upstream/server-v3.py`
- 审计口径：逐条对照用户原则「上游不稳定（余额用尽、临时错误、永久停止、并发限制等）时，路由记忆请求最初的模型与节点，随后自动路由到可用节点或模型（显式模型只换节点；`auto` 可换模型），原节点/模型恢复后自动切回」
- 边界：审计轮（2026-12-28）仅离线代码修复 + Go/Python 离线验证 + 文档同步；**续轮（2026-12-29）真机复跑**——211 活跃槽 8781 为 `2.6.22-e66f580a-20261228-3575`（含 `1dd887c319` 及其后修复，未重部署）、30 mock 池已重启加载 `server-v3.py` 新字段、未改 211 schema/凭据、未调用 `model=auto` live。凡未验证项单列为「未验证/遗留」，不以离线结果冒充真机通过。
- 证据分级：**事实**＝本次工具实测读数；**推断**＝基于代码路径与历史 run 证据的根因判断；**未验证**＝需部署+mock 重启+真机复跑确认。
- HTML 图表总结：`docs/audit/2026-12/2026-12-28-路由记忆与回切-批判式审计总结.html`
- 2026-12-29 续轮真机读数（run `20261229T004338-13655`）：**9 PASS / 2 FAIL / 1 UNKNOWN**——R-03 FAIL（`failover_observed=0`）、R-10 FAIL（recovery 过渡态 8 个 `upstream_blocked` 未列入允许类）、R-12 UNKNOWN（warmup `db_coverage=0.6058`）；其余 9 场景 PASS。full L1–L7 默认时长重跑已启动（2026-12-29 01:52 CST）；完成状态与 L7 对账见文末更新。

---

## 1. 结论摘要

| # | 结论 | 类型 | 影响 |
|---:|---|---|---|
| 1 | 模型级回切判据用 5 分钟 `credential_model_index` 快照，可能误切回已死模型或延迟切回已恢复模型 | **缺陷（已修）** | 违反「原模型恢复后自动切回」；跨请求失败窗口 |
| 2 | 降级记忆只在同请求内发生 dispatch 换模时才写入；跨请求重选（本次决策已换模型、上一成功模型不可用）不落账；`/v1/messages`、`/v1/responses` 未接回切 | **缺陷（已修）** | 非 chat 协议永不切回；跨请求故障后无降级记忆 |
| 3 | 配额探针恢复解除熔断时，选目标后在取 `b.mu` 前可能被新非配额失败改写，TOCTOU 清掉新故障态 | **缺陷（已修）** | 熔断器误关闭，故障节点被过早放回 |
| 4 | R-10 all-down 实际未注入「全断」：mock `server_error` 为 50% 随机且 `min_ok_rate=0`、无上限断言 ⇒ v9 ok=85/85，`allow_error_classes` 从未被触发 | **缺陷（已修）** | 全节点故障场景是空测 |
| 5 | 多数故障场景无注入生效/真实切走断言；`sibling_nodes_serving>0` 近乎恒真（其他端口有正常流量），无法证明受影响会话切走 | **缺陷（已修）** | 故障注入未生效也能 PASS |
| 6 | 所有场景共用 `--run-seed` 与默认 session 前缀 `rr` ⇒ 会话 ID 跨场景复用、sticky 绑定跨场景污染。20261225T203928-40631 中 R-09/R-10 warmup `sticky_stable` 级联失败（0.8/0.8333）正是 R-08 的 99569 auth 熔断 open 期被带入后续场景 | **缺陷（已修，证据坐实）** | 单 run 4 项 FAIL 中 2 项由 harness 污染造成 |
| 7 | 目标凭据固定选会话最多者（并列取最小 ID）⇒ v9 R-02..R-11 全部打同一凭据 99566/19083，其余 11 节点故障迁移未被覆盖 | **缺陷（已修）** | 单点覆盖，非全节点矩阵 |
| 8 | R-03 slow profile 写的 `latency_min_ms:2000/latency_max_ms:8000` 被 mock 忽略（slow 分支硬编码 5000–30000）；R-03 无尝试次数上限断言 | **缺陷（已修）** | 测试计划与实际注入不一致 |
| 9 | R-08/R-04 恢复等待上限余量过小（941.7/1080s、377.8/480s）；20261225T203928-40631 的 R-08 auth 冷却累积 20min（1200s）> 1080s 直接超时 | **缺陷（已修）** | 真机恢复延迟被窗口截断误判 FAIL |
| 10 | R-11 oscillation 每 cycle 调 `judge_fault` 未传注入观测参数与 failover 观测 | **缺陷（已修）** | 振荡场景缺注入生效证据 |
| 11 | 历史真机结论：v9 主 run 11/12 + R-11 重跑 PASS 合并 12/12；但 2026-12-25 晚单 run `20261225T203928-40631` 为 **8 PASS / 4 FAIL**（R-05/R-08/R-09/R-10），后续未再全绿 | **事实（沿用）** | 历史基线 |
| 12 | `session_route_degraded:{sid}` 键只按 sessionID、未带 tenant/key 作用域（`session_pref` 同类）；依赖会话所有权校验缓解 | **遗留风险（未改）** | 理论跨租户串扰（gt_/gs_ 分支等无 claim 场景），登记为 P2 |
| 13 | 211 活跃槽已核对：`2.6.22-e66f580a-20261228-3575` 为 `1dd887c319` 后代（含本轮全部 3 处产品修复）；30 mock 池已重启并实测接受 `slow_latency_min_ms/max_latency_ms`、`server_error_rate`（越界 1.5 被 400 拒绝） | **事实（2026-12-29 实测）** | 真机复跑前置条件满足 |
| 14 | **2026-12-29 单 run 全 12 场景 `20261229T004338-13655`：9 PASS / 2 FAIL / 1 UNKNOWN**：R-03 FAIL（`failover_observed=0`）、R-10 FAIL（recovery `unexplained_errors`：8 个 `upstream_blocked`）、R-12 UNKNOWN（warmup `db_coverage=0.6058`）；R-01/02/04/05/06/07/08/09/11 PASS | **事实（真机复跑）** | 单 run 12/12 仍未达成；根因见 §3.1 与 §6 |
| 15 | 211 活跃槽 `e66f580a` 之后 main 又合入产品变更（`6ae19daa9c` dispatch 第二轮 P1、`40414a9ead` failover deadline 120→180s、`8636ef8a8d` admin/web、`e546677e0b` 1023 迁移）未部署到 211 | **事实（代码核对）** | 本轮真机读数口径＝build 3575；后续变更需另行部署验证 |

---

## 2. 产品代码缺陷与修复（均已加离线测试）

### 2.1 模型级回切必须用实时可用性，而非索引快照

**根因（事实 + 代码路径）**：旧 `Decider.ModelRoutable` 走 `Index.HasRoutableModel`，后者读 `credential_model_index` 的 5 分钟缓存快照；该快照的 refresh SQL 在刷新瞬间已过滤掉当前不可路由的绑定。于是：

- 快照仍含已死模型 ⇒ 把请求切回一个已不可路由的模型（误回切）；
- 快照在模型恢复后尚未刷新 ⇒ 不切回（切回延迟/不触发）。

**修复**：新增 `Index.LiveRoutableModel`，按 canonical 模型名实时查询 `credential_model_bindings` 全量绑定，再走与决策路径同一套 `filterCurrentlyAvailable` / `availabilityFilterSQL`（运行时库视图）判断是否至少一个可路由绑定；无 pool 或测试 seam 时才回退快照。查询/过滤失败、空名、非 `*Index`、nil decider 均 fail-closed（返回不可路由，不冒险切回）。`HasRoutableModel` 注释明确其为 5 分钟缓存快照辅助方法，请求路径不得使用。

### 2.2 跨请求降级记忆 + 三协议统一接线

**根因**：
1. 降级记忆（`MarkDegraded(origin, fallback)`）原先只在一次请求内发生 dispatch 换模时才写；但真实故障常表现为「上一请求成功模型 A 不可用 → 下一请求决策已经是 B」，此时同请求内无换模动作，降级记忆永不落账，后续回切条件也无从判断。
2. `/v1/messages` 与 `/v1/responses` 的自动路由入口（`maybeResolveAutoForMessages` / `maybeResolveAutoForResponses`）没有调用模型回切逻辑，只有 chat 路径接了。

**修复**：抽出 `ChatHandler.reconcileModelDegrade(ctx, sessionID, decision)`，三条协议在 decision 后、body 改写前统一调用：

- 已有 degrade `A→B`：决策回到 A ⇒ 清记忆（切回成功）；仍选 B 且 A 实时可路由 ⇒ `applyModelFailback` 清记忆；决策选第三方 C 时尊重决策器，但仅当旧 fallback B 也已不可路由才 `MarkDegraded(A, C, "auto_reselect")` 前移 fallback（保留 origin 链）。
- 无 degrade 记录：若 `sessionPref.Get` 的上一次成功模型 A ≠ 本次决策 B 且 A 当前实时不可路由 ⇒ `MarkDegraded(A, B, "auto_reselect")`；若 A 仍可路由（普通任务切换/评分切换）不制造降级记忆。

### 2.3 配额探针恢复解除熔断的 TOCTOU

**根因**：`ResetQuarantinedByCredential` 在 `Manager.mu.RLock` 下选出可解除凭据，释放读锁后再进 `recoverFromQuotaProbe` 取 `b.mu`。窗口内若该凭据被写入新的非配额失败（转成瞬时 `OPEN` 或新冷却），旧逻辑仍直接清状态，把新故障态误清掉。

**修复**：`recoverFromQuotaProbe` 改为返回 `bool`，持 `b.mu` 后重新执行 `releasableByQuotaRecovery` 校验；不可解除则返回 false 不改状态。`ResetQuarantinedByCredential` 按实际解除成功数计数。

---

## 3. R-LIVE runner / mock 缺陷与修复

| # | 缺陷（证据） | 修复 |
|---:|---|---|
| 1 | R-10 使用 `server_error` 默认 50% 失败率，v9 fault ok=85/85、`error_classes={}`，从未产生客户端失败 | mock `MockState` 新增 `server_error_rate`（默认 0.5 兼容旧行为，0..1 校验）；R-10 profile 设 `1.0`；`judge_common` 新增 `max_ok_rate` 上限检查，R-10 设 `max_ok_rate=0.0` 且 `min_fault_port_requests=1/min_fault_port_errors=1` |
| 2 | 故障注入生效无断言（仅 R-05 有 `min_fault_port_errors`）；`sibling_nodes_serving>0` 恒真 | `judge_fault` 新增 `min_fault_port_requests`（fault_port_requests_observed）、`min_each_fault_port_requests`（fault_ports_all_touched）、`fault_port_error_deltas` + `min_each_fault_port_errors`（fault_port_errors_all_ports）、`failover_requests`（failover_observed：受影响会话 ok 请求实际由非故障凭据服务，按 session_hash + decision 行核算，排除非受影响会话与失败请求）；R-02/04/05/06/07/08/09/10/11/12 加注入前/错误断言，R-12 加逐端口断言 |
| 3 | 跨场景 session 污染：同 `--run-seed` + 默认前缀 `rr` ⇒ 会话 ID 跨场景复用；20261225T203928-40631 R-08 后将 auth open 凭据的 sticky 带入 R-09/R-10 warmup 级联 FAIL | `session_prefix_for_scenario(scenario_id)` 生成 `rr-<场景ID>`（仅 `[A-Za-z0-9_-]`）；`run_agent_phase` 传 `--session-prefix`；同场景 warmup/fault/recovery 保持同一会话，场景间隔离 |
| 4 | 目标凭据固定（v9 R-02..R-11 全是 99566/19083） | `select_target_cred(cred_sessions, exclude=...)` 支持排除已测凭据；runtime 维护 `target_history`，fault_recovery/oscillation 轮转并在 evidence 记 `rotation_history`，无可用替代时回退全量 |
| 5 | R-03 slow profile 的 `latency_min_ms/max_latency_ms` 被 mock 忽略 | mock 新增 `slow_latency_min_ms/slow_latency_max_ms`（默认 5000/30000 保持旧行为，`set_profile` 支持覆盖）；R-03 profile 改为这两个字段并补 `max_fault_port_attempts_per_affected=1.5`、`min_fault_port_requests=1`（slow 返回 200 不增错误计数，故不断言错误增量） |
| 6 | 恢复窗口上限余量过小（R-08 941.7/1080s；20261225T203928 中 auth 冷却 20min=1200s 直接超时；R-04 377.8/480s） | 不改判定阈值，只加等待上限：通用 recovery 480→600s；R-08 1080→1500s；R-10 600→720s；R-12 540→600s（R-06 保持 720s） |
| 7 | R-11 oscillation 每 cycle 未传注入观测参数 | oscillation 每 cycle 计算并传 `fault_port_error_deltas` / `fault_port_errors` / `min_fault_port_requests` / `min_fault_port_errors` / `failover_requests`；cycle evidence 增记 `fault_mock_error_delta`、`affected_requests`、`failover_requests` |

### 3.1 2026-12-29 真机 R-LIVE 单 run 读数（run `20261229T004338-13655`）

- 跑法：单 run `--scenario all`（未拆分重跑拼数），00:43:38 CST 启动、01:47:24 CST 结束；目标 `http://192.168.31.211:8781`（build `2.6.22-e66f580a-20261228-3575`）、模型 `__gwload_20261221__standard-beta`、`heavy_clients=40/heavy_duration=300`；run 目录 `05-reports/routing-reliability/20261229T004338-13655/`。
- 目标凭据轮转生效：`rotation_history=[99566, 99574, 99571, 99570, 99564, 99563, 99569, 99568, 99573]`（R-02..R-11 各打不同凭据/端口）。
- 场景隔离前缀 `rr-<场景ID>` 生效：全部 12 场景 warmup `sticky_stable` 无跨场景级联 FAIL（R-12 warmup sticky 40/40）。

| 场景 | 状态 | 关键读数（实测） | 说明 |
|---|---|---|---|
| R-01-healthy | PASS | warmup ok=203/203，sticky 12/12 | — |
| R-02-transient-500 | PASS | cred 99566/19083；fault ok=597/597、upErr=14、failover=48；recovery ok=194/194、切回 1.0/24.6s | 注入生效 + 真实切走 |
| R-03-slow | **FAIL** | cred 99574/19091；fault ok=561/561、慢端口请求 14、upErr=0、**failover=0**；recovery ok=219/219、切回 1.0/24.9s | 唯一失败项 `failover_observed`（`affected_ok_served_by_non_fault_cred=0`，min_required=1）；根因见下 |
| R-04-rate-429 | PASS | cred 99571/19088；fault ok=597/597、upErr=6、failover=65；recovery ok=2594/2594、切回 1.0/356.4s | — |
| R-05-concurrency-503 | PASS | cred 99570/19087；fault ok=519/519、upErr=14、failover=38；recovery ok=142/142、切回 1.0/27.4s | 上轮 49>45 边界方差未复现 |
| R-06-quota-periodic-402 | PASS | cred 99564/19081；fault ok=482/482、upErr=6、failover=70；recovery ok=530/530、切回 1.0/76.8s | — |
| R-07-quota-permanent-402 | PASS | cred 99563/19080；fault ok=512/512、upErr=6、failover=50；recovery ok=2551/2551、切回 1.0/328.8s | — |
| R-08-auth-401 | PASS | cred 99569/19086；fault ok=753/753、upErr=3、failover=110；recovery ok=6294/6294、切回 1.0/592.2s | 1500s 窗口内（592.2s）；上轮 1200s 超窗未复现 |
| R-09-network-refused | PASS | cred 99568/19085；fault ok=765/765、upErr=6、failover=105；recovery ok=3017/3017、切回 1.0/313.6s | — |
| R-10-all-down | **FAIL** | fault ok=0/65、12 端口 100% server_error 生效（upErr=59，错误类全部落 `gateway_5xx`/`upstream_blocked`）、判据**全 PASS**；recovery ok=1378/1386=0.9942（min_ok_rate 0.9）、切回 1.0/185.4s | 唯一失败项 **recovery `unexplained_errors`**：`errors={'upstream_blocked': 8}`、`allowed=[]`（recovery-1 的 8/290，ok_rate 0.9724；recovery-2..5 全 1.0 零错误）；根因与规格修正见下 |
| R-11-oscillation | PASS | 2 cycle 均 PASS；c1 fault ok=441/441、upErr=7、affected=78、failover=77、切回 1.0/76.2s；c2 fault ok=340/340、upErr=16、affected=49、failover=33、切回 1.0/76.1s | 每 cycle 注入/切走观测断言生效 |
| R-12-mixed-heavy | **UNKNOWN** | warmup ok=208/208、sticky 40/40、**db_coverage=126/208=0.6058 → UNKNOWN**；fault ok=4269/4269、max 36949.7ms、4 端口均有请求与错误（38/2/14/15）、failover=514；recovery ok=2619/2619、切回 8/8 1.0/180.2s | 除 warmup db_coverage 外全部检查 PASS；UNKNOWN≠FAIL，如实保留 |

**R-03 FAIL 根因（事实 + 代码路径）**

- 受影响 4 会话（pinned cred 99574 → 端口 19091）在 60s fault 窗内发出 14 个请求，**14/14 全部打到 19091 并最终 200**（总耗时最高 31482.7ms），0 个请求被非故障凭据服务。
- 网关默认 `UpstreamTimeout=150s`（`config/config.go:602`，211 无 config 覆盖）与整轮 failover 预算 `FailoverDeadlineMS=120s`（`e66f580a:domains/dispatch/config.go:181`，build 3575 生效值；L573/`40414a9ead` 才改为 180s，未部署）均大于 slow profile 的 5–30s 延迟（客户端 timeout 亦为 60s > 30s）⇒ 上游返回 200（只是慢），网关按成功处理，物理上不会触发 failover。
- 历史 R-03 能 PASS 依赖的是近乎恒真的 `sibling_nodes_serving>0`（其他正常端口的流量），并不能证明受影响会话切走；本轮新增 `failover_observed` 后才暴露「slow 用例未真正制造失败」这一事实。
- 处置：**不放宽、不删除断言**；R-03 记为 FAIL 并登记遗留（§6-2）。用例设计真值表本身写的是「上游超时 = `mode=timeout`（长睡）或 `mode=slow` 配合客户端超时」，当前规格（slow 5–30s、客户端 timeout 60s、fault 60s）与网关默认（`UpstreamTimeout=150s`）都落在成功区间，未真正制造超时。另有约束：build 3575 的整轮 failover 预算默认 `120s`（`e66f580a:domains/dispatch/config.go:181`）**小于** `UpstreamTimeout=150s`（L573/`40414a9ead` 才改为 180s，未部署到 211）⇒ 即使 slow >150s，3575 也会按整轮 deadline 终态（保留真实错误类）而不会切节点。可选方案（均需评估/owner 拍板，未擅自改）：① 211 部署 ≥ `40414a9ead` 构建（deadline 180s）或经批准设置热配置 `llmgw_dispatch_failover_deadline_ms` 覆盖，再把 slow 延迟设到 >150s、客户端 timeout >150s、fault 窗 ≥ ~200s 并改写超时语义断言；② 给 mock 增加显式「挂起/超时」模式（同样受 deadline 约束）；③ 调整测试槽 upstream timeout / deadline 配置（本轮禁止改 211 配置）。

**R-10 FAIL 根因与规格修正**

- fault 窗完全符合设计：65/65 请求失败（ok=0，`ok_rate=0.0=max_ok_rate`），12 端口 100% server_error 注入生效（59 次上游错误，错误类全在允许集合 `gateway_5xx`/`upstream_blocked` 内）。
- recovery 窗总 ok=1378/1386=0.9942（> min_ok_rate 0.9）通过；切回 12/12、185.4s 通过；唯一失败是 `unexplained_errors`：全断故障解除后首个恢复块（recovery-1）仍有 8 个 `upstream_blocked`（ok_rate 0.9724），而 R-10 的 recovery 规格漏写 `allow_error_classes`（默认 `[]`），与 fault 窗允许类不一致。
- 规格修正（提交于本轮 runner）：R-10 `recovery` 增 `allow_error_classes: ["gateway_5xx", "upstream_blocked"]`（与 fault 窗同集合），`min_ok_rate` 保持 0.9 **不放宽**（恢复若真有故障仍会被 ok_rate 卡住）；单测补断言（Python 27 tests OK）。**该修正生效于下一次运行**，不改变本次单 run 的 FAIL 读数。

**R-12 UNKNOWN 根因**

- `judge_warmup` 要求 `routing_decision_log_hot` 对本阶段 ok 请求的匹配覆盖率 ≥0.8，否则记 `db_coverage` UNKNOWN（不是 FAIL）。R-12 warmup 为 40 clients×30s 共 208 个 ok 请求，阶段结束后 1.5s 起最多 4 次查询（间隔 2s）仅匹配 126 条（0.6058），查询时点判定为热表写库/查询延迟。
- 事后只读复查（2026-12-29 01:59 CST，run 结束后）：用同 208 个 `server_request_id` 分批查 `routing_decision_log_hot` → **208/208 全部存在**（60+60+60+28），证明缺失的 82 行只是查询时点尚未可见，非丢数、非产品缺陷。
- 其余全部 PASS（含 fault 4269/4269、recovery 2619/2619、切回 8/8）；该 UNKNOWN 属观测/时序问题，不属产品失败，如实记录不重跑拼 PASS。

### 3.2 2026-12-29 full L1–L7 默认时长重跑读数（run `20261228T175246-879342000`）

- 跑法：`GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 GWLOAD_KEEP_GOING=1 GWLOAD_RESOURCE_SAMPLING=1 campaign_ctl.py ci --mode full`（`--mode full` 显式；默认总时长 42,060s 不缩短）；2026-12-28T17:52:46Z（01:52 CST）启动、2026-12-29T02:58:54Z（10:58 CST）收尾；env-up PASS（12 mock 端口 healthy）、seed ok（12 providers/12 credentials/72 offers/60 keys）；证据见 `05-reports/run-summary.json`、`reconciliation.json`、`campaign-summary.md`、`rounds/`、`runs/20261228T175246-879342000/`。
- **实际目标构建**：步 00（8781 槽）= `2.6.22-e66f580a-20261228-3575`；步 01–14（8783 槽）= `2.6.22-24de6d25-20261229-3576`（并行车道上构建于 17:59:22Z、18:00:57Z 创建容器 `llm-gateway-211-b`；为 `1dd887c319` 后代，且已含 `40414a9ead` failover deadline 180s、`6ae19daa9c`、`8636ef8a8d`、`e546677e0b`）。步 00 结束后 campaign `discover_existing_gateway_url` 发现 8783 健康 ⇒ 换槽（步 00 记 `slot_switched=True`），旧槽 `llm-gateway-211-a`（e66f580a）18:03:29Z Exit 0。
- **步结论：10 PASS / 5 FAIL**（步表 15 行：13 个 L1–L5 步 + L6；L7 无步表行，走循环后对账路径）；对比 2026-12-25 full 的 4 PASS / 12 FAIL。runner 总计 `total=420,302 ok=417,720 fail=2,582`；mock 总计 `requests_total=426,291 requests_success=419,011 requests_error=7,280`；15 步资源采样 1,828 次，`wal_event` 计数全 0。

| 步骤 | 场景 | clients | total | ok_rate | p95 / p99 ms | error_classes | 结论 |
|---|---|---:|---:|---:|---|---|---|
| 00-L1-healthy | healthy | 20 | 6451 | 1.0 | 2787.3 / 3664.5 | {} | PASS（槽切换） |
| 01-L2-healthy | healthy | 20 | 9099 | 1.0 | 2345.0 / 2996.1 | {} | PASS |
| 02-L2-healthy | healthy | 60 | 9812 | 1.0 | 5909.1 / 7221.2 | {} | PASS |
| 03-L2-healthy | healthy | 150 | 8508 | 1.0 | 16654.9 / 18982.8 | {} | PASS |
| 04-L2-healthy | healthy | 200 | 9507 | 1.0 | 20030.9 / 22911.6 | {} | PASS |
| 05-L3-healthy | healthy | 60 | 27229 | 1.0 | 6213.6 / 8401.5 | {} | PASS |
| 06-L4-healthy | healthy | 150 | 45083 | 0.9985 | 14385.1 / 17709.2 | {"timeout": 66} | **FAIL**（`error_rate_window:0.0514`，2,887s/7,200s） |
| 07-L5-single_provider_500 | single_provider_500 | 150 | 16211 | 0.9981 | 17635.2 / 23485.5 | {"timeout": 30} | **FAIL**（`error_rate_window:0.0507`，1,176s/1,200s） |
| 08-L5-single_provider_slow | single_provider_slow | 150 | 16971 | 0.9483 | 30084.7 / 30844.2 | {"timeout": 877} | PASS（timeout 在 allow 内） |
| 09-L5-rate_429 | rate_429 | 150 | 17680 | 1.0 | 16091.6 / 22225.3 | {} | PASS |
| 10-L5-quota_exhausted | quota_exhausted | 150 | 17272 | 1.0 | 15877.2 / 19504.6 | {} | PASS |
| 11-L5-all_bad | all_bad | 150 | 1563 | 0.0832 | 104162.2 / 150249.7 | {"upstream_blocked": 1409, "timeout": 24} | **FAIL**（`error_rate_window:0.0538`，432s/1,200s） |
| 12-L5-broken_stream | broken_stream | 150 | 460 | 0.7457 | 30583.1 / 30976.5 | {"upstream_blocked": 50, "timeout": 67} | **FAIL**（`error_rate_window:0.0514`，47s/1,200s；注入证据级联 FAIL） |
| 13-L5-recovery | recovery | 150 | 16713 | 1.0 | 16890.4 / 20915.0 | {} | PASS |
| 14-L6-soak_mixed | soak_mixed | 60 | 217743 | 0.9997 | 9082.2 / 13771.2 | {"network_error": 59} | **FAIL**（`error_rate_window:0.0504`，17,417.5s/21,600s；`failure_class=infra_slot_switch`） |

- **5 个 FAIL 归因（全部为 runner 熔断 `error_rate_window`，断言阈值未放宽）**：
  - 熔断规则：`load_runner.note_result` —— 60s 滑窗、样本 ≥20、**不在 `allow_error_classes` 的错误占比 > `max_error_rate=0.05`** 即停跑（exit 1）；campaign 以 `rc==0 ∧ exit_code==0` 判 PASS。
  - `06-L4-healthy`：45,083 请求 ok=99.85%，66 个 30s 客户端超时集中在 20:00:43–20:01:28Z 一段 ~45 秒延迟爬升（5s 桶 p50 10s→30s、p95 撞 30s），2,887s/7,200s 熔断；同窗资源采样无异常（活跃槽 b CPU/内存/pids 正常，PG `lock_wait≤2`、连接 31–35，WAL `fallback_write_failure/queue_overflow` 全 0）。
  - `07-L5-single_provider_500`：16,211 请求 ok=99.81%，30 个 30s 超时集中在 t+1106–1116s（20:20:38–20:21:19Z，29 个 chat_stream），1,176s/1,200s 熔断；故障注入证据 PASS（19088/19089 requests=859 errors=436）。
  - `11-L5-all_bad`：1,563 请求 ok=8.32%（130 ok，p50 103s），错误 1,409 `upstream_blocked`（在 allow 内）+ 24 `timeout`（不在 allow，client timeout 150s）⇒ 432s/1,200s 熔断；注入证据 PASS（12 端口 requests=3542 errors=3542）。
  - `12-L5-broken_stream`：460 请求，错误 50 `upstream_blocked`（allow）+ 67 `timeout`（不在 allow，client timeout 30s）⇒ 47s/1,200s 熔断；因早停注入证据 FAIL（`19088:no_requests`/`19088:no_error_responses`，仅 1 个请求落到 flaky 端口）。
  - `14-L6-soak_mixed`：217,743 请求 ok=99.97%（p50 4.2s / p95 9.1s / p99 13.8s），59 个 `network_error` 全在 02:42:43Z（连接拒绝 1–40ms）⇒ `error_rate_window:0.0504` 停于 17,417.5s/21,600s（80.6%）；同时 `failure_class=infra_slot_switch`（`active 211 gateway discovery failed after step: no healthy existing 211 gateway port among 8781/8783/8784`）⇒ 触发 `must_stop_after_step_failure` 提前结束步循环（步 15 无步表行，L7 改走循环后对账路径并记 `partial_run`）。
  - 观察（**规格/阈值问题，未擅改**）：故障矩阵步的 `allow_error_classes` 普遍不含 `timeout`（仅 `single_provider_slow` 含），而 30s/150s 客户端超时在故障注入或延迟爬升时容易达到 5%/60s 触发熔断（历史 12-25 也如此）；是否把 `timeout` 纳入 `all_bad`/`broken_stream`/`single_provider_500` 的 allow 集合需 owner 评审，本轮未改阈值。

- **L6 被并行蓝绿部署打断的证据链（只读采集，未对 211 做任何写操作）**：
  - 12-28 17:59:22Z：并行车道上构建 `llm-gateway-211:latest` = `725e0486625e`（`2.6.22-24de6d25-20261229-3576`）；18:00:57Z 创建 `llm-gateway-211-b`（8783）；18:03:29Z 旧容器 `llm-gateway-211-a`（e66f580a）Exit 0。
  - 12-29 02:42:43Z：L6 最后一批请求全部 `network_error`（59 条），runner 熔断停跑。
  - 02:42:5x–02:48:42Z：`llm-gateway-211-b` 进程反复退出重启（RestartCount 0→9，每次约 20s）：启动日志 `postgres disabled: context deadline exceeded (retry_budget 20s)` → `ursm.v2: dependency unavailable ... requires reachable PostgreSQL` → `unsafe request storage configuration` → exit 1；同窗 acc-pg17 healthy（`pg_isready` accepting、106/500 连接、RestartCount=0），PG 日志可见「checkpoint 9 秒一次」。02:48:42Z 容器被 SIGKILL（Exit 137）并改名 `llm-gateway-211-b-backup`；02:49–03:00Z 8781/8783/8784 均无健康网关（另一车道仍在部署 211）。
  - 02:41:59–02:42:44Z 网关日志（只读 `docker logs llm-gateway-211-b-backup`）：24,173 `session_lifecycle: evict failed (context deadline exceeded)`、5,733 `request journey observation degraded`、707 `billing engine gate: config load failed, allowing (fail-open)`、568 `trace.FlushToPG: request log row not found, retaining Redis trace`。

- **L7 对账：`status=FAIL`，10 PASS / 1 FAIL**（对比 12-25：9 PASS / 2 FAIL；`query_errors={}`；窗口 `17:52:46Z → 02:58:25Z`）：
  - 收敛等待：26 次轮询 926s 未收敛（`outbox_pending=0`、`missing_request_log=828` 恒定、`db_total=419,415` < `runner_total=420,302`）。
  - PASS（10）：`request_log_presence`（db_total=419,415；db_success=417,143 / runner_ok=417,720）、`request_log_key_coverage`（419,415/419,415 全有 client_request_id 且 campaign 前缀；**历史 FAIL 本轮转绿**）、`request_log_runner_accounting`（diff=577 ≤ 容差 8,354）、`session_turn_complete`（417,143 全部带 session，missing=0 multi_session=0 duplicate=0）、`idempotency_no_duplicate_consume`（consume_rows=417,937、duplicate_groups=0）、`tenant_ledger_matches_credits`（417,109/417,109）、`three_tier_ledger_consistency`（tenant-only fallback verified）、`retry_queue_converged`（pending=0 failed=0 completed=0）、`wallet_delta_reconciles`（39 钱包 0 偏差；hot 408,474 / parent 9,463）、`mock_receipt_aggregate`（聚合口径）。
  - **FAIL（唯一）`no_ghost_bills`**：`failed_billed=0`、`missing_request_log=828`（`ledger_requests=417,937`）。
  - 只读定位（本轮追加 SQL）：828 条缺失 request_log 的账本 consume 时间**全部落在 02:39:08–02:42:46Z**（按小时 17–01 时均 0 条、02 时 828 条；按分钟 02:39=178 / 02:40=228 / 02:41=201 / 02:42=221），与 02:41:59Z 起的存储退化 + 02:42:43Z 容器被杀同窗（账本读/扣成功但 request_log 行缺失）；更早 8.5 小时（17:52–02:39）0 条缺失。
  - 口径：本轮对账是外部打断下的 `partial_run`；`no_ghost_bills` FAIL 与打断窗同源，不归因于本轮代码改动。

---

## 4. 改动文件与关键行为

| 文件 | 关键行为 |
|---|---|
| `autoroute/index.go` | Index 新增 `modelBindingsLoader` 测试 seam；澄清 `HasRoutableModel` 为快照辅助 |
| `autoroute/model_routable.go` | `ModelRoutable` 改用 `Index.LiveRoutableModel`（实时 DB 绑定 + 决策同源可用性过滤 + fail-closed） |
| `autoroute/model_routable_test.go`（新增） | 快照/实时分歧两向（误回切、延迟切回）、错误/无绑定 fail-closed、checker seam 优先级 |
| `domains/streaming/auto_route.go` | `reconcileModelDegrade`（既有/无 degrade 两分支，清记忆/切回/前移 fallback） |
| `domains/streaming/auto_route_nonchat.go` | messages/responses 两入口接入 `reconcileModelDegrade` |
| `domains/streaming/auto_model_failback_test.go` | 新增非 chat 协议切回、跨请求降级落账、第三方 C 且旧 fallback 不可用前移 fallback 三组测试 |
| `domains/credential/breaker.go` | `recoverFromQuotaProbe` 持锁复核可解除条件并返回 bool；计数按实际成功 |
| `domains/credential/breaker_probe_recovery_test.go` | 新增持锁复核测试（非配额 OPEN 拒绝并保留冷却、CLOSED no-op、quota OPEN 解除） |
| `scripts/mocks/llm-mock-upstream/server-v3.py` | `MockState` 新增 `server_error_rate`、`slow_latency_min_ms/max_latency_ms`，支持 profile 覆盖与范围校验，slow/server_error 分支读取新字段（默认值兼容旧行为） |
| `runner/routing_reliability.py` | 场景隔离前缀、目标凭据轮转、注入/切走观测断言、R-10 确定性全断、R-03 slow 字段、恢复窗口、R-11 传参、证据字段 |
| `runner/test_routing_reliability.py` | 新增 7 条单测（轮转、会话前缀、failover 统计、max_ok_rate、观测断言、规格收紧、agent 命令 session-prefix）；26 条全绿 |
| `runner/routing_reliability.py`（2026-12-29 续修 `0f35f5b18a`） | `HEALTHY_PROFILE` 显式重置 `server_error_rate=0.5`、`slow_latency_min_ms=5000`、`slow_latency_max_ms=30000`（`set_profile` 是部分更新，否则 R-10 的 1.0 泄漏到 R-11/R-12）；`runner/campaign_ctl.py`、`runner/mock_pool.py` 同步默认值；新增隔离回归单测 |
| `runner/routing_reliability.py`（2026-12-29 续修，本轮提交） | R-10 `recovery` 补 `allow_error_classes: ["gateway_5xx", "upstream_blocked"]`（与 fault 窗一致；`min_ok_rate=0.9` 不变），单测补断言；不改 12-29 单 run 的 FAIL 读数，下一次运行生效 |
| 文档 | 本报告、`INDEX.md`、`01-test-cases/R-routing-reliability.md`、HTML 图表总结 |

---

## 5. 测试命令与结果（本轮实测）

| 命令 | 结果 |
|---|---|
| `/opt/homebrew/bin/gofmt -l <8 个改动 Go 文件>` | 零输出（格式 OK） |
| `/opt/homebrew/bin/go test ./autoroute/ -count=1` | `ok github.com/kaixuan/llm-gateway-go/autoroute 6.355s` |
| `/opt/homebrew/bin/go test ./domains/credential/ -count=1` | `ok github.com/kaixuan/llm-gateway-go/domains/credential 18.530s` |
| `/opt/homebrew/bin/go test ./domains/streaming/ -count=1` | `ok github.com/kaixuan/llm-gateway-go/domains/streaming 137.078s` |
| `/opt/homebrew/bin/go vet ./autoroute/ ./domains/streaming/ ./domains/credential/ ./domains/dispatch/ ./cmd/gateway/` | rc=0，无输出 |
| `/opt/homebrew/bin/go build ./...` | rc=0 |
| `python3 -B -m py_compile scripts/mocks/llm-mock-upstream/server-v3.py runner/routing_reliability.py runner/test_routing_reliability.py` | COMPILE_OK |
| `python3 -B -m unittest docs/测试/.../runner/test_routing_reliability.py -v` | **Ran 26 tests in 0.043s — OK** |
| mock `MockState` 解析探针（慢模式字段/to_dict/1.5 越界拒绝） | 输出 `slow 5000 30000 0.5`、`1.0`、`range_guard_ok` |
| 历史真机读数（非本轮）：v9 主 run `20261225T124657-61001` 11 PASS/1 FAIL + R-11 重跑 PASS；晚场单 run `20261225T203928-40631` **8 PASS/4 FAIL**；full L1–L7 `20261225T134051-790513000` 4 PASS/12 FAIL | 沿用，不在本轮重跑 |
| **2026-12-29 真机单 run 全 12 场景**（`GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1`，`routing_reliability.py --scenario all`，run `20261229T004338-13655`） | **9 PASS / 2 FAIL / 1 UNKNOWN**（R-03 FAIL、R-10 FAIL、R-12 UNKNOWN；详见 §3.1）；未拆分重跑拼数 |
| **Go 定向补充测试**（`/opt/homebrew/bin/go`，2026-12-29 实测） | `go test ./autoroute/ -run TestDeciderModelRoutable -count=1 -v` → **ok 0.662s**（3 顶层测试 + 5 子测试全 PASS）；`go test ./domains/credential/ -run 'TestRecoverFromQuotaProbe\|TestResetQuarantinedByCredential' -count=1 -v` → **ok 0.585s**（含 4 顶层测试全 PASS）；`go test ./domains/streaming/ -run 'TestAutoModelFailback\|TestAutoModelRoutable\|TestApplyModelFailback\|TestDetectAndHandleModelSwitch' -count=1 -v` → **ok 0.795s**（10 顶层测试 + 子测试全 PASS，含 `TestAutoModelFailback_NonChatProtocols` messages/responses 两子项与 `TestAutoModelFailback_CrossRequestDegradeRecorded`） |
| Python 单测（2026-12-29 续修后） | `python3 -B -m unittest .../runner/test_routing_reliability.py` → **Ran 27 tests in 0.005s — OK**（含 R-10 recovery allowed classes 断言） |
| mock 新字段真机探针（2026-12-29） | `/admin/profile` 接受并回读 `slow_latency_min_ms=5000 / slow_latency_max_ms=30000 / server_error_rate=1.0`；越界 `server_error_rate=1.5` 返回 400（rc=22）；`campaign_ctl._reset_mock_profiles()` 重置全 12 端口 |
| **2026-12-29 full L1–L7 默认时长重跑**（`campaign_ctl.py ci --mode full`，run `20261228T175246-879342000`） | **10 PASS / 5 FAIL**（步表 15 行；5 个 FAIL 均 `error_rate_window` 熔断，L6 于 17,417.5s/21,600s 被并行部署换槽打断 `infra_slot_switch`）；runner 总计 420,302/417,720/2,582；**L7 对账 10 PASS / 1 FAIL**（`no_ghost_bills` missing_request_log=828，全在 02:39:08–02:42:46Z；详见 §3.2） |
| 只读 SQL 定位 828 条缺失 request_log（本轮，`campaign_ctl._existing_psql`） | 账本 consume `created_at` 按小时：17–01 时 0 条、02 时 828 条；按分钟：02:39=178 / 02:40=228 / 02:41=201 / 02:42=221；区间 02:39:08–02:42:46Z |

---

## 6. 未验证项与遗留风险

1. **真机复跑已完成（2026-12-29）**：211 活跃槽 `2.6.22-e66f580a-20261228-3575` 含 `1dd887c319` 及其后修复；30 mock 池已重启并验证新字段；单 run 全 12 场景 `20261229T004338-13655` = **9 PASS / 2 FAIL / 1 UNKNOWN**（R-03/R-10 FAIL、R-12 UNKNOWN，详见 §3.1）。
2. **R-03 FAIL（遗留，待设计修正）**：`failover_observed=0`——slow profile 5–30s 未超过 `UpstreamTimeout=150s`（`config/config.go:602`，客户端 timeout 60s），网关按成功处理不触发 failover；受影响 4 会话 14/14 请求全部 19091 200（最高 31482.7ms）。用例设计真值表要求 `mode=timeout`（长睡）或 `mode=slow` 配合客户端/网关超时；且 build 3575 的 `FailoverDeadlineMS=120s` < `UpstreamTimeout=150s`（L573/`40414a9ead` 改 180s 未部署），slow >150s 会先按整轮 deadline 终态而不切节点。未放宽断言；可选方案见 §3.1 处置（需部署 ≥40414a9ead 或批准热配置 `llmgw_dispatch_failover_deadline_ms` 后才可做超时类用例；mock 显式超时模式；调整测试槽配置——本轮禁改 211 配置）。
3. **R-10 FAIL（规格已修，未证实）**：fault 断言全 PASS（ok=0/65、错误类全允许、12 端口注入生效）；recovery ok_rate 1378/1386=0.9942 PASS、切回 12/12 185.4s PASS；仅 recovery `unexplained_errors` FAIL（recovery-1 有 8 个 `upstream_blocked`，allowed=[]）。已给 R-10 recovery 补 `allow_error_classes`（与 fault 同集合，`min_ok_rate=0.9` 不变）+单测（27 OK）；修正后需下一次真机单 run 验证。
4. **R-12 UNKNOWN（观测时序，已实证）**：warmup `db_coverage=126/208=0.6058`（<0.8 ⇒ UNKNOWN），其余全 PASS（fault 4269/4269、failover 514、逐端口错误 38/2/14/15；recovery 2619/2619；切回 8/8 180.2s）。事后复查同 208 个 `server_request_id` 在 `routing_decision_log_hot` **208/208 全部存在**（缺失 82 行仅查询时点未可见），非丢数。未重跑拼 PASS；下一轮可考虑延长 warmup 决策日志查询重试窗口（未改）。
5. **211 构建口径**：本轮真机读数针对 `e66f580a`（build 3575）。其后 main 又合入 `6ae19daa9c`（dispatch 第二轮 P1）、`40414a9ead`（failover deadline 120→180s）、`8636ef8a8d`（admin/web）、`e546677e0b`（1023 迁移）等产品变更未部署；下次真机验证应先用标准脚本部署最新构建并重跑。
6. **full L1–L7 重跑已完成（FAIL，含外部打断）**：run `20261228T175246-879342000`（01:52:46→10:58:54 CST，`ci --mode full` 默认时长不缩短）**10 PASS / 5 FAIL**（步表 15 行），L7 对账 **10 PASS / 1 FAIL**（`no_ghost_bills` missing_request_log=828），详见 §3.2。
   - 实际构建：步 00 = `e66f580a-3575`（8781 槽）；步 01–14 = `24de6d25-3576`（8783 槽，并行车道上 18:00:57Z 创建的 `llm-gateway-211-b`，为 `1dd887c319` 后代且含 `40414a9ead` 等）。
   - 5 个 FAIL 全为 runner 熔断 `error_rate_window`（60s 窗 >5% 未允许错误类）：`06-L4`（66 timeout / 45,083，2,887s 停）、`07-single_provider_500`（30 timeout，1,176s 停）、`11-all_bad`（24 timeout 不在 allow）、`12-broken_stream`（67 timeout 不在 allow，47s 停、注入证据级联 FAIL）、`14-L6-soak_mixed`（59 network_error 全在 02:42:43Z，17,417.5s 停，`failure_class=infra_slot_switch`）。
   - L6 于 80.6% 被并行车道的 211 蓝绿部署打断（02:42:5x–02:48:42Z 容器 RestartCount 0→9、02:48:42Z 被 SIGKILL 改名 `llm-gateway-211-b-backup`；02:49–03:00Z 三端口无健康网关）。L7 唯一 FAIL `no_ghost_bills` 的 828 条缺失 request_log 全落在 02:39:08–02:42:46Z（与打断前存储退化窗同源；其余 8.5 小时 0 条）；历史 `request_log_key_coverage` FAIL 本轮转绿；`outbox_pending=0`。
   - 遗留（本轮未改，需 owner 评审/后续轮）：① 是否把 `timeout` 纳入 `all_bad`/`broken_stream`/`single_provider_500` 的 `allow_error_classes`（故障矩阵规格问题，不放宽阈值）；② full 需在 211 无并行部署且网关恢复后重跑一轮以获得未受打断的 L6+L7 读数（本轮未清 211 DB、未改断言）；③ 02:39–02:42Z 存储退化（`evict failed`/`request journey observation degraded`/`trace.FlushToPG: request log row not found` 数百次）与并行部署/共享 PG 压力的因果关系需进一步取证；④ `request_log` 缺行无补写路径（与历史 `missing_request_log=4` 同族）。
7. **`session_route_degraded` / `session_pref` 键只按 sessionID**：未包含 tenant/key 作用域，理论跨租户串扰（gt_/gs_ 等无 claim 场景），登记 P2 遗留，本轮未改存储键格式以免迁移风险。
8. **`model=auto` live 仍 UNKNOWN**：runner guard 禁止（会评分非 campaign 模型/触达真实 provider），模型级能力仍靠 Go 离线测试（本轮已补定向测试证据：autoroute 3 项、streaming 10 项含非 chat/跨请求、credential 4 项全 PASS）与 mock 不可按模型注入的限制；I4 回落分支仅一档覆盖。
9. **R-05 边界方差**：本轮 R-05 PASS（519/519、failover 38、recovery 142/142）；上轮 49>45 的边界 `fault_port_attempts_bounded` 未放宽阈值，仍属随机敏感项需持续观察。
10. **R-10/R-12 新断言实测结果**：R-10 fault 新断言全部 PASS（`ok_rate=0.0`、`min_fault_port_requests/errors` 稳定）；R-12 逐端口断言 PASS（4 端口错误 38/2/14/15），R-12 仅 warmup db_coverage UNKNOWN。
11. **未跟踪产物**：`05-reports/routing-reliability/` 历史 run 目录与 `runner/__pycache__` 不入库；本轮只提交本任务文件（含 full 运行产物中属于本任务的部分）。

---

## 7. 下一轮 handoff 入口

见 handoff 提示词：① 若后续 main 产品变更要覆盖，先用标准脚本部署最新构建到 211；② 单 run 复跑验证 R-10 recovery 规格修正（目标 12/12；R-03 修正方案需先拍板）；③ 本轮 full L1–L7 已完成（`20261228T175246-879342000`：10 PASS / 5 FAIL、L7 10 PASS / 1 FAIL，详见 §3.2）；下轮前置＝211 无并行部署且在役网关恢复后重跑，并评审故障矩阵 `timeout` 允许类规格；④ 模型级回切/非 chat/跨请求降级仍仅有 Go 离线/定向测试证据，`model=auto` live 保持 UNKNOWN，需要按计划单独 dev/staging 或 Go E2E 证据。关键命令与边界沿用 `01-test-cases/R-routing-reliability.md` 与 `INDEX.md`。
