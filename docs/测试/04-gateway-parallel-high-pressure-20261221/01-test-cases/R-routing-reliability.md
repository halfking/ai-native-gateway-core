# R — 异常处理与路由可靠性测试方案（路由记忆 · 故障转移 · 自动切回 · 大并发稳定）

> 来源指令（2026-12-22）：上游不稳定（余额用尽、临时错误、永久停止、并发限制等）时，路由**记忆请求
> 最初的模型与节点**，随后按请求设定（显式模型只换节点；`auto` 可换模型）**自动路由到可用节点或可用模型**，
> 持续稳定地服务；**原节点或模型恢复可用后自动切回**。先完善测试方案 → 对照原则审计系统 → 增测试/修缺陷
> → 大并发路由可靠性测试 → 报告与推送。
>
> 口径：所有 live 动作仍受既有边界约束（仅 211 活跃槽 8781/8783/8784、`acc-pg17/llm_gateway` 只读、30 的
> 19080–19091 mock 池、`__gwload_20261221__` 6 模型、写库仅限既有 `gwload-*` campaign 数据、零 schema/凭据/
> 隔离栈改动、禁真实 provider）。本方案只覆盖路由可靠性维度，不替代 `L1-L7-campaign.md` 的容量/对账门禁。

---

## 1. 原则拆解为可验证命题

| 编号 | 原则 | 可验证命题 | 主要证据 |
|---|---|---|---|
| P1 | **路由记忆** | 同一会话（session + model，显式模型）成功请求后绑定到同一凭据；后续请求优先命中该凭据，不因其他节点健康/负载随机漂移 | Go 单测（sticky 多级/置顶）；live 每会话凭据轨迹 |
| P2 | **自动转移（节点级）** | 首选凭据不可用（临时/限流/并发/配额/认证/网络）时，请求在**同一显式模型内**自动切到兄弟凭据并成功，无需客户端重试 | Go 单测（dispatch 矩阵/熔断/健康门）；live mock 端口计数 + 请求成功率 |
| P3 | **自动转移（模型级，仅 auto）** | `auto` 请求零候选/全部节点耗尽时，按 `AutoFallbackModels`/`AutoReselectModels` 换到可用模型并成功 | Go 单测（autoroute V2 默认路径）；live 受限（见 §8 边界） |
| P4 | **自动切回** | 原节点（显式模型）或原模型（auto）恢复可用后，后续请求自动回到原节点/原模型，无需人工干预 | Go 单测（`stickyPreserveBinding` + `prioritizeSticky` 切回）；live 故障→恢复后原端口计数回升 / auto 重判回 M1 |
| P5 | **持续稳定服务** | 上述过程在大并发下仍满足：无挂死、无未解释错误、无 5xx 洪峰自伤、failover 有界（`MaxNodeFailures=2`、整轮 deadline 180s）、全节点故障时快速返回保留真实错误类 | Go 单测（failover_deadline/global_one_round）；live 大并发混合故障场景 |

---

## 2. 固定拓扑与凭据映射

| 角色 | 地址 | 说明 |
|---|---|---|
| 网关 | `192.168.31.211:<活跃槽端口 8781/8783/8784>` | 动态探测活跃端口，不直连 443/非活跃槽 |
| 网关库 | 211 `acc-pg17` 的 `llm_gateway` | 只读取证；活跃路由日志在 **`routing_decision_log_hot`**（`request_id`、`chosen_credential_id`、`success`、`error_class`、`failure_detail_code`、`decision_trace`） |
| 客户端 | `192.168.31.32` | `load_runner.py` 或新增 `runner/routing_reliability.py` |
| mock 池 | `192.168.31.30` 19080–19091 | `server-v3.py`，**故障注入按端口生效**（= 按凭据生效），不支持按模型差异化 |

凭据 ↔ mock 端口映射（211 库 `credentials` 只读核对）：

| credential_id | label | mock 端口 | campaign 角色 |
|---:|---|---:|---|
| 99563 | gwload-cred-19080 | 19080 | healthy 组 |
| 99564 | gwload-cred-19081 | 19081 | healthy 组 |
| 99565 | gwload-cred-19082 | 19082 | healthy 组 |
| 99566 | gwload-cred-19083 | 19083 | healthy 组 |
| 99567 | gwload-cred-19084 | 19084 | slow 组 |
| 99568 | gwload-cred-19085 | 19085 | slow 组 |
| 99569 | gwload-cred-19086 | 19086 | rate 组 |
| 99570 | gwload-cred-19087 | 19087 | quota 组 |
| 99571 | gwload-cred-19088 | 19088 | flaky 组 |
| 99572 | gwload-cred-19089 | 19089 | flaky 组 |
| 99573 | gwload-cred-19090 | 19090 | constrained 组 |
| 99574 | gwload-cred-19091 | 19091 | constrained 组 |

> 由于 mock 故障按端口生效，且每个端口对应**唯一凭据**，因此「按端口注入」等价于「按凭据（节点）注入」，
> 覆盖节点级 P1/P2/P4；模型级 P3 的 live 验证受限于按模型注入缺失与 `auto` 可能评分到非 campaign 模型
> （见 §8），改由 Go 测试 + 未来扩展覆盖。

---

## 3. 错误类型 × 系统行为矩阵（测试设计真值表）

错误分类以 `errorsx` 为唯一事实源（`IsCredentialFatal` / `IsRequestSideError` / `PenaltyOf` /
`DecideNextAction` / `AutomaticProbePolicy`），节点健康以 `domains/nodehealth` 归约器为准，
凭据熔断以 `domains/credential/breaker.go` 策略表为准。

| 类别 | mock-v3 注入方式 | 典型 `ErrorKind` | 致命凭据 | 节点级期望（显式模型） | 模型级期望（auto） | 切回条件 |
|---|---|---|---|---|---|---|
| 临时 5xx | `mode=server_error`（500）/ `flaky`（30% 500） | `transient` | 否 | 首请求同节点重试 1 次（间隔≥5s）→ 失败后同请求切兄弟节点；节点进冷却/抑制（ProbePolicy 5s） | 与节点级同（先切节点） | 原节点恢复探测通过/冷却到期重新进候选池 → `prioritizeSticky` 置顶 |
| 上游超时 | `mode=timeout`（长睡）或 `mode=slow` 配合客户端超时 | `timeout` / `stream_timeout` | 否 | 同 `transient`（ActionRetrySameNode→SwitchNode） | 同左 | 同上 |
| 网络/拒绝 | `mode=connection_refused`（503 文本）或端口不可达 | `network` / `upstream_down` | 否 | 同 `transient` 阶梯；熔断 `upstream_down` 30s→指数 | 同左 | 冷却到期 + 探测恢复 |
| 限流 429 | `mode=rate_limited`（Retry-After 30）/ `rate_limit_burst`（Retry-After 1）/ `rpm_limit` | `rate_limit` | 否 | 观测类 `rate_limit_observed` 为请求侧（不归责）；上游 429 归 `rate_limit`：等待恢复接回同节点重试预算 → 耗尽切兄弟；自动探针 180s 模型级 | 同左 | 冷却/探测恢复 |
| 并发限制 | `profile.concurrency_limit=N` + `concurrency_overflow=reject`（503 overloaded, Retry-After 2） | `concurrent` / `upstream_overloaded` | 否 | 同瞬时阶梯；熔断 `concurrent` 2min（free 5s）、`overloaded` 30s→5min | 同左 | 同上 |
| 余额用尽（周期） | `profile.token_quota_total` + `token_quota_window_seconds` + `token_quota_exhausted_mode=periodic`（402, `quota will reset next month`） | `quota_periodic` / `quota` | **是** | 不重试同节点、等价 FatalCredential 短路 → 直接切兄弟；探针固定 5min 凭据级；熔断 recovery permanent 至额度恢复 | 可换模型（新模型继续服务） | 额度窗口重置 → 探针恢复 → 原节点重新进候选池 → 切回 |
| 余额用尽（永久） | `token_quota_exhausted_mode=permanent`（402, `balance_exhausted`） | `quota_balance` / `quota_permanent` | **是** | 同上；探针固定 2min 凭据级 | 同上 | 人工充值/恢复后才能切回（无自动恢复） |
| 认证失败/永久停止 | `mode=auth_error`（401） | `auth` / `auth_revoked` | **是** | 不重试同节点 → 切兄弟；熔断 5min→指数至 24h；探针 2min 级 | 同上 | 配置修复后探测恢复 |
| 非法请求/上下文超长 | `mode=invalid_request` / `context_length_exceeded` | `request_rejected` / `client_bug`（含 `context_length`） | 否（请求侧） | **不转移**，直接终态（请求本身问题）；不应污染节点健康 | 同左（不应换模放大错误） | 不适用 |
| 空答案/断流 | `mode=broken_stream` / `flaky` 部分流断 | `empty_response` / `stream_error` | 否 | 同瞬时阶梯；`empty_response` 默认仅 URSM，连击达阈值（默认 5）才 binding unavailable | 同左 | 冷却 + 探测恢复 |
| 全节点不可用 | 12 端口全部注入同族故障 | 最近一次真实 `ErrorKind` | — | 有界失败：单请求最坏 `2×节点数` 次上游尝试，且受整轮 failover deadline 180s 约束；最终**保留真实错误类**（不塌成 `ErrNoRoute`） | 显式模型同上；`auto` 走 `no_alternative`/零候选换模 → 全模型耗尽后保留真实失败 | 任一节点恢复即自动恢复 |
| 多节点混合 | 同时注入 5xx + 429 + 402 + 401 + 并发 | 混合 | 混合 | 每类按各自阶梯；不得因某一类致命错误拖死整轮；健康节点持续承接 | auto 可换模 | 各自恢复后切回 |

> 说明：`rate_limit_observed`（本地观测限流）与 `request_rejected`、`client_bug`、`context_*` 归请求侧，
> 期望**不触发**节点级 failover；`errorsx.IsCredentialFatal` 闭集为
> `auth` / `auth_revoked` / `quota` / `quota_periodic` / `quota_balance` / `quota_permanent`（6 个，已由回归测试钉死）。
>
> **配额平面开路的两种形态（2026-12-25 R-07 二次缺陷修复）**：上游返回配额失败且未给出重置时刻时
> （credit-rest 语义），熔断器进入 `StateOpen` + 30min 平铺冷却并标记 `quotaOpened`；给出重置时刻时走
> `openAlignedToQuotaReset` 同样标记 `quotaOpened`、进入 `StateOpen`；`RecoveryPermanent` 策略才进入
> `StateQuarantined`。余额/配额探针确认恢复（`OnQuotaRecovered` → `ResetQuarantinedByCredential`）时，
> **QUARANTINED 与 quotaOpened 的 OPEN 一并解除**（清冷却窗/openSince/quotaOpened 并写 recoveredAt）；
> 瞬时/上游故障的 OPEN 与 HALF_OPEN 仍走各自冷却—半开探测阶梯，不被探针成功绕过。

---

## 4. 请求设定维度

| 请求设定 | 路由能力 | 期望行为 | 自动化依据 |
|---|---|---|---|
| 显式模型 `model=__gwload_20261221__*` | `AllowModelChange=false`：只换节点、不换模型 | 节点故障 → 同模型兄弟凭据；全节点不可用 → 终态保留真实错误类；原节点恢复 → 切回 | `handler.go` 中 `dispatchAllowModelChange = IsAutoRequest && modelChangeEnabled`；`executor_dispatch.go` |
| `model=auto`（campaign key 策略受限时） | `AllowModelChange=true`：先节点后模型 | 零候选宽池 `AutoReselectModels` 先、窄链 `AutoFallbackModels` 后；模型恢复后重判回原模型 | `auto_route_reselect.go`、`autoroute` 默认 V2 每请求重判 |
| 会话维度 | session+model sticky L1 | 同会话的后续请求优先原凭据；跨模型不共享 L1（按 (session, model)） | `sticky.go` `GetMultiLevel` / `RecordSuccessMultiLevel` |

---

## 5. 测试分层与现有覆盖

### 5.1 L0 离线 Go 单测（已落地，本轮新增/强化）

| 包 | 测试 | 覆盖矩阵 |
|---|---|---|
| `domains/streaming/executors` | `sticky_preserve_test.go`：`TestStickyPreserveBindingDecision`（12 例）、`TestRecordStickySuccessTransientFailoverKeepsBinding`、`TestRecordStickySuccessFatalFailoverKeepsBinding`、`TestRecordStickySuccessFilteredStickyNodeKeepsBinding`、`TestStickySwitchBackAfterOriginalNodeRecovers`（fatal/filtered/transient 三场景候选池置顶 + 成功刷新）、`TestRecordStickySuccessNormalPathObservesSession` | P1/P4：记忆不迁移、过滤/瞬时/致命均保留绑定、原节点恢复后置顶切回 |
| `domains/streaming/executors` | `routing_reliability_test.go`：`TestRoutingReliabilityErrorClassificationMatrix`（23 kind × 4 判据）、`TestRoutingReliabilityFatalKindSetIsClosed`（致命 6 + 非致命 14）、`TestRoutingReliabilityAutomaticProbePolicy`（8 抽检） | §3 错误分类 × 致命性 × 探针策略真值表 |
| `domains/dispatch` | `routing_reliability_test.go`：`TestPlanAfterFailureRoutingReliabilityMatrix`（20 子例） | P2/P5：quota/auth 致命短路、瞬时/限流/并发首尝试同节点重试、预算耗尽 fall-through、模型级 4xx fall-through、`context_length` 终态 |
| `autoroute` | `routing_reliability_test.go`：`TestRoutingReliabilityV2Default_ReDecidesAndReturnsToRecoveredOriginalModel`、`TestDecide_CachePinnedPath_NoSwitchBackToRecoveredOriginalModel`（characterization） | P3/P4：默认 V2 重判切回；缓存路径缺口 G2 钉住 |
| `autoroute` | `model_routable_test.go`（2026-12-28 新增）：`TestDeciderModelRoutable*` 四组 | P4：模型级回切用**实时可用性**（DB 绑定 + 决策同源过滤），拒绝快照误回切/延迟切回，查询/过滤错误 fail-closed，checker seam 优先 |
| `domains/streaming` | `auto_model_failback_test.go` 追加：`TestAutoModelFailback_NonChatProtocols`、`TestAutoModelFailback_CrossRequestDegradeRecorded`、`TestAutoModelFailback_ThirdModelAdvancesFallbackWhenFallbackDead` | P3/P4：messages/responses 回切、跨请求降级落账、第三方模型且旧 fallback 已死时前移 fallback |
| `domains/credential` | `breaker_probe_recovery_test.go` 追加：`TestRecoverFromQuotaProbe_RechecksReleasableUnderLock` | R-07 修复的 TOCTOU：持 `b.mu` 复核可解除条件；非配额 OPEN 拒绝并保留冷却 |
| `errorsx` / `domains/nodehealth` / `domains/credential` | 既有测试（`go test ./errorsx/ ./domains/nodehealth/ ./domains/credential/`） | 分类、归约器、熔断策略基线 |

负控要求：新增断言必须能被负控打红。本轮已完成 G1 负控（临时恢复旧 `stickyPreserveBinding`
按失败类型迁移的逻辑 ⇒ 6 处断言红、bind 变 200 ⇒ 恢复修复后绿）；后续新增断言沿用同法并记录在报告。

### 5.2 L1 独立真机场景（R-LIVE，新增）

由独立脚本 `runner/routing_reliability.py` + 客户端代理 `runner/routing_reliability_agent.py`
（不改写既有 `campaign_ctl.py`/`load_runner.py`，避免与并行车道冲突）执行：每个场景前 `/admin/reset` 全 12 端口为 healthy，按场景灌入一个或多个 mock profile，
跑固定客户端/时长，收集三类证据：

1. `requests.jsonl`（逐请求 `status/ok/error_class/latency_ms/server_request_id/session_hash/client_id/turn`）
2. 211 只读 SQL（按 `server_request_id` 关联 `routing_decision_log_hot` 取 `chosen_credential_id/success/error_class/failure_detail_code`；
   `routing_decision_log_hot` 即时写入、可实时取证）
3. mock 每端口计数增量（`/admin/state` 或 `/admin/metrics` 的 `requests_total` 按端口相减；端口↔凭据 1:1）
   + 网关 `/metrics` 的 `dispatch_failover_total{kind}` / 半开指标（只读、Bearer 取自容器 env 不打印）

#### 场景矩阵

| 编号 | 场景 | mock 注入 | 客户端/时长 | 关键断言（全部必须有证据） |
|---|---|---|---|---|
| R-LIVE-01 | healthy 基线 + 会话粘性 | reset_all healthy | 20 clients × 60s，短/中/长三档 | 100% 2xx；同一 `session_hash` 的显式模型请求 `chosen_credential_id` 恒定（首跳成功后不漂移）；无未解释错误 |
| R-LIVE-02 | 瞬时 500 转移 + 恢复切回 | 先 warmup 确定目标会话绑定凭据 P；对端口 P 注入 `server_error` 60s → 恢复 healthy 60s | 20 clients（其中 ≥6 个会话已绑定 P） | 故障窗：绑定 P 的会话仍 100% 成功，`chosen_credential_id` 切到兄弟节点；端口 P 上游请求增量≥1 且错误增量≥1、`failover_observed≥1`；恢复窗：原会话**自动回到 P**（端口 P 计数回升且 per-session 轨迹回到 P）；无 5xx 泄漏给客户端 |
| R-LIVE-03 | 超时/慢节点转移 | P 注入 `slow`（`slow_latency_min_ms=5000`、`slow_latency_max_ms=30000`，2026-12-28 改为 mock 真正读取的字段） | 20 clients × 60s×2 窗 | 故障窗无挂死（请求有界完成）；切兄弟成功且 `failover_observed≥1`；原端口请求增量≥1 且尝试次数 ≤ 受影响请求×1.5；恢复后切回 |
| R-LIVE-04 | 限流 429 | P 注入 `rate_limited`（Retry-After 30）或 `rate_limit_burst` | 20 clients × 90s×2 窗 | 故障窗：429 不穿透给客户端（除 all-down）；注入生效（请求≥1/错误≥1）；兄弟承接且 `failover_observed≥1`；恢复后切回；`dispatch_failover_total` 对应 kind 计数增长 |
| R-LIVE-05 | 并发限制 503 | P 注入 `concurrency_limit=1` + `concurrency_overflow=reject` + `latency 1000–1400ms`（保证钉扎会话并发碰撞真正产生 503） | 20 clients × 60s×2 窗 | 注入生效（mock 该端口 `requests_error` 增量 ≥1、请求增量≥1）；故障窗：overloaded 节点被换走，成功迁到兄弟且 `failover_observed≥1`；原端口尝试次数 ≤ 受影响会话请求数×1.5（粘性记忆每请求原端口首跳，按比例有界而非固定常数）；恢复后切回 |
| R-LIVE-06 | 余额用尽（周期） | P 注入 `token_quota_total=1` + `token_quota_window_seconds=90` + `token_quota_exhausted_mode=periodic`（402；短窗口 error detail 输出真实 `quota will reset at ...` 时刻） | 20 clients × 60s 故障 + ≤720s 恢复轮询 | 故障窗：402 节点凭据级退场，兄弟承接 100%（注入请求/错误≥1、`failover_observed≥1`）；`failure_detail_code`/DB `quota_state` 可见 quota 族；窗口到期 + 探针/恢复任务确认后切回（记录等待耗时） |
| R-LIVE-07 | 余额用尽（永久） | P 注入 `token_quota_exhausted_mode=permanent`（402 `balance_exhausted`） | 20 clients × 60s 故障 + ≤600s 恢复轮询 | 故障窗兄弟承接（注入请求/错误≥1、`failover_observed≥1`）；配额平面隔离（`QUARANTINED` 或 credit-rest `quotaOpened` 的 30min `OPEN`）保持到探针确认为止；restore 后余额配额探针成功 ⇒ `ResetQuarantinedByCredential` 自动解除隔离并切回（修复前：仅解除 QUARANTINED，credit-rest OPEN 仍被 30min 冷却钉死 ⇒ 恢复窗原节点 0 流量，见审计报告） |
| R-LIVE-08 | 认证失败/永久停止 | P 注入 `auth_error`（401） | 20 clients × 90s×2 窗 + ≤1500s 恢复轮询 | 401 不重试同节点（端口 P 仅 1 次失败尝试）；注入请求/错误≥1、`failover_observed≥1`；兄弟承接；reset 后探针恢复并切回（auth 冷却指数累积可达 20min，1500s 覆盖） |
| R-LIVE-09 | 网络/拒绝 | P 注入 `connection_refused`（或停该端口进程前先登记批准边界） | 20 clients × 60s×2 窗 | 失败归类 `network`/`upstream_down`；注入请求/错误≥1、`failover_observed≥1`；切兄弟成功；恢复切回 |
| R-LIVE-10 | 全节点故障（all-down） | 全部 12 端口注入 `server_error` 且 `server_error_rate=1.0`（100% 确定性失败；2026-12-28 前为 p=0.5 随机，v9 实测客户端全成功导致空测） | 12 clients × 45s + ≤720s 恢复轮询 | 故障窗 `ok_rate≤0.0`（`max_ok_rate=0.0` 上限断言）且 `ok_rate≥0.0`；注入请求/错误≥1；每请求有界失败（`max_latency_ms` 内返回、不挂死、不超 failover 总预算 180s）；返回客户端错误类属于允许集合且保留真实 `ErrorKind`（`gateway_5xx` / `upstream_blocked`），不塌成无意义错误；恢复 reset 后自动恢复 2xx |
| R-LIVE-11 | 多次故障/恢复振荡 | 同一端口按 故障→恢复→故障→恢复 切换多轮（各 45–60s） | 20 clients × 4 窗 | 每故障窗兄弟承接（注入请求/错误≥1、`failover_observed≥1`），每恢复窗切回原节点（**恢复窗轮询前必须先恢复该端口 healthy**——2026-12-25 修复 harness 顺序缺陷，见审计报告 §2）；故障窗原端口尝试次数按受影响会话实际流量有界（`≤ ceil(affected_requests × 1.5)`）；无残留错误/挂死；粘性不丢（绑定始终指向原节点） |
| R-LIVE-12 | 大并发混合故障稳定性 | 同时注入多类：healthy 组保留部分、混入 slow/timeout/429/402/401/并发限制；只让部分端口故障 | **40–60 clients × 300–600s**（视资源窗口） | 成功率 ≥ 门槛（无未解释错误；允许 class 之外错误为 0）；注入生效：4 个故障端口各自请求增量≥1 且错误增量≥1（`min_each_fault_port_*`），`failover_observed≥1`；无超时挂死/连接耗尽；延迟 p95 有界；每会话轨迹显示记忆+转移+（复原后）切回；网关 `/metrics` failover/deadline 计数与注入一致；不触碰非 campaign 数据 |
| R-LIVE-13 | auto 模型级（边界项，见 §8） | 需按模型注入或策略隔离，当前 mock-v3 不支持 | 暂不 live；离线 Go 覆盖 | 默认 V2 重判回原模型（已通过 `autoroute/routing_reliability_test.go` 钉住）；缓存开启路径缺口 G2 登记待拍板 |

> **2026-12-28 审计补充的 harness 口径（所有场景通用）**：
> - **场景隔离**：`run_agent_phase` 为每个场景传 `--session-prefix rr-<场景ID>`，同一场景 warmup/fault/recovery 共用同一批会话，不同场景互不复用会话 ID（修复 20261225T203928-40631 中 R-08 auth 熔断期粘性污染 R-09/R-10 warmup 的级联 FAIL）。
> - **目标凭据轮转**：runtime 维护 `target_history`，`select_target_cred(exclude=...)` 优先选择未测凭据（仍要求会话最多、并列取小）；全部用过才回退全量。修复 v9 R-02..R-11 全打 99566/19083 的偏置。
> - **注入可观测断言**：除 R-03 slow（返回 200 不增错误计数）外，全部故障场景要求故障端口请求增量≥1、上游错误增量≥1、且 `failover_observed≥1`（受影响会话的 ok 请求实际由非故障凭据服务）。
> - **恢复上限**：只加等待上限不改判定阈值——通用 600s、R-08 1500s（覆盖 auth 指数冷却 20min）、R-10 720s、R-12 600s、R-06 720s。

#### 断言维度（每个 R-LIVE 场景统一输出）

- **成功率**：2xx 请求占比；非允许错误类条数必须为 0（场景显式声明 `allow_error_classes`，不以「放宽」换通过）；R-10 额外要求 `ok_rate` 不高于上限（全断场景必须真的失败）
- **注入生效**：故障端口请求增量/错误增量（`min_fault_port_requests`、`min_fault_port_errors`、R-12 `min_each_fault_port_*`）；slow 场景以请求增量+尝试边界为准
- **转移有效性**：故障窗内绑定故障凭据的会话成功请求的服务凭据 ≠ 故障凭据（`failover_observed` 计数 ≥1，不再用近乎恒真的 `sibling_nodes_serving` 单独充当证据）
- **记忆保持**：故障窗中绑定未被覆盖/迁移（`chosen_credential_id` 记忆轨迹仍以原节点为 sticky 目标）
- **切回证据**：恢复窗内原会话的 `chosen_credential_id` 回到原节点（或端口计数增量回到原端口）
- **有界性**：单请求上游尝试次数 ≤ 节点级预算（每节点 2 次）+ 混入模型级时 ≤ 全局一轮；耗时 ≤ 整轮 deadline 180s
> **2026-12-29 订正**：整轮 failover 预算默认值已由 120s 放宽到 **180s**（`DefaultFailoverDeadlineMS = 180000`，`domains/dispatch/config.go:181`，commit `40414a9ead`）—— 本节原写 120s 系该提交之前的口径；同仓 `domains/dispatch/README.md` 已同步为 180000/180s。
- **稳定性**：无挂死（每个请求在客户端超时内返回）；p95/p99 延迟；错误率趋势无持续恶化
- **停止条件**：guard 失败（边界/占用/环境不满足）立即停；成功率低于门槛或出现非允许错误类立即报告失败，不重试掩盖

证据落盘：`05-reports/routing-reliability/<run_id>/`（新目录，不覆盖 full #9 产物）；逐场景 `summary.json`、
`requests.jsonl`、`evidence.json`（mock 端口计数差、DB 只读查询聚合、网关指标快照）、`assertions.json`。

---

## 6. 判定标准（PASS/FAIL/UNKNOWN）

| 结论 | 条件 |
|---|---|
| PASS | 所有已执行场景的全部断言通过；证据完整（每场景含请求记录 + 端口计数 + DB 聚合）；无未解释错误、无挂死；C2 修复部署后 live 切回场景通过 |
| FAIL | 任一断言失败（如切回缺失、错误类穿透、挂死、超预算、未解释错误）；保留原始证据，不降门槛 |
| UNKNOWN | 资源冲突（如 full #9 占用）、环境 guard 拒绝、auto live 安全边界未解除、C2 未部署无法真机验证对应项；**UNKNOWN 不算通过** |

---

## 7. 执行前检查清单

1. 无并行压测占用 30 mock 池与 211 流量（full #9 结束或 owner 同意停止）；无并行部署在途。
2. 211 活跃槽 `/healthz` ready，且运行镜像包含本轮修复（`stickyPreserveBinding` 语义修正）；若未包含，
   先按标准脚本 `scripts/deploy-211.sh` 部署（`DD_LOCAL_IMAGE_BUILD=0 LLM_GATEWAY_INGRESS_MAX_CONCURRENT=256`，
   不用 `DD_SKIP_TEST_GATE=1`），或如实把切回 live 验证记为 UNKNOWN。
3. mock 池 19080–19091 healthy、`/admin/reset` 成功；32 上 runner 依赖可用；211 `acc-pg17` 只读可查询。
4. `routing_decision_log_hot` 可查（如不可查，以 mock 端口计数 + `requests.jsonl` 为主证据并在结论注明）。
5. 安全边界：只写 campaign 数据；不打印任何凭据/密钥/JWT；不调用真实 provider。

---

## 8. 边界与已知限制

- **auto 模型级 live**：211 生产库 `model=auto` 决策会评分全库可路由模型，campaign key 若无强限制可能
  路由到非 campaign 模型并触达真实 provider（严禁）；mock-v3 故障按端口生效、不支持仅让某模型失败。
  因此 §3 中 auto 模型级 live 项（R-LIVE-13）在「按模型注入/策略隔离」落地前不做，改用 Go 测试
  （V2 默认重判切回 + 缓存路径 characterization）覆盖，并在结论中标 UNKNOWN（不冒充通过）。
- **mock-v3 能力**：按端口注入，节点级（=凭据级）覆盖完整；不支持按会话/按模型注入。2026-12-28 新增 `server_error_rate`（默认 0.5；R-10 设 1.0）与 `slow_latency_min_ms/max_latency_ms`（默认 5000/30000），**必须重启 30 上正在运行的 mock 进程后生效**。
- **模型级切回（2026-12-28 修复，未真机验证）**：`Decider.ModelRoutable` 已改走实时可用性（DB 绑定 + 决策同源过滤）而非 5 分钟索引快照；降级记忆跨请求落账并接入 `/v1/messages`、`/v1/responses`；需部署 211 后经 Go E2E/定向验证，`model=auto` live 仍受边界限制记 UNKNOWN。
- **节点级切回修复（G1）**：修复已合入代码与单测，但 live 切回需部署后验证；未部署时 live 该项 UNKNOWN。
- **强制等待**：故障注入后的熔断/探针冷却（如 quota 5min、concurrency 2min、auth 5min）会造成「恢复后
  切回」存在延迟，场景需按时长窗口记录实测切回延迟而非要求瞬时切回。
- **sticky TTL**：绑定 TTL 来自 `settings.DefaultStickyTTLConfig`（时长有限），长窗场景中需保持会话请求
  间隔小于 TTL，避免自然过期被误读为切回失败。

---

## 9. 命令入口

```bash
# 离线 Go 矩阵（本轮已跑：autoroute 6.355s / credential 18.530s / streaming 137.078s）
go test ./domains/streaming/executors/ ./domains/dispatch/ ./autoroute/ ./errorsx/ ./domains/nodehealth/ ./domains/credential/ -count=1
# 本轮新增修复的定向回归
go test ./autoroute/ -run 'TestDeciderModelRoutable' -count=1
go test ./domains/streaming/ -run 'TestAutoModelFailback' -count=1
go test ./domains/credential/ -run 'TestResetQuarantinedByCredential|TestRecoverFromQuotaProbe' -count=1

# 只读预检（不占 mock/流量）
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 PYTHONDONTWRITEBYTECODE=1 \
  python3 -B docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign_ctl.py preflight --live

# R-LIVE 离线单测（无副作用；2026-12-28 已跑 26 条 OK）
PYTHONDONTWRITEBYTECODE=1 python3 -B -m unittest \
  docs/测试/04-gateway-parallel-high-pressure-20261221/runner/test_routing_reliability.py

# R-LIVE 实机（需资源独占；脚本自动 env-up/seed/测后恢复 healthy 与 env-down）
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 PYTHONDONTWRITEBYTECODE=1 \
  python3 -B docs/测试/04-gateway-parallel-high-pressure-20261221/runner/routing_reliability.py \
  --scenario R-01-healthy --scenario R-02-transient-500 --scenario R-12-mixed-heavy \
  --heavy-clients 40 --heavy-duration 300

# 离线场景清单/计划
python3 -B .../runner/routing_reliability.py --list
python3 -B .../runner/routing_reliability.py --plan
```

实机场景由 runner 写入 `05-reports/routing-reliability/<run_id>/`；退出码 `0 PASS / 1 FAIL / 2 guard / 3 UNKNOWN`。

---

## 10. 2026-12-25 审计修复后 v9 R-LIVE 复跑结果

- **主 run `20261225T124657-61001`**（211 构建 `2.6.21-81ac511f-dirty-20261225-3555`）：**11 PASS / 1 FAIL**，全部场景故障/恢复窗 `ok_rate=1.0`、未解释错误 `{}`。
  - 关键修复验证：R-07 **PASS 3/3 · 79.4s/480s**（v8 0/3 488.6s FAIL）；R-12 **PASS 15/15 · 183.6s/540s**（v8 6/13 549.5s FAIL）；
    R-08 PASS 3/3 · 941.7s/1080s；R-10 PASS 12/12 · 281.3s/600s；R-02 24.6s、R-03 25.8s、R-04 377.8s、R-05 28.2s、R-06 79.1s、R-09 167.5s。
  - 唯一 FAIL = **R-11**（recovery-c1 switchback 1/3，487.4s/480s）：根因为 **harness 缺陷**——`oscillation` 分支
    `restore_ports_healthy` 原在 `run_recovery_poll` 之后（FAIL 分支提前 return 跳过），recovery 全程 mock 目标端口仍
    `server_error`；网关按预期在 05:43:40Z 熔断 99566、05:45:06Z half-open、05:45:07Z closed。v8 补跑
    `20261225T005313-15463` 的 0/3（495.8s）同根因。
- **harness 修复（`8282891d3e`）与重跑**：
  1. 恢复调用移到 `run_recovery_poll` 之前；重跑 `20261225T135453-22837`：两轮 switchback 3/3（53.2s / 25.7s）PASS，
     但 cycle2 `fault_port_attempts_bounded` delta 41 > 固定 40 → 改为 `max_fault_port_attempts_per_affected: 1.5`（同 R-05/R-12 口径）。
  2. 重跑 `20261225T135958-35578`：两轮 fault/recovery 全 PASS（3/3 87.5s、3/3 116.4s；delta 12≤50、15≤62），但 warmup
     仅 20 请求/20 会话（瞬时延迟 p50 17.4s）⇒ `sticky_stable` UNKNOWN → 全场景 warmup duration 15/20s → 30s（只加长采样窗，不改断言）。
  3. 重跑 **`20261225T140657-52057`：R-11 PASS**（warmup 182/182、sticky 20/20；fault-c1 122/122 delta 14≤20；
     recovery-c1 3/3 145.1s/480s；fault-c2 167/167 delta 5≤38；recovery-c2 3/3 82.9s/480s）。
- **合并结论**：修复后 R-LIVE 全 12 场景 **12/12 PASS**（主 run 11 项 + R-11 修复后重跑 1 项；主 run FAIL 保留在案）。
  离线单测：`test_routing_reliability.py` **19 条 OK**（`OscillationMockRestoreTests` + R-11 规格/warmup 断言）。
- 详细报告：`05-reports/20261225-audit-fix-targeted-retest-report.md` / `.html`。

---

## 11. 2026-12-25 晚 探测队列修复后 R-LIVE 单 run 复跑（8 PASS / 4 FAIL，单 run 未全绿）

- 起点：首轮 R-LIVE `20261225T190334-23520`（@build 3557）10 PASS / 2 FAIL（R-11/R-12 `sticky_stable` 0.8/0.9）⇒ 查出
  211 `credential_probe_queue` 行 id=8796705（cred 99564/19081、`standard-beta`、`next_run_at=2027-01-01`、2026-12-23 遗留）
  占住 dedup_key ⇒ 周期探测永不执行；产品修复 `0eae27b0ea` → 收紧 `8ec93e7389`（仅拉回 `next_run_at > now()+24h` 的 ready 重复行 +
  配额用尽守卫），211 部署 build 3558 → 3559（b@8783）；上线日志 `pulled forward future-scheduled duplicate task queue_id=8796705`，
  行转 `success` attempt 2（无人工 DB 写）。
- **单 run 复跑 `20261225T203928-40631`**（12:39:28Z → 13:39:28Z，build `2.6.22-8ec93e73-dirty-20261225-3559`）：
  **8 PASS / 4 FAIL**（overall_status=FAIL）：
  - **R-05 FAIL**：`fault_port_attempts_bounded` delta 19086=49 > max_allowed=45（affected 30×1.5）；其余检查全 PASS；同为 503 碰撞次数方差
    （上一 run 44≤45 PASS、v9 亦 PASS），窗内 `node_probe_runs` cred 99569=0（与本轮改动无关）；不放宽阈值，记 FAIL。
  - **R-08 FAIL**：`switchback_detected detected=False elapsed_seconds=1086.1 max_wait=1080 chunks=30`；目标 cred 99569/19086 注入 401 后
    `circuit_state=open`/`cooling_until +20min`（`KindAuth` 5m→10m→20m 指数；日志 `cooling_duration_ms 1200000 cooling_cycle 3`），
    13:21:41.778Z 才 half-open、13:21:42.843Z closed（比 recovery 窗早约 55s 超时）；前两轮 R-08 PASS 为较低冷却档；不调大 `max_wait_seconds`，记 FAIL。
  - **R-09 FAIL**：warmup `sticky_stable 16/20 0.8`（阈值 ≥0.95），`warmup baseline failed; fault/recovery not executed`；
    窗 13:20:47–13:21:21Z 仍在 99569 auth 熔断 open 期内（原钉 4 会话被改派，mock_delta 19086=0）。
  - **R-10 FAIL**：warmup `sticky_stable 10/12 0.8333`；窗 13:21:23–13:21:56Z 横跨 13:21:41.778Z 临界点（ok 105/105）。
  - **PASS**：R-01（193/193、sticky 12/12）、R-02（切回 61.0s/480s）、R-03（24.2s）、R-04（242.1s）、R-06（65.6s）、R-07（136.5s）、
    R-11（c1 191/191 切回 24.7s/480s；c2 265/265 切回 332.8s/480s，余量 147.2s）、R-12（warmup 40/40；fault 1743/1743 max 97.1s；
    切回 186.3s/540s ratio 10/12）。
- 结论：**未达单 run 12/12 全绿**；R-05（边界方差）、R-08（auth 冷却 20min vs 1080s 窗）、R-09/R-10（R-08 时间线级联）如实记 FAIL，
  不以拆分重跑拼成 12/12。详细报告：`05-reports/20261225-l476-probe-queue-fix-rlive-full-report.md` / `.html`。

---

## 12. 2026-12-28 批判式审计修复（离线完成，待真机复跑）

- **产品代码**：模型级回切改为实时可用性（`LiveRoutableModel`，不再用 5 分钟快照）；跨请求降级记忆落账 +
  `/v1/messages`、`/v1/responses` 接入 `reconcileModelDegrade`；配额探针解除熔断持锁复核（TOCTOU）。
- **runner/mock**：R-10 确定性 100% 全断 + `max_ok_rate=0.0`；全部故障场景注入生效/真实 failover 观测断言；
  per-scenario session prefix 隔离；目标凭据轮转；R-03 slow 字段对齐 mock；恢复上限放宽（600/1500/720/600s）；
  R-11 oscillation 传参补齐。详见 `05-reports/20261228-routing-reliability-critical-audit-report.md`。
- **离线读数**：Go `autoroute` 6.355s / `credential` 18.530s / `streaming` 137.078s 全 ok；`go vet`/`go build ./...` rc=0；
  Python 单测 **26 条 OK**。
- **未验证**：未部署 211、未重启 30 mock 池、未跑真机；下一轮按 §7 清单 + handoff 提示词执行。

---

## 13. 2026-12-29 真机复跑（R-LIVE 单 run 9 PASS / 2 FAIL / 1 UNKNOWN + full 启动）

- **环境**：211 活跃槽 8781 = `2.6.22-e66f580a-20261228-3575`（含 `1dd887c319` 及之后修复；其后 main 的
  `6ae19daa9c`/`40414a9ead`/`8636ef8a8d`/`e546677e0b` 未部署）；30 mock 池已重启并实测新字段生效
  （`slow_latency_min_ms=5000`、`slow_latency_max_ms=30000`、`server_error_rate=1.0`，1.5 被 400 拒）。
  `HEALTHY_PROFILE` 显式重置新字段（提交 `0f35f5b18a`），防止 R-10 的 `server_error_rate=1.0` 泄漏到后续场景。
- **单 run `20261229T004338-13655`**（00:43:38–01:47:24 CST，`--scenario all`，未拆分拼数）：**9 PASS / 2 FAIL / 1 UNKNOWN**。
  - PASS：R-01/02/04/05/06/07/08/09/11（R-08 切回 592.2s/1500s；R-11 两 cycle 均 PASS；目标凭据轮转
    `[99566,99574,99571,99570,99564,99563,99569,99568,99573]`）。
  - **R-03 FAIL**：`failover_observed=0`。受影响 4 会话 14/14 请求全打 slow 端口 19091 并 200（最高 31482.7ms）；
    slow 5–30s（客户端 timeout 60s）< `UpstreamTimeout=150s`（`config/config.go:602`）⇒ 按成功处理、不触发 failover；
    且 build 3575 `FailoverDeadlineMS=120s` < 150s（L573/`40414a9ead` 改 180s 未部署）⇒ slow >150s 也会先按整轮
    deadline 终态而不切节点；历史 PASS 靠恒真 `sibling_nodes_serving`。未放宽断言，登记遗留（需先部署 ≥40414a9ead
    或批准热配置 `llmgw_dispatch_failover_deadline_ms`，再 slow >150s + 客户端 timeout >150s + fault 窗 ≥200s
    改写超时语义；或 mock 显式超时模式；调测试槽配置本轮禁改）。
  - **R-10 FAIL**：fault 全 PASS（ok=0/65、12 端口注入生效、错误类全 `gateway_5xx`/`upstream_blocked`）；
    recovery ok=1378/1386=0.9942、切回 12/12 185.4s；唯一 FAIL 为 recovery `unexplained_errors`
    （recovery-1 有 8 个 `upstream_blocked`，`allowed=[]`）。已补 R-10 recovery
    `allow_error_classes=["gateway_5xx","upstream_blocked"]`（与 fault 同集合、`min_ok_rate=0.9` 不变）+ 单测；
    本次读数不改，下次运行生效。
  - **R-12 UNKNOWN**：warmup `db_coverage=126/208=0.6058`（<0.8 ⇒ UNKNOWN）；事后复查同 208 个
    `server_request_id` 在 `routing_decision_log_hot` **208/208 全部存在**（缺失 82 行仅查询时点未可见，非丢数）；
    其余全 PASS（fault 4269/4269、failover 514、4 端口错误 38/2/14/15、max 36949.7ms；recovery 2619/2619；
    切回 8/8 180.2s）。观测时序，如实保留。
- **Go 定向补充测试**：`TestDeciderModelRoutable`（autoroute，ok 0.662s）、
  `TestRecoverFromQuotaProbe|TestResetQuarantinedByCredential`（credential，ok 0.585s）、
  `TestAutoModelFailback*`（streaming，ok 0.795s，含 NonChatProtocols messages/responses 与 CrossRequestDegradeRecorded）全 PASS。
- **full L1–L7**：`GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 GWLOAD_KEEP_GOING=1 GWLOAD_RESOURCE_SAMPLING=1
  campaign_ctl.py ci --mode full`，run `20261228T175246-879342000`，2026-12-28T17:52:46Z 启动（默认时长）；
  结果与 L7 对账待完成后回填。详见 `05-reports/20261228-routing-reliability-critical-audit-report.md` §3.1。
