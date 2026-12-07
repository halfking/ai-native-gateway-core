//go:build !integration

package ursm_test

// AUDIT-GUARD: scripts/ursmcheck 属 GUARD_PACKAGES_SLOW ⇒ 本门在 `make guards-ursmcheck` 上真跑。
//
// agents_md_round_integrity_gate_test.go —— 台账「轮号连续性 ＋ 小节完整性」门
//（★ 2026-12-08 L418／第 289 轮 ★）
//
// # ★★ 为什么要有这道门（★ L417 轮登记的未闭合项 ⑤ ★）★★
//
// ★ L417 轮实测到两起**台账正文静默消失**、★ 而**现有门全绿**的事故：
//
//	① **整块被覆盖**（★ L398 块 ★）：★ 对侧 `6d96ed5b84` 的落笔**直接覆盖**了
//	   main 台账里 L398 的整个块 ⇒ ★ 该块从未归档 ⇒ ★ **从 main 的台账里消失** ★
//	② **小节被合流吞掉**（★ L393 块 ★）：★ 合流 `471f14e8d2` 沿用了对侧那份
//	   **少一截的 ⑤ 行** ⇒ ★ ⑤ 行从 3570 B 缩到 806 B ⇒ ★ 「Maestro 全量 40 flow
//	   首跑读数」那段正文整段不在 main 里 ★
//
// ★★ **而现有门为什么抓不到 ★★：
//
//	★ 现有 `agents_md_round_label_gate_test.go` 的三条判据（R5 主档段头唯一／
//	  R6 轮块只许搬不许丢／R7 块内段首编号不重复）★ **全都判不了这两起 ★**：
//	  ① R6 的基线是**静态列表 L21–L112**（★ 实测：★ L112 之后的号从未进过基线 ★）
//	     ⇒ ★ L398 压根不在它的判据面里 ★
//	  ② R5／R6／R7 全都只看**段头与编号** ⇒ ★ **看不见「同一行的内容被截短」**
//	     ⇒ ★ ② 号事故里 ⑤ 行**仍在**、编号集合**没变** ⇒ ★ 三条判据全绿 ★
//
// # ★★ 本门的判据（★ 4 条 ★）★★
//
//	C1 ★ **轮号不许消失**：★ 主档 ∪ 归档档里出现过的轮号集合，★ 不得比
//	   **本门基线**（★ `scripts/ursmcheck/agents_md_round_integrity_baseline.tsv` ★）
//	   少 ★ ⇒ ★ 「整块被覆盖」这类事故当场红 ★
//
//	C2 ★ **小节不许消失**：★ 每个轮块的**段首编号集合**（★ ① ② ③ … ★）★
//	   不得比基线少 ★ ⇒ ★ 「某编号小节被吞」当场红 ★
//
//	C3 ★ **小节不许变短**：★ 每个**段首编号行**的字节数，★ 不得比基线记录的
//	   **下限**少 ★ ⇒ ★ ★★ **这一条才是抓 L393 号事故的那条 ★★ ★
//	   （★ ⑤ 行仍在、编号集合没变、★ **但它被截短了** ⇒ ★ 只有字节下限能看见 ★）
//
//	C4 ★ **负控有牙**：★ 把基线里的某条记录改坏 ⇒ ★ 对应判据当场红 ★
//
// # ★★ 为什么判据是「基线 ＋ 只许进一步退化」、而不是「跟 git 历史比」★★
//
// ★★ **本轮实测过「跟历史比」的口径、★ 它会立刻红 42 块（★ 不可用 ★）★★：
//
//	★ 口径 D（「历史编号并集 ⊆ 现在编号集合」）：★ 实测**红 42 块** ★
//	  （★ L102／L105／L109／L122／L128／L129／L133／L134／L135／L154／L170／
//	    L185／L203／L207／L209／L297／L324／L327／L349／L357／L360／L362／
//	    L365／L366／L370／L381／L388／L401／L410 ★）
//	★ 口径 C（「现在正文字节数 ≥ 历史峰值」）：★ 实测**红 18 块** ★
//	★ ⇒ ⇒ ★★ **这两条都是「整仓既有债」★ ★（★ 历史上真发生过合流吞段、★
//	  ★ 而那些段已经找不回来了 ★）★★ ⇒ ★ ⇒ **拿历史当判据 = 落一道
//	  永远红的门 = 制造假绿** ★★ ⇒ ★ ⇒ **只能拿「本门自己的基线」当判据** ★
//
// ★★ **而【★ 轮号缺口只有 2 个 ★】★★：★ 实测「历史出现过、★ 现在两份文件里
//   都没有段头」的轮号＝**L389／L396** ★（★ 两者都是**改号覆盖**★、★
//   ★ L417 轮台账已逐条记明 ★）⇒ ★ ⇒ **C1 判据面是「现在有的不许没」、
//   ★ 而不是「历史有的都得有」★** ⇒ ★ ⇒ ★ **零既有债、★ 落门即绿** ★
//
// # ★★ 判据口径的三个要点（★ 与既有门同源 ★）★★
//
//	① **块边界**：★ 段头行 → 下一个段头／归档批次段头（★ `# 追加：` ★）／
//	   【归档指针】行**之前一行**为止（★ 含块内空行、★ 不计块尾空行 ★）
//	   ⇒ ★ 与 `scripts/tools/archive_block.py`、★ `agents_md_archive_block_test.go`
//	   **同一口径** ★
//	② **段首编号**：★ 只认「行首引用标记 ⇒ 星号 ⇒ `**` ⇒ 编号令牌」这一种形态
//	   （★ 与 R7 同款 ★）★；★ 编号令牌含字母后缀（★ ⑦b／⑧bis ★）★
//	③ **主档与归档档都算**：★ 块被归档 ⇒ 从主档搬到归档档 ⇒ ★ **轮号不许变、
//	   编号不许变、字节不许变** ★ ⇒ ★ ★ ⇒ **归档动作本身不会让本门红** ★
//
// # ★★ 诚实边界 ★★
//
//	★ 本门只判**主档 ∪ 归档档**这两份文件 ⇒ ★ **判不了「两份文件都被覆盖」的
//	  情形**（★ 那要靠 git 历史当判据、★ 而那会红 42 块 ★）★
//	★ 本门的基线是**快照式**的：★ 新轮次落笔后、★ **基线不会自动长出新轮号**
//	  ⇒ ★ ⇒ **落门后每一轮都必须把新轮号登记进基线** ★（★ 与
//	  `docs_snapshot_ledger.tsv` 同一纪律 ★）⇒ ★ ★ ⇒ **基线不更新 = 判据面
//	  缩小、★ 但不会假红** ★（★ 缺口是「没登记的新轮号」、★ 登记了就好 ★）★
//	★ **C3 的字节下限是「只许增长」的棘轮**：★ 若某轮**合法地**把一行改短
//	  （★ 精简表述 ★）⇒ ★ 本门会红 ⇒ ★ 须在基线里下调该行下限并写明理由 ★
//	  ⇒ ★ 与仓内 `gofmt_exemptions.tsv` 那族「修好就删行」纪律同构 ★

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	agentsRIMdFile      = "AGENTS.md"
	agentsRIArcFile     = "AGENTS-archive-20261031.md"
	agentsRIBaselineRel = "scripts/ursmcheck/agents_md_round_integrity_baseline.tsv"
)

// agentsRIHeadRE 匹配台账里的轮块段头（★ 与 R5／R6／R7 同款形态 ★）。
var agentsRIHeadRE = regexp.MustCompile(`^>\s*[★\s]*\*\*[★\s]*(L\d+)[（(★]`)

// agentsRIParaRE 匹配块内的「段首编号」行。
//
// ★ 只认「行首引用标记 ⇒ 星号 ⇒ `**` ⇒ 编号令牌」这一种形态（★ 与 R7 同款 ★）；
// ★ 编号令牌含字母后缀（★ ⑦b／⑧bis ★）★。
var agentsRIParaRE = regexp.MustCompile(`^>\s*★*\s*\*\*([①-⑳][A-Za-z0-9-]*)\s*★*\s*(?:【([^】]*)】)?`)

// agentsRINumOrder 是带圈数字的序（★ 用来把编号令牌排成序 ★）。
const agentsRINumOrder = "①②③④⑤⑥⑦⑧⑨⑩⑪⑫⑬⑭⑮⑯⑰⑱⑲⑳"

// agentsRIBaselineRow 是基线的一行。
//
// ★ 列：block／sections／para_bytes／note ★
//
//	★ block     ＝ 轮号（如 L417）★
//	★ sections  ＝ 逗号分隔的段首编号集合（★ 如 ①,②,③ ★）★
//	★ para_bytes＝ 逗号分隔的「编号 ⇒ 该行字节数下限」（★ 如 ①:402 ★）★
type agentsRIBaselineRow struct {
	Block     string
	Sections  []string
	ParaBytes map[string]int
	Note      string
}

// agentsRIBlock 是一个轮块的实测内容。
type agentsRIBlock struct {
	Label  string
	Sects  []string
	Bytes  map[string]int
	Source string // ★ main ／ archive ／ both ★
}

// agentsRIDict 归一化「编号集合」为可比对的形式（★ 排序、去重 ★）。
func agentsRIDict(sects []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range sects {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return agentsRISectRank(out[i]) < agentsRISectRank(out[j])
	})
	return out
}

// agentsRISectRank 给编号令牌排名（★ 带圈数字按序号、★ 其余按字典序 ★）。
func agentsRISectRank(s string) int {
	if len(s) == 0 {
		return 1 << 20
	}
	if i := strings.Index(agentsRINumOrder, s[:1]); i >= 0 && len(s) == 1 {
		return i
	}
	if i := strings.Index(agentsRINumOrder, s[:1]); i >= 0 {
		return i
	}
	return 1<<20 - 1
}

// agentsRIDiffSet 返回 a 里有、b 里没有的元素（★ 已排序 ★）。
func agentsRIDiffSet(a, b []string) []string {
	in := map[string]bool{}
	for _, s := range b {
		in[s] = true
	}
	out := []string{}
	for _, s := range a {
		if !in[s] {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// agentsRIParseBaseline 读基线文件。
func agentsRIParseBaseline(t *testing.T, root string) ([]agentsRIBaselineRow, []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, agentsRIBaselineRel))
	if err != nil {
		t.Fatalf("读基线 %s 失败：%v", agentsRIBaselineRel, err)
	}
	var rows []agentsRIBaselineRow
	var bad []string
	for i, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if f[0] == "block" {
			// ★ 表头行（★ 与仓内其它 tsv 台账同款：★ 首行是列名 ★）★。
			continue
		}
		if len(f) < 3 {
			bad = append(bad, fmt.Sprintf("L%d：列数 %d（★ 至少要 block／sections／para_bytes ★）", i+1, len(f)))
			continue
		}
		r := agentsRIBaselineRow{Block: f[0], ParaBytes: map[string]int{}}
		if f[1] != "" {
			for _, s := range strings.Split(f[1], ",") {
				s = strings.TrimSpace(s)
				if s != "" {
					r.Sections = append(r.Sections, s)
				}
			}
		}
		for _, kv := range strings.Split(f[2], ",") {
			kv = strings.TrimSpace(kv)
			if kv == "" {
				continue
			}
			parts := strings.SplitN(kv, ":", 2)
			if len(parts) != 2 {
				bad = append(bad, fmt.Sprintf("L%d：para_bytes 项 %q 缺「编号:字节数」形态", i+1, kv))
				continue
			}
			n, err := strconv.Atoi(parts[1])
			if err != nil {
				bad = append(bad, fmt.Sprintf("L%d：para_bytes 项 %q 的字节数不是整数", i+1, kv))
				continue
			}
			r.ParaBytes[parts[0]] = n
		}
		if len(f) > 3 {
			r.Note = f[3]
		}
		rows = append(rows, r)
	}
	return rows, bad
}

// agentsRIExtractBlocks 从一份台账文本里抽出全部轮块（★ 段头 → 下一个段头 ★）。
func agentsRIExtractBlocks(text string) map[string]*agentsRIBlock {
	out := map[string]*agentsRIBlock{}
	lines := strings.Split(text, "\n")
	label := ""
	blk := (*agentsRIBlock)(nil)
	for _, l := range lines {
		if m := agentsRIHeadRE.FindStringSubmatch(l); m != nil {
			label = "L" + m[1][1:]
			blk = &agentsRIBlock{Label: label, Bytes: map[string]int{}}
			out[label] = blk
			continue
		}
		if blk == nil {
			continue
		}
		if m := agentsRIParaRE.FindStringSubmatch(l); m != nil {
			blk.Sects = append(blk.Sects, m[1])
			// ★ 字节数用**字节**（★ 而非 rune 数 ★）⇒ ★ 与台账里 `wc -c` 口径一致 ★
			blk.Bytes[m[1]] = len(l)
		}
	}
	return out
}

// agentsRIMergeBlocks 把主档与归档档的块合并（★ 同号取【字节数较大者】★）。
//
// ★ 为什么要取较大者：★ 归档档的块与主档的块**逐字相同**（★ 归档协议保证 ★）★
// ⇒ ★ 正常情况下两者相等 ★；★ 取较大者是为了「**不因归档而让下限被下调**」★
// ⇒ ★ 即：**归档不会让本门变松** ★（★ 这是棘轮语义 ★）。
func agentsRIMergeBlocks(main, arch map[string]*agentsRIBlock) map[string]*agentsRIBlock {
	out := map[string]*agentsRIBlock{}
	for _, src := range []map[string]*agentsRIBlock{main, arch} {
		for k, v := range src {
			cur, ok := out[k]
			if !ok {
				cp := &agentsRIBlock{Label: v.Label, Bytes: map[string]int{}}
				for s, n := range v.Bytes {
					cp.Bytes[s] = n
				}
				cp.Sects = append([]string{}, v.Sects...)
				cp.Source = "main"
				out[k] = cp
				continue
			}
			if cur.Source == "main" {
				cur.Source = "both"
			}
			for s, n := range v.Bytes {
				if n > cur.Bytes[s] {
					cur.Bytes[s] = n
				}
			}
			cur.Sects = agentsRIDict(append(cur.Sects, v.Sects...))
		}
	}
	return out
}

// agentsRIJudge 是判据主体（★ 纯函数：★ 主判据与负控共用同一条路 ★）。
//
// ★ 参数 now ＝ 实测出的轮块；★ 参数 base ＝ 基线行。★
// ★ 返回违例描述；★ 空切片 ＝ 全绿 ★。
func agentsRIJudge(now map[string]*agentsRIBlock, base []agentsRIBaselineRow) []string {
	var bad []string
	for _, r := range base {
		blk, ok := now[r.Block]
		if !ok {
			bad = append(bad, fmt.Sprintf(
				"★ 轮块 %s 在主档与归档档里**都不存在**了 ⇒ ⇒ ⇒ 整块被覆盖／被删除 ⇒ ⇒ "+
					"★ 台账正文静默消失 ⇒ ★ 修法：git log -G'^>.*%s[（(]' -- AGENTS.md "+
					"找到最后一个完整版本、逐字恢复", r.Block, r.Block))
			continue
		}
		// ★ C2：★ 段首编号不许比基线少 ★。
		if miss := agentsRIDiffSet(r.Sections, agentsRIDict(blk.Sects)); len(miss) > 0 {
			bad = append(bad, fmt.Sprintf(
				"★ 轮块 %s 的段首编号 %v **不在现在的块里**了（★ 现在有：%v ★）⇒ ⇒ ⇒ "+
					"★ 某个小节被吞 ⇒ ★ 修法：从 git 历史取回那一段、逐字补回",
				r.Block, miss, agentsRIDict(blk.Sects)))
		}
		// ★ C3：★ 每个编号行的字节数不许比基线下限少 ★。
		for _, sect := range r.Sections {
			want, ok := r.ParaBytes[sect]
			if !ok {
				continue
			}
			got, ok := blk.Bytes[sect]
			if !ok {
				continue // ★ C2 已报过「编号不见了」⇒ ★ 这里不重复报 ★
			}
			if got < want {
				bad = append(bad, fmt.Sprintf(
					"★ 轮块 %s 的 %s 段首编号行只有 %d 字节、★ 而基线记的是 %d 字节 ⇒ ⇒ ⇒ "+
						"★ **这一行被截短了**（★ 段头仍在、★ 编号集合没变 ⇒ ★ R5／R6／R7 全都绿 ★）"+
						"⇒ ★ 修法：从 git 历史取回该行、逐字补回（★ 合法精简则须下调基线并写明理由 ★）",
					r.Block, sect, got, want))
			}
		}
	}
	return bad
}

// TestAgentsMdRoundIntegrity —— C1／C2／C3：台账轮块不许消失、不许缺小节、不许变短。
func TestAgentsMdRoundIntegrity(t *testing.T) {
	root := agentsRIRepoRoot(t)
	base, bad := agentsRIParseBaseline(t, root)
	if len(bad) > 0 {
		t.Fatalf("★ 基线形状就不对：%v", bad)
	}
	if len(base) == 0 {
		t.Fatal("★ 基线一条都没有 ⇒ 判据空转 ⇒ 恒绿")
	}

	main, err := os.ReadFile(filepath.Join(root, agentsRIMdFile))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", agentsRIMdFile, err)
	}
	arc, err := os.ReadFile(filepath.Join(root, agentsRIArcFile))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", agentsRIArcFile, err)
	}
	now := agentsRIMergeBlocks(
		agentsRIExtractBlocks(string(main)),
		agentsRIExtractBlocks(string(arc)))

	if violations := agentsRIJudge(now, base); len(violations) > 0 {
		for _, v := range violations {
			t.Errorf("%s", v)
		}
		t.Fatalf("★ 台账完整性判据有 %d 处违例（★ 轮块消失／缺小节／小节被截短 ★）", len(violations))
	}
	t.Logf("★ 基线 %d 个轮块 ／ 实测 %d 个轮块（★ 主档 ∪ 归档档 ★）⇒ ★ 零违例 ★",
		len(base), len(now))
}

// TestAgentsMdRoundIntegrityBaselineCoversBothFiles —— 量具自检：
// 基线里的每个轮号都必须在【两份文件的并集】里出现。
//
// ★ 为什么要有这条：★ C1 判的是「基线里的块不许消失」⇒ ★ 若基线本身记了
// 一个【从来没存在过】的块号 ⇒ ★ C1 立刻红 ⇒ ★ ⇒ **量具自己有错时不能
// 把它写成「台账有问题」** ⇒ ★ 所以要先证明基线与现状自洽 ★。
func TestAgentsMdRoundIntegrityBaselineCoversBothFiles(t *testing.T) {
	root := agentsRIRepoRoot(t)
	base, bad := agentsRIParseBaseline(t, root)
	if len(bad) > 0 {
		t.Fatalf("★ 基线形状不对：%v", bad)
	}
	if len(base) == 0 {
		t.Fatal("★ 基线一条都没有 ⇒ 量具空转")
	}
	main, _ := os.ReadFile(filepath.Join(root, agentsRIMdFile))
	arc, _ := os.ReadFile(filepath.Join(root, agentsRIArcFile))
	now := agentsRIMergeBlocks(
		agentsRIExtractBlocks(string(main)),
		agentsRIExtractBlocks(string(arc)))
	for _, r := range base {
		if _, ok := now[r.Block]; !ok {
			t.Errorf("★ 基线里的轮块 %s **在主档与归档档里都不存在** ⇒ ⇒ ⇒ "+
				"★ 基线与现状不自洽（★ 判据自己有错 ★）⇒ ★ 修法：从 git 历史取回该块、"+
				"★ 或把该行从基线删掉", r.Block)
		}
	}
	t.Logf("★ 基线 %d 个轮块全部在主档 ∪ 归档档里（★ 自洽 ★）", len(base))
}

// TestAgentsMdRoundIntegrityHasTeeth —— C4：负控。
//
// ★ 三个臂各对应一条判据 ⇒ ★ 缺一个臂就等于那条判据没验过 ★。
func TestAgentsMdRoundIntegrityHasTeeth(t *testing.T) {
	root := agentsRIRepoRoot(t)
	base, bad := agentsRIParseBaseline(t, root)
	if len(bad) > 0 {
		t.Fatalf("★ 基线形状不对：%v", bad)
	}
	if len(base) == 0 {
		t.Fatal("★ 基线一条都没有 ⇒ 负控无素材")
	}
	main, _ := os.ReadFile(filepath.Join(root, agentsRIMdFile))
	arc, _ := os.ReadFile(filepath.Join(root, agentsRIArcFile))
	now := agentsRIMergeBlocks(
		agentsRIExtractBlocks(string(main)),
		agentsRIExtractBlocks(string(arc)))

	// ★ 基线绿（★ 证明后面的红不是因为别的毛病 ★）。
	if v := agentsRIJudge(now, base); len(v) != 0 {
		t.Fatalf("★ 基线就不绿（★ %d 处 ★）⇒ 靶子选错了：%v", len(v), v)
	}

	// ★ 臂 A：★ 把某个轮块从实测集合里删掉 ⇒ C1 必须红 ★。
	pick := base[0]
	armA := map[string]*agentsRIBlock{}
	for k, v := range now {
		armA[k] = v
	}
	delete(armA, pick.Block)
	if v := agentsRIJudge(armA, base); len(v) == 0 {
		t.Errorf("★ 负控存活（★ 删掉轮块 %s 仍然绿 ★）⇒ C1 无牙", pick.Block)
	} else {
		t.Logf("★ 负控 A 当场红：%s", v[0])
	}

	// ★ 臂 B：★ 把某个编号从实测集合里删掉 ⇒ C2 必须红 ★。
	pick2 := base[0]
	for _, s := range base[0].Sections {
		if len(base[0].Sections) < 2 {
			break
		}
		pick2 = base[0]
		_ = s
		break
	}
	armB := map[string]*agentsRIBlock{}
	for k, v := range now {
		cp := &agentsRIBlock{Label: v.Label, Bytes: map[string]int{}}
		for s, n := range v.Bytes {
			cp.Bytes[s] = n
		}
		cp.Sects = append([]string{}, v.Sects...)
		armB[k] = cp
	}
	// ★ 挑一个【当前确实有】的编号删掉 ★。
	var victimSect string
	for _, s := range pick2.Sections {
		if _, ok := armB[pick2.Block].Bytes[s]; ok {
			victimSect = s
			break
		}
	}
	if victimSect == "" {
		t.Skip("★ 基线里找不到可删的编号 ⇒ 负控 B 跳过")
	}
	armB[pick2.Block].Sects = agentsRIDiffSet(armB[pick2.Block].Sects, []string{victimSect})
	delete(armB[pick2.Block].Bytes, victimSect)
	if v := agentsRIJudge(armB, base); len(v) == 0 {
		t.Errorf("★ 负控存活（★ 删掉 %s 的 %s 编号仍然绿 ★）⇒ C2 无牙", pick2.Block, victimSect)
	} else {
		t.Logf("★ 负控 B 当场红：%s", v[0])
	}

	// ★ 臂 C：★ 把某个编号行的字节数改小 ⇒ C3 必须红 ★。
	armC := map[string]*agentsRIBlock{}
	for k, v := range now {
		cp := &agentsRIBlock{Label: v.Label, Bytes: map[string]int{}}
		for s, n := range v.Bytes {
			cp.Bytes[s] = n
		}
		cp.Sects = append([]string{}, v.Sects...)
		armC[k] = cp
	}
	var victimSect2 string
	for _, s := range pick2.Sections {
		if _, ok := armC[pick2.Block].Bytes[s]; ok {
			victimSect2 = s
			break
		}
	}
	if victimSect2 == "" {
		t.Skip("★ 基线里找不到可改短的编号 ⇒ 负控 C 跳过")
	}
	armC[pick2.Block].Bytes[victimSect2] = 1
	if v := agentsRIJudge(armC, base); len(v) == 0 {
		t.Errorf("★ 负控存活（★ 把 %s 的 %s 行改短仍然绿 ★）⇒ C3 无牙", pick2.Block, victimSect2)
	} else {
		t.Logf("★ 负控 C 当场红：%s", v[0])
	}
}

// agentsRIRepoRoot 返回仓根。
func agentsRIRepoRoot(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatalf("解析仓根失败（需要 git 在 PATH）：%v", err)
	}
	return strings.TrimSpace(string(out))
}
