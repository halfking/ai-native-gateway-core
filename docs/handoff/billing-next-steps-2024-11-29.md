# 分层计费系统 - 下一步工作任务清单

**生成日期**: 2024-11-29  
**基于文档**: docs/handoff/billing-system-handoff-2024-11-29.md  
**当前状态**: 开发完成，待部署集成  

---

## 🔴 P0 任务 - 立即执行（部署前必须）

### 任务 1: 执行数据库迁移 ⚠️

**优先级**: 最高  
**预计时间**: 30分钟  
**负责人**: 待指定  

#### 执行步骤
```bash
# 1. 备份数据库（必须）
pg_dump -h prod-db -U billing_user -d llm_gateway > backup_$(date +%Y%m%d).sql

# 2. 在测试环境执行迁移
psql -h test-db -U billing_user -d llm_gateway_test \
  -f maas/billing/migrations/001_create_billing_tables.sql

# 3. 验证表创建
psql -h test-db -U billing_user -d llm_gateway_test -c "
SELECT table_name FROM information_schema.tables 
WHERE table_schema = 'public' 
AND table_name IN ('billing_configs', 'api_key_billing_map', 
                   'billing_plans', 'booster_packs');"

# 4. 检查默认套餐
psql -h test-db -U billing_user -d llm_gateway_test -c "
SELECT plan_id, plan_name, monthly_quota, base_price_cents 
FROM billing_plans WHERE is_active = true;"
```

#### 验收标准
- [ ] 4个表全部创建成功
- [ ] 3个默认套餐已插入
- [ ] 索引和触发器创建成功
- [ ] 外键约束正常工作

#### 风险提示
⚠️ 确认api_keys表已存在，否则外键约束会失败

---

### 任务 2: 配置Redis连接 ⚠️

**优先级**: 最高  
**预计时间**: 20分钟  
**负责人**: 待指定  

#### 配置文件修改
在主配置文件中添加：
```yaml
billing:
  redis:
    addr: "redis-billing.prod:6379"
    password: "{{REDIS_PASSWORD}}"  # 从环境变量或密钥管理获取
    db: 1
    pool_size: 50
    min_idle_conns: 10
    dial_timeout: 5s
    read_timeout: 3s
    write_timeout: 3s
```

#### 初始化代码（在main.go或初始化文件）
```go
// 创建Redis客户端
redisClient := billing.NewRedisClientFromOptions(billing.RedisConfigOptions{
    Addr:         cfg.Billing.Redis.Addr,
    Password:     cfg.Billing.Redis.Password,
    DB:           cfg.Billing.Redis.DB,
    PoolSize:     cfg.Billing.Redis.PoolSize,
    MinIdleConns: cfg.Billing.Redis.MinIdleConns,
})

// 创建容错缓存
redisCache := billing.NewResilientRedisCache(redisClient, "billing:", 
    func(op string, err error) {
        log.Errorf("Billing Redis error [%s]: %v", op, err)
    })

// 创建配额管理器
quotaManager := billing.NewRedisQuotaManager(redisClient)
```

#### 验收标准
- [ ] Redis连接配置正确
- [ ] 连接池参数合理
- [ ] 错误日志回调已配置
- [ ] 配额管理器初始化成功

---

### 任务 3: 集成到API验证中间件 ⚠️

**优先级**: 最高  
**预计时间**: 1小时  
**负责人**: 待指定  

#### 中间件集成代码
```go
// 在AuthMiddleware中添加
func (m *AuthMiddleware) Authenticate(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        apiKey := extractAPIKey(r)
        
        // 1. 加载计费配置
        config, err := m.billingLoader.LoadByAPIKey(r.Context(), apiKey)
        if err != nil {
            log.Warnf("Failed to load billing config: %v", err)
            // 降级：使用默认配置或返回错误
        }
        
        // 2. 保存到context供后续使用
        ctx := context.WithValue(r.Context(), "billing_config", config)
        r = r.WithContext(ctx)
        
        next.ServeHTTP(w, r)
    })
}

// 在请求处理后记录使用量
func (h *Handler) RecordUsage(ctx context.Context, tenantID string, tokensUsed int64) {
    config := ctx.Value("billing_config").(*billing.BillingConfig)
    
    // 套餐制：实时记录配额使用
    if config.BillingMode == billing.ModeTokenPlan {
        h.quotaManager.RecordUsage(ctx, tenantID, tokensUsed)
    }
    
    // 增值包：实时扣减
    if config.BillingMode == billing.ModeBoosterPack {
        h.packManager.DeductFromPacks(ctx, tenantID, tokensUsed, 
            config.DeductionStrategy)
    }
}
```

#### 验收标准
- [ ] 中间件正确加载配置
- [ ] 配置保存到context
- [ ] 套餐制配额实时记录
- [ ] 增值包实时扣减
- [ ] 错误处理健壮

---

## 🟡 P1 任务 - 一周内完成

### 任务 4: 配置定时任务

**优先级**: 高  
**预计时间**: 2小时  
**负责人**: 待指定  

#### Cron任务配置
```go
import "github.com/robfig/cron/v3"

func SetupBillingCronJobs(
    loader *billing.DatabaseConfigLoader,
    quotaManager billing.QuotaManager,
    packManager billing.PackManager,
) {
    c := cron.New()
    
    // 1. 配额重置（每月1号0点）
    c.AddFunc("0 0 1 * *", func() {
        log.Info("Starting monthly quota reset")
        // TODO: 遍历所有套餐制客户重置配额
        // 实现逻辑：
        // - 查询所有billing_mode='token_plan'的配置
        // - 调用quotaManager.ResetQuota(ctx, tenantID)
    })
    
    // 2. 增值包过期检查（每天0点）
    c.AddFunc("0 0 * * *", func() {
        log.Info("Checking expired booster packs")
        // TODO: 遍历所有租户检查过期
        // packManager.ExpirePacks(ctx, "")
    })
    
    // 3. 热数据预加载（每5分钟）
    c.AddFunc("*/5 * * * *", func() {
        ctx := context.Background()
        if err := loader.PreloadHotConfigs(ctx, 1000); err != nil {
            log.Errorf("Failed to preload hot configs: %v", err)
        }
    })
    
    c.Start()
    log.Info("Billing cron jobs started")
}
```

#### 验收标准
- [ ] 配额重置定时任务运行正常
- [ ] 增值包过期检查正常
- [ ] 热数据预加载正常
- [ ] 日志记录完整

---

### 任务 5: 添加监控指标

**优先级**: 高  
**预计时间**: 1.5小时  
**负责人**: 待指定  

#### Prometheus指标定义
```go
import "github.com/prometheus/client_golang/prometheus"

var (
    billingCacheL1HitRate = prometheus.NewGauge(prometheus.GaugeOpts{
        Name: "billing_cache_l1_hit_rate",
        Help: "L1 cache hit rate",
    })
    
    billingCacheL2HitRate = prometheus.NewGauge(prometheus.GaugeOpts{
        Name: "billing_cache_l2_hit_rate",
        Help: "L2 cache hit rate",
    })
    
    billingQuotaUtilization = prometheus.NewGaugeVec(
        prometheus.GaugeOpts{
            Name: "billing_quota_utilization",
            Help: "Quota utilization percentage",
        },
        []string{"tenant_id"},
    )
    
    billingRequestsTotal = prometheus.NewCounterVec(
        prometheus.CounterOpts{
            Name: "billing_requests_total",
            Help: "Total billing requests",
        },
        []string{"billing_mode", "status"},
    )
)

func init() {
    prometheus.MustRegister(billingCacheL1HitRate)
    prometheus.MustRegister(billingCacheL2HitRate)
    prometheus.MustRegister(billingQuotaUtilization)
    prometheus.MustRegister(billingRequestsTotal)
}

// 定期上报指标
func StartMetricsReporter(cache *billing.MultiLevelCache) {
    go func() {
        ticker := time.NewTicker(10 * time.Second)
        for range ticker.C {
            stats := cache.Stats()
            billingCacheL1HitRate.Set(stats.L1HitRate)
            billingCacheL2HitRate.Set(stats.L2HitRate)
        }
    }()
}
```

#### 验收标准
- [ ] 缓存命中率指标正常上报
- [ ] 配额使用率指标正常
- [ ] 请求计数指标正常
- [ ] Prometheus能正常抓取

---

### 任务 6: 配置告警规则

**优先级**: 中  
**预计时间**: 30分钟  
**负责人**: 待指定  

#### Prometheus告警规则
创建文件：`prometheus_alerts_billing.yml`
```yaml
groups:
  - name: billing_cache
    interval: 1m
    rules:
      - alert: BillingCacheL1LowHitRate
        expr: billing_cache_l1_hit_rate < 0.90
        for: 5m
        labels:
          severity: warning
          component: billing
        annotations:
          summary: "计费系统L1缓存命中率低于90%"
          description: "当前命中率: {{ $value | humanizePercentage }}"
      
      - alert: BillingCacheL2LowHitRate
        expr: billing_cache_l2_hit_rate < 0.85
        for: 5m
        labels:
          severity: warning
          component: billing
        annotations:
          summary: "计费系统L2缓存命中率低于85%"
          description: "当前命中率: {{ $value | humanizePercentage }}"
  
  - name: billing_quota
    interval: 1m
    rules:
      - alert: BillingQuotaHigh
        expr: billing_quota_utilization > 90
        for: 10m
        labels:
          severity: info
          component: billing
        annotations:
          summary: "租户 {{ $labels.tenant_id }} 配额使用率超过90%"
          description: "当前使用率: {{ $value | humanizePercentage }}"
      
      - alert: BillingQuotaExhausted
        expr: billing_quota_utilization >= 100
        for: 1m
        labels:
          severity: warning
          component: billing
        annotations:
          summary: "租户 {{ $labels.tenant_id }} 配额已用尽"
          description: "需要检查超额计费或增加配额"
```

#### 验收标准
- [ ] 告警规则加载到Prometheus
- [ ] 告警通知渠道配置正确
- [ ] 测试告警能正常触发

---

## 🟢 P2 任务 - 未来优化

### 任务 7: 实现HTTP Handlers

**优先级**: 中  
**预计时间**: 3小时  

创建`handlers/billing_handler.go`，绑定Admin API到路由。

---

### 任务 8: 添加认证中间件

**优先级**: 中  
**预计时间**: 1小时  

Admin API需要super_admin或admin_key权限验证。

---

### 任务 9: 实现分布式锁

**优先级**: 中  
**预计时间**: 2小时  

增值包高并发扣减需要分布式锁防止竞争条件。

---

### 任务 10: 执行压力测试

**优先级**: 中  
**预计时间**: 4小时  

验证10K req/s并发能力，识别性能瓶颈。

---

### 任务 11: 开发前端管理界面

**优先级**: 低  
**预计时间**: 2周  

实现配置管理、套餐选择、增值包购买、配额Dashboard等页面。

---

## 📋 任务执行检查清单

### 部署前检查
- [ ] 所有P0任务完成
- [ ] 测试环境验证通过
- [ ] 生产环境凭据已配置
- [ ] 备份计划已制定
- [ ] 回滚方案已准备

### 部署后验证
- [ ] 数据库表创建成功
- [ ] Redis连接正常
- [ ] API响应正常
- [ ] 日志无错误
- [ ] 监控指标正常

### 一周内跟进
- [ ] 定时任务运行正常
- [ ] 告警配置生效
- [ ] 性能指标达标
- [ ] 无生产事故

---

## 📞 联系信息

**项目仓库**: codeup.aliyun.com:kaixuan/official-deploy/llm-gateway-go  
**主分支**: main (commit 2c1892cd9)  
**文档位置**: docs/handoff/billing-system-handoff-2024-11-29.md  
**审计报告**: docs/audit/billing-system-audit-2024-11-29.md  

**紧急联系**: 如遇到问题，请查阅交接文档或审计报告

---

**任务清单生成日期**: 2024-11-29  
**状态**: ✅ 已生成，待执行
