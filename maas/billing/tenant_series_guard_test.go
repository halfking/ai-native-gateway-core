package billing

// 2026-12-05 遗留项轮：billing 面租户序列基数守卫的钉测。
//
// ★ 背景：billing 面 5 个 tenant_id label 的 gauge 由 DB 配置行驱动，
//
//	租户面**没有结构性上界**；而全局门
//	metrics/label_cardinality_guard_test.go 只扫 metrics 包测试二进制，
//	射程不覆盖本包 ⇒ 运行时守卫（observeTenantSeries）是唯一一道闸。
//
// ★ 判据纪律（与 quota_metrics_test.go 同款）：每条断言都必须能在被测
//	对象坏掉时变红。哨兵值用于把「没写」与「写了 0」分开。

import (
	"strconv"
	"strings"
	"sync"
	"testing"

	promtest "github.com/prometheus/client_golang/prometheus/testutil"
)

// tsgSentinel 是预置到 gauge 上的哨兵值（非零 ⇒ 能与「写成 0」区分）。
const tsgSentinel = 4242.0

// withTenantSeriesCapForTest 在测试期间强制基数上限。
//
// ★ 必须走 **env 通道** 而不是直写 tenantSeriesCapVal：
//
//	tenantSeriesCapOnce.Do 的闭包会用 env/默认值**覆盖**缓存值
//	⇒ 直写缓存再换新 Once ⇒ Do 一跑又把值改回去（★ 本轮实测抓红 ★）。
//	⇒ 正确形态 = t.Setenv + 换新 Once ⇒ 下次 tenantSeriesCap() 走真 env 路径。
//
// ★ 还必须**清空全部守卫集合**：
//
//	守卫的租户集合是包级共享态，先跑的测试（quota_metrics_test 等）会把
//	自己的租户放行进去 ⇒ 本测试设 cap=2 时集合已非空 ⇒ 首断言错位
//	（★ 全包跑红、单跑绿＝串味，本轮实测 ★）。清空＝模拟新进程形态。
//	不清恢复：集合只记「谁被放行过」，其它测试从不直接断言它。
func withTenantSeriesCapForTest(t *testing.T, capN int) {
	t.Helper()
	oldVal, oldOnce := tenantSeriesCapVal, tenantSeriesCapOnce
	t.Cleanup(func() {
		tenantSeriesCapVal = oldVal
		tenantSeriesCapOnce = oldOnce
	})
	t.Setenv("LLM_GATEWAY_BILLING_METRICS_TENANT_SERIES_CAP", strconv.Itoa(capN))
	tenantSeriesCapOnce = new(sync.Once) // 换新 Once ⇒ 下次读取走 env
	for _, g := range []*tenantSeriesGuard{
		guardQuotaUsage, guardQuotaRemain, guardPackRemaining,
		guardWindowUsage, guardWindowRemain,
	} {
		g.mu.Lock()
		g.tenants = nil
		g.warned = false
		g.mu.Unlock()
	}
}

// TestTenantSeriesGuardRejectsNewTenantsAfterCap —— 上限内放行、超上限拒新。
//
// ★ 变异对拍：把 ObserveQuotaUsage 里的守卫调用删掉 ⇒ 本测试红
//
//	（第 3 个租户的哨兵会被覆盖成 0.25）。
func TestTenantSeriesGuardRejectsNewTenantsAfterCap(t *testing.T) {
	withTenantSeriesCapForTest(t, 2)

	// 用独立哨兵租户，避免与包内其它测试的 gauge 残留串味。
	const t1 = "tsg-cap-t1"
	const t2 = "tsg-cap-t2"
	const t3 = "tsg-cap-t3-never-allowed"

	// 两个租户 = 上限内 ⇒ 正常发布。
	ObserveQuotaUsage(t1, 10, 100)
	ObserveQuotaUsage(t2, 20, 100)
	if got := promtest.ToFloat64(quotaUsageRatio.WithLabelValues(t1)); got != 0.1 {
		t.Fatalf("quotaUsageRatio[%s] = %v，期望 0.1（上限内租户必须正常发布）", t1, got)
	}

	// 预置哨兵：第 3 个租户从未发布过 ⇒ gauge 上不该出现它的序列。
	// （WithLabelValues 会惰性创建序列，所以先创建再置哨兵，再触发拒写，
	// 断言哨兵原封不动 = 真的没写。）
	quotaUsageRatio.WithLabelValues(t3).Set(tsgSentinel)

	ObserveQuotaUsage(t3, 30, 100) // 第 3 个租户 = 超上限 ⇒ 必须拒写

	if got := promtest.ToFloat64(quotaUsageRatio.WithLabelValues(t3)); got != tsgSentinel {
		t.Fatalf("quotaUsageRatio[%s] = %v，期望哨兵 %v 原封不动（超上限租户不得发布）",
			t3, got, tsgSentinel)
	}

	// 既有租户不受影响：上限满后仍可继续更新读数（告警面不退化）。
	ObserveQuotaUsage(t1, 50, 100)
	if got := promtest.ToFloat64(quotaUsageRatio.WithLabelValues(t1)); got != 0.5 {
		t.Fatalf("quotaUsageRatio[%s] = %v，期望 0.5（上限满后既有租户照常更新）", t1, got)
	}
}

// TestTenantSeriesGuardWindowAndPack —— 窗口族与 pack 族同受守卫，且按指标独立计。
//
// ★ 独立计的实证：quota 族塞满 1 个租户后，window 族的第一个租户照常发布。
func TestTenantSeriesGuardWindowAndPack(t *testing.T) {
	withTenantSeriesCapForTest(t, 1)

	const t1 = "tsg-win-t1"
	const t2 = "tsg-win-t2-never-allowed"
	const tp = "tsg-pack-t1"

	// quota 族先占满（cap=1 ⇒ 只放行 t1）。
	ObserveQuotaUsage(t1, 10, 100)
	// window 族独立计 ⇒ t1 的窗口序列照常发布。
	ObserveWindowQuotaUsage(t1, string(WindowFiveHour), WindowPolicyBlock, 400, 1000)
	if got := promtest.ToFloat64(windowQuotaUsageRatio.WithLabelValues(
		t1, string(WindowFiveHour), WindowPolicyBlock)); got != 0.4 {
		t.Fatalf("windowQuotaUsageRatio[%s] = %v，期望 0.4（window 族按指标独立计，不受 quota 族挤占）",
			t1, got)
	}

	// window 族也占满后 ⇒ 新租户 t2 的窗口序列被拒（哨兵不动）。
	windowQuotaUsageRatio.WithLabelValues(
		t2, string(WindowFiveHour), WindowPolicyBlock).Set(tsgSentinel)
	ObserveWindowQuotaUsage(t2, string(WindowFiveHour), WindowPolicyBlock, 100, 1000)
	if got := promtest.ToFloat64(windowQuotaUsageRatio.WithLabelValues(
		t2, string(WindowFiveHour), WindowPolicyBlock)); got != tsgSentinel {
		t.Fatalf("windowQuotaUsageRatio[%s] = %v，期望哨兵 %v 原封不动（超上限租户不得发布）",
			t2, got, tsgSentinel)
	}

	// pack 族同样独立计 ⇒ tp 正常发布。
	ObservePackRemaining(tp, 777)
	if got := promtest.ToFloat64(packTotalRemaining.WithLabelValues(tp)); got != 777 {
		t.Fatalf("packTotalRemaining[%s] = %v，期望 777（pack 族按指标独立计）", tp, got)
	}
}

// TestTenantSeriesGuardUnlimitedWhenCapZero —— cap<=0 = 不限（向后兼容）。
//
// ★ 守卫只该在「配了上限」时收闸；没配时不改变既有行为。
func TestTenantSeriesGuardUnlimitedWhenCapZero(t *testing.T) {
	withTenantSeriesCapForTest(t, 0)

	// 远超任何小上限的租户数都放行 ⇒ 行为与守卫加入前一致。
	for i := 0; i < 8; i++ {
		tenant := "tsg-unlimited-" + strings.Repeat("x", i+1)
		ObservePackRemaining(tenant, int64(100+i))
		if got := promtest.ToFloat64(packTotalRemaining.WithLabelValues(tenant)); got != float64(100+i) {
			t.Fatalf("packTotalRemaining[%s] = %v，期望 %d（cap=0 不限时全部放行）",
				tenant, got, 100+i)
		}
	}
}

// TestTenantSeriesGuardDefaultCapFromEnv —— env 覆盖默认值生效。
//
// ★ env 值为非法时回落默认 512（fail-safe：宽上限优于拒绝服务）。
func TestTenantSeriesGuardDefaultCapFromEnv(t *testing.T) {
	// 非法值 ⇒ 回落默认 512。
	t.Setenv("LLM_GATEWAY_BILLING_METRICS_TENANT_SERIES_CAP", "not-a-number")
	tenantSeriesCapOnce = new(sync.Once) // 复位 ⇒ 本次读 env
	if got := tenantSeriesCap(); got != 512 {
		t.Fatalf("tenantSeriesCap() = %d，期望 512（非法 env 回落默认）", got)
	}

	// 合法值 ⇒ 生效。
	t.Setenv("LLM_GATEWAY_BILLING_METRICS_TENANT_SERIES_CAP", "7")
	tenantSeriesCapOnce = new(sync.Once)
	if got := tenantSeriesCap(); got != 7 {
		t.Fatalf("tenantSeriesCap() = %d，期望 7（合法 env 生效）", got)
	}

	// 负值 ⇒ 视为非法，回落默认（0 才是「不限」的合法表达）。
	t.Setenv("LLM_GATEWAY_BILLING_METRICS_TENANT_SERIES_CAP", "-3")
	tenantSeriesCapOnce = new(sync.Once)
	if got := tenantSeriesCap(); got != 512 {
		t.Fatalf("tenantSeriesCap() = %d，期望 512（负值非法回落默认）", got)
	}
}
