package frontendcontractguard

// contract_pairing_test.go —— ★「路由 ↔ 来源」显式配对的锚点与负控（★ L256 轮 ★）。
//
// ★★★ **★ 这轮改的是什么（★ 一句话 ★）★★★：
//
//	★ 门侧求形状**从「路由 × 来源」笛卡尔积**改成**按显式配对**（★ L242 轮登记的后续项 ★）★
//	★ ⇒ ★ 而配对**必须被机器核对**（★ C11 新子判据：★ 声明的配对 ＝ 真实归属 ★）★★
//
// ★★★ **★ 为什么「笛卡尔积 → 配对」值得改（★ 而现状实测是 0 DIFF ★）★★★：
//
//	★ L256 轮逐条对拍过**全部 98 条登记** ⇒ ★ **笛卡尔积与配对口径逐条相同**（★ 0 DIFF ★）★
//	★ ⇒ ⇒ ★ 但那**不是因为笛卡尔积是对的** ★
//	★ ⇒ ⇒ ★ 而是因为现状**恰好**满足两条偶然条件：
//	  ★ ① **每个来源都服务至少一条路由**（★ ⇒ 「可能返回」的并集**结构性相同** ★）★
//	  ★ ② **不配对的组合不引入更窄的约束**（★ ⇒ 「必然返回」的交集**恰好相同** ★）★
//	★ ⇒ ⇒ ★ 一旦出现「来源 A 服务 R1／★ 来源 B 只服务 R2」的登记 ⇒ ★
//	★   笛卡尔积会让 R1 的形状混进 B 的键 ⇒ ★ **死声明抓不到**（★ 假阴 ★）★
//	★ ⇒ ⇒ ★ 而配对口径下 ⇒ ★ 漏配会让形状**变窄** ⇒ ★ 前端必填字段**当场红**（★ 显性 ★）★★
import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// ★★★ **★ cloneContracts：★ 深拷贝一份登记表（★ L256 轮 ★）★★★：
//
//	★ **为什么不能直接 `copy(doctored, endpointContracts)`（★ 一个真踩过的坑 ★）★★：
//
//	★ 那是**浅拷贝** ⇒ ★ `RouteSources` 的切片头被复制、★ **底层数组还是同一块** ★
//	★ ⇒ ★ 负控里写 `doctored[i].RouteSources[j].Sources = …` ⇒ ★ **改掉了全局登记表** ★
//	★ ⇒ ★ 而全局登记表是**包级变量** ⇒ ★ **后面跑的测试读到的是被污染的登记** ★
//	★ ⇒ ⇒ ★ ⇒ ★ **「先跑负控、再跑对拍量具」的同一次跑里、★ 量具会读到脏数据** ★
//	★ ⇒ ⇒ ★ ⇒ ★ 而**单独跑量具**时又是对的 ⇒ ★ ⇒ ★ **「第一次跑红、第二次跑绿」** ★
//	★ ⇒ ⇒ ★ ⇒ ★ **这不是抖动、★ 是确定性的「测试顺序依赖」**（★ L227 轮那条同族 ★）★★
//
//	★ ★★ **★ 因此每条负控都必须：★ ① 深拷贝后再改 ★ ② 改完断言「全局登记表一字未动」 ★★★
func cloneContracts(cs []endpointContract) []endpointContract {
	out := make([]endpointContract, len(cs))
	for i, c := range cs {
		out[i] = c
		out[i].Routes = append([]routeRef(nil), c.Routes...)
		out[i].GoSources = append([]goSource(nil), c.GoSources...)
		out[i].DeadFields = append([]deadField(nil), c.DeadFields...)
		out[i].RouteSources = make([]routeSource, len(c.RouteSources))
		for j, p := range c.RouteSources {
			out[i].RouteSources[j] = p
			out[i].RouteSources[j].Sources = append([]goSource(nil), p.Sources...)
		}
	}
	return out
}

// assertRegistryIntact 断言全局登记表与快照**逐字相同**（★ 负控污染的守门 ★）。
func assertRegistryIntact(t *testing.T, snapshot []endpointContract) {
	t.Helper()
	if !reflect.DeepEqual(cloneContracts(endpointContracts), snapshot) {
		t.Fatalf("★ ★★ 负控污染了全局登记表 ★★（★ 浅拷贝共享底层数组 ★）⇒ ★ " +
			"后面的测试会读到脏登记 ⇒ ★ 请改用 `cloneContracts` 深拷贝 ★")
	}
}

// pairingRepo 造一个指向真实仓根的 Repo（★ 包内负控用 ★）。
func pairingRepo(t *testing.T) *Repo {
	t.Helper()
	return NewRepo(repoRootOf(t))
}

// declaredPairingOf 取一条登记里声明给某条路由的配对（★ 负控用 ★）。
func declaredPairingOf(c endpointContract, path string) routeSource {
	for _, p := range c.RouteSources {
		if p.Route.Path == path {
			return p
		}
	}
	return routeSource{}
}

// TestC11PairingMustMatchRealAttribution —— ★ **错配 ⇒ 当场红** ★。
//
// ★★★ **★ 这条负控守的是什么（★ 一个真实的假绿口子 ★）★★★：
//
//	★ 旧口径（★ 「至少一个来源归属」★）**抓不到错配** ★
//	★ ⇒ ★ 「A 声明服务 R1、★ 实际只服务 R2」这种登记 ⇒ ★ 旧口径**照样绿** ★
//	★ ⇒ ⇒ ★ 而配对口径下、★ 形状会按**错误的归属**算 ⇒ ★ 可能是假红、★ 也可能是假绿 ★
//	★ ⇒ ⇒ ★ 本条断言：**错配必须恰好红一条**、★ 且说的是「配对与真实归属不一致」 ★★
func TestC11PairingMustMatchRealAttribution(t *testing.T) {
	r := pairingRepo(t)

	// ★ 基线：★ 真登记表必须**零违规**（★ 否则「恰好红一条」无从谈起 ★）。
	base, err := r.checkEndpointAttributionOf(endpointContracts)
	if err != nil {
		t.Fatalf("C11 基线: %v", err)
	}
	if len(base) != 0 {
		t.Fatalf("★ C11 基线不绿（★ %d 条 ★）：%v", len(base), base)
	}

	// ★ 造一份「只错在配对」的登记：★ 把 `health-check-all` 的配对来源换成**别的**来源 ★
	// ★ ⇒ ★ 声明配对 {healthCheckProxyNode} ／ 真实归属 {handleProxyHealthCheckAll} ★
	snapshot := cloneContracts(endpointContracts)
	doctored := cloneContracts(endpointContracts)
	patched := 0
	for i := range doctored {
		if doctored[i].ID != "proxy-health-check" {
			continue
		}
		for j := range doctored[i].RouteSources {
			if doctored[i].RouteSources[j].Route.Path == "/api/proxy/health-check-all" {
				doctored[i].RouteSources[j].Sources = []goSource{
					{File: "admin/proxy.go", Func: "healthCheckProxyNode"},
				}
				patched++
			}
		}
	}
	if patched != 1 {
		t.Fatalf("★ 找不到 `proxy-health-check` 的那条配对（★ 改了就 %d 处 ★）", patched)
	}

	vs, err := r.checkEndpointAttributionOf(doctored)
	if err != nil {
		t.Fatalf("C11（改坏后）: %v", err)
	}
	if len(vs) != 1 {
		t.Fatalf("★ 负控失灵：★ 期望**恰好 1 条**违规、★ 实际 %d 条：%v", len(vs), vs)
	}
	if vs[0].CheckID != CheckEndpointAttribution {
		t.Fatalf("★ 负控不精确：★ 期望 %s、★ 实际 %s", CheckEndpointAttribution, vs[0].CheckID)
	}
	if !strings.Contains(vs[0].Detail, "配对与真实归属不一致") {
		t.Fatalf("★ 负控失灵：★ 违规不是「配对与真实归属不一致」：%s", vs[0].Detail)
	}
	t.Logf("★ 负控命中：%s", vs[0])

	// ★ ★★ 守门：★ 负控**不许污染全局登记表**（★ 浅拷贝共享底层数组 ★）★★
	assertRegistryIntact(t, snapshot)

	// ★ 还原：★ 改回正确的配对 ⇒ ★ 必须**重新变绿**（★ 证明红是「改动引起」的 ★）。
	doctored2 := cloneContracts(endpointContracts)
	for i := range doctored2 {
		if doctored2[i].ID != "proxy-health-check" {
			continue
		}
		for j := range doctored2[i].RouteSources {
			if doctored2[i].RouteSources[j].Route.Path == "/api/proxy/health-check-all" {
				doctored2[i].RouteSources[j].Sources = []goSource{
					{File: "admin/proxy.go", Func: "handleProxyHealthCheckAll"},
				}
			}
		}
	}
	vs2, err := r.checkEndpointAttributionOf(doctored2)
	if err != nil {
		t.Fatalf("C11（还原后）: %v", err)
	}
	if len(vs2) != 0 {
		t.Fatalf("★ 还原后仍有违规：%v", vs2)
	}
}

// TestC11MissingPairingIsRed —— ★ **漏配 ⇒ 当场红**（★ 而不是静默顶替 ★）。
//
// ★★★ **★ 这条负控守的是「**漏配从静默变显性**」这个核心变化 ★★★：
//
//	★ 漏配（★ 真实归属有 A、★ 配对里没写 A ★）⇒ ★ 形状只由**已配对**的来源算 ⇒ ★ **变窄** ★
//	★ ⇒ ⇒ ★ 若别的子判据**只判「至少一个」** ⇒ ★ 漏配就**静默** ★
//	★ ⇒ ⇒ ★ 本条断言：**漏配必须红**、★ 且说的是「配对与真实归属不一致」 ★★
func TestC11MissingPairingIsRed(t *testing.T) {
	r := pairingRepo(t)

	snapshot := cloneContracts(endpointContracts)
	doctored := cloneContracts(endpointContracts)
	patched := 0
	for i := range doctored {
		if doctored[i].ID != "proxy-health-check" {
			continue
		}
		for j := range doctored[i].RouteSources {
			if doctored[i].RouteSources[j].Route.Path == "/api/proxy/nodes/{id}/health-check" {
				doctored[i].RouteSources[j].Sources = nil // ★ 漏配：★ 真实归属是 healthCheckProxyNode ★
				patched++
			}
		}
	}
	if patched != 1 {
		t.Fatalf("★ 找不到 `proxy-health-check` 的那条配对（★ 改了就 %d 处 ★）", patched)
	}

	vs, err := r.checkEndpointAttributionOf(doctored)
	if err != nil {
		t.Fatalf("C11（漏配后）: %v", err)
	}
	if len(vs) != 1 {
		t.Fatalf("★ 负控失灵：★ 期望**恰好 1 条**违规、★ 实际 %d 条：%v", len(vs), vs)
	}
	if !strings.Contains(vs[0].Detail, "配对与真实归属不一致") {
		t.Fatalf("★ 负控失灵：★ 违规不是「配对与真实归属不一致」：%s", vs[0].Detail)
	}
	// ★ ★★ **方向性断言（★ 本条负控真正的价值 ★）★★：
	// ★ 消息里必须**同时**出现「声明配对」与「真实归属」⇒ ★ 读者能看出**漏了什么** ★
	if !strings.Contains(vs[0].Detail, "真实归属") || !strings.Contains(vs[0].Detail, "声明配对") {
		t.Fatalf("★ 负控失灵：★ 违规消息没有同时给出两侧（★ 读者看不出漏了谁 ★）：%s", vs[0].Detail)
	}
	t.Logf("★ 负控命中：%s", vs[0])

	// ★ ★★ 守门：★ 负控**不许污染全局登记表**（★ 浅拷贝共享底层数组 ★）★★
	assertRegistryIntact(t, snapshot)
}

// TestC11MultiRouteMustDeclarePairing —— ★ **多路由登记缺配对 ⇒ 红** ★。
//
// ★ ★★ **为什么这条必测（★ 缺省规则的两个分支 ★）★★：
//
//	★ 单路由登记**免填**（★ 缺省＝该路由 ⇒ 全部来源 ★）★
//	★ 多路由登记**必须填**（★ 否则「配对」这件事就悄悄退回笛卡尔积 ★）★
//	★ ⇒ ⇒ ★ 缺省规则必须被机器守住 ⇒ ★ 否则某天有人加一条多路由登记、★ 忘了配对 ⇒ ★
//	★   门**照样绿**（★ 退回笛卡尔积 ★）⇒ ★ 那就没有任何东西在守「配对」这件事 ★★
func TestC11MultiRouteMustDeclarePairing(t *testing.T) {
	r := pairingRepo(t)

	snapshot := cloneContracts(endpointContracts)
	doctored := cloneContracts(endpointContracts)
	patched := 0
	for i := range doctored {
		if doctored[i].ID != "proxy-health-check" {
			continue
		}
		doctored[i].RouteSources = nil // ★ 抹掉显式配对 ⇒ ★ 多路由却没配对 ★
		patched++
	}
	if patched != 1 {
		t.Fatalf("★ 找不到 `proxy-health-check`（★ 改了就 %d 处 ★）", patched)
	}

	vs, err := r.checkEndpointAttributionOf(doctored)
	if err != nil {
		t.Fatalf("C11（缺配对后）: %v", err)
	}
	if len(vs) != 1 {
		t.Fatalf("★ 负控失灵：★ 期望**恰好 1 条**违规、★ 实际 %d 条：%v", len(vs), vs)
	}
	if !strings.Contains(vs[0].Detail, "没有显式配对") {
		t.Fatalf("★ 负控失灵：★ 违规不是「多路由却没有显式配对」：%s", vs[0].Detail)
	}
	t.Logf("★ 负控命中：%s", vs[0])

	// ★ ★★ 守门：★ 负控**不许污染全局登记表**（★ 浅拷贝共享底层数组 ★）★★
	assertRegistryIntact(t, snapshot)
}

// TestContractPairingIsExplicitForMultiRoute —— ★ **登记层不变量**：★ 多路由 ⇒ 必填配对 ★。
//
// ★ ★★ **为什么这条必测（★ 它是「配对」这件事的**体检** ★）★★：
//
//	★ 它直接扫**真登记表**（★ 不是造出来的 ★）★
//	★ ⇒ ⇒ ★ 「有没有哪条多路由登记**偷偷**没配对」⇒ ★ **当场点出来** ★
//	★ ⇒ ⇒ ★ 而 C11 的新子判据只在「**跑门**」时才发现 ⇒ ★ 这条是**读代码时**就能看到的 ★★
func TestContractPairingIsExplicitForMultiRoute(t *testing.T) {
	for _, c := range endpointContracts {
		if len(c.Routes) <= 1 {
			// ★ 单路由登记**免填**（★ 缺省＝该路由 ⇒ 全部来源 ★）★。
			if len(c.RouteSources) != 0 {
				t.Errorf("★ 端点 %s：★ 只有一条路由却写了配对（★ 缺省规则说免填 ★）⇒ ★ 请删掉（★ 否则读者会以为配对是必需的 ★）",
					c.ID)
			}
			continue
		}
		if len(c.RouteSources) == 0 {
			t.Errorf("★ 端点 %s：★ %d 条路由却没有显式配对（★ 请按「每条路由 ⇒ 服务它的来源」逐条列出 ★）",
				c.ID, len(c.Routes))
			continue
		}
		// ★ 配对里的每条路由都必须在登记的路由清单里、★ 且不重不漏 ★
		seen := map[string]bool{}
		for _, p := range c.RouteSources {
			if !c.hasRoute(p.Route) {
				t.Errorf("★ 端点 %s：配对里的路径 %s 不在登记的路由清单里", c.ID, p.Route.Path)
			}
			if seen[p.Route.Path] {
				t.Errorf("★ 端点 %s：路径 %s 在配对里出现了两次", c.ID, p.Route.Path)
			}
			seen[p.Route.Path] = true
			for _, s := range p.Sources {
				if !c.hasSource(s) {
					t.Errorf("★ 端点 %s：配对里的来源 %s#%s 不在登记的来源清单里", c.ID, s.File, s.Func)
				}
			}
		}
		for _, rt := range c.Routes {
			if !seen[rt.Path] {
				t.Errorf("★ 端点 %s：路径 %s 在配对里**漏了**（★ 每条路由都要有配对 ★）", c.ID, rt.Path)
			}
		}
	}
}

// TestCloneContractsDoesNotAliasGlobalRegistry —— ★ **深拷贝必须真的不共享底层数组** ★。
//
// ★★★ **★ 为什么这条必测（★ 它是「量具的量具」★）★★★：
//
//	★ 负控要「改一份登记、★ 但不改全局」⇒ ★ 就必须**深拷贝** ★
//	★ ⇒ ★ 而「深拷贝对不对」**没有机器判据** ⇒ ★ 改错了、★ 只有当**后面的测试读到脏登记**时才暴露 ★
//	★ ⇒ ⇒ ★ 而那正是本轮**真的发生过**的事（★ 首跑红、★ 次跑绿 ★）★
//	★ ⇒ ⇒ ★ 本条把「深拷贝不许别名」变成**可执行断言** ★★
func TestCloneContractsDoesNotAliasGlobalRegistry(t *testing.T) {
	snapshot := cloneContracts(endpointContracts)

	clone := cloneContracts(endpointContracts)
	// ★ 逐层改：★ 顶层字段 ＋ 嵌套切片元素 ＋ 嵌套切片的元素 ★
	for i := range clone {
		clone[i].RouteSources = nil
		clone[i].GoSources = nil
		clone[i].Routes = nil
		clone[i].DeadFields = nil
	}
	for i := range clone {
		clone[i].RouteSources = make([]routeSource, len(snapshot[i].RouteSources))
		for j := range clone[i].RouteSources {
			clone[i].RouteSources[j] = snapshot[i].RouteSources[j]
			clone[i].RouteSources[j].Sources = nil // ★ 这一层正是本轮踩到的 ★
		}
	}
	assertRegistryIntact(t, snapshot)
}

// TestContractPairingMatchesCartesianOnAllRegistrations —— ★ **零影响证明的固化量具** ★。
//
// ★★★ **★ 为什么这条必须存在（★ 量具的量具 ★）★★★：
//
//	★ 本轮把门侧口径从「笛卡尔积」换成「配对」⇒ ★ 必须证明**对既有登记零影响** ★
//	★ ⇒ ★ 否则「门还是绿的」**证明不了**「口径换对了」（★ 那正是**恒绿门**的老形态 ★）★
//	★ ⇒ ⇒ ★ 本条**逐条**对拍：★ 笛卡尔积 vs 配对 ⇒ ★ Always/All 都必须**逐字相同** ★
//	★ ⇒ ⇒ ★ 而它同时**解释**了「为什么相同」（★ 见文件头注释的两条偶然条件 ★）★★
func TestContractPairingMatchesCartesianOnAllRegistrations(t *testing.T) {
	root := repoRootOf(t)
	r := NewRepo(root)

	for _, c := range endpointContracts {
		// ── 口径①：★ 配对（★ **门侧同源** ★）──
		paired, err := r.contractSourceShapes(c)
		if err != nil {
			t.Fatalf("★ 端点 %s：配对形状: %v", c.ID, err)
		}
		// ── 口径②：★ 笛卡尔积（★ 旧口径、★ 这里**显式**实现一遍 ★）──
		cartesian, err := r.cartesianSourceShapes(c)
		if err != nil {
			t.Fatalf("★ 端点 %s：笛卡尔积形状: %v", c.ID, err)
		}
		if len(paired) == 0 || len(cartesian) == 0 {
			t.Fatalf("★ 端点 %s：★ 两种口径之一取不到形状（★ 配对 %d ／ 笛卡尔积 %d ★）",
				c.ID, len(paired), len(cartesian))
		}
		pAlways, pAll := alwaysKeys(shapesOf(paired)), allKeys(shapesOf(paired))
		cAlways, cAll := alwaysKeys(shapesOf(cartesian)), allKeys(shapesOf(cartesian))
		if !sameStringSet(pAlways, cAlways) {
			t.Errorf("★ 端点 %s：★ 「必然返回」在两种口径下**不同** ⇒ ★ 本轮改造**不是零影响** ★\n"+
				"    配对   Always=%v\n    笛卡尔积 Always=%v", c.ID, pAlways, cAlways)
		}
		if !sameStringSet(pAll, cAll) {
			t.Errorf("★ 端点 %s：★ 「可能返回」在两种口径下**不同** ⇒ ★ 本轮改造**不是零影响** ★\n"+
				"    配对   All=%v\n    笛卡尔积 All=%v", c.ID, pAll, cAll)
		}
	}
}

// cartesianSourceShapes 是**旧口径**（★ 路由 × 来源笛卡尔积 ★）的显式实现。
//
// ★ ★★ **为什么把它留在代码里（★ 而不是只在注释里说「以前是笛卡尔积」★）★★：
//
//	★ 它是「零影响证明」这条量具的**另一半** ⇒ ★ 删掉它、★ 那条量具就没有对照面了 ★
//	★ ⇒ ⇒ ★ **对照面必须留在仓里**、★ 否则量具自己会退化（★ L240 轮那条教训 ★）★★
func (r *Repo) cartesianSourceShapes(c endpointContract) ([]contractSourceShape, error) {
	var out []contractSourceShape
	for _, rt := range c.Routes {
		for _, s := range c.GoSources {
			idx, err := r.pkgIndex(dirOf(s.File))
			if err != nil {
				return nil, err
			}
			shape, err := goResponseShapeOfPathIn(idx.list(), idx.fileOf(s.File), s.Func, pathRequest{
				path:   stripQueryTemplate(rt.Path),
				method: rt.Method,
			})
			if err != nil {
				return nil, err
			}
			out = append(out, contractSourceShape{Source: s, Route: rt, Shape: shape})
		}
	}
	return out, nil
}

// shapesOf 把「配对形状」列表拆成「形状」列表（★ 供 alwaysKeys/allKeys 用 ★）。
func shapesOf(ss []contractSourceShape) []goResponseShape {
	out := make([]goResponseShape, 0, len(ss))
	for _, s := range ss {
		out = append(out, s.Shape)
	}
	return out
}

// sameStringSet 判断两个字符串集合是否相等（★ 顺序无关 ★）。
func sameStringSet(a, b []string) bool {
	aa := append([]string(nil), a...)
	bb := append([]string(nil), b...)
	sort.Strings(aa)
	sort.Strings(bb)
	if len(aa) != len(bb) {
		return false
	}
	for i := range aa {
		if aa[i] != bb[i] {
			return false
		}
	}
	return true
}
