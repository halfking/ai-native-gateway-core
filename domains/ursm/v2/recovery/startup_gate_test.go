package recovery

import (
	"context"
	"sync"
	"testing"

	"github.com/redis/go-redis/v9"
)

// readyCloseRecorder counts writes that close the shared authoritative ready
// gate (SET ursm:v2:meta:ready 0). A rolling deploy must not emit one while an
// already-open gate has valid coverage.
type readyCloseRecorder struct {
	mu     sync.Mutex
	closes int
}

func (h *readyCloseRecorder) record(cmd redis.Cmder) {
	if cmd.Name() != "set" {
		return
	}
	args := cmd.Args()
	if len(args) < 3 {
		return
	}
	key, _ := args[1].(string)
	val, _ := args[2].(string)
	if key == "ursm:v2:meta:ready" && val == "0" {
		h.mu.Lock()
		h.closes++
		h.mu.Unlock()
	}
}

func (h *readyCloseRecorder) closeCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closes
}

func (h *readyCloseRecorder) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *readyCloseRecorder) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h.record(cmd)
		return next(ctx, cmd)
	}
}

func (h *readyCloseRecorder) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		for _, cmd := range cmds {
			h.record(cmd)
		}
		return next(ctx, cmds)
	}
}

func newCoverageTestManager(t *testing.T, valid bool, gateOpen bool) (*Manager, *readyCloseRecorder) {
	t.Helper()
	m := New(newMini(t), "ursm:v2:")
	ctx := context.Background()
	key := "ursm:v2:node:t:7:model"
	if err := m.rdb.SAdd(ctx, "ursm:v2:meta:coverage", key).Err(); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if valid {
		if err := m.rdb.HSet(ctx, key, "generation", "1", "available", "1").Err(); err != nil {
			t.Fatalf("node: %v", err)
		}
	}
	if gateOpen {
		if err := m.rdb.Set(ctx, "ursm:v2:meta:ready", "1", 0).Err(); err != nil {
			t.Fatalf("open gate: %v", err)
		}
	}
	hook := &readyCloseRecorder{}
	m.rdb.AddHook(hook)
	return m, hook
}

func TestWarmupFromCoverageKeepsOpenGateOnValidCoverage(t *testing.T) {
	m, hook := newCoverageTestManager(t, true, true)
	ctx := context.Background()
	count, err := m.WarmupFromCoverage(ctx)
	if err != nil || count != 1 {
		t.Fatalf("warmup count=%d err=%v", count, err)
	}
	if !m.Ready(ctx) {
		t.Fatal("gate must stay open after valid coverage warmup")
	}
	if got := hook.closeCount(); got != 0 {
		t.Fatalf("warmup must not close an already-open gate, observed %d close writes", got)
	}
}

func TestWarmupFromCoverageClosesStaleOpenGateOnInvalidCoverage(t *testing.T) {
	m, hook := newCoverageTestManager(t, false, true)
	ctx := context.Background()
	if _, err := m.WarmupFromCoverage(ctx); err == nil {
		t.Fatal("incomplete coverage must refuse authoritative warmup")
	}
	if m.Ready(ctx) {
		t.Fatal("stale open gate must be closed when coverage is incomplete")
	}
	if got := hook.closeCount(); got == 0 {
		t.Fatal("stale open gate must emit a fail-closed close write")
	}
}

func TestWarmupFromCoverageOpensClosedGate(t *testing.T) {
	m, _ := newCoverageTestManager(t, true, false)
	ctx := context.Background()
	count, err := m.WarmupFromCoverage(ctx)
	if err != nil || count != 1 {
		t.Fatalf("warmup count=%d err=%v", count, err)
	}
	if !m.Ready(ctx) {
		t.Fatal("closed gate must open after valid coverage warmup")
	}
}

func TestPrepareAuthoritativeStartupPreservesValidOpenGate(t *testing.T) {
	m, hook := newCoverageTestManager(t, true, true)
	ctx := context.Background()
	keptOpen, err := m.PrepareAuthoritativeStartup(ctx)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if !keptOpen {
		t.Fatal("valid open gate must be preserved")
	}
	if !m.Ready(ctx) {
		t.Fatal("gate must remain open")
	}
	if got := hook.closeCount(); got != 0 {
		t.Fatalf("prepare must not close a valid open gate, observed %d close writes", got)
	}
}

func TestPrepareAuthoritativeStartupClosesInvalidOpenGate(t *testing.T) {
	m, hook := newCoverageTestManager(t, false, true)
	ctx := context.Background()
	keptOpen, err := m.PrepareAuthoritativeStartup(ctx)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if keptOpen {
		t.Fatal("open gate with incomplete coverage must not be preserved")
	}
	if m.Ready(ctx) {
		t.Fatal("gate must be closed before bootstrap")
	}
	if got := hook.closeCount(); got != 1 {
		t.Fatalf("prepare close writes=%d, want 1", got)
	}
}

func TestPrepareAuthoritativeStartupClosesClosedGate(t *testing.T) {
	m, _ := newCoverageTestManager(t, true, false)
	ctx := context.Background()
	keptOpen, err := m.PrepareAuthoritativeStartup(ctx)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if keptOpen {
		t.Fatal("missing gate must not be reported as preserved")
	}
	if m.Ready(ctx) {
		t.Fatal("gate must stay closed")
	}
}

// TestAuthoritativeStartupFlowNoCloseWrite mirrors main.go: Prepare runs
// before bootstrap, then Warmup validates coverage after bootstrap. With a
// valid open gate the whole startup flow must not close the shared gate.
func TestAuthoritativeStartupFlowNoCloseWrite(t *testing.T) {
	m, hook := newCoverageTestManager(t, true, true)
	ctx := context.Background()
	keptOpen, err := m.PrepareAuthoritativeStartup(ctx)
	if err != nil || !keptOpen {
		t.Fatalf("prepare keptOpen=%v err=%v", keptOpen, err)
	}
	if _, err := m.WarmupFromCoverage(ctx); err != nil {
		t.Fatalf("warmup: %v", err)
	}
	if !m.Ready(ctx) {
		t.Fatal("gate must be open after startup flow")
	}
	if got := hook.closeCount(); got != 0 {
		t.Fatalf("startup flow must not close a valid open gate, observed %d close writes", got)
	}
}
