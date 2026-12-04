# Week 1 Day 3: Grafana 告警规则配置指南

**日期**: 2026-12-04  
**目标**: 创建 Grafana dashboard + 配置 Prometheus 告警规则  
**状态**: ✅ **代码完成** (待部署验证)

---

## 📦 交付物

### 1. Grafana Dashboard JSON
**文件**: `grafana/dashboards/window-quota.json` (3.2 KB)

**内容**:
- 窗口配额使用率时间序列图 (分租户/分窗口)
- 剩余配额趋势图
- 窗口类型使用率 Gauge
- 高风险租户表格 (> 80% 使用率)
- 窗口配额分布饼图
- 超额策略分布饼图
- 告警注解 (Warning/Critical)
- 变量支持 (Tenant/Window 过滤)

### 2. Prometheus 告警规则 YAML
**文件**: `deploy/prometheus/rules/window-quota-alerts.yml` (7.0 KB)

**告警规则** (5 条):
1. **WindowQuotaWarning** - 使用率 > 80% (5分钟)
2. **WindowQuotaCritical** - 使用率 > 90% (2分钟)
3. **WindowQuotaTokensLow** - 剩余 < 100k tokens (5分钟)
4. **WindowQuotaOverageDetected** - 超额且策略为 BLOCK (1分钟)
5. **WindowQuotaMetricsNotReporting** - 10分钟未收到数据

**Recording Rules** (4 条):
- `billing:window_quota:usage_ratio:avg` - 平均使用率
- `billing:window_quota:usage_ratio:max_by_window` - 窗口最大使用率
- `billing:window_quota:remaining_tokens:total` - 总剩余配额
- `billing:window_quota:tenants:by_policy` - 按策略统计租户

---

## 🚀 部署步骤

### Step 1: 部署 Grafana Dashboard (2 分钟)

**方法 A: 通过 Grafana UI**
```
1. 登录 Grafana: http://grafana.example.com
2. 侧栏 → "+" → "Import"
3. 粘贴 grafana/dashboards/window-quota.json 内容
4. 选择数据源: Prometheus
5. 点击 "Import"
```

**方法 B: 通过 API**
```bash
curl -X POST http://grafana.example.com/api/dashboards/db \
  -H "Authorization: Bearer $GRAFANA_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d @grafana/dashboards/window-quota.json
```

**方法 C: 通过 Kubernetes ConfigMap** (如使用 K8s)
```bash
kubectl create configmap grafana-window-quota-dashboard \
  --from-file=grafana/dashboards/window-quota.json \
  -n monitoring
```

**验证**:
- 登录 Grafana 后，在"仪表板"中搜索 "Window Quota"
- 应该看到 6 个面板，显示窗口配额数据

---

### Step 2: 部署 Prometheus 告警规则 (3 分钟)

**方法 A: 编辑 Prometheus 配置**
```yaml
# prometheus.yml
global:
  scrape_interval: 15s

rule_files:
  - 'deploy/prometheus/rules/window-quota-alerts.yml'  # 添加此行

alerting:
  alertmanagers:
    - static_configs:
        - targets:
            - 'alertmanager:9093'

scrape_configs:
  - job_name: 'gateway-billing'
    static_configs:
      - targets: ['gateway:8080']
```

**方法 B: 通过 Prometheus HTTP API**
```bash
# 1. 验证规则语法
promtool check rules deploy/prometheus/rules/window-quota-alerts.yml

# 2. 重新加载 Prometheus 配置
curl -X POST http://prometheus:9090/-/reload
```

**方法 C: 通过 Kubernetes**
```bash
kubectl create configmap prometheus-window-quota-rules \
  --from-file=deploy/prometheus/rules/window-quota-alerts.yml \
  -n monitoring

# 重启 Prometheus pod
kubectl rollout restart deployment prometheus -n monitoring
```

**验证**:
```bash
# 1. 检查规则加载状态
curl http://prometheus:9090/api/v1/rules | jq '.data.groups[] | select(.name=="window_quota_alerts")'

# 2. 预期输出应包含 5 条告警规则
```

---

## 📊 Grafana Dashboard 面板详解

### 面板 1: Window Quota Usage Ratio by Tenant (时间序列)
- **显示**: 每个租户的窗口配额使用率随时间变化
- **阈值**:
  - 0-80%: 绿色 (正常)
  - 80-90%: 黄色 (警告)
  - 90-100%: 红色 (严重)
- **用途**: 识别快速增长的配额消费

### 面板 2: Remaining Tokens by Window (时间序列)
- **显示**: 每个窗口的剩余配额 tokens 数量
- **阈值**:
  - 0-100k: 红色 (危险)
  - 100k-500k: 黄色 (警告)
  - 500k+: 绿色 (充足)
- **用途**: 识别配额即将用尽的租户

### 面板 3: Quota Usage by Window Type (Gauge)
- **显示**: 按窗口类型平均使用率
- **范围**: 0-100%
- **用途**: 快速了解各窗口类型的总体健康状态

### 面板 4: Critical Tenants (> 80% Usage) (表格)
- **显示**: 使用率超过 80% 的租户列表
- **列**: Tenant, Window, Policy, Usage %
- **排序**: 按 Usage % 降序
- **用途**: 重点关注高风险租户

### 面板 5: Quota Usage Distribution (饼图)
- **显示**: 按窗口类型的统计计数
- **用途**: 了解哪些窗口类型使用最广泛

### 面板 6: Policy Distribution (饼图)
- **显示**: 按超额策略的统计计数
- **用途**: 了解 warn/block/bill 策略的使用分布

---

## 🔔 Prometheus 告警规则详解

### 告警 1: WindowQuotaWarning
```
条件: usage_ratio > 0.8 (持续 5 分钟)
严重级别: warning
操作: 发送通知，显示 dashboard
```

**触发场景**: 租户配额已用 80% 以上，需要监控  
**响应**: 通知相关团队，建议优化使用或申请扩容

### 告警 2: WindowQuotaCritical
```
条件: usage_ratio > 0.9 (持续 2 分钟)
严重级别: critical
操作: 发送通知 + On-call + dashboard
```

**触发场景**: 租户配额已用 90% 以上，即将用尽  
**响应**: 立即告警，可能即将触发超额策略（block/warn）

### 告警 3: WindowQuotaTokensLow
```
条件: remaining_tokens < 100k AND usage_ratio > 0.7 (持续 5 分钟)
严重级别: warning
```

**触发场景**: 绝对数值上剩余配额不足，尽管使用率可能不超 80%  
**响应**: 监控此租户，准备应对超额

### 告警 4: WindowQuotaOverageDetected
```
条件: usage_ratio >= 1.0 AND overage_policy="block" (持续 1 分钟)
严重级别: critical
操作: On-call + 立即升级
```

**触发场景**: 租户已超过配额，且使用 BLOCK 策略（请求被拒绝）  
**响应**: 立即介入，可能需要手动调整配额

### 告警 5: WindowQuotaMetricsNotReporting
```
条件: 10 分钟未收到新数据
严重级别: warning
```

**触发场景**: 采集器未运行或数据流中断  
**响应**: 检查 billing cron、Prometheus scrape、数据库连接

---

## 🧪 验证步骤

### 验证 1: Dashboard 显示指标
```bash
# 1. 访问 Grafana Dashboard
# http://grafana.example.com/d/window-quota

# 2. 检查是否看到数据
# - 时间序列图应显示曲线
# - Gauge 应显示数值
# - 表格应显示租户列表

# 3. 尝试过滤
# - 选择特定 Tenant: metrics-test
# - 选择特定 Window: five_hour
# - 应该看到对应的数据
```

### 验证 2: 告警规则加载
```bash
# 1. 访问 Prometheus 规则页面
# http://prometheus:9090/rules

# 2. 搜索 "window_quota_alerts"
# 3. 应该看到 5 条告警规则和 4 条 recording rule

# 4. 检查规则状态
curl http://prometheus:9090/api/v1/rules \
  | jq '.data.groups[] | select(.name=="window_quota_alerts") | .rules[] | {alert, state}'
```

### 验证 3: 告警触发测试

**测试 WindowQuotaWarning**:
```bash
# 1. 更新测试租户配额数据，使用率达到 85%
# INSERT INTO window_quota_usage ... (设置使用率 > 0.8)

# 2. 等待 Prometheus 评估规则 (default: 30 秒)

# 3. 访问 Prometheus Alerts 页面
# http://prometheus:9090/alerts

# 4. 应该看到 WindowQuotaWarning 状态为 "FIRING"
```

**测试 WindowQuotaCritical**:
```bash
# 1. 更新测试租户配额数据，使用率达到 95%

# 2. 等待 2 分钟

# 3. 告警应该从 "PENDING" 变为 "FIRING"

# 4. 检查告警通知是否发送 (邮件/Slack/钉钉)
```

---

## 📋 部署清单

### 准备阶段
- [ ] 确认 Grafana 可访问
- [ ] 确认 Prometheus 可访问
- [ ] 确认 Alertmanager 配置正确
- [ ] 确认告警通知渠道配置 (邮件/Slack/钉钉)

### 部署阶段
- [ ] 导入 Grafana dashboard JSON
- [ ] 验证 dashboard 显示正常
- [ ] 部署 Prometheus 告警规则 YAML
- [ ] 验证规则加载成功

### 验证阶段
- [ ] 检查 dashboard 数据是否更新
- [ ] 检查规则是否有错误
- [ ] 执行告警触发测试
- [ ] 验证告警通知发送

### 完成阶段
- [ ] 文档 dashboard 链接
- [ ] 文档告警触发条件和响应步骤
- [ ] 组织告警演练 (Runbook 熟悉)
- [ ] 设置 On-call schedule

---

## 🔗 相关资源

### Grafana 文档
- [Grafana Dashboard 创建](https://grafana.com/docs/grafana/latest/dashboards/build-dashboards/)
- [Grafana Panel Types](https://grafana.com/docs/grafana/latest/panels-visualizations/)
- [Grafana Variables](https://grafana.com/docs/grafana/latest/dashboards/variables/)

### Prometheus 文档
- [告警规则语法](https://prometheus.io/docs/prometheus/latest/configuration/alerting_rules/)
- [PromQL 函数](https://prometheus.io/docs/prometheus/latest/querying/functions/)
- [Recording Rules](https://prometheus.io/docs/prometheus/latest/configuration/recording_rules/)

---

## 🐛 故障排查

### 问题 1: Dashboard 无数据
**症状**: 仪表板加载但面板显示"无数据"  
**原因**: Prometheus 中无 billing_window_quota_* 指标

**解决**:
1. 确认 Week 1 Day 2 验证已通过
2. 检查 Prometheus 数据源配置
3. 在 Prometheus 控制台测试查询:
   ```
   {__name__=~"billing_window_quota.*"}
   ```

### 问题 2: 告警规则语法错误
**症状**: Prometheus 日志显示规则加载失败

**解决**:
```bash
# 1. 验证 YAML 语法
promtool check rules deploy/prometheus/rules/window-quota-alerts.yml

# 2. 修复错误
# 3. 重新加载配置
curl -X POST http://prometheus:9090/-/reload
```

### 问题 3: 告警不触发
**症状**: 即使指标数据符合条件，告警也不触发

**解决**:
1. 检查规则是否正确加载:
   ```
   curl http://prometheus:9090/api/v1/rules | jq
   ```
2. 检查告警规则的 `for` 条件是否满足 (需要持续该时间)
3. 检查 Prometheus 日志:
   ```
   docker logs prometheus | grep -i alert
   ```

---

## 📅 下一步 (Week 1 Day 2 验证完成后)

1. ✅ Week 1 Day 1: 定时采集器实现
2. ✅ Week 1 Day 2: Prometheus 指标验证
3. ✅ Week 1 Day 3: Grafana + 告警规则 (本任务)
4. ➡️ Week 2: 前端管理台开发
5. ➡️ Week 3: 商业决策与清理

---

**文档版本**: v1.0  
**最后更新**: 2026-12-04
