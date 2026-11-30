package main

// ★★ 补锚器的核心（★ 与门 `internal/lineanchorguard` **同源** ★）★★
//
// ★★ **为什么核心放在这里而不是门包里（★ 设计取舍 ★★）★★
//
//	★ 门包 `internal/lineanchorguard` 是**只读判定**的（★ 它不许改任何文件 ★）
//	  ⇒ ★ ⇒ 改写逻辑**必须**住在工具侧（★ 职责分离 ★）
//	★ 而口径（★ 什么算锚 ★、★ 什么算「活代码」 ★）**必须**与门**同源**
//	  ⇒ ★ ⇒ 所以本文件**复用**门包导出的 `ExtractTokens` / `ScanRefs` / `LoadRepo` / `Scan` ★
//	  ⇒ ★★ ⇒ **两侧读数天然对得上**（★ 不存在「两套口径」的历史包袱 ★★）

import (
	"regexp"
	"strings"
)

// Edit 是一处待改写。
type Edit struct {
	// File 是前端文件（★ 相对 `web-mobile/src` ★）。
	File string
	// Line 是 1 起行号。
	Line int
	// Route 是路线（R1 / R2 / R3）。
	Route string
	// Anchor 是要补的锚文本（★ R1 ＝ 标识符 ★；★ R2 ＝ 端点字面量 ★）。
	Anchor string
	// Note 是人看的说明（★ 复核时看这个 ★）。
	Note string
	// Col 是**锚在原行里的字节偏移**（★ R1 用 ★）。
	Col int
	// Length 是锚的字节长度（★ R1 用 ★）。
	Length int
	// AppendAnchor ＝ true 时表示「在行尾追加锚」（★ R2 用 ★）；false ＝ 「给已有词加反引号」。
	AppendAnchor bool
	// ★★★ **Replace / Original（★ R4 用 ★）★★★**
	//
	//	★ **为什么 R4 要与 R1 分开（★ 本轮实测抓到的真缺陷 ★）★★：
	//
	//	★ R1／R2／R3 的替换语义是「**给原地的词加反引号**」⇒ ★ 原文本 ＝ Anchor
	//	  ⇒ ★ 校验就是「这段原文**确实等于** Anchor」★★
	//	★ 而 R4 的语义是「**把裸 basename 换成完整路径**」⇒ ★ 原文本 ＝ **GoFile**（★ 如 `handler.go` ★）
	//	  ⇒ ★ 而替换文本 ＝ **完整路径**（★ 如 `admin/handler.go` ★）★★
	//	★ ⇒ ★ ★★ **两者根本不是同一个字符串** ⇒ ★ ★★ ⇒ ★★ **若沿用 R1 的校验**
	//	  （★ 「原文 == Anchor」 ★）⇒ ★★ **R4 的每一条都会被静默跳过** ⇒ ★ ★★
	//	  ⇒ ★★ **实测症状**：★ `anchor-backfill --apply` 打印「**已改写 0 处**」★
	//	    ⇒ ★★ **却** exit 0、★ **不报任何错** ⇒ ★★ **静默失败** ⇒ ★★
	//	    ⇒ ★★ **且 dry-run 会列出 199 条计划**（★ 计划侧没问题 ★）⇒ ★★
	//	    ⇒ ★★ **⇒ 「dry-run 有计划、apply 却 0 处」这个落差本身就是量具失灵的信号** ★★
	//
	//	★ **修法**：★ Replace 非空 ⇒ ★ 走「**按 Original 校验、按 Replace 替换**」的分支
	//	  ⇒ ★★ **且 R4 不加反引号**（★ 路径加反引号会改变门侧对路径的识别形态 ⇒ ★ 零语义增量优先 ★）★★
	//
	//	★ ★★ **另外一条纪律（本轮一并加）★★**：★ ★ **apply 后必须核对「实际改动数」**
	//	  ★★ ⇒ ★ 若「计划数 ≫ 实际改动数」⇒ ★ **必有静默跳过** ⇒ ★ **必须报错而不是打印 0 处** ★★
	Replace string
	// Original 是被替换掉的**原文**（★ R4 ＝ 裸 basename ★）。
	Original string
}

// Plan 是一次补锚的全部计划。
type Plan struct {
	Edits      []Edit
	RouteCount map[string]int
	// ★ Applied ＝ **阶段 ① 已落盘的条数**（★ apply 模式下阶段① 先落、★ 阶段② 后落 ★）
	//   ★ ⇒ ★ main 要打印的是「**两阶段落地总数**」⇒ ★ 否则会只报阶段② 的数（★ ＝ 0 ★）
	//     ⇒ ★ ★★ **那正是本轮修的「静默失败」的同款误导**（★ 「打印 0 处」但其实落地了 199 处 ★）★★
	Applied int
	// ★ Skipped ＝ **阶段 ① 被静默跳过的条数**（★ 同上 ★）
	Skipped int
	// ★ Planned ＝ **计划总条数**（★ 含已在阶段 ① 落盘的那部分 ★）
	//   ★ ⇒ ★ **与「实际改动数」对照 ⇒ ★ 「计划 ≫ 落地」即可见**（★ 本轮修的静默失败 ★）
	Planned int
}

var (
	// bareIdent 匹配裸标识符（★ 不带反引号、不带点 ★）。
	bareIdent = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\b`)
	// reFunc / reType / reConstVar / reField / reAssign 是**定义级符号**的五种形态。
	reFunc     = regexp.MustCompile(`^func\s+(?:\([^)]*\)\s*)?([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reType     = regexp.MustCompile(`^type\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	reConstVar = regexp.MustCompile(`^(?:const|var)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	// ★ reField 匹配结构体字段行（★ `Name Type` / `Name *Type` / `Name Type `tag` ★）。
	// ★ 注意：★ 这里**必须用双引号字符串**（★ Go 的原始字符串里不能出现反引号 ★）。
	reField  = regexp.MustCompile("^\\s+([A-Z][A-Za-z0-9_]*)\\s+[\\*\\[\\]A-Za-z_][^\\s=]*\\s*(?:`[^`]*`)?\\s*$")
	reAssign = regexp.MustCompile(`^\s+([A-Za-z_][A-Za-z0-9_]*)\s*=`)
	// endpointPat 识别端点字面量。
	endpointPat = regexp.MustCompile(`/api/[A-Za-z0-9_/{}.:-]+`)
)

// looksLikeGoIdent 判断是否**形似 Go 标识符**（★ 排除散文词 ★）。
//
// ★ 判据：★ 含大写字母（★ Go 导出符号惯例 ★）⇒ ★ `recent` / `fatal` / `strategy` 这类
//
//	散文词**出局**（★ 它们要么全小写、要么是通用词 ★）。
func looksLikeGoIdent(s string) bool {
	if len(s) < 5 {
		return false
	}
	for _, c := range s {
		if c >= 'A' && c <= 'Z' {
			return true
		}
	}
	return false
}

// defLevelSymbols 收集一个 Go 文件里的**定义级符号**。
//
// ★★ **为什么必须是「定义级」而不是任意标识符（★ 本轮实测撞出来的 ★★）★★
//
//	★ 首版用「任意代码标识符」⇒ ★ 候选里混进了 `ORDER` / `COALESCE`（★ SQL 关键词 ★）
//	  ★ ⇒ ★ 把 SQL 关键词当锚 = **不忠实**（★ 它不是 Go 的定义 ★）★
//	★ ⇒ ★ 收窄到「**这个符号是此处定义的**」（★ 函数/方法/类型/常量/var/字段 ★）
//	  ⇒ ★ 语义上「这段代码里定义了 X」⇒ ★ 写进注释**忠实** ★
func defLevelSymbols(lines []string) map[string]bool {
	out := map[string]bool{}
	add := func(s string) {
		if len(s) >= 4 {
			out[s] = true
		}
	}
	for _, line := range lines {
		clean := stripNoise(line)
		if m := reFunc.FindStringSubmatch(clean); m != nil {
			add(m[1])
		}
		if m := reType.FindStringSubmatch(clean); m != nil {
			add(m[1])
		}
		if m := reConstVar.FindStringSubmatch(clean); m != nil {
			add(m[1])
		}
		if m := reField.FindStringSubmatch(clean); m != nil {
			add(m[1])
		}
		if m := reAssign.FindStringSubmatch(clean); m != nil {
			add(m[1])
		}
	}
	return out
}

// stripNoise 粗滤注释与字符串字面量（★ 与门侧 `stripGoNoise` **同口径** ★）。
func stripNoise(line string) string {
	if i := strings.Index(line, "//"); i >= 0 {
		line = line[:i]
	}
	if i := strings.Index(line, "/*"); i >= 0 {
		line = line[:i]
	}
	var b strings.Builder
	inStr := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '"' && !inStr:
			inStr = true
			b.WriteByte(' ')
		case c == '"' && inStr:
			inStr = false
			b.WriteByte(' ')
		case inStr:
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// commentSpans 返回一行里**注释**的字节区间（★ 用于「只改注释内」的安全约束 ★）。
//
// ★★ **为什么必须区分注释与字符串（★ 本轮实测 ★★）★★
//
//	★ 前端引用有 **1233** 处在**注释**里、★ **141** 处在**字符串**里（★ 如 `describe('…')` ★）
//	  ⇒ ★ 改字符串 = **改测试标题** = **行为变更**（★ 那些测试可能断言标题 ★）★
//	  ⇒ ★ ⇒ 本工具**只改注释** ★
func commentSpans(line string) [][2]int {
	var spans [][2]int
	i := 0
	for i < len(line) {
		// ★ 字符串（含反引号模板串）★★
		if line[i] == '\'' || line[i] == '"' || line[i] == '`' {
			q := line[i]
			i++
			for i < len(line) {
				if line[i] == '\\' && q != '`' {
					i += 2
					continue
				}
				if line[i] == q {
					i++
					break
				}
				i++
			}
			continue
		}
		// ★ 行注释 ★
		if i+1 < len(line) && line[i] == '/' && line[i+1] == '/' {
			spans = append(spans, [2]int{i, len(line)})
			return spans
		}
		// ★ 块注释（★ 单行形态 ★）★★
		if i+1 < len(line) && line[i] == '/' && line[i+1] == '*' {
			start := i
			j := i + 2
			for j+1 < len(line) && !(line[j] == '*' && line[j+1] == '/') {
				j++
			}
			if j+1 < len(line) {
				j += 2
			} else {
				j = len(line)
			}
			spans = append(spans, [2]int{start, j})
			i = j
			continue
		}
		i++
	}
	return spans
}

// inComment 判断某字节偏移是否落在注释内。
func inComment(spans [][2]int, col int) bool {
	for _, s := range spans {
		if col >= s[0] && col < s[1] {
			return true
		}
	}
	return false
}

// spanEnd 返回包含 col 的那个注释 span 的**结束偏移**（★ 追加锚时要插在 span **内部** ★）。
//
// ★★ **为什么不能直接追加到行尾（★ 本轮差点写错 ★★）★★
//
//	★ 块注释形如 `/* 注释 */ const x = 1` ⇒ ★ 追加到**行尾**就落进**代码区**了 ★
//	  ⇒ ★ 那会**改行为**（★ 甚至编译不过 ★）★
//	★ ⇒ ★ 必须插在**注释 span 的末尾之前**（★ 对行注释就是行尾 ★）★
func spanEnd(spans [][2]int, col int) (int, bool) {
	for _, s := range spans {
		if col >= s[0] && col < s[1] {
			return s[1], true
		}
	}
	return 0, false
}

// findBareIdent 找注释里**已经写着**的那个标识符（★ 且**没有被反引号包住** ★）。
//
// ★★ **为什么要排除「已被反引号包住」的（★ 否则会套两层反引号 ★★）★★
//
//	★ 门侧 `ExtractTokens` 收的就是「反引号包裹的标识符」★ ⇒ ★ 它**已经**是锚了 ★
//	  ⇒ ★ 再套一层 ⇒ ★ ` ``x`` ` ⇒ ★ 反而**破坏**了锚的识别 ★
//
// ★★ **更要防的是「嵌套在别的反引号片段里」（★ 本轮实测抓到的一处真缺陷 ★★）★★
//
//	★ 原句：`显式 `if events == nil { events = []nodeRecoveryEvent{} }``
//	  ⇒ ★ 在里面给 `nodeRecoveryEvent` 加反引号 ⇒ ★
//	     `显式 `if events == nil { events = []`nodeRecoveryEvent`{} }`` ★★ **嵌套反引号** ★★
//	  ⇒ ★ Markdown 里这会**渲染错乱**、★ 人读起来也**莫名其妙** ★
//	★ ⇒ ★ 所以：**该词若落在某个「已成对的反引号片段」内 ⇒ 一律跳过** ★
func findBareIdent(line string, spans [][2]int, word string) (int, bool) {
	for _, m := range bareIdent.FindAllStringIndex(line, -1) {
		if line[m[0]:m[1]] != word {
			continue
		}
		if !inComment(spans, m[0]) {
			continue
		}
		if inBacktickSpan(line, m[0]) {
			continue
		}
		return m[0], true
	}
	return 0, false
}

// inBacktickSpan 判断某偏移是否落在某个**已成对的反引号片段**内。
//
// ★ 口径：★ 从行首起扫，★ 遇到反引号就**翻转**「当前是否在片段内」★
//
//	⇒ ★ 落在片段内的偏移 ⇒ ★ 返回 true ★
func inBacktickSpan(line string, col int) bool {
	in := false
	for i := 0; i < col && i < len(line); i++ {
		if line[i] == '`' {
			in = !in
		}
	}
	return in
}

// findBareEndpoint 找注释里**已经写着**的那个端点字面量（★ 且未被反引号片段包住 ★）。
func findBareEndpoint(line string, spans [][2]int, ep string) (int, bool) {
	for _, m := range endpointPat.FindAllStringIndex(line, -1) {
		if line[m[0]:m[1]] != ep {
			continue
		}
		if !inComment(spans, m[0]) {
			continue
		}
		if inBacktickSpan(line, m[0]) {
			continue
		}
		return m[0], true
	}
	return 0, false
}
