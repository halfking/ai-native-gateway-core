package autoroute

// availability_filter_sql_test.go —— 决策面 / 候选面**同闸**钉测
// （2026-11-17 auto 模式可用性轮 · 根修 6）。
//
// ★ 守的是什么：
//
// auto 决策选中的模型在候选面被**必然滤空** ⇒ 请求 503「原来的模型不可用」。
// 211 真机实证（2026-11-17 00:24）：qwen2.5-7b-instruct 的状态闸全部通过，
// 但 models_canonical.released_at = 2024-09-19，被候选面的 model lifecycle
// 闸（migration 966）丢弃 ⇒ 决策说能用、路由说不能用 ⇒ 判据分歧。
//
// ⇒ 决策面必须补齐候选面已有的三道闸。少一道，同类事故就会以另一种模型名
// 再现（这正是「同型事故会复发」的通用式）。

import (
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/probemode"
)

// TestAvailabilityFilterSQL_HasCandidateSideGates pins that the decision-side
// availability SQL carries every gate the candidate-side SQL carries.
func TestAvailabilityFilterSQL_HasCandidateSideGates(t *testing.T) {
	sql := availabilityFilterSQL()

	checks := []struct {
		name   string
		needle string
	}{
		{"models_canonical disabled gate", "COALESCE(mc.status, 'active') != 'disabled'"},
		{"model lifecycle gate", "mc.released_at IS NULL"},
		{"lifecycle age comparison", "age(now(), mc.released_at)"},
		{"stale threshold setting key", "model_lifecycle.stale_threshold"},
		{"manual priority exemption", "COALESCE(cmb.manual_priority, 0) > 0"},
		{"broken confirmed probe guard", "mps.state = 'broken_confirmed'"},
		{"probe pair key", "mps.raw_model_name = pm.raw_model_name"},
	}
	for _, c := range checks {
		if !strings.Contains(sql, c.needle) {
			t.Errorf("decision-side availability SQL is missing the %s gate (%q)", c.name, c.needle)
		}
	}
}

// TestAvailabilityFilterSQL_ProbeTableIsProbemodeGuarded pins that the probe
// gate reads the same table the candidate side reads — legacy vs new probe
// stack must not diverge between the two faces.
func TestAvailabilityFilterSQL_ProbeTableIsProbemodeGuarded(t *testing.T) {
	sql := availabilityFilterSQL()
	if !strings.Contains(sql, probemode.GuardStateTable()) {
		t.Errorf("availability SQL must read the guarded probe table %q", probemode.GuardStateTable())
	}
}

// TestAvailabilityFilterSQL_PlaceholderRendered pins that the probe guard is
// actually rendered — a leftover placeholder would silently drop the gate.
func TestAvailabilityFilterSQL_PlaceholderRendered(t *testing.T) {
	if strings.Contains(availabilityFilterSQL(), "/*BROKEN_PAIR_GUARD*/") {
		t.Error("BROKEN_PAIR_GUARD placeholder was not rendered into the SQL")
	}
}

// TestAvailabilityFilterSQL_UsesUnifiedRoutableView pins that the decision
// side reads the **same** unified view the candidate side reads
// (v_routable_credential_models) instead of re-implementing the rules.
//
// Why this matters: re-implementing the candidate side's gates always drifts
// (211 evidence: 189 of 1010 pooled models were "alive on the decision side,
// dead on the candidate side" — 19%). The only stable contract is sharing
// the view itself.
//
// ★ 2026-11-17 24h 审计：本测曾随 F8 闸被 squash 提交无声删除，本轮还原。
func TestAvailabilityFilterSQL_UsesUnifiedRoutableView(t *testing.T) {
	sql := availabilityFilterSQL()
	for _, needle := range []string{
		"FROM v_routable_credential_models v",
		"v.is_routable = TRUE",
		"v.provider_model_id = pm.id",
	} {
		if !strings.Contains(sql, needle) {
			t.Errorf("decision-side SQL must consult the unified routable view (%q)", needle)
		}
	}
}

// ── 2026-12-18 P0 护栏：每个子查询谓词前必须有布尔连接词 ──────────────────
//
// 守的是什么：
//
// broken_pair 探针对闸是用占位符 /*BROKEN_PAIR_GUARD*/ 渲染进 **WHERE 子句尾部**，
// 它的前一个谓词是 `AND EXISTS (... 统一可路由视图闸 ...)`。渲染片段一旦漏掉
// 连接词，就会得到
//
//	AND EXISTS ( ... ) NOT EXISTS ( ... )
//
// ——两个谓词直接并列 ⇒ PostgreSQL **语法错误**（实测 PostgreSQL 17.11：
// `PREPARE` 报 `syntax error at or near "NOT"`；补上 AND 后同一句只剩
// `relation "credential_model_bindings" does not exist`，即语法已通）。
//
// 为什么要一条独立护栏（而不是把 "AND NOT EXISTS" 写进上面的 needle 列表）：
//
//   上面那些测全是 **needle 式**（"SQL 里含有某段字符串"）。破损的 SQL 依然
//   含有全部 needle ⇒ **needle 测全绿而 SQL 是坏的**（2026-11-17 起这条 SQL
//   坏了整整一个月，闸门没报过一次）。本测改验**结构**（连接词在不在），
//   破损形态必红。
//
// 生产影响（为什么按 P0 处理而不是 P3）：
//
// 破损不是「决策面报错退出」，而是**静默降级**——recommend_v2.go 的调用方
// 收到 error 后 `fallbackSnapshotAvailability(all)` 回落到**快照**（最旧 5
// 分钟）⇒ 同一条 WHERE 里的 available / manual_disabled / 配额 / 健康态 /
// 视图闸 / lifecycle / broken_confirmed **全部一起失效** ⇒ 2026-11-17 那轮
// 要治的「决策面活、候选面死」分歧原样复发；reselect.go 那条是 fail-open。
func TestAvailabilityFilterSQL_EverySubqueryHasConnective(t *testing.T) {
	sql := availabilityFilterSQL()
	stripped := stripSQLLineComments(sql)

	checked := 0
	for off := 0; ; {
		i := strings.Index(stripped[off:], "EXISTS (")
		if i < 0 {
			break
		}
		abs := off + i
		off = abs + len("EXISTS (")
		checked++
		if !sqlHasBooleanConnective(stripped[:abs]) {
			t.Errorf("EXISTS subquery at offset %d has no boolean connective (AND/OR/WHERE) before it; "+
				"rendered SQL would be a PostgreSQL syntax error:\n%s", abs, sql)
		}
	}
	if checked == 0 {
		t.Fatal("expected at least one EXISTS subquery in the rendered availability SQL")
	}
}

// stripSQLLineComments removes `-- ...` line comments so a comment line cannot
// masquerade as a boolean connective when the structure is checked.
func stripSQLLineComments(s string) string {
	var b strings.Builder
	for _, line := range strings.Split(s, "\n") {
		if i := strings.Index(line, "--"); i >= 0 {
			line = line[:i]
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.String()
}

// sqlHasBooleanConnective reports whether the text right before a subquery
// opens with a boolean connective (AND / OR / WHERE). A trailing `NOT` is
// allowed because `NOT EXISTS (...)` is one operator.
func sqlHasBooleanConnective(prefix string) bool {
	prefix = strings.TrimRight(prefix, " \t\r\n")
	if strings.HasSuffix(prefix, "NOT") {
		prefix = strings.TrimRight(strings.TrimSuffix(prefix, "NOT"), " \t\r\n")
	}
	return strings.HasSuffix(prefix, "AND") ||
		strings.HasSuffix(prefix, "OR") ||
		strings.HasSuffix(prefix, "WHERE")
}
