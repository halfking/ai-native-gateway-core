// Package navcountguard 是「三份对外设计稿的菜单口径」判据的 **Go 侧实现**。
//
// ★★ **这道包解决的是什么（★ 2026-12-01 L250 轮立项 ★）★★
//
//	★ 活门是 `web/src/config/navCounts.test.ts`（★ vitest 侧 ★）—— 它守
//	  「三份对外设计稿（simple-mode-concept.html / simple-mode-ui-mockup.html /
//	  simple-expert-mode-design.html）里的菜单口径数字 == 锁定值」。
//	★ 但本仓的 codeup 载体（★ `.workflow/main-verify.yml` ★，**唯一在跑的载体** ★）
//	  **没有 node**（★ 该文件第 250–251 行明写 ★）⇒ ⇒ **活门在载体上零覆盖** ★
//	★ ⇒ ⇒ 而「三份对外设计稿」是**对外可传播的产物**（★ 评审稿 / 方案稿 ★）★
//	  ⇒ ⇒ 它们的数字漂了、★ 载体不会拦 ★
//
// ★★ **为什么规则不在 Go 侧重写一遍、★ 而是读同一份 JSON（★ 本轮的关键设计 ★）★★
//
//	★ L249 轮已经把「同一判据的两份实现 ⇒ 副本先漂」这件事修掉了：
//	  判据的**常量 + 规则表 + 文档清单**都搬进了
//	  `web/src/config/navCounts.lock.json`（★ 机器可解析的真源 ★）。
//	★ 本包**只做消费者** ⇒ ⇒ **三处（TS 活门 / 伴随脚本 / 本包）共用一份判据** ★
//	★ ⇒ ⇒ 想让 Go 侧与活门**口径分叉**、★ 已经**无处可分叉** ★
//
// ★★ **本包必须诚实登记的边界（★ 不许夸大 ★）★★
//
//	★ ① **覆盖差异**：★ 本包只复刻 **countRules（11 条口径计数规则）＋ 分解式** ★
//	  ⇒ ★ **不覆盖**活门的 **A 层（真源规模）／B 层（落点规格）／C 层（台账生成器同口径）／
//	    归属表逐条对拍**，★ 也**不覆盖** `STALE_PATTERNS`（★ 旧口径逐条钉死 ★）★
//	  ⇒ ★ **理由不是偷懒、★ 是它们各自依赖 TS 侧的东西**（★ 解析 appNav.ts、★ 跑生成器、
//	    ★ 以及**负向前瞻 `(?<!组 )` —— Go 的 RE2 不支持 lookbehind ★）★
//	  ⇒ ★ ⇒ **本包是【粗粒度兜底】、★ 不是活门的替代** ★
//	★ ② **抽取口径**：★ 本包算的是「剥 style/script/svg ＋ 剥标签」后的正文 ★
//	  —— 与活门的 `docText` **同形** ⇒ ★ 且本包**每次都自己验一次等价性**（★ 见 judge.go ★）★
//	★ ③ **跨语言正则**：★ JS 的 `\s` 含 `\v`／U+00A0，★ Go 的 `\s` 只有 ASCII 空白 ★
//	  ⇒ ⇒ 理论上有细微差异 ⇒ ⇒ **所以本包每次都跑【运行时对拍】**（★ 掩码口径 vs 活门口径 ★）★
//	  ⇒ ⇒ 差异真出现时、★ 本包**自己红**、★ 而不是默默放过 ★
package navcountguard

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// LockRelativePath 是口径真源相对**仓根**的路径。
//
// ★ 为什么真源放在 `web/src/config/` 而不是 `scripts/ursmcheck/`：
//
//	活门（TS）与伴随脚本（.mjs）都要读它 ⇒ ⇒ 放在 web 侧最自然
//	（★ 且 web 的 tsconfig 已开 `resolveJsonModule`、★ vitest/vite 原生支持 JSON import ★）。
const LockRelativePath = "web/src/config/navCounts.lock.json"

// DocDirRelativePath 是三份对外设计稿所在目录（相对仓根）。
const DocDirRelativePath = "docs/03-design/02-feature-design"

// Doc 是一份被守的设计稿。
type Doc struct {
	File  string `json:"file"`
	Label string `json:"label"`
}

// Rule 是一条口径计数规则。
//
// ★ `SkipIfGroup`（★ 可选 ★）的语义：★ 规则用**可选捕获组**把
// 「这一处不是口径数字」的情形显式带出来（★ 例：「· 463 项设置」是设置项数、
// ★ 不是菜单条目数 ★）⇒ ★ 命中了该组 ⇒ **这一处不算口径命中** ★。
//
// ★ 为什么不用负向前瞻 `(?!...)`：★ Go 的 RE2 【不支持 lookahead/lookbehind】★
//
//	⇒ 写成前瞻、★ 本包根本编不出来 ⇒ ⇒ 于是规则改写成「匹配 ＋ 可选组 ＋ 过滤」形态，
//	★ TS 活门与伴随脚本各做那一步过滤（三处口径一致、★ 各自有对拍自证 ★）。
type Rule struct {
	Label       string `json:"label"`
	Pattern     string `json:"pattern"`
	Key         string `json:"key"`
	SkipIfGroup *int   `json:"skipIfGroup"`
}

// Decomposition 是「8 组 N 项 ＋ 顶层 M 项」这种分解式写法。
type Decomposition struct {
	Pattern    string `json:"pattern"`
	GroupItems int    `json:"groupItems"`
}

// Lock 是口径真源（`web/src/config/navCounts.lock.json`）的结构。
//
// ★ 期望值是**硬编码**的（★ 不从 appNav.ts 派生 ★）—— 这是活门刻意保留的纪律：
//
//	期望值要是从被断言对象派生、★ 真源漂了门也跟着漂、★ 门就成了摆设 ★。
type Lock struct {
	Items         int           `json:"items"`
	Paths         int           `json:"paths"`
	Groups        int           `json:"groups"`
	Primary       int           `json:"primary"`
	Exposed       int           `json:"exposed"`
	Folded        int           `json:"folded"`
	VisiblePages  int           `json:"visiblePages"`
	GroupItems    int           `json:"groupItems"`
	Docs          []Doc         `json:"docs"`
	CountRules    []Rule        `json:"countRules"`
	Decomposition Decomposition `json:"decomposition"`
}

// Constant 按 key 取锁定值。
func (l *Lock) Constant(key string) (int, bool) {
	switch key {
	case "items":
		return l.Items, true
	case "paths":
		return l.Paths, true
	case "groups":
		return l.Groups, true
	case "primary":
		return l.Primary, true
	case "exposed":
		return l.Exposed, true
	case "folded":
		return l.Folded, true
	case "visiblePages":
		return l.VisiblePages, true
	case "groupItems":
		return l.GroupItems, true
	default:
		return 0, false
	}
}

// LoadLock 读取口径真源。
//
// ★ **fail-closed**：★ 读不到 / 解析失败 / 字段缺失 ⇒ **一律返回错误** ★
//
//	⇒ ⇒ **绝不用默认值硬跑**（★ 沿 L245 轮那条「取不到计数必须抛错、不能打印告警」★）。
func LoadLock(repoRoot string) (*Lock, error) {
	p := filepath.Join(repoRoot, filepath.FromSlash(LockRelativePath))
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("读不到口径真源 %s：%w", p, err)
	}
	var l Lock
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, fmt.Errorf("口径真源解析失败 %s：%w", p, err)
	}
	if len(l.CountRules) == 0 {
		return nil, fmt.Errorf("口径真源的 countRules 为空：%s", p)
	}
	if len(l.Docs) == 0 {
		return nil, fmt.Errorf("口径真源的 docs 为空：%s", p)
	}
	if l.Decomposition.Pattern == "" {
		return nil, fmt.Errorf("口径真源缺 decomposition：%s", p)
	}
	for _, r := range l.CountRules {
		if _, ok := l.Constant(r.Key); !ok {
			return nil, fmt.Errorf("口径真源的规则「%s」引用了未知 key %s：%s", r.Label, r.Key, p)
		}
	}
	return &l, nil
}
