package navcountguard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
)

// ★★ **跨语言对拍用的命中集快照（★ L250 轮 ★）★★
//
// ★★ **为什么需要它（★ 这不是锦上添花 ★）★★
//
//	★ 本包（Go 侧载体门）声称「与 TS 活门**同口径**」★
//	★ ⇒ ★ 而「同口径」这句话**不能靠嘴说** ⇒ ★ 得能**逐条复算** ★
//	★ ⇒ ★ 风险在哪：★ 抽取与匹配在 **JS 与 Go 两个正则引擎**里各写了一遍 ★
//	  ⇒ ★ 例：JS 的 `\s` 含 `\v`／U+00A0、★ Go 的 `\s` 只有 ASCII 空白 ★
//	  ⇒ ★ 差异真出现时、★ 两边会给出**不同的命中集** ★
//	★ ⇒ ★ 本包**内部**的对拍（★ 掩码 vs 折叠 ★）验的是「Go 自己两套抽取一致」★
//	  ⇒ ★ 它**验不到**「Go 的折叠 == TS 的折叠」★ ⇒ ★ **这是本包的真实盲区** ★
//	★ ⇒ ⇒ 所以要有这份 dump：★ **JS 侧吐一份、★ Go 侧吐一份、★ 逐字节相等才算数** ★
//
// ★★ **为什么它【不是门】、★ 而是维护期工具 ★★
//
//	★ dump 的内容**跟着文档走**（★ 稿子一改、★ 命中集就变 ★）★
//	★ ⇒ ★ 若把它做成「提交一份快照、★ 门断言相等」⇒ ★ **每次改稿子都要重生成快照** ★
//	★ ⇒ ★ 那不是门、★ 是**摩擦** ⇒ ⇒ **不做** ★
//	★ ⇒ ★ 它的定位是：**一条可复算的核对方法** ★
//	  （★ 办法：`bash scripts/checks/navcount-crosslang-compare.sh` ★）★

// HitsDumpSchema 是 dump 的**格式标识**（★ 两边必须一致 ★）。
const HitsDumpSchema = "navcount-hits-v1"

// RuleHits 是一条规则在某份稿上的命中集。
type RuleHits struct {
	Label string   `json:"label"`
	Hits  []string `json:"hits"`
}

// DocHits 是一份稿的全部命中集。
type DocHits struct {
	File          string     `json:"file"`
	Rules         []RuleHits `json:"rules"`
	Decomposition []string   `json:"decomposition"`
}

// HitsDump 是整份 dump。
type HitsDump struct {
	Schema string    `json:"schema"`
	Docs   []DocHits `json:"docs"`
}

// DumpHits 产出命中集快照（★ 与 `scripts/scan-nav-count-mismatch.mjs --dump` **同格式** ★）。
//
// ★ 抽取用**掩码口径**（★ 与 JS 侧 dump 同一套 ★）⇒ ⇒ 两侧逐字节可比 ★。
func DumpHits(lock *Lock, docDir string) (*HitsDump, error) {
	d := &HitsDump{Schema: HitsDumpSchema}
	for _, doc := range lock.Docs {
		raw, err := os.ReadFile(docDir + string(os.PathSeparator) + doc.File)
		if err != nil {
			return nil, fmt.Errorf("读不到文档 %s：%w", doc.File, err)
		}
		html := string(raw)
		masked := maskFn(html)
		dh := DocHits{File: doc.File, Rules: []RuleHits{}, Decomposition: []string{}}

		for _, rule := range lock.CountRules {
			re, err := regexp.Compile(rule.Pattern)
			if err != nil {
				return nil, fmt.Errorf("规则「%s」的正则编不出来 %q：%w", rule.Label, rule.Pattern, err)
			}
			hits := findHits(masked, re, rule.SkipIfGroup)
			ss := make([]string, 0, len(hits))
			for _, h := range hits {
				ss = append(ss, strconv.Itoa(h.num))
			}
			dh.Rules = append(dh.Rules, RuleHits{Label: rule.Label, Hits: ss})
		}

		re, err := regexp.Compile(lock.Decomposition.Pattern)
		if err != nil {
			return nil, fmt.Errorf("分解式的正则编不出来 %q：%w", lock.Decomposition.Pattern, err)
		}
		for _, m := range re.FindAllStringSubmatchIndex(masked, -1) {
			parts := []string{"", "", "", ""}
			for g := 1; g <= 4 && 2*g+1 < len(m); g++ {
				if m[2*g] < 0 {
					continue
				}
				parts[g-1] = masked[m[2*g]:m[2*g+1]]
			}
			dh.Decomposition = append(dh.Decomposition, parts[0]+"|"+parts[1]+"|"+parts[2]+"|"+parts[3])
		}
		d.Docs = append(d.Docs, dh)
	}
	return d, nil
}

// WriteHitsDump 把 dump 写成**紧凑 JSON**（★ 与 JS 侧 `JSON.stringify` 同形 ★）。
//
// ★ 刻意**关掉 HTML 转义**（★ Go 默认会把 `<`／`>`／`&` 转成 \u00xx ★）
//
//	⇒ ⇒ 否则与 JS 侧**逐字节不等**、★ 而那不是真差异、★ 只是转义写法不同 ★。
func WriteHitsDump(path string, d *HitsDump) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(d); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}
