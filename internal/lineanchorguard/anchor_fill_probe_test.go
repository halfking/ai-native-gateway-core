package lineanchorguard_test

// anchor_fill_probe_test.go —— 「无复合锚」族的**探针**（★ 2026-12-02 L295 轮新增 ★）
//
// ★★ 这道探针在量什么（★ 一句话 ★）★★：
//
// ★ handoff §5 第 1 项 ② 点名的「**给『无复合锚』的 1064 处补复合锚**」——
// ★ 本轮先把它从「一句待办」变成**可量的面**：★ 逐条算出「这一条到底能不能机械补锚」★
//
// ★★ **★ 而本轮开工前、★ 先做了一个决定性实验（★ 见 `TestProbeAnchorFormMatters` ★）★★**：
//
//	★ 形态 A：`admin/handler.go:1121#fpSlotsDefaultLimit`（★ **井号形式** ★）
//	  ⇒ ★ **落进「无复合锚」**（★ 与不写一模一样 ★）★
//	  ⇒ ★ **★ 所以「补复合锚」在 web-mobile 侧的真形式是【同行反引号包住 Go 符号】★★ ★
//	★ 形态 B：`admin/handler.go:1121` 的 `fpSlotsDefaultLimit`（★ **反引号形式** ★）
//	  ⇒ ★ 落进「精确命中」（★ 符号落在被引区间 ★）★
//
// ★⇒ ★ **⇒ 补锚不是「加个后缀」、★ 而是「把 Go 符号写进这一行」★** ★
//
// ★★ **本探针算的六类（★ 封闭词表 ★）★★：
//
//	★ `cover-exact`   —— ★ 被引区间**整个落在**某个顶层声明里（★ 覆盖符号唯一 ★）★
//	★                     ⇒ ★ **机械补锚 ①：★ 把覆盖符号写进这一行** ★
//	★ `cover-start`   —— ★ 被引区间的**起点**落在某个顶层声明里、★ 但范围尾部探出去了 ★
//	★                     ⇒ ★ **机械补锚 ①**（★ 同一符号、★ 而行号本身略有漂移 ★）★
//	★ `mention-only`  —— ★ 这一行**提到了**目标文件里的符号、★ 但**没有任何声明覆盖本区间** ★
//	★                     ⇒ ★ **不补**（★ 补了只会把「不判」变成「行号漂移」、★ 那是**假绿** ★）★
//	★ `stale-near`    —— ★ 本区间**不在任何声明里**、★ 但**离某个声明很近**（★ ≤3 行 ★）★
//	★                     ⇒ ★ **不补**（★ 这是行号漂移、★ 补锚会把漂移藏起来 ★）★
//	★ `no-cover`      —— ★ 本区间**不在任何声明里**、★ 附近也没有声明 ★
//	★                     ⇒ ★ **没有符号可锚** ⇒ ★ 需人工裁决 ★
//	★ `cover-mention` —— ★ 覆盖符号**本来就被这一行提到过**（★ 只是没加反引号 ★）★
//	★                     ⇒ ★ **机械补锚 ②：★ 把行里已有的那个词加上反引号** ★

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// ── 分类的封闭词表（★ 门会逐条校验 ★）──────────────────────────────

const (
	anchorClassCoverExact   = "cover-exact"
	anchorClassCoverStart   = "cover-start"
	anchorClassCoverMention = "cover-mention"
	anchorClassMentionOnly  = "mention-only"
	anchorClassStaleNear    = "stale-near"
	anchorClassNoCover      = "no-cover"
)

var knownAnchorClasses = []string{
	anchorClassCoverExact,
	anchorClassCoverStart,
	anchorClassCoverMention,
	anchorClassMentionOnly,
	anchorClassStaleNear,
	anchorClassNoCover,
}

// ── 顶层声明区间（★ 用 AST 算、★ 不靠正则 ★）───────────────────────

type declRange struct {
	Name  string
	Start int
	End   int
}

// anchorTopDecls 列出目标文件里**顶层声明**的区间。
//
// ★ ★★ **为什么必须按【spec】而不是按 GenDecl 登记 ★★ ★★：
//
// ★ 一个 `type (...)` / `var (...)` 块里会有**多个 spec**、★ 而整块的范围是**连成一片**的 ★
// ⇒ ★ 若按整块登记 ⇒ ★ 同一个区间会出现**多条记录** ⇒ ★ 「覆盖符号唯一」这条判据会被自己推翻 ★
// ⇒ ★ ⇒ ★ **⇒ 所以必须按 spec 逐条登记**（★ 每个 TypeSpec／ValueSpec 各占自己的区间 ★）★★
func anchorTopDecls(t *testing.T, root, rel string) []declRange {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	var out []declRange
	for _, d := range f.Decls {
		switch decl := d.(type) {
		case *ast.FuncDecl:
			start := fset.Position(decl.Pos()).Line
			end := fset.Position(decl.End()).Line
			out = append(out, declRange{Name: decl.Name.Name, Start: start, End: end})
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				start := fset.Position(spec.Pos()).Line
				end := fset.Position(spec.End()).Line
				switch s := spec.(type) {
				case *ast.TypeSpec:
					out = append(out, declRange{Name: s.Name.Name, Start: start, End: end})
				case *ast.ValueSpec:
					for _, n := range s.Names {
						out = append(out, declRange{Name: n.Name, Start: start, End: end})
					}
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// anchorCoveringDecl 找**覆盖起点行**的顶层声明（★ 至多一个 ★）。
//
// ★ 判据是「**起点行落在声明区间内**」而不是「整段区间落在里面」★
// ⇒ ★ 因为前端引用里的行号**常有轻微漂移**（★ 差 1–2 行 ★）★
// ⇒ ★ 而**起点**是「这条引用指着哪个声明」的关键信号 ★
func anchorCoveringDecl(decls []declRange, from int) (declRange, bool) {
	var hit declRange
	n := 0
	for _, d := range decls {
		if d.Start <= from && from <= d.End {
			hit = d
			n++
		}
	}
	return hit, n == 1
}

// anchorNearestDecl 找离 from 最近的声明（★ 用来识别「行号漂到声明旁边」★）。
func anchorNearestDecl(decls []declRange, from int) (declRange, int) {
	best := declRange{}
	bestDist := -1
	for _, d := range decls {
		var dist int
		switch {
		case from < d.Start:
			dist = d.Start - from
		case from > d.End:
			dist = from - d.End
		default:
			dist = 0
		}
		if bestDist < 0 || dist < bestDist {
			best, bestDist = d, dist
		}
	}
	return best, bestDist
}

// ── 行内标识符（★ 只认【没加反引号】的那些 ★）──────────────────────

var anchorBareIdentRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// anchorBareIdents 列出行里**没被反引号包住**的标识符（★ 及其出现次数 ★）。
//
// ★ ★★ **路径里的词必须排掉 ★★**：★ `admin/handler.go:1390` 这行里含有 `admin`／`handler`／`go`
// ⇒ ★ 若 `admin` 恰好是目标文件里某个声明的名字（★ 仓里真有 ★）⇒ ★ 它会变成「行里提到了符号」
// ⇒ ★ ⇒ ★ **⇒ 那纯属噪声、★ 会把分类带偏** ★★
func anchorBareIdents(line string, rawRef string) map[string]int {
	stripped := regexp.MustCompile("`[^`]*`").ReplaceAllString(line, " ")
	// ★ 把**引用原文**里的词也排掉（★ 路径与行号 ★）
	for _, w := range anchorBareIdentRe.FindAllString(rawRef, -1) {
		stripped = strings.ReplaceAll(stripped, w, " ")
	}
	out := map[string]int{}
	for _, m := range anchorBareIdentRe.FindAllString(stripped, -1) {
		if len(m) < 4 {
			continue
		}
		out[m]++
	}
	return out
}

// ── 注释/字符串跨度（★ 与 `cmd/tools/anchor-backfill` 的 `commentSpans` **同形** ★）──
//
// ★ ★★ **为什么这里要复刻一份（★ 而不是直接调工具的 ★）★★：
//
// ★ 工具在 `package main` 里、★ 没法被门包 import ⇒ ★ ⇒ ★ 所以这里**复刻**它的判定 ★
// ⇒ ★ ⇒ ★ **⇒ 两份实现互为对拍**：★ 本探针数出来的「注释内」条数必须与工具自己的读数**一致** ★
// ⇒ ★ ⇒ ★ **⇒ 一致即对拍、★ 不一致即某一份错了** ★★
func anchorCommentSpans(line string) [][2]int {
	var spans [][2]int
	i := 0
	for i < len(line) {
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
		if i+1 < len(line) && line[i] == '/' && line[i+1] == '/' {
			spans = append(spans, [2]int{i, len(line)})
			return spans
		}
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

// anchorInComment 判断列偏移是否落在注释内。
func anchorInComment(spans [][2]int, col int) bool {
	for _, s := range spans {
		if col >= s[0] && col < s[1] {
			return true
		}
	}
	return false
}

// ── 探针事实 ────────────────────────────────────────────────────────

type anchorFact struct {
	Key       string
	Target    string
	Class     string
	Symbol    string // ★ 机械补锚要写的符号（★ 空 = 不补 ★）
	From, To  int
	Raw       string
	Line      string
	Mentioned []string
	// InComment ＝ 这条引用**落在注释内**（★ 不在注释内 ⇒ 就是落在字符串里 ★）
	InComment bool
	// NameInRange ＝ 覆盖符号的**名字**是否出现在被引区间内（★ 是 ⇒ 补完是「精确命中」★）
	NameInRange bool
}

// anchorCollect 收集「无复合锚」族并逐条分类。
func anchorCollect(t *testing.T, root string) []anchorFact {
	t.Helper()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	findings, err := repo.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	srcCache := map[string][]string{}
	readLines := func(rel string) []string {
		if v, ok := srcCache[rel]; ok {
			return v
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			srcCache[rel] = nil
			return nil
		}
		v := strings.Split(string(b), "\n")
		srcCache[rel] = v
		return v
	}
	declCache := map[string][]declRange{}
	decls := func(rel string) []declRange {
		if v, ok := declCache[rel]; ok {
			return v
		}
		v := anchorTopDecls(t, root, rel)
		declCache[rel] = v
		return v
	}

	var out []anchorFact
	for _, f := range findings {
		if f.Bucket != lineanchorguard.BucketNoAnchor {
			continue
		}
		rel := filepath.Join("web-mobile/src", filepath.FromSlash(f.Ref.File))
		lines := readLines(rel)
		var text string
		if f.Ref.Line-1 >= 0 && f.Ref.Line-1 < len(lines) {
			text = lines[f.Ref.Line-1]
		}
		dl := decls(f.Target)
		names := map[string]bool{}
		for _, d := range dl {
			names[d.Name] = true
		}
		mentioned := []string{}
		for id := range anchorBareIdents(text, f.Ref.Raw) {
			if names[id] {
				mentioned = append(mentioned, id)
			}
		}
		sort.Strings(mentioned)

		cover, hasCover := anchorCoveringDecl(dl, f.Ref.From)
		_, nearDist := anchorNearestDecl(dl, f.Ref.From)

		col := strings.Index(text, f.Ref.Raw)
		inComment := col >= 0 && anchorInComment(anchorCommentSpans(text), col)
		// ★ ★★ **这里必须看【目标 Go 文件】的行、★ 而不是前端文件的行 ★★ ★★
		// ★ ⇒ ★ 否则算的是「覆盖符号的名字有没有出现在**前端那几行注释**里」★
		// ★ ⇒ ★ ★★ **⇒ 而那毫无意义（★ 行号坐标系都不一样 ★）★★
		nameInRange := false
		if cover.Name != "" {
			tgtLines := repo.FileLinesForTest(f.Target)
			from, to := f.Ref.From, f.Ref.To
			if to > len(tgtLines) {
				to = len(tgtLines)
			}
			for i := from; i <= to && i-1 < len(tgtLines); i++ {
				if i-1 >= 0 && strings.Contains(tgtLines[i-1], cover.Name) {
					nameInRange = true
					break
				}
			}
		}
		fact := anchorFact{
			Key: f.Ref.Key(), Target: f.Target, From: f.Ref.From, To: f.Ref.To,
			Raw: f.Ref.Raw, Line: text, Mentioned: mentioned,
			InComment: inComment, NameInRange: nameInRange,
		}
		switch {
		case hasCover && cover.Name != "" && len(mentioned) == 1 && mentioned[0] == cover.Name:
			fact.Class = anchorClassCoverMention
			fact.Symbol = cover.Name
		case hasCover && cover.Name != "" && f.Ref.To <= cover.End:
			fact.Class = anchorClassCoverExact
			fact.Symbol = cover.Name
		case hasCover && cover.Name != "":
			fact.Class = anchorClassCoverStart
			fact.Symbol = cover.Name
		case len(mentioned) > 0:
			fact.Class = anchorClassMentionOnly
		case nearDist <= 3:
			fact.Class = anchorClassStaleNear
		default:
			fact.Class = anchorClassNoCover
		}
		out = append(out, fact)
	}
	return out
}

// ── 探针 ①：★ 「补锚」的真形式是什么（★ 决定性实验 ★）──────────────

// handlerLineOf 返回「admin/handler.go 里第一处包含 needle 的行号」（★ 1 起算 ★）。
//
// ★★ **为什么夹具必须自带定位（★ 而不是写死行号）★★：
//
//	★ 这道探针的被引对象是 `admin/handler.go` —— ★ 而**上游持续改这个文件** ★
//	★ ⇒ ★ 写死的行号（★ 例如 `1121` ★）**必然漂移** ★
//	★ ⇒ ★ 漂移后探针会落进**别的桶**（★ 例如「行号漂移」★）⇒ ★ 门红、★ 而**与被测行为无关** ★
//	★ ⇒ ★ **假红比没有门更坏** ⇒ ★ ⇒ ★ **夹具自带定位** ★
//
// ★★ **而「牙齿」没有丢（★ 这才是关键 ★）★★：
//
//	★ 断言的**内容**仍是「★ 行号落在区间内 ⇒ 精确命中、★ 落在区间外 ⇒ 行号漂移 ★」★★
//	★ ⇒ ★ 若扫描器不再认反引号锚点、★ 或不再逐行比对区间、★ **照样会红** ★
//	★ ⇒ ★ 另加一条**行敏感性负控**（★ 故意偏一行 ⇒ 必须从「精确命中」掉到「行号漂移」★）★
//	★ ⇒ ★ ⇒ ★ **判定仍是逐行的、★ 而夹具不再被上游行号漂移绑死** ★
func handlerLineOf(t *testing.T, repo *lineanchorguard.Repo, needle string) int {
	t.Helper()
	lines := repo.FileLinesForTest("admin/handler.go")
	for i, line := range lines {
		if strings.Contains(line, needle) {
			return i + 1
		}
	}
	t.Fatalf("★ admin/handler.go 里找不到 %q ⇒ ★ 夹具已失效（★ 请换一个仍在的符号 ★）", needle)
	return 0
}

// TestProbeAnchorFormMatters 是本轮**第一个**实验、★ 也是整个轴的地基。
//
// ★ ★★ 为什么它必须存在 ★★：
//
// ★ 「补复合锚」这句话**有两种可能的写法**、★ 而它们在扫描器眼里**完全不是一回事** ★
// ⇒ ★ 而选错形式 ⇒ ★ **全部工作量白做**（★ 补了 1023 处、★ 而一条都没变成可判定 ★）★
// ⇒ ★ ⇒ ★ **⇒ 所以开工前必须先把这个事实钉死** ★★
func TestProbeAnchorFormMatters(t *testing.T) {
	root := repoRoot(t)
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	repo.MarkSymbols("admin/handler.go")

	// ★ 动态定位两个夹具符号的真实行号（★ 见 handlerLineOf 的注释 ★）。
	limitLine := handlerLineOf(t, repo, "func (h *Handler) fpSlotsDefaultLimit() int {")
	blockLine := handlerLineOf(t, repo, "func (h *Handler) SetIPBlocklist(svc *ipblocklist.Service) {")
	if limitLine == blockLine {
		t.Fatalf("★ 两个夹具符号落在同一行（%d）⇒ ★ 负控不成立（★ 请换夹具 ★）", limitLine)
	}

	judge := func(text string) lineanchorguard.Bucket {
		refs := lineanchorguard.ScanRefs(text, "api/__probe__.ts")
		if len(refs) != 1 {
			t.Fatalf("形态 %q ⇒ 抽出 %d 条引用", text, len(refs))
		}
		return repo.Judge(refs[0]).Bucket
	}

	// ★ ① 井号形式 ⇒ **不被识别** ⇒ ★ 落进「无复合锚」★
	if got := judge(fmt.Sprintf("// 见 admin/handler.go:%d#fpSlotsDefaultLimit\n", limitLine)); got != lineanchorguard.BucketNoAnchor {
		t.Errorf("井号形式 ⇒ 桶 %q，want %q（★ 井号形式在扫描器眼里【不是锚点】★）", got, lineanchorguard.BucketNoAnchor)
	}
	// ★ ② 反引号形式 ⇒ **被识别** ⇒ ★ 落进可判定面 ★
	if got := judge(fmt.Sprintf("// 见 admin/handler.go:%d 的 `fpSlotsDefaultLimit`\n", limitLine)); got != lineanchorguard.BucketExact {
		t.Errorf("反引号形式 ⇒ 桶 %q，want %q", got, lineanchorguard.BucketExact)
	}
	// ★ ③ 光写不带反引号的标识符 ⇒ **也不被识别** ★
	if got := judge(fmt.Sprintf("// 见 admin/handler.go:%d 的 fpSlotsDefaultLimit\n", limitLine)); got != lineanchorguard.BucketNoAnchor {
		t.Errorf("裸标识符形式 ⇒ 桶 %q，want %q（★ 裸词不是锚点 ★）", got, lineanchorguard.BucketNoAnchor)
	}
	// ★ ④ 负控：★ 符号存在但**不在被引区间** ⇒ ★ 落「行号漂移(提示级)」★（★ 仍是可判定 ★）
	if got := judge(fmt.Sprintf("// 见 admin/handler.go:%d 的 `SetIPBlocklist`\n", limitLine)); got != lineanchorguard.BucketLineDrift {
		t.Errorf("符号在文件内但不在区间 ⇒ 桶 %q，want %q", got, lineanchorguard.BucketLineDrift)
	}
	// ★ ⑤ **行敏感性负控**：★ 同一个锚点、★ 行号故意偏一行 ⇒ ★ 必须掉出「精确命中」★
	//
	// ★★★ **为什么必须留这一条（★ 「动态定位」不能把牙齿一起丢掉 ★）★★★：
	//
	//	★ ①②③④ 守的是「★ 锚点**形态**对不对 ★」★
	//	★ ⇒ ★ 而「★ 判定**是不是逐行**的 ★」这一族、★ 只能由**偏一行**来证 ★
	//	★ ⇒ ★ 若哪天实现改成「★ 只看符号在不在文件里 ★」⇒ ★ ①②③④ **照样绿** ★
	//	★ ⇒ ★ 而本条会当场红（★ 「精确命中」变「行号漂移」★）★
	if got := judge(fmt.Sprintf("// 见 admin/handler.go:%d 的 `fpSlotsDefaultLimit`\n", limitLine+1)); got != lineanchorguard.BucketLineDrift {
		t.Errorf("★ 行号偏一行 ⇒ 桶 %q，want %q（★ 判定必须逐行、★ 否则「精确命中」是假绿 ★）",
			got, lineanchorguard.BucketLineDrift)
	}
}

// ── 探针 ②：★ 这一族到底长什么样（★ 分布读数 ★）────────────────────

// TestProbeAnchorlessFamily 打印「无复合锚」族的分布与样例。
func TestProbeAnchorlessFamily(t *testing.T) {
	root := repoRoot(t)
	facts := anchorCollect(t, root)
	t.Logf("「无复合锚」总数: %d", len(facts))

	byClass := map[string]int{}
	for _, f := range facts {
		byClass[f.Class]++
	}
	t.Logf("=== 分类分布 ===")
	for _, c := range knownAnchorClasses {
		t.Logf("  %s: %d", c, byClass[c])
	}

	// ★ 目标文件分布（★ 前 15 ★）
	byTarget := map[string]int{}
	for _, f := range facts {
		byTarget[f.Target]++
	}
	type kv struct {
		K string
		V int
	}
	var list []kv
	for k, v := range byTarget {
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].V > list[j].V })
	t.Logf("=== 目标文件分布（前 15）===")
	for i, e := range list {
		if i >= 15 {
			break
		}
		t.Logf("  %s: %d", e.K, e.V)
	}

	// ★ 覆盖符号分布（★ 机械补锚那批到底锚到了什么 ★）
	symCount := map[string]int{}
	for _, f := range facts {
		if f.Symbol != "" {
			symCount[f.Symbol]++
		}
	}
	var sl []kv
	for k, v := range symCount {
		sl = append(sl, kv{k, v})
	}
	sort.Slice(sl, func(i, j int) bool { return sl[i].V > sl[j].V })
	t.Logf("=== 覆盖符号分布（前 15）／种类总数 %d ===", len(symCount))
	for i, e := range sl {
		if i >= 15 {
			break
		}
		t.Logf("  %s: %d", e.K, e.V)
	}

	// ★ 同一行里有几条引用（★ 锚点归属按「字符距离最近」★ ⇒ ★ 多引用行有归属风险 ★）
	multi := 0
	for _, f := range facts {
		if strings.Count(f.Line, ".go:") >= 2 {
			multi++
		}
	}
	t.Logf("=== 同行多引用行数（★ 粗计 ★）: %d ===", multi)

	// ★ ★★ **追加路线的可行域（★ 本轮最关键的一张表 ★）★★
	inC, inS := 0, 0
	fillInC, fillInS := 0, 0
	exactInC := 0
	for _, f := range facts {
		if f.InComment {
			inC++
		} else {
			inS++
		}
		if f.Symbol == "" {
			continue
		}
		if f.InComment {
			fillInC++
			if f.NameInRange {
				exactInC++
			}
		} else {
			fillInS++
		}
	}
	t.Logf("=== 注释内 %d ／ 字符串内 %d ===", inC, inS)
	t.Logf("=== 有覆盖符号（★ 可机械补）者：★ 注释内 %d ／ 字符串内 %d ===", fillInC, fillInS)
	t.Logf("=== 其中覆盖符号名落在被引区间内（★ 补完即「精确命中」）的：%d ===", exactInC)
	// ★ 追加路线真正能落「精确命中」的域：★ 注释内 ＋ 名字落在区间内 ★
	exactAll, exactInCAll := 0, 0
	for _, f := range facts {
		if f.Symbol == "" || !f.NameInRange {
			continue
		}
		exactAll++
		if f.InComment {
			exactInCAll++
		}
	}
	t.Logf("=== 覆盖符号名落在区间内：★ 全部 %d ／ 其中注释内 %d ★", exactAll, exactInCAll)
	t.Logf("=== ★ 对拍：★ 本探针的「注释内」应与 `cmd/tools/anchor-backfill` 自己的读数一致 ★")

	// ★ 每类抽 3 条样例（★ 人工核对用 ★）
	for _, c := range knownAnchorClasses {
		n := 0
		for _, f := range facts {
			if f.Class != c {
				continue
			}
			if n >= 3 {
				break
			}
			t.Logf("样例[%s] %s ⇒ 目标=%s 符号=%q 提到=%v", c, f.Key, f.Target, f.Symbol, f.Mentioned)
			t.Logf("        行文：%s", strings.TrimSpace(f.Line))
			n++
		}
	}
}
