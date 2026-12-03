package main

// wide_lower.go —— R7「小写符号唯一候选补锚」路线（★ 2026-12-03 L317 轮新增 ★）
//
// ★★★ **★★ 而【这个文件补的是哪块缺口】★★ ★★★：
//
// ★ L317 轮的判决性实验测出了【那 629 条的真正成因】★：
//
//	★ ① 它们的锚【是【裸词】形态】⇒ ★ ⇒ **⇒ 而【扫描器只认【反引号】或【点分】形态】**
//	  ⇒ ★ ⇒ **⇒ 所以【只要给它加反引号、★ 它就能被认】** ★
//	★ ② 而【其中 533 条的符号【全是小写】】⇒ ★ ⇒ **⇒ 而【既有 R1 的候选判据 `looksLikeGoIdent`
//	  要求「含大写字母」（★ 用来排除散文词 ★）】⇒ ★ ⇒ **⇒ 于是【它们被误杀了】** ★★
//
// ★ ★★ **★★ 而【R7 的判据】★★ ★★★：
//
//	★ **① 唯一性**：★ 被引区间里【有且仅有一个】真 Go 符号（★ 复用 R6 的宽判据 ★）
//	★ **② 存在性**：★ 那个符号【在 Go 侧真的存在】
//	★ **③ 零语义增量**：★ 追加在【那处引用紧后面】
//	★ **④ 幂等**
//	★ **⑤ 而【与 R6 的差别只有一处】：★ R7【要求那个符号【在前端那一行里【以裸词形态出现过】】】**
//	  ⇒ ★ ⇒ **⇒ 而【那【正是那 629 条的形态】** ⇒ ★ ⇒ **⇒ 所以【R7 才够得着它们】** ★★ ★
//
// ★ ★★ **★★ 而【为什么【不改 R6、★ 而是【新增 R7】】★★ ★★★：
//
// ★ R6 的判据是「区间里有且仅有一个真符号」⇒ ★ ⇒ **⇒ 而【它【不看】那个符号【在前端那行里以什么形态出现】】**
// ⇒ ★ ⇒ **⇒ 所以【R6 补的是【空白处新增锚】、★ 而【R7 补的是【给已存在的裸词加反引号】】**
// ⇒ ★ ⇒ **⇒ 两者【补的是不同形态的缺口】、★ 互不重叠】** ⇒ ★ ⇒ **⇒ 而【那【正是保留两条路线的理由】**
//   ⇒ ★ ⇒ **⇒ 而【这也让 L316 轮那条「两条路线的效果差异【本身就是读数】」继续成立】** ★★ ★
import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// lowerIdentRe ＝ 前端那一行里的**裸词**（★ 不在反引号里的 ★）。
var lowerIdentRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// lowerRefRe ＝ 行号锚引用的形态（★ 用来取它的 basename ★）。
var lowerRefRe = regexp.MustCompile(`((?:[A-Za-z0-9_]+/)*[A-Za-z0-9_]+\.go):\d+(?:-\d+)?`)

// lowerTickedRe ＝ 前端那一行里的**反引号内容**（★ 用来把它们挖掉 ★）。
var lowerTickedRe = regexp.MustCompile("`[^`]*`")

// LowerCandidate ＝ 一条**可机械补**的候选（★ 裸词形态 ★）。
type LowerCandidate struct {
	// File 是前端文件（★ 相对 `web-mobile/src` ★）。
	File string
	// Line 是 1 起行号。
	Line int
	// Raw 是那处引用的原文。
	Raw string
	// Target 是解析到的 Go 文件。
	Target string
	// From／To 是被引区间（★ 1 起、★ 闭区间 ★）。
	From int
	To   int
	// Symbol 是那个**唯一**的真 Go 符号（★ 以裸词形态出现在前端那行 ★）。
	Symbol string
}

// Note ＝ 人读说明。
func (c LowerCandidate) Note() string {
	return fmt.Sprintf("★ 被引区间 %d-%d 内【唯一】的真 Go 符号 ＝ %s（★ 它在前端那一行里【以裸词形态出现】★）"+
		"⇒ ★ 追加在【那处引用紧后面】（★ 零语义增量 ★）", c.From, c.To, "`"+c.Symbol+"`")
}

// CollectLowerCandidates 收集**全部**裸词形态候选（★ 纯读、★ 不改任何文件 ★）。
func CollectLowerCandidates(repo *lineanchorguard.Repo, root string) ([]LowerCandidate, error) {
	findings, err := repo.Scan()
	if err != nil {
		return nil, err
	}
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
	var out []LowerCandidate
	for _, f := range findings {
		if f.Bucket != lineanchorguard.BucketNoAnchor || f.Target == "" {
			continue
		}
		lines, ok := readFile(f.Target)
		if !ok {
			continue
		}
		// ★ ① 前端那一行里【以裸词形态出现的真 Go 符号】（★ 只算裸词 ★）★★
		// ★ ★★ **★★ 而【为什么【判据是【前端那一行【只提了一个】真符号】、★ 而【不是】【区间里恰一个】】★★★ ★★★：
		//
		// ★ ★★ **★ 本轮实测（★ 未补锚基线上 ★）：★ 口径A（★ 区间恰一个真符号 ★）＝ **2 条**；★ 而【口径B】
		// ★   （★ 前端裸词都在区间、★ 而区间【不止一个】真符号 ★）＝ **143 条** ★★
		// ⇒ ★ ⇒ **⇒ 而【那 143 条、★ 区间里有多个真符号、★ 而【前端那一行【只提了一个】】】**
		// ⇒ ★ ⇒ **⇒ 而【前端【只提一个】、★ 而【那个恰好【在区间里】】⇒ ★ ⇒ **⇒ 那【就是唯一指向】】**
		// ⇒ ★ ⇒ **⇒ 而【所以判据该落在【前端那一行】、★ 而【不是【区间】】】** ⇒ ★ ⇒ **⇒ 而【这【才是机械可判的】】** ★★
		src, ok := readFile(filepath.ToSlash(filepath.Join(lineanchorguard.SourceRoot, f.Ref.File)))
		if !ok || f.Ref.Line-1 >= len(src) {
			continue
		}
		front := src[f.Ref.Line-1]
		bare := lowerRealSymbolsInLine(repo, front)
		if len(bare) != 1 {
			continue
		}
		sym := bare[0]

		// ★ ② 它【在被引区间里】吗（★ 这一条【不可省】★）★★
		inRange := false
		for ln := f.Ref.From; ln <= f.Ref.To && ln-1 < len(lines) && ln-1 >= 0; ln++ {
			for _, id := range lowerIdentRe.FindAllString(lines[ln-1], -1) {
				if id == sym {
					inRange = true
					break
				}
			}
			if inRange {
				break
			}
		}
		if !inRange {
			continue
		}
		// ★ ③ 一行只补一次 ★
		k := fmt.Sprintf("%s:%d", f.Ref.File, f.Ref.Line)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, LowerCandidate{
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

// lowerWordPresent 判断一个词【是否以裸词形态出现在这一行里】（★ 不在反引号里 ★）。
func lowerWordPresent(line, word string) bool {
	// ★ 先把反引号里的内容挖掉、★ 只在剩下的部分里找 ★
	stripped := lowerTickedRe.ReplaceAllString(line, " ")
	for _, id := range lowerIdentRe.FindAllString(stripped, -1) {
		if id == word {
			return true
		}
	}
	return false
}

// baseStemOf 取一个路径的【去扩展名的 basename】（★ 与扫描器的 baseStem 同款 ★）。
func baseStemOf(p string) string {
	b := filepath.Base(p)
	if i := strings.LastIndex(b, "."); i > 0 {
		return b[:i]
	}
	return b
}

// lowerRealSymbolsInLine 抽一行里【以裸词形态出现】的真 Go 符号（★ 去重、★ 排除关键字 ★）。
//
// ★ ★★ **★★ 而【为什么【要【挖掉反引号里的内容】】★★★ ★★★：
//
// ★ 而【反引号里的标识符【已经是锚了】】⇒ ★ ⇒ **⇒ 而【它们【不需要被补】】** ⇒ ★ ⇒
// **⇒ 而【而【裸词形态的那些、★ 才是【缺的】】** ⇒ ★ ⇒ **⇒ 所以【必须【挖掉反引号段】、★ 只看剩下的】** ★★ ★
func lowerRealSymbolsInLine(repo *lineanchorguard.Repo, line string) []string {
	stripped := lowerTickedRe.ReplaceAllString(line, " ")
	// ★ ★★ **★★★ 而【为什么【要排除【被引文件的 basename】】★★★ ★★★：
	//
	// ★ ★★ **★ 本轮的门【自证】当场抓到了这个缺陷**：★ 而【夹具行里有 `some/file.go:1`、★
	// ★ 而【`file` 【恰好是仓里真实存在的符号名】】⇒ ★ ⇒ **⇒ 而【它被当成了裸词候选】**
	// ⇒ ★ ⇒ **⇒ 而【那【会让候选集【多出噪声】、★ 而【唯一性判据【就废了】】** ⇒ ★ ⇒
	// **⇒ 而【扫描器的 `ExtractTokensPos` 里【本来就有这道排除】（★ `bases` ★）】** ⇒ ★ ⇒
	// **⇒ 而【R7【必须与它同源】】** ⇒ ★ ⇒ **⇒ 而【R6 【漏了】、★ 所以【R6 的候选集里【也有这个噪声】】**
	// ⇒ ★ ⇒ **⇒ 而【那也解释了【为什么【R6 实测 0 处】——★ 它挑不出【正确的】候选】** ★★ ★
	bases := map[string]bool{}
	for _, m := range lowerRefRe.FindAllStringSubmatch(line, -1) {
		// ★ ★★ **★★★ 而【为什么【要排除【路径的【每一段】】】★★★ ★★★：
		//
		// ★ ★★ **★ L319 轮实测：★ 而【只排除 basename 是不够的】——★ 因为【`admin` 是【目录段】、★
		// ★ 而【它也是路径的一部分】、★ 而【它恰好是仓里的真符号名】】⇒ ★ ⇒ **⇒ 而【加反引号会【破坏路径
		// ★   识别】】** ⇒ ★ ⇒ **⇒ 所以【必须【把路径的每一段】都排除】** ★★ ★
		for _, seg := range strings.Split(m[1], "/") {
			bases[seg] = true
			bases[baseStemOf(seg)] = true
		}
		// ★ ★★ **★★★ 而【为什么【要去掉扩展名】】★★★ ★★★：
		//
		// ★ ★★ **★ 而【扫描器的 `baseStem` 就是【去扩展名】的】**（★ `handler.go` ⇒ `handler` ★）
		// ⇒ ★ ⇒ **⇒ 而【我漏了这一步】** ⇒ ★ ⇒ **⇒ 而【于是【`file.go` 的 `file` 没被排除、★
		// ★   而【`file` 恰好是仓里真实存在的符号名】】** ⇒ ★ ⇒ **⇒ 而【本轮的门【自证】当场抓到了它】** ★★ ★
		bases[baseStemOf(m[1])] = true
		bases[filepath.Base(m[1])] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, id := range lowerIdentRe.FindAllString(stripped, -1) {
		if len(id) < uniqueMinSymbolLen || seen[id] || wideGoKeywords[id] || bases[id] {
			continue
		}
		if !repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: id}) {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}
