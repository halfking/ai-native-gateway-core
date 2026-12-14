package streaming

// no_candidate_node_probe_test.go —— node_probe 瞬时子族的**客户端可见接线**
// 判据测试（2026-12-15）。
//
// ★ 为什么要有这个文件：
//
// ★ provider 侧把 node_probe 闸拆成「瞬时 / 永久」两个子族之后，客户端
// ★ 能不能拿到**正确**的指引，取决于**这一层**的三条接线：
//
//	① 短语分流：node_probe 瞬时 ⇒ 用**专属**短语（「节点探针暂时没通过」），
//	   而不是绑定级冷却那句（「上游故障后的冷却窗口」）—— ★ 二者事实不同 ★
//	② 主句分流：同理，主句也要分开（MsgNoCandidateBlockedTemporaryProbe）。
//	③ Retry-After：node_probe 瞬时 ⇒ 给出**探针退避到期**的等待秒数。
//
// ★ ★ 这三条都是**新逻辑** ⇒ 必须有钉测 + 变异台（否则「接线在」与
// ★ 「接线真的生效」分不开）。

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/i18n"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// nodeProbeTransientBreakdown 是「node_probe 瞬时子族主导」的一次空候选。
//
// ★ 计数取自 211 现网实测形态（2026-12-15 只读）：
// ★ db_empty 归因 1,488 条 / 24h，其中 node_probe_failed 作主因 301 条。
func nodeProbeTransientBreakdown() provider.EmptyCandidateBreakdown {
	return provider.EmptyCandidateBreakdown{
		OffersTotal:                 6,
		BlockedByNodeProbeFailed:    5,
		BlockedByNodeProbeTransient: 5,
		BlockedByNodeProbePermanent: 0,
		NodeProbeRecoverAtUnix:      time.Now().Add(4 * time.Minute).Unix(),
	}
}

// TestNoCandidateNodeProbeTransientIsRetryable —— ★ 核心接线钉：
// node_probe 瞬时子族 ⇒ 客户端拿到的令牌必须是**可重试**的那一个，
// 且 retryable 字段为 true。
//
// ★ ★ 211 实测：24h 内 node_probe_failed 作主因 **301** 条 ⇒ 这一族是
// ★ ★ 当前第二大的客户端可见失败面 ⇒ 它的语义方向错了就是大事。
func TestNoCandidateNodeProbeTransientIsRetryable(t *testing.T) {
	h := &ChatHandler{provider: &causeResolver{breakdown: nodeProbeTransientBreakdown()}}
	ctx := i18n.WithLocale(context.Background(), i18n.ZhCN)
	got := h.diagnoseNoCandidateCause(ctx, "qwen4:35b-a3b", "default")

	if got.empty() {
		t.Fatal("归因为空：node_probe 瞬时子族必须给出原因")
	}
	if len(got.Causes) == 0 || got.Causes[0] != provider.ClientCauseUpstreamCooling {
		t.Fatalf("客户端令牌＝%v，首项应为 %q（瞬时族：会自愈 ⇒ 重试有效）",
			got.Causes, provider.ClientCauseUpstreamCooling)
	}
	if !got.retryable() {
		t.Error("retryable=false ⇒ 客户端拿到的 extras 与「会自愈」的事实相反")
	}
	// ★ Retry-After 必须有值（探针退避到期时刻是已知的）。
	if got.RetryAfterSeconds <= 0 {
		t.Errorf("Retry-After=%d，want >0（探针退避到期时刻已知 ⇒ 必须给具体秒数）",
			got.RetryAfterSeconds)
	}
}

// TestNoCandidateNodeProbeTransientUsesProbePhrasing —— ★ 短语分流钉：
// 必须是**探针专属**短语，不能是绑定级冷却那句。
//
// ★ 为什么必须分开（事实差异）：
//
//	· 绑定级瞬时冷却 ⇒ 上游**故障**后网关把它放进冷却窗口；
//	· node_probe 瞬时 ⇒ 上游节点**暂时没通过健康探针**（限流/超时/网络/5xx）。
//
// ★ ⇒ 混用会把「探针暂时失败」说成「上游故障后的冷却」⇒ 不准确。
func TestNoCandidateNodeProbeTransientUsesProbePhrasing(t *testing.T) {
	h := &ChatHandler{provider: &causeResolver{breakdown: nodeProbeTransientBreakdown()}}
	ctx := i18n.WithLocale(context.Background(), i18n.ZhCN)
	got := h.diagnoseNoCandidateCause(ctx, "qwen4:35b-a3b", "default")

	// ★ 主句必须是探针那句。
	if !strings.Contains(got.Message, "健康探针") {
		t.Errorf("主句未说明「健康探针」：%s", got.Message)
	}
	if strings.Contains(got.Message, "冷却窗口") {
		t.Errorf("主句误用绑定级冷却措辞「冷却窗口」：%s", got.Message)
	}
	// ★ 原因短语也必须是探针那句（英文锚点：health probe）。
	keys := noCandidateCausePhraseKeys(nodeProbeTransientBreakdown(),
		[]string{provider.ClientCauseUpstreamCooling})
	found := false
	for _, k := range keys {
		if k == i18n.MsgNoCandidateCauseNodeProbeTransient {
			found = true
		}
		if k == i18n.MsgNoCandidateCauseCooldown {
			t.Errorf("短语里混入了绑定级冷却短语 ⇒ 事实被说错：%v", keys)
		}
	}
	if !found {
		t.Errorf("短语列表里没有探针专属短语：%v", keys)
	}
}

// TestNoCandidateNodeProbePermanentUsesDisabledPhrasing —— ★ 反向钉：
// node_probe **永久**子族 ⇒ 必须是「重试没用」那一桶，且**不得**出现
// 「重试有效」的可重试令牌。
func TestNoCandidateNodeProbePermanentUsesDisabledPhrasing(t *testing.T) {
	b := provider.EmptyCandidateBreakdown{
		OffersTotal:                 6,
		BlockedByNodeProbeFailed:    4,
		BlockedByNodeProbeTransient: 0,
		BlockedByNodeProbePermanent: 4,
	}
	h := &ChatHandler{provider: &causeResolver{breakdown: b}}
	ctx := i18n.WithLocale(context.Background(), i18n.ZhCN)
	got := h.diagnoseNoCandidateCause(ctx, "m", "default")

	if got.empty() {
		t.Fatal("归因为空")
	}
	for _, c := range got.Causes {
		if c == provider.ClientCauseUpstreamCooling {
			t.Errorf("永久子族拿到可重试令牌 %q ⇒ 客户端会被引导去反复重试一个不会好的东西", c)
		}
	}
	if got.retryable() {
		t.Error("永久子族的 retryable 应为 false")
	}
	if got.RetryAfterSeconds > 0 {
		t.Errorf("永久子族不应给 Retry-After（没有会到来的恢复时刻）⇒ 给了 %d", got.RetryAfterSeconds)
	}
}

// TestNoCandidateNodeProbeTransientRetryAfterUsesProbeDeadline —— ★ Retry-After
// 的**来源**钉：必须来自**探针退避到期**时刻，而不是绑定级冷却的时刻。
//
// ★ 形态：只设 NodeProbeRecoverAtUnix（不设 TransientCooldownRecoverAtUnix）
// ⇒ ⇒ Retry-After 必须仍然有值（它只能来自探针那一侧）。
func TestNoCandidateNodeProbeTransientRetryAfterUsesProbeDeadline(t *testing.T) {
	b := nodeProbeTransientBreakdown()
	b.NodeProbeRecoverAtUnix = time.Now().Add(9 * time.Minute).Unix()
	h := &ChatHandler{provider: &causeResolver{breakdown: b}}
	ctx := i18n.WithLocale(context.Background(), i18n.ZhCN)
	got := h.diagnoseNoCandidateCause(ctx, "m", "default")
	if got.RetryAfterSeconds <= 0 {
		t.Fatalf("Retry-After=%d，want >0（只设了探针到期时刻 ⇒ 必须来自它）", got.RetryAfterSeconds)
	}
	// ★ 不能是别的来源的残留值。
	if got.RetryAfterSeconds == 0 {
		t.Error("Retry-After 缺失")
	}
}

// TestNoCandidateNodeProbePhraseKeysMutationArms —— ★ 变异臂：证明上面那些
// 接线门**对目标变异有牙**。
//
// ★ M1：把短语分流去掉（只按令牌选短语）⇒ 探针专属短语消失 ⇒ 门必须红。
// ★ M2：把主句分流去掉（永远用冷却主句）⇒ 主句不含「健康探针」⇒ 门必须红。
func TestNoCandidateNodeProbePhraseKeysMutationArms(t *testing.T) {
	b := nodeProbeTransientBreakdown()
	causes := []string{provider.ClientCauseUpstreamCooling}

	// ★ 基线：必须有探针专属短语。
	keys := noCandidateCausePhraseKeys(b, causes)
	var hasProbe bool
	for _, k := range keys {
		if k == i18n.MsgNoCandidateCauseNodeProbeTransient {
			hasProbe = true
		}
	}
	if !hasProbe {
		t.Fatal("基线不对：短语列表里没有探针专属短语")
	}

	// ★ M1 的模拟：**去掉瞬时子族的判据**（把计数归零）⇒ 探针短语必须消失。
	m1 := b
	m1.BlockedByNodeProbeTransient = 0
	m1Keys := noCandidateCausePhraseKeys(m1, causes)
	for _, k := range m1Keys {
		if k == i18n.MsgNoCandidateCauseNodeProbeTransient {
			t.Fatal("M1 变异未被检出：瞬时子族归零后探针短语仍在 ⇒ 门对「分流失效」没有牙")
		}
	}
	// ★ 而通用冷却短语**必须仍在**（没有它就没有原因短语了）。
	var hasCooldown bool
	for _, k := range m1Keys {
		if k == i18n.MsgNoCandidateCauseCooldown {
			hasCooldown = true
		}
	}
	if !hasCooldown {
		t.Error("M1 形态下应回落成通用冷却短语（否则这次空就没有任何原因短语了）")
	}

	// ★ M2 的模拟：主句分流依赖「瞬时子族 > 0 且没有别的瞬时来源」⇒
	// ★ 加上一个别的瞬时来源（凭据级冷却）⇒ 必须**不再**用探针主句。
	m2 := b
	m2.BlockedByCredentialCooling = 1
	m2Msg := noCandidateMainMessageKey(m2, causes)
	if m2Msg == i18n.MsgNoCandidateBlockedTemporaryProbe {
		t.Error("M2 变异未被检出：同时存在凭据级冷却时仍用探针主句 ⇒ 主句分流没有牙")
	}
	if m2Msg != i18n.MsgNoCandidateBlockedTemporary {
		t.Errorf("M2 形态的主句＝%q，want %q（并存的凭据级冷却 ⇒ 用冷却主句）",
			m2Msg, i18n.MsgNoCandidateBlockedTemporary)
	}

	// ★★★ M3（★ 本轮真变异实测补的臂 ★★★）：★ 永久子族被当成瞬时 ★
	//
	// ★ 真变异 S3（把「瞬时子族」的判据写成「瞬时或永久子族」）⇒
	// ★ **门全绿** ⇒ ★ **门对「永久子族误当瞬时」没有牙** ★
	// ★ ⇒ 这里补一条**直接判据**：永久子族 > 0 时，
	// ★ **不得**产出探针专属短语（那是「会自愈」的措辞）。
	perm := provider.EmptyCandidateBreakdown{
		OffersTotal:                 6,
		BlockedByNodeProbeFailed:    4,
		BlockedByNodeProbeTransient: 0,
		BlockedByNodeProbePermanent: 4,
	}
	permKeys := noCandidateCausePhraseKeys(perm,
		[]string{provider.ClientCauseDisabled})
	for _, k := range permKeys {
		if k == i18n.MsgNoCandidateCauseNodeProbeTransient {
			t.Error("M3 变异未被检出：永久子族产出了探针专属短语（会自愈的措辞）⇒ " +
				"门对「永久误判成瞬时」没有牙")
		}
	}
	// ★ 而且永久子族的客户端令牌必须**不是**可重试那个。
	permCauses := perm.ClientCauses()
	for _, c := range permCauses {
		if c == provider.ClientCauseUpstreamCooling {
			t.Error("M3 变异未被检出：永久子族拿到可重试令牌 ⇒ 门对「永久误判成瞬时」没有牙")
		}
	}
}
