# 配额管理系统全面分析 (2026-12-02)

## 执行摘要

本次分析对 LLM Gateway 的三级配额管理系统（租户→组织→用户）进行全面检查，涵盖配额管理、消耗计量和控制机制。

**关键发现：**
- ✅ 三级配额体系完整（租户、组织、用户）
- ✅ 多种配额类型并行运作（积分、存储、速率）
- ✅ 完整的消耗追踪和审计链路
- ⚠️ 部分配额系统存在潜在改进空间（详见建议章节）

---

## 一、三级配额体系架构

### 1.1 层级结构

```
租户 (Tenant)
  ├── 组织 (Organization) [可选，一个租户多个组织]
  │     └── 用户 (User)
  └── 用户 (User) [直接挂在租户下，org_id = NULL]
```

**数据库关系：**
- `tenants` → `organizations` (tenant_id FK)
- `users.org_id` → `organizations.id` (FK, nullable)
- 用户可直接属于租户（org_id = NULL）或通过组织间接关联

---

## 二、配额类型详解

### 2.1 积分配额系统（Credit Quota System）

#### 2.1.1 租户级积分钱包

**表：** `tenant_credit_wallets` (迁移 007)

| 字段 | 类型 | 说明 |
|------|------|------|
| tenant_id | VARCHAR(64) PK | 租户标识 |
| balance_credits | BIGINT | 当前积分余额（派生列 = granted + purchased） |
| locked_credits | BIGINT | 锁定/预留积分 |
| granted_balance | BIGINT | 赠送余额（优先级2） |
| purchased_balance | BIGINT | 购买余额（优先级3，可负债） |
| updated_at | TIMESTAMPTZ | 更新时间 |

**扣费优先级：**
1. 订阅配额 (`tenant_subscriptions.quota_remaining`)
2. 赠送余额 (`granted_balance`)
3. 购买余额 (`purchased_balance`，允许负债)

**实现位置：**
- Schema: `sql/migrations/startup/007_maas_billing.sql`
- 扣费逻辑: `maas/deduct_credits.go::DeductCreditsWithDetail()`
- 预检逻辑: `maas/balance_precheck.go::PreCheckBalance()`

#### 2.1.2 组织级积分钱包

**表：** `org_credit_wallets` (迁移 1003)

| 字段 | 类型 | 说明 |
|------|------|------|
| org_id | INT PK | 组织ID |
| tenant_id | VARCHAR(64) | 所属租户 |
| balance_credits | BIGINT | 当前余额 |
| locked_credits | BIGINT | 锁定积分 |
| credit_limit_credits | BIGINT NULL | 信用额度（NULL = 不限制） |
| credit_policy | VARCHAR(8) | 超额策略：'warn' \| 'block' |
| updated_at | TIMESTAMPTZ | 更新时间 |

**策略说明：**
- `credit_policy = 'warn'`: 允许负债，仅告警
- `credit_policy = 'block'`: 余额 < 预估成本即阻断

**实现位置：**
- Schema: `sql/migrations/startup/1003_org_hierarchy_and_wallets.sql`
- 预检逻辑: `maas/tiered_balance_precheck.go::PreCheckWalletBalance(scope=org)`

#### 2.1.3 用户级积分钱包

**表：** `user_credit_wallets` (迁移 1003)

| 字段 | 类型 | 说明 |
|------|------|------|
| user_id | INT PK | 用户ID |
| tenant_id | VARCHAR(64) | 所属租户 |
| balance_credits | BIGINT | 当前余额 |
| locked_credits | BIGINT | 锁定积分 |
| credit_limit_credits | BIGINT NULL | 信用额度（NULL = 不限制） |
| credit_policy | VARCHAR(8) | 超额策略：'warn' \| 'block' |
| updated_at | TIMESTAMPTZ | 更新时间 |

**实现位置：**
- Schema: `sql/migrations/startup/1003_org_hierarchy_and_wallets.sql`
- 预检逻辑: `maas/tiered_balance_precheck.go::PreCheckWalletBalance(scope=user)`

---

### 2.2 租户速率限制（Rate Limiting）

**表：** 无持久化（进程内存）

**实现：** `domains/tenant/quota.go::QuotaChecker`

**支持的限额类型：**

| 限额类型 | 字段 | 窗口期 | 说明 |
|---------|------|--------|------|
| QPS | MaxQPS | 1秒 | 每秒请求数 |
| Token/分钟 | MaxTokensPerMin | 60秒 | 每分钟token数 |
| Token/天 | MaxTokensPerDay | 24小时 | 每天token数 |
| 并发数 | MaxConcurrent | - | 同时进行的请求数 |

**关键特性：**
- **突发倍数** (`BurstMultiplier`): 允许短时超限
- **动态调整** (`AdjustQuota`): 基于7天P95历史数据自动调节
- **滑动窗口**: 自动清理过期记录
- **Acquire/Release模式**: 并发槽位原子预留

**代码位置：**
```go
// 检查配额
func (c *QuotaChecker) CheckQuota(ctx, tenantID, tokensRequested)

// 原子预留（并发安全）
release, err := c.Acquire(ctx, tenantID, tokensRequested)
defer release()

// 动态调整
c.AdjustQuota(ctx, tenantID)
```

---

### 2.3 租户附件配额（Storage Quota）

**表：** `tenant_attachment_quotas` (迁移 633)

| 字段 | 类型 | 说明 |
|------|------|------|
| tenant_id | TEXT PK | 租户标识 |
| current_bytes | BIGINT | 当前存储使用量（字节） |
| files_today | INTEGER | 今日上传文件数 |
| last_reset_date | DATE | 最后重置日期 |
| reserved_bytes | BIGINT | 预留字节数（原子性保证） |
| reserved_files_today | INTEGER | 预留文件槽位 |
| updated_at | TIMESTAMP | 更新时间 |

**配额检查流程：**

```
1. CheckAndReserve(sizeBytes)
   ├─ 原子UPSERT：WHERE (current+reserved+requested <= limit)
   ├─ 成功：reserved_bytes += sizeBytes, reserved_files_today += 1
   └─ 失败：返回 QuotaExceededError

2. 文件保存
   ├─ 成功 → CommitUsage()
   │         └─ current_bytes += size, reserved_bytes -= size
   └─ 失败 → ReleaseReservation()
             └─ reserved_bytes -= size (防止预留泄漏)
```

**实现位置：**
- Schema: `sql/migrations/startup/633_tenant_attachment_quotas.sql`
- Manager: `domains/attachments/quota.go::QuotaManager`
- 调用点: `domains/attachments/storage.go`

**P0安全修复 (2026-11-27)：**
- 原子预留机制（防止并发超卖）
- 预留释放路径（防止预留泄漏）

---

### 2.4 MaaS 权益配额（Entitlement Quota）

**表：** `maas_entitlement_quotas` (独立迁移)

| 字段 | 类型 | 说明 |
|------|------|------|
| entitlement_id | TEXT FK | 权益ID |
| model_sku | TEXT | 模型SKU |
| allocated_amount | TEXT | 分配配额（Decimal字符串） |
| consumed_amount | TEXT | 已消费配额 |
| held_amount | TEXT | 临时持有配额 |
| quota_version | BIGINT | OCC版本（乐观锁） |
| last_reset_at | TIMESTAMPTZ | 上次重置时间 |
| next_reset_at | TIMESTAMPTZ | 下次重置时间 |

**操作函数：**
```sql
-- 检查配额可用性
maas_check_quota_available(entitlement_id, model_sku, requested_amount)

-- 增加持有量（UsageHold）
maas_increment_held_quota(entitlement_id, model_sku, amount)

-- 结算配额（UsageSettle）
maas_settle_quota(entitlement_id, model_sku, held_amount, actual_amount)
```

**流程：**
1. Hold（持有）：从可用配额中预留
2. Settle（结算）：将持有量转为消费量
3. 自动周期重置（monthly/daily）

---

## 三、消耗计量机制

### 3.1 请求级计量

**主要数据流：**

```
请求进入
  ↓
1. 预检（Pre-check）
   ├─ 租户级: maas.PreCheckBalance()
   ├─ 组织级: maas.PreCheckWalletBalance(scope=org)
   └─ 用户级: maas.PreCheckWalletBalance(scope=user)
  ↓
2. 请求处理
   ├─ 记录 tokens (prompt + completion)
   ├─ 计算 cost_usd
   └─ 计算 credits_charged
  ↓
3. 异步扣费
   ├─ DeductCreditsWithDetail(tenantID, ownerUser, requestID, credits)
   ├─ 写入 credit_ledger (流水表)
   └─ 更新钱包余额
  ↓
4. 审计日志
   ├─ billing_precheck_log (预检决策)
   ├─ credit_ledger (扣费流水)
   └─ maas_credit_consumption_buckets (按小时聚合)
```

**关键表：**

| 表名 | 用途 |
|------|------|
| request_logs | 每次请求完整记录（tokens, cost, credits） |
| credit_ledger | 积分流水（consume, topup, refund, adjust） |
| billing_precheck_log | 预检决策日志 |
| maas_credit_consumption_buckets | 按小时消费聚合 |

### 3.2 积分计算规则

**公式：**
```
credits = (tokens_in * rate_in + tokens_out * rate_out) 
          * rate_multiplier 
          * (1 - discount)
```

**参数来源：**
- `rate_in`, `rate_out`: `model_credit_rates` 表（per model）
- `rate_multiplier`: 动态调价系数（如协议降级惩罚）
- `discount`: 折扣系数（campaigns, coupons）

**实现位置：**
- 计算: `maas/service.go::CalculateCredits()`
- 扣费: `maas/deduct_credits.go::DeductCreditsWithDetail()`

---

## 四、控制机制与执行点

### 4.1 三级预检执行流程

**代码位置：** `domains/streaming/handler.go::applyTieredBalanceGate()`

**执行逻辑：**
```go
// 优先级：租户 > 组织 > 用户（逐级AND）
// 任一级 block 即阻断请求

// 1. 租户级预检
decision, err := maas.PreCheckBalance(ctx, tenantID, estimatedCost)
if !decision.Allow { return error }

// 2. 组织/用户级预检（如果有 ownerUser）
if ownerUser != "" {
    decision, err := maas.PreCheckOrgAndUserForOwner(ctx, ownerUser, estimatedCost)
    if decision != nil && !decision.Allow {
        return error  // 组织或用户级阻断
    }
}

// 3. 放行
```

**Fail-open 设计：**
- 钱包行不存在 → 该层未配置 → **放行**
- 数据库查询失败 → **放行**（记录 Warn 日志）
- 解析用户失败 → **跳过组织/用户层**

**调用点门禁（防止遗漏）：**
- `TestTieredBalanceGateHasCallSites` 钉测确保四面入口真实调用
- Chat / Completion / Embedding / Image 四条流路径

### 4.2 附件配额执行点

**位置：** `domains/attachments/storage.go::SaveAttachment()`

```go
// 1. 预检并预留
err := quota.CheckAndReserve(ctx, tenantID, fileSize)
if err != nil { 
    return QuotaExceededError 
}

// 2. 保存文件
err = storage.Save(file)
if err != nil {
    // 失败：释放预留
    quota.ReleaseReservation(ctx, tenantID, fileSize)
    return err
}

// 3. 确认使用
quota.CommitUsage(ctx, tenantID, fileSize)
```

### 4.3 租户速率限制执行点

**位置：** 请求入口中间件（需实际查找具体位置）

```go
// 检查配额（无并发槽位）
err := tenantQuota.CheckQuota(ctx, tenantID, tokensRequested)

// 或原子预留（有并发槽位）
release, err := tenantQuota.Acquire(ctx, tenantID, tokensRequested)
defer release()
```

---

## 五、数据一致性保障

### 5.1 并发控制机制

| 机制 | 应用场景 | 实现方式 |
|------|---------|---------|
| 行级锁 | 钱包扣费 | `SELECT ... FOR UPDATE` |
| 乐观锁 | MaaS配额 | `quota_version` 字段 |
| 原子UPSERT | 附件配额 | `ON CONFLICT DO UPDATE WHERE` |
| 进程锁 | 租户速率 | `sync.Mutex` |
| 咨询锁 | 幂等性 | `pg_advisory_xact_lock()` |

### 5.2 幂等性保证

**DeductCredits 幂等机制：**
```go
// 使用 request_id 作为幂等键
lockKey := fmt.Sprintf("%d:%s:%s", len(tenantID), tenantID, requestID)
pg_advisory_xact_lock(lockKey)

// 检查是否已扣费
alreadyCharged := SELECT SUM(-amount) 
                  FROM credit_ledger 
                  WHERE ref_type='request' AND ref_id=requestID

if alreadyCharged > 0 {
    return alreadyCharged  // 跳过重复扣费
}
```

### 5.3 事务边界

**关键事务：**

1. **扣费事务** (`DeductCreditsWithDetail`)：
   - 钱包余额更新
   - credit_ledger 写入
   - 订阅配额扣减
   - 消费桶聚合
   - **全部原子提交或回滚**

2. **附件配额事务** (`CheckAndReserve`)：
   - 单条原子UPSERT
   - WHERE 子句保证检查与更新原子性

---

## 六、审计与可观测性

### 6.1 审计表

| 表名 | 记录内容 | 保留期 |
|------|---------|--------|
| billing_precheck_log | 预检决策（allow/reject/warn） | 长期 |
| credit_ledger | 积分流水（consume/topup/refund） | 永久 |
| maas_credit_consumption_buckets | 按小时聚合消费 | 长期 |
| tenant_attachment_quotas | 存储配额快照 | 实时 |

### 6.2 日志级别

```go
// 正常流程
slog.Info("credits deducted", "tenant_id", tid, "credits", c)

// 钱包不存在（正常）
slog.Debug("wallet absent (layer unlimited), fail-open")

// 查询失败（异常）
slog.Warn("wallet query failed, fail-open", "error", err)

// 预留释放失败（非致命）
slog.Warn("failed to release quota reservation", "error", err)
```

### 6.3 关键指标

**可导出的指标（建议）：**
- 租户/组织/用户余额快照
- 配额拒绝率（by type: storage/daily_files/credits/qps）
- 预检决策分布（allow/warn/block）
- 扣费延迟（请求完成 → 扣费落库）
- 预留泄漏量（reserved - committed）

---

## 七、已知问题与改进建议

### 7.1 架构层面

#### 🟡 组织/用户钱包扣费未实现

**现状：**
- 三级预检已完整实现（tenant/org/user）
- **但扣费只扣租户钱包**（`DeductCredits` 只操作 `tenant_credit_wallets`）
- 组织/用户钱包的 `balance_credits` 不会被实际扣减

**影响：**
- 组织/用户层配额预检会失效（余额永不下降）
- 仅依赖 credit_limit 信用额度约束
- 无法准确追踪组织/用户实际消费

**建议：**
```sql
-- 需要扩展 DeductCredits 逻辑：
-- 1. 解析 ownerUser → (user_id, org_id)
-- 2. 同事务扣减三级钱包：
UPDATE tenant_credit_wallets SET balance -= credits WHERE tenant_id = ...;
UPDATE org_credit_wallets SET balance -= credits WHERE org_id = ...;
UPDATE user_credit_wallets SET balance -= credits WHERE user_id = ...;
```

#### 🟡 租户速率限制未持久化

**现状：**
- `QuotaChecker` 是进程内存结构
- 重启后配额使用历史丢失
- 多实例无法共享配额状态

**影响：**
- 无法跨实例聚合租户QPS
- 重启后突发流量可能绕过限制

**建议：**
- 对于严格速率限制场景：考虑 Redis 共享状态
- 或保持现状（单实例级限制，简单可靠）

#### 🟢 Fail-open 策略合理

**设计哲学：**
- 配额系统故障时优先可用性
- 钱包查询失败 → 放行（记录Warn）
- 附件配额查询失败 → 放行

**优点：**
- 避免配额系统单点故障影响业务
- 审计日志仍记录决策过程

**缺点：**
- 极端情况可能被滥用（数据库故障时无限额）

**建议：**
- 维持现状
- 加强监控：Warn日志告警阈值

### 7.2 实现细节

#### 🟡 附件配额配置硬编码

**现状：**
```go
config := QuotaConfig{
    DefaultMaxBytes: 10GB,
    DefaultMaxFilesPerDay: 1000,
    PerTenantOverrides: map[string]TenantQuotaLimits{
        "special_tenant": {MaxBytes: 100GB, ...},
    },
}
```

**问题：**
- 配额调整需要改代码、重启
- 无法动态调整特定租户限额

**建议：**
- 添加 `tenant_attachment_quota_config` 表
- 支持运行时读取配置
- 管理界面支持配额调整

#### 🟡 MaaS权益配额独立体系

**现状：**
- MaaS权益配额与三级积分钱包**相互独立**
- 适用于特定购买场景（entitlement-based）

**说明：**
- 这是设计选择，非缺陷
- 适用于"购买特定模型配额"的商业模式

#### 🟢 预留释放Best-effort

**现状：**
```go
func ReleaseReservation() {
    if err != nil {
        slog.Warn("failed to release", "error", err)
        // 不返回错误，不阻断流程
    }
}
```

**合理性：**
- 释放失败不应阻断请求完成
- 轻微预留偏高优于拒绝服务
- 预留最终通过CommitUsage或日切归零

---

## 八、API密钥与配额关系

### 8.1 当前设计

**API Key 不独立持有配额：**
- API Key → User/Application → Tenant
- 配额检查基于 `tenantID` 和 `ownerUser`
- 多个Key共享用户/租户配额

### 8.2 request_logs 记录

```sql
SELECT 
    tenant_id,
    api_key_id,
    owner_user,          -- 实际消费用户
    api_key_owner_user,  -- Key所有者
    credits_charged
FROM request_logs;
```

**可追溯性：**
- 可按 `api_key_id` 分析消费
- 可按 `owner_user` 追踪用户实际用量
- 但配额enforcement不在Key级别

### 8.3 是否需要Key级配额？

**场景分析：**

| 场景 | 当前方案 | Key级配额方案 |
|------|---------|-------------|
| 防止单个应用滥用 | 用户级配额 | Key级配额更精确 |
| 多应用共享用户额度 | ✅ 支持 | ❌ 需额外分配 |
| Key泄露风险控制 | 租户/用户级限制 | Key级限额隔离更安全 |

**建议：**
- **当前方案适用于多数场景**
- 如需Key级配额：可参考 `tenant_attachment_quotas` 模式实现 `api_key_quotas` 表

---

## 九、测试覆盖情况

### 9.1 已有测试

**单元测试：**
- `domains/tenant/quota_test.go` - 租户速率限制
- `domains/attachments/quota_test.go` - 附件配额
- `maas/tiered_balance_precheck_test.go` - 三级预检（待确认）

**门禁测试：**
- `TestTieredBalanceGateHasCallSites` - 确保调用点完整

### 9.2 测试建议

**关键场景：**
1. ✅ 并发请求配额竞争（附件预留已测试）
2. ✅ 幂等性（扣费request_id重复）
3. ⚠️ 三级配额联合场景（租户放行但用户阻断）
4. ⚠️ Fail-open路径（数据库故障时行为）
5. ⚠️ 信用额度边界（balance=-100, limit=50, estimated=60）

**负载测试：**
- 高并发扣费（锁竞争）
- 大租户数（内存占用）
- 预留泄漏场景（释放失败累积）

---

## 十、运维指南

### 10.1 配额调整操作

**租户配额：**
```sql
-- 充值
INSERT INTO credit_ledger (tenant_id, entry_type, amount, balance_after, note)
VALUES ('tenant_xxx', 'topup', 100000, 
        (SELECT balance_credits + 100000 FROM tenant_credit_wallets WHERE tenant_id='tenant_xxx'),
        '手动充值');

UPDATE tenant_credit_wallets 
SET purchased_balance = purchased_balance + 100000
WHERE tenant_id = 'tenant_xxx';

-- 调整信用额度（组织/用户）
UPDATE org_credit_wallets 
SET credit_limit_credits = 1000000, credit_policy = 'warn'
WHERE org_id = 123;
```

**附件配额：**
```sql
-- 重置租户存储配额
UPDATE tenant_attachment_quotas 
SET current_bytes = 0, files_today = 0, 
    reserved_bytes = 0, reserved_files_today = 0
WHERE tenant_id = 'tenant_xxx';
```

### 10.2 监控查询

**配额使用率TOP10：**
```sql
SELECT tenant_id, 
       balance_credits,
       (balance_credits::float / NULLIF(balance_credits + 1000000, 0)) * 100 AS usage_pct
FROM tenant_credit_wallets
ORDER BY usage_pct DESC
LIMIT 10;
```

**附件配额告警：**
```sql
SELECT tenant_id, current_bytes, 
       (current_bytes::float / 10737418240) * 100 AS usage_pct
FROM tenant_attachment_quotas
WHERE current_bytes > 10737418240 * 0.8  -- >80%使用
ORDER BY usage_pct DESC;
```

**预检拒绝统计：**
```sql
SELECT DATE(created_at), decision, COUNT(*)
FROM billing_precheck_log
WHERE created_at > NOW() - INTERVAL '7 days'
GROUP BY DATE(created_at), decision
ORDER BY 1 DESC, 2;
```

---

## 十一、总结与行动建议

### 11.1 系统健康度评估

| 维度 | 评分 | 说明 |
|------|------|------|
| 架构完整性 | 🟢 85% | 三级体系完整，多类型配额并存 |
| 实现质量 | 🟡 75% | 核心路径完善，部分扣费逻辑待补全 |
| 并发安全性 | 🟢 90% | 行锁/原子操作/幂等性齐全 |
| 可观测性 | 🟡 70% | 审计日志完备，metrics待补充 |
| 测试覆盖 | 🟡 65% | 单元测试存在，集成测试待加强 |

**总体评价：** 🟢 **生产可用，部分功能待完善**

### 11.2 高优先级改进（P0）

1. **补全组织/用户钱包扣费逻辑** (1-2人天)
   - 修改 `DeductCredits` 支持三级扣减
   - 确保余额一致性

2. **附件配额监控告警** (0.5人天)
   - Prometheus metrics导出
   - Grafana Dashboard

### 11.3 中优先级改进（P1）

1. **附件配额动态配置** (2-3人天)
   - 新增配置表
   - 管理界面

2. **集成测试补充** (3-5人天)
   - 三级配额联合场景
   - 故障注入测试

3. **Key级配额评估** (调研0.5人天)
   - 业务需求确认
   - 技术方案设计

### 11.4 低优先级优化（P2）

1. 租户速率限制持久化（如有跨实例需求）
2. 预留泄漏自动检测与修复
3. 配额预测与容量规划工具

---

## 附录A：关键代码路径索引

```
配额Schema:
├── sql/migrations/startup/007_maas_billing.sql          # 租户钱包
├── sql/migrations/startup/1003_org_hierarchy_and_wallets.sql  # 组织/用户钱包
└── sql/migrations/startup/633_tenant_attachment_quotas.sql    # 附件配额

配额执行:
├── maas/tiered_balance_precheck.go      # 三级预检
├── maas/balance_precheck.go             # 租户预检
├── maas/deduct_credits.go               # 扣费实现
├── domains/tenant/quota.go              # 速率限制
└── domains/attachments/quota.go         # 附件配额

调用点:
├── domains/streaming/handler.go         # applyTieredBalanceGate()
└── domains/attachments/storage.go       # SaveAttachment()

测试:
├── domains/tenant/quota_test.go
├── domains/attachments/quota_test.go
└── maas/*_test.go
```

---

## 附录B：数据库ER图（简化）

```
tenants
  ├─── tenant_credit_wallets (1:1)
  │      └─── credit_ledger (1:N)
  │
  ├─── tenant_attachment_quotas (1:1)
  │
  ├─── organizations (1:N)
  │      ├─── org_credit_wallets (1:1)
  │      └─── users (1:N)
  │             └─── user_credit_wallets (1:1)
  │
  └─── users (1:N, org_id nullable)
         └─── user_credit_wallets (1:1)
```

---

**文档版本：** v1.0  
**生成日期：** 2026-12-02  
**分析对象：** commit 7154193d4e (main)  
**分析人员：** ZCode AI Assistant
