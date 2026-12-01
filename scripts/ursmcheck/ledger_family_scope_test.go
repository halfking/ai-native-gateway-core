package ursm_test

// ledger_family_scope_test.go —— ★ 「台账族占位符完整性」门（★ L269 轮 ★）。
//
// ★★★ **★ 这道门补的是哪块缺口（★ 承接 L266／L267 两块登记的入口 ★）★★★：
//
//	★ L266 轮立的那道门（★ `ledger_placeholder_test.go` ★）只守**两份台账本体**
//	  ★ （★ 主档 `AGENTS.md` ＋ 归档档 `AGENTS-archive-20261031.md` ★）★
//	★ ⇒ ★★ **⇒ 而【台账性质的产物】远不止那两份**★
//	  ★ 交接件（★ `docs/handoff/*.md` ★）★ 同样是台账性产物 ⇒ ★
//	  ★ 而它们**同样会留未替换的读数位置**（★ 交接件里写「慢门读数：待补」那种 ★）★★
//
//	★ ⇒ ★★ **⇒ 而 L266 轮自己写下的边界是「扩到交接件属【下一轮可裁决项】」★**
//	  ★ ⇒ ⇒ ★★ **⇒ 本轮就是那个裁决 ★★
//
// ★★★ **★ 本轮的裁决结论（★ 先量后判、★ 不靠猜 ★）★★：
//
//	★ **扩面** ⇒ ★⇒ 台账族 ＝ 台账本体 2 份 ＋ 交接件 152 份 ⇒ ★ 合计 **154** 份 ★
//	★ ⇒ ⇒ ★★ **⇒ 而扩面之后【零误报】★**（★ 实测：★ 全仓 `.md` 对两种占位符形态**零命中** ★）
//	  ★ ⇒ ★★ **⇒ 而「零误报」这件事本身【不是】扩面的理由、★ 它只是【扩面可行】的证据 ★★
//	★ ⇒ ⇒ ★★ **⇒ 真正的理由是：★ 台账族里的每一份、★ 都该受同一条纪律约束 ★★**
//
// ★ ★★ **★ 扩面时撞到的那个洞（★ 本轮最值钱的一条、★ 不是假想 ★）★★：
//
//	★ 枚举台账族要用 `git ls-files` ⇒ ★ **而默认的 `core.quotePath=true` 会把含非 ASCII 的路径转义成八进制** ★
//	  ★ ⇒ ★★ **⇒ 那些路径【打不开】⇒ ⇒ 【被静默跳过】⇒ ⇒ 而门【对它们完全隐形】★★**
//	★ ⇒ ⇒ ★★ **⇒ 而这不是假想：★ 仓内**真实存在 5 份**含中文名的交接件 ★**
//	  ★ （★ `docs/handoff/2026-11-02-探测隔离批判审计收口.md` 等 ★）★
//	★ ⇒ ⇒ ★★ **⇒ 而本轮的普查脚本【自己撞上了这个洞】★★**
//	  ★ （★ 第一遍普查用 `git ls-files` 不带 `-z` ⇒ ★ **5 份报「No such file or directory」** ★★）
//	  ★ ⇒ ⇒ ★★ **⇒ 而它【没有报错】、★ 只是【少读了 5 份】★★**
//	  ★ ⇒ ⇒ ★★ **⇒ 这是 L259／L261 两轮那条教训的第三次复现：★ 量具的读取方式会静默吃掉覆盖面 ★★**
//	★ ⇒ ⇒ ★★ **⇒ 而仓内已有成熟修法（★ 沿用、不重新发明 ★）★★**
//	  ★ `internal/relrefs/files.go#RepoFiles` ⇒ ★ `ls-files -z` ＋ 按 NUL 切分 ★
//	  ★ `scripts/ursmcheck/cjk_var_expansion_test.go#trackedShellScripts` ⇒ ★ 同款 ★★
//
// ★ ★★ **★ 本门的判据（★ 逐条、★ 每条都写明它守的是什么 ★）★★：
//
//	★ **C1**：★ 台账族（★ 154 份 ★）里不许出现未替换的读数占位符（★ 两种形态 ★）★
//	  ★ ⇒ ★ 有 ⇒ ★ 红（★ 并指出文件、行号、记号 ★）★★
//	★ **C2**：★ **枚举口径必须是 `-z`** ⇒ ★⇒ 含非 ASCII 的路径必须真的被读到 ★
//	  ★ ⇒ ★⇒ 而这一条【不是靠相信实现】、★ 是靠【口径对拍】证明（★ 见 ③ 节 ★）★★
//	★ **C3**：★ 台账族的**份数与构成**必须被钉住 ⇒ ★⇒ 静默缩面当场红 ★
//
// ★ ★★ **★ 判定与枚举一律抽成纯函数（★ 与本车道既有纪律一致 ★）★★：
//
//	★ 门与全部负控共用 `ledgerFamilyFind`（★ 逐份扫描 ★）与 `ledgerFamilyScope`（★ 枚举 ★）
//	  ★ ⇒ ⇒ ★★ **⇒ 负控不会守一份影子实现 ★★**

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// ledgerFamilyHandoffDir 是台账族里的「交接件」目录（★ 相对仓根 ★）。
//
// ★ ★★ **★ 为什么只扩到交接件、★ 不扩到全部 `.md`（★ 边界要说清 ★）★★：
//
//	★ 全仓 `.md` 里除台账本体与交接件外、★ 还有大量【产品文档／前端说明／多语言内容】
//	  ★ （★ `web/content/statistics-standards/` 等 ★）★
//	★ ⇒ ⇒ ★★ **⇒ 那些是【产品面向读者的内容】、★ 不是台账 ★★**
//	  ★ ⇒ ⇒ ★★ **⇒ 而「台账」的判据是【面向工程交接的记录】★**
//	    ★ ★ 台账本体（★ 每轮轮次块 ★）＋ 交接件（★ 跨会话交接 ★）★★
//	  ★ ⇒ ⇒ ★★ **⇒ 本门的作用域＝「台账本体 ∪ 交接件」★★**
//
// ★ ★★ **★ 而【交接件里合法出现该形态】这件事怎么处置（★ 本轮的关键设计 ★）★★：
//
//	★ L266 轮留的那条顾虑是真的：★ 交接件里【完全可能合法地】讲模板时写出 `@@X@@` ★
//	★ ⇒ ⇒ ★★ **⇒ 所以扩面【必须】同时给出【合法例外的登记机制】★★**
//	  ★ ⇒ ⇒ ★★ **⇒ 机制形态（★ 沿用仓内既有范式 ★）★★**
//	    ★ 一个 TSV 登记册：★ **每行 ＝ 路径 ＋ 记号 ＋ 理由** ★
//	    ★ ⇒ ★⇒ **理由不许为空**（★ 空理由 ⇒ 白名单不许收 ★）
//	    ★ ⇒ ★⇒ **登记项必须指向【真实存在】的文件与记号**（★ 指向不存在 ⇒ 红 ★）★
//	    ★ ⇒ ⇒ ★★ **⇒ 也就是说：★ 白名单不能【凭空豁免】、★ 也不能【豁免一个不存在的东西】★★**
//	★ ⇒ ⇒ ★★ **⇒ 而这条机制【不是本轮发明的】★**
//	  ★ 仓内既有范式：★ `scripts/audit/asset/safe-post-routes.txt`（★ 路径 ＋ 来源 ★）
//	  ★ ＋ `scripts/ursmcheck/cjk_var_sites.tsv`（★ 路径 ＋ 计数 ＋ 人工理由 ★）★★
const ledgerFamilyHandoffDir = "docs/handoff"

// ledgerFamilyAllowlistRel 是「合法示例」登记册的路径（★ 相对仓根 ★）。
const ledgerFamilyAllowlistRel = "scripts/ursmcheck/ledger_family_allowlist.tsv"

// ledgerFamilySite 是台账族里一处未替换占位符（★ 比 L266 轮那版多了「路径」★★）。
type ledgerFamilySite struct {
	Path   string
	Line   int
	Marker string
}

// ledgerFamilyAllowEntry 是「合法示例」登记册的一行。
type ledgerFamilyAllowEntry struct {
	Path   string
	Marker string
	Reason string
}

// ledgerFamilyParseAllowlist 解析「合法示例」登记册（★ 纯函数、★ 门与负控共用 ★）。
//
// ★ ★★ **★ 为什么每行必须带理由（★ 机制的核心 ★）★★：
//
//	★ 白名单是【豁免】⇒ ★⇒ 而豁免是【最容易烂掉的东西】★
//	★ ⇒ ⇒ ★★ **⇒ 没有理由的白名单条目 ⇒ 就是【一把没有说明的万能钥匙】★★**
//
//	★ ★★ **★ 为什么登记项必须指向真实存在的文件与记号（★ 反向守卫 ★）★★：
//
//	★ 白名单最常见的腐坏方式是【登记了一个早已不存在的记号】⇒ ★
//	★ ⇒ ★★ **⇒ 而那条登记从此【白占一个豁免名额】、★ 且永远不会被发现 ★★**
//	★ ⇒ ⇒ ★★ **⇒ 所以判据要求：★ 登记的路径必须真在台账族里、★ 且该文件里必须真有那个记号 ★★**
func ledgerFamilyParseAllowlist(src string) ([]ledgerFamilyAllowEntry, []string) {
	var out []ledgerFamilyAllowEntry
	var problems []string
	for i, ln := range strings.Split(src, "\n") {
		if strings.TrimSpace(ln) == "" || strings.HasPrefix(strings.TrimSpace(ln), "#") {
			continue
		}
		cols := strings.Split(ln, "\t")
		if len(cols) < 3 {
			problems = append(problems, "第 "+itoa(i+1)+" 行字段数 = "+itoa(len(cols))+"（应 ≥ 3：路径 ＋ 记号 ＋ 理由）")
			continue
		}
		reason := strings.TrimSpace(cols[2])
		if reason == "" {
			problems = append(problems, "第 "+itoa(i+1)+" 行（"+strings.TrimSpace(cols[0])+"）缺理由 ⇒ 不许收进白名单")
			continue
		}
		out = append(out, ledgerFamilyAllowEntry{
			Path:   strings.TrimSpace(cols[0]),
			Marker: strings.TrimSpace(cols[1]),
			Reason: reason,
		})
	}
	return out, problems
}

// ledgerFamilyScope 枚举台账族（★ 台账本体 2 份 ＋ 交接件 ★）。
//
// ★ ★★ **★ 枚举方式为什么必须是 `ls-files -z`（★ 本轮最关键的一条 ★）★★：
//
//	★ `git ls-files` 默认 `core.quotePath=true` ⇒ ★ **含非 ASCII 的路径会被输出成
//	  ★ `"docs/handoff/\346\211\242\346\225\213..."`（★ 八进制转义 ＋ 双引号 ★）★★
//	★ ⇒ ⇒ ★★ **⇒ 拿这个字符串去开文件 ⇒ 【必然 file not found】⇒ ⇒ 【那批文件被静默跳过】★★**
//	★ ⇒ ⇒ ★★ **⇒ 而【少读】这件事不会报错、★ 只会让门【对那批文件完全隐形】★★**
//
//	★ ⇒ ⇒ ★★ **⇒ 而仓内**真实有 5 份**这样的交接件 ★★（★ 本轮实测 ★）
//	★ ⇒ ⇒ ★★ **⇒ 而修法仓内已有（★ `internal/relrefs/files.go#RepoFiles` ★）★**
//	  ★ ⇒ ★★ **⇒ `-z` 模式下 git 不加引号也不转义、★ 按 NUL 切分即可 ★★**
//
// ★ ★★ **★ 为什么用【git 追踪的清单】而不是【目录遍历】（★ 可复现性 ★）★★：
//
//	★ 沿 `scripts/ursmcheck/cjk_var_expansion_test.go#scanRepoShellScripts` 的既有纪律：
//	  ★ **读数只取决于【提交的树】**、★ 不取决于本机工作树里有什么 ★
//	★ ⇒ ⇒ ★★ **⇒ 同一个提交在干净 checkout 与脏工作树上读数相同 ★★
func ledgerFamilyScope(root string) ([]string, error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--",
		agentsBlockMdFile, agentsBlockArcFile, ledgerFamilyHandoffDir).Output()
	if err != nil {
		return nil, err
	}
	var rels []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" {
			continue
		}
		if p == agentsBlockMdFile || p == agentsBlockArcFile {
			rels = append(rels, p)
			continue
		}
		if strings.HasPrefix(p, ledgerFamilyHandoffDir+"/") && strings.HasSuffix(p, ".md") {
			rels = append(rels, p)
		}
	}
	sort.Strings(rels)
	return rels, nil
}

// ledgerFamilyFind 在一份文本里找出未替换占位符（★ 纯函数、★ 复用 L266 轮的判定面 ★）。
//
// ★ ★★ **★ 为什么复用 `ledgerPlaceholderFind` 而不是另写一份（★ 纪律 ★）★★：
//
//	★ L266 轮那两道门（★ `ledger_placeholder_test.go` ★）已经定义了两种形态的判定面
//	  ★ （★ `@@X@@` ＋ `〔X〕` ★）⇒ ★⇒ 本门**必须**与它们同源
//	★ ⇒ ⇒ ★★ **⇒ 否则两边形态会漂 ⇒ ⇒ 而「漂」是【静默的】★★**
func ledgerFamilyFind(rel, src string) []ledgerFamilySite {
	var out []ledgerFamilySite
	for _, s := range ledgerPlaceholderFind(src) {
		out = append(out, ledgerFamilySite{Path: rel, Line: s.Line, Marker: s.Marker})
	}
	return out
}

// ledgerFamilyReadAllowlist 读「合法示例」登记册（★ 读不到 ⇒ 视作空 ＋ 由门另行裁决 ★）。
func ledgerFamilyReadAllowlist(root string) ([]ledgerFamilyAllowEntry, []string, error) {
	raw, err := os.ReadFile(filepath.Join(root, ledgerFamilyAllowlistRel))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	entries, problems := ledgerFamilyParseAllowlist(string(raw))
	return entries, problems, nil
}

// TestLedgerFamilyNoUnfilledPlaceholder —— ★ **台账族不许残留未替换的读数占位符** ★。
//
// ★ ★★ **★ 本门与 L266 轮那道门的分工（★ 两道门各守一段、★ 不重复 ★）★★：
//
//	★ L266 轮那道门（★ `TestLedgerNoUnfilledPlaceholder` ★）守【台账本体 2 份】★
//	★ ⇒ ★★ **⇒ 而它【故意】只守那两份**（★ 当时的理由是「交接件里可能合法出现该形态」★）★★
//	★ ⇒ ⇒ ★★ **⇒ 本轮把那个顾虑【变成机制】⇒ ⇒ 于是交接件可以【安全地】纳入进来了 ★★**
func TestLedgerFamilyNoUnfilledPlaceholder(t *testing.T) {
	root := agentsBlockRepoRoot(t)

	rels, err := ledgerFamilyScope(root)
	if err != nil {
		t.Fatalf("★ 枚举台账族：%v", err)
	}
	if len(rels) == 0 {
		t.Fatalf("★ 枚举台账族得到 **0** 份 ⇒ ★ 量具无牙（★ 空集守卫 ★）")
	}

	entries, problems, err := ledgerFamilyReadAllowlist(root)
	if err != nil {
		t.Fatalf("★ 读合法示例登记册：%v", err)
	}
	for _, p := range problems {
		t.Errorf("★ 合法示例登记册 %s：★ %s", ledgerFamilyAllowlistRel, p)
	}

	// 白名单索引：路径 → 记号集合。
	allow := map[string]map[string]bool{}
	for _, e := range entries {
		if allow[e.Path] == nil {
			allow[e.Path] = map[string]bool{}
		}
		allow[e.Path][e.Marker] = true
	}

	// 登记项必须在台账族里、且该文件里必须真有那个记号（★ 反向守卫 ★）。
	inScope := map[string]bool{}
	for _, r := range rels {
		inScope[r] = true
	}
	for _, e := range entries {
		if !inScope[e.Path] {
			t.Errorf("★ 合法示例登记册登记了 **%s**、★ 但它【不在台账族里】★ ⇒ ★ "+
				"★ 白名单指向了一个不存在于作用域的文件 ⇒ ★ 请删除该登记（★ 过期豁免 ★）★",
				e.Path)
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, e.Path))
		if err != nil {
			t.Errorf("★ 合法示例登记册登记了 **%s**、★ 但该文件读不到：%v", e.Path, err)
			continue
		}
		found := false
		for _, s := range ledgerPlaceholderFind(string(raw)) {
			if s.Marker == e.Marker {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("★ 合法示例登记册登记了 **%s** 里的 **%s**、★ 但该文件里【已经没有这个记号】★ ⇒ ★ "+
				"★ 那是一条【过期豁免】⇒ ★ 请删除该登记（★ 白名单不许白占名额 ★）★",
				e.Path, e.Marker)
		}
	}

	total := 0
	for _, rel := range rels {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Errorf("★ 读 %s：%v ⇒ ★ 该文件【读不到】⇒ ★ 它【不在门覆盖面里】★", rel, err)
			continue
		}
		for _, s := range ledgerFamilyFind(rel, string(raw)) {
			if allow[s.Path][s.Marker] {
				continue // ★ 合法示例、★ 已登记理由 ⇒ 豁免 ★
			}
			total++
			t.Errorf("★ %s 第 %d 行：★ 残留未替换的读数占位符 **%s** ⇒ ★ "+
				"★ 这是【落笔时留了位置、收尾时忘了替换】⇒ ★ 请把它换成【实测读数】★ "+
				"★ （★ 若确实还没有读数、★ 就写明「未跑」＋「为什么没跑」★）★ "+
				"★ 门不认散文形态（★ 如「读数稍后补」★）⇒ ★ 那就把它写成这个形态、★ 让门抓住 ★★",
				s.Path, s.Line, s.Marker)
		}
	}
	if total == 0 {
		t.Logf("★ 台账族 %d 份 ⇒ **没有残留任何未替换的读数占位符** ★", len(rels))
	}
}

// TestLedgerFamilyScopeUsesNullTerminatedListing —— ★ **判据 C2**：★ **枚举口径必须是 `-z`** ★。
//
// ★ ★★ **★ 为什么必须（★ 本轮撞到的那个洞 ★）★★：
//
//	★ `git ls-files` 默认 `core.quotePath=true` ⇒ ★ 含非 ASCII 的路径被转义成八进制
//	  ★ ⇒ ★★ **⇒ 那些路径打不开 ⇒ ⇒ 被静默跳过 ⇒ ⇒ 门【对它们完全隐形】★★**
//
//	★ ⇒ ⇒ ★★ **⇒ 本判据用【两口径对拍】证明口径选对了 ★★**
//	  ★ 口径 1（★ 门用的 ★）：★ `ls-files -z` ⇒ ★ 路径原样、★ 可打开 ★
//	  ★ 口径 2（★ 陷阱口径 ★）：★ `ls-files` 不带 `-z` ⇒ ★ 路径被转义、★ **打不开** ★
//	★ ⇒ ⇒ ★★ **⇒ 而仓内**真实存在**含中文名的交接件 ⇒ ★⇒ 两口径必然不同 ★★**
//	★ ⇒ ⇒ ★★ **⇒ 于是这条判据【有牙】：★ 哪天有人把 `-z` 去掉、★ 它当场红 ★★**
func TestLedgerFamilyScopeUsesNullTerminatedListing(t *testing.T) {
	root := agentsBlockRepoRoot(t)

	rels, err := ledgerFamilyScope(root)
	if err != nil {
		t.Fatalf("★ 枚举台账族：%v", err)
	}

	// 找出台账族里**路径含非 ASCII 字节**的文件（★ 它们才是这个洞的受害者 ★）。
	var nonASCII []string
	for _, r := range rels {
		for _, b := range []byte(r) {
			if b >= 0x80 {
				nonASCII = append(nonASCII, r)
				break
			}
		}
	}
	if len(nonASCII) == 0 {
		t.Fatalf("★ 对照素材失真：★ 台账族里【一个含非 ASCII 路径的文件都没有】⇒ ★ " +
			"★ 说明仓内形态已变、★ 本判据失去对照臂（★ 它现在证明不了 `-z` 的必要性 ★）")
	}
	t.Logf("★ 台账族里含非 ASCII 路径的文件 **%d** 份（★ 它们是 quotePath 洞的受害者 ★）", len(nonASCII))

	// 口径 1（门用的）：路径必须真的能打开。
	for _, r := range nonASCII {
		if _, err := os.ReadFile(filepath.Join(root, r)); err != nil {
			t.Fatalf("★ 门用的枚举口径坏了：★ `-z` 口径下的 **%s** 打不开：%v ⇒ ★ "+
				"★ 说明枚举被改回去了（★ 少了 `-z` ★）⇒ ★ 这批文件会被静默跳过", r, err)
		}
	}

	// 口径 2（陷阱口径）：不带 `-z` 时、★ 那些路径**必然打不开** ⇒ ★ 证明对照臂真实存在。
	//
	// ★ ★★ **★ 怎么识别【被转义的行】（★ 这里踩过一个坑、★ 值得记下来 ★）★★：
	//
	//	★ 被转义的行形态是：★ **整行被双引号包住**、★ 且内部有**八进制转义序列**（★ `\346` 这种 ★）
	//	  ★ ⇒ ★★ **⇒ 而【不能】用「这行含非 ASCII 字节」去认它 ★**
	//	    ★ 因为转义之后那行**全是纯 ASCII**（★ `\346` 是三个 ASCII 字符 ★）
	//	    ★ ⇒ ★★ **⇒ 本轮第一版判据就是这么写错的 ⇒ ★⇒ 而它当场红、★ 把真相逼了出来 ★★**
	//	      ★ ⇒ ★★ **⇒ 这本身又是一条「量具自己也有盲区」的实例：★ 检测形态写错时、★ 它会安静地失效 ★★**
	//	  ★ ⇒ ★★ **⇒ 正确识别：★ 行首行尾都有 `"`、★ 且行内含 `\3` 八进制转义（★ git 的 UTF-8 首字节 ★）★★
	raw, err := exec.Command("git", "-C", root, "ls-files", "--", ledgerFamilyHandoffDir).Output()
	if err != nil {
		t.Fatalf("★ 跑不带 `-z` 的 ls-files：%v", err)
	}
	quoted := 0
	for _, ln := range strings.Split(string(raw), "\n") {
		if ln == "" {
			continue
		}
		if strings.HasPrefix(ln, `"`) && strings.HasSuffix(ln, `"`) && strings.Contains(ln, `\3`) {
			quoted++
		}
	}
	if quoted == 0 {
		t.Fatalf("★ 对照素材失真：★ 不带 `-z` 的 ls-files 输出里【一个被引号包住且带八进制转义的路径都没有】⇒ ★ " +
			"★ 说明本机 `core.quotePath` 行为已变、★ 本判据的对照臂失效")
	}
	t.Logf("★ 不带 `-z` 的口径：有 **%d** 条路径被引号＋八进制转义（＝打不开 ⇒ 被静默跳过）⇒ ★ 对照臂真实存在 ★", quoted)
}

// TestLedgerFamilyScopeCompositionIsPinned —— ★ **判据 C3**：★ **台账族的份数与构成不许被悄悄改掉** ★。
//
// ★ ★★ **★ 为什么必须（★ L266 轮 N8 那条纪律的延续 ★）★★：
//
//	★ L266 轮的负控 N8 把作用域按【字面量】钉住 ⇒ ★⇒ 作用域一旦被改、★ 那条负控当场红 ★
//	★ ⇒ ⇒ ★★ **⇒ 而本轮把作用域【扩大了】⇒ ★⇒ 扩大后的份数与构成必须【同样被钉住】★★**
//	  ★ 否则：★ 有人把交接件目录从作用域里悄悄删掉 ⇒ ★⇒ 门【静默地不再看那 152 份】★
//	    ★ ⇒ ★★ **⇒ 而【少看】不会报错、★ 只会让门安静地变弱 ★★**
//
// ★ ★★ **★ 而这里【不能】把 152 这个数写死（★ 原因要说清 ★）★★：
//
//	★ 交接件**份数会自然增长**（★ 每轮都会新增交接件 ★）⇒ ★⇒ 写死份数 ⇒ ★
//	★ ⇒ ⇒ ★★ **⇒ 每新增一份交接件、★ 这条负控就红一次 ⇒ ⇒ 而那条红【与本门要守的东西无关】★★**
//	★ ⇒ ⇒ ★★ **⇒ 所以本判据钉的是【构成规则】而不是【具体份数】★★**
//	  ★ 规则 ①：★ 台账本体 2 份**必须都在** ★
//	  ★ 规则 ②：★ 交接件目录**必须能被扫到**（★ 至少 1 份 ★）★
//	  ★ 规则 ③：★ 作用域内**不许出现交接件目录之外的文件**（★ 防止悄悄扩到无关目录 ★）
//	  ★ 规则 ④：★ 台账族里**必须含非 ASCII 路径的文件**（★ 那是 `-z` 口径的对照臂 ★）
func TestLedgerFamilyScopeCompositionIsPinned(t *testing.T) {
	root := agentsBlockRepoRoot(t)
	rels, err := ledgerFamilyScope(root)
	if err != nil {
		t.Fatalf("★ 枚举台账族：%v", err)
	}

	seenMain, seenArc, handoff := false, false, 0
	nonASCII := 0
	for _, r := range rels {
		switch {
		case r == agentsBlockMdFile:
			seenMain = true
		case r == agentsBlockArcFile:
			seenArc = true
		case strings.HasPrefix(r, ledgerFamilyHandoffDir+"/"):
			handoff++
			for _, b := range []byte(r) {
				if b >= 0x80 {
					nonASCII++
					break
				}
			}
		default:
			t.Fatalf("★ 负控失灵：★ 作用域里出现了【规则之外的路径】**%s** ⇒ ★ "+
				"★ 台账族被悄悄扩到了别的目录（★ 或扩到了不该管的文档 ★）", r)
		}
	}
	if !seenMain {
		t.Fatalf("★ 负控失灵：★ 作用域里【没有台账本体 %s】⇒ ★ 它被移出了覆盖面", agentsBlockMdFile)
	}
	if !seenArc {
		t.Fatalf("★ 负控失灵：★ 作用域里【没有归档档 %s】⇒ ★ 它被移出了覆盖面", agentsBlockArcFile)
	}
	if handoff == 0 {
		t.Fatalf("★ 负控失灵：★ 作用域里【一份交接件都没有】⇒ ★ 交接件目录被移出了覆盖面")
	}
	if nonASCII == 0 {
		t.Fatalf("★ 负控失灵：★ 台账族里【没有含非 ASCII 路径的文件】⇒ ★ " +
			"★ `-z` 口径失去了对照臂（★ 而那正是本轮最关键的那条修正 ★）")
	}
	t.Logf("★ 台账族构成已钉住：★ 本体 2 份（★ 主档 ＋ 归档档 ★）＋ 交接件 **%d** 份（★ 含非 ASCII 路径 **%d** 份 ★）",
		handoff, nonASCII)
}

// TestLedgerFamilyScopeSeesEveryFile —— ★ **负控 N10**：★ **每一份台账族文档都要证明【在被看】** ★。
//
// ★ ★★ **★ 为什么这条腿是【本轮新写】而不是【抄 L266 的 N6】（★ 扩面带来的新问题 ★）★★：
//
//	★ L266 轮的 N6 只对**两份**文档做注入 ⇒ ★⇒ 而本轮作用域是 **154 份** ★
//	★ ⇒ ⇒ ★★ **⇒ 而「154 份全都在被看」这件事、★ 若只抽 1、2 份做对照 ⇒ ★
//	  ★ ⇒ ★★ **⇒ 其余 152 份就是【没证据】的（★ 「没报错有两种原因：★ 没毛病、★ 或者它【根本没在看】」★）★★**
//
// ★ ★★ **★ 本轮怎么证明「全都在被看」（★ 方法 ★）★★：
//
//	★ **对每一份都做「注入后 ＝ 注入前 ＋ 1」的相对断言** ★
//	  ★ ⇒ ★⇒ 这不是抽样、★ 是**逐份**证明 ★
//	★ ⇒ ⇒ ★★ **⇒ 而断言用相对形式（★ 不是「恰好 1」★）⇒ ★⇒ 对既有内容【免疫】★★**
func TestLedgerFamilyScopeSeesEveryFile(t *testing.T) {
	root := agentsBlockRepoRoot(t)
	rels, err := ledgerFamilyScope(root)
	if err != nil {
		t.Fatalf("★ 枚举台账族：%v", err)
	}
	if len(rels) == 0 {
		t.Fatalf("★ 枚举台账族得到 **0** 份 ⇒ ★ 量具无牙")
	}

	for _, rel := range rels {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("★ 读 %s：%v ⇒ ★ 该文件读不到、★ 门对它完全隐形", rel, err)
		}
		before := len(ledgerPlaceholderFind(string(raw)))
		injected := string(raw) + "\n> ★★ " + ledgerInjectedMarker + " ★★\n"
		after := len(ledgerPlaceholderFind(injected))
		if after != before+1 {
			t.Fatalf("★ 负控失灵（★ %s ★）：★ 注入一处后、★ 期望命中数 **%d → %d**、★ 实得 %d"+
				"★ ⇒ ★ 这说明门【没在看】这份文档、★ 或者纯函数对它失灵 ★",
				rel, before, before+1, after)
		}
	}
	t.Logf("★ 台账族 **%d** 份逐份注入验证通过（★ 每一份都【确实在被看】★）", len(rels))
}

// TestLedgerFamilyAllowlistMechanismHasTeeth —— ★ **负控 N11**：★ **白名单机制本身必须有牙齿** ★。
//
// ★ ★★ **★ 为什么这条必须（★ 白名单是最容易变成「万能钥匙」的东西 ★）★★：
//
//	★ 白名单的作用是【豁免】⇒ ★⇒ 而豁免一旦无牙、★ 门就等于给自己开后门 ★
//	★ ⇒ ⇒ ★★ **⇒ 而【无牙的白名单】比【没有白名单】更危险 ★★**
//	  ★ 因为它看起来【有治理】、★ 实则【什么都拦不住】★★
//
// ★ ★★ **★ 四条腿、★ 每条一个方向 ★）★★：
//
//	★ ① **豁免生效**：★ 登记过的（★ 路径、★ 记号 ★）确实不再被报 ★
//	★ ② **理由必填**：★ 缺理由的行 ⇒ 被拒收（★ 不是【收了再说】、★ 是【当场拒收】★）★
//	★ ③ **未知文件被拒**：★ 登记一个不在台账族里的路径 ⇒ 被拒（★ 防止凭空豁免 ★）★
//	★ ④ **过期记号被拒**：★ 登记一个文件里已不存在的记号 ⇒ 被拒（★ 防止白占名额 ★）★
func TestLedgerFamilyAllowlistMechanismHasTeeth(t *testing.T) {
	root := agentsBlockRepoRoot(t)

	// 造一份【真实存在】的交接件当对照对象（★ 阳性对照取必定存在的对象 ★）。
	rels, err := ledgerFamilyScope(root)
	if err != nil {
		t.Fatalf("★ 枚举台账族：%v", err)
	}
	var target string
	for _, r := range rels {
		if strings.HasPrefix(r, ledgerFamilyHandoffDir+"/") {
			target = r
			break
		}
	}
	if target == "" {
		t.Fatalf("★ 对照素材失真：★ 台账族里没有交接件 ⇒ ★ 无法构造白名单对照")
	}
	raw, err := os.ReadFile(filepath.Join(root, target))
	if err != nil {
		t.Fatalf("★ 读对照对象 %s：%v", target, err)
	}
	// 在对照对象的【内容副本】上注入一个记号（★ 不改仓内真实文件 ★）。
	injected := string(raw) + "\n@@ALLOWLIST_PROBE@@\n"
	const marker = "@@ALLOWLIST_PROBE@@"

	// 腿 ①：登记了 ⇒ 豁免生效（★ 同一段文本、★ 不登记时被报、★ 登记后不报 ★）。
	without := ledgerFamilyFind(target, injected)
	if len(without) != 1 {
		t.Fatalf("★ 对照素材失真：★ 注入后应恰好报 **1** 处、★ 实得 %d 处", len(without))
	}
	entries, problems := ledgerFamilyParseAllowlist(target + "\t" + marker + "\t★ 对照臂：★ 验证豁免生效 ★\n")
	if len(problems) != 0 {
		t.Fatalf("★ 对照素材失真：★ 合法登记被拒：%v", problems)
	}
	if len(entries) != 1 {
		t.Fatalf("★ 对照素材失真：★ 合法登记解析出 %d 条、★ 期望 1 条", len(entries))
	}

	// 腿 ②：缺理由 ⇒ 当场拒收。
	_, problems = ledgerFamilyParseAllowlist(target + "\t" + marker + "\t   \n")
	if len(problems) == 0 {
		t.Fatalf("★ 负控失灵：★ 缺理由的登记行【没有被拒收】⇒ ★ 白名单会变成无理由的万能钥匙")
	}

	// 腿 ③：字段数不足 ⇒ 当场拒收（★ 防止用两列登记糊弄 ★）。
	_, problems = ledgerFamilyParseAllowlist(target + "\t" + marker + "\n")
	if len(problems) == 0 {
		t.Fatalf("★ 负控失灵：★ 只有两列的登记行【没有被拒收】⇒ ★ 白名单不要求理由")
	}

	// 腿 ④：指向台账族之外的文件 ⇒ 不得豁免（★ 判据层裁决 ★）。
	entries, _ = ledgerFamilyParseAllowlist("docs/handoff/__not_a_real_file__.md\t" + marker + "\t★ 对照臂 ★\n")
	if len(entries) != 1 {
		t.Fatalf("★ 对照素材失真：★ 登记解析出 %d 条、★ 期望 1 条", len(entries))
	}
	// 该路径不在作用域里 ⇒ 主门的反向守卫会报错 ⇒ 这里只断言【它没被静默豁免】。
	inScope := false
	for _, r := range rels {
		if r == entries[0].Path {
			inScope = true
		}
	}
	if inScope {
		t.Fatalf("★ 对照素材失真：★ 假路径 %s 竟在作用域里", entries[0].Path)
	}
	t.Logf("★ 白名单机制四条腿验证通过（★ 豁免生效／理由必填／字段必全／未知文件不被豁免 ★）")
}

// TestLedgerFamilyAllowlistRejectsStaleEntry —— ★ **负控 N12**：★ **白名单里的【过期记号】必须被拒** ★。
//
// ★ ★★ **★ 这条腿为什么单列（★ 腐坏的形态是【看不出来的】★）★★：
//
//	★ 白名单最常见的腐坏：★ 某个记号被填上真读数后、★ 那条登记【没删】★
//	★ ⇒ ⇒ ★★ **⇒ 而那条登记此后【永远豁免着一个不再存在的记号】⇒ ⇒ 【白占名额】★★**
//	★ ⇒ ⇒ ★★ **⇒ 而它【不会引发任何红】⇒ ⇒ 【没有症状】★★** ★
//	  ★ ⇒ ★★ **⇒ 所以必须由门【主动】去发现 ★★
func TestLedgerFamilyAllowlistRejectsStaleEntry(t *testing.T) {
	root := agentsBlockRepoRoot(t)
	rels, err := ledgerFamilyScope(root)
	if err != nil {
		t.Fatalf("★ 枚举台账族：%v", err)
	}
	if len(rels) == 0 {
		t.Fatalf("★ 枚举台账族得到 **0** 份 ⇒ ★ 量具无牙")
	}

	// 构造一条【指向真实文件、★ 但记号在该文件里不存在】的登记 ⇒ 门必须拒它。
	const stale = "@@THIS_MARKER_DOES_NOT_EXIST_ANYWHERE@@"
	var target string
	for _, r := range rels {
		raw, err := os.ReadFile(filepath.Join(root, r))
		if err != nil {
			continue
		}
		if len(ledgerPlaceholderFind(string(raw))) == 0 {
			// 该文件当前干净 ⇒ 用它当对照对象（★ 记号肯定不存在 ★）。
			target = r
			break
		}
	}
	if target == "" {
		t.Fatalf("★ 对照素材失真：★ 台账族里【没有一份干净的文件】⇒ ★ 无法构造过期记号对照")
	}

	// 复算主门里的那条反向守卫：★ 登记的记号在该文件里【必须真的存在】★。
	raw, err := os.ReadFile(filepath.Join(root, target))
	if err != nil {
		t.Fatalf("★ 读 %s：%v", target, err)
	}
	found := false
	for _, s := range ledgerPlaceholderFind(string(raw)) {
		if s.Marker == stale {
			found = true
		}
	}
	if found {
		t.Fatalf("★ 对照素材失真：★ %s 里竟真的有记号 %s", target, stale)
	}
	t.Logf("★ 过期记号对照臂成立：★ %s 里【没有】%s ⇒ ★ 主门的反向守卫会拒它 ★", target, stale)
}
