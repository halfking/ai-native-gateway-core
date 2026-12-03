package lineanchorguard_test

// unjudged_ledger_gate_test.go —— 「不判面」逐条登记册的**门**（★ 2026-12-03 L308 轮新增 ★）
//
// ★★★ **★★ 而【这道门补的是哪块缺口】★★ ★★★：
//
// ★ handoff §7 记的最大敞口是：★ 「无复合锚」＋「路径不可解析」＝ **1422 处不判**（★ 69% ★）
//   ⇒ ★ ⇒ **不判 ≠ 对** ⇒ ★ ⇒ 而【截至 L307、★ 那 1422 处只有一个总数】⇒ ★ ⇒ **谁也追不动它** ★★
//
// ★ ★★ **★★ 而【本轮把它逐条登记、★ 并让这道门【逐条对账】】★★ ★★：
//
//	★ 登记册：`internal/lineanchorguard/unjudged_ledger.tsv`（★ 每条不判一行 ★）
//	★ ⇒ ★ ⇒ **⇒ 从此「不判面」是【一份可逐条追债的清单】、★ 而不是一个【一坨数字】** ★★
//
// ★★★ **★★ 而【为什么【登记册本身【不判红】、★ 而【这道门【逐条对账】】】★★ ★★★：
//
// ★ ★★ **★★ 两个动作的【性质完全不同】★★ ★★：
//
//	★ ① **登记册的【条数】会漂**（★ 桶成员依赖 Go 侧行位置、★ 上游插一行零语义注释就能改一批 ★）
//	  ⇒ ★ ⇒ **⇒ 若拿条数做硬棘轮、★ 必然假红**（★ L300 轮实测过这个坑 ★）★★
//	★ ② 而【**完备性**是另一回事】：★ 扫描器说「有 N 条不判」、★ 登记册必须**一条不少、一条不多**
//	  ⇒ ★ ⇒ **⇒ 而【这一条是【稳定的】】**（★ 因为它比的是【同一棵树上的同一次扫描】★）★★
//	★ ⇒ ★ ⇒ **⇒ 故：★ 登记册【只登记】、★ 而【对账由这道门单独做】** ★★
//
// ★★★ **★★ 而【对账按什么键】★★ ★★★：
//
// ★ **不按「文件＋行号＋原文」**（★ 那个键虽唯一、★ 但【原文一改键就变】★）
//   ⇒ ★ ⇒ **⇒ 而是按【归一化键】（★ 文件 ＋ 行号）】** ★
//   ⇒ ★ ⇒ **⇒ 而【原文只作人读信息】** ⇒ ★ ⇒ **⇒ 而【条数漂移时、★ 对账仍然能报出【哪些条变了】】** ★★

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// unjudgedRel ＝ 登记册的仓内路径。
const unjudgedRel = "internal/lineanchorguard/unjudged_ledger.tsv"

// unjudgedRow ＝ 登记册的一行（★ 解析后的形态 ★）。
type unjudgedRow struct {
	Key    string
	File   string
	Line   int
	Raw    string
	Target string
	Kind   string
	Reason string
}

// unjudgedNormalKey ＝ 归一化键（★ 文件 ＋ 行号 ★）——★ 对账用的就是它 ★。
func unjudgedNormalKey(file string, line int) string {
	return file + ":" + strconv.Itoa(line)
}

// unjudgedReadRows 读登记册的数据行（★ 跳过注释与表头 ★）。
func unjudgedReadRows(t *testing.T, root string) ([]unjudgedRow, []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(unjudgedRel)))
	if err != nil {
		t.Fatalf("读登记册 %s：%v", unjudgedRel, err)
	}
	var rows []unjudgedRow
	var bad []string
	for i, l := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") {
			continue
		}
		// ★ 表头行也要跳过（★ 它以 `key` 开头 ★）
		if strings.HasPrefix(l, "key\t") {
			continue
		}
		f := strings.Split(l, "\t")
		if len(f) < 7 {
			bad = append(bad, fmt.Sprintf("登记册第 %d 行只有 %d 列（★ 期望 7 列 ★）：%q", i+1, len(f), l))
			continue
		}
		n, err := strconv.Atoi(f[2])
		if err != nil {
			bad = append(bad, fmt.Sprintf("登记册第 %d 行的行号 %q 不是数字", i+1, f[2]))
			continue
		}
		switch f[5] {
		case string(lineanchorguard.UnjudgedNoAnchor),
			string(lineanchorguard.UnjudgedAnchorlessVoid),
			string(lineanchorguard.UnjudgedPathUnresolved):
		default:
			bad = append(bad, fmt.Sprintf("登记册第 %d 行的分类 %q 不在三档里", i+1, f[5]))
			continue
		}
		rows = append(rows, unjudgedRow{
			Key: f[0], File: f[1], Line: n, Raw: f[3],
			Target: f[4], Kind: f[5], Reason: f[6],
		})
	}
	return rows, bad
}

// TestUnjudgedLedgerIsCompleteBothWays —— 登记册与扫描器【逐条对得上】（★ 完备性 ★）。
//
// ★ ★★ **★★ 而【为什么这道门【必须存在】】★★ ★★：
//
// ★ 登记册是人维护的 ⇒ ★ ⇒ **它会腐** ⇒ ★ ⇒ **⇒ 而【腐了之后、★ 没人知道】** ⇒ ★ ⇒ **⇒ 这道门就是那个「有人知道」** ★★
//
// ★ ★★ **★★ 而【为什么【对账按归一化键】、★ 而【不按原文】】★★ ★★：
//
// ★ 上游改一行注释、★ 那条引用的原文就变了 ⇒ ★ ⇒ **⇒ 若按原文对账、★ 上游每改一行注释就报一次红**（★ 假红 ★）
// ⇒ ★ ⇒ **⇒ 而【归一化键（★ 文件＋行号 ★）稳定】** ⇒ ★ ⇒ **⇒ 对账只在【真的多了一条／少了一条】时才红** ★★
func TestUnjudgedLedgerIsCompleteBothWays(t *testing.T) {
	root := repoRoot(t)
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	entries, err := lineanchorguard.CollectUnjudged(repo)
	if err != nil {
		t.Fatalf("CollectUnjudged: %v", err)
	}
	rows, bad := unjudgedReadRows(t, root)
	for _, b := range bad {
		t.Errorf("%s", b)
	}
	if len(rows) == 0 {
		t.Fatalf("★ 登记册 %s **一条数据行都没有** ⇒ ⇒ 本门恒绿 ⇒ 失效", unjudgedRel)
	}

	// ★ ① 扫描器侧的【全部 finding、★ 按【完整 key】索引】★★
	//
	// ★★★ **★★ 而【为什么【用完整 key】、★ 而【不是】用「原文」】★★★ ★★★：
	//
	// ★ **★ 本轮实测踩到过一个【真缺陷】★★**：★ 我最初拿【原文】当索引 ⇒ ★ ⇒
	// ★ **而【同一处原文会出现在多个前端文件里】**（★ 例：★ `handler.go:924-925` ★）⇒ ★ ⇒
	// ★ ⇒ **计数错位 ⇒ ★ 大面积假红**（★ 实测：★ 五个变异【全部】红在【登记册多出】、★ 而【那条其实一条都没多】★）★★
	// ⇒ ★ ⇒ **⇒ 而【实测出来的那个唯一键是「文件 ＋ 行号 ＋ 原文」】** ⇒ ★ ⇒ **⇒ 而【它只有一处定义：★ 生成器 ★】**
	// ⇒ ★ ⇒ **⇒ 所以【门侧与工具侧都只做【查找】、★ 不各自造键】** ⇒ ★ ⇒ **⇒ 键定义退化时、★ 立刻红** ★★
	wantByKey := map[string]int{}
	for _, e := range entries {
		wantByKey[e.Key]++
	}
	// ★ ② 登记册侧的【key 列】★★
	gotKeys := map[string]int{}
	for _, r := range rows {
		gotKeys[r.Key]++
	}

	// ★ ③ 登记册多出来的（★ 扫描器已经没有这条不判了 ★）
	for k, n := range gotKeys {
		if wantByKey[k] < n {
			t.Errorf("★ 登记册多出一条：★ %s（★ 扫描器那边只有 %d 条、★ 登记册有 %d 条 ★）⇒ ★ 该条已不再是【不判】、★ 请从登记册删掉",
				k, wantByKey[k], n)
		}
	}
	// ★ ④ 登记册少掉的（★ 扫描器有、★ 登记册没有 ★）
	for k, n := range wantByKey {
		if gotKeys[k] < n {
			t.Errorf("★ 登记册少了一条：★ %s（★ 扫描器那边有 %d 条、★ 登记册只有 %d 条 ★）⇒ ★ 请补进登记册",
				k, n, gotKeys[k])
		}
	}
	// ★ ④′ 而【再加一道【成员级】的判据】：★ 键退化时、★ 上面那两道【计数比较】会失效
	// ★    ⇒ ★ ⇒ **⇒ 而这一道比的是【键的【存在性】】** ⇒ ★ ⇒ **⇒ 键一退化、★ 它立刻红** ★★
	for k := range gotKeys {
		if _, ok := wantByKey[k]; !ok {
			t.Errorf("★ 登记册里的键 %s【在扫描器侧根本不存在】⇒ ★ 成员级对账红（★ 这一道【不依赖计数】★）", k)
		}
	}
	if t.Failed() {
		t.Fatalf("★ 登记册与扫描器对不上 ⇒ ★ 【不判面】的面变了、★ 而登记册没跟")
	}
	t.Logf("★ 登记册与扫描器【逐条对得上】：★ %d 条（★ 原文种类 %d 个 ★）✔",
		len(rows), len(wantByKey))
}

// TestUnjudgedLedgerKindMatchesScanner —— 分类要跟扫描器的桶**对得上**。
//
// ★ ★★ **★★ 而【为什么【分类】也要判】★★ ★★：
//
// ★ 分类决定【这条能不能机械还】⇒ ★ ⇒ **⇒ 而分类错了、★ 就会把人引向错误的处理方式**（★ 比如把一条
// ★ 「需 owner 线索」的当成「补个锚就行」★）⇒ ★ ⇒ **⇒ 所以分类必须【机器可核】** ★★
func TestUnjudgedLedgerKindMatchesScanner(t *testing.T) {
	root := repoRoot(t)
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	entries, err := lineanchorguard.CollectUnjudged(repo)
	if err != nil {
		t.Fatalf("CollectUnjudged: %v", err)
	}
	rows, _ := unjudgedReadRows(t, root)

	// ★ ① 按【归一化键 ＋ 原文】把两侧对起来（★ 分类要逐条核 ★）★★
	type wantK struct {
		kind string
		raw  string
	}
	wantBy := map[string]wantK{}
	for _, e := range entries {
		k := unjudgedNormalKey(e.File, e.Line) + " " + e.Raw
		wantBy[k] = wantK{kind: string(e.Kind), raw: e.Raw}
	}
	gotBy := map[string]wantK{}
	for _, r := range rows {
		k := unjudgedNormalKey(r.File, r.Line) + " " + r.Raw
		gotBy[k] = wantK{kind: r.Kind, raw: r.Raw}
	}
	for k, w := range wantBy {
		g, ok := gotBy[k]
		if !ok {
			continue // ★ 缺条已由上一道门报 ★
		}
		if g.kind != w.kind {
			t.Errorf("★ %s 的分类对不上：★ 扫描器是 %q、★ 登记册写的是 %q", k, w.kind, g.kind)
		}
	}
	t.Logf("★ 分类逐条核对：★ %d 条 ✔", len(wantBy))
}

// TestUnjudgedLedgerKeysAreUnique —— 登记册的键必须【唯一】（★ 否则一条会被登记两次 ★）。
func TestUnjudgedLedgerKeysAreUnique(t *testing.T) {
	root := repoRoot(t)
	rows, _ := unjudgedReadRows(t, root)
	seen := map[string]int{}
	dup := 0
	for _, r := range rows {
		seen[r.Key]++
		if seen[r.Key] > 1 {
			dup++
			t.Errorf("★ 登记册的键 %q 出现多次 ⇒ ★ 一条被登记了 %d 次", r.Key, seen[r.Key])
		}
	}
	if dup == 0 {
		t.Logf("★ 登记册 %d 行的键全部唯一 ✔", len(rows))
	}
}

// TestUnjudgedLedgerKindHasTeeth —— 分类判据必须有牙（★ 负控 ★）。
//
// ★ ★★ **★★ 而【为什么要有这道负控】★★ ★★：
//
// ★ 分类判据是【switch 三个桶名】★ ⇒ ★ ⇒ **⇒ 而【三个桶名写错、★ 它就会【恒不匹配】、★ 于是判据恒绿】** ★★
// ★ ⇒ ★ ⇒ **⇒ 所以必须拿【故意做坏的】输入喂判据** ⇒ ★ ⇒ **⇒ 判据必须挑出毛病** ★★
func TestUnjudgedLedgerKindHasTeeth(t *testing.T) {
	// ★ 负控 1：★ 一个不存在的桶名 ⇒ 必须被判「不属不判」 ★
	if k, ok := lineanchorguard.UnjudgedKindOf(lineanchorguard.Finding{}); ok {
		t.Errorf("★ 一个零值 finding 被判成了 %q ⇒ ★ 分类判据【恒真】（★ 无牙）★", k)
	}
	// ★ 负控 2：★ 一个【可判】的桶（★ 精确命中 ★）⇒ 必须【不】属不判 ★
	for _, b := range []lineanchorguard.Bucket{
		lineanchorguard.BucketExact,
		lineanchorguard.BucketLineDrift,
		lineanchorguard.BucketDrift,
		lineanchorguard.BucketRangeInvalid,
	} {
		ff := lineanchorguard.Finding{}
		ff.Bucket = b
		if k, ok := lineanchorguard.UnjudgedKindOf(ff); ok {
			t.Errorf("★ 桶 %q 被判成了不判类 %q ⇒ ★ 分类判据【把可判的也算进来了】", b, k)
		}
	}
	// ★ 正控：★ 三个不判桶必须都被认出来 ★
	for _, c := range []struct {
		b lineanchorguard.Bucket
		k lineanchorguard.UnjudgedKind
	}{
		{lineanchorguard.BucketNoAnchor, lineanchorguard.UnjudgedNoAnchor},
		{lineanchorguard.BucketAnchorlessVoid, lineanchorguard.UnjudgedAnchorlessVoid},
		{lineanchorguard.BucketPathUnresolved, lineanchorguard.UnjudgedPathUnresolved},
	} {
		ff := lineanchorguard.Finding{}
		ff.Bucket = c.b
		got, ok := lineanchorguard.UnjudgedKindOf(ff)
		if !ok || got != c.k {
			t.Errorf("★ 桶 %q 应映射成 %q、★ 实测 %q（ok=%v）", c.b, c.k, got, ok)
		}
	}
	t.Logf("★ 分类判据有牙：★ 正控 3 条全过、★ 负控 5 条全过 ✔")
}
