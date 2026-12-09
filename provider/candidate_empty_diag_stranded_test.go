package provider

// candidate_empty_diag_stranded_test.go —— 「冷却已到期却仍未恢复」（搁浅绑定）
// 的归因判据测试（2026-12-09 L424 轮）。
//
// ★ 事故形态（**211 真机实测**，非构造）：
// ★   凭据 99023（freellm-unified）的上游对探针返 429 ⇒ 探针把该凭据下的
// ★   819～889 条绑定逐个写成 cmb.available=FALSE + unavailable_reason=
// ★   'probe_http_429'（每分钟 30～90 条）⇒ 该凭据独占的 1,048 个模型全黑。
// ★   而这些行的 unavailable_recover_at 到点后**并没有**被翻回来 ⇒ 搁浅。
//
// ★ 旧口径（2026-12-09 事故轮补的 5 道闸之后）的两个洞：
// ★  ① `g_transient_only` **只按 reason 名单**判「瞬时冷却」⇒ 冷却**已到期**的
// ★    行也被算进去 ⇒ 客户端被告知「503 ＋ Retry-After ＋ 重试有效」⇒
// ★    **错误引导**（它不会自行恢复：到点只是「允许再探针」，探针成功才会翻回来）。
// ★  ② 探针写的 reason（probe_http_429 等）与凭据级瞬时（auto_credential_*）
// ★    **不在**瞬时名单里 ⇒ 它们被算进「绑定级不可用（永久欠债）」⇒
// ★    客户端拿到「重试没用」⇒ **同样错误**（冷却仍在、探针会再试 ⇒ 会自行恢复）。
//
// ★ 本文件钉四件事：
// ★  1. 三桶（仍在冷却 / 已到期未恢复 / 永久证据族）在 SQL 里**互斥**且**名单逐字一致**；
// ★  2. 瞬时冷却必须要求**冷却仍在**（否则客户端被错误引导）；
// ★  3. 搁浅行必须是**独立的一类**，且客户端令牌落「重试无用」那一桶；
// ★  4. 瞬时冷却的既有语义**不变**（回归守卫）。

import (
	"strings"
	"testing"
)

// retryableReasonFamily 是「**可重试**」（冷却到点会被重新探针、上游恢复即翻回）
// 的 reason 名单。诊断 SQL 的三桶必须逐字使用它。
//
// ★ 2026-12-09（L426 轮）扩：名单**按探针自己的 kind 分类**补齐
// （bg/probe_recovery_policy.go#classifyProbeErrCode 的瞬时族）——
// ★   timeout / stream_timeout / network_error / network / dns_error /
// ★   connection_error / http_000 / http_429 / rate_limit / upstream_down /
// ★   empty_response
// ★ 而 **5xx 族**不再手列（500/502/503/504/520/521/524…）⇒ 改用模式
// ★ `probe_http_5%`（见 retryableReasonPatterns）⇒ **从根上堵住**
// ★ 「手列名单总会漏族」这条路（L425 轮实测：node_probe_state.last_err_code
// ★ 里 timeout 2 条 / upstream_down 2 条 / network 1 条**不在**旧名单）。
var retryableReasonFamily = []string{
	"auto_concurrent",
	"auto_rate_limit",
	"auto_stream_timeout",
	"auto_no_available_channel",
	"auto_credential_rate_limit",
	"auto_credential_transient",
	"probe_http_429",
	"probe_rate_limit",
	"probe_timeout",
	"probe_stream_timeout",
	"probe_network_error",
	"probe_network",
	"probe_dns_error",
	"probe_connection_error",
	"probe_http_000",
	"probe_upstream_down",
	"probe_empty_response",
}

// retryableReasonPatterns 是「可重试族」里**开放**的那一类（5xx 任意状态码）。
// 三桶必须逐字使用它。
var retryableReasonPatterns = []string{
	"probe_http_5%",
}

// TestEmptyCandidateBreakdownSQLHasThreeDisjointBuckets —— 三桶必须在 SQL 里
// 各出现一次、且**可重试族名单逐字一致**。
//
// ★ 为什么盯「名单一致」：三桶靠 reason 名单划分 ⇒ 名单一旦漂移（某一桶多写/
// 少写一个 reason）⇒ 就会出现「同一条冻结行两桶都算」或「哪桶都不算」的洞 ⇒
// ★ 归因又会**看不见**某些行（那正是本轮要修的病）。
func TestEmptyCandidateBreakdownSQLHasThreeDisjointBuckets(t *testing.T) {
	sql := emptyCandidateBreakdownSQL
	// ① 三道闸的旗标必须在 SQL 里存在。
	for _, flag := range []string{
		"AS g_binding_unavailable",
		"AS g_transient_only",
		"AS g_expired_unrecovered",
	} {
		if !strings.Contains(sql, flag) {
			t.Errorf("归因 SQL 缺少旗标 %q ⇒ 三桶口径不完整", flag)
		}
	}
	// ② 可重试族名单必须在 SQL 里出现**三次**（三桶各一次：NOT IN 一次、
	//    桶① IN 一次、桶② IN 一次）⇒ 名单不一致当场红。
	for _, reason := range retryableReasonFamily {
		if n := strings.Count(sql, "'"+reason+"'"); n < 3 {
			t.Errorf("可重试族 reason %q 在归因 SQL 里只出现 %d 次（应 ≥3：三桶各一次）⇒ 名单漂移 ⇒ 会出现「两桶都算/都不算」的行",
				reason, n)
		}
	}
	// ②′ 开放族（5xx 任意状态码）同样必须三桶一致 ⇒ 否则「手列名单漏族」复发。
	for _, pat := range retryableReasonPatterns {
		if n := strings.Count(sql, "'"+pat+"'"); n < 3 {
			t.Errorf("可重试族模式 %q 在归因 SQL 里只出现 %d 次（应 ≥3：三桶各一次）⇒ 名单漂移 ⇒ 5xx 家族会漏桶", pat, n)
		}
	}
	// ②″ 5xx 族**不得**再手列具体状态码（手列就是漏族的根源）。
	for _, dead := range []string{"'probe_http_500'", "'probe_http_502'", "'probe_http_503'"} {
		if strings.Contains(sql, dead) {
			t.Errorf("归因 SQL 仍手列 %s ⇒ 5xx 家族仍会漏（应改用模式 probe_http_5%%）", dead)
		}
	}
	// ③ 瞬时冷却那桶必须要求**冷却仍在**（否则过期行会被误报成「可重试」）。
	idx := strings.Index(sql, "AS g_transient_only")
	if idx < 0 {
		t.Fatal("归因 SQL 缺少 g_transient_only 旗标")
	}
	seg := sql[:idx]
	if !strings.Contains(seg, "cmb_recover_at > now()") {
		t.Errorf("g_transient_only 缺「冷却仍在」条件（cmb_recover_at > now()）⇒ 已到期的搁浅行会被误报成「瞬时冷却 ⇒ 重试有效」")
	}
	// ④ 搁浅那桶必须要求**冷却已到期**。
	idx2 := strings.Index(sql, "AS g_expired_unrecovered")
	if idx2 < 0 {
		t.Fatal("归因 SQL 缺少 g_expired_unrecovered 旗标")
	}
	seg2 := sql[:idx2]
	if !strings.Contains(seg2, "cmb_recover_at <= now()") {
		t.Errorf("g_expired_unrecovered 缺「冷却已到期」条件（cmb_recover_at <= now()）⇒ 仍在冷却的行会被误报成搁浅")
	}
}

// TestEmptyCandidateBreakdownStrandedIsItsOwnClass —— 搁浅行必须是独立的一类，
// 且客户端令牌落「重试没用」那一桶（**不是**「可重试」）。
func TestEmptyCandidateBreakdownStrandedIsItsOwnClass(t *testing.T) {
	b := EmptyCandidateBreakdown{
		OffersTotal:                 5,
		BlockedByExpiredUnrecovered: 3,
	}
	if got := b.CauseClass(); got != CauseClassExpiredUnrecovered {
		t.Errorf("搁浅归因类＝%q，应为 %q", got, CauseClassExpiredUnrecovered)
	}
	causes := b.ClientCauses()
	for _, c := range causes {
		if c == ClientCauseUpstreamCooling {
			t.Errorf("搁浅绑定被报成「可重试」令牌 %q ⇒ 客户端会被错误引导去重试（它不会自行恢复）", ClientCauseUpstreamCooling)
		}
	}
	if len(causes) == 0 || causes[0] != ClientCauseDisabled {
		t.Errorf("搁浅绑定的客户端令牌＝%v，应首项为 %q（重试没用那一桶）", causes, ClientCauseDisabled)
	}
	sum := b.Summarize()
	if !strings.Contains(sum, "已到期") {
		t.Errorf("搁浅摘要未说明「已到期」：%q", sum)
	}
	if !strings.Contains(sum, "重试无效") {
		t.Errorf("搁浅摘要未说明「重试无效」：%q", sum)
	}
}

// TestEmptyCandidateBreakdownStrandedGateHasAction —— 新闸必须带可执行处置
// （否则运营看到分类却不知道该做什么）。
func TestEmptyCandidateBreakdownStrandedGateHasAction(t *testing.T) {
	b := EmptyCandidateBreakdown{}
	var found bool
	for _, g := range b.gates() {
		if g.class == CauseClassExpiredUnrecovered {
			found = true
			if strings.TrimSpace(g.label) == "" || strings.TrimSpace(g.action) == "" {
				t.Errorf("搁浅闸缺少标签或处置方向：label=%q action=%q", g.label, g.action)
			}
		}
	}
	if !found {
		t.Error("gates() 里没有「已到期未恢复」这道闸 ⇒ 归因看不见搁浅行")
	}
}

// TestEmptyCandidateBreakdownTransientCooldownStillRetryable —— 回归守卫：
// 瞬时冷却的既有语义**不得**被本轮改动破坏（2026-12-09 事故轮的修正面）。
func TestEmptyCandidateBreakdownTransientCooldownStillRetryable(t *testing.T) {
	b := EmptyCandidateBreakdown{
		OffersTotal:                    13,
		BlockedByTransientCooldownOnly: 4,
	}
	if got := b.CauseClass(); got != CauseClassBindingCooldown {
		t.Errorf("瞬时冷却归因类＝%q，应为 %q", got, CauseClassBindingCooldown)
	}
	causes := b.ClientCauses()
	if len(causes) == 0 || causes[0] != ClientCauseUpstreamCooling {
		t.Errorf("瞬时冷却的客户端令牌＝%v，首项应为 %q", causes, ClientCauseUpstreamCooling)
	}
}

// TestEmptyCandidateBreakdownStrandedAndTransientBothListed —— 同时存在两类时，
// 瞬时冷却**排最前**（它是本次空的直接原因），但搁浅那类也必须出现在列表里
// （否则只报瞬时冷却 ⇒ 运营看不见「还有一批永远不会自愈的」）。
func TestEmptyCandidateBreakdownStrandedAndTransientBothListed(t *testing.T) {
	b := EmptyCandidateBreakdown{
		OffersTotal:                    8,
		BlockedByTransientCooldownOnly: 4,
		BlockedByExpiredUnrecovered:    2,
	}
	causes := b.ClientCauses()
	if len(causes) == 0 || causes[0] != ClientCauseUpstreamCooling {
		t.Fatalf("客户端令牌首项＝%v，应为 %q（瞬时冷却优先）", causes, ClientCauseUpstreamCooling)
	}
	var sawDisabled bool
	for _, c := range causes {
		if c == ClientCauseDisabled {
			sawDisabled = true
		}
	}
	if !sawDisabled {
		t.Errorf("客户端令牌＝%v，缺少搁浅那类（%q）⇒ 客户端看不到「这批不会自愈」", causes, ClientCauseDisabled)
	}
}
