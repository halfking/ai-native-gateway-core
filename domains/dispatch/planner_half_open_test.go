// domains/dispatch/planner_half_open_test.go —— G4 半开兜底调度器侧测试（2026-12-20）
//
// 验证半开候选失败时不重试，立即切换到其他候选。

package dispatch

import (
	"errors"
	"testing"

	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/stretchr/testify/assert"
)

func TestPlanAfterFailure_HalfOpenFailed_NoRetry(t *testing.T) {
	// 半开候选失败时，应立即返回 half_open_failed，不进行同凭据重试
	qr := &QueuedRequest{
		ID:           "req-half-open-1",
		TenantID:     "tenant-a",
		AttemptCount: 1,
	}

	// 设置半开候选
	halfOpenCred := CredentialRef{
		CredentialID: 42,
		ProviderID:   14,
		HalfOpen:     true,
	}
	qr.setSelectedCredential(halfOpenCred)

	out := ForwardOutcome{
		Err:       errors.New("upstream timeout"),
		ErrorKind: string(errorsx.KindTransient),
	}

	cfg := Config{
		MaxQueueDepth:  100,
		MaxQueueWaitMS: 5000,
	}

	decision := PlanAfterFailure(qr, out, cfg)

	assert.Equal(t, "half_open_failed", decision.Reason,
		"半开候选失败应返回 half_open_failed 原因")
	// 半开候选失败时 Action 为空，会 fall-through 到换凭据逻辑
	assert.Empty(t, decision.Action,
		"半开候选失败应立即切换，Action 为空表示 fall-through")
}

func TestPlanAfterFailure_HalfOpen_AfterCredFatal(t *testing.T) {
	// 半开检查应在 cred_fatal 检查之后，确保优先级正确
	qr := &QueuedRequest{
		ID:           "req-half-open-fatal",
		TenantID:     "tenant-a",
		AttemptCount: 1,
	}

	halfOpenCred := CredentialRef{
		CredentialID: 42,
		ProviderID:   14,
		HalfOpen:     true,
	}
	qr.setSelectedCredential(halfOpenCred)

	out := ForwardOutcome{
		Err:             errors.New("credential quota exhausted"),
		ErrorKind:       string(errorsx.KindQuotaPermanent),
		FatalCredential: true, // 凭据致命错误
	}

	cfg := Config{}

	decision := PlanAfterFailure(qr, out, cfg)

	// cred_fatal 应该优先于 half_open_failed
	assert.Equal(t, "cred_fatal", decision.Reason,
		"凭据致命错误应优先于半开检查")
}

func TestPlanAfterFailure_HalfOpen_BeforeAttemptCap(t *testing.T) {
	// 半开检查在尝试上限检查之前
	qr := &QueuedRequest{
		ID:           "req-half-open-cap",
		TenantID:     "tenant-a",
		AttemptCount: maxAttempts, // 达到上限
	}

	halfOpenCred := CredentialRef{
		CredentialID: 42,
		ProviderID:   14,
		HalfOpen:     true,
	}
	qr.setSelectedCredential(halfOpenCred)

	out := ForwardOutcome{
		Err:       errors.New("upstream timeout"),
		ErrorKind: string(errorsx.KindTransient),
	}

	cfg := Config{}

	decision := PlanAfterFailure(qr, out, cfg)

	// 半开检查在尝试上限检查之前，所以应该返回 half_open_failed
	assert.Equal(t, "half_open_failed", decision.Reason,
		"半开检查应在尝试上限检查之前")
}
