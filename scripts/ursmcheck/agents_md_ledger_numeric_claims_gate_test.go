//go:build !integration

package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// agents_md_ledger_numeric_claims_gate_test.go —— 台账「**数值读数声称**」门
//（★ 2026-12-31 第 98 轮 12h 修订审计轮新增 ★）
//
// # ★★ 为什么要有这道门（★ 本轮实测到的事 ★）★★
//
// ★ 本轮（2026-12-30 18:48 → 2026-12-31 06:48，12h 档）逐笔审 **37 笔非 merge 提交**，
// ★ 其中 **3 笔是「修自己上一轮写错的数值」** ★：
//
//	① `e6547d4686`（12-30 21:08）★ 修正 L659 baseline 行读数**单位笔误**
//	   （485,886B／余量 38,402B ⇒ 少了 B）★
//	② `e6c6314c57`（12-30 21:31）★ 修正 L663 块 ② **指针行范围笔误**
//	   （709–727 ⇒ 718–736）★
//	③ `41217d0dd0`（12-31 01:34）★ 修正 L679 块 ③ **哈希计数订正**
//	   （52／37／36 ⇒ 53／38／37）＋块 ④ 快照链末位哈希前缀订正 ★
//
// ★★ **关键实测：这 3 处在被修掉之前，★ 现有门【全绿】★★
//
// ★★ **本轮把 3 个修正前的提交各拉一份独立工作树、★ 实跑现有的台账门
//   （`TestAgentsMd*` / `TestArchive*` / `TestSection14322` 族）★★：
//
//	★ `7218780d30`（③ 修正前）★ ⇒ **ok 14.846s 全绿** ★
//	★ `d05b89e061`（② 修正前）★ ⇒ **ok 15.943s 全绿** ★
//
// ⇒ ⇒ **根因很清楚**：★ 现有门（`agents_md_round_integrity_gate_test.go` 的
//   C1／C2／C3）★ **只判「结构」**（★ 轮块不许消失／小节不许消失／
//   小节不许变短 ★）⇒ ⇒ ★ **一个字都没写错、★ 但数字写错了时，★ 它们全绿** ★
//   ⇒ ⇒ ★ 所以数值笔误只能**靠人（或并行审计会话）在下一轮回读时发现** ★
//   ⇒ ⇒ ★ 而那意味着：**错误读数会先在 main 上存活至少一轮** ★
//
// # ★★ 本门判据（★ C1／C2 ★）★★
//
//	C1 ★ **块 ③ 的哈希计数声称必须与实测一致** ★：
//	   台账块 ③ 会逐轮写「★ `<Lxxx>` 块内反引号 7–12 位哈希 **N** 个／
//	   去重 **M** 个 ★」⇒ ★ **N／M 是可确定性重算的**（★ 数目标块里
//	   反引号包裹的 7–12 位十六进制串的个数与去重数 ★）★
//	   ⇒ ★ **声称与实测不符 ⇒ 当场红** ★
//
//	C2 ★ **块 ② 的指针行区间声称必须与实测一致** ★：
//	   台账块 ② 会写「★ 指针行 **A–B**（**N** 个，各 **168B**）★」⇒ ★
//	   **N 必须等于区间内【归档指针】行的实际条数**、★ 且**区间内每行字节数
//	   必须都等于声称的 168B** ★（★ 实测：★ 指针行是定长模板 ⇒ 字节数恒定 ★）
//	   ⇒ ★ **声称与实测不符 ⇒ 当场红** ★
//
//	C3 ★ **负控有牙**：★ 分别破坏 C1／C2 的目标 ⇒ ★ 对应判据当场红 ★
//
// # ★★ 为什么口径是「按**当前**两份文件重算」而不是「按 git 历史比」★★
//
// ★★ 与 `agents_md_round_integrity_gate_test.go` 同款纪律：★★
//
//	★ 台账块一旦归档，★ 其**正文逐字不变** ⇒ ★ 所以「块内哈希计数」这类
//	  **自指读数**是**可重算且稳定**的 ★
//	★ 实测（★ 本轮跑最近 25 笔台账提交 ★）：★ **除 ③ 修正前那一笔外、
//	  全部 ✅ 全对** ★ ⇒ ★ **判据零既有债、★ 落门即绿** ★
//	★ ⛔ **不用「历史峰值」当判据** ⇒ ★ 那会让**已归档的旧块**当场红
//	  （★ 归档后块不再被改写、★ 但旧块的**同族读数**口径各不相同 ★）
//	  ⇒ ★ ⇒ ★ **落门即红的门 = 制造假绿** ★★
//
// ★ ★★ **口径纪律**：★ 本门只判**当前这两份文件里能重算的读数** ★
//   ⇒ ★ **不猜、不外推、不拿历史当基准** ★
//   ⇒ ★ **量具量的是「声称」与「实测」之间的差** ★ ⇒ ★ **差非零即红** ★

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const (
	// agentsLNCMdFile ＝ 台账主档（★ 每次请求都整体注入 ⇒ 体积敏感 ★）。
	agentsLNCMdFile = "AGENTS.md"
	// agentsLNCArcFile ＝ 台账归档档（★ 不进请求上下文 ⇒ 体积不敏感 ★）。
	agentsLNCArcFile = "AGENTS-archive-20261031.md"
)

// agentsLNCHeadRE 匹配台账里的轮块段头（★ 与 R5／R6／R7／轮次完整性门同款形态 ★）。
var agentsLNCHeadRE = regexp.MustCompile(`^>\s*[★\s]*\*\*[★\s]*(L\d+)[（(★]`)

// agentsLNCHashRE 匹配「反引号包裹的 7–12 位十六进制串」⇒ ★ **就是台账里说的「哈希」★**。
var agentsLNCHashRE = regexp.MustCompile("`([0-9a-f]{7,12})`")

// agentsLNCTokenRE 是**令牌流**：★ 一行里交替出现「指代」与「计数声称」★。
//
// ★ 形态 A（★ 块 ②／③ 里最常见 ★）：
//
//	`L677 块内反引号 7–12 位哈希 53 个／去重 38 个`
//
// ★ 形态 B（★ 同一行里出现第二次时 ★）：
//
//	`L679 块内 54 个／去重 40 个`（★ 「反引号 7–12 位哈希」这截可省 ★）
//
// ★ ⇒ ★ **一条正则同时吃两种形态** ★ ⇒ ★ **不因书写差异漏判** ★
var agentsLNCTokenRE = regexp.MustCompile(
	`(L\d+)\s*块` + // ★ 指代：★ 「L### 块」★
		`|(?:块内)?(?:反引号\s*7[–\-—]12\s*位哈希)?\s*(\d+)\s*个／去重\s*(\d+)\s*个`)

// agentsLNCPtrRE 匹配块 ② 的指针行区间声称：★ `指针行 718–747（30 个，各 168B：…）` ★。
//
// ★ ★★ **注意：不要求右括号紧跟 ★**：★★
//
//	★ 实测（★ 本轮 ★）：★ 区间形态的右括号**离「各 168B」很远**（★ 后面还跟着
//	  一长串「L625／L421／L627／…」的枚举 ★）⇒ ★ **若正则要求「各 168B）」**
//	  ⇒ ★ **一条都匹配不到 ⇒ ★ 门会【空转恒绿】** ★（★ 这就是**假绿** ★）
//	★ ⇒ ★ 本正则**只匹配到「各 N B」为止** ★ ⇒ ★ **右括号可有可无 ★**
//
// ★ ⇒ ★ ★★ **教训**：★ 写门时**必须先量真实文本形态**、★ 再写正则 ★
//
//	⇒ ★ **正则匹配不到 = 门空转 = 假绿** ★ ⇒ ★ 所以下面另配一条
//	★ **「本轮必须真的判到了至少一条」** 的自检（★ 见 C2 的命中数断言 ★）。
var agentsLNCPtrRE = regexp.MustCompile(`指针行\s*(\d+)[–\-—](\d+)（(\d+)\s*个，各\s*(\d+)B`)

// agentsLNCSinglePtrRE 匹配**单指针**形态：★ `指针行 737、168B＋1` ★。
//
// ★ 语义：★ 那一行的**正文字节数**＝168（★ 「＋1」＝**换行符** ★
//
//	⇒ ★ 实测：★ 行 737 正文 168B、★ 含换行 169B ★ ⇒ ★ **「168B＋1」自洽** ★
var agentsLNCSinglePtrRE = regexp.MustCompile(`指针行\s*(\d+)、(\d+)B＋1`)

// agentsLNCPtrEnumRE 匹配**区间形态后面的块号枚举**：★ `：L625／L421／L627／…` ★。
//
// ★ ★★ **为什么必须有它（★ 本轮的关键发现 ★）**：★★
//
//	★ **实测**：★ 指针行区间声称里的「N 个」与「各 168B」**两条都成立**时、
//	  **区间仍可能指向错的那一批行**（★ 因为指针行会随归档轮次整体前移 ★）★
//	★ ★★ **历史事实（★ 本轮实测 ★）**：★★
//
//	★ L663 落笔时（`f6b9024d06`）声称「指针行 709–727（19 个）」★
//	  ⇒ ★ **19 个 / 各 168B 两条都成立**（★ 所以**只判这两条抓不到它** ★）★
//	  ⇒ ★ 但**枚举的那 19 个块号**（★ L625／L421／L627／…／L659 ★）
//	    **与该区间实际内容**（★ L612／L613／…／L641 ★）**对不上** ★
//	  ⇒ ★ ⇒ ★ **真正的判据是「枚举的块号序列 == 区间实际内容的块号序列」** ★
//	  ⇒ ★ ★★ **而这正是本轮 `e6c6314c57` 那笔修正做的事**（★ 709–727 ⇒ 718–736 ★）
var agentsLNCPtrEnumRE = regexp.MustCompile(`[：:](L\d+[／/、](?:L\d+[／/、]?)*)`)

// agentsLNCPtrRowRE 匹配一行【归档指针】行里被指向的块号。
var agentsLNCPtrRowRE = regexp.MustCompile(`^> 【归档指针】(L\d+) 块`)

// agentsLNCPtrPrefix ＝ 归档指针行的行首模板（★ 逐字匹配 ★）。
const agentsLNCPtrPrefix = "> 【归档指针】"

// agentsLNCBlock 是一个轮块的实测内容（★ 全部行 ★）。
type agentsLNCBlock struct {
	Label string
	Lines []string
}

// agentsLNCExtractBlocks 从一份台账文本里抽出全部轮块（★ 段头 → 下一个段头 ★）。
func agentsLNCExtractBlocks(text string) map[string]*agentsLNCBlock {
	out := map[string]*agentsLNCBlock{}
	label := ""
	blk := (*agentsLNCBlock)(nil)
	for _, l := range strings.Split(text, "\n") {
		if m := agentsLNCHeadRE.FindStringSubmatch(l); m != nil {
			label = "L" + m[1][1:]
			blk = &agentsLNCBlock{Label: label}
			out[label] = blk
			continue
		}
		if blk == nil {
			continue
		}
		blk.Lines = append(blk.Lines, l)
	}
	return out
}

// agentsLNCLoadBlocks 读主档 ∪ 归档档 ⇒ ★ 同号取**主档优先** ★
// （★ 归档是主档的逐字搬运 ⇒ 两者等价 ★；★ 主档优先只为少一次文件读 ★）。
func agentsLNCLoadBlocks(t *testing.T) map[string]*agentsLNCBlock {
	t.Helper()
	root := agentsLNCRepoRoot(t)
	merged := map[string]*agentsLNCBlock{}
	for _, rel := range []string{agentsLNCMdFile, agentsLNCArcFile} {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("读 %s 失败：%v", rel, err)
		}
		for k, v := range agentsLNCExtractBlocks(string(raw)) {
			if _, ok := merged[k]; !ok {
				merged[k] = v
			}
		}
	}
	if len(merged) == 0 {
		t.Fatal("★ 主档 ∪ 归档档里一个轮块都没有 ⇒ 量具空转 ⇒ 恒绿")
	}
	return merged
}

func agentsLNCRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// agentsLNCCountHashes 数一个块里「反引号包裹的 7–12 位十六进制串」的总数与去重数。
func agentsLNCCountHashes(blk *agentsLNCBlock) (int, int) {
	seen := map[string]bool{}
	total := 0
	for _, l := range blk.Lines {
		for _, m := range agentsLNCHashRE.FindAllStringSubmatch(l, -1) {
			total++
			seen[m[1]] = true
		}
	}
	return total, len(seen)
}

// agentsLNCJudgeHashClaims —— C1：★ 逐块核对「块 ③ 的哈希计数声称」★。
//
// ★ 返回违例描述；★ 空切片 ＝ 全绿 ★。
func agentsLNCJudgeHashClaims(blocks map[string]*agentsLNCBlock) []string {
	var bad []string
	labels := make([]string, 0, len(blocks))
	for k := range blocks {
		labels = append(labels, k)
	}
	sort.Slice(labels, func(i, j int) bool {
		return agentsLNCNum(labels[i]) < agentsLNCNum(labels[j])
	})
	for _, L := range labels {
		blk := blocks[L]
		for _, line := range blk.Lines {
			// ★ 令牌流：★ 「指代」⇒ ★ 记住它；★ 「计数声称」⇒ ★ 配上前一个指代 ★。
			pending := ""
			for _, m := range agentsLNCTokenRE.FindAllStringSubmatch(line, -1) {
				if m[1] != "" {
					pending = m[1]
					continue
				}
				if pending == "" {
					continue // ★ 没有指代 ⇒ 判不了 ⇒ 不报（★ 不猜 ★）
				}
				ref, ok := blocks[pending]
				if !ok {
					pending = ""
					continue
				}
				wantTotal, wantUniq := atoiSafe(m[2]), atoiSafe(m[3])
				gotTotal, gotUniq := agentsLNCCountHashes(ref)
				if gotTotal != wantTotal || gotUniq != wantUniq {
					bad = append(bad, fmt.Sprintf(
						"★ 轮块 %s 的 ③ 段声称「%s 块内哈希 %d 个／去重 %d 个」★ "+
							"⇒ ★ 但**实测**是 %d 个／去重 %d 个 ⇒ ⇒ ⇒ "+
							"★ **数值读数与事实不符** ⇒ ★ 修法：重算该块内的哈希计数并改写声称"+
							"（★ 同时同步 baseline 行与块 sha ★）★",
						L, pending, wantTotal, wantUniq, gotTotal, gotUniq))
				}
				pending = ""
			}
		}
	}
	return bad
}

// agentsLNCJudgePointerClaims —— C2：★ 核对「块 ② 的指针行区间声称」★。
//
// ★ 只判**主档**里**轮号最大**的那个块（★ 即当前活跃块 ★）★
// ⇒ ★ 理由：★ 已归档的旧块记的是**它那一轮当时**的指针行区间，
//
//	而**指针行会随每一轮归档而整体前移** ⇒ ★ 拿旧块的主档行号去对
//	**今天的**主档 ⇒ ★ **必然不符、且与对错无关** ⇒ ★ **不判** ★
//	⇒ ★ **只判活跃块 ⇒ 判的是「这一轮写下的读数对不对」★** ⇒ ★ 零假红 ★
func agentsLNCJudgePointerClaims(t *testing.T, blocks map[string]*agentsLNCBlock) []string {
	t.Helper()
	root := agentsLNCRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, agentsLNCMdFile))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", agentsLNCMdFile, err)
	}
	mdLines := strings.Split(string(raw), "\n")

	// ★ 活跃块 ＝ 主档里**轮号最大**的块 ★。
	active := ""
	for k := range blocks {
		if active == "" || agentsLNCNum(k) > agentsLNCNum(active) {
			active = k
		}
	}
	blk, ok := blocks[active]
	if !ok {
		return nil
	}
	var bad []string
	hitRange, hitSingle := 0, 0
	for _, line := range blk.Lines {
		for _, m := range agentsLNCPtrRE.FindAllStringSubmatch(line, -1) {
			hitRange++
			from, to := atoiSafe(m[1]), atoiSafe(m[2])
			wantN, wantBytes := atoiSafe(m[3]), atoiSafe(m[4])
			if from < 1 || to > len(mdLines) || from > to {
				bad = append(bad, fmt.Sprintf(
					"★ 活跃轮块 %s 声称指针行 %d–%d ⇒ ★ 但主档只有 %d 行 ⇒ ⇒ ⇒ "+
						"★ **区间越界** ⇒ ★ 修法：重算指针行区间★", active, from, to, len(mdLines)))
				continue
			}
			seg := mdLines[from-1 : to]
			ptr := 0
			for _, l := range seg {
				if strings.HasPrefix(l, agentsLNCPtrPrefix) {
					ptr++
				}
			}
			if ptr != wantN {
				bad = append(bad, fmt.Sprintf(
					"★ 活跃轮块 %s 声称指针行 %d–%d（**%d** 个）★ ⇒ ★ 但该区间里实测只有 "+
						"**%d** 条【归档指针】行 ⇒ ⇒ ⇒ ★ **指针行条数声称与事实不符** ⇒ "+
						"★ 修法：重算区间与条数★", active, from, to, wantN, ptr))
			}
			for i, l := range seg {
				if n := len(l); n != wantBytes {
					bad = append(bad, fmt.Sprintf(
						"★ 活跃轮块 %s 声称指针行 %d–%d 各 %dB ★ ⇒ ★ 但第 %d 行实测 %dB ⇒ ⇒ ⇒ "+
							"★ **指针行字节数声称与事实不符** ⇒ ★ 修法：重算该区间各行字节数★",
						active, from, to, wantBytes, from+i, n))
					break // ★ 同区间只报第一处（★ 不刷屏 ★）
				}
			}
			// ★ ★★ **枚举一致性（★ 抓 L663 号那笔修正的核心判据 ★）★★：
			//   ★ 声称的区间后面会跟着**一串被指向的块号**（★ `：L625／L421／…` ★）
			//   ⇒ ★ **那串块号必须与区间实际内容逐个相同** ★
			//   ⇒ ★ ★★ **为什么这条不可省**：★ 「N 个」「各 168B」两条都成立时、
			//     ★ **区间仍可能指向错的那一批行**（★ 指针行会整体前移 ★）★
			//   ⇒ ★ ⇒ ★ **只有「枚举 == 实况」才真正锁住「指的是哪几行」** ★
			enum := agentsLNCPtrEnumRE.FindStringSubmatch(line)
			if enum == nil {
				continue
			}
			want := []string{}
			for _, s := range strings.FieldsFunc(enum[1], func(r rune) bool {
				return r == '／' || r == '/' || r == '、'
			}) {
				if s != "" {
					want = append(want, s)
				}
			}
			got := []string{}
			for _, l := range seg {
				if m := agentsLNCPtrRowRE.FindStringSubmatch(l); m != nil {
					got = append(got, m[1])
				}
			}
			if len(want) == 0 {
				continue
			}
			if !agentsLNCEqualSeq(want, got) {
				bad = append(bad, fmt.Sprintf(
					"★ 活跃轮块 %s 声称指针行 %d–%d 指向 %d 个块（★ %s ★）★ ⇒ ★ "+
						"★ 但该区间实际指向的是（★ %s ★）⇒ ⇒ ⇒ "+
						"★ **指针行区间与它枚举的块号对不上**（★ 区间指向了错的那一批行 ★）⇒ "+
						"★ 修法：重算区间起止，使区间内容与枚举逐个相同★",
					active, from, to, len(want),
					strings.Join(want, "／"), strings.Join(got, "／")))
			}
		}
		// ★ 单指针形态：★ `指针行 737、168B＋1` ⇒ ★ 那一行正文须正好 168B ★。
		for _, m := range agentsLNCSinglePtrRE.FindAllStringSubmatch(line, -1) {
			hitSingle++
			ln, wantBytes := atoiSafe(m[1]), atoiSafe(m[2])
			if ln < 1 || ln > len(mdLines) {
				bad = append(bad, fmt.Sprintf(
					"★ 活跃轮块 %s 声称单指针行 %d ⇒ ★ 但主档只有 %d 行 ⇒ ⇒ ⇒ "+
						"★ **行号越界** ⇒ ★ 修法：重算该指针行号★", active, ln, len(mdLines)))
				continue
			}
			if n := len(mdLines[ln-1]); n != wantBytes {
				bad = append(bad, fmt.Sprintf(
					"★ 活跃轮块 %s 声称指针行 %d 正文 %dB（＋1 换行）★ ⇒ ★ 但实测正文 %dB ⇒ ⇒ ⇒ "+
						"★ **单指针字节数声称与事实不符** ⇒ ★ 修法：重算该行字节数★",
					active, ln, wantBytes, n))
			}
		}
	}
	// ★ ★★ **防空转（★ 防假绿 ★）★★：★ 本轮**必须真的判到了至少一条声称** ★
	//   ⇒ ★ 否则「正则没匹配上」会被读成「全对」⇒ ★ **那就是假绿** ★
	//   ⇒ ★ ⇒ ★ **命中数为 0 ⇒ ★ 直接红** ★
	if hitRange == 0 && hitSingle == 0 {
		bad = append(bad, fmt.Sprintf(
			"★ 活跃轮块 %s 里**一条指针行区间／单指针声称都没匹配上** ⇒ ⇒ ⇒ "+
				"★ **本门判据空转 = 恒绿 = 假绿** ⇒ ★ 修法：核对台账里指针行声称的真实形态、"+
				"★ 把正则对齐（★ 形态变了就得改正则、★ 不能让门悄悄失效 ★）★", active))
	}
	t.Logf("★ 活跃轮块 %s：指针行区间声称命中 %d 条、单指针声称命中 %d 条 ★",
		active, hitRange, hitSingle)
	return bad
}

// agentsLNCEqualSeq 比对两个块号序列是否**逐个相同**（★ 顺序也算 ★）。
func agentsLNCEqualSeq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// agentsLNCNum 从「L###」里取出轮号（★ 解析失败返回 0 ★）。
//
// ★ ★★ **注意：★ 必须先剥掉 "L" 前缀 ★**：★★
//
//	★ ★★ 若不剥 ⇒ ★ 「L」不是数字字符 ⇒ ★ **每个标签都返回 0** ★
//	  ⇒ ★ 「取轮号最大的块」会退化成「取 map 遍历顺序第一个」★
//	  ⇒ ★ ★★ **而 map 遍历顺序是随机的** ⇒ ★ **活跃块每次运行都可能不是同一个** ★
//	  ⇒ ★ ★★ **而且这会让「指针行区间」判据随机地判到不同块** ★
//	  ⇒ ★ ⇒ ★ **这类「静默随机」是门最危险的失效形态** ★（★ 绿的时候是假的 ★）★★
func agentsLNCNum(label string) int {
	s := strings.TrimPrefix(label, "L")
	if s == "" {
		return 0
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// atoiSafe 解析整数（★ 失败返回 -1 ★ ⇒ ★ 一定与实测不等 ⇒ 判红 ★）。
func atoiSafe(s string) int {
	if s == "" {
		return -1
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return -1
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// TestAgentsMdLedgerNumericHashClaims —— C1：★ 台账块 ③ 的哈希计数声称必须与实测一致 ★。
func TestAgentsMdLedgerNumericHashClaims(t *testing.T) {
	blocks := agentsLNCLoadBlocks(t)
	if violations := agentsLNCJudgeHashClaims(blocks); len(violations) > 0 {
		for _, v := range violations {
			t.Errorf("%s", v)
		}
		t.Fatalf("★ 台账数值读数判据有 %d 处违例（★ 哈希计数声称 ≠ 实测 ★）", len(violations))
	}
	t.Logf("★ 实测轮块 %d 个 ⇒ 哈希计数声称全对 ★", len(blocks))
}

// TestAgentsMdLedgerNumericPointerClaims —— C2：★ 活跃块的指针行区间声称必须与实测一致 ★。
func TestAgentsMdLedgerNumericPointerClaims(t *testing.T) {
	blocks := agentsLNCLoadBlocks(t)
	if violations := agentsLNCJudgePointerClaims(t, blocks); len(violations) > 0 {
		for _, v := range violations {
			t.Errorf("%s", v)
		}
		t.Fatalf("★ 台账数值读数判据有 %d 处违例（★ 指针行区间声称 ≠ 实测 ★）", len(violations))
	}
	t.Logf("★ 活跃块指针行区间声称与实测一致 ★")
}

// TestAgentsMdLedgerNumericClaimsHasTeeth —— C3：★ 负控有牙 ★。
//
// ★ 臂 A：★ 破坏 C1 的目标（★ 改一个块的哈希计数声称 ★）⇒ ★ C1 当场红 ★
// ★ 臂 B：★ 破坏 C2 的目标（★ 改活跃块的指针行区间声称 ★）⇒ ★ C2 当场红 ★
//
// ★ ★★ **为什么这两个臂必须分开**：★★
//
//	★ C1 与 C2 的**目标对象不同**（★ C1 看的是**块内哈希个数**、★
//	  C2 看的是**主档行区间与字节数** ★）⇒ ★ 若把两个破坏放一起、
//	  ★ **只红一个判据** ⇒ ★ 另一个判据就**没验过** ★
//	★ ⇒ ★ ★★ **缺一个臂就等于那条判据没验过** ★★
func TestAgentsMdLedgerNumericClaimsHasTeeth(t *testing.T) {
	blocks := agentsLNCLoadBlocks(t)

	// ★ 基线绿（★ 证明后面的红不是因为别的毛病 ★）。
	if v := agentsLNCJudgeHashClaims(blocks); len(v) != 0 {
		t.Fatalf("★ 基线就不绿（★ %d 处 ★）⇒ 靶子选错了：%v", len(v), v)
	}
	if v := agentsLNCJudgePointerClaims(t, blocks); len(v) != 0 {
		t.Fatalf("★ 基线就不绿（★ %d 处 ★）⇒ 靶子选错了：%v", len(v), v)
	}

	// ★ 臂 A：★ 把某个块的哈希计数声称改坏（★ ＋1 个数 ★）★。
	mutated := map[string]*agentsLNCBlock{}
	for k, v := range blocks {
		cp := &agentsLNCBlock{Label: v.Label, Lines: append([]string{}, v.Lines...)}
		mutated[k] = cp
	}
	hit := false
	for _, blk := range mutated {
		for i, line := range blk.Lines {
			if !strings.Contains(line, "个／去重") {
				continue
			}
			blk.Lines[i] = agentsLNCRewriteFirstCount(line, "999999")
			hit = true
			break
		}
		if hit {
			break
		}
	}
	if !hit {
		// ★ ★★ **负控无素材 ⇒ 直接红**（★ 不可 Skip：★ Skip = 负控没跑 ★）★★
		t.Fatal("★ 臂 A：★ 台账里没找到「… 个／去重 … 个」形态的计数声称 ★ " +
			"⇒ ⇒ ⇒ ★ **负控无素材 = 本条判据没验过** ⇒ ★ 修法：核对台账里计数声称的真实形态 ★")
	}
	if v := agentsLNCJudgeHashClaims(mutated); len(v) == 0 {
		t.Fatal("★ 臂 A：★ 把哈希计数声称改坏了 ⇒ ★ C1 **当场红**（★ 负控必须有牙 ★）")
	} else {
		t.Logf("★ 臂 A ✅：C1 如期红（%s）", v[0])
	}

	// ★ 臂 B：★ 把活跃块的指针行区间声称改坏（★ 起止各偏移 1 ⇒ 区间条数必变 ★）★。
	active := ""
	for k := range blocks {
		if active == "" || agentsLNCNum(k) > agentsLNCNum(active) {
			active = k
		}
	}
	mutated2 := map[string]*agentsLNCBlock{}
	for k, v := range blocks {
		cp := &agentsLNCBlock{Label: v.Label, Lines: append([]string{}, v.Lines...)}
		mutated2[k] = cp
	}
	hitB := false
	for i, line := range mutated2[active].Lines {
		if m := agentsLNCPtrRE.FindStringSubmatch(line); m != nil {
			from, to := atoiSafe(m[1]), atoiSafe(m[2])
			// ★ 把区间**末尾 +1** ⇒ ★ 区间多含一行 ⇒ ★ 条数必变 ⇒ ★ C2 必红 ★
			mutated2[active].Lines[i] = strings.Replace(line, m[0],
				fmt.Sprintf("指针行 %d–%d（%d 个，各 %dB", from, to+1, atoiSafe(m[3]), atoiSafe(m[4])), 1)
			hitB = true
			break
		}
	}
	if !hitB {
		// ★ ★★ **不能因为「没找到素材」就悄悄跳过** ★★：★ 那等于**负控没跑** ★
		//   ⇒ ★ 而负控是「这条判据验没验过」的**唯一证据** ★
		//   ⇒ ★ ⇒ ★ **找不到素材 ⇒ 直接红** ★（★ 宁可红、★ 不可假绿 ★）
		t.Fatal("★ 臂 B：★ 活跃块里没找到「指针行 A–B（N 个，各 NB）」形态的声称 ★ " +
			"⇒ ⇒ ⇒ ★ **负控无素材 = 本条判据没验过** ⇒ ★ 修法：核对台账里指针行声称的真实形态 ★")
	}
	if v := agentsLNCJudgePointerClaims(t, mutated2); len(v) == 0 {
		t.Fatal("★ 臂 B：★ 把指针行区间声称改坏了 ⇒ ★ C2 **当场红**（★ 负控必须有牙 ★）")
	} else {
		t.Logf("★ 臂 B ✅：C2 如期红（%s）", v[0])
	}
}

// agentsLNCRewriteFirstCount 把一行里**第一个**「N 个／去重 M 个」计数换成新值。
func agentsLNCRewriteFirstCount(line, newN string) string {
	re := regexp.MustCompile(`(\d+)\s*个／去重`)
	m := re.FindStringSubmatchIndex(line)
	if m == nil {
		return line
	}
	return line[:m[2]] + newN + line[m[2]:]
}
