package ursm_test

// agents_md_archive_block_test.go —— 台账【归档块逐字完整性】门（L253 轮新增）。
//
// ★★ 为什么立这道门（★ 本轮实测到的真缺陷 ★）★★
//
// 本轮核「归档档里的块到底完不完整」时，逐条回读 git 历史后发现：
//
//	L222 块在 `a1587553b6` 的主档里是 **11 行**（段头 ＋ ①–⑦ ＋ 空行 ＋ ⑧⑨）；
//	而归档档里只剩 **8 行**（段头 ＋ ①–⑦）。
//	⇒ ⇒ ★ **⑧⑨ 两段在归档动作里被吃掉了** ★
//
// ★★ 而更刺眼的是：**这个缺陷当时没有任何门能抓到** ★★
//
//	① 指针行声称「8 行正文」、★ 归档档实测也是「8 行」⇒ ★ **两边自洽** ★
//	② 块段头、小节编号、R 标记索引、§143.x 交接门 —— ★ **全部照旧通过** ★
//	③ 根因是归档工具（★ 一直是各轮临时写在 /tmp 下的 ★）用「**空行**」当块尾 ★
//	   ⇒ ⇒ ★ 块内那个空行之后的**尾部小节**被切成两块 ⇒ ★ 只搬了前半截 ★
//
// ★★ ⇒ ★★ 这道门要防的就是这件事：★★
// ★★ **归档正文必须逐字对得上一个「真源清单」** ★★
// ★★ 而真源清单必须在**归档当时**就写下（★ 事后补 = 用同一把尺子量自己 ★）★★
//
// ★★ 五条判据（★ 全部机械、★ 不需要 git 历史 ★）★★
//
//	C1（位置集合）★ 清单记录的**每一个** §行处必须就是该块的段头；
//	                  ★ 且归档档里该块的**全部**段头位置必须都在清单里（★ 不许有漏记 ★）
//	C2（行数）★ 每一份的**实测正文行数**必须等于清单记录的行数 ★
//	C3（逐字）★ 每一份的**实测 sha256** 必须等于清单记录的 sha256 ★
//	C4（指针行）★ 主档【归档指针】行声称的行数必须等于清单记录的行数 ★
//	C5（不空转）★ 真源清单**不许为空**（★ 空 ⇒ 判据恒绿 ★）★★
//
// ★★ 为什么清单记的是「位置集合」而不是「一个位置」★★
//
//	归档档里历史上确实存在**号撞车**：★ L74 有两份段头（★ 内容逐字相同 ★）、
//	★ L79 有两份段头（★ 内容**不同**、★ 其中一份被截断 ★）★
//	⇒ ⇒ ★ 若清单只记一个位置 ⇒ ★ 另一份就成了「没人管的正文」★
//	⇒ ⇒ ★ 记**位置集合** ⇒ ★ 每一份都在门的判域内 ★
//	⇒ ⇒ ★ 而「历史撞车」这件事本身**不代裁**、★ 只在清单 note 里登记待 owner 裁决 ★
//
// ★★ 计数口径（★ 与 `scripts/tools/archive_block.py`、★ 与既有指针行门**同一口径** ★）★★
//
//	块正文 ＝ 从块段头行起、★ 到**下一个**块段头（`> ★★★★ **★ L…`）／
//	归档批次段头（`# 追加：`）／【归档指针】行**之前一行**为止的行数（★ 含块内空行 ★）；
//	块在档末时算到文件末尾（★ 不计文件末尾换行产生的空串 ★）；
//	块尾的**空行**是分隔符、★ 不是正文 ⇒ 不计 ★。
//
// ★★ 三份实现（★ 工具 Python ／★ 本门 Go ／★ 既有指针行门 Go ★）★★
//
//	本门是**独立实现**（★ 不 import 工具 ★）⇒ ★ 三者任一算错、★ 本门会当场报出来 ★
//	⇒ ★ 这就是仓内「两侧逐字对拍」那条纪律在归档档上的延伸 ★

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const (
	agentsBlockMdFile      = "AGENTS.md"
	agentsBlockArcFile     = "AGENTS-archive-20261031.md"
	agentsBlockManifestRel = "scripts/ursmcheck/archive_blocks_manifest.tsv"
)

// agentsBlockHeadRe 匹配归档档里的块段头。
var agentsBlockHeadRe = regexp.MustCompile(`^> ★★★★ \*\*★ (L\d+)（`)

// agentsBlockPointerRe 匹配主档的【归档指针】行（★ 严格形态 ★）。
var agentsBlockPointerRe = regexp.MustCompile(
	`^> 【归档指针】(L\d+) 块（([^）]*)轮，(\d+) 行正文）已逐字归档于 ` +
		"`" + agentsBlockArcFile + "`" + `（其 §行 (\d+) 起）`)

// agentsBlockManifestEntry 是真源清单的一行。
type agentsBlockManifestEntry struct {
	Block     string
	Positions []int
	Lines     []int
	SHA256s   []string
	Verified  string
	Note      string
}

// agentsBlockParseIntList 解析逗号分隔的整数列表。
func agentsBlockParseIntList(s string) ([]int, error) {
	var out []int
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		n, err := strconv.Atoi(f)
		if err != nil {
			return nil, fmt.Errorf("%q 不是数字", f)
		}
		out = append(out, n)
	}
	return out, nil
}

// agentsBlockParseManifest 解析真源清单（★ TSV：block／positions／lines／sha256s／verified／note ★）。
func agentsBlockParseManifest(raw string) ([]agentsBlockManifestEntry, []string) {
	var out []agentsBlockManifestEntry
	var bad []string
	for i, l := range strings.Split(raw, "\n") {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Split(l, "\t")
		if len(f) < 4 {
			bad = append(bad, fmt.Sprintf("真源清单第 %d 行：字段不足 4 个：%q", i+1, l))
			continue
		}
		pos, err := agentsBlockParseIntList(f[1])
		if err != nil || len(pos) == 0 {
			bad = append(bad, fmt.Sprintf("真源清单第 %d 行：positions 解析失败（%v）：%q", i+1, err, f[1]))
			continue
		}
		lines, err := agentsBlockParseIntList(f[2])
		if err != nil {
			bad = append(bad, fmt.Sprintf("真源清单第 %d 行：lines 解析失败（%v）：%q", i+1, err, f[2]))
			continue
		}
		shas := strings.Split(f[3], ",")
		if len(pos) != len(lines) || len(pos) != len(shas) {
			bad = append(bad, fmt.Sprintf("真源清单第 %d 行：positions(%d)／lines(%d)／sha256s(%d) **数量不一致**",
				i+1, len(pos), len(lines), len(shas)))
			continue
		}
		e := agentsBlockManifestEntry{Block: f[0], Positions: pos, Lines: lines, SHA256s: shas}
		if len(f) > 4 {
			e.Verified = f[4]
		}
		if len(f) > 5 {
			e.Note = f[5]
		}
		out = append(out, e)
	}
	return out, bad
}

// agentsBlockSpans 返回归档档里某个块的**全部**段头位置（★ 1-based ★）及其正文区间。
func agentsBlockSpans(arc []string, tag string) []int {
	var idx []int
	for i, l := range arc {
		if m := agentsBlockHeadRe.FindStringSubmatch(l); m != nil && m[1] == tag {
			idx = append(idx, i)
		}
	}
	return idx
}

// agentsBlockSpanAt 返回从 0-based 段头位置 s 起的正文区间（★ end 为 0-based 开区间 ★）。
func agentsBlockSpanAt(arc []string, s int) int {
	end := len(arc)
	for j := s + 1; j < len(arc); j++ {
		if agentsBlockHeadRe.MatchString(arc[j]) ||
			strings.HasPrefix(arc[j], "# 追加：") ||
			strings.HasPrefix(arc[j], "> 【归档指针】") {
			end = j
			break
		}
	}
	if end == len(arc) && end > 0 && arc[end-1] == "" {
		end--
	}
	for end > s+1 && strings.TrimSpace(arc[end-1]) == "" {
		end--
	}
	return end
}

// agentsBlockBodySHA256 取块正文的 sha256（★ 口径：正文行逐行 '\n' 连接、★ 末尾补 '\n' ★）。
func agentsBlockBodySHA256(arc []string, s int) (string, int) {
	end := agentsBlockSpanAt(arc, s)
	h := sha256.New()
	for _, l := range arc[s:end] {
		h.Write([]byte(l))
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil)), end - s
}

// agentsBlockJudge 判据主体（★ 纯函数：★ 主判据与负控共用同一条路 ★）。
// 返回违例描述；空切片 ＝ 全绿。
func agentsBlockJudge(md, arc []string, manifest []agentsBlockManifestEntry) []string {
	var bad []string
	// ★ C5：★ 抽取器不许空转 ★
	if len(manifest) == 0 {
		return []string{"★ 真源清单**一条都没有** ⇒ 抽取器空转 ⇒ 判据恒绿"}
	}
	seen := map[string]bool{}
	for _, e := range manifest {
		if seen[e.Block] {
			bad = append(bad, fmt.Sprintf("★ 真源清单里 %s 块**出现两次** ⇒ 清单本身不自洽", e.Block))
			continue
		}
		seen[e.Block] = true
		// ★ C1：★ 实测段头位置集合必须与清单记录**完全相同** ★
		idx := agentsBlockSpans(arc, e.Block)
		got := make([]int, 0, len(idx))
		for _, i := range idx {
			got = append(got, i+1)
		}
		if len(got) != len(e.Positions) {
			bad = append(bad, fmt.Sprintf("★ 归档档里 %s 块有 **%d** 份段头（§行 %v）、★ 而清单只记 **%d** 份（§行 %v）⇒ ★ 有漏记或有多记 ★",
				e.Block, len(got), got, len(e.Positions), e.Positions))
			continue
		}
		match := true
		for k := range got {
			if got[k] != e.Positions[k] {
				match = false
				break
			}
		}
		if !match {
			bad = append(bad, fmt.Sprintf("★ 归档档里 %s 块的段头位置 **§行 %v**、★ 清单记 **§行 %v** ⇒ 对不上",
				e.Block, got, e.Positions))
			continue
		}
		// ★ C2 ＋ C3：★ 逐份核行数与 sha256 ★
		for k, i := range idx {
			sha, count := agentsBlockBodySHA256(arc, i)
			if count != e.Lines[k] {
				bad = append(bad, fmt.Sprintf("★ 归档档 §行 %d 的 %s 块：★ 实测正文 **%d 行**、★ 清单记 **%d 行** ⇒ 对不上",
					i+1, e.Block, count, e.Lines[k]))
			}
			if sha != e.SHA256s[k] {
				bad = append(bad, fmt.Sprintf("★ 归档档 §行 %d 的 %s 块：★ 正文 sha256 **%s…**、★ 清单记 **%s…** ⇒ ★ 正文被改过或被截断 ★",
					i+1, e.Block, sha[:12], e.SHA256s[k][:12]))
			}
		}
	}
	// ★ C4：★ 主档指针行声称的行数必须等于清单记录的行数 ★
	ptrRows := 0
	for i, l := range md {
		m := agentsBlockPointerRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		ptrRows++
		claim, err := strconv.Atoi(m[3])
		if err != nil {
			bad = append(bad, fmt.Sprintf("★ 主档第 %d 行：指针行声称的行数不是数字：%q", i+1, m[3]))
			continue
		}
		found := false
		for _, e := range manifest {
			if e.Block == m[1] {
				found = true
				if len(e.Lines) == 0 {
					bad = append(bad, fmt.Sprintf("★ 主档第 %d 行：清单里 %s 块**没有任何行数记录**", i+1, m[1]))
					break
				}
				if claim != e.Lines[0] {
					bad = append(bad, fmt.Sprintf("★ 主档第 %d 行：指针行声称 %s 块「%d 行正文」、★ 清单记 **%d 行** ⇒ 对不上",
						i+1, m[1], claim, e.Lines[0]))
				}
				break
			}
		}
		if !found {
			bad = append(bad, fmt.Sprintf("★ 主档第 %d 行：指针行指向 %s 块、★ 而**真源清单里没有这一块** ⇒ 该块的正文无逐字基线",
				i+1, m[1]))
		}
	}
	if ptrRows == 0 {
		bad = append(bad, "★ 主档里**一条【归档指针】行都没有** ⇒ 抽取器空转 ⇒ 判据恒绿")
	}
	return bad
}

func agentsBlockRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func agentsBlockLoad(t *testing.T) ([]string, []string, []agentsBlockManifestEntry, []string) {
	t.Helper()
	root := agentsBlockRepoRoot(t)
	mdRaw, err := os.ReadFile(filepath.Join(root, agentsBlockMdFile))
	if err != nil {
		t.Fatalf("读 %s：%v", agentsBlockMdFile, err)
	}
	arcRaw, err := os.ReadFile(filepath.Join(root, agentsBlockArcFile))
	if err != nil {
		t.Fatalf("读 %s：%v", agentsBlockArcFile, err)
	}
	manRaw, err := os.ReadFile(filepath.Join(root, agentsBlockManifestRel))
	if err != nil {
		t.Fatalf("读 %s：%v", agentsBlockManifestRel, err)
	}
	md := strings.Split(string(mdRaw), "\n")
	arc := strings.Split(string(arcRaw), "\n")
	manifest, bad := agentsBlockParseManifest(string(manRaw))
	return md, arc, manifest, bad
}

// TestAgentsMdArchiveBlockMatchesManifest —— 归档块正文必须与真源清单逐字一致。
func TestAgentsMdArchiveBlockMatchesManifest(t *testing.T) {
	md, arc, manifest, bad := agentsBlockLoad(t)
	for _, b := range bad {
		t.Errorf("★ %s", b)
	}
	bad = agentsBlockJudge(md, arc, manifest)
	for _, b := range bad {
		t.Errorf("★ %s", b)
	}
	if len(bad) == 0 {
		verified := 0
		multi := 0
		for _, e := range manifest {
			if e.Verified != "" && e.Verified != "base" {
				verified++
			}
			if len(e.Positions) > 1 {
				multi++
			}
		}
		t.Logf("★ 归档档 %d 行 ⇒ 真源清单 %d 块（★ 其中 %d 块经过**逐字历史对拍**、★ %d 块存在**多份段头** ★）⇒ 行数与 sha256 **逐条实测一致**",
			len(arc), len(manifest), verified, multi)
	}
}

// TestAgentsMdArchiveBlockJudgeBites —— 量具自证：★ 七种篡改都必须被抓出来 ★
// （★ 证明判据不是恒绿、★ 且负控守的是**真实判据**而不是影子实现 ★）。
func TestAgentsMdArchiveBlockJudgeBites(t *testing.T) {
	md, arc, manifest, bad := agentsBlockLoad(t)
	if len(bad) > 0 {
		t.Fatalf("★ 真源清单本身有错：%v", bad)
	}
	if len(manifest) == 0 {
		t.Skip("★ 真源清单为空 ⇒ 负控无素材")
	}
	// 找一份**逐字核过**的块当素材（★ 优先用 verified != base 的 ★）。
	pick := -1
	for i, e := range manifest {
		if e.Verified != "" && e.Verified != "base" {
			pick = i
			break
		}
	}
	if pick < 0 {
		pick = 0
	}
	e := manifest[pick]
	headIdx := e.Positions[0] - 1

	mutations := []struct {
		name string
		make func() ([]string, []string, []agentsBlockManifestEntry)
	}{
		{"① 篡改归档块正文一个字（★ C3 逐字判据 ★）", func() ([]string, []string, []agentsBlockManifestEntry) {
			out := append([]string{}, arc...)
			for i := headIdx + 1; i < len(out); i++ {
				if strings.HasPrefix(out[i], "> 【归档指针】") || out[i] == "" {
					break
				}
				out[i] = strings.Replace(out[i], "★", "☆", 1)
				break
			}
			return md, out, manifest
		}},
		{"② 篡改真源清单的行数（★ C2 行数判据 ★）", func() ([]string, []string, []agentsBlockManifestEntry) {
			out := append([]agentsBlockManifestEntry{}, manifest...)
			out[pick].Lines = append([]int{}, out[pick].Lines...)
			out[pick].Lines[0] = out[pick].Lines[0] + 3
			return md, arc, out
		}},
		{"③ 篡改真源清单的 sha256（★ C3 逐字判据 ★）", func() ([]string, []string, []agentsBlockManifestEntry) {
			out := append([]agentsBlockManifestEntry{}, manifest...)
			out[pick].SHA256s = append([]string{}, out[pick].SHA256s...)
			out[pick].SHA256s[0] = strings.Repeat("0", 64)
			return md, arc, out
		}},
		{"④ 删掉真源清单里的一行（★ C1 位置集合判据 ★）", func() ([]string, []string, []agentsBlockManifestEntry) {
			out := append([]agentsBlockManifestEntry{}, manifest...)
			return md, arc, append(out[:pick], out[pick+1:]...)
		}},
		{"⑤ 篡改主档指针行声称的行数（★ C4 指针行判据 ★）", func() ([]string, []string, []agentsBlockManifestEntry) {
			out := append([]string{}, md...)
			for i, l := range out {
				if m := agentsBlockPointerRe.FindStringSubmatch(l); m != nil && m[1] == e.Block {
					out[i] = strings.Replace(l, m[3]+" 行正文", "999 行正文", 1)
					break
				}
			}
			return out, arc, manifest
		}},
		{"⑥ 篡改真源清单的 §行 位置（★ C1 位置集合判据 ★）", func() ([]string, []string, []agentsBlockManifestEntry) {
			out := append([]agentsBlockManifestEntry{}, manifest...)
			out[pick].Positions = append([]int{}, out[pick].Positions...)
			out[pick].Positions[0] = out[pick].Positions[0] + 7
			return md, arc, out
		}},
		{"⑦ 漏记一份段头（★ C1 位置集合判据 ★）", func() ([]string, []string, []agentsBlockManifestEntry) {
			out := append([]agentsBlockManifestEntry{}, manifest...)
			// ★ 这一条只对**本来就有多份段头**的块有意义（★ 否则「截成 1 份」＝ 没变 ★）★★
			for i := range out {
				if len(out[i].Positions) > 1 {
					out[i].Positions = out[i].Positions[:1]
					out[i].Lines = out[i].Lines[:1]
					out[i].SHA256s = out[i].SHA256s[:1]
					return md, arc, out
				}
			}
			return md, arc, manifest // ★ 找不到多段头块 ⇒ 本负控无素材（★ 由下面的跳过逻辑兜住 ★）
		}},
	}
	for _, mu := range mutations {
		m, a, mf := mu.make()
		bad := agentsBlockJudge(m, a, mf)
		if len(bad) == 0 {
			t.Errorf("★ 负控%s：★ 篡改后判据**没有**报出来 ⇒ 判据恒绿 ⇒ 无效", mu.name)
			continue
		}
		t.Logf("★ 负控%s：★ 报出 %d 条 ⇒ 判据有牙齿", mu.name, len(bad))
	}

	// ★ 负控⑧：★ 真源清单全空 ⇒ 抽取器空转 ⇒ 也必须报出来 ★
	if bad := agentsBlockJudge(md, arc, nil); len(bad) == 0 {
		t.Errorf("★ 负控⑧（清单全空）：★ 判据没有报出来 ⇒ 抽取器空转没被抓到")
	} else {
		t.Logf("★ 负控⑧（清单全空）：★ 报出 %d 条 ⇒ 抽取器空转被抓住了", len(bad))
	}
}
