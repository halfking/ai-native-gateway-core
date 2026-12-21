package admin

import (
	"regexp"
	"strings"
	"testing"
)

// TestRoutingBalanceQueueQueryPinsProviderColumns 钉住 2026-12-21 211 真机
// 500 的根因：providers 表**没有 name 列**（真实列是 display_name / code），
// 查询里出现 p.name 会让 GET /api/routing/balance-queue 整条不可用
// （211 日志：column p.name does not exist (SQLSTATE 42703)）。
// 与 domains/metrics/query.go 里记录过的同款陷阱一致。
func TestRoutingBalanceQueueQueryPinsProviderColumns(t *testing.T) {
	q := routingBalanceQueueQuery
	if !strings.Contains(q, "p.display_name") {
		t.Fatalf("routingBalanceQueueQuery 必须从 providers.display_name 取展示名")
	}
	if !strings.Contains(q, "p.code") {
		t.Fatalf("routingBalanceQueueQuery 应在 display_name 为空时回退 providers.code")
	}
	if regexp.MustCompile(`\bp\.name\b`).MatchString(q) {
		t.Fatalf("routingBalanceQueueQuery 不得引用不存在的 providers.name 列")
	}
}
