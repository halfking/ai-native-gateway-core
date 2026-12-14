package provider

// candidate_empty_diag_cooldown_test.go —— 「瞬时冷却」归因的判据测试
// （2026-12-09 事故轮：211 真机 claude-sonnet-5-5 大量请求失败）。
//
// ★ 事故形态（**实测**，非构造）：上游 apiclaude.cc / kiro 在 2026-12-09
// ★ 00:00–00:11（北京时间）返回 503（err_kind=concurrent）⇒ 4 条**本来健康**的
// ★ 凭据绑定同时被写入 cmb.available=FALSE + unavailable_reason='auto_concurrent'
// ★ （5 分钟可自愈冷却）⇒ v_routable_credential_models 的 cmb.available 硬闸把
// ★ 这 4 条全部踢出候选 ⇒ 候选集为空 ⇒ Orca 收到 429。
//
// ★ 旧口径**数不到这道闸** ⇒ 归因报「凭据配额态 6 条 ⇒ 处置：充值/解封」，
// ★ 而真相是「等 5 分钟就好」⇒ 归因把运维引向了错误的动作。
//
// ★ 本文件钉三件事：
// ★  1. 诊断 SQL 必须**含**那 5 道此前漏统计的闸（口径与生产视图对齐）；
// ★  2. 瞬时冷却在归因里必须是**独立的一类**，且**优先于**按命中数排序；
// ★  3. 客户端可见令牌必须是「可重试」的那一个，且**排在最前**。

import (
	"strings"
	"testing"
	"time"
)

// sonnet55CooldownBreakdown 是 211 真库在**模拟冷却态**下的实测计数
// （用新诊断 SQL 在真库上跑出，见本轮 §沙箱演练）：
//
//	13 条 offer：配额 6、供应商停用 5、人工下线 2、人工停用 1、可用态 6、
//	健康态 4、绑定不可用 3（永久）、**瞬时冷却 4**、node_probe 0。
//
// ★ 「瞬时冷却 4」＝ 4 条**本来健康**的 offer 被 auto_concurrent 冷却挡住。
func sonnet55CooldownBreakdown() EmptyCandidateBreakdown {
	return EmptyCandidateBreakdown{
		OffersTotal:                          13,
		BlockedByCredentialManualDisabled:    1,
		BlockedByCredentialQuota:             6,
		BlockedByProviderDisabled:            5,
		BlockedByUnavailableReason:           2,
		BlockedByCredentialAvailabilityState: 6,
		BlockedByCredentialHealth:            4,
		BlockedByBindingUnavailable:          3,
		BlockedByTransientCooldownOnly:       4,
		TransientCooldownRecoverAtUnix:       time.Now().Add(4 * time.Minute).Unix(),
	}
}

// TestEmptyCandidateBreakdownSQLCoversMissingGates —— 诊断 SQL 必须统计
// 生产视图里的**全部**硬闸，否则归因会漏掉真正的拦截者。
//
// ★ 这 5 道闸是本次事故的直接教训：旧口径一条都没数到 ⇒ 归因报错了原因。
func TestEmptyCandidateBreakdownSQLCoversMissingGates(t *testing.T) {
	mustHave := map[string]string{
		"cmb.available":          "绑定级不可用闸（cmb.available=FALSE）",
		"provider_models":        "模型级不可用闸（provider_models 的 available 列）",
		"pm.available":           "模型级不可用闸（视图口径 pm.available = TRUE）",
		"availability_state":     "凭据可用态闸（credentials.availability_state='ready'）",
		"health_status":          "凭据健康态闸（credentials.health_status IN (healthy,unknown)）",
		"node_probe_state":       "节点探针闸（last_direct_ok=FALSE AND next_retry_at>now()）",
		"unavailable_recover_at": "瞬时冷却的恢复时刻（Retry-After 的来源）",
		"auto_concurrent":        "瞬时冷却的原因取值（上游并发过载触发的 5 分钟冷却）",
	}
	for k, why := range mustHave {
		if !strings.Contains(emptyCandidateBreakdownSQL, k) {
			t.Errorf("归因 SQL 缺少 %q（%s）⇒ 口径与生产视图分叉", k, why)
		}
	}
	// ★ 瞬时冷却与永久不可用必须**分开**：混在一起会把「等 5 分钟」说成
	// ★ 「要人工修复」。
	if !strings.Contains(emptyCandidateBreakdownSQL, "g_binding_unavailable") ||
		!strings.Contains(emptyCandidateBreakdownSQL, "g_transient_only") {
		t.Error("归因 SQL 未把「永久绑定不可用」与「瞬时冷却」分成两道闸")
	}
}

// TestEmptyCandidateBreakdownTransientCooldownIsPrimaryCause —— 瞬时冷却
// 是本次空的**直接原因**，必须压过命中数更多的永久闸。
//
// ★ 为什么（事故的因果）：那 6 条配额耗尽的 offer **在这次中断之前就已经
// ★ 不可用了** ⇒ 它们解释不了**突发**中断；而那 4 条被瞬时冷却挡住的 offer
// ★ **本来健康** ⇒ 它们才是这次中断的原因。
// ★ 若让 quota(6) 压过 transient(4)，客户端就会收到「配额耗尽、重试无用」。
func TestEmptyCandidateBreakdownTransientCooldownIsPrimaryCause(t *testing.T) {
	b := sonnet55CooldownBreakdown()

	if got := b.CauseClass(); got != CauseClassBindingCooldown {
		t.Errorf("CauseClass = %q，want %q（瞬时冷却是本次空的直接原因）", got, CauseClassBindingCooldown)
	}

	causes := b.ClientCauses()
	if len(causes) == 0 {
		t.Fatal("ClientCauses 为空：瞬时冷却必须给出客户端可见原因")
	}
	if causes[0] != ClientCauseUpstreamCooling {
		t.Errorf("ClientCauses[0] = %q，want %q（可重试的原因必须排最前）", causes[0], ClientCauseUpstreamCooling)
	}
	// ★ 次因不丢：结构性欠债（配额）仍要如实列出。
	var hasQuota bool
	for _, c := range causes {
		if c == ClientCauseQuota {
			hasQuota = true
		}
	}
	if !hasQuota {
		t.Errorf("ClientCauses 丢了并存的结构性欠债（配额）：%v", causes)
	}

	// 运营侧摘要：主因必须是瞬时冷却，且明说「可自愈 ⇒ 重试有效」。
	s := b.Summarize()
	for _, want := range []string{"瞬时冷却", "直接原因=瞬时冷却", "可自愈", "重试有效", "结构性欠债"} {
		if !strings.Contains(s, want) {
			t.Errorf("摘要缺少 %q\n实际：%s", want, s)
		}
	}
	// ★ 摘要不得把这次中断说成「充值/解封」是主因。
	if strings.Contains(s, "主因=凭据配额态") {
		t.Errorf("摘要把结构性欠债当成了主因：%s", s)
	}
}

// TestEmptyCandidateBreakdownTransientCooldownAbsentKeepsOldBehavior ——
// 没有瞬时冷却时，既有行为**逐字不变**（回归保护）。
func TestEmptyCandidateBreakdownTransientCooldownAbsentKeepsOldBehavior(t *testing.T) {
	b := sonnet55Diag
	if got := b.CauseClass(); got != CauseClassCredentialQuota {
		t.Errorf("CauseClass = %q，want %q（无瞬时冷却时维持原主因）", got, CauseClassCredentialQuota)
	}
	if causes := b.ClientCauses(); len(causes) == 0 || causes[0] != ClientCauseQuota {
		t.Errorf("ClientCauses = %v，want 首项 %q", causes, ClientCauseQuota)
	}
}

// TestEmptyCandidateBreakdownTransientRecoverAt —— 恢复时刻的换算。
func TestEmptyCandidateBreakdownTransientRecoverAt(t *testing.T) {
	b := EmptyCandidateBreakdown{}
	if !b.TransientCooldownRecoverAt().IsZero() {
		t.Error("无瞬时冷却时恢复时刻应为零值")
	}
	want := time.Now().Add(3 * time.Minute).Unix()
	b.TransientCooldownRecoverAtUnix = want
	got := b.TransientCooldownRecoverAt()
	if got.Unix() != want {
		t.Errorf("TransientCooldownRecoverAt = %d，want %d", got.Unix(), want)
	}
}

// TestClientCauseUpstreamCoolingIsRetryableToken —— 新令牌必须落在既有
// 有界闭集里，且**不得**与「配额耗尽」混用（两者的处置方向相反）。
func TestClientCauseUpstreamCoolingIsRetryableToken(t *testing.T) {
	if ClientCauseUpstreamCooling == ClientCauseQuota {
		t.Fatal("瞬时冷却令牌不得与配额令牌相同")
	}
	if got := clientCauseFor(CauseClassBindingCooldown); got != ClientCauseUpstreamCooling {
		t.Errorf("clientCauseFor(%q) = %q，want %q", CauseClassBindingCooldown, got, ClientCauseUpstreamCooling)
	}
	// ★ 新闸也要能归到「运维开关」那一类客户端令牌（停用/不可用）。
	for _, c := range []string{
		CauseClassCredentialAvailabilityState, CauseClassCredentialHealth,
		CauseClassModelUnavailable, CauseClassBindingUnavailable,
	} {
		if got := clientCauseFor(c); got != ClientCauseDisabled {
			t.Errorf("clientCauseFor(%q) = %q，want %q", c, got, ClientCauseDisabled)
		}
	}
	// ★★ 2026-12-15：node_probe 闸**已拆成瞬时 / 永久两个子族** ⇒
	// ★★ 「node_probe_failed 总数闸」**不再是闸**（它只是计数）⇒
	// ★★ 它**不得**再产出客户端令牌 ⇒ 否则客户端会同时拿到
	// ★★ 「重试有效」与「重试没用」**两个互相矛盾的令牌**。
	if got := clientCauseFor(CauseClassNodeProbeFailed); got != "" {
		t.Errorf("clientCauseFor(%q) = %q，want 空（总数闸已拆成两个子族 ⇒ 不得再单独产令牌）",
			CauseClassNodeProbeFailed, got)
	}
	// ★ node_probe 永久子族 ⇒ 「重试没用」那一桶。
	if got := clientCauseFor(CauseClassNodeProbePermanent); got != ClientCauseDisabled {
		t.Errorf("clientCauseFor(%q) = %q，want %q（永久族：不会自愈 ⇒ 重试没用）",
			CauseClassNodeProbePermanent, got, ClientCauseDisabled)
	}
	// ★ node_probe 瞬时子族 ⇒ 「可重试」那一桶（与绑定级瞬时冷却同一令牌）。
	if got := clientCauseFor(CauseClassNodeProbeTransient); got != ClientCauseUpstreamCooling {
		t.Errorf("clientCauseFor(%q) = %q，want %q（瞬时族：会自愈 ⇒ 重试有效）",
			CauseClassNodeProbeTransient, got, ClientCauseUpstreamCooling)
	}
}
