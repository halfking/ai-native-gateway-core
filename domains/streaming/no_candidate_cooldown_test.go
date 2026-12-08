package streaming

// no_candidate_cooldown_test.go —— 「瞬时冷却」的**客户端契约**判据测试
// （2026-12-09 事故轮：211 真机 Orca 大量请求失败）。
//
// ★ 事故形态（**实测**）：上游 503（err_kind=concurrent）⇒ 4 条本来健康的
// ★ 凭据绑定被写入 cmb.available=FALSE + unavailable_reason='auto_concurrent'
// ★ （5 分钟可自愈冷却）⇒ 候选集为空。
//
// ★ 改前客户端拿到的是：
// ★   HTTP 429
// ★   "No available provider for model 'claude-sonnet-5-5': every candidate for
// ★    it is blocked (upstream provider account quota or balance exhausted).
// ★    Retrying the same request will not help — switch to another model…"
// ★ ⇒ **事实错误**：不是配额耗尽，而是等 5 分钟就好。
//
// ★ 改后必须拿到：
// ★   HTTP 503（可重试语义，Anthropic type=overloaded_error）
// ★   Retry-After: <剩余冷却秒数>
// ★   cause=upstream_temporarily_unavailable（排在最前）
// ★   extras.retryable=true
// ★   文案说「会自行恢复，请稍后重试」——**不得**出现「重试没用」。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/i18n"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// cooldownBreakdown 是 211 真库**模拟冷却态**的实测归因（见
// provider/candidate_empty_diag_cooldown_test.go 的同款夹具说明）。
func cooldownBreakdown() provider.EmptyCandidateBreakdown {
	return provider.EmptyCandidateBreakdown{
		OffersTotal:                    13,
		BlockedByCredentialQuota:       6,
		BlockedByProviderDisabled:      5,
		BlockedByUnavailableReason:     2,
		BlockedByBindingUnavailable:    3,
		BlockedByTransientCooldownOnly: 4,
		TransientCooldownRecoverAtUnix: time.Now().Add(4 * time.Minute).Unix(),
	}
}

// TestDiagnoseNoCandidateCause_TransientCooldownIsRetryable —— 瞬时冷却的
// 客户端契约：可重试 + 可等 + 不说「重试没用」。
func TestDiagnoseNoCandidateCause_TransientCooldownIsRetryable(t *testing.T) {
	h := &ChatHandler{provider: &causeResolver{breakdown: cooldownBreakdown()}}

	zh := i18n.WithLocale(context.Background(), i18n.ZhCN)
	got := h.diagnoseNoCandidateCause(zh, "claude-sonnet-5-5", "default")
	if got.empty() {
		t.Fatal("归因为空：瞬时冷却必须给出客户端可见原因")
	}
	// ★ 令牌：可重试的原因排最前，结构性欠债作为次因保留。
	if !strings.HasPrefix(got.causeToken(), provider.ClientCauseUpstreamCooling+"+") {
		t.Errorf("cause token = %q，首项应为 %q", got.causeToken(), provider.ClientCauseUpstreamCooling)
	}
	// ★ 重试语义为 true（与「重试没用」的永久性失败相反）。
	if !got.retryable() {
		t.Error("瞬时冷却的 retryable 必须为 true（它会自己恢复）")
	}
	extras := got.extras()
	if extras["retryable"] != true {
		t.Errorf("extras.retryable = %v，want true", extras["retryable"])
	}
	// ★ 文案：说清「会自动恢复 / 稍后重试」，**不得**说「重试没用」。
	for _, want := range []string{"claude-sonnet-5-5", "冷却", "恢复"} {
		if !strings.Contains(got.Message, want) {
			t.Errorf("zh-CN 文案缺少 %q\n实际：%s", want, got.Message)
		}
	}
	for _, leak := range []string{"重试没用", "原样重试没有用"} {
		if strings.Contains(got.Message, leak) {
			t.Errorf("瞬时冷却文案不得出现 %q（它会自己恢复）：%s", leak, got.Message)
		}
	}
	// ★ 不得把本次中断说成配额耗尽（次因短语可以出现，但主因短语必须在前）。
	if strings.Contains(got.Message, "配额或余额耗尽") &&
		!strings.Contains(got.Message, "冷却") {
		t.Errorf("文案把结构性欠债当成了唯一原因：%s", got.Message)
	}
	// 英文面同一结论。
	en := h.diagnoseNoCandidateCause(context.Background(), "claude-sonnet-5-5", "default")
	if !strings.Contains(en.Message, "recovers on its own") {
		t.Errorf("en 文案缺少「会自行恢复」：%s", en.Message)
	}
	if strings.Contains(en.Message, "Retrying the same request will not help") {
		t.Errorf("en 文案不得说「重试没用」：%s", en.Message)
	}
	// ★ Retry-After 秒数来自恢复时刻。
	if got.RetryAfterSeconds <= 0 {
		t.Errorf("RetryAfterSeconds = %d，want > 0（恢复时刻已知 ⇒ 必须给出等待值）", got.RetryAfterSeconds)
	}
	if got.RetryAfterSeconds > 3600 {
		t.Errorf("RetryAfterSeconds = %d，want ≤ 3600", got.RetryAfterSeconds)
	}
}

// TestStatusCodeForNoCandidateCause_TransientCooldownIs503 —— 瞬时冷却必须
// 走 503（可重试），**不能**跟着配额落回 429。
func TestStatusCodeForNoCandidateCause_TransientCooldownIs503(t *testing.T) {
	causes := []string{provider.ClientCauseUpstreamCooling, provider.ClientCauseQuota}
	if got := statusCodeForNoCandidateCause(causes); got != http.StatusServiceUnavailable {
		t.Errorf("statusCode = %d，want %d（503 = 可重试的暂时不可用）", got, http.StatusServiceUnavailable)
	}
	// ★ 顺序颠倒也必须一样（显式先判瞬时冷却，不依赖排序）。
	reversed := []string{provider.ClientCauseQuota, provider.ClientCauseUpstreamCooling}
	if got := statusCodeForNoCandidateCause(reversed); got != http.StatusServiceUnavailable {
		t.Errorf("statusCode(顺序颠倒) = %d，want %d", got, http.StatusServiceUnavailable)
	}
	// 永久性失败维持原状态码（回归保护）。
	if got := statusCodeForNoCandidateCause([]string{provider.ClientCauseQuota}); got != http.StatusTooManyRequests {
		t.Errorf("配额态 statusCode = %d，want 429（回归）", got)
	}
	if got := statusCodeForNoCandidateCause([]string{provider.ClientCauseNotRegistered}); got != http.StatusNotFound {
		t.Errorf("未登记 statusCode = %d，want 404（回归）", got)
	}
}

// TestErrorCodeForNoCandidateCause_TransientCooldownIsOverloaded —— Anthropic
// 面必须落到 overloaded_error（= 请重试），**不能**落到 rate_limit_error
// （= 你的额度用完了）。
func TestErrorCodeForNoCandidateCause_TransientCooldownIsOverloaded(t *testing.T) {
	causes := []string{provider.ClientCauseUpstreamCooling, provider.ClientCauseQuota}
	code := errorCodeForNoCandidateCause(causes)
	if code != "no_candidate" {
		t.Errorf("errorCode = %q，want %q", code, "no_candidate")
	}
	if got := anthropicErrorType(ingressErrorType(http.StatusServiceUnavailable), code); got != "overloaded_error" {
		t.Errorf("Anthropic error type = %q，want %q（SDK 据此重试）", got, "overloaded_error")
	}
	// 配额态维持 rate_limit_error（回归保护）。
	if got := errorCodeForNoCandidateCause([]string{provider.ClientCauseQuota}); got != "rate_limit_error" {
		t.Errorf("配额态 errorCode = %q，want rate_limit_error（回归）", got)
	}
}

// TestSetNoCandidateRetryAfter —— Retry-After 头：已知恢复时刻才发，且值合法。
func TestSetNoCandidateRetryAfter(t *testing.T) {
	rec := httptest.NewRecorder()
	setNoCandidateRetryAfter(rec, noCandidateCause{RetryAfterSeconds: 240})
	if got := rec.Header().Get("Retry-After"); got != "240" {
		t.Errorf("Retry-After = %q，want 240", got)
	}
	// 未知恢复时刻 ⇒ 不发这个头（宁可不给，也不给错值）。
	rec2 := httptest.NewRecorder()
	setNoCandidateRetryAfter(rec2, noCandidateCause{})
	if got := rec2.Header().Get("Retry-After"); got != "" {
		t.Errorf("恢复时刻未知时不得发 Retry-After，实际 %q", got)
	}
}

// TestNoCandidateCauseRetryableIsFalseForPermanent —— 永久性失败仍是
// 不可重试（回归保护：2026-11-22 事故确立的契约）。
func TestNoCandidateCauseRetryableIsFalseForPermanent(t *testing.T) {
	d := noCandidateCause{Causes: []string{provider.ClientCauseQuota, provider.ClientCauseDisabled}}
	if d.retryable() {
		t.Error("永久性失败的 retryable 必须为 false（回归）")
	}
}

// TestWriteNoCandidateWithAlternatives_CooldownContract —— **端到端行为守卫**
// （走真实写出函数，不只是单元断言）。
//
// ★ 模拟 211 的真实形态：候选集为空 ⇒ 归因报「4 条本来健康的 offer 被瞬时冷却
// ★ 挡住」⇒ 客户端必须拿到：503 + Retry-After + cause 首项是可重试的那个 +
// ★ extras.retryable=true + 「会自行恢复」的文案。
// ★ 四条臂（两个协议族 × 有/无替代模型）都必须一致 —— 替代模型那条臂的
// ★ 状态码本来就恒为 503 ⇒ 差别只在 Retry-After 与旁键。
func TestWriteNoCandidateWithAlternatives_CooldownContract(t *testing.T) {
	h := &ChatHandler{provider: &causeResolver{breakdown: cooldownBreakdown()}}
	cause := h.diagnoseNoCandidateCause(context.Background(), "claude-sonnet-5-5", "default")
	if cause.empty() {
		t.Fatal("归因为空")
	}
	alts := ModelAlternativesResult{RequestedModel: "claude-sonnet-5-5",
		Alternatives: []ModelAlternative{{Model: "claude-opus-5-5"}}}
	for _, tc := range []struct {
		name string
		path string
		alts ModelAlternativesResult
	}{
		{"openai 无替代", "/v1/chat/completions", ModelAlternativesResult{}},
		{"openai 带替代", "/v1/chat/completions", alts},
		{"anthropic 无替代", "/v1/messages", ModelAlternativesResult{}},
		{"anthropic 带替代", "/v1/messages", alts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.path, nil)
			w := httptest.NewRecorder()
			writeNoCandidateWithAlternatives(context.Background(), w, r, "req-cool", "claude-sonnet-5-5", tc.alts, cause)

			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d，want 503（可重试语义；改前是 429 + 「重试没用」）", w.Code)
			}
			if got := w.Header().Get("Retry-After"); got == "" {
				t.Error("缺 Retry-After 头：客户端不知道该等多久")
			} else if n, err := strconv.Atoi(got); err != nil || n <= 0 {
				t.Errorf("Retry-After = %q，want 正整数秒", got)
			}
			errObj := decodeErrorObject(t, w)
			if c, _ := errObj["cause"].(string); !strings.HasPrefix(c, provider.ClientCauseUpstreamCooling) {
				t.Errorf("cause = %v，首项应为 %q", errObj["cause"], provider.ClientCauseUpstreamCooling)
			}
			if errObj["retryable"] != true {
				t.Errorf("retryable = %v，want true（它会自己恢复）", errObj["retryable"])
			}
			msg, _ := errObj["message"].(string)
			if strings.Contains(msg, "will not help") || strings.Contains(msg, "重试没用") {
				t.Errorf("文案不得说「重试没用」：%s", msg)
			}
			if !strings.Contains(msg, "recovers on its own") {
				t.Errorf("文案须说明会自行恢复：%s", msg)
			}
		})
	}
}
