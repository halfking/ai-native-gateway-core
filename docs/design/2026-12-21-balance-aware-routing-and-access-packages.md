# 余额感知路由与租户访问套餐包 —— 需求分析、设计与模拟推演

**日期**：2026-12-21
**状态**：设计定稿（随后进入实现）
**范围**：凭据余额归一化与消耗类型、路由均衡接入、余额队列可解释视图、租户访问套餐包（模型/供应商/节点）与统一计价解析
**非目标**：不改写现有 MaaS 钱包与 `credit_ledger` 扣减主链路；不改变 `subscription_plans` 既有两套形状；不改变粘性会话语义；不在本轮做前端大改

---

## 一、需求拆解与现状差距

| # | 用户需求 | 现状 | 本轮动作 |
|---|---------|------|---------|
| 1 | 掌握各供应商/节点余额；可能是限时余额与总余额、百分比或金额；按平均请求成本、余额限期归一成可比较的绝对量值 | 仅 `credentials.balance_usd`（金额）+ `plan_quota_*`（窗口百分比），无“限时余额/到期时间/计划窗口名义价值/平均请求成本”的归一化；`balancePenaltyForCandidate` 只看 `$5` 水位 | 新增余额元数据列 + 纯函数归一化模型 `internal/balancenorm`，统一输出 USD 等值的可用余额、到期期限、预计可承载请求数、紧迫度、风险与惩罚值 |
| 2 | 路由均衡算法加入余额；尽量在限期前把限时余额消耗完；支持消耗类型（快速/平衡/延后）；队列清晰可解释；余额用完自动切到可用节点；优先级维度最高，同级内排序 | 只有 PAYG 低余额线性惩罚并折入首跳抽签份额；`plan_quota` 有独立惩罚；无消耗类型；无余额队列视图；P2C 评分随机 | 升级 `balancePenaltyForCandidate`（兼容旧公式）+ 首跳抽签份额自然继承；新增 `fast/balanced/deferred` 消耗类型；优先级分层不变（优先>常规>兜底），余额只影响同级内评分/份额与队列排序；余额耗尽候选沉入兜底层/不参与首跳抽签；上游报余额耗尽时沿用既有故障转移与 `balance_floor_guard` 自动切节点 |
| 3 | 将不同模型、节点或供应商组织成套餐包，只允许特定租户使用；套餐定价不同，统一考虑定价策略 | `subscription_plans`/`subscription_plan_entitlements` 只是计费目录，未进入候选路由；无访问控制包；无套餐级价格解析 | 新增 `access_packages` + `members` + `grants` + `prices` 四表；候选加载阶段按租户做包访问门（默认资源不受限，向后兼容）；统一计价解析（套餐成员价 > 现有 offer 价）与套餐报价纯函数（基础费 + 包含额度 + 超额倍率）；提供管理 API 与生效价查询 |
| 4 | 先分析、模拟整个流程确认可行再执行 | 无对应设计与模拟 | 本档 + `internal/balancenorm` / `internal/accesspackage` 中的可执行模拟测试（路由顺序、到期消耗、套餐门、报价、耗尽切换） |

### 关键事实（源码 / 既有口径）

- 候选加载唯一入口：`provider/client.go` 的 `loadCandidatesByModalityDB`；候选缓存 TTL 30s，租户在缓存键内；写侧变更通过 `provider.InvalidateAllCandidateCache()` 失效。
- 租户归属：候选 SQL 既有门是 `p.tenant_id = $2 OR p.tenant_id = 'default'`（`candidateTenantUsableSQL`），本轮不改该门，只在候选加载后用访问包门二次过滤。
- 余额与套餐数据源：`credentials.balance_usd`、`balance_currency`、`balance_floor_usd`、`plan_quota_used_percent`、`plan_quota_windows`（jsonb：`[{window,used_percent,remaining,reset_at}]`）、`billing_mode`（候选上来自绑定）。
- 实时成本数据：会话热表 `session_turns_hot`（`credential_id` 为 text、`cost_usd`、`ts`、`success`），索引形态 `idx_session_turns_hot_credential_ts` 与 `recent_success_rate()` 同源；以此计算 24 小时平均请求成本与日消耗速度。
- 路由顺序：`planByTier` 按 `tierOrder={1,2,3,9}` 分桶 → `p2cOrder`（`calculateLoadScore` 取最小）→ `partitionBySelectionLayer`（优先层 L1 → 常规层 L2 → 满槽优先 L3）→ 满槽沉底 → 429 沉底 → 首跳加权抽签（`firstHopLotteryWeights` 已经把 `balancePenaltyForCandidate` 折入）→ 额外候选上限。粘性 `prioritizeSticky` 在其后执行。
- 旧测试钉住 `balancePenaltyForCandidate` 的旧行为（`router_stickyload_scoring_test.go`）：新字段缺失时保持逐字节等价。

---

## 二、余额归一化模型（`internal/balancenorm`）

### 2.1 输入

单凭据快照（`Snapshot`）：

| 字段 | 来源 | 含义 |
|------|------|------|
| `TotalUSD` | `credentials.balance_usd` | 金额型总余额（USD 等值，可能含限时部分） |
| `ExpiringUSD` | `credentials.balance_expiring_usd` | 限时余额部分（包含在 TotalUSD 内） |
| `ExpiresAt` | `credentials.balance_expires_at` | 限时部分到期时间 |
| `PlanValueUSD` | `credentials.balance_period_value_usd` | 百分比/周期窗口 100% 剩余对应的名义 USD 价值（用于把百分比折算成可比金额） |
| `PercentUsed` | `credentials.plan_quota_used_percent` | 周期窗口已用百分比（0..100） |
| `Windows` | `credentials.plan_quota_windows` | 多窗口（5h/7d）已用百分比、剩余、重置时间 |
| `AvgRequestUSD` | 实时聚合：近 24h `AVG(cost_usd)`（仅正值） | 平均请求成本；缺失回落默认值 |
| `DailySpendUSD` | 实时聚合：近 24h `SUM(cost_usd)` | 自然消耗速度 |
| `BillingMode` | 候选绑定 | 判 Round 1（计划/订阅/免费）与 Round 2（按量） |
| `SpendMode` | `credentials.balance_spend_mode` | `fast` / `balanced`（默认） / `deferred` |

### 2.2 归一化输出

```go
type Normalized struct {
    Known              bool      // 是否有可用余额信号；false ⇒ 惩罚 0（fail-open）
    Mode               string    // "monetary" | "plan" | "unknown"
    UsableUSD          float64   // 可比较与计算的绝对量值（USD 等值，已剔除已过期部分）
    PermanentUSD       float64   // 非限时部分
    ExpiringUSD        float64   // 未到期的限时部分
    AtRiskUSD          float64   // 需要在到期/重置前优先消耗的部分
    PlanRemainingUSD   float64   // 计划窗口剩余名义 USD
    Deadline           *time.Time
    HoursToDeadline    float64
    AvgRequestCostUSD  float64   // 解析后的平均请求成本
    EstimatedRequests  float64   // UsableUSD / AvgRequestCostUSD
    RequiredDailyBurnUSD float64 // AtRiskUSD / 剩余天数（到期前需每日消耗）
    NaturalDailyBurnUSD  float64 // 观测到的近 24h 消耗
    Urgency            float64   // 0..1 到期消耗紧迫度
    Risk               float64   // 0..1 低余额/耗尽风险
    Exhausted          bool      // Known && UsableUSD <= 0
    SpendMode          string
    Penalty            float64   // [-0.25,1] 路由惩罚（越小越优先）
}
```

### 2.3 公式

**模式选择**：若存在金额余额（`TotalUSD != nil`）且不是纯计划窗口形态（`BillingRound != 1` 或没有百分比窗口），走 `monetary`；否则若有百分比（`PercentUsed != nil` 或 `Windows` 非空）走 `plan`；否则 `unknown`（fail-open）。

**新公式门控（2026-12-21 12h 审计 F9）**：生产路径用 `Candidate.HasBalanceSemantics()` 决定是否启用新归一化——仅当候选带 1017 余额语义（`balance_expiring_usd` / `balance_expires_at` / `balance_period_value_usd` / `plan_quota_windows` / 非默认 `fast|deferred` 消耗类型）时启用。近 24h 花费统计（`AvgRequestUSD`/`DailySpendUSD`）**只是新公式的输入，不参与门控**；否则存量库 1017 四列为 NULL、花费统计却对任何有流量凭据回填，会导致 100% 存量凭据被切到新公式（`balance_usd=0` 被判耗尽并踢出首跳抽签、round-1 计划/免费豁免被绕过）。`HasBalanceMetadata()` 保留为观测口径但不用于切公式。

**monetary**：

- `total = max(0, TotalUSD)`
- `expiringRaw = clamp(ExpiringUSD, 0, total)`（未配置限时余额时为 0）
- 若 `ExpiresAt != nil && now >= ExpiresAt`：限时部分视为已过期 ⇒ `expiring = 0`，`permanent = max(0, total - expiringRaw)`
- 否则：`expiring = expiringRaw`，`permanent = max(0, total - expiring)`
- `usable = permanent + expiring`，`atRisk = expiring`，`deadline = ExpiresAt`（仅当 `expiring > 0`）

**plan（百分比/窗口）**：

- 对每个窗口取剩余比例 `rem_i = clamp(1 - used_i/100, 0, 1)`；若无窗口则 `rem = clamp(1 - PercentUsed/100, 0, 1)`
- `remainingFraction = min(rem_i)`（最紧窗口决定可用量）
- `planNotional = PlanValueUSD`（`balance_period_value_usd`；缺失或 ≤0 ⇒ `Known=false`、惩罚 0 fail-open。**不得回退 `TotalUSD`**：那是账户货币余额，与「100% 剩余窗口的名义美元值」量纲不同，2026-12-21 12h 审计 F10 已删除该兜底）
- `planRemaining = remainingFraction * planNotional`，`usable = planRemaining`，`atRisk = planRemaining`
- `deadline = min(reset_at_i)`（存在时）

**公共派生量**：

- `avg = AvgRequestUSD > 0 ? AvgRequestUSD : DefaultRequestCostUSD(0.02)`
- `estimatedRequests = usable / avg`
- `days = max((deadline - now)/24h, 1/24)`；`hours = days*24`
- `requiredDailyBurn = atRisk / days`（当 `deadline != nil && atRisk > 0`）
- **紧迫度 `urgency`**（0..1）：
  - 无 `deadline` 或无 `atRisk` ⇒ 0
  - 有自然消耗 `natural > 0`：`projected = natural * days`；`shortfall = max(0, atRisk - projected)`；`urgency = clamp(shortfall / atRisk, 0, 1)`；当 `days <= 1` 时 `urgency = max(urgency, 0.5)`
  - 无自然消耗：`urgency = clamp(1 - days/7, 0, 1)`（7 天内线性抬升；越接近期限越急；极短期天然高）
- **风险 `risk`**：`watermark = LLM_GATEWAY_ROUTING_BALANCE_WATERMARK`（默认 5 USD）；`risk = clamp(1 - usable/watermark, 0, 1)`；`usable <= 0` 且 `Known` ⇒ `risk = 1` 且 `Exhausted=true`；`TotalUSD` 为 NaN/Inf 属「未知」（`Known=false`、惩罚 0），不得按 0 余额处理（F10）

**消耗类型与惩罚 `Penalty`**（越小越优先；结果 clamp 到 `[-0.25, 1]`；负下限用于表达「限时余额/快速消耗应优先于健康非限时凭据」，否则两者都会夹到 0 而无法让限时余额赢得流量）：

- 未知余额 ⇒ `0`（fail-open，不因无数据惩罚）
- `fast`（快速消耗）：有余额且 `urgency>0` ⇒ `risk*(1-0.6*urgency) - 0.25*urgency`；有余额但无紧迫 ⇒ `risk - 0.10`；已耗尽 ⇒ `1`
- `balanced`（默认）：`risk - 0.20*urgency`（有紧迫时温和提前消耗）
- `deferred`（延后消耗）：有余额 ⇒ `risk + 0.25 + 0.25*urgency`（尽量保留到后面再用）；耗尽 ⇒ `1`
- 兼容：当 `HasBalanceSemantics()` 为假（旧测试/旧数据只带 `BalanceUSD` 与 `BillingMode`，即使有 24h 花费统计）⇒ 完全沿用旧公式（Round 2 且余额 < 水位时 `1 - bal/watermark`，Round 1 为 0）。

**解释**：

- `UsableUSD` 即“可比较与计算的绝对量值”：金额型直接是剔除过期后的 USD；百分比/周期型由最紧窗口剩余比例 × 名义价值折算为 USD 等值。
- `EstimatedRequests` 把余额换算为“还能承载多少次平均请求”，便于跨供应商比较。
- `RequiredDailyBurnUSD` 与 `Urgency` 表达“余额限期匹配”：自然消耗吃不掉限时余额时紧迫度升高；`fast` 与 `balanced` 会被加权重吸引流量，`deferred` 被排出首跳。

### 2.4 可解释余额队列（`BuildQueue`）

队列项 = 归一化结果 + 凭据/供应商/模型/优先级元数据。排序规则：

1. **优先级维度最高**：先按 `PriorityKey` 分组排序 —— `priority` 桶资格（`Priority && QuotaState ∈ {ok, ""}`）在前 → `BillingRound`（计划/免费轮在前）→ `ManualPriority` 升序 → `Tier` 升序。余额**绝不跨优先级组改变顺序**。
2. 同一优先级组内：`Exhausted` 置后 → `Penalty` 升序 → `Urgency` 降序 → `EstimatedRequests` 降序 → `CredentialID` 升序。
3. 队列只读，用于运营分析与 `/api/routing/balance-queue` 展示；不替代请求期 P2C 并发负载均衡。

---

## 三、路由接入

1. **候选富化**：`provider/client.go` 在候选加载末尾（含半开候选）执行批量查询：先按凭据 ID 列表取新余额列 + `plan_quota_windows`；再按索引表达式谓词（`CASE WHEN credential_id ~ '^[0-9]+$' THEN credential_id::bigint END = ANY($1)` ＋ `ts >= NOW() - INTERVAL '24 hours'`）对 `session_turns_hot` 做 `GROUP BY` 聚合，得到近 24h 平均请求成本与日消耗（失败 fail-open 仅告警，不阻断候选返回）。半开候选查询与正常候选同源带出 `balance_usd` 与 `plan_quota_used_percent`（2026-12-21 审计补齐），保证两路候选的 `BalanceSnapshot()` 输入一致。
2. **惩罚函数升级**：`domains/streaming/executors/router_scoring.go#balancePenaltyForCandidate` 调用 `balancenorm.Normalize/Penalty`；旧字段缺失路径保持逐字节一致。
3. **首跳份额**：`firstHopLotteryWeights` 已经使用同一惩罚函数；`fast`/紧迫 `balanced` 惩罚更低 ⇒ 份额更高；`deferred` 惩罚更高 ⇒ 份额更低；优先级分层门（`lottoLen`）不变。
4. **优先级与耗尽**：
   - `planByTier` 的 tier 分桶与 `partitionBySelectionLayer` 优先级分层语义保留。
   - 归一化 `Exhausted`（仅对有 1017 余额语义的候选计算；legacy 候选保持旧语义）的优先级候选归入兜底层 L3（与“满槽优先节点”同层），避免在常规节点可用时仍首跳撞耗尽节点；常规层内耗尽候选沉到该层尾部；有非耗尽候选时首跳抽签不抽耗尽者。
   - 真实上游返回余额/配额错误时沿用既有执行器故障转移与 `balance_floor_guard` 摘除/恢复机制，实现“余额用完自动调整到可用节点”。
5. **粘性**：不改 `prioritizeSticky` 与 `StickyLoad` 逻辑；余额只在候选评分/份额中起作用，粘性命中仍在同一请求规划后优先。
6. **可观测**：`LOAD_SCORE_V2` 日志继续输出 `balance_penalty`；新增 `balance_usable_usd`、`balance_urgency`、`balance_spend_mode` 字段便于取证。

---

## 四、租户访问套餐包（`internal/accesspackage`）

### 4.1 数据模型（migration 1017）

- `credentials` 新增：`balance_expiring_usd numeric(14,6)`、`balance_expires_at timestamptz`、`balance_period_value_usd numeric(14,6)`、`balance_spend_mode text NOT NULL DEFAULT 'balanced'`（CHECK `fast|balanced|deferred`）。
- `access_packages`：`id`, `code`(unique), `name`, `description`, `status`(`active|disabled`), `visibility`(`restricted|public`), `base_price_cents`, `currency`, `billing_period`(`monthly|quarterly|yearly|one_time`), `included_usd numeric(14,6)`, `overage_multiplier numeric(8,4) DEFAULT 1.0`, `effective_from`, `effective_to`, `created_at`, `updated_at`。
- `access_package_members`：`(package_id, member_type, member_id)` 主键；`member_type ∈ model|provider|credential`；`member_id` 分别是 `models_canonical.id` / `providers.id` / `credentials.id`（节点=凭据）。
- `access_package_grants`：`id`, `package_id`, `tenant_id`, `status`(`active|suspended|revoked`), `valid_from`, `valid_until`, `created_by`, `created_at`, `updated_at`；`UNIQUE(package_id, tenant_id)`。
- `access_package_prices`：`id`, `package_id`, `scope`(`default|model|provider|credential`), `canonical_id`, `provider_id`, `credential_id`, `price_in_per_1m`, `price_out_per_1m`, `cache_read_price_per_1m`, `cache_write_price_per_1m`, `currency`, `effective_from`, `effective_to`, `created_at`；CHECK 校验 scope 对应列非空。

### 4.2 访问判定（纯函数 `Decide`）

候选资源 = `(CanonicalID, ProviderID, CredentialID)`，活跃包 = `status='active'` 且在 `effective_from/effective_to` 窗内。

1. 找出覆盖该资源的活跃包：包成员命中 `model=canonical_id` 或 `provider=provider_id` 或 `credential=credential_id`。
2. 无覆盖包 ⇒ **允许**（未打包资源保持现状，向后兼容）。
3. 有覆盖包且其中任一是 `visibility='public'` ⇒ 允许。
4. 否则需租户对任一覆盖包存在活跃 grant（`status='active'` 且 `valid_from<=now<valid_until`）。
5. 都不满足 ⇒ **拒绝**，候选被过滤；诊断日志记录命中包 ID 与原因。

**语义**：一个资源可被多个包包含，租户只要获得其中任意一个包的授权即可访问（OR）；未被任何包纳入的资源不设限。多条规则按“覆盖包集合”判定，不做交集，避免组合爆炸。

**执行点**：`internal/accesspackage.Checker` 缓存全量快照（TTL 60s，管理端写后 `Invalidate` 立即失效并调用 `provider.InvalidateAllCandidateCache()`）。`Invalidate` 同时递增代号 `gen`；加载前捕获 `gen`、落缓存前复核，若加载期间发生失效则不发布旧快照并重试，避免竞态把管理端授权/撤销隐藏一个 TTL（2027-01-01 审计修复）。最多重试 3 次；若 3 次均与失效竞态，则把最后一次加载的快照仅返回给当前调用方而不写入缓存，下一次调用仍会重新加载。`provider.Client` 候选加载末尾调用注入的门；DB 错误 fail-open 并告警（与 `modelpolicy` 一致）。

### 4.3 统一计价策略

**解析顺序**（对某租户访问某资源的生效单价，USD / 1M tokens）：

1. **覆盖该资源**（包成员命中）且该租户可访问（granted 或 public）的活跃包中，最具体作用域的价格行：`credential` > `provider` > `model` > `default`；同作用域取 `effective_from` 最新、再取 `package_id` 最小（确定性）。包价格不得泄漏到未纳入该包成员的资源。
2. 无包价格覆盖时保留现有 offer 价（`pricing_plans` 的凭据/供应商/全局档，来自候选 SQL）。
3. 两者皆无 ⇒ 未知（不视为免费，沿用现有“未知价格=最大成本惩罚”口径）。

**套餐收费模型**：

- 订阅基础费：`base_price_cents` / `currency` / `billing_period`（按周期收取）。
- 包含额度：`included_usd`（USD 等值用量，先行抵扣）。
- 超额：`overage = max(0, listCost - remainingIncluded) * overage_multiplier`。
- 报价 `Quote(usage, resolvedPrice, terms, remainingIncludedUSD)` 返回 `ListCostUSD`、`IncludedAppliedUSD`、`OverageCostUSD`、`ChargeUSD`（不含基础费）；`remainingIncludedUSD` 始终夹紧到 `[0, includedUSD]`（`included_usd=0` 时不抵扣，2027-01-01 审计修复）。
- **与现有计费边界**：本轮把套餐价回写到候选 `PriceInPer1M/PriceOutPer1M/...`（用于路由成本维度和 `request_logs.cost_usd` 计算）；MaaS 积分扣减主链路仍走既有 `model_credit_rates` + `maas_settings`，后续通过 `cents_per_credit` 把 `ChargeUSD` 换算为 credits 接入扣减（需单独迁移/灰度，避免双重计费；本档登记为下一步）。
- **计费边界复核（2027-01-01）**：确认钱包扣减的唯一来源是 `model_credit_rates`：`CalculateCredits` 与 `chargeTokensWithMultiplier` 都经 `modelRateValues`（SQL `LEFT JOIN model_credit_rates`）取费率，`CalculateCreditsInput`/`TokenUsage` 不含任何价格字段。套餐价只进入 `AssignRequestCost` → `request_logs.cost_usd`；`Quote` 目前没有生产调用方，因此不存在「套餐 Quote + model_credit_rates」双重扣费。接入套餐扣费时必须同时摘掉同一请求的 `model_credit_rates` 扣减。边界由 `internal/accesspackage/billing_boundary_test.go` 守卫（`Quote` 生产调用方为 0、`maas/` 与 `domains/streaming/` 不导入 `internal/accesspackage`、费率来源 SQL 与请求成本取值点断言）。

### 4.4 管理 API（super_admin）

- `GET/POST /api/admin/access-packages`
- `GET/PATCH/DELETE /api/admin/access-packages/{id}`
- `POST/DELETE /api/admin/access-packages/{id}/members`
- `POST/DELETE /api/admin/access-packages/{id}/grants`
- `GET/POST /api/admin/access-packages/{id}/prices`
- `GET /api/admin/access-packages/effective?tenant_id=&canonical_id=&provider_id=&credential_id=`（返回访问判定 + 生效单价 + 命中包）
- 写操作后：`Checker.Invalidate()` + `provider.InvalidateAllCandidateCache()`。

### 4.5 凭据余额配置 API 与路由队列

- 扩展 `PATCH /api/providers/{pid}/credentials/{cid}`：`balance_spend_mode`、`balance_expiring_usd`、`balance_expires_at`、`balance_period_value_usd`；校验范围与一致性（限时 ≤ 总额，当同时给出时）。
- 扩展凭据列表返回上述字段。
- 新增 `GET /api/routing/balance-queue`（admin 鉴权）：按优先级组返回归一化余额、预计请求数、紧迫度、建议消耗类型、路由惩罚与同组排序。供应商展示名取 `COALESCE(NULLIF(p.display_name,''), p.code, '')`（`providers` 表无 `name` 列；2026-12-21 211 真机 500 根修）。

---

## 五、模拟推演（实现为可执行测试）

### 场景 1：限时余额 vs 永久余额（同级同优先级）

- A：`balance_usd=20`，`expiring=15`，2 天后到期，日消耗 $1，平均请求成本 $0.05，`balanced`。自然消耗 2 天仅 $2 ⇒ 缺口 $13 ⇒ `urgency=13/15≈0.867`，`usable=20`，`estimatedRequests=400`，`requiredDailyBurn=7.5`/天。
- B：`balance_usd=30`，无限时，日消耗 $1，`balanced`：`urgency=0`，`risk=max(0,1-30/5)=0`，`penalty=0`。
- A 的 `risk=0`，`penalty = 0 - 0.20*0.867 = -0.173`（落在 `[-0.25,1]` 内，不再夹到 0），而 B 为 `balanced` 0 ⇒ A 在首跳抽签份额与队列中都排在 B 之前（`w = Weight*(1-0.9*p)` 对负 p 自然放大份额，上限约 1.225×）。若 A 设为 `fast`：`penalty = 0 - 0.25*0.867 = -0.217`，优先幅度更大。为使差异更直观，测试也断言 `risk=0.8` 时 A 显著低于 B。队列中同组内更靠前；优先级更高的组仍整体在更前。

### 场景 2：百分比周期计划

- 凭据：`billing_mode=token_plan`，`plan_quota_windows=[{window:"5h",used_percent:80,reset_at:now+5h}]`，`balance_period_value_usd=50`，平均请求成本 $0.05。
- `remainingFraction=0.2` ⇒ `PlanRemainingUSD=10`，`usable=10`，`estimatedRequests=200`；`days≈0.208`，`requiredDailyBurn≈48/天`；无自然消耗时 `urgency=clamp(1-0.208/7)=0.970`；`deferred` 惩罚高、`fast/balanced` 被提前；到期窗口重置后剩余恢复到 100%，紧迫度归零。

### 场景 3：消耗类型与优先级边界

- 同优先级三凭据：`fast`（余额 $20，限时 $10 今日到期）、`balanced`（$20）、`deferred`（$20）。自然消耗低 ⇒ 惩罚顺序 `fast < balanced < deferred`，队列与首跳份额同向倾斜。
- 把某 `fast` 凭据设为 `priority=true`，另一 `deferred` 设为普通：优先级组仍整体在前（即使 `deferred` 的余额更充裕），证明“优先级维度最高、同级内排序”。

### 场景 4：余额耗尽自动切换

- 请求候选列表 `[A(priority, balanced, usable=0), B(标准, balanced, usable=10)]`：
  - 归一化后 A 为 `Exhausted` ⇒ 归入兜底层/沉底；首跳选 B。
  - 若 A 仍在 `L1` 但上游实际返回余额耗尽错误，执行器故障转移尝试 B；DB 状态由既有 `balance_floor_guard`/配额状态机摘除 A，后续请求直接从 B 路由。

### 场景 5：访问套餐与统一计价

- 包 P1（restricted）：成员 model=canonical(100)、provider=7；`included_usd=5`，`overage_multiplier=1.5`，`base_price_cents=9900`。价格行：model 作用域 `in=2 USD/1M, out=8 USD/1M`；provider 作用域 `in=3, out=10`。
  - 租户 T1 有 P1 有效 grant：候选允许；生效价取更具体的 provider 作用域（in=3,out=10）；用量 2M input + 0.5M output ⇒ list=$6+$5=$11，扣除 included $5 ⇒ 超额 $6 × 1.5 = $9。
  - 租户 T2 无 grant：该模型/供应商/凭据候选全部被过滤；未打包的其它资源不受影响。
  - grant 过期（`valid_until < now`）⇒ 同 T2 被拒。
  - public 包 ⇒ 所有租户可用，无需 grant。
  - 多个覆盖包时：租户获得任一包即允许；价格取“**覆盖该资源的**可访问包中最具体作用域”，同作用域取 effective_from 最新；包 `default` 价不泄漏到未纳入成员的资源。

### 场景 6：旧字段兼容

- 仅 `BalanceUSD=1, BillingMode=per_token`、无新字段：惩罚仍为 `1 - 1/5 = 0.8`；`BalanceUSD=0` 仍为 `1.0`；Round 1 仍为 `0` —— 保证既有测试与灰度前行为不变。

---

## 六、迁移与交付

- 新迁移：`sql/migrations/startup/1017_balance_routing_and_access_packages.sql`（幂等：`ADD COLUMN IF NOT EXISTS`、`CREATE TABLE IF NOT EXISTS`、约束 DO 块幂等）及 `.down.sql`。
- 按 4 位迁移四条投递面补齐：`scripts/apply-db-revision-sequence.sh` 的 `files=()` + 探测、安装器 `embeddata` 副本 + `go:embed` + `embeddedSQLFiles` + `StartupFiles`、`sql/schema/installed_startup_migrations.tsv`、`sql/schema/startup_migration_nonplain.tsv`，并按生成器更新 `migration_sha_ledger.tsv`。
- 测试面：`internal/balancenorm`、`internal/accesspackage`、`domains/streaming/executors`（新惩罚/分层/首跳）、`provider`（富化解析 help）、`admin`（凭据字段/队列/套餐 API 单测）、迁移幂等/夹具测试。
- 门禁：`go build ./...`、相关包测试、迁移投递门、文档台账门按脚本复核。

## 七、边界与风险

1. 余额数据新鲜度依赖现有探测（`balance_floor_guard`/`credential_probe_v2` 写 `balance_usd`）；限时余额与到期时间目前由管理端/后续供应商解析写入，旧探测不会自动拆分限时部分（需后续按供应商扩展解析）。
2. 平均请求成本取近 24h `session_turns_hot` 正值 `cost_usd`；未计价模型可能无数据，回落默认 $0.02，并在结果里体现 `AvgRequestCostUSD` 来源（文档说明；不改变 fail-open）。
3. 百分比计划的名义价值 `balance_period_value_usd` 是折算锚点；未配置时无法得到可比金额，归一化 `Known=false` 保持 fail-open，不伪造余额。
4. 包访问门 fail-open（DB 异常不造成全站不可用），与既有 `modelpolicy` 一致；管理端写失败不影响读缓存直到 TTL。
5. 套餐定价目前作用于候选价格/成本口径与报价，不改写 MaaS 钱包扣减；后续以 `cents_per_credit` 换算接入需单独评审，避免与现行 `model_credit_rates` 双重计费。

## 八、审计修订记录

- **2026-12-21 12h 审计（F9/F10）**：新公式门控拆为 `HasBalanceSemantics()`（24h 花费统计只作输入不切公式）；计划名义值不得回退 `TotalUSD`；`TotalUSD=NaN/Inf` 视为未知 fail-open。
- **2026-12-21 真机修复**：`/api/routing/balance-queue` 供应商展示名改 `providers.display_name`/`code`（原 `p.name` 列不存在导致 500）。
- **2026-12-21 首次提交（`d77aedc2e6`）前修复**：`ResolvePrice` 仅从覆盖该资源的活跃套餐解析价格（防 `default` 价泄漏）；半开候选查询补带 `balance_usd` 与 `plan_quota_used_percent`。
- **2027-01-01 批判式审计**：
  1. `Checker.Invalidate` 增加代号 `gen`，并发加载与失效竞态时丢弃旧快照并重试（防止授权/撤销被缓存延迟一个 TTL）；
  2. 套餐 PATCH 用复合后状态校验 `effective_to > effective_from`（原先仅 create 校验，且 update 未校验两者一起给出）；
  3. `Quote` 将 `remainingIncludedUSD` 始终夹紧到 `[0, includedUSD]`（`included_usd=0` 不再误抵扣）；
  4. 凭据 PATCH 清除 `balance_expiring_usd` 时同步清除 `balance_expires_at`（除非同请求显式给出新值），避免残留到期时间让 legacy 凭据继续命中新公式门控；
  5. 修复主干合并带入的 `cmd/gateway/tenant_budget_alert_wiring.go` 未使用 `time` 导入（编译阻断）。
- **未执行**：211 真机部署与生产迁移 1017 验证（部署属于生产变更，需显式授权，本轮未执行）；MaaS 钱包扣减接入仍为后续独立迭代项（2027-01-01 已完成计费边界复核：钱包扣减仅来自 `model_credit_rates`，套餐 `Quote` 无生产调用方，不存在双重扣费，见 §4.3 与 `internal/accesspackage/billing_boundary_test.go`）。
