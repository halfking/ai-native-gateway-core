# Auto Model Rate Limit 完整分析报告

**分析时间**: 2026-12-17  
**数据源**: 211 生产环境 24 小时日志  
**分析范围**: 代码缺陷导致的错误（非供应商问题）

---

## 一、发现的关键问题

### 问题 1: SQL 语法错误导致可用性过滤失败 ★★★ P0

**错误现象**:
```
ERROR: syntax error at or near "NOT" (SQLSTATE 42601)
```

**出现频率**: 每次 autoroute 尝试过滤可用模型时都会触发

**影响范围**: 
- `autoroute: live filter failed, falling back to snapshot`
- `autoroute: reselect pool live filter failed; using unfiltered names`

**根因分析**:

在 `autoroute/availability_filter_sql.go:134` 处，SQL 模板有占位符：
```sql
/*BROKEN_PAIR_GUARD*/
```

该占位符被 `brokenPairGuardSQL()` 函数替换为：
```sql
NOT EXISTS (
    SELECT 1 FROM ...
)
```

**但缺少前置的 `AND` 关键字！**

正确的 SQL 应该是：
```sql
AND NOT EXISTS (
    SELECT 1 FROM ...
)
```

**代码位置**:
- `autoroute/availability_filter_sql.go:134` - 占位符位置
- `autoroute/availability_filter_sql.go:148-156` - `brokenPairGuardSQL()` 函数

**影响**:
1. 决策面无法正确过滤可用模型
2. 系统 fail-open 降级到快照或未过滤列表
3. 可能选中实际不可用的模型
4. 增加 503 错误率

---

### 问题 2: Rate Limit 场景下 Auto Model 未切换 ★★★ P0

**错误现象**:
```json
{
  "msg": "executor failed",
  "model": "claude-haiku-4.5",
  "error": "all 1 candidates failed: [rate_limit] upstream 429"
}
```

紧接着：
```json
{
  "msg": "goal_retry_exhausted"
}
```

**根因分析**:

当模型遇到 rate limit (429) 时，auto 模式应该切换到其他可用模型，但实际上：
1. 重试逻辑耗尽后直接失败
2. 没有触发模型切换
3. 客户端收到 503 错误

**可能的代码路径问题**:
- Rate limit 错误的 `kind` 分类可能不正确
- Executor 层可能将 rate limit 错误归类为 `transient` 而非 `permanent`
- 重选逻辑可能没有被触发

**需要检查的代码**:
- `domains/streaming/handler.go` - executor 错误分类
- `autoroute/reselect.go` - 重选触发条件
- 错误传播链路中的 kind 转换

---

### 问题 3: 候选为空的诊断准确性问题 ★★ P1

**观察到的模式**:

24 小时内出现 18 次 `[candidate_diag] db_empty`：
- `cred_availability_state`: 16 次
- `binding_cooldown`: 2 次

**问题**:

诊断日志显示模型有 35-40 个 offers，但候选数为 0。诊断原因包括：
- "瞬时冷却"（应该可自愈）
- "凭据配额态"
- "供应商停用"

但这些诊断可能：
1. 没有准确反映根本原因
2. 客户端收到的错误令牌可能不准确
3. Retry-After 时间可能计算不正确

---

### 问题 4: Context Canceled 导致的级联失败 ★★ P1

**错误模式**:
```json
{
  "msg": "executor failed",
  "model": "glm-4.5-flash",
  "error": "context canceled"
}
```

随后：
```json
{
  "msg": "autoroute: LLM fallback failed",
  "error": "llm classify: context deadline exceeded"
}
```

**分析**:

Context 超时导致：
1. 当前模型执行被取消
2. Auto fallback 尝试 LLM 分类时也超时
3. 整个请求失败

**可能的原因**:
- 超时预算分配不合理
- 重试和切换消耗了太多时间
- LLM fallback 应该有单独的超时保护

---

## 二、错误统计

### 错误类型分布（24小时）:

| 错误类型 | 频率 | 是否代码问题 |
|---------|------|-------------|
| SQL syntax error | ~100+ | ✓ 是 |
| Rate limit 未切换 | ~10+ | ✓ 是 |
| Candidate empty | 18 | ✓ 部分 |
| Context canceled | ~5 | ✓ 是 |
| Node probe 429 | 多次 | ✗ 供应商 |

### 影响模型分布:

最常见的问题模型：
- `deepseek-v4-flash` - 候选为空
- `claude-haiku-4.5` - rate limit 未切换
- `kimi-k3` - 候选为空
- `glm-4.5-flash`, `glm-5.3-flash` - context canceled

---

## 三、改进方案

### 方案 1: 修复 SQL 语法错误（P0 - 立即修复）

**修改位置**: `autoroute/availability_filter_sql.go:148-156`

```go
func brokenPairGuardSQL() string {
	var b strings.Builder
	b.WriteString("AND NOT EXISTS (\n")  // ← 添加 AND
	b.WriteString("\t\t    SELECT 1 FROM " + probemode.GuardStateTable() + " mps\n")
	b.WriteString("\t\t    WHERE mps.credential_id = cmb.credential_id\n")
	b.WriteString("\t\t      AND mps.raw_model_name = pm.raw_model_name\n")
	b.WriteString("\t\t      AND mps.state = 'broken_confirmed'\n")
	b.WriteString("\t\t  )")
	return b.String()
}
```

**测试验证**:
1. 单元测试验证 SQL 语法正确
2. 集成测试验证过滤逻辑工作
3. 211 真机验证错误日志消失

**预期效果**:
- SQL 语法错误完全消除
- 可用性过滤正常工作
- 减少选中不可用模型的概率

---

### 方案 2: 修复 Rate Limit 场景的模型切换（P0）

**问题定位**:

需要检查 `domains/streaming/handler.go` 中的错误分类逻辑，确保：
1. Rate limit (429) 被正确识别为可切换的错误类型
2. Executor 层不会将其误判为 transient
3. 重选逻辑能够被正确触发

**修改方向**:

```go
// 伪代码示例
func classifyExecutorError(err error) ErrorKind {
    if isRateLimitError(err) {
        return ErrorKindRateLimitShouldSwitch  // 明确标记需要切换
    }
    // ...
}
```

**需要添加的逻辑**:
1. 在 executor 失败时检查是否是 rate limit
2. 如果是 rate limit 且是 auto 模式，触发模型重选
3. 确保重选逻辑有足够的超时预算

**测试验证**:
1. 模拟 rate limit 场景
2. 验证自动切换到其他可用模型
3. 确认客户端不会收到 503

---

### 方案 3: 优化候选为空的诊断（P1）

**改进方向**:

1. 更精确的诊断分类
2. 区分"瞬时不可用"和"永久不可用"
3. 为客户端提供更准确的 Retry-After

**具体改进**:
- 在诊断日志中包含更多上下文
- 记录每个闸的具体状态
- 提供可操作的建议

---

### 方案 4: 优化 Context 超时管理（P1）

**改进方向**:

1. 为重试和切换预留足够的超时预算
2. LLM fallback 应该有独立的超时
3. 避免 context canceled 导致的级联失败

**具体实现**:
```go
// 为 fallback 创建独立的 context
fallbackCtx, cancel := context.WithTimeout(context.Background(), fallbackTimeout)
defer cancel()
```

---

## 四、优先级和实施计划

### 立即修复（P0）:

1. **SQL 语法错误** - 预计 30 分钟
   - 修改 `brokenPairGuardSQL()` 添加 `AND`
   - 添加测试验证
   - 部署到 211

2. **Rate Limit 模型切换** - 预计 2-4 小时
   - 检查错误分类逻辑
   - 修复切换触发条件
   - 添加测试
   - 部署验证

### 后续改进（P1）:

3. **候选诊断优化** - 预计 4-6 小时
4. **Context 超时优化** - 预计 2-3 小时

---

## 五、风险评估

### SQL 语法错误修复的风险:
- **低风险** - 纯 bug 修复
- 无需 schema 变更
- 可以快速回滚

### Rate Limit 切换修复的风险:
- **中等风险** - 涉及执行流程变更
- 需要充分测试
- 可能影响其他错误类型的处理

---

## 六、验收标准

### SQL 语法错误:
- ✓ 日志中不再出现 "syntax error at or near NOT"
- ✓ 可用性过滤正常工作
- ✓ 单元测试和集成测试通过

### Rate Limit 切换:
- ✓ 遇到 429 时自动切换到其他模型
- ✓ 客户端请求成功率提升
- ✓ "goal_retry_exhausted" 后仍有模型可用时不会直接失败

### 总体目标:
- ✓ 24 小时内 503 错误率下降 > 50%
- ✓ Auto 模式可用性提升到 > 95%
- ✓ Rate limit 场景下的成功切换率 > 90%
