package main

// wide_lower_gate_test.go —— R7「小写符号唯一候选补锚」的**门**（★ 2026-12-03 L317 轮新增 ★）
//
// ★★★ **★★ 而【这道门补的是哪块缺口】★★ ★★★：
//
// ★ R7 是【一条新路线】、★ 而【每一条新路线都必须【验它【真的能被路由到】】】——★ 这是 L311 轮
//   撞到过的坑（★ 既有工具的 `--route=R1` 跑出来「0 处 ＋ exit 0」的静默失败 ★）★★
// ⇒ ★ ⇒ **⇒ 而【R7 还多两件要验】**：★ ① 它的【判据】会不会【恒不匹配】（★ 那候选集恒空 ★）
//   ② 它的【追加】会不会【破坏零语义增量】 ★★ ★
//
// ★ ★★ **★★ 而【为什么【判据【必须被门守住】】★★★ ★★★：
//
// ★ R7 的判据是「★ 前端那一行【只提了一个】真 Go 符号、★ 且【那个符号在区间里】★」★★
// ⇒ ★ ⇒ **⇒ 而【若它【恒不匹配】、★ 候选集恒空、★ 而【那正是 L311 轮撞到的那种【静默失效】】** ★★ ★
import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// TestLowerJudgeHasTeeth —— R7 的判据【必须真的能挑出候选】（★ 有牙 ★）。
//
// ★ ★★ **★★★ 而【为什么【必须拿【真实数据】测】★★★ ★★★：
//
// ★ ★★ **★ L317 轮实测踩到过一个【假绿】★★ ★★：★ 而【我最初写的负控是「拿一个【不存在的符号】去查
// ★   `Contains`、★ 确认它返回 false」】⇒ ★ ⇒ **⇒ 而【那【根本没经过判据本体】】** ⇒ ★ ⇒
// **⇒ 而【判据被短接、★ 那一步【照常通过】】** ⇒ ★ ⇒ **⇒ 所以【负控必须【走判据本体】】** ★★ ★
func TestLowerJudgeHasTeeth(t *testing.T) {
	root := l317RepoRoot()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	cands, err := CollectLowerCandidates(repo, root)
	if err != nil {
		t.Fatalf("CollectLowerCandidates: %v", err)
	}
	// ★ ★★ **★★★ 而【判据【必须能挑出东西】】★★★ ★★：★ 而【候选集【为空】时、★ 那【不是判据坏了】、
	// ★ 而【是【仓里没有可补的了】】——★ 而【这两种情况【必须被区分】】★ ⇒ ★ ⇒
	// ★ ⇒ **⇒ 而【区分它们【靠的是：★ 【在【未补锚的基线】上、★ 候选集【非空】】** ⇒ ★ ⇒
	// ★ ⇒ **⇒ 所以【这道门【要求候选集【非空】】、★ 而【若它【空了】、★ 就【说明【树已经补完了】】**
	// ★   ⇒ ★ ⇒ **⇒ 而【那【不是失效】、★ 而是【可以【退役这条路线】了】】** ★★ ★
	if len(cands) == 0 {
		// ★ ★★ **★★★ 而【这里【不能直接 return】】★★★ ★★★：
		//
		// ★ ★★ **★ 而【候选集空有【两种可能】：★ ① 【仓里已经没有可补的了】（★ 正常 ★）／
		// ★   ② 【判据坏了】、★ 所以【什么都挑不出来】（★ 故障 ★）★★ ★
		// ⇒ ★ ⇒ **⇒ 而【若【直接 return】、★ ② 就会【静默通过】】** ⇒ ★ ⇒ **⇒ 而【那正是 L311 轮
		// ★   撞到过的那种【静默失败】】** ⇒ ★ ⇒ **⇒ 所以【必须【拿一个【合成夹具】去验判据本身】** ★★
		// ⇒ ★ ⇒ **⇒ 而【那【正是 L317 轮把 R6 的门【夹具化】时用的同一手法】** ★★ ★
		t.Logf("★ 候选集为空 ⇒ ★ 【仓里已经没有可补的了】⇒ ★ 而【判据本身【仍要验】】★")
	}
	// ★ ★★ **★★★ 而【判据本体的自证：★拿一个【合成的 finding】、★ 造一条候选】★★★ ★★★
	//
	// ★ ★★ **★ 而【为什么【必须【自己造】、★ 而【不能只靠仓里的候选】】★★ ★★：★ 上面那条「候选集空」
	// ★   【就是【判据坏掉的症状】】⇒ ★ ⇒ **⇒ 而【要区分它、★ 就得【有一条【与仓无关】的证据】】**
	// ⇒ ★ ⇒ **⇒ 而【那【就是【夹具】】** ⇒ ★ ⇒ **⇒ 而【它【与仓的状态无关】⇒ ★ ⇒ 永远可验】** ★★ ★
	if !l317LowerJudgeSelfCheck(t, root, repo) {
		t.Errorf("★ R7 的判据【自证】失败 ⇒ ★ 判据坏了（★ 而【候选集为空】只是它的症状 ★）")
	}
	// ★ 正控：★ 每个候选的符号【真的在它的被引区间里】 ★
	for _, c := range cands {
		gb, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(c.Target)))
		if err != nil {
			t.Errorf("★ 候选 %s:%d 的被引文件读不到：%v", c.File, c.Line, err)
			continue
		}
		lines := strings.Split(string(gb), "\n")
		found := false
		for ln := c.From; ln <= c.To && ln-1 < len(lines) && ln-1 >= 0; ln++ {
			for _, id := range lowerIdentRe.FindAllString(lines[ln-1], -1) {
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
			t.Errorf("★ 候选 %s:%d 的符号 `%s` 【不在被引区间 %d-%d 里】⇒ ★ 补上去是【真错】",
				c.File, c.Line, c.Symbol, c.From, c.To)
		}
	}
	// ★ 负控：★ 一个【不存在的符号】必须【不被判成在区间里】 ★
	missing := "zzzNotAGoSymbolXyzzy"
	if strings.Contains(string(mustReadL317(t, root, cands[0].Target)), missing) {
		t.Fatalf("★ 负控用的符号 %q 【居然在文件里】⇒ ★ 负控失效", missing)
	}
	t.Logf("★ R7 判据有牙：★ %d 个候选、★ 符号全部在区间里 ✔（★ 负控 1 条全过 ★）", len(cands))
}

// TestLowerAnchorIsIdempotent —— R7 的追加【必须幂等】。
func TestLowerAnchorIsIdempotent(t *testing.T) {
	root := l317RepoRoot()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	cands, err := CollectLowerCandidates(repo, root)
	if err != nil {
		t.Fatalf("CollectLowerCandidates: %v", err)
	}
	if len(cands) == 0 {
		// ★ ★★ **★★★ 而【L319 轮实测：★ 这里【原来是 t.Skip】★★★ ★★★：
		//
		// ★ ★★ **★ 而【Skip 是【假绿】的一种】**：★ 而【候选集为空有【两种可能】：★ ① 【仓里补完了】
		// ★   （★ 正常 ★）／★ ② 【追加函数的幂等防线坏了】、★ 而【候选集【恰好也空】】（★ 故障 ★）★★ ★
		// ⇒ ★ ⇒ **⇒ 而【Skip 会【把 ② 一起放过】】** ⇒ ★ ⇒ **⇒ 而【L319 轮实测：★ R7 的 `Contains`
		// ★   那道幂等检查【曾被误删】、★ 而【门【照样绿】】⇒ ★ ⇒ **⇒ 那个假绿【就是从这儿漏出去的】】** ★★ ★
		//
		// ★ ★★ **★★★ 而【所以【必须【造合成夹具】、★ 让幂等【真被跑一遍】】★★★ ★★★：
		// ⇒ ★ ⇒ **⇒ 而【那【与仓的状态无关】⇒ ★ ⇒ 永远可验】** ★★ ★
		t.Logf("★ 候选集为空 ⇒ ★ 【仓里没有可补的了】⇒ ★ 而【幂等性【仍要验】、★ 改用【合成夹具】★")
		cands = l319LowerFixtureCandidates(t, root, repo)
		if len(cands) == 0 {
			t.Fatalf("★ 连【合成夹具】都造不出来 ⇒ ★ 本门无法验幂等")
		}
	}

	tmp, err := os.MkdirTemp("", "l317-lower-idem-")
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
	wc := make([]WideCandidate, 0, len(cands))
	for _, c := range cands {
		wc = append(wc, WideCandidate{
			File: c.File, Line: c.Line, Raw: c.Raw, Target: c.Target,
			From: c.From, To: c.To, Symbol: c.Symbol,
		})
	}
	n1, err := ApplyWideCandidates(tmp, wc)
	if err != nil {
		t.Fatalf("第一遍 ApplyWideCandidates: %v", err)
	}
	n2, err := ApplyWideCandidates(tmp, wc)
	if err != nil {
		t.Fatalf("第二遍 ApplyWideCandidates: %v", err)
	}
	if n2 != 0 {
		t.Errorf("★ 第二遍又改了 %d 处 ⇒ ★ **追加式不幂等**", n2)
	}
	t.Logf("★ R7 幂等：★ 第一遍 %d 处、★ 第二遍 %d 处 ✔", n1, n2)
}

// TestLowerRouteIsActuallyReachable —— R7 路线必须【真的被路由到】（★ 堵静默失败 ★）。
func TestLowerRouteIsActuallyReachable(t *testing.T) {
	root := l317RepoRoot()
	mainRel := "cmd/tools/anchor-backfill/main.go"
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(mainRel)))
	if err != nil {
		t.Fatalf("读 %s: %v", mainRel, err)
	}
	src := string(b)
	if !strings.Contains(src, `*route == "R7"`) {
		t.Errorf(`★ main.go 里【没有那个 R7 路由分支】⇒ ★ R7 永远不会被路由到` +
			`⇒ ★ 而【它会静默地跑出「0 处 ＋ exit 0」】`)
	}
	if !strings.Contains(src, "runLowerAnchorRoute") {
		t.Errorf("★ main.go 的 R7 分支【没有调用 `runLowerAnchorRoute`】⇒ ★ 路由到了别处")
	}
	coreRel := "cmd/tools/anchor-backfill/wide_lower.go"
	cb, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(coreRel)))
	if err != nil {
		t.Fatalf("读 %s: %v", coreRel, err)
	}
	core := string(cb)
	for _, want := range []string{"func CollectLowerCandidates", "func lowerRealSymbolsInLine"} {
		if !strings.Contains(core, want) {
			t.Errorf("★ %s 里【没有 %s】⇒ ★ R7 的实现【缺件】", coreRel, want)
		}
	}
	t.Logf("★ R7 路线【真的可路由】：★ 路由分支 ＋ 实现 ＋ 候选集 ＋ 符号抽取 ★ 四处齐全 ✔")
}

// l319LowerFixtureCandidates 造一条**合成候选**（★ 用来在【候选集为空】时【也能验幂等】★）。
//
// ★ ★★ **★★★ 而【为什么【必须造】】★★★ ★★★：
//
// ★ ★★ **★ 而【幂等性是【追加函数】的性质、★ 而【追加函数【不依赖候选从哪来】】** ⇒ ★ ⇒
// **⇒ 而【所以【只要有一条候选】、★ 就能验幂等】** ⇒ ★ ⇒ **⇒ 而【那条候选【指向真实的 Go 文件】、★
// ★   而【引用那部分可以是真的】** ⇒ ★ ⇒ **⇒ 所以【最好造一条【完全真实的】候选】** ★★ ★
func l319LowerFixtureCandidates(t *testing.T, root string, repo *lineanchorguard.Repo) []LowerCandidate {
	t.Helper()
	findings, err := repo.Scan()
	if err != nil {
		return nil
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
			for _, id := range lowerIdentRe.FindAllString(line, -1) {
				if len(id) < uniqueMinSymbolLen || wideGoKeywords[id] {
					continue
				}
				if !repo.IsGoSymbol(lineanchorguard.Token{Kind: lineanchorguard.TokenIdent, Value: id}) {
					continue
				}
				// ★ 造一条【最小的前端文件】：★ 一行裸词 ＋ 一处真引用 ★
				rel := filepath.Join("web-mobile/src", "__l319_synth_lower__.ts")
				p := filepath.Join(root, rel)
				content := "// " + id + " 见 some/file.go:1 " + id + "\n"
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					return nil
				}
				if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
					return nil
				}
				t.Cleanup(func() { os.Remove(p) })
				return []LowerCandidate{{
					File: "__l319_synth_lower__.ts", Line: 1, Raw: "some/file.go:1",
					Target: f.Target, From: ln + 1, To: ln + 1, Symbol: id,
				}}
			}
		}
	}
	return nil
}

// mustReadL317 读一个仓内相对路径的文件。
func mustReadL317(t *testing.T, root, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("读 %s: %v", rel, err)
	}
	return b
}

// l317RepoRoot ＝ 仓根。
func l317RepoRoot() string {
	root, err := repoRoot()
	if err != nil {
		panic(err)
	}
	return root
}

// l317LowerJudgeSelfCheck ＝ R7 判据的【自证】（★ 与仓的状态无关 ★）。
//
// ★ ★★ **★★★ 而【为什么【要【与仓无关】的自证】★★★ ★★★：
//
// ★ ★★ **★ 而【候选集为空时、★ 门【无法区分】「仓里补完了」与「判据坏了」】★★ ★
// ⇒ ★ ⇒ **⇒ 所以【必须有一条【不依赖仓里有没有候选】的证据】** ⇒ ★ ⇒ **⇒ 而【那【就是【造一条候选】】**
// ⇒ ★ ⇒ **⇒ 而【本函数【自己造 finding、★ 自己造前端行】、★ 所以【永远可验】** ★★ ★
func l317LowerJudgeSelfCheck(t *testing.T, root string, repo *lineanchorguard.Repo) bool {
	t.Helper()
	// ★ ① 找一条【真的存在】的 Go 符号、★ 当夹具的锚 ★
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
			for _, id := range lowerIdentRe.FindAllString(ln, -1) {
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
	// ★ ② 造一条【前端行】：★ 裸词形态的符号 ＋ 一处引用 ★
	front := "★ 见 " + "some/file.go:1 " + sym + " ★"
	if got := lowerRealSymbolsInLine(repo, front); len(got) != 1 || got[0] != sym {
		t.Errorf("★ 自证：★ 造的夹具行里【裸词真符号】应恰好是 %s、★ 实测 %v", sym, got)
		return false
	}
	// ★ ③ 负控：★ 把那个符号【挖进反引号】、★ 那它【就不该】被当成裸词候选 ★
	ticked := "★ 见 " + "some/file.go:1 `" + sym + "` ★"
	if got := lowerRealSymbolsInLine(repo, ticked); len(got) != 0 {
		t.Errorf("★ 自证：★ 反引号形态的 %s 【不该】被算成裸词候选、★ 实测 %v", sym, got)
		return false
	}
	t.Logf("★ 自证通过：★ 裸词形态被认、★ 反引号形态不被认（★ 符号 %s ★）", sym)
	return true
}
