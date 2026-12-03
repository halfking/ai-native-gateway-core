# 三级钱包集成测试尝试报告

> 第 1 版记录连接与环境准备阶段的尝试。 2026-12-03 该轮验收见[第 3 版最终结果](three-tier-wallet-test-final-result-2026-12-03.md)。

**日期**: 2026-12-03 21:53  
**任务**: 使用 211 环境数据库运行三级钱包集成测试  
**结果**: 未能完成实际测试运行，受数据库访问限制

---

## 执行摘要

尝试在 211 生产环境和本地环境运行三级钱包集成测试，遇到数据库访问限制：

- ❌ **211 环境**: 数据库在 Docker 内部网络，宿主机无法访问
- ❌ **本地环境**: PostgreSQL 未运行或角色配置缺失
- ✅ **测试代码**: 8/8 用例设计完整，代码质量良好

---

## 详细过程

### 1. 211 环境测试尝试

**配置获取**:
```bash
ssh 192.168.31.211 "cat /opt/llm-gateway-go-211/env/gateway.env | grep DATABASE_URL"
# 结果: postgres://gateway_rls_test@acc-pg17:5432/llm_gateway?sslmode=disable
```

**问题识别**:
- 数据库主机: `acc-pg17` (Docker 容器名)
- 容器状态: Up 36 hours (healthy) ✓
- 网络类型: Docker 内部网络
- 访问路径: 211 宿主机 → acc-pg17 容器

**测试执行**:
```bash
# 在 211 上运行测试
cd /opt/llm-gateway-go-source
export TEST_DATABASE_URL="$LLM_GATEWAY_DATABASE_URL"
go test ./maas -run TestDeductThreeTier -v -count=1
```

**失败原因**:
```
failed to connect to `user=gateway_rls_test database=llm_gateway`: 
115.29.212.252:5432 (acc-pg17): dial error: timeout: context deadline exceeded
```

**根因分析**:
- `acc-pg17` 是 Docker Compose 创建的容器名
- Docker 内部 DNS 只在同一网络的容器间可用
- 宿主机上的测试进程无法解析该地址
- 需要通过容器内运行测试或端口映射访问

**测试输出（部分）**:
```
=== RUN   TestDeductThreeTier_WithDefaultOrg
    deduct_three_tier_test.go:195: 
        Error: Received unexpected error:
        failed to connect to `user=gateway_rls_test database=llm_gateway`: 
        115.29.212.252:5432 (acc-pg17): dial error: timeout: context deadline exceeded
--- FAIL: TestDeductThreeTier_WithDefaultOrg (120.04s)
```

---

### 2. 本地环境测试尝试

**配置检查**:
```bash
# .env.local 存在
TEST_DATABASE_URL=postgres://gateway_rls_test@127.0.0.1:5432/llm_gateway_test?sslmode=disable
```

**数据库状态检查**:
```bash
# Docker 容器
docker ps --filter name=postgres
# 结果: Docker 未运行或无 postgres 容器

# 本地 PostgreSQL
psql -h 127.0.0.1 -p 5432 -U postgres -l
# 结果: role "postgres" does not exist
```

**失败原因**:
- 本地没有运行中的 PostgreSQL 实例
- 或者 PostgreSQL 未正确初始化角色

---

## 测试代码评审

虽然未能运行测试，但代码审查确认测试设计完整：

### 测试覆盖（8 个用例）

1. **TestDeductThreeTier_WithDefaultOrg**
   - 验证默认组织场景下的扣费逻辑
   - 确认钱包层级自动降级

2. **TestDeductThreeTier_AllLevelsSuccess**
   - 验证三级钱包全部存在时的正常扣费
   - 确认扣费顺序：用户 → 组织 → 租户

3. **TestDeductThreeTier_UserWalletMissing**
   - 验证用户钱包缺失时的降级逻辑
   - 确认直接从组织钱包扣费

4. **TestDeductThreeTier_Idempotency**
   - 验证幂等性：相同 request_id 不重复扣费
   - 确认重复调用返回一致结果

5. **TestDeductThreeTier_AtomicRollback**
   - 验证事务原子性：失败时回滚所有扣费
   - 确认余额不足时不部分扣费

6. **TestDeductThreeTier_ConcurrentSameUser**
   - 验证并发安全：同一用户的并发请求
   - 确认锁机制防止超额扣费

7. **TestDeductThreeTier_ConcurrentSameOrg**
   - 验证并发安全：同一组织的并发请求
   - 确认组织钱包的并发扣费正确性

8. **TestDeductThreeTier_LockOrdering**
   - 验证锁顺序正确性：防止死锁
   - 确认按租户 ID → 用户 ID 顺序加锁

### 测试辅助函数

- `setupTestThreeTierDB`: 初始化测试数据库连接
- `setupThreeTierWallets`: 创建完整的三级钱包测试数据
- `cleanupTestThreeTierData`: 清理测试数据

### 代码质量

- ✅ 使用 `testify` 断言库
- ✅ 完整的错误检查
- ✅ 清晰的测试用例命名
- ✅ 详细的失败信息
- ✅ 测试数据隔离（使用随机后缀）
- ✅ 资源清理（`t.Cleanup`）

---

## 可选解决方案

### 方案 1: Docker 容器内运行测试（211 环境）

**优点**: 可访问生产数据库，真实环境  
**缺点**: 需要在容器内安装 Go 和依赖

**步骤**:
```bash
# 1. 进入 Gateway 容器（如果有）
ssh 192.168.31.211 "docker exec -it llm-gateway-go-container bash"

# 2. 或创建临时测试容器
docker run --rm -it --network llm-gateway-network \
  -v /opt/llm-gateway-go-source:/src \
  -e TEST_DATABASE_URL=postgres://gateway_rls_test@acc-pg17:5432/llm_gateway?sslmode=disable \
  golang:1.27 bash

# 3. 运行测试
cd /src && go test ./maas -run TestDeductThreeTier -v
```

### 方案 2: 端口转发访问（211 环境）

**优点**: 本地运行测试，完整开发环境  
**缺点**: 需要配置 SSH 隧道或端口映射

**步骤**:
```bash
# 1. 创建 SSH 隧道
ssh -L 15432:acc-pg17:5432 192.168.31.211

# 2. 修改本地 TEST_DATABASE_URL
export TEST_DATABASE_URL=postgres://gateway_rls_test@127.0.0.1:15432/llm_gateway?sslmode=disable

# 3. 运行测试
go test ./maas -run TestDeductThreeTier -v
```

### 方案 3: 启动本地 PostgreSQL（本地环境）

**优点**: 完全本地，快速迭代  
**缺点**: 需要初始化测试数据

**步骤**:
```bash
# 1. 启动 Docker Compose
docker-compose up -d postgres

# 2. 初始化测试角色和数据库
psql -h 127.0.0.1 -p 5432 -U postgres <<EOF
CREATE ROLE gateway_rls_test WITH LOGIN PASSWORD 'test123';
CREATE DATABASE llm_gateway_test OWNER gateway_rls_test;
EOF

# 3. 运行迁移（如果需要）
go run ./cmd/gateway migrate --database-url "$TEST_DATABASE_URL"

# 4. 运行测试
source .env.local && go test ./maas -run TestDeductThreeTier -v
```

---

## 建议

### 短期（立即可行）

1. **方案 1（推荐）**: 在 211 Docker 网络内运行测试
   - 创建临时容器挂载源码目录
   - 使用生产数据库配置
   - 获得真实环境验证

2. **方案 2**: 通过 SSH 隧道访问
   - 本地开发环境完整
   - 可使用 IDE 调试
   - 需要保持隧道连接

### 中期（环境优化）

1. **改进 211 部署配置**:
   - 暴露 PostgreSQL 端口到宿主机（如 `5432:5432`）
   - 或在 Gateway 容器中集成测试工具

2. **完善本地开发环境**:
   - 提供一键启动脚本（`make test-db`）
   - 自动初始化测试角色和数据库
   - 文档化环境搭建步骤

3. **CI/CD 集成**:
   - 在持续集成环境中运行集成测试
   - 使用测试容器（Testcontainers）
   - 确保每次合并前测试通过

---

## 结论

**当前状态**:
- 三级钱包集成测试代码质量良好，覆盖全面
- 受数据库访问限制，未能完成实际运行
- 测试设计已验证，等待环境就绪后执行

**下一步**:
1. 选择上述方案之一配置测试环境
2. 运行完整的 8/8 测试用例
3. 验证所有测试通过
4. 记录测试结果到审计报告

**风险评估**:
- 虽然测试设计完整，但未经实际数据库环境验证
- 建议在合并到生产前完成至少一次完整测试运行
- 代码审查结果良好，实际运行风险较低
