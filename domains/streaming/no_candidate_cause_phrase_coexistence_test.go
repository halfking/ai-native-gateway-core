package streaming

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/i18n"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// TestNoCandidateCausePhraseKeysKeepsCooldownWhenBothCoexist —— ★ 审计轮补的门 ★
//
// # 缺陷原貌（2026-12-15 审计轮取证）
//
//	noCandidateCausePhraseKeys 里，通用冷却短语被**无条件**跳过：
//
//		if nodeProbeTransient && c == provider.ClientCauseUpstreamCooling {
//			continue
//		}
//
//	而 nodeProbeTransient 只看「有没有 node_probe 瞬时子族」⇒
//	⇒ **当 node_probe 瞬时与真冷却并存时**，真冷却那条事实被**吞掉**。
//
// # 为什么会并存（不是理论场景）
//
//	· CauseClassBindingCooldown（绑定级瞬时冷却）→ ClientCauseUpstreamCooling
//	· CauseClassCredentialCooling（凭据级瞬时冷却）→ ClientCauseUpstreamCooling
//	· CauseClassNodeProbeTransient（node_probe 瞬时子族）→ ClientCauseUpstreamCooling
//
//	三者**共用同一个客户端令牌**，而 ClientCauses() 按**令牌**去重
//	⇒ 三者同时命中时，causes 里只剩**一个** upstream_temporarily_unavailable。
//	⇒ 短语层若靠「令牌」区分，必然只能说出其中一个事实。
//
// # 为什么这是「事实错误」而不是「措辞偏好」
//
//	noCandidateCausePhraseKeys 的**自身契约**写明：
//	「键列表（而不是单键）：一次空候选可能同时命中多道闸 ⇒ 短语逐条列出
//	  （与既有「Causes 列表」语义一致：主因在前、并存欠债在后）」。
//
//	⇒ 并存的冷却就是「并存欠债」⇒ 应当被列出。
//	⇒ 而「探针暂时没通过」+「上游故障后的冷却窗口」**并不矛盾**
//	  （两者可以同时为真）⇒ 只有在**真冷却不存在**时才需要二选一。
//
// # 本门钉住的目标语义
//
//	· 只有 node_probe 瞬时（无真冷却）⇒ 只出探针短语（★ 不出冷却短语 ★）
//	  —— 这是 2026-12-15 并行车道已实现并钉住的行为，本门不得破坏它；
//	· node_probe 瞬时 **且** 有真冷却 ⇒ 两条短语**都要出**。
func TestNoCandidateCausePhraseKeysKeepsCooldownWhenBothCoexist(t *testing.T) {
	// ★ 并存场景：2 条被 node_probe 瞬时闸滤掉 + 3 条被绑定级瞬时冷却挡住。
	b := provider.EmptyCandidateBreakdown{
		OffersTotal:                    6,
		BlockedByNodeProbeFailed:       2,
		BlockedByNodeProbeTransient:    2,
		BlockedByNodeProbePermanent:    0,
		BlockedByTransientCooldownOnly: 3,
	}

	causes := b.ClientCauses()
	keys := noCandidateCausePhraseKeys(b, causes)

	hasProbe := false
	hasCooldown := false
	for _, k := range keys {
		switch k {
		case i18n.MsgNoCandidateCauseNodeProbeTransient:
			hasProbe = true
		case i18n.MsgNoCandidateCauseCooldown:
			hasCooldown = true
		}
	}

	if !hasProbe {
		t.Fatalf("并存场景缺少探针专属短语：keys=%v causes=%v", keys, causes)
	}
	if !hasCooldown {
		t.Errorf("并存场景把「绑定级瞬时冷却」这条并存事实吞掉了：keys=%v causes=%v "+
			"（三道闸共用 upstream_temporarily_unavailable 一个令牌 ⇒ 短语层必须按闸类区分，"+
			"不能靠令牌二选一）", keys, causes)
	}
}

// TestNoCandidateCausePhraseKeysProbeOnlyStillSuppressesCooldown —— ★ 反向钉：
// 只有 node_probe 瞬时（**没有**真冷却）时，**不得**再出通用冷却短语。
//
// ★ 这是 2026-12-15 并行车道钉住的行为（见 no_candidate_node_probe_test.go）
// ★ ⇒ 本审计轮的修正**不得**把它改回去（否则又变成「编出来的原因」）。
func TestNoCandidateCausePhraseKeysProbeOnlyStillSuppressesCooldown(t *testing.T) {
	b := provider.EmptyCandidateBreakdown{
		OffersTotal:                 6,
		BlockedByNodeProbeFailed:    5,
		BlockedByNodeProbeTransient: 5,
		BlockedByNodeProbePermanent: 0,
	}

	causes := b.ClientCauses()
	keys := noCandidateCausePhraseKeys(b, causes)

	hasProbe := false
	for _, k := range keys {
		if k == i18n.MsgNoCandidateCauseNodeProbeTransient {
			hasProbe = true
		}
		if k == i18n.MsgNoCandidateCauseCooldown {
			t.Errorf("只有 node_probe 瞬时时混入了通用冷却短语 ⇒ 事实被说错：keys=%v", keys)
		}
	}
	if !hasProbe {
		t.Fatalf("只有 node_probe 瞬时时缺少探针专属短语：keys=%v", keys)
	}
}
