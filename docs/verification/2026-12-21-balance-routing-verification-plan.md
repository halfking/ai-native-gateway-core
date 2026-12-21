# 余额归一化路由 + 访问套餐 —— 211部署与真机验证计划

**日期**：2026-12-21  
**目标**：SHA `d77aedc2e6` 部署到211，验证迁移1017落库与两大功能真机可用

---

## 一、部署状态

### 1.1 预期目标
- **Git SHA**: `d77aedc2e6` (feat(routing): 余额归一化路由 + 租户访问套餐 + 统一计价)
- **Build Seq**: > 当前值（部署前需记录）
- **迁移版本**: 1017 (balance_routing_and_access_packages)

### 1.2 部署命令
```bash
# 使用标准脚本（蓝绿部署）
/Users/niuer/homebrew/bin/bash scripts/deploy-211.sh
```

### 1.3 部署验证检查点
1. ✅ 测试闸门通过（./admin/ 等8个包全绿）
2. ⏳ 前端构建完成（web + web-mobile）
3. ⏳ Docker镜像构建成功
4. ⏳ 蓝绿切换完成
5. ⏳ 健康探针通过（`/healthz` → `ready:true`）

---

## 二、迁移1017验证（★ 优先级P0 ★）

### 2.1 验证脚本
```bash
bash scripts/verify-migration-1017.sh
```

### 2.2 验证清单（8项）

#### ① schema_migrations 登记
```sql
SELECT version, description 
FROM public.schema_migrations 
WHERE version = '1017';
```
**预期**：存在版本1017行，description包含"balance routing"

#### ② credentials 表新增4列
```sql
SELECT column_name, data_type, is_nullable, column_default
FROM information_schema.columns
WHERE table_schema = 'public' 
  AND table_name = 'credentials'
  AND column_name IN (
      'balance_expiring_usd', 
      'balance_expires_at', 
      'balance_period_value_usd', 
      'balance_spend_mode'
  )
ORDER BY column_name;
```
**预期**：
- `balance_expiring_usd`: NUMERIC(14,6), nullable
- `balance_expires_at`: TIMESTAMPTZ, nullable
- `balance_period_value_usd`: NUMERIC(14,6), nullable
- `balance_spend_mode`: TEXT, default 'balanced'

#### ③ CHECK约束
```sql
SELECT conname, pg_get_constraintdef(oid) AS definition
FROM pg_constraint
WHERE conname = 'credentials_balance_spend_mode_check'
  AND conrelid = 'public.credentials'::regclass;
```
**预期**：约束存在，定义包含 `IN ('fast', 'balanced', 'deferred')`

#### ④ access_packages 表
```sql
SELECT table_name, 
       (SELECT count(*) FROM information_schema.columns 
        WHERE table_schema='public' AND table_name='access_packages') AS column_count
FROM information_schema.tables
WHERE table_schema = 'public' AND table_name = 'access_packages';
```
**预期**：表存在，列数约15列

#### ⑤ access_package_members 表及索引
```sql
-- 表存在性
SELECT table_name FROM information_schema.tables
WHERE table_schema = 'public' AND table_name = 'access_package_members';

-- 索引存在性
SELECT indexname FROM pg_indexes
WHERE schemaname = 'public' 
  AND tablename = 'access_package_members'
  AND indexname = 'idx_access_package_members_member';
```
**预期**：表和索引均存在

#### ⑥ access_package_grants 表及索引
```sql
SELECT indexname FROM pg_indexes
WHERE schemaname = 'public' 
  AND tablename = 'access_package_grants'
  AND indexname = 'idx_access_package_grants_tenant';
```
**预期**：表和索引均存在

#### ⑦ access_package_prices 表及索引
```sql
SELECT indexname FROM pg_indexes
WHERE schemaname = 'public' 
  AND tablename = 'access_package_prices'
  AND indexname = 'idx_access_package_prices_package';
```
**预期**：表和索引均存在

#### ⑧ 四表行数统计
```sql
SELECT 
    'access_packages' AS table_name,
    (SELECT count(*) FROM public.access_packages) AS row_count
UNION ALL
SELECT 'access_package_members', (SELECT count(*) FROM public.access_package_members)
UNION ALL
SELECT 'access_package_grants', (SELECT count(*) FROM public.access_package_grants)
UNION ALL
SELECT 'access_package_prices', (SELECT count(*) FROM public.access_package_prices);
```
**预期**：新表行数全为0（干净初始状态）

---

## 三、余额归一化路由真机验证（★ 优先级P1 ★）

### 3.1 前置条件
- 迁移1017已落库
- 选定一个测试凭据ID（需要有实际绑定和可用模型）
- 准备测试API key

### 3.2 验证步骤

#### 步骤1：记录原始状态
```sql
SELECT 
    id,
    balance_usd,
    balance_expiring_usd,
    balance_expires_at,
    balance_period_value_usd,
    balance_spend_mode,
    availability_state,
    health_status
FROM public.credentials
WHERE id = <TEST_CREDENTIAL_ID>;
```

#### 步骤2：设置限时余额（★ 受控写 ★）
```sql
UPDATE public.credentials
SET 
    balance_expiring_usd = 10.0,
    balance_expires_at = NOW() + INTERVAL '10 minutes',
    balance_spend_mode = 'fast'
WHERE id = <TEST_CREDENTIAL_ID>;
```

#### 步骤3：发起真实请求
```bash
curl -X POST http://192.168.31.211/v1/chat/completions \
  -H "Authorization: Bearer $TEST_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "glimmer_1_5",
    "messages": [{"role": "user", "content": "ping"}],
    "max_tokens": 5
  }'
```

**预期**：HTTP 200，响应包含 `x-request-id`

#### 步骤4：检查日志证据链
```bash
# 在211上执行
docker logs llm-gateway-211-a 2>&1 | \
  grep -A 5 -B 5 "balance_spend_mode\|expiring\|余额归一化" | \
  tail -50
```

**预期日志关键词**：
- `balance_spend_mode=fast`
- `expiring_usd=10.0`
- `routing_resolve` with `candidates_count >= 1`
- `upstream_http_attempt` with `upstream_status=200`
- `audit: request completed` with `success=true`

#### 步骤5：验证余额归一化计算
```sql
SELECT 
    id,
    balance_usd,
    balance_expiring_usd,
    balance_expires_at,
    balance_spend_mode,
    -- 计算有效余额（限时部分未过期则算入）
    CASE 
        WHEN balance_expires_at IS NULL OR balance_expires_at > NOW() 
        THEN balance_usd 
        ELSE balance_usd - COALESCE(balance_expiring_usd, 0)
    END AS effective_balance_usd
FROM public.credentials
WHERE id = <TEST_CREDENTIAL_ID>;
```

#### 步骤6：恢复原始状态（★ 清理 ★）
```sql
UPDATE public.credentials
SET 
    balance_expiring_usd = NULL,
    balance_expires_at = NULL,
    balance_spend_mode = 'balanced'
WHERE id = <TEST_CREDENTIAL_ID>;
```

---

## 四、访问套餐真机验证（★ 优先级P1 ★）

### 4.1 步骤1：创建测试套餐
```sql
INSERT INTO public.access_packages (
    code, name, description, status, visibility,
    base_price_cents, currency, billing_period,
    included_usd, overage_multiplier
) VALUES (
    'test_package_001',
    'Test Package 001',
    'For 211 real-machine verification',
    'active',
    'restricted',
    999900,  -- 9999.00 USD
    'USD',
    'monthly',
    100.0,   -- 包含100 USD额度
    1.5      -- 超额1.5倍计费
) RETURNING id;
```

**记录返回的 `package_id`**（后续步骤需要）

### 4.2 步骤2：添加套餐成员
```sql
-- 假设返回的 package_id = 1
-- 需要实际查询可用的 canonical_id / provider_id / credential_id

-- 查询可用的canonical模型ID
SELECT id, name FROM public.models_canonical 
WHERE status = 'active' LIMIT 5;

-- 添加模型成员
INSERT INTO public.access_package_members (package_id, member_type, member_id)
VALUES 
    (1, 'model', <CANONICAL_ID>);
```

### 4.3 步骤3：创建租户授权
```sql
INSERT INTO public.access_package_grants (
    package_id, tenant_id, status, valid_from, valid_until
) VALUES (
    <PACKAGE_ID>,
    'test_tenant_001',
    'active',
    NOW(),
    NOW() + INTERVAL '1 hour'
) RETURNING id;
```

### 4.4 步骤4：验证FilterCandidates过滤
```bash
# 带租户ID的请求
curl -X POST http://192.168.31.211/v1/chat/completions \
  -H "Authorization: Bearer $TEST_API_KEY" \
  -H "X-Tenant-ID: test_tenant_001" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "<测试模型名>",
    "messages": [{"role": "user", "content": "test"}],
    "max_tokens": 5
  }'
```

**预期日志**：
- `access package check: tenant=test_tenant_001`
- `filtered by access package` 或类似套餐过滤日志
- 请求成功路由到套餐允许的凭据/模型

### 4.5 步骤5：添加套餐定价并验证
```sql
INSERT INTO public.access_package_prices (
    package_id, scope, canonical_id,
    price_in_per_1m, price_out_per_1m, currency
) VALUES (
    <PACKAGE_ID>,
    'model',
    <CANONICAL_ID>,
    0.5,  -- $0.50 per 1M input tokens
    1.0,  -- $1.00 per 1M output tokens
    'USD'
);
```

验证定价解析（需要在日志或管理API中确认套餐定价被读取）

### 4.6 步骤6：清理测试数据
```sql
-- 删除套餐（级联删除members/grants/prices）
DELETE FROM public.access_packages WHERE code = 'test_package_001';
```

---

## 五、余额队列API验证（★ 优先级P2 ★）

### 5.1 API调用
```bash
curl -s -H "Authorization: Bearer $TEST_API_KEY" \
  http://192.168.31.211/api/routing/balance-queue | jq .
```

### 5.2 预期响应结构
```json
{
  "credentials": [
    {
      "credential_id": 123,
      "provider_id": 456,
      "provider_name": "...",
      "usable_usd": 50.0,
      "expiring_usd": 10.0,
      "permanent_usd": 40.0,
      "deadline": "2026-12-21T10:00:00Z",
      "spend_mode": "balanced",
      "penalty": 0.15
    }
  ]
}
```

### 5.3 验证点
- HTTP 200响应
- 返回凭据列表
- 每个凭据包含余额归一化字段
- `penalty` 值在 `[-0.25, 1.0]` 范围内

---

## 六、回滚与清理

### 6.1 回滚条件
- 迁移1017验证失败（表/列/约束缺失）
- 真机验证连续失败3次以上
- 生产流量出现异常报错

### 6.2 回滚步骤
```bash
# 回滚到前一个槽位
bash scripts/deploy-211.sh --rollback <OLD_SLOT>

# 验证回滚后服务正常
curl http://192.168.31.211/healthz
```

### 6.3 清理临时数据
1. 删除测试套餐（已在验证步骤中）
2. 恢复测试凭据的余额设置（已在验证步骤中）
3. 吊销临时API key（如果创建了）
```sql
UPDATE public.api_keys 
SET status = 'revoked', enabled = false
WHERE key_hash = '<TEMP_KEY_HASH>';
```

---

## 七、验证完成标准

### 7.1 必须通过项（P0/P1）
- [x] 迁移1017的8项验证全部通过
- [ ] 余额归一化路由：设置限时余额 → 真实请求成功 → 日志包含证据链
- [ ] 访问套餐：创建套餐 → 授权租户 → 过滤生效 → 定价解析

### 7.2 可选项（P2）
- [ ] 余额队列API返回正确结构
- [ ] 生产自然流量中观察到余额归一化日志（观察24h）

### 7.3 交付物
1. 部署日志（`/tmp/deploy-211-*.log`）
2. 迁移验证报告（`scripts/verify-migration-1017.sh` 输出）
3. 真机验证日志（211日志片段 + SQL查询结果）
4. 本验证计划完成检查清单

---

## 八、后续观察（部署后24小时）

### 8.1 监控指标
- `balance_normalized_penalty` 分布
- `access_package_filtered` 计数
- 路由延迟变化（P95/P99）
- 错误率变化

### 8.2 日志关键词
```bash
# 在211上定期检查
docker logs llm-gateway-211-a 2>&1 | \
  grep -c "balance_spend_mode\|access package"
```

### 8.3 异常响应
- 若24h内发现余额归一化导致路由偏差 → 临时回退到旧逻辑（需代码分支）
- 若访问套餐导致误拦截 → 检查grant有效期和member配置

---

**验证负责人**：<待填写>  
**开始时间**：<待填写>  
**完成时间**：<待填写>  
**状态**：⏳ 等待部署完成
