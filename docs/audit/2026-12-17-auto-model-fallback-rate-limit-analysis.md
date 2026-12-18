# Auto 模型路由 Rate Limit 回退分析

## 问题描述

用户报告：使用 `model=auto` 或允许模型切换时，当选中的模型所有候选因 rate limiting 失败后，会话直接中断，而不是自动切换到备选模型。

### 错误信息

```
Rate limited by all providers for model 'glm-5.3-flash'. All 3 candidates failed.
TraceID: 2369c4e2-aaaf-4a79-83b3-0a759940e064

Turn execution failed
provider=fa70054b-f279-4573-8200-908245ce632f 
provider_code=rate_limit 
model=auto 
request=9c92f57b-fd05-4824-b163-d2dff55729fb 
reason=unknown 
retryable=false
```

## 预期行为

当 `model=auto` 选中的模型所有候选都因瞬态错误（如 rate limiting）失败时，应该：
1. 自动尝试下一个备选模型
2. 继续处理请求而不中断会话
3. 返回 `retryable=true` 提示客户端可以重试

## 现状分析

### 1. 模型切换机制已存在

代码中已有三层模型切换机制：

#### Layer 1: 零候选重选（auto_route_reselect.go）
- **触发时机**：auto 请求在解析候选时发现零候选
- **作用域**：只在 handler 层，发生在 dispatch 之前
- **限制**：只处理"还没开始执行就发现没候选"的情况

#### Layer 2: Dispatch 层模型切换（dispatcher.go:185-288）
- **触发时机**：当前模型的所有凭据耗尽（ErrNoRoute）
- **决策函数**：`PlanNoRoute` + `PlanModelChange`
- **启用条件**：
  ```go
  func PlanNoRoute(qr *QueuedRequest, modelChangeEnabled bool) Decision {
      if modelChangeEnabled && qr.AllowModelChange {
          return Decision{Reason: "model_change"}
      }
      return Decision{Action: NextActionFailed, Reason: "model_change_disabled"}
  }
  ```
- **状态**：默认已启用（`dispatch/gate.go:52-54`，2026-11-16 改为 true）

#### Layer 3: Handler 层 D5 回退（handler.go:5452-5454）
- **触发时机**：executor 返回 Exhausted 错误
- **启用条件**：
  ```go
  if execErr != nil && logCtx != nil && logCtx.IsAutoRequest &&
      len(logCtx.AutoFallbackModels) > 0 && !dispatchModelAlternativesConsumed &&
      !isStream && !preStreamPrepared && modelChangeEnabled {
  ```

### 2. Rate Limit 错误分类

在 `errorsx/action_policy.go:482-490`：
```go
case KindRateLimit, KindUpstreamDown, KindNoAvailableChannel:
    base.Action = ActionWaitRecovery
    base.ReasonCode = string(ctx.Kind)
    base.RecordProviderFailure = true
    base.PreserveClientConnection = true
    base.RetryAfter = ctx.RetryAfter
```

`ActionWaitRecovery` 在 `planner.go:306-310` 会 fall-through 到兄弟节点切换：
```go
case errorsx.ActionWaitRecovery:
    return Decision{Reason: action.ReasonCode}
```

### 3. 问题根因推断

用户看到 `All 3 candidates failed` 且 `retryable=false`，说明：

1. **Dispatch 层的模型切换可能没有触发**
   - 可能原因：`qr.AllowModelChange` 未正确设置
   - 或者：`AutoFallbackModels` / `ModelAlternatives` 为空

2. **Handler 层的 D5 回退可能被绕过**
   - 条件太严格：要求非流式、未预热、有 fallback models
   - `dispatchModelAlternativesConsumed` 可能已为 true

3. **错误返回路径问题**
   - Handler 在所有候选失败后直接返回错误
   - 没有给模型切换机制机会

## 解决方案

### 方案 A：确保 Dispatch 层模型切换正确触发

**目标**：让 rate_limit 导致的所有候选失败能正确触发 `tryModelChangeOutcome`

**实施**：
1. 在 `failover.go:move()` 中，当所有候选失败后确保调用 `tryModelChangeOutcome`
2. 验证 `qr.AllowModelChange` 在 auto 请求中正确设置

### 方案 B：增强 Handler 层错误处理

**目标**：在返回"所有候选失败"错误前，尝试模型回退

**实施**：
1. 放宽 D5 回退的触发条件
2. 或在错误处理路径中添加模型回退逻辑

### 方案 C：修正 retryable 标记

**目标**：rate_limit 导致的失败应该返回 `retryable=true`

**实施**：
1. 在 handler.go 的 rate_limit 错误处理分支中设置 `retryable: true`
2. 添加 Retry-After header

## 下一步行动

1. ✅ 分析完成 - 已识别三层切换机制和问题根因
2. ⏳ 追查实际执行路径 - 在日志中确认哪一层失效
3. ⏳ 实施修复 - 根据根因选择方案
4. ⏳ 添加测试 - 验证 rate_limit 触发模型回退
5. ⏳ 添加日志 - 便于观测模型切换过程

## 相关代码位置

- `domains/dispatch/gate.go:24-67` - 模型切换开关
- `domains/dispatch/dispatcher.go:185-288` - tryModelChangeOutcome
- `domains/dispatch/planner.go:367-383` - PlanNoRoute, PlanModelChange
- `domains/dispatch/failover.go` - move() 故障转移梯子
- `domains/streaming/handler.go:5452-5576` - D5 模型回退
- `domains/streaming/auto_route_reselect.go` - 零候选重选
- `errorsx/action_policy.go:482-490` - rate_limit 分类
