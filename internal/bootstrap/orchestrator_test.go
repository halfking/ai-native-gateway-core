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
}

func (s *mockStage) Name() string { return s.name }

func (s *mockStage) Initialize(ctx context.Context) error {
	s.initCalled = true
	return s.initError
}

func (s *mockStage) Cleanup(ctx context.Context) error {
	s.cleanCalled = true
	return nil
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
