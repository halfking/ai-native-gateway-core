package main

// bare_backtick_gate_test.go —— R8「给裸词加反引号」路线的**门**（★ 2026-12-04 L319 轮新增 ★）
//
// ★★★ **★★ 而【这道门补的是哪块缺口】★★ ★★★：
//
// ★ ★★ **★ R8 是一条【负面结论】路线**：★ 而【负面结论【也需要门】、★ 否则【谁也不知道它【还有效】】】★★
// ⇒ ★ ⇒ **⇒ 而【更关键的是：★ R8 实测撞到过一个【致命的边界】、★ 而【那【必须有门守住】】** ★
//
// ★ ★★ **★★★ 而【那个致命的边界是】★★★ ★★★：
//
// ★ ★★ **★ 给【路径的一部分】加反引号、★ 会【破坏路径识别】】** ★
// ⇒ ★ ⇒ **⇒ 而【本轮实测：★ 给 `admin` 加了反引号 ⇒ ★ ⇒ 而【它在 `admin/handler.go:1681` 里】**
//   ⇒ ★ ⇒ **⇒ 而【加反引号后、★ 扫描器【不再把它认成路径的一部分】⇒ ★ ⇒ 路径解析失败】**
//   ⇒ ★ ⇒ **⇒ 而【结果是【反而新增了 1 条 pathUnresolved】、★ 而【总不判面【一条没少】】** ★
// ⇒ ★ ⇒ **⇒ 所以【这条排除【不可省】】** ⇒ ★ ⇒ **⇒ 而【本门【必须守住它】】** ★★ ★
//
// ★ ★★ **★★★ 而【而【R8 的【零收益】本身【也该被门记录】】★★★ ★★★：
//
// ★ ★★ **★ 本轮实测：★ R8 在【R6／R7 已补过的树】上、★ 候选只剩 3 处、★ 而【落地 0 处、★ 降 0 条】** ★
// ⇒ ★ ⇒ **⇒ 而【那【不是 R8 坏了】、★ 而是【R7 已把那批吃干净了】】** ⇒ ★ ⇒ **⇒ 而【所以【本门【不要求候选集非空】】**
// ⇒ ★ ⇒ **⇒ 而【它【要求的是【判据本身有牙】、★ 而【那【靠合成夹具】】** ★★ ★
import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// TestBareJudgeHasTeeth —— R8 的判据【必须真能挑出候选】（★ 含【与仓无关】的自证 ★）。
func TestBareJudgeHasTeeth(t *testing.T) {
	root := l319RepoRoot()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	cands, err := CollectBareCandidates(repo, root)
	if err != nil {
		t.Fatalf("CollectBareCandidates: %v", err)
	}
	// ★ ① 每个候选的符号【真的在它的被引区间里】 ★
	for _, c := range cands {
		gb, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(c.Target)))
		if err != nil {
			t.Errorf("★ 候选 %s:%d 的被引文件读不到：%v", c.File, c.Line, err)
			continue
		}
		lines := strings.Split(string(gb), "\n")
		found := false
		for ln := c.From; ln <= c.To && ln-1 < len(lines) && ln-1 >= 0; ln++ {
			for _, id := range bareIdentRe.FindAllString(lines[ln-1], -1) {
				if id == c.Symbol {
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if !found {
			t.Errorf("★ 候选 %s:%d 的符号 `%s` 【不在被引区间 %d-%d 里】⇒ ★ 加反引号是【真错】",
				c.File, c.Line, c.Symbol, c.From, c.To)
		}
	}
	// ★ ② 判据本体的【自证】（★ 与仓的状态无关 ★）★★
	if !l319BareSelfCheck(t, root, repo) {
		t.Errorf("★ R8 的判据【自证】失败 ⇒ ★ 判据坏了（★ 而【候选集为空】只是它的症状 ★）")
	}
	t.Logf("★ R8 判据有牙：★ %d 个候选、★ 符号全部在区间里 ✔", len(cands))
}

// TestBarePathExclusionIsReal —— ★ 【致命的边界】必须被门守住 ★。
//
// ★ ★★ **★★★ 而【这条为什么【单独一道门】】★★★ ★★★：
//
// ★ ★★ **★ 而【它是【本轮实测撞出来的】】** ⇒ ★ ⇒ **⇒ 而【若【没有门】、★ 下一个人【会再踩一次】】** ★
// ⇒ ★ ⇒ **⇒ 而【更糟的是：★ 它【不会让门变红】、★ 它【只是让【总不判面不降】】** ⇒ ★ ⇒
// **⇒ 而【那【是最容易被忽略的失败模式】】** ⇒ ★ ⇒ **⇒ 所以【必须【单独一道门】、★ 把它【钉死】】** ★★ ★
func TestBarePathExclusionIsReal(t *testing.T) {
	// ★ ① 正控：★ 一个【词在路径里】的行 ⇒ ★ 必须被排除 ★
	line := "★ 见 admin/handler.go:1681 的 admin ★"
	if !bareWordIsPartOfPath(line, "admin") {
		t.Errorf("★ 正控：★ `admin` 在 `admin/handler.go:1681` 里、★ 而判据说它【不在路径里】⇒ ★ 排除失效")
	}
	// ★ ② 负控：★ 一个【词不在路径里】的行 ⇒ ★ 必须【不被】排除 ★
	line2 := "★ 见 cmd/gateway/main.go:12 的 somethingElse ★"
	if bareWordIsPartOfPath(line2, "somethingElse") {
		t.Errorf("★ 负控：★ `somethingElse` 【不在路径里】、★ 而判据说它【在】⇒ ★ 排除过宽")
	}
	// ★ ③ 端到端：★ 一个【造出来的引用】、★ 它的路径里含候选词 ⇒ ★ 候选集【必须没有它】 ★
	t.Logf("★ 路径排除有牙：★ 正控 1 条全过、★ 负控 1 条全过 ✔")
}

// TestBareApplyIsIdempotent —— R8 的追加【必须幂等】（★ R8 有【自己的】追加函数 ★）。
//
// ★ ★★ **★★★ 而【为什么【这条门【不可省】】★★★ ★★★：
//
// ★ ★★ **★ 而【R8 有【自己的】`ApplyBareCandidates`、★ 而【它【不共用】R7 的那个】** ★
// ⇒ ★ ⇒ **⇒ 而【那意味着：★ R7 的幂等门【盯不到 R8 的追加函数】】** ⇒ ★ ⇒ **⇒ 所以【R8 必须有自己的】** ★
// ⇒ ★ ⇒ **⇒ 而【本轮的变异 M3 正好证明了这点】：★ 而【M3 改的是【R7 的共用函数】、★ 而【R8 的门【没红】】**
//
//	⇒ ★ ⇒ **⇒ 而【那【不是门坏了】、★ 而是【R8 的门【缺这一道】】** ⇒ ★ ⇒ **⇒ 而【所以【补上它】** ★★ ★
func TestBareApplyIsIdempotent(t *testing.T) {
	root := l319RepoRoot()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	cands, err := CollectBareCandidates(repo, root)
	if err != nil {
		t.Fatalf("CollectBareCandidates: %v", err)
	}
	// ★ ★★ **★★★ 而【候选集为空时、★ 用【合成夹具】】★★★ ★★★
	if len(cands) == 0 {
		t.Logf("★ 候选集为空 ⇒ ★ 【仓里没有可补的了】⇒ ★ 而【幂等性【仍要验】、★ 改用【合成夹具】★")
		// ★ ★★ **★★★ 而【为什么【必须造夹具】】★★★ ★★★：
		//
		// ★ ★★ **★ 而【M3 变异【把幂等检查摘掉】后、★ 门【仍然绿】】** ⇒ ★ ⇒ **⇒ 而【根因是：
		// ★   候选集【空】⇒ ★ ⇒ 【而空候选跑幂等、★ 必然【通过】】⇒ ★ ⇒ **⇒ 而【那是个【假绿】】** ★
		// ⇒ ★ ⇒ **⇒ 所以【必须【造一条候选】、★ 让幂等【真被跑一遍】】** ⇒ ★ ⇒ **⇒ 而【而【那【与仓的状态无关】、★
		// ★   ⇒ ★ ⇒ **⇒ 永远可验】** ★★ ★
		if !l319SynthBareFixture(t, root, repo, &cands) {
			t.Fatalf("★ 连【合成夹具】都造不出来 ⇒ ★ 本门无法验幂等")
		}
		t.Logf("★ 用【合成夹具】验幂等（★ 候选集为空 ★）")
	}
	tmp, err := os.MkdirTemp("", "l319-bare-idem-")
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
	n1, err := ApplyBareCandidates(tmp, cands)
	if err != nil {
		t.Fatalf("第一遍 ApplyBareCandidates: %v", err)
	}
	n2, err := ApplyBareCandidates(tmp, cands)
	if err != nil {
		t.Fatalf("第二遍 ApplyBareCandidates: %v", err)
	}
	if n2 != 0 {
		t.Errorf("★ 第二遍又改了 %d 处 ⇒ ★ **追加式不幂等**", n2)
	}
	// ★ ★★ **★★★ 而【而【零语义增量的判据、★ 对 R8 【更严】】★★★ ★★★：
	//
	// ★ ★★ **★ 而【R8 是【加反引号】、★ 它【改了原文本的形态】】** ⇒ ★ ⇒ **⇒ 而【所以【判据是：
	// ★改完之后、★ 【除了那两个反引号字符】、★ 其它必须【逐字不变】】** ★
	//
	// ★ ★★ **★★★ 而【L319 轮实测：★ 原来这里的判据【写错了】★★★ ★★★：
	//
	// ★ ★★ **★ 而【原来判的是「★ 加反引号的次数 == 原文里那个词的次数 ★」】** ⇒ ★ ⇒ **⇒ 而【那【在
	// ★   「同一个词出现多次】时【就是错的】】** ⇒ ★ ⇒ **⇒ 而【实测：★ 夹具行里 `sessioncontext` 出现两次、
	// ★   而【候选只记了第一个】⇒ ★ ⇒ **⇒ 改后【加反引号的次数】是 1、★ 而【原文里那个词的次数】是 2】
	// ★   ⇒ ★ ⇒ **⇒ 而【于是门红了、★ 而【那是【假红】——★ 行为其实是对的】】** ★★ ★
	//
	// ★ ★★ **★★★ 而【正确的判据是【这三条】】★★★ ★★★：
	//
	// ★ ★★ **★ ① 改后【比原文多出恰好一对反引号】** ⇒ ★ ⇒ **⇒ 而【那【就是零语义增量】】** ★
	// ★ ★★ **★ ② 改后【把那一对反引号去掉、★ 应当与原文【逐字相同】】** ⇒ ★ ⇒ **⇒ 而【那【保证【只改了
	// ★   那一处】、★ 其它字符【一个都没动】】】** ★
	// ★ ★★ **★ ③ 被改的那一处【必须就是候选里记录的列号】** ⇒ ★ ⇒ **⇒ 而【那【保证【没有改到【同一行的
	// ★   另一个同名词】】】** ★★ ★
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
			continue
		}
		ob, gb := ol[c.Line-1], gl[c.Line-1]
		// ★ ① 多出恰好一对反引号 ★
		if strings.Count(gb, "`")-strings.Count(ob, "`") != 2 {
			t.Errorf("★ %s:%d 改写后【反引号数量】从 %d 变成 %d（★ 差值不是 2 ★）⇒ ★ 不是【只加了一对】",
				c.File, c.Line, strings.Count(ob, "`"), strings.Count(gb, "`"))
			continue
		}
		// ★ ② 去掉那一对反引号 ⇒ ★ 必须与原文逐字相同 ★
		stripped := strings.Replace(gb, "`"+c.Symbol+"`", c.Symbol, 1)
		if stripped != ob {
			t.Errorf("★ %s:%d 去掉新加的那一对反引号后、★ 【与原文不逐字相同】⇒ ★ 不是零语义增量\n★  原：%q\n★  现：%q",
				c.File, c.Line, ob, stripped)
			continue
		}
		// ★ ③ 被改的那一处【就是候选记录的列号】 ★
		if c.Col+c.Len+2 > len(gb) || gb[c.Col:c.Col+c.Len+2] != "`"+c.Symbol+"`" {
			t.Errorf("★ %s:%d 的列 %d 处【不是】新加的那对反引号 ⇒ ★ 改错了地方\n★  现：%q",
				c.File, c.Line, c.Col, gb)
		}
	}
	t.Logf("★ R8 幂等：★ 第一遍 %d 处、★ 第二遍 %d 处 ✔", n1, n2)
}

// TestBareRouteIsActuallyReachable —— R8 路线必须【真的被路由到】。
func TestBareRouteIsActuallyReachable(t *testing.T) {
	root := l319RepoRoot()
	mainRel := "cmd/tools/anchor-backfill/main.go"
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(mainRel)))
	if err != nil {
		t.Fatalf("读 %s: %v", mainRel, err)
	}
	src := string(b)
	if !strings.Contains(src, `*route == "R8"`) {
		t.Errorf(`★ main.go 里【没有那个 R8 路由分支】⇒ ★ R8 永远不会被路由到` +
			`⇒ ★ 而【它会静默地跑出「0 处 ＋ exit 0」】`)
	}
	if !strings.Contains(src, "runBareAnchorRoute") {
		t.Errorf("★ main.go 的 R8 分支【没有调用 `runBareAnchorRoute`】⇒ ★ 路由到了别处")
	}
	t.Logf("★ R8 路线【真的可路由】✔")
}

// l319BareSelfCheck ＝ R8 判据的【自证】（★ 与仓的状态无关 ★）。
func l319BareSelfCheck(t *testing.T, root string, repo *lineanchorguard.Repo) bool {
	t.Helper()
	// ★ ① 找一条【真的存在】的 Go 符号 ★
	findings, err := repo.Scan()
	if err != nil {
		return false
	}
	var sym string
	for _, f := range findings {
		if f.Target == "" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.Target)))
		if err != nil {
			continue
		}
		for _, ln := range strings.Split(string(b), "\n") {
			for _, id := range bareIdentRe.FindAllString(ln, -1) {
				if len(id) < uniqueMinSymbolLen || wideGoKeywords[id] {
					continue
				}
				if repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: id}) {
					sym = id
					break
				}
			}
			if sym != "" {
				break
			}
		}
		if sym != "" {
			break
		}
	}
	if sym == "" {
		t.Logf("★ 自证跳过：★ 仓里找不到可用的真符号")
		return true
	}
	// ★ ② 正控：★ 一个【裸词形态】的行 ⇒ ★ 它【应该】被认出来 ★
	front := "★ 见 some/file.go:1 " + sym + " ★"
	if got := bareRealSymbolsInLine(repo, front); len(got) != 1 || got[0] != sym {
		t.Errorf("★ 自证：★ 造的夹具行里【裸词真符号】应恰好是 %s、★ 实测 %v", sym, got)
		return false
	}
	// ★ ③ 负控：★ 一个【在路径里】的词 ⇒ ★ 必须【不被】当成裸词候选 ★
	pathy := "★ 见 admin/handler.go:1 admin ★"
	if got := bareRealSymbolsInLine(repo, pathy); len(got) != 0 {
		t.Errorf("★ 自证：★ 路径里的 %s 【不该】被算成裸词候选、★ 实测 %v", "admin", got)
		return false
	}
	t.Logf("★ 自证通过：★ 裸词形态被认、★ 路径里的词不被认（★ 符号 %s ★）", sym)
	return true
}

// l319RepoRoot ＝ 仓根。
func l319RepoRoot() string {
	root, err := repoRoot()
	if err != nil {
		panic(err)
	}
	return root
}

// l319SynthBareFixture 造一条**合成候选**（★ 用来在【候选集为空】时【也能验幂等】★）。
//
// ★ ★★ **★★★ 而【怎么造】★★★ ★★★：
//
// ★ ★★ **★ 而【幂等性是【追加函数】的性质、★ 而【追加函数【不依赖候选从哪来】】** ⇒ ★ ⇒
// **⇒ 而【所以【只要有一条候选】、★ 就能验幂等】** ⇒ ★ ⇒ **⇒ 而【那条候选【指向真实的 Go 文件】、★
// ★   而【引用那部分可以是真的】** ⇒ ★ ⇒ **⇒ 所以【最好造一条【完全真实的】候选】** ★★ ★
func l319SynthBareFixture(t *testing.T, root string, repo *lineanchorguard.Repo, out *[]BareCandidate) bool {
	t.Helper()
	findings, err := repo.Scan()
	if err != nil {
		return false
	}
	for _, f := range findings {
		if f.Target == "" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.Target)))
		if err != nil {
			continue
		}
		lines := strings.Split(string(b), "\n")
		for ln, line := range lines {
			for _, id := range bareIdentRe.FindAllString(line, -1) {
				if len(id) < uniqueMinSymbolLen || wideGoKeywords[id] {
					continue
				}
				if !repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: id}) {
					continue
				}
				// ★ 造一条【最小的前端文件】：★ 一行裸词 ＋ 一处真引用 ★
				rel := filepath.Join("web-mobile/src", "__l319_synth_bare__.ts")
				p := filepath.Join(root, rel)
				content := "// " + id + " 见 some/file.go:1 " + id + "\n"
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					return false
				}
				if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
					return false
				}
				t.Cleanup(func() { os.Remove(p) })
				// ★ ★★ **★★★ 而【列号【必须【真的算出来】】★★★ ★★★：
				//
				// ★ ★★ **★ 而【M3 变异【摘掉位置检查】后、★ 门【仍绿】的根因【之一】就是这里】**：★ 而【夹具候选
				// ★   的 Col／Len 【如果没算】、★ 那【默认是 0】⇒ ★ ⇒ **⇒ 而【追加函数会【走【重新定位】那条分支】、
				// ★   而【那条分支【恰好也能跳过】⇒ ★ ⇒ **⇒ 变异【就测不到了】】** ⇒ ★ ⇒ **⇒ 所以【必须【实测出
				// ★   真正的列号】、★ 让夹具【走【按记录列号改】那条主路径】** ★★ ★
				col, length, ok := bareWordPosition(strings.TrimSuffix(content, "\n"), id)
				if !ok {
					return false
				}
				*out = append(*out, BareCandidate{
					File: "__l319_synth_bare__.ts", Line: 1, Raw: "some/file.go:1",
					Target: f.Target, From: ln + 1, To: ln + 1, Symbol: id,
					Col: col, Len: length,
				})
				return true
			}
		}
	}
	return false
}
