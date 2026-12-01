package vitestfastguard_test

// AUDIT-GUARD: 本文件的门**必须随包在 CI 上执行** ⇒ 该包已登记进 Makefile 的
// GUARD_PACKAGES ⇒ ⇒ 它进 `guards-fast` ⇒ ⇒ 进 **codeup 载体**
// （★ 本仓唯一在跑的载体 ★）。
//
// hookname_gate_test.go —— 「vitest 钩子名合法集」门（★ L247 轮 ★）
//
// ★★★ ★★ **这道门为什么必须存在（★ 沿 L245 轮那条教训 ★）★★ ★★★
//
//	★ ★★ **L245 轮实测发现：★ 快门那道「文件数自证闸」曾经是一枚【恒绿门】★★ ★★
//	★ ⇒ ★ 它的钩子名写成了 `test:finished`、★ 挂在 **plugin** 上 ★
//	★ ⇒ ★ 而 **vitest 里根本没有这个钩子** ⇒ ⇒ ★ 永远不触发 ⇒ ⇒ 恒绿 ★
//	★ ⇒ ★ ⇒ ★ **⇒ 「钩子名写错」这个失效模式、★ 有两种后果 ★**：
//	  ★ ① 闸静默退化（★ **恒绿** ★）——★ L245 轮真的踩到了 ★
//	  ★ ② 闸被换到错的载体上（★ plugin ↔ reporter ★）——★ **同样静默** ★
//	★ ⇒ ★ ⇒ ★ **而【载体上没有 node】**（★ `.workflow/main-verify.yml` 明写 ★）
//	★ ⇒ ★ ⇒ ★ ⇒ **TS 侧的任何自检在 CI 上都跑不到**（★ 含 vitest 自己的类型检查 ★）
//	★ ⇒ ★ ⇒ ★ ⇒ **⇒ 所以这条判据必须落在【Go 侧】** ★（★ 载体有 Go、★ 没有 node ★）
//
// ★★★ ★★ **本门的三条判据 ★★★ ★★
//
//	★ **C1**：★ 从**两份 pnpm-lock.yaml**（★ 用【双路径互证】★）读出两个前端包
//	  **实际锁定的 vitest 版本** ⇒ ⇒ ★ 事实源在仓内（★ 不需要 node、★ 不需要网络 ★）
//	★ **C2**：★ 从两份 `vitest.fast-gate.config.ts` **剥注释后**抽出用到的
//	  vitest 钩子名 ⇒ ⇒ ★ 断言「该钩子名在【该包锁定的那个 vitest 版本】下、
//	  ★ 且挂在【正确的载体】上」⇒ ⇒ ★ 有登记 ✔ ／ 没登记 ⇒ **红**（★ fail-closed ★）
//	★ **C3**：★ **清单不许为空、✔ 且不许有重复行**（★ 空清单 ⇒ C2 恒绿 ★）
//
// ★★★ ★★ **为什么要「双路径互证」（★ 不是过度设计 ★）★★ ★★
//
//	★ 锁文件里 vitest 版本有**两个**可读位置：
//	  ★ ① `importers` 段的 `version:` 行（★ 形如 `version: 5.0.2(@types/node@…)` ★）
//	  ★ ② 快照段的 `vitest@X.Y.Z:` 行（★ 形如 `vitest@5.0.2:` ★）
//	★ ⇒ ★ ★ **两个位置都必须给出同一个版本** ★
//	★ ⇒ ★ ⇒ ★ **否则 ⇒ 红**（★ 路径之一失效、★ 或锁文件被手改过 ★）
//	★ ⇒ ★ ⇒ ★ ★ **理由：★ 本表唯一的失效形态是「读到了空值、★ 于是判据没跑」★★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **而「读到空值」正是恒绿门的温床** ⇒ ⇒ ★ **必须让空值变成红** ★
//
// ★★★ ★★ **为什么判据要「剥注释」★（★ 沿 internal/tssource 纪律 ★）★★ ★★
//
//	★ 本仓的 config 里有**大量注释**、★ 且注释里会写「`test:finished`」这类
//	  **反面教材的钩子名**（★ L245 轮把那段历史写进了注释里 ★）
//	★ ⇒ ★ ⇒ ★ **不剥注释 ⇒ 门会把注释里的字面量当成「实际用到的钩子」** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **⇒ 必须剥注释后才抽**（★ 否则门恒红、★ 那是另一种噪音 ★）

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/tssource"
	"github.com/kaixuan/llm-gateway-go/internal/vitestfastguard"
)

// ★★★ ★★ 门的数据源（★ 全部在仓内、★ 载体上全部可得 ★）★★ ★★★

// hookRegistryRelPath 是「钩子名合法集」的仓内相对路径。
const hookRegistryRelPath = "scripts/ursmcheck/vitest_hook_registry.tsv"

// frontEndPkgs 是两个前端包（★ 与 `pkgDirs` 同源 ★）。
var frontEndPkgs = []string{"web", "web-mobile"}

// fastGateConfigRel 是各包的快门 config（★ 相对仓根 ★）。
func fastGateConfigRel(pkg string) string {
	return pkg + "/vitest.fast-gate.config.ts"
}

// lockRel 是各包的 pnpm 锁文件（★ 相对仓根 ★）。
func lockRel(pkg string) string {
	return pkg + "/pnpm-lock.yaml"
}

// ★★★ ★★ 版本号解析（★ semver 三段、★ 只比大小 ★）★★ ★★★

// version 是三段版本号。
type version struct {
	Major int
	Minor int
	Patch int
}

// parseVersion 解析 `X.Y.Z`（★ 允许带 v 前缀 ★）。
func parseVersion(s string) (version, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return version{}, false
	}
	var v version
	dst := []*int{&v.Major, &v.Minor, &v.Patch}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return version{}, false
		}
		*dst[i] = n
	}
	return v, true
}

// compare 返回 -1 / 0 / 1。
func (a version) compare(b version) int {
	for _, pair := range [][2]int{
		{a.Major, b.Major},
		{a.Minor, b.Minor},
		{a.Patch, b.Patch},
	} {
		if pair[0] != pair[1] {
			if pair[0] < pair[1] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// String 便于报错文案。
func (a version) String() string {
	return fmt.Sprintf("%d.%d.%d", a.Major, a.Minor, a.Patch)
}

// ★★★ ★★ 锁文件里的 vitest 版本（★ 双路径互证 ★）★★ ★★★

// importerVersionRe 抓 `importers` 段的 `version:` 行。
//
// ★ 口径：★ 紧跟在 `vitest:` 之后的 `specifier:` / `version:` 两行 ★
// ⇒ ★ 只认**缩进更深**的 `version:` 行（★ 避免抓到别处的 version ★）。
var importerVersionRe = regexp.MustCompile(`(?m)^\s{6}vitest:\n\s{8}specifier:\s*(\S+)\n\s{8}version:\s*([0-9]+\.[0-9]+\.[0-9]+)`)

// snapshotVersionRe 抓快照段的 `vitest@X.Y.Z:` 行。
var snapshotVersionRe = regexp.MustCompile(`(?m)^\s{2}vitest@([0-9]+\.[0-9]+\.[0-9]+):`)

// lockedVitestVersion 从某个包的锁文件里读出 vitest 版本（★ 双路径互证 ★）。
//
// ★ 返回值里的 `pathA` / `pathB` 是两条路径各自读到的原始串（★ 供报错定位 ★）。
func lockedVitestVersion(t *testing.T, root, pkg string) (version, string, string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(lockRel(pkg))))
	if err != nil {
		t.Fatalf("读锁文件失败 %s: %v", lockRel(pkg), err)
	}
	src := string(raw)

	m := importerVersionRe.FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("★ %s 的 importers 段里找不到 vitest 的 version 行 ⇒ "+
			"★ **本门读不到版本** ⇒ ★ 判据无法执行 ⇒ ★ **必须红**（★ 不许退化成恒绿门 ★）\n"+
			"★ 口径：★ 期待形如 `      vitest:` ＋ `        specifier: …` ＋ `        version: X.Y.Z(…)`",
			lockRel(pkg))
	}
	pathA := m[2]

	ms := snapshotVersionRe.FindStringSubmatch(src)
	if ms == nil {
		t.Fatalf("★ %s 的快照段里找不到 `vitest@X.Y.Z:` 行 ⇒ "+
			"★ **本门读不到版本** ⇒ ★ 判据无法执行 ⇒ ★ **必须红**（★ 不许退化成恒绿门 ★）",
			lockRel(pkg))
	}
	pathB := ms[1]

	if pathA != pathB {
		t.Fatalf("★ %s 的两条路径读出**不同**的 vitest 版本（★ %s vs %s ★）⇒ "+
			"★ **锁文件口径不一致** ⇒ ★ 可能是手改过、★ 或格式变了 ⇒ ★ **必须红**",
			lockRel(pkg), pathA, pathB)
	}

	v, ok := parseVersion(pathA)
	if !ok {
		t.Fatalf("★ %s 的 vitest 版本 %q 解析失败", lockRel(pkg), pathA)
	}
	return v, pathA, pathB
}

// ★★★ ★★ 钩子名清单（★ TSV ★）★★ ★★★

// hookEntry 是合法集里的一行。
type hookEntry struct {
	Hook       string
	Carrier    string
	Min        version
	Max        version
	HasMax     bool
	SourceLine int
}

// loadHookRegistry 读钩子名合法集（★ 注释行与空行忽略 ★）。
func loadHookRegistry(t *testing.T, root string) []hookEntry {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(hookRegistryRelPath))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读钩子名清单失败 %s: %v", hookRegistryRelPath, err)
	}
	var out []hookEntry
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		cols := strings.Split(trimmed, "\t")
		if len(cols) != 4 {
			t.Fatalf("★ %s 第 %d 行格式不对（★ 期待 4 列 TSV、★ 实得 %d 列 ★）：%q",
				hookRegistryRelPath, i+1, len(cols), trimmed)
		}
		e := hookEntry{
			Hook:       strings.TrimSpace(cols[0]),
			Carrier:    strings.TrimSpace(cols[1]),
			SourceLine: i + 1,
		}
		min, ok := parseVersion(cols[2])
		if !ok {
			t.Fatalf("★ %s 第 %d 行的 minVitest %q 解析失败", hookRegistryRelPath, i+1, cols[2])
		}
		e.Min = min
		if strings.TrimSpace(cols[3]) != "*" {
			max, ok := parseVersion(cols[3])
			if !ok {
				t.Fatalf("★ %s 第 %d 行的 maxVitest %q 解析失败（★ 要么写版本、★ 要么写 * ★）",
					hookRegistryRelPath, i+1, cols[3])
			}
			e.Max = max
			e.HasMax = true
		}
		if e.Carrier != "plugins" && e.Carrier != "reporters" {
			t.Fatalf("★ %s 第 %d 行的 carrier %q 非法（★ 只能是 plugins / reporters ★）\n"+
				"★ ★ **取值口径：★ 与 config 里的字段名【逐字一致】**（★ `plugins:` / `reporters:` ★）\n"+
				"★ ⇒ ★ 否则「载体判定」会因大小写／单复数不一致而恒不匹配 ★",
				hookRegistryRelPath, i+1, e.Carrier)
		}
		out = append(out, e)
	}
	return out
}

// covers 判断某条登记是否覆盖给定的 vitest 版本。
func (e hookEntry) covers(v version) bool {
	if v.compare(e.Min) < 0 {
		return false
	}
	if e.HasMax && v.compare(e.Max) > 0 {
		return false
	}
	return true
}

// ★★★ ★★ 从 config 里抽钩子名（★ 剥注释后 ★）★★ ★★★

// hookCallRe 抓「对象字面量里的钩子名」形态：`'onXxx'(` 或 `onXxx(`。
//
// ★ 口径：★ 钩子在 config 里是**对象方法的字符串键** ★
// ⇒ ★ 形态要么是 `'onXxx'（★ 引号键 ★）`★ 要么是 `onXxx(`（★ 标识符键 ★）★
//
// ★ ★★ **本正则必须能认出【任意】钩子名形态（★ 而不只是 `on` 开头的 ★）★★ ★★
//
//	★ 起因（★ 本轮负控实测撞到的 ★）：★ L245 轮那个反面教材是 **`test:finished`** ★
//	★ ⇒ ★ 它**不以 `on` 开头** ★
//	★ ⇒ ★ ⇒ ★ 若正则只认 `on[A-Z]…` ⇒ ★ 它会被**整个漏掉** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **而漏掉的直接后果是：★ 门报「抽不到钩子名」⇒ ★ 那是另一条错因 ★**
//	★ ⇒ ★ ⇒ ★ ⇒ **⇒ 门红了、★ 但红的理由不对** ⇒ ★ ⇒ **⇒ 下一个人会查错方向** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **所以：★ 两种钩子名形态都要能被抽出来、★ 好让「未登记」这条错因真正生效** ★
var hookCallRe = regexp.MustCompile(`(?m)^\s{2}['"]?([A-Za-z][A-Za-z0-9_]*(?::[A-Za-z][A-Za-z0-9_]*)?)['"]?\s*\([^)]*\)\s*\{`)

// extractHooks 抽出 config 里用到的钩子名（★ 剥注释后 ★）。
//
// ★ ★ **为什么要剥注释（★ 本轮踩到过的坑 ★）★★：
// 　★ config 的注释里写着 L245 轮那段历史（★ 含 `test:finished` 这个反面教材 ★）
// 　★ ⇒ ★ ⇒ ★ **不剥注释就会把它当成「实际用到的钩子」** ★ ⇒ ⇒ ★ 门会恒红 ★
func extractHooks(src string) []string {
	stripped := tssource.StripComments(src)
	seen := map[string]bool{}
	var out []string
	for _, m := range hookCallRe.FindAllStringSubmatch(stripped, -1) {
		name := m[1]
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// ★ ★★ **清单文件名（★ config 必须读的那一份 ★）★★ ★★
//
// ★ ★ **为什么必须是常量（★ 而不是各处各写一份字面量 ★）★★
//
//	★ 清单的路径同时出现在三个地方：★ ① config 里读它 ★ ② 守清单门算它的路径 ★
//	  ③ 本门断言「config 读的就是它」★
//	★ ⇒ ★ ⇒ ★ **若三处各写一份字面量 ⇒ 它们会漂 ★** ⇒ ★ ⇒ ★
//	  **⇒ 就会出现「config 读的是 A、★ 而门守的是 B」⇒ ★ 两道门都绿、★ 而快门跑的不是子集** ★
//	★ ⇒ ★ ⇒ ★ ⇒ **所以：★ 抽成常量、★ 三处共用** ★
const fastGateListFileName = vitestfastguard.ListFileName

// listFileRefRe 抓 config 里**读清单**的那处引用（★ `resolve(here, '…')` 形态 ★）。
var listFileRefRe = regexp.MustCompile(`resolve\(\s*here\s*,\s*['"]([^'"]+)['"]\s*\)`)

// extractListFileRefs 抽出 config 里所有「按 `here` 解析的仓内文件名」引用。
func extractListFileRefs(src string) []string {
	stripped := tssource.StripComments(src)
	seen := map[string]bool{}
	var out []string
	for _, m := range listFileRefRe.FindAllStringSubmatch(stripped, -1) {
		name := m[1]
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// ★★★ ★★ ★★★ 主判据 ★★★ ★★ ★★★

// TestVitestHookNamesAreRegistered 是本轮的门：
// ★ **config 里用到的每个 vitest 钩子名、★ 在该包锁定的 vitest 版本下、
// ★ 都必须在仓内清单里有登记、★ 且载体字段正确** ★。
func TestVitestHookNamesAreRegistered(t *testing.T) {
	root := repoRootFastGate(t)
	registry := loadHookRegistry(t, root)

	// ★ C3：★ 清单不许为空（★ 空清单 ⇒ C2 恒绿 ★）
	if len(registry) == 0 {
		t.Fatalf("★ 钩子名清单 %s **是空的** ⇒ ★ 判据会恒绿 ⇒ ★ **必须红**",
			hookRegistryRelPath)
	}

	// ★ C3 的另一半：★ 不许有重复登记（★ 同一个钩子名登记两次 ⇒ 口径不明 ★）
	type dupKey struct {
		hook    string
		carrier string
	}
	seen := map[dupKey]int{}
	for _, e := range registry {
		k := dupKey{e.Hook, e.Carrier}
		if prev, ok := seen[k]; ok {
			t.Fatalf("★ 钩子名清单 %s 第 %d 行与第 %d 行重复登记了 `%s`（★ carrier=%s ★）",
				hookRegistryRelPath, e.SourceLine, prev, e.Hook, e.Carrier)
		}
		seen[k] = e.SourceLine
	}

	for _, pkg := range frontEndPkgs {
		// ★ C1：★ 读出该包锁定的 vitest 版本（★ 双路径互证 ★）
		vitestVer, pathA, pathB := lockedVitestVersion(t, root, pkg)
		t.Logf("★ %s 锁定的 vitest 版本 = %s（★ 两条路径互证：%s / %s ★）",
			pkg, vitestVer, pathA, pathB)

		// ★ C2：★ 读 config、剥注释、抽钩子名 ★
		cfgPath := filepath.Join(root, filepath.FromSlash(fastGateConfigRel(pkg)))
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("读 config 失败 %s: %v", fastGateConfigRel(pkg), err)
		}
		hooks := extractHooks(string(raw))
		carriers := extractHookCarriers(string(raw))
		t.Logf("★ %s 的钩子与载体：%v", pkg, carriers)
		if len(hooks) == 0 {
			t.Fatalf("★ %s 里**抽不到任何 vitest 钩子名** ⇒ ★ "+
				"★ 本门此刻判定的是空集 ⇒ ★ 门失去意义 ⇒ ★ **必须红**（★ 不许恒绿 ★）",
				fastGateConfigRel(pkg))
		}

		// ★ ★★ **C2 的前半：★ config 读的清单必须【就是】守清单门守的那一份 ★★ ★★
		// ★ ⇒ ★ 否则「清单与 config 脱钩」⇒ ★ 两道门都绿、★ 而快门跑的根本不是子集 ★
		listRefs := extractListFileRefs(string(raw))
		// ★ ★ 与端到端负控【共用同一个判定函数】（★ 不是影子实现 ★）
		if reason := judgeListBinding(fastGateConfigRel(pkg), listRefs, fastGateListFileName); reason != "" {
			t.Fatalf("★ %s 的清单绑定判定不通过：★ %s ⇒ ⇒ ★ "+
				"★ **清单与 config 脱钩** ⇒ ★ ★ 两道门都会绿、★ ★ 而快门跑的**根本不是子集** ⇒ ★ **必须红**\n"+
				"★ 修法：★ 把 config 读的文件名改回 `%s`（★ 与守清单门同一份 ★）",
				fastGateConfigRel(pkg), reason, fastGateListFileName)
		}
		// ★ ★ 而且那份清单**必须真的存在**（★ 不许读一个不存在的文件 ★）
		listPath := filepath.Join(root, filepath.FromSlash(pkg), fastGateListFileName)
		if _, err := os.Stat(listPath); err != nil {
			t.Fatalf("★ %s 读的清单文件 `%s` **不存在** ⇒ ★ "+
				"★ config 会启动即失败、★ 而门是绿的 ⇒ ★ **必须红**（★ 不许放过 ★）：%v",
				fastGateConfigRel(pkg), fastGateListFileName, err)
		}

		// ★ ★★ **主判据必须调用【与端到端负控同一个】judgeHooks ★★ ★★
		// ★ ⇒ ★ ⇒ ★ ⇒ **否则负控守的是一份影子实现、★ 主判据烂了它照样绿** ★
		// ★ ⇒ ★ ⇒ ★ ⇒ ★ **（★ 这条由 hookname_e2e_gate_test.go 的同源自证钉住 ★）★★
		judge := judgeHookJudgment{
			registry:    registry,
			vitestVer:   vitestVer,
			hooks:       hooks,
			carriers:    carriers,
			configLabel: fastGateConfigRel(pkg),
		}
		if reason := judgeHooks(judge); reason != "" {
			t.Fatalf("★ %s 的钩子判定不通过（★ %s ★）\n"+
				"★ 逐条含义：★ 「钩子名未登记」⇒ 该钩子没被实测过或在新版本里不存在；★ "+
				"★ 「载体不匹配」⇒ 挂错载体、★ 那道闸会静默退化；★ "+
				"★ 「版本区间不覆盖」⇒ vitest 升级过、★ 钩子名合法性必须重新实测",
				fastGateConfigRel(pkg), reason)
		}

		// ★ 逐个钩子名判定（★ 保留逐条的错误文案 ★）
		for _, h := range hooks {
			matched := false
			for _, e := range registry {
				if e.Hook != h {
					continue
				}
				if !e.covers(vitestVer) {
					t.Fatalf("★ 钩子名 `%s` 在清单里有登记（★ %s 第 %d 行 ★）★ "+
						"★ **但它声明的版本区间 %s~%s 不覆盖 %s 实际锁定的 %s** ⇒ "+
						"★ **vitest 升级过了、★ 钩子名合法性必须重新实测** ⇒ ★ **必须红**\n"+
						"★ 修法：★ ① 重新实测该钩子名在新版本下是否真被调用；★ "+
						"★ ② 更新清单 %s 的版本区间 ★",
						h, hookRegistryRelPath, e.SourceLine,
						e.Min, e.Max, pkg, vitestVer, hookRegistryRelPath)
				}
				// ★ 载体必须与登记一致（★ 本轮负控②逼出来的判据 ★）
				actual, hasCarrier := carriers[h]
				if !hasCarrier {
					t.Fatalf("★ %s 里的钩子 `%s` **判不出它挂在哪个载体上** ⇒ "+
						"★ 载体判定失效 ⇒ ★ **必须红**（★ 不许放过 ★）",
						fastGateConfigRel(pkg), h)
				}
				if e.Carrier != actual {
					t.Fatalf("★ 钩子名 `%s` 在清单里登记的载体是 **%s**（★ %s 第 %d 行 ★）★ "+
						"★ 而 %s 里它实际挂在 **%s** 上 ⇒ ⇒ ★ **载体不匹配** ⇒ \n"+
						"★ ⇒ ★ **L245 轮实测：★ 同一钩子名在 plugin 上是哑火、★ 在 reporter 上才真被调用** ★\n"+
						"★ ⇒ ★ ⇒ ★ **挂错载体 ⇒ 那道闸会静默退化成恒绿门** ⇒ ★ **必须红**\n"+
						"★ 修法：★ ① 把钩子挪到清单登记的载体上（★ 本仓快门当前用的是 reporter ★）；★ "+
						"★ ② 或改用该载体上已登记的钩子 ★",
						h, e.Carrier, hookRegistryRelPath, e.SourceLine,
						fastGateConfigRel(pkg), actual)
				}
				matched = true
			}
			if !matched {
				t.Fatalf("★ %s 用到的钩子名 `%s` **在清单 %s 里没有登记** ⇒ \n"+
					"★ ⇒ **要么它在新版本里不存在（★ 那就是一枚恒绿门 ★）**、★ "+
					"★ **要么它存在但没人验过**（★ 那就登记不了、★ 因为登记要求实测出处 ★）\n"+
					"★ ⇒ ★ **两种情况都必须红**（★ fail-closed ★）\n"+
					"★ 修法：★ ① 在该包的 vitest 版本上实测该钩子名是否真被调用；★ "+
					"★ ② 有则登记进 %s（★ 带上版本区间与载体 ★）、★ 无则改用已登记的钩子 ★",
					fastGateConfigRel(pkg), h, hookRegistryRelPath, hookRegistryRelPath)
			}
		}
	}
}

// ★★★ ★★ 负控：★ 门必须有牙齿 ★★★ ★★

// TestVitestHookRegistryJudgmentHasTeeth 是本门的**负控**。
//
// ★ 它证明「版本区间判定」与「钩子名匹配」两段逻辑**都会红** ★
// ★ ⇒ ⇒ 若有人把判定改成恒真 ⇒ ★ 本测试立刻红 ★
func TestVitestHookRegistryJudgmentHasTeeth(t *testing.T) {
	// ① 版本区间：★ 覆盖 / 不覆盖 / 边界 ★
	e := hookEntry{Min: version{4, 1, 11}, Max: version{5, 0, 2}, HasMax: true}

	if !e.covers(version{4, 1, 11}) {
		t.Fatal("★ 负控失败：★ 区间下界应被覆盖")
	}
	if !e.covers(version{5, 0, 2}) {
		t.Fatal("★ 负控失败：★ 区间上界应被覆盖（★ 闭区间 ★）")
	}
	if e.covers(version{4, 1, 10}) {
		t.Fatal("★ 负控失败：★ 低于下界的版本不该被覆盖")
	}
	if e.covers(version{5, 0, 3}) {
		t.Fatal("★ 负控失败：★ 高于上界的版本不该被覆盖")
	}

	// ② 无上界（★ `*` ★）：★ 任意更高版本都被覆盖 ★
	unbounded := hookEntry{Min: version{4, 0, 0}}
	if !unbounded.covers(version{9, 9, 9}) {
		t.Fatal("★ 负控失败：★ 无上界的登记应覆盖更高版本")
	}
	if unbounded.covers(version{3, 9, 9}) {
		t.Fatal("★ 负控失败：★ 无上界也不该覆盖低于下界的版本")
	}

	// ③ 版本解析：★ 非法输入必须失败（★ 不许静默当 0.0.0 ★）
	for _, bad := range []string{"", "1.2", "1.2.3.4", "a.b.c", "1.x.3", "-1.0.0"} {
		if _, ok := parseVersion(bad); ok {
			t.Fatalf("★ 负控失败：★ 非法版本 %q 被解析成功了", bad)
		}
	}

	// ④ 钩子名抽取：★ 注释里的钩子名**不该**被抽出来 ★
	withComment := `
// 'test:finished'(files) { /* 旧钩子名、★ 只在注释里 ★ */ }
const x = 1
`
	if got := extractHooks(withComment); len(got) != 0 {
		t.Fatalf("★ 负控失败：★ 注释里的钩子名被抽出来了：%v", got)
	}

	// ⑤ 钩子名抽取：★ 真实调用**要**被抽出来（★ 两种键形态 ★）
	// ★ ★ **负控的形态要与真 config 一致（★ 多行对象字面量 ★）** ★
	for _, src := range []string{
		"const r = {\n  'onTestRunEnd'(files) {\n  }\n}",
		"const r = {\n  onTestRunEnd(files) {\n  }\n}",
		"const r = {\n  \"onInit\"() {\n  }\n}",
		// ★ ★ **L245 轮那个反面教材的形态（★ 不以 on 开头 ★）** ★
		"const r = {\n  'test:finished'(files) {\n  }\n}",
	} {
		got := extractHooks(src)
		if len(got) != 1 {
			t.Fatalf("★ 负控失败：★ 该抽到一个钩子名、★ 实得 %v（★ 源码：%q ★）", got, src)
		}
	}

	// ★ ★ **负控：★ 普通函数调用**不该**被当成钩子（★ 否则清单校验会变成噪音 ★）** ★
	for _, src := range []string{
		"const x = readFileSync(p)\nconst y = resolve(a, b)",
	} {
		got := extractHooks(src)
		if len(got) != 0 {
			t.Fatalf("★ 负控失败：★ 普通函数调用被当成了钩子：%v", got)
		}
	}
}

// TestVitestHookRegistryVersionParseIsDualPath 是**口径自证**。
//
// ★ 它证明「双路径互证」这件事**真的能成立**（★ 而不是一个摆设 ★）
// ★ ⇒ ★ 若锁文件格式变了、★ 这条会红 ⇒ ★ **而不是让主判据静默失效** ★
func TestVitestHookRegistryVersionParseIsDualPath(t *testing.T) {
	root := repoRootFastGate(t)
	for _, pkg := range frontEndPkgs {
		v, pathA, pathB := lockedVitestVersion(t, root, pkg)
		if pathA != pathB {
			t.Fatalf("★ %s 的两条路径读出不同版本（★ %s vs %s ★）", pkg, pathA, pathB)
		}
		if v.compare(version{0, 0, 0}) == 0 {
			t.Fatalf("★ %s 读出的版本是 0.0.0 ⇒ ★ 解析失败却没报错", pkg)
		}
	}
}

// carrierBlockRe 抓「载体数组」的开始位置（★ `plugins: [` / `reporters: [` ★）。
var carrierBlockRe = regexp.MustCompile(`(?m)^\s*(plugins|reporters):\s*\[`)

// hookDefRe 抓「钩子所在的 const 名」（★ `const xxx = {` ★）。
var hookDefRe = regexp.MustCompile(`(?m)^const\s+([A-Za-z][A-Za-z0-9_]*)\s*=\s*\{`)

// hookMethodRe 抓「const 对象里的方法名」（★ 两空格缩进的方法定义 ★）。
var hookMethodRe = regexp.MustCompile(`(?m)^\s{2}['"]?([A-Za-z][A-Za-z0-9_]*(?::[A-Za-z][A-Za-z0-9_]*)?)['"]?\s*\([^)]*\)\s*\{`)

// extractHookCarriers 抽出每个钩子所在的载体（★ `plugin` / `reporter` ★）。
//
// ★ ★★ **口径（★ 因果链、★ 不是位置猜测 ★）★★ ★★
//
//	★ config 的形态是：★ **钩子定义在一个独立 const 里**（★ 如
//	  `const fastGateFileCountReporter = { … onTestRunEnd(…) {…} }` ★）
//	★ ⇒ ★ ★ **它被放进哪个载体数组、★ 决定它在 vitest 里挂在哪个载体上** ★
//	★ ⇒ ★ ⇒ ★ ⇒ **所以载体必须按「哪个数组引用了那个 const」来判定** ★
//	★ ⇒ ★ ⇒ ★ ⇒ **这正是 L245 轮实测证明过的因果关系**（★ plugin 上哑火、
//	  ★ reporter 上真触发 ★）★
//
// ★ ★★ **为什么不能按「钩子定义所在的行区间」判定（★ 本轮踩到的 ★）★★ ★★
//
//	★ ★ **钩子定义根本不在数组里**（★ 它在数组外、★ 在自己的 const 里 ★）★
//	★ ⇒ ★ ⇒ ★ **按行区间判 ⇒ 会判成「不在任何数组里」⇒ 载体判定直接失效** ★
//	★ ⇒ ★ ⇒ ★ ⇒ **而「判不出」恰好是本轮负控②暴露的那条缺口** ★
//	★ ⇒ ★ ⇒ ★ ⇒ ★ **⇒ 所以必须按【引用关系】判** ★
func extractHookCarriers(src string) map[string]string {
	stripped := tssource.StripComments(src)
	lines := strings.Split(stripped, "\n")

	// ★ ① 先找出每个 const 的名字与其方法名（★ 方法名 ⇒ const 名 ★）
	type constHooks struct {
		constName string
		hooks     []string
	}
	var consts []constHooks
	for i, line := range lines {
		m := hookDefRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		ch := constHooks{constName: m[1]}
		// ★ 该 const 的方法在它后面（★ 到下一个 const 为止 ★）
		for j := i + 1; j < len(lines); j++ {
			if hookDefRe.MatchString(lines[j]) {
				break
			}
			if hm := hookMethodRe.FindStringSubmatch(lines[j]); hm != nil {
				ch.hooks = append(ch.hooks, hm[1])
			}
		}
		if len(ch.hooks) > 0 {
			consts = append(consts, ch)
		}
	}

	// ★ ② 再找出每个载体数组里【引用了哪些 const 名】 ★
	carrierOfConst := map[string]string{}
	for i, line := range lines {
		m := carrierBlockRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		carrier := m[1]
		// ★ 数组的范围：★ 从这行到同缩进的闭合行 ★
		indent := len(line) - len(strings.TrimLeft(line, " "))
		for j := i + 1; j < len(lines); j++ {
			trimmed := strings.TrimSpace(lines[j])
			if trimmed == "]" || trimmed == "]," {
				break
			}
			for _, ch := range consts {
				if strings.Contains(lines[j], ch.constName) {
					carrierOfConst[ch.constName] = carrier
				}
			}
		}
		_ = indent
	}

	// ★ ③ const 名 ⇒ 其每个钩子名 ⇒ 载体 ★
	out := map[string]string{}
	for _, ch := range consts {
		carrier, ok := carrierOfConst[ch.constName]
		if !ok {
			continue
		}
		for _, h := range ch.hooks {
			if _, done := out[h]; !done {
				out[h] = carrier
			}
		}
	}
	return out
}

// ★★★ ★★ 变体自证：★ 本门与【守清单门】用同一份 config 名单 ★★★ ★★

// TestVitestFastGateConfigsCoverBothPackages 是**覆盖面自证**。
//
// ★ 断言：★ 两个前端包的快门 config **都存在** ★
// ★ ⇒ ★ 否则「只审一个包」会看起来像「两个都审过了」 ★
func TestVitestFastGateConfigsCoverBothPackages(t *testing.T) {
	root := repoRootFastGate(t)
	for _, pkg := range frontEndPkgs {
		path := filepath.Join(root, filepath.FromSlash(fastGateConfigRel(pkg)))
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("★ %s 不存在 ⇒ ★ 本门只审到了一半的包（★ 覆盖面缺口 ★）：%v",
				fastGateConfigRel(pkg), err)
		}
	}
	// ★ 名单与守清单门的名单必须一致（★ 避免两处各写一份、★ 于是审的面漂了 ★）
	if len(frontEndPkgs) != len(pkgDirs) {
		t.Fatalf("★ 钩子名门的包名单（%v）与守清单门的包名单（%v）**不一致** ⇒ ★ "+
			"★ 覆盖面会漂 ⇒ ★ 必须红", frontEndPkgs, pkgDirs)
	}
	for i := range frontEndPkgs {
		if frontEndPkgs[i] != pkgDirs[i] {
			t.Fatalf("★ 钩子名门的包名单（%v）与守清单门的包名单（%v）**不一致** ⇒ ★ "+
				"★ 覆盖面会漂 ⇒ ★ 必须红", frontEndPkgs, pkgDirs)
		}
	}
}

// ★ 编译期引用（★ 保证 vitestfastguard 包被真正链接、★ 而非被优化掉 ★）
var _ = vitestfastguard.RuleA
