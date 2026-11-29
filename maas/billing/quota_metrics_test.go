package billing

import (
	"context"
	"testing"

	promtest "github.com/prometheus/client_golang/prometheus/testutil"
)

// ─────────────────────────────────────────────────────────────────────────────
// 12h 审计轮（2026-11-30）A-5 判据：配额使用率指标必须有**分母**。
//
// ★ 缺陷：RedisQuotaManager 只持有 Redis 计数器 ⇒ GetUsage 拿不到 total
//
//	（TotalQuota 恒 0）⇒ ObserveQuotaUsage 的 `if total > 0` 分支从不进入
//	⇒ `billing_quota_usage_ratio` **永不写入**；而旧实现里
//	`quotaRemainingTokens.Set(...)` 在 `if total > 0` **之外** ⇒ **恒写**
//	⇒ Prometheus 规则 `absent(billing_quota_usage_ratio)==1` 与
//	`billing_quota_remaining_tokens<=0` **永久常亮** ⇒ 常亮告警淹没真告警。
//
// ★ 修法：① CollectQuotaMetrics 接受 limits（各租户月度上限）⇒ 分母有真值；
//
//	② ObserveQuotaUsage 在拿不到分母时**不写任何一条**（写不出分母就不写，
//	让规则沉默而不是撒谎）。
//
// ★ 判据纪律：每条断言都必须能在被测对象坏掉时变红。
//
// ★ ★ 本轮自查发现并修正的**判据自身缺陷**（重要，先记在此处）：
//
//	上一版直接断言「total<=0 时 quotaRemainingTokens == 0」⇒ **恒绿无牙**：
//	旧实现（`Set` 在 `if` 之外恒写）写进去的值**也是 0** ⇒ 新旧行为读数
//	完全一样 ⇒ 这条判据根本区分不出「没写」与「写了 0」。
//	⇒ 本版改用**哨兵值**：先把指标预置成一个非零哨兵，再触发「无分母」路径，
//	断言它**原封不动**（= 真的没写）；旧实现会把它覆盖成 0 ⇒ 立刻变红。
// ─────────────────────────────────────────────────────────────────────────────

// quotaSentinel 是预置到 gauge 上的哨兵值（非零 ⇒ 能与「写成 0」区分）。
const quotaSentinel = 4242.0

// fakeQuotaManager 只回 used、不回 total（复现 RedisQuotaManager 的真实形态）。
type fakeQuotaManager struct {
	used int64
	err  error
}

func (f *fakeQuotaManager) GetUsage(_ context.Context, _ string, _ TimePeriod) (*QuotaUsage, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &QuotaUsage{UsedQuota: f.used}, nil
}

func (f *fakeQuotaManager) RecordUsage(_ context.Context, _ string, _ int64) error { return nil }
func (f *fakeQuotaManager) ResetQuota(_ context.Context, _ string, _ TimePeriod) error {
	return nil
}
func (f *fakeQuotaManager) GetRemainingQuota(_ context.Context, _ string, _ TimePeriod) (int64, error) {
	return 0, nil
}

// seedQuotaSentinels 把两条 gauge 的该租户读数预置成非零哨兵。
func seedQuotaSentinels(tenant string) {
	quotaUsageRatio.WithLabelValues(tenant).Set(quotaSentinel)
	quotaRemainingTokens.WithLabelValues(tenant).Set(quotaSentinel)
}

// TestObserveQuotaUsageSkipsWhenTotalUnknown —— 拿不到分母时**不写任何指标**。
//
// ★ 用哨兵而非「期望 0」：旧实现恒写 remaining（值恰好也是 0）⇒ 断言
//
//	「== 0」新旧同绿；断言「哨兵原封不动」才能把「没写」与「写了 0」分开。
func TestObserveQuotaUsageSkipsWhenTotalUnknown(t *testing.T) {
	const tenant = "a5-no-total-tenant"

	seedQuotaSentinels(tenant)

	// total=0 ⇒ 不写使用率、也不写 remaining（否则 `billing_quota_remaining_tokens<=0`
	// 规则永久常亮）。used 取 7：旧实现此时会写 remaining = max(0-7, 0) = 0 ⇒ 哨兵被覆盖。
	ObserveQuotaUsage(tenant, 7, 0)

	if got := promtest.ToFloat64(quotaUsageRatio.WithLabelValues(tenant)); got != quotaSentinel {
		t.Fatalf("quotaUsageRatio[%s] = %v，期望哨兵 %v 原封不动（total<=0 时不得写入）",
			tenant, got, quotaSentinel)
	}
	if got := promtest.ToFloat64(quotaRemainingTokens.WithLabelValues(tenant)); got != quotaSentinel {
		t.Fatalf("quotaRemainingTokens[%s] = %v，期望哨兵 %v 原封不动 —— "+
			"total<=0 时写入 remaining=0 会让 `billing_quota_remaining_tokens<=0` 永久常亮",
			tenant, got, quotaSentinel)
	}

	// total>0 ⇒ 两条都写，且使用率 = used/total（这半段证明「不写」不是「永不写」）。
	ObserveQuotaUsage(tenant, 50, 200)
	if got := promtest.ToFloat64(quotaUsageRatio.WithLabelValues(tenant)); got != 0.25 {
		t.Fatalf("quotaUsageRatio[%s] = %v，期望 0.25（50/200）", tenant, got)
	}
	if got := promtest.ToFloat64(quotaRemainingTokens.WithLabelValues(tenant)); got != 150 {
		t.Fatalf("quotaRemainingTokens[%s] = %v，期望 150（200-50）", tenant, got)
	}
}

// TestCollectQuotaMetricsUsesLimitFallback —— 分母优先用 limits 真值。
//
// ★ 复现真实故障形态：管理器只回 used（TotalQuota=0）⇒ 若不回落 limits，
//
//	使用率指标就永远写不出来 ⇒ 两条告警永久常亮。
func TestCollectQuotaMetricsUsesLimitFallback(t *testing.T) {
	const tenant = "a5-limit-fallback-tenant"

	seedQuotaSentinels(tenant)

	qm := &fakeQuotaManager{used: 30}
	// 管理器不知道上限 ⇒ TotalQuota=0 ⇒ 必须回落到 limits。
	CollectQuotaMetrics(context.Background(), qm, []string{tenant}, map[string]int64{tenant: 120})

	if got := promtest.ToFloat64(quotaUsageRatio.WithLabelValues(tenant)); got != 0.25 {
		t.Fatalf("quotaUsageRatio[%s] = %v，期望 0.25（30/120 ⇒ 分母来自 limits 回落）", tenant, got)
	}
	if got := promtest.ToFloat64(quotaRemainingTokens.WithLabelValues(tenant)); got != 90 {
		t.Fatalf("quotaRemainingTokens[%s] = %v，期望 90（120-30）", tenant, got)
	}
}

// TestCollectQuotaMetricsNoLimitNoSeries —— limits 也没有 ⇒ 不写（不撒谎）。
//
// ★ 同样用哨兵：旧实现在这里会写 remaining=0 ⇒ 哨兵被覆盖 ⇒ 变红。
func TestCollectQuotaMetricsNoLimitNoSeries(t *testing.T) {
	const tenant = "a5-no-limit-tenant"

	seedQuotaSentinels(tenant)

	qm := &fakeQuotaManager{used: 7}
	CollectQuotaMetrics(context.Background(), qm, []string{tenant}, nil)

	if got := promtest.ToFloat64(quotaRemainingTokens.WithLabelValues(tenant)); got != quotaSentinel {
		t.Fatalf("quotaRemainingTokens[%s] = %v，期望哨兵 %v 原封不动（无上限 ⇒ 不写 ⇒ "+
			"不得制造「已耗尽」假读数）", tenant, got, quotaSentinel)
	}
	if got := promtest.ToFloat64(quotaUsageRatio.WithLabelValues(tenant)); got != quotaSentinel {
		t.Fatalf("quotaUsageRatio[%s] = %v，期望哨兵 %v 原封不动（无上限 ⇒ 不写）",
			tenant, got, quotaSentinel)
	}
}
