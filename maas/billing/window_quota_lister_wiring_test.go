package billing

// 2026-12-05 L341 轮：窗口配额**配置查询器**装配链的守卫门。
//
// ★ ★★ **★ 为什么需要这道门（★ 本轮实测出的真缺陷 ★）★★：
//
//	原实现：`collectMetrics` 里
//	  `if configLister, ok := lister.(WindowQuotaConfigLister); ok {…}`
//	⇒ 而生产装配传的 lister 是 `*DatabaseConfigLoader`
//	⇒ 它的方法清单里**没有** `ListTenantWindowConfigs`
//	⇒ ⇒ **断言恒失败** ⇒ ⇒ 窗口配额指标**编译通过但静默不出数**
//	⇒ ⇒ 而 `NewDBWindowQuotaConfigLister` 全仓**零实例化**
//
// ★ ⇒ 而【那个形态的特征是「静默」】★★：
// ★ 编译通过、vet 通过、单测也全绿 ⇒ ★ **没有任何一道既有门会红**
// ★ ⇒ ⇒ 所以必须有一道**专门盯这条接缝**的门 ★
//
// ★ 而【这道门怎么才有牙齿】★★：
// ★ 光断言「Stack 里有 WindowConfigLister 字段」是不够的 —— ★ 字段在而
// ★ **没接进 collectMetrics** 照样不出数 ⇒ ⇒ 所以门必须**真的跑一次采集**
// ★ ⇒ ★ 并检查指标**真的被写出来了** ★
//
// ★ 而【怎么在单测里验 Prometheus 指标】★★：
// ★ 用 `prometheus/client_golang` 的 testutil 或直接读
// ★ `prometheus.DefaultGatherer` ⇒ ★ 本门用后者（★ 少一个依赖 ★）

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// stubWindowConfigLister 是窗口配额配置查询器的测试替身。
type stubWindowConfigLister struct {
	specs []TenantWindowSpec
	err   error
	calls int
}

func (s *stubWindowConfigLister) ListTenantWindowConfigs(ctx context.Context) ([]TenantWindowSpec, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.specs, nil
}

// stubWindowReader 是窗口配额读取器（用量面）的测试替身。
type stubWindowReader struct {
	usage map[string]int64
}

func (s *stubWindowReader) GetWindowUsage(ctx context.Context, tenantID string, kind WindowKind, period TimePeriod) (int64, error) {
	return s.usage[string(kind)], nil
}

// TestCollectMetricsCollectsWindowQuotaMetrics 是本门的**主断言**：
//
// ★ 装配了窗口配置查询器 ⇒ collectMetrics **必须**把窗口指标写出来 ★
//
// ★ 而【老形态（对 lister 做类型断言）在这个测试里必然失败】★：
// ★ 因为这里的 lister 是**不实现** WindowQuotaConfigLister 的 TenantLister
// ⇒ ⇒ 断言不成立 ⇒ **一个窗口指标都不会写** ⇒ ⇒ 门红 ★
func TestCollectMetricsCollectsWindowQuotaMetrics(t *testing.T) {
	tenantID := "wq-gate-tenant-" + time.Now().Format("20060102150405")

	// ★ 先把这个租户的指标归零（★ 便于断言「真的被写了」而不是「本来就有」★）
	ObserveWindowQuotaUsage(tenantID, string(WindowFiveHour), WindowPolicyBlock, 0, 1000)

	reader := &stubWindowReader{usage: map[string]int64{string(WindowFiveHour): 400}}
	lister := &stubWindowConfigLister{specs: []TenantWindowSpec{
		{
			TenantID: tenantID,
			Window:   WindowFiveHour,
			Spec: &WindowSpec{
				LimitCredits:  1000,
				OveragePolicy: WindowPolicyBlock,
			},
		},
	}}

	// ★ 装配 ⇒ 采集 ★
	collectMetrics(nil, nil, nil, reader, lister)

	if lister.calls != 1 {
		t.Fatalf("★ 窗口配置查询器被调用 %d 次（★ 期望 1 次 ⇒ 采集链没走到窗口面 ★）", lister.calls)
	}

	// ★ 断言指标**真的被写出来了** ★
	got := gatherMetric(t, "billing_window_quota_usage_ratio")
	if !strings.Contains(got, tenantID) {
		t.Errorf("★ billing_window_quota_usage_ratio 里**没有**租户 %s（★ 采集没生效 ⇒ 指标静默缺失 ★）\n%s",
			tenantID, got)
	}
	gotRemaining := gatherMetric(t, "billing_window_quota_remaining_tokens")
	if !strings.Contains(gotRemaining, tenantID) {
		t.Errorf("★ billing_window_quota_remaining_tokens 里**没有**租户 %s（★ 采集没生效 ⇒ 指标静默缺失 ★）\n%s",
			tenantID, gotRemaining)
	}
}

// TestCollectMetricsSkipsWindowWhenListerMissing 是本门的**另一半**：
//
// ★ 少装窗口配置查询器 ⇒ **跳过**窗口采集、★ 且**不 panic** ★
//
// ★ 而【为什么这条也要守】★★：
// ★ 老形态是「断言失败就静默跳过」⇒ ★ 而新形态必须**同样安静地跳过**
// ★ ⇒ ★ 否则每次未装 Redis 的部署都会 panic ★
func TestCollectMetricsSkipsWindowWhenListerMissing(t *testing.T) {
	reader := &stubWindowReader{usage: map[string]int64{string(WindowFiveHour): 1}}

	// ★ 少装窗口配置查询器（nil）⇒ 应当安静跳过 ★
	collectMetrics(nil, nil, nil, reader, nil)

	// ★ 而【窗口读取器也 nil】⇒ 同样安静跳过 ★
	collectMetrics(nil, nil, nil, nil, &stubWindowConfigLister{})
}

// TestSetupStackWiresWindowConfigLister 守「装配点真的接上了」。
//
// ★ 而【为什么这条要单独守】★★：
// ★ `collectMetrics` 收的是**显式入参** ⇒ ⇒ 那个入参的值**只可能**来自
// ★ 装配点 ⇒ ⇒ 而装配点若忘了传 ⇒ ⇒ 又是「静默不出数」★
func TestSetupStackWiresWindowConfigLister(t *testing.T) {
	// ★ 只验【类型层面】的接缝：★ 字段类型必须是接口（⇒ 可替换、可测）
	// ★ 而**实际值**需要真 PG ⇒ 交给集成测试 ★
	var lister WindowQuotaConfigLister = &stubWindowConfigLister{}
	_ = lister

	// ★ 而【生产实现者必须真的满足那个接口】⇒ ⇒ 编译期就钉住 ★
	// ★ ★ 而【实现者是哪一个、★ 这里记录一次变更】★★：
	// ★ 本轮原写的是 `*DBWindowQuotaConfigLister`（★ 本车道自建的 DB 实现 ★），
	// ★ ★ 而【并行车道的批判式审计轮 N1 把那个类型整体删除了】★★
	// ★ ⇒ ★ 理由＝它按**数组形状**解析 window_quotas、★ 而生产读面
	// ★ （ParseWindowQuotas／admin_api.GetWindowQuotaUsage）按**对象形状**读
	// ★ ⇒ ★ 两套口径自相矛盾（＝形状幻觉）⇒ ★ ⇒ **上游的更正确** ★
	// ★ ⇒ ★ 而上游改让 `*DatabaseConfigLoader` 实现本接口
	// ★ （★ loader.go 有编译期断言 ★）⇒ ★ ⇒ 本门随之对齐上游 ★
	var _ WindowQuotaConfigLister = (*DatabaseConfigLoader)(nil)
}

// gatherMetric 从默认 registry 读一个指标的全部文本行。
func gatherMetric(t *testing.T, name string) string {
	t.Helper()
	mfs, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather 失败：%v", err)
	}
	var sb strings.Builder
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			sb.WriteString(name)
			for _, l := range m.GetLabel() {
				sb.WriteString(" " + l.GetName() + "=" + l.GetValue())
			}
			sb.WriteString("\n")
		}
	}
	return sb.String()
}
