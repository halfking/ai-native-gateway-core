package executors

// executor_circuit_open_candidates_test.go —— 2026-12-02（211 claude-sonnet-5-5
// 事故轮）：熔断打空这一笔的两组事实必须**如实**传给客户端面。
//
// ① 「被熔断拒掉的候选数」：客户端文案曾长期是 "All 0 candidate(s)"，
//
//	根因是文案取的是**上游出站次数**（熔断预检拒不出站 ⇒ 恒 0）。
//	真实被拒候选数只能从**调度尝试摘要**里数 ⇒ 本文件钉住这条链路。
//
// ② 「credit 平面第一次失败不摘凭据」：上游说没钱、但没给重置时刻的配额失败
//
//	**第一次**不得触发凭据级/绑定级下线（跨副本、全模型、且无 recover_at）。
//	判据函数 creditClassFirstFailure 是这条纪律的**唯一**实现点 ⇒ 这里钉它。

import (
	"errors"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/nodehealth"
	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// ---------------------------------------------------------------------------
// 1. 被拒候选数（从调度摘要数，不从出站次数数）
// ---------------------------------------------------------------------------

// TestDispatchErr_CircuitOpenCountsRejectedCandidates pins ①：
// 三条候选全被熔断拒 ⇒ 计数必须是 3（不是出站次数 0）。
func TestDispatchErr_CircuitOpenCountsRejectedCandidates(t *testing.T) {
	ex := &dispatch.ExhaustedError{
		Cause: errors.New("dispatch: circuit open"),
		Attempts: []dispatch.ExhaustionAttempt{
			{Model: "claude-sonnet-5-5", ProviderID: 587, CredentialID: 31, Reason: string(errorsx.KindCircuitOpen)},
			{Model: "claude-sonnet-5-5", ProviderID: 587, CredentialID: 99036, Reason: string(errorsx.KindCircuitOpen)},
			{Model: "claude-sonnet-5-5", ProviderID: 587, CredentialID: 59, Reason: string(errorsx.KindCircuitOpen)},
		},
	}
	ee := dispatchErrToExecuteError(ex)
	if ee == nil {
		t.Fatal("dispatchErrToExecuteError returned nil")
	}
	if ee.LastKind != errorsx.KindCircuitOpen {
		t.Fatalf("LastKind = %q, want %q", ee.LastKind, errorsx.KindCircuitOpen)
	}
	if ee.CircuitOpenCandidates != 3 {
		t.Fatalf("CircuitOpenCandidates = %d, want 3（真实被拒候选数）", ee.CircuitOpenCandidates)
	}
	if len(ee.Attempts) != 3 {
		t.Fatalf("len(Attempts) = %d, want 3 —— 尝试明细此前恒空", len(ee.Attempts))
	}
	if ee.Attempts[0].CredentialID != 31 || ee.Attempts[2].CredentialID != 59 {
		t.Fatalf("attempt credential ids = %v, want [31 99036 59]", ee.Attempts)
	}
	if ee.Attempts[0].Kind != errorsx.KindCircuitOpen {
		t.Fatalf("attempt kind = %q, want %q", ee.Attempts[0].Kind, errorsx.KindCircuitOpen)
	}
}

// TestDispatchErr_CircuitOpenNegativeControl_MixedSummaryIsNotCircuitOpen
// pins 负控：混合摘要（一条熔断 + 一条上游 500）**不是**熔断打空 ⇒
// 计数必须为 0（不得把上游失败也算成被熔断拒掉的候选）。
func TestDispatchErr_CircuitOpenNegativeControl_MixedSummaryIsNotCircuitOpen(t *testing.T) {
	ex := &dispatch.ExhaustedError{
		Cause: errors.New("dispatch: mixed"),
		Attempts: []dispatch.ExhaustionAttempt{
			{Model: "claude-sonnet-5-5", ProviderID: 587, CredentialID: 31, Reason: string(errorsx.KindCircuitOpen)},
			{Model: "claude-sonnet-5-5", ProviderID: 587, CredentialID: 59, Reason: string(errorsx.KindUpstreamDown)},
		},
	}
	ee := dispatchErrToExecuteError(ex)
	if ee.LastKind == errorsx.KindCircuitOpen {
		t.Fatal("a mixed summary must NOT be labeled circuit_open")
	}
	if ee.CircuitOpenCandidates != 0 {
		t.Fatalf("CircuitOpenCandidates = %d, want 0", ee.CircuitOpenCandidates)
	}
}

// ---------------------------------------------------------------------------
// 2. credit 平面第一次失败不摘凭据
// ---------------------------------------------------------------------------

// creditQuotaBody 是 211 现场抓到的上游正文（逐字）：只说没钱，没给重置时刻。
const creditQuotaBody = `{"error":{"message":"insufficient balance","type":"billing_error"}}`

// TestCreditClassFirstFailure pins ② 的判据表：
//
//	credit 正文 + 第一次连续失败 ⇒ true（不摘凭据）
//	credit 正文 + 第二次连续失败 ⇒ false（真·余额耗尽照旧隔离）
//	上游声明了重置时刻（periodic）⇒ false（那是硬事实，照旧立即隔离）
//	非配额族 ⇒ false
//	没有正文 ⇒ false
func TestCreditClassFirstFailure(t *testing.T) {
	periodicBody := `{"error":{"message":"quota exceeded, resets at ` +
		time.Now().Add(2*time.Hour).UTC().Format(time.RFC3339) + `"}}`

	cases := []struct {
		name   string
		kind   errorsx.ErrorKind
		detail string
		consec int
		want   bool
		why    string
	}{
		{
			name:   "credit_first_failure",
			kind:   errorsx.KindQuotaPermanent,
			detail: creditQuotaBody,
			consec: 1,
			want:   true,
			why:    "上游只说没钱、没给重置时刻 ⇒ 第一次不得摘凭据",
		},
		{
			name:   "credit_second_failure",
			kind:   errorsx.KindQuotaPermanent,
			detail: creditQuotaBody,
			consec: 2,
			want:   false,
			why:    "连续第 2 次 ⇒ 真·余额耗尽照旧隔离",
		},
		{
			name:   "declared_reset_is_authoritative",
			kind:   errorsx.KindQuotaPeriodic,
			detail: periodicBody,
			consec: 1,
			want:   false,
			why:    "上游声明了重置时刻 ⇒ 那是硬事实，不适用「第一次豁免」",
		},
		{
			name:   "non_quota_kind",
			kind:   errorsx.KindTransient,
			detail: creditQuotaBody,
			consec: 1,
			want:   false,
			why:    "非配额族不适用",
		},
		{
			name:   "no_detail",
			kind:   errorsx.KindQuotaPermanent,
			detail: "  ",
			consec: 1,
			want:   false,
			why:    "没有正文 ⇒ 无法判 credit 平面",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision := nodehealth.Decision{
				ErrorKind:           nodehealth.ErrorKindQuota,
				ErrorDetail:         tc.detail,
				ConsecutiveFailures: tc.consec,
			}
			got := creditClassFirstFailure(decision, tc.kind)
			if got != tc.want {
				t.Fatalf("creditClassFirstFailure = %v, want %v —— %s", got, tc.want, tc.why)
			}
		})
	}
}
