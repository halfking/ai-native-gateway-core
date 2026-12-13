# TokenPlan 额度优先路由系统 - 测试战役

> **战役编号**：01-tokenplan-quota-routing  
> **创建时间**：2026-12-11  
> **QA 负责人**：QA 工程师  
> **状态**：准备阶段（等待 T3/T4/T5 完成）

---

## 📋 文档索引

| 文档 | 路径 | 用途 |
|------|------|------|
| **测试计划** | [test-plan.md](./test-plan.md) | 完整测试策略、执行流程、验收标准 |
| **覆盖矩阵** | [coverage-matrix.md](./coverage-matrix.md) | 需求-用例映射、覆盖率统计 |
| **数据 Fixtures** | [fixtures/setup.sql](./fixtures/setup.sql) | 测试数据初始化脚本 |
| **API Schemas** | [schemas/](./schemas/) | Admin API JSON Schema 定义 |

---

## 🎯 测试范围

按 rule 61 测试验证流水线，本战役覆盖 L0-L3：

- **L0 静态检查**：go vet ./internal/routing/quota/...
- **L1 单元测试**：8 个用例（UC-01 ~ UC-08），覆盖率目标 > 80%
- **L2 集成测试**：3 个场景（IC-01 ~ IC-03），真实 PostgreSQL + Redis
- **L3 契约测试**：2 个 API（CT-01 ~ CT-02），JSON Schema 验证

---

## 📊 进度跟踪

| 阶段 | 状态 | 依赖 | 预计完成 |
|------|------|------|----------|
| **准备阶段** | ✅ 完成 | - | 2026-12-11 |
| **L1 单元测试** | ⏳ 等待 | T3, T4, T5 | 待定 |
| **L2 集成测试** | ⏳ 等待 | T3, T4, T5 | 待定 |
| **L3 契约测试** | ⏳ 等待 | T7, T8 | 待定 |
| **最终验收** | ⏳ 等待 | T10, T11 | 待定 |

---

## 🛠️ 快速开始

### 1. 启动测试环境

```bash
# 启动 PostgreSQL + Redis
docker-compose -f docker-compose.test.yml up -d

# 等待健康检查通过
docker-compose -f docker-compose.test.yml ps
```

### 2. 初始化数据

```bash
# 运行迁移（等待 T2 完成）
psql -h localhost -p 5433 -U testuser -d llm_gateway_test \
     -f migrations/V023__supplier_billing_aggregates.sql

# 加载 fixtures
psql -h localhost -p 5433 -U testuser -d llm_gateway_test \
     -f tests/测试/01-tokenplan-quota-routing/fixtures/setup.sql
```

### 3. 运行测试

```bash
# L0 静态检查
go vet ./internal/routing/quota/...

# L1 单元测试
go test -v -cover ./internal/routing/quota/... -coverprofile=coverage.out

# L2 集成测试
export POSTGRES_URL="postgresql://testuser:testpass@localhost:5433/llm_gateway_test"
export REDIS_URL="redis://localhost:6380/0"
go test -v -tags=integration ./tests/integration/quota_routing_test.go

# L3 契约测试
bash tests/测试/01-tokenplan-quota-routing/run_contract_tests.sh
```

### 4. 清理环境

```bash
docker-compose -f docker-compose.test.yml down -v
```

---

## 📝 测试用例清单

### L1 单元测试（8 个）

- ✅ UC-01：SupplierQuotaAggregator - 单租户单供应商
- ✅ UC-02：SupplierQuotaAggregator - 单租户多供应商
- ✅ UC-03：SupplierQuotaAggregator - 配额耗尽
- ✅ UC-04：QuotaCache - 缓存命中
- ✅ UC-05：QuotaCache - 缓存过期
- ✅ UC-06：QuotaAwareRouter - 优先剩余额度
- ✅ UC-07：QuotaAwareRouter - 全部超额降级 PAYG
- ✅ UC-08：QuotaAwareRouter - 多个剩余额度按比例

### L2 集成测试（3 个）

- ✅ IC-01：单一 tokenplan 额度内
- ✅ IC-02：多个 tokenplan 负载均衡
- ✅ IC-03：混合模式（tokenplan + PAYG）

### L3 契约测试（2 个）

- ✅ CT-01：GET /api/admin/quota/suppliers
- ✅ CT-02：POST /api/admin/quota/simulate

---

## 🔍 验收标准

| 标准 | 目标 | 状态 |
|------|------|------|
| rule 17 三件套 | go build + go vet + go test 全通过 | ⏳ 待 T12 |
| 单元测试覆盖率 | > 80% | ⏳ 待 T9 |
| 集成测试通过率 | 3/3 场景 | ⏳ 待 T9 |
| SQL 迁移验证 | psql --dry-run 通过 | ⏳ 待 T2 |
| API 契约验证 | JSON Schema 0 errors | ⏳ 待 T12 |

---

## 🐛 缺陷跟踪

当前无已知缺陷。发现缺陷请按以下格式登记：

```markdown
## 缺陷 #D001
- **发现时间**：YYYY-MM-DD HH:MM
- **测试用例**：UC-XX / IC-XX / CT-XX
- **严重程度**：P0 / P1 / P2
- **现象**：[...]
- **复现步骤**：[...]
- **期望行为**：[...]
- **实际行为**：[...]
- **分配给**：实现者
```

---

## 📚 参考资料

- [rule 61 - 测试验证流水线](../../../docs/规范/61-test-validation-pipeline.md)
- [rule 17 - 测试门禁](../../../docs/规范/17-test-gate.md)
- [需求简报](../../../docs/design/tokenplan-quota-routing/brief.md)

---

**版本历史**：
- v1.0（2026-12-11）：初始版本，准备阶段完成
