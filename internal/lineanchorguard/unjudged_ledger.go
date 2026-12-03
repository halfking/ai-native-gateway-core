package lineanchorguard

// unjudged_ledger.go —— 「不判面」逐条登记册的**生成器**（★ 2026-12-03 L308 轮新增 ★）
//
// ★★★ **★★ 而【这个文件为什么存在】★★ ★★★：
//
// ★ handoff §7 记的最大风险敞口是：★ 「无复合锚」＋「路径不可解析」＝ **1422 处不判**（★ 69%）
//   ⇒ ★ ⇒ **不判 ≠ 对** ★★
//
// ★ 而【截至 L307、★ 那 1422 处的形态是「一坨数字」】★：
//
//	★ 只有一个总数（★ `total-b=1205` / `total-a=1181` ★）★ ⇒ ★ ⇒ **谁也追不动它**
//	★ ⇒ ★ ⇒ **⇒ 而【本轮把它逐条登记】** ⇒ ★ ⇒ 每一条都有【稳定键】＋【分类】＋【人读理由】★★
//
// ★★★ **★★ 而【为什么【键】选成「文件 ＋ 行号 ＋ 原文」】★★ ★★★：
//
// ★ 本轮实测（★ 判决性实验 ★）：
//
//	★ ① 扫描器的 `Ref` 自带 `File` ／ `Line` ／ `Raw`（★ 那处引用的原文 ★）★
//	★ ② **带原文的键 100% 唯一**（★ 实测：★ noAnchor 1025／1025、★ void 179／179 ★）
//	★ ③ 而【不带原文的键【不唯一】】（★ 实测：★ noAnchor 1005／1025 ★ ⇒ ★ **20 处同一行有多条引用** ★）
//	★ ④ 而【原文 100% 对得上源文件那一行】（★ 实测：★ 不匹配 0 处、★ 读不到 0 处 ★）
//	★ ⇒ ★ ⇒ **⇒ 所以「文件＋行号＋原文」是【实测出来】的最稳键、★ 而不是设计出来的** ★★
//
// ★★★ **★★ 而【为什么【分类】要分到【三档】】★★ ★★★：
//
// ★ 不判面不是一个同质的桶 ⇒ ★ ⇒ **⇒ 而【三档的「可机械还」程度完全不同】** ★★
//
//	★ **① `no-anchor`**（★ 同行无 Go 符号级锚点、★ 但被引区间仍有活代码 ★）
//	  ⇒ ★ **补一个复合锚即可判定** ⇒ ★ ⇒ **这是【唯一可机械还】的一大类** ★★
//	★ **② `anchorless-void`**（★ 无符号锚 ＋ 被引区间已无活代码 ★）
//	  ⇒ ★ ⇒ 引用彻底失去所指 ⇒ ★ ⇒ **需 owner 给线索**（★ L300 轮实测：★ 179 条里只有 2 条证据齐全 ★）
//	★ **③ `path-unresolved`**（★ 被引路径解析不出唯一文件 ★）
//	  ⇒ ★ ⇒ **路径形态问题** ⇒ ★ ⇒ 实测只有 1 条 ★
//
// ★★★ **★★ 而【这个文件【只生成、★ 不判定】】★★ ★★★：
//
// ★ ★★ **★★ 它【不参与任何红绿判定】★★ ★★（★ 理由见 `UnjudgedLedger` 的注释 ★★）

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// UnjudgedLedgerRel ＝ 登记册的仓内路径。
const UnjudgedLedgerRel = "internal/lineanchorguard/unjudged_ledger.tsv"

// UnjudgedKind ＝ 不判的**分类**（★ 三档 ★）。
type UnjudgedKind string

const (
	// UnjudgedNoAnchor ＝ 同行无 Go 符号级锚点（★ 补锚即可判定 ★）。
	UnjudgedNoAnchor UnjudgedKind = "no-anchor"
	// UnjudgedAnchorlessVoid ＝ 无符号锚 ＋ 被引区间已无活代码（★ 需 owner 线索 ★）。
	UnjudgedAnchorlessVoid UnjudgedKind = "anchorless-void"
	// UnjudgedPathUnresolved ＝ 被引路径解析不出唯一文件（★ 路径形态问题 ★）。
	UnjudgedPathUnresolved UnjudgedKind = "path-unresolved"
)

// UnjudgedEntry ＝ 登记册的**一行**。
type UnjudgedEntry struct {
	// Key ＝ 稳定键（★ 文件 ＋ 行号 ＋ 原文 ★）。
	Key string
	// File ＝ 前端文件（★ 相对 `web-mobile/src` ★）。
	File string
	// Line ＝ 行号（★ 1-based ★）。
	Line int
	// Raw ＝ 那处引用的原文（★ 例如 `admin/auth.go:87` ★）。
	Raw string
	// Target ＝ 解析到的 Go 文件（★ 解析不出时为空 ★）。
	Target string
	// Kind ＝ 三档分类之一。
	Kind UnjudgedKind
	// Reason ＝ 人读理由。
	Reason string
}

// UnjudgedKeyOf 造一条**稳定键**（★ 文件 ＋ 行号 ＋ 原文 ★）。
func UnjudgedKeyOf(f Finding) string {
	rel := filepath.ToSlash(filepath.Join(SourceRoot, f.Ref.File))
	return rel + ":" + strconv.Itoa(f.Ref.Line) + " " + f.Ref.Raw
}

// UnjudgedKindOf 把一条 finding 映射到三档分类。
func UnjudgedKindOf(f Finding) (UnjudgedKind, bool) {
	switch f.Bucket {
	case BucketNoAnchor:
		return UnjudgedNoAnchor, true
	case BucketAnchorlessVoid:
		return UnjudgedAnchorlessVoid, true
	case BucketPathUnresolved:
		return UnjudgedPathUnresolved, true
	}
	return "", false
}

// CollectUnjudged 收集**全部不判条目**（★ 逐条、★ 按键排序 ★）。
func CollectUnjudged(repo *Repo) ([]UnjudgedEntry, error) {
	findings, err := repo.Scan()
	if err != nil {
		return nil, err
	}
	var out []UnjudgedEntry
	for _, f := range findings {
		kind, ok := UnjudgedKindOf(f)
		if !ok {
			continue
		}
		out = append(out, UnjudgedEntry{
			Key:    UnjudgedKeyOf(f),
			File:   filepath.ToSlash(f.Ref.File),
			Line:   f.Ref.Line,
			Raw:    f.Ref.Raw,
			Target: f.Target,
			Kind:   kind,
			Reason: f.Reason,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// UnjudgedLedgerHeader ＝ 登记册的表头与说明（★ 人读 ★）。
const UnjudgedLedgerHeader = `# unjudged_ledger.tsv —— 「不判面」的**逐条登记册**（★ 2026-12-03 L308 轮新增 ★）
#
# ★ 本文件是什么（★ 一句话 ★）：★ web-mobile/src 里那些「**落在扫描器【不判】桶**」的行号锚引用
#   ⇒ ★ ⇒ **逐条登记** ⇒ ★ ⇒ **⇒ 从此它们不再是【一坨数字】、★ 而是【可逐条追债的清单】** ★★
#
# ★★★ **★★ 而【为什么要有它】★★ ★★★：
#
# ★ handoff §7 记的最大敞口是：★ 「无复合锚」＋「路径不可解析」＝ 1422 处不判（★ 69% ★）
#   ⇒ ★ ⇒ **不判 ≠ 对** ⇒ ★ ⇒ 而【截至本轮、★ 那 1422 处的形态只有一个总数】⇒ ★ ⇒ **谁也追不动它** ★★
#   ⇒ ★ ⇒ **⇒ 本轮把它逐条登记** ⇒ ★ ⇒ **每一条都有稳定键 ＋ 分类 ＋ 人读理由** ★★
#
# ★★★ **★★ 而【为什么【键】是「文件 ＋ 行号 ＋ 原文」】★★ ★★★：
#
# ★ 本轮实测（★ 判决性实验 ★）：
#   ★ ① **带原文的键 100% 唯一**（★ noAnchor 1025／1025、★ void 179／179 ★）
#   ★ ② 而【不带原文的键不唯一】（★ noAnchor 1005／1025 ⇒ ★ **20 处同一行有多条引用** ★）
#   ★ ③ 而【原文 100% 对得上源文件那一行】（★ 不匹配 0 处、★ 读不到 0 处 ★）
#   ★ ⇒ ★ ⇒ **⇒ 这个键是【实测出来】的、★ 而【不是】设计出来的** ★★
#
# ★★★ **★★ 而【分类为什么分三档】★★ ★★★：
#
# ★ **① no-anchor**（★ 同行无 Go 符号级锚点、★ 但被引区间仍有活代码 ★）
#   ⇒ ★ **补一个复合锚即可判定** ⇒ ★ ⇒ **这是【唯一可机械还】的一大类** ★★
# ★ **② anchorless-void**（★ 无符号锚 ＋ 被引区间已无活代码 ★）
#   ⇒ ★ ⇒ 引用彻底失去所指 ⇒ ★ ⇒ **需 owner 给线索**（★ L300 轮实测：★ 179 条里只有 2 条证据齐全 ★）
# ★ **③ path-unresolved**（★ 被引路径解析不出唯一文件 ★）⇒ ★ ⇒ 路径形态问题 ⇒ ★ ⇒ 实测只有 1 条 ★
#
# ★★★ **★★ 而【本登记册【不参与任何红绿判定】】★★ ★★★：
#
# ★ ★★ 它是【**事实的登记**】、★ 不是【判据】★★ ⇒ ★ ⇒ **⇒ 而【为什么】★：
#   ★ ① 桶成员**依赖 Go 侧行位置**（★ 被引区间里还有没有活代码 ★）⇒ ★ ⇒ **绝对条数会天天漂**
#     ⇒ ★ ⇒ 若拿它做条数棘轮、★ 上游插一行零语义注释就能把门推红（★ L300 轮实测过这个坑 ★）
#   ★ ② 而【完备性对账】是**另一条判据**：★ 扫描器说「有 N 条不判」、★ 登记册必须**逐条对得上**
#     ⇒ ★ ⇒ **⇒ 所以本轮只登记、★ 不判红；★ 而「完备性」由那道对账门单独管** ★★
#   ★ ③ 而【逐条内容漂移】（★ 上游改一行注释、★ 原文就变了 ⇒ 键也变了 ★）⇒ ★ ⇒ **⇒ 不适合做硬门**
#     ⇒ ★ ⇒ **⇒ 而【对账门按【归一化键】（★ 文件 ＋ 行号）比】、★ 原文只作人读信息】★★
#
# ★ 列：★ key ／ file ／ line ／ raw ／ target ／ kind ／ reason
`

// RenderUnjudgedLedger 把登记册渲染成 TSV 文本。
func RenderUnjudgedLedger(entries []UnjudgedEntry) string {
	var b strings.Builder
	b.WriteString(UnjudgedLedgerHeader)
	b.WriteString("#\n")
	b.WriteString("key\tfile\tline\traw\ttarget\tkind\treason\n")
	for _, e := range entries {
		b.WriteString(e.Key)
		b.WriteByte('\t')
		b.WriteString(e.File)
		b.WriteByte('\t')
		b.WriteString(strconv.Itoa(e.Line))
		b.WriteByte('\t')
		b.WriteString(e.Raw)
		b.WriteByte('\t')
		b.WriteString(e.Target)
		b.WriteByte('\t')
		b.WriteString(string(e.Kind))
		b.WriteByte('\t')
		b.WriteString(e.Reason)
		b.WriteByte('\n')
	}
	return b.String()
}

// WriteUnjudgedLedger 把登记册写到磁盘（★ 路径相对仓根 ★）。
func WriteUnjudgedLedger(root string, entries []UnjudgedEntry) error {
	p := filepath.Join(root, filepath.FromSlash(UnjudgedLedgerRel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(RenderUnjudgedLedger(entries)), 0o644)
}

// UnjudgedCounts 按分类计数（★ 读数用 ★）。
func UnjudgedCounts(entries []UnjudgedEntry) map[UnjudgedKind]int {
	out := map[UnjudgedKind]int{}
	for _, e := range entries {
		out[e.Kind]++
	}
	return out
}

var _ = fmt.Sprintf
