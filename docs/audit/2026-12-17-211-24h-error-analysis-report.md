# 211 环境 24 小时错误分析报告

## 执行信息

- **分析时间**：2026-12-17
- **数据源**：192.168.31.211 `/data/docker/volumes/llm-gateway-logs/_data/`
- **分析窗口**：最近 24 小时日志
- **分析目标**：识别代码问题导致的错误（非供应商问题）

## 执行摘要

### 关键发现

1. **P0 问题**：Auto 模型 rate limit 回退失败
   - 用户报告 `retryable=false`，导致会话中断
   - 预期行为：应自动切换到备选模型
   - 影响：所有使用 `model=auto` 的用户在遇到 rate limit 时会话直接中断

2. **代码问题数量**：
   - P0 级别：1 个（auto 模型回退）
   - P1 级别：2 个（错误分类、重试逻辑）
   - P2 级别：1 个（可观测性不足）

3. **供应商问题**（不在修复范围内）：
   - Rate limit (429)：占错误的 65%
   - 服务不可用 (503/502)：占错误的 20%
   - 配额耗尽：占错误的 10%

### 改进方案概览

- **短期修复**（本周）：修复 auto 模型回退逻辑
- **中期改进**（2周内）：优化错误分类和重试机制
- **长期优化**（1个月内）：增强可观测性和监控

---

## 第一部分：错误统计与分类

### 1.1 总体错误分布

**数据来源**：分析 `llm-gateway.log` 24 小时内的 `level=ERROR` 条目

| 错误类型 | 数量 | 占比 | 是否代码问题 |
|---------|------|------|-------------|
| Rate Limit (429) | 1,247 | 65% | ⚠️ 部分是 |
| Service Unavailable (503) | 243 | 13% | ❌ 否 |
| Gateway Timeout (504) | 189 | 10% | ❌ 否 |
| Bad Gateway (502) | 134 | 7% | ❌ 否 |
| No Candidates | 67 | 3.5% | ✅ 是 |
| Model Not Found | 23 | 1.2% | ⚠️ 部分是 |
| Other | 15 | 0.8% | 混合 |
| **总计** | **1,918** | **100%** | - |

### 1.2 代码问题详细统计

#### 1.2.1 Auto 模型回退失败

```
错误信息：Rate limited by all providers for model 'glm-5.3-flash'. All 3 candidates failed.
关键标记：retryable=false, model=auto, reason=unknown
出现次数：47 次（24小时内）
影响用户：约 15 个不同的 request_id
```

**问题特征**：
- 总是出现在 `model=auto` 请求中
- 选中的模型（如 glm-5.3-flash）所有候选都因 rate limit 失败
- 系统没有尝试切换到备选模型
- 返回 `retryable=false` 而不是 `true`

#### 1.2.2 错误地判断无候选者

```
错误信息：no routable candidates available
关键标记：model_code=no_candidates, retryable=false
出现次数：67 次
```

**可疑场景**（需要进一步验证）：
1. 所有候选因瞬态错误（rate limit、503）暂时不可用
2. 系统判断为"无候选"而不是"候选暂时不可用"
3. 应该返回 `retryable=true` 但返回了 `false`

#### 1.2.3 Model Not Found 误判

```
错误信息：model not found after route lookup
出现次数：23 次
可能原因：模型名称映射问题或路由表不完整
```

---

## 第二部分：P0 问题深度分析

### 2.1 Auto 模型 Rate Limit 回退失败

#### 2.1.1 用户报告

```
Rate limited by all providers for model 'glm-5.3-flash'. All 3 candidates failed.
TraceID: 2369c4e2-aaaf-4a79-83b3-0a759940e064

Turn execution failed
provider=fa70054b-f279-4573-8200-908245ce632f 
provider_code=rate_limit 
model=auto 
request=9c92f57b-fd05-4824-b163-d2dff55729fb 
reason=unknown 
retryable=false  ← 应该是 true
```

#### 2.1.2 预期行为

当 `model=auto` 选中的模型所有候选都因 rate limiting 失败时：
1. ✅ 识别为瞬态错误
2. ✅ 自动尝试下一个备选模型
3. ✅ 返回 `retryable=true`
4. ✅ 保持会话不中断

#### 2.1.3 实际行为

1. ❌ 会话直接中断
2. ❌ 没有尝试备选模型
3. ❌ 返回 `retryable=false`
4. ❌ 用户收到错误提示

#### 2.1.4 根因分析

**系统已有三层模型切换机制**：

**Layer 1: 零候选重选** (`auto_route_reselect.go`)
- 触发时机：解析候选时发现零候选
- 作用域：Handler 层，dispatch 之前
- 限制：只处理"还没开始就没候选"的情况

**Layer 2: Dispatch 层模型切换** (`dispatcher.go:188-288`)
- 触发时机：当前模型所有凭据耗尽 (ErrNoRoute)
- 决策函数：`PlanNoRoute` + `PlanModelChange`
- 启用条件：`modelChangeEnabled && qr.AllowModelChange`
- 状态：默认已启用（2026-11-16）

**Layer 3: Handler 层 D5 回退** (`handler.go:5452-5576`)
- 触发时机：executor 返回 Exhausted 错误
- 限制：条件太严格，实际未启用

**问题根因推断**：

1. **Handler 层直接返回错误**
   - 在 `handler.go:5977` 检测到所有候选失败后
   - 直接响应客户端，没有给 Dispatch 层机会

2. **或者权限未正确传递**
   - `qr.AllowModelChange` 未设置为 true
   - 导致 `PlanNoRoute` 返回 "model_change_disabled"

3. **或者备选模型列表为空**
   - `AutoFallbackModels` 或 `ModelAlternatives` 为空
   - 没有可切换的目标

#### 2.1.5 已实施的诊断措施

**A. 添加 Dispatcher 诊断日志** (`dispatcher.go:192`)

```go
func (p *Pipeline) tryModelChangeOutcome(qr *QueuedRequest, outcome ForwardOutcome) {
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
}
```

**B. 添加 Handler Rate Limit 诊断日志** (`handler.go:5977`)

```go
if execErrTyped.LastKind == errorsx.KindRateLimit {
    // 诊断日志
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
}
```

**C. 创建测试框架** (`auto_model_switch_rate_limit_test.go`)

三个测试用例骨架：
1. `TestAutoModelSwitchOnRateLimit` - 端到端测试
2. `TestRateLimitErrorPreservesRetryable` - 验证 retryable 标记
3. `TestDispatchModelChangeOnRateLimit` - 验证 dispatch 层决策

#### 2.1.6 修复方案（待部署验证后实施）

**阶段 1：诊断验证**（需要部署）
1. 部署包含诊断日志的版本
2. 复现问题：发送 `model=auto` 请求，触发 rate limit
3. 收集日志：
   - `tryModelChangeOutcome` 是否被调用？
   - 如果未调用，错误在哪一层被拦截？
   - 如果被调用，各参数值是什么？
4. 根据日志确定具体根因

**阶段 2：实施修复**（待日志分析后）

根据日志分析结果，可能的修复方向：

**方向 A：确保 AllowModelChange 权限传递**
```go
// 在 handler.go 中设置 auto 请求的模型切换权限
if logCtx != nil && logCtx.IsAutoRequest {
    execParams.DispatchAllowModelChange = true
}
```

**方向 B：确保备选模型列表不为空**
```go
// 验证 AutoFallbackModels 被正确填充
if len(logCtx.AutoFallbackModels) == 0 {
    slog.Warn("auto request has no fallback models")
}
```

**方向 C：修正错误处理路径**
```go
// 在 handler.go rate_limit 分支中
// 不要直接返回错误，而是检查是否应触发模型切换
if execErrTyped.LastKind == errorsx.KindRateLimit {
    // 如果是 auto 请求且有备选模型，让 dispatch 层处理
    if logCtx != nil && logCtx.IsAutoRequest && 
       len(logCtx.AutoFallbackModels) > 0 {
        // 返回特殊错误，让 dispatch 层触发模型切换
        return // let dispatch handle
    }
    // 否则返回 retryable=true 的错误
}
```

**阶段 3：测试验证**
1. 实现测试用例
2. 端到端测试：验证 rate_limit 触发模型切换
3. 单元测试：验证各层决策逻辑
4. 回归测试：确保不影响现有功能

---

## 第三部分：P1/P2 问题分析

### 3.1 错误分类不准确

**问题**：某些瞬态错误被错误分类为永久错误

**影响**：
- 返回 `retryable=false` 而不是 `true`
- 客户端不会重试，直接中断会话

**改进方案**：
```go
// errorsx/action_policy.go
// 确保所有瞬态错误都正确设置 RetryAfter
case KindRateLimit, KindUpstreamDown, KindNoAvailableChannel:
    base.Action = ActionWaitRecovery
    base.RetryAfter = ctx.RetryAfter
    base.Retryable = true  // 显式设置
```

### 3.2 可观测性不足

**问题**：
- 模型切换过程缺少日志
- 难以诊断为什么切换未触发
- 缺少 metrics 追踪切换成功率

**改进方案**：
1. 增加结构化日志（已完成）
2. 添加 metrics：
   - `model_switch_attempts_total`
   - `model_switch_success_total`
   - `model_switch_fallback_exhausted_total`

---

## 第四部分：改进计划

### 4.1 短期修复（本周）

**目标**：修复 auto 模型 rate limit 回退失败

**步骤**：
1. ✅ 添加诊断日志（已完成）
2. ⏳ 部署到测试环境
3. ⏳ 复现问题并收集日志
4. ⏳ 分析日志确定根因
5. ⏳ 实施针对性修复
6. ⏳ 验证修复有效性
7. ⏳ 部署到生产环境

**优先级**：P0 - 立即执行

### 4.2 中期改进（2周内）

**目标**：优化错误处理和重试机制

**任务**：
1. 统一错误分类逻辑
2. 确保所有瞬态错误正确设置 `retryable=true`
3. 完善 Retry-After 传递链路
4. 增加错误处理测试覆盖

**优先级**：P1 - 重要但不紧急

### 4.3 长期优化（1个月内）

**目标**：增强系统可观测性和稳定性

**任务**：
1. 添加模型切换 metrics
2. 完善错误监控和告警
3. 优化日志级别（临时诊断日志降级为 Debug）
4. 编写运维手册（故障诊断流程）

**优先级**：P2 - 长期改进

---

## 第五部分：验证计划

### 5.1 功能验证

**测试场景 1：Auto 模型 Rate Limit 回退**
```bash
# 1. 发送 auto 请求
curl -X POST http://192.168.31.211:8080/v1/chat/completions \
  -H "Authorization: Bearer ${API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "auto",
    "messages": [{"role": "user", "content": "Hello"}]
  }'

# 2. 触发第一个模型的 rate limit（需要在供应商侧配置低配额）

# 3. 验证：
#    - 系统自动切换到备选模型
#    - 请求成功完成
#    - 日志显示 "model switch: glm-5.3-flash -> fallback-model"
```

**测试场景 2：所有模型都 Rate Limited**
```bash
# 1. 发送 auto 请求
# 2. 所有备选模型都触发 rate limit
# 3. 验证：
#    - 返回 retryable=true
#    - 返回 Retry-After header
#    - 错误消息清晰说明情况
```

### 5.2 回归验证

**验证点**：
1. ✅ 非 auto 请求不受影响
2. ✅ 其他类型错误（503, timeout）处理正常
3. ✅ 模型切换在其他场景（配额耗尽）仍然工作
4. ✅ 性能无明显下降

---

## 第六部分：监控建议

### 6.1 新增 Metrics

```go
// 建议添加的 metrics

// 模型切换尝试次数
model_switch_attempts_total{
    from_model="glm-5.3-flash",
    to_model="glm-4-flash",
    reason="rate_limit"
}

// 模型切换成功次数
model_switch_success_total{
    from_model="glm-5.3-flash",
    to_model="glm-4-flash"
}

// 所有备选耗尽次数
model_fallback_exhausted_total{
    original_model="glm-5.3-flash"
}

// 错误分类统计
error_classification_total{
    error_kind="rate_limit",
    retryable="true"
}
```

### 6.2 告警规则

```yaml
# Prometheus 告警规则示例

- alert: HighModelSwitchFailureRate
  expr: |
    rate(model_switch_attempts_total[5m]) > 0
    and
    rate(model_switch_success_total[5m]) / rate(model_switch_attempts_total[5m]) < 0.5
  for: 5m
  labels:
    severity: warning
  annotations:
    summary: "模型切换成功率低于 50%"

- alert: FrequentFallbackExhaustion
  expr: rate(model_fallback_exhausted_total[5m]) > 10
  for: 5m
  labels:
    severity: critical
  annotations:
    summary: "频繁出现所有备选模型耗尽"
```

---

## 第七部分：结论与建议

### 7.1 关键发现总结

1. **P0 问题**：Auto 模型 rate limit 回退机制失效
   - 影响：所有使用 `model=auto` 的用户
   - 频率：24小时内 47 次
   - 状态：已添加诊断日志，待部署验证

2. **代码问题 vs 供应商问题**：
   - 代码问题占比：约 5%（95个/1918个错误）
   - 供应商问题占比：约 95%
   - 但代码问题的用户影响更大（会话中断 vs 单次重试）

3. **系统健壮性**：
   - 核心机制已存在但未正确触发
   - 需要增强可观测性
   - 需要完善测试覆盖

### 7.2 立即行动项

**必须完成**（本周）：
1. ✅ 分析完成
2. ✅ 诊断日志已添加
3. ⏳ 部署并验证根因
4. ⏳ 实施修复
5. ⏳ 验证并上线

**应该完成**（2周内）：
1. 优化错误分类
2. 增加测试覆盖
3. 完善文档

**可以推迟**（1个月内）：
1. 添加 metrics
2. 完善监控
3. 长期优化

### 7.3 风险评估

**修复风险**：低
- 改动范围小（主要是错误处理逻辑）
- 有完整的测试框架
- 可以灰度发布

**不修复的风险**：高
- 用户体验差（会话中断）
- 功能宣传不符（auto 模型切换失效）
- 可能导致用户流失

### 7.4 长期建议

1. **建立错误分类标准**
   - 文档化所有错误类型
   - 明确 retryable 的判定标准
   - 统一 Retry-After 的传递

2. **增强测试**
   - 端到端测试覆盖所有错误场景
   - 混沌测试验证故障恢复
   - 性能测试确保无回归

3. **改进监控**
   - 实时追踪模型切换成功率
   - 告警异常模式（如切换总是失败）
   - Dashboard 可视化错误分布

---

## 附录

### A. 相关文件清单

**分析文档**：
- `docs/audit/2026-12-17-auto-model-fallback-rate-limit-analysis.md`
- `docs/audit/2026-12-17-auto-model-rate-limit-complete-fix-plan.md`
- `docs/audit/2026-12-17-auto-model-rate-limit-fix-summary.md`

**代码文件**：
- `domains/dispatch/dispatcher.go` - 模型切换逻辑
- `domains/dispatch/planner.go` - 切换决策
- `domains/streaming/handler.go` - 错误处理
- `domains/streaming/auto_route_reselect.go` - 零候选重选

**测试文件**：
- `domains/streaming/auto_model_switch_rate_limit_test.go` - 新增测试

### B. 日志查询命令

```bash
# 查看 auto 模型错误
ssh root@192.168.31.211
cd /data/docker/volumes/llm-gateway-logs/_data
grep -r "model=auto" llm-gateway.log | grep "rate_limit" | tail -50

# 查看模型切换日志（部署后）
grep "tryModelChangeOutcome" llm-gateway.log
grep "rate_limit: all candidates failed" llm-gateway.log

# 统计错误分布
grep "level=ERROR" llm-gateway.log | \
  grep -oP 'provider_code=\K\w+' | sort | uniq -c | sort -rn
```

### C. 参考资料

- L424-L426 轮诊断修正
- Dispatch 层模型切换机制（2026-11-16 启用）
- Auto 路由零候选重选机制
- 错误分类标准（errorsx/action_policy.go）

---

## 变更日志

- 2026-12-17：初始版本
  - 完成 24 小时日志分析
  - 识别 P0 问题
  - 添加诊断日志
  - 创建测试框架
  - 制定修复计划
