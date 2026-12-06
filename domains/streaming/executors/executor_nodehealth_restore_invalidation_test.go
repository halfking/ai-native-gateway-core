package executors

// executor_nodehealth_restore_invalidation_test.go —— 2026-12-06（L381 轮 ·
// S12 修法③ · owner 显式授权）
//
// 钉住 S12 修法③ 的**执行器侧契约**：★ 候选缓存的失效只在
// ★ EffectRestoreBinding **真改了计划可见状态**时才发生 ★。
//
// 为什么这条是根因链的最后一环（L367 轮坐实）：
//
//	★ reducer 的成功分支此前**无条件**发 EffectInvalidateCandidateCache ★
//	★ ⇒ 每个成功请求都把 provider 侧候选代次 +1 ★
//	★ ⇒ 并发中的候选查询看到代次漂移 ⇒ 重试 ⇒ 代次再漂 ★
//	★ ⇒ 三次用尽 ⇒ 兜底条目已被失效动作删掉 ⇒ **500** ★
//
// 本文件断言的是**修好之后**的那一半：★ 真改了 ⇒ 仍然失效（否则被摘掉的桶
// ★ 不会重新入列）；★ 没改 ⇒ **不失效**（常规成功零翻代次）★。

import (
	"context"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/credential"
	"github.com/kaixuan/llm-gateway-go/domains/nodehealth"
)

// restoreChangedStateFake 是一个「回报真改了计划可见状态」的状态写入器替身。
type restoreChangedStateFake struct {
	enabled bool
	changed bool
	calls   int
}

func (f *restoreChangedStateFake) Enabled() bool { return f.enabled }

func (f *restoreChangedStateFake) RestoreOnSuccess(context.Context, int, string) (bool, error) {
	f.calls++
	return f.changed, nil
}

func (f *restoreChangedStateFake) WriteOnError(context.Context, int, string, credential.Failure) error {
	return nil
}

func (f *restoreChangedStateFake) SetCredentialUnavailable(context.Context, int, credential.Failure) error {
	return nil
}

// TestRestoreBindingInvalidatesCandidateCacheOnlyWhenStateChanged 断言：
// 还原动作真改了计划可见状态时才失效候选缓存。
func TestRestoreBindingInvalidatesCandidateCacheOnlyWhenStateChanged(t *testing.T) {
	for _, tc := range []struct {
		name          string
		changed       bool
		wantInvalidat int
	}{
		{name: "nothing changed -> no invalidation", changed: false, wantInvalidat: 0},
		{name: "plan visible state changed -> invalidate", changed: true, wantInvalidat: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &restoreChangedStateFake{enabled: true, changed: tc.changed}
			e := &Executor{NodeHealthState: state}
			var invalidated []int
			e.invalidateCandidateCache = func(credentialID int) {
				invalidated = append(invalidated, credentialID)
			}

			adapter := executorNodeHealthAdapter{executor: e}
			decision := nodehealth.Decision{
				Node:    nodehealth.NodeKey{CredentialID: 42, Model: "model-a"},
				Effects: []nodehealth.Effect{{Kind: nodehealth.EffectRestoreBinding}},
			}
			if err := adapter.ApplyNodeHealthDecision(context.Background(), decision); err != nil {
				t.Fatalf("ApplyNodeHealthDecision failed: %v", err)
			}
			if state.calls != 1 {
				t.Fatalf("RestoreOnSuccess calls = %d, want 1", state.calls)
			}
			if len(invalidated) != tc.wantInvalidat {
				t.Fatalf("candidate cache invalidations = %v, want %d", invalidated, tc.wantInvalidat)
			}
			if tc.wantInvalidat == 1 && invalidated[0] != 42 {
				t.Fatalf("invalidated credential = %d, want 42", invalidated[0])
			}
		})
	}
}

// TestRestoreBindingDoesNotInvalidateWhenStateWriterDisabled 断言：状态写入器
// 没启用（生产上 DB 没配）时**既不还原也不失效** —— 不凭空翻代次。
func TestRestoreBindingDoesNotInvalidateWhenStateWriterDisabled(t *testing.T) {
	state := &restoreChangedStateFake{enabled: false, changed: true}
	e := &Executor{NodeHealthState: state}
	invalidated := 0
	e.invalidateCandidateCache = func(int) { invalidated++ }

	adapter := executorNodeHealthAdapter{executor: e}
	decision := nodehealth.Decision{
		Node:    nodehealth.NodeKey{CredentialID: 42, Model: "model-a"},
		Effects: []nodehealth.Effect{{Kind: nodehealth.EffectRestoreBinding}},
	}
	if err := adapter.ApplyNodeHealthDecision(context.Background(), decision); err != nil {
		t.Fatalf("ApplyNodeHealthDecision failed: %v", err)
	}
	if state.calls != 0 {
		t.Fatalf("RestoreOnSuccess calls = %d, want 0", state.calls)
	}
	if invalidated != 0 {
		t.Fatalf("candidate cache invalidations = %d, want 0", invalidated)
	}
}

// TestInvalidateCandidateCacheEffectStillInvalidates 断言：**失败路径**的
// 失效效果**原样保留** —— 降级确实改了绑定/凭据状态，候选计划必须重算。
//
// ★ 2026-12-06（L385 轮 · 保留区降级边界轮）：★ 降级臂的失效现在走
// ★ **降级**语义的注入点（★ invalidateCandidateCacheDemoting ★）★ ⇒ ★
// ★ 兜底保留区把该凭据**列入排除集** ★ ⇒ ★ 末次兜底**不会** serve 一条
// ★ 含刚被降级凭据的旧计划 ★。
// ★ 而**还原**臂（★ EffectRestoreBinding ★）★ 走**普通**注入点 ★
// ★（★ 凭据变得可用 ⇒ ★ 不列排除 ★）★ —— ★ 方向相反的两件事 ★。
func TestInvalidateCandidateCacheEffectStillInvalidates(t *testing.T) {
	e := &Executor{}
	invalidated := 0
	demoted := 0
	e.invalidateCandidateCache = func(int) { invalidated++ }
	e.invalidateCandidateCacheDemoting = func(int) { demoted++ }

	adapter := executorNodeHealthAdapter{executor: e}
	decision := nodehealth.Decision{
		Node:    nodehealth.NodeKey{CredentialID: 42, Model: "model-a"},
		Effects: []nodehealth.Effect{{Kind: nodehealth.EffectInvalidateCandidateCache}},
	}
	if err := adapter.ApplyNodeHealthDecision(context.Background(), decision); err != nil {
		t.Fatalf("ApplyNodeHealthDecision failed: %v", err)
	}
	if demoted != 1 {
		t.Fatalf("demoting candidate cache invalidations = %d, want 1", demoted)
	}
	if invalidated != 0 {
		t.Fatalf("plain candidate cache invalidations = %d, want 0 (the degrade arm must use the demoting outlet)", invalidated)
	}
}

// TestRestoreBindingUsesPlainInvalidationOutlet 断言：**还原**臂走**普通**
// 失效出口（★ 不列排除 ★）★ —— ★ 方向相反的两件事 ★。
//
// ★ 为什么这条必须钉：★ 若还原也走降级出口 ★ ⇒ ★ 凭据刚恢复就被列入
// ★ 排除集 ★ ⇒ ★ 单候选计划的兜底**永远**失效 ⇒ ★ 500 回归 ★。
func TestRestoreBindingUsesPlainInvalidationOutlet(t *testing.T) {
	state := &restoreChangedStateFake{enabled: true, changed: true}
	e := &Executor{NodeHealthState: state}
	invalidated := 0
	demoted := 0
	e.invalidateCandidateCache = func(int) { invalidated++ }
	e.invalidateCandidateCacheDemoting = func(int) { demoted++ }

	adapter := executorNodeHealthAdapter{executor: e}
	decision := nodehealth.Decision{
		Node:    nodehealth.NodeKey{CredentialID: 42, Model: "model-a"},
		Effects: []nodehealth.Effect{{Kind: nodehealth.EffectRestoreBinding}},
	}
	if err := adapter.ApplyNodeHealthDecision(context.Background(), decision); err != nil {
		t.Fatalf("ApplyNodeHealthDecision failed: %v", err)
	}
	if invalidated != 1 {
		t.Fatalf("plain candidate cache invalidations = %d, want 1", invalidated)
	}
	if demoted != 0 {
		t.Fatalf("demoting candidate cache invalidations = %d, want 0 (a restored credential must not be excluded)", demoted)
	}
}
