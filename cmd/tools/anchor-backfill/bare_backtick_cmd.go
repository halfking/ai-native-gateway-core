package main

// bare_backtick_cmd.go —— R8「给裸词加反引号」路线的**命令层 ＋ 应用**（★ 2026-12-04 L319 轮新增 ★）
//
// ★ ★★ **★★★ 而【为什么【R8 的【零语义增量】判据要比 R7 严】★★★ ★★★：
//
// ★ ★★ **★ R7 是【追加】⇒ ★ ⇒ **⇒ 原文【一字未动】、★ 只要去掉新加的那一段就【逐字相同】** ★
// ⇒ ★ ⇒ **⇒ 而【R8 是【给已有的词加反引号】⇒ ★ ⇒ **⇒ 那【改了原文本的形态】】** ★
// ⇒ ★ ⇒ **⇒ 所以【R8 的判据是：★ 改完之后、★ 【除了那两个反引号字符】、★ 其它必须【逐字相同】】** ★
// ⇒ ★ ⇒ **⇒ 而【而【加反引号【不改语义】、★ 只改形态】⇒ ★ ⇒ **⇒ 所以【它【仍然是零语义增量】、★ 只是【判据形态不同】】** ★★ ★
import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// ApplyBareCandidates 给候选里的裸词**加反引号**（★ 不新增任何词 ★）。
//
// ★ ★★ **★★★ 而【为什么【要【按列从后往前】改】★★★ ★★★：
//
// ★ ★★ **★ 加反引号【会改变后面字符的列号】** ⇒ ★ ⇒ **⇒ 而【同一行可能有多个候选】**
// ⇒ ★ ⇒ **⇒ 所以【必须【按列从后往前】改、★ 否则【前面的改动会把后面的列号顶偏】】** ★★ ★
func ApplyBareCandidates(root string, cands []BareCandidate) (int, error) {
	byFile := map[string][]BareCandidate{}
	for _, c := range cands {
		byFile[c.File] = append(byFile[c.File], c)
	}
	applied := 0
	for file, cs := range byFile {
		p := filepath.Join(root, filepath.FromSlash(lineanchorguard.SourceRoot), filepath.FromSlash(file))
		b, err := os.ReadFile(p)
		if err != nil {
			return applied, err
		}
		lines := strings.Split(string(b), "\n")
		// ★ 按【行号降序 ＋ 列降序】改（★ 保证前面的列号不被后面的改动顶偏 ★）★★
		sort.Slice(cs, func(i, j int) bool {
			if cs[i].Line != cs[j].Line {
				return cs[i].Line > cs[j].Line
			}
			return cs[i].Col > cs[j].Col
		})
		for _, c := range cs {
			if c.Line-1 >= len(lines) {
				continue
			}
			ln := lines[c.Line-1]
			// ★ ★★ **★★★ 而【L319 轮实测：★ 这道【整行 Contains 检查】会【盖住真正的幂等防线】】★★★ ★★★
			//
			// ★ ★★ **★ 而【M3 变异【摘掉下面那道【位置检查】】后、★ 门【仍然绿】】** ⇒ ★ ⇒ **⇒ 而【根因是：
			// ★   这道整行 Contains 检查【先一步拦下了】** ⇒ ★ ⇒ **⇒ 而【那意味着：★ 门【测不到真正的防线】】**
			// ⇒ ★ ⇒ **⇒ 所以【这一道【必须去掉】、★ 让【下面那道【按位置】的检查】成为【唯一的幂等防线】】**
			// ⇒ ★ ⇒ **⇒ 而【那样 M3 变异【摘掉那道位置检查】⇒ ★ ⇒ 门【必红】】** ★★ ★
			//
			// ★ ★★ **★ 而【而【去掉它【不会破坏幂等】】★** ⇒ ★ ⇒ **⇒ 因为【下面那道位置检查会接管】** ★
			// ★ ★★ **★★★ 而【为什么【位置检查【比整行 Contains 【更强】】★★★ ★★★：
			//
			// ★ ★★ **★ 而【整行 Contains 【是【全行范围】的】⇒ ★ ⇒ **⇒ 而【它会【误伤】：★ 如果那一行【本来就有
			// ★   同一个词的另一个反引号形态】（★ 比如【别处的引用】、★ 或【另一个符号恰好同名】）、★ 那【它就会
			// ★   【错把这一处也跳过】⇒ ★ ⇒ **⇒ 而【那【会漏补】】** ⇒ ★ ⇒ **⇒ 而【位置检查【只认【这一处】】、
			// ★   【不会误伤】】** ★★ ★
			col, length := c.Col, c.Len
			if col < 0 || col+length > len(ln) || ln[col:col+length] != c.Symbol {
				// ★ ★★ **★★★ 而【L319 轮实测撞到的一个【真缺陷】★★★ ★★★：
				//
				// ★ ★★ **★ 而【原来这里【重新定位那个词】、★ 找到就用】** ⇒ ★ ⇒ **⇒ 而【实测：★ 夹具行里
				// ★   【同一个词出现了两次】（★ `// `sessioncontext` 见 some/file.go:1 sessioncontext`）】**
				// ⇒ ★ ⇒ **⇒ 而【第一遍改的是【第一个】、★ 第二遍列号失效后【重新定位】却找到【第二个】⇒ ★ ⇒
				// **⇒ 而【于是【第二遍又改了一处】⇒ ★ ⇒ **⇒ 而【那【不是幂等、★ 那是【改错了地方】】】** ★★ ★
				//
				// ★ ★★ **★★★ 而【所以【列号失效时【必须【放弃这一条】、★ 而【不能【重新定位】】】★★★ ★★★：
				//
				// ★ ★★ **★ 而【理由是：★ 候选里【记录的就是【那一处】的列号】** ⇒ ★ ⇒ **⇒ 而【列号失效⇒ ★ ⇒
				// **⇒ 而【那一处【已经不是【当初那个词】了】⇒ ★ ⇒ **⇒ 而【重新定位【必然改到【别处】】⇒ ★ ⇒
				// **⇒ 而【那【是错的】】** ⇒ ★ ⇒ **⇒ 所以【跳过】** ★★ ★
				//
				// ★ ★★ **★ 而【而【这【也顺手堵死了另一类错】】：★ 而【同一行【若有两个相同的裸词】、★
				// ★   而【候选只记了第一个】⇒ ★ ⇒ **⇒ 而【第二遍【不会】误改第二个】】** ★★ ★
				continue
			}
			if col+length > len(ln) {
				continue
			}
			// ★ 而【那一处【已经是反引号形态】⇒ ★ ⇒ **⇒ 跳过】**（★ **唯一的幂等防线** ★）★★
			//
			// ★ ★★ **★★★ 而【L319 轮实测撞到的一个【真缺陷】★★★ ★★★：
			//
			// ★ ★★ **★ 而【原来那版只查「前一字符是反引号」】⇒ ★ ⇒ **⇒ 而【实测：★ `subscriptionTiers.ts:36`
			// ★   那一行【前面已经有另一个引用加过反引号】、★ 而【列 50 处的那个词【本身是裸词】】⇒ ★ ⇒
			// **⇒ 而【前一字符【恰好是前一处锚的收尾反引号】⇒ ★ ⇒ **⇒ 那道检查【把它误判成「已是反引号形态」】**
			// ⇒ ★ ⇒ **⇒ 而【后果是：★ R8【漏补】、★ 而【候选集非空 ⇒ 幂等门【又是 0 → 0 恒过】⇒ ★ ⇒ **⇒ 假绿】】**
			// ⇒ ★ ⇒ **⇒ 所以【必须【两侧都是反引号】才算出「这个词【被反引号包住】」】** ⇒ ★ ⇒
			// **⇒ 而【这样【既不会漏补】、★ 又【第二遍一定会跳过】】** ★★ ★
			if col > 0 && ln[col-1] == '`' && col+length < len(ln) && ln[col+length] == '`' {
				continue
			}
			lines[c.Line-1] = ln[:col] + "`" + ln[col:col+length] + "`" + ln[col+length:]
			applied++
		}
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
			return applied, err
		}
	}
	return applied, nil
}

// runBareAnchorRoute 跑 R8 路线。
func runBareAnchorRoute(apply bool) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		return err
	}

	before, err := unjudgedCounts(repo)
	if err != nil {
		return err
	}

	cands, err := CollectBareCandidates(repo, root)
	if err != nil {
		return err
	}
	fmt.Printf("★ R8 给裸词加反引号计划 %d 处（★ 判据：★ 前端那行【只提了一个】真 Go 符号、★ "+
		"★ 它【在被引区间里】★）\n", len(cands))
	if !apply {
		fmt.Printf("★ dry-run：★ 未改任何文件\n")
		for _, c := range cands {
			fmt.Printf("  %s:%d\t%s\t%s\t%s\n", c.File, c.Line, c.Raw, c.Symbol, c.Note())
		}
		return nil
	}

	applied, err := ApplyBareCandidates(root, cands)
	if err != nil {
		return err
	}
	fmt.Printf("★ R8 已给 %d 处裸词加了反引号（★ 计划 %d 处 ★）\n", applied, len(cands))

	// ★ 重扫并报读数（★ 实测、★ 不猜 ★）★★
	repo2, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		return err
	}
	after, err := unjudgedCounts(repo2)
	if err != nil {
		return err
	}
	fmt.Printf("★ R8 补后读数：★ noAnchor %d ⇒ %d ／ void %d ⇒ %d ／ pathUnresolved %d ⇒ %d\n",
		before["no-anchor"], after["no-anchor"],
		before["anchorless-void"], after["anchorless-void"],
		before["path-unresolved"], after["path-unresolved"])
	bt := before["no-anchor"] + before["anchorless-void"] + before["path-unresolved"]
	at := after["no-anchor"] + after["anchorless-void"] + after["path-unresolved"]
	fmt.Printf("★ R8 ⇒ ★ **总不判面 %d ⇒ %d（★ 降了 %d 条 ★）**\n", bt, at, bt-at)

	// ★ 而【真错桶】——★ 补错的代价、★ 必须报出来 ★
	repo3, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		return err
	}
	findings3, err := repo3.Scan()
	if err != nil {
		return err
	}
	drift := 0
	for _, f := range findings3 {
		if f.Bucket == lineanchorguard.BucketDrift {
			drift++
			fmt.Printf("  ★ 真错：★ %s:%d raw=%s ⇒ %s\n", f.Ref.File, f.Ref.Line, f.Ref.Raw, f.Reason)
		}
	}
	fmt.Printf("★ R8 ⇒ ★ **而【真错桶】= %d（★ 补错的代价、★ 实测 ★）**\n", drift)
	return nil
}
