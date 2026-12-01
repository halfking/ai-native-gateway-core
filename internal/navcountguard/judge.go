package navcountguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Finding 是一处「文档数字 ≠ 锁定值」。
type Finding struct {
	Doc      string
	Label    string
	Line     int
	Context  string
	Expected int
	Actual   int
}

// String 是给人看的报法（★ 与 TS 侧伴随脚本同一形态 ★）。
func (f Finding) String() string {
	return fmt.Sprintf("✗ %s:%d  [%s] 期望 %d 实得 %d", f.Doc, f.Line, f.Label, f.Expected, f.Actual)
}

type hit struct {
	num int
	idx int
}

// findHits 在文本里找一条规则的**口径命中**。
//
// ★ `skipIfGroup`（★ 可选 ★）：★ 命中了该可选组 ⇒ 这一处**不是口径数字** ★
//
//	⇒ ⇒ 直接跳过（★ 与 TS 活门、伴随脚本同一套过滤 ★）。
func findHits(text string, re *regexp.Regexp, skipIfGroup *int) []hit {
	var out []hit
	for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
		if skipIfGroup != nil {
			g := *skipIfGroup
			if 2*g+1 < len(m) && m[2*g] >= 0 {
				continue
			}
		}
		if len(m) < 4 || m[2] < 0 {
			continue
		}
		n, err := strconv.Atoi(text[m[2]:m[3]])
		if err != nil {
			continue
		}
		out = append(out, hit{num: n, idx: m[0]})
	}
	return out
}

// nums 只取命中里的数字（★ 用于跨口径对拍 ★）。
func nums(hs []hit) []int {
	out := make([]int, 0, len(hs))
	for _, h := range hs {
		out = append(out, h.num)
	}
	return out
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Judge 对 docDir 下的三份稿跑口径判据。
//
// ★ 返回两样东西（★ 分开是有意的 ★）：
//
//	① `findings` —— 数字与锁定值不符的地方（★ 这才是门要红的东西 ★）；
//	② `errs`    —— **取不到真源/文档**与**跨口径对拍失败**（★ fail-closed ★）。
//
// ★★ **为什么每次都要跑「跨口径对拍」（★ 本包最要紧的一条 ★）★★
//
//	★ 本包用「等长掩码」抽取（★ 为了给行号 ★），★ 而活门用「折叠空白」抽取 ★
//	★ ⇒ 两套抽取**可能**给出不同的命中集（★ 例：JS 的 `\s` 含 U+00A0、★ Go 的 `\s` 不含 ★）★
//	★ ⇒ ⇒ 若只看掩码那一边、★ 差异会被**静默吞掉** ★
//	★ ⇒ ⇒ 所以每次都把两边的命中集**逐条对拍**、★ 不等就**自己红** ★
//	★ ⇒ ⇒ 本包永远不会「用一个自己没验过的口径」去判真源 ★
func Judge(lock *Lock, docDir string) ([]Finding, []error) {
	var findings []Finding
	var errs []error

	ruleRes := map[string]*regexp.Regexp{}
	compile := func(pattern string) (*regexp.Regexp, error) {
		if re, ok := ruleRes[pattern]; ok {
			return re, nil
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, err
		}
		ruleRes[pattern] = re
		return re, nil
	}

	for _, d := range lock.Docs {
		p := filepath.Join(docDir, d.File)
		raw, err := os.ReadFile(p)
		if err != nil {
			errs = append(errs, fmt.Errorf("读不到文档 %s：%w", d.File, err))
			continue
		}
		html := string(raw)
		masked := maskFn(html)
		collapsed := CollapsedText(html)
		htmlLines := strings.Split(html, "\n")

		// ── countRules ──
		for _, rule := range lock.CountRules {
			re, err := compile(rule.Pattern)
			if err != nil {
				errs = append(errs, fmt.Errorf("规则「%s」的正则编不出来 %q：%w", rule.Label, rule.Pattern, err))
				continue
			}
			expected, _ := lock.Constant(rule.Key)
			hm := findHits(masked, re, rule.SkipIfGroup)
			hc := findHits(collapsed, re, rule.SkipIfGroup)
			if !sameInts(nums(hm), nums(hc)) {
				errs = append(errs, fmt.Errorf(
					"%s  [对拍自证失败] %s：掩码抽取与活门抽取的命中集不一致（掩码 %v ／ 活门 %v）",
					d.File, rule.Label, nums(hm), nums(hc)))
				continue
			}
			for _, h := range hm {
				if h.num == expected {
					continue
				}
				line := LineOf(masked, h.idx)
				ctx := ""
				if line-1 < len(htmlLines) {
					ctx = strings.TrimSpace(htmlLines[line-1])
				}
				if len(ctx) > 190 {
					ctx = ctx[:190]
				}
				findings = append(findings, Finding{
					Doc: d.File, Label: rule.Label, Line: line,
					Context: ctx, Expected: expected, Actual: h.num,
				})
			}
		}

		// ── 分解式：「8 组 68 项 ＋ 顶层 3 项 = 71」 ──
		{
			re, err := compile(lock.Decomposition.Pattern)
			if err != nil {
				errs = append(errs, fmt.Errorf("分解式的正则编不出来 %q：%w", lock.Decomposition.Pattern, err))
				continue
			}
			want := []int{lock.Groups, lock.Decomposition.GroupItems, lock.Primary, lock.Items}
			names := []string{"分组数", "分组项数", "顶层项数", "总数"}
			mDecomp := re.FindAllStringSubmatchIndex(masked, -1)
			cDecomp := re.FindAllStringSubmatchIndex(collapsed, -1)
			if len(mDecomp) != len(cDecomp) {
				errs = append(errs, fmt.Errorf("%s  [对拍自证失败] 分解式：命中处数不一致（掩码 %d ／ 活门 %d）",
					d.File, len(mDecomp), len(cDecomp)))
				continue
			}
			for k, m := range mDecomp {
				for g := 1; g <= 4 && 2*g+1 < len(m); g++ {
					if m[2*g] < 0 {
						continue // 「= 总数」可有可无
					}
					v, err := strconv.Atoi(masked[m[2*g]:m[2*g+1]])
					if err != nil {
						continue
					}
					if v == want[g-1] {
						continue
					}
					line := LineOf(masked, m[0])
					ctx := ""
					if line-1 < len(htmlLines) {
						ctx = strings.TrimSpace(htmlLines[line-1])
					}
					if len(ctx) > 190 {
						ctx = ctx[:190]
					}
					findings = append(findings, Finding{
						Doc: d.File, Label: "分解式·" + names[g-1], Line: line,
						Context: ctx, Expected: want[g-1], Actual: v,
					})
				}
				_ = k
			}
		}
	}

	return findings, errs
}
