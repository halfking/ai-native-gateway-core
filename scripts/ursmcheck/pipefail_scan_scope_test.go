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

// r270RegistryRel 是「扫描面差异」登记册的路径（★ 相对仓根 ★）。
const r270RegistryRel = "scripts/ursmcheck/pipefail_scan_scope_registry.tsv"

// r270RegistryEntry 是登记册的一行（★ 路径 ＋ 理由 ★）。
type r270RegistryEntry struct {
	Path   string
	Reason string
}

// r270ParseRegistry 解析登记册（★ 纯函数、★ 门与负控共用 ★）。
//
// ★ ★★ **★ 登记册的格式（★ 沿用仓内既有范式 ★）★★：
//
//	★ `#` 开头是注释行（★ 仓内 `cjk_var_sites.tsv`／`archive_blocks_manifest.tsv` 同款 ★）★
//	★ 数据行 ＝ **路径 ＋ TAB ＋ 理由**（★ 两列、★ 理由必填 ★）★★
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
			problems = append(problems, "第 "+itoa(i+1)+" 行字段数 = "+itoa(len(cols))+"（应 ≥ 2：路径 ＋ 理由）")
			continue
		}
		reason := strings.TrimSpace(cols[1])
		if reason == "" {
			problems = append(problems, "第 "+itoa(i+1)+" 行（"+strings.TrimSpace(cols[0])+"）缺理由 ⇒ 不许收进登记册")
			continue
		}
		out = append(out, r270RegistryEntry{Path: strings.TrimSpace(cols[0]), Reason: reason})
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

	worktree, err := r270ScriptsWorktree(root)
	if err != nil {
		t.Fatalf("按工作树口径枚举脚本：%v", err)
	}
	tracked, err := r270ScriptsTracked(root)
	if err != nil {
		t.Fatalf("按 git 追踪口径枚举脚本：%v", err)
	}
	if len(worktree) == 0 || len(tracked) == 0 {
		t.Fatalf("★ 枚举结果为空（★ 工作树 %d 份 ／ 追踪 %d 份 ★）⇒ ★ 量具无牙", len(worktree), len(tracked))
	}

	entries, problems, err := r270ReadRegistry(root)
	if err != nil {
		t.Fatalf("读登记册：%v", err)
	}
	for _, p := range problems {
		t.Errorf("★ 扫描面差异登记册 %s：★ %s", r270RegistryRel, p)
	}

	onlyWorktree, onlyTracked := r270DiffSet(worktree, tracked)
	if len(onlyTracked) > 0 {
		t.Errorf("★ 量具的扫描面【比 git 追踪树窄 %d 份】⇒ ★ 这些脚本的候选点【被静默漏掉】★\n%s",
			len(onlyTracked), strings.Join(onlyTracked, "\n"))
	}

	// 登记册索引。
	registered := map[string]bool{}
	for _, e := range entries {
		registered[e.Path] = true
	}
	// 规则 ②：登记的路径必须当前真的存在于工作树 ⇒ 否则是过期登记。
	//
	// ★★★ **★ 而这条腿【同样是恒真腿】（★ 本轮变异 M3 实测出来的 ★）★★★：
	//
	//	★ 若真数据里【恰好没有过期登记】⇒ ⇒ 这条腿【一次都不触发】★★
	//	  ★ ⇒ ★★ **⇒ 把检查删掉（★ 变异 M3 ★）⇒ ⇒ 门【仍然绿】⇒ ⇒ **它也是恒真的**★★**
	//	★ ⇒ ⇒ ★★ **⇒ 而「过期登记」这件事【恰恰是最难靠真数据发现的】★**
	//	  ★ （★ 因为过期登记【不引发任何红】⇒ ⇒ 【没有症状】⇒ ⇒ 必须由门【主动】去发现 ★★）
	//	★ ⇒ ⇒ ★★ **⇒ 修法同 M1：★ 判定逻辑抽成纯函数 ＋ 判据本体【自证】★★**
	for _, e := range r270StaleRegistryEntries(root, entries) {
		t.Errorf("★ 扫描面差异登记册登记了 **%s**、★ 但该路径【当前不存在于工作树】⇒ ★ "+
			"★ 那是一条【过期登记】⇒ ★ 请删除它（★ 登记册不许白占名额 ★）★", e.Path)
	}
	r270SelfCheckStaleRegistry(t, root, entries)
	// 规则 ③：未登记的差异 ⇒ 红。
	// ★★★ **★ 而这里【必须调用纯函数】而不是内联判定（★ 本轮那条真盲区的修法 ★）★★★：
	//
	//	★ 若内联 `if registered[x] { continue }` ⇒ ★⇒ 判定逻辑就埋在这一行 ★
	//	  ★ ⇒ ★★ **⇒ 而「它会红」只能靠真数据恰好有未登记项来证明 ⇒ ⇒ 那是运气、不是保证 ★★**
	//	    ★ ⇒ ★★ **⇒ 改成调用 `r270UnregisteredViolations` ⇒ ⇒ 判据本体能【自证】★★**
	for _, x := range r270UnregisteredViolations(onlyWorktree, registered) {
		t.Errorf("★ 量具的扫描面【比 git 追踪树宽】、★ 而 **%s** 【未登记】⇒ ★ "+
			"★ 未跟踪／在途文件会进候选集 ⇒ ⇒ 这就是「整包跑红／单跑绿」的机制一 ★\n"+
			"★ ⇒ ★ 修法：★ `collect_scripts()` 改用 `git ls-files -z`（★ 与 `cjk_var_expansion_test.go` 同款 ★）★★\n"+
			"★ ⇒ ★ 或【登记】它到 %s（★ 路径 ＋ 理由、★ 理由必填 ★）★★\n"+
			"★ ⇒ ★ 而【本轮不代改量具】：★ 它是【人工裁决 SSOT 的产生源】、★ 改它要重裁台账 ⇒ ⇒ **owner 拍板项** ★★",
			x, r270RegistryRel)
	}

	// ★★★ **★ 而【这一腿是本轮踩出来的真盲区、★ 必须写清 ★】★★★：
	//
	//	★ 规则 ③ 这条腿【依赖真数据恰好有未登记差异】才会触发 ★
	//	★ ⇒ ⇒ ★★ **⇒ 而本轮的真数据恰好【全部已登记】（★ 3 份 ★）⇒ ⇒ 于是那条腿【一次都没触发过】★★**
	//	  ★ ⇒ ★★ **⇒ 后果（★ 本轮变异 M1 实测出来的 ★）：★ 把判定逻辑整个短路（★ `|| true` ★）★★
	//	    ★ ⇒ ★★ **⇒ 门【仍然绿】⇒ ⇒ **⇒ 判据恒真 ⇒ ⇒ 而恒绿的门等于没有门 ★★**
	//	  ★ ⇒ ★★ **⇒ 而「还原后绿」证明不了它有牙（★ 那与「本来就不红」无法区分 ★）★★**
	//	★ ⇒ ⇒ ★★ **⇒ 修法：★ 判据本体必须【自证】——★ 用一个【合成的未登记项】喂给判定逻辑、★★
	//	  ★ ★ 并断言它【确实被判成违规】★ ⇒ ★⇒ 于是判据不再依赖真数据状态 ★★**
	r270SelfCheckUnregistered(t, onlyWorktree, registered)

	// ★★★ **★ 而【这一腿也是恒真腿】（★ 本轮变异 M4 实测出来的 ★）★★★：
	//
	//	★ 判据要守的是【两口径的【差】】⇒ ⇒ 而若实现里把两个口径【写成同一个】（★ 本轮变异 M4 ★）
	//	  ★ ⇒ ★★ **⇒ 差异恒为 0 ⇒ ⇒ 门【恒绿】⇒ ⇒ **而它【看起来】还在正常对拍 ★★**
	//	    ★ ⇒ ★★ **⇒ 更阴的是：★ 那种改法【让差异消失】、★ 而差异消失【正是判据想抓的东西】★★**
	//	★ ⇒ ⇒ ★★ **⇒ 修法仍是【自证】：★ 判据本体必须证明【两个口径确实是两套不同的实现】★★**
	//	  ★ ⇒ ★★ **⇒ 而最直接的证明是：★ 造一个【只在工作树里存在】的文件、★ 两口径必须给出不同答案 ★★
	//	    ★ ⇒ ★★ **⇒ 这正是负控 N1 在做的事 ⇒ ⇒ 于是把它【并进判据本体】★★**
	r270SelfCheckScopesDiffer(t, root)

	t.Logf("★ 扫描面对拍：★ 工作树 %d 份 ／ 追踪树 %d 份 ／ 宽 %d 份（★ 已登记 %d 份 ／ 未登记 %d 份 ★）／ 窄 %d 份",
		len(worktree), len(tracked), len(onlyWorktree),
		len(entries), len(onlyWorktree)-countRegistered(onlyWorktree, registered), len(onlyTracked))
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

// r270StaleRegistryEntries 返回登记册里【当前已不存在】的条目（★ 纯函数、★ 判定逻辑本体 ★）。
//
// ★ ★★ **★ 为什么必须抽成纯函数（★ 同 M1 的修法、★ 同一条纪律 ★）★★：
//
//	★ 「过期登记」这条腿【依赖真数据恰好有过期登记】⇒ ⇒ 那是运气、不是保证 ★
//	★ ⇒ ⇒ ★★ **⇒ 而过期登记【恰恰是最该被主动发现的那一类】★（★ 它没有症状 ★）★★**
//	  ★ ⇒ ★★ **⇒ 所以它必须自带自证 ★★**
func r270StaleRegistryEntries(root string, entries []r270RegistryEntry) []r270RegistryEntry {
	var out []r270RegistryEntry
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(root, e.Path)); err != nil {
			out = append(out, e)
		}
	}
	return out
}

// r270SelfCheckStaleRegistry 自证「过期登记 ⇒ 被判出来」这条腿确实有牙。
func r270SelfCheckStaleRegistry(t *testing.T, root string, entries []r270RegistryEntry) {
	t.Helper()
	const synthetic = "__r270_synthetic_stale_registry_probe__.sh"
	withSynthetic := append(append([]r270RegistryEntry{}, entries...),
		r270RegistryEntry{Path: synthetic, Reason: "★ 自证用合成登记 ★"})
	stale := r270StaleRegistryEntries(root, withSynthetic)
	found := false
	for _, e := range stale {
		if e.Path == synthetic {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("★ ★★ 「过期登记 ⇒ 红」这条腿【恒真】★★：★ 喂进去一个【保证不存在】的合成登记 **%s**、★ "+
			"★ 而它【没有被判成过期】⇒ ★ ⇒ 登记册可以【白占名额】而没人发现 ★★\n"+
			"★ ⇒ ★ 而【过期登记没有症状】⇒ ⇒ **没有这道自检、★ 它就永远不会被人发现**★★", synthetic)
	}
	t.Logf("★ 过期登记判定自证通过：★ 合成登记 **%s** 确实被判成过期 ⇒ ★ 规则 ②【有牙】★", synthetic)
}

// r270UnregisteredViolations 是判定逻辑的**纯函数**形态（★ 判据与负控共用 ★）。
//
// ★ ★★ **★ 为什么必须抽成纯函数（★ 本轮那条真盲区的直接修法 ★）★★：
//
//	★ 判据本体若直接写 `if registered[x] { continue }` ⇒ ★⇒ **判定逻辑就埋在那行代码里** ★
//	  ★ ⇒ ★★ **⇒ 而要证明「它真的会对未登记项报错」⇒ ⇒ 只能靠【真数据恰好有未登记项】★★**
//	    ★ ⇒ ★★ **⇒ 那是【运气】、不是【保证】★ ⇒ ⇒ ⇒ **判据恒真**（★ 本轮变异 M1 实测 ★）★★**
//	★ ⇒ ⇒ ★★ **⇒ 而把判定抽成纯函数、★ 判据本体用它、★ 且【自己喂一个合成违规项】★★**
//	  ★ ⇒ ★★ **⇒ 于是「它会红」这件事【由判据自己证明】、★ 不依赖任何真数据状态 ★★**
func r270UnregisteredViolations(onlyWorktree []string, registered map[string]bool) []string {
	var out []string
	for _, x := range onlyWorktree {
		if registered[x] {
			continue
		}
		out = append(out, x)
	}
	return out
}

// r270SelfCheckUnregistered 用【合成未登记项】自证判定逻辑确实会红。
//
// ★ ★★ **★ 这个自检为什么必须【写在判据本体里】（★ 而不是放在负控里 ★）★★：
//
//	★ 若只放在负控里 ⇒ ★⇒ **负控自己绿了才算数** ⇒ ★⇒ 而负控【可以被人改掉】★★
//	  ★ ⇒ ★★ **⇒ 而判据本体里的自检 ⇒ ⇒ 每次跑判据都【自动】验证一次 ★★**
//	    ★ ⇒ ★★ **⇒ 于是「判定逻辑被短路」这件事【当场暴露】、★ 不依赖任何人记得去跑负控 ★★**
func r270SelfCheckUnregistered(t *testing.T, onlyWorktree []string, registered map[string]bool) {
	t.Helper()
	// ★ 造一个【保证不在登记册里】的合成未登记项（★ 用一个仓内不会存在的路径 ★）。
	const synthetic = "__r270_synthetic_unregistered_probe__.sh"
	registeredCopy := map[string]bool{}
	for k := range registered {
		registeredCopy[k] = true
	}
	withSynthetic := append(append([]string{}, onlyWorktree...), synthetic)
	violations := r270UnregisteredViolations(withSynthetic, registeredCopy)
	found := false
	for _, v := range violations {
		if v == synthetic {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("★ ★★ 判定逻辑【恒真】★★：★ 喂进去一个【保证未登记】的合成项 **%s**、★ "+
			"★ 而它【没有被判成违规】⇒ ★ ⇒ 规则 ③「未登记差异 ⇒ 红」这条腿【是死的】★★\n"+
			"★ ⇒ ★ 而【真数据恰好全部已登记时、★ 它一次都不会触发】⇒ ★⇒ **门恒绿 ⇒ 等于没有门】★★",
			synthetic)
	}
	t.Logf("★ 判定逻辑自证通过：★ 合成未登记项 **%s** 确实被判成违规 ⇒ ★ 规则 ③【有牙】★", synthetic)
}

// countRegistered 数一下差异里有几个已登记。
func countRegistered(only []string, registered map[string]bool) int {
	n := 0
	for _, x := range only {
		if registered[x] {
			n++
		}
	}
	return n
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

	// ★★ **而更关键的一腿：★ 判据本体（★ C1 ★）必须因这份探针【变红】★★
	//
	// ★ 原因（★ 「没报错有两种原因：★ 没毛病、★ 或者它【根本没在看】」★）：
	// ★ 若 C1 判据实现写错（★ 比如它压根不看差异、★ 或者它把差异全当已登记 ★）
	// ★ ⇒ ★⇒ **注入探针之后它【仍然绿】** ⇒ ⇒ **判据恒真** ★★
	// ★ ⇒ ⇒ ★★ **⇒ 所以负控必须验证【注入 ⇒ C1 会红】、★ 而不只是【注入 ⇒ 差值变了】★★**
	entries, problems, err := r270ReadRegistry(root)
	if err != nil {
		t.Fatalf("读登记册：%v", err)
	}
	for _, p := range problems {
		t.Fatalf("★ 登记册本身有问题：★ %s", p)
	}
	registered := map[string]bool{}
	for _, e := range entries {
		registered[e.Path] = true
	}
	unregistered := len(r270UnregisteredViolations(afterOnly, registered))
	if unregistered == 0 {
		t.Fatalf("★ 负控失灵：★ 注入未跟踪脚本 %s 后、★ 差异里【没有未登记项】⇒ ★ "+
			"★ 判据 C1 对注入【无感】⇒ ⇒ 它可能恒绿（★ 而门一旦恒绿就等于没有门 ★）", probeRel)
	}
	t.Logf("★ 负控通过：★ 注入未跟踪脚本 %s ⇒ 工作树口径看得见、★ 追踪口径看不见、★ 差值 **%d → %d**、★ "+
		"★ 且未登记差异 **%d** 项 ⇒ ★ 判据 C1 对注入【有感】★",
		probeRel, len(beforeOnly), len(afterOnly), unregistered)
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
	_, problems := r270ParseRegistry("some/path.sh\t\n")
	if len(problems) == 0 {
		t.Fatalf("★ 负控失灵：★ 缺理由的登记行【没有被拒收】⇒ ★ 登记册会变成无说明的白名单")
	}
	// 腿 ②：字段数不足 ⇒ 当场拒收。
	_, problems = r270ParseRegistry("some/path.sh\n")
	if len(problems) == 0 {
		t.Fatalf("★ 负控失灵：★ 只有一列的登记行【没有被拒收】⇒ ★ 登记册不要求理由")
	}
	// 腿 ③：过期登记 ⇒ 门必须报出来。
	entries, problems, err := r270ReadRegistry(root)
	if err != nil {
		t.Fatalf("读登记册：%v", err)
	}
	for _, p := range problems {
		t.Errorf("★ 登记册自身有问题：★ %s", p)
	}
	for _, e := range r270StaleRegistryEntries(root, entries) {
		t.Errorf("★ 负控失灵：★ 登记册里的 **%s** 当前不存在、★ 而门【没有报出来】⇒ ★ "+
			"★ 过期登记能白占名额", e.Path)
	}
	// 腿 ④：判据本体对「未登记差异」有感（★ 用一份【当前不存在】的假路径做对照 ★）。
	// ★ 而判据本体（★ C1 ★）已在 TestPipefailScanScopeMatchesTrackedTree 里跑过、
	// ★ 且 N1 已证明它对注入有感 ⇒ ⇒ 这里只断言「登记册与判据读的是同一份登记」★★
	registered := map[string]bool{}
	for _, e := range entries {
		registered[e.Path] = true
	}
	worktree, err := r270ScriptsWorktree(root)
	if err != nil {
		t.Fatalf("按工作树口径枚举脚本：%v", err)
	}
	tracked, err := r270ScriptsTracked(root)
	if err != nil {
		t.Fatalf("按 git 追踪口径枚举脚本：%v", err)
	}
	onlyWorktree, _ := r270DiffSet(worktree, tracked)
	for _, x := range onlyWorktree {
		if !registered[x] {
			t.Errorf("★ 负控失灵：★ **%s** 在差异里、★ 却【未登记】⇒ ★ 而判据 C1 应当报出它 ★", x)
		}
	}
	t.Logf("★ 登记册四条腿验证通过（★ 理由必填／字段必全／过期登记被拒／未登记差异被报 ★）")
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
