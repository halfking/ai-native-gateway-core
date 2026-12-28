# 路由记忆 / 异常转移 / 自动切回：2026-12-28 批判式审计与修复报告

- 审计对象：`autoroute` 模型级回切、`domains/streaming` 自动路由/降级记忆、`domains/credential` 配额探针恢复、R-LIVE runner (`routing_reliability.py`) 与 `scripts/mocks/llm-mock-upstream/server-v3.py`
- 审计口径：逐条对照用户原则「上游不稳定（余额用尽、临时错误、永久停止、并发限制等）时，路由记忆请求最初的模型与节点，随后自动路由到可用节点或模型（显式模型只换节点；`auto` 可换模型），原节点/模型恢复后自动切回」
- 边界：本轮**未部署 211、未执行 live 压测、未改动 211/30 环境**；仅离线代码修复 + Go/Python 离线验证 + 文档同步。凡未真机复跑的项目都单列为「未验证/遗留」，不以离线结果冒充真机通过。
- 证据分级：**事实**＝本次工具实测读数；**推断**＝基于代码路径与历史 run 证据的根因判断；**未验证**＝需下一轮部署+mock 重启+真机复跑确认。
- HTML 图表总结：`docs/audit/2026-12/2026-12-28-路由记忆与回切-批判式审计总结.html`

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
| 11 | 历史真机结论：v9 主 run 11/12 + R-11 重跑 PASS 合并 12/12；但 2026-12-25 晚单 run `20261225T203928-40631` 为 **8 PASS / 4 FAIL**（R-05/R-08/R-09/R-10），后续未再全绿 | **事实（沿用）** | 单 run 12/12 仍待下一轮真机证明 |
| 12 | `session_route_degraded:{sid}` 键只按 sessionID、未带 tenant/key 作用域（`session_pref` 同类）；依赖会话所有权校验缓解 | **遗留风险（未改）** | 理论跨租户串扰（gt_/gs_ 分支等无 claim 场景），登记为 P2 |
| 13 | 211 在役构建是否包含本轮全部修复未知；mock 池需重启才能加载 `server_error_rate` / `slow_latency_*` 新字段 | **未验证** | 下一轮必须先部署 + 重启 mock 池再跑 R-LIVE |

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

---

## 6. 未验证项与遗留风险

1. **真机未复跑（最高优先）**：本轮产品代码改动（模型级实时回切、跨请求降级、非 chat 接线、熔断 TOCTOU）仅离线单测通过；必须部署 211 后在 30 mock 池重启加载新字段，再跑单 run 全 12 场景 + full L1–L7。
2. **mock 进程需重启**：`server_error_rate` / `slow_latency_*` 是新代码字段，30 上正在运行的 server-v3.py 进程仍是旧版；不重启则 R-10 仍非确定性、R-03 slow_latency 不生效。
3. **单 run 12/12 尚未达成**：最近真机单 run 为 8 PASS / 4 FAIL（R-05 边界方差、R-08 auth 20min 冷却超窗、R-09/R-10 被跨场景 sticky 污染级联）；本轮已修 R-08 窗口与跨场景污染机制，但需真机验证。
4. **R-05 边界方差**：`fault_port_attempts_bounded` 依赖 503 碰撞次数随机性，上轮 49 > 45 记 FAIL；未放宽阈值，待真机复测观察。
5. **`session_route_degraded` / `session_pref` 键只按 sessionID**：未包含 tenant/key 作用域，理论跨租户串扰（gt_/gs_ 等无 claim 场景），登记 P2 遗留，本轮未改存储键格式以免迁移风险。
6. **`model=auto` live 仍 UNKNOWN**：runner guard 禁止（会评分非 campaign 模型/触达真实 provider），模型级能力仍靠 Go 离线测试与 mock 不可按模型注入的限制；I4 回落分支仅一档覆盖。
7. **full L1–L7 既有 FAIL 结论仍有效**：4 PASS/12 FAIL（L7 9 PASS/2 FAIL，`missing_request_log=4`），与 `request_journey_observation_outbox` 积压机制相关；本轮未改该链路，不改变结论。
8. **R-10 新断言需真机确认**：`max_ok_rate=0.0` 与 100% server_error 下是否所有请求都返回允许错误类（`gateway_5xx`/`upstream_blocked`），以及 12 端口注入时 `fault_port_errors` 至少 1 是否稳定，须下一轮实测；若出现网络抖动/连接重置类未允许错误需定性。
9. **R-12 逐端口错误断言**：要求 4 个故障端口各至少 1 次上游错误；若某端口在该窗无流量会 FAIL，属于有意收紧（未全端口注入即视为场景覆盖不足），下一轮按实测调整场景时长/轮转。
10. **未跟踪产物**：`05-reports/routing-reliability/` 历史 run 目录与 `runner/__pycache__` 不入库；本轮只提交本任务文件。

---

## 7. 下一轮 handoff 入口

见 handoff 提示词：先合并最新 main → 重启 30 mock 池（加载新版 server-v3）→ 标准脚本部署 211 → 单 run 全 12 场景（新断言口径）→ full L1–L7 → 验证模型级回切/非 chat 协议/跨请求降级需按计划单独 dev/staging 或 Go E2E 证据。关键命令与边界沿用 `01-test-cases/R-routing-reliability.md` 与 `INDEX.md`。
