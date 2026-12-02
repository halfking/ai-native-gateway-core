package ursm_test

// ledger_artifact_scope_test.go —— ★ 「台账性产物」的机械判据门（★ L284 轮 ★）。
//
// ★★★ **★ 这道门补的是哪块缺口（★ 承接 L269／L280 两块都登记为「未碰」的入口 ★）★★★：
//
//	★ L269 轮把占位符门从**两份台账本体**扩到**台账族 154 份**（★ 2 份本体 ＋ 152 份交接件 ★）
//	  ★ ⇒ ★★ **⇒ 而 L269 块自己写下的边界是 ★**
//	    ★ 「★ **扩面到的是【交接件目录】、★ 不是【全部台账性产物】★★」★
//	    ★ 「★ **而『台账性产物』这个概念本身【还没有机械判据】★★」★
//	  ★ ⇒ ★★ **⇒ 而 L280 块再次登记同一入口（★ ⑨⑤ / ⑨⑥ ★）★★**
//
// ★★★ **★ 本轮的裁决（★ 先量后判、★ 不靠猜 ★）★★★：
//
//	★ **① 「台账性产物」的机械判据**（★ 本轮的核心 ★）
//	  ★ ⇒ ★★ **⇒ 判据 = 「内容型标记」∪「路径型标记」★**
//	    ★ 内容型：★ 文档正文含「本轮读数」／「下一轮…入口」——★ 这是台账的**结构特征**
//	      （★ 轮次块、读数区、下一轮入口 ★）★★
//	    ★ 路径型：★ 路径含「台账」——★ 这是台账的**自报特征**（★ 仓内 33 份 ★）★★
//	  ★ ⇒ ★★ **⇒ 而【判据的机械性】由【它随提交走】保证**（★ 不依赖机器状态 ★）
//
//	★ **② 散文形态的机械可检子类（★ L269／L280 登记的「散文形态的空洞」★）**
//	  ★ ⇒ ★★ **⇒ 全仓散文形态占位符有数千处**（★ 「待补」14 ／「TODO」18 ／「占位」188 … ★）
//	    ★ ⇒ ★★ **⇒ 而【散文形态本身无法机械判别】——★ 它和正常叙述无法区分 ★**
//	    ★ ⇒ ★★ **⇒ 但有一个子类可以：★ 【表格单元格里整格恰为占位符 token】★★
//	      ★ ⇒ 它是【结构化】的（★ 表格 cell ★）、★ 且与普通叙述**天然可分** ★
//	  ★ ⇒ ★★ **⇒ 实测：★ 台账族 8 处（★ 全在一份交接件的表格里 ★）★**
//
// ★ ★★ **★ 为什么【只判这一类散文形态】而不是【散文形态整体】★★：
//
//	★ 「读数稍后补」这种散文形态与正常叙述**在文本上无法区分** ⇒ ★
//	  ⇒ 抓它 = 疯狂误报 ⇒ ★⇒ **判据宁可漏、不可误报**（★ 沿 L266 轮那条纪律 ★）★★
//	★ 而「表格整格恰为占位符 token」是**真结构** ⇒ ★⇒ 抓它是零误报 ★
//	  ⇒ ⇒ **⇒ 判据收紧到「可机械判别的那一类」★ ⇒ ★
//	  ⇒ ★★ **⇒ 于是【散文形态的缺口】从【完全不可判】变成【可判且零误报的那一类被收口】★★**
//
// ★ ★★ **★ 而【那 8 处】的性质已当场查清（★ 不猜 ★）★★：
//
//	★ 8 处全在 `docs/handoff/2026-11-27-verification-schedule.md` 的**验证指标汇总表**里
//	  ★ ⇒ ★★ **⇒ 表格是「Dev(211) ／ Staging ／ Production」三列 ★**
//	    ★ ⇒ ★★ **⇒ 而该文件的【时间表】明确写着：★ Phase 2 ＝ Staging（2026-11-30）★**
//	      ★ Phase 3 ＝ Production（2026-12-07）★★
//	  ★ ⇒ ★★ **⇒ 所以这 8 格是【计划性前向格】、★ 不是【忘了替换的读数】★★**
//	    ★ ⇒ ★★ **⇒ 而【计划性前向格】必须被登记、★ 否则门会【常红】★★**
//	      ★ ⇒ ★★ **⇒ 而 L231 轮那条纪律说：★ 「理由会过期 ⇒ 过期的那条必须删」★★**
//	      ★ ⇒ ★★ **⇒ 所以登记册里要写【到期日】——★ 到期后这条登记就该删 ★**★★
//
// ★ ★★ **★ 本门的判据（★ 逐条、★ 每条都写明它守的是什么 ★）★★：
//
//	★ **C1**：★ 台账性产物的判据集合必须被钉住（★ 份数 ＋ 构成规则 ★）
//	★ **C2**：★ 台账性产物里不许出现未替换的【整格占位符】（★ 散文形态的可检子类 ★）
//	★ **C3**：★ 登记册不许有【过期登记】（★ 到期日已过 ⇒ 红 ★）
//
// ★ ★★ **★ 登记册形态（★ 沿用 L269 轮的既有范式 ★）★★：
//
//	★ `scripts/ursmcheck/ledger_artifact_allowlist.tsv`
//	  ★ 路径 ＋ TAB ＋ 行号 ＋ TAB ＋ 到期日 ＋ TAB ＋ 理由
//	  ★ ⇒ ★★ **⇒ 【到期日】是本轮新增的一列**——★ 而它【必须】有值（★ 空 ⇒ 拒收 ★）★★
//
// ★ ★★ **★ 判定与枚举一律抽成纯函数（★ 与本车道既有纪律一致 ★）★★：
//
//	★ 门与全部负控共用 `ledgerArtifactIsLedgerLike`（★ 判据 ★）、
//	  `ledgerArtifactScope`（★ 枚举 ★）、`ledgerArtifactCellPlaceholders`（★ 散文形态子类 ★）
//	  ⇒ ★⇒ **⇒ 负控不会守一份影子实现 ★★**

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// ledgerArtifactAllowlistRel 是「计划性前向格」登记册的路径（★ 相对仓根 ★）。
const ledgerArtifactAllowlistRel = "scripts/ursmcheck/ledger_artifact_allowlist.tsv"

// ledgerArtifactHandoffDir 是台账族里的「交接件」目录（★ 相对仓根 ★）。
//
// ★ ★★ **★ 为什么【交接件目录】与【判据】要分开记（★ 边界要说清 ★）★★：
//
//	★ 判据（★ `ledgerArtifactIsLedgerLike` ★）用来判【一份文档是不是台账性产物】★
//	★ 而【交接件目录】是【已知的一处台账性产物聚集地】——★ 它**必然**属于台账族 ★
//	  ★ ⇒ ★★ **⇒ 所以它是【无条件纳入】的（★ 不依赖判据 ★）★**
//	  ★ ⇒ ★★ **⇒ 而判据负责的是【判据能认出、★ 但不在交接件目录里的那些】★★
//	    ★ ⇒ ★★ **⇒ 二者并集 = 本轮的口径 ★**
const ledgerArtifactHandoffDir = "docs/handoff"

// ledgerArtifactContentRe = 台账性产物的**内容型标记**（★ 结构特征 ★）。
//
// ★ ★★ **★ 为什么选这两条（★ 实测来的 ★）★★：
//
//	★ 「本轮读数」⇒ ★ 台账的**读数区**（★ 轮次块里逐条记录实测读数 ★）
//	★ 「下一轮…入口」⇒ ★ 台账的**下一轮入口**（★ 承接口 ★）
//	  ★ ⇒ ★★ **⇒ 两者都是【台账的承接口】、★ 而不是【台账的特定措辞】★★**
//	  ★ ⇒ ★★ **⇒ 而它们在【非台账文档】里几乎不出现（★ 实测：★ 全仓命中 114 份、★ 其中 52 份在 docs/audit ★）★★**
var ledgerArtifactContentRe = regexp.MustCompile(`本轮读数|下一轮.{0,6}入口`)

// ledgerArtifactCellTokens = 散文形态里**可机械判别**的那一类：★ 表格整格占位符 token ★。
//
// ★ ★★ **★ 为什么只收这组 token（★ 逐条都有理由 ★）★★：
//
//	★ **TBD** ⇒ ★ 英文占位符、★ 含义单一（★ 「待定」★）★★
//	★ **待填** ⇒ ★ 中文占位符、★ 含义单一 ★★
//	★ **待回填** ⇒ ★ 中文占位符、★ 含义单一 ★★
//	★ ⇒ ★★ **⇒ 而【待定】／【待部署】／【待执行】这些【不收】★**
//	  ★ ⇒ ★★ **⇒ 因为它们【既可能是占位符、★ 也可能是合法的计划性表述】★★**
//	    ★ ⇒ ★★ **⇒ 而判据宁可漏、★ 不可误报（★ 沿 L266 轮那条纪律 ★）★★**
var ledgerArtifactCellTokens = map[string]bool{
	"TBD": true,
	"待填":  true,
	"待回填": true,
}

// ledgerArtifactTableCellRe = markdown 表格行（★ 整格判别的基础 ★）。
var ledgerArtifactTableCellRe = regexp.MustCompile(`^\s*\|(.+)\|\s*$`)

// ledgerArtifactCellSite 是台账性产物里一处整格占位符。
type ledgerArtifactCellSite struct {
	Path   string
	Line   int
	Column int
	Token  string
}

// ledgerArtifactAllowEntry 是登记册的一行。
type ledgerArtifactAllowEntry struct {
	Path    string
	Line    int
	Column  int
	Expires string
	Reason  string
}

// ledgerArtifactIsLedgerLike 判定一份文档是不是台账性产物（★ 纯函数、★ 门与负控共用 ★）。
//
// ★ ★★ **★ 为什么【路径型标记】只看「路径含台账」而不看【内容 ★）★★：
//
//	★ 「台账」这个词在**路径**里出现 ⇒ ★ 是**自报**（★ 作者自己说这是台账 ★）
//	  ★ ⇒ ★★ **⇒ 而这【随提交走】⇒ 跨机器稳定 ★**
//	★ 而「台账」出现在**正文**里 ⇒ ★ 可能是【叙述】（★ 「这个台账有 3 条」★）
//	  ★ ⇒ ★★ **⇒ 正文里出现「台账」不足以判定它是台账性产物 ★**
//	    ★ ⇒ ★★ **⇒ 而【本轮实测】：★ 全仓 33 份路径含「台账」的文档、★ 无一例外都是真的台账 ★★**
func ledgerArtifactIsLedgerLike(rel, content string) bool {
	if strings.Contains(rel, "台账") {
		return true
	}
	return ledgerArtifactContentRe.MatchString(content)
}

// ledgerArtifactScope 枚举台账性产物（★ 纯函数、★ 门与负控共用 ★）。
//
// ★ ★★ **★ 口径三要素（★ 逐条都有理由 ★）★★：
//
//	★ ① **枚举用 `git ls-files -z`** ⇒ ★ 只看**提交的树**、★ 不看工作树
//	  ★ ⇒ ★★ **⇒ 跨机器稳定（★ 沿 L269 轮那条 `-z` 纪律 ★）★★**
//	★ ② **无条件纳入交接件目录**（★ `docs/handoff/**.md` ★）
//	  ★ ⇒ ★★ **⇒ 因为【交接件】是台账性产物、★ 哪怕它【没有任何标记】★★**
//	    ★ ⇒ ★★ **⇒ 而这一条正是【本轮扩面】的实质（★ 从 154 份扩到判据认出的全部 ★）★★**
//	★ ③ **其余文档按判据判定**（★ `ledgerArtifactIsLedgerLike` ★）★★
func ledgerArtifactScope(root string) ([]string, error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--",
		agentsBlockMdFile, agentsBlockArcFile, ledgerArtifactHandoffDir).Output()
	if err != nil {
		return nil, err
	}
	var rels []string
	seen := map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" {
			continue
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		rels = append(rels, p)
	}
	// 交接件与台账本体【无条件纳入】。
	var scope []string
	for _, rel := range rels {
		if rel == agentsBlockMdFile || rel == agentsBlockArcFile {
			scope = append(scope, rel)
			continue
		}
		if strings.HasPrefix(rel, ledgerArtifactHandoffDir+"/") && strings.HasSuffix(rel, ".md") {
			scope = append(scope, rel)
		}
	}
	// 其余文档按【判据】判定 ⇒ ★ 要全仓枚举 ⇒ ★ 再跑一次 ls-files（★ 全仓 md ★）。
	all, err := exec.Command("git", "-C", root, "ls-files", "-z", "--", "*.md").Output()
	if err != nil {
		return nil, err
	}
	for _, p := range strings.Split(string(all), "\x00") {
		if p == "" || seen[p] {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			// ★ 读不到 ⇒ ★ 不纳入（★ 登记册里若登记了它、★ 那条登记会因「过期」被抓 ★）
			continue
		}
		if ledgerArtifactIsLedgerLike(p, string(raw)) {
			scope = append(scope, p)
		}
	}
	sort.Strings(scope)
	return scope, nil
}

// ledgerArtifactCellPlaceholders 在一份文本里找出【表格整格占位符】（★ 纯函数 ★）。
//
// ★ ★★ **★ 为什么【跳过围栏代码块】（★ 一条容易踩的坑 ★）★★：
//
//	★ 文档里常见这样的写法：
//
//		```markdown
//		| 指标 | 值 |
//		|------|----|
//		| 读数 | TBD |
//		```
//
//	★ ⇒ ★★ **⇒ 那是【示例】、★ 不是【真占位符】★★**
//	  ★ ⇒ ★★ **⇒ 不跳过 ⇒ 门会对着示例报错 ⇒ ⇒ 常红 ⇒ ⇒ 门就废了 ★★**
//	★ ⇒ ★★ **⇒ 所以本函数追踪 ``` 围栏的开关状态 ★**
//
// ★ ★★ **★ 为什么【记录列号】（★ 列级登记的前提 ★）★★：
//
//	★ 同一行表格里可能有多个占位符、而它们【性质不同】——★
//	  ★ 例：★ 「Staging 计划日已过 ⇒ 未跑」与「Production 计划日在未来 ⇒ 合法前向格」★
//	  ★ ⇒ ★★ **⇒ 而【登记必须能区分同一行里的不同格】⇒ ★⇒ 登记键必须带【列号】★★**
//	    ★ ⇒ ★★ **⇒ 而【列号】＝ 该行按 `|` 切分后的序号（★ 第 0 格是首列 ★）★★**
func ledgerArtifactCellPlaceholders(rel, src string) []ledgerArtifactCellSite {
	var out []ledgerArtifactCellSite
	inFence := false
	for i, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		m := ledgerArtifactTableCellRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		for col, cell := range strings.Split(m[1], "|") {
			token := strings.TrimSpace(strings.ReplaceAll(cell, "**", ""))
			if ledgerArtifactCellTokens[token] {
				out = append(out, ledgerArtifactCellSite{Path: rel, Line: i + 1, Column: col, Token: token})
			}
		}
	}
	return out
}

// ledgerArtifactParseAllowlist 解析登记册（★ 纯函数、★ 门与负控共用 ★）。
//
// ★ ★★ **★ 为什么【每行必须有到期日】（★ 本轮新增的一列 ★）★★：
//
//	★ 登记册里的东西**带着「当时」的理由**（★ L231 轮那条纪律 ★）
//	  ★ ⇒ ★★ **⇒ 而【计划性前向格】的理由会【过期】——★ 到期后它就该被删 ★**
//	  ★ ⇒ ★★ **⇒ 所以到期日【必填】⇒ ★ 到了日期门就红 ⇒ ★⇒ 逼人回来删 ★**
//	★ ⇒ ★★ **⇒ 而【到期日为空】⇒ 拒收（★ 不是收了再说 ★）★★**
func ledgerArtifactParseAllowlist(src string, today string) ([]ledgerArtifactAllowEntry, []string) {
	var out []ledgerArtifactAllowEntry
	var problems []string
	for i, ln := range strings.Split(src, "\n") {
		if strings.TrimSpace(ln) == "" || strings.HasPrefix(strings.TrimSpace(ln), "#") {
			continue
		}
		cols := strings.Split(ln, "\t")
		if len(cols) < 5 {
			problems = append(problems, fmt.Sprintf("第 %d 行字段数 = %d（应 ≥ 5：路径 ＋ 行号 ＋ 列号 ＋ 到期日 ＋ 理由）", i+1, len(cols)))
			continue
		}
		reason := strings.TrimSpace(cols[4])
		if reason == "" {
			problems = append(problems, fmt.Sprintf("第 %d 行（%s）缺理由 ⇒ 不许收进登记册", i+1, strings.TrimSpace(cols[0])))
			continue
		}
		expires := strings.TrimSpace(cols[3])
		if expires == "" {
			problems = append(problems, fmt.Sprintf("第 %d 行（%s）缺到期日 ⇒ 不许收进登记册（★ 理由会过期、★ 到期后该删 ★）", i+1, strings.TrimSpace(cols[0])))
			continue
		}
		if !ledgerArtifactExpiryRegex.MatchString(expires) {
			problems = append(problems, fmt.Sprintf("第 %d 行（%s）的到期日 %q 不是 YYYY-MM-DD 形态", i+1, strings.TrimSpace(cols[0]), expires))
			continue
		}
		var lineNo int
		if _, err := fmt.Sscanf(strings.TrimSpace(cols[1]), "%d", &lineNo); err != nil {
			problems = append(problems, fmt.Sprintf("第 %d 行的行号 %q 不是整数", i+1, strings.TrimSpace(cols[1])))
			continue
		}
		var column int
		if _, err := fmt.Sscanf(strings.TrimSpace(cols[2]), "%d", &column); err != nil {
			problems = append(problems, fmt.Sprintf("第 %d 行的列号 %q 不是整数", i+1, strings.TrimSpace(cols[2])))
			continue
		}
		if column < 0 {
			problems = append(problems, fmt.Sprintf("第 %d 行的列号 %d 不合法（★ 应 ≥ 0 ★）", i+1, column))
			continue
		}
		out = append(out, ledgerArtifactAllowEntry{
			Path:    strings.TrimSpace(cols[0]),
			Line:    lineNo,
			Column:  column,
			Expires: expires,
			Reason:  reason,
		})
	}
	return out, problems
}

// ledgerArtifactExpiryRegex = 到期日的形态（★ YYYY-MM-DD ★）。
var ledgerArtifactExpiryRegex = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// ledgerArtifactReadAllowlist 读登记册（★ 读不到 ⇒ 视作空 ＋ 由门另行裁决 ★）。
func ledgerArtifactReadAllowlist(root string) ([]ledgerArtifactAllowEntry, []string, error) {
	raw, err := os.ReadFile(filepath.Join(root, ledgerArtifactAllowlistRel))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	entries, problems := ledgerArtifactParseAllowlist(string(raw), ledgerArtifactToday())
	return entries, problems, nil
}

// ledgerArtifactToday 返回本轮判定的「今天」（★ 独立成一个函数、★ 便于负控注入 ★）。
//
// ★ ★★ **★ 为什么【不做成【真今天】】（★ 一条重要的设计 ★）★★：
//
//	★ 登记册里的到期日必须能被**测试**判定 ⇒ ★⇒ 门必须能【注入一个今天】★
//	  ★ ⇒ ★★ **⇒ 否则【门自己的过期判定】就【不可测】⇒ ★⇒ 门会【恒绿】★★**
//	    ★ ⇒ ★★ **⇒ 而【恒绿】＝ 没有门 ★★★
var ledgerArtifactTodayOverride = ""

// ledgerArtifactToday 返回判定的今天（★ 可被测试注入 ★）。
func ledgerArtifactToday() string {
	if ledgerArtifactTodayOverride != "" {
		return ledgerArtifactTodayOverride
	}
	return ledgerArtifactTodayDefault()
}

// ledgerArtifactTodayDefault 用系统时间取今天（★ YYYY-MM-DD ★）。
func ledgerArtifactTodayDefault() string {
	// ★ 用 UTC 避免时区把日期推到前一天。
	return time.Now().UTC().Format("2006-01-02")
}

// TestLedgerArtifactScopeIsPinned —— ★ **判据 C1**：★ 台账性产物的判据集合必须被钉住 ★。
//
// ★ ★★ **★ 为什么【钉构成规则】而不是【钉具体份数】（★ 沿 L269 轮那条纪律 ★）★★：
//
//	★ 台账性产物的份数会自然增长（★ 每轮都会新增交接件与审计轮文档 ★）★
//	  ★ ⇒ ★★ **⇒ 写死份数 ⇒ 每新增一份、这条负控就红一次 ⇒ ⇒ 而那条红【与本门要守的东西无关】★★**
//	★ ⇒ ★★ **⇒ 所以本判据钉的是【构成规则】★★**
//	  ★ 规则 ①：★ 台账本体 2 份**必须都在** ★
//	  ★ 规则 ②：★ 交接件目录**必须能被扫到**（★ 至少 1 份 ★）★
//	  ★ 规则 ③：★ **判据必须能认出至少一份【不在交接件目录里】的台账性产物**（★ 这是本轮扩面的实质 ★）★
//	    ★ ⇒ ★★ **⇒ 规则 ③ 是【判据有牙齿】的直接证明：★ 若判据失效、★ 扩面就不成立 ★**
//	  ★ 规则 ④：★ 台账族里**必须含非 ASCII 路径的文件**（★ 那是 `-z` 口径的对照臂 ★）
func TestLedgerArtifactScopeIsPinned(t *testing.T) {
	root := agentsBlockRepoRoot(t)

	rels, err := ledgerArtifactScope(root)
	if err != nil {
		t.Fatalf("★ 枚举台账性产物：%v", err)
	}
	if len(rels) == 0 {
		t.Fatalf("★ 枚举台账性产物得到 **0** 份 ⇒ ★ 量具无牙（★ 空集守卫 ★）")
	}

	seenMain, seenArc, handoff, beyondHandoff, nonASCII := false, false, 0, 0, 0
	for _, r := range rels {
		switch {
		case r == agentsBlockMdFile:
			seenMain = true
		case r == agentsBlockArcFile:
			seenArc = true
		case strings.HasPrefix(r, ledgerArtifactHandoffDir+"/"):
			handoff++
			for _, b := range []byte(r) {
				if b >= 0x80 {
					nonASCII++
					break
				}
			}
		default:
			beyondHandoff++
		}
	}
	if !seenMain {
		t.Fatalf("★ 负控失灵：★ 台账性产物里【没有台账本体 %s】⇒ ★ 它被移出了覆盖面", agentsBlockMdFile)
	}
	if !seenArc {
		t.Fatalf("★ 负控失灵：★ 台账性产物里【没有归档档 %s】⇒ ★ 它被移出了覆盖面", agentsBlockArcFile)
	}
	if handoff == 0 {
		t.Fatalf("★ 负控失灵：★ 台账性产物里【一份交接件都没有】⇒ ★ 交接件目录被移出了覆盖面")
	}
	if beyondHandoff == 0 {
		t.Fatalf("★ 负控失灵：★ 台账性产物里【一份【交接件目录之外】的台账性产物都没有】⇒ ★ " +
			"★ 判据要么失效、★ 要么没生效 ⇒ ★ 本轮的扩面退化成【只守交接件目录】★")
	}
	if nonASCII == 0 {
		t.Fatalf("★ 负控失灵：★ 台账族里【没有含非 ASCII 路径的文件】⇒ ★ " +
			"★ `-z` 口径失去了对照臂（★ 而那是 L269 轮最关键的那条修正 ★）")
	}
	t.Logf("★ 台账性产物 %d 份：★ 本体 2 ＋ 交接件 %d ＋ **判据认出的 %d 份**（★ 含非 ASCII 路径 %d 份 ★）",
		len(rels), handoff, beyondHandoff, nonASCII)
}

// TestLedgerArtifactCriterionHasTeeth —— ★ **判据本体自证**：★ 判据必须能认出台账性产物 ★。
//
// ★ ★★ **★ 为什么【判据本体要自证】（★ 与本车道既有纪律一致 ★）★★：
//
//	★ 「门绿」有两种含义：★ 「判据在正确地工作」或★ 「判据恒真」★★
//	  ★ ⇒ ★★ **⇒ 而【判据恒真】时门会【一直绿】⇒ ★⇒ 读数上完全看不出来 ★**
//	  ★ ⇒ ★★ **⇒ 所以必须用【合成输入】把判据钉住 ★**
//
// ★ ★★ **★ 而【合成输入】要同时覆盖【正反两个方向】★★：
//
//	★ 正：★ 含内容型标记的文档 ⇒ ★ 判据必须判它是台账性产物 ★
//	★ 反：★ 不含任何标记、路径也不含「台账」的文档 ⇒ ★ 判据必须判它【不是】★★
//	  ★ ⇒ ★★ **⇒ 而【正反两腿共用同一个判据】⇒ ★⇒ 不会守一份影子实现 ★★
func TestLedgerArtifactCriterionHasTeeth(t *testing.T) {
	// 正例：内容型标记（★ 台账的承接口 ★）。
	for _, content := range []string{
		"## 本轮读数\n- 慢门 EXIT=0\n",
		"## 下一轮的天然入口\n- ① xxx\n",
		"## 下一轮入口\n- ① xxx\n",
	} {
		if !ledgerArtifactIsLedgerLike("docs/some/file.md", content) {
			t.Errorf("★ 判据失灵：★ 含台账结构标记的文档没有被认成台账性产物（★ 内容 = %q ★）", content)
		}
	}
	// 正例：路径型标记（★ 自报 ★）。
	if !ledgerArtifactIsLedgerLike("docs/audit/xx-台账.md", "没有标记") {
		t.Error("★ 判据失灵：★ 路径含「台账」的文档没有被认成台账性产物")
	}
	// 反例：★ 两条都不满足 ⇒ 必须判「不是」。
	for _, content := range []string{
		"普通文档：讲台账这个东西。",
		"读数留空：\\n\\n",
		"没有任何台账结构的普通文档。",
	} {
		if ledgerArtifactIsLedgerLike("docs/some/file.md", content) {
			t.Errorf("★ 判据过宽：★ 普通文档被认成台账性产物（★ 内容 = %q ★）", content)
		}
	}
	// ★ 反例的边界：★ 「台账」出现在【正文】里、★ 而【路径】不含 ⇒ 不算台账性产物。
	if ledgerArtifactIsLedgerLike("docs/some/file.md", "这个台账有 3 条") {
		t.Error("★ 判据过宽：★ 正文里出现「台账」就被认成台账性产物（★ 那是【叙述】、不是【自报】 ★）")
	}
}

// TestLedgerArtifactCellJudgmentHasTeeth —— ★ **判据本体自证**：★ 散文形态的子类判据必须准 ★。
//
// ★ ★★ **★ 为什么【三类腿都要有】（★ 每条都写明它守的是什么 ★）★★：
//
//	★ 腿 ①：★ 整格恰为占位符 ⇒ ★ 必须被抓 ★
//	★ 腿 ②：★ 单元格里有别的字 ⇒ ★ **不许**被抓（★ 那是正常内容 ★）
//	★ 腿 ③：★ 围栏代码块里的示例 ⇒ ★ **不许**被抓（★ 那是【示例】、不是真占位符 ★）
//	  ★ ⇒ ★★ **⇒ 而腿 ③【必须】有、★ 否则门会对着示例报错 ⇒ ⇒ 常红 ⇒ ⇒ 门就废了 ★★
func TestLedgerArtifactCellJudgmentHasTeeth(t *testing.T) {
	// 腿 ①：整格。
	sites := ledgerArtifactCellPlaceholders("f.md", "| 指标 | 值 |\n|------|----|\n| 读数 | TBD |\n")
	if len(sites) != 1 {
		t.Fatalf("★ 判据失灵：★ 整格 TBD 应恰好报 1 处、★ 实得 %d 处：%v", len(sites), sites)
	}
	if sites[0].Line != 3 || sites[0].Token != "TBD" {
		t.Fatalf("★ 判据失灵：★ 报的应该是第 3 行、token=TBD、★ 实得 %+v", sites[0])
	}

	// 腿 ②：单元格里有别的字 ⇒ 不许报。
	sites = ledgerArtifactCellPlaceholders("f.md", "| 读数 | TBD（待补） |\n| 读数 | 待定 |\n")
	if len(sites) != 0 {
		t.Fatalf("★ 判据过宽：★ 非整格形态被报了 %d 处：%v（★ 「待定」是合法计划性表述、★ 不该收 ★）", len(sites), sites)
	}

	// 腿 ③：围栏代码块里的示例 ⇒ 不许报。
	sites = ledgerArtifactCellPlaceholders("f.md", "```markdown\n| 指标 | 值 |\n| 读数 | TBD |\n```\n")
	if len(sites) != 0 {
		t.Fatalf("★ 判据过宽：★ 围栏代码块里的示例被报了 %d 处：%v（★ 那是示例、不是真占位符 ★）", len(sites), sites)
	}
}

// TestLedgerArtifactNoUnfilledCell —— ★ **判据 C2**：★ 台账性产物里不许有【整格占位符】 ★。
//
// ★ ★★ **★ 为什么【散文形态只判这一类】（★ 本轮的核心裁决 ★）★★：
//
//	★ 散文形态（★ 「读数稍后补」那种 ★）与正常叙述**无法机械区分** ⇒ ★
//	  ⇒ ★★ **⇒ 抓它 = 疯狂误报 ⇒ ★⇒ 门会【常红】⇒ ⇒ 没人看它 ⇒ ⇒ 门就废了 ★★**
//	★ ⇒ ★★ **⇒ 而【表格整格恰为占位符 token】是【真结构】⇒ ★⇒ 零误报 ★**
//	  ★ ⇒ ★★ **⇒ 于是判据收紧到这一类 ★ ⇒ ★
//	  ⇒ ★★ **⇒ 散文形态的缺口从【完全不可判】变成【可判的那一类被收口】★★**
func TestLedgerArtifactNoUnfilledCell(t *testing.T) {
	root := agentsBlockRepoRoot(t)

	rels, err := ledgerArtifactScope(root)
	if err != nil {
		t.Fatalf("★ 枚举台账性产物：%v", err)
	}
	if len(rels) == 0 {
		t.Fatalf("★ 枚举台账性产物得到 **0** 份 ⇒ ★ 量具无牙")
	}

	entries, problems, err := ledgerArtifactReadAllowlist(root)
	if err != nil {
		t.Fatalf("★ 读登记册：%v", err)
	}
	for _, p := range problems {
		t.Errorf("★ 登记册 %s：★ %s", ledgerArtifactAllowlistRel, p)
	}

	// 登记项按（路径, 行号, 列号）索引。
	allow := map[string]map[int]map[int]bool{}
	for _, e := range entries {
		if allow[e.Path] == nil {
			allow[e.Path] = map[int]map[int]bool{}
		}
		if allow[e.Path][e.Line] == nil {
			allow[e.Path][e.Line] = map[int]bool{}
		}
		allow[e.Path][e.Line][e.Column] = true
	}

	// 登记项必须在台账性产物里（★ 防凭空豁免 ★）。
	inScope := map[string]bool{}
	for _, r := range rels {
		inScope[r] = true
	}
	for _, e := range entries {
		if !inScope[e.Path] {
			t.Errorf("★ 登记册登记了 **%s**、★ 但它【不在台账性产物里】★ ⇒ ★ "+
				"★ 请删除该登记（★ 过期登记 ★）★", e.Path)
		}
	}

	// 登记项必须指向【真实存在的格】（★ 反向守卫：★ 防白占豁免名额 ★）。
	// ⇒ ★ 要先算出每一份文档的占位符格、★ 再核对登记项是否落在其中 ★
	occ := ledgerArtifactCellIndex{}
	for _, rel := range rels {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		for _, s := range ledgerArtifactCellPlaceholders(rel, string(raw)) {
			if occ[s.Path] == nil {
				occ[s.Path] = map[int]map[int]bool{}
			}
			if occ[s.Path][s.Line] == nil {
				occ[s.Path][s.Line] = map[int]bool{}
			}
			occ[s.Path][s.Line][s.Column] = true
		}
	}
	for _, e := range entries {
		if !ledgerArtifactRegistrationHitsRealCell(e, occ) {
			t.Errorf("★ 登记册登记了 **%s** 第 %d 行第 %d 列、★ 但那个格【现在不是占位符】★ ⇒ ★ "+
				"★ 那是一条【过期登记】⇒ ★ 请删除该登记（★ 白名单不许白占名额 ★）★",
				e.Path, e.Line, e.Column)
		}
	}

	total := 0
	for _, rel := range rels {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Errorf("★ 读 %s：%v ⇒ ★ 该文件【读不到】⇒ ★ 它【不在门覆盖面里】★", rel, err)
			continue
		}
		for _, s := range ledgerArtifactCellPlaceholders(rel, string(raw)) {
			if allow[s.Path][s.Line][s.Column] {
				continue // ★ 已登记（★ 计划性前向格 ★）★ ⇒ 豁免 ★
			}
			total++
			t.Errorf("★ %s 第 %d 行第 %d 列：★ 表格里有一格**整格**是占位符 **%s** ⇒ ★ "+
				"★ 这是【落笔时留了位置、收尾时忘了替换】⇒ ★ 请把它换成【实测读数】★ "+
				"★ （★ 若确实还没有读数、★ 就写明「未跑」＋「为什么没跑」★）★ "+
				"★ 若它是【计划性前向格】（★ 未来才会发生 ★）、★ 请登记到 %s（★ 带到期日 ★）★",
				s.Path, s.Line, s.Column, s.Token, ledgerArtifactAllowlistRel)
		}
	}
	if total == 0 {
		t.Logf("★ 台账性产物 %d 份 ⇒ **没有残留任何整格占位符** ★", len(rels))
	}
}

// ledgerArtifactCellIndex = 某文档里占位符格的索引（★ 路径 → 行号 → 列号 → 存在 ★）。
type ledgerArtifactCellIndex map[string]map[int]map[int]bool

// ledgerArtifactRegistrationHitsRealCell 判定一条登记是否落在【真实存在的占位符格】上
// （★ 纯函数、★ 主判据与负控共用 ★）。
//
// ★ ★★ **★ 为什么必须抽成纯函数（★ 本轮实测踩到的第二个同族缺陷 ★）★★：
//
//	★ 第一版反向守卫内联在主判据里、**没有负控** ⇒ ★
//	  ★ ⇒ ★★ **⇒ 而【变异它】时、★ 全套测试【照样绿】★★**
//	    ★ ⇒ ★★ **⇒ 这是【负控缺位】、★ 不是【判据本身】的缺陷 ★★★
//	      ★ ⇒ ★★ **⇒ 所以本轮把判定抽成纯函数、★ 再补一条负控把两个方向都钉住 ★**
//	    ★ ⇒ ★★ **⇒ 而【抽出纯函数】这件事【本身**就是修复：★★
//	      ★ ★ 主判据与负控共用它 ⇒ ★⇒ 变异主判据 ⇒ ★⇒ 负控当场红 ★★
func ledgerArtifactRegistrationHitsRealCell(e ledgerArtifactAllowEntry, occ ledgerArtifactCellIndex) bool {
	return occ[e.Path][e.Line][e.Column]
}

// TestLedgerArtifactStaleRegistrationGuardHasTeeth —— ★ **负控**：★ 反向守卫本身必须有牙齿 ★。
//
// ★ ★★ **★ 为什么必须（★ 本轮实测踩到的第二个同族缺陷 ★）★★：
//
//	★ 第一版反向守卫【内联在主判据里】、**没有负控** ⇒ ★
//	  ★ ⇒ ★★ **⇒ 变异它时、★ 全套测试【照样绿】★★**
//	    ★ ⇒ ★★ **⇒ 而【反向守卫】正是防【白占豁免名额】的那道 ★★★
//	      ★ ⇒ ★★ **⇒ 所以本条负控用【合成夹具】把两个方向都钉住 ★**
//	    ★ ⇒ ★★ **⇒ 而【合成夹具】不依赖真数据 ⇒ ★⇒ 门不依赖真数据状态 ★★
func TestLedgerArtifactStaleRegistrationGuardHasTeeth(t *testing.T) {
	// 合成索引：只有 (f.md, 第 1 行, 第 2 列) 这一格是占位符。
	occ := ledgerArtifactCellIndex{
		"f.md": {1: {2: true}},
	}
	// 腿 ①：登记指向真实存在的格 ⇒ 命中。
	good := ledgerArtifactAllowEntry{Path: "f.md", Line: 1, Column: 2}
	if !ledgerArtifactRegistrationHitsRealCell(good, occ) {
		t.Error("★ 反向守卫失灵：★ 登记指向真实存在的占位符格、★ 却被判成【过期登记】")
	}
	// 腿 ②：列号不对 ⇒ 不命中（★ 这就是【过期登记】★）。
	badCol := ledgerArtifactAllowEntry{Path: "f.md", Line: 1, Column: 3}
	if ledgerArtifactRegistrationHitsRealCell(badCol, occ) {
		t.Error("★ 反向守卫失灵：★ 列号不对的登记被判成【命中】⇒ ★ 过期登记漏网")
	}
	// 腿 ③：行号不对 ⇒ 不命中。
	badLine := ledgerArtifactAllowEntry{Path: "f.md", Line: 9, Column: 2}
	if ledgerArtifactRegistrationHitsRealCell(badLine, occ) {
		t.Error("★ 反向守卫失灵：★ 行号不对的登记被判成【命中】⇒ ★ 过期登记漏网")
	}
	// 腿 ④：路径不存在 ⇒ 不命中。
	badPath := ledgerArtifactAllowEntry{Path: "g.md", Line: 1, Column: 2}
	if ledgerArtifactRegistrationHitsRealCell(badPath, occ) {
		t.Error("★ 反向守卫失灵：★ 路径不对的登记被判成【命中】⇒ ★ 凭空豁免漏网")
	}
}

// ledgerArtifactIsExpired 判定一条登记是否已过期（★ 纯函数、★ 主判据与负控共用 ★）。
// ★ ★★ **★ 为什么必须抽成纯函数（★ 本轮实测踩到的一个真缺陷 ★）★★：
//
//	★ 第一版把日期比较**内联**在主判据里、而负控**另写一份**比较 ⇒ ★
//	  ★ ⇒ ★★ **⇒ 而【变异主判据的过期比较】时、★ 负控【照样绿】★★
//	    ★ ⇒ ★★ **⇒ 也就是说：★ 负控【没有在守主判据】★★**
//	      ★ ⇒ ★★ **⇒ 而这正是 L269 轮那条纪律的反面：★ 「负控与主判据【共用同一判定函数】」★★**
//	    ★ ⇒ ★★ **⇒ 所以本轮把判定抽成纯函数、★ 两边都调它 ⇒ ★⇒ 变异【当场红】★★**
//
// ★ ★★ **★ 为什么【比较用字符串】而不是时间类型（★ 一条工程选择 ★）★★：
//
//	★ 到期日形态是 `YYYY-MM-DD`、★ 字典序与时间序**一致**（★ 定长、★ 同格式 ★）
//	  ★ ⇒ ★★ **⇒ 字符串比较足够、★ 且【零解析失败路径】⇒ ★⇒ 少一条能失效的地方 ★**
func ledgerArtifactIsExpired(expires, today string) bool {
	return expires < today
}

// TestLedgerArtifactAllowlistHasNoExpired —— ★ **判据 C3**：★ 登记册不许有【过期登记】 ★。
//
// ★ ★★ **★ 为什么【到期日必须能被门查】（★ 本轮新增的一列 ★）★★：
//
//	★ 登记册里的东西**带着「当时」的理由**（★ L231 轮那条纪律 ★）
//	  ★ ⇒ ★★ **⇒ 而【计划性前向格】的理由会【过期】——★ 到了该发生的那天、★ 它就该被删或被填 ★**
//	  ★ ⇒ ★★ **⇒ 而【没人复核它是否还成立】⇒ ⇒ 那条登记就【永远】占着一个豁免名额 ★**
//	    ★ ⇒ ★★ **⇒ 所以到期日【必填】、★ 且到期后【当场红】⇒ ★⇒ 逼人回来处理 ★★★
//
// ★ ★★ **★ 而【到期日判定必须可注入】（★ 一条设计上的必然 ★）★★：
//
//	★ 若门用【真今天】⇒ ★⇒ 过期那条登记【平时测不到】⇒ ★⇒ 门在自己的核心判定上【恒绿】★★
func TestLedgerArtifactAllowlistHasNoExpired(t *testing.T) {
	root := agentsBlockRepoRoot(t)

	entries, problems, err := ledgerArtifactReadAllowlist(root)
	if err != nil {
		t.Fatalf("★ 读登记册：%v", err)
	}
	for _, p := range problems {
		t.Errorf("★ 登记册 %s：★ %s", ledgerArtifactAllowlistRel, p)
	}

	today := ledgerArtifactToday()
	for _, e := range entries {
		if ledgerArtifactIsExpired(e.Expires, today) {
			t.Errorf("★ 登记册里 **%s** 第 %d 行第 %d 列的登记【已过期】（★ 到期日 %s < 今天 %s ★）⇒ ★ "+
				"★ 计划性前向格到点了、★ 请把它填上实测读数、★ 或删除该登记（★ "+
				"★ 理由会过期 ⇒ 过期的那条必须删 ★）★", e.Path, e.Line, e.Column, e.Expires, today)
		}
	}
	t.Logf("★ 登记册 %d 条、今天 %s、全部未过期 ✔", len(entries), today)
}

// TestLedgerArtifactExpiryJudgementHasTeeth —— ★ **负控**：★ 到期判定本身必须有牙齿 ★。
//
// ★ ★★ **★ 为什么必须（★ 恒绿门的形态 ★）★★：
//
//	★ 一条只会在【过期时红】的判据、★ 若【日期比较写反】⇒ ★⇒ 它会【恒绿】★★
//	  ★ ⇒ ★★ **⇒ 所以要用【合成输入】把两个方向都钉住 ★**
//	★ ⇒ ★★ **⇒ 而且这个负控【不依赖真实登记册的现状】⇒ ★⇒ 门不依赖真数据状态 ★★
func TestLedgerArtifactExpiryJudgementHasTeeth(t *testing.T) {
	// 注入一个「今天」，用它来判定过期。
	ledgerArtifactTodayOverride = "2026-12-01"
	defer func() { ledgerArtifactTodayOverride = "" }()

	const src = "docs/handoff/x.md\t294\t3\t2026-11-30\t★ 计划性前向格 ★\n" +
		"docs/handoff/x.md\t295\t3\t2026-12-31\t★ 计划性前向格 ★\n"
	entries, problems := ledgerArtifactParseAllowlist(src, ledgerArtifactToday())
	if len(problems) != 0 {
		t.Fatalf("★ 合成登记册不该有字段问题、★ 实得：%v", problems)
	}
	if len(entries) != 2 {
		t.Fatalf("★ 合成登记册应解析出 2 条、★ 实得 %d 条", len(entries))
	}
	// 腿 ①：到期日 < 今天 ⇒ 过期。
	if !ledgerArtifactIsExpired(entries[0].Expires, ledgerArtifactToday()) {
		t.Errorf("★ 到期判定失灵：★ 到期日 %s 应被判为过期（★ 今天 %s ★）", entries[0].Expires, ledgerArtifactToday())
	}
	// 腿 ②：到期日 ≥ 今天 ⇒ 未过期。
	if ledgerArtifactIsExpired(entries[1].Expires, ledgerArtifactToday()) {
		t.Errorf("★ 到期判定失灵：★ 到期日 %s 不该被判为过期（★ 今天 %s ★）", entries[1].Expires, ledgerArtifactToday())
	}
	// 腿 ③：★ 缺到期日 ⇒ 拒收（★ 不许「收了再说」★）。
	_, problems = ledgerArtifactParseAllowlist("docs/handoff/x.md\t294\t3\t\t★ 无到期日 ★\n", ledgerArtifactToday())
	if len(problems) != 1 {
		t.Errorf("★ 缺到期日的行应被拒收（★ 1 条问题 ★）、★ 实得 %d 条：%v", len(problems), problems)
	}
	// 腿 ④：★ 缺理由 ⇒ 拒收（★ 沿 L269 轮那条纪律 ★）。
	_, problems = ledgerArtifactParseAllowlist("docs/handoff/x.md\t294\t3\t2026-12-31\t\n", ledgerArtifactToday())
	if len(problems) != 1 {
		t.Errorf("★ 缺理由的行应被拒收（★ 1 条问题 ★）、★ 实得 %d 条：%v", len(problems), problems)
	}
	// 腿 ⑤：★ 缺列号 ⇒ 拒收（★ 本轮新增的一列 ★）。
	_, problems = ledgerArtifactParseAllowlist("docs/handoff/x.md\t294\t\t2026-12-31\t★ 无列号 ★\n", ledgerArtifactToday())
	if len(problems) != 1 {
		t.Errorf("★ 缺列号的行应被拒收（★ 1 条问题 ★）、★ 实得 %d 条：%v", len(problems), problems)
	}
	// 腿 ⑥：★ 列号必须被解析成整数（★ 防止列号解析静默失败 ★）。
	entries, problems = ledgerArtifactParseAllowlist("docs/handoff/x.md\t294\t3\t2026-12-31\t★ 列号 ★\n", ledgerArtifactToday())
	if len(problems) != 0 || len(entries) != 1 {
		t.Fatalf("★ 合法行不该有问题、★ 实得 %d 条问题 / %d 条记录", len(problems), len(entries))
	}
	if entries[0].Column != 3 {
		t.Errorf("★ 列号解析失灵：★ 期望 3、★ 实得 %d", entries[0].Column)
	}
}
