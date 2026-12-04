# Week 1 Day 2: 窗口配额指标验证方案

**目标**: 验证 Prometheus 指标采集器能正确收集窗口配额数据  
**日期**: 2026-12-04  
**状态**: 🔨 **待执行**

---

## 📋 验证前提

### ✅ 已完成 (Day 1)
- [x] `WindowQuotaConfigLister` 接口实现
- [x] `collectMetrics()` 函数集成窗口配额采集
- [x] `SetupCronJobs()` 参数传递链路打通
- [x] 单元测试全部通过

### 🎯 Day 2 目标
验证指标采集器在**真实环境**（154/245/211）能正常工作。

---

## 🔧 验证步骤

### Step 1: 检查现有租户窗口配额配置

**目标**: 确认数据库中是否已有配置了窗口配额的租户。

**操作**:
```bash
# 连接到测试环境数据库（例如 154）
psql -h 172.16.2.210 -p 5432 -U postgres -d llm_gateway

# 查询已配置窗口配额的租户
SELECT 
    tenant_id,
    billing_mode,
    engine_config->'window_quotas' as window_quotas
FROM billing_configs
WHERE engine_config->>'window_quotas' IS NOT NULL
  AND jsonb_array_length(engine_config->'window_quotas') > 0;
```

**预期结果**:
- 如果有租户: 记录租户 ID 和窗口配置，跳到 Step 2
- 如果没有: 执行 Step 1.1 创建测试租户

---

### Step 1.1: 创建测试租户配置 (如需要)

**SQL 脚本**:
```sql
-- 创建测试租户 "metrics-test-tenant"
INSERT INTO tenants (code, name, created_at, updated_at)
VALUES ('metrics-test', 'Metrics Test Tenant', NOW(), NOW())
ON CONFLICT (code) DO NOTHING;

-- 配置窗口配额（five_hour 窗口，limit=1000000，warn策略）
INSERT INTO billing_configs (
    tenant_id, 
    billing_mode, 
    engine_config,
    created_at,
    updated_at
)
VALUES (
    'metrics-test',
    'token_plan',
    jsonb_build_object(
        'monthly_credits', 10000000,
 'window_quotas', jsonb_build_array(
     jsonb_build_object(
         'window', 'five_hour',
  'limit_credits', 1000000,
  'overage_policy', 'warn'
     ),
     jsonb_build_object(
  'window', 'weekly',
         'limit_credits', 5000000,
         'overage_policy', 'block'
     )
        )
    ),
    NOW(),
    NOW()
)
ON CONFLICT (tenant_id) DO UPDATE
SET engine_config = EXCLUDED.engine_config,
    updated_at = NOW();
```

**验证插入成功**:
```sql
SELECT tenant_id, engine_config->'window_quotas' FROM billing_configs WHERE tenant_id = 'metrics-test';
```

---

### Step 2: 生成配额使用数据

**目标**: 让租户产生一些使用量，以便采集器有数据可采集。

**方法 A: 使用 API 发送请求**
```bash
# 使用测试租户的 API Key 发送 100 次请求
for i in {1..100}; do
  curl -X POST http://llmgo.kxpms.cn/v1/chat/completions \
    -H "Authorization: Bearer <TENANT_API_KEY>" \
    -H "Content-Type: application/json" \
    -d '{
      "model": "gpt-4o-mini",
      "messages": [{"role":"user","content":"Hello"}],
      "max_tokens": 100
    }'
  sleep 1
done
```

**方法 B: 直接写入数据库 (用于快速测试)**
```sql
-- 插入模拟的窗口用量记录
INSERT INTO window_quota_usage (
    tenant_id,
    window_kind,
    window_start,
    tokens_used,
    created_at
)
VALUES 
    ('metrics-test', 'five_hour', date_trunc('hour', NOW() - interval '5 hours'), 350000, NOW()),
    ('metrics-test', 'weekly', date_trunc('week', NOW()), 1200000, NOW());
```

---

### Step 3: 等待采集器触发

**说明**: `collectMetrics()` 每分钟运行一次（由 cron.go 中的 ticker 控制）。

**操作**:
```bash
# 等待 1-2 分钟，让采集器至少运行一次

# 查看服务端日志，确认采集器运行
tail -f /path/to/gateway.log | grep "billing metrics"
```

**预期日志输出**:
```
INFO  billing cron: starting metrics collection
DEBUG billing metrics: collecting window quota usage tenant_id=metrics-test window=five_hour
```

如果看到 WARN 日志：
```
WARN  billing metrics: failed to list window configs error="..."
```
需要排查数据库连接或查询问题。

---

### Step 4: 验证 Prometheus 指标暴露

**目标**: 确认 `/metrics` 端点能输出窗口配额指标。

**操作**:
```bash
# 方法 1: 本地测试环境
curl -s http://localhost:8080/metrics | grep billing_window_quota

# 方法 2: 154 环境
curl -s http://llmgo.kxpms.cn/metrics | grep billing_window_quota

# 方法 3: 使用 jq 格式化查看
curl -s http://llmgo.kxpms.cn/metrics | \
  grep billing_window_quota | \
  sort | \
  head -20
```

**预期输出示例**:
```
# HELP billing_window_quota_usage_ratio Window quota usage ratio (0.0-1.0)
# TYPE billing_window_quota_usage_ratio gauge
billing_window_quota_usage_ratio{overage_policy="warn",tenant_id="metrics-test",window="five_hour"} 0.35

# HELP billing_window_quota_remaining_tokens Window quota remaining tokens
# TYPE billing_window_quota_remaining_tokens gauge
billing_window_quota_remaining_tokens{overage_policy="warn",tenant_id="metrics-test",window="five_hour"} 650000
```

**关键验证点**:
- ✅ 指标名称正确: `billing_window_quota_usage_ratio` 和 `billing_window_quota_remaining_tokens`
- ✅ label 包含: `tenant_id`, `window`, `overage_policy`
- ✅ 值合理: 
  - `usage_ratio` 在 0.0-1.0 之间
  - `remaining_tokens` = `limit_credits - used`

---

### Step 5: 验证指标数值正确性

**操作**: 手动计算并对比

```bash
# 1. 查询数据库中的配置和使用量
psql -h 172.16.2.210 -U postgres -d llm_gateway -c "
SELECT 
    tenant_id,
    (engine_config->'window_quotas'->0->>'limit_credits')::bigint as limit,
    (SELECT SUM(tokens_used) FROM window_quota_usage 
     WHERE tenant_id = 'metrics-test' 
       AND window_kind = 'five_hour'
       AND window_start >= date_trunc('hour', NOW() - interval '5 hours')
    ) as used
FROM billing_configs
WHERE tenant_id = 'metrics-test';
"

# 2. 计算预期值
# usage_ratio = used / limit
# remaining = limit - used

# 3. 对比 Prometheus 指标值
curl -s http://llmgo.kxpms.cn/metrics | \
  grep 'billing_window_quota.*metrics-test.*five_hour'
```

**通过标准**:
- 实际 usage_ratio 与计算值误差 < 0.01
- 实际 remaining_tokens 与计算值误差 < 100 (容许时间窗口边界误差)

---

## 🐛 故障排查

### 问题 1: `/metrics` 端点无窗口配额指标

**可能原因**:
1. 采集器未运行 (cron jobs 未启动)
2. 数据库中无配置的租户
3. `WindowQuotaConfigLister` 接口未实现

**排查步骤**:
```bash
# 1. 检查 cron jobs 是否启动
grep "SetupCronJobs" /path/to/gateway.log

# 2. 验证数据库连接
psql -h <host> -U postgres -d llm_gateway -c "SELECT COUNT(*) FROM billing_configs;"

# 3. 检查代码中 billingStack.Windows 是否为 nil
# (查看 main.go 第 3081 行附近的日志)
```

---

### 问题 2: 指标值始终为 0

**可能原因**:
1. `window_quota_usage` 表中无数据
2. 时间窗口计算错误
3. `GetWindowUsage()` 查询失败

**排查步骤**:
```sql
-- 检查使用量表
SELECT * FROM window_quota_usage 
WHERE tenant_id = 'metrics-test' 
ORDER BY created_at DESC 
LIMIT 10;

-- 检查窗口时间范围
SELECT 
    window_kind,
    window_start,
    tokens_used,
    NOW() - window_start as age
FROM window_quota_usage
WHERE tenant_id = 'metrics-test';
```

---

### 问题 3: 采集器日志报错

**常见错误**:
```
WARN billing metrics: failed to list window configs error="nil pool"
```
**原因**: 数据库连接池未初始化  
**解决**: 检查 `billingStack` 初始化逻辑

```
WARN billing metrics: failed to collect window quota usage ... error="invalid window kind"
```
**原因**: 配置中的 `window` 字段不是 "five_hour" / "weekly" / "monthly"  
**解决**: 修正数据库中的配置

---

## ✅ 验证通过标准

### Day 2 完成条件

- [ ] 至少 1 个租户配置了窗口配额
- [ ] 该租户产生了可观测的使用量
- [ ] `/metrics` 端点能输出 `billing_window_quota_*` 指标
- [ ] 指标 label 完整 (tenant_id, window, overage_policy)
- [ ] 指标值与数据库计算值一致（误差 < 1%）
- [ ] 服务端日志无 ERROR（WARN 可容许）

### 可选加分项

- [ ] 多个租户的指标都能正确采集
- [ ] 多个窗口类型 (five_hour/weekly/monthly) 都有数据
- [ ] 在 Grafana 中能看到图表（提前完成 Day 3 部分工作）

---

## 📊 验证结果记录模板

```markdown
# Week 1 Day 2 验证结果

**执行时间**: 2026-12-04 HH:MM  
**环境**: 154 / 245 / 211  
**执行人**: @xutaohuang

## Step 1: 租户配置检查
- 已有租户数量: N 个
- 测试租户: `metrics-test`
- 窗口配置: 
  - five_hour: limit=1000000, policy=warn
  - weekly: limit=5000000, policy=block

## Step 2: 使用量生成
- 方法: API 请求 / 直接写库
- 生成请求数: 100 次
- 实际消耗 tokens: ~50000

## Step 3: 采集器触发
- 等待时间: 2 分钟
- 日志输出: ✅ 正常 / ❌ 有错误
- 错误信息: (如有)

## Step 4: 指标暴露验证
```bash
$ curl -s http://llmgo.kxpms.cn/metrics | grep billing_window_quota
billing_window_quota_usage_ratio{...} 0.05
billing_window_quota_remaining_tokens{...} 950000
```

## Step 5: 数值正确性
- 数据库查询: used=50000, limit=1000000
- 计算值: ratio=0.05, remaining=950000
- 指标值: ratio=0.05, remaining=950000
- 结论: ✅ 一致

## 通过标准
- [x] 所有 5 个验证步骤完成
- [x] 指标值正确
- [x] 无阻塞性错误

## 遗留问题
- (如有)

---
**结论**: ✅ Week 1 Day 2 验证通过
```

---

## 🚀 下一步 (Week 1 Day 3)

验证通过后，进入 **Grafana 告警规则配置**:
1. 创建 Grafana dashboard
2. 配置告警规则（usage_ratio > 0.8 / remaining < 100000）
3. 测试告警触发

---

**文档版本**: v1.0  
**最后更新**: 2026-12-04
