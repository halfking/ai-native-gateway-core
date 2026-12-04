package main

// bare_backtick.go —— R8「给裸词加反引号」路线的核心（★ 2026-12-04 L319 轮新增 ★）
//
// ★★★ **★★ 而【这个文件补的是哪块缺口】★★ ★★★：
//
// ★ L318 轮把「不判面」解剖成四类、★ 并留下一个【机械可做、★ 但本轮【没做】】的入口 ★
//   ⇒ ★ ⇒ **⇒ 而【那【就是】R7 那个待裁决项：「★ 给裸词加反引号」★】** ★
//
// ★ ★★ **★★★ 而【为什么【R8 比 R7「更忠实】】★★★ ★★★：
//
// ★ ★★ **★ R7 的补法是「★ 在那处引用【紧后面】追加一个锚 ★」** ⇒ ★ ⇒ **⇒ 而【那是【新增了信息】】** ★
// ⇒ ★ ⇒ **⇒ 而【R8 的补法是「★ 把【前端那一行里本来就有的那个裸词】加反引号 ★」** ⇒ ★ ⇒
// **⇒ 而【那【不新增任何词】、★ 只是【把已存在的词标成锚】】** ⇒ ★ ⇒ **⇒ 这就是 L311 轮 R1 那条路线
//   【一直想做的事】、★ 而【它被一条【「含大写字母」的启发式】挡住了】** ★★ ★
//
// ★ ★★ **★★★ 而【为什么【R8 不是 R1】】★★★ ★★★：
//
// ★ ★★ **★ 而【R1 的判据是「★ 注释里【已经写着】那个符号、★ 且它是【被引文件里的定义级符号】】** ★
// ⇒ ★ ⇒ **⇒ 而【R1 实测跑出来 0 处】** ⇒ ★ ⇒ **⇒ 而【L318 轮测出了【为什么】：** ★
//   ★ **① 那 533 条的符号【全是小写】⇒ ★ ⇒ 而【被 R1 的「含大写字母」要求误杀】** ★
//   ★ **② 而【那 117 条【含大写】的、★ 符号【不在【定义级】、★ 而在【区间里的普通代码符号】】** ★
// ⇒ ★ ⇒ **⇒ 而【R8 的判据放宽成「★ 区间里有真 Go 符号（★ 不限定义级 ★）＋ ★ 前端那行【只提了一个】真符号
//   ＋ ★ 它【在区间里】★」** ⇒ ★ ⇒ **⇒ 而【那【就够得着那 117 条】** ★★ ★
//
// ★ ★★ **★★★ 而【R8 的【风险】与 R7 不同】★★★ ★★★：
//
// ★ ★★ **★ R7 是【追加】⇒ ★ ⇒ **⇒ 零语义增量、★ 而【原文本一字未动】** ★
// ⇒ ★ ⇒ **⇒ 而【R8 是【给已有的词加反引号】⇒ ★ ⇒ **⇒ 那【改了原文本的【形态】】** ★
// ⇒ ★ ⇒ **⇒ 而【加反引号【不改语义】、★ 但【改了字符】】** ⇒ ★ ⇒ **⇒ 所以【R8 的零语义增量判据
//   【要比 R7 严】：★ 【除了那个词本身、★ 其它字符必须逐字不变】】** ★★ ★
import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// bareIdentRe ＝ 前端那一行里的**裸词**（★ 不在反引号里的 ★）。
var bareIdentRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// bareTickedRe ＝ 前端那一行里的**反引号内容**（★ 用来把它们挖掉 ★）。
var bareTickedRe = regexp.MustCompile("`[^`]*`")

// bareRefRe ＝ 行号锚引用的形态（★ 用来取它的 basename ★）。
var bareRefRe = regexp.MustCompile(`((?:[A-Za-z0-9_]+/)*[A-Za-z0-9_]+\.go):\d+(?:-\d+)?`)

// BareCandidate ＝ 一条**可机械补**的候选（★ 裸词形态 ★）。
type BareCandidate struct {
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
	// Col 是那个裸词在行里的【起始列】。
	Col int
	// Len 是那个裸词的【长度】。
	Len int
}

// Note ＝ 人读说明。
func (c BareCandidate) Note() string {
	return fmt.Sprintf("★ 被引区间 %d-%d 内【唯一】的真 Go 符号 ＝ %s（★ 它在前端那一行里【以裸词形态出现】、★ 列 %d ★）"+
		"⇒ ★ **给它加反引号**（★ 不新增任何词、★ 只改形态 ★）", c.From, c.To, tickWrap(c.Symbol), c.Col)
}

// CollectBareCandidates 收集**全部**裸词候选（★ 纯读、★ 不改任何文件 ★）。
//
// ★ ★★ **★★★ 而【判据与 R7 的差别】★★★ ★★★：
//
// ★ ★★ **★ R7 要求「★ 被引区间里有【恰一个】真符号 ★」** ⇒ ★ ⇒ **⇒ 而【R8 放宽成「★ 前端那行【只提了
// ★ 一个】真符号、★ 且【它【在区间里】】」** ⇒ ★ ⇒ **⇒ 而【那【就够得着【区间里有多个真符号】的那些】】** ★
// ⇒ ★ ⇒ **⇒ 而【那正是 L318 轮实测的【口径B：143 条】】** ★★ ★
func CollectBareCandidates(repo *lineanchorguard.Repo, root string) ([]BareCandidate, error) {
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
	var out []BareCandidate
	for _, f := range findings {
		if f.Bucket != lineanchorguard.BucketNoAnchor || f.Target == "" {
			continue
		}
		// ★ ① 被引区间里【有没有那个符号】 ★
		lines, ok := readFile(f.Target)
		if !ok {
			continue
		}
		// ★ ② 前端那一行里【只提了一个】真符号 ★
		src, ok := readFile(filepath.ToSlash(filepath.Join(lineanchorguard.SourceRoot, f.Ref.File)))
		if !ok || f.Ref.Line-1 >= len(src) {
			continue
		}
		front := src[f.Ref.Line-1]
		syms := bareRealSymbolsInLine(repo, front)
		if len(syms) != 1 {
			continue
		}
		sym := syms[0]
		// ★ ③ 它【在被引区间里、★ 而且【是【定义级】】】吗 ★
		//
		// ★ ★★ **★★★ 而【为什么【必须【定义级】、★ 而【不能只是【出现过】】】★★★ ★★★：
		//
		// ★ ★★ **★ 本轮实测撞到的一个【真缺陷】★★ ★★：★ 而【候选 `limit` 的那一条】、★ 而【它在 Go 侧是
		// ★   `if l := r.URL.Query().Get("limit"); l != "" {` 里的【局部变量用法】】⇒ ★ ⇒ **⇒ 而【它【不是定义点】】**
		// ⇒ ★ ⇒ **⇒ 而【给前端那行里的 `limit` 加反引号、★ 会【误指】】**（★ 它指的是 400 错误的文案、★
		// ★   而【不是】那个 Go 变量 ★）⇒ ★ ⇒ **⇒ 而【而【那【不会让门变红】、★ 只是【让锚指错】】** ★
		// ⇒ ★ ⇒ **⇒ 所以【必须要求【定义级】（★ func／type／const／var／【struct 字段】★）】** ⇒ ★ ⇒
		// **⇒ 而【而【R1 早就有这个判据】（★ `defLevelSymbols` ★）、★ 而【R1 失败的原因是【另一个条件】**
		// ★   （★ 「含大写字母」★）】** ⇒ ★ ⇒ **⇒ 所以【R8 = R1 的定义级判据 ＋ 去掉那条含大写的启发式】** ★★ ★
		lo := f.Ref.From - 1
		if lo < 0 {
			lo = 0
		}
		hi := f.Ref.To
		if hi > len(lines) {
			hi = len(lines)
		}
		defs := defLevelSymbols(lines[lo:hi])
		if !defs[sym] {
			continue
		}
		// ★ ★★ **★★★ 而【★ 【关键的一道排除】★★★ ★★★：
		//
		// ★ ★★ **★ 而【本轮实测撞到的一个【真缺陷】★★ ★★：★ 而【我给 admin 加了反引号】⇒ ★ ⇒
		// ★ **⇒ 而【而那个词【恰好是【路径 admin/handler.go:1681 的一部分】！】** ⇒ ★ ⇒
		// ★ **⇒ 而【加反引号之后、★ 扫描器【不再把它认成路径的一部分】⇒ ★ ⇒ 路径解析失败】**
		// ★ ⇒ ★ **⇒ 而【结果是【反而新增了 1 条 pathUnresolved】】** ⇒ ★ ⇒ **⇒ 而【总不判面【一条没少】】**
		// ★ ⇒ ★ **⇒ 而【这说明：★ 「给裸词加反引号」这条路【有个【致命的边界】：★ 那个词【不能是路径的一部分】】**
		// ★ ⇒ ★ **⇒ 而【而【那是个【可机械排除】的条件】】** ⇒ ★ ⇒ **⇒ 所以【R8 【必须排除】那些
		// ★   【出现在【路径里】的词】】** ★★ ★
		if bareWordIsPartOfPath(front, sym) {
			continue
		}
		// ★ ④ 定位那个裸词在行里的【列】 ★
		col, length, ok := bareWordPosition(front, sym)
		if !ok {
			continue
		}
		// ★ ⑤ 一行只补一次 ★
		k := fmt.Sprintf("%s:%d", f.Ref.File, f.Ref.Line)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, BareCandidate{
			File: f.Ref.File, Line: f.Ref.Line, Raw: f.Ref.Raw,
			Target: f.Target, From: f.Ref.From, To: f.Ref.To,
			Symbol: sym, Col: col, Len: length,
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

// bareRealSymbolsInLine 抽一行里【以裸词形态出现】的真 Go 符号（★ 去重、★ 排除关键字与 basename ★）。
//
// ★ ★★ **★★★ 而【为什么【要排除【路径里的词】】★★★ ★★★：
//
// ★ ★★ **★ 本轮的门【自证】当场抓到了这个缺陷】**：★ 而【夹具行里有 `admin/handler.go:1`、★
// ★ 而【`admin` 【恰好是仓里真实存在的符号名】】⇒ ★ ⇒ **⇒ 而【它被当成了裸词候选】**
// ⇒ ★ ⇒ **⇒ 而【那【会让候选集【多出噪声】、★ 而【唯一性判据【就废了】】** ⇒ ★ ⇒
// **⇒ 而【扫描器的 `ExtractTokensPos` 里【本来就有这道排除】（★ `bases` ★）】** ⇒ ★ ⇒ **⇒ 而【R8 必须与它同源】** ★★ ★
func bareRealSymbolsInLine(repo *lineanchorguard.Repo, line string) []string {
	// ★ ★★ **★★★ 而【L319 轮实测撞到的一个【真缺陷】★★★ ★★★：
	//
	// ★ ★★ **★ 而【原来这里用正则 `` `[^`]*` `` 挖掉反引号内容】⇒ ★ ⇒ **⇒ 而【那【假定反引号是
	// ★   规规矩矩配对的】】** ⇒ ★ ⇒ **⇒ 而【实测：★ `subscriptionTiers.ts:36` 那一行是
	// ★   `` `licensing/types.go:149-155 `SubscriptionTier`` ``——★ 也就是【段内又开了新段】】** ⇒ ★ ⇒
	// **⇒ 而【正则会【按错误的配对挖除】⇒ ★ ⇒ **⇒ 而【它把【本该是裸词的】那个词【错挖进反引号段】、★
	// ★   或【把本该在反引号里的词【错挖出来】】⇒ ★ ⇒ **⇒ 而【那【直接污染候选集】】** ★★ ★
	//
	// ★ ★★ **★ 而【所以必须【改成【配对扫描】】、★ 而【与 `bareWordPosition` 【同源】】** ⇒ ★ ⇒
	// **⇒ 而【配对扫描【遇到未闭合就【停在第一个未闭合处】、★ 而【之后的内容【当作不在反引号里】】** ★★ ★
	stripped := bareStripTicked(line)
	bases := map[string]bool{}
	for _, m := range bareRefRe.FindAllStringSubmatch(line, -1) {
		// ★ ★★ **★★★ 而【为什么【要排除【路径的【每一段】】、★ 而【不只是 basename】】★★★ ★★★：
		//
		// ★ ★★ **★ 而【本轮的门【自证】当场抓到了这个缺陷】**：★ 而【夹具行里有 `admin/handler.go:1`、★
		// ★ 而【`admin` 【恰好是仓里真实存在的符号名】】⇒ ★ ⇒ **⇒ 而【只排除 basename 是不够的】**
		// ⇒ ★ ⇒ **⇒ 因为【`admin` 是【目录段】、★ 而【它也是路径的一部分】】** ⇒ ★ ⇒ **⇒ 而【加反引号
		// ★   会【破坏路径识别】】** ⇒ ★ ⇒ **⇒ 所以【必须【把路径的每一段】都排除】** ★★ ★
		for _, seg := range strings.Split(m[1], "/") {
			bases[seg] = true
			bases[baseStemOfBare(seg)] = true
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, id := range bareIdentRe.FindAllString(stripped, -1) {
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

// bareStripTicked 把一行里【已处于反引号段内】的内容挖掉（★ 配对扫描、★ 不是正则 ★）。
//
// ★ ★★ **★★★ 而【为什么【必须【配对扫描】、★ 而【不能】用正则 “ `[^`]*` “】★★★ ★★★：
//
// ★ ★★ **★ 而【正则的配对是【逐段从左往右】的】⇒ ★ ⇒ **⇒ 而【实测：★ `subscriptionTiers.ts:36` 那一行是
// ★   “ `licensing/types.go:149-155 `SubscriptionTier“ “】** ⇒ ★ ⇒ **⇒ 而【正则会这样配对】：
//
//	① 第一个 `` ` `` 与【`SubscriptionTier`` 前面的那个 `` ` `` 配成一段 ⇒ ★ ⇒
//	② 而【那一段的正文】＝ `licensing/types.go:149-155 ` ★ ⇒ **⇒ 而【`SubscriptionTier` 【落在段外】**
//	⇒ ★ ⇒ **⇒ 而【它【本该在反引号里】、★ 却被当成了裸词】⇒ ★ ⇒ **⇒ 而【候选集【多出一条噪声】】** ★★ ★
//
// ★ ★★ **★★★ 而【配对扫描【怎么避免这个】】★★★ ★★★：
//
// ★ ★★ **★ 而【配对扫描【遇上一个 “ ` “ 就【往右找它的配对】】** ⇒ ★ ⇒ **⇒ 而【它【遇到未配对就【停止】】**
//
//	⇒ ★ ⇒ **⇒ 而【那【与 `bareWordPosition` 【完全同源】、★ 而【两处【不会给出矛盾的答案】】** ★★ ★
func bareStripTicked(line string) string {
	var b strings.Builder
	i := 0
	for i < len(line) {
		if line[i] == '`' {
			j := strings.IndexByte(line[i+1:], '`')
			if j < 0 {
				// ★ 未闭合 ⇒ ★ ⇒ **⇒ 后面【全都当作裸词区】** ★
				b.WriteString(line[i:])
				return b.String()
			}
			for k := 0; k <= j+1; k++ {
				b.WriteByte(' ')
			}
			i += j + 2
			continue
		}
		b.WriteByte(line[i])
		i++
	}
	return b.String()
}

// bareWordPosition 定位一个词在行里的【起始列与长度】（★ 只在【裸词段】里找 ★）。
func bareWordPosition(line, word string) (int, int, bool) {
	// ★ 先把反引号段挖掉、★ 但【要记住偏移】 ★
	var b strings.Builder
	var offsets []int
	for i := 0; i < len(line); {
		if line[i] == '`' {
			j := strings.IndexByte(line[i+1:], '`')
			if j < 0 {
				b.WriteByte(' ')
				offsets = append(offsets, i)
				i++
				continue
			}
			for k := 0; k <= j+1; k++ {
				b.WriteByte(' ')
				offsets = append(offsets, i)
			}
			i += j + 2
			continue
		}
		b.WriteByte(line[i])
		offsets = append(offsets, i)
		i++
	}
	stripped := b.String()
	for _, m := range bareIdentRe.FindAllStringIndex(stripped, -1) {
		if stripped[m[0]:m[1]] == word {
			return offsets[m[0]], m[1] - m[0], true
		}
	}
	return 0, 0, false
}

// baseStemOfBare 取一个路径的【去扩展名的 basename】（★ 与扫描器的 baseStem 同款 ★）。
func baseStemOfBare(p string) string {
	b := filepath.Base(p)
	if i := strings.LastIndex(b, "."); i > 0 {
		return b[:i]
	}
	return b
}

// tickWrap 给一个词套上反引号（★ 用来避开 Go 字符串里的反引号冲突 ★）。
func tickWrap(s string) string { return "`" + s + "`" }

// bareWordIsPartOfPath 判断一个词【是不是【某处路径的一部分】】（★ 那样【加反引号就会破坏路径识别】★）。
//
// ★ ★★ **★★★ 而【为什么【这条排除【不可省】】★★★ ★★★：
//
// ★ ★★ **★ 本轮实测：★ 给 admin 加了反引号 ⇒ ★ ⇒ 而【它在 admin/handler.go:1681 里】⇒ ★ ⇒
// ★ **⇒ 而【加反引号后、★ 扫描器【不再把它认成路径的一部分】⇒ ★ ⇒ 路径解析失败 ⇒ ★ ⇒ **⇒ 反而新增了
// ★ 1 条 pathUnresolved】** ⇒ ★ ⇒ **⇒ 而【那【是个真缺陷】、★ 而【它【可机械排除】】** ★★ ★
func bareWordIsPartOfPath(line, word string) bool {
	for _, m := range bareRefRe.FindAllStringSubmatch(line, -1) {
		if strings.Contains(m[1], word) {
			return true
		}
	}
	return false
}
