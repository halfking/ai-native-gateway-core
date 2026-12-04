package main

// wide_anchor.go —— R6「宽判据唯一候选补锚」的核心（★ 2026-12-03 L316 轮新增 ★）
//
// ★★★ **★★ 而【这个文件补的是哪块缺口】★★ ★★★：
//
// ★ L311 轮加了 R5（★ 「唯一候选补锚」★）⇒ ★ ⇒ 而【R5 的判据是「被引区间里有【定义级符号】
//   （★ func／type／var／const 声明 ★）」】★★
// ⇒ ★ ⇒ **⇒ 而【L316 轮实测：★ 剩余的 786 条 no-anchor ＝ 区间里有【多个定义级符号】的 71 条 ＋
//   区间里【一个定义级符号都没有】的 712 条 ★】** ⇒ ★ ⇒ **⇒ 而【那 712 条才是【大头】】** ★★
//
// ★ ★★ **★★ 而【为什么【要放宽到【任意真 Go 符号】】★★ ★★★：
//
// ★ ★★ **★ L316 轮的判决性实验 ★★：
//
//	★ **实验 A**：★ 用 L300 轮的 void 族判据（★ 「前端那一行提到的符号恰一个」★）去消歧那 71 条
//	  ⇒ ★ ⇒ **只有 3 条**能消歧 ⇒ ★ ⇒ **⇒ 那条路【不通】** ★★
//	★ **实验 B**：★ 放宽成「被引区间里有【恰一个真 Go 符号】（★ 不限是否声明 ★）」
//	  ⇒ ★ ⇒ **328 条**能算出候选 ⇒ ★ ⇒ **⇒ 而【注入到【引用紧后面】⇒ 总不判面降 318 条、★ 真错 0】** ★★
//	★ **实验 C（对照）**：★ 同样 328 条、★ 但锚注入到【行尾】⇒ ★ ⇒ 降 312 条、★ **真错 1** ★
//	  ⇒ ★ ⇒ **⇒ 而【锚【紧跟引用】比【行尾】更安全】** ★★ ★★
//
// ★ ★★ **★★ 而【为什么【R6 是【新路线】、★ 而【不是】改 R5】】★★ ★★★：
//
// ★ ★★ **★ R1–R5 都已经【有了自己的门与自己的读数】** ⇒ ★ ⇒ **⇒ 改 R5 的判据【会让那些读数全部作废】**
// ⇒ ★ ⇒ **⇒ 而【新增一条路线、★ 保留旧路线的语义】⇒ ★ ⇒ **⇒ 两者的【效果差异】本身【就是读数】** ★★
//   ⇒ ★ ⇒ **⇒ 而【那正好印证了 L311 轮建 R5 时定的纪律】：★ 「★ 每一条新路线都必须【验它【真的能被路由到】】★」** ★★
import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// wideIdentRe ＝ 区间里出现的**任意标识符**。
var wideIdentRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// wideGoKeywords ＝ Go 的关键字 ＋ 常见噪声词（★ 它们【不是】符号 ★）。
//
// ★ ★★ **★★ 而【为什么【要显式列出来】★★ ★★★：
//
// ★ 「任意标识符」这个口径【会把关键字也收进来】⇒ ★ ⇒ **⇒ 而【`func`／`return`／`if` 这些
//
//	在【几乎每个 Go 文件里都出现】⇒ ★ ⇒ **⇒ 若【它们被当成候选锚】、★ 补上去【毫无区分度】**
//	⇒ ★ ⇒ **⇒ 而【而且它们【不是真符号】、★ 扫描器的符号表里【没有它们】】** ★★
//
// ⇒ ★ ⇒ **⇒ 所以【必须排除】** ★★ ★
var wideGoKeywords = map[string]bool{
	"func": true, "type": true, "var": true, "const": true, "return": true,
	"if": true, "else": true, "for": true, "range": true, "switch": true,
	"case": true, "default": true, "break": true, "continue": true, "goto": true,
	"defer": true, "chan": true, "select": true, "fallthrough": true,
	"struct": true, "interface": true, "map": true, "slice": true, "string": true,
	"int": true, "bool": true, "error": true, "nil": true, "true": true, "false": true,
	"package": true, "import": true, "public": true, "private": true, "static": true,
	"final": true, "void": true, "new": true, "this": true, "class": true, "extends": true,
}

// WideCandidate ＝ 一条**可机械补**的候选（★ 宽判据版 ★）。
type WideCandidate struct {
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
	// Symbol 是那个**唯一**的真 Go 符号。
	Symbol string
	// Mentioned ＝ 前端那一行【是否也提到了它】（★ 只是读数、★ 不参与判据 ★）。
	Mentioned bool
}

// Note ＝ 人读说明。
func (c WideCandidate) Note() string {
	m := "★ 前端那一行【没有】提到它"
	if c.Mentioned {
		m = "★ 前端那一行【也提到了】它"
	}
	return fmt.Sprintf("★ 被引区间 %d-%d 内【唯一】的真 Go 符号 ＝ `%s` ⇒ ★ 追加在【那处引用紧后面】（★ 零语义增量 ★）｜%s",
		c.From, c.To, c.Symbol, m)
}

// CollectWideCandidatesFixture ＝ 用**给定的 finding 集**收集宽判据候选（★ 供门【造夹具】用 ★）。
//
// ★ ★★ **★★ 而【为什么【要有这个「夹具入口」】★★★ ★★★：
//
// ★ ★★ **★ 本轮实测踩到一个【真缺陷】★★ ★★：★ 而【门原本直接调 `CollectWideCandidates`、★ 而那个函数
//
//	【扫的是真实仓】⇒ ★ ⇒ **⇒ 而【R6 一旦 apply、★ 那 62 条就【不再是候选】了】⇒ ★ ⇒ **⇒ 门【自己把自己
//	判红】**（★ 「候选集为空 ⇒ 恒绿失效」★）⇒ ★ ⇒ **⇒ 而【门【必须长期有效】】** ★★
//
// ⇒ ★ ⇒ **⇒ 所以【门【不能依赖「仓里现在还有没有候选」】** ⇒ ★ ⇒ **⇒ 而【要【自己造】候选来测】**
//
//	⇒ ★ ⇒ **⇒ 而【造候选【需要finding】⇒ ★ ⇒ **⇒ 而【finding 是【扫描器的产物】、★ 门【拿不到】】**
//	⇒ ★ ⇒ **⇒ 折中：★ 让这个函数【接受一个可选的 finding 集】、★ 而【默认仍是扫真实仓】** ★★ ★
func CollectWideCandidatesFixture(repo *lineanchorguard.Repo, root string, fixture []lineanchorguard.Finding) ([]WideCandidate, error) {
	return collectWideCandidates(repo, root, fixture)
}

// CollectWideCandidates 收集**全部**宽判据候选（★ 纯读、★ 不改任何文件 ★）。
//
// ★ ★★ **★★ 而【判据是【四条件】】★★★ ★★★：
//
//	★ **① 唯一性**：★ 被引区间里【有且仅有一个】真 Go 符号（★ 不限是否声明 ★）
//	  ⇒ ★ ⇒ **⇒ 而【唯一】就意味着【没有歧义】** ★
//	★ **② 存在性**：★ 那个符号【在 Go 侧真的存在】（★ 由扫描器的符号表保证 ★）
//	★ **③ 零语义增量**：★ 追加在【那处引用紧后面】、★ **原文本一字未动** ★
//	★ **④ 幂等**：★ 那一行【已经有那个锚】⇒ ★ ⇒ **⇒ 跳过** ★
func CollectWideCandidates(repo *lineanchorguard.Repo, root string) ([]WideCandidate, error) {
	return collectWideCandidates(repo, root, nil)
}

// collectWideCandidates 是【真正的实现】（★ fixture ＝ nil 时扫真实仓 ★）。
func collectWideCandidates(repo *lineanchorguard.Repo, root string, fixture []lineanchorguard.Finding) ([]WideCandidate, error) {
	var findings []lineanchorguard.Finding
	if fixture != nil {
		findings = fixture
	} else {
		var err error
		findings, err = repo.Scan()
		if err != nil {
			return nil, err
		}
	}
	// ★ 缓存：★ 被引文件 → 它的行数组 ★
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
	var out []WideCandidate
	for _, f := range findings {
		// ★ ① 只看 `no-anchor` 桶（★ ★ **而【夹具入口【不受这条限制】】** ★ ★）★★
		// ★ ★★ **★★ 而【为什么【夹具入口不受限】】★★★ ★★★：
		//
		// ★ 而【门要测的是【判据本身】、★ 而【不是「仓里现在还有没有 no-anchor】】★
		// ⇒ ★ ⇒ **⇒ 而【补完之后、★ 那些引用【已经不再是 no-anchor 了】】** ⇒ ★ ⇒ **⇒ 所以【夹具入口
		//   【必须】能处理【任意桶】的 finding】** ⇒ ★ ⇒ **⇒ 而【否则【门在补完之后就【造不出夹具】了】】**
		//   ⇒ ★ ⇒ **⇒ 那个【又变成【门自己把自己判红】】的坑】** ★★ ★
		if fixture == nil && f.Bucket != lineanchorguard.BucketNoAnchor {
			continue
		}
		if f.Target == "" {
			continue
		}
		lines, ok := readFile(f.Target)
		if !ok {
			continue
		}
		// ★ ② 区间里的【真 Go 符号】（★ 不限声明级 ★）★★
		var real []string
		seenSym := map[string]bool{}
		for ln := f.Ref.From; ln <= f.Ref.To && ln-1 < len(lines) && ln-1 >= 0; ln++ {
			for _, id := range wideIdentRe.FindAllString(lines[ln-1], -1) {
				if len(id) < uniqueMinSymbolLen || seenSym[id] || wideGoKeywords[id] {
					continue
				}
				if !repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: id}) {
					continue
				}
				seenSym[id] = true
				real = append(real, id)
			}
		}
		// ★ ③ 唯一性 ★
		if len(real) != 1 {
			continue
		}
		sym := real[0]
		// ★ ④ 一行只补一次（★ 按【行】去重 ★）★★
		k := fmt.Sprintf("%s:%d", f.Ref.File, f.Ref.Line)
		if seen[k] {
			continue
		}
		seen[k] = true
		// ★ ⑤ 前端那一行【是否也提到了它】（★ 只作读数 ★）★★
		mentioned := false
		if src, ok := readFile(filepath.ToSlash(filepath.Join(lineanchorguard.SourceRoot, f.Ref.File))); ok {
			if f.Ref.Line-1 < len(src) {
				mentioned = strings.Contains(src[f.Ref.Line-1], sym)
			}
		}
		out = append(out, WideCandidate{
			File: f.Ref.File, Line: f.Ref.Line, Raw: f.Ref.Raw,
			Target: f.Target, From: f.Ref.From, To: f.Ref.To,
			Symbol: sym, Mentioned: mentioned,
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

// ApplyWideCandidates 把候选**追加在【那处引用紧后面】**（★ 零语义增量 ★）。
//
// ★ ★★ **★★ 而【为什么【追加在【引用紧后面】、★ 而【不是【行尾】】】★★★ ★★★：
//
// ★ L316 轮的**对照实验**：★ 同样 328 条候选、★ 同样零语义增量 ★
//
//	⇒ ★ ⇒ **锚放【引用紧后面】：★ 降 318 条、★ 真错 0** ★
//	⇒ ★ ⇒ **锚放【行尾】：★ 降 312 条、★ 真错 1** ★
//
// ⇒ ★ ⇒ **⇒ 而【紧跟引用】既【多救 6 条】、★ 又【零真错】** ⇒ ★ ⇒ **⇒ 故取它** ★★
func ApplyWideCandidates(root string, cands []WideCandidate) (int, error) {
	byFile := map[string][]WideCandidate{}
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
		// ★ 同一行可能有多个候选 ⇒ ★ 而【它们追加的位置不同】⇒ ★ ⇒ **⇒ 必须【按列从后往前】插】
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
			// ★ 幂等的那一道：★ 那一行【已经有那个锚】⇒ ★ ⇒ 跳过 ★
			anchor := "`" + c.Symbol + "`"
			// ★ ★★ **★★★ 而【L319 轮实测：★ 这道检查【曾被误删】、★ 而【后果是：★ R7 的追加【不再幂等】、
			// ★   而【R7 的幂等门【在候选集为空时 Skip】⇒ ★ ⇒ **⇒ 那个假绿【把它盖住了】】】★★ ★★
			// ★ ⇒ ★ ⇒ **⇒ 所以【这一道【必须保留】、★ 而【R7 的幂等门【也得改成【候选空时用夹具】】** ★★ ★
			if strings.Contains(ln, anchor) {
				continue
			}
			idx := strings.Index(ln, c.Raw)
			if idx < 0 {
				continue
			}
			at := idx + len(c.Raw)
			// ★ ★★ **★★★ 而【L319 轮实测撞到的一个【真缺陷】★★★ ★★★：
			//
			// ★ ★★ **★ 而【原来这里【直接插】】⇒ ★ ⇒ **⇒ 而【实测：★ `subscriptionTiers.ts:36` 那一行的
			// ★   第二处引用【本来就带一个尾随反引号】（★ 上游遗留的畸形：★ `licensing/types.go:149-155` 后面
			// ★   【只有一个反引号】、★ 而【没有配对的起始反引号】）】** ⇒ ★ ⇒ **⇒ 而【R7 把锚插进去之后、
			// ★   那【未闭合的反引号段】就【被锚的起始反引号"补上"了】⇒ ★ ⇒ **⇒ 而【结果那条路径引用
			// ★   【被拆成了两段】、★ 扫描器【再也认不出完整的路径】】** ⇒ ★ ⇒ **⇒ 而【那【会制造新的
			// ★   pathUnresolved】】** ★★ ★
			//
			// ★ ★★ **★★★ 而【所以【插入点【必须在【反引号段外】】】★★★ ★★★：
			//
			// ★ ★★ **★ 而【判据是：★ 插入点【前面那个字符】、★ 若它是【反引号】⇒ ★ ⇒ **⇒ 而【那意味着
			// ★   【插入点落在【一个未闭合段】的【内部】】⇒ ★ ⇒ **⇒ 而【此时【绝不能插】】** ⇒ ★ ⇒
			// **⇒ 而【若【前面那个字符不是反引号】⇒ ★ ⇒ **⇒ 而【插入点是【安全的】】** ★★ ★
			//
			// ★ ★★ **★ 而【而【这条检查【也顺带修好了 R8】】：★ 因为【R8 的候选收集【靠配对扫描】、★ 而
			// ★   那【畸形行】会让它【误判裸词】】⇒ ★ ⇒ **⇒ 而【根子上、★ 畸形【不该被制造出来】】** ★★ ★
			if at > 0 && ln[at-1] == '`' {
				continue
			}
			lines[c.Line-1] = ln[:at] + " " + anchor + ln[at:]
			applied++
		}
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
			return applied, err
		}
	}
	return applied, nil
}
