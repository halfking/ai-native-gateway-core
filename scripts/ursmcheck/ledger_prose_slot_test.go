package ursm_test

// ledger_prose_slot_test.go —— ★ 「散文形态」的**第二个**机械可检子类（★ L287 轮 ★）。
//
// ★★★ **★ 这道门补的是哪块缺口（★ 承接 L286 块自己登记的入口 ★）★★★：
//
//	★ L286 轮把「台账性产物」判据做成了机械的（★ 内容型 ∪ 路径型 ★），
//	  ★ 并把【散文形态】收窄到**一个**可机械判别的子类 —— ★ 「表格单元格里整格恰为占位符 token」★
//	  ★ ⇒ ★★ **⇒ 而 L286 块 ⑩② 明确登记了下一轮的入口 ★**
//	    ★ 「★ **散文形态的其余子类**（★ 清单式列表／键值对行（★ `- 读数：待补 ★）★ 仍【不可机械判别】★★」
//	    ★ ⇒ ★★ **⇒ 本轮就是那个裁决 —— ★ 而裁决的方式是【先量后判】、★ 不靠猜 ★**★★
//
// ★★★ **★ 本轮的裁决（★ 三条实测、★ 逐条都有数 ★）★★★：
//
//	★ **① 无括号变体（★ `- 读数：待补` 那种 ★）⇒ 实测 71 处命中、★ 绝大多数是误报 ★**
//	  ★ ⇒ ★★ **⇒ 明确【不收】★★**
//	    ★ 实测的 71 处里、★ 绝大多数是这三类：★
//	      ★ **登记类 needle**（★ `FIXME-14373`／`TODO(wiring-pending)` ★ —— ★ 那是【登记标记】、★ 不是待填槽 ★）★
//	      ★ **代码片段**（★ `t.Helper.TODO()` ★）★
//	      ★ **叙述**（★ 「台账里还有 `TODO` ／ `FIXME` ／ `XXX` ／ `TBD` ／ `待填` ／ `待补`」★）★
//	  ★ ⇒ ★★ **⇒ 而【散文形态】在【无槽位标记】时、★ 真的和正常叙述无法区分 ★★**
//	    ★ ⇒ ★★ **⇒ 沿 L266 轮那条纪律：★ 判据宁可漏、★ 不可误报 ★★**★★
//
//	★ **② 有括号变体（★ 【…】 包裹 ★）⇒ 实测 6 处命中、★ 其中 5 处是合法的、★ 只有 1 处是真洞 ★**
//	  ★ ⇒ ★★ **⇒ 而那 5 处合法形态、★ 各自有**结构上的**区分点（★ 逐条实测 ★）★★**：
//	    ★ **A 「嵌套在叙述里」**（★ 「它是【环境待补】、★ 不是【代码待修】」★）
//	      ★ ⇒ ★★ **⇒ 括号【左边的字】是词 ⇒ ⇒ 它是【句子的一部分】、★ 不是【一个槽位】★★**
//	      ★ ⇒ ★★ **⇒ 而这类形态【恰恰是合规的】——★ 它写明了「缺什么、为什么缺、怎么补上」★★**
//	        ★ （★ 沿 L286 门自己的处置口径：★ 「未跑 ＋ 为什么没跑」★）★★
//	    ★ **B 「被引号包着」**（★ 「⑽ 里那条「【环境待补】」的阻塞」★）
//	      ★ ⇒ ★★ **⇒ 那是【引述】、★ 不是【待填的槽位】★★**
//	    ★ **C 「括号内容本身是句子」**（★ 【本轮由于 Docker 僵死导致该包未能完成因此待补】★）
//	      ★ ⇒ ★★ **⇒ 槽位标签不该长成句子 ⇒ ⇒ 标签长度与标点各有一道上限 ★★**
//	  ★ ⇒ ★★ **⇒ 于是【判据】＝「内容以占位符 token 结尾 ＋ 标签短且无句读 ＋ 【独立成槽】」★★**
//	    ★ ⇒ ★★ **⇒ 而【独立成槽】的机械判据是：★ 括号【左右紧邻的字】都不是【词】、★ 且不在引号内 ★★**
//
//	★ **③ 那 1 处真洞（★ 逐条实测、★ 证据链闭合 ★）★★**：
//	  ★ `docs/operations/2026-11-23-211配置优化执行报告.md` 的 **§3322** ★
//	    ★ ⇒ ★★ **⇒ 形态是 `【读数待填】` 独立成槽（★ 前面是 `**：`、★ 后面是 `★★ ｜` ★）★★**
//	    ★ ⇒ ★★ **⇒ 而它的【填好的孪生行】就在【紧邻的下一行 §3323】★★**
//	      ★ ⇒ ★★ **⇒ 两行的差异只有【读数那一段】、★ 其余逐字相同（★ 本轮实测 ★）★★**
//	    ★ ⇒ ★★ **⇒ 而 `git blame` 实测：★ 两行出自【同一笔提交 `1f3deb0a5`（★ 2026-11-24 ★）】★★**
//	      ★ ⇒ ★★ **⇒ 也就是说：★ 作者在同一笔提交里写下了【模板行】与【回填行】、★ 而模板行从未被删 ★★**
//	        ★ ⇒ ★★ **⇒ ⇒ 它是【残留副本】、★ 不是【待填的槽位】★★**★★
//
// ★ ★★ **★ 本门的判据（★ 逐条、★ 每条都写明它守的是什么 ★）★★：
//
//	★ **C1**：★ 作用域必须被钉住（★ 台账族、★ 复用 L286 的枚举函数 ⇒ ★ 口径**单一来源** ★）★
//	★ **C2**：★ 台账族里不许有【独立槽位占位符】（★ 散文形态的第二个可检子类 ★）★
//	  ★ ⇒ ★ 有 ⇒ ★ 红（★ 并指出路径、行号、列号、token ★）★★
//	★ **C3**：★ 登记册不许有【过期登记】＋ 不许有【指向不存在槽位】的登记（★ 反向守卫 ★）★
//
// ★ ★★ **★ 登记册形态（★ 与 L286 轮那份**同形**、★ 但【判的是散文槽位】★）★★：
//
//	★ `scripts/ursmcheck/ledger_prose_slot_allowlist.tsv`
//	  ★ 路径 ＋ TAB ＋ 行号 ＋ TAB ＋ 列号（★ 【 的字符列号、1-based ★）＋ TAB ＋ 到期日 ＋ TAB ＋ 理由
//
// ★ ★★ **★ 纪律（★ 沿本车道既有 ★）★★：
//
//	★ **① 判定与枚举一律抽成纯函数、★ 主判据与负控共用同一条路 ★**
//	  ★ ⇒ ★★ **⇒ 负控不会守一份影子实现 ★★**
//	★ **② 门不许常红**：★ 合法形态必须【结构上】就被排除（★ 而不是靠白名单兜 ★）★★
//	★ **③ 判据本体必须自证**：★ 喂合成输入（★ 正例必抓、★ 负例必不抓 ★）⇒ ★ 不依赖真数据恰好有违规项 ★★

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode"
)

// ledgerProseSlotAllowlistRel 是「合法槽位」登记册的路径（★ 相对仓根 ★）。
const ledgerProseSlotAllowlistRel = "scripts/ursmcheck/ledger_prose_slot_allowlist.tsv"

// ledgerProseSlotTokens 是【槽位值】可能取的占位符 token（★ 已按长度降序、★ 长的先匹配 ★）。
//
// ★ ★★ **★ 为什么【只收这五个】（★ 逐条都有理由 ★）★★：
//
//	★ **待补** ⇒ ★ 中文占位符、★ 含义单一（★ 「还没补上」★）★★
//	★ **待填** ⇒ ★ 中文占位符、★ 含义单一 ★★
//	★ **待回填** ⇒ ★ 中文占位符、★ 含义单一 ★★
//	★ **TBD** ⇒ ★ 英文占位符、★ 含义单一 ★★
//	★ **TODO** ⇒ ★ 英文占位符、★ 含义单一（★ 在【槽位】里 ⇒ 不是登记类 needle ★）★★
//	★ ⇒ ★★ **⇒ 而【待定】／【待部署】／【待执行】这些【不收】★**
//	  ★ ⇒ ★★ **⇒ 因为它们【既可能是占位符、★ 也可能是合法的计划性表述】★★**
//	    ★ ⇒ ★★ **⇒ 而判据宁可漏、★ 不可误报（★ 沿 L266 轮那条纪律 ★）★★**
var ledgerProseSlotTokens = []string{"TODO", "TBD", "待回填", "待补", "待填"}

// ledgerProseSlotBracketRe 匹配【括号槽位】。
//
// ★ ★★ **★ 为什么【只收 `【】`、★ 不收 `〔〕`】（★ 实测来的 ★）★★：
//
//	★ 仓内 `〔…〕` 的实际用法是【外层批注wrapper】（★ 例：★ `〔★ 部署读数【待回填】 ★★〕` ★）
//	  ★ ⇒ ★★ **⇒ 而 `【…】` 才是【槽位标记】本身 ★★**
//	    ★ ⇒ ★★ **⇒ 收 `〔〕` 会把【wrapper】当成【槽位】★★**
var ledgerProseSlotBracketRe = regexp.MustCompile(`【([^】\n]{1,40})】`)

// ledgerProseSlotLabelMaxRunes 是【槽位标签】的长度上限（★ 标签不许长成句子 ★）。
const ledgerProseSlotLabelMaxRunes = 8

// ledgerProseSlotLabelForbidden 是【槽位标签】里不许出现的字符（★ 句读与括号 ★）。
//
// ★ ★★ **★ 为什么【句读也要禁】（★ 一条实测来的边界 ★）★★：
//
//	★ 括号内容若是「本轮由于 Docker 僵死导致该包未能完成因此待补」这种【整句】★
//	  ★ ⇒ ★★ **⇒ 那是一个【叙述】、★ 不是【槽位】★★**
//	    ★ ⇒ ★★ **⇒ 而整句必含句读 ⇒ ⇒ 禁句读就能把它挡掉（★ 不用靠长度上限硬切 ★）★★**
const ledgerProseSlotLabelForbidden = "，。；、！？：,;!?【】"

// ledgerProseSlotQuoteOpen / Close 是【引号】的两侧（★ 引起来的是【引述】、★ 不是槽位 ★）。
const ledgerProseSlotQuoteOpen = "「『“\"'"
const ledgerProseSlotQuoteClose = "」』”\"'"

// ledgerProseSlotSite 是台账性产物里一处【独立槽位占位符】。
type ledgerProseSlotSite struct {
	Path  string
	Line  int
	Col   int    // ★ 【 的字符列号（1-based、★ 按 rune 数 ★）
	Token string // ★ 命中的占位符 token ★
}

// ledgerProseSlotEntry ＝ L286 轮那份登记册条目的**同一形状**（★ 用类型别名、★ 不另写一份解析 ★）。
//
// ★ ★★ **★ 为什么【直接别名】（★ 而不是另写一份 ★）★★：
//
//	★ 两份登记册的**列语义完全相同**（★ 路径／行号／列号／到期日／理由 ★）
//	  ★ ⇒ ★★ **⇒ 解析逻辑只有一份 ⇒ ⇒ 不会出现【两份口径、★ 两个结果】★★**
type ledgerProseSlotEntry = ledgerArtifactAllowEntry

// ledgerProseSlotTokenLabel 拆出括号内容的【token】与【标签】（★ 纯函数 ★）。
//
// ★ ★★ **★ 为什么【token 与标签要分开】（★ 这是本门的关键一步 ★）★★：
//
//	★ 括号内容 = 【标签】＋【token】★（★ 例：★ 「读数待填」＝「读数」＋「待填」★）★
//	  ★ ⇒ ★★ **⇒ 而【标签】决定了它是【一个槽位的名字】、★ 还是【一整句话】★★**
//	    ★ ⇒ ★★ **⇒ 所以【标签长度】与【标签句读】各有一道判据 ★★**
func ledgerProseSlotTokenLabel(content string) (string, string, bool) {
	for _, tok := range ledgerProseSlotTokens {
		if strings.HasSuffix(content, tok) {
			return tok, content[:len(content)-len(tok)], true
		}
	}
	return "", "", false
}

// ledgerProseSlotLabelOK 判【标签】像不像一个槽位名（★ 纯函数 ★）。
func ledgerProseSlotLabelOK(label string) bool {
	if len([]rune(label)) > ledgerProseSlotLabelMaxRunes {
		return false
	}
	if strings.ContainsAny(label, ledgerProseSlotLabelForbidden) {
		return false
	}
	return true
}

// ledgerProseSlotIsWordRune 判一个字是不是【词】（★ 字母／数字／汉字 ★）。
func ledgerProseSlotIsWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// ledgerProseSlotNeighbors 取括号【左右紧邻的字】（★ 纯函数 ★）。
//
// ★ ★★ **★ 为什么【不剥强调符】（★ 一条踩过的坑 ★）★★：
//
//	★ 若把 `★`／`*`／空格从两侧剥掉、★ 则「它是【环境待补】」的左邻会变成「是」——★ 那倒是对 ★
//	  ★ 但【空格也会被剥掉】⇒ ★ 「foo 【读数待填】」会从【左邻是空格】变成【左邻是 o】★
//	    ★ ⇒ ★★ **⇒ 而【空格】本来就意味着【这里是一个独立的槽位】⇒ ⇒ 不该剥 ★★**
//	      ★ ⇒ ★★ **⇒ 所以：★ 一律取【紧邻的原始字符】、★ 不做任何修饰 ★★**
func ledgerProseSlotNeighbors(line string, start, end int) (rune, rune) {
	left := []rune(line[:start])
	right := []rune(line[end:])
	var l, r rune
	if len(left) > 0 {
		l = left[len(left)-1]
	}
	if len(right) > 0 {
		r = right[0]
	}
	return l, r
}

// ledgerProseSlotPlaceholders 在一份文本里找出【独立槽位占位符】（★ 纯函数 ★）。
//
// ★ ★★ **★ 为什么【跳过围栏代码块】（★ 沿 L286 轮那条教训 ★）★★：
//
//	★ 文档里常见「以示例的形式写出占位符」——★ 那是【示例】、★ 不是【真占位符】★
//	  ★ ⇒ ★★ **⇒ 不跳过 ⇒ 门会对着示例报错 ⇒ ⇒ 常红 ⇒ ⇒ 门就废了 ★★**
func ledgerProseSlotPlaceholders(rel, src string) []ledgerProseSlotSite {
	var out []ledgerProseSlotSite
	inFence := false
	for i, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		for _, m := range ledgerProseSlotBracketRe.FindAllStringSubmatchIndex(line, -1) {
			start, end := m[0], m[1]
			content := line[m[2]:m[3]]
			tok, label, ok := ledgerProseSlotTokenLabel(content)
			if !ok {
				continue
			}
			if !ledgerProseSlotLabelOK(label) {
				continue
			}
			l, r := ledgerProseSlotNeighbors(line, start, end)
			// ★ 引起来的是【引述】、★ 不是待填的槽位 ★
			if strings.ContainsRune(ledgerProseSlotQuoteOpen, l) || strings.ContainsRune(ledgerProseSlotQuoteClose, r) {
				continue
			}
			// ★ 左右紧邻是【词】⇒ ⇒ 这是【句子的一部分】、★ 不是【一个独立的槽位】★
			if ledgerProseSlotIsWordRune(l) || ledgerProseSlotIsWordRune(r) {
				continue
			}
			out = append(out, ledgerProseSlotSite{
				Path:  rel,
				Line:  i + 1,
				Col:   len([]rune(line[:start])) + 1,
				Token: tok,
			})
		}
	}
	return out
}

// ledgerProseSlotReadAllowlist 读登记册（★ 读不到 ⇒ 视作空 ＋ 由门另行裁决 ★）。
func ledgerProseSlotReadAllowlist(root string) ([]ledgerProseSlotEntry, []string, error) {
	raw, err := os.ReadFile(filepath.Join(root, ledgerProseSlotAllowlistRel))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	// ★ 解析逻辑直接复用 L286 轮那份（★ 口径单一来源 ★）。
	entries, problems := ledgerArtifactParseAllowlist(string(raw), ledgerArtifactToday())
	return entries, problems, nil
}

// ledgerProseSlotRegistrationHitsSite 判一条登记是否落在【真实存在】的槽位上（★ 纯函数 ★）。
//
// ★ ★★ **★ 为什么【反向守卫必须与主判据共用同一个扫描函数】（★ 本车道那条纪律 ★）★★：
//
//	★ 若反向守卫自己写一份扫描、★ 则它守的是【影子实现】★
//	  ★ ⇒ ★★ **⇒ 变异主判据时、★ 反向守卫照样绿 ⇒ ⇒ 负控缺位 ★★**
//	    ★ ⇒ ★★ **⇒ 所以这里直接调 `ledgerProseSlotPlaceholders`（★ 同一个函数 ★）★★**
func ledgerProseSlotRegistrationHitsSite(e ledgerProseSlotEntry, sites []ledgerProseSlotSite) bool {
	for _, s := range sites {
		if s.Path == e.Path && s.Line == e.Line && s.Col == e.Column {
			return true
		}
	}
	return false
}

// TestLedgerProseSlotScopeIsPinned —— ★ **判据 C1**：★ 作用域必须被钉住 ★。
//
// ★ ★★ **★ 为什么【直接复用 L286 的枚举函数】而不是另写一份 ★★★★：
//
//	★ 两轮的门若各写一份作用域枚举、★ 则【覆盖面会各自漂移】★
//	  ★ ⇒ ★★ **⇒ 而【口径单一来源】⇒ ⇒ 两轮的门必然判同一批文件 ★★**
func TestLedgerProseSlotScopeIsPinned(t *testing.T) {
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
	if !seenMain || !seenArc {
		t.Fatalf("★ 负控失灵：★ 台账本体两份必须都在（★ 主档 %s ／ 归档档 %s ★）", agentsBlockMdFile, agentsBlockArcFile)
	}
	if handoff == 0 {
		t.Fatalf("★ 负控失灵：★ 台账族里一份交接件都没有 ⇒ ★ 交接件目录被移出了覆盖面")
	}
	if beyondHandoff == 0 {
		t.Fatalf("★ 负控失灵：★ 台账族里一份【交接件目录之外】的文件都没有 ⇒ ★ 判据要么失效、★ 要么没生效")
	}
	if nonASCII == 0 {
		t.Fatalf("★ 负控失灵：★ 台账族里没有含非 ASCII 路径的文件 ⇒ ★ `-z` 口径失去了对照臂")
	}
	t.Logf("★ 散文槽位门的台账族 %d 份（★ 本体 2 ＋ 交接件 %d ＋ 判据认出的 %d 份、★ 含非 ASCII 路径 %d 份 ★）",
		len(rels), handoff, beyondHandoff, nonASCII)
}

// TestLedgerProseSlotJudgmentHasTeeth —— ★ **判据本体自证**：★ 正例必抓、★ 负例必不抓 ★。
//
// ★ ★★ **★ 为什么【判据本体必须自证】（★ L286 轮那条纪律 ★）★★：
//
//	★ 若门只在【真数据恰好有违规项】时才红、★ 那它【没有违规项时恒绿】★
//	  ★ ⇒ ★★ **⇒ 而【恒绿】＝ 没有门 ★★**
//	    ★ ⇒ ★★ **⇒ 所以本门喂合成输入：★ 正例必须被抓、★ 负例必须不被抓 ★★**
func TestLedgerProseSlotJudgmentHasTeeth(t *testing.T) {
	cases := []struct {
		name string
		line string
		want bool
	}{
		// ★ —— 正例：必须被抓 —— ★
		{"独立槽位（前后都是分隔符）", "★ **读数：【读数待填】** ★", true},
		{"独立槽位（行首）", "【待回填】", true},
		{"独立槽位（键值对、括号形态）", "读数：【TBD】", true},
		// ★ —— 负例：必须不被抓 —— ★
		{"嵌在叙述里（左边是词）", "它是【环境待补】、★ 不是【代码待修】", false},
		{"嵌在叙述里（右边是词）", "本轮的缺口是【读数待填】这件事", false},
		{"被引号包着（引述）", "⑽ 里那条「【环境待补】」的阻塞", false},
		{"括号内容是整句", "【本轮由于 Docker 僵死导致该包未能完成因此待补】", false},
		{"括号内容不是占位符", "【唯一候选树 `a4c4e5f7e`】", false},
		{"嵌套括号（外层内容被截断）", "【部署读数【待回填】】", false},
		{"无括号的键值对（本轮明确不收的边界）", "读数：待补", false},
		{"登记类 needle", "登记块用 `FIXME-14373` 这种形态", false},
	}
	for _, c := range cases {
		got := ledgerProseSlotPlaceholders("synthetic.md", c.line)
		if c.want && len(got) == 0 {
			t.Errorf("★ 正例失灵：★ %q ⇒ ★ 判据【没抓到】★ ⇒ ⇒ 判据恒绿", c.name)
		}
		if !c.want && len(got) != 0 {
			t.Errorf("★ 负例失灵：★ %q ⇒ ★ 判据抓到了 %d 处（★ %+v ★）⇒ ⇒ 判据太松", c.name, len(got), got)
		}
	}
	// ★ 围栏代码块里的示例必须不被抓（★ 常红的经典来源 ★）。
	fenced := "```markdown\n★ 读数：【读数待填】 ★\n```\n"
	if got := ledgerProseSlotPlaceholders("synthetic.md", fenced); len(got) != 0 {
		t.Errorf("★ 负例失灵：★ 围栏代码块里的示例被抓了 %d 处 ⇒ ⇒ 门会对着示例报错 ⇒ ⇒ 常红", len(got))
	}
}

// TestLedgerProseSlotNoUnfilledSlot —— ★ **判据 C2**：★ 台账族里不许有【独立槽位占位符】 ★。
func TestLedgerProseSlotNoUnfilledSlot(t *testing.T) {
	root := agentsBlockRepoRoot(t)

	rels, err := ledgerArtifactScope(root)
	if err != nil {
		t.Fatalf("★ 枚举台账性产物：%v", err)
	}
	entries, problems, err := ledgerProseSlotReadAllowlist(root)
	if err != nil {
		t.Fatalf("★ 读登记册 %s：%v", ledgerProseSlotAllowlistRel, err)
	}
	for _, p := range problems {
		t.Errorf("★ 登记册 %s %s", ledgerProseSlotAllowlistRel, p)
	}

	registered := map[string]bool{}
	for _, e := range entries {
		registered[fmt.Sprintf("%s|%d|%d", e.Path, e.Line, e.Column)] = true
	}

	// ★ 逐份扫描 ⇒ ★ 并把每份的命中按【路径＋行号＋列号】登记进索引 ★
	type siteIndex map[string][]ledgerProseSlotSite
	idx := siteIndex{}
	total := 0
	for _, rel := range rels {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			// ★ 读不到 ⇒ ★ 不纳入（★ 与 L286 轮同一口径 ★）
			continue
		}
		sites := ledgerProseSlotPlaceholders(rel, string(raw))
		if len(sites) == 0 {
			continue
		}
		idx[rel] = sites
		total += len(sites)
		for _, s := range sites {
			key := fmt.Sprintf("%s|%d|%d", s.Path, s.Line, s.Col)
			if !registered[key] {
				t.Errorf("★ 台账性产物 %s 第 %d 行第 %d 列有【独立槽位占位符 %q】⇒ ★ "+
					"★ 若它确实是【计划性前向槽】、★ 请登记进 %s（★ 带到期日与理由 ★）★",
					s.Path, s.Line, s.Col, s.Token, ledgerProseSlotAllowlistRel)
			}
		}
	}
	// ★ 反向守卫：★ 登记项必须落在【真实存在】的槽位上（★ 不许凭空豁免 ★）
	for _, e := range entries {
		sites := idx[e.Path]
		if !ledgerProseSlotRegistrationHitsSite(e, sites) {
			t.Errorf("★ 登记册里 %s 第 %d 行第 %d 列这一条 ⇒ ★ 指向的槽位【已不存在】★ ⇒ ★ "+
				"★ 不许白占一个豁免名额（★ 请删掉这一条 ★）", e.Path, e.Line, e.Column)
		}
	}
	t.Logf("★ 台账族 %d 份、★ 独立槽位占位符 %d 处、★ 登记 %d 条", len(rels), total, len(entries))
}

// TestLedgerProseSlotAllowlistHasNoExpired —— ★ **判据 C3**：★ 登记册不许有【过期登记】 ★。
//
// ★ ★★ **★ 为什么【到期日必填】（★ 沿 L286 轮那条纪律 ★）★★：
//
//	★ 登记册里的东西**带着「当时」的理由**⇒ ★ 理由会过期 ⇒ ★ 到了日子它就该被填或被删 ★
func TestLedgerProseSlotAllowlistHasNoExpired(t *testing.T) {
	root := agentsBlockRepoRoot(t)

	entries, problems, err := ledgerProseSlotReadAllowlist(root)
	if err != nil {
		t.Fatalf("★ 读登记册：%v", err)
	}
	for _, p := range problems {
		t.Errorf("★ 登记册 %s %s", ledgerProseSlotAllowlistRel, p)
	}
	today := ledgerArtifactToday()
	for _, e := range entries {
		if ledgerArtifactIsExpired(e.Expires, today) {
			t.Errorf("★ 登记册 %s：%s 第 %d 行第 %d 列的登记【已于 %s 到期】⇒ ★ "+
				"★ 请把它填上、★ 或删掉这一条（★ 理由会过期 ★）",
				ledgerProseSlotAllowlistRel, e.Path, e.Line, e.Column, e.Expires)
		}
	}
	t.Logf("★ 登记册 %d 条、★ 今天 %s、★ 过期 0 条", len(entries), today)
}

// TestLedgerProseSlotAllowlistHasTeeth —— ★ 登记册的**形态**必须被校验（★ 负控 ★）。
func TestLedgerProseSlotAllowlistHasTeeth(t *testing.T) {
	bad := []string{
		"docs/x.md\t12\t3\t2026-12-07",        // ★ 缺理由 ★
		"docs/x.md\t12\t3\t\t★ 理由 ★",          // ★ 缺到期日 ★
		"docs/x.md\t12\t\t2026-12-07\t★ 理由 ★", // ★ 缺列号 ★
		"docs/x.md\tx\t3\t2026-12-07\t★ 理由 ★", // ★ 行号不是整数 ★
		"docs/x.md\t12\t3\t2026-12-07",        // ★ 缺理由 ★
	}
	for _, line := range bad {
		entries, problems := ledgerArtifactParseAllowlist(line+"\n", "2026-12-02")
		if len(problems) == 0 {
			t.Errorf("★ 负控失灵：★ 登记册这一行 %q 被收下了（★ %d 条 ★）⇒ ★ 形态校验没牙", line, len(entries))
		}
	}
	// ★ 正例：★ 一行齐全的登记必须被收下（★ 否则门会【什么都拦不住】★）
	good := "docs/x.md\t12\t3\t2026-12-07\t★ 理由 ★"
	entries, problems := ledgerArtifactParseAllowlist(good+"\n", "2026-12-02")
	if len(problems) != 0 {
		t.Fatalf("★ 正例失灵：★ 齐全的一行被拒了：%v", problems)
	}
	if len(entries) != 1 {
		t.Fatalf("★ 正例失灵：★ 齐全的一行解析出 %d 条（★ 应 1 条 ★）", len(entries))
	}
	if entries[0].Path != "docs/x.md" || entries[0].Line != 12 || entries[0].Column != 3 ||
		entries[0].Expires != "2026-12-07" {
		t.Errorf("★ 正例失灵：★ 解析结果不对：%+v", entries[0])
	}
}

// TestLedgerProseSlotRegistryExists —— ★ 登记册【必须存在】（★ 防漂移 ★）。
//
// ★ ★★ **★ 为什么【空登记册也要有文件】（★ 一条容易漏的 ★）★★：
//
//	★ 登记册是【豁免机制】⇒ ★ 它被删掉、★ 门就再也不能豁免任何东西了 ★
//	  ★ ⇒ ★★ **⇒ 而那会【静默变严】⇒ ⇒ 而【静默变严】同样是漂移 ★★**
//	    ★ ⇒ ★★ **⇒ 所以：★ 文件不在 ⇒ ★ 红（★ 而不是「当空册子处理」 ★）★★**
func TestLedgerProseSlotRegistryExists(t *testing.T) {
	root := agentsBlockRepoRoot(t)
	path := filepath.Join(root, ledgerProseSlotAllowlistRel)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("★ 登记册 %s 不存在 ⇒ ★ 豁免机制没了 ⇒ ★ 门会【静默变严】⇒ ★ 请把它补回来", ledgerProseSlotAllowlistRel)
	}
}

// TestLedgerProseSlotSitesAreSorted —— ★ 命中集合必须可复算（★ 同一份输入给出同一个顺序 ★）。
func TestLedgerProseSlotSitesAreSorted(t *testing.T) {
	root := agentsBlockRepoRoot(t)
	rels, err := ledgerArtifactScope(root)
	if err != nil {
		t.Fatalf("★ 枚举台账性产物：%v", err)
	}
	var all []ledgerProseSlotSite
	for _, rel := range rels {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		all = append(all, ledgerProseSlotPlaceholders(rel, string(raw))...)
	}
	sorted := append([]ledgerProseSlotSite(nil), all...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Path != sorted[j].Path {
			return sorted[i].Path < sorted[j].Path
		}
		if sorted[i].Line != sorted[j].Line {
			return sorted[i].Line < sorted[j].Line
		}
		return sorted[i].Col < sorted[j].Col
	})
	for i := range all {
		if all[i] != sorted[i] {
			t.Fatalf("★ 命中集合的顺序不可复算（★ 第 %d 处：%+v vs %+v ★）", i, all[i], sorted[i])
		}
	}
	t.Logf("★ 命中 %d 处、★ 顺序可复算", len(all))
}
