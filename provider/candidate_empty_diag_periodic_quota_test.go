package provider

import (
	"strings"
	"testing"
)

// candidate_empty_diag_periodic_quota_test.go —— 2026-12-20（211 日志取证轮）。
//
// 视图 v_routable_credential_models.is_routable 拦三个配额态（迁移 460 起含
// periodic_exhausted）。归因查询此前只认两个硬配额值 ⇒ 周期配额耗尽的凭据
// （211 实证：34 / 35 / 62）落进「凭据级不可用」闸 ⇒ 客户端令牌
// provider_disabled「重试没用」—— 而它带着明确的 availability_recover_at、
// 到点由恢复 tick 翻回 ready。本文件钉住三件事：
//
//	周期配额进「会自行恢复」那一族（g_cred_cooling），不进硬配额闸；
//	同一事实只进一个桶（g_cred_avail_state 不再重复计数 ⇒ 无矛盾令牌）；
//	恢复时刻仍走既有来源（c_recover_at ⇒ transient_cooldown_recover_at_unix）。

// routableBlockingQuotaStates 是视图拦路的三个配额态（单一契约，测试侧的
// 权威表述；与 sql/migrations/startup/460 的 is_routable 谓词逐字一致）。
var routableBlockingQuotaStates = []string{"permanently_exhausted", "balance_exhausted", "periodic_exhausted"}

func TestEmptyCandidateBreakdownSQLPeriodicQuotaIsSelfRecovering(t *testing.T) {
	sql := emptyCandidateBreakdownSQL

	cooling := strings.Index(sql, "AS g_cred_cooling")
	if cooling < 0 {
		t.Fatal("归因 SQL 缺少 g_cred_cooling")
	}
	// The periodic branch must sit inside the cooling predicate (before its
	// AS alias) — not somewhere later in the statement.
	if !strings.Contains(sql[:cooling], "OR c_quota = 'periodic_exhausted'") {
		t.Fatal("周期配额耗尽没有并入 g_cred_cooling ⇒ 客户端会被告知「重试没用」")
	}

	// The hard-quota gate stays hard-only: periodic is NOT a recharge event.
	quota := strings.Index(sql, "AS g_cred_quota")
	if quota < 0 {
		t.Fatal("归因 SQL 缺少 g_cred_quota")
	}
	start := strings.LastIndex(sql[:quota], "c_quota IN (")
	if start < 0 {
		t.Fatal("g_cred_quota 谓词形态变了，测试需同步")
	}
	if strings.Contains(sql[start:quota], "periodic_exhausted") {
		t.Errorf("g_cred_quota 不得包含 periodic_exhausted（那不是充值/解封事件）: %s", strings.TrimSpace(sql[start:quota]))
	}
	for _, hard := range []string{"permanently_exhausted", "balance_exhausted"} {
		if !strings.Contains(sql[start:quota], "'"+hard+"'") {
			t.Errorf("g_cred_quota 缺少硬配额值 %q", hard)
		}
	}

	// One fact, one bucket: the availability gate must not count the periodic
	// suspension again (otherwise the client gets both "recovers" and "disabled").
	avail := strings.Index(sql, "AS g_cred_avail_state")
	if avail < 0 {
		t.Fatal("归因 SQL 缺少 g_cred_avail_state")
	}
	if !strings.Contains(sql[:avail], "AND c_quota IS DISTINCT FROM 'periodic_exhausted'") {
		t.Errorf("g_cred_avail_state 未排除周期配额耗尽 ⇒ 同一批 offer 会同时产出「会自愈」与「重试没用」两个矛盾令牌")
	}

	// The recovery time feeds Retry-After through the existing source.
	if !strings.Contains(sql, "MAX(c_recover_at) FILTER (WHERE g_cred_cooling") {
		t.Errorf("凭据级恢复时刻未并入 transient_cooldown_recover_at_unix ⇒ 周期配额耗尽拿不到 Retry-After")
	}
}

// TestEmptyCandidateBreakdownOtherwiseHealthyRequiresQuotaOK：「本来健康、只被
// 瞬时冷却挡住」的判据必须含配额闸的三个值 —— ready + 配额耗尽的 offer 不是
// 「本来健康」。
func TestEmptyCandidateBreakdownOtherwiseHealthyRequiresQuotaOK(t *testing.T) {
	sql := emptyCandidateBreakdownSQL
	idx := strings.Index(sql, ") AS g_transient_only")
	if idx < 0 {
		t.Fatal("归因 SQL 缺少 g_transient_only")
	}
	segStart := strings.LastIndex(sql[:idx], ") AS g_node_probe_permanent")
	if segStart < 0 {
		t.Fatal("归因 SQL 形态变了（找不到 g_node_probe_permanent），测试需同步")
	}
	predicate := sql[segStart:idx]
	want := "AND c_quota NOT IN ('permanently_exhausted', 'balance_exhausted', 'periodic_exhausted')"
	if !strings.Contains(predicate, want) {
		t.Errorf("g_transient_only 的「其它闸全开」判据缺少配额闸三值谓词 %q", want)
	}
}

// TestRoutableQuotaContract_DiagClassifiesEveryBlockingState：视图拦的每一个
// 配额态在归因里都必须有归属（硬配额闸 或 会自愈闸），不得有「看不见的行」。
func TestRoutableQuotaContract_DiagClassifiesEveryBlockingState(t *testing.T) {
	sql := emptyCandidateBreakdownSQL
	for _, state := range routableBlockingQuotaStates {
		if !strings.Contains(sql, "'"+state+"'") {
			t.Errorf("视图拦路的配额态 %q 在归因 SQL 里没有出现 ⇒ 这类 offer 对归因不可见", state)
		}
	}
}

// TestEmptyCandidateBreakdownPeriodicQuotaYieldsRetryableCause：行为层 —— 只有
// 周期配额耗尽（计入凭据级瞬时不可用）时，客户端令牌是「会自愈、重试有效」，
// 且不出现「重试没用」。
func TestEmptyCandidateBreakdownPeriodicQuotaYieldsRetryableCause(t *testing.T) {
	b := EmptyCandidateBreakdown{OffersTotal: 2, BlockedByCredentialCooling: 2}
	causes := b.ClientCauses()
	if len(causes) == 0 || causes[0] != ClientCauseUpstreamCooling {
		t.Fatalf("causes = %v, want first = %q", causes, ClientCauseUpstreamCooling)
	}
	for _, c := range causes {
		if c == ClientCauseDisabled || c == ClientCauseQuota {
			t.Errorf("周期配额耗尽被报成 %q ⇒ 客户端会被告知「重试没用」或去充值", c)
		}
	}
	if class := b.CauseClass(); class != CauseClassCredentialCooling {
		t.Errorf("CauseClass = %q, want %q", class, CauseClassCredentialCooling)
	}
	if s := b.Summarize(); !strings.Contains(s, "周期配额耗尽") || !strings.Contains(s, "重试有效") {
		t.Errorf("Summarize = %q, want it to name periodic quota and state that retrying works", s)
	}
}
