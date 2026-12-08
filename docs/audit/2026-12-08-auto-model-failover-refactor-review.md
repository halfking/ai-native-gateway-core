# Auto Model Failover - 重构建议

## 1. 函数复杂度优化

### 当前问题
- `EvaluateFailover` 函数 98 行，处理 3 个场景
- 违反单一职责原则
- 难以测试和维护

### 建议重构

```go
// EvaluateFailover 评估是否需要故障转移
func (c *AutoModelFailoverCoordinator) EvaluateFailover(
	ctx context.Context,
	requestedModel string,
	taskType autoroute.TaskType,
	failoverState *sessioncontext.ModelFailoverState,
	candidates []autoroute.ScoredCandidate,
) (*AutoModelFailoverDecision, error) {

	// 检查功能开关
	if !settings.IsAutoModelFailoverEnabled() {
		return &AutoModelFailoverDecision{
			ShouldFailover: false,
		}, nil
	}

	// 场景1：首次请求
	if !failoverState.IsInFailoverState() {
		return c.evaluateInitialFailover(ctx, requestedModel, taskType, failoverState, candidates)
	}

	// 场景2和3：已故障转移状态
	return c.evaluateFailoverState(ctx, requestedModel, taskType, failoverState, candidates)
}

// evaluateInitialFailover 处理场景1：首次请求检查
func (c *AutoModelFailoverCoordinator) evaluateInitialFailover(
	ctx context.Context,
	requestedModel string,
	taskType autoroute.TaskType,
	failoverState *sessioncontext.ModelFailoverState,
	candidates []autoroute.ScoredCandidate,
) (*AutoModelFailoverDecision, error) {
	decision := &AutoModelFailoverDecision{}
	
	if len(candidates) == 0 {
		alternative, err := c.findFirstAvailableAlternative(ctx, requestedModel, taskType)
		if err != nil {
			return nil, fmt.Errorf("find alternative failed: %w", err)
		}

		if alternative != "" {
			decision.ShouldFailover = true
			decision.TargetModel = alternative
			decision.Reason = fmt.Sprintf("requested model %s has no available nodes", requestedModel)
			failoverState.RecordFailover(requestedModel, alternative, decision.Reason)

			slog.InfoContext(ctx, "auto_model_failover_triggered",
				"requested_model", requestedModel,
				"target_model", alternative,
				"task_type", taskType,
				"reason", decision.Reason,
			)
		}
	}
	
	return decision, nil
}

// evaluateFailoverState 处理场景2和3：已故障转移状态
func (c *AutoModelFailoverCoordinator) evaluateFailoverState(
	ctx context.Context,
	requestedModel string,
	taskType autoroute.TaskType,
	failoverState *sessioncontext.ModelFailoverState,
	candidates []autoroute.ScoredCandidate,
) (*AutoModelFailoverDecision, error) {
	decision := &AutoModelFailoverDecision{}

	// 场景2：检查原模型恢复
	c.checkRecovery(ctx, taskType, failoverState, decision)

	// 场景3：当前备选模型也失败
	if len(candidates) == 0 && !decision.RecoveredToOriginal {
		return c.evaluateCascadeFailover(ctx, taskType, failoverState, decision)
	}

	return decision, nil
}

// checkRecovery 检查原模型是否恢复
func (c *AutoModelFailoverCoordinator) checkRecovery(
	ctx context.Context,
	taskType autoroute.TaskType,
	failoverState *sessioncontext.ModelFailoverState,
	decision *AutoModelFailoverDecision,
) {
	checkInterval := settings.GetFailoverCheckInterval()
	if !failoverState.CheckAndUpdateRecoveryTime(checkInterval) {
		return
	}

	decision.ShouldCheckRecovery = true
	originalModel := failoverState.OriginalModel
	recovered := c.checkModelRecovered(ctx, originalModel, taskType)

	if recovered {
		decision.RecoveredToOriginal = true
		decision.TargetModel = originalModel
		failoverState.RecordRecovery()

		slog.InfoContext(ctx, "auto_model_failover_recovered",
			"original_model", originalModel,
			"previous_model", failoverState.CurrentModel,
			"check_count", failoverState.CheckCount,
		)
	} else {
		slog.DebugContext(ctx, "auto_model_failover_check_recovery",
			"original_model", originalModel,
			"still_unavailable", true,
			"check_count", failoverState.CheckCount,
		)
	}
}

// evaluateCascadeFailover 处理级联故障转移
func (c *AutoModelFailoverCoordinator) evaluateCascadeFailover(
	ctx context.Context,
	taskType autoroute.TaskType,
	failoverState *sessioncontext.ModelFailoverState,
	decision *AutoModelFailoverDecision,
) (*AutoModelFailoverDecision, error) {
	currentModel := failoverState.CurrentModel
	alternative, err := c.findNextAlternative(ctx, failoverState.OriginalModel, currentModel, taskType)
	if err != nil {
		return nil, fmt.Errorf("find next alternative failed: %w", err)
	}

	if alternative != "" && alternative != currentModel {
		decision.ShouldFailover = true
		decision.TargetModel = alternative
		decision.Reason = fmt.Sprintf("current model %s also failed, switching to next alternative", currentModel)
		failoverState.RecordFailover(failoverState.OriginalModel, alternative, decision.Reason)

		slog.WarnContext(ctx, "auto_model_failover_cascade",
			"original_model", failoverState.OriginalModel,
			"failed_model", currentModel,
			"next_model", alternative,
		)
	}

	return decision, nil
}
```

### 优势
- 每个函数职责单一，易于理解
- 可独立测试每个场景
- 减少认知负担
- 更容易扩展新场景

## 2. 硬编码值优化

### 当前问题
- `tenantID` 硬编码为 "default"（line 176, 218）
- 多租户场景无法正确路由

### 建议修复

```go
type AutoModelFailoverCoordinator struct {
	index              *autoroute.Index
	alternativesFinder *ModelAlternativesFinder
	defaultTenantID    string // 新增配置字段
}

func NewAutoModelFailoverCoordinator(
	index *autoroute.Index,
	finder *ModelAlternativesFinder,
) *AutoModelFailoverCoordinator {
	return &AutoModelFailoverCoordinator{
		index:              index,
		alternativesFinder: finder,
		defaultTenantID:    "default", // 可配置的默认值
	}
}

// WithTenantID 设置租户 ID（可选）
func (c *AutoModelFailoverCoordinator) WithTenantID(tenantID string) *AutoModelFailoverCoordinator {
	c.defaultTenantID = tenantID
	return c
}
```

然后在使用时传入 `c.defaultTenantID` 而不是硬编码 "default"。

## 3. 性能优化

### 当前问题
- `checkModelRecovered` 获取 10 个候选，但只检查一个模型是否存在
- 浪费资源，可能返回不相关的模型

### 建议优化

```go
// checkModelRecovered 检查模型是否有可用节点（已恢复）
func (c *AutoModelFailoverCoordinator) checkModelRecovered(
	ctx context.Context,
	model string,
	taskType autoroute.TaskType,
) bool {

	if c.index == nil {
		return false
	}

	// 优化：直接查询特定模型的可用性
	// 而不是获取 Top 10 候选再过滤
	candidates := c.index.RecommendForModel(
		model,     // 指定模型
		taskType,
		1,         // 只需要 1 个候选即可判断可用性
	)

	return len(candidates) > 0
}
```

**注意**：这需要 autoroute.Index 提供 `RecommendForModel` 方法。如果不存在该方法，当前实现是合理的权衡。

## 4. 类型安全优化

### 当前问题
- `GetState()` 返回 `map[string]interface{}`
- 失去编译时类型检查

### 建议修复

```go
// ModelFailoverStateSnapshot 故障转移状态快照（类型安全）
type ModelFailoverStateSnapshot struct {
	OriginalModel  string    `json:"original_model"`
	CurrentModel   string    `json:"current_model"`
	IsFailedOver   bool      `json:"is_failed_over"`
	FailoverReason string    `json:"failover_reason"`
	FailoverTime   time.Time `json:"failover_time"`
	LastCheckTime  time.Time `json:"last_check_time"`
	CheckCount     int       `json:"check_count"`
}

// GetStateSnapshot 获取当前状态快照（类型安全版本）
func (s *ModelFailoverState) GetStateSnapshot() ModelFailoverStateSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return ModelFailoverStateSnapshot{
		OriginalModel:  s.OriginalModel,
		CurrentModel:   s.CurrentModel,
		IsFailedOver:   s.IsFailedOver,
		FailoverReason: s.FailoverReason,
		FailoverTime:   s.FailoverTime,
		LastCheckTime:  s.LastCheckTime,
		CheckCount:     s.CheckCount,
	}
}

// GetState 保持向后兼容（标记为已废弃）
// Deprecated: 使用 GetStateSnapshot() 替代以获得类型安全
func (s *ModelFailoverState) GetState() map[string]interface{} {
	snapshot := s.GetStateSnapshot()
	return map[string]interface{}{
		"original_model":  snapshot.OriginalModel,
		"current_model":   snapshot.CurrentModel,
		"is_failed_over":  snapshot.IsFailedOver,
		"failover_reason": snapshot.FailoverReason,
		"failover_time":   snapshot.FailoverTime,
		"last_check_time": snapshot.LastCheckTime,
		"check_count":     snapshot.CheckCount,
	}
}
```

## 总结

优先级排序：
1. **高** - 函数复杂度重构（提升可维护性）
2. **中** - 类型安全优化（防止运行时错误）
3. **中** - 硬编码值优化（支持多租户）
4. **低** - 性能优化（需要 API 支持，当前实现可接受）
