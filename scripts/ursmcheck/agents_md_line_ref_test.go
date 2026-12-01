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
//	   （★ 否则（★ shell 之类没有符号的场景 ★）⇒ ★ 引用行**及其后 3 行**必须含锚文本 ★）。
//	C6 ★ **扫描器与判据都要有牙**：★ 抽取器自检 ＋ 6 类负控。
//
// # ★★ 覆盖范围的**诚实边界** ★
//
//	★ 本门只扫**主档** `AGENTS.md`；★ **归档档不扫**（★ `AGENTS-archive-20261031.md`
//	  里全是**历史快照** ⇒ ★ 用现行代码判它们是**错的口径** ★ ⇒ ★ handoff §5.1 第 2 项 ★）。
//	★ 本门**不判**「行号指的那一行内容对不对」⇒ ★ 只判「**还在那个符号里吗**」★
//	  ⇒ ★ 行号在符号体内但**指错具体一行**（★ 函数体内漂移 ★）⇒ ★ **本门看不见** ★
//	  ⇒ ★ **这是本门最诚实的一条边界** ★（★ 靠人核对 ★）。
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
		if ranges, ok := agentsMdGoSymbolRange(filepath.Join(root, rel), r.Anchor); ok {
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
				"%s：锚 `%s` 在 %s 里既不是 Go 符号、★ 引用行（及其后 3 行）里也**找不到这个文本** ⇒ "+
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
