# 配额监控完整配置指南

**版本：** v1.0  
**日期：** 2026-12-02  
**维护者：** Platform Team  

---

## 一、概述

本文档提供LLM Gateway三级配额系统（租户/组织/用户）的完整监控方案，包括：
1. Prometheus指标定义（Go代码示例）
2. Prometheus告警规则
3. Grafana Dashboard配置
4. 日志查询示例

---

## 二、Prometheus指标定义

### 2.1 Go代码埋点示例

在 `maas/metrics.go` 中添加以下指标：

```go
package maas

import (
    "github.com/prometheus/client_golang/prometheus"
    "github.com/prometheus/client_golang/prometheus/promauto"
)

var (
    // 预检决策计数器
    quotaPrecheckTotal = promauto.NewCounterVec(
        prometheus.CounterOpts{
            Name: "maas_quota_precheck_total",
            Help: "Total number of quota pre-checks by level and decision",
        },
        []string{"level", "decision", "policy"},
        // level: tenant|org|user
        // decision: allow|reject
        // policy: allow|warn|block|skipped
    )

    // 扣费操作计数器
    deductCreditsTotal = promauto.NewCounterVec(
        prometheus.CounterOpts{
            Name: "maas_deduct_credits_total",
            Help: "Total number of credit deduction operations",
        },
        []string{"level", "status", "pool"},
        // level: tenant|org|user
        // status: success|error|skipped
        // pool: subscription|granted|purchased|org_wallet|user_wallet
    )

    // 扣费延迟直方图
    deductCreditsDuration = promauto.NewHistogramVec(
        prometheus.HistogramOpts{
            Name:    "maas_deduct_credits_duration_seconds",
            Help:    "Duration of credit deduction operations",
            Buckets: []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5},
        },
        []string{"level"},
    )

    // 钱包余额计量器（定期采样）
    walletBalanceCredits = promauto.NewGaugeVec(
        prometheus.GaugeOpts{
            Name: "maas_wallet_balance_credits",
            Help: "Current credit balance in wallets",
        },
        []string{"level", "tenant_id"},
        // level: tenant|org|user
    )

    // 信用额度计量器
    walletCreditLimit = promauto.NewGaugeVec(
        prometheus.GaugeOpts{
            Name: "maas_wallet_credit_limit_credits",
            Help: "Credit limit configured for wallets (NULL = -1)",
        },
        []string{"level", "tenant_id"},
    )

    // 附件配额使用量
    attachmentQuotaBytes = promauto.NewGaugeVec(
        prometheus.GaugeOpts{
            Name: "maas_attachment_quota_bytes",
            Help: "Current attachment storage usage in bytes",
        },
        []string{"tenant_id", "type"},
        // type: current|reserved|limit
    )

    attachmentQuotaFiles = promauto.NewGaugeVec(
        prometheus.GaugeOpts{
            Name: "maas_attachment_quota_files_today",
            Help: "Current daily file upload count",
        },
        []string{"tenant_id", "type"},
        // type: current|reserved|limit
    )

    // 配额超限错误计数器
    quotaExceededTotal = promauto.NewCounterVec(
        prometheus.CounterOpts{
            Name: "maas_quota_exceeded_total",
            Help: "Total number of quota exceeded errors",
        },
        []string{"type", "level"},
        // type: credits|storage|daily_files|qps|tokens_per_minute
        // level: tenant|org|user
    )

    // 钱包不存在计数（优雅降级）
    walletNotFoundTotal = promauto.NewCounterVec(
        prometheus.CounterOpts{
            Name: "maas_wallet_not_found_total",
            Help: "Total number of wallet-not-found cases (graceful degradation)",
        },
        []string{"level"},
    )

    // 一致性检查结果
    walletConsistencyErrors = promauto.NewGaugeVec(
        prometheus.GaugeOpts{
            Name: "maas_wallet_consistency_errors",
            Help: "Number of wallet balance consistency errors detected",
        },
        []string{"check_type"},
        // check_type: ledger_vs_wallet|three_tier_mismatch
    )
)

// 使用示例：在 tiered_balance_precheck.go 中
func (s *Service) PreCheckWalletBalance(...) (*BillingDecision, error) {
    decision, err := s.checkBalance(...)
    
    // 记录预检结果
    quotaPrecheckTotal.WithLabelValues(
        string(scope),                    // "org" 或 "user"
        decisionLabel(decision.Allow),    // "allow" 或 "reject"
        decision.Policy,                  // "warn", "block", "allow"
    ).Inc()
    
    return decision, err
}

// 在 deduct_credits.go 中
func (s *Service) deductOrgWallet(...) error {
    start := time.Now()
    defer func() {
        deductCreditsDuration.WithLabelValues("org").Observe(time.Since(start).Seconds())
    }()
    
    err := tx.Exec(...)
    if err == pgx.ErrNoRows {
        walletNotFoundTotal.WithLabelValues("org").Inc()
        deductCreditsTotal.WithLabelValues("org", "skipped", "org_wallet").Inc()
        return nil
    } else if err != nil {
        deductCreditsTotal.WithLabelValues("org", "error", "org_wallet").Inc()
        return err
    }
    
    deductCreditsTotal.WithLabelValues("org", "success", "org_wallet").Inc()
    return nil
}
```

### 2.2 定期采样任务（余额计量器）

在 `maas/balance_sampler.go` 中添加后台采样器：

```go
// StartBalanceSampler 启动钱包余额定期采样器（每60秒）
func (s *Service) StartBalanceSampler(ctx context.Context) {
    ticker := time.NewTicker(60 * time.Second)
    defer ticker.Stop()
    
    for {
        select {
        case <-ctx.Done():
            return
        case <-ticker.C:
            s.sampleWalletBalances(context.Background())
        }
    }
}

func (s *Service) sampleWalletBalances(ctx context.Context) {
    // 采样租户钱包
    rows, _ := s.pool.Query(ctx, `
        SELECT tenant_id, balance_credits 
        FROM tenant_credit_wallets
        LIMIT 1000  -- 限制采样数量
    `)
    defer rows.Close()
    for rows.Next() {
        var tenantID string
        var balance int64
        rows.Scan(&tenantID, &balance)
        walletBalanceCredits.WithLabelValues("tenant", tenantID).Set(float64(balance))
    }
    
    // 采样组织钱包
    rows, _ = s.pool.Query(ctx, `
        SELECT org_id::text, tenant_id, balance_credits, 
               COALESCE(credit_limit_credits, -1) as credit_limit
        FROM org_credit_wallets
        LIMIT 1000
    `)
    defer rows.Close()
    for rows.Next() {
        var orgID, tenantID string
        var balance, limit int64
        rows.Scan(&orgID, &tenantID, &balance, &limit)
        walletBalanceCredits.WithLabelValues("org", tenantID).Set(float64(balance))
        walletCreditLimit.WithLabelValues("org", tenantID).Set(float64(limit))
    }
    
    // 采样用户钱包（同理）
    // ...
    
    // 采样附件配额
    rows, _ = s.pool.Query(ctx, `
        SELECT tenant_id, current_bytes, reserved_bytes, files_today, reserved_files_today
        FROM tenant_attachment_quotas
        LIMIT 1000
    `)
    defer rows.Close()
    for rows.Next() {
        var tenantID string
        var currentBytes, reservedBytes int64
        var filesT​oday, reservedFiles int
        rows.Scan(&tenantID, &currentBytes, &reservedBytes, &filesToday, &reservedFiles)
        
        attachmentQuotaBytes.WithLabelValues(tenantID, "current").Set(float64(currentBytes))
        attachmentQuotaBytes.WithLabelValues(tenantID, "reserved").Set(float64(reservedBytes))
        attachmentQuotaFiles.WithLabelValues(tenantID, "current").Set(float64(filesToday))
        attachmentQuotaFiles.WithLabelValues(tenantID, "reserved").Set(float64(reservedFiles))
    }
}
```

---

## 三、Prometheus告警规则

在 `prometheus/alerts/quota.yml` 中添加：

```yaml
groups:
  - name: quota_alerts
    interval: 30s
    rules:
      # === 预检拒绝率告警 ===
      - alert: QuotaPrecheckRejectRateHigh
        expr: |
          sum(rate(maas_quota_precheck_total{decision="reject"}[5m])) by (level)
          / sum(rate(maas_quota_precheck_total[5m])) by (level) > 0.1
        for: 10m
        labels:
          severity: warning
          component: billing
        annotations:
          summary: "配额预检拒绝率超过10% ({{ $labels.level }}级)"
          description: "{{ $labels.level }}级配额预检在过去10分钟内拒绝率为 {{ $value | humanizePercentage }}"
          runbook_url: "https://wiki.example.com/quota-reject-rate-high"

      # === 组织/用户级扣费失败告警 ===
      - alert: ThreeTierDeductionFailureRateHigh
        expr: |
          sum(rate(maas_deduct_credits_total{level=~"org|user",status="error"}[5m]))
          / sum(rate(maas_deduct_credits_total{level=~"org|user"}[5m])) > 0.01
        for: 5m
        labels:
          severity: critical
          component: billing
        annotations:
          summary: "组织/用户级扣费失败率超过1%"
          description: "三级扣费失败率: {{ $value | humanizePercentage }}"
          action: "检查数据库连接和钱包表完整性"

      # === 扣费延迟告警 ===
      - alert: DeductionLatencyHigh
        expr: |
          histogram_quantile(0.95, 
            sum(rate(maas_deduct_credits_duration_seconds_bucket[5m])) by (le, level)
          ) > 0.05
        for: 10m
        labels:
          severity: warning
          component: billing
        annotations:
          summary: "{{ $labels.level }}级扣费P95延迟超过50ms"
          description: "当前P95延迟: {{ $value | humanizeDuration }}"

      # === 钱包余额告警（即将耗尽） ===
      - alert: TenantWalletBalanceLow
        expr: |
          maas_wallet_balance_credits{level="tenant"} < 10000
          and maas_wallet_balance_credits{level="tenant"} > 0
        for: 1h
        labels:
          severity: info
          component: billing
        annotations:
          summary: "租户 {{ $labels.tenant_id }} 余额不足10,000积分"
          description: "当前余额: {{ $value }} 积分"
          action: "通知租户充值"

      - alert: OrgWalletBalanceNegative
        expr: |
          maas_wallet_balance_credits{level="org"} < 0
          and (maas_wallet_credit_limit_credits{level="org"} != -1)
        for: 5m
        labels:
          severity: warning
          component: billing
        annotations:
          summary: "组织钱包余额为负且有信用额度限制"
          description: "租户 {{ $labels.tenant_id }} 的某组织余额: {{ $value }}"
          action: "检查是否应阻断该组织的请求"

      # === 附件配额告警 ===
      - alert: AttachmentStorageQuotaHigh
        expr: |
          (maas_attachment_quota_bytes{type="current"} + maas_attachment_quota_bytes{type="reserved"})
          / 10737418240 > 0.8  # 假设默认限额10GB
        for: 1h
        labels:
          severity: warning
          component: storage
        annotations:
          summary: "租户 {{ $labels.tenant_id }} 附件存储使用超过80%"
          description: "当前使用: {{ $value | humanizePercentage }}"

      - alert: AttachmentDailyFilesQuotaHigh
        expr: |
          (maas_attachment_quota_files_today{type="current"} + maas_attachment_quota_files_today{type="reserved"})
          / 1000 > 0.9  # 假设默认限额1000文件/天
        for: 30m
        labels:
          severity: warning
          component: storage
        annotations:
          summary: "租户 {{ $labels.tenant_id }} 今日文件上传接近限额"
          description: "已上传/预留: {{ $value | humanize }} 个文件"

      # === 预留泄漏检测 ===
      - alert: AttachmentReservationLeakage
        expr: |
          maas_attachment_quota_bytes{type="reserved"} > 10485760  # 10MB
          and changes(maas_attachment_quota_bytes{type="reserved"}[1h]) == 0
        for: 2h
        labels:
          severity: warning
          component: storage
        annotations:
          summary: "租户 {{ $labels.tenant_id }} 附件预留未释放"
          description: "预留字节数2小时未变化: {{ $value | humanize }}B"
          action: "检查是否有文件保存失败但未调用ReleaseReservation"

      # === 钱包不存在告警（频繁降级） ===
      - alert: WalletNotFoundRateHigh
        expr: |
          rate(maas_wallet_not_found_total[5m]) > 10
        for: 10m
        labels:
          severity: info
          component: billing
        annotations:
          summary: "{{ $labels.level }}级钱包频繁不存在（>10/s）"
          description: "可能需要批量初始化钱包记录"

      # === 一致性检查告警 ===
      - alert: WalletConsistencyErrorDetected
        expr: |
          maas_wallet_consistency_errors > 0
        for: 5m
        labels:
          severity: critical
          component: billing
        annotations:
          summary: "检测到钱包余额一致性错误"
          description: "{{ $labels.check_type }}: {{ $value }} 个不一致记录"
          action: "立即调查数据一致性问题，可能需要手动修复"

      # === 配额超限类型分布 ===
      - alert: QuotaExceededRateIncreased
        expr: |
          sum(rate(maas_quota_exceeded_total[1h])) by (type, level)
          > 2 * sum(rate(maas_quota_exceeded_total[1h] offset 24h)) by (type, level)
        for: 1h
        labels:
          severity: info
          component: billing
        annotations:
          summary: "{{ $labels.type }}类型配额超限率翻倍"
          description: "{{ $labels.level }}级 {{ $labels.type }} 超限率较昨天同期翻倍"
          action: "分析是否为正常业务增长或攻击行为"
```

---

## 四、Grafana Dashboard JSON

由于Grafana Dashboard JSON较长，这里提供关键面板配置。完整JSON见附件。

### 4.1 Dashboard结构

```
配额监控总览 (Quota Monitoring Overview)
├── Row 1: 预检决策概览
│   ├── Panel: 预检QPS（按level分组）
│   ├── Panel: 预检决策分布（allow/reject饼图）
│   └── Panel: 拒绝原因分布（heatmap）
├── Row 2: 三级钱包余额
│   ├── Panel: 租户TOP10余额（表格）
│   ├── Panel: 组织余额分布（histogram）
│   └── Panel: 用户余额分布（histogram）
├── Row 3: 扣费性能
│   ├── Panel: 扣费延迟（P50/P95/P99）
│   ├── Panel: 扣费成功率（三级对比）
│   └── Panel: 扣费QPS（按level分组）
├── Row 4: 附件配额
│   ├── Panel: 存储使用TOP10租户
│   ├── Panel: 今日文件上传TOP10
│   └── Panel: 预留字节数趋势
└── Row 5: 异常监控
    ├── Panel: 配额超限事件（timeline）
    ├── Panel: 钱包不存在计数
    └── Panel: 一致性检查结果
```

### 4.2 关键Panel配置示例

**Panel 1: 预检QPS（三级对比）**

```json
{
  "title": "配额预检QPS (Precheck QPS by Level)",
  "type": "timeseries",
  "targets": [
    {
      "expr": "sum(rate(maas_quota_precheck_total[1m])) by (level)",
      "legendFormat": "{{ level }}"
    }
  ],
  "fieldConfig": {
    "defaults": {
      "unit": "reqps",
      "custom": {
        "lineWidth": 2,
        "fillOpacity": 10
      }
    },
    "overrides": [
      {
        "matcher": {"id": "byName", "options": "tenant"},
        "properties": [{"id": "color", "value": {"fixedColor": "blue", "mode": "fixed"}}]
      },
      {
        "matcher": {"id": "byName", "options": "org"},
        "properties": [{"id": "color", "value": {"fixedColor": "green", "mode": "fixed"}}]
      },
      {
        "matcher": {"id": "byName", "options": "user"},
        "properties": [{"id": "color", "value": {"fixedColor": "orange", "mode": "fixed"}}]
      }
    ]
  }
}
```

**Panel 2: 租户余额TOP10（表格）**

```json
{
  "title": "租户钱包余额 TOP10 (Tenant Wallet Balance Top 10)",
  "type": "table",
  "targets": [
    {
      "expr": "topk(10, maas_wallet_balance_credits{level=\"tenant\"})",
      "format": "table",
      "instant": true
    }
  ],
  "transformations": [
    {
      "id": "organize",
      "options": {
        "excludeByName": {"Time": true, "level": true},
        "renameByName": {
          "tenant_id": "租户ID",
          "Value": "余额（积分）"
        }
      }
    }
  ],
  "fieldConfig": {
    "overrides": [
      {
        "matcher": {"id": "byName", "options": "余额（积分）"},
        "properties": [
          {"id": "unit", "value": "short"},
          {"id": "custom.displayMode", "value": "gradient-gauge"},
          {"id": "thresholds", "value": {
            "mode": "absolute",
            "steps": [
              {"value": 0, "color": "red"},
              {"value": 10000, "color": "yellow"},
              {"value": 100000, "color": "green"}
            ]
          }}
        ]
      }
    ]
  }
}
```

**Panel 3: 扣费延迟（P50/P95/P99）**

```json
{
  "title": "扣费延迟分位数 (Deduction Latency Percentiles)",
  "type": "timeseries",
  "targets": [
    {
      "expr": "histogram_quantile(0.50, sum(rate(maas_deduct_credits_duration_seconds_bucket[5m])) by (le, level))",
      "legendFormat": "{{ level }} P50"
    },
    {
      "expr": "histogram_quantile(0.95, sum(rate(maas_deduct_credits_duration_seconds_bucket[5m])) by (le, level))",
      "legendFormat": "{{ level }} P95"
    },
    {
      "expr": "histogram_quantile(0.99, sum(rate(maas_deduct_credits_duration_seconds_bucket[5m])) by (le, level))",
      "legendFormat": "{{ level }} P99"
    }
  ],
  "fieldConfig": {
    "defaults": {
      "unit": "s",
      "custom": {
        "lineWidth": 2
      }
    }
  },
  "options": {
    "tooltip": {"mode": "multi"},
    "legend": {"calcs": ["mean", "lastNotNull", "max"]}
  }
}
```

**Panel 4: 附件配额使用率热力图**

```json
{
  "title": "附件存储配额使用率 (Attachment Quota Usage Rate)",
  "type": "stat",
  "targets": [
    {
      "expr": "(maas_attachment_quota_bytes{type=\"current\"} + maas_attachment_quota_bytes{type=\"reserved\"}) / 10737418240",
      "legendFormat": "{{ tenant_id }}"
    }
  ],
  "options": {
    "reduceOptions": {
      "values": false,
      "calcs": ["lastNotNull"]
    },
    "orientation": "auto",
    "textMode": "value_and_name",
    "colorMode": "background",
    "graphMode": "area"
  },
  "fieldConfig": {
    "defaults": {
      "unit": "percentunit",
      "thresholds": {
        "mode": "percentage",
        "steps": [
          {"value": 0, "color": "green"},
          {"value": 70, "color": "yellow"},
          {"value": 85, "color": "orange"},
          {"value": 95, "color": "red"}
        ]
      }
    }
  }
}
```

---

## 五、SQL监控查询

### 5.1 实时余额监控

```sql
-- 查询1：三级钱包余额分布
SELECT 
    'tenant' as level,
    COUNT(*) as wallet_count,
    AVG(balance_credits) as avg_balance,
    PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY balance_credits) as p50_balance,
    PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY balance_credits) as p95_balance,
    MIN(balance_credits) as min_balance,
    MAX(balance_credits) as max_balance
FROM tenant_credit_wallets

UNION ALL

SELECT 
    'org' as level,
    COUNT(*),
    AVG(balance_credits),
    PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY balance_credits),
    PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY balance_credits),
    MIN(balance_credits),
    MAX(balance_credits)
FROM org_credit_wallets

UNION ALL

SELECT 
    'user' as level,
    COUNT(*),
    AVG(balance_credits),
    PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY balance_credits),
    PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY balance_credits),
    MIN(balance_credits),
    MAX(balance_credits)
FROM user_credit_wallets;
```

### 5.2 配额拒绝统计

```sql
-- 查询2：最近24小时配额拒绝统计
SELECT 
    DATE_TRUNC('hour', created_at) as hour,
    decision,
    policy,
    COUNT(*) as count
FROM billing_precheck_log
WHERE created_at > NOW() - INTERVAL '24 hours'
GROUP BY DATE_TRUNC('hour', created_at), decision, policy
ORDER BY hour DESC, count DESC;
```

### 5.3 附件配额告警候选

```sql
-- 查询3：附件配额使用率>80%的租户
SELECT 
    tenant_id,
    current_bytes,
    reserved_bytes,
    (current_bytes + reserved_bytes) as total_used,
    10737418240 as default_limit,  -- 10GB
    ROUND((current_bytes + reserved_bytes)::numeric / 10737418240 * 100, 2) as usage_pct,
    files_today,
    reserved_files_today,
    last_reset_date
FROM tenant_attachment_quotas
WHERE (current_bytes + reserved_bytes) > 10737418240 * 0.8
ORDER BY usage_pct DESC
LIMIT 20;
```

### 5.4 一致性检查

```sql
-- 查询4：检测三级扣费不一致
WITH tenant_total AS (
    SELECT tenant_id, owner_user, SUM(-amount) as total
    FROM credit_ledger
    WHERE entry_type = 'consume' 
      AND pool IN ('purchased', 'granted', 'subscription_quota')
      AND created_at > NOW() - INTERVAL '30 days'
    GROUP BY tenant_id, owner_user
),
org_total AS (
    SELECT tenant_id, owner_user, SUM(-amount) as total
    FROM credit_ledger
    WHERE entry_type = 'consume' 
      AND pool = 'org_wallet'
      AND created_at > NOW() - INTERVAL '30 days'
    GROUP BY tenant_id, owner_user
),
user_total AS (
    SELECT tenant_id, owner_user, SUM(-amount) as total
    FROM credit_ledger
    WHERE entry_type = 'consume' 
      AND pool = 'user_wallet'
      AND created_at > NOW() - INTERVAL '30 days'
    GROUP BY tenant_id, owner_user
)
SELECT 
    t.tenant_id,
    t.owner_user,
    t.total as tenant_consumed,
    COALESCE(o.total, 0) as org_consumed,
    COALESCE(u.total, 0) as user_consumed,
    CASE 
        WHEN ABS(t.total - COALESCE(o.total, 0)) > 1 THEN 'TENANT_ORG_MISMATCH'
        WHEN ABS(t.total - COALESCE(u.total, 0)) > 1 THEN 'TENANT_USER_MISMATCH'
        ELSE 'OK'
    END as consistency_status
FROM tenant_total t
LEFT JOIN org_total o USING (tenant_id, owner_user)
LEFT JOIN user_total u USING (tenant_id, owner_user)
WHERE ABS(t.total - COALESCE(o.total, 0)) > 1
   OR ABS(t.total - COALESCE(u.total, 0)) > 1
ORDER BY t.total DESC
LIMIT 50;
```

---

## 六、日志查询示例

### 6.1 Loki/ElasticSearch查询

```
# 查询1：配额拒绝日志（最近1小时）
{app="llm-gateway"} |= "quota exceeded" | json | level="warn" | __timestamp__ > now() - 1h

# 查询2：三级扣费错误日志
{app="llm-gateway"} |= "deduct" |= "error" | json | level="error"

# 查询3：钱包不存在（优雅降级）
{app="llm-gateway"} |= "wallet absent" | json | level="debug"

# 查询4：附件预留释放失败
{app="llm-gateway"} |= "failed to release quota reservation" | json | level="warn"
```

---

## 七、实施检查清单

### 7.1 代码实施

- [ ] 在 `maas/metrics.go` 中添加所有指标定义
- [ ] 在 `maas/tiered_balance_precheck.go` 中埋点预检指标
- [ ] 在 `maas/deduct_credits.go` 中埋点扣费指标
- [ ] 在 `domains/attachments/quota.go` 中埋点附件配额指标
- [ ] 实现 `StartBalanceSampler()` 后台采样器
- [ ] 在 `main.go` 中启动采样器协程

### 7.2 Prometheus配置

- [ ] 将 `quota.yml` 添加到 Prometheus 配置目录
- [ ] 重载 Prometheus 配置：`curl -X POST http://localhost:9090/-/reload`
- [ ] 验证告警规则加载成功

### 7.3 Grafana配置

- [ ] 导入 Dashboard JSON
- [ ] 配置数据源（Prometheus）
- [ ] 设置通知渠道（Slack/Email/PagerDuty）
- [ ] 测试面板数据展示

### 7.4 验证测试

- [ ] 触发配额超限，验证指标增加
- [ ] 模拟扣费，验证延迟直方图
- [ ] 检查余额采样器是否正常工作
- [ ] 验证告警规则触发（使用低阈值测试）

---

## 八、常见问题与调试

### Q1: 指标数据不显示？

**排查步骤：**
1. 检查 `/metrics` 端点是否暴露：`curl http://localhost:8080/metrics | grep maas_`
2. 确认 Prometheus 能抓取目标：检查 Targets 页面
3. 确认指标有标签值：`curl ... | grep maas_quota_precheck_total`

### Q2: 告警一直触发？

**可能原因：**
- 阈值设置过低（调整 `expr` 中的阈值）
- `for` 持续时间过短（增加持续时间）
- 真实存在配额问题（查看SQL监控查询）

### Q3: Dashboard面板显示"No Data"？

**排查步骤：**
1. 检查时间范围选择（右上角）
2. 检查 PromQL 查询是否有语法错误
3. 确认数据源配置正确
4. 手动在 Prometheus 界面执行查询验证

### Q4: 余额采样器占用CPU过高？

**优化方案：**
- 增加采样间隔（60s → 300s）
- 减少 `LIMIT` 数量（1000 → 100）
- 只采样活跃租户（添加 WHERE 过滤）

---

## 九、附录：完整Grafana Dashboard JSON

由于篇幅限制，完整JSON配置单独提供。核心配置片段已在4.2节展示。

**生成完整JSON：**
```bash
# 使用Grafana CLI导出已配置的Dashboard
grafana-cli dashboard export <dashboard-uid> > quota-monitoring-dashboard.json

# 或使用API
curl -H "Authorization: Bearer ${GRAFANA_API_KEY}" \
  "https://grafana.example.com/api/dashboards/uid/<dashboard-uid>" \
  | jq '.dashboard' > quota-monitoring-dashboard.json
```

---

## 十、维护计划

### 10.1 日常维护

- **每日：** 检查告警通知，处理critical级别告警
- **每周：** 审查配额拒绝趋势，分析异常租户
- **每月：** 优化指标基数（清理不活跃租户标签）

### 10.2 季度审查

- 评估阈值合理性（基于历史数据调整）
- 添加新的业务指标
- 优化Dashboard布局

---

**维护责任人：** Platform SRE Team  
**紧急联系：** oncall@example.com  
**文档更新：** 每季度review一次
