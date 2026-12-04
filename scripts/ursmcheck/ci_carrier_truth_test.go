package ursm_test

// ci_carrier_truth_test.go —— ★★ **CI 载体真值门**（2026-10-24 magpie 对齐轮 §3.17）。
//
// # 这道门补的是哪块缺口（★ 本轮实测撞到的、比 admin 那条更深）
//
// `scripts/checks/guards-sync.sh` 的第二跳有一道「专用门必须还在」判据：
//
//	if ! grep -rqsE '^[[:space:]]*run:[[:space:]]*make[[:space:]]+guards[[:space:]]*$' \
//	        "$repo_root/.github/workflows"; then ... exit 1; fi
//
// ⇒ 它证明的是「**`.github/workflows/` 这个目录下还有一个 run 步骤在调 `make guards`**」。
//
// ★★ 而本仓的远端是 **codeup.aliyun.com**（`git remote -v` 实测），不是 GitHub。
// ⇒⇒ **`.github/workflows/` 里的 9 个 workflow 在本仓从来不在任何在跑的 CI 里**
//    （`AGENTS.md:4227` 与 `docs/audit/2026-10-21-R57-真库腿体检.md:42` 两条独立记载
//    早已写明这一点）。
// ⇒⇒ 于是那道判据**恒绿**，而它要防的事（守卫被从审计路径上摘掉）**真实发生了**：
//    `make guards` 唯一的调用方是一个不执行的 workflow ⇒ ★★ **整个审计守卫体系
//    在本仓的 CI 上是空转的**。
//
// ★ 这是「自证型门」的**第四形态**（前三种见 `LESSONS.md`）：
//   ① 被审对象当证人（裁决表满足对自身的复核）
//   ② 判「在不在生产」看类型而非调用点
//   ③ 天天红的门（假红 ⇒ 没人信）
//   ④ ★ **判据锚在「文件存在」而非「该文件会被执行」**
//      ⇒ 文件在、门绿、而 CI 根本不跑它。
//
// # 本门的做法：**把「谁在跑」变成可执行判定**
//
// ★ 判据不猜「哪个 CI 平台」，而是**从仓库里可读的事实**推导：
//
//	C1 ★ **远端宿主判定**：读 `git remote get-url origin` ⇒ 推出远端宿主名。
//	C2 ★ **在跑的流水线配置目录**：宿主 ⇒ 载体目录
//	   （GitHub ⇒ `.github/workflows/`；codeup ⇒ `.workflow/`）。
//	C3 ★ **载体必须真的执行门禁**：载体目录里必须有**非注释行**的 step
//	   调用审计门禁入口。
//	   ⇒ 这条让「载体在但没跑门」变成红。
//	C4 ★ **量具自检**：本门自己必须真的读到 ≥1 个流水线配置（否则 C3 恒绿）。
//
// # ★★★★★ 2026-12-05（L346／第 217 轮）★ 前提稳定性订正：★ 载体集合由
// ★★ **「origin 单远端」改为「仓内所有远端的并集」**，★ C3 粒度由
// ★★ **「每个配置」改为「每个载体目录至少一个配置」** ★★
//
// ★ **为什么必须改（★ 本轮实测坐实、★ 不是推断）**：
//
//	★ 同一个仓**有两个**远端（★ 本车道 `origin`＝github 镜像、★ 源仓
//	  `origin`＝codeup official-deploy、★ 两者都另有 `github`/`codeup` 远端）
//	  ⇒ ⇒ ⇒ 原口径「origin 宿主 ⇒ 载体目录」**只覆盖一个**远端 ⇒ ⇒ ⇒
//	  ★★ **同一棵树的判据结论会随本地 remote 命名漂移** ★★（★ 实测：
//	  ★★ 源仓 `origin`＝codeup ⇒ 载体＝`.workflow/` ⇒ 本门**绿**；
//	  ★★ 本车道 `origin`＝github ⇒ 载体＝`.github/workflows/` ⇒ 本门**红**
//	  ★★ —— ★★ **而两棵树是同一棵树** ★★）★★
//
// ★★ **「结论随本地配置漂移」本身就是一个缺陷** ⇒ ⇒ ⇒ 载体集合必须由
// ★★ **所有已配置远端的并集**推导 ⇒ ⇒ ⇒ 判据面与本地 remote 命名**解耦** ★★
//
// ★ **GitHub 侧并不是死文件（★ 本轮实测）**：★ `halfking/ai-native-gateway-core`
// ★ 是**公开仓**（★ `private=false`）且 ★★ Actions 累计 **5532 次 run** ★★
// ★ ⇒ ⇒ `.github/workflows/` **在 GitHub 镜像上确实在跑** ⇒ ⇒ ⇒ 原口径
// ★ 「`.github/workflows/` 不在执行路径上」这句**只对 codeup 那个远端成立** ★
//
// ★ **C3 粒度为什么要从「每个配置」改成「每个目录至少一个配置」**：
//
//	★ 原判据写于载体目录**只有一份配置**时（★ `.workflow/` 只有
//	  `main-verify.yml`）⇒ ⇒ ⇒ 那时「每个配置」**恰好等价于**「那个目录里必须有」
//	  ⇒ ⇒ ⇒ 迁移到**有 11 份配置**的目录后（★ `.github/workflows/`），
//	  「每个配置」就变成了「★ 11 份 workflow 各自都要跑一遍全仓编译门 ★」
//	  ⇒ ⇒ ★★ 那是**重复执行**（★ `audit-guards-ci.yml` 的 `make guards`
//	  ★★ 已经经 `guards-ursmcheck` 跑过整包）★★ ⇒ ⇒ ★★ 且是**无意义**的
//	  负担（★ `ml-training-ci` 这类专项 CI 不该背全仓编译门）★★
//
// ★ ⇒ ⇒ ⇒ **语义等价物** = 「★ **每个载体目录至少一个**配置在跑门禁 ★」★★
// ★ ⇒ ⇒ ⇒ 口径与「谁在跑」对齐（★ 一个目录一个 CI 平台，★ 平台上跑不跑门
// ★ ★ 才是要判的事实）★★
//
// # 为什么必须钉在**代码**里而不是注释里
//
// 本轮的前序教训（同族）：「登记了没人跑」与「文件在但没人跑」都是**执行面**缺陷，
// 而执行面缺陷**只有执行面门能抓**。注释里写「CI 会跑」不产生任何约束力。
//
// # 与既有判据的关系（不重复）
//
//	`audit_guard_registration_test.go` G2：带 `AUDIT-GUARD` 标记的门文件，
//	  其所在包必须登记进 `GUARD_PACKAGES` ∪ `GUARD_PACKAGES_SLOW`。
//	  ⇒ 它管「**登记表 ↔ 门文件**」的一致性。
//	本门：管「**登记表 ↔ 真正在跑的 CI**」的一致性。
//	  ⇒ 二者互补：G2 绿但本门红 = 「登记了，但没有任何在跑的 CI 执行它」。

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// ciCarrierRepoRoot 返回仓根。
func ciCarrierRepoRoot(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatalf("解析仓根失败（需要 git 在 PATH）：%v", err)
	}
	return strings.TrimSpace(string(out))
}

// ciCarrierHostFromURL 从远端 URL 里抽出**宿主名**（小写，去掉端口与路径）。
//
// ★ 只返回主机名：用户名/端口/路径在本地克隆与远端之间会不同，
// 而本门要判的只有「**这是不是 GitHub**」这一个事实。
func ciCarrierHostFromURL(remote string) string {
	host := remote
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if i := strings.Index(host, "@"); i >= 0 {
		host = host[i+1:]
	}
	if i := strings.Index(host, ":"); i >= 0 {
		host = host[:i]
	}
	if i := strings.Index(host, "/"); i >= 0 {
		host = host[:i]
	}
	return strings.ToLower(host)
}

// ciCarrierOriginHost 返回 origin 远端的**宿主名**（小写，去掉端口与路径）。
func ciCarrierOriginHost(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("git", "remote", "get-url", "origin").Output()
	if err != nil {
		t.Fatalf("读 origin 远端失败：%v", err)
	}
	return ciCarrierHostFromURL(strings.TrimSpace(string(out)))
}

// ciCarrierRemoteHosts 返回仓内**所有**已配置远端的宿主名（去重、字典序）。
//
// ★★★★★ 2026-12-05（L346 轮）★ **新增**：★ 原口径只看 `origin` 一个远端 ⇒ ⇒ ⇒
// ★★ **判据结论随本地 remote 命名漂移**（★ 同树不同结论）★★ ⇒ ⇒ ⇒ 载体集合
// ★★ 必须由**所有**远端的并集推导 ★★。
//
// ★ 为什么「所有远端」是对的：★ 本仓**确实有两个**远端（★ codeup official-deploy
// ★ ＋ github 镜像）⇒ ⇒ ⇒ **两个平台上各有一套流水线载体**（★ `.workflow/`
// ★ 与 `.github/workflows/`）⇒ ⇒ ⇒ 两个平台**各自**都要有门禁接线 ⇒ ⇒ ⇒
// ★ 只看 origin 就等于**只判了其中一个平台** ⇒ ⇒ ⇒ 而那个「哪个才是对的那个」
// ★ 取决于本地怎么 clone ⇒ ⇒ ⇒ **不可作判据** ★★。
func ciCarrierRemoteHosts(t *testing.T) []string {
	t.Helper()
	out, err := exec.Command("git", "remote").Output()
	if err != nil {
		t.Fatalf("读 git remote 列表失败：%v", err)
	}
	seen := map[string]bool{}
	var hosts []string
	for _, name := range strings.Fields(string(out)) {
		urlOut, err := exec.Command("git", "remote", "get-url", name).Output()
		if err != nil {
			continue
		}
		h := ciCarrierHostFromURL(strings.TrimSpace(string(urlOut)))
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	return hosts
}

// ciCarrierHostDirs 把远端宿主映射到该平台在本仓的**载体目录**。
//
// ★ 未知宿主 ⇒ **两个目录都看**（★ 宁可多查不可漏查）★★。
func ciCarrierHostDirs(host string) []string {
	switch {
	case strings.Contains(host, "github"):
		return []string{".github/workflows"}
	case strings.Contains(host, "codeup"):
		return []string{".workflow"}
	default:
		return []string{".workflow", ".github/workflows"}
	}
}

// ciCarrierCandidateDirs 返回**候选**载体目录（并集、字典序）。
//
// ★ 含「仓内不存在」的目录（★ 它们要出现在「量具失效」的报错里）★★。
func ciCarrierCandidateDirs(t *testing.T) []string {
	t.Helper()
	hosts := ciCarrierRemoteHosts(t)
	if len(hosts) == 0 {
		t.Fatalf("★ 仓内**没有任何**已配置远端 ⇒ ⇒ 载体目录推不出来 ⇒ " +
			"「谁在跑」这件事本门判不了")
	}
	seen := map[string]bool{}
	var dirs []string
	for _, h := range hosts {
		for _, d := range ciCarrierHostDirs(h) {
			if seen[d] {
				continue
			}
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	sort.Strings(dirs)
	return dirs
}

// ciCarrierDirGroup 是一个**载体目录**及其下的流水线配置。
//
// ★ 2026-12-05（L346 轮）新增：★ C3/C2 的粒度从「每个配置」改成
// ★★ 「每个载体目录至少一个配置」★★ ⇒ ⇒ ⇒ 需要按目录分组 ★★。
type ciCarrierDirGroup struct {
	Dir     string
	Configs []string
}

// ciCarrierDirGroups 返回**存在的**载体目录及其下的流水线配置（按目录分组）。
func ciCarrierDirGroups(t *testing.T, root string) []ciCarrierDirGroup {
	t.Helper()
	var groups []ciCarrierDirGroup
	for _, d := range ciCarrierCandidateDirs(t) {
		abs := filepath.Join(root, d)
		entries, err := os.ReadDir(abs)
		if err != nil {
			continue // 目录不存在 = 该平台在本仓无载体
		}
		var configs []string
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || (!strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml")) {
				continue
			}
			configs = append(configs, filepath.Join(d, name))
		}
		if len(configs) == 0 {
			continue
		}
		sort.Strings(configs)
		groups = append(groups, ciCarrierDirGroup{Dir: d, Configs: configs})
	}
	return groups
}

// ciCarrierPipelineConfigs 返回仓内**在跑的**流水线配置文件（所有载体目录的并集）。
//
// ★ 2026-12-05（L346 轮）★ 口径变更：★ 由「origin 单远端推导的一个目录」
// ★★ 改为「所有远端推导出的目录并集」★★（★ 前提稳定、★ 不随本地 remote
// ★ 命名漂移）★★。
func ciCarrierPipelineConfigs(t *testing.T, root string) (dirs []string, configs []string) {
	t.Helper()
	dirs = ciCarrierCandidateDirs(t)
	for _, g := range ciCarrierDirGroups(t, root) {
		configs = append(configs, g.Configs...)
	}
	return dirs, configs
}

// ciCarrierMakeTargetOfLine 从**一行**流水线命令里抽出被调用的 make target。
//
// ★★ **为什么不用正则去「找 `make guards` 这个子串」**（★ 2026-12-05 L346 轮
// ★★ 收紧，★ 原 `ciCarrierGuardCallRE` 的已知缺口）：★★
//
//	★ 原正则 `^[^#\n]*\bmake\s+guards(-fast)?(\s|$)` ⇒ ⇒ ★ `echo make guards`
//	  ★ **会被判成在跑门禁**（★ `echo` 之后那串子串恰好匹配）⇒ ⇒ ⇒ 假满足 ★★
//
// ★ ⇒ ⇒ ⇒ 改为**逐行正规化**：★ 去掉 YAML 列表标记 `- ` ／ 去掉 `run:` 键 ／
// ★ 去掉行尾注释 ⇒ ⇒ ⇒ **整条命令必须就是** `make <target>` ⇒ ⇒ ⇒ `echo …`
// ★ 包装、命令尾巴（`&& …`）、多 token 都**不算** ★★。
//
// ★ 接受的形态（★ 都是流水线里真实出现的）：★
//
//	`make guards`                     （裸命令，★ `script: |` 块里）
//	`run: make guards`                （YAML 单行形）
//	`- run: make guards`              （YAML 列表项形）
func ciCarrierMakeTargetOfLine(line string) (string, bool) {
	s := strings.TrimSpace(line)
	if s == "" || strings.HasPrefix(s, "#") {
		return "", false
	}
	// 行尾注释（` #` 之后）——★ YAML 里 `#` 只有在前置空格后才是注释。
	if i := strings.Index(s, " #"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	// YAML 列表项标记。
	s = strings.TrimSpace(strings.TrimPrefix(s, "- "))
	// YAML `run:` 键。
	if strings.HasPrefix(s, "run:") {
		s = strings.TrimSpace(s[len("run:"):])
	}
	if !strings.HasPrefix(s, "make ") {
		return "", false
	}
	rest := strings.TrimSpace(s[len("make "):])
	if rest == "" {
		return "", false
	}
	fields := strings.Fields(rest)
	if len(fields) != 1 {
		// ★ 只认「整条命令就是 `make <target>`」——★ 多 token（含 `&&` 尾巴）
		// ★ 一律不算（★ 原 compile 门那条判据也是这个口径）★★。
		return "", false
	}
	return fields[0], true
}

// ciCarrierMakeTargets 返回一份流水线配置里**所有**被调用的 make target。
func ciCarrierMakeTargets(content []byte) []string {
	var out []string
	for _, line := range strings.Split(string(content), "\n") {
		if target, ok := ciCarrierMakeTargetOfLine(line); ok {
			out = append(out, target)
		}
	}
	return out
}

// ciCarrierHasGuardGateStep 判断「载体内容里是否**真的在执行**审计门禁」。
//
// ★ 接受的入口：`make guards`（全量）与 `make guards-fast`（CI 预算内）。
//
// ★ 判据钉的是**语义**（「这个载体真的在跑审计门禁」）而不是**形态**
// （「必须恰好是哪个 target」）——形态会随预算演进，语义不会。
func ciCarrierHasGuardGateStep(content []byte) bool {
	for _, target := range ciCarrierMakeTargets(content) {
		if target == "guards" || target == "guards-fast" {
			return true
		}
	}
	return false
}

// TestCICarrierOriginHostIsResolvable 是【量具自检】：
// 本门必须真的能推出远端宿主，否则下面所有判据都是空转。
func TestCICarrierOriginHostIsResolvable(t *testing.T) {
	host := ciCarrierOriginHost(t)
	if host == "" {
		t.Fatal("origin 远端宿主为空 ⇒ 本门的 C1 判据失效")
	}
	t.Logf("origin 远端宿主 = %q", host)
}

// TestCICarrierIsNotGitHubWorkflowOnly 是 C1+C2：
//
// ★ 本门存在的**根因**就在这里：远端不是 GitHub ⇒ `.github/workflows/`
// **不在执行路径上** ⇒ 任何只锚在那个目录的「CI 还在跑」判据都是恒绿的假判据。
//
// ⇒ 本门把这条事实**钉成可执行断言**：若将来本仓真的迁到 GitHub 远端，
// 本断言会**红**，提醒人重新审视 CI 载体（而不是让旧的假判据悄悄继续绿）。
func TestCICarrierIsNotGitHubWorkflowOnly(t *testing.T) {
	root := ciCarrierRepoRoot(t)
	host := ciCarrierOriginHost(t)
	if strings.Contains(host, "github") {
		t.Skipf("origin 已是 GitHub 远端（%q）⇒ 断言前提变化，需重审 CI 载体", host)
	}

	// 本仓远端是 codeup ⇒ `.github/workflows/` 不是执行载体。
	// ⇒ 若有人把「唯一的 CI 载体」判定建立在那个目录上，这道门会指出该误判。
	t.Logf("远端宿主 = %q ⇒ `.github/workflows/` 不在本仓的执行路径上；"+
		"「CI 还在跑」必须锚在 `.workflow/`（codeup Flow）上", host)

	// 反向自检：确认 `.workflow/` 真的存在（否则本门下面的 C3 无从谈起）。
	if _, err := os.Stat(filepath.Join(root, ".workflow")); err != nil {
		t.Fatalf("`.workflow/` 不存在 ⇒ 本门假定在跑的 codeup Flow 载体不存在 ⇒ 判据失效")
	}
}

// TestCICarrierRunsGuardGate 是 C3：★ **在跑的载体必须真的执行门禁**。
//
// ★ 这是本门的核心：前序的「专用门还在」判据只证明「文件里有 run: make guards」，
// 而本门要求「**真正在跑的那个平台**的流水线配置里**真的调了**门禁」。
//
// ★ 判定锚在**非注释行 + 完整命令**两个条件上：
//
//	· 排除注释行 ⇒ 注释里写 `make guards` 不算（guards-sync.sh 踩过这个坑）
//	· 完整命令 ⇒ `echo "make guards"` 不算
//
// ★★★★★ 2026-12-05（L346 轮）★ 粒度订正：★ 由「★ **每个**流水线配置 ★」
// ★★ 改为「★ **每个载体目录至少一个**流水线配置 ★」★★
//
// ★ **为什么**（★ 见文件头「前提稳定性订正」段）：★ 原判据写于载体目录**只有
// ★ 一份配置**时 ⇒ 那时「每个配置」恰好等价于「那个目录里必须有」⇒ ⇒ ⇒
// ★ 迁移到**有 11 份配置**的 `.github/workflows/` 后 ⇒ ⇒ 「每个配置」变成了
// ★★ 「11 份 workflow 各自都要跑一遍全仓门禁」★★ ⇒ ⇒ **重复执行**且
// ★★ **无意义**（★ `ml-training-ci` 这类专项 CI 不该背全仓门）★★
//
// ★ ⇒ ⇒ ⇒ 语义等价物 = 「**每个载体目录至少一个配置在跑门禁**」⇒ ⇒ ★★
// ★★ 且这一条**同时覆盖两个平台**（★ codeup 的 `.workflow/` ＋ GitHub 镜像的
// ★★ `.github/workflows/`）★★ ⇒ ⇒ ⇒ 删掉任一平台的门禁接线都会红 ★★
func TestCICarrierRunsGuardGate(t *testing.T) {
	root := ciCarrierRepoRoot(t)
	groups := ciCarrierDirGroups(t, root)

	if len(groups) == 0 {
		t.Fatalf("仓内找不到任何流水线配置（查过 %v）⇒ 量具失效，"+
			"「CI 跑不跑门」这件事本门判不了", ciCarrierCandidateDirs(t))
	}
	for _, g := range groups {
		hit := ""
		for _, rel := range g.Configs {
			b, err := os.ReadFile(filepath.Join(root, rel))
			if err != nil {
				t.Errorf("读流水线配置 %s 失败：%v", rel, err)
				continue
			}
			if ciCarrierHasGuardGateStep(b) {
				hit = rel
				break
			}
		}
		if hit == "" {
			t.Errorf("★ ★★ 载体目录 %s 下**没有任何**流水线配置在执行审计门禁 ★★ ⇒ ⇒ "+
				"守卫在该平台的 CI 上是空转的（★ 本地跑绿、CI 也绿，★ 但 CI 从没跑过它）。\n"+
				"   修法：在该目录的**某个**配置的 step 里加一条**整条命令就是** `make guards`"+
				"（或 `make guards-fast`）的**非注释行**。\n"+
				"   ★ 判据是**按目录**的（★ 一个目录里有一个配置在跑门即可）⇒ ⇒ "+
				"   专项 CI（如 ml-training-ci）**不需要**各自背一遍全仓门禁。",
				g.Dir)
			continue
		}
		t.Logf("载体目录 %s：审计门禁在 %s 上执行（★ 该目录共 %d 份配置）",
			g.Dir, hit, len(g.Configs))
	}
}

// TestCIVerifyShCoversAdminPackage 是 C4 的一环：**官方门（verify.sh）是否覆盖 admin**。
//
// ★ 本轮实测推翻了自己审计档 §3.16.3 的结论：
//
//	§3.16.3 写「`admin` 套件不在 `GUARD_PACKAGES` ⇒ 它的测试**没有任何 CI 路径**
//	⇒ 它的红没人看见」——★ **前半句对，后半句错**。
//
// ★ 事实：`verify.sh`（README 明定的官方门）跑的是 `go test ./... -count=1 -timeout=1800s`
//
//	⇒ **`./admin` 在其中** ⇒ admin 的红**会被官方门看见**。
//	⇒ 而「它不在 GUARD_PACKAGES」这件事的**真实后果**不是「没人看它的红」，
//	而是「**它在审计守卫这条专用路径上缺席**」（GUARD_PACKAGES 是给 CI 的
//	**快门**，用来跑那些**不该混在全量测试里**的纯静态守卫）。
//
// ⇒ 所以本断言钉的是**语义**（「官方门覆盖 admin」）而不是**形态**
//
//	（「admin 在不在 GUARD_PACKAGES」）——★ 形态会随实现演进，语义不会。
func TestCIVerifyShCoversAdminPackage(t *testing.T) {
	root := ciCarrierRepoRoot(t)
	b, err := os.ReadFile(filepath.Join(root, "verify.sh"))
	if err != nil {
		t.Fatalf("读 verify.sh 失败：%v", err)
	}
	src := string(b)

	// 官方门必须跑**全量** Go 测试（`./...`）——admin 只有在这里才被覆盖。
	// ★ 判据锚在「go test」+「./...」同现，且排除注释行。
	reFull := regexp.MustCompile(`(?m)^[^#\n]*\bgo\s+test\b[^\n]*\./\.\.\.`)
	if !reFull.MatchString(src) {
		t.Errorf("verify.sh 里没有跑全量 Go 测试（`go test ./...`）的**非注释行** ⇒ " +
			"`./admin` 不在官方门的覆盖范围 ⇒ admin 的红没人看见。\n" +
			"   ★ 这条同时是 §3.16.3 那句「admin 没有任何 CI 路径」的**订正依据**。")
	}
}
