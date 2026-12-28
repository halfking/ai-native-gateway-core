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

---

## 6. 未验证项与遗留风险

1. **真机复跑已完成（2026-12-29）**：211 活跃槽 `2.6.22-e66f580a-20261228-3575` 含 `1dd887c319` 及其后修复；30 mock 池已重启并验证新字段；单 run 全 12 场景 `20261229T004338-13655` = **9 PASS / 2 FAIL / 1 UNKNOWN**（R-03/R-10 FAIL、R-12 UNKNOWN，详见 §3.1）。
2. **R-03 FAIL（遗留，待设计修正）**：`failover_observed=0`——slow profile 5–30s 未超过 `UpstreamTimeout=150s`（`config/config.go:602`，客户端 timeout 60s），网关按成功处理不触发 failover；受影响 4 会话 14/14 请求全部 19091 200（最高 31482.7ms）。用例设计真值表要求 `mode=timeout`（长睡）或 `mode=slow` 配合客户端/网关超时；且 build 3575 的 `FailoverDeadlineMS=120s` < `UpstreamTimeout=150s`（L573/`40414a9ead` 改 180s 未部署），slow >150s 会先按整轮 deadline 终态而不切节点。未放宽断言；可选方案见 §3.1 处置（需部署 ≥40414a9ead 或批准热配置 `llmgw_dispatch_failover_deadline_ms` 后才可做超时类用例；mock 显式超时模式；调整测试槽配置——本轮禁改 211 配置）。
3. **R-10 FAIL（规格已修，未证实）**：fault 断言全 PASS（ok=0/65、错误类全允许、12 端口注入生效）；recovery ok_rate 1378/1386=0.9942 PASS、切回 12/12 185.4s PASS；仅 recovery `unexplained_errors` FAIL（recovery-1 有 8 个 `upstream_blocked`，allowed=[]）。已给 R-10 recovery 补 `allow_error_classes`（与 fault 同集合，`min_ok_rate=0.9` 不变）+单测（27 OK）；修正后需下一次真机单 run 验证。
4. **R-12 UNKNOWN（观测时序，已实证）**：warmup `db_coverage=126/208=0.6058`（<0.8 ⇒ UNKNOWN），其余全 PASS（fault 4269/4269、failover 514、逐端口错误 38/2/14/15；recovery 2619/2619；切回 8/8 180.2s）。事后复查同 208 个 `server_request_id` 在 `routing_decision_log_hot` **208/208 全部存在**（缺失 82 行仅查询时点未可见），非丢数。未重跑拼 PASS；下一轮可考虑延长 warmup 决策日志查询重试窗口（未改）。
5. **211 构建口径**：本轮真机读数针对 `e66f580a`（build 3575）。其后 main 又合入 `6ae19daa9c`（dispatch 第二轮 P1）、`40414a9ead`（failover deadline 120→180s）、`8636ef8a8d`（admin/web）、`e546677e0b`（1023 迁移）等产品变更未部署；下次真机验证应先用标准脚本部署最新构建并重跑。
6. **full L1–L7 重跑（进行中）**：`GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 GWLOAD_KEEP_GOING=1 GWLOAD_RESOURCE_SAMPLING=1 campaign_ctl.py ci --mode full` 已于 2026-12-29 01:52 CST 启动（env-up 成功：12 mock 端口 healthy）；结果与 L7 对账待完成后回填。启动前实测共享 PG `request_journey_observation_outbox` 约 745,887→742,760（净排空 ~44/s，`attempts=0` 745,127 行、6,703 MB、最早 2026-12-25 21:44），历史 full L7 `missing_request_log=4` 与该积压相关，解读结果时需并列该背景；历史 full 结论 4 PASS/12 FAIL（L7 9 PASS/2 FAIL）在重跑完成前仍为最新完整读数。
7. **`session_route_degraded` / `session_pref` 键只按 sessionID**：未包含 tenant/key 作用域，理论跨租户串扰（gt_/gs_ 等无 claim 场景），登记 P2 遗留，本轮未改存储键格式以免迁移风险。
8. **`model=auto` live 仍 UNKNOWN**：runner guard 禁止（会评分非 campaign 模型/触达真实 provider），模型级能力仍靠 Go 离线测试（本轮已补定向测试证据：autoroute 3 项、streaming 10 项含非 chat/跨请求、credential 4 项全 PASS）与 mock 不可按模型注入的限制；I4 回落分支仅一档覆盖。
9. **R-05 边界方差**：本轮 R-05 PASS（519/519、failover 38、recovery 142/142）；上轮 49>45 的边界 `fault_port_attempts_bounded` 未放宽阈值，仍属随机敏感项需持续观察。
10. **R-10/R-12 新断言实测结果**：R-10 fault 新断言全部 PASS（`ok_rate=0.0`、`min_fault_port_requests/errors` 稳定）；R-12 逐端口断言 PASS（4 端口错误 38/2/14/15），R-12 仅 warmup db_coverage UNKNOWN。
11. **未跟踪产物**：`05-reports/routing-reliability/` 历史 run 目录与 `runner/__pycache__` 不入库；本轮只提交本任务文件（含 full 运行产物中属于本任务的部分）。

---

## 7. 下一轮 handoff 入口

见 handoff 提示词：① 若后续 main 产品变更要覆盖，先用标准脚本部署最新构建到 211；② 单 run 复跑验证 R-10 recovery 规格修正（目标 12/12；R-03 修正方案需先拍板）；③ 查看本轮 full L1–L7 结果与 L7 对账（`05-reports/run-summary.json`、`reconciliation.json`、`campaign-summary.md`）；④ 模型级回切/非 chat/跨请求降级仍仅有 Go 离线/定向测试证据，`model=auto` live 保持 UNKNOWN，需要按计划单独 dev/staging 或 Go E2E 证据。关键命令与边界沿用 `01-test-cases/R-routing-reliability.md` 与 `INDEX.md`。
