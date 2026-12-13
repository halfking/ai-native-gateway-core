-- TokenPlan 额度优先路由系统 - 测试数据 Fixtures
-- 战役：01-tokenplan-quota-routing
-- 用途：L2 集成测试数据初始化
-- 对齐：rule 61（测试数据用 fixture，禁止用生产数据）

-- 清理旧数据
TRUNCATE TABLE supplier_billing_aggregates CASCADE;

-- Fixture 1: 租户 tenant_test_1 - 多供应商混合场景
-- 场景：anthropic 有剩余额度，openai 接近耗尽，minimax 为 PAYG
INSERT INTO supplier_billing_aggregates (tenant_id, supplier_id, billing_mode, monthly_quota, used_quota, overage_rate, updated_at)
VALUES
  ('tenant_test_1', 'anthropic', 'tokenplan', 100000, 50000, 0.015, NOW()),
  ('tenant_test_1', 'openai', 'tokenplan', 200000, 180000, 0.012, NOW()),
  ('tenant_test_1', 'minimax', 'payg', 0, 0, 0.010, NOW());

-- Fixture 2: 租户 tenant_test_2 - 单一 tokenplan 场景
-- 场景：只有一个供应商，额度充足
INSERT INTO supplier_billing_aggregates (tenant_id, supplier_id, billing_mode, monthly_quota, used_quota, overage_rate, updated_at)
VALUES
  ('tenant_test_2', 'anthropic', 'tokenplan', 500000, 100000, 0.015, NOW());

-- Fixture 3: 租户 tenant_test_3 - 全部超额场景
-- 场景：所有 tokenplan 供应商均超额，应降级到 PAYG
INSERT INTO supplier_billing_aggregates (tenant_id, supplier_id, billing_mode, monthly_quota, used_quota, overage_rate, updated_at)
VALUES
  ('tenant_test_3', 'anthropic', 'tokenplan', 100000, 120000, 0.015, NOW()),
  ('tenant_test_3', 'openai', 'tokenplan', 200000, 250000, 0.012, NOW()),
  ('tenant_test_3', 'minimax', 'payg', 0, 0, 0.010, NOW());

-- Fixture 4: 租户 tenant_test_4 - 多个剩余额度负载均衡
-- 场景：anthropic 剩余 50000，openai 剩余 100000，应按 1:2 分配
INSERT INTO supplier_billing_aggregates (tenant_id, supplier_id, billing_mode, monthly_quota, used_quota, overage_rate, updated_at)
VALUES
  ('tenant_test_4', 'anthropic', 'tokenplan', 100000, 50000, 0.015, NOW()),
  ('tenant_test_4', 'openai', 'tokenplan', 200000, 100000, 0.012, NOW());

-- 验证数据加载
SELECT tenant_id, supplier_id, billing_mode, monthly_quota, used_quota,
       (monthly_quota - used_quota) AS remaining_quota
FROM supplier_billing_aggregates
ORDER BY tenant_id, supplier_id;
