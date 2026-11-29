package reportrollup

// modelnames_expansion_test.go —— 模型名展开（expandModelFilter 的底层）的
// 回归门（12h 审计轮 2026-11-30）。
//
// ★ F1（残留缺口，本轮主题未闭合）：展开集合**不含该家族的 canonical 名**。
//   request_metrics.outbound_model = COALESCE(canonical_name, raw_model_name)
//   ⇒ canonical 名只存在于 outbound 列的行**只能**靠 outbound 臂命中；而旧
//   展开集合只含 model_offers 的 raw 名 + model_aliases 的别名 ⇒ 用户输
//   **raw 名**时该家族不在集合内 ⇒ outbound 臂形同虚设 ⇒ 那些行丢失。
//   真库实测（同一家族）：输 canonical 名命中 2 行、输 raw 名只命中 1 行。
//   修法：终态 SELECT 补第三支（models_canonical.canonical_name）。
//
// ★ F6（非确定性）：三条解析路径 UNION ALL 后 `LIMIT 1` **没有 ORDER BY**
//   ⇒ 一个 raw 名绑到多个 canonical 时选中哪一个取决于执行计划 ⇒ 导出与
//   分页（两个 HTTP 请求）可能各自选中不同家族 ⇒ 本轮要立的「两读面一致」
//   不变量可复发。修法：ORDER BY canonical_id。
//
// ★ 判据纪律：每条断言都必须能在被测对象坏掉时变红 —— 去掉第三支 / 去掉
//   ORDER BY ⇒ 本门立即红。

import (
	"strings"
	"testing"
)

// TestResolveModelCanonicalSQL_IncludesCanonicalName —— F1。
func TestResolveModelCanonicalSQL_IncludesCanonicalName(t *testing.T) {
	sql := resolveModelCanonicalSQL

	if !strings.Contains(sql, "SELECT mc.canonical_name") {
		t.Error("展开 SQL 的终态 SELECT 必须含第三支（取该家族的 canonical 名）——" +
			"否则用户输 raw 名时 outbound 臂命中不到 canonical-only 的行（F1）")
	}
	if !strings.Contains(sql, "WHERE mc.id IN (SELECT canonical_id FROM target)") {
		t.Error("canonical 分支必须按 target 的 canonical_id 取值（不能取到别的家族）")
	}
	// 第三支必须是 UNION 出去的（不是替换掉前两支）。
	if n := strings.Count(sql, "UNION"); n < 2 {
		t.Errorf("展开 SQL 的 UNION 分支数 = %d，期望 ≥2（raw 名 + 别名 + canonical 名）", n)
	}
}

// TestResolveModelCanonicalSQL_IsDeterministic —— F6。
func TestResolveModelCanonicalSQL_IsDeterministic(t *testing.T) {
	sql := resolveModelCanonicalSQL

	if !strings.Contains(sql, "ORDER BY canonical_id") {
		t.Error("展开 SQL 的 target 必须有 ORDER BY canonical_id —— " +
			"否则 LIMIT 1 选中哪个 canonical 取决于执行计划（F6）")
	}
	// ORDER BY 必须在 LIMIT 之前，否则排序无效。
	ord := strings.Index(sql, "ORDER BY canonical_id")
	lim := strings.Index(sql, "LIMIT 1")
	if ord < 0 || lim < 0 || ord > lim {
		t.Error("ORDER BY canonical_id 必须出现在 LIMIT 1 之前")
	}
}
