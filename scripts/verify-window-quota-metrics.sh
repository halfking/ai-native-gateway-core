#!/bin/bash
#
# Week 1 Day 2: Prometheus 指标验证脚本
# 用途: 验证窗口配额指标是否正确暴露在 /metrics 端点
#
# 使用方法:
#   bash verify-window-quota-metrics.sh [gateway_url]
#   例: bash verify-window-quota-metrics.sh http://llmgo.kxpms.cn
#

set -e

GATEWAY_URL="${1:-http://llmgo.kxpms.cn}"
METRICS_ENDPOINT="$GATEWAY_URL/metrics"
TENANT_ID="metrics-test"

echo "🚀 Week 1 Day 2: Prometheus 窗口配额指标验证"
echo "================================================"
echo "Gateway URL:$GATEWAY_URL"
echo "Metrics端点: $METRICS_ENDPOINT"
echo "测试租户: $TENANT_ID"
echo

# 检查依赖
command -v curl > /dev/null 2>&1 || { echo "❌ 错误: 需要安装 curl"; exit 1; }

echo "📋 Step 3: 获取 /metrics 端点输出..."
echo

# 获取原始metrics输出
METRICS_RAW=$(curl -s "$METRICS_ENDPOINT")

if [ -z "$METRICS_RAW" ]; then
    echo "❌ 错误: /metrics 端点无响应"
    echo "请检查:"
    echo "  1. 服务是否运行: curl -I $GATEWAY_URL/healthz"
    echo "  2. /metrics 端点是否可访问"
    exit 1
fi

echo "✅ /metrics端点可访问 (共 $(echo "$METRICS_RAW" | wc -l) 行)"
echo

# Step 4: 检查窗口配额指标是否存在
echo "📋 Step 4: 检查窗口配额指标..."
echo

WINDOW_QUOTA_METRICS=$(echo "$METRICS_RAW" | grep "billing_window_quota")

if [ -z "$WINDOW_QUOTA_METRICS" ];then
    echo "❌ 错误: 未找到 billing_window_quota 指标"
   echo
    echo "可能的原因:"
    echo " 1. 采集器未运行 (检查服务日志)"
    echo " 2. 数据库中无配置的租户 (运行 setup-test-tenant.sh)"
    echo " 3. 时间窗口内无使用量数据"
    echo
    echo "调试步骤:"
    echo "  1. 查看服务日志: tail -f /path/to/gateway.log | grep 'billing metrics'"
    echo "  2. 等待 1-2 分钟让采集器运行"
   echo "  3. 重新运行本脚本"
   exit 1
fi

echo "✅ 找到 billing_window_quota 指标"
echo
echo "指标清单:"
echo "$WINDOW_QUOTA_METRICS"
echo

# Step 5: 详细分析指标
echo "📋 Step 5: 分析指标数值..."
echo

# 检查 usage_ratio 指标
USAGE_RATIO=$(echo "$METRICS_RAW" | grep "billing_window_quota_usage_ratio{.*tenant_id=\"$TENANT_ID\"" || true)
REMAINING_TOKENS=$(echo "$METRICS_RAW" | grep "billing_window_quota_remaining_tokens{.*tenant_id=\"$TENANT_ID\"" || true)

if [ -z "$USAGE_RATIO" ]; then
 echo "⚠️  警告: 未找到测试租户 ($TENANT_ID) 的 usage_ratio 指标"
else
    echo "✅ usage_ratio 指标:"
   echo "$USAGE_RATIO"
fi

echo

if [ -z "$REMAINING_TOKENS" ]; then
    echo "⚠️  警告: 未找到测试租户 ($TENANT_ID) 的 remaining_tokens 指标"
else
    echo "✅ remaining_tokens 指标:"
   echo "$REMAINING_TOKENS"
fi

echo
echo "================================================"

# 检查必需的 label
echo "📊 Label 完整性检查..."
echo

check_labels() {
    local metrics="$1"
    local label_name="$2"
    
    if echo "$metrics" | grep -q "$label_name="; then
       echo "  ✅ $label_name"
    else
        echo "  ❌ $label_name (缺失)"
fi
}

if [ -n"$USAGE_RATIO" ]; then
   echo "usage_ratio 指标 labels:"
    check_labels "$USAGE_RATIO" "tenant_id"
    check_labels "$USAGE_RATIO" "window"
    check_labels "$USAGE_RATIO" "overage_policy"
fi

echo

if [ -n "$REMAINING_TOKENS" ]; then
    echo "remaining_tokens 指标 labels:"
    check_labels "$REMAINING_TOKENS" "tenant_id"
    check_labels "$REMAINING_TOKENS" "window"
    check_labels "$REMAINING_TOKENS" "overage_policy"
fi

echo
echo "================================================"

#数值合理性检查
echo "📊 数值合理性检查..."
echo

check_ratio_range() {
    local metrics="$1"
    local value=$(echo "$metrics" | grep -oE '[0-9]+\.[0-9]+' | tail -1)
    
    if [ -n "$value" ]; then
       # 使用 awk 进行浮点数比较
 is_valid=$(echo "$value" | awk '{ if ($1 >= 0.0 && $1 <= 1.0) print "yes"; else print "no";}')
  
       if [ "$is_valid" = "yes" ]; then
    echo "  ✅ usage_ratio 值在合理范围内 (0.0-1.0): $value"
 else
     echo "  ❌ usage_ratio 值超出范围: $value"
      fi
fi
}

if [ -n"$USAGE_RATIO" ]; then
   check_ratio_range "$USAGE_RATIO"
fi

echo

check_remaining_positive() {
    local metrics="$1"
   local value=$(echo "$metrics" | grep -oE '[0-9]+' | tail -1)
    
    if [ -n "$value" ] &&[ "$value" -ge 0 ]; then
 echo "  ✅ remaining_tokens 为非负值: $value"
   else
 echo "  ⚠️ remaining_tokens 值异常: $value"
   fi
}

if [ -n "$REMAINING_TOKENS" ]; then
    check_remaining_positive "$REMAINING_TOKENS"
fi

echo
echo "================================================"
echo "🎉 Week 1 Day 2 验证完成！"
echo
echo "摘要:"
echo " - Metrics 端点: ✅ 可访问"
echo "  - 窗口配额指标: $([ -n "$WINDOW_QUOTA_METRICS" ] && echo "✅ 存在" || echo "❌ 缺失")"
echo "  - 测试租户数据: $([ -n "$USAGE_RATIO" ] && [ -n "$REMAINING_TOKENS" ] &&echo "✅ 完整" || echo "⚠️  部分缺失")"
echo
echo "下一步 (Week 1 Day 3):"
echo "  1. 创建 Grafana dashboard"
echo " 2. 配置 Prometheus 告警规则"
echo "  3. 测试告警触发"
echo
