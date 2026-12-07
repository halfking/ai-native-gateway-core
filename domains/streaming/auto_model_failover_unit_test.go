package streaming

import (
	"context"
	"sync"
	"testing"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/internal/sessioncontext"
)

// TestModelFailoverState_IsInFailoverState_ConcurrencySafe 测试并发安全的 getter
func TestModelFailoverState_IsInFailoverState_ConcurrencySafe(t *testing.T) {
	state := sessioncontext.NewModelFailoverState()

	// 记录故障转移
	state.RecordFailover("gpt-4", "gpt-3.5-turbo", "original unavailable")

	// 并发读取状态
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// 这个调用应该是并发安全的
			if !state.IsInFailoverState() {
				t.Error("expected IsInFailoverState to return true")
			}
		}()
	}

	wg.Wait()
}

// TestModelFailoverState_IsInFailoverState_ReturnsFalseInitially 测试初始状态
func TestModelFailoverState_IsInFailoverState_ReturnsFalseInitially(t *testing.T) {
	state := sessioncontext.NewModelFailoverState()

	if state.IsInFailoverState() {
		t.Error("expected IsInFailoverState to return false for new state")
	}
}

// TestModelFailoverState_IsInFailoverState_ReturnsFalseAfterRecovery 测试恢复后状态
func TestModelFailoverState_IsInFailoverState_ReturnsFalseAfterRecovery(t *testing.T) {
	state := sessioncontext.NewModelFailoverState()

	// 记录故障转移
	state.RecordFailover("gpt-4", "gpt-3.5-turbo", "original unavailable")

	if !state.IsInFailoverState() {
		t.Fatal("expected IsInFailoverState to return true after failover")
	}

	// 记录恢复
	state.RecordRecovery()

	if state.IsInFailoverState() {
		t.Error("expected IsInFailoverState to return false after recovery")
	}
}

// TestAutoModelFailoverCoordinator_CheckModelRecovered_UsesCorrectField 测试字段访问
func TestAutoModelFailoverCoordinator_CheckModelRecovered_UsesCorrectField(t *testing.T) {
	// 创建一个 mock index
	index := autoroute.NewIndex()

	// 创建协调器
	coord := NewAutoModelFailoverCoordinator(index, nil)

	ctx := context.Background()

	// 调用 checkModelRecovered - 这应该不会 panic
	// 即使 index 是空的，也应该安全返回 false
	result := coord.checkModelRecovered(ctx, "gpt-4", autoroute.TaskChat)

	if result {
		t.Error("expected checkModelRecovered to return false for empty index")
	}
}

// TestAutoModelFailoverCoordinator_EvaluateFailover_UsesIsInFailoverState 测试使用并发安全的方法
func TestAutoModelFailoverCoordinator_EvaluateFailover_UsesIsInFailoverState(t *testing.T) {
	index := autoroute.NewIndex()
	coord := NewAutoModelFailoverCoordinator(index, nil)

	ctx := context.Background()
	state := sessioncontext.NewModelFailoverState()

	// 场景1：首次请求，无候选节点，但无可用备选
	decision, err := coord.EvaluateFailover(
		ctx,
		"nonexistent-model",
		autoroute.TaskChat,
		state,
		nil, // 空候选列表
	)

	// 应该返回错误，因为找不到备选模型
	if err == nil {
		t.Error("expected error when no alternatives available")
	}

	// decision 可能为 nil 或不为 nil（取决于实现），但不应该 panic
	_ = decision
}
