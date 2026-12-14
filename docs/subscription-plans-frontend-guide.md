# 套餐系统 - 前端集成指南

**日期**: 2026-12-06  
**版本**: v1.0  
**目标受众**: 前端工程师

## 一、系统架构概述

```
┌─────────────────────────────────────────────────────────────┐
│前端（Web/管理后台）        │
│      │
│  ┌────────────────────┐  ┌───────────────────┐  ┌──────────┐│
│  │ 套餐管理页面       │  │ 租户订阅管理      │  │ 计费配置 ││
│  │ /admin/plans       │  │ /admin/tenants/X  │  │ /settings││
│  └─────────┬──────────┘  └────────┬──────────┘  └────┬─────┘│
└───────────┼──────────────────────┼─────────────────┼────────┘
     │        │   │
     │ 四个 REST API 端点   │ 一个端点        │
     │        │   │
┌───────────┼──────────────────────┼─────────────────┼────────┐
│           ▼ ▼          ▼        │
│  ┌────────────────────────────────────────────────────────┐ │
│  │            后端 (Go)      │ │
│  ││ │
│  │  GET  /api/admin/subscription-plans    │ │
│  │  POST /api/admin/subscription-plans    │ │
│  │  GET  /api/admin/subscription-plans/{id}      │ │
│  │  PATCH /api/admin/subscription-plans/{id}     │ │
│  │  DEL  /api/admin/subscription-plans/{id}      │ │
│  │  POST /api/admin/tenants/{id}/subscribe│ │
│  │  GET  /api/admin/tenants/{id}/subscription    │ │
│  │       │ │
│  └────────┬───────────────────────────────────────────────┘ │
└───────────┼──────────────────────────────────────────────────┘
     │
     │ ORM/SQL
            │
┌───────────┼──────────────────────────────────────────────────┐
│    ▼        │
│  ┌─────────────────────────────────────────────────────────┐│
│  │     PostgreSQL 数据库      ││
│  │       ││
│  │  ┌─ subscription_plans (5行种子数据)          ││
│  │  ├─ billing_configs (修改 +3列)        ││
│  │  ├─ schema_migrations (版本366)  ││
│  │  └─ 相关索引        ││
│  └─────────────────────────────────────────────────────────┘│
└──────────────────────────────────────────────────────────────┘
```

---

## 二、API 端点详解

### 1️⃣ 获取所有套餐

```
GET /api/admin/subscription-plans
```

**请求头**:
```
Authorization: Bearer <ADMIN_TOKEN>
Content-Type: application/json
```

**响应** (200 OK):
```json
[
  {
    "id": 1,
    "plan_code": "basic-tokenplan",
    "plan_type": "tokenplan",
    "display_name": {
      "zh": "基础套餐",
      "en": "Basic Plan",
      "ja": "基本プラン",
      "ko": "기본 계획",
      "es": "Plan Básico",
      "fr": "Plan de Base",
      "de": "Grundplan",
      "pt": "Plano Básico"
    },
    "description": {
      "zh": "适合个人和小团队，每月 1000 万 tokens",
      "en": "For individuals and small teams, 10M tokens/month"
    },
    "features": [
      "10M tokens/month",
      "5-hour rate limit: 100k tokens",
      "Weekly cap: 2M tokens"
    ],
    "billing_mode": "token_plan",
    "base_price_cents": 100000,
    "currency": "CNY",
    "monthly_quota": 10000000,
    "overage_rate_cents": 15,
    "window_quotas": {
      "five_hour": {
        "limit": 100000,
        "policy": "warn"
      },
      "weekly": {
        "limit": 2000000,
        "policy": "warn"
      },
      "monthly": {
        "limit": 10000000,
        "policy": "block"
      }
    },
    "is_active": true,
    "is_featured": false,
    "display_order": 10,
    "created_at": "2026-12-06T12:34:56Z",
    "updated_at": "2026-12-06T12:34:56Z"
  },
  ...
]
```

**前端使用**:
```typescript
// src/api/subscriptionPlans.ts
export async function listPlans(type?: 'tokenplan' | 'api') {
  const url = new URL('/api/admin/subscription-plans', API_BASE);
  if (type) url.searchParams.set('type', type);
  
  return fetch(url, {
    headers: {
      'Authorization': `Bearer ${getAuthToken()}`,
      'Content-Type': 'application/json'
    }
  }).then(r => r.json());
}

// src/components/SubscriptionPlansView.vue
<script setup>
import { ref, onMounted } from 'vue';
import { listPlans } from '@/api/subscriptionPlans';

const plans = ref([]);
const loading = ref(false);

onMounted(async () => {
  loading.value = true;
  plans.value = await listPlans();
  loading.value = false;
});
</script>

<template>
  <div class="subscription-plans">
    <div v-if="loading" class="loading">加载中...</div>
    <div v-else class="grid">
      <div v-for="plan in plans" :key="plan.id" class="plan-card">
        <h3>{{ plan.display_name['zh'] || plan.display_name['en'] }}</h3>
 <p class="type" :class="`type-${plan.plan_type}`">
          {{ plan.plan_type === 'tokenplan' ? '按量套餐' : 'API 套餐' }}
 </p>
 <div class="price">
          ¥{{ (plan.base_price_cents / 100).toFixed(0) }}/月
 </div>
        <ul class="features">
   <li v-for="f in plan.features" :key="f">{{ f }}</li>
        </ul>
 <button @click="subscribePlan(plan.id)">
          {{ plan.is_featured ? '立即升级' : '选择此套餐' }}
 </button>
      </div>
    </div>
  </div>
</template>
```

---

### 2️⃣ 获取单个套餐详情

```
GET /api/admin/subscription-plans/{id}
```

**参数**:
- `id` (Path): 套餐ID（整数）

**响应** (200 OK):
```json
{
  "id": 1,
  "plan_code": "basic-tokenplan",
  ... // 完整套餐对象（同列表中的单项）
}
```

**错误响应**:
```json
{
  "error": {"detail": "subscription plan not found"}
}
```

---

### 3️⃣ 创建新套餐

```
POST /api/admin/subscription-plans
```

**请求体**:
```json
{
  "plan_code": "custom-plan",
  "plan_type": "tokenplan",
  "display_name": {
    "zh": "自定义套餐",
    "en": "Custom Plan"
  },
  "description": {
    "zh": "按需定制的套餐",
    "en": "Customized plan on demand"
  },
  "features": ["Custom feature 1", "Custom feature 2"],
  "billing_mode": "token_plan",
  "base_price_cents": 200000,
  "currency": "CNY",
  "monthly_quota": 20000000,
  "overage_rate_cents": 20,
  "window_quotas": {
    "five_hour": {"limit": 200000, "policy": "warn"},
    "weekly": {"limit": 4000000, "policy": "warn"},
    "monthly": {"limit": 20000000, "policy": "block"}
  },
  "is_active": true,
  "is_featured": false,
  "display_order": 50
}
```

**响应** (201 Created):
```json
{
  "id": 6,
  "plan_code": "custom-plan",
  "message": "subscription plan created successfully"
}
```

---

### 4️⃣ 更新套餐

```
PATCH /api/admin/subscription-plans/{id}
```

**请求体** (仅需传递要修改的字段):
```json
{
  "is_featured": true,
  "base_price_cents": 150000,
  "display_name": {
    "zh": "高级套餐（限时优惠）",
    "en": "Premium Plan (Limited Offer)"
  }
}
```

**响应** (200 OK):
```json
{
  "id": 1,
  "message": "subscription plan updated successfully"
}
```

---

### 5️⃣ 删除套餐（软删除）

```
DELETE /api/admin/subscription-plans/{id}
```

**响应** (200 OK):
```json
{
  "id": 1,
  "message": "subscription plan deactivated successfully"
}
```

---

### 6️⃣ 租户订阅套餐

```
POST /api/admin/tenants/{tenant_id}/subscribe
```

**参数**:
- `tenant_id` (Path): 租户ID

**请求体**:
```json
{
  "plan_id": 1
}
```

**响应** (200 OK):
```json
{
  "billing_config_id": 456,
  "plan_id": 1,
  "plan_code": "basic-tokenplan",
  "started_at": "2026-12-06T15:30:00Z",
  "expires_at": null,
  "message": "subscription activated successfully"
}
```

**前端使用** (租户管理页面集成):
```typescript
// 在租户详情页添加"订阅"标签

async function subscribePlan(tenantId: string, planId: number) {
  try {
    const response = await fetch(
      `/api/admin/tenants/${tenantId}/subscribe`,
      {
        method: 'POST',
        headers: {
   'Authorization': `Bearer ${getAuthToken()}`,
   'Content-Type': 'application/json'
        },
 body: JSON.stringify({ plan_id: planId })
      }
    );
    
    if (response.ok) {
      const data = await response.json();
      showMessage(`成功订阅 ${data.plan_code}，自 ${formatDate(data.started_at)} 生效`);
      refreshTenantDetail(tenantId);
    }
  } catch (error) {
    showError(`订阅失败: ${error.message}`);
  }
}
```

---

### 7️⃣ 查询租户当前订阅

```
GET /api/admin/tenants/{tenant_id}/subscription
```

**参数**:
- `tenant_id` (Path): 租户ID

**响应** (200 OK):
```json
{
  "tenant_id": "org-abc-123",
  "plan": {
    "id": 1,
    "plan_code": "basic-tokenplan",
    "plan_type": "tokenplan",
    "display_name": {"zh": "基础套餐", "en": "Basic Plan"},
    "billing_mode": "token_plan",
    "base_price_cents": 100000,
    "monthly_quota": 10000000,
    ... // 完整套餐对象
  },
  "effective_config": {
    "billing_config_id": 456,
    "subscription_plan_id": 1,
    "plan_started_at": "2026-12-06T15:30:00Z",
    "plan_expires_at": null,
    "remaining_quota": 9500000,
    "reset_at": "2027-01-06T15:30:00Z",
    "overage_policy": "warn"
  },
  "usage": {
    "current_month_tokens": 500000,
    "last_30_days_tokens": 2000000,
    "cumulative_tokens": 5000000
  },
  "billing_cycle": {
    "started_at": "2026-12-06T15:30:00Z",
    "ends_at": "2027-01-06T15:30:00Z",
    "days_remaining": 31,
    "next_charge_date": "2027-01-06T15:30:00Z"
  }
}
```

**前端使用** (租户订阅状态展示):
```vue
<template>
  <div class="subscription-status">
    <div class="current-plan">
      <h4>当前订阅</h4>
      <div class="plan-badge" :class="`badge-${subscription.plan.plan_type}`">
        {{ subscription.plan.display_name['zh'] }}
      </div>
    </div>
    
    <div class="usage-meter">
      <h4>本月用量</h4>
      <div class="progress-bar">
 <div 
          class="progress-fill" 
          :style="{ width: usagePercentage + '%' }"
        ></div>
      </div>
      <span>{{ subscription.effective_config.remaining_quota | formatNumber }} tokens 剩余</span>
    </div>
    
    <div class="billing-info">
      <h4>账单周期</h4>
      <p>{{ formatDate(subscription.billing_cycle.started_at) }} ~ {{ formatDate(subscription.billing_cycle.ends_at) }}</p>
      <p>下次扣费: {{ formatDate(subscription.billing_cycle.next_charge_date) }}</p>
    </div>
    
    <button @click="showUpgradePlans" class="btn-upgrade">
      升级或更换套餐
    </button>
  </div>
</template>

<script setup>
import { ref, computed } from 'vue';

const props = defineProps<{ tenantId: string }>();
const subscription = ref(null);

const usagePercentage = computed(() => {
  if (!subscription.value) return 0;
  const { remaining_quota } = subscription.value.effective_config;
  const { monthly_quota } = subscription.value.plan;
  return Math.round(((monthly_quota - remaining_quota) / monthly_quota) * 100);
});
</script>
```

---

## 三、前端页面设计

### 页面1：套餐管理首页 (`/admin/subscription-plans`)

```
┌────────────────────────────────────────────────────────┐
│  套餐管理       [+ 新建套餐]│
├─────────────────────────────────────────────────────────┤
│  类型过滤: [全部] [Token Plan] [API Plan]      │
├─────────────────────────────────────────────────────────┤
│        │
│  ┌─ 基础套餐 ◆推荐◆  ┌─ 专业套餐      │
│  │ tokenplan        │ tokenplan      │
│  │ ¥1,000/月       │ ¥5,000/月      │
│  │ • 1000万tokens/月       │ • 5000万tokens/月     │
│  │ • 实时告警│ • 增强支持      │
│  │ • 窗口限额│ • 自定义配额           │
│  │ [选择] [编辑] [下架]   │ [选择] [编辑] [推荐]  │
│  └─────────────────────────┘ └─────────────────────┘
│
│  ┌─ 企业套餐        ┌─ 按量API     │
│  │ tokenplan        │ api     │
│  │ ¥50,000/月       │ ¥0（按量计费）        │
│  │ • 5亿tokens/月          │ • 无月度限制   │
│  │ • 专属支持       │ • 灵活计费      │
│  │ • 定制配置       │ • 实时监控      │
│  │ [选择] [编辑] [下架]   │ [选择] [编辑] [下架]  │
│  └─────────────────────────┘ └─────────────────────┘
│
└────────────────────────────────────────────────────────┘
```

**核心功能**:
- ✅ 卡片式布局（3列响应式）
- ✅ 筛选：按类型、状态、推荐标签
- ✅ 操作：创建/编辑/删除/推荐/下架
- ✅ i18n：8语种标题、描述、特性
- ✅ 实时预览价格和配额

### 页面2：套餐编辑表单 (`/admin/subscription-plans/edit/{id}`)

```
┌──────────────────────────────────────────────────────┐
│  编辑套餐: 基础套餐   [返回] [保存]│
├──────────────────────────────────────────────────────┤
│     │
│  基本信息        │
│  ┌────────────────────────────────────────────────┐ │
│  │ 套餐代码 (plan_code): basic-tokenplan  │ │
│  │ 类型 (plan_type):     [tokenplan ▼]           │ │
│  │ 计费方式:      [token_plan ▼]   │ │
│  │ 显示顺序:      [10]        │ │
│  │ ☑ 启用此套餐       │ │
│  │ ☑ 标记为推荐       │ │
│  └────────────────────────────────────────────────┘ │
│     │
│  多语言信息 (i18n)     │
│  ┌────────────────────────────────────────────────┐ │
│  │  [中文 ▼]      [English ▼]     [日本語 ▼]     │ │
│  │      │ │
│  │  套餐名称: 基础套餐│ │
│  │  描述: 适合个人和小团队，每月 1000 万 tokens   │ │
│  │  功能: [+ 添加功能]       │ │
│  │  - 1000万tokens/月        │ │
│  │  - 5小时限额       │ │
│  │  [x] [x]    │ │
│  └────────────────────────────────────────────────┘ │
│     │
│  计费配置        │
│  ┌────────────────────────────────────────────────┐ │
│  │ 基础月费: ¥[1000] 元      │ │
│  │ 月度配额: [10000000] tokens       │ │
│  │ 超额费率: [0.15] 分/token        │ │
│  │ 货币:    [CNY ▼]          │ │
│  └────────────────────────────────────────────────┘ │
│     │
│  窗口限额配置    │
│  ┌────────────────────────────────────────────────┐ │
│  │ 5小时限额: [100000] tokens [warn ▼]     │ │
│  │ 周限额:    [2000000] tokens [warn ▼]           │ │
│  │ 月限额:    [10000000] tokens [block ▼]         │ │
│  │  ⓘ 超出时执行: warn(警告) | block(阻断)       │ │
│  └────────────────────────────────────────────────┘ │
│            │
│  [重置] [删除此套餐] [保存更改]      │
│     │
└──────────────────────────────────────────────────────┘
```

---

### 页面3：租户订阅管理（租户详情页新增标签）

```
┌────────────────────────────────────────────────────┐
│ 租户: org-abc-123      │
├─────────────────────────────────────────────────────┤
│ [基本信息] [成员] [API Keys] [订阅] [账单] │
├─────────────────────────────────────────────────────┤
│    │
│  当前订阅       │
│  ┌────────────────────────────────────────────┐  │
│  │         │  │
│  │  基础套餐 (基础套餐)  │  │
│  │  ¥1,000/月            │  │
│  │  │████░░░░░░│ 50% (5M / 10M tokens)       │  │
│  │  │  │
│  │  有效期: 2026-12-06 ~ 2027-01-06   │  │
│  │  下次扣费: 2027-01-06        │  │
│  │  超额处理: 告警        │  │
│  │  │  │
│  │  [升级套餐] [变更计划] [取消订阅]  │  │
│  └────────────────────────────────────────────┘  │
│    │
│  选择新套餐     │
│  ┌────────────┬────────────┬────────────┐        │
│  │ 专业套餐   │ 企业套餐   │ 按量API   │        │
│  │ ¥5,000/月  │¥50,000/月  │ 按量计费  │ │
│  │ [切换]     │ [切换]     │ [切换]    │        │
│  └────────────┴────────────┴────────────┘        │
│           │
│  额外选项       │
│  ┌────────────────────────────────────────────┐  │
│  │ ☑ 启用超额阻断（达到月限额自动停止）      │  │
│  │ ☑ 启用超额计费（按超额费率自动扣费）      │  │
│  │ ☑ 启用配额告警（剩余20%时通知）    │  │
│  │ 配额监控告警邮箱: [admin@org.com]   │  │
│  └────────────────────────────────────────────┘  │
│    │
│  [取消订阅] [保存设置]│
│    │
└────────────────────────────────────────────────────┘
```

---

## 四、TypeScript/Vue 代码示例

### API 客户端 (`src/api/subscriptionPlans.ts`)

```typescript
import { request } from '@/lib/http';

export interface SubscriptionPlan {
  id: number;
  plan_code: string;
  plan_type: 'tokenplan' | 'api';
  display_name: Record<string, string>;
  description?: Record<string, string>;
  features?: string[];
  billing_mode: 'token_plan' | 'pay_as_you_go' | 'booster_pack';
  base_price_cents: number;
  currency: string;
  monthly_quota?: number;
  overage_rate_cents?: number;
  window_quotas?: Record<string, any>;
  is_active: boolean;
  is_featured: boolean;
  display_order: number;
  created_at: string;
  updated_at: string;
}

export interface TenantSubscription {
  tenant_id: string;
  plan: SubscriptionPlan;
  effective_config: {
    billing_config_id: number;
    subscription_plan_id: number;
    plan_started_at: string;
    plan_expires_at: string | null;
    remaining_quota: number;
    reset_at: string;
    overage_policy: 'warn' | 'block';
  };
  usage: {
    current_month_tokens: number;
    last_30_days_tokens: number;
    cumulative_tokens: number;
  };
  billing_cycle: {
    started_at: string;
    ends_at: string;
    days_remaining: number;
    next_charge_date: string;
  };
}

// 列出所有套餐
export async function listSubscriptionPlans(
  type?: 'tokenplan' | 'api'
): Promise<SubscriptionPlan[]> {
  const params = new URLSearchParams();
  if (type) params.set('type', type);
  
  return request.get(
    `/api/admin/subscription-plans${params.size > 0 ? `?${params}` : ''}`
  );
}

// 获取单个套餐
export async function getSubscriptionPlan(id: number): Promise<SubscriptionPlan> {
  return request.get(`/api/admin/subscription-plans/${id}`);
}

// 创建套餐
export async function createSubscriptionPlan(
  data: Omit<SubscriptionPlan, 'id' | 'created_at' | 'updated_at'>
): Promise<{ id: number; message: string }> {
  return request.post('/api/admin/subscription-plans', data);
}

// 更新套餐
export async function updateSubscriptionPlan(
  id: number,
  updates: Partial<SubscriptionPlan>
): Promise<{ id: number; message: string }> {
  return request.patch(`/api/admin/subscription-plans/${id}`, updates);
}

// 删除套餐
export async function deleteSubscriptionPlan(id: number): Promise<{ id: number; message: string }> {
  return request.delete(`/api/admin/subscription-plans/${id}`);
}

// 租户订阅套餐
export async function subscribePlan(
  tenantId: string,
  planId: number
): Promise<{ billing_config_id: number; plan_id: number; started_at: string; message: string }> {
  return request.post(`/api/admin/tenants/${tenantId}/subscribe`, { plan_id: planId });
}

// 获取租户订阅
export async function getTenantSubscription(tenantId: string): Promise<TenantSubscription> {
  return request.get(`/api/admin/tenants/${tenantId}/subscription`);
}
```

### 组件 (`src/components/SubscriptionPlansManager.vue`)

```vue
<template>
  <div class="subscription-plans-manager">
    <h1>套餐管理</h1>
    
    <!-- 过滤器 -->
    <div class="filters">
      <button 
        v-for="type in ['all', 'tokenplan', 'api']" 
        :key="type"
 :class="{ active: selectedType === type }"
        @click="selectedType = type as any"
      >
        {{ typeLabels[type] }}
      </button>
    </div>
    
    <!-- 新建按钮 -->
    <button class="btn-primary" @click="showCreateDialog = true">
      + 新建套餐
    </button>
    
    <!-- 套餐卡片网格 -->
    <div class="plans-grid" v-if="filteredPlans.length > 0">
      <div 
        v-for="plan in filteredPlans" 
        :key="plan.id"
        :class="['plan-card', { featured: plan.is_featured, inactive: !plan.is_active }]"
      >
        <div class="card-header">
   <h3>{{ plan.display_name['zh'] || plan.display_name['en'] }}</h3>
   <span v-if="plan.is_featured" class="badge-featured">推荐</span>
          <span v-if="!plan.is_active" class="badge-inactive">已下架</span>
        </div>
        
 <div class="card-type">
   {{ planTypeLabel[plan.plan_type] }}
        </div>
 
        <div class="card-price">
   <span class="amount">¥{{ (plan.base_price_cents / 100).toLocaleString() }}</span>
          <span class="unit">/月</span>
        </div>
        
 <div class="card-features">
          <ul>
     <li v-for="f in (plan.features || []).slice(0, 3)" :key="f">
       {{ f }}
            </li>
     <li v-if="(plan.features || []).length > 3">
       +{{ (plan.features || []).length - 3 }} more
     </li>
   </ul>
        </div>
        
 <div class="card-actions">
          <button @click="selectPlan(plan)" class="btn-select">
            {{ plan.is_featured ? '立即升级' : '选择' }}
   </button>
   <button @click="editPlan(plan)" class="btn-edit">编辑</button>
          <button @click="togglePlan(plan)" class="btn-toggle">
     {{ plan.is_active ? '下架' : '上架' }}
          </button>
        </div>
      </div>
    </div>
    
    <!-- 空状态 -->
    <div v-else class="empty-state">
      <p>没有找到匹配的套餐</p>
    </div>
    
    <!-- 创建/编辑对话框 -->
    <PlanEditDialog 
      v-if="showCreateDialog || editingPlan"
      :plan="editingPlan"
      @save="savePlan"
      @close="closeDialog"
    />
  </div>
</template>

<script setup lang="ts">
import { ref, computed } from 'vue';
import { listSubscriptionPlans, updateSubscriptionPlan } from '@/api/subscriptionPlans';
import type { SubscriptionPlan } from '@/api/subscriptionPlans';

const plans = ref<SubscriptionPlan[]>([]);
const selectedType = ref<'all' | 'tokenplan' | 'api'>('all');
const showCreateDialog = ref(false);
const editingPlan = ref<SubscriptionPlan | null>(null);

const typeLabels = { all: '全部', tokenplan: 'Token Plan', api: 'API Plan' };
const planTypeLabel = { tokenplan: 'Token 按量套餐', api: 'API 按量套餐' };

const filteredPlans = computed(() => {
  if (selectedType.value === 'all') return plans.value;
  return plans.value.filter(p => p.plan_type === selectedType.value);
});

async function loadPlans() {
  plans.value = await listSubscriptionPlans();
}

function editPlan(plan: SubscriptionPlan) {
  editingPlan.value = { ...plan };
}

async function savePlan(plan: Partial<SubscriptionPlan>) {
  if (editingPlan.value?.id) {
    await updateSubscriptionPlan(editingPlan.value.id, plan);
  }
  closeDialog();
  await loadPlans();
}

function closeDialog() {
  showCreateDialog.value = false;
  editingPlan.value = null;
}

async function togglePlan(plan: SubscriptionPlan) {
  await updateSubscriptionPlan(plan.id, { is_active: !plan.is_active });
  await loadPlans();
}

function selectPlan(plan: SubscriptionPlan) {
  // 触发订阅流程（由父组件处理）
  const event = new CustomEvent('plan-selected', { detail: plan });
  window.dispatchEvent(event);
}

loadPlans();
</script>

<style scoped>
.subscription-plans-manager {
  padding: 2rem;
}

.filters {
  display: flex;
  gap: 1rem;
  margin: 2rem 0;
}

.filters button {
  padding: 0.5rem 1rem;
  border: 1px solid #ddd;
  border-radius: 4px;
  cursor: pointer;
  transition: all 0.3s;
}

.filters button.active {
  background-color: #0066cc;
  color: white;
  border-color: #0066cc;
}

.plans-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
  gap: 2rem;
  margin: 2rem 0;
}

.plan-card {
  border: 2px solid #e0e0e0;
  border-radius: 8px;
  padding: 1.5rem;
  transition: all 0.3s;
}

.plan-card:hover {
  box-shadow: 0 4px 12px rgba(0, 0, 0, 0.1);
  transform: translateY(-4px);
}

.plan-card.featured {
  border-color: #ff9800;
  background-color: #fff8f0;
}

.plan-card.inactive {
  opacity: 0.6;
}

.card-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 1rem;
}

.card-price {
  font-size: 2rem;
  font-weight: bold;
  margin: 1rem 0;
}

.card-actions {
  display: flex;
  gap: 0.5rem;
  margin-top: 1rem;
}

.card-actions button {
  flex: 1;
  padding: 0.5rem;
  border: 1px solid #ddd;
  border-radius: 4px;
  cursor: pointer;
  transition: all 0.3s;
}

.btn-select {
  background-color: #0066cc;
  color: white;
  border-color: #0066cc;
}

.btn-select:hover {
  background-color: #0052a3;
}

.empty-state {
  text-align: center;
  padding: 3rem;
  color: #999;
}
</style>
```

---

## 五、集成检查清单

前端开发时需要验证：

- [ ] API 返回正确的数据结构（对应swagger或API文档）
- [ ] i18n 覆盖所有8种语言
- [ ] 能正确解析 JSONB 格式的 `display_name`、`description`、`window_quotas`
- [ ] 能处理 `null` 值（如 `plan_expires_at`、`description` 等可选字段）
- [ ] 金额字段以"分"为单位，显示时需要 `/100` 并格式化
- [ ] 时间戳使用 ISO 8601 格式（带 Z 或时区）
- [ ] 能正确绑定路由参数（`{id}`、`{tenant_id}`）
- [ ] 错误消息正确处理（非200状态码）
- [ ] 加载状态和错误状态UI完善
- [ ] 响应式布局在移动设备上正常显示

---

**更新**: 2026-12-06 20:50 UTC  
**下一步**: Phase 3 前端开发预计 2-3 天，包括管理页面、租户订阅面板和i18n集成。
