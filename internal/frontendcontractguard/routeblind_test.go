package frontendcontractguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// routeblind_test.go —— ★ C14「★ 路由索引盲区 ★」的门与负控（★ L292 轮 ★）。
//
// ★★★ **★ 这道门立的是哪条规矩 ★★：
//
//	★ 路由索引是 **C11 归属核对**的输入 ⇒ ★ **索引里没有的路由 ⇒ ★ 归属核对不到它** ★
//	★ ⇒ ★ 前端在调的端点若落在索引的盲区里 ⇒ ★ **它的响应契约从来没被核对过** ⇒ ★ **假绿** ★
//	★ ⇒ ⇒ ★ 所以：★ ① **具名 handler 不得被漏掉**（★ 绝对判据 ★）★
//	★           ② 其余盲区**逐条登记**、★ **数量与归属不得静默变化**（★ 棘轮 ★）★★

// ★★★★★ **★ 量具自检：★ 三种 handler 写法、★ 三种必须不同的结论 ★★★★★
//
//	★ ① `mux.HandleFunc(p, h.handleX)` ⇒ ★ **选择器** ⇒ ★ 旧口径就看得见 ★
//	★ ② `mux.HandleFunc(p, wrapAdmin(handleX))` ⇒ ★ **实参位置的裸标识符** ⇒ ★ ★ 本轮修的就是它 ★
//	★ ③ `mux.HandleFunc(p, localVar)` ⇒ ★ **局部变量** ⇒ ★ **不是 handler**（★ 子树挂载语义不变 ★）★
//
//	★ 三者必须**分别落到三个不同的结论**⇒ ★ 否则修法会把「子树挂载点」也收进来（★ 索引里会多出假路由 ★）★★
func TestRouteIndexHandlerFormsResolveDifferently(t *testing.T) {
	dir := t.TempDir()
	const src = `package synthetic

import "net/http"

type handlers struct{}

func (h *handlers) handleOther(w http.ResponseWriter, r *http.Request) {}
func (h *handlers) admin(f http.HandlerFunc) http.HandlerFunc { return f }

func handleLeaf(w http.ResponseWriter, r *http.Request) {}

func wrapAdmin(h http.HandlerFunc) http.HandlerFunc { return h }

func register(mux *http.ServeMux, hs *handlers, localVar http.HandlerFunc) {
	admin := hs.admin
	mux.HandleFunc("/api/synthetic/selector", hs.handleOther)
	mux.HandleFunc("/api/synthetic/wrapped", wrapAdmin(handleLeaf))
	mux.HandleFunc("/api/synthetic/variable", localVar)
	mux.Handle("/api/synthetic/mount", admin)
}
`
	p := filepath.Join(dir, "synthetic", "probe.go")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("建目录：%v", err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatalf("写文件：%v", err)
	}
	idx, err := buildGoRouteIndex(dir)
	if err != nil {
		t.Fatalf("建路由索引：%v", err)
	}
	got := map[string]string{}
	for _, r := range idx.routes {
		got[r.Path] = r.Handler
	}
	// ★ ① 选择器 ⇒ 看得见 ★
	if got["/api/synthetic/selector"] != "handleOther" {
		t.Errorf("★ 选择器形态的路由没进索引：%v", got)
	}
	// ★ ② 包装形态 ⇒ ★ 本轮修法之后**必须**看得见、★ 且归属到叶子 ★
	if got["/api/synthetic/wrapped"] != "handleLeaf" {
		t.Errorf("★ 包装形态的路由没进索引（或归属错了）：%v", got)
	}
	// ★ ③ 局部变量 ⇒ **不是** handler ⇒ ★ 不得进索引 ★
	if h, ok := got["/api/synthetic/variable"]; ok {
		t.Errorf("★ 局部变量形态被当成了路由：handler=%q", h)
	}
	// ★ ③′ **方法值形态**（★ 局部变量、★ 但名字与一个**已声明的方法**同名 ★）
	//   ⇒ ★ 这正是「M3 变异」（★ 放宽成「有同名声明」 ★）会放行的那一条 ★
	//   ⇒ ★ 它必须**不进索引**、★ 否则「子树挂载点」会被当成路由 ★
	if h, ok := got["/api/synthetic/mount"]; ok {
		t.Errorf("★ 方法值形态（★ 子树挂载点 ★）被当成了路由：handler=%q", h)
	}
	// ★ ★★ **★ 盲区里**不得**出现「具名 handler 被漏掉」的情形 ★★ ★
	for _, b := range idx.blind {
		if b.Named {
			t.Errorf("★ 盲区里有具名 handler 被漏掉：%+v", b)
		}
	}
	// ★ ★★ **★ 「包装形态」这条**不得**进盲区 ★★ ★
	for _, b := range idx.blind {
		if b.Path == "/api/synthetic/wrapped" {
			t.Errorf("★ 包装形态的路由被记成了盲区：%+v", b)
		}
	}
}

// ★★★★★ **★ 负控①：★ 盲区与登记册**不一致** ⇒ 门红 ★★★★★
//
//	★ 造法：★ 合成仓里放一条**看得见的**路由（★ 不产生盲区 ★）★
//	★   ＋ 一份**故意写了别的键**的登记册 ⇒ ★ 实测与登记册对不上 ⇒ ★ 门必须红 ★
//	★ ⇒ ⇒ ★ 断言「★ 恰好红一条 ★」★★
func TestC14BaselineMismatchIsRed(t *testing.T) {
	dir := c14TempRepo(t, "# 合成登记册\n/api/synthetic/variable\tbare-ident\t99\n")
	r := NewRepo(dir)
	vs, err := r.checkRouteIndexBlindSpots()
	if err != nil {
		t.Fatalf("判定：%v", err)
	}
	if len(vs) != 1 {
		t.Fatalf("★ 期望恰好红一条、★ 实际 %d 条：%v", len(vs), vs)
	}
	if vs[0].CheckID != CheckRouteIndexBlindSpots {
		t.Errorf("★ 红的那条检查 ID 不对：%s", vs[0].CheckID)
	}
}

// ★★★★★ **★ 负控②：★ 登记册多写了一条（★ 实测没有 ★）⇒ 门红 ★★★★★
//
//	★ 这一条守的是「★ **盲区被修掉了**、★ 但登记册没更新 ★」⇒ ★
//	★ 若不守 ⇒ ★ **登记册会随时间越来越脏**、★ 而没人知道 ★★
//	★ ⇒ ★ 前置：★ 登记册**先与实测一致**（★ 零违规 ★）⇒ ★ 再多写一条 ⇒ ★ **恰好红一条** ★★
func TestC14BaselineExtraEntryIsRed(t *testing.T) {
	dir := c14TempRepo(t, "# 合成登记册\n/api/synthetic/variable\tbare-ident\t1\n")
	// ★ 前置：★ 登记册与实测一致 ⇒ ★ 零违规 ★
	r0 := NewRepo(dir)
	vs0, err := r0.checkRouteIndexBlindSpots()
	if err != nil {
		t.Fatalf("判定：%v", err)
	}
	if len(vs0) != 0 {
		t.Fatalf("★ 前置就红了（★ 登记册应当与实测一致 ★）：%v", vs0)
	}
	// ★ 在登记册里**多写一条**实测不存在的盲区 ★
	base := filepath.Join(dir, FileRouteBlindBaseline)
	cur, err := os.ReadFile(base)
	if err != nil {
		t.Fatalf("读登记册：%v", err)
	}
	cur = append(cur, []byte("/api/synthetic/ghost\tcall\t1\n")...)
	if err := os.WriteFile(base, cur, 0o644); err != nil {
		t.Fatalf("写登记册：%v", err)
	}
	r := NewRepo(dir)
	vs, err := r.checkRouteIndexBlindSpots()
	if err != nil {
		t.Fatalf("判定：%v", err)
	}
	if len(vs) != 1 {
		t.Fatalf("★ 期望恰好红一条、★ 实际 %d 条：%v", len(vs), vs)
	}
	if !strings.Contains(vs[0].Detail, "ghost") {
		t.Errorf("★ 红的那条没有点名那条多余的登记：%s", vs[0].Detail)
	}
}

// ★★★★★ **★ 负控③：★ 真实仓上**零具名盲区** ★★★★★
//
//	★ 这一条是「★ 绝对判据在真实仓上生效 ★」的读数（★ 不是负控、★ 是**量具** ★）★
//	★ ⇒ ★ 若有人把 `collectHandlerCandidates` 的裸标识符分支删掉 ★
//	★   ⇒ ★ 那 5 条 `/api/admin/dispatch/*` 会变成具名盲区 ⇒ ★ 本条当场红 ★★
func TestC14RealRepoHasNoNamedBlindSpot(t *testing.T) {
	root := repoRootOf(t)
	idx, err := buildGoRouteIndex(root)
	if err != nil {
		t.Fatalf("建路由索引：%v", err)
	}
	var named []routeBlind
	for _, b := range idx.blind {
		if b.Named {
			named = append(named, b)
		}
	}
	if len(named) != 0 {
		t.Fatalf("★ 真实仓上有 %d 条具名盲区（★ 应当为 0 ★）：%+v", len(named), named)
	}
}

// ★★★★★ **★ 负控④：★ 真实仓的盲区清单与登记册**逐条一致** ★★★★★
//
//	★ 这是「★ C14-2 在真实仓上生效 ★」的读数 ★
//	★ ⇒ ★ 登记册与实测对不上 ⇒ ★ 当场红（★ 这就是「归属变了也红」 ★）★★
func TestC14RealRepoBaselineMatches(t *testing.T) {
	root := repoRootOf(t)
	r := NewRepo(root)
	// ★ ★★ **★ 登记册**必须存在**（★ 否则 C14-2 在真实仓上**静默失效** ★）★★
	if _, err := r.read(FileRouteBlindBaseline); err != nil {
		t.Fatalf("★ 盲区登记册缺失（★ %s ★）：%v ⇒ ⇒ C14-2 会**静默跳过** ★", FileRouteBlindBaseline, err)
	}
	vs, err := r.checkRouteIndexBlindSpots()
	if err != nil {
		t.Fatalf("判定：%v", err)
	}
	for _, v := range vs {
		t.Errorf("★ 真实仓的盲区清单与登记册不一致：%s", v)
	}
}

// ★★★★★ **★ 口径对拍：★ 独立走法与 `collectHandlerCandidates` **必须逐条一致** ★★★★★
//
//	★ C14 的「★ 具名盲区 ★」判定**故意不复用**候选收集（★ 好让它能发现那个收集被改坏 ★）★
//	★ ⇒ ⇒ ★ 那它就必须与被测实现**逐条对得上** ⇒ ★ 否则门要么**假红**、★ 要么**假绿** ★
//	★ ⇒ ⇒ ★ 本条就是那把「★ 两把尺子量同一根柱子 ★」的尺子 ★★
func TestNamedBareArgDetectionMatchesResolver(t *testing.T) {
	dir := t.TempDir()
	const src = `package synthetic

import "net/http"

type handlers struct{}

func (h *handlers) handleOther(w http.ResponseWriter, r *http.Request) {}
func (h *handlers) admin(f http.HandlerFunc) http.HandlerFunc { return f }

func handleLeaf(w http.ResponseWriter, r *http.Request) {}

func wrapAdmin(h http.HandlerFunc) http.HandlerFunc { return h }

func register(mux *http.ServeMux, hs *handlers, localVar http.HandlerFunc) {
	admin := hs.admin
	mux.HandleFunc("/api/synthetic/selector", hs.handleOther)
	mux.HandleFunc("/api/synthetic/wrapped", wrapAdmin(handleLeaf))
	mux.HandleFunc("/api/synthetic/variable", localVar)
	mux.Handle("/api/synthetic/mount", admin)
}
`
	p := filepath.Join(dir, "synthetic", "probe.go")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("建目录：%v", err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatalf("写文件：%v", err)
	}
	idx, err := buildGoRouteIndex(dir)
	if err != nil {
		t.Fatalf("建路由索引：%v", err)
	}
	// ★ ★★ **★ 逐条比对两套口径 ★★ ★
	// ★ ① 「★ 被测实现认为的裸标识符候选 ★」（★ 经 `dropUndeclaredBare` 过滤后的 ★）★★
	impl := map[string]bool{}
	for _, r := range idx.routes {
		impl[r.Path] = r.Handler != ""
	}
	// ★ ② 「★ 独立走法认为的具名裸标识符 ★」（★ 与路由是否进索引**无关** ★）★★
	for _, b := range idx.blind {
		names := namedBareIdentsForTest(b)
		if len(names) == 0 {
			continue
		}
		for _, n := range names {
			if !idx.isPackageFunc(n) {
				continue
			}
			// ★ 具名裸标识符 ⇒ 这条路由**必须**已经在索引里（★ 否则就是「★ 被漏掉 ★」）★★
			if !impl[b.Path] {
				t.Errorf("★ 路由 %s 有具名裸标识符 %q、★ 却**不在索引里** ⇒ ★ 门与实现口径分叉了 ★",
					b.Path, n)
			}
		}
	}
	// ★ ③ 具名盲区必须为空（★ 独立走法下的独立读数 ★）★★
	for _, b := range idx.blind {
		if b.Named {
			t.Errorf("★ 盲区里有具名 handler 被漏掉：%+v", b)
		}
	}
	// ★ ④ 「★ 方法值形态 ★」的挂载点**不得**进索引（★ 这是 M3 变异的牙齿 ★）★★
	for _, r := range idx.routes {
		if r.Path == "/api/synthetic/mount" {
			t.Errorf("★ 方法值形态被当成了路由：handler=%q", r.Handler)
		}
	}
}

// namedBareIdentsForTest 从一条盲区记录里取回「★ 实参位置的裸标识符 ★」。
//
// ★ ★★ **★ 为什么盲区记录里要带这些名字（★ 而不只是布尔值 ★）★★：
//
//	★ 口径对拍需要**逐个名字**比对 ⇒ ★ 只存布尔值就只能比对「★ 有没有 ★」★
//	★ ⇒ ⇒ ★ 盲区记录多带一个 `BareNames` 字段（★ 稳定键、★ 供对拍用 ★）★★
func namedBareIdentsForTest(b routeBlind) []string {
	return b.BareNames
}

// ★★★★★ **★ 量具：★ 独立走法 `namedBareIdents` 的**精确口径** ★★★★★
//
//	★ 这一条守的是「★ 独立走法的深度规则 **不许漂** ★」★
//	★ ⇒ ★ 若它漂了 ⇒ ★ C14-1 的口径就与被测实现**分叉** ⇒ ★ **假红或假绿** ★
//	★ ⇒ ⇒ ★ 逐个表达式断言**精确的名字清单**（★ 不是「有没有」★）★★
//
//	★ ★★ **★ 为什么必须断言「★ 精确清单 ★」而不是「★ 非空 ★」★★：
//
//	★ 「非空」在「★ 走法彻底失灵（★ 返回空 ★）」时**恰好也成立** ⇒ ★ **测不到退化** ★
//	★ ⇒ ⇒ ★ 精确清单 ⇒ ★ 走法一旦失灵就**当场红** ★★
func TestNamedBareIdentsExactSemantics(t *testing.T) {
	cases := []struct {
		expr string
		want []string
	}{
		// ★ 实参位置的裸标识符 ⇒ ★ **收** ★
		{expr: "wrapAdmin(handleLeaf)", want: []string{"handleLeaf"}},
		// ★ 根位置的裸标识符 ⇒ ★ **不收**（★ 它是 handler 本身、★ 不是被包装的那个 ★）★★
		{expr: "handleLeaf", want: nil},
		// ★ 选择器 ⇒ ★ **不收**（★ 它的末段是方法名、★ 不是裸标识符 ★）★★
		{expr: "hs.handleOther", want: nil},
		// ★ 调用者位置 ⇒ ★ **不收**（★ `wrapAdmin` 是包装器、★ 不是 handler ★）★★
		{expr: "wrapAdmin", want: nil},
	}
	for _, c := range cases {
		e := parseExprForTest(t, c.expr)
		got := namedBareIdents(e)
		if len(got) != len(c.want) {
			t.Errorf("★ %s ⇒ 期望 %v、★ 实得 %v", c.expr, c.want, got)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("★ %s ⇒ 期望 %v、★ 实得 %v", c.expr, c.want, got)
				break
			}
		}
	}
}

// ★★★★★ **★ 负控⑤：★ C14-1 的判据**自己**被测到 ★★★★★
//
//	★ 这一条守的是「★ 绝对判据**不许被悄悄关掉** ★」★
//	★ ⇒ ★ 喂给判据一条**构造出来的具名盲区** ⇒ ★ 它必须**报红** ★
//	★ ⇒ ⇒ ★ 判据关掉 ⇒ ★ 本条当场红 ⇒ ★ **判据自己也有牙齿** ★★
func TestC14AbsoluteCriterionItselfIsRed(t *testing.T) {
	dir := t.TempDir()
	const src = `package synthetic

import "net/http"

func handleLeaf(w http.ResponseWriter, r *http.Request) {}

func wrapAdmin(h http.HandlerFunc) http.HandlerFunc { return h }

func register(mux *http.ServeMux) {
	mux.HandleFunc("/api/synthetic/wrapped", wrapAdmin(handleLeaf))
}
`
	p := filepath.Join(dir, "synthetic", "probe.go")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("建目录：%v", err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatalf("写文件：%v", err)
	}
	idx, err := buildGoRouteIndex(dir)
	if err != nil {
		t.Fatalf("建路由索引：%v", err)
	}
	// ★ 前置：★ 合成仓里那条包装路由**必须已经在索引里**（★ 修法有效 ★）★★
	found := false
	for _, r := range idx.routes {
		if r.Path == "/api/synthetic/wrapped" {
			found = true
		}
	}
	if !found {
		t.Fatalf("★ 前置不成立：★ 包装形态的路由没进索引：%+v", idx.routes)
	}
	// ★ 喂一条**构造出来的具名盲区** ⇒ ★ 判据必须报红 ★
	fake := []routeBlind{{
		Path: "/api/synthetic/ghost", Shape: "call", File: "synthetic/probe.go",
		BareNames: []string{"handleLeaf"},
	}}
	vs := blindSpotViolations(idx, fake)
	if len(vs) != 1 {
		t.Fatalf("★ 期望恰好红一条、★ 实际 %d 条：%v", len(vs), vs)
	}
	if !strings.Contains(vs[0].Detail, "handleLeaf") {
		t.Errorf("★ 红的那条没有点名那个裸标识符：%s", vs[0].Detail)
	}
}

// parseExprForTest 把一段 Go 表达式源码解析成 AST（★ 供精确口径测试用 ★）。
func parseExprForTest(t *testing.T, src string) ast.Expr {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "probe.go", "package p\nvar _ = "+src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("解析 %q：%v", src, err)
	}
	var out ast.Expr
	ast.Inspect(f, func(n ast.Node) bool {
		if vs, ok := n.(*ast.ValueSpec); ok && out == nil && len(vs.Values) > 0 {
			out = vs.Values[0]
		}
		return true
	})
	if out == nil {
		t.Fatalf("★ 没从 %q 里取出表达式", src)
	}
	return out
}

// c14TempRepo 造一个**最小合成仓**（★ 含一条盲区 ＋ 一份登记册 ★）。
//
// ★★★ **★ 为什么造合成仓而不用真实仓（★ 负控纪律 ★）★★★：
//
//	★ 改真实仓 ⇒ ★ 会**连带**弄坏别的判据 ⇒ ★ 负控失灵 ★
//	★ ⇒ ⇒ ★ 用合成仓 ⇒ ★ 负控与真实仓**零耦合**、★ 且可精确断言「恰好红一条」 ★★
func c14TempRepo(t *testing.T, baseline string) string {
	t.Helper()
	dir := t.TempDir()
	const src = `package synthetic

import "net/http"

func register(mux *http.ServeMux, localVar http.HandlerFunc) {
	mux.HandleFunc("/api/synthetic/variable", localVar)
}
`
	p := filepath.Join(dir, "synthetic", "probe.go")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("建目录：%v", err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatalf("写文件：%v", err)
	}
	// ★ 登记册由调用方给（★ 不同负控要不同的登记册 ★）★★
	base := filepath.Join(dir, FileRouteBlindBaseline)
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		t.Fatalf("建登记册目录：%v", err)
	}
	if err := os.WriteFile(base, []byte(baseline), 0o644); err != nil {
		t.Fatalf("写登记册：%v", err)
	}
	return dir
}
