package lineanchorguard_test

// frontend_anchor_gate_test.go —— 「前端侧无锚人口」的**棘轮门**（★ 2026-12-02 L300 轮新增 ★）
//
// ★★ 这道门补的是哪块缺口 ★★
//
// ★ **上一轮（L298）自己交付的门、★ 被本轮实测证明是【假红机器】** ★
//
// ★★ **证据（★ 本轮实测、★ 可复算 ★）★★：
//
// ★ 上游往 `admin/handler.go` 里插 **15 行零语义注释**（★ 纯位移、★ 语义零变化 ★）
//   ⇒ ★ ⇒ 「无复合锚」族的**构成**整体漂移（★ in-comment 505→509、★ in-string 510→506 ★
//     ⇒ ★ class:cover-exact 804→812、★ class:cover-start 120→119、★ class:stale-near 71→64 ★
//     ⇒ ★ route:fillable-in-comment 460→471、★ route:exact-in-comment 96→102 ★）
//   ⇒ ★ ⇒ **上一轮的门红了 9 行** ⇒ ★ ⇒ **而那 9 行全都不是真错** ★
//     （★ 只是被引区间在 Go 文件里挪了几行、★ 于是「被引行落在注释内还是字符串内」变了 ★）★★
//
// ★★ **★ 根因（★ 一句话 ★）★★：
//
// ★ 上一轮量的**总体**是「**扫描器桶的成员**」（★ BucketNoAnchor ★）
//   ⇒ ★ 而那个桶的成员**取决于 Go 侧的行位置**（★ 被引区间里还有没有活代码 ★）
//   ⇒ ★ ⇒ **⇒ 量具混进了 Go 侧的位置事实 ⇒ ⇒ 上游一动就假红** ★★
//
// ★★ **★ 本轮的做法：★ 把量具换成【前端侧人口】 ★★：
//
// ★ 「这条前端引用**自己分到的** token 里、★ 有没有 Go 符号级锚点」⇒ ★ **这是前端文本的事实** ★
//   ⇒ ★ ⇒ 与 Go 侧的行位置**无关** ⇒ ★ ⇒ 上游怎么改 Go 文件都纹丝不动 ★★
//
// ★★★ **★★ 而【怎么保证它以后也不退化】★★ ★★★：
//
// ★ **① 量具的输入里【没有 Go 文件内容】**：★ 它只吃
//	  ★ **前端文件** ＋ **Go 符号【名字集】**（★ `map[string]bool` ★）★
//	  ⇒ ★ 名字集**结构上就不含行位置** ⇒ ★ ⇒ 抗位移是**构造出来的**、★ 不是靠约定 ★
//	★ **② 一条【运行时自证】**：★ 把名字集**清空**再算一遍 ⇒ ★ ★
//	  ⇒ ★ 「连 token 都没有」的那一半读数必须**一模一样** ⇒ ★ ⇒ 证明它**连 Go 名字都不依赖** ★
//
// ★★ **本门钉住什么（★ 四条 ★）★★：
//
//	C1（规模与构成棘轮·双向）：★ 基线里每一行的「本轮实测」必须与磁盘重算一致 ★
//	                           ★ 变大 ⇒ 红（★ 新增不判 ★）；变小 ⇒ 红（★ 基线陈旧 ★）
//	C2（基线内部自洽）：★ 各构成之和 ＝ total ★
//	C3（★ Go 侧无关性自证 ★）：★ 清空 Go 名字集后、★ 「连 token 都没有」那一半读数必须不变 ★
//	                           ★ ⇒ ★ 这条门把「量具不许退化回桶口径」**钉成可执行断言** ★
//	C4（★ 与扫描器桶的**逐条对账** ★）：★ 扫描器判为「无锚」的那些引用 ★
//	                           ★ **必须**一条不多地落在前端侧人口里；★ 而人口里多出来的 ★
//	                           ★ **只能**落在「路径不可解析／行号越界」这两个桶里 ★

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

const frontendAnchorLedgerRel = "internal/lineanchorguard/frontend_anchor_ledger.tsv"

// ── 量具（★ 纯函数：★ 只吃前端文件 ＋ Go 符号名集 ★）────────────────

// feCounts 是前端侧人口的读数。
type feCounts struct {
	// TotalB ＝ 前端侧【分到的 token 里没有 Go 符号级锚点】的引用数（★ 定义 B ★）。
	TotalB int
	// TotalA ＝ 前端侧【连 token 都没分到】的引用数（★ 定义 A ★、★ 纯前端 ★）。
	TotalA int
	// BInComment / BInString ＝ 定义 B 人口里、★ 引用落在前端注释内／外的条数 ★。
	BInComment int
	BInString  int
	// AInComment / AInString ＝ 定义 A 人口的同样划分 ★。
	AInComment int
	AInString  int
	// BByDir ＝ 定义 B 人口按【被引路径的首段目录】分 ★。
	BByDir map[string]int
	// BTestFiles / BSourceFiles ＝ 定义 B 人口按【引用所在前端文件是不是测试文件】分 ★。
	BTestFiles   int
	BSourceFiles int
	// BSingleLine / BRange ＝ 定义 B 人口按【被引区间是单行还是区间】分 ★。
	BSingleLine int
	BRange      int
	// Keys ＝ 定义 B 人口的引用键（★ 供交叉对账 ★）。
	Keys map[string]bool
}

// feInput 是量具的全部输入。
//
// ★★ **★★ 这里就是「抗位移」的结构保证 ★★★ ★★：
//
// ★ 它只有两个字段：★ 前端文件清单 ＋ Go 符号**名字集** ★
// ★ ⇒ ★ **没有任何 Go 文件的【行位置】进入量具** ★
// ★ ⇒ ★ ⇒ 上游往 Go 文件里插注释、★ 改行号、★ 挪函数 ⇒ ★ 读数**必然不变** ★
type feInput struct {
	Files     []string            // 前端文件（相对仓根、★ 斜杠分隔 ★）
	GoSymbols map[string]bool     // Go 符号名字集（★ 小写化 ★）
	Contents  map[string][]string // 前端文件内容（★ 按文件路径索引 ★）
}

// feMeasure 算前端侧人口的读数（★ 纯函数 ★）。
func feMeasure(in feInput) feCounts {
	out := feCounts{BByDir: map[string]int{}, Keys: map[string]bool{}}
	for _, rel := range in.Files {
		lines, ok := in.Contents[rel]
		if !ok {
			continue
		}
		for _, ref := range lineanchorguard.ScanRefs(strings.Join(lines, "\n"), rel) {
			if ref.Line < 1 || ref.Line > len(lines) {
				continue
			}
			line := lines[ref.Line-1]
			zeroA := len(ref.Tokens) == 0
			zeroB := true
			for _, tk := range ref.Tokens {
				if tk.Kind == lineanchorguard.TokenEndpoint || in.GoSymbols[strings.ToLower(tk.Value)] {
					zeroB = false
					break
				}
			}
			if !zeroA && !zeroB {
				continue
			}
			col := strings.Index(line, ref.Raw)
			inComment := col >= 0 && feInComment(line, col)
			if zeroA {
				out.TotalA++
				if inComment {
					out.AInComment++
				} else {
					out.AInString++
				}
			}
			if zeroB {
				out.TotalB++
				out.Keys[rel+":"+strconv.Itoa(ref.Line)+" "+ref.Raw] = true
				if inComment {
					out.BInComment++
				} else {
					out.BInString++
				}
				// ★ 目录桶：★ 只认 admin／cmd／domains 三个、★ 其余一律归 other ★
				// ★ ⇒ ★ 否则「other」会漏掉 internal／licensing／taskprofile 这类首段 ★
				dir := "other"
				if i := strings.Index(ref.GoFile, "/"); i > 0 {
					switch ref.GoFile[:i] {
					case "admin", "cmd", "domains":
						dir = ref.GoFile[:i]
					}
				}
				out.BByDir[dir]++
				base := filepath.Base(rel)
				if strings.HasSuffix(base, ".test.ts") || strings.HasSuffix(base, ".spec.ts") {
					out.BTestFiles++
				} else {
					out.BSourceFiles++
				}
				if ref.From == ref.To {
					out.BSingleLine++
				} else {
					out.BRange++
				}
			}
		}
	}
	return out
}

// feInComment 判列偏移是否落在前端注释内（★ 自己算、★ 不依赖别的门 ★）。
func feInComment(line string, col int) bool {
	inStr := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inStr {
			if c == '\\' {
				i++
				continue
			}
			if c == '`' || c == '"' || c == '\'' {
				inStr = false
			}
			continue
		}
		if c == '`' || c == '"' || c == '\'' {
			inStr = true
			continue
		}
		if c == '/' && i+1 < len(line) {
			if line[i+1] == '/' {
				return col >= i
			}
			if line[i+1] == '*' {
				end := strings.Index(line[i+2:], "*/")
				if end < 0 {
					return col >= i
				}
				return col >= i && col <= i+2+end
			}
		}
	}
	return false
}

// ── C1：规模与构成棘轮（★ 双向 ★）─────────────────────────────────

type feLedgerRow struct {
	Key    string
	Actual int
	Bound  int
	Scope  string
	Reason string
}

func feParseLedger(t *testing.T, root string) []feLedgerRow {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(frontendAnchorLedgerRel)))
	if err != nil {
		t.Fatalf("读基线 %s: %v", frontendAnchorLedgerRel, err)
	}
	var rows []feLedgerRow
	for i, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Split(l, "\t")
		if len(f) < 5 {
			t.Errorf("基线 %s 第 %d 行只有 %d 列（★ 期望 5 列 ★）", frontendAnchorLedgerRel, i+1, len(f))
			continue
		}
		rows = append(rows, feLedgerRow{
			Key:    f[0],
			Actual: feAtoi(t, f[1]),
			Bound:  feAtoi(t, f[2]),
			Scope:  f[3],
			Reason: strings.TrimSpace(strings.Join(f[4:], "\t")),
		})
	}
	if len(rows) == 0 {
		t.Fatalf("基线 %s 一条数据行都没有 ⇒ 登记面失效 ⇒ 本门会恒绿", frontendAnchorLedgerRel)
	}
	return rows
}

func feAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		t.Errorf("基线里的数字 %q 解析失败: %v", s, err)
		return 0
	}
	return n
}

func feGot(counts feCounts) map[string]int {
	return map[string]int{
		"total-b":          counts.TotalB,
		"total-a":          counts.TotalA,
		"b-in-comment":     counts.BInComment,
		"b-in-string":      counts.BInString,
		"a-in-comment":     counts.AInComment,
		"a-in-string":      counts.AInString,
		"b-dir:admin":      counts.BByDir["admin"],
		"b-dir:cmd":        counts.BByDir["cmd"],
		"b-dir:domains":    counts.BByDir["domains"],
		"b-dir:other":      counts.BByDir["other"],
		"b-file:test":      counts.BTestFiles,
		"b-file:source":    counts.BSourceFiles,
		"b-range:single":   counts.BSingleLine,
		"b-range:interval": counts.BRange,
	}
}

func TestFrontendAnchorLedgerIsRatcheted(t *testing.T) {
	root := repoRoot(t)
	counts := feCurrent(t, root)
	got := feGot(counts)
	rows := feParseLedger(t, root)
	red := 0
	for _, r := range rows {
		v, ok := got[r.Key]
		if !ok {
			t.Errorf("基线里的键 %q 不在量具的读数集合里（★ 量具与基线脱节 ★）", r.Key)
			red++
			continue
		}
		if v > r.Bound {
			t.Errorf("前端侧人口的 **%s** 涨到了 **%d** 条、★ 而基线上限是 **%d** 条 ⇒ ★ **新增了不判** ⇒\n"+
				"          ★ ⇒ ★ 要么把它补锚（★ 补完这一族就变小 ★）、★ 要么在基线里显式登记并写明原因 ★",
				r.Key, v, r.Bound)
			red++
			continue
		}
		if v < r.Actual {
			t.Errorf("前端侧人口的 **%s** 现在是 **%d** 条、★ 而基线里写的是 **%d** 条 ⇒ ★ **基线陈旧** ⇒\n"+
				"          ★ ⇒ ★ 这一族变小了（★ 变小了是**好事** ★）⇒ ★ ⇒ ★ **请更新基线里的「本轮实测」并写明原因** ★",
				r.Key, v, r.Actual)
			red++
		}
	}
	if red > 0 {
		t.Errorf("★ 前端侧人口的棘轮红了 **%d** 条 ⇒ ★ 本族要么新增了不判、★ 要么基线陈旧 ★", red)
	}
}

func TestFrontendAnchorLedgerIsSelfConsistent(t *testing.T) {
	root := repoRoot(t)
	c := feCurrent(t, root)
	if c.BInComment+c.BInString != c.TotalB {
		t.Errorf("定义 B 人口自相矛盾：★ in-comment %d ＋ in-string %d ≠ total %d",
			c.BInComment, c.BInString, c.TotalB)
	}
	if c.AInComment+c.AInString != c.TotalA {
		t.Errorf("定义 A 人口自相矛盾：★ in-comment %d ＋ in-string %d ≠ total %d",
			c.AInComment, c.AInString, c.TotalA)
	}
	if c.TotalA > c.TotalB {
		t.Errorf("定义 A（%d）不该大于定义 B（%d）⇒ ★ ⇒ 定义 A 是定义 B 的子集、★ 读数反了",
			c.TotalA, c.TotalB)
	}
	dirSum := 0
	for _, v := range c.BByDir {
		dirSum += v
	}
	if dirSum != c.TotalB {
		t.Errorf("按目录分之和 %d ≠ total %d", dirSum, c.TotalB)
	}
	if c.BTestFiles+c.BSourceFiles != c.TotalB {
		t.Errorf("按文件种类分之和 %d ≠ total %d", c.BTestFiles+c.BSourceFiles, c.TotalB)
	}
	if c.BSingleLine+c.BRange != c.TotalB {
		t.Errorf("按区间形态分之和 %d ≠ total %d", c.BSingleLine+c.BRange, c.TotalB)
	}
}

// TestFrontendAnchorMeasureIgnoresGoNames 自证「连 token 都没分到」那一半**连 Go 名字都不依赖**。
//
// ★★ **为什么这条要写成门、而不是写在台账里 ★★：
//
// ★ 「量具抗 Go 侧位移」这件事、★ **光靠约定是不算数的** ★
// ⇒ ★ ⇒ 所以这里把它变成**可执行断言**：★ 把 Go 名字集清空再算一遍 ★
// ⇒ ★ ⇒ 「连 token 都没分到」的读数必须**一模一样** ★
// ⇒ ★ ⇒ 一旦有人把量具改回「看扫描器桶」⇒ ★ 这条门立刻红 ★★
func TestFrontendAnchorMeasureIgnoresGoNames(t *testing.T) {
	root := repoRoot(t)
	in := feBuildInput(t, root)
	withNames := feMeasure(in)
	empty := feInput{Files: in.Files, Contents: in.Contents, GoSymbols: map[string]bool{}}
	withoutNames := feMeasure(empty)
	if withNames.TotalA != withoutNames.TotalA ||
		withNames.AInComment != withoutNames.AInComment ||
		withNames.AInString != withoutNames.AInString {
		t.Errorf("「连 token 都没分到」那一半**依赖了 Go 名字集** ⇒ ★ ⇒ 量具已退化 ⇒ ★ 预期：%d/%d/%d vs %d/%d/%d",
			withNames.TotalA, withNames.AInComment, withNames.AInString,
			withoutNames.TotalA, withoutNames.AInComment, withoutNames.AInString)
	}
	if withNames.TotalB == withoutNames.TotalB {
		t.Errorf("定义 B 的人口竟然**不随 Go 名字集变化** ⇒ ★ ⇒ 那它就不是「无 Go 符号锚」的人口 ⇒ ★ ⇒ 判据写错了")
	}
}

// TestFrontendAnchorCrossAccountsWithScannerBucket 逐条交叉对账。
//
// ★ 前端侧人口（★ 门侧口径 ★）与扫描器桶（★ 扫描器口径 ★）必须**互相不脱节** ★
// ⇒ ★ ⇒ 扫描器判为「无锚」的那些引用、★ 必须**一条不多**地落在前端侧人口里 ★
// ⇒ ★ ⇒ 而前端侧人口里多出来的那几条、★ 只能落在「路径不可解析／行号越界」这两个桶里 ★
// ⇒ ★ ⇒ **★ 而【不是】「逐条同集」**：★ 两个集合【数值可能相同】、★ 但【成员不同】 ★★
func TestFrontendAnchorCrossAccountsWithScannerBucket(t *testing.T) {
	root := repoRoot(t)
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	findings, err := repo.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	counts := feCurrent(t, root)
	// ★★ **契约（★ 分两半、★ 逐条 ★）★★：
	//
	// ★ **① 扫描器的两个「无锚」桶（★ 无复合锚 ＋ 无锚·区间已失效 ★）必须【全部】在前端侧人口里** ★
	// ★ **② 而前端侧人口里【多出来】的那几条、★ 只能是【路径不可解析】或【行号越界】这两类桶** ★
	//   （★ 也就是「扫描器连它指着谁都还没判」的那几条 ★）★★
	//
	// ★ ★★ **而【为什么不是简单的「逐条同集」】★★：
	//
	// ★ 扫描器的 `Judge` 是**先解析路径、★ 再看锚点** ⇒ ★ 所以：
	//   ★ **路径不可解析**的那一条**即使有锚**（★ 本轮实测：★ 它带一个端点字面量 ★）
	//     ⇒ ★ 它落在扫描器的「不判」桶里、★ 却**不在**前端侧人口里（★ 它有锚 ★）★★
	//   ★ 而**行号越界**的那一条**没有锚** ⇒ ★ 它落在前端侧人口里、★ 却不在两个「无锚」桶里 ★
	// ⇒ ★ ⇒ **两个集合【不一定同集】**（★ 本轮实测：★ 扫描器两个「无锚」桶 1204 ⊆ 前端侧人口 1205、★ 多出 1 条属 `行号越界/反向` ★）★★
	// ⇒ ★ ⇒ ★ **⇒ 而「数值相同」这件事本身是个巧合、★ 不许写成「逐条同集」** ★★ ★
	scannerKeys := map[string]bool{}
	otherUnjudged := map[string]bool{}
	for _, f := range findings {
		rel := filepath.ToSlash(filepath.Join(lineanchorguard.SourceRoot, f.Ref.File))
		k := rel + ":" + strconv.Itoa(f.Ref.Line) + " " + f.Ref.Raw
		switch f.Bucket {
		case lineanchorguard.BucketNoAnchor, lineanchorguard.BucketAnchorlessVoid:
			scannerKeys[k] = true
		case lineanchorguard.BucketPathUnresolved, lineanchorguard.BucketRangeInvalid:
			otherUnjudged[k] = true
		}
	}
	missing, extra := 0, 0
	for k := range scannerKeys {
		if !counts.Keys[k] {
			missing++
			if missing <= 5 {
				t.Errorf("扫描器判为无锚的这条、★ 不在前端侧人口里 ⇒ ★ ⇒ 两套口径脱节：★ %s", k)
			}
		}
	}
	for k := range counts.Keys {
		if scannerKeys[k] {
			continue
		}
		if !otherUnjudged[k] {
			extra++
			if extra <= 5 {
				t.Errorf("前端侧人口里有、★ 而扫描器既不判它无锚、★ 也不判它「路径不可解析／行号越界」⇒ ★ ⇒ 两套口径脱节：★ %s", k)
			}
		}
	}
	if missing > 0 || extra > 0 {
		t.Errorf("★ 扫描器「无锚」与前端侧人口的逐条对账：★ 少了 **%d** 条、★ 多出来且**不属于**另两类桶的有 **%d** 条 ⇒ ★ ⇒ 两套口径脱节 ★",
			missing, extra)
	}
}

// ── 量具的输入装配（★ 这一层才碰 Go 树、★ 只取【名字集】 ★）─────────

// feBuildInput 备好量具输入。
//
// ★★ **★ 注意：★ Go 侧只贡献一个【名字集】 ★★** ★
//
// ★ 名字集＝「前端 token 里、★ 被扫描器认作 Go 符号的那些**名字**」
// ⇒ ★ 它是**名字的集合**、★ **不含任何行位置** ★
// ⇒ ★ ⇒ 上游改 Go 文件的行、★ 插注释、★ 挪函数 ⇒ ★ 这个集合**不变** ⇒ ★ 读数**不变** ★
func feBuildInput(t *testing.T, root string) feInput {
	t.Helper()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	findings, err := repo.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	// ★ 前端文件：★ 与扫描器同一张面（★ web-mobile/src 下的 .ts/.vue ★）
	var files []string
	srcRoot := filepath.Join(root, filepath.FromSlash(lineanchorguard.SourceRoot))
	skip := map[string]bool{}
	for _, d := range strings.Split(lineanchorguard.SkipDirs, ",") {
		skip[d] = true
	}
	_ = filepath.Walk(srcRoot, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if skip[info.Name()] && p != srcRoot {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(info.Name(), ".ts") || strings.HasSuffix(info.Name(), ".vue") {
			rel, rerr := filepath.Rel(root, p)
			if rerr == nil && filepath.ToSlash(rel) == lineanchorguard.SelfExcludeRel {
				return nil
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	contents := map[string][]string{}
	for _, rel := range files {
		b, rerr := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if rerr != nil {
			continue
		}
		contents[rel] = strings.Split(string(b), "\n")
	}
	// ★ Go 符号名字集：★ 逐个 token 问扫描器「你认它吗」（★ 只取名字 ★）
	names := map[string]bool{}
	for _, rel := range files {
		for _, ref := range lineanchorguard.ScanRefs(strings.Join(contents[rel], "\n"), rel) {
			for _, tk := range ref.Tokens {
				if repo.IsGoSymbol(tk) {
					names[strings.ToLower(tk.Value)] = true
				}
			}
		}
	}
	_ = findings
	return feInput{Files: files, GoSymbols: names, Contents: contents}
}

// feCurrent 算当前读数（★ 便捷入口 ★）。
func feCurrent(t *testing.T, root string) feCounts {
	t.Helper()
	return feMeasure(feBuildInput(t, root))
}
