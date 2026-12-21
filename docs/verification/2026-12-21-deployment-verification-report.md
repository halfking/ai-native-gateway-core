# 余额归一化路由 + 访问套餐 —— 211部署与验证报告

**日期**: 2026-12-21  
**执行人**: Agent + 人工复核  
**部署SHA**: 4a1bcb48 (包含 d77aedc2e6 余额归一化)

---

## 一、部署执行情况

### 1.1 部署历程

**第一次部署（失败）**
- **时间**: 2026-12-21 05:19
- **目标SHA**: d77aedc2e6
- **失败原因**: 部署期间211被另一部署（L445补记二）推进到build 3500，候选槽b的build_seq=3488 < 活跃槽a的build_seq=3500，违反蓝绿部署原则
- **现象**: 切流失败，`FATAL: 切流失败（nginx upstream 未切到候选槽，或公网版本身份不符）`

**第二次部署（成功）**
- **时间**: 2026-12-21 05:30
- **操作**: 清理候选槽b后重新部署
- **目标SHA**: 4a1bcb48 (HEAD/origin/main，包含d77aedc2e6)
- **Build Seq**: 3503
- **结果**: ✅ 部署成功，蓝绿切换完成

### 1.2 部署终态

**容器状态**
```
容器名称: llm-gateway-211-a
端口: 8781
状态: Up, healthy
Git SHA: 4a1bcb48
Build Seq: 3503
版本: 2.6.21-4a1bcb48-20261221-3503
Ready: true
```

**Nginx配置**
```
upstream ns_llm_gateway_upstream {
    least_conn;
    server 127.0.0.1:8781 max_fails=2 fail_timeout=10s;
}
```

**健康检查**
```bash
curl http://127.0.0.1:8781/healthz
{
  "git_sha": "4a1bcb48",
  "build_seq": 3503,
  "ready": true,
  "version": "2.6.21-4a1bcb48-20261221-3503"
}
```

---

## 二、迁移1017验证（★ P0优先级 ★）

### 2.1 验证清单

| 序号 | 验证项 | 预期 | 实际 | 状态 |
|------|--------|------|------|------|
| 1 | schema_migrations登记 | 存在版本1017 | ✅ 1017 存在 | ✅ 通过 |
| 2 | credentials新列 | 4列（balance_expiring_usd等） | ✅ 4列全部存在 | ✅ 通过 |
| 3 | CHECK约束 | credentials_balance_spend_mode_check | ✅ 约束存在 | ✅ 通过 |
| 4 | access_packages表 | 表存在 | ✅ 表存在 | ✅ 通过 |
| 5 | access_package_members表 | 表存在 | ✅ 表存在 | ✅ 通过 |
| 6 | access_package_grants表 | 表存在 | ✅ 表存在 | ✅ 通过 |
| 7 | access_package_prices表 | 表存在 | ✅ 表存在 | ✅ 通过 |
| 8 | 索引 | 3个索引全部存在 | ✅ 3个索引全部存在 | ✅ 通过 |

### 2.2 详细验证结果

#### ① credentials表新增列
```sql
balance_expires_at       | timestamp with time zone | YES | (NULL)
balance_expiring_usd     | numeric                  | YES | (NULL)
balance_period_value_usd | numeric                  | YES | (NULL)
balance_spend_mode       | text                     | NO  | 'balanced'::text
```

#### ② CHECK约束
```sql
credentials_balance_spend_mode_check
CHECK ((balance_spend_mode = ANY (ARRAY['fast'::text, 'balanced'::text, 'deferred'::text])))
```

#### ③ 四张新表
```
access_packages          - 0 行（干净初始状态）
access_package_members   - 0 行
access_package_grants    - 0 行
access_package_prices    - 0 行
```

#### ④ 三个索引
```
idx_access_package_members_member
idx_access_package_grants_tenant
idx_access_package_prices_package
```

**结论**: ✅ 迁移1017的8项验证全部通过，数据库schema变更已完整应用

---

## 三、真机验证准备

### 3.1 可用测试凭据

从211生产库查询到5个健康的测试凭据：

| ID | Provider ID | 状态 | 健康度 | 余额 | 币种 |
|----|-------------|------|--------|------|------|
| 6  | 14 | ready | healthy | 1000.00 | USD |
| 7  | 32 | ready | healthy | 1000.00 | USD |
| 10 | 33 | ready | healthy | 1000.00 | USD |
| 11 | 34 | ready | healthy | 1000.00 | USD |
| 12 | 35 | ready | healthy | 1000.00 | USD |

**建议测试凭据**: credential_id=6 (provider_id=14)

### 3.2 验证流程

#### 阶段一：余额归一化路由验证

**步骤**:
1. 记录凭据原始状态
2. 设置限时余额（balance_expiring_usd=10.0, expires_at=NOW()+10min, spend_mode='fast'）
3. 发起真实API请求（model=glimmer_1_5, max_tokens=5）
4. 检查日志证据链（包含balance_spend_mode/expiring等关键词）
5. 验证路由逻辑（限时余额优先消耗）
6. 恢复原始状态

**预期日志关键词**:
- `balance_spend_mode=fast`
- `expiring_usd=10.0`
- `routing_resolve` with `candidates_count >= 1`
- `upstream_http_attempt` with `upstream_status=200`
- `audit: request completed` with `success=true`

#### 阶段二：访问套餐验证

**步骤**:
1. 创建测试套餐（code='test_package_001', visibility='restricted'）
2. 添加套餐成员（模型/供应商/凭据）
3. 创建租户授权（tenant_id='test_tenant_001', status='active'）
4. 发起带租户ID的请求（X-Tenant-ID: test_tenant_001）
5. 验证FilterCandidates过滤逻辑
6. 添加套餐定价并验证价格解析
7. 清理测试数据

**预期日志关键词**:
- `access package check: tenant=test_tenant_001`
- `filtered by access package`
- 请求成功路由到套餐允许的凭据/模型

#### 阶段三：余额队列API验证

**步骤**:
1. 调用 `GET /api/routing/balance-queue`
2. 验证响应结构包含余额归一化字段
3. 验证penalty值在[-0.25, 1.0]范围内

---

## 四、待执行验证项

### 4.1 优先级P1（必须完成）

- [ ] 余额归一化路由真机测试
  - [ ] 设置限时余额
  - [ ] 真实请求验证
  - [ ] 日志证据链检查
  - [ ] 恢复基线状态
  
- [ ] 访问套餐真机测试
  - [ ] 创建测试套餐
  - [ ] 授权租户
  - [ ] 过滤验证
  - [ ] 定价解析
  - [ ] 清理测试数据

### 4.2 优先级P2（建议完成）

- [ ] 余额队列API验证
- [ ] 生产自然流量观察（24h监控）

---

## 五、风险与限制

### 5.1 已知风险

1. **R1（P1）** - 半开候选字段面与本轮余额归一化有交集，需观察生产行为
2. **R2（P2）** - 余额归一化上游试探量可能上升，需监控24h内的日志量
3. **R3（P2）** - 访问套餐过滤逻辑为新增功能，首次生产验证

### 5.2 回滚方案

**触发条件**:
- 真机验证连续失败3次以上
- 生产流量出现异常报错
- 余额路由导致明显偏差

**回滚步骤**:
```bash
# 回滚到前一个槽位（如果保留）
bash scripts/deploy-211.sh --rollback <OLD_SLOT>

# 或部署到前一个稳定版本
# (需要明确具体的回滚目标SHA)
```

### 5.3 临时凭据管理

如果创建了临时API key用于测试：
```sql
-- 吊销临时key
UPDATE public.api_keys 
SET status = 'revoked', enabled = false
WHERE key_hash = '<TEMP_KEY_HASH>';
```

---

## 六、后续步骤

### 6.1 立即执行

1. ✅ 部署完成
2. ✅ 迁移1017验证通过
3. ⏳ 余额归一化真机验证（待执行）
4. ⏳ 访问套餐真机验证（待执行）

### 6.2 监控（部署后24小时）

- 监控指标: `balance_normalized_penalty` 分布
- 监控指标: `access_package_filtered` 计数
- 路由延迟: P95/P99变化
- 错误率: 整体错误率趋势

### 6.3 日志关键词

```bash
# 在211上定期检查
docker logs llm-gateway-211-a 2>&1 | \
  grep -c "balance_spend_mode\|access package\|expiring_usd"
```

---

## 七、验证工具

### 7.1 已创建脚本

1. `scripts/verify-migration-1017.sh` - 迁移验证（已通过）
2. `scripts/verify-balance-routing-211.sh` - 业务功能验证（待执行）
3. `docs/verification/2026-12-21-balance-routing-verification-plan.md` - 完整验证计划

### 7.2 快速验证命令

```bash
# 检查迁移1017
ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway -c \"SELECT version FROM schema_migrations WHERE version='1017';\""

# 检查健康状态
ssh 211 "curl -s http://127.0.0.1:8781/healthz | jq '.build_seq, .ready'"

# 检查容器状态
ssh 211 "docker ps --filter 'name=llm-gateway-211' --format 'table {{.Names}}\t{{.Status}}'"
```

---

## 八、结论

### 8.1 部署状态

✅ **部署成功完成**
- Git SHA: 4a1bcb48
- Build Seq: 3503
- 容器健康: ready=true
- 蓝绿切换: 完成（a@8781）

### 8.2 迁移验证

✅ **迁移1017全部通过**（8/8项）
- 4个新列已添加到credentials表
- 1个CHECK约束已创建
- 4张新表已创建（干净初始状态）
- 3个索引已创建

### 8.3 待完成项

⏳ **真机功能验证** - 待执行
- 余额归一化路由（P1）
- 访问套餐（P1）
- 余额队列API（P2）

---

**验证负责人**: Agent  
**复核人**: 待指定  
**状态**: 部署与迁移验证完成，真机功能验证待执行  
**下一步**: 执行余额归一化和访问套餐的真机验证
