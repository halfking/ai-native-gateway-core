# P0 任务 3：数据面计费集成方案

**日期**: 2026-11-29  
**状态**: 规划中  
**优先级**: P0（阻塞部署）

## 背景

根据 `docs/handoff/billing-next-steps-2024-11-29.md`，P0 任务 1（迁移）和任务 2（Redis配置）已完成：
- ✅ 迁移 1008 已投递（4表创建完成）
- ✅ Redis 配置完成（SetupStack 中已接线）
- ✅ Admin API 已接线（管理面可用）
- ⚠️ **数据面未接线** - L166 明确说明"数据面鉴权接线属下一批"

## 当前架构

### 现有计费系统
- `maas.Service` - 基于积分的旧计费系统
- 已集成到 streaming handler (`h.maasSvc`)
- 提供 `PreCheckCredits`、`CalculateCredits` 等方法

### 新计费系统
- `maas/billing` - 分层计费系统
- 三种模式：pay_as_you_go / token_plan / booster_pack
- 组件：Loader (配置) / QuotaManager (套餐配额) / PackManager (增值包)
- **当前仅接入 Admin API**

### 集成点分析
```go
// cmd/gateway/main.go:3660
billingStack, _ := billing.SetupStack(adminDB, redisClientRaw, 10000)
adminHandler.SetBillingAdmin(billingAPI) // ← 仅管理面

// domains/streaming/handler.go:1332
type ChatHandler struct {
    maasSvc *maas.Service // ← 旧计费系统
    // 需要新增：billing 组件
}
```

## 集成方案

### 方案 A：Handler 注入（推荐）
遵循现有模式，将 billing 组件注入 ChatHandler：

```go
// 1. ChatHandler 新增字段
type ChatHandler struct {
    maasSvc        *maas.Service
    billingLoader  *billing.DatabaseConfigLoader  // 新增
    billingQuota   billing.QuotaManager            // 新增
    billingPacks   billing.PackManager             // 新增
}

// 2. main.go 注入
chatHandler.SetBillingComponents(
    billingStack.Loader,
    billingStack.QuotaManager,
    billingStack.PackManager,
)

// 3. 请求处理流程
func (h *ChatHandler) ServeHTTP(w, r) {
    keyInfo := h.verifyKey(r) // 现有鉴权
    
    // 加载计费配置
    if h.billingLoader != nil {
        config, _ := h.billingLoader.LoadByTenant(ctx, keyInfo.TenantID)
        ctx = withBillingConfig(ctx, config) // 注入 context
    }
    
    // ... 执行请求 ...
    
    // 记录使用量
    if config != nil && tokensUsed > 0 {
        h.recordBillingUsage(ctx, keyInfo.TenantID, config, tokensUsed)
    }
}

// 4. 使用量记录
func (h *ChatHandler) recordBillingUsage(ctx, tenantID, config, tokens) {
    switch config.BillingMode {
    case billing.ModeTokenPlan:
        h.billingQuota.RecordUsage(ctx, tenantID, tokens)
    case billing.ModeBoosterPack:
        // Calculate 时已扣减，这里无需操作
    case billing.ModePayAsYouGo:
        // 异步账单生成，无需实时记录
    }
}
```

**优点**：
- 符合现有架构模式
- 可精确控制计费时机
- 便于访问请求上下文（token 数、模型等）

**缺点**：
- 需要修改 ChatHandler 结构
- 需要同步修改 MessagesHandler、ResponsesHandler

### 方案 B：中间件包装（不推荐）
使用 HTTP 中间件在外层拦截：

**缺点**：
- Token 数在 handler 内部计算，中间件层无法准确获取
- 与现有模式不一致
- 需要通过 context 或 header 传递 token 数（hacky）

## 实施步骤（方案 A）

### Step 1: 扩展 ChatHandler
```bash
# domains/streaming/handler.go
# 1. 新增字段（3个 billing 组件）
# 2. 新增 SetBillingComponents 方法
# 3. 新增 recordBillingUsage 私有方法
```

### Step 2: 配置加载集成
```bash
# domains/streaming/handler.go ServeHTTP
# 在 keyInfo 获取后，立即加载 billing config
# 注入 context 供下游使用
```

### Step 3: 使用量记录集成
```bash
# domains/streaming/handler.go
# 在 token 统计完成后（现有逻辑已有），调用 recordBillingUsage
# 参考现有 h.maasSvc.CalculateCredits 的调用点
```

### Step 4: main.go 接线
```bash
# cmd/gateway/main.go
# 在 billingStack 创建后，将组件传给 chatHandler
# 同步传给 messagesHandler、responsesHandler
```

### Step 5: 测试
```bash
# 单元测试：billing config 加载 + 使用量记录
# 集成测试：三种计费模式的端到端流程
# 降级测试：billing 组件不可用时的 fail-open 行为
```

## 降级策略

1. **Loader 不可用**：跳过配置加载，请求继续（fail-open）
2. **QuotaManager nil**：token_plan 模式降级，记录警告
3. **配置查询失败**：使用默认配置或跳过计费
4. **使用量记录失败**：记录错误日志，不阻塞响应

## 验收标准

- [ ] 三种计费模式都能正确加载配置
- [ ] token_plan 模式实时扣减配额
- [ ] booster_pack 模式正确识别（Calculate 在引擎内）
- [ ] pay_as_you_go 模式不做实时记录
- [ ] 降级场景测试通过（loader nil / quota nil / 查询失败）
- [ ] 对现有流量零影响（旧 maas.Service 继续工作）

## 风险与注意事项

1. **双计费风险**：新旧系统可能重复计费
   - 缓解：通过租户配置控制使用哪个系统
   - 建议：增加 feature flag 控制新系统启用

2. **性能影响**：每个请求增加一次配置查询
   - 缓解：三级缓存（L1 内存 + L2 Redis + L3 DB）
   - 预期：L1 命中率 >95%，延迟 <1ms

3. **token 统计准确性**：依赖现有 token 计数逻辑
   - 验证：与现有 request_logs 中的 total_tokens 对比
   - 告警：差异 >5% 时触发监控

## 后续任务

完成 P0 Task 3 后，继续：
- P1 Task 4：配置定时任务（配额重置/增值包过期）
- P1 Task 5：Prometheus 监控指标
- P1 Task 6：告警规则配置
