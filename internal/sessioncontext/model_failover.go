package sessioncontext

import (
	"sync"
	"time"
)

// ModelFailoverState 记录会话级的模型故障转移状态
type ModelFailoverState struct {
	mu sync.RWMutex

	// OriginalModel 用户请求的原始模型
	OriginalModel string

	// CurrentModel 当前实际使用的模型（可能是备选模型）
	CurrentModel string

	// FailoverReason 故障转移的原因
	FailoverReason string

	// FailoverTime 故障转移发生的时间
	FailoverTime time.Time

	// LastCheckTime 上次检查原模型是否恢复的时间
	LastCheckTime time.Time

	// CheckCount 检查次数计数器
	CheckCount int

	// IsFailedOver 是否处于故障转移状态
	IsFailedOver bool
}

// NewModelFailoverState 创建新的故障转移状态
func NewModelFailoverState() *ModelFailoverState {
	return &ModelFailoverState{}
}

// RecordFailover 记录故障转移
func (s *ModelFailoverState) RecordFailover(originalModel, currentModel, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.OriginalModel = originalModel
	s.CurrentModel = currentModel
	s.FailoverReason = reason
	s.FailoverTime = time.Now()
	s.LastCheckTime = time.Now()
	s.CheckCount = 0
	s.IsFailedOver = true
}

// GetCurrentModel 获取当前应使用的模型
func (s *ModelFailoverState) GetCurrentModel() string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.IsFailedOver {
		return s.CurrentModel
	}
	return s.OriginalModel
}

// GetOriginalModel 获取用户请求的原始模型（并发安全）
//
// ★ 2026-12-08（12h 审计轮 P1-2）：★ 此前**没有**这个取值器 ⇒
//
//	domains/streaming/auto_model_failover.go 只能直接读导出字段
//	`failoverState.OriginalModel` ⇒ ★ **无锁读**一个由 mu 保护的字段
//	⇒ ★ 与 RecordFailover / RecordRecovery / UpdateCheckTime 的写并发
//	⇒ ★ **数据竞争**（★ `go test -race` 实测可复现 ★）。
//
// ★ 本仓的既有纪律是「**所有**状态读取都走带锁 getter」（★ GetCurrentModel /
//
//	IsInFailoverState / ShouldCheckRecovery / GetState 都是这一形态 ★）
//	⇒ ★ 本取值器把这条纪律补齐，而不是另开一条口径。
func (s *ModelFailoverState) GetOriginalModel() string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.OriginalModel
}

// GetCheckCount 获取恢复检查次数（并发安全）
//
// ★ 2026-12-08（12h 审计轮 P1-2）：★ 同上——此前**无锁读** CheckCount。
func (s *ModelFailoverState) GetCheckCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.CheckCount
}

// IsInFailoverState 返回是否处于故障转移状态（并发安全）
func (s *ModelFailoverState) IsInFailoverState() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.IsFailedOver
}

// ShouldCheckRecovery 判断是否需要检查原模型恢复
func (s *ModelFailoverState) ShouldCheckRecovery(intervalSec int) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if !s.IsFailedOver {
		return false
	}

	return time.Since(s.LastCheckTime) >= time.Duration(intervalSec)*time.Second
}

// UpdateCheckTime 更新检查时间
func (s *ModelFailoverState) UpdateCheckTime() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.LastCheckTime = time.Now()
	s.CheckCount++
}

// CheckAndUpdateRecoveryTime 原子地检查是否需要恢复检查并更新时间
// 返回是否应该进行检查
func (s *ModelFailoverState) CheckAndUpdateRecoveryTime(intervalSec int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.IsFailedOver {
		return false
	}

	if time.Since(s.LastCheckTime) < time.Duration(intervalSec)*time.Second {
		return false
	}

	s.LastCheckTime = time.Now()
	s.CheckCount++
	return true
}

// RecordRecovery 记录恢复到原模型
func (s *ModelFailoverState) RecordRecovery() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.CurrentModel = s.OriginalModel
	s.IsFailedOver = false
}

// GetState 获取当前状态（用于日志）
func (s *ModelFailoverState) GetState() map[string]interface{} {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return map[string]interface{}{
		"original_model":  s.OriginalModel,
		"current_model":   s.CurrentModel,
		"is_failed_over":  s.IsFailedOver,
		"failover_reason": s.FailoverReason,
		"failover_time":   s.FailoverTime,
		"last_check_time": s.LastCheckTime,
		"check_count":     s.CheckCount,
	}
}

// Reset 重置状态
func (s *ModelFailoverState) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.OriginalModel = ""
	s.CurrentModel = ""
	s.FailoverReason = ""
	s.FailoverTime = time.Time{}
	s.LastCheckTime = time.Time{}
	s.CheckCount = 0
	s.IsFailedOver = false
}
