package executors

// executor_nodehealth_credit_wiring_test.go —— 2026-12-02（211 claude-sonnet-5-5
// 事故轮）：「上游说没钱、但**没给**重置时刻」的配额失败（credit 平面），
// **第一次**不得把凭据/绑定摘出路由。
//
// ── 为什么这条要单独钉接线（而不是只钉判据函数）────────────────────────
//
// 判据函数（creditClassFirstFailure）好测；「适配器在**真的**走到那一步时
// 有没有真的跳过摘除」只有**接线**测试能抓到——这正是本仓反复吃过的亏
// （2026-11-11「请求形态拒绝」：判据对、chat 面接了、另外两面没接）。
//
// ── 缺口本体（211 实测）──────────────────────────────────────────────────
//
// 同一副本、同一凭据(31)、同一上游(apiclaude.cc)、同一模型：
//
//	15:49:06Z  status=200   （成功）
//	15:49:29Z  status=403   {"error":{"message":"insufficient balance"}}
//
// ⇒ 这个 403 是**上游噪声**（23 秒前刚成功）。而修前：
//
//	① reducer 的 isPermanent(ErrorKindQuota) ⇒ **第一次**就发出凭据级 +
//	   绑定级效果 ⇒ 凭据被写 quota_state='permanently_exhausted' +
//	   availability_state='suspended'（**两者都没有 recover_at**）
//	   ⇒ 该凭据**跨副本**、**全模型**下线，直到人工/探针恢复；
//	② breaker 侧同时走「已对齐上游重置 ⇒ 立即 OPEN 30 分钟」
//	   （那个「上游重置」是网关自己合成的，上游没声明过）。
//
// ⇒ 两条一起把一次噪声 403 变成了一次跨副本、30 分钟的长时间中断。

import (
	"context"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/credential"
	"github.com/kaixuan/llm-gateway-go/domains/nodehealth"
)

// fakeNodeHealthState 记录「凭据被摘掉 / 绑定被摘掉」两类调用——
// 211 事故的放大器就在这两条写路径上。
type fakeNodeHealthState struct {
	enabled              bool
	credentialUnavail    int
	bindingUnavailable   int
	restoreOnSuccessCall int
}

func (f *fakeNodeHealthState) Enabled() bool { return f.enabled }

func (f *fakeNodeHealthState) RestoreOnSuccess(context.Context, int, string) (bool, error) {
	f.restoreOnSuccessCall++
	return false, nil
}

func (f *fakeNodeHealthState) WriteOnError(context.Context, int, string, credential.Failure) error {
	f.bindingUnavailable++
	return nil
}

func (f *fakeNodeHealthState) SetCredentialUnavailable(context.Context, int, credential.Failure) error {
	f.credentialUnavail++
	return nil
}

// creditDecision 构造一笔「上游说没钱、没给重置时刻」的配额失败决策，
// 并带上凭据级 + 绑定级 + 熔断记账三个效果（= reducer 对 isPermanent
// 配额族的真实效果集）。
func creditDecision(consecutive int) nodehealth.Decision {
	d := p04CircuitDecision(nodehealth.ErrorKindQuota, creditQuotaBody,
		nodehealth.EffectRecordCircuitFailure,
		nodehealth.EffectSetBindingUnavailable,
		nodehealth.EffectSetCredentialUnavailable,
	)
	d.ConsecutiveFailures = consecutive
	return d
}

// TestApplyNodeHealthCreditFirstFailureKeepsCredentialInRotation pins：
// credit 平面的**第一次**失败 ⇒ 凭据/绑定**留在路由里**，熔断**不开路**。
func TestApplyNodeHealthCreditFirstFailureKeepsCredentialInRotation(t *testing.T) {
	fake := &fakeNodeHealthState{enabled: true}
	exec := &Executor{Circuit: credential.NewManager(), NodeHealthState: fake}
	adapter := executorNodeHealthAdapter{executor: exec}

	if err := adapter.ApplyNodeHealthDecision(context.Background(), creditDecision(1)); err != nil {
		t.Fatalf("apply: %v", err)
	}

	if fake.credentialUnavail != 0 {
		t.Fatalf("credential unavailable 被写了 %d 次 —— 一次上游噪声 403 不得摘凭据"+
			"（quota_state='permanently_exhausted' 且**无 recover_at** ⇒ 跨副本、全模型下线）",
			fake.credentialUnavail)
	}
	if fake.bindingUnavailable != 0 {
		t.Fatalf("binding unavailable 被写了 %d 次 —— 第一次 credit 失败不得摘绑定", fake.bindingUnavailable)
	}
	brk := exec.Circuit.GetPerModel(9, 31, "")
	if brk != nil && brk.State() != credential.StateClosed {
		t.Fatalf("熔断状态 = %s, want closed —— 一次 credit 失败不得开路 30 分钟", brk.State())
	}
}

// TestApplyNodeHealthCreditSecondFailureSuspends pins 负控：
// 连续第 2 次 credit 失败 ⇒ 仍按既有语义摘凭据（真·余额耗尽照旧隔离）。
//
// ★ 这条保证本次修复**不是**把「余额耗尽照旧隔离」这个既有处置削弱了。
func TestApplyNodeHealthCreditSecondFailureSuspends(t *testing.T) {
	fake := &fakeNodeHealthState{enabled: true}
	exec := &Executor{Circuit: credential.NewManager(), NodeHealthState: fake}
	adapter := executorNodeHealthAdapter{executor: exec}

	if err := adapter.ApplyNodeHealthDecision(context.Background(), creditDecision(2)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if fake.credentialUnavail != 1 {
		t.Fatalf("credential unavailable 被写了 %d 次, want 1 —— 连续第 2 次仍须照旧隔离",
			fake.credentialUnavail)
	}
}

// TestApplyNodeHealthCreditSecondFailureOpensBreaker pins：
// 连续第 2 次 credit 失败 ⇒ 熔断按 credit 节奏（≈30 分钟）开路。
func TestApplyNodeHealthCreditSecondFailureOpensBreaker(t *testing.T) {
	fake := &fakeNodeHealthState{enabled: true}
	exec := &Executor{Circuit: credential.NewManager(), NodeHealthState: fake}
	adapter := executorNodeHealthAdapter{executor: exec}

	if err := adapter.ApplyNodeHealthDecision(context.Background(), creditDecision(1)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := adapter.ApplyNodeHealthDecision(context.Background(), creditDecision(2)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	brk := exec.Circuit.GetPerModel(9, 31, "")
	if brk == nil || brk.State() != credential.StateOpen {
		t.Fatalf("熔断未开路（brk=%v）—— 连续 2 次 credit 失败应当开路", brk != nil)
	}
	if lead := time.Until(brk.CoolingUntil()); lead < 29*time.Minute || lead > 31*time.Minute {
		t.Fatalf("cooling = %s, want ≈30m（credit 平铺重探测节奏）", lead)
	}
}

// TestApplyNodeHealthDeclaredResetStillSuspendsImmediately pins 负控：
// 上游**真的**声明了重置时刻时，第一次就照旧隔离（硬事实，不在本次修复范围）。
//
// ★ 这条同时钉住 breaker 侧：声明式重置仍然**立即**开路并对齐该时刻。
func TestApplyNodeHealthDeclaredResetStillSuspendsImmediately(t *testing.T) {
	fake := &fakeNodeHealthState{enabled: true}
	exec := &Executor{Circuit: credential.NewManager(), NodeHealthState: fake}
	adapter := executorNodeHealthAdapter{executor: exec}

	detail := `{"error":{"message":"usage limit exceeded, resets in 0h 19min"}}`
	d := p04CircuitDecision(nodehealth.ErrorKindQuota, detail,
		nodehealth.EffectRecordCircuitFailure,
		nodehealth.EffectSetBindingUnavailable,
		nodehealth.EffectSetCredentialUnavailable,
	)
	d.ConsecutiveFailures = 1
	if err := adapter.ApplyNodeHealthDecision(context.Background(), d); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if fake.credentialUnavail != 1 {
		t.Fatalf("credential unavailable 被写了 %d 次, want 1 —— 上游声明了重置时刻 ⇒ 照旧立即隔离",
			fake.credentialUnavail)
	}
	brk := exec.Circuit.GetPerModel(9, 31, "")
	if brk == nil || brk.State() != credential.StateOpen {
		t.Fatalf("熔断未开路 —— 上游声明了重置时刻 ⇒ 仍然立即开路")
	}
	if lead := time.Until(brk.CoolingUntil()); lead < 17*time.Minute || lead > 21*time.Minute {
		t.Fatalf("cooling = %s, want ≈19min（对齐上游声明的重置时刻）", lead)
	}
}
