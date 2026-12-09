package provider

// candidate_empty_diag_cred_cooling_test.go —— 「凭据级瞬时冷却」的归因判据
// 测试（2026-12-09 L426 轮）。
//
// ★ 事故形态（**211 真机实测**，非构造）：
// ★   凭据 99023（freellm-unified）在上游限流风暴里处于
// ★   `availability_state='rate_limited'`（20:31 读数）或 `'unreachable'`
// ★   （20:40 读数 ⇒ 两者之间摆动），且**带着未来的**
// ★   `availability_recover_at`（20:31:19 / 20:36:44 ⇒ **分钟级自愈**）。
// ★   该凭据 1,145 条绑定全部不可路由 ⇒ 它独占的模型整片变黑。
//
// ★ 旧口径的洞：
// ★   诊断只有**一道**凭据级闸 `g_cred_avail_state`（c_avail_state <> 'ready'）
// ★   ⇒ cooling / rate_limited / unreachable / auth_failed / suspended
// ★   **五种状态被一口吃掉** ⇒ 落 `CauseClassCredentialAvailabilityState`
// ★   ⇒ 客户端令牌 `provider_disabled` ⇒ 文案「重试没用」⇒ **事实错误**：
// ★   这三种状态是**网关自己会翻回 ready** 的（domains/credential/writer.go 的
// ★   可用位复位路径、bg/credential_recovery.go 的恢复 tick 都只认这三种）。
//
// ★ 本文件钉五件事：
// ★  1. 凭据级瞬时态**单列一道闸**，且**不**落进「要人处理」那道闸；
// ★  2. 它的客户端令牌是**可重试**那一族（不是 provider_disabled）；
// ★  3. 它在客户端令牌列表里**排最前**（否则客户端先看到反向指引）；
// ★  4. suspended / auth_failed **维持**「要人处理」的既有语义（零回归）；
// ★  5. 瞬时凭据态下的 health_status='unreachable' **不重复计数**
// ★     （否则客户端会同时收到两个互相矛盾的令牌）。

import (
	"strings"
	"testing"
)

// TestEmptyCandidateBreakdownSQLHasCredentialCoolingGate —— SQL 里必须存在
// 「凭据级瞬时冷却」这道闸，且它与「凭据级不可用」那道闸**互斥**。
func TestEmptyCandidateBreakdownSQLHasCredentialCoolingGate(t *testing.T) {
	sql := emptyCandidateBreakdownSQL
	if !strings.Contains(sql, "AS g_cred_cooling") {
		t.Fatal("归因 SQL 缺少 g_cred_cooling 旗标 ⇒ 凭据级瞬时冷却会被算进「要人处理」那一桶")
	}
	// 「要人处理」那道闸必须**排除**瞬时态 ⇒ 否则同一批 offer 两道闸都算。
	idx := strings.Index(sql, "AS g_cred_avail_state")
	if idx < 0 {
		t.Fatal("归因 SQL 缺少 g_cred_avail_state 旗标")
	}
	seg := sql[:idx]
	if !strings.Contains(seg, "c_avail_state NOT IN ('cooling', 'rate_limited', 'unreachable')") {
		t.Errorf("g_cred_avail_state 未排除瞬时凭据态 ⇒ 瞬时冷却与结构性欠债会**同时**命中同一批 offer")
	}
	// 瞬时凭据态必须是那**三种**（网关自己会翻回 ready 的三种）。
	idx2 := strings.Index(sql, "AS g_cred_cooling")
	seg2 := sql[:idx2]
	if !strings.Contains(seg2, "c_avail_state IN ('cooling', 'rate_limited', 'unreachable')") {
		t.Errorf("g_cred_cooling 的瞬时态集合不对 ⇒ 应恰为 cooling / rate_limited / unreachable（suspended 与 auth_failed 不在其中）")
	}
}

// TestEmptyCandidateBreakdownCredentialCoolingIsRetryable —— 凭据级瞬时冷却
// 的客户端令牌必须是**可重试**那一族（upstream_temporarily_unavailable），
// 且**不得**是 provider_disabled（「重试没用」）。
func TestEmptyCandidateBreakdownCredentialCoolingIsRetryable(t *testing.T) {
	b := EmptyCandidateBreakdown{
		OffersTotal:                1145,
		BlockedByCredentialCooling: 1145,
	}
	causes := b.ClientCauses()
	if len(causes) == 0 {
		t.Fatal("凭据级瞬时冷却没有产出任何客户端令牌")
	}
	if causes[0] != ClientCauseUpstreamCooling {
		t.Errorf("凭据级瞬时冷却的客户端令牌首项＝%q，应为 %q（会自行恢复 ⇒ 重试有效）", causes[0], ClientCauseUpstreamCooling)
	}
	for _, c := range causes {
		if c == ClientCauseDisabled {
			t.Errorf("凭据级瞬时冷却被报成 %q ⇒ 客户端会被告知「重试没用」⇒ 事实错误", ClientCauseDisabled)
		}
	}
}

// TestEmptyCandidateBreakdownCredentialCoolingComesFirst —— 与结构性欠债
// 并存时，凭据级瞬时冷却必须**排最前**（它是本次空的直接原因，且可重试）。
func TestEmptyCandidateBreakdownCredentialCoolingComesFirst(t *testing.T) {
	b := EmptyCandidateBreakdown{
		OffersTotal:                          8,
		BlockedByCredentialCooling:           3,
		BlockedByCredentialAvailabilityState: 2,
	}
	causes := b.ClientCauses()
	if len(causes) == 0 || causes[0] != ClientCauseUpstreamCooling {
		t.Fatalf("客户端令牌首项＝%v，应为 %q（瞬时冷却优先）", causes, ClientCauseUpstreamCooling)
	}
}

// TestEmptyCandidateBreakdownPermanentCredentialStatesUnchanged —— 回归守卫：
// suspended / auth_failed 这类**要人处理**的凭据态**维持**既有语义
// （provider_disabled ⇒ 重试没用）⇒ 本轮不得把它们一起改成可重试。
func TestEmptyCandidateBreakdownPermanentCredentialStatesUnchanged(t *testing.T) {
	b := EmptyCandidateBreakdown{
		OffersTotal:                          5,
		BlockedByCredentialAvailabilityState: 5,
	}
	causes := b.ClientCauses()
	if len(causes) == 0 || causes[0] != ClientCauseDisabled {
		t.Errorf("结构性凭据欠债的客户端令牌＝%v，首项应为 %q（重试没用那一桶）", causes, ClientCauseDisabled)
	}
	for _, c := range causes {
		if c == ClientCauseUpstreamCooling {
			t.Errorf("结构性凭据欠债被报成 %q ⇒ 不得把「要人处理」误说成「会自行恢复」", ClientCauseUpstreamCooling)
		}
	}
}

// TestEmptyCandidateBreakdownCredentialCoolingHasAction —— 新闸必须带可执行
// 处置方向（否则运营看到分类却不知道该做什么）。
func TestEmptyCandidateBreakdownCredentialCoolingHasAction(t *testing.T) {
	b := EmptyCandidateBreakdown{}
	var found bool
	for _, g := range b.gates() {
		if g.class == CauseClassCredentialCooling {
			found = true
			if strings.TrimSpace(g.label) == "" || strings.TrimSpace(g.action) == "" {
				t.Errorf("凭据级冷却闸缺少标签或处置方向：label=%q action=%q", g.label, g.action)
			}
		}
	}
	if !found {
		t.Error("gates() 里没有「凭据级瞬时冷却」这道闸 ⇒ 归因看不见它")
	}
}

// TestEmptyCandidateBreakdownCredentialHealthNotDoubleCounted —— 瞬时凭据态下的
// health_status='unreachable' 是**同一件事** ⇒ 健康闸不得重复计数 ⇒
// 否则客户端会同时收到「暂时不可用」＋「已被运维停用」两个矛盾令牌。
func TestEmptyCandidateBreakdownCredentialHealthNotDoubleCounted(t *testing.T) {
	sql := emptyCandidateBreakdownSQL
	idx := strings.Index(sql, "AS g_cred_health")
	if idx < 0 {
		t.Fatal("归因 SQL 缺少 g_cred_health 旗标")
	}
	seg := sql[:idx]
	if !strings.Contains(seg, "c_avail_state NOT IN ('cooling', 'rate_limited', 'unreachable')") {
		t.Errorf("g_cred_health 未排除瞬时凭据态 ⇒ 同一事实被两道闸各算一次 ⇒ 客户端会拿到两个互相矛盾的令牌")
	}
}

// TestEmptyCandidateBreakdownCredentialRecoverAtFeedsRetryAfter —— 凭据自己
// 计划恢复的时刻（availability_recover_at）必须进入 Retry-After 的来源
// （客户端要知道**等多久**）。
func TestEmptyCandidateBreakdownCredentialRecoverAtFeedsRetryAfter(t *testing.T) {
	sql := emptyCandidateBreakdownSQL
	if !strings.Contains(sql, "c_recover_at") {
		t.Fatal("归因 SQL 没有取 credentials.availability_recover_at ⇒ 凭据级冷却拿不到 Retry-After")
	}
	if !strings.Contains(sql, "MAX(c_recover_at) FILTER (WHERE g_cred_cooling") {
		t.Errorf("归因 SQL 未把凭据级冷却的恢复时刻并入 transient_cooldown_recover_at_unix ⇒ 客户端拿不到 Retry-After")
	}
	// ★ 只在**未来**时才算数 ⇒ 已过期的时刻不给（宁可不给，也不给错值）。
	if !strings.Contains(sql, "c_recover_at > now()") {
		t.Errorf("凭据级恢复时刻未要求「仍在未来」⇒ 过期时刻会被当成 Retry-After 发给客户端")
	}
}
