package ursm_test

// ledger_placeholder_test.go —— ★ 「台账不许残留未替换的读数占位符」门（★ L266 轮 ★）。
//
// ★★★ **★ 这道门补的是哪块缺口（★ 一条真缺口、★ 本轮当场撞到 ★）★★★：
//
//	★ 现有台账门族（★ `TestAgentsMd*` ／ `TestArchive*` ★）审的是台账的**结构**：
//	  ★ 体积棘轮、★ 段头唯一、★ 归档指针一致性、★ 归档清单逐字基线、★ R7（连尾巴一起搬）★
//	★ ⇒ ⇒ ★★ **⇒ 而没有一条审台账的【内容里有没有没替换完的读数位置】★★**
//
//	★ ⇒ ⇒ ★★ **⇒ 这不是假想：★ 上一轮（L262）落笔时在 L261 块里发现了一处真实残留 ★★：
//	  ★ `86fc7b8d6`（★ L261 台账收口笔 ★）的主档第 34 行留着 `@@SLOW_READING@@`
//	  ★ ⇒ ★★ **⇒ 那笔**已经推到远端**的台账、★ 它的慢门读数位置是空的 ★★
//	  ★ ⇒ ★★ **⇒ 而台账门族当时全绿（★ EXIT=0 ★）⇒ ⇒ ★★ **⇒ 这就是这条缺口的实证** ★★
//
// ★★★ **★ 本门怎么判（★ C1 ★）★★：
//
//	★ **C1**：★ 台账文档（★ `AGENTS.md` ＋ `AGENTS-archive-20261031.md` ★）里
//	  ★ **不许出现「成对分隔符包裹的记号」**（★ 形态 `@@NAME@@` ★）
//	  ★ ⇒ ★ 有 ⇒ ★ 红（★ 并指出文件、行号、记号 ★）★★
//
// ★ ★★ **★ 为什么只抓这一族形态（★ 收敛点是实测来的、★ 不是拍脑袋 ★）★★：
//
//	★ 台账里还有 `TODO` ／ `FIXME` ／ `XXX` ／ `待填` ／ `待补` ／ `EXIT=?` 这些形态
//	★ ⇒ ★ 实测命中**几百处**（★ 归档档里 `EXIT=?` 就有 286 处 ★）
//	★ ⇒ ★★ **⇒ 而它们全是【散文叙述】**（★ 描述别人代码里的 TODO、★ 登记待办、★ 说明某处读数未知 ★）
//	★ ⇒ ★★ **⇒ 抓它们就是疯狂误报 ⇒ ⇒ ★★ **⇒ 所以判据只抓【结构化记号】、★ 散文形态一律不碰 ★**
//	★ ⇒ ⇒ ★★ **⇒ 而代价是【覆盖面很窄】⇒ ⇒ ★★ **⇒ 如实登记为已知边界（★ 台账 L266 块 ⑧ 节 ★）★★**
//
// ★ ★★ **★ 这道门成立的前提（★ 必读、★ 否则它只是个摆设 ★）★★：
//
//	★ 门只覆盖**一种**形态 ⇒ ★⇒ **它只有在「写台账的人把所有待替换位置都写成这一种形态」时才有效**
//	★ ⇒ ⇒ ★★ **⇒ 所以配套纪律是：★ 台账里待替换的读数位置【统一用 `@@X@@` 形态】★★
//	★ ⇒ ⇒ ★★ **⇒ 这就把【散文形态的缺口】（★ 「读数稍后补」那种 ★）收敛到【可检形态】★★
//	★ ⇒ ⇒ ★★ **⇒ 换句话说：★ 「约定」负责把缺口变成一个形状、★ 「门」负责不让那个形状留在仓里 ★★**
//	★ ⇒ ⇒ ★★ **⇒ 而这两件事的分工本身就是本轮的产物、★ 也是本轮最该被记住的一句 ★★
//
// ★ ★★ **★ 为什么这条缺口值得单独一道门（★ 而不是一次性修掉 ★）★★：
//
//	★ L261 轮那处残留是**一次性**的 ⇒ ★ 修掉就完了
//	★ ⇒ ★★ **⇒ 而下一轮落笔时、★ 只要还用「先留占位符、收尾再替换」的写法、★ 就会再犯 ★**
//	★ ⇒ ⇒ ★★ **⇒ 所以它必须【变成一条门】⇒ ★ 以后落笔时忘了替换 ⇒ ★ **当场红** ★★
//	★ ⇒ ⇒ ★★ **⇒ 这正是 L259 轮那条纪律的又一次落地：★ 「人眼读一遍」会被漏、★ 门不会 ★★

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// ledgerPlaceholderRe 匹配「成对分隔符包裹的记号」形态的未替换占位符。
//
// ★ ★★ **★ 形态为什么这么写（★ 三条边界、★ 逐条都有对照腿 ★）★★：
//
//	★ ① 要 **成对**（★ `@@` … `@@` ★）⇒ ★ 否则 `@`（★ 单个 ★）、`@@@`（★ 三个 ★）都会误命中
//	★ ② 中间要 **至少一个标识符字符**（★ 字母／数字／下划线 ★）⇒ ★ 否则裸 `@@` 会误命中
//	★ ③ 记号里**不许有空格** ⇒ ★ `@@ 这里待填 @@` 这种散文形态不归本门管（★ 见上面的已知边界 ★）
//	★ ④ 记号里**可以带连字符**（★ `@@SOME-NAME@@` ★）⇒ ★ 因为那也是常见的模板位写法、★ 而误报风险极低 ★
var ledgerPlaceholderRe = regexp.MustCompile(`@@[A-Za-z0-9_][A-Za-z0-9_-]*@@`)

// ledgerPlaceholderReFullwidth 匹配「全角括号包裹的纯大写标识符」形态。
//
// ★ L266 轮补牙：本轮（L266）之前、★ 门自己用的实际占位符形态是
// `〔SLOW_READING_PLACEHOLDER〕`（全角括号＋纯大写标识符），而不是本门
// 原来唯一认的 `@@X@@` ⇒ 门对自己车道真实写法**安静地漏**——那处占位符
// 就留在台账里、门全绿。本形态按「判据宁可漏、不可误报」口径收紧到
// 纯标识符（大写字母/数字/下划线/连字符，≥3 字符）：带空格的散文形态
// （如「〔Owner 待决，输出已恢复诚实〕」）不命中——实测仓内该散文形态
// 仅 docs/handoff/ 一处、不匹配；纯标识符形态全仓仅台账 1 处（即那处
// 真占位符）。两形态都交给 ledgerPlaceholderFind 统一收集，负控共用。
var ledgerPlaceholderReFullwidth = regexp.MustCompile(`〔[A-Z][A-Z0-9_-]{2,}〕`)

// ledgerPlaceholderSite 是命中的一处未替换占位符。
type ledgerPlaceholderSite struct {
	Line   int
	Marker string
}

// ledgerPlaceholderFind 在一份文本里找出所有未替换占位符（★ 纯函数、★ 门与负控共用 ★）。
//
// ★ ★★ **★ 为什么抽成纯函数（★ 与本车道既有纪律一致 ★）★★：
//
//	★ 负控若自己另写一份解析 ⇒ ★ 那它守的是**影子实现** ⇒ ★ 负控恒绿而门恒红
//	★ ⇒ ⇒ ★★ **⇒ 负控必须与主判据【共用同一个判定函数】★★
func ledgerPlaceholderFind(src string) []ledgerPlaceholderSite {
	var out []ledgerPlaceholderSite
	for i, line := range strings.Split(src, "\n") {
		for _, m := range ledgerPlaceholderRe.FindAllString(line, -1) {
			out = append(out, ledgerPlaceholderSite{Line: i + 1, Marker: m})
		}
		// L266 补牙：全角括号形态与 @@X@@ 同权收集（同一处占位符不会两种
		// 形态同时出现，故无需去重）。
		for _, m := range ledgerPlaceholderReFullwidth.FindAllString(line, -1) {
			out = append(out, ledgerPlaceholderSite{Line: i + 1, Marker: m})
		}
	}
	return out
}

// ledgerScopedFiles 返回本门管辖的台账文档（★ 相对仓根 ★）。
//
// ★ ★★ **★ 作用域为什么这么窄（★ 实测来的 ★）★★：
//
//	★ 仓内**所有** `.md` 当前对 `@@X@@` 零命中（★ 实测 ★）⇒ ★ 理论上可以放宽到全部 `.md`
//	★ ⇒ ★★ **⇒ 而本轮【有意】只守台账本体**（★ 主档 ＋ 归档档 ★）★★
//	★ ⇒ ⇒ ★★ **⇒ 理由：★ 交接件／说明文档里【可能合法地】出现 `@@X@@` 形态的示例**（★ 讲模板时就会写 ★）
//	★ ⇒ ⇒ ★★ **⇒ 而台账里它【只可能是】漏替换的读数位置 ⇒ ★★ **⇒ 判据宁可漏、★ 不可误报 ★★
//	★ ⇒ ⇒ ★★ **⇒ 扩到交接件属【下一轮可裁决项】★**（★ 台账 L266 块 ⑧ 节 ② ★）
func ledgerScopedFiles() []string {
	return []string{agentsBlockMdFile, agentsBlockArcFile}
}

// TestLedgerNoUnfilledPlaceholder —— ★ **台账不许残留未替换的读数占位符** ★。
func TestLedgerNoUnfilledPlaceholder(t *testing.T) {
	root := agentsBlockRepoRoot(t)
	total := 0
	for _, rel := range ledgerScopedFiles() {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("★ 读 %s：%v", rel, err)
		}
		sites := ledgerPlaceholderFind(string(raw))
		for _, s := range sites {
			total++
			t.Errorf("★ %s 第 %d 行：★ 残留未替换的读数占位符 **%s** ⇒ ★ "+
				"★ 这是【落笔时留了位置、收尾时忘了替换】⇒ ★ 请把它换成【实测读数】★ "+
				"（★ 若确实还没有读数、★ 就写明「未跑」＋「为什么没跑」★）★ "+
				"★ 门不认散文形态（★ 如「读数稍后补」★）⇒ ★ 那就把它写成这个形态、★ 让门抓住 ★★",
				rel, s.Line, s.Marker)
		}
	}
	if total == 0 {
		t.Logf("★ 台账文档 %d 份 ⇒ **没有残留任何未替换的读数占位符** ★", len(ledgerScopedFiles()))
	}
}

// TestLedgerPlaceholderGateBites —— ★ **负控 N1**：★ 造一处占位符 ⇒ ★ 必须报出来 ★。
//
// ★ ★★ **★ 为什么必须（★ 恒绿门的形态 ★）★★：
//
//	★ 一条只会「不报」的判据、★ 若正则写错 ⇒ ★ 它会**恒绿** ★
//	★ ⇒ ⇒ ★★ **⇒ 所以要用【故障注入】证明它**真的咬得住** ★⇒ ★ 与本仓既有负控同款 ★★
func TestLedgerPlaceholderGateBites(t *testing.T) {
	sites := ledgerPlaceholderFind("读数：@@SLOW_READING@@\n")
	if len(sites) != 1 {
		t.Fatalf("★ 负控失灵：★ 注入一处占位符、★ 期望报 **1** 处、★ 实得 %d 处", len(sites))
	}
	if sites[0].Marker != "@@SLOW_READING@@" {
		t.Fatalf("★ 负控失灵：★ 记号读错：★ 期望 **@@SLOW_READING@@**、★ 实得 **%s**", sites[0].Marker)
	}
	if sites[0].Line != 1 {
		t.Fatalf("★ 负控失灵：★ 行号读错：★ 期望 **1**、★ 实得 **%d**", sites[0].Line)
	}
}

// TestLedgerPlaceholderGateIgnoresFilled —— ★ **负控 N2**：★ 把位置填上真读数 ⇒ ★ 必须不报 ★。
//
// ★ ★★ **★ 这条证明它不是「见 `@@` 就红」 ★★：
//
//	★ 若判据退化成「文本里出现 `@@` 就报」⇒ ★ 那它在**任何**台账上都会红
//	★ ⇒ ⇒ ★★ **⇒ 而台账里大量使用 `★`／`⇒` 之类记号、★ 将来也完全可能合法地出现别的 `@@` 用法 ★**
//	★ ⇒ ⇒ ★★ **⇒ 所以必须证明：★ 只有【成对记号形态】才会被抓 ★★
func TestLedgerPlaceholderGateIgnoresFilled(t *testing.T) {
	cases := []string{
		"读数：EXIT=1 / 629.575s / 失败项 11 条",
		"读数：EXIT=0",
		"读数：未跑（本轮无部署）",
	}
	for _, c := range cases {
		if sites := ledgerPlaceholderFind(c); len(sites) != 0 {
			t.Fatalf("★ 负控失灵：★ 文本 %q 里被报了 %d 处、★ 期望 0 处", c, len(sites))
		}
	}
}

// TestLedgerPlaceholderScopeExcludesNonLedger —— ★ **负控 N3**：★ 作用域之外的文件里有同形态记号 ⇒ ★ 门不许红 ★。
//
// ★ ★★ **★ 这条用【仓内真实存在的对象】当对照（★ 阳性对照取必定存在的对象 ★）★★：
//
//	★ `scripts/checks/deploy-ledger-coverage-gate.test.sh` 是仓内**真实**的模板脚本
//	★ ⇒ ★ 它里面有 **14 处** `@@EXISTS@@`／`@@FAIL_ALL@@` 之类记号（★ 那是**等待被替换的模板位**、★ 是合法用途 ★）
//	★ ⇒ ⇒ ★★ **⇒ 两个方向的断言一起做 ★★：
//	★   ① 纯函数扫它 ⇒ ★ **必须报得出**（★ 证明纯函数确实认得这种记号、★ 不是「压根看不见」 ★）
//	★   ② 门的作用域 ⇒ ★ **必须不含它**（★ 证明门不会因为模板脚本里的模板位而红 ★）
func TestLedgerPlaceholderScopeExcludesNonLedger(t *testing.T) {
	root := agentsBlockRepoRoot(t)
	const tmplRel = "scripts/checks/deploy-ledger-coverage-gate.test.sh"
	raw, err := os.ReadFile(filepath.Join(root, tmplRel))
	if err != nil {
		t.Fatalf("★ 读对照素材 %s：%v", tmplRel, err)
	}
	sites := ledgerPlaceholderFind(string(raw))
	if len(sites) == 0 {
		t.Fatalf("★ 对照素材失真：★ %s 里一个 `@@X@@` 形态都没有 ⇒ ★ 说明仓内形态已变、★ 本对照不再成立", tmplRel)
	}
	t.Logf("★ 对照素材 %s：★ 纯函数报出 **%d** 处 `@@X@@` 形态记号（★ 证明纯函数有牙 ★）", tmplRel, len(sites))

	inScope := false
	for _, rel := range ledgerScopedFiles() {
		if rel == tmplRel {
			inScope = true
		}
	}
	if inScope {
		t.Fatalf("★ 负控失灵：★ 门的作用域里竟含 %s ⇒ ★ 模板脚本里的模板位会让门误红", tmplRel)
	}
}

// TestLedgerPlaceholderShapeBoundary —— ★ **负控 N4**：★ 形态的近邻写法 ⇒ ★ 必须一律不报 ★。
//
// ★ ★★ **★ 这条证明判据抓的是【成对记号】而不是【@ 字符】 ★★：
//
//	★ `@@@`（★ 三个 ★）、`@A@`（★ 单对 ★）、裸 `@@`（★ 两个 ★）、`a@@b`（★ 无配对 ★）
//	★ ⇒ ⇒ ★★ **⇒ 这些都不该被抓 ★★
//	★ ⇒ ⇒ ★★ **⇒ 而「该抓的」由负控 N1 覆盖 ⇒ ★★ **⇒ 两条合起来才证明【有牙】且【不过宽】★★**
func TestLedgerPlaceholderShapeBoundary(t *testing.T) {
	cases := []string{
		"@@@@",
		"@@@",
		"@A@",
		"@@",
		"a@@b",
		"@@ 带空格的散文 @@",
	}
	for _, c := range cases {
		if sites := ledgerPlaceholderFind(c); len(sites) != 0 {
			t.Fatalf("★ 负控失灵：★ 文本 %q 里被报了 %d 处、★ 期望 0 处", c, len(sites))
		}
	}
}

// TestLedgerPlaceholderAcceptsHyphen —— ★ **负控 N5**：★ 记号带连字符 ⇒ ★ **必须报** ★。
//
// ★ ★★ **★ 为什么单列一条（★ 免得它被当成「近邻写法」而漏掉 ★）★★：
//
//	★ `@@SOME-NAME@@` 是很常见的模板位写法 ⇒ ★ 若判据只认字母数字下划线 ⇒ ★ 它会**静默漏掉**
//	★ ⇒ ⇒ ★★ **⇒ 漏掉比误报更隐蔽（★ 误报会被看见、★ 漏掉看不见 ★）★★
//	★ ⇒ ⇒ ★★ **⇒ 所以这条腿是【正向】的：★ 证明连字符形态**抓得住** ★★
func TestLedgerPlaceholderAcceptsHyphen(t *testing.T) {
	sites := ledgerPlaceholderFind("读数：@@SOME-NAME@@\n")
	if len(sites) != 1 {
		t.Fatalf("★ 负控失灵：★ 期望报 **1** 处、★ 实得 %d 处", len(sites))
	}
	if sites[0].Marker != "@@SOME-NAME@@" {
		t.Fatalf("★ 负控失灵：★ 记号读错：★ 期望 **@@SOME-NAME@@**、★ 实得 **%s**", sites[0].Marker)
	}
}

// TestLedgerPlaceholderAcceptsFullwidth —— ★ **负控 N5'**（★ L266 补牙 ★）：★
// 全角括号包裹的纯大写标识符 ⇒ ★ **必须报** ★。
//
// ★ ★★ **★ 这条负控的来历（★ 就是本轮（L266）之前、★ 门自己漏掉的那个形态 ★）★★：
//
//	★ L266 落台账时实际用的占位符是 `〔SLOW_READING_PLACEHOLDER〕` ⇒ ★ 而门只认 `@@X@@` ⇒
//	★ **⇒ 那处真占位符留在台账里、门全绿**（★ 「约定」要求用 @@X@@、★ 落笔时自己没用 ★★）
//	★ ⇒ ⇒ ★★ **⇒ 本负控钉住：★ 全角形态与 @@ 形态**同权** ★★
//	★ ⇒ ★ 而【散文形态】（★ 带空格/标点，如 handoff 里的「〔Owner 待决，输出已恢复诚实〕」★）
//	★ **必须不报**（★ 对照臂、★ 判据宁可漏不可误报 ★★）
func TestLedgerPlaceholderAcceptsFullwidth(t *testing.T) {
	// 正向臂：纯大写标识符 ⇒ 必须报，且记号读对。
	sites := ledgerPlaceholderFind("慢门读数：〔SLOW_READING_PLACEHOLDER〕待回填\n")
	if len(sites) != 1 {
		t.Fatalf("★ 负控失灵：★ 期望报 **1** 处、★ 实得 %d 处", len(sites))
	}
	if sites[0].Marker != "〔SLOW_READING_PLACEHOLDER〕" {
		t.Fatalf("★ 负控失灵：★ 记号读错：★ 实得 **%s**", sites[0].Marker)
	}

	// 对照臂 1：带空格的散文形态（仓内 handoff 真实先例）⇒ 必须不报。
	for _, prose := range []string{
		"唯一红=829〔Owner 待决，输出已恢复诚实〕",
		"〔小写形态〕",
		"〔ab〕", // 不足 3 字符
		"〔TOO SHORT〕",
	} {
		if sites := ledgerPlaceholderFind(prose); len(sites) != 0 {
			t.Fatalf("★ 负控失灵：★ 散文形态 %q 被误报了 %d 处、★ 期望 0 处", prose, len(sites))
		}
	}
}

// TestLedgerPlaceholderSeesBothLedgerFiles —— ★ **负控 N6**：★ **门看的【两份】台账文档、★ 两份都要能看见 ★。
//
// ★ ★★ **★ 为什么必须分成两条腿（★ 本轮落笔时才发现的那条缺口 ★）★★：
//
//	★ 门扫的是**两份**文档（★ 主档 ＋ 归档档 ★）⇒ ★ **⇒ 而「没报错」有两种原因：★ 它没毛病、★ 或者它【根本没在看】★★**
//	★ ⇒ ⇒ ★★ **⇒ 只对其中一份做对照、★ 等于没证明另一份在被看 ★★**
//	★ ⇒ ⇒ ★★ **⇒ 而「没在看」比「有毛病」更隐蔽：★ 有毛病会红、★ 没在看是安静地绿 ★★**
//
// ★ ★★ **★ 断言为什么写成「注入后 ＝ 注入前 ＋ 1」（★ 而不是「恰好 1」★）★★：
//
//	★ 真实文件里**本来可能**就有占位符（★ 那样门本来就该红 ★）⇒ ★ 若断言「恰好 1 处」⇒ ★ **负控会被真实状态误伤 ★**
//	★ ⇒ ⇒ ★★ **⇒ 所以改成相对断言 ⇒ ★ 判据对既有内容【免疫】★★**（★ 与 `agents_md_archive_residual_test.go` 同款 ★）
func TestLedgerPlaceholderSeesBothLedgerFiles(t *testing.T) {
	root := agentsBlockRepoRoot(t)

	for _, rel := range ledgerScopedFiles() {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("★ 读 %s：%v", rel, err)
		}
		before := len(ledgerPlaceholderFind(string(raw)))

		injected := string(raw) + "\n> ★★ " + ledgerInjectedMarker + " ★★\n"
		after := len(ledgerPlaceholderFind(injected))
		if after != before+1 {
			t.Fatalf("★ 负控失灵（★ %s ★）：★ 注入一处后、★ 期望命中数 **%d → %d**、★ 实得 %d"+
				"★ ⇒ ★ 这说明门【没在看】这份文档、★ 或者纯函数对它失灵 ★",
				rel, before, before+1, after)
		}
		t.Logf("★ %s：★ 注入前 %d 处 → 注入后 %d 处（★ +1 ★）⇒ ★ 这份文档**确实在被看** ★",
			rel, before, after)
	}
}

// ledgerInjectedMarker 是负控 N6 往真实台账文档里注入的记号（★ 形态合法、★ 必被报出 ★）。
const ledgerInjectedMarker = "@@INJECTED_BY_NEGATIVE_CONTROL@@"

// TestLedgerPlaceholderScopeIsPinned —— ★ **负控 N8**：★ **作用域本身不许被悄悄改掉** ★。
//
// ★ ★★ **★ 为什么 N6 还不够（★ 本轮落笔时自己撞到的第二个盲区 ★）★★：
//
//	★ N6 遍历的是 `ledgerScopedFiles()` ⇒ ★ **⇒ 而这正是门自己用的那个函数 ★**
//	★ ⇒ ⇒ ★★ **⇒ 也就是说：★ 若有人把归档档改名（★ 或干脆从作用域里删掉 ★）、★ N6 会照样绿 ★★**
//	★ ⇒ ⇒ ★★ **⇒ 而那份文档从此【不再被任何一条负控覆盖】⇒ ★ ★ **⇒ 门会【静默地不再看它】★★**
//	★ ⇒ ⇒ ★★ **⇒ 这就是「量具自己也有盲区」的第二个实例、★ 而且比第一个更隐蔽 ★★**
//
// ★ ★★ **★ 本门怎么钉（★ 做法 ★）★★：
//
//	★ **把期望的作用域按【字面量】写出来】** ⇒ ★⇒ ★ 与函数返回值逐项对拍
//	★ ⇒ ⇒ ★★ **⇒ 作用域一旦被改（★ 改名、★ 增删、★ 换顺序 ★）⇒ ★ 这条负控当场红 ★★**
//	★ ⇒ ⇒ ★★ **⇒ 而「字面量」是关键：★ 若这里也去读同一个常量、★ 那就等于没钉 ★★
func TestLedgerPlaceholderScopeIsPinned(t *testing.T) {
	want := []string{"AGENTS.md", "AGENTS-archive-20261031.md"}
	got := ledgerScopedFiles()
	if len(got) != len(want) {
		t.Fatalf("★ 负控失灵：★ 作用域份数变了：★ 期望 **%d** 份（★ %v ★）、★ 实得 **%d** 份（★ %v ★）",
			len(want), want, len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("★ 负控失灵：★ 作用域第 %d 项变了：★ 期望 **%s**、★ 实得 **%s**"+
				"★ ⇒ ★ 作用域被改动会让门【静默地不再看某份台账文档】、★ 而负控本该当场抓住 ★",
				i+1, want[i], got[i])
		}
	}
	t.Logf("★ 作用域 %d 份已按字面量钉住：★ %v", len(got), got)
}

// TestLedgerPlaceholderHistoricalFixture —— ★ **负控 N7**：★ **真实历史阳性对照** ★。
//
// ★ ★★ **★ 为什么用夹具而不是现读 git 历史（★ 重要取舍 ★）★★：
//
//	★ 最直接的写法是测试里跑 `git show 86fc7b8d6:AGENTS.md` ⇒ ★ 但那让测试**依赖 git 历史可得**
//	★ ⇒ ★★ **⇒ 而历史可能被 gc、★ CI 检出的树也可能没有完整历史 ⇒ ⇒ ★★ **⇒ 那样这条负控会【偶发跳过】= 假绿 ★★
//	★ ⇒ ⇒ ★★ **⇒ 所以改成：★ 把那一行【逐字固化成夹具】、★ 并在夹具头写明出处 ★★
//	★ ⇒ ⇒ ★★ **⇒ 夹具是仓内文件 ⇒ ★ 它【必然存在】⇒ ★ **⇒ 这才是「阳性对照取必定存在的对象」★★**
func TestLedgerPlaceholderHistoricalFixture(t *testing.T) {
	root := agentsBlockRepoRoot(t)
	const fixRel = "scripts/ursmcheck/testdata/ledger_placeholder_historical.txt"
	raw, err := os.ReadFile(filepath.Join(root, fixRel))
	if err != nil {
		t.Fatalf("★ 读历史夹具 %s：%v（★ 夹具必须随本门一起提交、★ 不许缺 ★）", fixRel, err)
	}
	sites := ledgerPlaceholderFind(string(raw))
	if len(sites) != 1 {
		t.Fatalf("★ 历史对照失真：★ 期望夹具里恰好 **1** 处占位符、★ 实得 %d 处", len(sites))
	}
	if sites[0].Marker != "@@SLOW_READING@@" {
		t.Fatalf("★ 历史对照失真：★ 期望记号 **@@SLOW_READING@@**、★ 实得 **%s**", sites[0].Marker)
	}
	t.Logf("★ 历史夹具 %s：★ 报出 **%d** 处（★ 行 %d、★ 记号 %s ★）⇒ ★ 证明【真实历史形态】抓得住 ★",
		fixRel, len(sites), sites[0].Line, sites[0].Marker)
}
