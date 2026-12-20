# Rate Limit 回退修复 - 执行摘要

## 时间线

- **2026-12-17**：首次修复（commit 48bfcc0ed4），但存在逻辑bug
- **2026-12-18**：发现并修正bug（commit d6cdc7222d）

## 问题回顾

用户报告：使用 `model=auto` 时，当选中的模型所有候选都因 rate_limit 失败后，会话直接中断，不会自动切换到备用模型。

```
TraceID: 2369c4e2-aaaf-4a79-83b3-0a759940e064
Rate limited by all providers for model 'glm-5.3-flash'. All 3 candidates failed.
provider_code=rate_limit model=auto retryable=false
```

## 修复过程

### 第一次尝试（2026-12-17，commit 48bfcc0ed4）

在 `handler.go:6007-6109` 添加了 rate_limit 场景的模型切换逻辑，但**复制了 D5 的互斥条件**。

**Bug**：条件中包含 `!dispatchModelAlternativesConsumed`，该变量对于 auto 请求永远为 `true`，导致条件永远不满足，代码块永远不执行。

### 第二次修复（2026-12-18，commit d6cdc7222d）

**核心修改**：移除互斥条件 `!dispatchModelAlternativesConsumed`

**原理**：
- D5 的互斥条件是为了避免 handler 层和 dispatcher 层双跑
- 但 rate_limit 错误在 handler 层被拦截，不会回到 dispatcher
- 因此不会双跑，不需要互斥条件

**新增诊断日志**：
1. 条件检查日志（L5997-6006）：完整的变量状态
2. **进入回退逻辑标志**（L6023-6026）：
   ```
   rate_limit: ENTERING model fallback logic
   ```

## 验证方法

### 在 211 真机环境

**1. 部署新版本**（commit d6cdc7222d）

**2. 复现问题**：
- 发送 `model=auto` 请求
- 确保第一个选中的模型会触发 rate_limit

**3. 观察日志**：

**修复前**（原 bug，日志永远不出现）：
```
rate_limit: all candidates failed ...
(没有 ENTERING 日志)
Rate limited by all providers ... ← 直接返回 429
```

**修复后**（预期行为）：
```
rate_limit: all candidates failed ...
rate_limit: ENTERING model fallback logic  ← 🎯 关键指标
rate_limit: model-level fallback triggered from=glm-5.3-flash to=deepseek-v4-flash
rate_limit: model-level fallback succeeded
(请求成功返回)
```

**4. 预期结果**：
- ✅ 请求成功，使用备选模型
- ✅ 不返回 429 错误
- ✅ 日志中看到完整的模型切换过程
- ✅ **关键**：出现 "ENTERING model fallback logic" 日志

## 修复范围

### ✅ 已修复
- **非流式** auto 请求的 rate_limit 场景
- Handler 层的模型切换逻辑
- 完整的诊断日志

### ❌ 未覆盖（已知限制）
1. **流式请求**：条件中有 `!isStream && !preStreamPrepared`
2. **多跳切换**：只尝试一次切换（`AutoFallbackModels[0]`）
3. **D5 旧逻辑**：L5460 的 `Exhausted` 场景仍被互斥条件阻塞

### 技术依赖
- 依赖 `AutoFallbackModels` 列表（由 auto-route 决策生成）
- 依赖 `modelChangeEnabled` 开关（默认 true）
- 依赖 `autoFallbackModelAllowed` 权限检查

## 相关文件

- `domains/streaming/handler.go:6007-6109` - 修复代码
- `docs/audit/2026-12-18-rate-limit-fix-bug-analysis.md` - 详细技术分析
- `docs/audit/2026-12-18-rate-limit-fix-summary.md` - 本文档
- `domains/streaming/auto_model_switch_rate_limit_test.go` - 测试骨架

## 下一步行动

### 🚨 高优先级（需要立即执行）

1. **部署到 211 真机环境**
   - 构建包含 commit d6cdc7222d 的版本
   - 部署到测试环境

2. **验证修复有效性**
   - 复现原问题场景
   - **观察是否出现 "ENTERING model fallback logic" 日志**
   - 确认请求成功且使用了备选模型

3. **收集验证数据**
   - 完整的请求日志
   - 模型切换的 trace
   - 性能影响分析

### 📋 后续任务（优先级中）

1. **实现测试用例**
   - 补充 `TestAutoModelSwitchOnRateLimit` 实现
   - 覆盖成功切换、失败降级等场景

2. **评估 D5 互斥条件**
   - 检查 L5460 的 `Exhausted` 场景是否需要修复
   - 分析是否有其他错误类型也被阻塞

3. **边界情况分析**
   - 流式请求的 rate_limit 处理
   - 多跳切换的支持可能性
   - 与 dispatcher 层换模梯子的交互

### 📝 长期优化（优先级低）

1. 统一模型切换逻辑到 dispatcher 层
2. 增强可观测性（metrics、tracing）
3. 支持更复杂的回退策略

## 风险评估

### 低风险
- 只影响 rate_limit 场景
- 只影响 auto 请求
- 只影响非流式请求
- 有完整的日志可追踪

### 需要关注
- 是否会与 dispatcher 层产生意外交互
- 是否会影响 D5 旧逻辑的行为
- 性能影响（额外的 Execute 调用）

## 教训与改进

1. **代码审查**：复制代码时必须理解上下文和设计意图
2. **测试驱动**：先写测试，能立即发现这类逻辑bug
3. **日志验证**：关键分支必须有日志，便于快速验证
4. **架构理解**：需要深入理解 dispatcher 和 handler 的职责分工
5. **文档完善**：复杂的互斥条件需要详细注释说明设计意图
