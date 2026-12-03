# Auto 模型路由完整性分析 - 补充修复需求

**分析日期**: 2026-12-04  
**阶段**: 现有修复 + 完整性检查  
**状态**: ⚠️ **需要补充**

---

## 📋 问题分析

用户反馈指出：

> 如果 auto 路由不到，应该根据任务对应的模型的规划列表逐个进行测试，如果再找不到可用的，就需要使用基础模型来处理。

这说明现有修复 (model_not_found 错误保留) 仅处理了**单个模型切换失败**的情况，还需要验证完整的**降级链**：

```
用户请求 auto 模型
  ↓
① auto 路由选择候选模型 (via autoroute.Decider)
  ↓
② 候选模型路由到节点 (via dispatch/planner)
  ↓
③ 节点失败 (model_not_found / 其他错误)
  ↓
④ 触发模型切换 (PlanModelChange - 现有修复 ✅)
  ↓
⑤ 尝试任务规划列表中的其他模型 ⚠️ **需验证**
  ↓
⑥ 所有任务规划模型都失败
  ↓
⑦ 使用基础模型降级 ⚠️ **需实现**
  ↓
⑧ 请求最终成功或明确失败
```

---

## 🔍 现有代码中的关键组件

### 1. Auto 路由决策 (domains/streaming/auto_route.go)

**现状**: ✅ 存在

```go
// maybeResolveAuto: 如果请求 model="auto"，调用 Decider 选择最佳模型
// 返回: (rewritten_body, decision, shouldFail)
//
// 失败处理:
//   - 如果 Decider 失败: 返回 shouldFail=true (502 错误)
//   - 没有 Decider: 使用 autoFallbackModel()
//
// autoFallbackModel 的默认值是 "deepseek-v4-flash"
```

**问题**: 
- ✅ Auto 路由失败时已有基础模型降级 (autoFallbackModel)
- ⚠️ 但这是在 **auto 路由本身失败**时的处理
- ⚠️ 未处理 **auto 路由成功后，选中的模型无可用节点**的情况

### 2. 模型切换决策 (domains/dispatch/planner.go)

**现状**: ⚠️ 部分存在

```go
// PlanModelChange: 在当前模型无可用节点时，选择下一个备选模型
// 返回: 第一个未尝试过的备选模型
//
// 现有逻辑:
//   - 遍历 alts []string (备选模型列表)
//   - 返回第一个未在 qr.TriedModels 中的模型
//
// 问题: alts 来自哪里？
```

### 3. 备选模型列表来源

**关键发现**: auto 路由的 Decider 返回 `failoverModels`

从 auto_route.go 第 668 行:
```go
if wire != nil {
    wire.failoverModels = append([]string(nil), decision.TierFailoverModels...)
}
```

**问题**: 这个 `failoverModels` 是否被正确地传递到 Dispatcher？

---

## ⚠️ 现存的缺陷

### 缺陷 1: Auto 路由的备选模型链

**流程**:
```
auto 路由的 Decider
  ↓
返回 ChosenModel 和 TierFailoverModels
  ↓
⚠️ 这些 failoverModels 被记录到 wire 结构
  ↓
⚠️ 但不清楚是否被传递到 Dispatcher 的 PlanModelChange
```

**验证需求**:
- [ ] 检查 `wire.failoverModels` 是否被传递到请求上下文
- [ ] 验证 Dispatcher 能否访问到这些备选模型
- [ ] 确认 PlanModelChange 使用的 `alts` 参数来源正确

### 缺陷 2: 节点路由与模型切换的配合

**现有代码**:
- PlanSwitchCred: 处理凭据 (节点) 切换
- PlanModelChange: 处理模型切换

**问题**:
```
节点失败
  ↓
① 先尝试同一模型的其他节点 (PlanSwitchCred)
  ↓
② 节点穷尽后才切换模型 (PlanModelChange)
  ↓
③ ⚠️ 但如果第一个模型根本不支持 (model_not_found)
  ↓
③a ✅ 新修复: model_not_found 被识别为可重试
  ↓
③b ✅ 触发 PlanModelChange
  ↓
③c ⚠️ 但这里使用的备选模型是什么来源？
```

### 缺陷 3: 基础模型作为最后防线

**现状**: 仅在 auto 路由失败时使用基础模型

**问题**: 当所有任务相关的模型都失败时，应该还有最后的基础模型降级

---

## ✅ 现有修复覆盖的部分

修复 (commit 0bd3ac2b91) 处理了：

```
当单个模型返回 model_not_found 时:
  ✅ Executor 层: 保留 model_not_found 类型
  ✅ Handler 层: 识别为可重试
  ✅ Dispatcher 层: 触发 PlanModelChange
```

---

## 📊 完整流程图 - 现状 vs 目标

### 现状 (修复后)

```
auto 请求
  ↓
auto 路由 → ChosenModel + failoverModels
  ↓
节点路由
  ├─ 节点1 失败 (model_not_found)
  │   ↓
  │   ✅ Handler 识别为可重试
  │   ↓
  │   ✅ PlanModelChange(alts=[?]) ⚠️ alts 来源不清
  │
  ├─ 节点2 (新模型) 失败
  │   ↓
  │   同上
  │
  ├─ 节点3 (新模型) 成功 ✅
  │
  └─ 所有模型失败
      ↓
      ⚠️ 是否使用基础模型?
```

### 目标 (完整修复后)

```
auto 请求
  ↓
auto 路由 → ChosenModel + failoverModels
  ↓
节点路由
  ├─ 任务模型候选 (auto 路由选择的) 失败
  │   ↓
  │   ✅ 切换到备选模型1
  │   ↓
  │   ├─ 成功 ✅
  │   │
  │   └─ 失败
  │↓
  │       ✅ 切换到备选模型2
  │↓
  │       ... (重复)
  │
  ├─ 任务模型全部失败
  │   ↓
  │   ✅ 切换到基础模型 (fallback_model)
  │   ↓
  │   ├─ 成功 ✅
  │   │
  │   └─ 失败
  │       ↓
  │       ⚠️ 返回错误
```

---

## 🔧 需要的补充修复

### 修复 1: 验证 failoverModels 传递链

**检查项**:
1. Auto 路由的 failoverModels 是否被存储到 QueuedRequest?
2. Dispatcher 的 PlanModelChange 是否能访问到这些 failoverModels?
3. failoverModels 的顺序是否按优先级排列?

**代码位置**:
- `domains/streaming/auto_route.go`: 确保 failoverModels 传递到请求上下文
- `domains/dispatch/dispatcher.go`: 验证 tryModelChangeOutcome 的传递
- `domains/dispatch/planner.go`: PlanModelChange 是否正确使用 failoverModels

### 修复 2: 实现基础模型降级

**需求**:
1. 当所有任务相关模型都失败时，使用 autoFallbackModel()
2. 确保基础模型也能被尝试和记录
3. 基础模型失败后才返回最终错误

**代码位置**:
- `domains/dispatch/planner.go`: PlanModelChange 中添加基础模型降级逻辑
- `domains/dispatch/dispatcher.go`: 确保基础模型也被正确处理

### 修复 3: 完整的测试覆盖

**测试场景**:
1. ✅ 单个模型失败 → 切换到备选 (已验证)
2. ⚠️ 所有备选模型失败 → 使用基础模型
3. ⚠️ 节点路由完全不可用 → 直接用基础模型
4. ⚠️ 基础模型本身失败 → 返回明确的 503

---

## 📝 建议的实现方案

### 方案 A: 完整的降级链（推荐）

```go
// 在 Dispatcher 或 Planner 中增强:

func tryModelChangeOutcome(qr *QueuedRequest, cause error) {
    // 现有逻辑: 从 alts 列表选择备选模型 ✅
    
    // 新增逻辑 1: 检查是否还有任务规划的备选模型
    if hasMoreAlternatives(qr) {
        // 切换到下一个任务规划的备选模型
        qr.TriedModels[currentModel] = true
 nextModel := getNextAlternative(qr)
        return planModelChange(nextModel)
    }
    
    // 新增逻辑 2: 所有任务规划模型都失败，使用基础模型
    if !hasTriedFallbackModel(qr) {
        fallbackModel := autoFallbackModel()
        qr.TriedModels[currentModel] = true
        return planModelChange(fallbackModel)
    }
    
    // 新增逻辑 3: 基础模型也失败，返回最终错误
    return planFailed()
}
```

### 方案 B: 简化方案（快速修复）

```go
// 在 auto 路由的选择中就包含基础模型:

decision.TierFailoverModels = []string{
    model1,
    model2,
    model3,
    autoFallbackModel(), // 添加基础模型作为最后一个备选
}
```

---

## 🎯 验证清单

### Auto 路由相关
- [ ] 验证 auto 路由返回的 ChosenModel 是否被正确选择
- [ ] 验证 TierFailoverModels 是否被正确构建
- [ ] 验证 TierFailoverModels 是否被传递到 Dispatcher

### 模型切换相关
- [ ] 验证 PlanModelChange 收到的 alts 参数是否正确
- [ ] 验证模型切换时是否按顺序尝试
- [ ] 验证是否正确记录已尝试的模型

### 节点路由相关
- [ ] 验证节点切换和模型切换的顺序是否正确
- [ ] 验证是否优先尝试同一模型的其他节点
- [ ] 验证节点穷尽后是否正确触发模型切换

### 基础模型降级相关
- [ ] 验证基础模型是否作为最后的降级选项
- [ ] 验证基础模型是否能正常路由
- [ ] 验证基础模型失败时的错误处理

---

## 📌 关键代码位置

| 文件 | 行数 | 功能 | 状态 |
|------|------|------|------|
| auto_route.go | 46-58 | autoFallbackModel() | ✅ 存在 |
| auto_route.go | 572-683 | maybeResolveAuto() | ✅ 存在 |
| auto_route.go | 668 | failoverModels 记录 | ⚠️ 需验证传递 |
| planner.go | 374-384 | PlanModelChange() | ✅ 存在 |
| planner.go | 207-217 | switchSiblingOnTerminal() | ✅ 存在 |
| dispatcher.go | ? | tryModelChangeOutcome() | ⚠️ 需查证 |

---

## 📢 结论

**现状**: 修复 (commit 0bd3ac2b91) 处理了 model_not_found 被正确识别的问题

**缺口**: 
1. ⚠️ 未明确验证 failoverModels 的完整传递链
2. ⚠️ 未明确实现所有模型都失败时的基础模型降级
3. ⚠️ 需要完整的混合场景测试 (节点路由 + 模型切换 + 基础模型)

**建议**: 
1. **立即**: 验证 failoverModels 传递链是否完整
2. **后续**: 补充基础模型降级逻辑
3. **测试**: 添加完整的场景覆盖测试

---

**签署**: Auto 模型路由完整性分析  
**日期**: 2026-12-04  
**优先级**: 高  
**预计工作量**: 2-4 小时  
