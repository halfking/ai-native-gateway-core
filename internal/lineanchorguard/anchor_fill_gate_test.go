package lineanchorguard_test

// anchor_fill_gate_test.go —— 「无复合锚」族的**棘轮门**（★ 2026-12-02 L295 轮新增 ★）
//
// ★★ 这道门补的是哪块缺口 ★★
//
// ★ handoff §5 第 1 项 ② 点名的「**给『无复合锚』的 1064 处补复合锚**」——
// ★ 本轮把它从「一句待办」变成**有分母、有构成、有棘轮**的面 ★
//
// ★★ **★ 而本轮开工前的第一个发现、★ 是决定这条路怎么走的关键 ★★**：
//
// ★ **① 「补复合锚」的真形式是【同行反引号包住 Go 符号】**（★ 而**不是**井号形式 ★）
// ★   ⇒ ★ 见 `TestProbeAnchorFormMatters`（★ 井号形式在扫描器眼里【不是锚点】★）★★
// ★ **② 仓内已有工具** `cmd/tools/anchor-backfill`（★ R1／R2／R3／R4 四条路线 ★）
// ★   ⇒ ★ 它的纪律是「**只加反引号、★ 不追加新词**」（★ 零语义增量 ★）★
// ★   ⇒ ★ 而它在本轮树上**只出 8 处计划**（★ 已被上游前几轮吃得差不多 ★）★★
// ★ **③ 而「追加覆盖符号」这条新路线的实测代价是**：★
// ★   ★ 可动的只有**注释内**的 **460** 条（★ 另 **469** 条在字符串里、★ 改它＝改测试标题 ★）
// ★   ★ 而这 460 条里、★ 补完只有 **8** 条会落「精确命中」★
// ★   ★ 其余 **460** 条会落「**行号漂移(提示级)**」★ ⇒ ★ **那个桶的含义是「行号漂了」**
// ★   ⇒ ★ ⇒ ★ **⇒ 追加路线会把 460 条塞进一个语义不对的桶、★ 从而污染读数 ★★**
// ★   ⇒ ★ ⇒ ★ **⇒ 所以本轮【不追加】、★ 而把它连同量化证据登记为待裁决项 ★★**
//
// ★★ **本门钉住什么（★ 五条 ★）★★：
//
//	C1（规模与构成棘轮·双向）：★ 基线里每一行的「本轮实测」必须与磁盘重算一致 ★
//	                           ★ 变大 ⇒ 红（★ 新增不判 ★）；变小 ⇒ 红（★ 基线陈旧 ★）
//	C2（基线内部自洽）：★ 六个分类之和 ＝ total ＝ 注释内 ＋ 字符串内 ★
//	C3（分类判据有牙）：★ 分类判据的**负控**必须成立（★ 否则分类恒为一个值、★ 门会假绿 ★）
//	C4（★ 两份独立实现互为对拍 ★）：★ 口径列 ＝ `both` 的那三行（★ total ／ in-comment ／
//	                           in-string ★）**必须**与工具侧 `cmd/tools/anchor-backfill`
//	                           自己的读数一致（★ 那边的对拍测试在同一个基线文件上跑 ★）
//	C5（扫描器活性）：★ 合成一条无锚引用 ⇒ ★ 扫描器必须仍能把它抓进「无复合锚」桶 ★
//	                   （★ 「这一族空了」与「扫描器死了」在读数上一样 ⇒ ★ 必须能分开 ★）

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

const anchorlessLedgerRel = "internal/lineanchorguard/anchorless_ledger.tsv"

type anchorLedgerRow struct {
	Key    string
	Actual int
	Bound  int
	Scope  string // ★ `both` ／ `guard` ★
	Reason string
}

// anchorParseLedger 读基线。
func anchorParseLedger(t *testing.T, root string) []anchorLedgerRow {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(anchorlessLedgerRel)))
	if err != nil {
		t.Fatalf("读基线 %s: %v", anchorlessLedgerRel, err)
	}
	var rows []anchorLedgerRow
	for i, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Split(l, "\t")
		if len(f) < 5 {
			t.Errorf("基线 %s 第 %d 行只有 %d 列（★ 期望 5 列 ★）", anchorlessLedgerRel, i+1, len(f))
			continue
		}
		rows = append(rows, anchorLedgerRow{
			Key:    f[0],
			Actual: anchorAtoi(t, f[1]),
			Bound:  anchorAtoi(t, f[2]),
			Scope:  f[3],
			Reason: strings.TrimSpace(strings.Join(f[4:], "\t")),
		})
	}
	if len(rows) == 0 {
		t.Fatalf("基线 %s 一条数据行都没有 ⇒ 登记面失效 ⇒ 本门会恒绿", anchorlessLedgerRel)
	}
	return rows
}

func anchorAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		t.Errorf("基线里的数字 %q 解析失败: %v", s, err)
		return 0
	}
	return n
}

// ── C1：规模与构成棘轮（★ 双向 ★）─────────────────────────────────

// TestAnchorlessLedgerIsRatcheted 是本门的主判据。
//
// ★ ★★ 为什么是【双向】 ★★：
//
// ★ 只钉「不许变大」⇒ ★ 那这一族会**慢慢变小**、★ 而基线里的数字会**悄悄过期** ★
// ⇒ ★ ⇒ ★ **⇒ 变大要红（★ 新增不判 ★）、★ 变小也要红（★ 基线陈旧、★ 数字要更新 ★）★★
func TestAnchorlessLedgerIsRatcheted(t *testing.T) {
	root := repoRoot(t)
	rows := anchorParseLedger(t, root)
	facts := anchorCollect(t, root)

	measured := map[string]int{}
	byClass := map[string]int{}
	inComment, inString, fillableC, fillableS, exactAll, exactInC := 0, 0, 0, 0, 0, 0
	for _, f := range facts {
		byClass[f.Class]++
		if f.InComment {
			inComment++
		} else {
			inString++
		}
		if f.Symbol == "" {
			continue
		}
		if f.InComment {
			fillableC++
		} else {
			fillableS++
		}
		if f.NameInRange {
			exactAll++
			if f.InComment {
				exactInC++
			}
		}
	}
	measured["total"] = len(facts)
	measured["in-comment"] = inComment
	measured["in-string"] = inString
	measured["route:fillable-in-comment"] = fillableC
	measured["route:fillable-in-string"] = fillableS
	measured["route:exact-in-range"] = exactAll
	measured["route:exact-in-comment"] = exactInC
	for _, c := range knownAnchorClasses {
		measured["class:"+c] = byClass[c]
	}

	// ★★★★ **★ L300 轮：★ 本基线的棘轮已【退役为诊断】 ★★★★ ★★
	//
	// ★ ★★ **为什么退役（★ 可复算 ★）★★：
	//
	// ★ 本基线的总体是「**扫描器桶**的成员」⇒ ★ 而那个成员**取决于 Go 侧的行位置** ★
	// ⇒ ★ ⇒ 上游往 `admin/handler.go` 插 **15 行零语义注释** ⇒ ★ ⇒ 构成整体漂移 ★
	// ⇒ ★ ⇒ **本门红了 9 行** ⇒ ★ ⇒ **而那 9 行全都不是真错** ★★ ★
	//
	// ★ ⇒ ★ ⇒ **⇒ 桶口径的棘轮被退役、★ 真正的棘轮搬去了前端侧口径** ★
	// ★ ⇒ ★ ⇒ `internal/lineanchorguard/frontend_anchor_ledger.tsv`（★ L300 轮新增 ★）★★
	ratcheted := 0
	for _, r := range rows {
		if r.Scope != "diag" {
			ratcheted++
		}
	}
	if ratcheted != 0 {
		t.Errorf("★ 本基线里还有 **%d** 行标着可棘轮的口径（★ 桶口径的读数已证明会假红 ★）⇒\n"+
			"  ★ ⇒ ★ 请把它们登记到【前端侧口径】的基线里（★ `frontend_anchor_ledger.tsv` ★）⇒ ★ 否则上游一推大文件就又红一轮 ★",
			ratcheted)
	}
	for _, r := range rows {
		if r.Scope == "diag" {
			// ★ 诊断行：★ **不棘轮**（★ 它只作读数 ★）
			continue
		}
		got, ok := measured[r.Key]
		if !ok {
			t.Errorf("基线里的键 %s **无法从磁盘重算** ⇒ ★ 要么它过期了、★ 要么它写错了 ⇒ ★ 请修基线", r.Key)
			continue
		}
		if got > r.Bound {
			t.Errorf("「无复合锚」族的 **%s** 涨到了 **%d** 条、★ 而基线上限是 **%d** 条 ⇒ ★ **新增了不判** ⇒\n"+
				"  ★ ⇒ ★ 要么把它补锚（★ 补完这一族就变小 ★）、★ 要么在基线里显式登记并写明原因 ★\n"+
				"  ★ ⇒ ★ 理由栏现在是：%s",
				r.Key, got, r.Bound, r.Reason)
			continue
		}
		if got != r.Actual {
			t.Errorf("「无复合锚」族的 **%s** 现在是 **%d** 条、★ 而基线里写的是 **%d** 条 ⇒ ★ **基线陈旧** ⇒\n"+
				"  ★ ⇒ ★ 这一族变小了（★ 变小了是**好事** ★）⇒ ★ ⇒ ★ **请更新基线里的「本轮实测」并写明原因** ★\n"+
				"  ★ ⇒ ★ 理由栏现在是：%s",
				r.Key, got, r.Actual, r.Reason)
		}
	}
	t.Logf("「无复合锚」族：★ 总 %d 条（★ 注释内 %d ／ 字符串内 %d ★）", len(facts), inComment, inString)
}

// ── C2：基线内部自洽 ───────────────────────────────────────────────

// TestAnchorlessLedgerIsSelfConsistent 钉住基线**内部**的自洽关系。
//
// ★ ★★ 为什么要有它 ★★：
//
// ★ 基线里有好几组数字（★ 六个分类、★ 注释内／字符串内、★ 两条路线域 ★）★
// ⇒ ★ 而它们**必须互相加得上** ⇒ ★ ⇒ ★ **⇒ 否则基线自己就在说谎** ★★
func TestAnchorlessLedgerIsSelfConsistent(t *testing.T) {
	root := repoRoot(t)
	rows := anchorParseLedger(t, root)
	byKey := map[string]int{}
	for _, r := range rows {
		byKey[r.Key] = r.Actual
	}
	classSum := 0
	for _, c := range knownAnchorClasses {
		v, ok := byKey["class:"+c]
		if !ok {
			t.Errorf("基线里没有登记分类 %s ⇒ ★ 分类词表与基线不一致 ⇒ ★ 请同步", c)
			continue
		}
		classSum += v
	}
	if classSum != byKey["total"] {
		t.Errorf("六个分类之和 ＝ %d、★ 而 total ＝ %d ⇒ ★ **基线内部不自洽** ⇒ ★ 请修", classSum, byKey["total"])
	}
	if byKey["in-comment"]+byKey["in-string"] != byKey["total"] {
		t.Errorf("注释内 %d ＋ 字符串内 %d ＝ %d、★ 而 total ＝ %d ⇒ ★ **基线内部不自洽** ⇒ ★ 请修",
			byKey["in-comment"], byKey["in-string"], byKey["in-comment"]+byKey["in-string"], byKey["total"])
	}
	if byKey["route:fillable-in-comment"]+byKey["route:fillable-in-string"] !=
		byKey["class:cover-exact"]+byKey["class:cover-start"]+byKey["class:cover-mention"] {
		t.Errorf("两条路线域之和 ≠ 三个「可机械补」分类之和 ⇒ ★ **基线内部不自洽** ⇒ ★ 请修")
	}
}

// ── C3：分类判据有牙（★ 负控 ★）──────────────────────────────────

// TestAnchorClassifyJudgeHasTeeth 钉住分类判据**本身**。
//
// ★ ★★ 为什么必须要有 ★★：
//
// ★ 六个分类是本门的**分母**、★ 而分类判据是**探针自己写的**（★ 不是判据本体的 ★）★
// ⇒ ★ ⇒ ★ **⇒ 若分类判据恒返回同一个值、★ 那本门的「构成」那一栏就是假绿** ★
// ⇒ ★ ⇒ ★ **⇒ 必须有负控：★ 构造出「该落哪一类」的最小样例、★ 逐条核对 ★★
func TestAnchorClassifyJudgeHasTeeth(t *testing.T) {
	// ★ 合成一个只含两个顶层声明的最小仓 ★
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module probe\n"), 0o644); err != nil {
		t.Fatalf("写 go.mod: %v", err)
	}
	src := "package p\n\nfunc Alpha() {\n\tprintln(1)\n}\n\nfunc Beta() {\n\tprintln(2)\n}\n"
	if err := os.WriteFile(filepath.Join(tmp, "p.go"), []byte(src), 0o644); err != nil {
		t.Fatalf("写 p.go: %v", err)
	}
	decls := anchorTopDecls(t, tmp, "p.go")
	if len(decls) != 2 {
		t.Fatalf("合成文件解析出 %d 个顶层声明（★ want 2 ★）⇒ ★ AST 区间算错了", len(decls))
	}
	// ★ ① 区间在 Alpha 里 ⇒ cover-exact 的前提 ★
	if _, ok := anchorCoveringDecl(decls, 4); !ok {
		t.Errorf("第 4 行应被 Alpha 覆盖 ⇒ ★ 覆盖判据失效")
	}
	// ★ ② 区间在两个声明之间（★ 第 6 行是空行、★ 谁都不覆盖 ★）⇒ 无覆盖 ★
	if _, ok := anchorCoveringDecl(decls, 6); ok {
		t.Errorf("第 6 行（★ 两个声明之间 ★）不应被任何声明覆盖 ⇒ ★ 覆盖判据失效")
	}
	// ★ ③ 最近声明的距离（★ 第 6 行离 Alpha 的尾（5 行）与 Beta 的头（7 行）都是 1 ★）
	if _, dist := anchorNearestDecl(decls, 6); dist != 1 {
		t.Errorf("第 6 行离最近的声明应为 1 行、★ 实得 %d ⇒ ★ 距离判据失效", dist)
	}
	// ★ ④ 路径里的词必须被排掉（★ 否则「admin」这种噪声会进 mentioned ★）
	ids := anchorBareIdents("// 见 admin/handler.go:1390 的说明", "admin/handler.go:1390")
	if _, ok := ids["admin"]; ok {
		t.Errorf("引用原文里的词 %q 不该出现在「行内提到的标识符」里 ⇒ ★ 噪声过滤失效", "admin")
	}
}

// ── C4：★ 两份独立实现互为对拍 ★──────────────────────────────────

// TestAnchorlessCrossImplBaselineIsShared 钉住【口径 ＝ both】的那几行**必须**是
// 「两份实现都能算得出」的那些。
//
// ★ ★★ 为什么要有它 ★★：
//
// ★ 本轮的「注释内／字符串内」是**两份独立实现**算的：★
//
//	★ ① 门侧探针 `anchor_fill_probe_test.go`（★ 自己复刻了一份 `commentSpans` ★）
//	★ ② 工具侧 `cmd/tools/anchor-backfill`（★ 它自己的 `commentSpans` ★）
//
// ★ ⇒ ★ 而**工具侧那一份对拍测试在同一个基线文件上跑**（★ 见
// `cmd/tools/anchor-backfill/anchorless_ledger_gate_test.go` ★）★
// ⇒ ★ ⇒ ★ **⇒ 两边都对着同一份基线、★ 而基线里的数只有一份 ⇒ ★ 一致即对拍 ★**
func TestAnchorlessCrossImplBaselineIsShared(t *testing.T) {
	root := repoRoot(t)
	rows := anchorParseLedger(t, root)
	// ★★ **L300 轮：★ 本基线已退役为诊断** ⇒ ★ 它的口径列必须**全部**是 `diag` ★
	// ⇒ ★ ⇒ 「桶口径不再棘轮」这件事本身是一条【可执行断言】、★ 而不是一个口头约定 ★
	for _, r := range rows {
		if r.Scope != "diag" {
			t.Errorf("基线里 %s 的口径列写的是 %q（★ L300 轮起、★ 桶口径只许是 `diag` ★）⇒\n"+
				"  ★ ⇒ ★ 真正的棘轮在 `frontend_anchor_ledger.tsv`（★ 前端侧口径、★ 抗 Go 侧位移 ★）",
				r.Key, r.Scope)
		}
	}
	// ★★ **而【对拍面必须搬到新基线去了】**：★ 新基线里得有口径 ＝ `both` 的行 ★
	newRows := feParseLedger(t, root)
	seen := map[string]bool{}
	for _, r := range newRows {
		if r.Scope == "both" {
			seen[r.Key] = true
		}
	}
	for _, must := range []string{"total-a", "a-in-comment", "a-in-string"} {
		if !seen[must] {
			t.Errorf("前端侧基线里 %s 的口径必须是 `both`（★ 它是两份实现共同算的那几行 ★）", must)
		}
	}
}

// ── C5：扫描器活性（★ 合成正例 ★）────────────────────────────────

// TestAnchorlessScannerStillCatchesNoAnchor 是【活性】判据。
//
// ★ ★★ 为什么需要它 ★★：
//
// ★ 「这一族空了」与「扫描器坏了」**在读数上完全一样** ★
// ⇒ ★ ⇒ ★ **⇒ 必须有一条合成正例、★ 证明扫描器还抓得到无锚引用** ★
// ⇒ ★ ⇒ ★ **⇒ 面空了也不许把门变绿、★ 而要变成「无事可做」★**
func TestAnchorlessScannerStillCatchesNoAnchor(t *testing.T) {
	root := repoRoot(t)
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	repo.MarkSymbols("admin/handler.go")
	// ★ 被引行**动态定位**（★ 见 handlerLineOf 的注释 ★）：
	// ★ 写死的行号会随上游改动漂移 ⇒ ★ 漂移后落进「无锚·区间已失效」★
	// ★ ⇒ ★ 门红、★ 而**与扫描器是否还抓得到无锚引用**毫无关系 ★
	// ★ ⇒ ★ 假红比没有门更坏 ⇒ ★ ⇒ ★ **夹具自带定位** ★
	liveLine := handlerLineOf(t, repo, "func (h *Handler) fpSlotsDefaultLimit() int {")
	refs := lineanchorguard.ScanRefs(fmt.Sprintf("// 见 admin/handler.go:%d 的说明\n", liveLine), "api/__probe__.ts")
	if len(refs) != 1 {
		t.Fatalf("合成引用只抓到 %d 条 ⇒ ★ 扫描器对真实引用同样会漏", len(refs))
	}
	if got := repo.Judge(refs[0]).Bucket; got != lineanchorguard.BucketNoAnchor {
		t.Fatalf("合成引用判成 %q、★ want %q（★ 扫描器抓不住这一族 ★）", got, lineanchorguard.BucketNoAnchor)
	}
}
