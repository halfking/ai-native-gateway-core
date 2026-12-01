package credential

// breaker_credit_rest_test.go —— 2026-12-02（211 claude-sonnet-5-5 事故轮）：
// 「上游说没钱、但**没给**重置时刻」的配额失败（credit 平面）**不得**被当成
// 「上游声明了额度窗重置时刻」来用。
//
// ── 缺口本体（211 实测，非推测）────────────────────────────────────────
//
// 同一副本、同一凭据(31)、同一上游(apiclaude.cc)、同一模型(claude-sonnet-5-5)：
//
//	15:49:06Z  upstream_http_attempt  status=200   （成功）
//	15:49:29Z  upstream_http_attempt  status=403   {"error":{"message":"insufficient balance"}}
//
// ⇒ 这个 403 **不是账户状态**，是上游噪声（23 秒前同一凭据刚成功）。
//
// 而修前的记账路径是：
//
//	errorsx.GradeQuotaRest(body)  ── money word 命中 ⇒ Class=QuotaRestCredit
//	                             ── ResetAt = now + CreditExhaustedCooling(30min)
//	                             ── **网关自己合成**的重置时刻（上游没给）
//	→ Breaker.RecordFailureWithReset(kind, ResetAt, true)
//	  → openAlignedToQuotaReset ⇒ **立即 OPEN 30 分钟**、**豁免 2 次确认阈值**
//	  → 日志写「aligned to upstream reset」（上游**从未**声明过任何重置时刻）
//
// 后果（211 实测）：该副本上 5 条凭据 × claude-sonnet-5-5 被硬封 30 分钟，
// 期间客户端拿到 503 provider_circuit_open（18 笔，00:04:52–00:18:53 +08）。
//
// ⇒ 本文件钉住三件事：
//	① credit 失败**第一次**不得开路（尊重失败确认阈值）；
//	② 连续第 2 次才开路，且按 credit 节奏（30 分钟平铺重探测）开；
//	③ 上游**真的**给了重置时刻（periodic）时，**立即开路并对齐**的既有行为
//	   一字不变（那是硬事实，不在本次修复范围内）。

import (
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// creditBody 是 211 现场抓到的上游正文（逐字）。
const creditBody = `{"error":{"message":"insufficient balance","type":"billing_error"}}`

// TestCreditRest_FirstFailureDoesNotOpen pins ①：一次 credit 失败**不开路**。
//
// ★ 这条是本轮修复的核心断言：修前第一次就 OPEN 30 分钟（豁免阈值）。
func TestCreditRest_FirstFailureDoesNotOpen(t *testing.T) {
	b := NewPerModel(587, 31, "claude-sonnet-5-5")
	b.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
	if got := b.State(); got != StateClosed {
		t.Fatalf("state = %s, want %s —— 一次上游噪声 403 不得硬封 (凭据,模型) 30 分钟",
			got, StateClosed)
	}
}

// TestCreditRest_SecondConsecutiveFailureOpensWithCreditCadence pins ②：
// 连续第 2 次才开路，且冷却是 credit 节奏（30 分钟平铺）。
func TestCreditRest_SecondConsecutiveFailureOpensWithCreditCadence(t *testing.T) {
	b := NewPerModel(587, 31, "claude-sonnet-5-5")
	b.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
	b.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
	if got := b.State(); got != StateOpen {
		t.Fatalf("state = %s, want %s —— 连续 2 次 credit 失败应当开路", got, StateOpen)
	}
	cooling := time.Until(b.CoolingUntil())
	// credit 节奏 = errorsx.CreditExhaustedCooling（30 分钟）。
	if cooling < 29*time.Minute || cooling > 31*time.Minute {
		t.Fatalf("cooling = %s, want ≈30m（credit 平铺重探测节奏）", cooling)
	}
}

// TestCreditRest_SuccessResetsTheStreak pins ③：一次成功把连续计数复位 ⇒
// 「成功 / 噪声 403 交替」的形态**永远开不了路**。
//
// ★ 这正是 211 事故的形态：那条凭据当时正被正常服务着（200 与 403 交替出现）。
func TestCreditRest_SuccessResetsTheStreak(t *testing.T) {
	b := NewPerModel(587, 31, "claude-sonnet-5-5")
	for i := 0; i < 5; i++ {
		b.RecordSuccess()
		b.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
		if got := b.State(); got != StateClosed {
			t.Fatalf("第 %d 轮：state = %s, want %s —— 成功与噪声 403 交替时不得开路",
				i+1, got, StateClosed)
		}
	}
}

// TestCreditRest_DoesNotQuarantine pins：credit 平面**不**走 RecoveryPermanent
// 隔离语义——「钱不够」要的是「等充值后重探测」，不是「永久摘掉」。
//
// ★ 修前：credit 类走 RecordFailureWithReset ⇒ 立即 OPEN；
//
//	若同样落进 KindQuota 的策略（RecoveryPermanent）⇒ 会是**永久隔离**。
func TestCreditRest_DoesNotQuarantine(t *testing.T) {
	b := NewPerModel(587, 31, "claude-sonnet-5-5")
	b.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
	b.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
	if got := b.State(); got == StateQuarantined {
		t.Fatal("credit 平面不得被永久隔离（那是 auth 类/真·终态的语义）")
	}
}

// TestCreditRest_NegativeControl_DeclaredResetStillOpensImmediately pins：
// 上游**真的**给了重置时刻时，「立即开路并对齐该时刻」的既有行为**一字不变**。
//
// ★ 这是本次修复的**负控**：本次只把「网关自己合成的重置时刻」从
//
//	「声明式重置」里摘出来，绝不碰真正的声明式重置。
func TestCreditRest_NegativeControl_DeclaredResetStillOpensImmediately(t *testing.T) {
	b := NewPerModel(587, 31, "claude-sonnet-5-5")
	resetAt := time.Now().Add(7 * time.Minute)
	b.RecordFailureWithReset(errorsx.KindQuotaPeriodic, resetAt, true)
	if got := b.State(); got != StateOpen {
		t.Fatalf("state = %s, want %s —— 上游声明了重置时刻 ⇒ 仍然立即开路", got, StateOpen)
	}
	cooling := time.Until(b.CoolingUntil())
	if cooling < 6*time.Minute || cooling > 8*time.Minute {
		t.Fatalf("cooling = %s, want ≈7m（对齐上游声明的重置时刻）", cooling)
	}
}

// TestCreditRest_NegativeControl_OrdinaryFailurePathUnchanged pins 零回归面：
// 非 credit 的普通失败族仍按**既有**策略开路（阈值 + 该族自己的冷却档），
// 不被 credit 路径劫持。
func TestCreditRest_NegativeControl_OrdinaryFailurePathUnchanged(t *testing.T) {
	b := NewPerModel(587, 31, "claude-sonnet-5-5")
	b.RecordFailure(KindUpstreamDown)
	if got := b.State(); got != StateClosed {
		t.Fatalf("state = %s, want %s —— 单次普通失败仍需确认", got, StateClosed)
	}
	b.RecordFailure(KindUpstreamDown)
	if got := b.State(); got != StateOpen {
		t.Fatalf("state = %s, want %s —— 连续 2 次普通失败应当开路", got, StateOpen)
	}
	cooling := time.Until(b.CoolingUntil())
	if cooling > 5*time.Minute {
		t.Fatalf("cooling = %s —— 普通失败族被 credit 节奏（30m）劫持了", cooling)
	}
}

// TestCreditRest_LastErrorKindIsReadable pins：熔断器记得「是什么错触发了我」
// —— 客户端可见归因（cause）的唯一权威来源。
func TestCreditRest_LastErrorKindIsReadable(t *testing.T) {
	b := NewPerModel(587, 31, "claude-sonnet-5-5")
	if got := b.LastErrorKind(); got != "" {
		t.Fatalf("LastErrorKind() = %q, want empty on a fresh breaker", got)
	}
	b.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
	if got := b.LastErrorKind(); got != errorsx.KindQuotaPermanent {
		t.Fatalf("LastErrorKind() = %q, want %q", got, errorsx.KindQuotaPermanent)
	}
}
