//go:build !integration

package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// agents_md_round_block_duplicate_gate_test.go —— AGENTS.md「跨块同一份稿」门（★ R8 ★）。
//
// ★★ 为什么立这道门（★ 2026-11-30 第 79 轮实测到的一次真实腐化 ★★）：
//
//	★ 事故形态：★ 并行车道在 rebase 解冲突时，把一份轮块正文**复制**成了另一个 L 号下的新块
//	⇒ 主档里同一份正文出现**两份**（段头不同、正文逐字相同）。
//	★ 实锤：★ L180 块与 L182 块的 ①②③ 三行**逐字完全相同**（3/3 行一致）。
//
// ★★ 为什么既有三道门全都抓不到（★ 判据盲区 ★★）：
//
//	① R5（agents_md_round_label_gate_test.go）只管「每个 L 标记的**段头**至多 1 行」
//	   ⇒ L180 与 L182 是**两个不同的号** ⇒ R5 看不见。
//	② R7 只管「**同一轮块内**段首编号不重复」
//	   ⇒ 两份稿分属**不同块** ⇒ 各自的 ①②③ 各只出现一次 ⇒ R7 看不见。
//	③ 归档重复门（agents_md_archive_duplicate_gate_test.go）只比「主档 vs 归档档」
//	   ⇒ 不看**主档内部的自重复** ⇒ 看不见。
//
//	⇒ ★★ 三道门全绿而缺陷确实在 ⇒ ★ 主档存在一种**新腐化形态**：同一份轮块正文出现在两个
//	   不同 L 号下 ⇒ 「见 L180」与「见 L182」从此指向同一份稿 ⇒ 交叉引用不可判读。
//
// 判据（R8）：
//
//	R8 主档内「跨块同一份稿」：★ 若两个**不同**轮块里各有一行「段首编号行」（R7 认的那种形态）
//	   且这两行**逐字完全相同**（含编号、方括号标题、正文全文）⇒ 判红。
//
// ★ 为什么用「整行逐字相同」而不是「编号＋标题相同」（★ 与 R7 的分工 ★）：
//
//	★ R7 已在块内比「编号＋标题」⇒ 跨块比「编号＋标题」会把**合法的**两轮相似小标题
//	  （比如两轮都写「① 门读数 ＋ 状态」）误伤成重复。
//	★ R8 只在**整行逐字相同**时判红 ⇒ 零误伤面：★ 内容一字不差 ⇒ 客观上是同一份稿。
//
// ★ 边界（诚实登记）：
//   - R8 只认「行首引用标记 ⇒ 星号 ⇒ `**` ⇒ 编号令牌」这一种形态（与 R7 同）；
//     不带编号的正文行重复（纯正文复制）不在判据面里。
//   - R8 比的是**整行**，★ 所以正文里有一个字不同就不算同一份稿 ⇒ 那是「改写过的副本」，
//     仍属人工合并纪律的范畴（★ 与 R6/R7 的边界同族）。
//   - R8 不判「两轮内容确实相同」的合理性（★ 理论上可能有合法的两轮写同样一句话 ⇒
//     那种情况由 owner 人工裁决，★ 门只负责把「客观逐字相同」摆到台面上）。
//   - 主档 vs 归档档的逐字重复仍由归档重复门负责 ⇒ 两门互补、不重叠。

import (
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// agentsRoundParaLineRE 匹配「段首编号行」的**整行**形态（R7 的 agentsRoundParaRE 认同一批行）。
//
// ★ 复用 R7 的正则 ⇒ 两门认的行集合一致 ⇒ 不会出现「R7 认的行 R8 不认」的错位。
//
// ★★ 为什么这里要多一个 `(?m)`（★ 一次真实的量具失效 ★★）：
//
//	★ R7 的 `agentsRoundParaRE` **没有** `(?m)` 标志 ⇒ 它的 `^` 只在**整段文本的第一行**成立。
//	★ R7 用法是 `strings.Split(text, "\n")` 后**逐行**匹配 ⇒ 每行都成了「第一行」⇒ 恰好能用。
//	★ ★ 但 R8 要在**整份主档**上直接 `MatchString` ⇒ 没有 `(?m)` 时 `^` 只认文件首行
//	  ⇒ 主档首行是 `# -*- coding: utf-8 -*-`（不是段首编号行）⇒ **一条都匹配不到**
//	  ⇒ 门会以「判据已失效」自爆（★ 好在它自曝而不是恒绿 ⇒ 这正是「量具坏了要分四类」里的
//	  「量具坏了」这一类被当场抓住的例子）。
//	★ ⇒ ⇒ 本门用带 `(?m)` 的副本 ⇒ 整文件匹配与逐行匹配等价。
var agentsRoundParaLineRE = regexp.MustCompile(`(?m)^>\s*★*\s*\*\*([①-⑳][A-Za-z0-9-]*)\s*★*\s*(?:【([^】]*)】)?`)

// agentsRoundBlockDupe 返回 R8 的判红组：★ 键＝逐字相同的那一行；★ 值＝它出现过的
// (轮块标记, 行号) 列表（按轮块号升序、行号升序）。
//
// ★ 只报「出现在 ≥2 个不同轮块」的组 ⇒ 同一块内重复仍由 R7 负责（★ 不重叠）。
func agentsRoundBlockDupe(text string) map[string][]string {
	lines := strings.Split(text, "\n")
	type occurrence struct {
		label string
		line  int
	}
	groups := map[string][]occurrence{}
	order := []string{}
	label := ""
	for i, line := range lines {
		if m := agentsRoundHeaderRE.FindStringSubmatch(line); m != nil {
			label = "L" + m[1][1:]
			continue
		}
		if label == "" || !agentsRoundParaLineRE.MatchString(line) {
			continue
		}
		if _, seen := groups[line]; !seen {
			order = append(order, line)
		}
		groups[line] = append(groups[line], occurrence{label: label, line: i + 1})
	}
	out := map[string][]string{}
	for _, line := range order {
		occ := groups[line]
		labels := map[string]bool{}
		for _, o := range occ {
			labels[o.label] = true
		}
		if len(labels) < 2 {
			continue // ★ 同一块内重复 ⇒ R7 的面
		}
		sort.Slice(occ, func(i, j int) bool {
			if agentsRoundLabelNum(occ[i].label) != agentsRoundLabelNum(occ[j].label) {
				return agentsRoundLabelNum(occ[i].label) < agentsRoundLabelNum(occ[j].label)
			}
			return occ[i].line < occ[j].line
		})
		items := make([]string, 0, len(occ))
		for _, o := range occ {
			items = append(items, fmt.Sprintf("%s@%d", o.label, o.line))
		}
		out[line] = items
	}
	return out
}

// TestAgentsMdRoundBlockNotDuplicatedAcrossLabels —— R8：主档内同一份段首编号行不得出现在两个轮块下。
func TestAgentsMdRoundBlockNotDuplicatedAcrossLabels(t *testing.T) {
	main := agentsReadRepoFile(t, agentsMdFile)
	if !agentsRoundParaLineRE.MatchString(main) {
		t.Fatalf("★ %s 里一条「段首编号」行都匹配不到 ⇒ ⇒ ⇒ 判据可能已失效（★ 别按本门结论改代码）",
			agentsMdFile)
	}
	dupes := agentsRoundBlockDupe(main)
	keys := make([]string, 0, len(dupes))
	for line := range dupes {
		keys = append(keys, line)
	}
	// ★ 稳定排序 ⇒ 报错顺序可复现（★ 门红时看门禁输出的人不会每次看到不同顺序）。
	sort.Slice(keys, func(i, j int) bool {
		return dupes[keys[i]][0] < dupes[keys[j]][0]
	})
	for _, line := range keys {
		t.Errorf("★ %s 里这行「段首编号行」在 %d 个轮块下**逐字相同**（%v）⇒ ⇒ ⇒ "+
			"★ 同一份轮块正文被复制成了两个 L 号 ⇒ 「见 L1xx」交叉引用从此不可判读 ⇒ "+
			"★ 修法：★ 保留一份（含撞号收口说明等事实记录的那份）、删掉另一份；★ "+
			"★ 两份逐字相同 ⇒ 删任一份都不丢信息 ⇒ ★ 别改编号去迁就重复 ⇒ ★ 该行：%s",
			agentsMdFile, len(dupes[line]), dupes[line], truncateForGate(line))
	}
	blocks := map[string]bool{}
	for _, line := range strings.Split(main, "\n") {
		if m := agentsRoundHeaderRE.FindStringSubmatch(line); m != nil {
			blocks["L"+m[1][1:]] = true
		}
	}
	t.Logf("★ R8：主档 %d 行 / %d 个轮块 ⇒ 跨块逐字相同的段首编号行 **%d 组**",
		len(strings.Split(main, "\n")), len(blocks), len(dupes))
}

// truncateForGate 把过长的行截成便于人读的片段（★ 只用于报错输出，不参与判定）。
func truncateForGate(line string) string {
	const limit = 110
	if len(line) <= limit {
		return line
	}
	return line[:limit] + "…"
}

// TestAgentsMdRoundBlockDupeDetectorBites —— R8 量具自证：检测器必须抓到「跨块两份稿」，
// 且不得把「同块内重复」「跨块相似但不相同」「不同行」误判成跨块重复。
func TestAgentsMdRoundBlockDupeDetectorBites(t *testing.T) {
	const header = "> ★★★★ **★ L%d（★ 2026-11-25 06:1x）：★★★**【★ 某轮】\n"
	dupesOf := func(text string) map[string][]string {
		return agentsRoundBlockDupe(text)
	}

	// 臂 A：★ 2026-11-30 真实事故的形态 —— 两个不同 L 号下，同一份段首编号行逐字相同 ⇒ 必须报。
	a := fmt.Sprintf(header+"> ★★★★★ **① ★★ 【甲】★★★**：同一段正文\n", 180) +
		fmt.Sprintf(header+"> ★★★★★ **① ★★ 【甲】★★★**：同一段正文\n", 182)
	dupes := dupesOf(a)
	if len(dupes) != 1 {
		t.Fatalf("★ 量具自证失败：跨块两份稿没抓到（得到 %d 组）⇒ R8 恒绿", len(dupes))
	}
	want := map[string][]string{
		"> ★★★★★ **① ★★ 【甲】★★★**：同一段正文": {"L180@2", "L182@4"},
	}
	if !reflect.DeepEqual(dupes, want) {
		t.Fatalf("★ 量具自证失败：跨块两份稿的定位不对（得到 %#v，期望 %#v）", dupes, want)
	}

	// 臂 A2：三行全同（★ 2026-11-30 事故是 ①②③ 三行全同）⇒ 恰好三组。
	a2 := fmt.Sprintf(header+"> ★★★★★ **① 甲**\n> ★★★★★ **② 乙**\n> ★★★★★ **③ 丙**\n", 180) +
		fmt.Sprintf(header+"> ★★★★★ **① 甲**\n> ★★★★★ **② 乙**\n> ★★★★★ **③ 丙**\n", 182)
	if got := len(dupesOf(a2)); got != 3 {
		t.Fatalf("★ 量具自证失败：三行全同的跨块副本没抓全（得到 %d 组，期望 3）⇒ R8 恒绿", got)
	}

	// 臂 B：同一块内重复 ⇒ ★ 不属 R8 的面（R7 负责）⇒ 不得报。
	b := fmt.Sprintf(header+"> ★★★★★ **① 甲**\n> ★★★★★ **① 甲**\n", 180)
	if got := dupesOf(b); len(got) != 0 {
		t.Fatalf("★ 量具自证失败：同块内重复被判成跨块重复（得到 %#v）⇒ R8 与 R7 重叠", got)
	}

	// 臂 C：跨块但**正文有一个字不同** ⇒ 不是同一份稿 ⇒ 不得报（★ 这是 R8 零误伤的关键）。
	c := fmt.Sprintf(header+"> ★★★★★ **① ★★ 【甲】★★★**：正文第一版\n", 180) +
		fmt.Sprintf(header+"> ★★★★★ **① ★★ 【甲】★★★**：正文第二版\n", 182)
	if got := dupesOf(c); len(got) != 0 {
		t.Fatalf("★ 量具自证失败：正文有差的两行被判成同一份稿（得到 %#v）⇒ R8 会误伤改写过的副本", got)
	}

	// 臂 C2：跨块、编号与标题相同但正文不同 ⇒ 也不得报（★ 与 R7 的分工：R7 只在块内比「编号＋标题」）。
	c2 := fmt.Sprintf(header+"> ★★★★★ **① ★★ 【门读数 ＋ 状态】★★★**：本轮读数\n", 180) +
		fmt.Sprintf(header+"> ★★★★★ **① ★★ 【门读数 ＋ 状态】★★★**：上轮读数\n", 182)
	if got := dupesOf(c2); len(got) != 0 {
		t.Fatalf("★ 量具自证失败：相似小标题被判成同一份稿（得到 %#v）⇒ R8 会误伤两轮同题小节", got)
	}

	// 臂 D：跨块但段首编号不同 ⇒ 不得报（★ 不同编号是不同小节）。
	d := fmt.Sprintf(header+"> ★★★★★ **① 甲】\n", 180) +
		fmt.Sprintf(header+"> ★★★★★ **② 乙】\n", 182)
	if got := dupesOf(d); len(got) != 0 {
		t.Fatalf("★ 量具自证失败：跨块不同编号被判成重复（得到 %#v）⇒ R8 会误伤", got)
	}

	// 臂 E：列表项形态不计数（★ 与 R7 同口径）。
	e := fmt.Sprintf(header+"> - **① 列表项甲】\n", 180) +
		fmt.Sprintf(header+"> - **① 列表项甲】\n", 182)
	if got := dupesOf(e); len(got) != 0 {
		t.Fatalf("★ 量具自证失败：列表项被判成跨块重复（得到 %#v）⇒ R8 与 R7 口径不一致", got)
	}

	// 臂 F：★ 真实主档的读数必须与「逐行扫描」口径对得上（防行锚或分块逻辑失准）。
	realMain := agentsReadRepoFile(t, agentsMdFile)
	manual := map[string]bool{}
	label := ""
	for i, line := range strings.Split(realMain, "\n") {
		if m := agentsRoundHeaderRE.FindStringSubmatch(line); m != nil {
			label = "L" + m[1][1:]
			continue
		}
		if label == "" || !agentsRoundParaLineRE.MatchString(line) {
			continue
		}
		if _, ok := manual[line]; !ok {
			manual[line] = false
		}
		manual[line] = true
		_ = i
	}
	crossBlock := 0
	for line := range manual {
		labels := map[string]bool{}
		label = ""
		for _, l := range strings.Split(realMain, "\n") {
			if m := agentsRoundHeaderRE.FindStringSubmatch(l); m != nil {
				label = "L" + m[1][1:]
			}
			if l == line && label != "" {
				labels[label] = true
			}
		}
		if len(labels) > 1 {
			crossBlock++
		}
	}
	if got := len(dupesOf(realMain)); got != crossBlock {
		t.Fatalf("★ 量具自证失败：检测器读数 %d 与逐行扫描读数 %d 对不上 ⇒ 行锚或分块逻辑失准", got, crossBlock)
	}
}
