# TokenPlan 额度优先路由系统 - 测试计划

> **战役编号**：01-tokenplan-quota-routing  
> **创建时间**：2026-12-11  
> **QA 负责人**：QA 工程师  
> **对齐需求**：TokenPlan 额度优先路由系统（Phase 1-3）

---

## 1. 测试范围与层次

按 rule 61 测试验证流水线，本战役覆盖 L0-L3：

| 层次 | 名称 | 内容 | 工具 | 出口标准 |
|------|------|------|------|----------|
| **L0** | 静态检查 | go vet ./... | Go 工具链 | 0 errors |
| **L1** | 单元测试 | SupplierQuotaAggregator、QuotaCache、QuotaAwareRouter | go test | 覆盖率 > 80% |
| **L2** | 集成测试 | 真实 Redis + PostgreSQL | go test -tags=integration | 3 场景全通过 |
| **L3** | 契约测试 | Admin API 返回格式 | curl + jq | JSON schema 校验通过 |

---

## 2. 测试用例覆盖矩阵（需求映射）

按 rule 61 要求，每个测试用例必须与需求有明确映射：

### 2.1 L1 单元测试用例

| 用例编号 | 测试目标 | 需求映射 | 输入 | 期望输出 |
|---------|---------|---------|------|---------|
| **UC-01** | SupplierQuotaAggregator - 单租户单供应商 | 需求：实时查询 tokenplan 配额状态 | tenant_id=t1, supplier_id=s1 | 返回正确的 monthly_quota, used_quota |
| **UC-02** | SupplierQuotaAggregator - 单租户多供应商 | 需求：实时查询 tokenplan 配额状态 | tenant_id=t1, supplier_id=[s1,s2] | 返回多个供应商的配额聚合 |
| **UC-03** | SupplierQuotaAggregator - 配额耗尽 | 需求：识别已耗尽额度 | used_quota >= monthly_quota | 标记为 exhausted=true |
| **UC-04** | QuotaCache - 缓存命中 | 需求：L1 缓存机制（60秒 TTL）| 60 秒内重复查询 | 命中缓存，无数据库查询 |
| **UC-05** | QuotaCache - 缓存过期 | 需求：L1 缓存机制（60秒 TTL）| 60 秒后查询 | 缓存失效，重新查库 |
| **UC-06** | QuotaAwareRouter - 优先剩余额度 | 需求：优先级规则 | s1 有剩余，s2 超额 | 路由到 s1 |
| **UC-07** | QuotaAwareRouter - 全部超额降级 PAYG | 需求：优先级规则 | 所有 tokenplan 超额 | 路由到 PAYG 供应商 |
| **UC-08** | QuotaAwareRouter - 多个剩余额度按比例 | 需求：优先级规则 | s1 剩余 1000, s2 剩余 2000 | 按 1:2 概率分配 |

### 2.2 L2 集成测试用例

| 用例编号 | 测试场景 | 需求映射 | 前置条件 | 验证点 |
|---------|---------|---------|---------|--------|
| **IC-01** | 单一 tokenplan 额度内 | 验收标准：单一 tokenplan 场景 | tenant_id=t1, supplier_id=s1, used < quota | 请求路由到 s1，quota 递增 |
| **IC-02** | 多个 tokenplan 负载均衡 | 验收标准：多个 tokenplan 场景 | tenant_id=t1, supplier_id=[s1,s2], 均有剩余 | 请求按比例分配到 s1/s2 |
| **IC-03** | 混合模式（tokenplan + PAYG）| 验收标准：混合模式场景 | s1 tokenplan 超额，s2 PAYG | 新请求路由到 s2（PAYG）|

### 2.3 L3 契约测试用例

| 用例编号 | API 端点 | 需求映射 | 验证内容 |
|---------|---------|---------|---------|
| **CT-01** | GET /api/admin/quota/suppliers | 需求：Admin API | JSON 格式符合 schema，包含 supplier_id, quota, used |
| **CT-02** | POST /api/admin/quota/simulate | 需求：Admin API | 请求参数校验，返回模拟路由结果 |

---

## 3. 测试数据准备（Fixtures）

按 rule 61 要求，测试数据用 fixture 或 mock，禁止用生产数据。

### 3.1 数据库 Fixtures

```sql
-- tests/测试/01-tokenplan-quota-routing/fixtures/setup.sql
INSERT INTO supplier_billing_aggregates (tenant_id, supplier_id, billing_mode, monthly_quota, used_quota, overage_rate)
VALUES
  ('tenant_test_1', 'anthropic', 'tokenplan', 100000, 50000, 0.015),
  ('tenant_test_1', 'openai', 'tokenplan', 200000, 180000, 0.012),
  ('tenant_test_1', 'minimax', 'payg', 0, 0, 0.010);
```

### 3.2 Redis Fixtures

```json
// 预热缓存（模拟真实场景）
{
  "quota:tenant_test_1:anthropic": {
    "monthly_quota": 100000,
    "used_quota": 50000,
    "ttl": 60
  }
}
```

---

## 4. 测试环境要求

### 4.1 本地环境

- **Go 工具链**：go1.27.4 ✅（已验证）
- **PostgreSQL**：17.10 ✅（已验证，通过 docker-compose 或本地实例）
- **Redis**：通过 docker-compose 启动（无 redis-cli 本地，需容器）
- **数据库迁移**：等待 T2 完成 V023__supplier_billing_aggregates.sql

### 4.2 Docker Compose 配置

当前 `docker-compose.yml` 只有 llm-gateway 服务，**缺少 PostgreSQL 和 Redis**。

**行动项**：创建测试专用 `docker-compose.test.yml`（包含 postgres + redis）。

---

## 5. 测试执行流程（rule 61 §4）

### 5.1 L0 静态检查

```bash
cd /Users/niuer/workspace/ai-native-tools/llm-gateway/llm-gateway-go
go vet ./internal/routing/quota/...
# 出口标准：0 errors
```

### 5.2 L1 单元测试

```bash
go test -v -cover ./internal/routing/quota/... -coverprofile=coverage.out
go tool cover -func=coverage.out | grep total | awk '{print $3}'
# 出口标准：覆盖率 > 80%
```

### 5.3 L2 集成测试

```bash
# 启动测试环境
docker-compose -f docker-compose.test.yml up -d postgres redis

# 运行迁移
psql -h localhost -U testuser -d testdb -f migrations/V023__supplier_billing_aggregates.sql

# 加载 fixtures
psql -h localhost -U testuser -d testdb -f tests/测试/01-tokenplan-quota-routing/fixtures/setup.sql

# 运行集成测试
go test -v -tags=integration ./tests/integration/quota_routing_test.go

# 清理
docker-compose -f docker-compose.test.yml down -v
```

### 5.4 L3 契约测试

```bash
# 启动服务
docker-compose up -d

# 测试 GET /api/admin/quota/suppliers
curl -H "Authorization: Bearer $ADMIN_API_KEY" \
     http://localhost:8781/api/admin/quota/suppliers?tenant_id=tenant_test_1 \
     | jq '.' > response.json

# 验证 schema
jsonschema -i response.json tests/测试/01-tokenplan-quota-routing/schemas/suppliers_response.json

# 测试 POST /api/admin/quota/simulate
curl -X POST -H "Authorization: Bearer $ADMIN_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"tenant_id":"tenant_test_1","model":"claude-3-opus-20240229"}' \
     http://localhost:8781/api/admin/quota/simulate \
     | jq '.'
```

---

## 6. 缺陷管理流程（rule 61 §6）

### 6.1 缺陷登记

缺陷只登记不修（由实现者修），登记格式：

```markdown
## 缺陷 #D001
- **发现时间**：2026-12-11 14:30
- **测试用例**：UC-06
- **现象**：QuotaAwareRouter 应路由到 s1（有剩余），实际路由到 s2（超额）
- **复现步骤**：[...]
- **期望行为**：[...]
- **实际行为**：[...]
- **严重程度**：P0（阻塞需求验收）
```

### 6.2 回归用例补充

缺陷修复后，必须补充回归用例（禁止只重跑失败用例）：

```bash
# 修复后全量回归
go test -v ./internal/routing/quota/... ./tests/integration/...
```

---

## 7. 验收标准（对齐需求）

| 标准 | 验证方式 | 状态 |
|------|---------|------|
| ✅ 所有代码通过 rule 17 三件套 | go build + go vet + go test | 待 T12 |
| ✅ 单元测试覆盖率 > 80% | go tool cover | 待 T9 |
| ✅ 集成测试 3 场景全通过 | go test -tags=integration | 待 T9 |
| ✅ SQL 迁移有 up + down | psql --dry-run | 待 T2 |
| ✅ Admin API JSON 格式正确 | jsonschema 验证 | 待 T12 |

---

## 8. 风险与依赖

### 8.1 依赖项

- **T2 完成**：数据库迁移 V023__supplier_billing_aggregates.sql
- **T3 完成**：SupplierQuotaAggregator 实现
- **T4 完成**：QuotaCache 实现
- **T5 完成**：QuotaAwareRouter 实现

### 8.2 风险

- **R1**：缺少 docker-compose.test.yml（PostgreSQL + Redis） → 阻塞 L2 集成测试
- **R2**：Admin API 未实现 → 阻塞 L3 契约测试

---

## 9. 下一步行动

1. **创建 docker-compose.test.yml**（包含 postgres + redis）
2. **准备 fixtures 和 schemas**（SQL + JSON）
3. **等待 T3/T4/T5 完成后开始 T9**（编写集成测试）

---

**版本历史**：
- v1.0（2026-12-11）：初始版本，覆盖 L0-L3 测试计划
