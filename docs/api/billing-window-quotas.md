# 窗口配额 API 文档

## 概述

窗口配额API允许管理员查询token_plan套餐租户的时间窗口配额使用情况。支持三种窗口类型：五小时窗口、周窗口和月窗口。

**基础路径**: `/api/admin/billing/quotas/{tenant_id}`

**认证**: 需要admin JWT token

---

## API端点

### 获取窗口配额用量

查询指定租户在某个时间窗口内的配额使用情况。

**请求**

```
GET /api/admin/billing/quotas/{tenant_id}?window={window_type}
```

**路径参数**

| 参数 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `tenant_id` | string | 是 | 租户ID |

**查询参数**

| 参数 | 类型 | 必填 | 可选值 | 说明 |
|------|------|------|--------|------|
| `window` | string | 是 | `five_hour`, `weekly`, `monthly` | 窗口类型 |

**窗口类型说明**

- `five_hour`: 5小时窗口（UTC固定栅格：0/5/10/15/20点起）
- `weekly`: 周窗口（自然周，周一00:00 UTC起）
- `monthly`: 月窗口（自然月，1号00:00 UTC起）

**响应**

HTTP状态码: `200 OK`

```json
{
  "tenant_id": "tenant-123",
  "window": "five_hour",
  "period_start": "2026-12-03T15:00:00Z",
  "period_end": "2026-12-03T20:00:00Z",
  "used": 2500,
  "limit": 10000,
  "remaining": 7500,
  "overage_policy": "block",
  "utilization": 25
}
```

**响应字段说明**

| 字段 | 类型 | 说明 |
|------|------|------|
| `tenant_id` | string | 租户ID |
| `window` | string | 窗口类型 |
| `period_start` | string | 当前窗口起始时间（ISO 8601 UTC） |
| `period_end` | string | 当前窗口结束时间（ISO 8601 UTC） |
| `used` | integer | 已使用配额（credits） |
| `limit` | integer | 配额上限（credits，0表示未配置） |
| `remaining` | integer | 剩余配额（credits） |
| `overage_policy` | string | 超额策略：`bill`（照单计费）/ `warn`（警告放行）/ `block`（402拒绝） |
| `utilization` | float | 使用率（百分比 0–100；`limit=0` 时恒 0） |

---

## 请求示例

### 示例1: 查询五小时窗口用量

```bash
curl -X GET "https://llm.kxpms.cn/api/admin/billing/quotas/tenant-123?window=five_hour" \
  -H "Authorization: Bearer <ADMIN_JWT_TOKEN>"
```

**响应**

```json
{
  "tenant_id": "tenant-123",
  "window": "five_hour",
  "period_start": "2026-12-03T15:00:00Z",
  "period_end": "2026-12-03T20:00:00Z",
  "used": 2500,
  "limit": 10000,
  "remaining": 7500,
  "overage_policy": "block",
  "utilization": 25
}
```

### 示例2: 查询周窗口用量

```bash
curl -X GET "https://llm.kxpms.cn/api/admin/billing/quotas/tenant-456?window=weekly" \
  -H "Authorization: Bearer <ADMIN_JWT_TOKEN>"
```

**响应**

```json
{
  "tenant_id": "tenant-456",
  "window": "weekly",
  "period_start": "2026-12-01T00:00:00Z",
  "period_end": "2026-12-07T23:59:59Z",
  "used": 450000,
  "limit": 500000,
  "remaining": 50000,
  "overage_policy": "warn",
  "utilization": 90
}
```

### 示例3: 查询月窗口用量

```bash
curl -X GET "https://llm.kxpms.cn/api/admin/billing/quotas/tenant-789?window=monthly" \
  -H "Authorization: Bearer <ADMIN_JWT_TOKEN>"
```

**响应**

```json
{
  "tenant_id": "tenant-789",
  "window": "monthly",
  "period_start": "2026-12-01T00:00:00Z",
  "period_end": "2026-12-31T23:59:59Z",
  "used": 1200000,
  "limit": 2000000,
  "remaining": 800000,
  "overage_policy": "bill",
  "utilization": 60
}
```

---

## 错误响应

### 400 Bad Request - PAYG租户不适用

```json
{
  "error": {"detail": "get window quota usage: window quotas not applicable to billing_mode=pay_as_you_go (only token_plan supports window quotas)"}
}
```

### 400 Bad Request - 无效的窗口类型

```json
{
  "error": {"detail": "get window quota usage: invalid window: invalid_window (expected five_hour|weekly|monthly)"}
}
```

### 401 Unauthorized - 未认证

```json
{
  "error": {"detail": "authentication required"}
}
```

---

## 使用场景

### 场景1: 监控租户接近窗口限额

```bash
# 定期检查租户的窗口用量
TENANT="tenant-123"
RESPONSE=$(curl -s -H "Authorization: Bearer $ADMIN_TOKEN" \
  "https://llm.kxpms.cn/api/admin/billing/quotas/$TENANT?window=five_hour")

UTILIZATION=$(echo $RESPONSE | jq -r '.utilization')

if (( $(echo "$UTILIZATION > 0.8" | bc -l) )); then
  echo "警告：租户 $TENANT 五小时窗口用量已达 ${UTILIZATION}%"
fi
```

### 场景2: Grafana告警配置

基于Prometheus指标配置告警：

```yaml
groups:
  - name: billing_window_quota_alerts
    rules:
      - alert: WindowQuotaHighUsage
        expr: billing_window_quota_usage_ratio > 0.9
        for: 5m
        labels:
          severity: warning
        annotations:
          summary: "租户窗口配额使用率过高"
          description: "租户 {{ $labels.tenant_id }} 的 {{ $labels.window }} 窗口用量已达 {{ $value | humanizePercentage }}"

      - alert: WindowQuotaExhausted
        expr: billing_window_quota_usage_ratio >= 1.0
        for: 1m
        labels:
          severity: critical
        annotations:
          summary: "租户窗口配额已耗尽"
          description: "租户 {{ $labels.tenant_id }} 的 {{ $labels.window }} 窗口配额已用完（策略：{{ $labels.overage_policy }}）"
```

### 场景3: 运营仪表板

在管理后台显示所有租户的窗口用量：

```javascript
// 前端代码示例
async function fetchWindowQuotas(tenantId) {
  const windows = ['five_hour', 'weekly', 'monthly'];
  const quotas = {};
  
  for (const window of windows) {
    const response = await fetch(
      `/api/admin/billing/quotas/${tenantId}?window=${window}`,
      {
        headers: { 'Authorization': `Bearer ${adminToken}` }
      }
    );
    quotas[window] = await response.json();
  }
  
  return quotas;
}
```

---

## 相关文档

- [窗口配额实施报告](../billing/window-quota-implementation-report.md)
- [窗口配额三周计划](../window-quota-3week-plan.md)
- [Grafana 告警配置指南](../billing/grafana-alert-configuration-guide.md)（Prometheus 指标定义见 `maas/billing/metrics.go`）

---

## 变更历史

| 日期 | 版本 | 说明 |
|------|------|------|
| 2026-12-03 | v1.0 | 初始版本，L310窗口限额功能交付 |
| 2026-12-03 | v1.1 | 补充P1-1审计修正：PAYG友好错误提示 |

---

**最后更新**: 2026-12-03  
**维护者**: LLM Gateway团队
