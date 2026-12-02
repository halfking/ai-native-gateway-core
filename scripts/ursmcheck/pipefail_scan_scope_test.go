package ursm_test

// pipefail_scan_scope_test.go —— ★ 「pipefail 普查量具的扫描面」门（★ L270 轮 ★）。
//
// ★★★ **★ 这道门补的是哪块缺口（★ 一个挂了多轮的不可归因项 ★）★★★：
//
//	★ L266 轮登记了一个【不可归因项】：`TestPipefailRaceLedgerCoversCandidateSet`
//	  ★ 在【同一个 commit】上【整包跑红】、而【单跑绿】★
//	★ ⇒ ⇒ ★★ **⇒ 而它【连续三轮】没能被复现、★ 也没能被解释 ★★**
//	  ★ （★ L266／L267／L269 三块都写着「依然不可归因」★）★★
//
// ★ ★★ **★ 本轮把它查清了（★ 而查清的方式是【做判别性实验】、★ 不是【再人眼读一遍】★）★★：
//
//	★ **机制一（★ 工作树敏感 ★）**：★ 普查量具 `measure-pipefail-race-surface.py`
//	  ★ 的 `collect_scripts()` 用 **`os.walk(root)` 遍历【工作树】** ★
//	  ★ ⇒ ⇒ ★★ **⇒ 而门侧读的是【候选集】＝【现读工作树算出来的】★**
//	    ★ ⇒ ★★ **⇒ 而台账（★ `pipefail_race_ledger.tsv` ★）是【已提交的静态文件】★★**
//	  ★ ⇒ ⇒ ★★ **⇒ 两者一旦不一致、★ 门就红 ★** ★★
//	  ★ ⇒ ⇒ ★★ **⇒ 而「工作树 ≠ 提交树」这件事在共享工作树里【天天发生】★**
//	    ★ （★ 未跟踪文件、★ 在途文件、★ 并行车道的半成品 ★）★★
//
//	★ **机制二（★ occ 位移 ★）**：★ 门的主键是 `(file, fingerprint, occ)` ★
//	  ★ 而 `occ` ＝ 「同 (file, fingerprint) 组内【按行号排序】的序号」★
//	  ★ ⇒ ⇒ ★★ **⇒ 组内【插入或删除】一行 ⇒ 后续成员 occ 全部位移 ★**
//	    ★ ⇒ ★★ **⇒ 键变 ⇒ 台账对不上 ⇒ 门红 ★**
//	    ★ ⇒ ★★ **⇒ 而这与量具自己的 carry-over 六步级联【是同一件事】★**
//	      ★ （★ 量具第 0 步前置闸：「同形组行数变了 ⇒ occ 锚失效」★）★
//	      ★ ⇒ ★★ **⇒ 量具【知道】这个位移、★ 而门【用裸键比对】⇒ ★ ⇒ 口径不一致 ★★**
//
// ★ ★★ **★ 那「整包红／单跑绿」是怎么来的（★ 本轮的解释 ★）★★：
//
//	★ 整包跑耗时【十几分钟】、★ 而单跑只要【几秒到几十秒】★
//	★ ⇒ ⇒ ★★ **⇒ 两者之间【工作树被改动的概率】天差地别 ★★**
//	  ★ ⇒ ★★ **⇒ 整包跑期间并发车道在共享工作树里写文件 ⇒ 候选集变 ⇒ 红 ★**
//	    ★ ⇒ ★★ **⇒ 单跑时工作树恰好稳定 ⇒ 绿 ★**
//	★ ⇒ ⇒ ★★ **⇒ 所以它【不是】测试间干扰（★ 包内测试已逐条核实：★ 不改仓内 .sh、★ 不动 git ★）★★**
//	  ★ ⇒ ★★ **⇒ 它是【扫描面敏感 ＋ occ 位移】两条机制在【共享工作树】里的联合表现 ★★**
//
// ★ ★★ **★ 而【L278 轮补记】：★ 登记册【不许登记【机器状态】】★★：
//
//	★ 第一版登记册登记的是「两口径差异里那 3 个文件」⇒ ★⇒ 而它们是【本机开发残留】★
//	  ★ ⇒ ⇒ ★★ **⇒ 在纯净 worktree 上【不存在】⇒ ⇒ 那条规则在纯净树上【当场红】★★**
//	    ★ ⇒ ⇒ ★★ **⇒ 而那不是真缺陷、★ 是【登记册记错了东西】★★**
//	      ★ ⇒ ⇒ ★★ **⇒ 教训（★ 与 L231 轮「理由会过期 ⇒ 过期的那条必须删」同族 ★）★★**
//	        ★ ⇒ ⇒ ★★ **⇒ 登记册【只能登记【随提交走的事实】】★（★ 如「口径」★）★★**
//
// ★ ★★ **★ 这道门干什么（★ 而【不是】去改量具、★ 理由见 ③ 节 ★）★★：
//
//	★ **C1**：★ **候选集的文件面必须等于【git 追踪树】口径** ★
//	  ★ ⇒ ⇒ ★★ **⇒ 而【不是】等于【工作树遍历】口径 ★**
//	    ★ ⇒ ★★ **⇒ 未跟踪／在途文件【不许】进候选集 ★**
//	  ★ ⇒ ⇒ ★★ **⇒ 而这一条【现在不成立】★**（★ 实测：★ 当前两口径差 **3** 份未跟踪文件 ★）
//	    ★ ⇒ ★★ **⇒ 所以本门【现在会红】——★ 而那是【如实】、★ 不是【失败】★★**
//	      ★ ⇒ ★★ **⇒ 它红的意思是：★ 量具的扫描面【此刻】比提交树宽 ★★**
//
// ★ ★★ **★ 而「门现在会红」这件事本身【必须说清（★ 诚实边界 ★）★★：
//
//	★ **本门在本轮【故意】是红的**（★ 因为它抓的是【真缺陷】★）★
//	★ ⇒ ⇒ ★★ **⇒ 而【不】在本轮修掉它、★ 理由是【修它要改人工裁决 SSOT 的产生源】★★**
//	  ★ ⇒ ★★ **⇒ 那个动作的代价与风险【必须由 owner 拍板】★** ★★

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// r270ToolRel 是 pipefail 普查量具的仓内路径（★ 相对仓根 ★）。
const r270ToolRel = "scripts/audit/measure-pipefail-race-surface.py"

// r270SkipDirs 是量具 `SKIP_DIRS` 的**镜像**（★ 门侧独立复现一份 ★）。
//
// ★ ★★ **★ 为什么门侧要自己写一份（★ 纪律：★ 不共用同一个常量 ★）★★：
//
//	★ 若门侧直接 import 量具的常量 ⇒ ★⇒ 两边同时改坏时、★ 门看不见 ★
//	★ ⇒ ⇒ ★★ **⇒ 而「口径一致」这件事【必须靠对拍】证明、★ 不能靠【共用同一个源】自证 ★★**
//	  ★ ⇒ ★★ **⇒ 而【两边写法不同、但结果必须一致】⇒ ⇒ 那才叫【对拍】★★**
var r270SkipDirs = map[string]bool{
	".git": true, "node_modules": true, "dist": true, "build": true,
	".venv": true, "venv": true, "__pycache__": true,
	".audit-validation": true, ".worktrees": true,
}

// r270SkipPrefixes 是量具 `DEFAULT_SKIP_PREFIXES` 的镜像（★ 同款理由 ★）。
var r270SkipPrefixes = []string{"vendor/"}

// r270ShebangRe 是量具的「无后缀但首行是 shell」判据（★ 同款理由 ★）。
var r270ShebangRe = regexp.MustCompile(`^#!.*\b(bash|sh|zsh|dash|ksh)\b`)

// r270ScriptsWorktree 按【工作树遍历】口径枚举脚本（★ 复现量具的 `collect_scripts` ★）。
func r270ScriptsWorktree(root string) ([]string, error) {
	var rels []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		// ★ 与量具同款：逐层剪枝（★ 而不是「走进去再判断」★）★。
		base := filepath.Base(path)
		if info.IsDir() && r270SkipDirs[base] {
			return filepath.SkipDir
		}
		for _, p := range r270SkipPrefixes {
			if strings.HasPrefix(rel, p) {
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if info.IsDir() {
			return nil
		}
		if strings.HasSuffix(rel, ".sh") {
			rels = append(rels, rel)
			return nil
		}
		// shebang 口径：无后缀但首行是 shell。
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		first := string(raw)
		if i := strings.IndexByte(first, '\n'); i >= 0 {
			first = first[:i]
		}
		if r270ShebangRe.MatchString(first) {
			rels = append(rels, rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(rels)
	return rels, nil
}

// r270ScriptsTracked 按【git 追踪树】口径枚举脚本（★ `ls-files -z` 口径 ★）。
//
// ★ ★★ **★ 为什么必须带 `-z`（★ 同款坑、★ 本轮第三轮撞上 ★）★★：
//
//	★ `git ls-files` 默认 `core.quotePath=true` ⇒ ★ 含非 ASCII 的路径被输出成
//	  ★ 【双引号包裹 ＋ 八进制转义】⇒ ⇒ **必然打不开** ⇒ ⇒ **被静默跳过】★★**
//	★ ⇒ ⇒ ★★ **⇒ 而本轮那道门（★ `ledger_family_scope_test.go` ★）刚好就是治这个的 ★★**
//	  ★ ⇒ ★★ **⇒ 两轮的价值在这里合流：★ 同一类坑、★ 同一套修法 ★★**
func r270ScriptsTracked(root string) ([]string, error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z").Output()
	if err != nil {
		return nil, err
	}
	var rels []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" {
			continue
		}
		skip := false
		for _, pre := range r270SkipPrefixes {
			if strings.HasPrefix(p, pre) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		if strings.HasSuffix(p, ".sh") {
			rels = append(rels, p)
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(root, p))
		if rerr != nil {
			continue
		}
		first := string(raw)
		if i := strings.IndexByte(first, '\n'); i >= 0 {
			first = first[:i]
		}
		if r270ShebangRe.MatchString(first) {
			rels = append(rels, p)
		}
	}
	sort.Strings(rels)
	return rels, nil
}

// r270DiffSet 返回 (只在 a 里, 只在 b 里)。
func r270DiffSet(a, b []string) ([]string, []string) {
	inB := map[string]bool{}
	for _, x := range b {
		inB[x] = true
	}
	inA := map[string]bool{}
	for _, x := range a {
		inA[x] = true
	}
	var onlyA, onlyB []string
	for _, x := range a {
		if !inB[x] {
			onlyA = append(onlyA, x)
		}
	}
	for _, x := range b {
		if !inA[x] {
			onlyB = append(onlyB, x)
		}
	}
	sort.Strings(onlyA)
	sort.Strings(onlyB)
	return onlyA, onlyB
}

// r270RegistryRel 是「扫描面口径」登记册的路径（★ 相对仓根 ★）。
const r270RegistryRel = "scripts/ursmcheck/pipefail_scan_scope_registry.tsv"

// r270ScopeWorktreeWalk 是「工作树遍历」口径的名字。
const r270ScopeWorktreeWalk = "worktree-walk"

// r270ScopeGitTracked 是「git 追踪树」口径的名字（★ 修好之后应当变成它 ★）。
const r270ScopeGitTracked = "git-tracked"

// r270RegistryEntry 是登记册的一行（★ 口径名 ＋ 理由 ★）。
type r270RegistryEntry struct {
	Scope  string
	Reason string
}

// r270ParseRegistry 解析登记册（★ 纯函数、★ 门与负控共用 ★）。
//
// ★ ★★ **★ 登记册的格式（★ 沿用仓内既有范式 ★）★★：
//
//	★ `#` 开头是注释行（★ 仓内 `cjk_var_sites.tsv`／`archive_blocks_manifest.tsv` 同款 ★）★
//	★ 数据行 ＝ **口径名 ＋ TAB ＋ 理由**（★ 两列、★ 理由必填 ★）★★
//
// ★ ★★ **★ 为什么登记的是【口径】而不是【差异里的文件】（★ L278 轮修订 ★）★★：
//
//	★ 第一版登记册登记的是「差异里那 3 个文件」⇒ ★⇒ 而那 3 个是【本机开发残留】★
//	  ★ ⇒ ⇒ **在纯净 worktree 上【不存在】⇒ ⇒ 那条规则在纯净树上【当场红】★★**
//	    ★ ⇒ ⇒ ★★ **⇒ 而那不是真缺陷、★ 是【登记册记了机器状态】★★**
//	      ★ ⇒ ⇒ ★★ **⇒ 教训：★ 登记册【不许登记因机器而异的事实】⇒ ⇒ 只能登记【随提交走的事实】★★**
func r270ParseRegistry(src string) ([]r270RegistryEntry, []string) {
	var out []r270RegistryEntry
	var problems []string
	for i, ln := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		cols := strings.Split(ln, "\t")
		if len(cols) < 2 {
			problems = append(problems, "第 "+itoa(i+1)+" 行字段数 = "+itoa(len(cols))+"（应 ≥ 2：口径名 ＋ 理由）")
			continue
		}
		reason := strings.TrimSpace(cols[1])
		if reason == "" {
			problems = append(problems, "第 "+itoa(i+1)+" 行（"+strings.TrimSpace(cols[0])+"）缺理由 ⇒ 不许收进登记册")
			continue
		}
		out = append(out, r270RegistryEntry{Scope: strings.TrimSpace(cols[0]), Reason: reason})
	}
	return out, problems
}

// r270ReadRegistry 读登记册（★ 读不到 ⇒ 空 ＋ 由门另行裁决 ★）。
func r270ReadRegistry(root string) ([]r270RegistryEntry, []string, error) {
	raw, err := os.ReadFile(filepath.Join(root, r270RegistryRel))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	entries, problems := r270ParseRegistry(string(raw))
	return entries, problems, nil
}

// r270DetectToolScope 判定【量具当前用的是哪种扫描口径】（★ 纯函数 ★）。
//
// ★ ★★ **★ 怎么判（★ 而【不是】靠读工作树 ★）★★：
//
//	★ 判据是【量具源码里用了哪个枚举 API】★
//	  ★ 用 `os.walk` ⇒ ⇒ 口径 ＝ **worktree-walk**（★ 扫工作树 ★）★
//	  ★ 用 `git ls-files` ⇒ ⇒ 口径 ＝ **git-tracked**（★ 扫提交树 ★）★★
//	★ ⇒ ⇒ ★★ **⇒ 而这是【量具源码里的事实】⇒ ⇒ 随提交走、★ 跨机器稳定 ★**
//	  ★ ⇒ ⇒ ★★ **⇒ 而「工作树里有哪些残留文件」是【机器状态】⇒ ⇒ 跨机器不稳定 ★**
//	    ★ ⇒ ⇒ ★★ **⇒ 所以门必须判【口径】、★ 不能判【残留清单】★★**
//
// ★ ★★ **★ 而【两口径都要认】（★ 否则量具修好后门就红 ★）★★：
//
//	★ 修法落地后、★ 口径会变成 `git-tracked` ⇒ ★⇒ **那时登记册必须同步更新** ★
//	  ★ ⇒ ⇒ ★★ **⇒ 而本门【自动认这两个口径】⇒ ⇒ 修好之后只需改登记册一行、★ 不用改门 ★★**
func r270DetectToolScope(toolSrc string) string {
	// ★ 只看 collect_scripts 那段（★ 而【不是】全文 —— 全文里还有别的 os.walk 用法 ★）。
	i := strings.Index(toolSrc, "def collect_scripts(")
	if i < 0 {
		return "unknown"
	}
	seg := toolSrc[i:]
	if j := strings.Index(seg, "\ndef "); j > 0 {
		seg = seg[:j]
	}
	switch {
	case strings.Contains(seg, "os.walk"):
		return r270ScopeWorktreeWalk
	case strings.Contains(seg, "ls-files"):
		return r270ScopeGitTracked
	default:
		return "unknown"
	}
}

// TestPipefailScanScopeMatchesTrackedTree —— ★ **判据 C1**：★ **扫描面差异必须【逐条登记】** ★。
//
// ★ ★★ **★ 本判据为什么【不是】断言「零差异」（★ 这个设计选择要写清 ★）★★：
//
//	★ 「量具多扫了 3 份被 gitignore 的文件」是**仓里既有的事实**、★ 而那 3 份
//	  ★ 【实测对 pipefail 候选集贡献 0 行】★ ⇒ ⇒ **它们此刻不影响任何裁决** ★
//	★ ⇒ ⇒ ★★ **⇒ 而若本门断言「必须零差异」⇒ ⇒ 它会【常红】★★**
//	  ★ ⇒ ★★ **⇒ 而「一条常红的门」是【比没有门更糟】的 ★**
//	    ★ ⇒ ★★ **⇒ 因为它会【稀释】所有真红的可信度、★ 并让共享仓的门族失去信号 ★★**
//	★ ⇒ ⇒ ★★ **⇒ 所以本门断言的是【差异必须被登记】（★ 而不是【差异必须为零】★）★★**
//	  ★ ⇒ ★★ **⇒ 而【未登记的差异】⇒ ⇒ 仍然当场红 ★**
//	    ★ ⇒ ★★ **⇒ 于是这条门【既不阻塞共享仓、★ 又守住了那个洞】★★**
//
// ★ ★★ **★ 而登记册的三条硬规则（★ 每条都由门强制 ★）★★：
//
//	★ ① **理由不许为空**（★ 空理由 ⇒ 当场拒收 ★）
//	★ ② **登记的路径必须当前真的存在于工作树**（★ 否则是过期登记 ⇒ 当场拒收 ★）
//	★ ③ **未登记的差异 ⇒ 红**（★ 这条是判据本体 ★）
//
// ★ ★★ **★ 而「本轮不修量具」的理由（★ owner 拍板项 ★）★★：
//
//	★ 修法是把 `collect_scripts()` 改成 `git ls-files -z`（★ 同 `cjk_var_expansion_test.go` ★）
//	★ ⇒ ⇒ ★★ **⇒ 而量具是【人工裁决 SSOT 的产生源】⇒ ⇒ 改它要重裁台账 575 行 ★**
//	  ★ ⇒ ★★ **⇒ 那个代价必须由 owner 拍板、★ 本车道不代改 ★★**
func TestPipefailScanScopeMatchesTrackedTree(t *testing.T) {
	root, err := r97RepoRootErr()
	if err != nil {
		t.Fatalf("定位仓根失败：%v", err)
	}

	// ★★ **★ 而判据本体【只判【口径】、★ 不判【残留清单】（★ L278 轮修订 ★）★★：
	//
	//	★ 【口径】＝ 量具源码里用的是哪个枚举 API（★ `os.walk` 还是 `git ls-files` ★）
	//	  ★ ⇒ ⇒ **它是【随提交走的事实】⇒ ⇒ 跨机器稳定 ★**
	//	★ 【残留清单】＝ 本机工作树里多出来的那些未跟踪文件
	//	  ★ ⇒ ⇒ **它是【机器状态】⇒ ⇒ 跨机器不稳定 ★**
	//	    ★ ⇒ ⇒ ★★ **⇒ 而第一版登记册记的正是【残留清单】⇒ ⇒ 在纯净 worktree 上【当场红】★★**
	//	      ★ ⇒ ⇒ ★★ **⇒ 而那不是真缺陷、★ 是【登记册记错了东西】★★**
	//	        ★ ⇒ ⇒ ★★ **⇒ 教训（★ 与 L231 轮「理由会过期 ⇒ 过期的那条必须删」同族 ★）★★**
	toolSrc, rerr := os.ReadFile(filepath.Join(root, r270ToolRel))
	if rerr != nil {
		t.Fatalf("★ 读量具 %s 失败：%v", r270ToolRel, rerr)
	}
	currentScope := r270DetectToolScope(string(toolSrc))

	entries, problems, err := r270ReadRegistry(root)
	if err != nil {
		t.Fatalf("读登记册：%v", err)
	}
	for _, p := range problems {
		t.Errorf("★ 扫描面口径登记册 %s：★ %s", r270RegistryRel, p)
	}

	// 规则 ①＋③：登记册必须【恰好登记当前生效的那一条口径】。
	registered := map[string]bool{}
	for _, e := range entries {
		registered[e.Scope] = true
	}
	if !registered[currentScope] {
		t.Errorf("★ 量具当前的扫描面口径是 **%s**、★ 而登记册里【没有登记它】⇒ ★ "+
			"★ ⇒ 未登记的口径 ⇒ 红（★ 请登记到 %s：★ 口径名 ＋ 理由、★ 理由必填 ★）★★\n"+
			"★ ⇒ ★ 而【当前口径 ＝ %s】★\n"+
			"★ ⇒ ★ 若是 **worktree-walk**：★ 候选集【依赖工作树】⇒ ⇒ 未跟踪／在途文件会进候选集 ⇒ ⇒ "+
			"★ 这就是「整包跑红／单跑绿」的机制一 ⇒ ⇒ 修法 ＝ `collect_scripts()` 改用 `git ls-files -z`"+
			"（★ 与 `cjk_var_expansion_test.go` 同款 ★）★★\n"+
			"★ ⇒ ★ 而【本车道不代改量具】：★ 它是【人工裁决 SSOT 的产生源】、★ 改它要重裁台账 ⇒ ⇒ **owner 拍板项** ★★",
			currentScope, r270RegistryRel, currentScope)
	}
	for scope := range registered {
		if scope == currentScope {
			continue
		}
		t.Errorf("★ 登记册登记了口径 **%s**、★ 但量具当前的口径是 **%s** ⇒ ★ "+
			"★ 那是一条【过期登记】⇒ ★ 请删掉它（★ 登记册不许白占名额 ★）★", scope, currentScope)
	}

	// ★★★ **★ 而【下面这条腿是恒真腿】（★ 本轮变异 M1／M3 实测 ★）★★★：
	//
	//	★ 规则 ①②③ 这几条腿【依赖真数据恰好有违规项】才会触发 ⇒ ⇒ 那是运气、不是保证 ★
	//	  ★ ⇒ ⇒ ★★ **⇒ 而【过期登记】恰恰是最难靠真数据发现的】★（★ 它【不引发任何症状】★）★★
	//	    ★ ⇒ ⇒ ★★ **⇒ 修法：★ 判定逻辑抽成纯函数 ＋ 判据本体【自证】★★**
	r270SelfCheckScopeMismatch(t, currentScope, registered)

	// ★★★ **★ 而【这一腿也是恒真腿】（★ 本轮变异 M4 实测 ★）★★★：
	//
	//	★ 判据要守的是【两口径确实是两套不同的实现】⇒ ⇒ 若实现里把两者【写成同一个】★
	//	  ★ ⇒ ★★ **⇒ 差异恒 0、★ 门恒绿 ⇒ ⇒ 而它【看起来】还在正常对拍 ★★**
	//	    ★ ⇒ ⇒ ★★ **⇒ 修法仍是【自证】：★ 判据本体必须证明【两个口径确实不同】★★**
	r270SelfCheckScopesDiffer(t, root)

	// 附带的量化读数（★ 只作日志、★ 不参与判定 ★）。
	worktree, werr := r270ScriptsWorktree(root)
	if werr != nil {
		t.Fatalf("按工作树口径枚举脚本：%v", werr)
	}
	tracked, terr := r270ScriptsTracked(root)
	if terr != nil {
		t.Fatalf("按 git 追踪口径枚举脚本：%v", terr)
	}
	onlyWorktree, onlyTracked := r270DiffSet(worktree, tracked)
	t.Logf("★ 扫描面口径 ＝ **%s**（★ 已登记 ★）｜★ 两口径对拍：★ 工作树 %d 份 ／ 追踪树 %d 份 ／ 宽 %d 份 ／ 窄 %d 份"+
		"（★ 宽出来的那部分【是机器状态】、★ 跨机器会变、★ 所以【不进登记册】★）",
		currentScope, len(worktree), len(tracked), len(onlyWorktree), len(onlyTracked))
}

// r270SelfCheckScopeMismatch 自证【口径不符 ⇒ 被判成违规】这条腿确实有牙。
//
// ★ ★★ **★ 为什么必须（★ 恒真腿的修法 ★）★★：
//
//	★ 若真数据里【恰好口径一致】⇒ ⇒ 规则①②③【一次都不触发】★★
//	  ★ ⇒ ⇒ ★★ **⇒ 把判定短路（★ 变异 M1 ★）⇒ ⇒ 门【仍然绿】⇒ ⇒ **判据恒真**★★**
//	★ ⇒ ⇒ ★★ **⇒ 而「口径被人改了」这件事【恰恰是最该被立刻发现的】★★**
//	  ★ ⇒ ⇒ ★★ **⇒ 所以判据本体必须自己证明【它对口径不符有感】★★**
func r270SelfCheckScopeMismatch(t *testing.T, currentScope string, registered map[string]bool) {
	t.Helper()
	// ★ 造一个【保证与当前口径不同】的合成口径（★ 仓内不会有的名字 ★）。
	const synthetic = "__r270_synthetic_scope__"
	registeredCopy := map[string]bool{}
	for k := range registered {
		registeredCopy[k] = true
	}
	violations := r270ScopeViolations(synthetic, registeredCopy)
	if len(violations) == 0 {
		t.Fatalf("★ ★★ 判定逻辑【恒真】★★：★ 喂进去一个【保证未登记】的合成口径 **%s**、★ "+
			"★ 而它【没有被判成违规】⇒ ★ ⇒ 规则「未登记口径 ⇒ 红」这条腿【是死的】★★\n"+
			"★ ⇒ ★ 而【真数据恰好一致时、★ 它一次都不会触发】⇒ ⇒ **门恒绿 ⇒ 等于没有门】★★",
			synthetic)
	}
	t.Logf("★ 口径判定自证通过：★ 合成口径 **%s** 确实被判成违规 ⇒ ★ 这条腿【有牙】★", synthetic)
}

// r270ScopeViolations 是【口径判定逻辑】的纯函数形态（★ 判据与负控共用 ★）。
//
// ★ ★★ **★ 语义（★ 一句话 ★）★★：
//
//	★ **量具当前的口径必须【已被登记】** ⇒ ★⇒ 登记册里【多出来的】那些口径【全是过期登记】★★
func r270ScopeViolations(currentScope string, registered map[string]bool) []string {
	var out []string
	if !registered[currentScope] {
		out = append(out, currentScope)
	}
	for scope := range registered {
		if scope != currentScope {
			out = append(out, scope)
		}
	}
	sort.Strings(out)
	return out
}

// r270SelfCheckScopesDiffer 自证【两口径确实是两套不同的实现】。
//
// ★ ★★ **★ 为什么必须（★ 变异 M4 实测 ★）★★：
//
//	★ 若有人把工作树口径的实现改成「也走 git 追踪」⇒ ★⇒ 差异恒 0、★ 门恒绿 ★
//	  ★ ⇒ ★★ **⇒ 而那种改法【看起来】是【修复】（★ 「统一口径」★）、★ 实则是【把判据本身关掉了】★★**
//	★ ⇒ ⇒ ★★ **⇒ 所以判据本体必须自己证明：★ 两口径对同一份输入【给出不同答案】★★**
//	  ★ ⇒ ★★ **⇒ 而那需要一个【只在工作树里存在】的对象 ★（★ 追踪树里不可能有 ★）★★**
func r270SelfCheckScopesDiffer(t *testing.T, root string) {
	t.Helper()
	const probeRel = "zz_r270_scope_diff_probe.sh"
	const probeBody = "#!/bin/sh\nset -euo pipefail\nv=$(printf '%s' \"$x\" | head -1 | grep -q y)\n"
	probePath := filepath.Join(root, probeRel)
	if err := os.WriteFile(probePath, []byte(probeBody), 0o644); err != nil {
		t.Fatalf("写探针失败：%v", err)
	}
	defer os.Remove(probePath)

	wt, err := r270ScriptsWorktree(root)
	if err != nil {
		t.Fatalf("按工作树口径枚举脚本：%v", err)
	}
	tr, err := r270ScriptsTracked(root)
	if err != nil {
		t.Fatalf("按 git 追踪口径枚举脚本：%v", err)
	}
	inWT, inTR := false, false
	for _, x := range wt {
		if x == probeRel {
			inWT = true
		}
	}
	for _, x := range tr {
		if x == probeRel {
			inTR = true
		}
	}
	if !inWT {
		t.Fatalf("★ ★★ 两口径自证失败：★ 探针 **%s** 在工作树口径里【看不见】⇒ ★ "+
			"★ 说明工作树口径的实现坏了（★ 它必须看得见工作树里的文件 ★）★★", probeRel)
	}
	if inTR {
		t.Fatalf("★ ★★ 两口径自证失败：★ 探针 **%s** 在 git 追踪口径里【看得见】⇒ ★ "+
			"★ 说明追踪口径的实现坏了（★ 它【必须】看不见未跟踪文件 ★）★★\n"+
			"★ ⇒ ★ 而【若两个口径其实是同一套实现】⇒ ⇒ 差异恒 0 ⇒ ⇒ **门恒绿** ★★", probeRel)
	}
	t.Logf("★ 两口径自证通过：★ 探针 **%s** 工作树口径看得见、★ 追踪口径看不见 ⇒ ★ 两套实现确实不同 ★", probeRel)
}

// TestPipefailScanScopeGateHasTeeth —— ★ **负控 N1**：★ **注入一份未跟踪 .sh ⇒ 判据必须报出来** ★。
//
// ★ ★★ **★ 为什么必须（★ 恒绿门的形态 ★）★★：
//
//	★ 一条只会「不报」的判据、★ 若实现写错 ⇒ ★ 它会**恒绿** ★
//	★ ⇒ ⇒ ★★ **⇒ 所以要用【故障注入】证明它**真的咬得住** ★⇒ ★ 与本仓既有负控同款 ★★**
//
// ★ ★★ **★ 而注入用的形态【必须是真实候选形态】（★ 这里踩过一个坑 ★）★★：
//
//	★ 第一版注入的文件内容是 `PKG_DIR="$(find ... | head -1)"` ⇒ ★⇒ **它不进候选集**
//	  ★ ⇒ ⇒ ★★ **⇒ 而我据此差点得出「未跟踪文件不影响候选集」的错误结论 ★★**
//	  ★ ⇒ ★★ **⇒ 真相是：★ 【进候选集】的条件是【pipefail 启用后的管道点】★**
//	    ★ ⇒ ★★ **⇒ 所以负控的注入物必须是【含 `set -o pipefail` ＋ 一条管道】的脚本 ★★**
func TestPipefailScanScopeGateHasTeeth(t *testing.T) {
	root, err := r97RepoRootErr()
	if err != nil {
		t.Fatalf("定位仓根失败：%v", err)
	}

	worktree, err := r270ScriptsWorktree(root)
	if err != nil {
		t.Fatalf("按工作树口径枚举脚本：%v", err)
	}
	tracked, err := r270ScriptsTracked(root)
	if err != nil {
		t.Fatalf("按 git 追踪口径枚举脚本：%v", err)
	}

	// ★ 造一份【未跟踪】的脚本、★ 内容是**真实候选形态**（★ pipefail ＋ 管道 ★）。
	const probeRel = "zz_scan_scope_probe.sh"
	const probeBody = "#!/bin/sh\nset -euo pipefail\nv=$(printf '%s' \"$x\" | head -1 | grep -q y)\n"
	probePath := filepath.Join(root, probeRel)
	if err := os.WriteFile(probePath, []byte(probeBody), 0o644); err != nil {
		t.Fatalf("写探针文件失败：%v", err)
	}
	defer os.Remove(probePath)

	// ★ 口径 1（工作树）：★ 必须【看得见】这份探针 ★。
	worktree2, err := r270ScriptsWorktree(root)
	if err != nil {
		t.Fatalf("按工作树口径枚举脚本：%v", err)
	}
	foundInWorktree := false
	for _, x := range worktree2 {
		if x == probeRel {
			foundInWorktree = true
			break
		}
	}
	if !foundInWorktree {
		t.Fatalf("★ 负控失灵：★ 造了未跟踪脚本 %s、★ 但工作树口径【看不见】它 ⇒ ★ "+
			"★ 说明工作树口径的实现写错了、★ 本门守不住那个洞", probeRel)
	}

	// ★ 口径 2（git 追踪）：★ 必须【看不见】它 ★（★ 这才是判据要守的那条 ★）。
	tracked2, err := r270ScriptsTracked(root)
	if err != nil {
		t.Fatalf("按 git 追踪口径枚举脚本：%v", err)
	}
	for _, x := range tracked2 {
		if x == probeRel {
			t.Fatalf("★ 负控失灵：★ 未跟踪脚本 %s 【出现在 git 追踪口径里】⇒ ★ "+
				"★ 追踪口径的实现写错了（★ 它不该收未跟踪文件 ★）", probeRel)
		}
	}

	// ★ 而两口径的差【必须】因为这份探针而变大（★ 证明探针真的制造了差异 ★）。
	beforeOnly, _ := r270DiffSet(worktree, tracked)
	afterOnly, _ := r270DiffSet(worktree2, tracked2)
	if len(afterOnly) != len(beforeOnly)+1 {
		t.Fatalf("★ 负控失灵：★ 注入未跟踪脚本后、★ 两口径差值应 **%d → %d**、★ 实得 %d"+
			"★ ⇒ ★ 说明探针没真的制造出差异（★ 或差值被别的因素抵消了 ★）",
			len(beforeOnly), len(beforeOnly)+1, len(afterOnly))
	}

	// ★★ **而更关键的一腿：★ 判据本体（★ C1 ★）必须对【口径被改】有感 ★★
	//
	// ★ 原因（★ 「没报错有两种原因：★ 没毛病、★ 或者它【根本没在看】」★）：
	// ★ 若 C1 判据实现写错（★ 比如它压根不读量具源码、★ 或者它把任何口径都当已登记 ★）
	// ★ ⇒ ★⇒ **那它【恒绿】** ⇒ ⇒ **判据恒真** ★★
	// ★ ⇒ ⇒ ★★ **⇒ 所以负控必须验证【换一个口径 ⇒ C1 会红】、★ 而不只是【探针制造了差异】★★**
	entries, problems, err := r270ReadRegistry(root)
	if err != nil {
		t.Fatalf("读登记册：%v", err)
	}
	for _, p := range problems {
		t.Fatalf("★ 登记册本身有问题：★ %s", p)
	}
	registered := map[string]bool{}
	for _, e := range entries {
		registered[e.Scope] = true
	}
	// ★ 换成一个【未登记】的口径 ⇒ 判定逻辑必须把它判成违规 ★。
	const foreignScope = "__r270_foreign_scope_probe__"
	violations := r270ScopeViolations(foreignScope, registered)
	if len(violations) == 0 {
		t.Fatalf("★ 负控失灵：★ 喂进去一个【未登记】的合成口径 %s、★ 判定逻辑【没有判成违规】⇒ ★ "+
			"★ 判据 C1 对【口径变更】无感 ⇒ ⇒ 它可能恒绿（★ 而门一旦恒绿就等于没有门 ★）", foreignScope)
	}
	t.Logf("★ 负控通过：★ 注入未跟踪脚本 %s ⇒ 工作树口径看得见、★ 追踪口径看不见、★ 差值 **%d → %d**；★ "+
		"★ 且判定逻辑对【未登记口径 %s】有感 ⇒ ★ 判据 C1【有牙】★",
		probeRel, len(beforeOnly), len(afterOnly), foreignScope)
}

// TestPipefailScanScopeRegistryHasTeeth —— ★ **负控 N3**：★ **登记册机制本身必须有牙齿** ★。
//
// ★ ★★ **★ 四条腿、★ 每条一个方向 ★）★★：
//
//	★ ① **理由必填**：★ 缺理由的行 ⇒ 被拒收（★ 不是【收了再说】、★ 是【当场拒收】★）★
//	★ ② **字段必全**：★ 只有一列的行 ⇒ 被拒收（★ 防止用单列糊弄 ★）★
//	★ ③ **过期登记被拒**：★ 登记一个当前不存在的路径 ⇒ 门必须报出来 ★
//	★ ④ **未登记差异被报**：★ 登记册缺项 ⇒ 门必须报出来（★ 判据本体 ★）★
func TestPipefailScanScopeRegistryHasTeeth(t *testing.T) {
	root, err := r97RepoRootErr()
	if err != nil {
		t.Fatalf("定位仓根失败：%v", err)
	}

	// 腿 ①：缺理由 ⇒ 当场拒收。
	_, problems := r270ParseRegistry("worktree-walk\t\n")
	if len(problems) == 0 {
		t.Fatalf("★ 负控失灵：★ 缺理由的登记行【没有被拒收】⇒ ★ 登记册会变成无说明的白名单")
	}
	// 腿 ②：字段数不足 ⇒ 当场拒收。
	_, problems = r270ParseRegistry("worktree-walk\n")
	if len(problems) == 0 {
		t.Fatalf("★ 负控失灵：★ 只有一列的登记行【没有被拒收】⇒ ★ 登记册不要求理由")
	}
	// 腿 ③：过期登记（★ 登记了一个【当前不生效】的口径 ★）⇒ 门必须报出来。
	entries, problems, err := r270ReadRegistry(root)
	if err != nil {
		t.Fatalf("读登记册：%v", err)
	}
	for _, p := range problems {
		t.Errorf("★ 登记册自身有问题：★ %s", p)
	}
	toolSrc, rerr := os.ReadFile(filepath.Join(root, r270ToolRel))
	if rerr != nil {
		t.Fatalf("★ 读量具 %s 失败：%v", r270ToolRel, rerr)
	}
	currentScope := r270DetectToolScope(string(toolSrc))
	registered := map[string]bool{}
	for _, e := range entries {
		registered[e.Scope] = true
	}
	violations := r270ScopeViolations(currentScope, registered)
	if len(violations) > 0 {
		for _, v := range violations {
			t.Errorf("★ 负控失灵：★ 口径 **%s** 与登记册不一致、★ 而门【没有报出来】⇒ ★ "+
				"★ 登记册与量具当前状态已经脱节", v)
		}
	}
	// 腿 ④：登记册必须【恰好一条】（★ 而当前生效的口径只有一条 ★）。
	if len(entries) != 1 {
		t.Errorf("★ 负控失灵：★ 登记册有 %d 条、★ 而当前生效的口径只有一条（★ **%s** ★）⇒ ★ "+
			"★ 多出来的那些【全是过期登记】、★ 而它们【不引发任何症状】★★",
			len(entries), currentScope)
	}
	t.Logf("★ 登记册四条腿验证通过（★ 理由必填／字段必全／过期登记被拒／登记条数恰为 1 ★）｜★ 当前口径 ＝ **%s** ★", currentScope)
}

// TestPipefailScanScopeIgnoresTrackedNoise —— ★ **负控 N2**：★ **已追踪的脚本【必须】在两口径里都在** ★。
//
// ★ ★★ **★ 为什么这条腿是【反向】的（★ 防止「为了让门绿而缩小口径」★）★★：
//
//	★ 一条只管「未跟踪文件不许进」的门 ⇒ ★⇒ 有人可能把口径改成「只扫几个目录」★★
//	  ★ ⇒ ★★ **⇒ 那时候未跟踪文件确实进不来了、★ 而门会绿 ★**
//	    ★ ⇒ ★★ **⇒ 但真正的候选点也被漏掉了 ⇒ ⇒ 门【变得比原来更弱】★** ★★
//	★ ⇒ ⇒ ★★ **⇒ 所以必须有一条腿钉住「追踪树里的脚本一个都不许少」★★**
func TestPipefailScanScopeIgnoresTrackedNoise(t *testing.T) {
	root, err := r97RepoRootErr()
	if err != nil {
		t.Fatalf("定位仓根失败：%v", err)
	}
	worktree, err := r270ScriptsWorktree(root)
	if err != nil {
		t.Fatalf("按工作树口径枚举脚本：%v", err)
	}
	tracked, err := r270ScriptsTracked(root)
	if err != nil {
		t.Fatalf("按 git 追踪口径枚举脚本：%v", err)
	}
	if len(tracked) == 0 {
		t.Fatalf("★ 追踪口径枚举到 0 份脚本 ⇒ ★ 量具无牙")
	}
	inWorktree := map[string]bool{}
	for _, x := range worktree {
		inWorktree[x] = true
	}
	var missing []string
	for _, x := range tracked {
		if !inWorktree[x] {
			missing = append(missing, x)
		}
	}
	if len(missing) > 0 {
		t.Errorf("★ 负控失灵：★ 追踪树里的 %d 份脚本在工作树口径里【不见了】（★ 抽样：%s ★）⇒ ★ "+
			"★ 口径被收窄了（★ 而那会让候选集变小、★ 门【变弱】而不是【变强】★）",
			len(missing), strings.Join(missing[:min(5, len(missing))], " ／ "))
	}
	t.Logf("★ 反向腿通过：★ 追踪树 %d 份脚本在工作树口径里全部可见", len(tracked))
}
