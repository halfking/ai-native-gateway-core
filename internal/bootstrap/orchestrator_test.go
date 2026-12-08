package bootstrap

import (
	"context"
	"errors"
	"testing"
)

type mockStage struct {
	name        string
	initError   error
	initCalled  bool
	cleanCalled bool
	// cleanupOrder 记录 Cleanup 被调用的顺序（用于验证逆序回滚）。
	cleanupOrder *[]string
	// cleanupErr 让某个 Stage 的 Cleanup 失败（用于验证失败不阻断其余清理）。
	cleanupErr error
	// cleanupCtxErr 记录 Cleanup 收到的 ctx 是否已被取消。
	cleanupCtxErr error
}

func (s *mockStage) Name() string { return s.name }

func (s *mockStage) Initialize(ctx context.Context) error {
	s.initCalled = true
	return s.initError
}

func (s *mockStage) Cleanup(ctx context.Context) error {
	s.cleanCalled = true
	if s.cleanupOrder != nil {
		*s.cleanupOrder = append(*s.cleanupOrder, s.name)
	}
	if s.cleanupCtxErr != nil {
		s.cleanupCtxErr = ctx.Err()
	}
	return s.cleanupErr
}

func TestOrchestrator_Run_Success(t *testing.T) {
	stage1 := &mockStage{name: "stage1"}
	stage2 := &mockStage{name: "stage2"}
	stage3 := &mockStage{name: "stage3"}

	orchestrator := NewOrchestrator(stage1, stage2, stage3)
	err := orchestrator.Run(context.Background())

	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if !stage1.initCalled {
		t.Error("stage1 Initialize not called")
	}
	if !stage2.initCalled {
		t.Error("stage2 Initialize not called")
	}
	if !stage3.initCalled {
		t.Error("stage3 Initialize not called")
	}
}

func TestOrchestrator_Run_FailurePropagation(t *testing.T) {
	stage1 := &mockStage{name: "stage1"}
	stage2 := &mockStage{name: "stage2", initError: errors.New("stage2 failed")}
	stage3 := &mockStage{name: "stage3"}

	orchestrator := NewOrchestrator(stage1, stage2, stage3)
	err := orchestrator.Run(context.Background())

	if err == nil {
		t.Fatal("expected error, got nil")
	}

	if !stage1.initCalled {
		t.Error("stage1 Initialize not called")
	}
	if !stage2.initCalled {
		t.Error("stage2 Initialize not called")
	}
	if stage3.initCalled {
		t.Error("stage3 Initialize should not be called after stage2 failure")
	}

	// Orchestrator wraps error with stage name, so we check for substring
	expectedSubstring := "stage2 failed"
	if !contains(err.Error(), expectedSubstring) {
		t.Errorf("expected error to contain %q, got %q", expectedSubstring, err.Error())
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > len(substr) && contains(s[1:], substr) || s[:len(substr)] == substr)
}

func TestOrchestrator_Run_EmptyStages(t *testing.T) {
	orchestrator := NewOrchestrator()
	err := orchestrator.Run(context.Background())

	if err != nil {
		t.Fatalf("expected no error for empty stages, got: %v", err)
	}
}

// TestOrchestrator_Run_RollsBackInitializedStages 钉住「Stage 初始化失败 ⇒
// 已成功初始化的 Stage 必须被回滚清理」这条资源不变量。
//
// ★ 为什么必须有这道测试 ★：★ Stage 持有真实资源（DB 连接 / Redis 连接 /
//
//	HTTP server / signal handler）⇒ ★ 缺回滚 ⇒ 进程退出前端口被占、
//	连接数虚高 ★。
func TestOrchestrator_Run_RollsBackInitializedStages(t *testing.T) {
	var order []string
	stage1 := &mockStage{name: "stage1", cleanupOrder: &order}
	stage2 := &mockStage{name: "stage2", cleanupOrder: &order}
	stage3 := &mockStage{name: "stage3", initError: errors.New("stage3 failed"), cleanupOrder: &order}

	orchestrator := NewOrchestrator(stage1, stage2, stage3)
	err := orchestrator.Run(context.Background())
	if err == nil {
		t.Fatal("expected error from stage3, got nil")
	}

	if !stage1.cleanCalled {
		t.Error("stage1 Cleanup not called: initialized stage leaked resources")
	}
	if !stage2.cleanCalled {
		t.Error("stage2 Cleanup not called: initialized stage leaked resources")
	}
	if stage3.cleanCalled {
		t.Error("stage3 Cleanup should not be called: it never finished initializing")
	}

	// 逆序回滚：后初始化的先清理。
	if len(order) != 2 || order[0] != "stage2" || order[1] != "stage1" {
		t.Errorf("expected reverse-order cleanup [stage2 stage1], got %v", order)
	}
}

// TestOrchestrator_Run_RollbackContinuesAfterCleanupFailure 钉住「单个
// Cleanup 失败不阻断其余清理」⇒ 避免一个失败把泄漏面反而放大。
func TestOrchestrator_Run_RollbackContinuesAfterCleanupFailure(t *testing.T) {
	var order []string
	stage1 := &mockStage{name: "stage1", cleanupOrder: &order}
	stage2 := &mockStage{name: "stage2", cleanupErr: errors.New("cleanup boom"), cleanupOrder: &order}
	stage3 := &mockStage{name: "stage3", initError: errors.New("stage3 failed"), cleanupOrder: &order}

	orchestrator := NewOrchestrator(stage1, stage2, stage3)
	if err := orchestrator.Run(context.Background()); err == nil {
		t.Fatal("expected error from stage3, got nil")
	}

	if !stage1.cleanCalled {
		t.Error("stage1 Cleanup not called: a failing Cleanup must not block the rest")
	}
	if len(order) != 2 {
		t.Errorf("expected 2 cleanup attempts, got %v", order)
	}
}

// TestOrchestrator_Run_RollbackUsesFreshContext 钉住「回滚不得复用可能已
// 取消的 ctx」⇒ 已取消的 ctx 会让 srv.Shutdown 立刻返回、排不干在途请求。
func TestOrchestrator_Run_RollbackUsesFreshContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 模拟「失败原因就是 ctx 被取消」

	stage1 := &mockStage{name: "stage1", cleanupCtxErr: context.Canceled}
	stage2 := &mockStage{name: "stage2", initError: errors.New("stage2 failed")}

	orchestrator := NewOrchestrator(stage1, stage2)
	if err := orchestrator.Run(ctx); err == nil {
		t.Fatal("expected error from stage2, got nil")
	}

	if stage1.cleanupCtxErr != nil {
		t.Errorf("rollback must use a fresh context, but Cleanup saw ctx.Err()=%v", stage1.cleanupCtxErr)
	}
}
