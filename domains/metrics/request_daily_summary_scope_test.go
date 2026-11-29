package metrics

import (
	"testing"
	"time"
)

// 日汇总表没有 org_id / user_id 列：带这两个过滤的 ≥24h 汇总若仍走日表，
// 条件会被静默忽略（页面选了 org，统计卡仍是全租户）。
func TestCanUseRequestDailySummary_RejectsOrgAndUserFilters(t *testing.T) {
	start := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	base := RequestStatsQuery{MetricsFilter: MetricsFilter{TenantID: "t", StartTime: start, EndTime: start.Add(72 * time.Hour)}, Group: "summary"}
	if !canUseRequestDailySummary(base) {
		t.Fatal("无额外过滤的 ≥24h 汇总应可走日表（基线，否则本测试失去对照意义）")
	}
	org, user := "org-1", "u-1"
	withOrg, withUser := base, base
	withOrg.OrgID, withUser.UserID = &org, &user
	if canUseRequestDailySummary(withOrg) {
		t.Error("带 org_id 过滤不得走日汇总表")
	}
	if canUseRequestDailySummary(withUser) {
		t.Error("带 user_id 过滤不得走日汇总表")
	}
}
