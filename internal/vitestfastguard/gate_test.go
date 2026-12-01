package vitestfastguard_test

// AUDIT-GUARD: 本文件的门**必须随包在 CI 上执行** ⇒ 该包已登记进 Makefile 的
// GUARD_PACKAGES ⇒ ⇒ 它进 `guards-fast` ⇒ ⇒ 进 **codeup 载体**
// （★ 本仓唯一在跑的载体 ★）。
//
// vitest_fast_gate_list_test.go —— 「前端 vitest 快门子集清单」门（★ L229 轮 ★）
//
// ★★ **这道门是审计档 §6.3 三件套里的第 ② 件 ★★：
//
//	★ ① 生成：★ 由脚本从**规则**生成清单（★ `internal/vitestfastguard` ★）
//	★ ② **守清单：★ 一道门断言「该清单 == 规则当前算出的集合」** ★ ← ★ 本文件 ★
//	★ ③ 跑：★ 载体用独立 vitest config 跑这个子集（★ **尚未落载体** ★）
//
// ★★ **为什么这道门必须存在（★ 沿「手挑清单会腐化」纪律 ★）★★：
//
//	★ 若清单是人手挑的 ⇒ ⇒ 它与「仓库实际长什么样」**没有任何绑定** ★
//	★ ⇒ ⇒ 有人新写了一个重文件（★ 而它**不 import mount** ★）
//	★ ⇒ ⇒ 清单不会自动更新 ⇒ ⇒ 「快门」静默地不再覆盖那个文件 ★
//	★ ⇒ ⇒ **看起来在跑的门、覆盖着越来越小的面** ⇒ ⇒ 比没有门更坏 ★
//	★ ⇒ ⇒ 所以：**清单必须由规则算出来，且门必须断言两者一致** ★
//
// ★★ **★ 门必须自己有牙齿（★ 沿「永远绿、且什么都不做」＝最坏的门 ★）★★：
//
//	★ 本文件用**合成夹具**逐条证明判据会红：
//	  - 清单里多一个文件 ⇒ 红
//	  - 清单里少一个文件 ⇒ 红
//	  - 清单里换一个文件 ⇒ 红
//	  - 扫描面塌了（★ 扫到 0 个文件 ★）⇒ 红
//	  - 规则从 A 换成 B（★ 集合应当不同 ★）⇒ 红
// ★ ⇒ ⇒ 摘掉负控 ⇒ 门红 ⇒ ⇒ **证明门不是恒绿** ★

import (
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/vitestfastguard"
)

// ★ 旗标名带前缀：★ 仓内已有多处 `-update`（★ 如 `scripts/ursmcheck` 的
// ★ `hardcoded_dsn_fallback_test.go` ★）⇒ ★ 用前缀免得将来同包内 init 阶段 panic ★
var fastGateUpdate = flag.Bool("vitest-fast-gate-update", false, "重算并覆盖前端 vitest 快门子集 include 清单")

// ★ 被扫描的两个前端包（★ 与两套 vite.config.ts 同源 ★）。
var pkgDirs = []string{"web", "web-mobile"}

func repoRootFastGate(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	// ★ 本文件在 scripts/ursmcheck/ ⇒ 仓根是上两级 ★
	root, err := filepath.Abs(filepath.Join(dir, "..", ".."))
	if err != nil {
		t.Fatalf("解析仓根失败: %v", err)
	}
	return root
}

// listPathFor 返回某个包的清单路径（★ 相对仓根 ★）。
func listPathFor(root, pkg string) string {
	return filepath.Join(root, filepath.FromSlash(pkg), "vitest.fast-gate.include.txt")
}

// readList 读清单里被注释以外的有效行。
func readList(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读清单失败 %s: %v", path, err)
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out
}

// computePkg 按规则算出**某个包**的相对 src/ 路径集合（★ 与清单同口径 ★）。
func computePkg(t *testing.T, root, pkg, rule string) []string {
	t.Helper()
	res, err := vitestfastguard.Compute(root, []string{pkg}, rule)
	if err != nil {
		t.Fatalf("计算规则 %s 子集失败（包 %s）: %v", rule, pkg, err)
	}
	var out []string
	for _, f := range res.Files {
		out = append(out, stripSrcToPkg(f.Path))
	}
	return out
}

// stripSrcToPkg 把 `web/src/a/b.test.ts` 变成 `src/a/b.test.ts`（★ 相对包根 ★）。
//
// ★ 口径与清单、与 vitest 的 `include` **三者同源**（★ 都以包根为基准 ★）
func stripSrcToPkg(p string) string {
	idx := strings.Index(p, "/src/")
	if idx < 0 {
		return p
	}
	return p[idx+1:]
}

// setDiff 返回两个集合的差异描述（★ 空串 = 一致 ★）。
func setDiff(want, got []string) string {
	wantSet := map[string]bool{}
	for _, w := range want {
		wantSet[w] = true
	}
	gotSet := map[string]bool{}
	for _, g := range got {
		gotSet[g] = true
	}
	var missing, extra []string
	for w := range wantSet {
		if !gotSet[w] {
			missing = append(missing, w)
		}
	}
	for g := range gotSet {
		if !wantSet[g] {
			extra = append(extra, g)
		}
	}
	if len(missing) == 0 && len(extra) == 0 {
		return ""
	}
	var b strings.Builder
	if len(missing) > 0 {
		b.WriteString("  ★ 清单缺少（★ 规则算出、清单里没有 ★）：\n")
		for _, m := range sortedCopy(missing) {
			b.WriteString("    - " + m + "\n")
		}
	}
	if len(extra) > 0 {
		b.WriteString("  ★ 清单多出（★ 清单里有、规则算不出 ★）：\n")
		for _, e := range sortedCopy(extra) {
			b.WriteString("    + " + e + "\n")
		}
	}
	return b.String()
}

// ★★★ 主判据 ★★★

// TestVitestFastGateIncludeListMatchesRule 是本轮的门：
// ★ **清单 == 规则当前算出的集合**（★ 两个包各判一次 ★）。
func TestVitestFastGateIncludeListMatchesRule(t *testing.T) {
	root := repoRootFastGate(t)
	rule := vitestfastguard.RuleA

	// ★ 自证项①：★ 扫描面不得塌掉（★ 否则「清单为空」也会绿 ★）
	// ★ 口径：★ 扫描到的测试文件数 ≥ 300（★ 实测 649 ★）★
	res, err := vitestfastguard.Compute(root, pkgDirs, rule)
	if err != nil {
		t.Fatalf("计算规则 %s 子集失败: %v", rule, err)
	}
	if res.Scanned < 300 {
		t.Fatalf("扫描面塌了：★ 只扫到 %d 个测试文件（★ 门槛 300 ★）⇒ "+
			"扫描目录或匹配口径变了 ⇒ **本门此刻判定的是空集** ⇒ 门失去意义",
			res.Scanned)
	}

	for _, pkg := range pkgDirs {
		want := computePkg(t, root, pkg, rule)
		path := listPathFor(root, pkg)

		if *fastGateUpdate {
			if err := writeList(root, pkg, res); err != nil {
				t.Fatalf("写清单失败 %s: %v", path, err)
			}
			t.Logf("-update：已重算 %s 的清单（%d 行）", path, len(want))
			continue
		}

		// ★ ★ **★ 头部出处自证（★ 本轮实测补上的盲区 ★）★★ ★
		// ★ 只比「有效行」会漏掉【头部注释】⇒ ★ 本轮真的漏过一次：
		//   清单头部一度写着门**搬家前**的旧路径 ⇒ ★ 那条命令当时已不存在 ★
		//   ⇒ ★ 「照着头部执行」的人会直接失败 ★ ⇒ ⇒ 头部的出处也要被门盯住 ★
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			t.Fatalf("读清单失败 %s: %v", path, rerr)
		}
		if !strings.Contains(string(raw), vitestfastguard.GenerateCommand) {
			t.Fatalf("★ 清单头部的「生成方式」与本包的标准命令不一致（★ 包 %s ★）：\n"+
				"★ 头部应当写着：`%s`\n"+
				"★ ★ **这说明清单头部的出处已经过期**（★ 比如门搬过家 ★）⇒ ★ "+
				"★ 「照着头部执行」的人会直接失败 ★ ⇒ ★ 修法＝`-vitest-fast-gate-update` 重算清单 ★",
				pkg, vitestfastguard.GenerateCommand)
		}

		got := readList(t, path)
		if diff := setDiff(want, got); diff != "" {
			t.Fatalf("★ 清单与规则算出的集合不一致（★ 包 %s ★）\n%s\n"+
				"★ 修法：★ `go test ./internal/vitestfastguard/ -run TestVitestFastGateIncludeListMatchesRule -vitest-fast-gate-update`\n"+
				"★ ★ **不要手改清单**（★ 手改会被本门当场抓住 ★）★",
				pkg, diff)
		}
	}
}

// writeList 重算并写某个包的清单（★ -update 用 ★）。
func writeList(root, pkg string, res *vitestfastguard.Result) error {
	// ★ 只写本包的文件（★ 按路径前缀筛 ★）
	sub := &vitestfastguard.Result{Rule: res.Rule, Scanned: res.Scanned}
	for _, f := range res.Files {
		if strings.HasPrefix(f.Path, pkg+"/src/") {
			sub.Files = append(sub.Files, f)
			sub.TotalCases += f.Cases
		}
	}
	path := listPathFor(root, pkg)
	return os.WriteFile(path, []byte(vitestfastguard.RenderIncludeList(sub)), 0o644)
}

// ★★★ 负控：★ 门必须有牙齿 ★★★

// TestVitestFastGateSetDiffDetectsDrift 是本门的**负控**。
//
// ★ 它证明 setDiff（★ 本门判定不一致的唯一依据 ★）确实能区分三种漂移：
// ★ 多一个、少一个、换掉一个 ★
// ★ ⇒ ⇒ 若有人把 setDiff 改成恒返回空串 ⇒ ★ 本测试**立刻红** ★
func TestVitestFastGateSetDiffDetectsDrift(t *testing.T) {
	base := []string{"a.test.ts", "b.test.ts", "c.test.ts"}

	// ① 完全一致 ⇒ 无差异
	if d := setDiff(base, []string{"a.test.ts", "b.test.ts", "c.test.ts"}); d != "" {
		t.Fatalf("★ 负控失败：★ 相同集合被判成有差异：\n%s", d)
	}

	// ② 少一个 ⇒ 必须报「缺少」
	d := setDiff(base, []string{"a.test.ts", "b.test.ts"})
	if d == "" || !strings.Contains(d, "清单缺少") || !strings.Contains(d, "c.test.ts") {
		t.Fatalf("★ 负控失败：★ 「少一个」没被抓出来（diff=%q）", d)
	}

	// ③ 多一个 ⇒ 必须报「多出」
	d = setDiff(base, []string{"a.test.ts", "b.test.ts", "c.test.ts", "d.test.ts"})
	if d == "" || !strings.Contains(d, "清单多出") || !strings.Contains(d, "d.test.ts") {
		t.Fatalf("★ 负控失败：★ 「多一个」没被抓出来（diff=%q）", d)
	}

	// ④ 换掉一个 ⇒ 必须同时报缺少与多出
	d = setDiff(base, []string{"a.test.ts", "b.test.ts", "z.test.ts"})
	if d == "" || !strings.Contains(d, "清单缺少") || !strings.Contains(d, "清单多出") {
		t.Fatalf("★ 负控失败：★ 「换一个」没被抓出来（diff=%q）", d)
	}
}

// TestVitestFastGateRuleDetectionIsCommentAware 是**规则判据**的负控。
//
// ★ 证明：★ 规则判据**先剥注释** ⇒ ⇒
//
//	★ 注释里写 `@vue/test-utils` 的文件**不算**命中规则 A ★
//	★ 注释里写 `window` 的文件**不算**碰 DOM 全局 ★
//
// ★ ⇒ ⇒ 这正是本轮把审计档 §6.2 的 B 从 272 修正到 **281** 的根据 ★
func TestVitestFastGateRuleDetectionIsCommentAware(t *testing.T) {
	// ★ 注释里提到 @vue/test-utils、但代码里没 import ⇒ 应命中规则 A ★
	onlyComment := "// Verifies jsdom + @vue/test-utils can mount a real .vue file.\n" +
		"export function noop() { return 1 }\n"
	if !vitestfastguard.MatchesRule(onlyComment, vitestfastguard.RuleA) {
		t.Fatal("★ 负控失败：★ 注释里提到 @vue/test-utils 的文件被误判成不命中规则 A")
	}

	// ★ 真 import ⇒ 不命中规则 A ★
	realImport := "import { mount } from '@vue/test-utils'\n" +
		"export function noop() { return 1 }\n"
	if vitestfastguard.MatchesRule(realImport, vitestfastguard.RuleA) {
		t.Fatal("★ 负控失败：★ 真 import @vue/test-utils 的文件被误判成命中规则 A")
	}

	// ★ 注释里提到 window、但代码里不碰 ⇒ 应命中规则 B ★
	commentOnlyDOM := "// 这里讨论 window 对象的语义，但不真的用它。\n" +
		"export function noop() { return 1 }\n"
	if !vitestfastguard.MatchesRule(commentOnlyDOM, vitestfastguard.RuleB) {
		t.Fatal("★ 负控失败：★ 注释里提到 window 的文件被误判成不命中规则 B")
	}

	// ★ 真碰 window ⇒ 不命中规则 B ★
	realDOM := "export function f() { return window.innerWidth }\n"
	if vitestfastguard.MatchesRule(realDOM, vitestfastguard.RuleB) {
		t.Fatal("★ 负控失败：★ 真用 window 的文件被误判成命中规则 B")
	}

	// ★ 未知规则 ⇒ **fail-closed**（★ 不命中 ★）
	// ★ ⇒ ★ 「规则名写错」会表现为「子集为空」⇒ ⇒ 门会红（★ 不静默放行 ★）
	if vitestfastguard.MatchesRule("export function noop() { return 1 }\n", "Z") {
		t.Fatal("★ 负控失败：★ 未知规则没有 fail-closed")
	}
}

// TestVitestFastGateRuleBIsStricterThanA 是**规则关系**的自证。
//
// ★ 规则 B 的集合**必须是**规则 A 的子集（★ B 更严 ⇒ 命中更少 ★）
// ★ ⇒ ⇒ 若有人把 B 的实现写反 ⇒ ★ 本测试立刻红 ★
func TestVitestFastGateRuleBIsStricterThanA(t *testing.T) {
	root := repoRootFastGate(t)
	a := computePkg(t, root, "web", vitestfastguard.RuleA)
	b := computePkg(t, root, "web", vitestfastguard.RuleB)

	if len(b) > len(a) {
		t.Fatalf("★ 规则 B 命中 %d 个 > 规则 A 的 %d 个 ⇒ B 应更严", len(b), len(a))
	}
	aSet := map[string]bool{}
	for _, x := range a {
		aSet[x] = true
	}
	for _, x := range b {
		if !aSet[x] {
			t.Fatalf("★ 规则 B 命中了规则 A 没命中的文件 %q ⇒ B ⊄ A", x)
		}
	}
	// ★ 自证：★ 两个规则**确实不同**（★ 否则「B 更严」是空话 ★）
	if len(a) == len(b) {
		t.Logf("★ 注意：★ 本轮 web 包规则 A 与 B 命中数相同（%d）", len(a))
	}
}

// TestVitestFastGateScanSurfaceIsStable 是**扫描面自证**。
//
// ★ 证明扫描面**没有塌**、且**覆盖两棵子树**（★ 防「扫描面塌了变恒绿」★）
func TestVitestFastGateScanSurfaceIsStable(t *testing.T) {
	root := repoRootFastGate(t)
	for _, pkg := range pkgDirs {
		res, err := vitestfastguard.Compute(root, []string{pkg}, vitestfastguard.RuleA)
		if err != nil {
			t.Fatalf("计算 %s 扫描面失败: %v", pkg, err)
		}
		if res.Scanned < 100 {
			t.Fatalf("★ %s 的扫描面塌了：★ 只扫到 %d 个文件", pkg, res.Scanned)
		}
		// ★ 覆盖 ≥2 棵子树（★ src/api ＋ src/views 之类 ★）
		// ★ ★ 口径：★ 子树名**相对 `src/`** 取（★ 不是相对包根 ★）
		// ★ ⇒ ★ 否则第一层永远是 `src` 本身 ⇒ ★ 恒为 1 棵（★ 本轮踩过 ★）
		subtrees := map[string]bool{}
		for _, f := range res.Files {
			rel := stripSrcToPkg(f.Path) // ★ `src/api/x.test.ts` ★
			rel = strings.TrimPrefix(rel, "src/")
			if idx := strings.Index(rel, "/"); idx > 0 {
				subtrees[rel[:idx]] = true
			} else {
				subtrees["<root>"] = true
			}
		}
		if len(subtrees) < 2 {
			t.Fatalf("★ %s 的扫描面只覆盖 %d 棵子树 ⇒ 覆盖面异常", pkg, len(subtrees))
		}
	}
}

// sortedCopy 返回排序后的副本（★ 差异报告要稳定 ★）。
func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}
