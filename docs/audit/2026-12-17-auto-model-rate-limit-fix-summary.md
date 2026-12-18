# Auto 模型 Rate Limit 回退修复总结

## 修复日期
2026-12-17

## 问题描述

用户报告：使用 `model=auto` 时，当选中的模型（如 `glm-5.3-flash`）的所有候选节点都因 rate limiting 失败后，会话直接中断，而不是自动切换到备用模型。

### 错误信息
```
Rate limited by all providers for model 'glm-5.3-flash'. All 3 candidates failed.
provider_code=rate_limit model=auto retryable=false reason=unknown
```

### 预期行为
- `retryable` 应该是 `true`（瞬态错误可重试）
- 系统应该自动切换到备选模型
- 会话不应该中断

## 根因分析

### 1. 系统已有完整的模型切换机制

代码中有三层模型切换机制：

**Layer 1: 零候选重选**（`auto_route_reselect.go`）
- 触发时机：解析候选时发现零候选
- 作用域：Handler 层，发生在 dispatch 之前

**Layer 2: Dispatch 层模型切换**（`dispatcher.go:188-288`）
- 触发时机：当前模型的所有凭据耗尽（ErrNoRoute）
- 决策函数：`PlanNoRoute` + `PlanModelChange`
- 启用条件：`modelChangeEnabled && qr.AllowModelChange`
- 状态：默认已启用（2026-11-16）

**Layer 3: Handler 层 D5 回退**（`handler.go:5452-5576`）
- 触发时机：executor 返回 Exhausted 错误
- 限制条件太严格，实际未启用

### 2. Rate Limit 错误已正确设置 retryable=true

在 `handler.go:5993` 已设置：
```go
debugInfo := map[string]any{
    "retryable": true,  // ✓ 正确设置
    "retry_after": retryAfter,
}
```

但用户报告显示 `retryable=false`，说明走到了其他错误处理分支。

### 3. 问题根因推断

- **Handler 层直接返回错误**：在检测到所有候选都因 rate_limit 失败后，直接响应客户端
- **没有给 Dispatch 层模型切换机会**：错误在到达 tryModelChangeOutcome 之前就被返回
- **或者权限未正确传递**：`qr.AllowModelChange` 未设置为 true
- **或者备选模型列表为空**：`AutoFallbackModels` 或 `ModelAlternatives` 为空

## 已实施的修复

### 1. 添加诊断日志到 Dispatcher 层

**文件**：`domains/dispatch/dispatcher.go:192`

```go
func (p *Pipeline) tryModelChangeOutcome(qr *QueuedRequest, outcome ForwardOutcome) {
    cause := outcome.Err
    
    // 诊断日志：追踪模型切换决策过程
    modelChangeEnabled := p.modelChangeEnabled()
    allowModelChange := qr != nil && qr.AllowModelChange
    modelAlternatives := p.modelChangeCandidates(qr)
    triedModels := 0
    if qr != nil {
        triedModels = len(qr.TriedModels)
    }
    
    slog.Info("tryModelChangeOutcome: evaluating model switch",
        "request_id", func() string { if qr != nil { return qr.ID } return "" }(),
        "model_change_enabled", modelChangeEnabled,
        "allow_model_change", allowModelChange,
        "alternatives_count", len(modelAlternatives),
        "tried_models_count", triedModels,
        "error_kind", outcome.ErrorKind,
        "error", cause)
    
    // ... 原有代码
}
```

**目的**：追踪模型切换决策的完整过程，定位阻塞点。

### 2. 添加诊断日志到 Handler 层 Rate Limit 处理

**文件**：`domains/streaming/handler.go:5977`

```go
if execErrTyped.LastKind == errorsx.KindRateLimit {
    // 诊断日志：追踪 rate_limit 错误处理和模型切换决策
    isAutoReq := logCtx != nil && logCtx.IsAutoRequest
    hasAlternatives := logCtx != nil && len(logCtx.AutoFallbackModels) > 0
    modelChangeEnabled := dispatchAllowModelChangeEnabled()
    
    slog.Info("rate_limit: all candidates failed",
        "request_id", requestID,
        "model", clientModel,
        "tried", execErrTyped.Tried,
        "is_auto_request", isAutoReq,
        "has_alternatives", hasAlternatives,
        "alternatives_count", func() int { 
            if logCtx != nil { return len(logCtx.AutoFallbackModels) } 
            return 0 
        }(),
        "model_change_enabled", modelChangeEnabled,
        "dispatch_allow_model_change", dispatchAllowModelChange)
    
    // ... 原有错误处理代码
}
```

**目的**：在 rate_limit 错误发生时记录关键状态，帮助诊断为什么模型切换未触发。

### 3. 创建测试框架

**文件**：`domains/streaming/auto_model_switch_rate_limit_test.go`

创建了三个测试用例骨架：
- `TestAutoModelSwitchOnRateLimit`：端到端测试
- `TestRateLimitErrorPreservesRetryable`：验证 retryable 标记
- `TestDispatchModelChangeOnRateLimit`：验证 dispatch 层决策

### 4. 创建分析文档

**文件**：`docs/audit/2026-12-17-auto-model-fallback-rate-limit-analysis.md`

完整记录了问题分析、三层切换机制、解决方案等。

## 验证计划

### 阶段 1：诊断验证（需要部署）

1. **部署到测试环境**
2. **复现问题**：发送 `model=auto` 请求，触发 rate limit
3. **收集日志**：
   - `tryModelChangeOutcome` 是否被调用？
   - 如果未调用，错误在哪一层被拦截？
   - 如果被调用，`allow_model_change` 和 `alternatives_count` 的值是什么？
4. **根据日志确定根因**

### 阶段 2：实施修复（待日志分析后）

根据日志分析结果，可能的修复方向：

**方向 A：确保 AllowModelChange 权限传递**
- 验证 `dispatchAllowModelChange` 正确计算
- 验证传递到 ExecParams.DispatchAllowModelChange
- 验证传递到 qr.AllowModelChange

**方向 B：确保备选模型列表不为空**
- 验证 `AutoFallbackModels` 或 `ModelAlternatives` 被正确填充
- 验证 auto-route 决策后备选模型列表被保存

**方向 C：修正错误处理路径**
- 在 handler 层 rate_limit 分支中，不要直接返回错误
- 或者在返回前检查是否应该触发模型切换

### 阶段 3：测试验证

1. **实现测试用例**
2. **端到端测试**：验证 rate_limit 触发模型切换
3. **单元测试**：验证各层决策逻辑
4. **回归测试**：确保不影响现有功能

## 下一步行动

### 立即可做

✅ **已完成**：
1. 添加诊断日志到 dispatcher.go
2. 添加诊断日志到 handler.go rate_limit 分支
3. 创建测试框架
4. 创建分析文档

### 需要环境/数据

⏳ **待执行**（需要部署）：
1. 部署到测试环境
2. 复现问题并收集日志
3. 分析日志确定具体根因
4. 实施针对性修复
5. 验证修复有效性

### 长期优化

📋 **待规划**：
1. 增强模型切换的可观测性
2. 添加模型切换的 metrics
3. 优化错误处理链路
4. 完善测试覆盖

## 相关文件

- `domains/dispatch/dispatcher.go` - 模型切换决策逻辑
- `domains/dispatch/planner.go` - 切换计划函数
- `domains/dispatch/gate.go` - 模型切换开关
- `domains/streaming/handler.go` - 错误处理和响应
- `domains/streaming/auto_route_reselect.go` - 零候选重选
- `docs/audit/2026-12-17-auto-model-fallback-rate-limit-analysis.md` - 详细分析

## 注意事项

1. **诊断日志是临时的**：验证完成后应该考虑是否保留或降级为 Debug 级别
2. **测试需要完整实现**：当前是骨架，需要根据实际修复方案完善
3. **修复需要验证**：必须在真实环境中复现问题并验证修复有效
4. **不要过早优化**：先解决用户报告的问题，再考虑系统性优化
