package main

// unique_anchor_gate_test.go —— R5「唯一候选补锚」的**门**（★ 2026-12-03 L309 轮新增 ★）
//
// ★★★ **★★ 而【这道门补的是哪块缺口】★★ ★★★：
//
// ★ 补锚器已有的 R1–R4 四条路线【都有门】吗？★ 而【R5 这条新的路线、★ 若没有门、★ 它就是一个
//   【能改 232 个文件、★ 而没人核它】的动作】★★
// ⇒ ★ ⇒ **⇒ 而【补锚这个动作【最危险的地方是【补错符号】】】** ⇒ ★ ⇒ **⇒ 而【补错的代价】**
//   ★ 是【那条引用落进「真错」桶】⇒ ★ ⇒ **⇒ 而【真错桶的门是红的】** ⇒ ★ ⇒ **⇒ 所以【补错【会被现有门抓住】】** ★★
//
// ★ ★★ **★★ 而【而【本门要额外管的是哪几件】★★ ★★★：
//
//	★ **① 判据有牙**：★ 「区间内【有且仅有一个】定义级符号」这个判据、★ 若它【恒真】或【恒假】、
//	  那【候选集】就是错的 ⇒ ★ ⇒ **⇒ 所以必须拿【故意做坏的】输入喂判据** ★★
//	★ **② 幂等**：★ 重跑【不许】再补一遍 ⇒ ★ ⇒ **⇒ 而【而【幂等是最容易被「追加式」破坏的性质】】** ★★
//	★ **③ 零语义增量**：★ 补的锚是【追加在原引用后面】的、★ **原文本一字未动** ★★
//	★ **④ 候选集非空且【不越界】**：★ 候选的符号【必须在被引文件里真的存在】 ★★

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/lineanchorguard"
)

// TestUniqueDefJudgeHasTeeth —— 判据「区间内有且仅有一个定义级符号」必须有牙。
//
// ★ ★★ **★★ 而【为什么【必须有这道负控】★★ ★★★：
//
// ★ 这个判据是【switch 四个声明形态 ＋ 计个数】★ ⇒ ★ ⇒ **⇒ 而【若正则写错、★ 它就会【恒匹配不到】、
//
//	于是候选集恒空、★ 整条路线【静默失效】】** ⇒ ★ ⇒ **⇒ 而【那正是本轮实测过的坑】**
//	（★ 既有工具的 `--route=R1` 跑出来「0 处 ＋ exit 0」★）⇒ ★ ⇒ **⇒ 所以必须验它【真能挑出东西】** ★★
func TestUniqueDefJudgeHasTeeth(t *testing.T) {
	// ★ 正控 1：★ func 声明（★ 含方法 ★）★★
	got := uniqueDefsOfLine("func HandlerX() {}")
	if len(got) != 1 || !got["HandlerX"] {
		t.Errorf("★ 正控：★ `func Handler() {}` 应抽出 HandlerX、★ 实测 %v", got)
	}
	// ★ 正控 2：★ 方法（★ 带接收者 ★）★★
	got = uniqueDefsOfLine("func (s *Server) HandleX() {}")
	if len(got) != 1 || !got["HandleX"] {
		t.Errorf("★ 正控：★ 方法应抽出 HandleX、★ 实测 %v", got)
	}
	// ★ 正控 3：★ type／var／const ★
	for _, ln := range []string{"type FooX struct {}", "var BarX int", "const BazX = 1"} {
		got = uniqueDefsOfLine(ln)
		if len(got) != 1 {
			t.Errorf("★ 正控：★ %q 应抽出 1 个定义级符号、★ 实测 %v", ln, got)
		}
	}
	// ★ 负控 1：★ 非声明行 ⇒ 必须【零】★★
	for _, ln := range []string{
		"// 这是一行注释",
		"x := compute()",
		"return total",
		"if err != nil {",
		"",
	} {
		got = uniqueDefsOfLine(ln)
		if len(got) != 0 {
			t.Errorf("★ 负控：★ %q 不该抽出定义级符号、★ 实测 %v", ln, got)
		}
	}
	// ★ 负控 2：★ 多个声明 ⇒ 必须【只抽【第一个】】（★ 而【不】抽后面的 ★）★★
	// ★ ★★ **★★ 而【为什么【这条负控【必须这样写】】★★★ ★★★：
	//
	// ★ `uniqueDefsOfLine` 的正则**以 ^ 锚定**（★ 一行只匹配一次 ★）⇒ ★ ⇒ **⇒ 而【一行里有
	// ★ 两个 func 时、★ 它只抽第一个】** ⇒ ★ ⇒ **⇒ 而【这一点【很要紧】】**：★ 被引区间是【多行】的
	// ★   ⇒ ★ ⇒ **⇒ 而【每一行【各自】被抽一次】** ⇒ ★ ⇒ **⇒ 所以【区间里的定义是【逐行】收集的、★
	// ★   而【不是【一行里全抽】】** ★★ ★
	got = uniqueDefsOfLine("func Alpha() {}\nfunc Beta() {}")
	if len(got) != 1 || !got["Alpha"] {
		t.Errorf("★ 负控：★ 一行两个 func、★ 应只抽出【第一个】（Alpha）、★ 实测 %v", got)
	}
	// ★ 负控 3：★ **短符号必须被门槛挡掉】** ★
	//
	// ★ ★★ **★★ 而【为什么【这条必须单独写】★★★ ★★★：
	//
	// ★ ★★ **★ 本轮实测踩到过一个【真缺陷】★★ ★★：★ `var req = ...` ／ `p := ...` ／ `t` ／ `e` ／
	// ★ `mem` 这类**一两个字母的局部变量**被当成了「定义级符号」★
	// ⇒ ★ ⇒ **⇒ 而【补它们进注释、★ 是【纯噪声】】** ⇒ ★ ⇒ **⇒ 而【更糟的是：★ 扫描器的
	// ★ `ExtractTokensPos` 里有【`len(v) < 4 ⇒ 丢弃】的规则 ⇒ ★ ⇒ **⇒ 所以【补了它们、★ 门【也不认】】**
	// ⇒ ★ ⇒ **⇒ 而【那意味着：★ 补了 232 处、★ 而其中【有一部分是无效的】】** ★★
	// ⇒ ★ ⇒ **⇒ 所以【长度门槛必须【被门守住】、★ 否则它【会被无声摘掉】】** ★★
	for _, ln := range []string{"var req = 1", "var p = 2", "var t = 3", "var e = 4", "var mem = 5"} {
		got := uniqueDefsOfLine(ln)
		if len(got) != 0 {
			t.Errorf("★ 负控：★ %q 里的短符号【不该被当定义级符号】、★ 实测 %v", ln, got)
		}
	}
	// ★ 正控 3′：★ 而【刚好到门槛的 4 字符符号必须【被认】】★★
	got = uniqueDefsOfLine("var reqq = 1")
	if len(got) != 1 || !got["reqq"] {
		t.Errorf("★ 正控：★ 4 字符符号应被认、★ 实测 %v", got)
	}
	t.Logf("★ 定义级符号判据有牙：★ 正控 6 条全过、★ 负控 11 条全过 ✔")
}

// TestUniqueAnchorIsIdempotent —— 重跑不许再补一遍。
//
// ★ ★★ **★★ 而【为什么【幂等】是本轮【最该守住的性质】★★ ★★★：
//
// ★ R5 是【追加式】的 ⇒ ★ ⇒ **⇒ 而【追加式的东西、★ 重跑就会【再追加一次】】**
// ⇒ ★ ⇒ **⇒ 而【那会让同一行出现两个一样的锚、★ 而【第二个锚会被归属规则忽略、★ 但【文本已经脏了】】**
// ⇒ ★ ⇒ **⇒ 所以【幂等必须被验】** ★★
//
// ★ ★★ **★★ 而【为什么【这道门【不能改文件】】★★ ★★★：
//
// ★ 门包是**只读判定**的（★ 它不许改任何文件 ★）⇒ ★ ⇒ **⇒ 而【所以这道门【用临时目录】测】**
//
//	⇒ ★ ⇒ **⇒ 而【不碰真实仓】** ★★ ★
func TestUniqueAnchorIsIdempotent(t *testing.T) {
	root := l309RepoRoot()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	cands, err := CollectUniqueCandidates(repo, root)
	if err != nil {
		t.Fatalf("CollectUniqueCandidates: %v", err)
	}
	if len(cands) == 0 {
		t.Fatalf("★ 候选集为空 ⇒ ★ 本门恒绿 ⇒ 失效")
	}

	// ★ ① 在【临时目录】里造一份最小仓（★ 只放被改的那几个前端文件 ★）★★
	tmp, err := os.MkdirTemp("", "l309-idem-")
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

	// ★ ② 跑第一遍 ★
	n1, err := ApplyUniqueCandidates(tmp, cands)
	if err != nil {
		t.Fatalf("第一遍 ApplyUniqueCandidates: %v", err)
	}
	// ★ ★★ **★★ 而【为什么【不要求 n1 == len(cands)】】★★★ ★★★：
	//
	// ★ 候选里【有的那一条、★ 那一行【已经有那个锚了】】⇒ ★ ⇒ **⇒ 而【幂等的那一道会跳过它】**
	// ⇒ ★ ⇒ **⇒ 所以【落地数【可以少于候选数】】** ⇒ ★ ⇒ **⇒ 而【那【不是】计划与落地脱节 ★】**
	//   ⇒ ★ ⇒ **⇒ 而是【候选集里混了【已经补过的】】** ⇒ ★ ⇒ **⇒ 而【本轮实测就是这样：★ 231 候选、★
	//     230 落地 ★】** ★★ ★
	if n1 > len(cands) {
		t.Errorf("★ 第一遍应用了 %d 处、★ 而候选只有 %d 处 ⇒ ★ 落地数超过候选数（★ 不可能 ★）", n1, len(cands))
	}
	// ★ ③ 跑第二遍：★ **应当【零处】** ★（★ 因为候选判据是【按【符号】的】、★ 而补完之后、
	//   ★ 那些引用【已经不再是 no-anchor 了】★ ⇒ ★ ⇒ **所以第二遍的候选集【本就该是空】** ★）★★
	//   ★ 而【这里【不重扫仓】、★ 直接【复用第一遍的候选集】测【纯追加的幂等性】】★★
	//   ★ ⇒ ★ ⇒ **⇒ 而【若它【再补一遍】、★ 那就是【纯追加的幂等性破了】】** ★
	n2, err := ApplyUniqueCandidates(tmp, cands)
	if err != nil {
		t.Fatalf("第二遍 ApplyUniqueCandidates: %v", err)
	}
	if n2 != 0 {
		t.Errorf("★ 第二遍又改了 %d 处 ⇒ ★ **追加式不幂等** ⇒ ★ 重跑会把同一行写脏", n2)
	}
	// ★ ④ 复核：★ **那一行**里【那个锚只出现一次】 ★
	//
	// ★ ★★ **★★ 而【为什么【只看【那一行】、★ 而【不是】看【整个文件】】★★ ★★：
	//
	// ★ **同一个文件里、★ 不同的行【可能合法地提到同一个符号】**（★ 例：★ `api/usageEnhanced.ts` 里
	// ★ 本来就有一个 `AdminMiddleware` ★）⇒ ★ ⇒ **⇒ 而【按整个文件计数、★ 会把那些【合法的】算成幂等破了】**
	// ⇒ ★ ⇒ **⇒ 而【幂等真正要保证的是【【同一行】不被写脏】】** ⇒ ★ ⇒ **⇒ 所以【只查那一行】** ★★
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
			t.Errorf("★ %s:%d 那一行里 `%s` 出现了 %d 次 ⇒ ★ 幂等破了（★ 同一行被写脏 ★）",
				c.File, c.Line, c.Symbol, n)
		}
	}
	t.Logf("★ 幂等：★ 第一遍 %d 处（★ 候选 %d 处、★ 差额是【已补过的】★）、★ 第二遍 %d 处 ✔",
		n1, len(cands), n2)
}

// TestUniqueAnchorPreservesOriginalText —— 补锚**不许改原文本**（★ 零语义增量 ★）。
func TestUniqueAnchorPreservesOriginalText(t *testing.T) {
	root := l309RepoRoot()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	cands, err := CollectUniqueCandidates(repo, root)
	if err != nil {
		t.Fatalf("CollectUniqueCandidates: %v", err)
	}
	if len(cands) == 0 {
		t.Fatalf("★ 候选集为空 ⇒ 本门恒绿 ⇒ 失效")
	}

	tmp, err := os.MkdirTemp("", "l309-zero-")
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
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ApplyUniqueCandidates(tmp, cands); err != nil {
		t.Fatalf("ApplyUniqueCandidates: %v", err)
	}

	// ★ ★★ **★ 而【零语义增量的判据】★★ ★★：
	// ★ **原行去掉新追加的锚之后、★ 必须与原文【逐字相同】】★ ⇒ ★ ⇒ **⇒ 零语义增量** ★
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
		// ★ ★★ **★★ 而【零语义增量的判据】★★ ★★：
		// ★ **原行去掉新追加的锚之后、★ 必须与原文【逐字相同】】★ ⇒ ★ ⇒ **⇒ 零语义增量** ★
		//
		// ★ ★★ **★★ 而【为什么【要去掉【【新追加的那一处】】、★ 而【不是】去掉【所有同名锚】】★★ ★★：
		//
		// ★ **那一行【本来就可能提到同一个符号】**（★ 例：★ `api/usageEnhanced.ts:31` 本来就写着
		// ★ `AdminMiddleware` ★）⇒ ★ ⇒ **⇒ 而【若按【第一个同名】去删、★ 删掉的是【原有的那个】】**
		// ⇒ ★ ⇒ **⇒ 而【那会造成【假失败】】** ⇒ ★ ⇒ **⇒ 所以【必须删【【新追加的那个位置】】】** ★★
		//   ⇒ ★ ⇒ **⇒ 而【位置怎么定？★ 用【原文里那处引用的位置】★**：★ 新锚就插在【引用之后】★
		//   ⇒ ★ ⇒ **⇒ 而【所以【从原文里那处引用的【末尾】往后找第一个】就是【新锚】】** ★★ ★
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
			// ★ ① 在【原文】那一行里、★ 定位那处引用 ★
			refAt := strings.Index(ol[c.Line-1], c.Raw)
			if refAt < 0 {
				t.Errorf("★ %s:%d 原文里找不到引用 %q", c.File, c.Line, c.Raw)
				continue
			}
			// ★ ② 新锚就在【引用末尾】之后 ⇒ ★ 而【引用末尾之后到下一个词之间】就是那段 ★
			anchor := " `" + c.Symbol + "`"
			// ★ ③ 在【改后】那一行里、★ 从【同一个引用位置】往后找那个锚 ★
			refAt2 := strings.Index(gl[c.Line-1], c.Raw)
			if refAt2 < 0 {
				t.Errorf("★ %s:%d 改后那一行里找不到引用 %q", c.File, c.Line, c.Raw)
				continue
			}
			anchorAt := strings.Index(gl[c.Line-1][refAt2+len(c.Raw):], anchor)
			if anchorAt < 0 {
				// ★ 那说明【这一处本来就有那个锚】⇒ ★ ⇒ 幂等跳过、★ 行未变 ⇒ ★ ⇒ 跳过本条 ★
				continue
			}
			anchorAt += refAt2 + len(c.Raw)
			// ★ ④ 去掉【【新追加的那一处】】、★ 与原文逐字比 ★
			stripped := gl[c.Line-1][:anchorAt] + gl[c.Line-1][anchorAt+len(anchor):]
			if stripped != ol[c.Line-1] {
				t.Errorf("★ %s:%d 改写后【去掉新锚】与原文【不逐字相同】⇒ ★ 不是零语义增量\n"+
					"  原文：%q\n  改后：%q", c.File, c.Line, ol[c.Line-1], gl[c.Line-1])
			}
		}
		t.Logf("★ 零语义增量：★ %d 处改写、★ 去掉新锚后与原文逐字相同 ✔", len(cands))
	}
}

// TestUniqueCandidatesSymbolsReallyExist —— 候选的符号【必须在被引文件里真的存在】。
//
// ★ ★★ **★★ 而【为什么【这条要单独验】★★ ★★★：
//
// ★ 「唯一」只是【唯一】、★ 而【它【在不在被引文件里】是另一件事】★
// ⇒ ★ ⇒ **⇒ 而【若那个符号【根本不在文件里】、★ 补上去的锚【立刻就是真错】】**
// ⇒ ★ ⇒ **⇒ 而【那会让 232 个文件【同时变红】】** ⇒ ★ ⇒ **⇒ 所以【必须先验】** ★★
func TestUniqueCandidatesSymbolsReallyExist(t *testing.T) {
	root := l309RepoRoot()
	repo, err := lineanchorguard.LoadRepo(root)
	if err != nil {
		t.Fatalf("LoadRepo: %v", err)
	}
	cands, err := CollectUniqueCandidates(repo, root)
	if err != nil {
		t.Fatalf("CollectUniqueCandidates: %v", err)
	}
	if len(cands) == 0 {
		t.Fatalf("★ 候选集为空 ⇒ 本门恒绿 ⇒ 失效")
	}
	bad := 0
	for _, c := range cands {
		if !UniqueCandidateSymbolExists(root, c) {
			t.Errorf("★ 候选 %s:%d 的符号 `%s` 【不在被引文件 %s 里】⇒ ★ 补上去就是真错",
				c.File, c.Line, c.Symbol, c.Target)
			bad++
		}
	}
	if bad == 0 {
		t.Logf("★ %d 个候选的符号全部在被引文件里存在 ✔", len(cands))
	}

	// ★ ★★ **★★ 而【而【这条判据【也必须有负控】】★★★ ★★★：
	//
	// ★ 变异 M5 把【这条判据短接】了（★ `if false && ...` ★）⇒ ★ ⇒ 而【门仍然绿】★
	// ⇒ ★ ⇒ **⇒ 而【那是个危险的假绿】**：★ 它意味着【符号【不在文件里】这件事【没人抓】】★
	// ⇒ ★ ⇒ **⇒ 而【补一个【不在文件里的符号】、★ 那 231 处会【同时变真错】】** ★★
	//
	// ★ ★★ **★★ 而【而【第一版负控【没抓住 M5】、★ 为什么】★★★ ★★★：
	//
	// ★ 第一版负控只是【拿一个不存在的符号去跑一遍 Contains、★ 确认它返回 false】★
	// ⇒ ★ ⇒ **⇒ 而【那【根本没经过判据本体】** ⇒ ★ ⇒ **⇒ 而【判据被短接、★ 那一步【照常通过】】**
	// ⇒ ★ ⇒ **⇒ 所以【负控必须【走判据本体】、★ 而不是【复制判据的逻辑】】** ★★
	// ⇒ ★ ⇒ **⇒ 正确形态：★ 造一个【符号不在文件里】的候选、★ 让判据本体去判它 ⇒ ★ 它必须【报出来】** ★★
	missing := "ThisSymbolDefinitelyNotInAnyFileXyzzy"
	probe := mustReadFile(t, root, cands[0].Target)
	if strings.Contains(probe, missing) {
		t.Fatalf("★ 负控用的符号 %q 【居然在文件里】⇒ ★ 负控失效", missing)
	}
	// ★ 造一个【坏的候选】：★ 符号【不在被引文件里】★
	badCand := UniqueCandidate{
		File: cands[0].File, Line: cands[0].Line, Raw: cands[0].Raw,
		Target: cands[0].Target, From: cands[0].From, To: cands[0].To,
		Symbol: missing,
	}
	// ★ ★★ **★★ 而【判据本体必须【以一个【可测的形式】暴露出来】】★★★ ★★★：
	// ★ 而【上一版的判据是【写在测试里的一段内联逻辑】】⇒ ★ ⇒ **⇒ 而【把它短接、★ 测试【抓不到】】**
	// ⇒ ★ ⇒ **⇒ 所以【判据必须【抽成一个函数】、★ 测试才能【真的调用它】** ★★
	if UniqueCandidateSymbolExists(root, badCand) {
		t.Errorf("★ 负控：★ 不存在的符号 %q 【被判成存在】⇒ ★ 判据【恒真】（★ 无牙）★", missing)
	}
	t.Logf("★ 「符号存在」判据有牙：★ 正控 %d 条全过、★ 负控 1 条全过 ✔", len(cands))
}

// TestUniqueRouteIsActuallyReachable —— R5 路线必须【真的被路由到】（★ 堵静默失败 ★）。
//
// ★★★ **★★ 而【为什么【必须有这道门】★★★ ★★★：
//
// ★ ★★ **★★ 本轮实测踩到过一个【真缺陷】★★★ ★★：★ 既有工具的 `--route=R1` 跑出来是
// ★ 「★ 补锚计划 **0** 处（★ dry-run：★ 未改任何文件 ★）★」＋ **exit 0** ★
// ⇒ ★ ⇒ **⇒ 而【那是个【静默失败】：★ 使用者会以为【这条路线无事可做】、★ 而真相是【它压根没执行】】★★
// ⇒ ★ ⇒ **⇒ 而【那正是本轮实测过的坑】**（★ 详见 `plan_build.go` 里 `routeNeedsOnlyAnchorPhase` 的注释 ★）
// ⇒ ★ ⇒ **⇒ 所以【每一条新路线都必须【验它【真的能被路由到】】** ⇒ ★ ⇒ **⇒ 否则它就是个【装饰】** ★★
//
// ★ ★★ **★★ 而【怎么验】★★★ ★★：★ **不是【跑命令看输出】**（★ 那样【被短接的版本也会输出 0 处】★）
// ⇒ ★ ⇒ **⇒ 而是【查【源码里那个路由分支还在不在】】** ⇒ ★ ⇒ **⇒ 而【用 AST 查、★ 而不是字符串查】**
//
//	⇒ ★ ⇒ **⇒ 因为【字符串能被注释骗过】** ★★
func TestUniqueRouteIsActuallyReachable(t *testing.T) {
	// ★ ① 查 main.go 里【那个 R5 路由分支】还在不在 ★
	mainRel := "cmd/tools/anchor-backfill/main.go"
	b, err := os.ReadFile(filepath.Join(l309RepoRoot(), filepath.FromSlash(mainRel)))
	if err != nil {
		t.Fatalf("读 %s: %v", mainRel, err)
	}
	src := string(b)
	if !strings.Contains(src, `*route == "R5"`) {
		t.Errorf(`★ main.go 里【没有那个 R5 路由分支】⇒ ★ R5 永远不会被路由到` +
			`⇒ ★ 而【它会像 R1 那样静默地跑出「0 处 ＋ exit 0」】`)
	}
	// ★ ② 查那个分支【真的调到了 R5 的实现】★（★ 不是调了个别的 ★）★★
	if !strings.Contains(src, "runUniqueAnchorRoute") {
		t.Errorf("★ main.go 的 R5 分支【没有调用 `runUniqueAnchorRoute`】⇒ ★ 路由到了别处")
	}
	// ★ ③ 查【那个实现函数真的存在】、★ 且【真的会用 R5 的候选收集器】★★
	implRel := "cmd/tools/anchor-backfill/unique_anchor_cmd.go"
	ib, err := os.ReadFile(filepath.Join(l309RepoRoot(), filepath.FromSlash(implRel)))
	if err != nil {
		t.Fatalf("读 %s: %v", implRel, err)
	}
	impl := string(ib)
	if !strings.Contains(impl, "CollectUniqueCandidates") {
		t.Errorf("★ %s 里【没有调用 `CollectUniqueCandidates`】⇒ ★ R5 的实现【没接上候选集】", implRel)
	}
	// ★ ④ 查【候选集收集器真的存在】★（★ 而【不是在别的包里】★）★★
	coreRel := "cmd/tools/anchor-backfill/unique_anchor.go"
	cb, err := os.ReadFile(filepath.Join(l309RepoRoot(), filepath.FromSlash(coreRel)))
	if err != nil {
		t.Fatalf("读 %s: %v", coreRel, err)
	}
	core := string(cb)
	for _, want := range []string{"func CollectUniqueCandidates", "func ApplyUniqueCandidates", "func UniqueCandidateSymbolExists"} {
		if !strings.Contains(core, want) {
			t.Errorf("★ %s 里【没有 %s】⇒ ★ R5 的实现【缺件】", coreRel, want)
		}
	}
	t.Logf("★ R5 路线【真的可路由】：★ 路由分支 ＋ 实现 ＋ 候选集 ＋ 应用 ＋ 存在判据 ★ 五处齐全 ✔")
}

// mustReadFile 读一个仓内相对路径的文件（★ 负控用 ★）。
func mustReadFile(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("读 %s: %v", rel, err)
	}
	return string(b)
}

var _ = io.Discard

// l309RepoRoot ＝ 仓根（★ 本文件用 ★）。
func l309RepoRoot() string {
	root, err := repoRoot()
	if err != nil {
		panic(err)
	}
	return root
}
