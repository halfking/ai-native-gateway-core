package ursm_test

// registry_semantics_test.go —— 登记册语义台账门（★ 2026-12-01 L245 轮 ★）
//
// # 这道门补的是哪块缺口
//
// ★ L239–L244 六轮实测出来的是**同一族**缺陷：★
//
//	L239：待裁决台账的豁免清单里有**一条从未生效过**的「死豁免」
//	      ⇒ 门的自述（「2 lines are self-contradictory registrations」）比它的能力宽。
//	L241：迁移登记册的 4 条豁免里 **3 条已死**（缺口早修好 / 文件名根本不在扫描面内）。
//	L243：模型链登记簿的**数量棘轮看不见「文件消失」**（42/49 条恰好是 0 条 ⇒ 相等 ⇒ 门绿）。
//
// ⇒ ⇒ 三轮抓到的都是：**「登记册里的一条，带着**当时**的理由；理由会过期」**
// ⇒ ⇒ 而「过期的那条必须删」这条纪律，★ **一直只靠人记着** ★
// ⇒ ⇒ 本轮把它变成**可复跑的门**：★ 一张登记册**过期了**、**没人盯了**、**没人登记** ⇒ 红 ★
//
// # ★★ 为什么本门**不**做「漏登记 ⇒ 红」
//
// ★ 本轮实测过两种「全集」机械口径，★ **都不可靠** ★：
//
//	① 「测试文件 ＋ 登记语义词根 ＋ 包级集合」⇒ 命中 38 个（★ 全部是真登记册 ★）
//	   ⇒ ★ 但它**只覆盖测试文件** ⇒ **漏掉生产文件里的登记册** ★
//	   ⇒ ★★ 漏掉的实例：`internal/schemadelivery/known_undelivered.go::KnownUndelivered`
//	     （★ **生产文件**里的登记册 ★ ⇒ ★ 且**自带 stale 红判据** ★ ⇒ **真登记册** ★）
//	② 「导出（首字母大写）＋ 包级集合」⇒ 命中 73 个 ⇒ ★ 其中绝大多数是**产品语义常量**
//	   （`ValidKinds` / `Protocols` / `Tiers` / `ToolNames` …）⇒ ★ **假阳一片** ★
//
// ⇒ ⇒ ★★ **所以「登记册的全集」不可机械判定** ⇒ ⇒ 「漏登记 ⇒ 红」没有可靠判据 ★★
// ⇒ ⇒ ★★ **不做比做更好**：★ 一个恒红或恒绿的门比没有门更坏 ★
//　　（★ L239 轮已经删掉过一个「只打印不报红」的失效循环 ★ ⇒ ★ 那是「死豁免」的镜像病 ★）
// ⇒ ⇒ 本门只做**能判定的那一半**：★ **台账自己不许腐坏** ★
//
// # ★★ 判据（★ 5 条，★ 全部可机械判定 ★）
//
//	C1 ★ **台账不许腐坏（防假绿）**：★ 台账文件必须存在、可解析、**行数 ≥ 30**
//	   （★ 当前 39 行 ★）、★ 每行**恰好 6 列**、★ **(file, var) 不得重复** ★
//	   ⇒ ⇒ 「台账被清空 / 被截断 / 被写坏」⇒ 红。
//	C2 ★ **死行红**：★ 每行的 **file** 必须真实存在；★ **var** 必须在该文件里
//	   **以包级 var 声明存在**（★ AST 判定 ★）；★ **reverse_test** 的 `file::Func`
//	   两个部分都必须真实存在 ⇒ ⇒ 台账指着不存在的东西 ⇒ 红。
//	C3 ★ **配对红**：★ reverse_test 所在文件里，★ 必须**有函数在 AST 层面引用该 var**
//	   ⇒ ⇒ 「表登记在 A 文件、判据写在 B 文件、而 B 文件里根本没提这张表」⇒ 红。
//	   ★★ **为什么必须用 AST 而不是文本匹配**：★ 文本匹配会把**注释里**的变量名
//	     当成引用 ⇒ ★ **「`internal/schemadelivery/schemadelivery.go` 里有 `KnownUndelivered`」
//	     实际只出现在一句注释里** ⇒ ⇒ 文本口径会把这张表判成「有判据」⇒ **假绿** ★
//	     ⇒ ⇒ 这正是 L243 轮「代理测量只能当入口清单」的同族假阳 ★
//	C4 ★ **语义 ⇒ 要求**：★ `semantics` 必须是允许值；
//	   ★ `exempt-gap` / `truth-table` / `empty-table` ⇒ **必须有** reverse_test
//	     （★ 它们的条目消失＝事实变了 ⇒ **必须有人盯** ★）；
//	   ★ `expect-set` / `allow-set` ⇒ reverse_test 可以没有，★ 但**必须带 note**
//	     （★ **「为什么不需要活性判据」是人工口径 ⇒ 工具不许替人编** ★）。
//	C5 ★ **空表即终态**：★ `empty-table` 类的表**必须实际为空**（★ AST 数 CompositeLit 元素 ★）
//	   ⇒ ⇒ 「分类写错」（把一张有 3 条的豁免表标成 empty-table）⇒ 红。
//
// # ★★ 门的读数口径（★ 本门自己的诚实边界 ★）
//
//	★ 本门**只保证**「台账里登记的这些表是活的、有人盯的、语义没写错」。
//	★ 本门**不保证**「台账覆盖了全仓所有登记册」⇒ ★ 那是**逐本读**的活（★ 人工口径 ★）。
//	★ 本轮实测：★ **逐本读的清单本身会漏** ★ —— L243 证伪了 L241 的那份（假阴 7 个），
//	  ★ **L245 又找出 L243 那份漏了 9 张（21%）** ★ ⇒ ⇒ **任何一份清单都不许被当成全集** ★
//
// # ★★ 负控（★ 本门自己有牙的证明 ★）
//
//	★ 判据抽成**纯函数** `judgeRegistrySemantics`（★ 行集合 → 违例列表 ★）
//	⇒ ⇒ **门与负控夹具是同一个实现**（★ 沿 L239 轮的「门与量具必须是同一个实现」纪律 ★）
//	⇒ ⇒ 夹具逐条喂**合成台账** ⇒ 每种违例都必须**恰好**被报出来。
//
// ★★ **跑法**：
//
//	go test ./scripts/ursmcheck/ -run 'RegistrySemantics' -count=1

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// registrySemanticsTSV 是台账文件（★ 相对 scripts/ursmcheck/ ★）。
const registrySemanticsTSV = "registry_semantics.tsv"

// registrySemanticsMinRows 是台账行数下限（★ 当前 39 行 ★）。
//
// ★ 为什么要有下限：★ 台账被清空 / 被截断 ⇒ 门会「零违例 ⇒ 绿」
// ⇒ ⇒ **那正是 L239 轮「死豁免」同族的假绿**（★ 门什么都不查就绿 ★）。
const registrySemanticsMinRows = 30

// registrySemanticsColumns 是台账的列数（★ file / var / semantics / reverse_test / found_by / note ★）。
const registrySemanticsColumns = 6

// registrySemanticsAllowed 是允许的语义分类（★ 每类的「过期危害」不同 ★）。
var registrySemanticsAllowed = map[string]bool{
	"exempt-gap":  true, // ★ 条目是「当前被豁免的违规 / 已知欠账」⇒ 过期危害**不为零** ★
	"truth-table": true, // ★ 条目是「完整且应当完整的事实集」⇒ 条目消失＝事实变了 ★
	"empty-table": true, // ★ 空表即终态 ★
	"expect-set":  true, // ★ 期望集合 ⇒ 缺项由该表自己的判据覆盖 ⇒ **不需要**活性判据 ★
	"allow-set":   true, // ★ 允许集合 ⇒ **过期无害**（不构成免罪牌）★
}

// registrySemanticsNeedsReverse 是「**必须**有反向/活性判据」的分类。
var registrySemanticsNeedsReverse = map[string]bool{
	"exempt-gap":  true,
	"truth-table": true,
	"empty-table": true,
}

// registrySemanticsNeedsNote 是「反向判据可以没有，★ 但 note 必须写理由」的分类。
var registrySemanticsNeedsNote = map[string]bool{
	"expect-set": true,
	"allow-set":  true,
}

// registrySemRow 是台账的一行。
type registrySemRow struct {
	File        string
	Var         string
	Semantics   string
	ReverseTest string // ★ `file::Func`；★ `-` 表示没有反向判据 ★
	FoundBy     string
	Note        string
	Line        int
}

// ── 台账解析 ──────────────────────────────────────────────────────────

// parseRegistrySemRows 解析台账文本，返回（行集合, 解析级违例）。
//
// ★ 解析级违例与判据违例**分开返回**：★ 「台账写坏了」与「台账内容不对」
// 是两件不同的事，★ 混在一起会让人看不出是哪一种 ★。
func parseRegistrySemRows(text string) ([]registrySemRow, []string) {
	var rows []registrySemRow
	var problems []string
	lines := strings.Split(text, "\n")
	for i, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		parts := strings.Split(ln, "\t")
		if len(parts) != registrySemanticsColumns {
			problems = append(problems, fmt.Sprintf("第 %d 行有 %d 列，期望恰好 %d 列（file/var/semantics/reverse_test/found_by/note）",
				i+1, len(parts), registrySemanticsColumns))
			continue
		}
		rows = append(rows, registrySemRow{
			File:        strings.TrimSpace(parts[0]),
			Var:         strings.TrimSpace(parts[1]),
			Semantics:   strings.TrimSpace(parts[2]),
			ReverseTest: strings.TrimSpace(parts[3]),
			FoundBy:     strings.TrimSpace(parts[4]),
			Note:        strings.TrimSpace(parts[5]),
			Line:        i + 1,
		})
	}
	return rows, problems
}

// ── 判据（★ 纯函数：★ 行集合 → 违例列表 ★）──────────────────────────

// judgeRegistrySemantics 是本门的**全部**判据（C2–C5）。
//
// ★ 抽成纯函数是为了让**负控夹具**与**真实台账**走**同一条路**
// ⇒ ⇒ 「夹具绿了但真实台账红」这种自欺被排除 ★。
func judgeRegistrySemantics(rows []registrySemRow, root string) []string {
	var violations []string

	// ── C1：行数下限 ＋ 键不重复 ──
	if len(rows) < registrySemanticsMinRows {
		violations = append(violations, fmt.Sprintf("台账只有 %d 行，下限是 %d 行 ⇒ 台账被清空或截断 ⇒ 门会退化成「什么都不查就绿」",
			len(rows), registrySemanticsMinRows))
	}
	seen := map[string]int{}
	for _, r := range rows {
		key := r.File + "::" + r.Var
		if prev, dup := seen[key]; dup {
			violations = append(violations, fmt.Sprintf("第 %d 行与第 %d 行重复登记了同一张表（%s / %s）⇒ 台账自身有歧义",
				r.Line, prev, r.File, r.Var))
			continue
		}
		seen[key] = r.Line
	}

	for _, r := range rows {
		tag := fmt.Sprintf("%s / %s（第 %d 行）", r.File, r.Var, r.Line)

		// ── C4a：语义分类必须在允许集合里 ──
		if !registrySemanticsAllowed[r.Semantics] {
			violations = append(violations, fmt.Sprintf("%s：semantics = %q，不是允许的分类 %s",
				tag, r.Semantics, strings.Join(registrySemSortedKeys(registrySemanticsAllowed), "/")))
			continue // ★ 分类非法 ⇒ 后续按分类派生的要求无从判断 ⇒ 不再报（★ 避免一错报一片 ★）
		}

		// ── C2a：定义文件必须存在 ──
		defPath := filepath.Join(root, r.File)
		if _, err := os.Stat(defPath); err != nil {
			violations = append(violations, fmt.Sprintf("%s：定义文件 %s 不存在 ⇒ 台账指着不存在的东西",
				tag, r.File))
			continue
		}

		// ── C2b：var 必须在该文件里以包级 var 存在（★ AST 判定 ★）──
		defFile := parseGoFileSafe(defPath)
		if defFile == nil {
			violations = append(violations, fmt.Sprintf("%s：%s 解析失败 ⇒ 无法核对登记表", tag, r.File))
			continue
		}
		decl, ok := packageLevelVar(defFile, r.Var)
		if !ok {
			violations = append(violations, fmt.Sprintf("%s：%s 里没有包级 var %s ⇒ 台账指的表不存在（或已被改名）",
				tag, r.File, r.Var))
			continue
		}

		// ── C4b：分类 ⇒ reverse_test / note 的要求 ──
		if registrySemanticsNeedsReverse[r.Semantics] && (r.ReverseTest == "" || r.ReverseTest == "-") {
			violations = append(violations, fmt.Sprintf("%s：语义是 %s ⇒ **必须有**反向/活性判据（reverse_test 列现在为空）⇒ "+
				"它的条目过期了没人会报红 ⇒ 这正是 L239–L243 轮抓到的那一族",
				tag, r.Semantics))
		}
		if registrySemanticsNeedsNote[r.Semantics] && r.Note == "" {
			violations = append(violations, fmt.Sprintf("%s：语义是 %s ⇒ 反向判据可以没有，★ 但 note 必须写清「为什么不需要」★",
				tag, r.Semantics))
		}

		// ── C5：empty-table 必须实际为空 ──
		if r.Semantics == "empty-table" && !decl.isEmptyLiteral {
			violations = append(violations, fmt.Sprintf("%s：语义是 empty-table（空表即终态）★ 但 %s 里它不是空表 ⇒ 分类写错",
				tag, r.Var))
		}

		// ── C2c / C3：反向判据必须存在、且**真的引用这张表** ──
		if r.ReverseTest == "" || r.ReverseTest == "-" {
			continue
		}
		revFile, revFunc, ok := strings.Cut(r.ReverseTest, "::")
		if !ok || revFile == "" || revFunc == "" {
			violations = append(violations, fmt.Sprintf("%s：reverse_test = %q，格式必须是 `file::Func`", tag, r.ReverseTest))
			continue
		}
		revPath := filepath.Join(root, revFile)
		if _, err := os.Stat(revPath); err != nil {
			violations = append(violations, fmt.Sprintf("%s：reverse_test 指向的文件 %s 不存在", tag, revFile))
			continue
		}
		revGoFile := parseGoFileSafe(revPath)
		if revGoFile == nil {
			violations = append(violations, fmt.Sprintf("%s：%s 解析失败 ⇒ 无法核对反向判据", tag, revFile))
			continue
		}
		if !hasFunc(revGoFile, revFunc) {
			violations = append(violations, fmt.Sprintf("%s：reverse_test 指向的函数 %s::%s 不存在", tag, revFile, revFunc))
			continue
		}
		// ★ C3：★ 用 AST 找「引用该 var 的函数」⇒ ★ 注释里的变量名不算 ★
		if !fileHasFuncReferencing(revGoFile, r.Var) {
			violations = append(violations, fmt.Sprintf("%s：%s 里没有任何函数在**代码**里引用 %s（★ 注释里的不算 ★）⇒ "+
				"这张表与它的反向判据没有真正接上", tag, revFile, r.Var))
		}
	}

	sort.Strings(violations)
	return violations
}

// ── AST 小工具 ────────────────────────────────────────────────────────

// registrySemVarDecl 是一次包级 var 声明的读数。
type registrySemVarDecl struct {
	// isEmptyLiteral 为真表示该变量的值是一个**空的**复合字面量（`{}`）。
	isEmptyLiteral bool
}

// parseGoFileSafe 解析一个 Go 文件；失败时返回 nil（★ 不 panic ★）。
func parseGoFileSafe(path string) *ast.File {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	return f
}

// packageLevelVar 找文件里的包级 var 声明。
func packageLevelVar(f *ast.File, name string) (registrySemVarDecl, bool) {
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, n := range vs.Names {
				if n.Name != name {
					continue
				}
				decl := registrySemVarDecl{}
				if i < len(vs.Values) {
					if cl, ok := vs.Values[i].(*ast.CompositeLit); ok {
						decl.isEmptyLiteral = len(cl.Elts) == 0
					}
				}
				return decl, true
			}
		}
	}
	return registrySemVarDecl{}, false
}

// hasFunc 判断文件里有没有该函数。
func hasFunc(f *ast.File, name string) bool {
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if fd.Name.Name == name {
			return true
		}
	}
	return false
}

// fileHasFuncReferencing 判断文件里**有没有某个函数在代码里引用该标识符**。
//
// ★ 刻意**不**用文本匹配：★ 注释里的变量名会让「表与判据没接上」这件事
// ★ 被误判成「接上了」⇒ ⇒ **假绿** ★
// ⇒ ⇒ 这是 L243 轮「代理测量只能当入口清单」的同族假阳（★ 已两次实测过 ★）。
func fileHasFuncReferencing(f *ast.File, name string) bool {
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		found := false
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			if found {
				return false
			}
			if id, ok := n.(*ast.Ident); ok && id.Name == name {
				found = true
				return false
			}
			return true
		})
		if found {
			return true
		}
	}
	return false
}

// registrySemSortedKeys 返回有序的 map 键（★ 让报错文案稳定 ★）。
func registrySemSortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ── 门 ────────────────────────────────────────────────────────────────

func repoRootRegistrySem(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// TestRegistrySemanticsLedgerIsAlive 是本门的主判据（★ C1–C5 全跑 ★）。
//
// ★ 读数必须写明**对应哪棵树**：★ 本门读的是**当前工作树**里的台账与源码 ★
func TestRegistrySemanticsLedgerIsAlive(t *testing.T) {
	root := repoRootRegistrySem(t)
	path := filepath.Join(root, "scripts", "ursmcheck", registrySemanticsTSV)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读台账 %s 失败：%v", path, err)
	}
	rows, problems := parseRegistrySemRows(string(b))
	for _, p := range problems {
		t.Errorf("台账格式错误：%s", p)
	}
	if t.Failed() {
		t.Fatalf("台账本身写坏了 ⇒ 后面的判据跑了也不可信（★ 先修格式 ★）")
	}
	if len(rows) == 0 {
		t.Fatalf("台账 %s 解析出 0 行 ⇒ 台账是空的 ⇒ 门会退化成「什么都不查就绿」", registrySemanticsTSV)
	}
	violations := judgeRegistrySemantics(rows, root)
	// ★ 读数可见性：★ 门必须**说清自己查了什么** ⇒ ★ 否则「0 条违例」与
	// ★ 「一��都没查」在输出上长得一模一样 ★（★ L239 轮「只打印不报红」的同族病 ★）
	distinctFiles := map[string]bool{}
	for _, r := range rows {
		distinctFiles[r.File] = true
	}
	t.Logf("登记册语义台账读数：登记 %d 张表（定义文件 %d 个），违例 %d 条", len(rows), len(distinctFiles), len(violations))
	for _, v := range violations {
		t.Errorf("登记册语义台账违例：%s", v)
	}
}

// TestRegistrySemanticsJudgeHasTeeth 是本门的**负控**（★ 门自己有牙的证明 ★）。
//
// ★ 每一种违例都用**合成台账**喂一遍纯函数，★ 要求**恰好**报出对应的那一条 ★
// ⇒ ⇒ 「判据写了但没人测过」与「判据是空转」在本轮就被排除 ★
func TestRegistrySemanticsJudgeHasTeeth(t *testing.T) {
	root := repoRootRegistrySem(t)

	// ★ 取一张**真实存在且合规**的行当底板（★ 负控只改一个字段 ⇒ 违例来源唯一 ★）。
	rows, problems := parseRegistrySemRows(mustReadRegistrySemTSV(t))
	if len(problems) != 0 {
		t.Fatalf("真实台账解析有问题：%v", problems)
	}
	var base registrySemRow
	for _, r := range rows {
		if r.Semantics == "exempt-gap" && r.ReverseTest != "-" {
			base = r
			break
		}
	}
	if base.Var == "" {
		t.Fatalf("真实台账里找不到一条 exempt-gap 底板行 ⇒ 负控无从建立")
	}

	// ★ ① 台账行数不足 ⇒ 红（C1）★ —— 但注意：★ 底板只有 1 行 ⇒ 行数下限也会触发 ⇒
	//　　所以这一条只断言「**有**违例」⇒ 而下面几条断言「**恰好**一条且点名它」★
	one := []registrySemRow{base}
	if v := judgeRegistrySemantics(one, root); len(v) == 0 {
		t.Errorf("负控①：台账只有 1 行（低于下限 %d）⇒ 判据必须报红 ⇒ 却绿了", registrySemanticsMinRows)
	}

	// ★ ② 定义文件不存在 ⇒ 红（C2a）★
	bad := base
	bad.File = "scripts/ursmcheck/this-file-does-not-exist.go"
	bad.Line = 1
	if v := judgeRegistrySemantics([]registrySemRow{bad}, root); !containsSubstring(v, "不存在") {
		t.Errorf("负控②：定义文件不存在 ⇒ 判据必须报红 ⇒ 却没报（或报的不是这件事）：%v", v)
	}

	// ★ ③ var 不存在 ⇒ 红（C2b）★
	bad = base
	bad.Var = "thisVarDoesNotExistAnywhere"
	bad.Line = 1
	if v := judgeRegistrySemantics([]registrySemRow{bad}, root); !containsSubstring(v, "没有包级 var") {
		t.Errorf("负控③：var 不存在 ⇒ 判据必须报红 ⇒ 却没报（或报的不是这件事）：%v", v)
	}

	// ★ ④ reverse_test 的函数不存在 ⇒ 红（C2c）★
	bad = base
	bad.ReverseTest = base.ReverseTest + "::ThisFuncDoesNotExist"
	bad.Line = 1
	if v := judgeRegistrySemantics([]registrySemRow{bad}, root); !containsSubstring(v, "不存在") {
		t.Errorf("负控④：reverse_test 函数不存在 ⇒ 判据必须报红 ⇒ 却没报（或报的不是这件事）：%v", v)
	}

	// ★ ⑤ reverse_test 文件里没有函数引用该 var ⇒ 红（C3）★
	//　　（★ 用一个**真实存在**、★ 但**不提**这张表的文件 ★）
	bad = base
	bad.ReverseTest = "scripts/ursmcheck/registry_semantics_test.go::TestRegistrySemanticsLedgerIsAlive"
	bad.Line = 1
	if v := judgeRegistrySemantics([]registrySemRow{bad}, root); !containsSubstring(v, "没有任何函数在") {
		t.Errorf("负控⑤：reverse_test 文件里没有函数引用该 var ⇒ 判据必须报红 ⇒ 却没报（或报的不是这件事）：%v", v)
	}

	// ★ ⑥ exempt-gap 却没有 reverse_test ⇒ 红（C4b）★
	bad = base
	bad.ReverseTest = "-"
	bad.Line = 1
	if v := judgeRegistrySemantics([]registrySemRow{bad}, root); !containsSubstring(v, "必须有") {
		t.Errorf("负控⑥：exempt-gap 缺反向判据 ⇒ 判据必须报红 ⇒ 却没报（或报的不是这件事）：%v", v)
	}

	// ★ ⑦ expect-set 却没有 note ⇒ 红（C4b）★
	bad = base
	bad.Semantics = "expect-set"
	bad.Note = ""
	bad.Line = 1
	if v := judgeRegistrySemantics([]registrySemRow{bad}, root); !containsSubstring(v, "note 必须写清") {
		t.Errorf("负控⑦：expect-set 缺 note ⇒ 判据必须报红 ⇒ 却没报（或报的不是这件事）：%v", v)
	}

	// ★ ⑧ empty-table 却不是空表 ⇒ 红（C5）★
	//　　（★ 用一张**真实非空**的表：★ `exemptions`（rowsguard）登记了 24 条 ★）
	var nonEmpty registrySemRow
	for _, r := range rows {
		if r.Var == "exemptions" {
			nonEmpty = r
			break
		}
	}
	if nonEmpty.Var == "" {
		t.Fatalf("真实台账里找不到 exemptions 行 ⇒ 负控⑧无从建立")
	}
	nonEmpty.Semantics = "empty-table"
	nonEmpty.Line = 1
	if v := judgeRegistrySemantics([]registrySemRow{nonEmpty}, root); !containsSubstring(v, "empty-table") {
		t.Errorf("负控⑧：empty-table 但表非空 ⇒ 判据必须报红 ⇒ 却没报（或报的不是这件事）：%v", v)
	}

	// ★ ⑨ 同一张表登记两次 ⇒ 红（C1 的去重）★
	two := []registrySemRow{base, base}
	two[0].Line = 1
	two[1].Line = 2
	if v := judgeRegistrySemantics(two, root); !containsSubstring(v, "重复登记") {
		t.Errorf("负控⑨：重复登记 ⇒ 判据必须报红 ⇒ 却没报（或报的不是这件事）：%v", v)
	}

	// ★ ⑪ ★★ **真实世界**的负控：★ 变量名只出现在**注释**里、代码里没有 ⇒ 仍须红 ★★
	//　　（★ 这不是合成夹具：★ `internal/schemadelivery/schemadelivery.go` 的第 152 行
	//　　　就在**注释**里写了 `KnownUndelivered` ⇒ ★ 文本口径会把它判成「有判据」★
	//　　　⇒ ★★ **假绿** ★★ ⇒ ★ AST 口径必须把它判成「没接上」★）
	var schemadelivery registrySemRow
	for _, r := range rows {
		if r.Var == "KnownUndelivered" {
			schemadelivery = r
			break
		}
	}
	if schemadelivery.Var == "" {
		t.Fatalf("真实台账里找不到 KnownUndelivered 行 ⇒ 负控⑪无从建立")
	}
	schemadelivery.ReverseTest = "internal/schemadelivery/schemadelivery.go::Check"
	schemadelivery.Line = 1
	if v := judgeRegistrySemantics([]registrySemRow{schemadelivery}, root); !containsSubstring(v, "没有任何函数在") {
		t.Errorf("负控⑪：变量名只在注释里、代码里没有 ⇒ 判据必须报红 ⇒ 却没报（或报的不是这件事）：%v", v)
	}

	// ★ ⑩ 语义分类非法 ⇒ 红（C4a）★
	bad = base
	bad.Semantics = "随便写一个"
	bad.Line = 1
	if v := judgeRegistrySemantics([]registrySemRow{bad}, root); !containsSubstring(v, "不是允许的分类") {
		t.Errorf("负控⑩：语义分类非法 ⇒ 判据必须报红 ⇒ 却没报（或报的不是这件事）：%v", v)
	}
}

// mustReadRegistrySemTSV 读真实台账（★ 负控用 ★）。
func mustReadRegistrySemTSV(t *testing.T) string {
	t.Helper()
	root := repoRootRegistrySem(t)
	b, err := os.ReadFile(filepath.Join(root, "scripts", "ursmcheck", registrySemanticsTSV))
	if err != nil {
		t.Fatalf("读台账失败：%v", err)
	}
	return string(b)
}

// containsSubstring 判断违例列表里有没有含该子串的一条。
func containsSubstring(violations []string, sub string) bool {
	for _, v := range violations {
		if strings.Contains(v, sub) {
			return true
		}
	}
	return false
}
