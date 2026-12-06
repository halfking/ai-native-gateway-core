# 套餐系统实施指南

**日期**: 2026-12-06  
**状态**: 实施就绪

## 执行摘要

套餐系统的**后端全部完成**：
- ✅ 数据库设计（`366_subscription_plans.sql`）
- ✅ 管理面 API 实现（`admin/subscription_plans.go`）
- ✅ 路由注册（`admin/billing_handlers.go`）
- ✅ 编译通过（`go build ./admin/...`）

**待执行操作**（约15分钟）：
1. 应用数据库迁移（211/245/154三端）
2. 重启网关服务
3. 验证 API 返回5个预定义套餐

---

## 一、数据库迁移（约5分钟）

### 方法A：本地执行（推荐，如果本地可连 172.16.2.210）

```bash
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor

# 1. 测试连接
PGPASSWORD='****' psql -h 172.16.2.210 -U postgres -d llm_gateway -c "\dt subscription_plans"

# 2. 应用迁移
PGPASSWORD='****' psql -h 172.16.2.210 -U postgres -d llm_gateway -f db/migrations/366_subscription_plans.sql

# 3. 验证表已创建
PGPASSWORD='****' psql -h 172.16.2.210 -U postgres -d llm_gateway -c "
SELECT plan_code, plan_type, billing_mode, base_price_cents/100.0 as base_price_yuan
FROM subscription_plans
ORDER BY display_order;
"

# 预期输出：5行套餐数据
# basic-tokenplan    | tokenplan | token_plan     | 1000.00
# pro-tokenplan      | tokenplan | token_plan     | 5000.00
# enterprise-tokenplan | tokenplan | token_plan   | 50000.00
# payg-api    | api       | pay_as_you_go  | 0.00
# payg-api-advanced  | api       | pay_as_you_go  | 0.00
```

### 方法B：SSH到211执行（如果本地连不通）

```bash
#1. 传输迁移文件
scp db/migrations/366_subscription_plans.sql root@192.168.31.211:/tmp/

# 2. SSH到211执行
ssh root@192.168.31.211

# 3. 在211上执行迁移
export PGPASSWORD='****'
psql -h 172.16.2.210 -U postgres -d llm_gateway -f /tmp/366_subscription_plans.sql

# 4. 验证
psql -h172.16.2.210 -U postgres -d llm_gateway -c "
SELECT COUNT(*) as plan_count FROM subscription_plans;
"
# 预期输出：5
```

### 验证清单

执行以下 SQL 确认迁移成功：

```sql
-- 1. 表结构
\d subscription_plans

-- 2. 预定义套餐（应有5行）
SELECT plan_code, plan_type, is_active FROM subscription_plans;

-- 3. billing_configs 是否有新字段
\d billing_configs
-- 应看到：subscription_plan_id, plan_started_at, plan_expires_at

-- 4. 外键约束
\d billing_configs
-- FOREIGN KEY (subscription_plan_id) REFERENCES subscription_plans(id)
```

---

## 二、重启网关服务（约3分钟）

迁移完成后，需要重启服务让新路由生效：

### 211（Docker形态）

```bash
ssh root@192.168.31.211

# 1. 查看当前活跃槽
docker ps | grep llm-gateway

# 2. 重启服务（使用标准部署脚本）
cd /opt/llm-gateway-go-211
bash deploy.sh

# 或者直接重启容器
docker restart llm-gateway-211-b  # 替换为实际容器名
```

### 245/154（Systemd形态）

```bash
# 245
ssh root@192.168.31.245
systemctl restart llm-gateway-go@a llm-gateway-go@b

# 154
ssh root@47.97.111.154
systemctl restart llm-gateway-go@a llm-gateway-go@b
```

### 验证服务状态

```bash
# 检查日志中是否有错误
journalctl -u llm-gateway-go@a -n 50 --no-pager | grep -i error

# 检查服务是否正常响应
curl -shttp://localhost:8080/api/system/version | jq .
```

---

## 三、API 验证（约3分钟）

###步骤1：获取 admin token

```bash
# 在211上
curl -X POST http://localhost:8080/api/auth/token \
  -H "Content-Type: application/json" \
  -d '{
    "username": "admin",
    "password": "****"
  }' | jq -r .token

# 保存token
export ADMIN_TOKEN="<上面返回的token>"
```

### 步骤2：列出所有套餐

```bash
curl -s "http://localhost:8080/api/admin/subscription-plans" \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .

# 预期输出：5个套餐的JSON数组
# [
#   {
#     "id": 1,
#    "plan_code": "basic-tokenplan",
#     "plan_type": "tokenplan",
#    "display_name": {"zh": "基础套餐", "en": "Basic Plan"},
#     "billing_mode": "token_plan",
#     "base_price_cents": 100000,
#     "monthly_quota": 10000000,
#     ...
#   },
#   ...
# ]
```

###步骤3：获取单个套餐详情

```bash
curl -s "http://localhost:8080/api/admin/subscription-plans/1" \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .
```

### 步骤4：测试租户订阅

```bash
#假设有测试租户 "test-tenant"
curl -X POST "http://localhost:8080/api/admin/tenants/test-tenant/subscribe" \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "plan_id": 1
  }' | jq .

# 预期输出：
# {
#   "billing_config_id": 123,
#   "plan_id": 1,
#   "plan_code": "basic-tokenplan",
#   "started_at": "2026-12-06T...",
#   "expires_at": null,
#   "message": "subscription activated successfully"
# }
```

### 步骤5：查询租户订阅

```bash
curl -s "http://localhost:8080/api/admin/tenants/test-tenant/subscription" \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .

# 预期输出：
# {
#   "tenant_id": "test-tenant",
#  "plan": {
#     "id":1,
#     "plan_code": "basic-tokenplan",
#     ...
#   },
#   "effective_config": {...},
#   ...
# }
```

---

## 四、常见问题排查

###Q1: 迁移执行失败："relation already exists"

**原因**: 表已存在（可能之前执行过）

**解决**:
```sql
-- 检查表内容
SELECT COUNT(*) FROM subscription_plans;

-- 如果是空表或测试数据，可以删除重建
DROP TABLE IF EXISTS subscription_plans CASCADE;

-- 然后重新执行迁移
```

### Q2: API 返回503 "billing not configured"

**原因**: 路由未正确注册或服务未重启

**解决**:
```bash
# 1. 确认代码已部署
grep -n "handleSubscriptionPlans" /opt/llm-gateway-go/admin/subscription_plans.go

# 2. 重启服务
systemctl restart llm-gateway-go@a

# 3. 检查日志
journalctl -u llm-gateway-go@a -n 100
```

### Q3: API返回403 "super_admin role required"

**原因**: 用的不是 admin 账号或token过期

**解决**:
```bash
# 1. 检查token
echo $ADMIN_TOKEN | cut -d'.' -f2 | base64 -d | jq .

# 2. 重新登录获取新token
curl -XPOST http://localhost:8080/api/auth/token \
  -H "Content-Type: application/json" \
 -d '{"username": "admin", "password": "****"}' | jq -r .token
```

### Q4: 套餐列表为空（返回`[]`）

**原因**: 迁移的 INSERT 部分未执行

**解决**:
```sql
-- 手动插入一个套餐测试
INSERT INTO subscription_plans (
    plan_code, plan_type, display_name, billing_mode,
    base_price_cents, currency, monthly_quota, overage_rate_cents,
    is_active, display_order
) VALUES (
    'test-plan',
    'tokenplan',
    '{"zh": "测试套餐"}'::jsonb,
    'token_plan',
    100000,
    'CNY',
    10000000,
    15,
    true,
    999
);

-- 再次查询
SELECT plan_code FROM subscription_plans;
```

---

## 五、回滚方案（如有需要）

如果需要回滚迁移：

```sql
--1. 删除 billing_configs 的外键约束
ALTERTABLE billing_configs DROP CONSTRAINT IF EXISTS billing_configs_subscription_plan_id_fkey;

-- 2. 删除新增字段
ALTER TABLE billing_configs 
    DROP COLUMN IF EXISTS subscription_plan_id,
    DROP COLUMN IF EXISTS plan_started_at,
    DROP COLUMN IF EXISTS plan_expires_at;

-- 3. 删除套餐表
DROP TABLE IF EXISTS subscription_plans;
```

---

## 六、后续步骤（已规划，待执行）

### Phase 3: 前端管理页面（2-3天）

需要实现的页面：

1. **套餐管理页面** (`/admin/subscription-plans`)
   - 卡片式布局（区分 tokenplan 和 api）
   - 创建/编辑表单
   - 状态管理（上架/下架）

2. **租户详情页新增"订阅"标签**
  - 显示当前订阅的套餐
   - 切换套餐按钮
   - 配置覆盖编辑器

3. **前端API调用示例**:
   ```typescript
   // web/src/api/subscriptionPlans.ts
   export async function listPlans(type?: 'tokenplan' | 'api') {
     const params = type ? `?type=${type}` : '';
     return request.get(`/api/admin/subscription-plans${params}`);
   }
   
   export async function subscribePlan(tenantId: string, planId: number) {
     return request.post(`/api/admin/tenants/${tenantId}/subscribe`, {
       plan_id: planId
     });
   }
   ```

### Phase 4: 集成测试（1天）

```go
// admin/subscription_plans_test.go
func TestSubscriptionPlansIntegration(t *testing.T) {
    // 1. 列出所有套餐（应返回5个）
    // 2. 创建新套餐
    // 3. 租户订阅套餐
    // 4. 查询租户订阅
    // 5. 更新套餐
    // 6. 删除（软删除）套餐
}
```

---

## 七、成功标志

完成以下检查项视为成功：

- [ ] 数据库中有 `subscription_plans` 表
- [ ] `subscription_plans` 表有 5 行数据
- [ ] `billing_configs` 表有3个新字段
- [ ] `GET /api/admin/subscription-plans` 返回 5 个套餐
- [ ] `GET /api/admin/subscription-plans/1` 返回单个套餐详情
- [ ] 可以成功订阅套餐（`POST /tenants/{id}/subscribe`）
- [ ] 可以查询租户订阅（`GET /tenants/{id}/subscription`）
- [ ] 服务日志无ERROR

---

## 八、关键文件清单

| 文件 | 状态 | 说明 |
|------|------|------|
| `db/migrations/366_subscription_plans.sql` | ✅ 已创建 | 迁移脚本（CREATE + INSERT × 5） |
| `admin/subscription_plans.go` | ✅ 已实现 | API处理函数（8个端点） |
| `admin/billing_handlers.go` | ✅ 已修改 | 路由注册（+4行） |
| `docs/billing-subscription-plans-design.md` | ✅ 已创建 | 完整技术设计文档 |
| `admin/subscription_plans_test.go` | ⏳ 待编写 | 集成测试 |
| `web/src/views/SubscriptionPlansView.vue` | ⏳ 待开发 | 前端管理页面 |

---

## 九、联系方式

如遇到问题，请检查：

1. **数据库连接**: `psql -h 172.16.2.210 -U postgres -d llm_gateway -c "\conninfo"`
2. **服务日志**: `journalctl -u llm-gateway-go@a -f`
3. **API响应**: `curl -v http://localhost:8080/api/admin/subscription-plans -H "Authorization: Bearer $TOKEN"`

预计总耗时：**15-20分钟**（数据库迁移5分钟 + 服务重启3分钟 + API验证3-5分钟 + 排查时间5分钟）
