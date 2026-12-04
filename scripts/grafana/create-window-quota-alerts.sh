#!/bin/bash
# Grafana告警规则自动化创建脚本
# 用法: ./create-window-quota-alerts.sh <GRAFANA_URL> <ADMIN_TOKEN>

set -e

GRAFANA_URL="${1:-http://localhost:3000}"
ADMIN_TOKEN="${2}"
PROMETHEUS_DS_ID="${3:-1}"  # 默认Prometheus数据源ID

if [ -z "$ADMIN_TOKEN" ]; then
  echo "❌ 错误: 未提供 ADMIN_TOKEN"
  echo "用法: $0 <GRAFANA_URL> <ADMIN_TOKEN> [PROMETHEUS_DS_ID]"
  exit 1
fi

echo "📋 Grafana告警规则创建工具"
echo "🔗 目标: $GRAFANA_URL"
echo "📊 Prometheus DS ID: $PROMETHEUS_DS_ID"
echo ""

# 验证连接
echo "🔍 验证Grafana连接..."
if ! curl -s -f -H "Authorization: Bearer $ADMIN_TOKEN" "$GRAFANA_URL/api/health" > /dev/null; then
  echo "❌ 无法连接到Grafana或认证失败"
  exit 1
fi
echo "✅ Grafana连接验证通过"
echo ""

# 创建告警规则 1: WindowQuotaHighUsage
echo "📌 创建告警规则 1: WindowQuotaHighUsage (使用率 > 90%)"
cat > /tmp/alert-rule-1.json <<'EOF'
{
  "uid": null,
  "title": "WindowQuotaHighUsage",
  "condition": "B",
  "data": [
    {
      "refId": "A",
      "queryType": "",
      "relativeTimeRange": {
        "from": 10,
 "to": 0
      },
      "datasourceUid": "prometheus-uid",
      "expression": "billing_window_quota_usage_ratio{job=\"llm-gateway\"}",
      "hide": false
    },
    {
      "refId": "B",
      "queryType": "",
      "expression": "$A > 0.9",
      "datasourceUid": "-100",
      "conditions": [
 {
          "evaluator": {"params": [0.9], "type": "gt"},
   "operator": {"type": "and"},
          "query": {"params": ["A"]},
   "type": "query"
        }
      ],
      "reducer": {"params": [], "type": "last"},
      "type": "threshold"
    }
  ],
  "noDataState": "NoData",
  "execErrState": "Alerting",
  "for": "5m",
  "annotations": {
    "description": "租户 {{ $labels.tenant }} 的 {{ $labels.window }} 窗口配额使用率为 {{ $value | humanizePercentage }}",
    "runbook_url": "",
    "summary": "窗口配额使用率超过 90%"
  },
  "labels": {
    "severity": "warning",
    "component": "billing"
  }
}
EOF

# 由于Grafana API复杂性，提供curl命令供手工执行
cat > /tmp/grafana-api-commands.sh <<'APIEOF'
#!/bin/bash
GRAFANA_URL="$1"
ADMIN_TOKEN="$2"
PROM_DS_ID="$3"

# 获取Prometheus数据源ID（若未指定）
if [ -z "$PROM_DS_ID" ]; then
  PROM_DS_ID=$(curl -s -H "Authorization: Bearer $ADMIN_TOKEN" \
    "$GRAFANA_URL/api/datasources" | grep -o '"id":[0-9]*' | head -1 | cut -d: -f2)
fi

echo "使用Prometheus DS ID: $PROM_DS_ID"

# 创建告警规则 1
curl -X POST "$GRAFANA_URL/api/ruler/grafana/rules/billing_window_quota" \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "interval": "60s",
    "rules": [
      {
        "alert": "WindowQuotaHighUsage",
 "expr": "billing_window_quota_usage_ratio{job=\"llm-gateway\"} > 0.9",
        "for": "5m",
        "labels": {"severity": "warning", "component": "billing"},
        "annotations": {
          "summary": "窗口配额使用率超过 90%",
   "description": "租户 {{ $labels.tenant }} 的 {{ $labels.window }} 窗口配额使用率为 {{ $value | humanizePercentage }}"
 }
      },
      {
        "alert": "WindowQuotaExhausted",
 "expr": "billing_window_quota_remaining_tokens{job=\"llm-gateway\"} == 0",
 "for": "1m",
        "labels": {"severity": "critical", "component": "billing"},
 "annotations": {
   "summary": "窗口配额已耗尽",
          "description": "租户 {{ $labels.tenant }} 的 {{ $labels.window }} 窗口配额已耗尽，请及时补充"
        }
      },
      {
 "alert": "WindowQuotaWarning",
        "expr": "billing_window_quota_usage_ratio{job=\"llm-gateway\"} >= 0.7 and billing_window_quota_usage_ratio{job=\"llm-gateway\"} < 0.9",
        "for": "5m",
        "labels": {"severity": "warning", "component": "billing"},
        "annotations": {
          "summary": "窗口配额使用率接近限制",
          "description": "租户 {{ $labels.tenant }} 的 {{ $labels.window }} 窗口配额使用率为 {{ $value | humanizePercentage }}，建议及时补充"
        }
      }
    ]
  }'

echo "✅ 告警规则创建完成"
APIEOF

chmod +x /tmp/grafana-api-commands.sh

echo ""
echo "📝 Grafana API调用脚本已生成:"
echo "   /tmp/grafana-api-commands.sh"
echo ""
echo "🚀 自动化创建命令:"
echo "   /tmp/grafana-api-commands.sh '$GRAFANA_URL' '$ADMIN_TOKEN'"
echo ""
echo "⚠️  备选方案 (UI手工配置):"
echo "   按照 docs/billing/grafana-alert-configuration-guide.md 指南"
echo "   在Grafana UI中手动创建3条告警规则"
echo ""
