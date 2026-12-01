// Reverse (ratchet) criteria for the hand-maintained exemption lists of the
// gates in this package.
//
// ★ Why this file exists (2026-12-01, round 240) ★
//
// L233 established the principle for the repo's "fact source" registries:
//
//	「登记项必须仍然判为漂移（谁把它修好了、谁删登记）」 ⇒ 死条目 ⇒ 红
//
// L239 applied it to the audit ledger's two exemption lists and found a dead
// key hiding a real contradiction. Round 240 applies the same question to
// the OTHER exemption lists in this package:
//
//	knownUnregistered        （migration_registry_continuity_test.go）
//	knownUnreadEnvFileClaims （operator_env_claim_test.go）
//
// ⚠️ The disease is not "one list forgot a check" — it is that these lists
// CANNOT keep themselves honest, because they are keyed on the very thing
// they are supposed to police:
//
//	knownUnregistered        — keyed by migration filename; the exemption
//	  fires only while the file is scanned and the registry has no row.
//	  ⇒ 台账补上登记行 ⇒ 缺口修好 ⇒ 豁免不再被打印 —— 但**条目永远留在表里**。
//	knownUnreadEnvFileClaims — keyed by the claimed file; the exemption
//	  fires only while nothing reads that file.
//	  ⇒ 有人加了读取方 ⇒ 缺口修好 ⇒ 豁免不再被打印 —— 但**条目永远留在表里**。
//
// ⇒ In both cases the entry's own comment says 「豁免可自我失效」, and that
// is TRUE only in the narrow sense "the exemption stops being applied".
// The ENTRY never dies. ⇒ A list that only gains entries accumulates dead
// entries by itself, and each dead entry is a WAIVER FOR A FUTURE GAP:
// the day the gap comes back, the stale entry covers it silently, and
// nobody re-reviewed that waiver.
//
// ★ The two death causes, and why they are different from L239's ★
//
// L239's dead key was matched by TEXT. These are matched by STATE:
//
//	「缺口还在吗？」 — not 「这条键还命中吗？」
//
// ⇒ The judge below asks a different question, and the answer must come
// from the SAME implementation the gate uses (门与量具必须是同一个实现):
// scanMigrationFacts() for the migration list, findFileReaders() for the
// env-file list.
//
// ★ Where the REASON belongs (the part L233 taught) ★
//
// A reason is a historical fact ("why it was not registered then"); an
// exemption is a present-tense promise ("it may still be unregistered now").
// Both expire, but they expire differently: a stale reason is harmless
// prose; a stale exemption is a waiver.
//
// ⇒ 理由搬进注释，豁免留在表里。Round 240 deleted the three dead entries of
// knownUnregistered and moved their reasons into the comment above it —
// including the reason the previous owner deliberately kept them ("保留条目
// 仅为记录历史事实"), which is precisely the bug L233 named.
package sqlguard

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// exemptionLiveness is one entry of a hand-maintained exemption list, with
// the verdict the tree gives about it.
type exemptionLiveness struct {
	list string // 清单名（报错文案用）
	key  string // 清单里的键
	live bool   // 豁免的前提是否仍然成立
	why  string // 死因（live 为 false 时必填）
}

// judgeGapExemptions returns the exemptions whose premise no longer holds.
//
// It is deliberately tiny: the hard part is computing live/why from the
// tree, and each family does that with its OWN implementation. This function
// only makes the two outcomes separable — a judge that cannot tell "all
// live" from "one dead" proves nothing (same argument as
// TestPdExemptionLivenessJudgeHasTeeth in round 239).
func judgeGapExemptions(items []exemptionLiveness) []exemptionLiveness {
	dead := []exemptionLiveness{}
	for _, it := range items {
		if !it.live {
			dead = append(dead, it)
		}
	}
	return dead
}

// TestKnownUnregisteredExemptionsAreLive is the reverse criterion for the
// migration-registry gate's exemption list.
//
// An exemption is live iff the gap it excuses is still real:
//
//	文件在磁盘上 ∧ 在扫描面内（文件名匹配 ^[0-9]{3}_）∧ 台账里没有登记行
//
// The window position is deliberately NOT part of the question. The window
// slides forward with every new migration, so "fell out of the window" is a
// property of WHEN the gate looks, not of WHETHER the gap exists. An
// exemption that survives on disk and in scope stays honest even while the
// window has moved past it.
//
// ⚠️ The scan facts come from scanMigrationFacts() — the SAME function the
// gate itself uses. A second copy of the scope logic would drift, and the
// drift would be invisible: the judge would ask about a different set of
// files than the gate checks.
func TestKnownUnregisteredExemptionsAreLive(t *testing.T) {
	pdGateFaultInjection(t)

	facts := scanMigrationFacts(t)
	items := []exemptionLiveness{}
	for name, note := range knownUnregistered {
		it := exemptionLiveness{list: "knownUnregistered", key: name, live: true}
		switch {
		case !facts.onDisk[name]:
			it.live = false
			it.why = "文件已不在迁移目录里 ⇒ 它不会触发任何缺口"
		case !migrationNumPrefix.MatchString(name):
			it.live = false
			it.why = fmt.Sprintf("文件名不匹配编号前缀 %s ⇒ 根本不在扫描面内 ⇒ 豁免分支永远不会命中",
				migrationNumPrefix.String())
		case facts.registeredNames[name]:
			it.live = false
			it.why = "台账里已经有它的登记行 ⇒ 缺口早已被补上 ⇒ 豁免失效"
		}
		_ = note
		items = append(items, it)
	}

	dead := judgeGapExemptions(items)
	sort.Slice(dead, func(i, j int) bool { return dead[i].key < dead[j].key })
	for _, it := range items {
		if it.live {
			t.Logf("豁免仍然成立：%s（缺口仍在：%s）", it.key, knownUnregistered[it.key])
		}
	}
	if len(dead) == 0 {
		return
	}

	var b strings.Builder
	b.WriteString("发现死豁免（knownUnregistered 里的条目，缺口早已不存在）：\n")
	for _, it := range dead {
		fmt.Fprintf(&b, "  %s  —— %s\n", it.key, it.why)
	}
	b.WriteString("\n一条死豁免不是「这里没问题」，而是「一张没复审过的免罪牌」：\n")
	b.WriteString("  今天它不豁免任何东西；但缺口一旦复发，它会静默盖住那个缺口。\n")
	b.WriteString("处置：\n")
	b.WriteString("  · 缺口还在（人还在、理由还在）⇒ 重新登记进表，并写明**当下**的理由；\n")
	b.WriteString("  · 缺口没了 ⇒ 删掉这条豁免，**把理由搬进注释**（理由是历史事实，\n")
	b.WriteString("    注释不会重新生效，豁免会 —— 这正是本轮要治的那件事）。\n")
	t.Error(b.String())
}

// TestKnownUnreadEnvFileClaimsAreLive is the reverse criterion for the
// operator-facing env-file claim gate's exemption list.
//
// An exemption is live iff the defect it excuses is still real:
//
//	该 claim 仍出现在 operatorFacingEnvFileMentions 里 ∧ 仍没有读取方
//
// The two death causes are different, and both are silent:
//
//	· 文案不再提到它 ⇒ 没人再检查它 ⇒ 豁免失效（表里那条也没用了）
//	· 有人加了读取方 ⇒ 缺陷已修好 ⇒ 豁免失效（表里那条也没用了）
//
// Either way the ENTRY stays in the map unless something removes it — and
// the map has no reverse check until this file.
func TestKnownUnreadEnvFileClaimsAreLive(t *testing.T) {
	pdGateFaultInjection(t)

	root := repoRootForTest(t)
	items := []exemptionLiveness{}
	for claim, note := range knownUnreadEnvFileClaims {
		it := exemptionLiveness{list: "knownUnreadEnvFileClaims", key: claim, live: true}
		mentioned := false
		for _, m := range operatorFacingEnvFileMentions {
			if m.claim == claim {
				mentioned = true
				break
			}
		}
		readers := findFileReaders(root, filepath.Base(claim))
		switch {
		case !mentioned:
			it.live = false
			it.why = "面向运维的文案里已经不再提到它 ⇒ 没人再检查 ⇒ 豁免失效"
		case len(readers) > 0:
			it.live = false
			it.why = fmt.Sprintf("已经有读取方（%s）⇒ 缺陷已修好 ⇒ 豁免失效",
				strings.Join(readers, ", "))
		}
		_ = note
		items = append(items, it)
	}

	dead := judgeGapExemptions(items)
	sort.Slice(dead, func(i, j int) bool { return dead[i].key < dead[j].key })
	for _, it := range items {
		if it.live {
			t.Logf("豁免仍然成立：%s（缺口仍在：%s）", it.key, knownUnreadEnvFileClaims[it.key])
		}
	}
	if len(dead) == 0 {
		return
	}

	var b strings.Builder
	b.WriteString("发现死豁免（knownUnreadEnvFileClaims 里的条目，缺陷早已不存在）：\n")
	for _, it := range dead {
		fmt.Fprintf(&b, "  %s  —— %s\n", it.key, it.why)
	}
	b.WriteString("\n处置：删掉这条豁免，把理由搬进注释（待裁决 91 的裁决记录本身在台账里，\n")
	b.WriteString("不在这个 map 里；map 只该装**当下仍然成立**的豁免）。\n")
	t.Error(b.String())
}

// TestGapExemptionJudgeHasTeeth is the synthetic self-test for the judge.
//
// The judge is tiny, and that is exactly why it needs a self-test: a judge
// that always returns "nothing is dead" would leave both gates green while
// the exemption lists rot — which is the situation round 240 was called to
// fix.
func TestGapExemptionJudgeHasTeeth(t *testing.T) {
	items := []exemptionLiveness{
		{list: "synthetic", key: "live-1", live: true},
		{list: "synthetic", key: "dead-1", live: false, why: "缺口没了"},
		{list: "synthetic", key: "live-2", live: true},
		{list: "synthetic", key: "dead-2", live: false, why: "不在扫描面内"},
	}
	dead := judgeGapExemptions(items)
	if len(dead) != 2 {
		t.Fatalf("合成自检失败：期望 2 条死豁免，实得 %d 条 %v", len(dead), dead)
	}
	// The dead ones must be the RIGHT ones, not just a count.
	got := []string{}
	for _, d := range dead {
		got = append(got, d.key)
	}
	sort.Strings(got)
	if got[0] != "dead-1" || got[1] != "dead-2" {
		t.Errorf("合成自检失败：死豁免必须精确指向失效那两条，实得 %v", got)
	}
	// An empty list must report nothing dead (not "everything dead").
	if len(judgeGapExemptions(nil)) != 0 {
		t.Errorf("合成自检失败：空清单应报 0 条死豁免")
	}
	// All-dead must report all.
	allDead := []exemptionLiveness{
		{list: "synthetic", key: "a", live: false},
		{list: "synthetic", key: "b", live: false},
	}
	if len(judgeGapExemptions(allDead)) != 2 {
		t.Errorf("合成自检失败：全死清单应报 2 条死豁免")
	}
}
