package ursm_test

// agents_md_archive_pointer_test.go —— 台账【归档指针】行与归档档的一致性门（L249 轮新增）。
//
// ★★ 为什么立这道门（★ 本轮实测到的真缺陷 ★）★★
//
// 本轮把上游 L220 块的归档产物逐条对拍时，发现主档那一行【归档指针】有两处对不上：
//   ① 它写「140 行正文」，★ 而归档档里那块**实测只有 114 行**；
//   ② 它写「其 §行 22933 起」，★ 而归档档里那块**实际在 §行 22934**。
//
// ★★ 而更刺眼的是 ② 的**来历**：★★
// 本车道上一轮（★ 归档 L218–L220 那轮 ★）把「指针行 §行号」当成**会漂的量**去订正，
// ★ 实测得到 22933 ⇒ 就把上游写的 22934 改成了 22933 ★
// ⇒ ⇒ ★★ 而它改错的原因不是「上游算错了」、★★
// ★★ 而是**本车道自己**在同一行上覆盖了上游的归档批次段头（★ 少了一个空行 ★）★
// ⇒ ⇒ ★★ 于是「L220 块的位置」被本车道自己挪了 1 行 ⇒ ★
// ★★ 指针行号被连带带偏 ⇒ ★★ 而本车道把那个带偏值**当成订正值**写进了台账 ★★
//
// ★★ ⇒ ★★ 这就是本门要防的东西：★★
// ★★ **「订正」本身可能是「自己造成的损坏」的投影** ⇒ ★★
// ★★ 所以指针行必须**能被门对着归档档实测**，★ 而不是靠人算、靠人写 ★★
//
// ★★ 三条判据（★ 全部机械、★ 不需要 git 历史 ★）★★
//
//   C1（位置）★ 指针行写的 §行 处、★ 必须**就是**它声称的那个块的段头 ★
//   C2（唯一）★ 归档档里那个块的段头必须**只有一份**（★ 不许重复归档 ★）
//   C3（数量）★ 归档档里那个块的**实测正文行数**必须等于指针行声称的行数 ★
//
// ★★ 计数口径（★ 写死、★ 免得各轮各算各的 ★）★★
//   正文行数 ＝ 从块段头行起、★ 到**下一个**顶层段头（`> ★★★★ **★ L…`）或
//   归档批次段头（`# 追加：`）**之前一行**为止的行数（★ 含块内空行 ★）；
//   块在档末时算到文件末尾（★ 不计文件末尾换行产生的空串 ★）。

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const (
	agentsPointerMdFile  = "AGENTS.md"
	agentsPointerArcFile = "AGENTS-archive-20261031.md"
)

// agentsPointerRowRe 匹配主档的【归档指针】行（★ 严格形态：★ 不许有多余右括号 ★）。
var agentsPointerRowRe = regexp.MustCompile(
	`^> 【归档指针】(L\d+) 块（([^）]*)轮，(\d+) 行正文）已逐字归档于 ` +
		"`" + agentsPointerArcFile + "`" + `（其 §行 (\d+) 起）`)

// agentsPointerHeadRe 匹配归档档里的块段头。
var agentsPointerHeadRe = regexp.MustCompile(`^> ★★★★ \*\*★ (L\d+)（`)

// agentsPointerBlockSpan 返回归档档里某个块段头的（1-based 行号、到下一段头前的行数）。
func agentsPointerBlockSpan(arc []string, tag string) (line int, count int, ok bool) {
	idx := -1
	for i, l := range arc {
		if m := agentsPointerHeadRe.FindStringSubmatch(l); m != nil && m[1] == tag {
			if idx >= 0 {
				return 0, 0, false // ★ 同一 tag 出现多份段头 ⇒ 交给 C2 判红 ★
			}
			idx = i
		}
	}
	if idx < 0 {
		return 0, 0, false
	}
	end := len(arc)
	for j := idx + 1; j < len(arc); j++ {
		// ★ 下一个顶层段头、★ 归档批次段头、★ **或【归档指针】行** ★
		// ⇒ ★ 归档档尾部那份【归档指针】副本（★ 指针区 ★）**不属于任何块** ★
		// ⇒ ★ 不把它算进上一块的正文行数 ★
		if agentsPointerHeadRe.MatchString(arc[j]) ||
			strings.HasPrefix(arc[j], "# 追加：") ||
			strings.HasPrefix(arc[j], "> 【归档指针】") {
			end = j
			break
		}
	}
	// ★ 块在档末时：★ 文件末尾换行会多切出一个空串、★ 那不是一行正文 ⇒ 不计 ★
	if end == len(arc) && end > 0 && arc[end-1] == "" {
		end--
	}
	// ★ 块尾的**空行**是分隔符、★ 不是正文 ⇒ 不计 ★
	for end > idx+1 && strings.TrimSpace(arc[end-1]) == "" {
		end--
	}
	return idx + 1, end - idx, true
}

// agentsPointerJudge 判据主体（★ 纯函数：★ 主判据与负控共用同一条路 ★）。
// 返回违例描述；空切片 ＝ 全绿。
func agentsPointerJudge(md, arc []string) []string {
	var bad []string
	rows := 0
	for i, l := range md {
		m := agentsPointerRowRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		rows++
		tag := m[1]
		claim, err := strconv.Atoi(m[3])
		if err != nil {
			bad = append(bad, fmt.Sprintf("主档第 %d 行：指针行声称的行数不是数字：%q", i+1, m[3]))
			continue
		}
		sec, err := strconv.Atoi(m[4])
		if err != nil {
			bad = append(bad, fmt.Sprintf("主档第 %d 行：指针行声称的 §行 不是数字：%q", i+1, m[4]))
			continue
		}
		// ★ C1：§行 处必须就是这个 tag 的段头 ★
		if sec < 1 || sec > len(arc) {
			bad = append(bad, fmt.Sprintf("主档第 %d 行：指针行声称 §行 %d，★ 归档档只有 %d 行 ⇒ 越界",
				i+1, sec, len(arc)))
			continue
		}
		if hm := agentsPointerHeadRe.FindStringSubmatch(arc[sec-1]); hm == nil || hm[1] != tag {
			got := "（不是块段头）"
			if hm != nil {
				got = fmt.Sprintf("（那儿是 %s 的段头）", hm[1])
			}
			bad = append(bad, fmt.Sprintf("主档第 %d 行：指针行声称 §行 %d 起是 %s 块，★ 但归档档 §行 %d 处%s",
				i+1, sec, tag, sec, got))
			continue
		}
		// ★ C2＋C3：唯一性 ＋ 实测行数 ★
		line, count, ok := agentsPointerBlockSpan(arc, tag)
		if !ok {
			bad = append(bad, fmt.Sprintf("主档第 %d 行：归档档里 %s 块的段头**不唯一**（★ 至少两份 ⇒ 重复归档 ★）",
				i+1, tag))
			continue
		}
		if line != sec {
			bad = append(bad, fmt.Sprintf("主档第 %d 行：指针行写 §行 %d，★ 而归档档里 %s 块实际在 §行 %d",
				i+1, sec, tag, line))
		}
		if count != claim {
			bad = append(bad, fmt.Sprintf("主档第 %d 行：指针行声称 %s 块「%d 行正文」，★ 实测 **%d 行** ⇒ 对不上",
				i+1, tag, claim, count))
		}
	}
	// ★ C4：抽取器不许空转（★ 指针行一条都没有 ⇒ 判据没生效 ★）
	if rows == 0 {
		bad = append(bad, "主档里**一条【归档指针】行都没有** ⇒ 抽取器空转 ⇒ 判据恒绿")
	}
	return bad
}

func agentsPointerRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// TestAgentsMdArchivePointerMatchesArchive —— 主档的【归档指针】行必须与归档档实测一致。
func TestAgentsMdArchivePointerMatchesArchive(t *testing.T) {
	root := agentsPointerRepoRoot(t)
	mdRaw, err := os.ReadFile(filepath.Join(root, agentsPointerMdFile))
	if err != nil {
		t.Fatalf("读 %s：%v", agentsPointerMdFile, err)
	}
	arcRaw, err := os.ReadFile(filepath.Join(root, agentsPointerArcFile))
	if err != nil {
		t.Fatalf("读 %s：%v", agentsPointerArcFile, err)
	}
	md := strings.Split(string(mdRaw), "\n")
	arc := strings.Split(string(arcRaw), "\n")
	bad := agentsPointerJudge(md, arc)
	for _, b := range bad {
		t.Errorf("★ %s", b)
	}
	if len(bad) == 0 {
		n := 0
		for _, l := range md {
			if agentsPointerRowRe.MatchString(l) {
				n++
			}
		}
		t.Logf("★ 主档 %d 行 / 归档档 %d 行 ⇒ 【归档指针】行 %d 条、★ 位置与行数**逐条实测一致**",
			len(md), len(arc), n)
	}
}

// TestAgentsMdArchivePointerJudgeBites —— 量具自证：★ 三种篡改都必须被抓出来 ★
// （★ 证明判据不是恒绿、★ 且负控守的是**真实判据**而不是影子实现 ★）。
func TestAgentsMdArchivePointerJudgeBites(t *testing.T) {
	root := agentsPointerRepoRoot(t)
	mdRaw, err := os.ReadFile(filepath.Join(root, agentsPointerMdFile))
	if err != nil {
		t.Fatalf("读 %s：%v", agentsPointerMdFile, err)
	}
	arcRaw, err := os.ReadFile(filepath.Join(root, agentsPointerArcFile))
	if err != nil {
		t.Fatalf("读 %s：%v", agentsPointerArcFile, err)
	}
	md := strings.Split(string(mdRaw), "\n")
	arc := strings.Split(string(arcRaw), "\n")

	// 找一条真的指针行当素材。
	var idx = -1
	for i, l := range md {
		if agentsPointerRowRe.MatchString(l) {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Skip("★ 主档里没有【归档指针】行 ⇒ 负控无素材")
	}
	orig := md[idx]
	m := agentsPointerRowRe.FindStringSubmatch(orig)

	mutations := []struct {
		name string
		make func() []string
	}{
		{"① 篡改声称行数（140 ⇒ 999）", func() []string {
			out := append([]string{}, md...)
			out[idx] = strings.Replace(orig, m[3]+" 行正文", "999 行正文", 1)
			return out
		}},
		{"② 篡改 §行（挪 1 行）", func() []string {
			out := append([]string{}, md...)
			out[idx] = strings.Replace(orig, "§行 "+m[4]+" 起", "§行 "+strconv.Itoa(func() int { v, _ := strconv.Atoi(m[4]); return v + 1 }())+" 起", 1)
			return out
		}},
		{"③ 篡改块号（指向不存在的块）", func() []string {
			out := append([]string{}, md...)
			out[idx] = strings.Replace(orig, "】"+m[1]+" 块", "】L9999 块", 1)
			return out
		}},
	}
	for _, mu := range mutations {
		bad := agentsPointerJudge(mu.make(), arc)
		if len(bad) == 0 {
			t.Errorf("★ 负控%s：★ 篡改后判据**没有**报出来 ⇒ 判据恒绿 ⇒ 无效", mu.name)
			continue
		}
		t.Logf("★ 负控%s：★ 报出 %d 条 ⇒ 判据有牙齿", mu.name, len(bad))
	}

	// ★ 负控④：★ 指针行一条都没有 ⇒ 抽取器空转 ⇒ 也必须报出来 ★
	none := []string{}
	for _, l := range md {
		if !agentsPointerRowRe.MatchString(l) {
			none = append(none, l)
		}
	}
	if bad := agentsPointerJudge(none, arc); len(bad) == 0 {
		t.Errorf("★ 负控④（指针行全删）：★ 判据没有报出来 ⇒ 抽取器空转没被抓到")
	} else {
		t.Logf("★ 负控④（指针行全删）：★ 报出 %d 条 ⇒ 抽取器空转被抓住了", len(bad))
	}
}
