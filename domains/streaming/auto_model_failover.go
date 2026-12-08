package streaming

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/internal/sessioncontext"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// AutoModelFailoverDecision 自动模型故障转移决策结果
type AutoModelFailoverDecision struct {
	// ShouldFailover 是否应该进行故障转移
	ShouldFailover bool

	// TargetModel 目标模型（故障转移后使用的模型）
	TargetModel string

	// Reason 故障转移原因
	Reason string

	// ShouldCheckRecovery 是否应该检查原模型恢复
	ShouldCheckRecovery bool

	// RecoveredToOriginal 是否已恢复到原模型
	RecoveredToOriginal bool
}

// AutoModelFailoverCoordinator 自动模型故障转移协调器
type AutoModelFailoverCoordinator struct {
	index              *autoroute.Index
	alternativesFinder *ModelAlternativesFinder
}

// NewAutoModelFailoverCoordinator 创建故障转移协调器
func NewAutoModelFailoverCoordinator(
	index *autoroute.Index,
	finder *ModelAlternativesFinder,
) *AutoModelFailoverCoordinator {
	return &AutoModelFailoverCoordinator{
		index:              index,
		alternativesFinder: finder,
	}
}

// EvaluateFailover 评估是否需要故障转移
//
// 场景1：首次请求，指定模型无可用节点 → 触发故障转移
// 场景2：已故障转移，检查原模型是否恢复 → 可能恢复
// 场景3：已故障转移，当前备选模型也失败 → 尝试下一个备选
//
// 参数：
//   - ctx: 请求上下文
//   - requestedModel: 用户请求的模型名
//   - taskType: 任务类型（用于选择合适的备选模型）
//   - failoverState: 会话级故障转移状态
//   - candidates: 当前模型的候选节点列表（为空表示无可用节点）
//
// 返回：
//   - decision: 故障转移决策
//   - error: 错误信息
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

	decision := &AutoModelFailoverDecision{}

	// 场景1：首次请求，检查是否需要故障转移
	if !failoverState.IsInFailoverState() {
		if len(candidates) == 0 {
			// 请求的模型无可用节点，查找备选模型
			alternative, err := c.findFirstAvailableAlternative(ctx, requestedModel, taskType)
			if err != nil {
				return nil, fmt.Errorf("find alternative failed: %w", err)
			}

			if alternative != "" {
				decision.ShouldFailover = true
				decision.TargetModel = alternative
				decision.Reason = fmt.Sprintf("requested model %s has no available nodes", requestedModel)

				// 更新故障转移状态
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

	// 场景2：已故障转移，检查原模型是否恢复
	checkInterval := settings.GetFailoverCheckInterval()
	if failoverState.CheckAndUpdateRecoveryTime(checkInterval) {
		decision.ShouldCheckRecovery = true

		// 检查原模型是否有可用节点
		// ★ 2026-12-08（12h 审计轮 P1-2）：★ 改走**带锁 getter** ——
		//   此前直接读导出字段 `failoverState.OriginalModel` ⇒ 无锁读一个
		//   由 mu 保护的字段 ⇒ 与 RecordFailover/RecordRecovery 的写并发
		//   ⇒ 数据竞争。
		originalModel := failoverState.GetOriginalModel()
		recovered := c.checkModelRecovered(ctx, originalModel, taskType)

		if recovered {
			decision.RecoveredToOriginal = true
			decision.TargetModel = originalModel
			failoverState.RecordRecovery()

			slog.InfoContext(ctx, "auto_model_failover_recovered",
				"original_model", originalModel,
				"previous_model", failoverState.GetCurrentModel(),
				"check_count", failoverState.GetCheckCount(),
			)
		} else {
			slog.DebugContext(ctx, "auto_model_failover_check_recovery",
				"original_model", originalModel,
				"still_unavailable", true,
				"check_count", failoverState.GetCheckCount(),
			)
		}
	}

	// 场景3：当前备选模型也失败，尝试下一个备选
	if len(candidates) == 0 && !decision.RecoveredToOriginal {
		// ★ 2026-12-08（12h 审计轮 P1-2）：★ 同上，改走带锁 getter。
		//   ★ 本分支只在**已处于故障转移态**时可达（★ 场景1 在
		//   `!IsInFailoverState()` 分支里就 return 了 ★）⇒
		//   GetCurrentModel() 返回的就是 CurrentModel，**语义不变**。
		currentModel := failoverState.GetCurrentModel()
		alternative, err := c.findNextAlternative(ctx, failoverState.GetOriginalModel(), currentModel, taskType)
		if err != nil {
			return nil, fmt.Errorf("find next alternative failed: %w", err)
		}

		if alternative != "" && alternative != currentModel {
			decision.ShouldFailover = true
			decision.TargetModel = alternative
			decision.Reason = fmt.Sprintf("current model %s also failed, switching to next alternative", currentModel)

			// 更新故障转移状态到新的备选模型
			failoverState.RecordFailover(failoverState.GetOriginalModel(), alternative, decision.Reason)

			slog.WarnContext(ctx, "auto_model_failover_cascade",
				"original_model", failoverState.GetOriginalModel(),
				"failed_model", currentModel,
				"next_model", alternative,
			)
		}
	}

	return decision, nil
}

// findFirstAvailableAlternative 查找第一个可用的备选模型
func (c *AutoModelFailoverCoordinator) findFirstAvailableAlternative(
	ctx context.Context,
	requestedModel string,
	taskType autoroute.TaskType,
) (string, error) {

	// 获取备选模型列表
	// Find 方法内部已经按优先级排序，我们直接使用结果
	result := c.alternativesFinder.Find(
		ctx,
		requestedModel,   // 要排除的模型
		"default",        // tenantID - 使用默认租户
		string(taskType), // 任务类型
		"",               // requestModality - 不过滤模态
	)

	if len(result.Alternatives) == 0 {
		return "", fmt.Errorf("no alternatives available for model %s", requestedModel)
	}

	// 逐个检查备选模型是否有可用节点
	for _, alt := range result.Alternatives {
		if c.checkModelRecovered(ctx, alt.Model, taskType) {
			slog.InfoContext(ctx, "auto_model_failover_alternative_found",
				"requested_model", requestedModel,
				"alternative_model", alt.Model,
				"display_name", alt.DisplayName,
			)
			return alt.Model, nil
		}
	}

	// 如果所有备选都不可用，返回错误而不是强制使用不可用的模型
	slog.WarnContext(ctx, "auto_model_failover_no_available_alternative",
		"requested_model", requestedModel,
		"alternatives_checked", len(result.Alternatives),
	)

	return "", fmt.Errorf("no available alternatives for model %s (checked %d alternatives)",
		requestedModel, len(result.Alternatives))
}

// findNextAlternative 查找下一个备选模型（当前备选也失败时）
func (c *AutoModelFailoverCoordinator) findNextAlternative(
	ctx context.Context,
	originalModel string,
	currentFailedModel string,
	taskType autoroute.TaskType,
) (string, error) {

	result := c.alternativesFinder.Find(
		ctx,
		originalModel,
		"default", // tenantID
		string(taskType),
		"", // requestModality
	)

	if len(result.Alternatives) == 0 {
		return "", fmt.Errorf("no alternatives available")
	}

	// 检查所有备选模型（按顺序），跳过当前失败的模型
	for _, alt := range result.Alternatives {
		if alt.Model == currentFailedModel {
			continue
		}

		if c.checkModelRecovered(ctx, alt.Model, taskType) {
			slog.InfoContext(ctx, "auto_model_failover_next_alternative_found",
				"original_model", originalModel,
				"failed_model", currentFailedModel,
				"next_model", alt.Model,
			)
			return alt.Model, nil
		}
	}

	return "", fmt.Errorf("no more available alternatives (checked %d alternatives)", len(result.Alternatives))
}

// checkModelRecovered 检查模型是否有可用节点（已恢复）
func (c *AutoModelFailoverCoordinator) checkModelRecovered(
	ctx context.Context,
	model string,
	taskType autoroute.TaskType,
) bool {

	if c.index == nil {
		return false
	}

	// 使用 Recommend 检查是否有可用候选节点
	// 获取更多候选以确保能找到目标模型
	candidates := c.index.Recommend(
		taskType,
		autoroute.ClassificationSignals{}, // 空信号，仅检查可用性
		autoroute.ProfileSmart,            // 使用默认 smart profile
		10,                                // 获取10个候选以提高找到目标模型的概率
	)

	if len(candidates) == 0 {
		return false
	}

	// 检查返回的候选是否包含目标模型
	for _, cand := range candidates {
		if cand.Candidate.CanonicalName == model {
			return true
		}
	}

	return false
}
