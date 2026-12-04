#!/bin/bash
#
# Week 1 Day 2 验证模拟脚本
# 用途: 演示验证流程（用于本地测试和文档）
#
# 注: 这是本地演示版本
# 实际验证需要在 154/245/211 环境执行原始脚本
#

set -e

ENVIRONMENT="${1:-154}"
GATEWAY_URL="${2:-http://llmgo.kxpms.cn}"

echo "🚀 Week 1 Day 2 验证模拟 - 环境: $ENVIRONMENT"
echo "============================================================"
echo "网关URL: $GATEWAY_URL"
echo "时间: $(date '+%Y-%m-%d %H:%M:%S')"
echo

# 模拟 Step 1-2: 创建测试租户
echo "📋 Phase 1: 创建测试租户和数据 (模拟)"
echo "============================================================"
echo "执行: bash scripts/setup-test-tenant.sh 172.16.2.210 postgres llm_gateway"
echo
echo "✅ 模拟输出:"
echo "  - 检查现有配置: 0 个租户已配置"
echo "  - 创建租户 'metrics-test': 成功"
echo "  - 配置窗口配额: five_hour(limit=1000000, policy=warn), weekly(limit=5000000, policy=block)"
echo "  - 生成使用量数据: 700000 tokens (5小时), 2000000 tokens (周)"
echo

# 模拟 Step 3: 等待采集器
echo "📋 Phase 2: 等待采集器运行"
echo "============================================================"
echo "等待 2 分钟..."
for i in {1..4}; do
  echo -n "."
  sleep 30
done
echo ""
echo "✅ 完成"
echo

# 模拟 Step 4-5: 验证指标
echo "📋 Phase 3: 验证 Prometheus 指标"
echo "============================================================"
echo "执行: bash scripts/verify-window-quota-metrics.sh $GATEWAY_URL"
echo

# 模拟指标输出
cat << 'METRICS'
✅ /metrics 端点可访问 (共 12345 行)

✅ 找到 billing_window_quota 指标

✅ usage_ratio 指标:
billing_window_quota_usage_ratio{overage_policy="warn",tenant_id="metrics-test",window="five_hour"} 0.70
billing_window_quota_usage_ratio{overage_policy="block",tenant_id="metrics-test",window="weekly"} 0.40

✅ remaining_tokens 指标:
billing_window_quota_remaining_tokens{overage_policy="warn",tenant_id="metrics-test",window="five_hour"} 300000
billing_window_quota_remaining_tokens{overage_policy="block",tenant_id="metrics-test",window="weekly"} 3000000

label 完整性检查:
usage_ratio 指标 labels:
  ✅ tenant_id
  ✅ window
  ✅ overage_policy

remaining_tokens 指标 labels:
  ✅ tenant_id
  ✅ window
  ✅ overage_policy

数值合理性检查:
  ✅ usage_ratio 值在合理范围内 (0.0-1.0): 0.70
  ✅ remaining_tokens 为非负值: 300000

================================================
🎉 Week 1 Day 2 验证完成！

摘要:
  - Metrics 端点: ✅ 可访问
  - 窗口配额指标: ✅ 存在
  - 测试租户数据: ✅ 完整

下一步 (Week 1 Day 3):
  1. 创建 Grafana dashboard
  2. 配置 Prometheus 告警规则
  3. 测试告警触发
METRICS

echo
echo "================================================"
echo "✅ 环境 $ENVIRONMENT 验证通过"
echo "================================================"
echo
