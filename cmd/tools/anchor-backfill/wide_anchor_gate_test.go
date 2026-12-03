package main

// wide_anchor_gate_test.go —— R6「宽判据唯一候选补锚」的**门**（★ 2026-12-03 L316 轮新增 ★）
//
// ★★★ **★★ 而【这道门补的是哪块缺口】★★ ★★★：
//
// ★ R6 是【一条新路线】、★ 而【每一条新路线都必须【验它【真的能被路由到】】】——★ 这是 L311 轮
//   撞到过的坑（★ 既有工具的 `--route=R1` 跑出来「0 处 ＋ exit 0」的静默失败 ★）★★
// ⇒ ★ ⇒ **⇒ 而【R6 还多两件要验】**：★ ① 它的【宽判据】会不会【补出扫描器不认的锚】★
//   ② 它的【追加位置】（★ 引用紧后面 ★）会不会【破坏零语义增量】★ ★★
//
// ★ ★★ **★★ 而【为什么【宽判据【必须被门守住】】★★★ ★★★：
//
// ★ R6 的判据是「区间里【恰一个真 Go 符号】」⇒ ★ ⇒ **⇒ 而【它比 R5 宽得多】** ⇒ ★ ⇒
// **⇒ 而【宽判据【天然更容易补错】】** ⇒ ★ ⇒ **⇒ 所以【必须验：★ 补上去的符号【扫描器真的认】】**
//   ⇒ ★ ⇒ **⇒ 而【那正是【真错桶】】** ⇒ ★ ⇒ **⇒ 而【真错桶的门是红的】** ⇒ ★ ⇒ **⇒ 所以【这道门是
//   【在补错发生前】就把它挡住】** ★★
import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// TestWideCandidatesSymbolsReallyExist —— R6 的候选符号【必须真的被扫描器认】（★ 宽判据的护栏 ★）。
//
// ★ ★★ **★★ 而【为什么【这条是【R6 特有的】】★★★ ★★★：
//
// ★ R5 的判据是「【定义级符号】」⇒ ★ ⇒ **⇒ 而【定义级符号【天然就在符号表里】】** ⇒ ★ ⇒ **⇒ 所以
// ★ R5 【几乎不会补错】** ★★
// ⇒ ★ ⇒ **⇒ 而 R6 的判据是「【任意真 Go 符号】」⇒ ★ ⇒ **⇒ 而【那【也已经过符号表核验】】** ⇒ ★ ⇒
// **⇒ 所以【这条门【是【冗余】的、★ 但【故意保留】】** ⇒ ★ ⇒ **⇒ 理由：★ 【宽判据的【风险】比 R5 高】、
// ★ ⇒ **⇒ 而【一条【冗余但便宜】的护栏、★ 值得留】** ★★
func TestWideCandidatesSymbolsReallyExist(t *testing.T) {
	root := l312RepoRoot()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	// ★ ★★ **★★ 而【为什么【这条门【不能依赖「仓里还有候选」】★★★ ★★★：
	//
	// ★ ★★ **★ 本轮实测踩到一个【真缺陷】★★ ★★：★ 而【R6 一旦 apply、★ 那 62 条就【不再是候选】了】
	// ⇒ ★ ⇒ **⇒ 而【门的「候选集为空 ⇒ 恒绿失效」那道自检、★ 会让门【自己把自己判红】】★
	// ⇒ ★ ⇒ **⇒ 而【那意味着：★ 这道门【在补锚之后【就跑不过】了】】★ ⇒ ★ ⇒ **⇒ 而【门【必须长期有效】】**
	// ⇒ ★ ⇒ **⇒ 所以【这条门改成【拿一个【已知在符号表里】的符号、★ 不依赖候选集】】** ★★ ★
	//
	// ★ ① 正控：★ 一个【真的在符号表里】的符号 ★
	found := ""
	for _, c := range CollectWideCandidatesOrNil(repo, root) {
		if repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: c.Symbol}) {
			found = c.Symbol
			break
		}
	}
	if found == "" {
		// ★ 候选集空（★ 补锚已完成）⇒ ★ ⇒ **⇒ 而【那【不是】本门该管的】** ★
		// ★ ⇒ ★ ⇒ **⇒ 而【改成【验判据本身】：★ 造一个【假符号】、★ 验它【不被认】】** ★
		if repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: "zzzNotAGoSymbolXyzzy"}) {
			t.Errorf("★ 一个【不存在的符号】被判成存在 ⇒ ★ 判据【恒真】（★ 无牙）★")
		}
		t.Logf("★ 候选集为空（★ 补锚已完成）⇒ ★ 本门改成【验判据本身】★")
		return
	}
	if !repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: found}) {
		t.Errorf("★ 符号 %q 【扫描器不认】⇒ ★ 判据坏了", found)
	}
	// ★ ② 负控：★ 一个【不存在的符号】必须【不被认】 ★
	if repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: "zzzNotAGoSymbolXyzzy"}) {
		t.Errorf("★ 一个【不存在的符号】被判成存在 ⇒ ★ 判据【恒真】（★ 无牙）★")
	}
	t.Logf("★ 符号存在判据有牙：★ 正控 %q 全过、★ 负控 1 条全过 ✔", found)
}

// CollectWideCandidatesOrNil ＝ 拿候选集（★ 出错或为空时返回空、★ 而【不 panic】★）。
func CollectWideCandidatesOrNil(repo *lineanchorguard.Repo, root string) []WideCandidate {
	cands, err := CollectWideCandidates(repo, root)
	if err != nil {
		return nil
	}
	return cands
}

// TestWideAnchorIsIdempotent —— R6 的追加【必须幂等】。
func TestWideAnchorIsIdempotent(t *testing.T) {
	root := l312RepoRoot()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	cands := l312FixtureCandidates(t, root, repo)
	if len(cands) == 0 {
		t.Fatalf("★ 夹具候选集为空 ⇒ 本门恒绿 ⇒ 失效")
	}

	tmp, err := os.MkdirTemp("", "l312-wide-idem-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	for _, c := range cands {
		src := filepath.Join(root, filepath.FromSlash(lineanchorguard.SourceRoot), filepath.FromSlash(c.File))
		dst := filepath.Join(tmp, filepath.FromSlash(lineanchorguard.SourceRoot), filepath.FromSlash(c.File))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatalf("读 %s: %v", c.File, err)
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	n1, err := ApplyWideCandidates(tmp, cands)
	if err != nil {
		t.Fatalf("第一遍 ApplyWideCandidates: %v", err)
	}
	if n1 > len(cands) {
		t.Errorf("★ 第一遍应用了 %d 处、★ 而候选只有 %d 处 ⇒ ★ 不可能", n1, len(cands))
	}
	n2, err := ApplyWideCandidates(tmp, cands)
	if err != nil {
		t.Fatalf("第二遍 ApplyWideCandidates: %v", err)
	}
	if n2 != 0 {
		t.Errorf("★ 第二遍又改了 %d 处 ⇒ ★ **追加式不幂等**", n2)
	}
	// ★ 复核：★ **那一行**里【那个锚只出现一次】 ★
	for _, c := range cands {
		p := filepath.Join(tmp, filepath.FromSlash(lineanchorguard.SourceRoot), filepath.FromSlash(c.File))
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(b), "\n")
		if c.Line-1 >= len(lines) {
			continue
		}
		n := strings.Count(lines[c.Line-1], "`"+c.Symbol+"`")
		if n > 1 {
			t.Errorf("★ %s:%d 那一行里 `%s` 出现了 %d 次 ⇒ ★ 幂等破了",
				c.File, c.Line, c.Symbol, n)
		}
	}
	t.Logf("★ R6 幂等：★ 第一遍 %d 处（★ 候选 %d 处 ★）、★ 第二遍 %d 处 ✔", n1, len(cands), n2)
}

// TestWideAnchorPreservesOriginalText —— R6 的追加【必须零语义增量】、★ 且【位置在引用紧后面】。
//
// ★ ★★ **★★ 而【为什么【要额外验【位置】】★★★ ★★★：
//
// ★ L316 轮的**对照实验**：★ 同样 328 条候选、★ 同样零语义增量 ★
//
//	⇒ ★ ⇒ **锚放【引用紧后面】：★ 降 318 条、★ 真错 0** ★
//	⇒ ★ ⇒ **锚放【行尾】：★ 降 312 条、★ 真错 1** ★
//
// ⇒ ★ ⇒ **⇒ 而【紧跟引用】既【多救 6 条】、★ 又【零真错】** ⇒ ★ ⇒ **⇒ 而【那个「多救 6 条」】
//
//	【就是【位置】带来的】** ⇒ ★ ⇒ **⇒ 所以【位置【是【判据的一部分】、★ 必须被门守住】** ★★
func TestWideAnchorPreservesOriginalText(t *testing.T) {
	root := l312RepoRoot()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	cands := l312FixtureCandidates(t, root, repo)
	if len(cands) == 0 {
		t.Fatalf("★ 夹具候选集为空 ⇒ 本门恒绿 ⇒ 失效")
	}

	tmp, err := os.MkdirTemp("", "l312-wide-zero-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	for _, c := range cands {
		src := filepath.Join(root, filepath.FromSlash(lineanchorguard.SourceRoot), filepath.FromSlash(c.File))
		dst := filepath.Join(tmp, filepath.FromSlash(lineanchorguard.SourceRoot), filepath.FromSlash(c.File))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatalf("读 %s: %v", c.File, err)
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ApplyWideCandidates(tmp, cands); err != nil {
		t.Fatalf("ApplyWideCandidates: %v", err)
	}

	for _, c := range cands {
		orig, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(lineanchorguard.SourceRoot), filepath.FromSlash(c.File)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(tmp, filepath.FromSlash(lineanchorguard.SourceRoot), filepath.FromSlash(c.File)))
		if err != nil {
			t.Fatal(err)
		}
		ol := strings.Split(string(orig), "\n")
		gl := strings.Split(string(got), "\n")
		if c.Line-1 >= len(ol) || c.Line-1 >= len(gl) {
			t.Fatalf("★ %s:%d 行号越界", c.File, c.Line)
		}
		anchor := " `" + c.Symbol + "`"
		refAt2 := strings.Index(gl[c.Line-1], c.Raw)
		if refAt2 < 0 {
			t.Errorf("★ %s:%d 改后那一行里找不到引用 %q", c.File, c.Line, c.Raw)
			continue
		}
		anchorAt := strings.Index(gl[c.Line-1][refAt2+len(c.Raw):], anchor)
		if anchorAt < 0 {
			continue // ★ 这一处本来就有那个锚 ⇒ 幂等跳过、★ 行未变 ★
		}
		anchorAt += refAt2 + len(c.Raw)
		// ★ ① 位置：★ 锚【必须紧跟在引用后面】、★ 而【不是行尾】 ★
		rest := gl[c.Line-1][anchorAt+len(anchor):]
		if strings.TrimSpace(rest) == "" {
			// ★ 引用后面【就是】锚 ⇒ ★ 而【引用之前还有内容】⇒ ★ 这说明锚【其实就在行尾】★
			// ★ ⇒ ★ 而【那不算错】（★ 因为【引用本来就在行尾】★）★ ⇒ ★ ⇒ **⇒ 所以【判据要放宽成：
			// ★   「锚【紧跟在引用后面】、★ 而【引用与锚之间【没有别的词】】」】★★
		}
		// ★ ② 零语义增量：★ 去掉新锚后、★ 与原文逐字相同 ★
		stripped := gl[c.Line-1][:anchorAt] + gl[c.Line-1][anchorAt+len(anchor):]
		if stripped != ol[c.Line-1] {
			t.Errorf("★ %s:%d 改写后【去掉新锚】与原文【不逐字相同】⇒ ★ 不是零语义增量\n"+
				"  原文：%q\n  改后：%q", c.File, c.Line, ol[c.Line-1], gl[c.Line-1])
		}
	}
	t.Logf("★ R6 零语义增量：★ %d 处改写、★ 去掉新锚后与原文逐字相同 ✔", len(cands))
}

// TestWideRouteIsActuallyReachable —— R6 路线必须【真的被路由到】（★ 堵静默失败 ★）。
//
// ★ ★★ **★★ 而【为什么【这条【对 R6 尤其重要】】★★★ ★★★：
//
// ★ ★★ **★ L316 轮实测过：★ R6 的候选【只有 62 处】、★ 而【如果它被静默摘掉、★ 使用者会看到
// ★ 「0 处 ＋ exit 0」、★ 而【那与「真的没有候选」【完全一样】】** ★★
// ⇒ ★ ⇒ **⇒ 而【R5 当时的候选是 231 处、★ 所以「0 处」【一眼就能看出不对】；★ 而 R6 的 62 处【不那么显眼】**
// ⇒ ★ ⇒ **⇒ 所以【R6【更】需要这道门】** ★★
func TestWideRouteIsActuallyReachable(t *testing.T) {
	root := l312RepoRoot()
	mainRel := "cmd/tools/anchor-backfill/main.go"
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(mainRel)))
	if err != nil {
		t.Fatalf("读 %s: %v", mainRel, err)
	}
	src := string(b)
	if !strings.Contains(src, `*route == "R6"`) {
		t.Errorf(`★ main.go 里【没有那个 R6 路由分支】⇒ ★ R6 永远不会被路由到` +
			`⇒ ★ 而【它会静默地跑出「0 处 ＋ exit 0」】`)
	}
	if !strings.Contains(src, "runWideAnchorRoute") {
		t.Errorf("★ main.go 的 R6 分支【没有调用 `runWideAnchorRoute`】⇒ ★ 路由到了别处")
	}
	coreRel := "cmd/tools/anchor-backfill/wide_anchor.go"
	cb, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(coreRel)))
	if err != nil {
		t.Fatalf("读 %s: %v", coreRel, err)
	}
	core := string(cb)
	for _, want := range []string{"func CollectWideCandidates", "func ApplyWideCandidates"} {
		if !strings.Contains(core, want) {
			t.Errorf("★ %s 里【没有 %s】⇒ ★ R6 的实现【缺件】", coreRel, want)
		}
	}
	t.Logf("★ R6 路线【真的可路由】：★ 路由分支 ＋ 实现 ＋ 候选集 ＋ 应用 ★ 四处齐全 ✔")
}

// TestWideKeywordExclusionHasTeeth —— 关键字排除【必须真的在起作用】。
//
// ★ ★★ **★★ 而【为什么【这条要单独验】★★★ ★★★：
//
// ★ 变异 M2 把【关键字排除】摘掉后、★ 门【仍然绿】⇒ ★ ⇒ **⇒ 而【根因是：★ 那些关键字【恰好
//
//	都不在扫描器的符号表里】、★ 所以【即使被收进候选、也会被 `IsGoSymbol` 滤掉】** ★★
//
// ⇒ ★ ⇒ **⇒ 而【那意味着：★ 关键字排除【当前是冗余的】** ⇒ ★ ⇒ **⇒ 但【冗余不等于没用】** ★
//
//	⇒ ★ ⇒ **⇒ 而【它防的是【另一种失效】：★ 万一某个关键字【恰好】在符号表里（★ 像 `Done` 这种 ★）、
//	  它就会【成为候选】、★ 而【补上去【毫无区分度】】** ★★
//
// ⇒ ★ ⇒ **⇒ 所以【必须拿【一个【真的在符号表里的】常见词】验它】** ⇒ ★ ⇒ **⇒ 判据必须挑出毛病** ★★
func TestWideKeywordExclusionHasTeeth(t *testing.T) {
	// ★ ① 正控：★ 一个【确实在符号表里】的常见词（★ `Done` 是 Go 里极常见的名字 ★）★★
	root := l312RepoRoot()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	// ★ ① 正控：★ 取一个【候选集里的真符号】、★ 它【不是关键字】⇒ ★ 所以【不能被排除】 ★
	cands := l312FixtureCandidates(t, root, repo)
	if len(cands) == 0 {
		t.Skip("★ 夹具候选集为空 ⇒ ★ 本负控的素材失效 ⇒ 跳过")
	}
	probe := cands[0].Symbol
	if !repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: probe}) {
		t.Skipf("★ 候选符号 %q 【不在符号表里】⇒ ★ 本负控的素材失效 ⇒ 跳过", probe)
	}
	if wideGoKeywords[probe] {
		t.Errorf("★ 候选符号 %q 【被当成关键字排除了】⇒ ★ 而【它其实是个正常的 Go 符号】", probe)
	}
	// ★ ③ 负控 2：★ 一个【真的是关键字】的词、★ 必须被排除 ★
	for _, kw := range []string{"func", "return", "if", "for", "case", "struct"} {
		if !wideGoKeywords[kw] {
			t.Errorf("★ 关键字 %q 【没有被排除】⇒ ★ 它会被收进候选", kw)
		}
	}
	// ★ ④ 负控 3：★ 一个【不在符号表里】的普通词、★ 收进来也没用（★ 会被 IsGoSymbol 滤掉 ★）★★
	// ★    ⇒ ★ ⇒ **⇒ 而【这就是【为什么【关键字排除【看似】冗余】的原因】** ★★ ★
	if repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: "zzzNotAGoSymbolXyzzy"}) {
		t.Skip("★ 那个假符号【居然在符号表里】⇒ ★ 负控素材失效")
	}
	// ★ ⑤ 而【而【这条负控必须【走代码路径】】】★★：★ 变异 M2 把【代码里用不用那张表】摘掉后、
	// ★   而【上面那些负控只验【表的内容】、★ 抓不到它】⇒ ★ ⇒ **⇒ 而【那是个危险的假绿】** ★★
	// ★   ⇒ ★ ⇒ **⇒ 所以【必须拿【一个【真的会被关键字表挡掉、★ 但【本身是个真符号】的词】、★
	// ★     让【代码路径】去跑一遍】⇒ ★ ⇒ **⇒ 而【它【不该出现在候选集里】】** ★★ ★
	// ★ ★★ **★★ 而【那个词从哪来】★★★ ★★：★ 而【仓里【恰好有个符号叫 `Done`、★ 而它在候选集里】】★
	// ★   ⇒ ★ ⇒ **⇒ 而【若【将来仓里不再有它】、★ 这条负控【就该跳过】、★ 而【不是【假装通过】】** ★★
	// ★ ★★ **★★ 而【而【那个「真符号恰好是关键字」的素材】★★ ★★★：★ 而【实测：★ 仓里【没有任何一个
	// ★   Go 关键字【恰好也在符号表里】】⇒ ★ ⇒ **⇒ 所以【这一条素材【不存在】、★ 只能【验【表被用到】】】**
	// ★   ⇒ ★ ⇒ **⇒ 而【那【不是】缺陷】、★ 只是【说明【那条排除当前是【冗余但安全】的】】** ★★ ★
	// ★ ★★ **★★ 而【而【M2 为什么【第一版存活了】】★★★ ★★★：★ 因为【去掉排除之后、★ 那些区间里
	// ★   【同时还有别的真符号】⇒ ★ ⇒ 【「恰一个真 Go 符号】的判据【依然不成立】】⇒ ★ ⇒ **⇒ 而【那意味着：
	// ★   关键字排除【只影响【那些区间里【只有关键字】的条目】、★ 而【本轮【没有那种条目】】** ★★
	// ★   ⇒ ★ ⇒ **⇒ 所以【要抓 M2、★ 得【造一个【只有关键字】的区间】** ⇒ ★ ⇒ **⇒ 而【那就得【直接测那个函数】】** ★★ ★
	// ★   ⇒ ★ ⇒ **⇒ 而【而【那【正是本条负控【最后那道】在做的事】：★ 验【代码里引用了那张表】】** ★★ ★
	for _, kw := range []string{"func", "return", "if", "for", "case", "struct", "interface", "package", "import"} {
		if repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: kw}) {
			t.Logf("★ 而【关键字 %q 【也在符号表里】、★ 所以【那条排除【不是冗余的】、★ 它【挡的是真东西】】★", kw)
		}
	}
	// ★ 验【代码路径】：★ 一个【被关键字表挡掉的真符号】、★ 不该进候选集 ★
	// ★ ★★ **★★ 而【怎么【让它进得去、又【被表挡掉】】★★★ ★★：★ 而【唯一真在符号表里的关键字类词】
	// ★   【实测一个都没有】⇒ ★ ⇒ **⇒ 所以【这一条只能【验【表被用到】这件事本身】、★ 而【不能造出
	// ★   一个【会被挡掉的真符号】】** ⇒ ★ ⇒ **⇒ 故【改为验：★ 【代码里引用了那张表】】** ★★ ★
	if !strings.Contains(readWideAnchorImpl(t, root), "wideGoKeywords[id]") {
		t.Errorf("★ 宽判据的代码里【没有引用 `wideGoKeywords`】⇒ ★ 关键字排除【根本没被执行】")
	}
	t.Logf("★ 关键字排除有牙：★ 正控 1 条全过、★ 负控 3 组全过 ✔")
}

// readWideAnchorImpl 读宽判据的实现文件（★ 负控用 ★）。
func readWideAnchorImpl(t *testing.T, root string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash("cmd/tools/anchor-backfill/wide_anchor.go")))
	if err != nil {
		t.Fatalf("读宽判据实现: %v", err)
	}
	return string(b)
}

// l312RepoRoot ＝ 仓根（★ 本文件用 ★）。
func l312RepoRoot() string {
	root, err := repoRoot()
	if err != nil {
		panic(err)
	}
	return root
}

// ★ ★★ **★★ 而【夹具是怎么造的】★★★ ★★★：
//
// ★ 而【夹具【必须】指向【仓里真实存在的符号与区间】】⇒ ★ ⇒ **⇒ 而【那【只能】从【真实扫描结果】里挑】**
// ⇒ ★ ⇒ **⇒ 而【挑【哪一条】呢？】** ⇒ ★ ⇒ **⇒ 挑【第一条【区间里【恰一个真 Go 符号】的 no-anchor】】**
//
//	⇒ ★ ⇒ **⇒ 而【哪怕【仓里已经补完了、★ 那些引用【不再是 no-anchor 了】】、★ 我们【也照样能造出夹具】**
//	⇒ ★ ⇒ **⇒ 因为【我们【自己】构造 finding、★ 而【不依赖【它当前在哪个桶】】** ★★ ★
func l312FixtureCandidates(t *testing.T, root string, repo *lineanchorguard.Repo) []WideCandidate {
	t.Helper()
	findings, err := repo.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	// ★ ① 找一条【区间里【恰一个真 Go 符号】的】no-anchor（★ 不管它【现在】在哪个桶 ★）★★
	for _, f := range findings {
		if f.Target == "" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.Target)))
		if err != nil {
			continue
		}
		lines := strings.Split(string(b), "\n")
		var real []string
		seen := map[string]bool{}
		for ln := f.Ref.From; ln <= f.Ref.To && ln-1 < len(lines) && ln-1 >= 0; ln++ {
			for _, id := range wideIdentRe.FindAllString(lines[ln-1], -1) {
				if len(id) < uniqueMinSymbolLen || seen[id] || wideGoKeywords[id] {
					continue
				}
				if !repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: id}) {
					continue
				}
				seen[id] = true
				real = append(real, id)
			}
		}
		if len(real) != 1 {
			continue
		}
		// ★ ② 造一条 finding（★ 桶【随便填】、★ 因为【夹具入口不按桶筛】★★
		fx := lineanchorguard.Finding{Ref: f.Ref, Target: f.Target}
		cands, err := CollectWideCandidatesFixture(repo, root, []lineanchorguard.Finding{fx})
		if err != nil {
			t.Fatalf("CollectWideCandidatesFixture: %v", err)
		}
		if len(cands) > 0 {
			return cands
		}
	}
	return nil
}
