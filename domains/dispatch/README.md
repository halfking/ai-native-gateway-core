# Dispatch V2 多层队列调度架构

> 本包实现了设计文档 [57-多层队列调度架构设计方案.md](../../docs/会话优化v2/57-多层队列调度架构设计方案.md) 中描述的多层队列调度系统。

## 架构概览

```
HTTP Request
    ↓
Tier-1: Model Queue (按模型分队列)
    ↓
① Model Dispatcher (解析 auto, 选择凭据)
    ↓
Tier-2: Credential Queue (按凭据分队列 + Governor 限流)
    ↓
② Credential Forwarder (转发到上游)
    ↓ (失败)
③ Failover Mover (重试/切凭据/切模型)
    ↓
Tier-3: Metrics & Snapshot (可观测层)
```

## 文件清单与职责

| 文件 | 职责 | 设计文档对应 |
|-----|-----|-------------|
| `gate.go` | `dispatch_v2.allow_model_change` 模型级回退闸 + 原子缓存 | §3.3 feature-flag |
| `config.go` | 热配置加载 (`llmgw_dispatch_*`) | §3.3 hotconfig |
| `errors.go` | 错误定义和常量 (`maxAttempts`, `errPaceTimeout`) | §4.2 补充 |
| `queued_request.go` | `QueuedRequest` / `CredentialRef` / `ForwardOutcome` | §4.1, §4.2 |
| `governor.go` | 三模调速器 (concurrency/rpm/tpm/disabled) | §4.3 governor |
| `snapshot.go` | `modelQueue` 结构 + 仅供 dispatch 内部诊断的 `Pipeline.Snapshot()` | §4.2 model_queue.go + cred_queue.go 合并 |
| `observation.go` | dispatch 自有生命周期 Observation / Sink 契约 | RequestJourney adapter seam |
| `queue_projection.go` | 独立 QueueProjection（depth/in-flight/overflow/waterfall） | Tier-3 read model |
| `pipeline.go` | `Pipeline` 核心调度器 + Submit 入口 | §4.2 |
| `dispatcher.go` | ① Model Dispatcher 执行器 | §2.2, §4.2 |
| `forwarder.go` | ② Credential Forwarder 执行器 (含 Tier-2 队列逻辑) | §2.2, §4.2 |
| `failover.go` | ③ Failover Mover 执行器 | §2.2, §4.2 |
| `metrics.go` | Prometheus 指标 (替代事件总线) | §4.2 stats.go, §6 |
| `throttle.go` | 供应商限流节流窗（准入闸：自适应并发帽 + 优先可用兄弟） | §3.3 hotconfig |
| `rate_limit_queue.go` | 限流排队轮（轮次/尝试/预算三重上界 + 到期重入完整路由） | §3.3 hotconfig |
| `capacity_aware_sort.go` | 容量感知候选排序 | §4.2 |
| `dispatch_test.go` | 完整测试套件 | §4.2 *_test.go |

## 与设计文档的差异

### 架构简化

设计文档要求独立的 `model_queue.go`, `cred_queue.go`, `stats.go` 文件以及事件总线实现。实际实现做了以下合理简化：

1. **队列结构合并**：
   - `modelQueue` 结构体定义在 `snapshot.go` (仅 12 行)
   - `credQueue` 逻辑直接在 `forwarder.go` 的 `credForwarder.queue` 中实现
   - **理由**：两者都是简单的有界 channel 包装，无需独立文件

2. **Tier-3 可观测层**：
   - dispatch 发布两类内容无关 observation：生命周期 `Observation` 与队列 `QueueObservation`
   - `cmd/gateway` 的 composition adapter 将生命周期 observation 翻译为 `requestjourney.JourneyEvent`
   - 独立 `QueueProjection` 消费 depth/enqueue/dequeue/in-flight/overflow/waterfall；admin/SSE 只读 projection，不读取或锁定 `Pipeline`
   - Prometheus 指标继续作为监控数据源，不承担管理 API 的实时 read model

3. **错误集中管理**：
   - 额外添加 `errors.go` 集中定义 `maxAttempts`, `maxRetryBudget`, `errPaceTimeout` 等
   - **理由**：提高可维护性，避免散落在各文件中

### 功能完整性 ✅

所有设计目标和核心算法均已实现：
- ✅ 三层队列 + 四执行器
- ✅ 四种并发模式 (concurrency/rpm/tpm/disabled)
- ✅ 分层故障转移 (凭据→模型→拒绝)
- ✅ 首字节边界感知 (ADR-Disp-003)
- ✅ 有界队列 + overflow 策略
- ✅ 模型级回退闸 (`dispatch_v2.allow_model_change`，默认开；`dispatch_v2.enabled` kill-switch 已于 2026-08-17 退役，多层队列是唯一执行路径)
- ✅ 供应商限流准入闸 + 限流排队轮（429 ⇒ 共享节流窗 / 自适应并发帽 / 准入排队 / 优先可用兄弟）
- ✅ 完整测试覆盖

## 核心不变量

1. **单所有者**：`QueuedRequest` 在任意时刻只被一个执行器持有 (hand-off)
2. **ResultCh 单发**：每个请求的 `ResultCh` 恰好发送一次
3. **有界队列**：Tier-1/Tier-2 全部有界，满则 overflow
4. **Observation 不阻塞**：生命周期事件进入有界异步 FIFO；满时丢弃并记录 degraded，不能改变 dispatch 结果
5. **Projection 独立**：admin/SSE 仅消费 `QueueProjection` 的深拷贝快照，不持有 `*Pipeline`
6. **ctx 取消贯穿**：客户端断开立即传播到所有执行器

## 重试与节点切换策略（2026-12-22 口径）

> 产品口径：**每个节点最多请求 2 次（首次 + 1 次同节点重试，间隔 ≥5 秒）**；
> 同节点重试耗尽后切到下一个可用节点；所有可用节点走完一轮仍失败 ⇒ 终态。

| 维度 | 口径 | 代码位置 |
| --- | --- | --- |
| 每节点请求数 | `MaxNodeFailures = 2`（首次 + 1 次重试）；★ **限流排队轮会清空节点尝试预算**（`resetRateLimitQueueRound` 清 `CredAttempts` / `CredRetryCount`，只保留 `TriedModels`）⇒ 跨排队轮的单节点请求数可超过 2 | `errors.go` / `rate_limit_queue.go` |
| 同节点重试预算 | `llmgw_dispatch_retry_per_credential`（默认 1，热配置即时生效） | `config.go` |
| 重试间隔 | 硬下限 5 秒（抖动后再次钳回；上游 `Retry-After` 更长时优先） | `failover.go` / `retry_schedule.go` |
| 节点（凭据）级预算 | 任一凭据的**全部 raw model 合计** ≤ 预算；用满即整节点退出路由面 | `queued_request.go`（`CredAttempts`） |
| 可重试族 | transient / timeout / network / stream / concurrent / upstream_down / empty_response / **rate_limit(429)** | `planner.go` |
| 直接切兄弟（不重试） | 凭据级致命错误（auth / auth_revoked / quota*）、半开候选、`no_available_channel`、网关准入拒绝（熔断 / 指纹槽饱和） | `planner.go` / `errorsx` |
| 外层 handler | dispatch 已走完一轮 ⇒ 外层**不得**再开第二轮（`DispatchRetryHandled`） | `domains/streaming/handler.go` |
| 一轮口径 | **全局一轮**：换模型（模型级兜底）**不清空**已试节点与节点尝试预算，整个请求只走一轮候选 | `dispatcher.go`（`tryModelChangeOutcome`） |
| 整轮总时长预算 | `llmgw_dispatch_failover_deadline_ms`（默认 **180000 = 180s**，`0` = 关闭，热配置即时生效）；从请求到达起算，覆盖重试等待/切凭据/容量等待/换模型；超预算即终态并**保留真实错误 kind** | `config.go` / `failover_deadline.go` |

### 全局一轮与整轮总时长预算（2026-12-22 裁决）

- **全局一轮**：模型级兜底换模型时**不**清空 `TriedCredentials` / `TriedCandidates` /
  `CredAttempts`。旧模型已试过或预算用满的节点在新模型下仍然退出路由面；若新模型的
  候选全部已试过，终态保留最近一次真实上游 kind/cause（不塌成 `ErrNoRoute` 哨兵）。
- **整轮总时长预算**：`llmgw_dispatch_failover_deadline_ms` 默认 180000（180 秒），
  `0` 关闭。预算从请求到达（`ReqStageArrived`）起算，覆盖同节点重试等待、凭据切换、
  容量等待与模型级兜底；预算耗尽（或下一次唤醒时刻将越过预算）即终态，**保留真实
  上游错误 kind**（不合成 deadline kind），并在 `dispatch_failover_total{kind="failover_deadline"}`
  计数与 Warn 日志留痕。**2026-12-29 裁决**：默认值由 120s 放宽到 180s，以覆盖绑定级
  429 冷却基准 3min（B-1）；仍可通过热配置 `llmgw_dispatch_failover_deadline_ms` 调回或
  设为 `0` 关闭。

### 节点级预算为什么不是候选级

生产上同一凭据可同时服务多个 raw model（211：凭据 42 ⇒ `MiniMax-M3.1-Flash` +
`MiniMax-M3.1-Flash-Preview`）。若预算只按 (凭据, raw model) 计算，同一节点最多会被
请求 `2 × raw model 数` 次 —— 与「每节点 2 次」口径不符。因此 `QueuedRequest.CredAttempts`
按**凭据**记账，预算用满时该节点的全部 raw model 一并退出路由面
（`HasTriedCandidate` 统一裁决，dispatch 侧与执行器 Router 侧同源）。

### 空答案（answerless）形态的例外

上游「有终态无答案」时，重复同一个 raw model 的调用必然再失败一次（211 实证：21 天
11,496 次尝试、0 次救回）。因此节点的**第 2 次请求**改投**同节点的兄弟 raw model**
（若存在）：节点总请求数仍是 2 次，但不浪费在必然重复的调用上。其它失败形态
（网络 / 5xx / 429）的第 2 次请求仍是**原样重试同一个 raw model**。

## 路由记忆与回切（2026-12-22 · L461／第 330 轮）

> 产品口径：上游不稳定（余额用尽 / 临时错误 / 永久停止 / 并发限制等）时，
> 路由**记住请求最初的模型与节点**，自动改投可用的节点或可用的模型（依请求设定），
> 持续稳定地提供服务；**原节点或原模型可用后自动切回**。

| 层级 | 记忆对象 | 记忆介质 | 失效/回切口径 | 代码位置 |
| --- | --- | --- | --- | --- |
| 节点级 | 会话 → 原**凭据**（sticky L1 = tenant:app:key:profile:session:model） | 进程内 sticky 缓存 + Redis `sticky_sessions`（键不变，只续期） | 节点失败 ⇒ **保留**绑定并标记「降级中」，TTL 延长到降级记忆 TTL；节点恢复 ⇒ 下次请求自动回到它（同一节点成功即刷新绑定、降级标记清零） | `domains/streaming/executors/sticky.go` / `executor.go` / `sticky_degraded_reason.go` |
| 节点级（客户端级 L2/L3） | 客户端 → 凭据 | 同上 | 与会话级**同口径**：失败 ⇒ 保留绑定（失效节点在健康门/可用性门里被过滤 ⇒ 不会出站、不会烧首跳；恢复后重新进候选池即被 `prioritizeSticky` 置顶 ⇒ 自动切回） | 同上 |
| 模型级 | 会话 → 原**模型** | Redis `session_route_degraded:{sid}`（独立键，TTL 2h） | dispatch 换模时落账（原模型 → 降级目标）；auto 请求解析时若原模型**当前可路由** ⇒ 切回原模型并清记录；**只在会话仍停在降级目标模型上时**才切回 | `domains/dispatch/priority_affinity.go` / `domains/session/session_pref.go` / `domains/streaming/auto_route.go` |

### 为什么失败时**不迁移**会话绑定

旧口径是「失败类型非 credential-fatal 才保留绑定」⇒ 余额用尽 / 永久停止会把绑定迁到
降级目标 ⇒ **原节点恢复后会话再也回不去**。新口径（2026-12-22 并行车道 `6f081114cd`
落地，本轮沿用）：**只要本请求有 sticky 钉扎、且实际服务节点 ≠ 钉扎节点，就保留原节点记忆**
—— 无论钉扎节点是瞬时失败、致命失败（auth/quota），还是被可用性门过滤而未被尝试。

三条支撑：① 「节点当前不可用」与「节点永久不可用」的差别只在**谁驱动恢复**，
不在**要不要记住**；② 失效节点在健康门/可用性门里被过滤 ⇒ **不会出站、不会烧首跳**；
③ 节点恢复后重新进入候选池 ⇒ `prioritizeSticky` 把它置顶 ⇒ **自动切回**，成功即刷新绑定。

### 降级记忆标记与独立 TTL

除了「保留绑定」，本轮补了**降级标记**（内存态 `degradedSince` / `degradedKind`，
不进 Redis/DB ⇒ 零 schema 变更）与**降级记忆 TTL**：普通 L1 sticky TTL 只有
10min～30min（`settings/sticky_ttl.go`），而「等一个坏掉的凭据恢复」以小时计
（充值 / 换 key / 上游恢复）⇒ 按普通 TTL 计时会让记忆半路过期，等于没有记忆。
故新增热配置 `routing.sticky_degraded_memory_ttl_seconds`（默认 **7200 = 2h**，可热更）：
远长于普通 L1、又远短于 L3 的 24h。★ TTL **只在首次降级起算**，后续降级不续期
（否则永不过期）；原节点成功服务 ⇒ 降级标记清零。

### 模型级回切的两道护栏

① **只在会话仍停在降级目标模型上时**才强制切回：降级记录里没有 task type / 请求意图，
若决策器此刻自行改选了第三个模型，强行切回会覆盖决策器的当场判断 ⇒ 那种情况下
**不切回、但保留记忆**（原模型仍值得记住）。
② **原模型链只记第一次**：降级链可能是 A → B → C，若每次都覆盖 origin，
origin 就变成 B ⇒「记住最初的模型」失效 ⇒ 已存在记录时**保留既有 origin**，
只更新「这次降级到了哪个模型」。

### 回切判据为什么不能只看 auto 决策对象

auto 会话命中**会话意图缓存**时，`Decision` 里既没有 `CandidatesTopN` 也没有
`ReselectCandidates`（`autoroute/decision.go` 的缓存命中分支只回填模型与凭据）⇒
「原模型当前是否可路由」必须直查实时索引（`autoroute.Decider.ModelRoutable` →
`Index.HasRoutableModel`，与决策路径同一套实时可用性过滤）。生产常态正是缓存命中，
只看决策对象的回切**永远不会发生**。

### 口径边界（不变的部分）

- 「全局一轮」不变：换模型后仍不清空已试集合 ⇒ **同一请求内**不回原模型；
- 换模型作用域不变：仍限 auto 请求（`dispatch_v2.allow_model_change`）⇒ 显式模型请求
  不会被静默换模型；
- **auto 请求不再清空会话记忆**（`clientModel == "auto"` 不是「客户端换模型」）；
- 错误归责不变（`errorsx.PenaltyOf` / `SeverityOf`）、配额/熔断/冷却状态机不变。

## ADR 决策记录

- **ADR-Disp-001**: 凭据队列按 `credentialID` 建制（厂商限流账户级）
- **ADR-Disp-002**: dispatch 包不 import executors（通过回调解耦）
- **ADR-Disp-003**: 首字节后不跨凭据切换
- **ADR-Disp-004**: 迁移 479 的 .sql 仅作 source-of-truth；真正生效靠 db.go 的 ensure 钩子
- **ADR-Disp-005**: `dispatch_v2.enabled` 默认 ON，DangerLevel=Breaking

## 测试覆盖

- Governor 三模式 (concurrency/rpm/tpm) + 限流验证
- 故障转移全路径 (重试→切凭据→切模型→拒绝)
- 首字节边界 (pre-firstbyte 可切换, post-firstbyte 终止)
- 队列溢出 + 超时处理
- ctx 取消 + goroutine 安全关闭
- 并发竞争测试 (Submit/Stop race)

运行测试：
```bash
go test -v ./domains/dispatch/
```

## 可观测性

### Prometheus Metrics

- `dispatch_model_queue_depth` - Tier-1 全模型聚合队列深度（Stage C.3 起移除了 `model` label；per-model 分布见 `dispatch: model enqueue` Debug 日志）
- `dispatch_model_queue_wait_seconds` - Tier-1 等待时长（Stage C.3 起聚合；per-model 分布见 `dispatch: model dequeue wait` Debug 日志）
- `dispatch_cred_queue_depth` - Tier-2 凭据队列深度
- `dispatch_in_flight` - 正在转发的请求数
- `dispatch_dequeued_total` - 出队计数
- `dispatch_forwarded_total{result}` - 转发结果 (success/fail_prefirstbyte/fail_postfirstbyte)
- `dispatch_overflow_total{reason}` - 溢出计数 (cred_queue_full/pace_timeout 等)
- `dispatch_failover_total{kind}` - 故障转移计数 (cred_retry/cred_switch/model_change/half_open_failed/failover_deadline/rate_limit_queue/rate_limit_queue_exhausted)
- `dispatch_rate_limit_throttle_hit_total{credential}` - 供应商限流命中计数
- `dispatch_rate_limit_throttle_wait_total{credential,outcome}` - 节流窗等待计数 (outcome=hit/timeout)
- `dispatch_rate_limit_throttle_wait_seconds` - 节流窗等待时长
- `dispatch_rate_limit_throttle_effective_cap` - 当前生效并发帽
- `dispatch_rate_limit_sibling_preferred_total{credential}` - 优先可用兄弟命中计数
- `llmgw_dispatch_throttled_fallback_total` - 路由空集时节的节流候选兜底计数

### Admin API

```bash
# 实时队列快照
curl http://localhost:8781/api/admin/dispatch/queues
```

返回：
```json
{
  "enabled": true,
  "wired": true,
  "models": [
    {"model": "gpt-4", "depth": 12}
  ],
  "credentials": [
    {"credential": 101, "mode": "rpm", "depth": 3}
  ]
}
```

## 集成点

### cmd/gateway/main.go
- `wireDispatchPipeline()` - 构建 Pipeline、Observation adapter 与 QueueProjection 并注入 executor
- 路由注册：`/api/admin/dispatch/queues`、`/api/admin/dispatch/waterfall`、`/api/admin/dispatch/waterfall/request/`、`/api/admin/dispatch/dimensions`、`/api/admin/dispatch/request-dimensions/` 只读 QueueProjection
- SSE `queue_snapshot` provider 捕获 QueueProjection，不捕获 Pipeline

### cmd/gateway/main_settings.go
- `syncDispatchGateFromSettings()` - 启动时同步 `dispatch_v2.allow_model_change` 到原子缓存

### admin/settings.go
- PUT `/api/admin/settings` - 即时同步 `dispatch_v2.allow_model_change` 变更

### domains/streaming/executors/executor.go
- `Execute()` - dispatch 多层队列是唯一执行路径（原 `dispatch.IsDispatchEnabled()` 闸门已退役）

## 配置

### 数据库设置 (settings_kv)

```sql
-- 全局模型变更开关
INSERT INTO settings_kv (key, value) VALUES ('dispatch_v2.allow_model_change', 'true');
```

### Hotconfig (运行时可热更新)

```sql
-- 队列参数
llmgw_dispatch_max_queue_depth=300            -- 默认队列深度
llmgw_dispatch_max_queue_wait_ms=0            -- 默认最长等待（0=不限）
llmgw_dispatch_dispatcher_workers=<自适应>     -- Model Dispatcher 工作池（缺省=AdaptiveWorkerCount()）
llmgw_dispatch_failover_workers=<自适应>      -- Failover Mover 工作池（缺省=AdaptiveWorkerCount()）
llmgw_dispatch_retry_per_credential=1        -- 同凭据重试次数
llmgw_dispatch_failover_deadline_ms=180000   -- 整轮 failover 总时长预算（毫秒，0=关闭）

-- 供应商限流节流窗（准入闸）
llmgw_dispatch_rate_limit_throttle_enabled=true       -- 节流窗总开关
llmgw_dispatch_rate_limit_throttle_shrink_percent=70  -- 命中限流时并发帽收缩比例
llmgw_dispatch_rate_limit_throttle_hold_base_ms=1000  -- 节流窗基础保持时长
llmgw_dispatch_rate_limit_throttle_hold_max_ms=60000 -- 节流窗最长保持时长
llmgw_dispatch_rate_limit_throttle_recover_step=1     -- 节流窗恢复步长
llmgw_dispatch_rate_limit_identity_cap_enabled=false -- 身份维度并发帽上限（默认关）

-- 限流排队轮
llmgw_dispatch_rate_limit_queue_enabled=true   -- 429 走排队而非直接报错
llmgw_dispatch_rate_limit_queue_poll_ms=5000   -- 排队轮到期检查间隔
llmgw_dispatch_rate_limit_queue_max_rounds=24  -- 单请求排队轮次上界
```

### 凭据级配置 (credentials 表)

```sql
-- 每个凭据独立的并发模式和队列参数
UPDATE credentials SET
  concurrency_mode = 'rpm',           -- concurrency|rpm|tpm|disabled
  rpm_limit = 3500,                   -- rpm 模式：每分钟请求数上限
  tpm_limit = NULL,                   -- tpm 模式：每分钟 token 数上限
  max_queue_depth = 2048,             -- 覆盖全局默认值 (NULL=使用全局)
  max_queue_wait_ms = 10000           -- 覆盖全局默认值 (NULL=使用全局)
WHERE id = 101;
```

## Kill Switch

紧急关闭 V2 调度，回退到同步模式：

```bash
# 方法 1: Admin API
curl -X PUT http://localhost:8080/api/admin/settings \
  -H 'Content-Type: application/json' \
  -d '{"dispatch_v2.enabled": false}'

# 方法 2: 环境变量 (需重启)
export KILL_DISPATCH_V2=1
./llm-gateway-go

# 方法 3: 数据库直接修改 (需重启或等待热加载)
UPDATE settings_kv SET value = 'false' WHERE key = 'dispatch_v2.enabled';
```

## 参考文档

- [57-多层队列调度架构设计方案.md](../../docs/会话优化v2/57-多层队列调度架构设计方案.md) - 完整设计
- [56-LLM厂商并发模式参考.md](../../docs/会话优化v2/56-LLM厂商并发模式参考.md) - 厂商限流语义
- [31-当前实现基线与修正决策.md](../../docs/会话优化v2/31-当前实现基线与修正决策.md) - 历史背景

## 2026-08-13 优化（容量加权 failover + tpm 估算 + 竞态修复）

- **tpm 估算**：`executor_dispatch.go::estimatePromptTokens` 不再恒返回 0，改用 `transformation.EstimateTokens(params.BodyBytes)`（chars/3.5），使 tpm governor 按真实 prompt 大小计费；空 body 保留 `defaultTokenEstimate=800` 兜底。
- **容量加权 failover**：`Candidate.Weight`（凭据并发容量）原仅在首次 `promoteWeightedCandidate` 生效；现 `p2cOrder` 等分平局按 Weight 比例加权（`pickWeightedTie`），`banditOrder` 平局 tiebreak 按 Weight 降序，`calculateLoadScore` 增加极小容量惩罚项（默认 0.02，`LLM_GATEWAY_ROUTING_W_CAPACITY=0` 可关）。故障转移序列保持容量比例。
- **模型切换开关收敛**：`AUTO_ROUTE_FALLBACK_ENABLED` env 与 `dispatch_v2.allow_model_change` settings 统一（`domains/streaming/dispatch_gate.go::dispatchAllowModelChangeEnabled`），env=true 保留为强制开启。
- **CredEnqueuedAt 竞态修复**：原在 channel send 之后赋值，与 forwarder goroutine 竞争（`go test -race` 在 main 复现）；改为 send 之前赋值，由 channel 收发建立 happens-before。`domains/dispatch` 全包 `-race` 通过。

