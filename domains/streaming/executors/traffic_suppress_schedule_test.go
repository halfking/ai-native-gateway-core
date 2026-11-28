package executors

// traffic_suppress_schedule_test.go — 2026-11-29（节点误停泊轮）常驻判据。
//
// 真库行为门（record_mnf_escalation_realdb_test.go）在没有 TEST_DATABASE_URL
// 时跳过 ⇒ 这里钉住两条业务侧抑制 upsert 的**结构契约**，保证任何环境都不会
// 悄悄退回「GREATEST(窗口, 原排程) 一刀切」：
//
//	GREATEST 只许出现在「失败行 + 未来排程」那一臂（ELSE）；
//	健康停泊行（last_direct_ok IS TRUE）与到期行必须落到抑制窗口本身；
//	运维暂停行（paused）整行不碰；
//	失败臂清零 consecutive_successes（与 bg 探针的失败臂同口径）。
//
// 负控（2026-11-29 实测）：把 trafficSuppressScheduleSQL 改回无条件 GREATEST
// ⇒ 本文件 TestTrafficSuppressScheduleSQLShape 与真库门的健康停泊子例精确红。
import (
	"strings"
	"testing"
)

func TestTrafficSuppressScheduleSQLShape(t *testing.T) {
	mustContain := []string{
		// 健康停泊臂：上一次直连证据是成功 ⇒ 按抑制窗口重新起算。
		"WHEN node_probe_state.last_direct_ok IS TRUE",
		// 到期臂：排程已过期 ⇒ 没有可保留的梯子。
		"OR node_probe_state.next_retry_at <= now()",
		// 梯子守卫只守失败行。
		"ELSE GREATEST(",
		// 运维暂停行整行跳过。
		"WHERE node_probe_state.paused = FALSE",
		// 失败打断成功连击（与 bg 探针失败臂同口径）。
		"consecutive_successes = 0",
	}
	for name, sql := range map[string]string{
		"recordModelNotFoundStateUpsertSQL":            recordModelNotFoundStateUpsertSQL(),
		"recordTransientDispatchFailureStateUpsertSQL": recordTransientDispatchFailureStateUpsertSQL(),
	} {
		for _, marker := range mustContain {
			if !strings.Contains(sql, marker) {
				t.Errorf("%s missing %q", name, marker)
			}
		}
		// next_retry_at 与 next_retry_seconds 各一处 ⇒ 每处都必须在 ELSE 臂里。
		// 修前形态是「next_retry_at = GREATEST(...)」无条件 ⇒ 两者相等且不带 ELSE。
		if got, want := strings.Count(sql, "GREATEST("), 2; got != want {
			t.Errorf("%s: GREATEST( 出现 %d 次, want %d", name, got, want)
		}
		if got, want := strings.Count(sql, "ELSE GREATEST("), 2; got != want {
			t.Errorf("%s: ELSE GREATEST( 出现 %d 次, want %d —— GREATEST 只许守失败梯子", name, got, want)
		}
		// next_retry_seconds 必须由同一个表达式推导（两列不得各算各的）。
		if !strings.Contains(sql, "next_retry_seconds = EXTRACT(EPOCH FROM (CASE") {
			t.Errorf("%s: next_retry_seconds 必须与 next_retry_at 同源", name)
		}
	}
}

// TestTrafficSuppressScheduleSQLFreshWindowArmIsFirst 把表达式本身钉一遍：
// 判据顺序（健康停泊 → 到期 → 梯子守卫）与 ELSE 兜底缺一不可。
func TestTrafficSuppressScheduleSQLFreshWindowArmIsFirst(t *testing.T) {
	expr := trafficSuppressScheduleSQL("now() + $3::interval")
	healthy := strings.Index(expr, "WHEN node_probe_state.last_direct_ok IS TRUE")
	due := strings.Index(expr, "OR node_probe_state.next_retry_at <= now()")
	fresh := strings.Index(expr, "THEN now() + $3::interval")
	guard := strings.Index(expr, "ELSE GREATEST(now() + $3::interval, node_probe_state.next_retry_at)")
	for name, idx := range map[string]int{"healthy-park arm": healthy, "due arm": due, "fresh window": fresh, "ladder guard": guard} {
		if idx < 0 {
			t.Fatalf("expression missing %s:\n%s", name, expr)
		}
	}
	if !(healthy < due && due < fresh && fresh < guard) {
		t.Fatalf("arm order must be healthy-park → due → fresh → ladder guard:\n%s", expr)
	}
	if !strings.HasPrefix(expr, "CASE\n") || !strings.HasSuffix(expr, "\nEND") {
		t.Fatalf("expression must be a closed CASE … END:\n%s", expr)
	}
}
