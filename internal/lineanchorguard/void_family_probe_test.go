package lineanchorguard_test

// void_family_probe_test.go —— 「无锚·区间已失效」族的**诊断探针**（★ 2026-12-02 L300 轮新增 ★）
//
// ★★ 这道探针补的是哪块缺口 ★★
//
// ★ 「无锚·区间已失效」这一族（★ `BucketAnchorlessVoid` ★）是 handoff §5 那个「不判」大面里
//   ★ **最重的一块真债**：★ 它的被引区间**已经没有活代码**了 ⇒ ★ 引用彻底失去所指 ★★
//
// ★ ★★ **而【为什么它此前一直没有台账】★★：
//
// ★ 扫描器的注释里写得很直白（★ `scan.go` 的 `BucketAnchorlessVoid` ★）：
// ★ 「被引区间是否还有活代码」是**行号级事实** ⇒ ★ 它对**纯位移**敏感 ★
// ⇒ ★ ⇒ 上游改一次 Go 文件、★ 这一族的条数就变一批 ⇒ ★ ⇒ **绝对条数棘轮会天天红** ★
// ⇒ ★ ⇒ 所以它【只做分桶、★ 不判红】—— ★ 而**分桶至今没有配套台账** ★★
//
// ★★ **★ 而本探针给出的是【比条数更耐用的东西】★★：
//
// ★ ① **逐条 dump**：★ 每条引用的前端原文、★ 被引区间、★ 目标文件那几行长什么样 ★
// ② **候选声明分类**：★ 被引区间落在哪个顶层声明的**文档注释区**里 ⇒ ★ ⇒ 候选唯一？ ★
// ③ **反向印证**：★ 前端那一行**自己提到了**目标文件里的哪个符号？ ★
//   ⇒ ★ 若前端提到的符号**恰好一个**、★ 且它的文档注释区**覆盖**被引区间 ★
//   ⇒ ★ ⇒ ★ **⇒ 那条引用【确实在说那个符号】、★ 只是指错了行** ★
//   ⇒ ★ ⇒ ★ **⇒ 而这是本族里【唯一可机械修】的一小撮**（★ 证据齐全 ⇒ 修它零风险 ★）★★
//
// ★★★ **★★ 而【本轮【没有】修它、★ 为什么】★★★：
//
// ★ ③ 那一小撮**实测只有 2 条**（★ 见 `TestVoidFamilyClassify` 的读数 ★）
// ⇒ ★ ⇒ ★ **⇒ 而【剩下的 179 条】：★ 前端那一行根本没提到任何目标符号 ★**
//   ⇒ ★ ⇒ ★ **⇒ 无从判断它【到底指着谁】** ⇒ ★ ⇒ **⇒ 机械重定位 = 猜** ★
//   ⇒ ★ ⇒ ★ **⇒ 所以本轮【只把它量化、★ 不动它】**（★ 改动零 ⇒ 风险零 ★）★★
//   ⇒ ★ ⇒ ★ **⇒ 而「那 179 条怎么还」登记为待裁决项**（★ 需要 owner 口径 ★）★★

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// ── 事实 ────────────────────────────────────────────────────────────

type voidFact struct {
	File    string
	Line    int
	Raw     string
	Target  string
	From    int
	To      int
	GoLines int
	Text    string
}

type voidClass struct {
	File     string
	Line     int
	Raw      string
	Target   string
	From     int
	To       int
	Class    string
	CandName string
	CandLine int
	Corrob   bool
}

var voidIdentRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]{2,}`)

// voidCollect 收集这一族的逐条事实。
func voidCollect(t *testing.T, root string) []voidFact {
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
	goCache := map[string][]string{}
	goLines := func(rel string) []string {
		if v, ok := goCache[rel]; ok {
			return v
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			goCache[rel] = nil
			return nil
		}
		v := strings.Split(string(b), "\n")
		goCache[rel] = v
		return v
	}
	var out []voidFact
	for _, f := range findings {
		if f.Bucket != lineanchorguard.BucketAnchorlessVoid {
			continue
		}
		rel := filepath.Join("web-mobile/src", filepath.FromSlash(f.Ref.File))
		sl := readLines(rel)
		var text string
		if f.Ref.Line-1 >= 0 && f.Ref.Line-1 < len(sl) {
			text = strings.TrimSpace(sl[f.Ref.Line-1])
		}
		gl := goLines(f.Target)
		out = append(out, voidFact{
			File: f.Ref.File, Line: f.Ref.Line, Raw: f.Ref.Raw, Target: f.Target,
			From: f.Ref.From, To: f.Ref.To, GoLines: len(gl), Text: text,
		})
	}
	return out
}

// voidDocRegion 返回声明 d 的【文档注释区】＝ [lo, d.Start-1]。
func voidDocRegion(lines []string, d declRange) (int, int) {
	lo := d.Start - 1
	for i := d.Start - 2; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t == "" || strings.HasPrefix(t, "//") {
			lo = i + 1
			continue
		}
		break
	}
	for lo < d.Start-1 && strings.TrimSpace(lines[lo]) == "" {
		lo++
	}
	return lo, d.Start - 1
}

// voidClassify 逐条分类（★ 候选声明 ＋ 反向印证 ★）。
func voidClassify(t *testing.T, root string) []voidClass {
	t.Helper()
	facts := voidCollect(t, root)
	relCache := map[string][]string{}
	readLines := func(rel string) []string {
		if v, ok := relCache[rel]; ok {
			return v
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			relCache[rel] = nil
			return nil
		}
		v := strings.Split(string(b), "\n")
		relCache[rel] = v
		return v
	}
	declCache := map[string][]declRange{}
	decls := func(rel string) []declRange {
		if v, ok := declCache[rel]; ok {
			return v
		}
		dv := anchorTopDecls(t, root, rel)
		declCache[rel] = dv
		return dv
	}
	var out []voidClass
	for _, v := range facts {
		gl := readLines(v.Target)
		ds := decls(v.Target)
		names := map[string]bool{}
		for _, d := range ds {
			names[d.Name] = true
		}
		// ★ ① 前端那一行（★ 及上下各 2 行 ★）提到了哪些目标文件的顶层声明名 ★
		rel := filepath.Join("web-mobile/src", filepath.FromSlash(v.File))
		fl := readLines(rel)
		lo, hi := v.Line-3, v.Line+2
		if lo < 1 {
			lo = 1
		}
		if hi > len(fl) {
			hi = len(fl)
		}
		seen := map[string]bool{}
		var named []string
		for i := lo; i <= hi; i++ {
			for _, m := range voidIdentRe.FindAllString(fl[i-1], -1) {
				if names[m] && !seen[m] {
					seen[m] = true
					named = append(named, m)
				}
			}
		}
		sort.Strings(named)
		// ★ ② 候选声明：★ 被引区间整体落在某个声明的文档注释区里 ★
		var cands []declRange
		for _, d := range ds {
			dlo, dhi := voidDocRegion(gl, d)
			if dlo > dhi {
				continue
			}
			if v.From >= dlo && v.To <= dhi {
				cands = append(cands, d)
			}
		}
		cls := "void-candidate-none"
		candName, candLine := "", 0
		switch len(cands) {
		case 0:
		case 1:
			cls = "void-unique-candidate"
			candName, candLine = cands[0].Name, cands[0].Start
		default:
			cls = "void-candidate-multi"
		}
		corrob := false
		if len(named) == 1 {
			for _, d := range ds {
				if d.Name != named[0] {
					continue
				}
				dlo, dhi := voidDocRegion(gl, d)
				if dlo <= v.From && v.To <= dhi {
					corrob = true
				}
			}
		}
		switch {
		case corrob:
			cls = "void-evidence-complete"
		case len(named) == 0:
			cls = "void-frontend-names-none"
		case len(named) == 1:
			cls = "void-frontend-names-one-not-doc"
		default:
			cls = "void-frontend-names-many"
		}
		out = append(out, voidClass{
			File: v.File, Line: v.Line, Raw: v.Raw, Target: v.Target,
			From: v.From, To: v.To, Class: cls, CandName: candName,
			CandLine: candLine, Corrob: corrob,
		})
	}
	return out
}

// TestVoidFamilyClassify 打印这一族的分类读数（★ 诊断、★ 不棘轮 ★）。
func TestVoidFamilyClassify(t *testing.T) {
	root := repoRoot(t)
	cs := voidClassify(t, root)
	byClass := map[string]int{}
	for _, c := range cs {
		byClass[c.Class]++
	}
	fmt.Printf("VOID_TOTAL=%d\n", len(cs))
	keys := make([]string, 0, len(byClass))
	for k := range byClass {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("  %s : %d\n", k, byClass[k])
	}
	// ★ 证据齐全的那几条：★ 逐条打印、★ 供人工核对 ★
	for _, c := range cs {
		if c.Class != "void-evidence-complete" {
			continue
		}
		fmt.Printf("EVIDENCE %s:%d %s ⇒ %s（候选 %s @ 行 %d）\n",
			c.File, c.Line, c.Raw, c.Target, c.CandName, c.CandLine)
	}
}
