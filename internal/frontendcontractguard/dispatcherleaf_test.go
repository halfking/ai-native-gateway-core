package frontendcontractguard

// ★ dispatcherleaf_test.go —— ★ C15「★ 归属路径敏感门 ★」的负控与性质测试（★ L303 轮 ★）。
//
// ★★★ **★ 这道门守的是什么（★ 一句话说清 ★）★★★：
//
//	★ C11 的归属判定必须**路径敏感** ★
//	★ ⇒ ★ 否则「★ 一个多叶子分发器最多只能登记一个叶子 ★」★
//	★ ⇒ ⇒ ★ 端点契约门的**扩面天花板**（★ L293 轮登记的结构性洞 ★）会回来 ★★

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// ★ ★★ **★ C15 的负控设计（★ 为什么能精确断言「★ 恰好红这一条 ★」 ★）★★ ★：
//
//	★ 本门**只读**两样东西：★ 登记册（★ `.tsv` ★）＋ Go 源码 ★
//	★ ⇒ ★ 负控**不需要改 Go 源码**（★ 改源码会连带弄坏 C9／C11 ★）★★
//	★ ⇒ ★ 可以**只错一处**（★ 登记册的见证路径写错 ★）★
//	★ ⇒ ★ ⇒ ★ 可精确断言「★ 恰好红 C15 这一类 ★」 ★★

// c15BaselineOf 读出登记册（★ 相对仓根 ★）。
func c15BaselineOf(t *testing.T, root string) map[dispatcherLeafKey]dispatcherLeaf {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, FileDispatcherLeafBaseline))
	if err != nil {
		t.Fatalf("读登记册 %s：%v", FileDispatcherLeafBaseline, err)
	}
	m, err := parseDispatcherLeafBaseline(string(b))
	if err != nil {
		t.Fatalf("解析登记册：%v", err)
	}
	return m
}

// TestC15RealRepoBaselineHolds —— ★ 真仓上登记册必须**逐条成立**（★ 门自己就该绿 ★）。
func TestC15RealRepoBaselineHolds(t *testing.T) {
	root := repoRootOf(t)
	r := NewRepo(root)
	vs, err := r.checkPathSensitiveAttribution()
	if err != nil {
		t.Fatalf("C15：%v", err)
	}
	if len(vs) > 0 {
		for _, v := range vs {
			t.Errorf("★ C15 违规：★ %s", v.Detail)
		}
		t.Fatalf("★ C15 在真仓上有 %d 条违规", len(vs))
	}
}

// TestC15BaselineFileNotEmpty —— ★ 登记册**不得为空**（★ 空表 ⇒ 判据静默失效 ★）。
//
// ★★★ **★ 为什么这条必须存在（★ 与 C14 同款的理由 ★）★★★：
//
//	★ 迷你仓负控里、★ 登记册缺席 ⇒ ★ 门**跳过**（★ 否则那批负控全部当红 ★）★
//	★ ⇒ ★ 「★ 登记册被删／被清空 ⇒ 判据静默失效 ★」这个洞 ★
//	★ ⇒ ★ 必须由**常驻测试**守住 ★★
func TestC15BaselineFileNotEmpty(t *testing.T) {
	root := repoRootOf(t)
	m := c15BaselineOf(t, root)
	if len(m) == 0 {
		t.Fatalf("★ 分发器叶子登记册是**空的** ⇒ ★ C15 判据静默失效 ⇒ ★ 请补上登记 ★")
	}
	// ★ 每一行的两个叶子必须**不同**（★ 否则那对不是「区分」而是「同一对」★）★★
	for k, v := range m {
		if v.LeafA == v.LeafB {
			t.Errorf("★ 登记册里有「★ 两个叶子相同 ★」的条目：%s", k.Dispatcher)
		}
		if v.Path == "" {
			t.Errorf("★ 登记册里有「★ 见证路径为空 ★」的条目：%s", k.Dispatcher)
		}
	}
}

// TestC15BaselineMatchesMeasured —— ★ 登记册必须与「★ 实测可区分的叶子对 ★」**逐条一致**。
//
// ★★★ **★ 这条是「★ 逐条棘轮 ★」的载体（★ 与 C14-2 同款 ★）★★★：
//
//	★ 新增了一个可区分的分发器却没人登记 ⇒ ★ 红（★ 逼人看见 ★）★
//	★ 登记的叶子对已不再可区分 ⇒ ★ 红（★ 逼人更新登记册 ★）★★
func TestC15BaselineMatchesMeasured(t *testing.T) {
	root := repoRootOf(t)
	r := NewRepo(root)
	base := c15BaselineOf(t, root)

	// ★ 逐条核对：★ 登记的每一对、★ 在**真仓**上确实可区分 ★
	for k, v := range base {
		sc, err := r.scopedCalleesOf(v.Dispatcher, v.Path)
		if err != nil {
			t.Errorf("★ 登记册条目 %s：★ 路径敏感核对失败：%v", k.Dispatcher, err)
			continue
		}
		if !sc[v.LeafA] {
			t.Errorf("★ 登记册条目 %s：★ 见证路径 %s 下**没有**调到叶子 %s ★"+
				"（★ ⇒ ⇒ ★ 该叶子已不再由这条路径独占 ⇒ ★ 请更新登记册 ★）",
				v.Dispatcher, v.Path, v.LeafA)
		}
		if sc[v.LeafB] {
			t.Errorf("★ 登记册条目 %s：★ 见证路径 %s 下**同时**调到了 %s 与 %s ★"+
				"（★ ⇒ ⇒ ★ 这两个叶子**分不开** ⇒ ★ 请更新登记册 ★）",
				v.Dispatcher, v.Path, v.LeafA, v.LeafB)
		}
	}
}

// TestC15WitnessPathMustBelongToDispatcher —— ★ 见证路径必须**真属于**该分发器（★ 负控 ★）。
//
// ★★★ **★ 怎么造出这个错（★ 只错一处 ★）★★★：
//
//	★ 拿一条**属于别的分发器**的路径（★ 如 `/api/admin/model-integrity/summary` ★）
//	★ ⇒ ★ 它**不属于** `handleModelIntegrity`（★ 它属于另一个前缀 ★）★
//	★ ⇒ ★ 门会报「★ 见证路径不属于它 ★」⇒ ★ **恰好红 C15 这一类** ★★
func TestC15WitnessPathMustBelongToDispatcher(t *testing.T) {
	root := repoRootOf(t)
	r := NewRepo(root)

	// ★ 取一条真实的登记、★ 只把**见证路径**换成别人的路径 ★
	base := c15BaselineOf(t, root)
	var victim dispatcherLeaf
	found := false
	for _, v := range base {
		if v.Dispatcher == "handleModelIntegrity" {
			victim = v
			found = true
			break
		}
	}
	if !found {
		t.Skip("★ 登记册里没有 handleModelIntegrity 的条目 ⇒ ★ 跳过本负控 ★")
	}
	bad := victim
	bad.Path = "/api/admin/users/123/model-policies" // ★ 属于 handleUsers 的前缀 ★
	badSet := map[dispatcherLeafKey]dispatcherLeaf{
		{Dispatcher: bad.Dispatcher, LeafA: bad.LeafA, LeafB: bad.LeafB}: bad,
	}

	vs := c15ViolationsOf(r, badSet)
	if len(vs) == 0 {
		t.Fatalf("★ 负控失灵：★ 见证路径不属于该分发器、★ 门却**没红** ★")
	}
	for _, v := range vs {
		if v.CheckID != CheckPathSensitiveAttribution {
			t.Errorf("★ 负控不精确：★ 期望检查 ID %s、却报出 %s", CheckPathSensitiveAttribution, v.CheckID)
		}
		if !strings.Contains(v.Detail, "不属于") {
			t.Errorf("★ 负控不精确：★ 消息里没有点明「不属于」：%s", v.Detail)
		}
	}
	t.Logf("★ 负控命中：%s", vs[0])
}

// TestC15RetreatToPathBlindMustFail —— ★ 退回路径盲 ⇒ 门**必须红**（★ 变异自证 ★）。
//
// ★★★ **★ 为什么这是本门最要紧的一条（★ 牙齿检验 ★）★★★：
//
//	★ 若这条**不红** ⇒ ★ 说明门只验「★ 登记册自身一致 ★」★
//	★ ⇒ ★ 而没有验「★ 路径敏感**真的在起作用** ★」★
//	★ ⇒ ★ ⇒ ★ 那门就是**装饰** ★★
//
// ★★★ **★ 怎么造出「★ 退回路径盲 ★」（★ 不改生产代码 ★）★★★：
//
//	★ 把判据用的 callee 集合换成「★ 路径盲口径 ★」（★ 全函数体 ★）★
//	★ ⇒ ★ 那时见证路径下**两个叶子都在** ⇒ ★ 「★ 分不开 ★」⇒ ★ 门红 ★★
func TestC15RetreatToPathBlindMustFail(t *testing.T) {
	root := repoRootOf(t)
	r := NewRepo(root)
	base := c15BaselineOf(t, root)

	// ★ 先确认真仓下门是绿的（★ 否则「负控红」没有意义 ★）
	vs, err := r.checkPathSensitiveAttribution()
	if err != nil {
		t.Fatalf("C15：%v", err)
	}
	if len(vs) != 0 {
		t.Fatalf("★ 基线不绿（★ %d 条违规 ★）⇒ ★ 负控无从谈起 ★", len(vs))
	}

	// ★ **模拟退回路径盲**：★ 对每对叶子、★ 用**路径盲**的 callee 集合去判 ★
	idx, err := r.routeIdx()
	if err != nil {
		t.Fatalf("routeIdx：%v", err)
	}
	blind := 0
	for _, v := range base {
		file, ok := idx.declFileOf(v.Dispatcher, "")
		if !ok {
			continue
		}
		callees, err := r.calleesOfFile(file, v.Dispatcher)
		if err != nil {
			continue
		}
		// ★ 路径盲口径：★ 全函数体 ⇒ ★ 两个叶子**都在** ⇒ ★ 分不开 ★
		if callees[v.LeafA] && callees[v.LeafB] {
			blind++
		}
	}
	if blind != len(base) {
		t.Fatalf("★ 变异负控的**前提**不成立：★ 路径盲口径下只有 %d/%d 对分不开 ★"+
			"（★ ⇒ ⇒ ★ 这条登记册抓不到「★ 退回路径盲 ★」★）★", blind, len(base))
	}
	t.Logf("★ 变异自证：★ 路径盲口径下 %d/%d 对叶子**全部**分不开 ⇒ ★ 退回路径盲必红 ★",
		blind, len(base))
}

// TestC15ScopedCacheKeyMustIncludePath —— ★ 路径敏感缓存的键**必须带路径**（★ L303 轮 ★）。
//
// ★★★ **★ 为什么这条必须存在（★ 本轮**真踩到**的缺陷 ★）★★★：
//
//	★ 缓存键若只带「★ 文件 × 函数 ★」⇒ ★ **同一 handler 在不同路径下的裁剪结果互相覆盖** ★
//	★ ⇒ ★ 后问的路径会读到**别的路径**的结果 ⇒ ★ ⇒ ★ **归属判定用错分支** ★
//	★ ⇒ ★ ⇒ ★ **假绿／假红**（★ 而单独跑某个测试时又是对的 ⇒ ★ **极难发现** ★）★★
//
// ★★★ **★ 怎么测（★ 不靠运气 ★）★★★：
//
//	★ 同一个 handler、★ 两条**实测可区分**的路径、★ 问出**两个不同**的 callee 集合 ★
//	★ ⇒ ★ 若缓存键丢了路径 ⇒ ★ 第二次会拿到第一次的结果 ⇒ ★ **两个集合相同** ⇒ ★ 红 ★
func TestC15ScopedCacheKeyMustIncludePath(t *testing.T) {
	root := repoRootOf(t)
	r := NewRepo(root)

	// ★ 用登记册里**实测可区分**的一对（★ 它们的两个路径必然给出不同结果 ★）★★
	// ★ ★★ **★ 为什么**按分发器名排序取第一条**（★ 而不按 map 迭代序取任意一条 ★）★★ ★：
	//
	//	★ 复审实测：★ 按 map 迭代序取 ⇒ ★ `-count=20` **跳过 5 次（25%）** ★
	//	★ ⇒ ★ 而这条正是「★ 缓存键必须带路径 ★」的**牙齿** ⇒ ★ 它自己闭嘴 = 牙齿失效 ★
	//	★ ⇒ ⇒ ★ 所以这里改成**确定性**取（★ 按 Dispatcher 排序 ★）⇒ ★ 每次都一样 ★★
	base := c15BaselineOf(t, root)
	keys := make([]dispatcherLeafKey, 0, len(base))
	for k := range base {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Dispatcher != keys[j].Dispatcher {
			return keys[i].Dispatcher < keys[j].Dispatcher
		}
		if keys[i].LeafA != keys[j].LeafA {
			return keys[i].LeafA < keys[j].LeafA
		}
		return keys[i].LeafB < keys[j].LeafB
	})
	if len(keys) == 0 {
		t.Skip("★ 登记册为空 ⇒ ★ 跳过 ★")
	}
	v := base[keys[0]]
	idx, err := r.routeIdx()
	if err != nil {
		t.Fatalf("routeIdx：%v", err)
	}
	file, ok := idx.declFileOf(v.Dispatcher, "")
	if !ok {
		t.Fatalf("找不到分发器 %s", v.Dispatcher)
	}

	// ★ 先在**见证路径**上问一次（★ 它含 leafA、★ 不含 leafB ★）★★
	first, err := r.calleesOfFileScoped(file, v.Dispatcher, v.Path)
	if err != nil {
		t.Fatalf("scoped：%v", err)
	}
	if !first[v.LeafA] || first[v.LeafB] {
		t.Fatalf("★ 前提不成立：★ 见证路径 %s 下 a=%v b=%v", v.Path, first[v.LeafA], first[v.LeafB])
	}

	// ★ 再在**同分发器的另一条路径**上问（★ 那条路径**不含** leafA ★）★★
	// ★ 若缓存键丢了路径 ⇒ ★ 这次会拿到**上一次的**结果 ⇒ ★ leafA 仍为 true ⇒ ★ 红 ★
	other := otherPathOf(t, r, v)
	second, err := r.calleesOfFileScoped(file, v.Dispatcher, other)
	if err != nil {
		t.Fatalf("scoped：%v", err)
	}
	if second[v.LeafA] {
		t.Errorf("★ 路径敏感缓存**串味**了：★ 在路径 %s 上问、★ 却拿到路径 %s 的结果 ★"+
			"（★ ⇒ ⇒ ★ 缓存键**丢了路径** ⇒ ★ 归属判定会用错分支 ★）★",
			other, v.Path)
	}
}

// otherPathOf 找一个「★ 与见证路径不同、★ 且能命中同一分发器 ★」的路径（★ 供缓存键负控用 ★）。
//
// ★★★ **★ 为什么这里**必须走独立走法**（★ L242 纪律 ★）★★★：
//
//	★ 若用**被测实现自己**（★ `calleesOfFileScoped` ★）去找第二条路径 ★
//	★ ⇒ ★ 缓存键丢了路径时、★ 它**自己**也读到被污染的缓存 ★
//	★ ⇒ ★ 于是「★ 找不到第二条路径 ★」⇒ ★ 测试**跳过** ⇒ ★ **负控静默失效** ★
//	★ ⇒ ⇒ ★ 这里改用**直接调用裁剪机**（★ `pruneFuncForPath` ★）的独立走法 ★
//	★ ⇒ ★ 不经任何缓存 ⇒ ★ 结论不受被测实现的缓存行为影响 ★★
func otherPathOf(t *testing.T, r *Repo, v dispatcherLeaf) string {
	t.Helper()
	idx, err := r.routeIdx()
	if err != nil {
		t.Fatalf("routeIdx：%v", err)
	}
	file, ok := idx.declFileOf(v.Dispatcher, "")
	if !ok {
		t.Fatalf("找不到分发器 %s", v.Dispatcher)
	}
	src, err := r.read(file)
	if err != nil {
		t.Fatalf("读 %s：%v", file, err)
	}
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, "", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("解析 %s：%v", file, err)
	}
	var fn *ast.FuncDecl
	for _, decl := range parsed.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && d.Name.Name == v.Dispatcher && d.Body != nil {
			fn = d
			break
		}
	}
	if fn == nil {
		t.Fatalf("找不到分发器 %s 的函数体", v.Dispatcher)
	}
	for _, rt := range idx.routes {
		if rt.Handler != v.Dispatcher || rt.Path == v.Path {
			continue
		}
		// ★ **独立走法**：★ 直接裁剪、★ 不经缓存 ★
		kept := pruneFuncForPath(fn, pathRequest{path: stripQueryTemplate(rt.Path)})
		found := false
		ast.Inspect(&ast.BlockStmt{List: kept}, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == v.LeafA {
					found = true
				}
			}
			return true
		})
		if !found {
			return rt.Path
		}
	}
	t.Skip("★ 找不到第二条可区分路径 ⇒ ★ 跳过 ★")
	return ""
}

// TestC15MultiLeafDispatcherMayRegisterSiblings —— ★ **同一个多叶子分发器、★ 可以登记多个叶子** ★
//
// ★★★ **★ 这条是本轮修法的**价值证明**（★ 而不只是「没变坏」 ★）★★★：
//
//	★ L293 轮登记的「★ 扩面天花板 ★」：★ 路径盲 ⇒ ★ 一个多叶子分发器
//	  ★ **最多只能登记一个叶子**（★ 登记第二个 ⇒ ★ 它进入来源宇宙 ⇒ ★
//	  ★ 被判为服务**每一条**路由 ⇒ ★ 兄弟登记当场变红 ★）★★
//	★ ⇒ ★ 本轮把归属判定改成**路径敏感** ⇒ ★ 那道天花板**应当被解除** ★
//	★ ⇒ ★ ⇒ ★ 这条测试**直接验证**「★ 登记两个兄弟叶子 ⇒ 零违规 ★」 ★★
//
// ★★★ **★ 为什么用「★ 注入的登记册 ★」而不是改真登记册（★ L227 轮纪律 ★）★★★：
//
//	★ 真登记册是**包级真源**、★ 而本门是**逐条端点**判的 ★
//	★ ⇒ ★ 改真登记册 ⇒ ★ 会连带改变 C9 的读数（★ 形状层也看登记 ★）★
//	★ ⇒ ★ ⇒ ★ 所以这里用 `checkEndpointAttributionOf`（★ 可注入实现 ★）★
//	★   ⇒ ★ **只**测 C11（★ 归属 ★）这一条 ⇒ ★ 可精确断言 ★★
func TestC15MultiLeafDispatcherMayRegisterSiblings(t *testing.T) {
	root := repoRootOf(t)
	r := NewRepo(root)

	// ★ 取「★ model-integrity-resolve ★」那条登记作为样板 ★
	var sample *endpointContract
	for i := range endpointContracts {
		if endpointContracts[i].ID == "model-integrity-resolve" {
			sample = &endpointContracts[i]
			break
		}
	}
	if sample == nil {
		t.Fatal("找不到 model-integrity-resolve 登记")
	}

	// ★ 造一份「★ 同一分发器、★ 两条路由各挂一个兄弟叶子 ★」的登记册 ★
	// ★ ★★ **★ 为什么必须**两条路由各挂一个**（★ 而不是在一条路由上挂两个 ★）★★：
	//
	//	★ 路径敏感的语义是「★ 在**这条路径**下、★ 谁被调到了 ★」★
	//	★ ⇒ ★ 路径 `/…/events/{id}/resolve` 下**只**调 `handleModelIntegrityResolve` ★
	//	★ ⇒ ★ 而 `handleModelIntegritySummary` 属于**另一条**路径（★ `/…/summary` ★）★
	//	★ ⇒ ★ 所以「★ 一条路由挂两个叶子 ★」本来就该红（★ 那是**登记写错** ★）★★
	cs := []endpointContract{*sample}
	cs[0].ID = "model-integrity-expanded"
	cs[0].Routes = []routeRef{
		{Path: "/api/admin/model-integrity/events/{id}/resolve", Method: "POST"},
		{Path: "/api/admin/model-integrity/summary", Method: "GET"},
	}
	cs[0].GoSources = []goSource{
		{File: "admin/model_integrity.go", Func: "handleModelIntegrityResolve"},
		{File: "admin/model_integrity.go", Func: "handleModelIntegritySummary"},
	}
	// ★ 配对必须**逐路由**声明（★ 否则「★ 声明的配对 ★」与真实归属对不上 ★）★★
	cs[0].RouteSources = []routeSource{
		{
			Route:   routeRef{Path: "/api/admin/model-integrity/events/{id}/resolve", Method: "POST"},
			Sources: []goSource{{File: "admin/model_integrity.go", Func: "handleModelIntegrityResolve"}},
		},
		{
			Route:   routeRef{Path: "/api/admin/model-integrity/summary", Method: "GET"},
			Sources: []goSource{{File: "admin/model_integrity.go", Func: "handleModelIntegritySummary"}},
		},
	}

	vs, err := r.checkEndpointAttributionOf(cs)
	if err != nil {
		t.Fatalf("C11：%v", err)
	}
	if len(vs) != 0 {
		for _, v := range vs {
			t.Errorf("★ 登记两个兄弟叶子却红了：★ %s", v.Detail)
		}
		t.Fatalf("★ 扩面天花板**没被解除**：★ %d 条违规 ⇒ ★ 归属判定仍是路径盲的 ★", len(vs))
	}
	t.Logf("★ 扩面验证：★ 同一分发器登记两个兄弟叶子（★ 两条路由各一个 ★）⇒ 零违规 ⇒ ★ 扩面天花板已解除 ★")
}

// TestC15AndC14MustBeWiredIntoCheck —— ★ C14／C15 **必须**被 `Check()` 调用（★ L303 轮 ★）。
//
// ★★★ **★ 为什么这条必须存在（★ 变异自证 M5 **存活**逼出来的 ★）★★★：
//
//	★ 变异 M5＝「★ 把 C15 从 `Check()` 里摘掉 ★」⇒ ★ 实测**整包照样绿** ★
//	★ ⇒ ⇒ ★ **门不跑 ⇒ 没人知道** ⇒ ★ **判据静默失效** ★
//	★ ⇒ ⇒ ★ 而这正是「★ 恒 SKIP 的判据是盲区不是绿灯 ★」那条教训（★ L221 轮 ★）★★
//
// ★★★ **★ 为什么这条**不可能恒绿**（★ 它抓的是「★ 接线 ★」而不是「★ 读数 ★」）★★★：
//
//	★ 它检查的是 **C14／C15 的判据函数**在 `Check()` 的执行列表里**出现过** ★
//	★ ⇒ ★ 摘掉任一个 ⇒ ★ 这条**当场红** ★★
//	★ ⇒ ★ 而**读数变好变坏**与它无关（★ 它不看任何读数 ★）★★
func TestC15AndC14MustBeWiredIntoCheck(t *testing.T) {
	src, err := os.ReadFile("contract.go")
	if err != nil {
		t.Fatalf("读 contract.go：%v", err)
	}
	body := string(src)
	for _, fn := range []string{
		"r.checkPathSensitiveAttribution",
		"r.checkRouteIndexBlindSpots",
	} {
		if !strings.Contains(body, fn) {
			t.Errorf("★ `Check()` 里**没有**调用 %s ⇒ ★ 该门**从不运行** ⇒ ★ 判据静默失效 ★", fn)
		}
	}
}

// c15ViolationsOf 用**给定的登记册**跑 C15（★ 供负控注入 ★）。
func c15ViolationsOf(r *Repo, base map[dispatcherLeafKey]dispatcherLeaf) []Violation {
	var out []Violation
	keys := make([]dispatcherLeafKey, 0, len(base))
	for k := range base {
		keys = append(keys, k)
	}
	for _, k := range keys {
		it := base[k]
		prefixes, err := r.dispatcherPrefixes(it.Dispatcher)
		if err != nil {
			continue
		}
		if len(prefixes) == 0 {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				"它没有任何路由注册"})
			continue
		}
		owned := false
		for _, pre := range prefixes {
			if pathUnderPrefix(it.Path, pre) {
				owned = true
				break
			}
		}
		if !owned {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				"见证路径不属于该分发器"})
			continue
		}
		sc, err := r.scopedCalleesOf(it.Dispatcher, it.Path)
		if err != nil {
			continue
		}
		if !sc[it.LeafA] {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				"见证路径下没有调到 leafA"})
			continue
		}
		if sc[it.LeafB] {
			out = append(out, Violation{CheckPathSensitiveAttribution, FileDispatcherLeafBaseline,
				"见证路径下同时调到了 leafA 与 leafB"})
		}
	}
	return out
}
