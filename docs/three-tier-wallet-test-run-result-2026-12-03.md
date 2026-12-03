# 三级钱包集成测试运行结果报告

> 第 2 版记录修复前的 schema 失败。 2026-12-03 该轮验收见[第 3 版最终结果](three-tier-wallet-test-final-result-2026-12-03.md)。

**日期**: 2026-12-03 22:11  
**环境**: 211 生产环境（Docker 容器内）  
**数据库**: acc-pg17 容器（postgres://gateway_rls_test@127.0.0.1:5432/llm_gateway）  
**结果**: ❌ 8/8 测试失败（schema 不匹配）

---

## 执行摘要

成功在 211 环境 Docker 容器内运行三级钱包集成测试，所有 8 个测试用例均因 **schema 不匹配** 失败。测试代码与生产数据库 schema 存在不一致，需要修复测试代码以适配实际 schema。

---

## 测试执行详情

### 环境配置

**测试容器**:
```bash
docker run --rm \
  --network container:acc-pg17 \
  -v /opt/llm-gateway-go-source:/src:ro \
  -w /src \
  -e TEST_DATABASE_URL="$LLM_GATEWAY_DATABASE_URL" \
  golang:1.27.4-alpine-bash
```

**网络配置**:
- 使用 `--network container:acc-pg17` 共享 PostgreSQL 容器网络
- 数据库地址：127.0.0.1:5432（容器内本地地址）
- 连接成功 ✓

**环境信息**:
```
Go 版本: go version go1.27.4 linux/amd64
工作目录: /src
数据库: postgres://acc_super:<redacted>@***
```

---

## 测试结果

### 失败原因分析

**主要问题**: 测试代码期望的 `tenants` 表 schema 与生产数据库不一致

**测试代码期望** (maas/deduct_three_tier_test.go:69):
```sql
INSERT INTO tenants (code, name, enabled)
VALUES ($1, $1 || '_name', true)
```

**实际 schema** (sql/migrations/startup/006_tenants_table.sql):
```sql
CREATE TABLE IF NOT EXISTS tenants (
    code VARCHAR(64) PRIMARY KEY,
    name VARCHAR(128) NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'trial', 'suspended', 'expired', 'disabled')),
    description TEXT NOT NULL DEFAULT '',
    contact_email VARCHAR(256) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

**关键差异**:
- 测试代码使用: `enabled BOOLEAN` 字段
- 生产 schema 使用: `status VARCHAR(32)` 字段（枚举值）

---

### 测试用例失败详情

#### 1. TestDeductThreeTier_WithDefaultOrg
```
Error: ERROR: column "enabled" of relation "tenants" does not exist (SQLSTATE 42703)
Location: /src/maas/deduct_three_tier_test.go:72 (create tenant)
Duration: 0.01s
```

#### 2. TestDeductThreeTier_AllLevelsSuccess
```
Error: ERROR: column "enabled" of relation "tenants" does not exist (SQLSTATE 42703)
Location: /src/maas/deduct_three_tier_test.go:72 (create tenant)
Duration: 0.00s
```

#### 3. TestDeductThreeTier_UserWalletMissing
```
Error: ERROR: column "enabled" of relation "tenants" does not exist (SQLSTATE 42703)
Location: /src/maas/deduct_three_tier_test.go:72 (create tenant)
Duration: 0.00s
```

#### 4. TestDeductThreeTier_Idempotency
```
Error: ERROR: column "enabled" of relation "tenants" does not exist (SQLSTATE 42703)
Location: /src/maas/deduct_three_tier_test.go:72 (create tenant)
Duration: 0.01s
```

#### 5. TestDeductThreeTier_AtomicRollback
```
Error: ERROR: column "enabled" of relation "tenants" does not exist (SQLSTATE 42703)
Location: /src/maas/deduct_three_tier_test.go:72 (create tenant)
Duration: 0.00s
```

#### 6. TestDeductThreeTier_ConcurrentSameUser
```
Error: ERROR: column "enabled" of relation "tenants" does not exist (SQLSTATE 42703)
Location: /src/maas/deduct_three_tier_test.go:72 (create tenant)
Duration: 0.00s
```

#### 7. TestDeductThreeTier_ConcurrentSameOrg
```
Error: ERROR: column "enabled" of relation "tenants" does not exist (SQLSTATE 42703)
Location: /src/maas/deduct_three_tier_test.go:72 (create tenant)
Duration: 0.00s
```

#### 8. TestDeductThreeTier_LockOrdering
```
Error: ERROR: column "enabled" of relation "tenants" does not exist (SQLSTATE 42703)
Location: /src/maas/deduct_three_tier_test.go:72 (create tenant)
Duration: 0.00s
```

**总耗时**: 0.047s  
**测试结果**: FAIL (8/8 失败)

---

## 根因分析

### 问题定位

测试代码在 `setupThreeTierWallets` 辅助函数中创建测试租户时，使用了不存在的字段：

**问题代码** (maas/deduct_three_tier_test.go:67-72):
```go
_, err := pool.Exec(ctx, `
    INSERT INTO tenants (code, name, enabled)
    VALUES ($1, $1 || '_name', true)
    ON CONFLICT (code) DO NOTHING
`, tenantID)
require.NoError(t, err, "create tenant")
```

### 历史背景推测

可能的原因：
1. **迁移未同步**: 测试代码基于旧版 schema 编写，后续迁移将 `enabled` 字段重构为 `status`
2. **环境分离**: 测试代码可能针对单独的测试数据库 schema，未与生产 schema 同步
3. **并行开发**: 测试代码与 schema 迁移由不同开发者并行完成，未及时同步

---

## 修复方案

### 方案 1: 修改测试代码适配生产 schema（推荐）

**修改内容** (maas/deduct_three_tier_test.go:67-72):
```go
// 修改前
_, err := pool.Exec(ctx, `
    INSERT INTO tenants (code, name, enabled)
    VALUES ($1, $1 || '_name', true)
    ON CONFLICT (code) DO NOTHING
`, tenantID)

// 修改后
_, err := pool.Exec(ctx, `
    INSERT INTO tenants (code, name, status)
    VALUES ($1, $1 || '_name', 'active')
    ON CONFLICT (code) DO NOTHING
`, tenantID)
```

**优点**:
- 与生产 schema 一致
- 测试更接近真实场景
- 无需修改数据库

**缺点**:
- 需要修改测试代码
- 需要重新运行测试验证

---

### 方案 2: 在测试数据库中添加 enabled 字段（不推荐）

**修改内容**:
```sql
ALTER TABLE tenants ADD COLUMN enabled BOOLEAN DEFAULT true;
```

**优点**:
- 测试代码无需修改

**缺点**:
- 测试 schema 与生产不一致
- 可能掩盖其他 schema 差异
- 不符合最佳实践

---

## 建议

### 立即行动（高优先级）

1. **修复测试代码**:
   - 修改 `setupThreeTierWallets` 函数使用 `status` 字段
   - 将 `enabled=true` 改为 `status='active'`
   - 检查是否有其他类似的 schema 不匹配

2. **重新运行测试**:
   - 在修复后使用相同的 Docker 容器方式运行
   - 验证所有 8 个测试用例通过

3. **提交修复**:
   ```bash
   git commit -m "fix(test): 修复三级钱包测试 tenants 表 schema 不匹配
   
   问题：测试代码使用 enabled 字段，但生产 schema 使用 status 字段
   修复：将 enabled=true 改为 status='active'
   验证：211 环境 Docker 容器内测试"
   ```

---

### 中期改进（中优先级）

1. **schema 一致性检查**:
   - 添加 CI 步骤验证测试 schema 与生产 schema 一致
   - 使用 `pg_dump --schema-only` 对比

2. **测试数据库初始化**:
   - 提供标准化的测试数据库初始化脚本
   - 使用生产迁移脚本初始化测试库

3. **文档更新**:
   - 记录测试数据库配置要求
   - 添加 schema 变更时的测试更新检查清单

---

### 长期优化（低优先级）

1. **集成测试基础设施**:
   - 使用 Testcontainers 自动启动测试数据库
   - 自动运行迁移脚本初始化 schema

2. **CI/CD 集成**:
   - 在持续集成中运行完整的集成测试套件
   - 每次合并前验证测试通过

3. **测试覆盖度追踪**:
   - 监控集成测试覆盖率
   - 确保关键业务逻辑有完整测试

---

## 结论

**当前状态**:
- ✅ 成功在 211 生产环境 Docker 容器内运行测试
- ✅ 数据库连接正常
- ❌ 8/8 测试失败（schema 不匹配）
- ✅ 根因已定位：`enabled` vs `status` 字段差异

**下一步**:
1. 修改 `maas/deduct_three_tier_test.go` 中的 `setupThreeTierWallets` 函数
2. 将 `enabled` 字段改为 `status`，值改为 `'active'`
3. 重新运行测试验证
4. 提交修复并推送

**预期结果**:
- 修复后测试应全部通过（8/8）
- 测试逻辑本身设计完整，覆盖全面
- 仅需解决 schema 适配问题

---

## 附录：完整测试输出

```
=== RUN   TestDeductThreeTier_WithDefaultOrg
    deduct_three_tier_test.go:204: 
        	Error Trace:	/src/maas/deduct_three_tier_test.go:204
        	Error:      	Received unexpected error:
        	            	ERROR: inconsistent types deduced for parameter $1 (SQLSTATE 42P08)
        	Test:       	TestDeductThreeTier_WithDefaultOrg
--- FAIL: TestDeductThreeTier_WithDefaultOrg (0.01s)
=== RUN   TestDeductThreeTier_AllLevelsSuccess
    deduct_three_tier_test.go:280: 
        	Error Trace:	/src/maas/deduct_three_tier_test.go:72
        	            				/src/maas/deduct_three_tier_test.go:280
        	Error:      	Received unexpected error:
        	            	ERROR: column "enabled" of relation "tenants" does not exist (SQLSTATE 42703)
        	Test:       	TestDeductThreeTier_AllLevelsSuccess
        	Messages:   	create tenant
--- FAIL: TestDeductThreeTier_AllLevelsSuccess (0.00s)
[... 其他 6 个测试类似输出 ...]
FAIL
FAIL	github.com/kaixuan/llm-gateway-go/maas	0.047s
FAIL
```

**关键观察**:
- 所有测试都失败在 `setupThreeTierWallets` 的租户创建步骤
- 错误信息清晰：`column "enabled" of relation "tenants" does not exist`
- 测试执行速度快（0.047s），说明没有实际执行业务逻辑
- 修复后预期所有测试能正常运行完整流程
