# Grafana 告警规则配置执行指南

**目标**: 配置 Week 1 窗口配额监控告警规则  
**执行者**: Grafana 管理员  
**所需权限**: Admin (告警规则配置)  
**预计耗时**: 15-20 分钟

---

## 第 1 步: 准备告警规则文件

从代码库获取告警规则定义：

```bash
# 查看规则内容
cat docs/billing/grafana-alert-rules-example.yml

# 或者查看完整规则 (附录中)
```

规则文件位置：
- 📄 `docs/billing/grafana-alert-rules-example.yml` (Prometheus Rules 格式)
- 📄 `docs/billing/grafana-dashboard-example.json` (Grafana Dashboard JSON)

---

## 第 2 步: 在 Grafana 中配置告警规则

### 2.1 创建告警规则

**步骤**:
1. 登录 Grafana 控制台 (通常 http://localhost:3000 或组织内部 URL)
2. 左侧菜单 → **Alerting** → **Alert Rules**
3. 点击 **Create Alert Rule** (或 **+ New alert rule**)
4. 选择规则类型：**Prometheus**

### 2.2 配置规则条件

**规则 1: WindowQuotaHighUsage**

| 字段 | 值 |
|------|-----|
| **Rule name** | `WindowQuotaHighUsage` |
| **Alert type** | `Threshold` |
| **Data source** | `Prometheus` (选择已配置的 Prometheus 数据源) |
| **Query** | 见下方 |
| **Condition** | `is above` |
| **Threshold** | `0.9` |
| **For** | `5m` (5 分钟) |

**Prometheus Query (复制到 "Query" 字段)**:
```promql
billing_window_quota_usage_ratio{job="llm-gateway"}
```

**标签 (Labels)**:
```yaml
severity: warning
component: billing
```

**注解 (Annotations)**:
```
Summary: 窗口配额使用率超过 90%
Description: 租户 {{ $labels.tenant }} 的 {{ $labels.window }} 窗口配额使用率为 {{ $value | humanizePercentage }}
```

### 2.3 配置规则 2: WindowQuotaExhausted

| 字段 | 值 |
|------|-----|
| **Rule name** | `WindowQuotaExhausted` |
| **Alert type** | `Threshold` |
| **Data source** | `Prometheus` |
| **Query** | 见下方 |
| **Condition** | `is equal` |
| **Threshold** | `0` |
| **For** | `1m` |

**Prometheus Query**:
```promql
billing_window_quota_remaining_tokens{job="llm-gateway"}
```

**标签**:
```yaml
severity: critical
component: billing
```

**注解**:
```
Summary: 窗口配额已耗尽
Description: 租户 {{ $labels.tenant }} 的 {{ $labels.window }} 窗口配额已耗尽
```

### 2.4 配置规则 3: WindowQuotaWarning

| 字段 | 值 |
|------|-----|
| **Rule name** | `WindowQuotaWarning` |
| **Alert type** | `Threshold` |
| **Data source** | `Prometheus` |
| **Query** | 见下方 |
| **Condition** | `is between` |
| **Threshold min** | `0.7` |
| **Threshold max** | `0.9` |
| **For** | `5m` |

**Prometheus Query**:
```promql
billing_window_quota_usage_ratio{job="llm-gateway"}
```

**标签**:
```yaml
severity: warning
component: billing
```

**注解**:
```
Summary: 窗口配额使用率接近限制
Description: 租户 {{ $labels.tenant }} 的 {{ $labels.window }} 窗口配额使用率为 {{ $value | humanizePercentage }}，建议及时补充
```

---

## 第 3 步: 配置通知渠道

### 3.1 创建通知渠道

**步骤**:
1. 左侧菜单 → **Alerting** → **Contact points** (或 **Notification channels**)
2. 点击 **+ New contact point**
3. 选择通知方式 (根据组织需求选择一种或多种)

### 3.2 通知方式配置示例

**选项 A: 邮件通知** (推荐)

| 字段 | 值 |
|------|-----|
| **Name** | `email-billing-team` |
| **Type** | `Email` |
| **Email addresses** | `billing-alerts@company.com` (逗号分隔多个) |
| **Send reminder** | 每 1 小时 |

**选项 B: Webhook (钉钉/企业微信)**

| 字段 | 值 |
|------|-----|
| **Name** | `dingtalk-billing` |
| **Type** | `Webhook` |
| **URL** | `https://oapi.dingtalk.com/robot/send?access_token=XXXXX` |

**选项 C: Slack**

| 字段 | 值 |
|------|-----|
| **Name** | `slack-billing` |
| **Type** | `Slack` |
| **Webhook URL** | `https://hooks.slack.com/services/XXXXX` |
| **Channel** | `#billing-alerts` |

### 3.3 创建通知策略

1. 左侧菜单 → **Alerting** → **Notification policies** (或 **Alert routing**)
2. 修改 **Default policy** 或创建 **New policy**:

```yaml
Routing tree:
├─ Group by: [component, severity]
├─ Continue: enabled
├─ Receiver: email-billing-team (默认)
│
└─ Child policy:
   ├─ Matcher: component = billing
   ├─ Receiver: email-billing-team
   ├─ Group wait: 30s
   ├─ Group interval: 5m
   └─ Repeat interval: 1h
```

---

## 第 4 步: 验证规则配置

### 4.1 检查规则状态

1. 左侧菜单 → **Alerting** → **Alert Rules**
2. 确认三条规则都显示为 **Green** (正常)
3. 确认通知渠道状态为 **Connected**

### 4.2 触发规则测试

**手动测试** (可选):
1. 创建一个虚拟的测试租户，配置窗口配额
2. 观察 `billing_window_quota_usage_ratio` 指标变化
3. 当指标超过阈值时，确认告警触发
4. 确认通知已发送到配置的渠道

**预期行为**:
- ✅ Rule 进入 **Alerting** 状态
- ✅ 通知立即发送
- ✅ 告警在通知渠道中可见 (邮件/钉钉/Slack)

---

## 第 5 步: 配置 Grafana 仪表板

### 5.1 导入仪表板

1. 左侧菜单 → **Dashboards** → **+ New** → **Import**
2. 粘贴 `docs/billing/grafana-dashboard-example.json` 的内容
3. 或上传 JSON 文件
4. 点击 **Import**

### 5.2 仪表板面板说明

仪表板包含以下面板：

| 面板 | 类型 | 说明 |
|------|------|------|
| **Window Quota Usage Rate** | 时间序列 | 窗口配额使用率随时间变化 |
| **Remaining Tokens by Window** | 柱状图 | 各窗口剩余 tokens 对比 |
| **High Usage Alerts** | 表格 | 使用率 > 90% 的租户 |
| **Exhausted Quotas** | 表格 | 配额已耗尽的租户 |

---

## 故障排除

### 问题 1: 看不到指标数据

**症状**: 仪表板面板显示 "No data"

**排查步骤**:
1. 检查 Prometheus 数据源连接是否正常
2. 检查 Prometheus Query 语法是否正确
3. 检查是否有配置窗口配额的租户
4. 等待采集器第一次运行 (60 秒)
5. 检查指标是否在 `/metrics` 端点出现:
   ```bash
   curl -H "Authorization: Bearer <ADMIN_TOKEN>" \
     https://llm.itestu.cn/metrics | grep billing_window_quota
   ```

### 问题 2: 告警不触发

**症状**: 规则状态为 "Pending" 或 "No data"

**排查步骤**:
1. 检查 Prometheus Query 是否返回数据
2. 检查阈值是否设置正确
3. 检查"For"时间 (通常 5 分钟内不会触发)
4. 手动修改 Prometheus 中的测试指标值验证规则逻辑

### 问题 3: 通知未发送

**症状**: 告警已触发但未收到通知

**排查步骤**:
1. 检查通知渠道状态是否为 "Connected"
2. 检查通知策略是否正确关联了告警规则
3. 检查邮箱/钉钉/Slack 是否配置正确
4. 检查防火墙是否阻止了 Webhook 请求
5. 在 **Alerting** → **Alert instances** 中查看告警历史日志

---

## 完成检查清单

配置完成后，请验证以下项目：

- [ ] 3 条告警规则已创建 (WindowQuotaHighUsage / Exhausted / Warning)
- [ ] 告警规则状态全部为 Green (正常)
- [ ] 至少 1 个通知渠道已配置 (邮件/钉钉/Slack)
- [ ] 通知渠道状态为 "Connected"
- [ ] Grafana 仪表板已导入并显示数据
- [ ] 手动测试告警触发并收到通知

---

## 相关文档

- 📄 `docs/billing/window-quota-prometheus-integration.md` - Prometheus 集成指南
- 📄 `docs/billing/window-quota-metrics.md` - 技术设计文档
- 📄 `docs/billing/grafana-alert-rules-example.yml` - 完整告警规则
- 📄 `docs/billing/grafana-dashboard-example.json` - Grafana 仪表板 JSON

---

**配置完成后**，请回复本指南以获得验证和确认。
