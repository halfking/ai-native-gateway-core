package bg

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"
)

// ★★ 2026-12-21（审计轮 · L456）：恢复路径入队面凭据级预算的钉测 ★★
//
// ★ 背景（211 生产只读实测）★
//
//	两条恢复路径每 30s 一次、每 tick 最多交 50 对 ⇒ 对上千失败对的凭据
//	（99023：1184 对 cf≥4）⇒ 2000 次提交/小时 ⇒ ~96% 被入队面闸拒掉，
//	每次拒绝一次 node_probe_state UPDATE ⇒ 写放大。
//	⇒ 本层在**扇出源**把超出的对挡在提交与写库之前。
//
// ★ 本文件钉的行为 ★
//
//	① 预算本身：每凭据每窗口封顶、凭据隔离、窗口滑出后可再放行；
//	② 两条恢复路径都走预算 ⇒ 超出部分**不提交**；
//	③ 超出部分**不写库**（对留在表里 ⇒ 恢复语义不变）。

// TestRecoverySubmitBudgetCapsPerCredentialPerWindow 钉预算的三条基本性质。
func TestRecoverySubmitBudgetCapsPerCredentialPerWindow(t *testing.T) {
	b := newRecoverySubmitBudget()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }

	// ① 封顶：恰好 nodeProbeCredentialRateCap 次放行，第 N+1 次拒绝。
	for i := 0; i < nodeProbeCredentialRateCap; i++ {
		if !b.allow(11) {
			t.Fatalf("allow(11) #%d returned false, want true", i+1)
		}
	}
	if b.allow(11) {
		t.Fatalf("allow(11) #%d returned true, want false (cap=%d)",
			nodeProbeCredentialRateCap+1, nodeProbeCredentialRateCap)
	}
	if got := b.count(11); got != nodeProbeCredentialRateCap {
		t.Fatalf("count(11) = %d, want %d", got, nodeProbeCredentialRateCap)
	}

	// ② 凭据隔离：别的凭据不受影响。
	if !b.allow(22) {
		t.Fatalf("allow(22) returned false, want true (per-credential isolation)")
	}

	// ③ 窗口滑出后可再放行（滑动窗口语义）。
	now = now.Add(nodeProbeCredentialRateWindow + time.Second)
	if !b.allow(11) {
		t.Fatalf("allow(11) after window expiry returned false, want true")
	}
}

// TestRecoverySubmitBudgetNilIsFailOpen 钉 nil 预算 ⇒ 放行（fail-open）。
func TestRecoverySubmitBudgetNilIsFailOpen(t *testing.T) {
	var b *recoverySubmitBudget
	if !b.allow(11) {
		t.Fatalf("nil budget must allow (fail-open)")
	}
	if got := b.count(11); got != 0 {
		t.Fatalf("nil budget count = %d, want 0", got)
	}
}

// TestRecoverFreshDegradedBindingsRespectsCredentialSubmitBudget 钉
// recoverFreshDegradedBindings 走预算：超出部分不提交。
func TestRecoverFreshDegradedBindingsRespectsCredentialSubmitBudget(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	// 单凭据 30 对（> 闸值 20）⇒ 只有 20 对该提交。
	rows := pgxmock.NewRows([]string{"credential_id", "raw_model_name"})
	for i := 0; i < 30; i++ {
		rows.AddRow(11, fmt.Sprintf("model-%02d", i))
	}
	mock.ExpectQuery("FROM credential_model_bindings cmb").WillReturnRows(rows)

	r := &CredentialRecovery{db: mock, done: make(chan struct{})}
	var (
		mu        sync.Mutex
		submitted []string
	)
	r.SetProbeSubmitter(func(credID int, model string) {
		mu.Lock()
		defer mu.Unlock()
		submitted = append(submitted, fmt.Sprintf("%d|%s", credID, model))
	})

	if err := r.recoverFreshDegradedBindings(context.Background()); err != nil {
		t.Fatalf("recoverFreshDegradedBindings: %v", err)
	}
	r.waitProbeDispatch()

	mu.Lock()
	defer mu.Unlock()
	if len(submitted) != nodeProbeCredentialRateCap {
		t.Fatalf("submitted count = %d, want %d (budget cap)", len(submitted), nodeProbeCredentialRateCap)
	}
	for _, s := range submitted {
		if s[:3] != "11|" {
			t.Fatalf("unexpected credential in submission %q", s)
		}
	}
}

// TestReconcileStaleNodeProbeStatesRespectsCredentialSubmitBudget 钉
// reconcileStaleNodeProbeStates 走预算：超出部分不提交，且**别的凭据不受牵连**。
func TestReconcileStaleNodeProbeStatesRespectsCredentialSubmitBudget(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	// 凭据 11 交 30 对（超预算）；凭据 22 交 2 对（不超预算）⇒ 22 必须照常提交。
	rows := pgxmock.NewRows([]string{"credential_id", "raw_model_name"})
	for i := 0; i < 30; i++ {
		rows.AddRow(11, fmt.Sprintf("stale-%02d", i))
	}
	rows.AddRow(22, "minimax-m3")
	rows.AddRow(22, "glm-5.3")
	mock.ExpectQuery("FROM node_probe_state nps").WillReturnRows(rows)

	r := &CredentialRecovery{db: mock, done: make(chan struct{})}
	var (
		mu        sync.Mutex
		perCred   = map[int]int{}
		submitted []string
	)
	r.SetProbeSubmitter(func(credID int, model string) {
		mu.Lock()
		defer mu.Unlock()
		perCred[credID]++
		submitted = append(submitted, fmt.Sprintf("%d|%s", credID, model))
	})

	if err := r.reconcileStaleNodeProbeStates(context.Background()); err != nil {
		t.Fatalf("reconcileStaleNodeProbeStates: %v", err)
	}
	r.waitProbeDispatch()

	mu.Lock()
	defer mu.Unlock()
	if perCred[11] != nodeProbeCredentialRateCap {
		t.Fatalf("cred 11 submissions = %d, want %d (budget cap)", perCred[11], nodeProbeCredentialRateCap)
	}
	if perCred[22] != 2 {
		t.Fatalf("cred 22 submissions = %d, want 2 (per-credential isolation)", perCred[22])
	}
	if len(submitted) != nodeProbeCredentialRateCap+2 {
		t.Fatalf("total submissions = %d, want %d", len(submitted), nodeProbeCredentialRateCap+2)
	}
}

// TestRecoveryPathsShareOneBudget 钉两条恢复路径**共用一把预算**
// （口径不许裂：单凭据在两条路径上合计仍受同一个闸值约束）。
func TestRecoveryPathsShareOneBudget(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	freshRows := pgxmock.NewRows([]string{"credential_id", "raw_model_name"})
	for i := 0; i < 12; i++ {
		freshRows.AddRow(11, fmt.Sprintf("fresh-%02d", i))
	}
	mock.ExpectQuery("FROM credential_model_bindings cmb").WillReturnRows(freshRows)

	staleRows := pgxmock.NewRows([]string{"credential_id", "raw_model_name"})
	for i := 0; i < 12; i++ {
		staleRows.AddRow(11, fmt.Sprintf("stale-%02d", i))
	}
	mock.ExpectQuery("FROM node_probe_state nps").WillReturnRows(staleRows)

	r := &CredentialRecovery{db: mock, done: make(chan struct{})}
	var (
		mu      sync.Mutex
		perCred = map[int]int{}
	)
	r.SetProbeSubmitter(func(credID int, model string) {
		mu.Lock()
		defer mu.Unlock()
		perCred[credID]++
	})

	if err := r.recoverFreshDegradedBindings(context.Background()); err != nil {
		t.Fatalf("recoverFreshDegradedBindings: %v", err)
	}
	r.waitProbeDispatch()
	if err := r.reconcileStaleNodeProbeStates(context.Background()); err != nil {
		t.Fatalf("reconcileStaleNodeProbeStates: %v", err)
	}
	r.waitProbeDispatch()

	mu.Lock()
	defer mu.Unlock()
	if perCred[11] != nodeProbeCredentialRateCap {
		t.Fatalf("cred 11 submissions across both paths = %d, want %d (one shared budget)",
			perCred[11], nodeProbeCredentialRateCap)
	}
}

// TestRecoverySubmitBudgetUsesSharedGateConstants 钉**口径不许裂**：
// 本层直接复用入队面闸的常量（20 / 5min），不新造数值。
func TestRecoverySubmitBudgetUsesSharedGateConstants(t *testing.T) {
	if nodeProbeCredentialRateCap != probeExecutionRateCap {
		t.Fatalf("enqueue-side cap (%d) and execution-side cap (%d) diverged",
			nodeProbeCredentialRateCap, probeExecutionRateCap)
	}
	if nodeProbeCredentialRateWindow != probeExecutionRateWindow {
		t.Fatalf("enqueue-side window (%s) and execution-side window (%s) diverged",
			nodeProbeCredentialRateWindow, probeExecutionRateWindow)
	}
}
