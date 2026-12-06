package ursm_test

// agents_md_line_ref_test.go —— 台账行号引用的**复合锚**门（★ 2026-12-01 L247 轮 ★）
//
// # 这道门补的是哪块缺口
//
// ★ 台账（★ `AGENTS.md` ★）里引用代码位置时用的是「**行号锚**」（★ `path/to/file.go:123` ★）
// ⇒ ★ **行号会漂** ⇒ ★ 漂了之后，★ **引用静默指错地方** ⇒ ★ **没人知道** ★
// ⇒ ⇒ ★ 这正是 handoff §5.1 第 1 项②「给无复合锚的处补**复合锚**」在**台账自己**上的应用 ★
//
// # ★★ 本门采用的口径（★ 与仓内 `internal/lineanchorguard` **同款** ★）
//
//	★ **复合锚 ＝ 行号 ＋ 符号**（★ 形态：`path/to/file.go:123#funcName` ★）
//	★ ⇒ ★ **行号漂了不要紧**（★ 只要**还在那个符号的体内**，★ 引用就没指错 ★）
//	★ ⇒ ★ 这就是纪律「**不订正行号、只补符号锚**」的机械形式 ★
//
// ★★ **为什么不订正行号**：★ 行号是会漂的量 ⇒ ★ 订正一次只是把债推到下一次漂移 ★
//　　⇒ ★ **补符号锚**才是把「债」变成「**可判定的约束**」★
//
// # ★★ 判据（★ 6 条 ★）
//
//	C1 ★ **抽取器不许空转（防假绿）**：★ **累计**带锚的引用（★ 主档 ＋ 归档档 ★）
//	   必须 **≥ 27 处**（★ 当前 **27** 处 ★）⇒ ⇒ 抽取器退化成「抽不到东西」时红。
//	   ★ 口径是**累计**而不是「只看主档」：★ **归档会把引用搬出主档**
//	   （★ 本轮归档 L221 ⇒ 主档受扫引用 27 ⇒ 17 ★）⇒ ⇒ 固定的主档下限每归档一轮就误报一次 ★
//	   ⇒ ⇒ 累计口径下：★ 归档**搬得走**引用、★ 但搬不走**锚** ★ ★
//	C2 ★ **路径必须可解析**：★ 完整路径必须命中仓库里的文件；
//	   ★ **裸文件名**（★ 仓里有同名文件时 ★）必须**唯一命中**⇒ ★ 多命中 ⇒ **歧义 ⇒ 红**
//	   （★ 这条直接抓「裸文件名消歧选错」——★ 仓里 `handler.go` 有 **11** 个同名 ★）。
//	C3 ★ **行号必须有效**：★ 1 ≤ 行号 ≤ 该文件行数；★ 区间形态则**两端**都要有效。
//	C4 ★ **必须有符号锚**：★ 每处 `path:line` 都必须写成 `path:line#anchor`
//	   ⇒ ⇒ 「**行号锚不许单独存在**」⇒ ⇒ 补锚这件事从此有机械护栏。
//	C5 ★ **符号必须仍在位**：★
//	   （★ 若锚能解析成目标文件里的 **Go 符号**（★ `func` / `type` ★）★
//	     ⇒ ★ 引用行（或区间）必须**落在该符号的定义区间内** ★
//	     ⇒ ★ **这才是「抗漂」的那一条**：★ 行号漂了仍绿、★ 指错函数才红 ★
//	   （★ **Python 同款**（★ L373 轮补齐 ★）：★ 锚能解析成 **`def` / `class`** ★
//	     ⇒ ★ 引用行必须**落在该函数/类的体内** ★（★ 与 Go 分支**完全同构** ★）★
//	     ★ 锚不是 `def` / `class`（★ **标识符锚** ★）⇒ ★ 退到
//	     「**引用行所在的那一层 Python 块里必须含这个文本**」★
//	     ⇒ ★ **不再受「±3 行」限制** ⇒ ★ **函数体内部的编辑不再顶红这处引用** ★）
//	   （★ 否则（★ shell 之类没有符号的场景 ★）⇒ ★ 引用行**及其后 3 行**必须含锚文本 ★）。
//	C6 ★ **扫描器与判据都要有牙**：★ 抽取器自检 ＋ 6 类负控 ＋
//	   ★ **Python 专项**（★ L373 轮 ★）：★ 解析器块边界精确性 ＋ 13 条行为负控 ★。
//
// # ★★ 覆盖范围的**诚实边界** ★
//
//	★ 本门只扫**主档** `AGENTS.md`；★ **归档档不扫**（★ `AGENTS-archive-20261031.md`
//	  里全是**历史快照** ⇒ ★ 用现行代码判它们是**错的口径** ★ ⇒ ★ handoff §5.1 第 2 项 ★）。
//	★ 本门**不判**「行号指的那一行内容对不对」⇒ ★ 只判「**还在那个符号里吗**」★
//	  ⇒ ★ 行号在符号体内但**指错具体一行**（★ 函数体内漂移 ★）⇒ ★ **本门看不见** ★
//	  ⇒ ★ **这是本门最诚实的一条边界** ★（★ 靠人核对 ★）。
//	★ **Python 分支的边界（★ L373 轮 ★）**：★
//	  ★ **① 同款盲区**：★ 引用行仍在**同一函数体**内、★ 但指的是**另一条语句** ⇒ ★ 绿 ★
//	  ★ **② 它不是 Python 解释器**（★ 是**行级扫描器** ★）：★ 按
//	    「缩进 ＋ 括号深度 ＋ 字符串状态」判定块边界 ⇒ ★ **语义级**语法
//	    （★ 例如 `match` 语句、★ 类型别名 ★）不在覆盖内 ★
//	  ★ **③ 只认 `def` / `class`**（★ 不认 `lambda`、★ 不认赋值出来的函数对象 ★）★
//	★ 「**示例**」不能长得像真引用：★ 主档里若要举例 `path.go:123`，
//	  ★ **必须写成不匹配抽取正则的形态**（★ 例如 `go/file.go` ＋ `:123` ★）
//	  ⇒ ★ 否则它会被当引用判红 ⇒ ★ 本门把「示例」也算成引用 ★。
//
// ★★ 跑法：
//
//	go test ./scripts/ursmcheck/ -run 'AgentsMdLineRef' -count=1

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// agentsMdLineRefMinAnchored 是**累计**带锚引用的下限（★ 当前 27 处 ★）。
//
// ★ 为什么不用「主档里带锚引用数」当下限：★
// ★ **归档会把引用搬出主档**（★ 本轮归档 L221 ⇒ 主档受扫引用 **27 ⇒ 17** ★）★
// ⇒ ⇒ ★ 一个**固定的主档下限** ⇒ ★ 每归档一轮就会误报一次（★ 本轮就误报了一次 ★）★
// ⇒ ⇒ ★ 改成「**主档 ＋ 归档档**里带锚引用的**累计数**」★
// ⇒ ⇒ ★ 归档**搬得走**引用、★ 但搬不走**锚** ★ ★
// ⇒ ⇒ ★ 这才是「本车道补的锚不许随归档消失」的可判定形式 ★ ★
//
// ★ 而「每处引用都必须带锚」（★ C4 ★）**仍然只对主档生效** ★
// ⇒ 归档档里那些**历史快照**的老引用（★ 大多没锚 ★）**不受** C4 约束 ★
const agentsMdLineRefMinAnchored = 27

// agentsMdLineRefPattern 抽「行号锚」（★ 有没有 `#锚` 都抽 ★）。
//
// ★ 刻意**分成两组**（★ 带锚的 ＋ 不带锚的 ★）⇒ ★ 门才有办法区分
// ★ 「**已补锚**」与「**忘了补锚**」★（★ C4 ★）。
var agentsMdLineRefPattern = regexp.MustCompile(
	`([A-Za-z0-9_./\-]+\.(?:go|sql|ts|tsx|js|mjs|sh|yml|yaml|md|py|toml|json)):(\d+)(?:-(\d+))?`)

// agentsMdLineRefAnchorPattern 抽「**复合锚**」（★ 行号 ＋ `#符号` ★）。
var agentsMdLineRefAnchorPattern = regexp.MustCompile(
	`([A-Za-z0-9_./\-]+\.(?:go|sql|ts|tsx|js|mjs|sh|yml|yaml|md|py|toml|json)):(\d+)(?:-(\d+))?#([A-Za-z0-9_\-]+)`)

// agentsMdLineRef 是抽出来的一处行号引用。
type agentsMdLineRef struct {
	Path   string
	Start  int
	End    int    // ★ Start == End 表示单行 ★
	Anchor string // ★ 空 ⇒ 没补锚 ★
	Line   int    // ★ 主档里的行号（★ 报错时用 ★）
	Text   string
}

// extractAgentsMdLineRefs 抽取主档里的全部行号引用。
func extractAgentsMdLineRefs(text string) []agentsMdLineRef {
	lines := strings.Split(text, "\n")
	var refs []agentsMdLineRef
	for i, ln := range lines {
		for _, m := range agentsMdLineRefPattern.FindAllStringSubmatchIndex(ln, -1) {
			path := ln[m[2]:m[3]]
			start, _ := strconv.Atoi(ln[m[4]:m[5]])
			end := start
			if m[6] >= 0 {
				end, _ = strconv.Atoi(ln[m[6]:m[7]])
			}
			anchor := ""
			rest := ln[m[1]:]
			if strings.HasPrefix(rest, "#") {
				if mm := regexp.MustCompile(`^#([A-Za-z0-9_\-]+)`).FindStringSubmatch(rest); mm != nil {
					anchor = mm[1]
				}
			}
			refs = append(refs, agentsMdLineRef{
				Path: path, Start: start, End: end, Anchor: anchor, Line: i + 1, Text: strings.TrimSpace(ln),
			})
		}
	}
	return refs
}

// agentsMdLineRefJudge 是判据的**全部**规则（★ 纯函数：★ 引用集合 → 违例列表 ★）。
//
// ★ 抽成纯函数是为了让**负控夹具**与**真实主档**走**同一条路**
// ⇒ ⇒ 「夹具绿了但真实台账红」这种自欺被排除 ★（★ 沿 L246 轮纪律 ★）。
func agentsMdLineRefJudge(refs []agentsMdLineRef, root string) []string {
	var violations []string

	for _, r := range refs {
		tag := fmt.Sprintf("%s:%d", r.Path, r.Start)
		if r.End != r.Start {
			tag = fmt.Sprintf("%s:%d-%d", r.Path, r.Start, r.End)
		}
		tag = fmt.Sprintf("%s（主档第 %d 行）", tag, r.Line)

		// ── C4：必须有符号锚 ──
		if r.Anchor == "" {
			violations = append(violations, fmt.Sprintf(
				"%s：行号锚**没有复合锚**⇒ ★ 写成 `%s#符号`（★ 行号会漂、★ 符号不会 ★）★", tag, r.Path))
			continue
		}

		// ── C2：路径必须可解析（★ 裸文件名必须唯一 ★）──
		rel, ambig := agentsMdResolvePath(r.Path, root)
		if ambig != "" {
			violations = append(violations, fmt.Sprintf(
				"%s：裸文件名 `%s` 在仓里有 **%d** 个同名（%s）⇒ ★ **歧义** ⇒ ★ 请补全路径 ★",
				tag, r.Path, len(strings.Split(ambig, ",")), ambig))
			continue
		}
		if rel == "" {
			violations = append(violations, fmt.Sprintf(
				"%s：路径 `%s` 在仓里不存在 ⇒ ★ 引用指向了不存在的文件 ★", tag, r.Path))
			continue
		}

		// ── C3：行号必须有效 ──
		body, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			violations = append(violations, fmt.Sprintf("%s：读 %s 失败：%v", tag, rel, err))
			continue
		}
		fileLines := strings.Split(string(body), "\n")
		total := len(fileLines)
		if r.Start < 1 || r.Start > total {
			violations = append(violations, fmt.Sprintf(
				"%s：%s 只有 %d 行，行号 %d 越界 ⇒ ★ 行号锚已失效 ★", tag, rel, total, r.Start))
			continue
		}
		if r.End < r.Start || r.End > total {
			violations = append(violations, fmt.Sprintf(
				"%s：%s 只有 %d 行，区间 %d-%d 越界 ⇒ ★ 行号锚已失效 ★", tag, rel, total, r.Start, r.End))
			continue
		}

		// ── C5：符号必须仍在位 ──
		absPath := filepath.Join(root, rel)
		if ranges, ok := agentsMdGoSymbolRange(absPath, r.Anchor); ok {
			lo, hi := r.Start, r.End
			if hi < lo {
				lo, hi = hi, lo
			}
			inside := false
			for _, rg := range ranges {
				if hi >= rg[0] && lo <= rg[1] {
					inside = true
					break
				}
			}
			if !inside {
				violations = append(violations, fmt.Sprintf(
					"%s：锚 `%s` 在 %s 里是第 %d-%d 行的符号，★ 而引用行 %d-%d **不在它体内** ⇒ "+
						"★ 引用指错了地方（★ 或者那个符号已改名 ★）★",
					tag, r.Anchor, rel, ranges[0][0], ranges[0][1], r.Start, r.End))
			}
			continue
		}
		// ★★ Python 同款（★ `def` / `class` ⇒ 符号区间 ★）★★
		// ★ 与 Go 分支**同构**：★ 引用行必须落在该 `def` / `class` 的体内 ★
		if ranges, ok := agentsMdPythonSymbolRange(absPath, r.Anchor); ok {
			lo, hi := r.Start, r.End
			if hi < lo {
				lo, hi = hi, lo
			}
			inside := false
			for _, rg := range ranges {
				if hi >= rg[0] && lo <= rg[1] {
					inside = true
					break
				}
			}
			if !inside {
				violations = append(violations, fmt.Sprintf(
					"%s：锚 `%s` 在 %s 里是第 %d-%d 行的 Python 符号（★ `def` / `class` ★），★ 而引用行 %d-%d **不在它体内** ⇒ "+
						"★ 引用指错了地方（★ 或者那个符号已改名 ★）★",
					tag, r.Anchor, rel, ranges[0][0], ranges[0][1], r.Start, r.End))
			}
			continue
		}
		// ★ Python 的标识符锚（★ 锚不是 `def` / `class` ★）⇒ ★ 退到
		// ★ 「**引用行所在的那一层 Python 块里必须含这个文本**」★
		// ★ ⇒ ★ **不再受「±3 行」限制** ⇒ ★ 函数体内部的编辑不再顶红这处引用 ★
		if scopes, ok := agentsMdPythonScopeChain(absPath, r.Start); ok {
			found := false
			for _, rg := range scopes {
				for i := rg[0]; i <= rg[1] && i <= total; i++ {
					if agentsMdContainsWord(fileLines[i-1], r.Anchor) {
						found = true
						break
					}
				}
				if found {
					break
				}
			}
			if !found {
				violations = append(violations, fmt.Sprintf(
					"%s：锚 `%s` 在 %s 里既不是 Go 符号、★ 也不是 Python 的 `def` / `class` 符号、★ 而引用行所在的 Python 块（★ 第 %d-%d 行 ★）里**找不到这个标识符**（★ 按词匹配、★ 前缀不算命中 ★）⇒ "+
						"★ 锚已失效（★ 符号改名 / 代码改写 / 锚写错 ★）★",
					tag, r.Anchor, rel, scopes[0][0], scopes[0][1]))
			}
			continue
		}
		// ★ 锚不是该文件里的 Go 符号 ⇒ ★ 退到「行内含锚文本」口径 ★
		found := false
		for i := r.Start; i <= r.End+3 && i <= total; i++ {
			if strings.Contains(fileLines[i-1], r.Anchor) {
				found = true
				break
			}
		}
		if !found {
			violations = append(violations, fmt.Sprintf(
				"%s：锚 `%s` 在 %s 里既不是 Go 符号、★ 也不是 Python 的 `def` / `class` 符号、★ 引用行（及其后 3 行）里也**找不到这个文本** ⇒ "+
					"★ 锚已失效（★ 符号改名 / 代码改写 / 锚写错 ★）★",
				tag, r.Anchor, rel))
		}
	}

	sort.Strings(violations)
	return violations
}

// agentsMdResolvePath 把引用里的路径解析成仓库相对路径。
//
// ★ 返回（相对路径, 歧义列表）；★ 相对路径为空且歧义为空 ⇒ **文件不存在** ★。
func agentsMdResolvePath(path, root string) (string, string) {
	clean := strings.TrimPrefix(path, "./")
	if filepath.IsAbs(clean) {
		return "", ""
	}
	if _, err := os.Stat(filepath.Join(root, clean)); err == nil {
		return clean, ""
	}
	// ★ 裸文件名 ⇒ ★ 唯一命中才算（★ 仓里 `handler.go` 有 11 个同名 ★）★
	base := filepath.Base(clean)
	if strings.Contains(clean, "/") {
		// ★ 带目录但没命中 ⇒ **不是**裸文件名（★ 不做 basename 兜底 ★）
		// ★ ⇒ 否则 `go/file.go` 会悄悄落到 `internal/sessioncontext/file.go` ★
		return "", ""
	}
	var hits []string
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			base2 := filepath.Base(p)
			if base2 == ".git" || base2 == "vendor" || base2 == "node_modules" || base2 == "dist" || base2 == "build" {
				return filepath.SkipDir
			}
			return nil
		}
		if info.Name() == base {
			hits = append(hits, filepath.ToSlash(filepath.Join(p)))
		}
		return nil
	})
	rel := make([]string, 0, len(hits))
	for _, h := range hits {
		rel = append(rel, strings.TrimPrefix(h, root+"/"))
	}
	sort.Strings(rel)
	if len(rel) == 1 {
		return rel[0], ""
	}
	if len(rel) > 1 {
		return "", strings.Join(rel, ",")
	}
	return "", ""
}

// agentsMdGoSymbolRange 找目标文件里某个 Go 符号（★ `func` / `type` ★）的定义区间。
//
// ★ 返回（起始行, 结束行, 是否找到）；★ 结束行按「下一个顶层声明前一行」算。
func agentsMdGoSymbolRange(path, symbol string) ([][2]int, bool) {
	if !strings.HasSuffix(path, ".go") {
		return nil, false
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, false
	}
	// ★ 先收集所有顶层声明的起始行（★ 用来算「下一个顶层声明」★）★
	var topStarts []int
	for _, d := range f.Decls {
		topStarts = append(topStarts, fset.Position(d.Pos()).Line)
	}
	sort.Ints(topStarts)

	// ★ 刻意**允许方法**（★ 带 receiver 的 func ★）：★ 仓里的锚多半是
	// ★ `func (h *Handler) handleProxyStatus(...)` 这种形态 ★
	// ★ ⇒ ★ 只认顶层函数 ⇒ ★ **所有方法锚都会被误判成「不是符号」** ★
	find := func(name string) [][2]int {
		var out [][2]int
		for _, d := range f.Decls {
			switch decl := d.(type) {
			case *ast.FuncDecl:
				if decl.Name.Name != name {
					continue
				}
				start := fset.Position(decl.Pos()).Line
				end := start
				for _, ts := range topStarts {
					if ts > start {
						end = ts - 1
						break
					}
				}
				out = append(out, [2]int{start, end})
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok || ts.Name.Name != name {
						continue
					}
					start := fset.Position(decl.Pos()).Line
					end := start
					for _, t2 := range topStarts {
						if t2 > start {
							end = t2 - 1
							break
						}
					}
					out = append(out, [2]int{start, end})
				}
			}
		}
		return out
	}

	ranges := find(symbol)
	if len(ranges) == 0 {
		return nil, false
	}
	return ranges, true
}

// ── ★★ Python 侧的符号解析（★ C5 的 Python 分支 ★） ──────────────────
//
// ★ **为什么要有这一段（★ L372 轮登记的处置候选② ★）**：★
// ★ 台账里的行号引用、★ 锚只有两种能解析的东西：★ **Go 符号**（★ `func` / `type` ★）
// ★ 与**纯文本**（★ 变量名 / 关键字 ★）★ ⇒ ★ 而 Python 文件里**没有 Go 符号可锚**
// ★ ⇒ ★ 门只能退到「引用行**及其后 3 行**必须含锚文本」★ ⇒ ★ **那是个 ±3 行的窗口**
// ★ ⇒ ★ **「Python 的行号引用每次编辑都得订正」这条边界**（★ L372 块 §⑨ 登记 ★）
// ★ 就是这么来的 ★
//
// ★ **这一段把两种口径补齐（★ 与 Go 分支**同构** ★）**：★
//
//	① **锚能解析成 Python 的 `def` / `class`** ⇒ ★ 引用行必须**落在该符号的体内**
//	   （★ 与 Go 分支**完全同款** ★）★
//	② **锚不是 `def` / `class`（★ 标识符锚 ★）** ⇒ ★ 退到
//	   「**引用行所在的那一层 Python 块（★ 函数体 ★）里必须含这个文本**」
//	   ⇒ ★ **不再受「±3 行」限制** ⇒ ★ **函数体内部的编辑不再顶红这处引用** ★
//
// ★ **诚实边界（★ 不许把「不判」读成「对」 ★）**：★
// ★ **① 块内指错具体一行 ⇒ 本门看不见**（★ 与 Go 分支**同款边界** ★）：★
// ★ 　 引用行仍在同一函数体内、★ 但指的是**另一条语句** ⇒ ★ 绿 ★
// ★ **② 这不是 Python 解释器**（★ 是**行级扫描器** ★）：★ 它按
// ★ 「缩进 ＋ 括号深度 ＋ 字符串状态」判定块边界 ⇒ ★ **语义级**的 Python 语法
// ★ （★ 例如 `match` 语句、★ 类型别名 ★）不在覆盖内 ★
// ★ **③ 只认 `def` / `class`**（★ 不认 `lambda`、★ 不认赋值出来的函数对象 ★）

// agentsMdPyLine 是 Python 源码**单行**的扫描结果。
type agentsMdPyLine struct {
	text        string // ★ 行文本（★ 已去掉行尾 `\r` ★）
	indent      int    // ★ 前导空白字符数 ★
	stmtStart   bool   // ★ 是「语句起始行」（★ 判定块边界用 ★）
	commentOnly bool   // ★ 整行只有注释 ★
}

// agentsMdPyDefRe 匹配 Python 的 `def` / `class` 定义行（★ 含 `async def` ★）。
var agentsMdPyDefRe = regexp.MustCompile(`^[ \t]*(?:async[ \t]+)?(?:def|class)[ \t]+([A-Za-z_][A-Za-z0-9_]*)`)

// agentsMdPyScope 是一个 Python 块（★ `def` / `class` 连同它的函数体 ★）的行区间。
type agentsMdPyScope struct {
	name   string
	start  int // ★ 1 基行号（★ 含紧挨着的装饰器行 ★）
	end    int // ★ 1 基行号（★ 块内最后一行非空行 ★）
	indent int
}

// agentsMdPyScan 逐行扫描 Python 源码（★ 行级扫描器、★ 不是解释器 ★）。
//
// ★ 状态机只管三件事：★ **字符串状态**（★ 单引号 / 双引号 / 三引号 ★）、
// ★ **括号深度**（★ 多行签名不能被当成块结束 ★）、★ **注释行**（★ 不结束块 ★）。
func agentsMdPyScan(lines []string) []agentsMdPyLine {
	out := make([]agentsMdPyLine, len(lines))
	const (
		stCode = iota
		stString
		stTriple
	)
	state := stCode
	var quote byte
	depth := 0
	for i, raw := range lines {
		text := strings.TrimSuffix(raw, "\r")
		li := agentsMdPyLine{text: text}
		trimmed := strings.TrimLeft(text, " \t")
		li.indent = len(text) - len(trimmed)
		// ★ 行首状态快照（★ 用来判「这一行是不是语句的起点」★）
		lineStartState, lineStartDepth := state, depth
		if lineStartState == stCode && strings.HasPrefix(trimmed, "#") {
			li.commentOnly = true
		}
		for j := 0; j < len(text); j++ {
			c := text[j]
			switch state {
			case stCode:
				switch {
				case c == '#':
					j = len(text) // ★ 整行其余都是注释 ★
				case c == '"' || c == '\'':
					if strings.HasPrefix(text[j:], strings.Repeat(string(c), 3)) {
						state = stTriple
						quote = c
						j += 2
					} else {
						state = stString
						quote = c
					}
				case c == '(' || c == '[' || c == '{':
					depth++
				case c == ')' || c == ']' || c == '}':
					depth--
				}
			case stString:
				if c == '\\' {
					j++
				} else if c == quote {
					state = stCode
				}
			case stTriple:
				if strings.HasPrefix(text[j:], strings.Repeat(string(quote), 3)) {
					state = stCode
					j += 2
				}
			}
		}
		li.stmtStart = lineStartState == stCode && lineStartDepth == 0 &&
			trimmed != "" && !li.commentOnly
		out[i] = li
	}
	return out
}

// agentsMdPyScopes 解析出文件里全部的 `def` / `class` 块（★ 含嵌套 ★）。
func agentsMdPyScopes(lines []string) []agentsMdPyScope {
	scan := agentsMdPyScan(lines)
	var scopes []agentsMdPyScope
	for i := range scan {
		if !scan[i].stmtStart {
			continue
		}
		m := agentsMdPyDefRe.FindStringSubmatch(scan[i].text)
		if m == nil {
			continue
		}
		name := m[1]
		indent := scan[i].indent
		// ★ 块结束：★ 往后第一个「语句起始行」且缩进 ≤ 本块缩进 ★
		// ★ （★ `end` 一律是 **1 基行号** ★）
		end := len(lines)
		for j := i + 1; j < len(lines); j++ {
			if scan[j].stmtStart && scan[j].indent <= indent {
				end = j // ★ 下一条语句的 1 基行号是 j+1、★ 本块最后一行就是 j ★
				break
			}
		}
		for end > i+1 && strings.TrimSpace(scan[end-1].text) == "" {
			end--
		}
		// ★ 起点：★ 把紧挨着的装饰器行并进来（★ 装饰器属于这个符号 ★）
		start := i + 1
		for start-1 > 0 && strings.HasPrefix(strings.TrimSpace(scan[start-2].text), "@") {
			start--
		}
		scopes = append(scopes, agentsMdPyScope{
			name: name, start: start, end: end, indent: indent,
		})
	}
	return scopes
}

// agentsMdPythonSymbolRange 找 Python 文件里某个 `def` / `class` 的定义区间。
//
// ★ 与 `agentsMdGoSymbolRange` **同构**：★ 返回（行区间列表, 是否找到）★
func agentsMdPythonSymbolRange(path, symbol string) ([][2]int, bool) {
	if !strings.HasSuffix(path, ".py") {
		return nil, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	lines := strings.Split(string(b), "\n")
	var out [][2]int
	for _, s := range agentsMdPyScopes(lines) {
		if s.name == symbol {
			out = append(out, [2]int{s.start, s.end})
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// agentsMdPythonScopeChain 找**包含某一行**的那些 Python 块（★ 返回最外层那一块 ★）。
//
// ★ 最外层块的行区间覆盖所有内层块 ⇒ ★ 「锚文本必须出现在引用行所在的
// ★ **那一层函数体**里」就是按它判的 ★
func agentsMdPythonScopeChain(path string, line int) ([][2]int, bool) {
	if !strings.HasSuffix(path, ".py") {
		return nil, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	lines := strings.Split(string(b), "\n")
	var out [][2]int
	for _, s := range agentsMdPyScopes(lines) {
		if line >= s.start && line <= s.end {
			out = append(out, [2]int{s.start, s.end})
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	best := out[0]
	for _, rg := range out[1:] {
		if rg[1]-rg[0] > best[1]-best[0] {
			best = rg
		}
	}
	return [][2]int{best}, true
}

// agentsMdContainsWord 判断一行里是否**以标识符的形式**含该词。
//
// ★ **为什么不是 `strings.Contains`**（★ 这是本轮被自己的负控逼出来的 ★）：★
// ★ 裸子串匹配会把「**改名后前缀仍匹配**」当成命中 ⇒ ★
// ★ 例如符号 `inner` 被改名成 `inner_v2` ⇒ ★ 裸子串仍能匹配上 `inner_v2`
// ★ ⇒ ★ **真缺陷会被静默放过** ★ ⇒ ⇒ ★ 这里按**词边界**判（★ 前后不是标识符字符 ★）。
func agentsMdContainsWord(line, word string) bool {
	if word == "" {
		return false
	}
	for i := 0; i+len(word) <= len(line); i++ {
		if line[i:i+len(word)] != word {
			continue
		}
		beforeOK := i == 0 || !agentsMdIdentChar(line[i-1])
		afterOK := i+len(word) == len(line) || !agentsMdIdentChar(line[i+len(word)])
		if beforeOK && afterOK {
			return true
		}
	}
	return false
}

// agentsMdIdentChar 判断该字节是不是标识符字符（★ 字母 / 数字 / 下划线 ★）。
func agentsMdIdentChar(c byte) bool {
	return c == '_' ||
		(c >= '0' && c <= '9') ||
		(c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z')
}

// ── 门 ────────────────────────────────────────────────────────────────

func repoRootAgentsMdLineRef(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// TestAgentsMdLineRefsAreCompositeAnchored 是本门的主判据。
//
// ★ 读数必须写明**对应哪棵树**：★ 本门读的是**当前工作树**里的主档与源码 ★
func TestAgentsMdLineRefsAreCompositeAnchored(t *testing.T) {
	root := repoRootAgentsMdLineRef(t)
	b, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		t.Fatalf("读主档失败：%v", err)
	}
	refs := extractAgentsMdLineRefs(string(b))
	if len(refs) == 0 {
		t.Fatalf("抽取器抽出 0 处引用 ⇒ 门会恒绿（★ 假绿 ★）")
	}
	anchored := 0
	for _, r := range refs {
		if r.Anchor != "" {
			anchored++
		}
	}
	t.Logf("台账行号引用读数：共 %d 处、**带复合锚** %d 处", len(refs), anchored)
	// ★ C1：抽取器不许退化（★ 口径是**累计**的：★ 主档 ＋ 归档档 ★）★
	arcAnchored := 0
	if ab, err := os.ReadFile(filepath.Join(root, "AGENTS-archive-20261031.md")); err == nil {
		for _, r := range extractAgentsMdLineRefs(string(ab)) {
			if r.Anchor != "" {
				arcAnchored++
			}
		}
	}
	total := anchored + arcAnchored
	t.Logf("★ 累计带锚引用：主档 %d ＋ 归档档 %d ＝ **%d**（★ 下限 %d ★）",
		anchored, arcAnchored, total, agentsMdLineRefMinAnchored)
	if total < agentsMdLineRefMinAnchored {
		t.Errorf("累计带锚引用只有 %d 处（主档 %d ＋ 归档档 %d、★ 下限 %d）⇒ ★ 抽取器退化了 ★",
			total, anchored, arcAnchored, agentsMdLineRefMinAnchored)
	}
	for _, v := range agentsMdLineRefJudge(refs, root) {
		t.Errorf("台账行号引用违例：%s", v)
	}
}

// TestAgentsMdLineRefJudgeHasTeeth 是本门的**负控**（★ 门自己有牙的证明 ★）。
func TestAgentsMdLineRefJudgeHasTeeth(t *testing.T) {
	root := repoRootAgentsMdLineRef(t)

	// ★ ① 抽取器自检：★ 合成文本必须能抽出带锚与不带锚两种 ★
	sample := "见 `admin/proxy.go:1131#handleProxyStatus` 与 `admin/logs.go:362` 两处"
	refs := extractAgentsMdLineRefs(sample)
	if len(refs) != 2 {
		t.Fatalf("负控①：抽取器应抽出 2 处、实得 %d 处", len(refs))
	}
	if refs[0].Anchor != "handleProxyStatus" {
		t.Errorf("负控①：第 1 处锚应是 handleProxyStatus、实得 %q", refs[0].Anchor)
	}
	if refs[1].Anchor != "" {
		t.Errorf("负控①：第 2 处不该有锚、实得 %q", refs[1].Anchor)
	}

	// ★ ② 缺锚 ⇒ 红（C4）★
	v := agentsMdLineRefJudge([]agentsMdLineRef{
		{Path: "admin/proxy.go", Start: 1131, End: 1131, Line: 1},
	}, root)
	if !agentsMdContains(v, "没有复合锚") {
		t.Errorf("负控②：缺锚 ⇒ 必须报红、却没报（或报的不是这件事）：%v", v)
	}

	// ★ ③ 路径不存在 ⇒ 红（C2）★
	v = agentsMdLineRefJudge([]agentsMdLineRef{
		{Path: "no/such/file.go", Start: 1, End: 1, Anchor: "x", Line: 1},
	}, root)
	if !agentsMdContains(v, "不存在") {
		t.Errorf("负控③：路径不存在 ⇒ 必须报红、却没报：%v", v)
	}

	// ★ ④ 行号越界 ⇒ 红（C3）★
	v = agentsMdLineRefJudge([]agentsMdLineRef{
		{Path: "admin/proxy.go", Start: 999999, End: 999999, Anchor: "handleProxyStatus", Line: 1},
	}, root)
	if !agentsMdContains(v, "越界") {
		t.Errorf("负控④：行号越界 ⇒ 必须报红、却没报：%v", v)
	}

	// ★ ⑤ 符号改名 ⇒ 红（C5）★ —— ★ 锚在文件里既不是符号、行内也没有该文本 ★
	v = agentsMdLineRefJudge([]agentsMdLineRef{
		{Path: "admin/proxy.go", Start: 1131, End: 1131, Anchor: "handleProxyStatusX", Line: 1},
	}, root)
	if !agentsMdContains(v, "锚已失效") {
		t.Errorf("负控⑤：符号改名 ⇒ 必须报红、却没报：%v", v)
	}

	// ★ ⑥ 行号落在符号区间之外 ⇒ 红（C5）★ ——
	//　　（★ `admin/proxy.go` 里 `handleProxyStatus` 不在第 10 行 ★）
	v = agentsMdLineRefJudge([]agentsMdLineRef{
		{Path: "admin/proxy.go", Start: 10, End: 10, Anchor: "handleProxyStatus", Line: 1},
	}, root)
	if !agentsMdContains(v, "不在它体内") {
		t.Errorf("负控⑥：引用行不在符号体内 ⇒ 必须报红、却没报：%v", v)
	}

	// ★ ⑦ 裸文件名歧义 ⇒ 红（C2）★
	//　　（★ 仓里 `handler.go` 有 **11** 个同名 ★）
	v = agentsMdLineRefJudge([]agentsMdLineRef{
		{Path: "handler.go", Start: 1, End: 1, Anchor: "x", Line: 1},
	}, root)
	if !agentsMdContains(v, "歧义") {
		t.Errorf("负控⑦：裸文件名歧义 ⇒ 必须报红、却没报：%v", v)
	}

	// ★ ⑧ 一条**真的合规**的引用 ⇒ 不得被报 ★
	v = agentsMdLineRefJudge([]agentsMdLineRef{
		{Path: "admin/proxy.go", Start: 1131, End: 1131, Anchor: "handleProxyStatus", Line: 1},
	}, root)
	if len(v) != 0 {
		t.Errorf("负控⑧：合规引用不得被报、却报了：%v", v)
	}
}

// agentsMdContains 判断违例列表里有没有含该子串的一条。
func agentsMdContains(violations []string, sub string) bool {
	for _, v := range violations {
		if strings.Contains(v, sub) {
			return true
		}
	}
	return false
}

// ── ★★ Python 分支的负控（★ L373 轮 ★） ────────────────────────────

// agentsMdPythonFixture 是负控用的 Python 夹具（★ 覆盖解析器的边界形态 ★）。
//
// ★ 刻意埋了六种形态：★ ① **三引号文档字符串里有缩进为 0 的行**（★ 若不跟踪字符串状态、
// ★ 它会被当成语句、★ 块会提前结束 ★）★ ② **嵌套 `def`** ★ ③ **`async def`** ★
// ★ ④ **`class` ＋ 方法** ★ ⑤ **多行签名**（★ 若不跟踪括号深度、★ 签名续行会被当成
// ★ 块结束 ★）★ ⑥ **装饰器**（★ 装饰器行属于这个符号 ★）
const agentsMdPythonFixture = `import os

TOP_CONST = 1


def outer(alpha):
    """outer 的文档字符串。
这一行缩进是 0，★ 但它在三引号字符串里、★ 不是语句 ★
    """
    def inner(beta):
        return beta + alpha
    result = inner(2)
    return result


async def fetch_all(urls):
    for u in urls:
        await get(u)
    return urls


class Thing:
    attr = 1

    def method(self):
        return self.attr


def multiline(
    first,
    second,
):
    total = first + second
    return total


@decorate
def decorated(x):
    return x * 2


module_level = 3
`

// agentsMdPythonShellFixture 是负控用的 shell 夹具（★ 证明「±3 行窗口」那条口径
// ★ **仍然只对没有符号的文件生效**、★ 本轮没有把它放宽 ★）。
const agentsMdPythonShellFixture = `#!/bin/sh
# TOKEN 在这里
TOKEN=1
f1=1
f2=1
f3=1
f4=1
f5=1
f6=1
f7=1
f8=1
f9=1
f10=1
`

// agentsMdFixtureLine 返回夹具里含该文本的第一行的行号（★ 1 基 ★）。
func agentsMdFixtureLine(t *testing.T, lines []string, needle string) int {
	t.Helper()
	for i, l := range lines {
		if strings.Contains(l, needle) {
			return i + 1
		}
	}
	t.Fatalf("夹具里找不到 %q", needle)
	return 0
}

// TestAgentsMdPythonSymbolScopeIsExact 断言**解析器本身**把块边界算准。
//
// ★ 这一条是后面所有负控的地基：★ 块边界算错 ⇒ 负控的绿红全是假的 ★
func TestAgentsMdPythonSymbolScopeIsExact(t *testing.T) {
	lines := strings.Split(agentsMdPythonFixture, "\n")
	scopes := agentsMdPyScopes(lines)
	got := map[string][2]int{}
	for _, s := range scopes {
		if _, dup := got[s.name]; !dup {
			got[s.name] = [2]int{s.start, s.end}
		}
	}
	want := map[string][2]int{
		// ★ 文档字符串里那行缩进为 0、★ 但它在字符串里 ⇒ ★ 块不能在那里结束 ★
		"outer": {
			agentsMdFixtureLine(t, lines, "def outer(alpha):"),
			agentsMdFixtureLine(t, lines, "    return result"),
		},
		// ★ 嵌套 `def` ⇒ ★ 自己的块只到下一条同级语句 ★
		"inner": {
			agentsMdFixtureLine(t, lines, "def inner(beta):"),
			agentsMdFixtureLine(t, lines, "        return beta + alpha"),
		},
		// ★ `async def` 与 `class` 一视同仁 ★
		"fetch_all": {
			agentsMdFixtureLine(t, lines, "async def fetch_all(urls):"),
			agentsMdFixtureLine(t, lines, "    return urls"),
		},
		"Thing": {
			agentsMdFixtureLine(t, lines, "class Thing:"),
			agentsMdFixtureLine(t, lines, "        return self.attr"),
		},
		"method": {
			agentsMdFixtureLine(t, lines, "    def method(self):"),
			agentsMdFixtureLine(t, lines, "        return self.attr"),
		},
		// ★ 多行签名 ⇒ ★ 签名续行不是块结束 ★
		"multiline": {
			agentsMdFixtureLine(t, lines, "def multiline("),
			agentsMdFixtureLine(t, lines, "    return total"),
		},
		// ★ 装饰器行属于这个符号 ⇒ ★ 起点是装饰器那一行 ★
		"decorated": {
			agentsMdFixtureLine(t, lines, "@decorate"),
			agentsMdFixtureLine(t, lines, "    return x * 2"),
		},
	}
	for name, w := range want {
		g, ok := got[name]
		if !ok {
			t.Errorf("负控·解析器：夹具里没解析出 `%s` 这个块", name)
			continue
		}
		if g != w {
			t.Errorf("负控·解析器：`%s` 的块应是 %d-%d、实得 %d-%d", name, w[0], w[1], g[0], g[1])
		}
	}
}

// TestAgentsMdPythonAnchorHasTeeth 是 Python 分支的**负控**（★ 门自己有牙的证明 ★）。
func TestAgentsMdPythonAnchorHasTeeth(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "fixture.py"),
		[]byte(agentsMdPythonFixture), 0o644); err != nil {
		t.Fatalf("写夹具失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "fixture.sh"),
		[]byte(agentsMdPythonShellFixture), 0o644); err != nil {
		t.Fatalf("写夹具失败：%v", err)
	}
	lines := strings.Split(agentsMdPythonFixture, "\n")
	lnInnerDef := agentsMdFixtureLine(t, lines, "def inner(beta):")
	lnResult := agentsMdFixtureLine(t, lines, "result = inner(2)")
	lnReturnBeta := agentsMdFixtureLine(t, lines, "        return beta + alpha")
	lnReturnUrls := agentsMdFixtureLine(t, lines, "    return urls")
	lnReturnAttr := agentsMdFixtureLine(t, lines, "        return self.attr")
	lnTotal := agentsMdFixtureLine(t, lines, "    total = first + second")
	lnDecorated := agentsMdFixtureLine(t, lines, "    return x * 2")
	lnModule := agentsMdFixtureLine(t, lines, "module_level = 3")

	judge := func(path string, line int, anchor string) []string {
		return agentsMdLineRefJudge([]agentsMdLineRef{
			{Path: path, Start: line, End: line, Anchor: anchor, Line: 1},
		}, root)
	}
	mustGreen := func(what, path string, line int, anchor string) {
		t.Helper()
		if v := judge(path, line, anchor); len(v) != 0 {
			t.Errorf("负控·%s：这一处**应当合规**、却被报红：%v", what, v)
		}
	}
	mustRed := func(what, path string, line int, anchor, want string) {
		t.Helper()
		v := judge(path, line, anchor)
		if !agentsMdContains(v, want) {
			t.Errorf("负控·%s：必须报红（★ 要含 %q ★）、却没报（或报的不是这件事）：%v", what, want, v)
		}
	}

	// ★ ① `def` 锚：★ 引用行在函数体内 ⇒ 绿 ★
	mustGreen("① def 锚在体内", "fixture.py", lnResult, "outer")
	// ★ ② `def` 锚：★ 引用行跑到别的函数 ⇒ 红 ★
	mustRed("② def 锚跨函数", "fixture.py", lnReturnUrls, "outer", "不在它体内")
	// ★ ③ 嵌套 `def` 锚：★ 在它自己的体内 ⇒ 绿 ★
	mustGreen("③ 嵌套 def 锚在体内", "fixture.py", lnReturnBeta, "inner")
	// ★ ④ 嵌套 `def` 锚：★ 在外层函数里但不在它体内 ⇒ 红 ★
	mustRed("④ 嵌套 def 锚跨块", "fixture.py", lnResult, "inner", "不在它体内")
	// ★ ⑤ `async def` 与 `class` 与 `method` ⇒ 一视同仁 ★
	mustGreen("⑤ async def 锚在体内", "fixture.py", lnReturnUrls, "fetch_all")
	mustGreen("⑤ class 锚在体内", "fixture.py", lnReturnAttr, "Thing")
	mustRed("⑤ class 锚跨到模块级", "fixture.py", lnModule, "Thing", "不在它体内")
	mustGreen("⑤ method 锚在体内", "fixture.py", lnReturnAttr, "method")
	// ★ ⑥ 多行签名与装饰器 ⇒ 块边界不能被截断 ★
	mustGreen("⑥ 多行签名的块", "fixture.py", lnTotal, "multiline")
	mustGreen("⑥ 装饰器的块", "fixture.py", lnDecorated, "decorated")
	// ★ ⑦ 标识符锚：★ 与引用行**同一个函数体** ⇒ 绿（★ 不再受「±3 行」限制 ★）★
	mustGreen("⑦ 标识符锚同块", "fixture.py", lnResult, "result")
	// ★ ⑧ 标识符锚：★ 换个函数 ⇒ 红 ★
	mustRed("⑧ 标识符锚跨函数", "fixture.py", lnReturnUrls, "result", "锚已失效")
	// ★ ⑨ 模块级（★ 外面没有任何 `def` ★）⇒ 退到「±3 行窗口」★
	mustGreen("⑨ 模块级退到文本窗口", "fixture.py", lnModule, "module_level")
	// ★ ⑩ 锚在文件里根本不存在 ⇒ 红 ★
	mustRed("⑩ 锚不存在", "fixture.py", lnResult, "nowhere_at_all", "锚已失效")
	// ★ ⑪ ★★ 本轮改动的**判定性差异** ★★：★ 锚文本与引用行**相隔 6 行**、
	// ★ 但**同在一个函数体**里 ⇒ ★ 旧口径（★ ±3 行窗口 ★）会判红、★ 新口径判绿 ★
	mustGreen("⑪ 同块内相隔 6 行（★ 旧 ±3 窗口会判红 ★）", "fixture.py", lnResult, "alpha")
	// ★ ⑫ ★★ 诚实边界（★ 不许把「不判」读成「对」 ★）★★：★ 引用行仍在同一函数体内、
	// ★ 但指的是**另一条语句** ⇒ ★ 本门**看不见** ⇒ ★ 绿 ★
	mustGreen("⑫ 块内指错具体一行（★ 本门看不见、★ 属已知边界 ★）",
		"fixture.py", lnInnerDef, "alpha")
	// ★ ⑬ ★★ 本轮**没有**放宽的那条口径 ★★：★ shell 文件仍走「±3 行窗口」★
	mustRed("⑬ shell 仍走 ±3 行窗口", "fixture.sh", 13, "TOKEN", "锚已失效")
	// ★ ⑭ ★★ 词边界（★ 这条是本轮被自己的判据逼出来的 ★）★★：★ 锚只是某个
	// ★ 标识符的**前缀**（★ 裸子串能匹配上、★ 但它不是那个标识符 ★）⇒ ★ 必须判红 ★
	mustRed("⑭ 锚只是前缀（★ 裸子串会误判为命中 ★）", "fixture.py", lnReturnBeta, "inn", "锚已失效")
	// ★ ⑮ 同一个词按**词边界**匹配 ⇒ 绿（★ 证明 ⑭ 不是「一律判红」★）★
	mustGreen("⑮ 词边界匹配命中", "fixture.py", lnReturnBeta, "beta")
}
