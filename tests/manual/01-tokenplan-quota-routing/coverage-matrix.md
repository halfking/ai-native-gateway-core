# TokenPlan 额度优先路由系统 - 测试覆盖矩阵

> **战役编号**：01-tokenplan-quota-routing  
> **创建时间**：2026-12-11  
> **对齐规范**：rule 61 §2（测试用例必须与需求有映射，禁止覆盖空白）

---

## 1. 需求-测试用例映射表

| 需求 ID | 需求描述 | 测试用例 | 测试层次 | 状态 |
|---------|---------|---------|---------|------|
| **REQ-01** | 实现 SupplierQuotaAggregator：实时查询租户在各供应商的 tokenplan 配额状态 | UC-01, UC-02, UC-03 | L1 单元测试 | 待 T3 |
| **REQ-02** | 实现 QuotaAwareRouter：路由决策整合额度信息 | UC-06, UC-07, UC-08 | L1 单元测试 | 待 T5 |
| **REQ-03** | 优先级规则：有剩余额度的 tokenplan > 超额 tokenplan > PAYG | UC-06, UC-07, IC-02, IC-03 | L1 + L2 | 待 T5 |
| **REQ-04** | 数据库迁移：新增 supplier_billing_aggregates 表 | 迁移验证 | L0 静态检查 | 待 T2 |
| **REQ-05** | 实现 L1 缓存机制（60秒 TTL） | UC-04, UC-05 | L1 单元测试 | 待 T4 |
| **REQ-06** | Prometheus 监控埋点 | 监控指标验证 | L2 集成测试 | 待 T6 |
| **REQ-07** | Admin API：GET /api/admin/quota/suppliers | CT-01 | L3 契约测试 | 待 T7 |
| **REQ-08** | Admin API：POST /api/admin/quota/simulate | CT-02 | L3 契约测试 | 待 T8 |

---

## 2. 验收标准-测试用例映射表

| 验收标准 | 测试方法 | 测试用例 | 出口标准 |
|---------|---------|---------|---------|
| ✅ 所有代码通过 rule 17 三件套 | go build + go vet + go test | L0 全部 | exit 0, 0 errors |
| ✅ 单元测试覆盖率 > 80% | go tool cover | UC-01 ~ UC-08 | coverage > 80% |
| ✅ 集成测试 3 场景全通过 | go test -tags=integration | IC-01, IC-02, IC-03 | 3/3 PASS |
| ✅ SQL 迁移有 up + down | psql --dry-run | 迁移脚本验证 | syntax OK |
| ✅ Admin API JSON 格式正确 | jsonschema 验证 | CT-01, CT-02 | 0 schema errors |

---

## 3. L1 单元测试覆盖矩阵

### 3.1 SupplierQuotaAggregator（UC-01 ~ UC-03）

| 测试用例 | 输入 | 期望输出 | 覆盖需求 | 代码路径 |
|---------|------|---------|---------|---------|
| UC-01 | tenant_id=t1, supplier_id=s1 | {monthly_quota, used_quota, remaining_quota} | REQ-01 | aggregator.go:GetQuota() |
| UC-02 | tenant_id=t1, supplier_id=[s1,s2] | [{s1_quota}, {s2_quota}] | REQ-01 | aggregator.go:GetMultiQuota() |
| UC-03 | used_quota >= monthly_quota | exhausted=true | REQ-01 | aggregator.go:IsExhausted() |

### 3.2 QuotaCache（UC-04 ~ UC-05）

| 测试用例 | 输入 | 期望输出 | 覆盖需求 | 代码路径 |
|---------|------|---------|---------|---------|
| UC-04 | 60 秒内重复查询 | 命中缓存，DB 查询次数=1 | REQ-05 | cache.go:Get() |
| UC-05 | 60 秒后查询 | 缓存失效，DB 查询次数=2 | REQ-05 | cache.go:Get() + Evict() |

### 3.3 QuotaAwareRouter（UC-06 ~ UC-08）

| 测试用例 | 输入 | 期望输出 | 覆盖需求 | 代码路径 |
|---------|------|---------|---------|---------|
| UC-06 | s1 剩余 50000, s2 超额 | 路由到 s1 | REQ-02, REQ-03 | router.go:SelectSupplier() |
| UC-07 | 所有 tokenplan 超额 | 路由到 PAYG 供应商 | REQ-02, REQ-03 | router.go:FallbackToPAYG() |
| UC-08 | s1 剩余 1000, s2 剩余 2000 | 按 1:2 概率分配 | REQ-02, REQ-03 | router.go:LoadBalance() |

---

## 4. L2 集成测试覆盖矩阵

| 测试用例 | 场景 | 前置条件 | 验证点 | 覆盖需求 |
|---------|------|---------|--------|---------|
| IC-01 | 单一 tokenplan 额度内 | tenant_test_2 有 anthropic tokenplan | 请求路由到 anthropic，quota 递增 | REQ-01, REQ-02 |
| IC-02 | 多个 tokenplan 负载均衡 | tenant_test_4 有 anthropic + openai tokenplan | 按剩余额度比例分配 | REQ-02, REQ-03 |
| IC-03 | 混合模式（tokenplan + PAYG）| tenant_test_3 所有 tokenplan 超额 | 路由到 minimax（PAYG）| REQ-02, REQ-03 |

---

## 5. L3 契约测试覆盖矩阵

| 测试用例 | API 端点 | 验证内容 | 覆盖需求 | Schema 文件 |
|---------|---------|---------|---------|-------------|
| CT-01 | GET /api/admin/quota/suppliers | JSON 格式、字段完整性 | REQ-07 | suppliers_response.json |
| CT-02 | POST /api/admin/quota/simulate | 请求参数校验、模拟路由 | REQ-08 | simulate_response.json |

---

## 6. 覆盖率统计

### 6.1 需求覆盖率

- **总需求数**：8 个（REQ-01 ~ REQ-08）
- **已覆盖**：8 个
- **覆盖率**：100%
- **空白需求**：0 个（符合 rule 61，禁止覆盖空白）

### 6.2 验收标准覆盖率

- **总标准数**：5 个
- **已覆盖**：5 个
- **覆盖率**：100%

### 6.3 代码覆盖率目标

- **SupplierQuotaAggregator**：> 80%（UC-01, UC-02, UC-03）
- **QuotaCache**：> 80%（UC-04, UC-05）
- **QuotaAwareRouter**：> 80%（UC-06, UC-07, UC-08）
- **整体目标**：> 80%（符合验收标准）

---

## 7. 未覆盖场景（后续补充）

| 场景 | 原因 | 计划 |
|------|------|------|
| 窗口限额（five_hour/weekly）| 不在 Phase 1-3 范围内 | Phase 4-5 补充 |
| Prometheus/Grafana 面板 | 不在 Phase 1-3 范围内 | Phase 4-5 补充 |
| 实际压测（P95 延迟 < 10ms）| 需部署到测试环境 | 后续独立任务 |

---

## 8. 测试执行跟踪

| 测试用例 | 状态 | 执行时间 | 执行人 | 结果 | 备注 |
|---------|------|---------|--------|------|------|
| UC-01 | 待执行 | - | QA 工程师 | - | 等待 T3 |
| UC-02 | 待执行 | - | QA 工程师 | - | 等待 T3 |
| UC-03 | 待执行 | - | QA 工程师 | - | 等待 T3 |
| UC-04 | 待执行 | - | QA 工程师 | - | 等待 T4 |
| UC-05 | 待执行 | - | QA 工程师 | - | 等待 T4 |
| UC-06 | 待执行 | - | QA 工程师 | - | 等待 T5 |
| UC-07 | 待执行 | - | QA 工程师 | - | 等待 T5 |
| UC-08 | 待执行 | - | QA 工程师 | - | 等待 T5 |
| IC-01 | 待执行 | - | QA 工程师 | - | 等待 T3/T4/T5 |
| IC-02 | 待执行 | - | QA 工程师 | - | 等待 T3/T4/T5 |
| IC-03 | 待执行 | - | QA 工程师 | - | 等待 T3/T4/T5 |
| CT-01 | 待执行 | - | QA 工程师 | - | 等待 T7 |
| CT-02 | 待执行 | - | QA 工程师 | - | 等待 T8 |

---

**更新记录**：
- 2026-12-11 v1.0：初始版本，100% 需求覆盖，0 空白需求
