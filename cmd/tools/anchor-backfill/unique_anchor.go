package main

// unique_anchor.go —— 「唯一候选补锚」的核心（★ 2026-12-03 L309 轮新增 ★）
//
// ★★★ **★★ 而【这个文件补的是哪块缺口】★★ ★★★：
//
// ★ L308 轮把「不判面」逐条登记了（★ 1197 条 ★）⇒ ★ ⇒ 而【登记册里最大的一档是
//   `no-anchor`（★ 1016 条 ★）**：★ 那些引用【同行没有 Go 符号级锚点】、★ 但【被引区间仍有活代码】★★
//
// ★ 而【L308 轮实测过一件事】★★：★ 补了锚、★ 它从 `no-anchor` 挪进可判桶、★ 而【总数没变】★
// ⇒ ★ ⇒ **⇒ 而【那是个【局部现象】、★ 不是【普遍规律】】**：★ L309 轮实测：**补 234 条 ⇒ 总数降 222 条** ★★
//
// ★ ★★ **★★ 而【为什么【既有工具的 R1 路线】做不了这件事】★★ ★★★：
//
// ★ 补锚器已有的 R1 路线是「**形式化**」⇒ ★ 它的语义是「★ 给注释里【已经写着】的词加反引号 ★」
// ⇒ ★ ⇒ **⇒ 而【当前这 1016 条的注释里、★ 压根没有可形式化的词】** ⇒ ★ ⇒ **⇒ 实测：`--route=R1` 计划 **0** 处** ★★
// ⇒ ★ ⇒ **⇒ 所以【要减少不判、★ 就得【追加新词】、★ 而那需要知道【指的是哪个符号】】** ★★
//
// ★ ★★ **★★ 而【本文件的判据：★ 三条件、★ 缺一不可】★★ ★★★：
//
//	★ **① 唯一性**：★ 被引区间里【有且仅有一个】定义级符号（★ func／type／var／const 声明 ★）
//	  ⇒ ★ ⇒ **⇒ 而【唯一】就意味着【没有歧义】、★ 而【没有歧义】就意味着【可机械补】** ★★
//	★ **② 存在性**：★ 那个符号【在 Go 侧真的存在】（★ 由 ① 保证 ★）
//	★ **③ 零语义增量**：★ 补的锚是【追加在原引用后面】的、★ **不改原文本、不改原语义** ★★
//
// ★ ★★ **★★ 而【为什么【这个判据【不会补错】】★★ ★★★：
//
// ★ 补完之后、★ 扫描器会拿这个锚【去被引文件里找那个符号】⇒ ★ ⇒ **⇒ 若锚写错、★ 它会落进
//   「漂移(符号不在被引文件)」桶、★ 也就是【真错】** ⇒ ★ ⇒ **⇒ 而【真错桶的门是红的】**
// ⇒ ★ ⇒ **⇒ 所以【补错的代价会被现有门当场抓住】、★ 不需要【新的】防错机制** ★★
//
// ★ ★★ **★★ 而【为什么【判据住在工具侧、★ 而不在门侧】★★ ★★★：
//
// ★ 门包 `internal/lineanchorguard` 是**只读判定**的（★ 它不许改任何文件 ★）
// ⇒ ★ ⇒ **⇒ 改写逻辑必须住在工具侧**（★ 与既有补锚器同款职责分离 ★）

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// uniqueDefRe ＝ Go 的**定义级符号**（★ func／type／var／const 声明 ★）。
//
// ★ ★★ **★★ 而【为什么【只用这四类】★★ ★★★：
//
// ★ 「定义级」＝ **声明点** ⇒ ★ ⇒ **⇒ 而【声明点上的符号、★ 就是【它自己】】** ★
// ⇒ ★ ⇒ **⇒ 而【区间里只有它一个声明、★ 那它【几乎必然】就是这条引用在说的那个东西】** ★★
//
// ★ 而【为什么【不用【所有标识符】】】★★：★ 区间里可能有很多**局部变量**与**参数**★
// ⇒ ★ ⇒ **⇒ 而【那些【不是】引用方会提的东西】** ⇒ ★ ⇒ **⇒ 所以【只认声明】** ★★
var uniqueDefRe = regexp.MustCompile(
	`^(?:func\s+(?:\([^)]*\)\s*)?([A-Za-z_][A-Za-z0-9_]*)` +
		`|type\s+([A-Za-z_][A-Za-z0-9_]*)` +
		`|var\s+([A-Za-z_][A-Za-z0-9_]*)` +
		`|const\s+([A-Za-z_][A-Za-z0-9_]*))`)

// uniqueMinSymbolLen ＝ 符号的**最短长度**门槛（★ 4 ★）。
//
// ★★★ **★★ 而【为什么【要有这个门槛】★★ ★★★：
//
// ★ ★★ **★ 本轮的门【当场抓到了这个真缺陷】★★ ★★：★ `var req = ...` ／ `p := ...` ／ `t` ／
// ★ `e` ／ `mem` 这类**一两个字母的局部变量**被当成了「定义级符号」★
// ⇒ ★ ⇒ **⇒ 而【补它们进注释、★ 是【纯噪声】】** ⇒ ★ ⇒ **⇒ 而【更糟的是：★ 扫描器的
//
//	`ExtractTokensPos` 里有【`len(v) < 4 ⇒ 丢弃】的规则 ⇒ ★ ⇒ **⇒ 所以【补了它们、★ 门【也不认】】**
//	⇒ ★ ⇒ **⇒ 而【那意味着：★ 补了 232 处、★ 而其中【有一部分是无效的】】** ★★
//
// ★ ⇒ ★ ⇒ **⇒ 而【4 这个门槛、★ 是【与扫描器同源】的】**（★ 扫描器 `stopTokens` ＋ `len(v) < 4` ★）
// ⇒ ★ ⇒ **⇒ 而【与扫描器同源、★ 就不会补出【扫描器不认的锚】】** ★★
const uniqueMinSymbolLen = 4

// UniqueCandidate ＝ 一条**可机械补**的候选。
type UniqueCandidate struct {
	// File 是前端文件（★ 相对 `web-mobile/src` ★）。
	File string
	// Line 是 1 起行号。
	Line int
	// Raw 是那处引用的原文（★ 例如 `admin/free_discovery.go:100-103` ★）。
	Raw string
	// Target 是解析到的 Go 文件（★ 仓内相对路径 ★）。
	Target string
	// From／To 是被引区间（★ 1 起、★ 闭区间 ★）。
	From int
	To   int
	// Symbol 是那个**唯一**的定义级符号。
	Symbol string
}

// Note ＝ 人读说明。
func (c UniqueCandidate) Note() string {
	return fmt.Sprintf("★ 被引区间 %d-%d 内【唯一】的定义级符号 ＝ `%s` ⇒ ★ 追加在原引用后面（★ 零语义增量 ★）",
		c.From, c.To, c.Symbol)
}

// uniqueDefsOfLine 抽一行里的定义级符号名。
func uniqueDefsOfLine(ln string) map[string]bool {
	out := map[string]bool{}
	m := uniqueDefRe.FindStringSubmatch(strings.TrimSpace(ln))
	if m == nil {
		return out
	}
	for _, g := range m[1:] {
		if g != "" && len(g) >= uniqueMinSymbolLen {
			out[g] = true
		}
	}
	return out
}

// CollectUniqueCandidates 收集**全部**可机械补的候选（★ 纯读、★ 不改任何文件 ★）。
//
// ★ ★★ **★★ 而【为什么【按【行】遍历、★ 而【不是按【finding】遍历】】★★ ★★★：
//
// ★ 【同一行可能有多个 finding】⇒ ★ ⇒ **⇒ 而【补锚是【改行】的动作、★ 一行只能改一次】**
// ⇒ ★ ⇒ **⇒ 所以【必须按行去重】、★ 否则【同一行会被补两遍】** ⇒ ★ ⇒ **⇒ 而【那会写出重复的锚】** ★★
func CollectUniqueCandidates(repo *lineanchorguard.Repo, root string) ([]UniqueCandidate, error) {
	findings, err := repo.Scan()
	if err != nil {
		return nil, err
	}
	// ★ ① 按【行】分组、★ 找出【一行多引用】的那些行（★ 靠后的引用【拿不到锚】★）★★
	type lineKey struct {
		file string
		line int
	}
	byLine := map[lineKey][]lineanchorguard.Finding{}
	for _, f := range findings {
		k := lineKey{f.Ref.File, f.Ref.Line}
		byLine[k] = append(byLine[k], f)
	}

	// ★ ② 缓存：★ 被引文件 → 它的行数组 ★
	fileCache := map[string][]string{}
	readFile := func(rel string) ([]string, bool) {
		if v, ok := fileCache[rel]; ok {
			return v, v != nil
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			fileCache[rel] = nil
			return nil, false
		}
		v := strings.Split(string(b), "\n")
		fileCache[rel] = v
		return v, true
	}

	seen := map[string]bool{}
	var out []UniqueCandidate
	for _, f := range findings {
		// ★ ③-a 只看 `no-anchor` 桶（★ 那才是「补个锚即可判定」的一档 ★）★★
		if f.Bucket != lineanchorguard.BucketNoAnchor || f.Target == "" {
			continue
		}
		// ★ ③-b 必须解析出了目标文件（★ 否则无从判断 ★）★★
		lines, ok := readFile(f.Target)
		if !ok {
			continue
		}
		// ★ ③-c 被引区间内【有且仅有一个】定义级符号 ★
		inRange := map[string]bool{}
		for ln := f.Ref.From; ln <= f.Ref.To && ln-1 < len(lines) && ln-1 >= 0; ln++ {
			for name := range uniqueDefsOfLine(lines[ln-1]) {
				inRange[name] = true
			}
		}
		if len(inRange) != 1 {
			continue
		}
		var sym string
		for n := range inRange {
			sym = n
		}
		// ★ ③-d 一行只补一次（★ 按【行】去重 ★）★★
		k := fmt.Sprintf("%s:%d", f.Ref.File, f.Ref.Line)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, UniqueCandidate{
			File: f.Ref.File, Line: f.Ref.Line, Raw: f.Ref.Raw,
			Target: f.Target, From: f.Ref.From, To: f.Ref.To, Symbol: sym,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out, nil
}

// UniqueCandidateSymbolExists ＝ 判据「候选的符号【在被引文件里真的存在】」（★ 抽成函数、★ 好让测试能调用 ★）。
//
// ★ ★★ **★★ 而【为什么【要抽成函数、★ 而且【住在实现侧】】★★★ ★★★：
//
// ★ ★★ **★ 本轮实测踩到过一个【真缺陷】★★ ★★：★ 变异 M5 把【判据短接】了（★ `if false && ...` ★）
// ⇒ ★ ⇒ **⇒ 而【门【第一次没抓】** ⇒ ★ ⇒ **⇒ 而【根因是：★ 判据写在【测试文件】里、★ 而【负控也调用它】**
//
//	⇒ ★ ⇒ **⇒ 两处【一起被短接】⇒ ★ ⇒ **⇒ 所以【判据必须【住在实现侧】、★ 而【测试只调它】】**
//	⇒ ★ ⇒ **⇒ 那么短接它、★ 测试【必红】** ★★
func UniqueCandidateSymbolExists(root string, c UniqueCandidate) bool {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(c.Target)))
	if err != nil {
		return false
	}
	return strings.Contains(string(b), c.Symbol)
}

// ApplyUniqueCandidates 把候选**追加**到前端行里（★ 零语义增量 ★）。
//
// ★ ★★ **★★ 而【为什么【追加在【原引用后面】、★ 而【不是【替换】】★★ ★★★：
//
// ★ 替换会【改动原文本】⇒ ★ ⇒ **⇒ 而【原文本可能【本来就在说别的什么】】** ⇒ ★ ⇒ **⇒ 替换 = 改语义** ★★
// ⇒ ★ ⇒ **⇒ 追加是【零语义增量】：★ 原句一字未动、★ 只在后面多一个反引号符号】** ⇒ ★ ⇒ **⇒ 而【这是【可审阅】的】** ★★
func ApplyUniqueCandidates(root string, cands []UniqueCandidate) (int, error) {
	// ★ ① 按文件分组、★ 一次性读入 ★
	byFile := map[string][]UniqueCandidate{}
	for _, c := range cands {
		byFile[c.File] = append(byFile[c.File], c)
	}
	applied := 0
	for file, cs := range byFile {
		p := filepath.Join(root, filepath.FromSlash(lineanchorguard.SourceRoot), filepath.FromSlash(file))
		b, err := os.ReadFile(p)
		if err != nil {
			return applied, err
		}
		lines := strings.Split(string(b), "\n")
		// ★ ② 同一行可能有多个候选 ⇒ ★ 而【它们追加的位置不同】⇒ ★ ⇒ **⇒ 必须【按列从后往前】插】
		// ★    ⇒ ★ ⇒ **⇒ 否则【前面的插入会把后面的位置顶偏】** ★★ ★
		sort.Slice(cs, func(i, j int) bool {
			if cs[i].Line != cs[j].Line {
				return cs[i].Line > cs[j].Line
			}
			return cs[i].Raw > cs[j].Raw
		})
		for _, c := range cs {
			if c.Line-1 >= len(lines) {
				continue
			}
			ln := lines[c.Line-1]
			// ★ ★★ **★★ 而【幂等的那一道】★★★ ★★：
			// ★ **先看这一行【是不是已经有那个锚了】** ⇒ ★ ⇒ **⇒ 而【有 ⇒ 就跳过】**
			// ★ ⇒ ★ ⇒ **⇒ 而【这就是【追加式】的幂等保证】**：★ 重跑时、★ 候选集【本该是空的】
			// ★   （★ 因为补完之后那些引用【已经不再是 no-anchor 了】★）⇒ ★ ⇒ 而【就算候选集【被复用】、
			// ★   这一道也保证【不重复追加】】⇒ ★ ⇒ **⇒ 两道保险** ★★
			anchor := "`" + c.Symbol + "`"
			if strings.Contains(ln, anchor) {
				continue
			}
			idx := strings.Index(ln, c.Raw)
			if idx < 0 {
				continue
			}
			at := idx + len(c.Raw)
			lines[c.Line-1] = ln[:at] + " " + anchor + ln[at:]
			applied++
		}
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
			return applied, err
		}
	}
	return applied, nil
}
