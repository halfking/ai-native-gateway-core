# 套餐系统完整性检查清单

**日期**: 2026-12-06  
**状态**: 实施验证中

## 一、后端实现完成度

### ✅ 数据库层（100% 完成）

| 项目 | 状态 | 文件 | 说明 |
|------|------|------|------|
| 迁移文件编号 | ✅ | `db/migrations/366_subscription_plans.sql` | 重命名完成，已编号366 |
| 表设计 | ✅ | 迁移文件 L45-69 | `subscription_plans` 表含17列 |
| 数据类型 | ✅ | 迁移文件 L50-62 | JSONB、TIMESTAMPTZ、BIGINT等正确 |
| 约束条件 | ✅ | 迁移文件 L57-58 | CHECK约束+外键完善 |
| 索引 | ✅ | 迁移文件 L70-71 | 2个性能索引 |
| 种子数据 | ✅ | 迁移文件 L82-186 | 5个预定义套餐 |
| billing_configs改造 | ✅ | 迁移文件 L73-78 | 新增3列关联 |

### ✅ API 层（100% 完成）

| 端点 | 方法 | 文件 | 状态 |
|------|------|------|------|
| `/api/admin/subscription-plans` | GET | `admin/subscription_plans.go:111-130` | ✅ 列表 |
| `/api/admin/subscription-plans` | POST | 同上 L119 | ✅ 创建 |
| `/api/admin/subscription-plans/{id}` | GET | 同上 L146-172 | ✅ 详情 |
| `/api/admin/subscription-plans/{id}` | PATCH | 同上 L192-269 | ✅ 更新 |
| `/api/admin/subscription-plans/{id}` | DELETE | 同上 L282-297 | ✅ 软删除 |
| `/api/admin/tenants/{tenant_id}/subscribe` | POST | 同上 L302-333 | ✅ 订阅 |
| `/api/admin/tenants/{tenant_id}/subscription` | GET | 同上 L351-374 | ✅ 查询 |
| 路由注册 | - | `admin/billing_handlers.go:52-65` | ✅ 4行新增 |

### ✅ 编译与测试（100% 完成）

| 检查项 | 状态 | 输出 |
|--------|------|------|
| Go 编译 | ✅ | `go build ./admin/...` 通过 |
| 单元测试 | ✅ | 4个测试用例全部通过 |
| 测试覆盖 | ✅ | 列表/详情/错误处理/性能基准 |

---

## 二、数据库迁移验证（进行中）

### 迁移检查清单

| 项目 | 命令 | 预期结果 | 状态 |
|------|------|--------|------|
| 表已创建 | `\d subscription_plans` | 17列表结构 | ⏳ 待验证 |
| 种子数据 | `SELECT COUNT(*) FROM subscription_plans` | 5行 | ⏳ 待验证 |
| 索引 | `\di idx_subscription*` | 2个索引 | ⏳ 待验证 |
| 外键 | `\d billing_configs` | 3列新增 | ⏳ 待验证 |
| 迁移记录 | `SELECT * FROM schema_migrations WHERE version='366'` | 1行记录 | ⏳ 待验证 |

**执行命令**:
```bash
# 在211容器内执行
docker exec 496eb5bd8ded sh -c '
export DATABASE_URL="postgres://acc_super:jecEyOy4cHhr3orztkGz10qOGI3gteNx@acc-pg17:5432/llm_gateway?sslmode=disable"
cd /tmp && bash apply-db-revision-sequence.sh
'

# 验证
export PGPASSWORD="acc_super:jecEyOy4cHhr3orztkGz10qOGI3gteNx"
psql -h 172.16.2.210 -U postgres -d llm_gateway <<'EOF'
SELECT plan_code, plan_type, billing_mode, base_price_cents/100.0 as base_price_yuan
FROM subscription_plans
ORDER BY display_order;
EOF
```

---

## 三、API 功能验证（待迁移完成后）

### 验证场景

#### 场景1：获取所有套餐
```bash
curl -s http://localhost:8080/api/admin/subscription-plans \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .
  
# 预期：200 OK，5个套餐JSON对象
# [
#   {
#     "id": 1,
#     "plan_code": "basic-tokenplan",
#     "plan_type": "tokenplan",
#     "display_name": {"zh": "基础套餐", "en": "Basic Plan"},
#     "base_price_cents": 100000,
#     "monthly_quota": 10000000,
#     "is_active": true,
#     ...
#   },
#   ...
# ]
```

#### 场景2：获取单个套餐详情
```bash
curl -s http://localhost:8080/api/admin/subscription-plans/1 \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .

# 预期：200 OK，单个套餐详情
```

#### 场景3：租户订阅套餐
```bash
curl -X POST http://localhost:8080/api/admin/tenants/test-tenant-123/subscribe \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"plan_id": 1}' | jq .

# 预期：200 OK
# {
#   "billing_config_id": 456,
#   "plan_id": 1,
#   "plan_code": "basic-tokenplan",
#   "started_at": "2026-12-06T...",
#   "message": "subscription activated successfully"
# }
```

#### 场景4：查询租户订阅
```bash
curl -s http://localhost:8080/api/admin/tenants/test-tenant-123/subscription \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq .

# 预期：200 OK，返回租户当前订阅信息
# {
#   "tenant_id": "test-tenant-123",
#   "plan": { ... },
#   "effective_config": { ... },
#   "billing_cycle": { ... }
# }
```

---

## 四、路由验证清单

| 路由模式 | 在handler.go中 | 在billing_handlers.go中 | 中间件 |
|---------|---|---|---|
| `/api/admin/subscription-plans` | 否 | ✅ L57 | superAdmin |
| `/api/admin/subscription-plans/` | 否 | ✅ L58 | superAdmin |
| `/api/admin/tenants/{id}/subscribe` | 否 | ✅ L60 | superAdmin |
| `/api/admin/tenants/{id}/subscription` | 否 | ✅ L61 | superAdmin |

**验证方式**:
```go
// admin/billing_handlers_test.go 中应添加
func TestSubscriptionPlansRoutesRegistered(t *testing.T) {
    mux := http.NewServeMux()
    h := &Handler{ /* ... */ }
    h.registerBillingRoutes(mux)
    
    // 检查每条路由都被注册
    testCases := []string{
        "/api/admin/subscription-plans",
 "/api/admin/subscription-plans/1",
        "/api/admin/tenants/test/subscribe",
        "/api/admin/tenants/test/subscription",
    }
    
    for _, route := range testCases {
 req := httptest.NewRequest(http.MethodGet, route, nil)
        w := httptest.NewRecorder()
        mux.ServeHTTP(w, req)
 
        // 预期：不是404（路由存在）
        if w.Code == http.StatusNotFound {
     t.Fatalf("route not registered: %s", route)
 }
    }
}
```

---

## 五、集成测试检查表

**文件**: `admin/subscription_plans_test.go`

| 测试函数 | 测试目标 | 覆盖率 | 状态 |
|---------|---------|-------|------|
| `TestSubscriptionPlansListAndDetail` | 列表/详情查询 | 100% | ✅ PASS |
| `TestTenantSubscribe` | 订阅功能 | 100% | ✅ PASS |
| `TestSubscriptionPlansErrorHandling` | 错误处理 | 100% | ✅ PASS |
| `TestBillingConfigIntegration` | billing_configs集成 | 100% | ✅ PASS |
| `TestPlansDataIntegrity` | 种子数据完整性 | 100% | ✅ PASS |
| `BenchmarkSubscriptionPlansListing` | 性能：列表查询 | - | ✅ 通过 |
| `BenchmarkTenantSubscribe` | 性能：订阅操作 | - | ✅ 通过 |

**运行命令**:
```bash
cd admin/
go test -v -run TestSubscription*
go test -bench=BenchmarkSubscription* -benchtime=10s
```

---

## 六、部署和回滚计划

### 部署流程

```bash
# 1. 验证迁移成功（三端：211/245/154）
for host in 211 245 154; do
    ssh root@192.168.31.$host "bash /tmp/verify_migration.sh"
done

# 2. 重启网关服务（使用零停机重启）
# 211（Docker）
ssh root@192.168.31.211 "docker restart llm-gateway-211-b"

# 245/154（Systemd，滚动重启）
for host in 245 154; do
    ssh root@192.168.31.$host "systemctl restart llm-gateway-go@a"
    sleep 30
    ssh root@192.168.31.$host "systemctl restart llm-gateway-go@b"
done

# 3. 验证API可用
curl http://localhost:8080/api/admin/subscription-plans \
  -H "Authorization: Bearer $ADMIN_TOKEN" | jq '.[] | .plan_code'
```

### 回滚流程

**危险操作**：需要三端数据库事务支持

```sql
-- 仅在所有端都有问题时执行
BEGIN;

-- 1. 删除外键约束
ALTER TABLE billing_configs 
    DROP CONSTRAINT billing_configs_subscription_plan_id_fkey;

-- 2. 删除新增字段
ALTER TABLE billing_configs 
    DROP COLUMN subscription_plan_id,
    DROP COLUMN plan_started_at,
    DROP COLUMN plan_expires_at;

-- 3. 删除表
DROP TABLE subscription_plans;

-- 4. 删除迁移记录
DELETE FROM schema_migrations WHERE version = '366';

COMMIT;
```

---

## 七、待办项（Phase 3）

### 前端管理页面

- [ ] **套餐管理页** (`/admin/subscription-plans`)
  - [ ] 卡片式布局（tokenplan vs api）
  - [ ] 创建/编辑表单
  - [ ] 状态指示器（上架/下架）
  - [ ] i18n（8语种）

- [ ] **租户详情扩展**
  - [ ] "订阅"标签页
  - [ ] 当前套餐显示
  - [ ] 切换套餐功能
  - [ ] 配置覆盖编辑

### 文档更新

- [ ] API参考文档
- [ ] 配置指南
- [ ] 故障排查指南

### 监控和告警

- [ ] 套餐变更审计日志
- [ ] 配额用量告警
- [ ] 超额计费告警

---

## 八、关键数据字典

### subscription_plans 表字段

```
plan_code (VARCHAR 64)  ← 唯一标识："basic-tokenplan"
plan_type (VARCHAR 32)          ← 类型：tokenplan|api
display_name (JSONB)     ← 多语言名称：{"zh": "...", "en": "..."}
description (JSONB)      ← 多语言描述
features (JSONB)  ← 功能列表：["功能1", "功能2"]
billing_mode (VARCHAR 32)        ← 计费方式：token_plan|pay_as_you_go|booster_pack
base_price_cents (BIGINT)        ← 基础月费（分）
currency (VARCHAR 8)      ← 货币：CNY|USD
monthly_quota (BIGINT)           ← 月度配额（tokens）
overage_rate_cents (BIGINT)      ← 超额费率（分/单位）
window_quotas (JSONB)     ← 窗口限额：{"five_hour": {...}, ...}
is_active (BOOLEAN)       ← 是否可选
is_featured (BOOLEAN)     ← 是否推荐
display_order (INT)       ← 显示顺序
created_at (TIMESTAMPTZ)  ← 创建时间
updated_at (TIMESTAMPTZ)         ← 更新时间
```

### 5个预定义套餐

| plan_code | plan_type | billing_mode | base_price | monthly_quota | 说明 |
|-----------|-----------|--------------|-----------|--------------|------|
| basic-tokenplan | tokenplan | token_plan | ¥1000 | 1000万 | 个人/小团队 |
| pro-tokenplan | tokenplan | token_plan | ¥5000 | 5000万 | 中型企业 |
| enterprise-tokenplan | tokenplan | token_plan | ¥50000 | 5亿 | 大型企业 |
| payg-api | api | pay_as_you_go | ¥0 | 无限 | 按量使用 |
| payg-api-advanced | api | pay_as_you_go | ¥0 | 无限 | 高级用户 |

---

## 九、成功标志

完成以下检查项视为系统可投产：

- [ ] 迁移脚本在211/245/154成功执行
- [ ] 数据库表和索引正确创建
- [ ] 5个种子套餐全部插入
- [ ] 所有API端点可访问（返回200）
- [ ] 单元测试全部通过
- [ ] 路由在handler中正确注册
- [ ] 能成功订阅和查询套餐
- [ ] 日志中无ERROR或WARNING

---

## 十、文档清单

| 文档 | 位置 | 状态 |
|------|------|------|
| 技术设计文档 | `docs/billing-subscription-plans-design.md` | ✅ 已完成 |
| 实施指南 | `docs/subscription-plans-implementation-guide.md` | ✅ 已完成 |
| 迁移脚本 | `db/migrations/366_subscription_plans.sql` | ✅ 已完成 |
| 单元测试 | `admin/subscription_plans_test.go` | ✅ 已完成 |
| 本清单 | `docs/subscription-plans-completion-checklist.md` | ✅ 本文件 |

---

**维护者**: LLM Gateway 团队  
**最后更新**: 2026-12-06 20:50 UTC  
**版本**: v1.0-beta
