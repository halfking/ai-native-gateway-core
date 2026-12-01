// Liveness judgment for the two hand-maintained exemption lists of the
// audit ledger's pending-decision registry guard
// (docs/全面审计v3/00-审计覆盖台账.md).
//
// ★ Why this file exists (2026-12-01, round 239) ★
//
// The registry guard keeps two hand-written allowlists:
//
//	knownNumberlessRegistrations  — clauses that register an item WITHOUT a
//	                                number, exempted from the "must carry a
//	                                number" assertion.
//	knownContradictoryLines       — clauses that deny and register at the
//	                                same time, exempted from the
//	                                "self-contradictory" assertion.
//
// Both lists are keyed on TEXT OF THE LEDGER. That makes them the exact
// opposite of a stable fact: the moment somebody edits the ledger's wording,
// the key silently stops matching — and the guard has no way to say so.
//
// Measured on this tree (round 239):
//
//	knownNumberlessRegistrations : 11 keys, all live (the pre-existing
//	    forward check printed nothing).
//	knownContradictoryLines      :  2 keys, only 1 live. The key
//	    "`orchestration/observ` 归 A/B 待裁决" is spelled EXACTLY as the
//	    ledger spells it — and it still matches nothing, because the
//	    contradiction detector never emits that clause at all.
//
// That last distinction is the whole finding, and it cuts against the
// obvious fix. The dead key names a line that IS still self-contradictory
// (ledger :1595 — 「无新增待裁决条目」（`orchestration/observ` 归 A/B 待裁决）),
// but the detector could not SEE that line, because its registration-verb
// test only accepted R5 「登记待裁决」 and R6 「登记「需确认是否接线」」.
//
// ⇒ Deleting the dead key would make this new criterion GREEN — and would
// permanently hide a real contradiction. The correct fix is the opposite
// one: teach the detector the shape, so the line becomes visible and the
// key becomes live.
//
// ⇒ And the guard's own header claim ("2 lines are self-contradictory
// registrations") was wrong in the direction that matters: one of the two
// was invisible, and the exemption that named it had been standing there
// doing nothing since it was written.
//
// ★ The disease this criterion is built on ★
//
// L233 established the principle for every other "fact source" of the gates
// in this repo (pg_test_env_registry.tsv / drift_ledger.tsv /
// flow-anchor-allowlist.tsv / measured_margins.tsv / cjk_var_sites.tsv):
//
//	「登记项必须仍然判为漂移（谁把它修好了、谁删登记）」 ⇒ 死条目 ⇒ 红
//
// The pending-decision registry was the one hold-out: its stale entry was
// REPORTED and never BLOCKED. Round 239 closes that gap — and it is the
// cheap direction to close, because deleting a dead key needs no human
// decision about ledger content.
//
// ⚠️ Why a dead exemption is NOT "failing on an absence" (§157) ★
//
// §157 says an absence is evidence, never a failure condition — that rule
// protects the two assertions this file does NOT touch:
//
//	「未登记的无编号登记 ⇒ 红」  (a hit that EXISTS and is unexempted)
//	「自相矛盾登记 ⇒ 红」        (a clause that EXISTS and is both)
//
// A dead key is neither. It is a DISAGREEMENT between a hand-maintained list
// and the tree — the same shape as drift_ledger.tsv's 契约② and
// measured_margins.tsv's 「扫描出的集合必须与本表逐条相等（双向）」.
//
// ★ And the concrete harm is bigger than tidiness ★
//
// A dead key is a WAIVER FOR A FUTURE GAP. It matches nothing today, so
// nothing looks wrong; but the moment a clause of that shape reappears —
// which is exactly what happens when somebody reverts a ledger edit — the
// stale key matches it again and silently re-covers it. Nobody re-reviewed
// that waiver; it was inherited by a list nobody was watching.
//
//	§157 protects 「the gap is absent」.
//	This criterion fails on 「the waiver outlived its gap」.
//	Those are opposite claims, and only one of them is a defect.
//
// ★ Scope boundary (deliberate) ★
//
// This criterion says nothing about whether the exempted registrations are
// still the RIGHT registrations, and nothing about the pending human
// decisions the ledger itself records (待裁决 103 and friends, which
// pending_decision_exemption_collapse_test.go keeps as a deliberately green
// tripwire). Only list hygiene is in scope: a key that matches nothing must
// be deleted.
package sqlguard

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// pdClassRegistration is the narrow registration marker for the
// classification form 「归 A/B 待裁决」.
//
// ⚠️ It is NOT a pdForm, and the reason is measured, not stylistic: every
// occurrence of this shape in the ledger sits inside a clause that ALSO
// denies the registration (「无新增待裁决条目」), so the negation filter in
// scanLedger drops it before the census counts it — exactly as it drops the
// already-known contradictory clause at ledger :1456. Adding it to pdForms
// would therefore add a row whose every hit is filtered out (a permanently
// 0 row) and would NOT change any census number. It is a contradiction
// marker, not a census form.
//
// ⚠️ The shape must stay narrow. A loose version (「归[^，。；）]{0,20}待裁决」)
// was measured on this tree and matched 5 clauses, of which 4 are ordinary
// prose that merely mentions a pending decision:
//
//	L3515  「两处缺口归待裁决 61」
//	L5343  「三条待裁决不属同一议题」
//	L5384  「（待裁决 103/104，零生产代码改动）」
//	L3456  「归并」 (the verb 归并, nothing to do with 归 A/B)
//
// Only the A/B classification spelling registers an item. The bound below
// requires the classification letters, so prose cannot reach it.
var pdClassRegistration = regexp.MustCompile(`归\s*[A-Z](?:\s*/\s*[A-Z])?(?:\s*类)?\s*待裁决`)

// pdContradictoryClauses returns the ledger clauses that deny a registration
// and perform one at the same time, as "L<line>: <raw clause>" strings.
//
// It is EXTRACTED from the registry guard's own detector so that the
// contradiction census and the exemption-liveness corpus are the SAME
// implementation (a ruler that differs from the thing it measures proves
// nothing). The returned strings keep the raw clause — masking erases
// exactly the backticked identifier that makes one known line
// distinguishable from another (see the registry guard's package comment).
//
// The third registration marker (pdClassRegistration) is what makes the
// ledger's second contradictory line visible; without it the detector sees
// only 1 of the 2 the ledger contains.
func pdContradictoryClauses(text string) []string {
	lines := strings.Split(text, "\n")
	found := []string{}
	for i, raw := range lines {
		rawLine := strings.TrimSuffix(raw, "\r")
		scanLine := maskInlineCode(rawLine)
		rawClauses := pdClauseSplit.Split(rawLine, -1)
		scanClauses := pdClauseSplit.Split(scanLine, -1)
		for k := range scanClauses {
			clause := strings.TrimSpace(scanClauses[k])
			if !pdNegClause.MatchString(clause) {
				continue
			}
			if !pdForms[4].re.MatchString(clause) &&
				!pdForms[5].re.MatchString(clause) &&
				!pdClassRegistration.MatchString(clause) {
				continue
			}
			key := ""
			if k < len(rawClauses) {
				key = strings.TrimSpace(rawClauses[k])
			}
			found = append(found, fmt.Sprintf("L%d: %s", i+1, key))
		}
	}
	return found
}

// pdExemption is one entry of a hand-maintained exemption list, together
// with the normalised key the list is actually matched by.
type pdExemption struct {
	list string // the list's name, for the failure message
	raw  string // the key as written in the list
	key  string // the normalised key the matching uses
}

// judgeExemptionLiveness returns the exemptions that match NOTHING in the
// given corpus.
//
// Liveness is decided by the same matching the guards use
// (strings.Contains(corpusClause, key)), so an exemption is alive exactly
// when it still covers at least one real clause.
//
// ⚠️ An EMPTY key is dead, even though strings.Contains(c, "") is true for
// every c. An empty key matches everything ⇒ it is a blanket exemption, the
// same disease as the degenerate key that
// pending_decision_exemption_collapse_test.go trips on. Treating it as alive
// would let the worst possible key hide in the one list whose whole job is to
// be narrow.
func judgeExemptionLiveness(exemptions []pdExemption, corpus []string) []pdExemption {
	dead := []pdExemption{}
	for _, ex := range exemptions {
		if ex.key == "" {
			dead = append(dead, ex)
			continue
		}
		alive := false
		for _, c := range corpus {
			if strings.Contains(c, ex.key) {
				alive = true
				break
			}
		}
		if !alive {
			dead = append(dead, ex)
		}
	}
	return dead
}

// pdExemptionCorpora builds the two exemption lists and the two corpora
// they are matched against, using the guards' own matching rules.
//
//	knownNumberlessRegistrations is matched against the MASKED clause of
//	  every numberless registration (exemptKey masks the key the same way),
//	  because that is how the registry guard applies it.
//	knownContradictoryLines is matched against the RAW clause, because
//	  masking erases the backticked identifier that tells two known lines
//	  apart.
func pdExemptionCorpora(t *testing.T, text string) ([]pdExemption, []string, []pdExemption, []string) {
	t.Helper()

	numberlessCorpus := []string{}
	for _, h := range scanLedger(t, text) {
		if h.negated || h.number > 0 {
			continue
		}
		numberlessCorpus = append(numberlessCorpus, h.clause)
	}

	numberless := []pdExemption{}
	for _, k := range knownNumberlessRegistrations {
		numberless = append(numberless, pdExemption{
			list: "knownNumberlessRegistrations",
			raw:  k,
			key:  exemptKey(k),
		})
	}

	contradictoryCorpus := pdContradictoryClauses(text)
	contradictory := []pdExemption{}
	for _, k := range knownContradictoryLines {
		contradictory = append(contradictory, pdExemption{
			list: "knownContradictoryLines",
			raw:  k,
			key:  k,
		})
	}
	return numberless, numberlessCorpus, contradictory, contradictoryCorpus
}

// pdGateFaultInjection applies a test-only fault to the exemption lists.
//
// ⚠️ It can only ever make the gate REDER, never greener:
//
//	dead-exemption    — adds a key that matches nothing.
//	                  ⇒ direction A (死豁免 ⇒ 红) must fire;
//	                    direction B (未登记 ⇒ 红) must stay green, because no
//	                    clause changed.
//	missing-exemption — drops a key that still uniquely covers one clause.
//	                  ⇒ direction B must fire;
//	                    direction A must stay green, because a key that is
//	                    ABSENT is not a key that is DEAD.
//	dead-migration-exemption — adds a migration filename that is not a real
//	                  gap (round 240) ⇒ the migration list's reverse
//	                  criterion must fire, and the registry gate itself must
//	                  stay green (the two directions are independent).
//	dead-env-claim-exemption — adds an env-file claim nobody mentions
//	                  (round 240) ⇒ the env-claim reverse criterion must fire.
//
// The env var is read by the tests that own the corresponding assertion, so
// each negative control runs the REAL gate (with -run selecting it) instead
// of re-implementing the judgment.
//
// The dropped key is named, not positional: it is the only key that uniquely
// covers 「建议（登记为待裁决，不擅自动手）」 (measured on this tree: 1 clause
// covered by it and by nothing else).
//
// CI never sets it. The name is prefixed PD_GATE_FAULT_ so that a stray
// export is obvious in the environment of a failing job.
func pdGateFaultInjection(t *testing.T) {
	t.Helper()
	savedNumberless := append([]string{}, knownNumberlessRegistrations...)
	savedContradictory := append([]string{}, knownContradictoryLines...)
	savedUnregistered := map[string]string{}
	for k, v := range knownUnregistered {
		savedUnregistered[k] = v
	}
	savedEnvClaims := map[string]string{}
	for k, v := range knownUnreadEnvFileClaims {
		savedEnvClaims[k] = v
	}
	t.Cleanup(func() {
		knownNumberlessRegistrations = savedNumberless
		knownContradictoryLines = savedContradictory
		knownUnregistered = savedUnregistered
		knownUnreadEnvFileClaims = savedEnvClaims
	})

	switch os.Getenv("PD_GATE_FAULT") {
	case "dead-exemption":
		knownNumberlessRegistrations = append(knownNumberlessRegistrations,
			"这条豁免键在台账里不存在（负控注入）")
		t.Logf("⚠️ 负控注入：往 knownNumberlessRegistrations 追加一条必然失效的键")
	case "missing-exemption":
		drop := "建议（登记为待裁决，不擅自动手）"
		kept := []string{}
		dropped := false
		for _, k := range knownNumberlessRegistrations {
			if k == drop && !dropped {
				dropped = true
				continue
			}
			kept = append(kept, k)
		}
		if !dropped {
			t.Fatalf("负控注入失败：找不到要删的键 %q", drop)
		}
		knownNumberlessRegistrations = kept
		t.Logf("⚠️ 负控注入：从 knownNumberlessRegistrations 删掉唯一覆盖一处子句的键 %q", drop)
	case "dead-migration-exemption":
		knownUnregistered["999_zzz_not_a_real_migration.sql"] = "负控注入：这不是一个真实缺口"
		t.Logf("⚠️ 负控注入：往 knownUnregistered 追加一条不存在的迁移")
	case "dead-env-claim-exemption":
		knownUnreadEnvFileClaims["config/zzz-not-mentioned.env"] = "负控注入：没有人提到它"
		t.Logf("⚠️ 负控注入：往 knownUnreadEnvFileClaims 追加一条没人提到的 claim")
	}
}

// TestPendingDecisionExemptionsAreLive asserts that every entry of the two
// hand-maintained exemption lists still matches at least one real clause in
// the ledger.
//
// This is the blocking counterpart of the registry guard's REPORT-ONLY
// stale-exemption check, and of the absent check on knownContradictoryLines.
//
// Failing message is deliberately actionable: a dead key must be DELETED
// (it waives a gap nobody reviewed any more), and the deletion is a code
// change, not a ledger decision — unlike the pending human decisions this
// guard deliberately leaves open.
func TestPendingDecisionExemptionsAreLive(t *testing.T) {
	pdGateFaultInjection(t)

	text := readLedger(t)
	numberless, numberlessCorpus, contradictory, contradictoryCorpus :=
		pdExemptionCorpora(t, text)

	// Anti-no-op: a judge applied to an empty corpus reports every key dead
	// and would "prove" nothing about the real lists. The corpora must be
	// non-empty, or the scan itself is broken.
	if len(numberlessCorpus) == 0 {
		t.Fatal("判据失效：无编号登记语料为空 —— 扫描器没看到台账，本门不产出结论")
	}
	if len(contradictoryCorpus) == 0 {
		t.Fatal("判据失效：自相矛盾登记语料为空 —— 扫描器没看到台账，本门不产出结论")
	}

	deadNumberless := judgeExemptionLiveness(numberless, numberlessCorpus)
	deadContradictory := judgeExemptionLiveness(contradictory, contradictoryCorpus)

	t.Logf("无编号豁免 %d 条，语料 %d 处无编号登记；自相矛盾豁免 %d 条，语料 %d 处自相矛盾登记",
		len(numberless), len(numberlessCorpus), len(contradictory), len(contradictoryCorpus))
	for _, c := range contradictoryCorpus {
		t.Logf("  自相矛盾登记：%s", c)
	}

	if len(deadNumberless) == 0 && len(deadContradictory) == 0 {
		return
	}

	var b strings.Builder
	b.WriteString("发现死豁免（清单里的键在台账里已经匹配不到任何子句）：\n")
	for _, ex := range deadNumberless {
		fmt.Fprintf(&b, "  [%s] %q\n", ex.list, ex.raw)
	}
	for _, ex := range deadContradictory {
		fmt.Fprintf(&b, "  [%s] %q\n", ex.list, ex.raw)
	}
	b.WriteString("\n死豁免不是「这里没有问题」，而是「清单和树对不上」：\n")
	b.WriteString("  ① 它当前不豁免任何东西 ⇒ 门今天的行为没变；\n")
	b.WriteString("  ② 但它是一张给未来同形状缺口预留的免罪牌 —— 台账里同形状的句子一旦回来，\n")
	b.WriteString("     它会重新生效，而没有人复审过这张牌。\n")
	b.WriteString("处置分两种，别搞反：\n")
	b.WriteString("  · 若该子句本身已经不存在/已被修好 ⇒ 删掉这条键。\n")
	b.WriteString("  · 若该子句仍然存在、只是本门看不见它 ⇒ **不要删键**：删了就等于把这个真实\n")
	b.WriteString("    问题永久藏起来。正确动作是先让门看见它（补形态或补检测面），让这条键重新生效。\n")
	b.WriteString("  · 判别方法：把键的原文拿去台账里搜 —— 搜得到 ⇒ 子句还在 ⇒ 先修检测面。\n")
	t.Error(b.String())
}

// TestPdExemptionLivenessJudgeHasTeeth is the synthetic self-test for the
// judge: it must be able to tell the three outcomes apart.
//
// A judge that cannot separate "all alive" from "one dead" from "all dead"
// proves nothing on the real lists, and a judge that never reports a dead
// key is indistinguishable from a judge that does not exist.
func TestPdExemptionLivenessJudgeHasTeeth(t *testing.T) {
	corpus := []string{"某某模块登记待裁决，明天再定", "另一条归 A/B 待裁决"}

	cases := []struct {
		name string
		keys []string
		want int
	}{
		{"全部命中", []string{"登记待裁决", "归 A/B 待裁决"}, 0},
		{"一条失效", []string{"登记待裁决", "这句话在台账里不存在"}, 1},
		{"全部失效", []string{"这句话在台账里不存在", "那句也不存在"}, 2},
		{"空键（会匹配一切）", []string{""}, 1},
	}
	for _, c := range cases {
		exs := []pdExemption{}
		for _, k := range c.keys {
			exs = append(exs, pdExemption{list: "synthetic", raw: k, key: k})
		}
		dead := judgeExemptionLiveness(exs, corpus)
		if len(dead) != c.want {
			t.Errorf("合成自检 %q 失败：期望 %d 条死豁免，实得 %d 条 %v",
				c.name, c.want, len(dead), dead)
		}
	}

	// The dead key must be the RIGHT one, not just a count.
	exs := []pdExemption{
		{list: "synthetic", raw: "登记待裁决", key: "登记待裁决"},
		{list: "synthetic", raw: "失效的那条", key: "失效的那条"},
	}
	dead := judgeExemptionLiveness(exs, corpus)
	if len(dead) != 1 || dead[0].raw != "失效的那条" {
		t.Errorf("合成自检失败：死豁免必须精确指向失效那条，实得 %v", dead)
	}

	// An empty corpus must report every non-empty key as dead — otherwise
	// the judge would be reporting "alive" for keys it has never checked.
	dead = judgeExemptionLiveness([]pdExemption{
		{list: "synthetic", raw: "登记待裁决", key: "登记待裁决"},
	}, []string{})
	if len(dead) != 1 {
		t.Errorf("合成自检失败：空语料下应报 1 条死豁免，实得 %d 条", len(dead))
	}
}

// TestPdClassRegistrationMarkerHasTeeth pins the narrow marker: it must fire
// on the classification spelling the ledger uses, and must NOT fire on the
// prose shapes that were measured to share the same words.
//
// The four negative probes are the exact clauses measured on this tree
// (L3515 / L5343 / L5384 / the verb 归并). If a future edit widens the
// marker, this test fails before the marker can start flagging prose as a
// registration.
func TestPdClassRegistrationMarkerHasTeeth(t *testing.T) {
	positives := []string{
		"- **无新增待裁决条目**（`orchestration/observ` 归 A/B 待裁决）。",
		"- **无新增待裁决条目**（`x` 归 B 类待裁决）。",
		"- **无新增待裁决条目**（`x` 归 A 待裁决）。",
	}
	for _, p := range positives {
		if !pdClassRegistration.MatchString(p) {
			t.Errorf("窄形态漏命中本该命中的分类登记句：%q", p)
		}
	}
	negatives := []string{
		"两处缺口归待裁决 61",
		"三条待裁决不属同一议题",
		"（待裁决 103/104，零生产代码改动）",
		"撤回我自己排的那个「归并」",
		"归 B 类并登记待裁决",
	}
	for _, n := range negatives {
		if pdClassRegistration.MatchString(n) {
			t.Errorf("窄形态误命中散文句：%q", n)
		}
	}
}

// TestPdContradictoryClausesSeeBothLedgerLines is the real-tree counterpart
// of the marker self-test: the ledger contains TWO self-contradictory
// registrations, and the detector must see both.
//
// Before round 239 it saw one, and the guard's own header claimed two.
// A detector that sees fewer lines than the ledger holds is the §157 family
// (an absence that looks exactly like a fact).
func TestPdContradictoryClausesSeeBothLedgerLines(t *testing.T) {
	text := readLedger(t)
	found := pdContradictoryClauses(text)
	if len(found) != 2 {
		t.Fatalf("判据失效：台账里应有两处自相矛盾登记（:1456 / :1595），实得 %d 处 %v",
			len(found), found)
	}
	// Both lines must be the ones the ledger actually contains — a detector
	// that returned two copies of one line would satisfy the count.
	wantLines := []string{"L1456:", "L1595:"}
	for _, w := range wantLines {
		hit := false
		for _, f := range found {
			if strings.HasPrefix(f, w) {
				hit = true
				break
			}
		}
		if !hit {
			t.Errorf("判据失效：应看到 %s 这行自相矛盾登记，实得 %v", w, found)
		}
	}
	sort.Strings(found)
	for _, f := range found {
		t.Logf("自相矛盾登记：%s", f)
	}
}
