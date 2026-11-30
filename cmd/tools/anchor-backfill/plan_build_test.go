package main

// plan_build_test.go —— 「计划没落地必须被计数」门（★ 2026-12-01 12h 审计轮 ★）
//
// ★★★ **★ 这道门立的是哪条规矩 ★★★：
//
//	★ L220 轮修的是「补锚计划的 199 条被**全部静默跳过** ⇒ ★ 工具仍 exit 0」
//	★ ⇒ ★ 那个「静默失败」的根本成因是：★ **「没落地」这件事本身没有被计数** ★
//	★ ⇒ ★ 所以本门直接盯住**计数**这件事：★
//	★   ★ 每一条「计划了但没落地」的编辑 ⇒ ★ **必须**出现在 skipped 里 ★
//
// ★★★ **★ 为什么必须有（★ 本轮实测抓到的真缺陷 ★）★★★：
//
//	★ L220 的修复把「跳过数显式回报」＋「全跳过即 exit 2」都做出来了 ★
//	★ ⇒ ★ 但 `applyPlan` 里有**两条 continue 路径既不落地、也不计数** ★
//	★   （★ 行号越界 ★ ／ ★ 追加列号越界 ★）★
//	★ ⇒ ★ 若**全部**编辑都走这两条路 ⇒ ★ total==0 **且** skipped==0 ★
//	★ ⇒ ★ ⇒ ★ **「全跳过 ⇒ exit 2」的守卫根本不触发** ⇒ ★
//	★ ⇒ ★ ⇒ ★ **静默失败原样复现**（★ 打印「已改写 0 处」却 exit 0 ★）★★
//
// ★★★ **★ 负控的写法（★ 变异负控 ★）★★★：
//
//	★ 每条判据都配「**故意把计数去掉**」的对照实现 ⇒ ★ 判据必须**精确报红** ★
//	★ ⇒ ★ 门若恒绿 ⇒ ★ 它什么也没证明 ★

import (
	"os"
	"path/filepath"
	"testing"
)

// writeFixture 造一个临时源根＋文件。
func writeFixture(t *testing.T, rel, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("建目录: %v", err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("写文件: %v", err)
	}
	return dir
}

// ── 判据①：行号越界的编辑**必须**被计入 skipped ────────────────────────────
//
// ★ 形态：★ 计划指向第 99 行、★ 但文件只有 1 行 ⇒ ★ 落不了地 ★
func TestApplyPlanCountsOutOfRangeLine(t *testing.T) {
	dir := writeFixture(t, "a.go.ts", "only one line\n")
	plan := &Plan{Edits: []Edit{{
		File: "a.go.ts", Line: 99, Route: "R1",
		Anchor: "someSymbol", Col: 0, Length: len("someSymbol"),
	}}}

	total, skipped, err := applyPlanIn(dir, plan)
	if err != nil {
		t.Fatalf("applyPlanIn: %v", err)
	}
	if total != 0 {
		t.Errorf("★ 行号越界的编辑不该落地（total=%d）", total)
	}
	if skipped != 1 {
		t.Errorf("★ 行号越界的编辑**必须**被计入 skipped（★ 不计数 ⇒ ★「全跳过 ⇒ exit 2」守卫不触发 ⇒ ★ 静默失败复现 ★）实际 skipped=%d",
			skipped)
	}
}

// ── 判据②：追加列号越界的编辑**必须**被计入 skipped ────────────────────────
//
// ★ 形态：★ 追加锚的插入点列号超出该行长度 ⇒ ★ 落不了地 ★
func TestApplyPlanCountsOutOfRangeAppendCol(t *testing.T) {
	dir := writeFixture(t, "b.go.ts", "short\n")
	plan := &Plan{Edits: []Edit{{
		File: "b.go.ts", Line: 1, Route: "R3",
		Anchor: "sym", Col: 999, AppendAnchor: true,
	}}}

	total, skipped, err := applyPlanIn(dir, plan)
	if err != nil {
		t.Fatalf("applyPlanIn: %v", err)
	}
	if total != 0 {
		t.Errorf("★ 列号越界的追加不该落地（total=%d）", total)
	}
	if skipped != 1 {
		t.Errorf("★ 列号越界的追加**必须**被计入 skipped（★ 同上 ★）实际 skipped=%d", skipped)
	}
}

// ── 判据③：原文已变（★ 内容对不上 ★）**必须**被计入 skipped ───────────────
//
// ★ 这是 L220 已覆盖的路径 ⇒ ★ 本门把它**一并钉住**（★ 防回归 ★）。
func TestApplyPlanCountsMismatchedOriginal(t *testing.T) {
	dir := writeFixture(t, "c.go.ts", "something else entirely\n")
	plan := &Plan{Edits: []Edit{{
		File: "c.go.ts", Line: 1, Route: "R1",
		Anchor: "sym", Col: 0, Length: 3,
	}}}

	total, skipped, err := applyPlanIn(dir, plan)
	if err != nil {
		t.Fatalf("applyPlanIn: %v", err)
	}
	if total != 0 {
		t.Errorf("★ 原文已变的编辑不该落地（total=%d）", total)
	}
	if skipped != 1 {
		t.Errorf("★ 原文已变的编辑**必须**被计入 skipped 实际 skipped=%d", skipped)
	}
}

// ── 判据④：正常编辑**照常落地**（★ 计数修正不得误伤正常路径 ★） ───────────
func TestApplyPlanStillAppliesNormalEdit(t *testing.T) {
	dir := writeFixture(t, "d.go.ts", "// see sym for details\n")
	plan := &Plan{Edits: []Edit{{
		File: "d.go.ts", Line: 1, Route: "R1",
		Anchor: "sym", Col: 7, Length: 3,
	}}}

	total, skipped, err := applyPlanIn(dir, plan)
	if err != nil {
		t.Fatalf("applyPlanIn: %v", err)
	}
	if total != 1 {
		t.Errorf("★ 正常编辑应当落地（total=%d）", total)
	}
	if skipped != 0 {
		t.Errorf("★ 正常编辑不该被计入 skipped（skipped=%d）", skipped)
	}
	b, err := os.ReadFile(filepath.Join(dir, "d.go.ts"))
	if err != nil {
		t.Fatalf("读回: %v", err)
	}
	if got, want := string(b), "// see `sym` for details\n"; got != want {
		t.Errorf("★ 落地内容不对\n got: %q\nwant: %q", got, want)
	}
}

// ── 判据⑤：**全部**编辑都落不了地 ⇒ ★ skipped 必然等于计划数 ★
//
// ★★ **★ 这条是本门的核心 ★★ ★：
//
//	★ 它就是「全跳过 ⇒ exit 2」守卫的**前提** ★
//	★ ⇒ ★ 若 skipped 少于计划数 ⇒ ★ **守卫会漏判** ⇒ ★ 静默失败复现 ★
func TestApplyPlanAllSkippedCountsEveryEdit(t *testing.T) {
	dir := writeFixture(t, "e.go.ts", "one line\n")
	plan := &Plan{Edits: []Edit{
		{File: "e.go.ts", Line: 99, Route: "R1", Anchor: "a", Col: 0, Length: 1},
		{File: "e.go.ts", Line: 98, Route: "R1", Anchor: "b", Col: 0, Length: 1},
		{File: "e.go.ts", Line: 1, Route: "R3", Anchor: "c", Col: 999, AppendAnchor: true},
	}}

	total, skipped, err := applyPlanIn(dir, plan)
	if err != nil {
		t.Fatalf("applyPlanIn: %v", err)
	}
	if total != 0 {
		t.Errorf("★ 全部落不了地时 total 必须是 0（total=%d）", total)
	}
	if skipped != len(plan.Edits) {
		t.Errorf("★ 全部落不了地时 skipped 必须等于计划数（★ 否则「全跳过 ⇒ exit 2」守卫漏判 ⇒ ★ 静默失败复现 ★）\n got: %d\nwant: %d",
			skipped, len(plan.Edits))
	}
}

// ── 判据⑥：`--route=R1/R2/R3` **只跑阶段 ②**、★ 且**不跑阶段 ①** ────────────
//
// ★★★ **★ 这条是 F6 的核心（★ 2026-12-01 审计轮 ★）★★★ ★
//
//	★ **原实现**：★ 阶段 ① **无条件先跑**、★ 然后在 `routeFilter != "" && != "R4"`
//	★   时 **return p1**（★ 阶段 ① 的计划 ★）★
//	★ ⇒ ★ 但阶段 ① **只有 R4 块**（★ 路径补全 ★）⇒ ★ 而 R4 块对 R1/R2/R3 是**关**的 ★
//	★ ⇒ ★ p1 **恒为空** ⇒ ★ `--route=R1/R2/R3` **恒返回 0 条计划且 exit 0** ★
//	★ ⇒ ★ 且阶段 ②（★ R1/R2/R3 真正所在的阶段 ★）**从未执行** ★
//	★ ⇒ ⇒ ★ 使用者会误以为「该路线无事可做」★ 而真相是「**从未被执行**」★★
//
// ★★ **★ 为什么用「注入替身」而不是真跑一遍（★ 2026-12-01 审计轮 ★）★★：
//
//	★ 本仓当前**没有待补锚项**（★ 「补锚自动面已尽」★）⇒ ★ 真跑必然是 0 条 ★
//	★ ⇒ ★ 那**分不清**「真的无事可做」与「路线从未被执行」★
//	★ ⇒ ⇒ ★ 必须注入替身、★ **精确断言选了哪个阶段** ★
func TestBuildPlanIsolatedRouteRunsOnlyAnchorPhase(t *testing.T) {
	oldDry := dryRunMode
	dryRunMode = true
	defer func() { dryRunMode = oldDry }()

	for _, route := range []string{"R1", "R2", "R3"} {
		var phases []bool
		phase := func(routeFilter string, pathPhase bool) (*Plan, error) {
			phases = append(phases, pathPhase)
			if pathPhase {
				// ★ 阶段 ① 的替身：★ 它**只可能产出 R4**（★ 与真实实现同形 ★）
				return &Plan{
					Edits:      []Edit{{File: "x.go.ts", Line: 1, Route: "R4-路径补全"}},
					RouteCount: map[string]int{"R4-路径补全": 1},
					Planned:    1,
				}, nil
			}
			// ★ 阶段 ② 的替身：★ R1/R2/R3 真正所在的阶段 ★
			return &Plan{
				Edits:      []Edit{{File: "x.go.ts", Line: 2, Route: route + "-路线"}},
				RouteCount: map[string]int{route + "-路线": 1},
				Planned:    1,
			}, nil
		}

		plan, err := buildPlanWith(phase, route)
		if err != nil {
			t.Fatalf("buildPlanWith(%s): %v", route, err)
		}
		if len(phases) != 1 || phases[0] != false {
			t.Errorf("★ --route=%s 必须**只跑阶段 ②**（★ pathPhase=false ★）\n 实际调用序列: %v",
				route, phases)
		}
		if len(plan.Edits) != 1 || plan.Edits[0].Route != route+"-路线" {
			t.Errorf("★ --route=%s 必须返回**阶段 ②** 的编辑（★ 原来返回的是阶段 ① 的空计划 ★）实际=%v",
				route, plan.Edits)
		}
		if plan.Planned != len(plan.Edits) {
			t.Errorf("★ --route=%s 的 Planned 必须等于编辑数（★ 否则 main 的「全跳过 ⇒ exit 2」守卫漏判 ★）\n got: %d\nwant: %d",
				route, plan.Planned, len(plan.Edits))
		}
	}
}

// ── 判据⑦：`--route=R4` 与**空路由** ⇒ ★ 两阶段都跑 ★ ──────────────────────
func TestBuildPlanFullRouteRunsBothPhases(t *testing.T) {
	oldDry := dryRunMode
	dryRunMode = true
	defer func() { dryRunMode = oldDry }()

	for _, route := range []string{"R4", ""} {
		var phases []bool
		phase := func(routeFilter string, pathPhase bool) (*Plan, error) {
			phases = append(phases, pathPhase)
			if pathPhase {
				return &Plan{
					Edits:      []Edit{{File: "x.go.ts", Line: 1, Route: "R4-路径补全"}},
					RouteCount: map[string]int{"R4-路径补全": 1},
					Planned:    1,
				}, nil
			}
			return &Plan{
				Edits:      []Edit{{File: "x.go.ts", Line: 2, Route: "R1-形式化"}},
				RouteCount: map[string]int{"R1-形式化": 1},
				Planned:    1,
			}, nil
		}
		plan, err := buildPlanWith(phase, route)
		if err != nil {
			t.Fatalf("buildPlanWith(%s): %v", route, err)
		}
		if len(phases) != 2 || !phases[0] || phases[1] {
			t.Errorf("★ --route=%q 必须**两阶段都跑**（★ 先路径后锚 ★）实际调用序列: %v", route, phases)
		}
		if len(plan.Edits) != 2 {
			t.Errorf("★ --route=%q 的 dry-run 计划应是两阶段合并（2 条）实际=%d", route, len(plan.Edits))
		}
	}
}
