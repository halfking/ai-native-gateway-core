# 套餐系统架构设计文档

**日期**: 2026-12-06  
**版本**: v1.0  
**状态**: 设计提案

## 一、核心问题与解决方案

### 1.1 用户需求（原文）
> 如果我们的用户或组织配额是按月度发放的，这个时候是否要抽像成不同的套餐，如tokenplan或api两种类型，tokenplan每月定期配额，每5小时限额，每周限额，而api则是当前的逐请求积分扣减。

### 1.2 现状分析

**已有实现**：
- ✅ 三种计费引擎：`pay_as_you_go`、`token_plan`、`booster_pack`
- ✅ 窗口限额机制：`five_hour`、`weekly`、`monthly`（已在 L310 轮交付）
- ✅ 超额处理策略：`warn`（警告）、`block`（阻断）
- ✅ 三级配额架构：tenant → org → user

**架构缺陷**：
- ❌ **没有"套餐产品"抽象**：每个租户的 `billing_configs` 都是独立的 JSONB，无法复用
- ❌ **没有标准化的套餐模板**：无法快速配置"基础版"、"专业版"、"企业版"
- ❌ **计费类型不清晰**：`billing_mode` 是引擎标识，不是用户理解的"套餐类型"

### 1.3 解决方案

**新增套餐抽象层**：
```
用户视角的"套餐类型" (plan_type)
    ↓
技术实现的"计费引擎" (billing_mode)
    ↓
具体的引擎配置 (engine_config)
```

**两种套餐类型**：

| 套餐类型 | 用户理解 | 技术实现 | 月费 | 月配额 | 超额处理 | 窗口限额 |
|---------|---------|---------|------|--------|---------|---------|
| **tokenplan** | 包月套餐 | `token_plan` | ✅ 固定月费 | ✅ 有配额 | ✅ 超额计费 | ✅ 防突发 |
| **api** | 按量付费 | `pay_as_you_go` | ❌ 无月费 | ❌ 不限配额 | ✅ 实时扣费 | ✅ 防滥用 |

---

## 二、数据库设计

### 2.1 subscription_plans 表（套餐模板）

```sql
CREATE TABLE subscription_plans (
    id BIGSERIAL PRIMARY KEY,
    plan_code VARCHAR(64) UNIQUE NOT NULL,      -- 'basic-tokenplan', 'pro-tokenplan', 'payg-api'
    plan_type VARCHAR(32) NOT NULL              -- 'tokenplan' | 'api'
        CHECK (plan_type IN ('tokenplan', 'api')),
    
    -- 展示信息
    display_name JSONB NOT NULL,                -- {"zh": "基础版", "en": "Basic Plan"}
    description JSONB,
    features JSONB,                             -- ["feature1", "feature2"]
    
    -- 计费配置
    billing_mode VARCHAR(32) NOT NULL,          -- 底层引擎：'pay_as_you_go' | 'token_plan'
    base_price_cents BIGINT NOT NULL DEFAULT 0, -- 月费（分）
    currency VARCHAR(8) DEFAULT 'CNY',
    
    -- tokenplan 专用
    monthly_quota BIGINT,                       -- 月配额（tokens/credits）
    overage_rate_cents BIGINT,                  -- 超额费率（分/单位）
    
    -- 窗口限额（所有类型通用）
    window_quotas JSONB,                        -- {"five_hour": {"limit": 100000, "policy": "warn"}, ...}
    
    -- 管理字段
    is_active BOOLEAN DEFAULT true,
    is_featured BOOLEAN DEFAULT false,
    display_order INT DEFAULT 0,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    updated_at TIMESTAMPTZ DEFAULT NOW()
);
```

### 2.2 billing_configs 表改造

```sql
-- 新增字段
ALTER TABLE billing_configs 
ADD COLUMN subscription_plan_id BIGINT REFERENCES subscription_plans(id),
ADD COLUMN plan_started_at TIMESTAMPTZ,
ADD COLUMN plan_expires_at TIMESTAMPTZ;
```

**字段语义**：
- `subscription_plan_id`：关联的套餐模板（NULL = 自定义配置）
- `plan_started_at`：套餐生效时间（用于计算账单周期）
- `plan_expires_at`：过期时间（NULL = 永久有效/按月自动续费）
- `engine_config`：**仍保留**，用于覆盖套餐默认值（例如：某客户购买"专业套餐"但需要调整窗口限额）

---

## 三、预定义套餐示例

### 3.1 tokenplan 类型（包月套餐）

#### 基础套餐
```json
{
  "plan_code": "basic-tokenplan",
  "plan_type": "tokenplan",
  "display_name": {"zh": "基础套餐", "en": "Basic Plan"},
  "billing_mode": "token_plan",
  "base_price_cents": 100000,          // ¥1000/月
  "monthly_quota": 10000000,            // 1000万 tokens/月
  "overage_rate_cents": 15,             // 0.15分/token 超额费率
  "window_quotas": {
    "five_hour": {"limit": 100000, "policy": "warn"},
    "weekly": {"limit": 2000000, "policy": "warn"},
    "monthly": {"limit": 10000000, "policy": "block"}
  }
}
```

**使用场景**：
- 个人开发者、小团队
- 月使用量在 500-1000 万 tokens
- 预算可控（固定月费 + 少量超额）

#### 专业套餐
```json
{
  "plan_code": "pro-tokenplan",
  "plan_type": "tokenplan",
  "base_price_cents": 500000,          // ¥5000/月
  "monthly_quota": 100000000,           // 1亿 tokens/月
  "overage_rate_cents": 10,             // 0.10分/token（量大优惠）
  "window_quotas": {
    "five_hour": {"limit": 1000000, "policy": "warn"},
    "weekly": {"limit": 20000000, "policy": "warn"},
    "monthly": {"limit": 100000000, "policy": "block"}
  }
}
```

**使用场景**：
- 中型企业
- 月使用量在 5000万-1亿 tokens
- 需要更高的窗口限额

#### 企业套餐
```json
{
  "plan_code": "enterprise-tokenplan",
  "plan_type": "tokenplan",
  "base_price_cents": 5000000,         // ¥50000/月
  "monthly_quota": 1000000000,          // 10亿 tokens/月
  "overage_rate_cents": 5,              // 0.05分/token（大客户优惠）
  "window_quotas": {
    "five_hour": {"limit": 10000000, "policy": "warn"},
    "weekly": {"limit": 200000000, "policy": "warn"},
    "monthly": {"limit": 1000000000, "policy": "block"}
  }
}
```

### 3.2 api 类型（按量付费）

#### 标准按量付费
```json
{
  "plan_code": "payg-api",
  "plan_type": "api",
  "display_name": {"zh": "按量付费", "en": "Pay As You Go"},
  "billing_mode": "pay_as_you_go",
  "base_price_cents": 0,                // 无月费
  "monthly_quota": null,                // 不限配额
  "overage_rate_cents": null,           // 按 model_price_versions 实时计费
  "window_quotas": {
    "five_hour": {"limit": 50000, "policy": "block"},   // 防突发滥用
    "weekly": {"limit": 500000, "policy": "block"}
  }
}
```

**使用场景**：
- 使用量不确定的用户
- 偶尔使用、不想包月
- 窗口限额仅作防滥用（不是成本控制）

#### 高级按量付费
```json
{
  "plan_code": "payg-api-advanced",
  "plan_type": "api",
  "base_price_cents": 0,
  "window_quotas": {
    "five_hour": {"limit": 200000, "policy": "block"},  // 更高限额
    "weekly": {"limit": 2000000, "policy": "block"}
  }
}
```

**使用场景**：
- 高频使用但不想包月
- 需要更高的窗口限额

---

## 四、API 设计

### 4.1 管理面 API

#### 列出所有套餐
```http
GET /api/admin/subscription-plans
Query Parameters:
  - type: tokenplan | api
  - active: true | false

Response:
[
  {
    "id": 1,
    "plan_code": "basic-tokenplan",
    "plan_type": "tokenplan",
    "display_name": {"zh": "基础套餐", "en": "Basic Plan"},
    "billing_mode": "token_plan",
    "base_price_cents": 100000,
    "monthly_quota": 10000000,
    "window_quotas": {...},
    "is_active": true,
    "is_featured": false
  }
]
```

#### 创建新套餐
```http
POST /api/admin/subscription-plans
Content-Type: application/json

{
  "plan_code": "custom-tokenplan",
  "plan_type": "tokenplan",
  "display_name": {"zh": "定制套餐", "en": "Custom Plan"},
  "billing_mode": "token_plan",
  "base_price_cents": 200000,
  "monthly_quota": 20000000,
  "overage_rate_cents": 12,
  "window_quotas": {
    "five_hour": {"limit": 200000, "policy": "warn"},
    "weekly": {"limit": 4000000, "policy": "warn"},
    "monthly": {"limit": 20000000, "policy": "block"}
  }
}
```

#### 租户订阅套餐
```http
POST /api/admin/tenants/{tenant_id}/subscribe
Content-Type: application/json

{
  "plan_id": 1,
  "start_at": "2026-12-06T00:00:00Z",  // 可选，默认立即生效
  "expire_at": null,                    // 可选，NULL = 永久有效
  "overrides": {                        // 可选，覆盖套餐默认值
    "monthly_quota": 15000000,          // 给某客户额外配额
    "window_quotas": {
      "five_hour": {"limit": 150000, "policy": "warn"}
    }
  }
}

Response:
{
  "billing_config_id": 123,
  "plan_id": 1,
  "plan_code": "basic-tokenplan",
  "started_at": "2026-12-06T00:00:00Z",
  "expires_at": null,
  "message": "subscription activated successfully"
}
```

#### 查询租户当前订阅
```http
GET /api/admin/tenants/{tenant_id}/subscription

Response:
{
  "tenant_id": "example-tenant",
  "plan": {
    "id": 1,
    "plan_code": "basic-tokenplan",
    "plan_type": "tokenplan",
    "display_name": {"zh": "基础套餐", "en": "Basic Plan"},
    "billing_mode": "token_plan"
  },
  "plan_started_at": "2026-12-01T00:00:00Z",
  "plan_expires_at": null,
  "effective_config": {
    "monthly_quota": 15000000,  // 已应用 overrides
    "base_price": 100000,
    "window_quotas": {...}
  },
  "billing_config_id": 123
}
```

---

## 五、实施步骤

### 5.1 Phase 1: 数据库迁移（已完成）
- ✅ 创建 `subscription_plans` 表
- ✅ 预置 5 个标准套餐（3 个 tokenplan + 2 个 api）
- ✅ `billing_configs` 表添加套餐关联字段

**文件**：`db/migrations/DRAFT_subscription_plans.sql`

### 5.2 Phase 2: 管理面 API（已完成）
- ✅ 套餐 CRUD 端点
- ✅ 租户订阅接口
- ✅ 配置覆盖机制

**文件**：`admin/subscription_plans.go`

### 5.3 Phase 3: 前端展示（待开发）

#### 管理后台
1. **套餐管理页面** (`/admin/subscription-plans`)
   - 列表展示：卡片式布局，区分 tokenplan 和 api 类型
   - 创建/编辑表单：分步向导
   - 状态管理：上架/下架、推荐标记

2. **租户详情页** (`/admin/tenants/{id}`)
   - 新增"订阅管理"标签页
   - 显示当前订阅的套餐
   - 切换套餐按钮
   - 配置覆盖编辑器

3. **套餐对比页面** (`/admin/subscription-plans/compare`)
   - 多套餐对比表格
   - 功能差异高亮
   - 价格计算器

#### 用户门户（可选）
- 套餐选择页面（供租户自助升级/降级）
- 用量仪表板（显示套餐配额使用情况）

### 5.4 Phase 4: 路由注册（待集成）

```go
// admin/handler.go
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
    // ... 现有路由 ...
    
    // 套餐管理
    mux.HandleFunc("/api/admin/subscription-plans", h.handleSubscriptionPlans)
    mux.HandleFunc("/api/admin/subscription-plans/", h.handleSubscriptionPlanDetail)
    
    // 租户订阅
    mux.HandleFunc("/api/admin/tenants/{tenant_id}/subscribe", h.handleTenantSubscribe)
    mux.HandleFunc("/api/admin/tenants/{tenant_id}/subscription", h.handleTenantSubscription)
}
```

### 5.5 Phase 5: 测试（待编写）

#### 单元测试
- `admin/subscription_plans_test.go`：API 逻辑测试
- `maas/billing/token_plan_engine_test.go`：已有（需补充套餐场景）

#### 集成测试
- 完整流程：创建套餐 → 租户订阅 → 请求计费 → 窗口限额触发

#### E2E 测试
- Maestro flow：管理员创建套餐 → 租户订阅 → 用户调用 API

---

## 六、使用示例

### 6.1 场景A：中型企业购买专业套餐

```bash
# 1. 管理员创建租户
POST /api/admin/tenants
{
  "code": "acme-corp",
  "name": "ACME Corporation"
}

# 2. 管理员让租户订阅专业套餐
POST /api/admin/tenants/acme-corp/subscribe
{
  "plan_id": 2,  // pro-tokenplan
  "start_at": "2026-12-01T00:00:00Z"
}

# 3. 系统自动创建 billing_configs：
#    - billing_mode: token_plan
#    - engine_config: {monthly_quota: 100000000, base_price: 500000, ...}
#    - subscription_plan_id: 2

# 4. 租户使用 API，月底账单：
#    - 实际使用：120000000 tokens
#    - 月费：¥5000
#    - 超额：20000000 tokens × 0.10分/token = ¥2000
#    - 总计：¥7000
```

### 6.2 场景B：小团队购买基础套餐，但需要更高的窗口限额

```bash
POST /api/admin/tenants/small-team/subscribe
{
  "plan_id": 1,  // basic-tokenplan
  "overrides": {
    "window_quotas": {
      "five_hour": {"limit": 150000, "policy": "warn"},  // 覆盖默认的 100000
      "weekly": {"limit": 2000000, "policy": "warn"},
      "monthly": {"limit": 10000000, "policy": "block"}  // 月配额保持不变
    }
  }
}

# 生效配置：
#   - 月费：¥1000（不变）
#   - 月配额：10000000（不变）
#   - 5小时限额：150000（已覆盖）
#   - 周限额：2000000（不变）
```

### 6.3 场景C：按量付费用户升级到包月套餐

```bash
# 1. 用户当前订阅：payg-api（按量付费）
GET /api/admin/tenants/user-a/subscription
# Response: plan_code = "payg-api", base_price_cents = 0

# 2. 管理员切换到基础套餐
POST /api/admin/tenants/user-a/subscribe
{
  "plan_id": 1,  // basic-tokenplan
  "start_at": "2026-12-15T00:00:00Z"  // 月中切换
}

# 3. 账单处理：
#    - 2026-12-01 ~ 2026-12-14：按 pay_as_you_go 实时计费
#    - 2026-12-15 ~ 2026-12-31：按 token_plan 计费（月费按天数折算）
```

---

## 七、后续优化方向

### 7.1 短期（1-2周）
1. **前端套餐管理页面**（P0）
2. **路由注册与集成测试**（P0）
3. **i18n 多语言支持**（P1）

### 7.2 中期（1个月）
1. **自动续费机制**：到期自动扣费并延长 `plan_expires_at`
2. **套餐变更规则**：
   - 升级立即生效
   - 降级次月生效（避免账单纠纷）
3. **配额用量预警**：剩余配额 < 20% 时发送通知

### 7.3 长期（3个月）
1. **动态定价**：根据用量自动推荐最优套餐
2. **增值包叠加**：tokenplan + booster_pack 组合使用
3. **企业级功能**：
   - 多租户共享套餐池
   - 组织级配额分配（已有三级配额架构，待打通）
   - 发票自动生成

---

## 八、关键决策记录

### Q1: 为什么要新增 `plan_type` 字段？
**A**: `billing_mode` 是技术实现（引擎标识），`plan_type` 是用户视角（套餐类型）。两者解耦后：
- 前端可以按"包月套餐"和"按量付费"分类展示
- 技术上可以灵活调整引擎实现，不影响用户理解
- 未来可以扩展新的套餐类型（如"预付卡"），而不改变底层引擎

### Q2: 为什么保留 `engine_config`？
**A**: 套餐模板（`subscription_plans`）定义标准配置，`engine_config` 允许客户定制化：
- 大客户可能需要在标准套餐基础上微调（如：专业套餐 + 更高窗口限额）
- 灵活性与标准化平衡

### Q3: api 类型的窗口限额意义是什么？
**A**: 
- **tokenplan**：窗口限额是**成本控制**（防止短期突发导致超额费用过高）
- **api**：窗口限额是**防滥用**（防止单客户短时间内消耗过多资源）

### Q4: 超额处理的 warn 和 block 如何选择？
**A**:
- **warn**：适合容忍超额的场景（如：five_hour 限额，允许短期突发）
- **block**：适合严格控制的场景（如：monthly 限额，防止月底失控）
- **推荐配置**：small window (5h/weekly) 用 warn，large window (monthly) 用 block

---

## 九、总结

**核心价值**：
1. ✅ **标准化套餐模板**：5 分钟配置新客户，不用每次手写 JSON
2. ✅ **清晰的套餐分类**：tokenplan（包月）vs api（按量），用户易理解
3. ✅ **灵活的配置覆盖**：标准套餐 + 客户定制，兼顾标准化与灵活性
4. ✅ **完整的窗口限额**：防突发（tokenplan）+ 防滥用（api）

**实施进度**：
- Phase 1-2: ✅ 已完成（数据库 + 管理面 API）
- Phase 3-5: ⏳ 待开发（前端 + 集成 + 测试）

**风险与缓解**：
- **风险**: 现有租户的 `billing_configs` 迁移
- **缓解**: `subscription_plan_id` 允许 NULL，现有配置继续有效（向后兼容）
